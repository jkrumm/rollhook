package steps

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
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

func TestPull_OwnHostImageIsNeverPulled(t *testing.T) {
	t.Setenv("ROLLHOOK_URL", "https://rollhook.example.com")
	ref := "rollhook.example.com/app:v1"

	t.Run("present", func(t *testing.T) {
		f := dockertest.New()
		f.AddImage(dockerpkg.Image{ID: "sha256:aaa", RepoTags: []string{ref}})
		f.PullErr = errors.New("a pull must not happen")
		var logs []string
		if err := Pull(context.Background(), f, ref, func(l string) { logs = append(logs, l) }); err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if got, want := strings.Join(logs, "|"), "[image] "+ref+" is on this host"; got != want {
			t.Errorf("logs = %q, want %q", got, want)
		}
	})

	t.Run("missing", func(t *testing.T) {
		f := dockertest.New()
		f.PullBody = `{"status":"Status: Downloaded"}`
		err := Pull(context.Background(), f, ref, func(string) {})
		want := "image " + ref + " is not on this host; push it first"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})
}

func TestPull_OtherRegistryIsPulled(t *testing.T) {
	t.Setenv("ROLLHOOK_URL", "https://rollhook.example.com")
	f := dockertest.New()
	f.PullBody = `{"status":"Status: Downloaded newer image for ghcr.io/org/app:v1"}` + "\n"
	var logs []string
	if err := Pull(context.Background(), f, "ghcr.io/org/app:v1", func(l string) { logs = append(logs, l) }); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if len(logs) != 2 || !strings.HasPrefix(logs[0], "[pull] Pulling") {
		t.Errorf("logs = %v", logs)
	}
}
