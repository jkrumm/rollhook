package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs"
	"github.com/jkrumm/rollhook/internal/middleware"
	"github.com/jkrumm/rollhook/internal/state"
	"github.com/jkrumm/rollhook/internal/token"
)

const testSecret = "test-secret-8"

// newTestServer creates a test server with real in-memory store and executor.
// The executor's docker daemon holds images and no container, so actual deploys fail, but Submit (enqueue)
// works fine — the async worker errors silently without affecting test responses.
func newTestServer(t *testing.T) (http.Handler, *db.Store, string) {
	t.Helper()
	srv, store, dataDir, _ := newTestServerExec(t)
	return srv, store, dataDir
}

// newTestServerExec is newTestServer that also returns the executor, for tests that drain it.
func newTestServerExec(t *testing.T) (http.Handler, *db.Store, string, *jobs.Executor) {
	t.Helper()
	dataDir := t.TempDir()

	sqlDB, err := db.Open(dataDir)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	store := db.NewStore(sqlDB)

	// Images and no container: deploys fail at discovery, but Submit (enqueue) works fine. An access token deploys
	// only an image that is on the host, so the refs the tests deploy are.
	cli := dockertest.New()
	cli.AddImage(docker.Image{ID: "sha256:app", RepoTags: []string{"localhost:7700/myapp:v1", "localhost:7700/myapp:v2", "ghcr.io/user/myapp:sha-abc123", "myapp:latest"}})

	cfg := config.Load()
	cfg.DataDir = dataDir
	ctx, cancel := context.WithCancel(context.Background())
	exec := jobs.NewExecutor(ctx, store, cli, testSecret, cfg)
	// Drain the queue before TempDir cleanup so in-flight jobs close their log
	// files — otherwise RemoveAll fails on the non-empty logs/ directory.
	t.Cleanup(func() {
		cancel()
		if !exec.Drain(2 * time.Second) {
			t.Error("executor queue did not drain before cleanup — TempDir removal may fail")
		}
	})

	r := chi.NewRouter()
	humaCfg := huma.DefaultConfig("RollHook", "test")
	humaCfg.DocsPath = ""
	humaAPI := humachi.New(r, humaCfg)

	// Auth middleware matching production setup.
	humaAPI.UseMiddleware(middleware.HumaAuth(humaAPI, testSecret, nil))

	api.RegisterDeployCheck(humaAPI, cli, "")
	api.RegisterDeploy(humaAPI, exec, store, cli, cfg.SyncTimeout(), "")
	api.RegisterJobsAPI(humaAPI, store, dataDir)
	r.With(middleware.ChiAuth(testSecret, nil, "stream-job-logs")).Get("/jobs/{id}/logs", api.StreamLogsHandler(store, dataDir, exec.Logs()))

	return r, store, dataDir, exec
}

// authHeader is a push token: every operation an access token may call.
func authHeader() string { return accessHeader(token.Push) }

// --- Deploy ---

func TestDeploy_MissingImageTag(t *testing.T) {
	srv, _, _ := newTestServer(t)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/deploy",
		strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader())
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
		t.Errorf("expected 400/422, got %d", w.Code)
	}
}

// During the shutdown drain a deploy is refused with 503 and Retry-After, and leaves no job behind.
func TestDeploy_RefusedWhileDraining(t *testing.T) {
	srv, store, _, exec := newTestServerExec(t)
	exec.Drain(time.Second)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/deploy?async=true",
		strings.NewReader(`{"image_tag":"localhost:7700/myapp:v1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader())
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Retry-After"); got != state.RetryAfterSeconds {
		t.Errorf("Retry-After = %q, want %q", got, state.RetryAfterSeconds)
	}
	if jobs, err := store.List("", "", 10); err != nil || len(jobs) != 0 {
		t.Errorf("a refused deploy left jobs behind: %v (%v)", jobs, err)
	}
}

func TestDeploy_Valid(t *testing.T) {
	srv, _, _ := newTestServer(t)
	body := `{"image_tag":"localhost:7700/myapp:v1"}`
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/deploy?async=true",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader())
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK && w.Code != http.StatusCreated {
		t.Errorf("expected 200/201, got %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		JobID  string `json:"job_id"`
		App    string `json:"app"`
		Status string `json:"status"`
	}
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.JobID == "" {
		t.Error("expected non-empty job_id")
	}
	if out.App != "myapp" {
		t.Errorf("expected app=myapp, got %q", out.App)
	}
	if out.Status != "queued" {
		t.Errorf("expected status=queued, got %q", out.Status)
	}
}

func TestDeploy_Unauthorized(t *testing.T) {
	srv, _, _ := newTestServer(t)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/deploy",
		strings.NewReader(`{"image_tag":"x:v1"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

// --- Jobs list ---

func TestListJobs_Empty(t *testing.T) {
	srv, _, _ := newTestServer(t)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs", nil)
	req.Header.Set("Authorization", authHeader())
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var out []db.Job
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out) != 0 {
		t.Errorf("expected 0 jobs, got %d", len(out))
	}
}

func TestListJobs_WithFilter(t *testing.T) {
	_, store, _ := newTestServer(t)
	// Insert two jobs: one queued, one failed.
	j1 := db.Job{ID: "id-1", App: "alpha", Status: db.StatusQueued, ImageTag: "reg/alpha:v1",
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	j2 := db.Job{ID: "id-2", App: "beta", Status: db.StatusFailed, ImageTag: "reg/beta:v2",
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	_ = store.Insert(j1)
	_ = store.Insert(j2)

	// We need a fresh server pointing at the same store — rebuild with same store.
	// Re-use test convenience: build a minimal chi router inline.
	r := chi.NewRouter()
	humaCfg := huma.DefaultConfig("RollHook", "test")
	humaCfg.DocsPath = ""
	humaAPI := humachi.New(r, humaCfg)
	humaAPI.UseMiddleware(middleware.HumaAuth(humaAPI, testSecret, nil))
	api.RegisterJobsAPI(humaAPI, store, t.TempDir())

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs?status=queued", nil)
	req.Header.Set("Authorization", authHeader())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var out []db.Job
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out) != 1 || out[0].ID != "id-1" {
		t.Errorf("expected 1 queued job, got %d: %+v", len(out), out)
	}
}

// The filters of GET /jobs through the production router: by app, by status, both, a limit, and an app no job has.
func TestListJobs_FiltersByAppStatusAndLimit(t *testing.T) {
	srv, store, _ := newTestServer(t)
	now := time.Now()
	for i, j := range []db.Job{
		{ID: "a-ok", App: "alpha", Status: db.StatusSuccess, ImageTag: "reg/alpha:v1"},
		{ID: "a-bad", App: "alpha", Status: db.StatusFailed, ImageTag: "reg/alpha:v2"},
		{ID: "b-ok", App: "beta", Status: db.StatusSuccess, ImageTag: "reg/beta:v1"},
	} {
		j.CreatedAt, j.UpdatedAt = now.Add(time.Duration(i)*time.Second), now.Add(time.Duration(i)*time.Second)
		if err := store.Insert(j); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		query string
		want  []string
	}{
		{"", []string{"b-ok", "a-bad", "a-ok"}},
		{"?app=alpha", []string{"a-bad", "a-ok"}},
		{"?status=success", []string{"b-ok", "a-ok"}},
		{"?status=failed", []string{"a-bad"}},
		{"?app=alpha&status=success", []string{"a-ok"}},
		{"?app=nonexistent", []string{}},
		{"?limit=1", []string{"b-ok"}},
	}
	for _, tc := range tests {
		t.Run(tc.query, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs"+tc.query, nil)
			req.Header.Set("Authorization", authHeader())
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
			}
			var out []db.Job
			if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
				t.Fatalf("decode: %v", err)
			}
			got := []string{}
			for _, j := range out {
				got = append(got, j.ID)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("jobs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestListJobs_InvalidStatus(t *testing.T) {
	srv, _, _ := newTestServer(t)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs?status=succes", nil) // typo
	req.Header.Set("Authorization", authHeader())
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for invalid status, got %d: %s", w.Code, w.Body.String())
	}
}

// --- Get job ---

func TestGetJob_NotFound(t *testing.T) {
	srv, _, _ := newTestServer(t)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs/nonexistent", nil)
	req.Header.Set("Authorization", authHeader())
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestGetJob_Found(t *testing.T) {
	srv, store, _ := newTestServer(t)
	j := db.Job{ID: "job-abc", App: "testapp", Status: db.StatusSuccess, ImageTag: "reg/testapp:v3",
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	_ = store.Insert(j)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs/job-abc", nil)
	req.Header.Set("Authorization", authHeader())
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var got db.Job
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != "job-abc" {
		t.Errorf("expected id=job-abc, got %q", got.ID)
	}
	if got.Status != db.StatusSuccess {
		t.Errorf("expected status=success, got %q", got.Status)
	}
}

// --- SSE log stream ---

func TestStreamLogs_NotFound(t *testing.T) {
	srv, _, _ := newTestServer(t)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs/no-such-job/logs", nil)
	req.Header.Set("Authorization", authHeader())
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestStreamLogs_TerminalJob(t *testing.T) {
	_, store, dataDir := newTestServer(t)

	// Insert a terminal job.
	j := db.Job{ID: "log-job", App: "logapp", Status: db.StatusSuccess, ImageTag: "reg/logapp:v1",
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	_ = store.Insert(j)

	// Write a log file.
	if err := db.EnsureLogDir(dataDir); err != nil {
		t.Fatalf("ensure log dir: %v", err)
	}
	logPath := db.LogPath(dataDir, "log-job")
	_ = db.AppendLog(logPath, "line one")
	_ = db.AppendLog(logPath, "line two")

	// Build a minimal chi server for the SSE handler.
	r := chi.NewRouter()
	r.With(middleware.ChiAuth(testSecret, nil, "stream-job-logs")).Get("/jobs/{id}/logs", api.StreamLogsHandler(store, dataDir, &jobs.LogFeed{}))

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs/log-job/logs", nil)
	req.Header.Set("Authorization", authHeader())

	// Use a context with timeout so the SSE handler exits once [DONE] is sent.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req = req.WithContext(ctx)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	body := w.Body.String()

	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Errorf("content type = %q, want text/event-stream", ct)
	}

	// Verify SSE format and [DONE] terminator.
	if !strings.Contains(body, "data: ") {
		t.Errorf("expected SSE data lines, got: %q", body)
	}
	if !strings.Contains(body, "data: [DONE]") {
		t.Errorf("expected [DONE] terminator in SSE stream, got: %q", body)
	}

	// Parse events and check that both log lines are present.
	scanner := bufio.NewScanner(strings.NewReader(body))
	var events []string
	for scanner.Scan() {
		line := scanner.Text()
		if after, ok := strings.CutPrefix(line, "data: "); ok {
			events = append(events, after)
		}
	}

	found := map[string]bool{}
	for _, e := range events {
		// Log lines are prefixed with a timestamp by AppendLog, so check suffix.
		if strings.Contains(e, "line one") {
			found["line one"] = true
		}
		if strings.Contains(e, "line two") {
			found["line two"] = true
		}
		if e == "[DONE]" {
			found["[DONE]"] = true
		}
	}
	for _, want := range []string{"line one", "line two", "[DONE]"} {
		if !found[want] {
			t.Errorf("expected event %q in stream, got events: %v", want, events)
		}
	}
}

func TestStreamLogs_TerminalJobLogReaped(t *testing.T) {
	_, store, dataDir := newTestServer(t)

	// Insert a terminal job but never write its log file — simulates a job
	// whose log was already removed by the retention reaper (db.PruneLogs
	// deletes log files but keeps the job row).
	j := db.Job{ID: "reaped-job", App: "reapedapp", Status: db.StatusSuccess, ImageTag: "reg/reapedapp:v1",
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	_ = store.Insert(j)

	r := chi.NewRouter()
	r.With(middleware.ChiAuth(testSecret, nil, "stream-job-logs")).Get("/jobs/{id}/logs", api.StreamLogsHandler(store, dataDir, &jobs.LogFeed{}))

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs/reaped-job/logs", nil)
	req.Header.Set("Authorization", authHeader())

	// No retry loop should fire for a terminal job with no log file, so this
	// must complete well within the 20x100ms retry budget the queued/running
	// path would otherwise pay.
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	req = req.WithContext(ctx)

	start := time.Now()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	elapsed := time.Since(start)

	if elapsed >= 1*time.Second {
		t.Errorf("expected immediate response for reaped log, took %s", elapsed)
	}

	body := w.Body.String()
	if !strings.Contains(body, "retention") {
		t.Errorf("expected retention explanation in SSE stream, got: %q", body)
	}
	if !strings.Contains(body, "data: [DONE]") {
		t.Errorf("expected [DONE] terminator in SSE stream, got: %q", body)
	}
}

func TestStreamLogs_Unauthorized(t *testing.T) {
	srv, _, _ := newTestServer(t)
	// Insert a job so the handler doesn't 404.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs/any-id/logs", nil)
	// No Authorization header.
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

// --- App name extraction sanity check (via deploy endpoint) ---

func TestDeploy_AppNameExtraction(t *testing.T) {
	srv, _, _ := newTestServer(t)
	cases := []struct {
		imageTag string
		wantApp  string
	}{
		{"localhost:7700/myapp:v2", "myapp"},
		{"ghcr.io/user/myapp:sha-abc123", "myapp"},
		{"myapp:latest", "myapp"},
	}
	for _, tc := range cases {
		t.Run(tc.imageTag, func(t *testing.T) {
			body := fmt.Sprintf(`{"image_tag":%q}`, tc.imageTag)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/deploy?async=true",
				strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", authHeader())
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
			}
			var out struct {
				App string `json:"app"`
			}
			if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if out.App != tc.wantApp {
				t.Errorf("image %q: expected app=%q, got %q", tc.imageTag, tc.wantApp, out.App)
			}
		})
	}
}

// Ensure io is used — suppress unused import if needed.
var _ = io.EOF
