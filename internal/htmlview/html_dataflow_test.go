package htmlview

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/decompiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/elldiff"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func parseFileFromDisk(t *testing.T, path string) *syntax.File {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	f, diags := syntax.Parse(path, raw)
	if diag.HasErrors(diags) {
		t.Fatalf("parse %s: %v", path, diags)
	}
	return f
}

func decompileWireFileToELL(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	reg, err := schema.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry: %v", err)
	}
	opts := decompiler.DefaultDecompileOptions()
	opts.Registry = reg
	res, diags := decompiler.Decompile(context.Background(), raw, opts)
	if diag.HasErrors(diags) || res == nil {
		t.Fatalf("decompile %s failed: %v", path, diags)
	}
	return res.Source
}

func renderDiffFromPaths(t *testing.T, leftPath, rightPath string) string {
	t.Helper()
	fL := parseFileFromDisk(t, leftPath)
	fR := parseFileFromDisk(t, rightPath)
	return RenderDiff(elldiff.CompareFiles(fL, fR), DiffOptions{
		LeftTitle:       leftPath,
		RightTitle:      rightPath,
		ThemeName:       "dark",
		ShowLineNumbers: true,
	})
}

func TestDataflowAssetsSyntax(t *testing.T) {
	if strings.TrimSpace(dataflowGraphCSS) == "" {
		t.Fatal("embedded dataflowGraphCSS is empty")
	}
	if strings.TrimSpace(dataflowGraphJS) == "" {
		t.Fatal("embedded dataflowGraphJS is empty")
	}
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node binary not available: %v", err)
	}
	assetPath := filepath.Join("assets", "dataflow_graph.js")
	cmd := exec.Command(nodeBin, "--check", assetPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("node --check %s failed: %v\n%s", assetPath, err, out.String())
	}
}

func extractDataflowJSONFromHTML(t *testing.T, htmlDoc string) *dataflowGraph {
	t.Helper()
	const openTag = `<script id="ell-dataflow" type="application/json">`
	s := strings.Index(htmlDoc, openTag)
	if s < 0 {
		t.Fatal("HTML missing #ell-dataflow JSON script block")
	}
	s += len(openTag)
	e := strings.Index(htmlDoc[s:], `</script>`)
	if e < 0 {
		t.Fatal("HTML missing closing </script> for #ell-dataflow")
	}
	var df dataflowGraph
	if err := json.Unmarshal([]byte(htmlDoc[s:s+e]), &df); err != nil {
		t.Fatalf("invalid #ell-dataflow JSON: %v", err)
	}
	return &df
}

func findDFNode(df *dataflowGraph, kind, name string) *dfNode {
	for _, n := range df.Nodes {
		if n.Kind == kind && n.Name == name {
			return n
		}
	}
	return nil
}

func findDFSub(n *dfNode, kind, labelSubstr string) *dfSubNode {
	if n == nil {
		return nil
	}
	for _, s := range n.SubNodes {
		if (kind == "" || s.Kind == kind) && strings.Contains(s.Label, labelSubstr) {
			return s
		}
	}
	return nil
}

func findDFEdge(df *dataflowGraph, kind, fromNodeID, toNodeID, diffState string) *dfEdge {
	for _, e := range df.Edges {
		if (kind == "" || e.Kind == kind) &&
			(fromNodeID == "" || e.FromNode == fromNodeID) &&
			(toNodeID == "" || e.ToNode == toNodeID) &&
			(diffState == "" || e.Diff == diffState) {
			return e
		}
	}
	return nil
}

func TestDataflowExamplesDiffRedGreenPurpleAndIntegrity(t *testing.T) {
	beforePath := filepath.Join("..", "..", "examples", "diff", "before.ell")
	afterPath := filepath.Join("..", "..", "examples", "diff", "after.ell")

	doc := renderDiffFromPaths(t, beforePath, afterPath)
	stats := validateDiffHTMLDocument(t, doc)
	df := stats.dataflowJSON
	if df == nil {
		t.Fatal("missing #ell-dataflow payload")
	}

	// Verify toolbar ⇄ button, closed-by-default docked bottom panel, and controls.
	for _, want := range []string{
		`id="btn-dataflow"`,
		`>⇄</span><span class="df-btn-label"> Dataflow</span>`,
		`id="dataflow-panel" class="df-panel hidden" data-df-mode="diff"`,
		`id="df-resizer"`,
		`id="df-scope-group"`,
		`id="btn-df-callouts"`,
		`id="btn-df-unpin"`,
		`aria-pressed="true"`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("diff HTML missing expected dataflow UI markup %q", want)
		}
	}

	// Check Red (removed), Green (added), Purple (modified), Neutral (unchanged) nodes.
	expectNodeDiff := func(kind, name, wantDiff string) *dfNode {
		t.Helper()
		n := findDFNode(df, kind, name)
		if n == nil {
			t.Fatalf("missing node %s %q", kind, name)
		}
		if n.Diff != wantDiff {
			t.Errorf("node %s %q diff = %q, want %q", kind, name, n.Diff, wantDiff)
		}
		if n.Anchor == "" {
			t.Errorf("node %s %q missing click-to-jump anchor", kind, name)
		}
		return n
	}

	expectNodeDiff("listener", "https_ingress", "modified")
	expectNodeDiff("listener", "internal_auth", "unchanged")
	expectNodeDiff("listener", "metrics_ingress", "added")

	rcEdge := expectNodeDiff("route_config", "edge_routes", "modified")
	clApiV2 := expectNodeDiff("cluster", "api_v2", "modified")
	clLegacy := expectNodeDiff("cluster", "legacy_monolith", "removed")
	clCanary := expectNodeDiff("cluster", "api_canary", "added")
	clSearch := expectNodeDiff("cluster", "search_service", "added")
	clRL := expectNodeDiff("cluster", "ratelimit_service", "added")
	expectNodeDiff("cluster", "metrics_collector", "added")
	expectNodeDiff("cluster", "auth_service", "unchanged")

	if !clRL.CalloutOnly {
		t.Errorf("expected ratelimit_service cluster to have CalloutOnly=true")
	}

	// Verify HTTP filter sub-node diffs inside https_ingress filter chain.
	fcHttps := findDFNode(df, "filter_chain", "filter_chain #1")
	if fcHttps == nil || fcHttps.Diff != "modified" {
		t.Fatalf("expected modified filter_chain #1, got %+v", fcHttps)
	}
	if s := findDFSub(fcHttps, "tls", "TLSv1_2→TLSv1_3"); s == nil || s.Diff != "modified" {
		t.Errorf("expected modified tls sub-node with TLSv1_2→TLSv1_3, got %+v", s)
	}
	if s := findDFSub(fcHttps, "http_filter", "buffer"); s == nil || s.Diff != "modified" {
		t.Errorf("expected modified buffer filter sub-node, got %+v", s)
	}
	if s := findDFSub(fcHttps, "http_filter", "csrf"); s == nil || s.Diff != "removed" {
		t.Errorf("expected removed csrf filter sub-node, got %+v", s)
	}
	rlSub := findDFSub(fcHttps, "http_filter", "ratelimit")
	if rlSub == nil || rlSub.Diff != "added" {
		t.Fatalf("expected added ratelimit filter sub-node, got %+v", rlSub)
	}
	if e := findDFEdge(df, "callout", fcHttps.ID, clRL.ID, "added"); e == nil || e.FromSub != rlSub.ID {
		t.Errorf("expected added callout edge from ratelimit filter -> ratelimit_service, got %+v", e)
	}

	// Verify route sub-nodes & edge transitions (single -> weighted split!).
	rtUsers := findDFSub(rcEdge, "route", "users_api")
	if rtUsers == nil || rtUsers.Diff != "modified" {
		t.Fatalf("expected modified users_api route, got %+v", rtUsers)
	}
	if s := findDFSub(rcEdge, "route", "legacy_soap"); s == nil || s.Diff != "removed" {
		t.Errorf("expected removed legacy_soap route, got %+v", s)
	}
	if s := findDFSub(rcEdge, "route", "search_api"); s == nil || s.Diff != "added" {
		t.Errorf("expected added search_api route, got %+v", s)
	}
	if s := findDFSub(rcEdge, "route", "healthz"); s == nil || s.Diff != "unchanged" {
		t.Errorf("expected unchanged healthz route, got %+v", s)
	}

	// users_api switched from legacy_monolith (red) to 80% api_v2 + 20% api_canary (green).
	if e := findDFEdge(df, "traffic", rcEdge.ID, clLegacy.ID, "removed"); e == nil {
		t.Errorf("expected removed traffic edge edge_routes -> legacy_monolith")
	}
	if e := findDFEdge(df, "traffic", rcEdge.ID, clApiV2.ID, "added"); e == nil || e.Label != "80%" {
		t.Errorf("expected added 80%% traffic edge edge_routes -> api_v2, got %+v", e)
	}
	if e := findDFEdge(df, "traffic", rcEdge.ID, clCanary.ID, "added"); e == nil || e.Label != "20%" {
		t.Errorf("expected added 20%% traffic edge edge_routes -> api_canary, got %+v", e)
	}
	if e := findDFEdge(df, "traffic", rcEdge.ID, clSearch.ID, "added"); e == nil {
		t.Errorf("expected added traffic edge edge_routes -> search_service")
	}

	// Verify api_v2 endpoint sub-node diffs.
	if ep := findDFSub(clApiV2, "endpoint", "10.0.1.10:8080"); ep == nil || ep.Diff != "removed" {
		t.Errorf("expected removed endpoint 10.0.1.10:8080, got %+v", ep)
	}
	if ep := findDFSub(clApiV2, "endpoint", "10.0.1.11:8080"); ep == nil || ep.Diff != "unchanged" {
		t.Errorf("expected unchanged endpoint 10.0.1.11:8080, got %+v", ep)
	}
	if ep := findDFSub(clApiV2, "endpoint", "10.0.1.12:8080"); ep == nil || ep.Diff != "added" {
		t.Errorf("expected added endpoint 10.0.1.12:8080, got %+v", ep)
	}
}

func TestDataflowRealEgressAndIngressMultiHopAndMatcher(t *testing.T) {
	t.Run("egress_yaml_multi_hop_and_matcher", func(t *testing.T) {
		egressPath := filepath.Join("..", "..", "egress.yaml")
		ellSrc := decompileWireFileToELL(t, egressPath)
		f, _ := syntax.Parse("egress.ell", ellSrc)
		doc := RenderFile(f, "egress.ell", "dark", true, nil)
		stats := validateDiffHTMLDocument(t, doc)
		df := stats.dataflowJSON
		if df.Mode != "view" {
			t.Fatalf("mode = %q, want view", df.Mode)
		}

		lisEg := findDFNode(df, "listener", "egress")
		lisMitm := findDFNode(df, "listener", "mitm_listener")
		clMitm := findDFNode(df, "cluster", "mitm_internal")
		clExtProc := findDFNode(df, "cluster", "ext_proc_server")
		clSDSMint := findDFNode(df, "cluster", "sds_mint")
		fcMitm := findDFNode(df, "filter_chain", "egress_tls_mitm")
		fcClear := findDFNode(df, "filter_chain", "egress_cleartext")
		fcPass := findDFNode(df, "filter_chain", "egress_passthrough")
		dropNode := findDFNode(df, "drop", "⊘ drop / deny")
		bsNode := findDFNode(df, "bootstrap", "bootstrap")

		for name, ptr := range map[string]*dfNode{
			"egress": lisEg, "mitm_listener": lisMitm, "mitm_internal": clMitm,
			"ext_proc_server": clExtProc, "sds_mint": clSDSMint,
			"egress_tls_mitm": fcMitm, "egress_cleartext": fcClear, "egress_passthrough": fcPass,
			"drop": dropNode, "bootstrap": bsNode,
		} {
			if ptr == nil {
				t.Fatalf("egress dataflow missing expected node %q", name)
			}
		}
		if !lisMitm.Internal {
			t.Errorf("mitm_listener should have Internal=true")
		}
		if e := findDFEdge(df, "internal_hop", clMitm.ID, lisMitm.ID, "unchanged"); e == nil {
			t.Errorf("missing internal_hop edge mitm_internal -> mitm_listener")
		}
		if e := findDFEdge(df, "dispatch", lisMitm.ID, fcMitm.ID, "unchanged"); e == nil || e.Label != `"mitm"` {
			t.Errorf("missing matcher dispatch edge mitm_listener -> egress_tls_mitm, got %+v", e)
		}
		if e := findDFEdge(df, "drop", lisMitm.ID, dropNode.ID, "unchanged"); e == nil || e.Label != `"denied"` {
			t.Errorf("missing matcher drop edge mitm_listener -> drop, got %+v", e)
		}
		if !clExtProc.CalloutOnly {
			t.Errorf("ext_proc_server should have CalloutOnly=true")
		}
		if !clSDSMint.CalloutOnly {
			t.Errorf("sds_mint should have CalloutOnly=true")
		}
		if e := findDFEdge(df, "callout", fcMitm.ID, clSDSMint.ID, "unchanged"); e == nil {
			t.Errorf("missing callout edge egress_tls_mitm -> sds_mint")
		}
	})

	t.Run("ingress_xds_yaml_shared_rds_and_3_hop", func(t *testing.T) {
		ingPath := filepath.Join("..", "..", "ingress-xds.yaml")
		ellSrc := decompileWireFileToELL(t, ingPath)
		f, _ := syntax.Parse("ingress-xds.ell", ellSrc)
		stats := validateDiffHTMLDocument(t, RenderFile(f, "ingress-xds.ell", "dark", true, nil))
		df := stats.dataflowJSON

		rcSub := findDFNode(df, "route_config", "substrate_routes")
		lisMain := findDFNode(df, "listener", "main_internal")
		lisAct := findDFNode(df, "listener", "actor_connect")
		clMain := findDFNode(df, "cluster", "main_internal")
		clH1 := findDFNode(df, "cluster", "actor_tunnel_http1")
		clH2 := findDFNode(df, "cluster", "actor_tunnel_http2")
		clOtel := findDFNode(df, "cluster", "otel_collector_cluster")
		clAte := findDFNode(df, "cluster", "ate-cluster")

		for name, ptr := range map[string]*dfNode{
			"substrate_routes": rcSub, "main_internal(lis)": lisMain, "actor_connect(lis)": lisAct,
			"main_internal(cl)": clMain, "actor_tunnel_http1": clH1, "actor_tunnel_http2": clH2,
			"otel_collector_cluster": clOtel, "ate-cluster": clAte,
		} {
			if ptr == nil {
				t.Fatalf("ingress-xds dataflow missing expected node %q", name)
			}
		}
		// Count RDS fan-in to shared substrate_routes (should be 2: ingress_https_listener & main_internal).
		rdsFanIn := 0
		for _, e := range df.Edges {
			if e.Kind == "route_ref" && e.ToNode == rcSub.ID && e.Label == "RDS" {
				rdsFanIn++
			}
		}
		if rdsFanIn != 2 {
			t.Errorf("substrate_routes RDS fan-in = %d, want 2", rdsFanIn)
		}
		if findDFEdge(df, "internal_hop", clMain.ID, lisMain.ID, "") == nil {
			t.Errorf("missing internal_hop main_internal -> main_internal")
		}
		if findDFEdge(df, "internal_hop", clH1.ID, lisAct.ID, "") == nil {
			t.Errorf("missing internal_hop actor_tunnel_http1 -> actor_connect")
		}
		if findDFEdge(df, "internal_hop", clH2.ID, lisAct.ID, "") == nil {
			t.Errorf("missing internal_hop actor_tunnel_http2 -> actor_connect")
		}
		if !clOtel.CalloutOnly || !clAte.CalloutOnly {
			t.Errorf("expected otel_collector_cluster (%v) and ate-cluster (%v) to have CalloutOnly=true", clOtel.CalloutOnly, clAte.CalloutOnly)
		}
		if df.Stats.Secrets != 4 {
			t.Errorf("ingress-xds secrets count = %d, want 4", df.Stats.Secrets)
		}
	})
}

func TestDataflowViewDiffParityAndEdgeCases(t *testing.T) {
	src := `envoy_api = "v3"

%let $retry = {
  num_retries = 2
}

listener "edge" {
  address = "0.0.0.0:443"
  filter_chain {
    tls {
      certificate_sds = sds("my_cert")
    }
    http_connection_manager {
      rds { route_config_name = "shared_rc" }
      http_filters { router {} }
    }
  }
}

route_config "shared_rc" {
  virtual_host "vh" {
    domains = ["*"]
    route "r1" {
      match { prefix = "/" }
      forward {
        retry_policy $retry
        weighted_clusters {
          cluster "a" { weight = 60 }
          cluster "b" { weight = 40 }
        }
      }
    }
    route "ext" {
      match { prefix = "/ext" }
      forward { cluster = "undefined_external_cluster" }
    }
  }
}

cluster "a" { type = STATIC }
cluster "b" { type = STATIC }
secret "my_cert" { generic_secret = inline("x") }
`
	f1, _ := syntax.Parse("a.ell", []byte(src))
	f2, _ := syntax.Parse("b.ell", []byte(src))

	viewHTML := RenderFile(f1, "a.ell", "dark", true, nil)
	diffHTML := RenderDiff(elldiff.CompareFiles(f1, f2), DiffOptions{
		LeftTitle: "a.ell", RightTitle: "b.ell", ThemeName: "dark", ShowLineNumbers: true,
	})
	vStats := validateDiffHTMLDocument(t, viewHTML)
	dStats := validateDiffHTMLDocument(t, diffHTML)

	if len(vStats.dataflowJSON.Nodes) != len(dStats.dataflowJSON.Nodes) {
		t.Errorf("view/diff node count mismatch: view=%d diff=%d", len(vStats.dataflowJSON.Nodes), len(dStats.dataflowJSON.Nodes))
	}
	if len(vStats.dataflowJSON.Edges) != len(dStats.dataflowJSON.Edges) {
		t.Errorf("view/diff edge count mismatch: view=%d diff=%d", len(vStats.dataflowJSON.Edges), len(dStats.dataflowJSON.Edges))
	}
	for _, n := range dStats.dataflowJSON.Nodes {
		if n.Diff != "unchanged" {
			t.Errorf("identical diff produced non-unchanged node %q: %q", n.Name, n.Diff)
		}
	}

	// Verify weight modification produces a purple modified edge `60%→80%` and `%let` indirect change hint.
	srcMod := strings.ReplaceAll(src, "num_retries = 2", "num_retries = 5")
	srcMod = strings.ReplaceAll(srcMod, "weight = 60", "weight = 80")
	srcMod = strings.ReplaceAll(srcMod, "weight = 40", "weight = 20")
	fMod, _ := syntax.Parse("b.ell", []byte(srcMod))
	modHTML := RenderDiff(elldiff.CompareFiles(f1, fMod), DiffOptions{
		LeftTitle: "a.ell", RightTitle: "b.ell", ThemeName: "light", ShowLineNumbers: true,
	})
	mStats := validateDiffHTMLDocument(t, modHTML)
	rcNode := findDFNode(mStats.dataflowJSON, "route_config", "shared_rc")
	clA := findDFNode(mStats.dataflowJSON, "cluster", "a")
	if e := findDFEdge(mStats.dataflowJSON, "traffic", rcNode.ID, clA.ID, "modified"); e == nil || e.Label != "60%→80%" {
		t.Errorf("expected modified weighted edge 60%%→80%%, got %+v", e)
	}
	rt1 := findDFSub(rcNode, "route", "r1")
	if rt1 == nil || rt1.IndirectChange != "$retry" {
		t.Errorf("expected IndirectChange=$retry on route r1, got %+v", rt1)
	}

	// Empty / %let-only file: disabled ⇄ button and valid empty graph.
	emptyFile, _ := syntax.Parse("empty.ell", []byte("%let $x = 1\n"))
	emptyHTML := RenderFile(emptyFile, "empty.ell", "dark", true, nil)
	emptyStats := validateDiffHTMLDocument(t, emptyHTML)
	if len(emptyStats.dataflowJSON.Nodes) != 0 {
		t.Errorf("expected 0 nodes for %%let-only file, got %d", len(emptyStats.dataflowJSON.Nodes))
	}
	if !strings.Contains(emptyHTML, `id="btn-dataflow" class="btn-dataflow" type="button" aria-expanded="false" aria-controls="dataflow-panel" disabled`) {
		t.Errorf("expected disabled #btn-dataflow on empty graph")
	}
}

func TestDataflowJSLayoutAndFilterEngine(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node binary not available: %v", err)
	}

	// Generate real diff graph (before -> after) and multi-hop egress graph.
	beforePath := filepath.Join("..", "..", "examples", "diff", "before.ell")
	afterPath := filepath.Join("..", "..", "examples", "diff", "after.ell")
	diffDF := extractDataflowJSONFromHTML(t, renderDiffFromPaths(t, beforePath, afterPath))

	egressPath := filepath.Join("..", "..", "egress.yaml")
	egFile, _ := syntax.Parse("egress.ell", decompileWireFileToELL(t, egressPath))
	egDF := extractDataflowJSONFromHTML(t, RenderFile(egFile, "egress.ell", "dark", true, nil))

	diffJSON, _ := json.Marshal(diffDF)
	egJSON, _ := json.Marshal(egDF)

	// Execute assets/dataflow_graph.js in Node and assert layout & filtering invariants.
	harness := `
const fs = require('fs');
const vm = require('vm');
const code = fs.readFileSync(process.argv[2], 'utf8');
vm.runInThisContext(code);
const eng = globalThis.__ellDataflowEngine;
if (!eng) throw new Error('missing __ellDataflowEngine');

function assertValidLayout(name, graph, opts) {
  const f = eng.filterDataflowGraph(graph, opts);
  const lay = eng.layoutDataflowGraph(f.nodes, f.edges, { compact: false });
  for (const n of f.nodes) {
    const p = lay.pos[n.id];
    if (!p || !Number.isFinite(p.x) || !Number.isFinite(p.y) || p.w <= 0 || p.h <= 0) {
      throw new Error(name + ': invalid pos for node ' + n.id + ': ' + JSON.stringify(p));
    }
  }
  return { f, lay };
}

const diffGraph = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
const egGraph = JSON.parse(fs.readFileSync(process.argv[4], 'utf8'));

// 1. Diff Full Context vs Changed Paths vs Callouts Off.
const dAll = assertValidLayout('diff-all', diffGraph, { scope: 'all', showCallouts: true, showSecrets: false, showOrphans: true });
const dPaths = assertValidLayout('diff-paths', diffGraph, { scope: 'paths', showCallouts: true, showSecrets: false, showOrphans: true });
const dNoCall = assertValidLayout('diff-no-callouts', diffGraph, { scope: 'all', showCallouts: false, showSecrets: false, showOrphans: true });

if (dPaths.f.nodes.some(n => n.name === 'internal_auth' || n.name === 'auth_service')) {
  throw new Error('Changed Paths should hide untouched internal_auth/auth_service island');
}
if (!dPaths.f.nodes.some(n => n.name === 'https_ingress') || !dPaths.f.nodes.some(n => n.name === 'legacy_monolith')) {
  throw new Error('Changed Paths missing modified/removed nodes');
}
if (dNoCall.f.nodes.some(n => n.name === 'ratelimit_service')) {
  throw new Error('showCallouts=false should hide callout-only cluster ratelimit_service');
}

// 2. Egress multi-hop rank monotonicity: egress < mitm_internal < mitm_listener < egress_tls_mitm.
const egRes = assertValidLayout('egress-all', egGraph, { scope: 'all', showCallouts: true, showSecrets: false, showOrphans: true });
const byName = Object.fromEntries(egRes.f.nodes.map(n => [n.kind + ':' + n.name, n]));
const rEg = egRes.lay.rank[byName['listener:egress'].id];
const rMitmCl = egRes.lay.rank[byName['cluster:mitm_internal'].id];
const rMitmLis = egRes.lay.rank[byName['listener:mitm_listener'].id];
const rMitmFc = egRes.lay.rank[byName['filter_chain:egress_tls_mitm'].id];
if (!(rEg < rMitmCl && rMitmCl < rMitmLis && rMitmLis < rMitmFc)) {
  throw new Error('Unexpected multi-hop ranks: ' + JSON.stringify({ rEg, rMitmCl, rMitmLis, rMitmFc }));
}

// 3. Cycle resilience test: internal listener cycle must not infinite loop and must flag back-edge.
const cyc = {
  mode: 'view',
  nodes: [
    { id: 'a', kind: 'listener', name: 'a', diff: 'unchanged' },
    { id: 'b', kind: 'cluster', name: 'b', diff: 'unchanged' }
  ],
  edges: [
    { id: 'e1', kind: 'traffic', fromNode: 'a', toNode: 'b', diff: 'unchanged' },
    { id: 'e2', kind: 'internal_hop', fromNode: 'b', toNode: 'a', diff: 'unchanged' }
  ]
};
const cycRes = assertValidLayout('cycle', cyc, { scope: 'all', showCallouts: true });
if (!cycRes.lay.backEdgeSet['e2']) {
  throw new Error('Expected cycle back-edge e2 to be detected');
}

// 4. computeConnectedSubgraph tests (directed upstream + downstream reachability for pin/trace).
if (typeof eng.computeConnectedSubgraph !== 'function') {
  throw new Error('missing computeConnectedSubgraph on __ellDataflowEngine');
}
// 4a. Diff graph: pinning internal_auth connects only to its filter chain and auth_service, not https_ingress.
const dByName = Object.fromEntries(dAll.f.nodes.map(n => [n.kind + ':' + n.name, n]));
const subAuth = eng.computeConnectedSubgraph(dByName['listener:internal_auth'].id, dAll.f.edges);
if (!subAuth.nodes[dByName['listener:internal_auth'].id] || !subAuth.nodes[dByName['cluster:auth_service'].id]) {
  throw new Error('Pinning internal_auth must keep internal_auth and auth_service');
}
if (subAuth.nodes[dByName['listener:https_ingress'].id] || subAuth.nodes[dByName['route_config:edge_routes'].id]) {
  throw new Error('Pinning internal_auth must exclude unrelated https_ingress/edge_routes island');
}
// 4b. Egress multi-hop: pinning egress_tls_mitm includes upstream egress -> mitm_internal -> mitm_listener and downstream sds_mint, excluding sibling chains/drop.
const subMitm = eng.computeConnectedSubgraph(byName['filter_chain:egress_tls_mitm'].id, egRes.f.edges);
for (const key of ['listener:egress', 'cluster:mitm_internal', 'listener:mitm_listener', 'filter_chain:egress_tls_mitm', 'cluster:sds_mint']) {
  if (!subMitm.nodes[byName[key].id]) {
    throw new Error('Pinning egress_tls_mitm missing connected node ' + key);
  }
}
for (const key of ['filter_chain:egress_cleartext', 'filter_chain:egress_passthrough', 'drop:⊘ drop / deny']) {
  if (subMitm.nodes[byName[key].id]) {
    throw new Error('Pinning egress_tls_mitm should exclude sibling branch node ' + key);
  }
}
// 4c. Cycle with upstream feeder (x -> b <-> a): pinning a must include x, b, a and all 3 edges.
const cycFeedEdges = [
  { id: 'e_xb', fromNode: 'x', toNode: 'b' },
  { id: 'e_ba', fromNode: 'b', toNode: 'a' },
  { id: 'e_ab', fromNode: 'a', toNode: 'b' }
];
const subCycFeed = eng.computeConnectedSubgraph('a', cycFeedEdges);
for (const nid of ['x', 'b', 'a']) {
  if (!subCycFeed.nodes[nid]) throw new Error('Cycle-feeder pin missing node ' + nid);
}
for (const eid of ['e_xb', 'e_ba', 'e_ab']) {
  if (!subCycFeed.edges[eid]) throw new Error('Cycle-feeder pin missing edge ' + eid);
}
`
	tmpDir := t.TempDir()
	scriptPath := filepath.Join(tmpDir, "test_df.js")
	diffPath := filepath.Join(tmpDir, "diff.json")
	egPath := filepath.Join(tmpDir, "egress.json")
	_ = os.WriteFile(scriptPath, []byte(harness), 0o644)
	_ = os.WriteFile(diffPath, diffJSON, 0o644)
	_ = os.WriteFile(egPath, egJSON, 0o644)

	cmd := exec.Command(nodeBin, scriptPath, filepath.Join("assets", "dataflow_graph.js"), diffPath, egPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("Node dataflow engine test failed: %v\n%s", err, out.String())
	}
}

func TestDataflowInteractiveDOMViewAndDiff(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node binary not available: %v", err)
	}

	beforePath := filepath.Join("..", "..", "examples", "diff", "before.ell")
	afterPath := filepath.Join("..", "..", "examples", "diff", "after.ell")

	viewHTMLStr := RenderFile(parseFileFromDisk(t, afterPath), afterPath, "dark", true, nil)
	diffHTMLStr := renderDiffFromPaths(t, beforePath, afterPath)

	harnessPrefix := loadDOMHarnessPrefix(t)

	domScript := harnessPrefix + `
doc.createElementNS = function(_ns, tag) { return doc.createElement(tag); };
sandbox.Event = function(type) { return makeEvent(type); };
vm.runInNewContext(inlineScript, sandbox, { filename: "ell-dataflow-dom.js" });

const code = doc.getElementById("ell-code");
const btnDF = doc.getElementById("btn-dataflow");
const panel = doc.getElementById("dataflow-panel");
const svg = doc.getElementById("df-svg");
const btnBack = doc.getElementById("btn-nav-back");
const btnCollapseAll = doc.getElementById("btn-collapse-all");
const btnCallouts = doc.getElementById("btn-df-callouts");
const btnUnpin = doc.getElementById("btn-df-unpin");
const btnMax = doc.getElementById("btn-df-max");
const btnClose = doc.getElementById("btn-df-close");

assert(btnDF && panel && svg, "dataflow UI elements must exist");
assert(panel.classList.contains("hidden"), "dataflow panel starts closed by default");
assert(btnDF.getAttribute("aria-expanded") === "false", "btn-dataflow starts aria-expanded=false");

// 1. Click ⇄ Dataflow button -> opens panel and lazily renders SVG cards, sub-nodes, and edges.
btnDF.click();
assert(!panel.classList.contains("hidden"), "clicking ⇄ opens dataflow panel");
assert(btnDF.getAttribute("aria-expanded") === "true", "btn-dataflow aria-expanded=true");
const nodes = svg.querySelectorAll(".df-node");
const subs = svg.querySelectorAll(".df-sub");
const edges = svg.querySelectorAll(".df-edge");
assert(nodes.length >= 6, "expected >=6 rendered SVG nodes, got " + nodes.length);
assert(subs.length >= 6, "expected >=6 rendered SVG sub-nodes, got " + subs.length);
assert(edges.length >= 6, "expected >=6 rendered SVG edges, got " + edges.length);

// 2. Collapse all folds, then click a sub-node -> jumps, auto-expands folds, flashes target in #ell-code.
btnCollapseAll.click();
const clickableSub = svg.querySelector(".df-sub[data-df-anchor]");
assert(clickableSub, "expected clickable .df-sub with data-df-anchor");
const subAnchor = clickableSub.getAttribute("data-df-anchor");
const subTarget = doc.getElementById(subAnchor);
assert(subTarget, "target DOM element for sub-node anchor " + subAnchor + " must exist");
clickableSub.click();
assert(subTarget.classList.contains("jump-flash"), "clicking sub-node flashes target element in #ell-code");
let cur = subTarget.parentElement;
while (cur) {
  if (cur.classList && cur.classList.contains("fold-wrap")) {
    assert(!cur.classList.contains("collapsed"), "clicking sub-node auto-expands collapsed ancestor fold");
  }
  cur = cur.parentElement;
}

// 3. Click a top-level node -> jumps & pushes onto back history.
const clickableNode = svg.querySelector(".df-node[data-df-anchor]");
assert(clickableNode, "expected clickable .df-node with data-df-anchor");
const nodeAnchor = clickableNode.getAttribute("data-df-anchor");
const nodeTarget = doc.getElementById(nodeAnchor);
assert(nodeTarget, "target DOM element for node anchor " + nodeAnchor + " must exist");
clickableNode.click();
assert(nodeTarget.classList.contains("jump-flash"), "clicking node flashes target element");
if (nodeAnchor !== subAnchor) {
  assert(btnBack.disabled === false, "clicking graph nodes pushes onto navigation history");
}

// 4. Callouts toggle ON by default with dashed class; clicking hides callout edges.
assert(btnCallouts.getAttribute("aria-pressed") === "true", "Callouts toggle starts ON");
const calloutsBefore = svg.querySelectorAll(".df-edge.df-kind-callout").length;
assert(calloutsBefore >= 1, "expected at least one callout edge (ratelimit -> ratelimit_service)");
btnCallouts.click();
assert(btnCallouts.getAttribute("aria-pressed") === "false", "Callouts toggle switches OFF");
assert(svg.querySelectorAll(".df-edge.df-kind-callout").length === 0, "turning off Callouts hides callout edges");
btnCallouts.click();
assert(svg.querySelectorAll(".df-edge.df-kind-callout").length === calloutsBefore, "re-enabling Callouts restores edges");

// 4b. Pin button on every node: toggles gray-out (.df-pin-dim) on unconnected nodes/edges.
assert(btnUnpin && btnUnpin.classList.contains("hidden"), "btn-df-unpin starts hidden");
const pinBtns = svg.querySelectorAll(".df-pin-btn");
assert(pinBtns.length === svg.querySelectorAll(".df-node").length, "every rendered node has a pin button");
pinBtns.forEach(b => assert(b.getAttribute("aria-pressed") === "false", "pin button starts aria-pressed=false"));

const dfPayload = JSON.parse(doc.getElementById("ell-dataflow").textContent);
const findPayloadNode = (kind, name) => dfPayload.nodes.find(n => n.kind === kind && n.name === name);
const nInternalAuth = findPayloadNode("listener", "internal_auth");
const nAuthSvc = findPayloadNode("cluster", "auth_service");
const nHttps = findPayloadNode("listener", "https_ingress");
const nEdgeRoutes = findPayloadNode("route_config", "edge_routes");
const nRateLimit = findPayloadNode("cluster", "ratelimit_service");
assert(nInternalAuth && nAuthSvc && nHttps && nEdgeRoutes && nRateLimit, "expected fixture nodes in #ell-dataflow");

const getNodeEl = (id) => svg.querySelector('.df-node[data-node-id="' + id + '"]');
const getPinBtn = (id) => svg.querySelector('.df-pin-btn[data-pin-node="' + id + '"]');

// Clear any prior jump-flash on internal_auth target before clicking its pin button.
const authAnchorEl = doc.getElementById(nInternalAuth.anchor);
if (authAnchorEl) authAnchorEl.classList.remove("jump-flash");

// Click pin on internal_auth -> pins without jumping to code, grays out unconnected nodes/edges.
getPinBtn(nInternalAuth.id).click();
if (authAnchorEl) {
  assert(!authAnchorEl.classList.contains("jump-flash"), "clicking pin button must not trigger code jump");
}
assert(getNodeEl(nInternalAuth.id).classList.contains("df-pinned"), "pinned node gets .df-pinned");
assert(getPinBtn(nInternalAuth.id).classList.contains("df-pin-active"), "pinned button gets .df-pin-active");
assert(getPinBtn(nInternalAuth.id).getAttribute("aria-pressed") === "true", "pinned button aria-pressed=true");
assert(!btnUnpin.classList.contains("hidden"), "btn-df-unpin becomes visible when pinned");
assert(btnUnpin.textContent.includes("internal_auth"), "btn-df-unpin shows pinned node name");
assert(!getNodeEl(nInternalAuth.id).classList.contains("df-pin-dim"), "pinned node is not dimmed");
assert(!getNodeEl(nAuthSvc.id).classList.contains("df-pin-dim"), "connected downstream cluster auth_service is not dimmed");
assert(getNodeEl(nHttps.id).classList.contains("df-pin-dim"), "unconnected listener https_ingress is grayed out");
assert(getNodeEl(nEdgeRoutes.id).classList.contains("df-pin-dim"), "unconnected route_config edge_routes is grayed out");
assert(svg.querySelectorAll(".df-edge.df-pin-dim").length >= 1, "unconnected edges are grayed out");
assert(svg.querySelectorAll(".df-edge.df-pin-edge-hi").length >= 1, "connected edges get .df-pin-edge-hi");

// Hovering another node while pinned must NOT clear pin state.
getNodeEl(nHttps.id).dispatchEvent(makeEvent("mouseenter", { clientX: 120, clientY: 90 }));
getNodeEl(nHttps.id).dispatchEvent(makeEvent("mouseleave"));
assert(getNodeEl(nInternalAuth.id).classList.contains("df-pinned"), "hover must not clear .df-pinned");
assert(getNodeEl(nHttps.id).classList.contains("df-pin-dim"), "hover must not clear .df-pin-dim");

// Switching pin directly to https_ingress updates dimming to the new flow.
getPinBtn(nHttps.id).click();
assert(!getNodeEl(nInternalAuth.id).classList.contains("df-pinned"), "old pinned node unpins when switching");
assert(getNodeEl(nInternalAuth.id).classList.contains("df-pin-dim"), "old node becomes grayed out after switching pin");
assert(getNodeEl(nHttps.id).classList.contains("df-pinned"), "new node gets .df-pinned");
assert(!getNodeEl(nEdgeRoutes.id).classList.contains("df-pin-dim"), "connected edge_routes is not grayed out");

// Keyboard Enter on active pin button unpins.
getPinBtn(nHttps.id).dispatchEvent(makeEvent("keydown", { key: "Enter" }));
assert(svg.querySelectorAll(".df-pinned").length === 0, "Enter on active pin button clears .df-pinned");
assert(svg.querySelectorAll(".df-pin-dim").length === 0, "Enter on active pin button clears all .df-pin-dim");
assert(btnUnpin.classList.contains("hidden"), "btn-df-unpin hides after unpin");

// Re-pin and clear via Escape key.
getPinBtn(nInternalAuth.id).click();
assert(svg.querySelectorAll(".df-pin-dim").length >= 1, "re-pin dims unconnected nodes");
doc.dispatchEvent(makeEvent("keydown", { key: "Escape" }));
assert(svg.querySelectorAll(".df-pinned").length === 0 && svg.querySelectorAll(".df-pin-dim").length === 0, "Escape unpins pinned node");
assert(!panel.classList.contains("hidden"), "Escape unpins without closing panel");

// Re-pin and clear via toolbar Unpin chip.
getPinBtn(nInternalAuth.id).click();
assert(!btnUnpin.classList.contains("hidden"), "btn-df-unpin visible before toolbar unpin");
btnUnpin.click();
assert(svg.querySelectorAll(".df-pinned").length === 0 && svg.querySelectorAll(".df-pin-dim").length === 0, "clicking btn-df-unpin clears pin");
assert(btnUnpin.classList.contains("hidden"), "btn-df-unpin hides after click");

// Auto-clear pin if the pinned node gets filtered out (e.g. callout-only cluster when Callouts toggled off).
getPinBtn(nRateLimit.id).click();
assert(getNodeEl(nRateLimit.id).classList.contains("df-pinned"), "callout cluster ratelimit_service can be pinned");
btnCallouts.click();
assert(btnUnpin.classList.contains("hidden"), "hiding callouts auto-clears pin on callout-only cluster");
assert(svg.querySelectorAll(".df-pin-dim").length === 0, "auto-cleared pin leaves zero stale .df-pin-dim nodes");
btnCallouts.click();

// Pin survives Compact mode re-render when node remains visible.
const btnCompact = doc.getElementById("btn-df-compact");
getPinBtn(nHttps.id).click();
btnCompact.click();
assert(getNodeEl(nHttps.id).classList.contains("df-pinned"), "pin persists across Compact mode toggle");
assert(getNodeEl(nInternalAuth.id).classList.contains("df-pin-dim"), "unconnected nodes remain grayed out in Compact mode");
btnCompact.click();
btnUnpin.click();

// 5. Diff-mode specific assertions: red/green/purple classes + Changes-Only sync.
if (mode === "diff") {
  assert(svg.querySelectorAll(".df-node.df-diff-removed").length >= 1, "diff graph has red removed nodes");
  assert(svg.querySelectorAll(".df-node.df-diff-added").length >= 1, "diff graph has green added nodes");
  assert(svg.querySelectorAll(".df-node.df-diff-modified").length >= 1, "diff graph has purple modified nodes");
  assert(svg.querySelectorAll(".df-edge.df-diff-removed").length >= 1, "diff graph has red removed edges");
  assert(svg.querySelectorAll(".df-edge.df-diff-added").length >= 1, "diff graph has green added edges");

  const totalNodesFull = svg.querySelectorAll(".df-node").length;
  getPinBtn(nInternalAuth.id).click();
  assert(getNodeEl(nInternalAuth.id).classList.contains("df-pinned"), "can pin unchanged node before switching diff scope");
  const btnModeChanges = doc.getElementById("btn-mode-changes");
  btnModeChanges.click();
  const pathsBtn = doc.querySelector('#df-scope-group button[data-df-scope="paths"]');
  assert(pathsBtn && pathsBtn.getAttribute("aria-pressed") === "true", "Changes Only syncs graph scope to Changed Paths");
  const totalNodesPaths = svg.querySelectorAll(".df-node").length;
  assert(totalNodesPaths < totalNodesFull, "Changed Paths hides untouched islands (" + totalNodesPaths + " < " + totalNodesFull + ")");
  assert(btnUnpin.classList.contains("hidden") && svg.querySelectorAll(".df-pin-dim").length === 0, "Changed Paths hiding pinned node auto-clears pin");
}

// 6. Maximize & Close controls.
btnMax.click();
assert(panel.classList.contains("df-maximized"), "btn-df-max toggles .df-maximized");
btnMax.click();
assert(!panel.classList.contains("df-maximized"), "second click restores panel height");
btnClose.click();
assert(panel.classList.contains("hidden"), "btn-df-close closes panel");
assert(btnDF.getAttribute("aria-expanded") === "false", "closing panel resets aria-expanded=false");
`

	tmpDir := t.TempDir()
	scriptPath := filepath.Join(tmpDir, "dom_df_test.js")
	if err := os.WriteFile(scriptPath, []byte(domScript), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		mode string
		html string
	}{
		{name: "view_html", mode: "view", html: viewHTMLStr},
		{name: "diff_html", mode: "diff", html: diffHTMLStr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			htmlPath := filepath.Join(tmpDir, tc.name+".html")
			if err := os.WriteFile(htmlPath, []byte(tc.html), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(nodeBin, scriptPath, tc.mode, htmlPath)
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &out
			if err := cmd.Run(); err != nil {
				t.Fatalf("DOM dataflow test (%s) failed: %v\n%s", tc.name, err, out.String())
			}
		})
	}
}

func TestDataflowLargeControlPlaneSnapshotsAndMutatedEgressDiff(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane")
	for _, name := range []string{"istio_sidecar_snapshot.json", "envoy_gateway_snapshot.yaml"} {
		t.Run(name, func(t *testing.T) {
			inPath := filepath.Join(corpusDir, name)
			ellSrc := decompileWireFileToELL(t, inPath)
			f, _ := syntax.Parse(name+".ell", ellSrc)
			stats := validateDiffHTMLDocument(t, RenderFile(f, name+".ell", "dark", true, nil))
			if len(stats.dataflowJSON.Nodes) == 0 {
				t.Errorf("%s produced empty dataflow graph", name)
			}
		})
	}

	// Mutate decompiled egress.yaml (modify filter_chain_matcher + swap cluster + change timeout) and diff.
	t.Run("mutated_egress_diff_integrity", func(t *testing.T) {
		egPath := filepath.Join("..", "..", "egress.yaml")
		leftSrc := string(decompileWireFileToELL(t, egPath))
		rightSrc := strings.Replace(leftSrc, `value = "denied"`, `value = "egress_cleartext"`, 1)
		rightSrc = strings.Replace(rightSrc, `connect_timeout = 1s`, `connect_timeout = 3s`, 1)
		fL, _ := syntax.Parse("egress-a.ell", []byte(leftSrc))
		fR, _ := syntax.Parse("egress-b.ell", []byte(rightSrc))
		htmlDoc := RenderDiff(elldiff.CompareFiles(fL, fR), DiffOptions{
			LeftTitle: "egress-a.ell", RightTitle: "egress-b.ell", ThemeName: "dark", ShowLineNumbers: true,
		})
		stats := validateDiffHTMLDocument(t, htmlDoc)
		if stats.dataflowJSON.Stats.Modified == 0 {
			t.Errorf("expected modified nodes in mutated egress diff")
		}
	})
}
