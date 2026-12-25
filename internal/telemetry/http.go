package telemetry

import (
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// Handler wraps h in a server span per request. The span continues the trace of an
// incoming traceparent header. skip names the requests that get no span (health
// probes, a blob chunk). The span carries the method and the status code, and a 5xx
// marks it failed; RollHook's metrics are the four of this package, so no request
// metrics are recorded here.
//
// Call it after Setup or Use: the propagator is captured here, the tracer is read per request.
func Handler(h http.Handler, skip func(*http.Request) bool) http.Handler {
	propagator := otel.GetTextMapPropagator()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if skip(r) {
			h.ServeHTTP(w, r)
			return
		}
		ctx := propagator.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := Tracer().Start(ctx, r.Method,
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attribute.String("http.request.method", r.Method)))
		defer span.End()

		sw := &statusWriter{ResponseWriter: w}
		h.ServeHTTP(sw, r.WithContext(ctx))

		status := sw.code()
		span.SetAttributes(attribute.Int("http.response.status_code", status))
		if status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, "")
		}
	})
}

// statusWriter keeps the status the handler wrote. It is an http.Flusher, so the SSE
// streams flush; the other writer interfaces (Hijacker, deadlines) are reached
// through Unwrap by http.ResponseController.
type statusWriter struct {
	http.ResponseWriter
	status int // 0 until a final status is written
}

// WriteHeader keeps the first final status: an informational 1xx comes before it.
func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 && (code >= 200 || code == http.StatusSwitchingProtocols) {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.implicitOK()
	return w.ResponseWriter.Write(b)
}

// Flush sends the buffered response; a writer that cannot flush takes it as a no-op.
func (w *statusWriter) Flush() {
	w.implicitOK()
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap is the writer under this one, for http.ResponseController.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// implicitOK: the first write or flush sends 200 when the handler wrote no status.
func (w *statusWriter) implicitOK() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
}

// code is the final status; a handler that wrote none gets net/http's 200.
func (w *statusWriter) code() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

// RoutePattern is a chi middleware that names the server span after the route that
// served the request ("POST /deploy", "GET /jobs/{id}"): the pattern, never the
// path, so a job id does not make a span name of its own. A handler that named the
// span itself is left alone.
func RoutePattern(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Deferred: a panic unwinds through here, and its span needs the name too.
		defer func() {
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
		}()
		next.ServeHTTP(w, r)
	})
}

// Recover is a chi middleware for a handler that panics: the panic is logged at ERROR with its stack, the server
// span fails, and the connection is cut as net/http would cut it, without its own log line at INFO.
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			p := recover()
			if p == nil {
				return
			}
			if err, ok := p.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
				slog.ErrorContext(r.Context(), "handler panic", "method", r.Method, "panic", p, "stack", string(debug.Stack()))
				trace.SpanFromContext(r.Context()).SetStatus(codes.Error, "panic")
			}
			panic(http.ErrAbortHandler)
		}()
		next.ServeHTTP(w, r)
	})
}

// isPush is a request the receiver names itself.
func isPush(r *http.Request) bool { return len(r.URL.Path) >= 3 && r.URL.Path[:3] == "/v2" }
