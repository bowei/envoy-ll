# Gate 2 Independent Adversarial Challenge Report — Envoy Little Language (`ELL`)

**Verdict**: **`FAIL`** (7 blocking cross-component contradictions / round-trip invariant violations + 2 medium-high contract & fidelity defects)

**Scope Audited**:
- `.agents/teamwork/ORIGINAL_REQUEST.md`, `README`, `.agents/teamwork/orchestrator/SPEC.md`
- `docs/BUILD_PLAN.md`
- `docs/proposals/01-syntax-parser-formatter.md` through `docs/proposals/06-verification-conformance.md`

Every finding below is a reproducible, end-to-end failure trace across concrete Envoy xDS v3 inputs and exact component interfaces. No speculative wishlist items are included.

---

## Blocking Findings (Must Resolve Before Gate 2 PASS)

### B1. Mixed Static + Dynamic `/config_dump` (and `Bootstrap` in `resource-*`) Violates ADR-005 Invariant 1 ($C(D(x)) \equiv_{\text{xDS}} x$) and Breaks `ell diff`

- **Components / Citations**:
  - `docs/proposals/02-ir-schema-registry.md` §2.4.6 (lines 350–356): `DecodeWire(..., FormatConfigDump)` keeps static listeners/clusters/secrets nested inside `Bootstrap.static_resources` and emits dynamic resources as additional envelopes.
  - `docs/proposals/04-reverse-decompiler.md` §2.5.3 (line 285): `Decompile` promotes `Bootstrap.static_resources.{listeners, clusters, secrets}` to top-level `listener` / `cluster` / `secret` blocks alongside `bootstrap { ... }`.
  - `docs/proposals/03-forward-compiler.md` §2.4.1 (lines 207–215): In `resource-yaml` / `resource-json` mode, `Compile` emits `bootstrap`, `listener`, `cluster`, `secret`, `route_config`, and `endpoints` each as a **separate** standalone resource document (leaving `Bootstrap.static_resources` empty).
  - `docs/proposals/05-cli-tooling-ux.md` §2.3 (lines 208–209): `ell diff <ell> <config_dump>` compiles the `.ell` side to `FormatResourceYAML` whenever `wireEnvs` has more than a single `Bootstrap`.
  - `docs/proposals/06-verification-conformance.md` §2.4 (line 252) & §5.3.5 (line 606): Conformance verification for `FormatConfigDump` compiles `D(x)` back to `FormatResourceYAML` and runs `equiv.CompareEnvelopes(origEnvelopes, compiledEnvelopes)`.
- **Concrete Failure Trace**:
  1. Input: Realistic Envoy `/config_dump?include_eds` containing 1 static listener `L1` and 1 static cluster `C1` (in `Bootstrap.static_resources`) plus 1 dynamic route `R1` (in `RoutesConfigDump.dynamic_route_configs`).
  2. `origEnvelopes := schema.DecodeWire(dump, FormatConfigDump, ...)` produces **2 envelopes**:
     `[Bootstrap{static_resources: {listeners: [L1], clusters: [C1]}}, RouteConfiguration(R1)]`.
  3. `Decompile` produces:
     `bootstrap { ... }`, `listener "L1" { ... }`, `cluster "C1" { ... }`, `route_config "R1" { ... }`.
  4. `Compile(decompiled, Format: FormatResourceYAML)` produces **4 envelopes**:
     `[Bootstrap{static_resources: nil}, Listener(L1), Cluster(C1), RouteConfiguration(R1)]`.
  5. `equiv.CompareEnvelopes(origEnvelopes, compiledEnvelopes)` **fails** with `DiffMissingRight` on `[0].static_resources`, `DiffTypeChanged` on `[1]` (`RouteConfiguration` vs `Listener`), and `DiffMissingLeft` on `[2]` and `[3]`.
  - The exact same failure occurs for any `resource-yaml` / `resource-json` input containing a `Bootstrap` with `static_resources`, AND for `ell diff live.ell config_dump.json` (which falsely exits `3` on the exact file produced by `ell inspect`).
- **Required Resolution**:
  Lock one consistent envelope representation for mixed `Bootstrap` + resources across Proposals 02, 03, 04, 05, and 06 — e.g., either:
  - **(Option A — Recommended)**: In `FormatResource*`, when a `bootstrap` block is present alongside top-level `listener`/`cluster`/`secret` blocks, keep explicit distinction between static vs dynamic resources (e.g., `bootstrap { static_resources { ... } }` or a dedicated static-vs-dynamic representation), OR
  - **(Option B)**: Have `FormatConfigDump` projection flatten `Bootstrap` + static resources into the same canonical standalone envelope sequence `[Bootstrap(sans static_resources), Listener..., Cluster..., Secret..., RouteConfig..., Endpoints...]` as `FormatResource*`, AND ensure `Decompile` does not promote `Bootstrap.static_resources` out of `Bootstrap` when compiling back to `FormatResource*` unless `DecodeWire` flattens identically.

---

### B2. Split-Brain `/config_dump` Unpacking, Missing Inline-Static Deduplication & Unsorted Dynamic Envelopes Between `schema.DecodeWire` (02) and `decompiler` Stage 2 (04)

- **Components / Citations**:
  - `docs/proposals/02-ir-schema-registry.md` §2.4.6 (lines 348–357) & §3.4 (`W2004`, `I2002`, lines 1394, 1396).
  - `docs/proposals/04-reverse-decompiler.md` §2.3 (line 127), §2.4 (lines 145–196), §3.2 (`I4001`–`I4003`, `W4005`, `W4007`, `W4008`).
  - `docs/proposals/06-verification-conformance.md` §2.2 Rule 1 (line 105), §2.3 (line 215), §5.3.5 (line 606).
- **Concrete Failure Traces**:
  1. **Double-unpacking / dead Stage 2**: `schema.DecodeWire` (02) *already* unpacks `envoy.admin.v3.ConfigDump` into extracted resource envelopes, rebases `UnregisteredAnyOverlay` paths, and emits `W2004` (Warning) / `I2002`. Yet `decompiler` Stage 2 (04) expects raw `*adminv3.ConfigDump` envelopes after calling `schema.DecodeWire` in order to unpack sections, emit `I4001` (Info — conflicting severity/code with `W2004`), `I4002`, `I4003`, `W4007`, `W4008`, rebase `configs[i]...` overlay paths, and separate static vs dynamic resources. Stage 2 becomes unreachable dead code on all `Decompile` calls!
  2. **Duplicate inline static routes & endpoints in Proposal 02 (`E3004` trap on 100% static configs)**: Envoy's `/config_dump?include_eds` emits inline static `route_config`s and `load_assignment`s *both* inside `Bootstrap.static_resources` *and* in `RoutesConfigDump.static_route_configs` / `EndpointsConfigDump.static_endpoint_configs`. Proposal 04 §2.4.2 (lines 174, 178) tracks `seenInlineStatic` and structurally hashes unnamed static resources (line 173). Proposal 02 §2.4.6 (lines 351–355) omits `seenInlineStatic` and deduplicates only by `(kind, name)`. Thus even a 100% static `gateway.yaml` `/config_dump?include_eds` emits duplicate top-level `RouteConfiguration("local_routes")` and `ClusterLoadAssignment("backend_api")`, breaking recompile to `bootstrap-yaml` with `E3004`, and collapsing distinct unnamed static listeners (`name == ""`).
  3. **Dynamic resource order mismatch breaks `CompareEnvelopes` & `ell diff`**: Proposal 04 §2.4.4 (line 196) sorts dynamic resources lexicographically by kind+name, whereas Proposal 02 §2.4.6 preserves Envoy's raw hash-map iteration order, and Proposal 06 Rule 1 (line 105) compares envelopes in **exact slice order**. Thus `CompareEnvelopes(DecodeWire(dump), C(D(dump)))` and `ell diff dump.json live.ell` fail whenever Envoy's dynamic resource order is non-alphabetical.
- **Required Resolution**:
  Assign **single ownership** of `/config_dump` extraction, `seenInlineStatic` + unnamed structural deduplication, deterministic dynamic sorting, and overlay path rebasing to `internal/schema` (`DecodeWire` + a reusable `schema.ExtractConfigDump` helper invoked by `DecompileEnvelopes` when passed raw `*adminv3.ConfigDump`). Harmonize diagnostics (`W2004` vs `I4001`, `I2002` vs `I4002`, `W4005`, `W4007`) so there is one authoritative implementation used identically by `ell decompile`, `ell inspect`, `ell diff`, and `test/conformance`.

---

### B3. Proposal 01's EBNF Grammar Cannot Express `map<K, google.protobuf.Any>` (e.g., `typed_per_filter_config`, `metadata.typed_filter_metadata`) or Nested Blocks in Collections Inside Tier-2 `typed`, `--no-sugar`, or `raw {}`

- **Components / Citations**:
  - `docs/proposals/01-syntax-parser-formatter.md` §2.3 (lines 185–212): `Block` (`typed "..." {}`, `any "..." {}`, `any_raw "..." {}`, `unknown_fields {}`) is strictly an `Item`, NOT an `Expr`. `ObjectExpr` allows only `(IDENT | STRING) "=" Expr`; `ListExpr` allows only `Expr`.
  - `docs/proposals/03-forward-compiler.md` §2.5.3 (lines 342–348): `google.protobuf.Any` takes `typed`/`any`/`any_raw` blocks, while `fd.IsMap()` expects ELL `ObjectExpr` (`{ "key" = Expr }`).
  - `docs/proposals/04-reverse-decompiler.md` §2.5.2 (lines 273–277), §2.5.5 (lines 366–373), §2.6 (line 392): `--no-sugar` lifts all Envoy messages via `tier2_typed.go` using ELL object/map literals `{ ... }`.
- **Concrete Failure Trace**:
  1. Input: Any Envoy `RouteConfiguration` with `virtual_hosts[0].typed_per_filter_config["envoy.filters.http.cors"]` (type `map<string, google.protobuf.Any>`), or any `Listener`/`Cluster`/`Route` with `metadata.typed_filter_metadata` (type `map<string, google.protobuf.Any>`), decompiled with `--no-sugar` (or present inside any Tier-2 `typed` message or Tier-3 `raw {}` block).
  2. Attempting to write:
     ```ell
     typed_per_filter_config = {
       "envoy.filters.http.cors" = typed "envoy.extensions.filters.http.cors.v3.CorsPolicy" { ... }
     }
     ```
     is a **hard syntax error (`E1017`)** under Proposal 01's EBNF (`parseExpr` returns `IdentExpr("typed")`, then chokes on the following string token).
  3. The exact same grammatical impossibility occurs for:
     - `map<K, Message>` whose value message contains a nested `google.protobuf.Any` or `unknown_fields {}`;
     - `repeated google.protobuf.Any` (e.g., `ConfigDump.configs` or custom filters) or `repeated Message` emitted as `ListExpr` `[ { ... } ]` containing nested `Any` or `unknown_fields {}`.
- **Required Resolution**:
  Lock a concrete, uniform Tier-2/Tier-3 block syntax for protobuf maps and repeated messages/Anys across Proposals 01, 03, and 04 — e.g., using Proposal 01's **existing** LL(1) labeled-block syntax without breaking LL(1):
  - Map entries with message/`Any` values (or all maps in Tier-2/Tier-3): `<field_name> "<key>" { ... }` (e.g., `typed_per_filter_config "envoy.filters.http.cors" { typed "envoy.extensions.filters.http.cors.v3.CorsPolicy" { ... } }`, which already parses cleanly as `IDENT STRING "{" Item* "}"` in Proposal 01!).
  - Repeated messages / `repeated google.protobuf.Any`: repeated `<field_name> { ... }` child blocks (e.g., `configs { typed "..." { ... } }`), reserving `ListExpr` `[...]` strictly for scalar/enum/duration/Struct values.

---

### B4. Flattened Multi-Message Tier-1 Blocks (`tls`, `endpoint`, `locality`, `header`, `bootstrap`) Have Only One `Passthrough`, Causing Inevitable `E3008` / `E3009` Round-Trip Failures

- **Components / Citations**:
  - `docs/proposals/02-ir-schema-registry.md` §3.3.2: `TlsContextSpec` (lines 921–936), `EndpointSpec` (lines 1334–1342), `LocalityEndpointsSpec` (lines 1323–1332), `HeaderValueOptionSpec` (lines 789–797), and `BootstrapNode` (lines 809–818) each embed only a **single** `Passthrough`.
  - `docs/proposals/03-forward-compiler.md` §2.5.4 (lines 355–360) & §5.2 (lines 803–807): `raw {}` enforces atomic field-level ownership (`E3008` if field is already populated by Tier-1 sugar) and descriptor membership (`E3009` if field is absent from the outer proto message).
  - `docs/proposals/04-reverse-decompiler.md` §2.5.1 (lines 226–262), §2.5.3 (lines 285, 288, 293), §5.1 (line 840): claims `E3008` is impossible because `Consumed ∩ Residual = ∅`.
- **Concrete Failure Traces**:
  1. **`tls { ... }` flattens 3 protos** (`DownstreamTlsContext`/`UpstreamTlsContext` + `CommonTlsContext` + `TlsParameters`):
     - Input: `DownstreamTlsContext` with `common_tls_context.tls_certificates` (Tier-1 `certificate {}`) AND `common_tls_context.key_log` (or `common_tls_context.tls_params.ecdh_curves` — both real Envoy v3 fields unmodeled in `TlsContextSpec`).
     - Proposal 03 §5.2 (line 804) binds `tls { raw { ... } }` to `DownstreamTlsContext` (`ocsp_staple_policy`).
     - Placing `key_log` in `tls { raw { key_log { ... } } }` fails with **`E3009`** (`key_log` is on `CommonTlsContext`, not `DownstreamTlsContext`).
     - Placing `common_tls_context { key_log { ... } }` in `tls { raw { ... } }` fails with **`E3008`** (`common_tls_context` was already populated by Tier-1 `certificate {}`).
  2. **`endpoint "<addr>" { ... }` flattens 2 protos** (`LbEndpoint` + `Endpoint`):
     - Input: `LbEndpoint` with `endpoint.address` + `endpoint.health_check_config` (or `endpoint.additional_addresses`). Putting `health_check_config` in `endpoint`'s `raw {}` triggers `E3009` on `LbEndpoint`; putting `endpoint { health_check_config { ... } }` triggers `E3008`.
  3. **`header "<key>" { ... }` flattens 2 protos** (`HeaderValueOption` + `HeaderValue`):
     - Proposal 04 §2.5.3 (line 293) explicitly falls back from `add`/`set` to `header "<key>" { ... }` when `header.raw_value` is non-empty, yet `HeaderValueOptionSpec` has no `RawValue` field and `raw {}` targets `HeaderValueOption` (`E3009` for `raw_value`, `E3008` for `header`).
  4. **`bootstrap { raw { static_resources { ... } } }`**:
     - Proposal 04 §2.5.3 (line 285) says unmodeled fields on `Bootstrap.static_resources` are preserved in `bootstrap { raw { ... } }`. If `static_resources` also has any top-level `listener`/`cluster`/`secret`, Proposal 03 §5.2 atomic field collision rejects `bootstrap { raw { static_resources { ... } } }` with **`E3008`**.
- **Required Resolution**:
  For every Tier-1 construct that flattens multiple nested protobuf messages (`tls`, `endpoint`, `locality`, `header`, `bootstrap`/`static_resources`, `listener_filter`, `http_filter`, `access_log`), either:
  - **(A)** Strengthen Proposal 04's Tier-1 safety guard so that any unmodeled or unknown field on a flattened inner protobuf message automatically falls back to Tier-2 `typed` for that sub-construct (e.g., `transport_socket "envoy.transport_sockets.tls" { typed "...DownstreamTlsContext" { ... } }`), OR
  - **(B)** Expose explicit nested `Passthrough` / sub-blocks (e.g., `common_tls_context` / `tls_params` inside `tls`, `raw_value` on `HeaderValueOptionSpec`, `health_check_config` on `EndpointSpec`, `StaticResourcesPassthrough` on `BootstrapNode`).

---

### B5. Unregistered `any_raw` Round-Trip Breaks `ell diff`, `ell check`, and `test/conformance` Because `compiler.Compile` Always Emits `E3012`

- **Components / Citations**:
  - `docs/proposals/03-forward-compiler.md` §2.6.3 (lines 414–415), §3.1 (`CompileOptions`, lines 444–451), §3.2 (`E3012`, line 491).
  - `docs/proposals/04-reverse-decompiler.md` §5.2 (line 862).
  - `docs/proposals/05-cli-tooling-ux.md` §2.3 (`ell check` line 166, `ell diff` lines 212–216), §2.4.2 (line 298).
  - `docs/proposals/06-verification-conformance.md` §2.4 (lines 240, 273), §7.3 (line 677).
- **Concrete Failure Trace**:
  1. `ell inspect --xds-server cp:18000 --node-id n1 -o live.ell` fetches a live ADS snapshot containing an unregistered binary `Any` and decompiles it cleanly to `any_raw "<type_url>" { value_base64 = "..." }` (`W4004`, exit `0`).
  2. Now run `ell diff live.ell live.ell` (or `ell diff live.ell expected.ell`), `ell check live.ell`, or `test/conformance` C-1a on a Tier-A `any_raw` fixture.
  3. All three call `compiler.Compile(ctx, files, opts)` with one of the 6 JSON/YAML `WireFormat`s (`CompileOptions` has NO `SkipEncode` / `EnvelopesOnly` mode).
  4. Proposal 03 §2.6.3 unconditionally runs Pass 4's unregistered `any_raw` guard and emits **`SeverityError` `E3012`**, aborting `ell diff`, `ell check`, and `test/conformance` with exit `1` — even though `equiv.CompareEnvelopes` (Rule 8 Case C) and `CompileResult.Envelopes` explicitly support unregistered binary `any_raw`!
- **Required Resolution**:
  Add `SkipEncode bool` (or `FormatEnvelopesOnly`) to `compiler.CompileOptions` (or separate wire emission from envelope compilation), and have `ell diff`, `ell check` (when `--validate-envoy` is false), and `test/conformance` binary-envelope tests compile to `Envelopes` without triggering `E3012`, reserving `E3012` strictly for callers actually serializing to JSON/YAML (`ell compile` / `ell check --validate-envoy`).

---

### B6. `DecodeWire` Schema-Blind `"@type"` Walk, `ProtoPath` Mismatches & Missing `FormatResource*` Root `"@type"` Break Nested `UnregisteredAnyOverlay` Round-Trips

- **Components / Citations**:
  - `docs/proposals/02-ir-schema-registry.md` §2.4.2 (line 233), §2.4.4 (lines 267–278), §2.4.5 (lines 309–327), §3.4 (`W2001`, line 1391).
  - `docs/proposals/06-verification-conformance.md` §2.2 Rule 1 (lines 106, 110), Rule 8 (lines 167–170), §3.2 (lines 387–388).
- **Concrete Failure Traces**:
  1. **Schema-blind `DecodeWire` Step 3 (Proposal 02 lines 267–278)**: Walking raw `jNode` without `protoreflect.MessageDescriptor` guidance causes three distinct breakages:
     - **False positive in `google.protobuf.Struct` / `TypedStruct.value`**: Any JSON object inside `Node.metadata`, `filter_metadata`, or `xds.type.v3.TypedStruct.value` containing a `"@type"` key is misclassified as an unregistered `google.protobuf.Any`, mutated to `google.protobuf.Empty`, and fails Step 5 placeholder swap.
     - **Wrong `ProtoPath` on `map<string, Any>`** (e.g., `typed_per_filter_config["acme.filters.http.audit"]`): Without knowing the field is a protobuf map, raw JSON traversal builds dot-separated `.acme.filters.http.audit` instead of `["acme.filters.http.audit"]` → fails Step 5, Component 4 `overlayIndex` (`E4099`), and Component 6 (`E6004`).
     - **`camelCase` input YAML/JSON (`W2001`)**: An input using `staticResources...httpFilters[1].typedConfig` with an unregistered `Any` records a `camelCase` `ProtoPath`, which mismatches `protoreflect`'s canonical `snake_case` paths in Step 5, Component 4, and Component 6.
  2. **Multi-envelope `ProtoPath` prefix mismatch in `equiv` (Proposal 06)**: Rule 1 (line 106) prefixes paths with `[i].` when `len(envelopes) > 1`, while Rule 8 (line 170) looks up `leftOverlays[P]` against envelope-relative `overlay.ProtoPath` (which has NO `[i].` prefix) → triggers `E6004` orphaned overlay on every multi-resource `UnregisteredAnyOverlay`.
  3. **Map int/bool key `ProtoPath` mismatch (02 vs 06)**: Proposal 02 §2.4.2 (line 233) specifies `["404"]` (`quoted_json_string` for all map keys), whereas Proposal 06 §3.2 (line 388) specifies unquoted `[404]` for int/bool map keys → breaks overlay lookup on `map<uint32/int32/bool, Any>`.
  4. **`EncodeWire` omits root `"@type"` on `FormatResourceYAML` / `FormatResourceJSON` (Proposal 02 lines 309–327)**: `protojson.Marshal(msgToMarshal)` does NOT emit `"@type"` on root messages (only on `anypb.Any`). Consequently, standalone `typed` resources (e.g., `Buffer`, `ScopedRouteConfiguration`) and minimal `Listener`/`Cluster`/`Secret` resources emitted to `FormatResource*` lose their type identity and fail `DecodeWire(..., FormatResource* / FormatAuto)` with `E2013`.
- **Required Resolution**:
  1. Make `DecodeWire` Step 3 **descriptor-guided** (track current `protoreflect.MessageDescriptor` from the root message; only extract `"@type"` when the current field descriptor is `google.protobuf.Any`, NEVER inside `google.protobuf.Struct`; canonicalize `camelCase` JSON keys to `fd.Name()` `snake_case`; format map keys with the exact canonical bracket grammar).
  2. In Proposal 06 `equiv`, separate `displayPath` (`[i].<relPath>`) from `envelopeRelPath` (`<relPath>`) for `UnregisteredAnyOverlay` lookup, and align int/bool map key `ProtoPath` formatting between Proposals 02 and 06 (recommended: always `["<key>"]` per Proposal 02 to stay unambiguous with repeated indices `[0]`).
  3. In Proposal 02 `EncodeWire`, emit `"@type": "type.googleapis.com/<full_name>"` as the first key of each document in `FormatResourceYAML` / `FormatResourceJSON` (or specify exact `@type` stripping on `DecodeWire` for standalone resources) so `FormatResource*` round-trips losslessly for every Envoy v3 type.

---

### B7. Direct Contradiction on `--merge-comments` Orphaned Comment Behavior (Proposal 01 vs Proposal 05)

- **Components / Citations**:
  - `docs/proposals/01-syntax-parser-formatter.md` §2.8 step 4 (line 335) & §7.1 (line 843): *"Comments whose structural path no longer exists in `target` (e.g., a deleted cluster or route) are **cleanly omitted** rather than misattached to unrelated blocks."*
  - `docs/proposals/05-cli-tooling-ux.md` §2.3 step 3 (line 180), §3.5 (`W5002`, line 629), §5.2 (line 778), §6.1 (line 790): Requires `syntax.MergeComments` to **preserve** unmatched comments at `mergedCST.EOFTrivia` with an unmatched-comment marker, and emits `W5002` reporting `"N comment(s) from <file> had no matching block/attribute ... and were preserved at end of file"`.
- **Required Resolution**:
  Align Proposals 01 and 05 on one contract (either Proposal 01 appends unmatched comments to `EOFTrivia` under an explicit `# --- Unmatched comments from <file> ---` section or returns/marks them so Proposal 05's `W5002` is truthful, OR Proposal 05 updates `W5002` to report omitted comments).

---

## Medium-High Contract & Fidelity Findings

### M1. Proto3 Zero-Value Enum Presence Contradiction in Canonical `gateway.ell` Walkthrough (`lb_policy = ROUND_ROBIN`, `append_action: APPEND_IF_EXISTS_OR_ADD`)

- **Components / Citations**:
  - `SPEC.md` ADR-002 (line 40: `EmitUnpopulated: false`) & ADR-005 Invariant 4 (line 119: omit non-optional proto3 default zero scalars/enums).
  - `docs/BUILD_PLAN.md` §5.2 (lines 601, 625) & `docs/proposals/03-forward-compiler.md` §4.4 (lines 724, 748): show `append_action: APPEND_IF_EXISTS_OR_ADD` and `lb_policy: ROUND_ROBIN` emitted in compiled YAML.
  - `docs/proposals/04-reverse-decompiler.md` §4.2 (line 773): claims `gateway.yaml` decompiles byte-for-byte back to `gateway.ell` including `lb_policy = ROUND_ROBIN`.
- **Concrete Trace**:
  - In Envoy v3, `Cluster.lb_policy = ROUND_ROBIN` (`0`) and `HeaderValueOption.append_action = APPEND_IF_EXISTS_OR_ADD` (`0`) are non-optional proto3 enum zero values (`fd.HasPresence() == false`).
  - Under `protojson.MarshalOptions{EmitUnpopulated: false}`, neither field is emitted in YAML/JSON.
  - Worse, on `Decompile`, `ft.msg.Range(...)` skips `Cluster.lb_policy` when it is `0` (`ROUND_ROBIN`). Following Invariant 4, `D(C(gateway.ell))` omits `lb_policy = ROUND_ROBIN` (breaking the claim that `gateway.yaml` decompiles byte-for-byte to `gateway.ell` unless `gateway.ell` uses a non-zero `lb_policy` like `LEAST_REQUEST` or `Decompile` documents an explicit rule).
- **Required Resolution**:
  Fix the canonical YAML snippets in `BUILD_PLAN.md` and Proposal 03 (removing `append_action: APPEND_IF_EXISTS_OR_ADD` and `lb_policy: ROUND_ROBIN` under `EmitUnpopulated: false`), and either change `gateway.ell` to `lb_policy = LEAST_REQUEST` (non-zero enum `1`) or explicitly omit `lb_policy` from canonical `Decompile` output of `ROUND_ROBIN` in Proposal 04 §4.2.

### M2. Cross-Component Data Contract & Interface Seams Requiring Alignment

1. **`internal/ir` Struct & Field Name Drift (02 vs 03)**:
   - Proposal 02 §3.3.2 owns `internal/ir` (`ListenerFilterSpec.{ShortName, HasEmptyConfig}`, `TransportSocketSpec{TLS: *TlsContextSpec}`, `ForwardActionSpec`, `HeaderMutationsSpec.Options`, `HttpFilterSpec.{ShortName, FilterName, HasEmptyConfig, Raw}`, `ClusterSpec.{DiscoveryType, LbPolicy}`, `CircuitBreakersSpec.Thresholds`).
   - Proposal 03 §2.3.3 (line 170), §2.5.2 (line 288), and §4.1 (lines 528–600) reference non-existent types/fields (`DownstreamTlsContextSpec`, `UpstreamTlsContextSpec`, `RouteActionSpec`, `HeaderMutation`, `HTTPFilterSpec.{Shorthand, EmptyConfig, RawExt}`, `ClusterSpec.{Type, LBPolicy}`, `CircuitBreakersSpec.Default`).
2. **`UnknownField.Data` Framing Convention Undefined in Owner Package (02 vs 03 vs 04)**:
   - Proposal 03 §2.5.4 (line 383) assumes `uf.Data` strips the varint length prefix for `wire_type == 2` (calling `protowire.AppendBytes`) and states in §6.1 (line 839) that Component 2 owns the `UnknownField.Data` convention; Proposal 03 §2.3.3 (line 189) also allows standalone `wire_type = 4` (`EndGroup`).
   - Proposal 02 §3.3.2 (lines 618–622) defines `UnknownField{Number, WireType, Data}` with zero framing specification, while Proposal 04 §2.5.1 (line 269) cites `protowire.ConsumeField` (whose raw slice retains the length prefix for `wire_type == 2` and pairs `StartGroup`/`EndGroup` into a single `wire_type == 3` entry). Without locking exact `Data` framing in Proposal 02, `wire_type == 2` unknown fields risk double-length-prefixing on round-trip.
3. **`equiv` Diagnostics & Exit-Code Seam (06 vs 05)**:
   - `equiv.CompareEnvelopes` returns `(*EquivalenceReport, error)` with no `[]diag.Diagnostic`, and `DiffEntry` has no `Code`/`Hint` fields. Yet Proposal 06 §2.2 Rule 8 Case D (line 188) emits `DiffTypeChanged` *with* `E6003` while §3.3 (line 402) defines `E6003` as an operational `*EquivError`, and `W6001`–`W6003` (lines 409–411) have no diagnostic carrier. Additionally, Proposal 05 §2.2 (line 118) lists `E1xxx`–`E4xxx` for exit code `1`, omitting `E6xxx`.
4. **Envelope Order in `xds-snapshot-*`, Custom `TypeURL` Prefixes & `RawJSON` 64-bit Parsing (02 / 03 / 04 / 06)**:
   - Proposal 03 must specify that `CompileResult.Envelopes` in `xds-snapshot-*` mode are ordered canonically (`listeners`, `routes`, `clusters`, `endpoints`, `secrets`) to match `schema.DecodeWire` (02) and `equiv.CompareEnvelopes` exact slice-order comparison (06 Rule 1) even if an `.ell` file declares `cluster` before `listener`.
   - Proposal 03 §2.5.1 (line 261) forces `"type.googleapis.com/<full_name>"`, conflicting with Proposal 06 §2.2 Rule 8 (line 168) which preserves non-default type URL domains (e.g. `type.envoyproxy.io/...`) verbatim.
   - Proposal 04 (`tier2_typed.go` lifting `UnregisteredAnyOverlay.RawJSON`) should explicitly require `json.Decoder.UseNumber()` + `int64`/`uint64` parsing (matching Proposal 02 and Proposal 06) so `uint64 > 2^53` inside Tier-3 `any {}` does not lose precision on decompile.

---

## Summary of Probes Verified Clean

- **Durations**: Overflow-free `(Seconds int64, Nanos int32)` representation and canonical formatting (`0s`, `Nh`/`Nm`/`Ns`, `Nms`/`Nus`/`Nns`, stripped `1.5s`, negative prefix `-`) align cleanly across Proposals 01, 02, 03, 04, and 06.
- **Byte Sizes**: `IsByteSizeField` `_kb`/`_mb`/`_gb` exclusion (`max_request_headers_kb`), `_bytes`/`_byte_size` + curated table, exact-multiple-of-1024 `KiB`/`MiB`/`GiB` emission, and `PreserveByteUnits` toggle align cleanly across Proposals 01–04.
- **`retry_on`**: Lossless list-vs-raw-string guard (`strings.Join(parts, ",") == raw` with trimmed non-empty tokens) aligns cleanly across Proposals 02–04.
- **Proto3 Wrappers & Empty Submessages**: Pointer-based wrapper zero/false (`use_remote_address = false`, `max_connections = 0`) and empty submessage presence (`tls_inspector {}`, `router {}`, `http {}`) align cleanly across Proposals 01–04 and 06.
- **`ell compile --validate-envoy` with `xds-snapshot-yaml`**: Consistently rejected pre-spawn with `E5201` and exit code `2` across Proposal 05 and `BUILD_PLAN.md`.
