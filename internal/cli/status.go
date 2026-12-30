package cli

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"
)

func runStatus(ctx context.Context, env *Env, args []string) error {
	var check, full bool
	p, err := env.parse("status", "status [service] [--check] [--full] [--format json|plain]", "rollhook status web --check", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&full, "full", false, "every field of every service, as `status <service>` shows it")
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
		all := services
		services = matchServices(all, name) // a server that predates the filter answered every service
		if len(services) == 0 {
			return noService(p.args[0], all)
		}
	}
	if services == nil {
		services = []Service{}
	}
	if err := env.printStatus(p.format, services, full || name != ""); err != nil {
		return err
	}
	if checked := checkServices(services); check && checked.faults() != "" {
		return fail(ExitFailed, checked.nextCommand(), "not fine: %s", checked.faults())
	}
	return nil
}

// statusLine is one service of `status` without a name and without --full: what answers "is it fine, and since when".
type statusLine struct {
	Name            string     `json:"name"` // "service", or "project/service" when two projects share the name
	Version         string     `json:"version"`
	State           string     `json:"state"`
	Replicas        int        `json:"replicas"`
	ReplicasHealthy int        `json:"replicas_healthy"`
	LastJob         *statusJob `json:"last_job,omitempty"`
}

type statusJob struct {
	ID         string     `json:"id"`
	Status     string     `json:"status"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Commit     *Commit    `json:"commit,omitempty"`
}

func slimStatus(services []Service) []statusLine {
	out := make([]statusLine, 0, len(services))
	for _, s := range services {
		line := statusLine{Name: serviceLabel(services, s), Version: s.Version, State: s.State, Replicas: len(s.Replicas), ReplicasHealthy: healthyReplicas(s)}
		if j := s.LastJob; j != nil {
			line.LastJob = &statusJob{ID: j.ID, Status: j.Status, FinishedAt: j.FinishedAt, Commit: j.Commit}
		}
		out = append(out, line)
	}
	return out
}

func healthyReplicas(s Service) int {
	n := 0
	for _, r := range s.Replicas {
		if r.Health == "healthy" {
			n++
		}
	}
	return n
}

// printStatus writes the services: slim by default, every field with full.
func (e *Env) printStatus(format string, services []Service, full bool) error {
	if format == formatJSON {
		if full {
			return printJSON(e.Stdout, services)
		}
		return printJSON(e.Stdout, slimStatus(services))
	}
	showMessage := slices.ContainsFunc(services, func(s Service) bool { return shownMessage(versionCommit(s)) != "" })
	header := []string{"SERVICE", "STATE", "VERSION", "REPLICAS", "LAST DEPLOY"}
	if showMessage {
		header = slices.Insert(header, 3, "MESSAGE")
	}
	if full {
		header = append(header, "IMAGE", "DIGEST", "STARTED", "ROLLBACK TO")
	}
	rows := [][]string{header}
	for _, s := range services {
		row := []string{serviceLabel(services, s), s.State, serviceVersion(s), fmt.Sprintf("%d/%d", healthyReplicas(s), len(s.Replicas)), lastDeploy(e, s)}
		if showMessage {
			row = slices.Insert(row, 3, shownMessage(versionCommit(s)))
		}
		if full {
			row = append(row, orDash(s.Image), orDash(short(strings.TrimPrefix(s.Digest, "sha256:"), 12)), newestStart(e, s), orDash(strings.Join(s.RollbackTo, ", ")))
		}
		rows = append(rows, row)
	}
	table(e.Stdout, rows)
	return nil
}

// newestStart is the age of the replica that started last.
func newestStart(env *Env, s Service) string {
	var newest time.Time
	for _, r := range s.Replicas {
		if r.StartedAt != nil && r.StartedAt.After(newest) {
			newest = *r.StartedAt
		}
	}
	if newest.IsZero() {
		return "-"
	}
	return age(env.Now(), newest)
}

// noService is the not-found answer for name, with the names all holds.
func noService(name string, all []Service) *cliError {
	if len(all) == 0 {
		return fail(ExitNotFound, "rollhook status", "no service %q: RollHook lists none", name)
	}
	names := make([]string, len(all))
	for i, s := range all {
		names[i] = s.Project + "/" + s.Service
	}
	return fail(ExitNotFound, "rollhook status", "no service %q; services (project/service): %s", name, strings.Join(names, ", "))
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

// messageWidth is how many characters of a commit message the tables show.
const messageWidth = 60

// shownMessage is the first line of the message of c as a table shows it, cut to messageWidth; "" without a commit.
func shownMessage(c *Commit) string {
	if c == nil {
		return ""
	}
	return firstLine(c.Message, messageWidth)
}

// versionCommit is the commit of the version the service runs: that of its last job, when that job deployed this
// version. A job of another version says nothing about the running one.
func versionCommit(s Service) *Commit {
	j := s.LastJob
	if j == nil || s.Version == "" || imageTag(j.ImageTag) != s.Version {
		return nil
	}
	return j.Commit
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
