package main

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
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

// scalarHTML serves the API reference UI. The script is pinned to an exact
// version and file with Subresource Integrity, so a changed CDN file is refused
// instead of running on the dashboard's origin (where rh_token lives). To bump:
// take dist/browser/standalone.js from the npm tarball of the new version and
// set integrity to "sha384-" + base64(sha384(file)).
const scalarHTML = `<!doctype html>
<html>
<head><title>RollHook API</title><meta charset="utf-8"/></head>
<body>
<script id="api-reference" data-url="/openapi.json"></script>
<script src="https://cdn.jsdelivr.net/npm/@scalar/api-reference@1.75.0/dist/browser/standalone.js" integrity="sha384-xgelKlDcc+BYp0O+ZYzFesLnWCgGpEbXVVZWNQT6WyZYygN01tbEMygnjPXb5OPI" crossorigin="anonymous"></script>
</body>
</html>`

// scalarCSP limits the docs page to the pinned CDN script and same-origin
// requests, so even a misbehaving script cannot send data elsewhere. Verified
// against the pinned standalone.js (1.75.0):
//   - styles are injected inline; fonts.scalar.com is only referenced from
//     @font-face rules in them (woff2), so it needs font-src, not style-src
//   - the bundle starts no Web Workers, so there is no worker-src
//   - response previews use blob: URLs in <img>/<video>/<audio> (img-src,
//     media-src). HTML/PDF previews (<iframe>/<object> on blob:) stay blocked:
//     an unsandboxed blob: frame would run response HTML on this origin.
//   - the API client's default proxy (proxy.scalar.com) is deliberately not
//     in connect-src, so "try it" requests stay same-origin.
//
// The page's only inline <script> is the empty data-url config element, which
// runs no code; TestServeScalar_InlineScriptsAllowedByCSP keeps it that way.
const scalarCSP = "default-src 'none'; " +
	"script-src https://cdn.jsdelivr.net; " +
	"style-src 'self' 'unsafe-inline'; " +
	"font-src 'self' data: https://fonts.scalar.com; " +
	"img-src 'self' data: blob:; " +
	"media-src blob:; " +
	"connect-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func serveScalar(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", scalarCSP)
	_, _ = w.Write([]byte(scalarHTML))
}

// The shutdown fits the reference stack's `stop_grace_period: 3m` (compose.yml): Docker
// SIGKILLs the process when it runs past that, and a kill in the middle of a rollout
// leaves the old and the new containers running. 3 + 140 + 20 + 10 + 5 = 178 s of 180 s.
const (
	// shutdownProxyWait is how long the proxy gets to see /health turn 503 and stop routing here.
	shutdownProxyWait = 3 * time.Second
	// shutdownDrain is how long the running deploy and the queued ones, and the uploads in flight,
	// get to finish. New uploads and new jobs are refused (503, Retry-After) from its start.
	shutdownDrain = 140 * time.Second
	// shutdownCancelWait is how long the rollout gets to clean up after it was cancelled: it stops its new
	// containers in parallel, so Docker's 10 s stop grace, not the replica count, sets the time it needs.
	shutdownCancelWait = 20 * time.Second
	// shutdownHTTP is how long the HTTP server gets to finish its open responses.
	shutdownHTTP = 10 * time.Second
	// shutdownTelemetry is how long the exporters get to flush the last spans, metrics and logs.
	shutdownTelemetry = telemetry.ShutdownTimeout
)

// shutdown stops the process in the steps above and returns when it may exit.
func shutdown(exec *jobs.Executor, rc *receiver.Receiver, cancelJobs func(), srv *http.Server) {
	// Signal /health to return 503 so Traefik stops routing traffic here.
	state.StartShutdown()
	time.Sleep(shutdownProxyWait)

	// The deploy runs under jobCtx, independent of the signal context, so it runs to completion.
	// Uploads and jobs share the one drain window; neither takes new work from here on.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if !rc.Drain(shutdownDrain) {
			slog.Warn("shutdown: uploads still running after the drain")
		}
	}()
	exec.Shutdown(shutdownDrain, shutdownCancelWait, cancelJobs)
	wg.Wait()

	httpCtx, cancel := context.WithTimeout(context.Background(), shutdownHTTP)
	defer cancel()
	_ = srv.Shutdown(httpCtx)
}

// serve runs the server until SIGINT or SIGTERM.
func serve() {
	secret := os.Getenv("ROLLHOOK_SECRET")
	if len(secret) < minSecretLen {
		log.Fatal(errSecret)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Telemetry first, so every later log line and span goes through it. Off without
	// an OTLP endpoint; a setup that fails never stops the server.
	tele, err := telemetry.Setup(ctx)
	if err != nil {
		slog.Error("telemetry disabled: setup failed", "err", err)
	}

	cfg := config.Load()
	config.WarnRemovedNotifiers()
	dataDir := cfg.DataDir

	// Database
	sqlDB, err := db.Open(dataDir)
	if err != nil {
		log.Fatalf("failed to open database: %v", err)
	}
	logOldRegistryDir(dataDir)
	store := db.NewStore(sqlDB)
	store.MarkInterruptedJobsFailed()

	// Job log reaper — startup sweep, then every 24h for the process lifetime.
	logRetentionDays := cfg.LogRetentionDays
	pruneLogs := func() {
		removed, pruneErr := db.PruneLogs(dataDir, logRetentionDays)
		if pruneErr != nil {
			slog.Warn("log retention: prune failed", "error", pruneErr)
		} else if removed > 0 {
			slog.Info("log retention: pruned old job logs", "removed", removed)
		}
	}
	pruneLogs()
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pruneLogs()
			}
		}
	}()

	// Docker client
	cli, err := dockerpkg.NewClient()
	if err != nil {
		log.Fatalf("failed to create docker client: %v", err)
	}
	defer cli.Close()

	// Startup connectivity check — non-fatal so the process stays up and /ready
	// can report why, instead of the container never becoming healthy at all.
	startupPingCtx, cancelStartupPing := context.WithTimeout(ctx, 5*time.Second)
	if pingErr := cli.Ping(startupPingCtx); pingErr != nil {
		slog.Error("docker daemon unreachable at startup — deploys will fail until this is fixed",
			"docker_host", cli.DaemonHost(), "error", pingErr)
	} else {
		slog.Info("docker daemon reachable", "docker_host", cli.DaemonHost())
	}
	cancelStartupPing()

	// jobCtx is decoupled from the signal context so SIGTERM does not immediately
	// cancel in-flight deploys. It is cancelled only if Drain times out (safety valve).
	jobCtx, cancelJobs := context.WithCancel(context.Background())
	defer cancelJobs()

	exec := jobs.NewExecutor(jobCtx, store, cli, secret, cfg)

	// Initialize OIDC verifier. Non-fatal on failure — log warning and disable OIDC.
	// ROLLHOOK_OIDC_ISSUER overrides the default GitHub issuer (for E2E tests).
	// ROLLHOOK_URL sets the expected audience claim; if unset, aud check is skipped.
	// Initialize OIDC verifier as interface to avoid typed-nil pitfall.
	// Non-fatal on failure — log warning and disable OIDC.
	var oidcVerifier oidcpkg.Verifiable
	if v, err := oidcpkg.New(ctx); err != nil {
		slog.Warn("OIDC verifier init failed — OIDC tokens will be rejected", "error", err)
	} else {
		oidcVerifier = v
		if os.Getenv("ROLLHOOK_URL") == "" {
			slog.Warn("ROLLHOOK_URL not set — OIDC audience (aud) check is skipped")
		}
	}

	r := chi.NewRouter()
	r.Use(telemetry.RoutePattern)

	apiConfig := huma.DefaultConfig("RollHook API", "0.1.0")
	apiConfig.Info.Description = "Webhook-driven rolling deployment orchestrator for Docker Compose stacks"
	apiConfig.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"bearer": {
			Type:   "http",
			Scheme: "bearer",
		},
	}
	// Disable huma's built-in docs UI — we serve Scalar at /openapi ourselves.
	apiConfig.DocsPath = ""

	humaAPI := humachi.New(r, apiConfig)

	// Auth enforcement via huma middleware — operations with Security requirements
	// are checked; public operations (health, openapi) pass through.
	// - No Authorization header or non-Bearer format → 401 Unauthorized
	// - Bearer with wrong token → 403 Forbidden
	humaAPI.UseMiddleware(middleware.HumaAuth(humaAPI, secret, oidcVerifier))

	// Scalar UI — served at /openapi, spec JSON is at /openapi.json (huma default)
	r.Get("/openapi", serveScalar)

	api.RegisterHealth(humaAPI)
	api.RegisterReady(humaAPI, cli, secret)
	api.RegisterDeploy(humaAPI, exec, store, cli, cfg.SyncTimeout(), cfg.AppsDir)
	api.RegisterRollback(humaAPI, exec, store, cli, cfg.SyncTimeout())
	api.RegisterAuthToken(humaAPI, secret, os.Getenv("ROLLHOOK_URL"), cli, cfg.AppsDir)
	api.RegisterJobsAPI(humaAPI, store, dataDir)
	api.RegisterServices(humaAPI, cli, store, cfg.AppsDir)

	// SSE log stream — registered directly on Chi to bypass huma's response wrapping.
	r.With(middleware.RequireAuthAllowScoped(secret, "stream-job-logs")).Get("/jobs/{id}/logs", api.StreamLogsHandler(store, dataDir))

	// OCI distribution routes — the push receiver loads a pushed image straight into Docker.
	rc, err := receiver.New(receiver.Config{
		Dir:       filepath.Join(dataDir, "receiver"),
		Secret:    secret,
		PublicURL: os.Getenv("ROLLHOOK_URL"),
		Loader:    cli,
	})
	if err != nil {
		log.Fatalf("failed to start the push receiver: %v", err)
	}
	r.Handle("/v2", rc)
	r.Handle("/v2/", rc)
	r.Handle("/v2/*", rc)

	// Dashboard SPA — serve static files from public/, fallback to index.html.
	// Gracefully skipped if public/ doesn't exist (e.g. local dev without a build).
	if _, err := os.Stat("public/index.html"); err == nil {
		publicFS := http.Dir("public")
		fileServer := http.FileServer(publicFS)
		r.NotFound(func(w http.ResponseWriter, req *http.Request) {
			// Serve static asset if it exists on disk.
			if !strings.Contains(req.URL.Path, ".") {
				// No file extension — SPA route, serve index.html.
				req.URL.Path = "/"
			} else if _, err := fs.Stat(os.DirFS("public"), strings.TrimPrefix(req.URL.Path, "/")); err != nil {
				// File with extension doesn't exist — also serve index.html.
				req.URL.Path = "/"
			}
			fileServer.ServeHTTP(w, req)
		})
		slog.Info("Dashboard enabled", "path", "/")
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "7700"
	}

	var handler http.Handler = r
	if tele.Active() {
		handler = telemetry.Handler(r, untraced)
	}

	srv := &http.Server{
		Addr:    ":" + port,
		Handler: handler,
		// ReadHeaderTimeout guards against Slowloris attacks (client that sends headers slowly).
		// WriteTimeout is intentionally absent: synchronous /deploy and SSE /jobs/{id}/logs
		// hold the connection open for the duration of a job (up to ROLLHOOK_HEALTH_TIMEOUT_MS),
		// so a blanket WriteTimeout would kill those connections mid-flight.
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdown(exec, rc, cancelJobs, srv)
	}()

	slog.Info("RollHook starting", "port", port)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	// ListenAndServe returns as soon as Shutdown starts; the process must outlive the whole sequence.
	<-shutdownDone
	flushCtx, flush := context.WithTimeout(context.Background(), shutdownTelemetry)
	defer flush()
	if err := tele.Shutdown(flushCtx); err != nil {
		slog.Warn("telemetry: flush on shutdown failed", "err", err)
	}
	slog.Info("RollHook stopped")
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

// logOldRegistryDir reports the registry directory an earlier RollHook kept under
// DATA_DIR. Nothing reads it any more; it is never deleted here.
func logOldRegistryDir(dataDir string) {
	dir := filepath.Join(dataDir, "registry")
	if _, err := os.Stat(dir); err != nil {
		return
	}
	var size int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil {
			size += info.Size()
		}
		return nil
	})
	slog.Info("old registry data is no longer used and can be deleted", "path", dir, "size_mb", size>>20)
}
