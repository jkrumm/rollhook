package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	jobspkg "github.com/jkrumm/rollhook/internal/jobs"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
	"github.com/jkrumm/rollhook/internal/state"
	"github.com/jkrumm/rollhook/internal/token"
)

type DeployInput struct {
	Async  bool `query:"async" doc:"Return immediately with status=queued instead of blocking until completion"`
	DryRun bool `query:"dry_run" doc:"Check the deploy without running it: discover the service, validate its compose file and look for the image, and return the problems found. No job is created."`
	Body   struct {
		ImageTag string `json:"image_tag" required:"true" doc:"Full Docker image reference to deploy (e.g. registry.example.com/app:sha256)"`
		Project  string `json:"project,omitempty" doc:"Compose project (com.docker.compose.project) of the service to deploy. Only needed when the image runs in more than one Compose service."`
		Service  string `json:"service,omitempty" doc:"Compose service (com.docker.compose.service) to deploy. Only needed when the image runs in more than one Compose service."`
		// Commit is stored with the job as sent, within CommitInput's limits.
		Commit *CommitInput `json:"commit,omitempty" doc:"Commit the image was built from, shown with the job. Every field is optional; a value outside its limit is cut or left out and never fails the deploy"`
	}
}

// DeployCheckInput is the body of POST /deploy/check: the same image and optional target as POST /deploy.
type DeployCheckInput struct {
	Body struct {
		ImageTag string `json:"image_tag" required:"true" doc:"Full Docker image reference the deploy would roll out (e.g. registry.example.com/app:sha256)"`
		Project  string `json:"project,omitempty" doc:"Compose project (com.docker.compose.project) of the service. Only needed when the image runs in more than one Compose service."`
		Service  string `json:"service,omitempty" doc:"Compose service (com.docker.compose.service). Only needed when the image runs in more than one Compose service."`
	}
}

type DeployOutput struct {
	Status int
	Body   struct {
		JobID  string  `json:"job_id,omitzero" doc:"Unique job identifier (UUID); absent on a dry run"`
		App    string  `json:"app,omitzero" doc:"App name derived from image_tag (last path segment before the colon); absent on a dry run"`
		Status string  `json:"status,omitzero" doc:"Job status: queued, running, success, or failed; absent on a dry run"`
		Error  *string `json:"error,omitempty" doc:"Error message present only when status is failed"`

		// Dry run (?dry_run=true) only.
		OK          *bool                  `json:"ok,omitempty" doc:"Dry run only: true when the deploy would start, false when problems stand in the way"`
		Service     string                 `json:"service,omitzero" doc:"Dry run only: the Compose service the deploy would roll out"`
		ComposePath string                 `json:"compose_path,omitzero" doc:"Dry run only: the compose file of that service"`
		Current     string                 `json:"current,omitzero" doc:"Dry run only: the tag the service runs now; empty when it runs a digest"`
		Next        string                 `json:"next,omitzero" doc:"Dry run only: the tag the deploy would roll out"`
		Problems    []composecheck.Problem `json:"problems,omitzero" doc:"Dry run only: what stands in the way, empty when ok"`
	}
}

// checkOIDCLabels validates OIDC claims against service labels.
// Returns an error if the repository or ref is not allowed.
// PR refs (refs/pull/*) are hard-denied before this function is called.
func checkOIDCLabels(claims oidcpkg.Claims, labels map[string]string) error {
	allowedRepos := labels[labelAllowedRepo]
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

// RegisterDeployCheck serves POST /deploy/check: the dry run of POST /deploy under a read token. It creates no
// job and changes nothing, so the weakest scope may call it. A deploy token is refused (it is not in
// deployOperations); an access token is held to the image check an operate deploy would face.
func RegisterDeployCheck(humaAPI huma.API, cli dockerpkg.API, appsDir string) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "post-deploy-check",
		Method:      http.MethodPost,
		Path:        "/deploy/check",
		Summary:     "Check a deployment without running it",
		Description: "Runs discover, validate and the image check of POST /deploy without creating a job or touching a container, and returns {ok, service, compose_path, current, next, problems}. ok is false when problems stand in the way. Accepts an access token of any scope, which is told when the image is not on the host, because an operate token deploys only an image that is already there.",
		Tags:        []string{"Deploy"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, input *DeployCheckInput) (*DeployOutput, error) {
		if input.Body.ImageTag == "" {
			return nil, huma.NewError(http.StatusBadRequest, "image_tag is required")
		}
		job := jobspkg.NewJob(input.Body.ImageTag)
		job.TargetProject, job.TargetService = strings.TrimSpace(input.Body.Project), strings.TrimSpace(input.Body.Service)
		var imageProblem *composecheck.Problem
		if claims, ok := token.AccessFromContext(ctx); ok {
			hint := "push the image to RollHook first, then an operate token deploys it"
			if claims.Scope.Includes(token.Operate) {
				hint = "push the image to RollHook first, or docker pull it on the server"
			}
			p, err := imageOnHostProblem(ctx, cli, input.Body.ImageTag, hint)
			if err != nil {
				return nil, err
			}
			imageProblem = p
		}
		return dryRunDeploy(ctx, cli, appsDir, job, imageProblem)
	})
}

// imageOnHostProblem is the problem an access token meets when the image is not on the host: nil when it is.
func imageOnHostProblem(ctx context.Context, cli dockerpkg.API, imageTag, hint string) (*composecheck.Problem, error) {
	if _, err := cli.InspectImage(ctx, imageTag); err != nil {
		if !errors.Is(err, dockerpkg.ErrNotFound) {
			return nil, discoverError(cli, err)
		}
		return &composecheck.Problem{Kind: problemImageNotOnHost, Message: imageNotOnHostMessage(imageTag), Hint: hint}, nil
	}
	return nil, nil
}

func imageNotOnHostMessage(imageTag string) string {
	return fmt.Sprintf("image %s is not on the host: an operate token deploys only an image that is already there", imageTag)
}

// RegisterDeploy serves POST /deploy. appsDir is ROLLHOOK_APPS_DIR: where an app with no container at all is found.
func RegisterDeploy(humaAPI huma.API, exec *jobspkg.Executor, store *db.Store, cli dockerpkg.API, syncTimeout time.Duration, appsDir string) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "post-deploy",
		Method:      http.MethodPost,
		Path:        "/deploy",
		Summary:     "Trigger a rolling deployment",
		Description: "With ?dry_run=true it runs discover, validate and the image check without creating a job and returns {ok, service, compose_path, current, next, problems}. Otherwise enqueues a zero-downtime rolling deploy for the service matching image_tag: the running one, else the newest stopped one, else the one declared in a compose file under ROLLHOOK_APPS_DIR, which the first rollout starts as a single replica (removed again when it does not become healthy). If the image matches more than one repository or Compose service and project and service do not select one, the job fails and its error names the candidates; it never picks one. By default blocks until the job reaches a terminal state and returns the result. Pass ?async=true to return immediately with status=queued. The app name is derived from the last path segment of image_tag before the colon (e.g. ghcr.io/org/my-api:sha → my-api). Returns 500 with an error field if the deploy fails. Requires an operate or push access token or a deploy token from POST /auth/token; an operate or push token deploys only an image that is already on the host (409 otherwise) and never pulls it; a deploy token is only valid when the image_tag repository (registry host + path, tag/digest stripped) equals the repository the token was issued for, and only for that service.",
		Tags:        []string{"Deploy"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, input *DeployInput) (*DeployOutput, error) {
		if input.Body.ImageTag == "" {
			return nil, huma.NewError(http.StatusBadRequest, "image_tag is required")
		}

		job := jobspkg.NewJob(input.Body.ImageTag)
		job.TargetProject, job.TargetService = strings.TrimSpace(input.Body.Project), strings.TrimSpace(input.Body.Service)
		job.Commit = input.Body.Commit.commit()

		// Operate- and push-token callers deploy what is on the host and nothing else: the image
		// must already be there, and the job does not pull, so a registry cannot
		// substitute other content under the tag.
		var imageProblem *composecheck.Problem
		if claims, ok := token.AccessFromContext(ctx); ok && claims.Scope.Includes(token.Operate) {
			p, err := imageOnHostProblem(ctx, cli, input.Body.ImageTag, "push the image to RollHook first, or docker pull it on the server")
			if err != nil {
				return nil, err
			}
			if p != nil && !input.DryRun {
				return nil, huma.NewError(http.StatusConflict, p.Message)
			}
			imageProblem = p
			job.SkipPull = true
		}

		// Deploy-token callers (minted by POST /auth/token) may only deploy the
		// exact image repository — registry host included — to the service the
		// token was issued for.
		if scope, scoped := token.DeployFromContext(ctx); scoped {
			if repo := dockerpkg.RepoFromRef(input.Body.ImageTag); repo != scope.Repo {
				return nil, huma.NewError(http.StatusForbidden, fmt.Sprintf("deploy token is scoped to repository %q, not %q", scope.Repo, repo))
			}
			if (job.TargetProject != "" && job.TargetProject != scope.Project) || (job.TargetService != "" && job.TargetService != scope.Service) {
				return nil, huma.NewError(http.StatusForbidden, fmt.Sprintf("deploy token is scoped to service %s/%s", scope.Project, scope.Service))
			}
			// The executor re-discovers at run time; pin it to the token's service.
			job.TargetProject, job.TargetService = scope.Project, scope.Service
			disc, err := steps.Discover(ctx, cli, input.Body.ImageTag, steps.Target{Project: scope.Project, Service: scope.Service}, appsDir)
			if err != nil {
				return nil, discoverError(cli, err)
			}
			if disc.Image != scope.Repo || disc.Project != scope.Project || disc.Service != scope.Service {
				return nil, huma.NewError(http.StatusForbidden, "image_tag resolves to a different service than the deploy token was issued for")
			}
			// Known before the job runs, so a queued job already shows as the service's last one.
			job.ComposePath, job.Service, job.Project = &disc.ComposePath, &disc.Service, &disc.Project
		}

		if input.DryRun {
			return dryRunDeploy(ctx, cli, appsDir, job, imageProblem)
		}

		if err := exec.Submit(ctx, job); err != nil {
			return nil, submitError(err)
		}

		out := &DeployOutput{}
		out.Status = http.StatusOK
		out.Body.JobID = job.ID
		out.Body.App = job.App

		if input.Async {
			out.Body.Status = string(job.Status) // "queued"
			return out, nil
		}

		// Synchronous mode: wait for the terminal state.
		completed, err := awaitJob(ctx, store, exec.Logs(), job.ID, syncTimeout)
		if err != nil {
			return nil, err
		}
		out.Body.Status = string(completed.Status)
		out.Body.Error = completed.Error
		if completed.Status == db.StatusFailed {
			out.Status = http.StatusInternalServerError
		}
		return out, nil
	})
}

// submitError is the response for a job the executor did not take.
func submitError(err error) error {
	switch {
	case errors.Is(err, jobspkg.ErrQueueDrained):
		return huma.ErrorWithHeaders(
			huma.NewError(http.StatusServiceUnavailable, "server is shutting down, try again shortly"),
			http.Header{"Retry-After": {state.RetryAfterSeconds}},
		)
	case errors.Is(err, jobspkg.ErrQueueFull):
		return huma.NewError(http.StatusServiceUnavailable, "server busy, try again later")
	}
	return huma.NewError(http.StatusInternalServerError, err.Error())
}

// awaitSafetyTick is how often awaitJob reads the job without a wake from the feed: a backstop, not the pace.
const awaitSafetyTick = 5 * time.Second

// awaitJob returns the job once it reaches a terminal state. It waits for the feed to say the job
// wrote or finished, and reads the store after each wake and after each safety tick. The timeout is
// Config.SyncTimeout: ROLLHOOK_HEALTH_TIMEOUT_MS + 5 min for image pull + queue
// wait, 10 minutes by default — well within Traefik's read timeout and long
// enough for most deploys.
func awaitJob(ctx context.Context, store *db.Store, feed LogFeed, id string, timeout time.Duration) (*db.Job, error) {
	// Subscribed before the first read, so a finish after that read wakes the loop.
	wake, unsubscribe := feed.Subscribe(id)
	defer unsubscribe()
	safety := time.NewTicker(awaitSafetyTick)
	defer safety.Stop()
	deadline := time.After(timeout)
	for {
		if completed, err := store.Get(id); err == nil && completed != nil && isTerminal(completed.Status) {
			return completed, nil
		}
		select {
		case <-ctx.Done():
			return nil, huma.NewError(http.StatusServiceUnavailable, "request cancelled")
		case <-deadline:
			return nil, huma.NewError(http.StatusInternalServerError, fmt.Sprintf("deploy timed out: job %s has not finished — GET /jobs/%s says how it ends", id, id))
		case <-wake:
		case <-safety.C:
		}
	}
}

const (
	problemImageNotOnHost = "image_not_on_host"
	problemDiscover       = "discover"
)

// dryRunDeploy runs what a deploy would run before it touches anything —
// discover, validate, the image check — and reports every problem it finds. It
// creates no job. imageProblem is the image check an operate token already failed.
func dryRunDeploy(ctx context.Context, cli dockerpkg.API, appsDir string, job db.Job, imageProblem *composecheck.Problem) (*DeployOutput, error) {
	out := &DeployOutput{}
	out.Status = http.StatusOK
	problems := []composecheck.Problem{}
	out.Body.Next = dockerpkg.TagFromRef(job.ImageTag)

	disc, err := steps.Discover(ctx, cli, job.ImageTag, steps.Target{Project: job.TargetProject, Service: job.TargetService}, appsDir)
	switch {
	case errors.Is(err, steps.ErrServiceNotFound):
		problems = append(problems, composecheck.Problem{Kind: problemDiscover, Message: err.Error(), Hint: "declare the service in a compose file under ROLLHOOK_APPS_DIR, so the first deploy starts it"})
	case errors.Is(err, steps.ErrAmbiguousImage):
		problems = append(problems, composecheck.Problem{Kind: problemDiscover, Message: err.Error(), Hint: "pass project and service to select one"})
	case err != nil:
		return nil, discoverError(cli, err)
	default:
		out.Body.Service, out.Body.ComposePath = disc.Service, disc.ComposePath
		if disc.Running { // a service found in a file or as a stopped container runs nothing, so it has no current tag
			out.Body.Current = runningTag(ctx, cli, disc.ImageRef)
		}
		problems = append(problems, composecheck.CheckService(disc.Stack(), disc.Service, job.ImageTag)...)
	}
	if imageProblem != nil {
		problems = append(problems, *imageProblem)
	}

	ok := len(problems) == 0
	out.Body.OK = &ok
	out.Body.Problems = problems
	return out, nil
}

// runningTag is the tag of the image a container was created from, found through
// the tags of the image itself when the container was created from an ID.
func runningTag(ctx context.Context, cli dockerpkg.API, ref string) string {
	if dockerpkg.IsImageID(ref) {
		image, err := cli.InspectImage(ctx, ref)
		if err != nil || len(image.RepoTags) == 0 {
			return ""
		}
		ref = image.RepoTags[0]
	}
	return dockerpkg.TagFromRef(ref)
}
