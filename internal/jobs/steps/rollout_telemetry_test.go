package steps

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"

	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/telemetry"
	"github.com/jkrumm/rollhook/internal/telemetry/telemetrytest"
)

// A rollout is scale up, one wait per new container, and drain, each a child of the
// span of the rollout step.
func TestRollout_Spans(t *testing.T) {
	fastTiming(t)
	rec := telemetrytest.Install(t)
	f := newFake("new1")
	add(f, "old1", "running")

	ctx, parent := telemetry.StartSpan(context.Background(), "rollout")
	err := runRollout(t, ctx, f, func(context.Context, string, []string, ...string) ([]byte, error) {
		add(f, "new1", "running")
		return nil, nil
	})
	parent.End()
	if err != nil {
		t.Fatal(err)
	}

	root := rec.Span(t, "rollout")
	for _, name := range []string{"scale up", "wait healthy", "drain"} {
		s := rec.Span(t, name)
		if s.Parent().SpanID() != root.SpanContext().SpanID() {
			t.Errorf("%s is not a child of the rollout span", name)
		}
		if s.Status().Code == codes.Error {
			t.Errorf("%s failed: %+v", name, s.Status())
		}
	}
	if got, _ := telemetrytest.Attr(rec.Span(t, "wait healthy").Attributes(), "container.id"); got != "new1" {
		t.Errorf("container.id = %q", got)
	}
	if got, _ := telemetrytest.Attr(rec.Span(t, "drain").Attributes(), "containers.old"); got != "1" {
		t.Errorf("containers.old = %q", got)
	}
}

func TestRollout_WaitSpanPerContainerAndKindOnFailure(t *testing.T) {
	fastTiming(t)
	rec := telemetrytest.Install(t)
	f := newFake()
	add(f, "old1", "running")
	add(f, "old2", "running")
	f.SetHealth("new1", "healthy")
	f.SetHealth("new2", "unhealthy")

	err := runRollout(t, context.Background(), f, func(context.Context, string, []string, ...string) ([]byte, error) {
		add(f, "new1", "running")
		add(f, "new2", "running")
		return nil, nil
	})
	if err == nil {
		t.Fatal("rollout succeeded with an unhealthy replica")
	}

	var waits, failed int
	for _, s := range rec.Spans() {
		switch s.Name() {
		case "wait healthy":
			waits++
			if s.Status().Code == codes.Error && s.Status().Description == string(db.FailureUnhealthy) {
				failed++
			}
		case "drain":
			t.Error("a failed rollout drained the old containers")
		}
	}
	if waits != 2 || failed != 1 {
		t.Errorf("wait spans = %d (failed with the kind: %d), want 2 and 1; spans: %v", waits, failed, rec.SpanNames())
	}
	for _, s := range rec.Spans() {
		if strings.Contains(s.Status().Description, " ") {
			t.Errorf("span %s status %q looks like an error text, want a kind", s.Name(), s.Status().Description)
		}
	}
}
