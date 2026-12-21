package steps

import (
	"context"
	"slices"
	"testing"

	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

// supersededFixture is a service with one old replica on image "old" and a compose that
// brings up one healthy new replica on image "new".
func supersededFixture(t *testing.T, old docker.Image) (*dockertest.Fake, composeRunner) {
	t.Helper()
	fastTiming(t)
	f := newFake("new1")
	f.AddImage(old)
	f.AddImage(docker.Image{ID: "new", RepoTags: []string{"reg/app:v2"}})
	f.AddContainer(docker.Container{ID: "old1", State: "running", ImageID: "old", Labels: serviceLabels})
	compose := func(context.Context, string, []string, ...string) ([]byte, error) {
		f.AddContainer(docker.Container{ID: "new1", State: "running", ImageID: "new", Labels: serviceLabels})
		return nil, nil
	}
	return f, compose
}

var serviceLabels = map[string]string{
	"com.docker.compose.project": "proj",
	"com.docker.compose.service": "web",
}

// A reused tag moves to the new image on the pull and leaves the old one untagged: the
// drained container was its last user, so it goes with the container.
func TestRollout_RemovesTheUntaggedImageTheDrainedContainerRan(t *testing.T) {
	f, compose := supersededFixture(t, docker.Image{ID: "old"})
	if err := runRollout(t, context.Background(), f, compose); err != nil {
		t.Fatalf("rollout = %v", err)
	}
	if got, want := f.RemovedImages(), []string{"old"}; !slices.Equal(got, want) {
		t.Errorf("removed images = %v, want %v", got, want)
	}
}

// An image that still carries a tag is a rollback target; the keep count owns it.
func TestRollout_KeepsTheTaggedImageOfTheDrainedContainer(t *testing.T) {
	f, compose := supersededFixture(t, docker.Image{ID: "old", RepoTags: []string{"reg/app:v1"}})
	if err := runRollout(t, context.Background(), f, compose); err != nil {
		t.Fatalf("rollout = %v", err)
	}
	if got := f.RemovedImages(); len(got) != 0 {
		t.Errorf("removed images = %v, want none", got)
	}
}

// Another container (any project) on the old image keeps it.
func TestRollout_KeepsAnImageAnotherContainerUses(t *testing.T) {
	f, compose := supersededFixture(t, docker.Image{ID: "old"})
	f.AddContainer(docker.Container{ID: "other", State: "exited", ImageID: "old"})
	if err := runRollout(t, context.Background(), f, compose); err != nil {
		t.Fatalf("rollout = %v", err)
	}
	if got := f.RemovedImages(); len(got) != 0 {
		t.Errorf("removed images = %v, want none", got)
	}
}

// A drain that failed leaves the old container serving, so its image stays.
func TestRollout_KeepsTheOldImageWhenTheDrainFails(t *testing.T) {
	f, compose := supersededFixture(t, docker.Image{ID: "old"})
	f.OnStop = func(context.Context, string) error { return context.DeadlineExceeded }
	if err := runRollout(t, context.Background(), f, compose); err == nil {
		t.Fatal("rollout succeeded although the old container would not stop")
	}
	if got := f.RemovedImages(); len(got) != 0 {
		t.Errorf("removed images = %v, want none", got)
	}
}
