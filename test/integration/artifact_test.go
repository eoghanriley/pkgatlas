//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/protocols/artifact/artifact_handler"
	"github.com/eoghanriley/pkgatlas/internal/storage"
	"github.com/gin-gonic/gin"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"context"
)

func TestArtifactLifecycle(t *testing.T) {
	ctx := context.Background()

	// Start a Postgres container
	pgContainer, err := postgres.Run(ctx,
		"postgres:18-alpine",
		postgres.WithDatabase("pkgatlas"),
		postgres.WithUsername("pkgatlas"),
		postgres.WithPassword("pkgatlas"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("failed to start postgres container: %v", err)
	}
	t.Cleanup(func() {
		if err := pgContainer.Terminate(ctx); err != nil {
			t.Errorf("failed to terminate postgres container: %v", err)
		}
	})

	host, err := pgContainer.Host(ctx)
	if err != nil {
		t.Fatalf("failed to get postgres host: %v", err)
	}
	port, err := pgContainer.MappedPort(ctx, "5432")
	if err != nil {
		t.Fatalf("failed to get postgres port: %v", err)
	}

	meta, err := metadata.New(metadata.Config{
		Host:     host,
		Port:     port.Int(),
		User:     "pkgatlas",
		Password: "pkgatlas",
		DBName:   "pkgatlas",
		SSLMode:  "disable",
		LogLevel: "silent",
	})
	if err != nil {
		t.Fatalf("failed to connect to database: %v", err)
	}
	t.Cleanup(func() {
		if err := meta.Close(); err != nil {
			t.Errorf("failed to close metadata store: %v", err)
		}
	})

	stor, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	gin.SetMode(gin.TestMode)
	handler, err := artifact_handler.NewHandler(stor, meta)
	if err != nil {
		t.Fatalf("failed to create artifact handler: %v", err)
	}
	router := gin.New()
	handler.RegisterRoutes(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	client := srv.Client()
	base := srv.URL
	name := "myorg/mytool"
	version := "1.0.0"
	filename := "mytool-1.0.0.tar.gz"
	artifactData := []byte("fake artifact binary content")
	artifactDigest := digest(artifactData)
	artifactURL := fmt.Sprintf("%s/artifacts/%s/%s/%s", base, name, version, filename)

	// ---- 1. Upload ----
	req := newReq(t, http.MethodPut, artifactURL, bytes.NewReader(artifactData))
	req.Header.Set("Content-Type", "application/octet-stream")
	resp := mustDo(t, client, req)
	assertStatus(t, resp, http.StatusCreated)
	if got := resp.Header.Get("X-Artifact-Digest"); got != artifactDigest {
		t.Errorf("upload: digest header mismatch: expected %q, got %q", artifactDigest, got)
	}
	if got := resp.Header.Get("Location"); got != fmt.Sprintf("/artifacts/%s/%s/%s", name, version, filename) {
		t.Errorf("upload: unexpected Location header: %q", got)
	}

	// ---- 2. HEAD ----
	resp = mustDo(t, client, newReq(t, http.MethodHead, artifactURL, nil))
	assertStatus(t, resp, http.StatusOK)
	if got := resp.Header.Get("X-Artifact-Digest"); got != artifactDigest {
		t.Errorf("head: digest header mismatch: expected %q, got %q", artifactDigest, got)
	}
	if got := resp.Header.Get("Content-Length"); got != fmt.Sprintf("%d", len(artifactData)) {
		t.Errorf("head: expected Content-Length %d, got %q", len(artifactData), got)
	}

	// ---- 3. List versions ----
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/artifacts/%s/versions", base, name), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	var listResp struct {
		Name     string `json:"name"`
		Versions []struct {
			Version  string `json:"version"`
			Filename string `json:"filename"`
			Size     int64  `json:"size"`
			Digest   string `json:"digest"`
		} `json:"versions"`
	}
	if err := json.NewDecoder(bytes.NewReader(readBody(t, resp))).Decode(&listResp); err != nil {
		t.Fatalf("list: failed to decode response: %v", err)
	}
	if listResp.Name != name {
		t.Errorf("list: expected name %q, got %q", name, listResp.Name)
	}
	if len(listResp.Versions) != 1 {
		t.Fatalf("list: expected 1 version, got %d", len(listResp.Versions))
	}
	if listResp.Versions[0].Version != version {
		t.Errorf("list: expected version %q, got %q", version, listResp.Versions[0].Version)
	}
	if listResp.Versions[0].Filename != filename {
		t.Errorf("list: expected filename %q, got %q", filename, listResp.Versions[0].Filename)
	}
	if listResp.Versions[0].Digest != artifactDigest {
		t.Errorf("list: digest mismatch")
	}
	if listResp.Versions[0].Size != int64(len(artifactData)) {
		t.Errorf("list: size mismatch")
	}

	// ---- 4. Download ----
	resp = mustDo(t, client, newReq(t, http.MethodGet, artifactURL, nil))
	assertStatus(t, resp, http.StatusOK)
	if got := resp.Header.Get("X-Artifact-Digest"); got != artifactDigest {
		t.Errorf("download: digest header mismatch")
	}
	if got := readBody(t, resp); !bytes.Equal(got, artifactData) {
		t.Errorf("download: body does not match uploaded data")
	}

	// ---- 5. Delete ----
	resp = mustDo(t, client, newReq(t, http.MethodDelete, artifactURL, nil))
	assertStatus(t, resp, http.StatusNoContent)

	// ---- 6. Confirm deleted ----
	resp = mustDo(t, client, newReq(t, http.MethodHead, artifactURL, nil))
	assertStatus(t, resp, http.StatusNotFound)
}

func TestArtifactMultiSegmentName(t *testing.T) {
	ctx := context.Background()

	pgContainer, err := postgres.Run(ctx,
		"postgres:18-alpine",
		postgres.WithDatabase("pkgatlas"),
		postgres.WithUsername("pkgatlas"),
		postgres.WithPassword("pkgatlas"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("failed to start postgres container: %v", err)
	}
	t.Cleanup(func() { pgContainer.Terminate(ctx) })

	host, err := pgContainer.Host(ctx)
	if err != nil {
		t.Fatalf("failed to get postgres host: %v", err)
	}
	port, err := pgContainer.MappedPort(ctx, "5432")
	if err != nil {
		t.Fatalf("failed to get postgres port: %v", err)
	}

	meta, err := metadata.New(metadata.Config{
		Host:     host,
		Port:     port.Int(),
		User:     "pkgatlas",
		Password: "pkgatlas",
		DBName:   "pkgatlas",
		SSLMode:  "disable",
		LogLevel: "silent",
	})
	if err != nil {
		t.Fatalf("failed to connect to database: %v", err)
	}
	t.Cleanup(func() { meta.Close() })

	stor, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	gin.SetMode(gin.TestMode)
	handler, err := artifact_handler.NewHandler(stor, meta)
	if err != nil {
		t.Fatalf("failed to create artifact handler: %v", err)
	}
	router := gin.New()
	handler.RegisterRoutes(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	client := srv.Client()
	base := srv.URL

	// Deeply nested name: team/project/component
	artifactURL := fmt.Sprintf("%s/artifacts/team/project/component/2.0.0/component.bin", base)
	data := []byte("deeply nested artifact")

	req := newReq(t, http.MethodPut, artifactURL, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/octet-stream")
	resp := mustDo(t, client, req)
	assertStatus(t, resp, http.StatusCreated)

	resp = mustDo(t, client, newReq(t, http.MethodGet, artifactURL, nil))
	assertStatus(t, resp, http.StatusOK)
	if got := readBody(t, resp); !bytes.Equal(got, data) {
		t.Errorf("download: body does not match uploaded data")
	}
}

func TestArtifactNotFound(t *testing.T) {
	ctx := context.Background()

	pgContainer, err := postgres.Run(ctx,
		"postgres:18-alpine",
		postgres.WithDatabase("pkgatlas"),
		postgres.WithUsername("pkgatlas"),
		postgres.WithPassword("pkgatlas"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("failed to start postgres container: %v", err)
	}
	t.Cleanup(func() { pgContainer.Terminate(ctx) })

	host, err := pgContainer.Host(ctx)
	if err != nil {
		t.Fatalf("failed to get postgres host: %v", err)
	}
	port, err := pgContainer.MappedPort(ctx, "5432")
	if err != nil {
		t.Fatalf("failed to get postgres port: %v", err)
	}

	meta, err := metadata.New(metadata.Config{
		Host:     host,
		Port:     port.Int(),
		User:     "pkgatlas",
		Password: "pkgatlas",
		DBName:   "pkgatlas",
		SSLMode:  "disable",
		LogLevel: "silent",
	})
	if err != nil {
		t.Fatalf("failed to connect to database: %v", err)
	}
	t.Cleanup(func() { meta.Close() })

	stor, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	gin.SetMode(gin.TestMode)
	handler, err := artifact_handler.NewHandler(stor, meta)
	if err != nil {
		t.Fatalf("failed to create artifact handler: %v", err)
	}
	router := gin.New()
	handler.RegisterRoutes(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	client := srv.Client()
	base := srv.URL

	resp := mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/artifacts/nonexistent/1.0.0/file.tar.gz", base), nil,
	))
	assertStatus(t, resp, http.StatusNotFound)

	resp = mustDo(t, client, newReq(t, http.MethodHead,
		fmt.Sprintf("%s/artifacts/nonexistent/1.0.0/file.tar.gz", base), nil,
	))
	assertStatus(t, resp, http.StatusNotFound)
}
