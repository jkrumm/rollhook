package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func unhealthyFailure() *Failure {
	code := 1
	return &Failure{
		Kind:      "unhealthy",
		Message:   "container abc became unhealthy",
		Hint:      "Read the container output.",
		Container: &ContainerFailure{ID: "abc", ExitCode: &code},
	}
}

func TestDeploy_Wait_FailureNamesKindHintAndTheContainerLog(t *testing.T) {
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			f := newFake()
			f.newJob.Status, f.newJob.Error, f.newJob.Failure = "failed", sp("container abc became unhealthy"), unhealthyFailure()
			res := call(t, serve(t, f), "deploy", "ghcr.io/acme/web:9f2c1ab", "--wait", "--format", format)

			if res.code != ExitFailed {
				t.Errorf("exit code = %d, want %d", res.code, ExitFailed)
			}
			last := res.errOut[strings.LastIndex(strings.TrimSuffix(res.errOut, "\n"), "\n")+1:]
			want := "rollhook: deploy of web failed (unhealthy): container abc became unhealthy — Read the container output.: rollhook logs " + idNew + " --container\n"
			if last != want {
				t.Errorf("last stderr line %q, want %q", last, want)
			}
			if format == "plain" && res.out != idNew+"  web  failed  unhealthy\n" {
				t.Errorf("plain stdout %q", res.out)
			}
			if format == "json" {
				var job Job
				if err := json.Unmarshal([]byte(res.out), &job); err != nil || job.Failure == nil || job.Failure.Kind != "unhealthy" || job.Failure.Container == nil {
					t.Errorf("json stdout must carry the failure: %v %q", err, res.out)
				}
			}
		})
	}
}

func TestDeploy_Wait_FailureWithoutContainerPointsAtTheJobLog(t *testing.T) {
	f := newFake()
	f.newJob.Status, f.newJob.Error = "failed", sp("compose file invalid")
	f.newJob.Failure = &Failure{Kind: "compose_invalid", Message: "compose file invalid", Hint: "Fix the compose file."}
	res := call(t, serve(t, f), "deploy", "ghcr.io/acme/web:9f2c1ab", "--wait")

	if !strings.HasSuffix(res.errOut, "(compose_invalid): compose file invalid — Fix the compose file.: rollhook logs "+idNew+"\n") {
		t.Errorf("stderr %q", res.errOut)
	}
}

func TestDeploy_Wait_FailureNamesTrace(t *testing.T) {
	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	for _, c := range []struct{ name, trace, suffix string }{
		{"with a trace id", traceID, " (trace " + traceID + ")"},
		{"without a trace id", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake()
			f.newJob.Status, f.newJob.Error, f.newJob.Failure = "failed", sp("container abc became unhealthy"), unhealthyFailure()
			f.newJob.TraceID = c.trace
			res := call(t, serve(t, f), "deploy", "ghcr.io/acme/web:9f2c1ab", "--wait")

			if res.code != ExitFailed {
				t.Errorf("exit code = %d, want %d", res.code, ExitFailed)
			}
			last := res.errOut[strings.LastIndex(strings.TrimSuffix(res.errOut, "\n"), "\n")+1:]
			want := "rollhook: deploy of web failed (unhealthy): container abc became unhealthy — Read the container output." + c.suffix + ": rollhook logs " + idNew + " --container\n"
			if last != want {
				t.Errorf("last stderr line %q, want %q", last, want)
			}
		})
	}
}

func TestJobs_ShowKindAndHint(t *testing.T) {
	f := newFake()
	f.jobs[idB].Failure = unhealthyFailure()
	url := serve(t, f)

	res := call(t, url, "jobs", "--format", "plain")
	if res.code != 0 {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(res.out, "KIND") || !strings.Contains(res.out, "HINT") {
		t.Errorf("the table lacks KIND and HINT:\n%s", res.out)
	}
	if !strings.Contains(res.out, "unhealthy  Read the container output.") {
		t.Errorf("the failed job's row lacks its kind and hint:\n%s", res.out)
	}

	res = call(t, url, "jobs", "--status", "failed", "--format", "json")
	var got []Job
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || len(got) != 1 || got[0].Failure == nil || got[0].Failure.Hint == "" {
		t.Errorf("json must carry the failure: %v %+v", err, got)
	}
}

func TestLogs_Container(t *testing.T) {
	f := newFake()
	f.containerLogs = map[string]string{idB: "=== container abc\nlisten EADDRINUSE\n"}
	url := serve(t, f)

	res := call(t, url, "logs", idB, "--container", "--format", "plain")
	if res.code != 0 || res.out != "=== container abc\nlisten EADDRINUSE\n" || res.errOut != "" {
		t.Errorf("plain: %+v", res)
	}

	res = call(t, url, "logs", idB, "--container", "--format", "json")
	if res.code != 0 || !strings.Contains(res.out, `{"msg":"listen EADDRINUSE"}`) {
		t.Errorf("json: %+v", res)
	}

	res = call(t, url, "logs", idA, "--container")
	if res.code != ExitNotFound || res.out != "" || !strings.Contains(res.errOut, "no container log") {
		t.Errorf("a job without a container log: %+v", res)
	}

	res = call(t, url, "logs", idB, "--container", "--follow")
	if res.code != ExitUsage {
		t.Errorf("--container with --follow: %+v", res)
	}
}
