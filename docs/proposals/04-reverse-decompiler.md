# Component 4 Design Proposal: Reverse Decompiler (`Envoy xDS → ELL`)

> **Component**: Component 4 — Reverse Decompiler (`internal/decompiler`)  
> **Go Package**: `github.com/envoy-little-lang/ell/internal/decompiler`  
> **Status**: Refined Design Proposal (Wave 1)  
> **Authoritative Spec**: Master Architecture & Design Specification (`SPEC.md`, ADR-001 through ADR-005)

---

## 1. Overview, Responsibilities & Non-Goals

### 1.1 Overview

`internal/decompiler` implements the reverse half ($D: \text{xDS} \to \text{ELL}$) of the Envoy Little Language (`ELL`) bidirectional translation loop. It takes arbitrary valid Envoy xDS v3 configurations — whether serialized as Bootstrap YAML/JSON, standalone resource YAML/JSON (including multi-document `---` streams), xDS cache snapshots, Envoy Admin `/config_dump` JSON, or in-memory `[]*schema.XDSMessage` / `[]proto.Message` envelopes — and lifts them deterministically into canonical, human-readable, losslessly round-trippable `.ell` source code.

The central design principle of Component 4 is **structural losslessness via field accounting**: every populated protobuf field, every registered or unregistered `google.protobuf.Any` payload, and every wire-level protobuf unknown field MUST be explicitly accounted for during lifting. Nothing may be silently dropped. Any construct that matches a verified Tier-1 idiom guard lifts into concise ELL sugar; any registered Envoy message without Tier-1 sugar lifts via `protoreflect` into Tier-2 `typed` blocks; and any residual field, unregistered extension, or unknown wire field lifts deterministically into Tier-3 `raw {}`, `any`, `any_raw`, or `unknown_fields {}` escape hatches.

### 1.2 Core Responsibilities

1. **Multi-Format Lossless Ingestion (Stage 1)**: Accept all `schema.WireFormat` input variants (`auto`, `bootstrap-yaml`, `bootstrap-json`, `resource-yaml`, `resource-json`, `xds-snapshot-yaml`, `xds-snapshot-json`, `config-dump`) via `schema.DecodeWire` (passing `IncludeStatic` & `IncludeDynamic` in `schema.DecodeOptions`), as well as direct in-memory `[]*schema.XDSMessage` and `[]proto.Message` inputs, indexing all `schema.UnregisteredAnyOverlay` entries for $O(1)$ path lookup and completeness tracking.
2. **Envoy Admin `/config_dump` Post-Extraction Semantics (Stage 2)**: Delegate raw `*adminv3.ConfigDump` envelopes passed directly to `DecompileEnvelopes`/`DecompileProtos` to `schema.ExtractConfigDumpEnvelopes` (preserving Component 2 as the sole wire-level `/config_dump` extractor and deduplicator), and run post-extraction semantic checks across all extracted `/config_dump` envelopes — detecting redacted secrets (`W4005`), advising on missing EDS sections (`W4007`), and surfacing unmapped scoped-route/section advisories (`W4008`).
3. **Field-Accounted Proto → IR Lifting & Safe Idiom Recognition (Stage 3)**: Lift Envoy v3 protos into `*ir.IRDocument` using a mandatory per-message consumed-field tracker (`fieldTracker`) — including flattened inner submessages (`CommonTlsContext`, `TlsParameters`, `Endpoint`, `HeaderValue`, etc.) — enforcing strict safety guards for every Tier-1 sugar rule, supporting `--no-sugar` (`NoSugar: true`) top-level `typed` emission, formatting canonical durations and byte sizes (`PreserveByteUnits`), preserving proto3 wrapper zeros/falses and empty submessages, preserving `uint64 > 2^53` precision via `json.Decoder.UseNumber()`, and routing all unmodeled data to Tier-2 or Tier-3 constructs.
4. **Canonical CST Synthesis & Formatting (Stage 4)**: Synthesize a pure, deterministic `*syntax.File` CST via `internal/syntax` builders (including `syntax.NewInlineBlock` for `*syntax.InlineBlockExpr` `Any` values in maps, lists, and attributes) with canonical block/attribute ordering, sorted map keys, and preserved repeated-field order, and format it through `syntax.Format` so that $D(C(D(x))) =_{\text{text}} D(x)$ holds byte-for-byte.
5. **Telemetry & Diagnostics**: Populate `DecompileStats` (`Tier1Nodes`, `Tier2Nodes`, `Tier3Nodes`, `UnknownFields`) and emit structured `diag.Diagnostic` entries strictly within the `E4xxx` / `W4xxx` / `I4xxx` namespace.

### 1.3 Explicit Non-Goals

| Non-Goal | Delegated Component |
|---|---|
| YAML/JSON lexing, `yaml.v3` → JSON precision bridge, `protojson` `UnregisteredAnyOverlay` pre-pass, wire-level `/config_dump` extraction/deduplication/transient-state filtering (`schema.DecodeWire` & `schema.ExtractConfigDumpEnvelopes`), descriptor loading, and byte-size/filter-name schema tables | Component 2 ([`02-ir-schema-registry.md`](./02-ir-schema-registry.md)) — `internal/schema` |
| CST formatting layout engine (2-space indentation, blank-line spacing) and structural comment re-attachment (`MergeComments`) | Component 1 ([`01-syntax-parser-formatter.md`](./01-syntax-parser-formatter.md)) — `internal/syntax` |
| Forward compilation (`ELL → Envoy xDS`), cross-reference validation, and PGV/`protovalidate` execution | Component 3 ([`03-forward-compiler.md`](./03-forward-compiler.md)) — `internal/compiler` |
| CLI flag parsing, exit codes, HTTP `/config_dump` fetching, SotW ADS gRPC client, and `--merge-comments` workflow orchestration | Component 5 ([`05-cli-tooling-ux.md`](./05-cli-tooling-ux.md)) — `internal/cli`, `internal/envoyio` |
| Formal Protobuf Semantic Equivalence comparison (`equiv.CompareEnvelopes`) and round-trip conformance harness | Component 6 ([`06-verification-conformance.md`](./06-verification-conformance.md)) — `internal/equiv` |
| Synthesizing comments, inferring macros/templates, or recovering plaintext from Envoy-redacted `/config_dump` secrets | Explicitly out of scope for core ELL v1 (ADR-004, ADR-005) |

---

## 2. Architecture & Internal Design

### 2.1 Package & File Structure

`internal/decompiler` is organized into focused internal files with a strictly linear 4-stage pipeline:

```text
internal/decompiler/
├── decompiler.go       # Public API (Decompile, DecompileEnvelopes, DecompileProtos), pipeline orchestration
├── ingest.go           # Stage 1: Wire decoding via schema.DecodeWire, envelope validation, overlay index
├── configdump.go       # Stage 2: Raw ConfigDump delegation to schema.ExtractConfigDumpEnvelopes & post-extraction checks (W4005/W4007/W4008)
├── accounting.go       # Stage 3 core: fieldTracker (incl. flattened submessages), overlayTracker, protowire unknown_fields parser
├── lifter.go           # Stage 3 dispatcher: liftContext, Bootstrap/Resource dispatch, NoSugar mode, stats
├── tier1_common.go     # Stage 3 Tier-1 primitives: DataSource, Address, Duration, ByteSize, Wrappers, Headers, RetryOn
├── tier1_bootstrap.go  # Stage 3 Tier-1: Bootstrap (node, admin, dynamic_resources, layered_runtime, stats_sinks, overload)
├── tier1_listener.go   # Stage 3 Tier-1: Listener, ListenerFilter, FilterChain, FilterChainMatch, TcpProxy, NetworkFilter
├── tier1_hcm.go        # Stage 3 Tier-1: HttpConnectionManager, AccessLog, HttpFilters (router, cors, rbac, etc.)
├── tier1_route.go      # Stage 3 Tier-1: RouteConfiguration, VirtualHost, Route, RouteMatch, RouteAction, DirectResponse
├── tier1_cluster.go    # Stage 3 Tier-1: Cluster, CircuitBreakers, OutlierDetection, HealthCheck, Http2ProtocolOptions
├── tier1_endpoint.go   # Stage 3 Tier-1: ClusterLoadAssignment, LocalityLbEndpoints, LbEndpoint
├── tier1_tls.go        # Stage 3 Tier-1: DownstreamTlsContext, UpstreamTlsContext, Secret (SDS)
├── tier2_typed.go      # Stage 3 Tier-2/3: protoreflect generic message/field lifter, TypedStruct, Any/any_raw/Struct/Map
└── emit_cst.go         # Stage 4: IRDocument -> canonical *syntax.File CST synthesis -> syntax.Format
```

### 2.2 End-to-End Pipeline Data Flow

```text
  input []byte + DecompileOptions          []*schema.XDSMessage / []proto.Message
                 │                                            │
                 v                                            │
  ┌─────────────────────────────────────────┐                 │
  │ Stage 1: Wire Format Detection &        │                 │
  │          Lossless Ingestion (ingest.go) │                 │
  │  • Calls schema.DecodeWire(...) with    │                 │
  │    DecodeOptions{IncludeStatic/Dynamic} │                 │
  │  • Sole wire-level /config_dump         │                 │
  │    extraction & normalized projection   │                 │
  │  • Preserves UnregisteredAnyOverlays    │                 │
  └───────────────────┬─────────────────────┘                 │
                      │ []*schema.XDSMessage                  │
                      ├───────────────────────────────────────┘
                      v
  ┌───────────────────────────────────────────────────────────┐
  │ Stage 2: /config_dump Post-Extraction Checks              │
  │          (configdump.go — pass-through for non-ConfigDump)│
  │  • If raw *adminv3.ConfigDump passed directly to          │
  │    DecompileEnvelopes/Protos, delegates to                │
  │    schema.ExtractConfigDumpEnvelopes                      │
  │  • Scans extracted envelopes for redacted secrets (W4005) │
  │  • Advises missing EDS (W4007) & unmapped routes (W4008)  │
  └───────────────────┬───────────────────────────────────────┘
                      │ Normalized []*schema.XDSMessage
                      v
  ┌───────────────────────────────────────────────────────────┐
  │ Stage 3: Field-Accounted Proto -> IR Lifting              │
  │          (lifter.go, accounting.go, tier1_*.go, tier2_*)  │
  │  • If NoSugar: top-level Tier-2 typed blocks for all msgs │
  │  • Else: Tier-1 safe idiom lifters + fieldTracker guards  │
  │    (incl. flattened inner-submessage non-overlapping raw) │
  │  • Residual fields -> Passthrough.RawFields (raw {})      │
  │  • Unregistered JSON Any (UseNumber) -> RawExtension(any) │
  │  • Unregistered binary Any -> RawExtension (any_raw)      │
  │  • ConsumeTag+ConsumeFieldValue -> UnknownFields          │
  │  • Post-check: assert 100% overlays consumed (else E4099) │
  └───────────────────┬───────────────────────────────────────┘
                      │ *ir.IRDocument + DecompileStats
                      v
  ┌───────────────────────────────────────────────────────────┐
  │ Stage 4: IR -> Canonical CST Synthesis & Formatting       │
  │          (emit_cst.go -> syntax.Format)                   │
  │  • Fixed canonical attribute & block ordering             │
  │  • Lexicographically sorted map/raw/typed keys            │
  │  • Repeated fields preserve exact slice order             │
  │  • NewInlineBlock for Any in maps, lists & Tier-2 attrs   │
  │  • Zero-span CST builders -> syntax.Format(cst)           │
  └───────────────────┬───────────────────────────────────────┘
                      v
        *DecompileResult{Source, CST, IR, DetectedFormat, Stats}
```

---

### 2.3 Stage 1: Wire Format Detection & Lossless Ingestion

Stage 1 (`ingest.go`) converts raw serialized bytes into validated `*schema.XDSMessage` envelopes without losing unregistered `Any` payloads, numeric precision, or wire-level unknown fields.

1. **Option & Context Validation**:
   - Check `ctx.Err()` before work begins (and between top-level envelopes in Stages 2–4); if canceled, abort with `E4002`.
   - Require `opts.Registry != nil`; if `nil`, initialize a default bundled `schema.NewRegistry(schema.RegistryOptions{})` (or return `E4001` if initialization fails).
   - Validate `opts.Format` is one of the 8 legal `schema.WireFormat` values (`auto`, `bootstrap-yaml`, `bootstrap-json`, `resource-yaml`, `resource-json`, `xds-snapshot-yaml`, `xds-snapshot-json`, `config-dump`); otherwise return `E4003`.
2. **Delegation to `schema.DecodeWire` (Sole Wire-Level Extractor)**:
   - Invoke `schema.DecodeWire(input, opts.Format, reg, schema.DecodeOptions{IncludeStatic: opts.IncludeStatic, IncludeDynamic: opts.IncludeDynamic})`.
   - `schema.DecodeWire` is the **sole wire-level decoder and `/config_dump` extractor** (`SPEC.md` ADR-003, §4.3, §4.5). It owns:
     - `yaml.v3` AST → JSON AST bridging (preserving `int64`/`uint64` lexical precision, resolving YAML anchors/aliases, splitting multi-document `---` YAML streams, disabling implicit timestamp coercion, rejecting non-string YAML map keys).
     - `FormatAuto` structural sniffing (detecting `configs` array with `envoy.admin.v3.*ConfigDump` `@type` → `config-dump`; top-level `listeners`/`routes`/`clusters`/`endpoints`/`secrets` collection keys → `xds-snapshot-*`; top-level `static_resources`/`dynamic_resources`/`node`/`admin` → `bootstrap-*`; single/multi-doc `@type`-annotated Envoy resource → `resource-*`).
     - Descriptor-guided extraction of unregistered `@type` JSON objects into `XDSMessage.UnregisteredAnys` (never recursing blindly into `google.protobuf.Struct` / `TypedStruct.value`), normalizing `ProtoPath` to descriptor `snake_case` relative to each envelope root while leaving placeholder `anypb.Any{TypeUrl, Value: nil}` on `Message`.
     - For `FormatConfigDump`: sole wire-level extraction via `schema.ExtractConfigDumpEnvelopes` — applying `IncludeStatic`/`IncludeDynamic`, deduplicating static resources (named entries with `BootstrapConfigDump.bootstrap.static_resources` authoritative, unnamed entries by content hash, and inline `static_route_configs`/`static_endpoint_configs` via `seenInlineStatic`, emitting `W2004`), skipping transient warming/draining resources (`I2002`), rebasing `UnregisteredAnyOverlay.ProtoPath` relative to each extracted envelope root, and returning the **canonical normalized projection**: `[Bootstrap (with static_resources.{listeners,clusters,secrets} cleared; retaining all other Bootstrap fields/passthrough), ...all included static + dynamic resources sorted deterministically by (ResourceKind priority, Name)]`.
   - Any `SeverityError` diagnostics from `schema.DecodeWire` abort Stage 1 cleanly; non-fatal Component 2 diagnostics (`W2004`, `I2002`, etc.) are forwarded verbatim without duplication. If `schema.DecodeWire` signals an unclassifiable input under `FormatAuto`, Stage 1 surfaces `E4004` with a hint suggesting `--from <format>`.
3. **Envelope Validation & Overlay Indexing**:
   - For both `Decompile` (after `DecodeWire`) and direct `DecompileEnvelopes` / `DecompileProtos` calls, Stage 1 validates that every `*schema.XDSMessage` has a non-nil `Message` (else `E4007`) and builds an `overlayIndex` per envelope:
     ```go
     type overlayIndex struct {
         byPath   map[string]schema.UnregisteredAnyOverlay
         consumed map[string]bool
     }
     ```
   - `overlayIndex` gives $O(1)$ lookup during Stage 3 and enables an end-of-envelope invariant check: if any `UnregisteredAnyOverlay` was not consumed by Stage 3, the decompiler emits `E4099` (fail-closed internal invariant check) rather than silently dropping extension data. When Stage 3 decodes `overlay.RawJSON` into `ir.RawExtension.JSONFields`, it uses `dec := json.NewDecoder(bytes.NewReader(overlay.RawJSON)); dec.UseNumber()` so `int64` and `uint64 > 2^53` integers never lose lexical precision to `float64`.

---

### 2.4 Stage 2: `/config_dump` Post-Extraction Semantics & Raw-Envelope Delegation

Stage 2 (`configdump.go`) enforces **single-owner `/config_dump` wire extraction** (`SPEC.md` ADR-003, §4.5): Component 4 NEVER duplicates wire parsing, static-resource deduplication, warming/draining filtering, or overlay path rebasing already performed by `schema.DecodeWire`.

#### 2.4.1 Two Entry Paths (Zero Double-Unpacking)

1. **Path A — Serialized Input via `Decompile(..., FormatConfigDump / FormatAuto)`**:
   - Stage 1's call to `schema.DecodeWire` has *already* unpacked `envoy.admin.v3.ConfigDump` via `schema.ExtractConfigDumpEnvelopes` into the canonical normalized projection:
     ```text
     [Bootstrap (static_resources.{listeners,clusters,secrets} cleared),
      ...all included static + dynamic resources sorted by (ResourceKind priority, Name)]
     ```
   - Component 2 has already handled authoritative static deduplication (named, unnamed content hash, and `seenInlineStatic` → `W2004`), skipped transient warming/draining states (`I2002`), and rebased every `UnregisteredAnyOverlay.ProtoPath` relative to its extracted resource envelope.
   - Stage 2 does **not** re-unpack or re-deduplicate; it proceeds directly to the post-extraction semantic checks in §2.4.2.
2. **Path B — Direct In-Memory `*adminv3.ConfigDump` via `DecompileEnvelopes` / `DecompileProtos`**:
   - ONLY when a programmatic caller passes a raw `*adminv3.ConfigDump` envelope directly to `DecompileEnvelopes` or `DecompileProtos` (bypassing `schema.DecodeWire`), Stage 2 delegates wire extraction directly to Component 2:
     ```go
     extracted, extDiags := schema.ExtractConfigDumpEnvelopes(
         cd,
         env.UnregisteredAnys,
         reg,
         schema.DecodeOptions{
             IncludeStatic:  opts.IncludeStatic,
             IncludeDynamic: opts.IncludeDynamic,
         },
     )
     ```
   - `extDiags` (including Component 2's `W2004` / `I2002` and any fatal `E2xxx`) are forwarded directly, guaranteeing identical normalized projection and diagnostics whether `/config_dump` enters as raw JSON bytes or an in-memory `*adminv3.ConfigDump`.
3. **Pass-Through for Non-`ConfigDump` Inputs**:
   - For all non-`config-dump` envelopes (`bootstrap-*`, `resource-*`, `xds-snapshot-*`, ADS snapshots), Stage 2 is a zero-cost pass-through preserving input envelope order verbatim.

#### 2.4.2 Post-Extraction Semantic Checks (Owned by Component 4)

On all envelopes extracted from `/config_dump` (whether via Path A or Path B), Stage 2 runs three semantic advisory passes:

1. **Redacted Secret Detection (`W4005`)**:
   - Envoy replaces sensitive secret material in `/config_dump` responses with the literal sentinel `"[redacted]"` (in `inline_string`, `inline_bytes`, or `password` `DataSource` fields across extracted `Secret` resources and inline TLS contexts on `Listener`/`Cluster` resources).
   - Stage 2 scans extracted `Secret` and TLS `DataSource` fields for the `"[redacted]"` sentinel and emits `W4005` (`SeverityWarning`) with the exact `ProtoPath` (e.g., `tls_certificate.private_key.inline_bytes`) and an actionable hint explaining that the value is a non-deployable placeholder from Envoy Admin. The placeholder value itself is preserved verbatim in ELL so the config-payload projection remains faithful.
2. **EDS Completeness Advisory (`W4007`)**:
   - If the extracted resource set includes one or more `EDS` clusters (`Cluster.Type == EDS`) and contains zero `ClusterLoadAssignment` (`endpoints`) envelopes, Stage 2 emits `W4007` advising the user to fetch `/config_dump?include_eds`.
3. **Unmapped Scoped Routes / Non-Tier-1 Section Advisory (`W4008` / `I4004`) & Admin Metadata Projection (`I4003`)**:
   - Non-Tier-1 extracted resources (such as `envoy.config.route.v3.ScopedRouteConfiguration` from `ScopedRoutesConfigDump`) are lifted cleanly as top-level Tier-2 `typed` blocks with `I4004`, while unrecognized/unmapped scoped-route or admin section payloads emit `W4008`.
   - Stage 2 emits `I4003` noting that `/config_dump` admin envelope metadata (`last_updated`, `version_info`, `client_status`) was projected out of the declarative ELL representation.
   - *(Note: Component 4 intentionally does not define duplicate dedup or warming/draining info codes; those remain exclusively under Component 2's `W2004` and `I2002` to avoid duplicate diagnostics.)*

#### 2.4.3 Normalized Projection & Round-Trip Alignment

Because `schema.DecodeWire(..., FormatConfigDump, ...)` clears `Bootstrap.static_resources.{listeners,clusters,secrets}` and places every included static and dynamic resource into the top-level envelope slice sorted deterministically by `(ResourceKind priority, Name)`:
- Stage 3 lifts `Bootstrap` (retaining `node`, `admin`, `dynamic_resources`, `layered_runtime`, `stats_sinks`, `overload_manager`, and any `Passthrough`) into `IRDocument.Bootstrap` and lifts each subsequent envelope into `IRDocument.Resources` in that exact normalized order.
- Compiling the resulting ELL with `FormatResourceYAML` produces the exact same normalized envelope sequence (`SPEC.md` ADR-003 & ADR-004), ensuring $C(D(x), \text{FormatResourceYAML}) \equiv_{\text{xDS}} \text{DecodeWire}(x, \text{FormatConfigDump})$ for both static-only and mixed static+dynamic dumps, and $D(C(D(x), \text{FormatResourceYAML})) =_{\text{text}} D(x)$.

---

### 2.5 Stage 3: Proto → IR Lifting & Safe Idiom Recognition

#### 2.5.1 The Lossless Field-Accounting ("Consumed Field Set") Discipline

To guarantee **Invariant 1** ($C(D(x)) \equiv_{\text{xDS}} x$) with **zero silent field drops**, every Tier-1 message lifter in `internal/decompiler` MUST operate through a mandatory `fieldTracker`:

```go
type fieldTracker struct {
    msg      protoreflect.Message
    consumed map[protoreflect.FieldNumber]bool
}

func newFieldTracker(m proto.Message) *fieldTracker {
    return &fieldTracker{
        msg:      m.ProtoReflect(),
        consumed: make(map[protoreflect.FieldNumber]bool, 16),
    }
}

func (ft *fieldTracker) mark(num protoreflect.FieldNumber) {
    ft.consumed[num] = true
}

// finalize accounts for EVERY populated protobuf field not consumed by Tier-1 sugar,
// lifting residuals into pt.RawFields (sorted by proto snake_case name) and parsing
// wire-level unknown fields into pt.UnknownFields.
func (ft *fieldTracker) finalize(lctx *liftContext, pt *ir.Passthrough) {
    // 1. Collect all unconsumed populated fields.
    var residual []protoreflect.FieldDescriptor
    ft.msg.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
        if !ft.consumed[fd.Number()] {
            residual = append(residual, fd)
        }
        return true
    })
    sort.Slice(residual, func(i, j int) bool {
        return string(residual[i].Name()) < string(residual[j].Name())
    })
    for _, fd := range residual {
        val := ft.msg.Get(fd)
        irVal := lctx.liftFieldValue(fd, val, /*inRawBlock=*/ true)
        pt.RawFields = append(pt.RawFields, ir.FieldEntry{
            Name:  string(fd.Name()),
            Value: irVal,
        })
    }
    if len(residual) > 0 {
        lctx.stats.Tier3Nodes++
    }

    // 2. Preserve wire-level unknown protobuf fields in exact wire order.
    if raw := ft.msg.GetUnknown(); len(raw) > 0 {
        ufs, err := parseUnknownFields(raw)
        if err != nil {
            lctx.addError("E4009", "corrupt protobuf unknown field wire bytes", err.Error())
            return
        }
        pt.UnknownFields = append(pt.UnknownFields, ufs...)
        lctx.stats.UnknownFields += len(ufs)
        lctx.addWarning("W4006", "preserved raw protobuf unknown fields via unknown_fields {}",
            "pass an updated --descriptor-set if this config targets a newer Envoy version")
    }
}
```

**Why silent drops are structurally impossible under `fieldTracker`:**
1. Every IR node (`BootstrapNode`, `ResourceNode`, `TypedMessage`, and every nested Tier-1 `*Spec` struct in Component 2) embeds `ir.Passthrough`.
2. A Tier-1 lifter only calls `ft.mark(fd.Number())` after it has verified all safety guards for that field and populated the lossless Tier-1 IR representation.
3. If Envoy adds a brand-new field in a future `go-control-plane` release, or an operator uses an obscure Envoy v3 option (e.g., `Cluster.dns_lookup_family`, `HttpConnectionManager.xff_num_trusted_hops`, `Listener.enable_reuse_port`), `ft.consumed[fd.Number()]` is `false`, so `ft.finalize` automatically emits it into that block's `raw { ... }` with its canonical proto `snake_case` name.
4. **Flattened Multi-Message Tier-1 Inner-Submessage Accounting**: Several Tier-1 blocks flatten multiple nested Envoy protobuf messages into a single ELL block (e.g., `tls {}` flattens `DownstreamTlsContext`/`UpstreamTlsContext` + `CommonTlsContext` + `TlsParameters` + `CertificateValidationContext`; `endpoint "<addr>" {}` flattens `LbEndpoint` + `Endpoint`; `header "<k>" {}` flattens `HeaderValueOption` + `HeaderValue`). Each flattened inner submessage is wrapped in its own `fieldTracker`:
   - If an inner submessage contains unmodeled non-overlapping fields (e.g., `CommonTlsContext.tls_params.cipher_suites` or `Endpoint.hostname`), `ft.finalize` synthesizes a nested non-overlapping `raw {}` entry on the enclosing Tier-1 block (e.g., `raw { common_tls_context = { tls_params = { cipher_suites = ["..."] } } }` inside `tls {}`), matching Component 3's recursive non-overlapping submessage merge rule (`SPEC.md` ADR-003).
   - If an inner submessage contains an unmodeled field, repeated element, map key, or `oneof` branch that would collide with a Tier-1-populated field on that inner submessage (which would trigger `E3008` during forward compilation), the Tier-1 lifter aborts sugar for the enclosing construct and falls back cleanly to Tier-2 (`transport_socket "<name>" { typed "..." { ... } }`, `network_filter "<name>" { typed "..." { ... } }`, or ordered `header "<k>" { ... }` blocks).
5. **Exact `ir.UnknownField.Data` Wire Framing (`SPEC.md` §4.3)**: `parseUnknownFields(raw []byte)` decodes `msg.GetUnknown()` sequentially via `protowire.ConsumeTag` followed by `protowire.ConsumeFieldValue` — never stripping length prefixes or group delimiters:
   ```go
   func parseUnknownFields(raw []byte) ([]ir.UnknownField, error) {
       var out []ir.UnknownField
       for len(raw) > 0 {
           num, typ, tagLen := protowire.ConsumeTag(raw)
           if tagLen < 0 {
               return nil, protowire.ParseError(tagLen)
           }
           valStart := raw[tagLen:]
           valLen := protowire.ConsumeFieldValue(num, typ, valStart)
           if valLen < 0 {
               return nil, protowire.ParseError(valLen)
           }
           out = append(out, ir.UnknownField{
               Number:   int32(num),
               WireType: int32(typ),
               Data:     append([]byte(nil), valStart[:valLen]...),
           })
           raw = valStart[valLen:]
       }
       return out, nil
   }
   ```
   `UnknownField.Data` therefore stores the exact raw wire-value bytes immediately after the tag across all 5 protobuf wire types (`Varint` = 0, `Fixed64` = 1, length-prefixed `Bytes` = 2 **including** its varint length prefix, `StartGroup..EndGroup` = 3 including the closing `EndGroup` tag, and `Fixed32` = 5), matching Component 2 (`ir.UnknownField`) and Component 3 (`protowire.AppendTag` + raw `Data` append) bit-for-bit.

#### 2.5.2 `--no-sugar` (`NoSugar: true`) Mode

When `opts.NoSugar` is `true`, Stage 3 emits `I4005` and bypasses all Tier-1 lifters:
- Every top-level message (including `Bootstrap`, `Listener`, `RouteConfiguration`, `Cluster`, `ClusterLoadAssignment`, `Secret`) is lifted directly by `tier2_typed.go` into `ir.ResourceNode{Kind: ir.KindTypedResource, Spec: *ir.TypedMessage}`.
- The emitted ELL consists of top-level `typed "<full_proto_name>" { ... }` blocks (with `envoy_api = "v3"`). Nested `google.protobuf.Any` values inside singular attributes, `repeated Any` lists, and `map<K, Any>` maps (such as `typed_per_filter_config`) emit `*syntax.InlineBlockExpr` via `syntax.NewInlineBlock` (`typed "..." {}`, `any "..." {}`, `any_raw "..." {}`) so `--no-sugar` output is 100% valid Proposal 01 LL(1) ELL.
- Because Component 3 routes top-level `typed` blocks by their resolved Envoy v3 protobuf type identically to their Tier-1 equivalents (`SPEC.md` ADR-004), `C(D(x, NoSugar: true)) ≡ x` and `D(C(D(x, NoSugar: true)), NoSugar: true) == D(x, NoSugar: true)` hold across `bootstrap-*`, `xds-snapshot-*`, and `resource-*` formats.
- Duration canonicalization, `PreserveByteUnits`, `UnregisteredAnyOverlay` (`any` decoded with `json.Decoder.UseNumber()`), binary `any_raw`, `TypedStruct`, and `unknown_fields {}` remain fully active in `NoSugar` mode.

#### 2.5.3 Tier-1 Lifting Rules & Safety Guards

Every Tier-1 idiom recognition rule has an explicit **Precondition / Safety Guard** and a **Lossless Fallback** when the guard fails:

| Construct / Proto Type | Tier-1 Sugar Emitted | Mandatory Safety Guard (ALL must hold) | Lossless Fallback When Guard Fails |
|---|---|---|---|
| **Bootstrap `static_resources`** | Static `listeners`, `clusters`, `secrets` lifted as top-level `listener`, `cluster`, `secret` blocks; remaining `Bootstrap` fields in `bootstrap { ... }` | `NoSugar == false`; `static_resources` has no unknown fields or unmodeled fields | Any unmodeled fields on `static_resources` are preserved in `bootstrap { raw { ... } }` (or `bootstrap` emits `unknown_fields`) |
| **Non-canonical filter / socket names** (`ListenerFilter`, `Filter`, `HttpFilter`, `AccessLog`, `TransportSocket`) | Omit `filter_name` / `name` when matching `reg.CanonicalFilterName(typeURL)` | `msg.Name == canonicalName` AND `typed_config != nil` matches expected Tier-1 `TypeURL` | Emit explicit `filter_name = "<orig>"` (filters/access logs) or `name = "<orig>"` (transport sockets) + `W4001`; if `typed_config == nil`, emit generic `filter "<name>" {}` (never Tier-1 empty-config sugar) |
| **Network filters in `filter_chain`** | `http_connection_manager { ... }`, `tcp_proxy { ... }` in declaration order | `typed_config` unpacks to `HttpConnectionManager` or `TcpProxy` | `network_filter "<name>" { typed "..." { ... } \| any "..." { ... } \| any_raw "..." { ... } }` in exact list position |
| **Transport sockets** (`Listener` / `Cluster`) | `tls { ... }` | `typed_config` unpacks to `DownstreamTlsContext` (listener) or `UpstreamTlsContext` (cluster) AND flattened inner submessages (`CommonTlsContext`, `TlsParameters`, `CertificateValidationContext`) have no colliding unmodeled fields | Non-overlapping inner fields emit nested `raw { common_tls_context = { ... } }`; colliding inner fields or non-TLS sockets fall back to `transport_socket "<name>" { typed "..." { ... } \| any "..." { ... } \| any_raw "..." { ... } }` |
| **Access logs** (`AccessLog`) | `access_log "file" { path = "..." }`, `access_log "stdout" {}`, `access_log "stderr" {}` | `typed_config` is `FileAccessLog`, `StdoutAccessLog`, or `StderrAccessLog` (`StdoutAccessLog` has no `path` field) | `access_log "<name>" { typed "..." { ... } \| any "..." { ... } \| any_raw "..." { ... } }` (with `filter` / `raw {}` if extra `AccessLog` fields exist) |
| **HTTP filters** (`HttpFilter`) | Tier-1 shorthands (`router`, `cors`, `rbac`, `ext_authz`, `jwt_authn`, `local_ratelimit`, `lua`, `compressor`, `fault`, `health_check`, `grpc_web`) | `typed_config` matches the Tier-1 `TypeURL` (and `config_discovery == nil`) | `filter "<name>" { typed "..." { ... } \| any "..." { ... } \| any_raw "..." { ... } }` (preserving `is_optional`/`disabled` via attributes or `raw {}`) |
| **`DataSource`** (TLS certs, trusted CA, `DirectResponseAction.body`, etc.) | `file("...")`, `inline("...")`, `inline_bytes("<b64>")`, `env("...")` | Exactly one `specifier` oneof set; `watched_directory == nil`; no unknown fields | Block form preserving all populated `DataSource` fields + `raw {}` / `unknown_fields {}` (never bare string shorthand for `DirectResponseAction.body`) |
| **`Address`** (`envoy.config.core.v3.Address`) | `"<ip>:<port>"` / `"[<ipv6>]:<port>"` or `"unix://<path>"` | For `SocketAddress`: `protocol == TCP` (0), numeric `port_value`, `resolver_name == ""`, `ipv4_compat == false`, `network_namespace_filepath == ""`, no unknown fields. For `Pipe`: `mode == 0`, no unknown fields | Block form: `address { ip = "..." port = ... protocol = UDP ipv4_compat = true }`, `address { pipe { path = "..." mode = 384 } }`, or `address { envoy_internal { server_listener_name = "..." } }` |
| **Header mutations** (`request_headers` / `response_headers`) | `add { "k" = "v" }` (`APPEND_IF_EXISTS_OR_ADD`) or `set { "k" = "v" }` (`OVERWRITE_IF_EXISTS_OR_ADD`); `remove = [...]` | Uniform `AppendAction` across the list (`APPEND_IF_EXISTS_OR_ADD` or `OVERWRITE_IF_EXISTS_OR_ADD`), all keys unique, no `keep_empty_value = true`, deprecated `append == nil`, `header.raw_value` empty, no unknown fields | Ordered `header "<key>" { value = "..." append_action = ... keep_empty_value = ... }` blocks preserving exact list order, duplicates, mixed actions, and all fields (with `W4002` if deprecated `append` is set) |
| **`retry_on`** (`RetryPolicy.retry_on`) | `retry_on = ["5xx", "reset"]` | `raw != ""`, every comma-split token `p` is non-empty with `strings.TrimSpace(p) == p`, and `strings.Join(parts, ",") == raw` | Raw string `retry_on = "<exact raw string>"` (e.g., `retry_on = "5xx, reset"`) |
| **Byte sizes** (Tier-1 & Tier-2 integer / int-wrapper fields) | `64KiB`, `1MiB`, `1GiB` | `opts.PreserveByteUnits == true` AND `reg.IsByteSizeField(fd) == true` AND `v > 0` AND `v % 1024 == 0` (largest exact power-of-2 unit among `GiB`, `MiB`, `KiB`) | Plain decimal integer (`0`, `1000`, `1500`, `65536` when `PreserveByteUnits == false`) |
| **Durations** (`google.protobuf.Duration`) | Canonical duration literal (`0s`, `2s`, `30s`, `5m`, `1h`, `250ms`, `500us`, `1.5s`, `-500ms`) | Always total across full `durationpb.Duration` range using `int64`/`uint64` arithmetic (zero `time.Duration` overflow) | Never fails for valid `Duration`; out-of-range nanos normalized or rejected with `E4005` |
| **Proto3 wrappers** (`BoolValue`, `UInt32Value`, `Int32Value`, `DoubleValue`, `StringValue`, etc.) | Unset (`nil`) → omitted; set (including `false`, `0`, `""`) → emitted explicitly (`use_remote_address = false`, `max_connections = 0`) | `msg.Has(fd)` on the parent message | N/A — exact 1-to-1 bijection |
| **Empty submessages** (e.g., `TlsInspector{}`, `Router{}`, `HttpHealthCheck{}`) | Empty block `{}` (e.g., `listener_filter "tls_inspector" {}`, `router {}`, `http {}`) | `msg.Has(fd)` is `true` even when child has 0 populated fields | Omitted only when `msg.Has(fd) == false` |
| **Proto3 scalars & `oneof`s** | Non-optional zero scalars omitted; active `oneof` branch & `proto3 optional` fields always emitted even when zero (e.g., `exact = ""`) | `fd.HasPresence()` check via `protoreflect` | Exact presence preserved |
| **Enums** | Tier-1 & Tier-2: bare identifier (`LEAST_REQUEST`, `STRICT_DNS`, `TLSv1_2`); Tier-3 `raw {}`: quoted proto enum string (`"V4_ONLY"`) | Known enum number in `fd.Enum().Values().ByNumber(n)` | Unknown numeric enum value emits `enum(<n>)` in all tiers |
| **`google.protobuf.Any` & `TypedStruct`** | Registered `TypedStruct` (`xds.type.v3.TypedStruct` / `udpa.type.v1.TypedStruct`) → Tier-2 `typed`; registered extension → Tier-1 or Tier-2 `typed` | `reg.FindMessageByURL(any.TypeUrl)` succeeds | If `overlayIndex` matches `protoPath` → Tier-3 `any "<url>" { ... }` (`W4003`, decoded with `json.Decoder.UseNumber()`); else binary `any_raw "<url>" { value_base64 = "..." }` (`W4004`). Inside maps, lists, and singular attributes, emitted as `*syntax.InlineBlockExpr` via `syntax.NewInlineBlock` |

#### 2.5.4 Canonical Duration Algorithm (Overflow-Free)

To guarantee Invariant 2 across the entire `google.protobuf.Duration` range ($\pm 315{,}576{,}000{,}000\text{s}$, far beyond Go's `time.Duration` $\pm 292\text{yr}$ limit), `tier1_common.go` formats directly from `(d.Seconds, d.Nanos)`:

```go
func formatCanonicalDuration(sec int64, nanos int32) string {
    if sec == 0 && nanos == 0 {
        return "0s"
    }
    neg := sec < 0 || nanos < 0
    var absSec uint64
    if sec < 0 {
        absSec = uint64(-(sec + 1)) + 1 // safe even for math.MinInt64
    } else {
        absSec = uint64(sec)
    }
    var absNanos uint32
    if nanos < 0 {
        absNanos = uint32(-int64(nanos))
    } else {
        absNanos = uint32(nanos)
    }

    var body string
    switch {
    case absNanos == 0:
        switch {
        case absSec%3600 == 0:
            body = fmt.Sprintf("%dh", absSec/3600)
        case absSec%60 == 0:
            body = fmt.Sprintf("%dm", absSec/60)
        default:
            body = fmt.Sprintf("%ds", absSec)
        }
    case absSec == 0:
        switch {
        case absNanos%1_000_000 == 0:
            body = fmt.Sprintf("%dms", absNanos/1_000_000)
        case absNanos%1_000 == 0:
            body = fmt.Sprintf("%dus", absNanos/1_000)
        default:
            body = fmt.Sprintf("%dns", absNanos)
        }
    default:
        frac := strings.TrimRight(fmt.Sprintf("%09d", absNanos), "0")
        body = fmt.Sprintf("%d.%ss", absSec, frac)
    }
    if neg {
        return "-" + body
    }
    return body
}
```

#### 2.5.5 Tier-2 Generic `protoreflect` Lifting (`tier2_typed.go`)

For any registered protobuf message without Tier-1 sugar (or all messages under `NoSugar: true`), `tier2_typed.go` lifts via `protoreflect.Message`:

1. **Special Well-Known Types (intercepted before generic field iteration)**:
   - `google.protobuf.Duration` → `ir.DurationValue` via `formatCanonicalDuration`.
   - `google.protobuf.Timestamp` → RFC 3339 string literal (`protojson` canonical form).
   - Wrapper types (`BoolValue`, `Int32Value`, `Int64Value`, `UInt32Value`, `UInt64Value`, `FloatValue`, `DoubleValue`, `StringValue`, `BytesValue`) → unwrapped scalar (with `PreserveByteUnits` applied on integer wrappers when `reg.IsByteSizeField(parentFD)` is `true`, and standard base64 string for `BytesValue`).
   - `google.protobuf.Struct` / `Value` / `ListValue` → ELL object `{ ... }` (sorted keys) / scalar or `null` / list `[...]`.
   - `google.protobuf.Any` → dispatches through the 3-way `Any` rule (overlay `any` parsed with `json.Decoder.UseNumber()` → registered `typed` including `TypedStruct` verbatim → unregistered binary `any_raw`). When appearing as a singular attribute value, a `repeated Any` list element, or a `map<K, Any>` value (e.g., `typed_per_filter_config`), it lifts into a typed/raw IR value emitted as `*syntax.InlineBlockExpr` in Stage 4.
   - `xds.type.v3.TypedStruct` and `udpa.type.v1.TypedStruct` → explicitly lifted as Tier-2 `typed "xds.type.v3.TypedStruct" { type_url = "..." value = { ... } }` (never conflated with Tier-3 `any`).
2. **Fields**:
   - Collect all populated fields via `msg.Range(...)` and sort lexicographically by proto `snake_case` field name (`string(fd.Name())`).
   - **Map fields (`fd.IsMap()`)**: Stringify every key `K` (including integer keys like `"404"` and booleans `"true"`/`"false"`), sort entries lexicographically by string key, and lift each value `V` (with `google.protobuf.Any` values emitted as `*syntax.InlineBlockExpr` inside `ObjectExpr`).
   - **Repeated fields (`fd.IsList()`)**: Strictly preserve index order `0 .. list.Len()-1` (with `repeated google.protobuf.Any` elements emitted as `*syntax.InlineBlockExpr` inside `ListExpr`).
   - **Message fields**: Recursively lift (preserving empty messages as `{}`).
   - **Unknown wire fields**: Preserve `msg.GetUnknown()` via `parseUnknownFields` (`protowire.ConsumeTag` + `protowire.ConsumeFieldValue`) in `TypedMessage.Passthrough.UnknownFields`.

---

### 2.6 Stage 4: IR → Canonical CST Synthesis & Formatting

Stage 4 (`emit_cst.go`) transforms `*ir.IRDocument` into a synthesized `*syntax.File` CST using Component 1's zero-span CST builder helpers (`syntax.NewFile`, `syntax.NewBlock`, `syntax.NewAttribute`, `syntax.NewCall`, `syntax.NewList`, `syntax.NewObject`, `syntax.NewInlineBlock`, etc.) and pipes the result into `syntax.Format(cst)`.

#### Canonical Ordering & Inline-Block Expression Laws (Enforcing Invariant 2 & Invariant 3)

1. **Top-Level File Order**:
   - Attribute `envoy_api = "v3"` (always emitted first when `IRDocument.APIVersion != ""`).
   - `bootstrap { ... }` block (if `IRDocument.Bootstrap != nil` and non-empty).
   - Top-level resource blocks (`listener`, `route_config`, `cluster`, `endpoints`, `secret`, `typed`) in exact `IRDocument.Resources` order.
2. **Tier-1 Block Internal Order**:
   - Fixed, schema-defined canonical attribute order followed by canonical sub-block order (e.g., on `cluster`: `type`, `connect_timeout`, `lb_policy`, `per_connection_buffer_limit` → `circuit_breakers`, `outlier_detection`, `health_check`, `tls` / `transport_socket`, `endpoints` / `eds`, `http2` → `raw {}` → `unknown_fields {}`).
   - Within repeated Tier-1 sub-blocks (`listener_filter`, `filter_chain`, `http_filters`, `virtual_host`, `route`, `locality`, `endpoint`, ordered `header` mutations), exact slice order is preserved.
   - Inside `add { ... }` / `set { ... }` header blocks, attribute order matches the original `request_headers_to_add` / `response_headers_to_add` list order.
3. **Inline Block Expressions (`*syntax.InlineBlockExpr`) for `Any` in Maps, Lists & Tier-2 Attributes (`SPEC.md` §4.2)**:
   - Whenever an `ir.TypedMessage` or `ir.RawExtension` (`any` / `any_raw`) appears in an `<expr>` position — specifically inside `ObjectExpr` (`map<K, Any>` such as `typed_per_filter_config`), `ListExpr` (`repeated Any`), or a singular `Any` attribute inside Tier-2 `typed` / `raw {}` / `--no-sugar` — `emit_cst.go` constructs a `*syntax.InlineBlockExpr` via `syntax.NewInlineBlock(kind, labels, items)`:
     ```ell
     typed_per_filter_config = {
       "envoy.filters.http.buffer" = typed "envoy.extensions.filters.http.buffer.v3.BufferPerRoute" {
         disabled = true
       }
       "acme.filters.http.audit" = any "type.googleapis.com/acme.filters.http.audit.v1.AuditPerRoute" {
         override = true
       }
     }
     typed_config = any_raw "type.googleapis.com/acme.custom.v1.BinaryExt" {
       value_base64 = "CgR0ZXN0"
     }
     ```
   - This guarantees every Tier-2, `raw {}`, and `--no-sugar` output strictly conforms to Proposal 01's LL(1) grammar.
4. **Tier-2 (`typed`), Tier-3 (`raw`, `any`), and Map/Object Key Order**:
   - All fields in `typed { ... }`, `raw { ... }`, and `any { ... }`, and all keys in ELL object/map literals `{ ... }`, are emitted in **lexicographical (UTF-8 byte) order** of their key/field name.
   - Keys that are not valid bare ELL identifiers (e.g., `"x-gateway"`, `"envoy.lb"`, `"404"`, `"a.b/c"`) are emitted as quoted `String` tokens; valid identifiers in object/attribute positions use bare `Ident` tokens unless inside header blocks (`"x-gateway"`) or string-keyed maps where quoting is required.
5. **Tier-3 `unknown_fields {}` Order**:
   - Emitted last inside its enclosing block; each `field { number = <int> wire_type = <int> data_base64 = "<std-b64>" }` sub-block preserves exact original protobuf wire order (and inside an `<expr>` context, uses `syntax.NewInlineBlock("unknown_fields", ...)`).
6. **Canonical Formatting**:
   - `source := syntax.Format(cst)` produces 2-space indentation, canonical blank lines between sibling top-level blocks and sections, no trailing whitespace, and a single trailing `\n`.

---

## 3. Public Interfaces & Data Contracts

### 3.1 Exported Go API (`internal/decompiler`)

The exported API strictly conforms to `SPEC.md` §4.5:

```go
package decompiler

import (
    "context"

    "github.com/envoy-little-lang/ell/internal/diag"
    "github.com/envoy-little-lang/ell/internal/ir"
    "github.com/envoy-little-lang/ell/internal/schema"
    "github.com/envoy-little-lang/ell/internal/syntax"
    "google.golang.org/protobuf/proto"
)

type DecompileOptions struct {
    Registry          *schema.SchemaRegistry
    Format            schema.WireFormat // Accepts all WireFormat values including FormatAuto & FormatConfigDump
    NoSugar           bool              // Emit Tier-2 typed blocks instead of Tier-1 sugar (debugging/inspection)
    IncludeDynamic    bool              // For FormatConfigDump: include dynamic_active_* resources (default: true via DefaultDecompileOptions())
    IncludeStatic     bool              // For FormatConfigDump: include static_* resources (default: true via DefaultDecompileOptions())
    PreserveByteUnits bool              // Format exact KiB/MiB/GiB on byte-size fields (default: true via DefaultDecompileOptions())
}

// DefaultDecompileOptions returns canonical defaults (FormatAuto, IncludeStatic: true,
// IncludeDynamic: true, PreserveByteUnits: true).
func DefaultDecompileOptions() DecompileOptions

type DecompileStats struct {
    Tier1Nodes    int
    Tier2Nodes    int
    Tier3Nodes    int
    UnknownFields int
}

type DecompileResult struct {
    Source         []byte // Canonically formatted ELL source
    CST            *syntax.File
    IR             *ir.IRDocument
    DetectedFormat schema.WireFormat
    Stats          DecompileStats
}

func Decompile(ctx context.Context, input []byte, opts DecompileOptions) (*DecompileResult, []diag.Diagnostic)
func DecompileEnvelopes(ctx context.Context, msgs []*schema.XDSMessage, opts DecompileOptions) (*DecompileResult, []diag.Diagnostic)
func DecompileProtos(ctx context.Context, msgs []proto.Message, opts DecompileOptions) (*DecompileResult, []diag.Diagnostic) // Convenience wrapper around DecompileEnvelopes
```

#### Behavioral Contracts & `DecompileStats` Accounting

- **Zero-Value Options Contract (`DefaultDecompileOptions`)**: Because Go `bool` fields default to `false`, passing an uninitialized `DecompileOptions{}` explicitly sets `IncludeStatic: false`, `IncludeDynamic: false`, and `PreserveByteUnits: false` (which will filter out all `/config_dump` resources with `E4010` and emit plain byte integers). Programmatic callers SHOULD initialize options via `DefaultDecompileOptions()` (returning `Format: schema.FormatAuto, IncludeStatic: true, IncludeDynamic: true, PreserveByteUnits: true`) and override individual fields as needed; an empty `Format == ""` is always normalized to `schema.FormatAuto`.
- **`Decompile`**: Delegates all wire decoding and `FormatConfigDump` extraction solely to `schema.DecodeWire` with `schema.DecodeOptions{IncludeStatic: opts.IncludeStatic, IncludeDynamic: opts.IncludeDynamic}`, runs post-extraction semantic checks, lifts to IR, synthesizes CST, and formats `Source`. On any `SeverityError` diagnostic, returns `nil, diags`.
- **`DecompileEnvelopes`**: Entry point for already-decoded `*schema.XDSMessage` envelopes (e.g., from `ell inspect --xds-server` ADS snapshots or Component 6 round-trip harnesses). If any envelope carries a raw `*adminv3.ConfigDump`, Stage 2 delegates wire extraction to `schema.ExtractConfigDumpEnvelopes` before running post-extraction checks, Stage 3, and Stage 4. Sets `DetectedFormat` to `schema.FormatConfigDump` if `ConfigDump` envelopes were unpacked, `schema.FormatBootstrapYAML` if a `Bootstrap` message was provided, or `schema.FormatResourceYAML` otherwise.
- **`DecompileProtos`**: Wraps each `m` in `&schema.XDSMessage{Message: m}` (with empty `UnregisteredAnys`) and delegates directly to `DecompileEnvelopes`.
- **`DecompileStats` Counting Semantics**:
  - `Tier1Nodes`: Number of lifted Tier-1 IR nodes (`BootstrapNode`, `ListenerSpec`, `ListenerFilter` sugar, `FilterChainSpec`, `TlsContextSpec`, `HttpConnectionManagerSpec`, `AccessLog` sugar, `RouteConfigSpec`, `VirtualHostSpec`, `RouteSpec`, `HttpFilter` sugar, `ClusterSpec`, `CircuitBreakersSpec`, `HealthCheckSpec`, `EndpointsSpec`, `LocalityEndpointsSpec`, `EndpointSpec`, `SecretSpec`, `TcpProxySpec`).
  - `Tier2Nodes`: Number of lifted `ir.TypedMessage` nodes (`typed "..." { ... }`, including `TypedStruct` and `--no-sugar` top-level `typed` blocks).
  - `Tier3Nodes`: Count of emitted Tier-3 escape-hatch blocks (`raw { ... }` blocks with $\ge 1$ field + `any "..." { ... }` blocks + `any_raw "..." { ... }` blocks).
  - `UnknownFields`: Total number of `ir.UnknownField` wire entries preserved across all `unknown_fields { ... }` blocks.

### 3.2 Diagnostic Code Catalog (`E4xxx` / `W4xxx` / `I4xxx`)

All diagnostics emitted by `internal/decompiler` belong strictly to the Component 4 range (`4000`–`4999`). Wire-level `/config_dump` static deduplication (`W2004`) and warming/draining transient skips (`I2002`) are owned exclusively by Component 2 (`schema.DecodeWire` / `schema.ExtractConfigDumpEnvelopes`) and forwarded verbatim without duplicate `I4xxx` codes (`I4001` and `I4002` are intentionally unassigned/retired).

| Code | Severity | Condition | ProtoPath / Hint Behavior |
|---|---|---|---|
| `E4001` | Error | Default `SchemaRegistry` initialization failed when `opts.Registry == nil` | Underlying registry error |
| `E4002` | Error | `ctx.Done()` canceled during decompilation | Stage where cancellation occurred |
| `E4003` | Error | Unknown or unsupported `opts.Format` value | Hint listing valid `schema.WireFormat` values |
| `E4004` | Error | `FormatAuto` could not unambiguously classify input wire format | Hint: specify `--from <bootstrap-yaml\|resource-yaml\|xds-snapshot-yaml\|config-dump\|...>` |
| `E4005` | Error | Wire decode or proto unmarshal failure (if not already surfaced as `E2xxx`) | Line/column or proto path from underlying decoder |
| `E4006` | Error | Malformed `envoy.admin.v3.ConfigDump` envelope or unrecoverable post-extraction state | Section index `ProtoPath` (`configs[i]`) |
| `E4007` | Error | Nil `*schema.XDSMessage` or nil `XDSMessage.Message` passed to `DecompileEnvelopes`/`DecompileProtos` | Envelope index |
| `E4008` | Error | Registered `google.protobuf.Any` payload failed protobuf unmarshaling (corrupt wire bytes) | Exact `ProtoPath` of the `Any` field |
| `E4009` | Error | Corrupt wire bytes in `msg.GetUnknown()` failed `protowire.ConsumeTag` / `ConsumeFieldValue` | Exact `ProtoPath` of the message |
| `E4010` | Error | Empty input or zero Envoy resources remaining after `/config_dump` filtering | Hint if both `IncludeStatic` and `IncludeDynamic` are `false` |
| `E4099` | Error | Internal fail-closed invariant violation: one or more `UnregisteredAnyOverlay` entries were unconsumed after Stage 3 | Unconsumed `ProtoPath`(s); prevents silent data loss |
| `W4001` | Warning | Non-canonical Envoy filter or transport socket name preserved via explicit `filter_name` / `name` | `ProtoPath` + expected canonical name |
| `W4002` | Warning | Deprecated Envoy xDS v3 field preserved losslessly (e.g., `HeaderValueOption.append`, `Cluster.hosts`) | `ProtoPath` + Envoy v3 replacement field hint |
| `W4003` | Warning | Unregistered JSON `google.protobuf.Any` preserved via Tier-3 `any` escape hatch | `ProtoPath` + hint to supply `--descriptor-set` for Tier-2 lifting |
| `W4004` | Warning | Unregistered binary `google.protobuf.Any` preserved via Tier-3 `any_raw` escape hatch | `ProtoPath` + hint that JSON/YAML re-serialization requires `--descriptor-set` |
| `W4005` | Warning | **Redacted secret (`[redacted]`) detected in Envoy `/config_dump`** | `ProtoPath` + hint that redacted secrets are non-deployable placeholders |
| `W4006` | Warning | Wire-level protobuf unknown fields preserved via `unknown_fields {}` | `ProtoPath` + hint to provide updated `--descriptor-set` |
| `W4007` | Warning | `/config_dump` contains `EDS` cluster(s) without an `EndpointsConfigDump` section | Hint to fetch `/config_dump?include_eds` |
| `W4008` | Warning | Unmapped scoped-route or unrecognized `/config_dump` section payload | `configs[i]` `ProtoPath` |
| `I4003` | Info | Projected `/config_dump` admin metadata (`last_updated`, `version_info`, `client_status`) out of declarative ELL | — |
| `I4004` | Info | Lifted non-Tier-1 top-level Envoy resource as top-level `typed "<full_name>" { ... }` | `TypeURL` |
| `I4005` | Info | `NoSugar: true` active; all resources lifted as Tier-2 `typed` blocks | — |

---

## 4. Bidirectional Translation Walkthrough (Canonical Example)

This walkthrough traces the exact Envoy v3 Bootstrap YAML equivalent of `gateway.ell` (`SPEC.md` §5) through all four stages of `internal/decompiler` to prove exact canonical reconstruction.

### 4.1 Input: Envoy v3 Bootstrap YAML (`gateway.yaml`)

```yaml
node:
  id: edge-proxy-1
  cluster: edge-gateway
admin:
  address:
    socket_address:
      address: 127.0.0.1
      port_value: 9901
static_resources:
  listeners:
    - name: https_ingress
      address:
        socket_address:
          address: 0.0.0.0
          port_value: 8443
      listener_filters:
        - name: envoy.filters.listener.tls_inspector
          typed_config:
            "@type": type.googleapis.com/envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector
      filter_chains:
        - filter_chain_match:
            server_names: ["api.example.com"]
          transport_socket:
            name: envoy.transport_sockets.tls
            typed_config:
              "@type": type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext
              common_tls_context:
                tls_params:
                  tls_minimum_protocol_version: TLSv1_2
                tls_certificates:
                  - certificate_chain:
                      filename: /etc/envoy/certs/api.crt
                    private_key:
                      filename: /etc/envoy/certs/api.key
                alpn_protocols: ["h2", "http/1.1"]
          filters:
            - name: envoy.filters.network.http_connection_manager
              typed_config:
                "@type": type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager
                stat_prefix: ingress_http
                use_remote_address: false
                stream_idle_timeout: 30s
                access_log:
                  - name: envoy.access_loggers.file
                    typed_config:
                      "@type": type.googleapis.com/envoy.extensions.access_loggers.file.v3.FileAccessLog
                      path: /dev/stdout
                route_config:
                  name: local_routes
                  virtual_hosts:
                    - name: api_vhost
                      domains: ["api.example.com"]
                      routes:
                        - match:
                            prefix: /v1/
                          route:
                            cluster: backend_api
                            timeout: 5s
                            retry_policy:
                              retry_on: 5xx,reset
                              num_retries: 3
                          request_headers_to_add:
                            - header:
                                key: x-gateway
                                value: ell
                        - match:
                            path: /healthz
                          direct_response:
                            status: 200
                            body:
                              inline_string: "ok\n"
                http_filters:
                  - name: envoy.filters.http.buffer
                    typed_config:
                      "@type": type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer
                      max_request_bytes: 1048576
                  - name: acme.filters.http.audit
                    typed_config:
                      "@type": type.googleapis.com/acme.filters.http.audit.v1.AuditConfig
                      mode: STRICT
                      sample_rate: 100
                  - name: envoy.filters.http.router
                    typed_config:
                      "@type": type.googleapis.com/envoy.extensions.filters.http.router.v3.Router
  clusters:
    - name: backend_api
      type: STRICT_DNS
      connect_timeout: 2s
      lb_policy: LEAST_REQUEST
      dns_lookup_family: V4_ONLY
      per_connection_buffer_limit_bytes: 65536
      circuit_breakers:
        thresholds:
          - priority: DEFAULT
            max_connections: 0
      health_checks:
        - interval: 10s
          timeout: 2s
          unhealthy_threshold: 3
          healthy_threshold: 1
          http_health_check:
            path: /healthz
      transport_socket:
        name: envoy.transport_sockets.tls
        typed_config:
          "@type": type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext
          sni: backend.internal
          common_tls_context:
            validation_context:
              trusted_ca:
                filename: /etc/ssl/certs/ca.pem
      load_assignment:
        cluster_name: backend_api
        endpoints:
          - locality:
              region: us-west-2
              zone: us-west-2a
            lb_endpoints:
              - endpoint:
                  address:
                    socket_address:
                      address: 10.0.1.10
                      port_value: 8080
                load_balancing_weight: 1
              - endpoint:
                  address:
                    socket_address:
                      address: 10.0.1.11
                      port_value: 8080
                load_balancing_weight: 2
```

### 4.2 Stage-by-Stage Execution Trace

#### Stage 1 (`ingest.go`)
- `Decompile(ctx, yamlBytes, DecompileOptions{Registry: reg, Format: schema.FormatAuto, IncludeStatic: true, IncludeDynamic: true, PreserveByteUnits: true})` invokes `schema.DecodeWire`.
- `DetectedFormat` resolves to `schema.FormatBootstrapYAML`.
- `schema.DecodeWire` returns 1 `*schema.XDSMessage`:
  - `Message`: `*bootstrapv3.Bootstrap` (fully unmarshaled, with `http_filters[1].typed_config` holding `&anypb.Any{TypeUrl: "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig", Value: nil}`).
  - `UnregisteredAnys`: 1 entry:
    - `ProtoPath`: `"static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config"`
    - `TypeURL`: `"type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"`
    - `RawJSON`: `{"mode":"STRICT","sample_rate":100}`
- Stage 1 populates `overlayIndex` with that path.

#### Stage 2 (`configdump.go`)
- Input is `*bootstrapv3.Bootstrap` (not `ConfigDump`); Stage 2 passes the envelope straight through.

#### Stage 3 (`lifter.go` & `accounting.go`) — Field-Accounting Trace

| Envoy Proto Message / Field | Tier & Guard Evaluation | `fieldTracker` Status | Resulting IR / ELL Construct |
|---|---|---|---|
| `Bootstrap.{node, admin, static_resources}` | Tier-1 `Bootstrap`: `node` and `admin` lifted into `IRDocument.Bootstrap`; `static_resources.{listeners, clusters}` promoted to `IRDocument.Resources` | `node`, `admin`, `static_resources` consumed; 0 residuals | `bootstrap { node { ... } admin { address = "127.0.0.1:9901" } }` |
| `Listener.listener_filters[0]` (`TlsInspector{}`) | `name == CanonicalFilterName(TlsInspector)` (`"envoy.filters.listener.tls_inspector"`); empty submessage present | `name`, `typed_config` consumed; 0 residuals | `listener_filter "tls_inspector" {}` |
| `FilterChain.transport_socket` (`DownstreamTlsContext`) | `name == "envoy.transport_sockets.tls"`; `tls_certificates` has `filename` `DataSource`s → `file(...)`; `tls_minimum_protocol_version` → `TLSv1_2` | All fields consumed; 0 residuals | `tls { certificate { chain = file(...) private_key = file(...) } alpn_protocols = [...] min_version = TLSv1_2 }` |
| `HttpConnectionManager.use_remote_address` | `*wrapperspb.BoolValue{Value: false}` is non-nil → emitted explicitly | Consumed | `use_remote_address = false` |
| `HttpConnectionManager.stream_idle_timeout` | `Duration{Seconds: 30}` → `formatCanonicalDuration` | Consumed | `stream_idle_timeout = 30s` |
| `HttpConnectionManager.access_log[0]` | `FileAccessLog` (`name == "envoy.access_loggers.file"`, `path == "/dev/stdout"`); distinguished from `StdoutAccessLog` | Consumed | `access_log "file" { path = "/dev/stdout" }` |
| `Route[0].route.retry_policy.retry_on` | `"5xx,reset"` splits cleanly into `["5xx", "reset"]` with lossless rejoin | Consumed | `retry_on = ["5xx", "reset"]` |
| `Route[0].request_headers_to_add` | 1 entry, proto3 enum default `0` (`APPEND_IF_EXISTS_OR_ADD`, omitted in `EmitUnpopulated: false` YAML), unique key, `keep_empty_value == false`, `append == nil` → passes shorthand guard | Consumed | `request_headers { add { "x-gateway" = "ell" } }` |
| `Route[1].direct_response.body` | `DataSource{InlineString: "ok\n"}` → canonical `DataSource` constructor | Consumed | `body = inline("ok\n")` |
| `HttpFilters[0]` (`Buffer`, `max_request_bytes: 1048576`) | Registered Tier-2 type (`ClassifyType == Tier2SchemaDriven`); `IsByteSizeField(max_request_bytes) == true`, `1048576 == 1 * 1024^2` | Tier-2 `protoreflect` lifts all fields | `filter "envoy.filters.http.buffer" { typed "envoy.extensions.filters.http.buffer.v3.Buffer" { max_request_bytes = 1MiB } }` |
| `HttpFilters[1]` (`AuditConfig`) | Matches `overlayIndex` at `ProtoPath`; marked consumed; emits `W4003` | Tier-3 `RawExtension` (`EncodingJSON`) | `filter "acme.filters.http.audit" { any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" { mode = "STRICT" sample_rate = 100 } }` |
| `HttpFilters[2]` (`Router{}`) | `name == "envoy.filters.http.router"`, empty `Router` submessage present | Consumed | `router {}` |
| `Cluster.lb_policy` | Non-zero enum value `1` (`LEAST_REQUEST`), emitted explicitly under `EmitUnpopulated: false` (unlike zero-default `ROUND_ROBIN`) | Consumed | `lb_policy = LEAST_REQUEST` |
| `Cluster.per_connection_buffer_limit_bytes` | `*wrapperspb.UInt32Value{Value: 65536}`, `IsByteSizeField == true`, `65536 == 64 * 1024` | Consumed | `per_connection_buffer_limit = 64KiB` |
| `Cluster.circuit_breakers.thresholds[0].max_connections` | `*wrapperspb.UInt32Value{Value: 0}` is non-nil → emitted explicitly | Consumed | `circuit_breakers { default { max_connections = 0 } }` |
| `Cluster.dns_lookup_family` (`V4_ONLY`) | **Unmodeled in Tier-1 `ClusterSpec`** → left unmarked in `fieldTracker` → `ft.finalize` emits Tier-3 `raw {}` with canonical proto enum string | Accounted via `Passthrough.RawFields` | `raw { dns_lookup_family = "V4_ONLY" }` |

At the end of Stage 3, `overlayIndex.assertAllConsumed()` verifies that `1/1` overlays were consumed (0 unconsumed).

#### Stage 4 (`emit_cst.go` → `syntax.Format`) — Canonical Output

```ell
envoy_api = "v3"

bootstrap {
  node {
    id = "edge-proxy-1"
    cluster = "edge-gateway"
  }

  admin {
    address = "127.0.0.1:9901"
  }
}

listener "https_ingress" {
  address = "0.0.0.0:8443"

  listener_filter "tls_inspector" {}

  filter_chain {
    match {
      server_names = ["api.example.com"]
    }

    tls {
      certificate {
        chain = file("/etc/envoy/certs/api.crt")
        private_key = file("/etc/envoy/certs/api.key")
      }
      alpn_protocols = ["h2", "http/1.1"]
      min_version = TLSv1_2
    }

    http_connection_manager {
      stat_prefix = "ingress_http"
      use_remote_address = false
      stream_idle_timeout = 30s

      access_log "file" {
        path = "/dev/stdout"
      }

      route_config "local_routes" {
        virtual_host "api_vhost" {
          domains = ["api.example.com"]

          route {
            match {
              prefix = "/v1/"
            }
            forward {
              cluster = "backend_api"
              timeout = 5s
              retry_policy {
                retry_on = ["5xx", "reset"]
                num_retries = 3
              }
            }
            request_headers {
              add {
                "x-gateway" = "ell"
              }
            }
          }

          route {
            match {
              exact = "/healthz"
            }
            direct_response {
              status = 200
              body = inline("ok\n")
            }
          }
        }
      }

      http_filters {
        filter "envoy.filters.http.buffer" {
          typed "envoy.extensions.filters.http.buffer.v3.Buffer" {
            max_request_bytes = 1MiB
          }
        }

        filter "acme.filters.http.audit" {
          any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" {
            mode = "STRICT"
            sample_rate = 100
          }
        }

        router {}
      }
    }
  }
}

cluster "backend_api" {
  type = STRICT_DNS
  connect_timeout = 2s
  lb_policy = LEAST_REQUEST
  per_connection_buffer_limit = 64KiB

  circuit_breakers {
    default {
      max_connections = 0
    }
  }

  health_check {
    interval = 10s
    timeout = 2s
    unhealthy_threshold = 3
    healthy_threshold = 1
    http {
      path = "/healthz"
    }
  }

  tls {
    sni = "backend.internal"
    validation {
      trusted_ca = file("/etc/ssl/certs/ca.pem")
    }
  }

  endpoints {
    locality {
      region = "us-west-2"
      zone = "us-west-2a"

      endpoint "10.0.1.10:8080" {
        weight = 1
      }
      endpoint "10.0.1.11:8080" {
        weight = 2
      }
    }
  }

  raw {
    dns_lookup_family = "V4_ONLY"
  }
}
```

#### Resulting `DecompileResult.Stats` & Diagnostics
- `DetectedFormat`: `schema.FormatBootstrapYAML`
- `Stats`:
  - `Tier1Nodes`: `20` (`Bootstrap`, `Listener`, `tls_inspector`, `FilterChain`, `DownstreamTlsContext`, `HttpConnectionManager`, `FileAccessLog`, `RouteConfig`, `VirtualHost`, `Route` × 2, `router`, `Cluster`, `CircuitBreakers`, `HealthCheck`, `UpstreamTlsContext`, `Endpoints`, `Locality`, `Endpoint` × 2)
  - `Tier2Nodes`: `1` (`envoy.extensions.filters.http.buffer.v3.Buffer`)
  - `Tier3Nodes`: `2` (`any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"` + `Cluster` `raw { dns_lookup_family = "V4_ONLY" }`)
  - `UnknownFields`: `0`
- `Diagnostics`: 1 warning — `W4003` at `static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config` (unregistered `AuditConfig` preserved via `any`).

*(Note: ELL comments from hand-written `gateway.ell` are absent from Envoy xDS by ADR-005 Invariant 4; if the user runs `ell decompile --merge-comments gateway.ell`, Component 5 invokes `syntax.MergeComments(origCST, res.CST)` to re-attach them.)*

---

## 5. Round-Trip Fidelity, Edge Cases & Failure Modes

### 5.1 Proof Sketches for ADR-005 Invariants 1–4

1. **Invariant 1 — Lossless xDS Round-Trip ($\forall x \in \text{ValidXDS}: C(D(x)) \equiv_{\text{xDS}} x$)**:
   - *Base cases (scalars, wrappers, durations, byte sizes, enums, `DataSource`, `Address`, `Any`, unknown fields)*: Every primitive lifter has a strictly guarded bijection with Component 3's desugaring rules (e.g., `formatCanonicalDuration` ↔ `parseDuration`; `KiB`/`MiB`/`GiB` only for exact multiples of `1024`; `retry_on` list only when `strings.Join(parts, ",") == raw`; `add`/`set` only when uniform and lossless; wrappers emitted iff non-nil; unknown enum `enum(n)` ↔ `protoreflect.EnumNumber(n)`).
   - *Inductive step (message lifting)*: Let $M$ be any Envoy v3 proto message. For every populated field $f \in \text{Populated}(M)$:
     - Either a Tier-1 lifter models $f$ (satisfying its safety guard) and marks $f \in \text{Consumed}(M)$, so $C$ reconstructs $f$ identically by induction;
     - Or $f \notin \text{Consumed}(M)$, in which case `ft.finalize` emits $f$ into `raw { ... }` with exact proto `snake_case` name and recursively lifted value (using nested non-overlapping submessage `raw {}` entries for flattened inner submessages such as `CommonTlsContext` or `Endpoint`, or falling back to Tier-2 `typed` if an inner collision would occur), and $C$ merges `raw {}` onto $M$ without collision (`E3008` is impossible because $\text{Consumed}(M) \cap \text{Residual}(M) = \emptyset$).
   - *Extensions, `/config_dump` projection, & wire bytes*: Registered `Any` payloads unpack and lift recursively (emitting `*syntax.InlineBlockExpr` in maps, lists, and singular attributes); unregistered JSON `Any` payloads round-trip through `UnregisteredAnyOverlay` decoded via `json.Decoder.UseNumber()` (enforced by `overlayIndex.assertAllConsumed()`); unregistered binary `Any` payloads round-trip through `any_raw` `value_base64`; `msg.GetUnknown()` round-trips bit-for-bit through `unknown_fields {}` using `ConsumeTag` + `ConsumeFieldValue` framing. For `/config_dump` inputs, the normalized projection satisfies $C(D(x), \text{FormatResourceYAML}) \equiv_{\text{xDS}} \text{DecodeWire}(x, \text{FormatConfigDump})$ for both static-only and mixed static+dynamic dumps.
   - Therefore, no populated field, `Any`, or unknown wire field can be lost across $C(D(x))$.

2. **Invariant 2 — Canonical Decompile Idempotence ($\forall x \in \text{ValidXDS}: D(C(D(x))) =_{\text{text}} D(x)$)**:
   - Every construct emitted by $D(x)$ is already in **canonical normal form**: `DataSource` always emits constructor form (`inline("...")`, never bare string), durations use the unique output of `formatCanonicalDuration`, byte sizes use the unique largest exact binary power-of-2 unit, `raw`/`typed`/`any` fields and map keys are lexicographically sorted, Tier-1 attributes/sub-blocks follow fixed canonical order, and `syntax.Format` is idempotent ($F(F(e)) =_{\text{text}} F(e)$).
   - Since $C(D(x)) \equiv_{\text{xDS}} x$ produces the exact same semantic message graph (differing at most in protobuf map iteration order or wire encoding, both of which $D$ canonicalizes away), $D(C(D(x)))$ constructs an identical `IRDocument`, identical synthesized `*syntax.File`, and byte-for-byte identical formatted text as $D(x)$.

3. **Invariant 3 — Determinism**:
   - `internal/decompiler` never relies on Go map iteration order when writing IR slices or CST nodes. Every `msg.Range(...)` over protobuf fields, every `protoreflect.Map.Range(...)`, every JSON object inside `UnregisteredAnyOverlay`, and every included static and dynamic `/config_dump` resource collection is explicitly sorted before emission. Repeated protobuf lists always iterate by index `0 .. Len()-1`.

4. **Invariant 4 — Proto3 Presence, Wrappers, Empty Submessages & Non-Default Names**:
   - Explicitly enforced by the `fd.HasPresence()` / `msg.Has(fd)` checks in `tier1_*.go` and `tier2_typed.go`, and by comparing `msg.Name` against `SchemaRegistry.CanonicalFilterName(typeURL)` on every Tier-1 filter, access log, and transport socket.

### 5.2 Edge Cases & Failure Modes Matrix

| Edge Case / Failure Mode | Concrete Input Example | Decompiler Handling | Diagnostic |
|---|---|---|---|
| **Deprecated / aliased Envoy fields** | `HeaderValueOption.append = BoolValue{false}` alongside `header`; `Cluster.hosts` | Shorthand guard rejects `add`/`set` and emits explicit `header` block (or `raw {}` on `Cluster`); field preserved losslessly | `W4002` |
| **Duplicate header keys or mixed actions** | `request_headers_to_add`: `[("x-a","1",APPEND), ("x-b","2",OVERWRITE), ("x-a","3",APPEND)]` | Shorthand guard fails (non-uniform action + duplicate `"x-a"`); emits 3 ordered `header` blocks preserving exact sequence | *(none — lossless)* |
| **Non-standard `Address` variants** | UDP `SocketAddress`, `ipv4_compat: true`, `named_port`, Unix `Pipe{path, mode: 0600}`, `EnvoyInternalAddress` | String shorthand guard fails; emits block form `address { ... }` preserving all fields | *(none — lossless)* |
| **Non-TLS transport sockets & legacy TLS name** | `envoy.transport_sockets.raw_buffer` (`RawBuffer`); `DownstreamTlsContext` named `"tls"` | Non-TLS emits `transport_socket "envoy.transport_sockets.raw_buffer" { typed "..." {} }`; legacy TLS name emits `tls { name = "tls" ... }` | `W4001` (legacy name) |
| **Unregistered binary `Any` from ADS** | `DecompileEnvelopes` receives `Any{TypeUrl: "type.googleapis.com/custom.v1.Foo", Value: <bytes>}` with no overlay & no descriptor | Emits `any_raw "type.googleapis.com/custom.v1.Foo" { value_base64 = "..." }`; lossless for binary/envelope round-trip (note: `Compile` to YAML/JSON requires `--descriptor-set`, else `E3012`) | `W4004` |
| **Protobuf unknown wire fields** | Forward-compatible field `#99` (`varint`), length-prefixed `Bytes` (`wire_type == 2`), or `StartGroup..EndGroup` (`wire_type == 3`) in binary ADS `Cluster` | `protowire.ConsumeTag` + `protowire.ConsumeFieldValue` preserves exact raw wire-value bytes (including length prefixes and `EndGroup` tags) in wire order into `unknown_fields { field { number = ... wire_type = ... data_base64 = "..." } ... }` | `W4006` |
| **Partial or redacted `/config_dump`** | `/config_dump?resource=dynamic_active_clusters` (no Bootstrap, EDS cluster without Endpoints, `[redacted]` secret) | `schema.DecodeWire` extracts available sections into normalized projection (forwarding `W2004`/`I2002`); Stage 2 flags redacted secrets and advises `?include_eds` | `W4005`, `W4007`, `I4003` |
| **`FormatAuto` disambiguation failure** | Empty JSON `{}` or arbitrary YAML document with no `@type`, `configs`, `static_resources`, or snapshot keys | Fails cleanly without guessing; suggests `--from <format>` | `E4004` |
| **`TypedStruct` (`xds.type.v3` / `udpa.type.v1`)** | Filter config packed as `type.googleapis.com/xds.type.v3.TypedStruct` wrapping `type_url` + `value` | Treated strictly as registered Tier-2 `typed "xds.type.v3.TypedStruct" { type_url = "..." value = { ... } }`; NEVER converted into Tier-3 `any` | *(none)* |
| **Extreme `Duration` values** | `Duration{Seconds: 315576000000}` (~10,000 yrs) or `Duration{Seconds: -1, Nanos: -500000000}` | `uint64` arithmetic produces `87660000h` and `-1.5s` without `time.Duration` overflow | *(none)* |
| **Empty-labeled resources & unnamed routes** | `Listener{Name: ""}` or unnamed `Route{}` | Emits `listener "" { ... }` and `route { ... }`; deduplication hashes unnamed static entries structurally | *(none)* |
| **Corrupt registered `Any` wire bytes** | `Any{TypeUrl: "...Router", Value: [0xff, 0xff]}` | Refuses silent drop or `any_raw` downgrade for a known corrupt type; fails with exact `ProtoPath` | `E4008` |

---

## 6. Cross-Component Dependencies & Boundary Guarantees

### 6.1 Dependency Slice (Strictly Acyclic)

```text
   internal/cli (Component 5)      test/conformance, test/fuzz (Component 6)
              │                                       │
              └───────────────────┬───────────────────┘
                                  v
                     internal/decompiler (Component 4)
                       ├──> internal/syntax (Component 1)
                       ├──> internal/ir     (Component 2)
                       ├──> internal/schema (Component 2)
                       └──> internal/diag   (Component 2)

   (Zero imports of internal/compiler, internal/equiv, internal/cli, or internal/envoyio)
```

### 6.2 Consumes From

| Sibling Proposal | Consumed Package & Symbols | Boundary Guarantee Required |
|---|---|---|
| [`01-syntax-parser-formatter.md`](./01-syntax-parser-formatter.md) | `internal/syntax`: `File`, `Item`, `Attribute`, `Block`, `Expr`, `InlineBlockExpr`, CST builder helpers (`NewFile`, `NewBlock`, `NewAttribute`, `NewCall`, `NewList`, `NewObject`, `NewInlineBlock`, literal constructors), `Format(*syntax.File) []byte` | `syntax.Format` MUST canonically format synthesized CSTs (including `*syntax.InlineBlockExpr` in map/list/attribute positions) with zero `Span`s and empty `Leading`/`Trailing` trivia, and MUST be idempotent ($F(F(e)) =_{\text{text}} F(e)$). |
| [`02-ir-schema-registry.md`](./02-ir-schema-registry.md) | `internal/schema`: `SchemaRegistry`, `WireFormat` constants, `XDSMessage`, `UnregisteredAnyOverlay`, `DecodeOptions`, `DefaultDecodeOptions`, `DecodeWire`, `ExtractConfigDumpEnvelopes`, `FindMessageByURL`, `ClassifyType`, `IsByteSizeField`, `CanonicalFilterName`, `NormalizeTypeURL`, `Resolver` | `DecodeWire` / `ExtractConfigDumpEnvelopes` is the sole wire-level `/config_dump` extractor (static deduplication, `W2004`/`I2002`, overlay rebasing, normalized projection), preserves exact `int64`/`uint64` precision, resolves multi-doc YAML `---`, and extracts every unregistered JSON `Any` (descriptor-guided) into `UnregisteredAnyOverlay` sorted by canonical `ProtoPath` relative to its envelope root while leaving placeholder `anypb.Any{TypeUrl, Value: nil}` on `Message`. |
| [`02-ir-schema-registry.md`](./02-ir-schema-registry.md) | `internal/ir`: `IRDocument`, `ResourceKind`, `BootstrapNode`, `ResourceNode`, `TypedMessage`, `RawExtension`, `RawEncoding`, `Passthrough`, `UnknownField`, `FieldEntry`, `Value`, all Tier-1 `*Spec` structs | Every Tier-1 `*Spec` struct, `BootstrapNode`, `ResourceNode`, and `TypedMessage` embeds `ir.Passthrough` and uses pointer/optional types to distinguish unset wrappers/messages from zero/empty values; `UnknownField.Data` uses `ConsumeTag` + `ConsumeFieldValue` wire-value framing. |
| [`02-ir-schema-registry.md`](./02-ir-schema-registry.md) | `internal/diag`: `Diagnostic`, `Severity`, `Span`, `Pos` | Shared diagnostic value type; Component 4 exclusively uses `E4xxx`/`W4xxx`/`I4xxx` codes. |

### 6.3 Provides To

| Sibling Proposal | Provided Symbols | Boundary Guarantee Offered |
|---|---|---|
| [`05-cli-tooling-ux.md`](./05-cli-tooling-ux.md) | `decompiler.Decompile`, `decompiler.DecompileEnvelopes`, `decompiler.DecompileProtos`, `decompiler.DefaultDecompileOptions`, `decompiler.DecompileOptions`, `decompiler.DecompileResult`, `decompiler.DecompileStats` | Powers `ell decompile` (`--from`, `--no-sugar`, `--include-static`, `--include-dynamic`, `--stats`) and `ell inspect` (live `/config_dump` and SotW ADS snapshots). Exposes `DecompileResult.CST` directly so Component 5 can run `syntax.MergeComments(existingCST, res.CST)` followed by `syntax.Format` for `--merge-comments` without reparsing. |
| [`06-verification-conformance.md`](./06-verification-conformance.md) | `decompiler.Decompile`, `decompiler.DecompileEnvelopes`, `decompiler.DecompileProtos`, `decompiler.DefaultDecompileOptions`, `decompiler.DecompileOptions`, `decompiler.DecompileResult`, `decompiler.DecompileStats` | Provides pure, deterministic $D$ entry points for Invariant 1 ($C(D(x)) \equiv_{\text{xDS}} x$), Invariant 2 ($D(C(D(x))) =_{\text{text}} D(x)$), `NoSugar` round-trip verification, `/config_dump` normalized-projection verification, and native Go fuzzing. |

### 6.4 Bidirectional Symmetry with Component 3

Although `internal/decompiler` and `internal/compiler` ([`03-forward-compiler.md`](./03-forward-compiler.md)) do not import each other, their symmetry is locked through Component 2's shared `ir.*` structs and `schema.SchemaRegistry` lookup tables (`CanonicalFilterName`, `TypeURLForShortName`, `IsByteSizeField`, `NormalizeTypeURL`) and continuously audited by Component 6's round-trip conformance suite.

---

## 7. Testing, Performance & Verification Strategy

### 7.1 Test Suites

1. **Golden Decompile Tests (`internal/decompiler/*_test.go`)**:
   - Canonical `gateway.yaml` → exact byte-for-byte match against canonical `gateway.ell` (sans comments), verifying `DecompileStats` and `W4003`.
   - Coverage matrix across all 8 `schema.WireFormat` values (including multi-document `resource-yaml`, JSON arrays in `resource-json`, `xds-snapshot-yaml`/`json`, and `config-dump`).
   - Exhaustive unit tests for every Tier-1 safety guard (non-canonical filter names, duplicate/mixed headers, non-canonical `retry_on`, non-TCP/Unix/internal `Address`, `FileAccessLog` vs `StdoutAccessLog`, `TypedStruct` vs `any` with `uint64 > 2^53` via `UseNumber()` vs `any_raw`, `*syntax.InlineBlockExpr` in `typed_per_filter_config`/`repeated Any`/attributes, flattened inner-submessage `raw {}` and collision fallback, all 5 `UnknownField` wire types, wrapper zeros/falses, empty submessages, extreme `Duration`s, `PreserveByteUnits` on/off, `NoSugar: true`).
2. **Reflective Field-Accounting Mutation Tests (Zero-Silent-Drop Proof)**:
   - For every protobuf message with a Tier-1 lifter (`Bootstrap`, `Listener`, `FilterChain`, `HttpConnectionManager`, `RouteConfiguration`, `VirtualHost`, `Route`, `Cluster`, `HealthCheck`, `DownstreamTlsContext`, `UpstreamTlsContext`, `ClusterLoadAssignment`, `Secret`, etc., including flattened inner submessages `CommonTlsContext`, `TlsParameters`, `Endpoint`, `HeaderValue`):
     - Reflectively iterate every `FieldDescriptor` on `md.Fields()`.
     - Construct a valid baseline message, mutate **that single field** to a non-default value (recursing for submessages/oneofs/wrappers/lists/maps).
     - Run `DecompileProtos` and verify that the mutated field appears either in a Tier-1 construct or in `raw {}` (or Tier-2 fallback on inner collision), and when paired with Component 3 + Component 6 in `test/conformance`, assert `equiv.CompareEnvelopes` reports `Equivalent: true`.
   - This catches any newly added Envoy field or broken Tier-1 guard immediately upon `go-control-plane` upgrades.
3. **Canonical Idempotence Tests**:
   - Assert $D(C(D(x))) =_{\text{text}} D(x)$ byte-for-byte across the entire test corpus under both `NoSugar: false` and `NoSugar: true`, and assert `bytes.Equal(res.Source, syntax.Format(res.CST))` on every test case.
4. **`/config_dump` Fixture Corpus**:
   - Minimal Envoy bootstrap dump, Istio sidecar dump, Envoy Gateway dump, partial `?resource=` dumps, `?include_eds` dumps, dumps containing `[redacted]` secrets (asserting `W4005`), warming/draining/error states (asserting forwarded Component 2 `I2002` with zero duplicate `I4xxx`), static resource overlap (asserting forwarded Component 2 `W2004` and zero duplicate top-level blocks), and direct `DecompileProtos([]proto.Message{rawConfigDump})` equivalence with `Decompile(jsonBytes, FormatConfigDump)`.
5. **Failure & Negative Tests**:
   - Ambiguous `FormatAuto` (`E4004`), invalid `WireFormat` (`E4003`), corrupt registered `Any` (`E4008`), corrupt unknown wire bytes (`E4009`), empty/all-filtered input (`E4010`), canceled `context.Context` (`E4002`), and unconsumed-overlay injection test asserting `E4099` triggers fail-closed.
6. **Fuzz Targets (integrated with Component 6)**:
   - `FuzzDecompileWire`: Feeds arbitrary YAML/JSON bytes into `Decompile` asserting zero panics, deterministic output on valid inputs, and clean `E4xxx`/`E2xxx` errors on invalid inputs.
   - `FuzzDecompileProto`: Generates randomized Envoy v3 protobuf messages (including random wrapper states, unknown fields, and `Any` payloads) asserting `DecompileProtos` never panics and preserves all fields.

### 7.2 Performance & Memory Targets

The decompiler executes in $O(N \log K)$ time where $N$ is total populated protobuf fields and $K$ is maximum sibling fields/map keys in a single message (no quadratic path re-scanning thanks to $O(1)$ `overlayIndex` lookup):

| Workload Profile | Target Latency (p95) | Target Peak Alloc |
|---|---|---|
| Typical Bootstrap YAML (~50 KB, ~15 resources, e.g., `gateway.yaml`) | `< 5 ms` | `< 8 MB` |
| Medium xDS Snapshot (~500 KB, ~100 clusters/routes) | `< 40 ms` | `< 40 MB` |
| Large Istio / Envoy Gateway `/config_dump` (~5 MB JSON, ~500 clusters/routes) | `< 250 ms` | `< 150 MB` |

### 7.3 Phase 3 Acceptance Criteria

- 100% pass rate on the Reflective Field-Accounting Mutation Suite across all Tier-1 Envoy v3 messages.
- 0 byte diffs on `D(C(D(x))) == D(x)` across all golden fixtures and `/config_dump` corpus files (both default and `--no-sugar`).
- $\ge 90\%$ line coverage across `internal/decompiler` with zero race conditions under `go test -race`.
- All benchmark targets met on standard CI runners (4 vCPU Linux amd64).

---

## 8. Open Risks & Future Extensions

### 8.1 Technical Risks & Mitigations

1. **Tier-1 Sugar Evolution vs. Golden Output Stability**:
   - *Risk*: Adding a new Tier-1 sugar construct in ELL v1.x (e.g., lifting `Cluster.dns_lookup_family` out of `raw {}` into a first-class `dns_lookup_family` attribute) changes the canonical text emitted by `D(x)` for existing configs, potentially creating noisy diffs in GitOps pipelines.
   - *Mitigation*: Forward compilation (`C`) remains strictly backward-compatible (accepting older Tier-2 `typed` and Tier-3 `raw {}` forms), preserving $C(D(x)) \equiv_{\text{xDS}} x$ across versions. Post-v1, expose an optional versioned sugar profile (e.g., `SugarProfile: "v1"`) so teams can opt into new sugar deliberately.
2. **Very Large Production `/config_dump` Files (20–100+ MB)**:
   - *Risk*: Mesh proxies in large Kubernetes clusters can emit 50+ MB `/config_dump` JSON payloads, causing high transient heap usage during full JSON AST + proto unmarshaling.
   - *Mitigation*: Keep `overlayIndex` path strings interned/pooled and avoid redundant full-message clones in Stage 2; post-v1, add streaming section-by-section JSON decoding in `internal/schema` paired with decompiler resource filters (`--filter-listener`, `--filter-cluster`).
3. **`go-control-plane` Schema Drift & New Envoy Extensions**:
   - *Risk*: Upgrading Envoy xDS v3 protos adds new fields or deprecates existing ones, potentially invalidating Tier-1 shorthand assumptions.
   - *Mitigation*: The mandatory `fieldTracker` automatically routes any newly added field to `raw {}` with zero silent drops, and the Reflective Field-Accounting Mutation Suite runs in CI on every `go-control-plane` dependency bump.
4. **Re-Decompiling Human-Edited `.ell` Files**:
   - *Risk*: Pure Envoy xDS carries no ELL comments or custom attribute ordering, so raw re-decompilation discards human annotations.
   - *Mitigation*: `DecompileResult.CST` integrates cleanly with Component 1's `syntax.MergeComments` and Component 5's `ell decompile --merge-comments <existing.ell>` workflow.

### 8.2 Post-v1 Extension Hooks

- **Multi-File Decompilation Splitting (`--split-by-kind` / `--split-dir`)**: Emitting separate `bootstrap.ell`, `listeners.ell`, `clusters.ell`, and `routes.ell` files from a monolithic `/config_dump` or bootstrap YAML, directly compatible with v1 multi-file CLI compilation.
- **Scoped Resource Filtering**: Decompiling a single listener and its transitively referenced `route_config`s, `cluster`s, `endpoints`, and `secret`s from a massive live `/config_dump` for targeted incident debugging.
- **Delta xDS Snapshot Decompilation**: Supporting Envoy Delta ADS responses alongside SotW snapshots once Component 5 adds Delta ADS in v2.
- **LSP / Editor "Paste Envoy YAML as ELL" Action**: Calling `decompiler.Decompile` in-process from a future ELL Language Server to convert copied Envoy YAML/JSON snippets into idiomatic ELL on the fly.
