# Envoy Little Language (`ELL`) — Cross-Document Verification Checklist

> **Project**: Envoy Little Language (`ELL` · CLI: `ell` · Extension: `.ell` · Module: `github.com/envoy-little-lang/ell`)  
> **Scope**: Independent cross-document consistency, bidirectional completeness, and boundary-integrity audit across [`BUILD_PLAN.md`](BUILD_PLAN.md), [`proposals/01-syntax-parser-formatter.md`](proposals/01-syntax-parser-formatter.md) through [`proposals/06-verification-conformance.md`](proposals/06-verification-conformance.md), and this checklist (`VERIFICATION_CHECKLIST.md`).  
> **Audit Date**: 2026-12-07 (Final Pass 3)  
> **Current Gate 1 Audit Verdict**: **`PASS`** — **17 PASS / 0 FAIL** across all 17 auditable sub-checks (`VC-1` through `VC-7`).

---

## 1. Executive Summary & Audit Status

| Criterion | Name | Sub-Checks Passed | Status | Verification Summary |
|---|---|---|---|---|
| **[VC-1](#vc-1-requirements--decomposition-completeness)** | Requirements & Decomposition Completeness | 2 / 2 | **PASS** | All 6 component proposals contain all 8 required sections; `BUILD_PLAN.md` contains all 6 required sections, ADRs 001–005, Phases 0–5, and accurate `VC-1`–`VC-7` scope. |
| **[VC-2](#vc-2-naming-package--interface-consistency)** | Naming, Package & Interface Consistency | 3 / 3 | **PASS** | Module path (`github.com/envoy-little-lang/ell`), `ELL`/`ell`/`.ell`, all 30 locked structs (including `EquivError{Diag, Cause}` + `Unwrap()`), all 50 locked exported declarations, and all 75 concrete `internal/ir` structs/fields/constants match verbatim across all docs. |
| **[VC-3](#vc-3-grammar--syntax-mutual-consistency)** | Grammar & Syntax Mutual Consistency | 1 / 1 | **PASS** | All 18 fenced & auxiliary ELL snippets (including `*syntax.InlineBlockExpr` in attribute/list/map positions) conform strictly to Proposal 01's LL(1) EBNF grammar. |
| **[VC-4](#vc-4-canonical-example-consistency)** | Canonical Example (`gateway.ell`) Consistency | 2 / 2 | **PASS** | Canonical `gateway.ell` (`lb_policy = LEAST_REQUEST`), omitted proto3 default `append_action`, compiled Bootstrap YAML, and `--stats` (`tier1=20, tier2=1, tier3=2, unknown_fields=0`) match verbatim across all docs. |
| **[VC-5](#vc-5-bidirectional-translation--round-trip-fidelity-coverage)** | Bidirectional Translation & Round-Trip Fidelity Coverage | 4 / 4 | **PASS** | Full bidirectional coverage, all 3 tiers + recursive non-overlapping `raw {}` submessage merge, all 4 ADR-005 invariants, single-owner `/config_dump` normalized projection (`internal/schema`), lossless `MergeComments(existing, target)` `# ell:unmatched-comments` EOF preservation, and unified `ir.UnknownField.Data` `ConsumeFieldValue` framing. |
| **[VC-6](#vc-6-diagnostic-codes-cli-flags--exit-codes-consistency)** | Diagnostic Codes, CLI Flags & Exit Codes Consistency | 2 / 2 | **PASS** | All 137 defined catalog codes (`E/W/I` `1xxx`–`6xxx`) are strictly disjoint with 0 collisions and 0 undefined/stale references; all 8 CLI subcommands, synopses, flags, 8 `WireFormat` names, and exit codes `0`–`4` match verbatim. |
| **[VC-7](#vc-7-boundary-symmetry-acyclicity--link-integrity)** | Boundary Symmetry, Acyclicity & Link Integrity | 3 / 3 | **PASS** | Go package DAG (12 packages) is strictly acyclic; 100% component-level and symbol-level symmetry across §6 "Consumes From" / "Provides To" tables in Proposals 01–06; 100% valid relative Markdown links and heading anchors across all 8 `docs/` files. |

---

## 2. Structured Cross-Document Verification Matrix

Legend: `PASS` = meets all criteria for this document · `N/A` = check does not apply directly.

| Deliverable | VC-1 | VC-2 | VC-3 | VC-4 | VC-5 | VC-6 | VC-7 | Verification Notes |
|---|---|---|---|---|---|---|---|---|
| [`docs/BUILD_PLAN.md`](BUILD_PLAN.md) | PASS | PASS | PASS | PASS | PASS | PASS | PASS | All 6 required sections, ADRs 001–005, Phases 0–5, `VC-1`–`VC-7`, updated `I4003`–`I4005` & `W6001`–`W6004` (`W6004`), canonical `gateway.ell` & YAML. |
| [`docs/proposals/01-syntax-parser-formatter.md`](proposals/01-syntax-parser-formatter.md) | PASS | PASS | PASS | PASS | PASS | PASS | PASS | LL(1) EBNF + `*syntax.InlineBlockExpr` / `NewInlineBlock`, `MergeComments(existing, target)` with `# ell:unmatched-comments`, symmetric §6.2 symbols. |
| [`docs/proposals/02-ir-schema-registry.md`](proposals/02-ir-schema-registry.md) | PASS | PASS | PASS | PASS | PASS | PASS | PASS | Authoritative 75 `internal/ir` structs, `DefaultDecodeOptions`, `ExtractConfigDumpEnvelopes` single-owner projection, `ConsumeFieldValue` framing, symmetric §6.2. |
| [`docs/proposals/03-forward-compiler.md`](proposals/03-forward-compiler.md) | PASS | PASS | PASS | PASS | PASS | PASS | PASS | `SkipEncode`, recursive non-overlapping `raw {}` merge, 100% aligned `internal/ir` names, `ConsumeFieldValue`, canonical `LEAST_REQUEST` YAML. |
| [`docs/proposals/04-reverse-decompiler.md`](proposals/04-reverse-decompiler.md) | PASS | PASS | PASS | PASS | PASS | PASS | PASS | Delegates `/config_dump` wire extraction to `internal/schema`, `LocalityEndpointsSpec`, `ConsumeFieldValue`, `tier1=20`, retired `I4001`/`I4002` cleanly documented. |
| [`docs/proposals/05-cli-tooling-ux.md`](proposals/05-cli-tooling-ux.md) | PASS | PASS | PASS | PASS | PASS | PASS | PASS | All 8 CLI subcommands/flags/exit codes `0`–`4`, `tier1=20`, `MergeComments(existingCST, result.CST)` + `# ell:unmatched-comments`, clean `W4005` attribution. |
| [`docs/proposals/06-verification-conformance.md`](proposals/06-verification-conformance.md) | PASS | PASS | PASS | PASS | PASS | PASS | PASS | `EquivError{Diag, Cause}` + `Unwrap()`, `EquivalenceReport.Diagnostics`, `W6004` non-fatal mixed `any`/`any_raw`, zero translator imports, `ell diff --json` aligned. |
| [`docs/VERIFICATION_CHECKLIST.md`](VERIFICATION_CHECKLIST.md) | N/A | N/A | N/A | N/A | N/A | N/A | PASS | All relative Markdown links and GitHub heading anchors verified mechanically (`VC-7.3`). |

---

## 3. Detailed Verification Checklist (`VC-1` through `VC-7`)

### VC-1: Requirements & Decomposition Completeness

#### VC-1.1 — Component Proposal Existence & 8-Section Template Compliance
- **Evidence Criteria**:
  1. All 6 component proposal files exist under `docs/proposals/01-*.md` through `docs/proposals/06-*.md`.
  2. Each proposal contains all 8 required numbered top-level (`## 1.`–`## 8.`) sections matching the proposal template.
- **Observed Status**: **`PASS`**
- **Evidence**:
  - [`docs/proposals/01-syntax-parser-formatter.md`](proposals/01-syntax-parser-formatter.md): Sections 1–8 verified.
  - [`docs/proposals/02-ir-schema-registry.md`](proposals/02-ir-schema-registry.md): Sections 1–8 verified.
  - [`docs/proposals/03-forward-compiler.md`](proposals/03-forward-compiler.md): Sections 1–8 verified.
  - [`docs/proposals/04-reverse-decompiler.md`](proposals/04-reverse-decompiler.md): Sections 1–8 verified.
  - [`docs/proposals/05-cli-tooling-ux.md`](proposals/05-cli-tooling-ux.md): Sections 1–8 verified.
  - [`docs/proposals/06-verification-conformance.md`](proposals/06-verification-conformance.md): Sections 1–8 verified.

#### VC-1.2 — `BUILD_PLAN.md` Required Sections, ADRs 001–005, Phases 0–5 & Accurate Checklist Scope
- **Evidence Criteria**:
  1. `docs/BUILD_PLAN.md` covers reading/writing Envoy xDS and automatic bidirectional translation grounded in `README`.
  2. Contains all 6 required sections (`Executive Summary`, `Architecture Decision Log`, `High-Level System Architecture & Component Decomposition`, `Shared Contracts`, `Canonical Running Example`, `Phased End-to-End Implementation Build Plan`).
  3. Documents ADRs `001`–`005` with rationale & rejected alternatives and Phases `0`–`5` with entry/exit criteria, parallelism, and risks/mitigations.
  4. Accurately cites `VC-1` through `VC-7` (zero `VC-8` references).
- **Observed Status**: **`PASS`**
- **Evidence**: Verified all 6 required sections (`BUILD_PLAN.md:11, 37, 157, 265, 379, 689`), ADRs `001`–`005` (`:41, 58, 74, 105, 136`), Phases `0`–`5` (`:723, 744, 776, 805, 837, 869`), and `VC-1 through VC-7` (`:261`).

---

### VC-2: Naming, Package & Interface Consistency

#### VC-2.1 — Module Path, Language Name, CLI Binary & File Extension
- **Evidence Criteria**: All 7 core documents consistently use module path `github.com/envoy-little-lang/ell`, language name `ELL`, CLI binary `ell`, file extension `.ell`, and the locked Go package paths (`cmd/ell`, `internal/diag`, `internal/syntax`, `internal/schema`, `internal/ir`, `internal/compiler`, `internal/decompiler`, `internal/equiv`, `internal/envoyio`, `internal/cli`, `test/conformance`, `test/fuzz`).
- **Observed Status**: **`PASS`**
- **Evidence**: Verified mechanically across `docs/BUILD_PLAN.md` and `docs/proposals/01..06-*.md` with zero deviations.

#### VC-2.2 — Locked Exported Types, Struct Fields & Function Signatures
- **Evidence Criteria**: All 30 locked structs and 50 locked type/function/method declarations from `SPEC.md` §4 (including `*syntax.InlineBlockExpr`, `NewInlineBlock`, `MergeComments(existing, target *File) *File`, `DefaultDecodeOptions`, `ExtractConfigDumpEnvelopes`, `CompileOptions.SkipEncode`, `EquivError{Diag, Cause}` + `Error()`/`Unwrap()`, and `EquivalenceReport.Diagnostics`) match verbatim in their owning proposals, with zero stale reversed `MergeComments(target, ...)` call sites across all 7 docs.
- **Observed Status**: **`PASS`**
- **Evidence**: All 30 locked structs and 50 exported declarations verified verbatim against `SPEC.md` §4 across Proposals 01–06, with zero reversed `MergeComments` call sites.

#### VC-2.3 — Concrete `internal/ir` Struct, Field, Pointer & Constant Names Across Proposals 02, 03 & 04
- **Evidence Criteria**: Every concrete `internal/ir` struct name, field name, pointer/value type, and enum constant referenced in Component 3 (`03-forward-compiler.md`) and Component 4 (`04-reverse-decompiler.md`) MUST match Component 2's authoritative `package ir` definitions (`02-ir-schema-registry.md`).
- **Observed Status**: **`PASS`**
- **Evidence**: All 75 `internal/ir` structs defined in Proposal 02 and every IR struct, field, pointer type, and `DataSourceKind`/`AddressKind` constant referenced in Proposals 03 and 04 match 100% verbatim.

---

### VC-3: Grammar & Syntax Mutual Consistency

#### VC-3.1 — Strict Conformance of All ELL Snippets (Including `InlineBlockExpr`) to Proposal 01's LL(1) EBNF
- **Evidence Criteria**: Every fenced ` ```ell ` block (excluding explicitly partial 5-line prefix excerpts) and every auxiliary ELL snippet across `BUILD_PLAN.md` and Proposals 01–06 parses with zero errors under a strict LL(1) recursive-descent parser implementing Proposal 01 §2.2–§2.3 (including `*syntax.InlineBlockExpr` in attribute, list, and map value positions).
- **Observed Status**: **`PASS`**
- **Evidence**: 18/18 ELL snippets parsed cleanly under the automated LL(1) parser:
  - Fenced ` ```ell ` blocks (5): `BUILD_PLAN.md` (`gateway.ell`), `01-syntax-parser-formatter.md` (raw multiline `"""..."""` + `InlineBlockExpr` examples), `04-reverse-decompiler.md` (decompiled `gateway.ell`).
  - CLI schema skeleton (1): `05-cli-tooling-ux.md` (`typed "envoy.extensions.filters.http.buffer.v3.Buffer" { max_request_bytes = 1MiB }`).
  - Auxiliary ELL snippets (12): inline blocks, quoted keys, empty labels, constructors, `typed`/`any`/`any_raw`/`raw`/`unknown_fields`, `InlineBlockExpr` inside `typed_per_filter_config` maps / attributes / lists, `DataSource` block form, non-default `Address` variants, nested `raw {}`, `TypedStruct`.

---

### VC-4: Canonical Example Consistency

#### VC-4.1 — Canonical `gateway.ell` Source (`LEAST_REQUEST`), Omitted Default `append_action`, Type URLs, Wrappers & Compiled YAML
- **Evidence Criteria**:
  1. `gateway.ell` in `BUILD_PLAN.md` §5.1 matches locked `SPEC.md` §5.1 byte-for-byte (including `lb_policy = LEAST_REQUEST` and accurate line/byte counts).
  2. Decompiled `gateway.ell` in Proposal 04 §4.2 matches comment-stripped canonical `gateway.ell` byte-for-byte.
  3. Compiled Bootstrap YAML in `BUILD_PLAN.md` §5.2 matches Proposal 03 §4.4 byte-for-byte, emits `lb_policy: LEAST_REQUEST`, and omits proto3 default `append_action: APPEND_IF_EXISTS_OR_ADD` under `EmitUnpopulated: false`.
  4. All 6 proposals consistently trace canonical attributes, type URLs, explicit wrapper zero/false values (`use_remote_address = false`, `max_connections = 0`), byte sizes (`64KiB`, `1MiB`), `lb_policy = LEAST_REQUEST`, and `raw { dns_lookup_family = "V4_ONLY" }`.
- **Observed Status**: **`PASS`**
- **Evidence**: Exact byte-for-byte match confirmed across `SPEC.md`, `BUILD_PLAN.md`, Proposal 03, and Proposal 04; all 10 canonical cross-tier markers verified in every proposal `01`–`06`; zero stale `append_action: APPEND_IF_EXISTS_OR_ADD` emissions in compiled YAML.

#### VC-4.2 — Canonical `gateway.ell` `--stats` Counts Consistency
- **Evidence Criteria**: `DecompileStats` values (`Tier1Nodes`, `Tier2Nodes`, `Tier3Nodes`, `UnknownFields`) for canonical `gateway.ell` match identically between Proposal 04 and Proposal 05.
- **Observed Status**: **`PASS`**
- **Evidence**: Both [`04-reverse-decompiler.md`](proposals/04-reverse-decompiler.md) and [`05-cli-tooling-ux.md`](proposals/05-cli-tooling-ux.md) report identically: **`tier1 = 20`, `tier2 = 1`, `tier3 = 2`, `unknown_fields = 0`**.

---

### VC-5: Bidirectional Translation & Round-Trip Fidelity Coverage

#### VC-5.1 — Bidirectional Translation, All 3 Tiers, Recursive `raw {}` Submessage Merge & ADR-005 Invariants 1–4
- **Evidence Criteria**: Both directions (`ELL → xDS` and `xDS → ELL`), all 3 coverage tiers (`TypedStruct`, recursive non-overlapping `raw {}` submessage merge, `any`, `any_raw`, `unknown_fields`), and all 4 ADR-005 invariants are completely specified.
- **Observed Status**: **`PASS`**
- **Evidence**: Verified across `BUILD_PLAN.md` and Proposals `01`–`06`.

#### VC-5.2 — Single-Owner `/config_dump` Normalized Projection (`internal/schema`) & Clean Decompiler Boundary
- **Evidence Criteria**: Component 2 (`schema.DecodeWire` + `schema.ExtractConfigDumpEnvelopes`) is the sole owner of `/config_dump` wire unpacking, static deduplication (`W2004`), transient-state filtering (`I2002`), overlay rebasing, and normalized projection; Component 4 delegates raw `*adminv3.ConfigDump` envelopes to `schema.ExtractConfigDumpEnvelopes` and owns post-extraction checks (`W4005`/`W4007`); Proposal 05 attributes `W4005` strictly to Component 4.
- **Observed Status**: **`PASS`**
- **Evidence**: Verified across `02-ir-schema-registry.md`, `04-reverse-decompiler.md`, `05-cli-tooling-ux.md`, `06-verification-conformance.md`, and `BUILD_PLAN.md`.

#### VC-5.3 — Consistent `MergeComments(existing, target)` Orphan-Comment Preservation (`# ell:unmatched-comments`)
- **Evidence Criteria**: Component 1 (`internal/syntax`), Component 5 (`internal/cli`), and `BUILD_PLAN.md` agree verbatim on `MergeComments(existing, target *File) *File` preserving all unmatched/orphan comments in `merged.EOFTrivia` preceded by `# ell:unmatched-comments` (counted for `W5002`), with zero contradictory orphan-dropping language.
- **Observed Status**: **`PASS`**
- **Evidence**: Verified across `01-syntax-parser-formatter.md`, `05-cli-tooling-ux.md`, and `BUILD_PLAN.md`.

#### VC-5.4 — Consistent `ir.UnknownField.Data` Wire Framing (`protowire.ConsumeFieldValue`)
- **Evidence Criteria**: Proposals 02, 03, and 04 agree verbatim that `ir.UnknownField.Data` stores exact raw wire-value bytes from `protowire.ConsumeFieldValue` (after `ConsumeTag`), with zero `protowire.AppendBytes` double-framing on `wire_type == 2`.
- **Observed Status**: **`PASS`**
- **Evidence**: Verified verbatim across `02-ir-schema-registry.md`, `03-forward-compiler.md`, and `04-reverse-decompiler.md`.

---

### VC-6: Diagnostic Codes, CLI Flags & Exit Codes Consistency

#### VC-6.1 — Strict Disjointness & Catalog Accuracy of Diagnostic Codes (`E1xxx`–`E6xxx` / `W1xxx`–`W6xxx` / `I1xxx`–`I6xxx`)
- **Evidence Criteria**:
  1. Every component `N ∈ {1..6}` defines diagnostic codes strictly matching `^[EWI]N[0-9]{3}$`.
  2. Zero code collisions exist across all 6 catalogs.
  3. Every concrete diagnostic code referenced across `BUILD_PLAN.md` and Proposals 01–06 exists in its owner component's catalog (excluding explicit retirement notes).
- **Observed Status**: **`PASS`**
- **Evidence**:
  - **137 total defined catalog codes**, strictly disjoint with zero cross-component collisions and zero undefined or stale references:
    - Component 1 (`01-syntax-parser-formatter.md`): 23 codes (`E1001`–`E1020`, `W1001`–`W1002`, `I1001`).
    - Component 2 (`02-ir-schema-registry.md`): 22 codes (`E2001`–`E2005`, `E2010`–`E2017`, `E2020`–`E2022`, `W2001`–`W2004`, `I2001`–`I2002`).
    - Component 3 (`03-forward-compiler.md`): 25 codes (`E3001`–`E3017`, `W3001`–`W3005`, `I3001`–`I3003`).
    - Component 4 (`04-reverse-decompiler.md`): 22 codes (`E4001`–`E4010`, `E4099`, `W4001`–`W4008`, `I4003`–`I4005`; `I4001`/`I4002` intentionally retired).
    - Component 5 (`05-cli-tooling-ux.md`): 30 codes (`E5001`–`E5013`, `E5101`–`E5106`, `E5201`–`E5205`, `W5001`–`W5002`, `W5101`–`W5103`, `I5201`).
    - Component 6 (`06-verification-conformance.md`): 15 codes (`E6000`–`E6002`, `E6004`–`E6009`, `W6001`–`W6004`, `I6001`–`I6002`; `E6003` replaced by `W6004`).

#### VC-6.2 — CLI Subcommands, Flags, `WireFormat` Names & Exit Codes `0`–`4`
- **Evidence Criteria**: All 8 CLI subcommands, verbatim synopses vs. `SPEC.md` §4.7, flags, all 8 unified `schema.WireFormat` names, and exit codes `0`–`4` match consistently.
- **Observed Status**: **`PASS`**
- **Evidence**: All 8 CLI subcommands, verbatim synopses (`05-cli-tooling-ux.md` vs. `SPEC.md` §4.7), 8 `WireFormat` constants (`02-ir-schema-registry.md`, `05-cli-tooling-ux.md`, `BUILD_PLAN.md`), exit codes `0`–`4`, and `ell diff --json` output schema (`05` and `06`) match verbatim.

---

### VC-7: Boundary Symmetry, Acyclicity & Link Integrity

#### VC-7.1 — Strict Acyclicity of Go Package Dependency Graph
- **Evidence Criteria**: The directed dependency graph over all 12 Go packages admits a valid topological ordering with zero cycles, and `internal/equiv` has zero dependency on `syntax`/`ir`/`compiler`/`decompiler`/`cli`/`envoyio`.
- **Observed Status**: **`PASS`**
- **Evidence**: Kahn's topological sort succeeded across all 12/12 packages:
  `internal/diag → internal/ir → internal/schema → internal/syntax → internal/envoyio → internal/equiv → internal/compiler → internal/decompiler → internal/cli → test/fuzz → cmd/ell → test/conformance`.

#### VC-7.2 — Symmetry of "Consumes From" / "Provides To" Contract Tables Across Proposals 01–06
- **Evidence Criteria**: Every "Consumes From" row and concrete exported API symbol in Proposal $i$ has a matching "Provides To" row and symbol acknowledgement in Proposal $j$.
- **Observed Status**: **`PASS`**
- **Evidence**: 100% component-edge symmetry and 100% concrete API symbol symmetry verified across §6 "Consumes From" / "Provides To" tables in Proposals `01`–`06` (including `InlineBlockExpr` in `01-syntax-parser-formatter.md:859`).

#### VC-7.3 — 100% Valid Relative Markdown Links (File Existence & Heading Anchors)
- **Evidence Criteria**: Every relative Markdown link across all 8 `docs/` files resolves to an existing file and valid GitHub heading anchor.
- **Observed Status**: **`PASS`**
- **Evidence**: All relative Markdown links across all 8 `docs/` files (`docs/BUILD_PLAN.md`, `docs/proposals/01..06-*.md`, and `docs/VERIFICATION_CHECKLIST.md`) resolve to existing files and valid heading anchors with 0 broken links.
