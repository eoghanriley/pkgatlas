package npm_handler

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/protocols/npm"
	"github.com/eoghanriley/pkgatlas/internal/storage"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Handler implements the npm registry protocol.
type Handler struct {
	storage  storage.Backend
	metadata metadata.Store
	npmStore *npm.Store
	tracer   trace.Tracer
}

// NewHandler creates a new npm handler.
func NewHandler(store storage.Backend, meta metadata.Store) (*Handler, error) {
	npmStore, err := npm.NewStore(meta.DB())
	if err != nil {
		return nil, fmt.Errorf("failed to create npm store: %w", err)
	}

	return &Handler{
		storage:  store,
		metadata: meta,
		npmStore: npmStore,
		tracer:   otel.Tracer("npm"),
	}, nil
}

// RegisterRoutes registers all npm registry routes under /npm/:org.
// Each org gets an isolated registry namespace, e.g. /npm/acme/*.
func (h *Handler) RegisterRoutes(router *gin.Engine) {
	router.GET("/npm/:org/*path", h.dispatchGet)
	router.PUT("/npm/:org/*path", h.dispatchPut)
	router.DELETE("/npm/:org/*path", h.dispatchDelete)
}

// dispatchGet routes GET /npm/:org/* requests.
func (h *Handler) dispatchGet(c *gin.Context) {
	org := c.Param("org")
	path := strings.TrimPrefix(c.Param("path"), "/")
	c.Set("npmOrg", org)

	// Dist-tags: -/package/:name/dist-tags[/:tag]
	if strings.HasPrefix(path, "-/package/") {
		rest := strings.TrimPrefix(path, "-/package/")
		name, tag := splitDistTagPath(rest)
		c.Set("npmPackageName", name)
		if tag == "" {
			trace.SpanFromContext(c.Request.Context()).SetName("GET /npm/dist-tags")
			h.listDistTags(c)
		} else {
			c.Set("npmTag", tag)
			trace.SpanFromContext(c.Request.Context()).SetName("GET /npm/dist-tag")
			h.getDistTag(c)
		}
		return
	}

	// Tarball download: :name/-/:filename
	if idx := strings.Index(path, "/-/"); idx != -1 {
		c.Set("npmPackageName", path[:idx])
		c.Set("npmFilename", path[idx+3:])
		trace.SpanFromContext(c.Request.Context()).SetName("GET /npm/tarball")
		h.downloadTarball(c)
		return
	}

	// Package or version info
	name, version := splitNameVersion(path)
	c.Set("npmPackageName", name)
	if version != "" {
		c.Set("npmVersion", version)
		trace.SpanFromContext(c.Request.Context()).SetName("GET /npm/version")
		h.fetchVersion(c)
	} else {
		trace.SpanFromContext(c.Request.Context()).SetName("GET /npm/package")
		h.fetchPackage(c)
	}
}

// dispatchPut routes PUT /npm/:org/* requests.
func (h *Handler) dispatchPut(c *gin.Context) {
	org := c.Param("org")
	path := strings.TrimPrefix(c.Param("path"), "/")
	c.Set("npmOrg", org)

	// Dist-tag: -/package/:name/dist-tags/:tag
	if strings.HasPrefix(path, "-/package/") {
		rest := strings.TrimPrefix(path, "-/package/")
		name, tag := splitDistTagPath(rest)
		if tag == "" {
			h.sendError(c, http.StatusBadRequest, "INVALID_PATH", "tag name required")
			return
		}
		c.Set("npmPackageName", name)
		c.Set("npmTag", tag)
		trace.SpanFromContext(c.Request.Context()).SetName("PUT /npm/dist-tag")
		h.setDistTag(c)
		return
	}

	// Publish: /:name
	name, _ := splitNameVersion(path)
	c.Set("npmPackageName", name)
	trace.SpanFromContext(c.Request.Context()).SetName("PUT /npm/publish")
	h.publish(c)
}

// dispatchDelete routes DELETE /npm/:org/* requests.
func (h *Handler) dispatchDelete(c *gin.Context) {
	org := c.Param("org")
	path := strings.TrimPrefix(c.Param("path"), "/")
	c.Set("npmOrg", org)

	if strings.HasPrefix(path, "-/package/") {
		rest := strings.TrimPrefix(path, "-/package/")
		name, tag := splitDistTagPath(rest)
		if tag == "" {
			h.sendError(c, http.StatusBadRequest, "INVALID_PATH", "tag name required")
			return
		}
		c.Set("npmPackageName", name)
		c.Set("npmTag", tag)
		trace.SpanFromContext(c.Request.Context()).SetName("DELETE /npm/dist-tag")
		h.deleteDistTag(c)
		return
	}

	h.sendError(c, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
}

// pkgName builds the compound package name stored in the DB: "{org}/{npmName}".
// Examples: "acme/@clerk/nextjs", "acme/lodash"
func pkgName(org, npmName string) string {
	return org + "/" + npmName
}

// splitNameVersion splits an npm path into package name and optional version.
// Handles scoped packages like @scope/name[/version].
func splitNameVersion(path string) (name, version string) {
	parts := strings.Split(path, "/")
	if strings.HasPrefix(parts[0], "@") && len(parts) >= 2 {
		name = parts[0] + "/" + parts[1]
		if len(parts) == 3 {
			return name, parts[2]
		}
		return name, ""
	}
	if len(parts) >= 2 {
		return parts[0], parts[1]
	}
	return parts[0], ""
}

// splitDistTagPath splits "pkg-name/dist-tags[/tag]" into name and tag.
// Handles scoped packages like @scope/pkg-name/dist-tags[/tag].
func splitDistTagPath(rest string) (name, tag string) {
	const sep = "/dist-tags"
	idx := strings.LastIndex(rest, sep)
	if idx == -1 {
		return rest, ""
	}
	return rest[:idx], strings.TrimPrefix(rest[idx+len(sep):], "/")
}

// sendError writes an npm-compatible error response and records it on the active span.
func (h *Handler) sendError(c *gin.Context, status int, code, message string) {
	span := trace.SpanFromContext(c.Request.Context())
	if status >= 500 {
		span.SetStatus(codes.Error, message)
	}
	span.AddEvent("error", trace.WithAttributes(
		attribute.Int("http.status_code", status),
		attribute.String("error.code", code),
		attribute.String("error.message", message),
	))
	c.JSON(status, gin.H{"error": message})
}
