package oci_handler

import (
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// listTags returns all tags
func (h *Handler) listTags(c *gin.Context) {
	name := c.GetString("imageName")

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.list_tags")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
	)

	pkg, err := h.metadata.GetPackage(ctx, "oci", name)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", name)))
		h.sendError(c, 404, "NAME_UNKNOWN", "image not found")
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	tags, err := h.ociStore.ListTags(ctx, pkg.ID)
	if err != nil {
		h.sendError(c, 500, "INTERNAL_ERROR", err.Error())
		return
	}

	tagNames := make([]string, len(tags))
	for i, tag := range tags {
		tagNames[i] = tag.Tag
	}

	span.SetAttributes(attribute.Int("tags.count", len(tagNames)))

	c.JSON(200, gin.H{
		"name": name,
		"tags": tagNames,
	})
}
