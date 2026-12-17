package api_test

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/accesstoken"
	"github.com/jkrumm/rollhook/internal/db"
)

const crashOutput = "FATAL: cannot open /run/secrets/db-password (token=hunter2)"

// failedJobWithContainerLog inserts a failed job whose rollback saved crashOutput.
func failedJobWithContainerLog(t *testing.T, store *db.Store, dataDir, id string) {
	t.Helper()
	j := db.Job{ID: id, App: "myapp", Status: db.StatusFailed, ImageTag: myRepo + ":v1", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := store.Insert(j); err != nil {
		t.Fatalf("insert job: %v", err)
	}
	if err := db.EnsureLogDir(dataDir); err != nil {
		t.Fatal(err)
	}
	if err := db.AppendLog(db.LogPath(dataDir, id), "[executor] ERROR: container abc became unhealthy"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db.ContainerLogPath(dataDir, id), []byte(crashOutput+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestContainerLogs_SecretAndReadAndOperateTokens(t *testing.T) {
	srv, store, dataDir := newTestServer(t)
	failedJobWithContainerLog(t, store, dataDir, "job-1")

	for name, auth := range map[string]string{
		"secret":  authHeader(),
		"read":    accessHeader(accesstoken.Read),
		"operate": accessHeader(accesstoken.Operate),
	} {
		w := doRequest(t, srv, http.MethodGet, "/jobs/job-1/container-logs", "", auth)
		if w.Code != http.StatusOK {
			t.Errorf("%s: status %d: %s", name, w.Code, w.Body.String())
			continue
		}
		if !strings.Contains(w.Body.String(), crashOutput) {
			t.Errorf("%s: body = %q, want the container output", name, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Errorf("%s: Content-Type = %q, want text/plain", name, ct)
		}
	}
}

func TestContainerLogs_DeployTokenIsForbidden(t *testing.T) {
	srv, store, dataDir := newTestServer(t)
	failedJobWithContainerLog(t, store, dataDir, "job-1")

	// The token of the job's own repository: it may read the job, not an app's crash output.
	w := doRequest(t, srv, http.MethodGet, "/jobs/job-1", "", deployTokenHeader(myRepo))
	if w.Code != http.StatusOK {
		t.Fatalf("the deploy token must read its own job: status %d", w.Code)
	}
	w = doRequest(t, srv, http.MethodGet, "/jobs/job-1/container-logs", "", deployTokenHeader(myRepo))
	if w.Code != http.StatusForbidden {
		t.Errorf("deploy token: status %d, want 403: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), crashOutput) {
		t.Error("the 403 body leaked the container output")
	}
}

// The job a deploy token reads names the failure but not the container's own output: a health
// check prints what the app printed, and a CI run's log is public for a public repository.
func TestGetJob_DeployTokenDoesNotSeeHealthOutput(t *testing.T) {
	srv, store, _ := newTestServer(t)
	insertJob(t, store, "job-1", myRepo+":v1")
	msg := "container abc became unhealthy"
	failure := &db.Failure{Kind: db.FailureUnhealthy, Message: msg, Hint: "Read the container output.",
		Container: &db.ContainerFailure{ID: "abc", HealthOutput: crashOutput}}
	if err := store.UpdateOutcome("job-1", db.StatusFailed, &msg, failure); err != nil {
		t.Fatal(err)
	}

	scoped := doRequest(t, srv, http.MethodGet, "/jobs/job-1", "", deployTokenHeader(myRepo))
	if scoped.Code != http.StatusOK || strings.Contains(scoped.Body.String(), "hunter2") {
		t.Errorf("deploy token: status %d, body %s", scoped.Code, scoped.Body.String())
	}
	if !strings.Contains(scoped.Body.String(), `"kind":"unhealthy"`) || !strings.Contains(scoped.Body.String(), `"id":"abc"`) {
		t.Errorf("deploy token must still see kind and container ID: %s", scoped.Body.String())
	}
	for name, auth := range map[string]string{"secret": authHeader(), "read": accessHeader(accesstoken.Read)} {
		w := doRequest(t, srv, http.MethodGet, "/jobs/job-1", "", auth)
		if !strings.Contains(w.Body.String(), "hunter2") {
			t.Errorf("%s must see the health output: %s", name, w.Body.String())
		}
	}
}

func TestContainerLogs_RefusedWithoutOrWithABadCredential(t *testing.T) {
	srv, store, dataDir := newTestServer(t)
	failedJobWithContainerLog(t, store, dataDir, "job-1")

	if w := doRequest(t, srv, http.MethodGet, "/jobs/job-1/container-logs", "", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no credential: status %d, want 401", w.Code)
	}
	if w := doRequest(t, srv, http.MethodGet, "/jobs/job-1/container-logs", "", "Bearer wrong"); w.Code != http.StatusForbidden {
		t.Errorf("wrong credential: status %d, want 403", w.Code)
	}
}

func TestContainerLogs_NotFound(t *testing.T) {
	srv, store, _ := newTestServer(t)
	insertJob(t, store, "job-ok", myRepo+":v1") // a job that never failed has no container log

	if w := doRequest(t, srv, http.MethodGet, "/jobs/nope/container-logs", "", authHeader()); w.Code != http.StatusNotFound {
		t.Errorf("unknown job: status %d, want 404", w.Code)
	}
	if w := doRequest(t, srv, http.MethodGet, "/jobs/job-ok/container-logs", "", authHeader()); w.Code != http.StatusNotFound {
		t.Errorf("job without a container log: status %d, want 404", w.Code)
	}
}

// The container's output is kept apart: the job log is what a CI run streams, and
// for a public repository that stream is public.
func TestJobLogs_NeverCarryTheContainerOutput(t *testing.T) {
	srv, store, dataDir := newTestServer(t)
	failedJobWithContainerLog(t, store, dataDir, "job-1")

	for name, auth := range map[string]string{"secret": authHeader(), "deploy token": deployTokenHeader(myRepo)} {
		w := doRequest(t, srv, http.MethodGet, "/jobs/job-1/logs", "", auth)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: logs status %d: %s", name, w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "became unhealthy") {
			t.Errorf("%s: the job log lost its own lines: %q", name, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "hunter2") || strings.Contains(w.Body.String(), crashOutput) {
			t.Errorf("%s: the job log carries the container output: %q", name, w.Body.String())
		}
	}
}
