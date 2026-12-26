package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	whyJobLogLines = 20
	whyOutputLines = 40
	sourceRollout  = "failed_rollout"
	sourceReplica  = "running_replica"
	sourceNoOutput = "none"
)

// WhyJob is the failed job a why answers about.
type WhyJob struct {
	ID       string    `json:"id"`
	Status   string    `json:"status"`
	ImageTag string    `json:"image_tag"`
	Trigger  string    `json:"trigger,omitempty"`
	Finished time.Time `json:"finished_at"`
	Latest   bool      `json:"latest"` // no job of the service came after it
}

// WhyOutput is what the containers printed. Source says whose: the container a failed rollout rolled back
// (saved before it was removed), the running replicas (when the failed job is the service's latest), or none.
type WhyOutput struct {
	Source string   `json:"source"`
	Lines  []string `json:"lines"`
}

// WhyResult is the answer of rollhook why: one object, the last failed job of a service and what to read about it.
type WhyResult struct {
	Project string `json:"project"`
	Service string `json:"service"`
	State   string `json:"state"`
	// Failed is false when the service has no failed job; Summary then says what the service last did.
	Failed  bool     `json:"failed"`
	Summary string   `json:"summary"`
	Job     *WhyJob  `json:"job,omitempty"`
	Failure *Failure `json:"failure,omitempty"`
	// JobLog is the end of the job's log; when retention removed it, the one line the server writes in its place.
	JobLog          []string   `json:"job_log"`
	ContainerOutput *WhyOutput `json:"container_output,omitempty"`
}

func runWhy(ctx context.Context, env *Env, args []string) error {
	p, err := env.parse("why", "why <service> [--format json|plain]", "rollhook why web", args, nil)
	if err != nil {
		return err
	}
	if len(p.args) != 1 {
		return fail(ExitUsage, "rollhook why --help", "why takes one service, got %d arguments", len(p.args))
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	svc, err := lookupService(ctx, c, "rollhook why %s", p.args[0])
	if err != nil {
		return env.servicesError(err)
	}
	res := WhyResult{Project: svc.Project, Service: svc.Service, State: svc.State, JobLog: []string{}}

	// The project and the compose file of the service's newest job tell it apart from a service of that name in
	// another project. The compose file is still needed: a job from before the server recorded projects has none.
	var failedJobs []Job
	var composePath string
	if svc.LastJob != nil {
		latestJob, err := c.job(ctx, svc.LastJob.ID)
		if err != nil {
			return env.fromError(err, "rollhook status "+p.args[0])
		}
		query := jobsQuery{service: svc.Service, project: svc.Project, status: "failed", limit: 1}
		if latestJob.ComposePath != nil {
			composePath = *latestJob.ComposePath
			query.composePath = composePath
		}
		if failedJobs, err = c.jobs(ctx, query); err != nil {
			return env.fromError(err, "rollhook status "+p.args[0])
		}
	}
	if len(failedJobs) == 0 {
		res.Summary = noFailureSummary(svc)
		return env.printWhy(p.format, res)
	}
	job := failedJobs[0]
	if isOtherJob(job, svc.Project, svc.Service, composePath) || job.Status != "failed" {
		return env.olderServerAnswer()
	}
	res.Failed = true
	res.Failure = job.Failure
	if res.Failure == nil {
		message := "the job failed with no recorded kind"
		if job.Error != nil {
			message = *job.Error
		}
		res.Failure = &Failure{Message: message}
	}
	latest := svc.LastJob != nil && svc.LastJob.ID == job.ID
	res.Job = &WhyJob{ID: job.ID, Status: job.Status, ImageTag: job.ImageTag, Trigger: job.Trigger, Finished: job.UpdatedAt.UTC(), Latest: latest}
	res.Summary = fmt.Sprintf("deploy of %s failed %s", job.ImageTag, age(env.Now(), job.UpdatedAt))
	if res.Failure.Kind != "" {
		res.Summary += " (" + res.Failure.Kind + ")"
	}
	if !latest && svc.LastJob != nil {
		res.Summary += fmt.Sprintf("; a later job %s is %s", short(svc.LastJob.ID, shortIDLen), svc.LastJob.Status)
	}

	if res.JobLog, err = lastJobLogLines(ctx, env, c, job.ID, whyJobLogLines); err != nil {
		return err
	}
	if res.ContainerOutput, err = whyOutput(ctx, env, c, svc, job.ID, latest); err != nil {
		return err
	}
	return env.printWhy(p.format, res)
}

// noFailureSummary says what the service's newest job did, for a service with no failed job.
func noFailureSummary(svc Service) string {
	if svc.LastJob == nil {
		return "no failed deploy: RollHook never deployed " + svc.Service
	}
	return fmt.Sprintf("no failed deploy: the last job %s is %s", short(svc.LastJob.ID, shortIDLen), svc.LastJob.Status)
}

// lastJobLogLines reads a job's log and keeps its last n lines.
func lastJobLogLines(ctx context.Context, env *Env, c *Client, id string, n int) ([]string, error) {
	ring := make([]string, 0, n)
	err := c.streamLogs(ctx, id, func(line string) {
		if len(ring) == n {
			ring = ring[1:]
		}
		ring = append(ring, line)
	})
	if err != nil {
		return nil, env.fromError(err, "rollhook logs "+id)
	}
	return ring, nil
}

// whyOutput reads what the failed rollout's container printed, else (when the failed job is the service's
// latest) what the running replicas print.
func whyOutput(ctx context.Context, env *Env, c *Client, svc Service, jobID string, latest bool) (*WhyOutput, error) {
	text, err := c.containerLogs(ctx, jobID)
	var ae *apiError
	switch {
	case err == nil:
		return &WhyOutput{Source: sourceRollout, Lines: splitLines(tailText(text, whyOutputLines))}, nil
	case !errors.As(err, &ae) || ae.status != http.StatusNotFound:
		return nil, env.fromError(err, "rollhook logs "+jobID+" --container")
	}
	out := &WhyOutput{Source: sourceNoOutput, Lines: []string{}}
	if !latest {
		return out, nil
	}
	logs, err := c.serviceLogs(ctx, svc.Project, svc.Service, whyOutputLines)
	if err != nil {
		return nil, env.fromError(err, "rollhook logs --service "+svc.Project+"/"+svc.Service)
	}
	for _, r := range logs.Replicas {
		for _, l := range r.Lines {
			if len(logs.Replicas) > 1 {
				l = "[" + r.ID + "] " + l
			}
			out.Lines = append(out.Lines, l)
		}
	}
	if len(out.Lines) > 0 {
		out.Source = sourceReplica
		out.Lines = out.Lines[max(0, len(out.Lines)-whyOutputLines):]
	}
	return out, nil
}

func splitLines(text string) []string {
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return []string{}
	}
	return strings.Split(text, "\n")
}

func (e *Env) printWhy(format string, r WhyResult) error {
	if format == formatJSON {
		return printJSON(e.Stdout, r)
	}
	fmt.Fprintf(e.Stdout, "%s/%s: %s\n", r.Project, r.Service, r.Summary)
	if !r.Failed {
		return nil
	}
	if r.Job != nil {
		fmt.Fprintf(e.Stdout, "job: %s\n", r.Job.ID)
	}
	if f := r.Failure; f != nil {
		if f.Message != "" {
			fmt.Fprintf(e.Stdout, "message: %s\n", oneLineOf(f.Message))
		}
		if f.Hint != "" {
			fmt.Fprintf(e.Stdout, "hint: %s\n", f.Hint)
		}
	}
	fmt.Fprintf(e.Stdout, "\njob log (last %d lines):\n", whyJobLogLines)
	writeIndented(e.Stdout, r.JobLog)
	if o := r.ContainerOutput; o != nil {
		fmt.Fprintf(e.Stdout, "\ncontainer output (%s, last %d lines):\n", strings.ReplaceAll(o.Source, "_", " "), whyOutputLines)
		writeIndented(e.Stdout, o.Lines)
	}
	return nil
}

func oneLineOf(s string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return first
}

func writeIndented(w io.Writer, lines []string) {
	if len(lines) == 0 {
		fmt.Fprintf(w, "  (none)\n")
		return
	}
	for _, l := range lines {
		fmt.Fprintf(w, "  %s\n", l)
	}
}
