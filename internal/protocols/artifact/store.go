package artifact

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// Store handles artifact-specific database operations.
type Store struct {
	db *gorm.DB
}

// NewStore creates an artifact store and migrates the schema.
func NewStore(db *gorm.DB) (*Store, error) {
	if err := db.AutoMigrate(&Version{}); err != nil {
		return nil, fmt.Errorf("failed to migrate artifact tables: %w", err)
	}
	return &Store{db: db}, nil
}

// SaveVersion upserts an artifact version.
func (s *Store) SaveVersion(ctx context.Context, v *Version) error {
	var existing Version
	result := s.db.WithContext(ctx).
		Where("package_id = ? AND version = ?", v.PackageID, v.Version).
		First(&existing)

	if result.Error == nil {
		existing.Filename = v.Filename
		existing.BlobID = v.BlobID
		return s.db.WithContext(ctx).Save(&existing).Error
	}
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return s.db.WithContext(ctx).Create(v).Error
	}
	return result.Error
}

// GetVersion retrieves a version by package ID and version string.
func (s *Store) GetVersion(ctx context.Context, packageID uint, version string) (*Version, error) {
	var v Version
	err := s.db.WithContext(ctx).
		Preload("Blob").
		Where("package_id = ? AND version = ?", packageID, version).
		First(&v).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("version not found: %s", version)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get version: %w", err)
	}
	return &v, nil
}

// ListVersions lists all versions for a package, newest first.
func (s *Store) ListVersions(ctx context.Context, packageID uint) ([]*Version, error) {
	var versions []*Version
	err := s.db.WithContext(ctx).
		Preload("Blob").
		Where("package_id = ?", packageID).
		Order("created_at DESC").
		Find(&versions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list versions: %w", err)
	}
	return versions, nil
}

// DeleteVersion deletes a version record.
func (s *Store) DeleteVersion(ctx context.Context, packageID uint, version string) error {
	result := s.db.WithContext(ctx).
		Where("package_id = ? AND version = ?", packageID, version).
		Delete(&Version{})
	if result.Error != nil {
		return fmt.Errorf("failed to delete version: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("version not found: %s", version)
	}
	return nil
}
