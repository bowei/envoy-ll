package syntax

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
)

// Parse lexes and parses ELL source bytes into a lossless CST (*File) and any
// lexical or syntactic diagnostics.
func Parse(filename string, src []byte) (*File, []diag.Diagnostic) {
	sink := &diagSink{}
	lex := newLexer(filename, src, sink)
	tokens, eofTrivia := lex.lexAll()

	p := &parser{
		filename:  filename,
		tokens:    tokens,
		eofTrivia: eofTrivia,
		startPos:  lex.startPos,
		sink:      sink,
	}
	if len(tokens) > 0 {
		p.cur = tokens[0]
	}

	file := p.parseFile()
	return file, sink.diags
}

type parser struct {
	filename  string
	tokens    []Token
	eofTrivia []Trivia
	startPos  diag.Pos
	idx       int
	cur       Token
	prev      Token
	depth     int
	sink      *diagSink
}

func (p *parser) advance() Token {
	tok := p.cur
	p.prev = tok
	if p.idx+1 < len(p.tokens) {
		p.idx++
		p.cur = p.tokens[p.idx]
	}
	return tok
}

func (p *parser) isPunct(s string) bool {
	return p.cur.Kind == TokenPunct && p.cur.Raw == s
}

func hasLeadingNewline(tok Token) bool {
	for _, tr := range tok.Leading {
		if tr.Kind == TriviaNewline {
			return true
		}
	}
	return false
}

func hasTrailingNewline(tok Token) bool {
	for _, tr := range tok.Trailing {
		if tr.Kind == TriviaNewline {
			return true
		}
	}
	return false
}

func hasNewlineBetween(prev, next Token) bool {
	return hasTrailingNewline(prev) || hasLeadingNewline(next)
}

func spanBetween(start, end diag.Span) diag.Span {
	if start.IsZero() {
		return end
	}
	if end.IsZero() {
		return start
	}
	return diag.Span{
		File:  start.File,
		Start: start.Start,
		End:   end.End,
	}
}

func spanOfTokens(toks []Token) diag.Span {
	if len(toks) == 0 {
		return diag.Span{}
	}
	return spanBetween(toks[0].Span, toks[len(toks)-1].Span)
}

func endSpanOfExpr(fallback diag.Span, expr Expr) diag.Span {
	if expr == nil {
		return fallback
	}
	sp := expr.NodeSpan()
	if sp.IsZero() {
		return fallback
	}
	return sp
}

func canStartExpr(tok Token) bool {
	switch tok.Kind {
	case TokenString, TokenRawString, TokenNumber, TokenDuration, TokenByteSize, TokenIdent, TokenVarRef, TokenInvalid:
		return true
	case TokenPunct:
		return tok.Raw == "[" || tok.Raw == "{"
	default:
		return false
	}
}

func (p *parser) parseFile() *File {
	var items []Item
	for p.cur.Kind != TokenEOF {
		if p.isPunct("}") || p.isPunct("]") || p.isPunct(")") {
			tok := p.advance()
			p.sink.errorf(
				"E1019",
				tok.Span,
				"Remove extra closing delimiter.",
				"unexpected closing delimiter %q",
				tok.Raw,
			)
			items = append(items, &BadItem{Tokens: []Token{tok}, Span: tok.Span})
			continue
		}
		items = append(items, p.parseItem(false))
	}

	eofPos := p.cur.Span.End
	return &File{
		Path:      p.filename,
		Items:     items,
		EOFTrivia: p.eofTrivia,
		Span: diag.Span{
			File:  p.filename,
			Start: p.startPos,
			End:   eofPos,
		},
	}
}

func (p *parser) parseItem(inBlock bool) Item {
	switch p.cur.Kind {
	case TokenString:
		keyTok := p.advance()
		if !p.isPunct("=") {
			p.sink.errorf(
				"E1011",
				p.cur.Span,
				`Quoted strings may only start attributes ('"key" = value'), not block types.`,
				"expected '=' after quoted string key %s",
				keyTok.Raw,
			)
			skipped := p.syncToNextItem(inBlock, []Token{keyTok})
			return &BadItem{Tokens: skipped, Span: spanOfTokens(skipped)}
		}
		eqTok := p.advance()
		val := p.parseExpr()
		return &Attribute{
			Key:    keyTok,
			Equals: eqTok,
			Value:  val,
			Span:   spanBetween(keyTok.Span, endSpanOfExpr(eqTok.Span, val)),
		}

	case TokenDirective:
		if p.cur.Raw == "%let" {
			return p.parseLetDecl(inBlock)
		}
		dirTok := p.advance()
		return p.parseBlockAfterType(dirTok, inBlock)

	case TokenQualifiedIdent:
		keyTok := p.advance()
		if _, ok := DottedKeySegments(keyTok); !ok {
			p.sink.errorf(
				"E1010",
				keyTok.Span,
				"Dotted attribute keys must contain only identifier segments (e.g., a.b.c = value).",
				"invalid dotted attribute key %q",
				keyTok.Raw,
			)
			skipped := p.syncToNextItem(inBlock, []Token{keyTok})
			return &BadItem{Tokens: skipped, Span: spanOfTokens(skipped)}
		}
		if !p.isPunct("=") {
			p.sink.errorf(
				"E1011",
				p.cur.Span,
				"Add '= <value>' after dotted attribute key.",
				"expected '=' after dotted attribute key %q",
				keyTok.Raw,
			)
			skipped := p.syncToNextItem(inBlock, []Token{keyTok})
			return &BadItem{Tokens: skipped, Span: spanOfTokens(skipped)}
		}
		eqTok := p.advance()
		val := p.parseExpr()
		return &Attribute{
			Key:    keyTok,
			Equals: eqTok,
			Value:  val,
			Span:   spanBetween(keyTok.Span, endSpanOfExpr(eqTok.Span, val)),
		}

	case TokenIdent:
		identTok := p.advance()
		if p.isPunct("=") {
			eqTok := p.advance()
			val := p.parseExpr()
			return &Attribute{
				Key:    identTok,
				Equals: eqTok,
				Value:  val,
				Span:   spanBetween(identTok.Span, endSpanOfExpr(eqTok.Span, val)),
			}
		}
		if p.cur.Kind == TokenString || p.cur.Kind == TokenQualifiedIdent || p.cur.Kind == TokenVarRef || p.isPunct("{") {
			return p.parseBlockAfterType(identTok, inBlock)
		}
		p.sink.errorf(
			"E1012",
			p.cur.Span,
			"Add '= <value>' for an attribute or '{ ... }' for a block.",
			"expected '=', string label, or '{' after identifier %q",
			identTok.Raw,
		)
		skipped := p.syncToNextItem(inBlock, []Token{identTok})
		return &BadItem{Tokens: skipped, Span: spanOfTokens(skipped)}

	case TokenInvalid:
		// Lexer already emitted a diagnostic (E1001..E1009) for this token.
		tok := p.advance()
		return &BadItem{Tokens: []Token{tok}, Span: tok.Span}

	case TokenPunct:
		if p.cur.Raw == "]" || p.cur.Raw == ")" || (p.cur.Raw == "}" && !inBlock) {
			tok := p.advance()
			p.sink.errorf(
				"E1019",
				tok.Span,
				"Remove extra closing delimiter.",
				"unexpected closing delimiter %q",
				tok.Raw,
			)
			return &BadItem{Tokens: []Token{tok}, Span: tok.Span}
		}
		p.sink.errorf(
			"E1010",
			p.cur.Span,
			`Statements must be 'key = value' or 'block_type "label" { ... }'.`,
			"expected attribute or block statement, found %q",
			p.cur.Raw,
		)
		first := p.advance()
		skipped := p.syncToNextItem(inBlock, []Token{first})
		return &BadItem{Tokens: skipped, Span: spanOfTokens(skipped)}

	default:
		p.sink.errorf(
			"E1010",
			p.cur.Span,
			`Statements must be 'key = value' or 'block_type "label" { ... }'.`,
			"expected attribute or block statement, found %s (%q)",
			p.cur.Kind,
			p.cur.Raw,
		)
		first := p.advance()
		skipped := p.syncToNextItem(inBlock, []Token{first})
		return &BadItem{Tokens: skipped, Span: spanOfTokens(skipped)}
	}
}

func (p *parser) syncToNextItem(inBlock bool, prefix []Token) []Token {
	toks := prefix
	for p.cur.Kind != TokenEOF {
		if inBlock && p.isPunct("}") {
			break
		}
		if (p.cur.Kind == TokenIdent || p.cur.Kind == TokenQualifiedIdent || p.cur.Kind == TokenDirective || p.cur.Kind == TokenString) && len(toks) > 0 && hasNewlineBetween(toks[len(toks)-1], p.cur) {
			break
		}
		toks = append(toks, p.advance())
	}
	return toks
}

func (p *parser) parseLetDecl(inBlock bool) Item {
	dirTok := p.advance() // "%let"
	if p.cur.Kind != TokenVarRef {
		p.sink.errorf(
			"E1010",
			p.cur.Span,
			"Variable names in '%let' declarations must start with '$' (e.g., '%let $name = ...').",
			"expected variable name starting with '$' after '%%let', found %q",
			p.cur.Raw,
		)
		skipped := p.syncToNextItem(inBlock, []Token{dirTok})
		return &BadItem{Tokens: skipped, Span: spanOfTokens(skipped)}
	}
	nameTok := p.advance()
	if !p.isPunct("=") {
		p.sink.errorf(
			"E1011",
			p.cur.Span,
			"Add '= <value>' after variable name in '%let' declaration.",
			"expected '=' after %s in '%%let' declaration",
			nameTok.Raw,
		)
		skipped := p.syncToNextItem(inBlock, []Token{dirTok, nameTok})
		return &BadItem{Tokens: skipped, Span: spanOfTokens(skipped)}
	}
	eqTok := p.advance()
	var val Expr
	if p.isPunct("{") {
		val = p.parseBlockBody()
	} else {
		val = p.parseExpr()
	}
	return &LetDecl{
		Directive: dirTok,
		Name:      nameTok,
		Equals:    eqTok,
		Value:     val,
		Span:      spanBetween(dirTok.Span, endSpanOfExpr(eqTok.Span, val)),
	}
}

func (p *parser) parseBlockBody() Expr {
	lbrace := p.advance() // '{'

	p.depth++
	if p.depth > MaxNestingDepth {
		p.sink.errorf(
			"E1020",
			lbrace.Span,
			fmt.Sprintf("Reduce block/list/object nesting depth below %d.", MaxNestingDepth),
			"nesting depth exceeds maximum (%d)",
			MaxNestingDepth,
		)
		skipped := p.skipBalanced("{", "}", []Token{lbrace})
		p.depth--
		return &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)}
	}

	var items []Item
	var commas []Token
	for p.cur.Kind != TokenEOF && !p.isPunct("}") {
		item := p.parseItem(true)
		var comma Token
		if _, isAttr := item.(*Attribute); isAttr && p.isPunct(",") {
			comma = p.advance()
		}
		items = append(items, item)
		commas = append(commas, comma)
	}
	p.depth--

	if p.isPunct("}") {
		rbrace := p.advance()
		return &BlockBodyExpr{
			LBrace: lbrace,
			Items:  items,
			Commas: commas,
			RBrace: rbrace,
			Span:   spanBetween(lbrace.Span, rbrace.Span),
		}
	}

	p.sink.errorf(
		"E1014",
		p.cur.Span,
		fmt.Sprintf("Add matching '}' to close block body opened at line %d.", lbrace.Span.Start.Line),
		"unclosed block body — reached EOF before matching '}'",
	)
	endSp := lbrace.Span
	if len(items) > 0 {
		if sp := items[len(items)-1].NodeSpan(); !sp.IsZero() {
			endSp = sp
		}
	}
	if len(commas) > 0 && !commas[len(commas)-1].IsZero() {
		endSp = commas[len(commas)-1].Span
	}
	return &BlockBodyExpr{
		LBrace: lbrace,
		Items:  items,
		Commas: commas,
		Span:   spanBetween(lbrace.Span, endSp),
	}
}

func (p *parser) parseBlockAfterType(typeTok Token, inBlock bool) Item {
	lastHeaderTok := typeTok
	var labels []Token
	for p.cur.Kind == TokenString || p.cur.Kind == TokenQualifiedIdent {
		lbl := p.advance()
		labels = append(labels, lbl)
		lastHeaderTok = lbl
	}
	var foldedType Token
	var foldedLabels []Token
	if len(labels) > 0 && p.cur.Kind == TokenIdent &&
		(p.cur.Raw == "typed" || p.cur.Raw == "any" || p.cur.Raw == "any_raw") &&
		!hasNewlineBetween(labels[len(labels)-1], p.cur) {
		foldedType = p.advance()
		lastHeaderTok = foldedType
		for p.cur.Kind == TokenString || p.cur.Kind == TokenQualifiedIdent {
			lbl := p.advance()
			foldedLabels = append(foldedLabels, lbl)
			lastHeaderTok = lbl
		}
	}
	if p.cur.Kind == TokenVarRef && !hasNewlineBetween(lastHeaderTok, p.cur) {
		bodyRef := p.advance()
		return &Block{
			Type:         typeTok,
			Labels:       labels,
			FoldedType:   foldedType,
			FoldedLabels: foldedLabels,
			BodyRef:      bodyRef,
			Span:         spanBetween(typeTok.Span, bodyRef.Span),
		}
	}
	if !p.isPunct("{") {
		p.sink.errorf(
			"E1013",
			p.cur.Span,
			"Open the block body with '{'.",
			"expected '{' after block %q header",
			typeTok.Raw,
		)
		prefix := make([]Token, 0, 2+len(labels)+len(foldedLabels))
		prefix = append(prefix, typeTok)
		prefix = append(prefix, labels...)
		if !foldedType.IsZero() {
			prefix = append(prefix, foldedType)
			prefix = append(prefix, foldedLabels...)
		}
		skipped := p.syncToNextItem(inBlock, prefix)
		return &BadItem{Tokens: skipped, Span: spanOfTokens(skipped)}
	}
	lbrace := p.advance()

	p.depth++
	if p.depth > MaxNestingDepth {
		p.sink.errorf(
			"E1020",
			lbrace.Span,
			fmt.Sprintf("Reduce block/list/object nesting depth below %d.", MaxNestingDepth),
			"nesting depth exceeds maximum (%d)",
			MaxNestingDepth,
		)
		skipped := make([]Token, 0, 3+len(labels)+len(foldedLabels))
		skipped = append(skipped, typeTok)
		skipped = append(skipped, labels...)
		if !foldedType.IsZero() {
			skipped = append(skipped, foldedType)
			skipped = append(skipped, foldedLabels...)
		}
		skipped = append(skipped, lbrace)
		skipped = p.skipBalanced("{", "}", skipped)
		p.depth--
		return &BadItem{Tokens: skipped, Span: spanOfTokens(skipped)}
	}

	var items []Item
	for p.cur.Kind != TokenEOF && !p.isPunct("}") {
		items = append(items, p.parseItem(true))
	}
	p.depth--

	if p.isPunct("}") {
		rbrace := p.advance()
		return &Block{
			Type:         typeTok,
			Labels:       labels,
			FoldedType:   foldedType,
			FoldedLabels: foldedLabels,
			LBrace:       lbrace,
			Items:        items,
			RBrace:       rbrace,
			Span:         spanBetween(typeTok.Span, rbrace.Span),
		}
	}

	p.sink.errorf(
		"E1014",
		p.cur.Span,
		fmt.Sprintf("Add matching '}' to close block opened at line %d.", lbrace.Span.Start.Line),
		"unclosed block %q — reached EOF before matching '}'",
		typeTok.Raw,
	)
	endSp := lbrace.Span
	if len(items) > 0 {
		if sp := items[len(items)-1].NodeSpan(); !sp.IsZero() {
			endSp = sp
		}
	}
	return &Block{
		Type:         typeTok,
		Labels:       labels,
		FoldedType:   foldedType,
		FoldedLabels: foldedLabels,
		LBrace:       lbrace,
		Items:        items,
		Span:         spanBetween(typeTok.Span, endSp),
	}
}

// skipBalanced consumes tokens up to and including the matching closeDelim for
// an already-consumed openDelim (starting at nesting level 1) without recursion.
func (p *parser) skipBalanced(openDelim, closeDelim string, dst []Token) []Token {
	level := 1
	for p.cur.Kind != TokenEOF && level > 0 {
		tok := p.advance()
		dst = append(dst, tok)
		if tok.Kind == TokenPunct {
			if tok.Raw == openDelim {
				level++
			} else if tok.Raw == closeDelim {
				level--
			}
		}
	}
	return dst
}

func (p *parser) parseExpr() Expr {
	switch p.cur.Kind {
	case TokenString, TokenRawString:
		tok := p.advance()
		val, _ := UnquoteString(tok)
		return &LiteralExpr{
			Kind:   LiteralString,
			Token:  tok,
			StrVal: val,
			Span:   tok.Span,
		}

	case TokenNumber:
		tok := p.advance()
		if strings.ContainsAny(tok.Raw, ".eE") {
			f, err := strconv.ParseFloat(tok.Raw, 64)
			if err != nil {
				p.sink.errorf(
					"E1004",
					tok.Span,
					"Use a finite float64 literal.",
					"floating-point literal %q overflows float64",
					tok.Raw,
				)
				return &BadExpr{Tokens: []Token{tok}, Span: tok.Span}
			}
			return &LiteralExpr{
				Kind:     LiteralFloat,
				Token:    tok,
				FloatVal: f,
				Span:     tok.Span,
			}
		}
		return &LiteralExpr{
			Kind:  LiteralInt,
			Token: tok,
			Span:  tok.Span,
		}

	case TokenDuration:
		tok := p.advance()
		secs, nanos, _, _ := parseDurationExact(tok.Raw)
		return &DurationExpr{
			Token:   tok,
			Seconds: secs,
			Nanos:   nanos,
			Span:    tok.Span,
		}

	case TokenByteSize:
		tok := p.advance()
		b, u, _ := parseByteSizeExact(tok.Raw)
		return &ByteSizeExpr{
			Token: tok,
			Bytes: b,
			Unit:  u,
			Span:  tok.Span,
		}

	case TokenVarRef:
		tok := p.advance()
		return &VarRefExpr{
			Token: tok,
			Span:  tok.Span,
		}

	case TokenIdent:
		identTok := p.advance()
		if p.isPunct("(") {
			return p.parseCallAfterCallee(identTok)
		}
		if p.isPunct("{") || ((p.cur.Kind == TokenString || p.cur.Kind == TokenQualifiedIdent || p.cur.Kind == TokenVarRef) && !hasNewlineBetween(identTok, p.cur)) {
			return p.parseInlineBlockAfterType(identTok)
		}
		switch identTok.Raw {
		case "true":
			return &LiteralExpr{Kind: LiteralBool, Token: identTok, BoolVal: true, Span: identTok.Span}
		case "false":
			return &LiteralExpr{Kind: LiteralBool, Token: identTok, BoolVal: false, Span: identTok.Span}
		case "null":
			return &LiteralExpr{Kind: LiteralNull, Token: identTok, Span: identTok.Span}
		default:
			return &IdentExpr{Token: identTok, Span: identTok.Span}
		}

	case TokenPunct:
		if p.cur.Raw == "[" {
			return p.parseList()
		}
		if p.cur.Raw == "{" {
			return p.parseObject()
		}
		if p.cur.Raw == "(" {
			return p.parseConcatString()
		}
		p.sink.errorf(
			"E1015",
			p.cur.Span,
			"Expected a string, concatenated string, number, duration, byte size, identifier, list, object, call, or inline block.",
			"expected expression, found %q",
			p.cur.Raw,
		)
		return &BadExpr{Span: p.cur.Span}

	case TokenInvalid:
		// Lexer already emitted a diagnostic (E1001..E1009).
		tok := p.advance()
		return &BadExpr{Tokens: []Token{tok}, Span: tok.Span}

	default:
		p.sink.errorf(
			"E1015",
			p.cur.Span,
			"Expected a string, number, duration, byte size, identifier, list, object, call, or inline block.",
			"missing or invalid expression",
		)
		return &BadExpr{Span: p.cur.Span}
	}
}

func (p *parser) parseInlineBlockAfterType(typeTok Token) Expr {
	var labels []Token
	lastTok := typeTok
	for (p.cur.Kind == TokenString || p.cur.Kind == TokenQualifiedIdent) && !hasNewlineBetween(lastTok, p.cur) {
		lbl := p.advance()
		labels = append(labels, lbl)
		lastTok = lbl
	}
	if p.cur.Kind == TokenVarRef && !hasNewlineBetween(lastTok, p.cur) {
		bodyRef := p.advance()
		return &InlineBlockExpr{
			Type:    typeTok,
			Labels:  labels,
			BodyRef: bodyRef,
			Span:    spanBetween(typeTok.Span, bodyRef.Span),
		}
	}
	if !p.isPunct("{") {
		p.sink.errorf(
			"E1013",
			p.cur.Span,
			"Open the inline block body with '{'.",
			"expected '{' after inline block %q label(s)",
			typeTok.Raw,
		)
		toks := make([]Token, 0, 1+len(labels))
		toks = append(toks, typeTok)
		toks = append(toks, labels...)
		return &BadExpr{Tokens: toks, Span: spanOfTokens(toks)}
	}
	lbrace := p.advance()

	p.depth++
	if p.depth > MaxNestingDepth {
		p.sink.errorf(
			"E1020",
			lbrace.Span,
			fmt.Sprintf("Reduce block/list/object nesting depth below %d.", MaxNestingDepth),
			"nesting depth exceeds maximum (%d)",
			MaxNestingDepth,
		)
		skipped := make([]Token, 0, 2+len(labels))
		skipped = append(skipped, typeTok)
		skipped = append(skipped, labels...)
		skipped = append(skipped, lbrace)
		skipped = p.skipBalanced("{", "}", skipped)
		p.depth--
		return &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)}
	}

	var items []Item
	for p.cur.Kind != TokenEOF && !p.isPunct("}") {
		items = append(items, p.parseItem(true))
	}
	p.depth--

	if p.isPunct("}") {
		rbrace := p.advance()
		return &InlineBlockExpr{
			Type:   typeTok,
			Labels: labels,
			LBrace: lbrace,
			Items:  items,
			RBrace: rbrace,
			Span:   spanBetween(typeTok.Span, rbrace.Span),
		}
	}

	p.sink.errorf(
		"E1014",
		p.cur.Span,
		fmt.Sprintf("Add matching '}' to close block opened at line %d.", lbrace.Span.Start.Line),
		"unclosed inline block %q — reached EOF before matching '}'",
		typeTok.Raw,
	)
	endSp := lbrace.Span
	if len(items) > 0 {
		if sp := items[len(items)-1].NodeSpan(); !sp.IsZero() {
			endSp = sp
		}
	}
	return &InlineBlockExpr{
		Type:   typeTok,
		Labels: labels,
		LBrace: lbrace,
		Items:  items,
		Span:   spanBetween(typeTok.Span, endSp),
	}
}

func (p *parser) parseConcatString() Expr {
	lparen := p.advance() // '('
	p.depth++
	if p.depth > MaxNestingDepth {
		p.sink.errorf(
			"E1020",
			lparen.Span,
			fmt.Sprintf("Reduce nesting depth below %d.", MaxNestingDepth),
			"nesting depth exceeds maximum (%d)",
			MaxNestingDepth,
		)
		skipped := p.skipBalanced("(", ")", []Token{lparen})
		p.depth--
		return &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)}
	}

	var parts []Token
	var buf strings.Builder
	var bad bool
	var badToks []Token

	for p.cur.Kind != TokenEOF && !p.isPunct(")") {
		if p.cur.Kind == TokenString || p.cur.Kind == TokenRawString {
			tok := p.advance()
			val, _ := UnquoteString(tok)
			buf.WriteString(val)
			parts = append(parts, tok)
			continue
		}
		p.sink.errorf(
			"E1015",
			p.cur.Span,
			"Parenthesized string concatenation '( ... )' may only contain string literals.",
			"expected string literal inside parenthesized string concatenation, found %q",
			p.cur.Raw,
		)
		bad = true
		badToks = make([]Token, 0, 1+len(parts)+1)
		badToks = append(badToks, lparen)
		badToks = append(badToks, parts...)
		badToks = p.skipBalanced("(", ")", badToks)
		p.depth--
		return &BadExpr{Tokens: badToks, Span: spanOfTokens(badToks)}
	}
	p.depth--
	_ = bad

	if !p.isPunct(")") {
		p.sink.errorf(
			"E1017",
			p.cur.Span,
			fmt.Sprintf("Add matching ')' to close parenthesized string opened at line %d.", lparen.Span.Start.Line),
			"unclosed parenthesized string — reached EOF before matching ')'",
		)
		endSp := lparen.Span
		if len(parts) > 0 {
			endSp = parts[len(parts)-1].Span
		}
		return &ConcatStringExpr{
			LParen: lparen,
			Parts:  parts,
			Value:  buf.String(),
			Span:   spanBetween(lparen.Span, endSp),
		}
	}

	rparen := p.advance()
	if len(parts) == 0 {
		p.sink.errorf(
			"E1015",
			spanBetween(lparen.Span, rparen.Span),
			"Include at least one string literal inside '( ... )'.",
			"empty parenthesized string concatenation '()'",
		)
		return &BadExpr{
			Tokens: []Token{lparen, rparen},
			Span:   spanBetween(lparen.Span, rparen.Span),
		}
	}

	return &ConcatStringExpr{
		LParen: lparen,
		Parts:  parts,
		RParen: rparen,
		Value:  buf.String(),
		Span:   spanBetween(lparen.Span, rparen.Span),
	}
}

func (p *parser) parseList() Expr {
	lbracket := p.advance() // '['

	p.depth++
	if p.depth > MaxNestingDepth {
		p.sink.errorf(
			"E1020",
			lbracket.Span,
			fmt.Sprintf("Reduce block/list/object nesting depth below %d.", MaxNestingDepth),
			"nesting depth exceeds maximum (%d)",
			MaxNestingDepth,
		)
		skipped := p.skipBalanced("[", "]", []Token{lbracket})
		p.depth--
		return &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)}
	}

	var elems []Expr
	var commas []Token
	for p.cur.Kind != TokenEOF && !p.isPunct("]") {
		if p.isPunct("}") {
			break
		}
		beforeIdx := p.idx
		elem := p.parseExpr()
		if p.idx == beforeIdx {
			// parseExpr returned an empty BadExpr without consuming cur.
			if p.isPunct(",") {
				elems = append(elems, elem)
				commas = append(commas, p.advance())
				continue
			}
			tok := p.advance()
			if bad, ok := elem.(*BadExpr); ok {
				bad.Tokens = append(bad.Tokens, tok)
				bad.Span = tok.Span
			}
			elems = append(elems, elem)
			if p.isPunct(",") {
				commas = append(commas, p.advance())
			} else if !p.isPunct("]") && !p.isPunct("}") && p.cur.Kind != TokenEOF {
				commas = append(commas, Token{})
			}
			continue
		}
		elems = append(elems, elem)
		if p.isPunct(",") {
			commas = append(commas, p.advance())
			continue
		}
		if p.isPunct("]") || p.isPunct("}") || p.cur.Kind == TokenEOF {
			break
		}
		// Missing comma between elements.
		p.sink.errorf(
			"E1016",
			p.cur.Span,
			"Separate list elements with ',' and close with ']'.",
			"expected ',' or ']' in list literal, found %q",
			p.cur.Raw,
		)
		commas = append(commas, Token{}) // keep comma index aligned with element index
		if !canStartExpr(p.cur) {
			var skipped []Token
			for p.cur.Kind != TokenEOF && !p.isPunct(",") && !p.isPunct("]") && !p.isPunct("}") && !canStartExpr(p.cur) {
				skipped = append(skipped, p.advance())
			}
			if len(skipped) > 0 {
				elems = append(elems, &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)})
				if p.isPunct(",") {
					commas = append(commas, p.advance())
				} else if !p.isPunct("]") && !p.isPunct("}") && p.cur.Kind != TokenEOF {
					commas = append(commas, Token{})
				}
			}
		}
	}
	p.depth--

	if p.isPunct("]") {
		rbracket := p.advance()
		return &ListExpr{
			LBracket: lbracket,
			Elements: elems,
			Commas:   commas,
			RBracket: rbracket,
			Span:     spanBetween(lbracket.Span, rbracket.Span),
		}
	}

	p.sink.errorf(
		"E1016",
		p.cur.Span,
		"Separate list elements with ',' and close with ']'.",
		"unclosed list literal — expected ']'",
	)
	endSp := lbracket.Span
	if len(elems) > 0 {
		endSp = endSpanOfExpr(endSp, elems[len(elems)-1])
	}
	if len(commas) > 0 && !commas[len(commas)-1].IsZero() {
		endSp = commas[len(commas)-1].Span
	}
	return &ListExpr{
		LBracket: lbracket,
		Elements: elems,
		Commas:   commas,
		Span:     spanBetween(lbracket.Span, endSp),
	}
}

func (p *parser) parseObject() Expr {
	lbrace := p.advance() // '{'

	p.depth++
	if p.depth > MaxNestingDepth {
		p.sink.errorf(
			"E1020",
			lbrace.Span,
			fmt.Sprintf("Reduce block/list/object nesting depth below %d.", MaxNestingDepth),
			"nesting depth exceeds maximum (%d)",
			MaxNestingDepth,
		)
		skipped := p.skipBalanced("{", "}", []Token{lbrace})
		p.depth--
		return &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)}
	}

	var entries []ObjectEntry
	for p.cur.Kind != TokenEOF && !p.isPunct("}") {
		validObjKey := p.cur.Kind == TokenIdent || p.cur.Kind == TokenString
		if p.cur.Kind == TokenQualifiedIdent {
			_, validObjKey = DottedKeySegments(p.cur)
		}
		if !validObjKey {
			if p.cur.Kind != TokenInvalid {
				p.sink.errorf(
					"E1017",
					p.cur.Span,
					"Object entries have the form 'key = value'.",
					"expected identifier or string key in object literal, found %q",
					p.cur.Raw,
				)
			}
			first := p.advance()
			skipped := []Token{first}
			for p.cur.Kind != TokenEOF && !p.isPunct("}") && !p.isPunct(",") {
				if (p.cur.Kind == TokenIdent || p.cur.Kind == TokenQualifiedIdent || p.cur.Kind == TokenString) && hasNewlineBetween(skipped[len(skipped)-1], p.cur) {
					break
				}
				skipped = append(skipped, p.advance())
			}
			var commaTok Token
			if p.isPunct(",") {
				commaTok = p.advance()
			}
			entries = append(entries, ObjectEntry{
				Value: &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)},
				Comma: commaTok,
				Span:  spanOfTokens(skipped),
			})
			continue
		}

		keyTok := p.advance()
		if !p.isPunct("=") {
			p.sink.errorf(
				"E1017",
				p.cur.Span,
				"Object entries have the form 'key = value'.",
				"expected '=' after object key %q",
				keyTok.Raw,
			)
			var skipped []Token
			for p.cur.Kind != TokenEOF && !p.isPunct("}") && !p.isPunct(",") {
				last := keyTok
				if len(skipped) > 0 {
					last = skipped[len(skipped)-1]
				}
				if (p.cur.Kind == TokenIdent || p.cur.Kind == TokenString) && hasNewlineBetween(last, p.cur) {
					break
				}
				skipped = append(skipped, p.advance())
			}
			var commaTok Token
			if p.isPunct(",") {
				commaTok = p.advance()
			}
			var bad Expr
			endSp := keyTok.Span
			if len(skipped) > 0 {
				bad = &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)}
				endSp = bad.NodeSpan()
			}
			entries = append(entries, ObjectEntry{
				Key:   keyTok,
				Value: bad,
				Comma: commaTok,
				Span:  spanBetween(keyTok.Span, endSp),
			})
			continue
		}

		eqTok := p.advance()
		val := p.parseExpr()

		var commaTok Token
		if p.isPunct(",") {
			commaTok = p.advance()
		} else if !p.isPunct("}") && p.cur.Kind != TokenEOF && !hasNewlineBetween(p.prev, p.cur) {
			p.sink.errorf(
				"E1017",
				p.cur.Span,
				"Separate object entries with ',' or a newline.",
				"expected ',' or newline between object entries, found %q",
				p.cur.Raw,
			)
			if p.cur.Kind != TokenIdent && p.cur.Kind != TokenString {
				var skipped []Token
				for p.cur.Kind != TokenEOF && !p.isPunct("}") && !p.isPunct(",") {
					if (p.cur.Kind == TokenIdent || p.cur.Kind == TokenString) && len(skipped) > 0 && hasNewlineBetween(skipped[len(skipped)-1], p.cur) {
						break
					}
					skipped = append(skipped, p.advance())
				}
				if p.isPunct(",") {
					commaTok = p.advance()
				}
				entries = append(entries, ObjectEntry{
					Key:    keyTok,
					Equals: eqTok,
					Value:  val,
					Span:   spanBetween(keyTok.Span, endSpanOfExpr(eqTok.Span, val)),
				})
				if len(skipped) > 0 {
					entries = append(entries, ObjectEntry{
						Value: &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)},
						Comma: commaTok,
						Span:  spanOfTokens(skipped),
					})
				}
				continue
			}
		}

		endSp := endSpanOfExpr(eqTok.Span, val)
		if !commaTok.IsZero() {
			endSp = commaTok.Span
		}
		entries = append(entries, ObjectEntry{
			Key:    keyTok,
			Equals: eqTok,
			Value:  val,
			Comma:  commaTok,
			Span:   spanBetween(keyTok.Span, endSp),
		})
	}
	p.depth--

	if p.isPunct("}") {
		rbrace := p.advance()
		return &ObjectExpr{
			LBrace:  lbrace,
			Entries: entries,
			RBrace:  rbrace,
			Span:    spanBetween(lbrace.Span, rbrace.Span),
		}
	}

	p.sink.errorf(
		"E1017",
		p.cur.Span,
		"Add matching '}' to close object literal.",
		"unclosed object literal — expected '}'",
	)
	endSp := lbrace.Span
	if len(entries) > 0 {
		if sp := entries[len(entries)-1].Span; !sp.IsZero() {
			endSp = sp
		}
	}
	return &ObjectExpr{
		LBrace:  lbrace,
		Entries: entries,
		Span:    spanBetween(lbrace.Span, endSp),
	}
}

func (p *parser) parseCallAfterCallee(calleeTok Token) Expr {
	lparen := p.advance() // '('

	p.depth++
	if p.depth > MaxNestingDepth {
		p.sink.errorf(
			"E1020",
			lparen.Span,
			fmt.Sprintf("Reduce block/list/object nesting depth below %d.", MaxNestingDepth),
			"nesting depth exceeds maximum (%d)",
			MaxNestingDepth,
		)
		skipped := p.skipBalanced("(", ")", []Token{calleeTok, lparen})
		p.depth--
		return &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)}
	}

	var args []Expr
	var commas []Token
	for p.cur.Kind != TokenEOF && !p.isPunct(")") {
		if p.isPunct("}") || p.isPunct("]") {
			break
		}
		beforeIdx := p.idx
		arg := p.parseExpr()
		if p.idx == beforeIdx {
			if p.isPunct(",") {
				args = append(args, arg)
				commas = append(commas, p.advance())
				continue
			}
			tok := p.advance()
			if bad, ok := arg.(*BadExpr); ok {
				bad.Tokens = append(bad.Tokens, tok)
				bad.Span = tok.Span
			}
			args = append(args, arg)
			if p.isPunct(",") {
				commas = append(commas, p.advance())
			} else if !p.isPunct(")") && !p.isPunct("}") && !p.isPunct("]") && p.cur.Kind != TokenEOF {
				commas = append(commas, Token{})
			}
			continue
		}
		args = append(args, arg)
		if p.isPunct(",") {
			commas = append(commas, p.advance())
			continue
		}
		if p.isPunct(")") || p.isPunct("}") || p.isPunct("]") || p.cur.Kind == TokenEOF {
			break
		}
		p.sink.errorf(
			"E1018",
			p.cur.Span,
			"Close call arguments with ')'.",
			"expected ',' or ')' in call to %q, found %q",
			calleeTok.Raw,
			p.cur.Raw,
		)
		commas = append(commas, Token{})
		if !canStartExpr(p.cur) {
			var skipped []Token
			for p.cur.Kind != TokenEOF && !p.isPunct(",") && !p.isPunct(")") && !p.isPunct("}") && !p.isPunct("]") && !canStartExpr(p.cur) {
				skipped = append(skipped, p.advance())
			}
			if len(skipped) > 0 {
				args = append(args, &BadExpr{Tokens: skipped, Span: spanOfTokens(skipped)})
				if p.isPunct(",") {
					commas = append(commas, p.advance())
				} else if !p.isPunct(")") && !p.isPunct("}") && !p.isPunct("]") && p.cur.Kind != TokenEOF {
					commas = append(commas, Token{})
				}
			}
		}
	}
	p.depth--

	if p.isPunct(")") {
		rparen := p.advance()
		return &CallExpr{
			Callee: calleeTok,
			LParen: lparen,
			Args:   args,
			Commas: commas,
			RParen: rparen,
			Span:   spanBetween(calleeTok.Span, rparen.Span),
		}
	}

	p.sink.errorf(
		"E1018",
		p.cur.Span,
		"Close call arguments with ')'.",
		"unclosed call to %q — expected ')'",
		calleeTok.Raw,
	)
	endSp := lparen.Span
	if len(args) > 0 {
		endSp = endSpanOfExpr(endSp, args[len(args)-1])
	}
	if len(commas) > 0 && !commas[len(commas)-1].IsZero() {
		endSp = commas[len(commas)-1].Span
	}
	return &CallExpr{
		Callee: calleeTok,
		LParen: lparen,
		Args:   args,
		Commas: commas,
		Span:   spanBetween(calleeTok.Span, endSp),
	}
}
