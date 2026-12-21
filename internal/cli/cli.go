// Package cli is the client side of the rollhook binary: the verbs status, doctor, deploy, rollback, validate,
// jobs, logs, why, verify and version. All but validate talk to a RollHook server over its HTTP API.
//
// A verb reads ROLLHOOK_URL and ROLLHOOK_TOKEN from Env, never from a file. It writes its data to
// Stdout (json, or plain text on a terminal), and on failure one line to Stderr that names the
// next command to run: {error, code, next} in json. The exit code says how it ended: see the Exit constants.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jkrumm/rollhook/internal/token"
)

// Env is everything a verb reads from the outside, so tests run a verb without a process.
type Env struct {
	URL   string // ROLLHOOK_URL
	Token string // ROLLHOOK_TOKEN
	// StrictToken is ROLLHOOK_STRICT_TOKEN=1: refuse a Token that is not one, such as ROLLHOOK_SECRET itself.
	StrictToken bool
	Version     string // version of this binary, sent as the user agent
	Stdout      io.Writer
	Stderr      io.Writer
	Terminal    bool             // Stdout is a terminal: --format defaults to plain, else json
	Now         func() time.Time // defaults to time.Now
	HTTP        *http.Client     // defaults to a client with connect and header timeouts
	// VerifyPoll is how long verify --wait waits before it looks again when no job runs; defaults to 5 s.
	VerifyPoll time.Duration
}

// Usage lists the verbs, for the binary's own usage text.
const Usage = `  rollhook status [service] [--check] [--full]       what runs: version, state, replicas, last deploy
                                                      --check: exit 1 when a service is not healthy or its last deploy failed
                                                      --full: digest, image, start time and rollback tags too, as with a service
  rollhook doctor                                     is production fine: versions, token scope, Docker, services; exit 1 when not
  rollhook deploy <image> [--wait] [--project --service]
                                                      deploy an image; prints the job id, --wait follows it
  rollhook deploy <image> --dry-run                   check the deploy without running it; exit 1 when something stands in the way
  rollhook rollback <service> [--to <tag>] [--wait] [--project]
                                                      go back to an earlier version still on the host
  rollhook validate <compose.yml> [--service <s>]     check a local compose file for a deploy; needs no server
  rollhook jobs [--app --service --status] [--limit <n>] [--full]
                                                      recent deploy jobs, 10 unless --limit says otherwise
                                                      --full: compose_path and trace_id too
  rollhook logs <job-id> [--follow | --container [--tail <n>]] [--format json|plain]
                                                      a job's log, or the output of the container a failed rollout rolled back
                                                      --follow: read until the job ends
                                                      --container: that container's output; --tail: its last n lines only
  rollhook logs --service <name> [--tail <n>] [--format json|plain]
                                                      what the running replicas of a service print; --tail: n lines (200)
  rollhook why <service>                              why the last deploy of a service failed: kind, hint, job log, container output
  rollhook verify <service> --sha <sha> [--wait [--timeout 5m]]
                                                      exit 0 when that commit runs healthy; --wait waits for its deploy
  rollhook version, rollhook --version                this binary's version

  Every verb takes --format json|plain (plain on a terminal, json otherwise) and --help, which names the JSON fields.
  In json an error is one object on stderr: {error, code, next}.
  ROLLHOOK_URL and ROLLHOOK_TOKEN say where the server is and who asks.
  Exit: 0 ok, 1 failed, 2 usage, 3 not authorised, 4 not found, 5 conflict, 6 confirmation needed,
        7 network, 8 rate limited, 9 server too old or new, 10 pending`

type verb struct {
	run func(ctx context.Context, env *Env, args []string) error
}

var verbs = map[string]verb{
	"status":   {runStatus},
	"doctor":   {runDoctor},
	"deploy":   {runDeploy},
	"rollback": {runRollback},
	"validate": {runValidate},
	"jobs":     {runJobs},
	"logs":     {runLogs},
	"why":      {runWhy},
	"verify":   {runVerify},
	"version":  {runVersion},
}

// Run runs the verb name with its arguments and returns the exit code.
func Run(ctx context.Context, name string, args []string, env Env) int {
	if name == "--version" {
		name = "version"
	}
	v, ok := verbs[name]
	if !ok {
		return env.report(args, fail(ExitUsage, "rollhook --help", "unknown command %q", name))
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	err := v.run(ctx, &env, args)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return ExitOK
	}
	var ce *cliError
	if !errors.As(err, &ce) {
		ce = fail(ExitFailed, "", "%v", err)
	}
	return env.report(args, ce)
}

// report writes a failed verb's one line to Stderr and returns its exit code.
func (e *Env) report(args []string, ce *cliError) int {
	if jsonErrors(args, e.Terminal) {
		_ = printLine(e.Stderr, errorLine{Error: ce.msg, Code: ce.code, Next: ce.next})
		return ce.code
	}
	fmt.Fprintf(e.Stderr, "rollhook: %s\n", ce.Error())
	return ce.code
}

// parsed is a verb's command line after flag parsing.
type parsed struct {
	args   []string // positional arguments, in order
	format string   // json or plain
}

// parse reads a verb's flags and positionals, which may come in any order: "verify api --sha x".
// setup declares the verb's own flags. --help prints the usage with its one example and returns flag.ErrHelp.
func (e *Env) parse(name, synopsis, example string, args []string, setup func(fs *flag.FlagSet)) (parsed, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	format := fs.String("format", "", "output format: json or plain (default plain on a terminal, json otherwise)")
	if setup != nil {
		setup(fs)
	}
	var pos []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprintf(e.Stdout, "Usage: rollhook %s\n\nExample:\n  %s\n\n", synopsis, example)
				fmt.Fprintf(e.Stdout, "Output (json): %s\n\nFlags:\n", outputs[name])
				fs.SetOutput(e.Stdout)
				fs.PrintDefaults()
				return parsed{}, flag.ErrHelp
			}
			return parsed{}, fail(ExitUsage, "rollhook "+name+" --help", "%v", err)
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		pos = append(pos, rest[0])
		rest = rest[1:]
	}
	out := parsed{args: pos, format: *format}
	switch out.format {
	case "":
		out.format = formatJSON
		if e.Terminal {
			out.format = formatPlain
		}
	case formatJSON, formatPlain:
	default:
		return parsed{}, fail(ExitUsage, "rollhook "+name+" --help", "--format must be json or plain, got %q", out.format)
	}
	return out, nil
}

// client builds the client from ROLLHOOK_URL and ROLLHOOK_TOKEN.
func (e *Env) client() (*Client, error) {
	if strings.TrimSpace(e.URL) == "" {
		return nil, fail(ExitUsage, "export ROLLHOOK_URL=https://rollhook.example.com", "ROLLHOOK_URL is not set")
	}
	u, err := url.Parse(strings.TrimSpace(e.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fail(ExitUsage, "export ROLLHOOK_URL=https://rollhook.example.com", "ROLLHOOK_URL %q is not an http or https URL", e.URL)
	}
	if strings.TrimSpace(e.Token) == "" {
		return nil, fail(ExitUnauthorised, "export ROLLHOOK_TOKEN=<token>; the server's operator mints one with: rollhook token create --scope read", "ROLLHOOK_TOKEN is not set")
	}
	if _, ok := token.KindOf(strings.TrimSpace(e.Token)); e.StrictToken && !ok {
		return nil, fail(ExitUnauthorised, "export ROLLHOOK_TOKEN=<token>; the server's operator mints one with: rollhook token create --scope read",
			"ROLLHOOK_TOKEN is not a token (rha_ or rhd_) and ROLLHOOK_STRICT_TOKEN=1")
	}
	return newClient(u.String(), strings.TrimSpace(e.Token), e.Version, e.HTTP), nil
}

// fromError turns what a request returned into the verb's error. next is the command that helps when
// the server answers 404 or 409; the other kinds name their own.
func (e *Env) fromError(err error, next string) error {
	var ne *networkError
	var ae *apiError
	var de *decodeError
	switch {
	case errors.As(err, &ne):
		reason := ne.err
		var ue *url.Error
		if errors.As(ne.err, &ue) {
			reason = ue.Err
		}
		return fail(ExitNetwork, "curl -sS "+strings.TrimRight(e.URL, "/")+"/health", "cannot reach the server: %v", reason)
	case errors.As(err, &de):
		return fail(ExitServerVersion, "curl -sS "+strings.TrimRight(e.URL, "/")+"/health", "%v", de)
	case errors.As(err, &ae):
		switch ae.status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fail(ExitUnauthorised, "check ROLLHOOK_TOKEN, or mint one with: rollhook token create --scope operate", "not authorised (%d): %s", ae.status, ae.detail)
		case http.StatusNotFound:
			return fail(ExitNotFound, next, "not found: %s", ae.detail)
		case http.StatusConflict:
			return fail(ExitConflict, next, "conflict: %s", ae.detail)
		case http.StatusTooManyRequests:
			return fail(ExitRateLimited, "rollhook jobs --limit 1", "rate limited, try again in a moment: %s", ae.detail)
		}
		return fail(ExitFailed, next, "server answered %d: %s", ae.status, ae.detail)
	}
	return fail(ExitFailed, next, "%v", err)
}

// servicesError is fromError for GET /services. A 404 that names no service is the server's answer to a filter that
// matches nothing; any other 404 means the server predates the route.
func (e *Env) servicesError(err error) error {
	var ae *apiError
	if errors.As(err, &ae) && ae.status == http.StatusNotFound {
		if strings.HasPrefix(ae.detail, "no service") {
			return fail(ExitNotFound, "rollhook status", "%s", ae.detail)
		}
		return fail(ExitServerVersion, "curl -sS "+strings.TrimRight(e.URL, "/")+"/health", "the server has no GET /services: it is older than this CLI")
	}
	return e.fromError(err, "rollhook status")
}
