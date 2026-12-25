package jobs

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// crash is a server that was killed during a rollout and started again: the store holds
// the job it left running, the daemon the containers.
type crash struct {
	e   *Executor
	cli *dockertest.Fake
	job db.Job
}

// newCrash leaves a running job behind; rollout is what it had stored, nil for nothing.
func newCrash(t *testing.T, rollout *db.Rollout) *crash {
	t.Helper()
	oldWait, oldPoll := reconcileWait, reconcilePoll
	reconcileWait, reconcilePoll = 100*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { reconcileWait, reconcilePoll = oldWait, oldPoll })

	dataDir := t.TempDir()
	sqlDB, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	c := &crash{cli: dockertest.New(), job: NewJob(deployImage)}
	c.e = &Executor{docker: c.cli, store: db.NewStore(sqlDB), dataDir: dataDir, cfg: config.Config{DataDir: dataDir}, queue: NewQueue(context.Background())}

	if err := c.e.store.Insert(c.job); err != nil {
		t.Fatal(err)
	}
	if err := c.e.store.UpdateStatus(c.job.ID, db.StatusRunning, nil); err != nil {
		t.Fatal(err)
	}
	if rollout != nil {
		if err := c.e.store.UpdateRollout(c.job.ID, *rollout); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func (c *crash) container(id, state, project, service string) {
	c.cli.AddContainer(dockerpkg.Container{ID: id, State: state, Labels: map[string]string{
		"com.docker.compose.project": project,
		"com.docker.compose.service": service,
	}})
}

func (c *crash) web(state string, ids ...string) {
	for _, id := range ids {
		c.container(id, state, "shop", "web")
	}
}

// restart does what the server's start does, waits for the cleanup and returns the job's log.
// cutOff is the start after a crash: the rollouts it has to clean up.
func cutOff(s *db.Store) []db.InterruptedRollout {
	_, rollouts := s.MarkInterruptedJobsFailed()
	return rollouts
}

func (c *crash) restart(t *testing.T) string {
	t.Helper()
	c.e.Reconcile(cutOff(c.e.store))
	if !c.e.Drain(5 * time.Second) {
		t.Fatal("the reconcile did not finish")
	}
	got, err := c.e.store.Get(c.job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != db.StatusFailed || got.Failure == nil || got.Failure.Kind != db.FailureInterrupted {
		t.Errorf("job = %s / %+v, want failed with kind interrupted", got.Status, got.Failure)
	}
	log, err := os.ReadFile(db.LogPath(c.e.dataDir, c.job.ID))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(log)
}

func (c *crash) left() []string {
	var ids []string
	for _, ct := range c.cli.Containers() {
		ids = append(ids, ct.ID)
	}
	slices.Sort(ids)
	return ids
}

func rolloutOf(old ...string) *db.Rollout {
	return &db.Rollout{Project: "shop", Service: "web", Containers: old}
}

func drainingOf(old ...string) *db.Rollout {
	r := rolloutOf(old...)
	r.Draining = true
	return r
}

func TestReconcile(t *testing.T) {
	tests := []struct {
		name    string
		rollout *db.Rollout
		setup   func(c *crash)
		left    []string
		log     string // a part of the job log; "" is an empty log
	}{
		{
			name:    "old set alive and two new containers: the new ones go",
			rollout: rolloutOf("old1", "old2"),
			setup:   func(c *crash) { c.web("running", "old1", "old2", "new1", "new2") },
			left:    []string{"old1", "old2"},
			log:     "stopping new container new2",
		},
		{
			name:    "one of the old set alive: the new ones go, created ones too",
			rollout: rolloutOf("old1", "old2"),
			setup: func(c *crash) {
				c.web("running", "old1", "new1")
				c.web("exited", "old2")
				c.web("created", "new2")
			},
			left: []string{"old1", "old2"},
			log:  "stopping new container new1",
		},
		{
			name:    "old set gone: nothing goes",
			rollout: rolloutOf("old1"),
			setup:   func(c *crash) { c.web("running", "new1") },
			left:    []string{"new1"},
			log:     "Nothing removed: no container that ran before the interrupted rollout exists any more (old1)",
		},
		{
			name:    "old set stopped and staying so: nothing goes",
			rollout: rolloutOf("old1"),
			setup:   func(c *crash) { c.web("exited", "old1"); c.web("running", "new1") },
			left:    []string{"new1", "old1"},
			log:     "Nothing removed: no container that ran before the interrupted rollout runs (old1)",
		},
		{
			name:  "no stored set: nothing goes",
			setup: func(c *crash) { c.web("running", "old1", "new1") },
			left:  []string{"new1", "old1"},
		},
		{
			name:    "first deploy, nothing ran before: nothing goes",
			rollout: rolloutOf(),
			setup:   func(c *crash) { c.web("running", "new1") },
			left:    []string{"new1"},
			log:     "Nothing removed: no container ran before",
		},
		{
			name:    "killed during the drain, new one healthy: the drain is finished",
			rollout: drainingOf("old1"),
			setup:   func(c *crash) { c.web("running", "old1", "new1"); c.cli.SetHealth("new1", "healthy") },
			left:    []string{"new1"},
			log:     "Draining old container old1",
		},
		{
			name:    "killed during the drain, new one without healthcheck: the drain is finished",
			rollout: drainingOf("old1"),
			setup:   func(c *crash) { c.web("exited", "old1"); c.web("running", "new1"); c.cli.SetHealth("new1", "") },
			left:    []string{"new1"},
			log:     "Draining old container old1",
		},
		{
			name:    "killed during the drain, new one not healthy: both stay",
			rollout: drainingOf("old1"),
			setup:   func(c *crash) { c.web("running", "old1", "new1"); c.cli.SetHealth("new1", "unhealthy") },
			left:    []string{"new1", "old1"},
			log:     "Nothing removed: no new container is running and healthy (still to stop: old1)",
		},
		{
			name:    "killed during the drain, old one already gone: nothing to do",
			rollout: drainingOf("old1"),
			setup:   func(c *crash) { c.web("running", "new1") },
			left:    []string{"new1"},
		},
		{
			name:    "killed before the scale-up: nothing to remove",
			rollout: rolloutOf("old1"),
			setup:   func(c *crash) { c.web("running", "old1") },
			left:    []string{"old1"},
			log:     "left no new container",
		},
		{
			name:    "containers of another service or project are untouched",
			rollout: rolloutOf("old1"),
			setup: func(c *crash) {
				c.web("running", "old1", "new1")
				c.container("worker", "running", "shop", "worker")
				c.container("blog", "running", "blog", "web")
			},
			left: []string{"blog", "old1", "worker"},
			log:  "stopping new container new1",
		},
		{
			name:    "daemon unreachable: nothing goes",
			rollout: rolloutOf("old1"),
			setup: func(c *crash) {
				c.web("running", "old1", "new1")
				c.cli.ListErr = errors.New("daemon down")
			},
			left: []string{"new1", "old1"},
			log:  "daemon down",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCrash(t, tt.rollout)
			tt.setup(c)
			log := c.restart(t)
			if got := c.left(); !slices.Equal(got, tt.left) {
				t.Errorf("containers left = %v, want %v", got, tt.left)
			}
			if !strings.Contains(log, tt.log) || (tt.log == "" && log != "") {
				t.Errorf("job log = %q, want %q in it", log, tt.log)
			}
			for _, id := range c.cli.Removed() {
				if !slices.Contains(c.cli.Stopped(), id) {
					t.Errorf("%s was removed without a stop", id)
				}
			}
		})
	}
}

// A cleanup that a shutdown cut off or the daemon refused is taken up by the next start, once.
func TestReconcile_AnUnfinishedCleanupIsTakenUpAgain(t *testing.T) {
	tests := map[string]struct {
		breakIt func(c *crash)
		mend    func(c *crash)
	}{
		"shutdown": {
			breakIt: func(c *crash) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				c.e.queue = NewQueue(ctx)
				c.cli.SetState("old1", "exited")
			},
			mend: func(c *crash) { c.cli.SetState("old1", "running") },
		},
		"remove refused": {
			breakIt: func(c *crash) { c.cli.OnRemove = func(string) error { return errors.New("removal refused") } },
			mend:    func(c *crash) { c.cli.OnRemove = nil },
		},
		"list refused": {
			breakIt: func(c *crash) { c.cli.ListErr = errors.New("daemon down") },
			mend:    func(c *crash) { c.cli.ListErr = nil },
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c := newCrash(t, rolloutOf("old1"))
			c.web("running", "old1", "new1")
			tt.breakIt(c)
			c.restart(t)
			if got := c.left(); len(got) != 2 {
				t.Fatalf("containers left = %v, want both", got)
			}

			tt.mend(c)
			c.e.queue = NewQueue(context.Background())
			c.restart(t)
			if got := c.left(); !slices.Equal(got, []string{"old1"}) {
				t.Errorf("containers left = %v, want only old1", got)
			}
			if again := cutOff(c.e.store); len(again) != 0 {
				t.Errorf("a third start returned %+v, want nothing", again)
			}
		})
	}
}

// After a host reboot the new container needs a moment to pass its healthcheck again.
func TestReconcile_WaitsForTheNewContainerBeforeFinishingTheDrain(t *testing.T) {
	c := newCrash(t, drainingOf("old1"))
	reconcileWait = 5 * time.Second
	c.web("running", "old1", "new1")
	time.AfterFunc(50*time.Millisecond, func() { c.cli.SetHealth("new1", "healthy") })
	c.restart(t)
	if got := c.left(); !slices.Equal(got, []string{"new1"}) {
		t.Errorf("containers left = %v, want only new1", got)
	}
}

// After a host reboot the daemon may start RollHook first: the old containers come up later.
func TestReconcile_WaitsForTheOldContainersToComeUp(t *testing.T) {
	c := newCrash(t, rolloutOf("old1"))
	reconcileWait = 5 * time.Second
	c.web("exited", "old1")
	c.web("running", "new1")
	time.AfterFunc(50*time.Millisecond, func() { c.cli.SetState("old1", "running") })
	c.restart(t)
	if got := c.left(); !slices.Equal(got, []string{"old1"}) {
		t.Errorf("containers left = %v, want only old1", got)
	}
}

// A deploy that arrives while the cleanup runs starts after it: its own new containers are
// not in the stored set either.
func TestReconcile_ADeployWaitsForIt(t *testing.T) {
	c := newCrash(t, rolloutOf("old1"))
	c.web("running", "old1", "new1")
	stopping, release := make(chan struct{}), make(chan struct{})
	c.cli.OnStop = func(context.Context, string) error {
		close(stopping)
		<-release
		return nil
	}
	c.e.Reconcile(cutOff(c.e.store))
	<-stopping

	ran := make(chan []string, 1)
	if err := c.e.queue.Enqueue(func(context.Context) { ran <- c.left() }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ran:
		t.Fatal("a job ran while the cleanup was still stopping containers")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if got := <-ran; !slices.Equal(got, []string{"old1"}) {
		t.Errorf("the job found %v, want only old1", got)
	}
}

// The job row follows the rollout, so a crash at any point leaves what the next start needs.
func TestExecute_StoresTheRollout(t *testing.T) {
	for _, draining := range []bool{false, true} {
		var f *deployFixture
		var got []db.InterruptedRollout
		f = newDeployFixture(t, true, func(_ context.Context, _ dockerpkg.API, _ composecheck.Stack, _, _ string, _, _ int, _ func(string), hooks steps.Hooks) error {
			err := hooks.Started([]string{"web1"})
			if draining {
				err = errors.Join(err, hooks.Draining())
			}
			// What a start would find if the server were killed here.
			got = cutOff(f.store)
			return err
		})
		job, _ := f.submit(t)
		if len(got) != 1 || got[0].JobID != job.ID || got[0].Project != "shop" || got[0].Service != "web" ||
			!slices.Equal(got[0].Containers, []string{"web1"}) || got[0].Draining != draining {
			t.Errorf("draining=%t: stored rollout = %+v", draining, got)
		}
		if after := cutOff(f.store); len(after) != 0 {
			t.Errorf("draining=%t: a finished job leaves %+v to clean up", draining, after)
		}
	}
}
