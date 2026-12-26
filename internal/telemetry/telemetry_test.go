package telemetry_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/jkrumm/rollhook/internal/telemetry"
	"github.com/jkrumm/rollhook/internal/telemetry/telemetrytest"
)

func resourceOf(t *testing.T, env map[string]string) map[string]string {
	t.Helper()
	for _, k := range []string{"GIT_SHA", "OTEL_RESOURCE_ATTRIBUTES", "OTEL_SERVICE_NAME"} {
		t.Setenv(k, env[k])
	}
	res := telemetry.Resource(t.Context())
	out := map[string]string{}
	for _, kv := range res.Attributes() {
		out[string(kv.Key)] = kv.Value.String()
	}
	return out
}

func TestResource(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want map[string]string
	}{
		{"defaults", nil, map[string]string{"service.name": "rollhook", "service.namespace": "rollhook"}},
		{"version", map[string]string{"GIT_SHA": "abc1234"}, map[string]string{
			"service.name": "rollhook", "service.namespace": "rollhook", "service.version": "abc1234",
		}},
		{"resource attributes override a default but never service.name", map[string]string{
			"GIT_SHA": "abc1234", "OTEL_RESOURCE_ATTRIBUTES": "service.name=other,service.version=v9,team=infra",
		}, map[string]string{"service.name": "rollhook", "service.namespace": "rollhook", "service.version": "v9", "team": "infra"}},
		{"values are percent-decoded and malformed pairs skipped", map[string]string{
			"OTEL_RESOURCE_ATTRIBUTES": "region=eu%2Dwest, broken ,=novalue,zone=a",
		}, map[string]string{"service.name": "rollhook", "service.namespace": "rollhook", "region": "eu-west", "zone": "a"}},
		{"OTEL_SERVICE_NAME does not rename the service", map[string]string{"OTEL_SERVICE_NAME": "other"},
			map[string]string{"service.name": "rollhook", "service.namespace": "rollhook"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resourceOf(t, tc.env)
			if len(got) != len(tc.want) {
				t.Errorf("attributes = %v, want %v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q (all: %v)", k, got[k], v, got)
				}
			}
		})
	}
}

func TestResource_InventsNoHostFacts(t *testing.T) {
	for k := range resourceOf(t, nil) {
		if strings.HasPrefix(k, "host.") || strings.HasPrefix(k, "os.") || strings.HasPrefix(k, "process.") {
			t.Errorf("resource carries %s: host facts are never invented", k)
		}
	}
}

func TestSetup_WithoutEndpointInstallsNothing(t *testing.T) {
	for _, k := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"} {
		t.Setenv(k, "")
	}
	tele, err := telemetry.Setup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tele.Active() {
		t.Error("Setup started exporters without an endpoint")
	}
	if _, isSDK := otel.GetTracerProvider().(*sdktrace.TracerProvider); isSDK {
		t.Error("the global tracer provider is an SDK provider: nothing may be installed without an endpoint")
	}
	if err := tele.Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown of an inactive Telemetry: %v", err)
	}
}

func TestSetup_OTelSDKDisabledWins(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://collector.invalid:4318")
	t.Setenv("OTEL_SDK_DISABLED", "true")
	if telemetry.Enabled() {
		t.Error("OTEL_SDK_DISABLED=true must switch telemetry off")
	}
}

// An endpoint that accepts the connection and never answers costs dropped telemetry,
// not time: the spans end at once and Shutdown returns within the bound it is given.
func TestSetup_HangingCollectorNeverBlocks(t *testing.T) {
	release := make(chan struct{})
	collector := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(collector.Close)
	t.Cleanup(func() { close(release) })
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)

	tele, err := telemetry.Setup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !tele.Active() {
		t.Fatal("Setup did not start the exporters")
	}

	began := time.Now()
	for range 50 {
		_, span := telemetry.StartSpan(context.Background(), "work")
		span.End()
	}
	if d := time.Since(began); d > time.Second {
		t.Errorf("50 spans took %s against a collector that never answers", d)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	began = time.Now()
	_ = tele.Shutdown(ctx)
	if d := time.Since(began); d > 2*time.Second {
		t.Errorf("Shutdown took %s with a 300ms bound", d)
	}
}

func TestHandler_ContinuesTheIncomingTrace(t *testing.T) {
	rec := telemetrytest.Install(t)
	r := chi.NewRouter()
	r.Use(telemetry.RoutePattern)
	var inner string
	r.Get("/jobs/{id}", func(w http.ResponseWriter, req *http.Request) {
		inner = telemetry.TraceID(req.Context())
	})
	srv := httptest.NewServer(telemetry.Handler(r, func(*http.Request) bool { return false }))
	t.Cleanup(srv.Close)

	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/jobs/4711", nil)
	req.Header.Set("traceparent", "00-"+traceID+"-00f067aa0ba902b7-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	span := rec.Span(t, "GET /jobs/{id}")
	if got := span.SpanContext().TraceID().String(); got != traceID {
		t.Errorf("trace id = %s, want the incoming %s", got, traceID)
	}
	if got := span.Parent().SpanID().String(); got != "00f067aa0ba902b7" {
		t.Errorf("parent span = %s, want the caller's", got)
	}
	if inner != traceID {
		t.Errorf("the handler saw trace %q, want %s", inner, traceID)
	}
	if v, _ := telemetrytest.Attr(span.Attributes(), "http.route"); v != "/jobs/{id}" {
		t.Errorf("http.route = %q", v)
	}
}

func TestHandler_SkipsFilteredRequests(t *testing.T) {
	rec := telemetrytest.Install(t)
	r := chi.NewRouter()
	r.Get("/health", func(http.ResponseWriter, *http.Request) {})
	r.Get("/other", func(http.ResponseWriter, *http.Request) {})
	srv := httptest.NewServer(telemetry.Handler(r, func(req *http.Request) bool { return req.URL.Path == "/health" }))
	t.Cleanup(srv.Close)

	for _, p := range []string{"/health", "/other"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+p, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if names := rec.SpanNames(); len(names) != 1 {
		t.Errorf("spans = %v, want only the one for /other", names)
	}
}

// Nothing of a request that can carry a secret reaches an exported attribute: not the
// Authorization header, not a query string, not a cookie.
func TestHandler_RecordsNoSecret(t *testing.T) {
	rec := telemetrytest.Install(t)
	r := chi.NewRouter()
	r.Use(telemetry.RoutePattern)
	r.Post("/deploy", func(http.ResponseWriter, *http.Request) {})
	srv := httptest.NewServer(telemetry.Handler(r, func(*http.Request) bool { return false }))
	t.Cleanup(srv.Close)

	const secret = "s3cr3t-token-value"
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/deploy?token="+secret+"&async=true", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Cookie", "rh_token="+secret)
	req.Header.Set("X-Api-Key", secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	spans := rec.Spans()
	if len(spans) == 0 {
		t.Fatal("no span recorded")
	}
	for _, s := range spans {
		for _, kv := range s.Attributes() {
			if strings.Contains(kv.Value.String(), secret) || strings.Contains(string(kv.Key), "authorization") {
				t.Errorf("span %q exports %s=%s", s.Name(), kv.Key, kv.Value.String())
			}
		}
		for _, ev := range s.Events() {
			for _, kv := range ev.Attributes {
				if strings.Contains(kv.Value.String(), secret) {
					t.Errorf("an event of %q exports %s=%s", s.Name(), kv.Key, kv.Value.String())
				}
			}
		}
	}
}

// A log line stays on the console and carries the trace and span id of its context;
// the same record reaches the log provider.
func TestLogs_ConsoleKeepsTheLineAndCarriesTheTrace(t *testing.T) {
	rec := telemetrytest.Install(t)
	ctx, span := telemetry.StartSpan(context.Background(), "work")
	slog.InfoContext(ctx, "hello", "k", "v")
	span.End()
	slog.Info("outside any span")

	lines := strings.Split(strings.TrimSpace(rec.Console()), "\n")
	if len(lines) != 2 {
		t.Fatalf("console = %q, want two lines", rec.Console())
	}
	sc := span.SpanContext()
	for _, want := range []string{"hello", "k=v", "trace_id=" + sc.TraceID().String(), "span_id=" + sc.SpanID().String()} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("console line %q lacks %q", lines[0], want)
		}
	}
	if strings.Contains(lines[1], "trace_id") {
		t.Errorf("a line outside a span carries a trace id: %q", lines[1])
	}
	if len(rec.Logs()) != 2 || rec.Logs()[0].TraceID() != sc.TraceID() || rec.Logs()[0].SpanID() != sc.SpanID() {
		t.Errorf("log provider records = %d, the first must carry the span's ids", len(rec.Logs()))
	}
}

type kindedErr struct{}

func (kindedErr) Error() string       { return "secret detail that must stay out of the trace" }
func (kindedErr) FailureKind() string { return "unhealthy" }

func TestEndSpan_StatusCarriesTheKindNotTheText(t *testing.T) {
	rec := telemetrytest.Install(t)
	_, a := telemetry.StartSpan(context.Background(), "a")
	telemetry.EndSpan(a, kindedErr{})
	_, b := telemetry.StartSpan(context.Background(), "b")
	telemetry.EndSpan(b, context.Canceled)
	_, c := telemetry.StartSpan(context.Background(), "c", attribute.String("k", "v"))
	telemetry.EndSpan(c, nil)

	sa, sb, sc := rec.Span(t, "a"), rec.Span(t, "b"), rec.Span(t, "c")
	if sa.Status().Code != codes.Error || sa.Status().Description != "unhealthy" {
		t.Errorf("a status = %+v", sa.Status())
	}
	if v, _ := telemetrytest.Attr(sa.Attributes(), telemetry.AttrFailureKind); v != "unhealthy" {
		t.Errorf("a failure.kind = %q", v)
	}
	if sb.Status().Code != codes.Error || sb.Status().Description != "error" {
		t.Errorf("b status = %+v", sb.Status())
	}
	if sc.Status().Code != codes.Unset {
		t.Errorf("c status = %+v, want unset", sc.Status())
	}
}
