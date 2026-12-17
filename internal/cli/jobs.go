package cli

import (
	"context"
	"flag"
	"strings"
)

var jobStatuses = []string{"queued", "running", "success", "failed"}

func runJobs(ctx context.Context, env *Env, args []string) error {
	var app, status string
	var limit int
	p, err := env.parse("jobs", "jobs [--app <app>] [--status queued|running|success|failed] [--limit <n>] [--format json|plain]",
		"rollhook jobs --app web --status failed --limit 5", args, func(fs *flag.FlagSet) {
			fs.StringVar(&app, "app", "", "only jobs of this app")
			fs.StringVar(&status, "status", "", "only jobs with this status: "+strings.Join(jobStatuses, ", "))
			fs.IntVar(&limit, "limit", 0, "at most this many jobs, newest first (the server's default is 50)")
		})
	if err != nil {
		return err
	}
	if len(p.args) > 0 {
		return fail(ExitUsage, "rollhook jobs --help", "jobs takes no arguments, got %q", p.args[0])
	}
	if status != "" && !contains(jobStatuses, status) {
		return fail(ExitUsage, "rollhook jobs --help", "--status must be one of %s, got %q", strings.Join(jobStatuses, ", "), status)
	}
	if limit < 0 {
		return fail(ExitUsage, "rollhook jobs --help", "--limit must not be negative, got %d", limit)
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	jobs, err := c.jobs(ctx, app, status, limit)
	if err != nil {
		return env.fromError(err, "rollhook status")
	}
	if jobs == nil {
		jobs = []Job{}
	}
	if p.format == formatJSON {
		return printJSON(env.Stdout, jobs)
	}
	rows := [][]string{{"ID", "APP", "STATUS", "VERSION", "WHEN", "KIND", "HINT"}}
	for _, j := range jobs {
		version := imageTag(j.ImageTag)
		if version == "" {
			version = "-"
		}
		kind, hint := "", ""
		if j.Failure != nil {
			kind, hint = j.Failure.Kind, j.Failure.Hint
		}
		rows = append(rows, []string{short(j.ID, shortIDLen), j.App, j.Status, version, age(env.Now(), j.UpdatedAt), kind, hint})
	}
	table(env.Stdout, rows)
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// shortIDLen is how much of a job ID the plain tables show; logs takes it back.
const shortIDLen = 8

// minIDPrefix is the shortest job ID prefix logs resolves.
const minIDPrefix = 4

// resolveJobID turns what the user typed into a job ID: a full ID as it is, a prefix of one
// through the job list.
func resolveJobID(ctx context.Context, env *Env, c *Client, arg string) (string, error) {
	arg = strings.ToLower(strings.TrimSpace(arg))
	if len(arg) >= 36 {
		return arg, nil
	}
	if len(arg) < minIDPrefix {
		return "", fail(ExitUsage, "rollhook jobs", "job ID %q is too short: give at least %d characters", arg, minIDPrefix)
	}
	jobs, err := c.jobs(ctx, "", "", 1000)
	if err != nil {
		return "", env.fromError(err, "rollhook jobs")
	}
	var found []string
	for _, j := range jobs {
		if strings.HasPrefix(strings.ToLower(j.ID), arg) {
			found = append(found, j.ID)
		}
	}
	switch len(found) {
	case 0:
		return "", fail(ExitNotFound, "rollhook jobs", "no job starts with %q", arg)
	case 1:
		return found[0], nil
	}
	return "", fail(ExitConflict, "rollhook jobs", "%d jobs start with %q: give more characters", len(found), arg)
}
