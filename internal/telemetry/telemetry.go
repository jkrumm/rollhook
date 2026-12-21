// Package telemetry wires RollHook to OpenTelemetry: traces, metrics and logs over
// OTLP/HTTP, from one place. Without OTEL_EXPORTER_OTLP_ENDPOINT (or one of its
// per-signal forms) Setup installs nothing: the global providers stay the SDK's
// no-ops, so a spans costs a nil check and nothing leaves the process.
//
// The rest of the code only starts spans (StartSpan, EndSpan), records the four
// metrics (RecordDeploy, RecordImageLoad, AddPushBytes, ObserveQueueDepth) and logs
// through slog. It never touches a provider.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const (
	// ServiceName is the fixed service.name and the name of the instrumentation scope.
	ServiceName = "rollhook"

	// ShutdownTimeout is the longest Shutdown waits for the exporters to flush.
	ShutdownTimeout = 5 * time.Second
)

// Providers are the three SDK providers the rest of the code reaches through the
// OpenTelemetry globals. A nil field leaves that signal off.
type Providers struct {
	Traces  trace.TracerProvider
	Metrics metric.MeterProvider
	Logs    log.LoggerProvider
	// Console is where log lines still go; os.Stdout when nil.
	Console io.Writer
}

// Telemetry is what Setup started; Shutdown flushes and stops it.
type Telemetry struct {
	shutdowns []func(context.Context) error
	restore   func()
}

// Enabled reports whether any collector endpoint is configured.
func Enabled() bool {
	if strings.EqualFold(os.Getenv("OTEL_SDK_DISABLED"), "true") {
		return false
	}
	for _, key := range []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
	} {
		if os.Getenv(key) != "" {
			return true
		}
	}
	return false
}

// Setup starts the exporters the environment asks for. The exporters are the
// SDK's own and read the standard OTEL_EXPORTER_OTLP_* variables (endpoint,
// headers, protocol http/protobuf or http/json, timeout, compression); the
// resource is built here. Nothing in it connects at startup: an endpoint that is
// down costs dropped telemetry, never a slow or failed call.
func Setup(ctx context.Context) (*Telemetry, error) {
	if !Enabled() {
		return &Telemetry{}, nil
	}
	if p := os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL"); strings.HasPrefix(p, "grpc") {
		slog.Warn("OTLP over gRPC is not supported: use http/protobuf or http/json", "protocol", p)
	}

	res := Resource(os.Getenv)
	t := &Telemetry{}

	traceExp, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("telemetry: trace exporter: %w", err)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithResource(res), sdktrace.WithBatcher(retrySpans{traceExp}))
	t.shutdowns = append(t.shutdowns, tp.Shutdown)

	metricExp, err := otlpmetrichttp.New(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("telemetry: metric exporter: %w", err), t.Shutdown(ctx))
	}
	// The periodic reader exports every 60 s unless OTEL_METRIC_EXPORT_INTERVAL says otherwise.
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res), sdkmetric.WithReader(sdkmetric.NewPeriodicReader(retryMetrics{metricExp})))
	t.shutdowns = append(t.shutdowns, mp.Shutdown)

	logExp, err := otlploghttp.New(ctx)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("telemetry: log exporter: %w", err), t.Shutdown(ctx))
	}
	lp := sdklog.NewLoggerProvider(sdklog.WithResource(res), sdklog.WithProcessor(sdklog.NewBatchProcessor(retryLogs{logExp})))
	t.shutdowns = append(t.shutdowns, lp.Shutdown)

	t.restore = Use(Providers{Traces: tp, Metrics: mp, Logs: lp})
	otel.SetErrorHandler(newErrorHandler())
	return t, nil
}

// Active reports whether Setup started the exporters.
func (t *Telemetry) Active() bool { return t != nil && len(t.shutdowns) > 0 }

// Shutdown flushes what is queued and stops the exporters, within ctx. The caller
// bounds it (ShutdownTimeout); an endpoint that does not answer costs that bound
// at most.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	if t == nil {
		return nil
	}
	var errs []error
	// Providers stop in reverse of their start, so logs written while traces flush still go out.
	for i := len(t.shutdowns) - 1; i >= 0; i-- {
		errs = append(errs, t.shutdowns[i](ctx))
	}
	t.shutdowns = nil
	if t.restore != nil {
		t.restore()
		t.restore = nil
	}
	return errors.Join(errs...)
}

var (
	stateMu sync.Mutex
	// meterProvider is what the instruments were created from; nil until Use.
	instrumentsCur *instruments
)

// Use makes p the providers of the process: the OpenTelemetry globals, the
// instruments of the four metrics and the default slog logger (stdout plus the
// otelslog bridge, every record carrying its trace and span id). It returns a
// function that puts the previous state back. Setup calls it once; a test calls
// it with in-memory providers.
func Use(p Providers) (restore func()) {
	stateMu.Lock()
	defer stateMu.Unlock()

	prevTraces := otel.GetTracerProvider()
	prevMetrics := otel.GetMeterProvider()
	prevProp := otel.GetTextMapPropagator()
	prevLogger := slog.Default()
	prevInstruments := instrumentsCur

	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	if p.Traces != nil {
		otel.SetTracerProvider(p.Traces)
	}
	if p.Metrics != nil {
		otel.SetMeterProvider(p.Metrics)
		instrumentsCur = newInstruments(p.Metrics)
	}
	if p.Logs != nil {
		// Not slog.Default().Handler(): once the default is replaced, that handler writes
		// to the log package, which writes to the new default: a loop.
		console := p.Console
		if console == nil {
			console = os.Stdout
		}
		stdout := &traceHandler{Handler: slog.NewTextHandler(console, nil)}
		bridge := otelslog.NewHandler(ServiceName, otelslog.WithLoggerProvider(p.Logs))
		slog.SetDefault(slog.New(slog.NewMultiHandler(stdout, bridge)))
	}

	return func() {
		stateMu.Lock()
		defer stateMu.Unlock()
		otel.SetTracerProvider(prevTraces)
		otel.SetMeterProvider(prevMetrics)
		otel.SetTextMapPropagator(prevProp)
		instrumentsCur = prevInstruments
		slog.SetDefault(prevLogger)
	}
}

// Resource is the resource every signal carries. service.name is fixed;
// service.namespace, service.version (GIT_SHA) and deployment.environment.name
// (DEPLOY_ENVIRONMENT) are defaults; OTEL_RESOURCE_ATTRIBUTES overrides any of
// them except service.name. No host fact is added: nothing here guesses.
func Resource(getenv func(string) string) *resource.Resource {
	attrs := []attribute.KeyValue{attribute.String("service.name", ServiceName)}
	index := map[string]int{"service.name": 0}
	set := func(key, value string) {
		if value == "" {
			return
		}
		if i, ok := index[key]; ok {
			attrs[i] = attribute.String(key, value)
			return
		}
		index[key] = len(attrs)
		attrs = append(attrs, attribute.String(key, value))
	}

	set("service.namespace", ServiceName)
	set("service.version", getenv("GIT_SHA"))
	set("deployment.environment.name", getenv("DEPLOY_ENVIRONMENT"))
	for _, kv := range parseResourceAttributes(getenv("OTEL_RESOURCE_ATTRIBUTES")) {
		if kv[0] != "service.name" {
			set(kv[0], kv[1])
		}
	}
	return resource.NewSchemaless(attrs...)
}

// parseResourceAttributes parses OTEL_RESOURCE_ATTRIBUTES: comma-separated
// key=value pairs with percent-encoded values; a malformed pair is skipped.
func parseResourceAttributes(raw string) [][2]string {
	var out [][2]string
	for _, pair := range strings.Split(raw, ",") {
		key, value, ok := strings.Cut(pair, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			continue
		}
		value = strings.TrimSpace(value)
		if decoded, err := url.PathUnescape(value); err == nil {
			value = decoded
		}
		out = append(out, [2]string{key, value})
	}
	return out
}

// newErrorHandler logs an export failure to stdout once a minute, however many
// there are: an unreachable collector must not flood the log, and the failure
// must not itself go through the exporter it is about.
func newErrorHandler() otel.ErrorHandler {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	var (
		mu   sync.Mutex
		last time.Time
	)
	return otel.ErrorHandlerFunc(func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(last) < time.Minute {
			return
		}
		last = time.Now()
		logger.Warn("telemetry export failed (further failures are not logged for a minute)", "err", err)
	})
}
