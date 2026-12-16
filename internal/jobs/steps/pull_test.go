package steps

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRetryTransientPull(t *testing.T) {
	transient := errors.New(`docker pull failed: Get "https://reg.example.com/v2/app/blobs/sha256:ab": net/http: timeout awaiting response headers`)
	permanent := errors.New("docker pull failed: manifest unknown")
	delays := []time.Duration{time.Millisecond, time.Millisecond}

	tests := []struct {
		name      string
		results   []error
		wantCalls int
		wantErr   error
	}{
		{"success", []error{nil}, 1, nil},
		{"transient then success", []error{transient, nil}, 2, nil},
		{"transient until exhausted", []error{transient, transient, transient}, 3, transient},
		{"permanent", []error{permanent}, 1, permanent},
		{"transient then permanent", []error{transient, permanent}, 2, permanent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			err := retryTransientPull(context.Background(), delays, func(string) {}, func() error {
				calls++
				return tt.results[calls-1]
			})
			if !errors.Is(err, tt.wantErr) || calls != tt.wantCalls {
				t.Fatalf("got err=%v calls=%d, want err=%v calls=%d", err, calls, tt.wantErr, tt.wantCalls)
			}
		})
	}
}

func TestRetryTransientPull_CancelledContextStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	transient := errors.New("unexpected EOF")

	calls := 0
	err := retryTransientPull(ctx, []time.Duration{time.Hour}, func(string) {}, func() error {
		calls++
		return transient
	})
	if !errors.Is(err, transient) || calls != 1 {
		t.Fatalf("got err=%v calls=%d, want the pull error after 1 call", err, calls)
	}
}
