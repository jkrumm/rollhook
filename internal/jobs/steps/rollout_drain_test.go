package steps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

// drainFixture is a daemon with three old replicas and a compose that brings up three healthy new ones.
func drainFixture(t *testing.T) (*dockertest.Fake, composeRunner) {
	t.Helper()
	fastTiming(t)
	f := newFake("new1", "new2", "new3")
	for _, id := range []string{"old1", "old2", "old3"} {
		add(f, id, "running")
	}
	compose := func(context.Context, string, []string, ...string) ([]byte, error) {
		for _, id := range []string{"new1", "new2", "new3"} {
			add(f, id, "running")
		}
		return nil, nil
	}
	return f, compose
}

func TestDrain_StopsTheOldReplicasAtTheSameTime(t *testing.T) {
	f, compose := drainFixture(t)
	var arrived atomic.Int32
	f.OnStop = func(_ context.Context, id string) error {
		if !strings.HasPrefix(id, "old") {
			return nil
		}
		arrived.Add(1)
		// Every old replica must be inside its stop before any returns: one at a time never gets there.
		timeout := time.After(2 * time.Second)
		for arrived.Load() < 3 {
			select {
			case <-timeout:
				return errors.New("the stops ran one after the other")
			case <-time.After(time.Millisecond):
			}
		}
		return nil
	}

	if err := runRollout(t, context.Background(), f, compose); err != nil {
		t.Fatalf("rollout = %v, want success", err)
	}
	if got := len(f.Removed()); got != 3 {
		t.Errorf("removed %v, want the three old replicas", f.Removed())
	}
}

func TestDrain_AStopThatFailsFailsTheJobAndKeepsTheNewContainers(t *testing.T) {
	f, compose := drainFixture(t)
	f.OnStop = func(_ context.Context, id string) error {
		if id == "old2" {
			return errors.New("daemon refused")
		}
		return nil
	}

	err := runRollout(t, context.Background(), f, compose)
	if got := kindOfErr(err); got != db.FailureDrainFailed {
		t.Fatalf("kind = %q (%v), want drain_failed", got, err)
	}
	if !strings.Contains(err.Error(), "old2") {
		t.Errorf("error %q does not name the container that would not stop", err)
	}
	for _, id := range f.Removed() {
		if strings.HasPrefix(id, "new") {
			t.Errorf("the healthy new container %s was rolled back", id)
		}
	}
	var left []string
	for _, c := range f.Containers() {
		left = append(left, c.ID)
	}
	if want := "old2,new1,new2,new3"; strings.Join(left, ",") != want {
		t.Errorf("containers left = %v, want %s: the stuck one and the new ones", left, want)
	}
}

// A stop that hangs ends with the drain's own deadline: the job context it was started under
// plays no part, so a deadline or a shutdown that cut the job off does not skip the drain.
func TestDrain_ADeadlineEndsAStopThatHangs(t *testing.T) {
	f := dockertest.New()
	oldSlack := drainSlack
	drainSlack = 50 * time.Millisecond
	t.Cleanup(func() { drainSlack = oldSlack })
	f.SetStopTimeout("old1", 10*time.Millisecond)
	f.OnStop = func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}

	jobCtx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	err := drainOld(jobCtx, f, map[string]struct{}{"old1": {}}, func(string) {})
	if got := kindOfErr(err); got != db.FailureDrainFailed {
		t.Fatalf("drain = %v, want drain_failed", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("the drain took %s: its deadline did not end the stop", took)
	}
}

func TestLongestStopGrace(t *testing.T) {
	f := dockertest.New()
	ids := []string{"a", "b"}
	if got := longestStopGrace(context.Background(), f, ids); got != stopGraceDefault {
		t.Errorf("no grace set: %s, want the default %s", got, stopGraceDefault)
	}
	f.SetStopTimeout("b", 45*time.Second)
	if got := longestStopGrace(context.Background(), f, ids); got != 45*time.Second {
		t.Errorf("grace = %s, want 45s", got)
	}
}

// fakeCompose puts a docker-compose executable first on PATH that runs script.
func fakeCompose(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker-compose"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func shrinkCompose(t *testing.T, timeout, wait time.Duration) {
	t.Helper()
	ot, ow := composeTimeout, composeWaitDelay
	composeTimeout, composeWaitDelay = timeout, wait
	t.Cleanup(func() { composeTimeout, composeWaitDelay = ot, ow })
}

func TestRunCompose_AHungCallEndsWithSIGTERMAtItsTimeout(t *testing.T) {
	fakeCompose(t, "exec sleep 30")
	shrinkCompose(t, 100*time.Millisecond, 5*time.Second)

	start := time.Now()
	_, err := runCompose(context.Background(), t.TempDir(), nil, "up")
	if err == nil || !strings.Contains(err.Error(), "ran past") {
		t.Fatalf("err = %v, want the compose timeout", err)
	}
	if !strings.Contains(err.Error(), "terminated") {
		t.Errorf("err = %v, want compose ended by SIGTERM, not killed", err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("took %s, want about the timeout", took)
	}
}

func TestRunCompose_ACallThatIgnoresSIGTERMIsKilledAfterTheWaitDelay(t *testing.T) {
	fakeCompose(t, "trap '' TERM\nwhile true; do sleep 1; done")
	shrinkCompose(t, time.Minute, 200*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := runCompose(ctx, t.TempDir(), nil, "up")
	if err == nil {
		t.Fatal("a cancelled call reported success")
	}
	if strings.Contains(err.Error(), "ran past") {
		t.Errorf("err = %v: the job's own end is not compose's timeout", err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("took %s, want the wait delay to cut it", took)
	}
}
