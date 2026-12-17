package api_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
)

// writeApp writes <root>/<dir>/compose.yml for a service web whose image defaults to repo.
func writeApp(t *testing.T, root, dir, repo string, labels ...string) {
	t.Helper()
	content := "services:\n  web:\n    image: ${IMAGE_TAG:-" + repo + ":latest}\n"
	if len(labels) > 0 {
		content += "    labels:\n"
		for _, l := range labels {
			content += "      - " + l + "\n"
		}
	}
	if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, dir, "compose.yml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func postToken(t *testing.T, srv http.Handler, image string) (int, string) {
	t.Helper()
	w := doRequest(t, srv, http.MethodPost, "/auth/token", `{"image_name":"`+image+`"}`, "Bearer test-token")
	return w.Code, w.Body.String()
}

func TestAuthToken_FirstDeployFromTheAppsDir(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "shop", "registry.example.com/org/shop", "rollhook.allowed_repos=myorg/shop")
	claims := &oidcpkg.Claims{Repository: "myorg/shop", Ref: "refs/heads/main"}
	srv := newAuthTestServerApps(t, claims, dockertest.New(), root)

	code, body := postToken(t, srv, "shop")
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", code, body)
	}
	var out struct{ Token string }
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if got := tokenRepository(t, out.Token); got != "example.com/org/shop" {
		t.Errorf("registry token bound to %q, want example.com/org/shop", got)
	}
}

func TestAuthToken_AppsDirChecksAllowedReposAndRefs(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "shop", "registry.example.com/org/shop", "rollhook.allowed_repos=myorg/shop")
	writeApp(t, root, "bare", "registry.example.com/org/bare")
	writeApp(t, root, "pinned", "registry.example.com/org/pinned", "rollhook.allowed_repos=myorg/pinned", "rollhook.allowed_refs=refs/heads/prod")

	cases := []struct {
		name, repo, ref, image string
		want                   int
	}{
		{"repository not in allowed_repos", "attacker/shop", "refs/heads/main", "shop", http.StatusForbidden},
		{"file without labels", "myorg/bare", "refs/heads/main", "bare", http.StatusForbidden},
		{"ref not allowed", "myorg/shop", "refs/heads/feature", "shop", http.StatusForbidden},
		{"allowed_refs honoured", "myorg/pinned", "refs/heads/prod", "pinned", http.StatusOK},
		{"allowed_refs excludes main", "myorg/pinned", "refs/heads/main", "pinned", http.StatusForbidden},
		{"pull request", "myorg/shop", "refs/pull/1/merge", "shop", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newAuthTestServerApps(t, &oidcpkg.Claims{Repository: tc.repo, Ref: tc.ref}, dockertest.New(), root)
			if code, body := postToken(t, srv, tc.image); code != tc.want {
				t.Errorf("expected %d, got %d: %s", tc.want, code, body)
			}
		})
	}
}

func TestAuthToken_AppsDirTwoMatchesIs409(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "one", "registry.example.com/org-a/shop", "rollhook.allowed_repos=myorg/shop")
	writeApp(t, root, "two", "registry.example.com/org-b/shop", "rollhook.allowed_repos=myorg/shop")
	srv := newAuthTestServerApps(t, &oidcpkg.Claims{Repository: "myorg/shop", Ref: "refs/heads/main"}, dockertest.New(), root)
	if code, body := postToken(t, srv, "shop"); code != http.StatusConflict {
		t.Errorf("expected 409, got %d: %s", code, body)
	}
}

func TestAuthToken_RunningContainerWinsOverTheAppsDir(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "shop", "registry.example.com/org/shop", "rollhook.allowed_repos=myorg/from-file")
	cli := dockertest.New()
	cli.AddContainer(docker.Container{ID: "a", State: "running", Image: "registry.example.com/org/shop:1", Labels: map[string]string{
		"com.docker.compose.project":              "live",
		"com.docker.compose.service":              "web",
		"com.docker.compose.project.config_files": "/srv/live/compose.yml",
		"rollhook.allowed_repos":                  "myorg/from-container",
	}})
	if code, body := postToken(t, newAuthTestServerApps(t, &oidcpkg.Claims{Repository: "myorg/from-file", Ref: "refs/heads/main"}, cli, root), "shop"); code != http.StatusForbidden {
		t.Errorf("the file's allowed_repos must not apply: got %d: %s", code, body)
	}
	if code, body := postToken(t, newAuthTestServerApps(t, &oidcpkg.Claims{Repository: "myorg/from-container", Ref: "refs/heads/main"}, cli, root), "shop"); code != http.StatusOK {
		t.Errorf("the container's allowed_repos must apply: got %d: %s", code, body)
	}
}

func TestAuthToken_SymlinkOutOfTheAppsDirIsDenied(t *testing.T) {
	outside := t.TempDir()
	writeApp(t, outside, ".", "registry.example.com/org/evil", "rollhook.allowed_repos=attacker/evil")
	root := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "evil")); err != nil {
		t.Fatal(err)
	}
	srv := newAuthTestServerApps(t, &oidcpkg.Claims{Repository: "attacker/evil", Ref: "refs/heads/main"}, dockertest.New(), root)
	code, body := postToken(t, srv, "evil")
	if code != http.StatusForbidden || !strings.Contains(body, "service not found") {
		t.Errorf("expected service-not-found 403, got %d: %s", code, body)
	}
}

// A service that runs nothing has no current tag: the compose default is not what runs.
func TestDeploy_DryRunOfAFileServiceHasNoCurrentTag(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "shop", "registry.example.com/org/shop")
	srv, _, _ := fullServerApps(t, root)

	w := doRequest(t, srv, http.MethodPost, "/deploy?dry_run=true", `{"image_tag":"registry.example.com/org/shop:v2"}`, authHeader())
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Service string `json:"service"`
		Current string `json:"current"`
		Next    string `json:"next"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Service != "web" || out.Current != "" || out.Next != "v2" {
		t.Errorf("got %+v", out)
	}
}

func TestServices_AppsDirServiceIsNotDeployed(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "shop", "registry.example.com/org/shop", "rollhook.allowed_repos=myorg/shop")
	writeApp(t, root, "live", "registry.example.com/org/live")
	srv, store, cli := fullServerApps(t, root)
	_ = store
	cli.AddContainer(composeContainer("c1", "live", "web", filepath.Join(root, "live", "compose.yml"), "registry.example.com/org/live:1", "sha256:img", "running", 1, nil))

	var shop, live *api.Service
	list := getServices(t, srv, authHeader())
	for i := range list {
		switch list[i].Project {
		case "shop":
			shop = &list[i]
		case "live":
			live = &list[i]
		}
	}
	if shop == nil || shop.State != "not_deployed" || shop.Image != "registry.example.com/org/shop" || len(shop.Replicas) != 0 || shop.RollbackTo == nil {
		t.Errorf("shop = %+v", shop)
	}
	if live == nil || live.State == "not_deployed" {
		t.Errorf("a service with a container is not listed from its file: %+v", live)
	}
	if len(list) != 2 {
		t.Errorf("expected 2 services, got %d: %+v", len(list), list)
	}
}
