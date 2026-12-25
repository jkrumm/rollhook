package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

// A crash sends nothing, so the next start sends the failure notice, and only that one.
func TestRestart_NotifiesTheInterruptedJobOnce(t *testing.T) {
	notices := make(chan db.Job, 4)
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var job db.Job
		if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
			t.Error(err)
		}
		notices <- job
	}))
	defer hook.Close()
	t.Setenv("NOTIFICATION_WEBHOOK_URL", hook.URL)
	t.Setenv("NTFY_URL", "")

	dir := t.TempDir()
	sqlDB, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	store := db.NewStore(sqlDB)
	now := time.Now().UTC()
	if err := store.Insert(db.Job{ID: "cut-off", App: "app", ImageTag: "app:v1", Status: db.StatusRunning, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	for start, want := range []int{1, 0} {
		failed, rollouts := store.MarkInterruptedJobsFailed()
		srv, err := New(Params{
			Config: config.Config{DataDir: dir}, Secret: testSecret, PublicURL: testURL, Store: store,
			Docker: dockertest.New(), Interrupted: rollouts, InterruptedJobs: failed,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !srv.exec.Drain(5 * time.Second) {
			t.Fatal("the notices did not finish")
		}
		if len(notices) != want {
			t.Fatalf("start %d: %d notices, want %d", start, len(notices), want)
		}
		if want == 1 {
			if job := <-notices; job.ID != "cut-off" || job.Failure == nil || job.Failure.Kind != db.FailureInterrupted {
				t.Errorf("notice = %+v, want the cut-off job as interrupted", job)
			}
		}
	}
}
