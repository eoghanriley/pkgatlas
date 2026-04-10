package storage

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Local implements Backend using local filesystem
type Local struct {
	basePath string
	tracer   trace.Tracer
}

// NewLocal creates a new local filesystem storage backend
func NewLocal(basePath string) (*Local, error) {
	if basePath == "" {
		basePath = "./data/storage"
	}

	// Create base directory if it doesn't exist
	if err := os.MkdirAll(basePath, 0755); err != nil {
		return nil, fmt.Errorf("failed to create storage directory: %w", err)
	}

	return &Local{
		basePath: basePath,
		tracer:   otel.Tracer("storage"),
	}, nil
}

// Put stores data at the given key
func (l *Local) Put(ctx context.Context, key string, data []byte) error {
	_, span := l.tracer.Start(ctx, "storage.put")
	defer span.End()
	span.SetAttributes(
		attribute.String("storage.operation", "put"),
		attribute.String("storage.backend", "local"),
		attribute.String("storage.key", key),
		attribute.Int64("storage.size_bytes", int64(len(data))),
	)

	fullPath := filepath.Join(l.basePath, key)

	// Create parent directories
	dir := filepath.Dir(fullPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("failed to create directory: %w", err)
	}

	// Write file
	if err := os.WriteFile(fullPath, data, 0644); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("failed to write file: %w", err)
	}

	return nil
}

// Get retrieves data at the given key
func (l *Local) Get(ctx context.Context, key string) ([]byte, error) {
	_, span := l.tracer.Start(ctx, "storage.get")
	defer span.End()
	span.SetAttributes(
		attribute.String("storage.operation", "get"),
		attribute.String("storage.backend", "local"),
		attribute.String("storage.key", key),
	)

	fullPath := filepath.Join(l.basePath, key)

	data, err := os.ReadFile(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			span.SetAttributes(attribute.String("error.type", "not_found"))
			span.RecordError(err)
			span.SetStatus(codes.Error, "not_found")
			return nil, fmt.Errorf("key not found: %s", key)
		}
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to read file: %w", err)
	}

	span.SetAttributes(attribute.Int64("storage.size_bytes", int64(len(data))))
	return data, nil
}

// Delete removes data at the given key
func (l *Local) Delete(ctx context.Context, key string) error {
	_, span := l.tracer.Start(ctx, "storage.delete")
	defer span.End()
	span.SetAttributes(
		attribute.String("storage.operation", "delete"),
		attribute.String("storage.backend", "local"),
		attribute.String("storage.key", key),
	)

	fullPath := filepath.Join(l.basePath, key)

	if err := os.Remove(fullPath); err != nil {
		if os.IsNotExist(err) {
			span.SetAttributes(attribute.String("error.type", "not_found"))
			span.RecordError(err)
			span.SetStatus(codes.Error, "not_found")
			return fmt.Errorf("key not found: %s", key)
		}
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("failed to delete file: %w", err)
	}

	return nil
}

// Exists checks if a key exists
func (l *Local) Exists(ctx context.Context, key string) (bool, error) {
	_, span := l.tracer.Start(ctx, "storage.exists")
	defer span.End()
	span.SetAttributes(
		attribute.String("storage.operation", "exists"),
		attribute.String("storage.backend", "local"),
		attribute.String("storage.key", key),
	)

	fullPath := filepath.Join(l.basePath, key)

	_, err := os.Stat(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			span.SetAttributes(attribute.Bool("storage.exists", false))
			return false, nil
		}
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return false, fmt.Errorf("failed to stat file: %w", err)
	}

	span.SetAttributes(attribute.Bool("storage.exists", true))
	return true, nil
}

// List returns all keys with the given prefix
func (l *Local) List(ctx context.Context, prefix string) ([]string, error) {
	_, span := l.tracer.Start(ctx, "storage.list")
	defer span.End()
	span.SetAttributes(
		attribute.String("storage.operation", "list"),
		attribute.String("storage.backend", "local"),
		attribute.String("storage.key", prefix),
	)

	searchPath := filepath.Join(l.basePath, prefix)

	var keys []string
	err := filepath.Walk(searchPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}

		if info.IsDir() {
			return nil
		}

		// Get relative path from basePath
		relPath, err := filepath.Rel(l.basePath, path)
		if err != nil {
			return err
		}

		// Convert to forward slashes
		relPath = filepath.ToSlash(relPath)

		keys = append(keys, relPath)
		return nil
	})

	if err != nil {
		if os.IsNotExist(err) {
			span.SetAttributes(attribute.Int("storage.items_count", 0))
			return []string{}, nil
		}
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to walk directory: %w", err)
	}

	span.SetAttributes(attribute.Int("storage.items_count", len(keys)))
	return keys, nil
}

// GetReader returns a reader for streaming large files
func (l *Local) GetReader(ctx context.Context, key string) (io.ReadCloser, error) {
	_, span := l.tracer.Start(ctx, "storage.get_reader")
	defer span.End()
	span.SetAttributes(
		attribute.String("storage.operation", "get_reader"),
		attribute.String("storage.backend", "local"),
		attribute.String("storage.key", key),
	)

	fullPath := filepath.Join(l.basePath, key)

	file, err := os.Open(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			span.SetAttributes(attribute.String("error.type", "not_found"))
			span.RecordError(err)
			span.SetStatus(codes.Error, "not_found")
			return nil, fmt.Errorf("key not found: %s", key)
		}
		span.SetAttributes(attribute.String("error.type", "internal"))
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, fmt.Errorf("failed to open file: %w", err)
	}

	return file, nil
}

// PutReader stores data from a reader
func (l *Local) PutReader(ctx context.Context, key string, reader io.Reader) error {
	_, span := l.tracer.Start(ctx, "storage.put_reader")
	defer span.End()
	span.SetAttributes(
		attribute.String("storage.operation", "put_reader"),
		attribute.String("storage.backend", "local"),
		attribute.String("storage.key", key),
	)

	fullPath := filepath.Join(l.basePath, key)

	// Create parent directories
	dir := filepath.Dir(fullPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("failed to create directory: %w", err)
	}

	// Create file
	file, err := os.Create(fullPath)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("failed to create file: %w", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			slog.Warn("failed to close file", "error", err)
		}
	}()

	// Copy data
	n, err := io.Copy(file, reader)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("failed to write file: %w", err)
	}

	span.SetAttributes(attribute.Int64("storage.size_bytes", n))
	return nil
}

// Close closes the storage backend
func (l *Local) Close() error {
	return nil
}
