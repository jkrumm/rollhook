package telemetry

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
)

// Handler wraps h in a server span per request. The span continues the trace of an
// incoming traceparent header. skip names the requests that get no span (health
// probes, a blob chunk). The request metrics of otelhttp are off: RollHook's
// metrics are the four of this package.
//
// Call it after Setup or Use: the wrapper captures the providers at that moment.
func Handler(h http.Handler, skip func(*http.Request) bool) http.Handler {
	return otelhttp.NewHandler(h, ServiceName,
		otelhttp.WithFilter(func(r *http.Request) bool { return !skip(r) }),
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string { return r.Method }),
		otelhttp.WithMeterProvider(noop.NewMeterProvider()),
	)
}

// RoutePattern is a chi middleware that names the server span after the route that
// served the request ("POST /deploy", "GET /jobs/{id}"): the pattern, never the
// path, so a job id does not make a span name of its own. A handler that named the
// span itself is left alone.
func RoutePattern(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		span := trace.SpanFromContext(r.Context())
		if !span.IsRecording() {
			return
		}
		if rc := chi.RouteContext(r.Context()); rc != nil {
			if pattern := rc.RoutePattern(); pattern != "" {
				span.SetAttributes(attribute.String("http.route", pattern))
				if !isPush(r) {
					span.SetName(r.Method + " " + pattern)
				}
			}
		}
	})
}

// isPush is a request the receiver names itself.
func isPush(r *http.Request) bool { return len(r.URL.Path) >= 3 && r.URL.Path[:3] == "/v2" }
