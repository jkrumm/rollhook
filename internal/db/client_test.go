package db

import (
	"testing"
)

// A database of schema version 1, which had no rollout column, gets it and keeps its rows.
func TestOpen_UpgradesVersion1(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewStore(database).Insert(makeJob("old", "app", "app:v1")); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"ALTER TABLE jobs DROP COLUMN rollout", "PRAGMA user_version = 1"} {
		if _, err := database.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	database.Close()

	if database, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := NewStore(database)
	if err := store.UpdateRollout("old", Rollout{Project: "shop", Service: "web", Containers: []string{"a"}}); err != nil {
		t.Fatalf("store a rollout after the upgrade: %v", err)
	}
	if _, got := store.MarkInterruptedJobsFailed(); len(got) != 1 || got[0].JobID != "old" {
		t.Errorf("rollouts = %+v, want the one of the kept row", got)
	}
}

// A job of schema version 2 has no project after the upgrade and matches any.
func TestOpen_UpgradesVersion2(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(database)
	if err := store.Insert(makeJob("old", "app", "app:v1")); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDiscovery("old", "/srv/app/compose.yml", "web", ""); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"ALTER TABLE jobs DROP COLUMN project", "PRAGMA user_version = 2"} {
		if _, err := database.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	database.Close()

	if database, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	jobs, err := NewStore(database).ListForService("/srv/app/compose.yml", "web", "shop", 0)
	if err != nil || len(jobs) != 1 || jobs[0].Project != nil {
		t.Errorf("jobs = %+v (%v), want the kept row without a project", jobs, err)
	}
}

func TestOpen_PingSucceeds(t *testing.T) {
	dir := t.TempDir()
	database, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer database.Close()

	if err := database.PingContext(t.Context()); err != nil {
		t.Errorf("Ping failed after Open: %v", err)
	}
}
