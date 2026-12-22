package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
	"github.com/jkrumm/rollhook/internal/state"
	"github.com/jkrumm/rollhook/internal/token"
)

const (
	testSecret = "server-secret-8"
	testURL    = "https://rollhook.example.com"
)

// pushToken is the credential of the tests' requests; testSecret only signs it.
var pushToken = token.Mint(testSecret, token.Access, token.Claims{Scope: token.Push}, 0)

// instant is a shutdown that waits for nothing: the steps still run in order.
var instant = Timings{ProxyWait: time.Nanosecond, Drain: time.Second, CancelWait: time.Second, HTTP: time.Second}

type running struct {
	url  string
	stop context.CancelFunc
	done chan struct{}
	err  error // what Serve returned, set before done closes
}

// start serves a server built from p on a free port with an empty fake Docker daemon.
func start(t *testing.T, mutate func(*Params)) *running {
	t.Helper()
	t.Cleanup(state.Reset)

	dataDir := t.TempDir()
	sqlDB, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	p := Params{
		Config:    config.Config{DataDir: dataDir, HealthTimeoutMS: 1000},
		Secret:    testSecret,
		PublicURL: testURL,
		Store:     db.NewStore(sqlDB),
		Docker:    dockertest.New(),
		Timings:   instant,
	}
	if mutate != nil {
		mutate(&p)
	}
	srv, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	r := &running{url: "http://" + ln.Addr().String(), stop: stop, done: make(chan struct{})}
	go func() {
		r.err = srv.Serve(ctx, ln)
		close(r.done)
	}()
	t.Cleanup(func() {
		stop()
		<-r.done
	})
	return r
}

func (r *running) do(t *testing.T, method, path, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, r.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(data)
}

func TestServe_RoutesAndAuth(t *testing.T) {
	s := start(t, nil)
	tests := []struct {
		name, method, path, token string
		want                      int
	}{
		{"health is public", "GET", "/health", "", 200},
		{"ready is public and sees the daemon", "GET", "/ready", "", 200},
		{"the api reference is public", "GET", "/openapi", "", 200},
		{"the spec is public", "GET", "/openapi.json", "", 200},
		{"jobs need a token", "GET", "/jobs", "", 401},
		{"a wrong token is refused", "GET", "/jobs", "nope", 401},
		{"the secret is no login", "GET", "/jobs", testSecret, 401},
		{"the secret is no registry password", "GET", "/v2/", testSecret, 401},
		{"whoami with a token", "GET", "/whoami", pushToken, 200},
		{"jobs with a token", "GET", "/jobs", pushToken, 200},
		{"services with a token", "GET", "/services", pushToken, 200},
		{"the log stream needs a token", "GET", "/jobs/x/logs", "", 401},
		{"an unknown job has no stream", "GET", "/jobs/x/logs", pushToken, 404},
		{"the push receiver asks for credentials", "GET", "/v2/", "", 401},
		{"no dashboard, no page", "GET", "/", "", 404},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got, body := s.do(t, tc.method, tc.path, tc.token, ""); got != tc.want {
				t.Errorf("%s %s = %d, want %d: %s", tc.method, tc.path, got, tc.want, body)
			}
		})
	}
}

// The public probes say what they are: /health the version that runs, /openapi.json the API's title.
func TestServe_HealthAndSpecBodies(t *testing.T) {
	t.Setenv("VERSION", "1.2.3")
	s := start(t, nil)

	code, body := s.do(t, "GET", "/health", "", "")
	var health struct{ Status, Version string }
	if err := json.Unmarshal([]byte(body), &health); err != nil || code != 200 || health.Status != "ok" || health.Version != "1.2.3" {
		t.Errorf("GET /health = %d %s (%v), want ok at 1.2.3", code, body, err)
	}

	code, body = s.do(t, "GET", "/openapi.json", "", "")
	var spec struct{ Info struct{ Title string } }
	if err := json.Unmarshal([]byte(body), &spec); err != nil || code != 200 || spec.Info.Title != "RollHook API" {
		t.Errorf("GET /openapi.json = %d (%v), want the title RollHook API", code, err)
	}
}

// A deploy is accepted, runs on the executor against the fake daemon, fails at discovery (the
// daemon holds no such container) and its log stream carries the whole story to [DONE].
func TestServe_DeployAndItsLogStream(t *testing.T) {
	// An access token deploys only an image that is on the host.
	daemon := dockertest.New()
	daemon.AddImage(docker.Image{ID: "sha256:app", RepoTags: []string{"registry.example.com/org/app:v1"}})
	s := start(t, func(p *Params) { p.Docker = daemon })
	code, body := s.do(t, "POST", "/deploy?async=true", pushToken, `{"image_tag":"registry.example.com/org/app:v1"}`)
	if code != http.StatusOK && code != http.StatusAccepted {
		t.Fatalf("deploy = %d: %s", code, body)
	}
	var accepted struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal([]byte(body), &accepted); err != nil || accepted.JobID == "" {
		t.Fatalf("no job id in %s (%v)", body, err)
	}

	_, stream := s.do(t, "GET", "/jobs/"+accepted.JobID+"/logs", pushToken, "")
	for _, want := range []string{"[queue] Deployment queued", "ERROR", "data: [DONE]"} {
		if !strings.Contains(stream, want) {
			t.Errorf("log stream lacks %q: %s", want, stream)
		}
	}
	if _, job := s.do(t, "GET", "/jobs/"+accepted.JobID, pushToken, ""); !strings.Contains(job, `"status":"failed"`) {
		t.Errorf("job = %s, want a failed one", job)
	}
}

// The issuer is fetched on the first JWT, so a server whose issuer cannot be reached still
// listens: the probes and the tokens work, and a JWT is refused.
func TestServe_ListensWhileTheIssuerIsUnreachable(t *testing.T) {
	s := start(t, func(p *Params) { p.OIDC = oidcpkg.New("http://127.0.0.1:1", testURL) })
	if code, body := s.do(t, "GET", "/health", "", ""); code != 200 {
		t.Errorf("GET /health = %d: %s", code, body)
	}
	if code, body := s.do(t, "GET", "/jobs", pushToken, ""); code != 200 {
		t.Errorf("GET /jobs with a token = %d: %s", code, body)
	}
	if code, body := s.do(t, "POST", "/auth/token", "eyJhbGciOiJSUzI1NiJ9.e30.sig", `{"image_name":"app"}`); code != 403 {
		t.Errorf("POST /auth/token with a JWT = %d, want 403: %s", code, body)
	}
}

func TestServe_ShutdownTurnsHealthTo503AndReturns(t *testing.T) {
	s := start(t, nil)
	s.stop()
	<-s.done
	if s.err != nil {
		t.Fatalf("Serve = %v, want nil after a clean shutdown", s.err)
	}
	if !state.IsShuttingDown() {
		t.Error("the shutdown never signalled the probes")
	}
}

func TestServe_ListenerFailureIsReturned(t *testing.T) {
	srv, err := New(Params{Config: config.Config{DataDir: t.TempDir()}, Secret: testSecret, PublicURL: testURL, Docker: dockertest.New(), Timings: instant})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if err := srv.Serve(t.Context(), ln); err == nil {
		t.Error("Serve on a closed listener returned nil")
	}
}

func TestNew_FailsWhenTheReceiverCannotStart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The receiver's directory would sit below a regular file.
	if _, err := New(Params{Config: config.Config{DataDir: file}, Secret: testSecret, PublicURL: testURL, Docker: dockertest.New()}); err == nil {
		t.Error("New succeeded with a data directory that is a file")
	}
}

func TestHandler_IsTheRoutes(t *testing.T) {
	srv, err := New(Params{Config: config.Config{DataDir: t.TempDir()}, Secret: testSecret, PublicURL: testURL, Docker: dockertest.New(), Traced: true})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("GET /health = %d", rec.Code)
	}
}

func TestDashboard(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"index.html": "INDEX", "app.js": "SCRIPT"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := start(t, func(p *Params) { p.DashboardDir = dir })
	for path, want := range map[string]string{
		"/":                "INDEX",
		"/settings/tokens": "INDEX",  // a route of the single-page app
		"/app.js":          "SCRIPT", // a file that exists
		"/missing.js":      "INDEX",  // a file that does not: the app's own 404
		"/missing/x.js":    "INDEX",
	} {
		if code, body := s.do(t, "GET", path, "", ""); code != 200 || !strings.Contains(body, want) {
			t.Errorf("GET %s = %d %q, want %q", path, code, body, want)
		}
	}
}

func TestDashboard_ServesTheGzipSibling(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"index.html": "INDEX", "app.js": "PLAIN", "app.js.gz": "GZIPPED", "other.js": "OTHER", "style.css": "CSS", "style.css.gz": "CSSGZ", "logo.svg": "SVG", "logo.svg.gz": "NO"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := dashboardHandler(dir)
	get := func(path, acceptEncoding string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		if acceptEncoding != "" {
			req.Header.Set("Accept-Encoding", acceptEncoding)
		}
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec
	}
	for _, tc := range []struct {
		path, accept, body, encoding, contentType string
	}{
		{"/app.js", "gzip, deflate, br", "GZIPPED", "gzip", "text/javascript"},
		{"/app.js", "br;q=1.0, gzip;q=0.5", "GZIPPED", "gzip", "text/javascript"},
		{"/style.css", "gzip", "CSSGZ", "gzip", "text/css"},
		{"/app.js", "", "PLAIN", "", "text/javascript"},
		{"/app.js", "gzip;q=0", "PLAIN", "", "text/javascript"},
		{"/app.js", "br", "PLAIN", "", "text/javascript"},
		{"/other.js", "gzip", "OTHER", "", "text/javascript"}, // no sibling
		{"/logo.svg", "gzip", "SVG", "", "image/svg+xml"},     // only .js and .css are served from a sibling
	} {
		rec := get(tc.path, tc.accept)
		if rec.Code != 200 || rec.Body.String() != tc.body || rec.Header().Get("Content-Encoding") != tc.encoding ||
			!strings.HasPrefix(rec.Header().Get("Content-Type"), tc.contentType) {
			t.Errorf("GET %s (Accept-Encoding %q) = %d %q, encoding %q, type %q; want %q, %q, %q", tc.path, tc.accept, rec.Code, rec.Body.String(),
				rec.Header().Get("Content-Encoding"), rec.Header().Get("Content-Type"), tc.body, tc.encoding, tc.contentType)
		}
	}
	if got := get("/app.js", "gzip").Header().Get("Vary"); got != "Accept-Encoding" {
		t.Errorf("Vary = %q, want Accept-Encoding", got)
	}
}

func TestDashboardHandler_NoneWithoutAnIndex(t *testing.T) {
	if dashboardHandler("") != nil {
		t.Error("an empty directory name serves a dashboard")
	}
	if dashboardHandler(t.TempDir()) != nil {
		t.Error("a directory without index.html serves a dashboard")
	}
}

func TestUntraced(t *testing.T) {
	tests := map[string]bool{
		"/health":                true,
		"/ready":                 true,
		"/v2/":                   true, // the ping of a push
		"/v2/app/blobs/uploads/": true,
		"/deploy":                false,
		"/jobs/1/logs":           false,
		"/healthy":               false,
	}
	for path, want := range tests {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		if got := untraced(req); got != want {
			t.Errorf("untraced(GET %s) = %v, want %v", path, got, want)
		}
	}
}

func TestTimings_ZeroMeansDefault(t *testing.T) {
	got := Timings{HTTP: time.Second}.withDefaults()
	want := Timings{ProxyWait: shutdownProxyWait, Drain: shutdownDrain, CancelWait: shutdownCancelWait, HTTP: time.Second}
	if got != want {
		t.Errorf("withDefaults() = %+v, want %+v", got, want)
	}
}

func TestRun_RefusesAShortSecret(t *testing.T) {
	t.Setenv("ROLLHOOK_SECRET", "short")
	if err := Run(t.Context()); !errors.Is(err, config.ErrSecret) {
		t.Errorf("Run = %v, want %v", err, config.ErrSecret)
	}
}

func TestRun_RefusesNoPublicURL(t *testing.T) {
	t.Setenv("ROLLHOOK_SECRET", strings.Repeat("s", 32))
	t.Setenv("ROLLHOOK_URL", "")
	if err := Run(t.Context()); !errors.Is(err, config.ErrPublicURL) {
		t.Errorf("Run = %v, want %v", err, config.ErrPublicURL)
	}
}

func TestRun_WarnsOnAShortSecret(t *testing.T) {
	buf := capture(t)
	t.Setenv("ROLLHOOK_SECRET", strings.Repeat("s", config.MinSecretLen))
	t.Setenv("ROLLHOOK_URL", "https://rollhook.example.com")
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("PORT", "0")
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the server stops at once: only the start-up log is checked
	_ = Run(ctx)
	if got := buf.String(); strings.Count(got, "ROLLHOOK_SECRET is short") != 1 {
		t.Errorf("log = %s, want one short-secret warning", got)
	}
}

func TestWarnShortSecret(t *testing.T) {
	buf := capture(t)
	warnShortSecret(strings.Repeat("s", config.RecommendedSecretLen))
	if buf.Len() != 0 {
		t.Errorf("a long secret logged: %s", buf)
	}
	warnShortSecret(strings.Repeat("s", config.MinSecretLen))
	if got := buf.String(); strings.Count(got, "ROLLHOOK_SECRET is short") != 1 {
		t.Errorf("log = %s, want one warning", got)
	}
}

// capture routes slog into a buffer for the length of the test.
func capture(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestEvery_CallsUntilTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	calls := make(chan struct{})
	done := make(chan struct{})
	go func() {
		every(ctx, time.Millisecond, func() { calls <- struct{}{} })
		close(done)
	}()
	<-calls
	<-calls
	cancel()
	// A call that was already in flight is let through; none starts after the cancel.
	go func() {
		for range calls {
		}
	}()
	<-done
}

func TestPingDocker_LogsOutcome(t *testing.T) {
	buf := capture(t)
	pingDocker(t.Context(), dockertest.New())
	if !strings.Contains(buf.String(), "docker daemon reachable") {
		t.Errorf("log = %s", buf)
	}

	buf.Reset()
	down := dockertest.New()
	down.PingErr = io.ErrClosedPipe
	pingDocker(t.Context(), down)
	if !strings.Contains(buf.String(), "unreachable at startup") || !strings.Contains(buf.String(), "fake://daemon") {
		t.Errorf("log = %s", buf)
	}
}

func TestPruneLogs_RemovesOldLogsOnly(t *testing.T) {
	dataDir := t.TempDir()
	if err := db.EnsureLogDir(dataDir); err != nil {
		t.Fatal(err)
	}
	oldLog, freshLog := db.LogPath(dataDir, "old"), db.LogPath(dataDir, "fresh")
	for _, p := range []string{oldLog, freshLog} {
		if err := db.AppendLog(p, "line"); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(oldLog, past, past); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	buf := capture(t)
	pruneLogs(db.NewStore(sqlDB), config.Config{DataDir: dataDir, LogRetentionDays: 1, ImageKeepCount: 5})
	if _, err := os.Stat(oldLog); !os.IsNotExist(err) {
		t.Errorf("the old log is still there (%v)", err)
	}
	if _, err := os.Stat(freshLog); err != nil {
		t.Errorf("the fresh log was removed: %v", err)
	}
	if !strings.Contains(buf.String(), "pruned old job logs") {
		t.Errorf("log = %s", buf)
	}
}
