# Envoy Little Language (`ELL`) — Architecture & End-to-End Build Plan

> **Project**: Envoy Little Language (`ELL`)  
> **CLI Binary / Extension**: `ell` / `.ell`  
> **Go Module**: `github.com/envoy-little-lang/ell`  
> **Target Envoy API**: Envoy xDS v3  
> **Document Role**: Master architectural overview, Architecture Decision Log (ADRs 001–005), shared cross-component contract reference, and 6-phase implementation build plan integrating [Component Proposals 01–06](proposals/01-syntax-parser-formatter.md) and the [Verification Checklist](VERIFICATION_CHECKLIST.md).

---

## 1. Executive Summary & Problem Statement

### 1.1 The Problem (`README`)

> *"Envoy configuration is extremely verbose (xDS). Envoy little language is a little language that enables Envoy configuration to be read/written. Translation should be automatic (e.g. via a tool) and bidirectional."*

Envoy Proxy's xDS v3 configuration model is designed as a protobuf wire protocol for control planes, not as a human-authored configuration language. Even a modest HTTPS API gateway requires deeply nested YAML/JSON structures (`static_resources.listeners[].filter_chains[].filters[].typed_config...`), repetitive `google.protobuf.Any` `@type` URLs, verbose socket address wrappers (`address.socket_address.{address, port_value}`), multi-level TLS wrappers (`transport_socket.typed_config.common_tls_context.tls_certificates`), and raw byte counts (`65536`, `1048576`). Reading live Envoy `/config_dump` payloads or authoring Bootstrap/xDS configs by hand is slow, noisy, and error-prone.

Existing approaches force an unacceptable tradeoff:
- **Raw Envoy YAML/JSON**: 100% expressive, but extremely verbose and hard to read or review.
- **One-way template generators (Helm, Jsonnet, Cue, Envoy Gateway CRDs)**: Reduce authoring boilerplate, but cannot automatically translate arbitrary existing Envoy xDS or live `/config_dump` outputs back into concise source — breaking the reverse direction (`Envoy xDS → DSL`) when debugging production proxies or migrating legacy configs.

### 1.2 The Solution: Envoy Little Language (`ELL`)

**ELL** (*Envoy Little Language*, `.ell` files, compiled and decompiled by the `ell` CLI/library) provides a **strictly declarative, concise surface language** with **automatic, lossless, deterministic bidirectional translation** (`ELL ↔ Envoy xDS v3`):

1. **Concise Reading & Writing**: Collapses Envoy's repetitive boilerplate (addresses, TLS contexts, HTTP connection managers, routes, headers, durations, byte sizes, built-in filters) into clean, readable block-and-attribute syntax while staying small enough to learn in minutes.
2. **100% Lossless Coverage via a Three-Tier Architecture**: Keeps the core language *little* without sacrificing Envoy coverage:
   - **Tier 1 (First-Class Sugar)**: Idiomatic syntax for Bootstrap, LDS, HCM, common HTTP filters, RDS, CDS, EDS, and SDS.
   - **Tier 2 (Schema-Driven `typed`)**: Automatic `protoreflect`-driven support for all ~1,000+ Envoy v3 protobuf types in `go-control-plane` plus user-supplied custom filter descriptors (`--descriptor-set`).
   - **Tier 3 (Lossless Escape Hatches)**: `raw { ... }`, `any "<type_url>" { ... }`, `any_raw "<type_url>" { ... }`, and `unknown_fields { ... }` guarantee **zero silent field drops** for unmodeled fields, unregistered extensions, and forward-compatible binary wire fields.
3. **Mathematically Verified Round-Trip Fidelity**: Every valid Envoy xDS v3 configuration $x$ satisfies $C(D(x)) \equiv_{\text{xDS}} x$ (lossless protobuf semantic equivalence) and $D(C(D(x))) =_{\text{text}} D(x)$ (byte-for-byte canonical idempotence), continuously verified by an independent semantic equivalence engine (`internal/equiv`), a multi-tier conformance corpus, native Go fuzzers, and a containerized `envoy --mode validate` oracle.
4. **Operational Workflow Integration**: Distributed as a single, fast, statically linked Go binary (`ell`) supporting Bootstrap YAML/JSON, standalone resources, xDS snapshots, live Envoy Admin `/config_dump`, live SotW ADS gRPC inspection, semantic `ell diff`, `ell fmt`, `ell check --validate-envoy`, and comment preservation via `--merge-comments` without polluting compiled Envoy xDS with proprietary metadata.

---

## 2. Architecture Decision Log (ADRs 001–005)

All open design decisions left intentionally unspecified by `README` are resolved and locked across every component proposal:

### ADR-001: Project Name, Language Name, CLI Binary & File Extension

| Attribute | Locked Decision |
|---|---|
| **Language Name** | **ELL** (*Envoy Little Language*) |
| **CLI Binary** | `ell` |
| **File Extension** | `.ell` |
| **Go Module Path** | `github.com/envoy-little-lang/ell` |

- **Rationale**: Directly mirrors `README` ("Envoy little language"), is ergonomic in daily CLI workflows (`ell compile`, `ell decompile`, `ell fmt`, `ell diff`, `ell inspect`), and avoids collisions with mainstream developer file extensions.
- **Rejected Alternatives**:
  - `.el` — collides directly with Emacs Lisp.
  - `.envoy` — verbose and ambiguous with raw Envoy Bootstrap YAML/JSON files.
  - `.xds` — implies wire-level protobuf/JSON xDS payloads rather than the human-centric DSL.

---

### ADR-002: Implementation Language & Technology Stack

- **Decision**: **Go 1.23+** with the following core dependencies and architectural choices:
  - **`github.com/envoyproxy/go-control-plane`**: Official Envoy xDS v3 Go protobuf definitions and descriptors (Bootstrap, LDS, RDS, CDS, EDS, SDS, Admin `ConfigDump`, and Envoy core/extension filters), plus `github.com/cncf/xds/go` for `xds.type.v3.TypedStruct` and `udpa.type.v1.TypedStruct`.
  - **`google.golang.org/protobuf`**: `protoreflect`, `protoregistry`, `protojson`, `protodesc`, `dynamicpb`, `protowire`, and well-known types (`anypb`, `wrapperspb`, `durationpb`, `structpb`, `emptypb`) for zero-codegen runtime reflection across all Envoy v3 messages and dynamically loaded `--descriptor-set` `FileDescriptorSet`s.
  - **`gopkg.in/yaml.v3` + Lossless Ordered JSON AST Bridge (`internal/schema`)**: Parses YAML into `*yaml.Node` ASTs and bridges directly to an ordered JSON AST (never `map[string]any` / `float64`) preserving exact `int64`/`uint64` lexical precision beyond $2^{53}$, resolving YAML anchors/aliases with cycle/DoS guards, handling multi-document `---` streams, disabling implicit timestamp coercion on string fields, and rejecting non-string YAML map keys cleanly.
  - **Canonical `protojson` Settings**: Output emission locks `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}` so serialized Envoy JSON/YAML always uses canonical Envoy `snake_case` field names (`static_resources`, `connect_timeout`), never `camelCase`.
  - **Hand-Written LL(1) Recursive-Descent Lexer/Parser (`internal/syntax`)**: Produces a lossless Concrete Syntax Tree (CST) with exact UTF-8 spans and attached `Leading`/`Trailing` trivia for deterministic formatting, comment merging, and panic-mode error recovery.
  - **Layered Static & Live Validation**: Runs generated PGV `ValidateAll()` recursively across concrete `go-control-plane` v3 structs and unpacked `Any` payloads; for dynamically loaded `--descriptor-set` `dynamicpb.Message` types (which lack generated `ValidateAll()` methods), runs `protovalidate` when `buf.validate` rules exist or emits informational diagnostic `I3001`; complemented by optional live validation via `envoy --mode validate`.
- **Rationale**: `go-control-plane` is the canonical Envoy xDS SDK (used by Istio, Envoy Gateway, Contour, Cilium). `protoreflect` + `dynamicpb` delivers runtime reflection over 1,000+ Envoy protos and custom extensions without code generation, while Go compiles to a fast, statically linked, zero-dependency binary (<50 ms cold CLI startup).
- **Rejected Alternatives**:
  - *Rust*: Lacks an official Envoy-maintained xDS v3 crate on par with `go-control-plane`; canonical `protojson` `google.protobuf.Any` resolution and runtime `FileDescriptorSet` reflection require heavy custom plumbing.
  - *TypeScript / Python*: Higher cold-start latency, runtime packaging friction, and weaker official Envoy protobuf SDK packaging.

---

### ADR-003: Target Envoy xDS Scope, Three-Tier Coverage & Unified Wire Formats

- **API Version**: **Envoy xDS v3** exclusively (v2 was removed in Envoy 1.18+). ELL files accept an optional top-level `envoy_api = "v3"` attribute (defaults to `"v3"`).
- **Three-Tier Coverage Model**:
  1. **Tier 1 — First-Class Sugared ELL Constructs**: Concise, idiomatic syntax covering:
     - **Bootstrap** (`envoy.config.bootstrap.v3.Bootstrap`): `node`, `admin`, `static_resources`, `dynamic_resources`, `layered_runtime`, `stats_sinks`, `overload_manager`.
     - **LDS** (`envoy.config.listener.v3.Listener`): `address`, `listener_filter` (`tls_inspector`, `http_inspector`, `proxy_protocol`), `filter_chain` with `match`, `tls` (`DownstreamTlsContext`), `http_connection_manager`, `tcp_proxy`, `per_connection_buffer_limit`.
     - **HCM & HTTP Filters** (`HttpConnectionManager`): `stat_prefix`, inline `route_config` or `rds`, `access_log` (`file`, `stdout`, `stderr`), `http_filters` with 11 Tier-1 shorthands (`router`, `cors`, `rbac`, `ext_authz`, `jwt_authn`, `local_ratelimit`, `lua`, `compressor`, `fault`, `health_check`, `grpc_web`), timeouts, `use_remote_address`, `upgrade_configs`.
     - **RDS** (`RouteConfiguration`): `virtual_host`, `domains`, `route` (`match` by `prefix`/`exact`/`regex`/headers/query params; `forward` cluster or `weighted_clusters`, `redirect`, `direct_response`), `retry_policy`, `timeout`, `request_headers`/`response_headers`, `typed_per_filter_config`.
     - **CDS** (`Cluster`): `type`, `connect_timeout`, `lb_policy`, `per_connection_buffer_limit`, `circuit_breakers`, `outlier_detection`, `health_check` (HTTP/TCP/gRPC), `tls` (`UpstreamTlsContext`), inline `endpoints` (`load_assignment`) or `eds`, `http2`/upstream protocol options.
     - **EDS** (`ClusterLoadAssignment`): `locality` (`region`, `zone`, `sub_zone`), `endpoint` (address/port, `weight`, `health_status`, `priority`), `policy`.
     - **SDS** (`Secret` & inline TLS contexts): `tls_certificate`, `validation_context`, `session_ticket_keys`, `generic_secret`.
  2. **Tier 2 — Schema-Driven Generic Typed Blocks (`typed "<full_proto_name_or_type_url>" { ... }`)**:
     - Any Envoy v3 protobuf message registered in `go-control-plane` OR dynamically loaded via `--descriptor-set` without Tier-1 sugar compiles/decompiles automatically via `protoreflect` with full type-checking, duration/byte-size/enum formatting, and `google.protobuf.Any` packing/unpacking.
     - **Explicit `TypedStruct` Law**: `xds.type.v3.TypedStruct` and `udpa.type.v1.TypedStruct` are **registered** Tier-2 protobuf messages preserving their exact `@type`, `type_url`, and `value` (`google.protobuf.Struct`) shape verbatim — NEVER synthesized for or conflated with Tier-3 `any`.
  3. **Tier 3 — Lossless Opaque Escape Hatches**:
     - `raw { ... }`: Legal inside **any** Tier-1 or Tier-2 block (including `bootstrap` and all nested Tier-1 blocks) using canonical proto `snake_case` field names. Colliding with a Tier-1-populated leaf field, repeated field, map key, or active `oneof` is a compile error (`E3008`, never silent overwrite); for message-typed child fields partially populated by Tier-1 (e.g., `common_tls_context` inside `tls {}`), `raw {}` performs recursive non-overlapping submessage merge (still raising `E3008` on any inner leaf/repeated/map-key/`oneof` collision); unrecognized descriptor fields emit `E3009` unless `CompileOptions.AllowUnknownRawFields` is enabled or a descriptor set is supplied.
     - `any "<type_url>" { ... }`: Losslessly carries an unregistered structured JSON/YAML `google.protobuf.Any` payload via `schema.XDSMessage.UnregisteredAnys` (never corrupting `anypb.Any.Value`).
     - `any_raw "<type_url>" { value_base64 = "..." }`: Losslessly carries unregistered binary `google.protobuf.Any` wire bytes (e.g., from gRPC ADS). Attempting JSON/YAML serialization without a `--descriptor-set` emits `E3012`; binary/envelope round-trip is lossless.
     - `unknown_fields { field { number = <int> wire_type = <int> data_base64 = "<b64>" } ... }`: Preserves wire-level protobuf unknown fields (including repeated occurrences and wire order) on any Tier-1/Tier-2 block.
- **Unified `schema.WireFormat` Scope**:
  - **Bootstrap**: `bootstrap-yaml` (default compile output), `bootstrap-json`.
  - **Standalone Resources**: `resource-yaml` (supports multi-document `---`), `resource-json` (JSON object/array).
  - **xDS Snapshots**: `xds-snapshot-yaml`, `xds-snapshot-json` (structured by `listeners`, `routes`, `clusters`, `endpoints`, `secrets`).
  - **Decode-Only**: `auto` (structural sniffing) and `config-dump` (Envoy Admin `/config_dump` & `/config_dump?include_eds`). **Single-owner extraction & normalized projection rule**: `schema.DecodeWire(..., FormatConfigDump, ...)` (backed by `schema.ExtractConfigDumpEnvelopes`) is the **sole wire-level extractor** of `envoy.admin.v3.ConfigDump`. It deduplicates static resources (`BootstrapConfigDump.bootstrap.static_resources` authoritative for named entries, content hash for unnamed entries, `seenInlineStatic` for inline `static_route_configs`/`static_endpoint_configs`), skips warming/draining states (`I2002`), rebases `UnregisteredAnyOverlay` paths, and emits a canonical normalized projection `[Bootstrap (with static_resources.{listeners,clusters,secrets} cleared), ...sorted static+dynamic resources]`. Redacted secrets (`[redacted]`) emit warning `W4005` in Component 4; Invariant 1 holds as `C(D(x), FormatResourceYAML) ≡_xDS DecodeWire(x, FormatConfigDump)`.
- **Rejected Alternatives**:
  - *Envoy xDS v2 support*: Obsolete (removed in Envoy 1.18+); doubles descriptor/sugar maintenance for dead APIs.
  - *Tier-1-only subset language*: Fails on real-world Envoy deployments that rely on custom filters, Wasm/Go extensions, or newly added v3 fields.

---

### ADR-004: Strictly Declarative Core & Uniform LL(1) Syntax

- **Declarative, Non-Turing-Complete Core**: Core ELL v1 intentionally excludes loops, conditionals, variables, functions, string interpolation, and `import`/`include` directives.
  - *Rationale*: General-purpose imperative/macro constructs make automatic reverse translation (`Envoy xDS → ELL`) undecidable or lossy. Any future templating/overlay layer must live strictly *above* core ELL as an optional one-way preprocessor.
- **Uniform LL(1) Block-and-Attribute Grammar**: Every block body (including top-level files) consists strictly of:
  1. **Attribute**: `(<ident> | <string>) = <expr>`
  2. **Block**: `<ident> <string>* { <stmt>* }`
  - `#` line comments only (unambiguous with URLs/regexes, preserved losslessly in CST and `ell fmt`).
  - **Contextual value keywords** (`true`, `false`, `null` recognized only in `Expr` position) ensure zero Envoy protobuf field names are ever reserved keywords.
  - **Type-aware literals & canonical rules**:
    - Standard `"..."` and dedented raw multiline `"""..."""` strings; signed integers/floats (`int64`/`uint64` exact); bare enum identifiers + open-enum fallback `enum(99)`.
    - **Durations**: Overflow-free `(Seconds int64, Nanos int32)` covering the full `google.protobuf.Duration` range ($\pm 315{,}576{,}000{,}000\text{s}$); canonical decompile normal form (`0s`, `Nh`/`Nm`/`Ns`, `Nms`/`Nus`/`Nns`, or stripped decimal `1.5s`, prefixed with `-` when negative).
    - **Byte Sizes**: SI (`B`/`KB`/`MB`/`GB`/`TB`) and IEC (`KiB`/`MiB`/`GiB`/`TiB`) accepted on compile for any integer/int-wrapper field; canonically decompiled to `KiB`/`MiB`/`GiB` **only** when `PreserveByteUnits == true`, `SchemaRegistry.IsByteSizeField(fd) == true`, and value is an exact positive multiple of `1024` (excluding `_kb`/`_mb`/`_gb` fields like `max_request_headers_kb`).
    - **Inline Block Expressions** (`*syntax.InlineBlockExpr`): Permits `<ident> <string>* { <stmt>* }` (`typed`, `any`, `any_raw`, `unknown_fields`) in `<expr>` position (attribute values, list elements, map values such as `typed_per_filter_config` / `map<K, Any>` / `repeated Any`), keeping the grammar strictly LL(1).
    - **Constructors & `DataSource`**: `file("...")`, `inline("...")`, `inline_bytes("...")`, `env("...")`, `sds("...")`, `enum(n)`. All `DataSource` fields canonically decompile to constructor form (or block form when `watched_directory`/passthrough fields exist); bare string shorthand is compile-accepted on `DirectResponseAction.body` only and canonically decompiles to `inline("...")`.
  - **Lossless Tier-1 Fallback Conventions**:
    - Generic `network_filter "<name>"` and `transport_socket "<name>"` coexist in exact declaration order alongside Tier-1 `http_connection_manager`, `tcp_proxy`, and `tls`.
    - `Address` string shorthand (`"0.0.0.0:8443"`, `"[::1]:8080"`, `"unix:///..."`) falls back to block form (`address { ... }`) for UDP, `ipv4_compat`, `pipe.mode`, or `envoy_internal`.
    - Header mutations emit `add { ... }` / `set { ... }` only when uniform, unique-key, and lossless; otherwise emit ordered `header "<key>" { ... }` blocks.
    - `retry_on` emits a list only when `strings.Join(parts, ",") == raw` with trimmed non-empty tokens; otherwise preserves raw string verbatim.
    - Empty block labels (`listener "" {}`) and optional labels (`route {}` vs `route "name" {}`) are supported wherever Envoy permits unnamed entries.
- **Multi-File & `--no-sugar` Routing Semantics**:
  - Multiple `.ell` files passed on the CLI merge in argument order (`E3001` duplicate `bootstrap`, `E3002` duplicate non-empty `(Kind, Name)`, `E3003` conflicting `envoy_api`).
  - Top-level `typed "<full_proto_name>"` blocks route by their resolved Envoy v3 type identically to Tier-1 equivalents, guaranteeing `C(D(x, NoSugar: true)) ≡ x`.
  - Target routing: `bootstrap-*` rejects top-level `route_config`/`endpoints` (`E3004`); `xds-snapshot-*` warns on top-level `bootstrap` (`W3005`, error under `--strict`); `resource-*` emits `[Bootstrap (static_resources cleared), ...standalone docs]` when `Bootstrap != nil` (or standalone docs otherwise), injecting root `"@type"` on encode and stripping root `"@type"` on decode for lossless `/config_dump` round-tripping.
- **Rejected Alternatives**:
  - *YAML-subset DSL*: Retains indentation fragility and YAML 1.1 type-coercion pitfalls.
  - *Turing-complete language (Cue/Starlark/Jsonnet core)*: Breaks automatic reverse decompilation.

---

### ADR-005: Bidirectional Translation & Round-Trip Fidelity Contract

Let $C: \text{ELL} \to \text{xDS}$ (`Compile`), $D: \text{xDS} \to \text{ELL}$ (`Decompile`), $F: \text{ELL} \to \text{ELL}$ (`Format`), and $\equiv_{\text{xDS}}$ denote **Protobuf Semantic Equivalence** (`internal/equiv`):

1. **Invariant 1 — Lossless xDS Round-Trip (Primary Correctness Law)**:
   $$\forall x \in \text{ValidXDS}: \quad C(D(x)) \equiv_{\text{xDS}} x$$
   Every valid Envoy xDS v3 config decompiles to valid ELL and compiles back to a semantically equivalent xDS config with **zero silent field drops** (guaranteed structurally by `fieldTracker` field accounting and Tier-2/Tier-3 fallbacks, in both Tier-1 default mode and `--no-sugar` mode).
2. **Invariant 2 — Canonical Decompile & Formatter Idempotence**:
   $$\forall x \in \text{ValidXDS}: \quad D(C(D(x))) =_{\text{text}} D(x) \qquad\text{and}\qquad \forall e \in \text{ValidELL}: \quad F(F(e)) =_{\text{text}} F(e)$$
   Decompiling the compiled output of any decompiled xDS yields byte-for-byte identical ELL text; formatting is strictly idempotent.
3. **Invariant 3 — Determinism**:
   Both $C$ and $D$ are pure, deterministic functions of their inputs and options. Map keys and `raw`/`typed`/`any` attributes emit in lexicographical UTF-8 order; repeated fields strictly preserve evaluation order (`http_filters`, `routes`, `filter_chains`, `listener_filters`); `Any` payloads pack via `proto.MarshalOptions{Deterministic: true}`.
4. **Invariant 4 — Proto3 Presence, Wrappers, Empty Submessages, Non-Default Names & Pure xDS**:
   - **Wrappers** (`BoolValue`, `UInt32Value`, etc.): `nil` is omitted; explicitly set zero/false (`use_remote_address = false`, `max_connections = 0`) is preserved explicitly in both directions.
   - **Empty submessages**: Present empty messages (`listener_filter "tls_inspector" {}`, `router {}`, `http {}`) are preserved distinctly from `nil`.
   - **Non-optional proto3 scalars**: Implicit default zeros without presence (`fd.HasPresence() == false`) are omitted unless inside an active `oneof` or `proto3 optional` field.
   - **Non-canonical filter/socket names**: Legacy or custom names (e.g., `"envoy.http_connection_manager"`) emit explicit `filter_name = "..."` / `name = "..."` overrides on decompile and compile back verbatim.
   - **Zero proprietary xDS pollution**: Compiled xDS is 100% pure Envoy xDS (never injecting ELL comments into Envoy metadata). Human comments survive edits via `ell fmt` and `ell decompile --merge-comments <existing.ell>`.

---

## 3. High-Level System Architecture & Component Decomposition

### 3.1 End-to-End Bidirectional Pipeline

```text
  FORWARD PIPELINE  (C: ELL -> Envoy xDS)
  ======================================================================================
  .ell source(s)
     │
     ▼  [Component 1: internal/syntax]
  Lexer + LL(1) Parser  ──►  []*syntax.File (Lossless CST + Trivia + Spans)
     │                            │
     │                            └──► syntax.Format / FormatSource ──► Canonical .ell
     ▼  [Component 3: internal/compiler]
  Pass 1: LowerCST       ──►  *ir.IRDocument (Tier-1 Specs, Tier-2 Typed, Tier-3 Passthrough)
  Pass 2: Sema & Refs    ──►  Validated IR (format matrix, oneofs, bounds, cross-refs)
  Pass 3: 3-Tier Emit    ──►  []*schema.XDSMessage (Protos + UnregisteredAnyOverlays)
  Pass 4: Validate       ──►  Recursive PGV ValidateAll() / protovalidate + Span mapping
     │
     ▼  [Component 2: internal/schema]
  schema.EncodeWire      ──►  Pre-marshal Empty swap -> protojson (UseProtoNames: true)
                              -> Post-marshal Any overlay splice -> Deterministic YAML/JSON
     │
     ▼  [Component 5: internal/cli + internal/envoyio]
  Pure Envoy xDS v3 YAML/JSON (stdout / atomic -o)  [+ optional `envoy --mode validate`]


  REVERSE PIPELINE  (D: Envoy xDS -> ELL)
  ======================================================================================
  Envoy xDS YAML/JSON / Snapshot / /config_dump  [or Live Admin HTTP / SotW ADS gRPC]
     │
     ▼  [Component 2: internal/schema]
  schema.DecodeWire      ──►  yaml.v3 AST -> Ordered JSON AST (64-bit exact)
                              -> Descriptor-guided Any overlay extract + root "@type" handling
                              -> Sole wire-level /config_dump extractor (ExtractConfigDumpEnvelopes:
                                 static dedup, I2002 skip, overlay rebase, normalized projection)
                              -> protojson.Unmarshal + placeholder Any swap -> []*schema.XDSMessage
     │
     ▼  [Component 4: internal/decompiler]
  Stage 1: Ingest        ──►  Envelope validation & O(1) UnregisteredAnyOverlay index
  Stage 2: ConfigDump    ──►  Delegates raw ConfigDump to schema.ExtractConfigDumpEnvelopes;
                              post-extraction semantic checks (W4005 [redacted], W4007 EDS)
  Stage 3: Lift (IR)     ──►  Mandatory fieldTracker (Tier-1 guards -> Tier-2 -> Tier-3 raw/any)
  Stage 4: Emit CST      ──►  Zero-span CST builders -> Canonical *syntax.File
     │
     ▼  [Component 1: internal/syntax + Component 5: internal/cli]
  [optional: syntax.MergeComments(existingCST, cst)]  ──►  syntax.Format  ──►  Canonical .ell


  INDEPENDENT VERIFICATION ORACLE  (Component 6: internal/equiv)
  ======================================================================================
  Left []*schema.XDSMessage  ──┐
                               ├──► equiv.CompareEnvelopes (Zero compiler/decompiler imports!)
  Right []*schema.XDSMessage ──┘    • Recursive registered Any unpack (never raw wire compare)
                                    • Ordered repeated fields (+ permutation detection)
                                    • Unordered maps, strict wrappers, UnregisteredAny JSON AST
                                    └──► *equiv.EquivalenceReport (used by `ell diff` & CI)
```

### 3.2 Strictly Acyclic Go Package Dependency DAG

```text
                    +-------------------------------------------+
                    |   Component 5: CLI, Live Envoy & UX       |
                    |   cmd/ell, internal/cli, internal/envoyio |
                    +-----+-------+---------+-----------+-------+
                          |       |         |           |
           +--------------+       |         |           +----------------+
           v                      v         v                            v
+--------------------+  +------------------+  +------------------+  +--------------------+
| Component 3:       |  | Component 4:     |  | Component 1:     |  | Component 6:       |
| Forward Compiler   |  | Reverse Decomp.  |  | Syntax, Parser,  |  | Equivalence &      |
| internal/compiler  |  | internal/decomp. |  | CST & Formatter  |  | Conformance        |
+----+----------+----+  +----+--------+----+  | internal/syntax  |  | internal/equiv     |
     |          |            |        |       +--------+---------+  | test/conformance   |
     |          +-----+------+        |                |            | test/fuzz          |
     |                |               |                |            +---------+----------+
     v                v               v                |                      |
     |  +------------------------------------------+   |                      |
     |  | Component 2: Typed IR, Schema Registry & |   |                      |
     |  | Round-Trip Fidelity Model                |   |                      |
     |  | internal/ir, internal/schema,            |<--+----------------------+
     |  | internal/diag                            |
     |  +------------------------------------------+
     +---------------> (uses internal/syntax CST)
```

**Critical Isolation Guarantees**:
- `internal/diag` is a zero-internal-dependency leaf package.
- `internal/ir` depends only on `internal/diag` (zero protobuf or schema imports).
- `internal/syntax` depends only on `internal/diag` (zero protobuf or schema imports, keeping `ell fmt` fast and schema-free).
- `internal/compiler` and `internal/decompiler` never import each other; symmetry is locked via Component 2's shared IR/schema contracts and verified by Component 6.
- `internal/equiv` depends strictly on `internal/schema`, `internal/diag`, and `google.golang.org/protobuf` — **zero** imports of `internal/syntax`, `internal/ir`, `internal/compiler`, `internal/decompiler`, `internal/cli`, or `internal/envoyio` (enforced by CI import-graph test `TestEquivNoTranslatorImports`).

### 3.3 Component Directory & Proposal Index

| # | Component & Proposal Link | Go Package(s) | Owned Diagnostic Codes | Core Responsibility |
|---|---|---|---|---|
| **1** | [Language Syntax, Parser, CST & Formatter](proposals/01-syntax-parser-formatter.md) | `internal/syntax` | `E1000`–`E1999`, `W1000`–`W1999`, `I1000`–`I1999` | ELL lexical rules, LL(1) EBNF grammar, lossless CST with trivia/spans, error-recovering parser, zero-span CST builders, canonical formatter (`ell fmt`), and `MergeComments`. |
| **2** | [Typed IR, xDS Schema Registry & Fidelity Model](proposals/02-ir-schema-registry.md) | `internal/diag`, `internal/schema`, `internal/ir` | `E2000`–`E2999`, `W2000`–`W2999`, `I2000`–`I2999` | Shared `diag.Diagnostic`, bundled Envoy v3 + dynamic `FileDescriptorSet` `SchemaRegistry`, Tier-1/2/3 & byte-size tables, lossless `XDSMessage` + `DecodeWire`/`EncodeWire` codecs, and canonical `IRDocument` / `Passthrough`. |
| **3** | [Forward Compiler (ELL → Envoy xDS)](proposals/03-forward-compiler.md) | `internal/compiler` | `E3000`–`E3999`, `W3000`–`W3999`, `I3000`–`I3999` | Multi-file CST → IR lowering (`LowerCST`), semantic/cross-ref/format validation, Tier-1 desugaring, Tier-2 `protoreflect`/`dynamicpb` construction, Tier-3 `raw`/`any`/`any_raw`/`unknown_fields`, recursive PGV validation, and provenance span mapping. |
| **4** | [Reverse Decompiler (Envoy xDS → ELL)](proposals/04-reverse-decompiler.md) | `internal/decompiler` | `E4000`–`E4999`, `W4000`–`W4999`, `I4000`–`I4999` | Multi-format ingestion, `/config_dump` delegation to `schema.ExtractConfigDumpEnvelopes` + post-extraction checks (`W4005` redacted secrets, `W4007` missing EDS), mandatory `fieldTracker` lifting with guarded Tier-1 idioms and Tier-2/3 fallbacks, `--no-sugar` mode, and canonical CST emission. |
| **5** | [CLI Tooling, Live Envoy / xDS Integration & UX](proposals/05-cli-tooling-ux.md) | `cmd/ell`, `internal/cli`, `internal/envoyio` | `E5000`–`E5999`, `W5000`–`W5999`, `I5000`–`I5999` | 8 `ell` subcommands, stdin/stdout & atomic file I/O, exit codes `0`–`4`, `text`/`json`/`sarif` diagnostic renderers, Admin `/config_dump` HTTP client, SotW ADS gRPC collector, `envoy --mode validate` runner, `ell diff`, `ell schema`, `--merge-comments`. |
| **6** | [Equivalence Verification, Conformance & Testing](proposals/06-verification-conformance.md) | `internal/equiv`, `test/conformance`, `test/fuzz` | `E6000`–`E6999`, `W6000`–`W6999`, `I6000`–`I6999` | Independent Protobuf Semantic Equivalence engine (`equiv.CompareEnvelopes`), Tier A/B/C bidirectional conformance corpus, containerized Envoy oracle, 4 native Go fuzz targets, and structured protobuf mutation suite. |
| **✓** | [Cross-Component Verification Checklist](VERIFICATION_CHECKLIST.md) | *(Documentation Audit)* | — | Formal consistency audit verifying VC-1 through VC-7 across this build plan and all 6 component proposals. |

---

## 4. Shared Contracts & Repository Layout Summary

### 4.1 Target Go Repository Directory Layout

```text
envoy-little-lang/
├── go.mod                              # module github.com/envoy-little-lang/ell (go 1.23+)
├── go.sum
├── Makefile                            # build, test, race, conformance, fuzz-smoke, bench, lint
├── build/
│   └── envoy-version.env               # Lockstep go-control-plane version + pinned Envoy SHA-256 digest
├── cmd/
│   └── ell/
│       └── main.go                     # Signal-aware ctx, ldflags BuildInfo, os.Exit(cli.Run(...))
├── internal/
│   ├── diag/                           # Leaf package: Pos, Span, Severity, Diagnostic, Sort, HasErrors
│   ├── syntax/                         # Lexer, LL(1) Parser, Lossless CST, Builders, Format, MergeComments
│   ├── schema/                         # SchemaRegistry, envoyv3init, Tier/ByteSize tables, WireFormat,
│   │                                   # XDSMessage, UnregisteredAnyOverlay, DecodeWire / EncodeWire
│   ├── ir/                             # IRDocument, Passthrough, Value sum type, all Tier-1 *Spec structs
│   ├── compiler/                       # LowerCST, sema, emit_tier{1,2,3}, provenance, PGV/protovalidate
│   ├── decompiler/                     # ingest, configdump, fieldTracker, tier1_*, tier2_typed, emit_cst
│   ├── equiv/                          # Independent semantic comparator (CompareEnvelopes/Protos/Serialized)
│   ├── envoyio/                        # AdminClient (HTTP), ADSClient (SotW gRPC), EnvoyValidator (exec)
│   └── cli/                            # Subcommand router, flags, atomic I/O, text/json/sarif renderers
├── test/
│   ├── conformance/                    # ADR-005 I1–I4 harness, corpus/{tier_a,tier_b,tier_c}, Envoy oracle
│   └── fuzz/                           # 4 native Go fuzz targets + structured protobuf mutation suite
└── docs/
    ├── BUILD_PLAN.md                   # This document
    ├── VERIFICATION_CHECKLIST.md       # Cross-component consistency audit
    └── proposals/
        ├── 01-syntax-parser-formatter.md
        ├── 02-ir-schema-registry.md
        ├── 03-forward-compiler.md
        ├── 04-reverse-decompiler.md
        ├── 05-cli-tooling-ux.md
        └── 06-verification-conformance.md
```

### 4.2 Authoritative Cross-Component Contracts

#### 1. Wire Formats & Lossless Envelope (`internal/schema`)
- **Unified `schema.WireFormat` constants**: `FormatAuto` (`"auto"`, decode-only), `FormatBootstrapYAML` (`"bootstrap-yaml"`), `FormatBootstrapJSON` (`"bootstrap-json"`), `FormatResourceYAML` (`"resource-yaml"`), `FormatResourceJSON` (`"resource-json"`), `FormatXDSSnapshotYAML` (`"xds-snapshot-yaml"`), `FormatXDSSnapshotJSON` (`"xds-snapshot-json"`), `FormatConfigDump` (`"config-dump"`, decode-only).
- **Lossless Carrier (`schema.XDSMessage`)**:
  ```go
  type UnregisteredAnyOverlay struct {
      ProtoPath string          // Canonical proto path (e.g., "static_resources.listeners[0]...http_filters[1].typed_config")
      TypeURL   string          // Normalized "type.googleapis.com/..." URL
      RawJSON   json.RawMessage // Canonical sorted JSON object payload (excluding "@type")
  }

  type XDSMessage struct {
      Message          proto.Message            // Valid Envoy v3 proto (unregistered Any slots hold placeholder Any{TypeUrl, Value: nil})
      UnregisteredAnys []UnregisteredAnyOverlay // Sorted lexicographically by ProtoPath
  }
  ```
- **Descriptor-Guided Pre-/Post-`protojson` Splice, `FormatResource*` `"@type"`, & `/config_dump` Extraction**:
  - `schema.DecodeOptions{IncludeStatic, IncludeDynamic}` (constructed via `schema.DefaultDecodeOptions()`, both `true`) configures `DecodeWire` and `ExtractConfigDumpEnvelopes`.
  - On **Decode** (`DecodeWire`): For `FormatResource*`, reads and strips the root `"@type"` envelope field to select the target `protoreflect.MessageDescriptor` before `protojson.Unmarshal` (`DiscardUnknown: false`). Walks the JSON AST **guided by `protoreflect.MessageDescriptor`** — never recursing blindly into `google.protobuf.Struct` / `TypedStruct.value`, normalizing `ProtoPath` to descriptor `snake_case` relative to each envelope root — extracting unregistered `@type` objects into `UnregisteredAnys` (substituting `google.protobuf.Empty` during unmarshal and swapping back placeholder `Any{TypeUrl, Value: nil}`). For `FormatConfigDump`, `DecodeWire` delegates to `ExtractConfigDumpEnvelopes` as the sole wire-level `/config_dump` extractor (emitting normalized `[Bootstrap (static_resources cleared), ...sorted static+dynamic resources]`).
  - On **Encode** (`EncodeWire`): Clones `Message`, swaps overlay slots to `Empty`, marshals via `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false, Resolver: reg.Resolver()}`, splices `UnregisteredAnys` back with `"@type"` first, and injects root `"@type": "type.googleapis.com/<full_proto_name>"` for every standalone `FormatResource*` document before deterministic JSON/YAML emission.

#### 2. Universal IR Passthrough & Wire-Level Unknown Fields (`internal/ir`)
- `ir.Passthrough{RawFields []FieldEntry, UnknownFields []UnknownField}` is embedded in `BootstrapNode`, `ResourceNode`, `TypedMessage`, and **every** nested Tier-1 `*Spec` struct, guaranteeing that `raw {}` and `unknown_fields {}` work at any nesting depth.
- `ir.UnknownField.Data` MUST store the exact raw wire-value bytes returned by `protowire.ConsumeFieldValue` immediately after `protowire.ConsumeTag` (preserving varint, fixed32/64, length-prefixed `wire_type == 2` including its length prefix, and `StartGroup..EndGroup` `wire_type == 3` uniformly across IR, Forward Compiler, and Reverse Decompiler).
- All proto3 wrapper fields use Go pointer types (`*bool`, `*uint32`, `*int32`, `*uint64`, `*float64`, `*string`); submessages use pointers (`*EmptySpec`, etc.) so `nil` (omitted) is strictly distinct from explicit zero/false/empty.

#### 3. Shared Diagnostics & Disjoint Code Ranges (`internal/diag`)
```go
type Diagnostic struct {
    Code      string   // ^[EWI][1-6][0-9]{3}$
    Severity  Severity // SeverityError (E), SeverityWarning (W), SeverityInfo (I)
    Message   string
    Span      Span     // Zero Span if non-source diagnostic (e.g., wire/proto-only)
    Hint      string   // Optional actionable fix suggestion
    ProtoPath string   // Canonical snake_case Envoy xDS field path
}
```

| Namespace | Owner Component | Highlighted Milestone / Boundary Codes |
|---|---|---|
| `1000`–`1999` | Component 1 (`internal/syntax`) | `E1001`–`E1020` (UTF-8, string/raw-string, number/duration/bytesize, grammar, nesting cap `128`), `W1001` (BOM), `W1002` (`µs` → `us`), `I1001` (cap `100`) |
| `2000`–`2999` | Component 2 (`internal/schema`, `internal/ir`) | `E2001`–`E2005` (descriptor sets/conflicts/cycles), `E2010`–`E2017` (YAML anchors/keys, format, `protojson`, `any_raw` `E2015`), `E2020`–`E2022` (IR invariants), `W2001`–`W2004`, `I2001`–`I2002` |
| `3000`–`3999` | Component 3 (`internal/compiler`) | `E3001`–`E3003` (multi-file dup/API), `E3004` (format incompatibility), `E3008` (`raw {}` collision), `E3009` (unknown `raw` field), `E3010` (unregistered type), `E3012` (`any_raw` JSON/YAML), `E3014` (PGV/`protovalidate`), `W3001`–`W3005`, `I3001`–`I3003` (`I3001` dynamic PGV skip, `I3002` `any`→`typed` hint, `I3003`) |
| `4000`–`4999` | Component 4 (`internal/decompiler`) | `E4001`–`E4010`, `E4099` (fail-closed unconsumed overlay), `W4001` (non-canonical name), `W4003`/`W4004` (Tier-3 `any`/`any_raw`), `W4005` (redacted `/config_dump` secret), `W4006` (`unknown_fields`), `W4007` (missing `?include_eds`), `I4003`–`I4005` |
| `5000`–`5999` | Component 5 (`internal/cli`, `internal/envoyio`) | `E5001`–`E5013` (CLI flags/files/merge-comments/schema), `E5101`–`E5106` (Admin HTTP / ADS gRPC), `E5201`–`E5205` (`envoy --mode validate`), `W5001`–`W5002`, `W5101`–`W5103`, `I5201` |
| `6000`–`6999` | Component 6 (`internal/equiv`) | `E6000`–`E6002`, `E6004`–`E6009` (nil registry, decode errors, orphaned overlay `E6004`, recursion depth `128`), `W6001`–`W6004` (including `W6004` for mixed `any`/`any_raw` representation), `I6001`–`I6002` |

#### 4. Core Public Go Entrypoints
- **Component 1 (`internal/syntax`)**: `Parse(filename, src)`, `Format(file)`, `FormatSource(filename, src)`, `MergeComments(existing, target *File) *File` (preserving unmatched/orphan comments in `merged.EOFTrivia` preceded by `# ell:unmatched-comments`, counted by Component 5 for `W5002`), `*syntax.InlineBlockExpr` (inline `typed`/`any`/`any_raw`/`unknown_fields` in `<expr>` position for `map<K, Any>` / `typed_per_filter_config` / `repeated Any`), and CST builders (`NewFile`, `NewBlock`, `NewAttribute`, `NewCall`, `NewInlineBlock`, `WithBlankLineBefore`, etc.).
- **Component 2 (`internal/schema`)**: `NewRegistry(opts)`, `LoadDescriptorSet(fds)`, `Resolver()`, `ExtensionResolver()`, `FindMessageByURL(url)`, `DescribeType(nameOrURL)`, `ClassifyType(url)`, `IsByteSizeField(fd)`, `CanonicalFilterName(url)`, `TypeURLForShortName(short)`, `NormalizeTypeURL(nameOrURL)`, `ListTypes(prefix)`, `DecodeOptions`, `DefaultDecodeOptions()`, `DecodeWire(input, format, reg, opts)`, `ExtractConfigDumpEnvelopes(cd, rawOverlays, reg, opts)`, `EncodeWire(msgs, format, reg)`.
- **Component 3 (`internal/compiler`)**: `LowerCST(files, reg)`, `CompileIR(ctx, doc, opts)`, `Compile(ctx, files, opts)`, `(*CompileResult).PureProtos()`; `CompileOptions` includes `SkipEncode bool` (builds/validates `Envelopes` without YAML/JSON serialization, avoiding `E3012` on `any_raw` in `check`/`diff`/binary tests); `raw {}` performs recursive non-overlapping submessage merge (emitting `E3008` on leaf/repeated/map-key/`oneof` collisions).
- **Component 4 (`internal/decompiler`)**: `DefaultDecompileOptions()`, `Decompile(ctx, input, opts)`, `DecompileEnvelopes(ctx, msgs, opts)`, `DecompileProtos(ctx, msgs, opts)`.
- **Component 5 (`internal/cli`, `internal/envoyio`)**: `cli.Run(ctx, args, ioCfg)`, `envoyio.NewAdminClient`, `envoyio.NewADSClient`, `envoyio.NewEnvoyValidator`.
- **Component 6 (`internal/equiv`)**: `CompareEnvelopes(left, right, opts)`, `CompareProtos(left, right, opts)`, `CompareSerialized(left, leftFmt, right, rightFmt, opts)`, `DefaultCompareOptions(reg)`, `EquivalenceReport` (including `Diagnostics []diag.Diagnostic` for non-fatal `W6xxx`/`I6xxx` advisories), and exported `*equiv.EquivError` (wrapping fatal `E6xxx` diagnostics).

#### 5. Canonical CLI Surface & Exit Codes (`cmd/ell`)
*(Across `compile`, `decompile`, `fmt`, and `check`, omitting file paths or passing `-` reads `stdin`; omitting `-o` writes `stdout`; diagnostics and `--stats` always go to `stderr`.)*

| Subcommand | Key Flags & Purpose | Exit Codes |
|---|---|---|
| `ell compile [files...]` | `-o`, `--format`, `--descriptor-set`, `--strict`, `--validate-envoy`, `--envoy-bin`, `--diag-format text\|json\|sarif` — Compile `.ell` to Envoy xDS | `0`, `1`, `2`, `4` |
| `ell decompile [file]` | `-o`, `--from`, `--descriptor-set`, `--no-sugar`, `--include-static`, `--include-dynamic`, `--merge-comments`, `--stats` — Decompile Envoy xDS to canonical `.ell` | `0`, `1`, `2` |
| `ell fmt [files...]` | `-w` (atomic in-place), `--check` — Format `.ell` canonically (never writes on syntax error) | `0`, `1`, `2`, `3` |
| `ell check [files...]` | `--format`, `--descriptor-set`, `--strict`, `--validate-envoy`, `--envoy-bin`, `--diag-format` — Validate `.ell` without emitting output | `0`, `1`, `2`, `4` |
| `ell diff <left> <right>` | `--left-format`, `--right-format`, `--descriptor-set`, `--json` — Semantic xDS equivalence diff across any ELL/YAML/JSON/snapshot/`config-dump` pair | `0`, `1`, `2`, `3` |
| `ell inspect` | `--admin-url` \| `--xds-server` + `--node-id` `[--node-cluster]`, `--timeout`, `--tls`, `--ca-cert`, `--include-eds`, `--include-static`, `--include-dynamic`, `-o`, `--descriptor-set` — Pull live `/config_dump` or SotW ADS snapshot to `.ell` | `0`, `1`, `2`, `4` |
| `ell schema` | `list [prefix]` \| `describe <type_name_or_url>`, `--descriptor-set` — Introspect registered Envoy v3 schemas & Tier-1/2 mappings | `0`, `1`, `2` |
| `ell version` | `[--json]` — Print `ell` version, Go version, and bundled Envoy xDS v3 API version | `0`, `2` |

**Exit Codes**: `0` = Success / equivalent / formatted · `1` = Syntax, schema, compile, decompile, static validation, or live Envoy config rejection error · `2` = Invalid CLI usage, bad flags, or local file I/O error · `3` = `fmt --check` unformatted or `ell diff` semantic mismatch · `4` = Live Envoy Admin/ADS network error or external `envoy --mode validate` execution/timeout/missing-binary failure.

---

## 5. Canonical Running Example: End-to-End Side-by-Side (`gateway.ell` ↔ Envoy v3 Bootstrap YAML)

The canonical `gateway.ell` example exercises every architectural boundary in one realistic HTTPS API gateway: Bootstrap, LDS, downstream & upstream TLS, HCM, RDS, CDS, inline EDS, explicit wrapper zero/false values, empty submessages, duration/byte-size literals, Tier-1 sugar, Tier-2 `typed`, Tier-3 unregistered `any`, and Tier-3 `raw`.

### 5.1 Canonical ELL Source (`gateway.ell` — 149 lines including comments & blank lines; 122 non-blank/non-comment lines; 3,060 bytes)

```ell
# Canonical ELL example: HTTPS API gateway exercising Tier-1, Tier-2, and Tier-3 constructs.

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
        # Tier-2: Registered Envoy v3 extension rendered via SchemaRegistry
        filter "envoy.filters.http.buffer" {
          typed "envoy.extensions.filters.http.buffer.v3.Buffer" {
            max_request_bytes = 1MiB
          }
        }

        # Tier-3: Unregistered custom extension preserved losslessly via Any escape hatch
        filter "acme.filters.http.audit" {
          any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" {
            mode = "STRICT"
            sample_rate = 100
          }
        }

        # Tier-1: Built-in sugared HTTP filter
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

  # Tier-3: Escape hatch for any unmodeled Envoy protobuf fields on a Tier-1 resource
  raw {
    dns_lookup_family = "V4_ONLY"
  }
}
```

### 5.2 Compiled Canonical Envoy v3 Bootstrap YAML (`ell compile gateway.ell` — 133 dense YAML lines; 4,965 bytes; 8 `@type` URLs)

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

### 5.3 Readability & Fidelity Highlights

| Dimension | Envoy Bootstrap YAML | Canonical `gateway.ell` | Fidelity Guarantee |
|---|---|---|---|
| **Payload Size / Boilerplate** | 4,965 bytes · 133 dense YAML lines · 8 verbose `@type` URLs · 16+ nesting columns (`address.socket_address`, `common_tls_context`, `typed_config`, `load_assignment.endpoints[].lb_endpoints[]`) | 3,060 bytes (~38% smaller; ~50%+ smaller on multi-listener/multi-cluster configs) · 122 non-blank/non-comment lines (with explicit `{`/`}` block boundaries) · only 2 explicit `@type` URLs (Tier-2 + Tier-3) · flat top-level `listener` & `cluster` | 100% lossless round-trip verified by `equiv.CompareEnvelopes` |
| **Tier-1 Sugar, Empty Submessages & Proto3 Enum Defaults** | `listener_filters[0]` (4 lines + `@type`), `http_filters[2]` `Router` (3 lines + `@type`), `access_log[0]` (4 lines + `@type`), `endpoint.address.socket_address` (6 lines/endpoint), `lb_policy: LEAST_REQUEST`, `request_headers_to_add[0]` (omits default `append_action: APPEND_IF_EXISTS_OR_ADD` under `EmitUnpopulated: false`) | `listener_filter "tls_inspector" {}`, `router {}`, `access_log "file" { path = "/dev/stdout" }`, `endpoint "10.0.1.10:8080" { weight = 1 }`, `lb_policy = LEAST_REQUEST`, `request_headers { add { "x-gateway" = "ell" } }` | Empty `TlsInspector{}` / `Router{}` presence preserved (ADR-005 I4); non-zero `LEAST_REQUEST` emitted verbatim; `Decompile` lifts unset `append_action` (proto3 default `0`) directly into `add { ... }` |
| **Explicit Wrapper Zero / False** | `use_remote_address: false` (`BoolValue`), `max_connections: 0` (`UInt32Value`) | `use_remote_address = false`, `max_connections = 0` | Strict pointer presence (`ptr(false)` / `ptr(0)` != `nil`) enforced in IR, compiler, decompiler, and `equiv` |
| **Byte Sizes & `DataSource`** | `per_connection_buffer_limit_bytes: 65536`, `max_request_bytes: 1048576`, `body.inline_string: "ok\n"` | `per_connection_buffer_limit = 64KiB`, `max_request_bytes = 1MiB`, `body = inline("ok\n")` | `SchemaRegistry.IsByteSizeField` + exact multiple-of-1024 rule ensures `D(C(D(x))) == D(x)` |
| **Tier-2 Reflection** | `envoy.extensions.filters.http.buffer.v3.Buffer` | `typed "envoy.extensions.filters.http.buffer.v3.Buffer" { max_request_bytes = 1MiB }` | Full `protoreflect` typing + PGV `ValidateAll()` on unpacked `Buffer` |
| **Tier-3 Unregistered `Any`** | `acme.filters.http.audit.v1.AuditConfig` (`mode: STRICT`, `sample_rate: 100`) | `any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" { mode = "STRICT" sample_rate = 100 }` | Carried via `schema.UnregisteredAnyOverlay`, spliced cleanly by `DecodeWire`/`EncodeWire` without corrupting `Any.Value` or fabricating `TypedStruct` |
| **Tier-3 `raw {}` Overlay** | `dns_lookup_family: V4_ONLY` on `Cluster` | `raw { dns_lookup_family = "V4_ONLY" }` | Unmodeled Cluster field caught automatically by `fieldTracker` on decompile; collision-checked (`E3008`) on compile |

---

## 6. Phased End-to-End Implementation Build Plan

Implementation follows a **6-phase roadmap (Phase 0 through Phase 5)** aligned strictly to the acyclic package dependency DAG so teams can parallelize across independent packages without integration bottlenecks.

```text
Phase 0: Bootstrap, CI & Pinned Envoy Dependencies
   │
   ▼
Phase 1: Core Syntax & Schema/IR Foundation  [3 Parallel Streams]
   ├── Stream 1A: internal/diag (Day 1 gate) -> internal/syntax (Proposal 01)
   ├── Stream 1B: internal/ir (Proposal 02)
   └── Stream 1C: internal/schema + Wire Codecs (Proposal 02)
   │
   ▼
Phase 2: Forward Compiler (`ELL -> xDS`)  [internal/compiler, Proposal 03]
   │
   ├─────────────────────────────────────────────┐
   ▼                                             ▼
Phase 3A: Reverse Decompiler (`xDS -> ELL`)   Phase 3B: Semantic Equivalence Engine
   [internal/decompiler, Proposal 04]            [internal/equiv, Proposal 06]
   │                                             │
   └─────────────────────┬───────────────────────┘
                         ▼  (Round-Trip Loop Closed: C(D(x)) ≡ x & D(C(D(x))) == D(x))
Phase 4: CLI Tooling, Live Envoy I/O & UX  [2 Parallel Streams]
   ├── Stream 4A: internal/envoyio (Admin HTTP, SotW ADS gRPC, EnvoyValidator)
   └── Stream 4B: cmd/ell + internal/cli (8 subcommands, text/json/sarif, --merge-comments)
   │
   ▼
Phase 5: Conformance Corpus, Native Fuzzing, Benchmarks & v1.0 Release
   [test/conformance, test/fuzz, GoReleaser / OCI packaging]
```

---

### Phase 0: Repository Bootstrap, Tooling, CI Skeleton & Pinned Dependencies

- **Goal**: Establish a reproducible Go 1.23+ workspace, pin Envoy xDS v3 dependencies in lockstep with a containerized Envoy binary, and wire automated CI quality gates from Day 1.
- **Concrete Engineering Deliverables**:
  1. Initialize `go.mod` (`module github.com/envoy-little-lang/ell`, `go 1.23+`) and pin dependencies: `github.com/envoyproxy/go-control-plane`, `github.com/cncf/xds/go`, `google.golang.org/protobuf`, `gopkg.in/yaml.v3`, `google.golang.org/grpc`, and optional `buf.build/go/protovalidate`.
  2. Create `build/envoy-version.env` locking the exact `go-control-plane` module tag and the matching immutable `envoyproxy/envoy@sha256:<digest>` container image for CI validation.
  3. Create `Makefile` targets (`build`, `test`, `test-race`, `lint`, `conformance`, `fuzz-smoke`, `bench`) and `.golangci.yml` (enforcing `govet`, `errcheck`, `staticcheck`, `depguard` for package DAG rules).
  4. Commit canonical fixture `test/conformance/corpus/tier_a_edge_cases/gateway.ell` and `gateway.yaml` plus a synthetic custom `.proto` compiled to `test/conformance/testdata/custom_ext.pb` (`acme.filters.http.audit.v1.AuditConfig`) for `--descriptor-set` tests.
  5. Stand up GitHub Actions CI skeleton running `go test -race ./...`, `golangci-lint`, and a containerized Envoy binary smoke check (`envoy --version`).
- **Parallel Workstreams & Critical Path**: Single-threaded bootstrap (1–2 days); unblocks all Phase 1 streams.
- **Entry Criteria**: Signed-off `docs/BUILD_PLAN.md`, `docs/proposals/01..06-*.md`, and passing `docs/VERIFICATION_CHECKLIST.md`.
- **Exit Criteria (Measurable Gates)**:
  - `go test -race ./...` and `golangci-lint run` pass on a green CI pipeline.
  - Containerized `envoy --mode validate` runs cleanly in CI against a minimal static Bootstrap YAML.
  - `custom_ext.pb` builds reproducibly via script and loads cleanly as a binary `FileDescriptorSet`.
- **Key Technical Risks & Mitigations**:
  - *Risk*: Version skew between `go-control-plane` descriptors and the CI Envoy binary causes spurious validation failures.
  - *Mitigation*: Lock both in `build/envoy-version.env` and update them exclusively in paired upgrade PRs.

---

### Phase 1: Core Syntax (`internal/syntax`) & Foundational IR / Schema Registry / Wire Codec (`internal/diag`, `internal/schema`, `internal/ir`)

- **Goal**: Build the complete zero-dependency front-end (`internal/syntax`) and the foundational semantic/wire core (`internal/diag`, `internal/schema`, `internal/ir`) matching Proposals [01](proposals/01-syntax-parser-formatter.md) and [02](proposals/02-ir-schema-registry.md).
- **Concrete Engineering Deliverables**:
  1. **`internal/diag`** (Day 1 prerequisite): `Pos`, `Span`, `Severity`, `Diagnostic`, `HasErrors`, `Sort`, and code-namespace validation (`E/W/I` `1xxx`–`6xxx`).
  2. **`internal/syntax`** (Proposal 01):
     - `token.go`, `lexer.go`: Single-pass UTF-8 scanner, `#` comments, Roslyn-style `Leading`/`Trailing` trivia attachment, escape sequences + dedented `"""..."""`, signed numbers, overflow-free `DurationExpr`, IEC/SI `ByteSizeExpr`, `W1001`/`W1002`.
     - `cst.go`, `parser.go`: LL(1) recursive-descent parser (including `*syntax.InlineBlockExpr` for inline `typed`/`any`/`any_raw`/`unknown_fields` in `<expr>` position), three-level panic-mode recovery (`*BadItem`/`*BadExpr`), `MaxNestingDepth = 128` (`E1020`), `MaxDiagnostics = 100` (`I1001`), full `E1001`–`E1020` catalog.
     - `builder.go`, `format.go`, `merge.go`: Zero-span CST builder helpers (including `NewInlineBlock`), deterministic `Format` and error-safe `FormatSource` (returns `nil, diags` on syntax error), and pure structural `MergeComments(existing, target *File) *File` preserving unmatched comments in `merged.EOFTrivia` preceded by `# ell:unmatched-comments`.
  3. **`internal/ir`** (Proposal 02):
     - `IRDocument`, `ResourceNode`, `ResourceKind`, universal `Passthrough`, `TypedMessage`, `RawExtension`, `UnknownField` (with `Data` storing exact `protowire.ConsumeFieldValue` raw wire-value bytes), `FieldEntry`, exact `Value` sum type (`DurationValue` with overflow-free `FormatCanonical()`, `ByteSizeValue`, `EnumValue`, `DataSource`, `AddressSpec`), all Tier-1 `*Spec` structs, and `VerifyIR`.
  4. **`internal/schema`** (Proposal 02):
     - `envoyv3init` blank-import table of bundled Envoy v3 packages + `xds.type.v3.TypedStruct` + `udpa.type.v1.TypedStruct`.
     - Concurrency-safe `SchemaRegistry` (`NewRegistry`, `LoadDescriptorSet` with Kahn topological sort + idempotent `I2001` + conflict `E2002` + cycle `E2004`, isolated `localFiles`/`localTypes` never mutating global registries).
     - Single-source-of-truth Tier-1/2/3 classification (`ClassifyType`), canonical filter/access-log/socket mapping tables (`CanonicalFilterName`, `TypeURLForShortName`), and `IsByteSizeField` + `FormatByteSizeCanonical`.
     - Lossless `DecodeWire` / `EncodeWire` across all 8 `WireFormat`s (`DecodeOptions` / `DefaultDecodeOptions()`): `yaml.v3` AST → ordered JSON AST bridge (exact `int64`/`uint64` precision, anchor/alias cycle guard `E2010`, string-key enforcement `E2011`), descriptor-guided pre-/post-`protojson` `UnregisteredAnyOverlay` splice pass (never recursing blindly into `Struct`/`TypedStruct.value`), `FormatResource*` root `"@type"` emission/stripping, `FormatAuto` sniffing, **sole wire-level `/config_dump` extractor** (`ExtractConfigDumpEnvelopes`: static dedup via `BootstrapConfigDump` + unnamed content hash + `seenInlineStatic`, skipping warming/draining with `I2002`, rebasing overlays, emitting normalized `[Bootstrap (static_resources cleared), ...sorted static+dynamic resources]`), and `E2015` guard for unregistered `any_raw` on JSON/YAML emission.
- **Parallel Workstreams & Critical Path**:
  - `internal/diag` merges first (0.5 day).
  - Then **3 parallel streams** proceed simultaneously with zero blocking dependencies: **Stream 1A** (`internal/syntax`), **Stream 1B** (`internal/ir`), and **Stream 1C** (`internal/schema`).
- **Entry Criteria**: Phase 0 green CI and pinned `go.mod`.
- **Exit Criteria (Measurable Gates)**:
  - `internal/syntax`: Lossless CST byte-reconstruction test passes on 100% of fixtures; `FormatSource(FormatSource(x)) == FormatSource(x)` holds on all valid fixtures; `FormatSource` returns `nil` on all 40+ malformed `E1001`–`E1020` fixtures; parses & formats `gateway.ell` in `< 150 µs`.
  - `internal/ir`: Reflection unit test proves **every** exported `*Spec` struct embeds `ir.Passthrough` and carries `Span diag.Span`.
  - `internal/schema`: `EncodeWire` ↔ `DecodeWire` round-trips `gateway.yaml` (including nested unregistered `AuditConfig` `Any`), `TypedStruct` v3/v1, `math.MaxInt64`/`math.MaxUint64`, multi-doc YAML, xDS snapshots, and `/config_dump` with zero data loss; dynamic `custom_ext.pb` loads concurrently under `go test -race` without global registry mutation; `NewRegistry` cold init `< 50 ms`.
- **Key Technical Risks & Mitigations**:
  - *Risk*: `yaml.v3` or `encoding/json` silently rounds 64-bit integers (`> 2^53`) or coerces unquoted YAML dates/booleans (`"on"`, `"2026-01-01"`).
  - *Mitigation*: Enforce the custom ordered `jNode` AST bridge with raw lexical `jNumber` tokens and explicit YAML 1.1 string quoting, locked by dedicated regression tests in `internal/schema`.
  - *Risk*: Nested unregistered `Any` inside a registered `Any` (like `AuditConfig` inside `HttpConnectionManager`) fails `protojson` unmarshal/marshal.
  - *Mitigation*: Implement deepest-first intermediate `Any` unpack/repack in `DecodeWire` and shallowest-first JSON AST splicing in `EncodeWire` with dedicated multi-sibling nested `Any` tests.

---

### Phase 2: Forward Compiler (`internal/compiler`) & Static/Live Validation (`ELL → Envoy xDS`)

- **Goal**: Implement the complete 4-pass forward compilation pipeline translating `[]*syntax.File` into validated, deterministic Envoy xDS v3 across all 6 output `WireFormat`s (Proposal [03](proposals/03-forward-compiler.md)).
- **Concrete Engineering Deliverables**:
  1. **Pass 1 (`lower.go`, `lower_tier1.go`, `lower_expr.go`)**: Multi-file merging in CLI argument order (`E3001`–`E3003`), Tier-1 grammar binding (Bootstrap, LDS, HCM, 11 HTTP filters, RDS, CDS, EDS, SDS), `DataSource` normalization (with bare string allowed only on `DirectResponseAction.body`), `Address` shorthand vs block form, ordered header mutations, `retry_on` list/string, arbitrary-precision duration & byte-size parsing, `raw {}` and `unknown_fields {}` base64/wire-type validation (`E3011`).
  2. **Pass 2 (`sema.go`)**: Output `WireFormat` validation (`E3013`), resource routing matrix across `bootstrap-*` (`E3004`), `xds-snapshot-*` (`W3005`), and `resource-*` (including top-level `typed` routing for `--no-sugar`), `oneof` exclusivity (`E3016`), required fields (`E3017`), bounds checking (`E3007`), local symbol table cross-reference checks (`W3001`, `W3002`), and `Strict` promotion.
  3. **Pass 3 (`emit.go`, `emit_tier1.go`, `emit_tier2.go`, `emit_tier3.go`, `provenance.go`)**:
     - Tier-1 concrete `go-control-plane` v3 struct emitters tracking `populatedFields` / `populatedOneofs`, explicit wrapper zero/false allocation, empty submessage allocation, non-canonical filter/socket name overrides, and `packAnyDeterministic`.
     - Tier-2 `protoreflect` / `dynamicpb` message emitter (supporting wrappers, durations, timestamps, `Struct`, `TypedStruct`, maps with int/bool keys, open `enum(n)`, nested `Any`, deprecated-field warning `W3003`).
     - Tier-3 `raw {}` recursive non-overlapping submessage merge + collision guard (`E3008` on leaf/repeated/map-key/`oneof` collisions) and unknown-descriptor guard (`E3009`/`W3004`), `any` → placeholder `Any` + `UnregisteredAnyOverlay` (`E3010`/`I3002`), `any_raw` wire preservation, `unknown_fields` `protowire` attachment (consuming exact `UnknownField.Data` bytes), and `ProtoPath → diag.Span` `ProvenanceTable`.
  4. **Pass 4 (`validate.go`)**: Recursive PGV `ValidateAll()` across root messages and unpacked registered `Any` payloads, `protovalidate` / `I3001` handling for `dynamicpb.Message`, PGV path-to-`Span` mapping (`E3014`), `CompileOptions.SkipEncode` support (avoiding `E3012` on `any_raw` when callers only need validated `Envelopes`), unregistered `any_raw` JSON/YAML guard (`E3012`), and deterministic `schema.EncodeWire` serialization.
  5. **`CompileResult.PureProtos()`** and golden tests verifying `gateway.ell` compiles byte-for-byte to §5.2 Bootstrap YAML.
- **Parallel Workstreams & Critical Path**:
  - Within `internal/compiler`, Pass 1 (`lower_tier1.go`) and Pass 3 (`emit_tier1.go`) can be split by xDS domain (Bootstrap/LDS/HCM/RDS vs CDS/EDS/SDS/TLS) alongside Tier-2/3 reflection (`emit_tier2.go`, `emit_tier3.go`).
  - **Early Parallelism**: `internal/equiv` (Phase 3B) has **zero dependency** on `internal/compiler` and can start in parallel during Phase 2!
- **Entry Criteria**: Phase 1 exit criteria met (`internal/syntax`, `internal/ir`, `internal/schema` merged).
- **Exit Criteria (Measurable Gates)**:
  - 100% of `E3001`–`E3017`, `W3001`–`W3005`, `I3001`–`I3003` covered by positive and negative unit tests verifying exact code, severity, `Span`, and `ProtoPath`.
  - Canonical `gateway.ell` compiles to the exact Envoy v3 Bootstrap YAML in §5.2 with zero diagnostics; 50× parallel `-race` runs produce identical SHA-256 hashes.
  - All golden Bootstrap fixtures (without unregistered mock `any`) pass `envoy --mode validate` in CI.
  - Benchmarks meet `< 5 ms` p95 on `gateway.ell` and `< 100 ms` p95 on 2,000-route configs.
- **Key Technical Risks & Mitigations**:
  - *Risk*: PGV `ValidationError` uses Go PascalCase paths that diverge from proto `snake_case` inside `oneof`s and unpacked `Any` filters.
  - *Mitigation*: Walk `protoreflect.MessageDescriptor` at each PGV error level to translate PascalCase → `snake_case`, falling back to longest ancestor prefix in `ProvenanceTable` so `E3014` always carries a useful `Span`.
  - *Risk*: Upstream Envoy migration from PGV to `protovalidate` CEL rules.
  - *Mitigation*: Abstract Pass 4 behind a pluggable validator interface invoking both PGV `ValidateAll()` and `protovalidate` when `buf.validate` rules exist.

---

### Phase 3: Reverse Decompiler (`internal/decompiler`), Semantic Equivalence Engine (`internal/equiv`) & Closing the Bidirectional Round-Trip Loop

- **Goal**: Complete the reverse pipeline (`Envoy xDS → ELL`, Proposal [04](proposals/04-reverse-decompiler.md)) and the independent Protobuf Semantic Equivalence engine (`internal/equiv`, Proposal [06](proposals/06-verification-conformance.md)), proving ADR-005 Invariants 1–4 end-to-end.
- **Concrete Engineering Deliverables**:
  1. **Stream 3A — `internal/decompiler`** (Proposal 04):
     - Stage 1 (`ingest.go`): `schema.DecodeWire` integration, envelope validation (`E4007`), $O(1)$ `overlayIndex` with fail-closed unconsumed-overlay check (`E4099`).
     - Stage 2 (`configdump.go`): Delegates any raw `*adminv3.ConfigDump` passed directly via `DecompileEnvelopes`/`DecompileProtos` to `schema.ExtractConfigDumpEnvelopes` (zero duplicated wire parsing or static-resource deduplication — `internal/schema` is the sole wire-level `/config_dump` extractor) and owns post-extraction semantic checks (`W4005` redacted secrets, `W4007` missing `?include_eds`).
     - Stage 3 (`accounting.go`, `lifter.go`, `tier1_*.go`, `tier2_typed.go`): Mandatory `fieldTracker` consumed-field accounting routing every unmodeled field into `raw {}` and wire unknown fields into `unknown_fields {}` (`W4006`); all Tier-1 safety guards (non-canonical names `W4001`, header shorthand vs ordered `header` blocks, `retry_on` list vs raw string, `Address` shorthand vs block form, canonical `DataSource` constructors, overflow-free `formatCanonicalDuration`, `PreserveByteUnits` gated by `IsByteSizeField`, wrapper zero/false & empty submessage presence); `NoSugar: true` top-level `typed` lifting (`I4005`); `TypedStruct` verbatim Tier-2 preservation; `any` (`W4003`) & `any_raw` (`W4004`).
     - Stage 4 (`emit_cst.go`): Deterministic IR → zero-span CST synthesis (fixed Tier-1 order, sorted map/`typed`/`raw`/`any` keys, preserved repeated-field order) → `syntax.Format(cst)` and `DecompileStats`.
     - **Reflective Field-Accounting Mutation Test Suite**: Reflectively mutates every field of every Tier-1 Envoy v3 proto message to prove zero silent field drops.
  2. **Stream 3B — `internal/equiv`** (Proposal 06):
     - Strict dependency isolation (`TestEquivNoTranslatorImports` asserting zero imports of `syntax`/`ir`/`compiler`/`decompiler`/`cli`/`envoyio`).
     - Complete 10-rule Protobuf Semantic Equivalence engine (`CompareEnvelopes`, `CompareProtos`, `CompareSerialized`, `DefaultCompareOptions(reg)`, `EquivalenceReport.Diagnostics`, exported `*equiv.EquivError`): ascending field-number traversal, `NaN == NaN` reflexivity + signed-zero IEEE-754 bits, open enums, strict wrapper presence (`NormalizeEmptyWrapper: false`), empty submessages, order-sensitive repeated fields with 128-bit hash + bipartite permutation detection (`DiffOrderChanged`, capped at `maxPermutationLen = 256`), order-insensitive maps, recursive registered `Any` unpacking (never raw wire compare), `big.Rat`-exact `UnregisteredAnyOverlay` JSON AST comparison, `any_raw` byte comparison (`W6003`), mixed `any`/`any_raw` representation advisory (`W6004`), orphaned overlay detection (`E6004`), WKT comparators (`Duration`, `Timestamp`, `Struct`, `FieldMask`), per-field-number unknown wire field comparison (`DiffUnknownField`), and recursion depth cap `128` (`E6009`).
     - Equivalence axiom property tests (Reflexivity, Symmetry, Transitivity).
  3. **Initial Round-Trip Integration Gate**: Wire `C(D(x)) ≡_xDS x` and `D(C(D(x))) == D(x)` across `gateway.yaml` and initial Tier-A edge-case fixtures (both default and `--no-sugar`).
- **Parallel Workstreams & Critical Path**:
  - **Stream 3A (`internal/decompiler`)** and **Stream 3B (`internal/equiv`)** run completely in parallel (sharing only Component 2's locked `schema.XDSMessage` contract).
  - Converge at phase exit to close the bidirectional loop.
- **Entry Criteria**: Phase 2 merged (`internal/compiler` passing) for final round-trip gate; Stream 3B can start immediately after Phase 1.
- **Exit Criteria (Measurable Gates)**:
  - `gateway.yaml` decompiles byte-for-byte to comment-free canonical `gateway.ell` with exact `DecompileStats`.
  - 100% pass rate on the Reflective Field-Accounting Mutation Suite across all Tier-1 Envoy v3 messages.
  - `equiv.CompareEnvelopes` passes all unit, axiom (Reflexivity/Symmetry/Transitivity), and import-isolation tests under `-race`; `< 1 ms` p95 on `gateway.ell`.
  - Both $C(D(x)) \equiv_{\text{xDS}} x$ and $D(C(D(x))) =_{\text{text}} D(x)$ hold across all 7 concrete `WireFormat`s (plus `/config_dump` active projection) in both default and `--no-sugar` modes.
- **Key Technical Risks & Mitigations**:
  - *Risk*: Subtle asymmetry between Tier-1 desugaring and Tier-1 lifting breaks `D(C(D(x))) == D(x)` (e.g., byte-size rounding, header shorthand edge cases, or default enum emission).
  - *Mitigation*: Every Tier-1 lifter uses an explicit safety guard table + `fieldTracker`, and `D(C(D(x))) == D(x)` runs on every PR from Phase 3 onward.
  - *Risk*: Large `/config_dump` files produce noisy diffs due to Envoy C++ hash-map ordering of dynamic resources.
  - *Mitigation*: Deterministically group `/config_dump` resources by kind and sort by `Name`, emitting the canonical normalized `[Bootstrap (static_resources cleared), ...sorted static+dynamic resources]` projection.

---

### Phase 4: CLI Tooling, Live Envoy Admin/ADS Integration & Developer UX (`cmd/ell`, `internal/cli`, `internal/envoyio`)

- **Goal**: Package the entire toolchain behind the ergonomic, scriptable `ell` CLI binary with live Envoy Admin/ADS inspection, `envoy --mode validate` integration, multi-format diagnostics, `ell diff`, `ell schema`, and `--merge-comments` (Proposal [05](proposals/05-cli-tooling-ux.md)).
- **Concrete Engineering Deliverables**:
  1. **Stream 4A — `internal/envoyio`**:
     - `AdminClient`: HTTP/HTTPS `/config_dump` (`?include_eds`), dedicated `http.Transport` timeouts, custom `--ca-cert` TLS pool, bounded `io.LimitReader` (`128 MiB` default, `E5103`), non-200 error reporting (`E5102`).
     - `ADSClient`: Envoy xDS v3 **SotW ADS** (`StreamAggregatedResources`) two-wave collector (Wave 1 wildcard CDS+LDS + immediate nonce/version ACK → reference extraction → Wave 2 targeted EDS/RDS/SDS with `500ms` quiescence cutoff `W5102` and deterministic `LDS → RDS → CDS → EDS → SDS` envelope sorting).
     - `EnvoyValidator`: Format guard (`E5201`), binary resolution (`--envoy-bin` → `ELL_ENVOY_BIN` → `PATH`, `E5202`), `0600` temp file with `defer os.Remove`, `exec.CommandContext` + `WaitDelay`, Envoy stderr pattern extraction (`E5203` exit `1` vs timeout `E5204` / crash `E5205` exit `4`).
  2. **Stream 4B — `cmd/ell` & `internal/cli`**:
     - Dependency-injected `cli.Run(ctx, args, cli.IO)` with zero global mutable state and signal-aware `main.go`.
     - All 8 subcommands (`compile`, `decompile`, `fmt`, `check`, `diff`, `inspect`, `schema`, `version`), UNIX stdin/stdout (`-`), atomic same-directory temp-file + `Sync()` + `Rename()` writes (preserving permissions and skipping mtime churn on no-op `ell fmt -w`).
     - Strict exit-code precedence classifier (`0`–`4`) and full `E5001`–`E5205` / `W5xxx` / `I5201` catalog.
     - Diagnostic renderers: Rust/Clang-style `text` (with `SourceCache` excerpts, UTF-8 caret spans, `ProtoPath`, `Hint`, TTY/`NO_COLOR` auto-detection), structured `json`, and OASIS **SARIF v2.1.0** (`--diag-format sarif`).
     - `--merge-comments <existing.ell>` orchestration (`syntax.MergeComments` + `syntax.Format`), `ell diff` multi-format auto-pairing (`ell` vs `ell`/YAML/JSON/snapshot/`config-dump`), and `ell schema list` / `describe` (emitting ready-to-paste Tier-2 `typed` skeletons).
- **Parallel Workstreams & Critical Path**:
  - **Stream 4A (`internal/envoyio`)** and **Stream 4B (`internal/cli` + `cmd/ell`)** develop in parallel behind the `AdminFetcher`, `ADSFetcher`, and `ConfigValidator` interfaces.
- **Entry Criteria**: Phase 3 exit criteria met (all core libraries complete and passing round-trip tests).
- **Exit Criteria (Measurable Gates)**:
  - Complete in-process CLI test suite (`cli.Run`) covers all 8 subcommands, all 5 exit codes (`0`–`4`) and precedence rules, atomic write failure safety, `ell diff` format-pair matrix, and `--merge-comments`.
  - Emitted `--diag-format sarif` validates cleanly against the official OASIS SARIF 2.1.0 JSON Schema in unit tests.
  - Mock `httptest` Admin server, in-process `bufconn` SotW ADS gRPC server, and `TestHelperProcess` fake Envoy tests pass 100% under `-race`.
  - Cold CLI startup (`ell version`, `ell fmt` skipping `SchemaRegistry` init) meets `< 50 ms` p95; `ell check --validate-envoy` passes against the pinned CI Envoy container.
- **Key Technical Risks & Mitigations**:
  - *Risk*: Envoy stderr formatting drifts across releases, weakening `E5203` `ProtoPath` extraction.
  - *Mitigation*: Treat `ProtoPath` extraction as best-effort enrichment while always preserving the scrubbed primary Envoy error message; maintain multi-version Envoy stderr fixtures.
  - *Risk*: Control-plane ADS servers omit optional Wave-2 types (e.g., no SDS/EDS) and would otherwise hang until `--timeout`.
  - *Mitigation*: Enforce bounded `QuiescenceTimeout` (`500ms`) after Wave-1 responses and emit actionable `W5102` partial-snapshot warnings.
  - *Risk*: Live ADS SDS snapshots may expose unredacted private keys.
  - *Mitigation*: Emit a clear `stderr` advisory whenever SDS secrets are retrieved via `--xds-server` and never echo secret payloads in diagnostics or `--stats`.

---

### Phase 5: Conformance Corpus, Native Go Fuzzing, Performance Hardening & v1.0 Release Readiness

- **Goal**: Build the full multi-tier real-world Envoy conformance corpus, wire continuous native Go fuzzing and structured protobuf mutation tests, verify all latency/memory budgets, and ship signed v1.0 release artifacts (Proposal [06](proposals/06-verification-conformance.md)).
- **Concrete Engineering Deliverables**:
  1. **Multi-Tier Conformance Corpus (`test/conformance`)**:
     - **Tier A — Edge Cases (40+ fixtures)**: `gateway.ell`, all 9 wrapper types at zero/false, empty submessages, non-canonical names, `TypedStruct` v3 & udpa v1, unregistered JSON `Any`, `any_raw` binary, unknown wire fields, `raw {}` at root & nested depths, header fallbacks, `retry_on` non-canonical strings, UDP/Pipe/Internal `Address`, `enum(99)`, extreme `Duration`/byte sizes, `--descriptor-set` custom filters.
     - **Tier B — Official Envoy Examples (25+ fixtures)**: Curated v3 snapshots from `envoyproxy/envoy/examples/` (front-proxy, mTLS, gRPC-HTTP transcoding, `ext_authz`, `local_ratelimit`, RBAC, fault injection, CORS, gzip/brotli, Lua, weighted routing, dynamic ADS bootstrap).
     - **Tier C — Real-World Control Plane & Admin (15+ fixtures)**: Istio sidecar/gateway snapshots, Envoy Gateway multi-listener configs, `/config_dump` with `?include_eds`, deduplicated static + redacted secrets (`W4005`), and a 10 MB `/config_dump` stress fixture.
     - Run full ADR-005 matrix (`C-1a`, `C-1b --no-sugar`, `C-2a`, `C-2b`, `C-3` $N=5$ determinism, `C-4`, and `C-5` containerized `envoy --mode validate` oracle on all `envoy_validatable: true` fixtures).
  2. **Native Go Fuzzing & Structured Mutation Suite (`test/fuzz`)**:
     - Four fuzz targets seeded from the corpus: `FuzzSyntaxParseFormat`, `FuzzDecompileCompileRoundTrip`, `FuzzCompileDecompileIdempotence`, and `FuzzEquivSymmetryReflexivity`.
     - Deterministic seeded `mutation_test.go` (fixed seed `0xE112026`) asserting zero false positives on non-semantic wire/map/format mutations and zero false negatives on semantic mutations.
     - Nightly CI fuzzing workflow (`-fuzztime=5m` per target) + PR deterministic regression replay (`go test ./test/fuzz/...`).
  3. **Performance & Memory Profiling**:
     - End-to-end benchmark suite verifying all component targets (`gateway.ell`: syntax `< 150 µs`, compile `< 5 ms`, decompile `< 5 ms`, equiv `< 1 ms`; CLI cold startup `< 50 ms`; 10 MB `/config_dump` round-trip `< 2.0 s` and `< 350 MiB` peak heap).
  4. **Release Packaging & Documentation**:
     - GoReleaser configuration for static cross-compiled binaries (`linux/darwin` `amd64/arm64`), SBOM & SHA-256 checksums, Homebrew formula, distroless OCI image (`ghcr.io/envoy-little-lang/ell`), user quickstart guide, and ELL language reference.
- **Parallel Workstreams & Critical Path**:
  - Corpus curation (Tier A/B/C), fuzz/mutation harness authoring, and release packaging run in parallel; performance profiling runs once the full corpus is wired.
- **Entry Criteria**: Phase 4 exit criteria met (`ell` binary feature-complete across all 8 subcommands).
- **Exit Criteria (Measurable v1.0 Release Gates)**:
  - **80+ corpus fixtures** (40+ Tier A, 25+ Tier B, 15+ Tier C) pass 100% of ADR-005 invariants (`I1`–`I4`) in both default and `--no-sugar` modes under `go test -race`.
  - 100% of `envoy_validatable: true` corpus fixtures pass `envoy --mode validate` against the pinned Envoy container.
  - All 4 fuzz targets run clean for $\ge 30$ minutes total pre-release soak with zero panics, zero round-trip violations, and zero idempotence failures.
  - All latency and memory budgets in Proposals 01–06 met on 4-vCPU Linux CI runners; $\ge 90\%$ coverage on core packages (`syntax`, `schema`, `compiler`, `decompiler`, `equiv`).
  - Reproducible release binaries built and smoke-tested across `linux/amd64`, `linux/arm64`, `darwin/amd64`, and `darwin/arm64`.
- **Key Technical Risks & Mitigations**:
  - *Risk*: Real-world Envoy examples or Istio/Envoy Gateway dumps expose unmodeled edge cases (deprecated fields, subtle YAML quoting, or huge `/config_dump` memory spikes).
  - *Mitigation*: Schedule Phase 5 as a dedicated hardening phase (not an afterthought), feeding every newly discovered edge case permanently into `test/conformance/corpus/` and `test/fuzz/testdata/` before tagging v1.0.

---

## 7. Post-v1 Roadmap & Extension Hooks

The v1 architecture intentionally reserves clean extension hooks for high-value post-v1 capabilities without compromising Core ELL's declarative bidirectional guarantees:

1. **IDE / Language Server Protocol (`ell lsp`) & Editor Grammars**:
   - Reuse `internal/syntax` (exact byte spans, panic-mode recovery, `*BadItem`/`*BadExpr`), `internal/schema` (`DescribeType` hover docs & field completion), and `internal/compiler` (incremental per-file `LowerCST` + `ProvenanceTable`) to power VS Code, Neovim, and JetBrains diagnostics, hover, go-to-definition (`route` → `cluster`, `sds` → `secret`), format-on-save, and "Paste Envoy YAML as ELL" code actions, paired with 1:1 Tree-sitter and TextMate grammars.
2. **Delta xDS (`DeltaAggregatedResources`) & Live Hot-Reload (`ell watch`)**:
   - Extend `internal/envoyio` with `--xds-protocol sotw|delta` on `ell inspect`, add a binary wire target (`xds-proto-bin`) to `schema.WireFormat`, and introduce `ell watch` to recompile `.ell` on save, validate with Envoy, or serve an in-memory local `go-control-plane` ADS snapshot server for rapid local iteration.
3. **Optional One-Way Template / Overlay Preprocessor (Strictly Above Core ELL)**:
   - Any future parameterization, environment overlays, or shared module composition sits strictly *above* `internal/syntax` / `LowerCST` as an optional one-way expansion pass emitting standard declarative `.ell` files — keeping Core ELL 100% bidirectionally round-trippable.
4. **Full `protovalidate` CEL Execution & Multi-File Decompilation**:
   - Enable `buf.build/go/protovalidate` across all Envoy v3 and `--descriptor-set` `dynamicpb` messages (upgrading `I3001` skips into full `E3014` CEL validations), and add `--split-by-kind` / scoped listener-closure filtering to `ell decompile` for 50+ MB production `/config_dump` files.
5. **Ecosystem Integrations & Continuous Fuzzing**:
   - Envoy Gateway / Istio `EnvoyFilter` snippet converters (`ell decompile --from envoy-filter`), shell completions (`ell completion bash|zsh|fish`), differential two-Envoy `/config_dump` behavioral oracle, and continuous OSS-Fuzz / ClusterFuzzLite integration.
