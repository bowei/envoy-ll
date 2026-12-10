# Upgrading ELL's Pinned Envoy Version

This runbook documents the deterministic, end-to-end procedure for updating ELL to a new Envoy xDS v3 release.

> **Policy**: Envoy upgrades MUST land in a dedicated version-bump PR separate from unrelated language or feature changes so schema diffs are cleanly reviewable and `git revert` cleanly restores the prior baseline.

---

## Prerequisites

- Go toolchain matching `go.mod`
- `git`, `curl`, `python3` (for `resolve-envoy-pins.sh`), and `docker` or `podman` (for the live C-5 Envoy oracle)
- Optional: set `GITHUB_TOKEN` (or `GH_TOKEN`) to avoid unauthenticated GitHub API rate limits

---

## Step 1: Resolve Coordinated Pins

Choose a target `go-control-plane/envoy` release tag aligned with an official `envoyproxy/envoy` release (e.g. `v1.41.0`) and run:

```bash
./scripts/resolve-envoy-pins.sh v1.41.0
```

Inspect the printed manifest. Verify:
- `ENVOY_PROTO_COMMIT` is the upstream commit from which `go-control-plane/envoy` was generated.
- `ENVOY_RELEASE_VERSION` and `ENVOY_DOCS_VERSION` match the tagged Envoy release.
- `ENVOY_IMAGE` carries an immutable `@sha256:...` digest.
- `PROTOC_VERSION` and all four `PROTOC_SHA256_*` digests match the official `protocolbuffers/protobuf` release.

Apply it to `build/envoy-version.env`:

```bash
./scripts/resolve-envoy-pins.sh v1.41.0 --write
```

---

## Step 2: Update Go Modules in Lockstep

```bash
set -a
source build/envoy-version.env
set +a

go get \
  "github.com/envoyproxy/go-control-plane/envoy@${GO_CONTROL_PLANE_ENVOY_VERSION}" \
  "github.com/cncf/xds/go@${CNCF_XDS_VERSION}" \
  "google.golang.org/protobuf@${PROTOBUF_VERSION}"
go mod tidy
```

If `go mod tidy` updated indirect versions of `github.com/envoyproxy/protoc-gen-validate` or `cel.dev/expr`, update `PGV_VERSION` / `CEL_EXPR_VERSION` in `build/envoy-version.env` to match `go.mod` (`TestEnvoyVersionManifestLockstep` enforces exact equality).

---

## Step 3: Regenerate All Derived Artifacts

```bash
make gen-envoy
```

This runs four steps in order:
1. `cmd/gen-envoy-pins` → updates `internal/envoyver/version_gen.go` and version chips in `docs/language-reference.html`.
2. `cmd/gen-envoyv3init` → regenerates `internal/schema/envoyv3init/init.go` with all newly added compatible Envoy v3 & CNCF xDS packages.
   - *If it fails with an unapproved external dependency*: decide whether to add that module to `go.mod` or add its prefix with justification to `ExcludedExternalModulePrefixes` in `internal/envoyver/pinning/packages.go`.
3. `scripts/gen-protodocs.sh` → fetches pinned `.proto` repos and SHA-256-verified `protoc` (with bundled WKTs), verifies 1:1 field and enum parity via `--verify-registry-match`, and writes `internal/protodocs/envoy_v3_docs.json.gz`.
   - *If `--verify-registry-match` fails*: `ENVOY_PROTO_COMMIT` or one of the transitive proto commits does not match the descriptors in `go.mod`. Correct the commit SHA in `build/envoy-version.env` and re-run.
4. `make gen-examples` → rebuilds `bin/ell` and regenerates `examples/diff/diff.html`.

---

## Step 4: Audit the Schema Upgrade Impact Report

```bash
make envoy-upgrade-report
```

Include this report in the PR description and audit every section:

1. **Build Breakages (`go build ./...`)**: Fix any Go struct field renames or removals in `internal/compiler/emit_tier1.go` and `internal/decompiler/tier1_*.go`.
2. **Tier-1 Message Impact**: Review added, removed, type-changed, or newly deprecated fields on the 29 Tier-1 message types.
3. **Reserved Keyword Collisions**: If a newly added Envoy field on a Tier-1 message collides with `reservedTier1Keys` (`internal/schema/tier.go`), verify `raw {}` routing and `internal/htmlview/html_docs.go` handling.
4. **Deprecations & Sugar Docs**: Check whether any newly deprecated field affects canonical Tier-1 decompilation, conformance fixtures (`W3003`/`W4002`), or `internal/htmlview/html_docs_sugar.go` / `internal/htmlview/assets/sugar_docs.json`.
5. **Curated Tables**: Optionally add prominent new extensions to `canonicalExtensionTable` (`internal/schema/tier.go`) and any new non-`_bytes` byte-count fields to `byteSizeCuratedFields` (`internal/schema/bytesize.go`, automatically propagated to the HTML doc inspector via `FieldDoc.ByteSize`).

---

## Step 5: Run Full Verification Gates

```bash
# 1. Unit, lockstep, field-parity, extension-meta, sugar integrity, and Tier A/B/C conformance tests
make test

# 2. Live `envoy --mode validate` oracle against the digest-pinned ENVOY_IMAGE
make test-envoy-oracle

# 3. Clean-room determinism check (verifies all generated outputs are byte-reproducible)
make verify-gen
```

---

## PR Checklist

- [ ] PR contains only the Envoy version bump and required compatibility updates.
- [ ] Schema Impact Report (`make envoy-upgrade-report`) is attached to the PR description.
- [ ] `make test` passes (including `TestEnvoyVersionManifestLockstep`, `TestEnvoyV3InitUpToDate`, `TestBundledProtoDocsFieldParity`, `TestCanonicalExtensionsMatchProtoMeta`, and `TestConformanceMatrix`).
- [ ] `make test-envoy-oracle` passes against the newly pinned `ENVOY_IMAGE@sha256:...`.
- [ ] `make verify-gen` passes with zero drift.
