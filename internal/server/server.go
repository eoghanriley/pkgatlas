package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
)

// Server is our package registry server
type Server struct {
	address string
	router  *gin.Engine
	server  *http.Server
}

// New creates a new server instance
func New(address string, release bool) *Server {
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
		address: address,
		router:  router,
	}
}

// Start starts the HTTP server
func (s *Server) Start(ctx context.Context) error {
	s.setupRoutes()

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
func (s *Server) setupRoutes() {
	s.router.GET("/", s.handleRoot)

	s.router.GET("/health", s.handleHealth)

	s.router.GET("/ready", s.handleReady)

	v1 := s.router.Group("/v1")
	{
		v1.GET("/info", s.handleInfo)
	}
}

// Handler functions

func (s *Server) handleRoot(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"name":    "PkgAtlas",
		"version": "0.1.0",
		"message": "Universal Package Registry",
		"endpoints": gin.H{
			"health": "/health",
			"ready":  "/ready",
			"api":    "/v1",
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
			"npm":    "disabled",
			"docker": "disabled",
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

		latency := time.Since(start)
		statusCode := c.Writer.Status()
		clientIP := c.ClientIP()

		fmt.Printf("[%s] %s %s %d - %v from %s\n",
			start.Format("2006-01-02 15:04:05"),
			method,
			path,
			statusCode,
			latency,
			clientIP,
		)
	}
}
