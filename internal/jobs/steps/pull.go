package steps

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/docker/docker/client"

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

// Pull pulls imageTag, logging high-signal events via logFn. A transient
// transfer failure is retried after each of pullRetryDelays.
// secret is the ROLLHOOK_SECRET used to authenticate against localhost registries.
func Pull(ctx context.Context, cli *client.Client, imageTag, secret string, logFn func(string)) error {
	logFn(fmt.Sprintf("[pull] Pulling %s", imageTag))
	return retryTransientPull(ctx, pullRetryDelays, logFn, func() error {
		return dockerpkg.PullImage(ctx, cli, imageTag, func(line string) {
			logFn(fmt.Sprintf("[pull] %s", line))
		}, secret)
	})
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

func isTransientPullError(err error) bool {
	msg := err.Error()
	for _, part := range transientPullErrors {
		if strings.Contains(msg, part) {
			return true
		}
	}
	return false
}
