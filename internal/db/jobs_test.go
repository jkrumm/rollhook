package db

import (
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open in-memory sqlite: %v", err)
	}
	if err := migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	return NewStore(database)
}

func makeJob(id, app, imageTag string) Job {
	now := time.Now().UTC().Truncate(time.Second)
	return Job{
		ID:        id,
		App:       app,
		Status:    StatusQueued,
		ImageTag:  imageTag,
		CreatedAt: now,
		UpdatedAt: now,
	}
}

func TestStore_KeepsTheTraceID(t *testing.T) {
	s := newTestStore(t)
	traced, plain := makeJob("traced", "app", "app:v1"), makeJob("plain", "app", "app:v1")
	traced.TraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	for _, j := range []Job{traced, plain} {
		if err := s.Insert(j); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{"traced": traced.TraceID, "plain": ""} {
		got, err := s.Get(id)
		if err != nil || got == nil {
			t.Fatalf("get %s: %v %v", id, got, err)
		}
		if got.TraceID != want {
			t.Errorf("%s trace id = %q, want %q", id, got.TraceID, want)
		}
	}
}

func TestMigrate_AddsTriggerToAnOlderTable(t *testing.T) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	database.SetMaxOpenConns(1)
	if _, err := database.ExecContext(t.Context(), `CREATE TABLE jobs (id TEXT PRIMARY KEY, app TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'queued',
		image_tag TEXT NOT NULL, compose_path TEXT, service TEXT, error TEXT,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(t.Context(), `INSERT INTO jobs (id, app, image_tag) VALUES ('old', 'web', 'web:v1')`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store := NewStore(database)
	old, err := store.Get("old")
	if err != nil || old == nil || old.Trigger != TriggerDeploy {
		t.Errorf("old job = %+v (%v), want trigger deploy", old, err)
	}
	job := makeJob("new", "web", "web:v0")
	job.Trigger = TriggerRollback
	if err := store.Insert(job); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.Get("new"); got == nil || got.Trigger != TriggerRollback {
		t.Errorf("rollback job = %+v", got)
	}
}

// strPtr is a test helper to get a *string from a literal.
func strPtr(s string) *string { return &s }

func TestInsertAndGet(t *testing.T) {
	s := newTestStore(t)

	job := makeJob("job-1", "myapp", "registry.io/myapp:sha256")
	if err := s.Insert(job); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	got, err := s.Get("job-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got == nil {
		t.Fatal("Get returned nil for existing job")
	}
	if got.ID != job.ID {
		t.Errorf("ID: got %q, want %q", got.ID, job.ID)
	}
	if got.App != job.App {
		t.Errorf("App: got %q, want %q", got.App, job.App)
	}
	if got.Status != StatusQueued {
		t.Errorf("Status: got %q, want %q", got.Status, StatusQueued)
	}
	if got.ImageTag != job.ImageTag {
		t.Errorf("ImageTag: got %q, want %q", got.ImageTag, job.ImageTag)
	}
	if got.ComposePath != nil {
		t.Errorf("ComposePath: expected nil, got %v", got.ComposePath)
	}
	if got.Service != nil {
		t.Errorf("Service: expected nil, got %v", got.Service)
	}
	if got.Error != nil {
		t.Errorf("Error: expected nil, got %v", got.Error)
	}
}

func TestGetMissingReturnsNil(t *testing.T) {
	s := newTestStore(t)

	got, err := s.Get("nonexistent")
	if err != nil {
		t.Fatalf("Get: unexpected error %v", err)
	}
	if got != nil {
		t.Errorf("expected nil for missing ID, got %+v", got)
	}
}

func TestUpdateStatusTransitions(t *testing.T) {
	tests := []struct {
		name        string
		transitions []struct {
			status JobStatus
			errMsg *string
		}
		wantStatus JobStatus
		wantError  *string
	}{
		{
			name: "queued to success",
			transitions: []struct {
				status JobStatus
				errMsg *string
			}{
				{StatusRunning, nil},
				{StatusSuccess, nil},
			},
			wantStatus: StatusSuccess,
			wantError:  nil,
		},
		{
			name: "queued to failed with message",
			transitions: []struct {
				status JobStatus
				errMsg *string
			}{
				{StatusRunning, nil},
				{StatusFailed, strPtr("image not found")},
			},
			wantStatus: StatusFailed,
			wantError:  strPtr("image not found"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t)
			job := makeJob("job-1", "app", "img:tag")
			if err := s.Insert(job); err != nil {
				t.Fatalf("Insert: %v", err)
			}
			for _, tr := range tc.transitions {
				if err := s.UpdateStatus("job-1", tr.status, tr.errMsg); err != nil {
					t.Fatalf("UpdateStatus(%s): %v", tr.status, err)
				}
			}

			got, err := s.Get("job-1")
			if err != nil || got == nil {
				t.Fatalf("Get: %v, %v", got, err)
			}
			if got.Status != tc.wantStatus {
				t.Errorf("Status: got %q, want %q", got.Status, tc.wantStatus)
			}
			if tc.wantError == nil && got.Error != nil {
				t.Errorf("Error: expected nil, got %q", *got.Error)
			}
			if tc.wantError != nil {
				if got.Error == nil {
					t.Errorf("Error: expected %q, got nil", *tc.wantError)
				} else if *got.Error != *tc.wantError {
					t.Errorf("Error: got %q, want %q", *got.Error, *tc.wantError)
				}
			}
		})
	}
}

func TestUpdateDiscovery(t *testing.T) {
	s := newTestStore(t)
	job := makeJob("job-1", "app", "img:tag")
	if err := s.Insert(job); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if err := s.UpdateDiscovery("job-1", "/srv/myapp/compose.yml", "myapp", "shop"); err != nil {
		t.Fatalf("UpdateDiscovery: %v", err)
	}

	got, err := s.Get("job-1")
	if err != nil || got == nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ComposePath == nil || *got.ComposePath != "/srv/myapp/compose.yml" {
		t.Errorf("ComposePath: got %v", got.ComposePath)
	}
	if got.Service == nil || *got.Service != "myapp" {
		t.Errorf("Service: got %v", got.Service)
	}
}

func TestListFilters(t *testing.T) {
	s := newTestStore(t)

	jobs := []Job{
		makeJob("j1", "app-a", "img:v1"),
		makeJob("j2", "app-a", "img:v2"),
		makeJob("j3", "app-b", "img:v1"),
	}
	for _, j := range jobs {
		if err := s.Insert(j); err != nil {
			t.Fatalf("Insert: %v", err)
		}
	}
	_ = s.UpdateStatus("j1", StatusSuccess, nil)
	_ = s.UpdateStatus("j2", StatusFailed, strPtr("err"))

	t.Run("all jobs", func(t *testing.T) {
		list, err := s.ListFiltered(JobFilter{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 3 {
			t.Errorf("expected 3 jobs, got %d", len(list))
		}
	})

	t.Run("filter by app", func(t *testing.T) {
		list, err := s.ListFiltered(JobFilter{App: "app-a"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 {
			t.Errorf("expected 2 jobs for app-a, got %d", len(list))
		}
		for _, j := range list {
			if j.App != "app-a" {
				t.Errorf("unexpected app: %q", j.App)
			}
		}
	})

	t.Run("filter by status", func(t *testing.T) {
		list, err := s.ListFiltered(JobFilter{Status: "success"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 1 {
			t.Errorf("expected 1 success job, got %d", len(list))
		}
		if list[0].ID != "j1" {
			t.Errorf("expected j1, got %q", list[0].ID)
		}
	})

	t.Run("filter by app and status", func(t *testing.T) {
		list, err := s.ListFiltered(JobFilter{App: "app-a", Status: "failed"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 1 {
			t.Errorf("expected 1 job, got %d", len(list))
		}
	})

	t.Run("limit", func(t *testing.T) {
		list, err := s.ListFiltered(JobFilter{}, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 {
			t.Errorf("expected 2 jobs with limit=2, got %d", len(list))
		}
	})
}

func TestListOrderedNewestFirst(t *testing.T) {
	s := newTestStore(t)

	base := time.Now().UTC().Truncate(time.Second)
	for i, id := range []string{"j1", "j2", "j3"} {
		j := Job{
			ID:        id,
			App:       "app",
			Status:    StatusQueued,
			ImageTag:  "img:v1",
			CreatedAt: base.Add(time.Duration(i) * time.Second),
			UpdatedAt: base.Add(time.Duration(i) * time.Second),
		}
		if err := s.Insert(j); err != nil {
			t.Fatalf("Insert %s: %v", id, err)
		}
	}

	list, err := s.ListFiltered(JobFilter{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3, got %d", len(list))
	}
	if list[0].ID != "j3" || list[2].ID != "j1" {
		t.Errorf("order: got %q %q %q, want j3 j2 j1", list[0].ID, list[1].ID, list[2].ID)
	}
}

func TestListForService(t *testing.T) {
	s := newTestStore(t)
	base := time.Now().UTC().Truncate(time.Second)
	insert := func(id string, offset time.Duration, compose, service string) {
		job := makeJob(id, "myapp", "reg/myapp:"+id)
		job.CreatedAt = base.Add(offset)
		job.UpdatedAt = job.CreatedAt
		if err := s.Insert(job); err != nil {
			t.Fatal(err)
		}
		if compose != "" {
			if err := s.UpdateDiscovery(id, compose, service, "shop"); err != nil {
				t.Fatal(err)
			}
		}
	}
	insert("old", 0, "/srv/a/compose.yml", "web")
	insert("new", time.Minute, "/srv/a/compose.yml", "web")
	insert("same-second-first", 2*time.Minute, "/srv/a/compose.yml", "web")
	insert("same-second-second", 2*time.Minute, "/srv/a/compose.yml", "web")
	insert("other-service", time.Minute, "/srv/a/compose.yml", "db")
	insert("other-file", time.Minute, "/srv/b/compose.yml", "web")
	insert("undiscovered", time.Minute, "", "")

	got, err := s.ListForService("/srv/a/compose.yml", "web", "shop", 0)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, j := range got {
		ids = append(ids, j.ID)
	}
	if want := "same-second-second,same-second-first,new,old"; strings.Join(ids, ",") != want {
		t.Errorf("ids = %v, want %s", ids, want)
	}

	limited, _ := s.ListForService("/srv/a/compose.yml", "web", "shop", 2)
	if len(limited) != 2 {
		t.Errorf("limit 2 returned %d", len(limited))
	}
}

func TestParseTime_UnrecognisedFormat(t *testing.T) {
	got := parseTime("not-a-date")
	if !got.IsZero() {
		t.Errorf("expected zero time for unrecognised format, got %v", got)
	}
}

func TestParseTime_EmptyString(t *testing.T) {
	got := parseTime("")
	if !got.IsZero() {
		t.Errorf("expected zero time for empty string, got %v", got)
	}
}

func TestParseTime_ValidRFC3339(t *testing.T) {
	want, _ := time.Parse(time.RFC3339, "2024-01-15T10:30:00Z")
	got := parseTime("2024-01-15T10:30:00Z")
	if !got.Equal(want) {
		t.Errorf("parseTime(RFC3339): got %v, want %v", got, want)
	}
}

func TestParseTime_SQLiteFormat(t *testing.T) {
	// SQLite CURRENT_TIMESTAMP uses "YYYY-MM-DD HH:MM:SS" format.
	want, _ := time.Parse("2006-01-02 15:04:05", "2024-01-15 10:30:00")
	got := parseTime("2024-01-15 10:30:00")
	if !got.Equal(want) {
		t.Errorf("parseTime(sqlite): got %v, want %v", got, want)
	}
}

func TestOpenLogAndAppendLogLine(t *testing.T) {
	dir := t.TempDir()
	if err := EnsureLogDir(dir); err != nil {
		t.Fatal(err)
	}
	logPath := LogPath(dir, "job-open-test")

	f, err := OpenLog(logPath)
	if err != nil {
		t.Fatalf("OpenLog: %v", err)
	}
	defer f.Close()

	if err := AppendLogLine(f, "first"); err != nil {
		t.Fatalf("AppendLogLine 1: %v", err)
	}
	if err := AppendLogLine(f, "second"); err != nil {
		t.Fatalf("AppendLogLine 2: %v", err)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	content := string(data)
	for _, want := range []string{"first", "second"} {
		if !strings.Contains(content, want) {
			t.Errorf("log file missing %q, content: %q", want, content)
		}
	}
}

func TestLogHelpers(t *testing.T) {
	dir := t.TempDir()

	t.Run("EnsureLogDir creates directory", func(t *testing.T) {
		if err := EnsureLogDir(dir); err != nil {
			t.Fatalf("EnsureLogDir: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "logs")); err != nil {
			t.Errorf("logs dir not created: %v", err)
		}
	})

	t.Run("LogPath returns correct path", func(t *testing.T) {
		got := LogPath(dir, "abc-123")
		want := filepath.Join(dir, "logs", "abc-123.log")
		if got != want {
			t.Errorf("LogPath: got %q, want %q", got, want)
		}
	})

	t.Run("AppendLog writes lines", func(t *testing.T) {
		if err := EnsureLogDir(dir); err != nil {
			t.Fatal(err)
		}
		logPath := LogPath(dir, "job-42")

		if err := AppendLog(logPath, "first line"); err != nil {
			t.Fatalf("AppendLog: %v", err)
		}
		if err := AppendLog(logPath, "second line"); err != nil {
			t.Fatalf("AppendLog: %v", err)
		}

		data, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		content := string(data)
		if len(content) == 0 {
			t.Error("log file is empty")
		}
		// Each line should contain a timestamp prefix and the message.
		for _, want := range []string{"first line", "second line"} {
			if !strings.Contains(content, want) {
				t.Errorf("log file missing %q, content: %q", want, content)
			}
		}
	})
}

func TestMarkInterruptedJobsFailed_ReturnsTheRolloutsItCutOff(t *testing.T) {
	store := newTestStore(t)
	for _, id := range []string{"rolling", "early", "done"} {
		if err := store.Insert(makeJob(id, "app", "app:v1")); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateStatus(id, StatusRunning, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"rolling", "done"} {
		for _, draining := range []bool{false, true} {
			if err := store.UpdateRollout(id, Rollout{Project: "shop", Service: "web", Containers: []string{"a", "b"}, Draining: draining}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := store.UpdateStatus("done", StatusSuccess, nil); err != nil {
		t.Fatal(err)
	}

	// A row this build cannot read must not hide the others.
	if _, err := store.db.ExecContext(t.Context(), `UPDATE jobs SET rollout = 'x' WHERE id = 'early'`); err != nil {
		t.Fatal(err)
	}

	// The second start stands for a crash before the cleanup was done: it gets the rollout again.
	for range 2 {
		_, got := store.MarkInterruptedJobsFailed()
		if len(got) != 1 || got[0].JobID != "rolling" || got[0].Project != "shop" || got[0].Service != "web" || len(got[0].Containers) != 2 || !got[0].Draining {
			t.Errorf("rollouts = %+v, want the running job's, as last stored", got)
		}
	}
	if err := store.ClearRollout("rolling"); err != nil {
		t.Fatal(err)
	}
	if _, got := store.MarkInterruptedJobsFailed(); len(got) != 0 {
		t.Errorf("after the cleanup a start returned %+v, want nothing", got)
	}
}

func TestStartDrain_DropsTheOtherRolloutsOfTheService(t *testing.T) {
	store := newTestStore(t)
	put := func(id, project, service string) {
		if err := store.Insert(makeJob(id, "app", "app:v1")); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateRollout(id, Rollout{Project: project, Service: service, Containers: []string{"a"}}); err != nil {
			t.Fatal(err)
		}
	}
	put("older", "shop", "web")
	put("worker", "shop", "worker")
	put("blog", "blog", "web")
	put("broken", "shop", "web")
	put("now", "shop", "web")
	if _, err := store.db.ExecContext(t.Context(), `UPDATE jobs SET rollout = 'x' WHERE id = 'broken'`); err != nil {
		t.Fatal(err)
	}

	if err := store.StartDrain("now", Rollout{Project: "shop", Service: "web", Containers: []string{"b"}}); err != nil {
		t.Fatal(err)
	}
	draining := map[string]bool{}
	_, rollouts := store.MarkInterruptedJobsFailed()
	for _, r := range rollouts {
		draining[r.JobID] = r.Draining
	}
	if want := map[string]bool{"worker": false, "blog": false, "now": true}; !maps.Equal(draining, want) {
		t.Errorf("stored rollouts (draining) = %v, want %v", draining, want)
	}
}

func TestMarkInterruptedJobsFailed(t *testing.T) {
	store := newTestStore(t)
	for _, j := range []struct {
		id     string
		status JobStatus
	}{{"q", StatusQueued}, {"r", StatusRunning}, {"s", StatusSuccess}, {"f", StatusFailed}} {
		job := makeJob(j.id, "app", "app:v1")
		if err := store.Insert(job); err != nil {
			t.Fatalf("insert %s: %v", j.id, err)
		}
		if j.status != StatusQueued {
			if err := store.UpdateStatus(j.id, j.status, nil); err != nil {
				t.Fatalf("update %s: %v", j.id, err)
			}
		}
	}

	store.MarkInterruptedJobsFailed()

	want := map[string]JobStatus{"q": StatusFailed, "r": StatusFailed, "s": StatusSuccess, "f": StatusFailed}
	for id, st := range want {
		got, err := store.Get(id)
		if err != nil || got == nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if got.Status != st {
			t.Errorf("job %s status = %q, want %q", id, got.Status, st)
		}
	}
	for _, id := range []string{"q", "r"} {
		got, _ := store.Get(id)
		if got.Error == nil || !strings.Contains(*got.Error, "interrupted") {
			t.Errorf("job %s error = %v, want interrupted message", id, got.Error)
		}
	}
	if q, _ := store.Get("q"); q.Error == nil || !strings.Contains(*q.Error, "before the job started") {
		t.Errorf("queued job error = %v, want 'before the job started'", q.Error)
	}
	if s, _ := store.Get("s"); s.Error != nil {
		t.Errorf("successful job error = %v, want nil", s.Error)
	}
}
