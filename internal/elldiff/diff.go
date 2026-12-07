package elldiff

import (
	"sort"

	"github.com/envoy-little-lang/ell/internal/syntax"
)

const (
	maxLCSCells    = 250_000
	maxGapPairCell = 4096
)

// CompareFiles structurally compares two parsed ELL CSTs (left=A, right=B).
// Nil inputs are treated as empty files.
func CompareFiles(left, right *syntax.File) *DocumentDiff {
	leftAliases := extractTypeAliases(left)
	rightAliases := extractTypeAliases(right)

	var leftItems, rightItems []syntax.Item
	if left != nil {
		leftItems = left.Items
	}
	if right != nil {
		rightItems = right.Items
	}

	d := &differ{
		leftAliases:  leftAliases,
		rightAliases: rightAliases,
	}

	items := d.diffItemSlice(leftItems, rightItems, "", 0)
	stats := computeItemStats(items)

	return &DocumentDiff{
		LeftAliases:  leftAliases,
		RightAliases: rightAliases,
		Items:        items,
		Stats:        stats,
	}
}

type differ struct {
	leftAliases  map[string]string
	rightAliases map[string]string
}

func exprKindOf(expr syntax.Expr) ExprKind {
	switch expr.(type) {
	case *syntax.ListExpr:
		return ExprList
	case *syntax.ObjectExpr:
		return ExprObject
	case *syntax.BlockBodyExpr:
		return ExprBlockBody
	case *syntax.InlineBlockExpr:
		return ExprInlineBlock
	case *syntax.CallExpr:
		return ExprCall
	default:
		return ExprScalar
	}
}

func makeItemDiff(change ChangeKind, left, right syntax.Item) *ItemDiff {
	ref := right
	if ref == nil {
		ref = left
	}
	d := &ItemDiff{
		Change:    change,
		LeftItem:  left,
		RightItem: right,
	}
	switch it := ref.(type) {
	case *syntax.Attribute:
		d.Kind = ItemAttribute
		d.Key = it.KeyName()
	case *syntax.LetDecl:
		d.Kind = ItemLetDecl
		d.VarName = it.VarName()
	case *syntax.Block:
		d.Kind = ItemBlock
		d.BlockType = it.Type.Raw
		d.Labels = it.LabelValues()
		d.FoldedType = it.FoldedType.Raw
		d.FoldedLabels = decodeLabels(it.FoldedLabels)
		if lb, ok := left.(*syntax.Block); ok && !lb.BodyRef.IsZero() {
			d.LeftBodyRef = syntax.VarName(lb.BodyRef)
		}
		if rb, ok := right.(*syntax.Block); ok && !rb.BodyRef.IsZero() {
			d.RightBodyRef = syntax.VarName(rb.BodyRef)
		}
	default:
		d.Kind = ItemBad
	}
	return d
}

func makeExprDiff(change ChangeKind, left, right syntax.Expr) *ExprDiff {
	ref := right
	if ref == nil {
		ref = left
	}
	d := &ExprDiff{
		Kind:      exprKindOf(ref),
		Change:    change,
		LeftExpr:  left,
		RightExpr: right,
	}
	if li, ok := left.(*syntax.InlineBlockExpr); ok && !li.BodyRef.IsZero() {
		d.LeftBodyRef = syntax.VarName(li.BodyRef)
	}
	if ri, ok := right.(*syntax.InlineBlockExpr); ok && !ri.BodyRef.IsZero() {
		d.RightBodyRef = syntax.VarName(ri.BodyRef)
	}
	if ce, ok := ref.(*syntax.CallExpr); ok {
		d.Callee = ce.Callee.Raw
	}
	return d
}

func (d *differ) itemsEqual(a, b syntax.Item, depth int) bool {
	if itemStructHash(a, d.leftAliases, depth) != itemStructHash(b, d.rightAliases, depth) {
		return false
	}
	return itemsStructEqual(a, b, d.leftAliases, d.rightAliases, depth)
}

func (d *differ) exprsEqual(a, b syntax.Expr, depth int) bool {
	if exprStructHash(a, d.leftAliases, depth) != exprStructHash(b, d.rightAliases, depth) {
		return false
	}
	return exprsStructEqual(a, b, d.leftAliases, d.rightAliases, depth)
}

func (d *differ) diffItem(left, right syntax.Item, depth int) *ItemDiff {
	if d.itemsEqual(left, right, depth) {
		return makeItemDiff(Unchanged, left, right)
	}
	if depth >= maxDiffDepth {
		return makeItemDiff(Modified, left, right)
	}

	switch la := left.(type) {
	case *syntax.Attribute:
		if rb, ok := right.(*syntax.Attribute); ok {
			it := makeItemDiff(Modified, left, right)
			it.ValueDiff = d.diffExpr(la.Value, rb.Value, depth+1)
			return it
		}
	case *syntax.LetDecl:
		if rb, ok := right.(*syntax.LetDecl); ok {
			it := makeItemDiff(Modified, left, right)
			it.LetDiff = d.diffExpr(la.Value, rb.Value, depth+1)
			return it
		}
	case *syntax.Block:
		if rb, ok := right.(*syntax.Block); ok {
			it := makeItemDiff(Modified, left, right)
			it.HeaderChanged = la.Type.Raw != rb.Type.Raw ||
				!stringSlicesEqual(
					normalizedBlockLabels(la.Type.Raw, la.Labels, d.leftAliases),
					normalizedBlockLabels(rb.Type.Raw, rb.Labels, d.rightAliases),
				) ||
				la.FoldedType.Raw != rb.FoldedType.Raw ||
				!stringSlicesEqual(
					normalizedFoldedLabels(la.FoldedLabels, d.leftAliases),
					normalizedFoldedLabels(rb.FoldedLabels, d.rightAliases),
				)
			if !la.BodyRef.IsZero() || !rb.BodyRef.IsZero() {
				// BodyRef transition ($a -> $b, or $a <-> { ... }): wholesale Modified, Children stays nil.
				return it
			}
			it.Children = d.diffItemSlice(la.Items, rb.Items, rb.Type.Raw, depth+1)
			return it
		}
	}

	return makeItemDiff(Modified, left, right)
}

func (d *differ) diffExpr(left, right syntax.Expr, depth int) *ExprDiff {
	if d.exprsEqual(left, right, depth) {
		return makeExprDiff(Unchanged, left, right)
	}
	if depth >= maxDiffDepth {
		return makeExprDiff(Modified, left, right)
	}

	switch la := left.(type) {
	case *syntax.ListExpr:
		if rb, ok := right.(*syntax.ListExpr); ok {
			ed := makeExprDiff(Modified, left, right)
			ed.Elements = d.diffExprSequence(la.Elements, rb.Elements, depth+1)
			return ed
		}
	case *syntax.ObjectExpr:
		if rb, ok := right.(*syntax.ObjectExpr); ok {
			ed := makeExprDiff(Modified, left, right)
			ed.Entries = d.diffObjectEntries(la.Entries, rb.Entries, depth+1)
			return ed
		}
	case *syntax.BlockBodyExpr:
		if rb, ok := right.(*syntax.BlockBodyExpr); ok {
			ed := makeExprDiff(Modified, left, right)
			ed.Children = d.diffItemSlice(la.Items, rb.Items, "", depth+1)
			return ed
		}
	case *syntax.InlineBlockExpr:
		if rb, ok := right.(*syntax.InlineBlockExpr); ok {
			ed := makeExprDiff(Modified, left, right)
			sameHeader := la.Type.Raw == rb.Type.Raw &&
				stringSlicesEqual(
					normalizedBlockLabels(la.Type.Raw, la.Labels, d.leftAliases),
					normalizedBlockLabels(rb.Type.Raw, rb.Labels, d.rightAliases),
				)
			bothInline := la.BodyRef.IsZero() && rb.BodyRef.IsZero()
			if sameHeader && bothInline {
				ed.Children = d.diffItemSlice(la.Items, rb.Items, rb.Type.Raw, depth+1)
			}
			return ed
		}
	case *syntax.CallExpr:
		if rb, ok := right.(*syntax.CallExpr); ok {
			ed := makeExprDiff(Modified, left, right)
			if la.Callee.Raw == rb.Callee.Raw && len(la.Args) == len(rb.Args) {
				ed.Args = make([]*ExprDiff, len(la.Args))
				for i := range la.Args {
					ed.Args[i] = d.diffExpr(la.Args[i], rb.Args[i], depth+1)
				}
			}
			return ed
		}
	}

	return makeExprDiff(Modified, left, right)
}

type indexedItem struct {
	item syntax.Item
	idx  int
}

type seqItemResult struct {
	diff     *ItemDiff
	leftIdx  int // original index in left slice, or -1 if Added
	rightIdx int // original index in right slice, or -1 if Removed
}

type pendingRemovedItem struct {
	diff            *ItemDiff
	leftIdx         int
	seqNextRightIdx int // >= 0 if attached before a specific rightIdx from the same sequence gap
}

func (d *differ) diffItemSlice(left, right []syntax.Item, parentBlockType string, depth int) []*ItemDiff {
	if len(left) == 0 && len(right) == 0 {
		return nil
	}
	if len(left) == 0 {
		out := make([]*ItemDiff, len(right))
		for i, r := range right {
			out[i] = makeItemDiff(Added, nil, r)
		}
		return out
	}
	if len(right) == 0 {
		out := make([]*ItemDiff, len(left))
		for i, l := range left {
			out[i] = makeItemDiff(Removed, l, nil)
		}
		return out
	}

	if isOrderSensitiveContainer(parentBlockType) {
		seq := d.diffIndexedItemSequence(wrapItems(left), wrapItems(right), depth)
		out := make([]*ItemDiff, len(seq))
		for i, r := range seq {
			out[i] = r.diff
		}
		return out
	}

	// Partition into keyed groups (with Envoy filter pipelines & repeated sibling groups).
	leftGroups := make(map[string][]indexedItem, len(left))
	rightGroups := make(map[string][]indexedItem, len(right))
	var groupKeys []string
	seenKey := make(map[string]bool, len(left)+len(right))

	for i, it := range left {
		k := itemGroupKey(it, parentBlockType, d.leftAliases)
		if !seenKey[k] {
			seenKey[k] = true
			groupKeys = append(groupKeys, k)
		}
		leftGroups[k] = append(leftGroups[k], indexedItem{item: it, idx: i})
	}
	for i, it := range right {
		k := itemGroupKey(it, parentBlockType, d.rightAliases)
		if !seenKey[k] {
			seenKey[k] = true
			groupKeys = append(groupKeys, k)
		}
		rightGroups[k] = append(rightGroups[k], indexedItem{item: it, idx: i})
	}

	rightDiffs := make([]*ItemDiff, len(right))
	leftSurvivingRight := make([]int, len(left))
	for i := range leftSurvivingRight {
		leftSurvivingRight[i] = -1
	}
	var removedPending []pendingRemovedItem

	for _, k := range groupKeys {
		gL := leftGroups[k]
		gR := rightGroups[k]
		switch {
		case len(gL) == 0:
			for _, ri := range gR {
				rightDiffs[ri.idx] = makeItemDiff(Added, nil, ri.item)
			}
		case len(gR) == 0:
			for _, li := range gL {
				removedPending = append(removedPending, pendingRemovedItem{
					diff:            makeItemDiff(Removed, li.item, nil),
					leftIdx:         li.idx,
					seqNextRightIdx: -1,
				})
			}
		case len(gL) == 1 && len(gR) == 1 && !isPipelineGroupKey(k):
			diff := d.diffItem(gL[0].item, gR[0].item, depth)
			rightDiffs[gR[0].idx] = diff
			leftSurvivingRight[gL[0].idx] = gR[0].idx
		default:
			// Repeated sibling group (len > 1 on either side) or Envoy filter pipeline group.
			seq := d.diffIndexedItemSequence(gL, gR, depth)
			// Precompute next rightIdx in seq for each position so removed items in a gap
			// render immediately before the added/surviving item that follows them in that sequence.
			nextRight := make([]int, len(seq))
			curNext := -1
			for i := len(seq) - 1; i >= 0; i-- {
				if seq[i].rightIdx >= 0 {
					curNext = seq[i].rightIdx
				}
				nextRight[i] = curNext
			}
			for i, res := range seq {
				if res.rightIdx >= 0 {
					rightDiffs[res.rightIdx] = res.diff
					if res.leftIdx >= 0 {
						leftSurvivingRight[res.leftIdx] = res.rightIdx
					}
				} else {
					removedPending = append(removedPending, pendingRemovedItem{
						diff:            res.diff,
						leftIdx:         res.leftIdx,
						seqNextRightIdx: nextRight[i],
					})
				}
			}
		}
	}

	// Deterministic display order:
	// Preserve B's ordering for surviving/added items, and splice each removed item
	// from A immediately before its sequence-gap successor (if any) or the next
	// surviving sibling in A's original order (or at the end if none survives).
	sort.Slice(removedPending, func(i, j int) bool {
		return removedPending[i].leftIdx < removedPending[j].leftIdx
	})

	removedBeforeRight := make([][]*ItemDiff, len(right)+1)
	for _, rem := range removedPending {
		target := rem.seqNextRightIdx
		if target < 0 {
			for j := rem.leftIdx + 1; j < len(left); j++ {
				if leftSurvivingRight[j] >= 0 {
					target = leftSurvivingRight[j]
					break
				}
			}
		}
		if target < 0 || target > len(right) {
			target = len(right)
		}
		removedBeforeRight[target] = append(removedBeforeRight[target], rem.diff)
	}

	out := make([]*ItemDiff, 0, len(right)+len(removedPending))
	for rIdx := 0; rIdx < len(right); rIdx++ {
		out = append(out, removedBeforeRight[rIdx]...)
		out = append(out, rightDiffs[rIdx])
	}
	out = append(out, removedBeforeRight[len(right)]...)
	return out
}

func wrapItems(items []syntax.Item) []indexedItem {
	out := make([]indexedItem, len(items))
	for i, it := range items {
		out[i] = indexedItem{item: it, idx: i}
	}
	return out
}

type indexedEntry struct {
	entry *syntax.ObjectEntry
	idx   int
}

type pendingRemovedEntry struct {
	diff    *ObjectEntryDiff
	leftIdx int
}

func (d *differ) diffObjectEntries(left, right []syntax.ObjectEntry, depth int) []*ObjectEntryDiff {
	if len(left) == 0 && len(right) == 0 {
		return nil
	}
	if len(left) == 0 {
		out := make([]*ObjectEntryDiff, len(right))
		for i := range right {
			re := &right[i]
			out[i] = &ObjectEntryDiff{Key: re.KeyName(), Change: Added, RightEntry: re}
		}
		return out
	}
	if len(right) == 0 {
		out := make([]*ObjectEntryDiff, len(left))
		for i := range left {
			le := &left[i]
			out[i] = &ObjectEntryDiff{Key: le.KeyName(), Change: Removed, LeftEntry: le}
		}
		return out
	}

	leftGroups := make(map[string][]indexedEntry, len(left))
	rightGroups := make(map[string][]indexedEntry, len(right))
	var keys []string
	seen := make(map[string]bool, len(left)+len(right))

	for i := range left {
		le := &left[i]
		k := le.KeyName()
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
		leftGroups[k] = append(leftGroups[k], indexedEntry{entry: le, idx: i})
	}
	for i := range right {
		re := &right[i]
		k := re.KeyName()
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
		rightGroups[k] = append(rightGroups[k], indexedEntry{entry: re, idx: i})
	}

	rightDiffs := make([]*ObjectEntryDiff, len(right))
	leftSurvivingRight := make([]int, len(left))
	for i := range leftSurvivingRight {
		leftSurvivingRight[i] = -1
	}
	var removedPending []pendingRemovedEntry

	for _, k := range keys {
		gL := leftGroups[k]
		gR := rightGroups[k]
		common := len(gL)
		if len(gR) < common {
			common = len(gR)
		}
		for i := 0; i < common; i++ {
			le := gL[i].entry
			re := gR[i].entry
			var ed *ObjectEntryDiff
			if d.exprsEqual(le.Value, re.Value, depth) {
				ed = &ObjectEntryDiff{
					Key:        k,
					Change:     Unchanged,
					LeftEntry:  le,
					RightEntry: re,
				}
			} else {
				ed = &ObjectEntryDiff{
					Key:        k,
					Change:     Modified,
					LeftEntry:  le,
					RightEntry: re,
					ValueDiff:  d.diffExpr(le.Value, re.Value, depth+1),
				}
			}
			rightDiffs[gR[i].idx] = ed
			leftSurvivingRight[gL[i].idx] = gR[i].idx
		}
		for i := common; i < len(gR); i++ {
			re := gR[i].entry
			rightDiffs[gR[i].idx] = &ObjectEntryDiff{
				Key:        k,
				Change:     Added,
				RightEntry: re,
			}
		}
		for i := common; i < len(gL); i++ {
			le := gL[i].entry
			removedPending = append(removedPending, pendingRemovedEntry{
				diff: &ObjectEntryDiff{
					Key:       k,
					Change:    Removed,
					LeftEntry: le,
				},
				leftIdx: gL[i].idx,
			})
		}
	}

	sort.Slice(removedPending, func(i, j int) bool {
		return removedPending[i].leftIdx < removedPending[j].leftIdx
	})

	removedBeforeRight := make([][]*ObjectEntryDiff, len(right)+1)
	for _, rem := range removedPending {
		target := len(right)
		for j := rem.leftIdx + 1; j < len(left); j++ {
			if leftSurvivingRight[j] >= 0 {
				target = leftSurvivingRight[j]
				break
			}
		}
		removedBeforeRight[target] = append(removedBeforeRight[target], rem.diff)
	}

	out := make([]*ObjectEntryDiff, 0, len(right)+len(removedPending))
	for rIdx := 0; rIdx < len(right); rIdx++ {
		out = append(out, removedBeforeRight[rIdx]...)
		out = append(out, rightDiffs[rIdx])
	}
	out = append(out, removedBeforeRight[len(right)]...)
	return out
}

// =============================================================================
// Order-Sensitive Sequence Alignment (Prefix/Suffix -> Bounded LCS -> Gap Pair)
// =============================================================================

type anchorPair struct {
	i int
	j int
}

func computeLCSAnchors(m, n int, equal func(i, j int) bool) []anchorPair {
	// dp[(i)*(n+1) + j] = LCS length of A[i:] and B[j:]
	cols := n + 1
	dp := make([]int32, (m+1)*cols)
	for i := m - 1; i >= 0; i-- {
		row := i * cols
		nextRow := (i + 1) * cols
		for j := n - 1; j >= 0; j-- {
			if equal(i, j) {
				dp[row+j] = dp[nextRow+j+1] + 1
			} else {
				a := dp[nextRow+j]
				b := dp[row+j+1]
				if a >= b {
					dp[row+j] = a
				} else {
					dp[row+j] = b
				}
			}
		}
	}

	var anchors []anchorPair
	i, j := 0, 0
	for i < m && j < n {
		if equal(i, j) {
			anchors = append(anchors, anchorPair{i: i, j: j})
			i++
			j++
		} else if dp[(i+1)*cols+j] >= dp[i*cols+j+1] {
			i++
		} else {
			j++
		}
	}
	return anchors
}

// computeMonotonicPairs selects order-preserving pairs (i, j) with positive
// similarity maximizing total similarity score.
func computeMonotonicPairs(m, n int, sim func(i, j int) float64) []anchorPair {
	if m == 0 || n == 0 {
		return nil
	}
	if m*n > maxGapPairCell {
		// Bounded diagonal fallback for huge gaps.
		limit := m
		if n < limit {
			limit = n
		}
		var pairs []anchorPair
		for i := 0; i < limit; i++ {
			if sim(i, i) > 0 {
				pairs = append(pairs, anchorPair{i: i, j: i})
			}
		}
		return pairs
	}

	scores := make([]float64, m*n)
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			scores[i*n+j] = sim(i, j)
		}
	}

	cols := n + 1
	dp := make([]float64, (m+1)*cols)
	choice := make([]uint8, m*n) // 1=pair, 2=skipA, 3=skipB
	const eps = 1e-12

	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			best := dp[(i+1)*cols+j]
			ch := uint8(2) // skip A
			if skipB := dp[i*cols+j+1]; skipB > best+eps {
				best = skipB
				ch = 3 // skip B
			}
			if s := scores[i*n+j]; s > 0 {
				pairScore := s + dp[(i+1)*cols+j+1]
				if pairScore > best+eps || (pairScore >= best-eps && ch != 1) {
					best = pairScore
					ch = 1 // pair (i, j)
				}
			}
			dp[i*cols+j] = best
			choice[i*n+j] = ch
		}
	}

	var pairs []anchorPair
	i, j := 0, 0
	for i < m && j < n {
		switch choice[i*n+j] {
		case 1:
			pairs = append(pairs, anchorPair{i: i, j: j})
			i++
			j++
		case 2:
			i++
		default:
			j++
		}
	}
	return pairs
}

func (d *differ) diffIndexedItemSequence(left, right []indexedItem, depth int) []seqItemResult {
	m, n := len(left), len(right)
	leftHashes := make([]uint64, m)
	for i, li := range left {
		leftHashes[i] = itemStructHash(li.item, d.leftAliases, depth)
	}
	rightHashes := make([]uint64, n)
	for j, ri := range right {
		rightHashes[j] = itemStructHash(ri.item, d.rightAliases, depth)
	}

	eq := func(i, j int) bool {
		return leftHashes[i] == rightHashes[j] &&
			itemsStructEqual(left[i].item, right[j].item, d.leftAliases, d.rightAliases, depth)
	}

	// Step A: Prefix/suffix strip.
	prefix := 0
	for prefix < m && prefix < n && eq(prefix, prefix) {
		prefix++
	}
	suffix := 0
	for suffix < m-prefix && suffix < n-prefix && eq(m-1-suffix, n-1-suffix) {
		suffix++
	}

	var out []seqItemResult
	for i := 0; i < prefix; i++ {
		out = append(out, seqItemResult{
			diff:     makeItemDiff(Unchanged, left[i].item, right[i].item),
			leftIdx:  left[i].idx,
			rightIdx: right[i].idx,
		})
	}

	midL := left[prefix : m-suffix]
	midR := right[prefix : n-suffix]
	midLH := leftHashes[prefix : m-suffix]
	midRH := rightHashes[prefix : n-suffix]

	emitItemGap := func(gapL, gapR []indexedItem) {
		if len(gapL) == 0 {
			for _, ri := range gapR {
				out = append(out, seqItemResult{
					diff:     makeItemDiff(Added, nil, ri.item),
					leftIdx:  -1,
					rightIdx: ri.idx,
				})
			}
			return
		}
		if len(gapR) == 0 {
			for _, li := range gapL {
				out = append(out, seqItemResult{
					diff:     makeItemDiff(Removed, li.item, nil),
					leftIdx:  li.idx,
					rightIdx: -1,
				})
			}
			return
		}
		pairs := computeMonotonicPairs(len(gapL), len(gapR), func(i, j int) float64 {
			return d.itemSimilarity(gapL[i].item, gapR[j].item, len(gapL), len(gapR), depth)
		})
		ai, bj := 0, 0
		for _, p := range pairs {
			for ai < p.i {
				out = append(out, seqItemResult{
					diff:     makeItemDiff(Removed, gapL[ai].item, nil),
					leftIdx:  gapL[ai].idx,
					rightIdx: -1,
				})
				ai++
			}
			for bj < p.j {
				out = append(out, seqItemResult{
					diff:     makeItemDiff(Added, nil, gapR[bj].item),
					leftIdx:  -1,
					rightIdx: gapR[bj].idx,
				})
				bj++
			}
			out = append(out, seqItemResult{
				diff:     d.diffItem(gapL[p.i].item, gapR[p.j].item, depth),
				leftIdx:  gapL[p.i].idx,
				rightIdx: gapR[p.j].idx,
			})
			ai = p.i + 1
			bj = p.j + 1
		}
		for ai < len(gapL) {
			out = append(out, seqItemResult{
				diff:     makeItemDiff(Removed, gapL[ai].item, nil),
				leftIdx:  gapL[ai].idx,
				rightIdx: -1,
			})
			ai++
		}
		for bj < len(gapR) {
			out = append(out, seqItemResult{
				diff:     makeItemDiff(Added, nil, gapR[bj].item),
				leftIdx:  -1,
				rightIdx: gapR[bj].idx,
			})
			bj++
		}
	}

	// Step B: Bounded LCS.
	if len(midL) == 0 || len(midR) == 0 {
		emitItemGap(midL, midR)
	} else if len(midL)*len(midR) <= maxLCSCells {
		anchors := computeLCSAnchors(len(midL), len(midR), func(i, j int) bool {
			return midLH[i] == midRH[j] &&
				itemsStructEqual(midL[i].item, midR[j].item, d.leftAliases, d.rightAliases, depth)
		})
		ai, bj := 0, 0
		for _, anc := range anchors {
			emitItemGap(midL[ai:anc.i], midR[bj:anc.j])
			out = append(out, seqItemResult{
				diff:     makeItemDiff(Unchanged, midL[anc.i].item, midR[anc.j].item),
				leftIdx:  midL[anc.i].idx,
				rightIdx: midR[anc.j].idx,
			})
			ai = anc.i + 1
			bj = anc.j + 1
		}
		emitItemGap(midL[ai:], midR[bj:])
	} else {
		// Deterministic O(N) fallback above maxLCSCells.
		limit := len(midL)
		if len(midR) < limit {
			limit = len(midR)
		}
		for i := 0; i < limit; i++ {
			if midLH[i] == midRH[i] && itemsStructEqual(midL[i].item, midR[i].item, d.leftAliases, d.rightAliases, depth) {
				out = append(out, seqItemResult{
					diff:     makeItemDiff(Unchanged, midL[i].item, midR[i].item),
					leftIdx:  midL[i].idx,
					rightIdx: midR[i].idx,
				})
			} else if d.itemSimilarity(midL[i].item, midR[i].item, len(midL), len(midR), depth) > 0 {
				out = append(out, seqItemResult{
					diff:     d.diffItem(midL[i].item, midR[i].item, depth),
					leftIdx:  midL[i].idx,
					rightIdx: midR[i].idx,
				})
			} else {
				out = append(out, seqItemResult{
					diff:     makeItemDiff(Removed, midL[i].item, nil),
					leftIdx:  midL[i].idx,
					rightIdx: -1,
				})
				out = append(out, seqItemResult{
					diff:     makeItemDiff(Added, nil, midR[i].item),
					leftIdx:  -1,
					rightIdx: midR[i].idx,
				})
			}
		}
		for i := limit; i < len(midL); i++ {
			out = append(out, seqItemResult{
				diff:     makeItemDiff(Removed, midL[i].item, nil),
				leftIdx:  midL[i].idx,
				rightIdx: -1,
			})
		}
		for j := limit; j < len(midR); j++ {
			out = append(out, seqItemResult{
				diff:     makeItemDiff(Added, nil, midR[j].item),
				leftIdx:  -1,
				rightIdx: midR[j].idx,
			})
		}
	}

	for i := 0; i < suffix; i++ {
		li := left[m-suffix+i]
		ri := right[n-suffix+i]
		out = append(out, seqItemResult{
			diff:     makeItemDiff(Unchanged, li.item, ri.item),
			leftIdx:  li.idx,
			rightIdx: ri.idx,
		})
	}
	return out
}

func (d *differ) diffExprSequence(left, right []syntax.Expr, depth int) []*ExprDiff {
	m, n := len(left), len(right)
	if m == 0 && n == 0 {
		return nil
	}
	leftHashes := make([]uint64, m)
	for i, le := range left {
		leftHashes[i] = exprStructHash(le, d.leftAliases, depth)
	}
	rightHashes := make([]uint64, n)
	for j, re := range right {
		rightHashes[j] = exprStructHash(re, d.rightAliases, depth)
	}

	eq := func(i, j int) bool {
		return leftHashes[i] == rightHashes[j] &&
			exprsStructEqual(left[i], right[j], d.leftAliases, d.rightAliases, depth)
	}

	// Step A: Prefix/suffix strip.
	prefix := 0
	for prefix < m && prefix < n && eq(prefix, prefix) {
		prefix++
	}
	suffix := 0
	for suffix < m-prefix && suffix < n-prefix && eq(m-1-suffix, n-1-suffix) {
		suffix++
	}

	var out []*ExprDiff
	for i := 0; i < prefix; i++ {
		out = append(out, makeExprDiff(Unchanged, left[i], right[i]))
	}

	midL := left[prefix : m-suffix]
	midR := right[prefix : n-suffix]
	midLH := leftHashes[prefix : m-suffix]
	midRH := rightHashes[prefix : n-suffix]

	emitExprGap := func(gapL, gapR []syntax.Expr) {
		if len(gapL) == 0 {
			for _, re := range gapR {
				out = append(out, makeExprDiff(Added, nil, re))
			}
			return
		}
		if len(gapR) == 0 {
			for _, le := range gapL {
				out = append(out, makeExprDiff(Removed, le, nil))
			}
			return
		}
		pairs := computeMonotonicPairs(len(gapL), len(gapR), func(i, j int) float64 {
			return d.exprSimilarity(gapL[i], gapR[j], len(gapL), len(gapR), depth)
		})
		ai, bj := 0, 0
		for _, p := range pairs {
			for ai < p.i {
				out = append(out, makeExprDiff(Removed, gapL[ai], nil))
				ai++
			}
			for bj < p.j {
				out = append(out, makeExprDiff(Added, nil, gapR[bj]))
				bj++
			}
			out = append(out, d.diffExpr(gapL[p.i], gapR[p.j], depth))
			ai = p.i + 1
			bj = p.j + 1
		}
		for ai < len(gapL) {
			out = append(out, makeExprDiff(Removed, gapL[ai], nil))
			ai++
		}
		for bj < len(gapR) {
			out = append(out, makeExprDiff(Added, nil, gapR[bj]))
			bj++
		}
	}

	// Step B: Bounded LCS.
	if len(midL) == 0 || len(midR) == 0 {
		emitExprGap(midL, midR)
	} else if len(midL)*len(midR) <= maxLCSCells {
		anchors := computeLCSAnchors(len(midL), len(midR), func(i, j int) bool {
			return midLH[i] == midRH[j] &&
				exprsStructEqual(midL[i], midR[j], d.leftAliases, d.rightAliases, depth)
		})
		ai, bj := 0, 0
		for _, anc := range anchors {
			emitExprGap(midL[ai:anc.i], midR[bj:anc.j])
			out = append(out, makeExprDiff(Unchanged, midL[anc.i], midR[anc.j]))
			ai = anc.i + 1
			bj = anc.j + 1
		}
		emitExprGap(midL[ai:], midR[bj:])
	} else {
		// Deterministic O(N) fallback above maxLCSCells.
		limit := len(midL)
		if len(midR) < limit {
			limit = len(midR)
		}
		for i := 0; i < limit; i++ {
			if midLH[i] == midRH[i] && exprsStructEqual(midL[i], midR[i], d.leftAliases, d.rightAliases, depth) {
				out = append(out, makeExprDiff(Unchanged, midL[i], midR[i]))
			} else if d.exprSimilarity(midL[i], midR[i], len(midL), len(midR), depth) > 0 {
				out = append(out, d.diffExpr(midL[i], midR[i], depth))
			} else {
				out = append(out, makeExprDiff(Removed, midL[i], nil))
				out = append(out, makeExprDiff(Added, nil, midR[i]))
			}
		}
		for i := limit; i < len(midL); i++ {
			out = append(out, makeExprDiff(Removed, midL[i], nil))
		}
		for j := limit; j < len(midR); j++ {
			out = append(out, makeExprDiff(Added, nil, midR[j]))
		}
	}

	for i := 0; i < suffix; i++ {
		out = append(out, makeExprDiff(Unchanged, left[m-suffix+i], right[n-suffix+i]))
	}
	return out
}

// =============================================================================
// Structural Similarity Scoring (Gap Pairing)
// =============================================================================

func (d *differ) exprSimilarity(a, b syntax.Expr, gapLenA, gapLenB, depth int) float64 {
	if a == nil || b == nil {
		return 0
	}
	switch la := a.(type) {
	case *syntax.ObjectExpr:
		rb, ok := b.(*syntax.ObjectExpr)
		if !ok {
			return 0
		}
		return d.objectSimilarity(la, rb, depth)
	case *syntax.InlineBlockExpr:
		rb, ok := b.(*syntax.InlineBlockExpr)
		if !ok {
			return 0
		}
		if la.Type.Raw != rb.Type.Raw {
			return 0
		}
		if !stringSlicesEqual(
			normalizedBlockLabels(la.Type.Raw, la.Labels, d.leftAliases),
			normalizedBlockLabels(rb.Type.Raw, rb.Labels, d.rightAliases),
		) {
			return 0
		}
		if !la.BodyRef.IsZero() || !rb.BodyRef.IsZero() {
			if gapLenA == 1 && gapLenB == 1 {
				return 0.5
			}
			return 0
		}
		return 0.5 + 0.5*d.childItemsSimilarity(la.Items, rb.Items, la.Type.Raw, depth+1)
	case *syntax.CallExpr:
		rb, ok := b.(*syntax.CallExpr)
		if !ok || la.Callee.Raw != rb.Callee.Raw || len(la.Args) != len(rb.Args) {
			return 0
		}
		if len(la.Args) == 0 {
			return 1.0
		}
		matched := 0
		for i := range la.Args {
			if d.exprsEqual(la.Args[i], rb.Args[i], depth+1) {
				matched++
			}
		}
		return 0.5 + 0.5*float64(matched)/float64(len(la.Args))
	case *syntax.ListExpr:
		if _, ok := b.(*syntax.ListExpr); ok && gapLenA == 1 && gapLenB == 1 {
			return 0.5
		}
		return 0
	case *syntax.BlockBodyExpr:
		rb, ok := b.(*syntax.BlockBodyExpr)
		if !ok {
			return 0
		}
		s := d.childItemsSimilarity(la.Items, rb.Items, "", depth+1)
		if s > 0 {
			return s
		}
		if gapLenA == 1 && gapLenB == 1 {
			return 0.5
		}
		return 0
	default:
		// Scalar expressions: pair in a 1-to-1 single-element gap when both are scalars.
		if exprKindOf(a) == ExprScalar && exprKindOf(b) == ExprScalar && gapLenA == 1 && gapLenB == 1 {
			return 0.5
		}
		return 0
	}
}

func (d *differ) objectSimilarity(a, b *syntax.ObjectExpr, depth int) float64 {
	if len(a.Entries) == 0 || len(b.Entries) == 0 {
		return 0
	}
	mapA := make(map[string]syntax.Expr, len(a.Entries))
	for i := range a.Entries {
		mapA[a.Entries[i].KeyName()] = a.Entries[i].Value
	}
	mapB := make(map[string]syntax.Expr, len(b.Entries))
	for i := range b.Entries {
		mapB[b.Entries[i].KeyName()] = b.Entries[i].Value
	}
	shared := 0
	equalVals := 0
	for k, va := range mapA {
		if vb, ok := mapB[k]; ok {
			shared++
			if d.exprsEqual(va, vb, depth+1) {
				equalVals++
			}
		}
	}
	if shared == 0 {
		return 0
	}
	union := len(mapA) + len(mapB) - shared
	return 0.5*float64(shared)/float64(union) + 0.5*float64(equalVals)/float64(union)
}

func (d *differ) itemSimilarity(a, b syntax.Item, gapLenA, gapLenB, depth int) float64 {
	switch la := a.(type) {
	case *syntax.Block:
		rb, ok := b.(*syntax.Block)
		if !ok || la.Type.Raw != rb.Type.Raw {
			return 0
		}
		if len(la.Labels) != len(rb.Labels) {
			return 0
		}
		if len(la.Labels) > 0 {
			normA := normalizedBlockLabels(la.Type.Raw, la.Labels, d.leftAliases)
			normB := normalizedBlockLabels(rb.Type.Raw, rb.Labels, d.rightAliases)
			if !stringSlicesEqual(normA, normB) {
				return 0
			}
			// Same block type & matching labels (e.g. filter "x" typed a.V1 vs a.V2).
			return 0.6 + 0.4*d.childItemsSimilarity(la.Items, rb.Items, la.Type.Raw, depth+1)
		}
		// Unlabeled blocks (e.g. route, filter_chain, locality, endpoint).
		if !la.BodyRef.IsZero() || !rb.BodyRef.IsZero() {
			if gapLenA == 1 && gapLenB == 1 {
				return 0.5
			}
			return 0
		}
		score := d.childItemsSimilarity(la.Items, rb.Items, la.Type.Raw, depth+1)
		if la.Type.Raw == "route" {
			score += d.routeMatchBonus(la, rb, depth+1)
		}
		if score == 0 && len(la.Items) == 0 && len(rb.Items) == 0 && gapLenA == 1 && gapLenB == 1 {
			return 0.5
		}
		return score
	case *syntax.Attribute:
		rb, ok := b.(*syntax.Attribute)
		if ok && la.KeyName() == rb.KeyName() {
			return 1.0
		}
		return 0
	case *syntax.LetDecl:
		rb, ok := b.(*syntax.LetDecl)
		if ok && la.VarName() == rb.VarName() {
			return 1.0
		}
		return 0
	default:
		return 0
	}
}

func (d *differ) childItemsSimilarity(itemsA, itemsB []syntax.Item, parentType string, depth int) float64 {
	if len(itemsA) == 0 || len(itemsB) == 0 {
		return 0
	}
	mapA := make(map[string]syntax.Item, len(itemsA))
	for _, it := range itemsA {
		k := itemGroupKey(it, parentType, d.leftAliases)
		if _, exists := mapA[k]; !exists {
			mapA[k] = it
		}
	}
	mapB := make(map[string]syntax.Item, len(itemsB))
	for _, it := range itemsB {
		k := itemGroupKey(it, parentType, d.rightAliases)
		if _, exists := mapB[k]; !exists {
			mapB[k] = it
		}
	}
	shared := 0
	equalItems := 0
	for k, ia := range mapA {
		if ib, ok := mapB[k]; ok {
			shared++
			if d.itemsEqual(ia, ib, depth) {
				equalItems++
			}
		}
	}
	if shared == 0 {
		return 0
	}
	union := len(mapA) + len(mapB) - shared
	return 0.5*float64(shared)/float64(union) + 0.5*float64(equalItems)/float64(union)
}

func (d *differ) routeMatchBonus(a, b *syntax.Block, depth int) float64 {
	var matchA, matchB *syntax.Block
	for _, it := range a.Items {
		if blk, ok := it.(*syntax.Block); ok && blk.Type.Raw == "match" {
			matchA = blk
			break
		}
	}
	for _, it := range b.Items {
		if blk, ok := it.(*syntax.Block); ok && blk.Type.Raw == "match" {
			matchB = blk
			break
		}
	}
	if matchA == nil || matchB == nil {
		return 0
	}
	if d.itemsEqual(matchA, matchB, depth) {
		return 1.0
	}
	// Check if primary path matcher attribute (`prefix`, `exact`, `path`, `safe_regex`) equals.
	for _, key := range []string{"prefix", "exact", "path", "safe_regex"} {
		va := findBlockAttrValue(matchA, key)
		vb := findBlockAttrValue(matchB, key)
		if va != nil && vb != nil && d.exprsEqual(va, vb, depth+1) {
			return 0.75
		}
	}
	return 0
}

func findBlockAttrValue(blk *syntax.Block, key string) syntax.Expr {
	for _, it := range blk.Items {
		if attr, ok := it.(*syntax.Attribute); ok && attr.KeyName() == key {
			return attr.Value
		}
	}
	return nil
}

// =============================================================================
// DiffStats Computation
// =============================================================================

func computeItemStats(items []*ItemDiff) DiffStats {
	var stats DiffStats
	for _, it := range items {
		if it == nil {
			continue
		}
		switch it.Change {
		case Unchanged:
			stats.Unchanged++
		case Added:
			stats.Added++
		case Removed:
			stats.Removed++
		case Modified:
			switch it.Kind {
			case ItemAttribute:
				if it.ValueDiff != nil {
					addStats(&stats, computeExprStats(it.ValueDiff))
				} else {
					stats.Modified++
				}
			case ItemLetDecl:
				if it.LetDiff != nil {
					addStats(&stats, computeExprStats(it.LetDiff))
				} else {
					stats.Modified++
				}
			case ItemBlock:
				if it.HeaderChanged {
					stats.Modified++
				}
				if it.Children != nil {
					addStats(&stats, computeItemStats(it.Children))
				} else if !it.HeaderChanged {
					stats.Modified++
				}
			default:
				stats.Modified++
			}
		}
	}
	return stats
}

func computeExprStats(ed *ExprDiff) DiffStats {
	var stats DiffStats
	if ed == nil {
		return stats
	}
	switch ed.Change {
	case Unchanged:
		stats.Unchanged++
	case Added:
		stats.Added++
	case Removed:
		stats.Removed++
	case Modified:
		switch ed.Kind {
		case ExprList:
			if ed.Elements != nil {
				for _, el := range ed.Elements {
					addStats(&stats, computeExprStats(el))
				}
			} else {
				stats.Modified++
			}
		case ExprObject:
			if ed.Entries != nil {
				for _, ent := range ed.Entries {
					if ent == nil {
						continue
					}
					switch ent.Change {
					case Unchanged:
						stats.Unchanged++
					case Added:
						stats.Added++
					case Removed:
						stats.Removed++
					case Modified:
						if ent.ValueDiff != nil {
							addStats(&stats, computeExprStats(ent.ValueDiff))
						} else {
							stats.Modified++
						}
					}
				}
			} else {
				stats.Modified++
			}
		case ExprBlockBody, ExprInlineBlock:
			if ed.Children != nil {
				addStats(&stats, computeItemStats(ed.Children))
			} else {
				stats.Modified++
			}
		case ExprCall:
			if ed.Args != nil {
				for _, arg := range ed.Args {
					addStats(&stats, computeExprStats(arg))
				}
			} else {
				stats.Modified++
			}
		default:
			stats.Modified++
		}
	}
	return stats
}

func addStats(dst *DiffStats, src DiffStats) {
	dst.Added += src.Added
	dst.Removed += src.Removed
	dst.Modified += src.Modified
	dst.Unchanged += src.Unchanged
}
