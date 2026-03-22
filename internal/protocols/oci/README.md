# OCI Protocol

PkgAtlas implements the [OCI Distribution Specification v2](https://github.com/opencontainers/distribution-spec), which is the same protocol used by Docker registries. Any tool that can push or pull from a Docker registry (docker, podman, crane, skopeo) will work with pkgatlas out of the box.

---

## File Layout

```
internal/protocols/oci/
├── models.go           # Database models: Manifest, ManifestLayer, Tag
├── store.go            # Database operations for OCI-specific tables
└── oci_handler/
    ├── handler.go      # Handler struct, wildcard route, dispatcher, parsePath
    ├── manifest.go     # GET, HEAD, PUT, DELETE /v2/<name>/manifests/<reference>
    ├── layers.go       # GET, HEAD, DELETE /v2/<name>/blobs/<digest>
    ├── upload.go       # POST, GET, PATCH, PUT, DELETE /v2/<name>/blobs/uploads/<uuid>
    └── tag.go          # GET /v2/<name>/tags/list
```

---

## Routes

All traffic under `/v2/` is captured by a single wildcard route (`/*path`) and dispatched by `handler.go`. This allows image names to contain slashes (e.g. `arm32v7/redis`, `myorg/myapp`).

| Method   | Path                                          | Handler          | Description                          |
|----------|-----------------------------------------------|------------------|--------------------------------------|
| `GET`    | `/v2/`                                        | `checkAPI`       | Confirm this is a valid OCI registry |
| `GET`    | `/v2/<name>/manifests/<reference>`            | `getManifest`    | Pull a manifest by tag or digest     |
| `HEAD`   | `/v2/<name>/manifests/<reference>`            | `headManifest`   | Check if a manifest exists           |
| `PUT`    | `/v2/<name>/manifests/<reference>`            | `putManifest`    | Push a manifest                      |
| `DELETE` | `/v2/<name>/manifests/<reference>`            | `deleteManifest` | Delete a manifest by digest          |
| `GET`    | `/v2/<name>/blobs/<digest>`                   | `getBlob`        | Pull a blob (layer or config)        |
| `HEAD`   | `/v2/<name>/blobs/<digest>`                   | `headBlob`       | Check if a blob exists               |
| `DELETE` | `/v2/<name>/blobs/<digest>`                   | `deleteBlob`     | Delete a blob                        |
| `POST`   | `/v2/<name>/blobs/uploads/`                   | `startUpload`    | Initiate a blob upload               |
| `GET`    | `/v2/<name>/blobs/uploads/<uuid>`             | `getUploadStatus`| Get upload progress                  |
| `PATCH`  | `/v2/<name>/blobs/uploads/<uuid>`             | `uploadChunk`    | Upload a chunk of data               |
| `PUT`    | `/v2/<name>/blobs/uploads/<uuid>`             | `completeUpload` | Finalise upload and verify digest    |
| `DELETE` | `/v2/<name>/blobs/uploads/<uuid>`             | `cancelUpload`   | Cancel an in-progress upload         |
| `GET`    | `/v2/<name>/tags/list`                        | `listTags`       | List all tags for an image           |

### Name format

`<name>` is the full image path and may contain slashes. The OCI spec reserves `manifests`, `blobs`, and `tags` as path components, so they cannot appear inside an image name — this is what makes the dispatcher's path parsing unambiguous.

```
/v2/myorg/arm32v7/redis/manifests/latest
         ───────────────  ─────────  ──────
         <name>            operation  <reference>
```

`<reference>` is either a tag (`latest`, `v1.0.0`) or a digest (`sha256:abc123...`).
`<digest>` is always a digest (`sha256:abc123...`).

---

## Path Parsing

Because image names can contain slashes, pkgatlas does not use Gin's `:name` parameter. Instead, a single `/*path` wildcard captures everything under `/v2/` and `parsePath` splits it:

1. If the path ends with `/tags/list` — everything before it is the name.
2. If the path contains `/blobs/uploads` — everything before it is the name; everything after is the UUID (may be empty for the POST that starts an upload).
3. If the path contains `/manifests/` — everything before it is the name; everything after is the reference.
4. If the path contains `/blobs/` — everything before it is the name; everything after is the digest.

`/blobs/uploads` is checked before `/blobs/` to avoid the prefix matching a blob digest path as an upload.

---

## How OCI Works

### What is a container image?

A container image is not a single file — it is a collection of layers stacked on top of each other, plus some metadata. When you run a container, the runtime merges the layers into a single filesystem.

```
┌─────────────────────┐
│   your app layer    │  ← what you added
├─────────────────────┤
│   apt packages      │  ← installed dependencies
├─────────────────────┤
│   base OS (alpine)  │  ← FROM alpine in Dockerfile
└─────────────────────┘
```

An OCI image has three components:

- **Blobs** — the actual binary data. Each layer is a blob (a gzipped tar archive of filesystem changes). The image config (architecture, env vars, entrypoint) is also a blob.
- **Manifest** — a JSON document that lists all the blobs that make up the image, along with their sizes and digests. It is the index of the image.
- **Tag** — a human-readable pointer (e.g. `latest`, `v1.2.3`) to a manifest digest.

Everything is content-addressed: every blob and manifest is identified by the SHA256 hash of its contents. If the content changes, the digest changes.

---

## Pushing a Container

When you run `podman push localhost:8080/myorg/alpine:latest`, the following happens:

### Step 1 — Check API

The client first confirms it is talking to a valid OCI registry:

```
GET /v2/
→ 200 OK
  Docker-Distribution-API-Version: registry/2.0
```

### Step 2 — Check which blobs already exist

For each layer and the config blob, the client does a HEAD request to avoid re-uploading data the registry already has:

```
HEAD /v2/myorg/alpine/blobs/sha256:abc123...
→ 200 OK   (already exists, skip upload)
→ 404      (not found, must upload)
```

### Step 3 — Upload each missing blob

For each blob that doesn't exist, the client goes through the chunked upload workflow:

**3a. Initiate the upload** — the registry creates a session and returns a UUID:
```
POST /v2/myorg/alpine/blobs/uploads/
→ 202 Accepted
  Location: /v2/myorg/alpine/blobs/uploads/1234567890
  Docker-Upload-UUID: 1234567890
```

**3b. Upload the data** — the client streams the blob in one or more chunks:
```
PATCH /v2/myorg/alpine/blobs/uploads/1234567890
  body: <binary chunk data>
→ 202 Accepted
  Range: 0-1048575
```

**3c. Complete the upload** — the client signals it is done and provides the expected digest. The registry verifies the digest matches the received data before committing:
```
PUT /v2/myorg/alpine/blobs/uploads/1234567890?digest=sha256:abc123...
→ 201 Created
  Docker-Content-Digest: sha256:abc123...
```

This repeats for every layer blob and the config blob.

### Step 4 — Push the manifest

Once all blobs are uploaded, the client pushes the manifest. The registry verifies that every blob referenced in the manifest exists before accepting it:

```
PUT /v2/myorg/alpine/manifests/latest
  body: {
    "schemaVersion": 2,
    "mediaType": "application/vnd.docker.distribution.manifest.v2+json",
    "config": {
      "digest": "sha256:config123...",
      "size": 1234
    },
    "layers": [
      { "digest": "sha256:layer1...", "size": 5678901 },
      { "digest": "sha256:layer2...", "size": 1234567 }
    ]
  }
→ 201 Created
  Docker-Content-Digest: sha256:manifest456...
  Location: /v2/myorg/alpine/manifests/sha256:manifest456...
```

The registry stores the manifest and creates a tag record pointing `latest` → `sha256:manifest456...`.

---

## Pulling a Container

When you run `podman pull localhost:8080/myorg/alpine:latest`, the following happens:

### Step 1 — Check API

Same as pushing:
```
GET /v2/
→ 200 OK
```

### Step 2 — Fetch the manifest

The client requests the manifest by tag. The registry resolves the tag to a digest and returns the manifest:

```
GET /v2/myorg/alpine/manifests/latest
→ 200 OK
  Docker-Content-Digest: sha256:manifest456...
  body: { "config": {...}, "layers": [...] }
```

The client reads the manifest to find the list of blobs it needs to download.

### Step 3 — Download the config blob

The client downloads the config blob using the digest from the manifest:

```
GET /v2/myorg/alpine/blobs/sha256:config123...
→ 200 OK
  body: <config json>
```

### Step 4 — Download each layer

The client downloads each layer blob in parallel:

```
GET /v2/myorg/alpine/blobs/sha256:layer1...
→ 200 OK
  body: <gzipped tar archive>

GET /v2/myorg/alpine/blobs/sha256:layer2...
→ 200 OK
  body: <gzipped tar archive>
```

The client verifies the SHA256 digest of each downloaded blob matches what was in the manifest. If anything doesn't match, the pull fails.

### Step 5 — Assemble the image

The container runtime unpacks each layer in order and stacks them into a single filesystem using a union mount driver (overlay2, fuse-overlayfs, etc). The image is now ready to run.

---

## Digest Verification

Every piece of data in OCI is verified with SHA256. The flow looks like this:

```
push:  data → sha256(data) → digest → stored alongside data
pull:  data ← storage ← digest verified: sha256(received) == expected
```

This means:
- The registry can detect corrupted data at rest
- The client can detect corrupted data in transit
- Two identical files always have the same digest, enabling deduplication across images
