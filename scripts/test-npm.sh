#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "Usage: $0 <org> [package-name] [version]"
  echo ""
  echo "  org           pkgatlas org to publish under (e.g. acme)"
  echo "  package-name  npm package name, may be scoped (default: @test/hello)"
  echo "  version       version to publish (default: 1.0.0)"
  echo ""
  echo "Examples:"
  echo "  $0 acme"
  echo "  $0 acme lodash 4.17.21"
  echo "  $0 acme @clerk/nextjs 5.0.0"
  exit 1
}

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
  usage
fi

if [[ $# -lt 1 ]]; then
  usage
fi

ORG="$1"
PKG_NAME="${2:-@test/hello}"
VERSION="${3:-1.0.0}"
REGISTRY="${REGISTRY:-localhost:8080}"
REGISTRY_URL="http://${REGISTRY}/npm/${ORG}"

# Derive the tarball filename: strip @scope/ prefix if present
BASE_NAME="${PKG_NAME##*/}"
TARBALL="${BASE_NAME}-${VERSION}.tgz"

echo "Registry : ${REGISTRY_URL}"
echo "Package  : ${PKG_NAME}@${VERSION}"
echo "Tarball  : ${TARBALL}"
echo ""

# ---------------------------------------------------------------------------
# Build a minimal valid .tgz in a temp directory
# ---------------------------------------------------------------------------
WORKDIR="$(mktemp -d)"
trap 'rm -rf "${WORKDIR}"' EXIT

PKG_DIR="${WORKDIR}/package"
mkdir -p "${PKG_DIR}"

cat > "${PKG_DIR}/package.json" <<EOF
{
  "name": "${PKG_NAME}",
  "version": "${VERSION}",
  "description": "pkgatlas npm test package",
  "main": "index.js",
  "license": "MIT"
}
EOF

cat > "${PKG_DIR}/index.js" <<EOF
module.exports = { name: "${PKG_NAME}", version: "${VERSION}" };
EOF

TARBALL_PATH="${WORKDIR}/${TARBALL}"
tar -czf "${TARBALL_PATH}" -C "${WORKDIR}" package

TARBALL_B64="$(base64 -w 0 < "${TARBALL_PATH}")"
TARBALL_SIZE="$(wc -c < "${TARBALL_PATH}")"
TARBALL_SHA="$(sha256sum "${TARBALL_PATH}" | cut -d' ' -f1)"

# ---------------------------------------------------------------------------
# Publish
# ---------------------------------------------------------------------------
echo "==> Publishing ${PKG_NAME}@${VERSION}..."

PUBLISH_BODY="$(cat <<EOF
{
  "name": "${PKG_NAME}",
  "description": "pkgatlas npm test package",
  "dist-tags": { "latest": "${VERSION}" },
  "versions": {
    "${VERSION}": {
      "name": "${PKG_NAME}",
      "version": "${VERSION}",
      "description": "pkgatlas npm test package",
      "main": "index.js",
      "license": "MIT",
      "dist": {
        "tarball": "",
        "shasum": "${TARBALL_SHA}"
      }
    }
  },
  "_attachments": {
    "${TARBALL}": {
      "content_type": "application/octet-stream",
      "data": "${TARBALL_B64}",
      "length": ${TARBALL_SIZE}
    }
  }
}
EOF
)"

curl -sf -X PUT "${REGISTRY_URL}/${PKG_NAME}" \
  -H "Content-Type: application/json" \
  -d "${PUBLISH_BODY}"
echo ""

# ---------------------------------------------------------------------------
# Fetch package metadata
# ---------------------------------------------------------------------------
echo "==> Fetching package metadata..."
curl -sf "${REGISTRY_URL}/${PKG_NAME}" | python3 -m json.tool 2>/dev/null || \
  curl -sf "${REGISTRY_URL}/${PKG_NAME}"
echo ""

# ---------------------------------------------------------------------------
# Fetch specific version
# ---------------------------------------------------------------------------
echo "==> Fetching version ${VERSION}..."
curl -sf "${REGISTRY_URL}/${PKG_NAME}/${VERSION}" | python3 -m json.tool 2>/dev/null || \
  curl -sf "${REGISTRY_URL}/${PKG_NAME}/${VERSION}"
echo ""

# ---------------------------------------------------------------------------
# Dist-tags
# ---------------------------------------------------------------------------
echo "==> Listing dist-tags..."
curl -sf "${REGISTRY_URL}/-/package/${PKG_NAME}/dist-tags" | python3 -m json.tool 2>/dev/null || \
  curl -sf "${REGISTRY_URL}/-/package/${PKG_NAME}/dist-tags"
echo ""

echo "==> Setting dist-tag 'next' → ${VERSION}..."
curl -sf -X PUT "${REGISTRY_URL}/-/package/${PKG_NAME}/dist-tags/next" \
  -H "Content-Type: application/json" \
  -d "\"${VERSION}\""
echo ""

echo "==> Verifying dist-tag 'next'..."
curl -sf "${REGISTRY_URL}/-/package/${PKG_NAME}/dist-tags/next" | python3 -m json.tool 2>/dev/null || \
  curl -sf "${REGISTRY_URL}/-/package/${PKG_NAME}/dist-tags/next"
echo ""

echo "==> Deleting dist-tag 'next'..."
curl -sf -X DELETE "${REGISTRY_URL}/-/package/${PKG_NAME}/dist-tags/next"
echo ""

# ---------------------------------------------------------------------------
# Download tarball and verify
# ---------------------------------------------------------------------------
DOWNLOAD_PATH="${WORKDIR}/downloaded-${TARBALL}"

echo "==> Downloading tarball..."
curl -sf -o "${DOWNLOAD_PATH}" "${REGISTRY_URL}/${PKG_NAME}/-/${TARBALL}"

echo "==> Verifying tarball integrity..."
ORIGINAL_SHA="$(sha256sum "${TARBALL_PATH}" | cut -d' ' -f1)"
DOWNLOADED_SHA="$(sha256sum "${DOWNLOAD_PATH}" | cut -d' ' -f1)"
if [[ "${ORIGINAL_SHA}" != "${DOWNLOADED_SHA}" ]]; then
  echo "Error: sha256 mismatch"
  echo "  uploaded  : ${ORIGINAL_SHA}"
  echo "  downloaded: ${DOWNLOADED_SHA}"
  exit 1
fi

ORIGINAL_SIZE="$(wc -c < "${TARBALL_PATH}")"
DOWNLOADED_SIZE="$(wc -c < "${DOWNLOAD_PATH}")"
if [[ "${ORIGINAL_SIZE}" -ne "${DOWNLOADED_SIZE}" ]]; then
  echo "Error: size mismatch (uploaded ${ORIGINAL_SIZE} bytes, downloaded ${DOWNLOADED_SIZE} bytes)"
  exit 1
fi

echo ""
echo "✓ Publish, metadata fetch, version fetch, dist-tags, and tarball download all successful"
