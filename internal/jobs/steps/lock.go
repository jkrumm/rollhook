package steps

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jkrumm/rollhook/internal/db"
)

// lockFileName is the file in a stack's compose directory that a process on the host locks
// (flock, exclusive) around its own docker compose calls. A rollout holds the same lock.
const lockFileName = ".rollhook.lock"

// lockPollInterval is how often a held lock is tried again; package var so tests can shrink it.
var lockPollInterval = 500 * time.Millisecond

// lockStack takes the exclusive flock on the lock file in dir, waiting while another process
// holds it, until ctx ends. A directory without the file has nothing to lock. RollHook only
// reads the file and never creates it. The returned function releases the lock.
func lockStack(ctx context.Context, dir string, logFn func(string)) (unlock func(), err error) {
	path := filepath.Join(dir, lockFileName)
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return func() {}, nil
	}
	if err != nil {
		return nil, fail(db.FailureComposeInvalid, fmt.Errorf("open the lock file: %w: make it readable by RollHook (user 999) or remove it", err))
	}
	// Closing the file releases the lock.
	unlock = func() { _ = f.Close() }

	for waiting := false; ; {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			if waiting {
				logFn("[rollout] Lock acquired")
			}
			return unlock, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			unlock()
			return nil, fmt.Errorf("rollout: lock %s: %w", path, err)
		}
		if !waiting {
			logFn(fmt.Sprintf("[rollout] Waiting for the lock on %s, held by another process", path))
			waiting = true
		}
		select {
		case <-ctx.Done():
			unlock()
			return nil, fmt.Errorf("rollout: waiting for the lock on %s: %w", path, ctx.Err())
		case <-time.After(lockPollInterval):
		}
	}
}
