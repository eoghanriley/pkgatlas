package oci_handler

import (
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// listTags returns all tags
func (h *Handler) listTags(c *gin.Context) {
	name := c.GetString("imageName")

	ctx, span := h.tracer.Start(c.Request.Context(), "listTags",
		trace.WithAttributes(attribute.String("image.name", name)),
	)
	defer span.End()

	pkg, err := h.metadata.GetPackage(ctx, "oci", name)
	if err != nil {
		span.AddEvent("image not found", trace.WithAttributes(attribute.String("image.name", name)))
		h.sendError(c, 404, "NAME_UNKNOWN", "image not found")
		return
	}

	tags, err := h.ociStore.ListTags(ctx, pkg.ID)
	if err != nil {
		h.sendError(c, 500, "INTERNAL_ERROR", err.Error())
		return
	}

	tagNames := make([]string, len(tags))
	for i, tag := range tags {
		tagNames[i] = tag.Tag
	}

	span.AddEvent("tags listed", trace.WithAttributes(
		attribute.String("image.name", name),
		attribute.Int("tag.count", len(tagNames)),
	))

	c.JSON(200, gin.H{
		"name": name,
		"tags": tagNames,
	})
}
