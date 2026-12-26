// Package server builds RollHook's HTTP server from its parts and runs it until the process is
// told to stop: the routes, the auth, the dashboard, the push receiver and the shutdown sequence.
// It reads no environment: Run (run.go) does that and hands the result to New.
package server

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/jobs"
	"github.com/jkrumm/rollhook/internal/middleware"
	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
	"github.com/jkrumm/rollhook/internal/receiver"
	"github.com/jkrumm/rollhook/internal/state"
	"github.com/jkrumm/rollhook/internal/telemetry"
)

// The shutdown fits the reference stack's `stop_grace_period: 3m` (compose.yml): Docker
// SIGKILLs the process when it runs past that, and a kill in the middle of a rollout
// leaves the old and the new containers running until the next start (jobs.Reconcile). 3 + 120 + 40 + 10 + 5 = 178 s of 180 s.
// These constants are the one place the budget is written down; TestShutdownFitsTheGracePeriod
// holds their sum under the grace period.
const (
	// shutdownProxyWait is how long the proxy gets to see /health turn 503 and stop routing here.
	shutdownProxyWait = 3 * time.Second
	// shutdownDrain is how long the running deploy and the queued ones, and the uploads in flight,
	// get to finish. New uploads and new jobs are refused (503, Retry-After) from its start.
	shutdownDrain = 120 * time.Second
	// shutdownCancelWait is how long the rollout gets to clean up after it was cancelled: it stops its new
	// containers, or the old ones of a drain it is in, in parallel, so one container's stop (the
	// rollout's 30 s plus its stop grace), not the replica count, sets the time it needs. 40 s is
	// that for the daemon's default 10 s stop grace: a service with a longer stop_grace_period can
	// outlast it, and a drain still running when the process exits leaves its old replicas up.
	shutdownCancelWait = 40 * time.Second
	// shutdownHTTP is how long the HTTP server gets to finish its open responses.
	shutdownHTTP = 10 * time.Second
	// shutdownTelemetry is how long the exporters get to flush the last spans, metrics and logs.
	shutdownTelemetry = telemetry.ShutdownTimeout
)

// Timings are the waits of the shutdown. The zero value of each field means its default.
type Timings struct {
	ProxyWait  time.Duration
	Drain      time.Duration
	CancelWait time.Duration
	HTTP       time.Duration
}

func (t Timings) withDefaults() Timings {
	return Timings{
		ProxyWait:  cmp.Or(t.ProxyWait, shutdownProxyWait),
		Drain:      cmp.Or(t.Drain, shutdownDrain),
		CancelWait: cmp.Or(t.CancelWait, shutdownCancelWait),
		HTTP:       cmp.Or(t.HTTP, shutdownHTTP),
	}
}

// Params is everything the server is built from.
type Params struct {
	Config config.Config
	// Secret signs every token; no caller presents it.
	Secret string
	// PublicURL is ROLLHOOK_URL: the address clients reach the server at ("" when unset).
	PublicURL string
	Store     *db.Store
	Docker    dockerpkg.API
	// OIDC verifies GitHub Actions tokens; nil rejects them.
	OIDC oidcpkg.Verifiable
	// DashboardDir holds the built dashboard; "" or a directory without index.html serves none.
	DashboardDir string
	// Traced puts a server span around each request that is not a probe or a push chunk.
	Traced  bool
	Timings Timings
	// Interrupted are the rollouts a crash cut off; they are cleaned up before the first deploy runs.
	Interrupted []db.InterruptedRollout
	// InterruptedJobs are the ids of the jobs this start failed; each is logged and notified.
	InterruptedJobs []string
}

// Server is the HTTP server with the executor and the push receiver behind it.
type Server struct {
	http       *http.Server
	exec       *jobs.Executor
	receiver   *receiver.Receiver
	cancelJobs context.CancelFunc
	timings    Timings
}

// New builds the server. Nothing listens until Serve.
func New(p Params) (*Server, error) {
	// The jobs context is decoupled from the signal context so SIGTERM does not cancel a
	// deploy in flight: it is cancelled only when the drain ran out.
	jobCtx, cancelJobs := context.WithCancel(context.Background())
	exec := jobs.NewExecutor(jobCtx, p.Store, p.Docker, p.Config)

	rc, err := receiver.New(receiver.Config{
		Dir:       filepath.Join(p.Config.DataDir, "receiver"),
		Secret:    p.Secret,
		PublicURL: p.PublicURL,
		Loader:    p.Docker,
	})
	if err != nil {
		cancelJobs()
		return nil, err
	}

	exec.Reconcile(p.Interrupted)

	handler := routes(p, exec, rc)
	// After the routes, which register what runs when a job finishes.
	exec.ReportInterrupted(p.InterruptedJobs)
	if p.Traced {
		handler = telemetry.Handler(handler, untraced)
	}
	return &Server{
		http: &http.Server{
			Handler: handler,
			// ReadHeaderTimeout guards against Slowloris attacks (client that sends headers slowly).
			// WriteTimeout is intentionally absent: synchronous /deploy and SSE /jobs/{id}/logs
			// hold the connection open for the duration of a job (up to ROLLHOOK_HEALTH_TIMEOUT_MS),
			// so a blanket WriteTimeout would kill those connections mid-flight.
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       120 * time.Second,
		},
		exec:       exec,
		receiver:   rc,
		cancelJobs: cancelJobs,
		timings:    p.Timings.withDefaults(),
	}, nil
}

// Handler is the server's routes, for a caller that serves them itself.
func (s *Server) Handler() http.Handler { return s.http.Handler }

// routes is every route of the server.
func routes(p Params, exec *jobs.Executor, rc *receiver.Receiver) http.Handler {
	r := chi.NewRouter()
	r.Use(telemetry.RoutePattern, telemetry.Recover)

	r.Get("/openapi", serveScalar)
	RegisterAPI(r, p, exec)

	// OCI distribution routes: the push receiver loads a pushed image straight into Docker.
	r.Handle("/v2", rc)
	r.Handle("/v2/", rc)
	r.Handle("/v2/*", rc)

	if dashboard := dashboardHandler(p.DashboardDir); dashboard != nil {
		r.NotFound(dashboard)
		slog.Info("Dashboard enabled", "path", "/")
	}
	return r
}

// RegisterAPI registers every documented operation on r, and returns the API that describes them.
// cmd/gendocs calls it with zero Params and a zero Executor: it reads the description and sends no request.
func RegisterAPI(r chi.Router, p Params, exec *jobs.Executor) huma.API {
	apiConfig := huma.DefaultConfig("RollHook API", "0.1.0")
	apiConfig.Info.Description = "Webhook-driven rolling deployment orchestrator for Docker Compose stacks"
	apiConfig.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"bearer": {Type: "http", Scheme: "bearer"},
	}
	// Disable huma's built-in docs UI: Scalar is served at /openapi.
	apiConfig.DocsPath = ""
	humaAPI := humachi.New(r, apiConfig)

	// Operations with a Security requirement are checked; public ones (health, openapi) pass through.
	// No Authorization header or a bearer that is no token is 401, a refused token 403.
	humaAPI.UseMiddleware(middleware.HumaAuth(humaAPI, p.Secret, p.OIDC))

	cfg := p.Config
	api.RegisterHealth(humaAPI)
	api.RegisterWhoami(humaAPI, p.Docker)
	api.RegisterReady(humaAPI, p.Docker, p.Secret)
	api.RegisterDeployCheck(humaAPI, p.Docker, cfg.AppsDir)
	api.RegisterDeploy(humaAPI, exec, p.Store, p.Docker, cfg.SyncTimeout(), cfg.AppsDir)
	api.RegisterRollback(humaAPI, exec, p.Store, p.Docker, cfg.SyncTimeout())
	api.RegisterAuthToken(humaAPI, p.Secret, p.PublicURL, p.Docker, cfg.AppsDir)
	api.RegisterJobsAPI(humaAPI, p.Store, cfg.DataDir)
	api.RegisterServices(humaAPI, p.Docker, p.Store, cfg.AppsDir, cfg.DataDir, exec)

	// The SSE log stream is registered on Chi to bypass huma's response wrapping, so it is described by hand.
	streamLogs := &huma.Operation{
		OperationID: "stream-job-logs",
		Method:      http.MethodGet,
		Path:        "/jobs/{id}/logs",
		Summary:     "Stream job logs",
		Description: "Streams deployment log lines as Server-Sent Events (`text/event-stream`). Each `data:` event carries a single log line. The stream ends with a `data: [DONE]` sentinel when the job reaches a terminal state.",
		Tags:        []string{"Jobs"},
		Security:    []map[string][]string{{"bearer": {}}},
		Parameters:  []*huma.Param{{Name: "id", In: "path", Required: true, Description: "Job UUID", Schema: &huma.Schema{Type: "string"}}},
		Responses: map[string]*huma.Response{"200": {
			Description: "SSE log stream",
			Content:     map[string]*huma.MediaType{"text/event-stream": {Schema: &huma.Schema{Type: "string"}}},
		}},
	}
	humaAPI.OpenAPI().AddOperation(streamLogs)
	r.With(middleware.ChiAuth(p.Secret, p.OIDC, streamLogs.OperationID)).
		Get(streamLogs.Path, api.StreamLogsHandler(p.Store, cfg.DataDir, exec.Logs()))
	return humaAPI
}

// dashboardHandler serves the single-page dashboard from dir: a file that exists, else index.html.
// A .js or .css file that has a pre-compressed sibling (name.gz, written by the image build) is served from it
// to a client that accepts gzip. It is nil when dir holds no index.html (a local run without a build).
func dashboardHandler(dir string) http.HandlerFunc {
	if dir == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, "index.html")); err != nil {
		return nil
	}
	files := http.FileServer(http.Dir(dir))
	fsys := os.DirFS(dir)
	return func(w http.ResponseWriter, req *http.Request) {
		if !strings.Contains(req.URL.Path, ".") {
			// No file extension: a SPA route.
			req.URL.Path = "/"
		} else if _, err := fs.Stat(fsys, strings.TrimPrefix(req.URL.Path, "/")); err != nil {
			// A file with an extension that does not exist is also the SPA's.
			req.URL.Path = "/"
		} else if serveGzipped(w, req, fsys) {
			return
		}
		files.ServeHTTP(w, req)
	}
}

// serveGzipped answers req from the .gz sibling of a .js or .css file when the client accepts gzip and the
// sibling exists. It reports whether it answered.
func serveGzipped(w http.ResponseWriter, req *http.Request, fsys fs.FS) bool {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		return false
	}
	ext := path.Ext(req.URL.Path)
	if ext != ".js" && ext != ".css" {
		return false
	}
	w.Header().Add("Vary", "Accept-Encoding")
	if !acceptsGzip(req.Header.Get("Accept-Encoding")) {
		return false
	}
	name := strings.TrimPrefix(path.Clean(req.URL.Path), "/") + ".gz"
	f, err := fsys.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		return false
	}
	w.Header().Set("Content-Type", mime.TypeByExtension(ext))
	w.Header().Set("Content-Encoding", "gzip")
	http.ServeContent(w, req, name, info.ModTime(), rs)
	return true
}

// acceptsGzip reports whether an Accept-Encoding value lists gzip with a non-zero quality.
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			continue
		}
		if q, ok := strings.CutPrefix(strings.ReplaceAll(params, " ", ""), "q="); ok {
			v, err := strconv.ParseFloat(q, 64)
			return err == nil && v > 0
		}
		return true
	}
	return false
}

// untraced is the requests that get no server span: the probes that run every few
// seconds, and every request of a push except the manifest PUT that loads the image.
func untraced(r *http.Request) bool {
	switch r.URL.Path {
	case "/health", "/ready":
		return true
	}
	return strings.HasPrefix(r.URL.Path, "/v2") && !receiver.TracedRequest(r)
}

// Serve answers on ln until ctx is done, then shuts down in the steps of the constants above
// and returns when the process may exit. It returns the error that stopped the listener, if any.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	served := make(chan error, 1)
	go func() { served <- s.http.Serve(ln) }()

	select {
	case err := <-served:
		s.cancelJobs()
		return err
	case <-ctx.Done():
	}
	s.shutdown()
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// shutdown stops the server in the steps of the constants above.
func (s *Server) shutdown() {
	defer s.cancelJobs()

	// Signal /health to return 503 so the proxy stops routing traffic here.
	state.StartShutdown()
	time.Sleep(s.timings.ProxyWait)

	// The deploy runs under the jobs context, independent of the signal context, so it runs to completion.
	// Uploads and jobs share the one drain window; neither takes new work from here on.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if !s.receiver.Drain(s.timings.Drain) {
			slog.Warn("shutdown: uploads still running after the drain")
		}
	}()
	s.exec.Shutdown(s.timings.Drain, s.timings.CancelWait, s.cancelJobs)
	wg.Wait()

	httpCtx, cancel := context.WithTimeout(context.Background(), s.timings.HTTP)
	defer cancel()
	_ = s.http.Shutdown(httpCtx)
}
