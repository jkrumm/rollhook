package jobs

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

func stepNames(steps []db.JobStep) []string {
	names := make([]string, len(steps))
	for i, s := range steps {
		names[i] = s.Name
	}
	return names
}

func sumMS(steps []db.JobStep) (total int64) {
	for _, s := range steps {
		total += s.MS
	}
	return total
}

// storedSteps reads the job back: the notified job carries no steps.
func storedSteps(t *testing.T, f *deployFixture, id string) []db.JobStep {
	t.Helper()
	job, err := f.store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return job.Steps
}

func TestSteps_AGoodDeployTimesEveryStepAndNotThePrune(t *testing.T) {
	f, c := deployCrash(t, startNew("healthy"), func(*dockertest.Fake) error {
		time.Sleep(200 * time.Millisecond)
		return nil
	})
	// The stopped old container leaves the image removal for after the rollout.
	var rolledOut time.Time
	c.cli.OnRemove = func(string) error { rolledOut = time.Now(); return nil }

	job, _ := f.submit(t)
	want := []string{db.StepQueue, db.StepCheck, db.StepImage, db.StepStart, db.StepHealth, db.StepDrain}
	timed := storedSteps(t, f, job.ID)
	if got := stepNames(timed); job.Status != db.StatusSuccess || !slices.Equal(got, want) {
		t.Fatalf("job %s, steps = %v, want success with %v", job.Status, got, want)
	}
	if drain := timed[5].MS; drain < 200 {
		t.Errorf("drain = %d ms, want at least the 200 ms it took", drain)
	}
	whole := rolledOut.Sub(job.CreatedAt).Milliseconds()
	if diff := sumMS(timed) - whole; diff < -2000 || diff > 2000 {
		t.Errorf("steps sum to %d ms, queued to rolled out was %d ms", sumMS(timed), whole)
	}
}

func TestSteps_AFailedDeployEndsWithTheStepItFailedIn(t *testing.T) {
	f, c := deployCrash(t, startNew("unhealthy"), func(*dockertest.Fake) error { return nil })
	c.cli.OnRemove = func(string) error {
		time.Sleep(300 * time.Millisecond) // the rollback is no part of the healthcheck
		return errors.New("removal refused")
	}

	job, _ := f.submit(t)
	want := []string{db.StepQueue, db.StepCheck, db.StepImage, db.StepStart, db.StepHealth}
	timed := storedSteps(t, f, job.ID)
	if got := stepNames(timed); job.Status != db.StatusFailed || !slices.Equal(got, want) {
		t.Fatalf("job %s, steps = %v, want failed with %v", job.Status, got, want)
	}
	if health := timed[4].MS; health >= 300 {
		t.Errorf("health = %d ms, want the rollback left out", health)
	}
}
