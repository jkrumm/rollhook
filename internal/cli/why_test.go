package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const rolloutOutput = "=== container abc\nstate: exited\n--- output (last lines) ---\nFATAL: cannot open /run/secrets/db\n"

// failedApi is a fake whose api service has a failed latest job (idB), its log, and the container output the rollout saved.
func failedApi() *fake {
	f := newFake()
	f.jobs[idB].Service, f.jobs[idB].ComposePath = sp("api"), sp("/apps/shop/compose.yml")
	f.jobs[idA].Service, f.jobs[idA].ComposePath = sp("web"), sp("/apps/shop/compose.yml")
	f.jobs[idB].Failure = unhealthyFailure()
	f.jobs[idB].Trigger = "deploy"
	var lines []string
	for i := range 30 {
		lines = append(lines, fmt.Sprintf("[step] line %d", i))
	}
	f.logs[idB] = lines
	f.containerLogs = map[string]string{idB: rolloutOutput}
	f.services[0].LastJob.HasContainerLog = true
	return f
}

func TestWhy_FailedJobIsOneObject(t *testing.T) {
	f := failedApi()
	url := serve(t, f)

	res := call(t, url, "why", "api", "--format", "json")
	if res.code != 0 {
		t.Fatalf("%+v", res)
	}
	var got WhyResult
	if err := json.Unmarshal([]byte(res.out), &got); err != nil {
		t.Fatalf("%v: %s", err, res.out)
	}
	if !got.Failed || got.Job == nil || got.Job.ID != idB || !got.Job.Latest {
		t.Errorf("job: %+v", got.Job)
	}
	if got.Failure == nil || got.Failure.Kind != "unhealthy" || got.Failure.Hint == "" || got.Failure.Message == "" {
		t.Errorf("failure: %+v", got.Failure)
	}
	if len(got.JobLog) != 20 || got.JobLog[0] != "[step] line 10" || got.JobLog[19] != "[step] line 29" {
		t.Errorf("job log must be the last 20 lines: %q", got.JobLog)
	}
	if got.ContainerOutput == nil || got.ContainerOutput.Source != "failed_rollout" || !strings.Contains(strings.Join(got.ContainerOutput.Lines, "\n"), "FATAL: cannot open /run/secrets/db") {
		t.Errorf("container output: %+v", got.ContainerOutput)
	}
	if !strings.Contains(got.Summary, "(unhealthy)") {
		t.Errorf("summary %q", got.Summary)
	}

	res = call(t, url, "why", "api", "--format", "plain")
	for _, want := range []string{"shop/api: deploy of ghcr.io/acme/api:b7710fe failed 1h ago (unhealthy)", "job: " + idB, "hint: Read the container output.", "job log (last 20 lines):", "  [step] line 29", "container output (failed rollout, last 40 lines):", "  FATAL: cannot open /run/secrets/db"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("plain output lacks %q:\n%s", want, res.out)
		}
	}
	if strings.Contains(res.out, "[step] line 9\n") {
		t.Error("plain output has more than the last 20 job log lines")
	}
}

func TestWhy_ContainerOutputKeepsTheLast40Lines(t *testing.T) {
	f := failedApi()
	var b strings.Builder
	for i := range 100 {
		fmt.Fprintf(&b, "out %d\n", i)
	}
	f.containerLogs[idB] = b.String()
	res := call(t, serve(t, f), "why", "api", "--format", "json")
	var got WhyResult
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || len(got.ContainerOutput.Lines) != 40 || got.ContainerOutput.Lines[0] != "out 60" {
		t.Errorf("%v %+v", err, got.ContainerOutput)
	}
}

// With no saved output of a failed rollout, a failed job that is the service's latest reads what the replicas print now.
func TestWhy_FallsBackToTheRunningReplicas(t *testing.T) {
	f := failedApi()
	f.containerLogs = nil
	f.serviceLogs = map[string]ServiceLogs{"shop/api": {Project: "shop", Service: "api", Replicas: []ReplicaLogs{
		{ID: "d1", Lines: []string{"boot", "listening"}}, {ID: "d2", Lines: []string{"boot"}}}}}
	url := serve(t, f)

	res := call(t, url, "why", "api", "--format", "json")
	var got WhyResult
	if err := json.Unmarshal([]byte(res.out), &got); err != nil {
		t.Fatal(err)
	}
	if got.ContainerOutput.Source != "running_replica" || strings.Join(got.ContainerOutput.Lines, "|") != "[d1] boot|[d1] listening|[d2] boot" {
		t.Errorf("%+v", got.ContainerOutput)
	}
	if f.serviceLogsQuery != "tail=40" {
		t.Errorf("service logs query %q, want tail=40", f.serviceLogsQuery)
	}

	// A failed job that a later one followed says nothing about what runs now.
	f.services[0].LastJob = &ServiceJob{ID: idC, Status: "running", ImageTag: "ghcr.io/acme/api"}
	res = call(t, url, "why", "api", "--format", "json")
	got = WhyResult{}
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || got.Job.Latest || got.ContainerOutput.Source != "none" || len(got.ContainerOutput.Lines) != 0 {
		t.Errorf("%v %+v %+v", err, got.Job, got.ContainerOutput)
	}
	if !strings.Contains(got.Summary, "a later job 5d20c441 is running") {
		t.Errorf("summary %q", got.Summary)
	}
}

func TestWhy_NoFailedJobSaysSoAndExitsZero(t *testing.T) {
	url := serve(t, newFake())
	for _, format := range formats {
		res := call(t, url, "why", "web", "--format", format)
		if res.code != 0 || res.errOut != "" {
			t.Fatalf("%s: %+v", format, res)
		}
		if format == "plain" {
			if res.out != "shop/web: no failed deploy: the last job 7c1e0b2a is success\n" {
				t.Errorf("plain %q", res.out)
			}
			continue
		}
		var got WhyResult
		if err := json.Unmarshal([]byte(res.out), &got); err != nil || got.Failed || got.Job != nil || got.Failure != nil || got.JobLog == nil || !strings.HasPrefix(got.Summary, "no failed deploy") {
			t.Errorf("json %v %+v", err, got)
		}
	}
}

func TestWhy_AsksOnlyForTheServicesFailedJobs(t *testing.T) {
	f := failedApi()
	call(t, serve(t, f), "why", "api")
	if f.query["service"] != "api" || f.query["compose_path"] != "/apps/shop/compose.yml" || f.query["status"] != "failed" || f.query["limit"] != "1" {
		t.Errorf("GET /jobs query %v", f.query)
	}
}

func TestWhy_JobLogRetentionRemovedSaysSo(t *testing.T) {
	f := failedApi()
	f.logs[idB] = []string{"[log removed by retention policy — see ROLLHOOK_LOG_RETENTION_DAYS]"}
	res := call(t, serve(t, f), "why", "api", "--format", "plain")
	if res.code != 0 || !strings.Contains(res.out, "job log (last 20 lines):\n  [log removed by retention policy") {
		t.Errorf("%+v", res)
	}
}

func TestWhy_UsageAndErrors(t *testing.T) {
	url := serve(t, newFake())
	if res := call(t, url, "why"); res.code != ExitUsage {
		t.Errorf("no service: %+v", res)
	}
	if res := call(t, url, "why", "a", "b"); res.code != ExitUsage {
		t.Errorf("two services: %+v", res)
	}
	res := call(t, url, "why", "nope")
	if res.code != ExitNotFound {
		t.Errorf("unknown service: %+v", res)
	}
	oneLine(t, "why nope", res.errOut)

	f := newFake()
	f.services = append(f.services, Service{Project: "blog", Service: "web", State: "running", Replicas: []Replica{}, RollbackTo: []string{}})
	res = call(t, serve(t, f), "why", "web")
	if res.code != ExitUsage || !strings.Contains(res.errOut, "exists in 2 projects") || !strings.Contains(res.errOut, "rollhook why shop/web") {
		t.Errorf("a name in two projects: %+v", res)
	}
	if res := call(t, serve(t, f), "why", "blog/web"); res.code != 0 {
		t.Errorf("project/service: %+v", res)
	}
}

func TestWhy_HTTPErrors(t *testing.T) {
	for status, want := range map[int]int{401: ExitUnauthorised, 403: ExitUnauthorised, 500: ExitFailed} {
		f := newFake()
		f.fail = status
		res := call(t, serve(t, f), "why", "api")
		if res.code != want {
			t.Errorf("status %d: exit %d, want %d: %s", status, res.code, want, res.errOut)
		}
		oneLine(t, fmt.Sprint(status), res.errOut)
	}
}

func TestLogs_Service(t *testing.T) {
	f := newFake()
	f.serviceLogs = map[string]ServiceLogs{
		"shop/web": {Project: "shop", Service: "web", Replicas: []ReplicaLogs{{ID: "c1", Lines: []string{"listening", "GET /"}}}},
		"shop/api": {Project: "shop", Service: "api", Replicas: []ReplicaLogs{{ID: "d1", Lines: []string{"a"}}, {ID: "d2", Lines: []string{"b"}}}},
	}
	url := serve(t, f)

	res := call(t, url, "logs", "--service", "web", "--tail", "50", "--format", "plain")
	if res.code != 0 || res.out != "listening\nGET /\n" {
		t.Errorf("one replica plain: %+v", res)
	}
	if f.serviceLogsQuery != "tail=50" {
		t.Errorf("query %q", f.serviceLogsQuery)
	}
	res = call(t, url, "logs", "--service", "shop/api", "--format", "plain")
	if res.out != "[d1] a\n[d2] b\n" {
		t.Errorf("two replicas plain: %q", res.out)
	}
	if f.serviceLogsQuery != "" {
		t.Errorf("no --tail must send none, got %q", f.serviceLogsQuery)
	}
	res = call(t, url, "logs", "--service", "api", "--format", "json")
	if res.out != "{\"replica\":\"d1\",\"msg\":\"a\"}\n{\"replica\":\"d2\",\"msg\":\"b\"}\n" {
		t.Errorf("json: %q", res.out)
	}
}

func TestLogs_ServiceWithoutReplicasSaysSoOnStderr(t *testing.T) {
	f := newFake()
	f.serviceLogs = map[string]ServiceLogs{"shop/web": {Project: "shop", Service: "web", Replicas: []ReplicaLogs{}}}
	res := call(t, serve(t, f), "logs", "--service", "web")
	if res.code != 0 || res.out != "" || !strings.Contains(res.errOut, "no running replica") {
		t.Errorf("%+v", res)
	}
}

func TestLogs_ServiceReplicaThatCouldNotBeRead(t *testing.T) {
	f := newFake()
	f.serviceLogs = map[string]ServiceLogs{"shop/web": {Project: "shop", Service: "web", Replicas: []ReplicaLogs{{ID: "c1", Lines: []string{}, Error: "reading the output failed: boom"}}}}
	res := call(t, serve(t, f), "logs", "--service", "web")
	if res.code != ExitFailed || !strings.Contains(res.errOut, "c1: reading the output failed: boom") {
		t.Errorf("%+v", res)
	}
}

func TestLogs_ServiceUnknownAndUsage(t *testing.T) {
	url := serve(t, newFake())
	if res := call(t, url, "logs", "--service", "nope"); res.code != ExitNotFound {
		t.Errorf("unknown: %+v", res)
	}
	for name, args := range map[string][]string{
		"with a job":       {"logs", idA, "--service", "web"},
		"with follow":      {"logs", "--service", "web", "--follow"},
		"with --container": {"logs", "--service", "web", "--container"},
		"negative tail":    {"logs", "--service", "web", "--tail", "-1"},
		"tail on a job":    {"logs", idA, "--tail", "5"},
	} {
		if res := call(t, url, args...); res.code != ExitUsage {
			t.Errorf("%s: %+v", name, res)
		}
	}
}

func TestLogs_ContainerTail(t *testing.T) {
	f := newFake()
	f.containerLogs = map[string]string{idB: "one\ntwo\nthree\n"}
	url := serve(t, f)
	if res := call(t, url, "logs", idB, "--container", "--tail", "2", "--format", "plain"); res.out != "two\nthree\n" {
		t.Errorf("plain %q", res.out)
	}
	if res := call(t, url, "logs", idB, "--container", "--tail", "9", "--format", "plain"); res.out != "one\ntwo\nthree\n" {
		t.Errorf("a tail longer than the output keeps it all: %q", res.out)
	}
	if res := call(t, url, "logs", idB, "--container", "--tail", "1", "--format", "json"); res.out != "{\"msg\":\"three\"}\n" {
		t.Errorf("json %q", res.out)
	}
}

func TestJobs_ServiceFilter(t *testing.T) {
	f := newFake()
	f.jobs[idB].Service = sp("api")
	f.jobs[idC].Service = sp("api")
	f.jobs[idA].Service = sp("web")
	res := call(t, serve(t, f), "jobs", "--service", "api", "--format", "json")
	var got []Job
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || len(got) != 2 || f.query["service"] != "api" {
		t.Errorf("%v %+v query=%v", err, got, f.query)
	}
}

// A service name two projects share must not answer with the other project's failed job.
func TestWhy_IgnoresAFailedJobOfTheSameServiceNameInAnotherProject(t *testing.T) {
	f := failedApi()
	f.services = append(f.services, Service{Project: "blog", Service: "api", State: "running", Replicas: []Replica{}, RollbackTo: []string{},
		LastJob: &ServiceJob{ID: idA, Status: "success", ImageTag: "ghcr.io/acme/api:1"}})
	f.jobs[idA].ComposePath = sp("/apps/blog/compose.yml") // blog/api's newest job succeeded; shop/api's (idB) failed
	f.jobs[idA].Service = sp("api")

	res := call(t, serve(t, f), "why", "blog/api", "--format", "json")
	var got WhyResult
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || got.Failed || got.Job != nil {
		t.Errorf("blog/api has no failed job: %v %s", err, res.out)
	}
	res = call(t, serve(t, f), "why", "shop/api", "--format", "json")
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || !got.Failed || got.Job.ID != idB {
		t.Errorf("shop/api failed in %s: %v %s", idB, err, res.out)
	}
}

// Two stacks started from one compose file differ only in their project.
func TestWhy_IgnoresAFailedJobOfAnotherProjectOfTheSameComposeFile(t *testing.T) {
	f := failedApi()
	f.services = append(f.services, Service{Project: "staging", Service: "api", State: "running", Replicas: []Replica{}, RollbackTo: []string{},
		LastJob: &ServiceJob{ID: idA, Status: "success", ImageTag: "ghcr.io/acme/api:1"}})
	f.jobs[idA].Service, f.jobs[idA].ComposePath, f.jobs[idA].Project = sp("api"), f.jobs[idB].ComposePath, sp("staging")
	f.jobs[idB].Project = sp("shop")

	res := call(t, serve(t, f), "why", "staging/api", "--format", "json")
	var got WhyResult
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || got.Failed {
		t.Errorf("staging/api has no failed job: %v %s", err, res.out)
	}
}
