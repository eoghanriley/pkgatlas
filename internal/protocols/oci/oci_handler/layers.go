package oci_handler

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// getBlob retrieves a blob (layer)
func (h *Handler) getBlob(c *gin.Context) {
	name := c.GetString("imageName")
	digest := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "getBlob",
		trace.WithAttributes(
			attribute.String("image.name", name),
			attribute.String("blob.digest", digest),
		),
	)
	defer span.End()

	if !isDigest(digest) {
		h.sendError(c, 400, "DIGEST_INVALID", "invalid digest format")
		return
	}

	// Get blob metadata
	blob, err := h.metadata.GetBlob(ctx, digest)
	if err != nil {
		span.AddEvent("blob not found in metadata", trace.WithAttributes(attribute.String("digest", digest)))
		h.sendError(c, 404, "BLOB_UNKNOWN", "blob not found")
		return
	}

	// Get blob data
	blobData, err := h.storage.Get(ctx, blob.StorageKey)
	if err != nil {
		span.AddEvent("blob not found in storage", trace.WithAttributes(attribute.String("storage_key", blob.StorageKey)))
		h.sendError(c, 404, "BLOB_UNKNOWN", "blob not found")
		return
	}

	// Increment downloads
	err = h.metadata.IncrementDownloads(ctx, "oci", name)
	if err != nil {
		h.sendError(c, 500, "INTERNAL_ERROR", "failed to update downloads")
		return
	}

	span.AddEvent("blob retrieved", trace.WithAttributes(
		attribute.String("digest", digest),
		attribute.Int64("size", blob.Size),
	))

	c.Header("Docker-Content-Digest", digest)
	c.Header("Content-Length", strconv.Itoa(len(blobData)))
	c.Header("Content-Type", "application/octet-stream")
	c.Data(200, "application/octet-stream", blobData)
}

// headBlob checks if blob exists
func (h *Handler) headBlob(c *gin.Context) {
	digest := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "headBlob",
		trace.WithAttributes(attribute.String("blob.digest", digest)),
	)
	defer span.End()

	blob, err := h.metadata.GetBlob(ctx, digest)
	if err != nil {
		span.AddEvent("blob not found", trace.WithAttributes(attribute.String("digest", digest)))
		c.Status(404)
		return
	}

	c.Header("Docker-Content-Digest", digest)
	c.Header("Content-Length", strconv.FormatInt(blob.Size, 10))
	c.Status(200)
}

// deleteBlob deletes a blob
func (h *Handler) deleteBlob(c *gin.Context) {
	digest := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "deleteBlob",
		trace.WithAttributes(attribute.String("blob.digest", digest)),
	)
	defer span.End()

	blob, err := h.metadata.GetBlob(ctx, digest)
	if err != nil {
		span.AddEvent("blob not found in metadata", trace.WithAttributes(attribute.String("digest", digest)))
		h.sendError(c, 404, "BLOB_UNKNOWN", "blob not found")
		return
	}

	if err := h.storage.Delete(ctx, blob.StorageKey); err != nil {
		span.AddEvent("blob not found in storage", trace.WithAttributes(attribute.String("storage_key", blob.StorageKey)))
		h.sendError(c, 404, "BLOB_UNKNOWN", "blob not found")
		return
	}

	span.AddEvent("blob deleted", trace.WithAttributes(attribute.String("digest", digest)))
	c.Status(202)
}
