package syntax

import (
	"fmt"
	"strings"
)

// MergeComments re-attaches user comments from existing onto a deep clone of
// target using structural block/attribute paths. Neither existing nor target is
// mutated. Any comments from existing that do not match a path in target are
// preserved losslessly in the returned File's EOFTrivia preceded by
// UnmatchedCommentsSentinel ("# ell:unmatched-comments").
func MergeComments(existing, target *File) *File {
	if target == nil {
		return nil
	}
	out := cloneFile(target)
	if existing == nil {
		return out
	}

	idx := extractCommentIndex(existing)
	attachCommentIndex(out, idx)
	appendUnmatchedOrphans(out, idx)
	return out
}

type commentBundle struct {
	key            string
	leading        []commentLine
	inlineTrailing string
	rbraceDangling []commentLine
	rbraceTrailing string
	matched        bool
}

func (b *commentBundle) hasComments() bool {
	return len(b.leading) > 0 || b.inlineTrailing != "" || len(b.rbraceDangling) > 0 || b.rbraceTrailing != ""
}

type commentIndex struct {
	header         []commentLine
	headerMatched  bool
	footer         []commentLine
	footerBlank    bool
	footerMatched  bool
	priorUnmatched []commentLine
	bundles        []*commentBundle
	byKey          map[string]*commentBundle
}

func (idx *commentIndex) addBundle(b *commentBundle) {
	if !b.hasComments() {
		return
	}
	if prev, exists := idx.byKey[b.key]; exists {
		prev.leading = appendComments(prev.leading, b.leading)
		if prev.inlineTrailing == "" {
			prev.inlineTrailing = b.inlineTrailing
		}
		prev.rbraceDangling = appendComments(prev.rbraceDangling, b.rbraceDangling)
		if prev.rbraceTrailing == "" {
			prev.rbraceTrailing = b.rbraceTrailing
		}
		return
	}
	idx.bundles = append(idx.bundles, b)
	idx.byKey[b.key] = b
}

func extractCommentIndex(existing *File) *commentIndex {
	idx := &commentIndex{
		byKey: make(map[string]*commentBundle),
	}

	// 1. Extract $file.header from existing.Items[0] leading comments separated
	// by >= 1 blank line from Items[0].
	var firstItemRemaining []commentLine
	hasFirstItemOverride := false
	if len(existing.Items) > 0 {
		lead := parseLeadingTrivia(leadingTriviaOfItem(existing.Items[0]))
		if len(lead.comments) > 0 {
			header, rest := splitFileHeaderComments(lead.comments)
			if len(header) > 0 {
				idx.header = header
				firstItemRemaining = rest
				hasFirstItemOverride = true
			}
		}
	}

	// 2. Walk items in deterministic pre-order.
	extractItemsComments(idx, "", existing.Items, hasFirstItemOverride, firstItemRemaining)

	// 3. Extract $file.footer and any pre-existing unmatched comments after
	// UnmatchedCommentsSentinel in existing.EOFTrivia.
	eofParsed := parseLeadingTrivia(existing.EOFTrivia)
	sentinelIdx := -1
	for i, c := range eofParsed.comments {
		if c.text == UnmatchedCommentsSentinel {
			sentinelIdx = i
			break
		}
	}
	if sentinelIdx == -1 {
		idx.footer = eofParsed.comments
		idx.footerBlank = eofParsed.hasBlankBefore
	} else {
		idx.footer = eofParsed.comments[:sentinelIdx]
		idx.footerBlank = eofParsed.hasBlankBefore
		for _, c := range eofParsed.comments[sentinelIdx+1:] {
			if c.text != UnmatchedCommentsSentinel {
				idx.priorUnmatched = append(idx.priorUnmatched, commentLine{text: c.text})
			}
		}
	}

	return idx
}

// splitFileHeaderComments splits leading comments on File.Items[0] into
// (headerComments, itemAttachedComments). Comments before the last blank line
// separating comments from Items[0] belong to "$file.header".
func splitFileHeaderComments(comments []commentLine) ([]commentLine, []commentLine) {
	lastBlank := -1
	for i, c := range comments {
		if c.blankAfter {
			lastBlank = i
		}
	}
	if lastBlank == -1 {
		return nil, comments
	}
	header := make([]commentLine, lastBlank+1)
	copy(header, comments[:lastBlank+1])
	header[len(header)-1].blankAfter = false
	var rest []commentLine
	if lastBlank+1 < len(comments) {
		rest = make([]commentLine, len(comments)-lastBlank-1)
		copy(rest, comments[lastBlank+1:])
	}
	return header, rest
}

type siblingCounter struct {
	attrCount           map[string]int
	letCount            map[string]int
	labeledBlockCount   map[string]int
	unlabeledBlockCount map[string]int
}

func newSiblingCounter() *siblingCounter {
	return &siblingCounter{
		attrCount:           make(map[string]int),
		letCount:            make(map[string]int),
		labeledBlockCount:   make(map[string]int),
		unlabeledBlockCount: make(map[string]int),
	}
}

func (c *siblingCounter) attrKey(parentPath, keyName string) string {
	n := c.attrCount[keyName]
	c.attrCount[keyName] = n + 1
	seg := "attr:" + keyName
	if n > 0 {
		seg = fmt.Sprintf("%s#%d", seg, n)
	}
	return joinStructPath(parentPath, seg)
}

func (c *siblingCounter) letKey(parentPath, varName string) string {
	n := c.letCount[varName]
	c.letCount[varName] = n + 1
	seg := "let:" + varName
	if n > 0 {
		seg = fmt.Sprintf("%s#%d", seg, n)
	}
	return joinStructPath(parentPath, seg)
}

func (c *siblingCounter) blockKey(parentPath, blockType string, labels []string) string {
	if len(labels) == 0 {
		n := c.unlabeledBlockCount[blockType]
		c.unlabeledBlockCount[blockType] = n + 1
		return joinStructPath(parentPath, fmt.Sprintf("block:%s#%d", blockType, n))
	}
	base := formatLabeledBlockSeg(blockType, labels)
	n := c.labeledBlockCount[base]
	c.labeledBlockCount[base] = n + 1
	seg := base
	if n > 0 {
		seg = fmt.Sprintf("%s#%d", base, n)
	}
	return joinStructPath(parentPath, seg)
}

func formatLabeledBlockSeg(blockType string, labels []string) string {
	var b strings.Builder
	b.WriteString("block:")
	b.WriteString(blockType)
	b.WriteByte('[')
	for i, lbl := range labels {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(quoteString(lbl))
	}
	b.WriteByte(']')
	return b.String()
}

func joinStructPath(parent, seg string) string {
	if parent == "" {
		return seg
	}
	return parent + "/" + seg
}

func extractItemsComments(idx *commentIndex, parentPath string, items []Item, overrideFirst bool, firstComments []commentLine) {
	extractItemsCommentsWithCommas(idx, parentPath, items, nil, overrideFirst, firstComments)
}

func extractItemsCommentsWithCommas(idx *commentIndex, parentPath string, items []Item, commas []Token, overrideFirst bool, firstComments []commentLine) {
	counter := newSiblingCounter()
	for i, item := range items {
		var leadComments []commentLine
		if i == 0 && overrideFirst {
			leadComments = firstComments
		} else {
			leadComments = parseLeadingTrivia(leadingTriviaOfItem(item)).comments
		}

		switch it := item.(type) {
		case *Attribute:
			key := counter.attrKey(parentPath, it.KeyName())
			extra := collectExtraComments(
				extractTrailingComment(it.Key.Trailing),
				it.Equals.Leading,
				extractTrailingComment(it.Equals.Trailing),
				firstLeadingOfExpr(it.Value),
			)
			valTrail := trailingCommentOfExpr(it.Value)
			var commaTrail string
			if i < len(commas) && !commas[i].IsZero() {
				extra = append(extra, parseLeadingTrivia(commas[i].Leading).comments...)
				commaTrail = extractTrailingComment(commas[i].Trailing)
			}
			inline := commaTrail
			if valTrail != "" {
				if inline == "" {
					inline = valTrail
				} else {
					extra = append(extra, commentLine{text: valTrail})
				}
			}
			idx.addBundle(&commentBundle{
				key:            key,
				leading:        appendComments(leadComments, extra),
				inlineTrailing: inline,
			})
			extractExprComments(idx, key, it.Value)

		case *LetDecl:
			key := counter.letKey(parentPath, it.VarName())
			var extra []commentLine
			if c := extractTrailingComment(it.Directive.Trailing); c != "" {
				extra = append(extra, commentLine{text: c})
			}
			extra = append(extra, parseLeadingTrivia(it.Name.Leading).comments...)
			extra = append(extra, collectExtraComments(
				extractTrailingComment(it.Name.Trailing),
				it.Equals.Leading,
				extractTrailingComment(it.Equals.Trailing),
				firstLeadingOfExpr(it.Value),
			)...)
			idx.addBundle(&commentBundle{
				key:            key,
				leading:        appendComments(leadComments, extra),
				inlineTrailing: trailingCommentOfExpr(it.Value),
			})
			extractExprComments(idx, key, it.Value)

		case *Block:
			key := counter.blockKey(parentPath, it.Type.Raw, it.LabelValues())
			var extra []commentLine
			if c := extractTrailingComment(it.Type.Trailing); c != "" {
				extra = append(extra, commentLine{text: c})
			}
			for _, lbl := range it.Labels {
				extra = append(extra, parseLeadingTrivia(lbl.Leading).comments...)
				if c := extractTrailingComment(lbl.Trailing); c != "" {
					extra = append(extra, commentLine{text: c})
				}
			}
			if !it.FoldedType.IsZero() {
				extra = append(extra, parseLeadingTrivia(it.FoldedType.Leading).comments...)
				if c := extractTrailingComment(it.FoldedType.Trailing); c != "" {
					extra = append(extra, commentLine{text: c})
				}
				for _, lbl := range it.FoldedLabels {
					extra = append(extra, parseLeadingTrivia(lbl.Leading).comments...)
					if c := extractTrailingComment(lbl.Trailing); c != "" {
						extra = append(extra, commentLine{text: c})
					}
				}
			}
			if !it.BodyRef.IsZero() {
				extra = append(extra, parseLeadingTrivia(it.BodyRef.Leading).comments...)
				idx.addBundle(&commentBundle{
					key:            key,
					leading:        appendComments(leadComments, extra),
					inlineTrailing: extractTrailingComment(it.BodyRef.Trailing),
				})
			} else {
				extra = append(extra, parseLeadingTrivia(it.LBrace.Leading).comments...)
				idx.addBundle(&commentBundle{
					key:            key,
					leading:        appendComments(leadComments, extra),
					inlineTrailing: extractTrailingComment(it.LBrace.Trailing),
					rbraceDangling: parseLeadingTrivia(it.RBrace.Leading).comments,
					rbraceTrailing: extractTrailingComment(it.RBrace.Trailing),
				})
				extractItemsComments(idx, key, it.Items, false, nil)
			}
		}
	}
}

func extractExprComments(idx *commentIndex, parentPath string, expr Expr) {
	switch e := expr.(type) {
	case *InlineBlockExpr:
		seg := inlineBlockPathSeg(e)
		key := joinStructPath(parentPath, seg)
		var extra []commentLine
		if c := extractTrailingComment(e.Type.Trailing); c != "" {
			extra = append(extra, commentLine{text: c})
		}
		for _, lbl := range e.Labels {
			extra = append(extra, parseLeadingTrivia(lbl.Leading).comments...)
			if c := extractTrailingComment(lbl.Trailing); c != "" {
				extra = append(extra, commentLine{text: c})
			}
		}
		if !e.BodyRef.IsZero() {
			extra = append(extra, parseLeadingTrivia(e.BodyRef.Leading).comments...)
			idx.addBundle(&commentBundle{
				key:     key,
				leading: extra,
			})
		} else {
			extra = append(extra, parseLeadingTrivia(e.LBrace.Leading).comments...)
			idx.addBundle(&commentBundle{
				key:            key,
				leading:        extra,
				inlineTrailing: extractTrailingComment(e.LBrace.Trailing),
				rbraceDangling: parseLeadingTrivia(e.RBrace.Leading).comments,
			})
			extractItemsComments(idx, key, e.Items, false, nil)
		}

	case *BlockBodyExpr:
		idx.addBundle(&commentBundle{
			key:            parentPath + "/$body",
			inlineTrailing: extractTrailingComment(e.LBrace.Trailing),
			rbraceDangling: parseLeadingTrivia(e.RBrace.Leading).comments,
		})
		extractItemsCommentsWithCommas(idx, parentPath, e.Items, e.Commas, false, nil)

	case *ObjectExpr:
		idx.addBundle(&commentBundle{
			key:            parentPath + "/$object",
			inlineTrailing: extractTrailingComment(e.LBrace.Trailing),
			rbraceDangling: parseLeadingTrivia(e.RBrace.Leading).comments,
		})
		entryCounts := make(map[string]int)
		for i := range e.Entries {
			ent := &e.Entries[i]
			kname := ent.KeyName()
			n := entryCounts[kname]
			entryCounts[kname] = n + 1
			seg := "entry:" + kname
			if n > 0 {
				seg = fmt.Sprintf("%s#%d", seg, n)
			}
			entryKey := joinStructPath(parentPath, seg)
			lead := parseLeadingTrivia(ent.Key.Leading).comments
			extra := collectExtraComments(
				extractTrailingComment(ent.Key.Trailing),
				ent.Equals.Leading,
				extractTrailingComment(ent.Equals.Trailing),
				firstLeadingOfExpr(ent.Value),
			)
			inline := extractTrailingComment(ent.Comma.Trailing)
			if inline == "" {
				inline = trailingCommentOfExpr(ent.Value)
			}
			idx.addBundle(&commentBundle{
				key:            entryKey,
				leading:        appendComments(lead, extra),
				inlineTrailing: inline,
			})
			extractExprComments(idx, entryKey, ent.Value)
		}

	case *ListExpr:
		idx.addBundle(&commentBundle{
			key:            parentPath + "/$list",
			inlineTrailing: extractTrailingComment(e.LBracket.Trailing),
			rbraceDangling: parseLeadingTrivia(e.RBracket.Leading).comments,
		})
		for i, elem := range e.Elements {
			elemKey := joinStructPath(parentPath, fmt.Sprintf("elem#%d", i))
			lead := parseLeadingTrivia(firstLeadingOfExpr(elem)).comments
			var inline string
			if i < len(e.Commas) {
				inline = extractTrailingComment(e.Commas[i].Trailing)
			}
			if inline == "" {
				inline = trailingCommentOfExpr(elem)
			}
			idx.addBundle(&commentBundle{
				key:            elemKey,
				leading:        lead,
				inlineTrailing: inline,
			})
			extractExprComments(idx, elemKey, elem)
		}

	case *ConcatStringExpr:
		idx.addBundle(&commentBundle{
			key:            parentPath + "/$concat",
			inlineTrailing: extractTrailingComment(e.LParen.Trailing),
			rbraceDangling: parseLeadingTrivia(e.RParen.Leading).comments,
		})
		for i, part := range e.Parts {
			partKey := joinStructPath(parentPath, fmt.Sprintf("part#%d", i))
			idx.addBundle(&commentBundle{
				key:            partKey,
				leading:        parseLeadingTrivia(part.Leading).comments,
				inlineTrailing: extractTrailingComment(part.Trailing),
			})
		}

	case *CallExpr:
		for i, arg := range e.Args {
			argKey := joinStructPath(parentPath, fmt.Sprintf("arg#%d", i))
			extractExprComments(idx, argKey, arg)
		}
	}
}

func inlineBlockPathSeg(e *InlineBlockExpr) string {
	labels := e.LabelValues()
	if len(labels) == 0 {
		return "block:" + e.Type.Raw + "#0"
	}
	return formatLabeledBlockSeg(e.Type.Raw, labels)
}

func attachCommentIndex(out *File, idx *commentIndex) {
	// Attach item/expression comments first.
	attachItemsComments(idx, "", out.Items)

	// Attach $file.header before out.Items[0] (or to EOFTrivia if target is empty).
	if len(idx.header) > 0 {
		idx.headerMatched = true
		if len(out.Items) > 0 {
			if tok := firstTokenPtrOfItem(out.Items[0]); tok != nil {
				hdrTrivia := commentsToTrivia(idx.header, true)
				tok.Leading = prependDedupHeaderTrivia(tok.Leading, hdrTrivia)
			}
		} else {
			out.EOFTrivia = append(out.EOFTrivia, commentsToTrivia(idx.header, false)...)
		}
	}

	// Attach $file.footer to out.EOFTrivia.
	if len(idx.footer) > 0 {
		idx.footerMatched = true
		if len(out.Items) > 0 && idx.footerBlank {
			out.EOFTrivia = append(out.EOFTrivia, Trivia{Kind: TriviaNewline, Text: "\n"})
		} else if len(out.EOFTrivia) > 0 {
			out.EOFTrivia = append(out.EOFTrivia, Trivia{Kind: TriviaNewline, Text: "\n"})
		}
		out.EOFTrivia = append(out.EOFTrivia, commentsToTrivia(idx.footer, false)...)
	}
}

func attachItemsComments(idx *commentIndex, parentPath string, items []Item) {
	counter := newSiblingCounter()
	for _, item := range items {
		switch it := item.(type) {
		case *Attribute:
			key := counter.attrKey(parentPath, it.KeyName())
			if b, ok := idx.byKey[key]; ok {
				b.matched = true
				if len(b.leading) > 0 {
					it.Key.Leading = insertLeadingCommentsAfterBlank(it.Key.Leading, b.leading)
				}
				if b.inlineTrailing != "" {
					if last := lastTokenPtrOfExpr(it.Value); last != nil {
						last.Trailing = appendInlineComment(last.Trailing, b.inlineTrailing)
					}
				}
			}
			attachExprComments(idx, key, it.Value)

		case *LetDecl:
			key := counter.letKey(parentPath, it.VarName())
			if b, ok := idx.byKey[key]; ok {
				b.matched = true
				if len(b.leading) > 0 {
					it.Directive.Leading = insertLeadingCommentsAfterBlank(it.Directive.Leading, b.leading)
				}
				if b.inlineTrailing != "" {
					if last := lastTokenPtrOfExpr(it.Value); last != nil {
						last.Trailing = appendInlineComment(last.Trailing, b.inlineTrailing)
					}
				}
			}
			attachExprComments(idx, key, it.Value)

		case *Block:
			key := counter.blockKey(parentPath, it.Type.Raw, it.LabelValues())
			if b, ok := idx.byKey[key]; ok {
				b.matched = true
				if len(b.leading) > 0 {
					it.Type.Leading = insertLeadingCommentsAfterBlank(it.Type.Leading, b.leading)
				}
				if !it.BodyRef.IsZero() {
					inline := b.inlineTrailing
					if inline == "" {
						inline = b.rbraceTrailing
					}
					if inline != "" {
						it.BodyRef.Trailing = appendInlineComment(it.BodyRef.Trailing, inline)
					}
				} else {
					if b.inlineTrailing != "" {
						it.LBrace.Trailing = appendInlineComment(it.LBrace.Trailing, b.inlineTrailing)
					}
					if len(b.rbraceDangling) > 0 {
						it.RBrace.Leading = insertLeadingCommentsAfterBlank(it.RBrace.Leading, b.rbraceDangling)
					}
					if b.rbraceTrailing != "" {
						it.RBrace.Trailing = appendInlineComment(it.RBrace.Trailing, b.rbraceTrailing)
					}
				}
			}
			if it.BodyRef.IsZero() {
				attachItemsComments(idx, key, it.Items)
			}
		}
	}
}

func attachExprComments(idx *commentIndex, parentPath string, expr Expr) {
	switch e := expr.(type) {
	case *InlineBlockExpr:
		key := joinStructPath(parentPath, inlineBlockPathSeg(e))
		if b, ok := idx.byKey[key]; ok {
			b.matched = true
			if len(b.leading) > 0 {
				e.Type.Leading = insertLeadingCommentsAfterBlank(e.Type.Leading, b.leading)
			}
			if e.BodyRef.IsZero() {
				if b.inlineTrailing != "" {
					e.LBrace.Trailing = appendInlineComment(e.LBrace.Trailing, b.inlineTrailing)
				}
				if len(b.rbraceDangling) > 0 {
					e.RBrace.Leading = insertLeadingCommentsAfterBlank(e.RBrace.Leading, b.rbraceDangling)
				}
			}
		}
		if e.BodyRef.IsZero() {
			attachItemsComments(idx, key, e.Items)
		}

	case *BlockBodyExpr:
		if b, ok := idx.byKey[parentPath+"/$body"]; ok {
			b.matched = true
			if b.inlineTrailing != "" {
				e.LBrace.Trailing = appendInlineComment(e.LBrace.Trailing, b.inlineTrailing)
			}
			if len(b.rbraceDangling) > 0 {
				e.RBrace.Leading = insertLeadingCommentsAfterBlank(e.RBrace.Leading, b.rbraceDangling)
			}
		}
		attachItemsComments(idx, parentPath, e.Items)

	case *ObjectExpr:
		if b, ok := idx.byKey[parentPath+"/$object"]; ok {
			b.matched = true
			if b.inlineTrailing != "" {
				e.LBrace.Trailing = appendInlineComment(e.LBrace.Trailing, b.inlineTrailing)
			}
			if len(b.rbraceDangling) > 0 {
				e.RBrace.Leading = insertLeadingCommentsAfterBlank(e.RBrace.Leading, b.rbraceDangling)
			}
		}
		entryCounts := make(map[string]int)
		for i := range e.Entries {
			ent := &e.Entries[i]
			kname := ent.KeyName()
			n := entryCounts[kname]
			entryCounts[kname] = n + 1
			seg := "entry:" + kname
			if n > 0 {
				seg = fmt.Sprintf("%s#%d", seg, n)
			}
			entryKey := joinStructPath(parentPath, seg)
			if b, ok := idx.byKey[entryKey]; ok {
				b.matched = true
				if len(b.leading) > 0 {
					ent.Key.Leading = insertLeadingCommentsAfterBlank(ent.Key.Leading, b.leading)
				}
				if b.inlineTrailing != "" {
					if !ent.Comma.IsZero() {
						ent.Comma.Trailing = appendInlineComment(ent.Comma.Trailing, b.inlineTrailing)
					} else if last := lastTokenPtrOfExpr(ent.Value); last != nil {
						last.Trailing = appendInlineComment(last.Trailing, b.inlineTrailing)
					}
				}
			}
			attachExprComments(idx, entryKey, ent.Value)
		}

	case *ListExpr:
		if b, ok := idx.byKey[parentPath+"/$list"]; ok {
			b.matched = true
			if b.inlineTrailing != "" {
				e.LBracket.Trailing = appendInlineComment(e.LBracket.Trailing, b.inlineTrailing)
			}
			if len(b.rbraceDangling) > 0 {
				e.RBracket.Leading = insertLeadingCommentsAfterBlank(e.RBracket.Leading, b.rbraceDangling)
			}
		}
		for i, elem := range e.Elements {
			elemKey := joinStructPath(parentPath, fmt.Sprintf("elem#%d", i))
			if b, ok := idx.byKey[elemKey]; ok {
				b.matched = true
				if len(b.leading) > 0 {
					if first := firstTokenPtrOfExpr(elem); first != nil {
						first.Leading = insertLeadingCommentsAfterBlank(first.Leading, b.leading)
					}
				}
				if b.inlineTrailing != "" {
					if i < len(e.Commas) && !e.Commas[i].IsZero() {
						e.Commas[i].Trailing = appendInlineComment(e.Commas[i].Trailing, b.inlineTrailing)
					} else if last := lastTokenPtrOfExpr(elem); last != nil {
						last.Trailing = appendInlineComment(last.Trailing, b.inlineTrailing)
					}
				}
			}
			attachExprComments(idx, elemKey, elem)
		}

	case *ConcatStringExpr:
		if b, ok := idx.byKey[parentPath+"/$concat"]; ok {
			b.matched = true
			if b.inlineTrailing != "" {
				e.LParen.Trailing = appendInlineComment(e.LParen.Trailing, b.inlineTrailing)
			}
			if len(b.rbraceDangling) > 0 {
				e.RParen.Leading = insertLeadingCommentsAfterBlank(e.RParen.Leading, b.rbraceDangling)
			}
		}
		for i := range e.Parts {
			partKey := joinStructPath(parentPath, fmt.Sprintf("part#%d", i))
			if b, ok := idx.byKey[partKey]; ok {
				b.matched = true
				if len(b.leading) > 0 {
					e.Parts[i].Leading = insertLeadingCommentsAfterBlank(e.Parts[i].Leading, b.leading)
				}
				if b.inlineTrailing != "" {
					e.Parts[i].Trailing = appendInlineComment(e.Parts[i].Trailing, b.inlineTrailing)
				}
			}
		}

	case *CallExpr:
		for i, arg := range e.Args {
			argKey := joinStructPath(parentPath, fmt.Sprintf("arg#%d", i))
			attachExprComments(idx, argKey, arg)
		}
	}
}

func appendUnmatchedOrphans(out *File, idx *commentIndex) {
	var orphans []string
	addOrphan := func(txt string) {
		if txt == "" || txt == UnmatchedCommentsSentinel {
			return
		}
		orphans = append(orphans, txt)
	}
	for _, b := range idx.bundles {
		if b.matched {
			continue
		}
		for _, c := range b.leading {
			addOrphan(c.text)
		}
		addOrphan(b.inlineTrailing)
		for _, c := range b.rbraceDangling {
			addOrphan(c.text)
		}
		addOrphan(b.rbraceTrailing)
	}
	for _, c := range idx.priorUnmatched {
		addOrphan(c.text)
	}
	if len(orphans) == 0 {
		return
	}

	// Separate from preceding file content or footer trivia by a blank line.
	if len(out.Items) > 0 || len(out.EOFTrivia) > 0 {
		out.EOFTrivia = append(out.EOFTrivia, Trivia{Kind: TriviaNewline, Text: "\n"})
	}
	out.EOFTrivia = append(out.EOFTrivia,
		Trivia{Kind: TriviaComment, Text: UnmatchedCommentsSentinel},
		Trivia{Kind: TriviaNewline, Text: "\n"},
	)
	for _, txt := range orphans {
		out.EOFTrivia = append(out.EOFTrivia,
			Trivia{Kind: TriviaComment, Text: txt},
			Trivia{Kind: TriviaNewline, Text: "\n"},
		)
	}
}

func commentsToTrivia(comments []commentLine, trailingBlank bool) []Trivia {
	var out []Trivia
	for i, c := range comments {
		out = append(out,
			Trivia{Kind: TriviaComment, Text: c.text},
			Trivia{Kind: TriviaNewline, Text: "\n"},
		)
		if c.blankAfter && i < len(comments)-1 {
			out = append(out, Trivia{Kind: TriviaNewline, Text: "\n"})
		}
	}
	if trailingBlank && len(comments) > 0 {
		out = append(out, Trivia{Kind: TriviaNewline, Text: "\n"})
	}
	return out
}

// insertLeadingCommentsAfterBlank inserts comments into existing Leading trivia
// right after any leading blank-line trivia (preserving WithBlankLineBefore
// separation above the comment block) while deduplicating identical comment lines.
func insertLeadingCommentsAfterBlank(existing []Trivia, comments []commentLine) []Trivia {
	existingSet := make(map[string]bool)
	for _, tr := range existing {
		if tr.Kind == TriviaComment {
			existingSet[strings.TrimRight(tr.Text, " \t")] = true
		}
	}

	var filtered []commentLine
	for _, c := range comments {
		if !existingSet[c.text] {
			filtered = append(filtered, c)
		}
	}
	if len(filtered) == 0 {
		return existing
	}

	// Split existing leading trivia at the end of initial blank-line/whitespace prefix
	// before any existing comments.
	splitIdx := 0
	for splitIdx < len(existing) && existing[splitIdx].Kind != TriviaComment {
		splitIdx++
	}

	inserted := commentsToTrivia(filtered, false)
	res := make([]Trivia, 0, len(existing)+len(inserted))
	res = append(res, existing[:splitIdx]...)
	res = append(res, inserted...)
	res = append(res, existing[splitIdx:]...)
	return res
}

func prependDedupHeaderTrivia(existing []Trivia, hdrTrivia []Trivia) []Trivia {
	existingSet := make(map[string]bool)
	for _, tr := range existing {
		if tr.Kind == TriviaComment {
			existingSet[strings.TrimRight(tr.Text, " \t")] = true
		}
	}
	hasNew := false
	for _, tr := range hdrTrivia {
		if tr.Kind == TriviaComment && !existingSet[tr.Text] {
			hasNew = true
			break
		}
	}
	if !hasNew {
		return existing
	}
	// Strip leading blank lines from existing so we don't emit double blank lines
	// between header and item.
	start := 0
	for start < len(existing) && (existing[start].Kind == TriviaNewline || existing[start].Kind == TriviaWhitespace) {
		start++
	}
	res := make([]Trivia, 0, len(hdrTrivia)+len(existing)-start)
	res = append(res, hdrTrivia...)
	res = append(res, existing[start:]...)
	return res
}

func appendInlineComment(existing []Trivia, comment string) []Trivia {
	if comment == "" {
		return existing
	}
	if extractTrailingComment(existing) != "" {
		return existing
	}
	// Insert before any trailing newline so Roslyn trailing invariant holds.
	nlIdx := -1
	for i, tr := range existing {
		if tr.Kind == TriviaNewline {
			nlIdx = i
			break
		}
	}
	added := []Trivia{
		{Kind: TriviaWhitespace, Text: " "},
		{Kind: TriviaComment, Text: comment},
	}
	if nlIdx == -1 {
		res := make([]Trivia, 0, len(existing)+len(added))
		res = append(res, existing...)
		res = append(res, added...)
		return res
	}
	res := make([]Trivia, 0, len(existing)+len(added))
	res = append(res, existing[:nlIdx]...)
	res = append(res, added...)
	res = append(res, existing[nlIdx:]...)
	return res
}

// --- Deep cloning helpers (keeps MergeComments 100% pure / non-mutating) ---

func cloneTrivia(src []Trivia) []Trivia {
	if len(src) == 0 {
		return nil
	}
	dst := make([]Trivia, len(src))
	copy(dst, src)
	return dst
}

func cloneToken(tok Token) Token {
	return Token{
		Kind:     tok.Kind,
		Raw:      tok.Raw,
		Leading:  cloneTrivia(tok.Leading),
		Trailing: cloneTrivia(tok.Trailing),
		Span:     tok.Span,
	}
}

func cloneTokens(src []Token) []Token {
	if len(src) == 0 {
		return nil
	}
	dst := make([]Token, len(src))
	for i, t := range src {
		dst[i] = cloneToken(t)
	}
	return dst
}

// CloneFile returns a deep clone of f.
func CloneFile(f *File) *File {
	return cloneFile(f)
}

// CloneItem returns a deep clone of it.
func CloneItem(it Item) Item {
	return cloneItem(it)
}

// CloneExpr returns a deep clone of e.
func CloneExpr(e Expr) Expr {
	return cloneExpr(e)
}

func cloneFile(f *File) *File {
	if f == nil {
		return nil
	}
	items := make([]Item, len(f.Items))
	for i, it := range f.Items {
		items[i] = cloneItem(it)
	}
	return &File{
		Path:      f.Path,
		Items:     items,
		EOFTrivia: cloneTrivia(f.EOFTrivia),
		Span:      f.Span,
	}
}

func cloneItem(item Item) Item {
	switch it := item.(type) {
	case *Attribute:
		return &Attribute{
			Key:    cloneToken(it.Key),
			Equals: cloneToken(it.Equals),
			Value:  cloneExpr(it.Value),
			Span:   it.Span,
		}
	case *LetDecl:
		return &LetDecl{
			Directive: cloneToken(it.Directive),
			Name:      cloneToken(it.Name),
			Equals:    cloneToken(it.Equals),
			Value:     cloneExpr(it.Value),
			Span:      it.Span,
		}
	case *Block:
		children := make([]Item, len(it.Items))
		for i, ch := range it.Items {
			children[i] = cloneItem(ch)
		}
		return &Block{
			Type:         cloneToken(it.Type),
			Labels:       cloneTokens(it.Labels),
			FoldedType:   cloneToken(it.FoldedType),
			FoldedLabels: cloneTokens(it.FoldedLabels),
			BodyRef:      cloneToken(it.BodyRef),
			LBrace:       cloneToken(it.LBrace),
			Items:        children,
			RBrace:       cloneToken(it.RBrace),
			Span:         it.Span,
		}
	case *BadItem:
		return &BadItem{
			Tokens: cloneTokens(it.Tokens),
			Span:   it.Span,
		}
	default:
		return nil
	}
}

func cloneExpr(expr Expr) Expr {
	switch e := expr.(type) {
	case *LiteralExpr:
		return &LiteralExpr{
			Kind:     e.Kind,
			Token:    cloneToken(e.Token),
			StrVal:   e.StrVal,
			BoolVal:  e.BoolVal,
			FloatVal: e.FloatVal,
			Span:     e.Span,
		}
	case *ConcatStringExpr:
		return &ConcatStringExpr{
			LParen: cloneToken(e.LParen),
			Parts:  cloneTokens(e.Parts),
			RParen: cloneToken(e.RParen),
			Value:  e.Value,
			Span:   e.Span,
		}
	case *IdentExpr:
		return &IdentExpr{
			Token: cloneToken(e.Token),
			Span:  e.Span,
		}
	case *VarRefExpr:
		return &VarRefExpr{
			Token: cloneToken(e.Token),
			Span:  e.Span,
		}
	case *BlockBodyExpr:
		children := make([]Item, len(e.Items))
		for i, ch := range e.Items {
			children[i] = cloneItem(ch)
		}
		return &BlockBodyExpr{
			LBrace: cloneToken(e.LBrace),
			Items:  children,
			Commas: cloneTokens(e.Commas),
			RBrace: cloneToken(e.RBrace),
			Span:   e.Span,
		}
	case *DurationExpr:
		return &DurationExpr{
			Token:   cloneToken(e.Token),
			Seconds: e.Seconds,
			Nanos:   e.Nanos,
			Span:    e.Span,
		}
	case *ByteSizeExpr:
		return &ByteSizeExpr{
			Token: cloneToken(e.Token),
			Bytes: e.Bytes,
			Unit:  e.Unit,
			Span:  e.Span,
		}
	case *ListExpr:
		elems := make([]Expr, len(e.Elements))
		for i, el := range e.Elements {
			elems[i] = cloneExpr(el)
		}
		return &ListExpr{
			LBracket: cloneToken(e.LBracket),
			Elements: elems,
			Commas:   cloneTokens(e.Commas),
			RBracket: cloneToken(e.RBracket),
			Span:     e.Span,
		}
	case *ObjectExpr:
		entries := make([]ObjectEntry, len(e.Entries))
		for i, ent := range e.Entries {
			entries[i] = ObjectEntry{
				Key:    cloneToken(ent.Key),
				Equals: cloneToken(ent.Equals),
				Value:  cloneExpr(ent.Value),
				Comma:  cloneToken(ent.Comma),
				Span:   ent.Span,
			}
		}
		return &ObjectExpr{
			LBrace:  cloneToken(e.LBrace),
			Entries: entries,
			RBrace:  cloneToken(e.RBrace),
			Span:    e.Span,
		}
	case *CallExpr:
		args := make([]Expr, len(e.Args))
		for i, a := range e.Args {
			args[i] = cloneExpr(a)
		}
		return &CallExpr{
			Callee: cloneToken(e.Callee),
			LParen: cloneToken(e.LParen),
			Args:   args,
			Commas: cloneTokens(e.Commas),
			RParen: cloneToken(e.RParen),
			Span:   e.Span,
		}
	case *InlineBlockExpr:
		children := make([]Item, len(e.Items))
		for i, ch := range e.Items {
			children[i] = cloneItem(ch)
		}
		return &InlineBlockExpr{
			Type:    cloneToken(e.Type),
			Labels:  cloneTokens(e.Labels),
			BodyRef: cloneToken(e.BodyRef),
			LBrace:  cloneToken(e.LBrace),
			Items:   children,
			RBrace:  cloneToken(e.RBrace),
			Span:    e.Span,
		}
	case *BadExpr:
		return &BadExpr{
			Tokens: cloneTokens(e.Tokens),
			Span:   e.Span,
		}
	default:
		return nil
	}
}
