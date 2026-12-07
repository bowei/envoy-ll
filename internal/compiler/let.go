package compiler

import (
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

const (
	maxLetExpansionDepth = 32
	maxLetExpandedNodes  = 100000
)

type letEntry struct {
	name    string
	decl    *syntax.LetDecl
	bad     bool
	inCycle bool
	used    bool
}

type letRef struct {
	name string
	span diag.Span
	node syntax.Node
}

type letExpander struct {
	l             *lowerer
	decls         map[string]*letEntry
	declOrder     []string
	reportedUndef map[syntax.Node]bool
	nodeCount     int
	nodeLimitHit  bool
}

// fileNeedsLetExpansion reports whether f contains any %let declaration,
// $var expression reference, block-body reference, or BlockBodyExpr.
// When false, expandFileLets fast-paths and returns f directly.
func fileNeedsLetExpansion(f *syntax.File) bool {
	if f == nil {
		return false
	}
	needed := false
	syntax.Walk(f, func(n syntax.Node) bool {
		if needed {
			return false
		}
		switch x := n.(type) {
		case *syntax.LetDecl, *syntax.VarRefExpr, *syntax.BlockBodyExpr:
			needed = true
			return false
		case *syntax.Block:
			if !x.BodyRef.IsZero() {
				needed = true
				return false
			}
		case *syntax.InlineBlockExpr:
			if !x.BodyRef.IsZero() {
				needed = true
				return false
			}
		}
		return true
	})
	return needed
}

// expandFileLets validates and expands file-local %let declarations in a single
// *syntax.File, returning a fresh cloned *syntax.File with top-level *syntax.LetDecl
// items removed and all $var references expanded. When no %let declarations or
// $var references exist in file, it returns file directly without cloning.
func (l *lowerer) expandFileLets(file *syntax.File) *syntax.File {
	if !fileNeedsLetExpansion(file) {
		return file
	}

	exp := &letExpander{
		l:             l,
		decls:         make(map[string]*letEntry),
		reportedUndef: make(map[syntax.Node]bool),
	}

	// Phase 1: Collect top-level %let declarations, diagnose duplicates, and
	// detect any nested %let declarations anywhere in the file.
	for _, item := range file.Items {
		if ld, ok := item.(*syntax.LetDecl); ok {
			exp.registerTopLevelLet(ld)
			if ld.Value != nil {
				exp.reportNestedLets(ld.Value)
			}
			continue
		}
		exp.reportNestedLets(item)
	}

	// Phase 2: Collect dependencies of each %let, diagnose undefined references
	// inside %let bodies once, and detect cycles via 3-color DFS.
	deps := make(map[string][]letRef, len(exp.declOrder))
	for _, name := range exp.declOrder {
		entry := exp.decls[name]
		if entry.bad || entry.decl.Value == nil {
			continue
		}
		refs := collectLetRefs(entry.decl.Value)
		seenTarget := make(map[string]bool, len(refs))
		var edges []letRef
		for _, ref := range refs {
			if _, ok := exp.decls[ref.name]; !ok {
				exp.reportUndefined(ref.name, ref.span)
				if ref.node != nil {
					exp.reportedUndef[ref.node] = true
				}
				continue
			}
			if !seenTarget[ref.name] {
				seenTarget[ref.name] = true
				edges = append(edges, ref)
			}
		}
		deps[name] = edges
	}
	exp.detectCycles(deps)

	// Phase 3: Expand all non-%let top-level items into a fresh *syntax.File.
	outItems := make([]syntax.Item, 0, len(file.Items))
	for _, item := range file.Items {
		if _, isLet := item.(*syntax.LetDecl); isLet {
			continue
		}
		if exp.nodeLimitHit {
			break
		}
		expanded := exp.expandItem(item, 0)
		if expanded != nil {
			outItems = append(outItems, expanded)
		}
	}

	// Phase 4: Emit deterministic W3007 warnings for unused %let declarations.
	exp.warnUnusedLets()

	return &syntax.File{
		Path:      file.Path,
		Items:     outItems,
		EOFTrivia: cloneLetTrivia(file.EOFTrivia),
		Span:      file.Span,
	}
}

func (e *letExpander) registerTopLevelLet(ld *syntax.LetDecl) {
	name := ld.VarName()
	if name == "" {
		e.l.diags.errf(
			CodeInvalidLet,
			ld.Span,
			"",
			"declare %let $<name> = <value> with a valid variable name",
			"invalid empty %%let variable name",
		)
		return
	}
	if prev, dup := e.decls[name]; dup {
		e.l.diags.errf(
			CodeInvalidLet,
			ld.Span,
			"",
			"previous %let $"+name+" declaration at "+formatSpanLocation(prev.decl.Span),
			"duplicate %%let declaration $%s",
			name,
		)
		return
	}
	bad := ld.Value == nil
	if !bad {
		_, bad = ld.Value.(*syntax.BadExpr)
	}
	e.decls[name] = &letEntry{
		name: name,
		decl: ld,
		bad:  bad,
	}
	e.declOrder = append(e.declOrder, name)
}

func (e *letExpander) reportNestedLets(root syntax.Node) {
	if root == nil {
		return
	}
	syntax.Walk(root, func(n syntax.Node) bool {
		if ld, ok := n.(*syntax.LetDecl); ok {
			e.l.diags.errf(
				CodeInvalidLet,
				ld.Span,
				"",
				"move %let declarations to the top level of the file",
				"%%let declaration $%s is only allowed at the top level of a file",
				ld.VarName(),
			)
			return false
		}
		return true
	})
}

func collectLetRefs(root syntax.Node) []letRef {
	if root == nil {
		return nil
	}
	var refs []letRef
	syntax.Walk(root, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.LetDecl:
			return false
		case *syntax.VarRefExpr:
			refs = append(refs, letRef{
				name: x.VarName(),
				span: x.Span,
				node: x,
			})
		case *syntax.Block:
			if x.Type.Kind == syntax.TokenDirective && x.Type.Raw == "%type_alias" {
				return false
			}
			if !x.BodyRef.IsZero() {
				refs = append(refs, letRef{
					name: syntax.VarName(x.BodyRef),
					span: x.BodyRef.Span,
					node: x,
				})
			}
		case *syntax.InlineBlockExpr:
			if !x.BodyRef.IsZero() {
				refs = append(refs, letRef{
					name: syntax.VarName(x.BodyRef),
					span: x.BodyRef.Span,
					node: x,
				})
			}
		}
		return true
	})
	return refs
}

func (e *letExpander) detectCycles(deps map[string][]letRef) {
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := make(map[string]uint8, len(e.declOrder))
	var stack []string

	var dfs func(u string)
	dfs = func(u string) {
		color[u] = gray
		stack = append(stack, u)
		for _, edge := range deps[u] {
			v := edge.name
			switch color[v] {
			case white:
				dfs(v)
			case gray:
				// Found a cycle starting at the first occurrence of v on stack.
				idx := -1
				for i, s := range stack {
					if s == v {
						idx = i
						break
					}
				}
				var cycleParts []string
				if idx >= 0 {
					for _, s := range stack[idx:] {
						e.decls[s].inCycle = true
						cycleParts = append(cycleParts, "$"+s)
					}
				} else {
					e.decls[v].inCycle = true
					cycleParts = append(cycleParts, "$"+v)
				}
				cycleParts = append(cycleParts, "$"+v)
				sp := edge.span
				if sp.IsZero() {
					sp = e.decls[u].decl.Span
				}
				e.l.diags.errf(
					CodeInvalidLet,
					sp,
					"",
					"break the circular %let dependency cycle",
					"circular %%let reference: %s",
					strings.Join(cycleParts, " -> "),
				)
			}
		}
		stack = stack[:len(stack)-1]
		color[u] = black
	}

	for _, name := range e.declOrder {
		if color[name] == white {
			dfs(name)
		}
	}
}

func (e *letExpander) reportUndefined(name string, span diag.Span) {
	cands := make([]string, 0, len(e.decls))
	for k := range e.decls {
		cands = append(cands, k)
	}
	hint := "declare %let $" + name + " = ... at the top level of this file"
	if similar := suggestSimilar(name, cands, 2); len(similar) > 0 {
		prefixed := make([]string, len(similar))
		for i, s := range similar {
			prefixed[i] = "$" + s
		}
		hint = "did you mean " + strings.Join(prefixed, ", ") + "?"
	}
	e.l.diags.errf(
		CodeInvalidLet,
		span,
		"",
		hint,
		"undefined %%let variable $%s",
		name,
	)
}

func (e *letExpander) countNode(span diag.Span) bool {
	if e.nodeLimitHit {
		return false
	}
	e.nodeCount++
	if e.nodeCount > maxLetExpandedNodes {
		e.nodeLimitHit = true
		e.l.diags.errf(
			CodeInvalidLet,
			span,
			"",
			"reduce %let expansion fan-out below 100000 total CST nodes",
			"%%let expansion exceeds maximum expanded CST node limit (%d)",
			maxLetExpandedNodes,
		)
		return false
	}
	return true
}

func (e *letExpander) expandItems(items []syntax.Item, depth int) []syntax.Item {
	if len(items) == 0 || e.nodeLimitHit {
		return nil
	}
	out := make([]syntax.Item, 0, len(items))
	for _, it := range items {
		if e.nodeLimitHit {
			break
		}
		exp := e.expandItem(it, depth)
		if exp != nil {
			out = append(out, exp)
		}
	}
	return out
}

func (e *letExpander) expandItem(item syntax.Item, depth int) syntax.Item {
	if item == nil || e.nodeLimitHit {
		return nil
	}
	switch it := item.(type) {
	case *syntax.LetDecl:
		// Already diagnosed as nested %let in Phase 1; drop from expanded CST.
		return nil

	case *syntax.BadItem:
		if !e.countNode(it.Span) {
			return nil
		}
		return syntax.CloneItem(it)

	case *syntax.Attribute:
		if !e.countNode(it.Span) {
			return nil
		}
		val := e.expandExpr(it.Value, depth)
		return &syntax.Attribute{
			Key:    cloneLetToken(it.Key),
			Equals: cloneLetToken(it.Equals),
			Value:  val,
			Span:   it.Span,
		}

	case *syntax.Block:
		if !e.countNode(it.Span) {
			return nil
		}
		// Do NOT expand $var inside %type_alias blocks so %type_alias continues
		// to reject non-strings with E3018. Still strip any nested *syntax.LetDecl.
		if it.Type.Kind == syntax.TokenDirective && it.Type.Raw == "%type_alias" {
			return cloneTypeAliasBlockWithoutLets(it)
		}
		blk := &syntax.Block{
			Type:         cloneLetToken(it.Type),
			Labels:       cloneLetTokens(it.Labels),
			FoldedType:   cloneLetToken(it.FoldedType),
			FoldedLabels: cloneLetTokens(it.FoldedLabels),
			Span:         it.Span,
		}
		if !it.BodyRef.IsZero() {
			items, lbrace, rbrace, ok := e.expandBodyRef(it.BodyRef, it, depth)
			if ok {
				blk.Items = items
				blk.LBrace = lbrace
				blk.RBrace = rbrace
			} else {
				blk.LBrace = ensureLBrace(syntax.Token{})
				blk.RBrace = ensureRBrace(syntax.Token{})
			}
			return blk
		}
		blk.LBrace = cloneLetToken(it.LBrace)
		blk.RBrace = cloneLetToken(it.RBrace)
		blk.Items = e.expandItems(it.Items, depth)
		return blk

	default:
		return syntax.CloneItem(item)
	}
}

func cloneTypeAliasBlockWithoutLets(blk *syntax.Block) *syntax.Block {
	var children []syntax.Item
	if len(blk.Items) > 0 {
		children = make([]syntax.Item, 0, len(blk.Items))
		for _, ch := range blk.Items {
			if _, isLet := ch.(*syntax.LetDecl); isLet {
				continue
			}
			children = append(children, syntax.CloneItem(ch))
		}
	}
	return &syntax.Block{
		Type:         cloneLetToken(blk.Type),
		Labels:       cloneLetTokens(blk.Labels),
		FoldedType:   cloneLetToken(blk.FoldedType),
		FoldedLabels: cloneLetTokens(blk.FoldedLabels),
		BodyRef:      cloneLetToken(blk.BodyRef),
		LBrace:       cloneLetToken(blk.LBrace),
		Items:        children,
		RBrace:       cloneLetToken(blk.RBrace),
		Span:         blk.Span,
	}
}

func (e *letExpander) expandExpr(expr syntax.Expr, depth int) syntax.Expr {
	if expr == nil || e.nodeLimitHit {
		return nil
	}
	switch x := expr.(type) {
	case *syntax.LiteralExpr, *syntax.ConcatStringExpr, *syntax.IdentExpr,
		*syntax.DurationExpr, *syntax.ByteSizeExpr, *syntax.BadExpr:
		if !e.countNode(x.NodeSpan()) {
			return &syntax.BadExpr{Span: x.NodeSpan()}
		}
		return syntax.CloneExpr(x)

	case *syntax.VarRefExpr:
		return e.expandVarRefExpr(x, depth)

	case *syntax.BlockBodyExpr:
		// Synthetic BlockBodyExpr directly in expression position: convert if attribute-only.
		return e.convertBlockBodyToObject(x, "", x.Span, depth)

	case *syntax.ListExpr:
		if !e.countNode(x.Span) {
			return &syntax.BadExpr{Span: x.Span}
		}
		elems := make([]syntax.Expr, 0, len(x.Elements))
		for _, el := range x.Elements {
			if e.nodeLimitHit {
				break
			}
			elems = append(elems, e.expandExpr(el, depth))
		}
		return &syntax.ListExpr{
			LBracket: cloneLetToken(x.LBracket),
			Elements: elems,
			Commas:   cloneLetTokens(x.Commas),
			RBracket: cloneLetToken(x.RBracket),
			Span:     x.Span,
		}

	case *syntax.ObjectExpr:
		if !e.countNode(x.Span) {
			return &syntax.BadExpr{Span: x.Span}
		}
		entries := make([]syntax.ObjectEntry, 0, len(x.Entries))
		for i := range x.Entries {
			if e.nodeLimitHit {
				break
			}
			ent := &x.Entries[i]
			if !e.countNode(ent.Span) {
				break
			}
			entries = append(entries, syntax.ObjectEntry{
				Key:    cloneLetToken(ent.Key),
				Equals: cloneLetToken(ent.Equals),
				Value:  e.expandExpr(ent.Value, depth),
				Comma:  cloneLetToken(ent.Comma),
				Span:   ent.Span,
			})
		}
		return &syntax.ObjectExpr{
			LBrace:  cloneLetToken(x.LBrace),
			Entries: entries,
			RBrace:  cloneLetToken(x.RBrace),
			Span:    x.Span,
		}

	case *syntax.CallExpr:
		if !e.countNode(x.Span) {
			return &syntax.BadExpr{Span: x.Span}
		}
		args := make([]syntax.Expr, 0, len(x.Args))
		for _, a := range x.Args {
			if e.nodeLimitHit {
				break
			}
			args = append(args, e.expandExpr(a, depth))
		}
		return &syntax.CallExpr{
			Callee: cloneLetToken(x.Callee),
			LParen: cloneLetToken(x.LParen),
			Args:   args,
			Commas: cloneLetTokens(x.Commas),
			RParen: cloneLetToken(x.RParen),
			Span:   x.Span,
		}

	case *syntax.InlineBlockExpr:
		if !e.countNode(x.Span) {
			return &syntax.BadExpr{Span: x.Span}
		}
		ib := &syntax.InlineBlockExpr{
			Type:   cloneLetToken(x.Type),
			Labels: cloneLetTokens(x.Labels),
			Span:   x.Span,
		}
		if !x.BodyRef.IsZero() {
			items, lbrace, rbrace, ok := e.expandBodyRef(x.BodyRef, x, depth)
			if ok {
				ib.Items = items
				ib.LBrace = lbrace
				ib.RBrace = rbrace
			} else {
				ib.LBrace = ensureLBrace(syntax.Token{})
				ib.RBrace = ensureRBrace(syntax.Token{})
			}
			return ib
		}
		ib.LBrace = cloneLetToken(x.LBrace)
		ib.RBrace = cloneLetToken(x.RBrace)
		ib.Items = e.expandItems(x.Items, depth)
		return ib

	default:
		return syntax.CloneExpr(expr)
	}
}

func (e *letExpander) expandVarRefExpr(ref *syntax.VarRefExpr, depth int) syntax.Expr {
	if e.nodeLimitHit {
		return &syntax.BadExpr{Span: ref.Span}
	}
	origName := ref.VarName()
	origSpan := ref.Span

	curName := origName
	curSpan := origSpan
	var curNode syntax.Node = ref
	curDepth := depth

	for {
		entry, ok := e.decls[curName]
		if !ok {
			if !e.reportedUndef[curNode] {
				e.reportUndefined(curName, curSpan)
			}
			return &syntax.BadExpr{Span: origSpan}
		}
		entry.used = true
		if entry.inCycle || entry.bad {
			return &syntax.BadExpr{Span: origSpan}
		}
		curDepth++
		if curDepth > maxLetExpansionDepth {
			e.l.diags.errf(
				CodeInvalidLet,
				curSpan,
				"",
				"reduce %let reference nesting depth to 32 or fewer",
				"%%let expansion depth exceeds maximum (%d)",
				maxLetExpansionDepth,
			)
			return &syntax.BadExpr{Span: origSpan}
		}

		if nextRef, isAlias := entry.decl.Value.(*syntax.VarRefExpr); isAlias {
			curName = nextRef.VarName()
			curSpan = nextRef.Span
			curNode = nextRef
			continue
		}

		if bb, isBody := entry.decl.Value.(*syntax.BlockBodyExpr); isBody {
			return e.convertBlockBodyToObject(bb, origName, origSpan, curDepth)
		}
		return e.expandExpr(entry.decl.Value, curDepth)
	}
}

func (e *letExpander) convertBlockBodyToObject(bb *syntax.BlockBodyExpr, varName string, refSpan diag.Span, depth int) syntax.Expr {
	for _, it := range bb.Items {
		switch it.(type) {
		case *syntax.Attribute, *syntax.BadItem, *syntax.LetDecl:
			// Attribute is valid; BadItem/LetDecl already diagnosed earlier.
		default:
			label := "$" + varName
			if varName == "" {
				label = "{ ... }"
			}
			e.l.diags.errf(
				CodeInvalidLet,
				refSpan,
				"",
				"use block body syntax (e.g., block_name "+label+") or bind an attribute-only { ... } expression",
				"cannot use block-body %%let %s in expression position",
				label,
			)
			return &syntax.BadExpr{Span: refSpan}
		}
	}

	if !e.countNode(refSpan) {
		return &syntax.BadExpr{Span: refSpan}
	}
	entries := make([]syntax.ObjectEntry, 0, len(bb.Items))
	for _, it := range bb.Items {
		if e.nodeLimitHit {
			break
		}
		attr, ok := it.(*syntax.Attribute)
		if !ok {
			continue
		}
		if !e.countNode(attr.Span) {
			break
		}
		entries = append(entries, syntax.ObjectEntry{
			Key:    cloneLetToken(attr.Key),
			Equals: cloneLetToken(attr.Equals),
			Value:  e.expandExpr(attr.Value, depth),
			Span:   attr.Span,
		})
	}
	sp := refSpan
	if sp.IsZero() {
		sp = bb.Span
	}
	return &syntax.ObjectExpr{
		LBrace:  ensureLBrace(cloneLetToken(bb.LBrace)),
		Entries: entries,
		RBrace:  ensureRBrace(cloneLetToken(bb.RBrace)),
		Span:    sp,
	}
}

func (e *letExpander) expandBodyRef(bodyRef syntax.Token, ownerNode syntax.Node, depth int) ([]syntax.Item, syntax.Token, syntax.Token, bool) {
	if e.nodeLimitHit {
		return nil, syntax.Token{}, syntax.Token{}, false
	}
	origName := syntax.VarName(bodyRef)
	origSpan := bodyRef.Span

	curName := origName
	curSpan := origSpan
	curNode := ownerNode
	curDepth := depth

	for {
		entry, ok := e.decls[curName]
		if !ok {
			if !e.reportedUndef[curNode] {
				e.reportUndefined(curName, curSpan)
			}
			return nil, syntax.Token{}, syntax.Token{}, false
		}
		entry.used = true
		if entry.inCycle || entry.bad {
			return nil, syntax.Token{}, syntax.Token{}, false
		}
		curDepth++
		if curDepth > maxLetExpansionDepth {
			e.l.diags.errf(
				CodeInvalidLet,
				curSpan,
				"",
				"reduce %let reference nesting depth to 32 or fewer",
				"%%let expansion depth exceeds maximum (%d)",
				maxLetExpansionDepth,
			)
			return nil, syntax.Token{}, syntax.Token{}, false
		}

		switch val := entry.decl.Value.(type) {
		case *syntax.VarRefExpr:
			curName = val.VarName()
			curSpan = val.Span
			curNode = val
			continue

		case *syntax.BlockBodyExpr:
			items := e.expandItems(val.Items, curDepth)
			if e.nodeLimitHit {
				return nil, syntax.Token{}, syntax.Token{}, false
			}
			return items, ensureLBrace(cloneLetToken(val.LBrace)), ensureRBrace(cloneLetToken(val.RBrace)), true

		case *syntax.ObjectExpr:
			items := make([]syntax.Item, 0, len(val.Entries))
			for i := range val.Entries {
				if e.nodeLimitHit {
					return nil, syntax.Token{}, syntax.Token{}, false
				}
				ent := &val.Entries[i]
				if !e.countNode(ent.Span) {
					return nil, syntax.Token{}, syntax.Token{}, false
				}
				items = append(items, &syntax.Attribute{
					Key:    cloneLetToken(ent.Key),
					Equals: cloneLetToken(ent.Equals),
					Value:  e.expandExpr(ent.Value, curDepth),
					Span:   ent.Span,
				})
			}
			return items, ensureLBrace(cloneLetToken(val.LBrace)), ensureRBrace(cloneLetToken(val.RBrace)), true

		default:
			e.l.diags.errf(
				CodeInvalidLet,
				origSpan,
				"",
				"bind %let $"+origName+" = { ... } to use it as a block body",
				"block body reference $%s must bind a { ... } structure",
				origName,
			)
			return nil, syntax.Token{}, syntax.Token{}, false
		}
	}
}

func (e *letExpander) warnUnusedLets() {
	if len(e.decls) == 0 {
		return
	}
	names := make([]string, 0, len(e.decls))
	for name := range e.decls {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry := e.decls[name]
		if !entry.used && !entry.inCycle && !entry.bad {
			e.l.diags.warnf(
				CodeWarnUnusedLet,
				entry.decl.Span,
				"",
				"remove unused %let $"+name+" declaration",
				"unused %%let declaration $%s",
				name,
			)
		}
	}
}

func ensureLBrace(tok syntax.Token) syntax.Token {
	if tok.IsZero() {
		return syntax.Token{Kind: syntax.TokenPunct, Raw: "{"}
	}
	return tok
}

func ensureRBrace(tok syntax.Token) syntax.Token {
	if tok.IsZero() {
		return syntax.Token{Kind: syntax.TokenPunct, Raw: "}"}
	}
	return tok
}

func cloneLetTrivia(src []syntax.Trivia) []syntax.Trivia {
	if len(src) == 0 {
		return nil
	}
	dst := make([]syntax.Trivia, len(src))
	copy(dst, src)
	return dst
}

func cloneLetToken(tok syntax.Token) syntax.Token {
	return syntax.Token{
		Kind:     tok.Kind,
		Raw:      tok.Raw,
		Leading:  cloneLetTrivia(tok.Leading),
		Trailing: cloneLetTrivia(tok.Trailing),
		Span:     tok.Span,
	}
}

func cloneLetTokens(src []syntax.Token) []syntax.Token {
	if len(src) == 0 {
		return nil
	}
	dst := make([]syntax.Token, len(src))
	for i, t := range src {
		dst[i] = cloneLetToken(t)
	}
	return dst
}
