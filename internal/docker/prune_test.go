package docker_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

func image(id string, created int64, tags ...string) docker.Image {
	return docker.Image{ID: id, RepoTags: tags, Created: created}
}

func TestPruneImages_KeepsNewestAndInUse(t *testing.T) {
	f := dockertest.New()
	for _, img := range []docker.Image{
		image("i1", 100, "reg/app:v1"),
		image("i2", 200, "reg/app:v2"),
		image("i3", 300, "reg/app:v3"),
		image("i4", 400, "reg/app:v4"),
		image("i5", 500, "reg/app:v5"),
		image("other", 50, "reg/other:v1"),
	} {
		f.AddImage(img)
	}
	f.AddContainer(docker.Container{ID: "c1", State: "exited", ImageID: "i2"}) // stopped containers pin their image too

	var logs []string
	if err := docker.PruneImages(context.Background(), f, "reg/app:v5", 2, nil, nil, func(l string) { logs = append(logs, l) }); err != nil {
		t.Fatalf("PruneImages: %v", err)
	}

	// i2 is in use; of the rest, the newest two (i5, i4) stay; i3 and i1 go.
	got := f.RemovedImages()
	slices.Sort(got)
	if want := []string{"i1", "i3"}; !slices.Equal(got, want) {
		t.Errorf("removed images = %v, want %v (logs: %v)", got, want, logs)
	}
}

func TestPruneImages_KeepsTheDeployedTagOutsideTheKeepWindow(t *testing.T) {
	f := dockertest.New()
	f.AddImage(image("old", 100, "reg/app:rollback"))
	f.AddImage(image("new1", 200, "reg/app:v2"))
	f.AddImage(image("new2", 300, "reg/app:v3"))

	if err := docker.PruneImages(context.Background(), f, "reg/app:rollback", 1, nil, nil, func(string) {}); err != nil {
		t.Fatalf("PruneImages: %v", err)
	}
	if got, want := f.RemovedImages(), []string{"new1"}; !slices.Equal(got, want) {
		t.Errorf("removed images = %v, want %v", got, want)
	}
}

// Five failed builds after a deploy must not push out the version it replaced.
func TestPruneImages_KeepsTheGoodImageFailedBuildsWouldPushOut(t *testing.T) {
	f := dockertest.New()
	f.AddImage(image("good", 100, "reg/app:good"))
	for i := 1; i <= 5; i++ {
		f.AddImage(image(fmt.Sprintf("bad%d", i), int64(100+i), fmt.Sprintf("reg/app:bad%d", i)))
	}

	if err := docker.PruneImages(context.Background(), f, "reg/app:bad5", 5, nil, []string{"reg/app:good"}, func(string) {}); err != nil {
		t.Fatalf("PruneImages: %v", err)
	}
	if got, want := f.RemovedImages(), []string{"bad1"}; !slices.Equal(got, want) {
		t.Errorf("removed images = %v, want %v", got, want)
	}
}

func TestPruneImages_KeepsAnImagePushedAndNotYetDeployed(t *testing.T) {
	f := dockertest.New()
	var successful []string
	for i := 5; i >= 1; i-- {
		tag := fmt.Sprintf("reg/app:v%d", i)
		f.AddImage(image(fmt.Sprintf("i%d", i), int64(i), tag))
		successful = append(successful, tag)
	}
	f.AddImage(image("pushed", 10, "reg/app:next"))

	if err := docker.PruneImages(context.Background(), f, "reg/app:v5", 5, nil, successful, func(string) {}); err != nil {
		t.Fatalf("PruneImages: %v", err)
	}
	if got, want := f.RemovedImages(), []string{"i1"}; !slices.Equal(got, want) {
		t.Errorf("removed images = %v, want %v", got, want)
	}
}

// A rollback target older than every failed build stays, beside the two newest successful jobs.
func TestPruneImages_KeepsTheRollbackTargetBesideTheNewestSuccessful(t *testing.T) {
	f := dockertest.New()
	for i, tag := range []string{"v0", "v2", "v3", "bad1", "bad2", "bad3"} {
		f.AddImage(image(tag, int64(i), "reg/app:"+tag))
	}

	targets, successful := []string{"reg/app:v0"}, []string{"reg/app:v2", "reg/app:v3", "reg/app:v0"}
	if err := docker.PruneImages(context.Background(), f, "reg/app:bad3", 4, targets, successful, func(string) {}); err != nil {
		t.Fatalf("PruneImages: %v", err)
	}
	got := f.RemovedImages()
	slices.Sort(got)
	if want := []string{"bad1", "bad2"}; !slices.Equal(got, want) {
		t.Errorf("removed images = %v, want %v", got, want)
	}
}

// The successful jobs never take every place: with one, the newest image stays.
func TestPruneImages_KeepOneIsTheNewestImage(t *testing.T) {
	f := dockertest.New()
	f.AddImage(image("good", 100, "reg/app:v1"))
	f.AddImage(image("pushed", 200, "reg/app:v2"))

	if err := docker.PruneImages(context.Background(), f, "reg/app:other", 1, nil, []string{"reg/app:v1"}, func(string) {}); err != nil {
		t.Fatalf("PruneImages: %v", err)
	}
	if got, want := f.RemovedImages(), []string{"good"}; !slices.Equal(got, want) {
		t.Errorf("removed images = %v, want %v", got, want)
	}
}

func TestPruneImages_KeepZeroIsNoop(t *testing.T) {
	f := dockertest.New()
	f.AddImage(image("i1", 1, "reg/app:v1"))
	if err := docker.PruneImages(context.Background(), f, "reg/app:v1", 0, nil, nil, func(string) {}); err != nil {
		t.Fatalf("PruneImages: %v", err)
	}
	if got := f.RemovedImages(); len(got) != 0 {
		t.Errorf("keep=0 must remove nothing, removed %v", got)
	}
}

func TestPullImage_ForwardsStatusAndSurfacesErrors(t *testing.T) {
	f := dockertest.New()
	f.PullBody = `{"status":"Pulling fs layer"}` + "\n" + `{"status":"Status: Downloaded newer image for reg/app:v1"}` + "\n"

	var logged []string
	if err := docker.PullImage(context.Background(), f, "reg/app:v1", func(l string) { logged = append(logged, l) }); err != nil {
		t.Fatalf("PullImage: %v", err)
	}
	if want := []string{"Status: Downloaded newer image for reg/app:v1"}; !slices.Equal(logged, want) {
		t.Errorf("logged = %v, want %v", logged, want)
	}

	f.PullBody = `{"error":"manifest unknown"}`
	err := docker.PullImage(context.Background(), f, "reg/app:v1", func(string) {})
	if err == nil || !strings.Contains(err.Error(), "manifest unknown") {
		t.Errorf("a stream error must fail the pull, got: %v", err)
	}
}

func TestListServiceContainers_FiltersByComposeLabels(t *testing.T) {
	f := dockertest.New()
	labels := func(project, service string) map[string]string {
		return map[string]string{"com.docker.compose.project": project, "com.docker.compose.service": service}
	}
	f.AddContainer(docker.Container{ID: "web1", State: "running", Labels: labels("p", "web")})
	f.AddContainer(docker.Container{ID: "web2", State: "exited", Labels: labels("p", "web")})
	f.AddContainer(docker.Container{ID: "db", State: "running", Labels: labels("p", "db")})
	f.AddContainer(docker.Container{ID: "other", State: "running", Labels: labels("q", "web")})

	got, err := docker.ListServiceContainers(context.Background(), f, "p", "web")
	if err != nil {
		t.Fatalf("ListServiceContainers: %v", err)
	}
	var ids []string
	for _, c := range got {
		ids = append(ids, c.ID)
	}
	if want := []string{"web1", "web2"}; !slices.Equal(ids, want) {
		t.Errorf("ids = %v, want %v (any state, only the named service)", ids, want)
	}
}

func TestRemoveSupersededImages(t *testing.T) {
	f := dockertest.New()
	f.AddImage(docker.Image{ID: "gone"})                                     // untagged, unused: removed
	f.AddImage(docker.Image{ID: "tagged", RepoTags: []string{"reg/app:v1"}}) // a rollback target: kept
	f.AddImage(docker.Image{ID: "used"})                                     // another container runs it: kept
	f.AddImage(docker.Image{ID: "new"})                                      // the new deploy's image: kept
	f.AddContainer(docker.Container{ID: "c1", State: "exited", ImageID: "used"})

	var logs []string
	err := docker.RemoveSupersededImages(context.Background(), f,
		[]string{"gone", "gone", "tagged", "used", "new", "missing", ""}, []string{"new"},
		func(l string) { logs = append(logs, l) })
	if err != nil {
		t.Fatalf("RemoveSupersededImages: %v", err)
	}
	if got, want := f.RemovedImages(), []string{"gone"}; !slices.Equal(got, want) {
		t.Errorf("removed images = %v, want %v (logs: %v)", got, want, logs)
	}
}
