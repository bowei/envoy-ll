#!/usr/bin/env bash
# Fetches pinned upstream Envoy, CNCF xDS, Googleapis, and gRPC .proto sources
# matching build/envoy-version.env, compiles a FileDescriptorSet with
# --include_source_info, and generates internal/protodocs/envoy_v3_docs.json.gz.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=../build/envoy-version.env
source "${REPO_ROOT}/build/envoy-version.env"

CACHE_DIR="${PROTODOCS_CACHE_DIR:-/tmp/ell-protodocs-cache}"
FETCH_ONLY=0
NO_FETCH=0
for arg in "$@"; do
  case "${arg}" in
    --fetch-only) FETCH_ONLY=1 ;;
    --no-fetch) NO_FETCH=1 ;;
    *) echo "Unknown argument: ${arg}" >&2; exit 2 ;;
  esac
done

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT

mkdir -p "${CACHE_DIR}"

fetch_sparse_git() {
  local name="$1"
  local url="$2"
  local commit="$3"
  shift 3
  local dest="${CACHE_DIR}/${name}-${commit}"
  if [[ -f "${dest}/.ready" ]]; then
    echo "Using cached ${name}@${commit}" >&2
    return
  fi
  echo "Fetching ${name}@${commit}..." >&2
  rm -rf "${dest}"
  mkdir -p "${dest}"
  git -C "${dest}" init -q
  git -C "${dest}" remote add origin "${url}"
  if [[ $# -gt 0 ]]; then
    git -C "${dest}" sparse-checkout init --cone
    git -C "${dest}" sparse-checkout set "$@"
  fi
  git -C "${dest}" fetch -q --depth=1 --filter=blob:none origin "${commit}"
  git -C "${dest}" checkout -q FETCH_HEAD
  touch "${dest}/.ready"
}

# 1. Fetch upstream proto repositories at pinned commits.
if [[ "${NO_FETCH}" -eq 0 ]]; then
  fetch_sparse_git "envoy" "https://github.com/envoyproxy/envoy.git" "${ENVOY_PROTO_COMMIT}" "api"
  fetch_sparse_git "xds" "https://github.com/cncf/xds.git" "${CNCF_XDS_COMMIT}" "xds" "udpa"
  fetch_sparse_git "googleapis" "https://github.com/googleapis/googleapis.git" "${GOOGLEAPIS_PROTO_COMMIT}" "google/api" "google/rpc"
  fetch_sparse_git "grpc-proto" "https://github.com/grpc/grpc-proto.git" "${GRPC_PROTO_COMMIT}" "grpc/binlog"
fi

if [[ "${FETCH_ONLY}" -eq 1 ]]; then
  echo "Fetched upstream protos into ${CACHE_DIR}" >&2
  exit 0
fi

# 2. Locate local Go module cache proto dependencies (PGV, CEL) & system protobuf WKTs.
GOMODCACHE="$(go env GOMODCACHE)"
PGV_DIR="$(go list -m -f '{{.Dir}}' github.com/envoyproxy/protoc-gen-validate)"
CEL_DIR="$(go list -m -f '{{.Dir}}' cel.dev/expr)/proto"
PROTOBUF_INC="${PROTOBUF_INCLUDE_DIR:-/usr/include}"

ENVOY_API_DIR="${CACHE_DIR}/envoy-${ENVOY_PROTO_COMMIT}/api"
XDS_DIR="${CACHE_DIR}/xds-${CNCF_XDS_COMMIT}"
GOOGLEAPIS_DIR="${CACHE_DIR}/googleapis-${GOOGLEAPIS_PROTO_COMMIT}"
GRPC_DIR="${CACHE_DIR}/grpc-proto-${GRPC_PROTO_COMMIT}"

# 3. Get the exact list of .proto files registered in ELL's SchemaRegistry.
FILE_LIST="${WORK_DIR}/proto_files.txt"
(cd "${REPO_ROOT}" && go run ./cmd/gen-protodocs --list-registry-files) > "${FILE_LIST}"

# Filter to files that actually exist in our include roots (skip go_features.proto if not in system /usr/include).
COMPILE_LIST="${WORK_DIR}/compile_files.txt"
MISSING_LIST="${WORK_DIR}/missing_files.txt"
: > "${COMPILE_LIST}"
: > "${MISSING_LIST}"

INC_DIRS=(
  "${ENVOY_API_DIR}"
  "${XDS_DIR}"
  "${PGV_DIR}"
  "${CEL_DIR}"
  "${GOOGLEAPIS_DIR}"
  "${GRPC_DIR}"
  "${PROTOBUF_INC}"
)

while IFS= read -r rel; do
  [[ -z "${rel}" ]] && continue
  found=0
  for d in "${INC_DIRS[@]}"; do
    if [[ -f "${d}/${rel}" ]]; then
      echo "${rel}" >> "${COMPILE_LIST}"
      found=1
      break
    fi
  done
  if [[ "${found}" -eq 0 ]]; then
    echo "${rel}" >> "${MISSING_LIST}"
  fi
done < "${FILE_LIST}"

if [[ -s "${MISSING_LIST}" ]]; then
  echo "Warning: proto files not found in include paths:" >&2
  sed 's/^/  - /' "${MISSING_LIST}" >&2
fi

# 4. Run protoc with --include_imports --include_source_info.
DESCRIPTOR_SET="${WORK_DIR}/envoy_v3_docs.pb"
PROTOC_ARGS=(
  --include_imports
  --include_source_info
  -o "${DESCRIPTOR_SET}"
)
for d in "${INC_DIRS[@]}"; do
  PROTOC_ARGS+=(-I "${d}")
done

mapfile -t PROTO_FILES < "${COMPILE_LIST}"
echo "Compiling ${#PROTO_FILES[@]} proto files with protoc..." >&2
protoc "${PROTOC_ARGS[@]}" "${PROTO_FILES[@]}"

# 5. Extract and compress docstrings JSON.
OUT_GZ="${REPO_ROOT}/internal/protodocs/envoy_v3_docs.json.gz"
EXTRA_ARGS=()
if [[ -n "${OUT_JSON:-}" ]]; then
  EXTRA_ARGS+=(--out-json "${OUT_JSON}")
fi

(cd "${REPO_ROOT}" && go run ./cmd/gen-protodocs \
  --descriptor-set "${DESCRIPTOR_SET}" \
  --envoy-version "${GO_CONTROL_PLANE_ENVOY_VERSION}" \
  --source "envoy=${ENVOY_PROTO_COMMIT}" \
  --source "xds=${CNCF_XDS_COMMIT}" \
  --source "googleapis=${GOOGLEAPIS_PROTO_COMMIT}" \
  --source "grpc=${GRPC_PROTO_COMMIT}" \
  --match-registry \
  --out-gzip "${OUT_GZ}" \
  "${EXTRA_ARGS[@]}")
