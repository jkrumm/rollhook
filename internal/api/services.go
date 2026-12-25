package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	jobspkg "github.com/jkrumm/rollhook/internal/jobs"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

const (
	labelProject     = "com.docker.compose.project"
	labelService     = "com.docker.compose.service"
	labelAllowedRepo = composecheck.LabelAllowedRepos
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
	ID         string             `json:"id" doc:"Job UUID, as GET /jobs/{id} takes it"`
	Status     string             `json:"status" enum:"queued,running,success,failed"`
	ImageTag   string             `json:"image_tag" doc:"Full image reference the job deployed"`
	FinishedAt *time.Time         `json:"finished_at,omitempty" doc:"When the job ended; absent while queued or running"`
	Failure    *ServiceJobFailure `json:"failure,omitempty" doc:"Why the job failed; present only when status is failed"`
	// HasContainerLog is read from the logs directory when the listing is built, so a job whose retention ran reads false.
	HasContainerLog bool `json:"has_container_log,omitempty" doc:"True when the saved output of the container a failed rollout rolled back exists: GET /jobs/{id}/container-logs"`
}

// ServiceJobFailure is the kind and the fix of a failed job: all a caller needs to branch, without the job read.
type ServiceJobFailure struct {
	Kind db.FailureKind `json:"kind" enum:"service_not_found,service_ambiguous,compose_invalid,image_missing,pull_failed,compose_up_failed,unhealthy,health_timeout,exited,docker_unreachable,interrupted,timeout,drain_failed,internal"`
	Hint string         `json:"hint" doc:"One sentence naming the fix"`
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
	// composePath is the compose file the job history is read by; a rollback stores it on its job.
	composePath string
}

type listServicesOutput struct {
	Body []Service
}

type listServicesInput struct {
	Service string `query:"service" doc:"Describe only this Compose service. 404 with the names of every service when none has it."`
	Project string `query:"project" doc:"Narrow to this Compose project, for a service name more than one project has"`
}

// serviceCacheTTL is how long the unfiltered listing is served from memory: a dashboard polls it every few seconds.
const serviceCacheTTL = 2 * time.Second

// describeConcurrency bounds the services described at once, so a large host does not open a connection per service.
const describeConcurrency = 4

// RegisterServices registers GET /services.
// appsDir is ROLLHOOK_APPS_DIR: its compose files list as not_deployed until a first deploy.
// dataDir is DATA_DIR: last_job.has_container_log reads its logs directory.
// exec, when set, clears the cached listing each time a job finishes.
func RegisterServices(humaAPI huma.API, cli dockerpkg.API, store *db.Store, appsDir, dataDir string, exec *jobspkg.Executor) {
	cache := &serviceCache{}
	if exec != nil {
		exec.OnFinish(cache.clear)
	}
	registerServiceLogs(humaAPI, cli, appsDir)
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-services",
		Method:      http.MethodGet,
		Path:        "/services",
		Summary:     "List the services RollHook can deploy",
		Description: "Lists every Compose service on the Docker host that RollHook can deploy: one whose image references IMAGE_TAG or whose containers carry a rollhook.allowed_repos label, or one declared in a compose file under ROLLHOOK_APPS_DIR that has no container yet (state not_deployed). One entry per project and service, ordered by project then service, with what runs now (image, version, digest, state, replicas), the newest deploy job and the versions a rollback can return to. Environment variables and the labels of a container are never returned. Without a filter the listing may be up to 2 seconds old; a deploy that finishes discards it. ?service=<name> (and ?project=<name>) describes only the matching services, read fresh: 404 with the names of every deployable service when none matches. Requires an access token of any scope.",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *listServicesInput) (*listServicesOutput, error) {
		filter := serviceFilter{service: strings.TrimSpace(in.Service), project: strings.TrimSpace(in.Project)}
		var services []Service
		var err error
		if filter.empty() {
			services, err = cache.get(ctx, func(ctx context.Context) ([]Service, error) {
				return listServicesWithLogs(ctx, cli, store, appsDir, dataDir, filter)
			})
		} else {
			services, err = listServicesWithLogs(ctx, cli, store, appsDir, dataDir, filter)
			if err == nil && len(services) == 0 {
				return nil, unknownService(ctx, cli, appsDir, filter)
			}
		}
		if err != nil {
			return nil, servicesFailure(cli, err)
		}
		return &listServicesOutput{Body: services}, nil
	})
}

// listServicesWithLogs is listServices plus has_container_log on each failed last job.
func listServicesWithLogs(ctx context.Context, cli dockerpkg.API, store *db.Store, appsDir, dataDir string, f serviceFilter) ([]Service, error) {
	services, err := listServices(ctx, cli, store, appsDir, f)
	if err != nil || dataDir == "" {
		return services, err
	}
	for _, s := range services {
		if j := s.LastJob; j != nil && j.Status == string(db.StatusFailed) {
			_, statErr := os.Stat(db.ContainerLogPath(dataDir, j.ID))
			j.HasContainerLog = statErr == nil
		}
	}
	return services, nil
}

// servicesFailure is the response for a failed read of the daemon.
func servicesFailure(cli dockerpkg.API, err error) error {
	if errors.Is(err, dockerpkg.ErrDaemonUnreachable) {
		slog.Error("docker daemon unreachable while listing services", "docker_host", cli.DaemonHost(), "error", err)
		return huma.NewError(http.StatusServiceUnavailable, "RollHook cannot reach the Docker daemon at "+cli.DaemonHost())
	}
	return huma.NewError(http.StatusInternalServerError, "listing services failed: "+err.Error())
}

// unknownService is the 404 for a filter that names nothing, with the services that do exist.
func unknownService(ctx context.Context, cli dockerpkg.API, appsDir string, f serviceFilter) error {
	all, err := candidates(ctx, cli, appsDir, serviceFilter{})
	if err != nil {
		return servicesFailure(cli, err)
	}
	names := make([]string, len(all))
	for i, c := range all {
		names[i] = c.project + "/" + c.service
	}
	what := fmt.Sprintf("service %q", f.service)
	switch {
	case f.service == "":
		what = fmt.Sprintf("service in project %q", f.project)
	case f.project != "":
		what += fmt.Sprintf(" in project %q", f.project)
	}
	if len(names) == 0 {
		return huma.NewError(http.StatusNotFound, "no "+what+": RollHook has no deployable service on this host")
	}
	return huma.NewError(http.StatusNotFound, "no "+what+"; deployable services (project/service): "+strings.Join(names, ", "))
}

// serviceFilter narrows a listing to one service, one project, or both. The zero value keeps everything.
type serviceFilter struct{ service, project string }

func (f serviceFilter) empty() bool { return f.service == "" && f.project == "" }

// labels are the container labels the daemon filters by.
func (f serviceFilter) labels() []string {
	var out []string
	if f.service != "" {
		out = append(out, labelService+"="+f.service)
	}
	if f.project != "" {
		out = append(out, labelProject+"="+f.project)
	}
	return out
}

func (f serviceFilter) matches(project, service string) bool {
	return (f.service == "" || f.service == service) && (f.project == "" || f.project == project)
}

// serviceCache holds the unfiltered listing for serviceCacheTTL. Concurrent misses share one read, and clear
// discards a listing, and one still being read, so a finished job is never answered with what came before it.
type serviceCache struct {
	mu    sync.Mutex
	value []Service
	at    time.Time
	valid bool
	gen   uint64
	group singleflight.Group
}

func (c *serviceCache) get(ctx context.Context, load func(context.Context) ([]Service, error)) ([]Service, error) {
	c.mu.Lock()
	if c.valid && time.Since(c.at) < serviceCacheTTL {
		value := c.value
		c.mu.Unlock()
		return value, nil
	}
	gen := c.gen
	c.mu.Unlock()

	// The read outlives a caller that gives up: the others are waiting on it.
	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	v, err, _ := c.group.Do(strconv.FormatUint(gen, 10), func() (any, error) {
		c.mu.Lock()
		if c.valid && c.gen == gen && time.Since(c.at) < serviceCacheTTL {
			value := c.value // a flight that ended after this caller looked has filled it
			c.mu.Unlock()
			return value, nil
		}
		c.mu.Unlock()
		services, err := load(loadCtx)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		if c.gen == gen {
			c.value, c.at, c.valid = services, time.Now(), true
		}
		c.mu.Unlock()
		return services, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]Service), nil
}

func (c *serviceCache) clear() {
	c.mu.Lock()
	c.gen++
	c.valid, c.value = false, nil
	c.mu.Unlock()
}

// candidate is a deployable service found, before it is described.
type candidate struct {
	project, service, composePath string
	group                         []dockerpkg.Container // its containers, none for a file service
	file                          *steps.FileService    // a service declared under the apps directory with no container
}

// candidates finds the deployable services that match f with one read of the daemon and the compose files; nothing
// is inspected. A service is deployable when any of its containers carries rollhook.allowed_repos, or its compose
// files give it an image that references IMAGE_TAG.
func candidates(ctx context.Context, cli dockerpkg.API, appsDir string, f serviceFilter) ([]candidate, error) {
	containers, err := cli.ListContainers(ctx, dockerpkg.ListContainersOptions{All: true, Labels: f.labels()})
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
		if dockerpkg.IsOneOff(c) {
			continue // a `compose run` container is no replica
		}
		groups[key{project, service}] = append(groups[key{project, service}], c)
	}

	var out []candidate
	for k, group := range groups {
		files := composeFiles(group)
		if deployable(group, files, k.service) {
			c := candidate{project: k.project, service: k.service, group: group}
			if len(files) > 0 {
				c.composePath = files[0]
			}
			out = append(out, c)
		}
	}
	// A service of a compose file under the apps directory with no container, running or not, is not deployed yet.
	for _, fs := range steps.ListFileServices(appsDir) {
		if _, hasContainers := groups[key{fs.Project, fs.Service}]; hasContainers || !f.matches(fs.Project, fs.Service) {
			continue
		}
		out = append(out, candidate{project: fs.Project, service: fs.Service, composePath: fs.ComposePath, file: &fs})
	}
	slices.SortFunc(out, func(a, b candidate) int {
		return strings.Compare(a.project+"/"+a.service, b.project+"/"+b.service)
	})
	return out, nil
}

// listServices reads the daemon and the job history into one entry per deployable Compose service that matches f,
// describing up to describeConcurrency of them at once and listing the host's images once.
func listServices(ctx context.Context, cli dockerpkg.API, store *db.Store, appsDir string, f serviceFilter) ([]Service, error) {
	found, err := candidates(ctx, cli, appsDir, f)
	if err != nil {
		return nil, err
	}
	images := &hostImages{}
	services := make([]Service, len(found))
	var g errgroup.Group
	g.SetLimit(describeConcurrency)
	for i, c := range found {
		g.Go(func() error {
			var err error
			if c.file != nil {
				services[i], err = describeFileService(ctx, cli, store, images, *c.file)
			} else {
				services[i], err = describeService(ctx, cli, store, images, c.project, c.service, c.composePath, c.group)
			}
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return services, nil
}

func describeFileService(ctx context.Context, cli dockerpkg.API, store *db.Store, images *hostImages, fs steps.FileService) (Service, error) {
	svc := Service{
		Project: fs.Project, Service: fs.Service, Image: fs.Image, State: stateNotDeployed,
		Replicas: []Replica{}, RollbackTo: []string{},
	}
	if store != nil {
		if err := addJobHistory(ctx, cli, store, images, &svc, fs.ComposePath); err != nil {
			return Service{}, err
		}
	}
	return svc, nil
}

// hostImages is the tags on the host of each repository, read at most once per repository for a request:
// services of one repository share one listing, and no request lists the whole host.
type hostImages struct {
	mu    sync.Mutex
	repos map[string]*repoImages
}

// repoImages is one repository's listing: the first caller reads the daemon, the others wait for it.
type repoImages struct {
	once sync.Once
	tags map[string]bool
	err  error
}

func (h *hostImages) tags(ctx context.Context, cli dockerpkg.API, repo string) (map[string]bool, error) {
	if repo == "" {
		// An empty filter would list every image on the host; a service without a repository has nothing to look up.
		return nil, nil
	}
	h.mu.Lock()
	if h.repos == nil {
		h.repos = map[string]*repoImages{}
	}
	r := h.repos[repo]
	if r == nil {
		r = &repoImages{}
		h.repos[repo] = r
	}
	h.mu.Unlock()
	r.once.Do(func() {
		images, err := cli.ListImages(ctx, repo)
		if err != nil {
			r.err = err
			return
		}
		r.tags = map[string]bool{}
		for _, img := range images {
			for _, ref := range img.RepoTags {
				if dockerpkg.RepoFromRef(ref) == repo {
					r.tags[tagOf(ref)] = true
				}
			}
		}
	})
	return r.tags, r.err
}

// composeFiles returns the compose files the containers were started from.
func composeFiles(group []dockerpkg.Container) []string {
	for _, c := range group {
		if files := steps.ConfigFiles(c.Labels); len(files) > 0 {
			return files
		}
	}
	return nil
}

func deployable(group []dockerpkg.Container, configFiles []string, service string) bool {
	for _, c := range group {
		if c.Labels[labelAllowedRepo] != "" {
			return true
		}
	}
	return composecheck.ComposeServiceUsesImageTag(configFiles, service)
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

func describeService(ctx context.Context, cli dockerpkg.API, store *db.Store, images *hostImages, project, service, composePath string, group []dockerpkg.Container) (Service, error) {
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
		if err := addJobHistory(ctx, cli, store, images, &svc, composePath); err != nil {
			return Service{}, err
		}
	}
	return svc, nil
}

// addJobHistory fills last_job and rollback_to from the jobs that deployed this service.
func addJobHistory(ctx context.Context, cli dockerpkg.API, store *db.Store, images *hostImages, svc *Service, composePath string) error {
	svc.composePath = composePath
	jobs, err := store.ListForService(composePath, svc.Service, svc.Project, 1)
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return nil
	}
	last := jobs[0]
	svc.LastJob = &ServiceJob{ID: last.ID, Status: string(last.Status), ImageTag: last.ImageTag}
	if last.Status == db.StatusFailed && last.Failure != nil {
		svc.LastJob.Failure = &ServiceJobFailure{Kind: last.Failure.Kind, Hint: last.Failure.Hint}
	}
	if isTerminal(last.Status) {
		finished := last.UpdatedAt.UTC()
		svc.LastJob.FinishedAt = &finished
	}

	onHost, err := images.tags(ctx, cli, svc.Image)
	if err != nil {
		return err
	}
	history, err := store.History(composePath, svc.Service, svc.Project)
	if err != nil {
		return err
	}
	seen := map[string]bool{svc.Version: true}
	for _, job := range history {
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
