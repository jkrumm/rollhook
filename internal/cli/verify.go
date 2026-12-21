package cli

import (
	"context"
	"flag"
	"fmt"
	"path"
	"strings"
)

// minSHALen is the shortest commit prefix verify accepts, and the shortest tag it compares.
const minSHALen = 7

// verifyResult is what verify reports on stdout in json.
type verifyResult struct {
	Project         string `json:"project"`
	Service         string `json:"service"`
	SHA             string `json:"sha"`
	Version         string `json:"version"`
	State           string `json:"state"`
	Replicas        int    `json:"replicas"`
	ReplicasHealthy int    `json:"replicas_healthy"`
	Verified        bool   `json:"verified"`
	Reason          string `json:"reason,omitempty"`
}

func runVerify(ctx context.Context, env *Env, args []string) error {
	var sha string
	p, err := env.parse("verify", "verify <service> --sha <sha> [--format json|plain]", "rollhook verify api --sha b7710fe", args, func(fs *flag.FlagSet) {
		fs.StringVar(&sha, "sha", "", "commit the service must run: at least 7 hex characters, a prefix of the tag or the other way round")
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
	c, err := env.client()
	if err != nil {
		return err
	}
	all, err := c.services(ctx, p.args[0])
	if err != nil {
		return env.servicesError(err)
	}
	found := matchServices(all, p.args[0])
	switch len(found) {
	case 0:
		return fail(ExitNotFound, "rollhook status", "no service %q", p.args[0])
	case 1:
	default:
		return fail(ExitUsage, "rollhook verify "+found[0].Project+"/"+found[0].Service+" --sha "+sha, "service %q exists in %d projects", p.args[0], len(found))
	}
	svc := found[0]

	res := verifyResult{Project: svc.Project, Service: svc.Service, SHA: sha, Version: svc.Version, State: svc.State, Replicas: len(svc.Replicas)}
	for _, r := range svc.Replicas {
		if r.Health == "healthy" {
			res.ReplicasHealthy++
		}
	}
	// A reason ends verify with exit 1; the result is still data on stdout in json.
	refuse := func(next, format string, args ...any) error {
		res.Reason = fmt.Sprintf(format, args...)
		if p.format == formatJSON {
			if err := printJSON(env.Stdout, res); err != nil {
				return err
			}
		}
		return fail(ExitFailed, next, "%s", res.Reason)
	}

	if j := svc.LastJob; j != nil && (j.Status == "queued" || j.Status == "running") {
		res.Reason = fmt.Sprintf("a deploy of %s is %s (job %s)", svc.Service, j.Status, short(j.ID, shortIDLen))
		if p.format == formatJSON {
			if err := printJSON(env.Stdout, res); err != nil {
				return err
			}
		}
		return fail(ExitPending, "rollhook logs "+j.ID+" --follow", "%s", res.Reason)
	}

	jobs := "rollhook jobs --app " + path.Base(svc.Image)
	switch {
	case len(svc.Replicas) == 0:
		return refuse(jobs, "%s is %s: no replica runs", svc.Service, svc.State)
	case !shaMatches(svc.Version, sha):
		return refuse(jobs, "%s runs %s, not %s", svc.Service, serviceVersion(svc), sha)
	case res.ReplicasHealthy != res.Replicas:
		return refuse("rollhook status "+svc.Service, "%s runs %s but %d of %d replicas are not healthy (%s)",
			svc.Service, svc.Version, res.Replicas-res.ReplicasHealthy, res.Replicas, svc.State)
	}
	res.Verified = true
	if p.format == formatJSON {
		return printJSON(env.Stdout, res)
	}
	fmt.Fprintf(env.Stdout, "%s runs %s, %d of %d replicas healthy\n", svc.Service, svc.Version, res.ReplicasHealthy, res.Replicas)
	return nil
}

// shaMatches reports whether an image tag stands for the commit sha: one starts with the other, and
// the tag has at least minSHALen characters, so "v2" never matches.
func shaMatches(tag, sha string) bool {
	tag = strings.ToLower(tag)
	if len(tag) < minSHALen {
		return false
	}
	return strings.HasPrefix(tag, sha) || strings.HasPrefix(sha, tag)
}
