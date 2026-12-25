package api_test

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

// threeServices puts services a, b and c of project shop on the host: two replicas each, one image, one deploy job.
func threeServices(t *testing.T) (http.Handler, *db.Store, *dockertest.Fake) {
	t.Helper()
	srv, store, cli := fullServer(t)
	base := time.Now().UTC().Add(-time.Hour)
	for i, name := range []string{"a", "b", "c"} {
		compose := writeCompose(t, name, "${IMAGE_TAG}")
		repo := appRepo + "-" + name
		cli.AddImage(dockerpkg.Image{ID: "sha256:img-" + name, RepoTags: []string{repo + ":v1"}})
		for _, replica := range []string{"1", "2"} {
			id := name + replica + strings.Repeat("0", 14)
			cli.AddContainer(composeContainer(id, "shop", name, compose, repo+":v1", "sha256:img-"+name, "running", int64(100+i), nil))
			cli.SetHealth(id, "healthy")
		}
		addDeployJob(t, store, "j-"+name, repo+":v1", compose, name, db.StatusSuccess, base)
	}
	return srv, store, cli
}

func getServicesQuery(t *testing.T, srv http.Handler, query string, want int) string {
	t.Helper()
	w := doRequest(t, srv, http.MethodGet, "/services"+query, "", authHeader())
	if w.Code != want {
		t.Fatalf("GET /services%s: expected %d, got %d: %s", query, want, w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestServices_FilterDescribesOnlyThatService(t *testing.T) {
	srv, _, cli := threeServices(t)

	body := getServicesQuery(t, srv, "?service=b", http.StatusOK)
	if !strings.Contains(body, `"service":"b"`) || strings.Contains(body, `"service":"a"`) || strings.Contains(body, `"service":"c"`) {
		t.Errorf("expected only b, got %s", body)
	}
	// Two replicas and the image of one service, and no more.
	if got := cli.Calls("InspectContainer"); got != 2 {
		t.Errorf("InspectContainer calls = %d, want 2", got)
	}
	if got := cli.Calls("InspectImage"); got != 1 {
		t.Errorf("InspectImage calls = %d, want 1", got)
	}
	if got := cli.ListedRepos(); !slices.Equal(got, []string{appRepo + "-b"}) {
		t.Errorf("ListImages asked for %v, want b's repository only", got)
	}
}

func TestServices_FilterByProjectSelectsBetweenSameNamedServices(t *testing.T) {
	srv, _, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	for _, project := range []string{"shop", "blog"} {
		cli.AddContainer(composeContainer("web-"+project+strings.Repeat("0", 8), project, "web", compose, appRepo+":v1", "sha256:img", "running", 100, nil))
	}

	if body := getServicesQuery(t, srv, "?service=web", http.StatusOK); !strings.Contains(body, `"project":"shop"`) || !strings.Contains(body, `"project":"blog"`) {
		t.Errorf("a name both projects have should list both: %s", body)
	}
	body := getServicesQuery(t, srv, "?service=web&project=blog", http.StatusOK)
	if !strings.Contains(body, `"project":"blog"`) || strings.Contains(body, `"project":"shop"`) {
		t.Errorf("expected only blog/web, got %s", body)
	}
}

func TestServices_UnknownServiceIs404ListingTheNames(t *testing.T) {
	srv, _, cli := threeServices(t)

	body := getServicesQuery(t, srv, "?service=nope", http.StatusNotFound)
	for _, want := range []string{"no service", "nope", "shop/a", "shop/b", "shop/c"} {
		if !strings.Contains(body, want) {
			t.Errorf("404 lacks %q: %s", want, body)
		}
	}
	body = getServicesQuery(t, srv, "?service=a&project=other", http.StatusNotFound)
	if !strings.Contains(body, "other") || !strings.Contains(body, "shop/a") {
		t.Errorf("404 for an unknown project: %s", body)
	}
	if got := cli.Calls("InspectContainer") + cli.Calls("InspectImage"); got != 0 {
		t.Errorf("naming the services inspected %d times, want 0", got)
	}
}

func TestServices_ThreeServicesWithTwoReplicasTakeFewDockerCalls(t *testing.T) {
	srv, _, cli := threeServices(t)
	getServicesQuery(t, srv, "", http.StatusOK)

	// At most 3 inspects per service (2 replicas and the image), the list of containers, and one list of images per repository.
	total := cli.Calls("ListContainers") + cli.Calls("ListImages") + cli.Calls("InspectContainer") + cli.Calls("InspectImage")
	if total > 13 {
		t.Errorf("%d docker calls for 3 services, want at most 13", total)
	}
	if got := cli.Calls("ListImages"); got != 3 {
		t.Errorf("ListImages calls = %d, want 3: one per repository shown", got)
	}
	if got := cli.ListedRepos(); !slices.Equal(got, []string{appRepo + "-a", appRepo + "-b", appRepo + "-c"}) {
		t.Errorf("ListImages asked for %v, want the three repositories", got)
	}
	if got := cli.Calls("ListContainers"); got != 1 {
		t.Errorf("ListContainers calls = %d, want 1", got)
	}
}

// Two services that run one repository make one listing of it, not one each.
func TestServices_TwoServicesOfOneRepositoryMakeOneImageListing(t *testing.T) {
	srv, store, cli := fullServer(t)
	base := time.Now().UTC().Add(-time.Hour)
	cli.AddImage(dockerpkg.Image{ID: "sha256:img", RepoTags: []string{appRepo + ":v1"}})
	for i, name := range []string{"a", "b"} {
		compose := writeCompose(t, name, "${IMAGE_TAG}")
		cli.AddContainer(composeContainer(name+"1"+strings.Repeat("0", 14), "shop", name, compose, appRepo+":v1", "sha256:img", "running", int64(100+i), nil))
		addDeployJob(t, store, "j-"+name, appRepo+":v1", compose, name, db.StatusSuccess, base)
	}
	getServicesQuery(t, srv, "", http.StatusOK)
	if got := cli.ListedRepos(); !slices.Equal(got, []string{appRepo}) {
		t.Errorf("ListImages asked for %v, want %s once", got, appRepo)
	}
}

func TestServices_ListingIsCachedAndConcurrentReadsShareOne(t *testing.T) {
	srv, _, cli := threeServices(t)

	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { getServicesQuery(t, srv, "", http.StatusOK) })
	}
	wg.Wait()
	getServicesQuery(t, srv, "", http.StatusOK)
	if got := cli.Calls("ListContainers"); got != 1 {
		t.Errorf("11 reads within the cache window made %d reads of the daemon, want 1", got)
	}

	// A filtered read is never served from the cache.
	getServicesQuery(t, srv, "?service=a", http.StatusOK)
	if got := cli.Calls("ListContainers"); got != 2 {
		t.Errorf("a filtered read made %d reads of the daemon in all, want 2", got)
	}
}

func TestServices_FinishedJobClearsTheCache(t *testing.T) {
	srv, store, cli := rollbackFixture(t)
	if got := getServices(t, srv, authHeader()); len(got) != 1 || len(got[0].Replicas) != 1 {
		t.Fatalf("setup: %+v", got)
	}
	// A second replica appears; the cached listing does not know.
	compose := composeFileOf(t, cli)
	cli.AddContainer(composeContainer("cccccccccccccccc", "shop", "web", compose, appRepo+":v2", "sha256:img-v2", "running", 150, nil))
	cli.SetHealth("cccccccccccccccc", "healthy")
	cachedAt := time.Now()
	if got := getServices(t, srv, authHeader()); len(got[0].Replicas) != 1 {
		t.Fatalf("the listing was read again inside the cache window: %+v", got)
	}

	out, _ := postRollback(t, srv, `{"service":"web"}`, authHeader(), http.StatusOK)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if job, _ := store.Get(out.JobID); job != nil && (job.Status == db.StatusSuccess || job.Status == db.StatusFailed) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the rollback job never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The cache expires on its own cacheTTL after the cached read. If that happened before
	// the job finished, a fresh listing proves nothing: fail rather than pass vacuously.
	const cacheTTL = 2 * time.Second // serviceCacheTTL in services.go; this test is package api_test
	if time.Since(cachedAt) > cacheTTL-500*time.Millisecond {
		t.Fatal("the cached listing expired before the job finished: the test cannot tell a clear from an expiry")
	}
	// The job's status is stored just before the cache is cleared, so the listing must be
	// fresh within 500 ms: only the clear can make it so.
	clearBy := time.Now().Add(500 * time.Millisecond)
	for {
		if got := getServices(t, srv, authHeader()); len(got[0].Replicas) == 2 {
			return
		}
		if time.Now().After(clearBy) {
			t.Fatal("a finished job did not clear the cached listing")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// composeFileOf is the compose path of the first container on the host.
func composeFileOf(t *testing.T, cli *dockertest.Fake) string {
	t.Helper()
	containers := cli.Containers()
	if len(containers) == 0 {
		t.Fatal("no container on the host")
	}
	return containers[0].Labels["com.docker.compose.project.config_files"]
}
