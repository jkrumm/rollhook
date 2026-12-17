package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// idleCut is how long a log without --follow waits for a line of a job that has not finished before
// it takes the lines so far for all there is: the server holds the stream of a running job open.
const idleCut = 600 * time.Millisecond

// printContainerLogs writes the saved output of the containers a failed rollout rolled back. A job
// without one (it succeeded, it failed before a container started, retention removed it) is not found.
func printContainerLogs(ctx context.Context, env *Env, c *Client, id, format string) error {
	text, err := c.containerLogs(ctx, id)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.status == http.StatusNotFound {
			return fail(ExitNotFound, "rollhook logs "+short(id, shortIDLen), "job %s has no container log: it did not fail in a rollout, or retention removed it", short(id, shortIDLen))
		}
		return env.fromError(err, "rollhook jobs")
	}
	if format == formatJSON {
		for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			if err := printJSON(env.Stdout, map[string]string{"line": line}); err != nil {
				return err
			}
		}
		return nil
	}
	_, err = fmt.Fprint(env.Stdout, text)
	return err
}

func runLogs(ctx context.Context, env *Env, args []string) error {
	var follow, container bool
	p, err := env.parse("logs", "logs <job-id> [--follow | --container] [--format json|plain]", "rollhook logs 7c1e0b2a --follow", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&follow, "follow", false, "keep reading until the job ends")
		fs.BoolVar(&container, "container", false, "the output of the new container a failed rollout rolled back, not the job log")
	})
	if err != nil {
		return err
	}
	if len(p.args) != 1 {
		return fail(ExitUsage, "rollhook logs --help", "logs takes one job ID, got %d arguments", len(p.args))
	}
	if follow && container {
		return fail(ExitUsage, "rollhook logs --help", "--follow and --container exclude each other: the container output is saved once, when the rollout fails")
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	id, err := resolveJobID(ctx, env, c, p.args[0])
	if err != nil {
		return err
	}
	if container {
		return printContainerLogs(ctx, env, c, id, p.format)
	}
	job, err := c.job(ctx, id)
	if err != nil {
		return env.fromError(err, "rollhook jobs")
	}

	emit := func(line string) {
		if p.format == formatJSON {
			_ = printJSON(env.Stdout, map[string]string{"line": line})
			return
		}
		fmt.Fprintf(env.Stdout, "%s\n", line)
	}

	streamCtx := ctx
	if !follow && !job.finished() {
		var cancel context.CancelFunc
		streamCtx, cancel = context.WithCancel(ctx)
		defer cancel()
		timer := time.AfterFunc(idleCut, cancel)
		defer timer.Stop()
		inner := emit
		emit = func(line string) {
			timer.Reset(idleCut)
			inner(line)
		}
	}

	job, err = env.follow(streamCtx, c, id, emit)
	if err != nil {
		return err
	}
	if !job.finished() {
		return fail(ExitPending, "rollhook logs "+job.ID+" --follow", "job %s is still %s", short(job.ID, shortIDLen), job.Status)
	}
	return nil
}
