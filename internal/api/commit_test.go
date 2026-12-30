package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/db"
)

// deployCommit deploys with commit (a JSON value, "" for no field) and returns the job as GET /jobs/{id} answers it.
func deployCommit(t *testing.T, commit string) (db.Job, string) {
	t.Helper()
	srv, _, _ := newTestServer(t)
	body := `{"image_tag":"localhost:7700/myapp:v1"}`
	if commit != "" {
		body = `{"image_tag":"localhost:7700/myapp:v1","commit":` + commit + `}`
	}
	w := doRequest(t, srv, http.MethodPost, "/deploy?async=true", body, authHeader())
	if w.Code != http.StatusOK {
		t.Fatalf("POST /deploy %s: %d %s", body, w.Code, w.Body.String())
	}
	var out struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	w = doRequest(t, srv, http.MethodGet, "/jobs/"+out.JobID, "", authHeader())
	var job db.Job
	if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
		t.Fatalf("GET /jobs/{id}: %v %s", err, w.Body.String())
	}
	list := doRequest(t, srv, http.MethodGet, "/jobs", "", authHeader())
	var jobs []db.Job
	if err := json.Unmarshal(list.Body.Bytes(), &jobs); err != nil || len(jobs) != 1 {
		t.Fatalf("GET /jobs: %v %s", err, list.Body.String())
	}
	if (jobs[0].Commit == nil) != (job.Commit == nil) || (job.Commit != nil && *jobs[0].Commit != *job.Commit) {
		t.Errorf("GET /jobs commit = %+v, GET /jobs/{id} = %+v", jobs[0].Commit, job.Commit)
	}
	return job, w.Body.String()
}

func TestDeploy_WithoutACommit(t *testing.T) {
	for _, sent := range []string{"", "{}", `{"sha":"not-hex","url":"http://example.com/c/1"}`} {
		job, body := deployCommit(t, sent)
		if job.Commit != nil || strings.Contains(body, `"commit"`) {
			t.Errorf("commit %q: job answers %s, want no commit", sent, body)
		}
	}
}

func TestDeploy_CarriesItsCommit(t *testing.T) {
	sent := db.Commit{SHA: "373644eABC", Message: "chore(deps): bump <b>it</b>", Author: "Sam Doe", URL: "https://github.com/o/r/commit/373644e"}
	raw, err := json.Marshal(sent)
	if err != nil {
		t.Fatal(err)
	}
	job, _ := deployCommit(t, string(raw))
	if job.Commit == nil || *job.Commit != sent {
		t.Errorf("commit = %+v, want %+v", job.Commit, sent)
	}
}

func TestDeploy_CommitLimits(t *testing.T) {
	for name, tc := range map[string]struct {
		sent string
		want db.Commit
	}{
		"message of three lines":   {`{"message":"feat: one\ntwo\r\nthree"}`, db.Commit{Message: "feat: one"}},
		"long message and author":  {`{"message":"` + strings.Repeat("ä", 201) + `","author":"` + strings.Repeat("x", 101) + `"}`, db.Commit{Message: strings.Repeat("ä", 200), Author: strings.Repeat("x", 100)}},
		"control characters":       {`{"message":"a\u001b[31mb\u202ec\td"}`, db.Commit{Message: "a[31mbc d"}},
		"javascript url":           {`{"sha":"abc","url":"javascript:alert(1)"}`, db.Commit{SHA: "abc"}},
		"url with credentials":     {`{"sha":"abc","url":"https://token@example.com/c"}`, db.Commit{SHA: "abc"}},
		"url without a host":       {`{"sha":"abc","url":"https:///c"}`, db.Commit{SHA: "abc"}},
		"sha too long, url spaced": {`{"author":"a","sha":"` + strings.Repeat("a", 65) + `","url":"https://example.com/a b"}`, db.Commit{Author: "a"}},
	} {
		t.Run(name, func(t *testing.T) {
			job, body := deployCommit(t, tc.sent)
			if job.Commit == nil || *job.Commit != tc.want {
				t.Errorf("job answers %s, want commit %+v", body, tc.want)
			}
		})
	}
}

func TestRollback_CarriesTheCommitOfThatVersion(t *testing.T) {
	srv, store, _ := rollbackFixture(t)
	old := &db.Commit{SHA: "abc123", Message: "feat: v1", Author: "Sam", URL: "https://example.com/c/abc123"}
	// The job of v1 the history holds records none; an earlier one of the same image does.
	job, err := store.Get("j-v1")
	if err != nil || job == nil {
		t.Fatalf("j-v1: %v", err)
	}
	first := *job
	first.ID, first.Commit, first.CreatedAt = "j-v1-first", old, job.CreatedAt.Add(-time.Second)
	if err := store.Insert(first); err != nil {
		t.Fatal(err)
	}

	out, _ := postRollback(t, srv, `{"service":"web"}`, authHeader(), http.StatusOK)
	rolled, err := store.Get(out.JobID)
	if err != nil || rolled == nil || rolled.Commit == nil || *rolled.Commit != *old {
		t.Errorf("rollback job = %+v (%v), want commit %+v", rolled, err, old)
	}

	out, _ = postRollback(t, srv, `{"service":"web","to":"v0"}`, authHeader(), http.StatusOK)
	if rolled, _ := store.Get(out.JobID); rolled == nil || rolled.Commit != nil {
		t.Errorf("rollback to a version without a commit = %+v", rolled)
	}
}

func TestServices_LastJobCarriesItsCommit(t *testing.T) {
	srv, store, _ := rollbackFixture(t)
	out, _ := postRollback(t, srv, `{"service":"web"}`, authHeader(), http.StatusOK)
	last := func() *api.ServiceJob {
		t.Helper()
		w := doRequest(t, srv, http.MethodGet, "/services?service=web", "", authHeader())
		var got []api.Service
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got) != 1 || got[0].LastJob == nil {
			t.Fatalf("GET /services: %v %s", err, w.Body.String())
		}
		return got[0].LastJob
	}
	if j := last(); j.ID != out.JobID || j.Commit != nil {
		t.Errorf("last_job = %+v, want the rollback without a commit", j)
	}
	compose, err := store.Get("j-v2")
	if err != nil || compose == nil {
		t.Fatal(err)
	}
	job := *compose
	job.ID, job.CreatedAt, job.Commit = "j-new", job.CreatedAt.Add(time.Hour), &db.Commit{Message: "feat: new"}
	if err := store.Insert(job); err != nil {
		t.Fatal(err)
	}
	if j := last(); j.Commit == nil || *j.Commit != *job.Commit {
		t.Errorf("last_job = %+v, want commit %+v", j, job.Commit)
	}
}
