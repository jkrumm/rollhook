package steps

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

// newFake returns an empty daemon; the containers it holds are web replicas of project proj.
func newFake(healthy ...string) *dockertest.Fake {
	f := dockertest.New()
	for _, id := range healthy {
		f.SetHealth(id, "healthy")
	}
	return f
}

func add(f *dockertest.Fake, id, state string) {
	f.AddContainer(docker.Container{ID: id, State: state, Labels: map[string]string{
		"com.docker.compose.project": "proj",
		"com.docker.compose.service": "web",
	}})
}

func fastTiming(t *testing.T) {
	t.Helper()
	oi, oa, oh := newContainerPollInterval, newContainerPollAttempts, healthPollInterval
	newContainerPollInterval, newContainerPollAttempts, healthPollInterval = 5*time.Millisecond, 3, 5*time.Millisecond
	t.Cleanup(func() { newContainerPollInterval, newContainerPollAttempts, healthPollInterval = oi, oa, oh })
}

// testStack is project proj, started from one compose file.
func testStack(t *testing.T) composecheck.Stack {
	t.Helper()
	return composecheck.Stack{Project: "proj", ConfigFiles: []string{t.TempDir() + "/compose.yml"}}
}

func runRollout(t *testing.T, ctx context.Context, f *dockertest.Fake, compose composeRunner) error {
	t.Helper()
	return rollout(ctx, f, compose, testStack(t), "web", "app:v2", 2000, 0, func(string) {}, Hooks{})
}

func TestRollout_RollsBackNewContainersOnFailure(t *testing.T) {
	fastTiming(t)

	tests := []struct {
		name    string
		compose func(f *dockertest.Fake, cancel context.CancelFunc) composeRunner
		wantErr string
	}{
		{
			name: "compose up fails part-way",
			compose: func(f *dockertest.Fake, _ context.CancelFunc) composeRunner {
				return func(context.Context, string, []string, ...string) ([]byte, error) {
					add(f, "new1", "created") // created before the failure
					return []byte("boom"), errors.New("exit 1")
				}
			},
			wantErr: "docker compose up --scale failed",
		},
		{
			name: "poll times out",
			compose: func(f *dockertest.Fake, _ context.CancelFunc) composeRunner {
				return func(context.Context, string, []string, ...string) ([]byte, error) {
					add(f, "new1", "running") // only 1 of 2 expected
					return nil, nil
				}
			},
			wantErr: "scale-up produced only",
		},
		{
			name: "context cancelled while waiting for health",
			compose: func(f *dockertest.Fake, cancel context.CancelFunc) composeRunner {
				return func(context.Context, string, []string, ...string) ([]byte, error) {
					add(f, "new1", "running")
					add(f, "new2", "running")
					cancel()
					return nil, nil
				}
			},
			wantErr: "context canceled",
		},
		{
			name: "one replica unhealthy",
			compose: func(f *dockertest.Fake, _ context.CancelFunc) composeRunner {
				return func(context.Context, string, []string, ...string) ([]byte, error) {
					add(f, "new1", "running")
					add(f, "new2", "running")
					f.SetHealth("new1", "healthy")
					f.SetHealth("new2", "unhealthy")
					return nil, nil
				}
			},
			wantErr: "unhealthy",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake()
			add(f, "old1", "running")
			add(f, "old2", "running")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			err := runRollout(t, ctx, f, tt.compose(f, cancel))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
			if slices.Contains(f.Removed(), "old1") || slices.Contains(f.Removed(), "old2") {
				t.Errorf("old containers must be untouched on failure, removed = %v", f.Removed())
			}
			for _, c := range f.Containers() {
				if strings.HasPrefix(c.ID, "new") {
					t.Errorf("new container %s was not rolled back", c.ID)
				}
			}
		})
	}
}

func TestRollout_SuccessDoesNotRollBack(t *testing.T) {
	fastTiming(t)
	f := newFake("new1", "new2")
	add(f, "old1", "running")
	add(f, "old2", "running")
	add(f, "stale", "exited")

	var composeArgs []string
	err := runRollout(t, context.Background(), f, func(_ context.Context, _ string, _ []string, args ...string) ([]byte, error) {
		composeArgs = args
		add(f, "new1", "running")
		add(f, "new2", "running")
		return nil, nil
	})
	if err != nil {
		t.Fatalf("rollout: %v", err)
	}

	// Stale exited container must not inflate the scale target: 2 running -> 4.
	// --no-deps and the trailing service name keep compose off sibling services.
	want := []string{"up", "-d", "--no-deps", "--no-recreate", "--pull", "never", "--scale", "web=4", "web"}
	if got := composeArgs[max(0, len(composeArgs)-len(want)):]; !slices.Equal(got, want) {
		t.Errorf("compose args = %v, want them to end with %v", composeArgs, want)
	}
	removed := f.Removed()
	slices.Sort(removed)
	if want := []string{"old1", "old2", "stale"}; !slices.Equal(removed, want) {
		t.Errorf("removed = %v, want %v (old drained, stale cleaned, new kept)", removed, want)
	}
}

func TestRollout_ReplicasWaitInParallel(t *testing.T) {
	fastTiming(t)
	healthPollInterval = 50 * time.Millisecond

	f := newFake()
	for _, id := range []string{"o1", "o2", "o3"} {
		add(f, id, "running")
	}
	// Each replica turns healthy on its fifth inspect, so the wait is paced by the rollout's
	// own 50 ms polls: sequential waiting for six replicas takes ~1.2 s, past the 700 ms
	// per-deploy budget; parallel waiting takes ~200 ms and passes.
	api := &healthOnInspect{Fake: f, n: 5, seen: map[string]int{}}

	start := time.Now()
	err := rollout(context.Background(), api, func(context.Context, string, []string, ...string) ([]byte, error) {
		for _, id := range []string{"n1", "n2", "n3", "n4", "n5", "n6"} {
			add(f, id, "running")
		}
		return nil, nil
	}, testStack(t), "web", "app:v2", 700, 0, func(string) {}, Hooks{})
	if err != nil {
		t.Fatalf("rollout: %v", err)
	}
	if time.Since(start) > 700*time.Millisecond {
		t.Errorf("took %s, replicas should be awaited concurrently", time.Since(start))
	}
}

func TestRollout_DrainDelay(t *testing.T) {
	fastTiming(t)
	const delay = 150 * time.Millisecond

	run := func(ctx context.Context, f *dockertest.Fake) error {
		compose := func(context.Context, string, []string, ...string) ([]byte, error) {
			add(f, "new1", "running")
			return nil, nil
		}
		return rollout(ctx, f, compose, testStack(t), "web", "app:v2", 2000, int(delay/time.Millisecond), func(string) {}, Hooks{})
	}

	t.Run("old container is drained only after the delay", func(t *testing.T) {
		f := newFake("new1")
		add(f, "old1", "running")

		start := time.Now()
		if err := run(context.Background(), f); err != nil {
			t.Fatalf("rollout: %v", err)
		}
		if elapsed := time.Since(start); elapsed < delay {
			t.Errorf("rollout took %s, want at least %s before draining", elapsed, delay)
		}
		if !slices.Contains(f.Stopped(), "old1") {
			t.Errorf("old1 must be stopped after the delay, stopped = %v", f.Stopped())
		}
	})

	t.Run("first deploy does not wait", func(t *testing.T) {
		f := newFake("new1")

		start := time.Now()
		if err := run(context.Background(), f); err != nil {
			t.Fatalf("rollout: %v", err)
		}
		if elapsed := time.Since(start); elapsed >= delay {
			t.Errorf("first deploy took %s, must not wait for the drain delay", elapsed)
		}
	})

	t.Run("cancel during the delay rolls back new containers", func(t *testing.T) {
		f := newFake("new1")
		add(f, "old1", "running")
		ctx, cancel := context.WithTimeout(context.Background(), delay/3)
		defer cancel()

		err := run(ctx, f)
		if err == nil || !strings.Contains(err.Error(), "context deadline exceeded") {
			t.Fatalf("err = %v, want context deadline exceeded", err)
		}
		if slices.Contains(f.Stopped(), "old1") || slices.Contains(f.Removed(), "old1") {
			t.Errorf("old1 must be untouched, stopped = %v removed = %v", f.Stopped(), f.Removed())
		}
		if !slices.Contains(f.Removed(), "new1") {
			t.Errorf("new1 must be rolled back, removed = %v", f.Removed())
		}
	})
}

// healthOnInspect is a daemon whose containers turn healthy on their nth inspect.
type healthOnInspect struct {
	*dockertest.Fake
	n    int
	mu   sync.Mutex
	seen map[string]int
}

func (h *healthOnInspect) InspectContainer(ctx context.Context, id string) (docker.ContainerDetail, error) {
	h.mu.Lock()
	h.seen[id]++
	if h.seen[id] == h.n {
		h.SetHealth(id, "healthy")
	}
	h.mu.Unlock()
	return h.Fake.InspectContainer(ctx, id)
}
