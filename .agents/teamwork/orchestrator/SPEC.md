# Envoy Little Language (ELL) — Master Architecture & Design Specification

> **Document Purpose**: Authoritative specification and architectural contract for designing and planning the **Envoy Little Language (`ELL`)** project. All component design proposals (`docs/proposals/01-*.md` through `docs/proposals/06-*.md`), the end-to-end build plan (`docs/BUILD_PLAN.md`), and the verification checklist (`docs/VERIFICATION_CHECKLIST.md`) MUST conform to the decisions, types, interfaces, grammar rules, and invariants locked in this specification.
>
> **Deliverable Nature**: This engagement produces **design proposals, an end-to-end build plan, and a verification checklist** under `docs/` (Markdown documentation). No compiler implementation code is written in this phase.

---

## 1. Non-Negotiable Constraints (from `ORIGINAL_REQUEST.md` & `README`)

1. **Core Problem**: Envoy xDS configuration is extremely verbose. ELL is a little language enabling Envoy configuration to be **read and written** concisely.
2. **Automatic Bidirectional Translation**: Translation between ELL and Envoy xDS MUST be **automatic** (via a CLI/library tool) and **bidirectional** (`ELL -> Envoy xDS` and `Envoy xDS -> ELL`).
3. **High-Level Decomposition & Build Plan**: Deliver a clear high-level architectural decomposition and a phased end-to-end build plan (`docs/BUILD_PLAN.md`).
4. **Refined Component Design Proposals**: Every component in the decomposition MUST have a dedicated, refined design proposal specifying its internal architecture, responsibilities, non-goals, and cross-component interfaces.
5. **Independent Cross-Component Verification**: All component proposals MUST be verified against a written checklist (`docs/VERIFICATION_CHECKLIST.md`) for mutual consistency, full bidirectional coverage, and contradiction-free cross-component boundaries.

---

## 2. Resolved Open Decisions (Architecture Decision Record Summary)

The following open questions from `README` are **resolved and locked** across all proposals:

### ADR-001: Project Name, Language Name, CLI Binary, and File Extension
- **Decision**:
  - **Language Name**: **ELL** (*Envoy Little Language*)
  - **CLI Binary**: `ell`
  - **File Extension**: `.ell`
  - **Go Module Path**: `github.com/envoy-little-lang/ell`
- **Rationale**: Directly reflects `README` ("Envoy little language"), is concise to type in CLI workflows (`ell compile`, `ell decompile`, `ell fmt`), and has no collision with common developer extensions.
- **Rejected Alternatives**:
  - `.el` — collides with Emacs Lisp.
  - `.envoy` — verbose and ambiguous with raw Envoy Bootstrap YAML/JSON files.
  - `.xds` — implies wire-level xDS protobuf/JSON payloads rather than the human-centric DSL.

### ADR-002: Implementation Language & Tech Stack
- **Decision**: **Go 1.23+** using:
  - **`github.com/envoyproxy/go-control-plane`**: Official Envoy xDS v3 Go protobuf types and descriptors (LDS, RDS, CDS, EDS, SDS, Bootstrap, and Envoy core/extension filters).
  - **`google.golang.org/protobuf`**: `protoreflect`, `protoregistry`, `protojson`, `protodesc`, `dynamicpb`, and well-known types (`anypb`, `wrapperspb`, `durationpb`, `structpb`) for schema-driven reflection, dynamic custom `FileDescriptorSet` loading, and canonical Protobuf JSON mapping.
  - **`gopkg.in/yaml.v3`**: YAML parsing/emission with line/column locations and a deterministic `yaml.v3` AST → JSON bridge inside `internal/schema` that preserves exact `int64`/`uint64` lexical precision (no `float64` coercion), resolves YAML anchors/aliases and multi-document `---` streams, disables implicit timestamp coercion on string fields, and rejects non-string YAML map keys cleanly.
  - **Canonical `protojson` settings**: Output serialization locks `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}` so emitted Envoy JSON/YAML always uses canonical Envoy `snake_case` field names (`static_resources`, `connect_timeout`), never `camelCase`.
  - **Hand-written recursive-descent lexer/parser** producing a lossless Concrete Syntax Tree (CST) with attached trivia (comments & whitespace) for deterministic formatting and high-quality error recovery.
  - **Static xDS validation**: Generated PGV (`ValidateAll()`) on compiled `go-control-plane` v3 structs, complemented by optional live validation via `envoy --mode validate`. For dynamically loaded `--descriptor-set` `dynamicpb.Message` instances (which lack generated `ValidateAll()` methods), the compiler runs `protovalidate` when `buf.validate` rules are present or emits informational diagnostic `I3001` noting that static PGV validation was skipped for custom dynamic types.
- **Rationale**: `envoyproxy/go-control-plane` is the first-class Envoy xDS ecosystem SDK (used by Istio, Envoy Gateway, Contour, Cilium). `protoreflect` + `dynamicpb` enables runtime reflection over all ~1,000+ Envoy v3 protobuf messages and user-supplied custom filter descriptors (`--descriptor-set`) without code generation, while Go produces a fast, zero-dependency single static binary.
- **Rejected Alternatives**:
  - *Rust*: Lacks an official Envoy-maintained xDS v3 crate equivalent to `go-control-plane`; canonical `protojson` `google.protobuf.Any` handling and runtime `FileDescriptorSet` reflection require heavy custom plumbing.
  - *TypeScript / Python*: Slower startup/schema initialization, runtime dependency packaging burden, and weaker official Envoy xDS protobuf packaging.

### ADR-003: Target Envoy xDS Scope & Three-Tier Support Model
- **API Version**: **Envoy xDS v3** exclusively (v2 was removed in Envoy 1.18+). ELL files accept an optional top-level `envoy_api = "v3"` attribute (defaults to `"v3"`).
- **Three-Tier Coverage Architecture** (keeps the language *little* while guaranteeing **100% lossless coverage** of all Envoy xDS v3 configs):
  - **Tier 1 — First-Class Sugared ELL Constructs**: Concise, idiomatic syntax covering common Envoy v3 resources:
    - **Bootstrap** (`envoy.config.bootstrap.v3.Bootstrap`): `node`, `admin`, `static_resources`, `dynamic_resources`, `layered_runtime`, `stats_sinks`, `overload_manager`.
    - **LDS** (`envoy.config.listener.v3.Listener`): `address`, `listener_filter` (`tls_inspector`, `http_inspector`, `proxy_protocol`), `filter_chain` with `match` (SNI, ALPN, transport protocol, CIDR/port), `tls` (`DownstreamTlsContext`), `http_connection_manager`, `tcp_proxy`, `per_connection_buffer_limit`.
    - **HCM & Common HTTP Filters** (`envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager`): `stat_prefix`, `route_config` (inline) or `rds`, `access_log`, `http_filters` with Tier-1 shorthands (`router`, `cors`, `rbac`, `ext_authz`, `jwt_authn`, `local_ratelimit`, `lua`, `compressor`, `fault`, `health_check`, `grpc_web`), timeouts, `use_remote_address`, `upgrade_configs`.
    - **RDS** (`envoy.config.route.v3.RouteConfiguration`): `virtual_host`, `domains`, `route` (`match` by `prefix`/`exact`/`regex`/headers/query params; actions `forward` to cluster or `weighted_clusters`, `redirect`, `direct_response`), `retry_policy`, `timeout`, `request_headers` / `response_headers`, `typed_per_filter_config`.
    - **CDS** (`envoy.config.cluster.v3.Cluster`): `type` (`STATIC`, `STRICT_DNS`, `LOGICAL_DNS`, `EDS`, `ORIGINAL_DST`), `connect_timeout`, `lb_policy`, `per_connection_buffer_limit`, `circuit_breakers`, `outlier_detection`, `health_check` (HTTP/TCP/gRPC), `tls` (`UpstreamTlsContext`), `endpoints` (inline `load_assignment`) or `eds`, `http2` / upstream protocol options.
    - **EDS** (`envoy.config.endpoint.v3.ClusterLoadAssignment`): `locality` (`region`, `zone`, `sub_zone`), `endpoint` (address/port, `weight`, `health_status`, `priority`), `policy`.
    - **SDS** (`envoy.extensions.transport_sockets.tls.v3.Secret` & inline TLS contexts): `tls_certificate`, `validation_context`, `session_ticket_keys`, `generic_secret`.
  - **Tier 2 — Schema-Driven Generic Typed Blocks (`typed "<full_proto_name_or_type_url>" { ... }`)**:
    - Any Envoy v3 protobuf message registered in `go-control-plane` OR dynamically loaded via `--descriptor-set <file.pb>` that lacks Tier-1 sugar is compiled/decompiled automatically via `protoreflect` with full type-checking, duration/byte/enum literal formatting, and `google.protobuf.Any` packing/unpacking.
    - **Explicit `TypedStruct` rule**: `type.googleapis.com/xds.type.v3.TypedStruct` and `type.googleapis.com/udpa.type.v1.TypedStruct` are **registered** Envoy/xDS protobuf messages and are handled as Tier-2 `typed` blocks preserving their exact `@type`, `type_url`, and `value` (`google.protobuf.Struct`) shape verbatim — NEVER silently synthesized for or conflated with Tier-3 `any`.
  - **Tier 3 — Lossless Opaque Escape Hatches**:
    - `raw { ... }`: Allowed inside **any** Tier-1 or Tier-2 block (including `bootstrap` and nested Tier-1 blocks such as `filter_chain`, `http_connection_manager`, `virtual_host`, `route`, `tls`, `health_check`, etc.) to carry unmodeled protobuf fields on that message using canonical proto `snake_case` field names. Setting a leaf field, repeated field, map key, or `oneof` branch in `raw {}` that collides with a Tier-1-populated field is a compile error (`E3008`, never silent overwrite); for a message-typed child field already partially populated by Tier-1 (e.g., `common_tls_context` inside `tls {}`, `endpoint` inside `endpoint {}`, `header` inside `header {}`), `raw {}` performs recursive non-overlapping submessage merge (still raising `E3008` on any inner leaf/repeated/map-key/`oneof` collision). An unrecognized field name absent from the loaded descriptor is a compile error (`E3009`) unless `CompileOptions.AllowUnknownRawFields` is enabled or a descriptor set defining it is supplied.
    - `any "<type_url>" { ... }`: Carries an unregistered `google.protobuf.Any` extension whose payload is structured JSON/YAML (preserving fields losslessly when no descriptor is available). Carried outside `anypb.Any.Value` via `schema.XDSMessage.UnregisteredAnys` and spliced in `internal/schema`'s pre-/post-`protojson` pass (see §4.3).
    - `any_raw "<type_url>" { value_base64 = "..." }`: Carries an unregistered binary `google.protobuf.Any` payload (e.g., received over gRPC ADS) as exact base64 protobuf wire bytes directly in `anypb.Any{TypeUrl, Value}`. Serializing an unregistered `any_raw` to JSON/YAML without a `--descriptor-set` emits `E3012` (since JSON requires a descriptor to decode wire bytes); binary/envelope round-trip is lossless.
    - `unknown_fields { field { number = <int> wire_type = <int> data_base64 = "<b64>" } ... }`: Preserves raw protobuf unknown fields (preserving repeated occurrences and order) on any Tier-1/Tier-2 block when decompiling binary xDS payloads containing forward-compatible fields.
- **Supported Input & Output Formats** (unified `schema.WireFormat` enum, §4.3):
  - **Bootstrap YAML** (`bootstrap-yaml`, default compile output) and **Bootstrap JSON** (`bootstrap-json`).
  - **Standalone Resource YAML/JSON** (`resource-yaml`, `resource-json`, supporting multi-document YAML `---` and JSON arrays/objects).
  - **xDS Snapshot / DiscoveryResponse Bundle** (`xds-snapshot-yaml`, `xds-snapshot-json`, structured by `listeners`, `routes`, `clusters`, `endpoints`, `secrets`, interoperable with `go-control-plane` cache snapshots).
  - **Envoy Admin `/config_dump` JSON** (`config-dump`, decompile input only; supports static and dynamic active resources and `/config_dump?include_eds`). **Single-owner extraction & normalized projection rule**: `schema.DecodeWire(..., FormatConfigDump, ...)` (backed by `ExtractConfigDumpEnvelopes`) is the **sole wire-level extractor** of `envoy.admin.v3.ConfigDump`. It deduplicates static resources (named entries with `BootstrapConfigDump.bootstrap.static_resources` authoritative, unnamed entries by content hash, and inline `static_route_configs`/`static_endpoint_configs` via `seenInlineStatic`), skips warming/draining resources (`I2002`), rebases `UnregisteredAnyOverlay.ProtoPath` relative to each extracted envelope root, and outputs a **canonical normalized projection**: `[Bootstrap (with static_resources.{listeners,clusters,secrets} cleared; retaining all other Bootstrap fields/passthrough), ...all included static + dynamic resources sorted deterministically by (ResourceKind priority, Name)]`. Because `/config_dump` adds admin metadata (`last_updated`, `version_info`, warming/draining state) and Envoy redacts secrets (`[redacted]`), `/config_dump` decompilation is a **config-payload projection** (redacted secrets emit warning `W4005`; Invariant 1 holds as `C(D(x), FormatResourceYAML) ≡_xDS DecodeWire(x, FormatConfigDump)` for both static-only and mixed static+dynamic dumps).

### ADR-004: Core Language Design Philosophy & Syntax Style
- **Declarative, Non-Turing-Complete Core**:
  - Core ELL (v1) is **strictly declarative** (no loops, conditionals, functions, or arbitrary string templating).
  - *Rationale*: General-purpose imperative or macro constructs break automatic reverse translation (`Envoy xDS -> ELL`). Any future templating/overlay layer must sit strictly *above* core ELL as an optional one-way preprocessor so core ELL remains 100% bidirectionally round-trippable.
- **Uniform, Regular Block-and-Attribute Grammar (LL(1))**:
  - Every block body (including the top-level file) consists exclusively of two statement kinds:
    1. **Attribute**: `(<ident> | <string>) = <expr>`
    2. **Block**: `<ident> <string>* { <stmt>* }`
  - **Comments**: `#` line comments ONLY (clean, unambiguous with URLs/regexes, matches YAML/HCL conventions). Preserved losslessly in CST and by `ell fmt`.
  - **Type-Aware Literals & Constructors** in `<expr>`:
    - Strings (`"..."` with standard escapes, and raw/multiline strings `"""..."""`)
    - Signed numbers (integers `42`, `-1`, floats `0.5`, `-0.5`)
    - Booleans (`true`, `false`) and `null` (only valid in JSON/Struct contexts)
    - Bare Enum Identifiers (`ROUND_ROBIN`, `STRICT_DNS`, `TLSv1_2`) + unknown-enum fallback `enum(99)`
    - **Durations** (`google.protobuf.Duration`): Accepts optional leading `-`, units `ns`, `us` (`µs`), `ms`, `s`, `m`, `h`, compound forms (`1m30s`), and fractional literals (`1.5s`). **Canonical decompile rule** (total across full `durationpb.Duration` range without `int64` overflow): zero → `0s`; negative → `-` + canonical magnitude; if `nanos == 0`: exact hours (`sec % 3600 == 0`) → `<N>h`, else exact minutes (`sec % 60 == 0`) → `<N>m`, else `<N>s`; if `sec == 0 && nanos != 0`: exact ms → `<N>ms`, else exact us → `<N>us`, else `<N>ns`; if `sec != 0 && nanos != 0`: stripped decimal seconds (e.g. `1.5s`).
    - **Byte Sizes**: `64KiB`, `1MiB`, `10MB` accepted on compile for any integer or integer-wrapper field. **Canonical decompile rule**: emit `KiB`/`MiB`/`GiB` ONLY when `PreserveByteUnits` is true, `SchemaRegistry.IsByteSizeField(fd)` returns `true` (proto field name ends in `_bytes` or `_byte_size`, or appears in `SchemaRegistry`'s curated byte-size field table), AND the value is an exact positive multiple of 1024; otherwise emit a plain decimal integer.
    - **Lists**: `[expr, ...]` and **Objects/Maps**: `{ (<ident> | <string>) = expr, ... }` (quoted string keys support dotted/slashed keys like `"envoy.lb"`, `"a.b/c"`, and stringified integer protobuf map keys like `"404"` for `map<uint32, ...>`).
    - **Inline Block Expressions** (`<ident> <string>* { <stmt>* }` in `<expr>` position, parsed as `*syntax.InlineBlockExpr`): Allows `typed "..." { ... }`, `any "..." { ... }`, `any_raw "..." { ... }`, and `unknown_fields { ... }` as attribute values, list elements, or map values (e.g., `map<K, google.protobuf.Any>` such as `typed_per_filter_config`, `repeated Any`, and singular `Any` attributes in Tier-2 `typed` / `raw {}` / `--no-sugar`), keeping ELL strictly LL(1).
    - **Typed Constructors**: `file("...")`, `inline("...")`, `inline_bytes("...")`, `env("...")`, `sds("...")`, `enum(n)`. **Canonical `DataSource` rule**: ALL `envoy.config.core.v3.DataSource` fields (including `TlsCertificate`, `ValidationContext`, and `DirectResponseAction.body`) canonically decompile to `file("...")` / `inline("...")` / `inline_bytes("...")` / `env("...")` (or block form when extra fields such as `watched_directory` are present). Bare string literals are accepted as a compile-time convenience shorthand on `DirectResponseAction.body` only, and canonically decompile to `inline("...")`.
  - **Tier-1 Lossless Fallback Conventions (Locked Across M1–M4)**:
    - **Network filters & transport sockets**: Inside `filter_chain`, Tier-1 `http_connection_manager { ... }` and `tcp_proxy { ... }` coexist in strict declaration order with generic `network_filter "<name>" { typed "..." { ... } | any "..." { ... } | any_raw "..." { ... } }`. Non-TLS transport sockets use `transport_socket "<name>" { typed "..." { ... } | any "..." { ... } }`.
    - **Addresses (`envoy.config.core.v3.Address`)**: String shorthand (`"0.0.0.0:8443"`, `"[::1]:8080"`, `"unix:///var/run/envoy.sock"`) is canonical for default TCP `SocketAddress` and simple `Pipe`; block form (`address { ip = "..." port = 8443 protocol = UDP ipv4_compat = true }`, `address { pipe { path = "..." mode = 384 } }`, `address { envoy_internal { server_listener_name = "..." } }`) preserves all non-default `Address` variants losslessly.
    - **Header mutations (`request_headers` / `response_headers`)**: Shorthand `add { "k" = "v" }` (`APPEND_IF_EXISTS_OR_ADD`) and `set { "k" = "v" }` (`OVERWRITE_IF_EXISTS_OR_ADD`) are emitted on decompile ONLY when lossless (uniform action, unique keys, no interleaved actions, no `keep_empty_value`/deprecated `append`); otherwise decompiler emits ordered `header "<key>" { value = "..." append_action = ... keep_empty_value = ... }` blocks preserving exact list order, duplicates, and all fields.
    - **`retry_on` comma-string rule**: `retry_on = ["5xx", "reset"]` joins with `","`. Decompiler emits a list ONLY when `strings.Join(parts, ",") == raw` with trimmed non-empty tokens; otherwise emits the raw string `retry_on = "5xx, reset"` losslessly.
    - **Block labels**: Empty labels (`listener "" {}`) and optional labels (e.g., unnamed `route {}` vs named `route "api_route" {}`) are permitted wherever Envoy xDS allows unnamed entries.
- **Bootstrap vs. Standalone xDS, `--no-sugar` Top-Level `typed`, & Multi-File Compilation Semantics**:
  - Top-level blocks: `bootstrap`, `listener`, `route_config`, `cluster`, `endpoints`, `secret`, `typed`.
  - **Multi-file compilation (v1)**: Core ELL v1 has **no `import`/`include` statement**. Multiple `.ell` files passed on the CLI are merged in argument order into a single `IRDocument`. Duplicate `bootstrap` blocks produce `E3001`; duplicate non-empty `(ResourceKind, Name)` definitions produce `E3002`; conflicting `envoy_api` directives across files produce `E3003`.
  - **Top-level `typed` blocks (`--no-sugar` round-trip)**: Top-level `typed "<full_proto_name>" { ... }` blocks are routed by their resolved Envoy v3 protobuf type identically to their Tier-1 equivalents (`Bootstrap` → bootstrap root; `Listener`/`Cluster`/`Secret` → `static_resources` in `bootstrap-*` or LDS/CDS/SDS in `xds-snapshot-*`; `RouteConfiguration`/`ClusterLoadAssignment` → RDS/EDS in `xds-snapshot-*` or standalone docs in `resource-*`, and `E3004` in `bootstrap-*`), guaranteeing `C(D(x, NoSugar: true)) ≡ x`.
  - In `bootstrap-yaml` / `bootstrap-json` target format: `bootstrap` populates top-level `Bootstrap` fields; top-level `listener`, `cluster`, and `secret` blocks populate `Bootstrap.static_resources.{listeners, clusters, secrets}`. Top-level `route_config` or `endpoints` (including those extracted from `/config_dump`) produce `E3004` advising the user to inline them or target `xds-snapshot-*` / `resource-*`.
  - In `xds-snapshot-yaml` / `xds-snapshot-json` target format: top-level `listener` (LDS), `route_config` (RDS), `cluster` (CDS), `endpoints` (EDS), and `secret` (SDS) populate the corresponding xDS resource collections. A top-level `bootstrap` block emits warning `W3005` (ignored in snapshot output, or error under `--strict`).
  - In `resource-yaml` / `resource-json` target format: When `doc.Bootstrap != nil`, `CompileIR` emits `[Bootstrap (with static_resources.{listeners,clusters,secrets} cleared), ...each top-level resource as a standalone document]`; when `doc.Bootstrap == nil`, each top-level resource emits as a standalone document. Every standalone `FormatResource*` document injects `"@type": "type.googleapis.com/<full_proto_name>"` (and `DecodeWire` reads & strips `"@type"` before `protojson.Unmarshal` with `DiscardUnknown: false`), ensuring lossless round-tripping for both static-only and mixed static+dynamic `/config_dump` projections (`C(D(x), FormatResourceYAML) ≡_xDS DecodeWire(x, FormatConfigDump)`).

### ADR-005: Bidirectional Translation & Round-Trip Fidelity Contract
Let $C: \text{ELL} \to \text{xDS}$ (`Compile`), $D: \text{xDS} \to \text{ELL}$ (`Decompile`), $F: \text{ELL} \to \text{ELL}$ (`Format`), and $\equiv_{\text{xDS}}$ denote **Protobuf Semantic Equivalence** (defined formally in Component 6).

1. **Invariant 1 — Lossless xDS Round-Trip (Primary Correctness Law)**:
   $$\forall x \in \text{ValidXDS}: \quad C(D(x)) \equiv_{\text{xDS}} x$$
   Every valid Envoy xDS v3 configuration MUST decompile to valid, formatted ELL and compile back to a semantically equivalent Envoy xDS configuration, with **zero silent field drops**. Any field/extension not covered by Tier-1 sugar MUST fall back deterministically to Tier-2 (`typed`) or Tier-3 (`raw` / `any` / `any_raw` / `unknown_fields`).
2. **Invariant 2 — Canonical Decompile Idempotence**:
   $$\forall x \in \text{ValidXDS}: \quad D(C(D(x))) =_{\text{text}} D(x)$$
   Decompiling the compiled output of any decompiled xDS produces **byte-for-byte identical** ELL source. Similarly, formatter idempotence holds: $\forall e \in \text{ValidELL}: F(F(e)) =_{\text{text}} F(e)$.
3. **Invariant 3 — Determinism**:
   Both $C$ and $D$ are pure, deterministic functions of their inputs and options. Map keys (e.g., `typed_per_filter_config`, `filter_metadata`) are emitted in lexicographical order; repeated fields strictly preserve evaluation order (e.g., `http_filters`, `routes`, `filter_chains`, `listener_filters`).
4. **Invariant 4 — Proto3 Presence, Wrapper Types, Empty Submessages, and Non-Default Names**:
   - **Wrapper types** (`BoolValue`, `UInt32Value`, `Int32Value`, `DoubleValue`, `StringValue`): Unset (`nil`) is omitted in ELL; explicitly set values—including zero/false like `use_remote_address = false` or `max_connections = 0`—are emitted explicitly and compiled back as populated wrapper messages.
   - **Empty submessages**: Presence of an empty message (e.g., `listener_filter "tls_inspector" {}`, `router {}`, `http {}`) is preserved in both directions.
   - **Proto3 non-optional scalars**: Default zero values without presence (`fd.HasPresence() == false`) are omitted on decompile unless inside a `oneof` active branch or `proto3 optional` field.
   - **Non-canonical Envoy filter/socket names**: Tier-1 sugar implies standard Envoy v3 names (e.g., `envoy.filters.network.http_connection_manager`, `envoy.filters.http.router`, `envoy.transport_sockets.tls`). If an input xDS uses a non-canonical or legacy name (e.g., `"envoy.http_connection_manager"`), `Decompile` emits an explicit `filter_name = "..."` (or `name = "..."`) attribute so `C(D(x))` preserves the exact original name.
   - **No proprietary xDS pollution**: Compiled xDS output is 100% pure Envoy xDS (ELL comments are never injected into xDS protos). Comment preservation across edits is handled by `ell fmt` and optional `--merge-comments <existing.ell>` in CLI workflows (Component 5).

---

## 3. High-Level Component Decomposition

The system is decomposed into **6 mutually exclusive, collectively exhaustive components** with a strictly **acyclic** Go package dependency graph:

```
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

*(Note: Both `internal/compiler` and `internal/decompiler` depend on `internal/syntax`, `internal/ir`, `internal/schema`, and `internal/diag`. `internal/syntax` depends only on `internal/diag`. `internal/equiv` depends only on `internal/schema` and `internal/diag` plus protobuf libs. `test/conformance` and `test/fuzz` are integration test suites exercising all packages.)*

### Component Summary

| # | Component | Go Packages | Core Responsibility |
|---|---|---|---|
| **1** | **Language Syntax, Parser, CST & Formatter** | `internal/syntax` | ELL lexical rules, LL(1) EBNF grammar, lossless CST with trivia/spans, error-recovering recursive-descent parser, CST builder helpers, and canonical formatter (`ell fmt`). |
| **2** | **Typed IR, xDS Schema Registry & Round-Trip Fidelity Model** | `internal/ir`, `internal/schema`, `internal/diag` | Canonical `IRDocument` model (Tier-1/2/3), `SchemaRegistry` over `go-control-plane` v3 + dynamic `FileDescriptorSet` loading, `protojson` unknown-`Any` handling, unit/presence/sugar mapping tables, and shared `diag.Diagnostic` model. |
| **3** | **Forward Compiler (ELL → Envoy xDS)** | `internal/compiler` | Lowering CST → IR, semantic & cross-reference validation, Tier-1 desugaring, Tier-2 `protoreflect`/`dynamicpb` construction, Tier-3 `raw`/`any`/`any_raw` merging, static PGV validation, and deterministic xDS serialization. |
| **4** | **Reverse Decompiler (Envoy xDS → ELL)** | `internal/decompiler` | Ingesting Bootstrap YAML/JSON, standalone resources, xDS snapshots, and `/config_dump` JSON (with unknown-`Any` & unknown-field preservation); lifting protos → IR with Tier-1 pattern recognition and Tier-2/3 fallback; emitting canonical formatted CST. |
| **5** | **CLI Tooling, Live Envoy / xDS Integration & Developer UX** | `cmd/ell`, `internal/cli`, `internal/envoyio` | `ell` subcommands, flags, exit codes, human/JSON/SARIF diagnostic rendering, Admin `/config_dump` HTTP fetcher, ADS gRPC snapshot client, `envoy --mode validate` subprocess runner, `ell diff`, and `--merge-comments` UX. |
| **6** | **Equivalence Verification, Conformance & Testing Architecture** | `internal/equiv`, `test/conformance`, `test/fuzz` | Formal Protobuf Semantic Equivalence (`equiv.CompareEnvelopes`, `EquivalenceReport`), bidirectional round-trip test suite, real-world Envoy corpus strategy, native Go fuzzing, live Envoy validation oracle in CI, and performance/memory benchmarks. |

---

## 4. Shared Contracts & Cross-Component Interfaces

All component proposals MUST use these exact package paths, type names, method signatures, diagnostic code prefixes, CLI commands, and exit codes.

### 4.1 Diagnostics (`internal/diag` — owned by Component 2)

```go
package diag

type Pos struct {
    Offset int // 0-based byte offset
    Line   int // 1-based line number
    Column int // 1-based UTF-8 column number
}

type Span struct {
    File  string
    Start Pos
    End   Pos
}

type Severity uint8

const (
    SeverityError Severity = iota + 1
    SeverityWarning
    SeverityInfo
)

type Diagnostic struct {
    Code      string   // Disjoint per-component code (see table below)
    Severity  Severity
    Message   string
    Span      Span     // Zero Span if non-source diagnostic (e.g., xDS proto-only)
    Hint      string   // Optional actionable fix suggestion
    ProtoPath string   // Optional Envoy xDS field path (e.g., "static_resources.clusters[0].connect_timeout")
}
```

**Disjoint Diagnostic Code Namespaces** (`E` = `SeverityError`, `W` = `SeverityWarning`, `I` = `SeverityInfo`):
- `E1000`–`E1999` / `W1000`–`W1999` / `I1000`–`I1999`: Component 1 (`internal/syntax` — lexer, parser, formatter)
- `E2000`–`E2999` / `W2000`–`W2999` / `I2000`–`I2999`: Component 2 (`internal/schema`, `internal/ir` — descriptors, type resolution, wire codecs, IR invariants)
- `E3000`–`E3999` / `W3000`–`W3999` / `I3000`–`I3999`: Component 3 (`internal/compiler` — CST lowering, semantic checks, desugaring, xDS validation)
- `E4000`–`E4999` / `W4000`–`W4999` / `I4000`–`I4999`: Component 4 (`internal/decompiler` — xDS ingestion, config_dump extraction, lifting)
- `E5000`–`E5999` / `W5000`–`W5999` / `I5000`–`I5999`: Component 5 (`internal/cli`, `internal/envoyio` — CLI flags, file I/O, live Envoy/ADS calls)
- `E6000`–`E6999` / `W6000`–`W6999` / `I6000`–`I6999`: Component 6 (`internal/equiv` — equivalence comparison & conformance harness)

### 4.2 Syntax, CST & Formatter (`internal/syntax` — owned by Component 1)

```go
package syntax

type TriviaKind uint8 // TriviaWhitespace, TriviaNewline, TriviaComment

type Trivia struct {
    Kind TriviaKind
    Text string
    Span diag.Span
}

type Token struct {
    Kind     TokenKind // Ident, String, RawString, Number, Duration, ByteSize, Punct, EOF, Invalid
    Raw      string
    Leading  []Trivia
    Trailing []Trivia
    Span     diag.Span
}

type File struct {
    Path       string
    Items      []Item // *Attribute or *Block
    EOFTrivia  []Trivia
    Span       diag.Span
}

// Item is implemented by *Attribute and *Block.
type Item interface { itemNode(); NodeSpan() diag.Span }

type Attribute struct {
    Key       Token // Ident or String token
    Equals    Token
    Value     Expr
    Span      diag.Span
}

type Block struct {
    Type      Token   // Ident token (e.g., "listener", "route", "typed")
    Labels    []Token // Zero or more String tokens (e.g., "https_ingress")
    LBrace    Token
    Items     []Item
    RBrace    Token
    Span      diag.Span
}

// Expr is implemented by *LiteralExpr (string, signed int/float, bool, null),
// *IdentExpr, *DurationExpr, *ByteSizeExpr, *ListExpr, *ObjectExpr (ident or string keys),
// *CallExpr (e.g., file("..."), inline("..."), enum(99)), and
// *InlineBlockExpr (IDENT STRING* "{" Item* "}" in expression position, e.g. typed/any/any_raw/unknown_fields).
type Expr interface { exprNode(); NodeSpan() diag.Span }

func Parse(filename string, src []byte) (*File, []diag.Diagnostic)
func Format(file *File) []byte
func FormatSource(filename string, src []byte) ([]byte, []diag.Diagnostic)
func MergeComments(existing, target *File) *File
```

**Formatter & CST Builder Guarantees**:
- `Format(file *File)` MUST cleanly format **synthesized CSTs** (nodes constructed by Component 4 with zero `Span`s and empty `Leading`/`Trailing` trivia) into canonical 2-space indentation, sorted/spaced top-level blocks, and trailing newline, AND preserve all comment trivia on parsed CSTs.
- `FormatSource` MUST return `nil, diags` (refusing to emit partial/rewritten bytes) whenever `Parse` produces any `SeverityError` diagnostic, ensuring `ell fmt -w` never corrupts broken source files.
- `internal/syntax` exposes lightweight CST builder helpers (`NewFile`, `NewBlock`, `NewAttribute`, `NewCall`, `NewList`, `NewObject`, `NewInlineBlock`, etc.) consumed by Component 4, plus `MergeComments(existing, target *File) *File` (structural path-based comment re-attachment by block type + label sequence + attribute key) consumed by Component 5 (`ell decompile --merge-comments`). **Orphan preservation contract**: Any unmatched/orphan comments from `existing` MUST be preserved losslessly at `merged.EOFTrivia` preceded by the canonical sentinel comment `# ell:unmatched-comments` (never silently dropped), enabling Component 5 to count and report them via `W5002`.

### 4.3 Schema Registry, Wire Codecs & IR (`internal/schema` & `internal/ir` — owned by Component 2)

```go
package schema

type WireFormat string

const (
    FormatAuto            WireFormat = "auto"              // Decode input only
    FormatBootstrapYAML   WireFormat = "bootstrap-yaml"
    FormatBootstrapJSON   WireFormat = "bootstrap-json"
    FormatResourceYAML    WireFormat = "resource-yaml"
    FormatResourceJSON    WireFormat = "resource-json"
    FormatXDSSnapshotYAML WireFormat = "xds-snapshot-yaml"
    FormatXDSSnapshotJSON WireFormat = "xds-snapshot-json"
    FormatConfigDump      WireFormat = "config-dump"       // Decode input only
)

type SupportTier uint8

const (
    Tier1Sugared SupportTier = iota + 1
    Tier2SchemaDriven
    Tier3Opaque
)

type TypeInfo struct {
    FullName   string
    TypeURL    string
    Tier       SupportTier
    ShortNames []string
    FilePath   string
}

// UnregisteredAnyOverlay carries a Tier-3 JSON-encoded google.protobuf.Any payload
// whose @type URL has no loaded protobuf descriptor, avoiding corrupt anypb.Any.Value bytes.
type UnregisteredAnyOverlay struct {
    ProtoPath string          // Canonical proto path, e.g. "static_resources.listeners[0]...http_filters[1].typed_config"
    TypeURL   string          // Normalized "type.googleapis.com/..." URL
    RawJSON   json.RawMessage // Canonical JSON object payload (fields without "@type")
}

// XDSMessage is the lossless carrier envelope shared across schema, compiler, decompiler, and equiv.
type XDSMessage struct {
    Message          proto.Message            // Valid Envoy v3 proto.Message (unregistered Any slots hold placeholder Any{TypeUrl, Value: nil})
    UnregisteredAnys []UnregisteredAnyOverlay // Sorted by ProtoPath; empty when all Any types are registered
}

type RegistryOptions struct {
    DescriptorSetPaths []string
    AdditionalFiles    []*descriptorpb.FileDescriptorSet
}

type DecodeOptions struct {
    IncludeStatic  bool // For FormatConfigDump (default: true via DefaultDecodeOptions())
    IncludeDynamic bool // For FormatConfigDump (default: true via DefaultDecodeOptions())
}

func DefaultDecodeOptions() DecodeOptions

type SchemaRegistry struct { /* embeds protoregistry.Files + Types + Tier-1 & byte-size tables */ }

func NewRegistry(opts RegistryOptions) (*SchemaRegistry, error)
func (r *SchemaRegistry) LoadDescriptorSet(fds *descriptorpb.FileDescriptorSet) error
func (r *SchemaRegistry) Resolver() protoregistry.MessageTypeResolver
func (r *SchemaRegistry) ExtensionResolver() protoregistry.ExtensionTypeResolver
func (r *SchemaRegistry) FindMessageByURL(typeURL string) (protoreflect.MessageType, bool)
func (r *SchemaRegistry) FindMessageByName(name protoreflect.FullName) (protoreflect.MessageType, bool)
func (r *SchemaRegistry) DescribeType(nameOrURL string) (protoreflect.MessageDescriptor, TypeInfo, bool)
func (r *SchemaRegistry) ClassifyType(typeURL string) SupportTier
func (r *SchemaRegistry) IsByteSizeField(fd protoreflect.FieldDescriptor) bool
func (r *SchemaRegistry) CanonicalFilterName(typeURL string) (string, bool)
func (r *SchemaRegistry) TypeURLForShortName(shortName string) (string, bool)
func (r *SchemaRegistry) NormalizeTypeURL(nameOrURL string) string // ensures "type.googleapis.com/..." prefix
func (r *SchemaRegistry) ListTypes(filterPrefix string) []TypeInfo

// Shared lossless YAML/JSON <-> XDSMessage codecs (own the pre-/post-protojson Any overlay pass
// and sole wire-level /config_dump extraction via ExtractConfigDumpEnvelopes).
func DecodeWire(input []byte, format WireFormat, reg *SchemaRegistry, opts DecodeOptions) ([]*XDSMessage, WireFormat, []diag.Diagnostic)
func ExtractConfigDumpEnvelopes(cd *adminv3.ConfigDump, rawOverlays []UnregisteredAnyOverlay, reg *SchemaRegistry, opts DecodeOptions) ([]*XDSMessage, []diag.Diagnostic)
func EncodeWire(msgs []*XDSMessage, format WireFormat, reg *SchemaRegistry) ([]byte, error)
```

**Lossless Unregistered-`Any` Pre-/Post-`protojson` & Descriptor-Guided Path Strategy**:
- On **Decode** (`DecodeWire`): `yaml.v3` AST → JSON AST (preserving `int64`/`uint64` precision). For `FormatResource*`, `DecodeWire` reads and strips the root `"@type"` envelope field to select the target `protoreflect.MessageDescriptor` before running `protojson.Unmarshal` with `DiscardUnknown: false`. `DecodeWire` walks the JSON AST **guided by `protoreflect.MessageDescriptor`** — NEVER recursing blindly into `google.protobuf.Struct` / `TypedStruct.value` (where arbitrary user keys named `"@type"` are ordinary JSON data). `ProtoPath` is ALWAYS normalized to descriptor `snake_case` field names (even when input JSON uses `camelCase`), with canonical map-key formatting `["escaped_str"]` for string keys and `[404]` / `[true]` for integer/bool keys, and `UnregisteredAnyOverlay.ProtoPath` is ALWAYS relative to its own envelope root (no `[i].` multi-message prefix). Registered `Any` types (including `xds.type.v3.TypedStruct` and `udpa.type.v1.TypedStruct`) pass straight to `protojson.Unmarshal`; unregistered `@type` objects are extracted into `UnregisteredAnyOverlay{ProtoPath, TypeURL, RawJSON}`, temporarily replaced with `{"@type": "type.googleapis.com/google.protobuf.Empty"}` during `protojson.Unmarshal`, and immediately swapped onto the resulting message as `&anypb.Any{TypeUrl: typeURL, Value: nil}` so `Message` remains 100% valid for `proto.Marshal` and PGV validation.
- On **Encode** (`EncodeWire`): Overlay slots are temporarily swapped to `Empty`, marshaled via `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false, Resolver: reg.Resolver()}`, and spliced back into the JSON AST at `overlay.ProtoPath` (with `"@type": overlay.TypeURL` first) before deterministic JSON or YAML output. For `FormatResource*`, `EncodeWire` injects `"@type": "type.googleapis.com/<full_proto_name>"` at the root of every standalone resource document.

```go
package ir

type ResourceKind string

const (
    KindListener      ResourceKind = "listener"
    KindRouteConfig   ResourceKind = "route_config"
    KindCluster       ResourceKind = "cluster"
    KindEndpoints     ResourceKind = "endpoints"
    KindSecret        ResourceKind = "secret"
    KindTypedResource ResourceKind = "typed"
)

// Passthrough MUST be embedded in BootstrapNode, ResourceNode, TypedMessage,
// and EVERY nested Tier-1 *Spec struct so raw {} and unknown_fields {} work everywhere.
type Passthrough struct {
    RawFields     []FieldEntry   // Tier-3 raw { ... } field overlays (ordered)
    UnknownFields []UnknownField // Wire-level protobuf unknown fields (ordered)
}

type IRDocument struct {
    APIVersion string          // Defaults to "v3"
    Bootstrap  *BootstrapNode  // Nil for standalone / xDS snapshot documents (embeds Passthrough)
    Resources  []*ResourceNode // Declaration order preserved
    Span       diag.Span
}

type ResourceNode struct {
    Kind ResourceKind
    Name string
    Span diag.Span
    Spec any // *ListenerSpec, *RouteConfigSpec, *ClusterSpec, *EndpointsSpec, *SecretSpec, or *TypedMessage
    Passthrough
}

type TypedMessage struct {
    TypeURL string
    Fields  []FieldEntry
    Span    diag.Span
    Passthrough
}

type RawEncoding uint8

const (
    EncodingJSON RawEncoding = iota + 1
    EncodingWireBytes
)

type RawExtension struct {
    TypeURL    string
    Encoding   RawEncoding
    JSONFields []FieldEntry // Populated when Encoding == EncodingJSON
    RawBytes   []byte       // Populated when Encoding == EncodingWireBytes
    Span       diag.Span
}

// UnknownField preserves a single raw protobuf wire field bit-for-bit.
// Data MUST store the exact raw wire-value bytes returned by protowire.ConsumeFieldValue
// immediately after protowire.ConsumeTag (preserving varint, fixed32/64, length-prefixed
// wire_type == 2 including its length prefix, and StartGroup..EndGroup wire_type == 3
// uniformly across IR, Forward Compiler, and Reverse Decompiler).
type UnknownField struct {
    Number   int32
    WireType int32
    Data     []byte
}

type FieldEntry struct {
    Name  string
    Value Value
    Span  diag.Span
}
```

*(Component 2 defines the complete `Value` sum type and all Tier-1 `*Spec` structs — `BootstrapNode`, `ListenerSpec`, `FilterChainSpec`, `HttpConnectionManagerSpec`, `RouteConfigSpec`, `VirtualHostSpec`, `RouteSpec`, `RouteActionSpec`, `ClusterSpec`, `HealthCheckSpec`, `TlsContextSpec`, `EndpointsSpec`, `LocalitySpec`, `EndpointSpec`, `SecretSpec`, `DataSource`, `AddressSpec`, etc. — every one embedding `Passthrough` and preserving pointer/optional semantics for proto3 wrapper types and empty submessages.)*

### 4.4 Forward Compiler (`internal/compiler` — owned by Component 3)

```go
package compiler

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

### 4.5 Reverse Decompiler (`internal/decompiler` — owned by Component 4)

```go
package decompiler

type DecompileOptions struct {
    Registry          *schema.SchemaRegistry
    Format            schema.WireFormat // Accepts all WireFormat values including FormatAuto & FormatConfigDump
    NoSugar           bool              // Emit Tier-2 typed blocks instead of Tier-1 sugar (debugging/inspection)
    IncludeDynamic    bool              // For FormatConfigDump: include dynamic_active_* resources (default: true)
    IncludeStatic     bool              // For FormatConfigDump: include static_* resources (default: true)
    PreserveByteUnits bool              // Format exact KiB/MiB/GiB on byte-size fields (default: true)
}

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

*(Note: `Decompile` delegates all wire decoding and `FormatConfigDump` extraction solely to `schema.DecodeWire` with `schema.DecodeOptions{IncludeStatic: opts.IncludeStatic, IncludeDynamic: opts.IncludeDynamic}`; Component 4 never duplicates `/config_dump` wire parsing or static-resource deduplication.)*

### 4.6 Equivalence Checker (`internal/equiv` — owned by Component 6)

*(Depends strictly on `internal/schema`, `internal/diag`, and protobuf libraries — zero dependency on `internal/compiler` or `internal/decompiler`.)*

```go
package equiv

type DiffKind string

const (
    DiffMissingLeft  DiffKind = "missing_left"
    DiffMissingRight DiffKind = "missing_right"
    DiffValueChanged DiffKind = "value_changed"
    DiffTypeChanged  DiffKind = "type_changed"
    DiffOrderChanged DiffKind = "order_changed"
    DiffUnknownField DiffKind = "unknown_field"
)

type CompareOptions struct {
    Registry              *schema.SchemaRegistry
    IgnoreMapKeyOrder     bool // Always true for protobuf maps (default: true)
    CheckUnknownFields    bool // Compare wire-level unknown fields (default: true)
    NormalizeEmptyWrapper bool // False: strict wrapper presence comparison (default: false)
}

func DefaultCompareOptions(reg *schema.SchemaRegistry) CompareOptions

type DiffEntry struct {
    Path     string // Protobuf field path, e.g. "static_resources.clusters[0].circuit_breakers.thresholds[0].max_connections"
    Kind     DiffKind
    Left     string
    Right    string
    Severity diag.Severity
}

// EquivError wraps a fatal E6xxx diag.Diagnostic returned as an error by Compare* entrypoints.
type EquivError struct {
    Diag  diag.Diagnostic
    Cause error
}

func (e *EquivError) Error() string
func (e *EquivError) Unwrap() error

type EquivalenceReport struct {
    Equivalent  bool
    Differences []DiffEntry
    Diagnostics []diag.Diagnostic // Non-fatal W6xxx / I6xxx advisories
    Summary     string
}

func CompareEnvelopes(left, right []*schema.XDSMessage, opts CompareOptions) (*EquivalenceReport, error)
func CompareProtos(left, right []proto.Message, opts CompareOptions) (*EquivalenceReport, error) // Convenience wrapper around CompareEnvelopes
func CompareSerialized(left []byte, leftFormat schema.WireFormat, right []byte, rightFormat schema.WireFormat, opts CompareOptions) (*EquivalenceReport, error)
```

**Recursive `Any` & Overlay Comparison Law**:
- For registered `google.protobuf.Any` fields, `equiv` MUST recursively unpack both sides via `opts.Registry.FindMessageByURL` (normalizing `type.googleapis.com/` prefixes) and compare the unpacked messages structurally (ignoring protobuf map key order), NEVER comparing raw `Any.Value` wire bytes directly (protobuf wire encoding is non-canonical).
- For Tier-3 `UnregisteredAnys`, `equiv` compares the normalized JSON ASTs structurally (object key order insensitive, array order sensitive, exact numeric equality).
- For `any_raw` (unregistered wire-bytes-only `Any`), `equiv` compares normalized `TypeURL` and exact `Value` bytes.

### 4.7 Canonical CLI Contract (`cmd/ell`, `internal/cli`, `internal/envoyio` — owned by Component 5)

**I/O Convention**: Across `compile`, `decompile`, `fmt`, and `check`, omitting the input file path or passing `-` reads from `stdin`; omitting `-o` writes to `stdout` (diagnostics always go to `stderr`).

| Command | Synopsis | Purpose |
|---|---|---|
| `ell compile` | `ell compile [files...] [-o path] [--format bootstrap-yaml\|bootstrap-json\|resource-yaml\|resource-json\|xds-snapshot-yaml\|xds-snapshot-json] [--descriptor-set pb]... [--strict] [--validate-envoy] [--envoy-bin path] [--diag-format text\|json\|sarif]` | Compile `.ell` source(s) to Envoy xDS |
| `ell decompile` | `ell decompile [file] [-o path] [--from auto\|bootstrap-yaml\|bootstrap-json\|resource-yaml\|resource-json\|xds-snapshot-yaml\|xds-snapshot-json\|config-dump] [--descriptor-set pb]... [--no-sugar] [--include-static=true\|false] [--include-dynamic=true\|false] [--merge-comments existing.ell] [--stats]` | Decompile Envoy xDS to canonical `.ell` |
| `ell fmt` | `ell fmt [files...] [-w] [--check]` | Format `.ell` files canonically (preserving comments; never writes on syntax error) |
| `ell check` | `ell check [files...] [--format ...] [--descriptor-set pb]... [--strict] [--validate-envoy] [--envoy-bin path] [--diag-format text\|json\|sarif]` | Parse, type-check, and validate `.ell` without emitting output |
| `ell diff` | `ell diff <left> <right> [--left-format auto\|ell\|<WireFormat>] [--right-format auto\|ell\|<WireFormat>] [--descriptor-set pb]... [--json]` | Semantic Envoy xDS equivalence diff (compiles `.ell` sides via `compiler.Compile`, decodes wire sides via `schema.DecodeWire`, compares via `equiv.CompareEnvelopes`) |
| `ell inspect` | `ell inspect (--admin-url http://127.0.0.1:9901 \| --xds-server host:port --node-id id [--node-cluster cluster] [--timeout 10s] [--tls] [--ca-cert path]) [--include-eds] [--include-static=true\|false] [--include-dynamic=true\|false] [-o path] [--descriptor-set pb]...` | Pull live Envoy `/config_dump` or **SotW ADS** snapshot (v1 scope; Delta ADS deferred to v2) and decompile to `.ell` |
| `ell schema` | `ell schema (list [prefix] \| describe <type_name_or_url>) [--descriptor-set pb]...` | Inspect registered Envoy xDS v3 schemas & Tier-1/Tier-2 mappings |
| `ell version` | `ell version [--json]` | Print `ell` version, Go version, and bundled Envoy xDS API version |

**Canonical Exit Codes**:
- `0`: Success (or formatted / semantically equivalent in `--check` / `diff`)
- `1`: Compilation, decompilation, syntax, schema, or validation error
- `2`: Invalid CLI usage, bad flags, or local file I/O error
- `3`: Check/diff mismatch (`ell fmt --check` found unformatted files; `ell diff` found semantic differences)
- `4`: Live Envoy / ADS network failure or external `envoy --mode validate` execution failure

---

## 5. Shared Canonical Running Example

Every component proposal MUST reference this exact canonical example to demonstrate its role. It exercises **Bootstrap**, **LDS**, **TLS (downstream & upstream)**, **HCM**, **RDS**, **CDS**, **EDS**, **explicit wrapper zero/false values**, **empty submessage presence**, **byte-size & duration literals**, **Tier-1 sugar**, **Tier-2 schema-driven `typed`**, **Tier-3 unregistered `any`**, and **Tier-3 `raw` field overlay**.

### 5.1 Canonical ELL Representation (`gateway.ell`)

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

### 5.2 Key Envoy xDS v3 Mapping Points in the Canonical Example

- `listener_filter "tls_inspector" {}` ↔ `ListenerFilter{Name: "envoy.filters.listener.tls_inspector", TypedConfig: Any("type.googleapis.com/envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector", {})}` (empty submessage preserved).
- `access_log "file" { path = "/dev/stdout" }` ↔ `AccessLog{Name: "envoy.access_loggers.file", TypedConfig: Any("type.googleapis.com/envoy.extensions.access_loggers.file.v3.FileAccessLog", {Path: "/dev/stdout"})}` (whereas `access_log "stdout" {}` maps to `envoy.extensions.access_loggers.stream.v3.StdoutAccessLog`, which takes no `path` field).
- `body = inline("ok\n")` ↔ `DirectResponseAction.Body = &corev3.DataSource{Specifier: &corev3.DataSource_InlineString{InlineString: "ok\n"}}` (consistent canonical `DataSource` form across `chain`, `private_key`, `trusted_ca`, and `body`).
- `use_remote_address = false` ↔ `HttpConnectionManager.UseRemoteAddress = &wrapperspb.BoolValue{Value: false}` (distinct from `nil`).
- `max_connections = 0` ↔ `CircuitBreakers_Thresholds.MaxConnections = &wrapperspb.UInt32Value{Value: 0}` (distinct from `nil`).
- `per_connection_buffer_limit = 64KiB` ↔ `Cluster.PerConnectionBufferLimitBytes = &wrapperspb.UInt32Value{Value: 65536}`.
- `max_request_bytes = 1MiB` inside `typed "...Buffer"` ↔ `Buffer.MaxRequestBytes = &wrapperspb.UInt32Value{Value: 1048576}` (`SchemaRegistry.IsByteSizeField` matches `_bytes` suffix → emits `1MiB` canonically on decompile).
- `request_headers { add { "x-gateway" = "ell" } }` ↔ `HeaderValueOption{Header: &HeaderValue{Key: "x-gateway", Value: "ell"}, AppendAction: HeaderValueOption_APPEND_IF_EXISTS_OR_ADD}` (note: `APPEND_IF_EXISTS_OR_ADD` is enum value `0`, omitted in JSON/YAML under `EmitUnpopulated: false` and lifted cleanly into `add { ... }`; falls back to ordered `header "<key>" { ... }` blocks for duplicates, interleaved actions, or extra `HeaderValueOption` fields).
- `lb_policy = LEAST_REQUEST` ↔ `Cluster.LbPolicy = clusterv3.Cluster_LEAST_REQUEST` (non-zero enum value `1`, emitted explicitly under `EmitUnpopulated: false` and preserved verbatim through `D(C(gateway.ell))`, unlike zero-default `ROUND_ROBIN`).
- `filter "acme.filters.http.audit" { any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" { ... } }` ↔ `HttpFilter{Name: "acme.filters.http.audit", TypedConfig: placeholder Any{TypeUrl, Value: nil}}` paired with `schema.UnregisteredAnyOverlay` in `schema.XDSMessage.UnregisteredAnys`, spliced into/from JSON/YAML by `schema.DecodeWire`/`schema.EncodeWire` without corrupting protobuf wire bytes or conflating with registered `xds.type.v3.TypedStruct`.
- `router {}` ↔ `HttpFilter{Name: "envoy.filters.http.router", TypedConfig: Any("type.googleapis.com/envoy.extensions.filters.http.router.v3.Router", {})}`.
- `raw { dns_lookup_family = "V4_ONLY" }` ↔ merges `dns_lookup_family: V4_ONLY` onto `envoy.config.cluster.v3.Cluster` via embedded `ir.Passthrough` (colliding with a Tier-1 leaf/repeated/map-key/`oneof` field produces `E3008`; message-typed child fields partially populated by Tier-1 perform recursive non-overlapping submessage merge).

---

## 6. Workspace Deliverable Layout & Milestone File Ownership

All deliverables live under `docs/` in the repository root `/usr/local/google/home/bowei/work/envoy-little-lang`. Ownership is strictly **disjoint** per milestone:

| Milestone | Wave | Owned File (Exclusive) | Owner Role |
|---|---|---|---|
| **M1** | Wave 1 (Parallel) | `docs/proposals/01-syntax-parser-formatter.md` | Component 1 Designer (Syntax, Parser, CST & Formatter) |
| **M2** | Wave 1 (Parallel) | `docs/proposals/02-ir-schema-registry.md` | Component 2 Designer (Typed IR, Schema Registry & Fidelity) |
| **M3** | Wave 1 (Parallel) | `docs/proposals/03-forward-compiler.md` | Component 3 Designer (Forward Compiler ELL → xDS) |
| **M4** | Wave 1 (Parallel) | `docs/proposals/04-reverse-decompiler.md` | Component 4 Designer (Reverse Decompiler xDS → ELL) |
| **M5** | Wave 1 (Parallel) | `docs/proposals/05-cli-tooling-ux.md` | Component 5 Designer (CLI Tooling, Live Envoy & UX) |
| **M6** | Wave 1 (Parallel) | `docs/proposals/06-verification-conformance.md` | Component 6 Designer (Equivalence, Conformance & Testing) |
| **M7** | Wave 2 (After Wave 1) | `docs/BUILD_PLAN.md` | Lead Architect / Build Plan Integrator |
| **G1** | Gate 1 | `docs/VERIFICATION_CHECKLIST.md` | Verification Checklist Author & Cross-Document Auditor |
| **G2** | Gate 2 | *(Read-only review; produces gate verdicts)* | Independent Reviewer & Challenger |

### Required Contents of `docs/BUILD_PLAN.md` (M7)
1. Executive Summary & Problem Statement (grounded in `README`)
2. Architecture Decision Log (ADRs 001–005 with rationale & rejected alternatives)
3. High-Level System Architecture & Component Decomposition (pipeline diagrams, dependency DAG, index linking `docs/proposals/01..06-*.md`)
4. Shared Contracts Summary (diagnostic codes, Go package layout, CLI surface, round-trip fidelity laws)
5. Canonical Running Example End-to-End Overview (`.ell` ↔ Envoy Bootstrap YAML side-by-side)
6. Phased End-to-End Implementation Build Plan (Phase 0 Bootstrap → Phase 1 Core Syntax & Schema → Phase 2 Forward Compiler → Phase 3 Reverse Decompiler & Round-Trip Loop → Phase 4 CLI, Live Envoy & UX → Phase 5 Conformance, Fuzzing & Release Readiness), including per-phase entry/exit criteria, concrete engineering tasks, staffing/parallelism opportunities, and key technical risks with mitigations.

---

## 7. Required Sections Template for Component Proposals (`docs/proposals/01..06-*.md`)

Every component proposal MUST include these **8 numbered sections** (using clear headings, concrete Go types, tables, and diagrams — never vague high-level prose):

1. **Overview, Responsibilities & Non-Goals** — Exact Go package(s), core responsibilities, and explicit non-goals delegated to sibling components.
2. **Architecture & Internal Design** — Internal sub-modules, data flow diagram, core algorithms, and component-specific design tradeoffs.
3. **Public Interfaces & Data Contracts** — Exact exported Go types, interfaces, method signatures, and diagnostic codes (`E#xxx` / `W#xxx`) consistent with `SPEC.md` §4.
4. **Bidirectional Translation Walkthrough (Canonical Example)** — Step-by-step walkthrough tracing the canonical `gateway.ell` example (§5) through this component (showing concrete inputs, intermediate structures, and outputs).
5. **Round-Trip Fidelity, Edge Cases & Failure Modes** — Explicit handling of ADR-005 invariants, Tier-1/2/3 boundaries, proto3 presence/wrapper zeros, unknown `Any` / unknown fields, error recovery, and determinism.
6. **Cross-Component Dependencies & Boundary Guarantees** — Explicit "Consumes from" and "Provides to" contract table referencing sibling proposals by file path (`01-syntax-parser-formatter.md`, etc.).
7. **Testing, Performance & Verification Strategy** — Unit tests, golden/snapshot tests, property/fuzz targets, latency & memory targets, and measurable acceptance criteria.
8. **Open Risks & Future Extensions** — Known technical risks, mitigations, and clean extension hooks for post-v1 features (e.g., LSP/editor support, optional one-way template layer, Envoy Gateway / Istio integrations).

---

## 8. Verification Checklist Criteria (for Gate 1 & Gate 2)

`docs/VERIFICATION_CHECKLIST.md` MUST codify and verify the following concrete, auditable checks across `docs/BUILD_PLAN.md` and `docs/proposals/01..06-*.md`:

1. **VC-1 — Requirements & Decomposition Completeness**:
   - `docs/BUILD_PLAN.md` covers reading/writing Envoy xDS, automatic bidirectional translation, high-level decomposition, justified ADR resolutions, and phased build plan.
   - All 6 components in the decomposition have a corresponding proposal in `docs/proposals/` containing all 8 required template sections.
2. **VC-2 — Naming, Package & Interface Consistency**:
   - Module path (`github.com/envoy-little-lang/ell`), language/CLI/extension (`ELL` / `ell` / `.ell`), Go package paths, exported type names (`syntax.File`, `syntax.InlineBlockExpr`, `schema.SchemaRegistry`, `schema.WireFormat`, `schema.XDSMessage`, `ir.IRDocument`, `ir.Passthrough`, `compiler.CompileOptions`, `decompiler.DecompileOptions`, `equiv.EquivalenceReport`, `equiv.EquivError`, `diag.Diagnostic`), and method signatures match verbatim across all documents.
3. **VC-3 — Grammar & Syntax Mutual Consistency**:
   - Every ELL snippet in `BUILD_PLAN.md` and Proposals 01–06 strictly conforms to Proposal 01's EBNF grammar (attributes `key = expr`, labeled blocks `ident "label"* { ... }`, inline block expressions `ident "label"* { ... }` in `<expr>` position, `#` comments only, duration/byte-size literals, constructors `file(...)`/`enum(...)`, escape hatches `typed`/`any`/`any_raw`/`raw`/`unknown_fields`).
4. **VC-4 — Canonical Example Consistency**:
   - The shared `gateway.ell` example (§5) is traced accurately across Proposals 01–06 and `BUILD_PLAN.md` without contradictory attribute names, block names, type URLs, or wrapper semantics.
5. **VC-5 — Bidirectional Translation & Round-Trip Fidelity Coverage**:
   - Both directions (`ELL -> xDS` and `xDS -> ELL`) and all 3 tiers (Tier-1 sugar, Tier-2 `typed`, Tier-3 `raw`/`any`/`any_raw`/`unknown_fields`) are completely specified.
   - All 4 ADR-005 invariants (`C(D(x)) ≡ x`, `D(C(D(x))) == D(x)`, determinism, proto3 presence/wrappers/empty-submessages/non-default filter names) are explicitly upheld with zero silent field drops.
6. **VC-6 — Diagnostic Codes, CLI Flags & Exit Codes Consistency**:
   - Diagnostic code ranges (`E1xxx`–`E6xxx` / `W1xxx`–`W6xxx` / `I1xxx`–`I6xxx`) are strictly disjoint across components with zero collisions.
   - CLI subcommands (`compile`, `decompile`, `fmt`, `check`, `diff`, `inspect`, `schema`, `version`), flags, unified `schema.WireFormat` names, and exit codes (`0`–`4`) match identically wherever referenced.
7. **VC-7 — Boundary Symmetry, Acyclicity & Link Integrity**:
   - The Go package dependency graph is strictly acyclic.
   - Every "Consumes from" contract in Proposal $i$ has a matching "Provides to" contract in Proposal $j$.
   - All relative Markdown links between `docs/BUILD_PLAN.md`, `docs/proposals/*.md`, and `docs/VERIFICATION_CHECKLIST.md` point to real files and valid headings.
