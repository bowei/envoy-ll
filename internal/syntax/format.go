package syntax

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/envoy-little-lang/ell/internal/diag"
)

const (
	maxInlineLineWidth    = 80
	maxEqualsAlignPadding = 20
)

// FormatSource parses src and formats it canonically. If Parse produces any
// SeverityError diagnostic, FormatSource returns (nil, diags) so callers such
// as `ell fmt -w` never overwrite a file containing syntax errors.
// Warnings (e.g., W1001 BOM, W1002 micro-unit) do not block formatting.
func FormatSource(filename string, src []byte) ([]byte, []diag.Diagnostic) {
	file, diags := Parse(filename, src)
	if diag.HasErrors(diags) {
		return nil, diags
	}
	return Format(file), diags
}

// Format canonically prints a parsed or synthesized *File CST into UTF-8 ELL
// source bytes using 2-space indentation, LF line endings, and a single
// trailing newline (or empty slice for an empty comment-free file).
func Format(file *File) []byte {
	if file == nil {
		return []byte{}
	}
	var f formatter
	if !file.Span.IsZero() && file.Span.End.Offset > 0 {
		f.buf.Grow(file.Span.End.Offset + file.Span.End.Offset/8)
	}
	f.formatFile(file)
	return f.buf.Bytes()
}

type formatter struct {
	buf     bytes.Buffer
	lineCol int
}

func (f *formatter) writeString(s string) {
	f.buf.WriteString(s)
	if idx := strings.LastIndexByte(s, '\n'); idx >= 0 {
		f.lineCol = utf8.RuneCountInString(s[idx+1:])
	} else {
		f.lineCol += utf8.RuneCountInString(s)
	}
}

func (f *formatter) writeByte(b byte) {
	f.buf.WriteByte(b)
	if b == '\n' {
		f.lineCol = 0
	} else {
		f.lineCol++
	}
}

func (f *formatter) writeIndent(depth int) {
	for i := 0; i < depth; i++ {
		f.buf.WriteString("  ")
	}
	f.lineCol += depth * 2
}

func (f *formatter) writeSpaces(n int) {
	for i := 0; i < n; i++ {
		f.buf.WriteByte(' ')
	}
	f.lineCol += n
}

// computeAlignPadding computes extra alignment spaces (0..maxEqualsAlignPadding)
// before '=' for a contiguous run of single-line attributes or object entries.
// Keys within maxEqualsAlignPadding runes of the shortest key align to the
// widest such key; longer outlier keys receive 0 extra spaces.
func computeAlignPadding(widths []int) []int {
	if len(widths) < 2 {
		return nil
	}
	minW := widths[0]
	for _, w := range widths[1:] {
		if w < minW {
			minW = w
		}
	}
	targetW := minW
	for _, w := range widths {
		if w-minW <= maxEqualsAlignPadding && w > targetW {
			targetW = w
		}
	}
	if targetW == minW {
		return nil
	}
	pads := make([]int, len(widths))
	for i, w := range widths {
		if w <= targetW {
			pads[i] = targetW - w
		}
	}
	return pads
}

type alignCandidate struct {
	idx    int
	keyLen int
	expr   Expr
}

// exprFormatsSingleLine reports whether expr formats without any embedded
// newline when emitted at the given starting column. It short-circuits in O(1)
// on any multi-line composite node (never recursively formatting large subtrees).
func exprFormatsSingleLine(expr Expr, valueCol int) bool {
	_, ok := exprSingleLineWidth(expr, valueCol)
	return ok
}

// exprSingleLineWidth returns the rune width of expr when it formats on a single
// line starting at valueCol, or (0, false) if it formats across multiple lines.
func exprSingleLineWidth(expr Expr, valueCol int) (int, bool) {
	if expr == nil {
		return 0, true
	}
	switch e := expr.(type) {
	case *LiteralExpr:
		if e.Kind == LiteralString && e.Token.Kind == TokenRawString {
			return 0, false
		}
		s, ok := tryFormatExprInline(e)
		if !ok {
			return 0, false
		}
		return utf8.RuneCountInString(s), true
	case *IdentExpr:
		return utf8.RuneCountInString(e.Token.Raw), true
	case *VarRefExpr:
		return utf8.RuneCountInString(e.Token.Raw), true
	case *BlockBodyExpr:
		if len(e.Items) == 0 && extractTrailingComment(e.LBrace.Trailing) == "" && len(parseLeadingTrivia(e.RBrace.Leading).comments) == 0 {
			return 2, true // "{}"
		}
		return 0, false
	case *DurationExpr:
		return utf8.RuneCountInString(normalizeDurationRaw(e.Token.Raw)), true
	case *ByteSizeExpr:
		return utf8.RuneCountInString(e.Token.Raw), true
	case *ConcatStringExpr:
		return 0, false
	case *BadExpr:
		w := 0
		for i, tok := range e.Tokens {
			if i > 0 {
				w++
			}
			w += utf8.RuneCountInString(tok.Raw)
		}
		return w, true
	case *InlineBlockExpr:
		s, ok := tryFormatExprInline(e)
		if !ok {
			return 0, false
		}
		w := utf8.RuneCountInString(s)
		if e.BodyRef.IsZero() && len(e.Items) > 0 && valueCol+w > maxInlineLineWidth {
			return 0, false
		}
		return w, true
	case *ListExpr:
		if len(e.Elements) == 0 && extractTrailingComment(e.LBracket.Trailing) == "" && len(parseLeadingTrivia(e.RBracket.Leading).comments) == 0 {
			return 2, true // "[]"
		}
		s, ok := tryFormatListInline(e)
		if !ok {
			return 0, false
		}
		w := utf8.RuneCountInString(s)
		if valueCol+w > maxInlineLineWidth {
			return 0, false
		}
		return w, true
	case *ObjectExpr:
		if len(e.Entries) == 0 && extractTrailingComment(e.LBrace.Trailing) == "" && len(parseLeadingTrivia(e.RBrace.Leading).comments) == 0 {
			return 2, true // "{}"
		}
		s, ok := tryFormatObjectInline(e)
		if !ok {
			return 0, false
		}
		w := utf8.RuneCountInString(s)
		if valueCol+w > maxInlineLineWidth {
			return 0, false
		}
		return w, true
	case *CallExpr:
		if callHasInternalComments(e) {
			return 0, false
		}
		w := utf8.RuneCountInString(e.Callee.Raw) + 1 // callee + "("
		for i, arg := range e.Args {
			if i > 0 {
				w += 2 // ", "
			}
			aw, ok := exprSingleLineWidth(arg, valueCol+w)
			if !ok {
				return 0, false
			}
			w += aw
		}
		w++ // ")"
		return w, true
	default:
		return 0, false
	}
}

// applyAlignedRun computes Option B padding for a contiguous run of single-line
// candidates, writing results into pads. If padding would push any composite
// value over maxInlineLineWidth into multi-line layout, that candidate is
// excluded (acting as a run break with pad 0) and both sub-runs are solved.
func applyAlignedRun(run []alignCandidate, depth int, pads []int) {
	if len(run) < 2 {
		return
	}
	widths := make([]int, len(run))
	for i, c := range run {
		widths[i] = c.keyLen
	}
	runPads := computeAlignPadding(widths)
	if runPads == nil {
		return
	}
	indentWidth := depth * 2
	for i, c := range run {
		if runPads[i] == 0 {
			continue
		}
		valueCol := indentWidth + c.keyLen + runPads[i] + 3 // " = "
		if !exprFormatsSingleLine(c.expr, valueCol) {
			applyAlignedRun(run[:i], depth, pads)
			applyAlignedRun(run[i+1:], depth, pads)
			return
		}
	}
	for i, c := range run {
		pads[c.idx] = runPads[i]
	}
}

type commentAlignCandidate struct {
	idx       int
	codeWidth int
}

// applyCommentAlignRun computes Option B extra padding (<= maxEqualsAlignPadding)
// before inline trailing '#' comments on a contiguous run of single-line items.
func applyCommentAlignRun(run []commentAlignCandidate, commentPads []int) {
	if len(run) < 2 {
		return
	}
	widths := make([]int, len(run))
	for i, c := range run {
		widths[i] = c.codeWidth
	}
	runPads := computeAlignPadding(widths)
	if runPads == nil {
		return
	}
	for i, c := range run {
		commentPads[c.idx] = runPads[i]
	}
}

func indentStr(depth int) string {
	return strings.Repeat("  ", depth)
}

type commentLine struct {
	text       string
	blankAfter bool
}

type parsedLeading struct {
	hasBlankBefore bool
	comments       []commentLine
}

// parseLeadingTrivia interprets Roslyn-style Leading (or EOF) trivia into
// leading blank-line intent and ordered comment lines (clamped to 0 or 1 blank
// line between comment groups).
func parseLeadingTrivia(trivia []Trivia) parsedLeading {
	var res parsedLeading
	lineHasComment := false
	for _, tr := range trivia {
		switch tr.Kind {
		case TriviaWhitespace:
			// Ignore horizontal indentation.
		case TriviaComment:
			txt := strings.TrimRight(tr.Text, " \t")
			res.comments = append(res.comments, commentLine{text: txt})
			lineHasComment = true
		case TriviaNewline:
			if lineHasComment {
				lineHasComment = false
			} else {
				if len(res.comments) == 0 {
					res.hasBlankBefore = true
				} else {
					res.comments[len(res.comments)-1].blankAfter = true
				}
			}
		}
	}
	return res
}

func extractTrailingComment(trivia []Trivia) string {
	for _, tr := range trivia {
		if tr.Kind == TriviaComment {
			return strings.TrimRight(tr.Text, " \t")
		}
	}
	return ""
}

func hasAnyCommentTrivia(trivia []Trivia) bool {
	for _, tr := range trivia {
		if tr.Kind == TriviaComment {
			return true
		}
	}
	return false
}

func (f *formatter) emitComments(comments []commentLine, depth int, stripTrailingBlank bool) {
	for i, c := range comments {
		f.writeIndent(depth)
		f.writeString(c.text)
		f.writeByte('\n')
		if c.blankAfter && !(stripTrailingBlank && i == len(comments)-1) {
			f.writeByte('\n')
		}
	}
}

func (f *formatter) formatFile(file *File) {
	eofParsed := parseLeadingTrivia(file.EOFTrivia)
	if len(file.Items) == 0 {
		if len(eofParsed.comments) == 0 {
			return
		}
		f.emitComments(eofParsed.comments, 0, true)
		return
	}

	isSeparatedTopLevel := func(it Item) bool {
		switch it.(type) {
		case *Block, *LetDecl:
			return true
		default:
			return false
		}
	}

	for i, item := range file.Items {
		lead := parseLeadingTrivia(leadingTriviaOfItem(item))
		if i > 0 {
			if isSeparatedTopLevel(file.Items[i-1]) || isSeparatedTopLevel(item) || lead.hasBlankBefore {
				f.writeByte('\n')
			}
		}
		f.formatItem(item, 0, lead)
	}

	if len(eofParsed.comments) > 0 {
		if eofParsed.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(eofParsed.comments, 0, true)
	}
}

func leadingTriviaOfItem(item Item) []Trivia {
	tok := firstTokenPtrOfItem(item)
	if tok == nil {
		return nil
	}
	return tok.Leading
}

func (f *formatter) formatItem(item Item, depth int, lead parsedLeading) {
	f.formatItemAligned(item, depth, lead, 0, 0)
}

func (f *formatter) formatItemAligned(item Item, depth int, lead parsedLeading, extraPad int, commentPad int) {
	switch it := item.(type) {
	case *Attribute:
		f.formatAttribute(it, depth, lead, extraPad, commentPad)
	case *LetDecl:
		f.formatLetDecl(it, depth, lead)
	case *Block:
		f.formatBlock(it, depth, lead)
	case *BadItem:
		f.emitComments(lead.comments, depth, false)
		f.writeIndent(depth)
		for i, tok := range it.Tokens {
			if i > 0 {
				f.writeByte(' ')
			}
			f.writeString(tok.Raw)
		}
		f.writeByte('\n')
	}
}

func attributePreComments(attr *Attribute, lead parsedLeading) []commentLine {
	// Collect any interior comments placed abnormally between Key, '=', and Value
	// so formatting never drops comments and remains idempotent.
	extra := collectExtraComments(
		extractTrailingComment(attr.Key.Trailing),
		attr.Equals.Leading,
		extractTrailingComment(attr.Equals.Trailing),
		firstLeadingOfExpr(attr.Value),
	)
	return appendComments(lead.comments, extra)
}

func (f *formatter) formatAttribute(attr *Attribute, depth int, lead parsedLeading, extraPad int, commentPad int) {
	comments := attributePreComments(attr, lead)
	f.emitComments(comments, depth, false)

	f.writeIndent(depth)
	f.writeString(formatKeyToken(attr.Key))
	f.writeSpaces(extraPad)
	f.writeString(" = ")
	f.formatExpr(attr.Value, depth)

	if tc := trailingCommentOfExpr(attr.Value); tc != "" {
		f.writeSpaces(commentPad)
		f.writeByte(' ')
		f.writeString(tc)
	}
	f.writeByte('\n')
}

func (f *formatter) formatLetDecl(decl *LetDecl, depth int, lead parsedLeading) {
	var extra []commentLine
	if c := extractTrailingComment(decl.Directive.Trailing); c != "" {
		extra = append(extra, commentLine{text: c})
	}
	extra = append(extra, parseLeadingTrivia(decl.Name.Leading).comments...)
	extra = append(extra, collectExtraComments(
		extractTrailingComment(decl.Name.Trailing),
		decl.Equals.Leading,
		extractTrailingComment(decl.Equals.Trailing),
		firstLeadingOfExpr(decl.Value),
	)...)
	comments := appendComments(lead.comments, extra)
	f.emitComments(comments, depth, false)

	f.writeIndent(depth)
	f.writeString(decl.Directive.Raw)
	f.writeByte(' ')
	f.writeString(decl.Name.Raw)
	f.writeString(" = ")
	f.formatExpr(decl.Value, depth)

	if tc := trailingCommentOfExpr(decl.Value); tc != "" {
		f.writeByte(' ')
		f.writeString(tc)
	}
	f.writeByte('\n')
}

func (f *formatter) formatBlock(b *Block, depth int, lead parsedLeading) {
	// Collect any interior comments between Type, Labels, FoldedType/Labels, and BodyRef/LBrace.
	var extra []commentLine
	if c := extractTrailingComment(b.Type.Trailing); c != "" {
		extra = append(extra, commentLine{text: c})
	}
	for _, lbl := range b.Labels {
		extra = append(extra, parseLeadingTrivia(lbl.Leading).comments...)
		if c := extractTrailingComment(lbl.Trailing); c != "" {
			extra = append(extra, commentLine{text: c})
		}
	}
	if !b.FoldedType.IsZero() {
		extra = append(extra, parseLeadingTrivia(b.FoldedType.Leading).comments...)
		if c := extractTrailingComment(b.FoldedType.Trailing); c != "" {
			extra = append(extra, commentLine{text: c})
		}
		for _, lbl := range b.FoldedLabels {
			extra = append(extra, parseLeadingTrivia(lbl.Leading).comments...)
			if c := extractTrailingComment(lbl.Trailing); c != "" {
				extra = append(extra, commentLine{text: c})
			}
		}
	}
	if !b.BodyRef.IsZero() {
		extra = append(extra, parseLeadingTrivia(b.BodyRef.Leading).comments...)
		comments := appendComments(lead.comments, extra)
		f.emitComments(comments, depth, false)

		f.writeIndent(depth)
		f.writeString(b.Type.Raw)
		for _, lbl := range b.Labels {
			f.writeByte(' ')
			f.writeString(formatLabelToken(lbl))
		}
		if !b.FoldedType.IsZero() {
			f.writeByte(' ')
			f.writeString(b.FoldedType.Raw)
			for _, lbl := range b.FoldedLabels {
				f.writeByte(' ')
				f.writeString(formatLabelToken(lbl))
			}
		}
		f.writeByte(' ')
		f.writeString(b.BodyRef.Raw)
		if tc := extractTrailingComment(b.BodyRef.Trailing); tc != "" {
			f.writeByte(' ')
			f.writeString(tc)
		}
		f.writeByte('\n')
		return
	}
	extra = append(extra, parseLeadingTrivia(b.LBrace.Leading).comments...)

	comments := appendComments(lead.comments, extra)
	f.emitComments(comments, depth, false)

	f.writeIndent(depth)
	tc := extractTrailingComment(b.RBrace.Trailing)
	trailingLen := 0
	if tc != "" {
		trailingLen = 1 + utf8.RuneCountInString(tc)
	}
	f.formatBlockCoreWithExtra(b.Type, b.Labels, b.FoldedType, b.FoldedLabels, b.LBrace, b.Items, b.RBrace, depth, nil, depth > 0 || !b.FoldedType.IsZero(), trailingLen)
	if tc != "" {
		f.writeByte(' ')
		f.writeString(tc)
	}
	f.writeByte('\n')
}

func (f *formatter) formatInlineBlock(e *InlineBlockExpr, depth int) {
	if !e.BodyRef.IsZero() {
		f.writeString(e.Type.Raw)
		for _, lbl := range e.Labels {
			f.writeByte(' ')
			f.writeString(formatLabelToken(lbl))
		}
		f.writeByte(' ')
		f.writeString(e.BodyRef.Raw)
		return
	}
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
	extra = append(extra, parseLeadingTrivia(e.LBrace.Leading).comments...)
	f.formatBlockCoreWithExtra(e.Type, e.Labels, Token{}, nil, e.LBrace, e.Items, e.RBrace, depth, extra, true, 0)
}

func (f *formatter) formatBlockCoreWithExtra(typeTok Token, labels []Token, foldedType Token, foldedLabels []Token, lbrace Token, items []Item, rbrace Token, depth int, extraInterior []commentLine, allowSingleLineAttr bool, trailingLen int) {
	f.writeString(typeTok.Raw)
	for _, lbl := range labels {
		f.writeByte(' ')
		f.writeString(formatLabelToken(lbl))
	}
	if !foldedType.IsZero() {
		f.writeByte(' ')
		f.writeString(foldedType.Raw)
		for _, lbl := range foldedLabels {
			f.writeByte(' ')
			f.writeString(formatLabelToken(lbl))
		}
	}
	f.writeByte(' ')

	lbraceComment := extractTrailingComment(lbrace.Trailing)
	rbraceLead := parseLeadingTrivia(rbrace.Leading)

	if len(items) == 0 && lbraceComment == "" && len(rbraceLead.comments) == 0 && len(extraInterior) == 0 {
		f.writeString("{}")
		return
	}

	if allowSingleLineAttr && typeTok.Kind != TokenDirective &&
		len(items) == 1 && lbraceComment == "" && len(rbraceLead.comments) == 0 && len(extraInterior) == 0 {
		if attr, ok := items[0].(*Attribute); ok {
			childLead := parseLeadingTrivia(leadingTriviaOfItem(attr))
			if len(attributePreComments(attr, childLead)) == 0 && trailingCommentOfExpr(attr.Value) == "" {
				if valStr, ok := tryFormatExprInline(attr.Value); ok {
					body := "{ " + formatKeyToken(attr.Key) + " = " + valStr + " }"
					if f.lineCol+utf8.RuneCountInString(body)+trailingLen <= maxInlineLineWidth {
						f.writeString(body)
						return
					}
				}
			}
		}
	}

	f.writeByte('{')
	if lbraceComment != "" {
		f.writeByte(' ')
		f.writeString(lbraceComment)
	}
	f.writeByte('\n')

	if len(extraInterior) > 0 {
		f.emitComments(extraInterior, depth+1, false)
	}

	leads := make([]parsedLeading, len(items))
	pads := make([]int, len(items))
	itemDepth := depth + 1
	indentWidth := itemDepth * 2
	var run []alignCandidate
	flushRun := func() {
		applyAlignedRun(run, itemDepth, pads)
		run = run[:0]
	}

	for i, child := range items {
		lead := parseLeadingTrivia(leadingTriviaOfItem(child))
		leads[i] = lead
		attr, ok := child.(*Attribute)
		if !ok {
			flushRun()
			continue
		}
		keyLen := utf8.RuneCountInString(formatKeyToken(attr.Key))
		if !exprFormatsSingleLine(attr.Value, indentWidth+keyLen+3) {
			flushRun()
			continue
		}
		hasPreComment := len(attributePreComments(attr, lead)) > 0
		if len(run) > 0 && (lead.hasBlankBefore || hasPreComment) {
			flushRun()
		}
		run = append(run, alignCandidate{idx: i, keyLen: keyLen, expr: attr.Value})
	}
	flushRun()

	// Compute Option B alignment for trailing '#' comments on consecutive
	// single-line attributes inside the block.
	commentPads := make([]int, len(items))
	var cRun []commentAlignCandidate
	flushCRun := func() {
		applyCommentAlignRun(cRun, commentPads)
		cRun = cRun[:0]
	}
	for i, child := range items {
		attr, ok := child.(*Attribute)
		if !ok {
			flushCRun()
			continue
		}
		tc := trailingCommentOfExpr(attr.Value)
		if tc == "" {
			flushCRun()
			continue
		}
		keyLen := utf8.RuneCountInString(formatKeyToken(attr.Key))
		valCol := indentWidth + keyLen + pads[i] + 3
		valW, single := exprSingleLineWidth(attr.Value, valCol)
		if !single {
			flushCRun()
			continue
		}
		hasPreComment := len(attributePreComments(attr, leads[i])) > 0
		if len(cRun) > 0 && (leads[i].hasBlankBefore || hasPreComment) {
			flushCRun()
		}
		cRun = append(cRun, commentAlignCandidate{idx: i, codeWidth: keyLen + pads[i] + 3 + valW})
	}
	flushCRun()

	for i, child := range items {
		childLead := leads[i]
		if i > 0 && childLead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.formatItemAligned(child, itemDepth, childLead, pads[i], commentPads[i])
	}

	if len(rbraceLead.comments) > 0 {
		if len(items) > 0 && rbraceLead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(rbraceLead.comments, depth+1, true)
	}

	f.writeIndent(depth)
	f.writeByte('}')
}

func (f *formatter) formatExpr(expr Expr, depth int) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *LiteralExpr:
		switch e.Kind {
		case LiteralString:
			if e.Token.Kind == TokenRawString {
				f.writeString(formatRawStringLiteral(e.StrVal, indentStr(depth+1)))
			} else {
				f.writeString(quoteString(e.StrVal))
			}
		case LiteralBool:
			if e.BoolVal {
				f.writeString("true")
			} else {
				f.writeString("false")
			}
		case LiteralNull:
			f.writeString("null")
		default:
			f.writeString(e.Token.Raw)
		}

	case *ConcatStringExpr:
		f.formatConcatString(e, depth)

	case *IdentExpr:
		f.writeString(e.Token.Raw)

	case *VarRefExpr:
		f.writeString(e.Token.Raw)

	case *BlockBodyExpr:
		f.formatBlockBody(e, depth)

	case *DurationExpr:
		f.writeString(normalizeDurationRaw(e.Token.Raw))

	case *ByteSizeExpr:
		f.writeString(e.Token.Raw)

	case *ListExpr:
		f.formatList(e, depth)

	case *ObjectExpr:
		f.formatObject(e, depth)

	case *CallExpr:
		f.formatCall(e, depth)

	case *InlineBlockExpr:
		f.formatInlineBlock(e, depth)

	case *BadExpr:
		for i, tok := range e.Tokens {
			if i > 0 {
				f.writeByte(' ')
			}
			f.writeString(tok.Raw)
		}
	}
}

func (f *formatter) formatBlockBody(bb *BlockBodyExpr, depth int) {
	lbraceComment := extractTrailingComment(bb.LBrace.Trailing)
	rbraceLead := parseLeadingTrivia(bb.RBrace.Leading)

	if len(bb.Items) == 0 && lbraceComment == "" && len(rbraceLead.comments) == 0 {
		f.writeString("{}")
		return
	}

	f.writeByte('{')
	if lbraceComment != "" {
		f.writeByte(' ')
		f.writeString(lbraceComment)
	}
	f.writeByte('\n')

	type preparedBodyAttr struct {
		comments      []commentLine
		inlineComment string
	}
	leads := make([]parsedLeading, len(bb.Items))
	attrPrepared := make([]preparedBodyAttr, len(bb.Items))
	pads := make([]int, len(bb.Items))
	itemDepth := depth + 1
	indentWidth := itemDepth * 2
	var run []alignCandidate
	flushRun := func() {
		applyAlignedRun(run, itemDepth, pads)
		run = run[:0]
	}

	for i, child := range bb.Items {
		lead := parseLeadingTrivia(leadingTriviaOfItem(child))
		leads[i] = lead
		attr, ok := child.(*Attribute)
		if !ok {
			flushRun()
			continue
		}
		comments := attributePreComments(attr, lead)
		var commaLead []commentLine
		var commaTrail string
		if i < len(bb.Commas) && !bb.Commas[i].IsZero() {
			commaLead = parseLeadingTrivia(bb.Commas[i].Leading).comments
			commaTrail = extractTrailingComment(bb.Commas[i].Trailing)
		}
		if len(commaLead) > 0 {
			comments = appendComments(comments, commaLead)
		}
		valTrail := trailingCommentOfExpr(attr.Value)
		inlineComment := commaTrail
		if valTrail != "" {
			if inlineComment == "" {
				inlineComment = valTrail
			} else {
				comments = appendComments(comments, []commentLine{{text: valTrail}})
			}
		}
		attrPrepared[i] = preparedBodyAttr{
			comments:      comments,
			inlineComment: inlineComment,
		}

		keyLen := utf8.RuneCountInString(formatKeyToken(attr.Key))
		if !exprFormatsSingleLine(attr.Value, indentWidth+keyLen+3) {
			flushRun()
			continue
		}
		if len(run) > 0 && (lead.hasBlankBefore || len(comments) > 0) {
			flushRun()
		}
		run = append(run, alignCandidate{idx: i, keyLen: keyLen, expr: attr.Value})
	}
	flushRun()

	commentPads := make([]int, len(bb.Items))
	var cRun []commentAlignCandidate
	flushCRun := func() {
		applyCommentAlignRun(cRun, commentPads)
		cRun = cRun[:0]
	}
	for i, child := range bb.Items {
		attr, ok := child.(*Attribute)
		if !ok {
			flushCRun()
			continue
		}
		p := attrPrepared[i]
		if p.inlineComment == "" {
			flushCRun()
			continue
		}
		keyLen := utf8.RuneCountInString(formatKeyToken(attr.Key))
		valCol := indentWidth + keyLen + pads[i] + 3
		valW, single := exprSingleLineWidth(attr.Value, valCol)
		if !single {
			flushCRun()
			continue
		}
		if len(cRun) > 0 && (leads[i].hasBlankBefore || len(p.comments) > 0) {
			flushCRun()
		}
		cRun = append(cRun, commentAlignCandidate{idx: i, codeWidth: keyLen + pads[i] + 3 + valW})
	}
	flushCRun()

	for i, child := range bb.Items {
		childLead := leads[i]
		if i > 0 && childLead.hasBlankBefore {
			f.writeByte('\n')
		}
		if attr, ok := child.(*Attribute); ok {
			p := attrPrepared[i]
			f.emitComments(p.comments, itemDepth, false)
			f.writeIndent(itemDepth)
			f.writeString(formatKeyToken(attr.Key))
			f.writeSpaces(pads[i])
			f.writeString(" = ")
			f.formatExpr(attr.Value, itemDepth)
			if p.inlineComment != "" {
				f.writeSpaces(commentPads[i])
				f.writeByte(' ')
				f.writeString(p.inlineComment)
			}
			f.writeByte('\n')
		} else {
			f.formatItemAligned(child, itemDepth, childLead, 0, 0)
		}
	}

	if len(rbraceLead.comments) > 0 {
		if len(bb.Items) > 0 && rbraceLead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(rbraceLead.comments, depth+1, true)
	}

	f.writeIndent(depth)
	f.writeByte('}')
}

func (f *formatter) formatConcatString(cs *ConcatStringExpr, depth int) {
	lparenComment := extractTrailingComment(cs.LParen.Trailing)
	rparenLead := parseLeadingTrivia(cs.RParen.Leading)

	f.writeByte('(')
	if lparenComment != "" {
		f.writeByte(' ')
		f.writeString(lparenComment)
	}
	f.writeByte('\n')

	for i, part := range cs.Parts {
		lead := parseLeadingTrivia(part.Leading)
		if i > 0 && lead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(lead.comments, depth+1, false)
		f.writeIndent(depth + 1)
		if part.Kind == TokenRawString {
			val, _ := UnquoteString(part)
			f.writeString(formatRawStringLiteral(val, indentStr(depth+2)))
		} else {
			if val, err := UnquoteString(part); err == nil {
				f.writeString(quoteString(val))
			} else {
				f.writeString(part.Raw)
			}
		}
		if inline := extractTrailingComment(part.Trailing); inline != "" {
			f.writeByte(' ')
			f.writeString(inline)
		}
		f.writeByte('\n')
	}

	if len(rparenLead.comments) > 0 {
		if len(cs.Parts) > 0 && rparenLead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(rparenLead.comments, depth+1, true)
	}

	f.writeIndent(depth)
	f.writeByte(')')
}

func (f *formatter) formatList(list *ListExpr, depth int) {
	lbracketComment := extractTrailingComment(list.LBracket.Trailing)
	rbracketLead := parseLeadingTrivia(list.RBracket.Leading)

	if len(list.Elements) == 0 && lbracketComment == "" && len(rbracketLead.comments) == 0 {
		f.writeString("[]")
		return
	}

	if inline, ok := tryFormatListInline(list); ok && f.lineCol+utf8.RuneCountInString(inline) <= maxInlineLineWidth {
		f.writeString(inline)
		return
	}

	f.writeByte('[')
	if lbracketComment != "" {
		f.writeByte(' ')
		f.writeString(lbracketComment)
	}
	f.writeByte('\n')

	type preparedListElem struct {
		elemLead      parsedLeading
		comments      []commentLine
		inlineComment string
	}
	prepared := make([]preparedListElem, len(list.Elements))
	commentPads := make([]int, len(list.Elements))
	elemDepth := depth + 1
	elemIndent := elemDepth * 2
	var cRun []commentAlignCandidate
	flushCRun := func() {
		applyCommentAlignRun(cRun, commentPads)
		cRun = cRun[:0]
	}

	for i, elem := range list.Elements {
		elemLead := parseLeadingTrivia(firstLeadingOfExpr(elem))
		var commaLead parsedLeading
		var commaTrail string
		if i < len(list.Commas) {
			commaLead = parseLeadingTrivia(list.Commas[i].Leading)
			commaTrail = extractTrailingComment(list.Commas[i].Trailing)
		}
		elemTrail := trailingCommentOfExpr(elem)

		// Preserve all comments idempotently: if both elemTrail and commaTrail
		// exist (only possible on unusual multiline comma placement), hoist
		// elemTrail above the element and keep commaTrail after ','.
		comments := elemLead.comments
		if len(commaLead.comments) > 0 {
			comments = appendComments(comments, commaLead.comments)
		}
		inlineComment := commaTrail
		if elemTrail != "" {
			if inlineComment == "" {
				inlineComment = elemTrail
			} else {
				comments = appendComments(comments, []commentLine{{text: elemTrail}})
			}
		}

		prepared[i] = preparedListElem{
			elemLead:      elemLead,
			comments:      comments,
			inlineComment: inlineComment,
		}

		if inlineComment == "" {
			flushCRun()
			continue
		}
		valW, single := exprSingleLineWidth(elem, elemIndent)
		if !single {
			flushCRun()
			continue
		}
		if len(cRun) > 0 && (elemLead.hasBlankBefore || len(comments) > 0) {
			flushCRun()
		}
		cRun = append(cRun, commentAlignCandidate{idx: i, codeWidth: valW + 1}) // +1 for ','
	}
	flushCRun()

	for i, elem := range list.Elements {
		p := prepared[i]
		if i > 0 && p.elemLead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(p.comments, elemDepth, false)
		f.writeIndent(elemDepth)
		f.formatExpr(elem, elemDepth)
		f.writeByte(',')
		if p.inlineComment != "" {
			f.writeSpaces(commentPads[i])
			f.writeByte(' ')
			f.writeString(p.inlineComment)
		}
		f.writeByte('\n')
	}

	if len(rbracketLead.comments) > 0 {
		if len(list.Elements) > 0 && rbracketLead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(rbracketLead.comments, depth+1, true)
	}

	f.writeIndent(depth)
	f.writeByte(']')
}

func (f *formatter) formatObject(obj *ObjectExpr, depth int) {
	lbraceComment := extractTrailingComment(obj.LBrace.Trailing)
	rbraceLead := parseLeadingTrivia(obj.RBrace.Leading)

	if len(obj.Entries) == 0 && lbraceComment == "" && len(rbraceLead.comments) == 0 {
		f.writeString("{}")
		return
	}

	if inline, ok := tryFormatObjectInline(obj); ok && f.lineCol+utf8.RuneCountInString(inline) <= maxInlineLineWidth {
		f.writeString(inline)
		return
	}

	f.writeByte('{')
	if lbraceComment != "" {
		f.writeByte(' ')
		f.writeString(lbraceComment)
	}
	f.writeByte('\n')

	type preparedObjEntry struct {
		keyLead       parsedLeading
		comments      []commentLine
		inlineComment string
		keyStr        string
	}
	prepared := make([]preparedObjEntry, len(obj.Entries))
	pads := make([]int, len(obj.Entries))
	entryDepth := depth + 1
	indentWidth := entryDepth * 2
	var run []alignCandidate
	flushRun := func() {
		applyAlignedRun(run, entryDepth, pads)
		run = run[:0]
	}

	for i := range obj.Entries {
		ent := &obj.Entries[i]
		keyLead := parseLeadingTrivia(ent.Key.Leading)
		extra := collectExtraComments(
			extractTrailingComment(ent.Key.Trailing),
			ent.Equals.Leading,
			extractTrailingComment(ent.Equals.Trailing),
			firstLeadingOfExpr(ent.Value),
		)
		commaLead := parseLeadingTrivia(ent.Comma.Leading)
		if len(commaLead.comments) > 0 {
			extra = append(extra, commaLead.comments...)
		}

		valTrail := trailingCommentOfExpr(ent.Value)
		commaTrail := extractTrailingComment(ent.Comma.Trailing)

		comments := appendComments(keyLead.comments, extra)
		inlineComment := commaTrail
		if valTrail != "" {
			if inlineComment == "" {
				inlineComment = valTrail
			} else {
				comments = appendComments(comments, []commentLine{{text: valTrail}})
			}
		}
		keyStr := formatKeyToken(ent.Key)
		prepared[i] = preparedObjEntry{
			keyLead:       keyLead,
			comments:      comments,
			inlineComment: inlineComment,
			keyStr:        keyStr,
		}

		keyLen := utf8.RuneCountInString(keyStr)
		if !exprFormatsSingleLine(ent.Value, indentWidth+keyLen+3) {
			flushRun()
			continue
		}
		if len(run) > 0 && (keyLead.hasBlankBefore || len(comments) > 0) {
			flushRun()
		}
		run = append(run, alignCandidate{idx: i, keyLen: keyLen, expr: ent.Value})
	}
	flushRun()

	// Compute Option B alignment for trailing '#' comments on consecutive
	// single-line object entries.
	commentPads := make([]int, len(obj.Entries))
	var cRun []commentAlignCandidate
	flushCRun := func() {
		applyCommentAlignRun(cRun, commentPads)
		cRun = cRun[:0]
	}
	for i := range obj.Entries {
		ent := &obj.Entries[i]
		p := prepared[i]
		if p.inlineComment == "" {
			flushCRun()
			continue
		}
		keyLen := utf8.RuneCountInString(p.keyStr)
		valCol := indentWidth + keyLen + pads[i] + 3
		valW, single := exprSingleLineWidth(ent.Value, valCol)
		if !single {
			flushCRun()
			continue
		}
		if len(cRun) > 0 && (p.keyLead.hasBlankBefore || len(p.comments) > 0) {
			flushCRun()
		}
		cRun = append(cRun, commentAlignCandidate{idx: i, codeWidth: keyLen + pads[i] + 3 + valW + 1}) // +1 for ','
	}
	flushCRun()

	for i := range obj.Entries {
		ent := &obj.Entries[i]
		p := prepared[i]
		if i > 0 && p.keyLead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(p.comments, entryDepth, false)
		f.writeIndent(entryDepth)
		f.writeString(p.keyStr)
		f.writeSpaces(pads[i])
		f.writeString(" = ")
		f.formatExpr(ent.Value, entryDepth)
		f.writeByte(',')
		if p.inlineComment != "" {
			f.writeSpaces(commentPads[i])
			f.writeByte(' ')
			f.writeString(p.inlineComment)
		}
		f.writeByte('\n')
	}

	if len(rbraceLead.comments) > 0 {
		if len(obj.Entries) > 0 && rbraceLead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(rbraceLead.comments, depth+1, true)
	}

	f.writeIndent(depth)
	f.writeByte('}')
}

func (f *formatter) formatCall(call *CallExpr, depth int) {
	if !callHasInternalComments(call) {
		f.writeString(call.Callee.Raw)
		f.writeByte('(')
		for i, arg := range call.Args {
			if i > 0 {
				f.writeString(", ")
			}
			f.formatExpr(arg, depth)
		}
		f.writeByte(')')
		return
	}

	// Call with internal comments: format multi-line preserving every comment.
	lparenComment := extractTrailingComment(call.LParen.Trailing)
	rparenLead := parseLeadingTrivia(call.RParen.Leading)
	var headerExtra []commentLine
	if c := extractTrailingComment(call.Callee.Trailing); c != "" {
		headerExtra = append(headerExtra, commentLine{text: c})
	}
	headerExtra = append(headerExtra, parseLeadingTrivia(call.LParen.Leading).comments...)

	f.writeString(call.Callee.Raw)
	f.writeByte('(')
	if lparenComment != "" {
		f.writeByte(' ')
		f.writeString(lparenComment)
	}
	f.writeByte('\n')

	if len(headerExtra) > 0 {
		f.emitComments(headerExtra, depth+1, false)
	}

	for i, arg := range call.Args {
		argLead := parseLeadingTrivia(firstLeadingOfExpr(arg))
		var commaLead parsedLeading
		var commaTrail string
		if i < len(call.Commas) {
			commaLead = parseLeadingTrivia(call.Commas[i].Leading)
			commaTrail = extractTrailingComment(call.Commas[i].Trailing)
		}
		argTrail := trailingCommentOfExpr(arg)

		comments := appendComments(argLead.comments, commaLead.comments)
		inlineComment := commaTrail
		if argTrail != "" {
			if inlineComment == "" {
				inlineComment = argTrail
			} else {
				comments = appendComments(comments, []commentLine{{text: argTrail}})
			}
		}

		if i > 0 && argLead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(comments, depth+1, false)
		f.writeIndent(depth + 1)
		f.formatExpr(arg, depth+1)
		f.writeByte(',')
		if inlineComment != "" {
			f.writeByte(' ')
			f.writeString(inlineComment)
		}
		f.writeByte('\n')
	}

	if len(rparenLead.comments) > 0 {
		if len(call.Args) > 0 && rparenLead.hasBlankBefore {
			f.writeByte('\n')
		}
		f.emitComments(rparenLead.comments, depth+1, true)
	}

	f.writeIndent(depth)
	f.writeByte(')')
}

func callHasInternalComments(call *CallExpr) bool {
	if hasAnyCommentTrivia(call.Callee.Trailing) ||
		hasAnyCommentTrivia(call.LParen.Leading) ||
		hasAnyCommentTrivia(call.LParen.Trailing) ||
		hasAnyCommentTrivia(call.RParen.Leading) {
		return true
	}
	for _, arg := range call.Args {
		if hasAnyCommentTrivia(firstLeadingOfExpr(arg)) ||
			trailingCommentOfExpr(arg) != "" {
			return true
		}
	}
	for _, c := range call.Commas {
		if hasAnyCommentTrivia(c.Leading) || hasAnyCommentTrivia(c.Trailing) {
			return true
		}
	}
	return false
}

func tryFormatExprInline(expr Expr) (string, bool) {
	if expr == nil {
		return "", true
	}
	switch e := expr.(type) {
	case *LiteralExpr:
		switch e.Kind {
		case LiteralString:
			if e.Token.Kind == TokenRawString {
				return "", false
			}
			return quoteString(e.StrVal), true
		case LiteralBool:
			if e.BoolVal {
				return "true", true
			}
			return "false", true
		case LiteralNull:
			return "null", true
		default:
			return e.Token.Raw, true
		}
	case *ConcatStringExpr:
		return "", false
	case *IdentExpr:
		return e.Token.Raw, true
	case *VarRefExpr:
		return e.Token.Raw, true
	case *BlockBodyExpr:
		if len(e.Items) == 0 && !hasAnyCommentTrivia(e.LBrace.Trailing) && !hasAnyCommentTrivia(e.RBrace.Leading) {
			return "{}", true
		}
		return "", false
	case *DurationExpr:
		return normalizeDurationRaw(e.Token.Raw), true
	case *ByteSizeExpr:
		return e.Token.Raw, true
	case *ListExpr:
		return tryFormatListInline(e)
	case *ObjectExpr:
		return tryFormatObjectInline(e)
	case *CallExpr:
		if callHasInternalComments(e) {
			return "", false
		}
		var b strings.Builder
		b.WriteString(e.Callee.Raw)
		b.WriteByte('(')
		for i, arg := range e.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			s, ok := tryFormatExprInline(arg)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		}
		b.WriteByte(')')
		return b.String(), true
	case *InlineBlockExpr:
		if !e.BodyRef.IsZero() {
			if hasAnyCommentTrivia(e.Type.Trailing) || hasAnyCommentTrivia(e.BodyRef.Leading) {
				return "", false
			}
			for _, lbl := range e.Labels {
				if hasAnyCommentTrivia(lbl.Leading) || hasAnyCommentTrivia(lbl.Trailing) {
					return "", false
				}
			}
			var b strings.Builder
			b.WriteString(e.Type.Raw)
			for _, lbl := range e.Labels {
				b.WriteByte(' ')
				b.WriteString(formatLabelToken(lbl))
			}
			b.WriteByte(' ')
			b.WriteString(e.BodyRef.Raw)
			return b.String(), true
		}
		if hasAnyCommentTrivia(e.Type.Trailing) ||
			hasAnyCommentTrivia(e.LBrace.Leading) ||
			hasAnyCommentTrivia(e.LBrace.Trailing) ||
			hasAnyCommentTrivia(e.RBrace.Leading) {
			return "", false
		}
		for _, lbl := range e.Labels {
			if hasAnyCommentTrivia(lbl.Leading) || hasAnyCommentTrivia(lbl.Trailing) {
				return "", false
			}
		}
		var b strings.Builder
		b.WriteString(e.Type.Raw)
		for _, lbl := range e.Labels {
			b.WriteByte(' ')
			b.WriteString(formatLabelToken(lbl))
		}
		if len(e.Items) == 0 {
			b.WriteString(" {}")
			return b.String(), true
		}
		if len(e.Items) == 1 {
			attr, ok := e.Items[0].(*Attribute)
			if !ok {
				return "", false
			}
			childLead := parseLeadingTrivia(leadingTriviaOfItem(attr))
			if len(attributePreComments(attr, childLead)) > 0 || trailingCommentOfExpr(attr.Value) != "" {
				return "", false
			}
			valStr, ok := tryFormatExprInline(attr.Value)
			if !ok {
				return "", false
			}
			b.WriteString(" { ")
			b.WriteString(formatKeyToken(attr.Key))
			b.WriteString(" = ")
			b.WriteString(valStr)
			b.WriteString(" }")
			return b.String(), true
		}
		return "", false
	default:
		return "", false
	}
}

func tryFormatListInline(list *ListExpr) (string, bool) {
	if hasAnyCommentTrivia(list.LBracket.Trailing) || hasAnyCommentTrivia(list.RBracket.Leading) {
		return "", false
	}
	for _, c := range list.Commas {
		if hasAnyCommentTrivia(c.Leading) || hasAnyCommentTrivia(c.Trailing) {
			return "", false
		}
	}
	var b strings.Builder
	b.WriteByte('[')
	for i, elem := range list.Elements {
		if hasAnyCommentTrivia(firstLeadingOfExpr(elem)) || trailingCommentOfExpr(elem) != "" {
			return "", false
		}
		s, ok := tryFormatExprInline(elem)
		if !ok {
			return "", false
		}
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(s)
	}
	b.WriteByte(']')
	return b.String(), true
}

func tryFormatObjectInline(obj *ObjectExpr) (string, bool) {
	if len(obj.Entries) > 2 {
		return "", false
	}
	if hasAnyCommentTrivia(obj.LBrace.Trailing) || hasAnyCommentTrivia(obj.RBrace.Leading) {
		return "", false
	}
	if len(obj.Entries) == 0 {
		return "{}", true
	}
	var b strings.Builder
	b.WriteString("{ ")
	for i := range obj.Entries {
		ent := &obj.Entries[i]
		if hasAnyCommentTrivia(ent.Key.Leading) ||
			hasAnyCommentTrivia(ent.Key.Trailing) ||
			hasAnyCommentTrivia(ent.Equals.Leading) ||
			hasAnyCommentTrivia(ent.Equals.Trailing) ||
			hasAnyCommentTrivia(firstLeadingOfExpr(ent.Value)) ||
			trailingCommentOfExpr(ent.Value) != "" ||
			hasAnyCommentTrivia(ent.Comma.Leading) ||
			hasAnyCommentTrivia(ent.Comma.Trailing) {
			return "", false
		}
		valStr, ok := tryFormatExprInline(ent.Value)
		if !ok {
			return "", false
		}
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(formatKeyToken(ent.Key))
		b.WriteString(" = ")
		b.WriteString(valStr)
	}
	b.WriteString(" }")
	return b.String(), true
}

func formatKeyToken(tok Token) string {
	if tok.Kind == TokenString || tok.Kind == TokenRawString {
		return formatStringToken(tok)
	}
	return tok.Raw
}

func formatLabelToken(tok Token) string {
	if tok.Kind == TokenQualifiedIdent {
		alias, rest, ok := ParseQualifiedLabel(tok)
		if !ok {
			return tok.Raw
		}
		if dot := strings.IndexByte(tok.Raw, '.'); dot > 0 && dot+1 < len(tok.Raw) && tok.Raw[dot+1] == '"' {
			return alias + "." + quoteString(rest)
		}
		return tok.Raw
	}
	return formatStringToken(tok)
}

func formatStringToken(tok Token) string {
	if s, err := UnquoteString(tok); err == nil {
		return quoteString(s)
	}
	return tok.Raw
}

func normalizeDurationRaw(raw string) string {
	raw = strings.ReplaceAll(raw, "\u00b5s", "us")
	raw = strings.ReplaceAll(raw, "\u03bcs", "us")
	return raw
}

func firstLeadingOfExpr(expr Expr) []Trivia {
	tok := firstTokenPtrOfExpr(expr)
	if tok == nil {
		return nil
	}
	return tok.Leading
}

func trailingCommentOfExpr(expr Expr) string {
	tok := lastTokenPtrOfExpr(expr)
	if tok == nil {
		return ""
	}
	return extractTrailingComment(tok.Trailing)
}

func collectExtraComments(c1 string, t1 []Trivia, c2 string, t2 []Trivia) []commentLine {
	var out []commentLine
	if c1 != "" {
		out = append(out, commentLine{text: c1})
	}
	out = append(out, parseLeadingTrivia(t1).comments...)
	if c2 != "" {
		out = append(out, commentLine{text: c2})
	}
	out = append(out, parseLeadingTrivia(t2).comments...)
	return out
}

func appendComments(a, b []commentLine) []commentLine {
	if len(b) == 0 {
		return a
	}
	if len(a) == 0 {
		return b
	}
	out := make([]commentLine, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	return out
}
