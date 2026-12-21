package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"
)

func runStatus(ctx context.Context, env *Env, args []string) error {
	var check bool
	p, err := env.parse("status", "status [service] [--check] [--format json|plain]", "rollhook status web --check", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&check, "check", false, "exit 1 when a service does not run healthy or its last deploy failed")
	})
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
	if err := env.printStatus(p.format, services); err != nil {
		return err
	}
	if checked := checkServices(services); check && checked.faults() != "" {
		return fail(ExitFailed, checked.nextCommand(), "not fine: %s", checked.faults())
	}
	return nil
}

func (e *Env) printStatus(format string, services []Service) error {
	if format == formatJSON {
		return printJSON(e.Stdout, services)
	}
	rows := [][]string{{"SERVICE", "STATE", "VERSION", "REPLICAS", "LAST DEPLOY"}}
	for _, s := range services {
		rows = append(rows, []string{serviceLabel(services, s), s.State, serviceVersion(s), fmt.Sprint(len(s.Replicas)), lastDeploy(e, s)})
	}
	table(e.Stdout, rows)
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
