package telemetry

import (
	"context"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

// instruments are the four metrics, created once per set of providers.
type instruments struct {
	deployDuration metric.Float64Histogram
	loadDuration   metric.Float64Histogram
	pushBytes      metric.Int64Counter
	queueDepth     atomic.Pointer[func() int64]
}

func newInstruments(mp metric.MeterProvider) *instruments {
	m := mp.Meter(ServiceName)
	in := &instruments{}
	in.deployDuration, _ = m.Float64Histogram("rollhook.deploy.duration",
		metric.WithUnit("s"), metric.WithDescription("How long a deploy job ran, by service, result and failure kind"))
	in.loadDuration, _ = m.Float64Histogram("rollhook.image.load.duration",
		metric.WithUnit("s"), metric.WithDescription("How long loading a pushed image into Docker took"))
	in.pushBytes, _ = m.Int64Counter("rollhook.push.bytes",
		metric.WithUnit("By"), metric.WithDescription("Blob bytes received by the push receiver"))
	_, _ = m.Int64ObservableGauge("rollhook.queue.depth",
		metric.WithDescription("Deploy jobs waiting or running"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			if fn := in.queueDepth.Load(); fn != nil {
				o.Observe((*fn)())
			}
			return nil
		}))
	return in
}

// current returns the instruments of the installed providers, no-ops before Use.
func current() *instruments {
	stateMu.Lock()
	defer stateMu.Unlock()
	if instrumentsCur == nil {
		instrumentsCur = newInstruments(noop.NewMeterProvider())
	}
	return instrumentsCur
}

// RecordDeploy records one finished job. kind is empty on success.
func RecordDeploy(ctx context.Context, service, result, kind string, d time.Duration) {
	attrs := []attribute.KeyValue{attribute.String(AttrService, service), attribute.String(AttrResult, result)}
	if kind != "" {
		attrs = append(attrs, attribute.String(AttrFailureKind, kind))
	}
	current().deployDuration.Record(ctx, d.Seconds(), metric.WithAttributes(attrs...))
}

// RecordImageLoad records one load of a pushed image into Docker.
func RecordImageLoad(ctx context.Context, result string, d time.Duration) {
	current().loadDuration.Record(ctx, d.Seconds(), metric.WithAttributes(attribute.String(AttrResult, result)))
}

// AddPushBytes counts blob bytes the receiver took in.
func AddPushBytes(ctx context.Context, n int64) {
	if n > 0 {
		current().pushBytes.Add(ctx, n)
	}
}

// ObserveQueueDepth sets where the queue depth gauge reads from.
func ObserveQueueDepth(fn func() int64) { current().queueDepth.Store(&fn) }
