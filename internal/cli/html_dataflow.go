package cli

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/elldiff"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

// dataflowGraph is the JSON payload embedded inside <script id="ell-dataflow" type="application/json">.
type dataflowGraph struct {
	Mode  string       `json:"mode"` // "view" or "diff"
	Stats dfGraphStats `json:"stats"`
	Nodes []*dfNode    `json:"nodes"`
	Edges []*dfEdge    `json:"edges"`
}

type dfGraphStats struct {
	Listeners int `json:"listeners"`
	Chains    int `json:"chains"`
	Routes    int `json:"routes"`
	Clusters  int `json:"clusters"`
	Secrets   int `json:"secrets"`
	Added     int `json:"added,omitempty"`
	Removed   int `json:"removed,omitempty"`
	Modified  int `json:"modified,omitempty"`
}

type dfNode struct {
	ID          string       `json:"id"`
	Kind        string       `json:"kind"` // "listener", "filter_chain", "route_config", "cluster", "endpoints", "secret", "bootstrap", "external", "drop"
	Name        string       `json:"name"`
	Subtitle    string       `json:"subtitle,omitempty"`
	Anchor      string       `json:"anchor,omitempty"`
	RefAnchors  []string     `json:"refAnchors,omitempty"`
	Diff        string       `json:"diff"` // "unchanged", "added", "removed", "modified"
	Internal    bool         `json:"internal,omitempty"`
	External    bool         `json:"external,omitempty"`
	CalloutOnly bool         `json:"calloutOnly,omitempty"`
	ProtoType   string       `json:"protoType,omitempty"`
	Badges      []string     `json:"badges,omitempty"`
	Info        string       `json:"info,omitempty"`
	SubNodes    []*dfSubNode `json:"subnodes,omitempty"`
}

type dfSubNode struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Group          string `json:"group,omitempty"`
	Label          string `json:"label"`
	Detail         string `json:"detail,omitempty"`
	Tag            string `json:"tag,omitempty"`
	Anchor         string `json:"anchor,omitempty"`
	Diff           string `json:"diff"`
	ProtoType      string `json:"protoType,omitempty"`
	IndirectChange string `json:"indirectChange,omitempty"`
}

type dfEdge struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // "dispatch", "route_ref", "traffic", "internal_hop", "callout", "eds", "sds", "drop"
	FromNode string `json:"fromNode"`
	FromSub  string `json:"fromSub,omitempty"`
	ToNode   string `json:"toNode"`
	ToSub    string `json:"toSub,omitempty"`
	Label    string `json:"label,omitempty"`
	Anchor   string `json:"anchor,omitempty"`
	Diff     string `json:"diff"`
}

// dfAnchorRegistry maps CST/ItemDiff nodes to unique DOM id attributes for dataflow jump targets.
// Existing symbol anchors from htmlSymbolIndex / diffSymbolIndex are reused when present;
// sub-nodes without a symbol definition receive deterministic "df-..." IDs.
type dfAnchorRegistry struct {
	itemAnchor         map[*elldiff.ItemDiff]string
	blockAnchor        map[*syntax.Block]string
	attrAnchor         map[*syntax.Attribute]string
	entryAnchor        map[*syntax.ObjectEntry]string
	objEntryDiffAnchor map[*elldiff.ObjectEntryDiff]string

	usedIDs map[string]int
	seq     int
}

func newDFAnchorRegistry() *dfAnchorRegistry {
	return &dfAnchorRegistry{
		itemAnchor:         make(map[*elldiff.ItemDiff]string),
		blockAnchor:        make(map[*syntax.Block]string),
		attrAnchor:         make(map[*syntax.Attribute]string),
		entryAnchor:        make(map[*syntax.ObjectEntry]string),
		objEntryDiffAnchor: make(map[*elldiff.ObjectEntryDiff]string),
		usedIDs:            make(map[string]int),
	}
}

func (a *dfAnchorRegistry) mint(kind string) string {
	a.seq++
	return fmt.Sprintf("df-%s-%d", kind, a.seq)
}

func (a *dfAnchorRegistry) lookupItem(it *elldiff.ItemDiff) string {
	if a == nil || it == nil {
		return ""
	}
	return a.itemAnchor[it]
}

func (a *dfAnchorRegistry) lookupBlock(blk *syntax.Block) string {
	if a == nil || blk == nil {
		return ""
	}
	return a.blockAnchor[blk]
}

func (a *dfAnchorRegistry) lookupAttr(attr *syntax.Attribute) string {
	if a == nil || attr == nil {
		return ""
	}
	return a.attrAnchor[attr]
}

func (a *dfAnchorRegistry) lookupEntry(ent *syntax.ObjectEntry) string {
	if a == nil || ent == nil {
		return ""
	}
	return a.entryAnchor[ent]
}

func (a *dfAnchorRegistry) lookupObjEntryDiff(ed *elldiff.ObjectEntryDiff) string {
	if a == nil || ed == nil {
		return ""
	}
	return a.objEntryDiffAnchor[ed]
}

// dfEntry unifies a CST item (view mode or Unchanged/Added/Removed diff subtree)
// with a structural *elldiff.ItemDiff (diff mode).
type dfEntry struct {
	change elldiff.ChangeKind
	diff   *elldiff.ItemDiff
	left   syntax.Item
	right  syntax.Item
}

func (e dfEntry) authItem() syntax.Item {
	if e.change == elldiff.Removed {
		if e.left != nil {
			return e.left
		}
		return e.right
	}
	if e.right != nil {
		return e.right
	}
	return e.left
}

func (e dfEntry) authBlock() *syntax.Block {
	b, _ := e.authItem().(*syntax.Block)
	return b
}

func (e dfEntry) leftBlock() *syntax.Block {
	b, _ := e.left.(*syntax.Block)
	return b
}

func (e dfEntry) rightBlock() *syntax.Block {
	b, _ := e.right.(*syntax.Block)
	return b
}

func (e dfEntry) authAttr() *syntax.Attribute {
	a, _ := e.authItem().(*syntax.Attribute)
	return a
}

func (e dfEntry) blockType() string {
	if b := e.authBlock(); b != nil {
		return b.Type.Raw
	}
	return ""
}

func (e dfEntry) firstLabel() string {
	if b := e.authBlock(); b != nil {
		return firstBlockLabel(b)
	}
	return ""
}

func (e dfEntry) attrKey() string {
	if a := e.authAttr(); a != nil {
		return a.KeyName()
	}
	return ""
}

func (e dfEntry) children() []dfEntry {
	if e.diff != nil && e.diff.Change == elldiff.Modified {
		if len(e.diff.Children) > 0 {
			out := make([]dfEntry, 0, len(e.diff.Children))
			for _, ch := range e.diff.Children {
				if ch == nil {
					continue
				}
				out = append(out, dfEntry{
					change: ch.Change,
					diff:   ch,
					left:   ch.LeftItem,
					right:  ch.RightItem,
				})
			}
			return out
		}
		if isWholesaleBlockModified(e.diff) {
			var out []dfEntry
			if lb := e.leftBlock(); lb != nil {
				for _, ch := range lb.Items {
					out = append(out, dfEntry{change: elldiff.Removed, left: ch})
				}
			}
			if rb := e.rightBlock(); rb != nil {
				for _, ch := range rb.Items {
					out = append(out, dfEntry{change: elldiff.Added, right: ch})
				}
			}
			return out
		}
	}
	blk := e.authBlock()
	if blk == nil || len(blk.Items) == 0 {
		return nil
	}
	out := make([]dfEntry, 0, len(blk.Items))
	for _, ch := range blk.Items {
		if e.change == elldiff.Removed {
			out = append(out, dfEntry{change: elldiff.Removed, left: ch})
		} else if e.change == elldiff.Added {
			out = append(out, dfEntry{change: elldiff.Added, right: ch})
		} else {
			out = append(out, dfEntry{change: elldiff.Unchanged, left: ch, right: ch})
		}
	}
	return out
}

// dfExtractor builds a dataflowGraph and dfAnchorRegistry for either View or Diff mode.
type dfExtractor struct {
	mode      string
	viewSyms  *htmlSymbolIndex
	diffSyms  *diffSymbolIndex
	anchors   *dfAnchorRegistry
	graph     *dataflowGraph
	nodeSeq   int
	subSeq    int
	edgeSeq   int

	leftLets     map[string]*syntax.LetDecl
	rightLets    map[string]*syntax.LetDecl
	changedLets  map[string]elldiff.ChangeKind
	leftAliases  map[string]string
	rightAliases map[string]string

	// Side-aware resource lookup tables (kind -> name -> nodes).
	byKindName map[string]map[string][]*dfNode
	extNodes   map[string]*dfNode // key: kind + ":" + name
	dropNode   *dfNode

	// Track top-level entries for two-pass extraction.
	listeners    []dfIndexedTop
	routeConfigs []dfIndexedTop
	clusters     []dfIndexedTop
	endpoints    []dfIndexedTop
	secrets      []dfIndexedTop
	bootstraps   []dfEntry

	// For detecting loopback cluster -> bootstrap.admin connections.
	adminAddr   string
	adminEntry  *dfEntry
	adminAnchor string
	adminNode   *dfNode
	adminSubID  string

	// Deduplication map for edges.
	seenEdges map[string]bool
}

type dfIndexedTop struct {
	entry dfEntry
	node  *dfNode
}

func newDFExtractor(mode string, viewSyms *htmlSymbolIndex, diffSyms *diffSymbolIndex) *dfExtractor {
	return &dfExtractor{
		mode:         mode,
		viewSyms:     viewSyms,
		diffSyms:     diffSyms,
		anchors:      newDFAnchorRegistry(),
		graph:        &dataflowGraph{Mode: mode},
		leftLets:     make(map[string]*syntax.LetDecl),
		rightLets:    make(map[string]*syntax.LetDecl),
		changedLets:  make(map[string]elldiff.ChangeKind),
		leftAliases:  make(map[string]string),
		rightAliases: make(map[string]string),
		byKindName:   make(map[string]map[string][]*dfNode),
		extNodes:     make(map[string]*dfNode),
		seenEdges:    make(map[string]bool),
	}
}

func extractFileDataflow(file *syntax.File, syms *htmlSymbolIndex) (*dataflowGraph, *dfAnchorRegistry) {
	ext := newDFExtractor("view", syms, nil)
	if file == nil {
		return ext.graph, ext.anchors
	}
	if syms != nil {
		for k, v := range syms.aliasPkg {
			ext.leftAliases[k] = v
			ext.rightAliases[k] = v
		}
	}
	entries := make([]dfEntry, 0, len(file.Items))
	for _, it := range file.Items {
		entries = append(entries, dfEntry{change: elldiff.Unchanged, left: it, right: it})
	}
	ext.run(entries)
	return ext.graph, ext.anchors
}

func extractDiffDataflow(diff *elldiff.DocumentDiff, syms *diffSymbolIndex) (*dataflowGraph, *dfAnchorRegistry) {
	ext := newDFExtractor("diff", nil, syms)
	if diff == nil {
		return ext.graph, ext.anchors
	}
	for k, v := range diff.LeftAliases {
		ext.leftAliases[k] = v
	}
	for k, v := range diff.RightAliases {
		ext.rightAliases[k] = v
	}
	entries := make([]dfEntry, 0, len(diff.Items))
	for _, it := range diff.Items {
		if it == nil {
			continue
		}
		entries = append(entries, dfEntry{
			change: it.Change,
			diff:   it,
			left:   it.LeftItem,
			right:  it.RightItem,
		})
	}
	ext.run(entries)
	return ext.graph, ext.anchors
}

func (g *dataflowGraph) MarshalJSONBytes() []byte {
	if g == nil {
		return []byte(`{"mode":"view","stats":{},"nodes":[],"edges":[]}`)
	}
	if g.Nodes == nil {
		g.Nodes = []*dfNode{}
	}
	if g.Edges == nil {
		g.Edges = []*dfEdge{}
	}
	b, err := json.Marshal(g)
	if err != nil || len(b) == 0 {
		return []byte(`{"mode":"view","stats":{},"nodes":[],"edges":[]}`)
	}
	return b
}

func (x *dfExtractor) nextNodeID(kind string) string {
	x.nodeSeq++
	return fmt.Sprintf("n-%s-%d", kind, x.nodeSeq)
}

func (x *dfExtractor) nextSubID(kind string) string {
	x.subSeq++
	return fmt.Sprintf("sn-%s-%d", kind, x.subSeq)
}

func (x *dfExtractor) nextEdgeID() string {
	x.edgeSeq++
	return fmt.Sprintf("e-%d", x.edgeSeq)
}

func (x *dfExtractor) registerNode(n *dfNode) {
	x.graph.Nodes = append(x.graph.Nodes, n)
	if n.Name != "" && !n.External {
		if x.byKindName[n.Kind] == nil {
			x.byKindName[n.Kind] = make(map[string][]*dfNode)
		}
		x.byKindName[n.Kind][n.Name] = append(x.byKindName[n.Kind][n.Name], n)
	}
}

func (x *dfExtractor) addEdge(e *dfEdge) {
	if e == nil || e.FromNode == "" || e.ToNode == "" {
		return
	}
	key := e.Kind + "|" + e.FromNode + "|" + e.FromSub + "|" + e.ToNode + "|" + e.ToSub + "|" + e.Label + "|" + e.Diff
	if x.seenEdges[key] {
		return
	}
	x.seenEdges[key] = true
	if e.ID == "" {
		e.ID = x.nextEdgeID()
	}
	if e.Diff == "" {
		e.Diff = "unchanged"
	}
	x.graph.Edges = append(x.graph.Edges, e)
}

// anchorFor returns (and lazily mints) the unique DOM id for e.
func (x *dfExtractor) anchorFor(e dfEntry, kind string) string {
	// 1. Reuse existing symbol anchor if present.
	if x.viewSyms != nil {
		if blk := e.authBlock(); blk != nil {
			if id := x.viewSyms.blockAnchor[blk]; id != "" {
				return id
			}
		}
		if attr := e.authAttr(); attr != nil {
			if id := x.viewSyms.attrAnchor[attr]; id != "" {
				return id
			}
		}
	}
	if x.diffSyms != nil {
		if e.diff != nil {
			if d := x.diffSyms.itemDef[e.diff]; d != nil && d.anchor != "" {
				return d.anchor
			}
		}
		if blk := e.authBlock(); blk != nil {
			if d := x.diffSyms.blockDef[blk]; d != nil && d.anchor != "" {
				return d.anchor
			}
		}
		if attr := e.authAttr(); attr != nil {
			if d := x.diffSyms.attrDef[attr]; d != nil && d.anchor != "" {
				return d.anchor
			}
		}
	}

	// 2. Check already-minted dfAnchors.
	if e.diff != nil {
		if id := x.anchors.itemAnchor[e.diff]; id != "" {
			return id
		}
		id := x.anchors.mint(kind)
		x.anchors.itemAnchor[e.diff] = id
		if blk := e.authBlock(); blk != nil && x.anchors.blockAnchor[blk] == "" {
			x.anchors.blockAnchor[blk] = id
		} else if attr := e.authAttr(); attr != nil && x.anchors.attrAnchor[attr] == "" {
			x.anchors.attrAnchor[attr] = id
		}
		return id
	}
	if blk := e.authBlock(); blk != nil {
		if id := x.anchors.blockAnchor[blk]; id != "" {
			return id
		}
		id := x.anchors.mint(kind)
		x.anchors.blockAnchor[blk] = id
		return id
	}
	if attr := e.authAttr(); attr != nil {
		if id := x.anchors.attrAnchor[attr]; id != "" {
			return id
		}
		id := x.anchors.mint(kind)
		x.anchors.attrAnchor[attr] = id
		return id
	}
	return ""
}

func (x *dfExtractor) anchorForObjectEntry(ent *syntax.ObjectEntry, ed *elldiff.ObjectEntryDiff, kind string) string {
	if ed != nil {
		if id := x.anchors.objEntryDiffAnchor[ed]; id != "" {
			return id
		}
		id := x.anchors.mint(kind)
		x.anchors.objEntryDiffAnchor[ed] = id
		return id
	}
	if ent != nil {
		if id := x.anchors.entryAnchor[ent]; id != "" {
			return id
		}
		id := x.anchors.mint(kind)
		x.anchors.entryAnchor[ent] = id
		return id
	}
	return ""
}

func (x *dfExtractor) lookupNode(kind, name string, refChange elldiff.ChangeKind) *dfNode {
	if name == "" {
		return nil
	}
	cands := x.byKindName[kind][name]
	if len(cands) == 0 {
		return nil
	}
	switch refChange {
	case elldiff.Removed:
		for _, n := range cands {
			if n.Diff != "added" {
				return n
			}
		}
		return nil
	case elldiff.Added:
		for _, n := range cands {
			if n.Diff != "removed" {
				return n
			}
		}
		return nil
	default:
		for _, n := range cands {
			if n.Diff == "unchanged" || n.Diff == "modified" {
				return n
			}
		}
		for _, n := range cands {
			if n.Diff == "added" {
				return n
			}
		}
		return cands[0]
	}
}

func (x *dfExtractor) getOrCreateExternal(kind, name, refAnchor string, refChange elldiff.ChangeKind) *dfNode {
	key := kind + ":" + name
	if existing, ok := x.extNodes[key]; ok {
		if refAnchor != "" && !containsString(existing.RefAnchors, refAnchor) {
			existing.RefAnchors = append(existing.RefAnchors, refAnchor)
		}
		// If referenced from both sides (or changed), reconcile diff status.
		if existing.Diff != refChange.String() {
			if (existing.Diff == "removed" && refChange == elldiff.Added) ||
				(existing.Diff == "added" && refChange == elldiff.Removed) {
				existing.Diff = "unchanged"
			} else if refChange == elldiff.Unchanged || refChange == elldiff.Modified {
				existing.Diff = "unchanged"
			}
		}
		return existing
	}
	sub := "external " + strings.ReplaceAll(kind, "_", " ")
	n := &dfNode{
		ID:        x.nextNodeID("ext"),
		Kind:      "external",
		Name:      name,
		Subtitle:  sub,
		Diff:      refChange.String(),
		External:  true,
		ProtoType: tier1TopBlockTypes[kind],
		Badges:    []string{"external"},
		Info:      fmt.Sprintf("External / dynamic %s %q (not defined in this file)", kind, name),
	}
	if refAnchor != "" {
		n.RefAnchors = []string{refAnchor}
	}
	x.extNodes[key] = n
	x.graph.Nodes = append(x.graph.Nodes, n)
	return n
}

func (x *dfExtractor) getOrCreateDrop(refAnchor string, refChange elldiff.ChangeKind) *dfNode {
	if x.dropNode == nil {
		x.dropNode = &dfNode{
			ID:       x.nextNodeID("drop"),
			Kind:     "drop",
			Name:     "⊘ drop / deny",
			Subtitle: "unmatched chain",
			Diff:     refChange.String(),
			External: true,
			Info:     "No matching filter chain — connection is closed/denied",
		}
		x.graph.Nodes = append(x.graph.Nodes, x.dropNode)
	}
	if refAnchor != "" && !containsString(x.dropNode.RefAnchors, refAnchor) {
		x.dropNode.RefAnchors = append(x.dropNode.RefAnchors, refAnchor)
	}
	return x.dropNode
}

func (x *dfExtractor) resolveTargetNode(kind, name, refAnchor string, refChange elldiff.ChangeKind) *dfNode {
	if n := x.lookupNode(kind, name, refChange); n != nil {
		return n
	}
	return x.getOrCreateExternal(kind, name, refAnchor, refChange)
}

func (x *dfExtractor) letsFor(ch elldiff.ChangeKind) map[string]*syntax.LetDecl {
	if ch == elldiff.Removed {
		return x.leftLets
	}
	return x.rightLets
}

func (x *dfExtractor) aliasesFor(ch elldiff.ChangeKind) map[string]string {
	if ch == elldiff.Removed {
		return x.leftAliases
	}
	return x.rightAliases
}

func (x *dfExtractor) indirectLetHint(blk *syntax.Block) string {
	if x.mode != "diff" || blk == nil || blk.BodyRef.IsZero() {
		return ""
	}
	vn := syntax.VarName(blk.BodyRef)
	if ch, ok := x.changedLets[vn]; ok && ch != elldiff.Unchanged {
		return "$" + vn
	}
	return ""
}

// =============================================================================
// Main Two-Pass Pipeline
// =============================================================================

func (x *dfExtractor) run(topItems []dfEntry) {
	// Pass 1: collect %let declarations and top-level resources.
	for _, it := range topItems {
		if ld, ok := it.left.(*syntax.LetDecl); ok {
			if name := ld.VarName(); name != "" {
				x.leftLets[name] = ld
			}
		}
		if ld, ok := it.right.(*syntax.LetDecl); ok {
			if name := ld.VarName(); name != "" {
				x.rightLets[name] = ld
			}
		}
		if it.diff != nil && it.diff.Kind == elldiff.ItemLetDecl && it.diff.VarName != "" && it.change != elldiff.Unchanged {
			x.changedLets[it.diff.VarName] = it.change
		}
		x.indexTopEntry(it)
	}

	// Pass 2: expand each top-level resource into sub-nodes and edges.
	for _, item := range x.listeners {
		x.populateListener(item.entry, item.node)
	}
	for _, item := range x.routeConfigs {
		x.populateRouteConfig(item.entry, item.node)
	}
	for _, item := range x.clusters {
		x.populateCluster(item.entry, item.node)
	}
	for _, item := range x.endpoints {
		x.populateStandaloneEndpoints(item.entry, item.node)
	}
	for _, item := range x.secrets {
		x.populateSecret(item.entry, item.node)
	}
	for _, bs := range x.bootstraps {
		x.populateBootstrap(bs)
	}

	// Pass 3: compute CalloutOnly flags and aggregate stats.
	x.finalize()
}

func (x *dfExtractor) indexTopEntry(it dfEntry) {
	blk := it.authBlock()
	if blk == nil || blk.Type.Kind == syntax.TokenDirective {
		return
	}
	switch blk.Type.Raw {
	case "bootstrap":
		x.bootstraps = append(x.bootstraps, it)
		// Also index any inline listeners/clusters/secrets placed directly inside bootstrap {}.
		for _, ch := range it.children() {
			switch ch.blockType() {
			case "listener", "cluster", "secret":
				x.indexTopEntry(ch)
			case "admin":
				if addr := x.extractBlockAddressSummary(ch, ch.change); addr != "" {
					x.adminAddr = addr
					cp := ch
					x.adminEntry = &cp
				}
			}
		}
	case "listener":
		name := it.firstLabel()
		if name == "" {
			name = fmt.Sprintf("listener_%d", len(x.listeners)+1)
		}
		n := &dfNode{
			ID:        x.nextNodeID("lis"),
			Kind:      "listener",
			Name:      name,
			Anchor:    x.anchorFor(it, "lis"),
			Diff:      it.change.String(),
			ProtoType: "envoy.config.listener.v3.Listener",
		}
		x.registerNode(n)
		x.listeners = append(x.listeners, dfIndexedTop{entry: it, node: n})

	case "route_config":
		name := it.firstLabel()
		if name == "" {
			name = fmt.Sprintf("route_config_%d", len(x.routeConfigs)+1)
		}
		n := &dfNode{
			ID:        x.nextNodeID("rc"),
			Kind:      "route_config",
			Name:      name,
			Subtitle:  "RDS",
			Anchor:    x.anchorFor(it, "rc"),
			Diff:      it.change.String(),
			ProtoType: "envoy.config.route.v3.RouteConfiguration",
			Badges:    []string{"RDS"},
		}
		x.registerNode(n)
		x.routeConfigs = append(x.routeConfigs, dfIndexedTop{entry: it, node: n})

	case "cluster":
		name := it.firstLabel()
		if name == "" {
			name = fmt.Sprintf("cluster_%d", len(x.clusters)+1)
		}
		n := &dfNode{
			ID:        x.nextNodeID("clus"),
			Kind:      "cluster",
			Name:      name,
			Anchor:    x.anchorFor(it, "clus"),
			Diff:      it.change.String(),
			ProtoType: "envoy.config.cluster.v3.Cluster",
		}
		x.registerNode(n)
		x.clusters = append(x.clusters, dfIndexedTop{entry: it, node: n})

	case "endpoints":
		name := it.firstLabel()
		if name == "" {
			name = fmt.Sprintf("endpoints_%d", len(x.endpoints)+1)
		}
		n := &dfNode{
			ID:        x.nextNodeID("eds"),
			Kind:      "endpoints",
			Name:      name,
			Subtitle:  "EDS",
			Anchor:    x.anchorFor(it, "eds"),
			Diff:      it.change.String(),
			ProtoType: "envoy.config.endpoint.v3.ClusterLoadAssignment",
			Badges:    []string{"EDS"},
		}
		x.registerNode(n)
		x.endpoints = append(x.endpoints, dfIndexedTop{entry: it, node: n})

	case "secret":
		name := it.firstLabel()
		if name == "" {
			name = fmt.Sprintf("secret_%d", len(x.secrets)+1)
		}
		n := &dfNode{
			ID:        x.nextNodeID("sec"),
			Kind:      "secret",
			Name:      name,
			Subtitle:  "SDS",
			Anchor:    x.anchorFor(it, "sec"),
			Diff:      it.change.String(),
			ProtoType: "envoy.extensions.transport_sockets.tls.v3.Secret",
		}
		x.registerNode(n)
		x.secrets = append(x.secrets, dfIndexedTop{entry: it, node: n})
	}
}

// =============================================================================
// Listener & FilterChain Extraction
// =============================================================================

type dfMatcherRule struct {
	matchKey    string
	chainTarget string
	anchor      string
	change      elldiff.ChangeKind
}

func (x *dfExtractor) populateListener(it dfEntry, n *dfNode) {
	var (
		addrStr      string
		extraAddrs   int
		isInternal   bool
		chainNodes   []*dfNode
		chainByName  = make(map[string][]*dfNode)
		chainMatch   = make(map[string]string) // chain node ID -> match summary
		chainAnchor  = make(map[string]string)
		matcherRules []dfMatcherRule
		matcherSubID string
		matcherInput string
	)

	children := it.children()
	fcIdx := 0

	for _, ch := range children {
		if ch.authAttr() != nil {
			key := ch.attrKey()
			if key == "address" {
				addrStr = x.formatAttrTransition(ch, func(a *syntax.Attribute, c elldiff.ChangeKind) string {
					return x.exprSummary(a.Value, c)
				})
			}
			continue
		}
		bt := ch.blockType()
		switch bt {
		case "address":
			addrStr = x.extractAddressTransition(ch)
		case "additional_address":
			extraAddrs++
		case "internal_listener":
			isInternal = true
		case "listener_filter", "tls_inspector", "http_inspector", "proxy_protocol":
			lbl := ch.firstLabel()
			if lbl == "" {
				lbl = bt
			}
			short := shortenEnvoyFilterName(lbl)
			sn := &dfSubNode{
				ID:        x.nextSubID("lf"),
				Kind:      "listener_filter",
				Label:     short,
				Tag:       "L-filt",
				Anchor:    x.anchorFor(ch, "lf"),
				Diff:      ch.change.String(),
				ProtoType: protoTypeForListenerFilter(bt, lbl),
			}
			n.SubNodes = append(n.SubNodes, sn)
			x.scanAndEmitCallouts(ch, n.ID, sn.ID, short)

		case "access_log":
			x.scanAndEmitCallouts(ch, n.ID, "", "access_log")

		case "filter_chain_matcher":
			matcherAnchor := x.anchorFor(ch, "fcm")
			inKey, rules := x.extractFilterChainMatcher(ch)
			matcherInput = inKey
			lbl := "filter_chain_matcher"
			if inKey != "" {
				lbl = "matcher: " + inKey
			}
			sn := &dfSubNode{
				ID:     x.nextSubID("fcm"),
				Kind:   "matcher",
				Label:  lbl,
				Tag:    "match",
				Anchor: matcherAnchor,
				Diff:   ch.change.String(),
			}
			matcherSubID = sn.ID
			n.SubNodes = append(n.SubNodes, sn)
			for _, r := range rules {
				rSub := &dfSubNode{
					ID:     x.nextSubID("fcme"),
					Kind:   "matcher_entry",
					Group:  matcherSubID,
					Label:  fmt.Sprintf("%q → %s", r.matchKey, r.chainTarget),
					Tag:    "rule",
					Anchor: firstNonEmpty(r.anchor, matcherAnchor),
					Diff:   r.change.String(),
				}
				n.SubNodes = append(n.SubNodes, rSub)
				r.anchor = rSub.Anchor
				// Reuse r.matchKey + rSub.ID via rule tracking:
				matcherRules = append(matcherRules, dfMatcherRule{
					matchKey:    r.matchKey,
					chainTarget: r.chainTarget,
					anchor:      rSub.ID + "\x00" + rSub.Anchor,
					change:      r.change,
				})
			}

		case "filter_chain", "default_filter_chain":
			fcIdx++
			fcName := ch.firstLabel()
			isDefault := bt == "default_filter_chain"
			dispName := fcName
			if dispName == "" {
				if isDefault {
					dispName = "default_filter_chain"
				} else {
					dispName = fmt.Sprintf("filter_chain #%d", fcIdx)
				}
			}
			fcAnchor := x.anchorFor(ch, "fc")
			fcNode := &dfNode{
				ID:        x.nextNodeID("fc"),
				Kind:      "filter_chain",
				Name:      dispName,
				Anchor:    fcAnchor,
				Diff:      ch.change.String(),
				ProtoType: "envoy.config.listener.v3.FilterChain",
			}
			if isDefault {
				fcNode.Badges = append(fcNode.Badges, "default")
			}
			x.registerNode(fcNode)
			matchSummary := x.populateFilterChain(ch, fcNode)
			chainNodes = append(chainNodes, fcNode)
			if fcName != "" {
				chainByName[fcName] = append(chainByName[fcName], fcNode)
			}
			chainMatch[fcNode.ID] = matchSummary
			chainAnchor[fcNode.ID] = fcAnchor
		}
	}

	n.Internal = isInternal
	if isInternal {
		n.Subtitle = "internal_listener"
		n.Badges = append(n.Badges, "internal")
	} else if addrStr != "" {
		if extraAddrs > 0 {
			n.Subtitle = fmt.Sprintf("%s (+%d)", addrStr, extraAddrs)
		} else {
			n.Subtitle = addrStr
		}
	}
	if matcherInput != "" {
		n.Info = fmt.Sprintf("Listener %q (%s) · filter_chain_matcher on %s", n.Name, firstNonEmpty(n.Subtitle, "no address"), matcherInput)
	} else {
		n.Info = fmt.Sprintf("Listener %q · %s · %d filter chain(s)", n.Name, firstNonEmpty(n.Subtitle, "no address"), len(chainNodes))
	}

	// Emit dispatch edges from listener -> filter_chain(s).
	if len(matcherRules) > 0 {
		matchedChains := make(map[string]bool)
		for _, r := range matcherRules {
			parts := strings.SplitN(r.anchor, "\x00", 2)
			subID := parts[0]
			edgeAnchor := ""
			if len(parts) == 2 {
				edgeAnchor = parts[1]
			}
			cands := chainByName[r.chainTarget]
			var target *dfNode
			for _, c := range cands {
				if r.change == elldiff.Removed && c.Diff != "added" {
					target = c
					break
				}
				if r.change == elldiff.Added && c.Diff != "removed" {
					target = c
					break
				}
				if r.change != elldiff.Removed && r.change != elldiff.Added {
					target = c
					break
				}
			}
			if target == nil && len(cands) > 0 {
				target = cands[0]
			}
			if target != nil {
				matchedChains[target.ID] = true
				x.addEdge(&dfEdge{
					Kind:     "dispatch",
					FromNode: n.ID,
					FromSub:  subID,
					ToNode:   target.ID,
					Label:    fmt.Sprintf("%q", r.matchKey),
					Anchor:   edgeAnchor,
					Diff:     r.change.String(),
				})
			} else {
				drop := x.getOrCreateDrop(edgeAnchor, r.change)
				x.addEdge(&dfEdge{
					Kind:     "drop",
					FromNode: n.ID,
					FromSub:  subID,
					ToNode:   drop.ID,
					Label:    fmt.Sprintf("%q", r.matchKey),
					Anchor:   edgeAnchor,
					Diff:     r.change.String(),
				})
			}
		}
		// Connect any filter chains not targeted by matcher (e.g., default_filter_chain).
		for _, fc := range chainNodes {
			if matchedChains[fc.ID] {
				continue
			}
			lbl := chainMatch[fc.ID]
			if lbl == "" && containsString(fc.Badges, "default") {
				lbl = "default"
			}
			x.addEdge(&dfEdge{
				Kind:     "dispatch",
				FromNode: n.ID,
				ToNode:   fc.ID,
				Label:    lbl,
				Anchor:   chainAnchor[fc.ID],
				Diff:     fc.Diff,
			})
		}
	} else {
		for _, fc := range chainNodes {
			lbl := chainMatch[fc.ID]
			if lbl == "" && containsString(fc.Badges, "default") {
				lbl = "default"
			}
			x.addEdge(&dfEdge{
				Kind:     "dispatch",
				FromNode: n.ID,
				ToNode:   fc.ID,
				Label:    lbl,
				Anchor:   chainAnchor[fc.ID],
				Diff:     fc.Diff,
			})
		}
	}
}

func (x *dfExtractor) populateFilterChain(it dfEntry, fc *dfNode) string {
	var (
		matchSummary string
		hasTLS       bool
		protocols    []string
	)
	for _, ch := range it.children() {
		bt := ch.blockType()
		switch bt {
		case "match":
			matchSummary = x.extractFilterChainMatchSummary(ch)
			if matchSummary != "" {
				sn := &dfSubNode{
					ID:        x.nextSubID("fcm"),
					Kind:      "match",
					Label:     matchSummary,
					Tag:       "match",
					Anchor:    x.anchorFor(ch, "match"),
					Diff:      ch.change.String(),
					ProtoType: "envoy.config.listener.v3.FilterChainMatch",
				}
				fc.SubNodes = append(fc.SubNodes, sn)
			}

		case "tls", "transport_socket":
			hasTLS = true
			tlsAnchor := x.anchorFor(ch, "tls")
			tlsDetail, isMTLS := x.extractTLSSummary(ch, true)
			lbl := "tls"
			if bt == "transport_socket" && ch.firstLabel() != "" {
				lbl = shortenEnvoyFilterName(ch.firstLabel())
			}
			if tlsDetail != "" {
				lbl += " (" + tlsDetail + ")"
			}
			tag := "TLS"
			if isMTLS {
				tag = "mTLS"
				fc.Badges = appendUnique(fc.Badges, "mTLS")
			} else {
				fc.Badges = appendUnique(fc.Badges, "TLS")
			}
			sn := &dfSubNode{
				ID:             x.nextSubID("tls"),
				Kind:           "tls",
				Label:          lbl,
				Tag:            tag,
				Anchor:         tlsAnchor,
				Diff:           ch.change.String(),
				ProtoType:      "envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext",
				IndirectChange: x.indirectLetHint(ch.authBlock()),
			}
			fc.SubNodes = append(fc.SubNodes, sn)
			x.scanAndEmitSDS(ch, fc.ID, sn.ID)
			x.scanAndEmitCallouts(ch, fc.ID, sn.ID, "sds_mint")

		case "http_connection_manager":
			protocols = appendUnique(protocols, "HTTP")
			x.populateHCM(ch, fc)

		case "tcp_proxy":
			protocols = appendUnique(protocols, "TCP")
			x.populateTcpProxy(ch, fc)

		case "network_filter", "filter":
			lbl := ch.firstLabel()
			if lbl == "" {
				lbl = bt
			}
			short := shortenEnvoyFilterName(lbl)
			nfAnchor := x.anchorFor(ch, "nf")
			sn := &dfSubNode{
				ID:             x.nextSubID("nf"),
				Kind:           "network_filter",
				Label:          short,
				Tag:            "L4",
				Anchor:         nfAnchor,
				Diff:           ch.change.String(),
				ProtoType:      "envoy.config.listener.v3.Filter",
				IndirectChange: x.indirectLetHint(ch.authBlock()),
			}
			fc.SubNodes = append(fc.SubNodes, sn)
			x.scanAndEmitCallouts(ch, fc.ID, sn.ID, short)
		}
	}

	var subParts []string
	if matchSummary != "" {
		subParts = append(subParts, matchSummary)
	}
	if len(protocols) > 0 {
		subParts = append(subParts, strings.Join(protocols, "/"))
	}
	if hasTLS && !containsString(subParts, "TLS") {
		subParts = append(subParts, "TLS")
	}
	fc.Subtitle = strings.Join(subParts, " · ")
	fc.Info = fmt.Sprintf("FilterChain %q · %s", fc.Name, firstNonEmpty(fc.Subtitle, "L4/L7 chain"))
	return matchSummary
}

func (x *dfExtractor) populateHCM(it dfEntry, fc *dfNode) {
	hcmAnchor := x.anchorFor(it, "hcm")
	statPrefix := x.findStringAttrValue(it, "stat_prefix")
	lbl := "http_connection_manager"
	if statPrefix != "" {
		lbl = "HCM: " + statPrefix
	}
	var upgrades []string
	for _, ch := range it.children() {
		if ch.blockType() == "upgrade_config" {
			u := ch.firstLabel()
			if u == "" {
				u = x.findStringAttrValue(ch, "upgrade_type")
			}
			if u != "" {
				upgrades = appendUnique(upgrades, u)
			}
		}
	}
	hcmSub := &dfSubNode{
		ID:        x.nextSubID("hcm"),
		Kind:      "hcm",
		Label:     lbl,
		Detail:    strings.Join(upgrades, ", "),
		Tag:       "HCM",
		Anchor:    hcmAnchor,
		Diff:      it.change.String(),
		ProtoType: "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager",
	}
	if len(upgrades) > 0 {
		for _, u := range upgrades {
			fc.Badges = appendUnique(fc.Badges, u)
		}
	}
	fc.SubNodes = append(fc.SubNodes, hcmSub)

	var (
		lastFilterSubID string
		routeRefEdges   []func(fromSub string)
	)

	for _, ch := range it.children() {
		bt := ch.blockType()
		switch bt {
		case "http_filters":
			hfParentAnchor := ""
			hfIndirect := ""
			hfEntries := ch.children()
			if blk := ch.authBlock(); len(hfEntries) == 0 && blk != nil && !blk.BodyRef.IsZero() {
				hfParentAnchor = x.anchorFor(ch, "hf")
				hfIndirect = x.indirectLetHint(blk)
				for _, item := range x.resolveBlockItems(blk, ch.change) {
					hfEntries = append(hfEntries, dfEntry{change: ch.change, left: item, right: item})
				}
			}
			for _, hf := range hfEntries {
				hfBlk := hf.authBlock()
				if hfBlk == nil {
					continue
				}
				fName := hf.firstLabel()
				if fName == "" {
					fName = hfBlk.Type.Raw
				}
				short := shortenEnvoyFilterName(fName)
				detail := x.extractHTTPFilterDetail(hf, short)
				hfAnchor := hfParentAnchor
				if hfAnchor == "" {
					hfAnchor = x.anchorFor(hf, "hf")
				}
				hfSub := &dfSubNode{
					ID:             x.nextSubID("hf"),
					Kind:           "http_filter",
					Group:          hcmSub.ID,
					Label:          short,
					Detail:         detail,
					Tag:            "HTTP",
					Anchor:         hfAnchor,
					Diff:           hf.change.String(),
					ProtoType:      protoTypeForHTTPFilter(hfBlk, x.aliasesFor(hf.change)),
					IndirectChange: firstNonEmpty(hfIndirect, x.indirectLetHint(hfBlk)),
				}
				fc.SubNodes = append(fc.SubNodes, hfSub)
				lastFilterSubID = hfSub.ID
				x.scanAndEmitCalloutsWithAnchor(hf, fc.ID, hfSub.ID, short, hfAnchor)
			}

		case "route_config":
			rcName := ch.firstLabel()
			if rcName == "" {
				rcName = firstNonEmpty(statPrefix, fc.Name) + "_routes"
			}
			rcAnchor := x.anchorFor(ch, "rc")
			rcNode := &dfNode{
				ID:        x.nextNodeID("rc"),
				Kind:      "route_config",
				Name:      rcName,
				Subtitle:  "inline",
				Anchor:    rcAnchor,
				Diff:      ch.change.String(),
				ProtoType: "envoy.config.route.v3.RouteConfiguration",
			}
			x.graph.Nodes = append(x.graph.Nodes, rcNode)
			x.populateRouteConfig(ch, rcNode)
			chCopy := ch
			rcRef := rcNode
			routeRefEdges = append(routeRefEdges, func(fromSub string) {
				x.addEdge(&dfEdge{
					Kind:     "route_ref",
					FromNode: fc.ID,
					FromSub:  fromSub,
					ToNode:   rcRef.ID,
					Label:    "inline",
					Anchor:   rcAnchor,
					Diff:     chCopy.change.String(),
				})
			})

		case "rds":
			rdsAnchor := x.anchorFor(ch, "rds")
			rdsTargets := x.extractDiffStringAttrTargets(ch, "route_config_name", rdsAnchor)
			for _, t := range rdsTargets {
				tCopy := t
				routeRefEdges = append(routeRefEdges, func(fromSub string) {
					target := x.resolveTargetNode("route_config", tCopy.value, tCopy.anchor, tCopy.change)
					x.addEdge(&dfEdge{
						Kind:     "route_ref",
						FromNode: fc.ID,
						FromSub:  fromSub,
						ToNode:   target.ID,
						Label:    "RDS",
						Anchor:   tCopy.anchor,
						Diff:     tCopy.change.String(),
					})
				})
			}

		case "tracing":
			trAnchor := x.anchorFor(ch, "tr")
			trSub := &dfSubNode{
				ID:        x.nextSubID("tr"),
				Kind:      "tracing",
				Group:     hcmSub.ID,
				Label:     "tracing",
				Tag:       "trace",
				Anchor:    trAnchor,
				Diff:      ch.change.String(),
				ProtoType: "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.Tracing",
			}
			fc.SubNodes = append(fc.SubNodes, trSub)
			x.scanAndEmitCallouts(ch, fc.ID, trSub.ID, "tracing")

		case "access_log":
			x.scanAndEmitCallouts(ch, fc.ID, hcmSub.ID, "access_log")
		}
	}

	routeOrigin := lastFilterSubID
	if routeOrigin == "" {
		routeOrigin = hcmSub.ID
	}
	for _, emit := range routeRefEdges {
		emit(routeOrigin)
	}
}

func (x *dfExtractor) populateTcpProxy(it dfEntry, fc *dfNode) {
	tpAnchor := x.anchorFor(it, "tcp")
	statPrefix := x.findStringAttrValue(it, "stat_prefix")
	lbl := "tcp_proxy"
	if statPrefix != "" {
		lbl = "tcp_proxy: " + statPrefix
	}
	hasTunnel := false
	for _, ch := range it.children() {
		if ch.blockType() == "tunneling_config" {
			hasTunnel = true
			fc.Badges = appendUnique(fc.Badges, "CONNECT tunnel")
		} else if ch.blockType() == "access_log" {
			x.scanAndEmitCallouts(ch, fc.ID, "", "access_log")
		}
	}
	tag := "TCP"
	if hasTunnel {
		tag = "tunnel"
	}
	tpSub := &dfSubNode{
		ID:        x.nextSubID("tcp"),
		Kind:      "tcp_proxy",
		Label:     lbl,
		Tag:       tag,
		Anchor:    tpAnchor,
		Diff:      it.change.String(),
		ProtoType: "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy",
	}
	fc.SubNodes = append(fc.SubNodes, tpSub)
	x.emitClusterTargetsFromBlock(it, fc.ID, tpSub.ID, tpAnchor)
}

// =============================================================================
// RouteConfig, VirtualHost & Route Extraction
// =============================================================================

func (x *dfExtractor) populateRouteConfig(it dfEntry, rc *dfNode) {
	var allDomains []string
	vhIdx := 0
	rcAnchorOverride := ""
	children := it.children()
	if blk := it.authBlock(); len(children) == 0 && blk != nil && !blk.BodyRef.IsZero() {
		rcAnchorOverride = rc.Anchor
		for _, item := range x.resolveBlockItems(blk, it.change) {
			children = append(children, dfEntry{change: it.change, left: item, right: item})
		}
	}
	for _, ch := range children {
		if ch.blockType() != "virtual_host" {
			continue
		}
		vhIdx++
		vhName := ch.firstLabel()
		if vhName == "" {
			vhName = fmt.Sprintf("vhost_%d", vhIdx)
		}
		domains := x.findStringListAttr(ch, "domains")
		allDomains = append(allDomains, domains...)
		domSummary := summarizeList(domains, 2)
		vhAnchor := rcAnchorOverride
		if vhAnchor == "" {
			vhAnchor = x.anchorFor(ch, "vh")
		}
		vhSub := &dfSubNode{
			ID:             x.nextSubID("vh"),
			Kind:           "virtual_host",
			Label:          vhName,
			Detail:         domSummary,
			Tag:            "vhost",
			Anchor:         vhAnchor,
			Diff:           ch.change.String(),
			ProtoType:      "envoy.config.route.v3.VirtualHost",
			IndirectChange: x.indirectLetHint(ch.authBlock()),
		}
		rc.SubNodes = append(rc.SubNodes, vhSub)

		rtIdx := 0
		vhAnchorPass := rcAnchorOverride
		vhChildren := ch.children()
		if vblk := ch.authBlock(); len(vhChildren) == 0 && vblk != nil && !vblk.BodyRef.IsZero() {
			vhAnchorPass = vhAnchor
			for _, item := range x.resolveBlockItems(vblk, ch.change) {
				vhChildren = append(vhChildren, dfEntry{change: ch.change, left: item, right: item})
			}
		}
		for _, rch := range vhChildren {
			if rch.blockType() != "route" {
				continue
			}
			rtIdx++
			x.populateRoute(rch, rc, vhSub.ID, rtIdx, vhAnchorPass)
		}
	}

	if dom := summarizeList(uniqueStrings(allDomains), 2); dom != "" {
		if rc.Subtitle != "" {
			rc.Subtitle = rc.Subtitle + " · " + dom
		} else {
			rc.Subtitle = dom
		}
	}
	rc.Info = fmt.Sprintf("RouteConfiguration %q · %s", rc.Name, firstNonEmpty(rc.Subtitle, "routes"))
}

func (x *dfExtractor) populateRoute(it dfEntry, rc *dfNode, vhSubID string, idx int, anchorOverride string) {
	rtAnchor := anchorOverride
	if rtAnchor == "" {
		rtAnchor = x.anchorFor(it, "rt")
	}
	rtName := it.firstLabel()
	var (
		matchSummary string
		actionTag    string
		actionDetail string
		fwdEntry     *dfEntry
		retryHint    string
	)
	for _, ch := range it.children() {
		switch ch.blockType() {
		case "match":
			matchSummary = x.extractRouteMatchSummary(ch)
		case "forward":
			cp := ch
			fwdEntry = &cp
			timeout := x.formatChildAttrTransition(ch, "timeout")
			if timeout != "" {
				actionDetail = timeout
			}
			for _, fch := range ch.children() {
				if fch.blockType() == "retry_policy" {
					if h := x.indirectLetHint(fch.authBlock()); h != "" {
						retryHint = h
					}
				}
				if fch.authAttr() != nil && fch.attrKey() == "cluster_header" {
					if v := x.exprSummary(fch.authAttr().Value, fch.change); v != "" {
						actionTag = "hdr:" + v
					}
				}
			}
		case "direct_response":
			st := x.findScalarAttrValue(ch, "status")
			if st == "" {
				st = "200"
			}
			actionTag = st + " Direct"
		case "redirect":
			if x.findScalarAttrValue(ch, "https_redirect") == "true" {
				actionTag = "HTTPS Redir"
			} else if hr := x.findStringAttrValue(ch, "host_redirect"); hr != "" {
				actionTag = "→ " + hr
			} else {
				actionTag = "Redirect"
			}
		}
	}

	lbl := rtName
	detail := matchSummary
	if lbl == "" {
		lbl = firstNonEmpty(matchSummary, fmt.Sprintf("route #%d", idx))
		detail = actionDetail
	} else if actionDetail != "" && detail != "" {
		detail = detail + " · " + actionDetail
	} else if detail == "" {
		detail = actionDetail
	}

	rtSub := &dfSubNode{
		ID:             x.nextSubID("rt"),
		Kind:           "route",
		Group:          vhSubID,
		Label:          lbl,
		Detail:         detail,
		Tag:            actionTag,
		Anchor:         rtAnchor,
		Diff:           it.change.String(),
		ProtoType:      "envoy.config.route.v3.Route",
		IndirectChange: retryHint,
	}
	rc.SubNodes = append(rc.SubNodes, rtSub)

	if fwdEntry != nil {
		wcCount := x.emitClusterTargetsFromBlock(*fwdEntry, rc.ID, rtSub.ID, rtAnchor)
		if wcCount > 1 && rtSub.Tag == "" {
			rtSub.Tag = "split"
		}
	}
}

// =============================================================================
// Cluster, Endpoints, Secret & Bootstrap Extraction
// =============================================================================

func (x *dfExtractor) populateCluster(it dfEntry, cl *dfNode) {
	discType := x.formatChildAttrTransition(it, "type")
	lbPolicy := x.formatChildAttrTransition(it, "lb_policy")
	timeout := x.formatChildAttrTransition(it, "connect_timeout")
	isDFP := false
	dnsCacheName := ""

	var (
		hasEDS     bool
		edsSvcName string
		edsAnchor  string
		edsChange  elldiff.ChangeKind
		epCount    int
	)

	for _, ch := range it.children() {
		bt := ch.blockType()
		switch bt {
		case "cluster_type":
			info := x.inspectClusterType(ch)
			if info.isDFP {
				isDFP = true
				dnsCacheName = info.dnsCache
				cl.Badges = appendUnique(cl.Badges, "DFP")
			}
		case "tls", "transport_socket":
			tlsAnchor := x.anchorFor(ch, "tls")
			if bt == "transport_socket" && strings.Contains(ch.firstLabel(), "internal_upstream") {
				cl.Badges = appendUnique(cl.Badges, "internal_upstream")
				sn := &dfSubNode{
					ID:        x.nextSubID("ts"),
					Kind:      "tls",
					Label:     "internal_upstream",
					Tag:       "sock",
					Anchor:    tlsAnchor,
					Diff:      ch.change.String(),
					ProtoType: "envoy.config.core.v3.TransportSocket",
				}
				cl.SubNodes = append(cl.SubNodes, sn)
			} else {
				tlsDetail, isMTLS := x.extractTLSSummary(ch, false)
				lbl := "upstream tls"
				if tlsDetail != "" {
					lbl += " (" + tlsDetail + ")"
				}
				tag := "TLS"
				if isMTLS {
					tag = "mTLS"
					cl.Badges = appendUnique(cl.Badges, "mTLS")
				} else {
					cl.Badges = appendUnique(cl.Badges, "TLS")
				}
				sn := &dfSubNode{
					ID:             x.nextSubID("tls"),
					Kind:           "tls",
					Label:          lbl,
					Tag:            tag,
					Anchor:         tlsAnchor,
					Diff:           ch.change.String(),
					ProtoType:      "envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext",
					IndirectChange: x.indirectLetHint(ch.authBlock()),
				}
				cl.SubNodes = append(cl.SubNodes, sn)
				x.scanAndEmitSDS(ch, cl.ID, sn.ID)
			}

		case "health_check":
			hcAnchor := x.anchorFor(ch, "hc")
			hcDetail := x.extractHealthCheckSummary(ch)
			cl.SubNodes = append(cl.SubNodes, &dfSubNode{
				ID:             x.nextSubID("hc"),
				Kind:           "health_check",
				Label:          firstNonEmpty(hcDetail, "health_check"),
				Tag:            "HC",
				Anchor:         hcAnchor,
				Diff:           ch.change.String(),
				ProtoType:      "envoy.config.core.v3.HealthCheck",
				IndirectChange: x.indirectLetHint(ch.authBlock()),
			})

		case "circuit_breakers":
			cbAnchor := x.anchorFor(ch, "cb")
			cl.SubNodes = append(cl.SubNodes, &dfSubNode{
				ID:             x.nextSubID("cb"),
				Kind:           "circuit_breakers",
				Label:          "circuit_breakers",
				Tag:            "CB",
				Anchor:         cbAnchor,
				Diff:           ch.change.String(),
				ProtoType:      "envoy.config.cluster.v3.CircuitBreakers",
				IndirectChange: x.indirectLetHint(ch.authBlock()),
			})

		case "outlier_detection":
			odAnchor := x.anchorFor(ch, "od")
			cl.SubNodes = append(cl.SubNodes, &dfSubNode{
				ID:             x.nextSubID("od"),
				Kind:           "outlier_detection",
				Label:          "outlier_detection",
				Tag:            "OD",
				Anchor:         odAnchor,
				Diff:           ch.change.String(),
				ProtoType:      "envoy.config.cluster.v3.OutlierDetection",
				IndirectChange: x.indirectLetHint(ch.authBlock()),
			})

		case "eds":
			hasEDS = true
			edsAnchor = x.anchorFor(ch, "eds")
			edsChange = ch.change
			edsSvcName = x.findStringAttrValue(ch, "service_name")
			lbl := "EDS"
			if edsSvcName != "" {
				lbl = "EDS: " + edsSvcName
			}
			cl.SubNodes = append(cl.SubNodes, &dfSubNode{
				ID:        x.nextSubID("eds"),
				Kind:      "eds",
				Label:     lbl,
				Tag:       "EDS",
				Anchor:    edsAnchor,
				Diff:      ch.change.String(),
				ProtoType: "envoy.config.cluster.v3.Cluster.EdsClusterConfig",
			})
			cl.Badges = appendUnique(cl.Badges, "EDS")

		case "endpoints":
			epCount += x.extractEndpointsInto(ch, cl)
		}
	}

	// Connect to standalone top-level `endpoints` resource if present.
	edsLookupName := firstNonEmpty(edsSvcName, cl.Name)
	if epNode := x.lookupNode("endpoints", edsLookupName, it.change); epNode != nil {
		x.addEdge(&dfEdge{
			Kind:     "eds",
			FromNode: cl.ID,
			ToNode:   epNode.ID,
			Label:    "EDS",
			Anchor:   firstNonEmpty(edsAnchor, cl.Anchor),
			Diff:     firstChange(edsChange, it.change).String(),
		})
	} else if hasEDS && edsSvcName != "" && edsSvcName != cl.Name {
		// External EDS service name distinct from cluster name.
		ext := x.getOrCreateExternal("endpoints", edsSvcName, edsAnchor, edsChange)
		x.addEdge(&dfEdge{
			Kind:     "eds",
			FromNode: cl.ID,
			ToNode:   ext.ID,
			Label:    "EDS",
			Anchor:   edsAnchor,
			Diff:     edsChange.String(),
		})
	}

	var subParts []string
	if isDFP {
		if dnsCacheName != "" {
			subParts = append(subParts, "DFP ("+dnsCacheName+")")
		} else {
			subParts = append(subParts, "DFP")
		}
	} else if discType != "" {
		subParts = append(subParts, discType)
	}
	if lbPolicy != "" {
		subParts = append(subParts, lbPolicy)
	}
	if timeout != "" {
		subParts = append(subParts, timeout)
	}
	cl.Subtitle = strings.Join(subParts, " · ")
	cl.Info = fmt.Sprintf("Cluster %q · %s · %d inline endpoint(s)", cl.Name, firstNonEmpty(cl.Subtitle, "upstream"), epCount)
}

func (x *dfExtractor) populateStandaloneEndpoints(it dfEntry, ep *dfNode) {
	n := x.extractEndpointsInto(it, ep)
	ep.Info = fmt.Sprintf("ClusterLoadAssignment %q · %d endpoint(s)", ep.Name, n)
}

func (x *dfExtractor) extractEndpointsInto(epContainer dfEntry, targetNode *dfNode) int {
	count := 0
	usageAnchor := ""
	indirectHint := ""
	localities := epContainer.children()
	if blk := epContainer.authBlock(); len(localities) == 0 && blk != nil && !blk.BodyRef.IsZero() {
		usageAnchor = x.anchorFor(epContainer, "ep")
		indirectHint = x.indirectLetHint(blk)
		if epContainer.change == elldiff.Modified {
			if lb := epContainer.leftBlock(); lb != nil {
				for _, item := range x.resolveBlockItems(lb, elldiff.Removed) {
					localities = append(localities, dfEntry{change: elldiff.Removed, left: item})
				}
			}
			if rb := epContainer.rightBlock(); rb != nil {
				for _, item := range x.resolveBlockItems(rb, elldiff.Added) {
					localities = append(localities, dfEntry{change: elldiff.Added, right: item})
				}
			}
		} else {
			for _, item := range x.resolveBlockItems(blk, epContainer.change) {
				localities = append(localities, dfEntry{change: epContainer.change, left: item, right: item})
			}
		}
	}

	for _, loc := range localities {
		if loc.blockType() != "locality" {
			continue
		}
		zone := firstNonEmpty(x.findStringAttrValue(loc, "zone"), x.findStringAttrValue(loc, "region"))
		locAnchor := usageAnchor
		locIndirect := indirectHint
		eps := loc.children()
		if lblk := loc.authBlock(); len(eps) == 0 && lblk != nil && !lblk.BodyRef.IsZero() {
			if locAnchor == "" {
				locAnchor = x.anchorFor(loc, "loc")
			}
			locIndirect = firstNonEmpty(locIndirect, x.indirectLetHint(lblk))
			for _, item := range x.resolveBlockItems(lblk, loc.change) {
				eps = append(eps, dfEntry{change: loc.change, left: item, right: item})
			}
		}
		for _, ep := range eps {
			if ep.blockType() != "endpoint" {
				continue
			}
			count++
			epAnchor := locAnchor
			if epAnchor == "" {
				epAnchor = x.anchorFor(ep, "ep")
			}
			epIndirect := firstNonEmpty(locIndirect, x.indirectLetHint(ep.authBlock()))
			internalTargets := x.extractInternalListenerRefs(ep, epAnchor)
			if len(internalTargets) > 0 {
				for _, itgt := range internalTargets {
					sn := &dfSubNode{
						ID:             x.nextSubID("ep"),
						Kind:           "endpoint",
						Label:          "→ " + itgt.value,
						Tag:            "internal",
						Anchor:         itgt.anchor,
						Diff:           itgt.change.String(),
						ProtoType:      "envoy.config.core.v3.EnvoyInternalAddress",
						IndirectChange: epIndirect,
					}
					targetNode.SubNodes = append(targetNode.SubNodes, sn)
					targetNode.Badges = appendUnique(targetNode.Badges, "internal")
					lisNode := x.resolveTargetNode("listener", itgt.value, itgt.anchor, itgt.change)
					x.addEdge(&dfEdge{
						Kind:     "internal_hop",
						FromNode: targetNode.ID,
						FromSub:  sn.ID,
						ToNode:   lisNode.ID,
						Label:    "internal",
						Anchor:   itgt.anchor,
						Diff:     itgt.change.String(),
					})
				}
				continue
			}

			addr := x.extractEndpointAddress(ep)
			weight := x.formatChildAttrTransition(ep, "weight")
			lbl := firstNonEmpty(addr, "endpoint")
			if weight != "" {
				lbl += " (w=" + weight + ")"
			}
			sn := &dfSubNode{
				ID:             x.nextSubID("ep"),
				Kind:           "endpoint",
				Label:          lbl,
				Detail:         zone,
				Tag:            "ep",
				Anchor:         epAnchor,
				Diff:           ep.change.String(),
				ProtoType:      "envoy.config.endpoint.v3.LbEndpoint",
				IndirectChange: epIndirect,
			}
			targetNode.SubNodes = append(targetNode.SubNodes, sn)

			// Check if this loopback endpoint targets bootstrap.admin!
			if x.adminAddr != "" && addr != "" && normalizeAddr(addr) == normalizeAddr(x.adminAddr) {
				x.ensureBootstrapNode()
				if x.adminNode != nil {
					x.addEdge(&dfEdge{
						Kind:     "traffic",
						FromNode: targetNode.ID,
						FromSub:  sn.ID,
						ToNode:   x.adminNode.ID,
						ToSub:    x.adminSubID,
						Label:    "admin",
						Anchor:   epAnchor,
						Diff:     ep.change.String(),
					})
				}
			}
		}
	}
	return count
}

func (x *dfExtractor) populateSecret(it dfEntry, sec *dfNode) {
	for _, ch := range it.children() {
		switch ch.blockType() {
		case "certificate", "tls_certificate":
			sec.Subtitle = "tls_certificate"
		case "validation", "validation_context":
			sec.Subtitle = "validation_context"
		case "session_ticket_keys":
			sec.Subtitle = "session_ticket_keys"
		case "generic_secret":
			sec.Subtitle = "generic_secret"
		}
		if ch.authAttr() != nil && ch.attrKey() == "generic_secret" {
			sec.Subtitle = "generic_secret"
		}
	}
	sec.Info = fmt.Sprintf("Secret %q (%s)", sec.Name, firstNonEmpty(sec.Subtitle, "SDS"))
}

func (x *dfExtractor) ensureBootstrapNode() {
	if x.adminNode != nil || len(x.bootstraps) == 0 {
		return
	}
	bs := x.bootstraps[0]
	n := &dfNode{
		ID:        x.nextNodeID("bs"),
		Kind:      "bootstrap",
		Name:      "bootstrap",
		Subtitle:  x.adminAddr,
		Anchor:    x.anchorFor(bs, "bs"),
		Diff:      bs.change.String(),
		ProtoType: "envoy.config.bootstrap.v3.Bootstrap",
		Info:      "Envoy Bootstrap (admin / control-plane)",
	}
	if x.adminEntry != nil {
		x.adminAnchor = x.anchorFor(*x.adminEntry, "admin")
		sn := &dfSubNode{
			ID:        x.nextSubID("admin"),
			Kind:      "admin",
			Label:     "admin (" + x.adminAddr + ")",
			Tag:       "admin",
			Anchor:    x.adminAnchor,
			Diff:      x.adminEntry.change.String(),
			ProtoType: "envoy.config.bootstrap.v3.Admin",
		}
		x.adminSubID = sn.ID
		n.SubNodes = append(n.SubNodes, sn)
	}
	x.adminNode = n
	x.registerNode(n)
}

func (x *dfExtractor) populateBootstrap(bs dfEntry) {
	// Emit callout edges for dynamic_resources / stats_sink if they reference clusters.
	for _, ch := range bs.children() {
		bt := ch.blockType()
		if bt == "dynamic_resources" || bt == "stats_sink" {
			refs := x.collectClusterRefsDiffAware(ch)
			if len(refs) == 0 {
				continue
			}
			x.ensureBootstrapNode()
			if x.adminNode == nil {
				continue
			}
			subAnchor := x.anchorFor(ch, "bs_"+bt)
			sn := &dfSubNode{
				ID:     x.nextSubID("bs"),
				Kind:   bt,
				Label:  bt,
				Tag:    "xDS",
				Anchor: subAnchor,
				Diff:   ch.change.String(),
			}
			x.adminNode.SubNodes = append(x.adminNode.SubNodes, sn)
			for _, ref := range refs {
				tgt := x.resolveTargetNode("cluster", ref.value, firstNonEmpty(ref.anchor, subAnchor), ref.change)
				x.addEdge(&dfEdge{
					Kind:     "callout",
					FromNode: x.adminNode.ID,
					FromSub:  sn.ID,
					ToNode:   tgt.ID,
					Label:    bt,
					Anchor:   firstNonEmpty(ref.anchor, subAnchor),
					Diff:     ref.change.String(),
				})
			}
		}
	}
}

func (x *dfExtractor) finalize() {
	// Mark CalloutOnly on clusters/externals whose incoming edges are exclusively "callout".
	inTotal := make(map[string]int)
	inCallout := make(map[string]int)
	for _, e := range x.graph.Edges {
		inTotal[e.ToNode]++
		if e.Kind == "callout" {
			inCallout[e.ToNode]++
		}
	}
	for _, n := range x.graph.Nodes {
		if (n.Kind == "cluster" || n.Kind == "external") && inTotal[n.ID] > 0 && inTotal[n.ID] == inCallout[n.ID] {
			n.CalloutOnly = true
		}
		switch n.Kind {
		case "listener":
			x.graph.Stats.Listeners++
		case "filter_chain":
			x.graph.Stats.Chains++
		case "route_config":
			for _, sn := range n.SubNodes {
				if sn.Kind == "route" {
					x.graph.Stats.Routes++
				}
			}
		case "cluster":
			x.graph.Stats.Clusters++
		case "secret":
			x.graph.Stats.Secrets++
		}
		switch n.Diff {
		case "added":
			x.graph.Stats.Added++
		case "removed":
			x.graph.Stats.Removed++
		case "modified":
			x.graph.Stats.Modified++
		}
	}
}

// =============================================================================
// Diff-Aware Target & Reference Extraction Helpers
// =============================================================================

type dfStringTarget struct {
	value  string
	weight string
	anchor string
	change elldiff.ChangeKind
}

func (x *dfExtractor) emitClusterTargetsFromBlock(it dfEntry, fromNode, fromSub, fallbackAnchor string) int {
	// Collect left-side targets and right-side targets separately when Modified,
	// so single->weighted, weighted->single, or cluster rename produces exact Red/Green/Purple edges.
	if it.change != elldiff.Modified {
		targets := x.extractDirectClusterTargetsFromCST(it.authBlock(), it.change, fallbackAnchor)
		totalW := sumNumericWeights(targets)
		for _, t := range targets {
			tgt := x.resolveTargetNode("cluster", t.value, t.anchor, it.change)
			lbl := formatWeightLabel(t.weight, totalW)
			x.addEdge(&dfEdge{
				Kind:     "traffic",
				FromNode: fromNode,
				FromSub:  fromSub,
				ToNode:   tgt.ID,
				Label:    lbl,
				Anchor:   t.anchor,
				Diff:     it.change.String(),
			})
		}
		return len(targets)
	}

	// Modified forward/tcp_proxy block: compare targets from A vs B while keeping diff-tree anchors!
	type targetEntry struct {
		name   string
		weight string
		anchor string
	}
	leftMap := make(map[string]targetEntry)
	rightMap := make(map[string]targetEntry)
	var order []string
	seen := make(map[string]bool)
	addOrd := func(name string) {
		if !seen[name] {
			seen[name] = true
			order = append(order, name)
		}
	}

	// Walk diff children when available so anchors attach to the exact rendered ItemDiff/CST node.
	var leftTargets, rightTargets []dfStringTarget
	for _, ch := range it.children() {
		if ch.authAttr() != nil && ch.attrKey() == "cluster" {
			anc := x.anchorFor(ch, "edge")
			for _, t := range x.extractDiffStringAttrFromEntry(ch, anc) {
				if t.change == elldiff.Removed {
					leftTargets = append(leftTargets, t)
				} else if t.change == elldiff.Added {
					rightTargets = append(rightTargets, t)
				} else {
					leftTargets = append(leftTargets, t)
					rightTargets = append(rightTargets, t)
				}
			}
		} else if ch.blockType() == "weighted_clusters" || ch.blockType() == "weighted_cluster" {
			for _, wc := range ch.children() {
				if wc.blockType() != "cluster" {
					continue
				}
				wcAnc := x.anchorFor(wc, "wc")
				if wc.change == elldiff.Removed {
					name := wc.firstLabel()
					if name != "" {
						w := x.findScalarAttrValueCST(wc.leftBlock(), "weight", elldiff.Removed)
						leftTargets = append(leftTargets, dfStringTarget{value: name, weight: w, anchor: wcAnc, change: elldiff.Removed})
					}
				} else if wc.change == elldiff.Added {
					name := wc.firstLabel()
					if name != "" {
						w := x.findScalarAttrValueCST(wc.rightBlock(), "weight", elldiff.Added)
						rightTargets = append(rightTargets, dfStringTarget{value: name, weight: w, anchor: wcAnc, change: elldiff.Added})
					}
				} else {
					lName := firstBlockLabel(wc.leftBlock())
					rName := firstBlockLabel(wc.rightBlock())
					if lName == "" {
						lName = rName
					}
					if rName == "" {
						rName = lName
					}
					lw := x.findScalarAttrValueCST(wc.leftBlock(), "weight", elldiff.Removed)
					rw := x.findScalarAttrValueCST(wc.rightBlock(), "weight", elldiff.Added)
					if lName != "" {
						leftTargets = append(leftTargets, dfStringTarget{value: lName, weight: lw, anchor: wcAnc, change: elldiff.Unchanged})
					}
					if rName != "" {
						rightTargets = append(rightTargets, dfStringTarget{value: rName, weight: rw, anchor: wcAnc, change: elldiff.Unchanged})
					}
				}
			}
		}
	}

	leftTotal := sumNumericWeights(leftTargets)
	rightTotal := sumNumericWeights(rightTargets)
	for _, t := range leftTargets {
		addOrd(t.value)
		leftMap[t.value] = targetEntry{name: t.value, weight: formatWeightLabel(t.weight, leftTotal), anchor: t.anchor}
	}
	for _, t := range rightTargets {
		addOrd(t.value)
		rightMap[t.value] = targetEntry{name: t.value, weight: formatWeightLabel(t.weight, rightTotal), anchor: t.anchor}
	}

	for _, name := range order {
		lt, inL := leftMap[name]
		rt, inR := rightMap[name]
		switch {
		case inL && !inR:
			anc := firstNonEmpty(lt.anchor, fallbackAnchor)
			tgt := x.resolveTargetNode("cluster", name, anc, elldiff.Removed)
			x.addEdge(&dfEdge{
				Kind:     "traffic",
				FromNode: fromNode,
				FromSub:  fromSub,
				ToNode:   tgt.ID,
				Label:    lt.weight,
				Anchor:   anc,
				Diff:     "removed",
			})
		case !inL && inR:
			anc := firstNonEmpty(rt.anchor, fallbackAnchor)
			tgt := x.resolveTargetNode("cluster", name, anc, elldiff.Added)
			x.addEdge(&dfEdge{
				Kind:     "traffic",
				FromNode: fromNode,
				FromSub:  fromSub,
				ToNode:   tgt.ID,
				Label:    rt.weight,
				Anchor:   anc,
				Diff:     "added",
			})
		default:
			anc := firstNonEmpty(rt.anchor, lt.anchor, fallbackAnchor)
			tgt := x.resolveTargetNode("cluster", name, anc, elldiff.Unchanged)
			edgeDiff := "unchanged"
			lbl := rt.weight
			if lt.weight != rt.weight {
				edgeDiff = "modified"
				if lt.weight != "" && rt.weight != "" {
					lbl = lt.weight + "→" + rt.weight
				} else {
					lbl = firstNonEmpty(rt.weight, lt.weight)
				}
			}
			x.addEdge(&dfEdge{
				Kind:     "traffic",
				FromNode: fromNode,
				FromSub:  fromSub,
				ToNode:   tgt.ID,
				Label:    lbl,
				Anchor:   anc,
				Diff:     edgeDiff,
			})
		}
	}
	return len(order)
}

func (x *dfExtractor) extractDirectClusterTargetsFromCST(blk *syntax.Block, ch elldiff.ChangeKind, fallbackAnchor string) []dfStringTarget {
	if blk == nil {
		return nil
	}
	var out []dfStringTarget
	items := x.resolveBlockItems(blk, ch)
	for _, it := range items {
		switch node := it.(type) {
		case *syntax.Attribute:
			if node.KeyName() == "cluster" {
				if val := x.evalStringExpr(node.Value, ch); val != "" {
					anc := fallbackAnchor
					if isOwnedByBlock(blk, node) {
						anc = x.anchorFor(dfEntry{change: ch, left: node, right: node}, "edge")
					}
					out = append(out, dfStringTarget{value: val, anchor: anc, change: ch})
				}
			}
		case *syntax.Block:
			if node.Type.Raw == "weighted_clusters" || node.Type.Raw == "weighted_cluster" {
				wcItems := x.resolveBlockItems(node, ch)
				for _, wch := range wcItems {
					wblk, ok := wch.(*syntax.Block)
					if !ok || wblk.Type.Raw != "cluster" {
						continue
					}
					name := firstBlockLabel(wblk)
					if name == "" {
						continue
					}
					w := x.findScalarAttrValueCST(wblk, "weight", ch)
					anc := fallbackAnchor
					if isOwnedByBlock(node, wblk) && isOwnedByBlock(blk, node) {
						anc = x.anchorFor(dfEntry{change: ch, left: wblk, right: wblk}, "wc")
					}
					out = append(out, dfStringTarget{value: name, weight: w, anchor: anc, change: ch})
				}
			}
		}
	}
	return out
}

func isOwnedByBlock(parent *syntax.Block, child syntax.Item) bool {
	if parent == nil || child == nil {
		return false
	}
	for _, it := range parent.Items {
		if it == child {
			return true
		}
	}
	return false
}

func (x *dfExtractor) extractDiffStringAttrTargets(parent dfEntry, key, fallbackAnchor string) []dfStringTarget {
	var out []dfStringTarget
	for _, ch := range parent.children() {
		if ch.authAttr() != nil && ch.attrKey() == key {
			anc := x.anchorFor(ch, "ref")
			out = append(out, x.extractDiffStringAttrFromEntry(ch, anc)...)
		}
	}
	if len(out) == 0 && parent.authBlock() != nil && !parent.authBlock().BodyRef.IsZero() {
		// Handle %let body ref on parent (e.g. rds $rds_cfg).
		if parent.change == elldiff.Modified {
			if lv := x.findStringAttrValueCST(parent.leftBlock(), key, elldiff.Removed); lv != "" {
				rv := x.findStringAttrValueCST(parent.rightBlock(), key, elldiff.Added)
				if lv == rv {
					out = append(out, dfStringTarget{value: rv, anchor: fallbackAnchor, change: elldiff.Unchanged})
				} else {
					out = append(out, dfStringTarget{value: lv, anchor: fallbackAnchor, change: elldiff.Removed})
					if rv != "" {
						out = append(out, dfStringTarget{value: rv, anchor: fallbackAnchor, change: elldiff.Added})
					}
				}
			}
		} else if v := x.findStringAttrValueCST(parent.authBlock(), key, parent.change); v != "" {
			out = append(out, dfStringTarget{value: v, anchor: fallbackAnchor, change: parent.change})
		}
	}
	return out
}

func (x *dfExtractor) extractDiffStringAttrFromEntry(attrEntry dfEntry, anc string) []dfStringTarget {
	switch attrEntry.change {
	case elldiff.Removed:
		if la, ok := attrEntry.left.(*syntax.Attribute); ok {
			if v := x.evalStringExpr(la.Value, elldiff.Removed); v != "" {
				return []dfStringTarget{{value: v, anchor: anc, change: elldiff.Removed}}
			}
		}
	case elldiff.Added:
		if ra, ok := attrEntry.right.(*syntax.Attribute); ok {
			if v := x.evalStringExpr(ra.Value, elldiff.Added); v != "" {
				return []dfStringTarget{{value: v, anchor: anc, change: elldiff.Added}}
			}
		}
	case elldiff.Modified:
		var lv, rv string
		if la, ok := attrEntry.left.(*syntax.Attribute); ok {
			lv = x.evalStringExpr(la.Value, elldiff.Removed)
		}
		if ra, ok := attrEntry.right.(*syntax.Attribute); ok {
			rv = x.evalStringExpr(ra.Value, elldiff.Added)
		}
		if lv == rv {
			if rv != "" {
				return []dfStringTarget{{value: rv, anchor: anc, change: elldiff.Unchanged}}
			}
			return nil
		}
		var out []dfStringTarget
		if lv != "" {
			out = append(out, dfStringTarget{value: lv, anchor: anc, change: elldiff.Removed})
		}
		if rv != "" {
			out = append(out, dfStringTarget{value: rv, anchor: anc, change: elldiff.Added})
		}
		return out
	default:
		if a := attrEntry.authAttr(); a != nil {
			if v := x.evalStringExpr(a.Value, elldiff.Unchanged); v != "" {
				return []dfStringTarget{{value: v, anchor: anc, change: elldiff.Unchanged}}
			}
		}
	}
	return nil
}

func (x *dfExtractor) extractInternalListenerRefs(ep dfEntry, epAnchor string) []dfStringTarget {
	if ep.change != elldiff.Modified {
		vals := x.scanLeafStringRefsInBlock(ep.authBlock(), ep.change, "server_listener_name")
		out := make([]dfStringTarget, 0, len(vals))
		for _, v := range vals {
			out = append(out, dfStringTarget{value: v, anchor: epAnchor, change: ep.change})
		}
		return out
	}
	leftVals := x.scanLeafStringRefsInBlock(ep.leftBlock(), elldiff.Removed, "server_listener_name")
	rightVals := x.scanLeafStringRefsInBlock(ep.rightBlock(), elldiff.Added, "server_listener_name")
	return diffStringSets(leftVals, rightVals, epAnchor)
}

func (x *dfExtractor) scanAndEmitCallouts(it dfEntry, fromNode, fromSub, label string) {
	x.scanAndEmitCalloutsWithAnchor(it, fromNode, fromSub, label, "")
}

func (x *dfExtractor) scanAndEmitCalloutsWithAnchor(it dfEntry, fromNode, fromSub, label, overrideAnchor string) {
	refs := x.collectClusterRefsDiffAware(it)
	fallbackAnchor := overrideAnchor
	if fallbackAnchor == "" {
		fallbackAnchor = x.anchorFor(it, "call")
	}
	for _, ref := range refs {
		anc := firstNonEmpty(ref.anchor, fallbackAnchor)
		tgt := x.resolveTargetNode("cluster", ref.value, anc, ref.change)
		x.addEdge(&dfEdge{
			Kind:     "callout",
			FromNode: fromNode,
			FromSub:  fromSub,
			ToNode:   tgt.ID,
			Label:    label,
			Anchor:   anc,
			Diff:     ref.change.String(),
		})
	}
}

func (x *dfExtractor) scanAndEmitSDS(it dfEntry, fromNode, fromSub string) {
	fallbackAnchor := x.anchorFor(it, "sds")
	var targets []dfStringTarget
	if it.change != elldiff.Modified {
		vals := x.scanSDSCallsInBlock(it.authBlock(), it.change)
		for _, v := range vals {
			targets = append(targets, dfStringTarget{value: v, anchor: fallbackAnchor, change: it.change})
		}
	} else {
		lVals := x.scanSDSCallsInBlock(it.leftBlock(), elldiff.Removed)
		rVals := x.scanSDSCallsInBlock(it.rightBlock(), elldiff.Added)
		targets = diffStringSets(lVals, rVals, fallbackAnchor)
	}
	for _, t := range targets {
		tgt := x.resolveTargetNode("secret", t.value, t.anchor, t.change)
		x.addEdge(&dfEdge{
			Kind:     "sds",
			FromNode: fromNode,
			FromSub:  fromSub,
			ToNode:   tgt.ID,
			Label:    "SDS",
			Anchor:   t.anchor,
			Diff:     t.change.String(),
		})
	}
}

func (x *dfExtractor) collectClusterRefsDiffAware(it dfEntry) []dfStringTarget {
	if it.change != elldiff.Modified {
		vals := x.scanLeafStringRefsInBlock(it.authBlock(), it.change, "cluster", "cluster_name")
		out := make([]dfStringTarget, 0, len(vals))
		for _, v := range vals {
			out = append(out, dfStringTarget{value: v, change: it.change})
		}
		return out
	}
	lVals := x.scanLeafStringRefsInBlock(it.leftBlock(), elldiff.Removed, "cluster", "cluster_name")
	rVals := x.scanLeafStringRefsInBlock(it.rightBlock(), elldiff.Added, "cluster", "cluster_name")
	return diffStringSets(lVals, rVals, "")
}

func diffStringSets(left, right []string, anchor string) []dfStringTarget {
	lSet := make(map[string]bool, len(left))
	rSet := make(map[string]bool, len(right))
	var order []string
	seen := make(map[string]bool)
	for _, s := range left {
		lSet[s] = true
		if !seen[s] {
			seen[s] = true
			order = append(order, s)
		}
	}
	for _, s := range right {
		rSet[s] = true
		if !seen[s] {
			seen[s] = true
			order = append(order, s)
		}
	}
	out := make([]dfStringTarget, 0, len(order))
	for _, s := range order {
		switch {
		case lSet[s] && rSet[s]:
			out = append(out, dfStringTarget{value: s, anchor: anchor, change: elldiff.Unchanged})
		case lSet[s]:
			out = append(out, dfStringTarget{value: s, anchor: anchor, change: elldiff.Removed})
		default:
			out = append(out, dfStringTarget{value: s, anchor: anchor, change: elldiff.Added})
		}
	}
	return out
}

// =============================================================================
// filter_chain_matcher Extraction
// =============================================================================

func (x *dfExtractor) extractFilterChainMatcher(fcm dfEntry) (string, []dfMatcherRule) {
	inputKey := x.findMatcherInputKey(fcm.authBlock(), fcm.change)
	if fcm.change != elldiff.Modified {
		rules := x.extractMatcherRulesFromBlock(fcm.authBlock(), fcm.change, true)
		return inputKey, rules
	}
	// Diff mode on Modified filter_chain_matcher: compare rules by matchKey anchored to fcmAnchor.
	lRules := x.extractMatcherRulesFromBlock(fcm.leftBlock(), elldiff.Removed, false)
	rRules := x.extractMatcherRulesFromBlock(fcm.rightBlock(), elldiff.Added, false)
	lByKey := make(map[string]dfMatcherRule, len(lRules))
	rByKey := make(map[string]dfMatcherRule, len(rRules))
	var keys []string
	seen := make(map[string]bool)
	for _, r := range lRules {
		lByKey[r.matchKey] = r
		if !seen[r.matchKey] {
			seen[r.matchKey] = true
			keys = append(keys, r.matchKey)
		}
	}
	for _, r := range rRules {
		rByKey[r.matchKey] = r
		if !seen[r.matchKey] {
			seen[r.matchKey] = true
			keys = append(keys, r.matchKey)
		}
	}
	// Re-anchor against diff entries when possible by falling back to fcm anchor on diff-walked objects.
	fcmAnchor := x.anchorFor(fcm, "fcm")
	var out []dfMatcherRule
	for _, k := range keys {
		lr, inL := lByKey[k]
		rr, inR := rByKey[k]
		switch {
		case inL && !inR:
			out = append(out, dfMatcherRule{matchKey: k, chainTarget: lr.chainTarget, anchor: fcmAnchor, change: elldiff.Removed})
		case !inL && inR:
			out = append(out, dfMatcherRule{matchKey: k, chainTarget: rr.chainTarget, anchor: fcmAnchor, change: elldiff.Added})
		case lr.chainTarget == rr.chainTarget:
			out = append(out, dfMatcherRule{matchKey: k, chainTarget: rr.chainTarget, anchor: fcmAnchor, change: elldiff.Unchanged})
		default:
			out = append(out, dfMatcherRule{matchKey: k, chainTarget: lr.chainTarget, anchor: fcmAnchor, change: elldiff.Removed})
			out = append(out, dfMatcherRule{matchKey: k, chainTarget: rr.chainTarget, anchor: fcmAnchor, change: elldiff.Added})
		}
	}
	return inputKey, out
}

func (x *dfExtractor) findMatcherInputKey(blk *syntax.Block, ch elldiff.ChangeKind) string {
	if blk == nil {
		return ""
	}
	var found string
	var walkExpr func(syntax.Expr, map[string]bool)
	var walkItems func([]syntax.Item, map[string]bool)
	walkItems = func(items []syntax.Item, visited map[string]bool) {
		for _, it := range items {
			if found != "" {
				return
			}
			switch n := it.(type) {
			case *syntax.Attribute:
				if leafKey(n.KeyName()) == "key" {
					if v := x.evalStringExpr(n.Value, ch); v != "" {
						found = v
						return
					}
				}
				walkExpr(n.Value, visited)
			case *syntax.Block:
				walkItems(x.resolveBlockItemsVisited(n, ch, visited), visited)
			}
		}
	}
	walkExpr = func(expr syntax.Expr, visited map[string]bool) {
		if expr == nil || found != "" {
			return
		}
		switch e := expr.(type) {
		case *syntax.ObjectExpr:
			for i := range e.Entries {
				ent := &e.Entries[i]
				if leafKey(ent.KeyName()) == "key" {
					if v := x.evalStringExpr(ent.Value, ch); v != "" {
						found = v
						return
					}
				}
				walkExpr(ent.Value, visited)
			}
		case *syntax.InlineBlockExpr:
			walkItems(x.resolveInlineItemsVisited(e, ch, visited), visited)
		case *syntax.BlockBodyExpr:
			walkItems(e.Items, visited)
		case *syntax.ListExpr:
			for _, el := range e.Elements {
				walkExpr(el, visited)
			}
		case *syntax.VarRefExpr:
			vn := e.VarName()
			if !visited[vn] {
				if ld := x.letsFor(ch)[vn]; ld != nil {
					visited[vn] = true
					walkExpr(ld.Value, visited)
				}
			}
		}
	}
	walkItems(x.resolveBlockItems(blk, ch), make(map[string]bool))
	return found
}

func (x *dfExtractor) extractMatcherRulesFromBlock(blk *syntax.Block, ch elldiff.ChangeKind, allowEntryAnchors bool) []dfMatcherRule {
	if blk == nil {
		return nil
	}
	var rules []dfMatcherRule
	var scanExpr func(syntax.Expr, bool)
	scanExpr = func(expr syntax.Expr, canAnchor bool) {
		if expr == nil {
			return
		}
		switch e := expr.(type) {
		case *syntax.ObjectExpr:
			for i := range e.Entries {
				ent := &e.Entries[i]
				kn := ent.KeyName()
				if kn == "exact_match_map.map" || kn == "prefix_match_map.map" || kn == "map" {
					if mapObj, ok := ent.Value.(*syntax.ObjectExpr); ok {
						for j := range mapObj.Entries {
							me := &mapObj.Entries[j]
							mk := me.KeyName()
							// Handle collapsed key like `cleartext.action = { ... }`
							if strings.HasSuffix(mk, ".action") {
								mk = strings.TrimSuffix(mk, ".action")
							}
							target := x.extractMatcherActionTarget(me.Value, ch)
							if mk != "" && target != "" {
								anc := ""
								if canAnchor {
									anc = x.anchorForObjectEntry(me, nil, "fcme")
								}
								rules = append(rules, dfMatcherRule{
									matchKey:    mk,
									chainTarget: target,
									anchor:      anc,
									change:      ch,
								})
							}
						}
						continue
					}
				}
				scanExpr(ent.Value, canAnchor)
			}
		case *syntax.InlineBlockExpr:
			for _, it := range e.Items {
				if a, ok := it.(*syntax.Attribute); ok {
					scanExpr(a.Value, canAnchor)
				}
			}
		case *syntax.BlockBodyExpr:
			for _, it := range e.Items {
				if a, ok := it.(*syntax.Attribute); ok {
					scanExpr(a.Value, canAnchor)
				}
			}
		}
	}
	for _, it := range blk.Items {
		switch n := it.(type) {
		case *syntax.Attribute:
			scanExpr(n.Value, allowEntryAnchors)
		case *syntax.Block:
			for _, sub := range n.Items {
				if a, ok := sub.(*syntax.Attribute); ok {
					scanExpr(a.Value, allowEntryAnchors)
				}
			}
		}
	}
	return rules
}

func (x *dfExtractor) extractMatcherActionTarget(expr syntax.Expr, ch elldiff.ChangeKind) string {
	var stringVal, actionName string
	var walk func(syntax.Expr)
	walk = func(e syntax.Expr) {
		if e == nil {
			return
		}
		switch v := e.(type) {
		case *syntax.ObjectExpr:
			for i := range v.Entries {
				ent := &v.Entries[i]
				if ent.KeyName() == "name" && actionName == "" {
					actionName = x.evalStringExpr(ent.Value, ch)
				}
				walk(ent.Value)
			}
		case *syntax.InlineBlockExpr:
			if isStringValueInline(v, x.aliasesFor(ch)) {
				for _, it := range v.Items {
					if a, ok := it.(*syntax.Attribute); ok && a.KeyName() == "value" {
						stringVal = x.evalStringExpr(a.Value, ch)
					}
				}
			}
			for _, it := range v.Items {
				if a, ok := it.(*syntax.Attribute); ok {
					walk(a.Value)
				}
			}
		case *syntax.BlockBodyExpr:
			for _, it := range v.Items {
				if a, ok := it.(*syntax.Attribute); ok {
					walk(a.Value)
				}
			}
		}
	}
	walk(expr)
	return firstNonEmpty(stringVal, actionName)
}

// =============================================================================
// Recursive CST & %let Inspection Helpers
// =============================================================================

func (x *dfExtractor) resolveBlockItems(blk *syntax.Block, ch elldiff.ChangeKind) []syntax.Item {
	return x.resolveBlockItemsVisited(blk, ch, make(map[string]bool))
}

func (x *dfExtractor) resolveBlockItemsVisited(blk *syntax.Block, ch elldiff.ChangeKind, visited map[string]bool) []syntax.Item {
	if blk == nil {
		return nil
	}
	if len(blk.Items) > 0 || blk.BodyRef.IsZero() {
		return blk.Items
	}
	vn := syntax.VarName(blk.BodyRef)
	if vn == "" || visited[vn] {
		return nil
	}
	ld := x.letsFor(ch)[vn]
	if ld == nil {
		return nil
	}
	visited[vn] = true
	if bb, ok := ld.Value.(*syntax.BlockBodyExpr); ok {
		return bb.Items
	}
	return nil
}

func (x *dfExtractor) resolveInlineItemsVisited(ib *syntax.InlineBlockExpr, ch elldiff.ChangeKind, visited map[string]bool) []syntax.Item {
	if ib == nil {
		return nil
	}
	if len(ib.Items) > 0 || ib.BodyRef.IsZero() {
		return ib.Items
	}
	vn := syntax.VarName(ib.BodyRef)
	if vn == "" || visited[vn] {
		return nil
	}
	ld := x.letsFor(ch)[vn]
	if ld == nil {
		return nil
	}
	visited[vn] = true
	if bb, ok := ld.Value.(*syntax.BlockBodyExpr); ok {
		return bb.Items
	}
	return nil
}

func (x *dfExtractor) scanLeafStringRefsInBlock(blk *syntax.Block, ch elldiff.ChangeKind, targetLeafKeys ...string) []string {
	if blk == nil {
		return nil
	}
	keySet := make(map[string]bool, len(targetLeafKeys))
	for _, k := range targetLeafKeys {
		keySet[k] = true
	}
	var found []string
	seen := make(map[string]bool)
	addVal := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			found = append(found, v)
		}
	}
	visited := make(map[string]bool)
	var walkExpr func(syntax.Expr)
	var walkItems func([]syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			switch n := it.(type) {
			case *syntax.Attribute:
				if keySet[leafKey(n.KeyName())] {
					addVal(x.evalStringExpr(n.Value, ch))
				} else {
					walkExpr(n.Value)
				}
			case *syntax.Block:
				walkItems(x.resolveBlockItemsVisited(n, ch, visited))
			}
		}
	}
	walkExpr = func(expr syntax.Expr) {
		if expr == nil {
			return
		}
		switch e := expr.(type) {
		case *syntax.ObjectExpr:
			for i := range e.Entries {
				ent := &e.Entries[i]
				if keySet[leafKey(ent.KeyName())] {
					addVal(x.evalStringExpr(ent.Value, ch))
				} else {
					walkExpr(ent.Value)
				}
			}
		case *syntax.ListExpr:
			for _, el := range e.Elements {
				walkExpr(el)
			}
		case *syntax.BlockBodyExpr:
			walkItems(e.Items)
		case *syntax.InlineBlockExpr:
			walkItems(x.resolveInlineItemsVisited(e, ch, visited))
		case *syntax.CallExpr:
			for _, arg := range e.Args {
				walkExpr(arg)
			}
		case *syntax.VarRefExpr:
			vn := e.VarName()
			if vn != "" && !visited[vn] {
				if ld := x.letsFor(ch)[vn]; ld != nil {
					visited[vn] = true
					walkExpr(ld.Value)
				}
			}
		}
	}
	walkItems(x.resolveBlockItemsVisited(blk, ch, visited))
	return found
}

func (x *dfExtractor) scanSDSCallsInBlock(blk *syntax.Block, ch elldiff.ChangeKind) []string {
	if blk == nil {
		return nil
	}
	var found []string
	seen := make(map[string]bool)
	addVal := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			found = append(found, v)
		}
	}
	visited := make(map[string]bool)
	var walkExpr func(syntax.Expr)
	var walkItems func([]syntax.Item)
	walkItems = func(items []syntax.Item) {
		for _, it := range items {
			switch n := it.(type) {
			case *syntax.Attribute:
				walkExpr(n.Value)
			case *syntax.Block:
				walkItems(x.resolveBlockItemsVisited(n, ch, visited))
			}
		}
	}
	walkExpr = func(expr syntax.Expr) {
		if expr == nil {
			return
		}
		switch e := expr.(type) {
		case *syntax.CallExpr:
			if e.Callee.Raw == "sds" && len(e.Args) > 0 {
				addVal(x.evalStringExpr(e.Args[0], ch))
			}
			for _, arg := range e.Args {
				walkExpr(arg)
			}
		case *syntax.ListExpr:
			for _, el := range e.Elements {
				walkExpr(el)
			}
		case *syntax.ObjectExpr:
			for i := range e.Entries {
				walkExpr(e.Entries[i].Value)
			}
		case *syntax.BlockBodyExpr:
			walkItems(e.Items)
		case *syntax.InlineBlockExpr:
			walkItems(x.resolveInlineItemsVisited(e, ch, visited))
		case *syntax.VarRefExpr:
			vn := e.VarName()
			if vn != "" && !visited[vn] {
				if ld := x.letsFor(ch)[vn]; ld != nil {
					visited[vn] = true
					walkExpr(ld.Value)
				}
			}
		}
	}
	walkItems(x.resolveBlockItemsVisited(blk, ch, visited))
	return found
}

func (x *dfExtractor) evalStringExpr(expr syntax.Expr, ch elldiff.ChangeKind) string {
	return x.evalStringExprVisited(expr, ch, make(map[string]bool))
}

func (x *dfExtractor) evalStringExprVisited(expr syntax.Expr, ch elldiff.ChangeKind, visited map[string]bool) string {
	if expr == nil {
		return ""
	}
	switch e := expr.(type) {
	case *syntax.LiteralExpr:
		if e.Kind == syntax.LiteralString {
			return e.StrVal
		}
		return e.Token.Raw
	case *syntax.ConcatStringExpr:
		var b strings.Builder
		for _, p := range e.Parts {
			if s, err := syntax.UnquoteString(p); err == nil {
				b.WriteString(s)
			}
		}
		return b.String()
	case *syntax.VarRefExpr:
		vn := e.VarName()
		if vn != "" && !visited[vn] {
			if ld := x.letsFor(ch)[vn]; ld != nil {
				visited[vn] = true
				return x.evalStringExprVisited(ld.Value, ch, visited)
			}
		}
	}
	return ""
}

func (x *dfExtractor) exprSummary(expr syntax.Expr, ch elldiff.ChangeKind) string {
	if expr == nil {
		return ""
	}
	switch e := expr.(type) {
	case *syntax.LiteralExpr:
		if e.Kind == syntax.LiteralString {
			return e.StrVal
		}
		return e.Token.Raw
	case *syntax.IdentExpr:
		return e.Token.Raw
	case *syntax.DurationExpr:
		return e.Token.Raw
	case *syntax.ByteSizeExpr:
		return e.Token.Raw
	case *syntax.VarRefExpr:
		if ld := x.letsFor(ch)[e.VarName()]; ld != nil {
			if s := x.exprSummary(ld.Value, ch); s != "" {
				return s
			}
		}
		return e.Token.Raw
	case *syntax.CallExpr:
		if len(e.Args) > 0 {
			return e.Callee.Raw + "(" + x.exprSummary(e.Args[0], ch) + ")"
		}
		return e.Callee.Raw + "()"
	}
	return ""
}

func (x *dfExtractor) findStringAttrValue(parent dfEntry, key string) string {
	return x.findStringAttrValueCST(parent.authBlock(), key, parent.change)
}

func (x *dfExtractor) findStringAttrValueCST(blk *syntax.Block, key string, ch elldiff.ChangeKind) string {
	if blk == nil {
		return ""
	}
	for _, it := range x.resolveBlockItems(blk, ch) {
		if a, ok := it.(*syntax.Attribute); ok && a.KeyName() == key {
			return x.evalStringExpr(a.Value, ch)
		}
	}
	return ""
}

func (x *dfExtractor) findScalarAttrValue(parent dfEntry, key string) string {
	return x.findScalarAttrValueCST(parent.authBlock(), key, parent.change)
}

func (x *dfExtractor) findScalarAttrValueCST(blk *syntax.Block, key string, ch elldiff.ChangeKind) string {
	if blk == nil {
		return ""
	}
	for _, it := range x.resolveBlockItems(blk, ch) {
		if a, ok := it.(*syntax.Attribute); ok && a.KeyName() == key {
			return x.exprSummary(a.Value, ch)
		}
	}
	return ""
}

func (x *dfExtractor) findStringListAttr(parent dfEntry, key string) []string {
	return x.findStringListAttrCST(parent.authBlock(), key, parent.change)
}

func (x *dfExtractor) findStringListAttrCST(blk *syntax.Block, key string, ch elldiff.ChangeKind) []string {
	if blk == nil {
		return nil
	}
	for _, it := range x.resolveBlockItems(blk, ch) {
		a, ok := it.(*syntax.Attribute)
		if !ok || a.KeyName() != key {
			continue
		}
		if list, ok := a.Value.(*syntax.ListExpr); ok {
			out := make([]string, 0, len(list.Elements))
			for _, el := range list.Elements {
				if v := x.evalStringExpr(el, ch); v != "" {
					out = append(out, v)
				}
			}
			return out
		}
	}
	return nil
}

func (x *dfExtractor) formatAttrTransition(ch dfEntry, fn func(*syntax.Attribute, elldiff.ChangeKind) string) string {
	if ch.change == elldiff.Modified {
		la, _ := ch.left.(*syntax.Attribute)
		ra, _ := ch.right.(*syntax.Attribute)
		var lv, rv string
		if la != nil {
			lv = fn(la, elldiff.Removed)
		}
		if ra != nil {
			rv = fn(ra, elldiff.Added)
		}
		if lv != "" && rv != "" && lv != rv {
			return lv + "→" + rv
		}
		return firstNonEmpty(rv, lv)
	}
	if a := ch.authAttr(); a != nil {
		return fn(a, ch.change)
	}
	return ""
}

func (x *dfExtractor) formatChildAttrTransition(parent dfEntry, key string) string {
	if parent.change == elldiff.Modified {
		lv := x.findScalarAttrValueCST(parent.leftBlock(), key, elldiff.Removed)
		rv := x.findScalarAttrValueCST(parent.rightBlock(), key, elldiff.Added)
		if lv != "" && rv != "" && lv != rv {
			return lv + "→" + rv
		}
		return firstNonEmpty(rv, lv)
	}
	return x.findScalarAttrValue(parent, key)
}

func (x *dfExtractor) extractAddressTransition(addrBlk dfEntry) string {
	if addrBlk.change == elldiff.Modified {
		l := x.extractBlockAddressSummaryCST(addrBlk.leftBlock(), elldiff.Removed)
		r := x.extractBlockAddressSummaryCST(addrBlk.rightBlock(), elldiff.Added)
		if l != "" && r != "" && l != r {
			return l + "→" + r
		}
		return firstNonEmpty(r, l)
	}
	return x.extractBlockAddressSummaryCST(addrBlk.authBlock(), addrBlk.change)
}

func (x *dfExtractor) extractBlockAddressSummary(blk dfEntry, ch elldiff.ChangeKind) string {
	return x.extractBlockAddressSummaryCST(blk.authBlock(), ch)
}

func (x *dfExtractor) extractBlockAddressSummaryCST(blk *syntax.Block, ch elldiff.ChangeKind) string {
	if blk == nil {
		return ""
	}
	var ip, port, proto, pipePath string
	for _, it := range x.resolveBlockItems(blk, ch) {
		switch n := it.(type) {
		case *syntax.Attribute:
			switch n.KeyName() {
			case "address":
				if s := x.evalStringExpr(n.Value, ch); s != "" {
					return s
				}
			case "ip":
				ip = x.evalStringExpr(n.Value, ch)
			case "port", "port_value":
				port = x.exprSummary(n.Value, ch)
			case "protocol":
				proto = x.exprSummary(n.Value, ch)
			case "path":
				pipePath = x.evalStringExpr(n.Value, ch)
			}
		case *syntax.Block:
			switch n.Type.Raw {
			case "address", "socket_address":
				if s := x.extractBlockAddressSummaryCST(n, ch); s != "" {
					return s
				}
			case "pipe":
				if p := x.findStringAttrValueCST(n, "path", ch); p != "" {
					return "pipe:" + p
				}
			}
		}
	}
	if pipePath != "" {
		return "pipe:" + pipePath
	}
	if ip != "" && port != "" {
		host := ip
		if strings.Contains(ip, ":") && !strings.HasPrefix(ip, "[") {
			host = "[" + ip + "]"
		}
		out := host + ":" + port
		if proto != "" && proto != "TCP" {
			out = proto + " " + out
		}
		return out
	}
	return ip
}

func (x *dfExtractor) extractEndpointAddress(ep dfEntry) string {
	if lbl := ep.firstLabel(); lbl != "" {
		return lbl
	}
	return x.extractBlockAddressSummaryCST(ep.authBlock(), ep.change)
}

func (x *dfExtractor) extractFilterChainMatchSummary(m dfEntry) string {
	var parts []string
	if snis := x.findStringListAttr(m, "server_names"); len(snis) > 0 {
		parts = append(parts, "SNI: "+summarizeList(snis, 2))
	}
	if alpns := x.findStringListAttr(m, "application_protocols"); len(alpns) > 0 {
		parts = append(parts, "ALPN: "+summarizeList(alpns, 2))
	}
	if dp := x.findScalarAttrValue(m, "destination_port"); dp != "" {
		parts = append(parts, ":"+dp)
	}
	if tp := x.findStringAttrValue(m, "transport_protocol"); tp != "" && len(parts) == 0 {
		parts = append(parts, tp)
	}
	return strings.Join(parts, " · ")
}

func (x *dfExtractor) extractRouteMatchSummary(m dfEntry) string {
	blk := m.authBlock()
	if blk == nil {
		return ""
	}
	var primary string
	var extras []string
	for _, it := range x.resolveBlockItems(blk, m.change) {
		switch n := it.(type) {
		case *syntax.Attribute:
			switch n.KeyName() {
			case "prefix":
				primary = "prefix " + x.evalStringExpr(n.Value, m.change)
			case "exact", "path":
				primary = "exact " + x.evalStringExpr(n.Value, m.change)
			case "regex", "safe_regex":
				primary = "regex " + x.evalStringExpr(n.Value, m.change)
			case "path_separated_prefix":
				primary = "path " + x.evalStringExpr(n.Value, m.change)
			case "dynamic_metadata":
				extras = appendUnique(extras, "+meta")
			}
		case *syntax.Block:
			switch n.Type.Raw {
			case "connect_matcher":
				primary = "CONNECT"
			case "grpc":
				extras = appendUnique(extras, "gRPC")
			case "header":
				extras = appendUnique(extras, "+hdr")
			case "query_param", "query_parameter":
				extras = appendUnique(extras, "+query")
			}
		}
	}
	if primary == "" && len(extras) > 0 {
		return strings.Join(extras, " ")
	}
	if len(extras) > 0 {
		return primary + " " + strings.Join(extras, " ")
	}
	return primary
}

func (x *dfExtractor) extractTLSSummary(it dfEntry, isDownstream bool) (string, bool) {
	var parts []string
	isMTLS := false
	minVer := x.formatChildAttrTransition(it, "min_version")
	if minVer != "" {
		parts = append(parts, minVer)
	}
	sni := x.formatChildAttrTransition(it, "sni")
	if sni != "" {
		parts = append(parts, "SNI:"+sni)
	}
	if x.findScalarAttrValue(it, "require_client_certificate") == "true" {
		isMTLS = true
	}
	if !isMTLS && isDownstream {
		for _, sub := range x.resolveBlockItems(it.authBlock(), it.change) {
			if a, ok := sub.(*syntax.Attribute); ok && a.KeyName() == "validation_sds" {
				isMTLS = true
			}
			if b, ok := sub.(*syntax.Block); ok && (b.Type.Raw == "validation" || b.Type.Raw == "validation_context" || b.Type.Raw == "combined_validation_context") {
				isMTLS = true
			}
		}
	}
	if alpns := x.findStringListAttr(it, "alpn_protocols"); len(alpns) > 0 && len(parts) == 0 {
		parts = append(parts, strings.Join(alpns, ","))
	}
	return strings.Join(parts, " · "), isMTLS
}

func (x *dfExtractor) extractHTTPFilterDetail(hf dfEntry, short string) string {
	switch short {
	case "buffer":
		return x.formatChildAttrTransition(hf, "max_request_bytes")
	case "ratelimit":
		if d := x.formatChildAttrTransition(hf, "domain"); d != "" {
			return d
		}
		return x.formatChildAttrTransition(hf, "timeout")
	case "ext_proc":
		return x.formatChildAttrTransition(hf, "stat_prefix")
	case "dynamic_modules":
		return x.findStringAttrValue(hf, "filter_name")
	default:
		if t := x.formatChildAttrTransition(hf, "timeout"); t != "" {
			return t
		}
		return x.findStringAttrValue(hf, "stat_prefix")
	}
}

func (x *dfExtractor) extractHealthCheckSummary(hc dfEntry) string {
	for _, it := range x.resolveBlockItems(hc.authBlock(), hc.change) {
		if b, ok := it.(*syntax.Block); ok {
			switch b.Type.Raw {
			case "http":
				if p := x.findStringAttrValueCST(b, "path", hc.change); p != "" {
					return "http " + p
				}
				return "http health_check"
			case "grpc":
				return "grpc health_check"
			case "tcp":
				return "tcp health_check"
			}
		}
	}
	return "health_check"
}

type clusterTypeInfo struct {
	isDFP    bool
	dnsCache string
}

func (x *dfExtractor) inspectClusterType(ct dfEntry) clusterTypeInfo {
	var info clusterTypeInfo
	name := x.findStringAttrValue(ct, "name")
	if strings.Contains(name, "dynamic_forward_proxy") {
		info.isDFP = true
	}
	// Scan for dns_cache_config.name (including through %let).
	vals := x.scanLeafStringRefsInBlock(ct.authBlock(), ct.change, "name")
	for _, v := range vals {
		if v != name && v != "" && !strings.HasPrefix(v, "envoy.") {
			info.dnsCache = v
			break
		}
	}
	return info
}

// =============================================================================
// Formatting & Proto-Type Utilities
// =============================================================================

func shortenEnvoyFilterName(name string) string {
	if name == "" {
		return ""
	}
	for _, pfx := range []string{
		"envoy.filters.http.",
		"envoy.filters.network.",
		"envoy.filters.listener.",
		"envoy.transport_sockets.",
		"envoy.access_loggers.",
	} {
		if strings.HasPrefix(name, pfx) {
			return strings.TrimPrefix(name, pfx)
		}
	}
	return name
}

func protoTypeForListenerFilter(blockType, label string) string {
	switch blockType {
	case "tls_inspector":
		return "envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector"
	case "http_inspector":
		return "envoy.extensions.filters.listener.http_inspector.v3.HttpInspector"
	case "proxy_protocol":
		return "envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol"
	}
	switch shortenEnvoyFilterName(label) {
	case "tls_inspector":
		return "envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector"
	case "http_inspector":
		return "envoy.extensions.filters.listener.http_inspector.v3.HttpInspector"
	case "proxy_protocol":
		return "envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol"
	case "original_dst":
		return "envoy.extensions.filters.listener.original_dst.v3.OriginalDst"
	}
	return "envoy.config.listener.v3.ListenerFilter"
}

func protoTypeForHTTPFilter(blk *syntax.Block, aliases map[string]string) string {
	if blk == nil {
		return "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter"
	}
	if t, ok := tier1ChildBlockTypes["envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter"][blk.Type.Raw]; ok && blk.Type.Raw != "filter" {
		return t
	}
	if !blk.FoldedType.IsZero() && blk.FoldedType.Raw == "typed" && len(blk.FoldedLabels) > 0 {
		raw := blk.FoldedLabels[0].Raw
		if dot := strings.IndexByte(raw, '.'); dot > 0 && dot < len(raw)-1 {
			if pkg := aliases[raw[:dot]]; pkg != "" {
				pkg = strings.TrimPrefix(pkg, "type.googleapis.com/")
				return pkg + "." + raw[dot+1:]
			}
		}
		if s, err := syntax.UnquoteString(blk.FoldedLabels[0]); err == nil && s != "" {
			return strings.TrimPrefix(s, "type.googleapis.com/")
		}
	}
	return "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter"
}

func leafKey(k string) string {
	if dot := strings.LastIndexByte(k, '.'); dot >= 0 {
		return k[dot+1:]
	}
	return k
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstChange(a, b elldiff.ChangeKind) elldiff.ChangeKind {
	if a != elldiff.Unchanged {
		return a
	}
	return b
}

func containsString(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

func appendUnique(ss []string, val string) []string {
	if val == "" || containsString(ss, val) {
		return ss
	}
	return append(ss, val)
}

func uniqueStrings(ss []string) []string {
	var out []string
	for _, s := range ss {
		out = appendUnique(out, s)
	}
	return out
}

func summarizeList(ss []string, maxShow int) string {
	if len(ss) == 0 {
		return ""
	}
	if len(ss) <= maxShow {
		return strings.Join(ss, ", ")
	}
	return fmt.Sprintf("%s +%d", strings.Join(ss[:maxShow], ", "), len(ss)-maxShow)
}

func sumNumericWeights(targets []dfStringTarget) int {
	total := 0
	for _, t := range targets {
		if t.weight == "" {
			continue
		}
		if n, err := strconv.Atoi(t.weight); err == nil && n > 0 {
			total += n
		}
	}
	return total
}

func formatWeightLabel(raw string, total int) string {
	if raw == "" {
		return ""
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return raw
	}
	if total == 100 {
		return fmt.Sprintf("%d%%", n)
	}
	if total > 0 {
		pct := (n * 100) / total
		return fmt.Sprintf("%d%% (w=%d)", pct, n)
	}
	return "w=" + raw
}

func normalizeAddr(a string) string {
	a = strings.TrimSpace(a)
	a = strings.TrimPrefix(a, "TCP ")
	return a
}
