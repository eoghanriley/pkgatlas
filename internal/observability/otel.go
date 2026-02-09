package observability

import (
	"context"
	"fmt"
	"io"
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutmetric"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.39.0"
)

// Config holds observability configuration
type Config struct {
	ServiceName    string
	ServiceVersion string
	TraceOutput    io.Writer // Where to write traces (stdout, file, etc.)
	MetricOutput   io.Writer // Where to write metrics
}

// Setup initializes OpenTelemetry with the given configuration
func Setup(ctx context.Context, cfg Config) (shutdown func(context.Context) error, err error) {
	// Set defaults
	if cfg.ServiceName == "" {
		cfg.ServiceName = "pkgatlas"
	}
	if cfg.ServiceVersion == "" {
		cfg.ServiceVersion = "0.1.0"
	}
	if cfg.TraceOutput == nil {
		cfg.TraceOutput = os.Stdout
	}
	if cfg.MetricOutput == nil {
		cfg.MetricOutput = os.Stdout
	}

	// Create resource (describes this service)
	res, err := resource.Merge(
		resource.Default(),
		resource.NewWithAttributes(
			semconv.SchemaURL,
			semconv.ServiceName(cfg.ServiceName),
			semconv.ServiceVersion(cfg.ServiceVersion),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create resource: %w", err)
	}

	// Setup tracing
	tracerProvider, err := setupTracing(ctx, res, cfg.TraceOutput)
	if err != nil {
		return nil, fmt.Errorf("failed to setup tracing: %w", err)
	}
	otel.SetTracerProvider(tracerProvider)

	// Setup metrics
	meterProvider, err := setupMetrics(ctx, res, cfg.MetricOutput)
	if err != nil {
		tracerProvider.Shutdown(ctx) // Clean up tracer
		return nil, fmt.Errorf("failed to setup metrics: %w", err)
	}
	otel.SetMeterProvider(meterProvider)

	// Return cleanup function
	shutdown = func(ctx context.Context) error {
		var err error
		if shutdownErr := tracerProvider.Shutdown(ctx); shutdownErr != nil {
			err = shutdownErr
		}
		if shutdownErr := meterProvider.Shutdown(ctx); shutdownErr != nil {
			if err == nil {
				err = shutdownErr
			}
		}
		return err
	}

	return shutdown, nil
}

// setupTracing creates and configures the trace provider
func setupTracing(ctx context.Context, res *resource.Resource, output io.Writer) (*trace.TracerProvider, error) {
	// Create stdout exporter for traces
	exporter, err := stdouttrace.New(
		stdouttrace.WithWriter(output),
		stdouttrace.WithPrettyPrint(),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create trace exporter: %w", err)
	}

	// Create trace provider
	tp := trace.NewTracerProvider(
		trace.WithBatcher(exporter),
		trace.WithResource(res),
		trace.WithSampler(trace.AlwaysSample()), // Sample all traces (for dev)
	)

	return tp, nil
}

// setupMetrics creates and configures the meter provider
func setupMetrics(ctx context.Context, res *resource.Resource, output io.Writer) (*metric.MeterProvider, error) {
	// Create stdout exporter for metrics
	exporter, err := stdoutmetric.New(
		stdoutmetric.WithWriter(output),
		stdoutmetric.WithPrettyPrint(),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create metric exporter: %w", err)
	}

	// Create meter provider
	mp := metric.NewMeterProvider(
		metric.WithReader(metric.NewPeriodicReader(exporter)),
		metric.WithResource(res),
	)

	return mp, nil
}
