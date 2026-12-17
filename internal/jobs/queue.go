package jobs

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrQueueFull is returned by Enqueue when the 1024-slot buffer is exhausted.
var ErrQueueFull = errors.New("queue full")

// ErrQueueDrained is returned by Enqueue after Drain has been called.
var ErrQueueDrained = errors.New("queue is shutting down")

// Queue is a buffered FIFO job runner backed by a Go channel.
// Only one job runs at a time — sequential execution is guaranteed.
// The context passed to NewQueue is forwarded to each job function, allowing
// callers to interrupt in-flight work (e.g. on SIGTERM).
type Queue struct {
	mu      sync.Mutex
	ctx     context.Context
	ch      chan func(context.Context)
	done    chan struct{} // closed when the worker has run its last job
	drained bool
}

// NewQueue creates and starts a Queue. The given context is passed to each
// job function as it is dequeued — cancelling ctx interrupts the current job.
func NewQueue(ctx context.Context) *Queue {
	q := &Queue{ctx: ctx, ch: make(chan func(context.Context), 1024), done: make(chan struct{})}
	go q.worker()
	return q
}

func (q *Queue) worker() {
	defer close(q.done)
	for fn := range q.ch {
		fn(q.ctx)
	}
}

// Enqueue adds fn to the back of the queue.
// Returns ErrQueueFull if the 1024-slot buffer is exhausted, or ErrQueueDrained after Drain.
// The non-blocking send prevents HTTP handler goroutines from hanging indefinitely.
func (q *Queue) Enqueue(fn func(context.Context)) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.drained {
		return ErrQueueDrained
	}
	select {
	case q.ch <- fn:
		return nil
	default:
		return ErrQueueFull
	}
}

// Drain stops accepting new work, waits for all queued and in-flight jobs to
// complete, and returns true if they finish within timeout. It may be called
// again after a timeout: it then waits once more, for the same jobs.
func (q *Queue) Drain(timeout time.Duration) bool {
	q.mu.Lock()
	if !q.drained {
		q.drained = true
		close(q.ch)
	}
	q.mu.Unlock()

	select {
	case <-q.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// Draining reports whether Drain has been called, so a caller can refuse work
// before it records any.
func (q *Queue) Draining() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.drained
}
