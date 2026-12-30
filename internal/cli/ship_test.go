package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const testSHA = "9f2c1ab4d5e6f708192a3b4c5d6e7f8091a2b3c4"

// shipStack is the server and the docker and git of one ship. calls records both in order.
type shipStack struct {
	srv                       *httptest.Server
	calls                     []string
	argv                      [][]string
	envs                      [][]string
	scope, platform           string
	problems                  []Problem
	jobStatus                 string
	rev, status               string
	noGit, noDocker, noBuildx bool
	fails                     string // the docker subcommand that exits 1
	pushConfig                []byte
	pushDir                   string
	pushDirMode, pushFileMode os.FileMode
	contextsLink              string
	onPush                    func()
	deployed                  deployRequest
	deploys                   []deployRequest // every POST /deploy body, in order
	checkBody                 string          // the raw body of POST /deploy/check
	log, remote               string          // what git log and git remote get-url origin print
	rejectCommit              bool            // POST /deploy answers 422 to a body with a commit, as a server from before the field
	whoamiStatus              int             // GET /whoami answers this status when not 0
}

// testLog is what git log -1 prints for the commit of newShipStack: sha, author name and message, NUL-separated.
const testLog = testSHA + "\x00jkrumm\x00Fix the login redirect\n\nThe body is not sent.\n"

type exitError int

func (e exitError) Error() string { return "exit status" }
func (e exitError) ExitCode() int { return int(e) }

func newShipStack(t *testing.T) *shipStack {
	t.Helper()
	s := &shipStack{scope: "push", platform: "linux/arm64", jobStatus: "success", rev: testSHA, log: testLog, remote: "git@github.com:jkrumm/rollhook.git"}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls = append(s.calls, r.Method+" "+r.URL.Path)
		job := Job{ID: idNew, App: "my-api", Status: s.jobStatus}
		switch r.URL.Path {
		case "/whoami":
			if s.whoamiStatus != 0 {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(s.whoamiStatus)
				_, _ = w.Write([]byte(`{"detail":"token refused"}`))
				return
			}
			writeJSON(w, whoami{Kind: "access", Scope: s.scope, Platform: s.platform})
		case "/deploy/check":
			raw, _ := io.ReadAll(r.Body)
			s.checkBody = string(raw)
			problems := append([]Problem{{Kind: "image_not_on_host", Message: "m", Hint: "h"}}, s.problems...)
			writeJSON(w, DryRunResult{Service: "api", Current: "v1", Next: "v2", Problems: problems})
		case "/deploy":
			var body deployRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.deploys = append(s.deploys, body)
			if s.rejectCommit && body.Commit != nil {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"detail":"unknown field commit"}`))
				return
			}
			s.deployed = body
			writeJSON(w, DeployResult{JobID: idNew, App: "my-api", Status: "queued"})
		case "/jobs/" + idNew + "/logs":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: [rollout] api healthy\n\ndata: [DONE]\n\n")
		case "/jobs/" + idNew:
			writeJSON(w, job)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *shipStack) exec(t *testing.T) func(context.Context, Command) error {
	return func(_ context.Context, c Command) error {
		if c.Args[0] == "git" {
			switch {
			case s.noGit:
				return exitError(128)
			case c.Args[3] == "rev-parse":
				_, _ = io.WriteString(c.Stdout, s.rev+"\n")
			case c.Args[3] == "log":
				_, _ = io.WriteString(c.Stdout, s.log)
			case c.Args[3] == "remote":
				if s.remote == "" {
					return exitError(2) // no origin
				}
				_, _ = io.WriteString(c.Stdout, s.remote+"\n")
			default:
				_, _ = io.WriteString(c.Stdout, s.status)
			}
			return nil
		}
		s.calls = append(s.calls, "docker "+c.Args[1])
		s.argv = append(s.argv, c.Args)
		s.envs = append(s.envs, c.Env)
		if s.noDocker {
			return &exec.Error{Name: "docker", Err: exec.ErrNotFound}
		}
		if c.Args[1] == "buildx" && s.noBuildx {
			return exitError(1)
		}
		if c.Args[1] == "push" {
			s.pushDir = strings.TrimPrefix(c.Env[0], "DOCKER_CONFIG=")
			dir, err := os.Stat(s.pushDir)
			if err != nil {
				t.Fatal(err)
			}
			file, err := os.Stat(filepath.Join(s.pushDir, "config.json"))
			if err != nil {
				t.Fatal(err)
			}
			s.pushDirMode, s.pushFileMode = dir.Mode().Perm(), file.Mode().Perm()
			s.pushConfig, _ = os.ReadFile(filepath.Join(s.pushDir, "config.json"))
			s.contextsLink, _ = os.Readlink(filepath.Join(s.pushDir, "contexts"))
			if s.onPush != nil {
				s.onPush()
			}
		}
		if c.Args[1] == s.fails {
			_, _ = io.WriteString(c.Stderr, "boom\n")
			return exitError(17)
		}
		return nil
	}
}

func (s *shipStack) run(t *testing.T, ctx context.Context, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut strings.Builder
	code := Run(ctx, "ship", args, Env{URL: s.srv.URL, Token: testToken, Stdout: &out, Stderr: &errOut, Exec: s.exec(t)})
	for _, argv := range s.argv {
		if strings.Contains(strings.Join(argv, " "), testToken) {
			t.Errorf("the token is in an argument: %v", argv)
		}
	}
	return code, out.String(), errOut.String()
}

func (s *shipStack) host() string { return strings.TrimPrefix(s.srv.URL, "http://") }

func (s *shipStack) command(sub string) []string {
	for _, argv := range s.argv {
		if argv[1] == sub {
			return argv
		}
	}
	return nil
}

func userDockerConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "contexts"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := `{"currentContext":"orbstack","credsStore":"osxkeychain","credHelpers":{"x":"y"},"auths":{"other":{"auth":"b3RoZXI="}},"proxies":{"default":{"httpProxy":"p"}},"HttpHeaders":{"A":"b"}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_CONFIG", dir)
	return dir
}

func TestShip_BuildsPushesAndDeploys(t *testing.T) {
	user := userDockerConfig(t)
	s := newShipStack(t)
	dir := t.TempDir()
	code, out, errOut := s.run(t, t.Context(), "my-api", dir, "--", "--build-arg", "A=B", "-f", "d/Dockerfile")
	if code != ExitOK {
		t.Fatalf("code %d: %s", code, errOut)
	}
	ref := s.host() + "/my-api:" + testSHA
	want := []string{"docker version", "GET /whoami", "POST /deploy/check", "docker buildx", "docker build", "docker push", "POST /deploy", "GET /jobs/" + idNew + "/logs", "GET /jobs/" + idNew}
	if !slices.Equal(s.calls, want) {
		t.Errorf("calls = %v, want %v", s.calls, want)
	}
	if got, want := s.command("build"), []string{"docker", "build", "--platform", "linux/arm64", "--load", "-t", ref, "--build-arg", "A=B", "-f", "d/Dockerfile", dir}; !slices.Equal(got, want) {
		t.Errorf("build = %v, want %v", got, want)
	}
	if !slices.Contains(s.envs[2], "BUILDX_NO_DEFAULT_ATTESTATIONS=1") {
		t.Errorf("build env = %v", s.envs[2])
	}
	if got := s.command("push"); !slices.Equal(got, []string{"docker", "push", ref}) {
		t.Errorf("push = %v", got)
	}
	if s.deployed.ImageTag != ref {
		t.Errorf("deployed %q", s.deployed.ImageTag)
	}
	var job Job
	if err := json.Unmarshal([]byte(out), &job); err != nil || job.Status != "success" {
		t.Errorf("stdout = %q (%v)", out, err)
	}

	var config map[string]json.RawMessage
	if err := json.Unmarshal(s.pushConfig, &config); err != nil {
		t.Fatal(err)
	}
	auth := base64.StdEncoding.EncodeToString([]byte("rollhook:" + testToken))
	if got, want := string(config["auths"]), `{"`+s.host()+`":{"auth":"`+auth+`"}}`; got != want {
		t.Errorf("auths = %s, want %s", got, want)
	}
	for _, key := range []string{"currentContext", "proxies", "HttpHeaders"} {
		if config[key] == nil {
			t.Errorf("%s is not kept: %s", key, s.pushConfig)
		}
	}
	if config["credsStore"] != nil || config["credHelpers"] != nil {
		t.Errorf("a credential store is kept: %s", s.pushConfig)
	}
	if s.pushDirMode != 0o700 || s.pushFileMode != 0o600 {
		t.Errorf("modes = %o and %o", s.pushDirMode, s.pushFileMode)
	}
	if s.contextsLink != filepath.Join(user, "contexts") {
		t.Errorf("contexts link = %q", s.contextsLink)
	}
	if _, err := os.Stat(s.pushDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("push config not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(user, "contexts")); err != nil {
		t.Errorf("the user's contexts are gone: %v", err)
	}
}

func TestShip_RemovesTheCredentialsWhenThePushFailsOrIsInterrupted(t *testing.T) {
	userDockerConfig(t)
	for name, interrupt := range map[string]bool{"failed": false, "interrupted": true} {
		s := newShipStack(t)
		s.fails = "push"
		ctx, cancel := context.WithCancel(t.Context())
		if interrupt {
			s.onPush = cancel
		}
		code, out, errOut := s.run(t, ctx, "my-api", t.TempDir())
		cancel()
		if code != ExitFailed || out != "" || slices.Contains(s.calls, "POST /deploy") {
			t.Errorf("%s: code %d, stdout %q, calls %v", name, code, out, s.calls)
		}
		if !interrupt && (!strings.Contains(errOut, "docker push failed (docker exit code 17)") || !strings.Contains(errOut, "rollhook doctor")) {
			t.Errorf("%s: %s", name, errOut)
		}
		if _, err := os.Stat(s.pushDir); s.pushDir == "" || !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: push config %q not removed: %v", name, s.pushDir, err)
		}
	}
}

func TestShip_StopsBeforeABuild(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*shipStack)
		code int
		says string
	}{
		"no docker":     {func(s *shipStack) { s.noDocker = true }, ExitFailed, "docker is not on PATH"},
		"daemon silent": {func(s *shipStack) { s.fails = "version" }, ExitFailed, "does not answer: boom"},
		"operate token": {func(s *shipStack) { s.scope = "operate" }, ExitUnauthorised, "rollhook token create --scope push"},
		"token refused": {func(s *shipStack) { s.whoamiStatus = 401 }, ExitUnauthorised, "rollhook token create --scope push"},
		"server problem": {func(s *shipStack) {
			s.problems = []Problem{{Kind: "discover", Message: "no service", Hint: "declare it"}}
		}, ExitFailed, "1 problem"},
	} {
		s := newShipStack(t)
		tc.set(s)
		code, out, errOut := s.run(t, t.Context(), "my-api", t.TempDir())
		if code != tc.code || !strings.Contains(errOut, tc.says) {
			t.Errorf("%s: code %d: %s", name, code, errOut)
		}
		if slices.Contains(s.calls, "docker build") || slices.Contains(s.calls, "docker push") {
			t.Errorf("%s: built or pushed: %v", name, s.calls)
		}
		if name == "server problem" && (!strings.Contains(out, `"kind": "discover"`) || strings.Contains(out, "image_not_on_host")) {
			t.Errorf("%s: stdout %s", name, out)
		}
	}
}

func TestShip_DryRun(t *testing.T) {
	s := newShipStack(t)
	dir := t.TempDir()
	code, out, errOut := s.run(t, t.Context(), "team/my-api", dir, "--dry-run", "--tag", "v2")
	var plan shipPlan
	if err := json.Unmarshal([]byte(out), &plan); err != nil || code != ExitOK {
		t.Fatalf("code %d, %v: %s%s", code, err, out, errOut)
	}
	if !plan.OK || len(plan.Problems) != 0 || plan.Image != s.host()+"/team/my-api:v2" || plan.Platform != "linux/arm64" || plan.Context != dir {
		t.Errorf("plan = %+v", plan)
	}
	if slices.Contains(s.calls, "docker build") || slices.Contains(s.calls, "POST /deploy") {
		t.Errorf("calls = %v", s.calls)
	}
	_, out, _ = s.run(t, t.Context(), "my-api", dir, "--dry-run", "--format", "plain")
	if !strings.HasPrefix(out, "build "+dir+" for linux/arm64, push "+s.host()+"/my-api:"+testSHA+", deploy\napi  v1 -> v2  ok\n") {
		t.Errorf("plain = %q", out)
	}
}

// The rerun line of a failed ship is a command a shell reads as the one that was run: --dry-run is ship's
// flag, so it stands before "--", and a word with a space or a quote stays one word.
func TestShip_RerunLineKeepsFlagsAndWords(t *testing.T) {
	s := newShipStack(t)
	s.problems = []Problem{{Kind: "discover", Message: "no service", Hint: "declare it"}}
	dir := filepath.Join(t.TempDir(), "my app")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, errOut := s.run(t, t.Context(), "my-api", dir, "--format", "plain", "--", "--build-arg", "NAME=it's a b")
	want := "rollhook ship my-api '" + dir + `' --dry-run -- --build-arg 'NAME=it'\''s a b'`
	if !strings.Contains(errOut, want) {
		t.Errorf("stderr %q lacks %q", errOut, want)
	}
}

func fixedNow() time.Time { return now }

// The same answers from a real git: no repository, a commit, then a change.
func TestShip_TagFromGit(t *testing.T) {
	dir := t.TempDir()
	env := Env{Exec: execCommand, Now: fixedNow}
	if got := env.sourceTag(t.Context(), dir); got != "20261217T120000" {
		t.Errorf("no repository: %q", got)
	}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	head, err := exec.CommandContext(t.Context(), "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("git rev-parse: %v", err)
	}
	sha := strings.TrimSpace(string(head))
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "gone")) // as a git hook sets it, for its own repository
	if got := env.sourceTag(t.Context(), dir); got != sha {
		t.Errorf("clean: %q, want %q", got, sha)
	}
	if out, err := exec.CommandContext(t.Context(), "git", "config", "--file", filepath.Join(dir, ".git", "config"), "status.showUntrackedFiles", "no").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "new"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := env.sourceTag(t.Context(), dir); got != sha[:12]+"-dirty-20261217T120000" {
		t.Errorf("dirty: %q", got)
	}
}

// --clean ships a commit or nothing, and says so before it asks docker or the server.
func TestShip_Clean(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*shipStack)
		want int
	}{
		"clean":  {func(*shipStack) {}, ExitOK},
		"dirty":  {func(s *shipStack) { s.status = "?? new.go" }, ExitFailed},
		"no git": {func(s *shipStack) { s.noGit = true }, ExitFailed},
	} {
		s := newShipStack(t)
		tc.set(s)
		code, _, errOut := s.run(t, t.Context(), "my-api", t.TempDir(), "--clean")
		if code != tc.want {
			t.Errorf("%s: code %d, want %d: %s", name, code, tc.want, errOut)
		}
		if tc.want != ExitOK && (s.command("version") != nil || slices.Contains(s.calls, "GET /whoami") || !strings.Contains(errOut, "git status")) {
			t.Errorf("%s: calls %v: %s", name, s.calls, errOut)
		}
	}
	s := newShipStack(t)
	if code, _, _ := s.run(t, t.Context(), "my-api", "--image", "local:dev", "--clean"); code != ExitUsage {
		t.Errorf("with --image: code %d", code)
	}
}

func TestShip_Image(t *testing.T) {
	s := newShipStack(t)
	code, _, errOut := s.run(t, t.Context(), "my-api", "--image", "local:dev")
	if code != ExitOK {
		t.Fatalf("code %d: %s", code, errOut)
	}
	// The image was not built from this checkout, so its tag is a time, which verify takes for no commit.
	got := s.command("tag")
	if len(got) != 4 || got[2] != "local:dev" || !strings.HasPrefix(got[3], s.host()+"/my-api:") {
		t.Fatalf("tag = %v", got)
	}
	if tag := imageTag(got[3]); !noCommitTag.MatchString(strings.ToLower(tag)) {
		t.Errorf("tag %q reads as a commit", tag)
	}
	if s.command("build") != nil {
		t.Errorf("built: %v", s.calls)
	}

	s = newShipStack(t)
	s.fails = "image"
	if code, _, errOut := s.run(t, t.Context(), "my-api", "--image", "gone:dev"); code != ExitNotFound || slices.Contains(s.calls, "GET /whoami") {
		t.Errorf("missing image: code %d: %s", code, errOut)
	}
}

func TestShip_Platform(t *testing.T) {
	dir := t.TempDir()
	s := newShipStack(t)
	s.platform, s.noBuildx = "", true
	_, _, errOut := s.run(t, t.Context(), "my-api", dir)
	if got := s.command("build"); slices.Contains(got, "--platform") || slices.Contains(got, "--load") {
		t.Errorf("build = %v", got)
	}
	if !strings.Contains(errOut, "does not say its platform") {
		t.Errorf("stderr = %s", errOut)
	}

	s = newShipStack(t)
	s.run(t, t.Context(), "my-api", dir, "--", "--platform=linux/amd64")
	if got := s.command("build"); slices.Contains(got, "--platform") || !slices.Contains(got, "--platform=linux/amd64") {
		t.Errorf("build = %v", got)
	}
}

func TestShip_Failures(t *testing.T) {
	s := newShipStack(t)
	s.fails = "build"
	code, _, errOut := s.run(t, t.Context(), "my-api", t.TempDir())
	if code != ExitFailed || !strings.Contains(errOut, "docker build failed (docker exit code 17)") || slices.Contains(s.calls, "docker push") {
		t.Errorf("build: code %d: %s", code, errOut)
	}
	s = newShipStack(t)
	s.jobStatus = "failed"
	code, out, errOut := s.run(t, t.Context(), "my-api", t.TempDir())
	if code != ExitFailed || !strings.Contains(out, `"status": "failed"`) || !strings.Contains(errOut, "deploy of my-api failed") {
		t.Errorf("deploy: code %d: %s%s", code, out, errOut)
	}
}

func TestShip_Usage(t *testing.T) {
	s := newShipStack(t)
	for _, args := range [][]string{
		{}, {"my-api:v1"}, {"My-api"}, {"https://x/my-api"}, {"ghcr.io/acme/api"}, {"localhost/api"}, {"my-api@sha256:abc"},
		{"my-api", "/nope"}, {"my-api", "--tag", "a:b"}, {"my-api", ".", "--image", "x"}, {"my-api", "--image", "x", "--", "--no-cache"},
	} {
		if code, _, errOut := s.run(t, t.Context(), args...); code != ExitUsage {
			t.Errorf("%v: code %d: %s", args, code, errOut)
		}
	}
	if len(s.calls) != 0 {
		t.Errorf("calls = %v", s.calls)
	}
}

func TestRegistryHost(t *testing.T) {
	for in, want := range map[string]string{
		"https://r.example.com": "r.example.com", "https://r.example.com:443/": "r.example.com",
		"http://localhost:7700": "localhost:7700", "http://r.example.com:80": "r.example.com",
	} {
		if got := registryHost(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
