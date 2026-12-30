package cli

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"
)

var jobStatuses = []string{"queued", "running", "success", "failed"}

// defaultJobsLimit is how many jobs `jobs` lists without --limit.
const defaultJobsLimit = 10

func runJobs(ctx context.Context, env *Env, args []string) error {
	var app, service, status string
	var limit int
	var full bool
	p, err := env.parse("jobs", "jobs [--app <app>] [--service <name>] [--status queued|running|success|failed] [--limit <n>] [--full] [--format json|plain]",
		"rollhook jobs --service web --status failed --limit 5", args, func(fs *flag.FlagSet) {
			fs.StringVar(&app, "app", "", "only jobs of this app (the image name)")
			fs.StringVar(&service, "service", "", "only jobs of this Compose service")
			fs.StringVar(&status, "status", "", "only jobs with this status: "+strings.Join(jobStatuses, ", "))
			fs.IntVar(&limit, "limit", defaultJobsLimit, "at most this many jobs, newest first (0: as many as the server gives, 50)")
			fs.BoolVar(&full, "full", false, "compose_path, project and trace_id too, in json")
		})
	if err != nil {
		return err
	}
	if len(p.args) > 0 {
		return fail(ExitUsage, "rollhook jobs --help", "jobs takes no arguments, got %q", p.args[0])
	}
	if status != "" && !slices.Contains(jobStatuses, status) {
		return fail(ExitUsage, "rollhook jobs --help", "--status must be one of %s, got %q", strings.Join(jobStatuses, ", "), status)
	}
	if limit < 0 {
		return fail(ExitUsage, "rollhook jobs --help", "--limit must not be negative, got %d", limit)
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	jobs, err := c.jobs(ctx, jobsQuery{app: app, service: service, status: status, limit: limit})
	if err != nil {
		return env.fromError(err, "rollhook status")
	}
	for _, j := range jobs {
		if isOtherJob(j, "", service, "") || (app != "" && j.App != app) || (status != "" && j.Status != status) {
			return env.olderServerAnswer()
		}
	}
	if jobs == nil {
		jobs = []Job{}
	}
	if len(jobs) == 0 && (app != "" || service != "") {
		var filters []string
		for _, f := range [][2]string{{"--app", app}, {"--service", service}, {"--status", status}} {
			if f[1] != "" {
				filters = append(filters, f[0]+" "+f[1])
			}
		}
		fmt.Fprintf(env.Stderr, "rollhook: no job matches %s: rollhook status\n", strings.Join(filters, " "))
	}
	return env.printJobs(p.format, jobs, full)
}

// printJobs writes the jobs: json as the server gives them (--full adds the fields it leaves out otherwise); plain as a
// table, with the message of each job's commit beside its version.
func (e *Env) printJobs(format string, jobs []Job, full bool) error {
	if format == formatJSON {
		if !full {
			for i := range jobs {
				jobs[i].ComposePath, jobs[i].Project, jobs[i].TraceID = nil, nil, ""
			}
		}
		return printJSON(e.Stdout, jobs)
	}
	showMessage := slices.ContainsFunc(jobs, func(j Job) bool { return shownMessage(j.Commit) != "" })
	header := []string{"ID", "APP", "STATUS", "VERSION", "WHEN", "KIND", "HINT"}
	if showMessage {
		header = slices.Insert(header, 4, "MESSAGE") // beside VERSION, which is the fourth column
	}
	rows := [][]string{header}
	for _, j := range jobs {
		version := imageTag(j.ImageTag)
		if version == "" {
			version = "-"
		}
		kind, hint := "", ""
		if j.Failure != nil {
			kind, hint = j.Failure.Kind, j.Failure.Hint
		}
		row := []string{short(j.ID, shortIDLen), j.App, j.Status, version, age(e.Now(), j.UpdatedAt), kind, hint}
		if showMessage {
			row = slices.Insert(row, 4, shownMessage(j.Commit))
		}
		rows = append(rows, row)
	}
	table(e.Stdout, rows)
	return nil
}

// shortIDLen is how much of a job ID the plain tables show; logs takes it back.
const shortIDLen = 8

// minIDPrefix is the shortest job ID prefix logs resolves.
const minIDPrefix = 4

// resolveJob turns what the user typed into the job: the server answers a full ID or a prefix of
// one (GET /jobs/{id}), so a prefix costs one request.
func resolveJob(ctx context.Context, env *Env, c *Client, arg string) (Job, error) {
	arg = strings.ToLower(strings.TrimSpace(arg))
	if len(arg) < minIDPrefix {
		return Job{}, fail(ExitUsage, "rollhook jobs", "job ID %q is too short: give at least %d characters", arg, minIDPrefix)
	}
	job, err := c.job(ctx, arg)
	if err != nil {
		return Job{}, env.fromError(err, "rollhook jobs")
	}
	return job, nil
}
