package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jkrumm/rollhook/internal/api"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/middleware"
	"github.com/jkrumm/rollhook/internal/token"
)

func TestWhoami_Platform(t *testing.T) {
	srv, cli := whoamiServer(t)
	get := func() string {
		w := doRequest(t, srv, http.MethodGet, "/whoami", "", accessHeader(token.Read))
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	cli.OSArch = "linux/arm64"
	if body := get(); !strings.Contains(body, `"platform":"linux/arm64"`) {
		t.Errorf("platform missing: %s", body)
	}
	cli.PingErr = dockerpkg.ErrDaemonUnreachable
	if body := get(); strings.Contains(body, "platform") {
		t.Errorf("platform of a silent daemon: %s", body)
	}
}

func whoamiServer(t *testing.T) (http.Handler, *dockertest.Fake) {
	t.Helper()
	r := chi.NewRouter()
	humaAPI := humachi.New(r, huma.DefaultConfig("RollHook", "test"))
	humaAPI.UseMiddleware(middleware.HumaAuth(humaAPI, testSecret, nil))
	cli := dockertest.New()
	api.RegisterWhoami(humaAPI, cli)
	return r, cli
}

func TestWhoami(t *testing.T) {
	srv, _, _ := fullServer(t)
	for _, tc := range []struct {
		name, auth, kind, scope, holder string
		status                          int
	}{
		{"the secret is no token", "Bearer " + testSecret, "", "", "", http.StatusUnauthorized},
		{"read token", accessHeader(token.Read), "access", "read", "test", http.StatusOK},
		{"operate token", accessHeader(token.Operate), "access", "operate", "test", http.StatusOK},
		{"push token", accessHeader(token.Push), "access", "push", "test", http.StatusOK},
		{"deploy token", deployTokenHeader(), "", "", "", http.StatusForbidden},
		{"wrong token", "Bearer nope", "", "", "", http.StatusUnauthorized},
		{"no token", "", "", "", "", http.StatusUnauthorized},
	} {
		w := doRequest(t, srv, http.MethodGet, "/whoami", "", tc.auth)
		if w.Code != tc.status {
			t.Errorf("%s: status %d, want %d: %s", tc.name, w.Code, tc.status, w.Body.String())
			continue
		}
		if tc.status != http.StatusOK {
			continue
		}
		var got struct{ Kind, Scope, Name string }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v: %s", tc.name, err, w.Body.String())
		}
		if got.Kind != tc.kind || got.Scope != tc.scope || got.Name != tc.holder {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
}
