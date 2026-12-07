package syntax_test

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func hasCode(diags []diag.Diagnostic, code string) bool {
	for _, d := range diags {
		if d.Code == code {
			return true
		}
	}
	return false
}

func assertLossless(t *testing.T, src []byte, file *syntax.File) {
	t.Helper()
	want := src
	if bytes.HasPrefix(want, []byte{0xEF, 0xBB, 0xBF}) {
		want = want[3:]
	}
	got := file.ReconstructBytes()
	if !bytes.Equal(got, want) {
		t.Errorf("lossless CST byte reconstruction mismatch:\n--- want (%d bytes) ---\n%q\n--- got (%d bytes) ---\n%q", len(want), want, len(got), got)
	}
}

func TestLexerBOMAndUTF8(t *testing.T) {
	// Leading UTF-8 BOM emits W1001 and resets column to 1 at byte offset 3.
	src := append([]byte{0xEF, 0xBB, 0xBF}, []byte("envoy_api = \"v3\"\n")...)
	file, diags := syntax.Parse("bom.ell", src)
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	if !hasCode(diags, "W1001") {
		t.Fatalf("expected W1001, got %v", diags)
	}
	if len(file.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(file.Items))
	}
	attr := file.Items[0].(*syntax.Attribute)
	if attr.Key.Span.Start.Offset != 3 || attr.Key.Span.Start.Line != 1 || attr.Key.Span.Start.Column != 1 {
		t.Errorf("unexpected start pos after BOM: %+v", attr.Key.Span.Start)
	}
	assertLossless(t, src, file)

	// Invalid UTF-8 bytes emit E1001 and recover safely.
	badUTF8 := []byte("a = \"ok\"\n# bad \xff comment\nb = \"\xfe\"\n\xc3\x28\n")
	file2, diags2 := syntax.Parse("bad_utf8.ell", badUTF8)
	if !hasCode(diags2, "E1001") {
		t.Fatalf("expected E1001 for invalid UTF-8, got %v", diags2)
	}
	assertLossless(t, badUTF8, file2)

	// Multi-byte UTF-8 rune column tracking (emoji + CJK).
	unicodeSrc := []byte("msg = \"héllo 🚀 世界\"\nnext = 1\n")
	file3, diags3 := syntax.Parse("unicode.ell", unicodeSrc)
	if diag.HasErrors(diags3) {
		t.Fatalf("unexpected errors: %v", diags3)
	}
	attr0 := file3.Items[0].(*syntax.Attribute)
	lit := attr0.Value.(*syntax.LiteralExpr)
	if lit.StrVal != "héllo 🚀 世界" {
		t.Errorf("got StrVal=%q, want %q", lit.StrVal, "héllo 🚀 世界")
	}
	// Columns: `msg = ` is 6 chars -> string starts at col 7; `"héllo 🚀 世界"` has 12 runes -> ends at col 19.
	if lit.Span.Start.Column != 7 || lit.Span.End.Column != 19 {
		t.Errorf("unexpected UTF-8 rune columns: start=%d end=%d (want 7..19)", lit.Span.Start.Column, lit.Span.End.Column)
	}
	assertLossless(t, unicodeSrc, file3)
}

func TestLexerRoslynTriviaAttachment(t *testing.T) {
	// Matches Proposal 01 §4.1 Step 1 token & trivia stream verbatim.
	src := []byte("# Canonical ELL example.\n\nenvoy_api = \"v3\"\n\nbootstrap {\n}\n")
	file, diags := syntax.Parse("trivia.ell", src)
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertLossless(t, src, file)

	attr := file.Items[0].(*syntax.Attribute)
	if len(attr.Key.Leading) != 3 ||
		attr.Key.Leading[0].Kind != syntax.TriviaComment ||
		attr.Key.Leading[1].Kind != syntax.TriviaNewline ||
		attr.Key.Leading[2].Kind != syntax.TriviaNewline {
		t.Errorf("unexpected envoy_api.Leading: %+v", attr.Key.Leading)
	}
	if len(attr.Key.Trailing) != 1 || attr.Key.Trailing[0].Kind != syntax.TriviaWhitespace {
		t.Errorf("unexpected envoy_api.Trailing: %+v", attr.Key.Trailing)
	}
	val := attr.Value.(*syntax.LiteralExpr)
	if len(val.Token.Trailing) != 1 || val.Token.Trailing[0].Kind != syntax.TriviaNewline {
		t.Errorf("unexpected value.Trailing: %+v", val.Token.Trailing)
	}
	blk := file.Items[1].(*syntax.Block)
	if len(blk.Type.Leading) != 1 || blk.Type.Leading[0].Kind != syntax.TriviaNewline {
		t.Errorf("unexpected bootstrap.Leading: %+v", blk.Type.Leading)
	}
}

func TestLexerStringsAndEscapes(t *testing.T) {
	valid := []struct {
		raw  string
		want string
	}{
		{`""`, ""},
		{`"hello"`, "hello"},
		{`"a\\b\"c\nd\re\tf\bg\fh"`, "a\\b\"c\nd\re\tf\bg\fh"},
		{`"\u0041\u00e9"`, "Aé"},
		{`"\uD83D\uDE00"`, "😀"}, // valid UTF-16 surrogate pair
		{`"\U0001F680"`, "🚀"},
	}
	for _, tc := range valid {
		src := []byte("s = " + tc.raw + "\n")
		file, diags := syntax.Parse("str.ell", src)
		if len(diags) > 0 {
			t.Fatalf("input %s: unexpected diags: %v", tc.raw, diags)
		}
		lit := file.Items[0].(*syntax.Attribute).Value.(*syntax.LiteralExpr)
		if lit.StrVal != tc.want {
			t.Errorf("input %s: got %q, want %q", tc.raw, lit.StrVal, tc.want)
		}
		unq, err := syntax.UnquoteString(lit.Token)
		if err != nil || unq != tc.want {
			t.Errorf("UnquoteString(%s): got (%q, %v), want (%q, nil)", tc.raw, unq, err, tc.want)
		}
		assertLossless(t, src, file)
	}

	invalid := []string{
		`s = "unterminated`,
		"s = \"line1\nline2\"\n",
		"s = \"bad\x01ctrl\"\n",
		`s = "bad\qescape"`,
		`s = "\u123"`,
		`s = "\uD800"`,         // lone high surrogate
		`s = "\uD800\u0041"`,   // high surrogate not paired with low
		`s = "\uDC00"`,         // lone low surrogate
		`s = "\U00110000"`,     // > U+10FFFF
		`s = "\U0000D800"`,     // surrogate in \U
		`s = "\U1234"`,         // too short
	}
	for _, in := range invalid {
		file, diags := syntax.Parse("badstr.ell", []byte(in))
		if !hasCode(diags, "E1002") {
			t.Errorf("input %q: expected E1002, got %v", in, diags)
		}
		assertLossless(t, []byte(in), file)
	}
}

func TestLexerRawMultilineStrings(t *testing.T) {
	valid := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "lua_dedent",
			src: "inline_code = \"\"\"\n" +
				"  function envoy_on_request(handle)\n" +
				"    handle:headers():add(\"x-ell\", \"1\")\n" +
				"  end\n" +
				"  \"\"\"\n",
			want: "function envoy_on_request(handle)\n  handle:headers():add(\"x-ell\", \"1\")\nend",
		},
		{
			name: "empty_raw",
			src:  "s = \"\"\"\n  \"\"\"\n",
			want: "",
		},
		{
			name: "blank_and_ws_lines_and_backslashes",
			src: "s = \"\"\"\r\n" +
				"    line1 \\n \\t\r\n" +
				"  \r\n" +
				"\r\n" +
				"      indented\r\n" +
				"    \"\"\"\r\n",
			want: "line1 \\n \\t\n\n\n  indented",
		},
		{
			name: "trailing_newline_preserved",
			src: "s = \"\"\"\n" +
				"  hello\n" +
				"\n" +
				"  \"\"\"\n",
			want: "hello\n",
		},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := syntax.Parse("raw.ell", []byte(tc.src))
			if len(diags) > 0 {
				t.Fatalf("unexpected diags: %v", diags)
			}
			lit := file.Items[0].(*syntax.Attribute).Value.(*syntax.LiteralExpr)
			if lit.Token.Kind != syntax.TokenRawString {
				t.Fatalf("expected TokenRawString, got %s", lit.Token.Kind)
			}
			if lit.StrVal != tc.want {
				t.Errorf("got %q, want %q", lit.StrVal, tc.want)
			}
			assertLossless(t, []byte(tc.src), file)
		})
	}

	invalid := []struct {
		name string
		src  string
	}{
		{"content_on_open_line", "s = \"\"\"hello\n\"\"\"\n"},
		{"content_before_close", "s = \"\"\"\n  hello\"\"\"\n"},
		{"under_indented", "s = \"\"\"\n  ok\n bad\n  \"\"\"\n"},
		{"tab_space_mismatch", "s = \"\"\"\n\thello\n  \"\"\"\n"},
		{"unterminated", "s = \"\"\"\n  hello\n"},
		{"six_quotes_same_line", "s = \"\"\"\"\"\"\n"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := syntax.Parse("badraw.ell", []byte(tc.src))
			if !hasCode(diags, "E1003") {
				t.Errorf("expected E1003, got %v", diags)
			}
			assertLossless(t, []byte(tc.src), file)
		})
	}
}

func TestLexerNumbers(t *testing.T) {
	src := []byte(`
z = 0
neg_z = -0
pos = 42
neg = -9223372036854775808
max_i64 = 9223372036854775807
max_u64 = 18446744073709551615
fl1 = 0.5
fl2 = -0.5
fl3 = 1e-6
fl4 = 2.5E+3
`)
	file, diags := syntax.Parse("nums.ell", src)
	if len(diags) > 0 {
		t.Fatalf("unexpected diags: %v", diags)
	}
	assertLossless(t, src, file)

	getLit := func(i int) *syntax.LiteralExpr {
		return file.Items[i].(*syntax.Attribute).Value.(*syntax.LiteralExpr)
	}
	if v, err := getLit(3).Int64Value(); err != nil || v != math.MinInt64 {
		t.Errorf("min int64: got (%d, %v)", v, err)
	}
	if v, err := getLit(4).Int64Value(); err != nil || v != math.MaxInt64 {
		t.Errorf("max int64: got (%d, %v)", v, err)
	}
	if v, err := getLit(5).Uint64Value(); err != nil || v != math.MaxUint64 {
		t.Errorf("max uint64: got (%d, %v)", v, err)
	}
	if getLit(6).Kind != syntax.LiteralFloat || getLit(6).FloatVal != 0.5 {
		t.Errorf("fl1: got %+v", getLit(6))
	}
	if getLit(8).Kind != syntax.LiteralFloat || getLit(8).FloatVal != 1e-6 {
		t.Errorf("fl3: got %+v", getLit(8))
	}

	// Malformed numbers -> E1004.
	bad := []string{
		"a = 0600\n",
		"a = -0600\n",
		"a = 1.\n",
		"a = 1e\n",
		"a = 1e+\n",
		"a = 1e9999\n",
		"a = 100_000\n",
		"a = 1e5s\n",
	}
	for _, in := range bad {
		f, ds := syntax.Parse("badnum.ell", []byte(in))
		if !hasCode(ds, "E1004") {
			t.Errorf("input %q: expected E1004, got %v", in, ds)
		}
		assertLossless(t, []byte(in), f)
	}
}

func TestLexerDurations(t *testing.T) {
	valid := []struct {
		lit       string
		wantSec   int64
		wantNanos int32
		wantW1002 bool
	}{
		{"0s", 0, 0, false},
		{"-0s", 0, 0, false},
		{"2s", 2, 0, false},
		{"-5s", -5, 0, false},
		{"500ms", 0, 500_000_000, false},
		{"250us", 0, 250_000, false},
		{"250\u00b5s", 0, 250_000, true}, // U+00B5 micro sign
		{"250\u03bcs", 0, 250_000, true}, // U+03BC Greek mu
		{"100ns", 0, 100, false},
		{"1m30s", 90, 0, false},
		{"-1h15m500ms", -4500, -500_000_000, false},
		{"1h30m15s500ms250us100ns", 5415, 500_250_100, false},
		{"1.5s", 1, 500_000_000, false},
		{"-1.5s", -1, -500_000_000, false},
		{"-0.25ms", 0, -250_000, false},
		{"0.5m", 30, 0, false},
		{"1.5h", 5400, 0, false},
		{"0.00000000005m", 0, 3, false}, // 5e-11 * 60s = 3ns exact!
		{"87660000h", 315576000000, 0, false},
		{"-87660000h", -315576000000, 0, false},
		{"315576000000s999999999ns", 315576000000, 999_999_999, false},
	}
	for _, tc := range valid {
		src := []byte("d = " + tc.lit + "\n")
		file, diags := syntax.Parse("dur.ell", src)
		if diag.HasErrors(diags) {
			t.Fatalf("lit %q: unexpected errors: %v", tc.lit, diags)
		}
		if tc.wantW1002 != hasCode(diags, "W1002") {
			t.Errorf("lit %q: W1002=%v, want %v (diags=%v)", tc.lit, hasCode(diags, "W1002"), tc.wantW1002, diags)
		}
		dur := file.Items[0].(*syntax.Attribute).Value.(*syntax.DurationExpr)
		if dur.Seconds != tc.wantSec || dur.Nanos != tc.wantNanos {
			t.Errorf("lit %q: got (%d, %d), want (%d, %d)", tc.lit, dur.Seconds, dur.Nanos, tc.wantSec, tc.wantNanos)
		}
		assertLossless(t, src, file)
	}

	invalid := []string{
		"d = 1s2s\n",             // duplicate unit
		"d = 30s1m\n",            // ascending units
		"d = 1.5m30s\n",          // fractional compound
		"d = 1m30.5s\n",          // fractional compound
		"d = 0.5ns\n",            // sub-nanosecond
		"d = 0.0000000005s\n",    // sub-nanosecond
		"d = 87660001h\n",        // overflow > 315576000000s
		"d = -87660001h\n",       // negative overflow
		"d = 315576000001s\n",    // overflow by 1s
		"d = 1m30\n",             // missing trailing unit
		"d = 05s\n",              // leading zero
		"d = 1.s\n",              // trailing dot
	}
	for _, in := range invalid {
		f, ds := syntax.Parse("baddur.ell", []byte(in))
		if !hasCode(ds, "E1005") {
			t.Errorf("input %q: expected E1005, got %v", in, ds)
		}
		assertLossless(t, []byte(in), f)
	}
}

func TestLexerByteSizesAndUnknownUnits(t *testing.T) {
	valid := []struct {
		lit  string
		want uint64
		unit syntax.ByteUnit
	}{
		{"0B", 0, syntax.UnitB},
		{"512B", 512, syntax.UnitB},
		{"10KB", 10_000, syntax.UnitKB},
		{"10MB", 10_000_000, syntax.UnitMB},
		{"2GB", 2_000_000_000, syntax.UnitGB},
		{"3TB", 3_000_000_000_000, syntax.UnitTB},
		{"64KiB", 65536, syntax.UnitKiB},
		{"1MiB", 1048576, syntax.UnitMiB},
		{"2GiB", 2 * 1024 * 1024 * 1024, syntax.UnitGiB},
		{"1TiB", 1024 * 1024 * 1024 * 1024, syntax.UnitTiB},
	}
	for _, tc := range valid {
		src := []byte("sz = " + tc.lit + "\n")
		file, diags := syntax.Parse("sz.ell", src)
		if len(diags) > 0 {
			t.Fatalf("lit %q: unexpected diags: %v", tc.lit, diags)
		}
		bs := file.Items[0].(*syntax.Attribute).Value.(*syntax.ByteSizeExpr)
		if bs.Bytes != tc.want || bs.Unit != tc.unit {
			t.Errorf("lit %q: got (%d, %q), want (%d, %q)", tc.lit, bs.Bytes, bs.Unit, tc.want, tc.unit)
		}
		assertLossless(t, src, file)
	}

	// E1007: invalid byte sizes (negative, fractional, overflow).
	badBS := []string{
		"sz = -64KiB\n",
		"sz = 1.5MiB\n",
		"sz = 99999999999999999999B\n",
		"sz = 20000000TiB\n",
	}
	for _, in := range badBS {
		f, ds := syntax.Parse("badbs.ell", []byte(in))
		if !hasCode(ds, "E1007") {
			t.Errorf("input %q: expected E1007, got %v", in, ds)
		}
		assertLossless(t, []byte(in), f)
	}

	// E1006: unknown units.
	badUnits := []struct {
		in       string
		wantHint string
	}{
		{"x = 10kb\n", "KiB"},
		{"x = 5d\n", "duration"},
		{"x = 100px\n", "px"},
		{"x = 10MBx\n", "MBx"},
	}
	for _, tc := range badUnits {
		f, ds := syntax.Parse("badunit.ell", []byte(tc.in))
		if !hasCode(ds, "E1006") {
			t.Errorf("input %q: expected E1006, got %v", tc.in, ds)
			continue
		}
		if !strings.Contains(ds[0].Hint, tc.wantHint) {
			t.Errorf("input %q: expected hint containing %q, got %q", tc.in, tc.wantHint, ds[0].Hint)
		}
		assertLossless(t, []byte(tc.in), f)
	}
}

func TestLexerCommentsAndControlChars(t *testing.T) {
	// E1008: unsupported //, /* */, ;, standalone -.
	for _, in := range []string{
		"// C++ comment\nbootstrap {}\n",
		"/* block\ncomment */\nbootstrap {}\n",
		"a = 1;\n",
		"a = -foo\n",
	} {
		f, ds := syntax.Parse("e1008.ell", []byte(in))
		if !hasCode(ds, "E1008") {
			t.Errorf("input %q: expected E1008, got %v", in, ds)
		}
		assertLossless(t, []byte(in), f)
	}

	// E1009: ASCII control characters outside strings/comments.
	for _, in := range []string{
		"a = 1\x00\n",
		"a = 1\x07\n",
		"a = 1\rb = 2\n",
	} {
		f, ds := syntax.Parse("e1009.ell", []byte(in))
		if !hasCode(ds, "E1009") {
			t.Errorf("input %q: expected E1009, got %v", in, ds)
		}
		assertLossless(t, []byte(in), f)
	}
}
