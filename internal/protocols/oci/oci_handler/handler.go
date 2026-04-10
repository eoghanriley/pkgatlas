package oci_handler

import (
	"fmt"
	"net/http"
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
		tracer:   otel.Tracer("oci"),
	}, nil
}

// RegisterRoutes registers all OCI routes.
// A single wildcard route captures every path under /v2/ so that image names
// may contain slashes (e.g. "arm32v7/redis").  The dispatcher parses the raw
// path and calls the appropriate handler.
func (h *Handler) RegisterRoutes(router *gin.Engine) {
	v2 := router.Group("/v2")
	v2.GET("", h.checkAPI)
	v2.Any("/*path", h.dispatch)
}

// dispatch parses the path captured by /*path and delegates to the correct handler.
func (h *Handler) dispatch(c *gin.Context) {
	path := strings.TrimPrefix(c.Param("path"), "/")

	// /v2/ with nothing after it
	if path == "" {
		h.checkAPI(c)
		return
	}

	name, op, param, ok := parsePath(path)
	if !ok || name == "" {
		h.sendError(c, 404, "NAME_UNKNOWN", "invalid path")
		return
	}

	c.Set("imageName", name)
	c.Set("imageParam", param)

	method := c.Request.Method

	// Rename the span so Jaeger shows the operation rather than the wildcard route.
	trace.SpanFromContext(c.Request.Context()).SetName(method + " /v2/" + op)

	switch op {
	case "manifests":
		switch method {
		case http.MethodGet:
			h.getManifest(c)
		case http.MethodHead:
			h.headManifest(c)
		case http.MethodPut:
			h.putManifest(c)
		case http.MethodDelete:
			h.deleteManifest(c)
		default:
			c.Status(http.StatusMethodNotAllowed)
		}
	case "blobs":
		switch method {
		case http.MethodGet:
			h.getBlob(c)
		case http.MethodHead:
			h.headBlob(c)
		case http.MethodDelete:
			h.deleteBlob(c)
		default:
			c.Status(http.StatusMethodNotAllowed)
		}
	case "uploads":
		switch method {
		case http.MethodPost:
			h.startUpload(c)
		case http.MethodGet:
			h.getUploadStatus(c)
		case http.MethodPatch:
			h.uploadChunk(c)
		case http.MethodPut:
			h.completeUpload(c)
		case http.MethodDelete:
			h.cancelUpload(c)
		default:
			c.Status(http.StatusMethodNotAllowed)
		}
	case "tags":
		if method == http.MethodGet {
			h.listTags(c)
		} else {
			c.Status(http.StatusMethodNotAllowed)
		}
	default:
		h.sendError(c, 404, "NAME_UNKNOWN", "invalid path")
	}
}

// parsePath splits a raw path (after /v2/) into the image name, operation, and
// operation parameter.  The OCI spec reserves "manifests", "blobs", and "tags"
// as path components that cannot appear inside an image name, so finding the
// first occurrence is unambiguous.
//
// Examples:
//
//	"myorg/arm32v7/redis/manifests/latest" → ("myorg/arm32v7/redis", "manifests", "latest")
//	"myorg/redis/blobs/sha256:abc"         → ("myorg/redis",          "blobs",     "sha256:abc")
//	"myorg/redis/blobs/uploads/uuid"       → ("myorg/redis",          "uploads",   "uuid")
//	"myorg/redis/tags/list"                → ("myorg/redis",          "tags",      "")
func parsePath(path string) (name, op, param string, ok bool) {
	// tags/list is a fixed suffix — check it first.
	const tagsSuffix = "/tags/list"
	if strings.HasSuffix(path, tagsSuffix) {
		return path[:len(path)-len(tagsSuffix)], "tags", "", true
	}

	// uploads — must be checked before /blobs/ to avoid the prefix matching /blobs/uploads as a blob digest.
	const uploadsOp = "/blobs/uploads"
	if idx := strings.Index(path, uploadsOp); idx != -1 {
		rest := strings.TrimPrefix(path[idx+len(uploadsOp):], "/")
		return path[:idx], "uploads", rest, true
	}

	// manifests
	const manifestsOp = "/manifests/"
	if idx := strings.Index(path, manifestsOp); idx != -1 {
		return path[:idx], "manifests", path[idx+len(manifestsOp):], true
	}

	// blobs
	const blobsOp = "/blobs/"
	if idx := strings.Index(path, blobsOp); idx != -1 {
		return path[:idx], "blobs", path[idx+len(blobsOp):], true
	}

	return "", "", "", false
}

// checkAPI returns 200 to indicate this is an OCI registry
func (h *Handler) checkAPI(c *gin.Context) {
	_, span := h.tracer.Start(c.Request.Context(), "oci.check_api")
	defer span.End()

	c.Header("Docker-Distribution-API-Version", "registry/2.0")
	c.JSON(200, gin.H{})
}

// Helper functions

// sendError writes an OCI-spec error response and records the error on the active span.
func (h *Handler) sendError(c *gin.Context, status int, code, message string) {
	span := trace.SpanFromContext(c.Request.Context())
	if status >= 500 {
		span.SetStatus(codes.Error, message)
	}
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
