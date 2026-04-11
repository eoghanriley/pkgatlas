package npm_handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// fetchPackage handles GET /npm/:org/:name — returns the full package metadata document.
func (h *Handler) fetchPackage(c *gin.Context) {
	org := c.GetString("npmOrg")
	npmName := c.GetString("npmPackageName")
	fullPkgName := pkgName(org, npmName)

	ctx, span := h.tracer.Start(c.Request.Context(), "npm.fetch_package")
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

	versions, err := h.npmStore.ListVersions(ctx, pkg.ID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list versions")
		return
	}

	distTags, err := h.npmStore.ListDistTags(ctx, pkg.ID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list dist-tags")
		return
	}

	distTagMap := make(map[string]string, len(distTags))
	for _, dt := range distTags {
		distTagMap[dt.Tag] = dt.Version
	}

	versionsMap := make(map[string]json.RawMessage, len(versions))
	timeMap := make(map[string]string, len(versions)+2)
	for _, v := range versions {
		versionsMap[v.Version] = json.RawMessage(v.PackageJSON)
		timeMap[v.Version] = v.CreatedAt.UTC().Format(time.RFC3339)
	}
	timeMap["created"] = pkg.CreatedAt.UTC().Format(time.RFC3339)
	timeMap["modified"] = pkg.UpdatedAt.UTC().Format(time.RFC3339)

	span.SetAttributes(
		attribute.Int("versions.count", len(versions)),
		attribute.Int("dist_tags.count", len(distTags)),
	)

	c.JSON(http.StatusOK, gin.H{
		"_id":       npmName,
		"name":      npmName,
		"dist-tags": distTagMap,
		"versions":  versionsMap,
		"time":      timeMap,
	})
}

// fetchVersion handles GET /npm/:org/:name/:version — returns a single version's package.json.
func (h *Handler) fetchVersion(c *gin.Context) {
	org := c.GetString("npmOrg")
	npmName := c.GetString("npmPackageName")
	version := c.GetString("npmVersion")
	fullPkgName := pkgName(org, npmName)

	ctx, span := h.tracer.Start(c.Request.Context(), "npm.fetch_version")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "npm"),
		attribute.String("npm.org", org),
		attribute.String("package.name", npmName),
		attribute.String("npm.version", version),
	)

	pkg, err := h.metadata.GetPackage(ctx, "npm", fullPkgName)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", fullPkgName)))
		h.sendError(c, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("package not found: %s", npmName))
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	v, err := h.npmStore.GetVersion(ctx, pkg.ID, version)
	if err != nil {
		span.AddEvent("version_not_found", trace.WithAttributes(attribute.String("npm.version", version)))
		h.sendError(c, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("version not found: %s", version))
		return
	}

	span.SetAttributes(attribute.Int64("blob.id", int64(v.BlobID)))
	c.Data(http.StatusOK, "application/json", []byte(v.PackageJSON))
}

// downloadTarball handles GET /npm/:org/:name/-/:filename.
func (h *Handler) downloadTarball(c *gin.Context) {
	org := c.GetString("npmOrg")
	npmName := c.GetString("npmPackageName")
	filename := c.GetString("npmFilename")
	fullPkgName := pkgName(org, npmName)

	ctx, span := h.tracer.Start(c.Request.Context(), "npm.download_tarball")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "npm"),
		attribute.String("npm.org", org),
		attribute.String("package.name", npmName),
		attribute.String("npm.filename", filename),
	)

	pkg, err := h.metadata.GetPackage(ctx, "npm", fullPkgName)
	if err != nil {
		span.AddEvent("package_not_found", trace.WithAttributes(attribute.String("package.name", fullPkgName)))
		h.sendError(c, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("package not found: %s", npmName))
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	storageKey := fmt.Sprintf("npm/%s/%s/%s", org, npmName, filename)
	data, err := h.storage.Get(ctx, storageKey)
	if err != nil {
		span.AddEvent("tarball_not_found", trace.WithAttributes(attribute.String("storage.key", storageKey)))
		h.sendError(c, http.StatusNotFound, "NOT_FOUND", "tarball not found")
		return
	}

	if err := h.metadata.IncrementDownloads(ctx, "npm", fullPkgName); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to update downloads")
		return
	}

	span.SetAttributes(attribute.Int64("blob.size_bytes", int64(len(data))))
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Data(http.StatusOK, "application/octet-stream", data)
}
