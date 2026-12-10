package syntax

import (
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/envoy-little-lang/ell/internal/diag"
)

// UnmatchedCommentsSentinel is the canonical comment marker emitted in
// File.EOFTrivia by MergeComments when unmatched/orphan comments from an
// existing file are preserved losslessly.
const UnmatchedCommentsSentinel = "# ell:unmatched-comments"

// CST parser safety limits.
const (
	MaxNestingDepth = 128
	MaxDiagnostics  = 100
)

// TriviaKind classifies non-semantic source trivia attached to tokens.
type TriviaKind uint8

const (
	TriviaWhitespace TriviaKind = iota + 1
	TriviaNewline
	TriviaComment
)

// String returns the canonical name of the trivia kind.
func (k TriviaKind) String() string {
	switch k {
	case TriviaWhitespace:
		return "Whitespace"
	case TriviaNewline:
		return "Newline"
	case TriviaComment:
		return "Comment"
	default:
		return "Unknown"
	}
}

// Trivia preserves whitespace, newlines, and # line comments losslessly.
type Trivia struct {
	Kind TriviaKind
	Text string
	Span diag.Span
}

// TokenKind classifies lexical tokens in ELL.
type TokenKind uint8

const (
	TokenIdent TokenKind = iota + 1
	TokenString
	TokenRawString
	TokenNumber
	TokenDuration
	TokenByteSize
	TokenPunct
	TokenDirective
	TokenQualifiedIdent
	TokenVarRef
	TokenEOF
	TokenInvalid
)

// String returns the canonical name of the token kind.
func (k TokenKind) String() string {
	switch k {
	case TokenIdent:
		return "Ident"
	case TokenString:
		return "String"
	case TokenRawString:
		return "RawString"
	case TokenNumber:
		return "Number"
	case TokenDuration:
		return "Duration"
	case TokenByteSize:
		return "ByteSize"
	case TokenPunct:
		return "Punct"
	case TokenDirective:
		return "Directive"
	case TokenQualifiedIdent:
		return "QualifiedIdent"
	case TokenVarRef:
		return "VarRef"
	case TokenEOF:
		return "EOF"
	case TokenInvalid:
		return "Invalid"
	default:
		return "Unknown"
	}
}

// Token is a lexical token with exact source span and Roslyn-style trivia.
type Token struct {
	Kind     TokenKind // Ident, String, RawString, Number, Duration, ByteSize, Punct, EOF, Invalid
	Raw      string
	Leading  []Trivia
	Trailing []Trivia
	Span     diag.Span
}

// IsZero reports whether the token is an unpopulated zero value.
func (t Token) IsZero() bool {
	return t.Kind == 0 && t.Raw == "" && len(t.Leading) == 0 && len(t.Trailing) == 0 && t.Span.IsZero()
}

// VarName returns the identifier name of a TokenVarRef with its leading '$' stripped.
func VarName(tok Token) string {
	return strings.TrimPrefix(tok.Raw, "$")
}

// ParseQualifiedLabel decodes a TokenQualifiedIdent of the form
// `alias.Segment(.Segment)*` or `alias."quoted rest"` into (alias, rest, true).
func ParseQualifiedLabel(tok Token) (alias, rest string, ok bool) {
	if tok.Kind != TokenQualifiedIdent {
		return "", "", false
	}
	dot := strings.IndexByte(tok.Raw, '.')
	if dot <= 0 || dot >= len(tok.Raw)-1 {
		return "", "", false
	}
	alias = tok.Raw[:dot]
	rhs := tok.Raw[dot+1:]
	if strings.HasPrefix(rhs, `"`) {
		s, err := UnquoteString(Token{Kind: TokenString, Raw: rhs})
		if err != nil {
			return "", "", false
		}
		return alias, s, true
	}
	return alias, rhs, true
}

// isValidDottedIdent reports whether s is one or more dot-separated valid ELL identifiers.
func isValidDottedIdent(s string) bool {
	if s == "" {
		return false
	}
	for _, seg := range strings.Split(s, ".") {
		if !IsValidIdent(seg) {
			return false
		}
	}
	return true
}

// ByteUnit represents a case-sensitive SI or IEC byte-size unit suffix.
type ByteUnit string

const (
	UnitB   ByteUnit = "B"
	UnitKB  ByteUnit = "KB"
	UnitMB  ByteUnit = "MB"
	UnitGB  ByteUnit = "GB"
	UnitTB  ByteUnit = "TB"
	UnitKiB ByteUnit = "KiB"
	UnitMiB ByteUnit = "MiB"
	UnitGiB ByteUnit = "GiB"
	UnitTiB ByteUnit = "TiB"
)

func byteUnitMultiplier(u ByteUnit) (uint64, bool) {
	switch u {
	case UnitB:
		return 1, true
	case UnitKB:
		return 1_000, true
	case UnitMB:
		return 1_000_000, true
	case UnitGB:
		return 1_000_000_000, true
	case UnitTB:
		return 1_000_000_000_000, true
	case UnitKiB:
		return 1024, true
	case UnitMiB:
		return 1024 * 1024, true
	case UnitGiB:
		return 1024 * 1024 * 1024, true
	case UnitTiB:
		return 1024 * 1024 * 1024 * 1024, true
	default:
		return 0, false
	}
}

// IsValidIdent reports whether s is a valid bare ELL identifier matching
// [A-Za-z_][A-Za-z0-9_]*.
func IsValidIdent(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !isIdentStart(c) {
				return false
			}
		} else {
			if !isIdentContinue(c) {
				return false
			}
		}
	}
	return true
}

// DottedKeySegments splits a TokenQualifiedIdent attribute/object key (e.g.,
// `format_string.text_format_source.inline_string`) into its identifier path
// segments. Returns (nil, false) for plain TokenIdent, quoted TokenString keys,
// or qualified labels with quoted segments (`alias."Foo"`).
func DottedKeySegments(tok Token) ([]string, bool) {
	if tok.Kind != TokenQualifiedIdent || !strings.Contains(tok.Raw, ".") {
		return nil, false
	}
	if !isValidDottedIdent(tok.Raw) {
		return nil, false
	}
	return strings.Split(tok.Raw, "."), true
}

func isIdentStart(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
}

func isIdentContinue(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isHorizWS(c byte) bool {
	return c == ' ' || c == '\t'
}

func isAllHorizWS(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isHorizWS(s[i]) {
			return false
		}
	}
	return true
}

// UnquoteString decodes a TokenString ("...") or TokenRawString ("""...""")
// token into its string value.
func UnquoteString(tok Token) (string, error) {
	switch tok.Kind {
	case TokenString:
		return unquoteStandardString(tok.Raw)
	case TokenRawString:
		val, _, err := unquoteRawString(tok.Raw)
		return val, err
	default:
		return "", fmt.Errorf("syntax: cannot unquote token of kind %s", tok.Kind)
	}
}

func unquoteStandardString(raw string) (string, error) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", errors.New("unterminated string literal")
	}
	inner := raw[1 : len(raw)-1]
	// Fast path: no escapes, no control chars, valid UTF-8.
	hasSpecial := false
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if c == '\\' || c == '"' || c < 0x20 || c >= 0x80 {
			hasSpecial = true
			break
		}
	}
	if !hasSpecial {
		return inner, nil
	}

	var b strings.Builder
	b.Grow(len(inner))
	for i := 0; i < len(inner); {
		c := inner[i]
		if c == '\\' {
			i++
			if i >= len(inner) {
				return "", errors.New("unterminated escape sequence")
			}
			esc := inner[i]
			i++
			switch esc {
			case '\\':
				b.WriteByte('\\')
			case '"':
				b.WriteByte('"')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'u':
				if i+4 > len(inner) {
					return "", errors.New("incomplete \\u escape sequence")
				}
				v, err := parseHexUint(inner[i : i+4])
				if err != nil {
					return "", fmt.Errorf("invalid \\u escape: %w", err)
				}
				i += 4
				r := rune(v)
				if r >= 0xD800 && r <= 0xDBFF {
					// Expect low surrogate pair \uDC00..\uDFFF.
					if i+6 <= len(inner) && inner[i] == '\\' && inner[i+1] == 'u' {
						v2, err2 := parseHexUint(inner[i+2 : i+6])
						if err2 == nil && v2 >= 0xDC00 && v2 <= 0xDFFF {
							i += 6
							b.WriteRune(utf16.DecodeRune(r, rune(v2)))
							continue
						}
					}
					return "", errors.New("lone UTF-16 high surrogate in string literal")
				}
				if r >= 0xDC00 && r <= 0xDFFF {
					return "", errors.New("lone UTF-16 low surrogate in string literal")
				}
				b.WriteRune(r)
			case 'U':
				if i+8 > len(inner) {
					return "", errors.New("incomplete \\U escape sequence")
				}
				v, err := parseHexUint(inner[i : i+8])
				if err != nil {
					return "", fmt.Errorf("invalid \\U escape: %w", err)
				}
				i += 8
				if v > 0x10FFFF || (v >= 0xD800 && v <= 0xDFFF) {
					return "", fmt.Errorf("invalid Unicode scalar value \\U%08X", v)
				}
				b.WriteRune(rune(v))
			default:
				return "", fmt.Errorf("invalid escape sequence \\%c", esc)
			}
			continue
		}
		if c < 0x20 {
			return "", fmt.Errorf("unescaped control character 0x%02X in string literal", c)
		}
		if c == '"' {
			return "", errors.New("unescaped quote in string literal")
		}
		if c < 0x80 {
			b.WriteByte(c)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(inner[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
		} else {
			b.WriteRune(r)
		}
		i += size
	}
	return b.String(), nil
}

func parseHexUint(s string) (uint32, error) {
	var v uint32
	for i := 0; i < len(s); i++ {
		c := s[i]
		var d uint32
		switch {
		case c >= '0' && c <= '9':
			d = uint32(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint32(c-'A') + 10
		default:
			return 0, fmt.Errorf("invalid hex digit %q", c)
		}
		v = (v << 4) | d
	}
	return v, nil
}

// rawStringErrorDetail identifies the byte offset within raw where a raw string
// syntax or dedent error occurred.
type rawStringErrorDetail struct {
	startOff int
	endOff   int
	msg      string
	hint     string
}

func unquoteRawString(raw string) (string, *rawStringErrorDetail, error) {
	if len(raw) < 6 || !strings.HasPrefix(raw, `"""`) || !strings.HasSuffix(raw, `"""`) {
		det := &rawStringErrorDetail{
			startOff: 0,
			endOff:   len(raw),
			msg:      "unterminated raw multiline string literal",
			hint:     `Close multiline raw string with '"""' on its own indented line.`,
		}
		return "", det, errors.New(det.msg)
	}

	// Opening line: """ [ \t]* (\r?\n)
	i := 3
	for i < len(raw)-3 && isHorizWS(raw[i]) {
		i++
	}
	var bodyStart int
	if i < len(raw)-3 && raw[i] == '\n' {
		bodyStart = i + 1
	} else if i+1 < len(raw)-3 && raw[i] == '\r' && raw[i+1] == '\n' {
		bodyStart = i + 2
	} else {
		det := &rawStringErrorDetail{
			startOff: 0,
			endOff:   len(raw),
			msg:      `raw multiline string opening '"""' must be followed immediately by a newline`,
			hint:     `Place a newline right after opening '"""' and start content on the next line.`,
		}
		return "", det, errors.New(det.msg)
	}

	closeDelimStart := len(raw) - 3
	// Find the start of the closing line (character after the last '\n' before closeDelimStart).
	lastNL := strings.LastIndexByte(raw[bodyStart:closeDelimStart], '\n')
	var closeLineStart int
	var bodyEnd int // exclusive end of body (excluding the newline immediately before closing line)
	var hasBody bool
	if lastNL == -1 {
		// Closing """ is on the line immediately after opening newline: empty body.
		closeLineStart = bodyStart
		bodyEnd = bodyStart
		hasBody = false
	} else {
		nlPos := bodyStart + lastNL
		closeLineStart = nlPos + 1
		bodyEnd = nlPos
		if bodyEnd > bodyStart && raw[bodyEnd-1] == '\r' {
			bodyEnd--
		}
		hasBody = true
	}

	// Validate closing line prefix contains only horizontal whitespace.
	prefix := raw[closeLineStart:closeDelimStart]
	if !isAllHorizWS(prefix) {
		det := &rawStringErrorDetail{
			startOff: closeLineStart,
			endOff:   len(raw),
			msg:      `closing '"""' must be preceded only by horizontal whitespace on its line`,
			hint:     `Put closing '"""' on its own line with only leading spaces or tabs.`,
		}
		return "", det, errors.New(det.msg)
	}

	if !hasBody {
		return "", nil, nil
	}

	// Split body lines preserving exact byte offsets for precise diagnostics.
	body := raw[bodyStart:bodyEnd]
	var out strings.Builder
	out.Grow(len(body))

	lineOff := 0
	lineIdx := 0
	for {
		nextNL := strings.IndexByte(body[lineOff:], '\n')
		var lineRaw string
		var lineRawEnd int
		if nextNL == -1 {
			lineRaw = body[lineOff:]
			lineRawEnd = len(body)
		} else {
			lineRaw = body[lineOff : lineOff+nextNL]
			lineRawEnd = lineOff + nextNL
		}
		// Normalize CRLF -> LF within body.
		line := strings.TrimSuffix(lineRaw, "\r")

		if lineIdx > 0 {
			out.WriteByte('\n')
		}

		if isAllHorizWS(line) {
			// Whitespace-only line becomes empty string.
		} else if strings.HasPrefix(line, prefix) {
			out.WriteString(line[len(prefix):])
		} else {
			det := &rawStringErrorDetail{
				startOff: bodyStart + lineOff,
				endOff:   bodyStart + lineRawEnd,
				msg:      `raw multiline string line does not match closing '"""' indentation prefix`,
				hint:     `Indent all non-empty lines at least as far as the closing '"""'.`,
			}
			return "", det, errors.New(det.msg)
		}

		if nextNL == -1 {
			break
		}
		lineOff = lineRawEnd + 1
		lineIdx++
	}

	return out.String(), nil, nil
}

// quoteString returns a canonical double-quoted ELL string literal with minimal escaping.
func quoteString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
			i++
		case '"':
			b.WriteString(`\"`)
			i++
		case '\n':
			b.WriteString(`\n`)
			i++
		case '\r':
			b.WriteString(`\r`)
			i++
		case '\t':
			b.WriteString(`\t`)
			i++
		case '\b':
			b.WriteString(`\b`)
			i++
		case '\f':
			b.WriteString(`\f`)
			i++
		default:
			if c < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, c)
				i++
			} else if c < 0x80 {
				b.WriteByte(c)
				i++
			} else {
				r, size := utf8.DecodeRuneInString(s[i:])
				b.WriteRune(r)
				i += size
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// canBeRawString reports whether s can be losslessly represented as a """...""" raw string.
func canBeRawString(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	if strings.Contains(s, `"""`) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\r' || (c < 0x20 && c != '\n' && c != '\t') {
			return false
		}
	}
	// A non-empty line consisting solely of horizontal whitespace cannot survive
	// raw-string dedent losslessly because whitespace-only lines collapse to "".
	lines := strings.Split(s, "\n")
	for _, line := range lines {
		if len(line) > 0 && isAllHorizWS(line) {
			return false
		}
	}
	return true
}

// formatRawStringLiteral renders val as a canonical """...""" raw string
// indented with indentPrefix on every non-empty line and the closing """.
func formatRawStringLiteral(val string, indentPrefix string) string {
	var b strings.Builder
	b.Grow(len(val) + len(indentPrefix)*4 + 16)
	b.WriteString("\"\"\"\n")
	if val != "" {
		lines := strings.Split(val, "\n")
		for _, line := range lines {
			if line != "" {
				b.WriteString(indentPrefix)
				b.WriteString(line)
			}
			b.WriteByte('\n')
		}
	}
	b.WriteString(indentPrefix)
	b.WriteString("\"\"\"")
	return b.String()
}

// maxDurationSeconds is the google.protobuf.Duration range bound (±10,000 years).
const maxDurationSeconds int64 = 315576000000

type durationUnitInfo struct {
	rank        int    // h=6, m=5, s=4, ms=3, us=2, ns=1
	coeff       uint64 // nanos = coeff * 10^pow10
	pow10       int
	isMicroUTF8 bool
}

func lookupDurationUnit(u string) (durationUnitInfo, bool) {
	switch u {
	case "h":
		return durationUnitInfo{rank: 6, coeff: 36, pow10: 11}, true
	case "m":
		return durationUnitInfo{rank: 5, coeff: 6, pow10: 10}, true
	case "s":
		return durationUnitInfo{rank: 4, coeff: 1, pow10: 9}, true
	case "ms":
		return durationUnitInfo{rank: 3, coeff: 1, pow10: 6}, true
	case "us":
		return durationUnitInfo{rank: 2, coeff: 1, pow10: 3}, true
	case "\u00b5s", "\u03bcs": // µs (U+00B5) or μs (U+03BC)
		return durationUnitInfo{rank: 2, coeff: 1, pow10: 3, isMicroUTF8: true}, true
	case "ns":
		return durationUnitInfo{rank: 1, coeff: 1, pow10: 0}, true
	default:
		return durationUnitInfo{}, false
	}
}

func pow10u64(n int) uint64 {
	v := uint64(1)
	for i := 0; i < n; i++ {
		v *= 10
	}
	return v
}

// parseDurationExact parses a duration literal without float64 precision loss.
// Returns (seconds, nanos, usedMicroUnicode, err).
func parseDurationExact(raw string) (int64, int32, bool, error) {
	if raw == "" {
		return 0, 0, false, errors.New("empty duration literal")
	}
	i := 0
	neg := false
	if raw[i] == '-' {
		neg = true
		i++
	}
	if i >= len(raw) || !isDigit(raw[i]) {
		return 0, 0, false, errors.New("expected digit in duration literal")
	}

	var totalSecs uint64
	var totalNanos uint64
	prevRank := 100
	segments := 0
	usedMicro := false

	for i < len(raw) {
		if !isDigit(raw[i]) {
			return 0, 0, usedMicro, fmt.Errorf("unexpected %q in duration literal", raw[i:])
		}
		intStart := i
		for i < len(raw) && isDigit(raw[i]) {
			i++
		}
		intStr := raw[intStart:i]
		if len(intStr) > 1 && intStr[0] == '0' {
			return 0, 0, usedMicro, errors.New("leading zeros are not allowed in duration literals")
		}

		hasFrac := false
		fracStr := ""
		if i < len(raw) && raw[i] == '.' {
			hasFrac = true
			i++
			fracStart := i
			for i < len(raw) && isDigit(raw[i]) {
				i++
			}
			fracStr = raw[fracStart:i]
			if len(fracStr) == 0 {
				return 0, 0, usedMicro, errors.New("expected digits after '.' in duration literal")
			}
		}

		unitStart := i
		for i < len(raw) {
			c := raw[i]
			if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
				i++
				continue
			}
			r, size := utf8.DecodeRuneInString(raw[i:])
			if r == '\u00b5' || r == '\u03bc' {
				i += size
				continue
			}
			break
		}
		unitStr := raw[unitStart:i]
		if unitStr == "" {
			return 0, 0, usedMicro, errors.New("missing unit suffix in duration literal")
		}
		uinfo, ok := lookupDurationUnit(unitStr)
		if !ok {
			return 0, 0, usedMicro, fmt.Errorf("invalid duration unit %q", unitStr)
		}
		if uinfo.isMicroUTF8 {
			usedMicro = true
		}

		if hasFrac {
			if segments > 0 || i < len(raw) {
				return 0, 0, usedMicro, errors.New("fractional duration cannot be combined into a compound duration")
			}
		}
		if uinfo.rank >= prevRank {
			return 0, 0, usedMicro, fmt.Errorf("duration units must be strictly descending (unexpected %q)", unitStr)
		}
		prevRank = uinfo.rank
		segments++

		// Parse integer part safely.
		intVal, err := strconv.ParseUint(intStr, 10, 64)
		if err != nil {
			return 0, 0, usedMicro, errors.New("duration overflows google.protobuf.Duration range")
		}

		// Add integer part contribution in (secs, nanos).
		var addSecs, addNanos uint64
		switch uinfo.rank {
		case 6: // h
			hi, lo := bits.Mul64(intVal, 3600)
			if hi != 0 || lo > uint64(maxDurationSeconds) {
				return 0, 0, usedMicro, errors.New("duration overflows google.protobuf.Duration range")
			}
			addSecs = lo
		case 5: // m
			hi, lo := bits.Mul64(intVal, 60)
			if hi != 0 || lo > uint64(maxDurationSeconds) {
				return 0, 0, usedMicro, errors.New("duration overflows google.protobuf.Duration range")
			}
			addSecs = lo
		case 4: // s
			if intVal > uint64(maxDurationSeconds) {
				return 0, 0, usedMicro, errors.New("duration overflows google.protobuf.Duration range")
			}
			addSecs = intVal
		case 3: // ms
			addSecs = intVal / 1_000
			addNanos = (intVal % 1_000) * 1_000_000
		case 2: // us
			addSecs = intVal / 1_000_000
			addNanos = (intVal % 1_000_000) * 1_000
		case 1: // ns
			addSecs = intVal / 1_000_000_000
			addNanos = intVal % 1_000_000_000
		}

		if addSecs > uint64(maxDurationSeconds) || totalSecs > uint64(maxDurationSeconds)-addSecs {
			return 0, 0, usedMicro, errors.New("duration overflows google.protobuf.Duration range")
		}
		totalSecs += addSecs
		totalNanos += addNanos
		if totalNanos >= 1_000_000_000 {
			carry := totalNanos / 1_000_000_000
			totalNanos %= 1_000_000_000
			if totalSecs > uint64(maxDurationSeconds)-carry {
				return 0, 0, usedMicro, errors.New("duration overflows google.protobuf.Duration range")
			}
			totalSecs += carry
		}

		// Add fractional part contribution (exact decimal scaling, zero float64 drift).
		if hasFrac {
			trimmed := strings.TrimRight(fracStr, "0")
			if trimmed != "" {
				k := len(trimmed)
				if k > uinfo.pow10+2 {
					return 0, 0, usedMicro, errors.New("duration has sub-nanosecond precision")
				}
				fracVal, err := strconv.ParseUint(trimmed, 10, 64)
				if err != nil {
					return 0, 0, usedMicro, errors.New("duration has sub-nanosecond precision")
				}
				var fracNanos uint64
				if k <= uinfo.pow10 {
					fracNanos = fracVal * uinfo.coeff * pow10u64(uinfo.pow10-k)
				} else {
					div := pow10u64(k - uinfo.pow10)
					prod := fracVal * uinfo.coeff
					if prod%div != 0 {
						return 0, 0, usedMicro, errors.New("duration has sub-nanosecond precision")
					}
					fracNanos = prod / div
				}
				fSecs := fracNanos / 1_000_000_000
				fNanos := fracNanos % 1_000_000_000
				if totalSecs > uint64(maxDurationSeconds)-fSecs {
					return 0, 0, usedMicro, errors.New("duration overflows google.protobuf.Duration range")
				}
				totalSecs += fSecs
				totalNanos += fNanos
				if totalNanos >= 1_000_000_000 {
					carry := totalNanos / 1_000_000_000
					totalNanos %= 1_000_000_000
					if totalSecs > uint64(maxDurationSeconds)-carry {
						return 0, 0, usedMicro, errors.New("duration overflows google.protobuf.Duration range")
					}
					totalSecs += carry
				}
			}
		}
	}

	if totalSecs > uint64(maxDurationSeconds) {
		return 0, 0, usedMicro, errors.New("duration overflows google.protobuf.Duration range")
	}

	secs := int64(totalSecs)
	nanos := int32(totalNanos)
	if neg {
		secs = -secs
		nanos = -nanos
	}
	return secs, nanos, usedMicro, nil
}

// NormalizeDuration normalizes out-of-range nanos or mismatched signs into
// canonical google.protobuf.Duration (Seconds, Nanos) form.
func NormalizeDuration(seconds int64, nanos int32) (int64, int32) {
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
	return seconds, nanos
}

// ParseDuration parses an ELL duration literal into exact (Seconds, Nanos).
func ParseDuration(raw string) (int64, int32, error) {
	secs, nanos, _, err := parseDurationExact(raw)
	return secs, nanos, err
}

// FormatDuration produces the canonical ELL duration representation for
// google.protobuf.Duration (Seconds, Nanos), safe across the full int64 range.
func FormatDuration(seconds int64, nanos int32) string {
	return formatCanonicalDuration(seconds, nanos)
}

// ParseByteSize parses a byte-size literal into exact (bytes, unit).
func ParseByteSize(raw string) (uint64, ByteUnit, error) {
	return parseByteSizeExact(raw)
}

// formatCanonicalDuration produces the canonical ELL duration representation
// for google.protobuf.Duration (Seconds, Nanos).
func formatCanonicalDuration(seconds int64, nanos int32) string {
	seconds, nanos = NormalizeDuration(seconds, nanos)

	if seconds == 0 && nanos == 0 {
		return "0s"
	}

	neg := seconds < 0 || nanos < 0
	var absSec uint64
	if seconds < 0 {
		absSec = uint64(-(seconds + 1)) + 1
	} else {
		absSec = uint64(seconds)
	}
	var absNanos uint64
	if nanos < 0 {
		absNanos = uint64(-int64(nanos))
	} else {
		absNanos = uint64(nanos)
	}

	prefix := ""
	if neg {
		prefix = "-"
	}

	if absNanos == 0 {
		if absSec%3600 == 0 {
			return prefix + strconv.FormatUint(absSec/3600, 10) + "h"
		}
		if absSec%60 == 0 {
			return prefix + strconv.FormatUint(absSec/60, 10) + "m"
		}
		return prefix + strconv.FormatUint(absSec, 10) + "s"
	}

	if absSec == 0 {
		if absNanos%1_000_000 == 0 {
			return prefix + strconv.FormatUint(absNanos/1_000_000, 10) + "ms"
		}
		if absNanos%1_000 == 0 {
			return prefix + strconv.FormatUint(absNanos/1_000, 10) + "us"
		}
		return prefix + strconv.FormatUint(absNanos, 10) + "ns"
	}

	frac := strings.TrimRight(fmt.Sprintf("%09d", absNanos), "0")
	return prefix + strconv.FormatUint(absSec, 10) + "." + frac + "s"
}

// parseByteSizeExact parses a validated byte-size literal into (bytes, unit).
func parseByteSizeExact(raw string) (uint64, ByteUnit, error) {
	if raw == "" {
		return 0, "", errors.New("empty byte-size literal")
	}
	i := 0
	for i < len(raw) && isDigit(raw[i]) {
		i++
	}
	if i == 0 || i == len(raw) {
		return 0, "", fmt.Errorf("invalid byte-size literal %q", raw)
	}
	numStr := raw[:i]
	unit := ByteUnit(raw[i:])
	mult, ok := byteUnitMultiplier(unit)
	if !ok {
		return 0, "", fmt.Errorf("unknown byte-size unit %q", string(unit))
	}
	n, err := strconv.ParseUint(numStr, 10, 64)
	if err != nil {
		return 0, "", errors.New("byte-size literal overflows uint64")
	}
	hi, lo := bits.Mul64(n, mult)
	if hi != 0 {
		return 0, "", errors.New("byte-size literal overflows uint64")
	}
	return lo, unit, nil
}
