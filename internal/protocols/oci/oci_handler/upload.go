package oci_handler

import (
	"crypto/sha256"
	"fmt"
	"io"
	"time"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/gin-gonic/gin"
)

// startUpload initiates blob upload
func (h *Handler) startUpload(c *gin.Context) {
	name := c.Param("name")

	uuid := fmt.Sprintf("%d", time.Now().UnixNano())
	session := &UploadSession{
		UUID:      uuid,
		ImageName: name,
		StartedAt: time.Now(),
		Location:  fmt.Sprintf("oci/uploads/%s/%s", name, uuid),
	}

	h.uploads[uuid] = session

	uploadURL := fmt.Sprintf("/v2/%s/blobs/uploads/%s", name, uuid)
	c.Header("Location", uploadURL)
	c.Header("Docker-Upload-UUID", uuid)
	c.Header("Range", "0-0")
	c.Status(202)
}

// getUploadStatus returns upload status
func (h *Handler) getUploadStatus(c *gin.Context) {
	name := c.Param("name")
	uuid := c.Param("uuid")

	session, exists := h.uploads[uuid]
	if !exists || session.ImageName != name {
		h.sendError(c, 404, "BLOB_UPLOAD_UNKNOWN", "upload not found")
		return
	}

	c.Header("Docker-Upload-UUID", uuid)
	c.Header("Range", fmt.Sprintf("0-%d", session.Size))
	c.Status(204)
}

// uploadChunk handles chunked upload
func (h *Handler) uploadChunk(c *gin.Context) {
	name := c.Param("name")
	uuid := c.Param("uuid")
	ctx := c.Request.Context()

	session, exists := h.uploads[uuid]
	if !exists || session.ImageName != name {
		h.sendError(c, 404, "BLOB_UPLOAD_UNKNOWN", "upload not found")
		return
	}

	chunkData, err := io.ReadAll(c.Request.Body)
	if err != nil {
		h.sendError(c, 400, "BLOB_UPLOAD_INVALID", "failed to read chunk")
		return
	}

	// Get existing data
	existingData, _ := h.storage.Get(ctx, session.Location)
	fullData := append(existingData, chunkData...)

	// Save
	if err := h.storage.Put(ctx, session.Location, fullData); err != nil {
		h.sendError(c, 500, "BLOB_UPLOAD_INVALID", "failed to store chunk")
		return
	}

	session.Size = int64(len(fullData))

	c.Header("Docker-Upload-UUID", uuid)
	c.Header("Range", fmt.Sprintf("0-%d", session.Size-1))
	c.Header("Location", fmt.Sprintf("/v2/%s/blobs/uploads/%s", name, uuid))
	c.Status(202)
}

// completeUpload finalizes upload
func (h *Handler) completeUpload(c *gin.Context) {
	name := c.Param("name")
	uuid := c.Param("uuid")
	digest := c.Query("digest")
	ctx := c.Request.Context()

	if digest == "" {
		h.sendError(c, 400, "DIGEST_INVALID", "digest required")
		return
	}

	session, exists := h.uploads[uuid]
	if !exists || session.ImageName != name {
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
		h.sendError(c, 400, "DIGEST_INVALID", "digest mismatch")
		return
	}

	// Get or create package
	pkg, err := h.metadata.GetOrCreatePackage(ctx, "oci", name)
	if err != nil {
		h.sendError(c, 500, "INTERNAL_ERROR", err.Error())
		return
	}

	// Save blob
	finalKey := fmt.Sprintf("oci/%s/blobs/%s", name, digest)
	if err := h.storage.Put(ctx, finalKey, uploadedData); err != nil {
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
	err = h.metadata.SaveBlob(ctx, blob)
	if err != nil {
		h.sendError(c, 500, "BLOB_UPLOAD_INVALID", "failed to store blob")
		return
	}

	// Cleanup
	err = h.storage.Delete(ctx, session.Location)
	if err != nil {
		h.sendError(c, 500, "INTERNAL_ERROR", "failed to cleanup")
		return
	}
	delete(h.uploads, uuid)

	c.Header("Docker-Content-Digest", digest)
	c.Header("Location", fmt.Sprintf("/v2/%s/blobs/%s", name, digest))
	c.Status(201)
}

// cancelUpload cancels upload
func (h *Handler) cancelUpload(c *gin.Context) {
	name := c.Param("name")
	uuid := c.Param("uuid")
	ctx := c.Request.Context()

	session, exists := h.uploads[uuid]
	if !exists || session.ImageName != name {
		h.sendError(c, 404, "BLOB_UPLOAD_UNKNOWN", "upload not found")
		return
	}

	err := h.storage.Delete(ctx, session.Location)
	if err != nil {
		h.sendError(c, 404, "INTERNAL_ERROR", "failed to delete")
		return
	}
	delete(h.uploads, uuid)
	c.Status(204)
}
