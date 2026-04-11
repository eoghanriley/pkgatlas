package npm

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

// Store handles npm-specific database operations.
type Store struct {
	db     *gorm.DB
	tracer trace.Tracer
}

// NewStore creates an npm store and migrates the schema.
func NewStore(db *gorm.DB) (*Store, error) {
	if err := db.AutoMigrate(&PackageVersion{}, &DistTag{}); err != nil {
		return nil, fmt.Errorf("failed to migrate npm tables: %w", err)
	}
	return &Store{db: db, tracer: otel.Tracer("npm")}, nil
}

// SaveVersion upserts an npm package version.
func (s *Store) SaveVersion(ctx context.Context, v *PackageVersion) error {
	_, span := s.tracer.Start(ctx, "npm.save_version")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.table", "npm_versions"),
		attribute.Int64("package.id", int64(v.PackageID)),
		attribute.String("npm.version", v.Version),
	)

	var existing PackageVersion
	result := s.db.WithContext(ctx).
		Where("package_id = ? AND version = ?", v.PackageID, v.Version).
		First(&existing)

	if result.Error == nil {
		existing.PackageJSON = v.PackageJSON
		existing.BlobID = v.BlobID
		if err := s.db.WithContext(ctx).Save(&existing).Error; err != nil {
			span.SetAttributes(attribute.String("error.type", "internal"))
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return err
		}
		span.SetAttributes(attribute.String("db.operation", "update"))
		return nil
	}

	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		if err := s.db.WithContext(ctx).Create(v).Error; err != nil {
			span.SetAttributes(attribute.String("error.type", "internal"))
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return err
		}
		span.SetAttributes(attribute.String("db.operation", "insert"))
		return nil
	}

	span.SetAttributes(attribute.String("error.type", "internal"))
	span.RecordError(result.Error)
	span.SetStatus(codes.Error, result.Error.Error())
	return result.Error
}

// GetVersion retrieves a version by package ID and version string.
func (s *Store) GetVersion(ctx context.Context, packageID uint, version string) (*PackageVersion, error) {
	_, span := s.tracer.Start(ctx, "npm.get_version")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "npm_versions"),
		attribute.Int64("package.id", int64(packageID)),
		attribute.String("npm.version", version),
	)

	var v PackageVersion
	err := s.db.WithContext(ctx).
		Preload("Blob").
		Where("package_id = ? AND version = ?", packageID, version).
		First(&v).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		span.SetAttributes(attribute.Bool("version.found", false))
		return nil, fmt.Errorf("version not found: %s", version)
	}
	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to get version: %w", err)
	}

	span.SetAttributes(attribute.Int64("blob.id", int64(v.BlobID)))
	return &v, nil
}

// ListVersions returns all versions for a package, newest first.
func (s *Store) ListVersions(ctx context.Context, packageID uint) ([]*PackageVersion, error) {
	_, span := s.tracer.Start(ctx, "npm.list_versions")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "npm_versions"),
		attribute.Int64("package.id", int64(packageID)),
	)

	var versions []*PackageVersion
	err := s.db.WithContext(ctx).
		Preload("Blob").
		Where("package_id = ?", packageID).
		Order("created_at DESC").
		Find(&versions).Error

	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to list versions: %w", err)
	}

	span.SetAttributes(attribute.Int("versions.count", len(versions)))
	return versions, nil
}

// DeleteVersion deletes a version record.
func (s *Store) DeleteVersion(ctx context.Context, packageID uint, version string) error {
	_, span := s.tracer.Start(ctx, "npm.delete_version")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "delete"),
		attribute.String("db.table", "npm_versions"),
		attribute.Int64("package.id", int64(packageID)),
		attribute.String("npm.version", version),
	)

	result := s.db.WithContext(ctx).
		Where("package_id = ? AND version = ?", packageID, version).
		Delete(&PackageVersion{})

	if result.Error != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(result.Error)
		span.SetStatus(codes.Error, result.Error.Error())
		return fmt.Errorf("failed to delete version: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		span.SetAttributes(attribute.Bool("version.found", false))
		return fmt.Errorf("version not found: %s", version)
	}

	return nil
}

// SaveDistTag upserts a dist-tag.
func (s *Store) SaveDistTag(ctx context.Context, t *DistTag) error {
	_, span := s.tracer.Start(ctx, "npm.save_dist_tag")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.table", "npm_dist_tags"),
		attribute.Int64("package.id", int64(t.PackageID)),
		attribute.String("npm.tag", t.Tag),
		attribute.String("npm.version", t.Version),
	)

	var existing DistTag
	result := s.db.WithContext(ctx).
		Where("package_id = ? AND tag = ?", t.PackageID, t.Tag).
		First(&existing)

	if result.Error == nil {
		existing.Version = t.Version
		if err := s.db.WithContext(ctx).Save(&existing).Error; err != nil {
			span.SetAttributes(attribute.String("error.type", "internal"))
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return err
		}
		span.SetAttributes(
			attribute.String("db.operation", "update"),
			attribute.Int64("dist_tag.id", int64(existing.ID)),
		)
		return nil
	}

	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		if err := s.db.WithContext(ctx).Create(t).Error; err != nil {
			span.SetAttributes(attribute.String("error.type", "internal"))
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return err
		}
		span.SetAttributes(
			attribute.String("db.operation", "insert"),
			attribute.Int64("dist_tag.id", int64(t.ID)),
		)
		return nil
	}

	span.SetAttributes(attribute.String("error.type", "internal"))
	span.RecordError(result.Error)
	span.SetStatus(codes.Error, result.Error.Error())
	return result.Error
}

// GetDistTag retrieves a dist-tag by package ID and tag name.
func (s *Store) GetDistTag(ctx context.Context, packageID uint, tag string) (*DistTag, error) {
	_, span := s.tracer.Start(ctx, "npm.get_dist_tag")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "npm_dist_tags"),
		attribute.Int64("package.id", int64(packageID)),
		attribute.String("npm.tag", tag),
	)

	var t DistTag
	err := s.db.WithContext(ctx).
		Where("package_id = ? AND tag = ?", packageID, tag).
		First(&t).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		span.SetAttributes(attribute.Bool("dist_tag.found", false))
		return nil, fmt.Errorf("dist-tag not found: %s", tag)
	}
	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to get dist-tag: %w", err)
	}

	span.SetAttributes(
		attribute.Int64("dist_tag.id", int64(t.ID)),
		attribute.String("npm.version", t.Version),
	)
	return &t, nil
}

// ListDistTags returns all dist-tags for a package.
func (s *Store) ListDistTags(ctx context.Context, packageID uint) ([]*DistTag, error) {
	_, span := s.tracer.Start(ctx, "npm.list_dist_tags")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "npm_dist_tags"),
		attribute.Int64("package.id", int64(packageID)),
	)

	var tags []*DistTag
	err := s.db.WithContext(ctx).
		Where("package_id = ?", packageID).
		Find(&tags).Error

	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to list dist-tags: %w", err)
	}

	span.SetAttributes(attribute.Int("dist_tags.count", len(tags)))
	return tags, nil
}

// DeleteDistTag deletes a dist-tag.
func (s *Store) DeleteDistTag(ctx context.Context, packageID uint, tag string) error {
	_, span := s.tracer.Start(ctx, "npm.delete_dist_tag")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "delete"),
		attribute.String("db.table", "npm_dist_tags"),
		attribute.Int64("package.id", int64(packageID)),
		attribute.String("npm.tag", tag),
	)

	result := s.db.WithContext(ctx).
		Where("package_id = ? AND tag = ?", packageID, tag).
		Delete(&DistTag{})

	if result.Error != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(result.Error)
		span.SetStatus(codes.Error, result.Error.Error())
		return fmt.Errorf("failed to delete dist-tag: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		span.SetAttributes(attribute.Bool("dist_tag.found", false))
		return fmt.Errorf("dist-tag not found: %s", tag)
	}

	return nil
}
