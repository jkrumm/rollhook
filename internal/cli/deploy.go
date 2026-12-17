package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
)

func runDeploy(ctx context.Context, env *Env, args []string) error {
	var wait bool
	var project, service string
	p, err := env.parse("deploy", "deploy <image> [--wait] [--project <project>] [--service <service>] [--format json|plain]",
		"rollhook deploy ghcr.io/acme/web:9f2c1ab --wait", args, func(fs *flag.FlagSet) {
			fs.BoolVar(&wait, "wait", false, "follow the deploy's log and end with the job's result")
			fs.StringVar(&project, "project", "", "Compose project, when the image runs in more than one")
			fs.StringVar(&service, "service", "", "Compose service, when the image runs in more than one")
		})
	if err != nil {
		return err
	}
	if len(p.args) != 1 {
		return fail(ExitUsage, "rollhook deploy --help", "deploy takes one image reference, got %d arguments", len(p.args))
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	res, err := c.deploy(ctx, deployRequest{ImageTag: p.args[0], Project: project, Service: service})
	if err != nil {
		return env.fromError(err, "rollhook status")
	}
	if !wait {
		return env.printQueued(p.format, res)
	}

	job, err := env.follow(ctx, c, res.JobID, func(line string) { fmt.Fprintf(env.Stderr, "%s\n", line) })
	if err != nil {
		return err
	}
	if !job.finished() {
		return fail(ExitPending, "rollhook logs "+job.ID+" --follow", "job %s is still %s", job.ID, job.Status)
	}
	if err := env.printJob(p.format, job); err != nil {
		return err
	}
	if job.Status == "failed" {
		reason := "no reason recorded"
		if job.Error != nil && *job.Error != "" {
			reason = firstLine(*job.Error, 200)
		}
		return fail(ExitFailed, "rollhook logs "+job.ID, "deploy of %s failed: %s", job.App, reason)
	}
	return nil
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
	fmt.Fprintf(e.Stdout, "%s  %s  %s\n", job.ID, job.App, job.Status)
	return nil
}

// follow streams a job's log through onLine until the server ends it, then reads the job. The job it
// returns may still be running when the stream broke or was interrupted: the caller says so.
func (e *Env) follow(ctx context.Context, c *Client, id string, onLine func(string)) (Job, error) {
	_, err := c.streamLogs(ctx, id, onLine)
	var ne *networkError
	if err != nil && !errors.As(err, &ne) {
		return Job{}, e.fromError(err, "rollhook jobs")
	}
	// A broken stream is not a failed job: ask the server what became of it.
	// The job read must work after Ctrl-C ended ctx, so it has a context of its own.
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
	defer cancel()
	job, err := c.job(readCtx, id)
	if err != nil {
		return Job{}, e.fromError(err, "rollhook jobs")
	}
	return job, nil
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
