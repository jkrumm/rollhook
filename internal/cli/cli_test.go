package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

const (
	idA   = "7c1e0b2a-0000-4000-8000-000000000001" // web, success
	idB   = "7c1e9d44-0000-4000-8000-000000000002" // api, failed
	idC   = "5d20c441-0000-4000-8000-000000000003" // api, running
	idNew = "aa11bb22-0000-4000-8000-000000000099" // the job a POST /deploy creates
)

func tp(t time.Time) *time.Time { return &t }
func sp(s string) *string       { return &s }

// fake is a RollHook server as far as the CLI sees it.
type fake struct {
	mu       sync.Mutex
	services []Service
	jobs     map[string]*Job
	logs     map[string][]string
	noDone   map[string]bool // the log stream ends without [DONE]
	hold     map[string]bool // the log stream stays open after its lines, like a running job's
	fail     int             // every request answers this status
	// newJob is the state the job POST /deploy creates ends in.
	newJob Job
	// afterLogs runs once a job's log stream has sent its lines, before it ends: a job that finishes while followed.
	afterLogs map[string]func(f *fake)
	// containerLogs is the text GET /jobs/{id}/container-logs serves; a job without an entry has none.
	containerLogs map[string]string
	// serviceLogs is what GET /services/{project}/{service}/logs serves, by "project/service"; a service without an entry is unknown.
	serviceLogs map[string]ServiceLogs
	// serviceLogsQuery is the raw query of the last GET /services/{project}/{service}/logs.
	serviceLogsQuery string

	token, agent string
	deployBody   deployRequest
	deployAsync  string
	dryRunQuery  string
	dryRun       DryRunResult
	rollbackBody rollbackRequest
	rollbackCode int // POST /rollback answers this status when not 0
	query        map[string]string
	// servicesQuery is the raw query of the last GET /services.
	servicesQuery string
	// unfilteredJobs is an older server: GET /jobs ignores every filter and answers every job.
	unfilteredJobs bool
}

func newFake() *fake {
	web := Service{Project: "shop", Service: "web", Image: "ghcr.io/acme/web", Version: "9f2c1ab", Digest: "sha256:" + strings.Repeat("a", 64), State: "running",
		Replicas: []Replica{{ID: "c1", Health: "healthy"}}, RollbackTo: []string{},
		LastJob: &ServiceJob{ID: idA, Status: "success", ImageTag: "ghcr.io/acme/web:9f2c1ab", FinishedAt: tp(now.Add(-12 * time.Minute))}}
	api := Service{Project: "shop", Service: "api", Image: "ghcr.io/acme/api", Version: "41d07e3", Digest: "sha256:" + strings.Repeat("b", 64), State: "running",
		Replicas: []Replica{{ID: "d1", Health: "healthy"}, {ID: "d2", Health: "healthy"}}, RollbackTo: []string{"3b1a9f0"},
		LastJob: &ServiceJob{ID: idB, Status: "failed", ImageTag: "ghcr.io/acme/api:b7710fe", FinishedAt: tp(now.Add(-time.Hour))}}
	lines := []string{"[pull] not pulling", "[rollout] web healthy"}
	return &fake{
		services: []Service{api, web},
		jobs: map[string]*Job{
			idA: {ID: idA, App: "web", Status: "success", ImageTag: "ghcr.io/acme/web:9f2c1ab", CreatedAt: now.Add(-13 * time.Minute), UpdatedAt: now.Add(-12 * time.Minute)},
			idB: {ID: idB, App: "api", Status: "failed", ImageTag: "ghcr.io/acme/api:b7710fe", Error: sp("container unhealthy\nsecond line"), CreatedAt: now.Add(-61 * time.Minute), UpdatedAt: now.Add(-time.Hour)},
			idC: {ID: idC, App: "api", Status: "running", ImageTag: "ghcr.io/acme/api", CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-30 * time.Second)},
		},
		logs:   map[string][]string{idA: lines, idB: lines, idC: lines, idNew: lines},
		noDone: map[string]bool{}, hold: map[string]bool{},
		newJob: Job{ID: idNew, App: "web", Status: "success", ImageTag: "ghcr.io/acme/web:9f2c1ab"},
		query:  map[string]string{},
	}
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.token = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.agent = r.UserAgent()
	status := f.fail
	f.mu.Unlock()
	if status != 0 {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"title": http.StatusText(status), "status": status, "detail": fmt.Sprintf("detail %d", status)})
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/services":
		f.mu.Lock()
		f.servicesQuery = r.URL.RawQuery
		f.mu.Unlock()
		service, project := r.URL.Query().Get("service"), r.URL.Query().Get("project")
		f.mu.Lock()
		all := slices.Clone(f.services)
		f.mu.Unlock()
		if service == "" && project == "" {
			writeJSON(w, all)
			return
		}
		out := []Service{}
		for _, s := range all {
			if (service == "" || s.Service == service) && (project == "" || s.Project == project) {
				out = append(out, s)
			}
		}
		if len(out) == 0 {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"title": "Not Found", "status": 404, "detail": fmt.Sprintf("no service %q; deployable services (project/service): shop/api, shop/web", service)})
			return
		}
		writeJSON(w, out)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/services/") && strings.HasSuffix(r.URL.Path, "/logs"):
		key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/services/"), "/logs")
		f.mu.Lock()
		f.serviceLogsQuery = r.URL.RawQuery
		logs, ok := f.serviceLogs[key]
		f.mu.Unlock()
		if !ok {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"detail": fmt.Sprintf("no service %q; deployable services (project/service): shop/api, shop/web", key)})
			return
		}
		writeJSON(w, logs)
	case r.Method == http.MethodGet && r.URL.Path == "/jobs":
		f.mu.Lock()
		for k := range r.URL.Query() {
			f.query[k] = r.URL.Query().Get(k)
		}
		f.mu.Unlock()
		f.mu.Lock()
		unfiltered := f.unfilteredJobs
		f.mu.Unlock()
		out := []Job{}
		for _, id := range []string{idC, idA, idB} {
			j := *f.jobs[id]
			if unfiltered {
				out = append(out, j)
				continue
			}
			if app := r.URL.Query().Get("app"); app != "" && app != j.App {
				continue
			}
			if st := r.URL.Query().Get("status"); st != "" && st != j.Status {
				continue
			}
			if sv := r.URL.Query().Get("service"); sv != "" && (j.Service == nil || *j.Service != sv) {
				continue
			}
			if cp := r.URL.Query().Get("compose_path"); cp != "" && (j.ComposePath == nil || *j.ComposePath != cp) {
				continue
			}
			if pr := r.URL.Query().Get("project"); pr != "" && j.Project != nil && *j.Project != pr {
				continue
			}
			out = append(out, j)
		}
		writeJSON(w, out)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/container-logs"):
		text, ok := f.containerLogs[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/jobs/"), "/container-logs")]
		if !ok {
			http.Error(w, `{"detail":"job has no container log"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(text))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/logs"):
		f.serveLogs(w, r, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/jobs/"), "/logs"))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/jobs/"):
		// Like the server: an exact ID, else a prefix that one job starts with.
		want := strings.TrimPrefix(r.URL.Path, "/jobs/")
		f.mu.Lock()
		var found []*Job
		for id, j := range f.jobs {
			if id == want {
				found = []*Job{j}
				break
			}
			if strings.HasPrefix(id, want) {
				found = append(found, j)
			}
		}
		f.mu.Unlock()
		switch len(found) {
		case 0:
			http.Error(w, `{"detail":"job not found"}`, http.StatusNotFound)
		case 1:
			writeJSON(w, found[0])
		default:
			http.Error(w, `{"detail":"2 jobs start with prefix"}`, http.StatusConflict)
		}
	case r.Method == http.MethodPost && r.URL.Path == "/rollback":
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewDecoder(r.Body).Decode(&f.rollbackBody)
		if f.rollbackCode != 0 {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(f.rollbackCode)
			_ = json.NewEncoder(w).Encode(map[string]any{"detail": "no earlier version is on the host"})
			return
		}
		job := f.newJob
		job.App = f.rollbackBody.Service
		job.ImageTag = "ghcr.io/acme/" + f.rollbackBody.Service + ":3b1a9f0"
		f.jobs[idNew] = &job
		writeJSON(w, RollbackResult{JobID: idNew, App: job.App, ImageTag: job.ImageTag, Status: "queued"})
	case r.Method == http.MethodPost && r.URL.Path == "/deploy/check":
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewDecoder(r.Body).Decode(&f.deployBody)
		f.dryRunQuery = r.URL.RawQuery
		writeJSON(w, f.dryRun)
	case r.Method == http.MethodPost && r.URL.Path == "/deploy":
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewDecoder(r.Body).Decode(&f.deployBody)
		f.deployAsync = r.URL.Query().Get("async")
		job := f.newJob
		job.App = path.Base(strings.Split(f.deployBody.ImageTag, ":")[0])
		f.jobs[idNew] = &job
		writeJSON(w, DeployResult{JobID: idNew, App: job.App, Status: "queued"})
	default:
		http.NotFound(w, r)
	}
}

func (f *fake) serveLogs(w http.ResponseWriter, r *http.Request, id string) {
	f.mu.Lock()
	lines, noDone, hold := f.logs[id], f.noDone[id], f.hold[id]
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	for _, l := range lines {
		fmt.Fprintf(w, "data: %s\n\n", l)
	}
	w.(http.Flusher).Flush()
	f.mu.Lock()
	after := f.afterLogs[id]
	if after != nil {
		after(f)
	}
	f.mu.Unlock()
	if hold {
		<-r.Context().Done()
		return
	}
	if !noDone {
		fmt.Fprintf(w, "data: %s\n\n", sseDone)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

type result struct {
	code        int
	out, errOut string
}

// plainError writes the JSON error line at the end of errOut as the plain one, so a test of what a failure says
// reads the same in both formats; output_test.go pins the JSON bytes.
func plainError(errOut string) string {
	lines := strings.SplitAfter(errOut, "\n")
	for i, l := range lines {
		var e errorLine
		if !strings.HasPrefix(l, `{"error":`) || json.Unmarshal([]byte(l), &e) != nil {
			continue
		}
		lines[i] = "rollhook: " + e.Error
		if e.Next != "" {
			lines[i] += ": " + e.Next
		}
		lines[i] += "\n"
	}
	return strings.Join(lines, "")
}

// testToken looks like an access token; the fake server does not verify it.
const testToken = "rha_tok"

// call runs one verb against url as the binary does, with testToken.
func call(t *testing.T, url string, args ...string) result {
	t.Helper()
	return callAs(t, Env{URL: url, Token: testToken}, args...)
}

func callAs(t *testing.T, env Env, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	env.Stdout, env.Stderr, env.Now, env.Version = &out, &errOut, func() time.Time { return now }, "1.2.3"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	code := Run(ctx, args[0], args[1:], env)
	return result{code, out.String(), plainError(errOut.String())}
}

func serve(t *testing.T, f *fake) string {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv.URL
}

// closedURL is the address of a server that is gone: connecting to it is refused.
func closedURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	return url
}

var formats = []string{"json", "plain"}

// oneLine asserts stderr is exactly one line.
func oneLine(t *testing.T, label, errOut string) {
	t.Helper()
	if !strings.HasPrefix(errOut, "rollhook: ") || strings.Count(errOut, "\n") != 1 || !strings.HasSuffix(errOut, "\n") {
		t.Errorf("%s: stderr must be one line starting with \"rollhook: \", got %q", label, errOut)
	}
}

// verbs under test: each runs without a flag that needs its own server state.
var verbRuns = map[string][]string{
	"status":        {"status"},
	"status web":    {"status", "web"},
	"deploy":        {"deploy", "ghcr.io/acme/web:9f2c1ab"},
	"deploy --wait": {"deploy", "ghcr.io/acme/web:9f2c1ab", "--wait"},
	"jobs":          {"jobs"},
	"logs":          {"logs", idA},
	"logs service":  {"logs", "--service", "web"},
	"why":           {"why", "web"},
	"verify":        {"verify", "web", "--sha", "9f2c1ab"},
	"rollback":      {"rollback", "web"},
	"dry-run":       {"deploy", "ghcr.io/acme/web:9f2c1ab", "--dry-run"},
}

// An HTTP error maps to one exit code and one stderr line, whatever the verb and format.
func TestVerbs_HTTPErrors(t *testing.T) {
	cases := []struct {
		status int
		code   int
	}{{401, ExitUnauthorised}, {403, ExitUnauthorised}, {404, ExitNotFound}, {409, ExitConflict}, {429, ExitRateLimited}, {500, ExitFailed}}
	for name, args := range verbRuns {
		for _, tc := range cases {
			for _, format := range formats {
				t.Run(fmt.Sprintf("%s/%d/%s", name, tc.status, format), func(t *testing.T) {
					f := newFake()
					f.fail = tc.status
					res := call(t, serve(t, f), append(args[:len(args):len(args)], "--format", format)...)
					want := tc.code
					if tc.status == 404 && (args[0] == "status" || args[0] == "verify" || args[0] == "why" || name == "logs service") {
						want = ExitServerVersion // GET /services does not exist: the server is older than the CLI
					}
					if res.code != want {
						t.Errorf("exit code = %d, want %d (stderr %q)", res.code, want, res.errOut)
					}
					if res.out != "" {
						t.Errorf("stdout = %q, want nothing", res.out)
					}
					oneLine(t, name, res.errOut)
					if want == ExitUnauthorised && !strings.Contains(res.errOut, "ROLLHOOK_TOKEN") {
						t.Errorf("stderr does not name ROLLHOOK_TOKEN: %q", res.errOut)
					}
				})
			}
		}
	}
}

func TestVerbs_ConnectionRefused(t *testing.T) {
	url := closedURL(t)
	for name, args := range verbRuns {
		for _, format := range formats {
			t.Run(name+"/"+format, func(t *testing.T) {
				res := call(t, url, append(args[:len(args):len(args)], "--format", format)...)
				if res.code != ExitNetwork || res.out != "" {
					t.Errorf("exit code = %d, stdout = %q; want %d and nothing", res.code, res.out, ExitNetwork)
				}
				oneLine(t, name, res.errOut)
				if !strings.HasSuffix(strings.TrimSpace(res.errOut), "curl -sS "+url+"/health") {
					t.Errorf("stderr should end with the command to probe the server: %q", res.errOut)
				}
			})
		}
	}
}

func TestVerbs_UnreadableAnswerMeansAnotherServerVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>not json</html>")) }))
	defer srv.Close()
	for _, args := range [][]string{{"status"}, {"jobs"}, {"verify", "web", "--sha", "9f2c1ab"}} {
		res := call(t, srv.URL, args...)
		if res.code != ExitServerVersion {
			t.Errorf("%v: exit code = %d, want %d", args, res.code, ExitServerVersion)
		}
		oneLine(t, args[0], res.errOut)
	}
}

func TestVerbs_EnvironmentAndUsage(t *testing.T) {
	url := serve(t, newFake())
	if res := callAs(t, Env{Token: testToken}, "status"); res.code != ExitUsage || !strings.Contains(res.errOut, "ROLLHOOK_URL is not set") || !strings.HasSuffix(strings.TrimSpace(res.errOut), "export ROLLHOOK_URL=https://<your RollHook host>") {
		t.Errorf("no URL: %+v", res)
	}
	if res := callAs(t, Env{URL: "ftp://x", Token: testToken}, "status"); res.code != ExitUsage {
		t.Errorf("bad URL: %+v", res)
	}
	if res := callAs(t, Env{URL: url}, "status"); res.code != ExitUnauthorised || !strings.Contains(res.errOut, "ROLLHOOK_TOKEN is not set") {
		t.Errorf("no token: %+v", res)
	}
	usage := [][]string{
		{"status", "a", "b"}, {"status", "--nope"}, {"status", "--format", "xml"},
		{"deploy"}, {"deploy", "a", "b"}, {"deploy", "a", "--dry-run", "--wait"},
		{"rollback"}, {"rollback", "a", "b"}, {"validate"}, {"validate", "a", "b"},
		{"jobs", "extra"}, {"jobs", "--status", "weird"}, {"jobs", "--limit", "-1"}, {"jobs", "--limit", "x"},
		{"logs"}, {"logs", "ab"},
		{"verify"}, {"verify", "web"}, {"verify", "web", "--sha", "abc"}, {"verify", "web", "--sha", "zzzzzzzz"}, {"verify", "a", "b", "--sha", "9f2c1ab"},
		{"version", "x"},
	}
	for _, args := range usage {
		res := call(t, url, args...)
		if res.code != ExitUsage || res.out != "" {
			t.Errorf("%v: exit code = %d, stdout = %q; want %d and nothing", args, res.code, res.out, ExitUsage)
		}
		oneLine(t, strings.Join(args, " "), res.errOut)
	}
}

// A value that is not a token, such as ROLLHOOK_SECRET, is refused before anything is sent.
func TestVerbs_RefusesWhatIsNoToken(t *testing.T) {
	for _, tc := range []struct {
		token string
		code  int
	}{
		{"the-master-secret", ExitUnauthorised},
		{"rha_body.mac", ExitOK},
		{"rhd_body.mac", ExitOK},
	} {
		f := newFake()
		res := callAs(t, Env{URL: serve(t, f), Token: tc.token}, "status")
		if res.code != tc.code {
			t.Errorf("%q: %+v", tc.token, res)
		}
		if tc.code != ExitOK && (f.token != "" || !strings.Contains(res.errOut, "not a token") || strings.Contains(res.errOut, tc.token)) {
			t.Errorf("%q: a refusal sends nothing and hides the value: sent %q, stderr %q", tc.token, f.token, res.errOut)
		}
	}
}

func TestVerbs_HelpHasOneExample(t *testing.T) {
	for _, name := range []string{"status", "deploy", "rollback", "validate", "jobs", "logs", "verify", "version"} {
		for _, flagName := range []string{"--help", "-h"} {
			res := callAs(t, Env{}, name, flagName)
			if res.code != ExitOK || res.errOut != "" {
				t.Errorf("%s %s: exit code = %d, stderr = %q", name, flagName, res.code, res.errOut)
			}
			if strings.Count(res.out, "Example:") != 1 || !strings.Contains(res.out, "rollhook "+name) || !strings.Contains(res.out, "--format") {
				t.Errorf("%s %s: help lacks usage, one example or --format:\n%s", name, flagName, res.out)
			}
		}
	}
}

func TestVerbs_SendTokenAndUserAgent(t *testing.T) {
	f := newFake()
	call(t, serve(t, f), "status")
	if f.token != testToken || f.agent != "rollhook-cli/1.2.3" {
		t.Errorf("token = %q, agent = %q", f.token, f.agent)
	}
}

func TestFormatDefaultsFollowTheTerminal(t *testing.T) {
	url := serve(t, newFake())
	if res := callAs(t, Env{URL: url, Token: testToken, Terminal: true}, "version"); res.out != "rollhook 1.2.3\n" {
		t.Errorf("terminal: %q", res.out)
	}
	if res := callAs(t, Env{URL: url, Token: testToken}, "version"); !json.Valid([]byte(res.out)) {
		t.Errorf("pipe: %q is not json", res.out)
	}
	if res := callAs(t, Env{URL: url, Token: testToken, Terminal: true}, "version", "--format", "json"); !strings.Contains(res.out, `"version": "1.2.3"`) {
		t.Errorf("terminal with --format json: %q", res.out)
	}
}

func TestStatus(t *testing.T) {
	url := serve(t, newFake())
	res := call(t, url, "status", "--format", "plain")
	want := `SERVICE  STATE    VERSION  REPLICAS  LAST DEPLOY
api      running  41d07e3  2/2       failed 1h ago
web      running  9f2c1ab  1/1       success 12m ago
`
	if res.code != 0 || res.out != want || res.errOut != "" {
		t.Errorf("plain: code %d\n%q\nwant\n%q\nstderr %q", res.code, res.out, want, res.errOut)
	}

	res = call(t, url, "status", "web", "--format", "json")
	var got []Service
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || res.code != 0 || len(got) != 1 || got[0].Service != "web" || got[0].Version != "9f2c1ab" {
		t.Errorf("json web: code %d, %v, %+v", res.code, err, got)
	}

	res = call(t, url, "status", "shop/api", "--format", "plain")
	if res.code != 0 || !strings.HasPrefix(res.out, "SERVICE") || strings.Count(res.out, "\n") != 2 {
		t.Errorf("project/service: %+v", res)
	}

	for _, format := range formats {
		res = call(t, url, "status", "nope", "--format", format)
		if res.code != ExitNotFound || res.out != "" || !strings.HasSuffix(res.errOut, ": rollhook status\n") {
			t.Errorf("%s unknown service: %+v", format, res)
		}
	}
}

func TestStatus_AsksForOnlyTheServiceItNames(t *testing.T) {
	f := newFake()
	url := serve(t, f)
	for _, tc := range []struct {
		args      []string
		wantQuery string
	}{
		{[]string{"status", "web"}, "service=web"},
		{[]string{"status", "shop/web"}, "project=shop&service=web"},
		{[]string{"status"}, ""},
		{[]string{"verify", "web", "--sha", "9f2c1ab"}, "service=web"},
	} {
		if res := call(t, url, tc.args...); res.code != 0 {
			t.Fatalf("%v: %+v", tc.args, res)
		}
		f.mu.Lock()
		got := f.servicesQuery
		f.mu.Unlock()
		if got != tc.wantQuery {
			t.Errorf("%v asked GET /services?%s, want ?%s", tc.args, got, tc.wantQuery)
		}
	}
}

func TestStatus_UnknownServiceShowsTheNamesTheServerListed(t *testing.T) {
	res := call(t, serve(t, newFake()), "status", "nope", "--format", "plain")
	if res.code != ExitNotFound || !strings.Contains(res.errOut, "shop/api, shop/web") {
		t.Errorf("want ExitNotFound naming the services, got %+v", res)
	}
}

func TestStatus_QualifiesNamesSharedByTwoProjects(t *testing.T) {
	f := newFake()
	other := f.services[1]
	other.Project = "blog"
	other.LastJob, other.Version = nil, ""
	f.services = append(f.services, other)
	res := call(t, serve(t, f), "status", "web", "--format", "plain")
	for _, want := range []string{"blog/web", "shop/web", "aaaaaaaaaaaa"} { // no tag: the digest stands in
		if !strings.Contains(res.out, want) {
			t.Errorf("output lacks %q:\n%s", want, res.out)
		}
	}
}

func TestDeploy(t *testing.T) {
	f := newFake()
	url := serve(t, f)
	for _, format := range formats {
		res := call(t, url, "deploy", "ghcr.io/acme/web:9f2c1ab", "--project", "shop", "--service", "web", "--format", format)
		if res.code != 0 || res.errOut != "" {
			t.Fatalf("%s: %+v", format, res)
		}
		if format == "plain" && res.out != idNew+"  web  queued\n" {
			t.Errorf("plain output %q", res.out)
		}
		if format == "json" {
			var got DeployResult
			if err := json.Unmarshal([]byte(res.out), &got); err != nil || got.JobID != idNew || got.Status != "queued" {
				t.Errorf("json output %q: %v", res.out, err)
			}
		}
	}
	if f.deployAsync != "true" || f.deployBody != (deployRequest{ImageTag: "ghcr.io/acme/web:9f2c1ab", Project: "shop", Service: "web"}) {
		t.Errorf("request: async=%q body=%+v", f.deployAsync, f.deployBody)
	}
}

func TestDeploy_Wait(t *testing.T) {
	for _, format := range formats {
		t.Run("success/"+format, func(t *testing.T) {
			res := call(t, serve(t, newFake()), "deploy", "ghcr.io/acme/web:9f2c1ab", "--wait", "--format", format)
			if res.code != 0 {
				t.Fatalf("%+v", res)
			}
			if res.errOut != "[pull] not pulling\n[rollout] web healthy\n" {
				t.Errorf("the log is progress on stderr, got %q", res.errOut)
			}
			if format == "plain" && res.out != idNew+"  web  success\n" {
				t.Errorf("plain stdout %q", res.out)
			}
			if format == "json" && !strings.Contains(res.out, `"status": "success"`) {
				t.Errorf("json stdout %q", res.out)
			}
		})
		t.Run("failed/"+format, func(t *testing.T) {
			f := newFake()
			f.newJob.Status, f.newJob.Error = "failed", sp("container unhealthy\nmore")
			res := call(t, serve(t, f), "deploy", "ghcr.io/acme/web:9f2c1ab", "--wait", "--format", format)
			if res.code != ExitFailed {
				t.Errorf("exit code = %d, want 1", res.code)
			}
			if !strings.Contains(res.out, "failed") {
				t.Errorf("stdout should still carry the job: %q", res.out)
			}
			last := res.errOut[strings.LastIndex(strings.TrimSuffix(res.errOut, "\n"), "\n")+1:]
			if want := "rollhook: deploy of web failed: container unhealthy: rollhook logs " + idNew + "\n"; last != want {
				t.Errorf("last stderr line %q, want %q", last, want)
			}
		})
		t.Run("pending/"+format, func(t *testing.T) {
			f := newFake()
			f.newJob.Status = "running"
			f.noDone[idNew] = true // the connection broke before the end
			res := call(t, serve(t, f), "deploy", "ghcr.io/acme/web:9f2c1ab", "--wait", "--format", format)
			if res.code != ExitPending || res.out != "" {
				t.Errorf("exit code = %d, stdout = %q; want %d and nothing", res.code, res.out, ExitPending)
			}
			if !strings.HasSuffix(res.errOut, "rollhook logs "+idNew+" --follow\n") {
				t.Errorf("stderr %q", res.errOut)
			}
		})
	}
}

func TestJobs(t *testing.T) {
	f := newFake()
	url := serve(t, f)
	res := call(t, url, "jobs", "--format", "plain")
	if res.code != 0 || !strings.HasPrefix(res.out, "ID") || strings.Count(res.out, "\n") != 4 {
		t.Fatalf("plain: %+v", res)
	}
	for _, row := range []string{"7c1e0b2a  web  success  9f2c1ab  12m ago", "7c1e9d44  api  failed   b7710fe  1h ago", "5d20c441  api  running  -        30s ago"} {
		if !strings.Contains(res.out, row) {
			t.Errorf("plain output lacks %q:\n%s", row, res.out)
		}
	}

	res = call(t, url, "jobs", "--app", "api", "--status", "failed", "--limit", "5", "--format", "json")
	var got []Job
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || len(got) != 1 || got[0].ID != idB || got[0].Error == nil {
		t.Errorf("json: %v %+v", err, got)
	}
	if f.query["app"] != "api" || f.query["status"] != "failed" || f.query["limit"] != "5" {
		t.Errorf("query = %v", f.query)
	}

	res = call(t, url, "jobs", "--app", "nothing", "--format", "json")
	if res.code != 0 || strings.TrimSpace(res.out) != "[]" {
		t.Errorf("no jobs: %+v", res)
	}
}

func TestLogs(t *testing.T) {
	url := serve(t, newFake())
	res := call(t, url, "logs", idA, "--format", "plain")
	if res.code != 0 || res.out != "[pull] not pulling\n[rollout] web healthy\n" || res.errOut != "" {
		t.Errorf("plain: %+v", res)
	}
	res = call(t, url, "logs", idA, "--format", "json")
	if res.code != 0 || !strings.Contains(res.out, `{"step":"pull","msg":"not pulling"}`) {
		t.Errorf("json: %+v", res)
	}
	// A prefix of the ID the tables show.
	res = call(t, url, "logs", "7c1e0b2a", "--format", "plain")
	if res.code != 0 || !strings.Contains(res.out, "[rollout]") {
		t.Errorf("prefix: %+v", res)
	}
	if res = call(t, url, "logs", "7c1e", "--format", "plain"); res.code != ExitConflict || res.out != "" {
		t.Errorf("ambiguous prefix: %+v", res)
	}
	if res = call(t, url, "logs", "ffff", "--format", "plain"); res.code != ExitNotFound {
		t.Errorf("unknown prefix: %+v", res)
	}
	if res = call(t, url, "logs", "ffffffff-0000-4000-8000-000000000000"); res.code != ExitNotFound || !strings.HasSuffix(res.errOut, ": rollhook jobs\n") {
		t.Errorf("unknown ID: %+v", res)
	}
}

func TestLogs_RunningJob(t *testing.T) {
	for _, format := range formats {
		f := newFake()
		f.hold[idC] = true
		res := call(t, serve(t, f), "logs", idC, "--format", format)
		if res.code != ExitPending {
			t.Errorf("%s: exit code = %d, want %d (%+v)", format, res.code, ExitPending, res)
		}
		if !strings.Contains(res.out, "web healthy") {
			t.Errorf("%s: the lines so far are data: %q", format, res.out)
		}
		if !strings.HasSuffix(res.errOut, "rollhook logs "+idC+" --follow\n") {
			t.Errorf("%s: stderr %q", format, res.errOut)
		}
	}
}

func TestLogs_FollowEndsWhenTheJobDoes(t *testing.T) {
	res := call(t, serve(t, newFake()), "logs", idA, "--follow", "--format", "plain")
	if res.code != 0 || !strings.Contains(res.out, "[rollout]") {
		t.Errorf("%+v", res)
	}
}

func TestVerify(t *testing.T) {
	type tc struct {
		name   string
		mutate func(f *fake)
		args   []string
		code   int
		stdout string // plain stdout
		stderr string // suffix of stderr
	}
	for _, c := range []tc{
		{name: "same sha", args: []string{"web", "--sha", "9f2c1ab"}, code: 0, stdout: "web runs 9f2c1ab, 1 of 1 replicas healthy\n"},
		{name: "longer sha", args: []string{"web", "--sha", "9F2C1AB0123456789"}, code: 0, stdout: "web runs 9f2c1ab, 1 of 1 replicas healthy\n"},
		{name: "longer tag", args: []string{"web", "--sha", "9f2c1ab"}, code: 0, stdout: "web runs 9f2c1ab0123456789, 1 of 1 replicas healthy\n",
			mutate: func(f *fake) { f.services[1].Version = "9f2c1ab0123456789" }},
		{name: "another sha", args: []string{"api", "--sha", "1234567"}, code: 1, stderr: "rollhook: api runs 41d07e3, not 1234567: rollhook jobs --app api\n"},
		{name: "failed deploy of the sha", args: []string{"api", "--sha", "b7710fe"}, code: 1, stderr: "rollhook: deploy of b7710fe failed: rollhook logs " + idB + "\n"},
		{name: "failed deploy of the sha with a kind", args: []string{"api", "--sha", "b7710fe0123"}, code: 1,
			stderr: "rollhook: deploy of b7710fe0123 failed (unhealthy): The new container never became healthy: fix its healthcheck.: rollhook logs " + idB + " --container\n",
			mutate: func(f *fake) {
				j := f.services[0].LastJob
				j.Failure, j.HasContainerLog = &ServiceJobFailure{Kind: "unhealthy", Hint: "The new container never became healthy: fix its healthcheck."}, true
			}},
		{name: "tag too short to count", args: []string{"web", "--sha", "9f2c1ab"}, code: 1, stderr: "rollhook: web runs 9f2c, not 9f2c1ab: rollhook jobs --app web\n",
			mutate: func(f *fake) { f.services[1].Version = "9f2c" }},
		{name: "a replica starting", args: []string{"api", "--sha", "41d07e3"}, code: 1, stderr: "rollhook: api runs 41d07e3 but 1 of 2 replicas are not healthy (starting): rollhook status api\n",
			mutate: func(f *fake) { f.services[0].Replicas[1].Health, f.services[0].State = "starting", "starting" }},
		{name: "stopped", args: []string{"web", "--sha", "9f2c1ab"}, code: 1, stderr: "rollhook: web is stopped: no replica runs: rollhook jobs --app web\n",
			mutate: func(f *fake) { f.services[1].Replicas, f.services[1].State = nil, "stopped" }},
		{name: "job running", args: []string{"api", "--sha", "b7710fe"}, code: ExitPending, stderr: "rollhook logs " + idC + " --follow\n",
			mutate: func(f *fake) {
				f.services[0].LastJob = &ServiceJob{ID: idC, Status: "running", ImageTag: "ghcr.io/acme/api:b7710fe"}
			}},
		{name: "job queued", args: []string{"web", "--sha", "9f2c1ab"}, code: ExitPending, stderr: "rollhook logs " + idC + " --follow\n",
			mutate: func(f *fake) { f.services[1].LastJob.ID, f.services[1].LastJob.Status = idC, "queued" }},
		{name: "unknown service", args: []string{"nope", "--sha", "9f2c1ab"}, code: ExitNotFound, stderr: ": rollhook status\n"},
	} {
		for _, format := range formats {
			t.Run(c.name+"/"+format, func(t *testing.T) {
				f := newFake()
				if c.mutate != nil {
					c.mutate(f)
				}
				res := call(t, serve(t, f), append([]string{"verify"}, append(c.args[:len(c.args):len(c.args)], "--format", format)...)...)
				if res.code != c.code {
					t.Fatalf("exit code = %d, want %d (%+v)", res.code, c.code, res)
				}
				if c.stderr != "" && !strings.HasSuffix(res.errOut, c.stderr) {
					t.Errorf("stderr %q does not end with %q", res.errOut, c.stderr)
				}
				if c.code == 0 && res.errOut != "" {
					t.Errorf("stderr %q on success", res.errOut)
				}
				if c.code != 0 && c.code != ExitNotFound {
					oneLine(t, c.name, res.errOut)
				}
				switch {
				case format == "plain" && res.out != c.stdout:
					t.Errorf("stdout %q, want %q", res.out, c.stdout)
				case format == "json" && c.code != ExitNotFound:
					var got verifyResult
					if err := json.Unmarshal([]byte(res.out), &got); err != nil {
						t.Fatalf("stdout %q: %v", res.out, err)
					}
					if got.Verified != (c.code == 0) || (c.code != 0) != (got.Reason != "") {
						t.Errorf("json result %+v for exit code %d", got, c.code)
					}
				}
			})
		}
	}
}

func TestVerify_FailedDeployJSON(t *testing.T) {
	f := newFake()
	j := f.services[0].LastJob
	j.Failure, j.HasContainerLog = &ServiceJobFailure{Kind: "pull_failed", Hint: "Check the registry login."}, false
	res := call(t, serve(t, f), "verify", "api", "--sha", "b7710fe", "--format", "json")
	var got verifyResult
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || res.code != ExitFailed {
		t.Fatalf("%+v: %v", res, err)
	}
	if got.Verified || got.Failure == nil || got.Failure.Kind != "pull_failed" || got.Failure.JobID != idB || got.Failure.Hint != "Check the registry login." {
		t.Errorf("result %+v, failure %+v", got, got.Failure)
	}
	if !strings.HasSuffix(res.errOut, "(pull_failed): Check the registry login.: rollhook logs "+idB+"\n") {
		t.Errorf("stderr %q", res.errOut)
	}
}

// api runs 41d07e3; a deploy of b7710fe is running and, once its log ends, the service runs it.
func deployingFake() *fake {
	f := newFake()
	f.services[0].LastJob = &ServiceJob{ID: idC, Status: "running", ImageTag: "ghcr.io/acme/api:b7710fe"}
	f.afterLogs = map[string]func(*fake){idC: func(f *fake) {
		f.services[0].Version = "b7710fe"
		f.services[0].LastJob = &ServiceJob{ID: idC, Status: "success", ImageTag: "ghcr.io/acme/api:b7710fe", FinishedAt: tp(now)}
	}}
	return f
}

func TestVerify_WaitFollowsARunningJob(t *testing.T) {
	for _, format := range formats {
		res := callAs(t, Env{URL: serve(t, deployingFake()), Token: testToken, VerifyPoll: 10 * time.Millisecond}, "verify", "api", "--sha", "b7710fe", "--wait", "--format", format)
		if res.code != 0 || res.errOut != "" {
			t.Fatalf("%s: %+v", format, res)
		}
		if format == "plain" && res.out != "api runs b7710fe, 2 of 2 replicas healthy\n" {
			t.Errorf("stdout %q", res.out)
		}
		if format == "json" && !strings.Contains(res.out, `"verified": true`) {
			t.Errorf("stdout %q", res.out)
		}
	}
	// Without --wait the same state is a pending deploy.
	if res := call(t, serve(t, deployingFake()), "verify", "api", "--sha", "b7710fe"); res.code != ExitPending {
		t.Errorf("without --wait: %+v", res)
	}
}

func TestVerify_WaitLooksAgainUntilTheDeployShowsUp(t *testing.T) {
	f := newFake()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/services" && n.Add(1) == 3 {
			f.mu.Lock()
			f.services[1].Version = "abcdef0"
			f.services[1].LastJob = &ServiceJob{ID: idA, Status: "success", ImageTag: "ghcr.io/acme/web:abcdef0", FinishedAt: tp(now)}
			f.mu.Unlock()
		}
		f.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	res := callAs(t, Env{URL: srv.URL, Token: testToken, VerifyPoll: 10 * time.Millisecond}, "verify", "web", "--sha", "abcdef0", "--wait", "--format", "plain")
	if res.code != 0 || n.Load() != 3 || res.out != "web runs abcdef0, 1 of 1 replicas healthy\n" {
		t.Errorf("after %d reads: %+v", n.Load(), res)
	}
}

func TestVerify_WaitWithNoJobEndsPendingAtTheTimeout(t *testing.T) {
	for _, format := range formats {
		res := callAs(t, Env{URL: serve(t, newFake()), Token: testToken, VerifyPoll: 10 * time.Millisecond}, "verify", "web", "--sha", "abcdef0", "--wait", "--timeout", "150ms", "--format", format)
		if res.code != ExitPending {
			t.Fatalf("%s: %+v", format, res)
		}
		oneLine(t, format, res.errOut)
		if want := "rollhook: no deploy of abcdef0 finished healthy within 150ms: web runs 9f2c1ab, not abcdef0: rollhook jobs --app web\n"; res.errOut != want {
			t.Errorf("stderr %q, want %q", res.errOut, want)
		}
	}
}

func TestVerify_WaitEndsAtOnceOnAFailedDeployOfTheSha(t *testing.T) {
	f := newFake()
	f.services[0].LastJob.Failure = &ServiceJobFailure{Kind: "unhealthy", Hint: "Fix the healthcheck."}
	res := callAs(t, Env{URL: serve(t, f), Token: testToken, VerifyPoll: time.Hour}, "verify", "api", "--sha", "b7710fe", "--wait", "--timeout", "1h", "--format", "plain")
	if res.code != ExitFailed || !strings.Contains(res.errOut, "deploy of b7710fe failed (unhealthy): Fix the healthcheck.") {
		t.Errorf("%+v", res)
	}
}

func TestVerify_WaitTimeoutMustBePositive(t *testing.T) {
	res := call(t, serve(t, newFake()), "verify", "web", "--sha", "9f2c1ab", "--wait", "--timeout", "0s")
	if res.code != ExitUsage {
		t.Errorf("%+v", res)
	}
}

func TestVerify_ServiceInTwoProjectsNeedsTheProject(t *testing.T) {
	f := newFake()
	other := f.services[1]
	other.Project = "blog"
	f.services = append(f.services, other)
	res := call(t, serve(t, f), "verify", "web", "--sha", "9f2c1ab")
	if res.code != ExitUsage || !strings.HasSuffix(res.errOut, "rollhook verify shop/web --sha 9f2c1ab\n") {
		t.Errorf("%+v", res)
	}
	if res = call(t, serve(t, f), "verify", "shop/web", "--sha", "9f2c1ab"); res.code != 0 {
		t.Errorf("project/service: %+v", res)
	}
}

func TestVersion(t *testing.T) {
	res := callAs(t, Env{}, "version", "--format", "plain")
	if res.code != 0 || res.out != "rollhook 1.2.3\n" {
		t.Errorf("%+v", res)
	}
	res = callAs(t, Env{}, "version", "--format", "json")
	if res.code != 0 || !json.Valid([]byte(res.out)) {
		t.Errorf("%+v", res)
	}
}

func TestRun_UnknownVerb(t *testing.T) {
	if res := callAs(t, Env{}, "bogus"); res.code != ExitUsage {
		t.Errorf("%+v", res)
	}
}

func TestAge(t *testing.T) {
	for d, want := range map[time.Duration]string{-time.Second: "just now", 30 * time.Second: "30s ago", 12 * time.Minute: "12m ago", 5 * time.Hour: "5h ago", 47 * time.Hour: "47h ago", 72 * time.Hour: "3d ago"} {
		if got := age(now, now.Add(-d)); got != want {
			t.Errorf("age(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestImageTag(t *testing.T) {
	for ref, want := range map[string]string{"ghcr.io/a/b:v1": "v1", "localhost:5000/b": "", "localhost:5000/b:x": "x", "b": "", "b:c@sha256:abc": "c"} {
		if got := imageTag(ref); got != want {
			t.Errorf("imageTag(%q) = %q, want %q", ref, got, want)
		}
	}
}
