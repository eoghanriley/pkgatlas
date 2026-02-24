package oci

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// Store handles OCI-specific database operations
type Store struct {
	db *gorm.DB
}

// NewStore creates an OCI store
func NewStore(db *gorm.DB) (*Store, error) {
	// Migrate OCI-specific tables
	if err := db.AutoMigrate(&Manifest{}, &ManifestLayer{}, &Tag{}); err != nil {
		return nil, fmt.Errorf("failed to migrate OCI tables: %w", err)
	}

	return &Store{db: db}, nil
}

// SaveManifest saves a manifest and its layers
func (s *Store) SaveManifest(ctx context.Context, manifest *Manifest) error {
	return s.db.WithContext(ctx).Save(manifest).Error
}

// GetManifest gets a manifest by digest
func (s *Store) GetManifest(ctx context.Context, digest string) (*Manifest, error) {
	var manifest Manifest

	err := s.db.WithContext(ctx).
		Preload("Layers").
		Preload("Layers.Blob").
		Where("digest = ?", digest).
		First(&manifest).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("manifest not found: %s", digest)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get manifest: %w", err)
	}

	return &manifest, nil
}

// ManifestExists checks if a manifest exists
func (s *Store) ManifestExists(ctx context.Context, digest string) (bool, error) {
	var count int64
	err := s.db.WithContext(ctx).
		Model(&Manifest{}).
		Where("digest = ?", digest).
		Count(&count).Error

	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// SaveTag saves or updates a tag
func (s *Store) SaveTag(ctx context.Context, tag *Tag) error {
	// Check if tag exists
	var existing Tag
	result := s.db.WithContext(ctx).
		Where("package_id = ? AND tag = ?", tag.PackageID, tag.Tag).
		First(&existing)

	if result.Error == nil {
		// Update existing
		existing.ManifestDigest = tag.ManifestDigest
		return s.db.WithContext(ctx).Save(&existing).Error
	}

	// Create new
	return s.db.WithContext(ctx).Create(tag).Error
}

// GetTag gets a tag
func (s *Store) GetTag(ctx context.Context, packageID uint, tagName string) (*Tag, error) {
	var tag Tag

	err := s.db.WithContext(ctx).
		Where("package_id = ? AND tag = ?", packageID, tagName).
		First(&tag).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("tag not found: %s", tagName)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get tag: %w", err)
	}

	return &tag, nil
}

// ListTags lists all tags for a package
func (s *Store) ListTags(ctx context.Context, packageID uint) ([]*Tag, error) {
	var tags []*Tag

	err := s.db.WithContext(ctx).
		Where("package_id = ?", packageID).
		Order("created_at DESC").
		Find(&tags).Error

	if err != nil {
		return nil, fmt.Errorf("failed to list tags: %w", err)
	}

	return tags, nil
}

// DeleteTag deletes a tag
func (s *Store) DeleteTag(ctx context.Context, packageID uint, tagName string) error {
	result := s.db.WithContext(ctx).
		Where("package_id = ? AND tag = ?", packageID, tagName).
		Delete(&Tag{})

	if result.Error != nil {
		return fmt.Errorf("failed to delete tag: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("tag not found: %s", tagName)
	}

	return nil
}
