package htmlview

import (
	_ "embed"
	"strconv"
	"strings"
)

//go:embed assets/dataflow_graph.css
var dataflowGraphCSS string

//go:embed assets/dataflow_graph.js
var dataflowGraphJS string

func writeDataflowToolbarButton(b *strings.Builder, graph *dataflowGraph) {
	empty := graph == nil || len(graph.Nodes) == 0
	b.WriteString(`<button id="btn-dataflow" class="btn-dataflow" type="button" aria-expanded="false" aria-controls="dataflow-panel"`)
	if empty {
		b.WriteString(` disabled title="No dataflow constructs in this file"`)
	} else {
		b.WriteString(` title="Toggle dataflow graph panel (Shift+G)"`)
	}
	b.WriteString(`><span class="df-btn-icon" aria-hidden="true">⇄</span><span class="df-btn-label"> Dataflow</span>`)
	if !empty && graph.Mode == "diff" {
		changed := graph.Stats.Added + graph.Stats.Removed + graph.Stats.Modified
		if changed > 0 {
			b.WriteString(`<span class="df-btn-badge" title="`)
			b.WriteString(strconv.Itoa(changed))
			b.WriteString(` changed dataflow node(s)">`)
			b.WriteString(strconv.Itoa(changed))
			b.WriteString(`</span>`)
		}
	}
	b.WriteString(`</button>`)
}

func writeDataflowPanelHTML(b *strings.Builder, mode string) {
	if mode != "diff" {
		mode = "view"
	}
	b.WriteString(`  <section id="dataflow-panel" class="df-panel hidden" data-df-mode="`)
	b.WriteString(mode)
	b.WriteString(`" aria-label="Envoy Dataflow Graph">
    <div id="df-resizer" class="df-resizer" role="separator" aria-orientation="horizontal" tabindex="0" title="Drag or use Up/Down arrows to resize panel"></div>
    <div class="df-head">
      <span class="df-head-title"><span class="df-btn-icon" aria-hidden="true">⇄</span> Dataflow</span>
      <span id="df-stats" class="df-stats"></span>
      <input id="df-search" class="df-search" type="search" placeholder="Filter nodes, routes, filters..." autocomplete="off" aria-label="Filter dataflow graph">`)
	if mode == "diff" {
		b.WriteString(`
      <div id="df-scope-group" class="df-seg-group" role="group" aria-label="Graph diff scope">
        <button type="button" data-df-scope="all" aria-pressed="true">All</button>
        <button type="button" data-df-scope="paths" aria-pressed="false">Changed Paths</button>
        <button type="button" data-df-scope="changed" aria-pressed="false">Changed Only</button>
      </div>`)
	}
	b.WriteString(`
      <div class="df-toggles">
        <button id="btn-df-callouts" class="df-pill-btn" type="button" aria-pressed="true" title="Show out-of-band filter/TLS/tracing callouts (dashed edges)">Callouts</button>
        <button id="btn-df-secrets" class="df-pill-btn" type="button" aria-pressed="false" title="Show SDS secret nodes and edges">Secrets</button>
        <button id="btn-df-orphans" class="df-pill-btn" type="button" aria-pressed="true" title="Show unreferenced clusters and route configs">Orphans</button>
        <button id="btn-df-compact" class="df-pill-btn" type="button" aria-pressed="false" title="Toggle compact card view">Compact</button>
        <button id="btn-df-unpin" class="df-pill-btn df-pin-chip hidden" type="button" title="Clear pinned node highlight (Esc)">Unpin ×</button>
        <button id="btn-df-clear-focus" class="df-pill-btn df-focus-chip hidden" type="button" title="Exit isolated node focus">Clear Focus ×</button>
      </div>
      <div class="df-right-ctrls">
        <span id="df-legend" class="df-legend"></span>
        <button id="btn-df-zout" class="df-icon-btn" type="button" title="Zoom out">−</button>
        <button id="btn-df-zin" class="df-icon-btn" type="button" title="Zoom in">+</button>
        <button id="btn-df-fit" class="df-icon-btn" type="button" title="Fit graph to view">Fit</button>
        <button id="btn-df-max" class="df-icon-btn" type="button" aria-pressed="false" title="Maximize / restore panel">⤢</button>
        <button id="btn-df-close" class="df-icon-btn" type="button" aria-label="Close dataflow panel" title="Close dataflow panel">×</button>
      </div>
    </div>
    <div id="df-canvas-wrap" class="df-canvas-wrap">
      <svg id="df-svg" class="df-svg" role="img" aria-label="Envoy dataflow graph"></svg>
      <div id="df-empty" class="df-empty hidden">No dataflow nodes match the current filters.</div>
      <div id="df-tooltip" class="df-tooltip hidden" role="tooltip"></div>
      <div id="df-ref-picker" class="df-ref-picker hidden" role="dialog" aria-label="Referencing sites"></div>
      <div class="df-hint">Click node/sub-node/edge to jump · Pin node to highlight flow · Double-click node to isolate · Hover to trace · Drag to pan, wheel to zoom · Shift+Click for Proto Docs</div>
    </div>
  </section>`)
}

func writeDataflowScript(b *strings.Builder, jsonBytes []byte) {
	b.WriteString(`<script id="ell-dataflow" type="application/json">`)
	b.Write(jsonBytes)
	b.WriteString(`</script>`)
}
