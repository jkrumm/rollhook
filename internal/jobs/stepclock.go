package jobs

import (
	"log/slog"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
)

// stepClock times the steps of one job: a step ends where the next one is entered.
// Only the job's own goroutine uses it.
type stepClock struct {
	done  []db.JobStep
	name  string // the running step, empty when none is timed
	since time.Time
}

func (c *stepClock) enter(name string) {
	now := time.Now()
	c.end(now)
	c.name, c.since = name, now
}

// end closes the running step, if there is one. What runs after it is not timed.
func (c *stepClock) end(at time.Time) {
	if c.name != "" {
		c.done = append(c.done, db.JobStep{Name: c.name, MS: at.Sub(c.since).Milliseconds()})
		c.name = ""
	}
}

// saveSteps ends the clock and stores what it timed. It runs before the job's outcome is
// stored, so a reader that sees the job finished sees its steps.
func (e *Executor) saveSteps(jobID string, clock *stepClock) {
	clock.end(time.Now())
	if err := e.store.UpdateSteps(jobID, clock.done); err != nil {
		slog.Warn("persist steps failed", "job", jobID, "err", err)
	}
}
