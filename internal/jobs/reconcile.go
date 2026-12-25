package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// After a host reboot the daemon may start RollHook before the containers of an app, so
// the old ones get reconcileWait to come up. Package vars so tests can shrink them.
var (
	reconcileWait = 30 * time.Second
	reconcilePoll = time.Second
)

// Reconcile rolls each service whose rollout a crash cut off, or whose own cleanup failed,
// back to the containers that ran before it. It returns at once: the work is the first entry of the job queue, so a
// deploy that arrives meanwhile waits for it and its new containers are never mistaken
// for leftovers. Call it before the executor takes jobs.
func (e *Executor) Reconcile(rollouts []db.InterruptedRollout) {
	if len(rollouts) == 0 {
		return
	}
	err := e.queue.Enqueue(func(ctx context.Context) {
		for _, r := range rollouts {
			if done := e.reconcile(ctx, r); !done || ctx.Err() != nil {
				continue // the rollout stays stored: the next start takes it up again
			}
			if err := e.store.ClearRollout(r.JobID); err != nil {
				slog.Error("reconcile: clear the stored rollout", "job", r.JobID, "err", err)
			}
		}
	})
	if err != nil {
		slog.Error("reconcile: not run", "err", err)
	}
}

// reconcile removes the containers r's rollout created, as long as one it was to replace
// still runs. Without one the new containers may be all that serves: nothing is removed.
// A rollout whose cleanup already failed once names the containers to remove, and only those
// go. A rollout that was already draining goes forward instead (finishDrain).
// It returns false when the daemon failed it, so that a later start can finish the work.
func (e *Executor) reconcile(ctx context.Context, r db.InterruptedRollout) (done bool) {
	log := func(line string) {
		slog.Warn(line, "job", r.JobID, "project", r.Project, "service", r.Service)
		if err := db.AppendLog(db.LogPath(e.dataDir, r.JobID), line); err != nil {
			slog.Warn("append log failed", "job", r.JobID, "err", err)
		}
	}
	keep := func(why string) { log("[reconcile] Nothing removed: " + why) }

	if r.Draining {
		return e.finishDrain(ctx, r, log, keep)
	}
	if len(r.Containers) == 0 && len(r.Leftovers) == 0 {
		keep("no container ran before the interrupted rollout")
		return true
	}
	// Leftovers of a first deploy have no old container to wait for: they failed, so they go.
	if len(r.Containers) > 0 {
		created, err := e.awaitOld(ctx, r)
		if err != nil {
			keep(err.Error())
			return errors.Is(err, errNoOldContainer)
		}
		if created == 0 {
			keep("the interrupted rollout left no new container")
			return true
		}
	}

	var left []string
	var err error
	if len(r.Leftovers) > 0 {
		log(fmt.Sprintf("[reconcile] Removing the containers of %s that the cleanup of the failed rollout left", r.Service))
		left, err = steps.RemoveLeftovers(ctx, e.docker, r.Project, r.Service, r.Leftovers, "the cleanup of the failed rollout did not finish", log, e.reportTo(r.JobID, log))
	} else {
		log(fmt.Sprintf("[reconcile] Rolling %s back to the containers that ran before the interrupted rollout", r.Service))
		left, err = steps.RollBackTo(ctx, e.docker, r.Project, r.Service, r.Containers, "the server was killed during the rollout", log, e.reportTo(r.JobID, log))
	}
	if len(left) > 0 {
		r.Leftovers = left
		if err := e.store.UpdateRollout(r.JobID, r.Rollout); err != nil {
			slog.Error("reconcile: store the containers left", "job", r.JobID, "err", err)
		}
	}
	return err == nil
}

// finishDrain stops and removes the containers r's rollout was replacing, once a container
// that is not one of them runs healthy: every new one had passed before the drain began, but a
// host reboot brings both sets back. Without a healthy new one nothing is removed.
func (e *Executor) finishDrain(ctx context.Context, r db.InterruptedRollout, log, keep func(string)) (done bool) {
	old, err := e.awaitNew(ctx, r)
	if err != nil {
		keep(err.Error())
		return errors.Is(err, errNoNewContainer)
	}
	if len(old) == 0 {
		return true
	}
	log(fmt.Sprintf("[reconcile] Finishing the drain of %s: a new container is healthy", r.Service))
	return steps.DrainOld(ctx, e.docker, old, log) == nil
}

// errNoNewContainer: the daemon answered, and no container started by the rollout is healthy.
var errNoNewContainer = errors.New("no new container is running and healthy")

// awaitNew waits until a container that did not run before the rollout runs and is healthy, or
// has no healthcheck, and returns the containers that did run before it and still exist. It
// returns none at once when all of them are gone, and fails when no new one gets there within
// reconcileWait.
func (e *Executor) awaitNew(ctx context.Context, r db.InterruptedRollout) (old []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, reconcileWait)
	defer cancel()
	for {
		old, healthy, lerr := e.drainState(ctx, r)
		switch {
		case lerr != nil:
			// A lookup the deadline cut off says less than the answer before it.
			if err == nil || ctx.Err() == nil {
				err = lerr
			}
		case len(old) == 0:
			return nil, nil
		case healthy:
			return old, nil
		default:
			err = fmt.Errorf("%w (still to stop: %s)", errNoNewContainer, shortIDs(old))
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(reconcilePoll):
		}
	}
}

// drainState reads which containers that ran before the rollout still exist, and whether
// one that did not runs healthy.
func (e *Executor) drainState(ctx context.Context, r db.InterruptedRollout) (old []string, healthy bool, err error) {
	all, err := dockerpkg.ListServiceContainers(ctx, e.docker, r.Project, r.Service)
	if err != nil {
		return nil, false, err
	}
	var fresh []string
	for _, c := range all {
		switch {
		case slices.Contains(r.Containers, c.ID):
			old = append(old, c.ID)
		case c.State == "running":
			fresh = append(fresh, c.ID)
		}
	}
	if len(old) == 0 {
		return nil, false, nil
	}
	for _, id := range fresh {
		detail, ierr := dockerpkg.InspectContainer(ctx, e.docker, id)
		if ierr != nil {
			err = ierr
			continue
		}
		if detail.Health == "" || detail.Health == "healthy" {
			return old, true, nil
		}
	}
	return old, false, err
}

// errNoOldContainer: the daemon answered, and no container to go back to runs.
var errNoOldContainer = errors.New("no container that ran before the interrupted rollout")

// awaitOld waits until a container that ran before the rollout runs, and returns how many
// containers of the service are not among those. It fails when none is left on the
// daemon, or none runs within reconcileWait.
func (e *Executor) awaitOld(ctx context.Context, r db.InterruptedRollout) (left int, err error) {
	ctx, cancel := context.WithTimeout(ctx, reconcileWait)
	defer cancel()
	for {
		all, lerr := dockerpkg.ListServiceContainers(ctx, e.docker, r.Project, r.Service)
		if lerr != nil {
			// A lookup the deadline cut off says less than the answer before it.
			if err == nil || ctx.Err() == nil {
				err = lerr
			}
		} else {
			old, running := 0, false
			for _, c := range all {
				if slices.Contains(r.Containers, c.ID) {
					old++
					running = running || c.State == "running"
				}
			}
			if running {
				return len(all) - old, nil
			}
			if old == 0 {
				return 0, fmt.Errorf("%w exists any more (%s)", errNoOldContainer, shortIDs(r.Containers))
			}
			err = fmt.Errorf("%w runs (%s)", errNoOldContainer, shortIDs(r.Containers))
		}
		select {
		case <-ctx.Done():
			return 0, err
		case <-time.After(reconcilePoll):
		}
	}
}

func shortIDs(ids []string) string {
	short := make([]string, len(ids))
	for i, id := range ids {
		short[i] = id[:min(12, len(id))]
	}
	return strings.Join(short, ", ")
}
