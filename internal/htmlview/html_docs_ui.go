package htmlview

import (
	_ "embed"
	"html"
	"strings"
)

//go:embed assets/doc_inspector.css
var docInspectorCSS string

//go:embed assets/doc_inspector.js
var docInspectorJS string

func writeDocToolbarButton(b *strings.Builder) {
	b.WriteString(`<button id="btn-sugar-highlight" type="button" aria-pressed="false" title="Highlight ELL syntactic sugar constructs in code">Highlight Sugar</button>`)
	b.WriteString("\n    ")
	b.WriteString(`<button id="btn-proto-docs" type="button" title="Browse Envoy proto docstrings">Proto Docs</button>`)
}

func writeDocDrawerHTML(b *strings.Builder, scopeNoun string) {
	if scopeNoun == "" {
		scopeNoun = "file"
	}
	escapedScope := html.EscapeString(scopeNoun)
	b.WriteString(`    <aside id="doc-drawer" class="doc-drawer hidden" data-doc-scope="`)
	b.WriteString(escapedScope)
	b.WriteString(`" aria-label="Envoy Proto Documentation">
      <div class="doc-drawer-head">
        <button id="btn-doc-back" class="doc-drawer-btn" type="button" disabled title="Previous doc">←</button>
        <button id="btn-doc-index" class="doc-drawer-btn" type="button" title="Browse all types in this `)
	b.WriteString(escapedScope)
	b.WriteString(`">Types</button>
        <span id="doc-drawer-title" class="doc-drawer-title">Proto Docs</span>
        <button id="btn-doc-close" class="doc-drawer-btn" type="button" aria-label="Close docs">×</button>
      </div>
      <div id="doc-drawer-body" class="doc-drawer-body"></div>
    </aside>`)
}

func writeProtoDocsScript(b *strings.Builder, jsonBytes []byte) {
	b.WriteString(`<script id="ell-protodocs" type="application/json">`)
	b.Write(jsonBytes)
	b.WriteString(`</script>`)
}
