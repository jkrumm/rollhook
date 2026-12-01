package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/notifier"
)

func TestNotifyAsync_DoesNotBlockAndDrainWaits(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	e := &Executor{
		queue: NewQueue(context.Background()),
		notify: func(context.Context, notifier.Config, db.Job) {
			close(started)
			<-release
		},
	}

	returned := make(chan struct{})
	go func() {
		e.notifyAsync(notifier.Config{}, db.Job{ID: "j"})
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("notifyAsync blocked the caller")
	}
	<-started

	if e.Drain(100 * time.Millisecond) {
		t.Fatal("Drain returned true while notify still in flight")
	}

	e2 := &Executor{
		queue: NewQueue(context.Background()),
		notify: func(context.Context, notifier.Config, db.Job) {
			<-release
		},
	}
	e2.notifyAsync(notifier.Config{}, db.Job{ID: "j2"})
	go func() {
		time.Sleep(100 * time.Millisecond)
		close(release)
	}()
	if !e2.Drain(5 * time.Second) {
		t.Fatal("Drain should return true once in-flight notify completes")
	}
}
