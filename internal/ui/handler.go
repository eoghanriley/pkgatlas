package ui

import (
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	oci "github.com/eoghanriley/pkgatlas/internal/protocols/oci"
	"github.com/gin-gonic/gin"
)

//go:embed templates
var templateFiles embed.FS

// Handler serves the browser UI.
type Handler struct {
	meta     metadata.Store
	ociStore *oci.Store
	tmpl     *template.Template
}

// NewHandler creates a UI handler and parses embedded templates.
func NewHandler(meta metadata.Store) (*Handler, error) {
	ociStore, err := oci.NewStore(meta.DB())
	if err != nil {
		return nil, fmt.Errorf("failed to create OCI store for UI: %w", err)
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
		meta:     meta,
		ociStore: ociStore,
		tmpl:     tmpl,
	}, nil
}

// RegisterRoutes registers /ui/* routes on the router.
func (h *Handler) RegisterRoutes(r *gin.Engine) {
	ui := r.Group("/ui")
	ui.GET("/", h.handleIndex)
	ui.GET("/oci/:name", h.handleImage)
	ui.GET("/oci/:name/manifests/:digest", h.handleManifest)
}

// imageSummary holds the data shown per image on the index page.
type imageSummary struct {
	Name      string
	TagCount  int
	Downloads int64
	UpdatedAt time.Time
}

func (h *Handler) handleIndex(c *gin.Context) {
	var packages []metadata.Package
	if err := h.meta.DB().WithContext(c.Request.Context()).
		Where("type = ?", "oci").
		Order("name ASC").
		Find(&packages).Error; err != nil {
		c.String(http.StatusInternalServerError, "database error: %v", err)
		return
	}

	summaries := make([]imageSummary, 0, len(packages))
	for _, pkg := range packages {
		tags, _ := h.ociStore.ListTags(c.Request.Context(), pkg.ID)
		summaries = append(summaries, imageSummary{
			Name:      pkg.Name,
			TagCount:  len(tags),
			Downloads: pkg.Downloads,
			UpdatedAt: pkg.UpdatedAt,
		})
	}

	h.render(c, "index.html", gin.H{"Images": summaries})
}

func (h *Handler) handleImage(c *gin.Context) {
	name := c.Param("name")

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
	name := c.Param("name")
	digest := c.Param("digest")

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

func (h *Handler) render(c *gin.Context, name string, data any) {
	c.Header("Content-Type", "text/html; charset=utf-8")
	if err := h.tmpl.ExecuteTemplate(c.Writer, name, data); err != nil {
		c.String(http.StatusInternalServerError, "template error: %v", err)
	}
}

// Template helpers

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
