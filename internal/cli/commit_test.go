package cli

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const testLink = "https://github.com/jkrumm/rollhook/commit/" + testSHA

func TestShip_SendsTheCommitOnlyWithTheDeploy(t *testing.T) {
	s := newShipStack(t)
	code, _, errOut := s.run(t, t.Context(), "my-api", t.TempDir())
	if code != ExitOK {
		t.Fatalf("code %d: %s", code, errOut)
	}
	want := Commit{SHA: testSHA, Message: "Fix the login redirect", Author: "jkrumm", URL: testLink}
	if s.deployed.Commit == nil || *s.deployed.Commit != want {
		t.Errorf("deployed commit = %+v, want %+v", s.deployed.Commit, want)
	}
	if len(s.deploys) != 1 {
		t.Errorf("deploys = %d, want 1", len(s.deploys))
	}
	if strings.Contains(s.checkBody, "commit") {
		t.Errorf("the check carries a commit: %s", s.checkBody)
	}
}

func TestShip_DirtyTreeSendsItsCommitAndKeepsItsTag(t *testing.T) {
	s := newShipStack(t)
	s.status = "?? new.go"
	code, _, errOut := s.run(t, t.Context(), "my-api", t.TempDir())
	if code != ExitOK {
		t.Fatalf("code %d: %s", code, errOut)
	}
	if !strings.Contains(s.deployed.ImageTag, "-dirty-") {
		t.Errorf("tag %q is not dirty", s.deployed.ImageTag)
	}
	if s.deployed.Commit == nil || s.deployed.Commit.SHA != testSHA || s.deployed.Commit.Message != "Fix the login redirect" {
		t.Errorf("commit = %+v", s.deployed.Commit)
	}
}

func TestShip_WithoutACommitSendsNone(t *testing.T) {
	s := newShipStack(t)
	s.noGit = true
	if code, _, errOut := s.run(t, t.Context(), "my-api", t.TempDir()); code != ExitOK || s.deployed.Commit != nil {
		t.Errorf("no git: code %d, commit %+v: %s", code, s.deployed.Commit, errOut)
	}

	s = newShipStack(t)
	if code, _, errOut := s.run(t, t.Context(), "my-api", "--image", "local:dev"); code != ExitOK || s.deployed.Commit != nil {
		t.Errorf("--image: code %d, commit %+v: %s", code, s.deployed.Commit, errOut)
	}

	s = newShipStack(t)
	s.remote = ""
	if code, _, errOut := s.run(t, t.Context(), "my-api", t.TempDir()); code != ExitOK || s.deployed.Commit == nil || s.deployed.Commit.SHA != testSHA || s.deployed.Commit.URL != "" {
		t.Errorf("no origin: code %d, commit %+v: %s", code, s.deployed.Commit, errOut)
	}
}

// A server from before the commit field refuses the body with 422: ship deploys once more, without the commit, and says nothing.
func TestShip_ServerWithoutTheCommitFieldGetsTheDeployOnce(t *testing.T) {
	s := newShipStack(t)
	s.rejectCommit = true
	code, _, errOut := s.run(t, t.Context(), "my-api", t.TempDir())
	if code != ExitOK {
		t.Fatalf("code %d: %s", code, errOut)
	}
	if len(s.deploys) != 2 || s.deploys[0].Commit == nil || s.deploys[1].Commit != nil {
		t.Errorf("deploy bodies = %+v", s.deploys)
	}
	if got := len(slices.DeleteFunc(slices.Clone(s.calls), func(c string) bool { return c != "POST /deploy" })); got != 2 {
		t.Errorf("POST /deploy calls = %d, want 2: %v", got, s.calls)
	}
	if s.deployed.Commit != nil || s.deployed.ImageTag == "" {
		t.Errorf("the second deploy = %+v", s.deployed)
	}
	if strings.Contains(strings.ToLower(errOut), "commit") || strings.Contains(errOut, "422") {
		t.Errorf("stderr says something of the fallback: %s", errOut)
	}
}

func TestCommitLink(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:jkrumm/rollhook.git":                       testLink,
		"https://github.com/jkrumm/rollhook.git":                   testLink,
		"https://x-access-token:s3cret@github.com/jkrumm/rollhook": testLink,
		"ssh://git@github.com:22/jkrumm/rollhook.git":              testLink,
		"git@gitlab.com:group/sub/repo.git":                        "https://gitlab.com/group/sub/repo/-/commit/" + testSHA,
		"https://gitlab.com/group/repo/":                           "https://gitlab.com/group/repo/-/commit/" + testSHA,
		"git@git.example.com:team/repo.git":                        "",
		"/srv/git/repo.git":                                        "",
		"https://github.com/":                                      "",
		"":                                                         "",
	} {
		if got := commitLink(remote, testSHA); got != want {
			t.Errorf("%q: %q, want %q", remote, got, want)
		}
	}
}

func TestSourceCommit_FromGit(t *testing.T) {
	dir := t.TempDir()
	env := Env{Exec: execCommand, Now: fixedNow}
	if got := env.sourceCommit(t.Context(), dir); got != nil {
		t.Errorf("no repository: %+v", got)
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("-c", "user.name=Ada Test", "-c", "user.email=ada@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "Fix the login redirect\n\nA longer body that is not sent.")
	run("remote", "add", "origin", "git@github.com:jkrumm/rollhook.git")
	sha := run("rev-parse", "HEAD")
	got := env.sourceCommit(t.Context(), dir)
	want := Commit{SHA: sha, Message: "Fix the login redirect", Author: "Ada Test", URL: "https://github.com/jkrumm/rollhook/commit/" + sha}
	if got == nil || *got != want {
		t.Errorf("commit = %+v, want %+v", got, want)
	}
}

func TestStatusShowsTheMessageOfTheVersionItRuns(t *testing.T) {
	long := strings.Repeat("x", 70)
	services := []Service{
		{Service: "web", Version: "9f2c1ab", State: "running", LastJob: &ServiceJob{ID: idA, Status: "success", ImageTag: "ghcr.io/acme/web:9f2c1ab", FinishedAt: tp(now), Commit: &Commit{SHA: testSHA, Message: long, Author: "jkrumm"}}},
		{Service: "api", Version: "b7710fe", State: "running", LastJob: &ServiceJob{ID: idB, Status: "failed", ImageTag: "ghcr.io/acme/api:c0ffee1", Commit: &Commit{Message: "Not running"}}},
	}
	var out bytes.Buffer
	env := Env{Stdout: &out, Now: fixedNow}
	if err := env.printStatus(formatPlain, services, false); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if want := []string{"SERVICE", "STATE", "VERSION", "MESSAGE", "REPLICAS", "LAST", "DEPLOY"}; !slices.Equal(strings.Fields(lines[0]), want) {
		t.Errorf("header = %q", lines[0])
	}
	if cut := strings.Repeat("x", 59) + "…"; !strings.Contains(lines[1], cut) || strings.Contains(lines[1], strings.Repeat("x", 60)) {
		t.Errorf("row = %q, want the message cut to 60 characters", lines[1])
	}
	if strings.Contains(out.String(), "Not running") {
		t.Errorf("a job of another version shows its message: %s", out.String())
	}

	out.Reset()
	if err := env.printStatus(formatJSON, services, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), long) {
		t.Errorf("json cut the message: %s", out.String())
	}
}

func TestJobsShowTheMessageBesideTheVersion(t *testing.T) {
	jobs := []Job{
		{ID: idNew, App: "web", Status: "success", ImageTag: "ghcr.io/acme/web:9f2c1ab", UpdatedAt: now, Commit: &Commit{SHA: testSHA, Message: "Fix the login redirect"}},
		{ID: idA, App: "api", Status: "failed", ImageTag: "ghcr.io/acme/api:b7710fe", UpdatedAt: now},
	}
	var out bytes.Buffer
	env := Env{Stdout: &out, Now: fixedNow}
	if err := env.printJobs(formatPlain, jobs, false); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if want := []string{"ID", "APP", "STATUS", "VERSION", "MESSAGE", "WHEN", "KIND", "HINT"}; !slices.Equal(strings.Fields(lines[0]), want) {
		t.Errorf("header = %q", lines[0])
	}
	if !strings.Contains(lines[1], "Fix the login redirect") {
		t.Errorf("row = %q", lines[1])
	}

	out.Reset()
	if err := env.printJobs(formatJSON, jobs, false); err != nil {
		t.Fatal(err)
	}
	var back []Job
	if err := json.Unmarshal(out.Bytes(), &back); err != nil || back[0].Commit == nil || back[0].Commit.SHA != testSHA || back[1].Commit != nil {
		t.Errorf("json = %s (%v)", out.String(), err)
	}
}
