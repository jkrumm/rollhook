package jobs

import (
	"context"
	"errors"
	"fmt"

	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// classify is the one mapping from what a step returned to the failure a job
// stores: the kind a caller branches on, the message (the error text, unchanged)
// and one sentence naming the fix. ctx is the job's context: a job whose context
// ended was cut off, whatever error that surfaced as.
func classify(ctx context.Context, jobID string, err error) *db.Failure {
	f := &db.Failure{Kind: kindOf(ctx, err), Message: err.Error()}
	var fe *steps.FailError
	if errors.As(err, &fe) {
		f.Container = fe.Container
	}
	f.Hint = hintFor(f.Kind, jobID)
	return f
}

func kindOf(ctx context.Context, err error) db.FailureKind {
	var fe *steps.FailError
	switch {
	case errors.Is(err, dockerpkg.ErrDaemonUnreachable):
		return db.FailureDockerUnreachable
	case ctx.Err() != nil, errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return db.FailureInterrupted
	case errors.Is(err, steps.ErrServiceNotFound):
		return db.FailureServiceNotFound
	case errors.Is(err, steps.ErrAmbiguousImage):
		return db.FailureServiceAmbiguous
	case errors.As(err, &fe):
		return fe.Kind
	}
	return db.FailureInternal
}

// hintFor is the one sentence that names the fix for kind. Kinds with a container
// log point at it by job.
func hintFor(kind db.FailureKind, jobID string) string {
	switch kind {
	case db.FailureServiceNotFound:
		return "Start the service once with docker compose up -d so RollHook finds its running container, then deploy again."
	case db.FailureServiceAmbiguous:
		return "The image runs in more than one Compose service: name the one to deploy with the project and service of the deploy."
	case db.FailureComposeInvalid:
		return "Fix the compose file or the service as the message says: a rolling deploy needs a healthcheck, no ports, no container_name and an image that uses IMAGE_TAG."
	case db.FailureImageMissing:
		return "Push the image to RollHook with docker push first, then deploy it."
	case db.FailurePullFailed:
		return "Check that the image and tag exist in the registry and that the Docker host is logged in to it (docker login)."
	case db.FailureComposeUpFailed:
		return "Read the [rollout] lines of the job log for what docker compose printed, and fix the compose file or the host."
	case db.FailureUnhealthy:
		return fmt.Sprintf("The new container started but its healthcheck failed: read its own output with rollhook logs %s --container (a deploy token cannot: use a read or operate token) and fix the app or its healthcheck.", jobID)
	case db.FailureHealthTimeout:
		return fmt.Sprintf("The new container was not healthy in time: read its own output with rollhook logs %s --container (a deploy token cannot: use a read or operate token), or raise ROLLHOOK_HEALTH_TIMEOUT_MS if the app needs longer to start.", jobID)
	case db.FailureExited:
		return fmt.Sprintf("The new container exited before it became healthy: read its exit code and output with rollhook logs %s --container (a deploy token cannot: use a read or operate token).", jobID)
	case db.FailureDockerUnreachable:
		return "RollHook cannot reach the Docker daemon: check DOCKER_HOST and the Docker socket (or socket proxy) of the RollHook container."
	case db.FailureInterrupted:
		return "The job was cut off by a shutdown or restart: deploy again."
	}
	return fmt.Sprintf("This is a fault of RollHook, not of the app: report the error with the job log (rollhook logs %s).", jobID)
}
