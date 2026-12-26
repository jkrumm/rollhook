package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// doctorFake is the fake with the three routes only doctor reads, and a token it refuses.
type doctorFake struct {
	*fake
	docker   string // what /ready says; "ok" when empty
	shutdown bool
	old      bool // the server has no GET /whoami
}

func (d doctorFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	unhealthyIf := func(bad bool) {
		w.Header().Set("Content-Type", "application/json")
		if bad {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}
	docker := d.docker
	if docker == "" {
		docker = "ok"
	}
	switch r.URL.Path {
	case "/health":
		unhealthyIf(d.shutdown)
		status := "ok"
		if d.shutdown {
			status = "shutting_down"
		}
		_ = json.NewEncoder(w).Encode(serverHealth{Status: status, Version: "1.3.0"})
		return
	case "/ready":
		unhealthyIf(docker != "ok")
		_ = json.NewEncoder(w).Encode(serverReady{Docker: docker})
		return
	case "/whoami":
		if d.old {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			http.Error(w, `{"detail":"invalid access token"}`, http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(whoami{Kind: "access", Scope: "read"})
		return
	}
	d.fake.ServeHTTP(w, r)
}

// healthyFake is the fake with no failed job: every service runs and was deployed.
func healthyFake() *fake {
	f := newFake()
	f.services[0].LastJob.Status = "success"
	return f
}

func serveDoctor(t *testing.T, d doctorFake) string {
	t.Helper()
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	return srv.URL
}

func doctorJSON(t *testing.T, res result) DoctorResult {
	t.Helper()
	var got DoctorResult
	if err := json.Unmarshal([]byte(res.out), &got); err != nil {
		t.Fatalf("%v: %+v", err, res)
	}
	return got
}

func TestDoctor_HealthyServer(t *testing.T) {
	url := serveDoctor(t, doctorFake{fake: healthyFake()})

	res := call(t, url, "doctor", "--format", "json")
	if res.code != ExitOK || res.errOut != "" {
		t.Fatalf("%+v", res)
	}
	got := doctorJSON(t, res)
	if got.ServerVersion != "1.3.0" || got.CLIVersion != "1.2.3" || got.Scope != "read" || got.Docker != "ok" || got.Services == nil || got.Services.Total != 2 {
		t.Errorf("%+v", got)
	}
	if !strings.Contains(res.out, `"unhealthy": []`) {
		t.Errorf("an empty list must be [], not null: %s", res.out)
	}

	res = call(t, url, "doctor", "--format", "plain")
	for _, want := range []string{"server       1.3.0", "scope        read", "services     2", "last failed  -"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("plain output lacks %q:\n%s", want, res.out)
		}
	}
}

func TestDoctor_UnhealthyServicesExit1(t *testing.T) {
	f := newFake() // api's last deploy failed
	f.services[1].State = "unhealthy"
	f.services = append(f.services, Service{Project: "shop", Service: "job", State: "stopped"}, Service{Project: "blog", Service: "web", State: "not_deployed"})
	url := serveDoctor(t, doctorFake{fake: f})

	res := call(t, url, "doctor", "--format", "json")
	if res.code != ExitFailed || !strings.Contains(res.errOut, "rollhook why api") {
		t.Fatalf("%+v", res)
	}
	got := doctorJSON(t, res).Services
	if got.Total != 4 || !slices.Equal(got.Unhealthy, []string{"shop/web"}) || !slices.Equal(got.Stopped, []string{"job", "blog/web"}) || !slices.Equal(got.LastFailed, []string{"api"}) {
		t.Errorf("%+v", got)
	}
}

func TestDoctor_DockerUnreachableAndShutdownExit1(t *testing.T) {
	res := call(t, serveDoctor(t, doctorFake{fake: healthyFake(), docker: "unreachable"}), "doctor", "--format", "json")
	if got := doctorJSON(t, res); res.code != ExitFailed || got.Docker != "unreachable" || got.Services != nil || !strings.Contains(res.errOut, "/ready") {
		t.Errorf("%+v %+v", res, got)
	}
	res = call(t, serveDoctor(t, doctorFake{fake: healthyFake(), shutdown: true}), "doctor")
	if res.code != ExitFailed || !strings.Contains(res.errOut, "shutting down") {
		t.Errorf("%+v", res)
	}
}

func TestDoctor_FailuresToAsk(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no available server", http.StatusServiceUnavailable)
	}))
	t.Cleanup(proxy.Close)
	for _, tc := range []struct {
		name, url, token string
		code             int
	}{
		{"unreachable", closedURL(t), testToken, ExitNetwork},
		{"wrong token", serveDoctor(t, doctorFake{fake: healthyFake()}), "other", ExitUnauthorised},
		{"server without /whoami", serveDoctor(t, doctorFake{fake: healthyFake(), old: true}), testToken, ExitServerVersion},
		{"proxy without a backend", proxy.URL, testToken, ExitNetwork},
	} {
		res := callAs(t, Env{URL: tc.url, Token: tc.token}, "doctor")
		if res.code != tc.code || res.out != "" || res.errOut == "" {
			t.Errorf("%s: %+v, want exit %d and no data", tc.name, res, tc.code)
		}
	}
}

func TestStatus_Check(t *testing.T) {
	f := newFake() // api's last deploy failed, web is fine
	url := serve(t, f)

	res := call(t, url, "status", "--check", "--format", "plain")
	if res.code != ExitFailed || !strings.Contains(res.out, "SERVICE") || !strings.Contains(res.errOut, "last deploy failed: api: rollhook why api") {
		t.Errorf("%+v", res)
	}
	if res = call(t, url, "status", "web", "--check"); res.code != ExitOK {
		t.Errorf("a fine service: %+v", res)
	}
	if res = call(t, url, "status"); res.code != ExitOK {
		t.Errorf("status without --check must not judge: %+v", res)
	}

	f.services[1].State = "stopped"
	res = call(t, url, "status", "web", "--check")
	if res.code != ExitFailed || !strings.Contains(res.errOut, "stopped: web: rollhook jobs --service web") {
		t.Errorf("a stopped service: %+v", res)
	}
}

// --version is version under the name other tools know it by.
func TestVersionFlag(t *testing.T) {
	res := callAs(t, Env{}, "--version", "--format", "plain")
	if res.code != ExitOK || res.out != "rollhook 1.2.3\n" {
		t.Errorf("%+v", res)
	}
}
