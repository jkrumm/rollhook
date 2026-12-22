package docker

import (
	"context"
	"errors"
	"io"
	"time"
)

// API is every call RollHook makes against the Docker daemon, in plain types.
// Engine is the production implementation; tests use dockertest.Fake. Methods
// return errors classified with ErrDaemonUnreachable, ErrNotFound or ErrConflict
// where those apply. Only this package imports the Moby client library.
type API interface {
	// DaemonHost is the API endpoint being dialled, for log lines and /ready.
	DaemonHost() string
	Ping(ctx context.Context) error
	// Platform is the daemon's os/arch in Docker's platform names, e.g. "linux/arm64", read from /version: a socket
	// proxy blocks /info by default.
	Platform(ctx context.Context) (string, error)

	// ListContainers returns running containers, or every container with All.
	ListContainers(ctx context.Context, opts ListContainersOptions) ([]Container, error)
	InspectContainer(ctx context.Context, id string) (ContainerDetail, error)
	// ContainerLogs returns the last tail lines of the container's stdout and
	// stderr, merged, in the order the daemon holds them.
	ContainerLogs(ctx context.Context, id string, tail int) ([]byte, error)
	// StopContainer treats an already-stopped container as success.
	StopContainer(ctx context.Context, id string) error
	// RemoveContainer treats an already-removed container as success.
	RemoveContainer(ctx context.Context, id string) error

	InspectImage(ctx context.Context, ref string) (ImageDetail, error)
	// ListImages returns every local image carrying a tag of repository repo, or every local image when repo is empty.
	ListImages(ctx context.Context, repo string) ([]Image, error)
	// RemoveImage never forces: an image in use returns ErrConflict.
	RemoveImage(ctx context.Context, id string) error
	// PullImage returns the daemon's NDJSON progress stream; the caller closes it.
	PullImage(ctx context.Context, ref, registryAuth string) (io.ReadCloser, error)
	// LoadImage loads a docker-save archive and returns the daemon's NDJSON
	// stream; the caller closes it.
	LoadImage(ctx context.Context, archive io.Reader) (io.ReadCloser, error)
	TagImage(ctx context.Context, source, target string) error
}

// ListContainersOptions narrows ListContainers.
type ListContainersOptions struct {
	// All includes containers in every state, not only the running ones.
	All bool
	// Labels keeps containers carrying every entry, each "key" or "key=value".
	Labels []string
}

// Container is one entry of the daemon's container list.
type Container struct {
	ID      string
	Names   []string
	Image   string // the reference the container was created from
	ImageID string
	State   string // running, exited, created, dead, ...
	Labels  map[string]string
	Created int64 // unix seconds
}

// ContainerDetail is what an inspect adds to the list entry.
type ContainerDetail struct {
	ID     string
	Labels map[string]string
	// Image is the reference the container was created from (Config.Image). It
	// keeps the repository and tag when the container list shows a bare image ID
	// because the tag has since moved to another image.
	Image string
	// Health is the HEALTHCHECK status (starting, healthy, unhealthy); empty when
	// the container defines no healthcheck.
	Health string
	// StartedAt is when the container last started; zero when it never did.
	StartedAt time.Time
	// State is the container's state: created, running, restarting, exited, dead, ...
	State string
	// ExitCode is the exit code of the last run; meaningful once State is exited or dead.
	ExitCode int
	// HealthOutput is the output of the container's last healthcheck run; empty
	// when it ran none.
	HealthOutput string
	// StopTimeout is the container's own stop grace (compose's stop_grace_period); zero when
	// the container sets none and the daemon's default applies.
	StopTimeout time.Duration
}

// Image is one entry of the daemon's image list.
type Image struct {
	ID          string
	RepoTags    []string
	RepoDigests []string // "repo@sha256:..." of every registry manifest this image is known by
	Created     int64    // unix seconds
}

// ImageDetail is the result of inspecting one image.
type ImageDetail struct {
	ID          string
	RepoTags    []string
	RepoDigests []string
}

var (
	// ErrDaemonUnreachable marks an error as "the Docker API endpoint could not be
	// reached at all" — a host-side fault (wrong DOCKER_HOST, socket proxy gone,
	// socket not mounted) — as distinct from a well-formed API response that simply
	// did not contain what we looked for. The two need different operator
	// responses, so callers pick status codes and messages via errors.Is.
	ErrDaemonUnreachable = errors.New("docker daemon unreachable")
	// ErrNotFound marks a well-formed 404 from the daemon.
	ErrNotFound = errors.New("not found")
	// ErrConflict marks a well-formed 409 from the daemon, e.g. an image in use.
	ErrConflict = errors.New("conflict")
)
