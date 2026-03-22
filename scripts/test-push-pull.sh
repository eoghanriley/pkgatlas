#!/usr/bin/env bash
set -euo pipefail

REGISTRY="${REGISTRY:-localhost:8080}"
IMAGE="alpine:latest"
LOCAL_TAG="${REGISTRY}/alpine:latest"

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
