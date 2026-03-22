package artifact

import (
	"time"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
)

// Version represents a single versioned artifact file.
type Version struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time

	PackageID uint             `gorm:"uniqueIndex:idx_artifact_version"`
	Package   metadata.Package
	Version   string           `gorm:"uniqueIndex:idx_artifact_version"`
	Filename  string
	BlobID    uint
	Blob      metadata.Blob
}

func (Version) TableName() string {
	return "artifact_versions"
}
