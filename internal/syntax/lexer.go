package syntax

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/envoy-little-lang/ell/internal/diag"
)

type diagSink struct {
	diags    []diag.Diagnostic
	errCount int
	capped   bool
}

func (s *diagSink) add(d diag.Diagnostic) {
	if d.Severity == diag.SeverityError {
		if s.errCount >= MaxDiagnostics {
			if !s.capped {
				s.capped = true
				s.diags = append(s.diags, diag.Diagnostic{
					Code:     "I1001",
					Severity: diag.SeverityInfo,
					Message:  fmt.Sprintf("diagnostic limit (%d) reached; further syntax errors suppressed", MaxDiagnostics),
					Span:     d.Span,
					Hint:     "Fix earlier syntax errors to reveal any remaining diagnostics.",
				})
			}
			return
		}
		s.errCount++
	}
	s.diags = append(s.diags, d)
}

func (s *diagSink) errorf(code string, span diag.Span, hint, format string, args ...any) {
	s.add(diag.Diagnostic{
		Code:     code,
		Severity: diag.SeverityError,
		Message:  fmt.Sprintf(format, args...),
		Span:     span,
		Hint:     hint,
	})
}

func (s *diagSink) warningf(code string, span diag.Span, hint, format string, args ...any) {
	s.add(diag.Diagnostic{
		Code:     code,
		Severity: diag.SeverityWarning,
		Message:  fmt.Sprintf(format, args...),
		Span:     span,
		Hint:     hint,
	})
}

type lexer struct {
	filename string
	src      []byte
	offset   int
	line     int
	col      int
	sink     *diagSink
	startPos diag.Pos // start position after optional BOM
}

func newLexer(filename string, src []byte, sink *diagSink) *lexer {
	l := &lexer{
		filename: filename,
		src:      src,
		offset:   0,
		line:     1,
		col:      1,
		sink:     sink,
	}
	// Strip optional leading UTF-8 BOM (0xEF 0xBB 0xBF) with W1001.
	if len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		l.offset = 3
		l.sink.warningf(
			"W1001",
			diag.Span{
				File:  filename,
				Start: diag.Pos{Offset: 0, Line: 1, Column: 1},
				End:   diag.Pos{Offset: 3, Line: 1, Column: 1},
			},
			"Run 'ell fmt -w' to save without BOM.",
			"leading UTF-8 BOM (U+FEFF) detected and stripped",
		)
	}
	l.startPos = l.pos()
	return l
}

func (l *lexer) pos() diag.Pos {
	return diag.Pos{
		Offset: l.offset,
		Line:   l.line,
		Column: l.col,
	}
}

func (l *lexer) spanFrom(start diag.Pos) diag.Span {
	return diag.Span{
		File:  l.filename,
		Start: start,
		End:   l.pos(),
	}
}

func (l *lexer) eof() bool {
	return l.offset >= len(l.src)
}

func (l *lexer) peek() byte {
	if l.offset >= len(l.src) {
		return 0
	}
	return l.src[l.offset]
}

func (l *lexer) peekAt(delta int) byte {
	idx := l.offset + delta
	if idx < 0 || idx >= len(l.src) {
		return 0
	}
	return l.src[idx]
}

// advanceByte advances a single ASCII byte (caller ensures not newline or handles newline).
func (l *lexer) advanceByte() byte {
	b := l.src[l.offset]
	l.offset++
	l.col++
	return b
}

// advanceNewline advances over "\r\n" or "\n".
func (l *lexer) advanceNewline() string {
	start := l.offset
	if l.src[l.offset] == '\r' && l.offset+1 < len(l.src) && l.src[l.offset+1] == '\n' {
		l.offset += 2
	} else {
		l.offset++
	}
	l.line++
	l.col = 1
	return string(l.src[start:l.offset])
}

// advanceRune decodes and advances one UTF-8 rune, emitting E1001 on invalid UTF-8.
// Does NOT handle newlines; caller checks '\n'/'\r' first if needed.
func (l *lexer) advanceRune() (rune, bool) {
	b := l.src[l.offset]
	if b < utf8.RuneSelf {
		l.offset++
		l.col++
		return rune(b), true
	}
	start := l.pos()
	r, size := utf8.DecodeRune(l.src[l.offset:])
	l.offset += size
	l.col++
	if r == utf8.RuneError && size == 1 {
		l.sink.errorf(
			"E1001",
			l.spanFrom(start),
			"Ensure the .ell file is valid UTF-8.",
			"invalid UTF-8 byte sequence 0x%02X",
			b,
		)
		return utf8.RuneError, false
	}
	return r, true
}

func (l *lexer) scanWhitespace() Trivia {
	start := l.pos()
	startOff := l.offset
	for !l.eof() && isHorizWS(l.peek()) {
		l.advanceByte()
	}
	return Trivia{
		Kind: TriviaWhitespace,
		Text: string(l.src[startOff:l.offset]),
		Span: l.spanFrom(start),
	}
}

func (l *lexer) scanComment() Trivia {
	start := l.pos()
	startOff := l.offset
	l.advanceByte() // '#'
	for !l.eof() {
		c := l.peek()
		if c == '\n' || c == '\r' {
			break
		}
		l.advanceRune()
	}
	return Trivia{
		Kind: TriviaComment,
		Text: string(l.src[startOff:l.offset]),
		Span: l.spanFrom(start),
	}
}

func (l *lexer) scanLeadingTrivia() []Trivia {
	var trivia []Trivia
	for !l.eof() {
		c := l.peek()
		switch {
		case isHorizWS(c):
			trivia = append(trivia, l.scanWhitespace())
		case c == '\n' || (c == '\r' && l.peekAt(1) == '\n'):
			start := l.pos()
			txt := l.advanceNewline()
			trivia = append(trivia, Trivia{
				Kind: TriviaNewline,
				Text: txt,
				Span: l.spanFrom(start),
			})
		case c == '#':
			trivia = append(trivia, l.scanComment())
		default:
			return trivia
		}
	}
	return trivia
}

func (l *lexer) scanTrailingTrivia() []Trivia {
	var trivia []Trivia
	for !l.eof() {
		c := l.peek()
		switch {
		case isHorizWS(c):
			trivia = append(trivia, l.scanWhitespace())
		case c == '#':
			trivia = append(trivia, l.scanComment())
		case c == '\n' || (c == '\r' && l.peekAt(1) == '\n'):
			start := l.pos()
			txt := l.advanceNewline()
			trivia = append(trivia, Trivia{
				Kind: TriviaNewline,
				Text: txt,
				Span: l.spanFrom(start),
			})
			return trivia
		default:
			return trivia
		}
	}
	return trivia
}

func (l *lexer) lexAll() ([]Token, []Trivia) {
	// Pre-size token slice heuristically (~1 token per 8 bytes).
	est := len(l.src)/8 + 4
	tokens := make([]Token, 0, est)
	for {
		leading := l.scanLeadingTrivia()
		if l.eof() {
			eofPos := l.pos()
			tokens = append(tokens, Token{
				Kind: TokenEOF,
				Span: diag.Span{File: l.filename, Start: eofPos, End: eofPos},
			})
			return tokens, leading
		}
		tok := l.scanToken()
		tok.Leading = leading
		tok.Trailing = l.scanTrailingTrivia()
		tokens = append(tokens, tok)
	}
}

func (l *lexer) scanToken() Token {
	c := l.peek()
	switch {
	case isIdentStart(c):
		return l.scanIdent()
	case c == '%' && isIdentStart(l.peekAt(1)):
		return l.scanDirective()
	case c == '$' && isIdentStart(l.peekAt(1)):
		return l.scanVarRef()
	case c == '"':
		if l.peekAt(1) == '"' && l.peekAt(2) == '"' {
			return l.scanRawString()
		}
		return l.scanString()
	case isDigit(c) || (c == '-' && isDigit(l.peekAt(1))):
		return l.scanNumeric()
	case c == '=' || c == '{' || c == '}' || c == '[' || c == ']' || c == '(' || c == ')' || c == ',':
		start := l.pos()
		l.advanceByte()
		return Token{
			Kind: TokenPunct,
			Raw:  string(c),
			Span: l.spanFrom(start),
		}
	case c == '/' && l.peekAt(1) == '/':
		return l.scanSlashSlashCommentError()
	case c == '/' && l.peekAt(1) == '*':
		return l.scanBlockCommentError()
	case c < 0x20:
		// Control character outside string/comment (including lone '\r').
		start := l.pos()
		l.advanceByte()
		span := l.spanFrom(start)
		l.sink.errorf(
			"E1009",
			span,
			"Remove non-printable control character.",
			"illegal ASCII control character 0x%02X",
			c,
		)
		return Token{
			Kind: TokenInvalid,
			Raw:  string(c),
			Span: span,
		}
	default:
		start := l.pos()
		startOff := l.offset
		r, validUTF8 := l.advanceRune()
		raw := string(l.src[startOff:l.offset])
		span := l.spanFrom(start)
		if validUTF8 {
			hint := "Remove or quote unexpected character."
			switch r {
			case ';':
				hint = "ELL does not use semicolons; remove ';'."
			case '-':
				hint = "Negative numbers and durations require digits immediately after '-'."
			}
			l.sink.errorf(
				"E1008",
				span,
				hint,
				"unexpected character %q",
				r,
			)
		}
		return Token{
			Kind: TokenInvalid,
			Raw:  raw,
			Span: span,
		}
	}
}

func (l *lexer) scanDirective() Token {
	start := l.pos()
	startOff := l.offset
	l.advanceByte() // '%'
	l.advanceByte() // first ident char
	for !l.eof() && isIdentContinue(l.peek()) {
		l.advanceByte()
	}
	return Token{
		Kind: TokenDirective,
		Raw:  string(l.src[startOff:l.offset]),
		Span: l.spanFrom(start),
	}
}

func (l *lexer) scanVarRef() Token {
	start := l.pos()
	startOff := l.offset
	l.advanceByte() // '$'
	l.advanceByte() // first ident char
	for !l.eof() && isIdentContinue(l.peek()) {
		l.advanceByte()
	}
	return Token{
		Kind: TokenVarRef,
		Raw:  string(l.src[startOff:l.offset]),
		Span: l.spanFrom(start),
	}
}

func (l *lexer) scanIdent() Token {
	start := l.pos()
	startOff := l.offset
	l.advanceByte()
	for !l.eof() && isIdentContinue(l.peek()) {
		l.advanceByte()
	}
	if !l.eof() && l.peek() == '.' {
		next := l.peekAt(1)
		if isIdentStart(next) {
			for !l.eof() && l.peek() == '.' && isIdentStart(l.peekAt(1)) {
				l.advanceByte() // '.'
				l.advanceByte() // ident start
				for !l.eof() && isIdentContinue(l.peek()) {
					l.advanceByte()
				}
			}
			return Token{
				Kind: TokenQualifiedIdent,
				Raw:  string(l.src[startOff:l.offset]),
				Span: l.spanFrom(start),
			}
		}
		if next == '"' && !(l.peekAt(2) == '"' && l.peekAt(3) == '"') {
			l.advanceByte() // '.'
			strTok := l.scanString()
			kind := TokenQualifiedIdent
			if strTok.Kind == TokenInvalid {
				kind = TokenInvalid
			}
			return Token{
				Kind: kind,
				Raw:  string(l.src[startOff:l.offset]),
				Span: l.spanFrom(start),
			}
		}
	}
	return Token{
		Kind: TokenIdent,
		Raw:  string(l.src[startOff:l.offset]),
		Span: l.spanFrom(start),
	}
}

func (l *lexer) scanSlashSlashCommentError() Token {
	start := l.pos()
	startOff := l.offset
	for !l.eof() {
		c := l.peek()
		if c == '\n' || c == '\r' {
			break
		}
		l.advanceRune()
	}
	span := l.spanFrom(start)
	l.sink.errorf(
		"E1008",
		span,
		"ELL uses '#' for line comments.",
		"unsupported '//' comment delimiter",
	)
	return Token{
		Kind: TokenInvalid,
		Raw:  string(l.src[startOff:l.offset]),
		Span: span,
	}
}

func (l *lexer) scanBlockCommentError() Token {
	start := l.pos()
	startOff := l.offset
	l.advanceByte() // '/'
	l.advanceByte() // '*'
	for !l.eof() {
		c := l.peek()
		if c == '*' && l.peekAt(1) == '/' {
			l.advanceByte()
			l.advanceByte()
			break
		}
		if c == '\n' || (c == '\r' && l.peekAt(1) == '\n') {
			l.advanceNewline()
			continue
		}
		l.advanceRune()
	}
	span := l.spanFrom(start)
	l.sink.errorf(
		"E1008",
		span,
		"ELL uses '#' for line comments.",
		"unsupported '/* ... */' comment delimiter",
	)
	return Token{
		Kind: TokenInvalid,
		Raw:  string(l.src[startOff:l.offset]),
		Span: span,
	}
}

func (l *lexer) scanString() Token {
	start := l.pos()
	startOff := l.offset
	l.advanceByte() // opening '"'

	malformed := false
	for {
		if l.eof() {
			span := l.spanFrom(start)
			l.sink.errorf(
				"E1002",
				span,
				`Close string with '"' or use '"""..."""' for multiline strings.`,
				"unterminated string literal",
			)
			return Token{
				Kind: TokenInvalid,
				Raw:  string(l.src[startOff:l.offset]),
				Span: span,
			}
		}
		c := l.peek()
		if c == '"' {
			l.advanceByte()
			break
		}
		if c == '\n' || c == '\r' {
			// Stop before newline so the rest of the file recovers cleanly.
			span := l.spanFrom(start)
			l.sink.errorf(
				"E1002",
				span,
				`Close string with '"' or use '"""..."""' for multiline strings.`,
				"unescaped newline in string literal",
			)
			return Token{
				Kind: TokenInvalid,
				Raw:  string(l.src[startOff:l.offset]),
				Span: span,
			}
		}
		if c == '\\' {
			escStart := l.pos()
			l.advanceByte() // '\'
			if l.eof() || l.peek() == '\n' || l.peek() == '\r' {
				span := l.spanFrom(start)
				l.sink.errorf(
					"E1002",
					span,
					`Close string with '"' or use '"""..."""' for multiline strings.`,
					"unterminated escape sequence in string literal",
				)
				return Token{
					Kind: TokenInvalid,
					Raw:  string(l.src[startOff:l.offset]),
					Span: span,
				}
			}
			esc := l.peek()
			switch esc {
			case '\\', '"', 'n', 'r', 't', 'b', 'f':
				l.advanceByte()
			case 'u':
				l.advanceByte()
				hexStart := l.offset
				okHex := true
				for k := 0; k < 4; k++ {
					if l.eof() || !isHexDigit(l.peek()) {
						okHex = false
						break
					}
					l.advanceByte()
				}
				if !okHex {
					l.sink.errorf(
						"E1002",
						l.spanFrom(escStart),
						`Use 4 hexadecimal digits after '\u' (e.g., '\u0041').`,
						"invalid \\u escape sequence in string literal",
					)
					malformed = true
					continue
				}
				v1, _ := parseHexUint(string(l.src[hexStart:l.offset]))
				if v1 >= 0xD800 && v1 <= 0xDBFF {
					// High surrogate: must be followed by low surrogate \uDC00..\uDFFF.
					if l.offset+6 <= len(l.src) && l.src[l.offset] == '\\' && l.src[l.offset+1] == 'u' {
						v2, err2 := parseHexUint(string(l.src[l.offset+2 : l.offset+6]))
						if err2 == nil && v2 >= 0xDC00 && v2 <= 0xDFFF {
							for k := 0; k < 6; k++ {
								l.advanceByte()
							}
							continue
						}
					}
					l.sink.errorf(
						"E1002",
						l.spanFrom(escStart),
						`Pair high surrogate \uD800-\uDBFF with a low surrogate \uDC00-\uDFFF or use \UXXXXXXXX.`,
						"lone UTF-16 high surrogate \\u%04X in string literal",
						v1,
					)
					malformed = true
				} else if v1 >= 0xDC00 && v1 <= 0xDFFF {
					l.sink.errorf(
						"E1002",
						l.spanFrom(escStart),
						`Remove lone low surrogate or pair it after a high surrogate.`,
						"lone UTF-16 low surrogate \\u%04X in string literal",
						v1,
					)
					malformed = true
				}
			case 'U':
				l.advanceByte()
				hexStart := l.offset
				okHex := true
				for k := 0; k < 8; k++ {
					if l.eof() || !isHexDigit(l.peek()) {
						okHex = false
						break
					}
					l.advanceByte()
				}
				if !okHex {
					l.sink.errorf(
						"E1002",
						l.spanFrom(escStart),
						`Use 8 hexadecimal digits after '\U' (e.g., '\U0001F600').`,
						"invalid \\U escape sequence in string literal",
					)
					malformed = true
					continue
				}
				v, _ := parseHexUint(string(l.src[hexStart:l.offset]))
				if v > 0x10FFFF || (v >= 0xD800 && v <= 0xDFFF) {
					l.sink.errorf(
						"E1002",
						l.spanFrom(escStart),
						`Unicode scalar values must be in 0x00000000..0x0010FFFF excluding surrogates.`,
						"invalid Unicode scalar value \\U%08X in string literal",
						v,
					)
					malformed = true
				}
			default:
				r, _ := l.advanceRune()
				l.sink.errorf(
					"E1002",
					l.spanFrom(escStart),
					`Valid string escapes are \\, \", \n, \r, \t, \b, \f, \uXXXX, and \UXXXXXXXX.`,
					"invalid escape sequence \\%c in string literal",
					r,
				)
				malformed = true
			}
			continue
		}
		if c < 0x20 {
			ctrlStart := l.pos()
			l.advanceByte()
			l.sink.errorf(
				"E1002",
				l.spanFrom(ctrlStart),
				`Escape control characters using \t, \b, \f, or \uXXXX.`,
				"unescaped control character 0x%02X in string literal",
				c,
			)
			malformed = true
			continue
		}
		l.advanceRune()
	}

	kind := TokenString
	if malformed {
		kind = TokenInvalid
	}
	return Token{
		Kind: kind,
		Raw:  string(l.src[startOff:l.offset]),
		Span: l.spanFrom(start),
	}
}

func (l *lexer) scanRawString() Token {
	start := l.pos()
	startOff := l.offset
	// Consume opening """
	l.advanceByte()
	l.advanceByte()
	l.advanceByte()

	foundClose := false
	for !l.eof() {
		c := l.peek()
		if c == '"' && l.peekAt(1) == '"' && l.peekAt(2) == '"' {
			l.advanceByte()
			l.advanceByte()
			l.advanceByte()
			foundClose = true
			break
		}
		if c == '\n' || (c == '\r' && l.peekAt(1) == '\n') {
			l.advanceNewline()
			continue
		}
		l.advanceRune()
	}

	raw := string(l.src[startOff:l.offset])
	span := l.spanFrom(start)
	if !foundClose {
		l.sink.errorf(
			"E1003",
			span,
			`Close multiline raw string with '"""' on its own indented line.`,
			"unterminated raw multiline string literal",
		)
		return Token{
			Kind: TokenInvalid,
			Raw:  raw,
			Span: span,
		}
	}

	_, errDet, err := unquoteRawString(raw)
	if err != nil {
		errSpan := span
		hint := `Indent all non-empty lines at least as far as the closing '"""'.`
		msg := err.Error()
		if errDet != nil {
			errSpan = subSpanInRaw(l.filename, start, raw, errDet.startOff, errDet.endOff)
			hint = errDet.hint
			msg = errDet.msg
		}
		l.sink.errorf("E1003", errSpan, hint, "%s", msg)
		return Token{
			Kind: TokenInvalid,
			Raw:  raw,
			Span: span,
		}
	}

	return Token{
		Kind: TokenRawString,
		Raw:  raw,
		Span: span,
	}
}

func subSpanInRaw(filename string, base diag.Pos, raw string, startOff, endOff int) diag.Span {
	advancePos := func(p diag.Pos, s string) diag.Pos {
		for i := 0; i < len(s); {
			if s[i] == '\r' && i+1 < len(s) && s[i+1] == '\n' {
				p.Offset += 2
				p.Line++
				p.Column = 1
				i += 2
				continue
			}
			if s[i] == '\n' {
				p.Offset++
				p.Line++
				p.Column = 1
				i++
				continue
			}
			_, size := utf8.DecodeRuneInString(s[i:])
			p.Offset += size
			p.Column++
			i += size
		}
		return p
	}
	if startOff < 0 {
		startOff = 0
	}
	if endOff > len(raw) {
		endOff = len(raw)
	}
	if endOff < startOff {
		endOff = startOff
	}
	sPos := advancePos(base, raw[:startOff])
	ePos := advancePos(sPos, raw[startOff:endOff])
	return diag.Span{File: filename, Start: sPos, End: ePos}
}

func isUnitStart(src []byte, off int) bool {
	if off >= len(src) {
		return false
	}
	c := src[off]
	if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
		return true
	}
	r, _ := utf8.DecodeRune(src[off:])
	return r == '\u00b5' || r == '\u03bc'
}

func isSuffixContinue(src []byte, off int) bool {
	if off >= len(src) {
		return false
	}
	c := src[off]
	if isIdentContinue(c) {
		return true
	}
	r, _ := utf8.DecodeRune(src[off:])
	return r == '\u00b5' || r == '\u03bc'
}

func (l *lexer) scanNumeric() Token {
	start := l.pos()
	startOff := l.offset

	neg := false
	if l.peek() == '-' {
		neg = true
		l.advanceByte()
	}

	intStart := l.offset
	for !l.eof() && isDigit(l.peek()) {
		l.advanceByte()
	}
	intPart := string(l.src[intStart:l.offset])
	leadingZero := len(intPart) > 1 && intPart[0] == '0'

	hasFrac := false
	trailingDot := false
	if !l.eof() && l.peek() == '.' {
		hasFrac = true
		l.advanceByte()
		fracStart := l.offset
		for !l.eof() && isDigit(l.peek()) {
			l.advanceByte()
		}
		if l.offset == fracStart {
			trailingDot = true
		}
	}

	// Step 4: exponent [eE] -> TokenNumber (no ELL duration/byte unit starts with e/E).
	if !l.eof() && (l.peek() == 'e' || l.peek() == 'E') {
		l.advanceByte()
		if !l.eof() && (l.peek() == '+' || l.peek() == '-') {
			l.advanceByte()
		}
		expStart := l.offset
		for !l.eof() && isDigit(l.peek()) {
			l.advanceByte()
		}
		badExp := l.offset == expStart
		extraSuffix := false
		for !l.eof() && isSuffixContinue(l.src, l.offset) {
			extraSuffix = true
			l.advanceRune()
		}
		raw := string(l.src[startOff:l.offset])
		span := l.spanFrom(start)
		if leadingZero || trailingDot || badExp || extraSuffix {
			l.sink.errorf("E1004", span, malformedNumberHint(intPart, leadingZero), "malformed numeric literal %q", raw)
			return Token{Kind: TokenInvalid, Raw: raw, Span: span}
		}
		return Token{Kind: TokenNumber, Raw: raw, Span: span}
	}

	// Step 5: check if followed by a unit suffix.
	if !isUnitStart(l.src, l.offset) {
		// Check if followed by '_' (e.g., 100_000 -> malformed number).
		if !l.eof() && l.peek() == '_' {
			for !l.eof() && isSuffixContinue(l.src, l.offset) {
				l.advanceRune()
			}
			raw := string(l.src[startOff:l.offset])
			span := l.spanFrom(start)
			l.sink.errorf("E1004", span, "Remove underscores or unexpected characters from numeric literal.", "malformed numeric literal %q", raw)
			return Token{Kind: TokenInvalid, Raw: raw, Span: span}
		}
		raw := string(l.src[startOff:l.offset])
		span := l.spanFrom(start)
		if leadingZero || trailingDot {
			l.sink.errorf("E1004", span, malformedNumberHint(intPart, leadingZero), "malformed numeric literal %q", raw)
			return Token{Kind: TokenInvalid, Raw: raw, Span: span}
		}
		return Token{Kind: TokenNumber, Raw: raw, Span: span}
	}

	// Scan the first unit letters [A-Za-zµμ]+.
	unitStart := l.offset
	for !l.eof() && isUnitStart(l.src, l.offset) {
		l.advanceRune()
	}
	unit1 := string(l.src[unitStart:l.offset])

	// Check ByteSize unit (must not be followed by digits or '_').
	if _, isByteUnit := byteUnitMultiplier(ByteUnit(unit1)); isByteUnit && !isSuffixContinue(l.src, l.offset) {
		raw := string(l.src[startOff:l.offset])
		span := l.spanFrom(start)
		if neg || hasFrac || leadingZero || trailingDot {
			hint := "Byte sizes must be non-negative integers (e.g., 1536KiB)."
			if hasFrac {
				hint = "Byte sizes must be non-negative integers; use an exact smaller unit (e.g., 1536KiB)."
			}
			l.sink.errorf("E1007", span, hint, "invalid byte-size literal %q", raw)
			return Token{Kind: TokenInvalid, Raw: raw, Span: span}
		}
		if _, _, err := parseByteSizeExact(raw); err != nil {
			l.sink.errorf("E1007", span, "Use a byte size that fits in uint64.", "invalid byte-size literal %q: %v", raw, err)
			return Token{Kind: TokenInvalid, Raw: raw, Span: span}
		}
		return Token{Kind: TokenByteSize, Raw: raw, Span: span}
	}

	// Check Duration unit.
	if _, isDurUnit := lookupDurationUnit(unit1); isDurUnit {
		// Consume any immediately attached compound segments or trailing suffix chars
		// (including dots in malformed compound fractions like 1m30.5s).
		for !l.eof() && (isSuffixContinue(l.src, l.offset) || l.peek() == '.') {
			if l.peek() == '.' {
				l.advanceByte()
			} else {
				l.advanceRune()
			}
		}
		raw := string(l.src[startOff:l.offset])
		span := l.spanFrom(start)
		_, _, usedMicro, err := parseDurationExact(raw)
		if err != nil {
			l.sink.errorf(
				"E1005",
				span,
				"Use strictly descending units (e.g., 1m30s) or a single fractional unit (e.g., 1.5s).",
				"invalid duration literal %q: %v",
				raw,
				err,
			)
			return Token{Kind: TokenInvalid, Raw: raw, Span: span}
		}
		if usedMicro {
			l.sink.warningf(
				"W1002",
				span,
				"Run 'ell fmt -w' to normalize to ASCII 'us'.",
				"non-ASCII micro unit in duration literal %q",
				raw,
			)
		}
		return Token{Kind: TokenDuration, Raw: raw, Span: span}
	}

	// Unknown unit suffix: consume the full suffix [A-Za-z0-9_µμ]* as TokenInvalid.
	for !l.eof() && isSuffixContinue(l.src, l.offset) {
		l.advanceRune()
	}
	fullUnit := string(l.src[unitStart:l.offset])
	raw := string(l.src[startOff:l.offset])
	span := l.spanFrom(start)
	l.sink.errorf(
		"E1006",
		span,
		unknownUnitHint(fullUnit),
		"unknown numeric unit suffix %q in %q",
		fullUnit,
		raw,
	)
	return Token{Kind: TokenInvalid, Raw: raw, Span: span}
}

func malformedNumberHint(intPart string, leadingZero bool) string {
	if leadingZero {
		if v, err := strconv.ParseInt(intPart, 8, 64); err == nil {
			return fmt.Sprintf("Use decimal integers without leading zeros (e.g., %d instead of %s).", v, intPart)
		}
		return "Use decimal integers without leading zeros (e.g., 384 instead of 0600)."
	}
	return "Check numeric literal syntax (digits required after '.' and 'e'/'E')."
}

func unknownUnitHint(unit string) string {
	switch strings.ToLower(unit) {
	case "b":
		return fmt.Sprintf("Unknown unit '%s'; did you mean 'B'? Valid byte units are B, KB, MB, GB, TB, KiB, MiB, GiB, TiB.", unit)
	case "kb", "kib", "k":
		return fmt.Sprintf("Unknown unit '%s'; did you mean 'KiB' or 'KB'? Valid byte units are B, KB, MB, GB, TB, KiB, MiB, GiB, TiB.", unit)
	case "mb", "mib":
		return fmt.Sprintf("Unknown unit '%s'; did you mean 'MiB' or 'MB'? Valid byte units are B, KB, MB, GB, TB, KiB, MiB, GiB, TiB.", unit)
	case "gb", "gib", "g":
		return fmt.Sprintf("Unknown unit '%s'; did you mean 'GiB' or 'GB'? Valid byte units are B, KB, MB, GB, TB, KiB, MiB, GiB, TiB.", unit)
	case "tb", "tib", "t":
		return fmt.Sprintf("Unknown unit '%s'; did you mean 'TiB' or 'TB'? Valid byte units are B, KB, MB, GB, TB, KiB, MiB, GiB, TiB.", unit)
	case "d", "day", "days", "hr", "hrs", "min", "mins", "sec", "secs", "w":
		return fmt.Sprintf("Unknown unit '%s'; valid duration units are h, m, s, ms, us, ns.", unit)
	default:
		return fmt.Sprintf("Unknown unit '%s'; valid byte units are B, KB, MB, GB, TB, KiB, MiB, GiB, TiB and duration units are h, m, s, ms, us, ns.", unit)
	}
}
