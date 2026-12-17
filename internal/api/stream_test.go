package api_test

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/jobs"
)

// liveStream serves the log stream of one job and returns a reader of its events.
func liveStream(t *testing.T, status db.JobStatus) (*bufio.Scanner, *db.Store, string, *jobs.LogFeed) {
	t.Helper()
	_, store, dataDir := newTestServer(t)
	if err := db.EnsureLogDir(dataDir); err != nil {
		t.Fatal(err)
	}
	job := db.Job{ID: "live", App: "app", Status: status, ImageTag: "reg/app:v1", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := store.Insert(job); err != nil {
		t.Fatal(err)
	}
	feed := &jobs.LogFeed{}
	r := chi.NewRouter()
	r.Get("/jobs/{id}/logs", api.StreamLogsHandler(store, dataDir, feed))
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/jobs/live/logs", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return bufio.NewScanner(resp.Body), store, db.LogPath(dataDir, "live"), feed
}

// next returns the next data event of the stream, blocking until the server sends one.
func next(t *testing.T, events *bufio.Scanner) string {
	t.Helper()
	for events.Scan() {
		if line := events.Text(); len(line) > 6 && line[:6] == "data: " {
			return line[6:]
		}
	}
	t.Fatalf("the stream ended: %v", events.Err())
	return ""
}

// A running job's stream delivers each line when the job writes it, a line that is written in two
// pieces as one line, and ends with [DONE] when the job finishes: no timer is involved.
func TestStreamLogs_RunningJobIsFollowedLive(t *testing.T) {
	events, store, logPath, feed := liveStream(t, db.StatusRunning)

	if err := db.AppendLog(logPath, "first"); err != nil {
		t.Fatal(err)
	}
	feed.Notify("live")
	if got := next(t, events); got == "" || got[len(got)-5:] != "first" {
		t.Errorf("first event = %q", got)
	}

	f, err := db.OpenLog(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("par"); err != nil {
		t.Fatal(err)
	}
	feed.Notify("live") // the start of a line: nothing to send yet
	if _, err := f.WriteString("tial\n"); err != nil {
		t.Fatal(err)
	}
	feed.Notify("live")
	if got := next(t, events); got != "partial" {
		t.Errorf("a line written in two pieces arrived as %q", got)
	}

	if err := store.UpdateOutcome("live", db.StatusSuccess, nil, nil); err != nil {
		t.Fatal(err)
	}
	feed.Notify("live")
	if got := next(t, events); got != "[DONE]" {
		t.Errorf("last event = %q, want [DONE]", got)
	}
}

// A queued job whose log file is not there yet is waited for, not given up on.
func TestStreamLogs_WaitsForTheLogFileOfAQueuedJob(t *testing.T) {
	events, _, logPath, feed := liveStream(t, db.StatusQueued)
	if err := db.AppendLog(logPath, "queued"); err != nil {
		t.Fatal(err)
	}
	feed.Notify("live")
	if got := next(t, events); got[len(got)-6:] != "queued" {
		t.Errorf("event = %q", got)
	}
}
