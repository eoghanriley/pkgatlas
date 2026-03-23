package ui

import (
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/protocols/artifact"
	oci "github.com/eoghanriley/pkgatlas/internal/protocols/oci"
	"github.com/gin-gonic/gin"
)

//go:embed templates
var templateFiles embed.FS

// Handler serves the browser UI.
type Handler struct {
	meta          metadata.Store
	ociStore      *oci.Store
	artifactStore *artifact.Store
	tmpl          *template.Template
}

// NewHandler creates a UI handler and parses embedded templates.
func NewHandler(meta metadata.Store) (*Handler, error) {
	ociStore, err := oci.NewStore(meta.DB())
	if err != nil {
		return nil, fmt.Errorf("failed to create OCI store for UI: %w", err)
	}

	artifactStore, err := artifact.NewStore(meta.DB())
	if err != nil {
		return nil, fmt.Errorf("failed to create artifact store for UI: %w", err)
	}

	funcMap := template.FuncMap{
		"humanSize":   humanSize,
		"shortDigest": shortDigest,
		"timeAgo":     timeAgo,
	}

	tmpl, err := template.New("").Funcs(funcMap).ParseFS(templateFiles, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("failed to parse UI templates: %w", err)
	}

	return &Handler{
		meta:          meta,
		ociStore:      ociStore,
		artifactStore: artifactStore,
		tmpl:          tmpl,
	}, nil
}

// RegisterRoutes registers /ui/* routes on the router.
func (h *Handler) RegisterRoutes(r *gin.Engine) {
	ui := r.Group("/ui")
	ui.GET("/", h.handleIndex)
	ui.GET("/oci/*path", h.dispatchOCI)
	ui.GET("/artifact/*name", h.handleArtifact)
}

// dispatchOCI routes /ui/oci/*path to either the image page or the manifest page.
// Paths containing /manifests/ are manifest detail; everything else is image detail.
func (h *Handler) dispatchOCI(c *gin.Context) {
	path := strings.TrimPrefix(c.Param("path"), "/")
	const op = "/manifests/"
	if idx := strings.Index(path, op); idx != -1 {
		c.Set("imageName", path[:idx])
		c.Set("manifestDigest", path[idx+len(op):])
		h.handleManifest(c)
		return
	}
	c.Set("imageName", path)
	h.handleImage(c)
}

// ---- index ----

type imageSummary struct {
	Name      string
	TagCount  int
	Downloads int64
	UpdatedAt time.Time
}

type artifactSummary struct {
	Name         string
	VersionCount int
	Downloads    int64
	UpdatedAt    time.Time
}

func (h *Handler) handleIndex(c *gin.Context) {
	ctx := c.Request.Context()

	var ociPkgs []metadata.Package
	if err := h.meta.DB().WithContext(ctx).
		Where("type = ?", "oci").Order("name ASC").Find(&ociPkgs).Error; err != nil {
		c.String(http.StatusInternalServerError, "database error: %v", err)
		return
	}

	images := make([]imageSummary, 0, len(ociPkgs))
	for _, pkg := range ociPkgs {
		tags, _ := h.ociStore.ListTags(ctx, pkg.ID)
		images = append(images, imageSummary{
			Name:      pkg.Name,
			TagCount:  len(tags),
			Downloads: pkg.Downloads,
			UpdatedAt: pkg.UpdatedAt,
		})
	}

	var artifactPkgs []metadata.Package
	if err := h.meta.DB().WithContext(ctx).
		Where("type = ?", "artifact").Order("name ASC").Find(&artifactPkgs).Error; err != nil {
		c.String(http.StatusInternalServerError, "database error: %v", err)
		return
	}

	artifacts := make([]artifactSummary, 0, len(artifactPkgs))
	for _, pkg := range artifactPkgs {
		versions, _ := h.artifactStore.ListVersions(ctx, pkg.ID)
		artifacts = append(artifacts, artifactSummary{
			Name:         pkg.Name,
			VersionCount: len(versions),
			Downloads:    pkg.Downloads,
			UpdatedAt:    pkg.UpdatedAt,
		})
	}

	h.render(c, "index.html", gin.H{
		"Images":    images,
		"Artifacts": artifacts,
	})
}

// ---- OCI ----

func (h *Handler) handleImage(c *gin.Context) {
	name := c.GetString("imageName")

	pkg, err := h.meta.GetPackage(c.Request.Context(), "oci", name)
	if err != nil {
		c.String(http.StatusNotFound, "image not found: %s", name)
		return
	}

	tags, err := h.ociStore.ListTags(c.Request.Context(), pkg.ID)
	if err != nil {
		c.String(http.StatusInternalServerError, "database error: %v", err)
		return
	}

	h.render(c, "image.html", gin.H{
		"Name": name,
		"Tags": tags,
	})
}

func (h *Handler) handleManifest(c *gin.Context) {
	name := c.GetString("imageName")
	digest := c.GetString("manifestDigest")

	manifest, err := h.ociStore.GetManifest(c.Request.Context(), digest)
	if err != nil {
		c.String(http.StatusNotFound, "manifest not found: %s", digest)
		return
	}

	var totalSize int64
	for _, layer := range manifest.Layers {
		totalSize += layer.Blob.Size
	}

	h.render(c, "manifest.html", gin.H{
		"Name":      name,
		"Manifest":  manifest,
		"TotalSize": totalSize,
	})
}

// ---- Artifact ----

func (h *Handler) handleArtifact(c *gin.Context) {
	name := strings.TrimPrefix(c.Param("name"), "/")

	pkg, err := h.meta.GetPackage(c.Request.Context(), "artifact", name)
	if err != nil {
		c.String(http.StatusNotFound, "artifact not found: %s", name)
		return
	}

	versions, err := h.artifactStore.ListVersions(c.Request.Context(), pkg.ID)
	if err != nil {
		c.String(http.StatusInternalServerError, "database error: %v", err)
		return
	}

	h.render(c, "artifact.html", gin.H{
		"Name":     name,
		"Versions": versions,
	})
}

// ---- shared ----

func (h *Handler) render(c *gin.Context, name string, data any) {
	c.Header("Content-Type", "text/html; charset=utf-8")
	if err := h.tmpl.ExecuteTemplate(c.Writer, name, data); err != nil {
		c.String(http.StatusInternalServerError, "template error: %v", err)
	}
}

func humanSize(bytes int64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(1024), 0
	for n := bytes / 1024; n >= 1024; n /= 1024 {
		div *= 1024
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func shortDigest(digest string) string {
	if strings.HasPrefix(digest, "sha256:") && len(digest) > 19 {
		return "sha256:" + digest[7:19] + "..."
	}
	return digest
}

func timeAgo(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.Format("Jan 2, 2006")
	}
}
