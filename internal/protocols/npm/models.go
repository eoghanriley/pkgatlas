package npm

import (
	"time"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
)

// PackageVersion represents a single published npm package version.
type PackageVersion struct {
	ID          uint `gorm:"primarykey"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
	PackageID   uint `gorm:"uniqueIndex:idx_npm_version"`
	Package     metadata.Package
	Version     string `gorm:"uniqueIndex:idx_npm_version"`
	PackageJSON string `gorm:"type:text"`
	BlobID      uint
	Blob        metadata.Blob
}

func (PackageVersion) TableName() string { return "npm_versions" }

// DistTag represents a npm dist-tag (e.g. "latest" → "1.0.0").
type DistTag struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	PackageID uint `gorm:"uniqueIndex:idx_npm_dist_tag"`
	Package   metadata.Package
	Tag       string `gorm:"uniqueIndex:idx_npm_dist_tag"`
	Version   string
}

func (DistTag) TableName() string { return "npm_dist_tags" }
