package steps

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
)

// FailError is a step failure that knows its kind, and for a rollout the
// container it gave up on. Error() is the plain message, unchanged by the kind.
type FailError struct {
	Kind      db.FailureKind
	Container *db.ContainerFailure
	Err       error
}

func (e *FailError) Error() string { return e.Err.Error() }
func (e *FailError) Unwrap() error { return e.Err }

// FailureKind lets a span record the kind (telemetry.Kinded).
func (e *FailError) FailureKind() string { return string(e.Kind) }

// fail tags err with kind.
func fail(kind db.FailureKind, err error) error {
	return &FailError{Kind: kind, Err: err}
}

const (
	// containerLogTail is how many log lines of a container the rollback keeps.
	containerLogTail = 200
	// containerLogMaxBytes caps the kept log of one container.
	containerLogMaxBytes = 64 << 10
)

// reportBudget is the longest a rollback waits for the container reports; package
// var so tests can shrink it.
var reportBudget = 5 * time.Second

// ContainerReport is what is left to read of a new container the rollback is
// about to remove: its state, its last healthcheck output and the tail of its
// own output.
type ContainerReport struct {
	ID           string
	State        string
	ExitCode     int
	HealthOutput string
	Logs         []byte
	// Err is why the report is incomplete; empty when it is whole.
	Err string
}

// ReportFunc receives the reports of the containers a rollback removes, before it
// removes them. It must not block for long: the rollback waits for it up to
// reportBudget.
type ReportFunc func(reports []ContainerReport)

// reportContainers reads the reports of containers and hands them to report. It
// never delays the caller by more than reportBudget: a daemon that hangs on the
// logs call costs the reports, not the rollback.
func reportContainers(api dockerpkg.API, containers []dockerpkg.Container, report ReportFunc, logFn func(string)) {
	if report == nil || len(containers) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), reportBudget)
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		reports := make([]ContainerReport, 0, len(containers))
		for _, c := range containers {
			reports = append(reports, readContainer(ctx, api, c.ID))
		}
		report(reports)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		logFn(fmt.Sprintf("[rollout] Warning: reading the new containers' logs took longer than %s; rolling back without them", reportBudget))
	}
}

func readContainer(ctx context.Context, api dockerpkg.API, id string) ContainerReport {
	r := ContainerReport{ID: id}
	var problems []string
	detail, err := dockerpkg.InspectContainer(ctx, api, id)
	if err != nil {
		problems = append(problems, err.Error())
	} else {
		r.State, r.ExitCode, r.HealthOutput = detail.State, detail.ExitCode, detail.HealthOutput
	}
	logs, err := api.ContainerLogs(ctx, id, containerLogTail)
	if err != nil {
		problems = append(problems, fmt.Sprintf("reading logs: %s", err))
	}
	if len(logs) > containerLogMaxBytes {
		logs = logs[len(logs)-containerLogMaxBytes:]
	}
	r.Logs = logs
	r.Err = strings.Join(problems, "; ")
	return r
}
