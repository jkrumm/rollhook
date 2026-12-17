package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

const (
	labelProject     = "com.docker.compose.project"
	labelService     = "com.docker.compose.service"
	labelConfigFiles = "com.docker.compose.project.config_files"
	labelAllowedRepo = steps.LabelAllowedRepos

	// serviceJobHistory bounds the jobs read per service for last_job and rollback_to.
	serviceJobHistory = 100
)

// Service states. A service with several replicas reports the worst: unhealthy, then starting, then running.
const (
	stateRunning   = "running"
	stateStarting  = "starting"
	stateUnhealthy = "unhealthy"
	stateStopped   = "stopped"
	// stateNotDeployed is a service declared in a compose file under ROLLHOOK_APPS_DIR with no container yet.
	stateNotDeployed = "not_deployed"
)

// Replica is one container of a service that can serve or is about to.
type Replica struct {
	ID        string     `json:"id" doc:"Short container ID (12 characters)"`
	Health    string     `json:"health" enum:"healthy,unhealthy,starting,none" doc:"HEALTHCHECK status; none when the container defines no healthcheck"`
	StartedAt *time.Time `json:"started_at,omitempty" doc:"When the container last started"`
}

// ServiceJob is the newest deploy job of a service.
type ServiceJob struct {
	ID         string     `json:"id" doc:"Job UUID, as GET /jobs/{id} takes it"`
	Status     string     `json:"status" enum:"queued,running,success,failed"`
	ImageTag   string     `json:"image_tag" doc:"Full image reference the job deployed"`
	FinishedAt *time.Time `json:"finished_at,omitempty" doc:"When the job ended; absent while queued or running"`
}

// Service is one Compose service RollHook can deploy.
type Service struct {
	Project    string      `json:"project" doc:"Compose project (com.docker.compose.project)"`
	Service    string      `json:"service" doc:"Compose service (com.docker.compose.service)"`
	Image      string      `json:"image" doc:"Image repository the service runs, registry host included, without tag or digest"`
	Version    string      `json:"version" doc:"Tag of the image reference the newest replica was created from; empty when it was created from a digest"`
	Digest     string      `json:"digest" doc:"Registry digest (sha256:...) of the image the newest replica runs; the image ID when the image has no registry digest, for example one loaded from an archive"`
	State      string      `json:"state" enum:"running,starting,unhealthy,stopped,not_deployed" doc:"Worst replica state: unhealthy, then starting, then running; stopped when no replica is alive; not_deployed when the service is declared in a compose file under ROLLHOOK_APPS_DIR and no container of it exists yet"`
	Replicas   []Replica   `json:"replicas" doc:"Containers that run or are starting; none while the service is stopped"`
	LastJob    *ServiceJob `json:"last_job,omitempty" doc:"Newest deploy job of this service; absent when RollHook never deployed it"`
	RollbackTo []string    `json:"rollback_to" doc:"Tags of earlier successful deploys whose image is still on the host, newest first, without the running version"`
}

type listServicesOutput struct {
	Body []Service
}

// RegisterServices registers GET /services.
// appsDir is ROLLHOOK_APPS_DIR: its compose files list as not_deployed until a first deploy.
func RegisterServices(humaAPI huma.API, cli dockerpkg.API, store *db.Store, appsDir string) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-services",
		Method:      http.MethodGet,
		Path:        "/services",
		Summary:     "List the services RollHook can deploy",
		Description: "Lists every Compose service on the Docker host that RollHook can deploy: one whose image references IMAGE_TAG or whose containers carry a rollhook.allowed_repos label, or one declared in a compose file under ROLLHOOK_APPS_DIR that has no container yet (state not_deployed). One entry per project and service, ordered by project then service, with what runs now (image, version, digest, state, replicas), the newest deploy job and the versions a rollback can return to. Environment variables and the labels of a container are never returned. Accepts the static ROLLHOOK_SECRET or an access token of either scope.",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, _ *struct{}) (*listServicesOutput, error) {
		services, err := listServices(ctx, cli, store, appsDir)
		if err != nil {
			if errors.Is(err, dockerpkg.ErrDaemonUnreachable) {
				slog.Error("docker daemon unreachable while listing services", "docker_host", cli.DaemonHost(), "error", err)
				return nil, huma.NewError(http.StatusServiceUnavailable, "RollHook cannot reach the Docker daemon at "+cli.DaemonHost())
			}
			return nil, huma.NewError(http.StatusInternalServerError, "listing services failed: "+err.Error())
		}
		return &listServicesOutput{Body: services}, nil
	})
}

// listServices reads the daemon and the job history into one entry per
// deployable Compose service. A service is deployable when any of its containers
// carries rollhook.allowed_repos, or its compose file's image references IMAGE_TAG.
func listServices(ctx context.Context, cli dockerpkg.API, store *db.Store, appsDir string) ([]Service, error) {
	containers, err := cli.ListContainers(ctx, dockerpkg.ListContainersOptions{All: true})
	if err != nil {
		return nil, err
	}

	type key struct{ project, service string }
	groups := map[key][]dockerpkg.Container{}
	for _, c := range containers {
		project, service := c.Labels[labelProject], c.Labels[labelService]
		if project == "" || service == "" {
			continue // not a Compose service
		}
		groups[key{project, service}] = append(groups[key{project, service}], c)
	}
	keys := make([]key, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b key) int {
		return strings.Compare(a.project+"/"+a.service, b.project+"/"+b.service)
	})

	services := make([]Service, 0, len(keys))
	for _, k := range keys {
		group := groups[k]
		composePath := composeFile(group)
		if !deployable(group, composePath, k.service) {
			continue
		}
		svc, err := describeService(ctx, cli, store, k.project, k.service, composePath, group)
		if err != nil {
			return nil, err
		}
		services = append(services, svc)
	}

	// A service of a compose file under the apps directory with no container, running or not, is not deployed yet.
	for _, fs := range steps.ListFileServices(appsDir) {
		if _, hasContainers := groups[key{fs.Project, fs.Service}]; hasContainers {
			continue
		}
		svc := Service{
			Project: fs.Project, Service: fs.Service, Image: fs.Image, State: stateNotDeployed,
			Replicas: []Replica{}, RollbackTo: []string{},
		}
		if store != nil {
			if err := addJobHistory(ctx, cli, store, &svc, fs.ComposePath); err != nil {
				return nil, err
			}
		}
		services = append(services, svc)
	}
	slices.SortFunc(services, func(a, b Service) int {
		return strings.Compare(a.Project+"/"+a.Service, b.Project+"/"+b.Service)
	})
	return services, nil
}

// composeFile returns the first compose file the containers were started from.
func composeFile(group []dockerpkg.Container) string {
	for _, c := range group {
		if first, _, _ := strings.Cut(c.Labels[labelConfigFiles], ","); strings.TrimSpace(first) != "" {
			return strings.TrimSpace(first)
		}
	}
	return ""
}

func deployable(group []dockerpkg.Container, composePath, service string) bool {
	for _, c := range group {
		if c.Labels[labelAllowedRepo] != "" {
			return true
		}
	}
	return composePath != "" && steps.ComposeServiceUsesImageTag(composePath, service)
}

// isReplica reports whether a container runs or is on its way to run.
func isReplica(c dockerpkg.Container) bool {
	switch c.State {
	case "running", "restarting", "paused", "created":
		return true
	}
	return false
}

func newestFirst(a, b dockerpkg.Container) int {
	if a.Created != b.Created {
		return int(b.Created - a.Created)
	}
	return strings.Compare(a.ID, b.ID)
}

func describeService(ctx context.Context, cli dockerpkg.API, store *db.Store, project, service, composePath string, group []dockerpkg.Container) (Service, error) {
	slices.SortFunc(group, newestFirst)

	svc := Service{Project: project, Service: service, State: stateStopped, Replicas: []Replica{}, RollbackTo: []string{}}
	var starting, unhealthy bool
	var current *dockerpkg.Container
	var createdFrom string // the reference the current replica was created from, by its inspect
	for i := range group {
		c := group[i]
		if !isReplica(c) {
			continue
		}
		detail, err := cli.InspectContainer(ctx, c.ID)
		if errors.Is(err, dockerpkg.ErrNotFound) {
			continue // removed between the list and the inspect
		}
		if err != nil {
			return Service{}, err
		}
		replica := Replica{ID: shortContainerID(c.ID), Health: detail.Health}
		if replica.Health == "" {
			replica.Health = "none"
		}
		if !detail.StartedAt.IsZero() {
			startedAt := detail.StartedAt.UTC()
			replica.StartedAt = &startedAt
		}
		svc.Replicas = append(svc.Replicas, replica)
		switch {
		case replica.Health == "unhealthy":
			unhealthy = true
		case replica.Health == "starting" || c.State == "created" || c.State == "restarting":
			starting = true
		}
		if current == nil {
			current = &group[i]
			createdFrom = detail.Image
		}
	}
	switch {
	case len(svc.Replicas) == 0:
		current = &group[0] // stopped: still say what it last ran
		detail, err := cli.InspectContainer(ctx, current.ID)
		if err != nil && !errors.Is(err, dockerpkg.ErrNotFound) {
			return Service{}, err
		}
		createdFrom = detail.Image
	case unhealthy:
		svc.State = stateUnhealthy
	case starting:
		svc.State = stateStarting
	default:
		svc.State = stateRunning
	}

	image, err := cli.InspectImage(ctx, current.ImageID)
	if err != nil && !errors.Is(err, dockerpkg.ErrNotFound) {
		return Service{}, err
	}
	ref := current.Image
	switch {
	case dockerpkg.IsImageID(ref) && createdFrom != "" && !dockerpkg.IsImageID(createdFrom):
		ref = createdFrom // the tag moved to another image: the container still names what it was created from
	case dockerpkg.IsImageID(ref) && len(image.RepoTags) > 0:
		ref = image.RepoTags[0] // the container was created from an ID: name it by a tag it carries
	}
	svc.Image = dockerpkg.RepoFromRef(ref)
	svc.Version = tagOf(ref)
	svc.Digest = digestOf(image, svc.Image)

	if store != nil && composePath != "" {
		if err := addJobHistory(ctx, cli, store, &svc, composePath); err != nil {
			return Service{}, err
		}
	}
	return svc, nil
}

// addJobHistory fills last_job and rollback_to from the jobs that deployed this service.
func addJobHistory(ctx context.Context, cli dockerpkg.API, store *db.Store, svc *Service, composePath string) error {
	jobs, err := store.ListForService(composePath, svc.Service, serviceJobHistory)
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return nil
	}
	last := jobs[0]
	svc.LastJob = &ServiceJob{ID: last.ID, Status: string(last.Status), ImageTag: last.ImageTag}
	if isTerminal(last.Status) {
		finished := last.UpdatedAt.UTC()
		svc.LastJob.FinishedAt = &finished
	}

	images, err := cli.ListImages(ctx, svc.Image)
	if err != nil {
		return err
	}
	onHost := map[string]bool{}
	for _, img := range images {
		for _, ref := range img.RepoTags {
			if dockerpkg.RepoFromRef(ref) == svc.Image {
				onHost[tagOf(ref)] = true
			}
		}
	}
	seen := map[string]bool{svc.Version: true}
	for _, job := range jobs {
		tag := tagOf(job.ImageTag)
		if job.Status != db.StatusSuccess || tag == "" || seen[tag] || dockerpkg.RepoFromRef(job.ImageTag) != svc.Image || !onHost[tag] {
			continue
		}
		seen[tag] = true
		svc.RollbackTo = append(svc.RollbackTo, tag)
	}
	return nil
}

// tagOf returns the tag of an image reference, or "" when it has none or only a digest.
func tagOf(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	repo := dockerpkg.RepoFromRef(ref)
	return strings.TrimPrefix(strings.TrimPrefix(ref, repo), ":")
}

// digestOf returns the registry digest image carries for repo, or any registry
// digest it has, or its ID.
func digestOf(image dockerpkg.ImageDetail, repo string) string {
	var fallback string
	for _, d := range image.RepoDigests {
		name, digest, ok := strings.Cut(d, "@")
		if !ok {
			continue
		}
		if name == repo {
			return digest
		}
		if fallback == "" {
			fallback = digest
		}
	}
	if fallback != "" {
		return fallback
	}
	return image.ID
}

func shortContainerID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
