//go:build integration

package integration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/protocols/npm/npm_handler"
	"github.com/eoghanriley/pkgatlas/internal/storage"
	"github.com/gin-gonic/gin"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// newNPMServer spins up a postgres container, connects the metadata store,
// wires up a local storage backend, and returns a running httptest.Server.
func newNPMServer(t *testing.T) *httptest.Server {
	t.Helper()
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
	handler, err := npm_handler.NewHandler(stor, meta)
	if err != nil {
		t.Fatalf("failed to create npm handler: %v", err)
	}
	router := gin.New()
	handler.RegisterRoutes(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

// makeTarball builds a minimal .tgz containing a package.json for the given
// package name and version. Returns the raw bytes.
func makeTarball(t *testing.T, pkgName, version string) []byte {
	t.Helper()

	pkgJSON := fmt.Sprintf(`{"name":%q,"version":%q,"main":"index.js","license":"MIT"}`, pkgName, version)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	hdr := &tar.Header{
		Name: "package/package.json",
		Mode: 0o644,
		Size: int64(len(pkgJSON)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar write header: %v", err)
	}
	if _, err := tw.Write([]byte(pkgJSON)); err != nil {
		t.Fatalf("tar write body: %v", err)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// publishBody builds the JSON payload that npm sends for a publish request.
func publishBody(t *testing.T, pkgName, version string, tarball []byte) []byte {
	t.Helper()

	baseName := pkgName
	if idx := len(pkgName) - len("/"); idx > 0 {
		for i := len(pkgName) - 1; i >= 0; i-- {
			if pkgName[i] == '/' {
				baseName = pkgName[i+1:]
				break
			}
		}
	}
	filename := fmt.Sprintf("%s-%s.tgz", baseName, version)
	shasum := fmt.Sprintf("%x", sha256.Sum256(tarball))

	body := map[string]interface{}{
		"name":        pkgName,
		"description": "integration test package",
		"dist-tags":   map[string]string{"latest": version},
		"versions": map[string]interface{}{
			version: map[string]interface{}{
				"name":    pkgName,
				"version": version,
				"dist":    map[string]string{"tarball": "", "shasum": shasum},
			},
		},
		"_attachments": map[string]interface{}{
			filename: map[string]interface{}{
				"content_type": "application/octet-stream",
				"data":         base64.StdEncoding.EncodeToString(tarball),
				"length":       len(tarball),
			},
		},
	}

	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("failed to marshal publish body: %v", err)
	}
	return b
}

func TestNPMLifecycle(t *testing.T) {
	srv := newNPMServer(t)
	base := srv.URL
	client := srv.Client()

	org := "acme"
	pkg := "hello"
	version := "1.0.0"
	tarball := makeTarball(t, pkg, version)
	filename := fmt.Sprintf("%s-%s.tgz", pkg, version)

	// ---- 1. Publish ----
	req := newReq(t, http.MethodPut,
		fmt.Sprintf("%s/npm/%s/%s", base, org, pkg),
		bytes.NewReader(publishBody(t, pkg, version, tarball)),
	)
	req.Header.Set("Content-Type", "application/json")
	resp := mustDo(t, client, req)
	assertStatus(t, resp, http.StatusCreated)

	// ---- 2. Fetch package metadata ----
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/%s/%s", base, org, pkg), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	var meta map[string]interface{}
	if err := json.NewDecoder(bytes.NewReader(readBody(t, resp))).Decode(&meta); err != nil {
		t.Fatalf("fetch package: decode: %v", err)
	}
	if meta["name"] != pkg {
		t.Errorf("fetch package: name = %q, want %q", meta["name"], pkg)
	}
	versions, ok := meta["versions"].(map[string]interface{})
	if !ok || versions[version] == nil {
		t.Fatalf("fetch package: version %q not in response", version)
	}

	// ---- 3. Fetch specific version ----
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/%s/%s/%s", base, org, pkg, version), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	var versionMeta map[string]interface{}
	if err := json.NewDecoder(bytes.NewReader(readBody(t, resp))).Decode(&versionMeta); err != nil {
		t.Fatalf("fetch version: decode: %v", err)
	}
	if versionMeta["version"] != version {
		t.Errorf("fetch version: version = %q, want %q", versionMeta["version"], version)
	}

	// ---- 4. Download tarball and verify SHA256 ----
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/%s/%s/-/%s", base, org, pkg, filename), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	downloaded := readBody(t, resp)
	wantSHA := fmt.Sprintf("sha256:%x", sha256.Sum256(tarball))
	gotSHA := fmt.Sprintf("sha256:%x", sha256.Sum256(downloaded))
	if wantSHA != gotSHA {
		t.Errorf("tarball SHA mismatch: want %s, got %s", wantSHA, gotSHA)
	}
}

func TestNPMScopedPackage(t *testing.T) {
	srv := newNPMServer(t)
	base := srv.URL
	client := srv.Client()

	org := "acme"
	pkg := "@clerk/nextjs"
	version := "5.0.0"
	tarball := makeTarball(t, pkg, version)
	filename := fmt.Sprintf("nextjs-%s.tgz", version)

	// Publish
	req := newReq(t, http.MethodPut,
		fmt.Sprintf("%s/npm/%s/%s", base, org, pkg),
		bytes.NewReader(publishBody(t, pkg, version, tarball)),
	)
	req.Header.Set("Content-Type", "application/json")
	resp := mustDo(t, client, req)
	assertStatus(t, resp, http.StatusCreated)

	// Fetch metadata
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/%s/%s", base, org, pkg), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	var meta map[string]interface{}
	if err := json.NewDecoder(bytes.NewReader(readBody(t, resp))).Decode(&meta); err != nil {
		t.Fatalf("decode: %v", err)
	}
	versions, ok := meta["versions"].(map[string]interface{})
	if !ok || versions[version] == nil {
		t.Fatalf("version %q not in response", version)
	}

	// Download tarball
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/%s/%s/-/%s", base, org, pkg, filename), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	downloaded := readBody(t, resp)
	if !bytes.Equal(downloaded, tarball) {
		t.Error("downloaded tarball does not match uploaded")
	}
}

func TestNPMDistTags(t *testing.T) {
	srv := newNPMServer(t)
	base := srv.URL
	client := srv.Client()

	org := "acme"
	pkg := "mylib"
	version := "2.0.0"
	tarball := makeTarball(t, pkg, version)

	// Publish (sets "latest" dist-tag)
	req := newReq(t, http.MethodPut,
		fmt.Sprintf("%s/npm/%s/%s", base, org, pkg),
		bytes.NewReader(publishBody(t, pkg, version, tarball)),
	)
	req.Header.Set("Content-Type", "application/json")
	resp := mustDo(t, client, req)
	assertStatus(t, resp, http.StatusCreated)

	// List dist-tags — should have "latest"
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/%s/-/package/%s/dist-tags", base, org, pkg), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	var tags map[string]string
	if err := json.NewDecoder(bytes.NewReader(readBody(t, resp))).Decode(&tags); err != nil {
		t.Fatalf("decode dist-tags: %v", err)
	}
	if tags["latest"] != version {
		t.Errorf("dist-tags: latest = %q, want %q", tags["latest"], version)
	}

	// Set "next" tag
	req = newReq(t, http.MethodPut,
		fmt.Sprintf("%s/npm/%s/-/package/%s/dist-tags/next", base, org, pkg),
		bytes.NewReader([]byte(fmt.Sprintf("%q", version))),
	)
	req.Header.Set("Content-Type", "application/json")
	resp = mustDo(t, client, req)
	assertStatus(t, resp, http.StatusOK)

	// Get "next" tag
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/%s/-/package/%s/dist-tags/next", base, org, pkg), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	var tagResp map[string]string
	if err := json.NewDecoder(bytes.NewReader(readBody(t, resp))).Decode(&tagResp); err != nil {
		t.Fatalf("decode get dist-tag: %v", err)
	}
	if tagResp["next"] != version {
		t.Errorf("get dist-tag: next = %q, want %q", tagResp["next"], version)
	}

	// Delete "next" tag
	resp = mustDo(t, client, newReq(t, http.MethodDelete,
		fmt.Sprintf("%s/npm/%s/-/package/%s/dist-tags/next", base, org, pkg), nil,
	))
	assertStatus(t, resp, http.StatusNoContent)

	// Confirm "next" is gone
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/%s/-/package/%s/dist-tags/next", base, org, pkg), nil,
	))
	assertStatus(t, resp, http.StatusNotFound)
}

func TestNPMOrgIsolation(t *testing.T) {
	srv := newNPMServer(t)
	base := srv.URL
	client := srv.Client()

	pkg := "shared-lib"
	version := "1.0.0"

	// Publish under org "alpha"
	tarballA := makeTarball(t, pkg, version)
	req := newReq(t, http.MethodPut,
		fmt.Sprintf("%s/npm/alpha/%s", base, pkg),
		bytes.NewReader(publishBody(t, pkg, version, tarballA)),
	)
	req.Header.Set("Content-Type", "application/json")
	resp := mustDo(t, client, req)
	assertStatus(t, resp, http.StatusCreated)

	// Package should not be visible under org "beta"
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/beta/%s", base, pkg), nil,
	))
	assertStatus(t, resp, http.StatusNotFound)

	// Publish under org "beta"
	tarballB := makeTarball(t, pkg, version)
	req = newReq(t, http.MethodPut,
		fmt.Sprintf("%s/npm/beta/%s", base, pkg),
		bytes.NewReader(publishBody(t, pkg, version, tarballB)),
	)
	req.Header.Set("Content-Type", "application/json")
	resp = mustDo(t, client, req)
	assertStatus(t, resp, http.StatusCreated)

	// Both orgs independently resolvable
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/alpha/%s", base, pkg), nil,
	))
	assertStatus(t, resp, http.StatusOK)

	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/beta/%s", base, pkg), nil,
	))
	assertStatus(t, resp, http.StatusOK)
}

func TestNPMNotFound(t *testing.T) {
	srv := newNPMServer(t)
	base := srv.URL
	client := srv.Client()

	// Fetch non-existent package
	resp := mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/acme/nonexistent", base), nil,
	))
	assertStatus(t, resp, http.StatusNotFound)

	// Fetch non-existent version of non-existent package
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/acme/nonexistent/9.9.9", base), nil,
	))
	assertStatus(t, resp, http.StatusNotFound)

	// Download non-existent tarball
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/npm/acme/nonexistent/-/nonexistent-9.9.9.tgz", base), nil,
	))
	assertStatus(t, resp, http.StatusNotFound)
}
