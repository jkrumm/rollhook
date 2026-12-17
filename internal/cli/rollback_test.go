package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRollback(t *testing.T) {
	f := newFake()
	url := serve(t, f)
	for _, format := range formats {
		res := call(t, url, "rollback", "web", "--to", "3b1a9f0", "--project", "shop", "--format", format)
		if res.code != 0 || res.errOut != "" {
			t.Fatalf("%s: %+v", format, res)
		}
		if format == "plain" && res.out != idNew+"  web  queued\n" {
			t.Errorf("plain output %q", res.out)
		}
		if format == "json" {
			var got RollbackResult
			if err := json.Unmarshal([]byte(res.out), &got); err != nil || got.JobID != idNew || got.ImageTag != "ghcr.io/acme/web:3b1a9f0" {
				t.Errorf("json output %q: %v", res.out, err)
			}
		}
	}
	if f.rollbackBody != (rollbackRequest{Service: "web", Project: "shop", To: "3b1a9f0"}) {
		t.Errorf("request body %+v", f.rollbackBody)
	}
}

func TestRollback_Wait(t *testing.T) {
	res := call(t, serve(t, newFake()), "rollback", "web", "--wait", "--format", "plain")
	if res.code != 0 || res.out != idNew+"  web  success\n" {
		t.Errorf("%+v", res)
	}

	f := newFake()
	f.newJob.Status, f.newJob.Error = "failed", sp("container unhealthy\nmore")
	res = call(t, serve(t, f), "rollback", "web", "--wait")
	if res.code != ExitFailed || !strings.HasSuffix(res.errOut, "rollhook: rollback of web failed: container unhealthy: rollhook logs "+idNew+"\n") {
		t.Errorf("%+v", res)
	}
}

func TestRollback_ConflictPointsAtStatus(t *testing.T) {
	f := newFake()
	f.rollbackCode = 409
	res := call(t, serve(t, f), "rollback", "api", "--to", "gone")
	if res.code != ExitConflict || !strings.HasSuffix(strings.TrimSpace(res.errOut), "rollhook status api") {
		t.Errorf("%+v", res)
	}
}

func TestDeploy_DryRun(t *testing.T) {
	f := newFake()
	f.dryRun = DryRunResult{OK: true, Service: "web", ComposePath: "/srv/web/compose.yml", Current: "9f2c1ab", Next: "a1b2c3d", Problems: []Problem{}}
	url := serve(t, f)

	res := call(t, url, "deploy", "ghcr.io/acme/web:a1b2c3d", "--dry-run", "--format", "plain")
	if res.code != 0 || res.out != "web  9f2c1ab -> a1b2c3d  ok\n" {
		t.Errorf("ok run: %+v", res)
	}
	if f.dryRunQuery != "dry_run=true" {
		t.Errorf("query %q", f.dryRunQuery)
	}
	if f.deployAsync != "" || len(f.jobs) != 3 {
		t.Errorf("a dry run must not queue a job: async=%q jobs=%d", f.deployAsync, len(f.jobs))
	}

	f.dryRun = DryRunResult{OK: false, Service: "web", Current: "9f2c1ab", Next: "a1b2c3d", Problems: []Problem{
		{Kind: "ports", Message: "service must not expose ports", Hint: "remove ports:"},
		{Kind: "healthcheck", Message: "service must define healthcheck", Hint: "add a healthcheck:"},
	}}
	for _, format := range formats {
		res = call(t, url, "deploy", "ghcr.io/acme/web:a1b2c3d", "--dry-run", "--format", format)
		if res.code != ExitFailed {
			t.Errorf("%s: exit code = %d, want 1", format, res.code)
		}
		if !strings.Contains(res.errOut, "would fail: 2 problems") {
			t.Errorf("%s: stderr %q", format, res.errOut)
		}
		for _, want := range []string{"ports", "healthcheck"} {
			if !strings.Contains(res.out, want) {
				t.Errorf("%s: stdout lacks %q: %s", format, want, res.out)
			}
		}
	}
}

func writeCompose(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "compose.yml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const healthy = "    healthcheck:\n      test: [CMD, 'true']\n      interval: 5s\n      timeout: 3s\n      retries: 3\n"

func TestValidate_NeedsNoServer(t *testing.T) {
	ok := writeCompose(t, "services:\n  web:\n    image: ${IMAGE_TAG:-myapp:v1}\n"+healthy)
	res := callAs(t, Env{}, "validate", ok, "--format", "plain")
	if res.code != 0 || res.out != "web  ok\n" {
		t.Errorf("%+v", res)
	}
	res = callAs(t, Env{}, "validate", ok, "--format", "json")
	var got ValidateResult
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || !got.OK || len(got.Services) != 1 || got.Services[0].Problems == nil {
		t.Errorf("json %q: %v", res.out, err)
	}
}

func TestValidate_TwoProblemsAreTwoProblems(t *testing.T) {
	bad := writeCompose(t, "services:\n  web:\n    image: ${IMAGE_TAG:-myapp:v1}\n    ports: ['80:80']\n")
	res := callAs(t, Env{}, "validate", bad, "--format", "json")
	if res.code != ExitFailed {
		t.Errorf("exit code = %d, want 1", res.code)
	}
	var got ValidateResult
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || got.OK || len(got.Services) != 1 || len(got.Services[0].Problems) != 2 {
		t.Errorf("json %q: %v", res.out, err)
	}
	oneLine(t, "validate", res.errOut)
	if !strings.Contains(res.errOut, "2 problems") {
		t.Errorf("stderr %q", res.errOut)
	}

	res = callAs(t, Env{}, "validate", bad, "--format", "plain")
	if !strings.Contains(res.out, "ports: ") || !strings.Contains(res.out, "healthcheck: ") || !strings.Contains(res.out, "fix: ") {
		t.Errorf("plain output %q", res.out)
	}
}

func TestValidate_FileWithNothingToDeploy(t *testing.T) {
	none := writeCompose(t, "services:\n  db:\n    image: postgres:17\n")
	res := callAs(t, Env{}, "validate", none, "--format", "json")
	var got ValidateResult
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || res.code != ExitFailed || got.OK || got.Services[0].Problems[0].Kind != "no_deployable_service" {
		t.Errorf("%+v: %v", res, err)
	}
	// --service names one the file lacks.
	res = callAs(t, Env{}, "validate", none, "--service", "web", "--format", "json")
	if res.code != ExitFailed || !strings.Contains(res.out, "service_not_found") {
		t.Errorf("%+v", res)
	}
}
