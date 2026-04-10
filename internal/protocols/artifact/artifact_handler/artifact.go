package artifact_handler

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/protocols/artifact"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// upload stores an artifact version.
// PUT /artifacts/{name...}/{version}/{filename}
func (h *Handler) upload(c *gin.Context) {
	trace.SpanFromContext(c.Request.Context()).SetName("PUT /artifacts")
	path := strings.TrimPrefix(c.Param("path"), "/")
	name, version, filename, ok := parsePath(path)
	if !ok {
		h.sendError(c, http.StatusBadRequest, "invalid artifact path: must be {name}/{version}/{filename}")
		return
	}

	ctx, span := h.tracer.Start(c.Request.Context(), "artifact.upload")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "artifact"),
		attribute.String("package.name", name),
		attribute.String("artifact.version", version),
		attribute.String("artifact.filename", filename),
	)

	data, err := io.ReadAll(c.Request.Body)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusBadRequest, "failed to read request body")
		return
	}

	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	mediaType := c.ContentType()
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}

	pkg, err := h.metadata.GetOrCreatePackage(ctx, "artifact", name)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "failed to get or create package")
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	storageKey := fmt.Sprintf("artifact/%s/%s/%s", name, version, filename)
	if err := h.storage.Put(ctx, storageKey, data); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "failed to store artifact")
		return
	}

	blob := &metadata.Blob{
		PackageID:  pkg.ID,
		Digest:     digest,
		Size:       int64(len(data)),
		StorageKey: storageKey,
		MediaType:  mediaType,
	}
	if err := h.metadata.SaveBlob(ctx, blob); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "failed to save blob metadata")
		return
	}

	v := &artifact.Version{
		PackageID: pkg.ID,
		Version:   version,
		Filename:  filename,
		BlobID:    blob.ID,
	}
	if err := h.artifactStore.SaveVersion(ctx, v); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "failed to save version metadata")
		return
	}

	span.SetAttributes(
		attribute.String("blob.digest", digest),
		attribute.Int64("blob.size_bytes", blob.Size),
	)

	c.Header("X-Artifact-Digest", digest)
	c.Header("Location", fmt.Sprintf("/artifacts/%s/%s/%s", name, version, filename))
	c.Status(http.StatusCreated)
}

// download retrieves an artifact file.
// GET /artifacts/{name...}/{version}/{filename}
func (h *Handler) download(c *gin.Context) {
	name := c.GetString("artifactName")
	version := c.GetString("artifactVersion")
	filename := c.GetString("artifactFilename")

	ctx, span := h.tracer.Start(c.Request.Context(), "artifact.download")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "artifact"),
		attribute.String("package.name", name),
		attribute.String("artifact.version", version),
		attribute.String("artifact.filename", filename),
	)

	pkg, err := h.metadata.GetPackage(ctx, "artifact", name)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", name)))
		h.sendError(c, http.StatusNotFound, fmt.Sprintf("artifact not found: %s", name))
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	v, err := h.artifactStore.GetVersion(ctx, pkg.ID, version)
	if err != nil {
		span.AddEvent("version_not_found", trace.WithAttributes(attribute.String("artifact.version", version)))
		h.sendError(c, http.StatusNotFound, fmt.Sprintf("version not found: %s", version))
		return
	}

	data, err := h.storage.Get(ctx, v.Blob.StorageKey)
	if err != nil {
		span.AddEvent("artifact_not_found_in_storage", trace.WithAttributes(attribute.String("storage.key", v.Blob.StorageKey)))
		h.sendError(c, http.StatusNotFound, "artifact file not found")
		return
	}

	if err := h.metadata.IncrementDownloads(ctx, "artifact", name); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "failed to update downloads")
		return
	}

	span.SetAttributes(
		attribute.String("blob.digest", v.Blob.Digest),
		attribute.Int64("blob.size_bytes", v.Blob.Size),
	)

	c.Header("X-Artifact-Digest", v.Blob.Digest)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, v.Filename))
	c.Data(http.StatusOK, v.Blob.MediaType, data)
}

// head checks whether an artifact version exists.
// HEAD /artifacts/{name...}/{version}/{filename}
func (h *Handler) head(c *gin.Context) {
	trace.SpanFromContext(c.Request.Context()).SetName("HEAD /artifacts")
	path := strings.TrimPrefix(c.Param("path"), "/")
	name, version, _, ok := parsePath(path)
	if !ok {
		c.Status(http.StatusNotFound)
		return
	}

	ctx, span := h.tracer.Start(c.Request.Context(), "artifact.head")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "artifact"),
		attribute.String("package.name", name),
		attribute.String("artifact.version", version),
	)

	pkg, err := h.metadata.GetPackage(ctx, "artifact", name)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	v, err := h.artifactStore.GetVersion(ctx, pkg.ID, version)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}

	span.SetAttributes(
		attribute.String("blob.digest", v.Blob.Digest),
		attribute.Int64("blob.size_bytes", v.Blob.Size),
	)

	c.Header("X-Artifact-Digest", v.Blob.Digest)
	c.Header("Content-Length", fmt.Sprintf("%d", v.Blob.Size))
	c.Status(http.StatusOK)
}

// delete removes an artifact version.
// DELETE /artifacts/{name...}/{version}/{filename}
func (h *Handler) delete(c *gin.Context) {
	trace.SpanFromContext(c.Request.Context()).SetName("DELETE /artifacts")
	path := strings.TrimPrefix(c.Param("path"), "/")
	name, version, _, ok := parsePath(path)
	if !ok {
		h.sendError(c, http.StatusBadRequest, "invalid artifact path")
		return
	}

	ctx, span := h.tracer.Start(c.Request.Context(), "artifact.delete")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "artifact"),
		attribute.String("package.name", name),
		attribute.String("artifact.version", version),
	)

	pkg, err := h.metadata.GetPackage(ctx, "artifact", name)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", name)))
		h.sendError(c, http.StatusNotFound, fmt.Sprintf("artifact not found: %s", name))
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	v, err := h.artifactStore.GetVersion(ctx, pkg.ID, version)
	if err != nil {
		span.AddEvent("version_not_found", trace.WithAttributes(attribute.String("artifact.version", version)))
		h.sendError(c, http.StatusNotFound, fmt.Sprintf("version not found: %s", version))
		return
	}

	if err := h.storage.Delete(ctx, v.Blob.StorageKey); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "failed to delete artifact file")
		return
	}

	if err := h.artifactStore.DeleteVersion(ctx, pkg.ID, version); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "failed to delete version metadata")
		return
	}

	span.SetAttributes(attribute.Int64("blob.id", int64(v.BlobID)))
	c.Status(http.StatusNoContent)
}

// listVersions returns all versions of an artifact.
// GET /artifacts/{name...}/versions
func (h *Handler) listVersions(c *gin.Context) {
	name := c.GetString("artifactName")

	ctx, span := h.tracer.Start(c.Request.Context(), "artifact.list_versions")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "artifact"),
		attribute.String("package.name", name),
	)

	pkg, err := h.metadata.GetPackage(ctx, "artifact", name)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", name)))
		h.sendError(c, http.StatusNotFound, fmt.Sprintf("artifact not found: %s", name))
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	versions, err := h.artifactStore.ListVersions(ctx, pkg.ID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "failed to list versions")
		return
	}

	type versionInfo struct {
		Version  string `json:"version"`
		Filename string `json:"filename"`
		Size     int64  `json:"size"`
		Digest   string `json:"digest"`
	}

	result := make([]versionInfo, 0, len(versions))
	for _, v := range versions {
		result = append(result, versionInfo{
			Version:  v.Version,
			Filename: v.Filename,
			Size:     v.Blob.Size,
			Digest:   v.Blob.Digest,
		})
	}

	span.SetAttributes(attribute.Int("versions.count", len(result)))

	c.JSON(http.StatusOK, gin.H{
		"name":     name,
		"versions": result,
	})
}
