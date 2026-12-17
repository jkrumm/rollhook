package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	jobspkg "github.com/jkrumm/rollhook/internal/jobs"
)

type RollbackInput struct {
	Async bool `query:"async" doc:"Return immediately with status=queued instead of blocking until completion"`
	Body  struct {
		Service string `json:"service" required:"true" doc:"Compose service (com.docker.compose.service) to roll back, as GET /services lists it"`
		Project string `json:"project,omitempty" doc:"Compose project (com.docker.compose.project) of the service. Only needed when more than one project has a service of that name."`
		To      string `json:"to,omitempty" doc:"Tag to return to, one of the service's rollback_to. Defaults to the newest one."`
	}
}

type RollbackOutput struct {
	Status int
	Body   struct {
		JobID    string  `json:"job_id" doc:"Unique job identifier (UUID)"`
		App      string  `json:"app" doc:"App name derived from the image"`
		ImageTag string  `json:"image_tag" doc:"Full image reference the rollback deploys"`
		Status   string  `json:"status" doc:"Job status: queued, running, success, or failed"`
		Error    *string `json:"error,omitempty" doc:"Error message present only when status is failed"`
	}
}

// RegisterRollback registers POST /rollback.
func RegisterRollback(humaAPI huma.API, exec *jobspkg.Executor, store *db.Store, cli dockerpkg.API, syncTimeout time.Duration) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "post-rollback",
		Method:      http.MethodPost,
		Path:        "/rollback",
		Summary:     "Roll a service back to an earlier version",
		Description: "Deploys an earlier version of a service that is still on the Docker host: a normal deploy job of that image with trigger rollback, rolled out and health-checked like any other, never pulled. `to` is one of the service's rollback_to tags from GET /services; without it the newest one. By default blocks until the job reaches a terminal state; pass ?async=true to return at once with status=queued. 404 when no deployable service has that name, 409 when the image is not on the host (the answer lists the tags that are) or the service name is ambiguous. Returns 500 with an error field if the rollout fails. Accepts the static ROLLHOOK_SECRET or an operate access token.",
		Tags:        []string{"Deploy"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, input *RollbackInput) (*RollbackOutput, error) {
		name := strings.TrimSpace(input.Body.Service)
		if name == "" {
			return nil, huma.NewError(http.StatusBadRequest, "service is required")
		}
		project := strings.TrimSpace(input.Body.Project)

		// No apps dir: a service with no container has nothing to roll back to.
		services, err := listServices(ctx, cli, store, "")
		if err != nil {
			if errors.Is(err, dockerpkg.ErrDaemonUnreachable) {
				slog.Error("docker daemon unreachable during rollback", "docker_host", cli.DaemonHost(), "error", err)
				return nil, huma.NewError(http.StatusServiceUnavailable, "RollHook cannot reach the Docker daemon at "+cli.DaemonHost())
			}
			return nil, huma.NewError(http.StatusInternalServerError, "listing services failed: "+err.Error())
		}
		var matches []Service
		for _, svc := range services {
			if svc.Service == name && (project == "" || svc.Project == project) {
				matches = append(matches, svc)
			}
		}
		switch {
		case len(matches) == 0 && project != "":
			return nil, huma.NewError(http.StatusNotFound, fmt.Sprintf("no deployable service %q in project %q: GET /services lists them", name, project))
		case len(matches) == 0:
			return nil, huma.NewError(http.StatusNotFound, fmt.Sprintf("no deployable service %q: GET /services lists them", name))
		case len(matches) > 1:
			projects := make([]string, len(matches))
			for i, m := range matches {
				projects[i] = m.Project
			}
			return nil, huma.NewError(http.StatusConflict, fmt.Sprintf("service %q exists in projects %s — pass project to select one", name, strings.Join(projects, ", ")))
		}
		svc := matches[0]

		tag := strings.TrimSpace(input.Body.To)
		if tag == "" {
			if len(svc.RollbackTo) == 0 {
				return nil, huma.NewError(http.StatusConflict, fmt.Sprintf("no earlier version of %s/%s is on the host to roll back to", svc.Project, svc.Service))
			}
			tag = svc.RollbackTo[0]
		}
		if tag == svc.Version {
			return nil, huma.NewError(http.StatusConflict, fmt.Sprintf("%s/%s already runs %s", svc.Project, svc.Service, tag))
		}
		if !slices.Contains(svc.RollbackTo, tag) {
			available := "none"
			if len(svc.RollbackTo) > 0 {
				available = strings.Join(svc.RollbackTo, ", ")
			}
			return nil, huma.NewError(http.StatusConflict, fmt.Sprintf("%s:%s is not on the host as an earlier successful deploy of %s/%s; available to roll back to: %s", svc.Image, tag, svc.Project, svc.Service, available))
		}

		job := jobspkg.NewJob(svc.Image + ":" + tag)
		job.Trigger = db.TriggerRollback
		job.TargetProject, job.TargetService = svc.Project, svc.Service
		// The image is on the host, and a pull would fetch whatever the registry serves under the tag today.
		job.SkipPull = true
		if err := exec.Submit(ctx, job); err != nil {
			if errors.Is(err, jobspkg.ErrQueueFull) || errors.Is(err, jobspkg.ErrQueueDrained) {
				return nil, huma.NewError(http.StatusServiceUnavailable, "server busy, try again later")
			}
			return nil, huma.NewError(http.StatusInternalServerError, err.Error())
		}

		out := &RollbackOutput{}
		out.Status = http.StatusOK
		out.Body.JobID, out.Body.App, out.Body.ImageTag = job.ID, job.App, job.ImageTag
		if input.Async {
			out.Body.Status = string(job.Status)
			return out, nil
		}
		completed, err := awaitJob(ctx, store, job.ID, syncTimeout)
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
