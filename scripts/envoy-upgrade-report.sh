#!/usr/bin/env bash
# Generates a Markdown schema impact report comparing the bundled Envoy
# protodocs at BASE_REF (default: HEAD) against the working tree's
# internal/protodocs/envoy_v3_docs.json.gz.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BASE_REF="${1:-HEAD}"

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT

OLD_GZ="${WORK_DIR}/old_envoy_v3_docs.json.gz"
NEW_GZ="${REPO_ROOT}/internal/protodocs/envoy_v3_docs.json.gz"

if ! git -C "${REPO_ROOT}" show "${BASE_REF}:internal/protodocs/envoy_v3_docs.json.gz" > "${OLD_GZ}" 2>/dev/null; then
  echo "error: unable to read internal/protodocs/envoy_v3_docs.json.gz at git ref ${BASE_REF}" >&2
  exit 1
fi

(cd "${REPO_ROOT}" && go run ./cmd/gen-protodocs --diff-from "${OLD_GZ}" --diff-to "${NEW_GZ}")
