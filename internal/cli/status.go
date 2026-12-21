package cli

import (
	"context"
	"fmt"
	"strings"
)

func runStatus(ctx context.Context, env *Env, args []string) error {
	p, err := env.parse("status", "status [service] [--format json|plain]", "rollhook status web", args, nil)
	if err != nil {
		return err
	}
	if len(p.args) > 1 {
		return fail(ExitUsage, "rollhook status --help", "status takes at most one service, got %d", len(p.args))
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	name := ""
	if len(p.args) == 1 {
		name = p.args[0]
	}
	services, err := c.services(ctx, name)
	if err != nil {
		return env.servicesError(err)
	}
	if name != "" {
		services = matchServices(services, name) // a server that predates the filter answered every service
		if len(services) == 0 {
			return fail(ExitNotFound, "rollhook status", "no service %q", p.args[0])
		}
	}
	if services == nil {
		services = []Service{}
	}
	if p.format == formatJSON {
		return printJSON(env.Stdout, services)
	}
	rows := [][]string{{"SERVICE", "STATE", "VERSION", "REPLICAS", "LAST DEPLOY"}}
	for _, s := range services {
		rows = append(rows, []string{serviceLabel(services, s), s.State, serviceVersion(s), fmt.Sprint(len(s.Replicas)), lastDeploy(env, s)})
	}
	table(env.Stdout, rows)
	return nil
}

// matchServices returns the services named by name: "service" in any project, or "project/service".
func matchServices(services []Service, name string) []Service {
	var out []Service
	for _, s := range services {
		if s.Service == name || s.Project+"/"+s.Service == name {
			out = append(out, s)
		}
	}
	return out
}

// serviceLabel is the service's name, qualified by its project when another entry shares the name.
func serviceLabel(all []Service, s Service) string {
	for _, o := range all {
		if o.Service == s.Service && o.Project != s.Project {
			return s.Project + "/" + s.Service
		}
	}
	return s.Service
}

// serviceVersion is the tag the service runs, else the start of its digest.
func serviceVersion(s Service) string {
	if s.Version != "" {
		return s.Version
	}
	if d := strings.TrimPrefix(s.Digest, "sha256:"); d != "" {
		return short(d, 12)
	}
	return "-"
}

func lastDeploy(env *Env, s Service) string {
	if s.LastJob == nil {
		return "-"
	}
	if s.LastJob.FinishedAt == nil {
		return s.LastJob.Status
	}
	return s.LastJob.Status + " " + age(env.Now(), *s.LastJob.FinishedAt)
}
