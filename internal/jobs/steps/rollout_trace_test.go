package steps

import (
	"context"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/jkrumm/rollhook/internal/docker/dockertest"
	"github.com/jkrumm/rollhook/internal/telemetry"
	"github.com/jkrumm/rollhook/internal/telemetry/telemetrytest"
)

// traceDaemon records the trace each stop and remove call arrives in.
type traceDaemon struct {
	*dockertest.Fake
	mu     sync.Mutex
	traces []trace.TraceID
}

func (d *traceDaemon) record(ctx context.Context) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.traces = append(d.traces, trace.SpanContextFromContext(ctx).TraceID())
}

func (d *traceDaemon) StopContainer(ctx context.Context, id string) error {
	d.record(ctx)
	return d.Fake.StopContainer(ctx, id)
}

func (d *traceDaemon) RemoveContainer(ctx context.Context, id string) error {
	d.record(ctx)
	return d.Fake.RemoveContainer(ctx, id)
}

// The drain outlives a cancelled job, and still belongs to the deploy's trace.
func TestDrain_KeepsTheDeploysTraceWithoutItsCancellation(t *testing.T) {
	telemetrytest.Install(t)
	f := newFake()
	add(f, "old1", "running")
	d := &traceDaemon{Fake: f}
	ctx, span := telemetry.StartSpan(context.Background(), "deploy")
	ctx, cancel := context.WithCancel(ctx)
	cancel()

	if err := DrainOld(ctx, d, []string{"old1"}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	span.End()
	if len(d.traces) != 2 {
		t.Fatalf("calls = %d, want the stop and the remove", len(d.traces))
	}
	for _, got := range d.traces {
		if got != span.SpanContext().TraceID() {
			t.Errorf("trace = %s, want the deploy's %s", got, span.SpanContext().TraceID())
		}
	}
}
