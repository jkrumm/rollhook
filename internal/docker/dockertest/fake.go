// Package dockertest is the in-memory docker.API every test of the code above
// internal/docker uses, so no test needs a daemon.
package dockertest

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jkrumm/rollhook/internal/docker"
)

// Fake is a goroutine-safe in-memory docker.API. Set Host, PingErr, ListErr or
// PullBody before handing it to the code under test.
type Fake struct {
	Host     string
	PingErr  error  // returned by Ping
	OSArch   string // returned by Platform, with PingErr
	ListErr  error  // returned by ListContainers
	PullBody string
	PullErr  error // returned by PullImage
	LogsErr  error // returned by ContainerLogs
	LogsHang bool  // ContainerLogs blocks until its context ends

	// OnStop, when set, runs inside StopContainer before the stop is recorded; its error is
	// StopContainer's. A test blocks, counts or fails a stop with it.
	OnStop func(ctx context.Context, id string) error

	// OnRemove, when set, runs inside RemoveContainer before the removal; its error is
	// RemoveContainer's.
	OnRemove func(id string) error

	// InspectErrs maps a container ID to the error InspectContainer returns for it.
	InspectErrs map[string]error

	mu            sync.Mutex
	containers    []docker.Container
	health        map[string]string
	details       map[string]docker.ContainerDetail
	configImages  map[string]string
	logs          map[string]string
	images        []docker.Image
	stopped       []string
	stopTimeouts  map[string]time.Duration
	removed       []string
	removedImages []string
	listedRepos   []string
	calls         map[string]int
}

func (f *Fake) count(method string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[method]++
}

// Calls returns how often method (a docker.API method name such as "InspectContainer") was called.
// ListContainers, InspectContainer, InspectImage and ListImages are counted.
func (f *Fake) Calls(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

var _ docker.API = (*Fake)(nil)

// Platform returns OSArch, or PingErr when the daemon does not answer.
func (f *Fake) Platform(context.Context) (string, error) {
	if f.PingErr != nil {
		return "", f.PingErr
	}
	return f.OSArch, nil
}

// New returns an empty Fake.
func New() *Fake {
	return &Fake{Host: "fake://daemon", health: map[string]string{}, details: map[string]docker.ContainerDetail{}, configImages: map[string]string{}, logs: map[string]string{}}
}

// AddContainer puts c on the daemon.
func (f *Fake) AddContainer(c docker.Container) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.containers = append(f.containers, c)
}

// SetState changes the state a list reports for container id.
func (f *Fake) SetState(id, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.containers {
		if f.containers[i].ID == id {
			f.containers[i].State = state
		}
	}
}

// AddImage puts img on the daemon.
func (f *Fake) AddImage(img docker.Image) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.images = append(f.images, img)
}

// Untag takes ref off every image, as the daemon does when a load moves the tag.
func (f *Fake) Untag(ref string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.images {
		f.images[i].RepoTags = slices.DeleteFunc(slices.Clone(f.images[i].RepoTags), func(t string) bool { return t == ref })
	}
}

// SetHealth sets the healthcheck status an inspect of id reports; a container
// never set reports "starting".
func (f *Fake) SetHealth(id, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.health[id] = status
}

// SetDetail sets the state, exit code and last health output an inspect of id
// reports, on top of its health status and labels.
func (f *Fake) SetDetail(id string, state string, exitCode int, healthOutput string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.details[id] = docker.ContainerDetail{State: state, ExitCode: exitCode, HealthOutput: healthOutput}
}

// SetConfigImage sets the image reference an inspect of id reports as the one
// the container was created from, whatever its list entry shows.
func (f *Fake) SetConfigImage(id, ref string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.configImages[id] = ref
}

// SetStopTimeout sets the stop grace an inspect of id reports.
func (f *Fake) SetStopTimeout(id string, d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopTimeouts == nil {
		f.stopTimeouts = map[string]time.Duration{}
	}
	f.stopTimeouts[id] = d
}

// SetLogs sets the output ContainerLogs returns for id.
func (f *Fake) SetLogs(id, output string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs[id] = output
}

// Containers returns the containers still on the daemon.
func (f *Fake) Containers() []docker.Container {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.containers)
}

// Stopped returns the IDs passed to StopContainer, in call order.
func (f *Fake) Stopped() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.stopped)
}

// Removed returns the IDs passed to RemoveContainer, in call order.
func (f *Fake) Removed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.removed)
}

// RemovedImages returns the IDs passed to RemoveImage, in call order.
func (f *Fake) RemovedImages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.removedImages)
}

func (f *Fake) DaemonHost() string { return f.Host }

func (f *Fake) Ping(context.Context) error { return f.PingErr }

func (f *Fake) ListContainers(ctx context.Context, opts docker.ListContainersOptions) ([]docker.Container, error) {
	f.count("ListContainers")
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.ListErr != nil {
		return nil, f.ListErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []docker.Container
	for _, c := range f.containers {
		if !opts.All && c.State != "running" {
			continue
		}
		if hasLabels(c, opts.Labels) {
			out = append(out, c)
		}
	}
	return out, nil
}

func hasLabels(c docker.Container, want []string) bool {
	for _, l := range want {
		key, value, withValue := strings.Cut(l, "=")
		got, ok := c.Labels[key]
		if !ok || (withValue && got != value) {
			return false
		}
	}
	return true
}

func (f *Fake) InspectContainer(ctx context.Context, id string) (docker.ContainerDetail, error) {
	f.count("InspectContainer")
	if err := ctx.Err(); err != nil {
		return docker.ContainerDetail{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.InspectErrs[id]; err != nil {
		return docker.ContainerDetail{}, err
	}
	status, ok := f.health[id]
	if !ok {
		status = "starting"
	}
	detail := docker.ContainerDetail{ID: id, Health: status, Image: f.configImages[id], StopTimeout: f.stopTimeouts[id]}
	if set, ok := f.details[id]; ok {
		detail.State, detail.ExitCode, detail.HealthOutput = set.State, set.ExitCode, set.HealthOutput
	}
	for _, c := range f.containers {
		if c.ID == id {
			detail.Labels = c.Labels
			if detail.State == "" {
				detail.State = c.State
			}
			detail.StartedAt = time.Unix(c.Created, 0)
		}
	}
	return detail, nil
}

// ContainerLogs returns the last tail lines of the output set with SetLogs.
func (f *Fake) ContainerLogs(ctx context.Context, id string, tail int) ([]byte, error) {
	if f.LogsHang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.LogsErr != nil {
		return nil, f.LogsErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	lines := strings.SplitAfter(f.logs[id], "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if tail > 0 && len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	return []byte(strings.Join(lines, "")), nil
}

func (f *Fake) StopContainer(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.OnStop != nil {
		if err := f.OnStop(ctx, id); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, id)
	return nil
}

func (f *Fake) RemoveContainer(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.OnRemove != nil {
		if err := f.OnRemove(id); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	f.containers = slices.DeleteFunc(f.containers, func(c docker.Container) bool { return c.ID == id })
	return nil
}

func (f *Fake) InspectImage(_ context.Context, ref string) (docker.ImageDetail, error) {
	f.count("InspectImage")
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, img := range f.images {
		if img.ID == ref || slices.Contains(img.RepoTags, ref) {
			return docker.ImageDetail{ID: img.ID, RepoTags: img.RepoTags, RepoDigests: img.RepoDigests}, nil
		}
	}
	return docker.ImageDetail{}, docker.ErrNotFound
}

// ListImages returns the images carrying a tag of repo, every image when repo is empty.
func (f *Fake) ListImages(_ context.Context, repo string) ([]docker.Image, error) {
	f.count("ListImages")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listedRepos = append(f.listedRepos, repo)
	var out []docker.Image
	for _, img := range f.images {
		if repo == "" {
			out = append(out, img)
			continue
		}
		for _, tag := range img.RepoTags {
			if docker.RepoFromRef(tag) == repo {
				out = append(out, img)
				break
			}
		}
	}
	return out, nil
}

// ListedRepos returns the repository of each ListImages call, sorted: the calls of one request run side by side,
// so their order is not fixed. "" is a list of every image.
func (f *Fake) ListedRepos() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.listedRepos)
	slices.Sort(out)
	return out
}

// RemoveImage returns ErrConflict for an image a container still uses.
func (f *Fake) RemoveImage(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.containers {
		if c.ImageID == id {
			return docker.ErrConflict
		}
	}
	if !slices.ContainsFunc(f.images, func(img docker.Image) bool { return img.ID == id }) {
		return docker.ErrNotFound
	}
	f.removedImages = append(f.removedImages, id)
	f.images = slices.DeleteFunc(f.images, func(img docker.Image) bool { return img.ID == id })
	return nil
}

func (f *Fake) PullImage(context.Context, string) (io.ReadCloser, error) {
	if f.PullErr != nil {
		return nil, f.PullErr
	}
	return io.NopCloser(strings.NewReader(f.PullBody)), nil
}

func (f *Fake) LoadImage(_ context.Context, archive io.Reader) (io.ReadCloser, error) {
	if _, err := io.Copy(io.Discard, archive); err != nil {
		return nil, err
	}
	return io.NopCloser(strings.NewReader("")), nil
}

func (f *Fake) TagImage(_ context.Context, source, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, img := range f.images {
		if img.ID == source || slices.Contains(img.RepoTags, source) {
			f.images[i].RepoTags = append(f.images[i].RepoTags, target)
			return nil
		}
	}
	return docker.ErrNotFound
}
