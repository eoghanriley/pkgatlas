//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/protocols/oci/oci_handler"
	"github.com/eoghanriley/pkgatlas/internal/storage"
	"github.com/gin-gonic/gin"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestPushPullContainer(t *testing.T) {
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

	// Connect to the database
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

	// Create local storage in a temp dir
	stor, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	// Wire up the handler and test server
	gin.SetMode(gin.TestMode)
	handler, err := oci_handler.NewHandler(stor, meta)
	if err != nil {
		t.Fatalf("failed to create OCI handler: %v", err)
	}
	router := gin.New()
	handler.RegisterRoutes(router)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	client := srv.Client()
	base := srv.URL
	imageName := "myimage"
	tag := "latest"

	// ---- 1. Check API compatibility ----
	resp := mustDo(t, client, newReq(t, http.MethodGet, base+"/v2/", nil))
	assertStatus(t, resp, http.StatusOK)
	if v := resp.Header.Get("Docker-Distribution-API-Version"); v != "registry/2.0" {
		t.Errorf("expected registry/2.0, got %q", v)
	}

	// ---- 2. Push a layer blob ----
	layerData := []byte("this is a fake container layer")
	layerDigest := digest(layerData)
	uploadBlob(t, client, base, imageName, layerDigest, layerData)

	// ---- 3. Push a config blob ----
	configData := []byte(`{"architecture":"amd64","os":"linux"}`)
	configDigest := digest(configData)
	uploadBlob(t, client, base, imageName, configDigest, configData)

	// ---- 4. Push a manifest ----
	manifest := map[string]interface{}{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.docker.distribution.manifest.v2+json",
		"config": map[string]interface{}{
			"mediaType": "application/vnd.docker.container.image.v1+json",
			"size":      len(configData),
			"digest":    configDigest,
		},
		"layers": []map[string]interface{}{
			{
				"mediaType": "application/vnd.docker.image.rootfs.diff.tar.gzip",
				"size":      len(layerData),
				"digest":    layerDigest,
			},
		},
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("failed to marshal manifest: %v", err)
	}
	manifestDigest := digest(manifestData)

	resp = mustDo(t, client, newReq(t, http.MethodPut,
		fmt.Sprintf("%s/v2/%s/manifests/%s", base, imageName, tag),
		bytes.NewReader(manifestData),
	))
	assertStatus(t, resp, http.StatusCreated)
	if got := resp.Header.Get("Docker-Content-Digest"); got != manifestDigest {
		t.Errorf("manifest digest mismatch: expected %q, got %q", manifestDigest, got)
	}

	// ---- 5. Pull manifest by tag ----
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/v2/%s/manifests/%s", base, imageName, tag), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	body := readBody(t, resp)
	if !bytes.Equal(body, manifestData) {
		t.Errorf("pulled manifest body does not match pushed manifest")
	}
	if got := resp.Header.Get("Docker-Content-Digest"); got != manifestDigest {
		t.Errorf("manifest digest header mismatch on pull")
	}

	// ---- 6. Pull manifest by digest ----
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/v2/%s/manifests/%s", base, imageName, manifestDigest), nil,
	))
	assertStatus(t, resp, http.StatusOK)

	// ---- 7. Pull layer blob ----
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/v2/%s/blobs/%s", base, imageName, layerDigest), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	if got := readBody(t, resp); !bytes.Equal(got, layerData) {
		t.Errorf("pulled layer data does not match pushed layer data")
	}

	// ---- 8. List tags ----
	resp = mustDo(t, client, newReq(t, http.MethodGet,
		fmt.Sprintf("%s/v2/%s/tags/list", base, imageName), nil,
	))
	assertStatus(t, resp, http.StatusOK)
	var tagList struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(bytes.NewReader(readBody(t, resp))).Decode(&tagList); err != nil {
		t.Fatalf("failed to decode tag list: %v", err)
	}
	if len(tagList.Tags) != 1 || tagList.Tags[0] != tag {
		t.Errorf("expected tags [%q], got %v", tag, tagList.Tags)
	}
}

// uploadBlob performs the full chunked blob upload workflow.
func uploadBlob(t *testing.T, client *http.Client, base, imageName, expectedDigest string, data []byte) {
	t.Helper()

	// Initiate upload
	resp := mustDo(t, client, newReq(t, http.MethodPost,
		fmt.Sprintf("%s/v2/%s/blobs/uploads/", base, imageName), nil,
	))
	assertStatus(t, resp, http.StatusAccepted)
	uuid := resp.Header.Get("Docker-Upload-UUID")
	if uuid == "" {
		t.Fatal("missing Docker-Upload-UUID header")
	}

	// Upload chunk
	resp = mustDo(t, client, newReq(t, http.MethodPatch,
		fmt.Sprintf("%s/v2/%s/blobs/uploads/%s", base, imageName, uuid),
		bytes.NewReader(data),
	))
	assertStatus(t, resp, http.StatusAccepted)

	// Complete upload
	resp = mustDo(t, client, newReq(t, http.MethodPut,
		fmt.Sprintf("%s/v2/%s/blobs/uploads/%s?digest=%s", base, imageName, uuid, expectedDigest),
		nil,
	))
	assertStatus(t, resp, http.StatusCreated)
	if got := resp.Header.Get("Docker-Content-Digest"); got != expectedDigest {
		t.Errorf("blob digest mismatch: expected %q, got %q", expectedDigest, got)
	}
}

// ---- helpers ----

func digest(data []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}

func newReq(t *testing.T, method, url string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	return req
}

func mustDo(t *testing.T, client *http.Client, req *http.Request) *http.Response {
	t.Helper()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request %s %s failed: %v", req.Method, req.URL, err)
	}
	return resp
}

func assertStatus(t *testing.T, resp *http.Response, expected int) {
	t.Helper()
	if resp.StatusCode != expected {
		body := readBody(t, resp)
		t.Fatalf("expected status %d, got %d: %s", expected, resp.StatusCode, body)
	}
}

func readBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Errorf("failed to close response body: %v", err)
		}
	}()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed to read response body: %v", err)
	}
	return body
}

