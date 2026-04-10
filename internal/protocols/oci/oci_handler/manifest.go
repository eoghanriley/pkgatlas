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
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// getManifest retrieves a manifest by tag or digest
func (h *Handler) getManifest(c *gin.Context) {
	name := c.GetString("imageName")
	reference := c.GetString("imageParam") // tag or digest

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.get_manifest")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
		attribute.String("manifest.reference", reference),
	)

	// Get or create package
	pkg, err := h.metadata.GetOrCreatePackage(ctx, "oci", name)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, 500, "INTERNAL_ERROR", err.Error())
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	// Resolve reference to digest
	var manifestDigest string
	if isDigest(reference) {
		manifestDigest = reference
	} else {
		// It's a tag - look it up
		tag, err := h.ociStore.GetTag(ctx, pkg.ID, reference)
		if err != nil {
			span.AddEvent("tag_not_found", trace.WithAttributes(attribute.String("tag.name", reference)))
			h.sendError(c, 404, "MANIFEST_UNKNOWN", fmt.Sprintf("tag not found: %s", reference))
			return
		}
		manifestDigest = tag.ManifestDigest
		span.SetAttributes(attribute.String("manifest.digest", manifestDigest))
	}

	// Get manifest from storage
	storageKey := fmt.Sprintf("oci/%s/manifests/%s", name, manifestDigest)
	manifestData, err := h.storage.Get(ctx, storageKey)
	if err != nil {
		span.AddEvent("manifest_not_found", trace.WithAttributes(attribute.String("manifest.digest", manifestDigest)))
		h.sendError(c, 404, "MANIFEST_UNKNOWN", "manifest not found")
		return
	}

	// Parse to get media type
	var manifestObj map[string]interface{}
	err = json.Unmarshal(manifestData, &manifestObj)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_manifest")
		span.SetAttributes(attribute.String("error.type", "validation"))
		h.sendError(c, 404, "MANIFEST_UNKNOWN", "failed to parse manifest")
		return
	}
	mediaType := "application/vnd.docker.distribution.manifest.v2+json"
	if mt, ok := manifestObj["mediaType"].(string); ok && mt != "" {
		mediaType = mt
	}

	span.SetAttributes(
		attribute.String("manifest.digest", manifestDigest),
		attribute.Int("manifest.size_bytes", len(manifestData)),
		attribute.String("manifest.media_type", mediaType),
	)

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

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.head_manifest")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
		attribute.String("manifest.reference", reference),
	)

	pkg, err := h.metadata.GetPackage(ctx, "oci", name)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", name)))
		c.Status(404)
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	var manifestDigest string
	if isDigest(reference) {
		manifestDigest = reference
	} else {
		tag, err := h.ociStore.GetTag(ctx, pkg.ID, reference)
		if err != nil {
			span.AddEvent("tag_not_found", trace.WithAttributes(attribute.String("tag.name", reference)))
			c.Status(404)
			return
		}
		manifestDigest = tag.ManifestDigest
	}

	storageKey := fmt.Sprintf("oci/%s/manifests/%s", name, manifestDigest)
	exists, _ := h.storage.Exists(ctx, storageKey)
	if !exists {
		span.AddEvent("manifest_not_found", trace.WithAttributes(attribute.String("manifest.digest", manifestDigest)))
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

	span.SetAttributes(
		attribute.String("manifest.digest", manifestDigest),
		attribute.Int("manifest.size_bytes", len(data)),
	)

	c.Header("Content-Type", mediaType)
	c.Header("Docker-Content-Digest", manifestDigest)
	c.Header("Content-Length", strconv.Itoa(len(data)))
	c.Status(200)
}

// putManifest uploads a new manifest
func (h *Handler) putManifest(c *gin.Context) {
	name := c.GetString("imageName")
	reference := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.put_manifest")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
		attribute.String("manifest.reference", reference),
	)

	// Read manifest
	manifestData, err := io.ReadAll(c.Request.Body)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_request")
		span.SetAttributes(attribute.String("error.type", "validation"))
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
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_request")
		span.SetAttributes(attribute.String("error.type", "validation"))
		h.sendError(c, 400, "MANIFEST_INVALID", "invalid JSON")
		return
	}

	span.SetAttributes(attribute.Int("manifest.layers_count", len(manifestObj.Layers)))

	// Get or create package
	pkg, err := h.metadata.GetOrCreatePackage(ctx, "oci", name)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, 500, "INTERNAL_ERROR", err.Error())
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	// Verify all blobs exist
	for _, layer := range manifestObj.Layers {
		exists, _ := h.metadata.BlobExists(ctx, layer.Digest)
		if !exists {
			span.AddEvent("layer_blob_not_found", trace.WithAttributes(attribute.String("blob.digest", layer.Digest)))
			h.sendError(c, 404, "BLOB_UNKNOWN", fmt.Sprintf("layer not found: %s", layer.Digest))
			return
		}
	}

	// Calculate manifest digest
	manifestDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(manifestData))

	// Store manifest file
	storageKey := fmt.Sprintf("oci/%s/manifests/%s", name, manifestDigest)
	if err := h.storage.Put(ctx, storageKey, manifestData); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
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
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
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
		if err := h.ociStore.SaveTag(ctx, tag); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			span.SetAttributes(attribute.String("error.type", "internal"))
			h.sendError(c, 500, "INTERNAL_ERROR", "failed to save tag")
			return
		}
	}

	span.SetAttributes(
		attribute.String("manifest.digest", manifestDigest),
		attribute.Int("manifest.size_bytes", len(manifestData)),
	)

	c.Header("Docker-Content-Digest", manifestDigest)
	c.Header("Location", fmt.Sprintf("/v2/%s/manifests/%s", name, manifestDigest))
	c.Status(201)
}

// deleteManifest deletes a manifest
func (h *Handler) deleteManifest(c *gin.Context) {
	name := c.GetString("imageName")
	reference := c.GetString("imageParam")

	ctx, span := h.tracer.Start(c.Request.Context(), "oci.delete_manifest")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "oci"),
		attribute.String("package.name", name),
		attribute.String("manifest.reference", reference),
	)

	if !isDigest(reference) {
		h.sendError(c, 400, "UNSUPPORTED", "can only delete by digest")
		return
	}

	storageKey := fmt.Sprintf("oci/%s/manifests/%s", name, reference)
	if err := h.storage.Delete(ctx, storageKey); err != nil {
		span.AddEvent("manifest_not_found", trace.WithAttributes(attribute.String("manifest.digest", reference)))
		h.sendError(c, 404, "MANIFEST_UNKNOWN", "manifest not found")
		return
	}

	span.SetAttributes(attribute.String("manifest.digest", reference))
	c.Status(202)
}
