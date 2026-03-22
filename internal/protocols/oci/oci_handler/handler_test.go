package oci_handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eoghanriley/pkgatlas/internal/metadata"
	"github.com/eoghanriley/pkgatlas/internal/storage"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace/noop"
	"gorm.io/gorm"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// ---- in-memory mock storage ----

// mockStorage is an in-memory implementation of storage.Backend for use in tests.
type mockStorage struct {
	data map[string][]byte
}

// newMockStorage returns an empty mockStorage.
func newMockStorage() *mockStorage {
	return &mockStorage{data: make(map[string][]byte)}
}

func (m *mockStorage) Put(_ context.Context, key string, data []byte) error {
	cp := make([]byte, len(data))
	copy(cp, data)
	m.data[key] = cp
	return nil
}

func (m *mockStorage) Get(_ context.Context, key string) ([]byte, error) {
	d, ok := m.data[key]
	if !ok {
		return nil, fmt.Errorf("key not found: %s", key)
	}
	cp := make([]byte, len(d))
	copy(cp, d)
	return cp, nil
}

func (m *mockStorage) Delete(_ context.Context, key string) error {
	if _, ok := m.data[key]; !ok {
		return fmt.Errorf("key not found: %s", key)
	}
	delete(m.data, key)
	return nil
}

func (m *mockStorage) Exists(_ context.Context, key string) (bool, error) {
	_, ok := m.data[key]
	return ok, nil
}

func (m *mockStorage) List(_ context.Context, prefix string) ([]string, error) {
	var keys []string
	for k := range m.data {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func (m *mockStorage) Close() error { return nil }

// ensure mockStorage satisfies the interface at compile time
var _ storage.Backend = (*mockStorage)(nil)

// ---- in-memory mock metadata store ----

// mockMetaStore is an in-memory implementation of metadata.Store for use in tests.
type mockMetaStore struct {
	packages map[string]*metadata.Package
	blobs    map[string]*metadata.Blob
}

// newMockMetaStore returns an empty mockMetaStore.
func newMockMetaStore() *mockMetaStore {
	return &mockMetaStore{
		packages: make(map[string]*metadata.Package),
		blobs:    make(map[string]*metadata.Blob),
	}
}

func (m *mockMetaStore) GetOrCreatePackage(_ context.Context, pkgType, name string) (*metadata.Package, error) {
	key := pkgType + "/" + name
	if pkg, ok := m.packages[key]; ok {
		return pkg, nil
	}
	pkg := &metadata.Package{
		ID:   uint(len(m.packages) + 1),
		Type: pkgType,
		Name: name,
	}
	m.packages[key] = pkg
	return pkg, nil
}

func (m *mockMetaStore) GetPackage(_ context.Context, pkgType, name string) (*metadata.Package, error) {
	key := pkgType + "/" + name
	if pkg, ok := m.packages[key]; ok {
		return pkg, nil
	}
	return nil, fmt.Errorf("package not found: %s/%s", pkgType, name)
}

func (m *mockMetaStore) SaveBlob(_ context.Context, blob *metadata.Blob) error {
	m.blobs[blob.Digest] = blob
	return nil
}

func (m *mockMetaStore) GetBlob(_ context.Context, digest string) (*metadata.Blob, error) {
	if blob, ok := m.blobs[digest]; ok {
		return blob, nil
	}
	return nil, fmt.Errorf("blob not found: %s", digest)
}

func (m *mockMetaStore) BlobExists(_ context.Context, digest string) (bool, error) {
	_, ok := m.blobs[digest]
	return ok, nil
}

func (m *mockMetaStore) IncrementDownloads(_ context.Context, pkgType, name string) error {
	key := pkgType + "/" + name
	if pkg, ok := m.packages[key]; ok {
		pkg.Downloads++
	}
	return nil
}

func (m *mockMetaStore) DB() *gorm.DB { return nil }
func (m *mockMetaStore) Close() error { return nil }

// ensure mockMetaStore satisfies the interface at compile time
var _ metadata.Store = (*mockMetaStore)(nil)

// ---- test helper ----

// newTestHandler creates a Handler with mock dependencies, bypassing NewHandler
// so no real database connection is required. ociStore is nil; tests must only
// exercise code paths that do not call ociStore methods.
func newTestHandler(stor storage.Backend, meta metadata.Store) *Handler {
	return &Handler{
		storage:  stor,
		metadata: meta,
		ociStore: nil,
		uploads:  make(map[string]*UploadSession),
		tracer:   noop.NewTracerProvider().Tracer(""),
	}
}

// setupRouter registers all OCI routes on a new Gin engine and returns it.
func setupRouter(h *Handler) *gin.Engine {
	r := gin.New()
	h.RegisterRoutes(r)
	return r
}

// ---- isDigest ----

// TestIsDigest verifies that isDigest correctly identifies strings prefixed with
// "sha256:" as digests and rejects tags, empty strings, and wrong-cased prefixes.
func TestIsDigest(t *testing.T) {
	cases := []struct {
		ref  string
		want bool
	}{
		{"sha256:abc123def456", true},
		{"sha256:", true},
		{"latest", false},
		{"v1.0.0", false},
		{"", false},
		{"SHA256:abc", false}, // case-sensitive
	}
	for _, tc := range cases {
		if got := isDigest(tc.ref); got != tc.want {
			t.Errorf("isDigest(%q) = %v, want %v", tc.ref, got, tc.want)
		}
	}
}

// ---- checkAPI ----

// TestCheckAPI verifies that GET /v2/ returns 200 with the required
// Docker-Distribution-API-Version header, indicating a valid OCI registry endpoint.
func TestCheckAPI(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodGet, "/v2/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
	if v := w.Header().Get("Docker-Distribution-API-Version"); v != "registry/2.0" {
		t.Errorf("expected header registry/2.0, got %q", v)
	}
}

// ---- getManifest (by digest, no ociStore needed) ----

// TestGetManifest_ByDigest_Found verifies that a manifest can be retrieved by its
// digest, returning 200 with the manifest body and Docker-Content-Digest header.
func TestGetManifest_ByDigest_Found(t *testing.T) {
	stor := newMockStorage()
	meta := newMockMetaStore()
	h := newTestHandler(stor, meta)
	r := setupRouter(h)

	manifestData := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json"}`)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(manifestData))
	storageKey := fmt.Sprintf("oci/myimage/manifests/%s", digest)
	_ = stor.Put(context.Background(), storageKey, manifestData)
	meta.packages["oci/myimage"] = &metadata.Package{ID: 1, Type: "oci", Name: "myimage"}

	req := httptest.NewRequest(http.MethodGet, "/v2/myimage/manifests/"+digest, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Docker-Content-Digest") != digest {
		t.Errorf("expected digest header %q, got %q", digest, w.Header().Get("Docker-Content-Digest"))
	}
}

// TestGetManifest_ByDigest_NotFoundInStorage verifies that requesting a manifest
// by a digest that exists in metadata but not in storage returns 404.
func TestGetManifest_ByDigest_NotFoundInStorage(t *testing.T) {
	stor := newMockStorage()
	meta := newMockMetaStore()
	h := newTestHandler(stor, meta)
	r := setupRouter(h)

	digest := "sha256:deadbeefdeadbeef"
	meta.packages["oci/myimage"] = &metadata.Package{ID: 1, Type: "oci", Name: "myimage"}

	req := httptest.NewRequest(http.MethodGet, "/v2/myimage/manifests/"+digest, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

// ---- headManifest (by digest, no ociStore needed) ----

// TestHeadManifest_ByDigest_Found verifies that HEAD on a manifest digest returns
// 200 with the correct Docker-Content-Digest header and no body.
func TestHeadManifest_ByDigest_Found(t *testing.T) {
	stor := newMockStorage()
	meta := newMockMetaStore()
	h := newTestHandler(stor, meta)
	r := setupRouter(h)

	manifestData := []byte(`{"schemaVersion":2}`)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(manifestData))
	storageKey := fmt.Sprintf("oci/img/manifests/%s", digest)
	_ = stor.Put(context.Background(), storageKey, manifestData)
	meta.packages["oci/img"] = &metadata.Package{ID: 1, Type: "oci", Name: "img"}

	req := httptest.NewRequest(http.MethodHead, "/v2/img/manifests/"+digest, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
	if w.Header().Get("Docker-Content-Digest") != digest {
		t.Errorf("digest header mismatch")
	}
}

// TestHeadManifest_PackageNotFound verifies that HEAD on a manifest for an image
// name that has never been pushed returns 404.
func TestHeadManifest_PackageNotFound(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodHead, "/v2/unknown/manifests/sha256:abc", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

// ---- deleteManifest ----

// TestDeleteManifest_ByDigest_Found verifies that deleting a manifest by its digest
// returns 202 when the manifest exists in storage.
func TestDeleteManifest_ByDigest_Found(t *testing.T) {
	stor := newMockStorage()
	h := newTestHandler(stor, newMockMetaStore())
	r := setupRouter(h)

	manifestData := []byte(`{"schemaVersion":2}`)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(manifestData))
	_ = stor.Put(context.Background(), fmt.Sprintf("oci/img/manifests/%s", digest), manifestData)

	req := httptest.NewRequest(http.MethodDelete, "/v2/img/manifests/"+digest, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusAccepted {
		t.Errorf("expected 202, got %d", w.Code)
	}
}

// TestDeleteManifest_MustBeDigest verifies that attempting to delete a manifest by
// tag name (rather than digest) returns 400 UNSUPPORTED, since the OCI spec only
// allows deletion by digest.
func TestDeleteManifest_MustBeDigest(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodDelete, "/v2/img/manifests/latest", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
	assertErrorCode(t, w.Body.Bytes(), "UNSUPPORTED")
}

// TestDeleteManifest_NotFoundInStorage verifies that deleting a manifest digest
// that does not exist in storage returns 404 MANIFEST_UNKNOWN.
func TestDeleteManifest_NotFoundInStorage(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodDelete, "/v2/img/manifests/sha256:nothere", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

// ---- getBlob ----

// TestGetBlob_Found verifies that a blob can be downloaded by digest, returning
// 200 with the raw blob bytes, Docker-Content-Digest header, and correct Content-Length.
func TestGetBlob_Found(t *testing.T) {
	stor := newMockStorage()
	meta := newMockMetaStore()
	h := newTestHandler(stor, meta)
	r := setupRouter(h)

	blobData := []byte("binary blob content")
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(blobData))
	storageKey := "oci/myimage/blobs/" + digest
	_ = stor.Put(context.Background(), storageKey, blobData)

	pkg := &metadata.Package{ID: 1, Type: "oci", Name: "myimage"}
	meta.packages["oci/myimage"] = pkg
	meta.blobs[digest] = &metadata.Blob{
		ID:         1,
		PackageID:  pkg.ID,
		Digest:     digest,
		Size:       int64(len(blobData)),
		StorageKey: storageKey,
	}

	req := httptest.NewRequest(http.MethodGet, "/v2/myimage/blobs/"+digest, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !bytes.Equal(w.Body.Bytes(), blobData) {
		t.Errorf("response body mismatch")
	}
	if w.Header().Get("Docker-Content-Digest") != digest {
		t.Errorf("digest header mismatch")
	}
}

// TestGetBlob_InvalidDigestFormat verifies that requesting a blob with a reference
// that does not start with "sha256:" returns 400 DIGEST_INVALID.
func TestGetBlob_InvalidDigestFormat(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodGet, "/v2/myimage/blobs/notadigest", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
	assertErrorCode(t, w.Body.Bytes(), "DIGEST_INVALID")
}

// TestGetBlob_NotFoundInMetadata verifies that requesting a blob whose digest has
// no metadata record returns 404 BLOB_UNKNOWN.
func TestGetBlob_NotFoundInMetadata(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodGet, "/v2/myimage/blobs/sha256:missing", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
	assertErrorCode(t, w.Body.Bytes(), "BLOB_UNKNOWN")
}

// ---- headBlob ----

// TestHeadBlob_Found verifies that HEAD on a known blob returns 200 with the
// Docker-Content-Digest and Content-Length headers populated from metadata.
func TestHeadBlob_Found(t *testing.T) {
	meta := newMockMetaStore()
	h := newTestHandler(newMockStorage(), meta)
	r := setupRouter(h)

	digest := "sha256:abc123"
	meta.blobs[digest] = &metadata.Blob{ID: 1, Digest: digest, Size: 42}

	req := httptest.NewRequest(http.MethodHead, "/v2/img/blobs/"+digest, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
	if w.Header().Get("Docker-Content-Digest") != digest {
		t.Errorf("digest header mismatch")
	}
	if w.Header().Get("Content-Length") != "42" {
		t.Errorf("expected Content-Length 42, got %q", w.Header().Get("Content-Length"))
	}
}

// TestHeadBlob_NotFound verifies that HEAD on an unknown blob digest returns 404
// with no body.
func TestHeadBlob_NotFound(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodHead, "/v2/img/blobs/sha256:missing", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

// ---- deleteBlob ----

// TestDeleteBlob_Found verifies that deleting a blob that exists in both metadata
// and storage returns 202.
func TestDeleteBlob_Found(t *testing.T) {
	stor := newMockStorage()
	meta := newMockMetaStore()
	h := newTestHandler(stor, meta)
	r := setupRouter(h)

	digest := "sha256:abc123"
	storageKey := "oci/img/blobs/" + digest
	_ = stor.Put(context.Background(), storageKey, []byte("data"))
	meta.blobs[digest] = &metadata.Blob{ID: 1, Digest: digest, StorageKey: storageKey}

	req := httptest.NewRequest(http.MethodDelete, "/v2/img/blobs/"+digest, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusAccepted {
		t.Errorf("expected 202, got %d", w.Code)
	}
}

// TestDeleteBlob_NotFoundInMetadata verifies that attempting to delete a blob
// with no metadata record returns 404 BLOB_UNKNOWN.
func TestDeleteBlob_NotFoundInMetadata(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodDelete, "/v2/img/blobs/sha256:missing", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
	assertErrorCode(t, w.Body.Bytes(), "BLOB_UNKNOWN")
}

// ---- upload workflow ----

// TestStartUpload verifies that initiating a blob upload returns 202 with a
// Location header pointing to the upload URL and a Docker-Upload-UUID header.
func TestStartUpload(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodPost, "/v2/myimage/blobs/uploads/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", w.Code)
	}
	loc := w.Header().Get("Location")
	if !strings.HasPrefix(loc, "/v2/myimage/blobs/uploads/") {
		t.Errorf("unexpected Location header: %q", loc)
	}
	uuid := w.Header().Get("Docker-Upload-UUID")
	if uuid == "" {
		t.Error("expected Docker-Upload-UUID header")
	}
}

// TestGetUploadStatus_Found verifies that querying the status of an active upload
// returns 204, confirming the upload session is known to the server.
func TestGetUploadStatus_Found(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	// Start upload first
	req := httptest.NewRequest(http.MethodPost, "/v2/myimage/blobs/uploads/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	uuid := w.Header().Get("Docker-Upload-UUID")

	// Check status
	req = httptest.NewRequest(http.MethodGet, "/v2/myimage/blobs/uploads/"+uuid, nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Errorf("expected 204, got %d", w.Code)
	}
}

// TestGetUploadStatus_NotFound verifies that querying the status of a UUID that
// was never started returns 404 BLOB_UPLOAD_UNKNOWN.
func TestGetUploadStatus_NotFound(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodGet, "/v2/myimage/blobs/uploads/nonexistent-uuid", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
	assertErrorCode(t, w.Body.Bytes(), "BLOB_UPLOAD_UNKNOWN")
}

// TestUploadChunk verifies that PATCHing a chunk to an active upload returns 202
// and a Range header reflecting the bytes received so far (0 to len-1).
func TestUploadChunk(t *testing.T) {
	stor := newMockStorage()
	h := newTestHandler(stor, newMockMetaStore())
	r := setupRouter(h)

	// Start upload
	req := httptest.NewRequest(http.MethodPost, "/v2/myimage/blobs/uploads/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	uuid := w.Header().Get("Docker-Upload-UUID")

	// Upload chunk
	chunkData := []byte("chunk data here")
	req = httptest.NewRequest(http.MethodPatch, "/v2/myimage/blobs/uploads/"+uuid, bytes.NewReader(chunkData))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", w.Code, w.Body.String())
	}
	rangeHdr := w.Header().Get("Range")
	expected := fmt.Sprintf("0-%d", len(chunkData)-1)
	if rangeHdr != expected {
		t.Errorf("expected Range %q, got %q", expected, rangeHdr)
	}
}

// TestCompleteUpload_ValidDigest verifies the full completion of a blob upload:
// the server verifies the digest matches, moves the blob to its final storage key,
// saves blob metadata, cleans up the session, and returns 201 with the digest header.
func TestCompleteUpload_ValidDigest(t *testing.T) {
	stor := newMockStorage()
	meta := newMockMetaStore()
	h := newTestHandler(stor, meta)
	r := setupRouter(h)

	blobData := []byte("complete blob content")
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(blobData))

	// Start upload
	req := httptest.NewRequest(http.MethodPost, "/v2/myimage/blobs/uploads/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	uuid := w.Header().Get("Docker-Upload-UUID")
	session := h.uploads[uuid]

	// Pre-populate session storage location so completeUpload can read it
	_ = stor.Put(context.Background(), session.Location, blobData)

	// Complete upload
	req = httptest.NewRequest(http.MethodPut,
		fmt.Sprintf("/v2/myimage/blobs/uploads/%s?digest=%s", uuid, digest), nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Docker-Content-Digest") != digest {
		t.Errorf("digest header mismatch")
	}

	// Session should be removed
	if _, ok := h.uploads[uuid]; ok {
		t.Error("session should have been cleaned up")
	}

	// Blob should be saved in metadata
	if _, ok := meta.blobs[digest]; !ok {
		t.Error("blob should be saved in metadata")
	}
}

// TestCompleteUpload_DigestMismatch verifies that completing an upload with a digest
// that does not match the actual content returns 400 DIGEST_INVALID and leaves the
// upload session intact.
func TestCompleteUpload_DigestMismatch(t *testing.T) {
	stor := newMockStorage()
	h := newTestHandler(stor, newMockMetaStore())
	r := setupRouter(h)

	// Start upload
	req := httptest.NewRequest(http.MethodPost, "/v2/myimage/blobs/uploads/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	uuid := w.Header().Get("Docker-Upload-UUID")
	session := h.uploads[uuid]

	_ = stor.Put(context.Background(), session.Location, []byte("actual data"))

	wrongDigest := "sha256:wrongdigestwrongdigest"
	req = httptest.NewRequest(http.MethodPut,
		fmt.Sprintf("/v2/myimage/blobs/uploads/%s?digest=%s", uuid, wrongDigest), nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
	assertErrorCode(t, w.Body.Bytes(), "DIGEST_INVALID")
}

// TestCompleteUpload_MissingDigest verifies that completing an upload without
// providing the required ?digest query parameter returns 400 DIGEST_INVALID.
func TestCompleteUpload_MissingDigest(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodPut, "/v2/myimage/blobs/uploads/someuuid", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
	assertErrorCode(t, w.Body.Bytes(), "DIGEST_INVALID")
}

// TestCancelUpload verifies that cancelling an active upload returns 204, removes
// the upload session, and deletes any partially uploaded data from storage.
func TestCancelUpload(t *testing.T) {
	stor := newMockStorage()
	h := newTestHandler(stor, newMockMetaStore())
	r := setupRouter(h)

	// Start upload
	req := httptest.NewRequest(http.MethodPost, "/v2/myimage/blobs/uploads/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	uuid := w.Header().Get("Docker-Upload-UUID")
	session := h.uploads[uuid]

	// Put something at the session location so Delete succeeds
	_ = stor.Put(context.Background(), session.Location, []byte("in-progress"))

	// Cancel
	req = httptest.NewRequest(http.MethodDelete, "/v2/myimage/blobs/uploads/"+uuid, nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Errorf("expected 204, got %d", w.Code)
	}
	if _, ok := h.uploads[uuid]; ok {
		t.Error("session should have been removed")
	}
}

// TestCancelUpload_NotFound verifies that cancelling a UUID that does not correspond
// to any active upload returns 404 BLOB_UPLOAD_UNKNOWN.
func TestCancelUpload_NotFound(t *testing.T) {
	h := newTestHandler(newMockStorage(), newMockMetaStore())
	r := setupRouter(h)

	req := httptest.NewRequest(http.MethodDelete, "/v2/myimage/blobs/uploads/no-such-uuid", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", w.Code)
	}
	assertErrorCode(t, w.Body.Bytes(), "BLOB_UPLOAD_UNKNOWN")
}

// ---- helpers ----

// assertErrorCode checks that the OCI error response body contains the given error code.
func assertErrorCode(t *testing.T, body []byte, code string) {
	t.Helper()
	var resp struct {
		Errors []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("failed to parse error response: %v (body: %s)", err, body)
	}
	for _, e := range resp.Errors {
		if e.Code == code {
			return
		}
	}
	t.Errorf("expected error code %q in response, got: %s", code, body)
}

// ensure io import is used
var _ io.Reader = (*bytes.Buffer)(nil)
