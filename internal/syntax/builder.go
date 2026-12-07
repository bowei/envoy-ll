package syntax

import (
	"math"
	"strconv"
	"strings"
)

// NewFile constructs a zero-span synthesized *File CST node.
func NewFile(path string, items ...Item) *File {
	return &File{
		Path:  path,
		Items: items,
	}
}

// NewDirectiveBlock constructs a zero-span directive *Block CST node (e.g., "%type_alias").
func NewDirectiveBlock(directive string, items ...Item) *Block {
	if !strings.HasPrefix(directive, "%") {
		directive = "%" + directive
	}
	return &Block{
		Type:   Token{Kind: TokenDirective, Raw: directive},
		LBrace: Token{Kind: TokenPunct, Raw: "{"},
		Items:  items,
		RBrace: Token{Kind: TokenPunct, Raw: "}"},
	}
}

// NewLabelString constructs a quoted string label Token.
func NewLabelString(val string) Token {
	return Token{
		Kind: TokenString,
		Raw:  quoteString(val),
	}
}

// NewLabelQualified constructs a TokenQualifiedIdent label of the form
// `alias.rest` (or `alias."rest"` if rest contains non-identifier characters).
func NewLabelQualified(alias, rest string) Token {
	raw := alias + "." + quoteString(rest)
	if isValidDottedIdent(rest) {
		raw = alias + "." + rest
	}
	return Token{
		Kind: TokenQualifiedIdent,
		Raw:  raw,
	}
}

// NewBlockWithLabels constructs a zero-span synthesized *Block CST node with
// explicit label tokens (TokenString or TokenQualifiedIdent).
func NewBlockWithLabels(blockType string, labels []Token, items ...Item) *Block {
	var lblToks []Token
	if len(labels) > 0 {
		lblToks = append([]Token(nil), labels...)
	}
	return &Block{
		Type:   Token{Kind: TokenIdent, Raw: blockType},
		Labels: lblToks,
		LBrace: Token{Kind: TokenPunct, Raw: "{"},
		Items:  items,
		RBrace: Token{Kind: TokenPunct, Raw: "}"},
	}
}

// NewFoldedBlock constructs a zero-span synthesized folded extension *Block
// CST node of the form `<blockType> "<label>" <foldedType> <foldedLabel> { ... }`.
func NewFoldedBlock(blockType, label, foldedType string, foldedLabel Token, items ...Item) *Block {
	return &Block{
		Type:         Token{Kind: TokenIdent, Raw: blockType},
		Labels:       []Token{NewLabelString(label)},
		FoldedType:   Token{Kind: TokenIdent, Raw: foldedType},
		FoldedLabels: []Token{foldedLabel},
		LBrace:       Token{Kind: TokenPunct, Raw: "{"},
		Items:        items,
		RBrace:       Token{Kind: TokenPunct, Raw: "}"},
	}
}

// NewDottedAttribute constructs a zero-span synthesized *Attribute whose key
// is a dotted identifier path (e.g., `format_string.text_format_source`).
// When len(path) == 1, it delegates to NewAttribute.
func NewDottedAttribute(path []string, value Expr) *Attribute {
	if len(path) <= 1 {
		key := ""
		if len(path) == 1 {
			key = path[0]
		}
		return NewAttribute(key, value)
	}
	return &Attribute{
		Key:    Token{Kind: TokenQualifiedIdent, Raw: strings.Join(path, ".")},
		Equals: Token{Kind: TokenPunct, Raw: "="},
		Value:  value,
	}
}

// NewDottedObjectEntry constructs a zero-span synthesized ObjectEntry whose
// key is a dotted identifier path. When len(path) == 1, it delegates to NewObjectEntry.
func NewDottedObjectEntry(path []string, value Expr) ObjectEntry {
	if len(path) <= 1 {
		key := ""
		if len(path) == 1 {
			key = path[0]
		}
		return NewObjectEntry(key, value)
	}
	return ObjectEntry{
		Key:    Token{Kind: TokenQualifiedIdent, Raw: strings.Join(path, ".")},
		Equals: Token{Kind: TokenPunct, Raw: "="},
		Value:  value,
		Comma:  Token{Kind: TokenPunct, Raw: ","},
	}
}

// NewInlineBlockWithLabels constructs a zero-span synthesized *InlineBlockExpr
// CST node with explicit label tokens (TokenString or TokenQualifiedIdent).
func NewInlineBlockWithLabels(blockType string, labels []Token, items ...Item) *InlineBlockExpr {
	var lblToks []Token
	if len(labels) > 0 {
		lblToks = append([]Token(nil), labels...)
	}
	return &InlineBlockExpr{
		Type:   Token{Kind: TokenIdent, Raw: blockType},
		Labels: lblToks,
		LBrace: Token{Kind: TokenPunct, Raw: "{"},
		Items:  items,
		RBrace: Token{Kind: TokenPunct, Raw: "}"},
	}
}

// NewBlock constructs a zero-span synthesized *Block CST node.
func NewBlock(blockType string, labels []string, items ...Item) *Block {
	var lblToks []Token
	if len(labels) > 0 {
		lblToks = make([]Token, len(labels))
		for i, lbl := range labels {
			lblToks[i] = Token{
				Kind: TokenString,
				Raw:  quoteString(lbl),
			}
		}
	}
	return &Block{
		Type:   Token{Kind: TokenIdent, Raw: blockType},
		Labels: lblToks,
		LBrace: Token{Kind: TokenPunct, Raw: "{"},
		Items:  items,
		RBrace: Token{Kind: TokenPunct, Raw: "}"},
	}
}

// NewAttribute constructs a zero-span synthesized *Attribute CST node.
// It automatically chooses TokenIdent when IsValidIdent(key) is true, and
// TokenString (quoted) otherwise (e.g., "x-gateway").
func NewAttribute(key string, value Expr) *Attribute {
	var keyTok Token
	if IsValidIdent(key) {
		keyTok = Token{Kind: TokenIdent, Raw: key}
	} else {
		keyTok = Token{Kind: TokenString, Raw: quoteString(key)}
	}
	return &Attribute{
		Key:    keyTok,
		Equals: Token{Kind: TokenPunct, Raw: "="},
		Value:  value,
	}
}

// NewQuotedAttribute constructs a zero-span synthesized *Attribute CST node
// whose key is always a double-quoted TokenString.
func NewQuotedAttribute(key string, value Expr) *Attribute {
	return &Attribute{
		Key:    Token{Kind: TokenString, Raw: quoteString(key)},
		Equals: Token{Kind: TokenPunct, Raw: "="},
		Value:  value,
	}
}

// NewString constructs a zero-span double-quoted string *LiteralExpr.
func NewString(val string) *LiteralExpr {
	return &LiteralExpr{
		Kind:   LiteralString,
		Token:  Token{Kind: TokenString, Raw: quoteString(val)},
		StrVal: val,
	}
}

// NewConcatString constructs a zero-span parenthesized *ConcatStringExpr from
// one or more string chunks.
func NewConcatString(parts ...string) *ConcatStringExpr {
	toks := make([]Token, len(parts))
	var buf strings.Builder
	for i, part := range parts {
		toks[i] = Token{Kind: TokenString, Raw: quoteString(part)}
		buf.WriteString(part)
	}
	return &ConcatStringExpr{
		LParen: Token{Kind: TokenPunct, Raw: "("},
		Parts:  toks,
		RParen: Token{Kind: TokenPunct, Raw: ")"},
		Value:  buf.String(),
	}
}

// NewRawString constructs a zero-span multiline raw string *LiteralExpr.
// If val cannot be represented losslessly as a """...""" raw string (e.g.,
// contains `"""`, `\r`, control bytes < 0x20 other than `\n`/`\t`, invalid
// UTF-8, or non-empty whitespace-only lines), it automatically falls back to
// NewString(val).
func NewRawString(val string) *LiteralExpr {
	if !canBeRawString(val) {
		return NewString(val)
	}
	return &LiteralExpr{
		Kind:   LiteralString,
		Token:  Token{Kind: TokenRawString, Raw: formatRawStringLiteral(val, "")},
		StrVal: val,
	}
}

// NewInt constructs a zero-span signed integer *LiteralExpr.
func NewInt(val int64) *LiteralExpr {
	return &LiteralExpr{
		Kind:  LiteralInt,
		Token: Token{Kind: TokenNumber, Raw: strconv.FormatInt(val, 10)},
	}
}

// NewUint constructs a zero-span unsigned integer *LiteralExpr.
func NewUint(val uint64) *LiteralExpr {
	return &LiteralExpr{
		Kind:  LiteralInt,
		Token: Token{Kind: TokenNumber, Raw: strconv.FormatUint(val, 10)},
	}
}

// NewFloat constructs a zero-span floating-point *LiteralExpr.
func NewFloat(val float64) *LiteralExpr {
	raw := "0.0"
	if !math.IsNaN(val) && !math.IsInf(val, 0) {
		raw = strconv.FormatFloat(val, 'g', -1, 64)
		if !strings.ContainsAny(raw, ".eE") {
			raw += ".0"
		}
	}
	return &LiteralExpr{
		Kind:     LiteralFloat,
		Token:    Token{Kind: TokenNumber, Raw: raw},
		FloatVal: val,
	}
}

// NewBool constructs a zero-span boolean *LiteralExpr.
func NewBool(val bool) *LiteralExpr {
	raw := "false"
	if val {
		raw = "true"
	}
	return &LiteralExpr{
		Kind:    LiteralBool,
		Token:   Token{Kind: TokenIdent, Raw: raw},
		BoolVal: val,
	}
}

// NewNull constructs a zero-span null *LiteralExpr.
func NewNull() *LiteralExpr {
	return &LiteralExpr{
		Kind:  LiteralNull,
		Token: Token{Kind: TokenIdent, Raw: "null"},
	}
}

// NewIdent constructs a zero-span bare identifier *IdentExpr.
func NewIdent(name string) *IdentExpr {
	return &IdentExpr{
		Token: Token{Kind: TokenIdent, Raw: name},
	}
}

// NewDuration constructs a zero-span *DurationExpr in canonical normal form.
func NewDuration(seconds int64, nanos int32) *DurationExpr {
	// Normalize out-of-range nanos or mismatched signs to google.protobuf.Duration form.
	if nanos >= 1_000_000_000 || nanos <= -1_000_000_000 {
		seconds += int64(nanos / 1_000_000_000)
		nanos %= 1_000_000_000
	}
	if seconds > 0 && nanos < 0 {
		seconds--
		nanos += 1_000_000_000
	} else if seconds < 0 && nanos > 0 {
		seconds++
		nanos -= 1_000_000_000
	}
	return &DurationExpr{
		Token:   Token{Kind: TokenDuration, Raw: formatCanonicalDuration(seconds, nanos)},
		Seconds: seconds,
		Nanos:   nanos,
	}
}

// NewByteSize constructs a zero-span *ByteSizeExpr. If unit is invalid or does
// not evenly divide bytes, it falls back to UnitB so the emitted literal is
// always exact and valid.
func NewByteSize(bytes uint64, unit ByteUnit) *ByteSizeExpr {
	mult, ok := byteUnitMultiplier(unit)
	if !ok || bytes%mult != 0 {
		unit = UnitB
		mult = 1
	}
	raw := strconv.FormatUint(bytes/mult, 10) + string(unit)
	return &ByteSizeExpr{
		Token: Token{Kind: TokenByteSize, Raw: raw},
		Bytes: bytes,
		Unit:  unit,
	}
}

// NewList constructs a zero-span *ListExpr.
func NewList(elems ...Expr) *ListExpr {
	return &ListExpr{
		LBracket: Token{Kind: TokenPunct, Raw: "["},
		Elements: elems,
		RBracket: Token{Kind: TokenPunct, Raw: "]"},
	}
}

// NewObject constructs a zero-span *ObjectExpr.
func NewObject(entries ...ObjectEntry) *ObjectExpr {
	return &ObjectExpr{
		LBrace:  Token{Kind: TokenPunct, Raw: "{"},
		Entries: entries,
		RBrace:  Token{Kind: TokenPunct, Raw: "}"},
	}
}

// NewObjectEntry constructs a zero-span ObjectEntry. It uses TokenIdent when
// IsValidIdent(key) is true, and TokenString (quoted) otherwise.
func NewObjectEntry(key string, value Expr) ObjectEntry {
	var keyTok Token
	if IsValidIdent(key) {
		keyTok = Token{Kind: TokenIdent, Raw: key}
	} else {
		keyTok = Token{Kind: TokenString, Raw: quoteString(key)}
	}
	return ObjectEntry{
		Key:    keyTok,
		Equals: Token{Kind: TokenPunct, Raw: "="},
		Value:  value,
	}
}

// NewCall constructs a zero-span *CallExpr.
func NewCall(callee string, args ...Expr) *CallExpr {
	return &CallExpr{
		Callee: Token{Kind: TokenIdent, Raw: callee},
		LParen: Token{Kind: TokenPunct, Raw: "("},
		Args:   args,
		RParen: Token{Kind: TokenPunct, Raw: ")"},
	}
}

// NewInlineBlock constructs a zero-span *InlineBlockExpr for expression position
// (e.g., typed "..." { ... }, any "..." { ... }, any_raw "..." { ... }, unknown_fields { ... }).
func NewInlineBlock(blockType string, labels []string, items ...Item) *InlineBlockExpr {
	var lblToks []Token
	if len(labels) > 0 {
		lblToks = make([]Token, len(labels))
		for i, lbl := range labels {
			lblToks[i] = Token{
				Kind: TokenString,
				Raw:  quoteString(lbl),
			}
		}
	}
	return &InlineBlockExpr{
		Type:   Token{Kind: TokenIdent, Raw: blockType},
		Labels: lblToks,
		LBrace: Token{Kind: TokenPunct, Raw: "{"},
		Items:  items,
		RBrace: Token{Kind: TokenPunct, Raw: "}"},
	}
}

// NewVarRefToken constructs a zero-span TokenVarRef for name (with or without a leading '$').
func NewVarRefToken(name string) Token {
	if !strings.HasPrefix(name, "$") {
		name = "$" + name
	}
	return Token{Kind: TokenVarRef, Raw: name}
}

// NewVarRef constructs a zero-span *VarRefExpr for name (with or without a leading '$').
func NewVarRef(name string) *VarRefExpr {
	return &VarRefExpr{
		Token: NewVarRefToken(name),
	}
}

// NewLetDecl constructs a zero-span synthesized *LetDecl CST node (%let $<name> = <value>).
func NewLetDecl(name string, value Expr) *LetDecl {
	return &LetDecl{
		Directive: Token{Kind: TokenDirective, Raw: "%let"},
		Name:      NewVarRefToken(name),
		Equals:    Token{Kind: TokenPunct, Raw: "="},
		Value:     value,
	}
}

// NewBlockBody constructs a zero-span synthesized *BlockBodyExpr CST node ({ items... }).
func NewBlockBody(items ...Item) *BlockBodyExpr {
	return &BlockBodyExpr{
		LBrace: Token{Kind: TokenPunct, Raw: "{"},
		Items:  items,
		RBrace: Token{Kind: TokenPunct, Raw: "}"},
	}
}

// NewBlockWithBodyRef constructs a zero-span synthesized *Block CST node whose
// body is a variable reference (e.g., circuit_breakers $cb, filter "x" typed a.B $cfg).
func NewBlockWithBodyRef(blockType string, labels []Token, foldedType Token, foldedLabels []Token, varName string) *Block {
	var lblToks []Token
	if len(labels) > 0 {
		lblToks = append([]Token(nil), labels...)
	}
	var foldedLblToks []Token
	if len(foldedLabels) > 0 {
		foldedLblToks = append([]Token(nil), foldedLabels...)
	}
	return &Block{
		Type:         Token{Kind: TokenIdent, Raw: blockType},
		Labels:       lblToks,
		FoldedType:   foldedType,
		FoldedLabels: foldedLblToks,
		BodyRef:      NewVarRefToken(varName),
	}
}

// NewInlineBlockWithBodyRef constructs a zero-span synthesized *InlineBlockExpr
// CST node whose body is a variable reference (e.g., typed a.B $cfg).
func NewInlineBlockWithBodyRef(blockType string, labels []Token, varName string) *InlineBlockExpr {
	var lblToks []Token
	if len(labels) > 0 {
		lblToks = append([]Token(nil), labels...)
	}
	return &InlineBlockExpr{
		Type:    Token{Kind: TokenIdent, Raw: blockType},
		Labels:  lblToks,
		BodyRef: NewVarRefToken(varName),
	}
}

// WithBlankLineBefore attaches a leading blank-line hint (TriviaNewline) to the
// first token of item so Format separates it from the preceding sibling by a
// single blank line. Returns item for fluent chaining.
func WithBlankLineBefore(item Item) Item {
	if item == nil {
		return nil
	}
	tok := firstTokenPtrOfItem(item)
	if tok == nil {
		return item
	}
	if len(tok.Leading) > 0 && tok.Leading[0].Kind == TriviaNewline {
		return item
	}
	nl := Trivia{Kind: TriviaNewline, Text: "\n"}
	newLeading := make([]Trivia, 0, len(tok.Leading)+1)
	newLeading = append(newLeading, nl)
	newLeading = append(newLeading, tok.Leading...)
	tok.Leading = newLeading
	return item
}

func makeCommentTrivia(lines []string) []Trivia {
	if len(lines) == 0 {
		return nil
	}
	out := make([]Trivia, 0, len(lines)*2)
	for _, line := range lines {
		if line == "" {
			out = append(out, Trivia{Kind: TriviaNewline, Text: "\n"})
			continue
		}
		if !strings.HasPrefix(line, "#") {
			line = "# " + line
		}
		out = append(out,
			Trivia{Kind: TriviaComment, Text: line},
			Trivia{Kind: TriviaNewline, Text: "\n"},
		)
	}
	return out
}

func appendLeadingCommentsToToken(tok *Token, lines []string) {
	if tok == nil || len(lines) == 0 {
		return
	}
	tok.Leading = append(tok.Leading, makeCommentTrivia(lines)...)
}

func appendInlineCommentToToken(tok *Token, comment string) {
	if tok == nil || comment == "" {
		return
	}
	if !strings.HasPrefix(comment, "#") {
		comment = "# " + comment
	}
	// If the token already has an inline comment, avoid clobbering it.
	for _, tr := range tok.Trailing {
		if tr.Kind == TriviaComment {
			return
		}
	}
	tok.Trailing = append(tok.Trailing,
		Trivia{Kind: TriviaWhitespace, Text: " "},
		Trivia{Kind: TriviaComment, Text: comment},
	)
}

// AttachLeadingComments attaches preceding '#' comment lines onto a synthesized
// *Attribute or *Block item.
func AttachLeadingComments(item Item, lines []string) {
	appendLeadingCommentsToToken(firstTokenPtrOfItem(item), lines)
}

// AttachInlineComment attaches a trailing same-line '#' comment onto a
// synthesized *Attribute (after its value), *LetDecl (after its value), or
// *Block (after its BodyRef or '{').
func AttachInlineComment(item Item, comment string) {
	if item == nil || comment == "" {
		return
	}
	switch it := item.(type) {
	case *Attribute:
		appendInlineCommentToToken(lastTokenPtrOfExpr(it.Value), comment)
	case *LetDecl:
		appendInlineCommentToToken(lastTokenPtrOfExpr(it.Value), comment)
	case *Block:
		if !it.BodyRef.IsZero() {
			appendInlineCommentToToken(&it.BodyRef, comment)
		} else {
			appendInlineCommentToToken(&it.LBrace, comment)
		}
	}
}

// AttachExprLeadingComments attaches preceding '#' comment lines onto a
// synthesized Expr (such as a list element).
func AttachExprLeadingComments(expr Expr, lines []string) {
	appendLeadingCommentsToToken(firstTokenPtrOfExpr(expr), lines)
}

// AttachExprInlineComment attaches a trailing same-line '#' comment onto a
// synthesized Expr (such as a list element).
func AttachExprInlineComment(expr Expr, comment string) {
	appendInlineCommentToToken(lastTokenPtrOfExpr(expr), comment)
}

// AttachObjectEntryLeadingComments attaches preceding '#' comment lines onto a
// synthesized ObjectEntry.
func AttachObjectEntryLeadingComments(ent *ObjectEntry, lines []string) {
	if ent == nil {
		return
	}
	appendLeadingCommentsToToken(&ent.Key, lines)
}

// AttachObjectEntryInlineComment attaches a trailing same-line '#' comment onto
// a synthesized ObjectEntry (after its comma, or value if comma is zero).
func AttachObjectEntryInlineComment(ent *ObjectEntry, comment string) {
	if ent == nil || comment == "" {
		return
	}
	if !ent.Comma.IsZero() {
		appendInlineCommentToToken(&ent.Comma, comment)
		return
	}
	appendInlineCommentToToken(lastTokenPtrOfExpr(ent.Value), comment)
}

// AttachFileHeaderComments prepends top-of-file header comments separated by a
// blank line from the first item (or into EOFTrivia if the file is empty).
func AttachFileHeaderComments(file *File, lines []string) {
	if file == nil || len(lines) == 0 {
		return
	}
	hdr := makeCommentTrivia(lines)
	if len(file.Items) == 0 {
		file.EOFTrivia = append(hdr, file.EOFTrivia...)
		return
	}
	tok := firstTokenPtrOfItem(file.Items[0])
	if tok == nil {
		return
	}
	hdr = append(hdr, Trivia{Kind: TriviaNewline, Text: "\n"})
	tok.Leading = append(hdr, tok.Leading...)
}

// AttachEOFComments appends trailing end-of-file comments to file.EOFTrivia.
func AttachEOFComments(file *File, lines []string) {
	if file == nil || len(lines) == 0 {
		return
	}
	if len(file.Items) > 0 || len(file.EOFTrivia) > 0 {
		file.EOFTrivia = append(file.EOFTrivia, Trivia{Kind: TriviaNewline, Text: "\n"})
	}
	file.EOFTrivia = append(file.EOFTrivia, makeCommentTrivia(lines)...)
}

// AttachUnmatchedComments appends unmatched comments to file.EOFTrivia preceded
// by UnmatchedCommentsSentinel ("# ell:unmatched-comments").
func AttachUnmatchedComments(file *File, lines []string) {
	if file == nil || len(lines) == 0 {
		return
	}
	if len(file.Items) > 0 || len(file.EOFTrivia) > 0 {
		file.EOFTrivia = append(file.EOFTrivia, Trivia{Kind: TriviaNewline, Text: "\n"})
	}
	file.EOFTrivia = append(file.EOFTrivia,
		Trivia{Kind: TriviaComment, Text: UnmatchedCommentsSentinel},
		Trivia{Kind: TriviaNewline, Text: "\n"},
	)
	file.EOFTrivia = append(file.EOFTrivia, makeCommentTrivia(lines)...)
}

func firstTokenPtrOfItem(item Item) *Token {
	switch it := item.(type) {
	case *Attribute:
		return &it.Key
	case *LetDecl:
		return &it.Directive
	case *Block:
		return &it.Type
	case *BadItem:
		if len(it.Tokens) > 0 {
			return &it.Tokens[0]
		}
	}
	return nil
}

func firstTokenPtrOfExpr(expr Expr) *Token {
	switch e := expr.(type) {
	case *LiteralExpr:
		return &e.Token
	case *ConcatStringExpr:
		return &e.LParen
	case *IdentExpr:
		return &e.Token
	case *VarRefExpr:
		return &e.Token
	case *BlockBodyExpr:
		return &e.LBrace
	case *DurationExpr:
		return &e.Token
	case *ByteSizeExpr:
		return &e.Token
	case *ListExpr:
		return &e.LBracket
	case *ObjectExpr:
		return &e.LBrace
	case *CallExpr:
		return &e.Callee
	case *InlineBlockExpr:
		return &e.Type
	case *BadExpr:
		if len(e.Tokens) > 0 {
			return &e.Tokens[0]
		}
	}
	return nil
}

func lastTokenPtrOfExpr(expr Expr) *Token {
	switch e := expr.(type) {
	case *LiteralExpr:
		return &e.Token
	case *ConcatStringExpr:
		if !e.RParen.IsZero() {
			return &e.RParen
		}
		if len(e.Parts) > 0 {
			return &e.Parts[len(e.Parts)-1]
		}
		return &e.LParen
	case *IdentExpr:
		return &e.Token
	case *VarRefExpr:
		return &e.Token
	case *BlockBodyExpr:
		if !e.RBrace.IsZero() {
			return &e.RBrace
		}
		return &e.LBrace
	case *DurationExpr:
		return &e.Token
	case *ByteSizeExpr:
		return &e.Token
	case *ListExpr:
		if !e.RBracket.IsZero() {
			return &e.RBracket
		}
		return &e.LBracket
	case *ObjectExpr:
		if !e.RBrace.IsZero() {
			return &e.RBrace
		}
		return &e.LBrace
	case *CallExpr:
		if !e.RParen.IsZero() {
			return &e.RParen
		}
		return &e.LParen
	case *InlineBlockExpr:
		if !e.BodyRef.IsZero() {
			return &e.BodyRef
		}
		if !e.RBrace.IsZero() {
			return &e.RBrace
		}
		return &e.LBrace
	case *BadExpr:
		if len(e.Tokens) > 0 {
			return &e.Tokens[len(e.Tokens)-1]
		}
	}
	return nil
}
