# Component 2 Design Proposal: Typed IR, Envoy xDS Schema Registry & Round-Trip Fidelity Model

> **Component**: 2 of 6 — Foundational Semantic Core (`internal/diag`, `internal/schema`, `internal/ir`)  
> **Go Module**: `github.com/envoy-little-lang/ell`  
> **Status**: Proposed (Wave 1 Design Deliverable)  
> **Master Specification**: `SPEC.md` (ADRs 001–005, §3, §4.1, §4.3, §5)

---

## 1. Overview, Responsibilities & Non-Goals

Component 2 is the **acyclic foundation** of the Envoy Little Language (`ELL`) toolchain. It defines the shared diagnostic representation, the runtime Envoy xDS v3 protobuf schema registry and lossless wire codecs, and the typed Intermediate Representation (`IR`) that decouples ELL surface syntax (Component 1) from forward compilation (Component 3) and reverse decompilation (Component 4).

### 1.1 Owned Go Packages

| Go Package | Internal Dependencies | External Dependencies | Core Role |
|---|---|---|---|
| `internal/diag` | *(none)* | Go stdlib | Source locations (`Pos`, `Span`), `Severity`, `Diagnostic`, deterministic sorting, and disjoint code namespace definitions (`E#xxx`/`W#xxx`/`I#xxx`). |
| `internal/schema` | `internal/diag` | `github.com/envoyproxy/go-control-plane`, `google.golang.org/protobuf`, `gopkg.in/yaml.v3` | Bundled Envoy v3 + dynamic `FileDescriptorSet` `SchemaRegistry`, Three-Tier classification, filter/socket/byte-size mapping tables, `WireFormat`, lossless `XDSMessage` / `UnregisteredAnyOverlay` carrier, and `DecodeWire`/`EncodeWire` YAML/JSON codecs. |
| `internal/ir` | `internal/diag` | Go stdlib | Canonical typed `IRDocument` tree covering Tier-1 sugared Envoy resources, Tier-2 `TypedMessage`, Tier-3 `RawExtension` / `Passthrough` / `UnknownField`, and exact `Value` sum types preserving proto3 presence and literal fidelity. |

*(Note: `internal/ir` intentionally has zero dependency on `internal/schema`, `internal/syntax`, or `go-control-plane` so that IR data structures remain lightweight, pure Go, serialization-agnostic, and fast to unit-test.)*

### 1.2 Core Responsibilities

1. **Shared Diagnostic Foundation (`internal/diag`)**:
   - Provide exact byte-offset and UTF-8 line/column spans (`Pos`, `Span`) plus optional `ProtoPath` for diagnostics originating from wire xDS payloads without `.ell` source spans.
   - Enforce disjoint diagnostic code ranges across all six components (`E1xxx`–`E6xxx`, `W1xxx`–`W6xxx`, `I1xxx`–`I6xxx`) and own the `E2xxx`/`W2xxx`/`I2xxx` catalog.
2. **Envoy xDS v3 Schema & Descriptor Registry (`internal/schema`)**:
   - Expose all bundled `go-control-plane` Envoy xDS v3 protobuf descriptors alongside dynamically loaded user `--descriptor-set` `FileDescriptorSet` payloads via isolated, goroutine-safe `protoregistry` + `dynamicpb` resolvers (never mutating global process registries).
   - Classify every Envoy protobuf type URL into the ADR-003 Three-Tier model (`Tier1Sugared`, `Tier2SchemaDriven`, `Tier3Opaque`).
   - Maintain single-source-of-truth canonical mapping tables for Tier-1 Envoy filter/access-logger/transport-socket short names ↔ canonical Envoy v3 names ↔ type URLs, plus `IsByteSizeField(fd)` detection and canonical duration/byte-size conversion helpers.
3. **Lossless Wire Codec & Unregistered-`Any` Carrier (`internal/schema`)**:
   - Own `DecodeWire`, `ExtractConfigDumpEnvelopes`, and `EncodeWire` across all `WireFormat` modes (`bootstrap-yaml`, `bootstrap-json`, `resource-yaml`, `resource-json`, `xds-snapshot-yaml`, `xds-snapshot-json`, and decode-only `auto` and `config-dump`), serving as the sole wire-level extractor for `envoy.admin.v3.ConfigDump`.
   - Bridge `gopkg.in/yaml.v3` ASTs to JSON ASTs without `float64` coercion of `int64`/`uint64` scalars, resolving YAML anchors/aliases, handling multi-document YAML streams, disabling implicit timestamp coercion, and rejecting invalid non-string YAML map keys.
   - Implement the descriptor-guided pre-/post-`protojson` `UnregisteredAnyOverlay` splice pass (including nested `Any`-inside-`Any` traversal without recursing into `google.protobuf.Struct`/`TypedStruct.value`) so unregistered Tier-3 JSON `google.protobuf.Any` payloads round-trip losslessly while keeping `XDSMessage.Message` 100% valid for `proto.Marshal` and PGV validation, and never conflating unregistered `Any` with registered `xds.type.v3.TypedStruct` / `udpa.type.v1.TypedStruct`.
4. **Canonical Bidirectional Typed IR (`internal/ir`)**:
   - Define `IRDocument` and every Tier-1 `*Spec` struct (Bootstrap, LDS, FilterChain, TLS, HCM, RDS, CDS, EDS, SDS, DataSource, Address, HeaderMutations, etc.) with embedded `Passthrough` (`RawFields` + `UnknownFields`) on every block-level struct.
   - Represent proto3 wrapper presence (`*bool`, `*uint32`, `*int32`, `*float64`, `*string`), empty submessage presence (non-nil pointer to zero-valued struct), active `oneof` branches, non-canonical Envoy filter/socket names, open proto3 enums (`enum(n)`), full-range protobuf durations (`Seconds`/`Nanos`), and exact 64-bit integer/byte-size values without information loss.

### 1.3 Explicit Non-Goals (Delegated to Sibling Components)

- **Lexing, Parsing, CST, Comments & Formatting**: Owned exclusively by Component 1 (`internal/syntax`, see [`01-syntax-parser-formatter.md`](01-syntax-parser-formatter.md)). Component 2 never touches ELL source text or CST nodes.
- **CST Lowering, Cross-Resource Semantic Checks, Tier-1 Desugaring & PGV/Protovalidate Execution**: Owned exclusively by Component 3 (`internal/compiler`, see [`03-forward-compiler.md`](03-forward-compiler.md)). Component 2 provides the target IR structs, descriptor resolvers, and `EncodeWire`, not the compiler driver.
- **Proto-to-IR Lifting, Tier-1 Pattern Recognition & CST Synthesis**: Owned exclusively by Component 4 (`internal/decompiler`, see [`04-reverse-decompiler.md`](04-reverse-decompiler.md)). Component 2 provides `DecodeWire` (producing `[]*schema.XDSMessage`) and IR constructors, not the Tier-1 lifter.
- **CLI Subcommands, File I/O, HTTP `/config_dump` Fetching, ADS gRPC & Diagnostic Rendering**: Owned exclusively by Component 5 (`cmd/ell`, `internal/cli`, `internal/envoyio`, see [`05-cli-tooling-ux.md`](05-cli-tooling-ux.md)).
- **Protobuf Structural Equivalence Diffing & Fuzz/Conformance Suites**: Owned exclusively by Component 6 (`internal/equiv`, `test/conformance`, `test/fuzz`, see [`06-verification-conformance.md`](06-verification-conformance.md)).

---

## 2. Architecture & Internal Design

### 2.1 Internal Sub-Module Architecture & Data Flow

```
                      +------------------------------------------------------+
                      |                   internal/diag                      |
                      |  Pos, Span, Severity, Diagnostic, Bag, CodeRegistry  |
                      +--------------------------+---------------------------+
                                                 ^
                   +-----------------------------+-----------------------------+
                   |                                                           |
+------------------+------------------------+        +-------------------------+-------------------------+
|              internal/ir                  |        |                 internal/schema                   |
|                                           |        |                                                   |
|  - IRDocument, BootstrapNode,             |        |  +-------------------+   +---------------------+  |
|    ResourceNode, Passthrough              |        |  | Descriptor Loader |   | Tier-1 & Unit Rules |  |
|  - Tier-1 *Spec structs (Bootstrap, LDS,  |        |  | - Bundled v3      |   | - SupportTier map   |  |
|    TLS, HCM, RDS, CDS, EDS, SDS, Core)    |        |  | - Dynamic FDS     |   | - Short/Full/URL    |  |
|  - Tier-2 TypedMessage                    |        |  | - Isolated        |   | - IsByteSizeField   |  |
|  - Tier-3 RawExtension, UnknownField      |        |  |   LayeredResolver |   | - Duration/ByteSize |  |
|  - Exact Value sum type (Int64/Uint64,    |        |  +---------+---------+   +----------+----------+  |
|    Duration{Sec,Nanos}, ByteSize, Enum,   |        |            |                        |             |
|    DataSource, Ordered Object/List)       |        |            v                        v             |
|  - Invariant validators (VerifyIR)        |        |  +---------------------------------------------+  |
+-------------------------------------------+        |  |       Lossless Wire Codec Engine            |  |
                                                     |  |  yaml.v3 AST <-> Ordered JSON AST           |  |
  Consumed by:                                       |  |  <-> Pre/Post-protojson Any Overlay Splice  |  |
    - internal/compiler (M3)                         |  |  <-> protojson (UseProtoNames: true)        |  |
    - internal/decompiler (M4)                       |  |  <-> []*XDSMessage (+ UnregisteredAnys)     |  |
                                                     |  +---------------------------------------------+  |
                                                     +---------------------------------------------------+
                                                       Consumed by: M3, M4, M5 (cli/schema/diff), M6 (equiv)
```

---

### 2.2 `internal/diag`: Position, Span, Diagnostic & Disjoint Code Model

`internal/diag` is intentionally minimal and immutable by convention:

- **`Pos` & `Span`**:
  - `Pos.Offset` is a 0-based byte offset into the source buffer; `Line` and `Column` are 1-based UTF-8 rune coordinates (counting Unicode code points per line so multi-byte strings in `.ell` align accurately with terminal carets and SARIF regions).
  - A zero `Span` (`File == "" && Start == (Pos{}) && End == (Pos{})`) denotes a non-source diagnostic (e.g., an error raised during `schema.DecodeWire` on a binary/JSON Envoy resource or an `internal/equiv` comparison). In those cases, `ProtoPath` carries the canonical protobuf field path (e.g., `static_resources.clusters[0].connect_timeout`).
- **`Diagnostic` Sorting & Deduplication**:
  - `diag.Sort(diags []Diagnostic)` sorts deterministically by `(Span.File, Span.Start.Offset, Span.End.Offset, ProtoPath, Severity, Code, Message)` so multi-file compilation and parallel validation passes always emit diagnostics in reproducible order (ADR-005 Invariant 3).
- **Disjoint Code Namespace Table**:
  - Every diagnostic code matches `^[EWI][1-6][0-9]{3}$`.
  - Prefix letter maps strictly to `Severity`: `E` → `SeverityError`, `W` → `SeverityWarning`, `I` → `SeverityInfo`.
  - First digit locks component ownership: `1` (`internal/syntax`), `2` (`internal/schema`, `internal/ir`), `3` (`internal/compiler`), `4` (`internal/decompiler`), `5` (`internal/cli`, `internal/envoyio`), `6` (`internal/equiv`).

---

### 2.3 `internal/schema`: `SchemaRegistry` & Descriptor Layering

#### 2.3.1 Bundled Envoy v3 Descriptors + Dynamic `--descriptor-set` Layering

A naive implementation that registers dynamic `--descriptor-set` files into `protoregistry.GlobalFiles` / `protoregistry.GlobalTypes` causes irreversible process-wide mutation, breaks concurrent CLI/test calls with different descriptor sets, and fails on schema reloads. Instead, `SchemaRegistry` uses a **two-layer immutable-after-load architecture**:

1. **Base Layer (Bundled `go-control-plane` v3)**:
   - A dedicated internal package `internal/schema/envoyv3init` blank-imports all Envoy xDS v3 packages from `github.com/envoyproxy/go-control-plane/envoy/...` (Bootstrap, LDS, RDS, CDS, EDS, SDS, Admin `config_dump`, core, listener/network/HTTP filters, access loggers, transport sockets, upstream HTTP options, health checkers, ratelimit, RBAC, JWT, Lua, ExtAuthz, Fault, Compressor, etc.) plus `github.com/cncf/xds/go/xds/type/v3` (`xds.type.v3.TypedStruct`), `github.com/cncf/xds/go/udpa/type/v1` (`udpa.type.v1.TypedStruct`), and `google.golang.org/protobuf/types/known/...` (`Any`, `Empty`, `Duration`, `Struct`, `Wrappers`, `Timestamp`).
   - At `NewRegistry` time, `SchemaRegistry` captures a read-only reference to the bundled Envoy/xDS descriptors from `protoregistry.GlobalFiles` and `protoregistry.GlobalTypes` (filtering out non-protobuf internal registrations if any) and builds an immutable lookup index for `ListTypes`, `DescribeType`, and `ClassifyType`.
2. **Dynamic Overlay Layer (`LoadDescriptorSet`)**:
   - Each `SchemaRegistry` instance owns private `localFiles *protoregistry.Files` and `localTypes *protoregistry.Types` protected by an internal `sync.RWMutex` (reads take `RLock`; `LoadDescriptorSet` takes `Lock`).
   - **Algorithm for `LoadDescriptorSet(fds *descriptorpb.FileDescriptorSet)`**:
     1. Validate `fds != nil` and verify every `FileDescriptorProto` has a non-empty `Name`.
     2. Perform **Kahn's topological sort** over `fds.File` by `Dependency` edges so files within the set are registered dependency-first regardless of `protoc` emission order. Detect dependency cycles (`E2004`).
     3. For each file `fdp` in topological order:
        - Check whether `fdp.GetName()` already exists in `localFiles` or the base bundled registry.
        - If it exists: compare normalized descriptor signatures (package, message/enum/extension names, field numbers/types/names). If structurally identical, skip idempotently (this handles common well-known types like `google/protobuf/duration.proto` bundled inside user `protoc --include_imports` outputs without error). If incompatible, return an error wrapping `E2002` (descriptor conflict).
        - Build `protoreflect.FileDescriptor` via `protodesc.NewFile(fdp, layeredFileResolver{local: r.localFiles, base: r.baseFiles})`. Missing transitive dependencies return `E2003`.
        - Register the `FileDescriptor` in `r.localFiles`.
        - Recursively walk all top-level and nested messages, enums, and extensions in the file, registering `dynamicpb.NewMessageType(md)`, `dynamicpb.NewEnumType(ed)`, and `dynamicpb.NewExtensionType(xd)` in `r.localTypes`.
        - Insert/update `TypeInfo` entries with `Tier: Tier2SchemaDriven` (unless the message full name already has a `Tier1Sugared` classification).
3. **Layered Resolvers (`Resolver()` & `ExtensionResolver()`)**:
   - `Resolver()` returns a `layeredTypeResolver` implementing `protoregistry.MessageTypeResolver` (and `protoregistry.ExtensionTypeResolver`) that checks `localTypes` first, then `baseTypes`.
   - `FindMessageByURL(typeURL)` normalizes `typeURL` via `NormalizeTypeURL` (stripping/re-applying `type.googleapis.com/` or custom prefixes like `type.googleprod.com/` cleanly to extract the proto full name after the last `/`), then queries `localTypes` → `baseTypes`.
   - Because `protojson.MarshalOptions.Resolver` and `protojson.UnmarshalOptions.Resolver` consume `reg.Resolver()`, every dynamically loaded message works seamlessly inside `google.protobuf.Any` packing, unpacking, JSON serialization, and `dynamicpb` reflection.

#### 2.3.2 Three-Tier Type Classification (`ClassifyType`)

`ClassifyType(typeURL string) SupportTier` normalizes `typeURL` to a protobuf full name and classifies deterministically:

1. **`Tier1Sugared`**: Returned if the normalized full name is in the curated Tier-1 sugared table (Bootstrap, Listener, FilterChain, HttpConnectionManager, TcpProxy, RouteConfiguration, VirtualHost, Route, Cluster, ClusterLoadAssignment, Secret, DownstreamTlsContext, UpstreamTlsContext, TlsInspector, HttpInspector, ProxyProtocol, FileAccessLog, StdoutAccessLog, StderrAccessLog, and the 11 Tier-1 HTTP filters: Router, Cors, RBAC, ExtAuthz, JwtAuthentication, LocalRateLimit, Lua, Compressor, HTTPFault, HealthCheck, GrpcWeb).
2. **`Tier2SchemaDriven`**: Returned if the normalized full name is **not** Tier-1, AND `FindMessageByName(fullName)` succeeds in either the bundled Envoy v3 descriptors OR dynamically loaded `--descriptor-set` descriptors.
   - **Explicit `TypedStruct` Law (ADR-003)**: Both `xds.type.v3.TypedStruct` and `udpa.type.v1.TypedStruct` are explicitly registered in the base layer and classify as **`Tier2SchemaDriven`**. Neither is ever classified as `Tier3Opaque` or silently rewritten into an `any` block.
3. **`Tier3Opaque`**: Returned if the type is **not** found in either the bundled or dynamic registries (e.g., `type.googleapis.com/acme.filters.http.audit.v1.AuditConfig` when no descriptor set is supplied).

#### 2.3.3 Canonical Envoy v3 Filter, Access Logger & Transport Socket Mapping Tables

Component 2 is the single source of truth for bidirectional mapping between ELL Tier-1 short names, canonical Envoy v3 extension names, and full protobuf type URLs. Both Component 3 (Compiler) and Component 4 (Decompiler) query these tables through `CanonicalFilterName(typeURL)` and `TypeURLForShortName(shortName)`.

| Category | ELL Short Name | Canonical Envoy v3 Name | Protobuf Type URL (`type.googleapis.com/...`) | Tier |
|---|---|---|---|---|
| **Listener Filter** | `tls_inspector` | `envoy.filters.listener.tls_inspector` | `envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector` | Tier 1 |
| **Listener Filter** | `http_inspector` | `envoy.filters.listener.http_inspector` | `envoy.extensions.filters.listener.http_inspector.v3.HttpInspector` | Tier 1 |
| **Listener Filter** | `proxy_protocol` | `envoy.filters.listener.proxy_protocol` | `envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol` | Tier 1 |
| **Network Filter** | `http_connection_manager` | `envoy.filters.network.http_connection_manager` | `envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager` | Tier 1 |
| **Network Filter** | `tcp_proxy` | `envoy.filters.network.tcp_proxy` | `envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy` | Tier 1 |
| **HTTP Filter** | `router` | `envoy.filters.http.router` | `envoy.extensions.filters.http.router.v3.Router` | Tier 1 |
| **HTTP Filter** | `cors` | `envoy.filters.http.cors` | `envoy.extensions.filters.http.cors.v3.Cors` | Tier 1 |
| **HTTP Filter** | `rbac` | `envoy.filters.http.rbac` | `envoy.extensions.filters.http.rbac.v3.RBAC` | Tier 1 |
| **HTTP Filter** | `ext_authz` | `envoy.filters.http.ext_authz` | `envoy.extensions.filters.http.ext_authz.v3.ExtAuthz` | Tier 1 |
| **HTTP Filter** | `jwt_authn` | `envoy.filters.http.jwt_authn` | `envoy.extensions.filters.http.jwt_authn.v3.JwtAuthentication` | Tier 1 |
| **HTTP Filter** | `local_ratelimit` | `envoy.filters.http.local_ratelimit` | `envoy.extensions.filters.http.local_ratelimit.v3.LocalRateLimit` | Tier 1 |
| **HTTP Filter** | `lua` | `envoy.filters.http.lua` | `envoy.extensions.filters.http.lua.v3.Lua` | Tier 1 |
| **HTTP Filter** | `compressor` | `envoy.filters.http.compressor` | `envoy.extensions.filters.http.compressor.v3.Compressor` | Tier 1 |
| **HTTP Filter** | `fault` | `envoy.filters.http.fault` | `envoy.extensions.filters.http.fault.v3.HTTPFault` | Tier 1 |
| **HTTP Filter** | `health_check` | `envoy.filters.http.health_check` | `envoy.extensions.filters.http.health_check.v3.HealthCheck` | Tier 1 |
| **HTTP Filter** | `grpc_web` | `envoy.filters.http.grpc_web` | `envoy.extensions.filters.http.grpc_web.v3.GrpcWeb` | Tier 1 |
| **Access Logger** | `file` | `envoy.access_loggers.file` | `envoy.extensions.access_loggers.file.v3.FileAccessLog` | Tier 1 |
| **Access Logger** | `stdout` | `envoy.access_loggers.stdout` | `envoy.extensions.access_loggers.stream.v3.StdoutAccessLog` | Tier 1 |
| **Access Logger** | `stderr` | `envoy.access_loggers.stderr` | `envoy.extensions.access_loggers.stream.v3.StderrAccessLog` | Tier 1 |
| **Transport Socket (Downstream)** | `downstream_tls` (`tls` in `filter_chain`) | `envoy.transport_sockets.tls` | `envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext` | Tier 1 |
| **Transport Socket (Upstream)** | `upstream_tls` (`tls` in `cluster`) | `envoy.transport_sockets.tls` | `envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext` | Tier 1 |
| **Transport Socket** | `raw_buffer` | `envoy.transport_sockets.raw_buffer` | `envoy.extensions.transport_sockets.raw_buffer.v3.RawBuffer` | Tier 2 |
| **Tier-2 Registered Example** | *(none)* | `envoy.filters.http.buffer` | `envoy.extensions.filters.http.buffer.v3.Buffer` | Tier 2 |
| **Tier-2 TypedStruct (v3)** | *(none)* | *(contextual)* | `xds.type.v3.TypedStruct` | Tier 2 |
| **Tier-2 TypedStruct (v1)** | *(none)* | *(contextual)* | `udpa.type.v1.TypedStruct` | Tier 2 |

*Disambiguation note for `tls`*: Both `DownstreamTlsContext` and `UpstreamTlsContext` map via `CanonicalFilterName(typeURL)` to `"envoy.transport_sockets.tls"`. For `TypeURLForShortName`, `"downstream_tls"` and `"upstream_tls"` resolve unambiguously, while Tier-1 `tls { ... }` blocks resolve contextually (downstream inside `filter_chain`, upstream inside `cluster`). Additionally, `CanonicalFilterName` contains a secondary table of well-known Tier-2 Envoy extension names (such as `envoy.extensions.filters.http.buffer.v3.Buffer` → `envoy.filters.http.buffer`) for diagnostic hints and `ell schema describe`.

#### 2.3.4 Byte-Size Field Detection (`IsByteSizeField`)

Per ADR-004, `Decompile` emits binary byte-size units (`KiB`, `MiB`, `GiB`) **only** when `PreserveByteUnits` is true, `SchemaRegistry.IsByteSizeField(fd)` returns `true`, and the integer value is an exact positive multiple of `1024`.

`IsByteSizeField(fd protoreflect.FieldDescriptor) bool` evaluates the following deterministic predicate:

1. **Type Gate**: `fd` MUST NOT be a list or map, and its scalar/wrapper type MUST be one of:
   - Proto scalar kinds: `Int32Kind`, `Uint32Kind`, `Int64Kind`, `Uint64Kind`, `Sint32Kind`, `Sint64Kind`, `Fixed32Kind`, `Fixed64Kind`, `Sfixed32Kind`, `Sfixed64Kind`, OR
   - Message kind whose `fd.Message().FullName()` is one of `google.protobuf.UInt32Value`, `google.protobuf.UInt64Value`, `google.protobuf.Int32Value`, `google.protobuf.Int64Value`.
   - If not, return `false`.
2. **Unit Exclusion Gate**: If `string(fd.Name())` ends in `_kb`, `_mb`, `_gb`, `_kib`, `_mib`, or `_gib` (e.g., `HttpConnectionManager.max_request_headers_kb`, whose unit is already KiB rather than bytes!), return `false`. Emitting `64KiB` for a `_kb` field would introduce a 1024× semantic bug.
3. **Suffix Rule**: If `string(fd.Name())` ends in `_bytes` or `_byte_size` (e.g., `per_connection_buffer_limit_bytes`, `max_request_bytes`, `buffer_size_bytes`), return `true`.
4. **Curated Field Table**: Otherwise, check `r.byteSizeFields[fd.FullName()]`, which lists Envoy v3 fields representing raw byte counts whose proto names omit the `_bytes` suffix:
   - `envoy.config.core.v3.Http2ProtocolOptions.initial_stream_window_size`
   - `envoy.config.core.v3.Http2ProtocolOptions.initial_connection_window_size`
   - `envoy.config.core.v3.Http2ProtocolOptions.hpack_table_size`
   - `envoy.config.core.v3.Http2ProtocolOptions.max_outbound_frame_size`
   - `envoy.extensions.compression.gzip.compressor.v3.Gzip.chunk_size`
   - `envoy.extensions.filters.http.decompressor.v3.Decompressor.CommonDirectionConfig.min_content_length` (bytes)
   - `envoy.extensions.filters.http.compressor.v3.Compressor.content_length` (bytes)

**Canonical Byte-Size Formatter (`FormatByteSizeCanonical(v uint64) (string, bool)`)**:
- If `v == 0` or `v%1024 != 0`: return `"", false` (emit plain decimal integer).
- If `v%(1024*1024*1024) == 0`: return `fmt.Sprintf("%dGiB", v/(1024*1024*1024)), true`.
- Else if `v%(1024*1024) == 0`: return `fmt.Sprintf("%dMiB", v/(1024*1024)), true`.
- Else: return `fmt.Sprintf("%dKiB", v/1024), true`.
- Notice that decimal SI units (`KB`/`MB`/`GB`, powers of 1000) are **accepted on compile** (e.g., `10MB` = `10000000`) and canonically decompile to plain integers unless they happen to be exact multiples of 1024 (e.g., `10MB` = `10000000` is not divisible by 1024, so it stays `10000000`; `1MiB` = `1048576` is exact `1 * 1024^2`, so it decompiles to `1MiB`), guaranteeing ADR-005 Invariant 2 (`D(C(D(x))) == D(x)`).

---

### 2.4 Lossless Wire Codec Engine & Unregistered-`Any` Overlay Carrier

#### 2.4.1 Why `UnregisteredAnyOverlay` Exists

`google.golang.org/protobuf/encoding/protojson` refuses to unmarshal a JSON object containing `"@type": "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"` when that descriptor is absent from the `Resolver`. Storing raw JSON text inside `anypb.Any.Value` would be **catastrophically invalid** because `anypb.Any.Value` MUST hold protobuf wire-encoded bytes (`proto.Marshal` would emit corrupt wire frames and PGV/`protojson` would fail). Likewise, wrapping an unregistered JSON `Any` inside `xds.type.v3.TypedStruct` would **silently mutate the Envoy schema** (changing the `@type` URL and wire semantics, violating ADR-003 and ADR-005 Invariant 1).

Component 2 solves this cleanly via `XDSMessage`:

```go
type UnregisteredAnyOverlay struct {
    ProtoPath string          // Canonical proto path, e.g. "static_resources.listeners[0]...http_filters[1].typed_config"
    TypeURL   string          // Normalized "type.googleapis.com/..." URL
    RawJSON   json.RawMessage // Canonical JSON object payload (fields without "@type")
}

type XDSMessage struct {
    Message          proto.Message            // Valid Envoy v3 proto.Message (unregistered Any slots hold placeholder Any{TypeUrl, Value: nil})
    UnregisteredAnys []UnregisteredAnyOverlay // Sorted by ProtoPath; empty when all Any types are registered
}
```

#### 2.4.2 Canonical `ProtoPath` Grammar

Every `UnregisteredAnyOverlay.ProtoPath` (and `diag.Diagnostic.ProtoPath` / `equiv.DiffEntry.Path`) follows a single unambiguous grammar:

```ebnf
proto_path   = segment { "." segment } ;
segment      = field_name { index_suffix } ;
field_name   = snake_case_proto_field_name ;       (* ALWAYS descriptor fd.Name(), never camelCase *)
index_suffix = "[" uint_index "]"                  (* repeated field element, e.g. listeners[0] *)
             | "[" quoted_json_string "]"          (* string map key, e.g. typed_per_filter_config["envoy.filters.http.rbac"] *)
             | "[" int_or_bool_literal "]" ;       (* integer/bool map key, e.g. status_codes[404] or flags[true] *)
```

**Canonical `ProtoPath` Laws**:
1. Every `field_name` segment MUST be normalized to the descriptor's canonical `snake_case` name (`string(fd.Name())`), even when input JSON/YAML uses `camelCase` (`W2001`).
2. Every `UnregisteredAnyOverlay.ProtoPath` is ALWAYS relative to its own `XDSMessage` envelope root — it NEVER carries a multi-message `[i].` array prefix.
3. Map key suffixes use canonical JSON-escaped quoted strings (`["escaped_str"]`) for `string` keys, unquoted base-10 literals (`[404]`, `[-1]`) for integer keys (`int32`/`uint32`/`int64`/`uint64`), and unquoted `true`/`false` (`[true]`) for `bool` keys.

Example from `gateway.ell`:
```
static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config
```
Notice that `filters[0].typed_config` is itself a **registered** `google.protobuf.Any` (`HttpConnectionManager`), and `http_filters[1].typed_config` is an **unregistered** `google.protobuf.Any` (`AuditConfig`) nested *inside* that registered `Any`.

#### 2.4.3 `yaml.v3` AST → Ordered JSON AST Bridge (64-bit Fidelity)

`DecodeWire` NEVER unmarshals YAML into Go `map[string]any` (which uses `yaml.v3` default coercions, drops key order, converts timestamps to `time.Time`, and risks `float64` precision loss on large `int64`/`uint64` values via `encoding/json`). Instead, `internal/schema` uses an internal **Ordered JSON AST** (`jNode`: `jObject{entries []jKV}`, `jArray{elems []*jNode}`, `jString{val string}`, `jNumber{raw string}`, `jBool{val bool}`, `jNull{}`):

1. **YAML Parsing**: Parse input with `yaml.NewDecoder(bytes.NewReader(input))` into `*yaml.Node` documents (supporting multi-document `---` streams for `resource-yaml`).
2. **Anchor & Alias Resolution**: Track an active recursion set while dereferencing `yaml.AliasNode`; reject cyclic anchors (`E2010`) and cap total expanded nodes (default 1,000,000 nodes) to prevent YAML billion-laughs DoS (`E2010`).
3. **Tag & Type Conversion (`yaml.ScalarNode` → `jNode`)**:
   - `!!str`: Emit `jString{val: n.Value}`.
   - `!!timestamp` (unquoted YAML dates like `2026-01-01`): Preserve raw lexical string `jString{val: n.Value}` instead of Go `time.Time` formatting, preventing unintended string mutation.
   - `!!int`: Validate lexical integer (`strconv.ParseInt` or `strconv.ParseUint`, handling YAML base-10, `0x`, `0o`, `_` separators) and normalize to canonical base-10 digits stored in `jNumber{raw: base10Str}`. Because `jNumber` emits raw JSON digits directly without touching `float64`, exact 64-bit values like `9223372036854775807` (`math.MaxInt64`) and `18446744073709551615` (`math.MaxUint64`) survive with **zero precision loss** into `protojson.Unmarshal`!
   - `!!float`: Handle standard finite floats in `jNumber{raw}`; convert YAML `.inf`, `-.inf`, `.nan` to canonical protojson strings `"Infinity"`, `"-Infinity"`, `"NaN"`.
   - `!!bool`: Emit `jBool`.
   - `!!null`: Emit `jNull`.
   - `!!binary`: Emit `jString` (base64 text for protobuf `bytes` fields).
4. **Mapping Key Validation (`yaml.MappingNode`)**:
   - Keys MUST be `!!str` scalars (or decimal `!!int` scalars converted to their base-10 string key for Envoy `map<uint32/int32, ...>` fields; duplicate keys after normalization produce `E2011`).
   - Non-scalar keys (`MappingNode`, `SequenceNode`), `!!null`, `!!bool`, and `!!float` keys are rejected cleanly with `E2011` and the exact YAML line/column.

#### 2.4.4 `DecodeWire` Algorithm (Descriptor-Guided Pre-`protojson` Extract & Post-Unmarshal Placeholder Swap)

```
Input bytes (YAML / JSON / ConfigDump)
   │
   ▼ 1. Format detection (if FormatAuto) & yaml.v3 / json.Decoder -> []*jNode
   ▼ 2. Root dispatch by WireFormat:
        - FormatBootstrap*: target descriptor = envoy.config.bootstrap.v3.Bootstrap
        - FormatXDSSnapshot*: dispatch listeners/routes/clusters/endpoints/secrets to their Envoy v3 descriptors
        - FormatConfigDump: target descriptor = envoy.admin.v3.ConfigDump (then delegate to ExtractConfigDumpEnvelopes)
        - FormatResource*: for each standalone document jObject:
            If root "@type" string key is present:
                resolve MessageType via reg.FindMessageByURL(reg.NormalizeTypeURL(atType))
                STRIP root "@type" from jObject before protojson.Unmarshal (so DiscardUnknown: false succeeds!)
            Else (third-party document lacking "@type"):
                infer target MessageDescriptor via field-signature heuristics (E2013 if ambiguous)
   ▼ 3. Descriptor-guided pre-protojson AST walk (for each target (jNode, rootMD)):
        Walk (jObj, md, pathPrefix="") strictly guided by protoreflect.MessageDescriptor:
        - For each (rawKey, childVal) in jObj:
            Resolve fd := md.Fields().ByTextName(rawKey) ?? md.Fields().ByJSONName(rawKey)
            If rawKey != string(fd.Name()) -> emit W2001 (camelCase input); ALWAYS append canonical string(fd.Name()) to path!
            If fd is unknown -> leave for protojson.Unmarshal(DiscardUnknown: false) to report E2014.
            - If fd is a map field: format key suffix canonically (["escaped_str"] or [404]/[true]);
              recurse on map value using fd.MapValue() descriptor.
            - If fd is a repeated message field: iterate elements with [idx] suffix; recurse with fd.Message().
            - If fd (or element/map-value) message descriptor is google.protobuf.Struct or google.protobuf.Value:
                STOP recursion immediately! (NEVER inspect arbitrary user keys named "@type" inside
                google.protobuf.Struct / xds.type.v3.TypedStruct.value / udpa.type.v1.TypedStruct.value.)
            - If fd (or element/map-value) message descriptor is google.protobuf.Any:
                Read "@type" string from childVal:
                normURL := reg.NormalizeTypeURL(atType)
                if mt, ok := reg.FindMessageByURL(normURL); ok:
                    // Registered Any (including xds.type.v3.TypedStruct & udpa.type.v1.TypedStruct)
                    // Recurse descriptor-guided into sibling fields using mt.Descriptor()!
                    // (If mt is TypedStruct, its "value" field has descriptor google.protobuf.Struct and stops safely.)
                else:
                    // Unregistered Any!
                    // Extract all sibling fields (excluding "@type") -> canonical sorted JSON -> RawJSON
                    // Record UnregisteredAnyOverlay{ProtoPath: canonicalPath, TypeURL: normURL, RawJSON}
                    // Mutate childVal in-place to: {"@type": "type.googleapis.com/google.protobuf.Empty"}
            - For all other message fields: recurse with fd.Message().
   ▼ 4. Serialize modified jNode -> JSON bytes -> protojson.UnmarshalOptions{
            Resolver: reg.Resolver(), DiscardUnknown: false
        }.Unmarshal(jsonBytes, targetMsg)
        (Rejects unknown fields on known protos with E2014; preserves 64-bit ints)
   ▼ 5. Post-unmarshal placeholder swap (for each overlay, deepest ProtoPath first):
        Walk targetMsg along overlay.ProtoPath using protoreflect:
        - If traversing through an intermediate registered google.protobuf.Any:
            unpack intermediate Any via reg.Resolver() into mutable child proto.Message,
            recurse to swap leaf Any, then re-pack child proto.Message via anypb.New(...)!
        - At leaf google.protobuf.Any field:
            replace Empty placeholder with &anypb.Any{TypeUrl: overlay.TypeURL, Value: nil}
   ▼ 6. If FormatConfigDump: call ExtractConfigDumpEnvelopes(cd, overlays, reg, opts) to project & rebase.
        Sort each envelope's UnregisteredAnys lexicographically by ProtoPath (always relative to that envelope root)
        -> return []*XDSMessage
```

**Why descriptor-guided traversal is mandatory**: A naive AST walk scanning every JSON object for an `"@type"` key would corrupt arbitrary user data inside `google.protobuf.Struct` fields (such as `Node.metadata`, `Endpoint.metadata`, or `xds.type.v3.TypedStruct.value`) that legitimately contain a key named `"@type"`. Walking strictly via `protoreflect.MessageDescriptor` descends into `"@type"` handling **only** on fields whose protobuf descriptor is `google.protobuf.Any` (singular, repeated, or map value), guaranteeing zero false positives and canonical `snake_case` `ProtoPath` normalization even when inputs contain `camelCase` keys.

**Why deepest-first re-packing works cleanly**: If an outer registered `Any` (like `HttpConnectionManager`) contains multiple unregistered `Any` overlays (e.g., `http_filters[1].typed_config` and `http_filters[3].typed_config`), grouping overlays by their parent intermediate `Any` path unpacks `HttpConnectionManager` once, swaps all child leaf placeholders inside it, and re-packs `HttpConnectionManager` once — $O(\text{depth})$ and zero redundant re-packing!

#### 2.4.5 `EncodeWire` Algorithm (Pre-Marshal Swap & Post-`protojson` Splice)

```
Input: []*XDSMessage, format WireFormat, reg *SchemaRegistry
   │
   ▼ 1. Validate format.IsOutputCapable() (reject FormatAuto / FormatConfigDump with E2012)
   ▼ 2. For each env in msgs:
        a. If len(env.UnregisteredAnys) > 0:
             Clone env.Message via proto.Clone (NEVER mutate caller's XDSMessage!)
             For each overlay grouped by intermediate Any:
               Walk cloned message along overlay.ProtoPath, unpacking intermediate registered Anys,
               verify leaf Any has TypeUrl == overlay.TypeURL and len(Value) == 0 (else E2016),
               swap leaf to &anypb.Any{TypeUrl: "type.googleapis.com/google.protobuf.Empty"},
               re-pack intermediate registered Anys.
        b. Marshal message via:
             protojson.MarshalOptions{
                 UseProtoNames:   true,
                 EmitUnpopulated: false,
                 Resolver:        reg.Resolver(),
             }.Marshal(msgToMarshal)
        c. Parse marshaled JSON into ordered jNode AST (preserving exact jNumber tokens).
        d. Splice pass (for each overlay in env.UnregisteredAnys, shallowest to deepest):
             Locate jNode at overlay.ProtoPath (must match Empty placeholder).
             Parse overlay.RawJSON into jObject, construct spliced jObject with
             "@type": overlay.TypeURL as the FIRST key, followed by canonically sorted keys from RawJSON.
             Replace placeholder jNode with spliced jObject.
        e. If format is FormatResourceYAML or FormatResourceJSON:
             ALWAYS inject "@type": "type.googleapis.com/" + string(env.Message.ProtoReflect().Descriptor().FullName())
             as the FIRST key of the document's root jObject so DecodeWire resolves the exact MessageDescriptor
             unambiguously without heuristics.
   ▼ 3. Wrap envelopes according to WireFormat:
        - FormatBootstrapJSON / FormatBootstrapYAML: single root Bootstrap jObject
        - FormatResourceJSON: single jObject (if len == 1) or JSON array (if len > 1), each with root "@type"
        - FormatResourceYAML: single YAML doc or multi-doc YAML separated by "---\n", each with root "@type"
        - FormatXDSSnapshotJSON / FormatXDSSnapshotYAML:
            {"listeners": [...], "routes": [...], "clusters": [...], "endpoints": [...], "secrets": [...]}
            (omitting empty collections; deterministic key order)
   ▼ 4. Emit canonical output:
        - JSON formats: deterministic 2-space indented UTF-8 JSON with trailing newline (no HTML escaping).
        - YAML formats: convert ordered jNode -> *yaml.Node tree (2-space indent, preserving exact
          int64/uint64 numeric literals and quoting ambiguous YAML 1.1/1.2 strings like "on", "off",
          "yes", "no", "true", "false", "null", "123", "1.0") -> yaml.Encoder.
```

**Unregistered binary `any_raw` guard during `EncodeWire`**: If `protojson.Marshal` encounters an `&anypb.Any{TypeUrl: u, Value: nonEmptyBytes}` whose `u` is NOT in `reg.Resolver()` and NOT in `UnregisteredAnys` (i.e., an `any_raw` payload with raw wire bytes and no loaded descriptor), `protojson` cannot decode wire bytes into JSON. `EncodeWire` detects this pre-marshal (or intercepts the resolver miss) and returns a structured `SchemaError` wrapping diagnostic code `E2015` (which Component 3 surfaces to the user as `E3012` per `SPEC.md` ADR-003, advising either supplying `--descriptor-set` or emitting binary protobuf).

#### 2.4.6 Format Auto-Detection (`FormatAuto`) & `/config_dump` Deduplication

When `DecodeWire` receives `format == FormatAuto`:
1. Determine lexical container: if trimmed first non-whitespace byte is `{` or `[`, parse via JSON parser; otherwise parse via `yaml.v3` decoder (note: valid JSON is also valid YAML 1.2, but using `encoding/json` token streaming for JSON inputs yields exact JSON format detection).
2. Inspect top-level structure:
   - Single object with `"configs"` array whose elements carry `"@type"` matching `envoy.admin.v3.*ConfigDump` → `FormatConfigDump`.
   - Single object with any of `"static_resources"`, `"dynamic_resources"`, `"node"`, `"admin"`, `"layered_runtime"`, `"overload_manager"`, `"stats_sinks"` (and no `"@type"` asserting a different resource) → `FormatBootstrapJSON` / `FormatBootstrapYAML`.
   - Single object whose keys are a non-empty subset of `{"listeners", "routes", "clusters", "endpoints", "secrets"}` and values are arrays → `FormatXDSSnapshotJSON` / `FormatXDSSnapshotYAML`.
   - Multi-document YAML, JSON array, or single object with `"@type"` or standalone resource fields (`"virtual_hosts"`, `"load_assignment"`, `"endpoints"`, `"filter_chains"`, `"tls_certificate"`) → `FormatResourceJSON` / `FormatResourceYAML`.
   - Otherwise return `E2013` (ambiguous or unrecognized xDS wire format).

**Sole Wire-Level `/config_dump` Extraction & Normalized Projection (`FormatConfigDump` & `ExtractConfigDumpEnvelopes`)**:
- `schema.DecodeWire(..., FormatConfigDump, ...)` (backed by the exported `ExtractConfigDumpEnvelopes(cd, rawOverlays, reg, opts)`) is the **sole wire-level extractor** of `envoy.admin.v3.ConfigDump`. Component 4 never duplicates `/config_dump` wire parsing or deduplication; when a caller passes a raw `*adminv3.ConfigDump` directly to `DecompileEnvelopes` or `DecompileProtos`, Component 4 delegates straight to `schema.ExtractConfigDumpEnvelopes`.
- **Three-way static deduplication**:
  1. **Named static resources**: When `opts.IncludeStatic == true`, `BootstrapConfigDump.bootstrap.static_resources.{listeners, clusters, secrets}` are authoritative. Record every non-empty `(kind, name)` into `seenStatic`; matching entries in `ListenersConfigDump.static_listeners`, `ClustersConfigDump.static_clusters`, and `SecretsConfigDump.static_secrets` are skipped with `W2004`.
  2. **Unnamed static resources (`name == ""`)**: Keyed by a **canonical content hash** (SHA-256 over deterministic `proto.MarshalOptions{Deterministic: true}` bytes + sorted rebased `UnregisteredAnys`) rather than `(kind, "")` — so two distinct unnamed static listeners are NEVER collapsed, while true duplicate copies from `static_listeners` are deduplicated cleanly (`W2004`).
  3. **Inline static routes & endpoints (`seenInlineStatic`)**: Walk `BootstrapConfigDump.bootstrap.static_resources.listeners` (unpacking `HttpConnectionManager` filters to inspect inline `route_config`) and `static_resources.clusters` (inspecting inline `load_assignment`) to populate `seenInlineStatic` (keyed by `(kind, name, canonicalHash)`). Any matching `RoutesConfigDump.static_route_configs` or `EndpointsConfigDump.static_endpoint_configs` entry already embedded inline inside `Bootstrap.static_resources` is skipped with `W2004` rather than emitted a second time as a duplicate top-level resource.
- **Active-state projection & overlay rebasing**:
  - From dynamic dumps (`dynamic_listeners[*].active_state.listener`, `dynamic_route_configs[*].route_config`, `dynamic_active_clusters[*].cluster`, `dynamic_endpoint_configs[*].endpoint_config`, `dynamic_active_secrets[*].secret`, and `ScopedRoutesConfigDump`), extract active resources when `opts.IncludeDynamic == true`. Skip warming, draining, and error states (`warming_state`, `draining_state`, `error_state`, `dynamic_warming_clusters`, `dynamic_warming_secrets`) with informational diagnostic `I2002`.
  - Inspect `DataSource` fields for Envoy's `"[redacted]"` sentinel so Component 4 can surface `W4005`.
  - **Rebase `UnregisteredAnyOverlay.ProtoPath`**: Every overlay extracted under a `/config_dump` wrapper path (e.g., `configs[0].bootstrap.static_resources.listeners[0]...` or `configs[1].dynamic_listeners[0].active_state.listener...`) is rebased by stripping its dump prefix so `overlay.ProtoPath` is strictly relative to its extracted target `XDSMessage` root.
- **Canonical normalized projection output**:
  - `ExtractConfigDumpEnvelopes` emits envelopes in a single canonical layout:
    1. If `opts.IncludeStatic == true` and `BootstrapConfigDump.bootstrap` is present: emit `Bootstrap` first as a cloned envelope with `static_resources.{listeners, clusters, secrets}` **cleared** (retaining `node`, `admin`, `dynamic_resources`, `layered_runtime`, `stats_sinks`, `overload_manager`, and all remaining Bootstrap fields/passthrough; clearing `static_resources` itself if no other fields remain on it). Its static listeners, clusters, and secrets are promoted into the flat resource list below (preserving their rebased `UnregisteredAnys`).
    2. Followed by **all included static + dynamic resources** sorted deterministically by `(ResourceKindPriority, Name, CanonicalContentHash)` where `ResourceKindPriority` is strictly: `listener` (0) `<` `route_config` (1) `<` `cluster` (2) `<` `endpoints` (3) `<` `secret` (4) `<` `scoped_route` (5) `<` other typed resources (6).
  - **Round-trip consequence (`VC-5.2`)**: Because `compiler.Compile(..., FormatResourceYAML)` produces the identical `[Bootstrap (static_resources cleared), ...standalone resources]` shape, `C(D(x), FormatResourceYAML) ≡_xDS DecodeWire(x, FormatConfigDump)` holds with exact 1:1 structural equivalence for both static-only and mixed static+dynamic `/config_dump` snapshots.

---

### 2.5 `internal/ir`: Complete Typed IR Hierarchy & Presence Model

#### 2.5.1 Universal `Passthrough` Embedding

Every block-level IR struct embeds `Passthrough`:

```go
type Passthrough struct {
    RawFields     []FieldEntry   // Tier-3 raw { ... } field overlays (declaration order preserved)
    UnknownFields []UnknownField // Wire-level protobuf unknown fields (exact wire order preserved)
}
```

This guarantees that `raw { ... }` and `unknown_fields { ... }` are legal on `bootstrap`, every top-level resource, every `TypedMessage`, and **every nested Tier-1 struct** (`filter_chain`, `tls`, `http_connection_manager`, `route_config`, `virtual_host`, `route`, `forward`, `retry_policy`, `health_check`, `circuit_breakers`, `endpoints`, `locality`, `endpoint`, `address`, `data_source`, etc.) with zero schema blind spots.

#### 2.5.2 Proto3 Presence, Wrapper Types & Empty Submessages in IR

The IR uses Go's type system to make invalid presence states unrepresentable:

| Proto3 Construct | Go Representation in `internal/ir` | Omitted (`unset`) | Explicitly Set Zero / Empty |
|---|---|---|---|
| `google.protobuf.BoolValue` | `*bool` | `nil` | `ptr(false)` (`use_remote_address = false`) |
| `google.protobuf.UInt32Value` | `*uint32` | `nil` | `ptr(uint32(0))` (`max_connections = 0`) |
| `google.protobuf.Int32Value` | `*int32` | `nil` | `ptr(int32(0))` |
| `google.protobuf.UInt64Value` | `*uint64` | `nil` | `ptr(uint64(0))` |
| `google.protobuf.DoubleValue` | `*float64` | `nil` | `ptr(0.0)` |
| `google.protobuf.StringValue` | `*string` | `nil` | `ptr("")` |
| `google.protobuf.Duration` | `*DurationValue` | `nil` | `&DurationValue{Seconds: 0, Nanos: 0}` (`0s`) |
| Submessage (including empty) | `*SomeSpec` (pointer) | `nil` | `&SomeSpec{}` (non-nil empty struct, e.g., `router {}`, `tls_inspector {}`, `http {}`) |
| `oneof` active branch | Tagged enum `Kind` + branch pointer/value | `Kind == KindUnset` | `Kind == KindPrefix && PathValue == ""` (preserves active empty `oneof`!) |
| Non-optional proto3 scalar | Plain Go value (`string`, `uint32`, `bool`) | Zero value | Non-zero value |
| Map fields (e.g., `typed_per_filter_config`) | Ordered slice (`[]*NamedExtension` / `[]FieldEntry`) | `nil` / empty | Deterministic order (lexicographically sorted on decompile) |
| Non-canonical filter/socket name | Explicit `FilterName string` (or `Name string`) | `""` → implies canonical name from `SchemaRegistry` | Non-empty string → preserves exact legacy/custom name |

#### 2.5.3 Duration Representation (`DurationValue`)

`google.protobuf.Duration` spans `[-315,576,000,000s, +315,576,000,000s]` with nanosecond precision, which overflows Go's `time.Duration` (`int64` nanoseconds ≈ ±292 years). `ir.DurationValue` stores `{Seconds int64, Nanos int32}` directly with the protobuf invariant: `Seconds` and `Nanos` have the same sign (or one is zero), and `-999_999_999 <= Nanos <= +999_999_999`.

**Canonical Duration Formatting Rule (ADR-004, Total & Overflow-Free)**:
1. `Seconds == 0 && Nanos == 0` → `"0s"`.
2. If negative (`Seconds < 0 || Nanos < 0`): emit `"-"` + canonical format of magnitude `(|Seconds|, |Nanos|)` using `uint64` arithmetic (safe even at `math.MinInt64`).
3. For positive `(sec, nanos)`:
   - If `nanos == 0`:
     - If `sec % 3600 == 0` → `fmt.Sprintf("%dh", sec/3600)`
     - Else if `sec % 60 == 0` → `fmt.Sprintf("%dm", sec/60)`
     - Else → `fmt.Sprintf("%ds", sec)`
   - Else if `sec == 0`:
     - If `nanos % 1_000_000 == 0` → `fmt.Sprintf("%dms", nanos/1_000_000)`
     - Else if `nanos % 1_000 == 0` → `fmt.Sprintf("%dus", nanos/1_000)`
     - Else → `fmt.Sprintf("%dns", nanos)`
   - Else (`sec > 0 && nanos > 0`):
     - Format as stripped decimal seconds: `fmt.Sprintf("%d.%s", sec, strings.TrimRight(fmt.Sprintf("%09d", nanos), "0")) + "s"` (e.g., `(1, 500_000_000)` → `"1.5s"`).

---

## 3. Public Interfaces & Data Contracts

All exported types and method signatures below match `SPEC.md` §4.1 and §4.3 verbatim, supplemented with the complete `ir.Value` sum type, Tier-1 `*Spec` structs, and Component 2 diagnostic codes.

### 3.1 `internal/diag` Public API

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

func (s Span) IsZero() bool

type Severity uint8

const (
    SeverityError Severity = iota + 1
    SeverityWarning
    SeverityInfo
)

func (s Severity) String() string // "error", "warning", "info"

type Diagnostic struct {
    Code      string   // Disjoint per-component code (E#xxx / W#xxx / I#xxx)
    Severity  Severity
    Message   string
    Span      Span     // Zero Span if non-source diagnostic (e.g., xDS proto-only)
    Hint      string   // Optional actionable fix suggestion
    ProtoPath string   // Optional Envoy xDS field path (e.g., "static_resources.clusters[0].connect_timeout")
}

func (d Diagnostic) String() string

// Collection & deterministic ordering helpers.
func HasErrors(diags []Diagnostic) bool
func Sort(diags []Diagnostic)
```

### 3.2 `internal/schema` Public API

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

func (f WireFormat) IsOutputCapable() bool
func (f WireFormat) IsYAML() bool
func (f WireFormat) IsJSON() bool
func ParseWireFormat(s string) (WireFormat, error)

type SupportTier uint8

const (
    Tier1Sugared SupportTier = iota + 1
    Tier2SchemaDriven
    Tier3Opaque
)

func (t SupportTier) String() string // "tier1", "tier2", "tier3"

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

type SchemaRegistry struct {
    // Unexported: RWMutex, baseFiles, baseTypes, localFiles, localTypes,
    // tier1Types, shortToURL, urlToCanonicalName, byteSizeFields, typeIndex.
}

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

// Shared canonical unit helpers used consistently by Compiler (M3) and Decompiler (M4).
func FormatByteSizeCanonical(bytes uint64) (string, bool)
func ParseByteSizeLiteral(raw string) (uint64, error)
```

### 3.3 `internal/ir` Public API (Core Types, `Value` Sum Type & Complete Tier-1 `*Spec` Hierarchy)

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

#### 3.3.1 Complete `Value` Sum Type

```go
// Value is the sealed sum type representing any attribute or expression value in IR.
type Value interface {
    irValue()
    ValueSpan() diag.Span
}

type StringValue struct {
    Val  string
    Span diag.Span
}

type IntValue struct {
    Val  int64
    Span diag.Span
}

type UintValue struct {
    Val  uint64
    Span diag.Span
}

type FloatValue struct {
    Val  float64
    Span diag.Span
}

type BoolValue struct {
    Val  bool
    Span diag.Span
}

type NullValue struct {
    Span diag.Span
}

type EnumValue struct {
    Name             string // Bare enum identifier (e.g., "ROUND_ROBIN"), empty when IsExplicitNumber == true
    Number           int32  // Populated for enum(n) unknown open proto3 enum values
    IsExplicitNumber bool   // True => emit enum(Number); False => emit Name
    Span             diag.Span
}

type DurationValue struct {
    Seconds int64 // Protobuf Duration range: [-315576000000, +315576000000]
    Nanos   int32 // Same sign as Seconds (or 0); [-999999999, +999999999]
    Span    diag.Span
}

func (d DurationValue) FormatCanonical() string
func ParseDurationLiteral(raw string) (DurationValue, error)

type ByteSizeValue struct {
    Bytes uint64 // Exact byte count (e.g., 1MiB => 1048576, 64KiB => 65536)
    Raw   string // Original or canonical literal text (e.g., "1MiB")
    Span  diag.Span
}

type DataSourceValue struct {
    Source *DataSource
    Span   diag.Span
}

type SDSRefValue struct {
    Name      string        // sds("server_cert")
    SDSConfig *TypedMessage // Optional explicit ADS/SDS config source when non-default
    Span      diag.Span
}

type ListValue struct {
    Elements []Value
    Span     diag.Span
}

type ObjectValue struct {
    Entries []FieldEntry // Deterministic order (lexicographically sorted on decompile)
    Span    diag.Span
}

type TypedMessageValue struct {
    Message *TypedMessage
    Span    diag.Span
}

type RawExtensionValue struct {
    Extension *RawExtension
    Span      diag.Span
}
```

#### 3.3.2 Complete Tier-1 `*Spec` Structs (All Embedding `Passthrough`)

```go
// --- Shared Core Specs ---

type DataSourceKind uint8

const (
    DataSourceUnset DataSourceKind = iota
    DataSourceFilename
    DataSourceInlineString
    DataSourceInlineBytes
    DataSourceEnvironmentVariable
)

type DataSource struct {
    Kind             DataSourceKind
    Value            string        // Filename, InlineString, or EnvironmentVariable
    Bytes            []byte        // InlineBytes
    WatchedDirectory *TypedMessage // Optional corev3.WatchedDirectory -> forces block form
    UseBlockForm     bool          // True when extra fields/Passthrough require block form
    Span             diag.Span
    Passthrough
}

type AddressKind uint8

const (
    AddressUnset AddressKind = iota
    AddressSocket
    AddressPipe
    AddressEnvoyInternal
)

type AddressSpec struct {
    Kind                     AddressKind
    IP                       string // SocketAddress.Address
    Port                     uint32 // SocketAddress.PortValue
    HasPort                  bool   // Preserves explicit port = 0
    NamedPort                string // SocketAddress.NamedPort
    Protocol                 string // "" or "TCP" (default), "UDP"
    IPv4Compat               bool
    ResolverName             string
    PipePath                 string // Pipe.Path
    PipeMode                 uint32 // Pipe.Mode (non-zero triggers block form)
    InternalServerListener   string // EnvoyInternalAddress.ServerListenerName
    InternalEndpointID       string // EnvoyInternalAddress.EndpointId
    UseBlockForm             bool   // True when non-default fields or Passthrough present
    Span                     diag.Span
    Passthrough
}

type CidrRangeSpec struct {
    AddressPrefix string
    PrefixLen     *uint32
    Span          diag.Span
    Passthrough
}

type NamedExtension struct {
    Key   string            // Map key (e.g., filter name in typed_per_filter_config)
    Typed *TypedMessage     // Mutually exclusive with Raw
    Raw   *RawExtension
    Span  diag.Span
}

type HeaderValueOptionSpec struct {
    Key              string
    Value            string
    AppendAction     string // "" (default APPEND_IF_EXISTS_OR_ADD), OVERWRITE_IF_EXISTS_OR_ADD, ADD_IF_ABSENT, OVERWRITE_IF_EXISTS
    AppendDeprecated *bool  // Preserves legacy BoolValue append field if set in input xDS
    KeepEmptyValue   bool
    Span             diag.Span
    Passthrough
}

type HeaderMutationsSpec struct {
    Options      []*HeaderValueOptionSpec // Ordered list preserving duplicates and interleaved actions
    Remove       []string
    UseShorthand bool // True => emit add {} / set {} shorthands; False => ordered header "<k>" {} blocks
    Span         diag.Span
    Passthrough
}

// --- Bootstrap ---

type BootstrapNode struct {
    Node             *NodeSpec
    Admin            *AdminSpec
    DynamicResources *DynamicResourcesSpec
    LayeredRuntime   *TypedMessage
    StatsSinks       []*GenericExtensionSpec
    OverloadManager  *TypedMessage
    Span             diag.Span
    Passthrough
}

type NodeSpec struct {
    ID       string
    Cluster  string
    Locality *LocalityIDSpec
    Metadata *ObjectValue
    Span     diag.Span
    Passthrough
}

type LocalityIDSpec struct {
    Region  string
    Zone    string
    SubZone string
    Span    diag.Span
    Passthrough
}

type AdminSpec struct {
    Address       *AddressSpec
    AccessLogs    []*AccessLogSpec
    AccessLogPath string
    ProfilePath   string
    Span          diag.Span
    Passthrough
}

type DynamicResourcesSpec struct {
    LDSConfig *TypedMessage
    CDSConfig *TypedMessage
    ADSConfig *TypedMessage
    Span      diag.Span
    Passthrough
}

type GenericExtensionSpec struct {
    Name  string
    Typed *TypedMessage
    Raw   *RawExtension
    Span  diag.Span
    Passthrough
}

// --- LDS (Listener, FilterChain, TLS, Network Filters) ---

type ListenerSpec struct {
    Address                  *AddressSpec
    AdditionalAddresses      []*AddressSpec
    ListenerFilters          []*ListenerFilterSpec
    FilterChains             []*FilterChainSpec
    DefaultFilterChain       *FilterChainSpec
    PerConnectionBufferLimit *uint32 // wrapperspb.UInt32Value
    EnableReusePort          *bool   // wrapperspb.BoolValue
    Transparent              *bool   // wrapperspb.BoolValue
    Freebind                 *bool   // wrapperspb.BoolValue
    Span                     diag.Span
    Passthrough
}

type ListenerFilterSpec struct {
    ShortName      string        // "tls_inspector", "http_inspector", "proxy_protocol", or ""
    FilterName     string        // Explicit Envoy filter name when non-canonical or Tier-2/3
    HasEmptyConfig bool          // True => emit empty typed_config submessage (e.g., TlsInspector{})
    Typed          *TypedMessage // Populated for non-empty Tier-1/Tier-2 config
    Raw            *RawExtension // Populated for Tier-3 any/any_raw
    FilterDisabled *TypedMessage
    Span           diag.Span
    Passthrough
}

type FilterChainSpec struct {
    Name            string
    Match           *FilterChainMatchSpec
    TransportSocket *TransportSocketSpec
    Filters         []*NetworkFilterSpec // Strict declaration order preserved
    Span            diag.Span
    Passthrough
}

type FilterChainMatchSpec struct {
    DestinationPort      *uint32
    PrefixRanges         []*CidrRangeSpec
    ServerNames          []string
    TransportProtocol    string
    ApplicationProtocols []string
    SourcePrefixRanges   []*CidrRangeSpec
    SourcePorts          []uint32
    AddressSuffix        string
    SuffixLen            *uint32
    Span                 diag.Span
    Passthrough
}

type TransportSocketSpec struct {
    SocketName string          // Empty => canonical "envoy.transport_sockets.tls"; non-empty preserves custom/legacy name
    TLS        *TlsContextSpec // Populated for Tier-1 tls { ... }
    Typed      *TypedMessage   // Populated for Tier-2 transport_socket "<name>" { typed ... }
    Raw        *RawExtension   // Populated for Tier-3 transport_socket "<name>" { any / any_raw ... }
    Span       diag.Span
    Passthrough
}

type TlsContextSpec struct {
    IsDownstream             bool
    SNI                      string // UpstreamTlsContext.Sni
    Certificates             []*TlsCertificateSpec
    CertificateSDS           []*SDSRefValue
    Validation               *ValidationContextSpec
    ValidationSDS            *SDSRefValue
    ALPNProtocols            []string
    MinVersion               string // e.g., "TLSv1_2"
    MaxVersion               string
    CipherSuites             []string
    RequireClientCertificate *bool // DownstreamTlsContext.RequireClientCertificate
    AllowRenegotiation       bool  // UpstreamTlsContext.AllowRenegotiation
    Span                     diag.Span
    Passthrough
}

type TlsCertificateSpec struct {
    Chain      *DataSource
    PrivateKey *DataSource
    Password   *DataSource
    OCSPStaple *DataSource
    Span       diag.Span
    Passthrough
}

type ValidationContextSpec struct {
    TrustedCA                 *DataSource
    CRL                       *DataSource
    MatchTypedSubjectAltNames []*TypedMessage
    OnlyVerifyLeafCertCRL     bool
    Span                      diag.Span
    Passthrough
}

type NetworkFilterKind uint8

const (
    NetworkFilterHCM NetworkFilterKind = iota + 1
    NetworkFilterTcpProxy
    NetworkFilterGeneric
)

type NetworkFilterSpec struct {
    Kind       NetworkFilterKind
    FilterName string // Empty => canonical Tier-1 name; non-empty preserves custom/legacy name
    HCM        *HttpConnectionManagerSpec
    TcpProxy   *TcpProxySpec
    Typed      *TypedMessage // Kind == NetworkFilterGeneric (Tier-2)
    Raw        *RawExtension // Kind == NetworkFilterGeneric (Tier-3)
    Span       diag.Span
    Passthrough
}

// --- HCM, AccessLog, HTTP Filters & TcpProxy ---

type HttpConnectionManagerSpec struct {
    FilterName                string // Non-empty when non-canonical (e.g., "envoy.http_connection_manager")
    StatPrefix                string
    RouteConfig               *RouteConfigSpec // Inline route_config
    RDS                       *RdsSpec         // Dynamic RDS
    AccessLogs                []*AccessLogSpec
    HttpFilters               []*HttpFilterSpec // Strict evaluation order preserved
    CodecType                 string
    UseRemoteAddress          *bool // wrapperspb.BoolValue (false != nil)
    XffNumTrustedHops         uint32
    StreamIdleTimeout         *DurationValue
    RequestTimeout            *DurationValue
    RequestHeadersTimeout     *DurationValue
    DrainTimeout              *DurationValue
    DelayedCloseTimeout       *DurationValue
    ServerName                string
    GenerateRequestID         *bool // wrapperspb.BoolValue
    UpgradeConfigs            []*UpgradeConfigSpec
    CommonHttpProtocolOptions *TypedMessage
    Span                      diag.Span
    Passthrough
}

type RdsSpec struct {
    RouteConfigName string
    ConfigSource    *TypedMessage
    Span            diag.Span
    Passthrough
}

type UpgradeConfigSpec struct {
    UpgradeType string
    Enabled     *bool
    Filters     []*HttpFilterSpec
    Span        diag.Span
    Passthrough
}

type AccessLogSpec struct {
    ShortName string        // "file", "stdout", "stderr", or ""
    Name      string        // Explicit Envoy name if non-canonical or Tier-2/3
    Path      string        // FileAccessLog.Path (valid only for "file")
    LogFormat *TypedMessage // Optional structured format
    Typed     *TypedMessage // Generic Tier-2 access_log
    Raw       *RawExtension // Generic Tier-3 access_log
    Filter    *TypedMessage // AccessLogFilter
    Span      diag.Span
    Passthrough
}

type HttpFilterSpec struct {
    ShortName      string        // Tier-1 shorthand ("router", "cors", "rbac", ...) or ""
    FilterName     string        // Explicit Envoy filter name (always set for Tier-2/3 or non-canonical Tier-1)
    IsOptional     bool
    Disabled       bool
    HasEmptyConfig bool          // True => empty typed_config submessage (e.g., Router{})
    Typed          *TypedMessage // Tier-1 configured fields or Tier-2 typed "..." { ... }
    Raw            *RawExtension // Tier-3 any / any_raw
    Span           diag.Span
    Passthrough
}

type TcpProxySpec struct {
    FilterName         string
    StatPrefix         string
    Cluster            string
    WeightedClusters   []*WeightedClusterSpec
    IdleTimeout        *DurationValue
    AccessLogs         []*AccessLogSpec
    MaxConnectAttempts *uint32
    Span               diag.Span
    Passthrough
}

// --- RDS (RouteConfiguration, VirtualHost, Route) ---

type RouteConfigSpec struct {
    Name                string
    VirtualHosts        []*VirtualHostSpec
    InternalOnlyHeaders []string
    RequestHeaders      *HeaderMutationsSpec
    ResponseHeaders     *HeaderMutationsSpec
    ValidateClusters    *bool
    Span                diag.Span
    Passthrough
}

type VirtualHostSpec struct {
    Name                 string
    Domains              []string
    Routes               []*RouteSpec // Strict match order preserved
    RequestHeaders       *HeaderMutationsSpec
    ResponseHeaders      *HeaderMutationsSpec
    RetryPolicy          *RetryPolicySpec
    TypedPerFilterConfig []*NamedExtension // Sorted by Key on decompile
    Span                 diag.Span
    Passthrough
}

type PathMatchKind uint8

const (
    PathMatchUnset PathMatchKind = iota
    PathMatchPrefix
    PathMatchExact
    PathMatchSafeRegex
    PathMatchPathSeparatedPrefix
)

type RouteMatchSpec struct {
    PathKind      PathMatchKind
    PathValue     string
    CaseSensitive *bool
    Headers       []*TypedMessage // HeaderMatcher entries
    QueryParams   []*TypedMessage // QueryParameterMatcher entries
    Grpc          *EmptySpec      // Non-nil => GrpcRouteMatch{} present
    Span          diag.Span
    Passthrough
}

type EmptySpec struct {
    Span diag.Span
    Passthrough
}

type RouteActionKind uint8

const (
    RouteActionUnset RouteActionKind = iota
    RouteActionForward
    RouteActionRedirect
    RouteActionDirectResponse
)

type RouteSpec struct {
    Name                 string
    Match                *RouteMatchSpec
    ActionKind           RouteActionKind
    Forward              *ForwardActionSpec
    Redirect             *RedirectActionSpec
    DirectResponse       *DirectResponseSpec
    RequestHeaders       *HeaderMutationsSpec
    ResponseHeaders      *HeaderMutationsSpec
    TypedPerFilterConfig []*NamedExtension
    Metadata             *ObjectValue
    Span                 diag.Span
    Passthrough
}

type ForwardActionSpec struct {
    Cluster            string
    ClusterHeader      string
    WeightedClusters   []*WeightedClusterSpec
    PrefixRewrite      string
    HostRewriteLiteral string
    Timeout            *DurationValue
    IdleTimeout        *DurationValue
    RetryPolicy        *RetryPolicySpec
    Priority           string
    Span               diag.Span
    Passthrough
}

type WeightedClusterSpec struct {
    Name                 string
    Weight               *uint32
    RequestHeaders       *HeaderMutationsSpec
    ResponseHeaders      *HeaderMutationsSpec
    TypedPerFilterConfig []*NamedExtension
    Span                 diag.Span
    Passthrough
}

type RedirectActionSpec struct {
    HostRedirect   string
    PathRedirect   string
    PrefixRewrite  string
    HttpsRedirect  *bool
    SchemeRedirect string
    PortRedirect   uint32
    ResponseCode   string
    StripQuery     bool
    Span           diag.Span
    Passthrough
}

type DirectResponseSpec struct {
    Status uint32
    Body   *DataSource
    Span   diag.Span
    Passthrough
}

type RetryPolicySpec struct {
    RetryOnRaw           string   // Exact original string (preserved when UseListForm == false)
    RetryOnTokens        []string // Populated when UseListForm == true
    UseListForm          bool     // True iff strings.Join(tokens, ",") == raw with trimmed non-empty tokens
    NumRetries           *uint32  // wrapperspb.UInt32Value
    PerTryTimeout        *DurationValue
    RetriableStatusCodes []uint32
    Span                 diag.Span
    Passthrough
}

// --- CDS (Cluster, CircuitBreakers, OutlierDetection, HealthCheck) ---

type ClusterSpec struct {
    DiscoveryType            string        // STATIC, STRICT_DNS, LOGICAL_DNS, EDS, ORIGINAL_DST
    CustomClusterType        *TypedMessage // Cluster.CustomClusterType
    ConnectTimeout           *DurationValue
    LbPolicy                 string
    PerConnectionBufferLimit *uint32 // wrapperspb.UInt32Value (byte-size field)
    CircuitBreakers          *CircuitBreakersSpec
    OutlierDetection         *OutlierDetectionSpec
    HealthChecks             []*HealthCheckSpec
    TransportSocket          *TransportSocketSpec
    Endpoints                *EndpointsSpec // Inline load_assignment
    EDS                      *EdsSpec       // Dynamic EDS config
    Http2                    *Http2OptionsSpec
    UpstreamProtocolOptions  *TypedMessage
    DnsRefreshRate           *DurationValue
    RespectDnsTTL            bool
    Span                     diag.Span
    Passthrough
}

type CircuitBreakersSpec struct {
    Thresholds []*CircuitBreakerThresholdSpec
    Span       diag.Span
    Passthrough
}

type CircuitBreakerThresholdSpec struct {
    Priority           string  // "DEFAULT" or "HIGH"
    MaxConnections     *uint32 // wrapperspb.UInt32Value (0 != nil)
    MaxPendingRequests *uint32
    MaxRequests        *uint32
    MaxRetries         *uint32
    TrackRemaining     bool
    Span               diag.Span
    Passthrough
}

type OutlierDetectionSpec struct {
    Consecutive5xx               *uint32
    Interval                     *DurationValue
    BaseEjectionTime             *DurationValue
    MaxEjectionPercent           *uint32
    EnforcingConsecutive5xx      *uint32
    SuccessRateMinimumHosts      *uint32
    SuccessRateRequestVolume     *uint32
    Span                         diag.Span
    Passthrough
}

type HealthCheckKind uint8

const (
    HealthCheckUnset HealthCheckKind = iota
    HealthCheckHTTP
    HealthCheckTCP
    HealthCheckGRPC
    HealthCheckCustom
)

type HealthCheckSpec struct {
    Timeout            *DurationValue
    Interval           *DurationValue
    UnhealthyThreshold *uint32 // wrapperspb.UInt32Value
    HealthyThreshold   *uint32 // wrapperspb.UInt32Value
    InitialJitter      *DurationValue
    IntervalJitter     *DurationValue
    NoTrafficInterval  *DurationValue
    ReuseConnection    *bool // wrapperspb.BoolValue
    Kind               HealthCheckKind
    HTTP               *HttpHealthCheckSpec
    TCP                *TcpHealthCheckSpec
    GRPC               *GrpcHealthCheckSpec
    Custom             *TypedMessage
    Span               diag.Span
    Passthrough
}

type HttpHealthCheckSpec struct {
    Host             string
    Path             string
    ServiceName      string
    CodecClientType  string
    ExpectedStatuses []*Int64RangeSpec
    Span             diag.Span
    Passthrough
}

type Int64RangeSpec struct {
    Start int64
    End   int64
    Span  diag.Span
    Passthrough
}

type TcpHealthCheckSpec struct {
    Send    *HealthCheckPayloadSpec
    Receive []*HealthCheckPayloadSpec
    Span    diag.Span
    Passthrough
}

type HealthCheckPayloadSpec struct {
    Text   string
    Binary []byte
    Span   diag.Span
    Passthrough
}

type GrpcHealthCheckSpec struct {
    ServiceName string
    Authority   string
    Span        diag.Span
    Passthrough
}

type EdsSpec struct {
    ServiceName string
    EDSConfig   *TypedMessage
    Span        diag.Span
    Passthrough
}

type Http2OptionsSpec struct {
    MaxConcurrentStreams        *uint32
    InitialStreamWindowSize     *uint32 // Byte-size field
    InitialConnectionWindowSize *uint32 // Byte-size field
    Span                        diag.Span
    Passthrough
}

// --- EDS (ClusterLoadAssignment, Locality, Endpoint) ---

type EndpointsSpec struct {
    ClusterName string
    Localities  []*LocalityEndpointsSpec
    Policy      *TypedMessage
    Span        diag.Span
    Passthrough
}

type LocalityEndpointsSpec struct {
    Region              string
    Zone                string
    SubZone             string
    Endpoints           []*EndpointSpec
    Priority            uint32
    LoadBalancingWeight *uint32
    Span                diag.Span
    Passthrough
}

type EndpointSpec struct {
    Address      *AddressSpec
    HealthStatus string
    Weight       *uint32 // wrapperspb.UInt32Value
    Hostname     string
    Metadata     *ObjectValue
    Span         diag.Span
    Passthrough
}

// --- SDS (Secret) ---

type SecretKind uint8

const (
    SecretUnset SecretKind = iota
    SecretTlsCertificate
    SecretValidationContext
    SecretSessionTicketKeys
    SecretGenericSecret
)

type SecretSpec struct {
    Name              string
    Kind              SecretKind
    TlsCertificate    *TlsCertificateSpec
    ValidationContext *ValidationContextSpec
    SessionTicketKeys []*DataSource
    GenericSecret     *DataSource
    Span              diag.Span
    Passthrough
}

// Structural IR invariant verifier (non-semantic structural checks).
func VerifyIR(doc *IRDocument) []diag.Diagnostic
```

### 3.4 Component 2 Diagnostic Code Catalog (`E2xxx` / `W2xxx` / `I2xxx`)

| Code | Severity | Component Package | Trigger Condition & Actionable Hint |
|---|---|---|---|
| `E2001` | Error | `internal/schema` | Failed to read or unmarshal `--descriptor-set` binary `FileDescriptorSet` file. |
| `E2002` | Error | `internal/schema` | Descriptor conflict: loaded `.proto` file collides incompatibly with bundled Envoy v3 or previously loaded descriptor set. |
| `E2003` | Error | `internal/schema` | Missing transitive `.proto` import dependency inside `--descriptor-set` (hint: re-run `protoc --include_imports`). |
| `E2004` | Error | `internal/schema` | Cyclic import dependency graph detected inside `FileDescriptorSet`. |
| `E2005` | Error | `internal/schema` | Malformed `type_url` or protobuf full name passed to type resolution. |
| `E2010` | Error | `internal/schema` | Invalid YAML syntax, cyclic YAML anchor/alias, or YAML alias expansion budget exceeded in `DecodeWire`. |
| `E2011` | Error | `internal/schema` | Invalid or duplicate YAML mapping key (non-scalar, null, bool, float, or duplicate normalized key) in `DecodeWire`. |
| `E2012` | Error | `internal/schema` | Invalid `WireFormat` for operation (e.g., passing `FormatAuto` or `FormatConfigDump` to `EncodeWire`, or unrecognized format string). |
| `E2013` | Error | `internal/schema` | Unable to auto-detect Envoy xDS `WireFormat` from input payload (hint: pass explicit `--from <format>`). |
| `E2014` | Error | `internal/schema` | `protojson.Unmarshal` failed on a registered Envoy message (unknown field, type mismatch, or 64-bit integer overflow). |
| `E2015` | Error | `internal/schema` | Cannot JSON/YAML-encode unregistered binary `google.protobuf.Any` (`any_raw`) without a loaded descriptor set (surfaced as `E3012` in compiler). |
| `E2016` | Error | `internal/schema` | `UnregisteredAnyOverlay` mismatch in `EncodeWire`: `ProtoPath` does not point to a matching placeholder `Any{TypeUrl, Value: nil}`. |
| `E2017` | Error | `internal/schema` | Malformed `/config_dump` envelope (missing/invalid `configs` array or corrupt `ConfigDump` entry). |
| `E2020` | Error | `internal/ir` | Invalid `DurationValue` literal or out-of-range protobuf duration (`Seconds`/`Nanos` sign mismatch or exceeds `±315,576,000,000s`). |
| `E2021` | Error | `internal/schema` | Invalid `ByteSize` literal or uint64 overflow in `ParseByteSizeLiteral`. |
| `E2022` | Error | `internal/ir` | Structural `IRDocument` invariant violation in `VerifyIR` (e.g., `ResourceNode.Kind` does not match concrete `Spec` pointer type, or `RawExtension.Encoding` mismatches populated field). |
| `W2001` | Warning | `internal/schema` | Input YAML contained non-canonical `camelCase` proto field names (accepted on decode; re-emitted in canonical `snake_case`). |
| `W2002` | Warning | `internal/schema` | Input YAML contained an unquoted timestamp scalar coerced to raw string to preserve protobuf string fidelity. |
| `W2003` | Warning | `internal/schema` | Unregistered `@type` encountered in `DecodeWire`; preserved losslessly via `UnregisteredAnyOverlay` (Tier-3 `any`). |
| `W2004` | Warning | `internal/schema` | Duplicate static resource (named, unnamed content-hash, or `seenInlineStatic` route/endpoint) in `/config_dump` skipped because `BootstrapConfigDump.bootstrap.static_resources` is authoritative. |
| `I2001` | Info | `internal/schema` | Identical `.proto` file in `--descriptor-set` already bundled; skipped idempotently. |
| `I2002` | Info | `internal/schema` | Non-active warming, draining, or error-state dynamic resource skipped during `/config_dump` projection. |

---

## 4. Bidirectional Translation Walkthrough (Canonical Example)

This section traces the canonical `gateway.ell` example (`SPEC.md` §5.1) through Component 2 in **both directions**: how it is represented as an `ir.IRDocument`, how `SchemaRegistry` classifies every type and field, and how `EncodeWire` / `DecodeWire` handle the nested unregistered `AuditConfig` `Any`.

### 4.1 `SchemaRegistry` Classification of `gateway.ell` Types & Fields

| Construct in `gateway.ell` | Normalized Type URL / Field | `SchemaRegistry` Result |
|---|---|---|
| `bootstrap { ... }` | `type.googleapis.com/envoy.config.bootstrap.v3.Bootstrap` | `Tier1Sugared` |
| `listener "https_ingress"` | `type.googleapis.com/envoy.config.listener.v3.Listener` | `Tier1Sugared` |
| `listener_filter "tls_inspector" {}` | `type.googleapis.com/envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector` | `Tier1Sugared`; `CanonicalFilterName` = `"envoy.filters.listener.tls_inspector"` |
| `tls { ... }` (in `filter_chain`) | `type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext` | `Tier1Sugared`; `CanonicalFilterName` = `"envoy.transport_sockets.tls"` |
| `http_connection_manager { ... }` | `type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager` | `Tier1Sugared`; `CanonicalFilterName` = `"envoy.filters.network.http_connection_manager"` |
| `access_log "file" { path = "/dev/stdout" }` | `type.googleapis.com/envoy.extensions.access_loggers.file.v3.FileAccessLog` | `Tier1Sugared`; `CanonicalFilterName` = `"envoy.access_loggers.file"` |
| `typed "envoy.extensions.filters.http.buffer.v3.Buffer"` | `type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer` | `Tier2SchemaDriven`; `max_request_bytes` → `IsByteSizeField(fd) == true` (`1048576` ↔ `1MiB`) |
| `any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"` | `type.googleapis.com/acme.filters.http.audit.v1.AuditConfig` | `Tier3Opaque` (absent from registry unless user passes `--descriptor-set`) |
| `router {}` | `type.googleapis.com/envoy.extensions.filters.http.router.v3.Router` | `Tier1Sugared`; `CanonicalFilterName` = `"envoy.filters.http.router"` |
| `cluster "backend_api"` | `type.googleapis.com/envoy.config.cluster.v3.Cluster` | `Tier1Sugared`; `per_connection_buffer_limit_bytes` → `IsByteSizeField(fd) == true` (`65536` ↔ `64KiB`) |
| `tls { sni = "backend.internal" ... }` (in `cluster`) | `type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext` | `Tier1Sugared`; `CanonicalFilterName` = `"envoy.transport_sockets.tls"` |
| `raw { dns_lookup_family = "V4_ONLY" }` | Field `dns_lookup_family` on `envoy.config.cluster.v3.Cluster` | Resolved via `Cluster` descriptor (`Cluster_DnsLookupFamily` enum); stored in `ClusterSpec.Passthrough.RawFields` |

### 4.2 Concrete `ir.IRDocument` Representation of `gateway.ell`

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
                    {ShortName: "tls_inspector", HasEmptyConfig: true}, // => TlsInspector{} present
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
                            UseRemoteAddress:  ptr(false), // Non-nil *bool => wrapperspb.BoolValue{Value: false}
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
                                                    // APPEND_IF_EXISTS_OR_ADD is enum value 0 (omitted in JSON/YAML under EmitUnpopulated: false and lifted cleanly into add {})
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
                                { // Tier-2 schema-driven filter
                                    FilterName: "envoy.filters.http.buffer",
                                    Typed: &ir.TypedMessage{
                                        TypeURL: "type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer",
                                        Fields: []ir.FieldEntry{
                                            {Name: "max_request_bytes", Value: &ir.ByteSizeValue{Bytes: 1048576, Raw: "1MiB"}},
                                        },
                                    },
                                },
                                { // Tier-3 unregistered Any filter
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
                                { // Tier-1 sugared filter (empty submessage preserved)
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
                LbPolicy:                 "LEAST_REQUEST", // Non-zero enum value 1 (preserved under EmitUnpopulated: false, unlike zero-default ROUND_ROBIN)
                PerConnectionBufferLimit: ptr(uint32(65536)), // 64KiB
                CircuitBreakers: &ir.CircuitBreakersSpec{
                    Thresholds: []*ir.CircuitBreakerThresholdSpec{
                        {Priority: "DEFAULT", MaxConnections: ptr(uint32(0))}, // Explicit wrapper zero!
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

### 4.3 `EncodeWire` & `DecodeWire` Trace for `AuditConfig` (`UnregisteredAnyOverlay`)

#### Forward Direction (`EncodeWire`: `XDSMessage` → Bootstrap YAML)
1. Component 3 builds `*schema.XDSMessage` where:
   - `Message` is a valid `*bootstrapv3.Bootstrap`. Inside `static_resources.listeners[0].filter_chains[0].filters[0].typed_config` (a packed `HttpConnectionManager` `Any`), `http_filters[1]` is `&hcmv3.HttpFilter{Name: "acme.filters.http.audit", ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: &anypb.Any{TypeUrl: "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig", Value: nil}}}`.
   - `UnregisteredAnys` contains one entry:
     ```go
     schema.UnregisteredAnyOverlay{
         ProtoPath: "static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config",
         TypeURL:   "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig",
         RawJSON:   json.RawMessage(`{"mode":"STRICT","sample_rate":100}`),
     }
     ```
2. `EncodeWire` clones `Bootstrap`, walks `ProtoPath`, unpacks intermediate `filters[0].typed_config` (`HttpConnectionManager`), swaps `http_filters[1].typed_config` to `&anypb.Any{TypeUrl: "type.googleapis.com/google.protobuf.Empty"}`, and re-packs `HttpConnectionManager`.
3. `protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false, Resolver: reg.Resolver()}` serializes the entire `Bootstrap` cleanly — emitting `snake_case` field names (`use_remote_address: false`, `max_connections: 0`, `per_connection_buffer_limit_bytes: 65536`, `max_request_bytes: 1048576`, `dns_lookup_family: "V4_ONLY"`).
4. The post-`protojson` splice pass walks the ordered JSON AST to `static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config`, replaces `{"@type": "type.googleapis.com/google.protobuf.Empty"}` with:
   ```yaml
   typed_config:
     "@type": type.googleapis.com/acme.filters.http.audit.v1.AuditConfig
     mode: STRICT
     sample_rate: 100
   ```
5. `yaml.v3` emits canonical 2-space-indented Envoy Bootstrap YAML.

#### Reverse Direction (`DecodeWire`: Bootstrap YAML → `XDSMessage`)
1. `DecodeWire` parses the Bootstrap YAML into the ordered `jNode` AST (preserving `65536`, `1048576`, `0`, `false`, and `100` with exact numeric fidelity).
2. The pre-`protojson` AST walker descends into `static_resources.listeners[0].filter_chains[0].filters[0].typed_config`:
   - Sees `"@type": "type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager"` → registered (`Tier1Sugared`) → recurses into its children.
   - At `http_filters[0].typed_config` (`...Buffer`) → registered (`Tier2SchemaDriven`) → leaves untouched for `protojson`.
   - At `http_filters[1].typed_config` (`...AuditConfig`) → NOT registered (`Tier3Opaque`) → extracts `UnregisteredAnyOverlay{ProtoPath: "...http_filters[1].typed_config", TypeURL: "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig", RawJSON: {"mode":"STRICT","sample_rate":100}}`, emits `W2003`, and temporarily substitutes `{"@type": "type.googleapis.com/google.protobuf.Empty"}`.
   - At `http_filters[2].typed_config` (`...Router`) → registered (`Tier1Sugared`) → leaves untouched.
3. `protojson.Unmarshal` cleanly unmarshals the entire `Bootstrap` (including packed `HttpConnectionManager` and `Buffer`).
4. Post-unmarshal swap unpacks `filters[0].typed_config`, replaces `http_filters[1].typed_config` with `&anypb.Any{TypeUrl: "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig", Value: nil}`, and re-packs `HttpConnectionManager`.
5. Returns `[]*schema.XDSMessage` identical to the compiled envelope, ready for Component 4 to lift back into `gateway.ell` byte-for-byte identically!

---

## 5. Round-Trip Fidelity, Edge Cases & Failure Modes

### 5.1 Enforcement of ADR-005 Invariants

| ADR-005 Invariant | Component 2 Mechanism |
|---|---|
| **Invariant 1: Lossless Round-Trip** ($C(D(x)) \equiv_{\text{xDS}} x$) | (1) `Passthrough` embedded in every IR node guarantees zero silent field drops for unmodeled fields (`RawFields`) and wire-level unknown fields (`UnknownFields`). (2) `UnregisteredAnyOverlay` preserves unregistered JSON `Any` payloads without corrupting `anypb.Any.Value` or rewriting to `TypedStruct`. (3) `RawExtension{Encoding: EncodingWireBytes}` preserves unregistered binary `Any` bytes. (4) Ordered slices (`Filters`, `Routes`, `Options`, `Entries`, `RawFields`, `UnknownFields`) preserve exact list and wire order. |
| **Invariant 2: Canonical Idempotence** ($D(C(D(x))) =_{\text{text}} D(x)$) | (1) `DurationValue.FormatCanonical()` defines a unique total normal form for every `(Seconds, Nanos)` pair. (2) `IsByteSizeField(fd)` + `FormatByteSizeCanonical(v)` is deterministic and only emits `KiB`/`MiB`/`GiB` for exact positive multiples of 1024 on validated byte-size fields. (3) `EncodeWire` locks `UseProtoNames: true`, `EmitUnpopulated: false`, deterministic JSON key sorting in `UnregisteredAnyOverlay.RawJSON`, and canonical YAML serialization. |
| **Invariant 3: Determinism** | (1) `internal/ir` uses ordered slices instead of Go `map`s on every IR struct so iteration order never depends on Go's randomized map seed. (2) `XDSMessage.UnregisteredAnys` is always sorted lexicographically by `ProtoPath`. (3) `ListTypes` returns sorted `[]TypeInfo` by `FullName`. (4) `diag.Sort` produces deterministic diagnostic ordering. |
| **Invariant 4: Presence, Wrappers, Empty Submessages & Non-Default Names** | (1) All proto3 wrapper fields use Go pointers (`*bool`, `*uint32`, `*int32`, `*uint64`, `*float64`, `*string`) so `ptr(false)` / `ptr(0)` are distinct from `nil`. (2) Submessages use pointers (`*EmptySpec`, `HasEmptyConfig bool`) so empty present messages (`router {}`, `tls_inspector {}`, `http {}`) survive round-trip. (3) `oneof` fields pair a kind discriminator with the branch value so active zero-valued branches (e.g., `prefix = ""`) are preserved. (4) Explicit `FilterName` / `SocketName` attributes preserve non-canonical names (e.g., `"envoy.http_connection_manager"`). |

### 5.2 Edge Cases & Failure Modes

1. **Proto3 Wrapper Zeros vs. Omitted vs. Non-Optional Scalars**:
   - `UseRemoteAddress: ptr(false)` compiles to `&wrapperspb.BoolValue{Value: false}`; `UseRemoteAddress: nil` leaves the field `nil`.
   - `MaxConnections: ptr(uint32(0))` compiles to `&wrapperspb.UInt32Value{Value: 0}`; `nil` leaves it unset.
   - Plain non-optional proto3 scalars (`fd.HasPresence() == false`, e.g., `XffNumTrustedHops: 0`) have no wire presence and are omitted on decompile unless part of an active `oneof` or `proto3 optional` (`fd.HasOptionalKeyword() == true`).
2. **Active Empty `oneof` Branches**:
   - In Envoy, setting `RouteMatch{PathSpecifier: &RouteMatch_Prefix{Prefix: ""}}` or `DirectResponseAction{Body: &DataSource{Specifier: &DataSource_InlineString{InlineString: ""}}}` is semantically distinct from leaving the `oneof` unset. Because `RouteMatchSpec.PathKind == PathMatchPrefix` and `DataSource.Kind == DataSourceInlineString` are explicit enums separate from `PathValue == ""`, empty active `oneof` branches round-trip cleanly.
3. **Open Proto3 Enums (`enum(n)`)**:
   - Proto3 enums are open: a binary xDS payload (or forward-compatible Envoy version) may contain an integer enum value like `99` that has no symbolic name in the bundled descriptor. `ir.EnumValue{Number: 99, IsExplicitNumber: true}` represents `enum(99)` losslessly. On `EncodeWire` to JSON/YAML, `protojson` natively marshals unknown enum numbers as JSON integers (`99`), and `DecodeWire` unmarshals integer enum tokens back to `protoreflect.EnumNumber(99)`.
4. **Duration Overflow & Sub-Second / Negative Edge Cases**:
   - `DurationValue{Seconds: 315576000000, Nanos: 0}` (10,000 years, maximum valid protobuf duration) formats as `87660000h` without overflowing `int64` nanoseconds (`time.Duration` would overflow at ~292 years).
   - Negative durations like `-500ms` (`Seconds: 0, Nanos: -500_000_000`) and `-1.5s` (`Seconds: -1, Nanos: -500_000_000`) validate same-sign invariants (`E2020` on mixed signs like `Seconds: 1, Nanos: -1`).
   - Compound durations accepted on compile (`1m30s` → `Seconds: 90`) canonically format as `90s` (`90 % 60 != 0`) so `D(C(1m30s))` = `90s` and `D(C(90s))` = `90s`.
5. **Byte-Size Exactness & `_kb` Exclusion**:
   - `64KiB` (`65536`) on `per_connection_buffer_limit_bytes` → `IsByteSizeField == true`, `65536 % 1024 == 0` → `64KiB`.
   - `65535` on `per_connection_buffer_limit_bytes` → `65535 % 1024 != 0` → plain integer `65535`.
   - `0` on `per_connection_buffer_limit_bytes` → `0` (not `0KiB`).
   - `64` on `max_request_headers_kb` → `IsByteSizeField == false` (`_kb` exclusion) → plain integer `64`.
6. **`raw {}` Conflict Detection & Submessage Merge Support**:
   - Every Tier-1 struct records its populated Tier-1 fields alongside `Passthrough.RawFields`. Component 3 checks every `RawFields` entry against both the message's `protoreflect.MessageDescriptor` (detecting unknown names → `E3009`) and the fields/oneof groups already populated by Tier-1 sugar: colliding leaf fields, repeated fields, map keys, or `oneof` branches produce `E3008`, whereas message-typed child fields already partially populated by Tier-1 (e.g., `common_tls_context`, `endpoint`, `header`) perform recursive non-overlapping submessage merge (still raising `E3008` on any inner leaf/repeated/map-key/`oneof` collision). `Passthrough` preserves `Span` on every `FieldEntry` so `E3008`/`E3009` point to the exact offending line in `raw {}`.
7. **Wire Framing of `ir.UnknownField.Data`**:
   - `UnknownField.Data` ALWAYS holds the exact raw wire-value slice returned by `protowire.ConsumeFieldValue` immediately after `protowire.ConsumeTag` (so for `wire_type == 2`, `Data` includes its leading varint length prefix; for `wire_type == 3`, `Data` includes the group payload and closing `EndGroup` tag). Both Component 3 (emitting via `protowire.AppendTag` + `Data`) and Component 4 (extracting via `protowire.ConsumeTag` + `protowire.ConsumeFieldValue`) agree bit-for-bit with zero double-framing bugs.
8. **`any_raw` JSON Serialization Constraint**:
   - `RawExtension{Encoding: EncodingWireBytes, RawBytes: ...}` populates `&anypb.Any{TypeUrl: url, Value: rawBytes}` directly with NO `UnregisteredAnyOverlay`.
   - When targeting binary/envelope APIs (`CompileResult.Envelopes`, `equiv.CompareEnvelopes`), round-trip is 100% lossless.
   - When `EncodeWire` targets JSON/YAML without a loaded descriptor for `TypeURL`, `EncodeWire` fails cleanly with `E2015` (mapped by Component 3 to `E3012`) rather than silently dropping or base64-corrupting the payload. If the user supplies `--descriptor-set`, `reg.FindMessageByURL(url)` succeeds and `protojson` decodes and emits the structured JSON/YAML automatically!
9. **`yaml.v3` 64-bit Integer, Float, & String Quoting Edge Cases**:
   - `int64` / `uint64` values beyond `2^53` (IEEE 754 `float64` exactness limit, e.g., `9007199254740993` or `18446744073709551615`): preserved verbatim as base-10 digits in `jNumber{raw}` and quoted as strings if `protojson` emits 64-bit integers as JSON strings (`protojson` canonical spec encodes `int64`/`uint64` as JSON strings; our `EncodeWire` YAML emitter writes them cleanly without `float64` loss, and `DecodeWire` accepts both quoted and unquoted base-10 64-bit integers).
   - Special YAML strings (`"true"`, `"false"`, `"null"`, `"yes"`, `"no"`, `"on"`, `"off"`, `"0123"`, `"1.0"`): `EncodeWire` explicitly double-quotes these in YAML output so YAML 1.1 and YAML 1.2 parsers (including Envoy's own YAML parser) never misinterpret them as booleans, nulls, or octal numbers.
10. **Descriptor Versioning & Conflict Rules**:
   - Loading two `--descriptor-set` files that both embed `google/protobuf/wrappers.proto` succeeds idempotently (`I2001`).
   - Loading a `--descriptor-set` that redefines an existing Envoy message with incompatible field numbers or wire types fails fast with `E2002` rather than silently shadowing bundled descriptors.
   - `SchemaRegistry` never mutates `protoregistry.GlobalFiles` / `GlobalTypes`, making it safe to instantiate multiple registries concurrently with different `--descriptor-set` combinations.

---

## 6. Cross-Component Dependencies & Boundary Guarantees

### 6.1 Consumes From

Component 2 sits at the bottom of the dependency DAG and **consumes zero internal ELL packages**:

| Dependency | Type | Usage in Component 2 |
|---|---|---|
| Go 1.23+ Standard Library | External | `encoding/json`, `encoding/base64`, `strconv`, `sort`, `sync`, `strings`, `bytes` |
| `github.com/envoyproxy/go-control-plane` | External | Bundled Envoy xDS v3 protobuf descriptors & generated message types (`Bootstrap`, LDS, RDS, CDS, EDS, SDS, Admin `ConfigDump`, filters) |
| `github.com/cncf/xds/go` | External | Bundled `xds.type.v3.TypedStruct` and `udpa.type.v1.TypedStruct` descriptors |
| `google.golang.org/protobuf` | External | `protoreflect`, `protoregistry`, `protodesc`, `dynamicpb`, `protojson`, `proto`, well-known types (`anypb`, `wrapperspb`, `durationpb`, `structpb`, `emptypb`) |
| `gopkg.in/yaml.v3` | External | Lossless `*yaml.Node` AST parsing and deterministic YAML emission with line/column locations |

### 6.2 Provides To

| Sibling Proposal | Consumed Packages & Symbols | Boundary Guarantee Provided by Component 2 |
|---|---|---|
| Component 1: [`01-syntax-parser-formatter.md`](01-syntax-parser-formatter.md) | `internal/diag`: `Pos`, `Span`, `Severity`, `Diagnostic`, `HasErrors`, `Sort` | Zero-dependency diagnostic primitives; exclusive `E1xxx`/`W1xxx`/`I1xxx` code namespace reserved for Component 1. |
| Component 3: [`03-forward-compiler.md`](03-forward-compiler.md) | `internal/diag`, `internal/ir` (all `*Spec`, `IRDocument`, `ResourceKind`, `ResourceNode`, `FieldEntry`, `Passthrough`, `Value`, `TypedMessage`, `RawExtension`, `UnknownField`, `VerifyIR`, `ParseDurationLiteral`), `internal/schema` (`SchemaRegistry`, `WireFormat`, `XDSMessage`, `UnregisteredAnyOverlay`, `EncodeWire`, `Resolver`, `ExtensionResolver`, `FindMessageByURL`, `FindMessageByName`, `IsByteSizeField`, `CanonicalFilterName`, `TypeURLForShortName`, `NormalizeTypeURL`, `ParseByteSizeLiteral`) | Every IR node embeds `Passthrough` and preserves exact wrapper/empty-submessage/oneof presence; `EncodeWire` handles pre-/post-`protojson` `UnregisteredAnyOverlay` splicing, `FormatResource*` root `"@type"` injection, `UseProtoNames: true`, and `E2015` guard for unregistered `any_raw`; `SchemaRegistry` is safe for concurrent read access. |
| Component 4: [`04-reverse-decompiler.md`](04-reverse-decompiler.md) | `internal/diag`, `internal/ir` (all constructors & `DurationValue.FormatCanonical`), `internal/schema` (`DecodeWire`, `DecodeOptions`, `DefaultDecodeOptions`, `ExtractConfigDumpEnvelopes`, `WireFormat`, `XDSMessage`, `UnregisteredAnyOverlay`, `SchemaRegistry`, `Resolver`, `ClassifyType`, `IsByteSizeField`, `FormatByteSizeCanonical`, `CanonicalFilterName`, `NormalizeTypeURL`, `FindMessageByURL`) | `DecodeWire` and `ExtractConfigDumpEnvelopes` are the sole wire-level `/config_dump` extractors delivering canonical normalized projections with rebased `UnregisteredAnyOverlay` paths, descriptor-guided `Struct`-safe extraction, exact 64-bit numeric fidelity, and detected `WireFormat`; `ClassifyType` guarantees `TypedStruct` is `Tier2SchemaDriven`, never `Tier3Opaque`. |
| Component 5: [`05-cli-tooling-ux.md`](05-cli-tooling-ux.md) | `internal/diag` (`Diagnostic`, `Severity`, `Span`, `ProtoPath`, `Sort`), `internal/schema` (`SchemaRegistry`, `NewRegistry`, `RegistryOptions`, `SupportTier`, `WireFormat`, `ParseWireFormat`, `DecodeOptions`, `DefaultDecodeOptions`, `XDSMessage`, `DecodeWire`, `EncodeWire`, `FindMessageByURL`, `CanonicalFilterName`, `TypeURLForShortName`, `IsByteSizeField`, `ListTypes`, `DescribeType`, `TypeInfo`) | `ListTypes`, `DescribeType`, `SupportTier`, `CanonicalFilterName`, `TypeURLForShortName`, and `IsByteSizeField` directly power `ell schema list` and `ell schema describe`; `DecodeWire` + `DefaultDecodeOptions` + `XDSMessage` power `ell diff` and `ell inspect`; `Diagnostic` fields supply all metadata needed for text, JSON, and SARIF output. |
| Component 6: [`06-verification-conformance.md`](06-verification-conformance.md) | `internal/diag`, `internal/schema` (`SchemaRegistry`, `Resolver`, `ExtensionResolver`, `WireFormat`, `XDSMessage`, `UnregisteredAnyOverlay`, `DecodeWire`, `EncodeWire`, `DecodeOptions`, `DefaultDecodeOptions`, `FindMessageByURL`, `NormalizeTypeURL`) | Provides lossless `XDSMessage` carrier, descriptor resolvers, and normalized `/config_dump` projection so `internal/equiv` can recursively unpack registered `Any`s and compare `UnregisteredAnys` structurally without depending on `internal/compiler` or `internal/decompiler`. |

---

## 7. Testing, Performance & Verification Strategy

### 7.1 Unit & Table-Driven Test Matrix

| Test Suite | Package | Key Test Cases & Invariants Verified |
|---|---|---|
| **Diagnostic Tests** | `internal/diag` | `Span.IsZero()`, UTF-8 column boundaries, deterministic `diag.Sort` stability across shuffled inputs, disjoint code format validation. |
| **Registry Init & Lookup** | `internal/schema` | Verify all bundled Envoy v3 Tier-1 types, `xds.type.v3.TypedStruct`, `udpa.type.v1.TypedStruct`, `CanonicalFilterName` ↔ `TypeURLForShortName` round-trip symmetry, `NormalizeTypeURL` with/without prefixes, and `ListTypes` deterministic sorting. |
| **Dynamic Descriptor Overlay** | `internal/schema` | Load synthetic `FileDescriptorSet` (including `acme.filters.http.audit.v1.AuditConfig` with nested messages, enums, maps, and imports); verify out-of-order topological sorting, idempotent re-load of `google/protobuf/*.proto` (`I2001`), conflict rejection (`E2002`), missing import (`E2003`), cycle detection (`E2004`), and concurrent registry isolation (`-race`). |
| **Byte-Size & Duration Unit Tests** | `internal/schema`, `internal/ir` | `IsByteSizeField` positive (`_bytes`, `_byte_size`, curated HTTP/2 window fields) and negative (`_kb`, string fields, repeated fields); `FormatByteSizeCanonical` edge values (`0`, `1023`, `1024`, `65536`, `1048576`, `1073741824`, `10000000`, `math.MaxUint64`); `DurationValue` full-range overflow-free formatting (`±315,576,000,000s`, `-500ms`, `1.5s`, `0s`, mixed-sign rejection `E2020`). |
| **Wire Codec Round-Trip Tests** | `internal/schema` | `EncodeWire` ↔ `DecodeWire` across all 6 output formats + `FormatAuto` + `FormatConfigDump`: (1) nested unregistered `Any` inside registered `HttpConnectionManager` (`gateway.ell`), (2) multiple sibling unregistered `Any`s inside the same parent `Any`, (3) registered `TypedStruct` and `google.protobuf.Struct` containing a literal user key named `"@type"` (verifying descriptor-guided walk never misclassifies Struct keys), (4) `camelCase` input normalization to canonical `snake_case` `ProtoPath` (`W2001`), (5) `FormatResourceYAML`/`FormatResourceJSON` root `"@type"` injection & strip round-trip under `DiscardUnknown: false`, (6) `int64`/`uint64` > `2^53` (`math.MaxInt64`, `math.MaxUint64`), (7) YAML anchors/aliases & cyclic alias rejection (`E2010`), (8) non-string YAML map keys (`E2011`), (9) YAML 1.1 ambiguous strings (`"on"`, `"yes"`, `"0123"`), (10) `/config_dump` normalized projection, unnamed static content-hash dedup, `seenInlineStatic` dedup (`W2004`), and warming/draining skip (`I2002`), (11) `any_raw` JSON rejection (`E2015`), (12) `EncodeWire` non-mutation assertion on caller's `XDSMessage`. |
| **IR Invariant Tests** | `internal/ir` | Reflection test asserting **every** exported `*Spec` struct in `internal/ir` embeds `Passthrough` and contains `Span diag.Span`; `VerifyIR` negative tests (`E2022`); wrapper `nil` vs zero distinction tests; `UnknownField.Data` `protowire.ConsumeFieldValue` framing tests for varint, fixed32/64, length-prefixed (`wire_type == 2`), and groups (`wire_type == 3`). |

### 7.2 Fuzz Targets

- `FuzzDecodeWire`: Fuzzes `DecodeWire(input, FormatAuto, reg, opts)` with arbitrary YAML/JSON bytes to assert zero panics, bounded memory/time (YAML alias bomb protection), and that every successfully decoded `[]*XDSMessage` cleanly re-encodes via `EncodeWire` without panic or corruption.
- `FuzzDurationRoundTrip`: Fuzzes `(seconds, nanos)` across the entire protobuf `Duration` range (`[-315576000000, +315576000000]`) asserting `ParseDurationLiteral(d.FormatCanonical()) == d` (exact bijective idempotence).
- `FuzzByteSizeParse`: Fuzzes byte-size literal strings asserting zero panics and overflow safety (`E2021` on overflow).

### 7.3 Performance & Memory Targets

| Operation | Target Budget (p95, single core) | Measurement Method |
|---|---|---|
| `NewRegistry(RegistryOptions{})` (cold startup, bundled Envoy v3) | **≤ 15 ms**, **≤ 12 MB** heap allocs | `BenchmarkNewRegistry` (lazy index build or pre-indexed init; cached base descriptors shared across instances) |
| `LoadDescriptorSet` (50-message custom `.pb`) | **≤ 2 ms** | `BenchmarkLoadDescriptorSet` |
| `FindMessageByURL` / `ClassifyType` / `IsByteSizeField` | **≤ 150 ns/op**, **0 allocs/op** | `BenchmarkRegistryLookups` |
| `DecodeWire` + `EncodeWire` on `gateway.ell` Bootstrap YAML (~2.5 KB) | **≤ 1.5 ms** end-to-end | `BenchmarkWireCodecGateway` |
| `DecodeWire` on large Envoy `/config_dump` (10 MB JSON, ~500 resources) | **≤ 250 ms**, **≤ 4× input peak RSS** | `BenchmarkDecodeLargeConfigDump` |

---

## 8. Open Risks & Future Extensions

### 8.1 Known Technical Risks & Mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| **Envoy v3 minor version drift & deprecated fields** | Newer Envoy releases add fields or deprecate legacy fields (e.g., `HeaderValueOption.append` vs `append_action`, `Cluster.hosts` vs `load_assignment`). | (1) Pin `go-control-plane` to a documented Envoy v3 release in `ell version`, with automated upgrade tests in Component 6. (2) Deprecated fields remain in bundled descriptors so `raw {}` and `Tier-2` preserve them losslessly. (3) Users running newer Envoy builds can pass Envoy's generated `FileDescriptorSet` via `--descriptor-set` to resolve newly added fields immediately without upgrading `ell`. |
| **Deeply nested `Any`-inside-`Any` in custom filters** | Custom extensions may nest unregistered `Any`s two or more levels deep inside registered `Any`s (e.g., `Listener` → `HCM` → `TypedFilterConfig` → custom `Any`). | The recursive unpack/re-pack path walker in `DecodeWire`/`EncodeWire` handles arbitrary nesting depth of registered `Any`s (capped at depth 32 to prevent pathological recursion). |
| **Protobuf `int64`/`uint64` YAML interoperability** | `protojson` emits 64-bit integers as JSON strings per the Proto3 JSON spec, whereas hand-written Envoy YAML often writes unquoted integers. | `DecodeWire` accepts both quoted and unquoted base-10 64-bit integers via `jNumber`/`jString` without `float64` loss; `EncodeWire` produces Envoy-accepted canonical YAML/JSON representations verified against live `envoy --mode validate` in Component 6. |
| **Global registry bloat / startup latency** | Importing all `go-control-plane` v3 packages registers ~1,000+ protobuf descriptors at Go `init()` time. | Benchmark startup binary size and `init()` time in Phase 1; share the read-only base index across `NewRegistry` calls via `sync.Once` so repeated registry creation costs microseconds. |

### 8.2 Post-v1 Extension Hooks

1. **`protovalidate` / `buf.validate` CEL Descriptors**: `SchemaRegistry.ExtensionResolver()` already exposes custom protobuf field/message options, enabling Component 3 to evaluate `buf.validate` CEL rules on dynamically loaded `--descriptor-set` messages (and on future `go-control-plane` releases migrating from PGV to `protovalidate`) with zero API changes to Component 2.
2. **Schema-Driven LSP / Editor Metadata Export**: `SchemaRegistry.DescribeType` and `ListTypes` can be extended with a `SchemaJSON()` metadata exporter emitting field documentation (from `.proto` `SourceCodeInfo` comments when present in descriptor sets), enum values, default byte-size/duration hints, and Tier-1 block schemas to power an `ell-lsp` language server and IDE autocomplete.
3. **xDS v4 / Future API Version Readiness**: `IRDocument.APIVersion` (currently `"v3"`) and `SchemaRegistry`'s layered descriptor architecture cleanly isolate API-versioned type tables, allowing future side-by-side support for a next-generation Envoy xDS API version without redesigning the IR or wire codec contracts.
4. **Binary Protobuf (`WireFormat`) Support**: Extending `schema.WireFormat` with `FormatProtoBinary` (`proto-bin`) for direct gRPC ADS / file-based binary protobuf snapshots requires only adding binary marshal/unmarshal branches in `DecodeWire`/`EncodeWire` (where `any_raw` and `UnknownFields` already pass through with zero conversion loss).
