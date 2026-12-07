# Component 6 Design Proposal: Equivalence Verification, Conformance & Testing Architecture

> **Component**: Component 6 — Equivalence Verification, Conformance & Testing Architecture  
> **Go Packages**: `github.com/envoy-little-lang/ell/internal/equiv`, `github.com/envoy-little-lang/ell/test/conformance`, `github.com/envoy-little-lang/ell/test/fuzz`  
> **Status**: Refined Design Proposal  
> **Authoritative Spec**: Master Architecture & Design Specification (`SPEC.md`, ADRs 001–005)

---

## 1. Overview, Responsibilities & Non-Goals

Component 6 establishes the mathematical and automated correctness foundation for the Envoy Little Language (`ELL`). Because bidirectional translation (`ELL ↔ Envoy xDS v3`) is only trustworthy if it can be *proven* lossless across thousands of Envoy configurations, Component 6 defines **Protobuf Semantic Equivalence ($\equiv_{\text{xDS}}$)** as an independent, schema-aware verification engine (`internal/equiv`) and pairs it with a multi-tier bidirectional conformance suite (`test/conformance`) and native Go fuzzing / differential testing harness (`test/fuzz`).

### 1.1 Owned Go Packages

| Package | Kind | Core Purpose |
|---|---|---|
| `github.com/envoy-little-lang/ell/internal/equiv` | Production library | Implements Protobuf Semantic Equivalence ($\equiv_{\text{xDS}}$) over `[]*schema.XDSMessage`, `[]proto.Message`, and serialized xDS wire inputs; produces structured, deterministic `EquivalenceReport` values for `ell diff` and test suites. |
| `github.com/envoy-little-lang/ell/test/conformance` | Integration test suite | Automated bidirectional conformance harness verifying all four ADR-005 invariants across a curated multi-tier Envoy xDS corpus, all `schema.WireFormat` variants, `--no-sugar` mode, and an optional containerized `envoy --mode validate` oracle in CI. |
| `github.com/envoy-little-lang/ell/test/fuzz` | Fuzz & property test suite | Native Go fuzz targets (`go test -fuzz`) and structured protobuf mutation/differential tests verifying crash freedom, formatter/decompiler idempotence, round-trip preservation, and equivalence relation axioms. |

### 1.2 Core Responsibilities

1. **Formal Semantic Equivalence Engine (`internal/equiv`)**:
   - Define and implement the equivalence relation $\equiv_{\text{xDS}}$ over lossless `[]*schema.XDSMessage` envelopes without importing `internal/compiler`, `internal/decompiler`, `internal/syntax`, or `internal/ir`.
   - Perform deterministic, recursive structural tree-diffing across all Protobuf v3 constructs: scalars (with presence vs. implicit defaults, `NaN`/`-0.0`, open enums), well-known wrapper types (`nil` vs. explicit zero/false), empty submessage presence, `oneof` active branches, order-sensitive repeated fields (with permutation detection), order-insensitive map fields, recursively unpacked `google.protobuf.Any` extensions, Tier-3 `schema.UnregisteredAnyOverlay` JSON trees, Tier-3 `any_raw` binary payloads, well-known types (`Duration`, `Timestamp`, `Struct`, `FieldMask`), and wire-level unknown fields.
   - Support asymmetric serialized wire comparison (`CompareSerialized`) across any pair of decodable `schema.WireFormat` inputs via `schema.DecodeWire`.
2. **Automated Bidirectional Conformance Verification (`test/conformance`)**:
   - Enforce all four ADR-005 invariants automatically on every PR:
     - **Invariant 1**: $C(D(x)) \equiv_{\text{xDS}} x$ (in both Tier-1 default mode and `--no-sugar` Tier-2 mode).
     - **Invariant 2**: $D(C(D(x))) =_{\text{text}} D(x)$ and $F(F(e)) =_{\text{text}} F(e)$.
     - **Invariant 3**: Determinism across repeated executions under Go's randomized map iteration.
     - **Invariant 4**: Strict preservation of proto3 wrapper zeros/falses, empty submessages, non-canonical Envoy filter/socket names, unknown `Any` / unknown wire fields, and zero comment pollution in compiled xDS.
   - Curate and execute a multi-tier Envoy configuration corpus (synthetic edge cases, official Envoy examples, control-plane snapshots, and `/config_dump` projections).
   - Run an optional containerized, digest-pinned `envoy --mode validate` oracle in CI to cross-check compiled bootstrap outputs against real Envoy.
3. **Continuous Fuzzing & Differential Testing (`test/fuzz`)**:
   - Maintain four first-class native Go fuzz targets (`FuzzSyntaxParseFormat`, `FuzzDecompileCompileRoundTrip`, `FuzzCompileDecompileIdempotence`, `FuzzEquivSymmetryReflexivity`).
   - Run structured protobuf mutation tests verifying that `internal/equiv` has zero false negatives on semantic mutations and zero false positives on wire/map reordering.

### 1.3 Explicit Non-Goals (Delegated to Sibling Components)

- **ELL Parsing, CST Construction, and Formatting**: Owned by Component 1 (`internal/syntax`, see [`01-syntax-parser-formatter.md`](./01-syntax-parser-formatter.md)). `internal/equiv` never parses `.ell` files.
- **Schema Registry, Descriptor Loading, Wire Decoding/Encoding, and IR**: Owned by Component 2 (`internal/schema`, `internal/ir`, `internal/diag`, see [`02-ir-schema-registry.md`](./02-ir-schema-registry.md)). `internal/equiv` consumes `SchemaRegistry` and `DecodeWire` read-only.
- **Forward Compilation & PGV Validation**: Owned by Component 3 (`internal/compiler`, see [`03-forward-compiler.md`](./03-forward-compiler.md)). `internal/equiv` does not compile `.ell` or run `ValidateAll()`.
- **Reverse Decompilation & `/config_dump` Extraction Logic**: Owned by Component 4 (`internal/decompiler`, see [`04-reverse-decompiler.md`](./04-reverse-decompiler.md)) and Component 2 (`schema.DecodeWire`).
- **CLI Invocation (`ell diff`), Human/JSON/SARIF Terminal Rendering, Exit Codes, and Live Envoy Subprocess Transport**: Owned by Component 5 (`cmd/ell`, `internal/cli`, `internal/envoyio`, see [`05-cli-tooling-ux.md`](./05-cli-tooling-ux.md)). `ell diff` handles compiling `.ell` inputs and rendering `EquivalenceReport`; `internal/equiv` only returns structured comparison data.

---

## 2. Architecture & Internal Design

### 2.1 Strict Dependency Isolation & Data Flow

A foundational architectural rule of `ELL` is that **`internal/equiv` MUST be completely independent of the translator it verifies**. If `internal/equiv` shared desugaring or lifting code with `internal/compiler` or `internal/decompiler`, a symmetric bug could hide from both `ell diff` and conformance tests. Accordingly, `internal/equiv` imports **only** `internal/schema`, `internal/diag`, the Go standard library, and `google.golang.org/protobuf`.

```
                  +------------------------------------------------------+
                  |   test/conformance  &  test/fuzz  (Test Packages)    |
                  |  - Corpus Runner (Tier A/B/C)                        |
                  |  - ADR-005 Invariant Checker (I1, I2, I3, I4)        |
                  |  - Native Go Fuzzers + Structured Proto Mutator      |
                  |  - Containerized Envoy Oracle (envoy --mode validate)|
                  +----+-----------+-----------+------------+------------+
                       |           |           |            |
                       v           v           v            v
                internal/syntax  compiler  decompiler  +------------------------+
                                                       |  internal/equiv        |
     internal/cli (ell diff) ------------------------->|  (Zero compiler/       |
                                                       |   decompiler imports!) |
                                                       +-----------+------------+
                                                                   |
     +-------------------------------------------------------------+
     |  internal/equiv Internal Pipeline
     |
     |  CompareSerialized ──▶ schema.DecodeWire ──┐
     |  CompareProtos     ──▶ wrap XDSMessage  ──┼──▶ CompareEnvelopes
     |                                            │
     |  ┌─────────────────────────────────────────▼────────────────────────┐
     |  │ 1. Envelope Sequence Aligner (length, root TypeURL, index paths) │
     |  │ 2. Overlay Indexer (ProtoPath -> schema.UnregisteredAnyOverlay)  │
     |  │ 3. Deterministic Proto Tree-Diff Engine (protoreflect)           │
     |  │    ├── Scalar & Presence Comparator (NaN, -0.0, open enums)      │
     |  │    ├── Wrapper & Empty-Submessage Presence Comparator            │
     |  │    ├── Repeated Field Comparator (order-sensitive + permutation) │
     |  │    ├── Map Field Comparator (sorted-key, order-insensitive)      │
     |  │    ├── WKT Comparators (Duration, Timestamp, Struct, FieldMask)  │
     |  │    ├── Recursive Any Unpacker (SchemaRegistry) + JSON Overlay    │
     |  │    │   AST Comparator (big.Rat exact numbers) + any_raw Bytes    │
     |  │    └── Unknown Wire Field Comparator (protowire per-field-num)   │
     |  │ 4. Report Assembler (canonical path sorting, Summary synthesis)  │
     |  └──────────────────────────────────────────────────────────────────┘
     +-------------------------------------------------------------+
                                   |
                                   v
                   internal/schema + internal/diag + google.golang.org/protobuf
```

### 2.2 Formal Definition of Protobuf Semantic Equivalence ($\equiv_{\text{xDS}}$)

Let $L = [E_0^L, \dots, E_{m-1}^L]$ and $R = [E_0^R, \dots, E_{n-1}^R]$ be two slices of `*schema.XDSMessage`, where each envelope $E = (M, O)$ pairs a `proto.Message` $M$ with a sorted slice of `schema.UnregisteredAnyOverlay` entries $O$ (indexed into a lookup map $\mathcal{O}: \text{ProtoPath} \to \text{UnregisteredAnyOverlay}$).

We define $L \equiv_{\text{xDS}} R$ (under `CompareOptions`) if and only if `CompareEnvelopes(L, R, opts)` emits zero `DiffEntry` records with `Severity == diag.SeverityError`. The relation is defined inductively across ten rules:

#### Rule 1: Envelope Sequence & Root Type Alignment
- Envelopes are compared in exact slice order ($i = 0 \dots \max(m, n)-1$).
- During traversal of envelope $i$, the engine maintains **two distinct path cursors**:
  1. **`displayPath`**: Prefixed with `""` when $m = n = 1$ (clean Envoy bootstrap paths such as `static_resources.clusters[0]...`), or `[i]` when $m > 1$ or $n > 1$ (e.g., multi-resource standalone YAML, xDS snapshots, or `/config_dump` projections). `displayPath` is emitted in `DiffEntry.Path` and `EquivError.Diag.ProtoPath`.
  2. **`relPath`**: Always relative to envelope $i$'s root message with **no `[i]` prefix**, normalized to descriptor `snake_case` field names and canonical map-key syntax (`["escaped_str"]`, `[404]`, `[true]`). `relPath` is used exclusively for `UnregisteredAnyOverlay` lookup against `overlayIndex` (matching `SPEC.md` §4.3, which guarantees `UnregisteredAnyOverlay.ProtoPath` is relative to its own envelope root), preventing false `E6004` mismatches on multi-envelope comparisons.
- Missing envelope on left ($i \ge m$) → `DiffMissingLeft`; missing on right ($i \ge n$) → `DiffMissingRight`.
- Nil vs. non-nil `XDSMessage` or `Message` → `DiffMissingLeft` / `DiffMissingRight`.
- Root protobuf full names (`left.ProtoReflect().Descriptor().FullName()` vs. `right.ProtoReflect().Descriptor().FullName()`) must match identically; otherwise emit `DiffTypeChanged` and stop descending that envelope.
- Before traversing envelope $i$, every `UnregisteredAnyOverlay` in $O$ is indexed by its canonical envelope-relative `ProtoPath`. Any overlay whose `ProtoPath` is never visited during message traversal aborts comparison with a **fatal `*EquivError`** (`Diag.Code == "E6004"`, `Diag.ProtoPath == displayPath`) so corrupt or dangling overlays cannot silently disappear.

#### Rule 2: Message Field Iteration (Deterministic Order)
- Given two non-nil `protoreflect.Message` values of identical `MessageDescriptor`, iterate all declared fields in **ascending protobuf field number order** (`fd.Number()`). Iterating by field number (not map order or reflection iteration order) guarantees deterministic `Differences` ordering independent of Go runtime randomness.
- For fields inside a `oneof` (`fd.ContainingOneof() != nil` and `!fd.ContainingOneof().IsSynthetic()`):
  - Determine `leftWhich := left.WhichOneof(oo)` and `rightWhich := right.WhichOneof(oo)`.
  - If both are `nil`, continue.
  - If one is `nil`, emit `DiffMissingLeft` or `DiffMissingRight` at `<path>.<activeField.Name()>`.
  - If `leftWhich.Number() != rightWhich.Number()`, emit `DiffTypeChanged` at `<path>.<oo.Name()>` with `Left: string(leftWhich.Name())`, `Right: string(rightWhich.Name())`.
  - If both select the same branch, compare that field's values (even if the scalar value is zero, e.g., `inline_string = ""`, because `oneof` fields always have explicit presence).

#### Rule 3: Scalar Comparison (Presence, Floats, Open Enums, Bytes)
- **Proto3 Presence (`fd.HasPresence()`)**:
  - For `proto3 optional` fields (synthetic oneofs) and proto2 optional fields, presence is checked before value: unset vs. set-to-zero emits `DiffMissingLeft` / `DiffMissingRight`.
  - For standard proto3 non-optional scalars (`fd.HasPresence() == false`), an unset field and a field explicitly set to its zero value (`0`, `""`, `false`, enum `0`, empty `[]byte`) are semantically indistinguishable in Protobuf v3 and compare equal.
- **Integers, Booleans, Strings, Bytes**: Exact equality (`int32`, `int64`, `uint32`, `uint64`, `bool`, `string`, `bytes.Equal`).
- **Floating Point (`float32`, `float64`)**:
  - **`NaN` reflexivity rule**: If `math.IsNaN(a) && math.IsNaN(b)`, treat as **equal**. (Standard `proto.Equal` treats `NaN != NaN`, which violates reflexivity $x \equiv x$.)
  - **Signed zero (`-0.0` vs. `+0.0`)**: Compare IEEE 754 bit patterns (`math.Float32bits` / `math.Float64bits`) for non-`NaN` finite/infinite values. Because `-0.0` has bit pattern `0x8000000000000000` (non-zero wire encoding in proto3) whereas `+0.0` is `0x0000000000000000` (omitted on wire), bit-exact comparison preserves wire presence fidelity without sacrificing symmetry or transitivity.
- **Open Enum Values**: Compare by underlying `protoreflect.EnumNumber` (`int32`). Known enum values format with their proto identifier (e.g., `STRICT_DNS`) in `DiffEntry.Left`/`Right`; unknown open enum values format as `enum(99)`. Comparing by integer value ensures unknown enums round-trip faithfully without descriptor lookup errors.

#### Rule 4: Well-Known Wrapper Types (`wrapperspb`)
Applies to all nine protobuf wrapper message types (`google.protobuf.{Bool,Int32,Int64,UInt32,UInt64,Float,Double,String,Bytes}Value`):
- **Default strict mode (`opts.NormalizeEmptyWrapper == false`)**:
  - `nil` vs. populated wrapper (including `&BoolValue{Value: false}`, `&UInt32Value{Value: 0}`, `&StringValue{Value: ""}`) is **strictly non-equivalent** → emits `DiffMissingLeft` (if left is `nil`) or `DiffMissingRight` (if right is `nil`) with `Left: "<unset>"`, `Right: "false"` (or `"0"`).
  - Two populated wrappers compare their inner scalar `value` field via Rule 3; differing values emit `DiffValueChanged`.
- **Normalized mode (`opts.NormalizeEmptyWrapper == true`)**:
  - A populated wrapper whose inner value equals the Go zero value (`false`, `0`, `""`, `len(b) == 0`, `+0.0`) is normalized to `nil` before comparison. Conformance tests **always** run with `NormalizeEmptyWrapper: false`.

#### Rule 5: Empty Submessages & General Message Fields
- Presence is always explicit for message-typed fields in Protobuf v3 (`msg.Has(fd)`):
  - `left.Has(fd) != right.Has(fd)` → emits `DiffMissingLeft` or `DiffMissingRight` at `<path>.<fd.Name()>`, even when the populated submessage has zero populated fields (e.g., `listener_filter "tls_inspector" {}`, `router {}`, `http {}`).
  - When both are present, recurse using the WKT rules (Rule 8–9) or general message traversal (Rule 2).

#### Rule 6: Repeated Fields (Order-Sensitive with Permutation Detection)
Repeated fields in Envoy xDS (e.g., `http_filters`, `routes`, `filter_chains`, `listener_filters`, `domains`) have strict evaluation order semantics.
- Let $A = [a_0, \dots, a_{p-1}]$ and $B = [b_0, \dots, b_{q-1}]$.
- **Fast path**: Compare element-by-element for $i = 0 \dots \min(p, q)-1$. If $p == q$ and all elements are equivalent, return immediately (zero allocations for fingerprinting).
- **Permutation detection** (when $p == q > 1$ and at least one index differs):
  - Compute a deterministic structural canonical hash $H(e)$ for each element $e$ (order-insensitive on maps/overlays, recursive on unpacked `Any`, `NaN`-canonicalized).
  - If the sorted multisets of hashes match AND a verified bipartite matching confirms a bijection $\pi$ such that $\forall i: a_i \equiv_{\text{xDS}} b_{\pi(i)}$ (guarding against hash collisions), emit a single `DiffOrderChanged` entry at `<path>.<fd.Name()>` summarizing the exact permutation (e.g., `Left: "[0:envoy.filters.http.buffer, 1:acme.filters.http.audit, 2:envoy.filters.http.router]"`, `Right: "[0:envoy.filters.http.router, 1:envoy.filters.http.buffer, 2:acme.filters.http.audit]"`).
- **Non-permutation mismatch** (different lengths or modified elements):
  - Emit index-aligned element diffs at `<path>.<fd.Name()>[i]` for $i < \min(p, q)$, followed by `DiffMissingLeft` (for $p \le i < q$) or `DiffMissingRight` (for $q \le i < p$).

#### Rule 7: Map Fields (Order-Insensitive Key-Based Comparison)
- Protobuf maps (`fd.IsMap() == true`) are unordered associative collections; Go's `protoreflect.Map.Range` intentionally randomizes iteration order.
- Map key path segments follow `SPEC.md` §4.3 / Proposal 02 canonical formatting verbatim in both `displayPath` and `relPath`: `["<escaped_str>"]` for string keys (e.g., `typed_per_filter_config["envoy.filters.http.cors"]`), `[404]` for integer keys, and `[true]` / `[false]` for boolean keys.
- When `opts.IgnoreMapKeyOrder == true` (default):
  - Collect the union of keys from left and right maps and sort them canonically (lexicographical UTF-8 for `string`, ascending numeric for integer keys, `false < true` for `bool`).
  - For each key $k$:
    - Present only on right → `DiffMissingLeft` at `<displayPath>.<fd.Name()>[<formattedKey>]`.
    - Present only on left → `DiffMissingRight` at `<displayPath>.<fd.Name()>[<formattedKey>]`.
    - Present on both → recursively compare values at `<displayPath>.<fd.Name()>[<formattedKey>]` (with matching `relPath`).
- If a caller sets `opts.IgnoreMapKeyOrder == false`: append non-fatal warning `W6001` to `EquivalenceReport.Diagnostics` (Go `protoreflect.Map` does not preserve wire insertion order) and fall back to sorted-key comparison rather than producing flaky results.

#### Rule 8: Recursive `google.protobuf.Any` Unpacking & Tier-3 Overlay Comparison
This is the most critical rule for Envoy xDS, where virtually every listener filter, network filter, HTTP filter, access logger, transport socket, and `typed_per_filter_config` entry is wrapped in `google.protobuf.Any`.

Given two populated `google.protobuf.Any` messages at canonical paths `(displayPath, relPath)`:
1. **Type URL Normalization**: Compute `leftURL = reg.NormalizeTypeURL(leftAny.TypeUrl)` and `rightURL = reg.NormalizeTypeURL(rightAny.TypeUrl)`. Identically to Proposals 02 and 03, `NormalizeTypeURL` prepends `type.googleapis.com/` only when no domain prefix is present, while preserving custom non-`type.googleapis.com` domain prefixes (e.g., `type.envoyproxy.io/...`, `example.com/...`) verbatim so distinct domains never falsely collide.
2. **Type Mismatch Check**: If `leftURL != rightURL`, emit `DiffTypeChanged` at `displayPath` (`Left: leftURL`, `Right: rightURL`) and return.
3. **Overlay Lookup (using envelope-relative `relPath`)**: Check whether `leftOverlay, hasLeftOvl := leftOverlays[relPath]` and `rightOverlay, hasRightOvl := rightOverlays[relPath]` exist (marking them visited). Because `relPath` omits any multi-envelope `[i].` prefix, lookups match `schema.UnregisteredAnyOverlay.ProtoPath` identically for single-envelope and multi-envelope inputs.
4. **Dispatch across the four cases**:
   - **Case A — Registered Type** (`mt, ok := opts.Registry.FindMessageByURL(leftURL)` succeeds; covers all built-in Envoy v3 types, `xds.type.v3.TypedStruct`, `udpa.type.v1.TypedStruct`, and any user `--descriptor-set` types):
     - If either side unexpectedly arrived as an `UnregisteredAnyOverlay` (for example, decoded before a `--descriptor-set` was added, or constructed manually), unmarshal its `RawJSON` into `mt.New()` via `protojson.UnmarshalOptions{Resolver: opts.Registry.Resolver()}`.
     - Otherwise unmarshal `Any.Value` bytes into `mt.New()` via `proto.UnmarshalOptions{Resolver: opts.Registry.ExtensionResolver()}`. (Unmarshal failure returns a fatal `*EquivError` with `Diag.Code == "E6005"`.)
     - **Never compare raw `Any.Value` bytes.** Recursively compare the two unpacked `protoreflect.Message` values descending fields as `(displayPath.<field>, relPath.<field>)`, propagating nested overlay lookups under prefix `relPath.`.
   - **Case B — Unregistered JSON Overlay (`hasLeftOvl && hasRightOvl`)**:
     - Parse both `RawJSON` payloads via `encoding/json.NewDecoder` with `dec.UseNumber()` into an internal canonical JSON AST (`jsonObject`, `jsonArray`, `jsonString`, `jsonNumber`, `jsonBool`, `jsonNull`). (Malformed JSON returns a fatal `*EquivError` with `Diag.Code == "E6007"`.)
     - Compare recursively:
       - `jsonObject`: sorted union of keys (order-insensitive); missing keys emit `DiffMissingLeft` / `DiffMissingRight` at `displayPath.<key>` (or `displayPath["<escaped>"]` if key contains `.`/`[`/`"`).
       - `jsonArray`: strictly order-sensitive with Rule 6 permutation detection (`DiffOrderChanged`).
       - `jsonNumber`: parse lexical tokens via `math/big.Rat.SetString` for exact arbitrary-precision comparison (`100` == `100.0` == `1e2`, while preserving full 64-bit integer precision `9007199254740993 != 9007199254740992` without `float64` truncation).
       - Type mismatches (e.g., `"100"` string vs. `100` number, `null` vs. `{}`) emit `DiffTypeChanged`.
   - **Case C — Unregistered Binary `Any` (`!hasLeftOvl && !hasRightOvl`, i.e., `any_raw`)**:
     - Since no protobuf descriptor exists to parse `Any.Value`, compare `bytes.Equal(leftAny.Value, rightAny.Value)`.
     - If unequal, emit `DiffValueChanged` at `displayPath` with deterministic base64 previews (truncated cleanly if >128 bytes, with SHA-256 digest and byte length) and append non-fatal advisory `W6003` to `EquivalenceReport.Diagnostics`.
   - **Case D — Mixed Unregistered Overlay vs. Binary `Any` (`hasLeftOvl != hasRightOvl`)**:
     - One side holds structured JSON (`any`) and the other holds raw protobuf wire bytes (`any_raw`) for an unregistered type URL. Without a descriptor, wire-to-JSON equivalence is undecidable.
     - Rather than aborting the comparison, emit `DiffTypeChanged` at `displayPath` (`Severity: diag.SeverityError`, `Left`/`Right` identifying `"unregistered_json_any"` vs. `"unregistered_binary_any"`) **and** append non-fatal advisory **`W6004`** to `EquivalenceReport.Diagnostics` (hinting to supply `--descriptor-set` to compare both structurally).

#### Rule 9: Well-Known Types (`Duration`, `Timestamp`, `Struct`, `FieldMask`)
- **`google.protobuf.Duration`**:
  - Normalize `(seconds, nanos)` mathematically (`totalNanos = big.Int(seconds)*1e9 + big.Int(nanos)`) so semantically equal durations never suffer `int64` overflow, while flagging invalid out-of-range durations (`E6006`).
  - Format `Left`/`Right` in `DiffEntry` using canonical human-readable ELL/protobuf duration syntax (e.g., `5s`, `500ms`, `1.5s`).
- **`google.protobuf.Timestamp`**:
  - Compare `(seconds, nanos)` numerically; format `Left`/`Right` in RFC 3339 UTC (`2026-12-07T20:00:00Z`).
- **`google.protobuf.Struct` / `Value` / `ListValue`**:
  - `Struct.fields` compares order-insensitively by sorted key (Rule 7).
  - `Value` compares active `kind` oneof (`null_value`, `number_value` with `NaN == NaN`, `string_value`, `bool_value`, `struct_value`, `list_value`); distinct kinds emit `DiffTypeChanged`.
  - `ListValue.values` compares order-sensitively (Rule 6).
- **`google.protobuf.FieldMask`**:
  - Compare `paths` slice order-sensitively (Rule 6).

#### Rule 10: Unknown Wire Fields (`opts.CheckUnknownFields == true`)
- Retrieve raw unknown bytes via `left.GetUnknown()` and `right.GetUnknown()`.
- Parse each byte slice sequentially with `google.golang.org/protobuf/encoding/protowire.ConsumeField` into records `{Number protowire.Number, Type protowire.Type, ValueBytes []byte}`.
- Group records into `map[protowire.Number][]rawUnknownField`, **preserving relative order among repeated occurrences of the same field number** while remaining **order-insensitive across distinct field numbers** (matching protobuf wire semantics where distinct field tags may be serialized in any order, whereas repeated tags encode ordered repeated fields or merged submessages).
- Iterate the sorted union of unknown field numbers:
  - Missing field number on one side, count mismatch, wire type mismatch, or payload byte mismatch emits `DiffUnknownField` at `<path>.__unknown_field__[<number>]` (with wire type and base64 payload summary).
- When `opts.CheckUnknownFields == false`, unknown wire fields are ignored.

### 2.3 `CompareSerialized` Asymmetric Pipeline

`CompareSerialized(left, leftFormat, right, rightFormat, opts)` enables direct semantic comparison across heterogeneous formats (e.g., comparing an Envoy Bootstrap YAML file against a Bootstrap JSON file, or comparing a `/config_dump` projection against a compiled `resource-yaml` bundle):
1. Validate `opts.Registry != nil` (otherwise return fatal `*EquivError` with `E6000`).
2. Decode `left` with `schema.DecodeWire(left, leftFormat, opts.Registry, schema.DefaultDecodeOptions())` (`IncludeStatic: true, IncludeDynamic: true`). If any `SeverityError` diagnostic is returned, return a fatal `*EquivError` (`E6001`) detailing the left-side decode diagnostics.
3. Decode `right` with `schema.DecodeWire(right, rightFormat, opts.Registry, schema.DefaultDecodeOptions())`. On `SeverityError`, return a fatal `*EquivError` (`E6002`).
4. Delegate to `CompareEnvelopes(leftEnvelopes, rightEnvelopes, opts)`.

### 2.4 Conformance Harness Architecture (`test/conformance`)

`test/conformance` is structured as a table-driven Go test suite backed by a manifest-driven fixture corpus under `test/conformance/corpus/`:

```
test/conformance/
├── conformance_test.go      # Entrypoint executing I1, I2, I3, I4 across all corpus tiers
├── oracle_envoy_test.go     # Gated containerized `envoy --mode validate` oracle (build tag / env)
├── runner.go                # Invariant evaluator & failure artifact dumper
├── corpus/
│   ├── tier_a_edge_cases/   # Targeted synthetic xDS fixtures (wrappers, Any, unknown fields, etc.)
│   ├── tier_b_envoy_official/# Curated snapshots from envoyproxy/envoy/examples (v3)
│   └── tier_c_real_world/   # Envoy Gateway / Istio xDS snapshots & /config_dump fixtures
└── testdata/
    └── custom_ext.pb        # Compiled FileDescriptorSet for --descriptor-set tests
```

For each fixture $x$ (in its declared `schema.WireFormat` plus optional `DescriptorSetPaths`), the conformance runner executes the full **ADR-005 Verification Matrix**:

| Check | Invariant | Formula Verified | Mode(s) |
|---|---|---|---|
| **C-1a** | ADR-005 I1 | `CompareEnvelopes(origEnvelopes, Compile(Decompile(x)).Envelopes)` → `Equivalent == true` | Default (`NoSugar: false`) |
| **C-1b** | ADR-005 I1 | `CompareEnvelopes(origEnvelopes, Compile(Decompile(x, NoSugar: true)).Envelopes)` → `Equivalent == true` | `--no-sugar` (`NoSugar: true`) |
| **C-2a** | ADR-005 I2 | `bytes.Equal(Decompile(Compile(Decompile(x))).Source, Decompile(x).Source)` | Default & `--no-sugar` |
| **C-2b** | ADR-005 I2 | `bytes.Equal(syntax.Format(Decompile(x).CST), Decompile(x).Source)` and `F(F(e)) == F(e)` | Formatter idempotence |
| **C-3** | ADR-005 I3 | Repeat `Decompile(x)` and `Compile(e)` $N = 5$ times; assert byte-for-byte identical outputs across all runs | Determinism |
| **C-4** | ADR-005 I4 | Verify wrapper zero/false retention, empty submessage presence, non-canonical filter names, and zero comment bytes in compiled xDS | Adversarial Tier A fixtures |
| **C-5** | External Oracle | Run pinned container `envoy --mode validate -c <compiled.yaml>` → exit code `0` | Bootstrap fixtures marked `envoy_validatable: true` |

**Target Format Pairing for Round-Trip Compilation**:
- `FormatBootstrapYAML` / `FormatBootstrapJSON` → compile back to `FormatBootstrapYAML` (and cross-check `FormatBootstrapJSON` via `CompareSerialized`).
- `FormatResourceYAML` / `FormatResourceJSON` → compile back to `FormatResourceYAML`.
- `FormatXDSSnapshotYAML` / `FormatXDSSnapshotJSON` → compile back to `FormatXDSSnapshotYAML`.
- `FormatConfigDump` (decompile-only format) → `schema.DecodeWire(..., FormatConfigDump, reg, schema.DefaultDecodeOptions())` (backed by `schema.ExtractConfigDumpEnvelopes`, the sole wire-level extractor) returns the **canonical normalized projection**: `[Bootstrap (with static_resources.{listeners,clusters,secrets} cleared; retaining all other Bootstrap fields/passthrough), ...all included static + dynamic resources sorted deterministically by (ResourceKind priority, Name)]`. Decompiling those envelopes and compiling back with `compiler.Compile(..., compiler.CompileOptions{Registry: reg, Format: schema.FormatResourceYAML, SkipEncode: true})` produces the exact same 1:1 normalized envelope sequence for both static-only and mixed static+dynamic `/config_dump` fixtures (`C(D(x), FormatResourceYAML) ≡_xDS DecodeWire(x, FormatConfigDump)`).
- **Tier-A binary `any_raw` / ADS envelope fixtures**: Invoke `compiler.Compile` with `compiler.CompileOptions{Registry: reg, Format: ..., SkipEncode: true}` so `E3012` (which rejects serializing unregistered binary `any_raw` wire bytes to JSON/YAML without a `--descriptor-set`) never blocks lossless envelope-level round-trip verification via `equiv.CompareEnvelopes`.

**Containerized Live Envoy Oracle (`oracle_envoy_test.go`)**:
- Enabled when `ELL_CONFORMANCE_ENVOY_BIN` (local binary path) or `ELL_CONFORMANCE_ENVOY_IMAGE` (pinned digest, e.g., `envoyproxy/envoy@sha256:...`) is configured in CI; cleanly skipped with `t.Skip` in offline developer `go test ./...` runs.
- Fixtures containing intentionally unregistered mock `Any` types (such as `acme.filters.http.audit.v1.AuditConfig`) or synthetic wire unknown fields declare `envoy_validatable: false` in their fixture manifest header so the Envoy oracle only validates schemas known to upstream Envoy (preventing false CI failures).
- Fixtures referencing local TLS certificate paths (like `/etc/envoy/certs/api.crt`) mount a deterministic ephemeral test cert/key directory into the validation sandbox or use fixtures with `inline(...)` / fixture-relative cert paths so `envoy --mode validate` succeeds cleanly.

### 2.5 Fuzzing & Differential Mutation Architecture (`test/fuzz`)

`test/fuzz` leverages Go 1.23+ native coverage-guided fuzzing (`testing.F`) with four dedicated targets seeded directly from `test/conformance/corpus/`:

1. **`FuzzSyntaxParseFormat(f *testing.F)`**:
   - Input: arbitrary `[]byte` ELL source.
   - Asserts:
     - `syntax.Parse` and `syntax.FormatSource` never panic and terminate within linear bounds.
     - If `Parse` emits any `SeverityError`, `FormatSource` MUST return `nil` bytes (no partial rewrite).
     - If `Parse` succeeds with zero errors, `formatted1 := syntax.Format(file)` MUST re-parse without errors and satisfy `bytes.Equal(syntax.Format(reparse(formatted1)), formatted1)` ($F(F(e)) =_{\text{text}} F(e)$).
2. **`FuzzDecompileCompileRoundTrip(f *testing.F)`**:
   - Input: `[]byte` xDS payload + `uint8` format selector covering all 7 concrete decodable formats (`bootstrap-yaml`, `bootstrap-json`, `resource-yaml`, `resource-json`, `xds-snapshot-yaml`, `xds-snapshot-json`, `config-dump`) + `bool` `noSugar`.
   - Asserts:
     - `schema.DecodeWire` and `decompiler.Decompile` never panic.
     - Whenever `DecodeWire` succeeds cleanly with zero `SeverityError` diagnostics:
       - If `decompiler.Decompile` rejects an empty input or zero-resource `/config_dump` with `E4010`, treat as an expected clean rejection and return.
       - Otherwise `decompiler.Decompile` MUST succeed, `compiler.Compile` (invoked with `ValidateProto: false`, `SkipEncode: true`, `AllowUnresolved: true`, targeting the paired output format — `FormatResourceYAML` for `FormatConfigDump`) MUST succeed on the decompiled CST (avoiding spurious PGV or `E3012` `any_raw` serialization rejections on arbitrary wire-valid fuzz inputs), and `equiv.CompareEnvelopes(origEnvelopes, compiledEnvelopes, strictOpts)` MUST report `Equivalent == true`!
3. **`FuzzCompileDecompileIdempotence(f *testing.F)`**:
   - Input: `[]byte` ELL source + `uint8` output format selector.
   - Asserts:
     - `syntax.Parse` → `compiler.Compile` never panics.
     - Whenever `Compile` produces zero `SeverityError` diagnostics (emitting envelopes $E_1$), decompiling $E_1$ (`e1 := D(E_1)`), recompiling (`E_2 := C(e1)`), and decompiling again (`e2 := D(E_2)`) MUST satisfy:
       - $E_1 \equiv_{\text{xDS}} E_2$ (`equiv.CompareEnvelopes`), AND
       - `bytes.Equal(e1, e2)` (ADR-005 Invariant 2).
4. **`FuzzEquivSymmetryReflexivity(f *testing.F)`**:
   - Input: two `[]byte` xDS payloads `leftRaw`, `rightRaw` + `uint8` format selector.
   - Asserts:
     - `CompareEnvelopes(L, L)` is always `Equivalent == true` (Reflexivity).
     - `CompareEnvelopes(L, R).Equivalent == CompareEnvelopes(R, L).Equivalent` (Symmetry), and every `DiffMissingLeft` in `(L, R)` mirrors a `DiffMissingRight` at the exact same `Path` in `(R, L)`.
     - Re-marshaling `L` through randomized protobuf wire order (`proto.MarshalOptions{Deterministic: false}`) and re-decoding ALWAYS yields `CompareEnvelopes(L, L_remarshaled).Equivalent == true`.

**Differential & Structured Mutation Suite (`test/fuzz/mutation_test.go`)**:
Because raw byte fuzzing rarely constructs deep valid Envoy protos, a deterministic seeded **Structured Protobuf Mutator** applies controlled semantic and non-semantic mutations to every Tier A/B/C corpus envelope:
- *Non-semantic mutations* (MUST yield `Equivalent == true`): shuffle map entry serialization order, re-serialize nested `google.protobuf.Any` payloads with non-deterministic field order, permute distinct unknown field numbers on the wire, convert YAML ↔ JSON, change whitespace/comments in `.ell`.
- *Semantic mutations* (MUST yield `Equivalent == false` with exact expected `DiffKind`):
  - Flip populated wrapper zero/false to `nil` → `DiffMissingRight`.
  - Remove an empty submessage (`TlsInspector{}` or `Router{}`) → `DiffMissingRight`.
  - Swap two distinct elements in a repeated field (`http_filters`, `routes`) → `DiffOrderChanged`.
  - Change an `Any` `TypeUrl` → `DiffTypeChanged`.
  - Mutate a single field inside an `UnregisteredAnyOverlay` JSON payload → `DiffValueChanged` / `DiffMissingRight`.
  - Inject or alter an unknown wire field → `DiffUnknownField`.

---

## 3. Public Interfaces & Data Contracts

### 3.1 Package `internal/equiv` Exported API (Locked to `SPEC.md` §4.6)

The following exported Go types, constants, and function signatures match `SPEC.md` §4.6 **verbatim**:

```go
package equiv

import (
    "github.com/envoy-little-lang/ell/internal/diag"
    "github.com/envoy-little-lang/ell/internal/schema"
    "google.golang.org/protobuf/proto"
)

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

#### Behavioral Contract Details

1. **Zero-Value `CompareOptions` Defaults**:
   - Calling `CompareEnvelopes` with `CompareOptions{Registry: reg}` where boolean fields are unspecified MUST be handled carefully: to avoid Go zero-value ambiguity on `IgnoreMapKeyOrder` and `CheckUnknownFields`, Component 6 also provides a convenience constructor:
     ```go
     func DefaultCompareOptions(reg *schema.SchemaRegistry) CompareOptions {
         return CompareOptions{
             Registry:              reg,
             IgnoreMapKeyOrder:     true,
             CheckUnknownFields:    true,
             NormalizeEmptyWrapper: false,
         }
     }
     ```
   - Callers constructing `CompareOptions` directly SHOULD use `DefaultCompareOptions(reg)` and override specific fields.
2. **`CompareProtos` Wrapper Semantics**:
   - Wraps each `proto.Message` in `left` and `right` as `&schema.XDSMessage{Message: msg}` (with empty `UnregisteredAnys`) and delegates directly to `CompareEnvelopes`.
3. **Return Value Semantics (`(*EquivalenceReport, error)`) & `*EquivError`**:
   - A non-`nil` `error` (always wrapping an exported `*EquivError` carrying an `E6xxx` `diag.Diagnostic` and optional underlying `Cause` accessible via `errors.As` / `errors.Unwrap`) is returned ONLY for **fatal operational or structural preconditions** that prevent comparison (`E6000`–`E6002`, `E6004`–`E6009`: missing registry, wire decode failure in `CompareSerialized`, orphaned/corrupt `UnregisteredAnyOverlay` path, corrupted protobuf wire bytes inside a registered `Any`, invalid WKT encoding, invalid JSON inside `UnregisteredAnyOverlay`, corrupted unknown wire field framing, or max recursion depth exceeded).
   - Semantic differences between valid inputs — including mixed unregistered `any` (JSON) vs. `any_raw` (binary) — NEVER return a Go `error`; they return `(&EquivalenceReport{Equivalent: false, Differences: [...], Diagnostics: [...], Summary: "..."}, nil)`.
   - Non-fatal advisories (`W6001`–`W6004`, `I6001`–`I6002`) are appended to `EquivalenceReport.Diagnostics` without aborting comparison.
   - `EquivalenceReport.Equivalent` is `true` if and only if `Differences` contains zero entries with `Severity == diag.SeverityError`.
   - `EquivalenceReport.Differences` is deterministically ordered by protobuf traversal order (ascending envelope index → ascending field number → sorted map key / list index).
   - `EquivalenceReport` and `DiffEntry` JSON serialization uses lowercase `snake_case` struct tags (`equivalent`, `differences`, `diagnostics`, `summary`; `path`, `kind`, `left`, `right`, `severity`) so Component 5's `ell diff --json` can embed or wrap `EquivalenceReport` cleanly alongside `left_format` and `right_format`.

### 3.2 Canonical `DiffEntry.Path` (`displayPath`) & Overlay Lookup (`relPath`) Grammar

To guarantee unambiguous, grep-friendly paths consistent with `schema.UnregisteredAnyOverlay.ProtoPath` (`SPEC.md` §4.3) and `diag.Diagnostic.ProtoPath`, `internal/equiv` tracks `displayPath` (emitted in `DiffEntry.Path` and `EquivError.Diag.ProtoPath`) alongside envelope-relative `relPath` (used exclusively for `UnregisteredAnyOverlay` lookup, never carrying a leading `[i].` prefix):

| Construct | Path Segment Format | `displayPath` Example | `relPath` Example (Overlay Lookup) |
|---|---|---|---|
| Single-envelope root | *(empty)* | `static_resources.clusters[0].connect_timeout` | `static_resources.clusters[0].connect_timeout` |
| Multi-envelope root | `[<index>]` (`displayPath` only) | `[1].virtual_hosts[0].domains[0]` | `virtual_hosts[0].domains[0]` |
| Message field | `.<proto_snake_name>` | `static_resources.listeners[0].address` | `static_resources.listeners[0].address` |
| Repeated element | `[<index>]` | `http_filters[1]` | `http_filters[1]` |
| Map entry (string key) | `["<escaped_str>"]` | `typed_per_filter_config["envoy.filters.http.cors"]` | `typed_per_filter_config["envoy.filters.http.cors"]` |
| Map entry (int/bool key) | `[<key>]` (e.g. `[404]`, `[true]`) | `status_codes[404]` | `status_codes[404]` |
| Active `oneof` branch mismatch | `.<oneof_name>` | `route_specifier` | `route_specifier` |
| Unpacked `Any` or JSON overlay field | `.<field_name>` (or `["<key>"]`) | `...http_filters[1].typed_config.sample_rate` | `...http_filters[1].typed_config` |
| Unknown wire field | `.__unknown_field__[<number>]` | `static_resources.clusters[0].__unknown_field__[999]` | *(N/A)* |

### 3.3 Diagnostic Code Catalog (`E6xxx` / `W6xxx` / `I6xxx`)

Component 6 exclusively owns the `6000`–`6999` diagnostic namespace (`SPEC.md` §4.1). Fatal comparison errors (`E6xxx`) are returned as exported `*EquivError` values (`Diag` + `Cause`), while non-fatal advisories (`W6xxx` / `I6xxx`) are attached to `EquivalenceReport.Diagnostics` (or conformance harness logs) so `internal/cli` (`ell diff`) and test harnesses can render structured diagnostics consistently.

| Code | Severity | Delivery Surface | Meaning | Trigger / Resolution |
|---|---|---|---|---|
| `E6000` | `SeverityError` | Fatal `*EquivError` | Missing `SchemaRegistry` in `CompareOptions` | Caller passed `opts.Registry == nil`. Construct a registry via `schema.NewRegistry`. |
| `E6001` | `SeverityError` | Fatal `*EquivError` | Failed to decode left serialized input | `CompareSerialized` encountered `SeverityError` diagnostics from `schema.DecodeWire` on `left`. |
| `E6002` | `SeverityError` | Fatal `*EquivError` | Failed to decode right serialized input | `CompareSerialized` encountered `SeverityError` diagnostics from `schema.DecodeWire` on `right`. |
| `E6004` | `SeverityError` | Fatal `*EquivError` | Orphaned or corrupt `UnregisteredAnyOverlay` path | An `XDSMessage.UnregisteredAnys` entry's envelope-relative `ProtoPath` does not match any `google.protobuf.Any` field in `XDSMessage.Message`. Indicates a corrupt envelope constructed outside `schema.DecodeWire` / `compiler.Compile`. |
| `E6005` | `SeverityError` | Fatal `*EquivError` | Failed to unmarshal registered `google.protobuf.Any` payload | `Any.Value` wire bytes (or overlay JSON) failed to unmarshal into the registered `MessageType` for `Any.TypeUrl`. |
| `E6006` | `SeverityError` | Fatal `*EquivError` | Invalid well-known type encoding (`Duration` / `Timestamp`) | `Duration` or `Timestamp` nanos outside `[-999999999, +999999999]` or seconds out of protobuf valid range. |
| `E6007` | `SeverityError` | Fatal `*EquivError` | Malformed JSON payload in `UnregisteredAnyOverlay` | `overlay.RawJSON` is not a valid JSON object. |
| `E6008` | `SeverityError` | Fatal `*EquivError` | Malformed unknown protobuf wire bytes | `protowire.ConsumeField` encountered truncated or invalid wire framing in `Message.GetUnknown()`. |
| `E6009` | `SeverityError` | Fatal `*EquivError` | Cyclic or excessive recursion depth exceeded | Nesting depth exceeded safety cap (`maxCompareDepth = 128`), guarding against pathological deeply nested `Any` / `Struct` fuzz inputs. |
| `W6001` | `SeverityWarning` | `EquivalenceReport.Diagnostics` | `IgnoreMapKeyOrder == false` is unsupported for Go `protoreflect.Map` | Appended when caller explicitly requests map-order sensitivity; comparator falls back to sorted-key comparison to avoid non-determinism. |
| `W6002` | `SeverityWarning` | `EquivalenceReport.Diagnostics` | `NormalizeEmptyWrapper == true` masks strict proto3 wrapper presence | Appended when non-strict wrapper normalization collapses a zero/false wrapper against `nil`. |
| `W6003` | `SeverityWarning` | `EquivalenceReport.Diagnostics` | Unregistered binary `Any` (`any_raw`) compared by opaque wire bytes | Appended when two `any_raw` payloads share an unregistered `TypeURL` and differ in raw bytes — differences might stem from non-canonical wire encoding; supply `--descriptor-set` for structural diffing. |
| `W6004` | `SeverityWarning` | `EquivalenceReport.Diagnostics` | Uncomparable mixed unregistered `Any` representations (`any` vs. `any_raw`) | Appended alongside `DiffTypeChanged` (without aborting comparison) when one side holds a Tier-3 JSON overlay (`any`) and the other holds raw binary wire bytes (`any_raw`) for the same unregistered `TypeURL`; supply `--descriptor-set` to decode both structurally. |
| `I6001` | `SeverityInfo` | Conformance log / `Diagnostics` | Live Envoy validation oracle skipped | Emitted by `test/conformance` when neither `ELL_CONFORMANCE_ENVOY_BIN` nor `ELL_CONFORMANCE_ENVOY_IMAGE` is set, or when a fixture is tagged `envoy_validatable: false`. |
| `I6002` | `SeverityInfo` | Conformance log / `Diagnostics` | `/config_dump` normalized projection scope applied | Emitted in conformance logs when comparing normalized active resource projections (excluding admin metadata and redacted secrets). |

---

## 4. Bidirectional Translation Walkthrough (Canonical Example)

This section traces the canonical `gateway.ell` example (`SPEC.md` §5.1) through Component 6, demonstrating both **positive verification** (ADR-005 Invariants 1 and 2) and **regression detection** (concrete `EquivalenceReport` output).

### 4.1 Pass 1: Verifying Invariant 1 ($C(D(x)) \equiv_{\text{xDS}} x$)

Suppose `gateway.yaml` is the Envoy v3 Bootstrap YAML compiled from `gateway.ell` (`SPEC.md` §5.1). The conformance harness executes:

```go
// Step 1: Decode original xDS wire input into lossless envelope x
origEnvelopes, detectedFmt, decDiags := schema.DecodeWire(
    gatewayYAML, schema.FormatBootstrapYAML, reg,
    schema.DefaultDecodeOptions(),
)

// Step 2: Decompile x -> canonical ELL source D(x)
decompRes, dDiags := decompiler.DecompileEnvelopes(ctx, origEnvelopes, decompiler.DecompileOptions{
    Registry:          reg,
    Format:            detectedFmt,
    IncludeStatic:     true,
    IncludeDynamic:    true,
    PreserveByteUnits: true,
})

// Step 3: Parse D(x) and compile back to Envoy xDS envelopes C(D(x))
cst, pDiags := syntax.Parse("gateway.roundtrip.ell", decompRes.Source)
compRes, cDiags := compiler.Compile(ctx, []*syntax.File{cst}, compiler.CompileOptions{
    Registry:        reg,
    Format:          schema.FormatBootstrapYAML,
    ValidateProto:   true,
    AllowUnresolved: true,
})

// Step 4: Verify Protobuf Semantic Equivalence C(D(x)) ≡_xDS x
report, err := equiv.CompareEnvelopes(origEnvelopes, compRes.Envelopes, equiv.DefaultCompareOptions(reg))
```

Inside `equiv.CompareEnvelopes(origEnvelopes, compRes.Envelopes, opts)`, the tree-diff engine traverses `envoy.config.bootstrap.v3.Bootstrap` in ascending field number order and verifies every high-risk construct in `gateway.ell`:

1. **Envelope & Overlay Setup**:
   - Both slices have length `1`, root descriptor `envoy.config.bootstrap.v3.Bootstrap`.
   - Both envelopes contain exactly one `UnregisteredAnyOverlay` indexed at:
     `static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config`
     with `TypeURL: "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"` and `RawJSON: {"mode":"STRICT","sample_rate":100}`.
2. **Empty Submessage Inside Registered `Any` (`tls_inspector`)**:
   - Path: `static_resources.listeners[0].listener_filters[0]`
   - `name`: `"envoy.filters.listener.tls_inspector"` == `"envoy.filters.listener.tls_inspector"`.
   - `typed_config`: Registered `Any` with `TypeURL = "type.googleapis.com/envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector"`. Both sides have `Has(typed_config) == true` (Rule 5); both unpack via `reg.FindMessageByURL` to empty `TlsInspector{}` messages (Rule 8 Case A) → **equal**.
3. **Strict Wrapper `false` (`use_remote_address = false`)**:
   - Inside unpacked `HttpConnectionManager` at `static_resources.listeners[0].filter_chains[0].filters[0].typed_config`:
   - Path: `...typed_config.use_remote_address`
   - Both sides have non-nil `*wrapperspb.BoolValue{Value: false}`. Under `NormalizeEmptyWrapper: false` (Rule 4), presence matches and inner bool `false == false` → **equal**. (If either compiler or decompiler had dropped `false`, `equiv` would immediately emit `DiffMissingRight`.)
4. **Tier-2 Registered `Any` + Byte-Size Normalization (`Buffer`)**:
   - Path: `...http_filters[0]` (`name: "envoy.filters.http.buffer"`).
   - Unpacks `type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer` (Rule 8 Case A).
   - `max_request_bytes`: both hold `*wrapperspb.UInt32Value{Value: 1048576}` (compiled from `1MiB`) → **equal**.
5. **Tier-3 Unregistered JSON `Any` (`AuditConfig`)**:
   - Path: `...http_filters[1].typed_config` (`name: "acme.filters.http.audit"`).
   - `TypeURL` matches `"type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"`.
   - `reg.FindMessageByURL` returns `false`; both sides have an overlay at this path (Rule 8 Case B).
   - Both `RawJSON` blobs parse to canonical JSON objects with keys `["mode", "sample_rate"]`: `"STRICT" == "STRICT"`, `big.Rat(100) == big.Rat(100)` → **equal**, even if key order in JSON differed! Overlay marked visited.
6. **Tier-1 Built-in Filter Empty Submessage (`router {}`) & Default-Zero Header Action**:
   - Path: `...http_filters[2]` (`name: "envoy.filters.http.router"`).
   - Unpacks `type.googleapis.com/envoy.extensions.filters.http.router.v3.Router` to empty `Router{}` on both sides (Rule 5 + Rule 8 Case A) → **equal**.
   - On `...routes[0].request_headers_to_add[0]`, `request_headers { add { "x-gateway" = "ell" } }` maps to `HeaderValueOption` with `append_action = APPEND_IF_EXISTS_OR_ADD` (proto3 enum default `0`, omitted in compiled YAML under `EmitUnpopulated: false`), comparing equal under Rule 3.
7. **Non-Zero Enum (`lb_policy = LEAST_REQUEST`) & Strict Wrapper `0` (`max_connections = 0`)**:
   - Path: `static_resources.clusters[0].lb_policy` — both sides hold `Cluster_LEAST_REQUEST` (`EnumNumber(1)`, explicitly serialized under `EmitUnpopulated: false`) → **equal**.
   - Path: `static_resources.clusters[0].circuit_breakers.thresholds[0].max_connections` — both sides hold non-nil `*wrapperspb.UInt32Value{Value: 0}` (Rule 4) → **equal**.
8. **Tier-3 `raw {}` Overlay Field (`dns_lookup_family = "V4_ONLY"`)**:
   - Path: `static_resources.clusters[0].dns_lookup_family`.
   - Both sides hold `Cluster_V4_ONLY` (`EnumNumber(1)`) on the `Cluster` proto (Rule 3) → **equal**.
9. **Post-Traversal Check**:
   - All `UnregisteredAnyOverlay` entries on both sides were visited (`0` orphaned overlays).
   - Result:
     ```go
     &equiv.EquivalenceReport{
         Equivalent:  true,
         Differences: nil,
         Diagnostics: nil,
         Summary:     "equivalent: 1 envelope compared, 0 differences",
     }
     ```

### 4.2 Pass 2: Verifying Invariant 2 ($D(C(D(x))) =_{\text{text}} D(x)$)

Note that the original handwritten `gateway.ell` contains `#` comments (e.g., `# Tier-2: Registered Envoy v3 extension...`). Per ADR-005 Invariant 4, compiled Envoy xDS (`C(e)`) carries **no proprietary comments**, so `D(x)` emits canonical, comment-free ELL:
- `e1 := DecompileEnvelopes(origEnvelopes).Source` (canonical ELL, formatted via `syntax.Format`).
- `env2 := Compile(Parse(e1)).Envelopes`.
- `e2 := DecompileEnvelopes(env2).Source`.
- `test/conformance` asserts `bytes.Equal(e1, e2) == true`:
  - `lb_policy = LEAST_REQUEST` (non-zero enum `1`) survives round-trip explicitly without default-zero omission.
  - `max_request_bytes = 1MiB` and `per_connection_buffer_limit = 64KiB` stay exact byte units (`PreserveByteUnits: true`).
  - `body = inline("ok\n")` stays canonical `DataSource` form.
  - `retry_on = ["5xx", "reset"]` and `request_headers { add { "x-gateway" = "ell" } }` (lifted cleanly from omitted default-zero `append_action`) stay identical.
  - `any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"` keys emit in deterministic sorted order (`mode`, then `sample_rate`).
  - `raw { dns_lookup_family = "V4_ONLY" }` stays in the cluster's `raw` block.

### 4.3 Pass 3: Concrete Regression Detection (`EquivalenceReport`)

Now consider a subtle compiler or decompiler regression on `gateway.ell` where:
1. `max_connections = 0` is mistakenly omitted (`&wrapperspb.UInt32Value{Value: 0}` becomes `nil`), AND
2. `http_filters` are accidentally reordered so `router` precedes `buffer` (`[router, buffer, audit]` instead of `[buffer, audit, router]`).

`equiv.CompareEnvelopes(origEnvelopes, brokenEnvelopes, equiv.DefaultCompareOptions(reg))` returns:

```go
&equiv.EquivalenceReport{
    Equivalent: false,
    Differences: []equiv.DiffEntry{
        {
            Path:     "static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters",
            Kind:     equiv.DiffOrderChanged,
            Left:     "[0:envoy.filters.http.buffer, 1:acme.filters.http.audit, 2:envoy.filters.http.router]",
            Right:    "[0:envoy.filters.http.router, 1:envoy.filters.http.buffer, 2:acme.filters.http.audit]",
            Severity: diag.SeverityError,
        },
        {
            Path:     "static_resources.clusters[0].circuit_breakers.thresholds[0].max_connections",
            Kind:     equiv.DiffMissingRight,
            Left:     "0",
            Right:    "<unset>",
            Severity: diag.SeverityError,
        },
    },
    Diagnostics: nil,
    Summary:     "not equivalent: 2 differences (1 order_changed, 1 missing_right)",
}
```

When invoked via `ell diff gateway.yaml broken.ell --json` (Component 5), Component 5 exits with code `3` and renders the structured JSON report (wrapping `EquivalenceReport` with `left_format` and `right_format`, matching Proposal 05 §2.3):

```json
{
  "equivalent": false,
  "left_format": "bootstrap-yaml",
  "right_format": "ell",
  "summary": "not equivalent: 2 differences (1 order_changed, 1 missing_right)",
  "differences": [
    {
      "path": "static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters",
      "kind": "order_changed",
      "left": "[0:envoy.filters.http.buffer, 1:acme.filters.http.audit, 2:envoy.filters.http.router]",
      "right": "[0:envoy.filters.http.router, 1:envoy.filters.http.buffer, 2:acme.filters.http.audit]",
      "severity": "error"
    },
    {
      "path": "static_resources.clusters[0].circuit_breakers.thresholds[0].max_connections",
      "kind": "missing_right",
      "left": "0",
      "right": "<unset>",
      "severity": "error"
    }
  ],
  "diagnostics": []
}
```

---

## 5. Round-Trip Fidelity, Edge Cases & Failure Modes

### 5.1 Equivalence Relation Axioms

To function as a sound mathematical foundation for conformance testing and `ell diff`, $\equiv_{\text{xDS}}$ MUST satisfy all three axioms of an equivalence relation (for fixed `CompareOptions`):

1. **Reflexivity** ($\forall x: x \equiv_{\text{xDS}} x$):
   - Guaranteed by defining `NaN == NaN` on float/double scalars and `structpb.Value.NumberValue`, deterministic map key sorting, and canonical `Duration` normalization.
   - Standard `proto.Equal` violates reflexivity on `NaN`; `internal/equiv` explicitly fixes this.
2. **Symmetry** ($\forall x, y: x \equiv_{\text{xDS}} y \iff y \equiv_{\text{xDS}} x$):
   - Every comparison branch treats left and right symmetrically: swapping `(left, right)` swaps `DiffMissingLeft` ↔ `DiffMissingRight` and `Entry.Left` ↔ `Entry.Right`, preserving identical `Path` and `Equivalent` boolean.
3. **Transitivity** ($\forall x, y, z: (x \equiv_{\text{xDS}} y \land y \equiv_{\text{xDS}} z) \implies x \equiv_{\text{xDS}} z$):
   - Guaranteed because every atomic comparison is an exact equality over a canonical normal form (bit-exact IEEE 754 with collapsed `NaN`, exact `big.Rat` for JSON numbers, exact `(sec, nanos)` for `Duration`, sorted key-value maps, per-field-number unknown field slices).
   - Approximate float epsilon tolerances or fuzzy list edit-distance matching are intentionally **excluded** because they break transitivity.

### 5.2 Why Naive `proto.Equal` and Textual YAML/JSON Diff Fail

| Naive Approach | Failure Mode on Envoy xDS | How `internal/equiv` Solves It |
|---|---|---|
| `proto.Equal(a, b)` | Compares `google.protobuf.Any.Value` as opaque raw bytes. Re-marshaling any filter containing a protobuf `map` (e.g., `typed_per_filter_config`, `filter_metadata`, `structpb.Struct`) produces different wire bytes due to Go's randomized map iteration → **massive false negatives**! | Recursively unpacks every registered `Any` via `SchemaRegistry` and compares the unpacked `protoreflect.Message` tree structurally. |
| `proto.Equal(a, b)` | Returns `false` for `NaN == NaN` (breaks reflexivity); blind to `schema.UnregisteredAnyOverlay` (since `Any.Value` is `nil` placeholder); returns only a `bool` with zero diagnostic path. | Enforces `NaN == NaN`, indexes & compares `UnregisteredAnyOverlay` JSON ASTs, and emits pinpoint `DiffEntry` paths. |
| `protojson` / YAML string diff | Breaks on YAML formatting/quoting/comments, map key order, JSON `int64` string vs. integer formatting, `Duration` formatting (`"1.000s"` vs. `"1s"`), and cannot distinguish `any_raw` binary payloads. | Compares decoded `XDSMessage` semantic trees after canonical decoding via `schema.DecodeWire`. |

### 5.3 Critical Edge Cases & Failure Modes

1. **`xds.type.v3.TypedStruct` / `udpa.type.v1.TypedStruct` vs. Unregistered JSON `Any`**:
   - Per ADR-003, both `TypedStruct` types are **registered** protobuf messages. They are ALWAYS unpacked via Rule 8 Case A (comparing `type_url` string and `value` `google.protobuf.Struct`).
   - An unregistered JSON `Any` (`UnregisteredAnyOverlay`) is compared via Rule 8 Case B.
   - If the left side uses `TypedStruct{type_url: "type.googleapis.com/acme.Foo", value: {...}}` and the right side uses an unregistered `Any{"@type": "type.googleapis.com/acme.Foo", ...}`, `leftURL` (`...TypedStruct`) != `rightURL` (`...acme.Foo`), so `equiv` emits `DiffTypeChanged`. `TypedStruct` and raw unregistered `Any` are **never** conflated.
2. **`any_raw` (Binary) vs. `any` (JSON) Comparison**:
   - Without a `--descriptor-set`, comparing an `any_raw` payload (e.g., fetched from gRPC ADS) against a JSON `any` payload for the same unregistered `TypeURL` hits Rule 8 Case D: emits `DiffTypeChanged` plus non-fatal advisory `W6004` in `EquivalenceReport.Diagnostics` (without aborting comparison of sibling fields).
   - Once the user supplies `--descriptor-set custom.pb`, `SchemaRegistry.FindMessageByURL` resolves the type URL, promoting **both** sides into Rule 8 Case A so they compare structurally and accurately!
3. **Numeric Precision in JSON/YAML (`int64` / `uint64`)**:
   - Per Protobuf JSON mapping, `protojson` encodes `int64`/`uint64` fields as JSON strings (`"9007199254740993"`) while accepting both JSON strings and integers on unmarshal. Because registered messages are decoded via `schema.DecodeWire` (whose `yaml.v3` → JSON bridge preserves exact lexical integers without `float64` coercion) into typed `protoreflect` integers before comparison, `"9007199254740993"` and `9007199254740993` compare equal as exact `int64(9007199254740993)`.
   - Inside unregistered JSON overlays (`UnregisteredAnyOverlay`), `equiv` uses `json.Decoder.UseNumber()` + `math/big.Rat` so `9007199254740993` never rounds to `9007199254740992` (avoiding IEEE 754 `float64` 53-bit mantissa loss). Note that inside an unregistered overlay (no schema), `"100"` (JSON string) and `100` (JSON number) remain distinct (`DiffTypeChanged`) because without a schema we cannot know whether the field is `string` or `int64`.
4. **Float `-0.0` Across JSON/YAML Serialization**:
   - In binary protobuf, `-0.0` is wire-distinct from `+0.0`, while `protojson` / YAML encoders may normalize `-0.0` depending on emitter behavior. `CompareEnvelopes` compares exact float bits on in-memory protos; `test/conformance` tests `-0.0` explicitly on binary/envelope round-trips and documents YAML/JSON `-0.0` normalization boundaries if `gopkg.in/yaml.v3` strips the sign bit on zero floats.
5. **`/config_dump` Normalized Semantic Projection Scope**:
   - Per ADR-003 (`SPEC.md` §2 & §4.3), Envoy's `/config_dump` contains admin-only metadata (`last_updated`, `version_info`, `dynamic_warming_clusters`, `dynamic_draining_listeners`) and replaces secret material with `[redacted]`.
   - `schema.DecodeWire(..., FormatConfigDump, reg, schema.DefaultDecodeOptions())` (backed by `schema.ExtractConfigDumpEnvelopes`) is the **sole wire-level extractor**. It deduplicates static resources (`W2004`), skips warming/draining states (`I2002`), rebases `UnregisteredAnyOverlay.ProtoPath` relative to each extracted envelope root, and outputs the **canonical normalized projection**: `[Bootstrap (with static_resources.{listeners,clusters,secrets} cleared; retaining all other Bootstrap fields/passthrough), ...all included static + dynamic resources sorted deterministically by (ResourceKind priority, Name)]`.
   - This normalized projection matches `compiler.Compile(..., compiler.CompileOptions{Registry: reg, Format: schema.FormatResourceYAML, SkipEncode: true})` **1:1** for both static-only and mixed static+dynamic `/config_dump` round-trips (`C(D(x), FormatResourceYAML) ≡_xDS DecodeWire(x, FormatConfigDump)`). Conformance tests additionally verify that `schema.DecodeWire` emitted `W2004`/`I2002` when expected and that `internal/decompiler` emitted `W4005` whenever redacted secrets (`[redacted]`) are present.
6. **Deeply Nested Pathological Inputs (Fuzz Safety)**:
   - Recursive message/`Any`/`Struct`/JSON comparison tracks recursion depth and aborts cleanly with `E6009` at `maxCompareDepth = 128` (and caps total collected `Differences` per report at a configurable safety ceiling, e.g., `10_000` entries with a truncation summary marker, preventing OOM under fuzzing or huge diffs).
7. **CI Flake Prevention**:
   - Zero live internet downloads during tests: all Tier A/B/C corpus fixtures are committed statically in `test/conformance/corpus/`.
   - Containerized Envoy oracle uses an immutable SHA-256 image digest (never floating `:latest` tags).
   - Fuzz smoke tests in CI run with fixed `-fuzztime=30s` and deterministic corpus replay (`go test ./test/fuzz/...` runs all seed + regression corpus entries deterministically on every commit).
   - Mutation tests use a fixed PRNG seed (`seed = 0xE112026`) logged on failure for instant reproduction.
   - No wall-clock timing assertions in unit/conformance tests; performance benchmarks run in a dedicated non-blocking or threshold-averaged CI job.

---

## 6. Cross-Component Dependencies & Boundary Guarantees

### 6.1 Package Dependency Acyclicity Guarantee

- **`internal/equiv`** imports **only**:
  - `github.com/envoy-little-lang/ell/internal/schema`
  - `github.com/envoy-little-lang/ell/internal/diag`
  - Go standard library (`bytes`, `encoding/base64`, `encoding/json`, `fmt`, `math`, `math/big`, `sort`, `strings`)
  - `google.golang.org/protobuf` (`proto`, `protoreflect`, `protojson`, `encoding/protowire`, `types/known/...`)
  - **Forbidden imports**: `internal/syntax`, `internal/ir`, `internal/compiler`, `internal/decompiler`, `internal/cli`, `internal/envoyio`. Enforced by a Go package-graph unit test (`TestEquivNoTranslatorImports` using `go/parser` / `go list -deps`).
- **`test/conformance` & `test/fuzz`** are top-level test-only packages that sit at the apex of the DAG and are imported by **no** production package.

### 6.2 Consumes From (Inbound Contracts)

| Sibling Proposal | Package(s) Consumed | Consumer | Exact Symbols & Guarantees Consumed |
|---|---|---|---|
| [`02-ir-schema-registry.md`](./02-ir-schema-registry.md) | `internal/schema`, `internal/diag` | `internal/equiv`, `test/conformance`, `test/fuzz` | `schema.SchemaRegistry` (`FindMessageByURL`, `Resolver`, `ExtensionResolver`, `NormalizeTypeURL`), `schema.XDSMessage`, `schema.UnregisteredAnyOverlay`, `schema.WireFormat` constants, `schema.DecodeOptions`, `schema.DefaultDecodeOptions`, `schema.DecodeWire`, `diag.Severity`, `diag.Diagnostic`. Guarantees `UnregisteredAnys` are sorted by canonical `ProtoPath` and placeholders in `Message` are valid `&anypb.Any{TypeUrl, Value: nil}`. |
| [`01-syntax-parser-formatter.md`](./01-syntax-parser-formatter.md) | `internal/syntax` | `test/conformance`, `test/fuzz` | `syntax.Parse`, `syntax.Format`, `syntax.FormatSource`, `syntax.File`. Verified for formatter idempotence (`F(F(e)) == F(e)`), no-write-on-error, and crash freedom. |
| [`03-forward-compiler.md`](./03-forward-compiler.md) | `internal/compiler` | `test/conformance`, `test/fuzz` | `compiler.Compile`, `compiler.CompileOptions`, `compiler.CompileResult` (`Envelopes`, `Output`). Verified for lossless compilation, determinism, and PGV validation. |
| [`04-reverse-decompiler.md`](./04-reverse-decompiler.md) | `internal/decompiler` | `test/conformance`, `test/fuzz` | `decompiler.Decompile`, `decompiler.DecompileEnvelopes`, `decompiler.DecompileOptions` (including `NoSugar`), `decompiler.DecompileResult` (`Source`, `CST`, `Stats`). Verified for lossless decompilation and canonical idempotence. |
| [`05-cli-tooling-ux.md`](./05-cli-tooling-ux.md) | `internal/envoyio` *(optional reuse for oracle)* | `test/conformance` | `envoyio` validation subprocess invocation contract (`envoy --mode validate`) and exit code conventions (`0`–`4`) for end-to-end CLI smoke tests. |

### 6.3 Provides To (Outbound Contracts)

| Consumer Proposal | Consumer Package(s) | Exact Symbols & Guarantees Provided |
|---|---|---|
| [`05-cli-tooling-ux.md`](./05-cli-tooling-ux.md) | `internal/cli` (`ell diff`) | `equiv.CompareEnvelopes`, `equiv.CompareProtos`, `equiv.CompareSerialized`, `equiv.DefaultCompareOptions`, `equiv.CompareOptions`, `equiv.EquivalenceReport` (including `Diagnostics`), `equiv.DiffEntry`, `equiv.DiffKind`, `*equiv.EquivError` (`Diag`, `Cause`, `Error()`, `Unwrap()`), and `E6xxx`/`W6xxx`/`I6xxx` diagnostic codes. Guarantees deterministic `Differences` ordering, stable JSON tags for `ell diff --json`, and zero false positives on map/wire reordering. (`ell diff` compiles `.ell` inputs via `compiler.Compile`, decodes wire inputs via `schema.DecodeWire`, calls `equiv.CompareEnvelopes`, renders human/JSON output, and exits `0` if `Equivalent` else `3`.) |
| All Proposals ([`01`](./01-syntax-parser-formatter.md)–[`05`](./05-cli-tooling-ux.md)) | Project-wide CI Quality Gates | `test/conformance` and `test/fuzz` enforce all ADR-005 invariants and equivalence axioms across every component PR, blocking merges on any silent field drop, non-determinism, idempotence drift, or panic. |

---

## 7. Testing, Performance & Verification Strategy

### 7.1 Unit Test Matrix for `internal/equiv`

Every `DiffKind` and every semantic rule in §2.2 has dedicated unit tests in `internal/equiv/*_test.go`:

| Test Suite | Target Coverage |
|---|---|
| `scalar_test.go` | Proto3 implicit defaults vs. `proto3 optional` presence; `NaN == NaN`; `-0.0` vs. `+0.0`; `±Inf`; open unknown enum `enum(99)` equality and mismatch (`DiffValueChanged`). |
| `wrapper_submsg_test.go` | All 9 `wrapperspb` types (`nil` vs. `0`/`false`/`""` → `DiffMissingLeft`/`DiffMissingRight` under strict mode, equal under `NormalizeEmptyWrapper: true`); present empty submessage (`TlsInspector{}`, `Router{}`) vs. `nil`; active `oneof` branch mismatch (`DiffTypeChanged`) vs. zero-value active `oneof` branch. |
| `collections_test.go` | Repeated field index mismatch (`DiffValueChanged`), length mismatch (`DiffMissingLeft`/`DiffMissingRight`), exact element permutation (`DiffOrderChanged`), duplicate elements in permutations; map key order insensitivity (randomized construction), missing keys, `W6001` when `IgnoreMapKeyOrder: false`. |
| `any_overlay_test.go` | Registered `Any` with shuffled map wire bytes (MUST be `Equivalent == true` where `proto.Equal` returns `false`); nested `Any`-inside-`Any` (e.g., `HttpConnectionManager` → `Buffer`, `DownstreamTlsContext`); `xds.type.v3.TypedStruct` vs. unregistered `UnregisteredAnyOverlay` (`DiffTypeChanged`); multi-envelope `UnregisteredAnyOverlay` lookup verifying envelope-relative `relPath` vs. `[i].`-prefixed `displayPath` (zero false `E6004`); `UnregisteredAnyOverlay` JSON key order insensitivity & `int64` precision (`big.Rat`); `any_raw` binary byte equality & `W6003` in `Diagnostics`; mixed overlay vs. `any_raw` (`DiffTypeChanged` + non-fatal `W6004` in `Diagnostics`); orphaned overlay returning fatal `*EquivError` (`E6004` verified via `errors.As`/`errors.Unwrap`); `--descriptor-set` dynamic type resolution. |
| `wkt_unknown_test.go` | `Duration` normalization & out-of-range (`E6006`); `Timestamp`; `Struct`/`Value`/`ListValue`; `FieldMask`; unknown wire fields (`DiffUnknownField`), cross-tag order insensitivity vs. same-tag repetition order sensitivity, malformed wire bytes (`E6008`), `CheckUnknownFields: false` bypass. |
| `serialized_test.go` | Asymmetric `CompareSerialized` (`bootstrap-yaml` vs. `bootstrap-json`, `resource-yaml` vs. `resource-json`, `xds-snapshot-yaml` vs. `xds-snapshot-json`); left/right decode error codes (`E6001`/`E6002`); `E6000` nil registry; `E6009` max recursion depth guard. |
| `arch_boundary_test.go` | Programmatic import graph assertion confirming `internal/equiv` has zero transitive dependencies on `internal/syntax`, `internal/ir`, `internal/compiler`, `internal/decompiler`, `internal/cli`, or `internal/envoyio`. |

### 7.2 Property-Based Tests for Equivalence Axioms

`internal/equiv/axioms_test.go` and `test/fuzz/mutation_test.go` verify over 500+ generated & corpus envelope pairs:
- **Reflexivity**: $\forall x: \text{CompareEnvelopes}(x, x).\text{Equivalent} = \text{true}$.
- **Symmetry**: $\forall x, y: \text{CompareEnvelopes}(x, y).\text{Equivalent} = \text{CompareEnvelopes}(y, x).\text{Equivalent}$ and diff kinds mirror cleanly.
- **Transitivity**: For generated equivalence classes $(x, y, z)$ constructed by applying independent non-semantic wire/map/format transformations, verify $x \equiv y \land y \equiv z \implies x \equiv z$.
- **Mutation Sensitivity (Zero False Negatives)**: Every semantic mutation operator in `mutation_test.go` produces `Equivalent == false` with the expected `DiffKind` and path.

### 7.3 Conformance Corpus Coverage Matrix (`test/conformance`)

| Corpus Tier | Fixture Count (v1 Target) | Formats Exercised | Key Scenarios Covered |
|---|---|---|---|
| **Tier A — Edge Cases** | 40+ fixtures | All 7 concrete `WireFormat`s + binary envelopes | `gateway.ell` canonical fixture, all 9 wrapper types at zero/false, empty submessages, non-canonical filter names, `TypedStruct` v3 & udpa v1, unregistered JSON `Any`, `any_raw` binary (verified with `CompileOptions{SkipEncode: true}`), unknown wire fields, `raw {}` passthrough, header mutation fallbacks, `retry_on` non-canonical strings, UDP/Pipe/Internal `Address`, `enum(99)`, extreme `Duration`/byte units, `--descriptor-set` custom filter. |
| **Tier B — Official Envoy Examples** | 25+ fixtures | `bootstrap-yaml`, `bootstrap-json`, `resource-yaml` | Curated v3 configs from `envoyproxy/envoy/examples/`: front-proxy, TLS/mTLS, gRPC-HTTP transcoding, `ext_authz`, `local_ratelimit`, RBAC, fault injection, CORS, gzip/brotli compression, Lua, weighted routing, dynamic ADS bootstrap. |
| **Tier C — Real-World Control Plane & Admin** | 15+ fixtures | `xds-snapshot-json`, `xds-snapshot-yaml`, `config-dump`, `resource-json` | Istio-style sidecar/gateway snapshots, Envoy Gateway multi-listener configs, `/config_dump` with `?include_eds`, `/config_dump` with deduplicated static resources + redacted secrets (`W4005`), large 10 MB stress fixture. |

Every Tier A, B, and C fixture runs under **both** `NoSugar: false` (Tier-1) and `NoSugar: true` (Tier-2), multiplying coverage across the entire matrix.

### 7.4 CI Pipeline Stages

| Stage | Trigger | Command / Action | Gate Policy |
|---|---|---|---|
| **Stage 1: Fast Unit & Boundary Checks** | Every PR commit | `go test -race ./internal/equiv/...` (includes `arch_boundary_test.go` and axiom property tests) | Required (< 15s) |
| **Stage 2: Full Conformance Suite** | Every PR commit | `go test -race ./test/conformance/...` (Tier A + B + C, default + `--no-sugar`, determinism $N=5$) | Required (< 60s) |
| **Stage 3: Fuzz Regression Replay & Smoke** | Every PR commit (replay) + Nightly (fuzzing) | PR: `go test ./test/fuzz/...` (deterministic corpus replay + mutation suite); Nightly: `go test -fuzz=Fuzz... -fuzztime=5m ./test/fuzz` for all 4 targets | PR Required; Nightly alerts & auto-captures reproducer |
| **Stage 4: Containerized Envoy Validation Oracle** | Every PR touching compiler/schema/corpus | Run `test/conformance` with `ELL_CONFORMANCE_ENVOY_IMAGE=envoyproxy/envoy@sha256:<pinned>` executing `envoy --mode validate` on all `envoy_validatable: true` fixtures | Required on main & PRs |
| **Stage 5: Performance & Memory Benchmarks** | Main branch & release tags | `go test -bench=. -benchmem ./internal/equiv ./test/conformance` against 1 MB & 10 MB `/config_dump` stress fixtures | Regression alert if >20% latency or allocation regression |

### 7.5 Performance & Memory Budgets

Measured on standard CI hardware (4 vCPU x86_64 Linux, Go 1.23+, warm `SchemaRegistry`):

| Workload | p95 Latency Budget | Peak Heap Allocation Budget |
|---|---|---|
| `equiv.CompareEnvelopes` on `gateway.ell` (1 listener, 1 cluster, 3 HTTP filters) | `< 1 ms` | `< 512 KiB` |
| Full round-trip `C(D(x))` + `CompareEnvelopes` on typical 100 KB Bootstrap YAML | `< 25 ms` | `< 15 MiB` |
| `equiv.CompareEnvelopes` on 10 MB `/config_dump` projection (~2,000 clusters/routes) | `< 250 ms` | `< 120 MiB` |
| Full round-trip `C(D(x))` + `CompareEnvelopes` on 10 MB `/config_dump` stress fixture | `< 2.0 s` | `< 350 MiB` |
| Permutation hash verification in repeated fields of length $N$ | $O(N \log N)$ average | Bounded linear in element count |

---

## 8. Open Risks & Future Extensions

### 8.1 Known Technical Risks & Mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| **Envoy Protobuf Version Drift** (`go-control-plane` vs. pinned Envoy validation binary) | A newly added or deprecated Envoy field may differ between `go-control-plane` descriptors and the CI Envoy container image, causing oracle mismatches. | Pin `go-control-plane` version and Envoy container SHA-256 digest in lockstep via a single `build/envoy-version.env` manifest; upgrade both together in dedicated version-bump PRs. |
| **Quadratic Worst-Case in Repeated-Field Permutation Check** | Pathological fuzz inputs with thousands of hash-colliding repeated elements could slow bipartite matching in Rule 6. | Use 128-bit cryptographic-grade structural hashing (SHA-256 truncated to 128 bits) and cap exact permutation matching at `maxPermutationLen = 256` (falling back to deterministic index-aligned diffs above the cap with an info note). |
| **YAML Float `-0.0` Normalization** | `gopkg.in/yaml.v3` or JSON encoders may strip the sign bit on `-0.0` during wire round-trip, causing `CompareSerialized` to see `+0.0` vs. `-0.0`. | Document `-0.0` behavior explicitly in conformance tests; verify `CompareEnvelopes` stays bit-exact while `schema.DecodeWire` tests validate YAML float handling. |
| **Unregistered Extension Proliferation in Real-World Configs** | Real Envoy deployments often use proprietary C++/Wasm/Go filters without public descriptors, reducing structural diff visibility for `any_raw` binary payloads. | Surface actionable `W6003`/`W6004` hints in `EquivalenceReport.Diagnostics` directing users to `--descriptor-set`, and ensure Tier-3 JSON `UnregisteredAnyOverlay` diffing remains first-class and lossless. |

### 8.2 Post-v1 Extension Hooks

1. **Envoy Behavioral Equivalence Mode (Beyond Protobuf Equivalence)**:
   - Optional v2 semantic normalization profile (e.g., `CompareOptions.SemanticProfile`) recognizing Envoy-specific behavioral equivalences such as deprecated field aliases (`Cluster.hosts` ↔ `Cluster.load_assignment`), Envoy-implicit defaults (omitted `lb_policy` ↔ `ROUND_ROBIN`), or route table shadowing analysis — kept strictly opt-in so core $\equiv_{\text{xDS}}$ remains pure protobuf equivalence.
2. **Differential Live-Envoy `/config_dump` Runtime Oracle**:
   - Spin up two ephemeral Envoy instances (or dry-run bootstraps) with original $x$ vs. round-tripped $C(D(x))$ and compare Envoy's own parsed `/config_dump` outputs via `internal/equiv`, providing an end-to-end behavioral proof directly against Envoy's C++ config loader.
3. **Continuous Fuzzing via OSS-Fuzz / ClusterFuzzLite**:
   - Export the four `test/fuzz` targets directly to ClusterFuzzLite / OSS-Fuzz with automated corpus minimization and GitHub issue filing for newly discovered crashes or round-trip violations.
4. **Automated Community Regression Corpus Ingestion**:
   - A CLI/CI scrubber tool that anonymizes community-reported Envoy `/config_dump` or Envoy Gateway / Istio YAML bugs (replacing hostnames, IPs, and secrets with deterministic placeholders) and adds them straight into `test/conformance/corpus/tier_c_real_world/` as permanent regression fixtures.
