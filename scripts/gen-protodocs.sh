#!/usr/bin/env bash
# Fetches pinned upstream Envoy, CNCF xDS, Googleapis, gRPC .proto sources and a
# SHA-256-verified official protoc release (which also supplies pinned WKT
# google/protobuf/*.proto files) matching build/envoy-version.env, compiles a
# FileDescriptorSet with --include_source_info, verifies 1:1 field/enum parity
# against ELL's SchemaRegistry, and writes internal/protodocs/envoy_v3_docs.json.gz.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=../build/envoy-version.env
source "${REPO_ROOT}/build/envoy-version.env"

CACHE_DIR="${PROTODOCS_CACHE_DIR:-/tmp/ell-protodocs-cache}"
FETCH_ONLY=0
NO_FETCH=0
SYSTEM_PROTOC=0
for arg in "$@"; do
  case "${arg}" in
    --fetch-only) FETCH_ONLY=1 ;;
    --no-fetch) NO_FETCH=1 ;;
    --system-protoc) SYSTEM_PROTOC=1 ;;
    *) echo "Unknown argument: ${arg}" >&2; exit 2 ;;
  esac
done

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT

mkdir -p "${CACHE_DIR}"

sha256_file() {
  local path="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${path}" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "${path}" | awk '{print $1}'
  else
    echo "error: neither sha256sum nor shasum found" >&2
    exit 1
  fi
}

resolve_protoc_platform() {
  local os arch
  os="$(uname -s)"
  arch="$(uname -m)"
  case "${os}:${arch}" in
    Linux:x86_64|Linux:amd64)
      PROTOC_PLATFORM="linux-x86_64"
      PROTOC_EXPECTED_SHA256="${PROTOC_SHA256_LINUX_X86_64}"
      ;;
    Linux:aarch64|Linux:arm64)
      PROTOC_PLATFORM="linux-aarch_64"
      PROTOC_EXPECTED_SHA256="${PROTOC_SHA256_LINUX_AARCH64}"
      ;;
    Darwin:arm64|Darwin:aarch64)
      PROTOC_PLATFORM="osx-aarch_64"
      PROTOC_EXPECTED_SHA256="${PROTOC_SHA256_DARWIN_ARM64}"
      ;;
    Darwin:x86_64|Darwin:amd64)
      PROTOC_PLATFORM="osx-x86_64"
      PROTOC_EXPECTED_SHA256="${PROTOC_SHA256_DARWIN_X86_64}"
      ;;
    *)
      echo "error: unsupported platform ${os}/${arch} for hermetic protoc (pass --system-protoc to override)" >&2
      exit 1
      ;;
  esac
}

ensure_hermetic_protoc() {
  resolve_protoc_platform
  local dest="${CACHE_DIR}/protoc-${PROTOC_VERSION}-${PROTOC_PLATFORM}"
  local zip_name="protoc-${PROTOC_VERSION}-${PROTOC_PLATFORM}.zip"
  local url="https://github.com/protocolbuffers/protobuf/releases/download/v${PROTOC_VERSION}/${zip_name}"

  if [[ -f "${dest}/.ready" ]] && [[ "$(cat "${dest}/.ready")" == "${PROTOC_EXPECTED_SHA256}" ]] && [[ -x "${dest}/bin/protoc" ]]; then
    echo "Using cached protoc ${PROTOC_VERSION} (${PROTOC_PLATFORM})" >&2
    PROTOC_BIN="${dest}/bin/protoc"
    PROTOBUF_INC="${dest}/include"
    return
  fi

  if [[ "${NO_FETCH}" -eq 1 ]]; then
    echo "error: cached hermetic protoc ${PROTOC_VERSION} not found in ${dest} (run without --no-fetch first)" >&2
    exit 1
  fi

  echo "Fetching protoc ${PROTOC_VERSION} (${PROTOC_PLATFORM})..." >&2
  local tmp_zip="${WORK_DIR}/${zip_name}"
  curl -fsSL -o "${tmp_zip}" "${url}"

  local actual_sha
  actual_sha="$(sha256_file "${tmp_zip}")"
  if [[ "${actual_sha}" != "${PROTOC_EXPECTED_SHA256}" ]]; then
    echo "error: SHA-256 mismatch for ${zip_name}: got ${actual_sha}, want ${PROTOC_EXPECTED_SHA256}" >&2
    exit 1
  fi

  rm -rf "${dest}"
  mkdir -p "${dest}"
  if command -v unzip >/dev/null 2>&1; then
    unzip -q -o "${tmp_zip}" -d "${dest}"
  else
    python3 -m zipfile -e "${tmp_zip}" "${dest}"
  fi
  chmod +x "${dest}/bin/protoc"
  printf '%s\n' "${PROTOC_EXPECTED_SHA256}" > "${dest}/.ready"

  PROTOC_BIN="${dest}/bin/protoc"
  PROTOBUF_INC="${dest}/include"
}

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

# 1. Resolve pinned protoc (and its bundled WKT include/google/protobuf/*.proto).
if [[ "${SYSTEM_PROTOC}" -eq 1 ]]; then
  PROTOC_BIN="${PROTOC_BIN:-protoc}"
  PROTOBUF_INC="${PROTOBUF_INCLUDE_DIR:-/usr/include}"
  echo "Warning: using system protoc ($( "${PROTOC_BIN}" --version )) and ${PROTOBUF_INC}; output may differ from pinned protoc ${PROTOC_VERSION}" >&2
else
  ensure_hermetic_protoc
fi

# 2. Fetch upstream proto repositories at pinned commits.
if [[ "${NO_FETCH}" -eq 0 ]]; then
  fetch_sparse_git "envoy" "https://github.com/envoyproxy/envoy.git" "${ENVOY_PROTO_COMMIT}" "api"
  fetch_sparse_git "xds" "https://github.com/cncf/xds.git" "${CNCF_XDS_COMMIT}" "xds" "udpa"
  fetch_sparse_git "googleapis" "https://github.com/googleapis/googleapis.git" "${GOOGLEAPIS_PROTO_COMMIT}" "google/api" "google/rpc"
  fetch_sparse_git "grpc-proto" "https://github.com/grpc/grpc-proto.git" "${GRPC_PROTO_COMMIT}" "grpc/binlog"
else
  for cached_repo in \
    "${CACHE_DIR}/envoy-${ENVOY_PROTO_COMMIT}" \
    "${CACHE_DIR}/xds-${CNCF_XDS_COMMIT}" \
    "${CACHE_DIR}/googleapis-${GOOGLEAPIS_PROTO_COMMIT}" \
    "${CACHE_DIR}/grpc-proto-${GRPC_PROTO_COMMIT}"; do
    if [[ ! -f "${cached_repo}/.ready" ]]; then
      echo "error: --no-fetch set but cached proto repo ${cached_repo} is missing (run without --no-fetch first)" >&2
      exit 1
    fi
  done
fi

if [[ "${FETCH_ONLY}" -eq 1 ]]; then
  echo "Fetched upstream protos and pinned protoc into ${CACHE_DIR}" >&2
  exit 0
fi

# 3. Locate local Go module cache proto dependencies (PGV, CEL).
PGV_DIR="$(go list -m -f '{{.Dir}}' github.com/envoyproxy/protoc-gen-validate)"
CEL_DIR="$(go list -m -f '{{.Dir}}' cel.dev/expr)/proto"

ENVOY_API_DIR="${CACHE_DIR}/envoy-${ENVOY_PROTO_COMMIT}/api"
XDS_DIR="${CACHE_DIR}/xds-${CNCF_XDS_COMMIT}"
GOOGLEAPIS_DIR="${CACHE_DIR}/googleapis-${GOOGLEAPIS_PROTO_COMMIT}"
GRPC_DIR="${CACHE_DIR}/grpc-proto-${GRPC_PROTO_COMMIT}"

# 4. Build gen-protodocs once and query the exact list of .proto files in ELL's SchemaRegistry.
GEN_PROTODOCS_BIN="${WORK_DIR}/gen-protodocs"
(cd "${REPO_ROOT}" && go build -o "${GEN_PROTODOCS_BIN}" ./cmd/gen-protodocs)

FILE_LIST="${WORK_DIR}/proto_files.txt"
"${GEN_PROTODOCS_BIN}" --list-registry-files > "${FILE_LIST}"

# Filter to files that exist in our pinned include roots (e.g., skip go_features.proto if absent).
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
  echo "Note: proto files not found in pinned include paths:" >&2
  sed 's/^/  - /' "${MISSING_LIST}" >&2
fi

# 5. Run pinned protoc with --include_imports --include_source_info.
DESCRIPTOR_SET="${WORK_DIR}/envoy_v3_docs.pb"
PROTOC_ARGS=(
  --include_imports
  --include_source_info
  -o "${DESCRIPTOR_SET}"
)
for d in "${INC_DIRS[@]}"; do
  PROTOC_ARGS+=(-I "${d}")
done

PROTO_FILES=()
while IFS= read -r rel; do
  [[ -n "${rel}" ]] && PROTO_FILES+=("${rel}")
done < "${COMPILE_LIST}"
echo "Compiling ${#PROTO_FILES[@]} proto files with ${PROTOC_BIN} ($("${PROTOC_BIN}" --version))..." >&2
"${PROTOC_BIN}" "${PROTOC_ARGS[@]}" "${PROTO_FILES[@]}"

# 6. Extract, verify 1:1 SchemaRegistry parity, and compress docstrings JSON.
OUT_GZ="${OUT_GZ:-${REPO_ROOT}/internal/protodocs/envoy_v3_docs.json.gz}"
EXTRA_ARGS=()
if [[ -n "${OUT_JSON:-}" ]]; then
  EXTRA_ARGS+=(--out-json "${OUT_JSON}")
fi

"${GEN_PROTODOCS_BIN}" \
  --descriptor-set "${DESCRIPTOR_SET}" \
  --manifest "${REPO_ROOT}/build/envoy-version.env" \
  --match-registry \
  --verify-registry-match \
  --out-gzip "${OUT_GZ}" \
  ${EXTRA_ARGS[@]+"${EXTRA_ARGS[@]}"}
