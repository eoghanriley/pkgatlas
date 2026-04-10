package observability

import (
	"context"
	"fmt"
	"io"
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutmetric"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Config holds observability configuration
type Config struct {
	Enabled        bool
	ServiceName    string
	ServiceVersion string

	// Traces
	TracesEnabled  bool
	TracesExporter string // "stdout", "otlp"

	// Metrics
	MetricsEnabled  bool
	MetricsExporter string // "stdout", "otlp"

	OtlpEndpoint string // For Jaeger/Tempo
	OtlpInsecure bool   // Use insecure connection (for local dev)
}

// Setup initializes OpenTelemetry with the given configuration
func Setup(ctx context.Context, cfg Config) (shutdown func(context.Context) error, err error) {
	// Set defaults
	if cfg.ServiceName == "" {
		cfg.ServiceName = "pkgatlas"
	}
	if cfg.ServiceVersion == "" {
		cfg.ServiceVersion = "0.0.1"
	}
	if cfg.TracesExporter == "" {
		cfg.TracesExporter = "stdout"
	}
	if cfg.MetricsExporter == "" {
		cfg.MetricsExporter = "none"
	}
	if cfg.OtlpEndpoint == "" {
		cfg.OtlpEndpoint = "localhost:4317"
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

	var tracerProvider *trace.TracerProvider
	var meterProvider *metric.MeterProvider

	// Setup tracing if enabled
	if cfg.TracesEnabled {
		switch cfg.TracesExporter {
		case "stdout":
			tracerProvider, err = setupStdoutTracing(ctx, res)
		case "otlp":
			tracerProvider, err = setupOtlpTracing(ctx, res, cfg.OtlpEndpoint, cfg.OtlpInsecure)
		case "otlp-http":
			tracerProvider, err = setupOtlpHttpTracing(ctx, res, cfg.OtlpEndpoint, cfg.OtlpInsecure)
		default:
			return nil, fmt.Errorf("unsupported traces exporter: %s", cfg.TracesExporter)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to setup tracing: %w", err)
		}
		otel.SetTracerProvider(tracerProvider)
	}

	// Setup metrics if enabled
	if cfg.MetricsEnabled {
		switch cfg.MetricsExporter {
		case "stdout":
			meterProvider, err = setupStdoutMetrics(ctx, res)
		case "otlp":
			meterProvider, err = setupOtlpMetrics(ctx, res, cfg.OtlpEndpoint, cfg.OtlpInsecure)
		default:
			return nil, fmt.Errorf("unsupported metrics exporter: %s", cfg.MetricsExporter)
		}
		if err != nil {
			if tracerProvider != nil {
				if shutdownErr := tracerProvider.Shutdown(ctx); shutdownErr != nil {
					err = fmt.Errorf("failed to shutdown tracer provider: %w", shutdownErr)
				}
			}
			return nil, fmt.Errorf("failed to setup metrics: %w", err)
		}
		otel.SetMeterProvider(meterProvider)
	}

	// Return cleanup function
	shutdown = func(ctx context.Context) error {
		var err error
		if cfg.TracesEnabled {
			if shutdownErr := tracerProvider.Shutdown(ctx); shutdownErr != nil {
				err = shutdownErr
			}
		}
		if cfg.MetricsEnabled {
			if shutdownErr := meterProvider.Shutdown(ctx); shutdownErr != nil {
				err = shutdownErr
			}
		}
		return err
	}

	return shutdown, nil
}

// setupStdoutTracing creates a trace provider with stdout exporter
func setupStdoutTracing(ctx context.Context, res *resource.Resource) (*trace.TracerProvider, error) {
	exporter, err := stdouttrace.New(
		stdouttrace.WithWriter(os.Stdout),
		stdouttrace.WithPrettyPrint(),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create stdout trace exporter: %w", err)
	}

	tp := trace.NewTracerProvider(
		trace.WithBatcher(exporter),
		trace.WithResource(res),
		trace.WithSampler(trace.AlwaysSample()),
	)

	return tp, nil
}

// setupStdoutMetrics creates a meter provider with stdout exporter
func setupStdoutMetrics(ctx context.Context, res *resource.Resource) (*metric.MeterProvider, error) {
	exporter, err := stdoutmetric.New(
		stdoutmetric.WithWriter(io.Discard), // Discard metrics output for now (too noisy)
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create metric exporter: %w", err)
	}

	mp := metric.NewMeterProvider(
		metric.WithReader(metric.NewPeriodicReader(exporter)),
		metric.WithResource(res),
	)

	return mp, nil
}

// setupOtlpTracing creates a trace provider with OTLP exporter (for Jaeger/Tempo)
func setupOtlpTracing(ctx context.Context, res *resource.Resource, endpoint string, isInsecure bool) (*trace.TracerProvider, error) {
	var opts []otlptracegrpc.Option
	opts = append(opts, otlptracegrpc.WithEndpoint(endpoint))

	if isInsecure {
		opts = append(opts,
			otlptracegrpc.WithDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())),
		)
	}

	exporter, err := otlptracegrpc.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create OTLP trace exporter: %w", err)
	}

	tp := trace.NewTracerProvider(
		trace.WithBatcher(exporter),
		trace.WithResource(res),
		trace.WithSampler(trace.AlwaysSample()),
	)

	return tp, nil
}

// setupOtlpHttpTracing creates a trace provider with OTLP HTTP exporter (port 4318)
func setupOtlpHttpTracing(ctx context.Context, res *resource.Resource, endpoint string, isInsecure bool) (*trace.TracerProvider, error) {
	opts := []otlptracehttp.Option{
		otlptracehttp.WithEndpoint(endpoint),
	}

	if isInsecure {
		opts = append(opts, otlptracehttp.WithInsecure())
	}

	exporter, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create OTLP HTTP trace exporter: %w", err)
	}

	tp := trace.NewTracerProvider(
		trace.WithBatcher(exporter),
		trace.WithResource(res),
		trace.WithSampler(trace.AlwaysSample()),
	)

	return tp, nil
}

func setupOtlpMetrics(ctx context.Context, res *resource.Resource, endpoint string, isInsecure bool) (*metric.MeterProvider, error) {
	var opts []otlpmetricgrpc.Option
	opts = append(opts, otlpmetricgrpc.WithEndpoint(endpoint))

	if isInsecure {
		opts = append(opts,
			otlpmetricgrpc.WithDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())),
		)
	}

	exporter, err := otlpmetricgrpc.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create OTLP metrics exporter: %w", err)
	}

	mp := metric.NewMeterProvider(
		metric.WithReader(metric.NewPeriodicReader(exporter)),
		metric.WithResource(res),
	)

	return mp, nil
}
