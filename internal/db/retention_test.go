package db

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func memoryDB(t *testing.T) *sql.DB {
	t.Helper()
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	database.SetMaxOpenConns(1)
	t.Cleanup(func() { database.Close() })
	return database
}

func userVersion(t *testing.T, database *sql.DB) int {
	t.Helper()
	var v int
	if err := database.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func hasIndex(t *testing.T, database *sql.DB, name string) bool {
	t.Helper()
	var n int
	if err := database.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?", name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func TestMigrate_NewDatabaseGetsTheCurrentVersionAndIndex(t *testing.T) {
	database := memoryDB(t)
	if err := migrate(database); err != nil {
		t.Fatal(err)
	}
	if v := userVersion(t, database); v != schemaVersion {
		t.Errorf("user_version = %d, want %d", v, schemaVersion)
	}
	if !hasIndex(t, database, "jobs_service_history") {
		t.Error("the service history index is missing")
	}
	// A second run changes nothing and does not fail.
	if err := migrate(database); err != nil {
		t.Errorf("second migrate: %v", err)
	}
}

// A production database from before user_version has every column and a user_version of 0.
func TestMigrate_UpgradesAFullDatabaseWithoutUserVersion(t *testing.T) {
	database := memoryDB(t)
	if _, err := database.ExecContext(t.Context(), `CREATE TABLE jobs (id TEXT PRIMARY KEY, app TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'queued',
		image_tag TEXT NOT NULL, trigger TEXT NOT NULL DEFAULT 'deploy', compose_path TEXT, service TEXT, error TEXT, failure TEXT, trace_id TEXT,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(t.Context(), `INSERT INTO jobs (id, app, image_tag, trigger, trace_id) VALUES ('kept', 'web', 'web:v1', 'rollback', 'trace')`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(database); err != nil {
		t.Fatal(err)
	}
	if v := userVersion(t, database); v != schemaVersion {
		t.Errorf("user_version = %d, want %d", v, schemaVersion)
	}
	if !hasIndex(t, database, "jobs_service_history") {
		t.Error("the service history index is missing")
	}
	got, err := NewStore(database).Get("kept")
	if err != nil || got == nil || got.Trigger != TriggerRollback || got.TraceID != "trace" {
		t.Errorf("job after upgrade = %+v (%v)", got, err)
	}
}

func TestMigrate_LegacyDatabaseGainsEveryColumnAndTheVersion(t *testing.T) {
	database := memoryDB(t)
	if _, err := database.ExecContext(t.Context(), `CREATE TABLE jobs (id TEXT PRIMARY KEY, app TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'queued',
		image_tag TEXT NOT NULL, error TEXT,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(t.Context(), `INSERT INTO jobs (id, app, image_tag) VALUES ('old', 'web', 'web:v1')`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(database); err != nil {
		t.Fatal(err)
	}
	store := NewStore(database)
	old, err := store.Get("old")
	if err != nil || old == nil || old.Trigger != TriggerDeploy {
		t.Fatalf("old job = %+v (%v)", old, err)
	}
	if err := store.UpdateDiscovery("old", "/apps/web/compose.yml", "web", "shop"); err != nil {
		t.Errorf("compose_path and service must exist: %v", err)
	}
	if v := userVersion(t, database); v != schemaVersion {
		t.Errorf("user_version = %d, want %d", v, schemaVersion)
	}
}

func TestList_CapsTheLimit(t *testing.T) {
	store := newTestStore(t)
	for i := range MaxListLimit + 10 {
		if err := store.Insert(makeJob(fmt.Sprintf("job-%04d", i), "app", "app:v1")); err != nil {
			t.Fatal(err)
		}
	}
	for limit, want := range map[int]int{0: DefaultListLimit, 5: 5, MaxListLimit: MaxListLimit, 100000: MaxListLimit} {
		jobs, err := store.ListFiltered(JobFilter{}, limit)
		if err != nil || len(jobs) != want {
			t.Errorf("limit %d: got %d jobs (%v), want %d", limit, len(jobs), err, want)
		}
	}
}

func TestByPrefix(t *testing.T) {
	store := newTestStore(t)
	for _, id := range []string{"7c1e0b2a-1", "7c1e9d44-2", "5d20c441-3"} {
		if err := store.Insert(makeJob(id, "app", "app:v1")); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		prefix string
		want   []string
	}{
		{"7c1e0b", []string{"7c1e0b2a-1"}},
		{"7C1E0B", []string{"7c1e0b2a-1"}},
		{"7c1e", []string{"7c1e0b2a-1", "7c1e9d44-2"}},
		{"ffff", nil},
		{"7c1", nil}, // shorter than MinIDPrefix
	} {
		jobs, err := store.ByPrefix(c.prefix, 10)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, j := range jobs {
			got = append(got, j.ID)
		}
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("prefix %q = %v, want %v", c.prefix, got, c.want)
		}
	}
}

func TestPruneJobs(t *testing.T) {
	store := newTestStore(t)
	dataDir := t.TempDir()
	if err := EnsureLogDir(dataDir); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-48 * time.Hour)
	for _, j := range []struct {
		id      string
		status  JobStatus
		created time.Time
	}{
		{"old-ok", StatusSuccess, old},
		{"old-failed", StatusFailed, old},
		{"old-running", StatusRunning, old},
		{"fresh-ok", StatusSuccess, time.Now().UTC()},
	} {
		job := makeJob(j.id, "app", "app:v1")
		job.CreatedAt, job.UpdatedAt = j.created, j.created
		if err := store.Insert(job); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateStatus(j.id, j.status, nil); err != nil {
			t.Fatal(err)
		}
		if err := AppendLog(LogPath(dataDir, j.id), "line"); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(ContainerLogPath(dataDir, "old-failed"), []byte("crash"), 0o600); err != nil {
		t.Fatal(err)
	}

	if n, err := store.PruneJobs(dataDir, 0, 5); err != nil || n != 0 {
		t.Fatalf("retention 0 removed %d (%v), want 0", n, err)
	}
	if n, err := store.PruneJobs(dataDir, 1, 5); err != nil || n != 2 {
		t.Fatalf("removed %d (%v), want 2", n, err)
	}
	for id, wantRow := range map[string]bool{"old-ok": false, "old-failed": false, "old-running": true, "fresh-ok": true} {
		got, _ := store.Get(id)
		if (got != nil) != wantRow {
			t.Errorf("row %s present = %v, want %v", id, got != nil, wantRow)
		}
		_, statErr := os.Stat(LogPath(dataDir, id))
		if (statErr == nil) != wantRow {
			t.Errorf("log %s present = %v, want %v", id, statErr == nil, wantRow)
		}
	}
	if _, err := os.Stat(ContainerLogPath(dataDir, "old-failed")); !os.IsNotExist(err) {
		t.Errorf("the container log of a removed job is still there (%v)", err)
	}
}

// The default rollback target is read below the running version's deploy job, so a kept tag keeps it.
func TestPruneJobs_KeepsTheDeployJobOfAKeptTag(t *testing.T) {
	store := newTestStore(t)
	compose, service := "/apps/app/compose.yml", "web"
	base := time.Now().UTC().Add(-90 * 24 * time.Hour)
	for i, j := range []struct{ id, tag, trigger string }{
		{"v1-deploy-old", "app:v1", TriggerDeploy}, {"v1-deploy", "app:v1", TriggerDeploy},
		{"v2", "app:v2", TriggerDeploy}, {"v1-rollback", "app:v1", TriggerRollback},
	} {
		job := makeJob(j.id, "app", j.tag)
		job.Trigger, job.Status = j.trigger, StatusSuccess
		job.ComposePath, job.Service = &compose, &service
		job.CreatedAt = base.Add(time.Duration(i) * time.Hour)
		if err := store.Insert(job); err != nil {
			t.Fatal(err)
		}
	}

	if n, err := store.PruneJobs(t.TempDir(), 30, 2); err != nil || n != 1 {
		t.Fatalf("removed %d (%v), want 1 (v1-deploy-old)", n, err)
	}
	for _, id := range []string{"v1-deploy", "v2", "v1-rollback"} {
		if got, _ := store.Get(id); got == nil {
			t.Errorf("row %s was removed", id)
		}
	}
}

// The newest successful job of each of a service's keepTags newest tags is a rollback target and stays.
func TestPruneJobs_KeepsTheRollbackTargets(t *testing.T) {
	store := newTestStore(t)
	dataDir := t.TempDir()
	if err := EnsureLogDir(dataDir); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-90 * 24 * time.Hour)
	// v1 twice (the older one is no target), v2, v3, then a failed job of v3.
	for i, j := range []struct {
		id, tag string
		status  JobStatus
	}{
		{"v1-old", "app:v1", StatusSuccess}, {"v1-new", "app:v1", StatusSuccess}, {"v2", "app:v2", StatusSuccess},
		{"v3", "app:v3", StatusSuccess}, {"v3-failed", "app:v3", StatusFailed},
	} {
		job := makeJob(j.id, "app", j.tag)
		job.CreatedAt = base.Add(time.Duration(i) * time.Hour)
		job.UpdatedAt = job.CreatedAt
		if err := store.Insert(job); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateDiscovery(j.id, "/apps/app/compose.yml", "web", "shop"); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateStatus(j.id, j.status, nil); err != nil {
			t.Fatal(err)
		}
	}

	// ROLLHOOK_IMAGE_KEEP_COUNT=0 prunes no image: every tag's newest successful job stays.
	if n, err := store.PruneJobs(dataDir, 30, 0); err != nil || n != 2 {
		t.Fatalf("keepTags 0 removed %d (%v), want 2 (the older v1 and the failed job)", n, err)
	}
	if n, err := store.PruneJobs(dataDir, 30, 2); err != nil || n != 1 {
		t.Fatalf("removed %d (%v), want 1 (v1-new)", n, err)
	}
	for id, want := range map[string]bool{"v1-old": false, "v1-new": false, "v2": true, "v3": true, "v3-failed": false} {
		if got, _ := store.Get(id); (got != nil) != want {
			t.Errorf("row %s present = %v, want %v", id, got != nil, want)
		}
	}
}
