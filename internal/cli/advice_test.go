package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// proxyAnswers serves every request with status and a body that is no problem document, as a proxy does
// when it has no route to the server.
func proxyAnswers(t *testing.T, status int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("<html><body>gateway</body></html>"))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A gateway answer without a problem body means the server cannot be reached: exit 7 and the health check.
func TestVerbs_GatewayAnswerWithoutProblemBodyIsNetwork(t *testing.T) {
	for _, status := range []int{502, 503, 504} {
		url := proxyAnswers(t, status)
		for name, args := range verbRuns {
			for _, format := range formats {
				t.Run(fmt.Sprintf("%s/%d/%s", name, status, format), func(t *testing.T) {
					res := call(t, url, append(args[:len(args):len(args)], "--format", format)...)
					if res.code != ExitNetwork || res.out != "" {
						t.Errorf("exit code = %d, stdout %q; want %d and nothing (stderr %q)", res.code, res.out, ExitNetwork, res.errOut)
					}
					oneLine(t, name, res.errOut)
					if !strings.HasSuffix(strings.TrimSpace(res.errOut), "curl -sS "+url+"/health") {
						t.Errorf("stderr should end with the command to probe the server: %q", res.errOut)
					}
				})
			}
		}
	}
}

// A gateway status that carries a problem document is the server's own answer: it stays a failure.
func TestVerbs_GatewayStatusWithProblemBodyStaysFailed(t *testing.T) {
	f := newFake()
	f.fail = 503
	res := call(t, serve(t, f), "jobs")
	if res.code != ExitFailed {
		t.Errorf("exit code = %d, want %d (stderr %q)", res.code, ExitFailed, res.errOut)
	}
}

// A 404 from a proxy that has no route to the server names the route as a cause, next to the version.
func TestStatus_NotFoundFromAProxyNamesTheRoute(t *testing.T) {
	res := call(t, proxyAnswers(t, 404), "status", "web")
	if res.code != ExitServerVersion || !strings.Contains(res.errOut, "no route") {
		t.Errorf("exit code = %d, stderr %q; want %d and a line naming the missing route", res.code, res.errOut, ExitServerVersion)
	}
}

// Each verb's 401 or 403 names the scope that verb needs, so the operator mints the right token.
func TestVerbs_UnauthorisedNamesTheScopeTheVerbNeeds(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		scope string
	}{
		{"status", []string{"status"}, "read"},
		{"jobs", []string{"jobs"}, "read"},
		{"why", []string{"why", "web"}, "read"},
		{"dry-run", []string{"deploy", "ghcr.io/acme/web:9f2c1ab", "--dry-run"}, "read"},
		{"deploy", []string{"deploy", "ghcr.io/acme/web:9f2c1ab"}, "operate"},
		{"deploy --wait", []string{"deploy", "ghcr.io/acme/web:9f2c1ab", "--wait"}, "operate"},
		{"rollback", []string{"rollback", "web"}, "operate"},
	}
	for _, status := range []int{401, 403} {
		f := newFake()
		f.fail = status
		url := serve(t, f)
		for _, tc := range cases {
			t.Run(fmt.Sprintf("%s/%d", tc.name, status), func(t *testing.T) {
				res := call(t, url, tc.args...)
				if res.code != ExitUnauthorised || res.out != "" {
					t.Errorf("exit code = %d, stdout %q; want %d and nothing", res.code, res.out, ExitUnauthorised)
				}
				oneLine(t, tc.name, res.errOut)
				want := "rollhook token create --scope " + tc.scope
				if !strings.HasSuffix(strings.TrimSpace(res.errOut), want) {
					t.Errorf("stderr should end with %q: %q", want, res.errOut)
				}
				if !strings.Contains(res.errOut, "operator mints") || !strings.Contains(res.errOut, "needs a "+tc.scope+" token") {
					t.Errorf("stderr should say the operator mints the token and the scope the verb needs: %q", res.errOut)
				}
			})
		}
	}
}

// A rerun line of a dry run names the service it checked: the flags the user gave come back.
func TestDeployDryRun_RerunLineKeepsTheServiceFlags(t *testing.T) {
	f := newFake()
	f.dryRun = DryRunResult{OK: false, Service: "web", Current: "9f2c1ab", Next: "a1b2c3d", Problems: []Problem{{Kind: "compose_invalid", Message: "no healthcheck", Hint: "add one"}}}
	res := call(t, serve(t, f), "deploy", "ghcr.io/acme/web:9f2c1ab", "--project", "shop", "--service", "web", "--dry-run")
	want := "rollhook deploy ghcr.io/acme/web:9f2c1ab --project shop --service web --dry-run"
	if res.code != ExitFailed || !strings.HasSuffix(strings.TrimSpace(res.errOut), want) {
		t.Errorf("exit code = %d, stderr %q; want %d and a rerun line ending %q", res.code, res.errOut, ExitFailed, want)
	}
}

// A rerun line of validate names the service it checked.
func TestValidate_RerunLineKeepsTheService(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compose.yml")
	compose := "services:\n  web:\n    image: ghcr.io/acme/web:9f2c1ab\n    container_name: web\n"
	if err := os.WriteFile(path, []byte(compose), 0o600); err != nil {
		t.Fatal(err)
	}
	res := callAs(t, Env{}, "validate", path, "--service", "web")
	want := "rollhook validate " + path + " --service web"
	if res.code != ExitFailed || !strings.HasSuffix(strings.TrimSpace(res.errOut), want) {
		t.Errorf("exit code = %d, stderr %q; want %d and a rerun line ending %q", res.code, res.errOut, ExitFailed, want)
	}
}

// A rerun line of an ambiguous verify --wait keeps --wait and the timeout it was given.
func TestVerify_AmbiguousRerunKeepsWaitAndTimeout(t *testing.T) {
	f := newFake()
	other := f.services[1]
	other.Project = "blog"
	f.services = append(f.services, other)
	res := call(t, serve(t, f), "verify", "web", "--sha", "9f2c1ab", "--wait", "--timeout", "90s")
	want := "rollhook verify shop/web --sha 9f2c1ab --wait --timeout 1m30s"
	if res.code != ExitUsage || !strings.HasSuffix(res.errOut, want+"\n") {
		t.Errorf("exit code = %d, stderr %q; want %d and a rerun line ending %q", res.code, res.errOut, ExitUsage, want)
	}
}

// An older server ignores the service filter of GET /jobs and answers every job: why must not show another
// service's failed job as this one's.
func TestWhy_OlderServerIgnoringTheServiceFilterIsRefused(t *testing.T) {
	f := failedApi()
	f.unfilteredJobs = true
	res := call(t, serve(t, f), "why", "web")
	if res.code != ExitServerVersion || res.out != "" {
		t.Errorf("exit code = %d, stdout %q; want %d and nothing", res.code, res.out, ExitServerVersion)
	}
	oneLine(t, "why", res.errOut)
}

// A plain listing asks for no service, so the service a job records is no reason to refuse the server.
func TestJobs_PlainListingIsNotRefused(t *testing.T) {
	res := call(t, serve(t, failedApi()), "jobs")
	if res.code != ExitOK {
		t.Errorf("exit code = %d, want %d (stderr %q)", res.code, ExitOK, res.errOut)
	}
}

func TestJobs_OlderServerIgnoringTheServiceFilterIsRefused(t *testing.T) {
	f := failedApi()
	f.unfilteredJobs = true
	res := call(t, serve(t, f), "jobs", "--service", "web")
	if res.code != ExitServerVersion || res.out != "" {
		t.Errorf("exit code = %d, stdout %q; want %d and nothing", res.code, res.out, ExitServerVersion)
	}
	oneLine(t, "jobs", res.errOut)
}

// isOtherJob is the check behind both: a job the server returns must be of the service, project and compose
// file the question names. A job that predates the recorded fields is not held against the question.
func TestIsOtherJob(t *testing.T) {
	web, api, shop, blog := sp("web"), sp("api"), sp("shop"), sp("blog")
	shopCompose, blogCompose := sp("/apps/shop/compose.yml"), sp("/apps/blog/compose.yml")
	cases := []struct {
		name string
		job  Job
		want bool
	}{
		{"same service, project and compose file", Job{Service: web, Project: shop, ComposePath: shopCompose}, false},
		{"another service", Job{Service: api, Project: shop, ComposePath: shopCompose}, true},
		{"another project", Job{Service: web, Project: blog, ComposePath: blogCompose}, true},
		{"another compose file", Job{Service: web, Project: shop, ComposePath: blogCompose}, true},
		{"predates the recorded fields", Job{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isOtherJob(tc.job, "shop", "web", "/apps/shop/compose.yml"); got != tc.want {
				t.Errorf("isOtherJob = %v, want %v", got, tc.want)
			}
		})
	}
}
