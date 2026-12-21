package steps

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

// reportCollector is a ReportFunc that keeps what it was given.
type reportCollector struct {
	mu      sync.Mutex
	reports []ContainerReport
	called  int
}

func (c *reportCollector) report(r []ContainerReport) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.called++
	c.reports = append(c.reports, r...)
}

func rolloutWithReport(t *testing.T, f *dockertest.Fake, timeoutMS int, rc *reportCollector) error {
	t.Helper()
	compose := func(context.Context, string, []string, ...string) ([]byte, error) {
		add(f, "new1", "running")
		return nil, nil
	}
	return rollout(context.Background(), f, compose, t.TempDir()+"/compose.yml", "web", "proj", "app:v2", timeoutMS, 0, func(string) {}, Hooks{Report: rc.report})
}

func failError(t *testing.T, err error) *FailError {
	t.Helper()
	var fe *FailError
	if !errors.As(err, &fe) {
		t.Fatalf("err = %v (%T), want a *FailError", err, err)
	}
	return fe
}

func TestRollout_FailureKinds(t *testing.T) {
	fastTiming(t)

	t.Run("unhealthy carries the container, its health output and no exit code", func(t *testing.T) {
		f := newFake()
		f.SetHealth("new1", "unhealthy")
		f.SetDetail("new1", "running", 0, "curl: (7) connection refused")
		f.SetLogs("new1", "listening on :3000\nboom\n")
		rc := &reportCollector{}

		fe := failError(t, rolloutWithReport(t, f, 2000, rc))
		if fe.Kind != db.FailureUnhealthy {
			t.Errorf("kind = %q, want unhealthy", fe.Kind)
		}
		if fe.Container == nil || fe.Container.ID != "new1" || fe.Container.HealthOutput != "curl: (7) connection refused" || fe.Container.ExitCode != nil {
			t.Errorf("container = %+v", fe.Container)
		}
		if !strings.Contains(fe.Error(), "became unhealthy") {
			t.Errorf("error text changed: %q", fe.Error())
		}
		if len(rc.reports) != 1 || !strings.Contains(string(rc.reports[0].Logs), "boom") || rc.reports[0].HealthOutput == "" {
			t.Errorf("reports = %+v, want the app's own output and health output", rc.reports)
		}
		if !slices.Contains(f.Removed(), "new1") {
			t.Errorf("new1 must still be rolled back, removed = %v", f.Removed())
		}
	})

	t.Run("an exited container fails at once, not after the timeout", func(t *testing.T) {
		f := newFake()
		f.SetHealth("new1", "starting")
		f.SetDetail("new1", "exited", 137, "")
		f.SetLogs("new1", "Killed\n")
		rc := &reportCollector{}

		start := time.Now()
		fe := failError(t, rolloutWithReport(t, f, 60_000, rc))
		if time.Since(start) > 2*time.Second {
			t.Errorf("took %s, an exited container must not wait for the health timeout", time.Since(start))
		}
		if fe.Kind != db.FailureExited {
			t.Errorf("kind = %q, want exited", fe.Kind)
		}
		if fe.Container == nil || fe.Container.ExitCode == nil || *fe.Container.ExitCode != 137 {
			t.Errorf("container = %+v, want exit code 137", fe.Container)
		}
		if len(rc.reports) != 1 || rc.reports[0].ExitCode != 137 {
			t.Errorf("reports = %+v", rc.reports)
		}
	})

	t.Run("health timeout carries the still running container", func(t *testing.T) {
		f := newFake()
		f.SetHealth("new1", "starting")
		f.SetDetail("new1", "running", 0, "starting up")

		fe := failError(t, rolloutWithReport(t, f, 30, &reportCollector{}))
		if fe.Kind != db.FailureHealthTimeout {
			t.Errorf("kind = %q, want health_timeout", fe.Kind)
		}
		if fe.Container == nil || fe.Container.ID != "new1" || fe.Container.HealthOutput != "starting up" || fe.Container.ExitCode != nil {
			t.Errorf("container = %+v", fe.Container)
		}
	})

	t.Run("compose up failure", func(t *testing.T) {
		f := newFake()
		compose := func(context.Context, string, []string, ...string) ([]byte, error) {
			return []byte("no such image"), errors.New("exit 1")
		}
		err := rollout(context.Background(), f, compose, t.TempDir()+"/compose.yml", "web", "proj", "app:v2", 100, 0, func(string) {}, Hooks{})
		if fe := failError(t, err); fe.Kind != db.FailureComposeUpFailed {
			t.Errorf("kind = %q, want compose_up_failed", fe.Kind)
		}
	})

	t.Run("too few new containers is a compose up failure", func(t *testing.T) {
		f := newFake()
		add(f, "old1", "running")
		compose := func(context.Context, string, []string, ...string) ([]byte, error) { return nil, nil }
		err := rollout(context.Background(), f, compose, t.TempDir()+"/compose.yml", "web", "proj", "app:v2", 100, 0, func(string) {}, Hooks{})
		if fe := failError(t, err); fe.Kind != db.FailureComposeUpFailed {
			t.Errorf("kind = %q, want compose_up_failed", fe.Kind)
		}
	})

	t.Run("a container without a healthcheck is a compose problem", func(t *testing.T) {
		f := newFake()
		f.SetHealth("new1", "")
		err := rolloutWithReport(t, f, 2000, &reportCollector{})
		if fe := failError(t, err); fe.Kind != db.FailureComposeInvalid {
			t.Errorf("kind = %q, want compose_invalid", fe.Kind)
		}
	})
}

func TestRollout_RollbackCompletesWhenReadingLogsFails(t *testing.T) {
	fastTiming(t)
	f := newFake()
	f.SetHealth("new1", "unhealthy")
	f.LogsErr = fmt.Errorf("daemon: no such container")
	rc := &reportCollector{}

	err := rolloutWithReport(t, f, 2000, rc)
	if fe := failError(t, err); fe.Kind != db.FailureUnhealthy {
		t.Errorf("kind = %q, want unhealthy", fe.Kind)
	}
	if !slices.Contains(f.Stopped(), "new1") || !slices.Contains(f.Removed(), "new1") {
		t.Errorf("rollback must complete, stopped = %v removed = %v", f.Stopped(), f.Removed())
	}
	if len(rc.reports) != 1 || !strings.Contains(rc.reports[0].Err, "reading logs") {
		t.Errorf("reports = %+v, want one that says reading the logs failed", rc.reports)
	}
}

func TestRollout_HangingLogsDelayTheRollbackByTheBudgetAtMost(t *testing.T) {
	fastTiming(t)
	old := reportBudget
	reportBudget = 100 * time.Millisecond
	t.Cleanup(func() { reportBudget = old })

	f := newFake()
	f.SetHealth("new1", "unhealthy")
	f.LogsHang = true

	start := time.Now()
	err := rolloutWithReport(t, f, 2000, &reportCollector{})
	elapsed := time.Since(start)

	if fe := failError(t, err); fe.Kind != db.FailureUnhealthy {
		t.Errorf("kind = %q, want unhealthy", fe.Kind)
	}
	if !slices.Contains(f.Removed(), "new1") {
		t.Errorf("rollback must complete, removed = %v", f.Removed())
	}
	if elapsed > 2*time.Second {
		t.Errorf("rollout took %s, the log read may hold it up by the budget only", elapsed)
	}
}

func TestReadContainer_KeepsTheLastBytes(t *testing.T) {
	f := newFake()
	add(f, "c1", "exited")
	f.SetLogs("c1", strings.Repeat("x", containerLogMaxBytes+500)+"END\n")

	r := readContainer(context.Background(), f, "c1")
	if len(r.Logs) != containerLogMaxBytes || !strings.HasSuffix(string(r.Logs), "END\n") {
		t.Errorf("kept %d bytes ending %q, want the last %d", len(r.Logs), r.Logs[max(0, len(r.Logs)-6):], containerLogMaxBytes)
	}
}
