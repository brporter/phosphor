// Package observe exports aggregate relay metrics without machine or user identifiers.
package observe

import (
	"context"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/felixge/httpsnoop"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/metric"
	sdk "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

var (
	meter            = otel.Meter("phosphor")
	Handshakes, _    = meter.Int64Counter("phosphor.ssh.handshakes")
	Sessions, _      = meter.Int64UpDownCounter("phosphor.ssh.sessions")
	Duration, _      = meter.Float64Histogram("phosphor.ssh.duration", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(1, 10, 60, 300, 1800, 3600, 21600))
	Registrations, _ = meter.Int64Counter("phosphor.tunnel.registrations")
	Failures, _      = meter.Int64Counter("phosphor.tunnel.failures")
	Received, _      = meter.Int64Counter("phosphor.ssh.received", metric.WithUnit("By"))
	Sent, _          = meter.Int64Counter("phosphor.ssh.sent", metric.WithUnit("By"))
	requests, _      = meter.Int64Counter("phosphor.http.requests")
	latency, _       = meter.Float64Histogram("phosphor.http.duration", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.005, .025, .1, .25, 1, 5))
)

func Outcome(value string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("outcome", value))
}

// HTTP preserves optional interfaces including Hijacker for WebSockets.
func HTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := httpsnoop.CaptureMetrics(next, w, r)
		requests.Add(r.Context(), 1, Outcome(strconv.Itoa(m.Code/100)+"xx"))
		latency.Record(r.Context(), m.Duration.Seconds())
	})
}

func Start(tunnels func() int, pool func() (int32, int32)) (func(context.Context) error, error) {
	if os.Getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT") == "" {
		return nil, nil
	}
	exporter, err := otlpmetrichttp.New(context.Background(), otlpmetrichttp.WithTimeout(3*time.Second), otlpmetrichttp.WithRetry(otlpmetrichttp.RetryConfig{Enabled: false}))
	if err != nil {
		return nil, err
	}
	provider := sdk.NewMeterProvider(sdk.WithResource(resource.NewSchemaless(attribute.String("service.name", "phosphor"))), sdk.WithReader(sdk.NewPeriodicReader(exporter, sdk.WithInterval(15*time.Second))))
	otel.SetMeterProvider(provider)
	machines, _ := meter.Int64ObservableGauge("phosphor.machines")
	busy, _ := meter.Int64ObservableGauge("phosphor.db.acquired")
	limit, _ := meter.Int64ObservableGauge("phosphor.db.limit")
	goroutines, _ := meter.Int64ObservableGauge("phosphor.go.goroutines")
	heap, _ := meter.Int64ObservableGauge("phosphor.go.heap", metric.WithUnit("By"))
	gc, _ := meter.Int64ObservableCounter("phosphor.go.gc")
	_, err = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		a, b := pool()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		o.ObserveInt64(machines, int64(tunnels()))
		o.ObserveInt64(busy, int64(a))
		o.ObserveInt64(limit, int64(b))
		o.ObserveInt64(goroutines, int64(runtime.NumGoroutine()))
		o.ObserveInt64(heap, int64(mem.HeapAlloc))
		o.ObserveInt64(gc, int64(mem.NumGC))
		return nil
	}, machines, busy, limit, goroutines, heap, gc)
	Sessions.Add(context.Background(), 0)
	return provider.Shutdown, err
}
