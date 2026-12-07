package decompiler

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/envoy-little-lang/ell/internal/syntax"
)

const (
	letMinCount      = 2
	letMinLines      = 5
	letMinSavedLines = 6
)

type letCandKind uint8

const (
	letCandExpr letCandKind = iota + 1
	letCandBlockBody
)

type letOccurrence struct {
	kind         letCandKind
	key          string
	lines        int
	nameHint     string
	ancestorKeys map[string]struct{}
	exprSlot     *syntax.Expr
	block        *syntax.Block
}

type letCandidateGroup struct {
	key         string
	kind        letCandKind
	lines       int
	occurrences []*letOccurrence
}

func (g *letCandidateGroup) savedLines() int {
	return (len(g.occurrences) - 1) * g.lines
}

// extractLetBindings is a pure, deterministic CST post-pass that hoists
// repeated multi-line expressions and nested block bodies into top-level
// `%let $<name> = ...` declarations.
func extractLetBindings(file *syntax.File) *syntax.File {
	if file == nil {
		return nil
	}
	out := syntax.CloneFile(file)

	usedNames := make(map[string]bool)
	for _, it := range out.Items {
		if decl, ok := it.(*syntax.LetDecl); ok {
			if name := decl.VarName(); name != "" {
				usedNames[name] = true
			}
		}
	}

	var letDecls []syntax.Item

	for {
		chosen := pickNextLetCandidate(out)
		if chosen == nil {
			break
		}

		varName := chooseLetVarName(chosen.occurrences, usedNames)
		usedNames[varName] = true

		rhs := buildLetRHS(chosen)
		letDecls = append(letDecls, syntax.NewLetDecl(varName, rhs))

		replaceLetOccurrences(chosen, varName)
	}

	if len(letDecls) == 0 {
		return out
	}

	insertIdx := findLetInsertIndex(out.Items)
	newItems := make([]syntax.Item, 0, len(out.Items)+len(letDecls))
	newItems = append(newItems, out.Items[:insertIdx]...)
	newItems = append(newItems, letDecls...)
	newItems = append(newItems, out.Items[insertIdx:]...)
	out.Items = newItems
	return out
}

func findLetInsertIndex(items []syntax.Item) int {
	idx := 0
	for idx < len(items) {
		switch it := items[idx].(type) {
		case *syntax.Attribute:
			if idx == 0 && it.KeyName() == "envoy_api" {
				idx++
				continue
			}
		case *syntax.Block:
			if it.Type.Kind == syntax.TokenDirective && it.Type.Raw == "%type_alias" {
				idx++
				continue
			}
		case *syntax.LetDecl:
			idx++
			continue
		}
		break
	}
	return idx
}

func pickNextLetCandidate(file *syntax.File) *letCandidateGroup {
	groups := collectLetCandidates(file)
	if len(groups) == 0 {
		return nil
	}

	// Step 1: Filter to qualifying candidates.
	qualifying := make(map[string]*letCandidateGroup)
	for k, g := range groups {
		if len(g.occurrences) >= letMinCount && g.lines >= letMinLines && g.savedLines() >= letMinSavedLines {
			qualifying[k] = g
		}
	}
	if len(qualifying) == 0 {
		return nil
	}

	// Step 2: Drop dominated candidates.
	// K is dominated by another qualifying key A (A != K) iff EVERY occurrence
	// of K is strictly contained inside some occurrence of A.
	nonDominated := make(map[string]*letCandidateGroup, len(qualifying))
	for k, g := range qualifying {
		if isDominated(k, g, qualifying) {
			continue
		}
		nonDominated[k] = g
	}
	if len(nonDominated) == 0 {
		return nil
	}

	// Step 3: Prefer innermost non-dominated candidates (those that do NOT
	// strictly contain any occurrence of another non-dominated qualifying key).
	containsNonDom := make(map[string]bool)
	for k, g := range nonDominated {
		for _, occ := range g.occurrences {
			for anc := range occ.ancestorKeys {
				if anc != k {
					if _, ok := nonDominated[anc]; ok {
						containsNonDom[anc] = true
					}
				}
			}
		}
	}

	var pool []*letCandidateGroup
	for k, g := range nonDominated {
		if !containsNonDom[k] {
			pool = append(pool, g)
		}
	}
	if len(pool) == 0 {
		for _, g := range nonDominated {
			pool = append(pool, g)
		}
	}

	// Step 4: Break ties deterministically: savedLines desc, lines desc, key asc.
	sort.Slice(pool, func(i, j int) bool {
		si, sj := pool[i].savedLines(), pool[j].savedLines()
		if si != sj {
			return si > sj
		}
		if pool[i].lines != pool[j].lines {
			return pool[i].lines > pool[j].lines
		}
		return pool[i].key < pool[j].key
	})
	return pool[0]
}

func isDominated(k string, g *letCandidateGroup, qualifying map[string]*letCandidateGroup) bool {
	if len(g.occurrences) == 0 {
		return false
	}
	// Candidate dominators must appear in the first occurrence's ancestors and be qualifying.
	firstAnc := g.occurrences[0].ancestorKeys
	if len(firstAnc) == 0 {
		return false
	}
	for anc := range firstAnc {
		if anc == k {
			continue
		}
		if _, isQual := qualifying[anc]; !isQual {
			continue
		}
		allContained := true
		for _, occ := range g.occurrences[1:] {
			if _, ok := occ.ancestorKeys[anc]; !ok {
				allContained = false
				break
			}
		}
		if allContained {
			return true
		}
	}
	return false
}

func collectLetCandidates(file *syntax.File) map[string]*letCandidateGroup {
	groups := make(map[string]*letCandidateGroup)
	var ancestors []string

	record := func(occ *letOccurrence) {
		g, ok := groups[occ.key]
		if !ok {
			g = &letCandidateGroup{
				key:   occ.key,
				kind:  occ.kind,
				lines: occ.lines,
			}
			groups[occ.key] = g
		}
		g.occurrences = append(g.occurrences, occ)
	}

	snapshotAncestors := func() map[string]struct{} {
		if len(ancestors) == 0 {
			return nil
		}
		m := make(map[string]struct{}, len(ancestors))
		for _, a := range ancestors {
			m[a] = struct{}{}
		}
		return m
	}

	var walkItem func(item syntax.Item, depth int)
	var walkExpr func(slot *syntax.Expr, depth int, nameHint string)

	walkItem = func(item syntax.Item, depth int) {
		switch it := item.(type) {
		case *syntax.Attribute:
			if it.Value != nil {
				walkExpr(&it.Value, depth, deriveKeyNameHint(it.KeyName()))
			}
		case *syntax.Block:
			if it.Type.Kind == syntax.TokenDirective {
				return
			}
			pushed := false
			if depth >= 1 && it.BodyRef.IsZero() && len(it.Items) > 0 {
				key, lines := canonicalBlockBodyKey(it)
				record(&letOccurrence{
					kind:         letCandBlockBody,
					key:          key,
					lines:        lines,
					nameHint:     deriveBlockNameHint(it),
					ancestorKeys: snapshotAncestors(),
					block:        it,
				})
				ancestors = append(ancestors, key)
				pushed = true
			}
			for _, child := range it.Items {
				walkItem(child, depth+1)
			}
			if pushed {
				ancestors = ancestors[:len(ancestors)-1]
			}
		case *syntax.LetDecl:
			// Existing %let declarations are not extraction targets.
		}
	}

	walkExpr = func(slot *syntax.Expr, depth int, nameHint string) {
		if slot == nil || *slot == nil {
			return
		}
		expr := *slot

		isCand := false
		switch e := expr.(type) {
		case *syntax.ObjectExpr:
			isCand = len(e.Entries) > 0
		case *syntax.ListExpr:
			isCand = len(e.Elements) > 0
		case *syntax.InlineBlockExpr:
			isCand = e.BodyRef.IsZero() && len(e.Items) > 0
		case *syntax.ConcatStringExpr:
			isCand = len(e.Parts) > 0
		}

		pushed := false
		if isCand {
			key, lines := canonicalExprKey(expr)
			record(&letOccurrence{
				kind:         letCandExpr,
				key:          key,
				lines:        lines,
				nameHint:     deriveExprNameHint(expr, nameHint),
				ancestorKeys: snapshotAncestors(),
				exprSlot:     slot,
			})
			ancestors = append(ancestors, key)
			pushed = true
		}

		switch e := expr.(type) {
		case *syntax.ObjectExpr:
			for i := range e.Entries {
				walkExpr(&e.Entries[i].Value, depth+1, deriveKeyNameHint(e.Entries[i].KeyName()))
			}
		case *syntax.ListExpr:
			elemHint := singularizeHint(nameHint)
			for i := range e.Elements {
				walkExpr(&e.Elements[i], depth+1, elemHint)
			}
		case *syntax.CallExpr:
			argHint := deriveCallArgHint(e, nameHint)
			for i := range e.Args {
				walkExpr(&e.Args[i], depth+1, argHint)
			}
		case *syntax.InlineBlockExpr:
			for _, child := range e.Items {
				walkItem(child, depth+1)
			}
		}

		if pushed {
			ancestors = ancestors[:len(ancestors)-1]
		}
	}

	for _, item := range file.Items {
		walkItem(item, 0)
	}

	return groups
}

func canonicalExprKey(expr syntax.Expr) (string, int) {
	cloned := syntax.CloneExpr(expr)
	stripOuterExprTrivia(cloned)
	synth := syntax.NewFile("", syntax.NewAttribute("x", cloned))
	formatted := string(syntax.Format(synth))
	formatted = strings.TrimPrefix(formatted, "x = ")
	formatted = strings.TrimSuffix(formatted, "\n")
	lines := strings.Count(formatted, "\n") + 1
	return "expr\x00" + formatted, lines
}

func canonicalBlockBodyKey(blk *syntax.Block) (string, int) {
	bb := cloneBlockBody(blk)
	synth := syntax.NewFile("", syntax.NewLetDecl("x", bb))
	formatted := string(syntax.Format(synth))
	formatted = strings.TrimPrefix(formatted, "%let $x = ")
	formatted = strings.TrimSuffix(formatted, "\n")
	lines := strings.Count(formatted, "\n") + 1
	return "body\x00" + formatted, lines
}

func buildLetRHS(chosen *letCandidateGroup) syntax.Expr {
	occ := chosen.occurrences[0]
	if chosen.kind == letCandBlockBody {
		return cloneBlockBody(occ.block)
	}
	cloned := syntax.CloneExpr(*occ.exprSlot)
	stripOuterExprTrivia(cloned)
	if obj, ok := cloned.(*syntax.ObjectExpr); ok {
		return objectExprToBlockBody(obj)
	}
	return cloned
}

func replaceLetOccurrences(chosen *letCandidateGroup, varName string) {
	for _, occ := range chosen.occurrences {
		if chosen.kind == letCandBlockBody {
			blk := occ.block
			bodyRef := syntax.NewVarRefToken(varName)
			if len(blk.LBrace.Leading) > 0 {
				bodyRef.Leading = cloneTriviaSlice(blk.LBrace.Leading)
			}
			if len(blk.RBrace.Trailing) > 0 {
				bodyRef.Trailing = cloneTriviaSlice(blk.RBrace.Trailing)
			}
			blk.BodyRef = bodyRef
			blk.LBrace = syntax.Token{}
			blk.Items = nil
			blk.RBrace = syntax.Token{}
			continue
		}

		oldExpr := *occ.exprSlot
		ref := syntax.NewVarRef(varName)
		if first := firstTokenOfExpr(oldExpr); first != nil && len(first.Leading) > 0 {
			ref.Token.Leading = cloneTriviaSlice(first.Leading)
		}
		if last := lastTokenOfExpr(oldExpr); last != nil && len(last.Trailing) > 0 {
			ref.Token.Trailing = cloneTriviaSlice(last.Trailing)
		}
		*occ.exprSlot = ref
	}
}

func cloneBlockBody(blk *syntax.Block) *syntax.BlockBodyExpr {
	clonedItems := make([]syntax.Item, len(blk.Items))
	for i, it := range blk.Items {
		clonedItems[i] = syntax.CloneItem(it)
	}
	bb := syntax.NewBlockBody(clonedItems...)
	bb.LBrace.Trailing = cloneTriviaSlice(blk.LBrace.Trailing)
	bb.RBrace.Leading = cloneTriviaSlice(blk.RBrace.Leading)
	return bb
}

func objectExprToBlockBody(obj *syntax.ObjectExpr) *syntax.BlockBodyExpr {
	items := make([]syntax.Item, len(obj.Entries))
	commas := make([]syntax.Token, len(obj.Entries))
	for i := range obj.Entries {
		ent := obj.Entries[i]
		items[i] = &syntax.Attribute{
			Key:    ent.Key,
			Equals: ent.Equals,
			Value:  ent.Value,
		}
		commas[i] = ent.Comma
	}
	return &syntax.BlockBodyExpr{
		LBrace: obj.LBrace,
		Items:  items,
		Commas: commas,
		RBrace: obj.RBrace,
	}
}

func stripOuterExprTrivia(expr syntax.Expr) {
	switch e := expr.(type) {
	case *syntax.ObjectExpr:
		e.LBrace.Leading = nil
		e.RBrace.Trailing = nil
	case *syntax.ListExpr:
		e.LBracket.Leading = nil
		e.RBracket.Trailing = nil
	case *syntax.InlineBlockExpr:
		e.Type.Leading = nil
		if !e.BodyRef.IsZero() {
			e.BodyRef.Trailing = nil
		} else {
			e.RBrace.Trailing = nil
		}
	case *syntax.ConcatStringExpr:
		e.LParen.Leading = nil
		e.RParen.Trailing = nil
	}
}

func firstTokenOfExpr(expr syntax.Expr) *syntax.Token {
	switch e := expr.(type) {
	case *syntax.ObjectExpr:
		return &e.LBrace
	case *syntax.ListExpr:
		return &e.LBracket
	case *syntax.InlineBlockExpr:
		return &e.Type
	case *syntax.ConcatStringExpr:
		return &e.LParen
	default:
		return nil
	}
}

func lastTokenOfExpr(expr syntax.Expr) *syntax.Token {
	switch e := expr.(type) {
	case *syntax.ObjectExpr:
		if !e.RBrace.IsZero() {
			return &e.RBrace
		}
		return &e.LBrace
	case *syntax.ListExpr:
		if !e.RBracket.IsZero() {
			return &e.RBracket
		}
		return &e.LBracket
	case *syntax.InlineBlockExpr:
		if !e.BodyRef.IsZero() {
			return &e.BodyRef
		}
		if !e.RBrace.IsZero() {
			return &e.RBrace
		}
		return &e.LBrace
	case *syntax.ConcatStringExpr:
		if !e.RParen.IsZero() {
			return &e.RParen
		}
		return &e.LParen
	default:
		return nil
	}
}

func cloneTriviaSlice(in []syntax.Trivia) []syntax.Trivia {
	if len(in) == 0 {
		return nil
	}
	out := make([]syntax.Trivia, len(in))
	copy(out, in)
	return out
}

func chooseLetVarName(occurrences []*letOccurrence, usedNames map[string]bool) string {
	counts := make(map[string]int)
	for _, occ := range occurrences {
		hint := sanitizeLetIdent(occ.nameHint)
		if hint == "" {
			hint = "shared"
		}
		counts[hint]++
	}

	bestName := "shared"
	bestCount := -1
	for name, cnt := range counts {
		if cnt > bestCount || (cnt == bestCount && name < bestName) {
			bestName = name
			bestCount = cnt
		}
	}

	if !usedNames[bestName] {
		return bestName
	}
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s_%d", bestName, n)
		if !usedNames[cand] {
			return cand
		}
	}
}

func deriveBlockNameHint(blk *syntax.Block) string {
	base := sanitizeLetIdent(blk.Type.Raw)
	if base == "" {
		base = "block"
	}
	if len(blk.Labels) > 0 {
		lbl := extractShortLabel(blk.LabelValues()[0])
		if lbl != "" && len(lbl) <= 24 && lbl != base && !strings.HasSuffix(base, "_"+lbl) {
			return base + "_" + lbl
		}
	}
	return base
}

func deriveExprNameHint(expr syntax.Expr, parentHint string) string {
	if parentHint != "" {
		return parentHint
	}
	if ib, ok := expr.(*syntax.InlineBlockExpr); ok {
		if len(ib.Labels) > 0 {
			if lbl := extractShortLabel(ib.LabelValues()[0]); lbl != "" {
				return lbl
			}
		}
		return ib.Type.Raw
	}
	return "shared"
}

func deriveKeyNameHint(key string) string {
	if !strings.Contains(key, ".") {
		return key
	}
	parts := strings.Split(key, ".")
	var clean []string
	for _, p := range parts {
		if s := sanitizeLetIdent(p); s != "" {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 {
		return key
	}
	leaf := clean[len(clean)-1]
	if len(clean) >= 2 && isGenericKeyLeaf(leaf) {
		joined := clean[len(clean)-2] + "_" + leaf
		if len(joined) <= 32 {
			return joined
		}
	}
	return leaf
}

func isGenericKeyLeaf(s string) bool {
	switch s {
	case "inline_string", "value", "map", "ranges", "untyped", "config", "exact", "prefix":
		return true
	default:
		return false
	}
}

func deriveCallArgHint(call *syntax.CallExpr, parentHint string) string {
	if parentHint != "" {
		return parentHint
	}
	return call.Callee.Raw
}

func singularizeHint(hint string) string {
	h := sanitizeLetIdent(hint)
	if h == "" {
		return "item"
	}
	if strings.HasSuffix(h, "ies") && len(h) > 4 {
		return h[:len(h)-3] + "y"
	}
	if strings.HasSuffix(h, "s") && !strings.HasSuffix(h, "ss") && !strings.HasSuffix(h, "us") && len(h) > 2 {
		return h[:len(h)-1]
	}
	return h + "_item"
}

func extractShortLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	if idx := strings.LastIndex(s, "."); idx >= 0 {
		s = s[idx+1:]
	}
	return sanitizeLetIdent(s)
}

func sanitizeLetIdent(raw string) string {
	if raw == "" {
		return ""
	}
	runes := []rune(raw)
	var b strings.Builder
	prevUnderscore := true
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 && !prevUnderscore {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
					b.WriteByte('_')
				}
			}
			b.WriteRune(unicode.ToLower(r))
			prevUnderscore = false
			continue
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevUnderscore = false
			continue
		}
		if !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return ""
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "v_" + out
	}
	if !syntax.IsValidIdent(out) {
		return ""
	}
	return out
}
