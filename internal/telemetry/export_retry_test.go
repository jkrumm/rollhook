package telemetry

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"syscall"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestRetryStale_SendsAgainAfterATransportFailure(t *testing.T) {
	transport := []error{
		io.EOF,
		io.ErrUnexpectedEOF,
		net.ErrClosed,
		syscall.ECONNRESET,
		syscall.EPIPE,
		errors.New("http: server closed idle connection"),
	}
	for _, cause := range transport {
		calls := 0
		err := retryStale(context.Background(), func() error {
			calls++
			if calls == 1 {
				return &url.Error{Op: "Post", URL: "http://collector.invalid/v1/metrics", Err: cause}
			}
			return nil
		})
		if err != nil || calls != 2 {
			t.Errorf("%v: got err=%v after %d calls, want nil after 2", cause, err, calls)
		}
	}
}

func TestRetryStale_LeavesOtherFailuresAlone(t *testing.T) {
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	cases := []struct {
		name string
		ctx  context.Context
		err  error
	}{
		{"a rejected export", ctx, errors.New("failed to send metrics: 400 Bad Request")},
		{"a timed out export", ctx, &url.Error{Op: "Post", URL: "http://collector.invalid", Err: context.DeadlineExceeded}},
		{"a cancelled export", cancelled, &url.Error{Op: "Post", URL: "http://collector.invalid", Err: net.ErrClosed}},
	}
	for _, tc := range cases {
		calls := 0
		err := retryStale(tc.ctx, func() error { calls++; return tc.err })
		if !errors.Is(err, tc.err) || calls != 1 {
			t.Errorf("%s: got err=%v after %d calls, want the error after 1", tc.name, err, calls)
		}
	}
}

// closingCollector answers each request with an empty 200 and then closes the
// connection, so an export that reuses a pooled connection meets a closed one.
func closingCollector(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			_ = conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Without the retry the SDK's metric exporter fails about one export in fifteen
// against this collector; the 50 exports per signal make a regression certain to
// show. The SDK's own retry is off so that the test measures this layer alone: its
// backoff would otherwise stall a reset by seconds.
const exportsPerSignal = 50

func TestExporters_SurviveACollectorThatClosesEachConnection(t *testing.T) {
	ctx := context.Background()
	noSDKRetry := otlpmetrichttp.RetryConfig{Enabled: false}

	t.Run("metrics", func(t *testing.T) {
		exp, err := otlpmetrichttp.New(ctx,
			otlpmetrichttp.WithEndpointURL(closingCollector(t)+"/v1/metrics"),
			otlpmetrichttp.WithRetry(noSDKRetry))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = exp.Shutdown(ctx) })
		rm := &metricdata.ResourceMetrics{Resource: resource.Empty(), ScopeMetrics: []metricdata.ScopeMetrics{{Metrics: []metricdata.Metrics{{
			Name: "rollhook.test",
			Data: metricdata.Sum[int64]{Temporality: metricdata.CumulativeTemporality, IsMonotonic: true, DataPoints: []metricdata.DataPoint[int64]{{Value: 1, Time: time.Now(), StartTime: time.Now()}}},
		}}}}}
		exporter := retryMetrics{exp}
		for i := range exportsPerSignal {
			if err := exporter.Export(ctx, rm); err != nil {
				t.Fatalf("export %d: %v", i+1, err)
			}
		}
	})

	t.Run("traces", func(t *testing.T) {
		exp, err := otlptracehttp.New(ctx,
			otlptracehttp.WithEndpointURL(closingCollector(t)+"/v1/traces"),
			otlptracehttp.WithRetry(otlptracehttp.RetryConfig{Enabled: false}))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = exp.Shutdown(ctx) })
		spans := tracetest.SpanStubs{{Name: "rollhook.test"}}.Snapshots()
		exporter := retrySpans{exp}
		for i := range exportsPerSignal {
			if err := exporter.ExportSpans(ctx, spans); err != nil {
				t.Fatalf("export %d: %v", i+1, err)
			}
		}
	})

	t.Run("logs", func(t *testing.T) {
		exp, err := otlploghttp.New(ctx,
			otlploghttp.WithEndpointURL(closingCollector(t)+"/v1/logs"),
			otlploghttp.WithRetry(otlploghttp.RetryConfig{Enabled: false}))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = exp.Shutdown(ctx) })
		var rec sdklog.Record
		rec.SetTimestamp(time.Now())
		rec.SetBody(attribute.StringValue("rollhook test"))
		records := []sdklog.Record{rec}
		exporter := retryLogs{exp}
		for i := range exportsPerSignal {
			if err := exporter.Export(ctx, records); err != nil {
				t.Fatalf("export %d: %v", i+1, err)
			}
		}
	})
}
