package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	sqlDB, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	return NewStore(sqlDB)
}

func newJob(id string, status JobStatus) Job {
	now := time.Now().UTC()
	return Job{ID: id, App: "app", Status: status, ImageTag: "reg/app:v1", CreatedAt: now, UpdatedAt: now}
}

func TestFailure_RoundTripsWithItsStatus(t *testing.T) {
	store := openStore(t)
	if err := store.Insert(newJob("j1", StatusRunning)); err != nil {
		t.Fatal(err)
	}
	code := 137
	msg := "container abc exited with code 137 before it became healthy"
	want := &Failure{Kind: FailureExited, Message: msg, Hint: "Read the output.",
		Container: &ContainerFailure{ID: "abc", ExitCode: &code, HealthOutput: "probe failed"}}
	if err := store.UpdateOutcome("j1", StatusFailed, &msg, want); err != nil {
		t.Fatal(err)
	}

	for name, get := range map[string]func() (*Job, error){
		"Get":          func() (*Job, error) { return store.Get("j1") },
		"ListFiltered": func() (*Job, error) { jobs, err := store.ListFiltered(JobFilter{}, 0); return &jobs[0], err },
	} {
		got, err := get()
		if err != nil || got == nil {
			t.Fatalf("%s: %v %v", name, got, err)
		}
		f := got.Failure
		if f == nil || f.Kind != FailureExited || f.Message != msg || f.Hint != want.Hint {
			t.Fatalf("%s: failure = %+v", name, f)
		}
		if f.Container == nil || f.Container.ID != "abc" || f.Container.ExitCode == nil || *f.Container.ExitCode != 137 || f.Container.HealthOutput != "probe failed" {
			t.Errorf("%s: container = %+v", name, f.Container)
		}
		if got.Error == nil || *got.Error != msg {
			t.Errorf("%s: the error text must stay for existing readers, got %v", name, got.Error)
		}
	}
}

func TestFailure_AbsentOnSuccessAndPlainStatusUpdates(t *testing.T) {
	store := openStore(t)
	if err := store.Insert(newJob("j1", StatusQueued)); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateStatus("j1", StatusSuccess, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := store.Get("j1")
	if got.Failure != nil {
		t.Errorf("failure = %+v on a successful job", got.Failure)
	}
}

func TestMigrate_AddsTheFailureColumnToAnOlderDatabase(t *testing.T) {
	dir := t.TempDir()
	old, err := sql.Open("sqlite", filepath.Join(dir, "rollhook.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(t.Context(), `CREATE TABLE jobs (id TEXT PRIMARY KEY, app TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'queued',
		image_tag TEXT NOT NULL, compose_path TEXT, service TEXT, error TEXT,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(t.Context(), `INSERT INTO jobs (id, app, status, image_tag, error) VALUES ('old', 'app', 'failed', 'reg/app:v1', 'boom')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	for range 2 { // a second open must not try to add the column again
		sqlDB, err := Open(dir)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		got, err := NewStore(sqlDB).Get("old")
		sqlDB.Close()
		if err != nil || got == nil {
			t.Fatalf("get: %v %v", got, err)
		}
		if got.Failure != nil || got.Error == nil || *got.Error != "boom" {
			t.Errorf("job = %+v, want its old error text and no failure", got)
		}
	}
}

func TestMarkInterruptedJobsFailed_SetsTheFailure(t *testing.T) {
	store := openStore(t)
	for _, j := range []Job{newJob("q", StatusQueued), newJob("r", StatusRunning), newJob("s", StatusSuccess)} {
		if err := store.Insert(j); err != nil {
			t.Fatal(err)
		}
	}
	store.MarkInterruptedJobsFailed()

	for id, wantMsg := range map[string]string{
		"q": "interrupted: server restarted before the job started",
		"r": "interrupted: server restarted while the job was running",
	} {
		got, _ := store.Get(id)
		if got.Status != StatusFailed || got.Failure == nil || got.Failure.Kind != FailureInterrupted || got.Failure.Message != wantMsg || got.Failure.Hint == "" {
			t.Errorf("%s: job = %+v failure = %+v", id, got, got.Failure)
		}
		if got.Error == nil || *got.Error != wantMsg {
			t.Errorf("%s: error = %v, want %q", id, got.Error, wantMsg)
		}
	}
	if got, _ := store.Get("s"); got.Status != StatusSuccess || got.Failure != nil {
		t.Errorf("a finished job must not change: %+v", got)
	}
}

func TestPruneLogs_RemovesTheContainerLogWithTheJobLog(t *testing.T) {
	dir := t.TempDir()
	if err := EnsureLogDir(dir); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-10 * 24 * time.Hour)
	fresh := ContainerLogPath(dir, "fresh")
	for _, p := range []string{LogPath(dir, "old"), ContainerLogPath(dir, "old"), fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{LogPath(dir, "old"), ContainerLogPath(dir, "old")} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}

	removed, err := PruneLogs(dir, 7)
	if err != nil || removed != 2 {
		t.Fatalf("removed %d, err %v, want both old files", removed, err)
	}
	if _, err := os.Stat(ContainerLogPath(dir, "old")); !os.IsNotExist(err) {
		t.Errorf("old container log must be gone: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("fresh container log must stay: %v", err)
	}
}
