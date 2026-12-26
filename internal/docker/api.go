package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
)

// pullLogPrefixes are the high-signal pull events forwarded to logFn.
// A typical image with 20 layers emits 100+ lines; this filter keeps it to ~10.
var pullLogPrefixes = []string{
	"Status:",
}

// ListRunningContainers returns all running containers on the Docker host.
func ListRunningContainers(ctx context.Context, api API) ([]Container, error) {
	containers, err := api.ListContainers(ctx, ListContainersOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing running containers: %w", err)
	}
	return containers, nil
}

// ListServiceContainers returns all containers (any state) matching the given
// Compose project and service labels. Includes created/starting containers so
// rollout health polling can track newly scaled replicas, but no one-off container
// (IsOneOff). Callers sizing replica counts must filter with IsStale / the State field.
func ListServiceContainers(ctx context.Context, api API, project, service string) ([]Container, error) {
	containers, err := api.ListContainers(ctx, ListContainersOptions{
		All: true,
		Labels: []string{
			"com.docker.compose.project=" + project,
			"com.docker.compose.service=" + service,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("listing service containers for %s/%s: %w", project, service, err)
	}
	return slices.DeleteFunc(containers, IsOneOff), nil
}

// IsOneOff reports whether c was started by `docker compose run`: it carries the project and
// service labels of its service but is no replica of it. Compose sets the label to "False" on
// a replica; a container without it counts as a replica, which a label filter could not say.
func IsOneOff(c Container) bool {
	return c.Labels["com.docker.compose.oneoff"] == "True"
}

// IsReplica reports whether a container runs or is on its way to run.
func IsReplica(c Container) bool {
	switch c.State {
	case "running", "restarting", "paused", "created":
		return true
	}
	return false
}

// IsStale reports whether a container is a leftover that serves no traffic
// (exited, created or dead) and must not count toward the live replica count.
func IsStale(c Container) bool {
	switch c.State {
	case "exited", "created", "dead":
		return true
	}
	return false
}

// InspectContainer returns detailed info about a container.
func InspectContainer(ctx context.Context, api API, id string) (ContainerDetail, error) {
	resp, err := api.InspectContainer(ctx, id)
	if err != nil {
		return ContainerDetail{}, fmt.Errorf("inspecting container %s: %w", shortID(id), err)
	}
	return resp, nil
}

// StopContainer stops a container. Already stopped is treated as success.
func StopContainer(ctx context.Context, api API, id string) error {
	if err := api.StopContainer(ctx, id); err != nil {
		return fmt.Errorf("stopping container %s: %w", shortID(id), err)
	}
	return nil
}

// RemoveContainer removes a container. Already removed is treated as success.
func RemoveContainer(ctx context.Context, api API, id string) error {
	if err := api.RemoveContainer(ctx, id); err != nil {
		return fmt.Errorf("removing container %s: %w", shortID(id), err)
	}
	return nil
}

// PullImage pulls a Docker image from a registry other than RollHook itself,
// streaming high-signal log lines to logFn. It sends no credentials, so the image
// must be public: a `docker login` on the host does not reach a pull over the API.
func PullImage(ctx context.Context, api API, imageTag string, logFn func(string)) error {
	reader, err := api.PullImage(ctx, imageTag, "")
	if err != nil {
		return fmt.Errorf("docker pull failed: %w", err)
	}
	defer reader.Close()

	return parsePullStream(reader, logFn)
}

// IsOwnRegistry reports whether imageTag names RollHook itself as its registry: the
// push receiver names every image it loads with the host of ROLLHOOK_URL. RollHook serves
// pushes only, so such an image is never pulled: a push put it on the Docker host, or it
// must be pushed first.
func IsOwnRegistry(imageTag string) bool {
	u, err := url.Parse(os.Getenv("ROLLHOOK_URL"))
	return err == nil && u.Host != "" && extractHost(imageTag) == u.Host
}

// extractHost returns the registry host portion of an image tag (e.g. "localhost:7700").
func extractHost(imageTag string) string {
	slashIdx := strings.Index(imageTag, "/")
	if slashIdx < 0 {
		return ""
	}
	return imageTag[:slashIdx]
}

type pullEvent struct {
	Status string `json:"status"`
	Error  string `json:"error"`
}

// parsePullStream reads NDJSON pull output, forwarding high-signal events to logFn.
// Returns an error if the stream contains a Docker pull error event.
func parsePullStream(r io.Reader, logFn func(string)) error {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var event pullEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue // skip malformed NDJSON lines
		}
		if event.Error != "" {
			return fmt.Errorf("docker pull failed: %s", event.Error)
		}
		if event.Status != "" {
			for _, prefix := range pullLogPrefixes {
				if strings.HasPrefix(event.Status, prefix) {
					logFn(event.Status)
					break
				}
			}
		}
	}
	return scanner.Err()
}

// PruneImages removes stale images for the repository backing imageTag. Of the images no
// container uses it keeps `keep`, plus the just-deployed imageTag itself: first the images a
// rollback without `to` returns to (targets), then those of the two newest successful jobs
// (successful is their image references, newest first), neither ever all `keep` places, then the newest by creation time, so an image pushed and not yet deployed
// stays. Never removes an image backing any container, running or stopped. keep <= 0 is a
// no-op — the escape hatch for "keep every pulled image forever".
func PruneImages(ctx context.Context, api API, imageTag string, keep int, targets, successful []string, logFn func(string)) error {
	if keep <= 0 {
		return nil
	}

	repo := RepoFromRef(imageTag)
	if repo == "" {
		return nil
	}

	images, err := api.ListImages(ctx, repo)
	if err != nil {
		return fmt.Errorf("listing images for %s: %w", repo, err)
	}

	inUse, err := inUseImageIDs(ctx, api)
	if err != nil {
		return fmt.Errorf("listing containers for prune: %w", err)
	}

	candidates := make([]Image, 0, len(images))
	for _, img := range images {
		if _, used := inUse[img.ID]; !used {
			candidates = append(candidates, img)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Created > candidates[j].Created
	})

	// The rollback targets and the last good versions may be older than every failed build pushed since.
	good := map[string]bool{}
	// spare marks the image tagged tag, and reports whether there is one and it is spared.
	spare := func(tag string) bool {
		i := slices.IndexFunc(candidates, func(img Image) bool { return hasTag(img, tag) })
		if i < 0 || (!good[candidates[i].ID] && len(good) >= keep-1) {
			return false
		}
		good[candidates[i].ID] = true
		return true
	}
	for _, tag := range targets {
		spare(tag)
	}
	newest := map[string]bool{}
	for _, tag := range successful {
		if len(newest) >= goodImagesKept {
			break
		}
		if spare(tag) {
			newest[tag] = true
		}
	}

	others := keep - len(good)
	for _, img := range candidates {
		if good[img.ID] {
			continue
		}
		if others > 0 {
			others--
			continue
		}
		if !hasTag(img, imageTag) {
			removeImage(ctx, api, img, logFn)
		}
	}
	return nil
}

// goodImagesKept is how many images of successful jobs PruneImages keeps before it goes by date.
const goodImagesKept = 2

// ImageRemover is what RemoveSupersededImages asks of the daemon: API satisfies it.
type ImageRemover interface {
	ListContainers(ctx context.Context, opts ListContainersOptions) ([]Container, error)
	InspectImage(ctx context.Context, ref string) (ImageDetail, error)
	RemoveImage(ctx context.Context, id string) error
}

// RemoveSupersededImages removes the images the drained containers ran (oldIDs)
// that a new deploy replaced, or the one a pushed tag named before (no newIDs): the id differs from every newIDs entry, no container
// uses it, and no repo tag names it any more. That is the predecessor of a reused
// tag such as :latest, which the repo-scoped PruneImages cannot see because the
// pull took its tag. An image that still carries a tag is a rollback target and
// belongs to PruneImages' keep count. Never forced; best effort.
func RemoveSupersededImages(ctx context.Context, api ImageRemover, oldIDs, newIDs []string, logFn func(string)) error {
	inUse, err := inUseImageIDs(ctx, api)
	if err != nil {
		return fmt.Errorf("listing containers for prune: %w", err)
	}
	seen := make(map[string]struct{}, len(oldIDs))
	for _, id := range oldIDs {
		if _, dup := seen[id]; dup || id == "" || slices.Contains(newIDs, id) {
			continue
		}
		seen[id] = struct{}{}
		if _, used := inUse[id]; used {
			continue
		}
		detail, err := api.InspectImage(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			logFn(fmt.Sprintf("[prune] Warning: could not inspect image %s: %s", shortID(id), err))
			continue
		}
		if len(detail.RepoTags) > 0 {
			continue
		}
		removeImage(ctx, api, Image{ID: id}, logFn)
	}
	return nil
}

// inUseImageIDs returns the set of image IDs backing any container, running
// or stopped — these must never be pruned.
func inUseImageIDs(ctx context.Context, api ImageRemover) (map[string]struct{}, error) {
	containers, err := api.ListContainers(ctx, ListContainersOptions{All: true})
	if err != nil {
		return nil, err
	}
	ids := make(map[string]struct{}, len(containers))
	for _, c := range containers {
		ids[c.ImageID] = struct{}{}
	}
	return ids, nil
}

// removeImage removes a single image, logging the outcome. Force is
// intentionally false — an in-use conflict should be skipped, not forced.
func removeImage(ctx context.Context, api ImageRemover, img Image, logFn func(string)) {
	label := imageLabel(img)
	err := api.RemoveImage(ctx, img.ID)
	if err == nil {
		logFn(fmt.Sprintf("[prune] Removed image %s", label))
		return
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
		logFn(fmt.Sprintf("[prune] Skipped image %s: %s", label, err))
		return
	}
	logFn(fmt.Sprintf("[prune] Warning: failed to remove image %s: %s", label, err))
}

// hasTag reports whether img is tagged as tag.
func hasTag(img Image, tag string) bool {
	for _, t := range img.RepoTags {
		if t == tag {
			return true
		}
	}
	return false
}

// imageLabel returns a human-readable identifier for logging: the first repo
// tag if present, otherwise the short image ID.
func imageLabel(img Image) string {
	if len(img.RepoTags) > 0 {
		return img.RepoTags[0]
	}
	return shortID(img.ID)
}

// RepoFromRef returns the repository portion of an image reference, stripping
// any digest and tag while preserving registry host:port prefixes. This is
// the canonical image-reference parser — both docker.PruneImages and
// steps.ExtractImageName use it, so registry-port and digest handling never
// drifts between the two call sites.
//
//	"registry.example.com:5000/app:v1" → "registry.example.com:5000/app"
//	"registry.example.com:5000/app@sha256:deadbeef" → "registry.example.com:5000/app"
//	"app@sha256:deadbeef" → "app"
//	"nginx:latest" → "nginx"
//	"nginx" → "nginx"
func RepoFromRef(ref string) string {
	if atIdx := strings.Index(ref, "@"); atIdx >= 0 {
		ref = ref[:atIdx]
	}
	lastSlash := strings.LastIndex(ref, "/")
	afterLastSlash := ref[lastSlash+1:]
	tagStart := strings.Index(afterLastSlash, ":")
	if tagStart < 0 {
		return ref
	}
	return ref[:lastSlash+1+tagStart]
}

// RegistryPath returns repo (as RepoFromRef returns it) without its registry
// host: the repository name a /v2/ request path carries. Docker's rule decides
// whether the first segment is a host: it has a "." or ":", or is "localhost".
//
//	"registry.example.com/org/myapp" → "org/myapp"
//	"org/myapp" → "org/myapp"
func RegistryPath(repo string) string {
	host, path, ok := strings.Cut(repo, "/")
	if ok && (strings.ContainsAny(host, ".:") || host == "localhost") {
		return path
	}
	return repo
}

// TagFromRef returns the tag of an image reference, or "" when it has none or only a digest.
func TagFromRef(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	return strings.TrimPrefix(strings.TrimPrefix(ref, RepoFromRef(ref)), ":")
}

// AppFromRef returns the app name of an image reference: the last path segment
// of its repository (RepoFromRef), without tag or digest. It is the single
// definition of db.Job.App.
//
//	"ghcr.io/org/myapp:v1" → "myapp"
//	"localhost:7700/myapp@sha256:deadbeef" → "myapp"
func AppFromRef(ref string) string {
	repo := RepoFromRef(ref)
	return repo[strings.LastIndex(repo, "/")+1:]
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// IsImageID reports whether ref is an image ID, which the daemon lists as a
// container's image once the tag it was created from moved to another image.
func IsImageID(ref string) bool {
	if strings.HasPrefix(ref, "sha256:") {
		return true
	}
	if len(ref) < 12 || len(ref) > 64 {
		return false
	}
	for _, r := range ref {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}
