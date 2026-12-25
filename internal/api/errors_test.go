package api_test

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs"
	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
	"github.com/jkrumm/rollhook/internal/state"
	"github.com/jkrumm/rollhook/internal/token"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// A database that fails is not a job that does not exist.
func TestStreamLogs_AFailedLookupIsALogged500(t *testing.T) {
	sqlDB, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := db.NewStore(sqlDB)
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	log := captureLog(t)
	w := httptest.NewRecorder()
	api.StreamLogsHandler(store, t.TempDir(), &jobs.LogFeed{}).ServeHTTP(w,
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/jobs/abcd/logs", nil))
	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(log.String(), "level=ERROR") {
		t.Errorf("the failure was not logged: %q", log.String())
	}
}

// brokenDaemon fails every container listing with err.
func brokenDaemon(err error) *dockertest.Fake {
	cli := dockertest.New()
	cli.ListErr, cli.Host = err, "tcp://proxy.internal:2375"
	return cli
}

// What /auth/token refuses goes to a public CI log: no host, raw error or service list, the detail in the server's log.
func TestAuthToken_RefusalsNameNothingOfTheHost(t *testing.T) {
	ambiguous := dockertest.New()
	for _, c := range []docker.Container{
		{ID: "a", State: "running", Image: "ghcr.io/org-a/myapp:1", Labels: map[string]string{"com.docker.compose.project": "secret-a", "com.docker.compose.service": "web"}},
		{ID: "b", State: "running", Image: "ghcr.io/org-b/myapp:1", Labels: map[string]string{"com.docker.compose.project": "secret-b", "com.docker.compose.service": "web"}},
	} {
		ambiguous.AddContainer(c)
	}
	denied := dockertest.New()
	denied.AddContainer(docker.Container{ID: "c", State: "running", Image: "ghcr.io/secret-org/myapp:1", Labels: map[string]string{
		"com.docker.compose.project": "p", "com.docker.compose.service": "web", "com.docker.compose.project.config_files": "/srv/p/compose.yml", "rollhook.allowed_repos": "secret-org/myapp",
	}})

	claims := &oidcpkg.Claims{Repository: "myorg/myapp", Ref: "refs/heads/main"}
	ask := func(t *testing.T, cli docker.API) (int, string, string) {
		t.Helper()
		log := captureLog(t)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/token", strings.NewReader(`{"image_name":"myapp"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer x")
		w := httptest.NewRecorder()
		newAuthTestServer(t, claims, cli).ServeHTTP(w, req)
		return w.Code, w.Body.String(), log.String()
	}
	var notFound, notAllowed string
	for name, tt := range map[string]struct {
		cli          docker.API
		status       int
		phrase, note string
	}{
		"not found":   {dockertest.New(), 403, "service not found", "service not found"},
		"not allowed": {denied, 403, "service not found", "myorg/myapp"},
		"ambiguous":   {ambiguous, 409, `"detail":"ambiguous image name`, "ghcr.io/org-a/myapp"},
		"unreachable": {brokenDaemon(docker.ErrDaemonUnreachable), 503, "cannot reach the Docker daemon", "proxy.internal"},
		"failed":      {brokenDaemon(errors.New("secret raw error")), 500, "service discovery failed", "secret raw error"},
	} {
		t.Run(name, func(t *testing.T) {
			status, body, log := ask(t, tt.cli)
			if status != tt.status || !strings.Contains(body, tt.phrase) {
				t.Errorf("%d %s, want %d with %q", status, body, tt.status, tt.phrase)
			}
			for _, leak := range []string{"secret", "proxy.internal", "allowed_repos"} {
				if strings.Contains(body, leak) {
					t.Errorf("the answer names %q: %s", leak, body)
				}
			}
			if !strings.Contains(log, tt.note) {
				t.Errorf("the log lacks %q: %s", tt.note, log)
			}
			switch name {
			case "not found":
				notFound = body
			case "not allowed":
				notAllowed = body
			}
		})
	}
	if notFound != notAllowed {
		t.Errorf("not found and not allowed differ:\n%s\n%s", notFound, notAllowed)
	}
}

// A rollback refused by the shutdown drain carries the Retry-After a deploy does.
func TestRollback_RefusedWhileDraining(t *testing.T) {
	srv, _, _ := rollbackFixture(t)
	execOf(t).Drain(time.Second)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/rollback?async=true", strings.NewReader(`{"service":"web"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", accessHeader(token.Operate))
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != state.RetryAfterSeconds {
		t.Errorf("%d, Retry-After %q: %s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
}
