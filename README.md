# pkgatlas

[![Test](https://github.com/eoghanriley/pkgatlas/actions/workflows/test.yml/badge.svg)](https://github.com/eoghanriley/pkgatlas/actions/workflows/test.yml)
[![Lint](https://github.com/eoghanriley/pkgatlas/actions/workflows/lint.yml/badge.svg)](https://github.com/eoghanriley/pkgatlas/actions/workflows/lint.yml)
[![License](https://img.shields.io/github/license/eoghanriley/pkgatlas)](LICENSE)

A self-hosted universal package registry. Push and pull container images, artifacts, and packages using the tools you already have — no configuration changes required.

---

## Features

- **OCI Distribution Spec v2** — works out of the box with `podman`, `docker`, `crane`, and `skopeo`
- **Multi-segment image names** — supports `org/arm32v7/redis`, `myteam/backend/api`, and any depth of nesting
- **Content-addressed storage** — every blob and manifest is identified by its SHA256 digest, enabling automatic deduplication
- **OpenTelemetry** — distributed tracing and metrics, compatible with Jaeger and any OTLP collector
- **Structured logging** — `log/slog` throughout, machine-readable by default
- **Browser UI** — browse images, tags, and manifest layers at `/ui/`
- **PostgreSQL metadata** — GORM-managed schema with automatic migrations

---

## Protocols

| Protocol     | Status      |
|--------------|-------------|
| OCI / Docker | ✅ Stable   |
| Artifact     | ✅ Stable   |
| NPM          | 🚧 Planned  |
| Go modules   | 🚧 Planned  |
| PyPI         | 🚧 Planned  |
| Cargo        | 🚧 Planned  |
| Composer     | 🚧 Planned  |
| DNF / RPM    | 🚧 Planned  |
| APT          | 🚧 Planned  |
| Pacman       | 🚧 Planned  |

---

## Quickstart

### Prerequisites

- Go 1.25+
- Docker or Podman with Compose

### 1. Start the infrastructure

```sh
docker compose up -d
# or
podman compose up -d
```

This starts PostgreSQL, Jaeger, Prometheus, Grafana, Valkey, and Garage (S3-compatible storage).

| Service    | URL                                            |
|------------|------------------------------------------------|
| pkgatlas   | http://localhost:8080                          |
| Jaeger UI  | http://localhost:16686                         |
| Grafana    | http://localhost:3000 (admin / admin)          |
| Prometheus | http://localhost:9090                          |

### 2. Run the server

```sh
go run ./cmd/server
```

The server starts on `:8080`. The schema is created automatically on first run.

### 3. Push an image

```sh
podman pull alpine:latest
podman tag alpine:latest localhost:8080/myorg/alpine:latest
podman push localhost:8080/myorg/alpine:latest --tls-verify=false
```

### 4. Pull it back

```sh
podman pull localhost:8080/myorg/alpine:latest --tls-verify=false
```

### 5. Browse the UI

Open [http://localhost:8080/ui/](http://localhost:8080/ui/) in your browser.

---

## Project Layout

```
cmd/server/               # Entrypoint
internal/
├── config/               # Environment-based configuration
├── metadata/             # Core DB models (Package, Blob) and store
├── observability/        # OpenTelemetry setup
├── protocols/
│   └── oci/              # OCI Distribution Spec implementation
│       └── oci_handler/  # HTTP handlers, dispatcher, path parser
├── server/               # Gin router, middleware, health endpoints
├── storage/              # Storage backend interface and local implementation
└── ui/                   # Browser UI (HTMX + Tailwind, server-rendered)
api/bruno/                # Bruno API collection
configs/                  # Jaeger UI config, Prometheus config
scripts/                  # test-push-pull.sh
test/integration/         # Testcontainers-based integration tests
```

---

## Development

### Run tests

```sh
go test ./...
```

### Run integration tests

Requires a running container socket (Podman or Docker):

```sh
go test ./test/integration/... -tags integration
```

### Lint

```sh
golangci-lint run
```

### Test push/pull script

Pushes `alpine:latest` to the local registry and pulls it back:

```sh
./scripts/test-push-pull.sh
```

---

## API

Full Bruno collection is in `api/bruno/pkgatlas/`. Import it into [Bruno](https://www.usebruno.com/) and select the `local` environment.

For the OCI protocol details, see [`internal/protocols/oci/README.md`](internal/protocols/oci/README.md).

---

## Observability

pkgatlas emits OpenTelemetry traces on every OCI operation. Spans include events for tag resolution, blob lookups, digest verification, and errors.

To enable tracing with Jaeger:

```sh
OTEL_ENABLED=true
OTEL_TRACES_ENABLED=true
OTEL_TRACES_EXPORTER=otlp
OTEL_OTLP_ENDPOINT=localhost:4317
OTEL_OTLP_INSECURE=true
```
