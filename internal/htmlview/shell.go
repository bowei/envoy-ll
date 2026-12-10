package htmlview

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/protodocs"
	"google.golang.org/protobuf/types/descriptorpb"
)

//go:embed assets/viewer_shell.css
var viewerShellCSS string

//go:embed assets/diff_viewer.css
var diffViewerCSS string

//go:embed assets/viewer_shell.js
var viewerShellJS string

// ThemeNames is the canonical ordered list of HTML viewer color themes.
var ThemeNames = []string{"dark", "light", "monokai", "nord", "solarized", "ansi16"}

// IsValidTheme reports whether name matches one of the built-in HTML themes.
func IsValidTheme(name string) bool {
	return slices.Contains(ThemeNames, strings.ToLower(strings.TrimSpace(name)))
}

// normalizeThemeName returns the lowercased theme name if valid, else "dark".
func normalizeThemeName(name string) string {
	norm := strings.ToLower(strings.TrimSpace(name))
	if slices.Contains(ThemeNames, norm) {
		return norm
	}
	return "dark"
}

// LangDoc describes an ELL language-level construct (directive, keyword,
// escape hatch, or builtin constructor) shown in the HTML doc inspector.
type LangDoc struct {
	Name     string `json:"name"`
	Category string `json:"category,omitempty"`
	Syntax   string `json:"syntax,omitempty"`
	Doc      string `json:"doc"`
	Sugar    string `json:"sugar,omitempty"`
}

// SugarDoc describes an ELL syntactic sugar transformation rendered in the
// HTML doc inspector drawer.
type SugarDoc struct {
	ID          string      `json:"id"`
	Kind        string      `json:"kind"`                   // "flatten" | "unwrap" | "folded_header" | "dotted_key" | "alias" | "shorthand" | "synthetic" | "literal"
	Tier        string      `json:"tier"`                   // "A" | "B" | "C" (drives card density in drawer)
	Badge       string      `json:"badge"`                  // concise pill, e.g. "Flattens 4 levels", "Unwraps Any", "Field alias"
	Title       string      `json:"title,omitempty"`        // heading when rendered standalone (synthetic blocks / literals)
	ELLName     string      `json:"ell_name,omitempty"`     // ELL identifier (for "written as" chip when != proto field/message name)
	ELLForm     string      `json:"ell_form,omitempty"`     // concise ELL form for Density A inline mapping strip
	ProtoForm   string      `json:"proto_form,omitempty"`   // concise target summary for Density A inline mapping strip
	Summary     string      `json:"summary"`                // 1-2 sentence explanation (supports inline markdown)
	Path        []SugarStep `json:"path,omitempty"`         // clickable proto nesting ladder from enclosing message to target
	Mappings    []SugarMap  `json:"mappings,omitempty"`     // flattened member table (Density C)
	ExampleELL  string      `json:"example_ell,omitempty"`  // compact ELL snippet
	ExampleYAML string      `json:"example_yaml,omitempty"` // equivalent desugared Envoy xDS YAML snippet
	Fallback    string      `json:"fallback,omitempty"`     // guard / fallback rule (supports inline markdown)
}

// SugarStep is one hop in the proto hierarchy collapsed by a sugar rule.
type SugarStep struct {
	Field  string `json:"field,omitempty"`  // proto field name, e.g. "common_tls_context"
	Type   string `json:"type,omitempty"`   // canonical proto FQN (clickable link when present in Messages/Enums)
	Note   string `json:"note,omitempty"`   // e.g. "Any wrapper", `sets name = "envoy.filters.http.router"`
	Target bool   `json:"target,omitempty"` // highlights the active leaf/target step
}

// SugarMap maps one flattened ELL member inside a sugared container block to its proto target.
type SugarMap struct {
	ELL       string `json:"ell"`
	ProtoPath string `json:"proto_path"`
	Type      string `json:"type,omitempty"`
	Field     string `json:"field,omitempty"`
}

// DocsPayload is the JSON structure embedded inside <script id="ell-protodocs">.
// It extends the pruned protobuf DocIndex with ELL language, sugar, and reverse
// field-hint metadata used by the interactive doc inspector.
type DocsPayload struct {
	*protodocs.DocIndex
	Language   map[string]*LangDoc          `json:"language,omitempty"`
	Sugars     map[string]*SugarDoc         `json:"sugars,omitempty"`
	FieldHints map[string]map[string]string `json:"field_hints,omitempty"`
}

// UnmarshalDocsPayload decodes a JSON payload from <script id="ell-protodocs">.
func UnmarshalDocsPayload(data []byte) (*DocsPayload, error) {
	var p DocsPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	if p.DocIndex == nil {
		p.DocIndex = protodocs.NewDocIndex()
	}
	if p.Messages == nil {
		p.Messages = make(map[string]*protodocs.MessageDoc)
	}
	if p.Enums == nil {
		p.Enums = make(map[string]*protodocs.EnumDoc)
	}
	return &p, nil
}

// LoadProtoDocs loads the bundled Envoy/xDS/WKT docstring index and merges any
// additional --descriptor-set .pb files on top of it.
func LoadProtoDocs(descriptorSets []string) (*protodocs.DocIndex, error) {
	docs, err := protodocs.Bundled()
	if err != nil {
		return nil, fmt.Errorf("failed to load bundled proto docs: %w", err)
	}
	for _, dsPath := range descriptorSets {
		overlay, dsErr := protodocs.ExtractFromDescriptorSetFile(dsPath, protodocs.ExtractOptions{})
		if dsErr != nil {
			return nil, fmt.Errorf("failed to load proto docs from %q: %w", dsPath, dsErr)
		}
		docs = docs.Merge(overlay)
	}
	return docs, nil
}

// LoadProtoDocsFromDescriptorSets loads the bundled docstring index and merges
// already-parsed FileDescriptorSets on top of it (avoiding duplicate disk reads
// when callers have already parsed descriptor sets for schema.NewRegistry).
func LoadProtoDocsFromDescriptorSets(fdsList []*descriptorpb.FileDescriptorSet) (*protodocs.DocIndex, error) {
	docs, err := protodocs.Bundled()
	if err != nil {
		return nil, fmt.Errorf("failed to load bundled proto docs: %w", err)
	}
	for _, fds := range fdsList {
		if fds == nil {
			continue
		}
		overlay, dsErr := protodocs.ExtractFromDescriptorSet(fds, protodocs.ExtractOptions{})
		if dsErr != nil {
			return nil, fmt.Errorf("failed to extract proto docs from descriptor set: %w", dsErr)
		}
		docs = docs.Merge(overlay)
	}
	return docs, nil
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

func roleCSSClass(role highlightRole) string {
	switch role {
	case roleComment:
		return "tok-comment"
	case roleDirective:
		return "tok-directive"
	case roleVarRef:
		return "tok-var"
	case roleBlockType:
		return "tok-block"
	case roleKeyword:
		return "tok-keyword"
	case roleLabel:
		return "tok-label"
	case roleTypeName:
		return "tok-type"
	case roleKey:
		return "tok-key"
	case roleFunction:
		return "tok-fn"
	case roleString:
		return "tok-string"
	case roleNumber:
		return "tok-number"
	case roleUnitLiteral:
		return "tok-unit"
	case roleBoolNull:
		return "tok-bool"
	case roleEnum:
		return "tok-enum"
	case rolePunct:
		return "tok-punct"
	case roleError:
		return "tok-error"
	default:
		return ""
	}
}

var outlineCategoryOrder = []string{
	"%type_alias", "%let", "bootstrap", "listener", "filter_chain",
	"route_config", "cluster", "endpoints", "secret",
}

func formatContextStack(ctxStack []string) string {
	if len(ctxStack) == 0 {
		return ""
	}
	if len(ctxStack) <= 3 {
		return strings.Join(ctxStack, " › ")
	}
	return ctxStack[0] + " › … › " + ctxStack[len(ctxStack)-1]
}

type backrefSlot struct {
	offset int
	defID  string
}

func writeMultiBackrefBadge(out *strings.Builder, defID string, count int) {
	out.WriteString(`<button class="backref-badge" type="button" data-backrefs-for="`)
	out.WriteString(html.EscapeString(defID))
	out.WriteString(`" aria-haspopup="true" aria-expanded="false" title="Show `)
	out.WriteString(strconv.Itoa(count))
	out.WriteString(` backreferences">← `)
	out.WriteString(strconv.Itoa(count))
	out.WriteString(` refs</button>`)
}

func writeOutlineRefToggleButton(b *strings.Builder, anchor string, refCount int) {
	b.WriteString(`<button class="ref-badge" type="button" data-toggle-refs="`)
	b.WriteString(html.EscapeString(anchor))
	b.WriteString(`" data-refs-for="`)
	b.WriteString(html.EscapeString(anchor))
	b.WriteString(`" aria-expanded="false" title="Toggle `)
	b.WriteString(strconv.Itoa(refCount))
	b.WriteString(` backreference`)
	if refCount != 1 {
		b.WriteByte('s')
	}
	b.WriteString(`">← `)
	b.WriteString(strconv.Itoa(refCount))
	b.WriteString(`</button>`)
}

func writeThemeOptions(b *strings.Builder, activeTheme string) {
	for _, name := range ThemeNames {
		b.WriteString(`<option value="`)
		b.WriteString(html.EscapeString(name))
		b.WriteByte('"')
		if name == activeTheme {
			b.WriteString(` selected`)
		}
		b.WriteByte('>')
		b.WriteString(html.EscapeString(name))
		b.WriteString(`</option>`)
	}
}

func writeHTMLDocumentHead(doc *strings.Builder, themeName, titleText string, extraCSS string) {
	doc.WriteString(`<!DOCTYPE html>
<html lang="en" data-theme="`)
	doc.WriteString(html.EscapeString(themeName))
	doc.WriteString(`">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>`)
	doc.WriteString(html.EscapeString(titleText))
	doc.WriteString(`</title>
<style>
`)
	doc.WriteString(viewerShellCSS)
	if extraCSS != "" {
		doc.WriteByte('\n')
		doc.WriteString(extraCSS)
	}
	doc.WriteByte('\n')
	doc.WriteString(docInspectorCSS)
	doc.WriteByte('\n')
	doc.WriteString(dataflowGraphCSS)
	doc.WriteString(`
</style>
</head>
<body>
`)
}

func writeBackrefPopoverAndScripts(doc *strings.Builder, backrefJSONBytes, protoDocsJSONBytes, dataflowJSONBytes []byte) {
	doc.WriteString(`<div id="backref-popover" class="backref-popover hidden" role="dialog" aria-label="Backreferences">
  <div class="backref-popover-head">
    <span id="backref-popover-title">References</span>
    <button id="backref-popover-close" class="backref-popover-close" type="button" aria-label="Close">×</button>
  </div>
  <div id="backref-popover-body" class="backref-popover-body"></div>
</div>
<script id="ell-backrefs" type="application/json">`)
	doc.Write(backrefJSONBytes)
	doc.WriteString(`</script>
`)
	writeProtoDocsScript(doc, protoDocsJSONBytes)
	doc.WriteByte('\n')
	writeDataflowScript(doc, dataflowJSONBytes)
	doc.WriteString(`
<script>
`)
	doc.WriteString(docInspectorJS)
	doc.WriteByte('\n')
	doc.WriteString(viewerShellJS)
	doc.WriteByte('\n')
	doc.WriteString(dataflowGraphJS)
	doc.WriteString(`
</script>
</body>
</html>
`)
}
