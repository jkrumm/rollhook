package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/jkrumm/rollhook/internal/token"
)

func runDeploy(ctx context.Context, env *Env, args []string) error {
	var wait, dryRun bool
	var project, service string
	p, err := env.parse("deploy", "deploy <image> [--wait | --dry-run] [--project <project>] [--service <service>] [--format json|plain]",
		"rollhook deploy ghcr.io/acme/web:9f2c1ab --wait", args, func(fs *flag.FlagSet) {
			fs.BoolVar(&wait, "wait", false, "follow the deploy's log and end with the job's result")
			fs.BoolVar(&dryRun, "dry-run", false, "check the deploy without running it: print what stands in the way, exit 1 when something does")
			fs.StringVar(&project, "project", "", "Compose project, when the image runs in more than one")
			fs.StringVar(&service, "service", "", "Compose service, when the image runs in more than one")
		})
	if err != nil {
		return err
	}
	if len(p.args) != 1 {
		return fail(ExitUsage, "rollhook deploy --help", "deploy takes one image reference, got %d arguments", len(p.args))
	}
	if dryRun && wait {
		return fail(ExitUsage, "rollhook deploy --help", "--dry-run creates no job, so there is nothing for --wait to follow")
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	env.need = token.Operate // a deploy that queues a job changes a running service
	if dryRun {
		env.need = token.Read // the dry run creates no job and only reads
	}
	req := deployRequest{ImageTag: p.args[0], Project: project, Service: service}
	if dryRun {
		return env.dryRun(ctx, c, p.format, req)
	}
	res, err := c.deploy(ctx, req)
	if err != nil {
		return env.fromError(err, "rollhook status")
	}
	if !wait {
		return env.printQueued(p.format, res)
	}

	return env.waitJob(ctx, c, p.format, res.JobID, "deploy")
}

// waitJob follows a job's log on stderr until it ends, prints the job, and fails unless it succeeded.
// what names the kind of job in the failure line: "deploy" or "rollback".
func (e *Env) waitJob(ctx context.Context, c *Client, format, id, what string) error {
	job, err := e.follow(ctx, c, id, func(line string) { fmt.Fprintf(e.Stderr, "%s\n", line) })
	if err != nil {
		return err
	}
	if !job.finished() {
		return fail(ExitPending, "rollhook logs "+job.ID+" --follow", "job %s is still %s", job.ID, job.Status)
	}
	if err := e.printJob(format, job); err != nil {
		return err
	}
	if job.Status == "failed" {
		return failedJob(what, job)
	}
	return nil
}

// dryRun asks the server what a deploy would run into, prints it, and fails when something stands in the way.
func (e *Env) dryRun(ctx context.Context, c *Client, format string, req deployRequest) error {
	res, err := c.deployDryRun(ctx, req)
	if err != nil {
		return e.fromError(err, "rollhook status")
	}
	if format == formatJSON {
		if err := printJSON(e.Stdout, res); err != nil {
			return err
		}
	} else {
		verdict := "ok"
		if !res.OK {
			verdict = "problems"
		}
		fmt.Fprintf(e.Stdout, "%s  %s  %s\n", orDash(res.Service), versionStep(res.Current, res.Next), verdict)
		printProblems(e.Stdout, res.Problems)
	}
	if !res.OK {
		return fail(ExitFailed, "fix what the problems say, then rerun: rollhook deploy "+req.ImageTag+serviceFlags(req.Project, req.Service)+" --dry-run", "deploy of %s would fail: %s", req.ImageTag, problemCount(len(res.Problems)))
	}
	return nil
}

// serviceFlags is the --project and --service a rerun line carries, so that it names the service it checked.
func serviceFlags(project, service string) string {
	flags := ""
	if project != "" {
		flags += " --project " + project
	}
	if service != "" {
		flags += " --service " + service
	}
	return flags
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func versionStep(current, next string) string {
	return orDash(current) + " -> " + orDash(next)
}

func problemCount(n int) string {
	if n == 1 {
		return "1 problem"
	}
	return fmt.Sprintf("%d problems", n)
}

// printProblems writes each problem as its kind and message, with the fix indented under it.
func printProblems(w io.Writer, problems []Problem) {
	for _, p := range problems {
		fmt.Fprintf(w, "  %s: %s\n    fix: %s\n", p.Kind, p.Message, p.Hint)
	}
}

// failedJob is the error a failed job ends deploy or rollback --wait with: the kind, the message, the hint
// that names the fix, the trace id that finds the request in a collector, and the command that shows more:
// the new container's own output when the rollout kept one, else the job log.
func failedJob(what string, job Job) error {
	next := "rollhook logs " + job.ID
	if f := job.Failure; f != nil {
		msg := fmt.Sprintf("%s of %s failed (%s): %s", what, job.App, f.Kind, firstLine(f.Message, 200))
		if f.Hint != "" {
			msg += " — " + f.Hint
		}
		if f.Container != nil {
			next += " --container"
		}
		return &cliError{code: ExitFailed, msg: withTrace(msg, job), next: next}
	}
	reason := "no reason recorded"
	if job.Error != nil && *job.Error != "" {
		reason = firstLine(*job.Error, 200)
	}
	return &cliError{code: ExitFailed, msg: withTrace(fmt.Sprintf("%s of %s failed: %s", what, job.App, reason), job), next: next}
}

// withTrace ends a failure message with the job's trace id, when the server recorded one (telemetry on).
// Without one the message is returned as it is.
func withTrace(msg string, job Job) string {
	if job.TraceID == "" {
		return msg
	}
	return msg + " (trace " + job.TraceID + ")"
}

func (e *Env) printQueued(format string, res DeployResult) error {
	if format == formatJSON {
		return printJSON(e.Stdout, res)
	}
	fmt.Fprintf(e.Stdout, "%s  %s  %s\n", res.JobID, res.App, res.Status)
	return nil
}

func (e *Env) printJob(format string, job Job) error {
	if format == formatJSON {
		return printJSON(e.Stdout, job)
	}
	if job.Failure != nil {
		fmt.Fprintf(e.Stdout, "%s  %s  %s  %s\n", job.ID, job.App, job.Status, job.Failure.Kind)
		return nil
	}
	fmt.Fprintf(e.Stdout, "%s  %s  %s\n", job.ID, job.App, job.Status)
	return nil
}

// follow streams a job's log through onLine until the server ends it, then reads the job. The job it
// returns may still be running when the stream broke or was interrupted: the caller says so.
func (e *Env) follow(ctx context.Context, c *Client, id string, onLine func(string)) (Job, error) {
	job, err := followJob(ctx, c, id, onLine)
	if err != nil {
		return Job{}, e.fromError(err, "rollhook jobs")
	}
	return job, nil
}

// followJob is follow with the errors of the client as they are, for a caller that looks again after some.
func followJob(ctx context.Context, c *Client, id string, onLine func(string)) (Job, error) {
	err := c.streamLogs(ctx, id, onLine)
	var ne *networkError
	if err != nil && !errors.As(err, &ne) {
		return Job{}, err
	}
	// A broken stream is not a failed job: ask the server what became of it.
	// The job read must work after Ctrl-C ended ctx, so it has a context of its own.
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
	defer cancel()
	return c.job(readCtx, id)
}

// imageTag is the tag of an image reference, "" when it has none.
func imageTag(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	slash := strings.LastIndex(ref, "/")
	colon := strings.LastIndex(ref, ":")
	if colon <= slash {
		return ""
	}
	return ref[colon+1:]
}
