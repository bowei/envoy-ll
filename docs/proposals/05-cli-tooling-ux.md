# Proposal 05: CLI Tooling, Live Envoy / xDS Integration & Developer UX

> **Component**: Component 5 — CLI Tooling, Live Envoy / xDS Integration & Developer UX
> **Go Packages**: `cmd/ell`, `internal/cli`, `internal/envoyio`
> **Module Path**: `github.com/envoy-little-lang/ell`
> **Status**: Design Proposal (v1)

---

## 1. Overview, Responsibilities & Non-Goals

Component 5 is the top-level orchestration, developer experience, and live-Envoy I/O layer of the Envoy Little Language (`ELL`) toolchain. It binds the language frontend ([Component 1](01-syntax-parser-formatter.md)), schema & IR engine ([Component 2](02-ir-schema-registry.md)), forward compiler ([Component 3](03-forward-compiler.md)), reverse decompiler ([Component 4](04-reverse-decompiler.md)), and semantic equivalence checker ([Component 6](06-verification-conformance.md)) behind a single, fast, statically linked Go CLI binary (`ell`).

### 1.1 Owned Go Packages

| Package | Responsibility |
|---|---|
| `cmd/ell` | Minimal binary entrypoint (`main.go`): signal-aware `context.Context` setup (`SIGINT`/`SIGTERM`), version build metadata (`ldflags`), delegating immediately to `cli.Run` and `os.Exit(code)`. |
| `internal/cli` | Subcommand routing (`compile`, `decompile`, `fmt`, `check`, `diff`, `inspect`, `schema`, `version`), flag parsing & validation, stdin/stdout and atomic file I/O, deterministic exit-code mapping (`0`–`4`), diagnostic renderers (`text`, `json`, `sarif` v2.1.0), `--descriptor-set` registry initialization, `--merge-comments` orchestration, and `ell diff` / `ell schema` presentation. |
| `internal/envoyio` | All out-of-process and network interactions with Envoy: (1) HTTP/HTTPS Envoy Admin `/config_dump` client, (2) gRPC v3 SotW ADS (`AggregatedDiscoveryService`) snapshot collector, and (3) `envoy --mode validate` subprocess validator with stderr diagnostic extraction and temp-file lifecycle management. |

### 1.2 Core Responsibilities

1. **Unified CLI Surface**: Expose the 8 canonical `ell` subcommands (`compile`, `decompile`, `fmt`, `check`, `diff`, `inspect`, `schema`, `version`) with consistent UNIX stdin/stdout (`-` / omitted path), `-o`, atomic `-w`, and deterministic exit codes (`0`–`4`).
2. **Actionable Multi-Format Diagnostics**: Render `[]diag.Diagnostic` from every pipeline stage to `stderr` in human-readable `text` (with source excerpts, caret spans, proto paths, hints, and `NO_COLOR`/TTY-aware ANSI styling), machine-readable `json`, or CI-native `sarif` v2.1.0 (GitHub Code Scanning compatible).
3. **Live Envoy & xDS Control-Plane Integration (`internal/envoyio`)**:
   - Pull live active/static configurations from an Envoy Admin endpoint (`/config_dump` and `/config_dump?include_eds`).
   - Connect to an xDS v3 SotW ADS gRPC control plane (`StreamAggregatedResources`), traverse resource dependencies (CDS → EDS → LDS → RDS → SDS), and assemble a canonical `[]*schema.XDSMessage` snapshot for decompilation.
   - Invoke an external `envoy --mode validate` binary to verify compiled Bootstrap configurations against real Envoy runtime validation.
4. **Developer Round-Trip Workflows**:
   - Orchestrate `ell decompile --merge-comments <existing.ell>` so human comments survive xDS regeneration without polluting Envoy protos.
   - Orchestrate `ell diff <left> <right>` across all format pairs (`.ell` vs `.ell`, `.ell` vs Bootstrap/Resource/Snapshot YAML/JSON or `/config_dump`, YAML vs JSON).
   - Expose schema discoverability via `ell schema list` and `ell schema describe`.

### 1.3 Explicit Non-Goals (Delegated to Sibling Components)

- **Lexing, Parsing, CST Formatting, or Comment-Matching Heuristics**: Owned exclusively by `internal/syntax` ([Component 1](01-syntax-parser-formatter.md)). `internal/cli` invokes `syntax.Parse`, `syntax.Format`, `syntax.FormatSource`, and `syntax.MergeComments` rather than re-implementing grammar or AST walks.
- **Protobuf Reflection, Descriptor Registration, or YAML/JSON Wire Codecs**: Owned exclusively by `internal/schema` ([Component 2](02-ir-schema-registry.md)). `internal/cli` passes `--descriptor-set` paths to `schema.NewRegistry` and never manipulates raw `protojson` or `yaml.v3` ASTs directly.
- **ELL Semantic Analysis, Tier-1 Desugaring, or Static PGV Validation**: Owned exclusively by `internal/compiler` ([Component 3](03-forward-compiler.md)).
- **xDS Lifting, `/config_dump` Extraction/Deduplication, or Tier-1 Pattern Recognition**: Owned exclusively by `internal/decompiler` ([Component 4](04-reverse-decompiler.md)) and `internal/schema`.
- **Semantic Equivalence Comparison Algorithms**: Owned exclusively by `internal/equiv` ([Component 6](06-verification-conformance.md)).
- **Delta xDS (`DeltaAggregatedResources`), Language Server (`ell lsp`), and Live Control-Plane Serving (`ell watch`)**: Explicitly deferred beyond v1 (see §8).

---

## 2. Architecture & Internal Design

### 2.1 High-Level Package & Data Flow Diagram

```
                        +----------------------------------+
                        |           cmd/ell/main.go        |
                        | (signal ctx, ldflags, os.Exit)   |
                        +----------------+-----------------+
                                         |
                                         v
+---------------------------------------------------------------------------------+
|                                 internal/cli                                    |
|                                                                                 |
|  +------------------+   +-------------------+   +----------------------------+  |
|  | Command Router & |-->| Flag Validation & |-->| Subcommand Orchestrators   |  |
|  | Global Options   |   | Registry Loader   |   | compile | decompile | fmt  |  |
|  +------------------+   | (--descriptor-set)|   | check   | diff      | ...  |  |
|                         +-------------------+   +------+---------+-----------+  |
|                                                        |         |              |
|  +------------------+   +-------------------+          |         |              |
|  | Atomic File I/O  |<--| Output Writers    |<---------+         |              |
|  | (stdin / -o / -w)|   | (stdout / files)  |                    |              |
|  +------------------+   +-------------------+                    |              |
|                                                                  v              |
|  +------------------------------------------+   +----------------------------+  |
|  | Diagnostic Renderers (stderr)            |   | Exit-Code Precedence       |  |
|  | text (snippets+ANSI) | json | sarif 2.1  |   | Mapper (0 / 1 / 2 / 3 / 4) |  |
|  +------------------------------------------+   +----------------------------+  |
+--------+-----------------+-----------------+-----------------+------------------+
         |                 |                 |                 |
         v                 v                 v                 v
  +-------------+   +-------------+   +-------------+   +-------------------------+
  | internal/   |   | internal/   |   | internal/   |   |   internal/envoyio      |
  | syntax      |   | compiler    |   | equiv       |   |  +-------------------+  |
  | schema      |   | decompiler  |   |             |   |  | AdminClient (HTTP)|  |
  | diag        |   +-------------+   +-------------+   |  | ADSClient  (gRPC) |  |
  +-------------+                                       |  | EnvoyValidator    |  |
                                                        |  | (exec subprocess) |  |
                                                        |  +-------------------+  |
                                                        +-------------------------+
```

### 2.2 `cmd/ell` & `internal/cli` Design

#### Command Dispatch & Dependency Injection
`cmd/ell/main.go` performs zero business logic. It constructs a signal-cancelled context (`signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)`) and invokes `cli.Run(ctx, os.Args[1:], cli.DefaultIO())`.

All state (streams, TTY detection, environment lookup, clock, and `envoyio` client factories) is injected via `cli.IO`. This eliminates global mutable flags/state, guarantees deterministic parallel tests, and allows Component 6's end-to-end test suite to drive `ell` in-process at sub-millisecond speed.

For flag parsing, `internal/cli` uses Go's standard `flag.FlagSet` (with a lightweight POSIX-friendly wrapper that allows flags both before and after positional file arguments and supports repeatable flags such as `--descriptor-set a.pb --descriptor-set b.pb`, while rejecting unknown flags cleanly with `E5001` and exit code `2`). Avoiding heavy third-party CLI frameworks keeps cold startup latency well below 50ms and keeps binary size compact.

#### Stdin/Stdout & Atomic File I/O
- **Input resolution**:
  - Across `compile`, `decompile`, `fmt`, and `check`, omitting file arguments or passing `-` reads from `io.Stdin` using the virtual diagnostic filename `"<stdin>"`.
  - Passing `-` more than once in multi-file commands (`compile`, `fmt`, `check`) or passing `-` for both sides of `ell diff - -` fails immediately with `E5002` (exit code `2`).
  - Passing `-w` with stdin on `ell fmt` fails with `E5006` (exit code `2`).
  - Input reads are bounded by a configurable safety limit (default 64 MiB for local files/stdin; 128 MiB for `/config_dump`) to prevent accidental OOM if a user pipes an unrelated binary stream.
- **Output & atomic writes**:
  - When `-o` is omitted, payload output goes exclusively to `stdout`; all diagnostics, `--stats` summaries, and warnings go strictly to `stderr` so UNIX pipelines (`ell compile gw.ell | kubectl ...` or `ell inspect --admin-url ... | ell diff - gw.ell`) remain corruption-free.
  - When `-o <path>` or `ell fmt -w` writes to disk, `atomicWriteFile(path, data, defaultPerm)`:
    1. Stats `<path>` if it already exists to preserve its file permissions (fallback `0644`); rejects writing to a directory (`E5010`).
    2. Creates a hidden temporary file in `filepath.Dir(path)` (`os.CreateTemp(dir, ".ell-tmp-*")`) so the subsequent rename stays on the same filesystem mount (atomic POSIX `rename(2)`).
    3. Writes all bytes, sets permissions (`Chmod`), calls `Sync()`, closes the descriptor, and atomically calls `os.Rename(tmpPath, path)`.
    4. Removes `tmpPath` on any failure path so partial files are never left behind and existing targets are never truncated.
  - `ell fmt -w` skips the write entirely if `bytes.Equal(original, formatted)` to avoid unnecessary inode/mtime churn for incremental build systems.

#### Deterministic Exit-Code Precedence
Every command returns an internal `runOutcome` containing diagnostics, a check/diff mismatch boolean, and error classes. A single central `classifyExitCode` function resolves the final exit code using strict priority:

1. **Exit `2` (CLI Usage / Local I/O Error)**: Unknown flag, invalid flag value, mutually exclusive flags (`-w` + `--check`, `--admin-url` + `--xds-server`), `--validate-envoy` with non-bootstrap format (`E5201`), unreadable input file, unwritable output path, or unreadable `--descriptor-set` / `--merge-comments` file (`E5001`–`E5008`, `E5010`–`E5011`).
2. **Exit `4` (Live Envoy / External Runner Failure)**: Admin HTTP connection/status/timeout failure (`E5101`–`E5104`), ADS gRPC dial/stream/timeout failure (`E5105`–`E5106`), or `envoy --mode validate` execution failure — binary not found (`E5202`), timeout (`E5204`), or signal crash (`E5205`).
3. **Exit `1` (Language / Schema / Compilation / Decompilation / Validation / Equivalence Error)**: Any diagnostic with `SeverityError` from `E1xxx`–`E4xxx` or `E6xxx` (`*equiv.EquivError`), invalid `--descriptor-set` (`E5009`), invalid `--merge-comments` ELL file (`E5012`), unknown `ell schema describe` type (`E5013`), live Envoy config rejection (`E5203`), or any `SeverityWarning` promoted to error under `--strict`.
4. **Exit `3` (Check / Diff Mismatch)**: `ell fmt --check` found one or more unformatted files (with zero syntax errors), OR `ell diff` completed cleanly with `!report.Equivalent`.
5. **Exit `0` (Success)**: Operation succeeded with zero errors (warnings/info allowed unless `--strict`).

#### Descriptor Set Loading (`--descriptor-set`)
Commands accepting `--descriptor-set <path>` (repeatable) construct a shared `*schema.SchemaRegistry` via:
```go
reg, err := schema.NewRegistry(schema.RegistryOptions{
    DescriptorSetPaths: descriptorSetPaths,
})
```
Missing/unreadable descriptor files map to `E5008` (exit `2`); corrupt protobuf `FileDescriptorSet` payloads or descriptor registration conflicts map to `E2xxx` / `E5009` (exit `1`).

#### Diagnostic Renderers (`text`, `json`, `sarif`)
All diagnostics flow through a `DiagnosticRenderer` interface backed by a `SourceCache` (mapping `Span.File` → raw source lines already loaded during the command, avoiding duplicate disk reads):

1. **`text` Renderer (default)**:
   - Emits Rust/Clang-style anchored diagnostics to `stderr`:
     ```text
     error[E3008]: raw field "connect_timeout" collides with Tier-1 attribute on cluster "backend_api"
       --> gateway.ell:147:5
        |
     147|     connect_timeout = "5s"
        |     ^^^^^^^^^^^^^^^ collides with connect_timeout set at line 104
        |
        = proto: static_resources.clusters[0].connect_timeout
        = hint: remove "connect_timeout" from raw {} and edit the Tier-1 attribute instead
     ```
   - **Color auto-detection**: ANSI colors are enabled only when `io.StderrIsTTY` is true AND `NO_COLOR` is unset/empty AND `TERM != "dumb"` (overridable via `--color=auto|always|never`).
   - **Zero-span diagnostics**: When `diag.Span.Start.Line == 0` (e.g., xDS proto-only or live Envoy errors), omits the source snippet gutter and displays `= proto: <ProtoPath>` and `= hint: <Hint>` cleanly.
   - **Multi-line spans**: Underlines from `Start.Column` through end-of-line on `Start.Line` with a trailing `... (ends at line N:M)` annotation rather than flooding the terminal with dozens of lines.
   - **Sorting & deduplication**: Diagnostics are stably sorted by `(Span.File, Span.Start.Offset, Severity, Code)` before rendering so parallel or multi-file outputs are deterministic.

2. **`json` Renderer (`--diag-format json`)**:
   - Emits a single newline-terminated JSON object to `stderr` conforming to the schema in §3.4, enabling structured parsing by IDEs, pre-commit hooks, and wrappers.

3. **`sarif` Renderer (`--diag-format sarif`)**:
   - Emits a schema-valid **SARIF v2.1.0** (`$schema: https://json.schemastore.org/sarif-2.1.0.json`) JSON document to `stderr`.
   - Populates `runs[0].tool.driver` (`name: "ell"`, `semanticVersion`, `rules[]` deduplicated by diagnostic code with short descriptions).
   - Maps `SeverityError → "error"`, `SeverityWarning → "warning"`, `SeverityInfo → "note"`.
   - Converts `Span` into `physicalLocation.artifactLocation.uri` (relative POSIX path) and `region.{startLine, startColumn, endLine, endColumn}`, placing `ProtoPath` and `Hint` in `result.properties`.

### 2.3 Subcommand Orchestration Flows

#### `ell compile` & `ell check`
1. Validate flags; if `--validate-envoy` is set and `--format` is not `bootstrap-yaml` or `bootstrap-json`, abort immediately with `E5201` (exit `2`).
2. Load `schema.SchemaRegistry` with any `--descriptor-set` files.
3. Read all input files (or stdin) into `SourceCache`; parse each via `syntax.Parse(path, src)`. Collect all `E1xxx` diagnostics across all files before stopping (multi-file error reporting).
4. If no parse errors, call `compiler.Compile(ctx, cstFiles, compiler.CompileOptions{Registry: reg, Format: targetFmt, Strict: strict, ValidateProto: true, AllowUnresolved: true, SkipEncode: isCheck && !validateEnvoy})`. Setting `SkipEncode: true` for `ell check` without `--validate-envoy` validates `.ell` files containing binary `any_raw` blocks in-memory without triggering wire-encoding error `E3012`.
5. If compile succeeded without `SeverityError` AND `--validate-envoy` is enabled (`SkipEncode` is `false` so Bootstrap bytes are produced):
   - Run `envoyio.EnvoyValidator.Validate(ctx, result.Output, result.Format)`.
   - Append any returned `E5202`–`E5205` / `I5201` diagnostics.
6. For `ell compile` (if no errors): write `result.Output` to `stdout` or atomically to `-o <path>`. For `ell check`: suppress payload output and report success/diagnostics only.

#### `ell decompile` & `--merge-comments <existing.ell>` Orchestration
1. Read wire input (`[file]` or stdin) and load `schema.SchemaRegistry`.
2. Initialize `opts := decompiler.DefaultDecompileOptions()` (setting `Registry: reg`, `Format: fromFmt`, `NoSugar: noSugar`, `IncludeStatic: includeStatic`, `IncludeDynamic: includeDynamic`, `PreserveByteUnits: true`) and call `decompiler.Decompile(ctx, inputBytes, opts)`.
3. If `--merge-comments <existing.ell>` is provided:
   - Read `<existing.ell>` (missing/unreadable → `E5011`, exit `2`).
   - Parse via `syntax.Parse(existingPath, existingSrc)`. If `<existing.ell>` has syntax errors (`SeverityError`), emit those `E1xxx` diagnostics along with `E5012` ("cannot merge comments from invalid ELL file") and abort with exit `1` rather than silently dropping comments.
   - Invoke `mergedCST := syntax.MergeComments(existingCST, result.CST)` (using Component 1's exact locked signature `MergeComments(existing, target *syntax.File) *syntax.File`).
   - Inspect `mergedCST.EOFTrivia` for the canonical orphan-comment sentinel `# ell:unmatched-comments`: per Component 1's locked orphan-preservation contract, any unmatched comments from `existingCST` are placed in `mergedCST.EOFTrivia` immediately following `# ell:unmatched-comments`. Count all `TriviaComment` entries following that sentinel and, if `count > 0`, emit warning `W5002` reporting the exact count and EOF placement (e.g., `"2 comment(s) from gateway.ell had no matching block/attribute in the decompiled config and were preserved at end of file under # ell:unmatched-comments"`).
   - Re-format `outputBytes = syntax.Format(mergedCST)` so the final output remains canonically formatted (`F(output) == output`).
4. If `--stats` is set, write a concise Tier-1/Tier-2/Tier-3/UnknownField breakdown from `result.Stats` and `result.DetectedFormat` to `stderr`.
5. Write final `.ell` bytes to `stdout` or atomically to `-o <path>`.

#### `ell diff <left> <right>` Orchestration
`ell diff` compares any combination of `.ell` and Envoy xDS wire formats semantically using Component 6's `equiv` engine:

```
  <left> (auto|ell|<WireFormat>)          <right> (auto|ell|<WireFormat>)
           |                                        |
           v                                        v
   Resolve Side Kind                        Resolve Side Kind
   (ext/sniff/flag)                         (ext/sniff/flag)
           |                                        |
           +-----------------+----------------------+
                             |
              +--------------+--------------+
              |                             |
     Both sides are wire            At least one side is .ell
     (non-ELL YAML/JSON/            |
      snapshot/config-dump)         v
              |             1. Decode wire side first (if any) via
              |                schema.DecodeWire(..., schema.DefaultDecodeOptions())
              |                -> (wireEnvs, detectedFmt)
              |             2. Select matching compile target format for .ell side:
              |                - vs xds-snapshot-* -> FormatXDSSnapshotYAML
              |                - vs resource-*     -> FormatResourceYAML
              |                - vs bootstrap-*    -> FormatBootstrapYAML
              |                - vs config-dump    -> FormatResourceYAML (matches DecodeWire(FormatConfigDump)'s
              |                                       normalized projection [Bootstrap (static_resources cleared), ...sorted resources])
              |                - .ell vs .ell      -> FormatBootstrapYAML if both have
              |                                       bootstrap-compatible roots, else FormatResourceYAML
              |             3. Compile .ell side(s) via syntax.Parse + compiler.Compile
              |                with CompileOptions{SkipEncode: true} (avoids E3012 on any_raw)
              |                -> result.Envelopes
              v                             |
   equiv.CompareSerialized(...)             v
              |                 equiv.CompareEnvelopes(leftEnvs, rightEnvs, opts)
              +--------------+--------------+
                             |
                             v
                   *equiv.EquivalenceReport (or *equiv.EquivError -> E6xxx, exit 1)
                   - Surface report.Diagnostics (W6xxx/I6xxx)
                   - Equivalent == true  -> exit 0
                   - Equivalent == false -> render structural diff (text or --json) -> exit 3
```

- **Human-readable structural diff** (default): Renders any non-fatal `report.Diagnostics` (`W6xxx`/`I6xxx`) to `stderr` via the diagnostic renderer. If `!report.Equivalent`, prints a concise header (`diff <left> (<fmt>) vs <right> (<fmt>)`) to `stdout`, then groups `report.Differences` in deterministic proto-path order with `-` (`DiffMissingRight`), `+` (`DiffMissingLeft`), `~` (`DiffValueChanged`/`DiffTypeChanged`), `↕` (`DiffOrderChanged`), and `?` (`DiffUnknownField`) prefixes, followed by `report.Summary`. Fatal `*equiv.EquivError` (`E6xxx`) errors render to `stderr` and exit `1`.
- **JSON output (`--json`)**: Emits a single unified JSON object to `stdout` matching Proposal 06's contract:
  ```json
  {
    "left_format": "ell",
    "right_format": "bootstrap-yaml",
    "equivalent": true,
    "summary": "equivalent",
    "differences": [],
    "diagnostics": []
  }
  ```

#### `ell fmt`, `ell inspect`, `ell schema`, `ell version`
- **`ell fmt`**: Runs `syntax.FormatSource(path, src)` per file (or stdin). Refuses to write on any syntax error (exit `1`). Under `--check`, lists unformatted paths to `stderr` and exits `3` if any differ. Under `-w`, atomically writes only changed files.
- **`ell inspect`**: Validates mutually exclusive source flags (`--admin-url` vs `--xds-server`), calls `envoyio.AdminClient.FetchConfigDump` or `envoyio.ADSClient.FetchSnapshot`, feeds the resulting bytes (`decompiler.Decompile` with `Format: schema.FormatConfigDump`) or envelopes (`decompiler.DecompileEnvelopes`) into Component 4, and writes canonical `.ell` to `stdout` or `-o`.
- **`ell schema`**:
  - `ell schema list [prefix]`: Calls `reg.ListTypes(prefix)` and renders a sorted, aligned table (`FULL NAME`, `TIER`, `SHORT NAMES`) to `stdout`.
  - `ell schema describe <type_name_or_url>`: Calls `reg.DescribeType(arg)` (handling full names, `type.googleapis.com/...` URLs, and Tier-1 short names via `reg.TypeURLForShortName`), and renders the type's tier, canonical filter name, `oneof` groups, fields (name, proto type, presence/wrapper annotation, byte-size unit eligibility via `reg.IsByteSizeField`, enum values), and a ready-to-paste Tier-2 `typed "..." { ... }` skeleton.
- **`ell version`**: Prints `ell` SemVer, git commit, Go toolchain version, and bundled `go-control-plane` Envoy xDS v3 API version in plain text or `--json`.

---

### 2.4 `internal/envoyio` Design

#### 2.4.1 Envoy Admin API Client (`AdminClient`)
- **URL construction**: Parses `--admin-url` via `url.Parse`. Requires scheme `http` or `https` (otherwise `E5003`, exit `2`). Preserves any path prefix (e.g., behind a reverse proxy like `https://ops.internal/envoy-admin`) and appends `/config_dump`. When `IncludeEDS` is true, attaches query parameter `include_eds` (`GET <base>/config_dump?include_eds`).
- **TLS & Timeouts**:
  - Uses a dedicated `http.Transport` (never `http.DefaultTransport`) with explicit `DialContext` timeout, `TLSHandshakeTimeout`, and `ResponseHeaderTimeout` derived from `AdminOptions.Timeout` (default `10s`).
  - When `TLS` is enabled or scheme is `https`, configures `tls.Config{MinVersion: tls.VersionTLS12}`; if `CACertPath` is supplied, loads PEM certificates into an isolated `x509.CertPool` (invalid/unreadable CA cert → `E5004`, exit `2`). If `CACertPath` is supplied with `http://` and `TLS == false`, rejects with `E5004` rather than silently ignoring the CA bundle.
- **Response Handling**:
  - Rejects non-`200` HTTP status codes with `E5102` (including HTTP status and up to 256 bytes of sanitized body text, exit `4`).
  - Wraps `resp.Body` with `io.LimitReader(resp.Body, maxBodyBytes+1)` (default `128 MiB`); exceeding the limit returns `E5103` (exit `4`).
  - Returns raw JSON bytes for `decompiler.Decompile(..., DecompileOptions{Format: schema.FormatConfigDump, IncludeStatic: ..., IncludeDynamic: ...})`.

#### 2.4.2 SotW ADS gRPC Snapshot Client (`ADSClient`)
- **Protocol Scope (v1)**: Strictly Envoy xDS v3 **State of the World (SotW)** via `envoy.service.discovery.v3.AggregatedDiscoveryService/StreamAggregatedResources`. Delta xDS (`DeltaAggregatedResources`) is out of v1 scope (see §8).
- **Connection & Auth**:
  - Dials `--xds-server` via `grpc.NewClient` with `insecure.NewCredentials()` by default, or `credentials.NewTLS(tlsCfg)` when `--tls` is true (using `--ca-cert` PEM bundle when provided).
  - Applies overall deadline from `--timeout` (default `10s`) to the stream context.
  - Builds `&corev3.Node{Id: opts.NodeID, Cluster: opts.NodeCluster, UserAgentName: "ell"}`. Empty `NodeID` fails validation with `E5005` (exit `2`).
- **Dependency-Ordered SotW Collection Algorithm**:
  Envoy ADS control planes serve LDS and CDS as wildcard subscriptions, whereas EDS, RDS, and SDS are typically served by explicit resource name referenced by CDS/LDS. `ADSClient` runs a deterministic two-wave state machine over a single bidirectional stream:

  ```
  ell ADSClient                                      xDS v3 ADS Server
       |                                                     |
       |--- StreamAggregatedResources(ctx) ----------------->|
       |                                                     |
       |  [Wave 1: Wildcard Root Subscriptions]              |
       |--- DiscoveryRequest(Type=CDS, Names=[]) ----------->|
       |--- DiscoveryRequest(Type=LDS, Names=[]) ----------->|
       |<-- DiscoveryResponse(Type=CDS, Resources=[...]) ----|
       |--- DiscoveryRequest(ACK CDS, Nonce, Version) ------>|
       |<-- DiscoveryResponse(Type=LDS, Resources=[...]) ----|
       |--- DiscoveryRequest(ACK LDS, Nonce, Version) ------>|
       |                                                     |
       |  [Extract refs: EDS service_names from CDS,         |
       |   RDS route_config_names from LDS HCMs,             |
       |   SDS secret names from CDS/LDS TLS contexts]       |
       |                                                     |
       |  [Wave 2: Targeted Dependent Subscriptions]         |
       |--- DiscoveryRequest(Type=EDS, Names=[...]) -------->| (if EDS refs > 0 && IncludeEDS)
       |--- DiscoveryRequest(Type=RDS, Names=[...]) -------->| (if RDS refs > 0)
       |--- DiscoveryRequest(Type=SDS, Names=[...]) -------->| (if SDS refs > 0)
       |<-- DiscoveryResponse(EDS / RDS / SDS) --------------|
       |--- DiscoveryRequest(ACK ...) ---------------------->|
       |                                                     |
       |  [CloseSend() once all pending types satisfied      |
       |   or bounded quiescence timer (500ms) fires]        |
  ```

  1. **Wave 1 (Wildcard CDS + LDS)**: Sends wildcard `DiscoveryRequest` for `Cluster` (`type.googleapis.com/envoy.config.cluster.v3.Cluster`) and `Listener` (`type.googleapis.com/envoy.config.listener.v3.Listener`).
  2. **Immediate ACK**: Upon each `DiscoveryResponse`, sends an ACK `DiscoveryRequest` carrying `VersionInfo`, `ResponseNonce`, `TypeUrl`, and the exact `ResourceNames` requested, preventing server-side flow-control stalls.
  3. **Reference Extraction**: Unpacks received `Cluster` and `Listener` `anypb.Any` resources via `opts.Registry.FindMessageByURL`:
     - From `Cluster`: collects `eds_cluster_config.service_name` (falling back to `cluster.name` when `type == EDS`), plus upstream `UpstreamTlsContext` `sds_secret_configs[].name`.
     - From `Listener`: traverses `filter_chains[].filters[]` (unpacking HCM `TypedConfig`) to collect `rds.route_config_name` values, plus downstream `DownstreamTlsContext` `sds_secret_configs[].name`.
     - Deduplicates and sorts each extracted name list lexicographically.
  4. **Wave 2 (Targeted EDS, RDS, SDS)**: Sends `DiscoveryRequest`s only for types with non-empty discovered names (respecting `IncludeEDS` for EDS; if `IncludeEDS` is false, skips EDS requests cleanly).
  5. **Termination & Quiescence**:
     - Completes immediately once every issued type URL has received at least one `DiscoveryResponse`.
     - If Wave 1 succeeds (at least one response received) but a Wave 2 dependent type receives no response within the bounded **quiescence window** (`QuiescenceTimeout`, default `500ms` after the last received message, capped by overall `Timeout`), closes the stream cleanly, sets `ADSSnapshot.Partial = true`, and emits warning `W5102` naming the missing type URL(s) and resource name(s).
     - If the gRPC dial fails, stream errors before receiving resources, or overall `Timeout` expires with zero responses, returns `E5105` (connection/stream error) or `E5106` (timeout) and exits `4`.
  6. **Envelope Assembly & Ordering**: Wraps each unpacked `proto.Message` in `*schema.XDSMessage{Message: msg}` (nested unregistered `typed_config` `Any` values remain intact as binary `anypb.Any` and lift automatically to Tier-3 `any_raw` in Component 4, or Tier-2 `typed` when `--descriptor-set` is supplied). Sorts envelopes deterministically by kind order (`LDS → RDS → CDS → EDS → SDS`) and resource name.

#### 2.4.3 Live Envoy Validator Subprocess Runner (`EnvoyValidator`)
- **Format Guard**: Only `schema.FormatBootstrapYAML` and `schema.FormatBootstrapJSON` are valid inputs to `envoy --mode validate`. Non-bootstrap formats fail before process spawn with `E5201` (exit `2`).
- **Binary Resolution**: Precedence: `--envoy-bin` flag → `ELL_ENVOY_BIN` environment variable → `exec.LookPath("envoy")`. Failure returns `E5202` (exit `4`).
- **Isolated Temp File & Cleanup**:
  - Writes compiled bytes to `os.CreateTemp("", "ell-validate-*.yaml")` (or `.json` for `bootstrap-json`) with `0600` permissions.
  - Registers `defer os.Remove(tmpPath)` so temporary files are always cleaned up on normal return, error, or context cancellation.
- **Process Execution**:
  - Executes `exec.CommandContext(timeoutCtx, bin, "--mode", "validate", "--config-path", tmpPath, "--log-level", "warn")` with `Stdin: nil` and bounded stdout/stderr ring buffers (`1 MiB` max each). Default subprocess timeout: `30s`.
  - Sets `WaitDelay = 2 * time.Second` (Go 1.20+ `exec.Cmd.WaitDelay`) so cancelled subprocesses that leave descriptors open cannot hang `ell`.
- **Stderr Parsing & Diagnostic Mapping**:
  - Exit status `0`: Validation succeeded; emits `I5201` (suppressed in default `text` unless verbose, included in structured logs/metrics).
  - Non-zero exit status (clean process exit, e.g., code `1`): Parses Envoy stderr for canonical patterns:
    - `Proto constraint validation failed (<MessageName>.<Field>: <reason>)` → extracts `ProtoPath` and reason.
    - `error initializing configuration '<tmpPath>': <reason>` → scrubs `<tmpPath>` to the logical ELL input filename.
    - `Didn't find a registered implementation for '<name>' with type URL: '<url>'` → attaches actionable hint suggesting `--descriptor-set` or checking Envoy build extensions.
    - Emits `E5203` (`SeverityError`) → exit code `1` (configuration validation error).
  - Timeout (`context.DeadlineExceeded`) → emits `E5204`, exit code `4`.
  - Spawn error / OS signal termination (`SIGSEGV`, `SIGKILL`, etc.) → emits `E5205`, exit code `4`.

---

## 3. Public Interfaces & Data Contracts

### 3.1 Canonical CLI Subcommands & Flags Reference

**I/O Convention**: Across `compile`, `decompile`, `fmt`, and `check`, omitting the input file path or passing `-` reads from `stdin`; omitting `-o` writes to `stdout` (diagnostics and `--stats` always go to `stderr`).

| Command | Canonical Synopsis (per `SPEC.md` §4.7) | Exit Codes |
|---|---|---|
| `ell compile` | `ell compile [files...] [-o path] [--format bootstrap-yaml\|bootstrap-json\|resource-yaml\|resource-json\|xds-snapshot-yaml\|xds-snapshot-json] [--descriptor-set pb]... [--strict] [--validate-envoy] [--envoy-bin path] [--diag-format text\|json\|sarif]` | `0`, `1`, `2`, `4` |
| `ell decompile` | `ell decompile [file] [-o path] [--from auto\|bootstrap-yaml\|bootstrap-json\|resource-yaml\|resource-json\|xds-snapshot-yaml\|xds-snapshot-json\|config-dump] [--descriptor-set pb]... [--no-sugar] [--include-static=true\|false] [--include-dynamic=true\|false] [--merge-comments existing.ell] [--stats]` | `0`, `1`, `2` |
| `ell fmt` | `ell fmt [files...] [-w] [--check]` | `0`, `1`, `2`, `3` |
| `ell check` | `ell check [files...] [--format ...] [--descriptor-set pb]... [--strict] [--validate-envoy] [--envoy-bin path] [--diag-format text\|json\|sarif]` | `0`, `1`, `2`, `4` |
| `ell diff` | `ell diff <left> <right> [--left-format auto\|ell\|<WireFormat>] [--right-format auto\|ell\|<WireFormat>] [--descriptor-set pb]... [--json]` | `0`, `1`, `2`, `3` |
| `ell inspect` | `ell inspect (--admin-url http://127.0.0.1:9901 \| --xds-server host:port --node-id id [--node-cluster cluster] [--timeout 10s] [--tls] [--ca-cert path]) [--include-eds] [--include-static=true\|false] [--include-dynamic=true\|false] [-o path] [--descriptor-set pb]...` | `0`, `1`, `2`, `4` |
| `ell schema` | `ell schema (list [prefix] \| describe <type_name_or_url>) [--descriptor-set pb]...` | `0`, `1`, `2` |
| `ell version` | `ell version [--json]` | `0`, `2` |

#### Detailed Flag Semantics & Defaults

| Flag | Applies To | Default | Notes |
|---|---|---|---|
| `-o <path>` | `compile`, `decompile`, `inspect` | `""` (`stdout`) | Atomic same-directory temp file + rename. |
| `--format <WireFormat>` | `compile`, `check` | `bootstrap-yaml` | Rejects `auto` and `config-dump` (`E5001`, exit `2`). |
| `--from <WireFormat>` | `decompile` | `auto` | Accepts all 8 `schema.WireFormat` values including `auto` and `config-dump`. |
| `--descriptor-set <pb>` | `compile`, `decompile`, `check`, `diff`, `inspect`, `schema` | `nil` | Repeatable; loaded in argument order via `schema.NewRegistry`. |
| `--strict` | `compile`, `check` | `false` | Promotes warnings (e.g., unresolved cluster refs, `W3005`) to errors (exit `1`). |
| `--validate-envoy` | `compile`, `check` | `false` | Invokes `envoy --mode validate`; requires `bootstrap-yaml` or `bootstrap-json`. |
| `--envoy-bin <path>` | `compile`, `check` | `""` (`$ELL_ENVOY_BIN` or `PATH`) | Custom Envoy binary path for `--validate-envoy`. |
| `--diag-format <fmt>` | `compile`, `check` (and global override) | `text` | One of `text`, `json`, `sarif`. Written to `stderr`. |
| `--color <mode>` | Global | `auto` | `auto` (TTY & `!NO_COLOR`), `always`, or `never`. |
| `--no-sugar` | `decompile` | `false` | Emits pure Tier-2 `typed` blocks (sets `decompiler.DecompileOptions.NoSugar`). |
| `--include-static` | `decompile`, `inspect` | `true` | Controls static resources extracted from `config-dump`. |
| `--include-dynamic` | `decompile`, `inspect` | `true` | Controls `dynamic_active_*` resources extracted from `config-dump`. |
| `--merge-comments <file>` | `decompile` | `""` | Re-attaches comments from `<file>` via `syntax.MergeComments`. |
| `--stats` | `decompile` | `false` | Prints Tier-1/2/3 & unknown-field counts + detected format to `stderr`. |
| `-w` | `fmt` | `false` | Atomically overwrite files in-place; mutually exclusive with `--check` and stdin. |
| `--check` | `fmt` | `false` | Exit `3` if any file is not canonically formatted; never writes files. |
| `--left-format` / `--right-format` | `diff` | `auto` | `auto`, `ell`, or any `schema.WireFormat`. |
| `--json` | `diff`, `version` | `false` | Emits structured JSON to `stdout`. |
| `--admin-url <url>` | `inspect` | `""` | Envoy Admin base URL (mutually exclusive with `--xds-server`). |
| `--xds-server <host:port>` | `inspect` | `""` | Envoy xDS v3 SotW ADS gRPC target (requires `--node-id`). |
| `--node-id <id>` | `inspect` | `""` | Required with `--xds-server`; sets `corev3.Node.Id`. |
| `--node-cluster <name>` | `inspect` | `""` | Optional with `--xds-server`; sets `corev3.Node.Cluster`. |
| `--timeout <duration>` | `inspect` | `10s` | End-to-end HTTP or gRPC ADS collection timeout. |
| `--tls` | `inspect` | `false` | Enable TLS for `--xds-server` gRPC or require HTTPS for `--admin-url`. |
| `--ca-cert <path>` | `inspect` | `""` | PEM CA certificate bundle for TLS verification (`--admin-url` or `--xds-server`). |
| `--include-eds` | `inspect` | `false` (Admin) / `true` (ADS) | Appends `?include_eds` for `--admin-url`; controls EDS Wave-2 subscription for `--xds-server`. |

#### Canonical Exit Codes

| Exit Code | Constant | Meaning |
|---|---|---|
| `0` | `cli.ExitOK` | Success (formatted in `fmt --check`; semantically equivalent in `diff`). |
| `1` | `cli.ExitError` | Syntax, schema, compilation, decompilation, static PGV validation, equivalence error (`E6xxx` / `*equiv.EquivError`), `--strict` warning, or live Envoy config rejection (`E5203`). |
| `2` | `cli.ExitUsage` | Invalid CLI flags/arguments, mutually exclusive options, `--validate-envoy` on non-bootstrap format (`E5201`), or local file/descriptor I/O failure. |
| `3` | `cli.ExitMismatch` | Check/diff mismatch (`ell fmt --check` found unformatted files; `ell diff` found semantic differences). |
| `4` | `cli.ExitEnvoyFailure` | Live Envoy Admin HTTP / ADS gRPC network/TLS/timeout failure (`E51xx`) or external `envoy --mode validate` execution failure (`E5202`, `E5204`, `E5205`). |

### 3.2 Exported Go API: `internal/cli`

```go
package cli

import (
	"context"
	"io"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/envoyio"
)

const (
	ExitOK           = 0
	ExitError        = 1
	ExitUsage        = 2
	ExitMismatch     = 3
	ExitEnvoyFailure = 4
)

type DiagFormat string

const (
	DiagFormatText  DiagFormat = "text"
	DiagFormatJSON  DiagFormat = "json"
	DiagFormatSARIF DiagFormat = "sarif"
)

type ColorMode string

const (
	ColorAuto   ColorMode = "auto"
	ColorAlways ColorMode = "always"
	ColorNever  ColorMode = "never"
)

// BuildInfo carries version metadata injected via -ldflags at build time.
type BuildInfo struct {
	Version         string // e.g. "0.1.0"
	Commit          string // e.g. "a1b2c3d"
	GoVersion       string // runtime.Version()
	EnvoyAPIVersion string // e.g. "v3 (go-control-plane v0.13.x)"
}

// IO encapsulates all process-level I/O and external runner dependencies for deterministic testing.
type IO struct {
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	StderrIsTTY bool
	Env         func(key string) string
	Build       BuildInfo

	// Optional overrides for unit/integration testing; nil uses real internal/envoyio implementations.
	NewAdminClient func(opts envoyio.AdminOptions) (envoyio.AdminFetcher, error)
	NewADSClient   func(opts envoyio.ADSOptions) (envoyio.ADSFetcher, error)
	NewValidator   func(opts envoyio.ValidatorOptions) envoyio.ConfigValidator
}

// DefaultIO wires os.Stdin/Stdout/Stderr, TTY detection, os.LookupEnv, and real envoyio clients.
func DefaultIO() IO

// Run executes the ell CLI for the given arguments (excluding argv[0]) and returns an exit code (0..4).
func Run(ctx context.Context, args []string, ioCfg IO) int

// DiagnosticRenderer formats diagnostics to w using optional loaded source buffers for snippet display.
type DiagnosticRenderer interface {
	Render(w io.Writer, diags []diag.Diagnostic, sources map[string][]byte) error
}

func NewDiagnosticRenderer(format DiagFormat, color ColorMode, isTTY bool, env func(string) string, build BuildInfo) (DiagnosticRenderer, error)
```

### 3.3 Exported Go API: `internal/envoyio`

```go
package envoyio

import (
	"context"
	"time"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
)

// AdminOptions configures the Envoy Admin HTTP/HTTPS client.
type AdminOptions struct {
	BaseURL      string        // e.g. "http://127.0.0.1:9901"
	IncludeEDS   bool          // Appends ?include_eds when true
	Timeout      time.Duration // Default: 10s
	TLS          bool          // Require TLS / HTTPS
	CACertPath   string        // Optional PEM CA bundle path
	MaxBodyBytes int64         // Default: 128 MiB
}

type AdminFetcher interface {
	FetchConfigDump(ctx context.Context) ([]byte, []diag.Diagnostic)
}

type AdminClient struct { /* unexported http.Client + validated URL */ }

func NewAdminClient(opts AdminOptions) (*AdminClient, error)
func (c *AdminClient) FetchConfigDump(ctx context.Context) ([]byte, []diag.Diagnostic)

// ADSOptions configures the Envoy xDS v3 SotW ADS gRPC snapshot client.
type ADSOptions struct {
	ServerAddr        string                 // "host:port"
	NodeID            string                 // Required corev3.Node.Id
	NodeCluster       string                 // Optional corev3.Node.Cluster
	IncludeEDS        bool                   // Default: true for ADS
	Timeout           time.Duration          // Overall collection deadline (default: 10s)
	QuiescenceTimeout time.Duration          // Wave-2 idle cutoff (default: 500ms)
	TLS               bool                   // Use TLS transport credentials
	CACertPath        string                 // Optional PEM CA bundle path
	Registry          *schema.SchemaRegistry // Required for unpacking resources & extracting refs
}

// ADSSnapshot holds the ordered resource envelopes collected from a SotW ADS server.
type ADSSnapshot struct {
	Envelopes []*schema.XDSMessage // Ordered LDS -> RDS -> CDS -> EDS -> SDS
	Versions  map[string]string    // TypeURL -> last VersionInfo
	Partial   bool                 // True if a Wave-2 dependent type timed out after quiescence
}

type ADSFetcher interface {
	FetchSnapshot(ctx context.Context) (*ADSSnapshot, []diag.Diagnostic)
}

type ADSClient struct { /* unexported gRPC dial config + options */ }

func NewADSClient(opts ADSOptions) (*ADSClient, error)
func (c *ADSClient) FetchSnapshot(ctx context.Context) (*ADSSnapshot, []diag.Diagnostic)

// ValidatorOptions configures the external `envoy --mode validate` subprocess runner.
type ValidatorOptions struct {
	EnvoyBin    string        // Explicit path; falls back to ELL_ENVOY_BIN, then PATH lookup
	Timeout     time.Duration // Default: 30s
	LogicalName string        // Display filename substituted for ephemeral temp path in diagnostics
}

type ConfigValidator interface {
	Validate(ctx context.Context, configBytes []byte, format schema.WireFormat) []diag.Diagnostic
}

type EnvoyValidator struct { /* unexported validated options */ }

func NewEnvoyValidator(opts ValidatorOptions) *EnvoyValidator
func (v *EnvoyValidator) Validate(ctx context.Context, configBytes []byte, format schema.WireFormat) []diag.Diagnostic
```

### 3.4 Diagnostic JSON & SARIF v2.1.0 Output Contracts

#### JSON Diagnostic Schema (`--diag-format json`)
```json
{
  "schema_version": "1",
  "tool": "ell",
  "diagnostics": [
    {
      "code": "E3008",
      "severity": "error",
      "message": "raw field \"connect_timeout\" collides with Tier-1 attribute on cluster \"backend_api\"",
      "span": {
        "file": "gateway.ell",
        "start": { "offset": 2140, "line": 147, "column": 5 },
        "end": { "offset": 2155, "line": 147, "column": 20 }
      },
      "proto_path": "static_resources.clusters[0].connect_timeout",
      "hint": "remove \"connect_timeout\" from raw {} and edit the Tier-1 attribute instead"
    }
  ]
}
```

#### SARIF v2.1.0 Diagnostic Schema (`--diag-format sarif`)
```json
{
  "$schema": "https://json.schemastore.org/sarif-2.1.0.json",
  "version": "2.1.0",
  "runs": [
    {
      "tool": {
        "driver": {
          "name": "ell",
          "semanticVersion": "0.1.0",
          "rules": [
            {
              "id": "E3008",
              "shortDescription": { "text": "raw {} field collides with Tier-1 attribute" }
            }
          ]
        }
      },
      "results": [
        {
          "ruleId": "E3008",
          "level": "error",
          "message": { "text": "raw field \"connect_timeout\" collides with Tier-1 attribute on cluster \"backend_api\"" },
          "locations": [
            {
              "physicalLocation": {
                "artifactLocation": { "uri": "gateway.ell" },
                "region": { "startLine": 147, "startColumn": 5, "endLine": 147, "endColumn": 20 }
              }
            }
          ],
          "properties": {
            "protoPath": "static_resources.clusters[0].connect_timeout",
            "hint": "remove \"connect_timeout\" from raw {} and edit the Tier-1 attribute instead"
          }
        }
      ]
    }
  ]
}
```

### 3.5 Component 5 Diagnostic Code Catalog (`E5xxx` / `W5xxx` / `I5xxx`)

All Component 5 codes live strictly within the reserved `5000`–`5999` namespace (`SPEC.md` §4.1):

| Code | Severity | Exit | Condition & Actionable Hint |
|---|---|---|---|
| `E5001` | Error | `2` | Unknown CLI flag, invalid enum/format value (e.g., `--format auto` on `compile`), or missing required positional argument. |
| `E5002` | Error | `2` | Stdin (`-`) specified more than once (e.g., `ell diff - -` or duplicate `-` in `compile`). |
| `E5003` | Error | `2` | Invalid `--admin-url` (malformed URL or scheme other than `http`/`https`) or missing/conflicting `--admin-url` vs `--xds-server`. |
| `E5004` | Error | `2` | Invalid TLS configuration (unreadable `--ca-cert` PEM file, invalid PEM block, or `--ca-cert` used with plain `http://` without `--tls`). |
| `E5005` | Error | `2` | Missing required `--node-id` when `--xds-server` is specified on `ell inspect`. |
| `E5006` | Error | `2` | `ell fmt -w` invoked on `stdin` (in-place write requires file paths). |
| `E5007` | Error | `2` | Mutually exclusive flags combined (e.g., `ell fmt -w --check`). |
| `E5008` | Error | `2` | `--descriptor-set` file does not exist or cannot be read. |
| `E5009` | Error | `1` | `--descriptor-set` file could not be parsed or registered into `SchemaRegistry`. |
| `E5010` | Error | `2` | Local input file read failure or atomic output write failure (`-o` or `-w`, e.g., permission denied, target is directory). |
| `E5011` | Error | `2` | `--merge-comments <existing.ell>` file does not exist or cannot be read. |
| `E5012` | Error | `1` | `--merge-comments <existing.ell>` contains ELL syntax errors; merge aborted to prevent silent comment loss. |
| `E5013` | Error | `1` | `ell schema describe <type>` could not find matching Envoy xDS v3 type or Tier-1 short name (hint: pass `--descriptor-set` for custom extensions). |
| `E5101` | Error | `4` | Envoy Admin HTTP/HTTPS connection, DNS, or TLS handshake failure. |
| `E5102` | Error | `4` | Envoy Admin `/config_dump` returned non-200 HTTP status code (includes status + truncated body). |
| `E5103` | Error | `4` | Envoy Admin `/config_dump` response exceeded safety size limit (`MaxBodyBytes`). |
| `E5104` | Error | `4` | Envoy Admin `/config_dump` request timed out (`--timeout`). |
| `E5105` | Error | `4` | SotW ADS gRPC connection, TLS handshake, or stream RPC error. |
| `E5106` | Error | `4` | SotW ADS snapshot collection timed out (`--timeout`) with zero resources received. |
| `E5201` | Error | `2` | `--validate-envoy` requested with a non-bootstrap target format (`xds-snapshot-*` or `resource-*`); hint directs user to `bootstrap-yaml`/`bootstrap-json` or static PGV validation. |
| `E5202` | Error | `4` | Envoy binary not found (`--envoy-bin`, `ELL_ENVOY_BIN`, or `PATH`) or not executable. |
| `E5203` | Error | `1` | `envoy --mode validate` executed and rejected the compiled Bootstrap configuration (with parsed Envoy error & `ProtoPath`). |
| `E5204` | Error | `4` | `envoy --mode validate` subprocess exceeded timeout and was terminated. |
| `E5205` | Error | `4` | `envoy --mode validate` subprocess failed to spawn or terminated abnormally via signal. |
| `W5001` | Warning | `0` (`1` under `--strict`) | Non-canonical or ambiguous format auto-detection fallback (e.g., stdin sniffed without file extension). |
| `W5002` | Warning | `0` | `--merge-comments` found N unmatched comment(s) from `<existing.ell>` placed in `mergedCST.EOFTrivia` after the canonical sentinel `# ell:unmatched-comments`. |
| `W5101` | Warning | `0` | Envoy Admin `/config_dump` contained both static and dynamic resources; inform user about `--include-static`/`--include-dynamic` filtering when relevant. |
| `W5102` | Warning | `0` | SotW ADS snapshot is partial: one or more Wave-2 dependent types (EDS/RDS/SDS) did not respond within the quiescence window (lists missing type URLs/names). |
| `W5103` | Warning | `0` | SotW ADS response contained an unregistered top-level resource `TypeUrl` skipped during snapshot collection (hint: supply `--descriptor-set`). |
| `I5201` | Info | `0` | `envoy --mode validate` passed (`configuration OK`, includes Envoy binary version and elapsed duration). |

---

## 4. Bidirectional Translation Walkthrough (Canonical Example)

This section traces the canonical `gateway.ell` example (`SPEC.md` §5.1) through six end-to-end CLI workflows.

### 4.1 Workflow 1: Validate Before Deploying (`ell check --validate-envoy gateway.ell`)

```bash
$ ell check --validate-envoy gateway.ell
```

**Execution Trace**:
1. `cli.Run` parses `check` flags (`--format` defaults to `bootstrap-yaml`, `--validate-envoy=true`, `--diag-format=text`).
2. `schema.NewRegistry` initializes built-in Envoy v3 descriptors.
3. `syntax.Parse("gateway.ell", src)` produces `*syntax.File` with zero errors.
4. `compiler.Compile` lowers `gateway.ell` (`bootstrap`, `listener "https_ingress"`, `cluster "backend_api"`), desugars Tier-1 constructs (`tls_inspector {}`, `use_remote_address = false`, `max_connections = 0`, `per_connection_buffer_limit = 64KiB`), compiles Tier-2 `envoy.extensions.filters.http.buffer.v3.Buffer` (`max_request_bytes = 1MiB`), splices Tier-3 `any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"` via `UnregisteredAnyOverlay`, merges `raw { dns_lookup_family = "V4_ONLY" }`, and passes PGV `ValidateAll()`.
5. `envoyio.EnvoyValidator.Validate` writes the compiled Bootstrap YAML to `/tmp/ell-validate-94812.yaml` (`0600`), runs `envoy --mode validate --config-path /tmp/ell-validate-94812.yaml --log-level warn`, and removes the temp file on completion.
6. **Outcome with stock Envoy binary** (which does not register custom extension `acme.filters.http.audit.v1.AuditConfig`):
   ```text
   error[E5203]: envoy --mode validate rejected configuration: Didn't find a registered implementation for 'acme.filters.http.audit' with type URL: 'acme.filters.http.audit.v1.AuditConfig'
     --> gateway.ell
      = proto: static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1]
      = hint: validate against a custom Envoy binary containing this extension (--envoy-bin) or omit --validate-envoy to rely on static PGV validation
   ```
   Exit code: **`1`**.
7. **Outcome with custom Envoy binary (`--envoy-bin /opt/acme/envoy`)**: `envoy` exits `0` (`configuration '...yaml' OK`), `ell check` prints nothing to `stdout`/`stderr`, and exits **`0`**.

### 4.2 Workflow 2: Forward Compilation (`ell compile gateway.ell -o envoy.yaml`)

```bash
$ ell compile gateway.ell -o envoy.yaml
```

**Execution Trace**:
1. Parses `gateway.ell` and compiles to `schema.FormatBootstrapYAML` (`protojson` canonical `snake_case` → deterministic `yaml.v3`).
2. Atomically writes `envoy.yaml` via `.ell-tmp-*` in the same directory + `Sync()` + `os.Rename`.
3. Key serialized outputs in `envoy.yaml`:
   - `static_resources.listeners[0].listener_filters[0].typed_config` carries empty `TlsInspector` `{}`.
   - `use_remote_address: false` and `circuit_breakers.thresholds[0].max_connections: 0` are emitted explicitly.
   - `lb_policy: LEAST_REQUEST` is emitted explicitly on `backend_api` (and default `APPEND_IF_EXISTS_OR_ADD` is omitted on `request_headers_to_add` under `EmitUnpopulated: false`).
   - `max_request_bytes: 1048576` and `per_connection_buffer_limit_bytes: 65536`.
   - `acme.filters.http.audit` carries `"@type": type.googleapis.com/acme.filters.http.audit.v1.AuditConfig`, `mode: STRICT`, `sample_rate: 100`.
   - `dns_lookup_family: V4_ONLY` is present on `backend_api`.
4. Exit code: **`0`**.

### 4.3 Workflow 3: Reverse Decompile with Stats & Comment Preservation

```bash
$ ell decompile envoy.yaml --stats --merge-comments gateway.ell -o gateway.roundtrip.ell
```

**Execution Trace**:
1. Initializes `opts := decompiler.DefaultDecompileOptions()` (`IncludeStatic: true`, `IncludeDynamic: true`, `PreserveByteUnits: true`) with `opts.Registry = reg` and `opts.Format = schema.FormatAuto`, then calls `decompiler.Decompile(ctx, envoyYAML, opts)`:
   - Detects `schema.FormatBootstrapYAML`.
   - Reconstructs Tier-1 `bootstrap`, `listener "https_ingress"`, `http_connection_manager`, `route_config "local_routes"`, `cluster "backend_api"` (with `lb_policy = LEAST_REQUEST`, `use_remote_address = false`, `max_connections = 0`, `per_connection_buffer_limit = 64KiB`, `body = inline("ok\n")`, `router {}`).
   - Reconstructs Tier-2 `typed "envoy.extensions.filters.http.buffer.v3.Buffer" { max_request_bytes = 1MiB }`.
   - Reconstructs Tier-3 `any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" { ... }` and `raw { dns_lookup_family = "V4_ONLY" }`.
2. `--merge-comments gateway.ell` parses the original `gateway.ell`, invokes `syntax.MergeComments(existingCST, result.CST)` to re-attach all 5 `#` comments (file header, Tier-2 comment, Tier-3 `any` comment, Tier-1 `router` comment, and Tier-3 `raw` comment) to their exact structural blocks (zero comments follow `# ell:unmatched-comments` in `EOFTrivia`, so no `W5002` is emitted), and runs `syntax.Format(mergedCST)`.
3. `--stats` prints to `stderr`:
   ```text
   format: bootstrap-yaml | tier1: 20 | tier2: 1 | tier3: 2 | unknown_fields: 0
   ```
4. Atomically writes `gateway.roundtrip.ell` (which matches `gateway.ell` byte-for-byte!). Exit code: **`0`**.

### 4.4 Workflow 4: Semantic Equivalence Diff (`ell diff gateway.ell envoy.yaml`)

```bash
$ ell diff gateway.ell envoy.yaml
```

**Execution Trace**:
1. `<left>` (`gateway.ell`) is detected as `ell`; `<right>` (`envoy.yaml`) is decoded via `schema.DecodeWire(..., schema.DefaultDecodeOptions())` as `bootstrap-yaml` yielding `rightEnvelopes`.
2. Because `<right>` is `bootstrap-yaml`, `cli` compiles `gateway.ell` with `Format: schema.FormatBootstrapYAML` and `SkipEncode: true` yielding `leftEnvelopes` (avoiding `E3012` even if binary `any_raw` blocks are present).
3. Calls `opts := equiv.DefaultCompareOptions(reg)` and `equiv.CompareEnvelopes(leftEnvelopes, rightEnvelopes, opts)` (`IgnoreMapKeyOrder: true`, `CheckUnknownFields: true`, `NormalizeEmptyWrapper: false`).
4. `report.Equivalent == true` (including recursive `Any` unpacking for `HttpConnectionManager`/`Buffer`/`TlsInspector`, JSON-AST equality for unregistered `AuditConfig`, wrapper presence for `use_remote_address = false` & `max_connections = 0`, `lb_policy = LEAST_REQUEST`, and `raw` field `dns_lookup_family`).
5. Prints nothing in text mode (any non-fatal `report.Diagnostics` `W6xxx`/`I6xxx` would be rendered to `stderr`), or under `--json` emits the unified JSON contract to `stdout`:
   ```json
   {"left_format":"ell","right_format":"bootstrap-yaml","equivalent":true,"summary":"equivalent","differences":[],"diagnostics":[]}
   ```
   and exits **`0`**.
6. If someone changes `max_connections = 0` to `max_connections = 10` in `gateway.ell`, `ell diff gateway.ell envoy.yaml` prints:
   ```text
   diff gateway.ell (ell) vs envoy.yaml (bootstrap-yaml)
   ~ static_resources.clusters[0].circuit_breakers.thresholds[0].max_connections: 10 != 0
   1 semantic difference found
   ```
   and exits **`3`**.

### 4.5 Workflow 5: Live Envoy Inspection (`ell inspect --admin-url http://127.0.0.1:9901 --include-eds`)

```bash
$ ell inspect --admin-url http://127.0.0.1:9901 --include-eds -o live.ell
```

**Execution Trace**:
1. `envoyio.AdminClient` sends `GET http://127.0.0.1:9901/config_dump?include_eds` with `10s` timeout.
2. Passes the JSON payload to `decompiler.Decompile` with `Format: schema.FormatConfigDump`, `IncludeStatic: true`, `IncludeDynamic: true`.
3. `schema.DecodeWire` (via `ExtractConfigDumpEnvelopes`) handles wire-level `/config_dump` extraction and `static_*` deduplication against `BootstrapConfigDump.bootstrap.static_resources` (emitting `W2004`/`I2002` as applicable), and `internal/decompiler` (Component 4) detects Envoy-redacted SDS secret values (`[redacted]`) and emits `W4005` on `stderr`.
4. Decompiles the active snapshot (`bootstrap`, `listener "https_ingress"`, `cluster "backend_api"`, plus any dynamic EDS/RDS/LDS/CDS resources) to canonical ELL and atomically writes `live.ell`.
5. Exit code: **`0`** (or **`4`** if `127.0.0.1:9901` is unreachable).

### 4.6 Workflow 6: Schema Introspection (`ell schema describe`)

```bash
$ ell schema describe envoy.extensions.filters.http.buffer.v3.Buffer
```

**Output (`stdout`)**:
```text
Type:       envoy.extensions.filters.http.buffer.v3.Buffer
Type URL:   type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer
Tier:       Tier-2 (Schema-Driven)
Proto File: envoy/extensions/filters/http/buffer/v3/buffer.proto

Fields:
  max_request_bytes   google.protobuf.UInt32Value  (optional wrapper, byte-size unit eligible)

ELL Skeleton:
  typed "envoy.extensions.filters.http.buffer.v3.Buffer" {
    max_request_bytes = 1MiB
  }
```
Exit code: **`0`**.

---

## 5. Round-Trip Fidelity, Edge Cases & Failure Modes

### 5.1 Upholding ADR-005 Invariants at the CLI Boundary
- **No xDS Pollution**: `ell compile` writes 100% pure Envoy xDS. Comment preservation is strictly opt-in on the ELL side via `ell fmt` and `ell decompile --merge-comments <existing.ell>`.
- **Determinism**: Multi-file `ell compile a.ell b.ell` processes files strictly in CLI argument order; `ell inspect --xds-server` sorts collected resources deterministically (`LDS → RDS → CDS → EDS → SDS`, lexicographically by name) so repeated `ell inspect` calls against an unchanged control plane yield byte-for-byte identical `.ell`.
- **Format-Aware Round-Trip**: When `ell decompile` ingests `/config_dump` containing both static Bootstrap resources and dynamic RDS/EDS resources, recompiling with `ell compile --format resource-yaml` (or `--format xds-snapshot-yaml` for dynamic resources) preserves all resources; attempting `--format bootstrap-yaml` surfaces Component 3's `E3004` with a clear hint rather than dropping dynamic resources.

### 5.2 Edge Cases & Failure Mode Matrix

| Scenario | Handling & Diagnostics | Exit Code |
|---|---|---|
| **Stdin vs binary/non-UTF-8 input** | Reject NUL-heavy/invalid UTF-8 in `.ell` inputs cleanly via `syntax.Parse` (`E1xxx`); for `decompile`, `schema.DecodeWire` rejects invalid JSON/YAML (`E2xxx`). Never panic or print raw binary garbage to terminal. | `1` |
| **Atomic write failure** (read-only dir, disk full, symlink target, target is dir) | Temp file created in `filepath.Dir(out)` is unlinked on error; pre-existing target file remains completely untouched; emits `E5010`. | `2` |
| **Live Envoy unreachable / TLS failure / timeout** | `AdminClient` (`E5101`/`E5104`) and `ADSClient` (`E5105`/`E5106`) abort cleanly within `--timeout`, never hang indefinitely, and never leak partial output to `-o`. | `4` |
| **Mixed static + dynamic `/config_dump`** | Both included by default (`--include-static=true --include-dynamic=true`). Redacted secrets emit `W4005` from Component 4; `W5101` advises users who want only static or dynamic resources about `--include-static=false` / `--include-dynamic=false`. | `0` |
| **`--validate-envoy` on non-bootstrap format** | Rejected before compiling/spawning `envoy` with `E5201` explaining that `envoy --mode validate` only accepts `bootstrap-yaml` or `bootstrap-json`. | `2` |
| **Large `/config_dump` (tens of MB, thousands of clusters/endpoints)** | Stream-bounded by `MaxBodyBytes` (128 MiB default; `E5103` if exceeded); avoid unnecessary full-buffer copies between `envoyio`, `decompiler`, and `atomicWriteFile`. | `0` or `4` |
| **Partial ADS response** (e.g., server serves CDS/LDS but never answers SDS or EDS) | Bounded `QuiescenceTimeout` (`500ms`) prevents hanging until full `--timeout`; returns collected resources + `W5102` naming unreturned types/resources so operators can still inspect available config. | `0` |
| **Unregistered custom extensions in ADS binary stream** | Nested unregistered `typed_config` `Any` payloads remain intact inside unpacked `proto.Message` and decompile losslessly to Tier-3 `any_raw "<type_url>" { value_base64 = "..." }`. Supplying `--descriptor-set` upgrades them to Tier-2 `typed`. | `0` |
| **CI / Non-TTY / `NO_COLOR`** | Automatically disables ANSI escapes when `stderr` is not a TTY, `NO_COLOR` is non-empty, or `TERM=dumb`. `--diag-format sarif` writes strictly valid SARIF v2.1.0 to `stderr` with zero stray text. | `0`/`1` |
| **Interrupted subprocess (`SIGINT` / `SIGTERM`)** | `signal.NotifyContext` cancels `exec.CommandContext`, `http.Request`, and gRPC ADS stream; `defer os.Remove` cleans up validation temp files and partial `-o` temp files before exit. | `4` / signal |
| **`--merge-comments` with moved/deleted blocks** | Matched comments re-attach cleanly; unmatched comments are placed in `mergedCST.EOFTrivia` preceded by `# ell:unmatched-comments`, and Component 5 counts comments following that sentinel to emit `W5002` so zero human comments are silently lost. | `0` |

---

## 6. Cross-Component Dependencies & Boundary Guarantees

Component 5 sits at the top of the acyclic dependency graph (`cmd/ell` → `internal/cli` → `internal/envoyio`, `internal/syntax`, `internal/schema`, `internal/diag`, `internal/compiler`, `internal/decompiler`, `internal/equiv`). No sibling library package imports `internal/cli` or `internal/envoyio`.

### 6.1 Consumes From

| Sibling Component | Package(s) | Exact Symbols Consumed | Boundary Guarantee Required by Component 5 |
|---|---|---|---|
| **Component 1** ([01-syntax-parser-formatter.md](01-syntax-parser-formatter.md)) | `internal/syntax` | `File`, `Parse`, `Format`, `FormatSource`, `MergeComments`, `syntax.UnmatchedCommentsSentinel` | `FormatSource` MUST return `nil, diags` on any syntax error (never partial bytes). `MergeComments(existing, target *syntax.File) *syntax.File` MUST never panic on mismatched trees and MUST preserve unmatched comments in `merged.EOFTrivia` preceded by `syntax.UnmatchedCommentsSentinel` (`# ell:unmatched-comments`). |
| **Component 2** ([02-ir-schema-registry.md](02-ir-schema-registry.md)) | `internal/diag`, `internal/schema` | `diag.Diagnostic`, `diag.Severity`, `diag.Span`, `diag.Pos`; `schema.SchemaRegistry`, `NewRegistry`, `RegistryOptions`, `WireFormat` constants, `DecodeWire`, `DecodeOptions`, `DefaultDecodeOptions`, `XDSMessage`, `TypeInfo`, `SupportTier`, `FindMessageByURL`, `DescribeType`, `ListTypes`, `TypeURLForShortName`, `CanonicalFilterName`, `IsByteSizeField` | `SchemaRegistry` MUST be goroutine-safe for concurrent reads after `NewRegistry`. `DecodeWire` MUST deterministically auto-detect formats (`FormatAuto`) and handle wire-level `/config_dump` extraction/dedup (emitting `W2004`/`I2002`, returning canonical normalized projection `[Bootstrap (static_resources cleared), ...sorted resources]`). Diagnostic codes MUST stay within `E2xxx`/`W2xxx`/`I2xxx`. |
| **Component 3** ([03-forward-compiler.md](03-forward-compiler.md)) | `internal/compiler` | `Compile`, `CompileOptions` (including `SkipEncode`), `CompileResult` | `Compile` MUST respect `ctx` cancellation, populate `CompileResult.Envelopes` losslessly (including `UnregisteredAnys`) for direct handoff to `equiv.CompareEnvelopes`, honor `SkipEncode: true` (avoiding `E3012` on `any_raw` in `check`/`diff`), and emit `E3004` when non-bootstrap roots target `bootstrap-*`. |
| **Component 4** ([04-reverse-decompiler.md](04-reverse-decompiler.md)) | `internal/decompiler` | `Decompile`, `DecompileEnvelopes`, `DecompileProtos`, `DecompileOptions`, `DefaultDecompileOptions`, `DecompileResult`, `DecompileStats` | `Decompile` & `DecompileEnvelopes` MUST return a valid formatted `Source` AND corresponding `CST` (so `--merge-comments` can run without re-parsing), accurate `DetectedFormat`, accurate `Stats`, and `W4005` diagnostics for redacted `/config_dump` secrets. |
| **Component 6** ([06-verification-conformance.md](06-verification-conformance.md)) | `internal/equiv` | `CompareEnvelopes`, `CompareSerialized`, `CompareOptions`, `DefaultCompareOptions`, `EquivalenceReport` (including `Diagnostics`), `*equiv.EquivError`, `DiffEntry`, `DiffKind`, `E6xxx`–`W6xxx` (`I6xxx`) | `CompareEnvelopes` & `CompareSerialized` MUST return deterministic, sorted `Differences`, surface non-fatal advisories in `EquivalenceReport.Diagnostics` (`W6xxx`/`I6xxx`), wrap fatal `E6xxx` failures in `*equiv.EquivError`, recursively unpack registered `Any`s, and compare `UnregisteredAnys` structurally. |

### 6.2 Provides To

| Consumer | Surface Provided | Boundary Guarantee Provided by Component 5 |
|---|---|---|
| **Component 6** ([06-verification-conformance.md](06-verification-conformance.md)) | `cli.Run(ctx, args, ioCfg)`, `cli.IO`, `cli.Exit*` constants, `envoyio.AdminFetcher`, `envoyio.ADSFetcher`, `envoyio.ConfigValidator` | Pure in-process CLI execution with zero global mutable state, deterministic stdout/stderr separation, strict exit-code contract (`0`–`4`), and injectable `envoyio` doubles for CI E2E & conformance tests. |
| **End Users & CI Pipelines** | `ell` static binary (`compile`, `decompile`, `fmt`, `check`, `diff`, `inspect`, `schema`, `version`) | Pure Envoy xDS outputs, atomic file writes, `NO_COLOR`/TTY-aware diagnostics, machine-readable JSON & SARIF v2.1.0 outputs, and safe bounded network/subprocess execution. |

---

## 7. Testing, Performance & Verification Strategy

### 7.1 Unit & In-Process CLI Golden Tests (`internal/cli`)
- **In-process execution**: Drive every subcommand via `cli.Run(ctx, args, testIO)` with `bytes.Buffer` stdin/stdout/stderr — no binary exec overhead, enabling hundreds of table-driven CLI tests in <1s.
- **Golden diagnostic tests**: Snapshot `text` (plain and ANSI-colored), `json`, and `sarif` outputs for single-line spans, multi-line spans, zero-span proto diagnostics, and multi-file error collections.
- **SARIF v2.1.0 schema validation**: Validate emitted SARIF JSON against the official OASIS SARIF 2.1.0 JSON Schema inside unit tests to guarantee GitHub Code Scanning compatibility.
- **Exit-code matrix tests**: Exhaustively verify all 5 exit codes (`0`, `1`, `2`, `3`, `4`) and precedence rules (e.g., syntax error overrides `fmt --check` exit `3`; usage error overrides everything).
- **Atomic file I/O tests**: Verify permission preservation, mtime preservation on no-op `ell fmt -w`, and zero corruption of existing files when `FormatSource` fails or output directory is read-only.
- **`ell diff` format-combination matrix**: Test `.ell` vs `.ell`, `.ell` vs `bootstrap-yaml`, `.ell` vs `bootstrap-json`, `.ell` vs `xds-snapshot-json`, `.ell` vs `config-dump`, and `bootstrap-yaml` vs `bootstrap-json` for both exit `0` (equivalent) and exit `3` (semantic difference).
- **`--merge-comments` tests**: Verify matched comments survive round-trip, unmatched comments land in `mergedCST.EOFTrivia` preceded by `# ell:unmatched-comments` and emit `W5002` with the exact comment count, and syntactically broken `existing.ell` exits `1` with `E5012`.

### 7.2 Live Envoy I/O Mock & Integration Tests (`internal/envoyio`)
- **Mock Admin HTTP/HTTPS Server (`httptest.NewServer` / `httptest.NewTLSServer`)**:
  - Verify `/config_dump` vs `/config_dump?include_eds` request paths and base-path preservation.
  - Test custom `--ca-cert` validation (valid CA succeeds; wrong CA fails with `E5101`, exit `4`).
  - Test HTTP 500/404 (`E5102`), slow response timeout (`E5104`), and oversized body rejection (`E5103`).
- **Mock SotW ADS gRPC Server (in-process `bufconn` / `net.Listen`)**:
  - Implement a programmable `discoveryv3.AggregatedDiscoveryServiceServer` verifying Wave-1 CDS/LDS wildcard requests, ACK nonce/version echoing, Wave-2 targeted EDS/RDS/SDS requests derived from CDS/LDS references, deterministic resource ordering, and nested unregistered `Any` preservation.
  - Test partial-response quiescence (`W5102`), server stream error (`E5105`), timeout with zero responses (`E5106`), and TLS + `--ca-cert`.
- **Fake `envoy` Subprocess Tests**:
  - Compile/invoke a lightweight test helper executable (using Go's standard `TestHelperProcess` pattern via `os.Args[0]`) as `--envoy-bin` simulating: (a) exit `0` OK, (b) exit `1` with real Envoy stderr messages (asserting `E5203`, scrubbed filename, extracted `ProtoPath`, exit `1`), (c) hang beyond timeout (asserting `E5204`, temp-file cleanup, exit `4`), (d) missing binary (asserting `E5202`, exit `4`), and (e) signal crash (asserting `E5205`, exit `4`).
- **CI Live-Envoy Smoke Test** (coordinated with [Component 6](06-verification-conformance.md)):
  - Run real `ell check --validate-envoy` against an official digest-pinned `envoyproxy/envoy:v1.31.x@sha256:<pinned-digest>` container in CI on valid Tier-1/Tier-2 configs.

### 7.3 Performance, Startup & Memory Targets

| Metric | Target | Verification Method |
|---|---|---|
| **CLI cold startup latency** (`ell version`, `ell fmt` on small file) | **< 50 ms** (p95) | Wall-clock benchmark on compiled binary (lazy/lightweight init; `SchemaRegistry` constructed only by commands that need xDS schemas — skipped by `fmt` and `version`). |
| **`ell compile` / `ell decompile` on canonical `gateway.ell`** | **< 25 ms** (after registry init) | Go `testing.B` benchmarks via `cli.Run`. |
| **Peak memory on 20 MiB `/config_dump` inspect** | **< 250 MiB RSS** | Benchmark with `runtime.MemStats` / `go test -benchmem`; bounded `io.LimitReader` and zero redundant full-body copies. |
| **`ell fmt --check` on 100 `.ell` files** | **< 100 ms** | No `SchemaRegistry` initialization; pure `internal/syntax` path. |

---

## 8. Open Risks & Future Extensions

### 8.1 Known Technical Risks & Mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| **Envoy stderr format drift across Envoy versions** | `EnvoyValidator` regex/line parsers could miss `ProtoPath` on newer Envoy releases. | Treat structured `ProtoPath` extraction as best-effort enrichment; always preserve the scrubbed primary Envoy error line in `E5203.Message` and maintain multi-version stderr fixtures in unit tests. |
| **Control-plane ADS server quirks** (e.g., servers expecting EDS/RDS wildcard vs explicit names, or non-standard ACK ordering) | `ell inspect --xds-server` might time out waiting for Wave-2 responses on opinionated control planes. | Bound Wave-2 with `QuiescenceTimeout` (`500ms`), ACK every response immediately with exact nonce/version/names, and emit actionable `W5102` on partial snapshots rather than failing silently. |
| **Large `SchemaRegistry` initialization cost on every CLI invocation** | Could push cold CLI startup above 50ms if all 1,000+ Envoy descriptors are eagerly indexed unconditionally. | Skip `SchemaRegistry` creation completely in `ell fmt` and `ell version`; leverage Component 2's lazy/fast `protoregistry.GlobalTypes` lookup so startup remains well under 50ms. |
| **Sensitive secrets in live `/config_dump` or ADS snapshots** | Users inspecting live Envoy via ADS (unlike `/config_dump`, ADS SDS responses may contain unredacted private keys/tokens) might accidentally commit secrets. | Emit a clear `stderr` advisory when `ell inspect --xds-server` retrieves `SDS` secrets; never log secret payloads in diagnostics or `--stats`. |

### 8.2 Post-v1 Future Extensions

1. **Delta xDS Client (`DeltaAggregatedResources`)**: Extend `internal/envoyio` with an optional `--xds-protocol sotw|delta` flag on `ell inspect` supporting Envoy's incremental Delta ADS protocol alongside v1 SotW ADS.
2. **Language Server Protocol (`ell lsp`)**: Add an `ell lsp` subcommand reusing `internal/syntax`, `internal/schema`, and `internal/compiler` to provide real-time diagnostics, hover docs (powered by `SchemaRegistry.DescribeType`), go-to-definition (route → cluster, listener → secret), auto-completion for Tier-1 blocks & Tier-2 proto fields, and format-on-save in VS Code / Neovim / JetBrains.
3. **Live Control-Plane / Hot-Reload Watch Mode (`ell watch`)**: Watch `.ell` files on disk, recompile on save, optionally run `envoy --mode validate`, and either write updated Bootstrap configs or serve an in-memory local `go-control-plane` ADS snapshot server for rapid local Envoy iteration.
4. **Shell Completions & Distribution**: Add `ell completion (bash|zsh|fish)` subcommand, signed multi-arch release binaries via GoReleaser, Homebrew tap, and distroless OCI container images (`ghcr.io/envoy-little-lang/ell`) for Kubernetes/CI pipelines.
5. **Interactive Diff / Colorized Side-by-Side TUI**: Extend `ell diff` with optional `--unified` ELL-level textual diff (decompiling both sides to canonical ELL before diffing) alongside the default semantic protobuf diff.
