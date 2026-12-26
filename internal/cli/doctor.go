package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

const (
	dockerOK       = "ok"
	healthShutdown = "shutting_down"
)

// DoctorServices counts the services and names the ones that are not fine, each as "service", or "project/service"
// when two projects share the name.
type DoctorServices struct {
	Total int `json:"total"`
	// Unhealthy runs, but not healthy: state unhealthy or starting.
	Unhealthy []string `json:"unhealthy"`
	// Stopped runs nothing: state stopped or not_deployed.
	Stopped []string `json:"stopped"`
	// LastFailed is every service whose newest deploy job failed, whatever it runs now.
	LastFailed []string `json:"last_failed"`
}

// DoctorResult is the answer of rollhook doctor.
type DoctorResult struct {
	ServerVersion string `json:"server_version"`
	CLIVersion    string `json:"cli_version"`
	Scope         string `json:"scope"`
	Docker        string `json:"docker"`
	// Services is null when the server cannot reach Docker: it cannot list them.
	Services *DoctorServices `json:"services"`
}

// checkServices is the one judgement of doctor and status --check: a service is fine when it runs healthy and its
// last deploy job did not fail.
func checkServices(services []Service) DoctorServices {
	out := DoctorServices{Total: len(services), Unhealthy: []string{}, Stopped: []string{}, LastFailed: []string{}}
	for _, s := range services {
		label := serviceLabel(services, s)
		switch s.State {
		case "running":
		case "stopped", "not_deployed":
			out.Stopped = append(out.Stopped, label)
		default:
			out.Unhealthy = append(out.Unhealthy, label)
		}
		if s.LastJob != nil && s.LastJob.Status == "failed" {
			out.LastFailed = append(out.LastFailed, label)
		}
	}
	return out
}

// faults says in one line what is not fine; it is empty when everything is.
func (d DoctorServices) faults() string {
	var parts []string
	for _, p := range []struct {
		what  string
		names []string
	}{{"unhealthy", d.Unhealthy}, {"stopped", d.Stopped}, {"last deploy failed", d.LastFailed}} {
		if len(p.names) > 0 {
			parts = append(parts, p.what+": "+strings.Join(p.names, ", "))
		}
	}
	return strings.Join(parts, "; ")
}

// nextCommand is the command that says more about the first fault: why a deploy failed before what a service prints.
func (d DoctorServices) nextCommand() string {
	switch {
	case len(d.LastFailed) > 0:
		return "rollhook why " + d.LastFailed[0]
	case len(d.Unhealthy) > 0:
		return "rollhook logs --service " + d.Unhealthy[0]
	case len(d.Stopped) > 0:
		name := d.Stopped[0]
		return "rollhook jobs --service " + name[strings.LastIndex(name, "/")+1:]
	}
	return ""
}

func runDoctor(ctx context.Context, env *Env, args []string) error {
	p, err := env.parse("doctor", "doctor [--format json|plain]", "rollhook doctor", args, nil)
	if err != nil {
		return err
	}
	if len(p.args) > 0 {
		return fail(ExitUsage, "rollhook doctor --help", "doctor takes no arguments, got %q", p.args[0])
	}
	c, err := env.client()
	if err != nil {
		return err
	}
	health, err := c.health(ctx)
	if err != nil {
		return env.doctorError(err)
	}
	ready, err := c.ready(ctx)
	if err != nil {
		return env.doctorError(err)
	}
	who, err := c.whoami(ctx)
	if err != nil {
		return env.doctorError(err)
	}
	res := DoctorResult{ServerVersion: health.Version, CLIVersion: env.Version, Scope: who.Scope, Docker: ready.Docker}
	// Without Docker the server has no services to tell of.
	if ready.Docker == dockerOK {
		services, err := c.services(ctx, "")
		if err != nil {
			return env.servicesError(err)
		}
		checked := checkServices(services)
		res.Services = &checked
	}
	if err := env.printDoctor(p.format, res); err != nil {
		return err
	}
	probe := "curl -sS " + strings.TrimRight(env.URL, "/") + "/ready"
	switch {
	case health.Status == healthShutdown:
		return fail(ExitFailed, probe, "not fine: the server is shutting down")
	case res.Services == nil:
		return fail(ExitFailed, probe, "not fine: the server cannot reach Docker (%s)", ready.Docker)
	case res.Services.faults() != "":
		return fail(ExitFailed, res.Services.nextCommand(), "not fine: %s", res.Services.faults())
	}
	return nil
}

// doctorError is fromError for the reads of doctor: a route the server does not have means it is older than this CLI.
func (e *Env) doctorError(err error) error {
	var ae *apiError
	if errors.As(err, &ae) && ae.status == http.StatusNotFound {
		return fail(ExitServerVersion, "curl -sS "+strings.TrimRight(e.URL, "/")+"/health", "the server has no GET %s: it is older than this CLI, a proxy in front of it has no route to it, or ROLLHOOK_URL is not a RollHook", ae.path)
	}
	return e.fromError(err, "rollhook status")
}

func (e *Env) printDoctor(format string, r DoctorResult) error {
	if format == formatJSON {
		return printJSON(e.Stdout, r)
	}
	rows := [][]string{{"server", r.ServerVersion}, {"cli", r.CLIVersion}, {"scope", r.Scope}, {"docker", r.Docker}}
	if s := r.Services; s != nil {
		list := func(names []string) string { return orDash(strings.Join(names, ", ")) }
		rows = append(rows,
			[]string{"services", fmt.Sprint(s.Total)},
			[]string{"unhealthy", list(s.Unhealthy)},
			[]string{"stopped", list(s.Stopped)},
			[]string{"last failed", list(s.LastFailed)},
		)
	}
	table(e.Stdout, rows)
	return nil
}
