package storage

import (
	"context"
	"fmt"
)

// Backend defines the interface for blob storage
type Backend interface {
	// Put stores data at the given key
	Put(ctx context.Context, key string, data []byte) error

	// Get retrieves data at the given key
	Get(ctx context.Context, key string) ([]byte, error)

	// Delete removes data at the given key
	Delete(ctx context.Context, key string) error

	// Exists checks if a key exists
	Exists(ctx context.Context, key string) (bool, error)

	// List returns all keys with the given prefix
	List(ctx context.Context, prefix string) ([]string, error)

	// Close closes the storage backend
	Close() error
}

// Config holds storage configuration
type Config struct {
	Type string // "local", "s3", "gcs"

	// Local storage
	LocalPath string

	// S3 storage (future)
	S3Bucket   string
	S3Region   string
	S3Endpoint string // For MinIO

	// GCS storage (future)
	GCSBucket string
}

// New creates a new storage backend based on config
func New(cfg Config) (Backend, error) {
	switch cfg.Type {
	case "local", "":
		return NewLocal(cfg.LocalPath)
	case "s3":
		return nil, fmt.Errorf("s3 storage not implemented yet")
	case "gcs":
		return nil, fmt.Errorf("GCS storage not implemented yet")
	default:
		return nil, fmt.Errorf("unknown storage type: %s", cfg.Type)
	}
}
