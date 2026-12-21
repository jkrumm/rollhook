package telemetry

import (
	"context"
	"errors"
	"net"
	"net/url"

	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// A collector closes a keep-alive connection it has been idle on. The next export
// that reuses that connection fails before any response: "EOF", "use of closed
// network connection", "connection reset by peer", "broken pipe" or "server closed
// idle connection", and the batch is dropped. The HTTP transport replays a request
// on a dead connection only when the request is replayable, and an OTLP export is
// a POST, so the SDK never retries it. The transport drops the failed connection,
// so one more send dials a fresh one.
//
// The three exporters share the SDK's transport, so all three are wrapped.

// retryStale runs send and, when it fails in the transport, runs it once more. A
// cancelled context is not retried.
func retryStale(ctx context.Context, send func() error) error {
	err := send()
	if err == nil || ctx.Err() != nil || !transportFailure(err) {
		return err
	}
	return send()
}

// transportFailure reports whether err is a failure of the request's connection
// rather than of the collector's answer: the HTTP client wraps every transport
// error in a *url.Error, and a status code never is one. A timeout is not retried:
// the export already had its time.
func transportFailure(err error) bool {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return false
	}
	var netErr net.Error
	timedOut := errors.As(err, &netErr) && netErr.Timeout()
	return !timedOut
}

// retryMetrics is a metric exporter that sends a stale-connection failure again.
type retryMetrics struct{ sdkmetric.Exporter }

func (e retryMetrics) Export(ctx context.Context, rm *metricdata.ResourceMetrics) error {
	return retryStale(ctx, func() error { return e.Exporter.Export(ctx, rm) })
}

// retrySpans is a span exporter that sends a stale-connection failure again.
type retrySpans struct{ sdktrace.SpanExporter }

func (e retrySpans) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	return retryStale(ctx, func() error { return e.SpanExporter.ExportSpans(ctx, spans) })
}

// retryLogs is a log exporter that sends a stale-connection failure again.
type retryLogs struct{ sdklog.Exporter }

func (e retryLogs) Export(ctx context.Context, records []sdklog.Record) error {
	return retryStale(ctx, func() error { return e.Exporter.Export(ctx, records) })
}
