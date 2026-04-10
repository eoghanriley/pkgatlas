package oci_handler

import (
	"crypto/sha256"
	"fmt"
	"io"
	"time"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// startUpload initiates blob upload
func (h *Handler) startUpload(c *gin.Context) {
	name := c.GetString("imageName")

	_, span := h.tracer.Start(c.Request.Context(), "oci.start_upload")
	defer span.End()

	uuid := fmt.Sprintf("%d", time.Now().UnixNano())
	session := &UploadSession{
		UUID:      uuid,
		ImageName: name,
		StartedAt: time.Now(),
		Location:  fmt.Sprintf("oci/uploads/%s/%s", name, uuid),
	}

	h.uploads[uuid] = session

	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
		attribute.String("upload.uuid", uuid),
	)

	uploadURL := fmt.Sprintf("/v2/%s/blobs/uploads/%s", name, uuid)
	c.Header("Location", uploadURL)
	c.Header("Docker-Upload-UUID", uuid)
	c.Header("Range", "0-0")
	c.Status(202)
}

// getUploadStatus returns upload status
func (h *Handler) getUploadStatus(c *gin.Context) {
	name := c.GetString("imageName")
	uuid := c.GetString("imageParam")

	_, span := h.tracer.Start(c.Request.Context(), "oci.get_upload_status")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
		attribute.String("upload.uuid", uuid),
	)

	session, exists := h.uploads[uuid]
	if !exists || session.ImageName != name {
		span.AddEvent("upload_not_found", trace.WithAttributes(attribute.String("upload.uuid", uuid)))
		h.sendError(c, 404, "BLOB_UPLOAD_UNKNOWN", "upload not found")
		return
	}

	span.SetAttributes(attribute.Int64("upload.size_bytes", session.Size))

	c.Header("Docker-Upload-UUID", uuid)
	c.Header("Range", fmt.Sprintf("0-%d", session.Size))
	c.Status(204)
}

// uploadChunk handles chunked upload
func (h *Handler) uploadChunk(c *gin.Context) {
	name := c.GetString("imageName")
	uuid := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.upload_chunk")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
		attribute.String("upload.uuid", uuid),
	)

	session, exists := h.uploads[uuid]
	if !exists || session.ImageName != name {
		span.AddEvent("upload_not_found", trace.WithAttributes(attribute.String("upload.uuid", uuid)))
		h.sendError(c, 404, "BLOB_UPLOAD_UNKNOWN", "upload not found")
		return
	}

	chunkData, err := io.ReadAll(c.Request.Body)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, 400, "BLOB_UPLOAD_INVALID", "failed to read chunk")
		return
	}

	// Get existing data
	existingData, _ := h.storage.Get(ctx, session.Location)
	fullData := append(existingData, chunkData...)

	// Save
	if err := h.storage.Put(ctx, session.Location, fullData); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, 500, "BLOB_UPLOAD_INVALID", "failed to store chunk")
		return
	}

	session.Size = int64(len(fullData))

	span.SetAttributes(
		attribute.Int("upload.chunk_size_bytes", len(chunkData)),
		attribute.Int64("upload.total_size_bytes", session.Size),
	)

	c.Header("Docker-Upload-UUID", uuid)
	c.Header("Range", fmt.Sprintf("0-%d", session.Size-1))
	c.Header("Location", fmt.Sprintf("/v2/%s/blobs/uploads/%s", name, uuid))
	c.Status(202)
}

// completeUpload finalizes upload
func (h *Handler) completeUpload(c *gin.Context) {
	name := c.GetString("imageName")
	uuid := c.GetString("imageParam")
	digest := c.Query("digest")

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.complete_upload")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
		attribute.String("upload.uuid", uuid),
		attribute.String("blob.digest", digest),
	)

	if digest == "" {
		h.sendError(c, 400, "DIGEST_INVALID", "digest required")
		return
	}

	session, exists := h.uploads[uuid]
	if !exists || session.ImageName != name {
		span.AddEvent("upload_not_found", trace.WithAttributes(attribute.String("upload.uuid", uuid)))
		h.sendError(c, 404, "BLOB_UPLOAD_UNKNOWN", "upload not found")
		return
	}

	// Read any final data
	finalData, _ := io.ReadAll(c.Request.Body)

	var uploadedData []byte
	if len(finalData) > 0 {
		existingData, _ := h.storage.Get(ctx, session.Location)
		uploadedData = append(existingData, finalData...)
	} else {
		uploadedData, _ = h.storage.Get(ctx, session.Location)
	}

	// Verify digest
	actualDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(uploadedData))
	if actualDigest != digest {
		span.AddEvent("checksum_mismatch", trace.WithAttributes(
			attribute.String("expected", digest),
			attribute.String("actual", actualDigest),
		))
		h.sendError(c, 400, "DIGEST_INVALID", "digest mismatch")
		return
	}

	// Get or create package
	pkg, err := h.metadata.GetOrCreatePackage(ctx, "oci", name)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, 500, "INTERNAL_ERROR", err.Error())
		return
	}

	// Save blob
	finalKey := fmt.Sprintf("oci/%s/blobs/%s", name, digest)
	if err := h.storage.Put(ctx, finalKey, uploadedData); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, 500, "BLOB_UPLOAD_INVALID", "failed to store blob")
		return
	}

	// Save blob metadata
	blob := &metadata.Blob{
		PackageID:  pkg.ID,
		Digest:     digest,
		Size:       int64(len(uploadedData)),
		StorageKey: finalKey,
		MediaType:  "application/octet-stream",
	}
	if err = h.metadata.SaveBlob(ctx, blob); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, 500, "BLOB_UPLOAD_INVALID", "failed to store blob")
		return
	}

	// Cleanup
	if err = h.storage.Delete(ctx, session.Location); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, 500, "INTERNAL_ERROR", "failed to cleanup")
		return
	}
	delete(h.uploads, uuid)

	span.SetAttributes(
		attribute.Int64("blob.size_bytes", blob.Size),
		attribute.Int64("package.id", int64(pkg.ID)),
	)

	c.Header("Docker-Content-Digest", digest)
	c.Header("Location", fmt.Sprintf("/v2/%s/blobs/%s", name, digest))
	c.Status(201)
}

// cancelUpload cancels upload
func (h *Handler) cancelUpload(c *gin.Context) {
	name := c.GetString("imageName")
	uuid := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.cancel_upload")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
		attribute.String("upload.uuid", uuid),
	)

	session, exists := h.uploads[uuid]
	if !exists || session.ImageName != name {
		span.AddEvent("upload_not_found", trace.WithAttributes(attribute.String("upload.uuid", uuid)))
		h.sendError(c, 404, "BLOB_UPLOAD_UNKNOWN", "upload not found")
		return
	}

	if err := h.storage.Delete(ctx, session.Location); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, 404, "INTERNAL_ERROR", "failed to delete")
		return
	}
	delete(h.uploads, uuid)

	c.Status(204)
}
