package state

import "testing"

func TestShutdownFlag(t *testing.T) {
	t.Cleanup(Reset)
	if IsShuttingDown() {
		t.Fatal("a fresh process is shutting down")
	}
	StartShutdown()
	if !IsShuttingDown() {
		t.Error("StartShutdown did not set the flag")
	}
	Reset()
	if IsShuttingDown() {
		t.Error("Reset did not clear the flag")
	}
}
