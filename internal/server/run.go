package server

import (
	"context"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
	"github.com/jkrumm/rollhook/internal/telemetry"
)

const (
	defaultPort       = "7700"
	sweepInterval     = 24 * time.Hour
	dockerStartupPing = 5 * time.Second
)

// Run starts RollHook from its environment and serves until SIGINT or SIGTERM, then returns
// once the shutdown is complete. Only a failure to start, or of the listener, is an error.
func Run(ctx context.Context) error {
	// Before anything is opened: a file or a socket opened as root would stay readable by root alone.
	if err := dropPrivileges(); err != nil {
		return err
	}
	secret, err := config.Secret()
	if err != nil {
		return err
	}
	publicURL, err := config.PublicURL()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Telemetry first, so every later log line and span goes through it. Off without
	// an OTLP endpoint; a setup that fails never stops the server.
	tele, err := telemetry.Setup(ctx)
	if err != nil {
		slog.Error("telemetry disabled: setup failed", "err", err)
	}

	warnShortSecret(secret)

	cfg := config.Load()

	sqlDB, err := db.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	store := db.NewStore(sqlDB)
	interruptedJobs, interrupted := store.MarkInterruptedJobsFailed()

	pruneLogs(store, cfg)
	go every(ctx, sweepInterval, func() { pruneLogs(store, cfg) })

	cli, err := dockerpkg.NewClient()
	if err != nil {
		return err
	}
	defer cli.Close()
	pingDocker(ctx, cli)

	srv, err := New(Params{
		Config:       cfg,
		Secret:       secret,
		PublicURL:    publicURL,
		Store:        store,
		Docker:       cli,
		OIDC:         oidcpkg.New(oidcpkg.Issuer(), publicURL),
		DashboardDir: "public",
		Traced:       tele.Active(),
		Interrupted:  interrupted,

		InterruptedJobs: interruptedJobs,
	})
	if err != nil {
		return err
	}

	go every(ctx, sweepInterval, srv.receiver.Sweep)

	port := os.Getenv("PORT")
	if port == "" {
		port = defaultPort
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", ":"+port)
	if err != nil {
		return err
	}
	slog.Info("RollHook starting", "port", port)
	serveErr := srv.Serve(ctx, ln)

	// Serve returns once the whole shutdown sequence is done; the exporters flush last.
	flushCtx, flush := context.WithTimeout(context.Background(), shutdownTelemetry)
	defer flush()
	if err := tele.Shutdown(flushCtx); err != nil {
		slog.Warn("telemetry: flush on shutdown failed", "err", err)
	}
	slog.Info("RollHook stopped")
	return serveErr
}

// warnShortSecret logs one warning for a secret under config.RecommendedSecretLen characters.
// The server still starts: production may run one that is shorter than the recommendation.
func warnShortSecret(secret string) {
	if len(secret) < config.RecommendedSecretLen {
		slog.Warn("ROLLHOOK_SECRET is short: use at least 32 random characters", "length", len(secret))
	}
}

// pingDocker is the startup connectivity check. It is non-fatal, so the process stays up and
// /ready can report why, instead of the container never becoming healthy at all.
func pingDocker(ctx context.Context, cli dockerpkg.API) {
	ctx, cancel := context.WithTimeout(ctx, dockerStartupPing)
	defer cancel()
	if err := cli.Ping(ctx); err != nil {
		slog.Error("docker daemon unreachable at startup — deploys will fail until this is fixed",
			"docker_host", cli.DaemonHost(), "error", err)
		return
	}
	slog.Info("docker daemon reachable", "docker_host", cli.DaemonHost())
}

// pruneLogs removes the finished jobs older than the retention with their logs (bar the rollback
// targets of the images the host keeps), then every log file older than it, those of the kept rollback targets included.
func pruneLogs(store *db.Store, cfg config.Config) {
	dataDir, retentionDays := cfg.DataDir, cfg.LogRetentionDays
	jobs, err := store.PruneJobs(dataDir, retentionDays, cfg.ImageKeepCount)
	if err != nil {
		slog.Warn("log retention: job prune failed", "error", err)
	} else if jobs > 0 {
		slog.Info("log retention: pruned old jobs", "removed", jobs)
	}
	removed, err := db.PruneLogs(dataDir, retentionDays)
	if err != nil {
		slog.Warn("log retention: prune failed", "error", err)
	} else if removed > 0 {
		slog.Info("log retention: pruned old job logs", "removed", removed)
	}
}

// every calls fn each interval until ctx is done.
func every(ctx context.Context, interval time.Duration, fn func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			fn()
		}
	}
}
