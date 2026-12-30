package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
	"github.com/jkrumm/rollhook/internal/notifier"
)

// A job that deploys what is already on the host must not pull: a pull fetches
// whatever the registry serves under the tag now. The fake daemon fails every
// pull, so a pull would end the job with its error.
func TestExecute_SkipPullNeverPulls(t *testing.T) {
	compose := filepath.Join(t.TempDir(), "compose.yml")
	content := "services:\n  web:\n    image: ${IMAGE_TAG:-registry.example.com/org/myapp:v1}\n    healthcheck:\n      test: [CMD, 'true']\n"
	if err := os.WriteFile(compose, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	const image = "registry.example.com/org/myapp:v2"
	cli := dockertest.New()
	errPull := errors.New("pull must not happen")
	cli.PullErr = errPull
	cli.AddContainer(dockerpkg.Container{
		ID: "web1", Image: "registry.example.com/org/myapp:v1", State: "running", Created: 1,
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
	e := &Executor{docker: cli, store: db.NewStore(sqlDB), cfg: config.Config{HealthTimeoutMS: 1000}}
	// The real rollout runs docker compose against the host's daemon.
	e.rollout = func(context.Context, dockerpkg.API, composecheck.Stack, string, string, int, int, func(string), steps.Hooks) error {
		return errors.New("no rollout in this test")
	}

	for _, skip := range []bool{true, false} {
		var lines []string
		job := db.Job{ID: "j", ImageTag: image, SkipPull: skip}
		_, err := e.execute(context.Background(), job, func(l string) { lines = append(lines, l) }, &stepClock{})
		log := strings.Join(lines, "\n")
		pulled := errors.Is(err, errPull) || strings.Contains(log, "[pull] Pulling")
		if skip && (pulled || !strings.Contains(log, "not pulling")) {
			t.Errorf("SkipPull: the job pulled or did not say it skipped; err=%v log=%s", err, log)
		}
		if !skip && !pulled {
			t.Errorf("without SkipPull the job must pull; err=%v log=%s", err, log)
		}
	}
}

func newShutdownExecutor(t *testing.T, ctx context.Context) *Executor {
	t.Helper()
	sqlDB, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	return &Executor{
		docker:  dockertest.New(),
		store:   db.NewStore(sqlDB),
		queue:   NewQueue(ctx),
		dataDir: t.TempDir(),
		notify:  func(context.Context, notifier.Config, db.Job) {},
	}
}

// After the drain ran out, Shutdown cancels the running job and waits for the
// cleanup it does on its way out; a job still queued is failed as interrupted and
// never starts and is notified as failed; a job offered after the drain is refused without a row.
func TestShutdown_CancelWaitsForCleanupAndInterruptsQueuedJobs(t *testing.T) {
	jobCtx, cancelJobs := context.WithCancel(context.Background())
	defer cancelJobs()
	e := newShutdownExecutor(t, jobCtx)
	var notified atomic.Int32
	e.notify = func(_ context.Context, _ notifier.Config, job db.Job) {
		if job.Status == db.StatusFailed {
			notified.Add(1)
		}
	}

	running := make(chan struct{})
	var cleanedUp atomic.Bool
	if err := e.queue.Enqueue(func(ctx context.Context) {
		close(running)
		<-ctx.Done()
		cleanedUp.Store(true)
	}); err != nil {
		t.Fatal(err)
	}
	<-running

	queued := NewJob("registry.example.com/org/queued:v1")
	if err := e.Submit(context.Background(), queued); err != nil {
		t.Fatal(err)
	}

	if e.Shutdown(50*time.Millisecond, 5*time.Second, cancelJobs) {
		t.Fatal("Shutdown reported a clean drain although the job was still running")
	}
	if !cleanedUp.Load() {
		t.Error("Shutdown returned before the cancelled job finished its cleanup")
	}

	got, err := e.store.Get(queued.ID)
	if err != nil || got == nil {
		t.Fatalf("get queued job: %v", err)
	}
	// "before the job started": the early return wrote it, not the error path of a job that ran.
	if got.Status != db.StatusFailed || got.Error == nil || !strings.Contains(*got.Error, "interrupted: server shut down before the job started") {
		t.Errorf("queued job = %s / %v, want failed, interrupted before it started", got.Status, got.Error)
	}
	if got.Failure == nil || got.Failure.Kind != db.FailureInterrupted || got.Failure.Hint == "" {
		t.Errorf("queued job failure = %+v, want kind interrupted with a hint", got.Failure)
	}
	if logs, _ := os.ReadFile(db.LogPath(e.dataDir, queued.ID)); strings.Contains(string(logs), "[discover]") {
		t.Errorf("the queued job ran after the cancel: %s", logs)
	}
	if n := notified.Load(); n != 1 {
		t.Errorf("failure notifications for the interrupted queued job = %d, want 1", n)
	}

	late := NewJob("registry.example.com/org/late:v1")
	if err := e.Submit(context.Background(), late); !errors.Is(err, ErrQueueDrained) {
		t.Errorf("Submit after the drain = %v, want ErrQueueDrained", err)
	}
	if row, _ := e.store.Get(late.ID); row != nil {
		t.Errorf("a refused job left a row behind: %+v", row)
	}
}

// A drain that finishes in time cancels nothing.
func TestShutdown_CleanDrainDoesNotCancel(t *testing.T) {
	jobCtx, cancelJobs := context.WithCancel(context.Background())
	defer cancelJobs()
	e := newShutdownExecutor(t, jobCtx)
	if err := e.queue.Enqueue(func(context.Context) {}); err != nil {
		t.Fatal(err)
	}
	cancelled := false
	if !e.Shutdown(5*time.Second, time.Second, func() { cancelled = true }) {
		t.Fatal("Shutdown reported an unclean drain")
	}
	if cancelled {
		t.Error("Shutdown cancelled the jobs although the drain finished")
	}
}

func TestNotifyAsync_DoesNotBlockAndDrainWaits(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	e := &Executor{
		queue: NewQueue(context.Background()),
		notify: func(context.Context, notifier.Config, db.Job) {
			close(started)
			<-release
		},
	}

	returned := make(chan struct{})
	go func() {
		e.notifyAsync(notifier.Config{}, db.Job{ID: "j"})
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("notifyAsync blocked the caller")
	}
	<-started

	if e.Drain(100 * time.Millisecond) {
		t.Fatal("Drain returned true while notify still in flight")
	}

	e2 := &Executor{
		queue: NewQueue(context.Background()),
		notify: func(context.Context, notifier.Config, db.Job) {
			<-release
		},
	}
	e2.notifyAsync(notifier.Config{}, db.Job{ID: "j2"})
	go close(release)
	if !e2.Drain(5 * time.Second) {
		t.Fatal("Drain should return true once in-flight notify completes")
	}
}

// A job that fails still pruned: a broken app that CI keeps pushing must not grow the
// disk by one image a push. Discover fails here (no container runs the service), before
// any pull or rollout.
func TestRun_AFailedJobPrunesTheRepositorysImages(t *testing.T) {
	e := newShutdownExecutor(t, t.Context())
	e.cfg.ImageKeepCount = 1
	cli := dockertest.New()
	for i, id := range []string{"i1", "i2", "i3"} {
		cli.AddImage(dockerpkg.Image{ID: id, Created: int64(i + 1), RepoTags: []string{"registry.example.com/org/myapp:v" + id[1:]}})
	}
	cli.AddImage(dockerpkg.Image{ID: "other", Created: 1, RepoTags: []string{"registry.example.com/org/other:v1"}})
	e.docker = cli

	job := NewJob("registry.example.com/org/myapp:v3")
	if err := e.Submit(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	e.Drain(5 * time.Second)

	got, err := e.store.Get(job.ID)
	if err != nil || got == nil || got.Status != db.StatusFailed {
		t.Fatalf("job = %+v, %v; want a failed job", got, err)
	}
	removed := cli.RemovedImages()
	slices.Sort(removed)
	if want := []string{"i1", "i2"}; !slices.Equal(removed, want) {
		t.Errorf("removed images = %v, want %v: the failed job must prune the repository and only it", removed, want)
	}
}
