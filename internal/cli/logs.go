package cli

import (
	"context"
	"flag"
	"fmt"
	"time"
)

// idleCut is how long a log without --follow waits for a line of a job that has not finished before
// it takes the lines so far for all there is: the server holds the stream of a running job open.
const idleCut = 600 * time.Millisecond

func runLogs(ctx context.Context, env *Env, args []string) error {
	var follow bool
	p, err := env.parse("logs", "logs <job-id> [--follow] [--format json|plain]", "rollhook logs 7c1e0b2a --follow", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&follow, "follow", false, "keep reading until the job ends")
	})
	if err != nil {
		return err
	}
	if len(p.args) != 1 {
		return fail(ExitUsage, "rollhook logs --help", "logs takes one job ID, got %d arguments", len(p.args))
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	id, err := resolveJobID(ctx, env, c, p.args[0])
	if err != nil {
		return err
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
