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

// Reconcile rolls each service whose rollout a crash cut off back to the containers that
// ran before it. It returns at once: the work is the first entry of the job queue, so a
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
		// Every new container was healthy, and the daemon finishes the stops it was sent: an
		// old container that still runs may be on its way out.
		keep("the new containers were healthy and the old ones were being stopped")
		return true
	}
	if len(r.Containers) == 0 {
		keep("no container ran before the interrupted rollout")
		return true
	}
	left, err := e.awaitOld(ctx, r)
	if err != nil {
		keep(err.Error())
		return errors.Is(err, errNoOldContainer)
	}
	if left == 0 {
		keep("the interrupted rollout left no new container")
		return true
	}
	log(fmt.Sprintf("[reconcile] Rolling %s back to the containers that ran before the interrupted rollout", r.Service))
	return steps.RollBackTo(e.docker, r.Project, r.Service, r.Containers, "the server was killed during the rollout", log, e.reportTo(r.JobID, log)) == nil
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
		all, err := dockerpkg.ListServiceContainers(ctx, e.docker, r.Project, r.Service)
		if err == nil {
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
