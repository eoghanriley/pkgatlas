package metadata

import (
	"time"

	"gorm.io/gorm"
)

// Package represents the core information about any package/image
type Package struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt `gorm:"index"`

	Type          string `gorm:"index:idx_type_name"` // "oci", "npm", "pypi"
	Name          string `gorm:"index:idx_type_name"` // "nginx", "react"
	StoragePrefix string // "oci/nginx", "npm/react"
	Downloads     int64  `gorm:"default:0"`
}

// Blob represents a single file/layer (shared across protocols)
type Blob struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	PackageID uint `gorm:"index"`
	Package   Package

	Digest     string `gorm:"uniqueIndex"` // "sha256:abc123..."
	Size       int64
	StorageKey string
	MediaType  string
}
