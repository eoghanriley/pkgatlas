package config

import (
	"fmt"
	"os"
	"strconv"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/observability"
	"github.com/eoghanriley/pkgatlas/internal/storage"
	"github.com/joho/godotenv"
)

// Config holds all application configuration
type Config struct {
	Server   Server
	Otel     observability.Config
	Release  bool
	Storage  storage.Config
	Database metadata.Config
}

// Server configuration
type Server struct {
	Address string // Host:Port to listen on
}

// Load loads configuration from a .env file if present, then environment variables
func Load() (*Config, error) {
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to load .env file: %w", err)
	}
	cfg := &Config{
		Server: Server{
			Address: getEnv("SERVER_ADDRESS", ":8080"),
		},
		Otel: observability.Config{
			Enabled:        getEnvBool("OTEL_ENABLED", false),
			ServiceName:    getEnv("OTEL_SERVICE_NAME", "pkgatlas"),
			ServiceVersion: getEnv("OTEL_SERVICE_VERSION", "0.0.1"),

			TracesEnabled:  getEnvBool("OTEL_TRACES_ENABLED", false),
			TracesExporter: getEnv("OTEL_TRACES_EXPORTER", ""),

			MetricsEnabled:  getEnvBool("OTEL_METRICS_ENABLED", false),
			MetricsExporter: getEnv("OTEL_METRICS_EXPORTER", ""),

			OtlpEndpoint: getEnv("OTEL_OTLP_ENDPOINT", "localhost:4317"),
			OtlpInsecure: getEnvBool("OTEL_OTLP_INSECURE", false),
		},
		Release: getEnvBool("RELEASE_MODE", false),
		Storage: storage.Config{
			Type:       getEnv("STORAGE_TYPE", "local"),
			LocalPath:  getEnv("STORAGE_LOCAL_PATH", "./data/storage"),
			S3Bucket:   getEnv("STORAGE_S3_BUCKET", ""),
			S3Region:   getEnv("STORAGE_S3_REGION", "us-east-1"),
			S3Endpoint: getEnv("STORAGE_S3_ENDPOINT", ""),
			GCSBucket:  getEnv("STORAGE_GCS_BUCKET", ""),
		},
		Database: metadata.Config{
			Host:     getEnv("DB_HOST", "localhost"),
			Port:     getEnvInt("DB_PORT", 5432),
			User:     getEnv("DB_USER", "pkgatlas"),
			Password: getEnv("DB_PASSWORD", "pkgatlas"),
			DBName:   getEnv("DB_NAME", "pkgatlas"),
			SSLMode:  getEnv("DB_SSLMODE", "disable"),
			LogLevel: getEnv("DB_LOG_LEVEL", "warn"),
		},
	}

	return cfg, nil
}

// getEnv gets an environment variable or returns a default value
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// getEnvInt gets an integer environment variable or returns a default value
func getEnvInt(key string, defaultValue int) int {
	if value := os.Getenv(key); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return defaultValue
		}
		return parsed
	}
	return defaultValue
}

// getEnvBool gets a boolean environment variable or returns a default value
func getEnvBool(key string, defaultValue bool) bool {
	if value := os.Getenv(key); value != "" {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return defaultValue
		}
		return parsed
	}
	return defaultValue
}

// Print prints the current configuration (for debugging)
func (c *Config) Print() {
	fmt.Println("Configuration:")
	fmt.Printf("  Server:\n")
	fmt.Printf("    Address: %s\n", c.Server.Address)
	fmt.Printf("  OpenTelemetry:\n")
	fmt.Printf("    Enabled: %v\n", c.Otel.Enabled)
	fmt.Printf("    Service: %s (%s)\n", c.Otel.ServiceName, c.Otel.ServiceVersion)
	if c.Otel.Enabled {
		fmt.Printf("    Traces: %v (exporter: %s)\n", c.Otel.TracesEnabled, c.Otel.TracesExporter)
		fmt.Printf("    Metrics: %v (exporter: %s)\n", c.Otel.MetricsEnabled, c.Otel.MetricsExporter)
		if c.Otel.TracesExporter == "otlp" {
			fmt.Printf("    OTLP Endpoint: %s (insecure: %v)\n", c.Otel.OtlpEndpoint, c.Otel.OtlpInsecure)
		}
	}
	fmt.Printf("  Release: %v\n", c.Release)
	fmt.Println()
}
