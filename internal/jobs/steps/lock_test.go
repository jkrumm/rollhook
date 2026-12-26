package steps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jkrumm/rollhook/internal/composecheck"
)

// holdLock locks the lock file of stack as a process on the host would, and returns the release.
func holdLock(t *testing.T, stack composecheck.Stack) (release func()) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(stack.Dir(), lockFileName), os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return func() { _ = f.Close() }
}

// While a host process holds the lock the rollout creates no container; released, it goes on.
func TestRollout_WaitsForTheStackLock(t *testing.T) {
	fastTiming(t)
	fastLockPoll(t)
	stack := testStack(t)
	release := holdLock(t, stack)
	f := newFake("new1")

	var composed atomic.Bool
	compose := func(context.Context, string, []string, ...string) ([]byte, error) {
		composed.Store(true)
		add(f, "new1", "running")
		return nil, nil
	}
	waiting := make(chan struct{})
	logFn := func(line string) {
		if strings.Contains(line, "Waiting for the lock") {
			close(waiting)
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- rollout(context.Background(), f, compose, stack, "web", "app:v2", 2000, 0, logFn, Hooks{})
	}()

	select {
	case <-waiting:
	case err := <-done:
		t.Fatalf("rollout ended while the lock was held: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("rollout never waited for the lock")
	}
	time.Sleep(10 * lockPollInterval)
	if composed.Load() {
		t.Fatal("compose ran while the lock was held")
	}

	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("rollout: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("rollout did not go on after the release")
	}
	if !composed.Load() {
		t.Fatal("compose never ran")
	}

	// The rollout released its own hold.
	holdAgain, err := os.Open(filepath.Join(stack.Dir(), lockFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer holdAgain.Close()
	if err := syscall.Flock(int(holdAgain.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("the lock is still held after the rollout: %v", err)
	}
}

// The job deadline ends the wait, with nothing created.
func TestRollout_TheDeadlineEndsTheWaitForTheStackLock(t *testing.T) {
	fastLockPoll(t)
	stack := testStack(t)
	holdLock(t, stack)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err := rollout(ctx, newFake(), func(context.Context, string, []string, ...string) ([]byte, error) {
		t.Error("compose ran while the lock was held")
		return nil, nil
	}, stack, "web", "app:v2", 2000, 0, func(string) {}, Hooks{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}
}

func fastLockPoll(t *testing.T) {
	t.Helper()
	old := lockPollInterval
	lockPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { lockPollInterval = old })
}
