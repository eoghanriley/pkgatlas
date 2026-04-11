package npm_handler

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/eoghanriley/pkgatlas/internal/protocols/npm"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// listDistTags handles GET /npm/:org/-/package/:name/dist-tags.
func (h *Handler) listDistTags(c *gin.Context) {
	org := c.GetString("npmOrg")
	npmName := c.GetString("npmPackageName")
	fullPkgName := pkgName(org, npmName)

	ctx, span := h.tracer.Start(c.Request.Context(), "npm.list_dist_tags_handler")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "npm"),
		attribute.String("npm.org", org),
		attribute.String("package.name", npmName),
	)

	pkg, err := h.metadata.GetPackage(ctx, "npm", fullPkgName)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", fullPkgName)))
		h.sendError(c, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("package not found: %s", npmName))
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	tags, err := h.npmStore.ListDistTags(ctx, pkg.ID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list dist-tags")
		return
	}

	result := make(map[string]string, len(tags))
	for _, dt := range tags {
		result[dt.Tag] = dt.Version
	}

	span.SetAttributes(attribute.Int("dist_tags.count", len(tags)))
	c.JSON(http.StatusOK, result)
}

// getDistTag handles GET /npm/:org/-/package/:name/dist-tags/:tag.
func (h *Handler) getDistTag(c *gin.Context) {
	org := c.GetString("npmOrg")
	npmName := c.GetString("npmPackageName")
	tag := c.GetString("npmTag")
	fullPkgName := pkgName(org, npmName)

	ctx, span := h.tracer.Start(c.Request.Context(), "npm.get_dist_tag_handler")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "npm"),
		attribute.String("npm.org", org),
		attribute.String("package.name", npmName),
		attribute.String("npm.tag", tag),
	)

	pkg, err := h.metadata.GetPackage(ctx, "npm", fullPkgName)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", fullPkgName)))
		h.sendError(c, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("package not found: %s", npmName))
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	dt, err := h.npmStore.GetDistTag(ctx, pkg.ID, tag)
	if err != nil {
		span.AddEvent("dist_tag_not_found", trace.WithAttributes(attribute.String("npm.tag", tag)))
		h.sendError(c, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("dist-tag not found: %s", tag))
		return
	}

	span.SetAttributes(attribute.String("npm.version", dt.Version))
	c.JSON(http.StatusOK, gin.H{tag: dt.Version})
}

// setDistTag handles PUT /npm/:org/-/package/:name/dist-tags/:tag.
// The request body is a JSON string like `"1.0.0"`.
func (h *Handler) setDistTag(c *gin.Context) {
	org := c.GetString("npmOrg")
	npmName := c.GetString("npmPackageName")
	tag := c.GetString("npmTag")
	fullPkgName := pkgName(org, npmName)

	ctx, span := h.tracer.Start(c.Request.Context(), "npm.set_dist_tag")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "npm"),
		attribute.String("npm.org", org),
		attribute.String("package.name", npmName),
		attribute.String("npm.tag", tag),
	)

	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		h.sendError(c, http.StatusBadRequest, "INVALID", "failed to read request body")
		return
	}

	version := strings.Trim(strings.TrimSpace(string(body)), `"`)
	if version == "" {
		h.sendError(c, http.StatusBadRequest, "INVALID", "version required")
		return
	}
	span.SetAttributes(attribute.String("npm.version", version))

	pkg, err := h.metadata.GetPackage(ctx, "npm", fullPkgName)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", fullPkgName)))
		h.sendError(c, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("package not found: %s", npmName))
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	dt := &npm.DistTag{
		PackageID: pkg.ID,
		Tag:       tag,
		Version:   version,
	}
	if err := h.npmStore.SaveDistTag(ctx, dt); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to save dist-tag")
		return
	}

	c.JSON(http.StatusOK, gin.H{tag: version})
}

// deleteDistTag handles DELETE /npm/:org/-/package/:name/dist-tags/:tag.
func (h *Handler) deleteDistTag(c *gin.Context) {
	org := c.GetString("npmOrg")
	npmName := c.GetString("npmPackageName")
	tag := c.GetString("npmTag")
	fullPkgName := pkgName(org, npmName)

	ctx, span := h.tracer.Start(c.Request.Context(), "npm.delete_dist_tag_handler")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "npm"),
		attribute.String("npm.org", org),
		attribute.String("package.name", npmName),
		attribute.String("npm.tag", tag),
	)

	pkg, err := h.metadata.GetPackage(ctx, "npm", fullPkgName)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", fullPkgName)))
		h.sendError(c, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("package not found: %s", npmName))
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	if err := h.npmStore.DeleteDistTag(ctx, pkg.ID, tag); err != nil {
		span.AddEvent("dist_tag_not_found", trace.WithAttributes(attribute.String("npm.tag", tag)))
		h.sendError(c, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("dist-tag not found: %s", tag))
		return
	}

	c.Status(http.StatusNoContent)
}
