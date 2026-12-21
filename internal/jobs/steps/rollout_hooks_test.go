package steps

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

// The caller stores what it is told, so a crash can be cleaned up: the old containers before
// the first new one exists, the drain before the first old one is stopped.
func TestRollout_HooksComeBeforeTheStepTheyAnnounce(t *testing.T) {
	fastTiming(t)
	for _, healthy := range []bool{true, false} {
		f := newFake()
		add(f, "old2", "running")
		add(f, "old1", "running")
		add(f, "stale", "exited")

		var mu sync.Mutex // the old containers are stopped in parallel
		var events []string
		f.OnStop = func(context.Context, string) error {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, "stop")
			return nil
		}
		hooks := Hooks{
			Started: func(ids []string) error {
				if !slices.Equal(ids, []string{"old1", "old2"}) {
					t.Errorf("Started got %v, want the running containers", ids)
				}
				events = append(events, "started")
				return nil
			},
			Draining: func() error { events = append(events, "draining"); return nil },
		}
		err := rollout(context.Background(), f, scaleUp(f, healthy, &events), t.TempDir()+"/compose.yml", "web", "proj", "app:v2", 2000, 0, func(string) {}, hooks)
		if (err == nil) != healthy {
			t.Fatalf("healthy=%t: rollout = %v", healthy, err)
		}
		want := []string{"started", "scale up"}
		if healthy {
			want = append(want, "draining", "stop", "stop")
		}
		if !slices.Equal(events, want) {
			t.Errorf("healthy=%t: events = %v, want %v", healthy, events, want)
		}
	}
}

// A state that could not be stored must not be acted on: no new container without the old
// set, and no old one stopped while a crash would still roll back to it.
func TestRollout_AHookErrorStopsBeforeTheStep(t *testing.T) {
	fastTiming(t)
	errStore := errors.New("disk full")
	for name, hooks := range map[string]Hooks{
		"started":  {Started: func([]string) error { return errStore }},
		"draining": {Draining: func() error { return errStore }},
	} {
		f := newFake()
		add(f, "old1", "running")
		var events []string
		err := rollout(context.Background(), f, scaleUp(f, true, &events), t.TempDir()+"/compose.yml", "web", "proj", "app:v2", 2000, 0, func(string) {}, hooks)
		if !errors.Is(err, errStore) {
			t.Errorf("%s: rollout = %v, want the store's error", name, err)
		}
		if left := f.Containers(); len(left) != 1 || left[0].ID != "old1" {
			t.Errorf("%s: containers left = %+v, want only old1", name, left)
		}
		if slices.Contains(f.Stopped(), "old1") {
			t.Errorf("%s: the old container was stopped", name)
		}
	}
}

// scaleUp is a compose that adds two healthy containers, or fails before it creates one.
func scaleUp(f *dockertest.Fake, ok bool, events *[]string) composeRunner {
	return func(context.Context, string, []string, ...string) ([]byte, error) {
		*events = append(*events, "scale up")
		if !ok {
			return nil, errors.New("exit 1")
		}
		for _, id := range []string{"new1", "new2"} {
			add(f, id, "running")
			f.SetHealth(id, "healthy")
		}
		return nil, nil
	}
}
