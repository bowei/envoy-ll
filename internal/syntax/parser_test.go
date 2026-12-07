package syntax_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func loadGatewayELL(t *testing.T) []byte {
	t.Helper()
	p := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases", "gateway.ell")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read gateway.ell: %v", err)
	}
	return data
}

func TestParseGatewayELL(t *testing.T) {
	src := loadGatewayELL(t)
	file, diags := syntax.Parse("gateway.ell", src)
	if len(diags) > 0 {
		t.Fatalf("unexpected diagnostics on gateway.ell: %v", diags)
	}
	assertLossless(t, src, file)

	// Expect 5 top-level items: envoy_api, %type_alias, bootstrap, listener, cluster.
	if len(file.Items) != 5 {
		t.Fatalf("expected 5 top-level items, got %d", len(file.Items))
	}
	attr0, ok := file.Items[0].(*syntax.Attribute)
	if !ok || attr0.KeyName() != "envoy_api" {
		t.Fatalf("item 0: got %T %v", file.Items[0], file.Items[0])
	}
	if lit := attr0.Value.(*syntax.LiteralExpr); lit.Kind != syntax.LiteralString || lit.StrVal != "v3" {
		t.Errorf("envoy_api value: got %+v", lit)
	}
	typeAlias := file.Items[1].(*syntax.Block)
	if typeAlias.Type.Kind != syntax.TokenDirective || typeAlias.Type.Raw != "%type_alias" {
		t.Errorf("unexpected type_alias header: %+v", typeAlias)
	}
	listener := file.Items[3].(*syntax.Block)
	if listener.Type.Raw != "listener" || len(listener.Labels) != 1 || listener.LabelValues()[0] != "https_ingress" {
		t.Errorf("unexpected listener header: %+v", listener)
	}
	cluster := file.Items[4].(*syntax.Block)
	if cluster.Type.Raw != "cluster" || cluster.LabelValues()[0] != "backend_api" {
		t.Errorf("unexpected cluster header: %+v", cluster)
	}

	// Verify Walk visits all nodes cleanly and finds zero BadItem/BadExpr.
	var nodeCount, badCount int
	syntax.Walk(file, func(n syntax.Node) bool {
		nodeCount++
		switch n.(type) {
		case *syntax.BadItem, *syntax.BadExpr:
			badCount++
		}
		return true
	})
	if badCount != 0 {
		t.Errorf("expected 0 bad nodes, got %d", badCount)
	}
	if nodeCount < 50 {
		t.Errorf("expected >= 50 walked nodes in gateway.ell, got %d", nodeCount)
	}
}

func TestParseInlineBlockExprAndDisambiguation(t *testing.T) {
	src := []byte(`
typed_per_filter_config = {
  "envoy.filters.http.cors" = typed "envoy.extensions.filters.http.cors.v3.CorsPolicy" {
    allow_credentials = true
  },
  "acme.filters.http.audit" = any "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" {
    mode = "STRICT"
  },
  "acme.binary" = any_raw "type.googleapis.com/acme.v1.Bin" {
    value_base64 = "AQID"
  },
  "extra" = unknown_fields {
    field {
      number = 99
      wire_type = 2
      data_base64 = "abc"
    }
  },
}

anys = [
  typed "google.protobuf.Empty" {},
  typed "envoy.extensions.filters.http.buffer.v3.Buffer" {
    max_request_bytes = 1MiB
  },
]

single_any = typed "envoy.extensions.filters.http.router.v3.Router" {}

# Disambiguation: bare enum followed on the next line by a quoted attribute key.
tls {
  min_version = TLSv1_2
  "x-gateway" = "ell"
}

# Disambiguation inside newline-separated ObjectExpr.
obj = {
  a = STRICT_DNS
  "b" = 1
}
`)
	file, diags := syntax.Parse("inline_blocks.ell", src)
	if len(diags) > 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	assertLossless(t, src, file)

	// 1. ObjectExpr with InlineBlockExpr map values.
	objAttr := file.Items[0].(*syntax.Attribute)
	obj := objAttr.Value.(*syntax.ObjectExpr)
	if len(obj.Entries) != 4 {
		t.Fatalf("expected 4 map entries, got %d", len(obj.Entries))
	}
	ib0, ok := obj.Entries[0].Value.(*syntax.InlineBlockExpr)
	if !ok || ib0.Type.Raw != "typed" || len(ib0.LabelValues()) != 1 {
		t.Fatalf("entry 0: expected typed InlineBlockExpr, got %T", obj.Entries[0].Value)
	}
	ib3, ok := obj.Entries[3].Value.(*syntax.InlineBlockExpr)
	if !ok || ib3.Type.Raw != "unknown_fields" || len(ib3.Labels) != 0 {
		t.Fatalf("entry 3: expected unknown_fields InlineBlockExpr, got %T", obj.Entries[3].Value)
	}

	// 2. ListExpr with InlineBlockExpr elements.
	listAttr := file.Items[1].(*syntax.Attribute)
	list := listAttr.Value.(*syntax.ListExpr)
	if len(list.Elements) != 2 {
		t.Fatalf("expected 2 list elements, got %d", len(list.Elements))
	}
	if _, ok := list.Elements[0].(*syntax.InlineBlockExpr); !ok {
		t.Errorf("list elem 0: expected InlineBlockExpr, got %T", list.Elements[0])
	}
	if _, ok := list.Elements[1].(*syntax.InlineBlockExpr); !ok {
		t.Errorf("list elem 1: expected InlineBlockExpr, got %T", list.Elements[1])
	}

	// 3. Attribute with InlineBlockExpr value.
	singleAttr := file.Items[2].(*syntax.Attribute)
	if _, ok := singleAttr.Value.(*syntax.InlineBlockExpr); !ok {
		t.Errorf("single_any: expected InlineBlockExpr, got %T", singleAttr.Value)
	}

	// 4. Bare enum followed on next line by quoted attribute key.
	tlsBlk := file.Items[3].(*syntax.Block)
	if len(tlsBlk.Items) != 2 {
		t.Fatalf("tls block: expected 2 items, got %d", len(tlsBlk.Items))
	}
	if ident, ok := tlsBlk.Items[0].(*syntax.Attribute).Value.(*syntax.IdentExpr); !ok || ident.Token.Raw != "TLSv1_2" {
		t.Errorf("tls item 0: expected IdentExpr TLSv1_2, got %T", tlsBlk.Items[0].(*syntax.Attribute).Value)
	}
	if attr := tlsBlk.Items[1].(*syntax.Attribute); attr.KeyName() != "x-gateway" {
		t.Errorf("tls item 1: expected x-gateway, got %q", attr.KeyName())
	}

	// 5. Bare enum inside newline-separated ObjectExpr followed by quoted key.
	obj2 := file.Items[4].(*syntax.Attribute).Value.(*syntax.ObjectExpr)
	if len(obj2.Entries) != 2 {
		t.Fatalf("obj2: expected 2 entries, got %d", len(obj2.Entries))
	}
	if ident, ok := obj2.Entries[0].Value.(*syntax.IdentExpr); !ok || ident.Token.Raw != "STRICT_DNS" {
		t.Errorf("obj2 entry 0: expected STRICT_DNS IdentExpr, got %T", obj2.Entries[0].Value)
	}
	if obj2.Entries[1].KeyName() != "b" {
		t.Errorf("obj2 entry 1: expected key 'b', got %q", obj2.Entries[1].KeyName())
	}
}

func TestParseContextualKeywordsAndGrammarEdgeCases(t *testing.T) {
	// Contextual keywords (true, false, null) are valid as attribute keys, block types, and object keys.
	src := []byte(`
true = true
false = false
null = null
default {
  type = "test"
  match = { true = false, false = null, null = true }
}
listener "" {}
address { ip = "127.0.0.1" port = 8443 protocol = UDP }
code = enum(-1)
empty_call = fn()
`)
	file, diags := syntax.Parse("contextual.ell", src)
	if len(diags) > 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	assertLossless(t, src, file)

	if lit := file.Items[0].(*syntax.Attribute).Value.(*syntax.LiteralExpr); lit.Kind != syntax.LiteralBool || !lit.BoolVal {
		t.Errorf("expected true LiteralBool, got %+v", lit)
	}
	if lit := file.Items[1].(*syntax.Attribute).Value.(*syntax.LiteralExpr); lit.Kind != syntax.LiteralBool || lit.BoolVal {
		t.Errorf("expected false LiteralBool, got %+v", lit)
	}
	if lit := file.Items[2].(*syntax.Attribute).Value.(*syntax.LiteralExpr); lit.Kind != syntax.LiteralNull {
		t.Errorf("expected LiteralNull, got %+v", lit)
	}
	// Empty label "" is preserved distinctly from unlabeled block.
	emptyLbl := file.Items[4].(*syntax.Block)
	if len(emptyLbl.Labels) != 1 || emptyLbl.LabelValues()[0] != "" {
		t.Errorf("expected single empty label, got %v", emptyLbl.LabelValues())
	}
	// Inline multi-statement block.
	addrBlk := file.Items[5].(*syntax.Block)
	if len(addrBlk.Items) != 3 {
		t.Errorf("expected 3 items in inline address block, got %d", len(addrBlk.Items))
	}
}

func TestParserErrorCodesAndRecovery(t *testing.T) {
	cases := []struct {
		name     string
		code     string
		src      string
		wantRec  bool // expects a subsequent valid `ok = 1` item to recover cleanly
	}{
		{"E1010_unexpected_stmt", "E1010", "123\nok = 1\n", true},
		{"E1011_quoted_key_no_eq", "E1011", "\"foo\" {}\nok = 1\n", true},
		{"E1012_ident_no_tail", "E1012", "foo 123\nok = 1\n", true},
		{"E1013_block_missing_lbrace", "E1013", "listener \"a\" 123\nok = 1\n", true},
		{"E1013_inline_block_missing_lbrace", "E1013", "x = typed \"a\"\nok = 1\n", true},
		{"E1014_unclosed_block", "E1014", "bootstrap {\n  a = 1\n", false},
		{"E1014_unclosed_inline_block", "E1014", "x = typed \"a\" {\n  a = 1\n", false},
		{"E1015_missing_expr", "E1015", "bootstrap {\n  a = \n}\nok = 1\n", true},
		{"E1016_list_missing_comma", "E1016", "xs = [1 2]\nok = 1\n", true},
		{"E1016_list_unclosed", "E1016", "xs = [1, 2\n", false},
		{"E1017_object_bad_key", "E1017", "m = { 123 = 1 }\nok = 1\n", true},
		{"E1017_object_missing_eq", "E1017", "m = { a 1 }\nok = 1\n", true},
		{"E1017_object_missing_sep", "E1017", "m = { a = 1 b = 2 }\nok = 1\n", true},
		{"E1017_object_unclosed", "E1017", "m = { a = 1\n", false},
		{"E1018_call_missing_comma", "E1018", "c = fn(1 2)\nok = 1\n", true},
		{"E1018_call_unclosed", "E1018", "c = fn(1, 2\n", false},
		{"E1019_extra_rbrace", "E1019", "}\nok = 1\n", true},
		{"E1019_extra_rbracket", "E1019", "]\nok = 1\n", true},
		{"E1019_extra_rparen", "E1019", ")\nok = 1\n", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := syntax.Parse(tc.name+".ell", []byte(tc.src))
			if !hasCode(diags, tc.code) {
				t.Errorf("expected diagnostic %s, got %v", tc.code, diags)
			}
			assertLossless(t, []byte(tc.src), file)

			// FormatSource MUST return nil on any parse error.
			out, fDiags := syntax.FormatSource(tc.name+".ell", []byte(tc.src))
			if out != nil {
				t.Errorf("FormatSource returned non-nil bytes on error input: %q", out)
			}
			if !diag.HasErrors(fDiags) {
				t.Errorf("FormatSource returned no error diagnostics")
			}

			if tc.wantRec {
				foundOK := false
				for _, item := range file.Items {
					if attr, ok := item.(*syntax.Attribute); ok && attr.KeyName() == "ok" {
						foundOK = true
					}
				}
				if !foundOK {
					t.Errorf("expected parser to recover and parse trailing 'ok = 1', items=%d", len(file.Items))
				}
			}
		})
	}
}

func TestParserMaxNestingDepth(t *testing.T) {
	// Nested blocks exceeding MaxNestingDepth (128).
	depth := syntax.MaxNestingDepth + 10
	tests := []struct {
		name  string
		open  string
		close string
		pre   string
	}{
		{"blocks", "b {\n", "}\n", ""},
		{"lists", "[", "]", "x = "},
		{"objects", "{ a = ", " }", "x = "},
		{"calls", "f(", ")", "x = "},
		{"inline_blocks", "a = t {", "}", "x = t {\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			b.WriteString(tc.pre)
			for i := 0; i < depth; i++ {
				b.WriteString(tc.open)
			}
			if tc.name == "lists" || tc.name == "objects" || tc.name == "calls" {
				b.WriteString("1")
			}
			for i := 0; i < depth; i++ {
				b.WriteString(tc.close)
			}
			if tc.name == "inline_blocks" {
				b.WriteString("\n}\n")
			} else {
				b.WriteString("\n")
			}
			src := []byte(b.String())
			file, diags := syntax.Parse("deep.ell", src)
			if !hasCode(diags, "E1020") {
				t.Fatalf("expected E1020, got %v", diags)
			}
			assertLossless(t, src, file)
		})
	}
}

func TestParserMaxDiagnosticsCap(t *testing.T) {
	var b strings.Builder
	for i := 0; i < syntax.MaxDiagnostics+25; i++ {
		b.WriteString(";\n")
	}
	src := []byte(b.String())
	file, diags := syntax.Parse("many_errors.ell", src)
	assertLossless(t, src, file)

	errCount := 0
	i1001Count := 0
	for _, d := range diags {
		if d.Severity == diag.SeverityError {
			errCount++
		}
		if d.Code == "I1001" {
			i1001Count++
		}
	}
	if errCount != syntax.MaxDiagnostics {
		t.Errorf("expected %d error diagnostics, got %d", syntax.MaxDiagnostics, errCount)
	}
	if i1001Count != 1 {
		t.Errorf("expected exactly 1 I1001 diagnostic, got %d", i1001Count)
	}
}
