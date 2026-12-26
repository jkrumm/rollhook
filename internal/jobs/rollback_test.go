package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
	"github.com/jkrumm/rollhook/internal/notifier"
)

const rollbackRepo = "registry.example.com/org/myapp"

// rollbackExecutor has shop/web running v1 of the given compose file and the images tags.
func rollbackExecutor(t *testing.T, compose string, tags ...string) (*Executor, *dockertest.Fake) {
	t.Helper()
	cli := dockertest.New()
	for i, tag := range tags {
		cli.AddImage(dockerpkg.Image{ID: tag, RepoTags: []string{rollbackRepo + ":" + tag}, Created: int64(i)})
	}
	cli.AddContainer(dockerpkg.Container{
		ID: "web1", Image: rollbackRepo + ":v1", ImageID: "v1", State: "running", Created: 1,
		Labels: map[string]string{
			"com.docker.compose.project":              "shop",
			"com.docker.compose.service":              "web",
			"com.docker.compose.project.config_files": compose,
		},
	})
	sqlDB, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	return &Executor{docker: cli, store: db.NewStore(sqlDB)}, cli
}

// storedJob records job number i of shop/web.
func storedJob(t *testing.T, e *Executor, compose string, i int, trigger, tag string, status db.JobStatus) db.Job {
	t.Helper()
	job := NewJob(rollbackRepo + ":" + tag)
	job.Trigger, job.Status = trigger, status
	job.CreatedAt = time.Now().UTC().Add(time.Duration(i-20) * time.Minute)
	if err := e.store.Insert(job); err != nil {
		t.Fatal(err)
	}
	if err := e.store.UpdateDiscovery(job.ID, compose, "web", "shop"); err != nil {
		t.Fatal(err)
	}
	return job
}

// v0..v3 deployed, rolled back to v2 and then to v1, then three builds that fail: the next
// rollback goes to v0, which is older than every other image, so the prune must keep it.
func TestRun_FailedBuildsAfterTwoRollbacksKeepTheNextRollbackTarget(t *testing.T) {
	compose := filepath.Join(t.TempDir(), "compose.yml")
	content := "services:\n  web:\n    image: ${IMAGE_TAG:-" + rollbackRepo + ":v1}\n    healthcheck:\n      test: [CMD, 'true']\n"
	if err := os.WriteFile(compose, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	e, cli := rollbackExecutor(t, compose, "v0", "v1", "v2", "v3")
	for i, tag := range []string{"v0", "v1", "v2", "v3"} {
		storedJob(t, e, compose, i, db.TriggerDeploy, tag, db.StatusSuccess)
	}
	storedJob(t, e, compose, 4, db.TriggerRollback, "v2", db.StatusSuccess)
	storedJob(t, e, compose, 5, db.TriggerRollback, "v1", db.StatusSuccess)

	e.dataDir = t.TempDir()
	e.cfg = config.Config{HealthTimeoutMS: 1000, ImageKeepCount: 5}
	e.timeout = time.Minute
	e.notify = func(context.Context, notifier.Config, db.Job) {}
	e.rollout = func(context.Context, dockerpkg.API, composecheck.Stack, string, string, int, int, func(string), steps.Hooks) error {
		return errors.New("unhealthy")
	}
	if err := db.EnsureLogDir(e.dataDir); err != nil {
		t.Fatal(err)
	}

	for i, tag := range []string{"bad1", "bad2", "bad3"} {
		cli.AddImage(dockerpkg.Image{ID: tag, RepoTags: []string{rollbackRepo + ":" + tag}, Created: int64(10 + i)})
		job := NewJob(rollbackRepo + ":" + tag)
		job.SkipPull = true
		if err := e.store.Insert(job); err != nil {
			t.Fatal(err)
		}
		e.run(context.Background(), job, trace.SpanContext{})
	}
	e.notifyWG.Wait()

	if got, want := cli.RemovedImages(), []string{"bad1"}; !slices.Equal(got, want) {
		t.Errorf("removed images = %v, want %v: v0 is the next rollback target", got, want)
	}
}

// A redeploy of an older version is not stored as successful yet when the prune runs: the target
// is the version it replaced, not the one before its first deploy.
func TestRollbackTargets_CountsTheJobThatIsEnding(t *testing.T) {
	const compose = "/srv/compose.yml"
	e, _ := rollbackExecutor(t, compose, "v0", "v1", "v2")
	for i, tag := range []string{"v0", "v1", "v2"} {
		storedJob(t, e, compose, i, db.TriggerDeploy, tag, db.StatusSuccess)
	}
	current := storedJob(t, e, compose, 3, db.TriggerDeploy, "v1", db.StatusRunning)

	got, err := e.rollbackTargets(context.Background(), rollbackRepo, current, db.StatusSuccess)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{rollbackRepo + ":v2"}; !slices.Equal(got, want) {
		t.Errorf("targets = %v, want %v", got, want)
	}
}

// A container whose tag moved lists an image ID, and one can be gone before its inspect: the
// first still names its version, the second leaves that to the next replica.
func TestRollbackTargets_MovedTagAndVanishedReplica(t *testing.T) {
	const compose = "/srv/compose.yml"
	e, cli := rollbackExecutor(t, compose, "v0", "v1")
	for i, tag := range []string{"v0", "v1"} {
		storedJob(t, e, compose, i, db.TriggerDeploy, tag, db.StatusSuccess)
	}
	labels := map[string]string{
		"com.docker.compose.project":              "shop",
		"com.docker.compose.service":              "web",
		"com.docker.compose.project.config_files": compose,
	}
	// Newer than web1 and first in line, but the daemon no longer knows it.
	cli.AddContainer(dockerpkg.Container{ID: "gone", Image: "sha256:gone", ImageID: "v1", State: "running", Created: 9, Labels: labels})
	cli.InspectErrs = map[string]error{"gone": dockerpkg.ErrNotFound}
	// web1 lists an ID, and its image carries the tag it was created from.
	cli.AddContainer(dockerpkg.Container{ID: "moved", Image: "sha256:v1", ImageID: "v1", State: "running", Created: 5, Labels: labels})

	got, err := e.rollbackTargets(context.Background(), rollbackRepo, db.Job{ID: "none"}, db.StatusFailed)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{rollbackRepo + ":v0"}; !slices.Equal(got, want) {
		t.Errorf("targets = %v, want %v", got, want)
	}
}
