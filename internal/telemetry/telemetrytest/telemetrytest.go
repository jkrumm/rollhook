// Package telemetrytest installs in-memory OpenTelemetry providers for a test and
// gives the test the spans, log records and metrics they collected.
package telemetrytest

import (
	"bytes"
	"context"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/jkrumm/rollhook/internal/telemetry"
)

// Recorder holds what the installed providers collected.
type Recorder struct {
	console lockedBuffer
	spans   *tracetest.SpanRecorder
	reader  *sdkmetric.ManualReader
	records *logRecorder
}

// Install makes in-memory providers the globals for the test and puts the previous
// state back when it ends. Tests that use it must not run in parallel.
func Install(t testing.TB) *Recorder {
	t.Helper()
	r := &Recorder{spans: tracetest.NewSpanRecorder(), reader: sdkmetric.NewManualReader(), records: &logRecorder{}}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(r.spans))
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(r.reader))
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(r.records))
	restore := telemetry.Use(telemetry.Providers{Traces: tp, Metrics: mp, Logs: lp, Console: &r.console})
	t.Cleanup(func() {
		restore()
		_ = tp.Shutdown(context.Background())
		_ = mp.Shutdown(context.Background())
		_ = lp.Shutdown(context.Background())
	})
	return r
}

// Spans are the ended spans, in the order they ended.
func (r *Recorder) Spans() []sdktrace.ReadOnlySpan { return r.spans.Ended() }

// Span returns the ended span of that name, and fails the test when there is not exactly one.
func (r *Recorder) Span(t testing.TB, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	var found []sdktrace.ReadOnlySpan
	for _, s := range r.Spans() {
		if s.Name() == name {
			found = append(found, s)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want one span %q, got %d (spans: %v)", name, len(found), r.SpanNames())
	}
	return found[0]
}

// SpanNames are the names of the ended spans.
func (r *Recorder) SpanNames() []string {
	var names []string
	for _, s := range r.Spans() {
		names = append(names, s.Name())
	}
	return names
}

// Console is what was written to the console (stdout) so far.
func (r *Recorder) Console() string { return r.console.String() }

// Logs are the log records the otelslog bridge delivered.
func (r *Recorder) Logs() []sdklog.Record {
	r.records.mu.Lock()
	defer r.records.mu.Unlock()
	return append([]sdklog.Record(nil), r.records.records...)
}

// Metrics collects the metrics now.
func (r *Recorder) Metrics(t testing.TB) []metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var out []metricdata.Metrics
	for _, sm := range rm.ScopeMetrics {
		out = append(out, sm.Metrics...)
	}
	return out
}

// Attr returns the value of the attribute of that key as a string, and whether it is there.
func Attr(set []attribute.KeyValue, key string) (string, bool) {
	for _, kv := range set {
		if string(kv.Key) == key {
			return kv.Value.String(), true
		}
	}
	return "", false
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type logRecorder struct {
	mu      sync.Mutex
	records []sdklog.Record
}

func (l *logRecorder) OnEmit(_ context.Context, rec *sdklog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, rec.Clone())
	return nil
}
func (l *logRecorder) Enabled(context.Context, sdklog.EnabledParameters) bool { return true }
func (l *logRecorder) Shutdown(context.Context) error                         { return nil }
func (l *logRecorder) ForceFlush(context.Context) error                       { return nil }
