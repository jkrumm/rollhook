package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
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

	// Cancelled up front: the fake daemon ignores it, but the rollout that follows a pull
	// cannot start docker compose against the host's daemon.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for _, skip := range []bool{true, false} {
		var lines []string
		job := db.Job{ID: "j", ImageTag: image, SkipPull: skip}
		err := e.execute(ctx, job, func(l string) { lines = append(lines, l) })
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
	go func() {
		time.Sleep(100 * time.Millisecond)
		close(release)
	}()
	if !e2.Drain(5 * time.Second) {
		t.Fatal("Drain should return true once in-flight notify completes")
	}
}
