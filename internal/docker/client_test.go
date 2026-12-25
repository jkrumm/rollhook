package docker

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/moby/moby/client"
)

// unreachableEngine points at a host nothing listens on — hermetic, no real
// Docker daemon required.
func unreachableEngine(t *testing.T) *Engine {
	t.Helper()
	e, err := newEngine(client.WithHost("tcp://127.0.0.1:1"))
	if err != nil {
		t.Fatalf("newEngine error: %v", err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

// stubEngine points at a stub daemon: handler answers every request except
// the version-negotiation ping.
func stubEngine(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *Engine {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.51")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	e, err := newEngine(client.WithHost(srv.URL))
	if err != nil {
		t.Fatalf("newEngine error: %v", err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func TestPing_DaemonUnreachable(t *testing.T) {
	e := unreachableEngine(t)

	err := e.Ping(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, ErrDaemonUnreachable) {
		t.Errorf("expected errors.Is(err, ErrDaemonUnreachable) to be true, got: %v", err)
	}
	if !strings.Contains(err.Error(), e.DaemonHost()) {
		t.Errorf("expected error to mention host %q, got: %v", e.DaemonHost(), err)
	}
}

func TestClassify(t *testing.T) {
	e := unreachableEngine(t)
	if err := e.classify(nil); err != nil {
		t.Errorf("expected nil, got: %v", err)
	}

	boom := errors.New("boom")
	got := e.classify(boom)
	if !errors.Is(got, boom) {
		t.Errorf("expected the original error to pass through, got: %v", got)
	}
	if errors.Is(got, ErrDaemonUnreachable) || errors.Is(got, ErrNotFound) || errors.Is(got, ErrConflict) {
		t.Error("an unclassified error must not carry a sentinel")
	}
}

func TestEngine_ListContainersMapsAndFilters(t *testing.T) {
	var gotFilters string
	e := stubEngine(t, func(w http.ResponseWriter, r *http.Request) {
		gotFilters = r.URL.Query().Get("filters")
		_, _ = w.Write([]byte(`[{"Id":"a","Names":["/web-1"],"Image":"ghcr.io/org/app:1","ImageID":"sha256:i","State":"running","Created":42,"Labels":{"k":"v"}}]`))
	})

	got, err := e.ListContainers(context.Background(), ListContainersOptions{All: true, Labels: []string{"k=v", "other"}})
	if err != nil {
		t.Fatalf("ListContainers: %v", err)
	}
	if len(got) != 1 || got[0].ID != "a" || got[0].Image != "ghcr.io/org/app:1" || got[0].ImageID != "sha256:i" ||
		got[0].State != "running" || got[0].Created != 42 || got[0].Labels["k"] != "v" || got[0].Names[0] != "/web-1" {
		t.Errorf("container not mapped: %+v", got)
	}
	if !strings.Contains(gotFilters, "k=v") || !strings.Contains(gotFilters, "other") {
		t.Errorf("label filters not sent: %q", gotFilters)
	}
}

func TestEngine_InspectContainerHealth(t *testing.T) {
	e := stubEngine(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/withcheck/json"):
			_, _ = w.Write([]byte(`{"Id":"withcheck","Config":{"Image":"ghcr.io/org/app:v1","Labels":{"k":"v"}},"State":{"Health":{"Status":"healthy"}}}`))
		case strings.HasSuffix(r.URL.Path, "/containers/nocheck/json"):
			_, _ = w.Write([]byte(`{"Id":"nocheck","Config":{},"State":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No such container"}`))
		}
	})
	ctx := context.Background()

	d, err := e.InspectContainer(ctx, "withcheck")
	if err != nil || d.Health != "healthy" || d.Labels["k"] != "v" || d.Image != "ghcr.io/org/app:v1" {
		t.Errorf("withcheck: %+v, %v", d, err)
	}
	d, err = e.InspectContainer(ctx, "nocheck")
	if err != nil || d.Health != "" {
		t.Errorf("a container without a healthcheck must report an empty Health: %+v, %v", d, err)
	}
	if _, err = e.InspectContainer(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a 404 must be ErrNotFound, got: %v", err)
	}
}

func TestEngine_StopAndRemoveAreIdempotent(t *testing.T) {
	e := stubEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/stop") {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No such container"}`))
	})
	ctx := context.Background()
	if err := e.StopContainer(ctx, "a"); err != nil {
		t.Errorf("an already-stopped container (304) is success, got: %v", err)
	}
	if err := e.RemoveContainer(ctx, "a"); err != nil {
		t.Errorf("an already-removed container (404) is success, got: %v", err)
	}
}

func TestEngine_RemoveImageClassifiesErrors(t *testing.T) {
	status := http.StatusConflict
	e := stubEngine(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"message":"nope"}`))
	})
	ctx := context.Background()

	if err := e.RemoveImage(ctx, "img"); !errors.Is(err, ErrConflict) {
		t.Errorf("a 409 must be ErrConflict, got: %v", err)
	}
	status = http.StatusNotFound
	if err := e.RemoveImage(ctx, "img"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a 404 must be ErrNotFound, got: %v", err)
	}
}

func TestEngine_ListImagesWithoutRepositoryListsEveryImage(t *testing.T) {
	var gotFilters string
	e := stubEngine(t, func(w http.ResponseWriter, r *http.Request) {
		gotFilters = r.URL.Query().Get("filters")
		_, _ = w.Write([]byte(`[{"Id":"sha256:a","RepoTags":["app:v1"]},{"Id":"sha256:b","RepoTags":["other:v1"]}]`))
	})

	got, err := e.ListImages(context.Background(), "")
	if err != nil {
		t.Fatalf("ListImages: %v", err)
	}
	if len(got) != 2 {
		t.Errorf("want both images, got %+v", got)
	}
	if strings.Contains(gotFilters, "reference") {
		t.Errorf("a reference filter was sent for no repository: %q", gotFilters)
	}
}

func TestEngine_ListImagesFiltersByRepository(t *testing.T) {
	var gotFilters string
	e := stubEngine(t, func(w http.ResponseWriter, r *http.Request) {
		gotFilters = r.URL.Query().Get("filters")
		_, _ = w.Write([]byte(`[{"Id":"sha256:a","RepoTags":["app:v1"],"Created":7}]`))
	})

	got, err := e.ListImages(context.Background(), "app")
	if err != nil {
		t.Fatalf("ListImages: %v", err)
	}
	if len(got) != 1 || got[0].ID != "sha256:a" || got[0].Created != 7 || got[0].RepoTags[0] != "app:v1" {
		t.Errorf("image not mapped: %+v", got)
	}
	if !strings.Contains(gotFilters, "reference") || !strings.Contains(gotFilters, "app") {
		t.Errorf("reference filter not sent: %q", gotFilters)
	}
}

func TestEngine_PullImage(t *testing.T) {
	var gotImage, gotTag, gotAuth string
	status, body := http.StatusOK, `{"status":"Pull complete"}`+"\n"
	e := stubEngine(t, func(w http.ResponseWriter, r *http.Request) {
		gotImage, gotTag = r.URL.Query().Get("fromImage"), r.URL.Query().Get("tag")
		gotAuth = r.Header.Get("X-Registry-Auth")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	ctx := context.Background()

	stream, err := e.PullImage(ctx, "ghcr.io/org/app:v1", "credentials")
	if err != nil {
		t.Fatalf("PullImage: %v", err)
	}
	got, err := io.ReadAll(stream)
	_ = stream.Close()
	if err != nil || string(got) != body {
		t.Errorf("stream = %q, %v; want %q", got, err, body)
	}
	if gotImage != "ghcr.io/org/app" || gotTag != "v1" || gotAuth != "credentials" {
		t.Errorf("request: image %q, tag %q, auth %q", gotImage, gotTag, gotAuth)
	}

	status, body = http.StatusNotFound, `{"message":"No such image"}`
	if _, err := e.PullImage(ctx, "ghcr.io/org/app:gone", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("a 404 must be ErrNotFound, got: %v", err)
	}
}
