package steps

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.yaml.in/yaml/v4"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/telemetry"
)

const pollIntervalMS = 1_000

// Timing knobs; package vars so tests can shrink them.
var (
	newContainerPollInterval = 500 * time.Millisecond
	newContainerPollAttempts = 10
	healthPollInterval       = pollIntervalMS * time.Millisecond
	// rollbackTimeout bounds the container list of a rollback, and apart from it each removal.
	rollbackTimeout = 30 * time.Second

	// composeTimeout bounds one docker compose call; composeWaitDelay is how long a call that was
	// sent SIGTERM gets to exit before it is killed.
	composeTimeout   = 5 * time.Minute
	composeWaitDelay = 15 * time.Second

	// A drain gets drainSlack plus the longest stop grace of the old containers (stopGraceDefault
	// for one that sets none: the daemon's own default). The stops of a rollback get the same.
	drainSlack       = 30 * time.Second
	stopGraceDefault = 10 * time.Second
)

// composeRunner runs `docker-compose <args...>` in dir and returns the combined output. env is added to the
// allow-listed environment of the call, as KEY=VALUE.
type composeRunner func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error)

// runCompose is the production composeRunner. It passes only an allow-listed
// environment so RollHook's own VERSION/PORT/DATA_DIR never shadow the app's .env.
// A call lasts at most composeTimeout. When that or ctx ends it, compose gets SIGTERM
// to stop what it started, and is killed composeWaitDelay later if it is still there.
func runCompose(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	// The standalone Compose binary: the image holds no Docker CLI, and Compose talks to the daemon itself.
	cctx, cancel := context.WithTimeout(ctx, composeTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "docker-compose", args...)
	cmd.Dir = dir
	cmd.Env = append(composecheck.Env(os.Environ()), env...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = composeWaitDelay
	out, err := cmd.CombinedOutput()
	if err != nil && ctx.Err() == nil && cctx.Err() != nil {
		err = fmt.Errorf("docker-compose ran past %s: %w", composeTimeout, err)
	}
	return out, err
}

// Hooks are what a rollout tells its caller while it runs. Each may be nil. An error of
// Started or Draining fails the rollout before the step it announces: a crash could not
// be cleaned up safely from a state the caller did not store.
type Hooks struct {
	// Started gets the IDs of the containers that run before the rollout creates any.
	Started func(oldIDs []string) error
	// Draining is called when the new containers are healthy, before the first old one is stopped.
	Draining func() error
	// Waiting is called when the new containers exist and the wait for their health begins.
	Waiting func()
	// Healthy is called when they are all healthy and the drain begins, its delay included.
	Healthy func()
	// RollingBack is called when a failed rollout starts to remove its new containers.
	RollingBack func()
	// Report gets the new containers' state and output before a rollback removes them.
	Report ReportFunc
	// CleanupFailed is called when the rollback of a failed rollout did not finish. left are the
	// new containers that may still be there; it is empty when the rollout does not know them.
	CleanupFailed func(left []string)
}

// call runs a hook that may be nil.
func call(hook func()) {
	if hook != nil {
		hook()
	}
}

// Rollout performs a zero-downtime rolling deploy:
// scale up new containers, wait for health, drain old containers.
// On any failure after scale-up it hands each new container's state and output
// to hooks.Report, then rolls the containers back before returning the error.
// A failure is a *FailError for every cause the rollout knows.
func Rollout(ctx context.Context, api dockerpkg.API, stack composecheck.Stack, service, imageTag string, healthTimeoutMS, drainDelayMS int, logFn func(string), hooks Hooks) error {
	return rollout(ctx, api, runCompose, stack, service, imageTag, healthTimeoutMS, drainDelayMS, logFn, hooks)
}

func rollout(ctx context.Context, api dockerpkg.API, compose composeRunner, stack composecheck.Stack, service, imageTag string, healthTimeoutMS, drainDelayMS int, rawLog func(string), hooks Hooks) (err error) {
	project := stack.Project

	// Replicas are awaited in parallel, so the log callback must be goroutine-safe.
	var logMu sync.Mutex
	logFn := func(line string) {
		logMu.Lock()
		defer logMu.Unlock()
		rawLog(line)
	}

	// A process on the host that runs compose on this stack holds the lock meanwhile. Taken before
	// the containers are listed and released after the cleanup, which is deferred later.
	unlock, err := lockStack(ctx, stack.Dir(), logFn)
	if err != nil {
		return err
	}
	defer unlock()

	// 1. Capture old container IDs before scale-up. Stale leftovers (exited/created/dead)
	// are removed first: they do not serve traffic, must not inflate the replica count,
	// and `compose up --no-recreate` would otherwise restart them as "new" replicas.
	existing, err := dockerpkg.ListServiceContainers(ctx, api, project, service)
	if err != nil {
		return err
	}
	oldIDs := make(map[string]struct{}, len(existing))
	var oldImages []string
	for _, c := range existing {
		if dockerpkg.IsStale(c) {
			removeStale(ctx, api, c.ID, logFn)
			continue
		}
		oldIDs[c.ID] = struct{}{}
		oldImages = append(oldImages, c.ImageID)
	}

	scaleCount := scaleTarget(len(oldIDs))
	logFn(fmt.Sprintf("[rollout] Scaling %s: %d→%d (%s)", service, len(oldIDs), scaleCount, imageTag))

	// The new image goes in an override file in a private temp directory, merged after the app's own files: Compose
	// keeps the first file's directory and its .env (or the env files the stack was started with), so the app's variables and secrets are read where they
	// are and never copied. The override holds the image reference and nothing else.
	overrideDir, overridePath, err := writeOverride(service, imageTag)
	if err != nil {
		return fmt.Errorf("rollout: prepare image override: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(overrideDir); removeErr != nil {
			logFn(fmt.Sprintf("[rollout] Warning: failed to remove the override directory: %s", removeErr))
		}
	}()

	if hooks.Started != nil {
		if err := hooks.Started(slices.Sorted(maps.Keys(oldIDs))); err != nil {
			return fmt.Errorf("rollout: store the running containers: %w", err)
		}
	}

	// From here on any failure may have left new containers behind. A failed drain is the
	// exception: the new containers are healthy and serve, so they stay.
	var newContainers []dockerpkg.Container
	defer func() {
		if err == nil || kindOfErr(err) == db.FailureDrainFailed {
			return
		}
		call(hooks.RollingBack)
		rbCtx, rbSpan := telemetry.StartSpan(ctx, "rollback")
		left, selected, cleanupErr := cleanupNewContainers(rbCtx, api, project, service, oldIDs, err.Error(), logFn, hooks.Report)
		if selected >= 0 {
			rbSpan.SetAttributes(attribute.Int("containers.removed", selected-len(left)))
		}
		telemetry.EndSpan(rbSpan, cleanupErr)
		if cleanupErr == nil || hooks.CleanupFailed == nil {
			return // a cleanup error is logged; the job reports err
		}
		if len(left) == 0 { // the daemon did not list them: name those the rollout had found
			left = containerIDs(newContainers)
		}
		hooks.CleanupFailed(left)
	}()

	// 2. Scale up via docker compose subprocess. --pull never: the pull step has
	// already ensured the image, and a compose file with pull_policy: always would
	// otherwise pull from this host, which serves no images. Naming the service
	// with --no-deps keeps compose off the rest of the project: a bare `up`
	// creates and starts every sibling, so one broken sibling would fail this deploy.
	scaleCtx, scaleSpan := telemetry.StartSpan(ctx, "scale up", attribute.Int("replicas.from", len(oldIDs)), attribute.Int("replicas.to", scaleCount))
	// IMAGE_TAG is also set for the call, so a file written with `image: ${IMAGE_TAG:-...}` resolves it to the same
	// image for its other uses.
	out, err := compose(scaleCtx, stack.Dir(), []string{"IMAGE_TAG=" + imageTag}, append(stackArgs(stack),
		"-f", overridePath,
		"up", "-d", "--no-deps", "--no-recreate", "--pull", "never",
		"--scale", fmt.Sprintf("%s=%d", service, scaleCount),
		service,
	)...)
	if err != nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				logFn(fmt.Sprintf("[rollout] %s", line))
			}
		}
		err = fail(db.FailureComposeUpFailed, fmt.Errorf("docker compose up --scale failed: %w", err))
		telemetry.EndSpan(scaleSpan, err)
		return err
	}

	// 3. Find new containers — poll until all expected replicas appear.
	expectedNew := scaleCount - len(oldIDs)
	if expectedNew < 1 {
		expectedNew = 1
	}
	newContainers, err = pollNewContainers(scaleCtx, api, project, service, oldIDs, expectedNew)
	if err == nil {
		scaleSpan.SetAttributes(attribute.Int("containers.new", len(newContainers)))
	}
	telemetry.EndSpan(scaleSpan, err)
	if err != nil {
		return err
	}

	// 4. Wait for all new containers in parallel against one shared deadline.
	call(hooks.Waiting)
	if err := waitAllHealthy(ctx, api, newContainers, healthTimeoutMS, logFn); err != nil {
		return fmt.Errorf("rolling deploy failed: %w", err)
	}

	call(hooks.Healthy)

	// A reverse proxy only routes to a new container after its own discovery lag
	// (e.g. Traefik's provider throttle), while it drops a SIGTERMed old one within
	// ~0.5s. Draining immediately opens a window with no healthy backend.
	drainCtx, drainSpan := telemetry.StartSpan(ctx, "drain", attribute.Int("containers.old", len(oldIDs)))
	if len(oldIDs) > 0 && drainDelayMS > 0 {
		delay := time.Duration(drainDelayMS) * time.Millisecond
		logFn(fmt.Sprintf("[rollout] New containers healthy; waiting %s before draining old containers (reverse-proxy discovery)", delay))
		select {
		case <-ctx.Done():
			err = fmt.Errorf("rolling deploy cancelled while waiting to drain: %w", ctx.Err())
			telemetry.EndSpan(drainSpan, err)
			return err
		case <-time.After(delay):
		}
	}

	// 5. One more look: a container that died during the delay must not cost the old ones.
	if err := checkStillHealthy(drainCtx, api, newContainers); err != nil {
		err = fmt.Errorf("rolling deploy failed: %w", err)
		telemetry.EndSpan(drainSpan, err)
		return err
	}

	// 6. All new containers healthy — drain old containers.
	if hooks.Draining != nil {
		if err := hooks.Draining(); err != nil {
			err = fmt.Errorf("rollout: store the start of the drain: %w", err)
			telemetry.EndSpan(drainSpan, err)
			return err
		}
	}
	err = drainOld(drainCtx, api, oldIDs, logFn)
	telemetry.EndSpan(drainSpan, err)
	if err != nil {
		return err
	}

	removeSuperseded(ctx, api, oldImages, newContainers, logFn)
	logFn(fmt.Sprintf("[rollout] Service %s rolled out successfully", service))
	return nil
}

// stackArgs are the global docker compose flags that name stack as it was started: without -p Compose would create the
// replicas under the project name it derives from the files, and a file left out would drop its settings from them.
func stackArgs(stack composecheck.Stack) []string {
	args := []string{"-p", stack.Project}
	for _, path := range stack.EnvFiles {
		args = append(args, "--env-file", path)
	}
	for _, path := range stack.ConfigFiles {
		args = append(args, "-f", path)
	}
	return args
}

// removeSuperseded removes the image the drained containers ran once nothing uses it
// and it has lost its tag, so a reused tag does not leave one image behind per deploy.
// Best effort: it never fails the rollout.
func removeSuperseded(ctx context.Context, api dockerpkg.API, oldImages []string, fresh []dockerpkg.Container, logFn func(string)) {
	if len(oldImages) == 0 || ctx.Err() != nil {
		return
	}
	newImages := make([]string, 0, len(fresh))
	for _, c := range fresh {
		newImages = append(newImages, c.ImageID)
	}
	if err := dockerpkg.RemoveSupersededImages(ctx, api, oldImages, newImages, logFn); err != nil {
		logFn(fmt.Sprintf("[prune] WARNING: %s", err))
	}
}

// kindOfErr is the failure kind err carries, "" for an error of no kind.
func kindOfErr(err error) db.FailureKind {
	var fe *FailError
	if errors.As(err, &fe) {
		return fe.Kind
	}
	return ""
}

// drainOld stops and removes the old containers in parallel, so the drain takes as long as
// the slowest one. It runs on a context of its own, drainSlack plus the longest stop grace
// of the containers: a deadline or a shutdown that cut the job off must not leave half the
// old replicas serving beside the new ones. ctx gives each call its trace, never its end.
//
// A container that could not be stopped fails the drain (drain_failed); one that was
// stopped but not removed is a warning, the next deploy removes it as stale.
func drainOld(ctx context.Context, api dockerpkg.API, oldIDs map[string]struct{}, logFn func(string)) error {
	if len(oldIDs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(oldIDs))
	for id := range oldIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	deadline := time.Now().Add(drainSlack + longestStopGrace(ctx, api, ids))

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		stopErr []string
	)
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			short := id[:min(12, len(id))]
			logFn(fmt.Sprintf("[rollout] Draining old container %s", short))
			sctx, span := telemetry.StartSpan(ctx, "drain container", attribute.String("container.id", short))
			dctx, cancel := context.WithDeadline(context.WithoutCancel(sctx), deadline)
			defer cancel()
			if err := dockerpkg.StopContainer(dctx, api, id); err != nil && !errors.Is(err, dockerpkg.ErrNotFound) {
				telemetry.EndSpan(span, err)
				logFn(fmt.Sprintf("[rollout] Could not stop %s: %s", short, err))
				mu.Lock()
				stopErr = append(stopErr, short)
				mu.Unlock()
				return
			}
			span.End()
			if err := dockerpkg.RemoveContainer(dctx, api, id); err != nil {
				logFn(fmt.Sprintf("[rollout] Warning removing %s: %s", short, err))
			}
		}()
	}
	wg.Wait()

	if len(stopErr) == 0 {
		return nil
	}
	sort.Strings(stopErr)
	return fail(db.FailureDrainFailed, fmt.Errorf("could not stop the old container(s) %s; the new containers are healthy and stay", strings.Join(stopErr, ", ")))
}

// longestStopGrace is the longest stop grace among ids as the daemon reports it,
// stopGraceDefault for a container that sets none or cannot be inspected.
func longestStopGrace(ctx context.Context, api dockerpkg.API, ids []string) time.Duration {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	graces := make([]time.Duration, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			graces[i] = stopGraceDefault
			if detail, err := dockerpkg.InspectContainer(ctx, api, id); err == nil && detail.StopTimeout > 0 {
				graces[i] = detail.StopTimeout
			}
		}()
	}
	wg.Wait()
	return slices.Max(graces)
}

// removeStale best-effort removes a leftover non-running container.
func removeStale(ctx context.Context, api dockerpkg.API, id string, logFn func(string)) {
	short := id[:min(12, len(id))]
	logFn(fmt.Sprintf("[rollout] Removing stale container %s", short))
	if err := dockerpkg.RemoveContainer(ctx, api, id); err != nil {
		logFn(fmt.Sprintf("[rollout] Warning removing stale %s: %s", short, err))
	}
}

// waitAllHealthy waits for every container concurrently; the first failure
// cancels the rest. All replicas share one deadline (healthTimeoutMS from now).
func waitAllHealthy(ctx context.Context, api dockerpkg.API, containers []dockerpkg.Container, timeoutMS int, logFn func(string)) error {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg       sync.WaitGroup
		firstMu  sync.Mutex
		firstErr error
	)
	for i, c := range containers {
		id := c.ID
		logFn(fmt.Sprintf("[rollout] Waiting for %s (%d/%d)", id[:min(12, len(id))], i+1, len(containers)))
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, span := telemetry.StartSpan(wctx, "wait healthy", attribute.String("container.id", id[:min(12, len(id))]))
			err := waitHealthy(cctx, api, id, timeoutMS, logFn)
			telemetry.EndSpan(span, err)
			if err != nil {
				firstMu.Lock()
				if firstErr == nil {
					firstErr = err
					cancel()
				}
				firstMu.Unlock()
			}
		}()
	}
	wg.Wait()
	return firstErr
}

// checkStillHealthy inspects each container once and fails for the first that no longer
// runs healthy. An inspect that fails keeps its own error.
func checkStillHealthy(ctx context.Context, api dockerpkg.API, containers []dockerpkg.Container) error {
	for _, c := range containers {
		short := c.ID[:min(12, len(c.ID))]
		detail, err := dockerpkg.InspectContainer(ctx, api, c.ID)
		if err != nil {
			return fmt.Errorf("container inspection failed: %w", err)
		}
		switch {
		case detail.State == "running" && detail.Health == "healthy":
		case detail.State == "running", detail.State == "paused":
			return &FailError{Kind: db.FailureUnhealthy, Container: containerFailureOf(detail), Err: fmt.Errorf("container %s did not stay healthy until the old containers were to be stopped (state %s, health %s)", short, detail.State, detail.Health)}
		default: // exited or dead, or restarting after an exit
			return &FailError{Kind: db.FailureExited, Container: containerFailureOf(detail), Err: fmt.Errorf("container %s became healthy, then exited with code %d before the old containers were stopped (state %s)", short, detail.ExitCode, detail.State)}
		}
	}
	return nil
}

// DrainOld stops and removes the containers ids as the drain of a rollout does, for a
// rollout whose process died while draining. logFn must be goroutine-safe.
func DrainOld(ctx context.Context, api dockerpkg.API, ids []string, logFn func(string)) error {
	return drainOld(ctx, api, idSet(ids), logFn)
}

func idSet(ids []string) map[string]struct{} {
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

// RollBackTo removes every container of the service that is not in oldIDs, for a
// rollout whose process died before it could clean up. An error means that one of them
// may still be there: left names those it could not remove, none when the daemon did not
// list them. logFn must be goroutine-safe.
func RollBackTo(ctx context.Context, api dockerpkg.API, project, service string, oldIDs []string, reason string, logFn func(string), report ReportFunc) (left []string, err error) {
	left, _, err = cleanupNewContainers(ctx, api, project, service, idSet(oldIDs), reason, logFn, report)
	return left, err
}

// RemoveLeftovers removes those of the containers ids that still exist, for a rollout whose
// own cleanup could not. It touches no other container of the service. The results are those
// of RollBackTo.
func RemoveLeftovers(ctx context.Context, api dockerpkg.API, project, service string, ids []string, reason string, logFn func(string), report ReportFunc) (left []string, err error) {
	left, _, err = cleanup(ctx, api, project, service, func(id string) bool { return slices.Contains(ids, id) }, reason, logFn, report)
	return left, err
}

// cleanupNewContainers rolls back every container that is not in oldIDs.
func cleanupNewContainers(ctx context.Context, api dockerpkg.API, project, service string, oldIDs map[string]struct{}, reason string, logFn func(string), report ReportFunc) (left []string, selected int, err error) {
	return cleanup(ctx, api, project, service, func(id string) bool { _, isOld := oldIDs[id]; return !isOld }, reason, logFn, report)
}

// cleanup rolls back the containers of the service that remove selects. It uses
// ctx for its trace only, so a cancelled deploy does not skip the cleanup. Every
// failure is logged; the error is for a caller that can try again. selected is how many containers
// it chose to remove, -1 when the daemon did not list them.
func cleanup(ctx context.Context, api dockerpkg.API, project, service string, remove func(id string) bool, reason string, logFn func(string), report ReportFunc) (left []string, selected int, err error) {
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()
	all, err := dockerpkg.ListServiceContainers(lctx, api, project, service)
	if err != nil {
		logFn(fmt.Sprintf("[rollout] Rollback cleanup error: %s", err))
		return nil, -1, err
	}
	created := slices.DeleteFunc(all, func(c dockerpkg.Container) bool { return !remove(c.ID) })
	if len(created) == 0 {
		return nil, 0, nil
	}
	// Their output goes before they do: the rollback removes the container and
	// its logs with it. Bounded, so it can never hold the rollback up.
	reportContainers(ctx, api, created, report, logFn)
	left, err = rollbackContainers(ctx, api, containerIDs(created), reason, logFn)
	return left, len(created), err
}

func containerIDs(containers []dockerpkg.Container) []string {
	ids := make([]string, len(containers))
	for i, c := range containers {
		ids[i] = c.ID
	}
	return ids
}

// scaleTarget returns the number of replicas to scale up to.
// First deploy (no existing containers) starts 1 replica; subsequent deploys double.
func scaleTarget(currentCount int) int {
	if currentCount == 0 {
		return 1
	}
	return currentCount * 2
}

// waitHealthy polls container health until healthy, unhealthy, or timeout.
func waitHealthy(ctx context.Context, cli dockerpkg.API, id string, timeoutMS int, logFn func(string)) error {
	short := id[:min(12, len(id))]
	deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	start := time.Now()
	lastProgress := time.Now()

	for {
		if time.Now().After(deadline) {
			// One more look so the failure carries the container as it stands now.
			cf := containerFailure(ctx, cli, id)
			return &FailError{Kind: db.FailureHealthTimeout, Container: cf, Err: fmt.Errorf("container %s did not become healthy within %ds", short, timeoutMS/1000)}
		}

		if time.Since(lastProgress) >= 10*time.Second {
			logFn(fmt.Sprintf("[rollout] Still waiting for %s... (%ds)", short, int(time.Since(start).Seconds())))
			lastProgress = time.Now()
		}

		detail, err := dockerpkg.InspectContainer(ctx, cli, id)
		if err != nil {
			return fmt.Errorf("container inspection failed: %w", err)
		}

		// A container that is gone cannot become healthy: fail at once with its exit
		// code instead of waiting out the timeout.
		if detail.State == "exited" || detail.State == "dead" {
			return &FailError{Kind: db.FailureExited, Container: containerFailureOf(detail), Err: fmt.Errorf("container %s exited with code %d before it became healthy", short, detail.ExitCode)}
		}

		// The daemon sets a health status when a container starts. One that is only created,
		// by this scale-up or by a second compose run beside it, says nothing about its
		// healthcheck yet.
		if detail.Health == "" && detail.State != "created" {
			return fail(db.FailureComposeInvalid, fmt.Errorf("container %s has no healthcheck — add a HEALTHCHECK to your service for zero-downtime deploys", short))
		}

		switch detail.Health {
		case "healthy":
			elapsed := time.Since(start).Seconds()
			logFn(fmt.Sprintf("[rollout] %s healthy after %.1fs", short, elapsed))
			return nil
		case "unhealthy":
			return &FailError{Kind: db.FailureUnhealthy, Container: containerFailureOf(detail), Err: fmt.Errorf("container %s became unhealthy", short)}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(healthPollInterval):
		}
	}
}

// containerFailureOf is detail as the failure of a job reports it. The exit code
// is only meaningful for a container that exited.
func containerFailureOf(detail dockerpkg.ContainerDetail) *db.ContainerFailure {
	cf := &db.ContainerFailure{ID: detail.ID, HealthOutput: truncateOutput(detail.HealthOutput)}
	if detail.State == "exited" || detail.State == "dead" {
		code := detail.ExitCode
		cf.ExitCode = &code
	}
	return cf
}

// containerFailure inspects id for a failure on a deadline: a healthcheck timeout
// has no inspect at hand, and a context that is done must not hide the container.
func containerFailure(ctx context.Context, api dockerpkg.API, id string) *db.ContainerFailure {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	detail, err := dockerpkg.InspectContainer(ctx, api, id)
	if err != nil {
		return &db.ContainerFailure{ID: id}
	}
	detail.ID = id
	return containerFailureOf(detail)
}

// maxHealthOutput keeps the health output a job stores to what a person reads.
const maxHealthOutput = 2000

func truncateOutput(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxHealthOutput {
		return s
	}
	return strings.ToValidUTF8(s[:maxHealthOutput], "") + "…"
}

// rollbackContainers stops and removes the given container IDs.
// The calls keep ctx's trace but not its end, so cleanup completes even if it is cancelled,
// but doesn't hang indefinitely: a stop gets as long as in a drain, a removal
// rollbackTimeout of its own. It returns the containers it could not remove and their errors.
func rollbackContainers(ctx context.Context, cli dockerpkg.API, ids []string, reason string, logFn func(string)) (left []string, err error) {
	logFn(fmt.Sprintf("[rollout] Rollback triggered: %s", reason))
	for _, id := range ids {
		short := id[:min(12, len(id))]
		logFn(fmt.Sprintf("[rollout] Rollback: stopping new container %s", short))
	}

	// Containers go in parallel, so the cleanup takes as long as the slowest one (Docker's
	// 10 s stop grace) and not that times the replica count: the shutdown waits a fixed time for it.
	stopTimeout := drainSlack + longestStopGrace(ctx, cli, ids)
	base := context.WithoutCancel(ctx)
	var wg sync.WaitGroup
	errs := make([]error, len(ids))
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sctx, cancelStop := context.WithTimeout(base, stopTimeout)
			defer cancelStop()
			if err := dockerpkg.StopContainer(sctx, cli, id); err != nil {
				logFn(fmt.Sprintf("[rollout] Rollback cleanup error: %s", err))
			}
			rctx, cancelRemove := context.WithTimeout(base, rollbackTimeout)
			defer cancelRemove()
			if err := dockerpkg.RemoveContainer(rctx, cli, id); err != nil {
				logFn(fmt.Sprintf("[rollout] Rollback cleanup error: %s", err))
				errs[i] = err
			}
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			left = append(left, ids[i])
		}
	}
	return left, errors.Join(errs...)
}

// pollNewContainers retries findNewContainers up to 10 times with 500ms delays
// to handle Docker API propagation delay after compose scale-up.
// Respects context cancellation to avoid blocking after SIGTERM.
func pollNewContainers(ctx context.Context, cli dockerpkg.API, project, service string, oldIDs map[string]struct{}, expectedNew int) ([]dockerpkg.Container, error) {
	found, err := findNewContainers(ctx, cli, project, service, oldIDs)
	if err != nil {
		return nil, err
	}
	if len(found) >= expectedNew {
		return found, nil
	}

	ticker := time.NewTicker(newContainerPollInterval)
	defer ticker.Stop()

	for attempt := 0; attempt < newContainerPollAttempts; attempt++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
			found, err = findNewContainers(ctx, cli, project, service, oldIDs)
			if err != nil {
				return nil, err
			}
			if len(found) >= expectedNew {
				return found, nil
			}
		}
	}

	return nil, fail(db.FailureComposeUpFailed, fmt.Errorf("scale-up produced only %d/%d new containers for service %s after %s", len(found), expectedNew, service, time.Duration(newContainerPollAttempts)*newContainerPollInterval))
}

func findNewContainers(ctx context.Context, cli dockerpkg.API, project, service string, oldIDs map[string]struct{}) ([]dockerpkg.Container, error) {
	all, err := dockerpkg.ListServiceContainers(ctx, cli, project, service)
	if err != nil {
		return nil, err
	}
	var result []dockerpkg.Container
	for _, c := range all {
		if _, isOld := oldIDs[c.ID]; !isOld {
			result = append(result, c)
		}
	}
	return result, nil
}

// The override file and its directory's prefix: ConfigFiles tells them from the app's own files.
const (
	overrideDirPrefix = "rollhook-override-"
	overrideFile      = "override.yml"
)

// writeOverride writes a Compose override that sets the image of service to imageTag into a new directory only the
// server's user can enter. It returns the directory, which the caller removes, and the file's path.
func writeOverride(service, imageTag string) (dir, path string, err error) {
	doc, err := yaml.Marshal(map[string]any{"services": map[string]any{service: map[string]string{"image": imageTag}}})
	if err != nil {
		return "", "", err
	}
	dir, err = os.MkdirTemp("", overrideDirPrefix+"*")
	if err != nil {
		return "", "", err
	}
	path = filepath.Join(dir, overrideFile)
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", "", err
	}
	return dir, path, nil
}
