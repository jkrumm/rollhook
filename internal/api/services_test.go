package api_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/token"
)

const appRepo = "registry.example.com/org/myapp"

// writeCompose writes a compose file whose service svc has the given raw image.
func writeCompose(t *testing.T, svc, image string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "compose.yml")
	content := "services:\n  " + svc + ":\n    image: " + image + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func composeContainer(id, project, service, composePath, image, imageID, state string, created int64, extra map[string]string) dockerpkg.Container {
	labels := map[string]string{
		"com.docker.compose.project":              project,
		"com.docker.compose.service":              service,
		"com.docker.compose.project.config_files": composePath,
		"secret.label":                            "must-never-be-returned",
	}
	for k, v := range extra {
		labels[k] = v
	}
	return dockerpkg.Container{ID: id, Names: []string{"/" + id}, Image: image, ImageID: imageID, State: state, Labels: labels, Created: created}
}

func addDeployJob(t *testing.T, store *db.Store, id, imageTag, composePath, service string, status db.JobStatus, at time.Time) {
	t.Helper()
	job := db.Job{ID: id, App: dockerpkg.AppFromRef(imageTag), Status: status, ImageTag: imageTag, CreatedAt: at, UpdatedAt: at.Add(time.Minute)}
	if err := store.Insert(job); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDiscovery(id, composePath, service, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateStatus(id, status, nil); err != nil {
		t.Fatal(err)
	}
}

func getServices(t *testing.T, srv http.Handler, auth string) []api.Service {
	t.Helper()
	w := doRequest(t, srv, http.MethodGet, "/services", "", auth)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /services: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "must-never-be-returned") {
		t.Errorf("a container label leaked into the response: %s", w.Body.String())
	}
	var out []api.Service
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

func TestServices_ListsDeployableServicesOnly(t *testing.T) {
	srv, _, cli := fullServer(t)
	deployFile := writeCompose(t, "web", "${IMAGE_TAG:-"+appRepo+":latest}")
	otherFile := writeCompose(t, "db", "postgres:17")
	labelFile := writeCompose(t, "worker", "registry.example.com/org/worker:1")

	cli.AddContainer(composeContainer("web1", "shop", "web", deployFile, appRepo+":v1", "sha256:web", "running", 10, nil))
	cli.AddContainer(composeContainer("db1", "shop", "db", otherFile, "postgres:17", "sha256:db", "running", 10, nil))
	cli.AddContainer(composeContainer("wrk1", "shop", "worker", labelFile, "registry.example.com/org/worker:1", "sha256:wrk", "running", 10,
		map[string]string{"rollhook.allowed_repos": "org/worker"}))
	cli.AddContainer(dockerpkg.Container{ID: "plain1", Image: "nginx", State: "running", Labels: map[string]string{}})
	cli.AddImage(dockerpkg.Image{ID: "sha256:web", RepoTags: []string{appRepo + ":v1"}})

	got := getServices(t, srv, accessHeader(token.Read))
	if len(got) != 2 {
		t.Fatalf("expected 2 services (web, worker), got %d: %+v", len(got), got)
	}
	if got[0].Service != "web" || got[1].Service != "worker" {
		t.Errorf("services out of order or wrong: %s, %s", got[0].Service, got[1].Service)
	}
}

func TestServices_AOneOffContainerIsNoReplica(t *testing.T) {
	srv, _, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	cli.AddContainer(composeContainer("web1", "shop", "web", compose, appRepo+":v1", "sha256:web", "running", 10, nil))
	cli.AddContainer(composeContainer("run1", "shop", "web", compose, appRepo+":v0", "sha256:web", "running", 20, map[string]string{"com.docker.compose.oneoff": "True"}))
	cli.SetHealth("web1", "healthy")
	cli.AddImage(dockerpkg.Image{ID: "sha256:web", RepoTags: []string{appRepo + ":v1"}})

	got := getServices(t, srv, accessHeader(token.Read))
	if len(got) != 1 || len(got[0].Replicas) != 1 || got[0].Replicas[0].ID != "web1" || got[0].Version != "v1" {
		t.Errorf("services = %+v, want web with web1 alone", got)
	}
}

func TestServices_DescribesWhatRuns(t *testing.T) {
	srv, store, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	digest := "sha256:" + strings.Repeat("d", 64)

	cli.AddImage(dockerpkg.Image{ID: "sha256:img-v1", RepoTags: []string{appRepo + ":v1"}})
	cli.AddImage(dockerpkg.Image{ID: "sha256:img-v2", RepoTags: []string{appRepo + ":v2"}, RepoDigests: []string{appRepo + "@" + digest}})
	cli.AddImage(dockerpkg.Image{ID: "sha256:img-v0", RepoTags: []string{appRepo + ":v0"}})
	cli.AddContainer(composeContainer("aaaaaaaaaaaaaaaa", "shop", "web", compose, appRepo+":v2", "sha256:img-v2", "running", 200, nil))
	cli.SetHealth("aaaaaaaaaaaaaaaa", "healthy")
	// A leftover of the previous rollout: stopped, not a replica.
	cli.AddContainer(composeContainer("bbbbbbbbbbbbbbbb", "shop", "web", compose, appRepo+":v1", "sha256:img-v1", "exited", 100, nil))

	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	addDeployJob(t, store, "j-v0", appRepo+":v0", compose, "web", db.StatusSuccess, base)
	addDeployJob(t, store, "j-v1", appRepo+":v1", compose, "web", db.StatusSuccess, base.Add(time.Minute))
	addDeployJob(t, store, "j-bad", appRepo+":v-bad", compose, "web", db.StatusFailed, base.Add(2*time.Minute))
	addDeployJob(t, store, "j-v2", appRepo+":v2", compose, "web", db.StatusSuccess, base.Add(3*time.Minute))
	addDeployJob(t, store, "j-gone", appRepo+":v-gone", compose, "web", db.StatusSuccess, base.Add(30*time.Second)) // image no longer on the host
	addDeployJob(t, store, "j-other", appRepo+":v9", compose, "other-service", db.StatusSuccess, base.Add(4*time.Minute))

	got := getServices(t, srv, authHeader())
	if len(got) != 1 {
		t.Fatalf("expected 1 service, got %+v", got)
	}
	svc := got[0]
	if svc.Project != "shop" || svc.Service != "web" || svc.Image != appRepo || svc.Version != "v2" {
		t.Errorf("identity wrong: %+v", svc)
	}
	if svc.Digest != digest {
		t.Errorf("digest = %q, want %q", svc.Digest, digest)
	}
	if svc.State != "running" {
		t.Errorf("state = %q, want running", svc.State)
	}
	if len(svc.Replicas) != 1 || svc.Replicas[0].ID != "aaaaaaaaaaaa" || svc.Replicas[0].Health != "healthy" || svc.Replicas[0].StartedAt == nil {
		t.Errorf("replicas wrong: %+v", svc.Replicas)
	}
	if svc.LastJob == nil || svc.LastJob.ID != "j-v2" || svc.LastJob.Status != "success" || svc.LastJob.ImageTag != appRepo+":v2" || svc.LastJob.FinishedAt == nil {
		t.Errorf("last_job wrong: %+v", svc.LastJob)
	}
	if want := []string{"v1", "v0"}; strings.Join(svc.RollbackTo, ",") != strings.Join(want, ",") {
		t.Errorf("rollback_to = %v, want %v", svc.RollbackTo, want)
	}
}

func TestServices_FailedLastJobCarriesItsFailureAndContainerLog(t *testing.T) {
	srv, store, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	cli.AddContainer(composeContainer("aaaaaaaaaaaa", "shop", "web", compose, appRepo+":v1", "sha256:img-v1", "running", 100, nil))
	cli.SetHealth("aaaaaaaaaaaa", "healthy")
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	addDeployJob(t, store, "j-ok", appRepo+":v1", compose, "web", db.StatusSuccess, base)
	addDeployJob(t, store, "j-bad", appRepo+":v2", compose, "web", db.StatusFailed, base.Add(time.Minute))
	if err := store.UpdateOutcome("j-bad", db.StatusFailed, nil, &db.Failure{Kind: db.FailureUnhealthy, Message: "container unhealthy", Hint: "Fix the healthcheck."}); err != nil {
		t.Fatal(err)
	}

	last := func() *api.ServiceJob {
		t.Helper()
		got := getServices(t, srv, authHeader())
		if len(got) != 1 || got[0].LastJob == nil {
			t.Fatalf("services: %+v", got)
		}
		return got[0].LastJob
	}
	j := last()
	if j.ID != "j-bad" || j.Failure == nil || j.Failure.Kind != db.FailureUnhealthy || j.Failure.Hint != "Fix the healthcheck." || j.HasContainerLog {
		t.Errorf("failed job without a container log: %+v", j)
	}

	// The filtered read is fresh, and sees the container log the rollout saved.
	if err := os.WriteFile(db.ContainerLogPath(dataDirOf(t), "j-bad"), []byte("boom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := doRequest(t, srv, http.MethodGet, "/services?service=web", "", authHeader())
	var got []api.Service
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got) != 1 || got[0].LastJob == nil || !got[0].LastJob.HasContainerLog {
		t.Errorf("filtered read %s: %v", w.Body.String(), err)
	}

	addDeployJob(t, store, "j-v3", appRepo+":v3", compose, "web", db.StatusSuccess, base.Add(2*time.Minute))
	// The cached listing may be up to 2 s old, so read it filtered.
	w = doRequest(t, srv, http.MethodGet, "/services?service=web", "", authHeader())
	got = nil
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got[0].LastJob.Failure != nil || got[0].LastJob.HasContainerLog {
		t.Errorf("a successful job has neither: %s", w.Body.String())
	}
}

func TestServices_StateIsTheWorstReplica(t *testing.T) {
	cases := []struct {
		name   string
		health []string
		states []string
		want   string
	}{
		{"all healthy", []string{"healthy", "healthy"}, []string{"running", "running"}, "running"},
		{"no healthcheck", []string{"", ""}, []string{"running", "running"}, "running"},
		{"one starting", []string{"healthy", "starting"}, []string{"running", "running"}, "starting"},
		{"not yet started", []string{"healthy", ""}, []string{"running", "created"}, "starting"},
		{"unhealthy beats starting", []string{"starting", "unhealthy"}, []string{"running", "running"}, "unhealthy"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, _, cli := fullServer(t)
			compose := writeCompose(t, "web", "${IMAGE_TAG}")
			for i := range c.health {
				id := strings.Repeat(string(rune('a'+i)), 12)
				cli.AddContainer(composeContainer(id, "shop", "web", compose, appRepo+":v1", "sha256:img", c.states[i], int64(10+i), nil))
				cli.SetHealth(id, c.health[i]) // "": the container defines no healthcheck
			}
			got := getServices(t, srv, authHeader())
			if len(got) != 1 || got[0].State != c.want {
				t.Fatalf("state = %+v, want %s", got, c.want)
			}
		})
	}
}

func TestServices_StoppedServiceStillSaysWhatItRan(t *testing.T) {
	srv, _, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	cli.AddContainer(composeContainer("cccccccccccc", "shop", "web", compose, appRepo+":v3", "sha256:img", "exited", 10, nil))

	got := getServices(t, srv, authHeader())
	if len(got) != 1 || got[0].State != "stopped" || got[0].Version != "v3" || len(got[0].Replicas) != 0 || got[0].LastJob != nil {
		t.Errorf("stopped service wrong: %+v", got)
	}
	if got[0].RollbackTo == nil {
		t.Error("rollback_to must be an empty list, not null")
	}
}

func TestServices_NoServicesIsAnEmptyList(t *testing.T) {
	srv, _, _ := fullServer(t)
	w := doRequest(t, srv, http.MethodGet, "/services", "", authHeader())
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("expected 200 [], got %d %q", w.Code, w.Body.String())
	}
}

func TestServices_ContainerCreatedFromAnImageIDIsNamedByItsTag(t *testing.T) {
	srv, _, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	id := "sha256:" + strings.Repeat("a", 64)
	cli.AddImage(dockerpkg.Image{ID: id, RepoTags: []string{appRepo + ":v5"}})
	cli.AddContainer(composeContainer("dddddddddddd", "shop", "web", compose, id, id, "running", 10, nil))
	cli.SetHealth("dddddddddddd", "healthy")

	got := getServices(t, srv, authHeader())
	if len(got) != 1 || got[0].Image != appRepo || got[0].Version != "v5" || got[0].Digest != id {
		t.Errorf("service wrong: %+v", got)
	}
}

func TestServices_ContainerWhoseTagMovedIsNamedByItsCreationReference(t *testing.T) {
	srv, _, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	id := "sha256:" + strings.Repeat("b", 64)
	cli.AddImage(dockerpkg.Image{ID: id}) // the tag moved on: this image carries none
	cli.AddContainer(composeContainer("eeeeeeeeeeee", "shop", "web", compose, id, id, "running", 10, nil))
	cli.SetHealth("eeeeeeeeeeee", "healthy")
	cli.SetConfigImage("eeeeeeeeeeee", appRepo+":v4")

	got := getServices(t, srv, authHeader())
	if len(got) != 1 || got[0].Image != appRepo || got[0].Version != "v4" {
		t.Errorf("service wrong: %+v", got)
	}
}

func TestServices_StoppedContainerWhoseTagMovedIsNamedByItsCreationReference(t *testing.T) {
	srv, _, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	id := "sha256:" + strings.Repeat("c", 64)
	cli.AddImage(dockerpkg.Image{ID: id})
	cli.AddContainer(composeContainer("ffffffffffff", "shop", "web", compose, id, id, "exited", 10, nil))
	cli.SetConfigImage("ffffffffffff", appRepo+":v3")

	got := getServices(t, srv, authHeader())
	if len(got) != 1 || got[0].Image != appRepo || got[0].Version != "v3" {
		t.Errorf("service wrong: %+v", got)
	}
}

func TestServices_DaemonUnreachableIs503(t *testing.T) {
	srv, _, cli := fullServer(t)
	cli.ListErr = dockerpkg.ErrDaemonUnreachable
	if w := doRequest(t, srv, http.MethodGet, "/services", "", authHeader()); w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d: %s", w.Code, w.Body.String())
	}
}

func TestServices_TwoProjectsOfOneComposeFileSeeOnlyTheirOwnJobs(t *testing.T) {
	srv, store, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	var tags []string
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for _, project := range []string{"blue", "green"} {
		cli.AddContainer(composeContainer(project+"1", project, "web", compose, appRepo+":"+project+"-new", "sha256:"+project, "running", 10, nil))
		for i, version := range []string{"-old", "-new"} {
			tag := appRepo + ":" + project + version
			tags = append(tags, tag)
			addDeployJob(t, store, project+version, tag, compose, "web", db.StatusSuccess, at.Add(time.Duration(i)*time.Minute))
			if err := store.UpdateDiscovery(project+version, compose, "web", project); err != nil {
				t.Fatal(err)
			}
		}
	}
	cli.AddImage(dockerpkg.Image{ID: "sha256:all", RepoTags: tags})

	for _, s := range getServices(t, srv, accessHeader(token.Read)) {
		if s.LastJob == nil || s.LastJob.ID != s.Project+"-new" || len(s.RollbackTo) != 1 || s.RollbackTo[0] != s.Project+"-old" {
			t.Errorf("%s: last job %+v, rollback_to %v, want its own", s.Project, s.LastJob, s.RollbackTo)
		}
	}

	var jobs []db.Job
	w := doRequest(t, srv, http.MethodGet, "/jobs?project=blue", "", accessHeader(token.Read))
	if err := json.Unmarshal(w.Body.Bytes(), &jobs); err != nil || len(jobs) != 2 || *jobs[0].Project != "blue" || *jobs[1].Project != "blue" {
		t.Errorf("GET /jobs?project=blue = %s (%v)", w.Body.String(), err)
	}
}
