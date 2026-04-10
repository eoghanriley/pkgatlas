package oci

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"
)

// Store handles OCI-specific database operations
type Store struct {
	db     *gorm.DB
	tracer trace.Tracer
}

// NewStore creates an OCI store
func NewStore(db *gorm.DB) (*Store, error) {
	// Migrate OCI-specific tables
	if err := db.AutoMigrate(&Manifest{}, &ManifestLayer{}, &Tag{}); err != nil {
		return nil, fmt.Errorf("failed to migrate OCI tables: %w", err)
	}

	return &Store{db: db, tracer: otel.Tracer("oci")}, nil
}

// SaveManifest saves a manifest and its layers
func (s *Store) SaveManifest(ctx context.Context, manifest *Manifest) error {
	_, span := s.tracer.Start(ctx, "oci.save_manifest")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "upsert"),
		attribute.String("db.table", "oci_manifests"),
		attribute.Int64("package.id", int64(manifest.PackageID)),
		attribute.String("manifest.digest", manifest.Digest),
		attribute.Int64("manifest.size_bytes", manifest.Size),
	)

	if err := s.db.WithContext(ctx).Save(manifest).Error; err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	span.SetAttributes(attribute.Int64("manifest.id", int64(manifest.ID)))
	return nil
}

// GetManifest gets a manifest by digest
func (s *Store) GetManifest(ctx context.Context, digest string) (*Manifest, error) {
	_, span := s.tracer.Start(ctx, "oci.get_manifest")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "oci_manifests"),
		attribute.String("manifest.digest", digest),
	)

	var manifest Manifest

	err := s.db.WithContext(ctx).
		Preload("Layers").
		Preload("Layers.Blob").
		Where("digest = ?", digest).
		First(&manifest).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		span.SetAttributes(attribute.String("error.type", "not_found"))
		span.RecordError(err)
		span.SetStatus(codes.Error, "not_found")
		return nil, fmt.Errorf("manifest not found: %s", digest)
	}
	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to get manifest: %w", err)
	}

	span.SetAttributes(
		attribute.Int64("manifest.id", int64(manifest.ID)),
		attribute.Int64("package.id", int64(manifest.PackageID)),
		attribute.Int64("manifest.size_bytes", manifest.Size),
	)
	return &manifest, nil
}

// ManifestExists checks if a manifest exists
func (s *Store) ManifestExists(ctx context.Context, digest string) (bool, error) {
	_, span := s.tracer.Start(ctx, "oci.manifest_exists")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "oci_manifests"),
		attribute.String("manifest.digest", digest),
	)

	var count int64
	err := s.db.WithContext(ctx).
		Model(&Manifest{}).
		Where("digest = ?", digest).
		Count(&count).Error

	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return false, err
	}

	span.SetAttributes(attribute.Bool("manifest.exists", count > 0))
	return count > 0, nil
}

// SaveTag saves or updates a tag
func (s *Store) SaveTag(ctx context.Context, tag *Tag) error {
	_, span := s.tracer.Start(ctx, "oci.save_tag")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.table", "oci_tags"),
		attribute.Int64("package.id", int64(tag.PackageID)),
		attribute.String("tag.name", tag.Tag),
		attribute.String("manifest.digest", tag.ManifestDigest),
	)

	// Check if tag exists
	var existing Tag
	result := s.db.WithContext(ctx).
		Where("package_id = ? AND tag = ?", tag.PackageID, tag.Tag).
		First(&existing)

	if result.Error == nil {
		// Update existing
		existing.ManifestDigest = tag.ManifestDigest
		if err := s.db.WithContext(ctx).Save(&existing).Error; err != nil {
			span.SetAttributes(attribute.String("error.type", "internal"))
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return err
		}
		span.SetAttributes(
			attribute.String("db.operation", "update"),
			attribute.Int64("tag.id", int64(existing.ID)),
		)
		return nil
	}

	if !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(result.Error)
		span.SetStatus(codes.Error, result.Error.Error())
		return result.Error
	}

	// Create new
	if err := s.db.WithContext(ctx).Create(tag).Error; err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	span.SetAttributes(
		attribute.String("db.operation", "insert"),
		attribute.Int64("tag.id", int64(tag.ID)),
	)
	return nil
}

// GetTag gets a tag
func (s *Store) GetTag(ctx context.Context, packageID uint, tagName string) (*Tag, error) {
	_, span := s.tracer.Start(ctx, "oci.get_tag")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "oci_tags"),
		attribute.Int64("package.id", int64(packageID)),
		attribute.String("tag.name", tagName),
	)

	var tag Tag

	err := s.db.WithContext(ctx).
		Where("package_id = ? AND tag = ?", packageID, tagName).
		First(&tag).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		span.SetAttributes(attribute.String("error.type", "not_found"))
		span.RecordError(err)
		span.SetStatus(codes.Error, "not_found")
		return nil, fmt.Errorf("tag not found: %s", tagName)
	}
	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to get tag: %w", err)
	}

	span.SetAttributes(
		attribute.Int64("tag.id", int64(tag.ID)),
		attribute.String("manifest.digest", tag.ManifestDigest),
	)
	return &tag, nil
}

// ListTags lists all tags for a package
func (s *Store) ListTags(ctx context.Context, packageID uint) ([]*Tag, error) {
	_, span := s.tracer.Start(ctx, "oci.list_tags")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "oci_tags"),
		attribute.Int64("package.id", int64(packageID)),
	)

	var tags []*Tag

	err := s.db.WithContext(ctx).
		Where("package_id = ?", packageID).
		Order("created_at DESC").
		Find(&tags).Error

	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to list tags: %w", err)
	}

	span.SetAttributes(attribute.Int("tags.count", len(tags)))
	return tags, nil
}

// DeleteTag deletes a tag
func (s *Store) DeleteTag(ctx context.Context, packageID uint, tagName string) error {
	_, span := s.tracer.Start(ctx, "oci.delete_tag")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "delete"),
		attribute.String("db.table", "oci_tags"),
		attribute.Int64("package.id", int64(packageID)),
		attribute.String("tag.name", tagName),
	)

	result := s.db.WithContext(ctx).
		Where("package_id = ? AND tag = ?", packageID, tagName).
		Delete(&Tag{})

	if result.Error != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(result.Error)
		span.SetStatus(codes.Error, result.Error.Error())
		return fmt.Errorf("failed to delete tag: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		err := fmt.Errorf("tag not found: %s", tagName)
		span.SetAttributes(attribute.String("error.type", "not_found"))
		span.RecordError(err)
		span.SetStatus(codes.Error, "not_found")
		return err
	}

	return nil
}
