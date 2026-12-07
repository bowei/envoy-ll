# Gate 2 Independent Review — Shard B (Re-Check 1)
**Scope**: Fresh verification of all prior Shard B findings (`C1`–`C3`, `M1`–`M3`, `m1`–`m5`) plus a fresh scan of `docs/BUILD_PLAN.md`, `docs/proposals/04..06-*.md`, `docs/VERIFICATION_CHECKLIST.md`, `SPEC.md`, and cross-boundary seams with `01`–`03`.

## Verdict: **FAIL**

Substantive architectural fixes for **C1, C2, C3, M3, m1, m2, m3, m4**, and the core of **M1 / m5** are verified clean across the proposals. However, **1 blocking stale deliverable** (`docs/VERIFICATION_CHECKLIST.md` still reports `FAIL`) and **3 concrete cross-document contract/code regressions** remain and must be fixed before `PASS`.

---

## Remaining Actionable Findings

### R1 (Blocking — Stale Deliverable): `docs/VERIFICATION_CHECKLIST.md` Still Reports `FAIL` with Pre-Fix Defects
- **Location**: `docs/VERIFICATION_CHECKLIST.md` lines `6`, `14–20`, `30–36`, `72–76`, `94–109`, `130–132`, `140–144`, `157–177`, `190–196`, `222–232`, `241–250`
- **Issue**: `docs/VERIFICATION_CHECKLIST.md` was not refreshed after the Wave 1/2 edits. It still declares **`Current Gate 1 Audit Verdict: FAIL — 10 PASS / 6 FAIL`** (line `6`) and records all 6 old failures (`VC-1.2` `VC-8` typo, `VC-2.3` 13 IR mismatches, `VC-4.2` `tier1: 18`, `VC-5.2` duplicated `/config_dump` dedup & `W4005`, `VC-5.3` `MergeComments` orphan contradiction, `VC-7.2` symbol omissions), plus outdated canonical `gateway.ell` byte counts (`3,058` / `5,032` at lines `130, 132` vs. updated `3,060` / `4,965` in `BUILD_PLAN.md:383, 537`) and outdated diagnostic code count (`138` at lines `19, 190–196`, prior to retiring `I4001`, `I4002`, `E6003` and adding `W6004`).
- **Required Fix**: Re-run/update `docs/VERIFICATION_CHECKLIST.md` to reflect the current post-fix state (all `VC-1`–`VC-7` checks passing with accurate line numbers, byte counts, and updated diagnostic catalog counts).

### R2 (Major — Stale/Retired Diagnostic Codes & Projection Wording in `docs/BUILD_PLAN.md`):
- **Locations**:
  - `docs/BUILD_PLAN.md:351` & `:817` — Still cite retired **`E6003`** (`mixed any/any_raw E6003`) and **`W6001`–`W6003`**, contradicting `06-verification-conformance.md:191, 387, 414–431` where `E6003` was retired and replaced by `DiffTypeChanged` + non-fatal **`W6004`** (`W6001`–`W6004`; `E6000`–`E6002`, `E6004`–`E6009`).
  - `docs/BUILD_PLAN.md:349` — Still cites **`I4001`–`I4005`**, contradicting `04-reverse-decompiler.md:512, 535–537` which explicitly retired `I4001` and `I4002` (catalog is `I4003`–`I4005`).
  - `docs/BUILD_PLAN.md:833` — Risk mitigation still states `"preserving static static_resources order"`, contradicting the locked normalized `/config_dump` projection (`02:396–397`, `BUILD_PLAN.md:98, 324`) in which `Bootstrap.static_resources.{listeners,clusters,secrets}` is cleared and all included static + dynamic resources are sorted by `(ResourceKindPriority, Name, CanonicalContentHash)`.
- **Required Fix**: Update `BUILD_PLAN.md:349, 351, 817, 833` to match `02`, `04`, and `06`.

### R3 (Major — Compile-Breaking Function Arity Mismatch in `05-cli-tooling-ux.md`):
- **Location**: `docs/proposals/05-cli-tooling-ux.md:721` vs. `docs/proposals/06-verification-conformance.md:374` (`BUILD_PLAN.md:359`)
- **Issue**: `05-cli-tooling-ux.md:721` writes `opts := equiv.DefaultCompareOptions(); opts.Registry = reg` (zero arguments), whereas `06-verification-conformance.md:374` defines `func DefaultCompareOptions(reg *schema.SchemaRegistry) CompareOptions` (requires `reg`).
- **Required Fix**: Update `05-cli-tooling-ux.md:721` to `opts := equiv.DefaultCompareOptions(reg)`.

### R4 (Major — `equiv.EquivError` Struct Layout Mismatch Between `SPEC.md` and `06-verification-conformance.md`):
- **Location**: `.agents/teamwork/orchestrator/SPEC.md:547–551` vs. `docs/proposals/06-verification-conformance.md:349–355` (also `:311, 387, 671, 687`)
- **Issue**: `SPEC.md` §4.6 defines `type EquivError struct { Diag diag.Diagnostic }` with `Error() string` only, whereas `06-verification-conformance.md` §3.1 defines `type EquivError struct { Diag diag.Diagnostic; Cause error }` with `Error() string` and `Unwrap() error` while claiming verbatim match with `SPEC.md` §4.6 (`:311`). (Similarly, `SPEC.md` §4.5/§4.6 omit `DefaultDecompileOptions` / `DefaultCompareOptions` from their Go code blocks.)
- **Required Fix**: Sync `SPEC.md` §4.6 (`EquivError` fields/methods + `DefaultCompareOptions(reg)`) and §4.5 (`DefaultDecompileOptions()`) with `04` and `06`.

### R5 (Minor — Truncated Function Name & Symbol-Table Symmetry Polish):
- `docs/proposals/04-reverse-decompiler.md:86`: Pipeline diagram truncates `schema.ExtractConfigDumpEnvelopes` to `schema.ExtractConfigDump` (and `:897` phrasing says `"every dynamic /config_dump resource collection"` rather than referencing Component 2's normalized static+dynamic projection).
- `docs/proposals/05-cli-tooling-ux.md:807`: `Consumes From` for Component 1 omits `UnmatchedCommentsSentinel` (explicitly provided to Component 5 in `01:860` and referenced as `# ell:unmatched-comments` in `05:179`).
- `docs/proposals/06-verification-conformance.md:661`: `Consumes From` for Component 2 omits `schema.DefaultDecodeOptions` (called at `06:218, 255, 446` and provided to Component 6 in `02:1739`).

---

## Verified Resolved Since Prior Review
- **C1 (`/config_dump` single-owner extraction)**: Verified clean across `SPEC.md:360–361, 511`, `02:384–398, 594–595`, `04:21, 135, 149–193, 512`, `05:745, 808, 810`, and `BUILD_PLAN.md:98, 191–198, 324, 759, 811`. `ExtractConfigDumpEnvelopes(cd, rawOverlays, reg, opts)` signature matches verbatim across `SPEC.md`, `02`, `04`, and `BUILD_PLAN.md`.
- **C2 (Mixed static+dynamic `/config_dump` round-trip)**: Verified clean — normalized projection `[Bootstrap (static_resources cleared), ...sorted static+dynamic resources]` matches `FormatResourceYAML` 1:1 across `02:394–398`, `04:194–198`, `05:208–209`, `06:255, 632–633`, and `BUILD_PLAN.md:98, 129, 324`.
- **C3 (`MergeComments` orphan preservation)**: Verified clean — `MergeComments(existing, target *File) *File` with `# ell:unmatched-comments` (`UnmatchedCommentsSentinel`) in `merged.EOFTrivia` matches across `SPEC.md:274, 280`, `01:339–353, 569–573, 860`, `04:876, 952`, `05:178–179, 641, 705, 795, 807, 831`, and `BUILD_PLAN.md:203, 354, 752`.
- **M1 (Core `EquivalenceReport.Diagnostics`, `*EquivError`, `E6xxx` Exit 1)**: Verified in `06:349–362, 386–392, 412–431` and `05:118, 221–227, 386, 811` (pending R2 & R4 alignment).
- **M2 (`BUILD_PLAN.md` `VC-1..VC-7` & link target)**: `BUILD_PLAN.md:261` fixed to `VC-1 through VC-7`; `docs/VERIFICATION_CHECKLIST.md` exists (pending R1 content refresh).
- **M3 (`ir.UnknownField.Data` framing)**: Verified bit-for-bit identical `protowire.ConsumeTag` + `protowire.ConsumeFieldValue` framing across `SPEC.md:427–436`, `02:663–672`, `03:393–400`, `04:274–298`, and `BUILD_PLAN.md:329`.
- **m1 (`FuzzDecompileCompileRoundTrip`)**: Verified in `06:273–279` (all 7 concrete formats, `E4010` guard, `ValidateProto: false`, `SkipEncode: true`).
- **m2 (`--stats` `tier1: 20`)**: Verified in `05:708` matching `04:870`.
- **m3 (`ell diff --json`)**: Verified unified 6-key schema across `05:228–238, 725` and `06:565–589`.
- **m4 (Digest-pinned Envoy image)**: Verified in `05:844` matching `06:638` and `BUILD_PLAN.md:728`.
- **m5 (`DefaultDecompileOptions` & core §6 tables)**: Verified in `04:476, 500, 944, 952–953`, `05:174, 700, 808–811`, `06:450–456`, and `02:1736–1739` (pending R3 & R5).
