package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// deployCrash is a server whose jobs run the real rollout against the fake daemon: a
// docker-compose that does nothing is on PATH, and scaleUp stands for what it started.
func deployCrash(t *testing.T, scaleUp func(f *deployFixture, cli *dockertest.Fake), onDrain func(cli *dockertest.Fake) error) (*deployFixture, *crash) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker-compose"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	oldWait, oldPoll := reconcileWait, reconcilePoll
	reconcileWait, reconcilePoll = 100*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { reconcileWait, reconcilePoll = oldWait, oldPoll })

	var f *deployFixture
	f = newDeployFixture(t, true, func(ctx context.Context, api dockerpkg.API, stack composecheck.Stack, service, image string, health, drain int, log func(string), hooks steps.Hooks) error {
		started, draining := hooks.Started, hooks.Draining
		hooks.Started = func(ids []string) error {
			err := started(ids)
			scaleUp(f, f.e.docker.(*dockertest.Fake))
			return err
		}
		hooks.Draining = func() error {
			if err := onDrain(f.e.docker.(*dockertest.Fake)); err != nil {
				return err
			}
			return draining()
		}
		return steps.Rollout(ctx, api, stack, service, image, health, drain, log, hooks)
	})
	return f, &crash{e: f.e, cli: f.e.docker.(*dockertest.Fake)}
}

// startAgain is the next start of the server.
func (c *crash) startAgain(t *testing.T) {
	t.Helper()
	c.e.queue = NewQueue(context.Background())
	c.e.Reconcile(c.e.store.MarkInterruptedJobsFailed())
	if !c.e.Drain(5 * time.Second) {
		t.Fatal("the reconcile did not finish")
	}
}

func startNew(health string) func(*deployFixture, *dockertest.Fake) {
	return func(_ *deployFixture, cli *dockertest.Fake) {
		c := &crash{cli: cli}
		c.web("running", "new1")
		cli.SetHealth("new1", health)
	}
}

// A removal the daemon refused is tried again by the next start, for that container only.
func TestCleanup_AFailedOneIsRetriedAfterARestart(t *testing.T) {
	f, c := deployCrash(t, startNew("unhealthy"), func(*dockertest.Fake) error { return nil })
	refuse := func(string) error { return errors.New("removal refused") }
	c.cli.OnRemove = refuse

	job, _ := f.submit(t)
	if job.Failure == nil || job.Failure.Kind != db.FailureUnhealthy {
		t.Fatalf("job = %+v, want failed as unhealthy", job.Failure)
	}
	c.web("running", "person1")

	// A start whose retry is refused too keeps the list for the one after it.
	c.startAgain(t)
	if got := c.left(); !slices.Equal(got, []string{"new1", "person1", "web1"}) {
		t.Fatalf("containers left = %v, want all while the daemon refuses", got)
	}
	c.cli.OnRemove = nil
	c.startAgain(t)
	if got := c.left(); !slices.Equal(got, []string{"person1", "web1"}) {
		t.Errorf("containers left = %v, want the old one and the one a person started", got)
	}
	if again := f.store.MarkInterruptedJobsFailed(); len(again) != 0 {
		t.Errorf("a further start returned %+v, want nothing", again)
	}
	if got, err := f.store.Get(job.ID); err != nil || got.Failure == nil || got.Failure.Kind != db.FailureUnhealthy {
		t.Errorf("job = %+v, %v; the restart must not change its failure", got, err)
	}
}

// A daemon that does not even list the containers leaves the rollout stored: with the new
// containers it had found, or, when it had found none, as after a crash.
func TestCleanup_AFailedListKeepsTheRolloutStored(t *testing.T) {
	down := errors.New("daemon down")
	t.Run("new containers known", func(t *testing.T) {
		f, c := deployCrash(t, startNew("healthy"), func(cli *dockertest.Fake) error { cli.ListErr = down; return down })
		f.submit(t)
		c.cli.ListErr = nil
		c.web("running", "person1")
		c.startAgain(t)
		if got := c.left(); !slices.Equal(got, []string{"person1", "web1"}) {
			t.Errorf("containers left = %v, want the old one and the one a person started", got)
		}
	})
	t.Run("new containers unknown", func(t *testing.T) {
		f, c := deployCrash(t, func(f *deployFixture, cli *dockertest.Fake) {
			startNew("healthy")(f, cli)
			cli.ListErr = down
		}, func(*dockertest.Fake) error { return nil })
		f.submit(t)
		c.cli.ListErr = nil
		c.startAgain(t)
		if got := c.left(); !slices.Equal(got, []string{"web1"}) {
			t.Errorf("containers left = %v, want only the old one", got)
		}
	})
}

// The first deploy of a service has no old container to go back to; what its failed cleanup
// left goes all the same.
func TestReconcile_LeftoversOfAFirstDeployGo(t *testing.T) {
	c := newCrash(t, &db.Rollout{Project: "shop", Service: "web", Leftovers: []string{"new1"}})
	c.web("running", "new1", "person1")
	c.restart(t)
	if got := c.left(); !slices.Equal(got, []string{"person1"}) {
		t.Errorf("containers left = %v, want only person1", got)
	}
}

// Leftovers may be all that serves by now: without a running old container they stay.
func TestReconcile_LeftoversStayWithoutARunningOldContainer(t *testing.T) {
	r := rolloutOf("old1")
	r.Leftovers = []string{"new1"}
	c := newCrash(t, r)
	c.web("running", "new1")
	c.restart(t)
	if got := c.left(); !slices.Equal(got, []string{"new1"}) {
		t.Errorf("containers left = %v, want new1", got)
	}
}

// An older job's rollout is still stored when a later one is killed in its drain. The next
// start must not roll the service back to the older one's containers.
func TestReconcile_AnOlderStoredRolloutDoesNotUndoALaterDrain(t *testing.T) {
	c := newCrash(t, rolloutOf("old1"))
	c.web("running", "old1", "new2")
	c.cli.SetHealth("new2", "healthy")

	compose := filepath.Join(t.TempDir(), "compose.yml")
	content := "services: {web: {image: '${IMAGE_TAG:-registry.example.com/org/myapp:v1}', healthcheck: {test: [CMD, 'true']}}}\n"
	if err := os.WriteFile(compose, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c.cli.AddContainer(dockerpkg.Container{ID: "app", Image: "registry.example.com/org/myapp:v1", State: "exited", Labels: map[string]string{
		"com.docker.compose.project": "shop", "com.docker.compose.service": "web", "com.docker.compose.project.config_files": compose,
	}})
	var stored []db.InterruptedRollout
	c.e.rollout = func(_ context.Context, _ dockerpkg.API, _ composecheck.Stack, _, _ string, _, _ int, _ func(string), hooks steps.Hooks) error {
		if err := errors.Join(hooks.Started([]string{"old1"}), hooks.Draining()); err != nil {
			t.Error(err)
		}
		stored = c.e.store.MarkInterruptedJobsFailed() // killed here
		return nil
	}
	if err := c.e.Submit(t.Context(), NewJob(deployImage)); err != nil {
		t.Fatal(err)
	}
	c.e.Drain(5 * time.Second)

	c.e.queue = NewQueue(context.Background())
	c.e.Reconcile(stored)
	c.e.Drain(5 * time.Second)
	left := c.left()
	if !slices.Contains(left, "new2") || slices.Contains(left, "old1") {
		t.Errorf("containers left = %v, want new2 and not old1", left)
	}
}

// slowList answers the first container list and lets the deadline cut the next one.
type slowList struct {
	*dockertest.Fake
	lists int
}

func (s *slowList) ListContainers(ctx context.Context, opts dockerpkg.ListContainersOptions) ([]dockerpkg.Container, error) {
	if s.lists++; s.lists > 1 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.Fake.ListContainers(ctx, opts)
}

func TestReconcile_ACutLookupKeepsTheLastAnswer(t *testing.T) {
	c := newCrash(t, rolloutOf("old1"))
	c.web("exited", "old1")
	c.web("running", "new1")
	c.e.docker = &slowList{Fake: c.cli}
	log := c.restart(t)
	if want := "no container that ran before the interrupted rollout runs (old1)"; !strings.Contains(log, want) {
		t.Errorf("job log = %q, want %q in it", log, want)
	}
	if again := c.e.store.MarkInterruptedJobsFailed(); len(again) != 0 {
		t.Errorf("the next start returned %+v, want nothing: the daemon had answered", again)
	}
}

// slowPrune holds the image list of the prune until past the job's deadline.
type slowPrune struct {
	*dockertest.Fake
	wait time.Duration
}

func (s *slowPrune) ListImages(ctx context.Context, repo string) ([]dockerpkg.Image, error) {
	time.Sleep(s.wait)
	return s.Fake.ListImages(ctx, repo)
}

func TestRun_ALatePruneDoesNotRenameTheFailure(t *testing.T) {
	f := newDeployFixture(t, true, func(context.Context, dockerpkg.API, composecheck.Stack, string, string, int, int, func(string), steps.Hooks) error {
		return &steps.FailError{Kind: db.FailureUnhealthy, Err: errors.New("container new1 became unhealthy")}
	})
	f.e.timeout = 500 * time.Millisecond
	f.e.cfg.ImageKeepCount = 1
	f.e.docker = &slowPrune{Fake: f.e.docker.(*dockertest.Fake), wait: 600 * time.Millisecond}
	job, _ := f.submit(t)
	if job.Failure == nil || job.Failure.Kind != db.FailureUnhealthy {
		t.Errorf("failure = %+v, want unhealthy", job.Failure)
	}
	if job.Error == nil || *job.Error != "container new1 became unhealthy" {
		t.Errorf("error = %v, want the rollout's own", job.Error)
	}
}
