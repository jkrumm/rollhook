package telemetry

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Attribute keys of the spans and metrics RollHook records.
const (
	AttrFailureKind = "failure.kind"
	AttrService     = "service"
	AttrResult      = "result"
)

// Kinded is implemented by an error that knows its failure kind (steps.FailError).
type Kinded interface{ FailureKind() string }

// Tracer is the tracer of RollHook's spans.
func Tracer() trace.Tracer { return otel.GetTracerProvider().Tracer(ServiceName) }

// StartSpan starts a child of the span in ctx (a root when there is none).
func StartSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	return Tracer().Start(ctx, name, trace.WithAttributes(attrs...))
}

// StartDetached starts a span as a child of parent while ctx supplies the lifetime:
// a job runs long after the request that queued it has answered, but belongs to
// that request's trace.
func StartDetached(ctx context.Context, parent trace.SpanContext, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if parent.IsValid() {
		ctx = trace.ContextWithSpanContext(ctx, parent)
	}
	return StartSpan(ctx, name, attrs...)
}

// EndSpan ends span; a non-nil err marks it failed with the kind err reports (a
// Kinded error), or just as failed.
func EndSpan(span trace.Span, err error) {
	if err == nil {
		span.End()
		return
	}
	var k Kinded
	if errors.As(err, &k) {
		EndSpanKind(span, k.FailureKind())
		return
	}
	EndSpanKind(span, "")
}

// EndSpanKind ends span as failed. The status description is the failure kind (or
// "error"), never an error text: that text can name hosts, paths or output that
// does not belong in a trace.
func EndSpanKind(span trace.Span, kind string) {
	if kind != "" {
		span.SetAttributes(attribute.String(AttrFailureKind, kind))
	} else {
		kind = "error"
	}
	span.SetStatus(codes.Error, kind)
	span.End()
}

// NameSpan renames the span in ctx, for a handler that knows better than the router.
func NameSpan(ctx context.Context, name string) { trace.SpanFromContext(ctx).SetName(name) }

// TraceID is the trace id of the span in ctx, empty when there is none.
func TraceID(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		return sc.TraceID().String()
	}
	return ""
}
