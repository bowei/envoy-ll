# Component 1 Design Proposal: Language Syntax, Parser, CST & Formatter (`internal/syntax`)

> **Module**: `github.com/envoy-little-lang/ell`  
> **Package**: `internal/syntax`  
> **Status**: Design Proposal (v1)  
> **Depends On**: `internal/diag` ([Component 2](02-ir-schema-registry.md))  
> **Consumed By**: `internal/compiler` ([Component 3](03-forward-compiler.md)), `internal/decompiler` ([Component 4](04-reverse-decompiler.md)), `cmd/ell` & `internal/cli` ([Component 5](05-cli-tooling-ux.md)), `test/conformance` & `test/fuzz` ([Component 6](06-verification-conformance.md))

---

## 1. Overview, Responsibilities & Non-Goals

### 1.1 Purpose & Package Identity

`internal/syntax` defines the concrete surface language of **ELL** (*Envoy Little Language*, `.ell` files) and implements its complete syntactic front-end and pretty-printer:

- **Lexical specification and UTF-8 scanner** supporting ELL's uniform block-and-attribute grammar, `#` line comments, signed integers/floats, quoted and multiline raw strings, duration literals, byte-size literals, bare identifiers, constructor expressions, and inline block expressions (`typed`, `any`, `any_raw`, `unknown_fields` in expression position).
- **LL(1) recursive-descent parser** with panic-mode error recovery that produces a **lossless Concrete Syntax Tree (CST)** preserving every source byte via exact UTF-8 spans (`diag.Span`) and attached `Leading`/`Trailing` trivia.
- **CST builder helpers** (`NewFile`, `NewBlock`, `NewAttribute`, `NewCall`, `NewInlineBlock`, etc.) allowing the Reverse Decompiler ([Component 4](04-reverse-decompiler.md)) to synthesize clean, span-free CSTs without dealing with raw tokens or trivia.
- **Canonical formatter** (`Format` and error-safe `FormatSource`) implementing `ell fmt` with strict idempotence ($F(F(e)) =_{\text{text}} F(e)$), full comment preservation on parsed CSTs, and canonical layout on synthesized CSTs.
- **Structural comment re-attacher** (`MergeComments`) supporting `ell decompile --merge-comments` ([Component 5](05-cli-tooling-ux.md)) by mapping user comments from an existing `.ell` file onto a newly decompiled CST using structural block/attribute paths.

### 1.2 Core Responsibilities

| Responsibility | Mechanism | Guarantees |
|---|---|---|
| **Lexing** | Single-pass UTF-8 scanner (`lexer.go`) | 100% byte coverage; exact 0-based byte offset and 1-based line / UTF-8 column tracking (`diag.Pos`); zero backtracking. |
| **Parsing** | Hand-written LL(1) recursive-descent parser (`parser.go`) | Linear $O(N)$ time; recovers from syntax errors to report multiple diagnostics in one pass; enforces `MaxNestingDepth` to prevent stack exhaustion. |
| **Lossless CST** | Typed CST nodes + `Token` + `Trivia` (`cst.go`, `token.go`) | Concatenating `Leading + Raw + Trailing` across all tokens plus `File.EOFTrivia` reproduces input source byte-for-byte. |
| **CST Synthesis** | Ergonomic constructors (`builder.go`) | Zero-span, nil-trivia nodes that format identically to parsed canonical source. |
| **Canonical Formatting** | Pure deterministic printer (`format.go`) | 2-space indentation, LF line endings, trailing newline, comment preservation, strict idempotence, and zero writes on syntax error via `FormatSource`. |
| **Comment Re-Attachment** | Pure structural path matcher (`merge.go`) | Non-mutating clone of target CST; preserves file header/footer, block, attribute, and unmatched/orphan comments (under `# ell:unmatched-comments`) across round-trips without injecting metadata into Envoy xDS. |

### 1.3 Explicit Non-Goals (Delegated to Sibling Components)

To keep `internal/syntax` strictly acyclic, zero-schema, and fast:

1. **No Envoy xDS Schema or Protobuf Knowledge**: `internal/syntax` has zero imports of `google.golang.org/protobuf`, `go-control-plane`, `internal/schema`, or `internal/ir`. Blocks such as `listener`, `typed`, `any`, `any_raw`, `raw`, and `unknown_fields`, and calls such as `file(...)`, `inline(...)`, `enum(...)`, are parsed uniformly through the general block/attribute/call grammar. Semantic recognition and type checking belong to [Component 2](02-ir-schema-registry.md) and [Component 3](03-forward-compiler.md).
2. **No Multi-File Merging or Reference Checking**: `syntax.Parse` parses one source buffer into one `*syntax.File`. Merging multiple `.ell` files, detecting duplicate `bootstrap`/resource definitions (`E3001`–`E3003`), and resolving cluster/secret references belong to [Component 3](03-forward-compiler.md).
3. **No Semantic Reordering**: `syntax.Format` NEVER reorders sibling blocks or attributes (reordering `http_filters`, `route`, or `filter_chain` would alter Envoy runtime behavior). Canonical resource/map-key ordering during decompilation is the responsibility of [Component 4](04-reverse-decompiler.md).
4. **No YAML/JSON/Protobuf Wire Codecs**: Encoding/decoding Envoy YAML, JSON, xDS snapshots, or `/config_dump` belongs to [Component 2](02-ir-schema-registry.md) (`internal/schema`).
5. **No File I/O, CLI Flags, or Diagnostic Formatting**: Reading files, implementing `ell fmt -w` / `--check`, and rendering text/JSON/SARIF diagnostics belong to [Component 5](05-cli-tooling-ux.md).
6. **No Semantic Equivalence Comparison**: Protobuf semantic equivalence ($\equiv_{\text{xDS}}$) belongs to [Component 6](06-verification-conformance.md) (`internal/equiv`).

### 1.4 Key Design Tradeoffs

- **Hand-written LL(1) recursive-descent vs. Parser Generator (`yacc`/ANTLR/Participle)**: A hand-written parser in Go gives full control over lossless trivia attachment, contextual error messages with actionable `Hint`s, panic-mode recovery without opaque state tables, zero code-generation toolchain friction, and sub-millisecond cold-start latency.
- **Contextual Value Keywords (`true`, `false`, `null`) vs. Reserved Keywords**: Lexing `true`, `false`, and `null` as `TokenIdent` and interpreting them as boolean/null literals *only* in `Expr` position guarantees that **no Envoy protobuf field name** (`default`, `type`, `match`, `any`, `raw`, `typed`, `file`, `enum`, `null`, `true`) is ever reserved as a hard keyword in attribute key or block type positions.
- **Declarative Core Only (No Expressions/Macros)**: Excluding arithmetic operators, interpolation, loops, and conditionals keeps the grammar LL(1), eliminates precedence tables, prevents lexical ambiguity between `-5s` (negative duration) and binary subtraction, and ensures 100% automatic bidirectional translation (`Envoy xDS <-> ELL`).

---

## 2. Architecture & Internal Design

### 2.1 Package Sub-Module Layout & Data Flow

`internal/syntax` is organized into seven cohesive Go files with zero circularity:

```
internal/syntax/
├── token.go      # TokenKind, TriviaKind, Trivia, Token, punctuation & literal helpers
├── lexer.go      # Single-pass UTF-8 scanner, trivia attachment, duration/bytesize/string validation
├── cst.go        # File, Item, Attribute, Block, Expr hierarchy, BadExpr/BadItem, Walk
├── parser.go     # LL(1) recursive-descent parser, panic-mode recovery, nesting guard
├── builder.go    # Zero-span CST builder helpers consumed by internal/decompiler
├── format.go     # Canonical formatter (Format & error-safe FormatSource)
└── merge.go      # Structural path-based comment re-attachment (MergeComments)
```

```
                 Forward Path (compile / check / fmt)
  []byte (.ell) ──► Lexer ──► Token Stream (+Trivia) ──► Parser ──► *syntax.File (+[]diag.Diagnostic)
                                                                          │
                                                    ┌─────────────────────┴─────────────────────┐
                                                    ▼                                           ▼
                                          Component 3 (LowerCST)                        Format / FormatSource
                                                                                                │
                                                                                                ▼
                                                                                      Canonical []byte (.ell)
                 Reverse Path (decompile / decompile --merge-comments)
  Component 4 (builder.go) ──► Synthesized *syntax.File (zero spans/trivia)
                                        │
                                        ├──► [optional] MergeComments(existing, target)
                                        ▼
                                 syntax.Format ──► Canonical []byte (.ell)
```

---

### 2.2 Lexical Specification

ELL source files are encoded in **UTF-8**. If a leading UTF-8 BOM (`0xEF 0xBB 0xBF`) is present at byte offset `0`, the lexer strips it, emits warning `W1001`, and advances byte offset to `3` while keeping `Line = 1, Column = 1` for the first real character. Invalid UTF-8 byte sequences emit `E1001` and are replaced by `U+FFFD` so scanning continues safely.

#### 2.2.1 Whitespace, Newlines & Comments (Trivia)

| Trivia Kind | Pattern | Notes |
|---|---|---|
| `TriviaWhitespace` | `[ \t]+` | Horizontal whitespace only (`0x20`, `0x09`). |
| `TriviaNewline` | `"\r\n" \| "\n"` | Line break; increments `Line`, resets `Column` to `1`. |
| `TriviaComment` | `"#" [^\r\n]*` | `#` line comments **only** (no `//` or `/* */`). Excludes the terminating newline, which is emitted as a subsequent `TriviaNewline`. |

Non-printable ASCII control bytes `< 0x20` other than `\t`, `\n`, `\r` outside string/comment bodies emit `E1009`. Encountering `//` or `/*` emits `E1008` with a hint recommending `#` line comments.

#### 2.2.2 Token Classes

All nine `TokenKind` values (matching `SPEC.md` §4.2 verbatim):

| `TokenKind` | Lexical Rule (Regex / EBNF) | Examples | Decoded Semantic Notes |
|---|---|---|---|
| `TokenIdent` | `[A-Za-z_][A-Za-z0-9_]*` | `listener`, `TLSv1_2`, `LEAST_REQUEST`, `true`, `null`, `file` | Value keywords `true`, `false`, `null` are recognized contextually in `parseExpr` only. |
| `TokenString` | `'"' (StrChar \| Escape)* '"'` | `"0.0.0.0:8443"`, `"ok\n"`, `"x-gateway"`, `""` | Single-line; unescaped `\n`/`\r` or bytes `< 0x20` emit `E1002`. |
| `TokenRawString` | `'"""' [ \t]* ('\r'? '\n') RawBody '"""'` | `"""\n  line 1\n  line 2\n  """` | Raw multiline string (no backslash escapes); deterministic dedent by closing `"""` indent. |
| `TokenNumber` | `'-'? ('0' \| [1-9][0-9]*) ('.' [0-9]+)? ([eE] [+-]? [0-9]+)?` | `0`, `42`, `-1`, `0.5`, `-0.5`, `1e-6`, `18446744073709551615` | No leading zeros (`0600` → `E1004`, hint: use decimal `384`). Exact `int64`/`uint64`/`float64` parsing deferred to typed accessors + lexical syntax check. |
| `TokenDuration` | `'-'? (FracDur \| CompoundDur)` (see below) | `0s`, `2s`, `30s`, `500ms`, `250us`, `1m30s`, `1.5s`, `-5s` | Units: `ns`, `us` (`µs`/`μs` accepted with `W1002`), `ms`, `s`, `m`, `h`. Exact `(Seconds int64, Nanos int32)` range check matching `google.protobuf.Duration`. |
| `TokenByteSize` | `('0' \| [1-9][0-9]*) ByteUnit` | `64KiB`, `1MiB`, `2GiB`, `10MB`, `512B` | `ByteUnit ::= 'B' \| 'KB' \| 'MB' \| 'GB' \| 'TB' \| 'KiB' \| 'MiB' \| 'GiB' \| 'TiB'`. Case-sensitive; non-negative integer magnitudes only (exact `uint64`). |
| `TokenPunct` | `'=' \| '{' \| '}' \| '[' \| ']' \| '(' \| ')' \| ','` | `=`, `{`, `}`, `[`, `]`, `(`, `)`, `,` | All structural delimiters in ELL. |
| `TokenEOF` | End of input stream | `""` | Zero-width span at EOF; carries remaining `EOFTrivia`. |
| `TokenInvalid` | Any unrecognized or malformed lexeme | `10kb`, `-64KiB`, `;`, `0600` | Preserves raw bytes in CST for error recovery and lossless span reporting. |

#### 2.2.3 String Escape & Multiline Dedent Rules

1. **Standard String (`TokenString`) Escapes**:
   - `\\` (`U+005C`), `\"` (`U+0022`), `\n` (`U+000A`), `\r` (`U+000D`), `\t` (`U+0009`), `\b` (`U+0008`), `\f` (`U+000C`).
   - `\uXXXX` (4 hex digits) for BMP code points; valid UTF-16 surrogate pairs (`\uD800`–`\uDBFF` followed by `\uDC00`–`\uDFFF`) decode to their combined Unicode scalar value, while lone surrogates emit `E1002`.
   - `\UXXXXXXXX` (8 hex digits) for arbitrary Unicode scalar values `0x00000000`–`0x0010FFFF` (excluding surrogates).
   - Any other `\X` escape emits `E1002` with exact span.

2. **Multiline Raw String (`TokenRawString`, `"""..."""`) Rules**:
   - **Opening line**: `"""` MUST be followed only by optional horizontal whitespace (`[ \t]*`) and a mandatory newline (`\n` or `\r\n`). Content on the same line as opening `"""` emits `E1003`.
   - **Body**: Backslashes are completely literal (zero escape processing), making `"""..."""` ideal for PEM certificates, Lua scripts, and regex patterns. CRLF (`\r\n`) inside the body normalizes to LF (`\n`) on value decode; strings requiring literal `\r` or containing literal `"""` use standard `"..."` strings with `\r` / `\"` escapes.
   - **Closing line**: Scanning stops at the first `"""`. The closing `"""` MUST be preceded on its line exclusively by horizontal whitespace (`[ \t]*`); any non-whitespace character before closing `"""` on the same line emits `E1003`.
   - **Deterministic Dedent Algorithm**:
     - Let $P$ be the exact horizontal whitespace prefix on the closing `"""` line.
     - Split the body between the opening newline and the closing line's start into lines $L_0, \dots, L_{k-1}$ (the newline immediately preceding the closing `"""` line is NOT part of the value).
     - For each line $L_i$:
       - If $L_i$ consists solely of horizontal whitespace (`[ \t]*`), replace $L_i$ with `""`.
       - Otherwise, $L_i$ MUST start with byte prefix $P$. Strip $P$; if $L_i$ does not start with $P$ (insufficient indentation or tab/space mismatch), emit `E1003` pointing to line $L_i$.
     - Join the dedented lines with `"\n"`.
     - Example:
       ```ell
       inline_code = """
         function envoy_on_request(handle)
           handle:headers():add("x-ell", "1")
         end
         """
       ```
       $P = \text{"  "}$ (2 spaces). Decoded value: `"function envoy_on_request(handle)\n  handle:headers():add(\"x-ell\", \"1\")\nend"`.

#### 2.2.4 Numeric, Duration & Byte-Size Disambiguation

Because ELL has no binary subtraction operator, leading `-` followed immediately by `[0-9]` unambiguously begins a signed `TokenNumber` or signed `TokenDuration`. (A standalone `-` not followed by `[0-9]` emits `E1008`.)

The lexer resolves numeric-prefixed lexemes in a single forward pass with **zero backtracking**:

1. Scan optional `'-'`.
2. Scan integer part (`'0'` or `[1-9][0-9]*`; leading zeros like `0600` flag `E1004`).
3. Scan optional fraction (`'.' [0-9]+`; bare trailing dot flags `E1004`).
4. If immediately followed by `[eE]` (and optional `[+-]` + digits): scan exponent and emit `TokenNumber` (none of ELL's duration or byte-size units begin with `e`/`E`, so zero conflict).
5. Otherwise, check if immediately followed by a unit character (`[A-Za-zµμ]`):
   - **No unit char**: emit `TokenNumber`.
   - **Duration unit** (`h`, `m`, `s`, `ms`, `us`, `µs`, `μs`, `ns`):
     - If fractional (e.g., `1.5s`, `-0.25ms`): must end immediately after that single unit (compound fractional durations like `1.5m30s` emit `E1005`). Convert exactly via decimal-digit scaling (no `float64` drift!) into `(Seconds int64, Nanos int32)` within `[-315576000000s, +315576000000s]` (`google.protobuf.Duration` bounds; sub-nanosecond fractional remainder or overflow emits `E1005`).
     - If integer: allow strictly descending compound segments (`h` > `m` > `s` > `ms` > `us` > `ns`), e.g., `1m30s`, `-1h15m500ms`. Duplicate or ascending units (`30s1m`, `1s2s`) emit `E1005`.
     - Unicode `µs` (`U+00B5`) or `μs` (`U+03BC`) is accepted and emits `W1002` (normalized to ASCII `us` by `Format`).
     - Emit `TokenDuration`.
   - **Byte-size unit** (`B`, `KB`, `MB`, `GB`, `TB`, `KiB`, `MiB`, `GiB`, `TiB`):
     - Reject leading `'-'` (`-64KiB`) or fractional part (`1.5MiB`) with `E1007` (actionable hint: e.g., `"use exact integer KiB, such as 1536KiB"`).
     - Exact multipliers:
       - Decimal SI: `B = 1`, `KB = 10^3`, `MB = 10^6`, `GB = 10^9`, `TB = 10^{12}`.
       - Binary IEC: `KiB = 1024`, `MiB = 1024^2`, `GiB = 1024^3`, `TiB = 1024^4`.
     - Check `uint64` multiplication overflow (`E1007`). Emit `TokenByteSize`.
   - **Any other `[A-Za-z0-9_µμ]+` suffix** (e.g., `10kb`, `5d`, `100px`): consume the full suffix as `TokenInvalid` and emit `E1006` with a case-aware or unit suggestion hint (`"unknown unit 'kb'; did you mean 'KiB' or 'KB'?"`).

---

### 2.3 Complete LL(1) EBNF Grammar

The ELL v1 surface grammar is **strictly LL(1)** (1 token of lookahead after standard left-factoring of `Ident`-headed items and expressions). Whitespace, newlines, and `#` comments are attached as token trivia and do not appear as grammar terminals (except where noted for newline-or-comma separation in `ObjectExpr`).

```ebnf
(* Top-level compilation unit *)
File          ::= Item* EOF ;

(* Uniform block-and-attribute statements (left-factored for LL(1)) *)
Item          ::= STRING "=" Expr
                | IDENT IdentItemTail ;

IdentItemTail ::= "=" Expr                      (* Attribute with bare identifier key *)
                | STRING* "{" Item* "}" ;       (* Block with 0+ string labels *)

(* Expressions (LL(1)) *)
Expr          ::= STRING                        (* Standard quoted string LiteralExpr *)
                | RAW_STRING                    (* Multiline """...""" LiteralExpr *)
                | NUMBER                        (* Signed integer or float LiteralExpr *)
                | DURATION                      (* DurationExpr: e.g., 30s, 1m30s, -5s *)
                | BYTE_SIZE                     (* ByteSizeExpr: e.g., 64KiB, 1MiB *)
                | IDENT IdentExprTail           (* Bool/Null LiteralExpr, IdentExpr, CallExpr, or InlineBlockExpr *)
                | ListExpr
                | ObjectExpr ;

IdentExprTail ::= "(" CallArgs? ")"             (* CallExpr: file("..."), inline("..."), enum(99) *)
                | ( <same-line> STRING )* "{" Item* "}"
                                                (* InlineBlockExpr: typed "..." { ... }, any "..." { ... },
                                                   any_raw "..." { ... }, unknown_fields { ... } *)
                | ε ;                           (* LiteralExpr(bool|null) if raw in {true,false,null}, else IdentExpr *)

CallArgs      ::= Expr ( "," Expr )* ","? ;

(* Lists: comma-separated, optional trailing comma *)
ListExpr      ::= "[" ( Expr ( "," Expr )* ","? )? "]" ;

(* Objects / Maps: ident or quoted string keys; comma or newline separated, optional trailing comma *)
ObjectExpr    ::= "{" ( ObjectEntry ( ObjectSep ObjectEntry )* ","? )? "}" ;
ObjectEntry   ::= ( IDENT | STRING ) "=" Expr ;
ObjectSep     ::= "," | <newline-in-trivia> ;
```

#### LL(1) Dispatch Proof & Construct Coverage

1. **FIRST / FOLLOW Disjointness**:
   - `Item`: $\text{FIRST}(\text{STRING} \text{ "=" } \text{Expr}) = \{\text{STRING}\}$ and $\text{FIRST}(\text{IDENT } \text{IdentItemTail}) = \{\text{IDENT}\}$ — disjoint.
   - `IdentItemTail`: $\text{FIRST}(\text{"=" Expr}) = \{\text{"="}\}$ and $\text{FIRST}(\text{STRING* "\{" Item* "\}"}) = \{\text{STRING}, \text{"\{"}\}$ — disjoint.
   - `Expr`: Every alternative starts with a distinct `TokenKind` or distinct punctuation (`"["` vs `"{"`).
   - `IdentExprTail`: After consuming `IDENT` in `Expr` position, 1-token lookahead dispatches cleanly across three disjoint branches:
     - `"("` → `CallExpr` (`"("` is never in $\text{FOLLOW}(\text{Expr})$).
     - `"{"` or same-line `STRING` (no `TriviaNewline` separating `IDENT` and `STRING`) → `InlineBlockExpr`. (`"{"` is never in $\text{FOLLOW}(\text{Expr})$; gating `STRING` labels in expression position on `<same-line>` guarantees that a bare enum attribute followed on the next line by a quoted attribute/map key—such as `min_version = TLSv1_2\n"x-gateway" = "ell"` or `{ a = STRICT_DNS\n"b" = 1 }`—never collides with `InlineBlockExpr`.)
     - Any other lookahead token (including newline-preceded `STRING`, `IDENT`, `","`, `"]"`, `"}"`, `")"`, `EOF`) → `ε` (`LiteralExpr` for `true`/`false`/`null`, else `IdentExpr`).
   - Because every `Expr` and `Block` is self-delimiting (no infix operators), consecutive `Item` statements inside a block require no semicolon and parse unambiguously whether on separate lines or inline (e.g., `address { ip = "127.0.0.1" port = 8443 protocol = UDP }`).

2. **Coverage of All ELL v1 Language Constructs**:
   - **Attributes with bare or quoted keys**: `envoy_api = "v3"`, `"x-gateway" = "ell"`, `"envoy.lb" = "v1"`, `"404" = ...`.
   - **Blocks with 0, 1, or more labels**: `bootstrap {}`, `route {}`, `listener "https_ingress" {}`, `listener "" {}`, `listener_filter "tls_inspector" {}`, `router {}`.
   - **Constructor calls**: `file("...")`, `inline("...")`, `inline_bytes("...")`, `env("...")`, `sds("...")`, `enum(99)`, `enum(-1)`.
   - **Inline block expressions (`InlineBlockExpr`)**: Enables `typed "..." { ... }`, `any "..." { ... }`, `any_raw "..." { ... }`, and `unknown_fields { ... }` as attribute values, `ListExpr` elements (`repeated google.protobuf.Any`), and `ObjectExpr` map values (`map<string, google.protobuf.Any>` such as `typed_per_filter_config` under Tier-1, Tier-2, `--no-sugar`, or `raw {}`):
     ```ell
     typed_per_filter_config = {
       "envoy.filters.http.cors" = typed "envoy.extensions.filters.http.cors.v3.CorsPolicy" {
         allow_credentials = true
       },
       "acme.filters.http.audit" = any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" {
         mode = "STRICT"
       },
     }
     ```
   - **Tier-2 schema-driven blocks**: `typed "envoy.extensions.filters.http.buffer.v3.Buffer" { max_request_bytes = 1MiB }`.
   - **Tier-3 opaque escape hatches**:
     - `raw { dns_lookup_family = "V4_ONLY" }` (valid inside any block)
     - `any "type.googleapis.com/..." { mode = "STRICT" sample_rate = 100 }`
     - `any_raw "type.googleapis.com/..." { value_base64 = "..." }`
     - `unknown_fields { field { number = 99 wire_type = 2 data_base64 = "abc" } }`

---

### 2.4 Lossless CST Design & Trivia Attachment Rules

The CST attaches every whitespace run, newline, and `#` comment to an exact `Token` using the deterministic **Roslyn-style line-ownership rule**:

1. **Trailing Trivia Rule**: After lexing a token $T$, the lexer scans forward on the **same line** collecting `TriviaWhitespace`, `TriviaComment`, and up to and including the **first** `TriviaNewline` into `T.Trailing`. Scanning for `T.Trailing` stops immediately after that first `TriviaNewline` (or at the start of the next token on the same line, or at EOF).
2. **Leading Trivia Rule**: All trivia encountered *after* the previous token's trailing newline (including blank lines, leading indentation, standalone `#` comment lines, and their trailing newlines) attaches to the *next* real token's `Leading` slice.
3. **Top-of-File Trivia**: Comments and blank lines before the first token attach to the first token of `File.Items[0]` (e.g., `Attribute.Key.Leading` or `Block.Type.Leading`). If a file contains only comments/whitespace and zero items, all trivia is stored in `File.EOFTrivia`.
4. **End-of-File Trivia**: All trivia after the final real token's trailing newline up to EOF attaches to `File.EOFTrivia`.
5. **Block-Interior Trailing Comments**: Standalone comments placed at the end of a block before `}` automatically become `Block.RBrace.Leading`. Comments placed on the same line after `{` (e.g., `router { # keep empty`) become `Block.LBrace.Trailing`.

**Lossless Reconstruction Invariant**:
For any valid (or error-recovered) CST produced by `Parse(filename, src)` (absent a stripped UTF-8 BOM):
$$\text{Concat}\big(\forall T \in \text{TokensInOrder}(file): T.\text{Leading} \Vert T.\text{Raw} \Vert T.\text{Trailing}\big) \Vert file.\text{EOFTrivia} =_{\text{bytes}} src$$

---

### 2.5 Error-Recovering Recursive-Descent Parser

The parser (`parser.go`) is designed for IDE-grade resilience and clear multi-error reporting:

1. **Single-Token Lookahead Buffer**: The parser maintains `cur Token` (current token) and `prev Token` (for span end computation and newline-separation checks in `ObjectExpr`).
2. **Nesting Depth Guard**: Every entry into `parseBlock`, `parseInlineBlock`, `parseList`, `parseObject`, or `parseCall` increments `p.depth`. If `p.depth > MaxNestingDepth` (`128`), the parser emits `E1020`, skips tokens until the matching closing delimiter at depth `p.depth`, and returns a `*BadExpr` / `*BadItem` without recursing further.
3. **Diagnostic Cap**: At most `MaxDiagnostics = 100` syntax errors are recorded per file; upon hitting the cap, one `I1001` info diagnostic is appended and further errors are suppressed while recovery completes.
4. **Three-Level Panic-Mode Recovery**:
   - **Item-level synchronization** (`syncToNextItem`): On an unexpected token in `File` or `Block` body (e.g., stray `123` or missing `=`), the parser records the diagnostic, collects skipped tokens into a `*BadItem` (preserving every source byte), and advances until:
     - `TokenEOF` or `}` (let enclosing block close), OR
     - An `IDENT` or `STRING` that starts a new line (indicated by a `TriviaNewline` in the preceding token's `Trailing` or current token's `Leading`).
   - **Expression-level synchronization** (`parseExpr`): If no valid `Expr` starts at `cur`, emit `E1015`, return `&BadExpr{Span: cur.Span}` without consuming closing delimiters (`}`, `]`, `)`) or newline-starting sibling items so the enclosing `Attribute`, `ListExpr`, `ObjectExpr`, or `CallExpr` continues cleanly.
   - **Delimiter-level synchronization** (`syncToClosing`): Inside `[...]`, `{...}`, or `(...)`, if a separator or closing delimiter is missing, emit `E1016`/`E1017`/`E1018` and advance to `,`, the matching closer (`]`, `}`, `)`), an enclosing `}`, or `TokenEOF`. Always advance at least one token on error to guarantee termination in $O(N)$ steps.

---

### 2.6 CST Builder Helpers (for Component 4)

Component 4 ([Reverse Decompiler](04-reverse-decompiler.md)) never constructs raw `Token` or `Trivia` structs manually. Instead, `builder.go` provides concise, type-safe constructors that populate canonical `Raw` token text with zero `diag.Span` and empty `Leading`/`Trailing` trivia:

- Value constructors: `NewString(val string)`, `NewRawString(val string)`, `NewInt(v int64)`, `NewUint(v uint64)`, `NewFloat(v float64)`, `NewBool(v bool)`, `NewNull()`, `NewIdent(name string)`, `NewDuration(sec int64, nanos int32)`, `NewByteSize(bytes uint64, unit ByteUnit)`, `NewList(elems ...Expr)`, `NewObject(entries ...ObjectEntry)`, `NewCall(callee string, args ...Expr)`, `NewInlineBlock(blockType string, labels []string, items ...Item)`.
- Statement constructors: `NewAttribute(key string, val Expr)` (automatically chooses `TokenIdent` when `IsValidIdent(key)` and `TokenString` otherwise, e.g., `"x-gateway"`), `NewQuotedAttribute(key string, val Expr)`, `NewBlock(typ string, labels []string, items ...Item)`, `NewFile(path string, items ...Item)`.
- Layout hint helper: `WithBlankLineBefore(item Item) Item` attaches a single `TriviaNewline` to the first token of `item` so Component 4 can emit canonical blank-line grouping between logical sections inside large blocks (e.g., between `circuit_breakers`, `health_check`, `tls`, `endpoints`, and `raw`) while remaining 100% invariant under `Format(Parse(Format(cst)))`.

---

### 2.7 Canonical Formatter Algorithm (`Format` & `FormatSource`)

`format.go` implements a pure, deterministic CST-to-bytes printer with **no mutable global state**.

#### 2.7.1 Core Layout Rules

| Construct | Canonical Formatting Rule |
|---|---|
| **Indentation** | 2 ASCII spaces per nesting depth (`"  "`). Never tabs. |
| **Line Endings & EOF** | LF (`\n`) exclusively. Non-empty output always ends with exactly one `\n`. Empty file with no comments emits `[]byte{}`. |
| **Top-Level Spacing** | Every top-level `Block` is separated from adjacent top-level items by **exactly one blank line** (`\n\n`). Consecutive top-level attributes (if multiple) have no blank line unless separated by a user blank line (clamped to 1). |
| **Block Header** | `<type>` + (` <label>` for each label) + ` {`. Single space between tokens. |
| **Empty Block** | If `len(Items) == 0` AND no comments exist in `LBrace.Trailing` or `RBrace.Leading`: collapsed to `<header>{}` (no interior space), e.g., `listener_filter "tls_inspector" {}`, `router {}`. |
| **Non-Empty Block** | `<header> {\n`, each child item indented at `depth + 1`, then `<indent(depth)>}`. Leading blank lines immediately after `{` and trailing blank lines immediately before `}` are stripped. |
| **Block-Interior Blank Lines** | Clamped to `0` or `1` blank line between consecutive sibling items (preserving a single blank line if present in parsed trivia or set via `WithBlankLineBefore`; never emitting 2+ consecutive blank lines). |
| **Attribute** | `<key> = <value>` (single space around `=`; no vertical `=` padding across siblings). Quoted keys remain quoted if non-identifier or explicitly quoted (parsed `"x-gateway"` stays `"x-gateway"`). |
| **Lists** | Empty: `[]`. Single-line if no internal comments, no multi-line element, and `indentWidth + inlineWidth <= 80`: `[a, b, c]`. Otherwise multi-line with 1 element per line at `depth + 1` and trailing comma on every element. |
| **Objects** | Empty: `{}`. Single-line if no internal comments, no multi-line value, `len(Entries) <= 2`, and `indentWidth + inlineWidth <= 80`: `{ a = 1, b = 2 }`. Otherwise multi-line at `depth + 1` with trailing comma on every entry. |
| **Constructor Calls** | `<callee>(<arg1>, <arg2>)`. No space before `(`, no interior padding, single space after `,`. |
| **Inline Block Expressions** | Same header/body/empty-collapse rules as `Block`, anchored at the enclosing expression's indentation depth `d`: empty inline block collapses to `<type> <labels...>{}` (e.g., `typed "google.protobuf.Empty" {}`); non-empty inline block emits `<type> <labels...> {\n`, child items indented at `d + 1`, and closing `}` at `d` (followed immediately by `,` when inside a multi-line `ListExpr` or `ObjectExpr`). Any `ListExpr` or `ObjectExpr` containing a non-empty `InlineBlockExpr` is always formatted multi-line. |
| **Strings** | Standard `"..."`: canonical minimal escaping (`\\`, `\"`, `\n`, `\r`, `\t`, `\b`, `\f`, `\uXXXX` for other bytes `< 0x20`). Multiline `"""..."""`: content re-indented cleanly to `depth + 1`, closing `"""` at `depth + 1`. |
| **Numbers / Durations / Byte Sizes** | Preserves exact lexical value; normalizes Unicode `µs`/`μs` in durations to ASCII `us`. |
| **Comments** | Standalone leading comments re-indented to the target node's indentation level; inline trailing comments placed after one space (` # comment`). Trailing spaces inside comment text are trimmed. |
| **Declaration Order** | **Never** reorders blocks, attributes, list elements, or object entries. |

#### 2.7.2 Error-Safe `FormatSource` Contract

```go
func FormatSource(filename string, src []byte) ([]byte, []diag.Diagnostic) {
    file, diags := Parse(filename, src)
    if hasErrors(diags) {
        return nil, diags
    }
    return Format(file), diags
}
```

If `Parse` reports *any* `diag.SeverityError`, `FormatSource` returns `nil, diags` (warnings like `W1001`/`W1002` do not block formatting and are returned alongside the formatted bytes). This guarantees `ell fmt -w` can never corrupt a file with syntax errors.

---

### 2.8 Structural Comment Re-Attachment Algorithm (`MergeComments`)

`MergeComments(existing, target *File) *File` enables lossless comment preservation during `ell decompile --merge-comments existing.ell` without polluting Envoy xDS protobufs with proprietary metadata:

1. **Pure Cloning**: Deep-copies `target` into `out` so neither `existing` nor `target` is mutated.
2. **Structural Path Keying**: Walks `existing` in deterministic pre-order and builds an ordered index of `commentBundle` records (preserving `(leadingComments, inlineTrailingComment, rbraceDanglingComments)` and tracking a `matched bool` flag per bundle) keyed by structural path:
   - **File Header**: Leading comments on `existing.Items[0]` separated from `Items[0]` by ≥1 blank line → key `"$file.header"`.
   - **File Footer**: Comments in `existing.EOFTrivia` prior to any `# ell:unmatched-comments` sentinel → key `"$file.footer"`. Any comments already following `# ell:unmatched-comments` in `existing.EOFTrivia` are recorded as pre-existing unmatched comments (without duplicating the sentinel header on repeated merges).
   - **Attribute**: `<parentPath>/attr:<key>` (disambiguated by `#<ordinal>` if repeated keys occur in `raw`/`unknown_fields`). Comments inside `InlineBlockExpr` values are keyed under `<parentPath>/attr:<key>/block:<type>[<labels>]` (or `<parentPath>/attr:<key>/entry:<mapKey>/block:<type>[<labels>]` inside `ObjectExpr`).
   - **Labeled Block**: `<parentPath>/block:<type>[<label0>,<label1>,...]` (disambiguated by `#<ordinal>` only when duplicate `(type, labels)` siblings exist under the same parent).
   - **Unlabeled Block** (e.g., `filter_chain`, `route`, `locality`): `<parentPath>/block:<type>#<ordinal>` (0-based ordinal among unlabeled siblings of the same `type` under `<parentPath>`).
3. **Attachment Pass**: Walks `out` computing identical structural path keys, marking each consumed bundle `matched = true`:
   - Prepends matched `leadingComments` to the item's first token `Leading` trivia (deduplicating identical comment lines).
   - Appends matched `inlineTrailingComment` to `Attribute` last token `Trailing` or `Block.LBrace.Trailing`.
   - Prepends matched `rbraceDanglingComments` to `Block.RBrace.Leading`.
   - Attaches `"$file.header"` before `out.Items[0]` (followed by a single blank line `TriviaNewline`) and `"$file.footer"` to `out.EOFTrivia`.
4. **Lossless Orphan Preservation Contract (`VC-5.3`)**: Every comment bundle from `existing` with `matched == false` (e.g., comments from a deleted cluster, renamed route, or removed attribute) plus any prior unmatched comments is **preserved losslessly** rather than dropped. `MergeComments` appends them in deterministic original source order to `out.EOFTrivia`, separated from preceding content/footer trivia by a blank line and preceded by the canonical sentinel comment `# ell:unmatched-comments` (`Trivia{Kind: TriviaComment, Text: "# ell:unmatched-comments"}`). Component 5 ([CLI Tooling & UX](05-cli-tooling-ux.md)) inspects `merged.EOFTrivia` after `# ell:unmatched-comments` to count preserved orphan comments and emit warning `W5002`.

---

## 3. Public Interfaces & Data Contracts

All exported types and function signatures below match `SPEC.md` §4.2 verbatim.

### 3.1 Core Token, Trivia & CST Types (`internal/syntax`)

```go
package syntax

import "github.com/envoy-little-lang/ell/internal/diag"

type TriviaKind uint8

const (
	TriviaWhitespace TriviaKind = iota + 1
	TriviaNewline
	TriviaComment
)

type Trivia struct {
	Kind TriviaKind
	Text string
	Span diag.Span
}

type TokenKind uint8

const (
	TokenIdent TokenKind = iota + 1
	TokenString
	TokenRawString
	TokenNumber
	TokenDuration
	TokenByteSize
	TokenPunct
	TokenEOF
	TokenInvalid
)

type Token struct {
	Kind     TokenKind // Ident, String, RawString, Number, Duration, ByteSize, Punct, EOF, Invalid
	Raw      string
	Leading  []Trivia
	Trailing []Trivia
	Span     diag.Span
}

type File struct {
	Path      string
	Items     []Item // *Attribute, *Block (or *BadItem on error recovery)
	EOFTrivia []Trivia
	Span      diag.Span
}

// Item is implemented by *Attribute, *Block, and *BadItem.
type Item interface {
	itemNode()
	NodeSpan() diag.Span
}

type Attribute struct {
	Key    Token // Ident or String token
	Equals Token
	Value  Expr
	Span   diag.Span
}

type Block struct {
	Type   Token   // Ident token (e.g., "listener", "route", "typed")
	Labels []Token // Zero or more String tokens (e.g., "https_ingress")
	LBrace Token
	Items  []Item
	RBrace Token
	Span   diag.Span
}

// BadItem preserves skipped tokens during panic-mode error recovery.
// Never present in a File when Parse returns zero SeverityError diagnostics.
type BadItem struct {
	Tokens []Token
	Span   diag.Span
}
```

### 3.2 Expression Hierarchy (`Expr`)

```go
// Expr is implemented by *LiteralExpr (string, signed int/float, bool, null),
// *IdentExpr, *DurationExpr, *ByteSizeExpr, *ListExpr, *ObjectExpr (ident or string keys),
// *CallExpr (e.g., file("..."), inline("..."), enum(99)),
// *InlineBlockExpr (IDENT STRING* "{" Item* "}" in expression position, e.g. typed/any/any_raw/unknown_fields),
// and *BadExpr (error recovery).
type Expr interface {
	exprNode()
	NodeSpan() diag.Span
}

type LiteralKind uint8

const (
	LiteralString LiteralKind = iota + 1 // Double-quoted "..." or raw multiline """..."""
	LiteralInt                           // Signed/unsigned integer token (no '.' or 'e'/'E')
	LiteralFloat                         // Floating-point number token (contains '.' or 'e'/'E')
	LiteralBool                          // Contextual true / false
	LiteralNull                          // Contextual null
)

type LiteralExpr struct {
	Kind  LiteralKind
	Token Token
	// Decoded values populated by parser/builders for zero-overhead consumption by Component 3:
	StrVal   string  // Valid when Kind == LiteralString (unescaped / dedented)
	BoolVal  bool    // Valid when Kind == LiteralBool
	FloatVal float64 // Valid when Kind == LiteralFloat
	// Note: Integer raw text is kept in Token.Raw; exact typed parsing via Int64Value() / Uint64Value().
	Span diag.Span
}

func (e *LiteralExpr) Int64Value() (int64, error)
func (e *LiteralExpr) Uint64Value() (uint64, error)

type IdentExpr struct {
	Token Token // TokenIdent (e.g., LEAST_REQUEST, STRICT_DNS, TLSv1_2)
	Span  diag.Span
}

type DurationExpr struct {
	Token   Token // TokenDuration (e.g., 30s, 1m30s, 1.5s, -5s)
	Seconds int64 // Exact google.protobuf.Duration seconds component
	Nanos   int32 // Exact google.protobuf.Duration nanos component (same sign as Seconds when non-zero)
	Span    diag.Span
}

type ByteUnit string

const (
	UnitB   ByteUnit = "B"
	UnitKB  ByteUnit = "KB"
	UnitMB  ByteUnit = "MB"
	UnitGB  ByteUnit = "GB"
	UnitTB  ByteUnit = "TB"
	UnitKiB ByteUnit = "KiB"
	UnitMiB ByteUnit = "MiB"
	UnitGiB ByteUnit = "GiB"
	UnitTiB ByteUnit = "TiB"
)

type ByteSizeExpr struct {
	Token Token    // TokenByteSize (e.g., 64KiB, 1MiB)
	Bytes uint64   // Exact decoded byte count (e.g., 65536, 1048576)
	Unit  ByteUnit // Original unit suffix
	Span  diag.Span
}

type ListExpr struct {
	LBracket Token
	Elements []Expr
	Commas   []Token // Preserves exact comma trivia on parsed lists
	RBracket Token
	Span     diag.Span
}

type ObjectEntry struct {
	Key    Token // TokenIdent or TokenString
	Equals Token
	Value  Expr
	Comma  Token // Zero Token if omitted on final or newline-separated entry
	Span   diag.Span
}

type ObjectExpr struct {
	LBrace  Token
	Entries []ObjectEntry
	RBrace  Token
	Span    diag.Span
}

type CallExpr struct {
	Callee Token // TokenIdent (e.g., "file", "inline", "inline_bytes", "env", "sds", "enum")
	LParen Token
	Args   []Expr
	Commas []Token
	RParen Token
	Span   diag.Span
}

// InlineBlockExpr represents a block appearing in expression position
// (e.g., typed "..." { ... }, any "..." { ... }, any_raw "..." { ... }, unknown_fields { ... })
// inside attribute values, ListExpr elements, or ObjectExpr map entries.
type InlineBlockExpr struct {
	Type   Token   // TokenIdent (e.g., "typed", "any", "any_raw", "unknown_fields")
	Labels []Token // Zero or more TokenString labels (same line as Type)
	LBrace Token
	Items  []Item
	RBrace Token
	Span   diag.Span
}

// BadExpr is an error-recovery placeholder; never present when Parse has no SeverityError.
type BadExpr struct {
	Tokens []Token
	Span   diag.Span
}
```

### 3.3 Top-Level Entry Points & CST Builder API

```go
// Primary entry points (locked by SPEC.md §4.2)
func Parse(filename string, src []byte) (*File, []diag.Diagnostic)
func Format(file *File) []byte
func FormatSource(filename string, src []byte) ([]byte, []diag.Diagnostic)
func MergeComments(existing, target *File) *File

// Canonical sentinel comment emitted in EOFTrivia by MergeComments when unmatched
// orphan comments from existing are preserved losslessly (inspected by Component 5 for W5002).
const UnmatchedCommentsSentinel = "# ell:unmatched-comments"

// String/label decoding helpers
func UnquoteString(tok Token) (string, error)
func IsValidIdent(s string) bool

// CST Builder Helpers (for Component 4 synthesized CSTs; zero spans & nil trivia)
func NewFile(path string, items ...Item) *File
func NewBlock(blockType string, labels []string, items ...Item) *Block
func NewAttribute(key string, value Expr) *Attribute
func NewQuotedAttribute(key string, value Expr) *Attribute
func NewString(val string) *LiteralExpr
func NewRawString(val string) *LiteralExpr
func NewInt(val int64) *LiteralExpr
func NewUint(val uint64) *LiteralExpr
func NewFloat(val float64) *LiteralExpr
func NewBool(val bool) *LiteralExpr
func NewNull() *LiteralExpr
func NewIdent(name string) *IdentExpr
func NewDuration(seconds int64, nanos int32) *DurationExpr
func NewByteSize(bytes uint64, unit ByteUnit) *ByteSizeExpr
func NewList(elems ...Expr) *ListExpr
func NewObject(entries ...ObjectEntry) *ObjectExpr
func NewObjectEntry(key string, value Expr) ObjectEntry
func NewCall(callee string, args ...Expr) *CallExpr
func NewInlineBlock(blockType string, labels []string, items ...Item) *InlineBlockExpr
func WithBlankLineBefore(item Item) Item

// CST limits (exported constants for testing/conformance)
const (
	MaxNestingDepth = 128
	MaxDiagnostics  = 100
)
```

### 3.4 Diagnostic Code Catalog (`E1xxx` / `W1xxx` / `I1xxx`)

Component 1 exclusively owns the `1000`–`1999` diagnostic namespace:

| Code | Severity | Condition | Actionable Hint Example |
|---|---|---|---|
| `E1001` | Error | Invalid UTF-8 byte sequence in source | `"Ensure the .ell file is valid UTF-8."` |
| `E1002` | Error | Unterminated `"..."` string, raw newline/control char in string, or invalid escape/lone surrogate | `"Close string with '\"' or use '\"\"\"...\"\"\"' for multiline strings."` |
| `E1003` | Error | Unterminated `"""..."""` raw string, content on opening/closing delimiter line, or insufficient/mixed dedent prefix | `"Indent all non-empty lines at least as far as the closing '\"\"\"'."` |
| `E1004` | Error | Malformed numeric literal (leading zero like `0600`, trailing `.`, incomplete exponent) | `"Use decimal integers without leading zeros (e.g., 384 instead of 0600)."` |
| `E1005` | Error | Malformed duration literal (duplicate/out-of-order compound unit, fractional compound, sub-ns precision, or `Duration` range overflow) | `"Use strictly descending units (e.g., 1m30s) or a single fractional unit (e.g., 1.5s)."` |
| `E1006` | Error | Unknown numeric unit suffix (e.g., `10kb`, `5d`) | `"Unknown unit 'kb'; valid byte units are B, KB, MB, GB, TB, KiB, MiB, GiB, TiB."` |
| `E1007` | Error | Invalid byte-size literal (negative `-64KiB`, fractional `1.5MiB`, or `uint64` overflow) | `"Byte sizes must be non-negative integers (e.g., 1536KiB)."` |
| `E1008` | Error | Unexpected character or unsupported comment delimiter (`//`, `/*`, `;`) | `"ELL uses '#' for line comments."` |
| `E1009` | Error | Illegal ASCII control character outside string or comment | `"Remove non-printable control character."` |
| `E1010` | Error | Expected attribute or block statement, found unexpected token | `"Statements must be 'key = value' or 'block_type \"label\" { ... }'."` |
| `E1011` | Error | Expected `=` after quoted string key in statement position | `"Quoted strings may only start attributes ('\"key\" = value'), not block types."` |
| `E1012` | Error | Expected `=`, string label, or `{` after identifier in statement position | `"Add '= <value>' for an attribute or '{ ... }' for a block."` |
| `E1013` | Error | Expected `{` after block label(s) | `"Open the block body with '{'."` |
| `E1014` | Error | Unclosed block — reached EOF before matching `}` | `"Add matching '}' to close block opened at line N."` |
| `E1015` | Error | Missing or invalid expression in value/element/argument position | `"Expected a string, number, duration, byte size, identifier, list, object, call, or inline block."` |
| `E1016` | Error | Expected `,` or `]` inside list literal (or unclosed `[`) | `"Separate list elements with ',' and close with ']'."` |
| `E1017` | Error | Expected identifier/string key, `=`, separator, or `}` inside object literal | `"Object entries have the form 'key = value'."` |
| `E1018` | Error | Expected `,` or `)` inside constructor call (or unclosed `(`) | `"Close call arguments with ')'."` |
| `E1019` | Error | Unexpected closing delimiter (`}`, `]`, `)`) with no matching opener | `"Remove extra closing delimiter."` |
| `E1020` | Error | Nesting depth exceeds `MaxNestingDepth` (128) | `"Reduce block/list/object nesting depth below 128."` |
| `W1001` | Warning | Leading UTF-8 BOM (`U+FEFF`) detected and stripped | `"Run 'ell fmt -w' to save without BOM."` |
| `W1002` | Warning | Non-ASCII micro unit `µs`/`μs` in duration literal | `"Run 'ell fmt -w' to normalize to ASCII 'us'."` |
| `I1001` | Info | Diagnostic cap (`MaxDiagnostics = 100`) reached; further syntax errors suppressed | `"Fix earlier syntax errors to reveal any remaining diagnostics."` |

---

## 4. Bidirectional Translation Walkthrough (Canonical Example)

This section traces the canonical `gateway.ell` example from `SPEC.md` §5.1 through both the **Forward** (source → CST) and **Reverse** (synthesized CST → formatted ELL + comment merge) pipelines of `internal/syntax`.

### 4.1 Forward Walkthrough: `gateway.ell` → Lex → Parse → Lossless CST

#### Step 1: Lexical Token & Trivia Stream (Lines 1–5)

Input bytes (lines 1–5 of `gateway.ell`):
```ell
# Canonical ELL example: HTTPS API gateway exercising Tier-1, Tier-2, and Tier-3 constructs.

envoy_api = "v3"

bootstrap {
```

Exact token stream produced by `lexer.go`:

| # | `Kind` | `Raw` | `Span` (`Start` → `End`) | `Leading` Trivia | `Trailing` Trivia |
|---|---|---|---|---|---|
| 0 | `TokenIdent` | `"envoy_api"` | `94 (3:1)` → `103 (3:10)` | `[Comment("# Canonical ELL example: ... constructs.", 0..92), Newline("\n", 92..93), Newline("\n", 93..94)]` | `[Whitespace(" ", 103..104)]` |
| 1 | `TokenPunct` | `"="` | `104 (3:11)` → `105 (3:12)` | `[]` | `[Whitespace(" ", 105..106)]` |
| 2 | `TokenString` | `"\"v3\""` | `106 (3:13)` → `110 (3:17)` | `[]` | `[Newline("\n", 110..111)]` |
| 3 | `TokenIdent` | `"bootstrap"` | `112 (5:1)` → `121 (5:10)` | `[Newline("\n", 111..112)]` | `[Whitespace(" ", 121..122)]` |
| 4 | `TokenPunct` | `"{"` | `122 (5:11)` → `123 (5:12)` | `[]` | `[Newline("\n", 123..124)]` |

Notice:
- Byte offsets are strictly contiguous: `[0..92) + [92..93) + [93..94) + [94..103) + [103..104) + [104..105) + [105..106) + [106..110) + [110..111) + [111..112) + [112..121) + [121..122) + [122..123) + [123..124)`. Zero bytes lost.
- The blank line on line 4 (`\n` at `111..112`) attaches to `bootstrap.Leading`, cleanly separating the `envoy_api` attribute from the `bootstrap` block.

#### Step 2: Parsed CST Excerpt (Exercising All Syntactic Forms in `gateway.ell`)

```text
File(Path: "gateway.ell", Span: 1:1..149:2)
├── Attribute(Span: 3:1..3:17)
│   ├── Key:   Token(Ident, "envoy_api", Leading: [Comment(1:1..1:93), "\n", "\n"])
│   └── Value: LiteralExpr(LiteralString, StrVal: "v3", Raw: `"v3"`)
├── Block(Type: "bootstrap", Labels: [], Span: 5:1..14:2)
│   ├── Block(Type: "node", Labels: [], Span: 6:3..9:4) ...
│   └── Block(Type: "admin", Labels: [], Span: 11:3..13:4) ...
├── Block(Type: "listener", Labels: ["https_ingress"], Span: 16:1..100:2)
│   ├── Attribute(Key: Ident("address"), Value: LiteralString("0.0.0.0:8443"))
│   ├── Block(Type: "listener_filter", Labels: ["tls_inspector"], Items: [], Span: 19:3..19:37)
│   └── Block(Type: "filter_chain", Labels: [], Span: 21:3..99:4)
│       ├── Block(Type: "match") { Attribute("server_names", ListExpr([LiteralString("api.example.com")])) }
│       ├── Block(Type: "tls")
│       │   ├── Block(Type: "certificate")
│       │   │   ├── Attribute("chain", CallExpr(Callee: "file", Args: [LiteralString("/etc/envoy/certs/api.crt")]))
│       │   │   └── Attribute("private_key", CallExpr(Callee: "file", Args: [LiteralString("/etc/envoy/certs/api.key")]))
│       │   ├── Attribute("alpn_protocols", ListExpr([LiteralString("h2"), LiteralString("http/1.1")]))
│       │   └── Attribute("min_version", IdentExpr("TLSv1_2"))
│       └── Block(Type: "http_connection_manager")
│           ├── Attribute("stat_prefix", LiteralString("ingress_http"))
│           ├── Attribute("use_remote_address", LiteralBool(false))
│           ├── Attribute("stream_idle_timeout", DurationExpr(Seconds: 30, Nanos: 0, Raw: "30s"))
│           ├── Block(Type: "access_log", Labels: ["file"]) { Attribute("path", LiteralString("/dev/stdout")) }
│           ├── Block(Type: "route_config", Labels: ["local_routes"])
│           │   └── Block(Type: "virtual_host", Labels: ["api_vhost"])
│           │       ├── Attribute("domains", ListExpr([LiteralString("api.example.com")]))
│           │       ├── Block(Type: "route", Labels: [])
│           │       │   ├── Block(Type: "match") { Attribute("prefix", LiteralString("/v1/")) }
│           │       │   ├── Block(Type: "forward") { ... retry_on = ["5xx", "reset"], num_retries = 3 }
│           │       │   └── Block(Type: "request_headers")
│           │       │       └── Block(Type: "add")
│           │       │           └── Attribute(Key: Token(String, `"x-gateway"`), Value: LiteralString("ell"))
│           │       └── Block(Type: "route", Labels: [])
│           │           ├── Block(Type: "match") { Attribute("exact", LiteralString("/healthz")) }
│           │           └── Block(Type: "direct_response")
│           │               ├── Attribute("status", LiteralInt(Raw: "200"))
│           │               └── Attribute("body", CallExpr(Callee: "inline", Args: [LiteralString("ok\n")]))
│           └── Block(Type: "http_filters")
│               ├── Block(Type: "filter", Labels: ["envoy.filters.http.buffer"],
│               │         Type.Leading: [Comment("# Tier-2: Registered Envoy v3 extension...")])
│               │   └── Block(Type: "typed", Labels: ["envoy.extensions.filters.http.buffer.v3.Buffer"])
│               │       └── Attribute("max_request_bytes", ByteSizeExpr(Bytes: 1048576, Unit: "MiB", Raw: "1MiB"))
│               ├── Block(Type: "filter", Labels: ["acme.filters.http.audit"],
│               │         Type.Leading: [Newline, Comment("# Tier-3: Unregistered custom extension...")])
│               │   └── Block(Type: "any", Labels: ["type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"])
│               │       ├── Attribute("mode", LiteralString("STRICT"))
│               │       └── Attribute("sample_rate", LiteralInt(Raw: "100"))
│               └── Block(Type: "router", Labels: [], Items: [],
│                         Type.Leading: [Newline, Comment("# Tier-1: Built-in sugared HTTP filter")])
└── Block(Type: "cluster", Labels: ["backend_api"], Span: 102:1..149:2)
    ├── Attribute("type", IdentExpr("STRICT_DNS"))
    ├── Attribute("connect_timeout", DurationExpr(Seconds: 2, Nanos: 0, Raw: "2s"))
    ├── Attribute("lb_policy", IdentExpr("LEAST_REQUEST"))
    ├── Attribute("per_connection_buffer_limit", ByteSizeExpr(Bytes: 65536, Unit: "KiB", Raw: "64KiB"))
    ├── Block(Type: "circuit_breakers") { Block("default") { Attribute("max_connections", LiteralInt("0")) } }
    ├── Block(Type: "health_check") { ... Block("http") { Attribute("path", LiteralString("/healthz")) } }
    ├── Block(Type: "tls") { ... Attribute("trusted_ca", CallExpr("file", [LiteralString("/etc/ssl/certs/ca.pem")])) }
    ├── Block(Type: "endpoints") { Block("locality") { ... } }
    └── Block(Type: "raw", Type.Leading: [Newline, Comment("# Tier-3: Escape hatch...")])
        └── Attribute("dns_lookup_family", LiteralString("V4_ONLY"))
```

Component 3 (`internal/compiler`) consumes this CST directly, reading `LiteralBool(false)` for `use_remote_address`, `LiteralInt("0")` for `max_connections`, `ByteSizeExpr(1048576)` for `max_request_bytes`, and exact `diag.Span`s for any semantic error.

---

### 4.2 Reverse Walkthrough: Synthesized CST → `syntax.Format` & `syntax.MergeComments`

When Component 4 (`internal/decompiler`) decompiles the Envoy Bootstrap YAML corresponding to `gateway.ell`, it emits a synthesized CST using `internal/syntax` builders (all `Span`s zero, no user comments):

```go
file := syntax.NewFile("",
	syntax.NewAttribute("envoy_api", syntax.NewString("v3")),
	syntax.NewBlock("bootstrap", nil,
		syntax.NewBlock("node", nil,
			syntax.NewAttribute("id", syntax.NewString("edge-proxy-1")),
			syntax.NewAttribute("cluster", syntax.NewString("edge-gateway")),
		),
		syntax.WithBlankLineBefore(syntax.NewBlock("admin", nil,
			syntax.NewAttribute("address", syntax.NewString("127.0.0.1:9901")),
		)),
	),
	syntax.NewBlock("listener", []string{"https_ingress"},
		syntax.NewAttribute("address", syntax.NewString("0.0.0.0:8443")),
		syntax.WithBlankLineBefore(syntax.NewBlock("listener_filter", []string{"tls_inspector"})),
		syntax.WithBlankLineBefore(syntax.NewBlock("filter_chain", nil,
			// ... match, tls, http_connection_manager with:
			// syntax.NewAttribute("use_remote_address", syntax.NewBool(false)),
			// syntax.NewAttribute("stream_idle_timeout", syntax.NewDuration(30, 0)),
			// syntax.NewAttribute("x-gateway", syntax.NewString("ell")), // auto-quoted!
			// syntax.NewAttribute("body", syntax.NewCall("inline", syntax.NewString("ok\n"))),
			// syntax.NewBlock("http_filters", nil,
			//   syntax.NewBlock("filter", []string{"envoy.filters.http.buffer"},
			//     syntax.NewBlock("typed", []string{"envoy.extensions.filters.http.buffer.v3.Buffer"},
			//       syntax.NewAttribute("max_request_bytes", syntax.NewByteSize(1048576, syntax.UnitMiB)),
			//     ),
			//   ),
			//   syntax.WithBlankLineBefore(syntax.NewBlock("filter", []string{"acme.filters.http.audit"},
			//     syntax.NewBlock("any", []string{"type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"},
			//       syntax.NewAttribute("mode", syntax.NewString("STRICT")),
			//       syntax.NewAttribute("sample_rate", syntax.NewInt(100)),
			//     ),
			//   )),
			//   syntax.WithBlankLineBefore(syntax.NewBlock("router", nil)),
			// ),
		)),
	),
	syntax.NewBlock("cluster", []string{"backend_api"},
		syntax.NewAttribute("type", syntax.NewIdent("STRICT_DNS")),
		syntax.NewAttribute("connect_timeout", syntax.NewDuration(2, 0)),
		syntax.NewAttribute("lb_policy", syntax.NewIdent("LEAST_REQUEST")),
		syntax.NewAttribute("per_connection_buffer_limit", syntax.NewByteSize(65536, syntax.UnitKiB)),
		syntax.WithBlankLineBefore(syntax.NewBlock("circuit_breakers", nil,
			syntax.NewBlock("default", nil,
				syntax.NewAttribute("max_connections", syntax.NewUint(0)),
			),
		)),
		// ... health_check, tls, endpoints ...
		syntax.WithBlankLineBefore(syntax.NewBlock("raw", nil,
			syntax.NewAttribute("dns_lookup_family", syntax.NewString("V4_ONLY")),
		)),
	),
)
```

1. **Formatting (`syntax.Format(file)`)**:
   - Auto-quotes `"x-gateway"` because `IsValidIdent("x-gateway") == false` (hyphen).
   - Collapses empty blocks `listener_filter "tls_inspector" {}` and `router {}` onto single lines.
   - Emits `envoy_api = "v3"`, `bootstrap { ... }`, `listener "https_ingress" { ... }`, and `cluster "backend_api" { ... }` separated by single blank lines, with 2-space indentation and trailing `\n`.
   - Produces the **exact** canonical `gateway.ell` text (minus user comments) from `SPEC.md` §5.1.
2. **Comment Re-Attachment (`ell decompile --merge-comments gateway.ell`)**:
   - Component 5 parses existing `gateway.ell` via `syntax.Parse` and invokes `merged := syntax.MergeComments(existingCST, decompiled.CST)`.
   - Structural path matching restores all 5 user comments:
     - `$file.header` → `# Canonical ELL example: HTTPS API gateway exercising Tier-1, Tier-2, and Tier-3 constructs.`
     - `block:listener["https_ingress"]/block:filter_chain#0/block:http_connection_manager#0/block:http_filters#0/block:filter["envoy.filters.http.buffer"]` → `# Tier-2: Registered Envoy v3 extension rendered via SchemaRegistry`
     - `.../block:http_filters#0/block:filter["acme.filters.http.audit"]` → `# Tier-3: Unregistered custom extension preserved losslessly via Any escape hatch`
     - `.../block:http_filters#0/block:router#0` → `# Tier-1: Built-in sugared HTTP filter`
     - `block:cluster["backend_api"]/block:raw#0` → `# Tier-3: Escape hatch for any unmodeled Envoy protobuf fields on a Tier-1 resource`
   - `syntax.Format(merged)` then reproduces `gateway.ell` **byte-for-byte including all comments**.

---

## 5. Round-Trip Fidelity, Edge Cases & Failure Modes

### 5.1 Alignment with ADR-005 Invariants

- **Formatter Idempotence (Invariant 2)**: $\forall e \in \text{ValidELL}: \text{FormatSource}(\text{FormatSource}(e)) =_{\text{bytes}} \text{FormatSource}(e)$. Every layout decision (2-space indent, single- vs. multi-line list/object threshold at 80 columns, empty block collapse, blank-line clamping to `{0, 1}`, ASCII `us` normalization, canonical string escaping, dedented multiline re-indent) is a pure projection onto a fixed point.
- **Canonical Decompile Idempotence (Invariant 2)**: Synthesized CSTs formatted by `syntax.Format` satisfy $\text{Format}(\text{Parse}(\text{Format}(\text{cst}))) =_{\text{bytes}} \text{Format}(\text{cst})$.
- **Determinism (Invariant 3)**: Zero Go map iteration in `Parse`, `Format`, or `MergeComments`; all collections are slices in deterministic source or builder order.
- **Syntax Preservation for Proto3 Presence & Empty Submessages (Invariant 4)**:
  - Explicit zero/false literals (`use_remote_address = false`, `max_connections = 0`, `weight = 0`) are preserved distinctly in CST (`LiteralBool(false)`, `LiteralInt("0")`) and never elided by the formatter.
  - Empty blocks (`router {}`, `listener_filter "tls_inspector" {}`, `http {}`) remain distinct `*Block` nodes with `len(Items) == 0`.
  - Empty string labels (`listener "" {}`) are stored as `Token{Kind: TokenString, Raw: `""`}` in `Block.Labels` (`len(Labels) == 1`), cleanly distinct from unlabeled blocks (`route {}`, `len(Labels) == 0`).

### 5.2 Edge Cases & Failure Modes

| Edge Case / Failure Mode | Handling in `internal/syntax` |
|---|---|
| **Syntax errors during `ell fmt -w`** | `FormatSource` checks `hasErrors(diags)` and returns `nil, diags`; refuses to emit partial/rewritten bytes, preventing data loss. |
| **CRLF (`\r\n`) input files** | Lexer tracks `Line`/`Column` cleanly across `\r\n`; `Format` emits canonical LF (`\n`). Inside `"""..."""`, `\r\n` normalizes to `\n` on decode; literal `\r` requires `"..."` with `\r` escape. |
| **Strings containing `"""` or control chars** | `NewRawString` checks if the value contains `"""`, `\r`, or ASCII control bytes `< 0x20` (other than `\n`/`\t`); if so, it automatically falls back to standard `"..."` with canonical escaping so round-trip is always valid and lossless. |
| **Multi-byte UTF-8 characters & emoji** | `diag.Pos.Offset` tracks exact 0-based byte offset; `diag.Pos.Column` increments by 1 per UTF-8 rune (`utf8.DecodeRune`), ensuring accurate caret alignment in CLI diagnostics and LSP/SARIF reports. |
| **Signed numbers & `uint64` extremes** | `LiteralExpr` retains exact `Token.Raw` so `int64` (`-9223372036854775808`) and `uint64` (`18446744073709551615`) parse via `Int64Value()` / `Uint64Value()` without `float64` precision loss. |
| **Large `google.protobuf.Duration` values** | `DurationExpr` stores `(Seconds int64, Nanos int32)` directly rather than Go's `time.Duration` (which overflows at ±290 years), covering the full ±10,000-year `durationpb.Duration` range. |
| **Inline multi-statement blocks & inline block expressions** | `address { ip = "127.0.0.1" port = 8443 }` parses unambiguously (LL(1)) and formats onto multi-line canonical form. In expression position, `InlineBlockExpr` requires string labels on the same line as the block type so `min_version = TLSv1_2\n"x-gateway" = "ell"` never collides with `typed "..." { ... }`. |
| **Comment-only / empty files** | Empty input parses to `&File{Items: nil, EOFTrivia: nil}` and formats to `[]byte{}`. Comment-only input stores comments in `File.EOFTrivia` and preserves them verbatim. |
| **Empty block containing a comment** | `router {\n  # keep default\n}` is NOT collapsed to `router {}` because `RBrace.Leading` contains a `TriviaComment`; formatted as a multi-line block preserving the comment. |
| **Pathological nesting / fuzz inputs** | `MaxNestingDepth = 128` guards parser recursion (`E1020`); `MaxDiagnostics = 100` bounds diagnostic slice growth (`I1001`); recovery always advances ≥1 token preventing infinite loops. |
| **Orphan & unlabeled block comments in `MergeComments`** | Unmatched/orphan comments from `existing` (e.g., from deleted resources) are never silently dropped: `MergeComments` appends them deterministically to `merged.EOFTrivia` preceded by `# ell:unmatched-comments` (allowing Component 5 to count them and emit `W5002`). Unlabeled siblings (e.g., two `route {}` blocks) key by type + 0-based ordinal (`block:route#0`, `block:route#1`); named blocks (`route "api" {}`) match stably regardless of reordering. |

---

## 6. Cross-Component Dependencies & Boundary Guarantees

### 6.1 Consumes From

| Provider Component | Package | Imported Symbols | Contract & Invariant |
|---|---|---|---|
| [Component 2](02-ir-schema-registry.md) | `internal/diag` | `diag.Pos`, `diag.Span`, `diag.Severity`, `diag.SeverityError`, `diag.SeverityWarning`, `diag.SeverityInfo`, `diag.Diagnostic` | Sole internal dependency of `internal/syntax`. `internal/diag` MUST remain a leaf package with zero upward dependencies to keep the package DAG acyclic. |

### 6.2 Provides To

| Consumer Component | Package(s) | Provided Symbols | Boundary Guarantee |
|---|---|---|---|
| [Component 3](03-forward-compiler.md) | `internal/compiler` | `syntax.Parse`, `File`, `Item`, `Attribute`, `Block`, `Token`, `Expr` variants (`LiteralExpr`, `IdentExpr`, `DurationExpr`, `ByteSizeExpr`, `ListExpr`, `ObjectExpr`, `CallExpr`, `InlineBlockExpr`, `BadExpr`), `Int64Value`, `Uint64Value`, `UnquoteString` | Every parsed node carries valid `NodeSpan()`; when `Parse` returns zero `SeverityError` diagnostics, the CST contains zero `*BadItem`/`*BadExpr` nodes and all `DurationExpr`/`ByteSizeExpr`/`LiteralExpr` values are lexically validated. |
| [Component 4](04-reverse-decompiler.md) | `internal/decompiler` | CST builders (`NewFile`, `NewBlock`, `NewAttribute`, `NewQuotedAttribute`, `NewString`, `NewRawString`, `NewInt`, `NewUint`, `NewFloat`, `NewBool`, `NewNull`, `NewIdent`, `NewDuration`, `NewByteSize`, `NewList`, `NewObject`, `NewObjectEntry`, `NewCall`, `NewInlineBlock`, `WithBlankLineBefore`), `*syntax.InlineBlockExpr`, `syntax.Format` | Synthesized CSTs with zero spans and empty trivia format deterministically into canonical ELL that satisfies `Format(Parse(Format(cst))) == Format(cst)`. |
| [Component 5](05-cli-tooling-ux.md) | `cmd/ell`, `internal/cli` | `syntax.Parse`, `syntax.Format`, `syntax.FormatSource`, `syntax.MergeComments`, `syntax.UnmatchedCommentsSentinel` | `FormatSource` returns `nil, diags` on any parse error (safe for `ell fmt -w`); `MergeComments(existing, target)` is pure (non-mutating), produces a `Format`-ready `*File`, and preserves all unmatched/orphan comments in `merged.EOFTrivia` under `# ell:unmatched-comments` so Component 5 can count them and emit `W5002`. |
| [Component 6](06-verification-conformance.md) | `test/conformance`, `test/fuzz` | `syntax.Parse`, `syntax.Format`, `syntax.FormatSource`, `syntax.MergeComments`, `MaxNestingDepth` | Supports automated formatter idempotence checks, lossless CST byte-reconstruction checks, and native Go fuzzing (`FuzzParseFormat`) without panics or OOMs. |

---

## 7. Testing, Performance & Verification Strategy

### 7.1 Test Suites

1. **Lexer Unit & Table-Driven Tests (`lexer_test.go`)**:
   - Every token kind, escape sequence (including UTF-16 surrogate pairs, `\UXXXXXXXX`, lone surrogate rejection), `"""..."""` dedent cases (valid, mixed tabs/spaces, under-indented, blank interior lines), signed integers/floats/exponents, leading-zero rejection (`0600`), compound/fractional/negative/overflow durations, SI & IEC byte sizes, Unicode `µs` warning (`W1002`), UTF-8 BOM (`W1001`), and multi-byte UTF-8 column/offset accuracy.
   - **Byte-for-Byte Lossless Property**: On every valid test fixture, re-emitting all tokens (`Leading + Raw + Trailing`) plus `EOFTrivia` equals the original input bytes identically.
2. **Parser Golden & Error-Recovery Corpus (`parser_test.go`, `testdata/parse/`)**:
   - Golden CST dumps for `gateway.ell` and every Tier-1/2/3 grammatical pattern (`typed`, `any`, `any_raw`, `raw`, `unknown_fields` as both `Block` and `InlineBlockExpr` inside attributes/lists/objects such as `typed_per_filter_config`, quoted keys, empty labels, unlabeled blocks, inline multi-statement blocks, nested lists/objects/calls, and bare enum followed on the next line by a quoted attribute/map key).
   - **Error-Recovery Corpus**: 40+ malformed `.ell` fixtures verifying every error code `E1001`–`E1020`, multi-error recovery (subsequent valid blocks still parse after an earlier broken attribute), exact span locations, actionable `Hint`s, and `MaxNestingDepth` / `MaxDiagnostics` bounds.
3. **Formatter Golden & Idempotence Property Tests (`format_test.go`, `testdata/fmt/`)**:
   - Input → expected canonical output pairs covering messy indentation, CRLF input, excessive blank lines, inline vs. multi-line list/object line-width boundary (`79` vs `80` vs `81` columns), `InlineBlockExpr` inside `ObjectExpr` (`typed_per_filter_config`) and `ListExpr`, comments in every position (file header, file footer, leading, inline trailing, empty-block interior, block-end dangling), multiline raw string re-indenting, and synthesized-CST formatting matching `gateway.ell` byte-for-byte.
   - **Idempotence Assertion**: Every valid corpus file checks `FormatSource(FormatSource(src)) == FormatSource(src)`.
   - **Error-Safety Assertion**: Every malformed corpus file checks `out, diags := FormatSource(src); out == nil && hasErrors(diags)`.
4. **Comment Merge Tests (`merge_test.go`)**:
   - Round-trip `MergeComments(existing, target)` tests covering file header/footer comments, named block reordering, unlabeled block positional matching, deleted blocks (lossless orphan preservation in `merged.EOFTrivia` preceded by `# ell:unmatched-comments`, zero sentinel duplication on repeated merges), added blocks (no spurious comment duplication), comments inside `InlineBlockExpr`, and immutability of both input CSTs.
5. **Native Go Fuzzing (`fuzz_test.go`, integrated with [Component 6](06-verification-conformance.md))**:
   - `FuzzParseFormat(f *testing.F)` seeded with `gateway.ell` and all `testdata/` fixtures asserting:
     1. `Parse` NEVER panics, NEVER hangs, and respects `MaxNestingDepth` / `MaxDiagnostics`.
     2. If `Parse` returns zero `SeverityError` diagnostics:
        - CST byte reconstruction equals `src` (after optional BOM strip).
        - `out1 := Format(file)` parses cleanly with zero errors into `file2`.
        - `out2 := Format(file2)` equals `out1` byte-for-byte ($F(F(e)) = F(e)$).
     3. If `Parse` returns any `SeverityError`, `FormatSource` returns `nil`.

### 7.2 Performance & Memory Targets

Benchmarked on modern x86_64/arm64 CPUs (`go test -bench=. -benchmem ./internal/syntax`):

| Workload | Target Latency | Target Throughput | Memory Ceiling |
|---|---|---|---|
| Typical `gateway.ell` (~4 KB, ~150 lines) | `< 150 µs` (`Parse` + `Format`) | `> 25 MB/s` | `< 64 KB` allocated |
| Large Envoy config (~500 KB, ~15,000 lines) | `< 15 ms` (`Parse`) / `< 10 ms` (`Format`) | `> 30 MB/s` | `< 8 MB` allocated (`< 16×` input size) |
| Pathological 128-deep nested input | `< 1 ms` (bounded abort via `E1020`) | N/A | Zero stack overflow; bounded heap |

All hot paths pre-size slices where predictable, avoid regexes in the lexer/formatter, and write formatted output into a single `bytes.Buffer` grown to `len(src) + len(src)/8`.

---

## 8. Open Risks & Future Extensions

### 8.1 Known Technical Risks & Mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| **Formatter / Builder Blank-Line Drift** | If `Format` emits different blank lines for synthesized CSTs vs. re-parsed CSTs, Invariant 2 (`D(C(D(x))) == D(x)`) could break. | Enforced by explicit `WithBlankLineBefore` trivia attachment plus CI property test asserting `Format(Parse(Format(synthesized))) == Format(synthesized)` across the entire conformance corpus. |
| **Unlabeled Block Comment Shift in `MergeComments`** | Reordering or inserting unlabeled `route {}` or `filter_chain {}` blocks shifts ordinal keys (`block:route#0` → `#1`). | Encourage optional labels (`route "v1_api" {}`, `filter_chain "https" {}`) in docs; post-v1 can add optional content-fingerprint fallback (e.g., matching `match.prefix` inside `route`) when ordinal matching diverges. |
| **Multiline String Edge Cases in Decompiler** | Arbitrary Envoy string fields (e.g., Lua scripts containing `"""` or `\r\n`) could produce invalid `"""..."""` literals if emitted naively. | `NewRawString` enforces strict safety checks (`!strings.Contains(s, `"""`)`, no `\r`, no control chars) and falls back automatically to standard `"..."`. |

### 8.2 Post-v1 Extension Hooks

1. **Incremental Parsing & Language Server Protocol (`ell lsp`)**: Because `internal/syntax` already maintains exact byte-offset `diag.Span`s, full trivia attachment, and panic-mode error recovery with `*BadItem`/`*BadExpr`, a future `ell lsp` server can reuse `syntax.Parse` directly for real-time diagnostics, hover docs (via `SchemaRegistry.DescribeType`), autocomplete, and `textDocument/formatting`, with optional top-level-block incremental reparsing later.
2. **Editor Syntax Highlighting (TextMate & Tree-sitter)**: The LL(1) EBNF grammar in §2.3 maps almost 1:1 to a Tree-sitter `grammar.js` and TextMate `.tmLanguage.json` grammar for VS Code, Neovim, and JetBrains IDEs.
3. **Optional One-Way Template / Overlay Preprocessor Layer**: Any future parameterization, environment overlays, or `import` / `let` composition layer will sit strictly *above* `internal/syntax` as an optional preprocessor that expands into standard declarative `.ell` files, preserving 100% lossless bidirectional round-tripping for core ELL.
