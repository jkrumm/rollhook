package steps_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

func TestExtractImageName(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"nginx", "nginx"},
		{"nginx:latest", "nginx"},
		{"localhost:5000/app:v1", "localhost:5000/app"},
		{"localhost:7700/rollhook-e2e-hello:v1", "localhost:7700/rollhook-e2e-hello"},
		{"registry.example.com/org/app:sha256abc", "registry.example.com/org/app"},
		{"myapp", "myapp"},
		{"myapp:1.2.3", "myapp"},
	}
	for _, tc := range cases {
		got := steps.ExtractImageName(tc.input)
		if got != tc.want {
			t.Errorf("ExtractImageName(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

// svc returns a running container started by Compose as project/service.
func svc(id, image, project, service string) docker.Container {
	return docker.Container{ID: id, Image: image, Names: []string{"/" + id}, Labels: map[string]string{
		"com.docker.compose.project": project,
		"com.docker.compose.service": service,
	}}
}

func TestFindMatchingContainer(t *testing.T) {
	containers := []docker.Container{
		svc("aaa", "nginx:latest", "proxy", "nginx"),
		svc("bbb", "localhost:5000/app", "app", "web"),
		svc("ccc", "localhost:5000/myapp:v2", "myapp", "web"),
		{ID: "ddd", Image: "localhost:5000/manual:v1"}, // not started by Compose
	}

	cases := []struct {
		imageName string
		wantID    string
	}{
		{"nginx", "aaa"},                    // bare name matches "nginx:latest"
		{"localhost:5000/app", "bbb"},       // exact match without tag
		{"localhost:5000/myapp", "ccc"},     // exact match, container has a tag
		{"app", "bbb"},                      // bare name matches on a path-segment boundary
		{"localhost:5000/other", ""},        // no match
		{"localhost:5000/app:v3", ""},       // full tag doesn't match bare image
		{"pp", ""},                          // not a path-segment boundary
		{"localhost:5000/manual", ""},       // non-Compose containers are never discovered
		{"other.io/localhost:5000/app", ""}, // longer than the repository
	}

	for _, tc := range cases {
		got, err := steps.FindMatchingContainer(containers, tc.imageName, steps.Target{})
		if err != nil {
			t.Errorf("FindMatchingContainer(%q) unexpected error: %v", tc.imageName, err)
			continue
		}
		if tc.wantID == "" {
			if got != nil {
				t.Errorf("FindMatchingContainer(%q) = %q, want nil", tc.imageName, got.ID)
			}
		} else {
			if got == nil {
				t.Errorf("FindMatchingContainer(%q) = nil, want %q", tc.imageName, tc.wantID)
			} else if got.ID != tc.wantID {
				t.Errorf("FindMatchingContainer(%q) = %q, want %q", tc.imageName, got.ID, tc.wantID)
			}
		}
	}
}

func TestFindMatchingContainer_ExactMatchWins(t *testing.T) {
	containers := []docker.Container{
		svc("aaa", "registry.example.com/myapp:v1", "a", "web"),
		svc("bbb", "registry.example.com/team/myapp:v1", "b", "web"),
	}
	got, err := steps.FindMatchingContainer(containers, "registry.example.com/team/myapp", steps.Target{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || got.ID != "bbb" {
		t.Fatalf("expected exact match bbb, got %+v", got)
	}
}

func TestFindMatchingContainer_AmbiguousBaseName(t *testing.T) {
	containers := []docker.Container{
		svc("aaa", "registry.example.com/myapp:v1", "a", "web"),
		svc("bbb", "registry.example.com/team/myapp:v1", "b", "web"),
	}
	got, err := steps.FindMatchingContainer(containers, "myapp", steps.Target{})
	if !errors.Is(err, steps.ErrAmbiguousImage) {
		t.Errorf("FindMatchingContainer(myapp) = %+v, %v; want ErrAmbiguousImage", got, err)
	}
}

// A qualified name is matched on path segments, so a repository that only
// shares the base name is neither a match nor a reason to report ambiguity.
func TestFindMatchingContainer_QualifiedNameNarrowsBySuffix(t *testing.T) {
	containers := []docker.Container{
		svc("aaa", "ghcr.io/other/myapp:v1", "other", "web"),
		svc("bbb", "ghcr.io/org/myapp:v1", "org", "web"),
	}
	cases := []struct{ imageName, wantID string }{
		{"org/myapp", "bbb"},
		{"other/myapp", "aaa"},
		{"ghcr.io/org/myapp", "bbb"},
		{"nope/myapp", ""},
	}
	for _, tc := range cases {
		got, err := steps.FindMatchingContainer(containers, tc.imageName, steps.Target{})
		if err != nil {
			t.Errorf("FindMatchingContainer(%q) unexpected error: %v", tc.imageName, err)
			continue
		}
		gotID := ""
		if got != nil {
			gotID = got.ID
		}
		if gotID != tc.wantID {
			t.Errorf("FindMatchingContainer(%q) = %q, want %q", tc.imageName, gotID, tc.wantID)
		}
	}
}

// A registry-qualified name never matches a container from another registry,
// even when the rest of the path is identical.
func TestFindMatchingContainer_ForeignRegistryDoesNotMatch(t *testing.T) {
	containers := []docker.Container{svc("aaa", "ghcr.io/org/myapp:v1", "org", "web")}
	for _, name := range []string{"attacker.io/evil/myapp", "attacker.io/org/myapp", "evil/myapp"} {
		got, err := steps.FindMatchingContainer(containers, name, steps.Target{})
		if err != nil || got != nil {
			t.Errorf("FindMatchingContainer(%q) = %+v, %v; want nil, nil", name, got, err)
		}
	}
}

func TestFindMatchingContainer_ReplicasAreNotAmbiguous(t *testing.T) {
	// Old and new replicas of one service during a rollout run the same repo;
	// the newest replica wins regardless of listing order.
	older := svc("bbb", "registry.example.com/myapp:v1", "proj", "web")
	older.Created = 100
	newer := svc("aaa", "registry.example.com/myapp:v2", "proj", "web")
	newer.Created = 200
	for _, containers := range [][]docker.Container{{older, newer}, {newer, older}} {
		got, err := steps.FindMatchingContainer(containers, "myapp", steps.Target{})
		if err != nil || got == nil || got.ID != "aaa" {
			t.Fatalf("got %+v, %v; want aaa, nil", got, err)
		}
	}
}

// Two Compose services running the same repository (e.g. web + worker, or the
// same app in two projects) must not be resolved by listing order.
func TestFindMatchingContainer_SameRepoDifferentServices(t *testing.T) {
	web := svc("aaa", "ghcr.io/org/myapp:v1", "shop", "web")
	worker := svc("bbb", "ghcr.io/org/myapp:v1", "shop", "worker")
	staging := svc("ccc", "ghcr.io/org/myapp:v1", "shop-staging", "web")
	all := []docker.Container{web, worker, staging}

	for _, name := range []string{"myapp", "ghcr.io/org/myapp"} {
		for _, containers := range [][]docker.Container{all, {staging, worker, web}} {
			got, err := steps.FindMatchingContainer(containers, name, steps.Target{})
			if !errors.Is(err, steps.ErrAmbiguousImage) {
				t.Errorf("FindMatchingContainer(%q) = %+v, %v; want ErrAmbiguousImage", name, got, err)
			}
		}
	}

	cases := []struct {
		target steps.Target
		wantID string
		ambig  bool
	}{
		{steps.Target{Project: "shop", Service: "worker"}, "bbb", false},
		{steps.Target{Project: "shop-staging"}, "ccc", false},
		{steps.Target{Project: "shop", Service: "web"}, "aaa", false},
		{steps.Target{Service: "web"}, "", true}, // shop/web vs shop-staging/web
		{steps.Target{Project: "shop"}, "", true},
		{steps.Target{Project: "nope", Service: "web"}, "", false},
	}
	for _, tc := range cases {
		got, err := steps.FindMatchingContainer(all, "myapp", tc.target)
		if tc.ambig {
			if !errors.Is(err, steps.ErrAmbiguousImage) {
				t.Errorf("target %+v: got %+v, %v; want ErrAmbiguousImage", tc.target, got, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("target %+v: unexpected error %v", tc.target, err)
			continue
		}
		gotID := ""
		if got != nil {
			gotID = got.ID
		}
		if gotID != tc.wantID {
			t.Errorf("target %+v: got %q, want %q", tc.target, gotID, tc.wantID)
		}
	}
}

func TestExtractComposeInfo_Success(t *testing.T) {
	labels := map[string]string{
		"com.docker.compose.project.config_files": "/app/compose.yml,/app/override.yml",
		"com.docker.compose.service":              "web",
		"com.docker.compose.project":              "myproject",
	}
	result, err := steps.ExtractComposeInfo(labels, "mycontainer")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.ComposePath != "/app/compose.yml" {
		t.Errorf("ComposePath = %q, want %q", result.ComposePath, "/app/compose.yml")
	}
	if result.Service != "web" {
		t.Errorf("Service = %q, want %q", result.Service, "web")
	}
	if result.Project != "myproject" {
		t.Errorf("Project = %q, want %q", result.Project, "myproject")
	}
}

func TestExtractComposeInfo_KeepsTheStacksFilesAndDropsRollHooksOwn(t *testing.T) {
	tmp := os.TempDir()
	result, err := steps.ExtractComposeInfo(map[string]string{
		"com.docker.compose.project.config_files": "/app/compose.yml, /app/override.yml," + filepath.Join(tmp, "rollhook-override-123", "override.yml"),
		"com.docker.compose.project.environment_file": strings.Join([]string{
			"/app/prod.env", filepath.Join(tmp, "rollhook-1.env"), filepath.Join(tmp, "mine.env"), "/app/rollhook-2.env"}, ","),
		"com.docker.compose.service": "web",
		"com.docker.compose.project": "myproject",
	}, "mycontainer")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/app/compose.yml", "/app/override.yml"}; !slices.Equal(result.ConfigFiles, want) {
		t.Errorf("ConfigFiles = %v, want %v", result.ConfigFiles, want)
	}
	if want := []string{"/app/prod.env", filepath.Join(tmp, "mine.env"), "/app/rollhook-2.env"}; !slices.Equal(result.EnvFiles, want) {
		t.Errorf("EnvFiles = %v, want %v", result.EnvFiles, want)
	}
}

func TestExtractComposeInfo_NilLabels(t *testing.T) {
	_, err := steps.ExtractComposeInfo(nil, "mycontainer")
	if err == nil {
		t.Error("expected error for nil labels")
	}
}

func TestExtractComposeInfo_MissingConfigFiles(t *testing.T) {
	labels := map[string]string{
		"com.docker.compose.service": "web",
		"com.docker.compose.project": "myproject",
	}
	_, err := steps.ExtractComposeInfo(labels, "mycontainer")
	if err == nil {
		t.Error("expected error for missing config_files label")
	}
}

func TestExtractComposeInfo_MissingService(t *testing.T) {
	labels := map[string]string{
		"com.docker.compose.project.config_files": "/app/compose.yml",
		"com.docker.compose.project":              "myproject",
	}
	_, err := steps.ExtractComposeInfo(labels, "mycontainer")
	if err == nil {
		t.Error("expected error for missing service label")
	}
}

// A tag that moved to a newly loaded image leaves the running container listed
// by its bare image ID; discovery must still find it through its inspect.
func TestDiscover_ContainerListedByImageID(t *testing.T) {
	const id = "8d14c3455f94"
	cli := dockertest.New()
	cli.AddContainer(docker.Container{ID: "run1", Names: []string{"/run1"}, State: "running", Image: id, Labels: map[string]string{
		"com.docker.compose.project":              "mail",
		"com.docker.compose.service":              "gateway",
		"com.docker.compose.project.config_files": "/apps/mail/compose.yml",
	}})
	cli.SetConfigImage("run1", "ghcr.io/org/gateway:sha-old")

	got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/gateway:sha-old", steps.Target{}, "")
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if got.Project != "mail" || got.Service != "gateway" || got.Image != "ghcr.io/org/gateway" || got.ImageRef != "ghcr.io/org/gateway:sha-old" || got.FromFile {
		t.Fatalf("Discover = %+v", got)
	}
}

func TestDiscover_ImageIDWithoutReferenceStaysHidden(t *testing.T) {
	cli := dockertest.New()
	cli.AddContainer(docker.Container{ID: "run1", State: "running", Image: "8d14c3455f94", Labels: map[string]string{
		"com.docker.compose.project": "mail",
		"com.docker.compose.service": "gateway",
	}})

	_, err := steps.Discover(context.Background(), cli, "ghcr.io/org/gateway:sha-new", steps.Target{}, "")
	if !errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("err = %v, want ErrServiceNotFound", err)
	}
}

func idListed(id string) docker.Container {
	c := svc(id, "8d14c3455f94", "mail", "gateway")
	c.State = "running"
	return c
}

func TestDiscover_FailedInspectOfAnotherContainerDoesNotHideTheMatch(t *testing.T) {
	cli := dockertest.New()
	cli.AddContainer(idListed("broken"))
	cli.AddContainer(docker.Container{ID: "other", State: "running", Image: "ghcr.io/org/other:v1", Labels: map[string]string{
		"com.docker.compose.project": "o", "com.docker.compose.service": "web",
		"com.docker.compose.project.config_files": "/apps/o/compose.yml",
	}})
	cli.InspectErrs = map[string]error{"broken": errors.New("daemon hiccup")}

	got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/other:v2", steps.Target{}, "")
	if err != nil || got.Service != "web" {
		t.Fatalf("Discover = %+v, %v", got, err)
	}
}

func TestDiscover_FailedInspectIsRaisedWhenNothingMatched(t *testing.T) {
	cli := dockertest.New()
	cli.AddContainer(idListed("broken"))
	cli.InspectErrs = map[string]error{"broken": errors.New("daemon hiccup")}

	_, err := steps.Discover(context.Background(), cli, "ghcr.io/org/gateway:v2", steps.Target{}, "")
	if err == nil || errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("err = %v, want the inspect error", err)
	}
}

func TestDiscover_ContainersOutsideTargetAreNotInspected(t *testing.T) {
	cli := dockertest.New()
	cli.AddContainer(idListed("broken"))
	cli.InspectErrs = map[string]error{"broken": errors.New("daemon hiccup")}

	_, err := steps.Discover(context.Background(), cli, "ghcr.io/org/gateway:v2", steps.Target{Project: "elsewhere"}, "")
	if !errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("err = %v, want ErrServiceNotFound", err)
	}
}

// stopped returns a container Compose created for project/service that is not running.
func stopped(id, image, project, service string) docker.Container {
	c := svc(id, image, project, service)
	c.State = "exited"
	c.Labels["com.docker.compose.project.config_files"] = "/apps/" + project + "/compose.yml"
	return c
}

// A service whose containers all exited is found by its last container, so a
// deploy starts it again.
func TestDiscover_StoppedContainerIsFound(t *testing.T) {
	cli := dockertest.New()
	cli.AddContainer(stopped("aaa", "ghcr.io/org/app:v1", "shop", "web"))

	got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/app:v2", steps.Target{}, "")
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if got.Project != "shop" || got.Service != "web" || got.Image != "ghcr.io/org/app" || got.ImageRef != "ghcr.io/org/app:v1" || got.FromFile || got.Running {
		t.Fatalf("Discover = %+v", got)
	}
}

// A stopped container listed by its image ID is found through its inspect, as a running one is.
func TestDiscover_StoppedContainerListedByImageID(t *testing.T) {
	cli := dockertest.New()
	cli.AddContainer(stopped("aaa", "8d14c3455f94", "shop", "web"))
	cli.SetConfigImage("aaa", "ghcr.io/org/app:v1")

	got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/app:v2", steps.Target{}, "")
	if err != nil || got.Service != "web" || got.Image != "ghcr.io/org/app" {
		t.Fatalf("Discover = %+v, %v", got, err)
	}
}

// A running container wins over a stopped one of the same image, whatever the order.
func TestDiscover_RunningContainerWinsOverStopped(t *testing.T) {
	cli := dockertest.New()
	cli.AddContainer(stopped("old", "ghcr.io/org/app:v1", "shop", "worker"))
	live := svc("new", "ghcr.io/org/app:v2", "shop", "web")
	live.State = "running"
	live.Labels["com.docker.compose.project.config_files"] = "/apps/shop/compose.yml"
	cli.AddContainer(live)

	got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/app:v3", steps.Target{}, "")
	if err != nil || got.Service != "web" || !got.Running {
		t.Fatalf("Discover = %+v, %v; want the running web", got, err)
	}
}

// A `compose run` container is no place the service runs, whatever its state: it neither makes
// the image ambiguous nor hides the replica.
func TestDiscover_OneOffContainersAreIgnored(t *testing.T) {
	oneOff := func(id, state string) docker.Container {
		c := stopped(id, "ghcr.io/org/app:v1", "tools", "task")
		c.State = state
		c.Labels["com.docker.compose.oneoff"] = "True"
		return c
	}
	cli := dockertest.New()
	cli.AddContainer(oneOff("run1", "running"))
	cli.AddContainer(oneOff("run2", "exited"))
	if got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/app:v2", steps.Target{}, ""); !errors.Is(err, steps.ErrServiceNotFound) {
		t.Fatalf("Discover = %+v, %v; want ErrServiceNotFound with one-offs only", got, err)
	}

	cli.AddContainer(stopped("aaa", "ghcr.io/org/app:v1", "shop", "web"))
	got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/app:v2", steps.Target{}, "")
	if err != nil || got.Service != "web" || got.Running {
		t.Fatalf("Discover = %+v, %v; want the stopped web", got, err)
	}
}

// Two stopped services of one image are ambiguous, as two running ones are.
func TestDiscover_TwoStoppedServicesAreAmbiguous(t *testing.T) {
	cli := dockertest.New()
	cli.AddContainer(stopped("aaa", "ghcr.io/org/app:v1", "shop", "web"))
	cli.AddContainer(stopped("bbb", "ghcr.io/org/app:v1", "shop", "worker"))

	_, err := steps.Discover(context.Background(), cli, "ghcr.io/org/app:v1", steps.Target{}, "")
	if !errors.Is(err, steps.ErrAmbiguousImage) {
		t.Fatalf("err = %v, want ErrAmbiguousImage", err)
	}
	got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/app:v1", steps.Target{Service: "worker"}, "")
	if err != nil || got.Service != "worker" {
		t.Fatalf("target should select one: %+v, %v", got, err)
	}
}

// Replicas of one stopped service are not ambiguous: the newest one's labels apply.
func TestDiscover_NewestStoppedReplicaWins(t *testing.T) {
	cli := dockertest.New()
	older := stopped("bbb", "ghcr.io/org/app:v1", "shop", "web")
	older.Created = 100
	older.Labels["com.docker.compose.project.config_files"] = "/apps/old/compose.yml"
	newer := stopped("aaa", "ghcr.io/org/app:v2", "shop", "web")
	newer.Created = 200
	newer.Labels["com.docker.compose.project.config_files"] = "/apps/new/compose.yml"
	cli.AddContainer(older)
	cli.AddContainer(newer)

	got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/app:v3", steps.Target{}, "")
	if err != nil || got.ComposePath != "/apps/new/compose.yml" {
		t.Fatalf("Discover = %+v, %v; want the newer replica", got, err)
	}
}

// A stopped container is found before the compose files, which serve only a service with no container.
func TestDiscover_StoppedContainerWinsOverTheFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "shop", "compose.yml"), appCompose("ghcr.io/org/shop"))
	cli := dockertest.New()
	cli.AddContainer(stopped("aaa", "ghcr.io/org/shop:v1", "live", "web"))

	got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/shop:v2", steps.Target{}, root)
	if err != nil || got.FromFile || got.Project != "live" {
		t.Fatalf("Discover = %+v, %v; want the stopped container", got, err)
	}
}

// Stopped containers that cannot be told apart yield to a compose file that names the service.
func TestDiscover_AmbiguousStoppedYieldsToTheFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "shop", "compose.yml"), appCompose("ghcr.io/org/app"))
	cli := dockertest.New()
	cli.AddContainer(stopped("aaa", "ghcr.io/org/app:v1", "shop", "web"))
	cli.AddContainer(stopped("bbb", "ghcr.io/org/app:v1", "shop", "worker"))

	got, err := steps.Discover(context.Background(), cli, "ghcr.io/org/app:v2", steps.Target{}, root)
	if err != nil || !got.FromFile || got.Project != "shop" {
		t.Fatalf("Discover = %+v, %v; want the file service", got, err)
	}
}
