package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jkrumm/rollhook/internal/accesstoken"
	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/deploytoken"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	jobspkg "github.com/jkrumm/rollhook/internal/jobs"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
	"github.com/jkrumm/rollhook/internal/state"
)

type DeployInput struct {
	Async bool `query:"async" doc:"Return immediately with status=queued instead of blocking until completion"`
	Body  struct {
		ImageTag string `json:"image_tag" required:"true" doc:"Full Docker image reference to deploy (e.g. registry.example.com/app:sha256)"`
		Project  string `json:"project,omitempty" doc:"Compose project (com.docker.compose.project) of the service to deploy. Only needed when the image runs in more than one Compose service."`
		Service  string `json:"service,omitempty" doc:"Compose service (com.docker.compose.service) to deploy. Only needed when the image runs in more than one Compose service."`
	}
}

type DeployOutput struct {
	Status int
	Body   struct {
		JobID  string  `json:"job_id" doc:"Unique job identifier (UUID)"`
		App    string  `json:"app" doc:"App name derived from image_tag (last path segment before the colon)"`
		Status string  `json:"status" doc:"Job status: queued, running, success, or failed"`
		Error  *string `json:"error,omitempty" doc:"Error message present only when status is failed"`
	}
}

// checkOIDCLabels validates OIDC claims against service labels.
// Returns an error if the repository or ref is not allowed.
// PR refs (refs/pull/*) are hard-denied before this function is called.
func checkOIDCLabels(claims oidcpkg.Claims, labels map[string]string) error {
	allowedRepos := labels["rollhook.allowed_repos"]
	if allowedRepos == "" {
		return fmt.Errorf("service has no rollhook.allowed_repos label — OIDC deploys are denied by default")
	}
	repoAllowed := false
	for _, r := range strings.Split(allowedRepos, ",") {
		if strings.TrimSpace(r) == claims.Repository {
			repoAllowed = true
			break
		}
	}
	if !repoAllowed {
		return fmt.Errorf("repository %q is not in rollhook.allowed_repos", claims.Repository)
	}

	allowedRefs := labels["rollhook.allowed_refs"]
	if allowedRefs == "" {
		// Default fail-secure: only main and master
		if claims.Ref != "refs/heads/main" && claims.Ref != "refs/heads/master" {
			return fmt.Errorf("ref %q not allowed (default: refs/heads/main, refs/heads/master)", claims.Ref)
		}
		return nil
	}
	for _, ref := range strings.Split(allowedRefs, ",") {
		if strings.TrimSpace(ref) == claims.Ref {
			return nil
		}
	}
	return fmt.Errorf("ref %q is not in rollhook.allowed_refs", claims.Ref)
}

func RegisterDeploy(humaAPI huma.API, exec *jobspkg.Executor, store *db.Store, cli dockerpkg.API, syncTimeout time.Duration) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "post-deploy",
		Method:      http.MethodPost,
		Path:        "/deploy",
		Summary:     "Trigger a rolling deployment",
		Description: "Enqueues a zero-downtime rolling deploy for the service matching image_tag. If the image matches more than one repository or Compose service and project and service do not select one, the job fails and its error names the candidates; it never picks one. By default blocks until the job reaches a terminal state and returns the result. Pass ?async=true to return immediately with status=queued. The app name is derived from the last path segment of image_tag before the colon (e.g. ghcr.io/org/my-api:sha → my-api). Returns 500 with an error field if the deploy fails. Accepts the static ROLLHOOK_SECRET, an operate access token or a deploy token from POST /auth/token; an operate token deploys only an image that is already on the host (409 otherwise) and never pulls it; a deploy token is only valid when the image_tag repository (registry host + path, tag/digest stripped) equals the repository the token was issued for, and only for that service.",
		Tags:        []string{"Deploy"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, input *DeployInput) (*DeployOutput, error) {
		if input.Body.ImageTag == "" {
			return nil, huma.NewError(http.StatusBadRequest, "image_tag is required")
		}

		job := jobspkg.NewJob(input.Body.ImageTag)
		job.TargetProject, job.TargetService = strings.TrimSpace(input.Body.Project), strings.TrimSpace(input.Body.Service)

		// Operate-token callers deploy what is on the host and nothing else: the image
		// must already be there, and the job does not pull, so a registry cannot
		// substitute other content under the tag.
		if claims, ok := accesstoken.ClaimsFromContext(ctx); ok && claims.Scope == accesstoken.Operate {
			if _, err := cli.InspectImage(ctx, input.Body.ImageTag); err != nil {
				if errors.Is(err, dockerpkg.ErrNotFound) {
					return nil, huma.NewError(http.StatusConflict, fmt.Sprintf("image %s is not on the host: an operate token deploys only an image that is already there", input.Body.ImageTag))
				}
				return nil, discoverError(cli, err)
			}
			job.SkipPull = true
		}

		// Deploy-token callers (minted by POST /auth/token) may only deploy the
		// exact image repository — registry host included — to the service the
		// token was issued for.
		if scope, scoped := deploytoken.ScopeFromContext(ctx); scoped {
			if repo := steps.ExtractImageName(input.Body.ImageTag); repo != scope.Repo {
				return nil, huma.NewError(http.StatusForbidden, fmt.Sprintf("deploy token is scoped to repository %q, not %q", scope.Repo, repo))
			}
			if (job.TargetProject != "" && job.TargetProject != scope.Project) || (job.TargetService != "" && job.TargetService != scope.Service) {
				return nil, huma.NewError(http.StatusForbidden, fmt.Sprintf("deploy token is scoped to service %s/%s", scope.Project, scope.Service))
			}
			// The executor re-discovers at run time; pin it to the token's service.
			job.TargetProject, job.TargetService = scope.Project, scope.Service
			disc, err := steps.Discover(ctx, cli, input.Body.ImageTag, steps.Target{Project: scope.Project, Service: scope.Service})
			if err != nil {
				return nil, discoverError(cli, err)
			}
			if disc.Image != scope.Repo || disc.Project != scope.Project || disc.Service != scope.Service {
				return nil, huma.NewError(http.StatusForbidden, "image_tag resolves to a different service than the deploy token was issued for")
			}
		}

		if err := exec.Submit(job); err != nil {
			if errors.Is(err, jobspkg.ErrQueueDrained) {
				return nil, huma.ErrorWithHeaders(
					huma.NewError(http.StatusServiceUnavailable, "server is shutting down, try again shortly"),
					http.Header{"Retry-After": {state.RetryAfterSeconds}},
				)
			}
			if errors.Is(err, jobspkg.ErrQueueFull) {
				return nil, huma.NewError(http.StatusServiceUnavailable, "server busy, try again later")
			}
			return nil, huma.NewError(http.StatusInternalServerError, err.Error())
		}

		out := &DeployOutput{}
		out.Status = http.StatusOK
		out.Body.JobID = job.ID
		out.Body.App = job.App

		if input.Async {
			out.Body.Status = string(job.Status) // "queued"
			return out, nil
		}

		// Synchronous mode: poll DB until the job reaches a terminal state.
		// Timeout = Config.SyncTimeout: ROLLHOOK_HEALTH_TIMEOUT_MS + 5 min for image pull + queue wait.
		// Defaults to 10 minutes — well within Traefik's read timeout and long
		// enough for most deploys. Set ROLLHOOK_SYNC_TIMEOUT_MIN to override.
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		deadline := time.After(syncTimeout)

		for {
			select {
			case <-ctx.Done():
				return nil, huma.NewError(http.StatusServiceUnavailable, "request cancelled")
			case <-deadline:
				return nil, huma.NewError(http.StatusInternalServerError, "deploy timed out")
			case <-ticker.C:
				completed, err := store.Get(job.ID)
				if err != nil || completed == nil {
					continue
				}
				if completed.Status == db.StatusSuccess || completed.Status == db.StatusFailed {
					out.Body.Status = string(completed.Status)
					out.Body.Error = completed.Error
					if completed.Status == db.StatusFailed {
						out.Status = http.StatusInternalServerError
					}
					return out, nil
				}
			}
		}
	})
}
