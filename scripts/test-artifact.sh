#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "Usage: $0 <filepath> <name> <version>"
  echo ""
  echo "  filepath  path to the file to upload"
  echo "  name      artifact name, may include org prefix (e.g. myorg/mytool)"
  echo "  version   version string (e.g. 1.0.0)"
  echo ""
  echo "Example: $0 ./mytool-1.0.0.tar.gz myorg/mytool 1.0.0"
  exit 1
}

if [[ $# -lt 3 ]]; then
  usage
fi

FILEPATH="$1"
NAME="$2"
VERSION="$3"
REGISTRY="${REGISTRY:-localhost:8080}"

if [[ ! -f "${FILEPATH}" ]]; then
  echo "Error: file not found: ${FILEPATH}"
  exit 1
fi

FILENAME="$(basename "${FILEPATH}")"
BASE_URL="http://${REGISTRY}/artifacts/${NAME}/${VERSION}/${FILENAME}"

echo "==> Uploading ${FILEPATH} as ${NAME}/${VERSION}/${FILENAME}..."
curl -sf -X PUT "${BASE_URL}" \
  --data-binary "@${FILEPATH}" \
  --header "Content-Type: application/octet-stream"
echo ""

echo "==> Checking artifact exists (HEAD)..."
curl -sf -I "${BASE_URL}"

echo "==> Listing versions for ${NAME}..."
curl -sf "http://${REGISTRY}/artifacts/${NAME}/versions" | python3 -m json.tool 2>/dev/null || \
curl -sf "http://${REGISTRY}/artifacts/${NAME}/versions"
echo ""

DOWNLOAD_PATH="$(mktemp --suffix="-${FILENAME}")"
echo "==> Downloading to ${DOWNLOAD_PATH}..."
curl -sf -o "${DOWNLOAD_PATH}" "${BASE_URL}"

echo "==> Verifying file size matches..."
ORIGINAL_SIZE="$(wc -c < "${FILEPATH}")"
DOWNLOADED_SIZE="$(wc -c < "${DOWNLOAD_PATH}")"
if [[ "${ORIGINAL_SIZE}" -ne "${DOWNLOADED_SIZE}" ]]; then
  echo "Error: size mismatch (uploaded ${ORIGINAL_SIZE} bytes, downloaded ${DOWNLOADED_SIZE} bytes)"
  rm -f "${DOWNLOAD_PATH}"
  exit 1
fi

rm -f "${DOWNLOAD_PATH}"

echo ""
echo "✓ Upload, head, list, and download successful"
