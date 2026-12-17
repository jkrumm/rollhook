package server

import (
	"testing"
	"time"
)

// compose.yml's stop_grace_period is 3m; Docker SIGKILLs a process that runs past it,
// and a kill in the middle of a rollout leaves two generations of containers running.
func TestShutdownFitsTheGracePeriod(t *testing.T) {
	const gracePeriod = 3 * time.Minute
	total := shutdownProxyWait + shutdownDrain + shutdownCancelWait + shutdownHTTP + shutdownTelemetry
	if total >= gracePeriod {
		t.Errorf("shutdown takes up to %s, the grace period is %s", total, gracePeriod)
	}
}
