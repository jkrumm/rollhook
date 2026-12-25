package docker

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

// Engine is the Docker daemon behind API: the one place that speaks the Moby
// client library. Every error it returns is classified (ErrDaemonUnreachable,
// ErrNotFound, ErrConflict) so callers never inspect library error types.
type Engine struct {
	cli *client.Client
}

var _ API = (*Engine)(nil)

// NewClient creates an Engine from DOCKER_HOST env or the default socket. The
// client negotiates the API version on its first request; DOCKER_API_VERSION
// pins one. The caller is responsible for closing it.
func NewClient() (*Engine, error) {
	return newEngine(client.FromEnv)
}

func newEngine(opts ...client.Opt) (*Engine, error) {
	cli, err := client.New(append([]client.Opt{client.WithTraceOptions(traceOptions()...)}, opts...)...)
	if err != nil {
		return nil, err
	}
	return &Engine{cli: cli}, nil
}

// Close releases the client's connections; there is nothing to do about a failure.
func (e *Engine) Close() { _ = e.cli.Close() }

// DaemonHost returns the Docker API endpoint being dialled.
func (e *Engine) DaemonHost() string { return e.cli.DaemonHost() }

// classify tags a client error with the sentinel callers branch on:
// transport-level failures with ErrDaemonUnreachable (and the endpoint dialled),
// well-formed 404 and 409 responses with ErrNotFound and ErrConflict. client.IsErrConnectionFailed
// matches by type (errors.As), so it survives wrapping from the client's transport.
// Other errors pass through untouched.
func (e *Engine) classify(err error) error {
	switch {
	case err == nil:
		return nil
	case client.IsErrConnectionFailed(err):
		return fmt.Errorf("%w at %s: %w", ErrDaemonUnreachable, e.cli.DaemonHost(), err)
	case cerrdefs.IsNotFound(err):
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case cerrdefs.IsConflict(err):
		return fmt.Errorf("%w: %w", ErrConflict, err)
	}
	return err
}

// Ping is the cheapest possible call against the API — no container or image
// state is touched — which makes it safe to poll from a readiness probe.
func (e *Engine) Ping(ctx context.Context) error {
	_, err := e.cli.Ping(ctx, client.PingOptions{})
	return e.classify(err)
}

// Platform reads the daemon's os/arch from /version.
func (e *Engine) Platform(ctx context.Context) (string, error) {
	res, err := e.cli.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		return "", e.classify(err)
	}
	return platformName(res.Os, res.Arch), nil
}

// platformName is the Docker platform name of a daemon's os and arch, "" when either is missing.
func platformName(os, arch string) string {
	switch arch {
	case "x86_64":
		arch = "amd64"
	case "aarch64":
		arch = "arm64"
	}
	if os == "" || arch == "" {
		return ""
	}
	return os + "/" + arch
}

func (e *Engine) ListContainers(ctx context.Context, opts ListContainersOptions) ([]Container, error) {
	filters := client.Filters{}
	for _, l := range opts.Labels {
		filters.Add("label", l)
	}
	res, err := e.cli.ContainerList(ctx, client.ContainerListOptions{All: opts.All, Filters: filters})
	if err != nil {
		return nil, e.classify(err)
	}
	out := make([]Container, len(res.Items))
	for i, c := range res.Items {
		out[i] = Container{
			ID: c.ID, Names: c.Names, Image: c.Image, ImageID: c.ImageID,
			State: string(c.State), Labels: c.Labels, Created: c.Created,
		}
	}
	return out, nil
}

func (e *Engine) InspectContainer(ctx context.Context, id string) (ContainerDetail, error) {
	res, err := e.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return ContainerDetail{}, e.classify(err)
	}
	detail := ContainerDetail{ID: res.Container.ID}
	if res.Container.Config != nil {
		detail.Labels = res.Container.Config.Labels
		detail.Image = res.Container.Config.Image
		if t := res.Container.Config.StopTimeout; t != nil && *t > 0 {
			detail.StopTimeout = time.Duration(*t) * time.Second
		}
	}
	if res.Container.State != nil {
		detail.State = string(res.Container.State.Status)
		detail.ExitCode = res.Container.State.ExitCode
		if h := res.Container.State.Health; h != nil {
			detail.Health = string(h.Status)
			if n := len(h.Log); n > 0 && h.Log[n-1] != nil {
				detail.HealthOutput = h.Log[n-1].Output
			}
		}
		// An unparseable or never-started time stays zero.
		if at, err := time.Parse(time.RFC3339Nano, res.Container.State.StartedAt); err == nil && at.Unix() > 0 {
			detail.StartedAt = at
		}
	}
	return detail, nil
}

// ContainerLogs reads the last tail lines of a container's output. The daemon
// multiplexes stdout and stderr unless the container has a TTY, so the stream
// is demultiplexed first; a TTY container's stream is already plain.
func (e *Engine) ContainerLogs(ctx context.Context, id string, tail int) ([]byte, error) {
	rc, err := e.cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(tail),
	})
	if err != nil {
		return nil, e.classify(err)
	}
	defer rc.Close()

	insp, err := e.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return nil, e.classify(err)
	}
	var buf bytes.Buffer
	if insp.Container.Config != nil && insp.Container.Config.Tty {
		_, err = io.Copy(&buf, rc)
	} else {
		_, err = stdcopy.StdCopy(&buf, &buf, rc)
	}
	if err != nil {
		return buf.Bytes(), e.classify(err)
	}
	return buf.Bytes(), nil
}

// StopContainer treats an already-stopped container (304) as success.
func (e *Engine) StopContainer(ctx context.Context, id string) error {
	_, err := e.cli.ContainerStop(ctx, id, client.ContainerStopOptions{})
	if err != nil && !cerrdefs.IsNotModified(err) {
		return e.classify(err)
	}
	return nil
}

// RemoveContainer treats an already-removed container (404) as success.
func (e *Engine) RemoveContainer(ctx context.Context, id string) error {
	_, err := e.cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return e.classify(err)
	}
	return nil
}

func (e *Engine) InspectImage(ctx context.Context, ref string) (ImageDetail, error) {
	res, err := e.cli.ImageInspect(ctx, ref)
	if err != nil {
		return ImageDetail{}, e.classify(err)
	}
	return ImageDetail{ID: res.ID, RepoTags: res.RepoTags, RepoDigests: res.RepoDigests}, nil
}

func (e *Engine) ListImages(ctx context.Context, repo string) ([]Image, error) {
	filters := client.Filters{}
	if repo != "" {
		filters = filters.Add("reference", repo)
	}
	res, err := e.cli.ImageList(ctx, client.ImageListOptions{All: true, Filters: filters})
	if err != nil {
		return nil, e.classify(err)
	}
	out := make([]Image, len(res.Items))
	for i, img := range res.Items {
		out[i] = Image{ID: img.ID, RepoTags: img.RepoTags, RepoDigests: img.RepoDigests, Created: img.Created}
	}
	return out, nil
}

// RemoveImage never forces: an image in use is reported as ErrConflict.
func (e *Engine) RemoveImage(ctx context.Context, id string) error {
	_, err := e.cli.ImageRemove(ctx, id, client.ImageRemoveOptions{PruneChildren: true})
	return e.classify(err)
}

func (e *Engine) PullImage(ctx context.Context, ref, registryAuth string) (io.ReadCloser, error) {
	resp, err := e.cli.ImagePull(ctx, ref, client.ImagePullOptions{RegistryAuth: registryAuth})
	if err != nil {
		return nil, e.classify(err)
	}
	return resp, nil
}

func (e *Engine) LoadImage(ctx context.Context, archive io.Reader) (io.ReadCloser, error) {
	resp, err := e.cli.ImageLoad(ctx, archive, client.ImageLoadWithQuiet(true))
	if err != nil {
		return nil, e.classify(err)
	}
	return resp, nil
}

func (e *Engine) TagImage(ctx context.Context, source, target string) error {
	_, err := e.cli.ImageTag(ctx, client.ImageTagOptions{Source: source, Target: target})
	return e.classify(err)
}
