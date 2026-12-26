package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// idleCut is how long a log without --follow waits for a line of a job that has not finished before
// it takes the lines so far for all there is: the server holds the stream of a running job open.
const idleCut = 600 * time.Millisecond

// logLine is one line of `logs --format json`. A job log line carries when and which step wrote it;
// container output is the app's own text and stays whole in msg.
type logLine struct {
	Replica string `json:"replica,omitempty"`
	TS      string `json:"ts,omitempty"`
	Step    string `json:"step,omitempty"`
	Msg     string `json:"msg"`
}

// jobLogPattern is a line of a job's log as the server writes it: "[<RFC 3339>] [<step>] <message>".
var jobLogPattern = regexp.MustCompile(`^(?:\[(\d{4}-\d\d-\d\dT[0-9:.+Z-]+)\] )?(?:\[([a-z][a-z-]*)\] )?(.*)$`)

func parseLogLine(line string) logLine {
	m := jobLogPattern.FindStringSubmatch(line)
	if m == nil {
		return logLine{Msg: line}
	}
	return logLine{TS: m[1], Step: m[2], Msg: m[3]}
}

// printContainerLogs writes the saved output of the containers a failed rollout rolled back. A job
// without one (it succeeded, it failed before a container started, retention removed it) is not found.
func printContainerLogs(ctx context.Context, env *Env, c *Client, id, format string, tail int) error {
	text, err := c.containerLogs(ctx, id)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.status == http.StatusNotFound {
			return fail(ExitNotFound, "rollhook logs "+short(id, shortIDLen), "job %s has no container log: it did not fail in a rollout, or retention removed it", short(id, shortIDLen))
		}
		return env.fromError(err, "rollhook jobs")
	}
	if tail > 0 {
		text = tailText(text, tail)
	}
	if format == formatJSON {
		for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			if err := printLine(env.Stdout, logLine{Msg: line}); err != nil {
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
	var service string
	var tail int
	p, err := env.parse("logs", "logs <job-id> [--follow | --container [--tail <n>]] | logs --service <name> [--tail <n>] [--format json|plain]", "rollhook logs 7c1e0b2a --follow", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&follow, "follow", false, "keep reading until the job ends")
		fs.BoolVar(&container, "container", false, "the output of the new container a failed rollout rolled back, not the job log")
		fs.StringVar(&service, "service", "", "the output of the running replicas of this service, not a job's log: \"service\" or \"project/service\"")
		fs.IntVar(&tail, "tail", 0, "with --service or --container: only the last n lines (--service defaults to 200, at most 64 KB per replica)")
	})
	if err != nil {
		return err
	}
	if tail < 0 {
		return fail(ExitUsage, "rollhook logs --help", "--tail must not be negative, got %d", tail)
	}
	if service != "" {
		if len(p.args) != 0 || follow || container {
			return fail(ExitUsage, "rollhook logs --help", "--service takes no job ID and neither --follow nor --container: it reads a service, not a job")
		}
		c, err := env.client()
		if err != nil {
			return err
		}
		return printServiceLogs(ctx, env, c, service, tail, p.format)
	}
	if len(p.args) != 1 {
		return fail(ExitUsage, "rollhook logs --help", "logs takes one job ID, got %d arguments", len(p.args))
	}
	if follow && container {
		return fail(ExitUsage, "rollhook logs --help", "--follow and --container exclude each other: the container output is saved once, when the rollout fails")
	}
	if tail > 0 && !container {
		return fail(ExitUsage, "rollhook logs --help", "--tail needs --container or --service: a job's log is read whole")
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	job, err := resolveJob(ctx, env, c, p.args[0])
	if err != nil {
		return err
	}
	id := job.ID
	if container {
		return printContainerLogs(ctx, env, c, id, p.format, tail)
	}

	emit := func(line string) {
		if p.format == formatJSON {
			_ = printLine(env.Stdout, parseLogLine(line))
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

// tailText is the last n lines of text, each with its newline.
func tailText(text string, n int) string {
	lines := strings.SplitAfter(strings.TrimRight(text, "\n")+"\n", "\n")
	lines = lines[:len(lines)-1]
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "")
}

// lookupService reads the one service name stands for: "service" in any project, or "project/service".
// A name in more than one project is a usage error whose next step is next with "project/service" in place of
// its %s. The caller passes any error through servicesError.
func lookupService(ctx context.Context, c *Client, next, name string) (Service, error) {
	all, err := c.services(ctx, name)
	if err != nil {
		return Service{}, err
	}
	found := matchServices(all, name)
	switch len(found) {
	case 0:
		return Service{}, noService(name, all)
	case 1:
		return found[0], nil
	}
	return Service{}, fail(ExitUsage, fmt.Sprintf(next, found[0].Project+"/"+found[0].Service), "service %q exists in %d projects", name, len(found))
}

// printServiceLogs writes what the running replicas of a service print. With several replicas each line says which wrote it.
func printServiceLogs(ctx context.Context, env *Env, c *Client, name string, tail int, format string) error {
	svc, err := lookupService(ctx, c, "rollhook logs --service %s", name)
	if err != nil {
		return env.servicesError(err)
	}
	logs, err := c.serviceLogs(ctx, svc.Project, svc.Service, tail)
	if err != nil {
		return env.fromError(err, "rollhook status "+name)
	}
	if len(logs.Replicas) == 0 {
		fmt.Fprintf(env.Stderr, "rollhook: service %s has no running replica: rollhook jobs --service %s --status failed\n", name, svc.Service)
		return nil
	}
	var failed []string
	for _, r := range logs.Replicas {
		if r.Error != "" {
			failed = append(failed, r.ID+": "+r.Error)
			continue
		}
		for _, line := range r.Lines {
			switch {
			case format == formatJSON:
				if err := printLine(env.Stdout, logLine{Replica: r.ID, Msg: line}); err != nil {
					return err
				}
			case len(logs.Replicas) > 1:
				fmt.Fprintf(env.Stdout, "[%s] %s\n", r.ID, line)
			default:
				fmt.Fprintf(env.Stdout, "%s\n", line)
			}
		}
	}
	if len(failed) > 0 {
		return fail(ExitFailed, "rollhook status "+name, "could not read the output of replica %s", strings.Join(failed, "; "))
	}
	return nil
}
