package oci_handler

import (
	"fmt"
	"strings"
	"time"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/protocols/oci"
	"github.com/eoghanriley/pkgatlas/internal/storage"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Handler implements the OCI Distribution Spec
type Handler struct {
	storage  storage.Backend
	metadata metadata.Store
	ociStore *oci.Store
	uploads  map[string]*UploadSession // TODO: Move to Valkey
	tracer   trace.Tracer
}

// UploadSession tracks an in-progress blob upload
type UploadSession struct {
	UUID      string
	ImageName string
	StartedAt time.Time
	Location  string
	Size      int64
}

// NewHandler creates a new OCI handler
func NewHandler(store storage.Backend, meta metadata.Store) (*Handler, error) {
	// Create OCI-specific store
	ociStore, err := oci.NewStore(meta.DB())
	if err != nil {
		return nil, fmt.Errorf("failed to create OCI store: %w", err)
	}

	return &Handler{
		storage:  store,
		metadata: meta,
		ociStore: ociStore,
		uploads:  make(map[string]*UploadSession),
		tracer:   otel.Tracer("pkgatlas/oci"),
	}, nil
}

// RegisterRoutes registers all OCI routes
func (h *Handler) RegisterRoutes(router *gin.Engine) {
	v2 := router.Group("/v2")
	{
		// Base - check if this is a valid OCI registry
		v2.GET("", h.checkAPI)
		v2.GET("/", h.checkAPI)

		// Manifests
		v2.GET("/:name/manifests/:reference", h.getManifest)
		v2.HEAD("/:name/manifests/:reference", h.headManifest)
		v2.PUT("/:name/manifests/:reference", h.putManifest)
		v2.DELETE("/:name/manifests/:reference", h.deleteManifest)

		// Blobs (layers)
		v2.GET("/:name/blobs/:digest", h.getBlob)
		v2.HEAD("/:name/blobs/:digest", h.headBlob)
		v2.DELETE("/:name/blobs/:digest", h.deleteBlob)

		// Blob uploads
		v2.POST("/:name/blobs/uploads/", h.startUpload)
		v2.GET("/:name/blobs/uploads/:uuid", h.getUploadStatus)
		v2.PATCH("/:name/blobs/uploads/:uuid", h.uploadChunk)
		v2.PUT("/:name/blobs/uploads/:uuid", h.completeUpload)
		v2.DELETE("/:name/blobs/uploads/:uuid", h.cancelUpload)

		// Tags
		v2.GET("/:name/tags/list", h.listTags)
	}
}

// checkAPI returns 200 to indicate this is an OCI registry
func (h *Handler) checkAPI(c *gin.Context) {
	_, span := h.tracer.Start(c.Request.Context(), "checkAPI")
	defer span.End()

	c.Header("Docker-Distribution-API-Version", "registry/2.0")
	c.JSON(200, gin.H{})
}

// Helper functions

// sendError writes an OCI-spec error response and records the error on the active span.
func (h *Handler) sendError(c *gin.Context, status int, code, message string) {
	span := trace.SpanFromContext(c.Request.Context())
	span.SetStatus(codes.Error, message)
	span.AddEvent("error",
		trace.WithAttributes(
			attribute.String("error.code", code),
			attribute.String("error.message", message),
			attribute.Int("http.status_code", status),
		),
	)

	c.JSON(status, gin.H{
		"errors": []gin.H{
			{
				"code":    code,
				"message": message,
			},
		},
	})
}

func isDigest(ref string) bool {
	return strings.HasPrefix(ref, "sha256:")
}
