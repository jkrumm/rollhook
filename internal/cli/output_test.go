package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// raw runs a verb and returns stdout and stderr byte for byte.
func raw(t *testing.T, url string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(context.Background(), args[0], args[1:], Env{URL: url, Token: testToken, Stdout: &out, Stderr: &errOut, Now: func() time.Time { return now }})
	return code, out.String(), errOut.String()
}

func keys(m map[string]any) string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func objects(t *testing.T, doc string) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := json.Unmarshal([]byte(doc), &out); err != nil {
		t.Fatalf("%v: %q", err, doc)
	}
	return out
}

func TestOutput_StatusIsSlimUnlessFullOrOneService(t *testing.T) {
	url := serve(t, newFake())
	_, out, _ := raw(t, url, "status")
	for _, s := range objects(t, out) {
		if got := keys(s); got != "last_job name replicas replicas_healthy state version" {
			t.Errorf("slim keys = %q", got)
		}
		if got := keys(s["last_job"].(map[string]any)); got != "finished_at id status" {
			t.Errorf("last_job keys = %q", got)
		}
	}
	for _, args := range [][]string{{"status", "--full"}, {"status", "api"}} {
		_, out, _ = raw(t, url, args...)
		if got := keys(objects(t, out)[0]); got != "digest image last_job project replicas rollback_to service state version" {
			t.Errorf("%v: full keys = %q", args, got)
		}
	}
}

func TestOutput_StatusOfNineServicesIsSmall(t *testing.T) {
	f := newFake()
	f.services = nil
	for i := range 9 {
		job := fmt.Sprintf("7c1e0b2a-0000-4000-8000-%012d", i)
		f.services = append(f.services, Service{Project: "production", Service: fmt.Sprintf("application-%d", i), Image: "ghcr.io/acme/application",
			Version: strings.Repeat("a", 40), Digest: "sha256:" + strings.Repeat("a", 64), State: "running",
			Replicas: []Replica{{ID: "c1", Health: "healthy"}, {ID: "c2", Health: "healthy"}}, RollbackTo: []string{strings.Repeat("b", 40)},
			LastJob: &ServiceJob{ID: job, Status: "success", ImageTag: "ghcr.io/acme/application:" + strings.Repeat("a", 40), FinishedAt: tp(now)}})
	}
	code, out, _ := raw(t, serve(t, f), "status")
	if code != 0 || len(objects(t, out)) != 9 || len(out) >= 3000 {
		t.Errorf("code %d, %d bytes:\n%s", code, len(out), out)
	}
}

func TestOutput_JobsDropsComposePathAndTraceUnlessFull(t *testing.T) {
	f := newFake()
	f.jobs[idA].ComposePath, f.jobs[idA].TraceID = sp("/srv/a/compose.yml"), "abc"
	url := serve(t, f)
	_, out, _ := raw(t, url, "jobs")
	if strings.Contains(out, "compose_path") || strings.Contains(out, "trace_id") || f.query["limit"] != "10" {
		t.Errorf("slim: limit %q\n%s", f.query["limit"], out)
	}
	_, out, _ = raw(t, url, "jobs", "--full", "--limit", "3")
	if !strings.Contains(out, "compose_path") || !strings.Contains(out, "trace_id") || f.query["limit"] != "3" {
		t.Errorf("full: limit %q\n%s", f.query["limit"], out)
	}
}

func TestOutput_JobsWithNoMatchSaysSo(t *testing.T) {
	url := serve(t, newFake())
	for _, filter := range []string{"--app", "--service"} {
		code, out, errOut := raw(t, url, "jobs", filter, "nothing")
		if code != 0 || strings.TrimSpace(out) != "[]" || errOut != "rollhook: no job matches "+filter+" nothing: rollhook status\n" {
			t.Errorf("%s: %d %q %q", filter, code, out, errOut)
		}
	}
}

func TestOutput_LogsAreOneCompactObjectALine(t *testing.T) {
	f := newFake()
	f.logs[idA] = []string{"[2026-12-17T11:48:00Z] [rollout] web <healthy>", "plain line"}
	_, out, _ := raw(t, serve(t, f), "logs", idA)
	want := `{"ts":"2026-12-17T11:48:00Z","step":"rollout","msg":"web <healthy>"}
{"msg":"plain line"}
`
	if out != want {
		t.Errorf("got %q", out)
	}
}

func TestOutput_ErrorIsJSONOnStderr(t *testing.T) {
	url := serve(t, newFake())
	for args, want := range map[string]string{
		"status nope":              `{"error":"no service \"nope\"; deployable services (project/service): shop/api, shop/web","code":4,"next":"rollhook status"}`,
		"jobs --bogus":             `{"error":"flag provided but not defined: -bogus","code":2,"next":"rollhook jobs --help"}`,
		"frobnicate --format=json": `{"error":"unknown command \"frobnicate\"","code":2,"next":"rollhook --help"}`,
		"status a b --format json": `{"error":"status takes at most one service, got 2","code":2,"next":"rollhook status --help"}`,
	} {
		_, out, errOut := raw(t, url, strings.Fields(args)...)
		if out != "" || errOut != want+"\n" {
			t.Errorf("%s: stdout %q stderr %q", args, out, errOut)
		}
	}
	if _, _, errOut := raw(t, url, "status", "a", "b", "--format", "plain"); errOut != "rollhook: status takes at most one service, got 2: rollhook status --help\n" {
		t.Errorf("plain: %q", errOut)
	}
}

// A server that predates the name filter answers every service, so the CLI names them itself.
func TestOutput_UnknownServiceListsNames(t *testing.T) {
	err := noService("nope", []Service{{Project: "shop", Service: "api"}, {Project: "shop", Service: "web"}})
	if want := `no service "nope"; services (project/service): shop/api, shop/web: rollhook status`; err.Error() != want {
		t.Errorf("%q", err.Error())
	}
}

func TestOutput_RollbackOfAnUnknownServicePointsAtStatus(t *testing.T) {
	f := newFake()
	f.rollbackCode = 404
	code, _, errOut := raw(t, serve(t, f), "rollback", "nope")
	if code != ExitNotFound || !strings.Contains(errOut, `"next":"rollhook status"`) {
		t.Errorf("%d %q", code, errOut)
	}
}

func TestOutput_HelpNamesFieldsAndExitCodes(t *testing.T) {
	for name := range verbs {
		_, out, _ := raw(t, "", name, "--help")
		if strings.Count(out, "Output (json): ") != 1 || !strings.Contains(out, "Exit 0") {
			t.Errorf("%s --help:\n%s", name, out)
		}
	}
	for _, flagName := range []string{"--follow", "--container", "--tail", "--service", "--format"} {
		logs := Usage[strings.Index(Usage, "rollhook logs <job-id>"):strings.Index(Usage, "rollhook why")]
		if !strings.Contains(logs, flagName) {
			t.Errorf("usage lacks logs %s", flagName)
		}
	}
}
