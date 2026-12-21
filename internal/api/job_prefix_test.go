package api_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
)

const (
	prefixA = "7c1e0b2a-0000-4000-8000-000000000001"
	prefixB = "7c1e9d44-0000-4000-8000-000000000002"
)

func insertPrefixJobs(t *testing.T, store *db.Store, dataDir string) {
	t.Helper()
	for _, id := range []string{prefixA, prefixB} {
		if err := store.Insert(db.Job{ID: id, App: "web", Status: db.StatusSuccess, ImageTag: myRepo + ":v1",
			CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if err := db.AppendLog(db.LogPath(dataDir, id), "line of "+id[:8]); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJobPrefix_OneTwoAndNoMatch(t *testing.T) {
	srv, store, dataDir := newTestServer(t)
	insertPrefixJobs(t, store, dataDir)

	for _, suffix := range []string{"", "/logs", "/container-logs"} {
		// One match answers.
		w := doRequest(t, srv, http.MethodGet, "/jobs/7c1e0b"+suffix, "", authHeader())
		wantCode := http.StatusOK
		if suffix == "/container-logs" {
			wantCode = http.StatusNotFound // the job resolved, it has no container log
		}
		if w.Code != wantCode {
			t.Errorf("one match%s: status %d, want %d: %s", suffix, w.Code, wantCode, w.Body.String())
		}
		switch suffix {
		case "":
			if !strings.Contains(w.Body.String(), prefixA) {
				t.Errorf("one match: body %s lacks the full ID", w.Body.String())
			}
		case "/logs":
			if !strings.Contains(w.Body.String(), "line of 7c1e0b2a") {
				t.Errorf("one match: log body %s", w.Body.String())
			}
		}

		// Two matches answer 409 and name both.
		w = doRequest(t, srv, http.MethodGet, "/jobs/7c1e"+suffix, "", authHeader())
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), prefixA) || !strings.Contains(w.Body.String(), prefixB) {
			t.Errorf("two matches%s: status %d, body %s", suffix, w.Code, w.Body.String())
		}

		// None is 404, and so is a prefix under 4 characters.
		for _, id := range []string{"ffff", "7c1"} {
			if w = doRequest(t, srv, http.MethodGet, "/jobs/"+id+suffix, "", authHeader()); w.Code != http.StatusNotFound {
				t.Errorf("no match %q%s: status %d, want 404", id, suffix, w.Code)
			}
		}
	}
}

// A deploy token never learns of a job outside its repository, not even through a prefix.
func TestJobPrefix_DeployTokenSeesOnlyItsOwnJobs(t *testing.T) {
	srv, store, dataDir := newTestServer(t)
	insertPrefixJobs(t, store, dataDir)
	other := db.Job{ID: "7c1e5555-0000-4000-8000-000000000003", App: "other", Status: db.StatusSuccess, ImageTag: "ghcr.io/else/other:v1",
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := store.Insert(other); err != nil {
		t.Fatal(err)
	}

	if w := doRequest(t, srv, http.MethodGet, "/jobs/7c1e5", "", deployTokenHeader()); w.Code != http.StatusNotFound {
		t.Errorf("out-of-scope prefix: status %d, want 404", w.Code)
	}
	w := doRequest(t, srv, http.MethodGet, "/jobs/7c1e", "", deployTokenHeader())
	if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), other.ID) {
		t.Errorf("in-scope ambiguity: status %d, body %s", w.Code, w.Body.String())
	}
}
