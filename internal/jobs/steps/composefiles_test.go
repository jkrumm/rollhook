package steps_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// appCompose is a service named web whose image defaults to repo.
func appCompose(repo string, labels ...string) string {
	out := "services:\n  web:\n    image: ${IMAGE_TAG:-" + repo + ":latest}\n"
	if len(labels) > 0 {
		out += "    labels:\n"
		for _, l := range labels {
			out += "      - " + l + "\n"
		}
	}
	return out
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func discoverFromFiles(t *testing.T, appsDir, image string, target steps.Target) (*steps.DiscoveryResult, error) {
	t.Helper()
	return steps.Discover(context.Background(), dockertest.New(), image+":latest", target, appsDir)
}

func TestDiscover_FileServiceFoundByEachFileName(t *testing.T) {
	for _, name := range []string{"compose.yml", "compose.yaml", "docker-compose.yml", "docker-compose.yaml"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "shop", name), appCompose("ghcr.io/org/shop", "rollhook.allowed_repos=org/shop"))

			got, err := discoverFromFiles(t, root, "shop", steps.Target{})
			if err != nil {
				t.Fatal(err)
			}
			if got.ComposePath != filepath.Join(root, "shop", name) || !got.FromFile || got.Project != "shop" || got.Service != "web" || got.Image != "ghcr.io/org/shop" {
				t.Errorf("got %+v", got)
			}
			if got.Labels["rollhook.allowed_repos"] != "org/shop" {
				t.Errorf("labels = %v", got.Labels)
			}
		})
	}
}

func TestDiscover_FileInTheAppsDirItself(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "compose.yml"), appCompose("ghcr.io/org/shop"))
	got, err := discoverFromFiles(t, root, "ghcr.io/org/shop", steps.Target{})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Base(root); got.Project != want { // t.TempDir's leaf is digits, which Compose keeps as they are
		t.Errorf("project = %q, want %q", got.Project, want)
	}
}

func TestDiscover_ProjectNameFromTheFileOrTheDirectory(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "My_Shop"), "") // a file, not a directory: ignored
	writeFile(t, filepath.Join(root, "dir-named", "compose.yml"), "name: declared\n"+appCompose("ghcr.io/org/a"))
	writeFile(t, filepath.Join(root, "My.Shop", "compose.yml"), appCompose("ghcr.io/org/b"))

	a, err := discoverFromFiles(t, root, "a", steps.Target{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Project != "declared" {
		t.Errorf("name: project = %q, want declared", a.Project)
	}
	b, err := discoverFromFiles(t, root, "b", steps.Target{})
	if err != nil {
		t.Fatal(err)
	}
	if b.Project != "myshop" { // Compose lowercases the directory name and drops characters it does not allow
		t.Errorf("directory project = %q, want myshop", b.Project)
	}
}

func TestDiscover_TwoFilesWithTheImageAreAmbiguous(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "one", "compose.yml"), appCompose("ghcr.io/org/shop"))
	writeFile(t, filepath.Join(root, "two", "compose.yml"), appCompose("ghcr.io/org/shop"))

	_, err := discoverFromFiles(t, root, "shop", steps.Target{})
	if !errors.Is(err, steps.ErrAmbiguousImage) {
		t.Fatalf("err = %v, want ErrAmbiguousImage", err)
	}
	got, err := discoverFromFiles(t, root, "shop", steps.Target{Project: "two"})
	if err != nil || got.Project != "two" {
		t.Errorf("target should select one: %+v, %v", got, err)
	}
}

func TestDiscover_TwoRepositoriesWithTheBaseNameAreAmbiguous(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "one", "compose.yml"), appCompose("ghcr.io/org-a/shop"))
	writeFile(t, filepath.Join(root, "two", "compose.yml"), appCompose("ghcr.io/org-b/shop"))

	if _, err := discoverFromFiles(t, root, "shop", steps.Target{}); !errors.Is(err, steps.ErrAmbiguousImage) {
		t.Fatalf("err = %v, want ErrAmbiguousImage", err)
	}
	if got, err := discoverFromFiles(t, root, "ghcr.io/org-b/shop", steps.Target{}); err != nil || got.Project != "two" {
		t.Errorf("full name should select one: %+v, %v", got, err)
	}
}

func TestDiscover_FileWithoutDeployableImageIsIgnored(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "plain", "compose.yml"), "services:\n  web:\n    image: ghcr.io/org/shop:1\n")
	writeFile(t, filepath.Join(root, "nodefault", "compose.yml"), "services:\n  web:\n    image: ${IMAGE_TAG}\n")
	if _, err := discoverFromFiles(t, root, "shop", steps.Target{}); !errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("err = %v, want ErrServiceNotFound", err)
	}
}

func TestDiscover_UnreadableFileDoesNotHideTheOthers(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "broken", "compose.yml"), "services: [not, a, map\n")
	writeFile(t, filepath.Join(root, "shop", "compose.yml"), appCompose("ghcr.io/org/shop"))
	if _, err := discoverFromFiles(t, root, "shop", steps.Target{}); err != nil {
		t.Fatal(err)
	}
}

func TestDiscover_NoAppsDirBehavesAsBefore(t *testing.T) {
	_, err := discoverFromFiles(t, "", "shop", steps.Target{})
	if !errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("err = %v, want ErrServiceNotFound", err)
	}
}

func TestDiscover_RunningContainerWinsOverTheFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "shop", "compose.yml"), appCompose("ghcr.io/org/shop", "rollhook.allowed_repos=from/file"))
	cli := dockertest.New()
	cli.AddContainer(docker.Container{ID: "abc", State: "running", Image: "ghcr.io/org/shop:1", Names: []string{"/abc"}, Labels: map[string]string{
		"com.docker.compose.project":              "live",
		"com.docker.compose.service":              "web",
		"com.docker.compose.project.config_files": "/srv/live/compose.yml",
		"rollhook.allowed_repos":                  "from/container",
	}})
	got, err := steps.Discover(context.Background(), cli, "shop:latest", steps.Target{}, root)
	if err != nil {
		t.Fatal(err)
	}
	if got.Project != "live" || got.ComposePath != "/srv/live/compose.yml" || got.Labels["rollhook.allowed_repos"] != "from/container" {
		t.Errorf("a running container must win: %+v", got)
	}
}

func TestDiscover_SymlinkOutOfTheAppsDirIsNotFollowed(t *testing.T) {
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "compose.yml"), appCompose("ghcr.io/org/evil", "rollhook.allowed_repos=attacker/evil"))
	root := t.TempDir()
	// a compose file that is a symlink out, and a directory that is one
	writeFile(t, filepath.Join(root, "filelink", ".keep"), "")
	if err := os.Symlink(filepath.Join(outside, "compose.yml"), filepath.Join(root, "filelink", "compose.yml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if _, err := discoverFromFiles(t, root, "evil", steps.Target{}); !errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("err = %v, want ErrServiceNotFound", err)
	}
}

func TestDiscover_SymlinkInsideTheAppsDirIsFollowed(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "real", "compose.yml"), appCompose("ghcr.io/org/shop"))
	if err := os.Symlink(filepath.Join(root, "real", "compose.yml"), filepath.Join(root, "alias.yml")); err != nil {
		t.Fatal(err)
	}
	if _, err := discoverFromFiles(t, root, "shop", steps.Target{}); err != nil {
		t.Fatal(err)
	}
}

// The container sees the apps directory at the configured path, so a symlinked directory must not leak its target path.
func TestDiscover_SymlinkedAppsDirKeepsTheConfiguredPath(t *testing.T) {
	target := t.TempDir()
	writeFile(t, filepath.Join(target, "shop", "compose.yml"), appCompose("ghcr.io/org/shop"))
	link := filepath.Join(t.TempDir(), "stacks")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	got, err := discoverFromFiles(t, link, "shop", steps.Target{})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(link, "shop", "compose.yml"); got.ComposePath != want {
		t.Errorf("ComposePath = %q, want %q", got.ComposePath, want)
	}
}

// A plain image line needs no IMAGE_TAG: the allowed_repos label marks the service, and the file's image is what runs.
func TestDiscover_PlainImageWithTheLabelIsFound(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "shop", "compose.yml"), "services:\n  web:\n    image: ghcr.io/org/shop:1\n    labels:\n      - rollhook.allowed_repos=org/shop\n")
	got, err := discoverFromFiles(t, root, "ghcr.io/org/shop", steps.Target{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Service != "web" || got.ImageRef != "ghcr.io/org/shop:1" || !got.FromFile {
		t.Errorf("got %+v", got)
	}
}

// An unset registry variable leaves "/shop:v1": no repository, so the service is not found by a bare name.
func TestDiscover_ImageWithoutARepositoryIsIgnored(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "shop", "compose.yml"), "services:\n  web:\n    image: ${NO_SUCH_REGISTRY}/shop:${IMAGE_TAG:-v1}\n")
	if _, err := discoverFromFiles(t, root, "shop", steps.Target{}); !errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("err = %v, want ErrServiceNotFound", err)
	}
}

func TestDiscover_ImageWithAnEmptyPathSegmentIsIgnored(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "shop", "compose.yml"), "services:\n  web:\n    image: ghcr.io/${NO_SUCH_OWNER}/shop:${IMAGE_TAG:-v1}\n")
	if _, err := discoverFromFiles(t, root, "shop", steps.Target{}); !errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("err = %v, want ErrServiceNotFound", err)
	}
}

func TestDiscover_ImageTagWithoutADefaultIsIgnored(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "shop", "compose.yml"), "services:\n  web:\n    image: ghcr.io/org/shop:${IMAGE_TAG}\n")
	if _, err := discoverFromFiles(t, root, "shop", steps.Target{}); !errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("err = %v, want ErrServiceNotFound", err)
	}
}

func TestDiscover_FileTwoLevelsDeepIsNotRead(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a", "b", "compose.yml"), appCompose("ghcr.io/org/shop"))
	if _, err := discoverFromFiles(t, root, "shop", steps.Target{}); !errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("err = %v, want ErrServiceNotFound", err)
	}
}
