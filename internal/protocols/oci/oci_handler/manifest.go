package oci_handler

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"strconv"

	"github.com/eoghanriley/pkgatlas/internal/protocols/oci"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// getManifest retrieves a manifest by tag or digest
func (h *Handler) getManifest(c *gin.Context) {
	name := c.GetString("imageName")
	reference := c.GetString("imageParam") // tag or digest

	ctx, span := h.tracer.Start(c.Request.Context(), "getManifest",
		trace.WithAttributes(
			attribute.String("image.name", name),
			attribute.String("image.reference", reference),
		),
	)
	defer span.End()

	// Get or create package
	pkg, err := h.metadata.GetOrCreatePackage(ctx, "oci", name)
	if err != nil {
		h.sendError(c, 500, "INTERNAL_ERROR", err.Error())
		return
	}

	// Resolve reference to digest
	var manifestDigest string
	if isDigest(reference) {
		manifestDigest = reference
	} else {
		// It's a tag - look it up
		tag, err := h.ociStore.GetTag(ctx, pkg.ID, reference)
		if err != nil {
			span.AddEvent("tag not found", trace.WithAttributes(attribute.String("tag", reference)))
			h.sendError(c, 404, "MANIFEST_UNKNOWN", fmt.Sprintf("tag not found: %s", reference))
			return
		}
		manifestDigest = tag.ManifestDigest
		span.AddEvent("tag resolved", trace.WithAttributes(
			attribute.String("tag", reference),
			attribute.String("digest", manifestDigest),
		))
	}

	// Get manifest from storage
	storageKey := fmt.Sprintf("oci/%s/manifests/%s", name, manifestDigest)
	manifestData, err := h.storage.Get(ctx, storageKey)
	if err != nil {
		span.AddEvent("manifest not found in storage", trace.WithAttributes(attribute.String("digest", manifestDigest)))
		h.sendError(c, 404, "MANIFEST_UNKNOWN", "manifest not found")
		return
	}

	// Parse to get media type
	var manifestObj map[string]interface{}
	err = json.Unmarshal(manifestData, &manifestObj)
	if err != nil {
		h.sendError(c, 404, "MANIFEST_UNKNOWN", "failed to parse manifest")
		return
	}
	mediaType := "application/vnd.docker.distribution.manifest.v2+json"
	if mt, ok := manifestObj["mediaType"].(string); ok && mt != "" {
		mediaType = mt
	}

	span.AddEvent("manifest retrieved", trace.WithAttributes(
		attribute.String("digest", manifestDigest),
		attribute.Int("size", len(manifestData)),
	))

	// Return manifest
	c.Header("Content-Type", mediaType)
	c.Header("Docker-Content-Digest", manifestDigest)
	c.Header("Content-Length", strconv.Itoa(len(manifestData)))
	c.Data(200, mediaType, manifestData)
}

// headManifest checks if manifest exists
func (h *Handler) headManifest(c *gin.Context) {
	name := c.GetString("imageName")
	reference := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "headManifest",
		trace.WithAttributes(
			attribute.String("image.name", name),
			attribute.String("image.reference", reference),
		),
	)
	defer span.End()

	pkg, err := h.metadata.GetPackage(ctx, "oci", name)
	if err != nil {
		span.AddEvent("package not found", trace.WithAttributes(attribute.String("image.name", name)))
		c.Status(404)
		return
	}

	var manifestDigest string
	if isDigest(reference) {
		manifestDigest = reference
	} else {
		tag, err := h.ociStore.GetTag(ctx, pkg.ID, reference)
		if err != nil {
			span.AddEvent("tag not found", trace.WithAttributes(attribute.String("tag", reference)))
			c.Status(404)
			return
		}
		manifestDigest = tag.ManifestDigest
	}

	storageKey := fmt.Sprintf("oci/%s/manifests/%s", name, manifestDigest)
	exists, _ := h.storage.Exists(ctx, storageKey)
	if !exists {
		span.AddEvent("manifest not found in storage", trace.WithAttributes(attribute.String("digest", manifestDigest)))
		c.Status(404)
		return
	}

	data, _ := h.storage.Get(ctx, storageKey)

	var manifestObj map[string]interface{}
	mediaType := "application/vnd.docker.distribution.manifest.v2+json"
	if err := json.Unmarshal(data, &manifestObj); err == nil {
		if mt, ok := manifestObj["mediaType"].(string); ok && mt != "" {
			mediaType = mt
		}
	}

	c.Header("Content-Type", mediaType)
	c.Header("Docker-Content-Digest", manifestDigest)
	c.Header("Content-Length", strconv.Itoa(len(data)))
	c.Status(200)
}

// putManifest uploads a new manifest
func (h *Handler) putManifest(c *gin.Context) {
	name := c.GetString("imageName")
	reference := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "putManifest",
		trace.WithAttributes(
			attribute.String("image.name", name),
			attribute.String("image.reference", reference),
		),
	)
	defer span.End()

	// Read manifest
	manifestData, err := io.ReadAll(c.Request.Body)
	if err != nil {
		h.sendError(c, 400, "MANIFEST_INVALID", "failed to read manifest")
		return
	}

	// Parse manifest
	var manifestObj struct {
		SchemaVersion int    `json:"schemaVersion"`
		MediaType     string `json:"mediaType"`
		Config        struct {
			Digest string `json:"digest"`
			Size   int64  `json:"size"`
		} `json:"config"`
		Layers []struct {
			Digest    string `json:"digest"`
			Size      int64  `json:"size"`
			MediaType string `json:"mediaType"`
		} `json:"layers"`
	}

	if err := json.Unmarshal(manifestData, &manifestObj); err != nil {
		h.sendError(c, 400, "MANIFEST_INVALID", "invalid JSON")
		return
	}

	// Get or create package
	pkg, err := h.metadata.GetOrCreatePackage(ctx, "oci", name)
	if err != nil {
		h.sendError(c, 500, "INTERNAL_ERROR", err.Error())
		return
	}

	// Verify all blobs exist
	for _, layer := range manifestObj.Layers {
		exists, _ := h.metadata.BlobExists(ctx, layer.Digest)
		if !exists {
			span.AddEvent("layer blob not found", trace.WithAttributes(attribute.String("digest", layer.Digest)))
			h.sendError(c, 404, "BLOB_UNKNOWN", fmt.Sprintf("layer not found: %s", layer.Digest))
			return
		}
	}

	// Calculate manifest digest
	manifestDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(manifestData))

	// Store manifest file
	storageKey := fmt.Sprintf("oci/%s/manifests/%s", name, manifestDigest)
	if err := h.storage.Put(ctx, storageKey, manifestData); err != nil {
		h.sendError(c, 500, "INTERNAL_ERROR", "failed to store manifest")
		return
	}

	// Save manifest metadata
	manifest := &oci.Manifest{
		PackageID:    pkg.ID,
		Digest:       manifestDigest,
		MediaType:    manifestObj.MediaType,
		Size:         int64(len(manifestData)),
		StorageKey:   storageKey,
		ConfigDigest: manifestObj.Config.Digest,
	}

	// Add layer references
	for i, layer := range manifestObj.Layers {
		blob, _ := h.metadata.GetBlob(ctx, layer.Digest)
		manifest.Layers = append(manifest.Layers, oci.ManifestLayer{
			BlobID:     blob.ID,
			LayerIndex: i,
		})
	}

	if err := h.ociStore.SaveManifest(ctx, manifest); err != nil {
		h.sendError(c, 500, "INTERNAL_ERROR", "failed to save manifest metadata")
		return
	}

	// If reference is a tag, create/update it
	if !isDigest(reference) {
		tag := &oci.Tag{
			PackageID:      pkg.ID,
			Tag:            reference,
			ManifestDigest: manifestDigest,
		}
		err := h.ociStore.SaveTag(ctx, tag)
		if err != nil {
			h.sendError(c, 500, "INTERNAL_ERROR", "failed to save tag")
			return
		}
		span.AddEvent("tag saved", trace.WithAttributes(attribute.String("tag", reference)))
	}

	span.AddEvent("manifest saved", trace.WithAttributes(
		attribute.String("digest", manifestDigest),
		attribute.Int("size", len(manifestData)),
		attribute.Int("layers", len(manifestObj.Layers)),
	))

	c.Header("Docker-Content-Digest", manifestDigest)
	c.Header("Location", fmt.Sprintf("/v2/%s/manifests/%s", name, manifestDigest))
	c.Status(201)
}

// deleteManifest deletes a manifest
func (h *Handler) deleteManifest(c *gin.Context) {
	name := c.GetString("imageName")
	reference := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "deleteManifest",
		trace.WithAttributes(
			attribute.String("image.name", name),
			attribute.String("image.reference", reference),
		),
	)
	defer span.End()

	if !isDigest(reference) {
		h.sendError(c, 400, "UNSUPPORTED", "can only delete by digest")
		return
	}

	storageKey := fmt.Sprintf("oci/%s/manifests/%s", name, reference)
	if err := h.storage.Delete(ctx, storageKey); err != nil {
		span.AddEvent("manifest not found in storage", trace.WithAttributes(attribute.String("digest", reference)))
		h.sendError(c, 404, "MANIFEST_UNKNOWN", "manifest not found")
		return
	}

	span.AddEvent("manifest deleted", trace.WithAttributes(attribute.String("digest", reference)))
	c.Status(202)
}
