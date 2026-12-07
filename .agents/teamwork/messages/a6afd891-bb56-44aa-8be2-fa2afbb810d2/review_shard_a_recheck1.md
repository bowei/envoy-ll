# Gate 2 Re-Check 1 — Shard A (Front-End, Syntax, Schema/IR & Forward Compiler)

- **Verdict**: **FAIL** (1 P0 blocker + 2 P1 major findings remaining; all 5 original P0 blockers and 3.5/4 original P1 findings are verified resolved)
- **Scope Verified**:
  - `docs/BUILD_PLAN.md`, `docs/VERIFICATION_CHECKLIST.md`
  - `docs/proposals/01-syntax-parser-formatter.md`, `02-ir-schema-registry.md`, `03-forward-compiler.md`
  - Cross-boundary seams in `04-reverse-decompiler.md`, `05-cli-tooling-ux.md`, `06-verification-conformance.md`, and `SPEC.md`

---

## 1. Confirmation of Prior Shard A Findings

| Prior Finding | Status | Verification Evidence |
|---|---|---|
| **P0-1**: `02` ↔ `03` `internal/ir` struct/field/constant mismatches | **RESOLVED** | `03` (§2.3.3:150–179, §2.5.2:301, §4.1:536–691) now matches `02` (§3.3.2 & §4.2:1474–1630) verbatim across all 13 previously mismatched structs, fields, pointers, and constants. |
| **P0-2**: `01` ↔ `05` `MergeComments` orphan handling | **RESOLVED** | Locked uniformly across `SPEC.md:274,280`, `BUILD_PLAN.md:203,354,752`, `01:339,353,569,573,860`, `04:876,952`, and `05:178–179,705,807` as `MergeComments(existing, target *File) *File` preserving unmatched comments in `merged.EOFTrivia` preceded by `# ell:unmatched-comments` (`UnmatchedCommentsSentinel`). |
| **P0-3**: Grammar/lowering gap for `map<K, Any>` / `repeated Any` / singular `Any` | **RESOLVED** | `01` §2.3:197–244 & §3.2:543–553 add `*syntax.InlineBlockExpr` with `<same-line> STRING` gating (strictly LL(1)) and `NewInlineBlock`; consumed consistently by `03` (§2.3.3:186–193, §2.5.3:355–361, §6.1:922) and `04` (§2.5.2:304, §2.5.5:395–400, §2.6:420–433, §6.2:943). |
| **P0-4**: `/config_dump` duplicated & contradictory extraction | **RESOLVED** | `schema.DecodeWire` + `schema.ExtractConfigDumpEnvelopes(cd *adminv3.ConfigDump, rawOverlays []UnregisteredAnyOverlay, reg *SchemaRegistry, opts DecodeOptions) ([]*XDSMessage, []diag.Diagnostic)` is locked verbatim across `SPEC.md:361`, `BUILD_PLAN.md:98,355,759,811`, `02:384–398,595`, `04:149–198,502,944`, `05:745`, and `06:255,632` (including unnamed content-hash dedup, `seenInlineStatic`, `W2004`/`I2002`, and canonical normalized projection). |
| **P0-5**: `FormatResource*` missing `"@type"` emission & stripping | **RESOLVED** | `02` §2.4.4:276–306 & §2.4.5:353–360 lock root `"@type"` injection on `EncodeWire`, root `"@type"` read & strip before `protojson.Unmarshal(..., DiscardUnknown: false)` on `DecodeWire`, and descriptor-guided AST traversal stopping at `google.protobuf.Struct` / `TypedStruct.value`. |
| **P1-1**: `gateway.ell` `LEAST_REQUEST` & omitted default `append_action` | **RESOLVED** | `SPEC.md` and `BUILD_PLAN.md` `gateway.ell` match byte-for-byte (149 lines, 3,060 bytes, `lb_policy = LEAST_REQUEST`); `BUILD_PLAN.md` §5.2 and `03` §4.4 compiled YAML match byte-for-byte (133 lines, 4,965 bytes, `append_action` omitted under `EmitUnpopulated: false`); `04` decompiled `gateway.ell` matches comment-stripped `SPEC.md` byte-for-byte. |
| **P1-2**: `ir.UnknownField.Data` wire framing | **RESOLVED** | Locked bit-for-bit across `SPEC.md:427–436`, `BUILD_PLAN.md:329,754`, `02:663–672,1701–1702`, `03:197–201,393–400`, and `04:274–298` as exact post-tag bytes from `protowire.ConsumeFieldValue` across all 5 valid wire types (`0, 1, 2, 3, 5`). |
| **P1-3**: Flattened multi-message Tier-1 blocks vs `raw {}` `E3008` | **RESOLVED** | Locked across `SPEC.md:63`, `BUILD_PLAN.md:356,785`, `02:1699–1700`, `03:288–290,366–372,887–891`, and `04:271–273,317` via recursive non-overlapping submessage merge (with `E3008` on leaf/repeated/map-key/`oneof` collisions and Tier-2 fallback in `04` for colliding inner fields). |
| **P1-4 (partial)** & new `SkipEncode` | **MOSTLY RESOLVED** | `03` `I3003` resolves the `I3002` collision; `03` lines 171–174 grammar/prose fixed; `02:1439` `E2021` package fixed (`internal/schema`); `BUILD_PLAN.md:261` `VC-8` typo fixed (`VC-1 through VC-7`); `CompileOptions.SkipEncode` integrated cleanly across `SPEC.md`, `BUILD_PLAN.md`, `03`, `05`, `06`. Remaining diagnostic/checklist drift tracked below. |

---

## 2. Remaining Actionable Findings (Fresh Scan + Regression Check)

### [P0 / Blocker] 1. `docs/VERIFICATION_CHECKLIST.md` Is Unupdated and Contradicts the Fixed Documents (`VC-1`–`VC-7`)
- `docs/VERIFICATION_CHECKLIST.md` still reflects the **pre-fix** state:
  - Line `6`: still declares `Current Gate 1 Audit Verdict: FAIL — 10 PASS / 6 FAIL across 16 auditable sub-checks`.
  - Lines `14–20`, `30–36`, `75–76`, `94–109`, `140–144`, `157–177`, `222–232`, `243–250`: still record all 6 already-resolved defects as open `FAIL`s (e.g., `BUILD_PLAN.md:257` `VC-8` typo, 13 IR mismatches in `03`/`04`, `tier1: 18` in `05`, `/config_dump` conflict, `MergeComments` orphan contradiction, 6 §6 symbol omissions).
  - Lines `130, 132`: still cite pre-fix `gateway.ell` metrics (`3,058 bytes`; `134 lines, 5,032 bytes`) rather than the updated metrics (`3,060 bytes`; `133 lines, 4,965 bytes`).
  - Does not verify or include any of the newly introduced locked contracts (`*syntax.InlineBlockExpr`, `MergeComments(existing, target)` + `# ell:unmatched-comments`, `schema.ExtractConfigDumpEnvelopes`, `schema.DefaultDecodeOptions`, `decompiler.DefaultDecompileOptions`, `CompileOptions.SkipEncode`, `equiv.EquivError`, `EquivalenceReport.Diagnostics`, `I3003`, `W6004`, retired `I4001`/`I4002`/`E6003`).
- **Required Fix**: Update `docs/VERIFICATION_CHECKLIST.md` to re-audit the current reconciled documents and record accurate line citations, updated metrics, new locked contracts, and passing statuses.

### [P1 / Major] 2. `docs/BUILD_PLAN.md` Still Cites Retired Diagnostic Codes (`E6003`, `I4001`–`I4002`) and Omits New `I3003` / `W6004` (`VC-6`)
- **`E6003` vs `W6004`**: `docs/BUILD_PLAN.md` lines `351` and `817` still cite `mixed any/any_raw E6003` / `mixed any/any_raw error (E6003)`, whereas `06-verification-conformance.md` (§3.3 lines `416–428`) removed `E6003` and replaced it with non-fatal warning **`W6004`** (`EquivalenceReport.Diagnostics` alongside `DiffTypeChanged`).
- **Retired `I4001`/`I4002`**: `docs/BUILD_PLAN.md` line `349` still cites `I4001`–`I4005`, whereas `04-reverse-decompiler.md` line `512` explicitly retired/unassigned `I4001` and `I4002` (Component 4 now defines `I4003`–`I4005` only).
- **Missing `I3003`**: `docs/BUILD_PLAN.md` lines `348` and `793` still list only `I3001`–`I3002`, omitting **`I3003`** added in `03-forward-compiler.md` (lines `238, 523, 979`).
- *(Companion polish)*: `docs/BUILD_PLAN.md` line `357` (Component 4 core entrypoints) omits `DefaultDecompileOptions()`, which `04` (§3.1:476, §6.3:952–953) and `05` (§2.3:174, §4.3:700, §6.1:810) lock and consume.

### [P1 / Major] 3. `03-forward-compiler.md` vs `01-syntax-parser-formatter.md` Lexer-vs-Compiler Error Code Boundary (`E1004`–`E1007` vs `E3007`) (`VC-6`, `VC-7`)
- `docs/proposals/03-forward-compiler.md` §2.3.3 line `182` states:
  > Component 1 (`internal/syntax`) rejects **lexically malformed** literals (e.g., invalid unit suffix, unparseable number syntax, or a raw byte-size token overflowing `uint64`) during lexing with `E1005`.
  In `docs/proposals/01-syntax-parser-formatter.md` §3.4 (lines `617–620`), those three conditions map to **`E1006`** (unknown unit suffix), **`E1004`** (malformed numeric literal), and **`E1007`** (byte-size `uint64` overflow) — NOT `E1005`.
- Moreover, `01-syntax-parser-formatter.md` §2.2.4 (line `162`) and §3.4 (line `618`) **still** reject **sub-nanosecond fractional precision** and **`Duration` range overflow (`±315,576,000,000s`)** during lexing with **`E1005`**, whereas `03-forward-compiler.md` §2.3.3 (line `183`) and §3.2 (line `505`) claim Component 3 rejects those exact conditions with **`E3007`**.
- **Required Fix**: Align `03` lines `182–184` and `505` with `01` lines `162, 167, 171, 617–620`: cite `E1004`–`E1007` accurately and clarify that `syntax.Parse` rejects lexically malformed/sub-nanosecond/out-of-range duration literals (`E1005`) and `uint64` byte-size overflows (`E1007`) at lex time, while `E3007` fires in `LowerCST`/`CompileIR` for semantic target-field bounds (port `0..65535`, HTTP status `100..599`, `uint32`/`int32` target overflow, negative duration on non-negative Envoy fields, or programmatic out-of-range `ir.DurationValue` passed directly to `CompileIR`).

*(Non-blocking note)*: In `04-reverse-decompiler.md` lines `423–429`, the `InlineBlockExpr` example omits canonical trailing commas after multi-line `ObjectExpr` entries (valid under `01`'s EBNF `ObjectSep ::= "," | <newline-in-trivia>`, though `01` §2.7.1:313,315 emits trailing commas in formatted multi-line objects).
