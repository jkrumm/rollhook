package api

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/jobs"
)

// A synchronous deploy that outlasts the wait says which job to ask about.
func TestAwaitJob_TimeoutNamesTheJob(t *testing.T) {
	sqlDB, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	_, err = awaitJob(t.Context(), db.NewStore(sqlDB), &jobs.LogFeed{}, "job-1", 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "job-1") || !strings.Contains(err.Error(), "GET /jobs/job-1") {
		t.Errorf("err = %v, want the job id and GET /jobs/job-1", err)
	}
}

// awaitJob returns when the feed says the job finished, not when the safety tick next comes round:
// the job finishes one second in, and the tick is five.
func TestAwaitJob_ReturnsOnTheWakeNotTheTick(t *testing.T) {
	sqlDB, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	store := db.NewStore(sqlDB)
	job := db.Job{ID: "await", App: "app", Status: db.StatusRunning, ImageTag: "reg/app:v1", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := store.Insert(job); err != nil {
		t.Fatal(err)
	}
	feed := &jobs.LogFeed{}

	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		go func() {
			time.Sleep(time.Second)
			if err := store.UpdateOutcome("await", db.StatusSuccess, nil, nil); err != nil {
				t.Error(err)
			}
			feed.Notify("await")
		}()

		got, err := awaitJob(t.Context(), store, feed, "await", time.Minute)
		if err != nil {
			t.Fatalf("awaitJob: %v", err)
		}
		if got.Status != db.StatusSuccess {
			t.Errorf("awaitJob status = %s, want %s", got.Status, db.StatusSuccess)
		}
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("awaitJob returned after %s, want the feed's wake at 1s, not a tick", waited)
		}
	})
}
