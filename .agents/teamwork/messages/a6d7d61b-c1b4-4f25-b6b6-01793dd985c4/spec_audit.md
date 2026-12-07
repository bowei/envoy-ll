# Stage-1 Specification Audit Report — `SPEC.md`

**Checked Files**:
- `/usr/local/google/home/bowei/work/envoy-little-lang/.agents/teamwork/ORIGINAL_REQUEST.md` (lines 1–26)
- `/usr/local/google/home/bowei/work/envoy-little-lang/README` (lines 1–7)
- `/usr/local/google/home/bowei/work/envoy-little-lang/.agents/teamwork/orchestrator/SPEC.md` (lines 1–723)

## Executive Verdict

**Not ready as-is for parallel Wave-1 fan-out (M1–M6) — fix P0/P1 findings in `SPEC.md` first.**

Requirements coverage against `ORIGINAL_REQUEST.md` (R1, R2, and all three Acceptance Criteria) is structurally strong: the 6-component decomposition, justified ADRs 001–005, three-tier lossless model, 8-section proposal template, `docs/BUILD_PLAN.md` outline, and `docs/VERIFICATION_CHECKLIST.md` (`VC-1`..`VC-7`) match the request cleanly with no major unrequested scope.

However, `SPEC.md` currently contains **two P0 architectural/contract contradictions** (one protobuf impossibility that breaks the canonical example itself, and one direct package dependency cycle/violation), **three P1 round-trip fidelity / canonical-example defects**, and **a set of P2 cross-component Go interface & CLI mismatches** that will cause M1–M6 to diverge when drafted in parallel.

---

## P0 — Blockers (Must Fix Before Fan-Out)

### P0-1. Unregistered JSON `google.protobuf.Any` Cannot Live in `[]proto.Message` / `anypb.Any`
- **References**: `SPEC.md` §2 ADR-003 (lines 62–64), §4.4 `CompileResult.Protos []proto.Message` (line 372), §4.5 `DecompileProtos(..., msgs []proto.Message, ...)` (line 422), §4.6 `CompareProtos(left, right []proto.Message, ...)` (line 462), §5.1 (lines 582–587), §5.2 (line 654).
- **Problem**:
  1. In Go `google.golang.org/protobuf`, `anypb.Any.Value` stores **protobuf binary wire bytes**, which require a `MessageDescriptor` (field numbers & wire types) to encode. An unregistered extension such as `gateway.ell`'s `any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" { mode = "STRICT" sample_rate = 100 }` **cannot** be marshaled into `anypb.Any.Value` inside `CompileResult.Protos`.
  2. Conversely, `protojson.Unmarshal` **errors** when encountering an unregistered `@type` URL in Envoy YAML/JSON.
  3. Silently wrapping it in `xds.type.v3.TypedStruct` would alter the emitted JSON/YAML `@type` (breaking Invariant 1 `C(D(x)) ≡ x`), and conflates direct unregistered `@type` JSON objects with real `xds.type.v3.TypedStruct` / `udpa.type.v1.TypedStruct` protos (which *are* registered Envoy/xDS protobuf messages and must preserve their distinct wire shape).
  4. Putting raw JSON bytes in `anypb.Any.Value` would produce corrupt protobuf wire bytes that crash `proto.Marshal` / `protojson.Marshal`.
- **Actionable Fix**:
  - Define a shared lossless carrier envelope in Component 2 (`internal/schema`), e.g. `schema.XDSMessage` (or `schema.Envelope`), pairing `Message proto.Message` with an explicit side-table of unregistered JSON `Any` overlays keyed by canonical proto path (or a deterministic placeholder sentinel swapped in a `protojson` pre/post-pass owned by `internal/schema`).
  - Update `CompileResult.Protos`, `DecompileProtos`, and `CompareProtos` to carry/accept this envelope (or explicitly document that `[]proto.Message` is only valid when no unregistered JSON `Any` payloads exist, and expose envelope-based entrypoints for full Tier-3 round-tripping).
  - Explicitly distinguish `xds.type.v3.TypedStruct` / `udpa.type.v1.TypedStruct` (Tier-2 registered protos, preserving exact `@type`) from direct unregistered `any "<type_url>" { ... }` (Tier-3 JSON overlay).

### P0-2. Package Dependency Violation & Format Enum Mismatch (`internal/equiv` ↔ `internal/compiler` ↔ `internal/decompiler` ↔ `internal/cli`)
- **References**: `SPEC.md` §3 diagram & note (lines 120–145), §4.4 `compiler.TargetFormat` (lines 350–359), §4.5 `decompiler.InputFormat` (lines 386–396), §4.6 `equiv.CompareSerialized` (line 463), §4.7 `ell diff` & `ell decompile` (lines 471, 474).
- **Problem**:
  1. §3 (line 145) locks that "`internal/equiv` depends only on `internal/schema` and `internal/diag` plus protobuf libs" (and the ASCII diagram has no edge from Component 6 to Component 3). Yet §4.6 (line 463) defines `CompareSerialized(left, right []byte, format compiler.TargetFormat, opts CompareOptions)`, directly importing `internal/compiler` and violating §3 / `VC-7`.
  2. Format names diverge between compiler and decompiler: `compiler.TargetFormat` splits `xds-snapshot-yaml` and `xds-snapshot-json`, whereas `decompiler.InputFormat` only defines `xds-snapshot` (singular) plus `auto` and `config-dump`. A user compiling with `--format xds-snapshot-yaml` cannot pass `--from xds-snapshot-yaml` to `ell decompile`.
  3. `CompareSerialized` accepts a single `format` for both sides, which cannot support `ell diff`'s asymmetric flags (`--left-format` vs `--right-format`, e.g., `bootstrap-yaml` vs `bootstrap-json`, or `ell` vs `config-dump`).
- **Actionable Fix**:
  - Move a single unified `WireFormat` enum (including `bootstrap-yaml`, `bootstrap-json`, `resource-yaml`, `resource-json`, `xds-snapshot-yaml`, `xds-snapshot-json`, `config-dump`, and `auto` for input decoding) plus shared YAML/JSON ↔ envelope codec helpers into Component 2 (`internal/schema`).
  - Remove the `internal/compiler` dependency from `internal/equiv`. Update `CompareSerialized` to accept `(left []byte, leftFmt schema.WireFormat, right []byte, rightFmt schema.WireFormat, opts CompareOptions)` (while `ell diff` compiles `.ell` inputs first before passing envelopes to `equiv.Compare`).

---

## P1 — High-Priority Fidelity & Canonical-Example Gaps

### P1-1. `RawFields` & `UnknownFields` Missing on `BootstrapNode` and Nested Tier-1 Specs + Undefined `raw {}` Conflict Rule
- **References**: `SPEC.md` §2 ADR-003 (line 61), §4.3 `IRDocument` / `ResourceNode` (lines 292–306), §5.1 (lines 640–642).
- **Problem**:
  - ADR-003 (line 61) guarantees `raw { ... }` is allowed inside **any** Tier-1 or Tier-2 block. Yet §4.3 only attaches `RawFields` and `UnknownFields` to `ResourceNode` (and `UnknownFields` to `TypedMessage`), omitting `BootstrapNode` and nested Tier-1 specs (`HttpConnectionManagerSpec`, `FilterChainSpec`, `VirtualHostSpec`, `RouteSpec`, `RouteActionSpec`, `DownstreamTlsContext`, `HealthCheckSpec`, etc.). In real Envoy configs, unmodeled fields occur heavily on nested messages (e.g., `HttpConnectionManager.xff_num_trusted_hops`, `RouteAction.host_rewrite_literal`, `DownstreamTlsContext.require_client_certificate`, `Bootstrap.flags_path`). Without passthrough on every Tier-1 node, Invariant 1 (`C(D(x)) ≡ x`) fails.
  - Also, merge behavior when `raw { ... }` sets a field already populated by Tier-1 (or selects a conflicting `oneof` branch) is unspecified.
- **Actionable Fix**:
  - Add a shared embedded `ir.Passthrough` struct (`RawFields []FieldEntry`, `UnknownFields []UnknownField`) required on `BootstrapNode` and every Tier-1 `*Spec` struct (and `TypedMessage`).
  - Lock the merge rule: a `raw {}` field that collides with a Tier-1-populated field or conflicts with a Tier-1 `oneof` branch MUST produce a compile error (`E3xxx`), never silently overwrite. Also clarify how truly unrecognized JSON field names (from newer Envoy versions without descriptors) behave in `raw {}`.

### P1-2. Canonical Example (`gateway.ell`) & Tier-1 Syntax/Mapping Defects
- **References**: `SPEC.md` §2 ADR-004 (lines 80–88), §4.2 (lines 222–240), §5.1 (lines 494–644), §5.2 (lines 648–656).
- **Problems**:
  1. **`access_log "stdout" { path = "/dev/stdout" }` (lines 534–536)**: Real Envoy v3 `StdoutAccessLog` (`envoy.extensions.access_loggers.stream.v3.StdoutAccessLog`) has **no `path` field**; `path` belongs to `FileAccessLog` (`envoy.extensions.access_loggers.file.v3.FileAccessLog`, canonical name `envoy.access_loggers.file`). Using `"stdout"` with `path` conflates two distinct extensions and makes `AccessLog.name` ambiguous on round-trip. Fix to `access_log "file" { path = "/dev/stdout" }` (or `access_log "stdout" {}` without `path`) and document the exact mapping in §5.2.
  2. **`DataSource` canonical form contradiction (`body = "ok\n"` line 567 vs `inline("...")` line 88)**: `DirectResponseAction.body` is a `envoy.config.core.v3.DataSource` (same proto type as `TlsCertificate.certificate_chain` and `ValidationContext.trusted_ca`). Lock whether bare `"..."` is canonical for `inline_string` (with `inline("...")` accepted as alias) or `inline("...")` is canonical — otherwise `gateway.ell` violates Invariant 2 (`D(C(D(x))) == D(x)`) and `VC-4`.
  3. **`request_headers { add { "x-gateway" = "ell" } }` (lines 554–558, §5.2 line 653)**: Envoy's `request_headers_to_add` is an **ordered repeated list** of `HeaderValueOption` (allowing duplicate keys, interleaved `add`/`set`, `ADD_IF_ABSENT`/`OVERWRITE_IF_EXISTS`, `keep_empty_value`, and deprecated `append`). Splitting into `add {}` and `set {}` blocks loses interleaved ordering and cannot express duplicate keys or extra `HeaderValueOption` fields. Lock a deterministic Tier-1 fallback rule (e.g., use `add {}`/`set {}` sugar only when lossless—no duplicate keys, no interleaved actions, no `keep_empty_value`/other `AppendAction`—and fall back to ordered `header { ... }` blocks or `raw {}` otherwise).
  4. **Tier-2 byte-size decompilation rule (`max_request_bytes = 1MiB`, line 577, §5.2 line 652)**: ADR-004 (line 86) says decompiler emits `KiB`/`MiB`/`GiB` for "byte-limit integer/wrapper fields", and `gateway.ell` uses `1MiB` inside Tier-2 `typed "...Buffer"`. Without a locked Tier-2 detection rule (e.g., `SchemaRegistry` metadata / `_bytes` or `_buffer_limit` suffix heuristic), M4 either fails to emit `1MiB` for `gateway.ell` or absurdly emits `max_connections = 4KiB` for non-byte integer fields.
  5. **Underspecified syntax locks that will diverge across M1–M4**:
     - **`unknown_fields { ... }`** (ADR-003 line 64, VC-5) has **no concrete syntax** anywhere in `SPEC.md` (and must support repeated field numbers, wire type, and base64 payload while §4.2 `Block.Labels` allows only string tokens). Lock an exact shape (e.g., `unknown_fields { field { number = 999 wire_type = 2 data_base64 = "..." } }`).
     - **Negative numeric literals** (`-1`, `-0.5`) are missing from ADR-004 (line 82) and §4.2 `Expr` (required for Envoy `int32`/`int64`/`double` fields like `SocketOption.int_value`, `Int64Range`, `DoubleRange`).
     - **Generic network filters inside `filter_chain`** (interleaved with `http_connection_manager`/`tcp_proxy`), **non-TLS `transport_socket`**, and **non-TCP/IP `Address`** (`pipe`, UDP `socket_address`, IPv6 `"[::1]:8080"`, `envoy_internal_address`) have no locked block/constructor conventions.
     - **`ObjectExpr` keys** (must allow quoted strings for keys like `"envoy.lb"`, `"a.b/c"`, and non-string protobuf map keys like `map<uint32, ...>`), **empty/optional block labels** (e.g., `listener "" {}`, optional `route "name" {}`), and **`retry_on` comma-string edge cases** (e.g. `"5xx, reset"` with whitespace).

### P1-3. `/config_dump`, `--no-sugar`, and Multi-File Compilation Semantics Underspecified
- **References**: `SPEC.md` §2 ADR-003 (line 69), §2 ADR-004 (lines 89–93), §2 ADR-005 (lines 98–103), §4.4 (lines 376–378), §4.5 (lines 401–403).
- **Problems**:
  1. **`/config_dump` duplication & Invariant 1 scope**: Live Envoy `/config_dump` duplicates static listeners/clusters/secrets across `BootstrapConfigDump.bootstrap.static_resources` AND `ListenersConfigDump.static_listeners` / `ClustersConfigDump.static_clusters` / `SecretsConfigDump.static_secrets`, redacts secrets, and mixes `bootstrap` with dynamic `route_config`/`endpoints`. Because `IncludeStatic` and `IncludeDynamic` both default to `true` (§4.5), decompiling a live `/config_dump` produces `bootstrap` + top-level `route_config`/`endpoints`, which then fails `ell compile` with `E3004` under the default `bootstrap-yaml` target!
     - **Fix**: Explicitly lock (a) deduplication precedence for `/config_dump` (e.g., `BootstrapConfigDump` authoritative for static resources, or `static_*` deduped by kind+name), (b) that `/config_dump` is a *projection* (Invariant 1 applies to config payloads and to the extracted xDS resource set, not raw admin metadata/redacted secrets), and (c) how mixed `bootstrap` + dynamic RDS/EDS documents compile (e.g., `--format resource-yaml` emits all top-level resources, or split/filter options).
  2. **Top-level `typed` blocks (`--no-sugar`)**: ADR-004 (lines 90–93) omits how top-level `typed "envoy.config.bootstrap.v3.Bootstrap" { ... }` (and top-level `typed` Listener/Cluster/Secret/RouteConfiguration/ClusterLoadAssignment emitted by `ell decompile --no-sugar`) map into `bootstrap-*` and `xds-snapshot-*` formats. Without locking this, `C(D(x, NoSugar: true)) ≡ x` fails.
  3. **Multi-file compilation (`files []*syntax.File`)**: Lock v1 rules: no `import`/`include` directive in core ELL; multiple CLI files are merged in argument order; duplicate `bootstrap` blocks or duplicate `(ResourceKind, Name)` definitions are compile errors (`E3xxx`); conflicting `envoy_api` values error.

---

## P2 — Medium-Priority Go Interface, Serialization & CLI Polish

1. **`SchemaRegistry` vs `protoregistry.MessageTypeResolver` (§4.3 lines 269–275)**:
   - `FindMessageByURL` / `FindMessageByName` return `(protoreflect.MessageType, bool)` rather than `(protoreflect.MessageType, error)`, so `*SchemaRegistry` cannot be passed directly as `protojson.MarshalOptions{Resolver: ...}` or `protojson.UnmarshalOptions{Resolver: ...}`. Add `Resolver() protoregistry.MessageTypeResolver` (and extension resolver if needed) or align signatures. Also define `TypeInfo` (line 275) and the descriptor lookup seam needed by `ell schema describe`.
2. **Lock `protojson.MarshalOptions{UseProtoNames: true}` and YAML-to-JSON 64-bit integer fidelity (ADR-002 line 39, §4.4)**:
   - Standard `protojson` defaults to `camelCase` (`staticResources`, `connectTimeout`), whereas Envoy canonical YAML/JSON uses `snake_case` (`static_resources`, `connect_timeout`). Lock `UseProtoNames: true` for deterministic Envoy-idiomatic output.
   - Specify that the `yaml.v3` → JSON bridge preserves exact `int64`/`uint64` precision (no `float64` coercion), handles YAML timestamps/anchors/multi-doc `---`, and rejects non-string map keys cleanly.
3. **PGV `ValidateAll()` does not apply to `dynamicpb.Message` (ADR-002 line 41)**:
   - Generated `ValidateAll()` methods exist only on compiled `go-control-plane` structs, not on `dynamicpb.Message` instances loaded via `--descriptor-set`. Clarify that Tier-2 custom descriptor messages either run `protovalidate` (for `buf.validate` rules) or emit an informational/warning diagnostic when PGV validation is unavailable.
4. **`equiv.CompareProtos` recursive `Any` unpacking (§4.6 lines 441–463)**:
   - Explicitly specify that `equiv` MUST unpack registered `google.protobuf.Any` messages and compare them structurally (recursively normalizing map order and `type.googleapis.com/` prefixes), rather than comparing raw `Any.Value` wire bytes (which are non-canonical in protobuf).
5. **Duration literal grammar & canonical emission (ADR-004 line 85)**:
   - Lock supported duration units (`ns`, `us`, `ms`, `s`, `m`, `h`, fractional seconds like `1.5s`, negative durations if valid) and the exact canonical decompile formatting rule (e.g., `90s` vs `1m30s`, `1500ms` vs `1.5s`) so M1/M2/M3/M4 uphold Invariant 2 (`D(C(D(x))) == D(x)`).
6. **Synthesized CST formatting, error safety & `--merge-comments` seam (§4.2, §4.7)**:
   - Explicitly specify that `syntax.Format(file *File)` formats **synthesized CSTs** (from M4, with zero `Span`s and no whitespace trivia) into canonical indentation/spacing, and that `FormatSource` refuses to emit formatted output when syntax errors exist (so `ell fmt -w` never corrupts broken files).
   - Define `syntax.Token` / `syntax.Trivia` / CST builder & comment-merge helper boundary so Component 4 (`decompiler`) and Component 5 (`--merge-comments`) don't invent conflicting contracts.
7. **Minor CLI & Diagnostic Consistency Fixes (§4.1, §4.7)**:
   - Add `--envoy-bin path` to `ell check` (currently only on `ell compile`, line 470 vs 473).
   - Align `ell decompile` flags with `DecompileOptions` (`--include-static` / `--include-dynamic` or `--static-only` / `--dynamic-only`, and `xds-snapshot-yaml`/`xds-snapshot-json`).
   - For `ell inspect --xds-server`: add `--node-cluster` (typically required by Envoy ADS servers) and bound v1 scope explicitly to SOTW ADS snapshot with a quiescence timeout (plus TLS/auth flag hooks) to avoid open-ended gRPC scope creep.
   - Define `I1000`–`I6999` (or note code format) for `diag.SeverityInfo` (§4.1 line 186), and explicitly document stdin/stdout (`-` or omitted path) conventions across CLI commands.

---

## Summary of Priority Actions for `SPEC.md`

| Priority | Item | Prevents Contradiction Across |
|---|---|---|
| **P0-1** | Add lossless carrier envelope & pre/post `protojson` strategy for unregistered JSON `Any` (and distinguish `TypedStruct`) | M2, M3, M4, M6 |
| **P0-2** | Move unified `WireFormat` enum to `internal/schema`; decouple `internal/equiv` from `internal/compiler`; support asymmetric diff formats | M2, M3, M4, M5, M6 |
| **P1-1** | Require `Passthrough` (`RawFields`/`UnknownFields`) on `BootstrapNode` and all nested Tier-1 specs + lock `raw {}` conflict error rule | M2, M3, M4 |
| **P1-2** | Fix `gateway.ell` (`access_log "file"`, `DataSource` canonical form, `request_headers` fallback, Tier-2 byte-size rule) & lock missing syntax (`unknown_fields`, negative numbers, generic network filter, non-TLS socket, `Address` variants, quoted `ObjectExpr` keys) | M1, M2, M3, M4, M7 |
| **P1-3** | Lock `/config_dump` deduplication & projection scope, `--no-sugar` top-level `typed` compilation, and multi-file merge rules | M3, M4, M5, M6 |
| **P2-1..7** | `SchemaRegistry.Resolver()`, `UseProtoNames: true`, `dynamicpb` validation note, recursive `Any` equiv comparison, duration canonicalization, synthesized CST `Format` & `--merge-comments` seam, CLI flag alignment | M1–M6 |
