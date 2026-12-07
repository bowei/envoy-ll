# Gate 2 Independent Review — Shard B
**Scope**: `docs/BUILD_PLAN.md`, `docs/proposals/04-reverse-decompiler.md`, `docs/proposals/05-cli-tooling-ux.md`, `docs/proposals/06-verification-conformance.md` (and cross-boundary seams with `01`, `02`, `03`, `SPEC.md`, `ORIGINAL_REQUEST.md`, `README`).

## Verdict: **FAIL**

The four assigned documents are technically strong, well-structured (all 8 required sections present in Proposals `04`–`06`; all 6 required sections present in `BUILD_PLAN.md`), grammar-conformant (`VC-3`), and strictly acyclic in their package DAG (`internal/equiv` has zero translator imports). However, the cold-start cross-boundary audit uncovered **3 critical** and **3 major** cross-component contract contradictions / missing deliverables that must be resolved before sign-off, plus **5 medium/minor** consistency issues.

---

## Critical Findings (Blocking)

### C1. `/config_dump` Extraction, Deduplication & Rebasing Duplicated with Conflicting Contracts (`02` vs `04` vs `05`/`06`/`BUILD_PLAN.md`)
- **Locations**:
  - `docs/proposals/02-ir-schema-registry.md` §2.4.6 (lines 348–357), §3.4 (`W2004` line 1394, `I2002` line 1396), §6.2 (line 1684)
  - `docs/proposals/04-reverse-decompiler.md` §2.4 (lines 145–196), §3.2 (`W4005`/`W4007`/`W4008`/`I4001`–`I4003`, lines 481–488)
  - `docs/proposals/05-cli-tooling-ux.md` §4.5 (line 728), §6.1 (line 791)
  - `docs/proposals/06-verification-conformance.md` §2.4 (line 252), §5.3 (line 606)
  - `docs/BUILD_PLAN.md` §6 Phase 1 (line 752) & Phase 3 (line 804)
- **Contradiction**:
  - Proposal `02` specifies that `schema.DecodeWire(..., FormatConfigDump, ...)` already unpacks `envoy.admin.v3.ConfigDump`, applies `IncludeStatic`/`IncludeDynamic`, deduplicates static resources against `BootstrapConfigDump.bootstrap.static_resources` (emitting **`W2004`**, `SeverityWarning`), drops warming/draining states (emitting **`I2002`**), and rebases `UnregisteredAnyOverlay` paths onto the extracted resource envelopes. Proposals `05` and `06` rely on `schema.DecodeWire` doing this so `CompareSerialized` / `ell diff` / conformance can decode `/config_dump` without importing `internal/decompiler`.
  - Proposal `04` has Stage 1 call `schema.DecodeWire`, yet Stage 2 (`configdump.go`) assumes it still receives raw `*adminv3.ConfigDump` envelopes and re-implements unpacking all 6 sections, static deduplication (including inline `static_route_configs`/`static_endpoint_configs` and unnamed static resources by structural digest, emitting **`I4001`**, `SeverityInfo`), transient state skipping (**`I4002`**), missing-`EndpointsConfigDump` detection (**`W4007`**), unknown section `@type` warning (**`W4008`**), admin metadata projection (**`I4003`**), overlay path rebasing, and static-vs-dynamic deterministic ordering.
  - `BUILD_PLAN.md` schedules this exact duplicated work in both Phase 1 (`internal/schema`, line 752) and Phase 3 (`internal/decompiler`, line 804).
  - Additionally, `05` line 728 states that "`schema.DecodeWire` ... emits `W4005`", violating the disjoint diagnostic code namespace (`SPEC.md` §4.1 / `VC-6`: `internal/schema` owns `2xxx`, `internal/decompiler` owns `4xxx`).
- **Impact**: If `DecodeWire` extracts `ConfigDump` first, Proposal `04`'s Stage 2 becomes dead/broken on `Decompile()`, losing inline static route/endpoint dedup, unnamed static dedup, `W4007`, `W4008`, `I4001`–`I4003`, and static-vs-dynamic ordering, while producing conflicting diagnostic codes/severities (`W2004` vs `I4001`, `I2002` vs `I4002`).
- **Required Fix**: Assign a single authoritative owner for `/config_dump` extraction/deduplication/rebasing (likely `internal/schema.DecodeWire` so `internal/equiv.CompareSerialized` and `ell diff` work without importing `decompiler`, moving inline-static dedup, unnamed-resource dedup, dynamic sorting, and section metadata/diagnostics cleanly into `internal/schema` under `2xxx`, while `04` handles `W4005` redacted-secret scanning and direct `DecompileEnvelopes(*adminv3.ConfigDump)` pass-through — OR document a clear non-overlapping split) and align `02`, `04`, `05`, `06`, and `BUILD_PLAN.md`.

### C2. Mixed Static+Dynamic `/config_dump` Round-Trip Breaks ADR-005 Invariant 1 (`02` / `03` / `04` / `05` / `06`)
- **Locations**:
  - `docs/proposals/02-ir-schema-registry.md` §2.4.6 (lines 350–356)
  - `docs/proposals/03-forward-compiler.md` §2.4.1 (lines 207–215)
  - `docs/proposals/04-reverse-decompiler.md` §2.5.3 (line 285)
  - `docs/proposals/05-cli-tooling-ux.md` §2.3 (lines 208–209), §5.1 (line 762)
  - `docs/proposals/06-verification-conformance.md` §2.2 Rule 1 (lines 105–109), §2.4 (line 252), §5.3 (line 606)
- **Contradiction**:
  - For a `/config_dump` containing both static resources (in `Bootstrap.static_resources`) and dynamic resources (e.g., `RouteConfiguration`):
    1. `schema.DecodeWire(..., FormatConfigDump, ...)` (`02` lines 351–356) emits `[Bootstrap{static_resources: {L1, C1}}, RouteConfiguration{R1}]` (**2 envelopes**).
    2. `decompiler.Decompile` (`04` line 285) lifts `Bootstrap.static_resources.{L1, C1}` to top-level `listener "L1"`, `cluster "C1"` in `IRDocument.Resources` alongside `bootstrap { ... }` and `route_config "R1"`.
    3. `06` (lines 252, 606) and `05` (lines 208–209, 762) recompile that ELL targeting `FormatResourceYAML` and compare against `origEnvelopes` via `equiv.CompareEnvelopes`.
    4. Under `03` (§2.4.1 lines 207–215), compiling `{bootstrap, listener L1, cluster C1, route_config R1}` with `FormatResourceYAML` emits `[Bootstrap{static_resources: nil}, Listener{L1}, Cluster{C1}, RouteConfiguration{R1}]` (**4 envelopes**).
    5. `equiv.CompareEnvelopes` (`06` Rule 1 lines 105–109) compares envelopes positionally and checks `Bootstrap.static_resources`, failing deterministically with `DiffMissingRight` on `Bootstrap.static_resources`, `DiffTypeChanged` at `[1]`, and `DiffMissingLeft` at `[2..3]`.
- **Impact**: ADR-005 Invariant 1 ($C(D(x)) \equiv_{\text{xDS}} x$) and `ell diff <.ell> <config-dump>` fail on every mixed static+dynamic `/config_dump`.
- **Required Fix**: Align the envelope representation between `FormatConfigDump` projection and `FormatResourceYAML` compilation (e.g., have `/config_dump` projection lift `Bootstrap.static_resources.{listeners, clusters, secrets}` out into standalone envelopes alongside the remaining `Bootstrap` envelope when projecting to resource-list form, OR define an explicit canonical projection normalizer used identically by both `DecodeWire(FormatConfigDump)` and `Compile(FormatResourceYAML)` / `ell diff`).

### C3. `syntax.MergeComments` Orphan Comment Contract Directly Contradicts Between `01` and `05`
- **Locations**:
  - `docs/proposals/01-syntax-parser-formatter.md` §2.8 (line 335), §7.1 (line 843)
  - `docs/proposals/05-cli-tooling-ux.md` §2.3 (line 180), §3.5 (`W5002`, line 629), §5.2 (line 778), §6.1 (line 790), §7.1 (line 814)
- **Contradiction**:
  - Proposal `01` explicitly specifies that `syntax.MergeComments(target, commentSource)` **cleanly omits/drops** orphan comments whose structural path no longer exists in `target` (never appending them to `EOFTrivia` or tagging them).
  - Proposal `05` explicitly requires `syntax.MergeComments` to **preserve unmatched comments at `mergedCST.EOFTrivia` with an unmatched-comment marker**, detects them from `mergedCST.EOFTrivia` to emit `W5002` ("preserved at end of file"), requires this in §6.1 ("MUST preserve unmatched comments deterministically"), and writes unit tests asserting unmatched comments land at EOF.
- **Impact**: Component 5's `--merge-comments` implementation and tests cannot work against Component 1's `MergeComments`.
- **Required Fix**: Lock one behavior across both `01` and `05` (either `MergeComments` preserves unmatched comments deterministically at `EOFTrivia` with a documented detection mechanism/count, or `05` detects dropped comments by count comparison and updates `W5002` / §5.2 / §6.1 / §7.1 to state omitted rather than preserved at EOF).

---

## Major Findings

### M1. `internal/equiv` (`06`) Diagnostic/Warning Carrier Undefined in Public API & Unhandled in `internal/cli` (`05`)
- **Locations**:
  - `docs/proposals/06-verification-conformance.md` §2.2 (lines 110, 162, 188), §3.1 (lines 307–351), §3.3 (lines 395–413)
  - `docs/proposals/05-cli-tooling-ux.md` §2.2 (line 118), §6.1 (line 794)
- **Issue**:
  1. `06` §3.3 (line 395) states operational errors wrap a typed `*EquivError` carrying the `diag.Diagnostic` code, but `*EquivError` is **missing from `06` §3.1's exported Go API**.
  2. `06` defines warning codes `W6001` (line 162), `W6002` (line 410), and `W6003` (line 411), but `CompareEnvelopes`/`CompareProtos`/`CompareSerialized` return `(*EquivalenceReport, error)` with **no `Diagnostics []diag.Diagnostic` field** on `EquivalenceReport` and **no `Code`/`Hint` fields or warning `DiffKind`** on `DiffEntry`. Thus `W6001`–`W6003` have no valid carrier.
  3. `E6003` (line 188) and `E6004` (line 110) are ambiguously described as both `DiffEntry` records and `E6xxx` errors.
  4. `05` §2.2 Exit-Code Precedence (line 118) only lists `E1xxx`–`E4xxx` plus `E5xxx` for exit code `1`, omitting `E6xxx` completely, and §6.1 (line 794) omits `*EquivError`, `DefaultCompareOptions`, and `E6xxx`/`W6xxx`.
- **Required Fix**: Explicitly export `*EquivError` (or document `Diagnostics []diag.Diagnostic` / warning representation without violating `SPEC.md` §4.6 locked signatures — e.g., clarifying whether `W6001`–`W6003` are `DiffEntry{Severity: SeverityWarning}` or `EquivError`/optional field), disambiguate `E6003`/`E6004` (error vs `DiffEntry`), and update `05` §2.2 (include `E6xxx` in Exit `1`) and §6.1.

### M2. Missing `docs/VERIFICATION_CHECKLIST.md` (Broken Links) & Phantom `VC-8` Reference in `BUILD_PLAN.md`
- **Locations**:
  - `docs/BUILD_PLAN.md` lines 7, 257, 291, 726
  - `SPEC.md` §6 (line 759), §8 (lines 787–809)
- **Issue**:
  - `docs/BUILD_PLAN.md` links to `[Verification Checklist](VERIFICATION_CHECKLIST.md)` (lines 7, 257) and lists `docs/VERIFICATION_CHECKLIST.md` in the repo layout (line 291) and Phase 0 Entry Criteria (line 726), but `docs/VERIFICATION_CHECKLIST.md` does not exist yet (broken relative Markdown links under `VC-7`; also required by `ORIGINAL_REQUEST.md` Acceptance Criterion 3 and `SPEC.md` Gate 1).
  - `docs/BUILD_PLAN.md` line 257 states `"verifying VC-1 through VC-8"`, whereas `SPEC.md` §8 only defines **`VC-1` through `VC-7`** (`VC-8` does not exist).
- **Required Fix**: Change `VC-1 through VC-8` → `VC-1 through VC-7` in `docs/BUILD_PLAN.md` line 257, and ensure Gate 1 produces `docs/VERIFICATION_CHECKLIST.md` so all relative links resolve.

### M3. Underspecified `ir.UnknownField.Data` Wire Framing Across `02`, `03`, and `04`
- **Locations**:
  - `docs/proposals/02-ir-schema-registry.md` §3.3 (lines 618–622)
  - `docs/proposals/03-forward-compiler.md` §2.3.3 (lines 188–190), §2.5.4 (lines 382–383)
  - `docs/proposals/04-reverse-decompiler.md` §2.5.1 (line 269)
- **Issue**:
  - `03` line 383 explicitly hedges whether `ir.UnknownField.Data` for `wire_type == 2` (`Bytes`) stores raw payload bytes without the length-prefix varint (`protowire.AppendBytes`) or exact post-tag wire bytes, delegating to Component 2's contract.
  - `02` lines 618–622 defines `UnknownField{Number, WireType, Data}` without defining the framing of `Data`.
  - `04` line 269 cites `protowire.ConsumeField` for `Varint`, `Fixed32`, `Fixed64`, `Bytes`, and `StartGroup`/`EndGroup`, without specifying length-prefix stripping for `wire_type == 2` or group handling (`protowire.ConsumeField` returns a single `StartGroup` span containing the nested bytes and closing `EndGroup` tag, never a separate `wire_type == 4` entry).
- **Required Fix**: Lock one exact framing contract in `02` and mirror it identically in `03` and `04` (e.g., `Data` stores exact post-tag wire value bytes as sliced from `protowire.ConsumeField` after `ConsumeTag`, re-emitted simply as `AppendTag` + raw `Data`, with `StartGroup` holding the full group body + closing `EndGroup` tag and disallowing standalone `wire_type == 4`, OR explicitly specifying `ConsumeBytes`/`AppendBytes` unwrapping for `wire_type == 2`).

---

## Medium & Minor Findings

### m1. `FuzzDecompileCompileRoundTrip` Precondition Too Strong for PGV-Invalid Wire Inputs (`06`)
- **Location**: `docs/proposals/06-verification-conformance.md` §2.5 (lines 270–273)
- **Issue**: Asserts that whenever `schema.DecodeWire` succeeds with zero errors, `compiler.Compile` MUST succeed and produce equivalent envelopes. However, `protojson.Unmarshal` accepts protobuf-valid payloads that violate Envoy PGV rules (e.g., negative `connect_timeout`, empty `stat_prefix`) or Pass 2 bounds (`port_value > 65535`), and an empty `ConfigDump` (`{"configs": []}`) triggers `E4010` in `decompiler.Decompile`. (Also line 270 omits `xds-snapshot-yaml` from the format selector list.)
- **Suggested Fix**: Specify `ValidateProto: false` in `FuzzDecompileCompileRoundTrip` (and skip empty-resource inputs / Pass 2 semantic-range rejections, or guard accordingly) and include `xds-snapshot-yaml`.

### m2. Canonical Example `DecompileStats.Tier1Nodes` Mismatch (`04` vs `05`)
- **Locations**: `docs/proposals/04-reverse-decompiler.md` §4.2 (line 822: `Tier1Nodes: 20`) vs `docs/proposals/05-cli-tooling-ux.md` §4.3 (line 695: `tier1: 18`)
- **Issue**: Both trace the exact same canonical `gateway.yaml`, but report different `Tier1Nodes` counts (`20` vs `18`). Align `05` line 695 to `tier1: 20` (matching `04`'s explicit 20-node enumeration).

### m3. `ell diff --json` Output Schema Mismatch (`05` internal & `05` vs `06`)
- **Locations**: `docs/proposals/05-cli-tooling-ux.md` §2.3 (line 226) vs §4.4 (line 710) & `docs/proposals/06-verification-conformance.md` §4.3 (lines 543–562)
- **Issue**: `05` line 226 says `--json` "Serializes `report` directly" with fields `(equivalent, summary, left_format, right_format, differences[])` — yet `equiv.EquivalenceReport` has no `left_format`/`right_format` fields, and both `05` line 710 and `06` lines 543–562 omit `left_format`/`right_format`. Align on one explicit JSON envelope schema.

### m4. Floating `:latest` Envoy Image Tag in `05` Contradicts `06` and `BUILD_PLAN.md`
- **Locations**: `docs/proposals/05-cli-tooling-ux.md` §7.2 (line 827: `envoyproxy/envoy:v1.31-latest`) vs `docs/proposals/06-verification-conformance.md` §5.3 (line 611: "immutable SHA-256 image digest (never floating `:latest` tags)") & `docs/BUILD_PLAN.md` §6 Phase 0 (line 721: `envoyproxy/envoy@sha256:<digest>`).
- **Suggested Fix**: Replace `envoyproxy/envoy:v1.31-latest` in `05` line 827 with the pinned `build/envoy-version.env` digest reference.

### m5. Go Zero-Value `DecompileOptions` Hazard & Minor Boundary-Table Omissions
- **Locations**:
  - `docs/proposals/04-reverse-decompiler.md` §3.1 (lines 420–427), `docs/proposals/05-cli-tooling-ux.md` §4.3 (line 687), `docs/proposals/06-verification-conformance.md` §4.1 (line 433): `DecompileOptions` documents `IncludeStatic`, `IncludeDynamic`, and `PreserveByteUnits` as `(default: true)` without a `DefaultDecompileOptions` constructor or zero-value note, and both `05` line 687 and `06` line 433 omit `IncludeStatic`/`IncludeDynamic` (leaving them `false`).
  - Minor `Consumes From`/`Provides To` table asymmetries (`VC-7`): `02` §6.2 omits `Resolver` (for `04`, `06`), `ExtensionResolver` (for `06`), and `FindMessageByURL`/`TypeURLForShortName`/`CanonicalFilterName`/`IsByteSizeField` (for `05`); `05` §6.1 lists `DecompileProtos` which `04` §6.3 does not list for `05` (nor does `05` call it).

---

## Verified Clean Areas
- **Requirements & Template Compliance (`VC-1`)**: `BUILD_PLAN.md` covers all 6 required sections (grounded in `README`, ADRs 001–005 with rationale & rejected alternatives, DAG, contracts, side-by-side canonical example, 6-phase build plan with entry/exit gates & risks); Proposals `04`, `05`, `06` each contain all 8 required sections.
- **Naming, Module & Core API Signatures (`VC-2`)**: Module `github.com/envoy-little-lang/ell`, `ELL`/`ell`/`.ell`, and all core exported signatures in `04` (`decompiler.*`), `05` (`cli.*`, `envoyio.*`), and `06` (`equiv.*`) match `SPEC.md` §4 verbatim.
- **Grammar Conformance (`VC-3`)**: Every ELL snippet across `BUILD_PLAN.md`, `04`, `05`, and `06` conforms strictly to Proposal `01`'s LL(1) EBNF grammar.
- **CLI Subcommands, Flags & Exit Codes (`VC-6`)**: All 8 subcommands, flags, unified `schema.WireFormat` values, and exit codes `0`–`4` match `SPEC.md` §4.7 identically across `BUILD_PLAN.md` and `05`.
- **Package Acyclicity (`VC-7`)**: Dependency DAG is strictly acyclic; `internal/equiv` has zero imports of `syntax`, `ir`, `compiler`, `decompiler`, `cli`, or `envoyio` (enforced by `TestEquivNoTranslatorImports`).
- **Equivalence Axioms & Three-Tier Coverage (`VC-5`)**: `internal/equiv`'s 10 rules uphold Reflexivity (`NaN == NaN`), Symmetry, Transitivity (exact `big.Rat` & IEEE-754 bits), recursive `Any` unpacking, strict wrapper presence, empty submessages, and `TypedStruct` vs `any` vs `any_raw` separation.
