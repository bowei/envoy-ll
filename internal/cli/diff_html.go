package cli

import (
	"encoding/json"
	"fmt"
	"html"
	"sort"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/elldiff"
	"github.com/envoy-little-lang/ell/internal/protodocs"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

// diffHTMLOptions configures standalone HTML structural diff rendering.
type diffHTMLOptions struct {
	LeftTitle           string
	RightTitle          string
	LeftFormat          string
	RightFormat         string
	ThemeName           string
	ShowLineNumbers     bool
	XDSReportEquivalent bool
	XDSReportSummary    string
	XDSDiffCount        int
	Docs                *protodocs.DocIndex
}

type diffDef struct {
	kind    string
	name    string
	anchor  string
	change  elldiff.ChangeKind
	inLeft  bool
	inRight bool
	label   string
}

type diffOutlineEntry struct {
	category      string
	label         string
	anchor        string
	change        elldiff.ChangeKind
	lineA         int
	lineB         int
	deltaAdded    int
	deltaRemoved  int
	deltaModified int
}

type diffBackref struct {
	RefID   string `json:"refId"`
	LineA   int    `json:"lineA,omitempty"`
	LineB   int    `json:"lineB,omitempty"`
	Diff    string `json:"diff"` // "unchanged", "removed", "added"
	Context string `json:"context,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

type diffBackrefGroup struct {
	Label string        `json:"label"`
	Diff  string        `json:"diff"`
	Refs  []diffBackref `json:"refs"`
}

type diffSymbolIndex struct {
	// defs maps kind -> name -> slice of definitions (multi-def across sides/locations).
	defs map[string]map[string][]*diffDef

	// Node-to-def mappings so both diff nodes and CST nodes inside Unchanged/Added/Removed
	// subtrees resolve their unique anchor.
	itemDef  map[*elldiff.ItemDiff]*diffDef
	blockDef map[*syntax.Block]*diffDef
	attrDef  map[*syntax.Attribute]*diffDef
	letDef   map[*syntax.LetDecl]*diffDef

	defByID map[string]*diffDef

	leftAliases  map[string]string
	rightAliases map[string]string

	outline  []diffOutlineEntry
	backrefs map[string][]diffBackref
}

func newDiffSymbolIndex(diff *elldiff.DocumentDiff) *diffSymbolIndex {
	idx := &diffSymbolIndex{
		defs:         make(map[string]map[string][]*diffDef),
		itemDef:      make(map[*elldiff.ItemDiff]*diffDef),
		blockDef:     make(map[*syntax.Block]*diffDef),
		attrDef:      make(map[*syntax.Attribute]*diffDef),
		letDef:       make(map[*syntax.LetDecl]*diffDef),
		defByID:      make(map[string]*diffDef),
		leftAliases:  make(map[string]string),
		rightAliases: make(map[string]string),
		backrefs:     make(map[string][]diffBackref),
	}
	if diff != nil {
		if diff.LeftAliases != nil {
			idx.leftAliases = diff.LeftAliases
		}
		if diff.RightAliases != nil {
			idx.rightAliases = diff.RightAliases
		}
	}
	return idx
}

func (idx *diffSymbolIndex) addDef(kind, name, label string, change elldiff.ChangeKind, usedIDs map[string]int) *diffDef {
	anchor := makeAnchorID(kind, name, usedIDs)
	d := &diffDef{
		kind:    kind,
		name:    name,
		anchor:  anchor,
		change:  change,
		inLeft:  change != elldiff.Added,
		inRight: change != elldiff.Removed,
		label:   label,
	}
	if name != "" {
		if idx.defs[kind] == nil {
			idx.defs[kind] = make(map[string][]*diffDef)
		}
		idx.defs[kind][name] = append(idx.defs[kind][name], d)
	}
	idx.defByID[anchor] = d
	return d
}

// lookupTarget performs side-scoped symbol lookup across multi-def records.
func (idx *diffSymbolIndex) lookupTarget(kind, name string, refChange elldiff.ChangeKind) *diffDef {
	if idx == nil || name == "" {
		return nil
	}
	byKind := idx.defs[kind]
	if byKind == nil {
		return nil
	}
	candidates := byKind[name]
	if len(candidates) == 0 {
		return nil
	}
	switch refChange {
	case elldiff.Removed:
		for _, d := range candidates {
			if d.inLeft {
				return d
			}
		}
		return nil
	case elldiff.Added:
		for _, d := range candidates {
			if d.inRight {
				return d
			}
		}
		return nil
	default: // Unchanged reference site (present in both A and B)
		for _, d := range candidates {
			if d.inLeft && d.inRight {
				return d
			}
		}
		for _, d := range candidates {
			if d.inRight {
				return d
			}
		}
		for _, d := range candidates {
			if d.inLeft {
				return d
			}
		}
		return nil
	}
}

func diffDefKindForStringRef(kind stringRefKind) string {
	switch kind {
	case strRefCluster:
		return "cluster"
	case strRefListener:
		return "listener"
	case strRefRouteConfig:
		return "route_config"
	case strRefSecret:
		return "secret"
	case strRefFilterChain:
		return "filter_chain"
	default:
		return ""
	}
}

func itemStartLines(left, right syntax.Item) (int, int) {
	var la, lb int
	if left != nil {
		la = left.NodeSpan().Start.Line
	}
	if right != nil {
		lb = right.NodeSpan().Start.Line
	}
	return la, lb
}

func exprStartLines(left, right syntax.Expr) (int, int) {
	var la, lb int
	if left != nil {
		la = left.NodeSpan().Start.Line
	}
	if right != nil {
		lb = right.NodeSpan().Start.Line
	}
	return la, lb
}

func entryStartLines(left, right *syntax.ObjectEntry) (int, int) {
	var la, lb int
	if left != nil {
		la = left.Span.Start.Line
	}
	if right != nil {
		lb = right.Span.Start.Line
	}
	return la, lb
}

// countItemDiffDeltas recursively counts leaf Added/Removed/Modified changes within an ItemDiff.
func countItemDiffDeltas(it *elldiff.ItemDiff) (added, removed, modified int) {
	if it == nil {
		return 0, 0, 0
	}
	switch it.Change {
	case elldiff.Unchanged:
		return 0, 0, 0
	case elldiff.Added:
		return 1, 0, 0
	case elldiff.Removed:
		return 0, 1, 0
	case elldiff.Modified:
		switch it.Kind {
		case elldiff.ItemBlock:
			if it.HeaderChanged {
				modified++
			}
			if len(it.Children) == 0 {
				if !it.HeaderChanged {
					modified++
				}
				return added, removed, modified
			}
			for _, ch := range it.Children {
				a, r, m := countItemDiffDeltas(ch)
				added += a
				removed += r
				modified += m
			}
			return added, removed, modified
		case elldiff.ItemAttribute:
			return countExprDiffDeltas(it.ValueDiff)
		case elldiff.ItemLetDecl:
			return countExprDiffDeltas(it.LetDiff)
		default:
			return 0, 0, 1
		}
	}
	return 0, 0, 0
}

func countExprDiffDeltas(ed *elldiff.ExprDiff) (added, removed, modified int) {
	if ed == nil {
		return 0, 0, 1
	}
	switch ed.Change {
	case elldiff.Unchanged:
		return 0, 0, 0
	case elldiff.Added:
		return 1, 0, 0
	case elldiff.Removed:
		return 0, 1, 0
	case elldiff.Modified:
		switch ed.Kind {
		case elldiff.ExprList:
			if len(ed.Elements) == 0 {
				return 0, 0, 1
			}
			for _, el := range ed.Elements {
				a, r, m := countExprDiffDeltas(el)
				added += a
				removed += r
				modified += m
			}
			return added, removed, modified
		case elldiff.ExprObject:
			if len(ed.Entries) == 0 {
				return 0, 0, 1
			}
			for _, ent := range ed.Entries {
				switch ent.Change {
				case elldiff.Added:
					added++
				case elldiff.Removed:
					removed++
				case elldiff.Modified:
					a, r, m := countExprDiffDeltas(ent.ValueDiff)
					added += a
					removed += r
					modified += m
				}
			}
			return added, removed, modified
		case elldiff.ExprBlockBody, elldiff.ExprInlineBlock:
			if len(ed.Children) == 0 {
				return 0, 0, 1
			}
			for _, ch := range ed.Children {
				a, r, m := countItemDiffDeltas(ch)
				added += a
				removed += r
				modified += m
			}
			return added, removed, modified
		case elldiff.ExprCall:
			if len(ed.Args) == 0 {
				return 0, 0, 1
			}
			for _, arg := range ed.Args {
				a, r, m := countExprDiffDeltas(arg)
				added += a
				removed += r
				modified += m
			}
			return added, removed, modified
		default:
			return 0, 0, 1
		}
	}
	return 0, 0, 0
}

// isWholesaleBlockModified reports whether a Modified ItemBlock will be rendered
// as a removed Left block followed by an added Right block (rather than recursing
// into Children).
func isWholesaleBlockModified(it *elldiff.ItemDiff) bool {
	if it == nil || it.Kind != elldiff.ItemBlock || it.Change != elldiff.Modified {
		return false
	}
	if it.LeftBodyRef != "" || it.RightBodyRef != "" {
		return true
	}
	if len(it.Children) > 0 {
		return false
	}
	lb, lok := it.LeftItem.(*syntax.Block)
	rb, rok := it.RightItem.(*syntax.Block)
	if !lok || !rok {
		return true
	}
	// If HeaderChanged == true and both bodies are empty, it is rendered as header transition + empty {}.
	if it.HeaderChanged && len(lb.Items) == 0 && len(rb.Items) == 0 {
		return false
	}
	// Otherwise Children == nil on a non-empty Modified block means depth guard cutoff -> wholesale.
	return len(lb.Items) > 0 || len(rb.Items) > 0
}

func collectDiffSymbols(diff *elldiff.DocumentDiff) *diffSymbolIndex {
	idx := newDiffSymbolIndex(diff)
	if diff == nil {
		return idx
	}
	usedIDs := make(map[string]int)

	indexTypeAliasCST := func(blk *syntax.Block, change elldiff.ChangeKind) {
		if blk == nil {
			return
		}
		for _, child := range blk.Items {
			attr, ok := child.(*syntax.Attribute)
			if !ok {
				continue
			}
			alias := attr.KeyName()
			if alias == "" {
				continue
			}
			d := idx.addDef("alias", alias, "%type_alias "+alias, change, usedIDs)
			idx.attrDef[attr] = d
		}
	}

	indexListenerFilterChainsCST := func(blk *syntax.Block, change elldiff.ChangeKind) {
		if blk == nil {
			return
		}
		for _, child := range blk.Items {
			fc, ok := child.(*syntax.Block)
			if !ok || fc.Type.Raw != "filter_chain" {
				continue
			}
			fcName := firstBlockLabel(fc)
			if fcName == "" {
				continue
			}
			d := idx.addDef("filter_chain", fcName, fmt.Sprintf("filter_chain %q", fcName), change, usedIDs)
			idx.blockDef[fc] = d
			var la, lb int
			if change == elldiff.Removed {
				la = fc.Span.Start.Line
			} else if change == elldiff.Added {
				lb = fc.Span.Start.Line
			} else {
				lb = fc.Span.Start.Line
			}
			idx.outline = append(idx.outline, diffOutlineEntry{
				category: "filter_chain",
				label:    fcName,
				anchor:   d.anchor,
				change:   change,
				lineA:    la,
				lineB:    lb,
			})
		}
	}

	for _, it := range diff.Items {
		if it == nil {
			continue
		}
		la, lb := itemStartLines(it.LeftItem, it.RightItem)
		switch it.Kind {
		case elldiff.ItemLetDecl:
			name := it.VarName
			if name == "" {
				continue
			}
			d := idx.addDef("let", name, "%let $"+name, it.Change, usedIDs)
			idx.itemDef[it] = d
			if ld, ok := it.LeftItem.(*syntax.LetDecl); ok {
				idx.letDef[ld] = d
			}
			if ld, ok := it.RightItem.(*syntax.LetDecl); ok {
				idx.letDef[ld] = d
			}
			da, dr, dm := 0, 0, 0
			if it.Change == elldiff.Modified {
				da, dr, dm = countItemDiffDeltas(it)
			}
			idx.outline = append(idx.outline, diffOutlineEntry{
				category:      "%let",
				label:         "$" + name,
				anchor:        d.anchor,
				change:        it.Change,
				lineA:         la,
				lineB:         lb,
				deltaAdded:    da,
				deltaRemoved:  dr,
				deltaModified: dm,
			})

		case elldiff.ItemBlock:
			if it.BlockType == "%type_alias" {
				d := idx.addDef("directive", "type_alias", "%type_alias", it.Change, usedIDs)
				idx.itemDef[it] = d
				if blk, ok := it.LeftItem.(*syntax.Block); ok {
					idx.blockDef[blk] = d
				}
				if blk, ok := it.RightItem.(*syntax.Block); ok {
					idx.blockDef[blk] = d
				}
				da, dr, dm := 0, 0, 0
				if it.Change == elldiff.Modified {
					da, dr, dm = countItemDiffDeltas(it)
				}
				idx.outline = append(idx.outline, diffOutlineEntry{
					category:      "%type_alias",
					label:         "%type_alias",
					anchor:        d.anchor,
					change:        it.Change,
					lineA:         la,
					lineB:         lb,
					deltaAdded:    da,
					deltaRemoved:  dr,
					deltaModified: dm,
				})
				if it.Change == elldiff.Modified && len(it.Children) > 0 {
					for _, ch := range it.Children {
						if ch == nil || ch.Kind != elldiff.ItemAttribute || ch.Key == "" {
							continue
						}
						ad := idx.addDef("alias", ch.Key, "%type_alias "+ch.Key, ch.Change, usedIDs)
						idx.itemDef[ch] = ad
						if attr, ok := ch.LeftItem.(*syntax.Attribute); ok {
							idx.attrDef[attr] = ad
						}
						if attr, ok := ch.RightItem.(*syntax.Attribute); ok {
							idx.attrDef[attr] = ad
						}
					}
				} else if isWholesaleBlockModified(it) {
					if lbk, ok := it.LeftItem.(*syntax.Block); ok {
						indexTypeAliasCST(lbk, elldiff.Removed)
					}
					if rbk, ok := it.RightItem.(*syntax.Block); ok {
						indexTypeAliasCST(rbk, elldiff.Added)
					}
				} else {
					var authBlk *syntax.Block
					if it.Change == elldiff.Removed {
						authBlk, _ = it.LeftItem.(*syntax.Block)
					} else {
						authBlk, _ = it.RightItem.(*syntax.Block)
						if authBlk == nil {
							authBlk, _ = it.LeftItem.(*syntax.Block)
						}
					}
					indexTypeAliasCST(authBlk, it.Change)
				}
				continue
			}

			switch it.BlockType {
			case "bootstrap", "listener", "cluster", "route_config", "endpoints", "secret":
				name := ""
				if len(it.Labels) > 0 {
					name = it.Labels[0]
				}
				defLabel := it.BlockType
				outlineLabel := it.BlockType
				if it.BlockType != "bootstrap" {
					defLabel = fmt.Sprintf("%s %q", it.BlockType, name)
					outlineLabel = name
				}
				d := idx.addDef(it.BlockType, name, defLabel, it.Change, usedIDs)
				idx.itemDef[it] = d
				if blk, ok := it.LeftItem.(*syntax.Block); ok {
					idx.blockDef[blk] = d
				}
				if blk, ok := it.RightItem.(*syntax.Block); ok {
					idx.blockDef[blk] = d
				}
				da, dr, dm := 0, 0, 0
				if it.Change == elldiff.Modified {
					da, dr, dm = countItemDiffDeltas(it)
				}
				idx.outline = append(idx.outline, diffOutlineEntry{
					category:      it.BlockType,
					label:         outlineLabel,
					anchor:        d.anchor,
					change:        it.Change,
					lineA:         la,
					lineB:         lb,
					deltaAdded:    da,
					deltaRemoved:  dr,
					deltaModified: dm,
				})

				if it.BlockType == "listener" {
					if it.Change == elldiff.Modified && len(it.Children) > 0 {
						for _, ch := range it.Children {
							if ch == nil || ch.Kind != elldiff.ItemBlock || ch.BlockType != "filter_chain" {
								continue
							}
							fcName := ""
							if len(ch.Labels) > 0 {
								fcName = ch.Labels[0]
							}
							if fcName == "" {
								continue
							}
							fcDef := idx.addDef("filter_chain", fcName, fmt.Sprintf("filter_chain %q", fcName), ch.Change, usedIDs)
							idx.itemDef[ch] = fcDef
							if blk, ok := ch.LeftItem.(*syntax.Block); ok {
								idx.blockDef[blk] = fcDef
							}
							if blk, ok := ch.RightItem.(*syntax.Block); ok {
								idx.blockDef[blk] = fcDef
							}
							fcla, fclb := itemStartLines(ch.LeftItem, ch.RightItem)
							fda, fdr, fdm := 0, 0, 0
							if ch.Change == elldiff.Modified {
								fda, fdr, fdm = countItemDiffDeltas(ch)
							}
							idx.outline = append(idx.outline, diffOutlineEntry{
								category:      "filter_chain",
								label:         fcName,
								anchor:        fcDef.anchor,
								change:        ch.Change,
								lineA:         fcla,
								lineB:         fclb,
								deltaAdded:    fda,
								deltaRemoved:  fdr,
								deltaModified: fdm,
							})
						}
					} else if isWholesaleBlockModified(it) {
						if lbk, ok := it.LeftItem.(*syntax.Block); ok {
							indexListenerFilterChainsCST(lbk, elldiff.Removed)
						}
						if rbk, ok := it.RightItem.(*syntax.Block); ok {
							indexListenerFilterChainsCST(rbk, elldiff.Added)
						}
					} else {
						var authBlk *syntax.Block
						if it.Change == elldiff.Removed {
							authBlk, _ = it.LeftItem.(*syntax.Block)
						} else {
							authBlk, _ = it.RightItem.(*syntax.Block)
							if authBlk == nil {
								authBlk, _ = it.LeftItem.(*syntax.Block)
							}
						}
						indexListenerFilterChainsCST(authBlk, it.Change)
					}
				}
			}
		}
	}

	return idx
}

// =============================================================================
// Diff HTML Code Renderer
// =============================================================================

type lineKind uint8

const (
	lineCtx lineKind = iota
	lineRemoved
	lineAdded
)

func (lk lineKind) cssClass() string {
	switch lk {
	case lineRemoved:
		return "diff-line-removed"
	case lineAdded:
		return "diff-line-added"
	default:
		return "diff-line-ctx"
	}
}

func (lk lineKind) signChar() string {
	switch lk {
	case lineRemoved:
		return "-"
	case lineAdded:
		return "+"
	default:
		return " "
	}
}

func (lk lineKind) refChange() elldiff.ChangeKind {
	switch lk {
	case lineRemoved:
		return elldiff.Removed
	case lineAdded:
		return elldiff.Added
	default:
		return elldiff.Unchanged
	}
}

type diffBackrefSlot struct {
	offset int
	defID  string
}

type diffHTMLRenderer struct {
	syms            *diffSymbolIndex
	docSess         *docSession
	dfAnchors       *dfAnchorRegistry
	buf             *strings.Builder
	foldDepth       int
	inWeightedClus  bool
	inStringValType bool
	linkCount       int
	hunkCount       int
	addedLines      int
	removedLines    int
	ctxStack        []string
	attrKey         string
	backrefSlots    []diffBackrefSlot
	emittedDefs     map[string]bool
}

func newDiffHTMLRenderer(syms *diffSymbolIndex, docSess *docSession, dfAnchors *dfAnchorRegistry) *diffHTMLRenderer {
	return &diffHTMLRenderer{
		syms:        syms,
		docSess:     docSess,
		dfAnchors:   dfAnchors,
		buf:         new(strings.Builder),
		emittedDefs: make(map[string]bool),
	}
}

func (r *diffHTMLRenderer) aliasesFor(lk lineKind) map[string]string {
	if lk == lineRemoved {
		return r.syms.leftAliases
	}
	return r.syms.rightAliases
}

func (r *diffHTMLRenderer) writeEscapedSpanWithDoc(b *strings.Builder, class, text string, ref docRef) {
	if text == "" {
		return
	}
	hasDoc := r.docSess.Record(ref)
	if class == "" && !hasDoc {
		b.WriteString(html.EscapeString(text))
		return
	}
	b.WriteString(`<span class="`)
	if class != "" {
		b.WriteString(class)
		if hasDoc {
			b.WriteByte(' ')
		}
	}
	if hasDoc {
		b.WriteString("has-doc")
		if ref.isSugar() {
			b.WriteString(" has-sugar")
		}
	}
	b.WriteByte('"')
	if hasDoc {
		writeDocAttrs(b, ref)
	}
	b.WriteByte('>')
	b.WriteString(html.EscapeString(text))
	b.WriteString(`</span>`)
}

func (r *diffHTMLRenderer) currentContext() string {
	if len(r.ctxStack) == 0 {
		return ""
	}
	if len(r.ctxStack) <= 3 {
		return strings.Join(r.ctxStack, " › ")
	}
	return r.ctxStack[0] + " › … › " + r.ctxStack[len(r.ctxStack)-1]
}

func (r *diffHTMLRenderer) claimDefID(d *diffDef) string {
	if d == nil || d.anchor == "" {
		return ""
	}
	return r.claimID(d.anchor)
}

func (r *diffHTMLRenderer) claimID(id string) string {
	if id == "" || r.emittedDefs[id] {
		return ""
	}
	r.emittedDefs[id] = true
	return id
}

func (r *diffHTMLRenderer) resolveItemDFAnchor(it *elldiff.ItemDiff, item syntax.Item) string {
	if id := r.dfAnchors.lookupItem(it); id != "" {
		return id
	}
	switch n := item.(type) {
	case *syntax.Block:
		return r.dfAnchors.lookupBlock(n)
	case *syntax.Attribute:
		return r.dfAnchors.lookupAttr(n)
	}
	return ""
}

func (r *diffHTMLRenderer) recordBackrefSlotAt(offset int, defID string) {
	if defID == "" {
		return
	}
	r.backrefSlots = append(r.backrefSlots, diffBackrefSlot{
		offset: offset,
		defID:  defID,
	})
}

func writeIndent(b *strings.Builder, indent int) {
	for i := 0; i < indent; i++ {
		b.WriteString("  ")
	}
}

func (r *diffHTMLRenderer) writeDiffLineOpen(lk lineKind, extraClass string, lineA, lineB int, hunk bool) {
	if lk == lineAdded {
		r.addedLines++
	} else if lk == lineRemoved {
		r.removedLines++
	}
	r.buf.WriteString(`<div class="diff-line `)
	if extraClass != "" {
		r.buf.WriteString(extraClass)
		r.buf.WriteByte(' ')
	}
	r.buf.WriteString(lk.cssClass())
	r.buf.WriteByte('"')
	if hunk {
		r.hunkCount++
		r.buf.WriteString(` data-change-hunk="true"`)
	}
	r.buf.WriteString(`><span class="ln ln-a" data-line="`)
	if lineA > 0 {
		r.buf.WriteString(strconv.Itoa(lineA))
	}
	r.buf.WriteString(`"></span><span class="ln ln-b" data-line="`)
	if lineB > 0 {
		r.buf.WriteString(strconv.Itoa(lineB))
	}
	r.buf.WriteString(`"></span><span class="diff-sign">`)
	r.buf.WriteString(lk.signChar())
	r.buf.WriteString(`</span>`)
}

func (r *diffHTMLRenderer) emitSimpleLine(lk lineKind, lineA, lineB int, indent int, contentHTML string, slotDefID string, hunk bool) {
	r.writeDiffLineOpen(lk, "", lineA, lineB, hunk)
	writeIndent(r.buf, indent)
	r.buf.WriteString(contentHTML)
	if slotDefID != "" {
		r.recordBackrefSlotAt(r.buf.Len(), slotDefID)
	}
	r.buf.WriteString(`</div>`)
}

func (r *diffHTMLRenderer) openNodeDiv(change elldiff.ChangeKind, hunk bool, defID string) {
	r.buf.WriteString(`<div class="diff-node diff-`)
	r.buf.WriteString(change.String())
	r.buf.WriteByte('"')
	if defID != "" {
		r.buf.WriteString(` id="`)
		r.buf.WriteString(html.EscapeString(defID))
		r.buf.WriteString(`" data-def="`)
		r.buf.WriteString(html.EscapeString(defID))
		r.buf.WriteByte('"')
	}
	r.buf.WriteString(` data-diff="`)
	r.buf.WriteString(change.String())
	r.buf.WriteByte('"')
	if hunk {
		r.hunkCount++
		r.buf.WriteString(` data-change-hunk="true"`)
	}
	r.buf.WriteByte('>')
}

func (r *diffHTMLRenderer) closeNodeDiv() {
	r.buf.WriteString(`</div>`)
}

// =============================================================================
// Inline Token & Link Rendering Helpers
// =============================================================================

func writeEscapedSpan(b *strings.Builder, class, text string) {
	if text == "" {
		return
	}
	if class == "" {
		b.WriteString(html.EscapeString(text))
		return
	}
	b.WriteString(`<span class="`)
	b.WriteString(class)
	b.WriteString(`">`)
	b.WriteString(html.EscapeString(text))
	b.WriteString(`</span>`)
}

func (r *diffHTMLRenderer) writeInlineLink(
	b *strings.Builder,
	class string,
	target *diffDef,
	lk lineKind,
	lineA, lineB int,
	title, snippet, text string,
) {
	if target == nil || target.anchor == "" {
		writeEscapedSpan(b, class, text)
		return
	}
	r.linkCount++
	refID := "ref-" + strconv.Itoa(r.linkCount)
	refCh := lk.refChange()
	if snippet == "" {
		snippet = text
	}
	br := diffBackref{
		RefID:   refID,
		Diff:    refCh.String(),
		Context: r.currentContext(),
		Snippet: snippet,
	}
	if lk == lineRemoved {
		br.LineA = lineA
	} else if lk == lineAdded {
		br.LineB = lineB
	} else {
		br.LineA = lineA
		br.LineB = lineB
	}
	r.syms.backrefs[target.anchor] = append(r.syms.backrefs[target.anchor], br)

	fullTitle := title
	switch target.change {
	case elldiff.Removed:
		if fullTitle != "" {
			fullTitle += " (Target removed in B)"
		} else {
			fullTitle = "Target removed in B"
		}
	case elldiff.Added:
		if fullTitle != "" {
			fullTitle += " (Target added in B)"
		} else {
			fullTitle = "Target added in B"
		}
	}

	b.WriteString(`<a class="sym-ref `)
	b.WriteString(class)
	b.WriteString(`" id="`)
	b.WriteString(refID)
	b.WriteString(`" href="#`)
	b.WriteString(html.EscapeString(target.anchor))
	b.WriteString(`" data-target="`)
	b.WriteString(html.EscapeString(target.anchor))
	b.WriteString(`" data-ref-diff="`)
	b.WriteString(refCh.String())
	b.WriteString(`" data-target-diff="`)
	b.WriteString(target.change.String())
	b.WriteString(`" title="`)
	b.WriteString(html.EscapeString(fullTitle))
	b.WriteString(`">`)
	b.WriteString(html.EscapeString(text))
	b.WriteString(`</a>`)
}

func (r *diffHTMLRenderer) writeInlineToken(
	b *strings.Builder,
	tok *syntax.Token,
	role highlightRole,
	lk lineKind,
	lineA, lineB int,
	defID string,
	target *diffDef,
	refTitle, refSnippet string,
) {
	if tok == nil || tok.IsZero() {
		return
	}
	if defID != "" {
		b.WriteString(`<span class="sym-def" id="`)
		b.WriteString(html.EscapeString(defID))
		b.WriteString(`" data-def="`)
		b.WriteString(html.EscapeString(defID))
		b.WriteString(`">`)
	}
	td := r.docSess.Lookup(tok)
	if tok.Kind == syntax.TokenInvalid {
		writeEscapedSpan(b, "tok-error", tok.Raw)
	} else if role == roleTypeName && tok.Kind == syntax.TokenQualifiedIdent {
		r.writeInlineQualifiedType(b, tok.Raw, lk, lineA, lineB, td.Single)
	} else if role == roleKey && tok.Kind == syntax.TokenQualifiedIdent {
		r.writeInlineDottedKey(b, tok.Raw, td.Dotted)
	} else if target != nil {
		r.writeInlineLink(b, roleCSSClass(role), target, lk, lineA, lineB, refTitle, refSnippet, tok.Raw)
	} else {
		r.writeEscapedSpanWithDoc(b, roleCSSClass(role), tok.Raw, td.Single)
	}
	if defID != "" {
		b.WriteString(`</span>`)
	}
}

func (r *diffHTMLRenderer) writeInlineQualifiedType(b *strings.Builder, raw string, lk lineKind, lineA, lineB int, ref docRef) {
	dot := strings.IndexByte(raw, '.')
	if dot <= 0 || dot >= len(raw)-1 {
		r.writeEscapedSpanWithDoc(b, "tok-type", raw, ref)
		return
	}
	alias := raw[:dot]
	if target := r.syms.lookupTarget("alias", alias, lk.refChange()); target != nil {
		r.writeInlineLink(b, "tok-type-alias", target, lk, lineA, lineB, "Jump to %type_alias "+alias, raw, alias)
	} else {
		writeEscapedSpan(b, "tok-type-alias", alias)
	}
	writeEscapedSpan(b, "tok-punct", ".")
	r.writeEscapedSpanWithDoc(b, "tok-type", raw[dot+1:], ref)
}

func (r *diffHTMLRenderer) writeInlineDottedKey(b *strings.Builder, raw string, refs []docRef) {
	parts := strings.Split(raw, ".")
	wrap := len(parts) > 1
	if wrap {
		b.WriteString(`<span class="doc-dotted-chain">`)
	}
	for i, p := range parts {
		if i > 0 {
			writeEscapedSpan(b, "tok-punct", ".")
		}
		var segRef docRef
		if i < len(refs) {
			segRef = refs[i]
		}
		r.writeEscapedSpanWithDoc(b, "tok-key", p, segRef)
	}
	if wrap {
		b.WriteString(`</span>`)
	}
}

// =============================================================================
// Leading Comment Extraction & Emission
// =============================================================================

func firstItemToken(item syntax.Item) syntax.Token {
	switch it := item.(type) {
	case *syntax.Attribute:
		return it.Key
	case *syntax.LetDecl:
		return it.Directive
	case *syntax.Block:
		return it.Type
	case *syntax.BadItem:
		if len(it.Tokens) > 0 {
			return it.Tokens[0]
		}
	}
	return syntax.Token{}
}

func leadingCommentsOf(item syntax.Item) []syntax.Trivia {
	tok := firstItemToken(item)
	if len(tok.Leading) == 0 {
		return nil
	}
	var comments []syntax.Trivia
	for _, tr := range tok.Leading {
		if tr.Kind == syntax.TriviaComment {
			comments = append(comments, tr)
		}
	}
	return comments
}

func (r *diffHTMLRenderer) emitLeadingComments(left, right syntax.Item, lk lineKind, lineOff int, hasOff bool, indent int, wrapUnchanged bool) {
	var srcItem syntax.Item
	if lk == lineRemoved {
		srcItem = left
	} else {
		srcItem = right
		if srcItem == nil {
			srcItem = left
		}
	}
	comments := leadingCommentsOf(srcItem)
	if len(comments) == 0 {
		return
	}
	var leftComments []syntax.Trivia
	if lk == lineCtx && left != nil && left != right {
		leftComments = leadingCommentsOf(left)
	}
	if wrapUnchanged {
		r.openNodeDiv(elldiff.Unchanged, false, "")
	}
	for i, tr := range comments {
		var la, lb int
		if lk == lineRemoved {
			la = tr.Span.Start.Line
		} else if lk == lineAdded {
			lb = tr.Span.Start.Line
		} else {
			lb = tr.Span.Start.Line
			if i < len(leftComments) {
				la = leftComments[i].Span.Start.Line
			} else if hasOff && lb > 0 && lb+lineOff > 0 {
				la = lb + lineOff
			}
		}
		var sb strings.Builder
		writeEscapedSpan(&sb, "tok-comment", tr.Text)
		r.emitSimpleLine(lk, la, lb, indent, sb.String(), "", false)
	}
	if wrapUnchanged {
		r.closeNodeDiv()
	}
}

// =============================================================================
// Single-Line vs Multi-Line Checks
// =============================================================================

func isExprSingleLine(expr syntax.Expr) bool {
	if expr == nil {
		return true
	}
	switch e := expr.(type) {
	case *syntax.LiteralExpr:
		return !strings.ContainsRune(e.Token.Raw, '\n')
	case *syntax.ConcatStringExpr:
		if len(e.Parts) == 0 {
			return true
		}
		for _, p := range e.Parts {
			if strings.ContainsRune(p.Raw, '\n') {
				return false
			}
		}
		if e.LParen.Span.Start.Line > 0 && e.RParen.Span.End.Line > 0 {
			return e.RParen.Span.End.Line == e.LParen.Span.Start.Line
		}
		return len(e.Parts) <= 1
	case *syntax.IdentExpr, *syntax.VarRefExpr, *syntax.DurationExpr, *syntax.ByteSizeExpr:
		return true
	case *syntax.BadExpr:
		for _, t := range e.Tokens {
			if strings.ContainsRune(t.Raw, '\n') {
				return false
			}
		}
		return true
	case *syntax.ListExpr:
		if len(e.Elements) == 0 {
			return true
		}
		if e.LBracket.Span.Start.Line > 0 && e.RBracket.Span.End.Line > e.LBracket.Span.Start.Line {
			return false
		}
		if len(e.Elements) > 4 {
			return false
		}
		for _, el := range e.Elements {
			if !isExprSingleLine(el) {
				return false
			}
		}
		return true
	case *syntax.ObjectExpr:
		if len(e.Entries) == 0 {
			return true
		}
		if e.LBrace.Span.Start.Line > 0 && e.RBrace.Span.End.Line > e.LBrace.Span.Start.Line {
			return false
		}
		if len(e.Entries) > 3 {
			return false
		}
		for i := range e.Entries {
			if !isExprSingleLine(e.Entries[i].Value) {
				return false
			}
		}
		return true
	case *syntax.BlockBodyExpr:
		return len(e.Items) == 0
	case *syntax.InlineBlockExpr:
		if !e.BodyRef.IsZero() {
			return true
		}
		return len(e.Items) == 0
	case *syntax.CallExpr:
		for _, arg := range e.Args {
			if !isExprSingleLine(arg) {
				return false
			}
		}
		return true
	default:
		return true
	}
}

func isSingleLineFullyChangedObject(ed *elldiff.ExprDiff) bool {
	if ed == nil || ed.Kind != elldiff.ExprObject || ed.Change != elldiff.Modified || len(ed.Entries) == 0 {
		return false
	}
	lo, lok := ed.LeftExpr.(*syntax.ObjectExpr)
	ro, rok := ed.RightExpr.(*syntax.ObjectExpr)
	if !lok || !rok {
		return false
	}
	if !isExprSingleLine(lo) || !isExprSingleLine(ro) {
		return false
	}
	for _, ent := range ed.Entries {
		if ent.Change == elldiff.Unchanged {
			return false
		}
	}
	return true
}

func computeLineOffset(leftNode, rightNode syntax.Node) (offset int, valid bool) {
	if leftNode == nil || rightNode == nil {
		return 0, false
	}
	ls := leftNode.NodeSpan()
	rs := rightNode.NodeSpan()
	if ls.Start.Line <= 0 || rs.Start.Line <= 0 || ls.End.Line < ls.Start.Line || rs.End.Line < rs.Start.Line {
		return 0, false
	}
	if (ls.End.Line - ls.Start.Line) == (rs.End.Line - rs.Start.Line) {
		return ls.Start.Line - rs.Start.Line, true
	}
	return 0, false
}

// =============================================================================
// Balanced Fold Wrapper Helper
// =============================================================================

func (r *diffHTMLRenderer) writeFoldWrap(
	lk lineKind,
	headLineA, headLineB int,
	closeLineA, closeLineB int,
	indent int,
	headPrefixHTML string,
	openDelim, closeDelim string,
	closeSuffixHTML string,
	slotDefID string,
	headExtraBefore func(), // optional line(s) emitted inside .fold-wrap before .fold-head (e.g., HeaderChanged removed line)
	headLineKind lineKind,
	closeLineKind lineKind,
	emitBody func(),
) {
	depth := r.foldDepth
	r.foldDepth++

	// Render body into a dedicated child builder so we know exact inner line count
	// and inner diff status before writing the fold-wrap/fold-pill, keeping nested folds strictly O(N).
	parentBuf := r.buf
	childBuf := new(strings.Builder)
	slotBase := len(r.backrefSlots)
	addedBefore := r.addedLines
	removedBefore := r.removedLines
	r.buf = childBuf
	emitBody()
	r.buf = parentBuf

	hasAdded := headLineKind == lineAdded || closeLineKind == lineAdded || r.addedLines > addedBefore
	hasRemoved := headLineKind == lineRemoved || closeLineKind == lineRemoved || headExtraBefore != nil || r.removedLines > removedBefore
	foldDiff := ""
	switch {
	case hasAdded && hasRemoved:
		foldDiff = "mixed"
	case hasAdded:
		foldDiff = "added"
	case hasRemoved:
		foldDiff = "removed"
	}

	bodyHTML := childBuf.String()
	lineCount := strings.Count(bodyHTML, `<div class="diff-line `)
	if lineCount < 1 {
		lineCount = 1
	}
	pillLabel := fmt.Sprintf("… %d lines %s", lineCount, closeDelim)
	if lineCount == 1 {
		pillLabel = fmt.Sprintf("… 1 line %s", closeDelim)
	}

	r.buf.WriteString(`<div class="fold-wrap" data-depth="`)
	r.buf.WriteString(strconv.Itoa(depth))
	if foldDiff != "" {
		r.buf.WriteString(`" data-fold-diff="`)
		r.buf.WriteString(foldDiff)
	}
	r.buf.WriteString(`">`)

	if headExtraBefore != nil {
		headExtraBefore()
	}

	// Open .fold-head
	r.writeDiffLineOpen(headLineKind, "fold-head", headLineA, headLineB, false)
	writeIndent(r.buf, indent)
	r.buf.WriteString(headPrefixHTML)
	r.buf.WriteString(`<button class="fold-btn" type="button" aria-expanded="true" title="Toggle fold (click)">▾</button><span class="tok-punct">`)
	r.buf.WriteString(html.EscapeString(openDelim))
	r.buf.WriteString(`</span><button class="fold-pill" type="button" title="Expand section">`)
	r.buf.WriteString(html.EscapeString(pillLabel))
	r.buf.WriteString(`</button>`)
	if slotDefID != "" {
		r.recordBackrefSlotAt(r.buf.Len(), slotDefID)
	}
	r.buf.WriteString(`</div><div class="fold-body">`)

	bodyOffset := r.buf.Len()
	// Shift offsets of backref slots recorded inside childBuf.
	slotEnd := len(r.backrefSlots)
	if slotDefID != "" {
		slotEnd-- // exclude the header slot we just appended
	}
	for i := slotBase; i < slotEnd; i++ {
		r.backrefSlots[i].offset += bodyOffset
	}
	r.buf.WriteString(bodyHTML)
	r.buf.WriteString(`</div>`)

	// Emit .fold-close
	r.writeDiffLineOpen(closeLineKind, "fold-close", closeLineA, closeLineB, false)
	writeIndent(r.buf, indent)
	r.buf.WriteString(`<span class="tok-punct">`)
	r.buf.WriteString(html.EscapeString(closeDelim))
	r.buf.WriteString(`</span>`)
	r.buf.WriteString(closeSuffixHTML)
	r.buf.WriteString(`</div></div>`)

	r.foldDepth = depth
}

// =============================================================================
// Top-Level & Recursive ItemDiff Rendering
// =============================================================================

func (r *diffHTMLRenderer) renderDocument(diff *elldiff.DocumentDiff) {
	if diff == nil {
		return
	}
	for _, it := range diff.Items {
		r.renderItemDiff(it, 0, 0, true, "")
	}
}

// renderItemDiff renders a structural ItemDiff node.
// `allowHunk` is true outside an already-marked Added/Removed subtree.
func (r *diffHTMLRenderer) renderItemDiff(it *elldiff.ItemDiff, depth int, indent int, allowHunk bool, suffixHTML string) {
	if it == nil {
		return
	}
	switch it.Change {
	case elldiff.Unchanged:
		r.openNodeDiv(elldiff.Unchanged, false, "")
		lineOff, hasOff := computeLineOffset(it.LeftItem, it.RightItem)
		r.emitLeadingComments(it.LeftItem, it.RightItem, lineCtx, lineOff, hasOff, indent, false)
		auth := it.RightItem
		if auth == nil {
			auth = it.LeftItem
		}
		la, lb := itemStartLines(it.LeftItem, it.RightItem)
		def := r.syms.itemDef[it]
		r.renderCSTItem(auth, it.LeftItem, lineCtx, la, lb, lineOff, hasOff, depth, indent, def, suffixHTML)
		r.closeNodeDiv()

	case elldiff.Removed:
		r.openNodeDiv(elldiff.Removed, allowHunk, "")
		r.emitLeadingComments(it.LeftItem, nil, lineRemoved, 0, false, indent, false)
		la, _ := itemStartLines(it.LeftItem, nil)
		def := r.syms.itemDef[it]
		r.renderCSTItem(it.LeftItem, nil, lineRemoved, la, 0, 0, false, depth, indent, def, suffixHTML)
		r.closeNodeDiv()

	case elldiff.Added:
		r.openNodeDiv(elldiff.Added, allowHunk, "")
		r.emitLeadingComments(nil, it.RightItem, lineAdded, 0, false, indent, false)
		_, lb := itemStartLines(nil, it.RightItem)
		def := r.syms.itemDef[it]
		r.renderCSTItem(it.RightItem, nil, lineAdded, 0, lb, 0, false, depth, indent, def, suffixHTML)
		r.closeNodeDiv()

	case elldiff.Modified:
		// Emit leading comments inside an unchanged wrapper before the modified node so
		// comment-only noise hides cleanly in Changes-Only mode.
		r.emitLeadingComments(it.LeftItem, it.RightItem, lineCtx, 0, false, indent, true)
		r.renderModifiedItem(it, depth, indent, allowHunk, suffixHTML)
	}
}

func (r *diffHTMLRenderer) renderModifiedItem(it *elldiff.ItemDiff, depth int, indent int, allowHunk bool, suffixHTML string) {
	switch it.Kind {
	case elldiff.ItemAttribute:
		la, okL := it.LeftItem.(*syntax.Attribute)
		ra, okR := it.RightItem.(*syntax.Attribute)
		if !okL || !okR {
			r.openNodeDiv(elldiff.Modified, allowHunk, "")
			if it.LeftItem != nil {
				r.renderCSTItem(it.LeftItem, nil, lineRemoved, it.LeftItem.NodeSpan().Start.Line, 0, 0, false, depth, indent, nil, suffixHTML)
			}
			if it.RightItem != nil {
				r.renderCSTItem(it.RightItem, nil, lineAdded, 0, it.RightItem.NodeSpan().Start.Line, 0, false, depth, indent, nil, suffixHTML)
			}
			r.closeNodeDiv()
			return
		}
		def := r.syms.itemDef[it]
		if def == nil {
			def = r.syms.attrDef[ra]
		}
		refKind := refKindForAttrKey(ra.KeyName())
		if refKind == strRefNone && r.inStringValType && ra.KeyName() == "value" {
			refKind = strRefFilterChain
		}

		vd := it.ValueDiff
		if isAtomicModifiedExpr(vd) {
			// Scalar / wholesale modified attribute (e.g. %type_alias entry or scalar attr):
			// Attach unique defID on the enclosing .diff-node.diff-modified and splice backref badge once on B line.
			defID := r.claimDefID(def)
			anchorID := defID
			if anchorID == "" {
				anchorID = r.claimID(r.resolveItemDFAnchor(it, ra))
			}
			r.openNodeDiv(elldiff.Modified, allowHunk, anchorID)
			prevKey := r.attrKey
			r.attrKey = la.KeyName()
			r.renderCSTAttribute(la, nil, lineRemoved, la.Span.Start.Line, 0, 0, false, depth, indent, "", "", suffixHTML)
			r.attrKey = ra.KeyName()
			r.renderCSTAttribute(ra, nil, lineAdded, 0, ra.Span.Start.Line, 0, false, depth, indent, "", defID, suffixHTML)
			r.attrKey = prevKey
			r.closeNodeDiv()
			return
		}

		// Container-modified attribute: keep single key = prefix on opening line and diff the container value.
		r.openNodeDiv(elldiff.Modified, false, "")
		defID := r.claimDefID(def)
		anchorID := defID
		if anchorID == "" {
			anchorID = r.claimID(r.resolveItemDFAnchor(it, ra))
		}
		var pfx strings.Builder
		r.writeInlineToken(&pfx, &ra.Key, roleKey, lineCtx, la.Span.Start.Line, ra.Span.Start.Line, anchorID, nil, "", "")
		pfx.WriteByte(' ')
		writeEscapedSpan(&pfx, "tok-punct", "=")
		pfx.WriteByte(' ')
		prevKey := r.attrKey
		r.attrKey = ra.KeyName()
		r.renderModifiedExpr(vd, indent, pfx.String(), suffixHTML, refKind, defID, allowHunk)
		r.attrKey = prevKey
		r.closeNodeDiv()

	case elldiff.ItemLetDecl:
		ll, okL := it.LeftItem.(*syntax.LetDecl)
		rl, okR := it.RightItem.(*syntax.LetDecl)
		if !okL || !okR {
			r.openNodeDiv(elldiff.Modified, allowHunk, "")
			if it.LeftItem != nil {
				r.renderCSTItem(it.LeftItem, nil, lineRemoved, it.LeftItem.NodeSpan().Start.Line, 0, 0, false, depth, indent, nil, suffixHTML)
			}
			if it.RightItem != nil {
				r.renderCSTItem(it.RightItem, nil, lineAdded, 0, it.RightItem.NodeSpan().Start.Line, 0, false, depth, indent, nil, suffixHTML)
			}
			r.closeNodeDiv()
			return
		}
		def := r.syms.itemDef[it]
		if def == nil {
			def = r.syms.letDef[rl]
		}
		pushed := false
		if it.VarName != "" {
			r.ctxStack = append(r.ctxStack, "%let $"+it.VarName)
			pushed = true
		}
		ld := it.LetDiff
		if isAtomicModifiedExpr(ld) {
			// Modified scalar / wholesale-replaced %let:
			// Attach unique id="<anchor>" on enclosing .diff-node.diff-modified, splice backref badge ONCE on B line.
			defID := r.claimDefID(def)
			r.openNodeDiv(elldiff.Modified, allowHunk, defID)
			r.renderCSTLetDecl(ll, nil, lineRemoved, ll.Span.Start.Line, 0, 0, false, indent, "", "", suffixHTML)
			r.renderCSTLetDecl(rl, nil, lineAdded, 0, rl.Span.Start.Line, 0, false, indent, "", defID, suffixHTML)
			r.closeNodeDiv()
		} else {
			r.openNodeDiv(elldiff.Modified, false, "")
			defID := r.claimDefID(def)
			var pfx strings.Builder
			r.writeInlineToken(&pfx, &rl.Directive, roleDirective, lineCtx, ll.Span.Start.Line, rl.Span.Start.Line, defID, nil, "", "")
			pfx.WriteByte(' ')
			r.writeInlineToken(&pfx, &rl.Name, roleVarRef, lineCtx, ll.Span.Start.Line, rl.Span.Start.Line, "", nil, "", "")
			pfx.WriteByte(' ')
			writeEscapedSpan(&pfx, "tok-punct", "=")
			pfx.WriteByte(' ')
			prevKey := r.attrKey
			r.attrKey = ""
			r.renderModifiedExpr(ld, indent, pfx.String(), suffixHTML, strRefNone, defID, allowHunk)
			r.attrKey = prevKey
			r.closeNodeDiv()
		}
		if pushed {
			r.ctxStack = r.ctxStack[:len(r.ctxStack)-1]
		}

	case elldiff.ItemBlock:
		lb, okL := it.LeftItem.(*syntax.Block)
		rb, okR := it.RightItem.(*syntax.Block)
		if !okL || !okR {
			r.openNodeDiv(elldiff.Modified, allowHunk, "")
			if it.LeftItem != nil {
				r.renderCSTItem(it.LeftItem, nil, lineRemoved, it.LeftItem.NodeSpan().Start.Line, 0, 0, false, depth, indent, nil, suffixHTML)
			}
			if it.RightItem != nil {
				r.renderCSTItem(it.RightItem, nil, lineAdded, 0, it.RightItem.NodeSpan().Start.Line, 0, false, depth, indent, nil, suffixHTML)
			}
			r.closeNodeDiv()
			return
		}
		def := r.syms.itemDef[it]
		if def == nil {
			def = r.syms.blockDef[rb]
		}

		// Wholesale replacement: BodyRef transition ($a -> $b, or $a <-> { ... }) or depth-guard cutoff.
		if isWholesaleBlockModified(it) {
			r.openNodeDiv(elldiff.Modified, allowHunk, "")
			// Left block rendered as Removed (no defID); Right block rendered as Added (carries defID + backref slot).
			r.renderCSTBlock(lb, nil, lineRemoved, lb.Span.Start.Line, 0, 0, false, depth, indent, nil, suffixHTML)
			r.renderCSTBlock(rb, nil, lineAdded, 0, rb.Span.Start.Line, 0, false, depth, indent, def, suffixHTML)
			r.closeNodeDiv()
			return
		}

		// Modified block with empty body and HeaderChanged == true:
		if it.HeaderChanged && len(it.Children) == 0 && len(lb.Items) == 0 && len(rb.Items) == 0 {
			r.openNodeDiv(elldiff.Modified, false, "")
			var oldHdr strings.Builder
			r.writeBlockHeader(&oldHdr, lb, lineRemoved, lb.Span.Start.Line, 0, depth, "")
			oldHdr.WriteString(` <span class="tok-punct">{}</span>`)
			oldHdr.WriteString(suffixHTML)
			r.emitSimpleLine(lineRemoved, lb.Span.Start.Line, 0, indent, oldHdr.String(), "", allowHunk)

			defID := r.claimDefID(def)
			anchorID := defID
			if anchorID == "" {
				anchorID = r.claimID(r.resolveItemDFAnchor(it, rb))
			}
			var newHdr strings.Builder
			r.writeBlockHeader(&newHdr, rb, lineAdded, 0, rb.Span.Start.Line, depth, anchorID)
			newHdr.WriteString(` <span class="tok-punct">{}</span>`)
			newHdr.WriteString(suffixHTML)
			r.emitSimpleLine(lineAdded, 0, rb.Span.Start.Line, indent, newHdr.String(), defID, false)
			r.closeNodeDiv()
			return
		}

		// Normal Modified block with Children (and possibly HeaderChanged == true):
		r.openNodeDiv(elldiff.Modified, false, "")
		defID := r.claimDefID(def)
		anchorID := defID
		if anchorID == "" {
			anchorID = r.claimID(r.resolveItemDFAnchor(it, rb))
		}

		headLK := lineCtx
		headLA := lb.Span.Start.Line
		headLB := rb.Span.Start.Line
		var headExtra func()
		if it.HeaderChanged {
			headLK = lineAdded
			headLA = 0
			headExtra = func() {
				var oldHdr strings.Builder
				r.writeBlockHeader(&oldHdr, lb, lineRemoved, lb.Span.Start.Line, 0, depth, "")
				oldHdr.WriteString(` <span class="tok-punct">{</span>`)
				r.emitSimpleLine(lineRemoved, lb.Span.Start.Line, 0, indent, oldHdr.String(), "", allowHunk)
			}
		}

		var newHdr strings.Builder
		r.writeBlockHeader(&newHdr, rb, headLK, headLA, headLB, depth, anchorID)
		newHdr.WriteByte(' ')

		pushed := false
		if first := firstBlockLabel(rb); first != "" {
			r.ctxStack = append(r.ctxStack, rb.Type.Raw+" "+strconv.Quote(first))
			pushed = true
		} else if depth == 0 && rb.Type.Raw != "" {
			r.ctxStack = append(r.ctxStack, rb.Type.Raw)
			pushed = true
		}
		prevWeighted := r.inWeightedClus
		if rb.Type.Raw == "weighted_clusters" {
			r.inWeightedClus = true
		}

		closeLA := lb.RBrace.Span.End.Line
		if closeLA == 0 {
			closeLA = lb.Span.End.Line
		}
		closeLB := rb.RBrace.Span.End.Line
		if closeLB == 0 {
			closeLB = rb.Span.End.Line
		}

		r.writeFoldWrap(
			lineCtx,
			headLA, headLB,
			closeLA, closeLB,
			indent,
			newHdr.String(),
			"{", "}",
			suffixHTML,
			defID,
			headExtra,
			headLK,
			lineCtx,
			func() {
				for _, ch := range it.Children {
					r.renderItemDiff(ch, depth+1, indent+1, allowHunk, "")
				}
			},
		)

		r.inWeightedClus = prevWeighted
		if pushed {
			r.ctxStack = r.ctxStack[:len(r.ctxStack)-1]
		}
		r.closeNodeDiv()

	default:
		r.openNodeDiv(elldiff.Modified, allowHunk, "")
		if it.LeftItem != nil {
			r.renderCSTItem(it.LeftItem, nil, lineRemoved, it.LeftItem.NodeSpan().Start.Line, 0, 0, false, depth, indent, nil, suffixHTML)
		}
		if it.RightItem != nil {
			r.renderCSTItem(it.RightItem, nil, lineAdded, 0, it.RightItem.NodeSpan().Start.Line, 0, false, depth, indent, nil, suffixHTML)
		}
		r.closeNodeDiv()
	}
}

func (r *diffHTMLRenderer) writeBlockHeader(
	b *strings.Builder,
	blk *syntax.Block,
	lk lineKind,
	lineA, lineB int,
	depth int,
	defID string,
) {
	typeRole := roleBlockType
	if blk.Type.Kind == syntax.TokenDirective {
		typeRole = roleDirective
	} else if isTypeKeywordBlock(blk.Type.Raw) {
		typeRole = roleKeyword
	}

	r.writeInlineToken(b, &blk.Type, typeRole, lk, lineA, lineB, defID, nil, "", "")

	lblRole := roleLabel
	if isTypeKeywordBlock(blk.Type.Raw) {
		lblRole = roleTypeName
	}
	for i := range blk.Labels {
		lbl := &blk.Labels[i]
		b.WriteByte(' ')
		role := lblRole
		if lbl.Kind == syntax.TokenQualifiedIdent {
			role = roleTypeName
		}
		var target *diffDef
		var refTitle, refSnippet string
		if i == 0 && (lbl.Kind == syntax.TokenString || lbl.Kind == syntax.TokenRawString) {
			if val, err := syntax.UnquoteString(*lbl); err == nil {
				if (r.inWeightedClus && blk.Type.Raw == "cluster") || (depth == 0 && blk.Type.Raw == "endpoints") {
					target = r.syms.lookupTarget("cluster", val, lk.refChange())
					if target != nil {
						refTitle = "Jump to cluster " + val
						refSnippet = blk.Type.Raw + " " + lbl.Raw
					}
				}
			}
		}
		r.writeInlineToken(b, lbl, role, lk, lineA, lineB, "", target, refTitle, refSnippet)
	}
	if !blk.FoldedType.IsZero() {
		b.WriteByte(' ')
		r.writeInlineToken(b, &blk.FoldedType, roleKeyword, lk, lineA, lineB, "", nil, "", "")
		for i := range blk.FoldedLabels {
			b.WriteByte(' ')
			r.writeInlineToken(b, &blk.FoldedLabels[i], roleTypeName, lk, lineA, lineB, "", nil, "", "")
		}
	}
}

// =============================================================================
// Modified Expression Rendering
// =============================================================================

func isAtomicModifiedExpr(ed *elldiff.ExprDiff) bool {
	if ed == nil || ed.Change != elldiff.Modified {
		return true
	}
	switch ed.Kind {
	case elldiff.ExprList:
		return len(ed.Elements) == 0
	case elldiff.ExprObject:
		if len(ed.Entries) == 0 {
			return true
		}
		return isSingleLineFullyChangedObject(ed)
	case elldiff.ExprBlockBody:
		return len(ed.Children) == 0
	case elldiff.ExprInlineBlock:
		return len(ed.Children) == 0
	case elldiff.ExprCall:
		if len(ed.Args) == 0 {
			return true
		}
		// If all args are atomic single-line scalars and none is a multi-line container,
		// render wholesale as removed A + added B for concise readability.
		hasContainerArg := false
		for _, a := range ed.Args {
			if a == nil {
				continue
			}
			if a.Kind == elldiff.ExprInlineBlock || a.Kind == elldiff.ExprObject || a.Kind == elldiff.ExprList || a.Kind == elldiff.ExprBlockBody || a.Kind == elldiff.ExprCall {
				if (a.RightExpr != nil && !isExprSingleLine(a.RightExpr)) || (a.LeftExpr != nil && !isExprSingleLine(a.LeftExpr)) || !isAtomicModifiedExpr(a) {
					hasContainerArg = true
					break
				}
			}
		}
		return !hasContainerArg
	default:
		return true
	}
}

func (r *diffHTMLRenderer) renderModifiedExpr(
	ed *elldiff.ExprDiff,
	indent int,
	prefixHTML, suffixHTML string,
	refKind stringRefKind,
	slotDefID string,
	allowHunk bool,
) {
	if ed == nil {
		return
	}
	switch ed.Kind {
	case elldiff.ExprList:
		ll, okL := ed.LeftExpr.(*syntax.ListExpr)
		rl, okR := ed.RightExpr.(*syntax.ListExpr)
		if !okL || !okR || len(ed.Elements) == 0 {
			r.emitAtomicModifiedExpr(ed, indent, prefixHTML, suffixHTML, refKind, slotDefID, allowHunk)
			return
		}
		r.writeFoldWrap(
			lineCtx,
			ll.Span.Start.Line, rl.Span.Start.Line,
			ll.RBracket.Span.End.Line, rl.RBracket.Span.End.Line,
			indent,
			prefixHTML,
			"[", "]",
			suffixHTML,
			slotDefID,
			nil,
			lineCtx,
			lineCtx,
			func() {
				for i, el := range ed.Elements {
					comma := ""
					if i < len(ed.Elements)-1 {
						comma = `<span class="tok-punct">,</span>`
					}
					r.renderExprDiffElement(el, indent+1, refKind, allowHunk, comma)
				}
			},
		)

	case elldiff.ExprObject:
		lo, okL := ed.LeftExpr.(*syntax.ObjectExpr)
		ro, okR := ed.RightExpr.(*syntax.ObjectExpr)
		if !okL || !okR || len(ed.Entries) == 0 || isSingleLineFullyChangedObject(ed) {
			r.emitAtomicModifiedExpr(ed, indent, prefixHTML, suffixHTML, refKind, slotDefID, allowHunk)
			return
		}
		r.writeFoldWrap(
			lineCtx,
			lo.Span.Start.Line, ro.Span.Start.Line,
			lo.RBrace.Span.End.Line, ro.RBrace.Span.End.Line,
			indent,
			prefixHTML,
			"{", "}",
			suffixHTML,
			slotDefID,
			nil,
			lineCtx,
			lineCtx,
			func() {
				for i, ent := range ed.Entries {
					comma := ""
					if i < len(ed.Entries)-1 {
						comma = `<span class="tok-punct">,</span>`
					}
					r.renderObjectEntryDiff(ent, indent+1, allowHunk, comma)
				}
			},
		)

	case elldiff.ExprBlockBody:
		lb, okL := ed.LeftExpr.(*syntax.BlockBodyExpr)
		rb, okR := ed.RightExpr.(*syntax.BlockBodyExpr)
		if !okL || !okR || len(ed.Children) == 0 {
			r.emitAtomicModifiedExpr(ed, indent, prefixHTML, suffixHTML, refKind, slotDefID, allowHunk)
			return
		}
		r.writeFoldWrap(
			lineCtx,
			lb.Span.Start.Line, rb.Span.Start.Line,
			lb.RBrace.Span.End.Line, rb.RBrace.Span.End.Line,
			indent,
			prefixHTML,
			"{", "}",
			suffixHTML,
			slotDefID,
			nil,
			lineCtx,
			lineCtx,
			func() {
				for _, ch := range ed.Children {
					r.renderItemDiff(ch, 1, indent+1, allowHunk, "")
				}
			},
		)

	case elldiff.ExprInlineBlock:
		li, okL := ed.LeftExpr.(*syntax.InlineBlockExpr)
		ri, okR := ed.RightExpr.(*syntax.InlineBlockExpr)
		if !okL || !okR || len(ed.Children) == 0 {
			r.emitAtomicModifiedExpr(ed, indent, prefixHTML, suffixHTML, refKind, slotDefID, allowHunk)
			return
		}
		var hdr strings.Builder
		hdr.WriteString(prefixHTML)
		r.writeInlineBlockHeader(&hdr, ri, lineCtx, li.Span.Start.Line, ri.Span.Start.Line)
		hdr.WriteByte(' ')

		prevStrVal := r.inStringValType
		if isStringValueInline(ri, r.syms.rightAliases) || isStringValueInline(li, r.syms.leftAliases) {
			r.inStringValType = true
		}

		r.writeFoldWrap(
			lineCtx,
			li.Span.Start.Line, ri.Span.Start.Line,
			li.RBrace.Span.End.Line, ri.RBrace.Span.End.Line,
			indent,
			hdr.String(),
			"{", "}",
			suffixHTML,
			slotDefID,
			nil,
			lineCtx,
			lineCtx,
			func() {
				for _, ch := range ed.Children {
					r.renderItemDiff(ch, 1, indent+1, allowHunk, "")
				}
			},
		)
		r.inStringValType = prevStrVal

	case elldiff.ExprCall:
		lc, okL := ed.LeftExpr.(*syntax.CallExpr)
		rc, okR := ed.RightExpr.(*syntax.CallExpr)
		if !okL || !okR || len(ed.Args) == 0 {
			r.emitAtomicModifiedExpr(ed, indent, prefixHTML, suffixHTML, refKind, slotDefID, allowHunk)
			return
		}
		// Fast path for idiomatic `sds("cert", typed core.ConfigSource { ... })`:
		// all args before the last are Unchanged and single-line, and the last arg is Modified & non-atomic.
		lastIdx := len(ed.Args) - 1
		canInlinePrefix := true
		for i := 0; i < lastIdx; i++ {
			a := ed.Args[i]
			if a == nil || a.Change != elldiff.Unchanged || !isExprSingleLine(a.RightExpr) {
				canInlinePrefix = false
				break
			}
		}
		lastArg := ed.Args[lastIdx]
		if canInlinePrefix && lastArg != nil && lastArg.Change == elldiff.Modified && !isAtomicModifiedExpr(lastArg) {
			var pfx strings.Builder
			pfx.WriteString(prefixHTML)
			r.writeInlineToken(&pfx, &rc.Callee, roleFunction, lineCtx, lc.Span.Start.Line, rc.Span.Start.Line, "", nil, "", "")
			writeEscapedSpan(&pfx, "tok-punct", "(")
			for i := 0; i < lastIdx; i++ {
				argRef := strRefNone
				if i == 0 && rc.Callee.Raw == "sds" {
					argRef = strRefSecret
				}
				la, lb := exprStartLines(ed.Args[i].LeftExpr, ed.Args[i].RightExpr)
				r.writeInlineExpr(&pfx, ed.Args[i].RightExpr, lineCtx, la, lb, argRef)
				writeEscapedSpan(&pfx, "tok-punct", ",")
				pfx.WriteByte(' ')
			}
			lastRef := strRefNone
			if lastIdx == 0 && rc.Callee.Raw == "sds" {
				lastRef = strRefSecret
			}
			callSuffix := `<span class="tok-punct">)</span>` + suffixHTML
			r.renderModifiedExpr(lastArg, indent, pfx.String(), callSuffix, lastRef, slotDefID, allowHunk)
			return
		}

		// General multi-arg modified CallExpr: fold on `callee(` ... `)`.
		var hdr strings.Builder
		hdr.WriteString(prefixHTML)
		r.writeInlineToken(&hdr, &rc.Callee, roleFunction, lineCtx, lc.Span.Start.Line, rc.Span.Start.Line, "", nil, "", "")
		r.writeFoldWrap(
			lineCtx,
			lc.Span.Start.Line, rc.Span.Start.Line,
			lc.RParen.Span.End.Line, rc.RParen.Span.End.Line,
			indent,
			hdr.String(),
			"(", ")",
			suffixHTML,
			slotDefID,
			nil,
			lineCtx,
			lineCtx,
			func() {
				for i, arg := range ed.Args {
					argRef := strRefNone
					if i == 0 && rc.Callee.Raw == "sds" {
						argRef = strRefSecret
					}
					comma := ""
					if i < len(ed.Args)-1 {
						comma = `<span class="tok-punct">,</span>`
					}
					r.renderExprDiffElement(arg, indent+1, argRef, allowHunk, comma)
				}
			},
		)

	default:
		r.emitAtomicModifiedExpr(ed, indent, prefixHTML, suffixHTML, refKind, slotDefID, allowHunk)
	}
}

func (r *diffHTMLRenderer) emitAtomicModifiedExpr(
	ed *elldiff.ExprDiff,
	indent int,
	prefixHTML, suffixHTML string,
	refKind stringRefKind,
	slotDefID string,
	allowHunk bool,
) {
	if ed.LeftExpr != nil {
		r.renderCSTExpr(ed.LeftExpr, nil, lineRemoved, ed.LeftExpr.NodeSpan().Start.Line, 0, 0, false, indent, prefixHTML, suffixHTML, refKind, "", false)
	}
	if ed.RightExpr != nil {
		r.renderCSTExpr(ed.RightExpr, nil, lineAdded, 0, ed.RightExpr.NodeSpan().Start.Line, 0, false, indent, prefixHTML, suffixHTML, refKind, slotDefID, false)
	}
}

func (r *diffHTMLRenderer) renderExprDiffElement(ed *elldiff.ExprDiff, indent int, refKind stringRefKind, allowHunk bool, suffixHTML string) {
	if ed == nil {
		return
	}
	switch ed.Change {
	case elldiff.Unchanged:
		r.openNodeDiv(elldiff.Unchanged, false, "")
		auth := ed.RightExpr
		if auth == nil {
			auth = ed.LeftExpr
		}
		lineOff, hasOff := computeLineOffset(ed.LeftExpr, ed.RightExpr)
		la, lb := exprStartLines(ed.LeftExpr, ed.RightExpr)
		r.renderCSTExpr(auth, ed.LeftExpr, lineCtx, la, lb, lineOff, hasOff, indent, "", suffixHTML, refKind, "", false)
		r.closeNodeDiv()
	case elldiff.Removed:
		r.openNodeDiv(elldiff.Removed, allowHunk, "")
		la, _ := exprStartLines(ed.LeftExpr, nil)
		r.renderCSTExpr(ed.LeftExpr, nil, lineRemoved, la, 0, 0, false, indent, "", suffixHTML, refKind, "", false)
		r.closeNodeDiv()
	case elldiff.Added:
		r.openNodeDiv(elldiff.Added, allowHunk, "")
		_, lb := exprStartLines(nil, ed.RightExpr)
		r.renderCSTExpr(ed.RightExpr, nil, lineAdded, 0, lb, 0, false, indent, "", suffixHTML, refKind, "", false)
		r.closeNodeDiv()
	case elldiff.Modified:
		atomic := isAtomicModifiedExpr(ed)
		r.openNodeDiv(elldiff.Modified, allowHunk && atomic, "")
		if atomic {
			r.emitAtomicModifiedExpr(ed, indent, "", suffixHTML, refKind, "", false)
		} else {
			r.renderModifiedExpr(ed, indent, "", suffixHTML, refKind, "", allowHunk)
		}
		r.closeNodeDiv()
	}
}

func (r *diffHTMLRenderer) renderObjectEntryDiff(ent *elldiff.ObjectEntryDiff, indent int, allowHunk bool, suffixHTML string) {
	if ent == nil {
		return
	}
	switch ent.Change {
	case elldiff.Unchanged:
		r.openNodeDiv(elldiff.Unchanged, false, "")
		auth := ent.RightEntry
		if auth == nil {
			auth = ent.LeftEntry
		}
		lineOff, hasOff := computeLineOffset(ent.LeftEntry, ent.RightEntry)
		la, lb := entryStartLines(ent.LeftEntry, ent.RightEntry)
		r.renderCSTObjectEntry(auth, ent.LeftEntry, lineCtx, la, lb, lineOff, hasOff, indent, suffixHTML)
		r.closeNodeDiv()
	case elldiff.Removed:
		r.openNodeDiv(elldiff.Removed, allowHunk, "")
		la, _ := entryStartLines(ent.LeftEntry, nil)
		r.renderCSTObjectEntry(ent.LeftEntry, nil, lineRemoved, la, 0, 0, false, indent, suffixHTML)
		r.closeNodeDiv()
	case elldiff.Added:
		r.openNodeDiv(elldiff.Added, allowHunk, "")
		_, lb := entryStartLines(nil, ent.RightEntry)
		r.renderCSTObjectEntry(ent.RightEntry, nil, lineAdded, 0, lb, 0, false, indent, suffixHTML)
		r.closeNodeDiv()
	case elldiff.Modified:
		if ent.LeftEntry == nil || ent.RightEntry == nil {
			r.openNodeDiv(elldiff.Modified, allowHunk, "")
			if ent.LeftEntry != nil {
				r.renderCSTObjectEntry(ent.LeftEntry, nil, lineRemoved, ent.LeftEntry.Span.Start.Line, 0, 0, false, indent, suffixHTML)
			}
			if ent.RightEntry != nil {
				r.renderCSTObjectEntry(ent.RightEntry, nil, lineAdded, 0, ent.RightEntry.Span.Start.Line, 0, false, indent, suffixHTML)
			}
			r.closeNodeDiv()
			return
		}
		vd := ent.ValueDiff
		if isAtomicModifiedExpr(vd) {
			r.openNodeDiv(elldiff.Modified, allowHunk, "")
			r.renderCSTObjectEntry(ent.LeftEntry, nil, lineRemoved, ent.LeftEntry.Span.Start.Line, 0, 0, false, indent, suffixHTML)
			r.renderCSTObjectEntry(ent.RightEntry, nil, lineAdded, 0, ent.RightEntry.Span.Start.Line, 0, false, indent, suffixHTML)
			r.closeNodeDiv()
			return
		}
		r.openNodeDiv(elldiff.Modified, false, "")
		var pfx strings.Builder
		r.writeInlineToken(&pfx, &ent.RightEntry.Key, roleKey, lineCtx, ent.LeftEntry.Span.Start.Line, ent.RightEntry.Span.Start.Line, "", nil, "", "")
		pfx.WriteByte(' ')
		writeEscapedSpan(&pfx, "tok-punct", "=")
		pfx.WriteByte(' ')
		prevKey := r.attrKey
		r.attrKey = ent.RightEntry.KeyName()
		r.renderModifiedExpr(vd, indent, pfx.String(), suffixHTML, refKindForAttrKey(ent.RightEntry.KeyName()), "", allowHunk)
		r.attrKey = prevKey
		r.closeNodeDiv()
	}
}

// =============================================================================
// Authoritative CST Subtree Rendering (Unchanged / Added / Removed)
// =============================================================================

func (r *diffHTMLRenderer) childLinesFor(node syntax.Node, lk lineKind, lineOff int, hasOff bool) (int, int) {
	if node == nil {
		return 0, 0
	}
	l := node.NodeSpan().Start.Line
	switch lk {
	case lineRemoved:
		return l, 0
	case lineAdded:
		return 0, l
	default:
		if hasOff && l > 0 && l+lineOff > 0 {
			return l + lineOff, l
		}
		return 0, l
	}
}

func (r *diffHTMLRenderer) closeLinesFor(node syntax.Node, leftPeer syntax.Node, closeTok syntax.Token, lk lineKind, lineOff int, hasOff bool) (int, int) {
	endLine := closeTok.Span.End.Line
	if endLine == 0 && node != nil {
		endLine = node.NodeSpan().End.Line
	}
	switch lk {
	case lineRemoved:
		return endLine, 0
	case lineAdded:
		return 0, endLine
	default:
		la := 0
		if leftPeer != nil && leftPeer.NodeSpan().End.Line > 0 {
			la = leftPeer.NodeSpan().End.Line
		} else if hasOff && endLine > 0 && endLine+lineOff > 0 {
			la = endLine + lineOff
		}
		return la, endLine
	}
}

func (r *diffHTMLRenderer) renderCSTItem(
	item syntax.Item,
	leftPeer syntax.Item,
	lk lineKind,
	lineA, lineB int,
	lineOff int,
	hasOff bool,
	depth int,
	indent int,
	def *diffDef,
	suffixHTML string,
) {
	if item == nil {
		return
	}
	switch it := item.(type) {
	case *syntax.Attribute:
		if def == nil {
			def = r.syms.attrDef[it]
		}
		defID := r.claimDefID(def)
		anchorID := defID
		if anchorID == "" {
			anchorID = r.claimID(r.dfAnchors.lookupAttr(it))
		}
		prevKey := r.attrKey
		r.attrKey = it.KeyName()
		r.renderCSTAttribute(it, leftPeer, lk, lineA, lineB, lineOff, hasOff, depth, indent, anchorID, defID, suffixHTML)
		r.attrKey = prevKey

	case *syntax.LetDecl:
		if def == nil {
			def = r.syms.letDef[it]
		}
		defID := r.claimDefID(def)
		pushed := false
		if name := it.VarName(); name != "" {
			r.ctxStack = append(r.ctxStack, "%let $"+name)
			pushed = true
		}
		r.renderCSTLetDecl(it, leftPeer, lk, lineA, lineB, lineOff, hasOff, indent, defID, defID, suffixHTML)
		if pushed {
			r.ctxStack = r.ctxStack[:len(r.ctxStack)-1]
		}

	case *syntax.Block:
		if def == nil {
			def = r.syms.blockDef[it]
		}
		r.renderCSTBlock(it, leftPeer, lk, lineA, lineB, lineOff, hasOff, depth, indent, def, suffixHTML)

	case *syntax.BadItem:
		var sb strings.Builder
		for i := range it.Tokens {
			if i > 0 {
				sb.WriteByte(' ')
			}
			r.writeInlineToken(&sb, &it.Tokens[i], roleError, lk, lineA, lineB, "", nil, "", "")
		}
		sb.WriteString(suffixHTML)
		r.emitSimpleLine(lk, lineA, lineB, indent, sb.String(), "", false)
	}
}

func (r *diffHTMLRenderer) renderCSTAttribute(
	attr *syntax.Attribute,
	leftPeer syntax.Item,
	lk lineKind,
	lineA, lineB int,
	lineOff int,
	hasOff bool,
	depth int,
	indent int,
	defID, slotDefID string,
	suffixHTML string,
) {
	var leftVal syntax.Expr
	if la, ok := leftPeer.(*syntax.Attribute); ok {
		leftVal = la.Value
	}
	var pfx strings.Builder
	r.writeInlineToken(&pfx, &attr.Key, roleKey, lk, lineA, lineB, defID, nil, "", "")
	pfx.WriteByte(' ')
	writeEscapedSpan(&pfx, "tok-punct", "=")
	pfx.WriteByte(' ')

	refKind := refKindForAttrKey(attr.KeyName())
	if refKind == strRefNone && r.inStringValType && attr.KeyName() == "value" {
		refKind = strRefFilterChain
	}
	r.renderCSTExpr(attr.Value, leftVal, lk, lineA, lineB, lineOff, hasOff, indent, pfx.String(), suffixHTML, refKind, slotDefID, false)
}

func (r *diffHTMLRenderer) renderCSTLetDecl(
	ld *syntax.LetDecl,
	leftPeer syntax.Item,
	lk lineKind,
	lineA, lineB int,
	lineOff int,
	hasOff bool,
	indent int,
	defID, slotDefID string,
	suffixHTML string,
) {
	var pfx strings.Builder
	r.writeInlineToken(&pfx, &ld.Directive, roleDirective, lk, lineA, lineB, defID, nil, "", "")
	pfx.WriteByte(' ')
	r.writeInlineToken(&pfx, &ld.Name, roleVarRef, lk, lineA, lineB, "", nil, "", "")
	pfx.WriteByte(' ')
	writeEscapedSpan(&pfx, "tok-punct", "=")
	pfx.WriteByte(' ')

	var leftVal syntax.Expr
	if ll, ok := leftPeer.(*syntax.LetDecl); ok {
		leftVal = ll.Value
	}
	prevKey := r.attrKey
	r.attrKey = ""
	r.renderCSTExpr(ld.Value, leftVal, lk, lineA, lineB, lineOff, hasOff, indent, pfx.String(), suffixHTML, strRefNone, slotDefID, false)
	r.attrKey = prevKey
}

func (r *diffHTMLRenderer) renderCSTBlock(
	blk *syntax.Block,
	leftPeer syntax.Item,
	lk lineKind,
	lineA, lineB int,
	lineOff int,
	hasOff bool,
	depth int,
	indent int,
	def *diffDef,
	suffixHTML string,
) {
	defID := r.claimDefID(def)
	anchorID := defID
	if anchorID == "" {
		anchorID = r.claimID(r.dfAnchors.lookupBlock(blk))
	}

	// Block with $var body reference (single line)
	if !blk.BodyRef.IsZero() {
		var sb strings.Builder
		r.writeBlockHeader(&sb, blk, lk, lineA, lineB, depth, anchorID)
		sb.WriteByte(' ')
		varName := syntax.VarName(blk.BodyRef)
		target := r.syms.lookupTarget("let", varName, lk.refChange())
		snip := blk.Type.Raw + " " + blk.BodyRef.Raw
		if first := firstBlockLabel(blk); first != "" {
			snip = blk.Type.Raw + " " + strconv.Quote(first) + " " + blk.BodyRef.Raw
		}
		r.writeInlineToken(&sb, &blk.BodyRef, roleVarRef, lk, lineA, lineB, "", target, "Jump to %let $"+varName, snip)
		sb.WriteString(suffixHTML)
		r.emitSimpleLine(lk, lineA, lineB, indent, sb.String(), defID, false)
		return
	}

	// Empty block `{}` (single line)
	if len(blk.Items) == 0 {
		var sb strings.Builder
		r.writeBlockHeader(&sb, blk, lk, lineA, lineB, depth, anchorID)
		sb.WriteString(` <span class="tok-punct">{}</span>`)
		sb.WriteString(suffixHTML)
		r.emitSimpleLine(lk, lineA, lineB, indent, sb.String(), defID, false)
		return
	}

	var hdr strings.Builder
	r.writeBlockHeader(&hdr, blk, lk, lineA, lineB, depth, anchorID)
	hdr.WriteByte(' ')

	pushed := false
	if first := firstBlockLabel(blk); first != "" {
		r.ctxStack = append(r.ctxStack, blk.Type.Raw+" "+strconv.Quote(first))
		pushed = true
	} else if depth == 0 && blk.Type.Raw != "" {
		r.ctxStack = append(r.ctxStack, blk.Type.Raw)
		pushed = true
	}
	prevWeighted := r.inWeightedClus
	if blk.Type.Raw == "weighted_clusters" {
		r.inWeightedClus = true
	}

	closeLA, closeLB := r.closeLinesFor(blk, leftPeer, blk.RBrace, lk, lineOff, hasOff)
	r.writeFoldWrap(
		lk,
		lineA, lineB,
		closeLA, closeLB,
		indent,
		hdr.String(),
		"{", "}",
		suffixHTML,
		defID,
		nil,
		lk,
		lk,
		func() {
			for _, child := range blk.Items {
				r.emitLeadingComments(child, child, lk, lineOff, hasOff, indent+1, false)
				cla, clb := r.childLinesFor(child, lk, lineOff, hasOff)
				r.renderCSTItem(child, nil, lk, cla, clb, lineOff, hasOff, depth+1, indent+1, nil, "")
			}
		},
	)

	r.inWeightedClus = prevWeighted
	if pushed {
		r.ctxStack = r.ctxStack[:len(r.ctxStack)-1]
	}
}

func (r *diffHTMLRenderer) renderCSTObjectEntry(
	ent *syntax.ObjectEntry,
	leftPeer *syntax.ObjectEntry,
	lk lineKind,
	lineA, lineB int,
	lineOff int,
	hasOff bool,
	indent int,
	suffixHTML string,
) {
	if ent == nil {
		return
	}
	var leftVal syntax.Expr
	if leftPeer != nil {
		leftVal = leftPeer.Value
	}
	var pfx strings.Builder
	entID := r.claimID(r.dfAnchors.lookupEntry(ent))
	r.writeInlineToken(&pfx, &ent.Key, roleKey, lk, lineA, lineB, entID, nil, "", "")
	pfx.WriteByte(' ')
	writeEscapedSpan(&pfx, "tok-punct", "=")
	pfx.WriteByte(' ')
	prevKey := r.attrKey
	r.attrKey = ent.KeyName()
	r.renderCSTExpr(ent.Value, leftVal, lk, lineA, lineB, lineOff, hasOff, indent, pfx.String(), suffixHTML, refKindForAttrKey(ent.KeyName()), "", false)
	r.attrKey = prevKey
}

func (r *diffHTMLRenderer) writeInlineBlockHeader(b *strings.Builder, e *syntax.InlineBlockExpr, lk lineKind, lineA, lineB int) {
	r.writeInlineToken(b, &e.Type, roleKeyword, lk, lineA, lineB, "", nil, "", "")
	for i := range e.Labels {
		b.WriteByte(' ')
		r.writeInlineToken(b, &e.Labels[i], roleTypeName, lk, lineA, lineB, "", nil, "", "")
	}
}

// renderCSTExpr renders any CST expression, emitting either a single .diff-line
// or a multi-line .fold-wrap / per-line split structure.
func (r *diffHTMLRenderer) renderCSTExpr(
	expr syntax.Expr,
	leftPeer syntax.Expr,
	lk lineKind,
	lineA, lineB int,
	lineOff int,
	hasOff bool,
	indent int,
	prefixHTML, suffixHTML string,
	refKind stringRefKind,
	slotDefID string,
	hunk bool,
) {
	if expr == nil {
		r.emitSimpleLine(lk, lineA, lineB, indent, prefixHTML+suffixHTML, slotDefID, hunk)
		return
	}

	// Single-line fast path:
	if isExprSingleLine(expr) {
		var sb strings.Builder
		sb.WriteString(prefixHTML)
		r.writeInlineExpr(&sb, expr, lk, lineA, lineB, refKind)
		sb.WriteString(suffixHTML)
		r.emitSimpleLine(lk, lineA, lineB, indent, sb.String(), slotDefID, hunk)
		return
	}

	switch e := expr.(type) {
	case *syntax.LiteralExpr:
		// Multi-line raw string literal: split on \n so every line has accurate dual line numbers & sign gutter.
		litDoc := r.docSess.Lookup(&e.Token).Single
		parts := strings.Split(e.Token.Raw, "\n")
		for i, part := range parts {
			la, lb := 0, 0
			if lineA > 0 {
				la = lineA + i
			}
			if lineB > 0 {
				lb = lineB + i
			}
			var sb strings.Builder
			lineIndent := 0
			if i == 0 {
				lineIndent = indent
				sb.WriteString(prefixHTML)
			}
			r.writeEscapedSpanWithDoc(&sb, "tok-string", part, litDoc)
			slot := ""
			if i == len(parts)-1 {
				sb.WriteString(suffixHTML)
				slot = slotDefID
			}
			r.emitSimpleLine(lk, la, lb, lineIndent, sb.String(), slot, hunk && i == 0)
		}

	case *syntax.ConcatStringExpr:
		closeLA, closeLB := r.closeLinesFor(e, leftPeer, e.RParen, lk, lineOff, hasOff)
		r.writeFoldWrap(
			lk,
			lineA, lineB,
			closeLA, closeLB,
			indent,
			prefixHTML,
			"(", ")",
			suffixHTML,
			slotDefID,
			nil,
			lk,
			lk,
			func() {
				for i := range e.Parts {
					part := &e.Parts[i]
					partDoc := r.docSess.Lookup(part).Single
					pla, plb := 0, 0
					if lk == lineRemoved {
						pla = part.Span.Start.Line
					} else if lk == lineAdded {
						plb = part.Span.Start.Line
					} else {
						plb = part.Span.Start.Line
						if hasOff && plb > 0 && plb+lineOff > 0 {
							pla = plb + lineOff
						}
					}
					if !strings.ContainsRune(part.Raw, '\n') {
						var sb strings.Builder
						r.writeEscapedSpanWithDoc(&sb, "tok-string", part.Raw, partDoc)
						r.emitSimpleLine(lk, pla, plb, indent+1, sb.String(), "", false)
					} else {
						sub := strings.Split(part.Raw, "\n")
						for j, s := range sub {
							sla, slb := 0, 0
							if pla > 0 {
								sla = pla + j
							}
							if plb > 0 {
								slb = plb + j
							}
							var sb strings.Builder
							r.writeEscapedSpanWithDoc(&sb, "tok-string", s, partDoc)
							ind := 0
							if j == 0 {
								ind = indent + 1
							}
							r.emitSimpleLine(lk, sla, slb, ind, sb.String(), "", false)
						}
					}
				}
			},
		)

	case *syntax.ListExpr:
		closeLA, closeLB := r.closeLinesFor(e, leftPeer, e.RBracket, lk, lineOff, hasOff)
		r.writeFoldWrap(
			lk,
			lineA, lineB,
			closeLA, closeLB,
			indent,
			prefixHTML,
			"[", "]",
			suffixHTML,
			slotDefID,
			nil,
			lk,
			lk,
			func() {
				for i, el := range e.Elements {
					ela, elb := r.childLinesFor(el, lk, lineOff, hasOff)
					comma := ""
					if i < len(e.Elements)-1 {
						comma = `<span class="tok-punct">,</span>`
					}
					r.renderCSTExpr(el, nil, lk, ela, elb, lineOff, hasOff, indent+1, "", comma, refKind, "", false)
				}
			},
		)

	case *syntax.ObjectExpr:
		closeLA, closeLB := r.closeLinesFor(e, leftPeer, e.RBrace, lk, lineOff, hasOff)
		r.writeFoldWrap(
			lk,
			lineA, lineB,
			closeLA, closeLB,
			indent,
			prefixHTML,
			"{", "}",
			suffixHTML,
			slotDefID,
			nil,
			lk,
			lk,
			func() {
				for i := range e.Entries {
					ent := &e.Entries[i]
					ela, elb := r.childLinesFor(ent, lk, lineOff, hasOff)
					comma := ""
					if i < len(e.Entries)-1 {
						comma = `<span class="tok-punct">,</span>`
					}
					r.renderCSTObjectEntry(ent, nil, lk, ela, elb, lineOff, hasOff, indent+1, comma)
				}
			},
		)

	case *syntax.BlockBodyExpr:
		closeLA, closeLB := r.closeLinesFor(e, leftPeer, e.RBrace, lk, lineOff, hasOff)
		r.writeFoldWrap(
			lk,
			lineA, lineB,
			closeLA, closeLB,
			indent,
			prefixHTML,
			"{", "}",
			suffixHTML,
			slotDefID,
			nil,
			lk,
			lk,
			func() {
				for _, child := range e.Items {
					r.emitLeadingComments(child, child, lk, lineOff, hasOff, indent+1, false)
					cla, clb := r.childLinesFor(child, lk, lineOff, hasOff)
					r.renderCSTItem(child, nil, lk, cla, clb, lineOff, hasOff, 1, indent+1, nil, "")
				}
			},
		)

	case *syntax.InlineBlockExpr:
		var hdr strings.Builder
		hdr.WriteString(prefixHTML)
		r.writeInlineBlockHeader(&hdr, e, lk, lineA, lineB)
		hdr.WriteByte(' ')

		prevStrVal := r.inStringValType
		if isStringValueInline(e, r.aliasesFor(lk)) {
			r.inStringValType = true
		}

		closeLA, closeLB := r.closeLinesFor(e, leftPeer, e.RBrace, lk, lineOff, hasOff)
		r.writeFoldWrap(
			lk,
			lineA, lineB,
			closeLA, closeLB,
			indent,
			hdr.String(),
			"{", "}",
			suffixHTML,
			slotDefID,
			nil,
			lk,
			lk,
			func() {
				for _, child := range e.Items {
					r.emitLeadingComments(child, child, lk, lineOff, hasOff, indent+1, false)
					cla, clb := r.childLinesFor(child, lk, lineOff, hasOff)
					r.renderCSTItem(child, nil, lk, cla, clb, lineOff, hasOff, 1, indent+1, nil, "")
				}
			},
		)
		r.inStringValType = prevStrVal

	case *syntax.CallExpr:
		// If all args before the last are single-line and the last arg is multi-line (e.g. sds("cert", typed ... { ... })),
		// pass `callee(args..., ` as prefix and `)` + suffixHTML onto the last arg's fold-close!
		lastIdx := len(e.Args) - 1
		canInlinePrefix := lastIdx >= 0
		for i := 0; i < lastIdx; i++ {
			if !isExprSingleLine(e.Args[i]) {
				canInlinePrefix = false
				break
			}
		}
		if canInlinePrefix {
			var pfx strings.Builder
			pfx.WriteString(prefixHTML)
			r.writeInlineToken(&pfx, &e.Callee, roleFunction, lk, lineA, lineB, "", nil, "", "")
			writeEscapedSpan(&pfx, "tok-punct", "(")
			for i := 0; i < lastIdx; i++ {
				argRef := strRefNone
				if i == 0 && e.Callee.Raw == "sds" {
					argRef = strRefSecret
				}
				r.writeInlineExpr(&pfx, e.Args[i], lk, lineA, lineB, argRef)
				writeEscapedSpan(&pfx, "tok-punct", ",")
				pfx.WriteByte(' ')
			}
			lastRef := strRefNone
			if lastIdx == 0 && e.Callee.Raw == "sds" {
				lastRef = strRefSecret
			}
			var leftLast syntax.Expr
			if lc, ok := leftPeer.(*syntax.CallExpr); ok && len(lc.Args) == len(e.Args) {
				leftLast = lc.Args[lastIdx]
			}
			callSuffix := `<span class="tok-punct">)</span>` + suffixHTML
			r.renderCSTExpr(e.Args[lastIdx], leftLast, lk, lineA, lineB, lineOff, hasOff, indent, pfx.String(), callSuffix, lastRef, slotDefID, hunk)
			return
		}

		// General multi-line CallExpr: fold on `callee(` ... `)`.
		var hdr strings.Builder
		hdr.WriteString(prefixHTML)
		r.writeInlineToken(&hdr, &e.Callee, roleFunction, lk, lineA, lineB, "", nil, "", "")
		closeLA, closeLB := r.closeLinesFor(e, leftPeer, e.RParen, lk, lineOff, hasOff)
		r.writeFoldWrap(
			lk,
			lineA, lineB,
			closeLA, closeLB,
			indent,
			hdr.String(),
			"(", ")",
			suffixHTML,
			slotDefID,
			nil,
			lk,
			lk,
			func() {
				for i, arg := range e.Args {
					argRef := strRefNone
					if i == 0 && e.Callee.Raw == "sds" {
						argRef = strRefSecret
					}
					ala, alb := r.childLinesFor(arg, lk, lineOff, hasOff)
					comma := ""
					if i < len(e.Args)-1 {
						comma = `<span class="tok-punct">,</span>`
					}
					r.renderCSTExpr(arg, nil, lk, ala, alb, lineOff, hasOff, indent+1, "", comma, argRef, "", false)
				}
			},
		)

	default:
		var sb strings.Builder
		sb.WriteString(prefixHTML)
		r.writeInlineExpr(&sb, expr, lk, lineA, lineB, refKind)
		sb.WriteString(suffixHTML)
		r.emitSimpleLine(lk, lineA, lineB, indent, sb.String(), slotDefID, hunk)
	}
}

func (r *diffHTMLRenderer) writeInlineExpr(b *strings.Builder, expr syntax.Expr, lk lineKind, lineA, lineB int, refKind stringRefKind) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *syntax.LiteralExpr:
		switch e.Kind {
		case syntax.LiteralString:
			var target *diffDef
			var refTitle, refSnippet string
			if refKind != strRefNone {
				if kind := diffDefKindForStringRef(refKind); kind != "" {
					target = r.syms.lookupTarget(kind, e.StrVal, lk.refChange())
					if target != nil {
						refTitle = "Jump to definition of " + e.StrVal
						if refKind == strRefSecret {
							refSnippet = "sds(" + e.Token.Raw + ")"
						} else if r.attrKey != "" {
							refSnippet = r.attrKey + " = " + e.Token.Raw
						} else {
							refSnippet = e.Token.Raw
						}
					}
				}
			}
			r.writeInlineToken(b, &e.Token, roleString, lk, lineA, lineB, "", target, refTitle, refSnippet)
		case syntax.LiteralInt, syntax.LiteralFloat:
			r.writeInlineToken(b, &e.Token, roleNumber, lk, lineA, lineB, "", nil, "", "")
		case syntax.LiteralBool, syntax.LiteralNull:
			r.writeInlineToken(b, &e.Token, roleBoolNull, lk, lineA, lineB, "", nil, "", "")
		default:
			r.writeInlineToken(b, &e.Token, roleNone, lk, lineA, lineB, "", nil, "", "")
		}

	case *syntax.ConcatStringExpr:
		writeEscapedSpan(b, "tok-punct", "(")
		for i := range e.Parts {
			if i > 0 {
				b.WriteByte(' ')
			}
			r.writeInlineToken(b, &e.Parts[i], roleString, lk, lineA, lineB, "", nil, "", "")
		}
		writeEscapedSpan(b, "tok-punct", ")")

	case *syntax.VarRefExpr:
		varName := e.VarName()
		target := r.syms.lookupTarget("let", varName, lk.refChange())
		snip := e.Token.Raw
		if r.attrKey != "" {
			snip = r.attrKey + " = " + e.Token.Raw
		}
		r.writeInlineToken(b, &e.Token, roleVarRef, lk, lineA, lineB, "", target, "Jump to %let $"+varName, snip)

	case *syntax.IdentExpr:
		r.writeInlineToken(b, &e.Token, roleEnum, lk, lineA, lineB, "", nil, "", "")

	case *syntax.DurationExpr:
		r.writeInlineToken(b, &e.Token, roleUnitLiteral, lk, lineA, lineB, "", nil, "", "")

	case *syntax.ByteSizeExpr:
		r.writeInlineToken(b, &e.Token, roleUnitLiteral, lk, lineA, lineB, "", nil, "", "")

	case *syntax.ListExpr:
		writeEscapedSpan(b, "tok-punct", "[")
		for i, el := range e.Elements {
			if i > 0 {
				writeEscapedSpan(b, "tok-punct", ",")
				b.WriteByte(' ')
			}
			r.writeInlineExpr(b, el, lk, lineA, lineB, refKind)
		}
		writeEscapedSpan(b, "tok-punct", "]")

	case *syntax.ObjectExpr:
		if len(e.Entries) == 0 {
			writeEscapedSpan(b, "tok-punct", "{}")
			return
		}
		writeEscapedSpan(b, "tok-punct", "{")
		b.WriteByte(' ')
		for i := range e.Entries {
			if i > 0 {
				writeEscapedSpan(b, "tok-punct", ",")
				b.WriteByte(' ')
			}
			ent := &e.Entries[i]
			entID := r.claimID(r.dfAnchors.lookupEntry(ent))
			r.writeInlineToken(b, &ent.Key, roleKey, lk, lineA, lineB, entID, nil, "", "")
			b.WriteByte(' ')
			writeEscapedSpan(b, "tok-punct", "=")
			b.WriteByte(' ')
			prevKey := r.attrKey
			r.attrKey = ent.KeyName()
			r.writeInlineExpr(b, ent.Value, lk, lineA, lineB, refKindForAttrKey(ent.KeyName()))
			r.attrKey = prevKey
		}
		b.WriteByte(' ')
		writeEscapedSpan(b, "tok-punct", "}")

	case *syntax.BlockBodyExpr:
		writeEscapedSpan(b, "tok-punct", "{}")

	case *syntax.InlineBlockExpr:
		r.writeInlineBlockHeader(b, e, lk, lineA, lineB)
		if !e.BodyRef.IsZero() {
			b.WriteByte(' ')
			varName := syntax.VarName(e.BodyRef)
			target := r.syms.lookupTarget("let", varName, lk.refChange())
			snip := e.Type.Raw + " " + e.BodyRef.Raw
			if r.attrKey != "" {
				snip = r.attrKey + " = " + e.Type.Raw + " … " + e.BodyRef.Raw
			}
			r.writeInlineToken(b, &e.BodyRef, roleVarRef, lk, lineA, lineB, "", target, "Jump to %let $"+varName, snip)
			return
		}
		b.WriteByte(' ')
		writeEscapedSpan(b, "tok-punct", "{}")

	case *syntax.CallExpr:
		r.writeInlineToken(b, &e.Callee, roleFunction, lk, lineA, lineB, "", nil, "", "")
		writeEscapedSpan(b, "tok-punct", "(")
		for i, arg := range e.Args {
			if i > 0 {
				writeEscapedSpan(b, "tok-punct", ",")
				b.WriteByte(' ')
			}
			argRef := strRefNone
			if i == 0 && e.Callee.Raw == "sds" {
				argRef = strRefSecret
			}
			r.writeInlineExpr(b, arg, lk, lineA, lineB, argRef)
		}
		writeEscapedSpan(b, "tok-punct", ")")

	case *syntax.BadExpr:
		for i := range e.Tokens {
			if i > 0 {
				b.WriteByte(' ')
			}
			r.writeInlineToken(b, &e.Tokens[i], roleError, lk, lineA, lineB, "", nil, "", "")
		}
	}
}

// =============================================================================
// Backref Splicing & Formatting
// =============================================================================

func formatBackrefLineLabel(br diffBackref) string {
	switch br.Diff {
	case "removed":
		if br.LineA > 0 {
			return "A:L" + strconv.Itoa(br.LineA)
		}
		return "A"
	case "added":
		if br.LineB > 0 {
			return "B:L" + strconv.Itoa(br.LineB)
		}
		return "B"
	default:
		if br.LineB > 0 {
			return "L" + strconv.Itoa(br.LineB)
		}
		if br.LineA > 0 {
			return "L" + strconv.Itoa(br.LineA)
		}
		return "ref"
	}
}

func spliceDiffBackrefBadges(rawCode string, slots []diffBackrefSlot, syms *diffSymbolIndex) string {
	if len(slots) == 0 || syms == nil {
		return rawCode
	}
	sorted := make([]diffBackrefSlot, len(slots))
	copy(sorted, slots)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].offset < sorted[j].offset
	})
	var out strings.Builder
	out.Grow(len(rawCode) + len(sorted)*120)
	pos := 0
	for _, slot := range sorted {
		if slot.offset < pos || slot.offset > len(rawCode) {
			continue
		}
		refs := syms.backrefs[slot.defID]
		if len(refs) == 0 {
			continue
		}
		out.WriteString(rawCode[pos:slot.offset])
		pos = slot.offset
		if len(refs) == 1 {
			ref := refs[0]
			tip := "1 reference: " + formatBackrefLineLabel(ref)
			if ref.Diff != "unchanged" {
				tip += " (" + ref.Diff + ")"
			}
			if ref.Context != "" {
				tip += " · " + ref.Context
			}
			if ref.Snippet != "" {
				tip += " — " + ref.Snippet
			}
			out.WriteString(`<a class="backref-badge`)
			if ref.Diff == "removed" {
				out.WriteString(` backref-badge-del`)
			} else if ref.Diff == "added" {
				out.WriteString(` backref-badge-add`)
			}
			out.WriteString(`" href="#`)
			out.WriteString(html.EscapeString(ref.RefID))
			out.WriteString(`" data-target="`)
			out.WriteString(html.EscapeString(ref.RefID))
			out.WriteString(`" data-from="`)
			out.WriteString(html.EscapeString(slot.defID))
			out.WriteString(`" data-backrefs-for="`)
			out.WriteString(html.EscapeString(slot.defID))
			out.WriteString(`" title="`)
			out.WriteString(html.EscapeString(tip))
			out.WriteString(`">← 1 ref`)
			if ref.Diff == "removed" {
				out.WriteString(` <span class="br-diff br-diff-del">-</span>`)
			} else if ref.Diff == "added" {
				out.WriteString(` <span class="br-diff br-diff-add">+</span>`)
			}
			out.WriteString(`</a>`)
		} else {
			out.WriteString(`<button class="backref-badge" type="button" data-backrefs-for="`)
			out.WriteString(html.EscapeString(slot.defID))
			out.WriteString(`" aria-haspopup="true" aria-expanded="false" title="Show `)
			out.WriteString(strconv.Itoa(len(refs)))
			out.WriteString(` backreferences">← `)
			out.WriteString(strconv.Itoa(len(refs)))
			out.WriteString(` refs</button>`)
		}
	}
	out.WriteString(rawCode[pos:])
	return out.String()
}

// =============================================================================
// Outline Sidebar & Toolbar Builders
// =============================================================================

func buildDiffOutlineHTML(syms *diffSymbolIndex) string {
	var b strings.Builder
	catOrder := []string{"%type_alias", "%let", "bootstrap", "listener", "filter_chain", "route_config", "cluster", "endpoints", "secret"}
	byCat := make(map[string][]diffOutlineEntry)
	for _, ent := range syms.outline {
		byCat[ent.category] = append(byCat[ent.category], ent)
	}
	for _, cat := range catOrder {
		entries := byCat[cat]
		if len(entries) == 0 {
			continue
		}
		b.WriteString(`<div class="outline-group"><div class="outline-heading">`)
		b.WriteString(html.EscapeString(cat))
		b.WriteString(` <span class="outline-count">`)
		b.WriteString(strconv.Itoa(len(entries)))
		b.WriteString(`</span></div>`)
		for _, ent := range entries {
			label := ent.label
			if label == "" {
				label = ent.category
			}
			diffStr := ent.change.String()
			refs := syms.backrefs[ent.anchor]
			b.WriteString(`<div class="outline-entry diff-`)
			b.WriteString(diffStr)
			b.WriteString(`" data-diff="`)
			b.WriteString(diffStr)
			b.WriteString(`" data-label="`)
			b.WriteString(html.EscapeString(strings.ToLower(cat + " " + label)))
			b.WriteString(`"><div class="outline-row">`)
			switch ent.change {
			case elldiff.Removed:
				b.WriteString(`<span class="diff-badge diff-badge-del" title="Removed from A">-</span>`)
			case elldiff.Added:
				b.WriteString(`<span class="diff-badge diff-badge-add" title="Added in B">+</span>`)
			case elldiff.Modified:
				b.WriteString(`<span class="diff-badge diff-badge-mod" title="Modified">~</span>`)
			}
			b.WriteString(`<a class="outline-item" href="#`)
			b.WriteString(html.EscapeString(ent.anchor))
			b.WriteString(`" data-target="`)
			b.WriteString(html.EscapeString(ent.anchor))
			b.WriteString(`"><span class="outline-name">`)
			b.WriteString(html.EscapeString(label))
			b.WriteString(`</span></a>`)
			if ent.change == elldiff.Modified && (ent.deltaRemoved > 0 || ent.deltaAdded > 0 || ent.deltaModified > 0) {
				b.WriteString(`<span class="outline-delta">`)
				if ent.deltaRemoved > 0 {
					b.WriteString(`<span class="delta-del">-`)
					b.WriteString(strconv.Itoa(ent.deltaRemoved))
					b.WriteString(`</span>`)
				}
				if ent.deltaAdded > 0 {
					b.WriteString(`<span class="delta-add">+`)
					b.WriteString(strconv.Itoa(ent.deltaAdded))
					b.WriteString(`</span>`)
				}
				if ent.deltaModified > 0 {
					b.WriteString(`<span class="delta-mod">~`)
					b.WriteString(strconv.Itoa(ent.deltaModified))
					b.WriteString(`</span>`)
				}
				b.WriteString(`</span>`)
			}
			if len(refs) > 0 {
				b.WriteString(`<button class="ref-badge" type="button" data-toggle-refs="`)
				b.WriteString(html.EscapeString(ent.anchor))
				b.WriteString(`" data-refs-for="`)
				b.WriteString(html.EscapeString(ent.anchor))
				b.WriteString(`" aria-expanded="false" title="Toggle `)
				b.WriteString(strconv.Itoa(len(refs)))
				b.WriteString(` backreference`)
				if len(refs) != 1 {
					b.WriteByte('s')
				}
				b.WriteString(`">← `)
				b.WriteString(strconv.Itoa(len(refs)))
				b.WriteString(`</button>`)
			}
			b.WriteString(`</div>`)
			if len(refs) > 0 {
				b.WriteString(`<div class="outline-backrefs" id="refs-list-`)
				b.WriteString(html.EscapeString(ent.anchor))
				b.WriteString(`">`)
				for _, br := range refs {
					b.WriteString(`<a class="backref-item backref-diff-`)
					b.WriteString(html.EscapeString(br.Diff))
					b.WriteString(`" href="#`)
					b.WriteString(html.EscapeString(br.RefID))
					b.WriteString(`" data-target="`)
					b.WriteString(html.EscapeString(br.RefID))
					b.WriteString(`" data-from="`)
					b.WriteString(html.EscapeString(ent.anchor))
					b.WriteString(`">`)
					if br.Diff == "removed" {
						b.WriteString(`<span class="br-diff br-diff-del" title="Removed reference">-</span>`)
					} else if br.Diff == "added" {
						b.WriteString(`<span class="br-diff br-diff-add" title="Added reference">+</span>`)
					}
					b.WriteString(`<span class="backref-line">`)
					b.WriteString(html.EscapeString(formatBackrefLineLabel(br)))
					b.WriteString(`</span><span class="backref-meta">`)
					if br.Context != "" {
						b.WriteString(`<span class="backref-ctx">`)
						b.WriteString(html.EscapeString(br.Context))
						b.WriteString(`</span>`)
					}
					if br.Snippet != "" {
						b.WriteString(`<span class="backref-snip">`)
						b.WriteString(html.EscapeString(br.Snippet))
						b.WriteString(`</span>`)
					}
					b.WriteString(`</span></a>`)
				}
				b.WriteString(`</div>`)
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</div>`)
	}
	return b.String()
}

func buildToolbarStatusHTML(diff *elldiff.DocumentDiff, opts diffHTMLOptions, symCount, linkCount int) string {
	var b strings.Builder
	hasChanges := diff != nil && diff.HasChanges()
	var stats elldiff.DiffStats
	if diff != nil {
		stats = diff.Stats
	}

	writeStatPills := func() {
		b.WriteString(`<span class="stat-pills">`)
		b.WriteString(`<span class="stat-pill stat-del" title="Removed">-`)
		b.WriteString(strconv.Itoa(stats.Removed))
		b.WriteString(`</span>`)
		b.WriteString(`<span class="stat-pill stat-add" title="Added">+`)
		b.WriteString(strconv.Itoa(stats.Added))
		b.WriteString(`</span>`)
		b.WriteString(`<span class="stat-pill stat-mod" title="Modified">~`)
		b.WriteString(strconv.Itoa(stats.Modified))
		b.WriteString(`</span>`)
		b.WriteString(`</span>`)
	}

	switch {
	case opts.XDSReportEquivalent && !hasChanges:
		b.WriteString(`<span class="meta-badge meta-equiv">Equivalent · 0 changes</span>`)
	case opts.XDSReportEquivalent && hasChanges:
		writeStatPills()
		b.WriteString(` <span class="meta-badge meta-equiv" title="Compiled Envoy xDS v3 output is semantically equivalent">xDS equivalent</span>`)
	case !opts.XDSReportEquivalent && hasChanges:
		writeStatPills()
	default: // !opts.XDSReportEquivalent && !hasChanges
		tip := opts.XDSReportSummary
		if tip == "" {
			tip = "Compiled Envoy xDS v3 output differs"
		}
		b.WriteString(`<span class="meta-badge meta-xds-diff" title="`)
		b.WriteString(html.EscapeString(tip))
		b.WriteString(`">0 structural changes · xDS differs</span>`)
	}

	b.WriteString(fmt.Sprintf(` · %d symbols · %d links`, symCount, linkCount))
	return b.String()
}

// =============================================================================
// Standalone HTML Document Assembly
// =============================================================================

func renderHTMLDiff(diff *elldiff.DocumentDiff, opts diffHTMLOptions) string {
	if diff == nil {
		diff = &elldiff.DocumentDiff{
			LeftAliases:  make(map[string]string),
			RightAliases: make(map[string]string),
		}
	}
	leftTitle := opts.LeftTitle
	if leftTitle == "" {
		leftTitle = "A"
	}
	rightTitle := opts.RightTitle
	if rightTitle == "" {
		rightTitle = "B"
	}
	themeName := opts.ThemeName
	if _, ok := lookupViewTheme(themeName); !ok {
		themeName = "dark"
	}

	docs := opts.Docs
	if docs == nil {
		docs, _ = protodocs.Bundled()
	}

	syms := collectDiffSymbols(diff)
	dfGraph, dfAnchors := extractDiffDataflow(diff, syms)
	docSess := newDiffDocSession(diff, docs)
	r := newDiffHTMLRenderer(syms, docSess, dfAnchors)
	r.renderDocument(diff)
	codeHTML := spliceDiffBackrefBadges(r.buf.String(), r.backrefSlots, syms)
	outlineHTML := buildDiffOutlineHTML(syms)
	statusHTML := buildToolbarStatusHTML(diff, opts, len(syms.outline), r.linkCount)

	protoDocsJSONBytes := docSess.MarshalPrunedJSON()
	dataflowJSONBytes := dfGraph.MarshalJSONBytes()

	// Build backreferences JSON payload for the floating popover.
	// encoding/json.Marshal escapes '<', '>', '&' as \u003c/\u003e/\u0026.
	backrefPayload := make(map[string]diffBackrefGroup, len(syms.backrefs))
	for defID, refs := range syms.backrefs {
		if len(refs) == 0 {
			continue
		}
		lbl := defID
		diffStr := "unchanged"
		if d := syms.defByID[defID]; d != nil {
			if d.label != "" {
				lbl = d.label
			}
			diffStr = d.change.String()
		}
		backrefPayload[defID] = diffBackrefGroup{
			Label: lbl,
			Diff:  diffStr,
			Refs:  refs,
		}
	}
	backrefJSONBytes, _ := json.Marshal(backrefPayload)
	if len(backrefJSONBytes) == 0 {
		backrefJSONBytes = []byte("{}")
	}

	// Build theme selector options.
	var themeOpts strings.Builder
	for _, name := range viewThemeOrder {
		themeOpts.WriteString(`<option value="`)
		themeOpts.WriteString(html.EscapeString(name))
		themeOpts.WriteByte('"')
		if name == themeName {
			themeOpts.WriteString(` selected`)
		}
		themeOpts.WriteByte('>')
		themeOpts.WriteString(html.EscapeString(name))
		themeOpts.WriteString(`</option>`)
	}

	lnClass := ""
	if !opts.ShowLineNumbers {
		lnClass = " hide-ln"
	}
	changeNavDisabled := ""
	if r.hunkCount == 0 {
		changeNavDisabled = " disabled"
	}

	emptyBannerMsg := "No structural differences between A and B."
	if !opts.XDSReportEquivalent {
		if opts.XDSReportSummary != "" {
			emptyBannerMsg = "No structural ELL differences, but Envoy xDS differs: " + opts.XDSReportSummary
		} else {
			emptyBannerMsg = "No structural ELL differences, but Envoy xDS differs."
		}
	}

	hasChangesStr := "false"
	if diff.HasChanges() {
		hasChangesStr = "true"
	}

	var doc strings.Builder
	doc.Grow(len(codeHTML) + len(outlineHTML) + 18000)
	doc.WriteString(`<!DOCTYPE html>
<html lang="en" data-theme="`)
	doc.WriteString(html.EscapeString(themeName))
	doc.WriteString(`">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>`)
	doc.WriteString(html.EscapeString(leftTitle))
	doc.WriteString(` → `)
	doc.WriteString(html.EscapeString(rightTitle))
	doc.WriteString(` — ELL Diff</title>
<style>
:root {
  --font-mono: ui-monospace, "SFMono-Regular", Menlo, Monaco, Consolas, "Liberation Mono", monospace;
  --font-ui: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif;
}

/* Themes */
html[data-theme="dark"] {
  --bg: #0f1419; --bg-panel: #151b23; --bg-elev: #1d2633; --border: #283344;
  --fg: #e6edf3; --fg-muted: #8b949e; --accent: #58a6ff; --flash: rgba(88,166,255,0.28);
  --tok-comment: #7d8590; --tok-directive: #ff7edb; --tok-var: #56d4dd;
  --tok-block: #79c0ff; --tok-keyword: #d2a8ff; --tok-label: #f2cc60;
  --tok-type-alias: #d4a373; --tok-type: #ffa657; --tok-key: #9cdcfe;
  --tok-fn: #ffd580; --tok-string: #7ee787; --tok-number: #ff9e64;
  --tok-unit: #ffb86c; --tok-bool: #ff7b72; --tok-enum: #d2a8ff;
  --tok-punct: #8b949e; --tok-error: #ff5555;
  --diff-add-bg: rgba(46,160,67,0.16); --diff-add-border: #3fb950; --diff-add-fg: #3fb950; --diff-add-gutter: rgba(46,160,67,0.28);
  --diff-del-bg: rgba(248,81,73,0.16); --diff-del-border: #f85149; --diff-del-fg: #ff7b72; --diff-del-gutter: rgba(248,81,73,0.28);
  --diff-mod-bg: rgba(163,113,247,0.18); --diff-mod-border: #a371f7; --diff-mod-fg: #d2a8ff;
  --diff-mix-bg: rgba(163,113,247,0.18); --diff-mix-border: #a371f7; --diff-mix-fg: #d2a8ff; --diff-mix-gutter: rgba(163,113,247,0.30);
}
html[data-theme="light"] {
  --bg: #ffffff; --bg-panel: #f6f8fa; --bg-elev: #eaeef2; --border: #d0d7de;
  --fg: #1f2328; --fg-muted: #57606a; --accent: #0969da; --flash: rgba(9,105,218,0.18);
  --tok-comment: #6e7781; --tok-directive: #8250df; --tok-var: #0e7490;
  --tok-block: #0550ae; --tok-keyword: #8250df; --tok-label: #953800;
  --tok-type-alias: #7c4d00; --tok-type: #bc4c00; --tok-key: #0a3069;
  --tok-fn: #9a6700; --tok-string: #116329; --tok-number: #cf222e;
  --tok-unit: #953800; --tok-bool: #a40e26; --tok-enum: #6639ba;
  --tok-punct: #57606a; --tok-error: #cf222e;
  --diff-add-bg: #e6ffec; --diff-add-border: #1a7f37; --diff-add-fg: #116329; --diff-add-gutter: #ccffd8;
  --diff-del-bg: #ffebe9; --diff-del-border: #cf222e; --diff-del-fg: #a40e26; --diff-del-gutter: #ffd7d5;
  --diff-mod-bg: #f5ecff; --diff-mod-border: #8250df; --diff-mod-fg: #6639ba;
  --diff-mix-bg: #f5ecff; --diff-mix-border: #8250df; --diff-mix-fg: #6639ba; --diff-mix-gutter: #e8d5ff;
}
html[data-theme="monokai"] {
  --bg: #272822; --bg-panel: #1e1f1c; --bg-elev: #3e3d32; --border: #49483e;
  --fg: #f8f8f2; --fg-muted: #75715e; --accent: #66d9ef; --flash: rgba(102,217,239,0.25);
  --tok-comment: #75715e; --tok-directive: #f92672; --tok-var: #fd971f;
  --tok-block: #66d9ef; --tok-keyword: #f92672; --tok-label: #a6e22e;
  --tok-type-alias: #66d9ef; --tok-type: #66d9ef; --tok-key: #f8f8f2;
  --tok-fn: #a6e22e; --tok-string: #e6db74; --tok-number: #ae81ff;
  --tok-unit: #ae81ff; --tok-bool: #ae81ff; --tok-enum: #fd971f;
  --tok-punct: #a6a69c; --tok-error: #f92672;
  --diff-add-bg: rgba(166,226,46,0.14); --diff-add-border: #a6e22e; --diff-add-fg: #a6e22e; --diff-add-gutter: rgba(166,226,46,0.24);
  --diff-del-bg: rgba(249,38,114,0.16); --diff-del-border: #f92672; --diff-del-fg: #ff669d; --diff-del-gutter: rgba(249,38,114,0.28);
  --diff-mod-bg: rgba(174,129,255,0.16); --diff-mod-border: #ae81ff; --diff-mod-fg: #c9a8ff;
  --diff-mix-bg: rgba(174,129,255,0.16); --diff-mix-border: #ae81ff; --diff-mix-fg: #c9a8ff; --diff-mix-gutter: rgba(174,129,255,0.28);
}
html[data-theme="nord"] {
  --bg: #2e3440; --bg-panel: #272c36; --bg-elev: #3b4252; --border: #434c5e;
  --fg: #eceff4; --fg-muted: #7b88a1; --accent: #88c0d0; --flash: rgba(136,192,208,0.28);
  --tok-comment: #616e88; --tok-directive: #b48ead; --tok-var: #81a1c1;
  --tok-block: #88c0d0; --tok-keyword: #81a1c1; --tok-label: #ebcb8b;
  --tok-type-alias: #88c0d0; --tok-type: #8fbcbb; --tok-key: #d8dee9;
  --tok-fn: #8fbcbb; --tok-string: #a3be8c; --tok-number: #b48ead;
  --tok-unit: #d08770; --tok-bool: #bf616a; --tok-enum: #b48ead;
  --tok-punct: #81a1c1; --tok-error: #bf616a;
  --diff-add-bg: rgba(163,190,140,0.17); --diff-add-border: #a3be8c; --diff-add-fg: #a3be8c; --diff-add-gutter: rgba(163,190,140,0.28);
  --diff-del-bg: rgba(191,97,106,0.20); --diff-del-border: #bf616a; --diff-del-fg: #d9828b; --diff-del-gutter: rgba(191,97,106,0.32);
  --diff-mod-bg: rgba(180,142,173,0.20); --diff-mod-border: #b48ead; --diff-mod-fg: #d0a9c9;
  --diff-mix-bg: rgba(180,142,173,0.20); --diff-mix-border: #b48ead; --diff-mix-fg: #d0a9c9; --diff-mix-gutter: rgba(180,142,173,0.32);
}
html[data-theme="solarized"] {
  --bg: #002b36; --bg-panel: #073642; --bg-elev: #0c4452; --border: #195363;
  --fg: #93a1a1; --fg-muted: #657b83; --accent: #268bd2; --flash: rgba(38,139,210,0.3);
  --tok-comment: #586e75; --tok-directive: #d33682; --tok-var: #cb4b16;
  --tok-block: #268bd2; --tok-keyword: #859900; --tok-label: #b58900;
  --tok-type-alias: #6c71c4; --tok-type: #b58900; --tok-key: #268bd2;
  --tok-fn: #2aa198; --tok-string: #2aa198; --tok-number: #d33682;
  --tok-unit: #cb4b16; --tok-bool: #dc322f; --tok-enum: #6c71c4;
  --tok-punct: #839496; --tok-error: #dc322f;
  --diff-add-bg: rgba(133,153,0,0.18); --diff-add-border: #859900; --diff-add-fg: #a6be00; --diff-add-gutter: rgba(133,153,0,0.30);
  --diff-del-bg: rgba(220,50,47,0.18); --diff-del-border: #dc322f; --diff-del-fg: #f0605d; --diff-del-gutter: rgba(220,50,47,0.30);
  --diff-mod-bg: rgba(108,113,196,0.22); --diff-mod-border: #6c71c4; --diff-mod-fg: #9ea3f0;
  --diff-mix-bg: rgba(108,113,196,0.22); --diff-mix-border: #6c71c4; --diff-mix-fg: #9ea3f0; --diff-mix-gutter: rgba(108,113,196,0.34);
}
html[data-theme="ansi16"] {
  --bg: #111111; --bg-panel: #1a1a1a; --bg-elev: #262626; --border: #333333;
  --fg: #e5e5e5; --fg-muted: #808080; --accent: #3b8eea; --flash: rgba(59,142,234,0.3);
  --tok-comment: #808080; --tok-directive: #d670d6; --tok-var: #29b8db;
  --tok-block: #3b8eea; --tok-keyword: #d670d6; --tok-label: #e5e510;
  --tok-type-alias: #e5e510; --tok-type: #f5f543; --tok-key: #11a8cd;
  --tok-fn: #f5f543; --tok-string: #23d18b; --tok-number: #bc3fbc;
  --tok-unit: #e5e510; --tok-bool: #f14c4c; --tok-enum: #d670d6;
  --tok-punct: #cccccc; --tok-error: #f14c4c;
  --diff-add-bg: rgba(35,209,139,0.16); --diff-add-border: #23d18b; --diff-add-fg: #23d18b; --diff-add-gutter: rgba(35,209,139,0.28);
  --diff-del-bg: rgba(241,76,76,0.18); --diff-del-border: #f14c4c; --diff-del-fg: #ff6b6b; --diff-del-gutter: rgba(241,76,76,0.30);
  --diff-mod-bg: rgba(188,63,188,0.20); --diff-mod-border: #d670d6; --diff-mod-fg: #e599e5;
  --diff-mix-bg: rgba(188,63,188,0.20); --diff-mix-border: #d670d6; --diff-mix-fg: #e599e5; --diff-mix-gutter: rgba(188,63,188,0.32);
}

* { box-sizing: border-box; }
html, body { margin: 0; padding: 0; height: 100%; background: var(--bg); color: var(--fg); font-family: var(--font-ui); }

.app { display: flex; flex-direction: column; height: 100vh; }

.toolbar {
  display: flex; align-items: center; gap: 8px; flex-wrap: wrap;
  padding: 8px 14px; background: var(--bg-panel); border-bottom: 1px solid var(--border);
  font-size: 13px; flex-shrink: 0;
}
.title { font-family: var(--font-mono); font-weight: 600; color: var(--fg); margin-right: 4px; }
.title-arrow { color: var(--fg-muted); padding: 0 3px; }
.meta { color: var(--fg-muted); font-size: 12px; margin-right: auto; display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
.stat-pills { display: inline-flex; align-items: center; gap: 4px; font-family: var(--font-mono); font-weight: 600; font-size: 11px; }
.stat-pill { padding: 1px 6px; border-radius: 9px; border: 1px solid transparent; }
.stat-del { color: var(--diff-del-fg); background: var(--diff-del-bg); border-color: var(--diff-del-border); }
.stat-add { color: var(--diff-add-fg); background: var(--diff-add-bg); border-color: var(--diff-add-border); }
.stat-mod { color: var(--diff-mod-fg); background: var(--diff-mod-bg); border-color: var(--diff-mod-border); }
.meta-badge { padding: 1px 7px; border-radius: 9px; font-size: 11px; font-weight: 600; border: 1px solid var(--border); }
.meta-equiv { color: var(--diff-add-fg); background: var(--diff-add-bg); border-color: var(--diff-add-border); }
.meta-xds-diff { color: var(--diff-mod-fg); background: var(--diff-mod-bg); border-color: var(--diff-mod-border); }

.mode-group { display: inline-flex; border-radius: 5px; overflow: hidden; border: 1px solid var(--border); }
.mode-group button { border: none; border-radius: 0; padding: 4px 10px; }
.mode-group button + button { border-left: 1px solid var(--border); }
.mode-group button[aria-pressed="true"] {
  background: var(--accent); color: #ffffff; font-weight: 600;
}

.toolbar button, .toolbar select {
  background: var(--bg-elev); color: var(--fg); border: 1px solid var(--border);
  border-radius: 5px; padding: 4px 9px; font-size: 12px; cursor: pointer; font-family: var(--font-ui);
}
.toolbar button:hover:not(:disabled), .toolbar select:hover { border-color: var(--accent); }
.toolbar button:disabled { opacity: 0.4; cursor: default; }

.workspace { display: flex; flex: 1; min-height: 0; overflow: hidden; }

.sidebar {
  width: 300px; flex-shrink: 0; background: var(--bg-panel); border-right: 1px solid var(--border);
  display: flex; flex-direction: column; overflow: hidden;
}
.sidebar.hidden { display: none; }
.sidebar-search { padding: 8px; border-bottom: 1px solid var(--border); }
.sidebar-search input {
  width: 100%; padding: 5px 8px; border-radius: 5px; border: 1px solid var(--border);
  background: var(--bg); color: var(--fg); font-size: 12px; font-family: var(--font-mono);
}
.sidebar-search input:focus { outline: none; border-color: var(--accent); }
.outline-list { overflow-y: auto; padding: 6px 0 24px; flex: 1; }
.outline-group { margin-bottom: 10px; }
.outline-heading {
  padding: 4px 12px; font-size: 11px; font-weight: 700; text-transform: uppercase;
  letter-spacing: 0.04em; color: var(--fg-muted); display: flex; justify-content: space-between;
}
.outline-count { opacity: 0.7; }
.outline-row {
  display: flex; align-items: center; gap: 4px; padding: 0 8px 0 6px;
  border-left: 3px solid transparent;
}
.outline-row:hover { background: var(--bg-elev); border-left-color: var(--accent); }
.outline-entry.diff-removed > .outline-row { border-left-color: var(--diff-del-border); background: var(--diff-del-bg); }
.outline-entry.diff-removed > .outline-row .outline-name { color: var(--diff-del-fg); }
.outline-entry.diff-added > .outline-row { border-left-color: var(--diff-add-border); background: var(--diff-add-bg); }
.outline-entry.diff-added > .outline-row .outline-name { color: var(--diff-add-fg); }
.outline-entry.diff-modified > .outline-row { border-left-color: var(--diff-mod-border); background: var(--diff-mod-bg); }
.outline-entry.diff-modified > .outline-row .outline-name { color: var(--diff-mod-fg); }

.diff-badge {
  display: inline-flex; align-items: center; justify-content: center;
  width: 15px; height: 15px; border-radius: 3px; font-family: var(--font-mono);
  font-size: 11px; font-weight: 700; flex-shrink: 0;
}
.diff-badge-del { color: var(--diff-del-fg); background: var(--diff-del-gutter); }
.diff-badge-add { color: var(--diff-add-fg); background: var(--diff-add-gutter); }
.diff-badge-mod { color: var(--diff-mod-fg); background: var(--diff-mod-bg); }

.outline-item {
  display: flex; align-items: center; flex: 1; min-width: 0;
  padding: 3px 4px; font-family: var(--font-mono); font-size: 12px;
  color: var(--fg); text-decoration: none;
}
.outline-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.outline-delta {
  display: inline-flex; gap: 3px; font-family: var(--font-mono); font-size: 10px;
  font-weight: 600; flex-shrink: 0;
}
.delta-del { color: var(--diff-del-fg); }
.delta-add { color: var(--diff-add-fg); }
.delta-mod { color: var(--diff-mod-fg); }

.ref-badge {
  font-size: 10px; padding: 1px 6px; border-radius: 9px; background: var(--bg-elev);
  color: var(--fg-muted); border: 1px solid var(--border); flex-shrink: 0;
  cursor: pointer; font-family: var(--font-mono); line-height: 1.3;
}
.ref-badge:hover, .ref-badge[aria-expanded="true"] {
  border-color: var(--accent); color: var(--accent);
}
.outline-backrefs {
  display: none; margin: 2px 8px 6px 14px; padding-left: 8px;
  border-left: 1px solid var(--border);
}
.outline-backrefs.open { display: block; }
.backref-item {
  display: flex; align-items: flex-start; gap: 6px; padding: 3px 6px; border-radius: 4px;
  text-decoration: none; color: var(--fg); font-family: var(--font-mono); font-size: 11px;
}
.backref-item:hover { background: var(--bg-elev); }
.backref-line { color: var(--accent); font-weight: 600; flex-shrink: 0; min-width: 4ch; }
.backref-meta { display: flex; flex-direction: column; min-width: 0; gap: 1px; }
.backref-ctx { color: var(--fg-muted); font-size: 10px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.backref-snip { color: var(--fg); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.br-diff {
  display: inline-block; padding: 0 4px; border-radius: 3px; font-family: var(--font-mono);
  font-size: 10px; font-weight: 700; flex-shrink: 0;
}
.br-diff-del { color: var(--diff-del-fg); background: var(--diff-del-gutter); }
.br-diff-add { color: var(--diff-add-fg); background: var(--diff-add-gutter); }

.code-pane { flex: 1; overflow: auto; padding: 10px 0 48px; }
.ell-code {
  margin: 0; font-family: var(--font-mono); font-size: 13px; line-height: 1.5;
  white-space: pre; tab-size: 2; min-width: max-content;
}

.empty-changes-banner {
  margin: 20px 24px; padding: 14px 18px; border-radius: 8px;
  background: var(--bg-panel); border: 1px solid var(--border);
  color: var(--fg); font-family: var(--font-ui); font-size: 13px;
}
.empty-changes-banner.hidden { display: none; }

/* Diff rows & gutters */
.diff-line {
  display: block; padding-right: 18px; border-left: 3px solid transparent;
  min-height: 1.5em;
}
.diff-line-removed {
  background: var(--diff-del-bg); border-left-color: var(--diff-del-border);
}
.diff-line-added {
  background: var(--diff-add-bg); border-left-color: var(--diff-add-border);
}
.diff-line-removed > .diff-sign { color: var(--diff-del-fg); background: var(--diff-del-gutter); font-weight: 700; }
.diff-line-added > .diff-sign { color: var(--diff-add-fg); background: var(--diff-add-gutter); font-weight: 700; }
.diff-line-ctx > .diff-sign { color: var(--fg-muted); }

.ln {
  display: inline-block; width: 4.2ch; padding-right: 0.7ch;
  text-align: right; color: var(--fg-muted); opacity: 0.6;
  border-right: 1px solid var(--border); user-select: none; -webkit-user-select: none;
}
.ln::before { content: attr(data-line); }
.hide-ln .ln { display: none; }
.diff-sign {
  display: inline-block; width: 2.2ch; margin-right: 0.8ch; text-align: center;
  user-select: none; -webkit-user-select: none;
}

/* Changes-Only filtering & reveal-on-jump */
.changes-only .diff-node.diff-unchanged { display: none; }
.changes-only .diff-node.diff-unchanged.force-visible { display: block; }

/* Token colors */
.tok-comment    { color: var(--tok-comment); font-style: italic; }
.tok-directive  { color: var(--tok-directive); font-weight: 700; }
.tok-var        { color: var(--tok-var); font-weight: 600; }
.tok-block      { color: var(--tok-block); font-weight: 700; }
.tok-keyword    { color: var(--tok-keyword); font-weight: 700; }
.tok-label      { color: var(--tok-label); }
.tok-type-alias { color: var(--tok-type-alias); }
.tok-type       { color: var(--tok-type); }
.tok-key        { color: var(--tok-key); }
.tok-fn         { color: var(--tok-fn); }
.tok-string     { color: var(--tok-string); }
.tok-number     { color: var(--tok-number); }
.tok-unit       { color: var(--tok-unit); }
.tok-bool       { color: var(--tok-bool); font-weight: 700; }
.tok-enum       { color: var(--tok-enum); }
.tok-punct      { color: var(--tok-punct); }
.tok-error      { color: var(--tok-error); font-weight: 700; text-decoration: wavy underline; }

/* Cross-reference links & inline backreference badges */
a.sym-ref {
  text-decoration: underline; text-decoration-style: dotted; text-underline-offset: 2px;
  border-radius: 3px; cursor: pointer;
}
a.sym-ref:hover { text-decoration-style: solid; background: var(--flash); }
a.sym-ref[data-target-diff="removed"] { text-decoration-color: var(--diff-del-border); }
a.sym-ref[data-target-diff="added"] { text-decoration-color: var(--diff-add-border); }
.sym-def { border-radius: 3px; transition: background 0.3s ease; }
.jump-flash { background: var(--flash); outline: 2px solid var(--accent); border-radius: 3px; }
.backref-badge {
  display: inline-block; margin-left: 7px; padding: 0 6px; border-radius: 9px;
  border: 1px solid var(--border); background: var(--bg-elev); color: var(--fg-muted);
  font-family: var(--font-mono); font-size: 11px; line-height: 1.45; text-decoration: none;
  cursor: pointer; vertical-align: baseline; user-select: none; -webkit-user-select: none;
}
.backref-badge:hover, .backref-badge[aria-expanded="true"] {
  border-color: var(--accent); color: var(--accent); background: var(--bg-panel);
}

/* Floating backreferences popover */
.backref-popover {
  position: fixed; z-index: 1000; min-width: 300px; max-width: min(520px, calc(100vw - 24px));
  max-height: 360px; display: flex; flex-direction: column;
  background: var(--bg-panel); border: 1px solid var(--border); border-radius: 8px;
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.35); overflow: hidden;
}
.backref-popover.hidden { display: none; }
.backref-popover-head {
  display: flex; align-items: center; justify-content: space-between; gap: 10px;
  padding: 8px 12px; border-bottom: 1px solid var(--border); background: var(--bg-elev);
  font-size: 12px; font-weight: 600; font-family: var(--font-mono);
}
.backref-popover-close {
  border: none; background: transparent; color: var(--fg-muted); cursor: pointer;
  font-size: 16px; line-height: 1; padding: 0 4px;
}
.backref-popover-close:hover { color: var(--fg); }
.backref-popover-body { overflow-y: auto; padding: 6px; }
.popover-ref {
  display: flex; align-items: flex-start; gap: 8px; padding: 5px 8px; border-radius: 5px;
  text-decoration: none; color: var(--fg); font-family: var(--font-mono); font-size: 12px;
}
.popover-ref:hover { background: var(--bg-elev); }

/* Balanced block-level collapsible sections */
.fold-btn {
  display: inline-block; padding: 0 2px; margin: 0 1px 0 -2px; border: none; background: transparent;
  color: var(--fg-muted); font-family: var(--font-mono); font-size: 11px; line-height: 1;
  cursor: pointer; user-select: none; -webkit-user-select: none; transition: transform 0.12s ease;
}
.fold-btn:hover { color: var(--accent); }
.fold-pill {
  display: none; margin: 0 4px; padding: 0 6px; border-radius: 4px;
  border: 1px solid var(--border); background: var(--bg-elev); color: var(--fg-muted);
  font-family: var(--font-mono); font-size: 11px; cursor: pointer;
  user-select: none; -webkit-user-select: none;
}
.fold-pill:hover { border-color: var(--accent); color: var(--fg); }
.fold-wrap.collapsed > .fold-body,
.fold-wrap.collapsed > .fold-close { display: none; }
.fold-wrap.collapsed > .fold-head .fold-pill { display: inline-block; }
.fold-wrap.collapsed > .fold-head .fold-btn { transform: rotate(-90deg); color: var(--accent); }
.fold-wrap.collapsed[data-fold-diff="added"] > .fold-head {
  background: var(--diff-add-bg); border-left-color: var(--diff-add-border);
}
.fold-wrap.collapsed[data-fold-diff="added"] > .fold-head > .diff-sign {
  color: var(--diff-add-fg); background: var(--diff-add-gutter); font-weight: 700;
}
.fold-wrap.collapsed[data-fold-diff="added"] > .fold-head .fold-pill {
  border-color: var(--diff-add-border); color: var(--diff-add-fg);
}
.fold-wrap.collapsed[data-fold-diff="removed"] > .fold-head {
  background: var(--diff-del-bg); border-left-color: var(--diff-del-border);
}
.fold-wrap.collapsed[data-fold-diff="removed"] > .fold-head > .diff-sign {
  color: var(--diff-del-fg); background: var(--diff-del-gutter); font-weight: 700;
}
.fold-wrap.collapsed[data-fold-diff="removed"] > .fold-head .fold-pill {
  border-color: var(--diff-del-border); color: var(--diff-del-fg);
}
.fold-wrap.collapsed[data-fold-diff="mixed"] > .fold-head {
  background: var(--diff-mix-bg); border-left-color: var(--diff-mix-border);
}
.fold-wrap.collapsed[data-fold-diff="mixed"] > .fold-head > .diff-sign {
  color: var(--diff-mix-fg); background: var(--diff-mix-gutter); font-weight: 700;
}
.fold-wrap.collapsed[data-fold-diff="mixed"] > .fold-head .fold-pill {
  border-color: var(--diff-mix-border); color: var(--diff-mix-fg);
}

`)
	doc.WriteString(docInspectorCSS)
	doc.WriteString("\n")
	doc.WriteString(dataflowGraphCSS)
	doc.WriteString(`
@media (max-width: 780px) {
  .sidebar { width: 220px; }
}
</style>
</head>
<body>
<div class="app">
  <header class="toolbar">
    <span class="title">`)
	doc.WriteString(html.EscapeString(leftTitle))
	doc.WriteString(`<span class="title-arrow">→</span>`)
	doc.WriteString(html.EscapeString(rightTitle))
	doc.WriteString(`</span>
    <span class="meta">`)
	doc.WriteString(statusHTML)
	doc.WriteString(`</span>
    <div class="mode-group" role="group" aria-label="Diff context mode">
      <button id="btn-mode-full" type="button" data-diff-mode="full" aria-pressed="true">Full Context</button>
      <button id="btn-mode-changes" type="button" data-diff-mode="changes" aria-pressed="false">Changes Only</button>
    </div>
    <button id="btn-prev-change" type="button"`)
	doc.WriteString(changeNavDisabled)
	doc.WriteString(` title="Previous change">↑ Change</button>
    <button id="btn-next-change" type="button"`)
	doc.WriteString(changeNavDisabled)
	doc.WriteString(` title="Next change">↓ Change</button>
    <button id="btn-nav-back" type="button" disabled title="Jump back (Alt+←)">←</button>
    <button id="btn-nav-fwd" type="button" disabled title="Jump forward (Alt+→)">→</button>
    <button id="btn-outline" type="button" title="Toggle outline sidebar">Outline</button>
    <button id="btn-expand-all" type="button">Expand All</button>
    <button id="btn-collapse-top" type="button" title="Collapse top-level blocks">Collapse Top</button>
    <button id="btn-collapse-all" type="button">Collapse All</button>
    <button id="btn-line-nums" type="button">Line Numbers</button>
    `)
	writeDataflowToolbarButton(&doc, dfGraph)
	doc.WriteString(`
    `)
	writeDocToolbarButton(&doc)
	doc.WriteString(`
    <select id="sel-theme" aria-label="Color theme">`)
	doc.WriteString(themeOpts.String())
	doc.WriteString(`</select>
  </header>
  <div class="workspace">
    <aside id="sidebar" class="sidebar">
      <div class="sidebar-search">
        <input id="outline-filter" type="search" placeholder="Filter symbols..." autocomplete="off">
      </div>
      <nav id="outline-list" class="outline-list">`)
	doc.WriteString(outlineHTML)
	doc.WriteString(`</nav>
    </aside>
    <main class="code-pane">
      <div id="empty-changes-banner" class="empty-changes-banner hidden">`)
	doc.WriteString(html.EscapeString(emptyBannerMsg))
	doc.WriteString(`</div>
      <div id="ell-code" class="ell-code`)
	doc.WriteString(lnClass)
	doc.WriteString(`" data-mode="full" data-has-changes="`)
	doc.WriteString(hasChangesStr)
	doc.WriteString(`">`)
	doc.WriteString(codeHTML)
	doc.WriteString(`</div>
    </main>
`)
	writeDocDrawerHTML(&doc, "diff")
	doc.WriteString(`
  </div>
`)
	writeDataflowPanelHTML(&doc, "diff")
	doc.WriteString(`
</div>
<div id="backref-popover" class="backref-popover hidden" role="dialog" aria-label="Backreferences">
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
	writeProtoDocsScript(&doc, protoDocsJSONBytes)
	doc.WriteString("\n")
	writeDataflowScript(&doc, dataflowJSONBytes)
	doc.WriteString(`
<script>
`)
	doc.WriteString(docInspectorJS)
	doc.WriteString(`
(function() {
  const code = document.getElementById("ell-code");
  const sidebar = document.getElementById("sidebar");
  const selTheme = document.getElementById("sel-theme");
  const btnModeFull = document.getElementById("btn-mode-full");
  const btnModeChanges = document.getElementById("btn-mode-changes");
  const btnPrevChange = document.getElementById("btn-prev-change");
  const btnNextChange = document.getElementById("btn-next-change");
  const btnBack = document.getElementById("btn-nav-back");
  const btnFwd = document.getElementById("btn-nav-fwd");
  const emptyBanner = document.getElementById("empty-changes-banner");
  const popover = document.getElementById("backref-popover");
  const popoverTitle = document.getElementById("backref-popover-title");
  const popoverBody = document.getElementById("backref-popover-body");
  const popoverClose = document.getElementById("backref-popover-close");
  const filterInput = document.getElementById("outline-filter");

  const hasChanges = code && code.getAttribute("data-has-changes") === "true";

  let backrefsData = {};
  const backrefsEl = document.getElementById("ell-backrefs");
  if (backrefsEl) {
    try { backrefsData = JSON.parse(backrefsEl.textContent || "{}"); } catch (_) {}
  }

  let activePopoverBtn = null;
  const backStack = [];
  const fwdStack = [];
  const navListeners = [];
  const modeListeners = [];
  let currentAnchor = (typeof location !== "undefined" && location.hash && location.hash.length > 1) ? location.hash.slice(1) : "";
  let currentChangeIdx = -1;

  function updateNavButtons() {
    if (btnBack) btnBack.disabled = backStack.length === 0;
    if (btnFwd) btnFwd.disabled = fwdStack.length === 0;
  }

  function formatRefLine(ref) {
    if (ref.diff === "removed") return ref.lineA ? ("A:L" + ref.lineA) : "A";
    if (ref.diff === "added") return ref.lineB ? ("B:L" + ref.lineB) : "B";
    if (ref.lineB) return "L" + ref.lineB;
    if (ref.lineA) return "L" + ref.lineA;
    return "ref";
  }

  function setCollapsed(wrap, collapsed) {
    wrap.classList.toggle("collapsed", collapsed);
    let head = null;
    const children = wrap.children || [];
    for (let i = 0; i < children.length; i++) {
      if (children[i].classList && children[i].classList.contains("fold-head")) {
        head = children[i];
        break;
      }
    }
    if (!head) return;
    const btn = head.querySelector(".fold-btn");
    if (btn) btn.setAttribute("aria-expanded", String(!collapsed));
    const foldDiff = wrap.getAttribute("data-fold-diff");
    if (foldDiff) {
      let sign = null;
      const hch = head.children || [];
      for (let i = 0; i < hch.length; i++) {
        if (hch[i].classList && hch[i].classList.contains("diff-sign")) {
          sign = hch[i];
          break;
        }
      }
      if (sign) {
        if (sign.getAttribute("data-orig-sign") === null) {
          sign.setAttribute("data-orig-sign", sign.textContent);
        }
        if (collapsed) {
          if (foldDiff === "mixed") sign.textContent = "\u00b1";
          else if (foldDiff === "added") sign.textContent = "+";
          else if (foldDiff === "removed") sign.textContent = "-";
        } else {
          const orig = sign.getAttribute("data-orig-sign");
          if (orig !== null) sign.textContent = orig;
        }
      }
    }
  }

  function expandAncestors(el) {
    let cur = el ? el.parentElement : null;
    while (cur) {
      if (cur.classList && cur.classList.contains("fold-wrap") && cur.classList.contains("collapsed")) {
        setCollapsed(cur, false);
      }
      cur = cur.parentElement;
    }
  }

  function clearForceVisible() {
    if (!code) return;
    code.querySelectorAll(".diff-node.diff-unchanged.force-visible").forEach(function(n) {
      n.classList.remove("force-visible");
    });
  }

  function revealIfHidden(el) {
    if (!el || !code || !code.classList.contains("changes-only")) return;
    let cur = el;
    while (cur && cur !== code) {
      if (cur.classList && cur.classList.contains("diff-node") && cur.classList.contains("diff-unchanged")) {
        cur.classList.add("force-visible");
      }
      cur = cur.parentElement;
    }
  }

  function applyOutlineFilters() {
    const q = filterInput ? filterInput.value.trim().toLowerCase() : "";
    const changesOnly = !!(code && code.classList.contains("changes-only"));
    document.querySelectorAll("#outline-list .outline-group").forEach(function(grp) {
      const entries = grp.querySelectorAll(".outline-entry");
      let total = entries.length;
      let visible = 0;
      entries.forEach(function(entry) {
        const lbl = entry.getAttribute("data-label") || "";
        const matchSearch = !q || lbl.indexOf(q) >= 0;
        const matchMode = !changesOnly || entry.getAttribute("data-diff") !== "unchanged";
        const show = matchSearch && matchMode;
        entry.style.display = show ? "" : "none";
        if (show) visible++;
      });
      grp.style.display = visible > 0 ? "" : "none";
      const cnt = grp.querySelector(".outline-count");
      if (cnt) {
        cnt.textContent = (visible === total) ? String(total) : (visible + "/" + total);
      }
    });
  }

  function setDiffMode(mode) {
    const changesOnly = mode === "changes";
    clearForceVisible();
    if (code) {
      code.classList.toggle("changes-only", changesOnly);
      code.setAttribute("data-mode", changesOnly ? "changes" : "full");
    }
    if (btnModeFull) btnModeFull.setAttribute("aria-pressed", String(!changesOnly));
    if (btnModeChanges) btnModeChanges.setAttribute("aria-pressed", String(changesOnly));
    if (changesOnly && code) {
      code.querySelectorAll('[data-change-hunk="true"]').forEach(function(h) {
        expandAncestors(h);
      });
    }
    if (emptyBanner) {
      emptyBanner.classList.toggle("hidden", !(changesOnly && !hasChanges));
    }
    applyOutlineFilters();
    modeListeners.forEach(function(fn) { try { fn(changesOnly ? "changes" : "full"); } catch (_) {} });
  }

  function closePopover() {
    if (!popover) return;
    popover.classList.add("hidden");
    if (activePopoverBtn) {
      activePopoverBtn.setAttribute("aria-expanded", "false");
      activePopoverBtn = null;
    }
  }

  function openPopover(defId, anchorEl) {
    if (!popover || !popoverBody || !popoverTitle) return;
    const grp = backrefsData[defId];
    if (!grp || !grp.refs || grp.refs.length === 0) return;

    if (activePopoverBtn === anchorEl && !popover.classList.contains("hidden")) {
      closePopover();
      return;
    }
    closePopover();

    activePopoverBtn = anchorEl;
    anchorEl.setAttribute("aria-expanded", "true");
    popoverTitle.textContent = grp.label + " — " + grp.refs.length + (grp.refs.length === 1 ? " reference" : " references");
    popoverBody.textContent = "";

    grp.refs.forEach(function(ref) {
      const a = document.createElement("a");
      a.className = "popover-ref";
      a.href = "#" + ref.refId;
      a.setAttribute("data-target", ref.refId);
      a.setAttribute("data-from", defId);

      if (ref.diff === "removed" || ref.diff === "added") {
        const pill = document.createElement("span");
        pill.className = "br-diff " + (ref.diff === "removed" ? "br-diff-del" : "br-diff-add");
        pill.textContent = ref.diff === "removed" ? "-" : "+";
        a.appendChild(pill);
      }

      const ln = document.createElement("span");
      ln.className = "backref-line";
      ln.textContent = formatRefLine(ref);
      a.appendChild(ln);

      const meta = document.createElement("span");
      meta.className = "backref-meta";
      if (ref.context) {
        const ctx = document.createElement("span");
        ctx.className = "backref-ctx";
        ctx.textContent = ref.context;
        meta.appendChild(ctx);
      }
      if (ref.snippet) {
        const snip = document.createElement("span");
        snip.className = "backref-snip";
        snip.textContent = ref.snippet;
        meta.appendChild(snip);
      }
      a.appendChild(meta);
      popoverBody.appendChild(a);
    });

    popover.classList.remove("hidden");
    if (anchorEl.getBoundingClientRect) {
      const rect = anchorEl.getBoundingClientRect();
      const pw = popover.offsetWidth || 340;
      const ph = popover.offsetHeight || 200;
      const vw = (typeof window !== "undefined" && window.innerWidth) ? window.innerWidth : 1280;
      const vh = (typeof window !== "undefined" && window.innerHeight) ? window.innerHeight : 800;
      let left = rect.left || 0;
      let top = (rect.bottom || 0) + 6;
      if (left + pw > vw - 12) left = Math.max(12, vw - pw - 12);
      if (top + ph > vh - 12) top = Math.max(12, (rect.top || 0) - ph - 6);
      popover.style.left = left + "px";
      popover.style.top = top + "px";
    }
  }

  function flashElement(el) {
    if (!el) return;
    if (el.scrollIntoView) el.scrollIntoView({ behavior: "smooth", block: "center" });
    el.classList.remove("jump-flash");
    void el.offsetWidth;
    el.classList.add("jump-flash");
    if (typeof setTimeout === "function") {
      setTimeout(function() { el.classList.remove("jump-flash"); }, 1400);
    }
  }

  function jumpToTarget(id) {
    if (!id) return;
    const el = document.getElementById(id);
    if (!el) return;
    revealIfHidden(el);
    expandAncestors(el);
    flashElement(el);
    currentAnchor = id;
    navListeners.forEach(function(fn) { try { fn(id); } catch (_) {} });
  }

  function navigateTo(targetId, originId) {
    if (!targetId) return;
    const prev = originId || currentAnchor;
    if (prev && prev !== targetId) {
      backStack.push(prev);
      fwdStack.length = 0;
      updateNavButtons();
    }
    closePopover();
    if (typeof history !== "undefined" && history.pushState) {
      history.pushState({ target: targetId }, "", "#" + targetId);
    } else if (typeof location !== "undefined") {
      location.hash = targetId;
    }
    jumpToTarget(targetId);
  }

  function goBack() {
    if (backStack.length === 0) return;
    const prev = backStack.pop();
    if (currentAnchor) fwdStack.push(currentAnchor);
    updateNavButtons();
    closePopover();
    if (typeof history !== "undefined" && history.pushState) {
      history.pushState({ target: prev }, "", "#" + prev);
    } else if (typeof location !== "undefined") {
      location.hash = prev;
    }
    jumpToTarget(prev);
  }

  function goForward() {
    if (fwdStack.length === 0) return;
    const next = fwdStack.pop();
    if (currentAnchor) backStack.push(currentAnchor);
    updateNavButtons();
    closePopover();
    if (typeof history !== "undefined" && history.pushState) {
      history.pushState({ target: next }, "", "#" + next);
    } else if (typeof location !== "undefined") {
      location.hash = next;
    }
    jumpToTarget(next);
  }

  function stepChange(delta) {
    if (!code) return;
    const hunks = code.querySelectorAll('[data-change-hunk="true"]');
    if (!hunks || hunks.length === 0) return;
    if (currentChangeIdx < 0) {
      currentChangeIdx = delta > 0 ? 0 : hunks.length - 1;
    } else {
      currentChangeIdx = (currentChangeIdx + delta + hunks.length) % hunks.length;
    }
    const target = hunks[currentChangeIdx];
    revealIfHidden(target);
    expandAncestors(target);
    flashElement(target);
  }

  if (code) {
    code.addEventListener("click", function(e) {
      const foldBtn = e.target.closest(".fold-btn");
      if (foldBtn) {
        const wrap = foldBtn.closest(".fold-wrap");
        if (wrap) setCollapsed(wrap, !wrap.classList.contains("collapsed"));
        return;
      }
      const pill = e.target.closest(".fold-pill");
      if (pill) {
        const wrap = pill.closest(".fold-wrap");
        if (wrap) setCollapsed(wrap, false);
        return;
      }
      const brBtn = e.target.closest("button.backref-badge[data-backrefs-for]");
      if (brBtn) {
        e.stopPropagation();
        openPopover(brBtn.getAttribute("data-backrefs-for"), brBtn);
        return;
      }
    });
  }

  document.addEventListener("click", function(e) {
    const toggleBtn = e.target.closest("button[data-toggle-refs]");
    if (toggleBtn) {
      const defId = toggleBtn.getAttribute("data-toggle-refs");
      const list = document.getElementById("refs-list-" + defId);
      if (list) {
        const open = list.classList.toggle("open");
        toggleBtn.setAttribute("aria-expanded", String(open));
      }
      return;
    }
    const link = e.target.closest("a[data-target]");
    if (link) {
      const id = link.getAttribute("data-target");
      if (!id) return;
      e.preventDefault();
      const origin = link.getAttribute("data-from") || link.id || currentAnchor;
      navigateTo(id, origin);
      return;
    }
    if (popover && !popover.classList.contains("hidden") && !popover.contains(e.target)) {
      closePopover();
    }
  });

  if (popoverClose) popoverClose.addEventListener("click", closePopover);
  if (btnModeFull) btnModeFull.addEventListener("click", function() { setDiffMode("full"); });
  if (btnModeChanges) btnModeChanges.addEventListener("click", function() { setDiffMode("changes"); });
  if (btnPrevChange) btnPrevChange.addEventListener("click", function() { stepChange(-1); });
  if (btnNextChange) btnNextChange.addEventListener("click", function() { stepChange(1); });
  if (btnBack) btnBack.addEventListener("click", goBack);
  if (btnFwd) btnFwd.addEventListener("click", goForward);

  document.addEventListener("keydown", function(e) {
    if (e.key === "Escape") {
      closePopover();
    } else if (e.altKey && e.key === "ArrowLeft") {
      e.preventDefault();
      goBack();
    } else if (e.altKey && e.key === "ArrowRight") {
      e.preventDefault();
      goForward();
    }
  });

  if (typeof window !== "undefined" && window.addEventListener) {
    window.addEventListener("hashchange", function() {
      if (location.hash && location.hash.length > 1) jumpToTarget(location.hash.slice(1));
    });
    window.addEventListener("popstate", function(e) {
      const id = (e.state && e.state.target) || (location.hash && location.hash.length > 1 ? location.hash.slice(1) : "");
      if (id) jumpToTarget(id);
    });
  }

  const btnExpandAll = document.getElementById("btn-expand-all");
  if (btnExpandAll) btnExpandAll.addEventListener("click", function() {
    if (!code) return;
    code.querySelectorAll(".fold-wrap.collapsed").forEach(function(w) { setCollapsed(w, false); });
  });
  const btnCollapseAll = document.getElementById("btn-collapse-all");
  if (btnCollapseAll) btnCollapseAll.addEventListener("click", function() {
    if (!code) return;
    code.querySelectorAll(".fold-wrap").forEach(function(w) { setCollapsed(w, true); });
  });
  const btnCollapseTop = document.getElementById("btn-collapse-top");
  if (btnCollapseTop) btnCollapseTop.addEventListener("click", function() {
    if (!code) return;
    code.querySelectorAll(".fold-wrap").forEach(function(w) {
      setCollapsed(w, w.getAttribute("data-depth") === "0");
    });
  });
  const btnLineNums = document.getElementById("btn-line-nums");
  if (btnLineNums) btnLineNums.addEventListener("click", function() {
    if (code) code.classList.toggle("hide-ln");
  });
  const btnOutline = document.getElementById("btn-outline");
  if (btnOutline) btnOutline.addEventListener("click", function() {
    if (sidebar) sidebar.classList.toggle("hidden");
  });
  if (selTheme) selTheme.addEventListener("change", function() {
    document.documentElement.setAttribute("data-theme", selTheme.value);
  });
  if (filterInput) {
    filterInput.addEventListener("input", applyOutlineFilters);
  }

  if (typeof window !== "undefined") {
    window.__ellNav = {
      navigateTo: navigateTo,
      jumpToTarget: jumpToTarget,
      getCurrentAnchor: function() { return currentAnchor; },
      onNavigate: function(fn) { if (typeof fn === "function") navListeners.push(fn); },
      onDiffModeChange: function(fn) { if (typeof fn === "function") modeListeners.push(fn); },
      openProtoDoc: function(typeName) {
        if (typeof window.__ellOpenProtoDoc === "function") window.__ellOpenProtoDoc(typeName);
      }
    };
    if (typeof window.dispatchEvent === "function" && typeof Event === "function") {
      window.dispatchEvent(new Event("ell:nav-ready"));
    }
  }

  updateNavButtons();
  if (currentAnchor) {
    jumpToTarget(currentAnchor);
  }
})();
`)
	doc.WriteString(dataflowGraphJS)
	doc.WriteString(`
</script>
</body>
</html>
`)
	return doc.String()
}
