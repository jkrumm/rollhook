package jobs

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// A job whose Docker call never returns ends failed with kind timeout at its deadline, and the
// worker then runs the job queued behind it.
func TestRun_ADeadlineFailsAHungJobAndTheNextOneRuns(t *testing.T) {
	var calls atomic.Int32
	hung := func(ctx context.Context, _ dockerpkg.API, _ composecheck.Stack, _, _ string, _, _ int, _ func(string), _ steps.Hooks) error {
		if calls.Add(1) > 1 {
			return nil
		}
		// The compose call: it returns only when it is cancelled.
		<-ctx.Done()
		return errors.New("docker compose up --scale failed: " + ctx.Err().Error())
	}
	f := newDeployFixture(t, true, hung)
	f.e.timeout = 300 * time.Millisecond

	first, second := NewJob(deployImage), NewJob(deployImage)
	start := time.Now()
	for _, j := range []db.Job{first, second} {
		if err := f.e.Submit(context.Background(), j); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]db.Job{}
	for range 2 {
		select {
		case j := <-f.finished:
			got[j.ID] = j
		case <-time.After(10 * time.Second):
			t.Fatal("a job did not finish: the hung one still holds the worker")
		}
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("both jobs took %s, want about the deadline", took)
	}

	a := got[first.ID]
	if a.Status != db.StatusFailed || a.Failure == nil || a.Failure.Kind != db.FailureTimeout {
		t.Fatalf("hung job = %s / %+v, want failed with kind timeout", a.Status, a.Failure)
	}
	if a.Failure.Hint == "" || a.Error == nil {
		t.Errorf("hung job carries no hint or error: %+v", a)
	}
	if b := got[second.ID]; b.Status != db.StatusSuccess {
		t.Errorf("the queued job = %s / %+v, want success", b.Status, b.Failure)
	}
}
