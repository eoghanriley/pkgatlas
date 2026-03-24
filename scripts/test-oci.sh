#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "Usage: $0 [image]"
  echo ""
  echo "  image  image to push/pull (default: alpine:latest)"
  echo ""
  echo "Example: $0 ubuntu:24.04"
  exit 1
}

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
  usage
fi

REGISTRY="${REGISTRY:-localhost:8080}"
IMAGE="${1:-alpine:latest}"
LOCAL_TAG="${REGISTRY}/${IMAGE}"

echo "==> Pulling ${IMAGE} from Docker Hub..."
podman pull "${IMAGE}"

echo "==> Tagging as ${LOCAL_TAG}..."
podman tag "${IMAGE}" "${LOCAL_TAG}"

echo "==> Pushing to pkgatlas registry..."
podman push "${LOCAL_TAG}" --tls-verify=false

echo "==> Removing local copy..."
podman rmi "${LOCAL_TAG}"

echo "==> Pulling back from pkgatlas registry..."
podman pull "${LOCAL_TAG}" --tls-verify=false

echo "==> Verifying image exists locally..."
podman image inspect "${LOCAL_TAG}" > /dev/null

echo ""
echo "✓ Push and pull successful"
