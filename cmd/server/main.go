package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/eoghanriley/pkgatlas/internal/config"
	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/observability"
	"github.com/eoghanriley/pkgatlas/internal/server"
	"github.com/eoghanriley/pkgatlas/internal/storage"
)

func main() {
	printBanner()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("error loading config", "error", err)
		os.Exit(1)
	}
	if !cfg.Release {
		cfg.Print()
	}

	// Initialize OpenTelemetry
	ctx := context.Background()
	if cfg.Otel.Enabled {
		otelShutdown, err := observability.Setup(ctx, observability.Config{
			ServiceName:    cfg.Otel.ServiceName,
			ServiceVersion: cfg.Otel.ServiceVersion,

			TracesEnabled:  cfg.Otel.TracesEnabled,
			TracesExporter: cfg.Otel.TracesExporter,

			MetricsEnabled:  cfg.Otel.MetricsEnabled,
			MetricsExporter: cfg.Otel.MetricsExporter,

			OtlpEndpoint: cfg.Otel.OtlpEndpoint,
			OtlpInsecure: cfg.Otel.OtlpInsecure,
		})
		if err != nil {
			slog.Error("failed to setup observability", "error", err)
			os.Exit(1)
		}
		defer func() {
			if err := otelShutdown(ctx); err != nil {
				slog.Warn("error shutting down observability", "error", err)
			}
		}()

		fmt.Println("✓ OpenTelemetry initialized")
	} else {
		fmt.Println("⊘ OpenTelemetry disabled")
	}
	fmt.Println()

	// Initialize storage backend
	store, err := storage.New(cfg.Storage)
	if err != nil {
		slog.Error("failed to initialize storage", "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := store.Close(); err != nil {
			slog.Warn("error closing storage", "error", err)
		}
	}()

	// Initialize metadata store (database)
	meta, err := metadata.New(cfg.Database)
	if err != nil {
		slog.Error("failed to initialize database", "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := meta.Close(); err != nil {
			slog.Warn("error closing database", "error", err)
		}
	}()

	// Start server
	srv := server.New(cfg.Server.Address, cfg.Release, store, meta)

	// Setup graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Listen for interrupt signals
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	// Start server in goroutine
	errChan := make(chan error, 1)
	go func() {
		if err := srv.Start(ctx); err != nil {
			errChan <- err
		}
	}()

	// Wait for shutdown signal or error
	select {
	case err := <-errChan:
		slog.Error("server error", "error", err)
		os.Exit(1)

	case sig := <-sigChan:
		fmt.Printf("\n📡 Received signal: %v\n", sig)

		// Create shutdown context with timeout
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()

		// Shutdown server
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("shutdown error", "error", err)
			os.Exit(1)
		}
	}
}

func printBanner() {
	fmt.Println()
	fmt.Println("╔═══════════════════════════════════════════╗")
	fmt.Println("║            PkgAtlas Server                ║")
	fmt.Println("║      Universal Package Registry           ║")
	fmt.Println("╚═══════════════════════════════════════════╝")
	fmt.Println()
	fmt.Println("Version: 0.0.1")
	fmt.Println("Build:   development")
	fmt.Println()
}
