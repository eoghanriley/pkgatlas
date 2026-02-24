package oci

import (
	"time"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
)

// Manifest represents a Docker/OCI image manifest
type Manifest struct {
	ID           uint `gorm:"primarykey"`
	CreatedAt    time.Time
	PackageID    uint `gorm:"index"`
	Package      metadata.Package
	Digest       string `gorm:"uniqueIndex"` // "sha256:abc123..."
	MediaType    string
	Size         int64
	StorageKey   string
	ConfigDigest string          // Digest of config blob
	Layers       []ManifestLayer `gorm:"foreignKey:ManifestID"`
}

// ManifestLayer links a manifest to its layer blobs
type ManifestLayer struct {
	ID         uint `gorm:"primarykey"`
	ManifestID uint `gorm:"index"`
	BlobID     uint `gorm:"index"`
	Blob       metadata.Blob
	LayerIndex int // Order of layer (0, 1, 2, ...)
}

// Tag represents an OCI image tag
type Tag struct {
	ID             uint `gorm:"primarykey"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
	PackageID      uint `gorm:"index:idx_package_tag"`
	Package        metadata.Package
	Tag            string `gorm:"index:idx_package_tag"` // "latest", "v1.0.0"
	ManifestDigest string // Points to manifest
}

// TableName overrides to avoid pluralization issues
func (Manifest) TableName() string {
	return "oci_manifests"
}

func (ManifestLayer) TableName() string {
	return "oci_manifest_layers"
}

func (Tag) TableName() string {
	return "oci_tags"
}
