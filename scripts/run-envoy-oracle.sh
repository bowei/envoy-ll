#!/usr/bin/env bash
# Executes TestConformanceC5EnvoyOracle against the digest-pinned ENVOY_IMAGE
# declared in build/envoy-version.env (or a version-verified ELL_ENVOY_BIN).
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=../build/envoy-version.env
source "${REPO_ROOT}/build/envoy-version.env"

EXPECTED_VER="${ENVOY_RELEASE_VERSION#v}"
WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT

if [[ -n "${ELL_ENVOY_BIN:-}" ]]; then
  echo "Verifying explicit ELL_ENVOY_BIN=${ELL_ENVOY_BIN} against Envoy ${ENVOY_RELEASE_VERSION}..." >&2
  ver_out="$("${ELL_ENVOY_BIN}" --version 2>&1 || true)"
  if [[ "${ver_out}" != *"/${EXPECTED_VER}/"* ]] && [[ "${ver_out}" != *" ${EXPECTED_VER} "* ]]; then
    echo "error: ELL_ENVOY_BIN version mismatch (want ${ENVOY_RELEASE_VERSION}):" >&2
    echo "  ${ver_out}" >&2
    exit 1
  fi
  ORACLE_BIN="${ELL_ENVOY_BIN}"
else
  CONTAINER_CLI="${CONTAINER_CLI:-}"
  if [[ -z "${CONTAINER_CLI}" ]]; then
    if command -v docker >/dev/null 2>&1; then
      CONTAINER_CLI="docker"
    elif command -v podman >/dev/null 2>&1; then
      CONTAINER_CLI="podman"
    else
      echo "error: neither docker nor podman found (and ELL_ENVOY_BIN is unset)" >&2
      exit 1
    fi
  fi

  echo "Verifying digest-pinned Envoy oracle image ${ENVOY_IMAGE}..." >&2
  ver_out="$("${CONTAINER_CLI}" run --rm "${ENVOY_IMAGE}" envoy --version 2>&1)"
  echo "  ${ver_out}" >&2
  if [[ "${ver_out}" != *"/${EXPECTED_VER}/"* ]] && [[ "${ver_out}" != *" ${EXPECTED_VER} "* ]]; then
    echo "error: container image ${ENVOY_IMAGE} did not report Envoy ${ENVOY_RELEASE_VERSION}" >&2
    exit 1
  fi

  ORACLE_BIN="${WORK_DIR}/envoy-oracle-wrapper.sh"
  cat > "${ORACLE_BIN}" <<EOF
#!/usr/bin/env bash
set -euo pipefail
CONFIG_PATH=""
EXT=".yaml"
ARGS=()
while [[ \$# -gt 0 ]]; do
  case "\$1" in
    --config-path)
      CONFIG_PATH="\$2"
      case "\${CONFIG_PATH}" in
        *.json) EXT=".json" ;;
        *) EXT=".yaml" ;;
      esac
      ARGS+=(--config-path "/tmp/ell-oracle\${EXT}")
      shift 2
      ;;
    *)
      ARGS+=("\$1")
      shift
      ;;
  esac
done
if [[ -n "\${CONFIG_PATH}" ]]; then
  exec "${CONTAINER_CLI}" run --rm -i "${ENVOY_IMAGE}" sh -c 'cat > "/tmp/ell-oracle'"\${EXT}"'" && exec envoy "\$@"' _ "\${ARGS[@]}" < "\${CONFIG_PATH}"
else
  exec "${CONTAINER_CLI}" run --rm "${ENVOY_IMAGE}" envoy "\${ARGS[@]}"
fi
EOF
  chmod +x "${ORACLE_BIN}"
fi

cd "${REPO_ROOT}"
ELL_REQUIRE_ENVOY_ORACLE=1 ELL_ENVOY_BIN="${ORACLE_BIN}" \
  go test -v ./test/conformance -run TestConformanceC5EnvoyOracle
