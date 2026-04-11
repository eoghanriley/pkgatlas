package npm_handler

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/protocols/npm"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

type publishAttachment struct {
	ContentType string `json:"content_type"`
	Data        string `json:"data"` // base64-encoded tarball
	Length      int64  `json:"length"`
}

type publishBody struct {
	Name        string                       `json:"name"`
	Description string                       `json:"description"`
	Versions    map[string]json.RawMessage   `json:"versions"`
	DistTags    map[string]string            `json:"dist-tags"`
	Attachments map[string]publishAttachment `json:"_attachments"`
}

// publish handles PUT /npm/:org/:name — the standard npm publish flow.
func (h *Handler) publish(c *gin.Context) {
	org := c.GetString("npmOrg")
	npmName := c.GetString("npmPackageName")
	fullPkgName := pkgName(org, npmName)

	ctx, span := h.tracer.Start(c.Request.Context(), "npm.publish")
	defer span.End()
	span.SetAttributes(
		attribute.String("package.type", "npm"),
		attribute.String("npm.org", org),
		attribute.String("package.name", npmName),
	)

	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		h.sendError(c, http.StatusBadRequest, "PUBLISH_INVALID", "failed to read request body")
		return
	}

	var pub publishBody
	if err := json.Unmarshal(body, &pub); err != nil {
		h.sendError(c, http.StatusBadRequest, "PUBLISH_INVALID", "invalid JSON")
		return
	}

	if len(pub.Versions) == 0 {
		h.sendError(c, http.StatusBadRequest, "PUBLISH_INVALID", "no versions in publish body")
		return
	}

	pkg, err := h.metadata.GetOrCreatePackage(ctx, "npm", fullPkgName)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", "internal"))
		h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to get or create package")
		return
	}
	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))

	// Build the tarball base URL from the request.
	scheme := "http"
	if proto := c.GetHeader("X-Forwarded-Proto"); proto != "" {
		scheme = proto
	}
	baseURL := fmt.Sprintf("%s://%s", scheme, c.Request.Host)

	for version, rawPkgJSON := range pub.Versions {
		span.SetAttributes(attribute.String("npm.version", version))

		// Find the matching attachment (tarball).
		baseName := npmBaseName(npmName)
		filename := fmt.Sprintf("%s-%s.tgz", baseName, version)
		att, found := pub.Attachments[filename]
		if !found {
			for fname, a := range pub.Attachments {
				filename = fname
				att = a
				found = true
				break
			}
		}

		if !found || att.Data == "" {
			// No tarball — skip blob storage (e.g. deprecation-only updates).
			continue
		}

		tarball, err := base64.StdEncoding.DecodeString(att.Data)
		if err != nil {
			h.sendError(c, http.StatusBadRequest, "PUBLISH_INVALID", "invalid base64 tarball")
			return
		}

		digest := fmt.Sprintf("sha256:%x", sha256.Sum256(tarball))
		storageKey := fmt.Sprintf("npm/%s/%s/%s", org, npmName, filename)
		tarballURL := fmt.Sprintf("%s/npm/%s/%s/-/%s", baseURL, org, npmName, filename)

		// Rewrite the dist.tarball URL to point to this registry.
		var pkgObj map[string]interface{}
		if err := json.Unmarshal(rawPkgJSON, &pkgObj); err != nil {
			h.sendError(c, http.StatusBadRequest, "PUBLISH_INVALID", "invalid package.json")
			return
		}
		if dist, ok := pkgObj["dist"].(map[string]interface{}); ok {
			dist["tarball"] = tarballURL
		} else {
			pkgObj["dist"] = map[string]interface{}{
				"tarball": tarballURL,
				"shasum":  fmt.Sprintf("%x", sha256.Sum256(tarball)),
			}
		}

		updatedPkgJSON, err := json.Marshal(pkgObj)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			span.SetAttributes(attribute.String("error.type", "internal"))
			h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to marshal package.json")
			return
		}

		if err := h.storage.Put(ctx, storageKey, tarball); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			span.SetAttributes(attribute.String("error.type", "internal"))
			h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to store tarball")
			return
		}

		blob := &metadata.Blob{
			PackageID:  pkg.ID,
			Digest:     digest,
			Size:       int64(len(tarball)),
			StorageKey: storageKey,
			MediaType:  "application/octet-stream",
		}
		if err := h.metadata.SaveBlob(ctx, blob); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			span.SetAttributes(attribute.String("error.type", "internal"))
			h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to save blob metadata")
			return
		}

		v := &npm.PackageVersion{
			PackageID:   pkg.ID,
			Version:     version,
			PackageJSON: string(updatedPkgJSON),
			BlobID:      blob.ID,
		}
		if err := h.npmStore.SaveVersion(ctx, v); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			span.SetAttributes(attribute.String("error.type", "internal"))
			h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to save version metadata")
			return
		}

		span.SetAttributes(
			attribute.String("blob.digest", digest),
			attribute.Int64("blob.size_bytes", blob.Size),
		)
	}

	// Save dist-tags.
	for tag, version := range pub.DistTags {
		dt := &npm.DistTag{
			PackageID: pkg.ID,
			Tag:       tag,
			Version:   version,
		}
		if err := h.npmStore.SaveDistTag(ctx, dt); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			span.SetAttributes(attribute.String("error.type", "internal"))
			h.sendError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to save dist-tag")
			return
		}
	}

	span.SetAttributes(attribute.Int("npm.versions_published", len(pub.Versions)))
	c.JSON(http.StatusCreated, gin.H{"ok": true})
}

// npmBaseName returns the tarball base name for a package.
// For scoped packages like @scope/name, returns just "name".
func npmBaseName(name string) string {
	if idx := strings.LastIndex(name, "/"); idx != -1 {
		return name[idx+1:]
	}
	return name
}
