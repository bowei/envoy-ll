# Component 3 Design Proposal: Forward Compiler (ELL → Envoy xDS)

> **Component**: Component 3 — Forward Compiler (`ELL → Envoy xDS`)  
> **Go Package**: `github.com/envoy-little-lang/ell/internal/compiler`  
> **Authoritative Spec**: `SPEC.md` (ADRs 001–005, §3, §4.4, §5, §7)  
> **Status**: Design Proposal (Wave 1)

---

## 1. Overview, Responsibilities & Non-Goals

### 1.1 Package Identity & Purpose

Component 3 (`github.com/envoy-little-lang/ell/internal/compiler`) implements the **forward compilation pipeline** that translates one or more parsed ELL Concrete Syntax Trees (`[]*syntax.File`) into validated, deterministic Envoy xDS v3 configurations across all six output `schema.WireFormat` targets.

The compiler serves two equal clients:
1. **CLI users** (`ell compile`, `ell check`, `ell diff`) who write concise ELL configurations and require fast, high-signal source-located diagnostics and pure Envoy xDS output.
2. **Programmatic Go callers & round-trip verification** (`CompileIR`, `CompileResult.Envelopes`, `CompileResult.PureProtos()`) who require lossless `schema.XDSMessage` envelopes guaranteeing the primary round-trip law:
   $$\forall x \in \text{ValidXDS}: \quad C(D(x)) \equiv_{\text{xDS}} x$$

### 1.2 Core Responsibilities

1. **Multi-File CST → IR Lowering (`LowerCST`)**:
   - Merge `[]*syntax.File` in argument order into a single canonical `*ir.IRDocument`.
   - Enforce global structural uniqueness (duplicate `bootstrap`, duplicate named resources, conflicting `envoy_api` directives).
   - Lower Tier-1 block/attribute grammar, `DataSource` constructors, address shorthands, header mutations, `retry_on` lists, Tier-2 `typed` blocks, `*syntax.InlineBlockExpr` expressions (for `Any` attributes, lists, and map values such as `typed_per_filter_config`), and Tier-3 `raw`, `any`, `any_raw`, and `unknown_fields` constructs into typed IR nodes while preserving `diag.Span` provenance on every node and field.
2. **Semantic Analysis & Cross-Reference Validation**:
   - Validate target `schema.WireFormat` compatibility (including top-level `typed` routing for `--no-sugar` round-tripping).
   - Validate `oneof` mutual exclusivity, literal type/range/overflow bounds (durations, byte sizes, signed/unsigned integers, enums), and cross-resource references (route clusters, weighted clusters, dynamic `rds`/`eds`/`sds` bindings, duplicate filter names), with `--strict` warning promotion.
3. **Three-Tier Envoy v3 Protobuf Emission (`CompileIR`)**:
   - **Tier 1**: Desugar canonical IR specs into concrete `github.com/envoyproxy/go-control-plane` v3 structs with exact proto3 presence, wrapper zero/false preservation, empty submessage instantiation, deterministic `google.protobuf.Any` packing, and non-default filter/socket name override preservation.
   - **Tier 2**: Construct any registered Envoy v3 or dynamically loaded `--descriptor-set` protobuf message via `protoreflect` / `dynamicpb`, including recursive nested `Any` and verbatim `xds.type.v3.TypedStruct` / `udpa.type.v1.TypedStruct` handling.
   - **Tier 3**: Apply `raw {}` reflection overlays with strict collision/unknown-field enforcement, emit `schema.UnregisteredAnyOverlay` + placeholder `Any` for unregistered `any` blocks, pack exact wire bytes for `any_raw`, and attach raw protobuf unknown fields via `protoreflect.Message.SetUnknown`.
4. **Static xDS Validation & Deterministic Serialization**:
   - Execute generated PGV `ValidateAll()` recursively across compiled `go-control-plane` v3 structs and unpacked registered `Any` payloads (with `protovalidate` / `I3001` handling for `dynamicpb.Message` types).
   - Map protobuf validation error paths back to original ELL source `diag.Span`s via a compiler-maintained proto-path provenance table.
   - Serialize lossless `[]*schema.XDSMessage` envelopes deterministically via `schema.EncodeWire` into canonical Envoy `snake_case` YAML or JSON.

### 1.3 Explicit Non-Goals (Delegated to Sibling Components)

| Concern | Delegated Owner |
|---|---|
| Lexing, parsing, CST construction, comment trivia, and `ell fmt` formatting | Component 1 ([`01-syntax-parser-formatter.md`](01-syntax-parser-formatter.md)) |
| IR struct definitions, `SchemaRegistry`, `FileDescriptorSet` loading, `IsByteSizeField`, YAML/JSON wire codecs (`EncodeWire`/`DecodeWire`), and pre-/post-`protojson` `Any` overlay splicing | Component 2 ([`02-ir-schema-registry.md`](02-ir-schema-registry.md)) |
| Reverse decompilation (`Envoy xDS → ELL`), `/config_dump` ingestion, and Tier-1 pattern recognition | Component 4 ([`04-reverse-decompiler.md`](04-reverse-decompiler.md)) |
| CLI argument parsing, reading files/`stdin`, writing output/`stdout`, SARIF/JSON/text diagnostic rendering, and invoking `envoy --mode validate` subprocesses | Component 5 ([`05-cli-tooling-ux.md`](05-cli-tooling-ux.md)) |
| Formal Protobuf Semantic Equivalence (`equiv.CompareEnvelopes`), corpus conformance suites, and fuzzing harnesses | Component 6 ([`06-verification-conformance.md`](06-verification-conformance.md)) |
| Imperative templating, variables, loops, or `import`/`include` directives | Explicitly out of scope for Core ELL v1 (ADR-004); reserved for an optional one-way preprocessor above Core ELL |

---

## 2. Architecture & Internal Design

### 2.1 Package Sub-Module Layout

```text
internal/compiler/
├── compiler.go        # Public entrypoints: Compile, CompileIR, LowerCST, CompileOptions, CompileResult
├── lower.go           # Pass 1 driver: multi-file merge, top-level dispatch, API version & duplicate checks
├── lower_tier1.go     # Pass 1 Tier-1 grammar -> *ir.*Spec lowering (bootstrap, LDS, HCM, RDS, CDS, EDS, SDS)
├── lower_expr.go      # Pass 1 literal/duration/byte-size/DataSource/Address/header/unknown_fields lowering
├── sema.go            # Pass 2 semantic analysis, target-format compatibility, oneof & cross-ref validation
├── emit.go            # Pass 3 orchestrator: top-level envelope routing, deterministic Any packing
├── emit_tier1.go      # Pass 3 Tier-1 *ir.*Spec -> go-control-plane v3 concrete proto builders
├── emit_tier2.go      # Pass 3 Tier-2 schema-driven protoreflect / dynamicpb message construction
├── emit_tier3.go      # Pass 3 Tier-3 raw {} reflection overlay, any/any_raw, and unknown_fields attachment
├── provenance.go      # Proto-path <-> diag.Span provenance index for validation & overlay diagnostics
├── validate.go        # Pass 4 recursive PGV ValidateAll(), protovalidate hook, error-to-Span mapping
└── diagnostics.go     # E3xxx / W3xxx / I3xxx constructors, Strict promotion helper, deterministic sorting
```

### 2.2 Multi-Pass Pipeline Data Flow

```text
  []*syntax.File (from Component 1)
         │
         ▼
  ┌─────────────────────────────────────────────────────────────────────┐
  │ PASS 1: Multi-File CST → IR Lowering  [LowerCST]                    │
  │  • Merge files in CLI argument order                                │
  │  • Check envoy_api (E3003), dup bootstrap (E3001), dup names (E3002)│
  │  • Bind Tier-1 blocks/attrs, DataSource, Address, headers, retry_on │
  │  • Decode unknown_fields base64, populate Passthrough on all specs  │
  └──────────────────────────────┬──────────────────────────────────────┘
                                 │ *ir.IRDocument + []diag.Diagnostic
                                 ▼
  ┌─────────────────────────────────────────────────────────────────────┐
  │ PASS 2: Semantic Analysis & Cross-Reference Validation  [sema]      │
  │  • Validate CompileOptions.Format (E3013) & target compatibility    │
  │    (E3004 on bootstrap-*, W3005 on xds-snapshot-*, typed routing)   │
  │  • Check oneof exclusivity (E3016), required fields (E3017), bounds │
  │  • Validate cluster/rds/eds/sds refs & duplicate names (W3001/W3002)│
  │  • Promote warnings under CompileOptions.Strict                     │
  └──────────────────────────────┬──────────────────────────────────────┘
                                 │ Validated *ir.IRDocument
                                 ▼
  ┌─────────────────────────────────────────────────────────────────────┐
  │ PASS 3: Three-Tier Protobuf Emission  [emit]                        │
  │  • Tier 1: Desugar *Spec -> concrete go-control-plane v3 structs    │
  │  • Tier 2: Schema-driven protoreflect / dynamicpb message builder   │
  │  • Tier 3: raw {} reflection overlay (E3008/E3009), any ->          │
  │            UnregisteredAnyOverlay + placeholder Any (E3010),        │
  │            any_raw -> Any{TypeUrl, Value} (E3011), unknown_fields   │
  │  • Record ProtoPath -> diag.Span entries in ProvenanceTable         │
  └──────────────────────────────┬──────────────────────────────────────┘
                                 │ []*schema.XDSMessage + ProvenanceTable
                                 ▼
  ┌─────────────────────────────────────────────────────────────────────┐
  │ PASS 4: Static xDS Validation & Deterministic Serialization         │
  │  • Recursive PGV ValidateAll() on concrete protos + unpacked Anys   │
  │  • protovalidate hook or I3001 on dynamicpb.Message types           │
  │  • Map validation field paths -> ELL diag.Span (E3014)              │
  │  • Sort UnregisteredAnys; if !opts.SkipEncode:                      │
  │    - Reject unregistered any_raw on JSON/YAML wire emission (E3012) │
  │    - Call schema.EncodeWire -> deterministic Envoy YAML/JSON output │
  └──────────────────────────────┬──────────────────────────────────────┘
                                 │
                                 ▼
                   *CompileResult + []diag.Diagnostic
```

**Fail-Soft Accumulation Policy**: Passes 1, 2, and 3 accumulate all diagnostics rather than aborting on the first error, so users receive all syntax-lowered, semantic, and schema errors in a single compiler invocation. Pass 4 runs validation on all successfully emitted envelopes, and skips `schema.EncodeWire` if any `SeverityError` diagnostic was recorded across Passes 1–4 (leaving `CompileResult.Output == nil` while still returning `IR` and partial `Envelopes` for diagnostic/tooling inspection when constructed).

---

### 2.3 Pass 1: Multi-File CST → IR Lowering (`LowerCST`)

`LowerCST(files []*syntax.File, reg *schema.SchemaRegistry) (*ir.IRDocument, []diag.Diagnostic)` transforms one or more parsed CST files into a single `*ir.IRDocument`.

#### 2.3.1 Multi-File Merging & Global Uniqueness
1. Files are traversed strictly in `files` slice order (matching CLI argument order).
2. **`envoy_api` directive**:
   - Allowed only at file top level (`envoy_api = "v3"`).
   - Default is `"v3"` if omitted in all files.
   - Any value other than `"v3"` or conflicting declarations across files (or duplicate conflicting attributes within one file) emits `E3003`.
3. **Top-level block dispatch**:
   - Permitted top-level block types: `bootstrap`, `listener`, `route_config`, `cluster`, `endpoints`, `secret`, `typed`. Any other top-level block or attribute emits `E3005`.
   - **`bootstrap` uniqueness**: At most one `bootstrap` block may appear across all input files. A second `bootstrap` block emits `E3001` citing both the duplicate span and the original `bootstrap` span in the hint.
   - **Resource uniqueness**: Maintain `seen map[resourceKey]diag.Span` keyed by `(ir.ResourceKind, name)`. Whenever `name != ""`, a duplicate `(kind, name)` across or within files emits `E3002`. Empty names (`listener "" {}`) are explicitly permitted wherever Envoy xDS allows unnamed entries (ADR-004) and do not collide in `seen`.
   - For top-level `typed "<type>" { ... }` blocks, `ResourceNode.Kind = ir.KindTypedResource` and `ResourceNode.Name` is extracted from the block's `"name"` field (if present and a string literal) so duplicate-name checking applies uniformly to `--no-sugar` files once Pass 2 resolves the underlying `ResourceKind`.

#### 2.3.2 Block, Label & Attribute Grammar Binding
- Each Tier-1 block type has a declarative schema table specifying:
  - **Label arity**: e.g., `bootstrap` expects 0 labels; `listener`, `route_config`, `cluster`, `endpoints`, `secret`, `virtual_host` expect 1 string label (empty string `""` permitted); `route` accepts 0 or 1 string label (unnamed `route {}` vs named `route "api_route" {}`); `typed`, `any`, `any_raw` expect exactly 1 string label (proto name or type URL). Arity mismatches emit `E3005`.
  - **Allowed attributes** and **allowed child blocks**, plus **universal escape blocks** (`raw {}` and `unknown_fields {}`) permitted on `bootstrap`, every top-level resource, every `typed` block, and every nested Tier-1 block.
- Duplicate single-valued attributes within the same block (e.g., two `connect_timeout = ...` lines inside one `cluster`) emit `E3005`.

#### 2.3.3 Specialized Value & Sub-Construct Lowering Rules

1. **`DataSource` Normalization** (`envoy.config.core.v3.DataSource`):
   - Accepted wherever a `DataSource` field appears (`TlsCertificateSpec.Chain`, `TlsCertificateSpec.PrivateKey`, `ValidationContextSpec.TrustedCA`, `DirectResponseSpec.Body`, etc.):
     - `file("<path>")` → `&ir.DataSource{Kind: ir.DataSourceFilename, Value: path}`
     - `inline("<str>")` → `&ir.DataSource{Kind: ir.DataSourceInlineString, Value: str}`
     - `inline_bytes("<b64>")` → validates RFC 4648 base64 (`E3011` on invalid encoding) → `&ir.DataSource{Kind: ir.DataSourceInlineBytes, Bytes: decoded}`
     - `env("<var>")` → `&ir.DataSource{Kind: ir.DataSourceEnvironmentVariable, Value: var}`
     - Block form (e.g., `body { filename = "..." watched_directory { path = "..." } }` or `chain { ... raw { ... } }`) → sets `UseBlockForm: true` and preserves `WatchedDirectory` and `Passthrough` losslessly.
   - **Bare string shorthand**: Accepted **exclusively** on `DirectResponseAction.body` (`body = "ok\n"` lowers identically to `body = inline("ok\n")`, per ADR-004). On all other `DataSource` fields (e.g., `chain = "/etc/cert.pem"`), a bare string emits `E3006` with hint `use file("..."), inline("..."), inline_bytes("..."), or env("...")`.

2. **`Address` Normalization** (`envoy.config.core.v3.Address`):
   - **String shorthand**:
     - `"unix:///path/to.sock"` (prefix `"unix://"`) → `&ir.AddressSpec{Kind: ir.AddressPipe, PipePath: "/path/to.sock"}`.
     - `"host:port"` or `"[ipv6]:port"` parsed via `net.SplitHostPort` + strict port `0..65535` check (`E3006`/`E3007` on invalid syntax or out-of-range port) → `&ir.AddressSpec{Kind: ir.AddressSocket, IP: host, Port: uint32(port), HasPort: true}`.
   - **Block form** (`address { ... }`):
     - Socket variant (`Kind: ir.AddressSocket`): `ip`, `port` (sets `HasPort: true`), `named_port`, `protocol` (`TCP`/`UDP`), `resolver_name`, `ipv4_compat`, plus `Passthrough`.
     - Pipe variant (`Kind: ir.AddressPipe`): `address { pipe { path = "..." mode = 384 } }`.
     - Internal listener variant (`Kind: ir.AddressEnvoyInternal`): `address { envoy_internal { server_listener_name = "..." endpoint_id = "..." } }`.
     - Sets `UseBlockForm: true` when non-default fields or `Passthrough` are present. Mixing variants inside one `address {}` block emits `E3016`.

3. **Header Mutations** (`request_headers` / `response_headers`):
   - Lowered into `*ir.HeaderMutationsSpec{Options: []*ir.HeaderValueOptionSpec, Remove: []string, UseShorthand: bool}` preserving exact declaration order across:
     - `add { "<key>" = "<val>" ... }` → appends one `*ir.HeaderValueOptionSpec` per attribute with `AppendAction: "APPEND_IF_EXISTS_OR_ADD"`.
     - `set { "<key>" = "<val>" ... }` → appends one `*ir.HeaderValueOptionSpec` per attribute with `AppendAction: "OVERWRITE_IF_EXISTS_OR_ADD"`.
     - `header "<key>" { value = "..." append_action = ... keep_empty_value = ... raw { ... } }` → appends a full-fidelity `*ir.HeaderValueOptionSpec` supporting duplicate keys, `ADD_IF_ABSENT`, `OVERWRITE_IF_EXISTS`, `KeepEmptyValue`, `AppendDeprecated` (when `append` is set), and `Passthrough`.
     - `remove = ["x-foo", "x-bar"]` → populates `HeaderMutationsSpec.Remove []string`; duplicate `remove` attributes within the same `request_headers`/`response_headers` block emit `E3005`.

4. **`retry_on` List / String Handling**:
   - In `retry_policy`, `retry_on` lowers into `ir.RetryPolicySpec`:
     - List of strings (`retry_on = ["5xx", "reset"]`) → validates non-empty string elements, stores `RetryOnTokens: tokens`, `RetryOnRaw: strings.Join(tokens, ",")`, and `UseListForm: true`.
     - Raw string (`retry_on = "5xx, reset"`) → preserves verbatim in `RetryOnRaw` with `UseListForm: false` so non-canonical whitespace round-trips losslessly.

5. **Duration & Byte-Size Parsing (`E1004`–`E1007` vs `E3007` Boundary)**:
   - Component 1 (`internal/syntax`) rejects lexically malformed or overflowing literals during lexing with disjoint codes: `E1004` (unparseable number), `E1005` (invalid duration literal, `Duration` range overflow beyond `±315,576,000,000s`, or sub-nanosecond precision), `E1006` (invalid unit suffix), and `E1007` (byte-size literal overflowing `uint64`). Component 3's `E3007` fires for **semantic target-field bounds/overflow** (plus programmatic `CompileIR` validation when IR is constructed directly without the lexer):
   - **Duration literals** (`*syntax.DurationExpr`): Parsed via `ir.ParseDurationLiteral` using arbitrary-precision integer arithmetic into `ir.DurationValue{Seconds int64, Nanos int32}` (NEVER via `time.Duration` alone, which overflows at ±292 years whereas `google.protobuf.Duration` spans ±10,000 years = ±315,576,000,000 seconds). Supports optional leading `-`, units `ns`, `us`/`µs`, `ms`, `s`, `m`, `h`, compound forms (`1m30s`), and fractional literals (`1.5s`). Negative durations on non-negative Envoy fields — as well as out-of-range `ir.DurationValue` structs supplied programmatically to `CompileIR` bypassing the lexer — emit `E3007`.
   - **Byte-size literals** (`*syntax.ByteSizeExpr`): Parsed via `schema.ParseByteSizeLiteral` into `ir.ByteSizeValue{Bytes uint64, Raw string}` using exact IEC binary (`KiB = 1024`, `MiB = 1024^2`, `GiB = 1024^3`, `TiB = 1024^4`) and SI decimal (`KB = 1000`, `MB = 10^6`, `GB = 10^9`, `TB = 10^12`, `B = 1`) multipliers. Semantic overflow against a narrower target field (e.g., a `6GiB` literal targeting a `uint32` / `google.protobuf.UInt32Value` wrapper such as `per_connection_buffer_limit_bytes`) emits `E3007`.

6. **Inline Block Expressions (`*syntax.InlineBlockExpr`) in Tier-2 & Tier-3**:
   - Component 1 parses `<ident> <string>* { <stmt>* }` in `<expr>` position as `*syntax.InlineBlockExpr` (`SPEC.md` §4.2).
   - `lower_expr.go` lowers `*syntax.InlineBlockExpr` uniformly across attribute values, `*syntax.ListExpr` elements, and `*syntax.ObjectExpr` map entries:
     - `typed "<type_url>" { ... }` → `*ir.TypedMessageValue{Message: loweredTypedMessage}`
     - `any "<type_url>" { ... }` → `*ir.RawExtensionValue{Extension: &ir.RawExtension{Encoding: ir.EncodingJSON, ...}}`
     - `any_raw "<type_url>" { value_base64 = "..." }` → `*ir.RawExtensionValue{Extension: &ir.RawExtension{Encoding: ir.EncodingWireBytes, ...}}`
     - `unknown_fields { ... }` → attaches parsed `[]ir.UnknownField` to the enclosing message's `Passthrough` when used in block/nested-object position (or emits `E3006` if placed in a scalar/list value position where unknown fields cannot attach).
   - This enables full compilation of `map<string, google.protobuf.Any>` (e.g., `typed_per_filter_config`), `repeated google.protobuf.Any`, and singular `Any` attributes inside Tier-2 `typed` blocks, Tier-3 `raw {}` blocks, and `--no-sugar` round-trip output.

7. **Tier-3 `Passthrough` Population (`raw {}` & `unknown_fields {}`)**:
   - Every `raw { ... }` block converts its attributes, nested blocks, and inline block expressions into ordered `[]ir.FieldEntry` stored in the enclosing struct's embedded `ir.Passthrough.RawFields`. Multiple `raw {}` blocks inside the same parent are concatenated in declaration order (with duplicate key detection in Pass 3).
   - Every `unknown_fields { field { number = <int> wire_type = <int> data_base64 = "<b64>" } ... }` block enforces the `SPEC.md` §4.3 `ir.UnknownField.Data` wire-value contract:
     - `number` MUST be in valid protobuf field number range `[1, 536870911]` (`E3011` otherwise).
     - `wire_type` MUST be one of the 5 valid protobuf wire types `{0 (Varint), 1 (Fixed64), 2 (Bytes), 3 (StartGroup), 5 (Fixed32)}` (rejecting orphan `4 (EndGroup)` or out-of-range values with `E3011`).
     - `data_base64` decodes cleanly via RFC 4648 base64 (`E3011` on error) into `data`, which MUST store the exact raw wire-value bytes returned by `protowire.ConsumeFieldValue` immediately after `protowire.ConsumeTag` (including the length prefix for `wire_type == 2` and the balanced `StartGroup..EndGroup` body for `wire_type == 3`). Lowering verifies `n := protowire.ConsumeFieldValue(protowire.Number(number), protowire.Type(wireType), data); n == len(data)` (`E3011` on negative error or trailing bytes).
     - Appends `ir.UnknownField{Number, WireType, Data}` in exact order to `Passthrough.UnknownFields`.

---

### 2.4 Pass 2: Semantic Analysis & Cross-Reference Validation

Pass 2 operates purely on `*ir.IRDocument` and `CompileOptions`, meaning callers using `CompileIR` directly receive identical semantic validation to callers using `Compile`.

#### 2.4.1 Output Format Validation & Resource Routing Matrix

First, Pass 2 validates `opts.Format`:
- Empty string defaults to `schema.FormatBootstrapYAML`.
- `schema.FormatAuto`, `schema.FormatConfigDump`, or any unrecognized `WireFormat` emits `E3013` and halts compilation.

Next, Pass 2 resolves the **effective `ir.ResourceKind`** of every top-level `ResourceNode`. For `KindTypedResource` (`typed "<type>" { ... }`, used by `--no-sugar` round-tripping and manual Tier-2 top-level resources), Pass 2 normalizes the type URL via `reg.NormalizeTypeURL` and resolves its protobuf descriptor via `reg.FindMessageByURL` (`E3010` if unregistered), mapping standard Envoy v3 root types to their routing role:

| Resolved Envoy v3 Protobuf Type | Effective Routing Role | `bootstrap-yaml` / `bootstrap-json` | `xds-snapshot-yaml` / `xds-snapshot-json` | `resource-yaml` / `resource-json` |
|---|---|---|---|---|
| `envoy.config.bootstrap.v3.Bootstrap` (`bootstrap` or `typed`) | Bootstrap root | Root `Bootstrap` message | Ignored + `W3005` (`SeverityError` under `Strict`) | Emitted first as standalone `Bootstrap` envelope with `static_resources.{listeners,clusters,secrets}` cleared |
| `envoy.config.listener.v3.Listener` (`listener` or `typed`) | LDS | `Bootstrap.static_resources.listeners` | Snapshot `listeners` collection | Emitted as standalone resource envelope |
| `envoy.config.cluster.v3.Cluster` (`cluster` or `typed`) | CDS | `Bootstrap.static_resources.clusters` | Snapshot `clusters` collection | Emitted as standalone resource envelope |
| `envoy.extensions.transport_sockets.tls.v3.Secret` (`secret` or `typed`) | SDS | `Bootstrap.static_resources.secrets` | Snapshot `secrets` collection | Emitted as standalone resource envelope |
| `envoy.config.route.v3.RouteConfiguration` (`route_config` or `typed`) | RDS | **`E3004`** (advise inlining or `xds-snapshot-*`/`resource-*`) | Snapshot `routes` collection | Emitted as standalone resource envelope |
| `envoy.config.endpoint.v3.ClusterLoadAssignment` (`endpoints` or `typed`) | EDS | **`E3004`** (advise inlining or `xds-snapshot-*`/`resource-*`) | Snapshot `endpoints` collection | Emitted as standalone resource envelope |
| Any other registered Envoy v3 message (`typed`) | Custom standalone resource | **`E3004`** (not a valid `Bootstrap.static_resources` entry) | **`E3004`** (not a standard LDS/RDS/CDS/EDS/SDS collection) | Emitted as standalone resource envelope |

**Envelope Ordering & Standalone Format Contracts**:
- **`FormatResourceYAML` / `FormatResourceJSON`**: When `doc.Bootstrap != nil`, `CompileIR` emits `[Bootstrap (with static_resources.{listeners,clusters,secrets} cleared, retaining all other Bootstrap fields and Passthrough), ...each top-level resource as a standalone envelope in declaration order]`; when `doc.Bootstrap == nil`, each top-level resource emits as a standalone envelope in declaration order. Root `"@type": "type.googleapis.com/<full_proto_name>"` injection on every standalone document is delegated to `schema.EncodeWire` (`SPEC.md` §4.3), ensuring exact equivalence with `DecodeWire(..., FormatConfigDump, ...)` (`C(D(x), FormatResourceYAML) ≡_xDS DecodeWire(x, FormatConfigDump)`).
- **`FormatXDSSnapshotYAML` / `FormatXDSSnapshotJSON`**: Envelopes are emitted in canonical deterministic collection order — `listeners` (LDS) → `routes` (RDS) → `clusters` (CDS) → `endpoints` (EDS) → `secrets` (SDS) — preserving declaration order within each collection, matching `schema.EncodeWire`'s deterministic snapshot layout.
- **`--no-sugar` Parity**: Routing top-level `typed` blocks identically to Tier-1 blocks guarantees `C(D(x, NoSugar: true)) ≡ x` across `bootstrap-*`, `xds-snapshot-*`, and `resource-*` formats. Duplicate `bootstrap` detection (`E3001`) and duplicate named resource detection (`E3002`) are also re-verified across mixed Tier-1 and top-level `typed` blocks.

#### 2.4.2 Cross-Reference & Structural Checks
1. **Symbol Table Construction**: Collect all locally declared cluster names (from `cluster` blocks, top-level `typed` `Cluster`s, and `bootstrap.raw.static_resources.clusters` if present), route configuration names, endpoint cluster names, and secret names.
2. **Cluster Reference Validation**:
   - Inspect every `route.forward.cluster`, `route.forward.weighted_clusters[*].name`, `tcp_proxy.cluster`, `tcp_proxy.weighted_clusters`, and `ext_authz` / `access_log` / `dynamic_resources` gRPC/HTTP cluster references.
   - If a referenced cluster is absent from the local cluster symbol table:
     - When `bootstrap.dynamic_resources.cds_config` is NOT configured (pure static config), emit `W3001` (`unresolved cluster reference "<name>"`) with hint listing similar declared cluster names (Levenshtein distance ≤ 2). Under `opts.Strict == true`, `W3001` is promoted to `SeverityError`.
     - When `bootstrap.dynamic_resources.cds_config` IS configured, clusters are expected dynamically via CDS, so missing local cluster references emit informational diagnostic `I3003` (`cluster "<name>" not declared statically; expected via dynamic_resources.cds_config`) rather than `W3001` (not promoted to error under `Strict`).
3. **Dynamic `rds` / `eds` / `sds` Reference Validation**:
   - In `xds-snapshot-*` mode, check `hcm.rds.route_config_name` against declared `route_config` resources, `cluster.eds.service_name` (or cluster name) against declared `endpoints` resources, and `sds("...")` against declared `secret` resources; emit `W3001` when missing (promoted under `Strict`).
   - In `bootstrap-*` mode, `rds`/`eds`/`sds` naturally reference external control planes via `config_source`, so missing local definitions are valid and do not warn unless a `config_source` is omitted (`E3017`).
4. **Duplicate Filter & Nested Name Checks**:
   - Duplicate `http_filters` names within a single HCM (unless distinct intentional instances? Note: Envoy actually allows multiple instances of some filters with distinct names, and rejects or warns on duplicate `router` filters). Emit `W3002` when duplicate HTTP filter names or duplicate `virtual_host` names appear in the same parent, or when a `router` filter appears before the last position in `http_filters`.
5. **`oneof` Exclusivity & Required Fields**:
   - Enforce every Tier-1 `oneof` before emission (`E3016`):
     - `route` action: at most one of `forward`, `redirect`, `direct_response`, `filter_action` (or `non_forwarding_action`).
     - `route.match` path specifier: at most one of `prefix`, `exact`, `regex`, `path_separated_prefix`, `connect_matcher`.
     - `http_connection_manager` routing: at most one of `route_config` (inline) vs `rds`.
     - `filter_chain` transport socket: at most one of `tls` vs `transport_socket`.
     - `cluster` discovery/endpoints: `eds` vs inline `endpoints` (note: in Envoy, `type = EDS` uses `eds_cluster_config`; `STATIC`/`STRICT_DNS`/`LOGICAL_DNS` use `load_assignment`).
     - `health_check` checker: exactly one of `http`, `tcp`, `grpc`, `custom`.
   - Enforce structurally required Tier-1 attributes (`E3017`), e.g., `listener` must have `address` (unless `raw` supplies `address`), `http_connection_manager` must have `stat_prefix` (unless `raw` supplies `stat_prefix`).
6. **Range & Overflow Validation**:
   - Verify durations lie within `google.protobuf.Duration` bounds (`[-315576000000s, +315576000000s]`, `E3007`).
   - Verify port numbers `[0, 65535]`, HTTP status codes `[100, 599]` on `direct_response.status`, wrapper `uint32`/`int32` bounds (`[0, math.MaxUint32]` / `[math.MinInt32, math.MaxInt32]`, `E3007`).

---

### 2.5 Pass 3: Three-Tier Protobuf Emission (`CompileIR`)

Pass 3 builds `[]*schema.XDSMessage` along with a `ProvenanceTable` recording `(ProtoPath → diag.Span)` for every emitted message and field.

#### 2.5.1 Deterministic `google.protobuf.Any` Packing Helper

Every `Any` packed by Tier 1 or Tier 2 uses a single shared helper:

```go
func packAnyDeterministic(msg proto.Message, typeURL string) (*anypb.Any, error) {
    raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(msg)
    if err != nil {
        return nil, err
    }
    return &anypb.Any{
        TypeUrl: typeURL, // Preserves custom domain prefix if present, else "type.googleapis.com/<full_name>"
        Value:   raw,
    }, nil
}
```

Using `proto.MarshalOptions{Deterministic: true}` ensures identical `Any.Value` wire bytes across runs, satisfying ADR-005 Invariant 3 even before JSON/YAML serialization.

#### 2.5.2 Tier-1 Desugaring (`emit_tier1.go`)

Tier-1 emitters construct concrete `go-control-plane` v3 structs directly (`*bootstrapv3.Bootstrap`, `*listenerv3.Listener`, `*hcmv3.HttpConnectionManager`, `*routev3.RouteConfiguration`, `*clusterv3.Cluster`, `*endpointv3.ClusterLoadAssignment`, `*tlsv3.Secret`, etc.).

Key invariants enforced in `emit_tier1.go`:

1. **Recursive Populated Field Tracking (for Tier-3 `raw {}` Collision & Submessage Merge)**:
   - Every Tier-1 emitter returns both the constructed `proto.Message` and a recursive `populatedTree` tracker recording leaf/repeated/wrapper field numbers (`map[protoreflect.FieldNumber]diag.Span`), populated map keys (`map[protoreflect.FieldNumber]map[string]diag.Span`), active `oneof`s (`map[protoreflect.Name]diag.Span`), and child `populatedTree` nodes for partially populated message-typed children (e.g., `common_tls_context` inside `tls {}`, `endpoint` inside `endpoint {}`, `header` inside `header {}`).
   - Immediately after constructing a Tier-1 struct, `applyPassthrough(msg, spec.Passthrough, populatedTree, protoPath, ctx)` applies `raw {}` and `unknown_fields {}` for that exact message. Because `ir.Passthrough` is embedded in **every** Tier-1 `*Spec` struct, `raw {}` and `unknown_fields {}` work uniformly at every nesting depth (`bootstrap`, `listener`, `filter_chain`, `http_connection_manager`, `virtual_host`, `route`, `tls`, `cluster`, `health_check`, `endpoints`, `locality`, `endpoint`, `secret`, etc.).

2. **Non-Default Envoy Filter & Transport Socket Name Overrides**:
   - Each Tier-1 shorthand has a canonical Envoy v3 name obtained via `reg.CanonicalFilterName(typeURL)`:
     - `http_connection_manager` → `"envoy.filters.network.http_connection_manager"`
     - `tcp_proxy` → `"envoy.filters.network.tcp_proxy"`
     - `tls` → `"envoy.transport_sockets.tls"`
     - `router` → `"envoy.filters.http.router"`
     - `listener_filter "tls_inspector"` → `"envoy.filters.listener.tls_inspector"`
     - `access_log "file"` → `"envoy.access_loggers.file"`
     - `access_log "stdout"` → `"envoy.access_loggers.stdout"`
   - If the IR node specifies an explicit non-empty name field (`ListenerFilterSpec.FilterName`, `NetworkFilterSpec.FilterName`, `HttpConnectionManagerSpec.FilterName`, `HttpFilterSpec.FilterName`, `AccessLogSpec.Name`, or `TransportSocketSpec.SocketName` — e.g., legacy `"envoy.http_connection_manager"` emitted by Component 4 during decompilation of legacy configs), the emitter uses that exact name verbatim instead of the canonical default (ADR-005 Invariant 4).

3. **Proto3 Wrapper Types & Empty Submessages**:
   - Wrapper fields on IR specs are pointer types (`*bool`, `*uint32`, `*int32`, `*float64`, `*string`).
     - `nil` → proto wrapper field remains `nil` (omitted).
     - Non-nil pointer to zero/false (e.g., `*bool(false)` on `use_remote_address`, `*uint32(0)` on `max_connections`) → allocates `&wrapperspb.BoolValue{Value: false}` / `&wrapperspb.UInt32Value{Value: 0}`.
   - Empty submessage blocks (e.g., `listener_filter "tls_inspector" {}`, `router {}`, `http {}`, `tcp {}`, `circuit_breakers { default {} }`) always allocate a non-nil empty concrete proto struct and pack it (e.g., `packAnyDeterministic(&routerv3.Router{}, ...)`), never collapsing it to `nil`.

4. **Strict Declaration Order Across Mixed Tiers**:
   - Inside `filter_chain`, the `Filters` slice preserves the exact declaration order of `http_connection_manager`, `tcp_proxy`, and generic `network_filter "<name>" { typed | any | any_raw }`.
   - Inside `http_connection_manager.http_filters`, the `HttpFilters` slice preserves the exact declaration order of Tier-1 shorthands (`router`, `cors`, `rbac`, `ext_authz`, `jwt_authn`, `local_ratelimit`, `lua`, `compressor`, `fault`, `health_check`, `grpc_web`), Tier-2 `filter "<name>" { typed ... }`, and Tier-3 `filter "<name>" { any ... | any_raw ... }`.

5. **Tier-1 Shorthand Mapping Reference (Core Examples)**:

| ELL Tier-1 Construct | Concrete `go-control-plane` v3 Target |
|---|---|
| `listener_filter "tls_inspector" {}` | `listenerv3.ListenerFilter{Name: "envoy.filters.listener.tls_inspector", ConfigType: TypedConfig(Any(TlsInspector{}))}` |
| `access_log "file" { path = "/dev/stdout" }` | `accesslogv3.AccessLog{Name: "envoy.access_loggers.file", ConfigType: TypedConfig(Any(FileAccessLog{Path: "/dev/stdout"}))}` |
| `access_log "stdout" {}` | `accesslogv3.AccessLog{Name: "envoy.access_loggers.stdout", ConfigType: TypedConfig(Any(StdoutAccessLog{}))}` |
| `route.match { exact = "/healthz" }` | `routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Path{Path: "/healthz"}}` |
| `route.direct_response { status = 200 body = inline("ok\n") }` | `routev3.DirectResponseAction{Status: 200, Body: &corev3.DataSource{Specifier: &corev3.DataSource_InlineString{InlineString: "ok\n"}}}` |
| `cluster.per_connection_buffer_limit = 64KiB` | `clusterv3.Cluster.PerConnectionBufferLimitBytes = wrapperspb.UInt32(65536)` |
| `cluster.circuit_breakers { default { max_connections = 0 } }` | `clusterv3.CircuitBreakers{Thresholds: []*Thresholds{{Priority: corev3.RoutingPriority_DEFAULT, MaxConnections: wrapperspb.UInt32(0)}}}` |
| `cluster.endpoints { locality { ... endpoint "10.0.1.10:8080" { weight = 1 } } }` | `endpointv3.ClusterLoadAssignment{ClusterName: clusterName, Endpoints: []*LocalityLbEndpoints{{Locality: ..., LbEndpoints: ...}}}` |

#### 2.5.3 Tier-2 Schema-Driven Construction (`emit_tier2.go`)

`emitTypedMessage(tm *ir.TypedMessage, protoPath string)` constructs any registered Envoy v3 or dynamically loaded `--descriptor-set` protobuf message via `protoreflect`:

1. **Descriptor & Instance Resolution**:
   - Normalize `tm.TypeURL` via `reg.NormalizeTypeURL(tm.TypeURL)`.
   - Look up `mt, ok := reg.FindMessageByURL(normURL)`. If `!ok`, emit `E3010` (`unregistered protobuf type "<normURL>" in typed block; provide --descriptor-set or use an any escape block`).
   - Allocate `msg := mt.New()`. Note that for compiled-in Envoy v3 types this returns a concrete `go-control-plane` struct's `protoreflect.Message` (so PGV `ValidateAll()` works on Tier-2 Envoy filters like `Buffer`!); for `--descriptor-set` types this returns a `*dynamicpb.Message`.

2. **Field-by-Field Reflection Assignment**:
   - For each `entry` in `tm.Fields`:
     - Look up `fd := msg.Descriptor().Fields().ByName(protoreflect.Name(entry.Name))`. If `fd == nil`, emit `E3005` (with nearest field-name hint).
     - If `fd.Options()` marks the field deprecated (`descriptorpb.FieldOptions.GetDeprecated()`), emit `W3003`.
     - If `fd.ContainingOneof() != nil` and another field in the same `oneof` was already set in `tm.Fields`, emit `E3016`.
     - Dispatch by `fd.Cardinality()` and `fd.Kind()`:
       - **Scalar kinds** (`Bool`, `Int32`/`Sint32`/`Sfixed32`, `Int64`/`Sint64`/`Sfixed64`, `Uint32`/`Fixed32`, `Uint64`/`Fixed64`, `Float`, `Double`, `String`, `Bytes`):
         - Byte-size literals (`ir.ByteSizeValue`) are accepted on **any** signed/unsigned integer field (checked against target bit width, `E3007` on overflow).
         - `Bytes` fields accept base64 string literals (`E3011` on invalid base64).
       - **Enum kind** (`protoreflect.EnumKind`):
         - Accepts bare enum identifier (`V4_ONLY`) or quoted enum name (`"V4_ONLY"`) resolved via `fd.Enum().Values().ByName(...)`.
         - Accepts unknown-enum constructor `enum(99)` → `protoreflect.EnumNumber(99)` (preserving forward-compatible enum values losslessly).
         - Unrecognized enum name emits `E3006` listing valid enum value names.
       - **Well-Known Message Kinds** (detected by `fd.Message().FullName()`):
         - `google.protobuf.BoolValue`, `UInt32Value`, `Int32Value`, `UInt64Value`, `Int64Value`, `FloatValue`, `DoubleValue`, `StringValue`, `BytesValue`: Automatically wraps the ELL scalar or byte-size literal (e.g., `max_request_bytes = 1MiB` → `wrapperspb.UInt32(1048576)`) into the wrapper submessage! Also accepts explicit `{ value = ... }` block/object form.
         - `google.protobuf.Duration`: Accepts `ir.DurationValue` → allocates `durationpb.Duration{Seconds, Nanos}`.
         - `google.protobuf.Timestamp`: Accepts RFC 3339 string → `timestamppb.Timestamp`.
         - `google.protobuf.Empty`: Accepts empty block `{}` or empty object `{}` → allocates empty submessage.
         - `google.protobuf.Struct` / `google.protobuf.Value` / `google.protobuf.ListValue`: Recursively lowers ELL objects, lists, strings, numbers, booleans, and `null` directly into `structpb.*` messages.
         - **`xds.type.v3.TypedStruct` and `udpa.type.v1.TypedStruct`**: Treated strictly as **registered Tier-2 protobuf messages** via normal `protoreflect` field assignment (`type_url` string + `value` `google.protobuf.Struct`). They are NEVER conflated with or rewritten into Tier-3 `any` overlays (ADR-003).
         - **`google.protobuf.Any`**: Accepts three nested IR forms (originating either from child blocks or from `*syntax.InlineBlockExpr` in attribute, list, or map-value positions such as `map<string, google.protobuf.Any>` / `typed_per_filter_config` and `repeated google.protobuf.Any`):
           1. `*ir.TypedMessageValue` / `*ir.TypedMessage` (`typed "<url>" { ... }`): recursively calls `emitTypedMessage`, then packs via `packAnyDeterministic` (preserving any explicit custom domain prefix in `TypeURL`).
           2. `*ir.RawExtensionValue` / `*ir.RawExtension` with `ir.EncodingJSON` (`any "<url>" { ... }`): handled by Tier-3 overlay emitter (§2.5.4).
           3. `*ir.RawExtensionValue` / `*ir.RawExtension` with `ir.EncodingWireBytes` (`any_raw "<url>" { value_base64 = "..." }`): handled by Tier-3 wire-bytes emitter (§2.5.4).
       - **Generic Nested Message**: Recursively constructs nested `protoreflect.Message` (supporting nested `raw {}` and `unknown_fields {}`).
       - **Repeated Fields (`fd.IsList()`)**: Preserves exact declaration order from ELL list elements or repeated child blocks; records indexed `ProtoPath` (`field[0]`, `field[1]`, ...) in `ProvenanceTable`.
       - **Map Fields (`fd.IsMap()`)**: Iterates map entries in deterministic key order; converts ELL object string keys to protobuf map key types (`string`, `bool`, `int32`, `int64`, `uint32`, `uint64` — e.g., `"404"` → `uint32(404)` for `map<uint32, ...>`), emitting `E3006`/`E3007` on invalid key conversion.
3. **Nested `Passthrough`**: Applies `tm.Passthrough` (`raw {}` and `unknown_fields {}`) via §2.5.4, rejecting collisions with fields already set in `tm.Fields` (`E3008`).

#### 2.5.4 Tier-3 Escape Hatches (`emit_tier3.go`)

1. **`raw { ... }` Reflection Overlay & Recursive Non-Overlapping Submessage Merge**:
   - Operates on the target `protoreflect.Message` using the exact same field-value assignment engine as Tier-2 (`emit_tier2.go`), with strict collision and unknown-descriptor guards:
     - **Collision Guard & Recursive Submessage Merge (`E3008`)**: Before setting `fd`, inspect `populatedTree` for the current message:
       1. **`oneof` conflict**: If `oo := fd.ContainingOneof()` is non-nil and `populatedTree.oneofs[oo.Name()]` is already set to a *different* field in that `oneof` (or the same leaf field), emit `E3008` (`raw field "<name>" conflicts with Tier-1 oneof "<oo>" already populated at <prevSpan>`).
       2. **Leaf scalar / enum / wrapper / repeated field collision**: If `fd` is a scalar, enum, well-known wrapper/duration/timestamp/`Any`, or repeated list field and `populatedTree.fields[fd.Number()]` is already set by Tier-1 sugar (or earlier in `raw {}`), emit `E3008` (`raw field "<name>" collides with Tier-1 field already set at <prevSpan>`) and **never** silently overwrite.
       3. **Map field collision**: If `fd.IsMap()` and a map key `k` already exists in `populatedTree.mapKeys[fd.Number()][k]`, emit `E3008` for that colliding key; non-overlapping map keys merge cleanly into the protobuf map.
       4. **Non-overlapping message-typed child merge**: If `fd` is a singular non-well-known message field (e.g., `common_tls_context` inside `tls {}`, `endpoint` inside `endpoint {}`, `header` inside `header {}`) already partially populated by Tier-1 sugar, obtain the existing mutable child `protoreflect.Message` (`msg.Mutable(fd).Message()`) and **recursively merge** only non-overlapping child fields from the `raw {}` object/block against `populatedTree.children[fd.Number()]` — still raising `E3008` on any inner leaf, repeated, map-key, or `oneof` collision.
     - **Unknown Descriptor Field Guard (`E3009`)**: If `msg.Descriptor().Fields().ByName(protoreflect.Name(entry.Name)) == nil`:
       - When `opts.AllowUnknownRawFields == false` (default): emit `E3009` (`unknown protobuf field "<name>" on <full_name>; load a --descriptor-set defining it or check field spelling`).
       - When `opts.AllowUnknownRawFields == true`: emit warning `W3004` (`unknown raw field "<name>" on <full_name> has no descriptor field number and will be omitted from serialized output`) and continue without error. (Because protobuf reflection requires a field descriptor to assign wire numbers/types, providing `--descriptor-set` is required for unknown fields to appear on the wire.)

2. **`any "<type_url>" { ... }` (Structured Unregistered `Any`)**:
   - Normalize URL via `normURL := reg.NormalizeTypeURL(ext.TypeURL)`: if `ext.TypeURL` already includes a custom domain prefix (contains `"/"`, e.g., `type.googleprod.com/acme.v1.Audit` or `types.example.com/foo.Bar`), **preserve that exact custom domain prefix verbatim**; only prepend `"type.googleapis.com/"` when no domain prefix is present.
   - **Case A — Type IS registered in `opts.Registry`** (e.g., user later supplied a `--descriptor-set` defining the custom filter):
     - Emit informational diagnostic `I3002` (`type "<normURL>" is now registered; compiling via Tier-2 schema reflection (consider replacing 'any' with 'typed')`) and delegate to Tier-2 `emitTypedMessage` + `packAnyDeterministic` (preserving `normURL`) so the resulting `Any` has valid binary wire bytes and passes `PureProtos()`.
   - **Case B — Type is NOT registered in `opts.Registry`**:
     - If `!opts.AllowUnresolved`: emit `E3010` (`unregistered @type "<normURL>" disallowed when AllowUnresolved is false`).
     - Otherwise:
       1. Place placeholder `&anypb.Any{TypeUrl: normURL, Value: nil}` into the protobuf `Any` field slot so `XDSMessage.Message` remains 100% valid for `proto.Marshal` and PGV validation (ADR-003, §4.3).
       2. Deterministically serialize `ext.JSONFields` into canonical JSON object bytes (`RawJSON`, with map/object keys sorted lexicographically and exact `int64`/`uint64` lexical formatting, excluding `"@type"`).
       3. Append `schema.UnregisteredAnyOverlay{ProtoPath: currentProtoPath, TypeURL: normURL, RawJSON: rawJSON}` to the current `schema.XDSMessage.UnregisteredAnys`.

3. **`any_raw "<type_url>" { value_base64 = "..." }` (Binary Unregistered `Any`)**:
   - Normalize URL via `normURL := reg.NormalizeTypeURL(ext.TypeURL)` (preserving custom non-`type.googleapis.com` domain prefixes verbatim).
   - Place `&anypb.Any{TypeUrl: normURL, Value: bytes.Clone(ext.RawBytes)}` directly onto the protobuf `Any` field slot.
   - Record `(currentProtoPath, normURL, ext.Span)` in the emitter's `unregisteredRawAnys` list when `!reg.FindMessageByURL(normURL)` so Pass 4 can enforce `E3012` when JSON/YAML serialization is active (`!opts.SkipEncode`).

4. **`unknown_fields { ... }` Wire-Byte Attachment**:
   - If `len(pt.UnknownFields) > 0`:
     - Allocate `var buf []byte`.
     - For each `uf` in `pt.UnknownFields` (preserving exact order and duplicate field numbers):
       - Re-verify `protowire.ConsumeFieldValue(protowire.Number(uf.Number), protowire.Type(uf.WireType), uf.Data) == len(uf.Data)` (`E3011` on malformed direct-IR callers via `CompileIR`).
       - Emit `buf = protowire.AppendTag(buf, protowire.Number(uf.Number), protowire.Type(uf.WireType))` followed directly by `buf = append(buf, uf.Data...)`.
       - Because `ir.UnknownField.Data` stores the exact post-tag wire-value bytes returned by `protowire.ConsumeFieldValue` (`SPEC.md` §4.3), this uniformly handles all 5 valid protobuf wire types (`0` Varint, `1` Fixed64, `2` length-prefixed Bytes including its length prefix, `3` StartGroup..EndGroup, and `5` Fixed32) with zero special-casing or double length-prefixing.
     - Attach via `msg.SetUnknown(append(msg.GetUnknown(), buf...))`.

---

### 2.6 Pass 4: Static xDS Validation & Deterministic Serialization

#### 2.6.1 Recursive Static Validation (`validate.go`)
When `opts.ValidateProto == true`:
1. **Concrete `go-control-plane` Protos (PGV `ValidateAll()`)**:
   - Every root envelope `env.Message` is checked for `interface{ ValidateAll() error }` (falling back to `interface{ Validate() error }` if a message only generates single-error validation).
   - **Critical Envoy Detail — Recursive `Any` Unpacking**: Generated PGV `ValidateAll()` on `go-control-plane` messages validates only the `google.protobuf.Any` wrapper itself, **not** the serialized message inside `Any.Value`. Therefore, `validate.go` recursively walks `protoreflect.Message` fields to locate every populated `google.protobuf.Any` slot:
     - Skips placeholder `Any` slots belonging to `UnregisteredAnys` (their `Value` is intentionally `nil`).
     - Skips unregistered `any_raw` slots (no descriptor available).
     - For every registered `Any`, unmarshals `Any.Value` into its concrete Go type via `opts.Registry.FindMessageByURL` and recursively runs `ValidateAll()` with the inner path prefixed by the parent `Any`'s `ProtoPath` (e.g., `static_resources.listeners[0].filter_chains[0].filters[0].typed_config.stat_prefix`).
2. **Dynamic `--descriptor-set` Messages (`dynamicpb.Message`)**:
   - Because `dynamicpb.Message` lacks generated Go `ValidateAll()` methods:
     - If the descriptor carries `buf.validate` (protovalidate) rule extensions and the `protovalidate` engine is enabled, run `protovalidate.Validate(dynMsg)` and report violations as `E3014`.
     - Otherwise, emit informational diagnostic `I3001` (once per unique `TypeURL` per compilation to avoid noise): `"static PGV validation skipped for dynamically loaded type <type_url>; use --validate-envoy for full Envoy validation"` (matching `SPEC.md` ADR-002).

#### 2.6.2 Proto-Path → ELL `diag.Span` Provenance Mapping (`provenance.go`)
During Pass 3, `ProvenanceTable` records a `map[string]diag.Span` mapping canonical dot/bracket proto paths (e.g., `static_resources.clusters[0].connect_timeout`) to their originating ELL `diag.Span`.

When PGV returns a `MultiError` or nested `ValidationError` (which reports PascalCase Go field names like `StaticResources.Clusters[0].ConnectTimeout` or `Field() string` + `Cause() error`):
1. `validate.go` recursively unwraps `AllErrors()` / `Cause()` and converts each step's Go field name to canonical proto `snake_case` using the `protoreflect.MessageDescriptor` at that nesting level (handling `oneof` wrappers and repeated indices `[i]` accurately).
2. `ProvenanceTable.Lookup(protoPath)` searches for:
   - Exact match on `protoPath`, else
   - Longest parent prefix match (stripping trailing `.field` or `[i]` segments until hitting the enclosing ELL block span, e.g., `static_resources.clusters[0]`).
3. Emits `diag.Diagnostic{Code: "E3014", Severity: diag.SeverityError, Message: reason, Span: span, ProtoPath: protoPath, Hint: actionableHint}`.

#### 2.6.3 `SkipEncode`, `any_raw` JSON/YAML Guard & Deterministic Wire Serialization
1. **Envelope Canonicalization**:
   - Sort `env.UnregisteredAnys` lexicographically by `ProtoPath` on every `*schema.XDSMessage` (always executed, even when `opts.SkipEncode == true`).
2. **`SkipEncode` Short-Circuit**:
   - When `opts.SkipEncode == true`: Pass 4 completes after static validation and envelope canonicalization, leaving `CompileResult.Output = nil` and skipping both `schema.EncodeWire` and the JSON/YAML `E3012` guard on `any_raw`. This allows `ell check`, `ell diff`, and binary conformance tests to build and validate full lossless `CompileResult.Envelopes` (including unregistered `any_raw` wire payloads) without JSON/YAML serialization overhead or false `E3012` errors.
3. **Unregistered `any_raw` Guard (`E3012`)** (when `!opts.SkipEncode`):
   - All six output `schema.WireFormat` values are JSON or YAML encodings. If any envelope contains an unregistered `any_raw` entry (its `TypeURL` is not in `opts.Registry`), emit `E3012` at the `any_raw` block's `diag.Span` (`cannot serialize unregistered any_raw "<type_url>" to <format>; provide --descriptor-set or set SkipEncode to inspect CompileResult.Envelopes directly`).
4. **Wire Emission** (when `!opts.SkipEncode`):
   - If zero `SeverityError` diagnostics exist across Passes 1–4, call `schema.EncodeWire(envelopes, opts.Format, opts.Registry)`.
   - Any unexpected error from `schema.EncodeWire` is wrapped into `E3015`.
   - `schema.EncodeWire` owns canonical `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}` formatting, root `"@type"` injection for `FormatResource*`, deterministic map key ordering, YAML emission, and post-`protojson` `UnregisteredAnyOverlay` splicing (`SPEC.md` §4.3).

---

## 3. Public Interfaces & Data Contracts

### 3.1 Exported Go API (`package compiler`)

The following public types and function signatures conform **verbatim** to `SPEC.md` §4.4:

```go
package compiler

import (
    "context"

    "github.com/envoy-little-lang/ell/internal/diag"
    "github.com/envoy-little-lang/ell/internal/ir"
    "github.com/envoy-little-lang/ell/internal/schema"
    "github.com/envoy-little-lang/ell/internal/syntax"
    "google.golang.org/protobuf/proto"
)

type CompileOptions struct {
    Registry              *schema.SchemaRegistry
    Format                schema.WireFormat // Output-capable WireFormat (default: schema.FormatBootstrapYAML; rejects FormatAuto/FormatConfigDump)
    Strict                bool              // Promote warnings (e.g., unresolved local cluster refs, W3005) to errors
    ValidateProto         bool              // Run PGV ValidateAll() / protovalidate checks (default: true)
    AllowUnresolved       bool              // Allow Tier-3 any blocks with unregistered @type URLs (default: true)
    AllowUnknownRawFields bool              // Allow raw {} field names absent from loaded descriptors (default: false)
    SkipEncode            bool              // Build and validate Envelopes without YAML/JSON wire serialization (avoids E3012 on any_raw for check/diff/binary tests)
}

type CompileResult struct {
    Format    schema.WireFormat
    Output    []byte
    Envelopes []*schema.XDSMessage // Lossless Envoy v3 envelopes (Bootstrap or typed resources + UnregisteredAnys)
    IR        *ir.IRDocument
}

// PureProtos returns plain proto.Message values when no UnregisteredAnys exist, or an error otherwise.
func (r *CompileResult) PureProtos() ([]proto.Message, error)

func LowerCST(files []*syntax.File, reg *schema.SchemaRegistry) (*ir.IRDocument, []diag.Diagnostic)
func CompileIR(ctx context.Context, doc *ir.IRDocument, opts CompileOptions) (*CompileResult, []diag.Diagnostic)
func Compile(ctx context.Context, files []*syntax.File, opts CompileOptions) (*CompileResult, []diag.Diagnostic)
```

#### Behavioral Contracts of Public Functions
- **`Compile(ctx, files, opts)`**: Convenience pipeline executing `LowerCST(files, reg)` followed by `CompileIR(ctx, doc, opts)`. Merges diagnostics from all passes in deterministic `(File, Start.Offset, Code)` order. If `LowerCST` emits `SeverityError`s, `CompileIR` still runs Pass 2/3 on non-corrupt IR nodes where safe to maximize diagnostic feedback, and suppresses `schema.EncodeWire` output whenever any `SeverityError` is present.
- **`LowerCST(files, reg)`**: Pure, deterministic lowering from CST to IR. If `reg == nil`, uses a concurrency-safe cached default `*schema.SchemaRegistry` (`schema.NewRegistry(schema.RegistryOptions{})`).
- **`CompileIR(ctx, doc, opts)`**: Checks `ctx.Err()` before each pass and per top-level resource. If `opts.Format == ""`, defaults to `schema.FormatBootstrapYAML`. If `opts.Registry == nil`, uses the cached default registry. When `opts.SkipEncode == true`, executes full semantic analysis, envelope construction, canonicalization, and PGV/`protovalidate` validation while leaving `CompileResult.Output = nil` and bypassing the JSON/YAML `E3012` guard on `any_raw` (used by `ell check`, `ell diff`, and binary conformance tests). Note that Go struct zero-value `CompileOptions{}` has `ValidateProto: false` and `AllowUnresolved: false`; CLI (`internal/cli`) and standard callers explicitly populate `ValidateProto: true, AllowUnresolved: true`.
- **`(r *CompileResult) PureProtos() ([]proto.Message, error)`**: Iterates `r.Envelopes`; if any envelope has `len(env.UnregisteredAnys) > 0`, returns `nil` and a descriptive error listing the offending `ProtoPath` and `TypeURL` (preventing callers from accidentally consuming placeholder `Any{Value: nil}` protos as complete protobufs). Otherwise returns a freshly allocated `[]proto.Message` of length `len(r.Envelopes)`.

### 3.2 Complete Diagnostic Code Catalog (`E3xxx` / `W3xxx` / `I3xxx`)

All compiler diagnostics reside strictly within the `3000`–`3999` namespace (`SPEC.md` §4.1):

| Code | Severity | Pass | Trigger Condition & Actionable Hint |
|---|---|---|---|
| `E3001` | Error | Pass 1 / 2 | Duplicate `bootstrap` block across input file(s) (including a top-level `typed` `Bootstrap` colliding with `bootstrap {}`). Hint cites first declaration span. |
| `E3002` | Error | Pass 1 / 2 | Duplicate non-empty `(ResourceKind, Name)` resource definition across or within input file(s). Hint cites prior definition span. |
| `E3003` | Error | Pass 1 | Unsupported `envoy_api` version (anything other than `"v3"`) or conflicting `envoy_api` directives across multiple files. |
| `E3004` | Error | Pass 2 | Top-level resource incompatible with target output format — specifically top-level `route_config` or `endpoints` (or equivalent `typed` resource) when compiling to `bootstrap-yaml`/`bootstrap-json`, or non-xDS-collection `typed` resource in `xds-snapshot-*`. Hint advises inlining or targeting `xds-snapshot-*` / `resource-*`. |
| `E3005` | Error | Pass 1 / 3 | Unknown block type, unknown attribute/field name, invalid block label arity, or duplicate single-valued attribute in a Tier-1 or Tier-2 block. |
| `E3006` | Error | Pass 1 / 2 / 3 | Type mismatch or malformed typed value (e.g., invalid address string, bare string on non-`DirectResponseAction.body` `DataSource`, unknown enum identifier, invalid map key conversion). |
| `E3007` | Error | Pass 1 / 2 / 3 | Semantic target-field range or overflow violation (e.g., `uint64` byte size overflowing a `uint32` wrapper like `per_connection_buffer_limit_bytes`, out-of-range port/status code, negative duration on non-negative Envoy fields, or out-of-range `ir.DurationValue` passed directly to `CompileIR` without the lexer; lexically malformed/overflowing literals are rejected earlier by Component 1 as `E1004` unparseable number, `E1005` invalid/out-of-range/sub-nanosecond duration, `E1006` invalid unit suffix, and `E1007` byte-size `uint64` overflow). |
| `E3008` | Error | Pass 3 | Tier-3 `raw {}` entry collides with a Tier-1-populated leaf scalar/enum/wrapper, repeated field, map key, or `oneof` branch (either at the root message or inside a recursively merged non-overlapping submessage). Never silently overwrites. |
| `E3009` | Error | Pass 3 | Unknown field name inside `raw {}` absent from the loaded protobuf descriptor (when `CompileOptions.AllowUnknownRawFields == false`). Hint suggests `--descriptor-set`. |
| `E3010` | Error | Pass 2 / 3 | Unregistered protobuf type URL in a `typed` block (always an error), or in a Tier-3 `any` block when `CompileOptions.AllowUnresolved == false`. |
| `E3011` | Error | Pass 1 / 3 | Invalid RFC 4648 base64 payload or invalid protobuf field number / wire type / payload framing in `inline_bytes(...)`, `any_raw`, `bytes` field, or `unknown_fields`. |
| `E3012` | Error | Pass 4 | Attempt to serialize an unregistered `any_raw` binary `Any` payload to a JSON/YAML output format (`!opts.SkipEncode`) without a `--descriptor-set` defining its type URL. |
| `E3013` | Error | Pass 2 | Unsupported or input-only `CompileOptions.Format` (e.g., `FormatAuto`, `FormatConfigDump`, or unknown string). |
| `E3014` | Error | Pass 4 | Envoy xDS static validation failure from PGV `ValidateAll()` or `protovalidate`, carrying canonical `ProtoPath` and mapped ELL `Span`. |
| `E3015` | Error | Pass 3 / 4 | Internal protobuf `Any` marshaling failure or wire encoding error returned by `schema.EncodeWire`. |
| `E3016` | Error | Pass 1 / 2 / 3 | Mutual-exclusivity (`oneof`) conflict within a Tier-1 or Tier-2 block (e.g., both `forward` and `direct_response`, both `route_config` and `rds`, or two branches of the same proto `oneof`). |
| `E3017` | Error | Pass 2 | Missing structurally required Tier-1 attribute or sub-block (e.g., `listener` without `address`, `http_connection_manager` without `stat_prefix`, `health_check` without a checker variant). |
| `W3001` | Warning* | Pass 2 | Unresolved local cluster / route / endpoint / secret reference (e.g., `forward.cluster` not declared locally in a static config). *Promoted to `SeverityError` under `CompileOptions.Strict`.* |
| `W3002` | Warning* | Pass 2 | Duplicate HTTP filter or virtual host name in the same parent, or `router` filter positioned before non-terminal HTTP filters. *Promoted under `Strict`.* |
| `W3003` | Warning* | Pass 3 | Deprecated Envoy v3 protobuf field referenced in a `typed` or `raw {}` block (detected from protobuf `FieldOptions.deprecated`). *Promoted under `Strict`.* |
| `W3004` | Warning* | Pass 3 | Unknown field in `raw {}` omitted from output because `AllowUnknownRawFields` is enabled and no descriptor defines its wire field number. *Promoted under `Strict`.* |
| `W3005` | Warning* | Pass 2 | Top-level `bootstrap` block (or top-level `typed` `Bootstrap`) ignored when compiling to `xds-snapshot-yaml` or `xds-snapshot-json`. *Promoted to `SeverityError` under `CompileOptions.Strict`.* |
| `I3001` | Info | Pass 4 | Static PGV `ValidateAll()` skipped for a dynamically loaded `--descriptor-set` `dynamicpb.Message` type lacking `buf.validate` rules (emitted once per unique `TypeURL`). |
| `I3002` | Info | Pass 3 | A Tier-3 `any "<type_url>"` block matched a registered descriptor in `SchemaRegistry` and was compiled via Tier-2 schema reflection; suggests migrating to `typed`. |
| `I3003` | Info | Pass 2 | Cluster reference is not declared statically, but `bootstrap.dynamic_resources.cds_config` is configured so the cluster is expected dynamically via CDS (never promoted under `Strict`). |

---

## 4. Bidirectional Translation Walkthrough (Canonical Example)

This section traces the forward compilation of `gateway.ell` (`SPEC.md` §5.1) through all four passes using `CompileOptions{Registry: reg, Format: schema.FormatBootstrapYAML, ValidateProto: true, AllowUnresolved: true}`.

### 4.1 Pass 1 Output (`LowerCST` → `*ir.IRDocument`)

`LowerCST` lowers the parsed `*syntax.File` into an `*ir.IRDocument` (spans abbreviated):

```go
&ir.IRDocument{
    APIVersion: "v3",
    Bootstrap: &ir.BootstrapNode{
        Node:  &ir.NodeSpec{ID: "edge-proxy-1", Cluster: "edge-gateway"},
        Admin: &ir.AdminSpec{Address: &ir.AddressSpec{Kind: ir.AddressSocket, IP: "127.0.0.1", Port: 9901, HasPort: true}},
    },
    Resources: []*ir.ResourceNode{
        {
            Kind: ir.KindListener,
            Name: "https_ingress",
            Spec: &ir.ListenerSpec{
                Address: &ir.AddressSpec{Kind: ir.AddressSocket, IP: "0.0.0.0", Port: 8443, HasPort: true},
                ListenerFilters: []*ir.ListenerFilterSpec{
                    {ShortName: "tls_inspector", HasEmptyConfig: true},
                },
                FilterChains: []*ir.FilterChainSpec{{
                    Match: &ir.FilterChainMatchSpec{ServerNames: []string{"api.example.com"}},
                    TransportSocket: &ir.TransportSocketSpec{
                        TLS: &ir.TlsContextSpec{
                            IsDownstream: true,
                            Certificates: []*ir.TlsCertificateSpec{{
                                Chain:      &ir.DataSource{Kind: ir.DataSourceFilename, Value: "/etc/envoy/certs/api.crt"},
                                PrivateKey: &ir.DataSource{Kind: ir.DataSourceFilename, Value: "/etc/envoy/certs/api.key"},
                            }},
                            ALPNProtocols: []string{"h2", "http/1.1"},
                            MinVersion:    "TLSv1_2",
                        },
                    },
                    Filters: []*ir.NetworkFilterSpec{{
                        Kind: ir.NetworkFilterHCM,
                        HCM: &ir.HttpConnectionManagerSpec{
                            StatPrefix:        "ingress_http",
                            UseRemoteAddress:  ptr(false), // Explicit wrapper false preserved
                            StreamIdleTimeout: &ir.DurationValue{Seconds: 30},
                            AccessLogs: []*ir.AccessLogSpec{
                                {ShortName: "file", Path: "/dev/stdout"},
                            },
                            RouteConfig: &ir.RouteConfigSpec{
                                Name: "local_routes",
                                VirtualHosts: []*ir.VirtualHostSpec{{
                                    Name:    "api_vhost",
                                    Domains: []string{"api.example.com"},
                                    Routes: []*ir.RouteSpec{
                                        {
                                            Match:      &ir.RouteMatchSpec{PathKind: ir.PathMatchPrefix, PathValue: "/v1/"},
                                            ActionKind: ir.RouteActionForward,
                                            Forward: &ir.ForwardActionSpec{
                                                Cluster: "backend_api",
                                                Timeout: &ir.DurationValue{Seconds: 5},
                                                RetryPolicy: &ir.RetryPolicySpec{
                                                    RetryOnRaw:    "5xx,reset",
                                                    RetryOnTokens: []string{"5xx", "reset"},
                                                    UseListForm:   true,
                                                    NumRetries:    ptr(uint32(3)),
                                                },
                                            },
                                            RequestHeaders: &ir.HeaderMutationsSpec{
                                                UseShorthand: true,
                                                Options: []*ir.HeaderValueOptionSpec{
                                                    {Key: "x-gateway", Value: "ell", AppendAction: "APPEND_IF_EXISTS_OR_ADD"},
                                                },
                                            },
                                        },
                                        {
                                            Match:      &ir.RouteMatchSpec{PathKind: ir.PathMatchExact, PathValue: "/healthz"},
                                            ActionKind: ir.RouteActionDirectResponse,
                                            DirectResponse: &ir.DirectResponseSpec{
                                                Status: 200,
                                                Body:   &ir.DataSource{Kind: ir.DataSourceInlineString, Value: "ok\n"},
                                            },
                                        },
                                    },
                                }},
                            },
                            HttpFilters: []*ir.HttpFilterSpec{
                                { // Tier 2:
                                    FilterName: "envoy.filters.http.buffer",
                                    Typed: &ir.TypedMessage{
                                        TypeURL: "type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer",
                                        Fields: []ir.FieldEntry{
                                            {Name: "max_request_bytes", Value: &ir.ByteSizeValue{Bytes: 1048576, Raw: "1MiB"}},
                                        },
                                    },
                                },
                                { // Tier 3:
                                    FilterName: "acme.filters.http.audit",
                                    Raw: &ir.RawExtension{
                                        TypeURL:  "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig",
                                        Encoding: ir.EncodingJSON,
                                        JSONFields: []ir.FieldEntry{
                                            {Name: "mode", Value: &ir.StringValue{Val: "STRICT"}},
                                            {Name: "sample_rate", Value: &ir.IntValue{Val: 100}},
                                        },
                                    },
                                },
                                { // Tier 1:
                                    ShortName:      "router",
                                    HasEmptyConfig: true,
                                },
                            },
                        },
                    }},
                }},
            },
        },
        {
            Kind: ir.KindCluster,
            Name: "backend_api",
            Spec: &ir.ClusterSpec{
                DiscoveryType:            "STRICT_DNS",
                ConnectTimeout:           &ir.DurationValue{Seconds: 2},
                LbPolicy:                 "LEAST_REQUEST",
                PerConnectionBufferLimit: ptr(uint32(65536)), // 64KiB
                CircuitBreakers: &ir.CircuitBreakersSpec{
                    Thresholds: []*ir.CircuitBreakerThresholdSpec{
                        {Priority: "DEFAULT", MaxConnections: ptr(uint32(0))},
                    },
                },
                HealthChecks: []*ir.HealthCheckSpec{{
                    Interval:           &ir.DurationValue{Seconds: 10},
                    Timeout:            &ir.DurationValue{Seconds: 2},
                    UnhealthyThreshold: ptr(uint32(3)),
                    HealthyThreshold:   ptr(uint32(1)),
                    Kind:               ir.HealthCheckHTTP,
                    HTTP:               &ir.HttpHealthCheckSpec{Path: "/healthz"},
                }},
                TransportSocket: &ir.TransportSocketSpec{
                    TLS: &ir.TlsContextSpec{
                        IsDownstream: false,
                        SNI:          "backend.internal",
                        Validation: &ir.ValidationContextSpec{
                            TrustedCA: &ir.DataSource{Kind: ir.DataSourceFilename, Value: "/etc/ssl/certs/ca.pem"},
                        },
                    },
                },
                Endpoints: &ir.EndpointsSpec{
                    ClusterName: "backend_api",
                    Localities: []*ir.LocalityEndpointsSpec{{
                        Region: "us-west-2",
                        Zone:   "us-west-2a",
                        Endpoints: []*ir.EndpointSpec{
                            {Address: &ir.AddressSpec{Kind: ir.AddressSocket, IP: "10.0.1.10", Port: 8080, HasPort: true}, Weight: ptr(uint32(1))},
                            {Address: &ir.AddressSpec{Kind: ir.AddressSocket, IP: "10.0.1.11", Port: 8080, HasPort: true}, Weight: ptr(uint32(2))},
                        },
                    }},
                },
                Passthrough: ir.Passthrough{
                    RawFields: []ir.FieldEntry{
                        {Name: "dns_lookup_family", Value: &ir.StringValue{Val: "V4_ONLY"}},
                    },
                },
            },
        },
    },
}
```

### 4.2 Pass 2 Execution (`sema`)

1. Target format `bootstrap-yaml` validated: `bootstrap` populates root, `listener "https_ingress"` populates `static_resources.listeners[0]`, `cluster "backend_api"` populates `static_resources.clusters[0]`. No disallowed top-level `route_config` or `endpoints` (`E3004` clean).
2. Local cluster symbol table = `{"backend_api"}`. Route `forward.cluster = "backend_api"` resolves cleanly (no `W3001`).
3. `oneof` checks pass: Route 0 has `prefix` + `forward`; Route 1 has `exact` + `direct_response`; HCM has inline `route_config` only; `health_check` has `http` only.
4. Bounds checks pass: `64KiB` (`65536`) and `1MiB` (`1048576`) fit in `uint32`; `max_connections = 0` fits in `uint32`; durations `30s`, `5s`, `2s`, `10s` valid.

### 4.3 Pass 3 Execution (`emit`)

1. **Tier-1 Desugaring**:
   - `listener_filter "tls_inspector" {}` → `&listenerv3.ListenerFilter{Name: "envoy.filters.listener.tls_inspector", ConfigType: TypedConfig(Any(TlsInspector{}))}`.
   - `use_remote_address = false` → `hcm.UseRemoteAddress = wrapperspb.Bool(false)` (non-nil).
   - `access_log "file" { path = "/dev/stdout" }` → `AccessLog{Name: "envoy.access_loggers.file", TypedConfig: Any(FileAccessLog{Path: "/dev/stdout"})}`.
   - `direct_response { status = 200 body = inline("ok\n") }` → `DirectResponseAction{Status: 200, Body: &corev3.DataSource{Specifier: &corev3.DataSource_InlineString{InlineString: "ok\n"}}}`.
   - `router {}` → `HttpFilter{Name: "envoy.filters.http.router", TypedConfig: Any(Router{})}`.
   - `max_connections = 0` → `Thresholds{Priority: RoutingPriority_DEFAULT, MaxConnections: wrapperspb.UInt32(0)}`.
   - `per_connection_buffer_limit = 64KiB` → `Cluster.PerConnectionBufferLimitBytes = wrapperspb.UInt32(65536)`.
   - Inline `endpoints` sets `LoadAssignment.ClusterName = "backend_api"` automatically from the enclosing cluster's name.
2. **Tier-2 Reflection**:
   - `typed "envoy.extensions.filters.http.buffer.v3.Buffer"` resolves in `SchemaRegistry` to `*bufferv3.Buffer`. Field `max_request_bytes` is a `google.protobuf.UInt32Value` wrapper; `ByteSizeValue(1048576)` unwraps into `wrapperspb.UInt32(1048576)` and packs deterministically into `Any`.
3. **Tier-3 Overlay & `raw {}`**:
   - `any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"` is not registered in `SchemaRegistry` (`AllowUnresolved == true`):
     - Proto slot receives placeholder `&anypb.Any{TypeUrl: "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig", Value: nil}`.
     - `UnregisteredAnys` receives:
       ```go
       schema.UnregisteredAnyOverlay{
           ProtoPath: "static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config",
           TypeURL:   "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig",
           RawJSON:   json.RawMessage(`{"mode":"STRICT","sample_rate":100}`),
       }
       ```
   - `raw { dns_lookup_family = "V4_ONLY" }` on `Cluster`:
     - Collision check: `dns_lookup_family` (field #16) is NOT in `populatedTree.fields` (`E3008` clean).
     - Descriptor lookup: `Cluster.dns_lookup_family` is enum `Cluster_DnsLookupFamily`; `"V4_ONLY"` resolves to `Cluster_V4_ONLY` (`1`) and is set via `protoreflect`.
4. **Sample `ProvenanceTable` Entries**:
   - `"static_resources.listeners[0].filter_chains[0].filters[0].typed_config.use_remote_address"` → `gateway.ell:37:7-37:31`
   - `"static_resources.clusters[0].per_connection_buffer_limit_bytes"` → `gateway.ell:106:3-106:37`
   - `"static_resources.clusters[0].dns_lookup_family"` → `gateway.ell:147:5-147:34`

### 4.4 Pass 4 Output (`Validate` + `schema.EncodeWire` → Envoy v3 Bootstrap YAML)

1. `ValidateAll()` runs on `*bootstrapv3.Bootstrap` and recursively unpacks and validates `TlsInspector`, `DownstreamTlsContext`, `HttpConnectionManager`, `FileAccessLog`, `Buffer`, `Router`, and `UpstreamTlsContext` (skipping the placeholder `AuditConfig` `Any`). All checks pass with zero diagnostics.
2. `schema.EncodeWire` marshals with `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}`, splices the `AuditConfig` `UnregisteredAnyOverlay` at its `ProtoPath`, and emits deterministic Envoy v3 Bootstrap YAML. Note two exact proto3 enum-default behaviors under `EmitUnpopulated: false`:
   - `Thresholds.priority` (`DEFAULT = 0`) and `HeaderValueOption.append_action` (`APPEND_IF_EXISTS_OR_ADD = 0`) are proto3 enum defaults and are omitted on wire; Component 4 (`Decompile`) lifts unset `append_action` directly back into `add { ... }`.
   - `Cluster.lb_policy = LEAST_REQUEST` is non-zero enum value `1`, so it is emitted explicitly and preserved verbatim through `D(C(gateway.ell))` (`SPEC.md` §5.2).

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
            server_names:
              - api.example.com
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
                alpn_protocols:
                  - h2
                  - http/1.1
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
                      domains:
                        - api.example.com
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
      per_connection_buffer_limit_bytes: 65536
      dns_lookup_family: V4_ONLY
      circuit_breakers:
        thresholds:
          - max_connections: 0
      health_checks:
        - timeout: 2s
          interval: 10s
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

When fed back into Component 4 (`ell decompile`), this YAML decompiles byte-for-byte back to `gateway.ell` (sans `#` comments, which are preserved by `--merge-comments`), upholding ADR-005 Invariants 1 and 2.

---

## 5. Round-Trip Fidelity, Edge Cases & Failure Modes

### 5.1 Determinism Guarantees (ADR-005 Invariant 3)
- **Zero Go map iteration nondeterminism**: Every internal map traversal (`seen`, `ProvenanceTable`, `raw` object fields, protobuf map entries, diagnostic sorting) sorts keys lexicographically before emission or iteration.
- **Deterministic `Any` marshaling**: All `Any.Value` payloads are serialized via `proto.MarshalOptions{Deterministic: true}`.
- **Repeated field order**: Declaration order is strictly preserved for all repeated Envoy fields (`listeners`, `listener_filters`, `filter_chains`, `filters`, `http_filters`, `virtual_hosts`, `routes`, `request_headers_to_add`, `clusters`, `endpoints`, `lb_endpoints`, `unknown_fields`).
- **Overlay order**: `XDSMessage.UnregisteredAnys` is sorted lexicographically by `ProtoPath`.

### 5.2 `raw {}` Collision & Non-Overlapping Submessage Merge Semantics
- **Leaf, repeated, map-key, and `oneof` collision (`E3008`)**: If Tier-1 sugar populated a leaf scalar, enum, well-known wrapper/duration/`Any`, repeated list field, specific map key, or `oneof` branch on message `M`, setting that same field, map key, or conflicting `oneof` branch inside `M`'s `raw {}` block ALWAYS emits `E3008` and **never** silently overwrites.
- **Recursive non-overlapping submessage merge**: When a Tier-1 block partially populates a singular message-typed child field (e.g., `common_tls_context` inside `tls {}`, `endpoint` inside `endpoint {}`, `header` inside `header {}`), placing non-overlapping sibling fields of that child message inside `raw {}` merges cleanly into the existing child `protoreflect.Message` while recursively tracking populated fields, map keys, and active `oneof`s — still emitting `E3008` on any inner leaf, repeated, map-key, or `oneof` collision (`SPEC.md` ADR-003, §5.2).
- **Unpopulated fields**: If a Tier-1-capable field was NOT set by Tier-1 sugar (e.g., `cluster` has no `tls {}` block), setting `transport_socket` inside `cluster`'s `raw {}` succeeds cleanly and preserves round-trip fidelity for non-standard shapes.
- **Non-overlapping map keys**: Setting distinct map keys in `raw {}` on a protobuf map field (e.g., an extra filter entry on a map partially populated by Tier-1) merges cleanly; colliding on the same map key emits `E3008`.

### 5.3 `any` vs `any_raw` vs `TypedStruct` Disambiguation
| Construct | Descriptor Loaded? | Protobuf `Any` Representation | `UnregisteredAnys` Overlay | JSON/YAML Serialization | Binary / Envelope Round-Trip |
|---|---|---|---|---|---|
| `typed "xds.type.v3.TypedStruct"` (or `udpa.type.v1.TypedStruct`) | Yes (built-in Tier-2) | Real `Any{TypeUrl: "...TypedStruct", Value: marshaled}` | None | Native `protojson` (`@type`, `type_url`, `value`) | Lossless |
| `typed "<registered>"` | Yes (built-in or `--descriptor-set`) | Real `Any{TypeUrl, Value: marshaled}` (custom domain prefix preserved if specified) | None | Native `protojson` | Lossless |
| `any "<unregistered>" { ... }` | No | Placeholder `Any{TypeUrl, Value: nil}` (custom domain prefix preserved verbatim) | `UnregisteredAnyOverlay{ProtoPath, TypeURL, RawJSON}` | Spliced cleanly by `schema.EncodeWire` | Lossless via `schema.XDSMessage` |
| `any_raw "<unregistered>" { value_base64 = "..." }` | No | Exact `Any{TypeUrl, Value: decodedBytes}` (custom domain prefix preserved verbatim) | None | **`E3012`** when `!opts.SkipEncode` (requires `--descriptor-set` for JSON/YAML); skipped when `opts.SkipEncode == true` | Lossless in `CompileResult.Envelopes` |
| `any_raw "<registered>" { value_base64 = "..." }` | Yes (via `--descriptor-set`) | Exact `Any{TypeUrl, Value: decodedBytes}` | None | Decoded & emitted cleanly by `protojson` via `reg.Resolver()` | Lossless |

### 5.4 Proto3 Presence, Wrapper Zero/False, Empty Submessages & Non-Canonical Names (ADR-005 Invariant 4)
- **Wrapper types**: `use_remote_address = false`, `max_connections = 0`, `weight = 0` allocate populated `wrapperspb.*` pointers; omitted attributes remain `nil`.
- **Proto3 non-optional scalar in `oneof`**: Explicitly setting a `oneof` branch to its zero value (e.g., `match { prefix = "" }` or `direct_response { status = 0 }`) sets the active `oneof` wrapper struct (`&routev3.RouteMatch_Prefix{Prefix: ""}`), preserving `oneof` branch presence in `protoreflect` and `protojson`.
- **Empty submessages**: Empty blocks (`tls_inspector {}`, `router {}`, `http {}`) always instantiate non-nil proto structs.
- **Non-canonical filter/socket names**: Explicit `filter_name = "..."` / `name = "..."` attributes override `SchemaRegistry.CanonicalFilterName(typeURL)` so legacy Envoy v3 configurations round-trip with identical `name` strings.
- **Zero proprietary xDS pollution**: ELL comments, spans, and source paths live solely in CST/IR/`ProvenanceTable` and are never written into compiled Envoy protobufs or YAML/JSON output.

### 5.5 Failure Modes & Partial Error Accumulation
- **Broken CST input**: If a caller passes a CST that had syntax errors (`*syntax.Block` with missing `RBrace` or `Invalid` tokens), Pass 1 skips invalid tokens safely without panicking and continues lowering sibling items.
- **Multi-error reporting**: Pass 1 lowers all files, Pass 2 checks all resources, Pass 3 emits all non-failing resources, and Pass 4 validates all emitted envelopes. Every diagnostic is sorted deterministically by `(Span.File, Span.Start.Offset, Code)` before returning.
- **Context cancellation**: Long compilations (e.g., 10,000+ routes) check `ctx.Err()` at pass boundaries and resource loop boundaries, returning cleanly without leaking goroutines (the compiler runs synchronously on the caller's goroutine with zero background goroutines).

---

## 6. Cross-Component Dependencies & Boundary Guarantees

### 6.1 Consumes From

| Upstream Component | Proposal | Consumed Symbols & Contracts | Boundary Guarantee |
|---|---|---|---|
| **Component 1** (`internal/syntax`) | [`01-syntax-parser-formatter.md`](01-syntax-parser-formatter.md) | `*syntax.File`, `syntax.Item`, `*syntax.Attribute`, `*syntax.Block`, `syntax.Expr` (`*LiteralExpr`, `*IdentExpr`, `*DurationExpr`, `*ByteSizeExpr`, `*ListExpr`, `*ObjectExpr`, `*CallExpr`, `*InlineBlockExpr`), `syntax.Token`, `NodeSpan()` | CST nodes are read-only inputs to `LowerCST`; Component 3 never mutates CST nodes or trivia. |
| **Component 2** (`internal/ir`, `internal/schema`, `internal/diag`) | [`02-ir-schema-registry.md`](02-ir-schema-registry.md) | `*ir.IRDocument`, `ir.ResourceNode`, `ir.ResourceKind`, `ir.Passthrough`, `ir.TypedMessage`, `ir.RawExtension`, `ir.UnknownField`, `ir.FieldEntry`, `ir.ParseDurationLiteral`, Tier-1 `*Spec` structs; `*schema.SchemaRegistry` (`Resolver`, `FindMessageByURL`, `FindMessageByName`, `IsByteSizeField`, `CanonicalFilterName`, `TypeURLForShortName`, `NormalizeTypeURL`), `schema.ParseByteSizeLiteral`, `schema.WireFormat`, `schema.XDSMessage`, `schema.UnregisteredAnyOverlay`, `schema.EncodeWire`; `diag.Diagnostic`, `diag.Span`, `diag.Severity` | Component 2 owns all IR struct layouts, `UnknownField.Data` (`protowire.ConsumeFieldValue`) wire-value encoding, registry tables, and wire JSON/YAML encoding + root `"@type"` injection + `UnregisteredAnyOverlay` splicing. Component 3 never performs raw YAML emission or ad-hoc `protojson` `Any` string hacking. |

### 6.2 Provides To

| Downstream Component | Proposal | Provided Symbols & Contracts | Boundary Guarantee |
|---|---|---|---|
| **Component 5** (`internal/cli`) | [`05-cli-tooling-ux.md`](05-cli-tooling-ux.md) | `compiler.Compile`, `compiler.CompileIR`, `compiler.LowerCST`, `compiler.CompileOptions` (including `SkipEncode`), `compiler.CompileResult`, `CompileResult.PureProtos()` | Drives `ell compile`, `ell check` (`SkipEncode: true`), and ELL-side compilation in `ell diff` (`SkipEncode: true`). Returns complete, source-located `[]diag.Diagnostic` (`E3xxx`/`W3xxx`/`I3xxx`) and pure Envoy YAML/JSON bytes ready for `stdout`, `-o`, or `envoy --mode validate`. |
| **Component 6** (`test/conformance`, `test/fuzz`) | [`06-verification-conformance.md`](06-verification-conformance.md) | `compiler.Compile`, `compiler.CompileIR`, `compiler.CompileOptions` (including `SkipEncode`), `CompileResult.Envelopes` (`[]*schema.XDSMessage`) | Feeds directly into `equiv.CompareEnvelopes` for `C(D(x)) ≡ x` conformance testing (including binary `any_raw` tests via `SkipEncode: true`) and fuzz targets without re-parsing serialized YAML/JSON. |

### 6.3 Acyclicity & Decoupling Guarantees
- `internal/compiler` has **zero Go import dependency** on `internal/decompiler` ([`04-reverse-decompiler.md`](04-reverse-decompiler.md)), `internal/cli` / `internal/envoyio` ([`05-cli-tooling-ux.md`](05-cli-tooling-ux.md)), or `internal/equiv` ([`06-verification-conformance.md`](06-verification-conformance.md)).
- Behavioral symmetry between Component 3 (`Compile`) and Component 4 (`Decompile`) is enforced exclusively through shared Component 2 IR/Schema contracts and verified independently by Component 6.

---

## 7. Testing, Performance & Verification Strategy

### 7.1 Unit & Golden Test Matrix (`internal/compiler/*_test.go`)

1. **Pass 1 Lowering Tests (`lower_test.go`)**:
   - Multi-file merging in argument order, `envoy_api` defaults and conflicts (`E3003`), duplicate `bootstrap` (`E3001`), duplicate `(Kind, Name)` (`E3002`), empty labels permitted.
   - `DataSource` constructors + `DirectResponseAction.body` bare-string shorthand + rejection on non-`body` fields (`E3006`).
   - Address shorthand (IPv4, IPv6 `[::1]:8080`, `unix:///...`) vs block form (UDP, `ipv4_compat`, `pipe.mode`, `envoy_internal`).
   - Header mutations (`add`, `set`, `remove`, ordered `header` blocks with duplicates) and `retry_on` list vs raw string.
   - Duration precision across ±10,000-year `durationpb` bounds and IEC/SI byte-size overflow (`E3007`).
   - `unknown_fields` base64/wire-type validation (`E3011`).
2. **Pass 2 Semantic Tests (`sema_test.go`)**:
   - Full target-format compatibility matrix across all 8 `schema.WireFormat` values (6 output formats + `E3013` on `FormatAuto` / `FormatConfigDump`).
   - Top-level `typed` routing for `Bootstrap`, `Listener`, `Cluster`, `Secret`, `RouteConfiguration`, `ClusterLoadAssignment`, and custom messages (`--no-sugar` round-trip).
   - Cross-reference warnings (`W3001`, `W3002`, `W3005`) both default and promoted under `Strict: true`.
   - Exhaustive `oneof` conflict tests (`E3016`) and required field tests (`E3017`).
3. **Pass 3 Three-Tier Emission Tests (`emit_test.go`)**:
   - Tier-1 wrapper zero/false (`use_remote_address = false`, `max_connections = 0`), empty submessage presence (`tls_inspector {}`, `router {}`), non-default `filter_name` overrides, mixed-tier `http_filters` / `filter_chain` ordering.
   - Tier-2 reflection on built-in Envoy extensions (`Buffer`, `TypedStruct`, `udpa.type.v1.TypedStruct`) and synthetic `--descriptor-set` `dynamicpb` messages (enums, `enum(99)`, `map<uint32, ...>`, `*syntax.InlineBlockExpr` in `map<string, Any>` / `repeated Any` / singular `Any`, durations, byte sizes).
   - Tier-3 `raw {}` at root and nested blocks, recursive non-overlapping submessage merge (e.g., `common_tls_context` inside `tls {}`, `endpoint` inside `endpoint {}`, `header` inside `header {}`), leaf/repeated/map-key/`oneof` collision rejection (`E3008`), unknown field rejection (`E3009`) vs `AllowUnknownRawFields` (`W3004`), `any` overlay creation with custom domain `TypeURL` preservation + `AllowUnresolved: false` (`E3010`) + registered upgrade (`I3002`), `any_raw` wire preservation + JSON/YAML rejection (`E3012`) vs `SkipEncode: true` bypass, and `unknown_fields` round-trip across all 5 wire types (`0`, `1`, `2`, `3`, `5`) via `proto.Marshal` / `proto.Unmarshal`.
4. **Pass 4 Validation & Provenance Tests (`validate_test.go`)**:
   - PGV `ValidateAll()` errors on root fields and deeply nested unpacked `Any` filters (e.g., negative `connect_timeout`, empty `stat_prefix`, invalid `max_request_bytes = 0` inside `typed "...Buffer"`), asserting exact `E3014`, canonical `ProtoPath`, and accurate line/column `Span`.
   - `I3001` emission for dynamic `--descriptor-set` `dynamicpb.Message`.
5. **Golden Output Tests (`testdata/golden/`)**:
   - Canonical `gateway.ell` compiled to `bootstrap-yaml` and `bootstrap-json`; snapshot fixtures compiled to `xds-snapshot-yaml` and `xds-snapshot-json`; mixed `/config_dump`-style fixtures compiled to `resource-yaml` and `resource-json`.
   - Byte-for-byte determinism test running `Compile` 50 times in parallel (`-race`) and verifying SHA-256 identity of `CompileResult.Output`.
6. **Live Envoy Oracle Verification**:
   - Integration test (run in CI alongside Component 6) compiling valid ELL fixtures (without unregistered `any` extensions) and executing `envoy --mode validate -c <compiled.yaml>` to confirm zero Envoy schema/PGV/semantic rejections.

### 7.2 Performance & Memory Budgets

| Workload | Latency Target (p95, single core) | Peak Heap Allocation Target |
|---|---|---|
| Canonical `gateway.ell` (~150 lines) | `< 5 ms` (warm `SchemaRegistry`) | `< 4 MiB` |
| Medium production config (20 listeners, 100 clusters, 500 routes) | `< 25 ms` | `< 16 MiB` |
| Large edge gateway (50 listeners, 250 clusters, 2,000 routes) | `< 100 ms` | `< 48 MiB` |
| Cold `SchemaRegistry` init (owned by Component 2, measured end-to-end) | `< 50 ms` | `< 32 MiB` |

Benchmarks (`BenchmarkCompileGateway`, `BenchmarkCompileLarge2000Routes`) run in CI to catch reflection-path allocation regressions.

### 7.3 Measurable Acceptance Criteria
- 100% of `E3001`–`E3017`, `W3001`–`W3005`, and `I3001`–`I3003` diagnostic codes have dedicated positive and negative unit tests verifying exact code, severity, `Span`, and `ProtoPath`.
- Canonical `gateway.ell` compiles to the exact Bootstrap YAML in §4.4 with zero diagnostics and passes `equiv.CompareEnvelopes` round-trip verification.
- Zero data races under `go test -race ./internal/compiler/...` and 100% deterministic output across repeated invocations.
- All golden fixtures without unregistered `any` payloads pass `envoy --mode validate`.

---

## 8. Open Risks & Future Extensions

### 8.1 Technical Risks & Mitigations

| Risk | Severity | Mitigation |
|---|---|---|
| **PGV (`protoc-gen-validate`) → `protovalidate` (CEL) migration in upstream Envoy** | High | Upstream `envoyproxy/go-control-plane` is progressively migrating constraints from PGV to `buf.validate` CEL rules. Pass 4 isolates validation behind a pluggable `validator` interface that runs both PGV `ValidateAll()` and `protovalidate` (when `buf.validate` options are present), allowing seamless transition without changing compiler contracts. |
| **PGV error path normalization fragility** | Medium | PGV's `ValidationError` uses Go PascalCase field names and varies slightly across `oneof` and map elements. `validate.go` resolves each path segment against `protoreflect.MessageDescriptor` (matching Go camelCase/proto snake_case unambiguously) and gracefully falls back to the nearest ancestor `ProtoPath` in `ProvenanceTable` rather than dropping spans. |
| **Reflection allocation overhead on very large Tier-2 configs** | Medium | Cache `protoreflect.MessageDescriptor` field lookup tables and wrapper-type checks per `SchemaRegistry` instance; keep Tier-1 hot paths on direct Go struct construction (zero reflection except when `Passthrough.RawFields` is non-empty). |
| **User confusion on `raw {}` collision (`E3008`)** | Low | Recursive non-overlapping submessage merge handles partially populated Tier-1 children (`common_tls_context`, `endpoint`, `header`) seamlessly; when an inner leaf, repeated field, map key, or `oneof` still collides, `E3008` hints cite the exact conflicting Tier-1 span so the user knows which attribute to remove. |
| **`any_raw` incompatibility with JSON/YAML targets (`E3012`)** | Low | Document clearly in `E3012` hint that supplying `--descriptor-set <types.pb>` unlocks lossless JSON/YAML emission for `any_raw` payloads, while `ell check`, `ell diff`, and Go library callers set `CompileOptions.SkipEncode = true` to inspect `CompileResult.Envelopes` directly without `E3012`. |

### 8.2 Clean Extension Hooks (Post-v1)

1. **Full `protovalidate` CEL Execution Engine**: Enable `buf.build/go/protovalidate` in `validate.go` for both built-in Envoy v3 protos and `--descriptor-set` `dynamicpb.Message` custom filters, upgrading `I3001` skips into real `E3014` CEL validations.
2. **Incremental Compilation & IDE/LSP Support**: Because Pass 1 (`LowerCST`) is pure per-file before merging and Pass 2/3 operate cleanly on `*ir.IRDocument` with full `ProvenanceTable` spans, an `ell lsp` language server can cache per-file lowered IR fragments and re-run Passes 2–4 incrementally on edit for sub-10ms live diagnostics and schema-driven autocomplete.
3. **Binary Wire Output (`xds-proto-bin`)**: Adding a binary protobuf serialization target to `schema.WireFormat` requires zero changes to Passes 1–3 (`CompileResult.Envelopes` already contains exact `any_raw` wire bytes and `unknown_fields`), enabling direct gRPC ADS control-plane snapshot publishing.
4. **Optional One-Way Module / Overlay / Template Layer**: Any future reuse mechanism (variables, environment overlays, shared cluster libraries) can compile down to Core ELL CST/IR strictly *above* `LowerCST`, keeping Core ELL and `internal/compiler` 100% declarative and bidirectionally round-trippable.
