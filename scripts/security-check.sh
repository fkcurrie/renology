#!/usr/bin/env bash
# Pre-deploy CVE & security gate for Renology.
# Usage:
#   ./scripts/security-check.sh
#   ./scripts/security-check.sh --image <docker-image-tag>
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IMAGE_TAG=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --image) IMAGE_TAG="${2:-}"; shift 2 ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done

cd "${ROOT_DIR}"

echo "==> [1/3] Running govulncheck (reachable Go stdlib & module CVEs)..."
if command -v govulncheck >/dev/null 2>&1; then
  govulncheck ./...
elif [[ -x "$(go env GOPATH)/bin/govulncheck" ]]; then
  "$(go env GOPATH)/bin/govulncheck" ./...
else
  go run golang.org/x/vuln/cmd/govulncheck@latest ./...
fi

echo "==> [2/3] Running Trivy filesystem scan (Go modules, secrets, Dockerfile misconfigs)..."
trivy fs --scanners vuln,secret,misconfig --severity CRITICAL,HIGH --exit-code 1 --no-progress .

if [[ -n "${IMAGE_TAG}" ]]; then
  echo "==> [3/3] Running Trivy container image scan on ${IMAGE_TAG}..."
  # Keep the temp dir under ROOT_DIR with world-readable modes so Snap-confined trivy can read image.tar.
  SCAN_DIR="$(mktemp -d "${ROOT_DIR}/trivy_tmp_scan.XXXXXX")"
  chmod 0755 "${SCAN_DIR}"
  trap 'rm -rf "${SCAN_DIR}"' EXIT
  docker save "${IMAGE_TAG}" > "${SCAN_DIR}/image.tar"
  chmod 0644 "${SCAN_DIR}/image.tar"
  trivy image --input "${SCAN_DIR}/image.tar" --scanners vuln --severity CRITICAL,HIGH --exit-code 1 --no-progress
else
  echo "==> [3/3] Skipping container image scan (pass --image <tag> to scan built image)."
fi

echo "✅ Security & CVE gate PASSED (0 reachable Go CVEs, 0 HIGH/CRITICAL Trivy findings)."
