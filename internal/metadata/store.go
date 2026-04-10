package metadata

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Store handles core database operations
type Store interface {
	// Package operations
	GetOrCreatePackage(ctx context.Context, pkgType, name string) (*Package, error)
	GetPackage(ctx context.Context, pkgType, name string) (*Package, error)

	// Blob operations
	SaveBlob(ctx context.Context, blob *Blob) error
	GetBlob(ctx context.Context, digest string) (*Blob, error)
	BlobExists(ctx context.Context, digest string) (bool, error)

	// Stats
	IncrementDownloads(ctx context.Context, pkgType, name string) error

	// Access to underlying DB for protocol-specific operations
	DB() *gorm.DB

	Close() error
}

// Config holds database configuration
type Config struct {
	Host     string
	Port     int
	User     string
	Password string
	DBName   string
	SSLMode  string
	LogLevel string
}

type store struct {
	db     *gorm.DB
	tracer trace.Tracer
}

// New creates a new metadata store
func New(cfg Config) (Store, error) {
	dsn := fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		cfg.Host, cfg.Port, cfg.User, cfg.Password, cfg.DBName, cfg.SSLMode,
	)

	var logLevel logger.LogLevel
	switch cfg.LogLevel {
	case "silent":
		logLevel = logger.Silent
	case "error":
		logLevel = logger.Error
	case "warn":
		logLevel = logger.Warn
	case "info":
		logLevel = logger.Info
	default:
		logLevel = logger.Warn
	}

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logLevel),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	// Migrate core tables
	if err := db.AutoMigrate(&Package{}, &Blob{}); err != nil {
		return nil, fmt.Errorf("failed to migrate database: %w", err)
	}

	return &store{db: db, tracer: otel.Tracer("metadata")}, nil
}

func (s *store) GetOrCreatePackage(ctx context.Context, pkgType, name string) (*Package, error) {
	_, span := s.tracer.Start(ctx, "metadata.get_or_create_package")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.table", "packages"),
		attribute.String("package.type", pkgType),
		attribute.String("package.name", name),
	)

	var pkg Package

	result := s.db.WithContext(ctx).
		Where("type = ? AND name = ?", pkgType, name).
		First(&pkg)

	if result.Error == nil {
		span.SetAttributes(
			attribute.String("db.operation", "select"),
			attribute.Int64("package.id", int64(pkg.ID)),
		)
		return &pkg, nil
	}

	if !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(result.Error)
		span.SetStatus(codes.Error, result.Error.Error())
		return nil, result.Error
	}

	pkg = Package{
		Type:          pkgType,
		Name:          name,
		StoragePrefix: fmt.Sprintf("%s/%s", pkgType, name),
	}

	if err := s.db.WithContext(ctx).Create(&pkg).Error; err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to create package: %w", err)
	}

	span.SetAttributes(
		attribute.String("db.operation", "insert"),
		attribute.Int64("package.id", int64(pkg.ID)),
	)
	return &pkg, nil
}

func (s *store) GetPackage(ctx context.Context, pkgType, name string) (*Package, error) {
	_, span := s.tracer.Start(ctx, "metadata.get_package")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "packages"),
		attribute.String("package.type", pkgType),
		attribute.String("package.name", name),
	)

	var pkg Package

	err := s.db.WithContext(ctx).
		Where("type = ? AND name = ?", pkgType, name).
		First(&pkg).Error

	if err == gorm.ErrRecordNotFound {
		span.SetAttributes(attribute.String("error.type", "not_found"))
		span.RecordError(err)
		span.SetStatus(codes.Error, "not_found")
		return nil, fmt.Errorf("package not found: %s/%s", pkgType, name)
	}
	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to get package: %w", err)
	}

	span.SetAttributes(attribute.Int64("package.id", int64(pkg.ID)))
	return &pkg, nil
}

func (s *store) SaveBlob(ctx context.Context, blob *Blob) error {
	_, span := s.tracer.Start(ctx, "metadata.save_blob")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "upsert"),
		attribute.String("db.table", "blobs"),
		attribute.String("blob.digest", blob.Digest),
		attribute.Int64("blob.size_bytes", blob.Size),
	)

	if err := s.db.WithContext(ctx).Save(blob).Error; err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	span.SetAttributes(attribute.Int64("blob.id", int64(blob.ID)))
	return nil
}

func (s *store) GetBlob(ctx context.Context, digest string) (*Blob, error) {
	_, span := s.tracer.Start(ctx, "metadata.get_blob")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "blobs"),
		attribute.String("blob.digest", digest),
	)

	var blob Blob

	err := s.db.WithContext(ctx).
		Where("digest = ?", digest).
		First(&blob).Error

	if err == gorm.ErrRecordNotFound {
		span.SetAttributes(attribute.String("error.type", "not_found"))
		span.RecordError(err)
		span.SetStatus(codes.Error, "not_found")
		return nil, fmt.Errorf("blob not found: %s", digest)
	}
	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to get blob: %w", err)
	}

	span.SetAttributes(
		attribute.Int64("blob.id", int64(blob.ID)),
		attribute.Int64("blob.size_bytes", blob.Size),
	)
	return &blob, nil
}

func (s *store) BlobExists(ctx context.Context, digest string) (bool, error) {
	_, span := s.tracer.Start(ctx, "metadata.blob_exists")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "select"),
		attribute.String("db.table", "blobs"),
		attribute.String("blob.digest", digest),
	)

	var count int64
	err := s.db.WithContext(ctx).
		Model(&Blob{}).
		Where("digest = ?", digest).
		Count(&count).Error

	if err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return false, err
	}

	span.SetAttributes(attribute.Bool("blob.exists", count > 0))
	return count > 0, nil
}

func (s *store) IncrementDownloads(ctx context.Context, pkgType, name string) error {
	_, span := s.tracer.Start(ctx, "metadata.increment_downloads")
	defer span.End()
	span.SetAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "update"),
		attribute.String("db.table", "packages"),
		attribute.String("package.type", pkgType),
		attribute.String("package.name", name),
	)

	if err := s.db.WithContext(ctx).
		Model(&Package{}).
		Where("type = ? AND name = ?", pkgType, name).
		Update("downloads", gorm.Expr("downloads + ?", 1)).Error; err != nil {
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	return nil
}

func (s *store) DB() *gorm.DB {
	return s.db
}

func (s *store) Close() error {
	db, err := s.db.DB()
	if err != nil {
		return err
	}
	return db.Close()
}
