package jobs

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
	"github.com/jkrumm/rollhook/internal/notifier"
	"github.com/jkrumm/rollhook/internal/telemetry"
)

// rolloutFunc has the signature of steps.Rollout.
type rolloutFunc func(ctx context.Context, api dockerpkg.API, stack composecheck.Stack, service, imageTag string, healthTimeoutMS, drainDelayMS int, logFn func(string), hooks steps.Hooks) error

// Executor orchestrates sequential job execution via the internal queue.
type Executor struct {
	store   *db.Store
	docker  dockerpkg.API
	queue   *Queue
	feed    LogFeed
	dataDir string
	cfg     config.Config

	// pending counts the jobs queued or running: the rollhook.queue.depth gauge.
	pending  atomic.Int64
	notifyWG sync.WaitGroup
	// notify overrides notifier.Notify; nil means the real notifier (tests inject a fake).
	notify func(context.Context, notifier.Config, db.Job)
	// rollout overrides steps.Rollout, which runs docker compose; nil means the real one.
	rollout rolloutFunc
	// timeout overrides the job deadline, cfg.SyncTimeout(); tests shrink it.
	timeout time.Duration
	// onFinish runs each time a job reaches a terminal status; nil until OnFinish sets it.
	onFinish atomic.Pointer[func()]
}

// deadline is how long one job may run, from the moment it starts.
func (e *Executor) deadline() time.Duration {
	if e.timeout > 0 {
		return e.timeout
	}
	return e.cfg.SyncTimeout()
}

// OnFinish sets fn to run each time a job has finished, whatever its outcome, once its status is stored.
// It runs on the job's goroutine, so it must not block. A later call replaces fn.
func (e *Executor) OnFinish(fn func()) {
	e.onFinish.Store(&fn)
}

// NewExecutor creates an Executor with a started internal queue.
// ctx is forwarded to the queue so SIGTERM can interrupt in-flight deploys.
func NewExecutor(ctx context.Context, store *db.Store, cli dockerpkg.API, cfg config.Config) *Executor {
	e := &Executor{
		store:   store,
		docker:  cli,
		queue:   NewQueue(ctx),
		dataDir: cfg.DataDir,
		cfg:     cfg,
	}
	telemetry.ObserveQueueDepth(e.pending.Load)
	return e
}

// Logs is the feed that wakes the readers of a job's log.
func (e *Executor) Logs() *LogFeed {
	return &e.feed
}

// ReportInterrupted gives each job a start found cut off what a failed job gets: its log
// line, its "Deploy:" record and its notification. The process that ran it could send none.
func (e *Executor) ReportInterrupted(ids []string) {
	for _, id := range ids {
		job, err := e.store.Get(id)
		if err != nil || job == nil || job.Failure == nil {
			slog.Error("report interrupted job: cannot read it", "job", id, "err", err)
			continue
		}
		_ = db.AppendLog(db.LogPath(e.dataDir, id), "[executor] ERROR: "+job.Failure.Message)
		ctx, span := startJob(context.Background(), trace.SpanContext{}, *job)
		e.finish(ctx, span, *job, time.Now())
		e.notifyAsync(notifyConfigFromEnv(), *job)
	}
}

// startJob starts the span of job, in the trace of parent when that is one.
func startJob(ctx context.Context, parent trace.SpanContext, job db.Job) (context.Context, trace.Span) {
	return telemetry.StartDetached(ctx, parent, "deploy "+job.App,
		attribute.String("deploy.service", job.App),
		attribute.String("deploy.image_tag", job.ImageTag),
		attribute.String("deploy.job_id", job.ID),
		attribute.String("deploy.trigger", cmp.Or(job.Trigger, db.TriggerDeploy)),
	)
}

// NewJob builds a db.Job for the given imageTag with queued status.
// Use together with Submit to schedule a deployment.
func NewJob(imageTag string) db.Job {
	now := time.Now().UTC()
	return db.Job{
		ID:        newID(),
		App:       dockerpkg.AppFromRef(imageTag),
		Status:    db.StatusQueued,
		ImageTag:  imageTag,
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// newID is a random version-4 UUID in its canonical text form, read from crypto/rand.
func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails: since Go 1.24 a failure ends the process instead of returning
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Submit persists job in the database, writes the initial log entry, and
// enqueues asynchronous execution. Returns immediately. The job joins the trace
// of ctx (the request that created it) and stores that trace's id; ctx does not
// bound the job, which runs on after the request has answered.
func (e *Executor) Submit(ctx context.Context, job db.Job) error {
	// Refused before anything is recorded: a job nobody will run must leave no row behind.
	if e.queue.Draining() {
		return fmt.Errorf("executor: %w", ErrQueueDrained)
	}
	if err := db.EnsureLogDir(e.dataDir); err != nil {
		return fmt.Errorf("executor: ensure log dir: %w", err)
	}
	parent := trace.SpanContextFromContext(ctx)
	job.TraceID = telemetry.TraceID(ctx)
	if err := e.store.Insert(job); err != nil {
		return fmt.Errorf("executor: insert job: %w", err)
	}

	logPath := db.LogPath(e.dataDir, job.ID)
	what := "Deployment"
	if job.Trigger == db.TriggerRollback {
		what = "Rollback"
	}
	_ = db.AppendLog(logPath, fmt.Sprintf("[queue] %s queued: %s @ %s", what, job.App, job.ImageTag))
	e.feed.Notify(job.ID)

	e.pending.Add(1)
	if err := e.queue.Enqueue(func(ctx context.Context) {
		defer e.pending.Add(-1)
		e.run(ctx, job, parent)
	}); err != nil {
		e.pending.Add(-1)
		// Drain won the race between the check above and here: the row exists, so close it.
		msg := "not run: " + err.Error()
		if updErr := e.store.UpdateOutcome(job.ID, db.StatusFailed, &msg, interrupted(job.ID, msg)); updErr != nil {
			slog.Error("fail refused job", "job", job.ID, "err", updErr)
		}
		e.feed.Notify(job.ID)
		return fmt.Errorf("executor: %w", err)
	}
	return nil
}

// interrupted is the failure of a job that never started because the server was shutting down.
func interrupted(jobID, msg string) *db.Failure {
	return &db.Failure{Kind: db.FailureInterrupted, Message: msg, Hint: hintFor(db.FailureInterrupted, jobID)}
}

func (e *Executor) run(ctx context.Context, job db.Job, parent trace.SpanContext) {
	logPath := db.LogPath(e.dataDir, job.ID)
	start := time.Now()

	// The first step is the wait since the job was made.
	clock := &stepClock{name: db.StepQueue, since: job.CreatedAt}

	// The job is a span of the request that created it: same trace, its own lifetime.
	ctx, span := startJob(ctx, parent, job)

	// The jobs context is cancelled when the shutdown drain ran out. A job still waiting
	// then never starts: it is failed as interrupted, like one a restart finds in the queue.
	if ctx.Err() != nil {
		msg := "interrupted: server shut down before the job started"
		_ = db.AppendLog(logPath, "[executor] ERROR: "+msg)
		failure := interrupted(job.ID, msg)
		e.saveSteps(job.ID, clock)
		if err := e.store.UpdateOutcome(job.ID, db.StatusFailed, &msg, failure); err != nil {
			slog.Error("fail interrupted job", "job", job.ID, "err", err)
		}
		e.feed.Notify(job.ID)
		job.Status, job.Error, job.Failure = db.StatusFailed, &msg, failure
		e.finish(ctx, span, job, start)
		e.notifyAsync(notifyConfigFromEnv(), job)
		return
	}

	// Open log file once for the full job duration — avoids open/write/close per line.
	// The SSE reader opens independently with O_RDONLY so there is no conflict.
	logFile, err := db.OpenLog(logPath)
	if err != nil {
		slog.Error("failed to open log file", "job", job.ID, "err", err)
	}
	if logFile != nil {
		defer logFile.Close()
	}
	log := func(line string) {
		if logFile == nil {
			return
		}
		if err := db.AppendLogLine(logFile, line); err != nil {
			slog.Warn("append log failed", "job", job.ID, "err", err)
		}
		e.feed.Notify(job.ID)
	}

	if err := e.store.UpdateStatus(job.ID, db.StatusRunning, nil); err != nil {
		slog.Error("set job running failed", "job", job.ID, "err", err)
	}

	// One deadline over the whole job: a Docker call that never returns must not hold the
	// single worker, and every job queued behind it, for ever.
	jobCtx, cancelDeadline := context.WithTimeoutCause(ctx, e.deadline(), errJobDeadline)
	defer cancelDeadline()

	finalStatus := db.StatusSuccess
	var finalErr *string
	var failure *db.Failure
	leftover, execErr := e.execute(jobCtx, job, log, clock)
	clock.end(time.Now()) // the prune below is no step of the deploy
	if err := execErr; err != nil {
		finalStatus = db.StatusFailed
		msg := err.Error()
		failure = classify(jobCtx, job.ID, err)
		switch {
		case failure.Kind == db.FailureTimeout:
			msg = fmt.Sprintf("timeout: the job ran past its deadline of %s: %s", e.deadline(), msg)
		case ctx.Err() != nil:
			msg = "interrupted: server shut down while the job was running: " + msg
		}
		finalErr = &msg
	}

	// After the failure is classified: a deadline that passes during the prune is not why the job failed.
	e.prune(ctx, job, finalStatus, log)

	if failure != nil {
		log(fmt.Sprintf("[executor] ERROR: %s", *finalErr))
		log(fmt.Sprintf("[executor] FAILED (%s): %s", failure.Kind, failure.Hint))
	} else {
		log(fmt.Sprintf("[executor] Deployment successful: %s", job.App))
	}

	e.saveSteps(job.ID, clock)
	var storeErr error
	if leftover != nil {
		storeErr = e.store.FailWithRollout(job.ID, finalErr, failure, *leftover)
	} else {
		storeErr = e.store.UpdateOutcome(job.ID, finalStatus, finalErr, failure)
	}
	if storeErr != nil {
		slog.Error("update job status failed", "job", job.ID, "err", storeErr)
	}
	e.feed.Notify(job.ID)

	notifyJob := job
	notifyJob.Status = finalStatus
	notifyJob.Error = finalErr
	notifyJob.Failure = failure
	e.finish(ctx, span, notifyJob, start)
	e.notifyAsync(notifyConfigFromEnv(), notifyJob)
}

// finish closes the job's span, records its duration and writes the one log record
// per finished job ("Deploy: <app> <image>", with the deploy.* attributes) inside
// the span, so the record carries the trace and span id.
func (e *Executor) finish(ctx context.Context, span trace.Span, job db.Job, start time.Time) {
	if fn := e.onFinish.Load(); fn != nil {
		(*fn)()
	}
	result, level, kind := "success", slog.LevelInfo, ""
	if job.Status != db.StatusSuccess {
		result, level = "failed", slog.LevelError
	}
	attrs := []slog.Attr{
		slog.String("deploy.service", job.App),
		slog.String("deploy.image_tag", job.ImageTag),
		slog.String("deploy.status", result),
		slog.String("deploy.job_id", job.ID),
	}
	if f := job.Failure; f != nil && result == "failed" {
		kind = string(f.Kind)
		attrs = append(attrs,
			slog.String("deploy.failure.kind", kind),
			slog.String("deploy.failure.message", f.Message),
			slog.String("deploy.failure.hint", f.Hint),
		)
	}
	slog.LogAttrs(ctx, level, fmt.Sprintf("Deploy: %s %s", job.App, job.ImageTag), attrs...)

	span.SetAttributes(attribute.String("deploy.status", result))
	if result == "success" {
		span.End()
	} else {
		telemetry.EndSpanKind(span, kind)
	}
	telemetry.RecordDeploy(ctx, job.App, result, kind, time.Since(start))
}

// notifyConfigFromEnv reads notification settings from the environment.
func notifyConfigFromEnv() notifier.Config {
	return notifier.Config{
		WebhookURL:   os.Getenv("NOTIFICATION_WEBHOOK_URL"),
		NtfyURL:      os.Getenv("NTFY_URL"),
		NtfyToken:    os.Getenv("NTFY_TOKEN"),
		DashboardURL: os.Getenv("ROLLHOOK_URL"),
	}
}

// notifyAsync sends notifications off the queue worker so a slow sink never
// delays the next deploy. The goroutine is tracked so Drain can wait for it.
// It deliberately uses context.Background(): a SIGTERM-cancelled job context
// must not suppress the final notification (notifier bounds each send itself).
func (e *Executor) notifyAsync(cfg notifier.Config, job db.Job) {
	notify := e.notify
	if notify == nil {
		notify = notifier.Notify
	}
	e.notifyWG.Add(1)
	go func() {
		defer e.notifyWG.Done()
		notify(context.Background(), cfg, job)
	}()
}

// Drain stops accepting new jobs, waits for queued and in-flight jobs, then for
// in-flight notifications, all within one shared timeout. Returns false on timeout.
func (e *Executor) Drain(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	if !e.queue.Drain(timeout) {
		return false
	}
	done := make(chan struct{})
	go func() {
		e.notifyWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(time.Until(deadline)):
		return false
	}
}

// Shutdown ends the executor's work within drain + cancelWait. It stops accepting
// jobs and gives the running and queued ones drain to finish. Past that it calls
// cancel, which interrupts the running job and fails the queued ones as interrupted,
// and waits up to cancelWait for the rollout's own cleanup to complete.
// Returns true when everything finished before the cancel.
func (e *Executor) Shutdown(drain, cancelWait time.Duration, cancel func()) bool {
	if e.Drain(drain) {
		return true
	}
	slog.Warn("shutdown: drain timed out, cancelling jobs", "drain", drain)
	cancel()
	if !e.Drain(cancelWait) {
		slog.Error("shutdown: the running job did not finish its cleanup in time", "wait", cancelWait)
	}
	return false
}

// step runs one step of a job as a span of its own.
func step[T any](ctx context.Context, name string, attrs []attribute.KeyValue, fn func(context.Context) (T, error)) (T, error) {
	sctx, span := telemetry.StartSpan(ctx, name, attrs...)
	v, err := fn(sctx)
	if err != nil {
		telemetry.EndSpanKind(span, string(kindOf(ctx, err)))
	} else {
		span.End()
	}
	return v, err
}

// reportTo saves the output of the containers a rollback removes as the job's container log.
func (e *Executor) reportTo(jobID string, log func(string)) steps.ReportFunc {
	return func(reports []steps.ContainerReport) {
		if err := writeContainerLog(db.ContainerLogPath(e.dataDir, jobID), reports); err != nil {
			log(fmt.Sprintf("[rollout] Warning: could not save the new containers' logs: %s", err))
		}
	}
}

// execute runs the steps of job. leftover is set when the job failed and the cleanup of its new
// containers did too: what the next start needs to finish it.
func (e *Executor) execute(ctx context.Context, job db.Job, log func(string), clock *stepClock) (leftover *db.Rollout, err error) {
	// Step 1: Discover
	clock.enter(db.StepCheck)
	result, err := step(ctx, "discover", nil, func(ctx context.Context) (*steps.DiscoveryResult, error) {
		return steps.Discover(ctx, e.docker, job.ImageTag, steps.Target{Project: job.TargetProject, Service: job.TargetService}, e.cfg.AppsDir)
	})
	if err != nil {
		return nil, err
	}
	if err := e.store.UpdateDiscovery(job.ID, result.ComposePath, result.Service, result.Project); err != nil {
		slog.Warn("persist discovery failed", "job", job.ID, "err", err)
	}
	log(fmt.Sprintf("[discover] %s in %s", result.Service, result.Stack().Files()))

	// Step 2: Validate
	if _, err := step(ctx, "validate", nil, func(context.Context) (struct{}, error) {
		return struct{}{}, steps.Validate(result.Stack(), result.Service, job.ImageTag, log)
	}); err != nil {
		log("[validate] FAILED")
		return nil, err
	}
	log("[validate] OK")

	// Step 3: Pull — never for a job that deploys what is already on the host: a
	// pull would fetch whatever the registry serves under that tag today.
	clock.enter(db.StepImage)
	if _, err := step(ctx, "image", []attribute.KeyValue{attribute.Bool("image.pull", !job.SkipPull)}, func(ctx context.Context) (struct{}, error) {
		if job.SkipPull {
			log(fmt.Sprintf("[pull] %s is already on the host, not pulling", job.ImageTag))
			return struct{}{}, nil
		}
		return struct{}{}, steps.Pull(ctx, e.docker, job.ImageTag, log)
	}); err != nil {
		return nil, err
	}

	// Step 4: Rollout
	clock.enter(db.StepStart)
	progress := db.Rollout{Project: result.Project, Service: result.Service}
	hooks := steps.Hooks{
		Started: func(oldIDs []string) error {
			progress.Containers = oldIDs
			return e.store.UpdateRollout(job.ID, progress)
		},
		Draining: func() error { return e.store.StartDrain(job.ID, progress) },
		Waiting:  func() { clock.enter(db.StepHealth) },
		Healthy:  func() { clock.enter(db.StepDrain) },
		// The cleanup of a failed rollout is not part of the step that failed.
		RollingBack: func() { clock.end(time.Now()) },
		Report:      e.reportTo(job.ID, log),
		CleanupFailed: func(left []string) {
			progress.Leftovers = left
			leftover = &progress
			log("[rollout] The cleanup did not finish: the next start of RollHook tries again")
		},
	}
	rollout := e.rollout
	if rollout == nil {
		rollout = steps.Rollout
	}
	if _, err := step(ctx, "rollout", nil, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, rollout(ctx, e.docker, result.Stack(), result.Service, job.ImageTag, e.cfg.HealthTimeoutMS, e.cfg.DrainDelayMS, log, hooks)
	}); err != nil {
		return leftover, err
	}
	return nil, nil
}

// pruneTimeout bounds the prune after a job. It runs on the server's context, not the
// job's: a job that ran past its deadline has pulled an image too.
const pruneTimeout = time.Minute

// prune removes the stale images of the job's repository after every outcome, so a broken
// app that CI keeps pushing cannot grow the disk by one image a push. Best effort: it never
// changes the job's outcome.
func (e *Executor) prune(ctx context.Context, job db.Job, status db.JobStatus, log func(string)) {
	if ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, pruneTimeout)
	defer cancel()
	if _, err := step(ctx, "prune", nil, func(ctx context.Context) (struct{}, error) {
		successful, err := e.store.SuccessfulImageTags()
		if err != nil {
			// Without them the prune could delete the version to roll back to.
			return struct{}{}, fmt.Errorf("read successful jobs: %w", err)
		}
		var targets []string
		if repo := dockerpkg.RepoFromRef(job.ImageTag); repo != "" && e.cfg.ImageKeepCount > 0 {
			if targets, err = e.rollbackTargets(ctx, repo, job, status); err != nil {
				return struct{}{}, fmt.Errorf("find rollback targets: %w", err)
			}
		}
		return struct{}{}, dockerpkg.PruneImages(ctx, e.docker, job.ImageTag, e.cfg.ImageKeepCount, targets, successful, log)
	}); err != nil {
		log(fmt.Sprintf("[prune] WARNING: %s", err))
	}
}
