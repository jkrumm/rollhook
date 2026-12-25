package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

// minSHALen is the shortest commit prefix verify accepts, and the shortest tag it compares.
const minSHALen = 7

// defaultVerifyTimeout is how long verify --wait waits for the deploy of a commit.
const defaultVerifyTimeout = 5 * time.Minute

// defaultVerifyPoll is how long verify --wait waits before it looks again when no job runs.
const defaultVerifyPoll = 5 * time.Second

// verifyResult is what verify reports on stdout in json.
type verifyResult struct {
	Project         string         `json:"project"`
	Service         string         `json:"service"`
	SHA             string         `json:"sha"`
	Version         string         `json:"version"`
	State           string         `json:"state"`
	Replicas        int            `json:"replicas"`
	ReplicasHealthy int            `json:"replicas_healthy"`
	Verified        bool           `json:"verified"`
	Reason          string         `json:"reason,omitempty"`
	Failure         *verifyFailure `json:"failure,omitempty"`
}

// verifyFailure is the failed deploy of the sha, when there is one.
type verifyFailure struct {
	JobID string `json:"job_id"`
	Kind  string `json:"kind,omitempty"`
	Hint  string `json:"hint,omitempty"`
}

// verdict is what one look at a service says about the sha.
type verdict struct {
	res  verifyResult
	next string // the command that shows more
	code int    // ExitOK, ExitFailed, or ExitPending while a job of the service is queued or running
	job  *ServiceJob
}

func runVerify(ctx context.Context, env *Env, args []string) error {
	var sha string
	var wait bool
	timeout := defaultVerifyTimeout
	p, err := env.parse("verify", "verify <service> --sha <sha> [--wait [--timeout 5m]] [--format json|plain]", "rollhook verify api --sha b7710fe --wait", args, func(fs *flag.FlagSet) {
		fs.StringVar(&sha, "sha", "", "commit the service must run: at least 7 hex characters, a prefix of the tag or the other way round")
		fs.BoolVar(&wait, "wait", false, "wait for the deploy of the sha: follow a queued or running job, look again every 5 s while there is none or the server does not answer (429, 5xx); exit 10 at --timeout")
		fs.DurationVar(&timeout, "timeout", defaultVerifyTimeout, "how long --wait waits, for example 90s or 5m")
	})
	if err != nil {
		return err
	}
	if len(p.args) != 1 {
		return fail(ExitUsage, "rollhook verify --help", "verify takes one service, got %d arguments", len(p.args))
	}
	sha = strings.ToLower(strings.TrimSpace(sha))
	if len(sha) < minSHALen || strings.Trim(sha, "0123456789abcdef") != "" {
		return fail(ExitUsage, "rollhook verify --help", "--sha must be at least %d hex characters, got %q", minSHALen, sha)
	}
	if timeout <= 0 {
		return fail(ExitUsage, "rollhook verify --help", "--timeout must be positive, got %s", timeout)
	}
	c, err := env.client()
	if err != nil {
		return err
	}

	waitCtx := ctx
	if wait {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	poll := env.VerifyPoll
	if poll <= 0 {
		poll = defaultVerifyPoll
	}

	var last verdict
	var lastErr error // of the newest request, when a wait goes on after it
	answered := false // the server has listed services once
	for {
		svc, err := lookupService(waitCtx, c, p.args[0], sha)
		switch {
		case err == nil:
			answered, lastErr = true, nil
			last = judge(svc, sha)
			if last.code == ExitOK {
				return printVerified(env, p.format, last.res)
			}
			// Only a failed deploy of the sha ends a wait early: anything else is a deploy that has not come yet.
			if !wait || last.res.Failure != nil {
				return refuse(env, p.format, last)
			}
			if last.job != nil && (last.job.Status == "queued" || last.job.Status == "running") {
				job, err := followJob(waitCtx, c, last.job.ID, func(string) {})
				if err != nil && waitCtx.Err() == nil {
					if !passing(err, answered) {
						return env.fromError(err, "rollhook jobs")
					}
					lastErr = err
				}
				if job.finished() {
					continue
				}
			}
		case ctx.Err() != nil:
			return ctx.Err()
		case wait && waitCtx.Err() != nil:
			return verifyTimeout(env, p.format, last, lastErr, p.args[0], sha, timeout)
		case wait && passing(err, answered):
			lastErr = err
		default:
			var ce *cliError
			if errors.As(err, &ce) {
				return ce
			}
			return env.servicesError(err)
		}
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return verifyTimeout(env, p.format, last, lastErr, p.args[0], sha, timeout)
		case <-time.After(poll):
		}
	}
}

// passing reports whether a wait looks again after err: no answer, a 429 or a 5xx. Once the server has answered,
// so does a 404 that is not its own "no service": a proxy has no route to it while it restarts.
func passing(err error, answered bool) bool {
	var ne *networkError
	if errors.As(err, &ne) {
		return true
	}
	var ae *apiError
	if !errors.As(err, &ae) {
		return false
	}
	if ae.status == http.StatusNotFound {
		return answered && !strings.HasPrefix(ae.detail, "no service")
	}
	return ae.status == http.StatusTooManyRequests || ae.status >= http.StatusInternalServerError
}

// lookupService reads the one service name stands for.
func lookupService(ctx context.Context, c *Client, name, sha string) (Service, error) {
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
	return Service{}, fail(ExitUsage, "rollhook verify "+found[0].Project+"/"+found[0].Service+" --sha "+sha, "service %q exists in %d projects", name, len(found))
}

// judge says what one look at svc means for the sha.
func judge(svc Service, sha string) verdict {
	v := verdict{job: svc.LastJob, next: "rollhook jobs --app " + path.Base(svc.Image)}
	res := &v.res
	*res = verifyResult{Project: svc.Project, Service: svc.Service, SHA: sha, Version: svc.Version, State: svc.State, Replicas: len(svc.Replicas)}
	res.ReplicasHealthy = healthyReplicas(svc)
	v.code = ExitFailed

	j := svc.LastJob
	switch {
	case j != nil && (j.Status == "queued" || j.Status == "running"):
		res.Reason = fmt.Sprintf("a deploy of %s is %s (job %s)", svc.Service, j.Status, short(j.ID, shortIDLen))
		v.next, v.code = "rollhook logs "+j.ID+" --follow", ExitPending
	case j != nil && j.Status == "failed" && shaMatches(imageTag(j.ImageTag), sha):
		res.Failure = &verifyFailure{JobID: j.ID}
		res.Reason = fmt.Sprintf("deploy of %s failed", sha)
		if f := j.Failure; f != nil {
			res.Failure.Kind, res.Failure.Hint = f.Kind, f.Hint
			res.Reason += " (" + f.Kind + ")"
			if f.Hint != "" {
				res.Reason += ": " + f.Hint
			}
		}
		v.next = "rollhook logs " + j.ID
		if j.HasContainerLog {
			v.next += " --container"
		}
	case len(svc.Replicas) == 0:
		res.Reason = fmt.Sprintf("%s is %s: no replica runs", svc.Service, svc.State)
	case !shaMatches(svc.Version, sha):
		res.Reason = fmt.Sprintf("%s runs %s, not %s", svc.Service, serviceVersion(svc), sha)
	case res.ReplicasHealthy != res.Replicas:
		res.Reason = fmt.Sprintf("%s runs %s but %d of %d replicas are not healthy (%s)",
			svc.Service, svc.Version, res.Replicas-res.ReplicasHealthy, res.Replicas, svc.State)
		v.next = "rollhook status " + svc.Service
	default:
		v.code = ExitOK
		res.Verified = true
	}
	return v
}

func printVerified(env *Env, format string, res verifyResult) error {
	if format == formatJSON {
		return printJSON(env.Stdout, res)
	}
	fmt.Fprintf(env.Stdout, "%s runs %s, %d of %d replicas healthy\n", res.Service, res.Version, res.ReplicasHealthy, res.Replicas)
	return nil
}

// refuse ends verify with the verdict's exit code; the result is still data on stdout in json.
func refuse(env *Env, format string, v verdict) error {
	if format == formatJSON {
		if err := printJSON(env.Stdout, v.res); err != nil {
			return err
		}
	}
	return fail(v.code, v.next, "%s", v.res.Reason)
}

// verifyTimeout ends verify --wait when the deploy of the sha did not show up in time.
func verifyTimeout(env *Env, format string, last verdict, lastErr error, name, sha string, timeout time.Duration) error {
	if last.res.Service == "" { // not one look finished
		last.res.Service, last.res.SHA = name, sha
		last.res.Reason = "no answer from the server"
		last.next = "rollhook status " + name
	}
	last.res.Reason = fmt.Sprintf("no deploy of %s finished healthy within %s: %s", sha, timeout, last.res.Reason)
	if lastErr != nil {
		last.res.Reason += fmt.Sprintf("; last error: %v", lastErr)
	}
	last.code = ExitPending
	return refuse(env, format, last)
}

// noCommitTag is the tag `rollhook ship` gives a source that is no commit: a dirty tree ("<sha12>-dirty-<time>"), which
// starts like its commit but is not it, or no git at all ("<time>"), whose digits could start like a sha.
var noCommitTag = regexp.MustCompile(`^([0-9a-f]{12}-dirty-)?[0-9]{8}t[0-9]{6}$`)

// shaMatches reports whether an image tag stands for the commit sha: one starts with the other, and
// the tag has at least minSHALen characters, so "v2" never matches.
func shaMatches(tag, sha string) bool {
	tag = strings.ToLower(tag)
	if len(tag) < minSHALen || noCommitTag.MatchString(tag) {
		return false
	}
	return strings.HasPrefix(tag, sha) || strings.HasPrefix(sha, tag)
}
