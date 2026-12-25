package steps

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

func idsOn(f *dockertest.Fake) []string {
	ids := containerIDs(f.Containers())
	slices.Sort(ids)
	return ids
}

// A new container that dies while the proxy discovers it must not cost the old ones.
func TestRollout_AReplicaThatFailsInTheDrainDelayKeepsTheOldOnes(t *testing.T) {
	for name, tt := range map[string]struct {
		breakIt func(f *dockertest.Fake)
		kind    db.FailureKind
		is      error
	}{
		"exited":        {func(f *dockertest.Fake) { f.SetDetail("new2", "exited", 137, "") }, db.FailureExited, nil},
		"restarting":    {func(f *dockertest.Fake) { f.SetDetail("new2", "restarting", 1, "") }, db.FailureExited, nil},
		"unhealthy":     {func(f *dockertest.Fake) { f.SetHealth("new2", "unhealthy") }, db.FailureUnhealthy, nil},
		"restarted":     {func(f *dockertest.Fake) { f.SetHealth("new2", "starting") }, db.FailureUnhealthy, nil},
		"inspect fails": {func(f *dockertest.Fake) { f.InspectErrs = map[string]error{"new2": docker.ErrDaemonUnreachable} }, "", docker.ErrDaemonUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			fastTiming(t)
			f := newFake()
			add(f, "old1", "running")
			add(f, "old2", "running")
			var events []string
			draining := false
			log := func(line string) {
				if strings.Contains(line, "before draining old containers") {
					tt.breakIt(f)
				}
			}
			err := rollout(context.Background(), f, scaleUp(f, true, &events), testStack(t), "web", "app:v2", 2000, 10, log,
				Hooks{Draining: func() error { draining = true; return nil }})
			if err == nil || kindOfErr(err) != tt.kind {
				t.Fatalf("rollout = %v (kind %q), want kind %q", err, kindOfErr(err), tt.kind)
			}
			if tt.is != nil && !errors.Is(err, tt.is) {
				t.Errorf("rollout = %v, want it to keep %v", err, tt.is)
			}
			if draining {
				t.Error("the drain was announced")
			}
			if got := idsOn(f); !slices.Equal(got, []string{"old1", "old2"}) {
				t.Errorf("containers left = %v, want the old ones", got)
			}
			if slices.Contains(f.Stopped(), "old1") || slices.Contains(f.Stopped(), "old2") {
				t.Errorf("stopped %v, want no old one", f.Stopped())
			}
		})
	}
}

// A `compose run` container carries the labels of its service and is no replica of it.
func TestRollout_AOneOffContainerIsNoReplica(t *testing.T) {
	fastTiming(t)
	f := newFake("new1")
	add(f, "old1", "running")
	for id, state := range map[string]string{"task": "running", "done": "exited"} {
		f.AddContainer(docker.Container{ID: id, State: state, Labels: map[string]string{
			"com.docker.compose.project": "proj", "com.docker.compose.service": "web", "com.docker.compose.oneoff": "True",
		}})
	}
	var scale string
	err := runRollout(t, context.Background(), f, func(_ context.Context, _ string, _ []string, args ...string) ([]byte, error) {
		scale = args[slices.Index(args, "--scale")+1]
		f.AddContainer(docker.Container{ID: "new1", State: "running", Labels: map[string]string{
			"com.docker.compose.project": "proj", "com.docker.compose.service": "web", "com.docker.compose.oneoff": "False",
		}})
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scale != "web=2" {
		t.Errorf("scale = %s, want web=2: one replica runs", scale)
	}
	if got := idsOn(f); !slices.Equal(got, []string{"done", "new1", "task"}) {
		t.Errorf("containers left = %v, want the new replica and both one-offs", got)
	}
}

// removeCtx records the context state each removal starts with.
type removeCtx struct {
	*dockertest.Fake
	err error
}

func (r *removeCtx) RemoveContainer(ctx context.Context, id string) error {
	r.err = ctx.Err()
	return r.Fake.RemoveContainer(ctx, id)
}

func TestRollbackContainers_TheStopGetsItsGraceAndTheRemovalItsOwnTime(t *testing.T) {
	oldSlack := drainSlack
	drainSlack = 20 * time.Millisecond
	t.Cleanup(func() { drainSlack = oldSlack })

	t.Run("a long stop grace fits", func(t *testing.T) {
		f := newFake()
		f.SetStopTimeout("new1", 90*time.Second)
		var limit time.Duration
		f.OnStop = func(ctx context.Context, _ string) error {
			deadline, _ := ctx.Deadline()
			limit = time.Until(deadline)
			return nil
		}
		if _, err := rollbackContainers(context.Background(), f, []string{"new1"}, "test", func(string) {}); err != nil {
			t.Fatal(err)
		}
		if limit < 80*time.Second {
			t.Errorf("the stop had %s, want its grace of 90s and the slack", limit)
		}
	})
	t.Run("a stop that used up its time leaves the removal its own", func(t *testing.T) {
		f := &removeCtx{Fake: newFake()}
		f.SetStopTimeout("new1", 10*time.Millisecond)
		f.OnStop = func(ctx context.Context, _ string) error { <-ctx.Done(); return ctx.Err() }
		if _, err := rollbackContainers(context.Background(), f, []string{"new1"}, "test", func(string) {}); err != nil {
			t.Fatal(err)
		}
		if f.err != nil {
			t.Errorf("the removal began with a context that was over: %v", f.err)
		}
	})
}
