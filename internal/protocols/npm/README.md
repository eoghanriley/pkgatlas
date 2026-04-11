# npm Protocol

PkgAtlas implements a subset of the [npm Registry API](https://github.com/npm/registry/blob/main/docs/REGISTRY-API.md), the same protocol used by the public npmjs.com registry. Any tool that publishes or installs npm packages (`npm`, `pnpm`, `yarn`) will work with pkgatlas by pointing it at this registry.

---

## File Layout

```
internal/protocols/npm/
├── models.go           # Database models: PackageVersion, DistTag
├── store.go            # Database operations for npm-specific tables
└── npm_handler/
    ├── handler.go      # Handler struct, wildcard routes, dispatcher, path helpers
    ├── publish.go      # PUT /npm/<name> — publish a new version
    ├── fetch.go        # GET /npm/<name>, GET /npm/<name>/<version>, GET tarball
    └── dist_tags.go    # GET/PUT/DELETE /npm/-/package/<name>/dist-tags[/<tag>]
```

---

## Routes

Each org gets an isolated registry namespace under `/npm/:org/`. All traffic for an org is captured by three wildcard routes (GET, PUT, DELETE `/npm/:org/*path`) and dispatched in `handler.go`.

| Method   | Path                                                     | Handler          | Description                           |
|----------|----------------------------------------------------------|------------------|---------------------------------------|
| `PUT`    | `/npm/<org>/<name>`                                      | `publish`        | Publish a new package version         |
| `GET`    | `/npm/<org>/<name>`                                      | `fetchPackage`   | Get full package metadata document    |
| `GET`    | `/npm/<org>/<name>/<version>`                            | `fetchVersion`   | Get a single version's package.json   |
| `GET`    | `/npm/<org>/<name>/-/<filename>`                         | `downloadTarball`| Download the tarball for a version    |
| `GET`    | `/npm/<org>/-/package/<name>/dist-tags`                  | `listDistTags`   | List all dist-tags                    |
| `GET`    | `/npm/<org>/-/package/<name>/dist-tags/<tag>`            | `getDistTag`     | Get a specific dist-tag               |
| `PUT`    | `/npm/<org>/-/package/<name>/dist-tags/<tag>`            | `setDistTag`     | Create or update a dist-tag           |
| `DELETE` | `/npm/<org>/-/package/<name>/dist-tags/<tag>`            | `deleteDistTag`  | Delete a dist-tag                     |

### Org and name format

`<org>` is the pkgatlas organization name (a single path segment, no slashes). `<name>` is the npm package name and may be scoped.

```
/npm/acme/@clerk/nextjs/1.0.0
     ────  ──────────── ─────
     <org> <name>       <version>
```

Because `<org>` is a Gin named parameter (`:org`) with no slashes, it is unambiguous from the scoped package name even when `<name>` begins with `@scope/`.

The package is stored in the database with a compound name `{org}/{npmName}`:

| org    | npm name        | stored as                 |
|--------|-----------------|---------------------------|
| `acme` | `lodash`        | `acme/lodash`             |
| `acme` | `@clerk/nextjs` | `acme/@clerk/nextjs`      |
| `acme` | `@acme/ui`      | `acme/@acme/ui`           |

The dispatch logic then distinguishes scoped from non-scoped npm names by checking whether the first path segment (after the org) starts with `@`.

---

## Path Parsing

A single `/*path` wildcard captures everything under `/npm/`. The dispatcher resolves each request in this order:

1. If the path starts with `-/package/` — it is a dist-tags operation; extract the name and optional tag from the remainder.
2. If the path contains `/-/` — it is a tarball download; everything before `/-/` is the name, everything after is the filename.
3. If the first segment starts with `@` and there are at least two segments — it is a scoped package; combine the first two segments as the name, and treat the third (if present) as the version.
4. If there are two segments — the first is the name, the second is the version.
5. Otherwise — the entire path is the name (package metadata fetch).

---

## How npm Works

### What is an npm package?

An npm package is a versioned archive (`.tgz`) of a Node.js module, together with a `package.json` file that describes it. Every published version gets its own entry in the registry, and dist-tags are human-readable pointers (like `latest`) that resolve to a specific version.

```
@myorg/mypackage
├── 1.0.0  ← tarball + package.json stored in registry
├── 1.1.0  ← tarball + package.json stored in registry
└── 2.0.0  ← tarball + package.json stored in registry
         ↑
     latest (dist-tag)
```

Every package has three components stored in pkgatlas:

- **Tarball** — the `.tgz` file containing the package source, stored in the storage backend.
- **PackageVersion** — the `package.json` for that version (with the `dist.tarball` URL rewritten to point to this registry), stored in the database.
- **DistTag** — a named pointer (`latest`, `next`, `beta`, …) to a specific version, stored in the database.

---

## Publishing a Package

When you run `npm publish --registry http://localhost:8080/npm`, npm sends a single `PUT /:name` request containing everything needed:

### Step 1 — npm sends the publish body

The entire publish is one HTTP request. The body is a JSON document containing the package metadata and the tarball encoded as base64:

```
PUT /npm/my-package
body: {
  "name": "my-package",
  "description": "Does something useful",
  "dist-tags": { "latest": "1.0.0" },
  "versions": {
    "1.0.0": {
      "name": "my-package",
      "version": "1.0.0",
      "description": "Does something useful",
      "main": "index.js",
      "dist": { "tarball": "...", "shasum": "..." }
    }
  },
  "_attachments": {
    "my-package-1.0.0.tgz": {
      "content_type": "application/octet-stream",
      "data": "<base64-encoded tarball>",
      "length": 12345
    }
  }
}
→ 201 Created
  body: { "ok": true }
```

### Step 2 — pkgatlas processes the publish

For each version in the body:

1. **Decode** the base64 tarball from `_attachments`.
2. **Compute** the SHA256 digest of the raw tarball bytes.
3. **Rewrite** the `dist.tarball` URL in the version's `package.json` to point to this registry (e.g. `http://localhost:8080/npm/my-package/-/my-package-1.0.0.tgz`). The URL is built from the `Host` header of the publish request, so it works regardless of how the registry is accessed.
4. **Store** the tarball in the storage backend at key `npm/<name>/<filename>`.
5. **Save** a `Blob` record with the digest, size, and storage key.
6. **Save** a `PackageVersion` record with the updated `package.json` and a reference to the blob.

Then for each dist-tag in `dist-tags`, upsert a `DistTag` record.

### Scoped packages

For scoped packages like `@myorg/my-package`, the tarball filename uses only the base name (without the scope prefix): `my-package-1.0.0.tgz`. This matches standard npm behaviour.

---

## Installing a Package

When you run `npm install my-package --registry http://localhost:8080/npm`, npm goes through two steps:

### Step 1 — Fetch the package metadata

npm requests the full metadata document for the package:

```
GET /npm/my-package
→ 200 OK
  body: {
    "_id": "my-package",
    "name": "my-package",
    "dist-tags": { "latest": "1.0.0" },
    "versions": {
      "1.0.0": {
        "name": "my-package",
        "version": "1.0.0",
        "dist": {
          "tarball": "http://localhost:8080/npm/my-package/-/my-package-1.0.0.tgz"
        }
      }
    },
    "time": {
      "created": "2024-01-01T00:00:00Z",
      "modified": "2024-01-01T00:00:00Z",
      "1.0.0": "2024-01-01T00:00:00Z"
    }
  }
```

npm resolves `latest` to `1.0.0`, then reads the `dist.tarball` URL for that version.

### Step 2 — Download the tarball

npm fetches the tarball directly using the URL from the metadata:

```
GET /npm/my-package/-/my-package-1.0.0.tgz
→ 200 OK
  Content-Disposition: attachment; filename="my-package-1.0.0.tgz"
  body: <raw tarball bytes>
```

Each successful download increments the package's download counter.

---

## Dist-Tags

Dist-tags are named aliases for specific versions. The `latest` tag is the default that `npm install` resolves when no version is specified. Other common tags are `next`, `beta`, and `canary`.

```
GET  /npm/-/package/my-package/dist-tags
→ { "latest": "1.0.0", "next": "2.0.0-beta.1" }

PUT  /npm/-/package/my-package/dist-tags/latest
  body: "1.1.0"
→ { "latest": "1.1.0" }

DELETE /npm/-/package/my-package/dist-tags/next
→ 204 No Content
```

---

## Client Configuration

Point npm at a specific org's registry with a `.npmrc` file:

```ini
registry=http://localhost:8080/npm/acme
```

Or per-scope, so only packages under `@acme` resolve to pkgatlas while everything else hits the public registry:

```ini
@acme:registry=http://localhost:8080/npm/acme
```

Or pass it on the command line:

```sh
npm install @clerk/nextjs --registry http://localhost:8080/npm/acme
npm publish --registry http://localhost:8080/npm/acme
```

Because the org is part of the registry URL (not the package name), the npm package name is unchanged. `@clerk/nextjs` published to the `acme` org is still installed as `@clerk/nextjs` — clients just point at `http://localhost:8080/npm/acme` instead of `https://registry.npmjs.org`.
