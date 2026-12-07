# Gate 2 Independent Review — Shard A (Front-End, Syntax, Schema/IR & Forward Compiler)

- **Verdict**: **FAIL** (5 P0 blockers, 4 P1 major findings requiring resolution before sign-off)
- **Reviewer Scope**:
  - `docs/BUILD_PLAN.md`
  - `docs/proposals/01-syntax-parser-formatter.md`
  - `docs/proposals/02-ir-schema-registry.md`
  - `docs/proposals/03-forward-compiler.md`
  - Cross-boundary seams inspected in `docs/proposals/04-reverse-decompiler.md`, `05-cli-tooling-ux.md`, `06-verification-conformance.md`
- **Audited Against**: `.agents/teamwork/ORIGINAL_REQUEST.md`, `README`, `.agents/teamwork/orchestrator/SPEC.md` (§2 ADRs 001–005, §4 Shared Contracts, §5 Canonical Example, §6–§7 Templates, §8 `VC-1`–`VC-7`).

---

## Executive Summary

The four Shard A documents are substantive, well-structured, and hit all required template sections (`SPEC.md` §6–§7), with strong alignment on top-level package names, diagnostic namespaces, ADR-001–005 principles, and byte/span accuracy on `gateway.ell`. However, deep cross-document verification revealed **5 blocking cross-module contradictions/gaps (P0)** and **4 major fidelity/consistency defects (P1)** that would break compilation, round-trip equivalence (`C(D(x)) ≡ x`), or idempotence (`D(C(D(x))) == D(x)`) if implemented as written.

---

## P0 Blockers (Must Fix)

### P0-1: Pervasive `internal/ir` Type, Field, and Constant Mismatches Between Proposal `02` and Proposal `03` (`VC-2`, `VC-4`)
Proposal `03` (`docs/proposals/03-forward-compiler.md`, §2.3.3 lines 152–174, §2.5.2 line 288, §4.1 lines 515–608) references IR structs, field names, and enum constants that do not match Proposal `02`'s authoritative `internal/ir` contract (`docs/proposals/02-ir-schema-registry.md`, §3.3.2 lines 723–1365 & §4.2 lines 1423–1579):

| Proposal `03` Reference (File:Line) | Proposal `02` Authoritative Definition (File:Line) |
|---|---|
| `ir.HeaderMutation`, `RequestHeaders.Mutations`, `HeadersToRemove []string` (`03`:170–174, 557) | `HeaderMutationsSpec{Options []*HeaderValueOptionSpec, Remove []string}` (`02`:789–805) |
| `ListenerFilterSpec{Shorthand, EmptyConfig}` (`03`:528) | `ListenerFilterSpec{ShortName, HasEmptyConfig}` (`02`:878–887) |
| `FilterChainSpec.TLS: &DownstreamTlsContextSpec`, `ClusterSpec.TLS: &UpstreamTlsContextSpec` (`03`:533, 594) | `TransportSocket *TransportSocketSpec{TLS: *TlsContextSpec{IsDownstream: bool}}` (`02`:892, 912–936, 1192) |
| `AccessLogSpec.Kind` (`03`:546) | `AccessLogSpec.ShortName` (`02`:1016) |
| `RouteSpec.Forward: &RouteActionSpec`; `RetryPolicySpec.RetryOn` (`03`:553–555) | `Forward *ForwardActionSpec`; `RetryPolicySpec{RetryOnRaw, RetryOnTokens, UseListForm}` (`02`:1115, 1126, 1170–1179) |
| `HttpConnectionManagerSpec.HTTPFilters`, `HTTPFilterSpec{Name, RawExt, Shorthand, EmptyConfig}` (`03`:563–575) | `HttpFilters []*HttpFilterSpec{ShortName, FilterName, HasEmptyConfig, Raw}` (`02`:983, 1027–1037) |
| `ClusterSpec{Type, LBPolicy}`, `CircuitBreakersSpec{Default: &ThresholdSpec}`, `HealthCheckSpec{UnhealthyThreshold: 3, HealthyThreshold: 1, HTTP: &HTTPHealthCheckSpec}` (`03`:585–593) | `ClusterSpec{DiscoveryType, LbPolicy}`, `CircuitBreakersSpec{Thresholds: []*CircuitBreakerThresholdSpec}`, `HealthCheckSpec{UnhealthyThreshold *uint32, HealthyThreshold *uint32, Kind: HealthCheckHTTP, HTTP: *HttpHealthCheckSpec}` (`02`:1184–1268) |
| `DataSource` / `Address` constants `Filename`, `InlineString`, `InlineBytes`, `EnvironmentVariable`, `Pipe`, `Socket` (`03`:152–162); `NameOverride` (`03`:288) | `DataSourceFilename`, `DataSourceInlineString`, `DataSourceInlineBytes`, `DataSourceEnvironmentVariable`, `AddressPipe`, `AddressSocket` (`02`:731–754); `FilterName` / `SocketName` / `Name` (`02`) |

*(Note: `04-reverse-decompiler.md` line 455 also refers to `LocalitySpec` instead of `02`'s `LocalityEndpointsSpec`.)*

**Required Fix**: Reconcile `03` (§2.3.3, §2.5.2, §4.1) to match `02` §3.3.2 verbatim (matching `02` §4.2's `gateway.ell` IR dump).

---

### P0-2: Direct `syntax.MergeComments` Orphan-Handling Contradiction Between Proposal `01` and Proposal `05` (`VC-2`, `VC-7`)
- **Proposal `01`** (`docs/proposals/01-syntax-parser-formatter.md` §2.8 step 4 line 335; §7.1 item 4 line 843): Explicitly specifies that orphan comments whose structural path no longer exists in `target` are **cleanly omitted/dropped**.
- **Proposal `05`** (`docs/proposals/05-cli-tooling-ux.md` §2.3 line 180; §3.5 `W5002` line 629; §5.2 line 778; §6.1 line 790; §7.1 line 814): Explicitly requires `syntax.MergeComments(target, commentSource)` to **preserve unmatched comments in `mergedCST.EOFTrivia` with an unmatched-comment marker** so `ell decompile --merge-comments` emits `W5002` ("placed at end of file") with zero silent comment loss.

**Required Fix**: Align `01` and `05` on one contract. Preserving unmatched comments deterministically in `EOFTrivia` (or returning/marking them cleanly as `05` requires) upholds zero-silent-comment-loss and satisfies `05`'s `W5002` contract; update `01` §2.8, §5.2, §6.2, and §7.1 accordingly (or explicitly remove EOF preservation from `05` if dropping is chosen).

---

### P0-3: Grammar/Lowering Gap for `map<K, google.protobuf.Any>` (e.g., `typed_per_filter_config`), `repeated google.protobuf.Any`, and Singular `Any` Inside Tier-2 `typed` / Tier-3 `raw` (`VC-3`, `VC-5`)
- In `01-syntax-parser-formatter.md` §2.3 (lines 185–213), `typed "<url>" { ... }`, `any "<url>" { ... }`, and `any_raw "<url>" { ... }` are **exclusively `Block` statements**, NOT `Expr` values.
- In `03-forward-compiler.md` §2.5.3 (line 348) and `04-reverse-decompiler.md` §2.5.5 (lines 370, 392), protobuf `map<K, V>` fields in Tier-2/Tier-3 are modeled strictly as ELL `ObjectExpr` literals (`{ "k" = <Expr> }`).
- Because `Block` cannot appear on the RHS of `=` inside `ObjectExpr` or inside `ListExpr`, **any `map<K, google.protobuf.Any>`** — including Envoy's ubiquitous `typed_per_filter_config` on `VirtualHost`, `Route`, and `WeightedCluster` (`SPEC.md` ADR-003 line 55, ADR-005 line 115) — as well as `map<K, Message>` containing nested `Any`/`unknown_fields`, `repeated google.protobuf.Any`, and singular `Any` fields inside `typed`/`raw` cannot be serialized as `ObjectExpr`/`ListExpr` without violating `01`'s EBNF!
- Neither `03` (`LowerCST`) nor `04` (`emit_cst.go`) defines the concrete CST block syntax for these shapes (e.g., singular `typed_config { typed "..." { ... } }`, repeated child blocks `configs { typed "..." { ... } }`, and labeled map-entry blocks `typed_per_filter_config "envoy.filters.http.rbac" { typed "..." { ... } }` — all of which are valid LL(1) `Block` syntax in `01` §2.3).

**Required Fix**: Lock the exact block-form CST representation for `Any` fields, `repeated Any`/`Message`, and `map<K, Any>`/`map<K, Message>` (including `typed_per_filter_config` in both Tier-1 and `--no-sugar`/`raw`) across `01` (§2.3 examples), `03` (§2.3 & §2.5.3), and `04` (§2.5.5 & §2.6).

---

### P0-4: `/config_dump` Extraction & Static Deduplication Duplicated and Contradictory Across `02`, `04`, and `BUILD_PLAN.md` (`VC-5`, `VC-6`, `VC-7`)
- **`02-ir-schema-registry.md` §2.4.6 (lines 348–357)** specifies that `schema.DecodeWire(..., FormatConfigDump, ...)` unpacks `envoy.admin.v3.ConfigDump`, deduplicates `static_*` against `BootstrapConfigDump.bootstrap.static_resources` emitting **`W2004`** (`SeverityWarning`), skips warming/draining states emitting **`I2002`**, and rebases `UnregisteredAnyOverlay.ProtoPath`, returning already-extracted Envoy resource envelopes. (`06-verification-conformance.md` lines 252, 606 and `05-cli-tooling-ux.md` lines 208, 728 explicitly rely on `schema.DecodeWire` returning extracted, deduplicated envelopes because `internal/equiv` has zero dependency on `internal/decompiler`.)
- **`04-reverse-decompiler.md` §2.4 (lines 145–197)** simultaneously specifies that Stage 2 (`configdump.go`) receives `ConfigDump` after `schema.DecodeWire`, unpacks the same 6 sections, deduplicates static resources emitting **`I4001`** (`SeverityInfo`), skips transient states emitting **`I4002`**, rebases `configs[1]...` overlay paths, and checks for missing `EndpointsConfigDump` (`W4007`). Once `DecodeWire` extracts `ConfigDump`, Stage 2 will never see a `ConfigDump` envelope!
- **`docs/BUILD_PLAN.md`** repeats both contradictory ownerships verbatim (line 752 for `internal/schema`; line 804 for `internal/decompiler`).
- **Functional gap in `02` §2.4.6**: Unlike `04` §2.4.2 (lines 173–179), `02` §2.4.6 does **not** deduplicate `static_route_configs` / `static_endpoint_configs` against inline static `route_config` / `load_assignment` in `Bootstrap` (so `DecodeWire` would emit duplicate standalone RDS/EDS envelopes that fail `bootstrap-yaml` recompile with `E3004`), nor does it handle structural-digest deduplication for unnamed (`Name == ""`) static resources or `ScopedRoutesConfigDump`.

**Required Fix**: Make `internal/schema` (`DecodeWire` + an exported helper for raw `*adminv3.ConfigDump` passed directly to `DecompileEnvelopes`) the single authoritative `/config_dump` extractor/deduplicator (incorporating `seenInlineStatic`, unnamed-digest deduplication, and `ScopedRoutesConfigDump`), reconcile diagnostic codes (`W2004`/`I2002` vs `I4001`/`I4002`), and narrow `04` Stage 2 (and `BUILD_PLAN.md` §6) to decompiler-side post-processing (`W4005` redacted secret scan, `W4007` EDS advisory, dynamic resource sorting).

---

### P0-5: `FormatResourceYAML` / `FormatResourceJSON` Missing `"@type"` Emission & Stripping Contract in `02` (`EncodeWire` ↔ `DecodeWire`) (`VC-5`)
- `02-ir-schema-registry.md` §2.4.5 (lines 309–324) specifies `EncodeWire` for `FormatResourceYAML` and `FormatResourceJSON` as emitting raw `protojson.Marshal(msgToMarshal)` objects. Because `msgToMarshal` is a concrete message (not `*anypb.Any`), `protojson.Marshal` **never** emits `"@type"`.
- Without `"@type"`, `DecodeWire` cannot round-trip minimal standalone resources (e.g., `{name: "r1"}` is ambiguous between `Listener`, `RouteConfiguration`, `Cluster`, and `Secret`) or arbitrary Tier-2 standalone resources explicitly allowed by `03` §2.4.1 (line 215, e.g., `envoy.extensions.filters.http.buffer.v3.Buffer`).
- Conversely, `02` §2.4.6 (line 345) and `04` §2.3 (line 130) expect `"@type"`-annotated standalone resources on decode, yet `02` §2.4.4 step 4 (line 280) calls `protojson.UnmarshalOptions{DiscardUnknown: false}` directly on `targetMsg` — which **rejects `"@type"` as an unknown field (`E2014`)** unless `"@type"` is explicitly stripped (or unmarshaled via `Any`) before unmarshaling into `targetMsg`.

**Required Fix**: Specify in `02` §2.4.4–§2.4.5 that `EncodeWire` writes `"@type": "type.googleapis.com/<FullName>"` as the first key on `FormatResourceYAML`/`FormatResourceJSON` documents, and `DecodeWire` uses `"@type"` to select `targetMsg` (with heuristic fallback for hand-written Envoy files lacking `"@type"`) and strips `"@type"` prior to `protojson.Unmarshal(..., targetMsg)`.

---

## P1 Major Findings (Should Fix)

### P1-1: Canonical `gateway.ell` Compiled YAML & Round-Trip Contradict `EmitUnpopulated: false` and ADR-005 Invariant 4 (`BUILD_PLAN.md`, `03`, `04`) (`VC-4`, `VC-5`)
- Both `docs/BUILD_PLAN.md` §5.2 (lines 601, 625) and `docs/proposals/03-forward-compiler.md` §4.4 (lines 724, 748) show `append_action: APPEND_IF_EXISTS_OR_ADD` and `lb_policy: ROUND_ROBIN` in the compiled output of `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}`.
- In Envoy v3 protobufs, `HeaderValueOption.append_action = APPEND_IF_EXISTS_OR_ADD` (`0`) and `Cluster.lb_policy = ROUND_ROBIN` (`0`) are non-optional proto3 enum defaults (`fd.HasPresence() == false`), identical in presence semantics to `CircuitBreakers.Thresholds.priority = DEFAULT` (`0`, which `03` line 652 correctly notes is omitted by `EmitUnpopulated: false`). Thus `protojson` with `EmitUnpopulated: false` omits both fields!
- Furthermore, under ADR-005 Invariant 4 (`SPEC.md` line 119; `04` line 299), proto3 non-optional zero scalars are omitted on decompile (`protoreflect.Message.Range` skips `lb_policy == 0`). Consequently, `Decompile(gateway.yaml)` will omit `lb_policy = ROUND_ROBIN`, contradicting `03` line 791, `04` line 773, and `BUILD_PLAN.md` line 818 claiming byte-for-byte reproduction of comment-free `gateway.ell` unless `04` explicitly defines a special-case rule or `BUILD_PLAN`/`03`/`04` clarify that `lb_policy = ROUND_ROBIN` is dropped in canonical `D(x)` (leaving `D(C(D(x))) == D(x)` intact).

### P1-2: `ir.UnknownField.Data` Wire-Byte Encoding Convention Unspecified in `02`, Incomplete for Groups in `03`, Ambiguous in `04` (`VC-2`, `VC-5`, `VC-7`)
- `03-forward-compiler.md` §6.1 (line 839) delegates "`UnknownField.Data` encoding conventions" to Component 2, and §2.5.4 (lines 382–383) assumes unprefixed payload bytes for `wire_type == 2` (`protowire.AppendBytes`) while omitting `wire_type == 3`/`4` (`StartGroup`/`EndGroup`, which `protowire.ConsumeField` bundles into a single entry).
- `02-ir-schema-registry.md` (lines 618–622) defines `UnknownField{Number, WireType, Data}` without defining `Data`'s byte layout for wire types `0`, `1`, `2`, `3`/`4`, `5`.
- `04-reverse-decompiler.md` (line 269) parses via `protowire.ConsumeField` without stating whether the varint length prefix on `wire_type == 2` or the end-group tag on `wire_type == 3` is stripped, risking double-prefixing or wire corruption on round-trip.

**Required Fix**: Lock the exact `UnknownField.Data` wire-type encoding table in `02` §2.5 / §3.3 (e.g., exact post-tag payload bytes for all wire types `0`/`1`/`2`/`3`/`5`, or explicit per-type framing including `StartGroup`), and align `03` lines 189–190 & 382–383 and `04` line 269.

### P1-3: Flattened Multi-Message Tier-1 Blocks (`tls`, `endpoint`) Conflict with Atomic Non-Deep-Merging `raw {}` (`E3008`) (`02`, `03`, `04`) (`VC-5`)
- `03-forward-compiler.md` §5.2 (line 804) enforces atomic field-level ownership: `raw {}` never deep-merges into a Tier-1-populated submessage (emitting `E3008`), relying on every nested Tier-1 block having its own `Passthrough`.
- However, `TlsContextSpec` (`02` lines 921–936) flattens three nested Envoy protobuf messages (`DownstreamTlsContext`/`UpstreamTlsContext`, `CommonTlsContext`, and `TlsParameters`) into a single `tls { ... }` block with one `Passthrough`; similarly, `EndpointSpec` (`02` lines 1334–1342) flattens `LbEndpoint` + `Endpoint` into one `endpoint "..."` block with one `Passthrough`.
- If an Envoy config sets a Tier-1 field inside `CommonTlsContext` (e.g., `tls_certificates`) alongside an unmodeled `CommonTlsContext` or `TlsParameters` field (e.g., `key_log`, `custom_handshaker`, `ecdh_curves`), `04` §2.5.3 (line 288) has no guard rejecting `tls {}` fallback to `transport_socket ... { typed ... }` and `tls { raw { ... } }` would fail with either `E3008` (if wrapping `common_tls_context`) or `E3009` (if placing `key_log` on `DownstreamTlsContext`).

**Required Fix**: Either tighten `04`'s Tier-1 safety guards for `tls` and `endpoint` to fall back to Tier-2 when flattened inner submessages have unmodeled fields, or add inner sub-passthroughs/blocks in `02`/`03`/`04`.

### P1-4: Internal Diagnostic Collisions, Error-Boundary Drift, and Broken Links (`BUILD_PLAN.md`, `02`, `03`) (`VC-6`, `VC-7`)
1. **`03-forward-compiler.md` internal `I3002` collision & syntax/prose slips**:
   - Line 225 (§2.4.2) reuses `I3002` for dynamic-CDS unresolved-cluster info, conflicting with `I3002`'s locked definition in §2.5.4 (line 365) and §3.2 (line 503) ("Tier-3 `any` matched a registered descriptor").
   - Lines 171–172 write `add { "<key>" = "<val>", ... }` and `set { "<key>" = "<val>", ... }` with commas inside a `Block` (`01`'s EBNF does not allow commas between `Block` items).
   - Line 174 has contradictory phrasing ("merged if multiple `remove` attributes are forbidden via `E3005`").
2. **`03` vs `01` error-code boundary (`E1005` vs `E3007`)**: `03` §2.3.3 (line 182), §3.2 (line 486), and §7.1 (line 863) state `LowerCST` emits `E3007` for sub-nanosecond durations and `Duration` range overflow, whereas `01` §2.2.4 (line 162) & §3.4 (line 581) already reject both during `syntax.Parse` with `E1005`. Clarify that `E3007` covers target integer-width bounds and `CompileIR` validation on programmatic IR.
3. **`02-ir-schema-registry.md` line 1389 (`E2021`)**: Attributes `ParseByteSizeLiteral` to `internal/ir`, whereas §3.2 (line 555) exports `ParseByteSizeLiteral` in `internal/schema`.
4. **`docs/BUILD_PLAN.md` broken relative links & `VC-8` mismatch**: Lines 7 and 257 link to `VERIFICATION_CHECKLIST.md`, which does not yet exist under `docs/` (`docs/VERIFICATION_CHECKLIST.md` is missing), and line 257 cites `VC-1 through VC-8` whereas `SPEC.md` §8 only defines `VC-1` through `VC-7`.

---

## Verified Passing Areas (Shard A)

- **Requirements & Templates (`VC-1`)**: `BUILD_PLAN.md` and Proposals `01`, `02`, `03` contain all required ADRs (001–005), 6-phase build plan, and all 8 mandatory proposal sections.
- **Core Public API Signatures (`VC-2`)**: `internal/diag`, `internal/syntax` (`Parse`, `Format`, `FormatSource`, `MergeComments`, CST types), `internal/schema` (`SchemaRegistry` 13 methods, `WireFormat`, `XDSMessage`, `UnregisteredAnyOverlay`, `DecodeWire`, `EncodeWire`), and `internal/compiler` (`CompileOptions`, `CompileResult`, `PureProtos`, `LowerCST`, `CompileIR`, `Compile`) match `SPEC.md` §4.1–§4.4 verbatim.
- **Diagnostic Namespace Disjointness (`VC-6`)**: `E1xxx`/`W1xxx`/`I1xxx`, `E2xxx`/`W2xxx`/`I2xxx`, and `E3xxx`/`W3xxx`/`I3xxx` have zero cross-component code collisions.
- **Canonical `gateway.ell` Spans & Syntax (`VC-3`, `VC-4`)**: `gateway.ell` in `BUILD_PLAN.md` matches `SPEC.md` §5.1 byte-for-byte (149 lines, 3,058 bytes), conforms cleanly to `01`'s LL(1) EBNF, and byte/line/column offsets in `01` §4.1 and `03` §4.3 are exact.
- **Package Dependency Acyclicity (`VC-7`)**: `internal/diag` → `internal/ir` / `internal/syntax` / `internal/schema` → `internal/compiler` is strictly acyclic with zero reverse imports.
