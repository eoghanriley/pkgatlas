# Artifact Protocol

PkgAtlas implements a simple generic artifact registry for versioned file storage. It is protocol-agnostic — any binary file can be stored under a named artifact with a version string. No tooling required; plain HTTP with `curl`, `wget`, or any HTTP client works.

---

## File Layout

```
internal/protocols/artifact/
├── models.go           # Database model: Version
├── store.go            # Database operations for artifact-specific tables
└── artifact_handler/
    ├── handler.go      # Handler struct, wildcard route, dispatcher, parsePath
    └── artifact.go     # PUT, GET, HEAD, DELETE, and version list handlers
```

---

## Routes

All traffic under `/artifacts/` is captured by a single wildcard route (`/*path`) and dispatched by `handler.go`. This allows artifact names to contain slashes (e.g. `myorg/mytool`, `team/project/component`).

| Method   | Path                                       | Description                        |
|----------|--------------------------------------------|------------------------------------|
| `PUT`    | `/artifacts/<name>/<version>/<filename>`   | Upload an artifact version         |
| `GET`    | `/artifacts/<name>/<version>/<filename>`   | Download an artifact file          |
| `HEAD`   | `/artifacts/<name>/<version>/<filename>`   | Check if an artifact version exists |
| `DELETE` | `/artifacts/<name>/<version>/<filename>`   | Delete an artifact version         |
| `GET`    | `/artifacts/<name>/versions`               | List all versions of an artifact   |

### Name format

`<name>` is the full artifact path and may contain slashes. The version is always the second-to-last path segment, and the filename is always the last. This allows for namespaced artifact names.

```
/artifacts/myorg/mytool/1.0.0/mytool-1.0.0.tar.gz
           ─────────────  ─────  ──────────────────
           <name>         <ver>  <filename>
```

One file is stored per version. Uploading to the same `<name>/<version>` replaces the existing file (upsert).

---

## Path Parsing

Because artifact names can contain slashes, pkgatlas does not use Gin's `:name` parameter. A single `/*path` wildcard captures everything under `/artifacts/` and `parsePath` splits it from the right:

1. The last path segment is the `<filename>`.
2. The second-to-last segment is the `<version>`.
3. Everything before those two segments is the `<name>`.

A path requires at minimum three segments (`name/version/filename`). The special suffix `/versions` on a GET routes to the version listing handler instead.

---

## Response Headers

| Header               | Present on          | Value                           |
|----------------------|---------------------|---------------------------------|
| `X-Artifact-Digest`  | PUT, GET, HEAD      | `sha256:<hex>` of the file      |
| `Content-Length`     | HEAD                | Size of the file in bytes       |
| `Content-Disposition`| GET                 | `attachment; filename="<name>"` |
| `Location`           | PUT (201 Created)   | Path to the uploaded artifact   |

---

## How It Works

### Uploading an artifact

```
PUT /artifacts/myorg/mytool/1.0.0/mytool-1.0.0.tar.gz
  Content-Type: application/octet-stream
  body: <binary file data>

→ 201 Created
  X-Artifact-Digest: sha256:abc123...
  Location: /artifacts/myorg/mytool/1.0.0/mytool-1.0.0.tar.gz
```

The server:
1. Reads the request body and computes a SHA256 digest.
2. Creates or retrieves the package record (`type=artifact`, `name=myorg/mytool`).
3. Stores the raw bytes to the configured storage backend under the key `artifact/<name>/<version>/<filename>`.
4. Saves a blob record with the digest, size, media type, and storage key.
5. Saves (or replaces) a version record linking the package, version string, filename, and blob.

### Checking existence

```
HEAD /artifacts/myorg/mytool/1.0.0/mytool-1.0.0.tar.gz
→ 200 OK
  X-Artifact-Digest: sha256:abc123...
  Content-Length: 5242880
```

Returns 404 if the package or version does not exist. No body is returned.

### Downloading an artifact

```
GET /artifacts/myorg/mytool/1.0.0/mytool-1.0.0.tar.gz
→ 200 OK
  X-Artifact-Digest: sha256:abc123...
  Content-Disposition: attachment; filename="mytool-1.0.0.tar.gz"
  body: <binary file data>
```

The download count for the package is incremented on each successful GET.

### Listing versions

```
GET /artifacts/myorg/mytool/versions
→ 200 OK
  {
    "name": "myorg/mytool",
    "versions": [
      {
        "version": "1.1.0",
        "filename": "mytool-1.1.0.tar.gz",
        "size": 5500000,
        "digest": "sha256:def456..."
      },
      {
        "version": "1.0.0",
        "filename": "mytool-1.0.0.tar.gz",
        "size": 5242880,
        "digest": "sha256:abc123..."
      }
    ]
  }
```

Versions are returned newest-first ordered by creation time.

### Deleting an artifact version

```
DELETE /artifacts/myorg/mytool/1.0.0/mytool-1.0.0.tar.gz
→ 204 No Content
```

Removes the file from storage and deletes the version metadata record. The package record itself is retained.

---

## Quick Reference

```bash
# Upload
curl -T ./mytool-1.0.0.tar.gz \
  http://localhost:8080/artifacts/myorg/mytool/1.0.0/mytool-1.0.0.tar.gz

# Check existence
curl -I \
  http://localhost:8080/artifacts/myorg/mytool/1.0.0/mytool-1.0.0.tar.gz

# Download
curl -O -J \
  http://localhost:8080/artifacts/myorg/mytool/1.0.0/mytool-1.0.0.tar.gz

# List versions
curl http://localhost:8080/artifacts/myorg/mytool/versions

# Delete
curl -X DELETE \
  http://localhost:8080/artifacts/myorg/mytool/1.0.0/mytool-1.0.0.tar.gz
```

---

## Test Script

`scripts/test-artifact.sh` runs an end-to-end upload → HEAD → list → download → verify cycle against a running server.

```
Usage: ./scripts/test-artifact.sh <filepath> <name> <version>

  filepath  path to the file to upload
  name      artifact name, may include org prefix (e.g. myorg/mytool)
  version   version string (e.g. 1.0.0)

Example: ./scripts/test-artifact.sh ./mytool-1.0.0.tar.gz myorg/mytool 1.0.0
```

The `REGISTRY` environment variable overrides the default `localhost:8080`:

```bash
REGISTRY=registry.example.com ./scripts/test-artifact.sh ./build.tar.gz myorg/mytool 2.0.0
```

The script:
1. Uploads the file with `PUT`.
2. Confirms existence with `HEAD`.
3. Lists all versions for the artifact (pretty-printed JSON if `python3` is available).
4. Downloads the file to a temp path.
5. Verifies the downloaded size matches the original. Exits non-zero on any failure.
