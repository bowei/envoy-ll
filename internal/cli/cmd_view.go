package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

type viewTheme struct {
	Name        string
	Description string
	Comment     string
	Directive   string // %type_alias, %let
	VarRef      string // $var
	BlockType   string // bootstrap, listener, cluster, filter_chain, ...
	Keyword     string // typed, any, any_raw (folded/inline block keywords)
	Label       string // quoted block labels ("egress", "envoy.filters.http.ext_proc")
	TypeAlias   string // alias prefix in qualified type label (set_filter_state)
	TypeName    string // protobuf type name (Config, ExternalProcessor, "...")
	Key         string // attribute & object keys (including dotted keys)
	Function    string // builtin calls: sds, file, inline, env, enum
	String      string // string & raw string literals
	Number      string // integer & float literals
	UnitLiteral string // duration (30s) & byte-size (1MiB) literals
	BoolNull    string // true, false, null
	Enum        string // bare enum identifiers (STATIC, V3, ONCE, ...)
	Punct       string // { } [ ] ( ) = , .
	Error       string // TokenInvalid
	LineNumber  string // -n line-number gutter
}

var viewThemeOrder = []string{"dark", "light", "monokai", "nord", "solarized", "ansi16"}

var viewThemes = map[string]viewTheme{
	"dark": {
		Name:        "dark",
		Description: "High-contrast 256-color theme for dark terminals (default)",
		Comment:     "\x1b[3;38;5;244m",
		Directive:   "\x1b[1;38;5;207m",
		VarRef:      "\x1b[1;38;5;87m",
		BlockType:   "\x1b[1;38;5;75m",
		Keyword:     "\x1b[1;38;5;177m",
		Label:       "\x1b[38;5;222m",
		TypeAlias:   "\x1b[38;5;180m",
		TypeName:    "\x1b[38;5;215m",
		Key:         "\x1b[38;5;117m",
		Function:    "\x1b[38;5;221m",
		String:      "\x1b[38;5;114m",
		Number:      "\x1b[38;5;209m",
		UnitLiteral: "\x1b[38;5;214m",
		BoolNull:    "\x1b[1;38;5;203m",
		Enum:        "\x1b[38;5;183m",
		Punct:       "\x1b[38;5;248m",
		Error:       "\x1b[1;4;38;5;196m",
		LineNumber:  "\x1b[38;5;240m",
	},
	"light": {
		Name:        "light",
		Description: "High-contrast 256-color theme for light terminals",
		Comment:     "\x1b[3;38;5;243m",
		Directive:   "\x1b[1;38;5;127m",
		VarRef:      "\x1b[1;38;5;30m",
		BlockType:   "\x1b[1;38;5;25m",
		Keyword:     "\x1b[1;38;5;90m",
		Label:       "\x1b[38;5;130m",
		TypeAlias:   "\x1b[38;5;94m",
		TypeName:    "\x1b[38;5;166m",
		Key:         "\x1b[38;5;24m",
		Function:    "\x1b[38;5;136m",
		String:      "\x1b[38;5;28m",
		Number:      "\x1b[38;5;160m",
		UnitLiteral: "\x1b[38;5;130m",
		BoolNull:    "\x1b[1;38;5;124m",
		Enum:        "\x1b[38;5;91m",
		Punct:       "\x1b[38;5;245m",
		Error:       "\x1b[1;4;38;5;160m",
		LineNumber:  "\x1b[38;5;247m",
	},
	"monokai": {
		Name:        "monokai",
		Description: "Classic Monokai 256-color palette",
		Comment:     "\x1b[3;38;5;242m",
		Directive:   "\x1b[1;38;5;197m",
		VarRef:      "\x1b[1;38;5;208m",
		BlockType:   "\x1b[1;38;5;81m",
		Keyword:     "\x1b[1;38;5;197m",
		Label:       "\x1b[38;5;148m",
		TypeAlias:   "\x1b[38;5;81m",
		TypeName:    "\x1b[3;38;5;81m",
		Key:         "\x1b[38;5;255m",
		Function:    "\x1b[38;5;148m",
		String:      "\x1b[38;5;186m",
		Number:      "\x1b[38;5;141m",
		UnitLiteral: "\x1b[38;5;141m",
		BoolNull:    "\x1b[1;38;5;141m",
		Enum:        "\x1b[38;5;208m",
		Punct:       "\x1b[38;5;246m",
		Error:       "\x1b[1;4;38;5;197m",
		LineNumber:  "\x1b[38;5;239m",
	},
	"nord": {
		Name:        "nord",
		Description: "Calm Arctic Nord 256-color palette",
		Comment:     "\x1b[3;38;5;60m",
		Directive:   "\x1b[1;38;5;139m",
		VarRef:      "\x1b[1;38;5;110m",
		BlockType:   "\x1b[1;38;5;109m",
		Keyword:     "\x1b[1;38;5;110m",
		Label:       "\x1b[38;5;222m",
		TypeAlias:   "\x1b[38;5;109m",
		TypeName:    "\x1b[38;5;116m",
		Key:         "\x1b[38;5;152m",
		Function:    "\x1b[38;5;116m",
		String:      "\x1b[38;5;150m",
		Number:      "\x1b[38;5;176m",
		UnitLiteral: "\x1b[38;5;173m",
		BoolNull:    "\x1b[1;38;5;167m",
		Enum:        "\x1b[38;5;139m",
		Punct:       "\x1b[38;5;103m",
		Error:       "\x1b[1;4;38;5;167m",
		LineNumber:  "\x1b[38;5;60m",
	},
	"solarized": {
		Name:        "solarized",
		Description: "Solarized 256-color palette",
		Comment:     "\x1b[3;38;5;240m",
		Directive:   "\x1b[1;38;5;125m",
		VarRef:      "\x1b[1;38;5;166m",
		BlockType:   "\x1b[1;38;5;33m",
		Keyword:     "\x1b[1;38;5;64m",
		Label:       "\x1b[38;5;136m",
		TypeAlias:   "\x1b[38;5;61m",
		TypeName:    "\x1b[38;5;136m",
		Key:         "\x1b[38;5;33m",
		Function:    "\x1b[38;5;37m",
		String:      "\x1b[38;5;37m",
		Number:      "\x1b[38;5;125m",
		UnitLiteral: "\x1b[38;5;166m",
		BoolNull:    "\x1b[1;38;5;160m",
		Enum:        "\x1b[38;5;61m",
		Punct:       "\x1b[38;5;244m",
		Error:       "\x1b[1;4;38;5;160m",
		LineNumber:  "\x1b[38;5;240m",
	},
	"ansi16": {
		Name:        "ansi16",
		Description: "Minimal 16-color standard ANSI palette for basic terminals",
		Comment:     "\x1b[90m",
		Directive:   "\x1b[1;35m",
		VarRef:      "\x1b[1;36m",
		BlockType:   "\x1b[1;34m",
		Keyword:     "\x1b[1;35m",
		Label:       "\x1b[33m",
		TypeAlias:   "\x1b[33m",
		TypeName:    "\x1b[93m",
		Key:         "\x1b[36m",
		Function:    "\x1b[93m",
		String:      "\x1b[32m",
		Number:      "\x1b[35m",
		UnitLiteral: "\x1b[33m",
		BoolNull:    "\x1b[1;31m",
		Enum:        "\x1b[95m",
		Punct:       "\x1b[37m",
		Error:       "\x1b[1;4;31m",
		LineNumber:  "\x1b[90m",
	},
}

func lookupViewTheme(name string) (viewTheme, bool) {
	t, ok := viewThemes[strings.ToLower(strings.TrimSpace(name))]
	return t, ok
}

func printViewUsage(w io.Writer) {
	_, _ = io.WriteString(w, `Usage:
  ell view [file.ell | -] [flags]

Render a syntax-highlighted view of an .ell file (or stdin when omitted / '-')
using ANSI console colors or as a standalone interactive HTML document.

Flags:
  --html                Render standalone HTML with collapsible sections, in-file links, dataflow graph, and Envoy proto docs
  --descriptor-set <pb> Additional FileDescriptorSet .pb with source info for custom proto docs (repeatable, --html only)
  -o <path>             Write output atomically to path (default: stdout)
  --theme <name>        Color theme: dark, light, monokai, nord, solarized, ansi16
                        (default: $ELL_THEME or dark)
  --list-themes         List available color themes with sample previews
  -n, --line-numbers    Prefix output lines with line numbers
  --color <mode>        ANSI color mode: auto, always, never (default: auto)
  --diag-format <fmt>   Diagnostic format on stderr: text, json, sarif (default: text)
  -h, --help            Show help
`)
}

// runView renders syntax-highlighted .ell source without initializing
// SchemaRegistry so startup stays fast (<5ms).
func runView(_ context.Context, args []string, ioCfg IO, gopts globalOpts) int {
	fs := flag.NewFlagSet("view", flag.ContinueOnError)
	var (
		htmlMode       bool
		descriptorSets stringSliceFlag
		outPath        string
		themeName      string
		listThemes     bool
		lineNumbers    bool
	)
	fs.BoolVar(&htmlMode, "html", false, "render standalone interactive HTML")
	fs.Var(&descriptorSets, "descriptor-set", "protobuf FileDescriptorSet path for custom proto docs")
	fs.StringVar(&outPath, "o", "", "output file path")
	fs.StringVar(&themeName, "theme", "", "syntax highlighting color theme")
	fs.BoolVar(&listThemes, "list-themes", false, "list available color themes")
	fs.BoolVar(&lineNumbers, "line-numbers", false, "show line numbers")
	fs.BoolVar(&lineNumbers, "n", false, "show line numbers (shorthand)")
	diagFmtStr, colorStr := registerCommonDiagFlags(fs, gopts)

	positionals, help, err := parseFlagsInterspersed(fs, args)
	if help {
		printViewUsage(ioCfg.Stdout)
		return ExitOK
	}
	if err != nil {
		return finishOutcome(usageErrorOutcome(err.Error(), "run 'ell view --help' for usage"), ioCfg, gopts)
	}

	gopts, diagErr := resolveCommonDiagFlags(*diagFmtStr, *colorStr, gopts)
	if diagErr != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*diagErr}, usageErr: true}, ioCfg, gopts)
	}

	useColor := shouldUseColor(gopts.colorMode, ioCfg.StdoutIsTTY, ioCfg.Env)

	if listThemes {
		renderThemeList(ioCfg.Stdout, useColor)
		return ExitOK
	}

	if len(positionals) > 1 {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("ell view accepts at most one input file, got %d", len(positionals)),
			"pass a single .ell file path or omit to read from stdin",
		), ioCfg, gopts)
	}

	if themeName == "" {
		themeName = strings.TrimSpace(ioCfg.Env("ELL_THEME"))
	}
	if themeName == "" {
		themeName = "dark"
	}
	theme, ok := lookupViewTheme(themeName)
	if !ok {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("unknown --theme %q", themeName),
			"available themes: "+strings.Join(viewThemeOrder, ", "),
		), ioCfg, gopts)
	}

	inPath := ""
	if len(positionals) == 1 {
		inPath = positionals[0]
	}
	in, ioDiag := readSingleInput(inPath, ioCfg.Stdin)
	if ioDiag != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*ioDiag}, usageErr: true}, ioCfg, gopts)
	}

	sources := map[string][]byte{in.name: in.data}
	file, parseDiags := syntax.Parse(in.name, in.data)

	var rendered string
	if htmlMode {
		docs, docDiags := loadProtoDocs(descriptorSets)
		if len(docDiags) > 0 {
			return finishOutcome(runOutcome{diags: append(parseDiags, docDiags...), sources: sources, usageErr: true}, ioCfg, gopts)
		}
		rendered = renderHTMLELLWithDocs(file, in.name, theme.Name, true, docs)
	} else {
		rendered = renderHighlightedELL(file, theme, useColor, lineNumbers)
	}
	if writeDiag := writeOutput(outPath, []byte(rendered), ioCfg.Stdout); writeDiag != nil {
		return finishOutcome(runOutcome{diags: append(parseDiags, *writeDiag), sources: sources, usageErr: true}, ioCfg, gopts)
	}

	return finishOutcome(runOutcome{diags: parseDiags, sources: sources}, ioCfg, gopts)
}

func renderThemeList(w io.Writer, useColor bool) {
	sample := `%let $cfg = { timeout = 5s } # sample`
	sampleFile, _ := syntax.Parse("sample.ell", []byte(sample))
	for _, name := range viewThemeOrder {
		t := viewThemes[name]
		preview := renderHighlightedELL(sampleFile, t, useColor, false)
		fmt.Fprintf(w, "  %-10s  %-56s  %s\n", t.Name, t.Description, preview)
	}
}

type highlightRole uint8

const (
	roleNone highlightRole = iota
	roleComment
	roleDirective
	roleVarRef
	roleBlockType
	roleKeyword
	roleLabel
	roleTypeName
	roleKey
	roleFunction
	roleString
	roleNumber
	roleUnitLiteral
	roleBoolNull
	roleEnum
	rolePunct
	roleError
)

func (t viewTheme) colorFor(role highlightRole) string {
	switch role {
	case roleComment:
		return t.Comment
	case roleDirective:
		return t.Directive
	case roleVarRef:
		return t.VarRef
	case roleBlockType:
		return t.BlockType
	case roleKeyword:
		return t.Keyword
	case roleLabel:
		return t.Label
	case roleTypeName:
		return t.TypeName
	case roleKey:
		return t.Key
	case roleFunction:
		return t.Function
	case roleString:
		return t.String
	case roleNumber:
		return t.Number
	case roleUnitLiteral:
		return t.UnitLiteral
	case roleBoolNull:
		return t.BoolNull
	case roleEnum:
		return t.Enum
	case rolePunct:
		return t.Punct
	case roleError:
		return t.Error
	default:
		return ""
	}
}

type ellHighlighter struct {
	theme    viewTheme
	useColor bool
	buf      strings.Builder
}

func renderHighlightedELL(file *syntax.File, theme viewTheme, useColor bool, lineNumbers bool) string {
	if file == nil {
		return ""
	}
	h := &ellHighlighter{
		theme:    theme,
		useColor: useColor,
	}
	for _, item := range file.Items {
		h.writeItem(item)
	}
	h.writeTrivia(file.EOFTrivia)

	out := h.buf.String()
	if !lineNumbers || out == "" {
		return out
	}
	return addLineNumbers(out, theme, useColor)
}

func addLineNumbers(rendered string, theme viewTheme, useColor bool) string {
	hasTrailingNL := strings.HasSuffix(rendered, "\n")
	trimmed := rendered
	if hasTrailingNL {
		trimmed = rendered[:len(rendered)-1]
	}
	lines := strings.Split(trimmed, "\n")
	width := len(strconv.Itoa(len(lines)))

	var b strings.Builder
	b.Grow(len(rendered) + len(lines)*(width+12))
	for i, line := range lines {
		num := fmt.Sprintf("%*d │ ", width, i+1)
		if useColor && theme.LineNumber != "" {
			b.WriteString(theme.LineNumber)
			b.WriteString(num)
			b.WriteString(ansiReset)
		} else {
			b.WriteString(num)
		}
		b.WriteString(line)
		if i < len(lines)-1 || hasTrailingNL {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func (h *ellHighlighter) paint(color, text string) {
	if text == "" {
		return
	}
	if !h.useColor || color == "" {
		h.buf.WriteString(text)
		return
	}
	// Paint line-by-line so multi-line tokens (such as raw strings) reset cleanly
	// before each newline and never bleed into line-number gutters or pagers.
	if !strings.ContainsRune(text, '\n') {
		h.buf.WriteString(color)
		h.buf.WriteString(text)
		h.buf.WriteString(ansiReset)
		return
	}
	parts := strings.Split(text, "\n")
	for i, part := range parts {
		if part != "" {
			h.buf.WriteString(color)
			h.buf.WriteString(part)
			h.buf.WriteString(ansiReset)
		}
		if i < len(parts)-1 {
			h.buf.WriteByte('\n')
		}
	}
}

func (h *ellHighlighter) writeTrivia(trivia []syntax.Trivia) {
	for _, tr := range trivia {
		if tr.Kind == syntax.TriviaComment {
			h.paint(h.theme.Comment, tr.Text)
		} else {
			h.buf.WriteString(tr.Text)
		}
	}
}

func (h *ellHighlighter) writeToken(tok syntax.Token, role highlightRole) {
	if tok.IsZero() {
		return
	}
	h.writeTrivia(tok.Leading)
	if tok.Kind == syntax.TokenInvalid {
		h.paint(h.theme.Error, tok.Raw)
	} else if role == roleTypeName && tok.Kind == syntax.TokenQualifiedIdent {
		h.paintQualifiedType(tok.Raw)
	} else if role == roleKey && tok.Kind == syntax.TokenQualifiedIdent {
		h.paintDottedKey(tok.Raw)
	} else {
		h.paint(h.theme.colorFor(role), tok.Raw)
	}
	h.writeTrivia(tok.Trailing)
}

func (h *ellHighlighter) paintQualifiedType(raw string) {
	dot := strings.IndexByte(raw, '.')
	if dot <= 0 || dot >= len(raw)-1 {
		h.paint(h.theme.TypeName, raw)
		return
	}
	h.paint(h.theme.TypeAlias, raw[:dot])
	h.paint(h.theme.Punct, ".")
	h.paint(h.theme.TypeName, raw[dot+1:])
}

func (h *ellHighlighter) paintDottedKey(raw string) {
	parts := strings.Split(raw, ".")
	for i, p := range parts {
		if i > 0 {
			h.paint(h.theme.Punct, ".")
		}
		h.paint(h.theme.Key, p)
	}
}

func isTypeKeywordBlock(raw string) bool {
	return raw == "typed" || raw == "any" || raw == "any_raw" || raw == "protocol_option"
}

func (h *ellHighlighter) writeItem(item syntax.Item) {
	switch it := item.(type) {
	case *syntax.Attribute:
		h.writeToken(it.Key, roleKey)
		h.writeToken(it.Equals, rolePunct)
		h.writeExpr(it.Value)

	case *syntax.LetDecl:
		h.writeToken(it.Directive, roleDirective)
		h.writeToken(it.Name, roleVarRef)
		h.writeToken(it.Equals, rolePunct)
		h.writeExpr(it.Value)

	case *syntax.Block:
		typeRole := roleBlockType
		if it.Type.Kind == syntax.TokenDirective {
			typeRole = roleDirective
		} else if isTypeKeywordBlock(it.Type.Raw) {
			typeRole = roleKeyword
		}
		h.writeToken(it.Type, typeRole)

		lblRole := roleLabel
		if isTypeKeywordBlock(it.Type.Raw) {
			lblRole = roleTypeName
		}
		for _, lbl := range it.Labels {
			r := lblRole
			if lbl.Kind == syntax.TokenQualifiedIdent {
				r = roleTypeName
			}
			h.writeToken(lbl, r)
		}
		if !it.FoldedType.IsZero() {
			h.writeToken(it.FoldedType, roleKeyword)
			for _, lbl := range it.FoldedLabels {
				h.writeToken(lbl, roleTypeName)
			}
		}
		if !it.BodyRef.IsZero() {
			h.writeToken(it.BodyRef, roleVarRef)
			return
		}
		h.writeToken(it.LBrace, rolePunct)
		for _, child := range it.Items {
			h.writeItem(child)
		}
		h.writeToken(it.RBrace, rolePunct)

	case *syntax.BadItem:
		for _, tok := range it.Tokens {
			h.writeToken(tok, roleError)
		}
	}
}

func (h *ellHighlighter) writeExpr(expr syntax.Expr) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *syntax.LiteralExpr:
		switch e.Kind {
		case syntax.LiteralString:
			h.writeToken(e.Token, roleString)
		case syntax.LiteralInt, syntax.LiteralFloat:
			h.writeToken(e.Token, roleNumber)
		case syntax.LiteralBool, syntax.LiteralNull:
			h.writeToken(e.Token, roleBoolNull)
		default:
			h.writeToken(e.Token, roleNone)
		}

	case *syntax.ConcatStringExpr:
		h.writeToken(e.LParen, rolePunct)
		for _, part := range e.Parts {
			h.writeToken(part, roleString)
		}
		h.writeToken(e.RParen, rolePunct)

	case *syntax.VarRefExpr:
		h.writeToken(e.Token, roleVarRef)

	case *syntax.BlockBodyExpr:
		h.writeToken(e.LBrace, rolePunct)
		for i, child := range e.Items {
			h.writeItem(child)
			if i < len(e.Commas) {
				h.writeToken(e.Commas[i], rolePunct)
			}
		}
		for i := len(e.Items); i < len(e.Commas); i++ {
			h.writeToken(e.Commas[i], rolePunct)
		}
		h.writeToken(e.RBrace, rolePunct)

	case *syntax.IdentExpr:
		h.writeToken(e.Token, roleEnum)

	case *syntax.DurationExpr:
		h.writeToken(e.Token, roleUnitLiteral)

	case *syntax.ByteSizeExpr:
		h.writeToken(e.Token, roleUnitLiteral)

	case *syntax.ListExpr:
		h.writeToken(e.LBracket, rolePunct)
		for i, elem := range e.Elements {
			h.writeExpr(elem)
			if i < len(e.Commas) {
				h.writeToken(e.Commas[i], rolePunct)
			}
		}
		for i := len(e.Elements); i < len(e.Commas); i++ {
			h.writeToken(e.Commas[i], rolePunct)
		}
		h.writeToken(e.RBracket, rolePunct)

	case *syntax.ObjectExpr:
		h.writeToken(e.LBrace, rolePunct)
		for i := range e.Entries {
			ent := &e.Entries[i]
			h.writeToken(ent.Key, roleKey)
			h.writeToken(ent.Equals, rolePunct)
			h.writeExpr(ent.Value)
			h.writeToken(ent.Comma, rolePunct)
		}
		h.writeToken(e.RBrace, rolePunct)

	case *syntax.CallExpr:
		h.writeToken(e.Callee, roleFunction)
		h.writeToken(e.LParen, rolePunct)
		for i, arg := range e.Args {
			h.writeExpr(arg)
			if i < len(e.Commas) {
				h.writeToken(e.Commas[i], rolePunct)
			}
		}
		for i := len(e.Args); i < len(e.Commas); i++ {
			h.writeToken(e.Commas[i], rolePunct)
		}
		h.writeToken(e.RParen, rolePunct)

	case *syntax.InlineBlockExpr:
		h.writeToken(e.Type, roleKeyword)
		for _, lbl := range e.Labels {
			h.writeToken(lbl, roleTypeName)
		}
		if !e.BodyRef.IsZero() {
			h.writeToken(e.BodyRef, roleVarRef)
			return
		}
		h.writeToken(e.LBrace, rolePunct)
		for _, child := range e.Items {
			h.writeItem(child)
		}
		h.writeToken(e.RBrace, rolePunct)

	case *syntax.BadExpr:
		for _, tok := range e.Tokens {
			h.writeToken(tok, roleError)
		}
	}
}
