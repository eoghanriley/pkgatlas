package artifact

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

// Store handles artifact-specific database operations.
type Store struct {
	db     *gorm.DB
	tracer trace.Tracer
}

// NewStore creates an artifact store and migrates the schema.
func NewStore(db *gorm.DB) (*Store, error) {
	if err := db.AutoMigrate(&Version{}); err != nil {
		return nil, fmt.Errorf("failed to migrate artifact tables: %w", err)
	}
	return &Store{db: db, tracer: otel.Tracer("artifact")}, nil
}

// SaveVersion upserts an artifact version.
func (s *Store) SaveVersion(ctx context.Context, v *Version) error {
	_, span := s.tracer.Start(ctx, "artifact.save_version")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.table", "artifact_versions"),
		attribute.Int64("package.id", int64(v.PackageID)),
		attribute.String("artifact.version", v.Version),
		attribute.String("artifact.filename", v.Filename),
	)

	var existing Version
	result := s.db.WithContext(ctx).
		Where("package_id = ? AND version = ?", v.PackageID, v.Version).
		First(&existing)

	if result.Error == nil {
		existing.Filename = v.Filename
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
func (s *Store) GetVersion(ctx context.Context, packageID uint, version string) (*Version, error) {
	_, span := s.tracer.Start(ctx, "artifact.get_version")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "artifact_versions"),
		attribute.Int64("package.id", int64(packageID)),
		attribute.String("artifact.version", version),
	)

	var v Version
	err := s.db.WithContext(ctx).
		Preload("Blob").
		Where("package_id = ? AND version = ?", packageID, version).
		First(&v).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		span.SetAttributes(attribute.String("error.type", "not_found"))
		span.RecordError(err)
		span.SetStatus(codes.Error, "not_found")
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

// ListVersions lists all versions for a package, newest first.
func (s *Store) ListVersions(ctx context.Context, packageID uint) ([]*Version, error) {
	_, span := s.tracer.Start(ctx, "artifact.list_versions")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "artifact_versions"),
		attribute.Int64("package.id", int64(packageID)),
	)

	var versions []*Version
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
	_, span := s.tracer.Start(ctx, "artifact.delete_version")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "delete"),
		attribute.String("db.table", "artifact_versions"),
		attribute.Int64("package.id", int64(packageID)),
		attribute.String("artifact.version", version),
	)

	result := s.db.WithContext(ctx).
		Where("package_id = ? AND version = ?", packageID, version).
		Delete(&Version{})

	if result.Error != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(result.Error)
		span.SetStatus(codes.Error, result.Error.Error())
		return fmt.Errorf("failed to delete version: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		err := fmt.Errorf("version not found: %s", version)
		span.SetAttributes(attribute.String("error.type", "not_found"))
		span.RecordError(err)
		span.SetStatus(codes.Error, "not_found")
		return err
	}

	return nil
}
