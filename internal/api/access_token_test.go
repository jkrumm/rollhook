package api_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/jobs"
	"github.com/jkrumm/rollhook/internal/middleware"
	"github.com/jkrumm/rollhook/internal/receiver"
	"github.com/jkrumm/rollhook/internal/token"
)

// fullServer wires every route that takes a bearer token the way cmd/rollhook
// does, around a fake daemon the test fills.
func fullServer(t *testing.T) (http.Handler, *db.Store, *dockertest.Fake) {
	t.Helper()
	return fullServerApps(t, "")
}

// dataDirs is the data directory of the server fullServerApps built for a test.
var dataDirs sync.Map

func dataDirOf(t *testing.T) string {
	t.Helper()
	dir, ok := dataDirs.Load(t)
	if !ok {
		t.Fatal("no server was built for this test")
	}
	return dir.(string)
}

// execs is the executor of the server fullServerApps built for a test.
var execs sync.Map

func execOf(t *testing.T) *jobs.Executor {
	t.Helper()
	exec, ok := execs.Load(t)
	if !ok {
		t.Fatal("no server was built for this test")
	}
	return exec.(*jobs.Executor)
}

// fullServerApps is fullServer with ROLLHOOK_APPS_DIR set to appsDir.
func fullServerApps(t *testing.T, appsDir string) (http.Handler, *db.Store, *dockertest.Fake) {
	t.Helper()
	dataDir := t.TempDir()
	dataDirs.Store(t, dataDir)
	t.Cleanup(func() { dataDirs.Delete(t) })
	sqlDB, err := db.Open(dataDir)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	store := db.NewStore(sqlDB)
	cli := dockertest.New()

	cfg := config.Load()
	cfg.DataDir = dataDir
	ctx, cancel := context.WithCancel(context.Background())
	exec := jobs.NewExecutor(ctx, store, cli, cfg)
	execs.Store(t, exec)
	t.Cleanup(func() { execs.Delete(t) })
	t.Cleanup(func() {
		cancel()
		if !exec.Drain(2 * time.Second) {
			t.Error("executor queue did not drain before cleanup")
		}
	})

	r := chi.NewRouter()
	humaCfg := huma.DefaultConfig("RollHook", "test")
	humaCfg.DocsPath = ""
	humaAPI := humachi.New(r, humaCfg)
	humaAPI.UseMiddleware(middleware.HumaAuth(humaAPI, testSecret, nil))
	api.RegisterWhoami(humaAPI, nil)
	api.RegisterDeployCheck(humaAPI, cli, appsDir)
	api.RegisterDeploy(humaAPI, exec, store, cli, cfg.SyncTimeout(), appsDir)
	api.RegisterRollback(humaAPI, exec, store, cli, cfg.SyncTimeout())
	api.RegisterAuthToken(humaAPI, testSecret, "", cli, appsDir)
	api.RegisterJobsAPI(humaAPI, store, dataDir)
	api.RegisterServices(humaAPI, cli, store, appsDir, dataDir, exec)
	r.With(middleware.ChiAuth(testSecret, nil, "stream-job-logs")).Get("/jobs/{id}/logs", api.StreamLogsHandler(store, dataDir, exec.Logs()))
	rc, err := receiver.New(receiver.Config{Dir: t.TempDir(), Secret: testSecret, PublicURL: "https://rollhook.example.com", Loader: cli})
	if err != nil {
		t.Fatalf("receiver: %v", err)
	}
	r.Handle("/v2/", rc)
	r.Handle("/v2/*", rc)
	return r, store, cli
}

func accessHeader(scope token.Scope) string {
	return "Bearer " + token.Mint(testSecret, token.Access, token.Claims{Scope: scope, Name: "test"}, 0)
}

// Every route, every scope: what a token may do and what it is refused, 403
// except where the route answers an unusable credential another way.
func TestAccessTokens_EveryRouteEveryScope(t *testing.T) {
	srv, store, cli := fullServer(t)
	insertJob(t, store, "job-1", "ghcr.io/org/myapp:v1")
	cli.AddImage(dockerpkg.Image{ID: "sha256:aaa", RepoTags: []string{"ghcr.io/org/myapp:v2"}})

	deployBody := `{"image_tag":"ghcr.io/org/myapp:v2"}`
	routes := []struct {
		name, method, path, body string
		read, operate, push      int // 0: 200; else the status expected
	}{
		{"GET /whoami", http.MethodGet, "/whoami", "", 0, 0, 0},
		{"GET /services", http.MethodGet, "/services", "", 0, 0, 0},
		{"GET /services/{project}/{service}/logs", http.MethodGet, "/services/shop/nope/logs", "", http.StatusNotFound, http.StatusNotFound, http.StatusNotFound},
		{"GET /jobs", http.MethodGet, "/jobs", "", 0, 0, 0},
		{"GET /jobs/{id}", http.MethodGet, "/jobs/job-1", "", 0, 0, 0},
		{"GET /jobs/{id}/logs", http.MethodGet, "/jobs/job-1/logs", "", 0, 0, 0},
		{"POST /deploy/check", http.MethodPost, "/deploy/check", deployBody, 0, 0, 0},
		{"POST /deploy", http.MethodPost, "/deploy?async=true", deployBody, http.StatusForbidden, 0, 0},
		{"POST /rollback", http.MethodPost, "/rollback?async=true", `{"service":"nope"}`, http.StatusForbidden, http.StatusNotFound, http.StatusNotFound},
		{"POST /auth/token", http.MethodPost, "/auth/token", `{"image_name":"myapp"}`, http.StatusForbidden, http.StatusForbidden, http.StatusForbidden},
		{"/v2/ ping", http.MethodGet, "/v2/", "", http.StatusUnauthorized, http.StatusUnauthorized, 0},
		{"/v2 manifest", http.MethodGet, "/v2/org/myapp/manifests/v1", "", http.StatusUnauthorized, http.StatusUnauthorized, http.StatusNotFound},
		{"/v2 blob upload", http.MethodPost, "/v2/org/myapp/blobs/uploads/", "", http.StatusUnauthorized, http.StatusUnauthorized, http.StatusAccepted},
	}
	for _, rt := range routes {
		for _, c := range []struct {
			scope token.Scope
			want  int
		}{{token.Read, rt.read}, {token.Operate, rt.operate}, {token.Push, rt.push}} {
			w := doRequest(t, srv, rt.method, rt.path, rt.body, accessHeader(c.scope))
			if c.want == 0 {
				if w.Code != http.StatusOK {
					t.Errorf("%s with %s: expected 200, got %d: %s", rt.name, c.scope, w.Code, w.Body.String())
				}
				continue
			}
			if w.Code != c.want {
				t.Errorf("%s with %s: expected %d, got %d: %s", rt.name, c.scope, c.want, w.Code, w.Body.String())
			}
		}
	}
}

func TestAccessTokens_ForgedOrMissingAreRefused(t *testing.T) {
	srv, store, _ := fullServer(t)
	insertJob(t, store, "job-1", "ghcr.io/org/myapp:v1")
	forged := "Bearer " + token.Mint("not-the-secret", token.Access, token.Claims{Scope: token.Operate}, 0)

	for _, path := range []string{"/services", "/jobs", "/jobs/job-1", "/jobs/job-1/logs"} {
		if w := doRequest(t, srv, http.MethodGet, path, "", forged); w.Code != http.StatusForbidden {
			t.Errorf("forged token on %s: expected 403, got %d", path, w.Code)
		}
		if w := doRequest(t, srv, http.MethodGet, path, "", ""); w.Code != http.StatusUnauthorized {
			t.Errorf("no token on %s: expected 401, got %d", path, w.Code)
		}
	}
}

// A token is no registry credential: neither as a bearer nor as the password of a
// docker login.
func TestAccessTokens_NoRegistryAccess(t *testing.T) {
	srv, _, _ := fullServer(t)
	bearer := strings.TrimPrefix(accessHeader(token.Operate), "Bearer ")
	basic := "Basic " + btoa("rollhook:"+bearer)
	for _, auth := range []string{"Bearer " + bearer, basic} {
		for _, path := range []string{"/v2/", "/v2/org/myapp/blobs/uploads/"} {
			if w := doRequest(t, srv, http.MethodGet, path, "", auth); w.Code != http.StatusUnauthorized {
				t.Errorf("%.12s on %s: expected 401, got %d", auth, path, w.Code)
			}
		}
	}
}

func TestAccessTokens_OperateDeploysOnlyWhatIsOnTheHost(t *testing.T) {
	srv, store, cli := fullServer(t)
	body := `{"image_tag":"ghcr.io/org/myapp:v2"}`

	w := doRequest(t, srv, http.MethodPost, "/deploy?async=true", body, accessHeader(token.Operate))
	if w.Code != http.StatusConflict {
		t.Fatalf("image not on the host: expected 409, got %d: %s", w.Code, w.Body.String())
	}
	if list, _ := store.ListFiltered(db.JobFilter{}, 10); len(list) != 0 {
		t.Errorf("a refused deploy queued %d job(s)", len(list))
	}

	cli.AddImage(dockerpkg.Image{ID: "sha256:aaa", RepoTags: []string{"ghcr.io/org/myapp:v2"}})
	w = doRequest(t, srv, http.MethodPost, "/deploy?async=true", body, accessHeader(token.Operate))
	if w.Code != http.StatusOK {
		t.Fatalf("image on the host: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		JobID  string `json:"job_id"`
		Status string `json:"status"`
	}
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil || out.JobID == "" || out.Status != "queued" {
		t.Errorf("unexpected deploy response %+v (%v)", out, err)
	}
}

// A push token does what an operate token does, so it too deploys only what is on the host.
func TestAccessTokens_PushDeploysOnlyWhatIsOnTheHost(t *testing.T) {
	srv, store, _ := fullServer(t)
	w := doRequest(t, srv, http.MethodPost, "/deploy?async=true", `{"image_tag":"ghcr.io/org/myapp:v2"}`, accessHeader(token.Push))
	if w.Code != http.StatusConflict {
		t.Fatalf("image not on the host: expected 409, got %d: %s", w.Code, w.Body.String())
	}
	if list, _ := store.ListFiltered(db.JobFilter{}, 10); len(list) != 0 {
		t.Errorf("a refused deploy queued %d job(s)", len(list))
	}
}

func TestAccessTokens_ReadTokenCannotDeploy(t *testing.T) {
	srv, store, cli := fullServer(t)
	cli.AddImage(dockerpkg.Image{ID: "sha256:aaa", RepoTags: []string{"ghcr.io/org/myapp:v2"}})
	w := doRequest(t, srv, http.MethodPost, "/deploy?async=true", `{"image_tag":"ghcr.io/org/myapp:v2"}`, accessHeader(token.Read))
	if w.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
	if list, _ := store.ListFiltered(db.JobFilter{}, 10); len(list) != 0 {
		t.Errorf("a refused deploy queued %d job(s)", len(list))
	}
}

// A read token checks a deploy through POST /deploy/check, learns that the image is missing, and
// still cannot reach POST /deploy, with or without ?dry_run=true. The check creates no job.
func TestAccessTokens_ReadTokenChecksADeploy(t *testing.T) {
	srv, store, cli := fullServer(t)
	body := `{"image_tag":"ghcr.io/org/myapp:v2"}`
	read := accessHeader(token.Read)

	check := func() (ok bool, kinds []string) {
		w := doRequest(t, srv, http.MethodPost, "/deploy/check", body, read)
		if w.Code != http.StatusOK {
			t.Fatalf("check with a read token: expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var out struct {
			OK       bool `json:"ok"`
			Problems []struct {
				Kind string `json:"kind"`
			} `json:"problems"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		for _, p := range out.Problems {
			kinds = append(kinds, p.Kind)
		}
		return out.OK, kinds
	}

	if ok, kinds := check(); ok || !slices.Contains(kinds, "image_not_on_host") {
		t.Errorf("image missing: ok=%v problems=%v, want image_not_on_host", ok, kinds)
	}
	cli.AddImage(dockerpkg.Image{ID: "sha256:aaa", RepoTags: []string{"ghcr.io/org/myapp:v2"}})
	if _, kinds := check(); slices.Contains(kinds, "image_not_on_host") {
		t.Errorf("image on the host still reported missing: %v", kinds)
	}

	for _, path := range []string{"/deploy", "/deploy?dry_run=true"} {
		if w := doRequest(t, srv, http.MethodPost, path, body, read); w.Code != http.StatusForbidden {
			t.Errorf("read token on POST %s: expected 403, got %d: %s", path, w.Code, w.Body.String())
		}
	}
	if list, _ := store.ListFiltered(db.JobFilter{}, 10); len(list) != 0 {
		t.Errorf("a check left %d job(s)", len(list))
	}
	if w := doRequest(t, srv, http.MethodPost, "/deploy/check", `{}`, read); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
		t.Errorf("check without image_tag: expected 4xx, got %d", w.Code)
	}
}

// A deploy token is for POST /deploy of its own service only: it cannot call the check.
func TestDeployToken_CannotCallDeployCheck(t *testing.T) {
	srv, _, _ := fullServer(t)
	deploy := "Bearer " + token.Mint(testSecret, token.Deploy, token.Claims{Repo: "ghcr.io/org/myapp", Project: "p", Service: "web"}, time.Hour)
	if w := doRequest(t, srv, http.MethodPost, "/deploy/check", `{"image_tag":"ghcr.io/org/myapp:v2"}`, deploy); w.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
}

// A token the table does not know an operation for is refused on it: the table
// is default deny, so a new route stays closed to agents until it is listed.
func TestAccessTokens_UnlistedRouteIsDenied(t *testing.T) {
	r := chi.NewRouter()
	humaCfg := huma.DefaultConfig("RollHook", "test")
	humaCfg.DocsPath = ""
	humaAPI := humachi.New(r, humaCfg)
	humaAPI.UseMiddleware(middleware.HumaAuth(humaAPI, testSecret, nil))
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-unlisted", Method: http.MethodGet, Path: "/unlisted",
		Security: []map[string][]string{{"bearer": {}}},
	}, func(context.Context, *struct{}) (*struct{}, error) { return &struct{}{}, nil })
	r.With(middleware.ChiAuth(testSecret, nil, "get-unlisted")).Get("/unlisted-chi", func(w http.ResponseWriter, _ *http.Request) {})

	for _, scope := range []token.Scope{token.Read, token.Operate} {
		for _, path := range []string{"/unlisted", "/unlisted-chi"} {
			if w := doRequest(t, r, http.MethodGet, path, "", accessHeader(scope)); w.Code != http.StatusForbidden {
				t.Errorf("%s token on %s: expected 403, got %d", scope, path, w.Code)
			}
		}
	}
	if w := doRequest(t, r, http.MethodGet, "/unlisted", "", "Bearer "+testSecret); w.Code != http.StatusUnauthorized {
		t.Errorf("the secret is no credential: expected 401, got %d", w.Code)
	}
}

func btoa(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
