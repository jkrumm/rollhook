package steps

import (
	"context"

	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
)

// Prune delegates to dockerpkg.PruneImages. Best-effort: if ctx is already
// cancelled (e.g. SIGTERM arrived during rollout), it skips quietly rather
// than logging a scary error for work that was never attempted.
func Prune(ctx context.Context, api dockerpkg.API, imageTag string, keep int, targets, successful []string, logFn func(string)) error {
	select {
	case <-ctx.Done():
		return nil
	default:
	}
	return dockerpkg.PruneImages(ctx, api, imageTag, keep, targets, successful, logFn)
}
