package oci_handler

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// getBlob retrieves a blob (layer)
func (h *Handler) getBlob(c *gin.Context) {
	name := c.GetString("imageName")
	digest := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.get_blob")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
		attribute.String("blob.digest", digest),
	)

	if !isDigest(digest) {
		h.sendError(c, 400, "DIGEST_INVALID", "invalid digest format")
		return
	}

	// Get blob metadata
	blob, err := h.metadata.GetBlob(ctx, digest)
	if err != nil {
		span.AddEvent("blob_not_found", trace.WithAttributes(attribute.String("blob.digest", digest)))
		h.sendError(c, 404, "BLOB_UNKNOWN", "blob not found")
		return
	}

	// Get blob data
	blobData, err := h.storage.Get(ctx, blob.StorageKey)
	if err != nil {
		span.AddEvent("blob_not_found_in_storage", trace.WithAttributes(attribute.String("storage.key", blob.StorageKey)))
		h.sendError(c, 404, "BLOB_UNKNOWN", "blob not found")
		return
	}

	// Increment downloads
	if err = h.metadata.IncrementDownloads(ctx, "oci", name); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, 500, "INTERNAL_ERROR", "failed to update downloads")
		return
	}

	span.SetAttributes(
		attribute.Int64("blob.size_bytes", blob.Size),
		attribute.Int64("blob.id", int64(blob.ID)),
	)

	c.Header("Docker-Content-Digest", digest)
	c.Header("Content-Length", strconv.Itoa(len(blobData)))
	c.Header("Content-Type", "application/octet-stream")
	c.Data(200, "application/octet-stream", blobData)
}

// headBlob checks if blob exists
func (h *Handler) headBlob(c *gin.Context) {
	digest := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.head_blob")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("blob.digest", digest),
	)

	blob, err := h.metadata.GetBlob(ctx, digest)
	if err != nil {
		span.AddEvent("blob_not_found", trace.WithAttributes(attribute.String("blob.digest", digest)))
		c.Status(404)
		return
	}

	span.SetAttributes(
		attribute.Int64("blob.size_bytes", blob.Size),
		attribute.Int64("blob.id", int64(blob.ID)),
	)

	c.Header("Docker-Content-Digest", digest)
	c.Header("Content-Length", strconv.FormatInt(blob.Size, 10))
	c.Status(200)
}

// deleteBlob deletes a blob
func (h *Handler) deleteBlob(c *gin.Context) {
	digest := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.delete_blob")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("blob.digest", digest),
	)

	blob, err := h.metadata.GetBlob(ctx, digest)
	if err != nil {
		span.AddEvent("blob_not_found", trace.WithAttributes(attribute.String("blob.digest", digest)))
		h.sendError(c, 404, "BLOB_UNKNOWN", "blob not found")
		return
	}

	if err := h.storage.Delete(ctx, blob.StorageKey); err != nil {
		span.AddEvent("blob_not_found_in_storage", trace.WithAttributes(attribute.String("storage.key", blob.StorageKey)))
		h.sendError(c, 404, "BLOB_UNKNOWN", "blob not found")
		return
	}

	span.SetAttributes(attribute.Int64("blob.id", int64(blob.ID)))
	c.Status(202)
}
