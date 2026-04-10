package artifact_handler

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/protocols/artifact"
	"github.com/eoghanriley/pkgatlas/internal/storage"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Handler implements the generic artifact registry.
type Handler struct {
	storage       storage.Backend
	metadata      metadata.Store
	artifactStore *artifact.Store
	tracer        trace.Tracer
}

// NewHandler creates a new artifact handler.
func NewHandler(store storage.Backend, meta metadata.Store) (*Handler, error) {
	artifactStore, err := artifact.NewStore(meta.DB())
	if err != nil {
		return nil, fmt.Errorf("failed to create artifact store: %w", err)
	}

	return &Handler{
		storage:       store,
		metadata:      meta,
		artifactStore: artifactStore,
		tracer:        otel.Tracer("artifact"),
	}, nil
}

// RegisterRoutes registers all artifact routes on the router.
// Paths follow the pattern /artifacts/{name...}/{version}/{filename}
// where {name} may contain slashes.
func (h *Handler) RegisterRoutes(router *gin.Engine) {
	router.PUT("/artifacts/*path", h.upload)
	router.GET("/artifacts/*path", h.dispatch)
	router.HEAD("/artifacts/*path", h.head)
	router.DELETE("/artifacts/*path", h.delete)
}

// dispatch routes GET requests to either download or listVersions based on the path.
func (h *Handler) dispatch(c *gin.Context) {
	path := strings.TrimPrefix(c.Param("path"), "/")

	if strings.HasSuffix(path, "/versions") {
		name := strings.TrimSuffix(path, "/versions")
		c.Set("artifactName", name)
		trace.SpanFromContext(c.Request.Context()).SetName("GET /artifacts/versions")
		h.listVersions(c)
		return
	}

	name, version, filename, ok := parsePath(path)
	if !ok {
		h.sendError(c, http.StatusNotFound, "invalid artifact path")
		return
	}
	c.Set("artifactName", name)
	c.Set("artifactVersion", version)
	c.Set("artifactFilename", filename)
	trace.SpanFromContext(c.Request.Context()).SetName("GET /artifacts/download")
	h.download(c)
}

// parsePath splits a raw artifact path into name, version, and filename.
// The name may contain slashes; version and filename are always the last two segments.
//
// Example:
//
//	"myorg/mytool/1.0.0/mytool-1.0.0.tar.gz" → ("myorg/mytool", "1.0.0", "mytool-1.0.0.tar.gz")
func parsePath(path string) (name, version, filename string, ok bool) {
	parts := strings.Split(path, "/")
	if len(parts) < 3 {
		return "", "", "", false
	}
	filename = parts[len(parts)-1]
	version = parts[len(parts)-2]
	name = strings.Join(parts[:len(parts)-2], "/")
	if name == "" || version == "" || filename == "" {
		return "", "", "", false
	}
	return name, version, filename, true
}

// sendError writes a plain-text error response and records it on the active span.
func (h *Handler) sendError(c *gin.Context, status int, message string) {
	span := trace.SpanFromContext(c.Request.Context())
	if status >= 500 {
		span.SetStatus(codes.Error, message)
	}
	span.AddEvent("error", trace.WithAttributes(
		attribute.String("error.message", message),
		attribute.Int("http.status_code", status),
	))
	c.JSON(status, gin.H{"error": message})
}
