package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/api"
	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/token"
)

func getServiceLogs(t *testing.T, srv http.Handler, path, auth string) api.ServiceLogs {
	t.Helper()
	w := doRequest(t, srv, http.MethodGet, path, "", auth)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: expected 200, got %d: %s", path, w.Code, w.Body.String())
	}
	var out api.ServiceLogs
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v: %s", err, w.Body.String())
	}
	return out
}

func TestServiceLogs_EachRunningReplicaNewestFirstWithTheTail(t *testing.T) {
	srv, _, cli := fullServer(t)
	compose := writeCompose(t, "a", "${IMAGE_TAG}")
	cli.AddContainer(composeContainer("a1"+strings.Repeat("0", 14), "shop", "a", compose, appRepo+":v1", "sha256:img", "running", 100, nil))
	cli.AddContainer(composeContainer("a2"+strings.Repeat("0", 14), "shop", "a", compose, appRepo+":v1", "sha256:img", "running", 200, nil))
	cli.SetLogs("a1"+strings.Repeat("0", 14), "one\ntwo\nthree\n")
	cli.SetLogs("a2"+strings.Repeat("0", 14), "alpha\nbeta\n")

	got := getServiceLogs(t, srv, "/services/shop/a/logs?tail=2", authHeader())
	if got.Project != "shop" || got.Service != "a" || len(got.Replicas) != 2 {
		t.Fatalf("got %+v", got)
	}
	// a2 was created after a1: it comes first.
	if got.Replicas[0].ID != "a2"+strings.Repeat("0", 10) || strings.Join(got.Replicas[0].Lines, "|") != "alpha|beta" {
		t.Errorf("first replica %+v", got.Replicas[0])
	}
	if got.Replicas[1].ID != "a1"+strings.Repeat("0", 10) || strings.Join(got.Replicas[1].Lines, "|") != "two|three" {
		t.Errorf("second replica %+v", got.Replicas[1])
	}
	if got.Replicas[0].Truncated || got.Replicas[1].Truncated {
		t.Error("a tail is not a truncation")
	}
}

func TestServiceLogs_DefaultTailIs200Lines(t *testing.T) {
	srv, _, cli := threeServices(t)
	var b strings.Builder
	for i := range 300 {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	cli.SetLogs("b1"+strings.Repeat("0", 14), b.String())

	got := getServiceLogs(t, srv, "/services/shop/b/logs", authHeader())
	var lines []string
	for _, r := range got.Replicas {
		if strings.HasPrefix(r.ID, "b1") {
			lines = r.Lines
		}
	}
	if len(lines) != 200 || lines[0] != "line 100" || lines[199] != "line 299" {
		t.Errorf("got %d lines from %q to %q, want the last 200", len(lines), lines[0], lines[len(lines)-1])
	}
}

func TestServiceLogs_CapsEachReplicaAt64KB(t *testing.T) {
	srv, _, cli := threeServices(t)
	line := strings.Repeat("x", 99) + "\n"
	cli.SetLogs("c1"+strings.Repeat("0", 14), strings.Repeat(line, 1000)+"END\n") // 100 KB in 1001 lines

	got := getServiceLogs(t, srv, "/services/shop/c/logs?tail=2000", authHeader())
	var r api.ReplicaLogs
	for _, candidate := range got.Replicas {
		if strings.HasPrefix(candidate.ID, "c1") {
			r = candidate
		}
	}
	if !r.Truncated {
		t.Error("100 KB of output must report truncated")
	}
	total := 0
	for _, l := range r.Lines {
		total += len(l) + 1
	}
	if total > 64<<10 || total < 60<<10 {
		t.Errorf("returned %d bytes, want just under 64 KB", total)
	}
	if r.Lines[len(r.Lines)-1] != "END" {
		t.Errorf("the cap must keep the end, last line %q", r.Lines[len(r.Lines)-1])
	}
	if len(r.Lines[0]) != 99 {
		t.Errorf("the cap must not return the half of a line it cut: %q", r.Lines[0])
	}
}

func TestServiceLogs_StoppedServiceHasNoReplicas(t *testing.T) {
	srv, _, cli := fullServer(t)
	compose := writeCompose(t, "web", "${IMAGE_TAG}")
	cli.AddContainer(composeContainer("web1"+strings.Repeat("0", 8), "shop", "web", compose, appRepo+":v1", "sha256:img", "exited", 100, nil))

	got := getServiceLogs(t, srv, "/services/shop/web/logs", authHeader())
	if got.Replicas == nil || len(got.Replicas) != 0 {
		t.Errorf("replicas = %#v, want an empty list", got.Replicas)
	}
}

func TestServiceLogs_UnknownServiceIs404ListingTheNames(t *testing.T) {
	srv, _, _ := threeServices(t)
	for _, path := range []string{"/services/shop/nope/logs", "/services/other/a/logs"} {
		w := doRequest(t, srv, http.MethodGet, path, "", authHeader())
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "shop/a") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}

func TestServiceLogs_RejectsABadTail(t *testing.T) {
	srv, _, _ := threeServices(t)
	for _, tail := range []string{"0", "-1", "10001", "x"} {
		if w := doRequest(t, srv, http.MethodGet, "/services/shop/a/logs?tail="+tail, "", authHeader()); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("tail=%s: status %d, want 422", tail, w.Code)
		}
	}
}

// The output is the app's own and can hold secrets: a read token may read it, a deploy token and a caller
// with no credential may not.
func TestServiceLogs_Auth(t *testing.T) {
	srv, _, cli := threeServices(t)
	cli.SetLogs("a1"+strings.Repeat("0", 14), "token=hunter2\n")

	for name, auth := range map[string]string{"secret": authHeader(), "read": accessHeader(token.Read), "operate": accessHeader(token.Operate)} {
		got := getServiceLogs(t, srv, "/services/shop/a/logs", auth)
		if len(got.Replicas) != 2 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	w := doRequest(t, srv, http.MethodGet, "/services/shop/a/logs", "", deployTokenHeader())
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "hunter2") {
		t.Errorf("deploy token: %d %s", w.Code, w.Body.String())
	}
	if w := doRequest(t, srv, http.MethodGet, "/services/shop/a/logs", "", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("no credential: status %d, want 401", w.Code)
	}
}

func TestListJobs_FiltersByComposeService(t *testing.T) {
	srv, store, _ := threeServices(t)
	base := time.Now().UTC()
	compose := writeCompose(t, "a", "${IMAGE_TAG}")
	addDeployJob(t, store, "j-a-failed", appRepo+"-a:v2", compose, "a", db.StatusFailed, base)

	w := doRequest(t, srv, http.MethodGet, "/jobs?service=a&status=failed", "", authHeader())
	var jobs []db.Job
	if err := json.Unmarshal(w.Body.Bytes(), &jobs); err != nil || len(jobs) != 1 || jobs[0].ID != "j-a-failed" {
		t.Fatalf("service=a&status=failed: %v %s", err, w.Body.String())
	}
	w = doRequest(t, srv, http.MethodGet, "/jobs?service=b&status=failed", "", authHeader())
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("service=b has no failed job: %s", w.Body.String())
	}
	w = doRequest(t, srv, http.MethodGet, "/jobs?service=a&compose_path="+url.QueryEscape(compose), "", authHeader())
	if err := json.Unmarshal(w.Body.Bytes(), &jobs); err != nil || len(jobs) != 1 || jobs[0].ID != "j-a-failed" {
		t.Errorf("service=a in this compose file lists its one job, got %d: %s", len(jobs), w.Body.String())
	}
	w = doRequest(t, srv, http.MethodGet, "/jobs?service=a&compose_path=%2Fother.yml", "", authHeader())
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("another compose file has no job of service a: %s", w.Body.String())
	}
	w = doRequest(t, srv, http.MethodGet, "/jobs?service=a", "", authHeader())
	if err := json.Unmarshal(w.Body.Bytes(), &jobs); err != nil || len(jobs) != 2 {
		t.Errorf("service=a lists its two jobs, got %d: %s", len(jobs), w.Body.String())
	}
}
