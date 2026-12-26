package jobs

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// A pull that failed in transit keeps its kind and says to deploy again; a wrong image keeps the other hint.
func TestClassify_TransientPullFailureSaysDeployAgain(t *testing.T) {
	transient := &steps.FailError{Kind: db.FailurePullFailed, Err: errors.New(`docker pull failed: Get "https://ghcr.io/v2/acme/web/blobs/sha256:ab": net/http: timeout awaiting response headers`)}
	f := classify(context.Background(), "job-1", transient)
	if f.Kind != db.FailurePullFailed {
		t.Errorf("kind = %q, want pull_failed", f.Kind)
	}
	if !strings.Contains(f.Hint, "transfer failed, deploy again") {
		t.Errorf("hint = %q, want it to say the transfer failed and to deploy again", f.Hint)
	}

	permanent := &steps.FailError{Kind: db.FailurePullFailed, Err: errors.New("docker pull failed: manifest unknown")}
	f = classify(context.Background(), "job-1", permanent)
	if f.Kind != db.FailurePullFailed || strings.Contains(f.Hint, "deploy again") || !strings.Contains(f.Hint, "image and tag exist") {
		t.Errorf("permanent pull failure: kind %q, hint %q", f.Kind, f.Hint)
	}
}
