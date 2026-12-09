# Proposal 07: Deterministic Envoy Version Pinning & Upgrade Process

> **Component**: Cross-Cutting Infrastructure (`build/envoy-version.env`, `internal/envoyver`, `cmd/gen-envoy-pins`, `cmd/gen-envoyv3init`, `cmd/gen-protodocs`, `scripts/`)
> **Status**: Implemented
> **Authoritative Spec**: [BUILD_PLAN.md](../BUILD_PLAN.md) (ADR-002, ADR-003, ADR-005) & [Proposal 06](06-verification-conformance.md)

---

## 1. Overview & Goals

ELL couples to a target Envoy xDS v3 baseline across six surfaces:

1. **Go Schema Modules** (`go.mod` / `go.sum`: `go-control-plane/envoy`, `cncf/xds/go`, `google.golang.org/protobuf`, `protoc-gen-validate`, `cel.dev/expr`).
2. **Bundled Descriptor Registration** (`internal/schema/envoyv3init/init.go`).
3. **Bundled Protobuf Docstrings** (`internal/protodocs/envoy_v3_docs.json.gz`).
4. **Tier-1 / Curated Schema Tables & Sugar Docs** (`internal/schema/tier.go`, `internal/schema/bytesize.go`, `internal/decompiler/accounting.go`, `internal/cli/html_docs*.go`).
5. **Version Metadata & External Doc Links** (`ell version`, `doc_inspector.js`, `docs/language-reference.html`, `examples/diff/diff.html`).
6. **Live Envoy Validation Oracle** (`TestConformanceC5EnvoyOracle` via `envoy --mode validate`).

### Locked Policy Decisions

- **Release-Aligned Pinning**: `go-control-plane/envoy` is always pinned to a version whose `ENVOY_PROTO_COMMIT` aligns with an official tagged `envoyproxy/envoy:vX.Y.Z` release. The C-5 validation oracle runs against that release's immutable OCI digest (`@sha256:...`), and interactive HTML doc links resolve against `https://www.envoyproxy.io/docs/envoy/<ENVOY_DOCS_VERSION>/api-v3/...`.
- **Hermetic `protoc` + Bundled WKTs**: `scripts/gen-protodocs.sh` downloads the SHA-256-verified official `protoc-<PROTOC_VERSION>-<platform>.zip` archive into `${PROTODOCS_CACHE_DIR}` and uses its bundled `include/google/protobuf/*.proto` files as the WKT include root, eliminating all dependence on host `/usr/include` or `$PATH` `protoc`.
- **Dedicated Upgrade PRs**: Envoy version bumps land in standalone PRs with an automated schema impact report, never mixed with unrelated language or feature changes.

---

## 2. Single Authoritative Pin Manifest (`build/envoy-version.env`)

`build/envoy-version.env` is the sole human-edited pin file. It uses strict `KEY=VALUE` lines (no shell interpolation) so bash, Make, CI, and Go (`internal/envoyver.ParseEnvFile`) all consume it natively without external JSON/YAML parsers.

| Group | Keys | Consumer(s) |
|---|---|---|
| **API Version** | `ENVOY_API_VERSION=v3` | `internal/envoyver`, `docs/language-reference.html` |
| **Go Module Pins** | `GO_CONTROL_PLANE_ENVOY_VERSION`, `CNCF_XDS_VERSION`, `PROTOBUF_VERSION`, `PGV_VERSION`, `CEL_EXPR_VERSION` | `go.mod` lockstep test, `protodocs.Sources` |
| **Upstream `.proto` Commits** | `ENVOY_PROTO_COMMIT`, `CNCF_XDS_COMMIT`, `GOOGLEAPIS_PROTO_COMMIT`, `GRPC_PROTO_COMMIT` | `scripts/gen-protodocs.sh`, `protodocs.Sources` |
| **Envoy Oracle & Docs** | `ENVOY_RELEASE_VERSION`, `ENVOY_DOCS_VERSION`, `ENVOY_IMAGE` (`@sha256:...`) | `scripts/run-envoy-oracle.sh`, `doc_inspector.js`, `ell version` |
| **Hermetic `protoc`** | `PROTOC_VERSION`, `PROTOC_SHA256_{LINUX_X86_64,LINUX_AARCH64,DARWIN_ARM64,DARWIN_X86_64}` | `scripts/gen-protodocs.sh` |

---

## 3. Deterministic Generation Pipeline

```text
build/envoy-version.env
  ├──► cmd/gen-envoy-pins ──► internal/envoyver/version_gen.go
  │                       └──► docs/language-reference.html (version chips)
  ├──► go.mod ──► cmd/gen-envoyv3init ──► internal/schema/envoyv3init/init.go
  │                                        └──► internal/schema.SchemaRegistry
  ├──► scripts/gen-protodocs.sh (hermetic protoc + pinned git SHAs)
  │      ├── SchemaRegistry.ListFilePaths() (includes enum-only .proto files)
  │      ├── VerifyDescriptorParity (1:1 message, field, and enum-value parity)
  │      └──► internal/protodocs/envoy_v3_docs.json.gz (deterministic gzip)
  ├──► bin/ell diff --html ──► examples/diff/diff.html
  └──► scripts/run-envoy-oracle.sh (ENVOY_IMAGE@sha256:...) ──► TestConformanceC5EnvoyOracle
```

### 3.1 `internal/envoyver` & `cmd/gen-envoy-pins`
- `internal/envoyver` is a zero-internal-dependency leaf package (preserving `internal/equiv`'s isolation boundary).
- `cmd/gen-envoy-pins` validates `build/envoy-version.env` (semver tags, 40-char lowercase SHAs, 64-char SHA-256 digests, `@sha256:` image pin) and generates `internal/envoyver/version_gen.go`.
- `internal/cli` reads `envoyver.DisplayVersion()`, `EnvoyReleaseVersion`, `GoControlPlaneEnvoyVersion`, and `ShortEnvoyProtoCommit()` directly — eliminating hardcoded version strings.
- `internal/envoyio/validator.go` keeps local `--validate-envoy` binaries flexible, but appends a version-skew hint on `E5203` failures when the local binary's `major.minor` version differs from `envoyver.EnvoyReleaseVersion`.

### 3.2 `cmd/gen-envoyv3init` (Fail-Closed Package Discovery)
- Scans `go-control-plane/envoy` (all `/v3` packages) and `cncf/xds/go` (all `.pb.go` packages) using `go/parser` (`parser.ImportsOnly`).
- Explicitly excludes only packages importing optional external modules listed in `envoyver.ExcludedExternalModulePrefixes` (`go.opentelemetry.io/proto/otlp`, `github.com/prometheus/client_model`) plus any transitive dependents within the scanned modules.
- **Fail-Closed Guard**: If an Envoy upgrade introduces a package importing an unrecognized external module absent from `go.mod`, generation fails loudly so the maintainer explicitly decides whether to add the module to `go.mod` or `ExcludedExternalModulePrefixes`.

### 3.3 `scripts/gen-protodocs.sh` & 1:1 Schema Parity
- Queries `SchemaRegistry.ListFilePaths()` (iterating `protoregistry.Files` directly so enum-only `.proto` files such as `envoy/type/v3/http.proto` and `envoy/type/v3/ratelimit_unit.proto` are never dropped).
- Runs `--verify-registry-match` (`protodocs.VerifyDescriptorParity`) before writing `envoy_v3_docs.json.gz`, failing on any missing/extra message, field name, enum, or enum value/number across `envoy.*`, `xds.*`, `udpa.*`, `validate.*`, `cel.expr.*`, `grpc.*`, and runtime `google.protobuf.*` WKTs.
- Records full source provenance (`envoy`, `xds`, `googleapis`, `grpc`, `pgv`, `cel`, `protoc`) plus `envoy_release_version` and `envoy_docs_version` inside `DocIndex`.

---

## 4. Automated Lockstep & Parity Gates (`go test -race ./...`)

| Test | Package | Guarantee |
|---|---|---|
| `TestEnvoyVersionManifestLockstep` | `internal/envoyver` | Exact 4-way equality across `build/envoy-version.env`, `internal/envoyver/version_gen.go`, `go.mod`, `protodocs.Bundled()`, and `docs/language-reference.html` chips. |
| `TestEnvoyV3InitUpToDate` | `internal/schema/envoyv3init` | `init.go` matches deterministic discovery of all compatible packages in `go.mod`. |
| `TestBundledProtoDocsFieldParity` | `internal/protodocs` | 1:1 message, field-name, and enum-value parity between `SchemaRegistry` and `protodocs.Bundled()`. |
| `TestCanonicalExtensionsMatchProtoMeta` | `internal/protodocs` | `schema.CanonicalExtensions()` matches Envoy `[#extension:]` proto metadata (except explicitly documented `typed_extension_protocol_options` map keys). |
| `TestSugarDocsReferentialIntegrity` | `internal/cli` | All Tier-1 sugar rules, ladders, and `ellFieldHints` resolve against bundled Envoy descriptors. |
| `TestConformanceC5EnvoyOracle` | `test/conformance` | Fails (rather than skips) when `ELL_REQUIRE_ENVOY_ORACLE=1` is set and validates compiled Bootstrap fixtures against the digest-pinned `ENVOY_IMAGE`. |

---

## 5. Upgrade Process

See [docs/ENVOY_UPGRADE.md](../ENVOY_UPGRADE.md) for the step-by-step operator runbook covering pin resolution (`scripts/resolve-envoy-pins.sh`), regeneration (`make gen-envoy`), schema impact auditing (`make envoy-upgrade-report`), oracle validation (`make test-envoy-oracle`), and reproducibility verification (`make verify-gen`).
