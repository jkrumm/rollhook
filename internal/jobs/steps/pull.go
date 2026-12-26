package steps

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
)

// pullRetryDelays are the waits before each further attempt after a transient
// pull failure. Layers already downloaded stay on the daemon, so a retry only
// fetches what is missing.
var pullRetryDelays = []time.Duration{5 * time.Second, 20 * time.Second}

// transientPullErrors are the parts of a daemon pull error that mean the
// transfer failed, not that the image or the credentials are wrong.
var transientPullErrors = []string{
	"timeout awaiting response headers",
	"TLS handshake timeout",
	"i/o timeout",
	"connection reset by peer",
	"unexpected EOF",
	"502 Bad Gateway",
	"503 Service Unavailable",
	"504 Gateway Timeout",
}

// Pull makes imageTag available on the Docker host, logging high-signal events
// via logFn.
//
// An image named under RollHook's own host is never pulled: RollHook serves
// pushes only, so a push put the image into Docker, and it is either there or it
// must be pushed first. Any other image is pulled, a transient transfer failure
// retried after each of pullRetryDelays.
func Pull(ctx context.Context, api dockerpkg.API, imageTag string, logFn func(string)) error {
	if dockerpkg.IsOwnRegistry(imageTag) {
		return ensureOnHost(ctx, api, imageTag, logFn)
	}
	logFn(fmt.Sprintf("[pull] Pulling %s", imageTag))
	err := retryTransientPull(ctx, pullRetryDelays, logFn, func() error {
		return dockerpkg.PullImage(ctx, api, imageTag, func(line string) {
			logFn(fmt.Sprintf("[pull] %s", line))
		})
	})
	if err != nil {
		return fail(db.FailurePullFailed, err)
	}
	return nil
}

func ensureOnHost(ctx context.Context, api dockerpkg.API, imageTag string, logFn func(string)) error {
	if _, err := api.InspectImage(ctx, imageTag); err != nil {
		if errors.Is(err, dockerpkg.ErrNotFound) {
			return fail(db.FailureImageMissing, fmt.Errorf("image %s is not on this host; push it first", imageTag))
		}
		return fmt.Errorf("inspecting image %s: %w", imageTag, err)
	}
	logFn(fmt.Sprintf("[image] %s is on this host", imageTag))
	return nil
}

// retryTransientPull runs pull, and again after each delay while it keeps
// failing transiently. It returns the last pull error.
func retryTransientPull(ctx context.Context, delays []time.Duration, logFn func(string), pull func() error) error {
	err := pull()
	for _, delay := range delays {
		if err == nil || !isTransientPullError(err) {
			return err
		}
		logFn(fmt.Sprintf("[pull] Transient failure, retrying in %s: %s", delay, err))
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		err = pull()
	}
	return err
}

// IsTransientPull reports whether a pull failed in transit (a timeout, a reset, a gateway error) and not on the
// image itself: a deploy that pulls again can succeed.
func IsTransientPull(err error) bool { return isTransientPullError(err) }

func isTransientPullError(err error) bool {
	msg := err.Error()
	for _, part := range transientPullErrors {
		if strings.Contains(msg, part) {
			return true
		}
	}
	return false
}
