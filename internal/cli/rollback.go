package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"

	"github.com/jkrumm/rollhook/internal/token"
)

func runRollback(ctx context.Context, env *Env, args []string) error {
	env.need = token.Operate // a rollback changes a running service
	var wait bool
	var project, to string
	p, err := env.parse("rollback", "rollback <service> [--to <tag>] [--project <project>] [--wait] [--format json|plain]",
		"rollhook rollback web --wait", args, func(fs *flag.FlagSet) {
			fs.BoolVar(&wait, "wait", false, "follow the rollback's log and end with the job's result")
			fs.StringVar(&project, "project", "", "Compose project, when more than one has a service of that name")
			fs.StringVar(&to, "to", "", "tag to return to, one of the service's rollback_to (default: the version before the running one)")
		})
	if err != nil {
		return err
	}
	if len(p.args) != 1 {
		return fail(ExitUsage, "rollhook rollback --help", "rollback takes one service name, got %d arguments", len(p.args))
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	res, err := c.rollback(ctx, rollbackRequest{Service: p.args[0], Project: project, To: to})
	if err != nil {
		next := "rollhook status " + p.args[0]
		var ae *apiError
		if errors.As(err, &ae) && ae.status == http.StatusNotFound {
			next = "rollhook status" // the name is unknown: asking for it again fails the same way
		}
		return env.fromError(err, next)
	}
	if !wait {
		if p.format == formatJSON {
			return printJSON(env.Stdout, res)
		}
		fmt.Fprintf(env.Stdout, "%s  %s  %s\n", res.JobID, res.App, res.Status)
		return nil
	}
	return env.waitJob(ctx, c, p.format, res.JobID, "rollback")
}
