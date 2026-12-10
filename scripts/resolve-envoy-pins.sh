#!/usr/bin/env bash
# Resolves coordinated Envoy, go-control-plane/envoy, CNCF xDS, Googleapis,
# gRPC, protoc, and OCI container image pins for a target Envoy release version
# and prints a candidate build/envoy-version.env (or updates it with --write).
#
# Usage:
#   ./scripts/resolve-envoy-pins.sh <go-control-plane-envoy-tag> [--release <envoy-tag>] [--write]
#
# Example:
#   ./scripts/resolve-envoy-pins.sh v1.41.0
#   ./scripts/resolve-envoy-pins.sh v1.41.0 --release v1.41.0 --write
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

if [[ $# -lt 1 ]]; then
  echo "Usage: $0 <go-control-plane-envoy-tag> [--release <envoy-tag>] [--write]" >&2
  exit 2
fi

GCP_ENVOY_TAG="$1"
shift
RELEASE_TAG="${GCP_ENVOY_TAG}"
WRITE_FILE=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --release)
      if [[ $# -lt 2 ]]; then
        echo "Missing argument for --release" >&2
        exit 2
      fi
      RELEASE_TAG="$2"
      shift 2
      ;;
    --write)
      WRITE_FILE=1
      shift
      ;;
    -h|--help)
      echo "Usage: $0 <go-control-plane-envoy-tag> [--release <envoy-tag>] [--write]"
      exit 0
      ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

python3 - "${REPO_ROOT}" "${GCP_ENVOY_TAG}" "${RELEASE_TAG}" "${WRITE_FILE}" <<'PY'
import json
import os
import re
import sys
import urllib.error
import urllib.request

repo_root, gcp_tag, release_tag, write_flag = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4] == "1"

def http_get(url, headers=None):
    req = urllib.request.Request(url, headers=headers or {"User-Agent": "ell-resolve-envoy-pins"})
    tok = os.environ.get("GITHUB_TOKEN") or os.environ.get("GH_TOKEN")
    if tok and "github.com" in url:
        req.add_header("Authorization", f"Bearer {tok}")
    with urllib.request.urlopen(req, timeout=30) as resp:
        return resp.read().decode("utf-8")

def http_json(url):
    return json.loads(http_get(url))

def http_head_ok(url):
    req = urllib.request.Request(url, method="HEAD", headers={"User-Agent": "ell-resolve-envoy-pins"})
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            return 200 <= resp.status < 400
    except urllib.error.HTTPError:
        return False

def read_existing_env(path):
    kv = {}
    if not os.path.exists(path):
        return kv
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            k, v = line.split("=", 1)
            v = v.strip()
            if len(v) >= 2 and v[0] == v[-1] and v[0] in ("'", '"'):
                v = v[1:-1]
            kv[k.strip()] = v
    return kv

existing = read_existing_env(os.path.join(repo_root, "build", "envoy-version.env"))

# 1. Fetch go-control-plane/envoy go.mod at tag envoy/<gcp_tag>.
print(f"Resolving go-control-plane/envoy {gcp_tag}...", file=sys.stderr)
gcp_gomod = http_get(f"https://raw.githubusercontent.com/envoyproxy/go-control-plane/envoy/{gcp_tag}/envoy/go.mod")

def extract_mod_ver(gomod, mod):
    m = re.search(rf"^\s*{re.escape(mod)}\s+(\S+)", gomod, re.M)
    if not m:
        raise RuntimeError(f"module {mod} not found in go-control-plane/envoy@{gcp_tag} go.mod")
    return m.group(1)

cncf_xds_ver = extract_mod_ver(gcp_gomod, "github.com/cncf/xds/go")
protobuf_ver = extract_mod_ver(gcp_gomod, "google.golang.org/protobuf")
pgv_ver = extract_mod_ver(gcp_gomod, "github.com/envoyproxy/protoc-gen-validate")
cel_ver = extract_mod_ver(gcp_gomod, "cel.dev/expr")

# 2. Resolve ENVOY_PROTO_COMMIT from go-control-plane/envoy tag commit message or Makefile,
#    falling back to envoyproxy/envoy release tag commit.
envoy_commit = ""
try:
    ref = http_json(f"https://api.github.com/repos/envoyproxy/go-control-plane/git/ref/tags/envoy/{gcp_tag}")
    obj = ref["object"]
    sha = obj["sha"]
    if obj["type"] == "tag":
        tag_obj = http_json(obj["url"])
        sha = tag_obj["object"]["sha"]
    commit_obj = http_json(f"https://api.github.com/repos/envoyproxy/go-control-plane/commits/{sha}")
    msg = commit_obj.get("commit", {}).get("message", "")
    m = re.search(r"\b([0-9a-f]{40})\b", msg)
    if m:
        envoy_commit = m.group(1)
    if not envoy_commit:
        mk = http_get(f"https://raw.githubusercontent.com/envoyproxy/go-control-plane/envoy/{gcp_tag}/Makefile")
        m = re.search(r"ENVOY_SHA\s*[:?]?=\s*([0-9a-f]{40})", mk)
        if m:
            envoy_commit = m.group(1)
except Exception as e:
    print(f"Warning: could not extract ENVOY_PROTO_COMMIT from go-control-plane tag: {e}", file=sys.stderr)

if not envoy_commit:
    print(f"Falling back to envoyproxy/envoy tag {release_tag}...", file=sys.stderr)
    ref = http_json(f"https://api.github.com/repos/envoyproxy/envoy/git/ref/tags/{release_tag}")
    obj = ref["object"]
    envoy_commit = obj["sha"]
    if obj["type"] == "tag":
        envoy_commit = http_json(obj["url"])["object"]["sha"]

# 3. Resolve full 40-char CNCF_XDS_COMMIT from pseudo-version suffix.
xds_short = cncf_xds_ver.rsplit("-", 1)[-1]
cncf_xds_commit = http_json(f"https://api.github.com/repos/cncf/xds/commits/{xds_short}")["sha"]

# 4. Inspect envoy/api/MODULE.bazel for protobuf version and googleapis hint.
print(f"Inspecting envoyproxy/envoy@{envoy_commit[:12]} api/MODULE.bazel...", file=sys.stderr)
module_bazel = http_get(f"https://raw.githubusercontent.com/envoyproxy/envoy/{envoy_commit}/api/MODULE.bazel")
protoc_ver = existing.get("PROTOC_VERSION", "35.1")
m_pb = re.search(r'bazel_dep\(name\s*=\s*"protobuf",\s*version\s*=\s*"([0-9]+\.[0-9]+(?:\.[0-9]+)?)', module_bazel)
if m_pb:
    protoc_ver = m_pb.group(1)

googleapis_commit = existing.get("GOOGLEAPIS_PROTO_COMMIT", "")
m_gapi = re.search(r'bazel_dep\(name\s*=\s*"googleapis",\s*version\s*=\s*"[^"]*-([0-9a-f]{7,40})"', module_bazel)
if m_gapi:
    try:
        googleapis_commit = http_json(f"https://api.github.com/repos/googleapis/googleapis/commits/{m_gapi.group(1)}")["sha"]
    except Exception:
        pass

grpc_commit = existing.get("GRPC_PROTO_COMMIT", "")

# 5. Fetch protoc release SHA-256 digests from GitHub Releases API.
print(f"Fetching protoc v{protoc_ver} asset SHA-256 digests...", file=sys.stderr)
pb_rel = http_json(f"https://api.github.com/repos/protocolbuffers/protobuf/releases/tags/v{protoc_ver}")
asset_sha = {}
for a in pb_rel.get("assets", []):
    dig = a.get("digest", "")
    if dig.startswith("sha256:"):
        asset_sha[a["name"]] = dig.split(":", 1)[1]

def req_sha(plat):
    name = f"protoc-{protoc_ver}-{plat}.zip"
    if name not in asset_sha:
        raise RuntimeError(f"missing SHA-256 digest for {name} in protobuf v{protoc_ver} release")
    return asset_sha[name]

sha_linux_x86 = req_sha("linux-x86_64")
sha_linux_arm = req_sha("linux-aarch_64")
sha_darwin_arm = req_sha("osx-aarch_64")
sha_darwin_x86 = req_sha("osx-x86_64")

# 6. Resolve digest-pinned ENVOY_IMAGE from Docker Hub.
print(f"Resolving Docker Hub digest for envoyproxy/envoy:{release_tag}...", file=sys.stderr)
dh = http_json(f"https://hub.docker.com/v2/repositories/envoyproxy/envoy/tags/{release_tag}")
img_digest = dh.get("digest")
if not img_digest or not img_digest.startswith("sha256:"):
    raise RuntimeError(f"missing manifest digest for envoyproxy/envoy:{release_tag}")
envoy_image = f"docker.io/envoyproxy/envoy:{release_tag}@{img_digest}"

# 7. Verify Envoy docs URL exists for release_tag.
docs_ver = release_tag
docs_probe = f"https://www.envoyproxy.io/docs/envoy/{docs_ver}/api-v3/config/cluster/v3/cluster.proto.html"
if not http_head_ok(docs_probe):
    print(f"Warning: {docs_probe} did not return 200/3xx; verify ENVOY_DOCS_VERSION manually", file=sys.stderr)

rendered = f"""# =============================================================================
# ELL Pinned Envoy xDS v3 Baseline (Single Source of Truth)
# Updated exclusively via dedicated Envoy upgrade PRs (see docs/ENVOY_UPGRADE.md).
# =============================================================================

# Target Envoy xDS API major version
ENVOY_API_VERSION=v3

# 1. Go Module Pins (must match go.mod exactly)
GO_CONTROL_PLANE_ENVOY_VERSION={gcp_tag}
CNCF_XDS_VERSION={cncf_xds_ver}
PROTOBUF_VERSION={protobuf_ver}
PGV_VERSION={pgv_ver}
CEL_EXPR_VERSION={cel_ver}

# 2. Upstream .proto Source Commits (40-char SHAs matching the Go modules above)
ENVOY_PROTO_COMMIT={envoy_commit}
CNCF_XDS_COMMIT={cncf_xds_commit}
GOOGLEAPIS_PROTO_COMMIT={googleapis_commit}
GRPC_PROTO_COMMIT={grpc_commit}

# 3. Envoy Release Binary Oracle & Documentation Target
ENVOY_RELEASE_VERSION={release_tag}
ENVOY_DOCS_VERSION={docs_ver}
ENVOY_IMAGE={envoy_image}

# 4. Hermetic protoc Toolchain Pin (provides both protoc binary & google/protobuf/*.proto WKTs)
PROTOC_VERSION={protoc_ver}
PROTOC_SHA256_LINUX_X86_64={sha_linux_x86}
PROTOC_SHA256_LINUX_AARCH64={sha_linux_arm}
PROTOC_SHA256_DARWIN_ARM64={sha_darwin_arm}
PROTOC_SHA256_DARWIN_X86_64={sha_darwin_x86}
"""

if write_flag:
    out_path = os.path.join(repo_root, "build", "envoy-version.env")
    with open(out_path, "w", encoding="utf-8") as f:
        f.write(rendered)
    print(f"Wrote {out_path}", file=sys.stderr)
else:
    sys.stdout.write(rendered)
PY
