package jobs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// stepError is what a step returns for kind, built the way the step builds it
// where that is cheap to run, else the typed error the step wraps.
func stepError(t *testing.T, kind db.FailureKind) error {
	t.Helper()
	ctx := context.Background()
	switch kind {
	case db.FailureServiceNotFound:
		_, err := steps.Discover(ctx, dockertest.New(), "ghcr.io/org/myapp:v1", steps.Target{}, "")
		return err
	case db.FailureServiceAmbiguous:
		return fmt.Errorf("%w: web matches two services", steps.ErrAmbiguousImage)
	case db.FailureComposeInvalid:
		return steps.Validate(composecheck.FileStack("relative/compose.yml"), "web", "ghcr.io/org/myapp:v1", func(string) {})
	case db.FailureImageMissing:
		t.Setenv("ROLLHOOK_URL", "https://deploy.example.com")
		return steps.Pull(ctx, dockertest.New(), "deploy.example.com/myapp:v1", func(string) {})
	case db.FailurePullFailed:
		t.Setenv("ROLLHOOK_URL", "")
		cli := dockertest.New()
		cli.PullErr = errors.New("manifest unknown")
		return steps.Pull(ctx, cli, "ghcr.io/org/myapp:v1", func(string) {})
	case db.FailureComposeUpFailed, db.FailureUnhealthy, db.FailureHealthTimeout, db.FailureExited, db.FailureDrainFailed:
		return &steps.FailError{Kind: kind, Err: errors.New("rollout failed")}
	case db.FailureDockerUnreachable:
		return fmt.Errorf("discover: listing running containers: %w", dockerpkg.ErrDaemonUnreachable)
	case db.FailureInterrupted:
		return fmt.Errorf("rolling deploy failed: %w", context.Canceled)
	case db.FailureTimeout:
		// What a step returns when the job's deadline ended its compose call.
		return &steps.FailError{Kind: db.FailureComposeUpFailed, Err: errors.New("docker compose up --scale failed: signal: terminated")}
	case db.FailureInternal:
		return errors.New("something nobody classified")
	}
	t.Fatalf("no step error for kind %q", kind)
	return nil
}

var allFailureKinds = []db.FailureKind{
	db.FailureServiceNotFound, db.FailureServiceAmbiguous, db.FailureComposeInvalid, db.FailureImageMissing,
	db.FailurePullFailed, db.FailureComposeUpFailed, db.FailureUnhealthy, db.FailureHealthTimeout,
	db.FailureExited, db.FailureDockerUnreachable, db.FailureInterrupted, db.FailureTimeout, db.FailureDrainFailed, db.FailureInternal,
}

// ctxFor is the job context a step of kind failed under: a timeout is a context whose deadline ran out.
func ctxFor(kind db.FailureKind) context.Context {
	if kind != db.FailureTimeout {
		return context.Background()
	}
	ctx, cancel := context.WithTimeoutCause(context.Background(), time.Nanosecond, errJobDeadline)
	defer cancel()
	<-ctx.Done()
	return ctx
}

func TestClassify_OneCasePerKind(t *testing.T) {
	for _, kind := range allFailureKinds {
		t.Run(string(kind), func(t *testing.T) {
			err := stepError(t, kind)
			if err == nil {
				t.Fatal("the step did not fail")
			}
			f := classify(ctxFor(kind), "job-1", err)
			if f.Kind != kind {
				t.Errorf("kind = %q, want %q (error: %v)", f.Kind, kind, err)
			}
			if f.Message != err.Error() {
				t.Errorf("message = %q, want the error text %q unchanged", f.Message, err.Error())
			}
			if !strings.HasSuffix(f.Hint, ".") {
				t.Errorf("hint = %q, want one sentence", f.Hint)
			}
		})
	}
}

func TestClassify_ContainerKindsPointAtTheContainerLog(t *testing.T) {
	for _, kind := range []db.FailureKind{db.FailureUnhealthy, db.FailureHealthTimeout, db.FailureExited} {
		if hint := hintFor(kind, "job-42"); !strings.Contains(hint, "rollhook logs job-42 --container") {
			t.Errorf("%s hint = %q, want it to name rollhook logs job-42 --container", kind, hint)
		}
	}
}

func TestClassify_CarriesTheContainer(t *testing.T) {
	code := 3
	err := fmt.Errorf("rolling deploy failed: %w", &steps.FailError{
		Kind:      db.FailureExited,
		Container: &db.ContainerFailure{ID: "abc", ExitCode: &code},
		Err:       errors.New("container abc exited with code 3"),
	})
	f := classify(context.Background(), "j", err)
	if f.Container == nil || f.Container.ID != "abc" || *f.Container.ExitCode != 3 {
		t.Errorf("container = %+v", f.Container)
	}
}

func TestClassify_AContextThatEndedIsInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if f := classify(ctx, "j", errors.New("docker pull failed: use of closed connection")); f.Kind != db.FailureInterrupted {
		t.Errorf("kind = %q, want interrupted", f.Kind)
	}
}

func TestEveryKindHasAHint(t *testing.T) {
	for _, kind := range allFailureKinds {
		if hintFor(kind, "j") == "" {
			t.Errorf("%s has no hint", kind)
		}
	}
}

// A job that fails stores its failure with its status, and the notification carries it.
func TestRun_StoresFailureAndNotifiesWithIt(t *testing.T) {
	dataDir := t.TempDir()
	sqlDB, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	store := db.NewStore(sqlDB)
	notified := make(chan db.Job, 1)
	e := &Executor{
		docker:  dockertest.New(), // empty daemon: discovery finds no service
		store:   store,
		dataDir: dataDir,
		cfg:     config.Config{DataDir: dataDir, HealthTimeoutMS: 1000},
		queue:   NewQueue(context.Background()),
		notify:  func(_ context.Context, _ notifier.Config, j db.Job) { notified <- j },
	}
	job := NewJob("ghcr.io/org/myapp:v1")
	if err := e.Submit(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-notified:
		if got.Failure == nil || got.Failure.Kind != db.FailureServiceNotFound {
			t.Errorf("notified failure = %+v, want service_not_found", got.Failure)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no notification")
	}
	e.Drain(2 * time.Second)

	stored, err := store.Get(job.ID)
	if err != nil || stored == nil {
		t.Fatalf("get job: %v %v", stored, err)
	}
	if stored.Status != db.StatusFailed || stored.Error == nil {
		t.Errorf("job = %+v, want failed with its error text kept", stored)
	}
	if stored.Failure == nil || stored.Failure.Kind != db.FailureServiceNotFound || stored.Failure.Hint == "" || stored.Failure.Message != *stored.Error {
		t.Errorf("failure = %+v, want kind, hint and the error text as message", stored.Failure)
	}
}

// A deploy that fails before the rollout keeps what the API serves of it: the error text, the log with
// its discover and executor lines and no rollout line, and an update time that is not before its creation.
// The compose file stands where the container the daemon lists says it lives.
func TestRun_FailedDeployKeepsErrorAndLog(t *testing.T) {
	const withHealthcheck = "services:\n  web:\n    image: ${IMAGE_TAG:-deploy.example.com/myapp:v1}\n    healthcheck:\n      test: [CMD, 'true']\n"
	const withoutHealthcheck = "services:\n  web:\n    image: ${IMAGE_TAG:-deploy.example.com/myapp:v1}\n"
	tests := []struct {
		name      string
		compose   string
		wantError string
		wantLog   []string
	}{
		{"the image was never pushed", withHealthcheck, "is not on this host; push it first", []string{"[discover] "}},
		{"the service has no healthcheck", withoutHealthcheck, "healthcheck", []string{"[discover] ", "[validate]"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ROLLHOOK_URL", "https://deploy.example.com")
			dataDir := t.TempDir()
			compose := filepath.Join(t.TempDir(), "compose.yml")
			if err := os.WriteFile(compose, []byte(tc.compose), 0o600); err != nil {
				t.Fatal(err)
			}
			cli := dockertest.New()
			cli.AddContainer(dockerpkg.Container{
				ID: "web1", Image: "deploy.example.com/myapp:v1", State: "running", Created: 1,
				Labels: map[string]string{
					"com.docker.compose.project":              "shop",
					"com.docker.compose.service":              "web",
					"com.docker.compose.project.config_files": compose,
				},
			})
			sqlDB, err := db.Open(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sqlDB.Close() })
			store := db.NewStore(sqlDB)
			notified := make(chan db.Job, 1)
			e := &Executor{
				docker:  cli,
				store:   store,
				dataDir: dataDir,
				cfg:     config.Config{DataDir: dataDir, HealthTimeoutMS: 1000},
				queue:   NewQueue(context.Background()),
				notify:  func(_ context.Context, _ notifier.Config, j db.Job) { notified <- j },
			}
			job := NewJob("deploy.example.com/myapp:v2")
			if err := e.Submit(context.Background(), job); err != nil {
				t.Fatal(err)
			}
			select {
			case <-notified:
			case <-time.After(5 * time.Second):
				t.Fatal("no notification")
			}
			e.Drain(2 * time.Second)

			stored, err := store.Get(job.ID)
			if err != nil || stored == nil {
				t.Fatalf("get job: %v %v", stored, err)
			}
			if stored.Status != db.StatusFailed || stored.Error == nil || !strings.Contains(*stored.Error, tc.wantError) {
				t.Errorf("job = %+v, want failed with an error containing %q", stored, tc.wantError)
			}
			if stored.UpdatedAt.Before(stored.CreatedAt) {
				t.Errorf("updated_at %v is before created_at %v", stored.UpdatedAt, stored.CreatedAt)
			}
			if failed, err := store.ListFiltered(db.JobFilter{Status: string(db.StatusFailed)}, 10); err != nil || len(failed) != 1 || failed[0].ID != job.ID {
				t.Errorf("failed jobs = %v (%v), want only %s", failed, err, job.ID)
			}
			raw, err := os.ReadFile(db.LogPath(dataDir, job.ID))
			if err != nil {
				t.Fatal(err)
			}
			log := string(raw)
			for _, want := range append(tc.wantLog, "[executor] ERROR:", tc.wantError) {
				if !strings.Contains(log, want) {
					t.Errorf("log lacks %q:\n%s", want, log)
				}
			}
			if strings.Contains(log, "[rollout]") {
				t.Errorf("a deploy that failed before the rollout logged one:\n%s", log)
			}
		})
	}
}

func TestWriteContainerLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "j.container.log")
	err := writeContainerLog(path, []steps.ContainerReport{
		{ID: "c1", State: "exited", ExitCode: 2, HealthOutput: "probe failed", Logs: []byte("line one\nline two")},
		{ID: "c2", State: "running", Err: "reading logs: gone"},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"=== container c1", "exit code: 2", "probe failed", "line two\n", "=== container c2", "incomplete: reading logs: gone"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("container log lacks %q:\n%s", want, raw)
		}
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600: an app's output can hold secrets", info.Mode().Perm())
	}
}
