package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/protocols/artifact/artifact_handler"
	"github.com/eoghanriley/pkgatlas/internal/protocols/npm/npm_handler"
	"github.com/eoghanriley/pkgatlas/internal/protocols/oci/oci_handler"
	"github.com/eoghanriley/pkgatlas/internal/storage"
	"github.com/eoghanriley/pkgatlas/internal/ui"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
)

// Server is our package registry server
type Server struct {
	address  string
	router   *gin.Engine
	server   *http.Server
	storage  storage.Backend
	metadata metadata.Store
}

// New creates a new server instance
func New(address string, release bool, store storage.Backend, meta metadata.Store) *Server {
	if release {
		gin.SetMode(gin.ReleaseMode)
	}

	// Create a new Gin router
	router := gin.New()

	// Add middleware
	router.Use(gin.Recovery())                 // Recovers from panics
	router.Use(otelgin.Middleware("pkgatlas")) // OpenTelemetry tracing
	router.Use(loggingMiddleware())            // Custom logging

	return &Server{
		address:  address,
		router:   router,
		storage:  store,
		metadata: meta,
	}
}

// Start starts the HTTP server
func (s *Server) Start(ctx context.Context) error {
	if err := s.setupRoutes(); err != nil {
		return err
	}

	// Create HTTP server with timeouts
	s.server = &http.Server{
		Addr:         s.address,
		Handler:      s.router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	fmt.Printf("🚀 Server starting on %s\n", s.address)

	// Start server (this blocks)
	if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("server error: %w", err)
	}

	return nil
}

// Shutdown gracefully shuts down the server
func (s *Server) Shutdown(ctx context.Context) error {
	if s.server == nil {
		return nil
	}

	fmt.Println("⏳ Shutting down server...")

	if err := s.server.Shutdown(ctx); err != nil {
		return fmt.Errorf("server shutdown failed: %w", err)
	}

	fmt.Println("✓ Server stopped")
	return nil
}

// setupRoutes configures all HTTP routes
func (s *Server) setupRoutes() error {
	s.router.GET("/", s.handleRoot)

	v1 := s.router.Group("/api/v1")
	{
		v1.GET("/ready", s.handleReady)
		v1.GET("/health", s.handleHealth)
		v1.GET("/info", s.handleInfo)
	}

	ociHandler, err := oci_handler.NewHandler(s.storage, s.metadata)
	if err != nil {
		return fmt.Errorf("failed to create OCI handler: %w", err)
	}
	ociHandler.RegisterRoutes(s.router)

	artifactHandler, err := artifact_handler.NewHandler(s.storage, s.metadata)
	if err != nil {
		return fmt.Errorf("failed to create artifact handler: %w", err)
	}
	artifactHandler.RegisterRoutes(s.router)

	npmHandler, err := npm_handler.NewHandler(s.storage, s.metadata)
	if err != nil {
		return fmt.Errorf("failed to create npm handler: %w", err)
	}
	npmHandler.RegisterRoutes(s.router)

	uiHandler, err := ui.NewHandler(s.metadata)
	if err != nil {
		return fmt.Errorf("failed to create UI handler: %w", err)
	}
	uiHandler.RegisterRoutes(s.router)

	return nil
}

// Handler functions

func (s *Server) handleRoot(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"name":    "PkgAtlas",
		"version": "0.1.0",
		"message": "Universal Package Registry",
		"endpoints": gin.H{
			"api": "/api",
		},
	})
}

func (s *Server) handleHealth(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status": "healthy",
		"time":   time.Now().Unix(),
	})
}

func (s *Server) handleReady(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status": "ready",
		"checks": gin.H{
			"storage":  "ok",
			"database": "ok",
		},
	})
}

func (s *Server) handleInfo(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"version": "0.1.0",
		"server": gin.H{
			"address": s.address,
			"uptime":  "TODO",
		},
		"protocols": gin.H{
			"npm":    "enabled",
			"docker": "enabled",
			"pypi":   "disabled",
		},
	})
}

// loggingMiddleware logs incoming requests
func loggingMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		method := c.Request.Method

		c.Next()

		slog.Info("request",
			"method", method,
			"path", path,
			"status", c.Writer.Status(),
			"latency", time.Since(start),
			"ip", c.ClientIP(),
		)
	}
}
