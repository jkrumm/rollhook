package steps

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

// startsLater reports id as created, with no health status, until its third inspect: the
// daemon sets a health status only when a container starts.
type startsLater struct {
	*dockertest.Fake
	id    string
	calls atomic.Int32
}

func (s *startsLater) InspectContainer(ctx context.Context, id string) (docker.ContainerDetail, error) {
	d, err := s.Fake.InspectContainer(ctx, id)
	if id != s.id {
		return d, err
	}
	if s.calls.Add(1) < 3 {
		d.State, d.Health = "created", ""
	} else {
		d.State, d.Health = "running", "healthy"
	}
	return d, err
}

// A second compose run that recreates the service during a rollout adds a container that is
// not started yet. That is not a service without a healthcheck, and it is not rolled back.
func TestRollout_AwaitsAContainerThatIsNotStartedYet(t *testing.T) {
	fastTiming(t)
	f := newFake("new1")
	add(f, "old1", "running")
	api := &startsLater{Fake: f, id: "new2"}

	err := rollout(context.Background(), api, func(context.Context, string, []string, ...string) ([]byte, error) {
		add(f, "new1", "running")
		add(f, "new2", "created")
		return nil, nil
	}, testStack(t), "web", "app:v2", 2000, 0, func(string) {}, Hooks{})
	if err != nil {
		t.Fatalf("rollout: %v", err)
	}
	if removed := f.Removed(); !slices.Equal(removed, []string{"old1"}) {
		t.Errorf("removed = %v, want only old1", removed)
	}
}
