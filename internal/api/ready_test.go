package api_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/token"
)

// newReadyTestServer registers only RegisterReady against cli.
func newReadyTestServer(cli docker.API) http.Handler {
	r := chi.NewRouter()
	config := huma.DefaultConfig("RollHook", "test")
	config.DocsPath = ""
	humaAPI := humachi.New(r, config)
	api.RegisterReady(humaAPI, cli, testSecret)
	return r
}

// getReady issues a GET /ready, optionally authenticated, and returns the
// recorder. Assertions run against the HTTP response only — RegisterReady keeps
// package-level state for transition logging, so tests must not depend on the
// order they run in.
func getReady(t *testing.T, h http.Handler, authenticated bool) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/ready", nil)
	if authenticated {
		req.Header.Set("Authorization", accessHeader(token.Read))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// unreachableDockerClient is a daemon whose every ping fails the way a dead
// socket does — hermetic, no real daemon required.
func unreachableDockerClient(t *testing.T) docker.API {
	t.Helper()
	f := dockertest.New()
	f.Host = "tcp://127.0.0.1:1"
	f.PingErr = fmt.Errorf("%w at %s: connection refused", docker.ErrDaemonUnreachable, f.Host)
	return f
}

// fakeDockerClient is a daemon that answers every ping.
func fakeDockerClient(t *testing.T) docker.API {
	t.Helper()
	return dockertest.New()
}

func TestReady_DaemonUnreachable(t *testing.T) {
	w := getReady(t, newReadyTestServer(unreachableDockerClient(t)), false)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `"status":"docker_unreachable"`) {
		t.Errorf("expected status docker_unreachable, got: %s", body)
	}
	if !strings.Contains(body, `"docker":"unreachable"`) {
		t.Errorf("expected docker unreachable, got: %s", body)
	}
}

// The endpoint is public because a probe that needs a credential stops probing,
// but Traefik routes every path here — so the internal Docker endpoint and the
// raw connection error must never reach an anonymous caller.
func TestReady_AnonymousCallerGetsNoHostDetail(t *testing.T) {
	w := getReady(t, newReadyTestServer(unreachableDockerClient(t)), false)

	body := w.Body.String()
	if strings.Contains(body, "docker_host") || strings.Contains(body, "127.0.0.1:1") {
		t.Errorf("anonymous response leaked the docker host: %s", body)
	}
	if strings.Contains(body, "detail") {
		t.Errorf("anonymous response leaked the connection error: %s", body)
	}
}

func TestReady_AuthenticatedCallerGetsHostDetail(t *testing.T) {
	w := getReady(t, newReadyTestServer(unreachableDockerClient(t)), true)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `"docker_host":"tcp://127.0.0.1:1"`) {
		t.Errorf("expected docker_host for an authenticated caller, got: %s", body)
	}
	if !strings.Contains(body, `"detail"`) {
		t.Errorf("expected detail for an authenticated caller, got: %s", body)
	}
}

func TestReady_WhatIsNoReadTokenIsTreatedAsAnonymous(t *testing.T) {
	h := newReadyTestServer(unreachableDockerClient(t))
	for name, header := range map[string]string{
		"a wrong token":  "Bearer nope",
		"the secret":     "Bearer " + testSecret,
		"a deploy token": deployTokenHeader(),
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/ready", nil)
		req.Header.Set("Authorization", header)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)

		// Still answers — the probe must never be gated — but reveals nothing.
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: expected 503, got %d: %s", name, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "docker_host") {
			t.Errorf("%s must not unlock the docker host: %s", name, w.Body.String())
		}
	}
}

func TestReady_DaemonReachable(t *testing.T) {
	w := getReady(t, newReadyTestServer(fakeDockerClient(t)), false)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `"status":"ready"`) {
		t.Errorf("expected status ready, got: %s", body)
	}
	if !strings.Contains(body, `"docker":"ok"`) {
		t.Errorf("expected docker ok, got: %s", body)
	}
}
