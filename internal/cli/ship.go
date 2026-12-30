package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jkrumm/rollhook/internal/token"
)

// Command is one docker or git call of ship.
type Command struct {
	Args   []string // Args[0] is the program
	Env    []string // set on top of this process's environment, KEY=VALUE
	Stdout io.Writer
	Stderr io.Writer
}

// execCommand runs a Command as a child process, which an ended ctx interrupts as Ctrl-C would.
func execCommand(ctx context.Context, c Command) error {
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Env = append(os.Environ(), c.Env...)
	if c.Args[0] == "git" {
		// A git hook hands its own repository down in these; git -C has to find that of the build context.
		cmd.Env = slices.DeleteFunc(cmd.Env, func(kv string) bool {
			return strings.HasPrefix(kv, "GIT_DIR=") || strings.HasPrefix(kv, "GIT_WORK_TREE=") || strings.HasPrefix(kv, "GIT_INDEX_FILE=")
		})
	}
	cmd.Stdout, cmd.Stderr = c.Stdout, c.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGINT) }
	cmd.WaitDelay = 10 * time.Second
	return cmd.Run()
}

const (
	// problemImageNotOnHost is the one problem of POST /deploy/check that ship's push solves.
	problemImageNotOnHost = "image_not_on_host"
	pushUser              = "rollhook"
	stampFormat           = "20060102T150405"
)

var (
	imageNamePattern = regexp.MustCompile(`^[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)*$`)
	imageTagPattern  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

// shipRequest is the command line of one ship.
type shipRequest struct {
	name, dir, image, tag string
	project, service      string
	dryRun, clean         bool
	buildFlags            []string
}

// plainWord is a word a shell reads as it stands.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// command is the ship command line again, for the "next" of an error.
func (r shipRequest) command() string {
	words := []string{r.name}
	if r.image != "" {
		words = append(words, "--image", r.image)
	} else if r.dir != "." {
		words = append(words, r.dir)
	}
	for _, f := range [][2]string{{"--tag", r.tag}, {"--project", r.project}, {"--service", r.service}} {
		if f[1] != "" {
			words = append(words, f[0], f[1])
		}
	}
	if r.clean {
		words = append(words, "--clean")
	}
	if r.dryRun {
		words = append(words, "--dry-run")
	}
	// Everything after "--" is docker's, so ship's own flags stand before it.
	if len(r.buildFlags) > 0 {
		words = append(append(words, "--"), r.buildFlags...)
	}
	line := "rollhook ship"
	for _, w := range words {
		if !plainWord.MatchString(w) {
			w = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
		line += " " + w
	}
	return line
}

// shipPlan is what ship reports when it stops before building: the server's check, and what would be shipped.
type shipPlan struct {
	DryRunResult
	Image    string `json:"image"`
	Platform string `json:"platform,omitempty"`
	Context  string `json:"context,omitempty"`
	From     string `json:"from,omitempty"`
}

func parseShip(env *Env, args []string) (shipRequest, string, error) {
	var req shipRequest
	// The docker build flags are not ship's to parse: split them off at "--".
	if i := slices.Index(args, "--"); i >= 0 {
		args, req.buildFlags = args[:i], args[i+1:]
	}
	p, err := env.parse("ship", "ship <name> [path] [--image <local-ref>] [--tag <tag>] [--clean] [--project <p>] [--service <s>] [--dry-run] [--format json|plain] [-- <docker build flags>]",
		"rollhook ship my-api", args, func(fs *flag.FlagSet) {
			fs.StringVar(&req.image, "image", "", "ship this local image instead of building one")
			fs.StringVar(&req.tag, "tag", "", "tag to ship (default: the commit of the build context; <commit>-dirty-<time> when it is dirty; a time without a commit or with --image)")
			fs.StringVar(&req.project, "project", "", "Compose project, when the image runs in more than one")
			fs.StringVar(&req.service, "service", "", "Compose service, when the image runs in more than one")
			fs.BoolVar(&req.clean, "clean", false, "ship a commit or nothing: refuse a build context with uncommitted or untracked files")
			fs.BoolVar(&req.dryRun, "dry-run", false, "check everything and print what would be built, pushed and deployed")
		})
	if err != nil {
		return req, "", err
	}
	usage := func(format string, a ...any) error { return fail(ExitUsage, "rollhook ship --help", format, a...) }
	if len(p.args) < 1 || len(p.args) > 2 {
		return req, "", usage("ship takes a name and at most one path, got %d arguments", len(p.args))
	}
	req.name = p.args[0]
	host, _, nested := strings.Cut(req.name, "/")
	if !imageNamePattern.MatchString(req.name) || (nested && (strings.Contains(host, ".") || host == "localhost")) {
		return req, "", usage("%q is not an image name: lowercase letters, digits, \".\", \"_\" and \"-\", without host or tag, such as my-api or team/my-api", req.name)
	}
	if req.tag != "" && !imageTagPattern.MatchString(req.tag) {
		return req, "", usage("%q is not an image tag", req.tag)
	}
	if req.image != "" {
		if len(p.args) > 1 || len(req.buildFlags) > 0 || req.clean {
			return req, "", usage("--image builds nothing, so it takes no path, no build flags and no --clean")
		}
		req.dir = "."
		return req, p.format, nil
	}
	req.dir = "."
	if len(p.args) > 1 {
		req.dir = p.args[1]
	}
	if info, err := os.Stat(req.dir); err != nil || !info.IsDir() {
		return req, "", usage("%q is not a directory", req.dir)
	}
	return req, p.format, nil
}

func runShip(ctx context.Context, env *Env, args []string) error {
	env.need = token.Push // a ship pushes an image, so it needs a push token
	req, format, err := parseShip(env, args)
	if err != nil {
		return err
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	host := registryHost(env.URL)

	tag := req.tag
	switch {
	case req.image == "" && (tag == "" || req.clean):
		// Read once: the source that --clean accepts is the one the tag names.
		source := env.sourceTag(ctx, req.dir)
		if req.clean && noCommitTag.MatchString(strings.ToLower(source)) {
			return fail(ExitFailed, "git status", "--clean ships a commit, and %q is not one as it stands: commit or remove what git status lists", req.dir)
		}
		if tag == "" {
			tag = source
		}
	case tag == "":
		tag = env.stamp() // nothing says which commit a given image was built from
	}

	env.step("checking docker")
	if err := env.checkDocker(ctx); err != nil {
		return err
	}
	if req.image != "" {
		if err := env.Exec(ctx, Command{Args: []string{"docker", "image", "inspect", req.image}, Stdout: io.Discard, Stderr: io.Discard}); err != nil {
			return fail(ExitNotFound, "docker images", "there is no local image %q", req.image)
		}
	}

	env.step("checking the token")
	who, err := c.whoami(ctx)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.status == 404 {
			return fail(ExitServerVersion, "rollhook doctor", "the server has no GET /whoami: it is older than this CLI, or a proxy in front of it has no route to it")
		}
		return env.fromError(err, "rollhook doctor")
	}
	if token.Scope(who.Scope) != token.Push {
		return fail(ExitUnauthorised, "rollhook token create --scope push", "ship needs a push token, this one has scope %q; mint one on the server", who.Scope)
	}

	ref := host + "/" + req.name + ":" + tag

	env.step("checking the deploy of " + ref)
	// The check and the deploy share the target; only the deploy carries the commit.
	target := deployRequest{ImageTag: ref, Project: req.project, Service: req.service}
	check, err := c.deployDryRun(ctx, target)
	if err != nil {
		return env.fromError(err, "rollhook status")
	}
	check.Problems = slices.DeleteFunc(check.Problems, func(p Problem) bool { return p.Kind == problemImageNotOnHost })
	check.OK = len(check.Problems) == 0

	platform := who.Platform
	ownPlatform := slices.ContainsFunc(req.buildFlags, func(f string) bool { return f == "--platform" || strings.HasPrefix(f, "--platform=") })
	plan := shipPlan{DryRunResult: check, Image: ref, From: req.image}
	if req.image == "" {
		plan.Context = req.dir
		if !ownPlatform {
			plan.Platform = platform
		}
	}
	if !check.OK || req.dryRun {
		if err := env.printPlan(format, plan); err != nil {
			return err
		}
		if !check.OK {
			rerun := req
			rerun.dryRun = true
			return fail(ExitFailed, "fix what the problems say, then rerun: "+rerun.command(), "ship of %s would fail: %s", ref, problemCount(len(check.Problems)))
		}
		return nil
	}

	if req.image != "" {
		env.step("tagging " + req.image + " as " + ref)
		if err := env.docker(ctx, req, "tag", nil, "tag", req.image, ref); err != nil {
			return err
		}
	} else if err := env.build(ctx, req, ref, platform, ownPlatform); err != nil {
		return err
	}

	env.step("pushing " + ref)
	if err := env.push(ctx, req, host, ref); err != nil {
		return err
	}

	env.step("deploying " + ref)
	deploy := target
	if req.image == "" {
		deploy.Commit = env.sourceCommit(ctx, req.dir)
	}
	res, err := c.deploy(ctx, deploy)
	var ae *apiError
	if deploy.Commit != nil && errors.As(err, &ae) && ae.status == http.StatusUnprocessableEntity {
		// A server from before the commit field refuses the unknown field: the deploy goes once more without it.
		deploy.Commit = nil
		res, err = c.deploy(ctx, deploy)
	}
	if err != nil {
		return env.fromError(err, "rollhook status")
	}
	return env.waitJob(ctx, c, format, res.JobID, "deploy")
}

// step announces a step of ship on stderr, like a line of a job's log.
func (e *Env) step(msg string) { fmt.Fprintf(e.Stderr, "[ship] %s\n", msg) }

// registryHost is the host an image reference names the server by: that of ROLLHOOK_URL, without its default port.
func registryHost(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		return strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	return u.Host
}

func (e *Env) checkDocker(ctx context.Context) error {
	var stderr bytes.Buffer
	err := e.Exec(ctx, Command{Args: []string{"docker", "version", "--format", "{{.Server.Version}}"}, Stdout: io.Discard, Stderr: &stderr})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, exec.ErrNotFound):
		return fail(ExitFailed, "install Docker (https://docs.docker.com/get-docker/), then rerun this command", "docker is not on PATH")
	}
	reason := firstLine(stderr.String(), 200)
	if reason == "" {
		reason = err.Error()
	}
	return fail(ExitFailed, "start Docker (Docker Desktop, OrbStack or colima start), then: docker info", "the Docker daemon does not answer: %s", reason)
}

// stamp is the tag of an image that stands for no commit.
func (e *Env) stamp() string { return e.Now().UTC().Format(stampFormat) }

// sourceTag is the tag of what dir holds: its commit, the same tag jkrumm/rollhook-action gives it, when the tree is
// clean; a tag that says so when it is not; a time when dir has no commit.
func (e *Env) sourceTag(ctx context.Context, dir string) string {
	stamp := e.stamp()
	git := func(args ...string) (string, error) { return e.git(ctx, dir, args...) }
	sha, err := git("rev-parse", "--verify", "HEAD")
	if err != nil || len(sha) < 12 {
		return stamp
	}
	// Asked for by name: status.showUntrackedFiles=no would hide a file that the build takes in.
	if changes, err := git("status", "--porcelain", "--untracked-files=normal"); err != nil || changes != "" {
		return sha[:12] + "-dirty-" + stamp
	}
	return sha
}

// git runs one git command in dir and returns its standard output, trimmed.
func (e *Env) git(ctx context.Context, dir string, args ...string) (string, error) {
	var out bytes.Buffer
	err := e.Exec(ctx, Command{Args: append([]string{"git", "-C", dir}, args...), Stdout: &out, Stderr: io.Discard})
	return strings.TrimSpace(out.String()), err
}

// sourceCommit is the commit dir holds, as ship sends it with the deploy: its sha, the first line of its message, the
// name of its author and, when origin is on GitHub or GitLab, a link to it. Nil when dir has no commit.
func (e *Env) sourceCommit(ctx context.Context, dir string) *Commit {
	out, err := e.git(ctx, dir, "log", "-1", "--format=%H%x00%an%x00%B")
	fields := strings.SplitN(out, "\x00", 3)
	if err != nil || len(fields) != 3 || fields[0] == "" {
		return nil
	}
	subject, _, _ := strings.Cut(strings.TrimSpace(fields[2]), "\n")
	c := &Commit{SHA: fields[0], Message: strings.TrimSpace(subject), Author: fields[1]}
	if remote, err := e.git(ctx, dir, "remote", "get-url", "origin"); err == nil {
		c.URL = commitLink(remote, c.SHA)
	}
	return c
}

// commitLink is the page of sha on GitHub or GitLab, for a remote in any of git's forms: https, ssh:// or scp-like
// ([user@]host:path). The link is built from the host and the path only, so no credential reaches it; "" for any other host.
func commitLink(remote, sha string) string {
	remote = strings.TrimSpace(remote)
	var host, path string
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil {
			return ""
		}
		host, path = u.Hostname(), u.Path
	} else {
		hostPart, rest, ok := strings.Cut(remote, ":")
		if !ok {
			return ""
		}
		if i := strings.LastIndex(hostPart, "@"); i >= 0 {
			hostPart = hostPart[i+1:]
		}
		host, path = hostPart, rest
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if path == "" || strings.ContainsAny(path, " ?#@\\") || strings.Contains(path, "..") {
		return ""
	}
	switch strings.ToLower(host) {
	case "github.com":
		return "https://github.com/" + path + "/commit/" + sha
	case "gitlab.com":
		return "https://gitlab.com/" + path + "/-/commit/" + sha
	}
	return ""
}

func (e *Env) build(ctx context.Context, req shipRequest, ref, platform string, ownPlatform bool) error {
	args := []string{"build"}
	on := ""
	switch {
	case ownPlatform:
	case platform == "":
		e.step("the server does not say its platform: building without --platform")
	default:
		args, on = append(args, "--platform", platform), " for "+platform
	}
	// A docker-container builder leaves its image in the builder unless told to load it.
	ownOutput := slices.ContainsFunc(req.buildFlags, func(f string) bool {
		return f == "--load" || f == "--push" || f == "-o" || f == "--output" || strings.HasPrefix(f, "--output=")
	})
	if !ownOutput && e.Exec(ctx, Command{Args: []string{"docker", "buildx", "version"}, Stdout: io.Discard, Stderr: io.Discard}) == nil {
		args = append(args, "--load")
	}
	args = append(append(append(args, "-t", ref), req.buildFlags...), req.dir)
	e.step("building " + ref + on)
	// Attestations turn the image into an index, which is not what the daemon deploys.
	return e.docker(ctx, req, "build", []string{"BUILDX_NO_DEFAULT_ATTESTATIONS=1"}, args...)
}

// docker runs one docker step, its output on stderr: stdout holds only ship's result.
func (e *Env) docker(ctx context.Context, req shipRequest, what string, env []string, args ...string) error {
	err := e.Exec(ctx, Command{Args: append([]string{"docker"}, args...), Env: env, Stdout: e.Stderr, Stderr: e.Stderr})
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fail(ExitFailed, req.command(), "interrupted during docker %s", what)
	}
	reason := err.Error()
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) {
		reason = fmt.Sprintf("docker exit code %d", exit.ExitCode())
	}
	next := "fix what docker printed above, then rerun: " + req.command()
	if what == "push" {
		next = "rollhook doctor"
	}
	return fail(ExitFailed, next, "docker %s failed (%s)", what, reason)
}

// push pushes ref with a docker config of its own, gone when it returns: the token is never in an argument, in the
// user's config or in a keychain (`docker login` writes both, and hangs on a headless Mac).
func (e *Env) push(ctx context.Context, req shipRequest, host, ref string) error {
	dir, err := pushConfig(host, strings.TrimSpace(e.Token))
	if err != nil {
		return fail(ExitFailed, req.command(), "cannot write the docker config of the push: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	return e.docker(ctx, req, "push", []string{"DOCKER_CONFIG=" + dir}, "push", ref)
}

// pushConfig makes a DOCKER_CONFIG directory (0700) that holds the credentials for host and nothing else secret. It
// keeps what finds the daemon and reaches the registry: the user's current context, the contexts themselves (a link),
// proxies and headers. It has no credential store or helper.
func pushConfig(host, secret string) (string, error) {
	user := os.Getenv("DOCKER_CONFIG")
	if user == "" {
		if home, err := os.UserHomeDir(); err == nil {
			user = filepath.Join(home, ".docker")
		}
	}
	config := map[string]any{}
	if user != "" {
		var own map[string]json.RawMessage
		// A config that is missing or unreadable gives nothing to keep.
		if raw, err := os.ReadFile(filepath.Join(user, "config.json")); err == nil && json.Unmarshal(raw, &own) == nil {
			for _, key := range []string{"currentContext", "HttpHeaders", "proxies"} {
				if v, ok := own[key]; ok {
					config[key] = v
				}
			}
		}
	}
	config["auths"] = map[string]any{host: map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(pushUser + ":" + secret))}}
	raw, err := json.Marshal(config)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "rollhook-push-") // 0700
	if err != nil {
		return "", err
	}
	err = os.WriteFile(filepath.Join(dir, "config.json"), raw, 0o600)
	if err == nil && user != "" {
		var contexts string
		if contexts, err = filepath.Abs(filepath.Join(user, "contexts")); err == nil {
			if _, statErr := os.Stat(contexts); statErr == nil {
				err = os.Symlink(contexts, filepath.Join(dir, "contexts"))
			}
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func (e *Env) printPlan(format string, plan shipPlan) error {
	if format == formatJSON {
		return printJSON(e.Stdout, plan)
	}
	source := "tag " + plan.From
	if plan.From == "" {
		source = "build " + plan.Context
		if plan.Platform != "" {
			source += " for " + plan.Platform
		}
	}
	verdict := "ok"
	if !plan.OK {
		verdict = "problems"
	}
	fmt.Fprintf(e.Stdout, "%s, push %s, deploy\n%s  %s  %s\n", source, plan.Image, orDash(plan.Service), versionStep(plan.Current, plan.Next), verdict)
	printProblems(e.Stdout, plan.Problems)
	return nil
}
