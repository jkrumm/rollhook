package steps

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jkrumm/rollhook/internal/composecheck"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
)

// ErrServiceNotFound is returned by Discover when no container matches the image.
// Callers can use errors.Is to distinguish this from infrastructure errors.
var ErrServiceNotFound = errors.New("service not found")

// ErrAmbiguousImage is returned by Discover when the image name matches Compose
// containers of more than one image repository, or of more than one
// Compose service, and no Target narrows it down to one.
var ErrAmbiguousImage = errors.New("ambiguous image name")

const (
	labelProject = "com.docker.compose.project"
	labelService = "com.docker.compose.service"

	labelConfigFiles = "com.docker.compose.project.config_files"
	labelEnvFiles    = "com.docker.compose.project.environment_file"
)

// Target optionally pins discovery to one Compose service. Empty fields match
// any project / service.
type Target struct {
	Project string
	Service string
}

// DiscoveryResult holds Compose metadata extracted from a container.
type DiscoveryResult struct {
	ComposePath string   // the first of ConfigFiles
	ConfigFiles []string // every compose file the stack was started with, in order
	EnvFiles    []string // the --env-file files it was started with; none when Compose read the .env
	Service     string
	Project     string
	Labels      map[string]string // all labels from the discovered container
	Running     bool              // the discovered container runs; false when it is stopped or declared in a file
	Image       string            // image repository (no tag) the discovered container runs
	ImageRef    string            // image reference the discovered container was created from; the compose file's default for a FromFile result
	FromFile    bool              // found in a compose file under the apps directory: no container of it exists
}

// Stack is what docker compose needs to act on the discovered stack as it was started.
func (r *DiscoveryResult) Stack() composecheck.Stack {
	return composecheck.Stack{Project: r.Project, ConfigFiles: r.ConfigFiles, EnvFiles: r.EnvFiles}
}

// Discover finds the Compose container whose image matches imageTag (narrowed
// to target, if set) and extracts its Docker Compose metadata (compose file
// path, service, project). See FindMatchingContainer for the matching rules.
//
// A running container always wins. When none runs, the newest stopped Compose
// container of the image is used, so a service whose containers all exited is
// deployed again. When no container matches and appsDir is set, the compose
// files under appsDir (see ListFileServices) are searched the same way, so the
// first deploy of an app needs no container started by hand. A container always
// wins over a file.
func Discover(ctx context.Context, api dockerpkg.API, imageTag string, target Target, appsDir string) (*DiscoveryResult, error) {
	imageName := ExtractImageName(imageTag)

	containers, err := dockerpkg.ListRunningContainers(ctx, api)
	if err != nil {
		return nil, fmt.Errorf("discover: %w", err)
	}

	resolveErr := resolveImageRefs(ctx, api, containers, target)

	match, err := FindMatchingContainer(containers, imageName, target)
	if err != nil {
		return nil, err
	}
	if match == nil && resolveErr != nil {
		return nil, resolveErr // a container that could not be read may be the one that runs it
	}
	running := match != nil
	var ambiguous error // stopped containers that cannot be told apart yield to a compose file that names the service
	if match == nil {
		match, err = findStopped(ctx, api, containers, imageName, target)
		switch {
		case errors.Is(err, ErrAmbiguousImage):
			ambiguous = err
		case err != nil:
			return nil, err
		}
	}
	if match == nil {
		fileService, err := FindFileService(appsDir, imageName, target)
		if err != nil {
			return nil, err
		}
		if fileService == nil && ambiguous != nil {
			return nil, ambiguous
		}
		if fileService == nil {
			return nil, fmt.Errorf("%w: no Compose container found matching image: %s", ErrServiceNotFound, imageName)
		}
		return &DiscoveryResult{
			ComposePath: fileService.ComposePath,
			ConfigFiles: []string{fileService.ComposePath},
			Service:     fileService.Service,
			Project:     fileService.Project,
			Labels:      fileService.Labels,
			Image:       fileService.Image,
			ImageRef:    fileService.ImageRef,
			FromFile:    true,
		}, nil
	}

	detail, err := dockerpkg.InspectContainer(ctx, api, match.ID)
	if err != nil {
		return nil, fmt.Errorf("discover: %w", err)
	}

	result, err := ExtractComposeInfo(detail.Labels, containerName(match))
	if err != nil {
		return nil, err
	}
	result.Image = ExtractImageName(match.Image)
	result.ImageRef = match.Image
	result.Running = running
	return result, nil
}

// resolveImageRefs replaces the image of each Compose container that the daemon
// lists as a bare image ID with the reference it was created from. The list
// shows an ID once the tag the container runs moved to another image (a re-push
// or a reload of the same tag), which would hide the running service from
// FindMatchingContainer. A container that is gone or whose inspect names no
// reference keeps its listed image. Only containers inside target are read. An
// inspect that fails keeps the listed image and the first such error is
// returned: the caller raises it only when nothing matched, since the failed
// container may be the one that runs the service.
func resolveImageRefs(ctx context.Context, api dockerpkg.API, containers []dockerpkg.Container, target Target) error {
	var firstErr error
	for i := range containers {
		c := &containers[i]
		project, service := c.Labels[labelProject], c.Labels[labelService]
		if !dockerpkg.IsImageID(c.Image) || project == "" || service == "" || dockerpkg.IsOneOff(*c) {
			continue
		}
		if (target.Project != "" && project != target.Project) || (target.Service != "" && service != target.Service) {
			continue
		}
		detail, err := dockerpkg.InspectContainer(ctx, api, c.ID)
		if errors.Is(err, dockerpkg.ErrNotFound) {
			continue
		}
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("discover: %w", err)
			}
			continue
		}
		if detail.Image != "" && !dockerpkg.IsImageID(detail.Image) {
			c.Image = detail.Image
		}
	}
	return firstErr
}

// ExtractImageName strips the tag (and any digest) from an image reference,
// preserving registry host:port prefixes. Delegates to the canonical parser
// in the docker package.
//
//	"localhost:5000/app:v1" → "localhost:5000/app"
//	"nginx:latest" → "nginx"
//	"nginx" → "nginx"
func ExtractImageName(imageTag string) string {
	return dockerpkg.RepoFromRef(imageTag)
}

// FindMatchingContainer returns the running Compose container (one carrying
// project and service labels) whose image repository matches imageName:
//
//  1. Exact repository match ("ghcr.io/org/myapp" == "ghcr.io/org/myapp").
//  2. Otherwise a path-segment suffix match: "myapp" and "org/myapp" match
//     "ghcr.io/org/myapp", "rg/myapp" and "evil.io/org/myapp" do not. A
//     registry-qualified name therefore only ever matches its own registry.
//
// Containers outside target (when set), containers not started by Compose and
// one-off containers (`compose run`) are ignored. The remaining candidates must all run the same repository and
// belong to the same Compose project/service — replicas of one service — or
// ErrAmbiguousImage is returned instead of guessing. Among replicas the newest
// container wins (ties broken by ID), so the result does not depend on the
// daemon's listing order. Returns (nil, nil) when nothing matches.
func FindMatchingContainer(containers []dockerpkg.Container, imageName string, target Target) (*dockerpkg.Container, error) {
	return findContainer(containers, imageName, target, "containers running")
}

// findContainer is FindMatchingContainer over containers; sources words its
// repository ambiguity error.
func findContainer(containers []dockerpkg.Container, imageName string, target Target, sources string) (*dockerpkg.Container, error) {
	var candidates []candidate
	for i := range containers {
		c := &containers[i]
		project, service := c.Labels[labelProject], c.Labels[labelService]
		if project == "" || service == "" {
			continue // not a Compose service — RollHook cannot roll it out
		}
		if dockerpkg.IsOneOff(*c) {
			continue // a `compose run` container says nothing about where the service runs
		}
		candidates = append(candidates, candidate{
			index: i, repo: ExtractImageName(c.Image), project: project, service: service,
			unit: project + "/" + service, created: c.Created, id: c.ID,
		})
	}
	chosen, err := selectCandidate(candidates, imageName, target, sources)
	if err != nil || chosen == nil {
		return nil, err
	}
	return &containers[chosen.index], nil
}

// findStopped returns the newest Compose container that the daemon does not
// list as running and that matches imageName by the rules of FindMatchingContainer,
// or nil. The containers of running are never considered: findStopped runs only
// when no running container matches, so a running one always wins.
func findStopped(ctx context.Context, api dockerpkg.API, running []dockerpkg.Container, imageName string, target Target) (*dockerpkg.Container, error) {
	all, err := api.ListContainers(ctx, dockerpkg.ListContainersOptions{All: true})
	if err != nil {
		return nil, fmt.Errorf("discover: listing containers: %w", err)
	}
	live := make(map[string]bool, len(running))
	for _, c := range running {
		live[c.ID] = true
	}
	var stopped []dockerpkg.Container
	for _, c := range all {
		if !live[c.ID] {
			stopped = append(stopped, c)
		}
	}
	resolveErr := resolveImageRefs(ctx, api, stopped, target)
	match, err := findContainer(stopped, imageName, target, "stopped containers")
	if err != nil {
		return nil, err
	}
	if match == nil && resolveErr != nil {
		return nil, resolveErr // as in Discover: the container that could not be read may be the one
	}
	return match, nil
}

// candidate is one place an image could be deployed: a running container or a
// service declared in a compose file. unit names what is deployed (replicas of
// one service share it); created and id order replicas, newest first.
type candidate struct {
	index   int
	repo    string
	project string
	service string
	unit    string
	created int64
	id      string
}

// selectCandidate applies the matching rules of FindMatchingContainer to
// candidates: target narrows them, an exact repository match beats a path-segment
// suffix match, and what remains must be one repository and one unit or
// ErrAmbiguousImage is returned. sources words the repository ambiguity error.
// Returns (nil, nil) when nothing matches.
func selectCandidate(candidates []candidate, imageName string, target Target, sources string) (*candidate, error) {
	var exact, suffix []candidate
	for _, c := range candidates {
		if (target.Project != "" && c.project != target.Project) || (target.Service != "" && c.service != target.Service) {
			continue
		}
		switch {
		case c.repo == imageName:
			exact = append(exact, c)
		case strings.HasSuffix(c.repo, "/"+imageName):
			suffix = append(suffix, c)
		}
	}
	matches := exact
	if len(matches) == 0 {
		matches = suffix
	}
	if len(matches) == 0 {
		return nil, nil
	}

	slices.SortFunc(matches, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(b.created, a.created), strings.Compare(a.id, b.id)) // newest first
	})

	repos := map[string]bool{}
	units := map[string]bool{}
	for _, c := range matches {
		repos[c.repo] = true
		units[c.unit] = true
	}
	if len(repos) > 1 {
		return nil, fmt.Errorf("%w: %q matches %s %s — use the full image name",
			ErrAmbiguousImage, imageName, sources, strings.Join(sortedKeys(repos), ", "))
	}
	if len(units) > 1 {
		return nil, fmt.Errorf("%w: %q is run by Compose services %s — pass project and service to select one",
			ErrAmbiguousImage, imageName, strings.Join(sortedKeys(units), ", "))
	}
	return &matches[0], nil
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// ExtractComposeInfo reads Docker Compose labels from a container's label map
// and returns the compose and env files, service name, and project name.
func ExtractComposeInfo(labels map[string]string, name string) (*DiscoveryResult, error) {
	if labels == nil {
		return nil, fmt.Errorf("container %s has no Docker labels — not started via docker compose", name)
	}

	configFiles := ConfigFiles(labels)
	if len(configFiles) == 0 {
		return nil, fmt.Errorf("container %s is missing 'config_files' label — not started via docker compose", name)
	}

	service := labels[labelService]
	if service == "" {
		return nil, fmt.Errorf("container %s is missing 'service' label — not started via docker compose", name)
	}

	project := labels[labelProject]
	if project == "" {
		return nil, fmt.Errorf("container %s is missing 'project' label — not started via docker compose", name)
	}

	return &DiscoveryResult{
		ComposePath: configFiles[0], ConfigFiles: configFiles, EnvFiles: envFiles(labels),
		Service: service, Project: project, Labels: labels,
	}, nil
}

// ConfigFiles returns the compose files the labels of a container name, in order, without the image override of an
// earlier rollout (writeOverride): Compose records it like any other file, and it is gone once that rollout ended.
func ConfigFiles(labels map[string]string) []string {
	return slices.DeleteFunc(splitPaths(labels[labelConfigFiles]), func(path string) bool {
		return filepath.Base(path) == overrideFile && strings.HasPrefix(filepath.Base(filepath.Dir(path)), overrideDirPrefix)
	})
}

// envFiles returns the env files the labels of a container name, in order, without the temporary copy of the .env
// that RollHook before 1.29.0 passed and removed.
func envFiles(labels map[string]string) []string {
	return slices.DeleteFunc(splitPaths(labels[labelEnvFiles]), func(path string) bool {
		own, _ := filepath.Match("rollhook-*.env", filepath.Base(path))
		return own && filepath.Dir(path) == filepath.Clean(os.TempDir())
	})
}

// splitPaths splits the comma-separated paths of a Compose label.
func splitPaths(label string) []string {
	var paths []string
	for path := range strings.SplitSeq(label, ",") {
		if path = strings.TrimSpace(path); path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

func containerName(c *dockerpkg.Container) string {
	if len(c.Names) == 0 {
		return c.ID[:min(12, len(c.ID))]
	}
	return strings.TrimPrefix(c.Names[0], "/")
}
