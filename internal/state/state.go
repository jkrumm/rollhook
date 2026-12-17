package state

import "sync/atomic"

// RetryAfterSeconds is the Retry-After a client gets while the server drains for a restart:
// the new process is up within seconds.
const RetryAfterSeconds = "10"

var shuttingDown atomic.Bool

func IsShuttingDown() bool {
	return shuttingDown.Load()
}

func StartShutdown() {
	shuttingDown.Store(true)
}

// Reset clears the flag. Only a test uses it: a process that began its shutdown never resumes.
func Reset() {
	shuttingDown.Store(false)
}
