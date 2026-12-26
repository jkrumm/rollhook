package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/token"
)

// rollbackFixture is a service "web" that runs v2 after deploys of v0, v1 and v2,
// with the images of v0, v1 and v2 on the host and the image of v-gone not.
func rollbackFixture(t *testing.T) (http.Handler, *db.Store, *dockertest.Fake) {
	t.Helper()
	srv, store, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	for _, v := range []string{"v0", "v1", "v2"} {
		cli.AddImage(dockerpkg.Image{ID: "sha256:img-" + v, RepoTags: []string{appRepo + ":" + v}})
	}
	cli.AddContainer(composeContainer("aaaaaaaaaaaaaaaa", "shop", "web", compose, appRepo+":v2", "sha256:img-v2", "running", 200, nil))
	cli.SetHealth("aaaaaaaaaaaaaaaa", "healthy")

	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	addDeployJob(t, store, "j-v0", appRepo+":v0", compose, "web", db.StatusSuccess, base)
	addDeployJob(t, store, "j-gone", appRepo+":v-gone", compose, "web", db.StatusSuccess, base.Add(30*time.Second))
	addDeployJob(t, store, "j-v1", appRepo+":v1", compose, "web", db.StatusSuccess, base.Add(time.Minute))
	addDeployJob(t, store, "j-v2", appRepo+":v2", compose, "web", db.StatusSuccess, base.Add(2*time.Minute))
	return srv, store, cli
}

type rollbackBody struct {
	JobID    string `json:"job_id"`
	App      string `json:"app"`
	ImageTag string `json:"image_tag"`
	Status   string `json:"status"`
}

func postRollback(t *testing.T, srv http.Handler, body, auth string, wantStatus int) (rollbackBody, string) {
	t.Helper()
	w := doRequest(t, srv, http.MethodPost, "/rollback?async=true", body, auth)
	if w.Code != wantStatus {
		t.Fatalf("POST /rollback %s: expected %d, got %d: %s", body, wantStatus, w.Code, w.Body.String())
	}
	var out rollbackBody
	if wantStatus == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
	}
	return out, w.Body.String()
}

func jobCount(t *testing.T, store *db.Store) int {
	t.Helper()
	list, err := store.ListFiltered(db.JobFilter{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

func TestRollback_DefaultsToTheNewestEarlierVersion(t *testing.T) {
	srv, store, _ := rollbackFixture(t)
	before := jobCount(t, store)

	out, _ := postRollback(t, srv, `{"service":"web"}`, authHeader(), http.StatusOK)
	if out.ImageTag != appRepo+":v1" || out.Status != "queued" || out.App != "myapp" {
		t.Errorf("unexpected response: %+v", out)
	}
	job, err := store.Get(out.JobID)
	if err != nil || job == nil {
		t.Fatalf("job %q not stored: %v", out.JobID, err)
	}
	if job.Trigger != db.TriggerRollback || job.ImageTag != appRepo+":v1" {
		t.Errorf("job trigger/image = %q/%q, want rollback/%s", job.Trigger, job.ImageTag, appRepo+":v1")
	}
	if jobCount(t, store) != before+1 {
		t.Errorf("expected exactly one new job")
	}
}

func TestRollback_ToATag(t *testing.T) {
	srv, store, _ := rollbackFixture(t)
	out, _ := postRollback(t, srv, `{"service":"web","project":"shop","to":"v0"}`, authHeader(), http.StatusOK)
	if out.ImageTag != appRepo+":v0" {
		t.Errorf("image_tag = %q, want %s:v0", out.ImageTag, appRepo)
	}
	if job, _ := store.Get(out.JobID); job == nil || job.Trigger != db.TriggerRollback {
		t.Errorf("job = %+v, want trigger rollback", job)
	}
}

func TestRollback_ImageGoneIsConflict(t *testing.T) {
	srv, store, _ := rollbackFixture(t)
	before := jobCount(t, store)

	for _, to := range []string{"v-gone", "never-deployed"} {
		_, body := postRollback(t, srv, `{"service":"web","to":"`+to+`"}`, authHeader(), http.StatusConflict)
		if !strings.Contains(body, "v1, v0") {
			t.Errorf("to=%s: the 409 should list the tags that are available, got %s", to, body)
		}
	}
	// The version that runs now is no rollback either.
	postRollback(t, srv, `{"service":"web","to":"v2"}`, authHeader(), http.StatusConflict)
	if jobCount(t, store) != before {
		t.Errorf("a refused rollback created a job")
	}
}

func TestRollback_NothingToGoBackTo(t *testing.T) {
	srv, store, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	cli.AddImage(dockerpkg.Image{ID: "sha256:img-v1", RepoTags: []string{appRepo + ":v1"}})
	cli.AddContainer(composeContainer("aaaaaaaaaaaaaaaa", "shop", "web", compose, appRepo+":v1", "sha256:img-v1", "running", 200, nil))
	addDeployJob(t, store, "j-v1", appRepo+":v1", compose, "web", db.StatusSuccess, time.Now().UTC().Add(-time.Hour))

	_, body := postRollback(t, srv, `{"service":"web"}`, authHeader(), http.StatusConflict)
	if !strings.Contains(body, "no earlier version") {
		t.Errorf("unexpected body: %s", body)
	}
}

func TestRollback_UnknownService(t *testing.T) {
	srv, store, _ := rollbackFixture(t)
	before := jobCount(t, store)
	if _, body := postRollback(t, srv, `{"service":"nope"}`, authHeader(), http.StatusNotFound); !strings.Contains(body, "shop/web") {
		t.Errorf("the 404 should name the services, got %s", body)
	}
	postRollback(t, srv, `{"service":"web","project":"other"}`, authHeader(), http.StatusNotFound)
	if jobCount(t, store) != before {
		t.Errorf("a refused rollback created a job")
	}
}

func TestRollback_SameServiceInTwoProjectsNeedsTheProject(t *testing.T) {
	srv, _, cli := rollbackFixture(t)
	other := writeCompose(t, "web", "${IMAGE_TAG}")
	cli.AddContainer(composeContainer("bbbbbbbbbbbbbbbb", "blog", "web", other, appRepo+":v2", "sha256:img-v2", "running", 200, nil))
	_, body := postRollback(t, srv, `{"service":"web"}`, authHeader(), http.StatusConflict)
	if !strings.Contains(body, "blog, shop") {
		t.Errorf("the 409 should name the projects, got %s", body)
	}
}

func TestRollback_Tokens(t *testing.T) {
	srv, store, _ := rollbackFixture(t)
	before := jobCount(t, store)

	postRollback(t, srv, `{"service":"web"}`, accessHeader(token.Read), http.StatusForbidden)
	if jobCount(t, store) != before {
		t.Errorf("a read token created a job")
	}
	// A deploy token is for POST /deploy and GET /jobs/{id} only.
	postRollback(t, srv, `{"service":"web"}`, "Bearer rhd_forged", http.StatusForbidden)
	postRollback(t, srv, `{"service":"web"}`, "", http.StatusUnauthorized)

	out, _ := postRollback(t, srv, `{"service":"web"}`, accessHeader(token.Operate), http.StatusOK)
	if out.ImageTag != appRepo+":v1" {
		t.Errorf("operate token rollback deployed %q", out.ImageTag)
	}
}

// A job started by a rollback says so, on the row and in its log.
func TestRollback_JobLogSaysRollback(t *testing.T) {
	srv, _, _ := rollbackFixture(t)
	out, _ := postRollback(t, srv, `{"service":"web"}`, authHeader(), http.StatusOK)
	w := doRequest(t, srv, http.MethodGet, "/jobs/"+out.JobID, "", authHeader())
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"trigger":"rollback"`) {
		t.Errorf("GET /jobs/{id}: %d %s", w.Code, w.Body.String())
	}
	log, err := os.ReadFile(db.LogPath(dataDirOf(t), out.JobID))
	if err != nil || !strings.Contains(string(log), "[queue] Rollback queued") {
		t.Errorf("job log: %v %q", err, log)
	}
}

func writeHealthyCompose(t *testing.T, svc string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "compose.yml")
	content := "services:\n  " + svc + ":\n    image: ${IMAGE_TAG:-" + appRepo + ":v1}\n    healthcheck:\n      test: [CMD, 'true']\n      interval: 5s\n      timeout: 3s\n      retries: 3\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type dryRunBody struct {
	OK          *bool  `json:"ok"`
	JobID       string `json:"job_id"`
	Service     string `json:"service"`
	ComposePath string `json:"compose_path"`
	Current     string `json:"current"`
	Next        string `json:"next"`
	Problems    []struct {
		Kind    string `json:"kind"`
		Message string `json:"message"`
		Hint    string `json:"hint"`
	} `json:"problems"`
}

func dryRun(t *testing.T, srv http.Handler, auth string) (dryRunBody, string) {
	t.Helper()
	w := doRequest(t, srv, http.MethodPost, "/deploy?dry_run=true", `{"image_tag":"`+appRepo+`:v2"}`, auth)
	if w.Code != http.StatusOK {
		t.Fatalf("dry run: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var out dryRunBody
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out, w.Body.String()
}

func TestDryRun_OKLeavesNoJob(t *testing.T) {
	srv, store, cli := fullServer(t)
	compose := writeHealthyCompose(t, "web")
	cli.AddImage(dockerpkg.Image{ID: "sha256:img-v1", RepoTags: []string{appRepo + ":v1"}})
	cli.AddImage(dockerpkg.Image{ID: "sha256:img-v2", RepoTags: []string{appRepo + ":v2"}})
	cli.AddContainer(composeContainer("aaaaaaaaaaaaaaaa", "shop", "web", compose, appRepo+":v1", "sha256:img-v1", "running", 200, nil))

	out, raw := dryRun(t, srv, authHeader())
	if out.OK == nil || !*out.OK || out.Service != "web" || out.ComposePath != compose || out.Current != "v1" || out.Next != "v2" || out.JobID != "" {
		t.Errorf("unexpected dry run: %s", raw)
	}
	if !strings.Contains(raw, `"problems":[]`) {
		t.Errorf("problems should be an empty list, got %s", raw)
	}
	if n := jobCount(t, store); n != 0 {
		t.Errorf("a dry run left %d job row(s)", n)
	}
}

func TestDryRun_ReportsEveryProblem(t *testing.T) {
	srv, store, cli := fullServer(t)
	compose := filepath.Join(t.TempDir(), "compose.yml")
	bad := "services:\n  web:\n    image: " + appRepo + ":latest\n    ports: ['80:80']\n"
	if err := os.WriteFile(compose, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	cli.AddContainer(composeContainer("aaaaaaaaaaaaaaaa", "shop", "web", compose, appRepo+":v1", "sha256:img-v1", "running", 200, nil))

	out, raw := dryRun(t, srv, authHeader())
	if out.OK == nil || *out.OK {
		t.Fatalf("expected ok=false: %s", raw)
	}
	kinds := map[string]bool{}
	for _, p := range out.Problems {
		kinds[p.Kind] = true
		if p.Message == "" || p.Hint == "" {
			t.Errorf("problem %q lacks a message or hint", p.Kind)
		}
	}
	for _, want := range []string{"ports", "healthcheck"} {
		if !kinds[want] {
			t.Errorf("missing problem %q in %s", want, raw)
		}
	}
	if n := jobCount(t, store); n != 0 {
		t.Errorf("a dry run left %d job row(s)", n)
	}
}

// The check of `rollhook ship` runs before the image exists: a missing image must not hide the other problems.
func TestDryRun_AMissingImageHidesNoOtherProblem(t *testing.T) {
	srv, _, cli := fullServer(t)
	compose := filepath.Join(t.TempDir(), "compose.yml")
	bad := "services:\n  web:\n    image: " + appRepo + ":latest\n    ports: ['80:80']\n"
	if err := os.WriteFile(compose, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	cli.AddContainer(composeContainer("aaaaaaaaaaaaaaaa", "shop", "web", compose, appRepo+":v1", "sha256:img-v1", "running", 200, nil))

	out, raw := dryRun(t, srv, accessHeader(token.Push))
	kinds := map[string]bool{}
	for _, p := range out.Problems {
		kinds[p.Kind] = true
	}
	for _, want := range []string{"image_not_on_host", "ports", "healthcheck"} {
		if !kinds[want] {
			t.Errorf("missing problem %q in %s", want, raw)
		}
	}
}

func TestDryRun_NoRunningServiceIsAProblem(t *testing.T) {
	srv, store, cli := fullServer(t)
	cli.AddImage(dockerpkg.Image{ID: "sha256:img-v2", RepoTags: []string{appRepo + ":v2"}})
	out, raw := dryRun(t, srv, authHeader())
	if out.OK == nil || *out.OK || len(out.Problems) != 1 || out.Problems[0].Kind != "discover" {
		t.Errorf("unexpected dry run: %s", raw)
	}
	if n := jobCount(t, store); n != 0 {
		t.Errorf("a dry run left %d job row(s)", n)
	}
}

func TestDryRun_OperateTokenNeedsTheImageOnTheHost(t *testing.T) {
	srv, _, cli := fullServer(t)
	compose := writeHealthyCompose(t, "web")
	cli.AddContainer(composeContainer("aaaaaaaaaaaaaaaa", "shop", "web", compose, appRepo+":v1", "sha256:img-v1", "running", 200, nil))

	out, raw := dryRun(t, srv, accessHeader(token.Operate))
	if out.OK == nil || *out.OK || len(out.Problems) != 1 || out.Problems[0].Kind != "image_not_on_host" {
		t.Errorf("unexpected dry run: %s", raw)
	}
}

type run struct {
	trigger, tag string
	status       db.JobStatus
}

// historyServer is a service "web" that runs the version running, after the jobs of runs, oldest
// first, with the images of v0, v1 and v2 on the host.
func historyServer(t *testing.T, running string, runs []run) (http.Handler, *db.Store) {
	t.Helper()
	srv, store, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	for _, v := range []string{"v0", "v1", "v2"} {
		cli.AddImage(dockerpkg.Image{ID: "sha256:img-" + v, RepoTags: []string{appRepo + ":" + v}})
	}
	cli.AddContainer(composeContainer("aaaaaaaaaaaaaaaa", "shop", "web", compose, appRepo+":"+running, "sha256:img-"+running, "running", 200, nil))
	service := "web"
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for i, r := range runs {
		at := base.Add(time.Duration(i) * time.Second)
		job := db.Job{
			ID: fmt.Sprintf("job-%03d", i), App: "myapp", Trigger: r.trigger, Status: r.status, ImageTag: appRepo + ":" + r.tag,
			ComposePath: &compose, Service: &service, CreatedAt: at, UpdatedAt: at,
		}
		if err := store.Insert(job); err != nil {
			t.Fatal(err)
		}
	}
	return srv, store
}

func TestRollback_DefaultIsTheVersionBeforeTheRunningOne(t *testing.T) {
	deploy := func(tag string) run { return run{db.TriggerDeploy, tag, db.StatusSuccess} }
	rollback := func(tag string) run { return run{db.TriggerRollback, tag, db.StatusSuccess} }
	failed := func(tag string) run { return run{db.TriggerDeploy, tag, db.StatusFailed} }
	abc := []run{deploy("v0"), deploy("v1"), deploy("v2")}

	manyFailures := []run{deploy("v0"), deploy("v1")}
	for range 100 {
		manyFailures = append(manyFailures, failed("v9"))
	}

	for name, c := range map[string]struct {
		running string
		runs    []run
		want    string // "": 409
	}{
		"first rollback":                  {"v2", abc, "v1"},
		"second goes one further":         {"v1", append(slices.Clone(abc), rollback("v1")), "v0"},
		"a rolled back version is passed": {"v2", []run{deploy("v0"), deploy("v1"), rollback("v0"), deploy("v2")}, "v0"},
		"nothing older than the running":  {"v0", []run{deploy("v0"), deploy("v1"), rollback("v0")}, ""},
		"drain_failed served the version": {"v2", []run{deploy("v0"), deploy("v1"), failed("v2")}, "v1"},
		"started by hand":                 {"v2", []run{deploy("v0"), deploy("v1")}, "v1"},
		"100 failures after a good job":   {"v1", manyFailures, "v0"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := historyServer(t, c.running, c.runs)
			status := http.StatusOK
			if c.want == "" {
				status = http.StatusConflict
			}
			out, body := postRollback(t, srv, `{"service":"web"}`, authHeader(), status)
			if c.want != "" && out.ImageTag != appRepo+":"+c.want {
				t.Errorf("image_tag = %q, want %s", out.ImageTag, c.want)
			}
			if c.want == "" && !strings.Contains(body, "v1") {
				t.Errorf("the 409 should list what `to` takes, got %s", body)
			}
		})
	}
}

// A job that waits for the worker is the last job of its service, and still is after a restart cut it off.
func TestQueuedJob_IsNamedAsTheLastJobOfItsService(t *testing.T) {
	deployToken := "Bearer " + token.Mint(testSecret, token.Deploy, token.Claims{Repo: appRepo, Project: "shop", Service: "web"}, token.DeployTTL)
	for name, c := range map[string]struct{ path, body, auth string }{
		"rollback":     {"/rollback?async=true", `{"service":"web"}`, authHeader()},
		"deploy token": {"/deploy?async=true", `{"image_tag":"` + appRepo + `:v1"}`, deployToken},
	} {
		t.Run(name, func(t *testing.T) {
			srv, store := historyServer(t, "v2", []run{{db.TriggerDeploy, "v1", db.StatusSuccess}, {db.TriggerDeploy, "v2", db.StatusSuccess}})

			// The one worker is held on a job that found no service, so the next one stays queued.
			held, release := make(chan struct{}, 1), make(chan struct{})
			execOf(t).OnFinish(func() {
				select {
				case held <- struct{}{}:
				default:
				}
				<-release
			})
			t.Cleanup(func() { close(release) })
			doRequest(t, srv, http.MethodPost, "/deploy?async=true", `{"image_tag":"`+appRepo+`:v0","service":"nope"}`, authHeader())
			<-held

			if w := doRequest(t, srv, http.MethodPost, c.path, c.body, c.auth); w.Code != http.StatusOK {
				t.Fatalf("POST %s: %d: %s", c.path, w.Code, w.Body.String())
			}
			last := func() *api.ServiceJob {
				t.Helper()
				var out []api.Service
				w := doRequest(t, srv, http.MethodGet, "/services?service=web", "", authHeader())
				if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out) != 1 {
					t.Fatalf("GET /services: %v: %s", err, w.Body.String())
				}
				return out[0].LastJob
			}
			queued := last()
			if queued.Status != "queued" || queued.ImageTag != appRepo+":v1" {
				t.Fatalf("last_job = %+v, want the queued job of v1", queued)
			}
			store.MarkInterruptedJobsFailed()
			if cut := last(); cut.ID != queued.ID || cut.Failure == nil || cut.Failure.Kind != db.FailureInterrupted {
				t.Errorf("last_job = %+v, want the queued job named as interrupted", cut)
			}
		})
	}
}
