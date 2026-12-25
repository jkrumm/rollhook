// Package receiver is the push half of the OCI distribution API, served straight
// into the Docker daemon: a "docker push" lands the image in Docker, and nothing
// is ever served back. Blobs are kept on disk only until the image is loaded and
// then as a bounded cache (see store.go).
//
// The routes are GET /v2/ (ping and auth), blob uploads (POST, PATCH, PUT), HEAD of
// a blob this repository pushed, and PUT of a manifest. A PUT of a manifest by tag
// loads the image into Docker before it answers 201. Every other request is 404.
package receiver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/state"
)

// Loader is what the receiver asks of Docker: docker.API satisfies it. LoadImage's
// returned stream is the daemon's NDJSON answer; the caller closes it. ListImages finds
// the image a tag names; the rest the image a reused tag left behind.
type Loader interface {
	docker.ImageRemover
	ListImages(ctx context.Context, repo string) ([]docker.Image, error)
	LoadImage(ctx context.Context, archive io.Reader) (io.ReadCloser, error)
}

// Config is what New needs.
type Config struct {
	// Dir holds the blob cache and the uploads; it must be on one filesystem.
	Dir string
	// Secret is the key every token is verified with.
	Secret string
	// PublicURL is ROLLHOOK_URL, required. Its host is the host of every pushed reference.
	PublicURL string
	Loader    Loader
	// Now is the clock of the cache rules and token expiry; time.Now when nil.
	Now func() time.Time
	// OS and Arch are the platform of the Docker host; the runtime's when empty.
	OS, Arch string
}

// Receiver is the http.Handler for /v2/.
type Receiver struct {
	secret     string
	publicHost string
	loader     Loader
	now        func() time.Time
	os, arch   string
	store      *store
	loadMu     sync.Mutex // one load at a time

	gate     sync.Mutex    // guards the three fields below
	stopping bool          // set by Drain: no new upload and no new load
	active   int           // requests being served
	idle     chan struct{} // closed when active reaches 0 while Drain waits
}

// New prepares the cache directory, deletes uploads left over from earlier runs
// and returns the handler.
func New(cfg Config) (*Receiver, error) {
	switch {
	case cfg.Secret == "":
		return nil, errors.New("receiver: secret is required")
	case cfg.Loader == nil:
		return nil, errors.New("receiver: loader is required")
	case cfg.Dir == "":
		return nil, errors.New("receiver: dir is required")
	case !config.ValidHost(hostOfURL(cfg.PublicURL)):
		return nil, errors.New("receiver: public URL is required and needs a plain host")
	}
	rc := &Receiver{
		secret:     cfg.Secret,
		publicHost: hostOfURL(cfg.PublicURL),
		loader:     cfg.Loader,
		now:        cfg.Now,
		os:         cfg.OS,
		arch:       cfg.Arch,
	}
	if rc.now == nil {
		rc.now = time.Now
	}
	if rc.os == "" {
		rc.os = runtime.GOOS
	}
	if rc.arch == "" {
		rc.arch = runtime.GOARCH
	}
	st, err := newStore(cfg.Dir, rc.now)
	if err != nil {
		return nil, fmt.Errorf("receiver: %w", err)
	}
	rc.store = st
	st.sweepUploads(rc.now())
	return rc, nil
}

type routeKind int

const (
	routeNone      routeKind = iota
	routePing                // /v2/
	routeUploadNew           // /v2/<name>/blobs/uploads/
	routeUpload              // /v2/<name>/blobs/uploads/<id>
	routeBlob                // /v2/<name>/blobs/<digest>
	routeManifest            // /v2/<name>/manifests/<reference>
)

type route struct {
	kind routeKind
	name string
	ref  string // upload id, digest or manifest reference
}

// parseRoute reads a /v2/ path from its end, because a repository name may itself
// hold a segment such as "blobs". The name is validated later, after auth.
func parseRoute(path string) route {
	rest, ok := strings.CutPrefix(path, "/v2")
	if !ok {
		return route{}
	}
	if rest == "" || rest == "/" {
		return route{kind: routePing}
	}
	rest, ok = strings.CutPrefix(rest, "/")
	if !ok {
		return route{}
	}
	p := strings.Split(strings.TrimSuffix(rest, "/"), "/")
	n := len(p)
	switch {
	case n >= 4 && p[n-3] == "blobs" && p[n-2] == "uploads":
		return route{routeUpload, strings.Join(p[:n-3], "/"), p[n-1]}
	case n >= 3 && p[n-2] == "blobs" && p[n-1] == "uploads":
		return route{routeUploadNew, strings.Join(p[:n-2], "/"), ""}
	case n >= 3 && p[n-2] == "blobs":
		return route{routeBlob, strings.Join(p[:n-2], "/"), p[n-1]}
	case n >= 3 && p[n-2] == "manifests":
		return route{routeManifest, strings.Join(p[:n-2], "/"), p[n-1]}
	}
	return route{}
}

var (
	// An OCI repository name: lower-case components joined by "/", separators never
	// adjacent, so a ".." or a leading dot cannot occur.
	namePattern = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*$`)
	tagPattern  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
)

func validName(name string) bool { return len(name) <= 255 && namePattern.MatchString(name) }

func validTag(tag string) bool { return tagPattern.MatchString(tag) && !strings.Contains(tag, "..") }

// enter counts a request as being served. During a drain a request that would
// start an upload or a load is refused; one that continues an upload or only reads
// is let in, so a push that began before the signal can finish its blobs.
func (rc *Receiver) enter(fresh bool) bool {
	rc.gate.Lock()
	defer rc.gate.Unlock()
	if rc.stopping && fresh {
		return false
	}
	rc.active++
	return true
}

func (rc *Receiver) leave() {
	rc.gate.Lock()
	defer rc.gate.Unlock()
	rc.active--
	if rc.active == 0 && rc.idle != nil {
		close(rc.idle)
		rc.idle = nil
	}
}

// Drain refuses new uploads and loads from now on (503 with Retry-After) and
// waits up to timeout for the requests being served to finish. It reports whether
// they did; it may be called again to wait once more.
func (rc *Receiver) Drain(timeout time.Duration) bool {
	rc.gate.Lock()
	rc.stopping = true
	if rc.active == 0 {
		rc.gate.Unlock()
		return true
	}
	if rc.idle == nil {
		rc.idle = make(chan struct{})
	}
	idle := rc.idle
	rc.gate.Unlock()

	select {
	case <-idle:
		return true
	case <-time.After(timeout):
		return false
	}
}

// TracedRequest reports whether a request to the receiver gets a span: the PUT of a
// manifest by tag, the one request of a push that loads the image. A blob chunk,
// a ping or a manifest by digest does not, so a push is one span and not hundreds.
func TracedRequest(r *http.Request) bool {
	rt := parseRoute(r.URL.Path)
	return rt.kind == routeManifest && r.Method == http.MethodPut && validTag(rt.ref)
}

func (rc *Receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt := parseRoute(r.URL.Path)
	fresh := (rt.kind == routeUploadNew && r.Method == http.MethodPost) ||
		(rt.kind == routeManifest && r.Method == http.MethodPut)
	if !rc.enter(fresh) {
		w.Header().Set("Retry-After", state.RetryAfterSeconds)
		writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "the server is shutting down: retry shortly")
		return
	}
	defer rc.leave()

	// The scope of a token is the whole reference path, host included. A request
	// that is no route can only be answered to a push-scope access token.
	repository := "\x00"
	switch rt.kind {
	case routePing:
		repository = ""
	case routeNone:
	default:
		repository = rc.publicHost + "/" + rt.name
	}
	switch result, message := rc.authenticate(r, repository); result {
	case authMissing:
		writeUnauthorized(w, message)
		return
	case authForbidden:
		writeError(w, http.StatusForbidden, "DENIED", message)
		return
	}

	if rt.kind != routePing && rt.kind != routeNone {
		if !validName(rt.name) {
			writeError(w, http.StatusBadRequest, "NAME_INVALID", "invalid repository name")
			return
		}
	}

	switch {
	case rt.kind == routePing && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	case rt.kind == routeUploadNew && r.Method == http.MethodPost:
		rc.startUpload(w, r, repository, rt.name)
	case rt.kind == routeUpload && r.Method == http.MethodPatch:
		rc.patchUpload(w, r, rt.name, rt.ref)
	case rt.kind == routeUpload && r.Method == http.MethodPut:
		rc.finishUpload(w, r, repository, rt.name, rt.ref)
	case rt.kind == routeBlob && r.Method == http.MethodHead:
		rc.headBlob(w, repository, rt.ref)
	case rt.kind == routeManifest && r.Method == http.MethodPut:
		rc.putManifest(w, r, repository, rt.name, rt.ref)
	default:
		writeError(w, http.StatusNotFound, "UNSUPPORTED", "this registry accepts pushes only")
	}
}

type ociError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  any    `json:"detail"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []ociError{{Code: code, Message: message}}})
}

func writeUnauthorized(w http.ResponseWriter, message string) {
	if message == "" {
		message = "authentication required"
	}
	w.Header().Set("WWW-Authenticate", `Basic realm="RollHook Registry"`)
	writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", message)
}
