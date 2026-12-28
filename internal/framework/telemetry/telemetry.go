// Package telemetry wires the three observability pillars: slog structured
// logging, Prometheus metrics (HTTP, analytics latency, pipeline lag) and
// OpenTelemetry traces exported over OTLP when an endpoint is configured.
package telemetry

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/altamkeen/myco/internal/framework/config"
)

// NewLogger builds the process logger: human-friendly text in local, JSON
// elsewhere. Level comes from LOG_LEVEL.
func NewLogger(cfg config.TelemetryConfig, debug bool) *slog.Logger {
	var level slog.Level
	switch strings.ToLower(cfg.LogLevel) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler
	if debug {
		h = slog.NewTextHandler(os.Stdout, opts)
	} else {
		h = slog.NewJSONHandler(os.Stdout, opts)
	}
	return slog.New(h).With(slog.String("service", cfg.ServiceName))
}

// SetupTracing installs a global TracerProvider. Without OTEL_EXPORTER_OTLP_ENDPOINT
// tracing is a no-op so local dev and tests pay nothing. The returned shutdown
// function flushes pending spans at process exit.
func SetupTracing(ctx context.Context, cfg config.TelemetryConfig) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))
	if cfg.OTLPEndpoint == "" {
		otel.SetTracerProvider(noop.NewTracerProvider())
		return func(context.Context) error { return nil }, nil
	}
	opts := []otlptracehttp.Option{}
	if strings.Contains(cfg.OTLPEndpoint, "://") {
		opts = append(opts, otlptracehttp.WithEndpointURL(cfg.OTLPEndpoint))
	} else {
		opts = append(opts, otlptracehttp.WithEndpoint(cfg.OTLPEndpoint), otlptracehttp.WithInsecure())
	}
	exp, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		return nil, err
	}
	res := resource.NewSchemaless(attribute.String("service.name", cfg.ServiceName))
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
	)
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}

// Metrics owns the Prometheus registry and every application metric.
type Metrics struct {
	Registry              *prometheus.Registry
	AnalyticsQuerySeconds *prometheus.HistogramVec
	CDCLagSeconds         *prometheus.GaugeVec
	IngestDelaySeconds    *prometheus.GaugeVec
	HTTPRequests          *prometheus.CounterVec
	HTTPDuration          *prometheus.HistogramVec
	QueueJobs             *prometheus.CounterVec
}

// NewMetrics registers all collectors on a fresh registry.
func NewMetrics() *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		Registry: reg,
		AnalyticsQuerySeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "myco",
			Subsystem: "analytics",
			Name:      "query_duration_seconds",
			Help:      "Latency of analytical queries served by the columnar store (Q1..Q11).",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
		}, []string{"query"}),
		CDCLagSeconds: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "myco",
			Subsystem: "pipeline",
			Name:      "cdc_lag_seconds",
			Help:      "Seconds between the newest OLTP commit seen and its arrival in ClickHouse (Debezium).",
		}, []string{"pipeline"}),
		IngestDelaySeconds: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "myco",
			Subsystem: "clickhouse",
			Name:      "ingest_delay_seconds",
			Help:      "Age of the newest replicated row per fact table (batch ETL lag or Kafka ingest delay).",
		}, []string{"table"}),
		HTTPRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "myco",
			Name:      "http_requests_total",
			Help:      "HTTP requests by method, route pattern and status.",
		}, []string{"method", "route", "status"}),
		HTTPDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "myco",
			Name:      "http_request_duration_seconds",
			Help:      "HTTP request latency by method and route pattern.",
			Buckets:   prometheus.DefBuckets,
		}, []string{"method", "route"}),
		QueueJobs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "myco",
			Name:      "queue_jobs_total",
			Help:      "Queue jobs processed by queue and outcome (processed, failed, retried).",
		}, []string{"queue", "outcome"}),
	}
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.AnalyticsQuerySeconds,
		m.CDCLagSeconds,
		m.IngestDelaySeconds,
		m.HTTPRequests,
		m.HTTPDuration,
		m.QueueJobs,
	)
	return m
}

// Handler serves /metrics.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{})
}

// ObserveAnalytics records the duration of one analytical query.
func (m *Metrics) ObserveAnalytics(query string, d time.Duration) {
	if m == nil {
		return
	}
	m.AnalyticsQuerySeconds.WithLabelValues(query).Observe(d.Seconds())
}

// SetCDCLag publishes the current CDC lag for a pipeline.
func (m *Metrics) SetCDCLag(pipeline string, seconds float64) {
	if m == nil {
		return
	}
	m.CDCLagSeconds.WithLabelValues(pipeline).Set(seconds)
}

// SetIngestDelay publishes the current ingest delay for a table.
func (m *Metrics) SetIngestDelay(table string, seconds float64) {
	if m == nil {
		return
	}
	m.IngestDelaySeconds.WithLabelValues(table).Set(seconds)
}

// Prefix returns the chi route pattern for the request so metric cardinality
// stays bounded by the route table, never by raw paths.
func routePattern(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		if p := rc.RoutePattern(); p != "" {
			return p
		}
	}
	return "unmatched"
}

// HTTPMiddleware records request counts, latency and creates an OTel span.
func (m *Metrics) HTTPMiddleware(next http.Handler) http.Handler {
	tracer := otel.Tracer("myco/http")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := tracer.Start(ctx, r.Method+" "+r.URL.Path,
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(
				attribute.String("http.method", r.Method),
				attribute.String("http.target", r.URL.Path),
			),
		)
		defer span.End()
		rec := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(rec, r.WithContext(ctx))
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		route := routePattern(r)
		elapsed := time.Since(start)
		m.HTTPRequests.WithLabelValues(r.Method, route, statusCode(status)).Inc()
		m.HTTPDuration.WithLabelValues(r.Method, route).Observe(elapsed.Seconds())
		span.SetAttributes(attribute.Int("http.status_code", status))
		span.SetName(r.Method + " " + route)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func statusCode(n int) string {
	const digits = "0123456789"
	if n >= 100 && n < 1000 {
		return string([]byte{digits[n/100], digits[(n/10)%10], digits[n%10]})
	}
	return "000"
}
