package syntax_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func TestLetLexerAndTokenVarRef(t *testing.T) {
	if got := syntax.TokenVarRef.String(); got != "VarRef" {
		t.Fatalf("TokenVarRef.String() = %q, want %q", got, "VarRef")
	}
	tok := syntax.NewVarRefToken("foo_1")
	if tok.Kind != syntax.TokenVarRef || tok.Raw != "$foo_1" {
		t.Fatalf("NewVarRefToken(foo_1) = %+v", tok)
	}
	if got := syntax.VarName(tok); got != "foo_1" {
		t.Fatalf("VarName(%q) = %q, want %q", tok.Raw, got, "foo_1")
	}
	tok2 := syntax.NewVarRefToken("$bar")
	if tok2.Raw != "$bar" || syntax.VarName(tok2) != "bar" {
		t.Fatalf("NewVarRefToken($bar) = %+v", tok2)
	}

	// Bare '$' or '$1' must fall through to E1008 invalid char and remain lossless.
	for _, src := range []string{"a = $\n", "a = $123\n"} {
		file, diags := syntax.Parse("bad_dollar.ell", []byte(src))
		if !hasCode(diags, "E1008") {
			t.Errorf("input %q: expected E1008, got %v", src, diags)
		}
		assertLossless(t, []byte(src), file)
	}
}

func TestLetDeclsBlockBodiesExprRefsAndBodyRefs(t *testing.T) {
	src := []byte(`envoy_api = "v3"

%type_alias {
  buf = "envoy.extensions.filters.http.buffer.v3"
}

%let $empty = {}

%let $cb = {
  thresholds {
    max_connections = 1024
  }
}

%let $attrs_commas = {
  a = 1,
  longer_key = "hello",
  "x-custom" = true,
  nested.path = 30s
}

%let $list_val = [$a, $b, 42]

%let $concat_val = (
  "hello "
  "world"
)

%let $inline_val = typed buf.Buffer { max_request_bytes = 1MiB }

%let $inline_ref = typed buf.Buffer $cfg

%let $s = "payload"

%let $call_val = inline($s)

cluster "backend" {
  key = $x
  arr = [$a, $b]
  obj = { k = $x, m = typed buf.Buffer $cfg, }
  txt = inline($s)
  circuit_breakers $cb
  access_log "stdout" $al
  filter "f" typed buf.Buffer $cfg
  typed_config = typed buf.Buffer $cfg
  extra = unknown_fields $uf
}
`)

	file, diags := syntax.Parse("let.ell", src)
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected parse errors: %v", diags)
	}
	assertLossless(t, src, file)

	// Verify CST shapes.
	letEmpty := file.Items[2].(*syntax.LetDecl)
	if letEmpty.VarName() != "empty" {
		t.Fatalf("letEmpty.VarName() = %q, want empty", letEmpty.VarName())
	}
	bbEmpty, ok := letEmpty.Value.(*syntax.BlockBodyExpr)
	if !ok || len(bbEmpty.Items) != 0 {
		t.Fatalf("letEmpty.Value = %T (%+v), want empty *BlockBodyExpr", letEmpty.Value, letEmpty.Value)
	}

	letCB := file.Items[3].(*syntax.LetDecl)
	bbCB, ok := letCB.Value.(*syntax.BlockBodyExpr)
	if !ok || len(bbCB.Items) != 1 {
		t.Fatalf("letCB.Value = %T, want 1-item *BlockBodyExpr", letCB.Value)
	}
	if _, ok := bbCB.Items[0].(*syntax.Block); !ok {
		t.Fatalf("letCB item 0 = %T, want *Block", bbCB.Items[0])
	}

	letCommas := file.Items[4].(*syntax.LetDecl)
	bbCommas := letCommas.Value.(*syntax.BlockBodyExpr)
	if len(bbCommas.Items) != 4 || len(bbCommas.Commas) != 4 {
		t.Fatalf("bbCommas len(Items)=%d len(Commas)=%d, want 4/4", len(bbCommas.Items), len(bbCommas.Commas))
	}
	if bbCommas.Commas[0].Raw != "," || bbCommas.Commas[1].Raw != "," || bbCommas.Commas[2].Raw != "," || !bbCommas.Commas[3].IsZero() {
		t.Fatalf("unexpected bbCommas.Commas: %+v", bbCommas.Commas)
	}

	if _, ok := file.Items[5].(*syntax.LetDecl).Value.(*syntax.ListExpr); !ok {
		t.Fatalf("expected *ListExpr for $list_val")
	}
	if _, ok := file.Items[6].(*syntax.LetDecl).Value.(*syntax.ConcatStringExpr); !ok {
		t.Fatalf("expected *ConcatStringExpr for $concat_val")
	}
	if _, ok := file.Items[7].(*syntax.LetDecl).Value.(*syntax.InlineBlockExpr); !ok {
		t.Fatalf("expected *InlineBlockExpr for $inline_val")
	}
	ibRef := file.Items[8].(*syntax.LetDecl).Value.(*syntax.InlineBlockExpr)
	if ibRef.BodyRef.Kind != syntax.TokenVarRef || syntax.VarName(ibRef.BodyRef) != "cfg" {
		t.Fatalf("unexpected $inline_ref BodyRef: %+v", ibRef)
	}

	cluster := file.Items[11].(*syntax.Block)
	// circuit_breakers $cb
	cbBlk := cluster.Items[4].(*syntax.Block)
	if cbBlk.Type.Raw != "circuit_breakers" || cbBlk.BodyRef.Raw != "$cb" || !cbBlk.LBrace.IsZero() {
		t.Fatalf("unexpected circuit_breakers block: %+v", cbBlk)
	}
	// access_log "stdout" $al
	alBlk := cluster.Items[5].(*syntax.Block)
	if alBlk.Type.Raw != "access_log" || len(alBlk.Labels) != 1 || alBlk.BodyRef.Raw != "$al" {
		t.Fatalf("unexpected access_log block: %+v", alBlk)
	}
	// filter "f" typed buf.Buffer $cfg
	fBlk := cluster.Items[6].(*syntax.Block)
	if fBlk.Type.Raw != "filter" || fBlk.FoldedType.Raw != "typed" || len(fBlk.FoldedLabels) != 1 || fBlk.BodyRef.Raw != "$cfg" {
		t.Fatalf("unexpected folded filter block: %+v", fBlk)
	}
	// typed_config = typed buf.Buffer $cfg
	tcExpr := cluster.Items[7].(*syntax.Attribute).Value.(*syntax.InlineBlockExpr)
	if tcExpr.Type.Raw != "typed" || len(tcExpr.Labels) != 1 || tcExpr.BodyRef.Raw != "$cfg" {
		t.Fatalf("unexpected typed_config InlineBlockExpr: %+v", tcExpr)
	}
	// extra = unknown_fields $uf
	ufExpr := cluster.Items[8].(*syntax.Attribute).Value.(*syntax.InlineBlockExpr)
	if ufExpr.Type.Raw != "unknown_fields" || len(ufExpr.Labels) != 0 || ufExpr.BodyRef.Raw != "$uf" {
		t.Fatalf("unexpected unknown_fields InlineBlockExpr: %+v", ufExpr)
	}

	// Verify Walk visits LetDecl, BlockBodyExpr, VarRefExpr, and children of BlockBodyExpr.
	var letCount, bodyCount, varRefCount, nestedThresholds int
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.LetDecl:
			letCount++
		case *syntax.BlockBodyExpr:
			bodyCount++
		case *syntax.VarRefExpr:
			varRefCount++
		case *syntax.Block:
			if x.Type.Raw == "thresholds" {
				nestedThresholds++
			}
		}
		return true
	})
	if letCount != 9 {
		t.Errorf("Walk letCount = %d, want 9", letCount)
	}
	if bodyCount != 3 {
		t.Errorf("Walk bodyCount = %d, want 3", bodyCount)
	}
	// $a, $b in $list_val; $s in $call_val; $x, $a, $b, $x, $s in cluster = 8 VarRefExprs.
	if varRefCount != 8 {
		t.Errorf("Walk varRefCount = %d, want 8", varRefCount)
	}
	if nestedThresholds != 1 {
		t.Errorf("Walk nestedThresholds = %d, want 1", nestedThresholds)
	}

	// Format idempotence: F(F(e)) == F(e) and re-parses cleanly.
	out1 := syntax.Format(file)
	file2, diags2 := syntax.Parse("let2.ell", out1)
	if diag.HasErrors(diags2) {
		t.Fatalf("reparse formatted failed: %v\n%s", diags2, out1)
	}
	out2 := syntax.Format(file2)
	if !bytes.Equal(out1, out2) {
		t.Errorf("Format not idempotent:\n--- pass1 ---\n%s\n--- pass2 ---\n%s", out1, out2)
	}
}

func TestLetFormatCanonicalAlignmentAndComments(t *testing.T) {
	in := `envoy_api = "v3"
# header for cb
%let $cb = { # open comment
  # before a
  a = 1, # comment a
  longer = 2, # comment longer
  # dangling
} # end cb
%let $empty = {}
%let $inline_commas = { x = $v1, yy = $v2, }
cluster "c" {
  circuit_breakers $cb # shared cb
  filter "f" typed a.B $cfg # shared filter
  typed_config = typed a.B $cfg # inline ref
  k = $v1 # var ref
}
`
	want := `envoy_api = "v3"

# header for cb
%let $cb = { # open comment
  # before a
  a      = 1 # comment a
  longer = 2 # comment longer
  # dangling
} # end cb

%let $empty = {}

%let $inline_commas = {
  x  = $v1
  yy = $v2
}

cluster "c" {
  circuit_breakers $cb # shared cb
  filter "f" typed a.B $cfg # shared filter
  typed_config = typed a.B $cfg # inline ref
  k            = $v1            # var ref
}
`
	out1, diags := syntax.FormatSource("fmt_let.ell", []byte(in))
	if diag.HasErrors(diags) {
		t.Fatalf("FormatSource failed: %v", diags)
	}
	if string(out1) != want {
		t.Errorf("FormatSource mismatch:\n--- got ---\n%s\n--- want ---\n%s", out1, want)
	}
	out2, diags2 := syntax.FormatSource("fmt_let2.ell", out1)
	if diag.HasErrors(diags2) {
		t.Fatalf("FormatSource pass 2 failed: %v", diags2)
	}
	if !bytes.Equal(out1, out2) {
		t.Errorf("not idempotent:\n--- pass1 ---\n%s\n--- pass2 ---\n%s", out1, out2)
	}

	// Comments on both value and comma inside BlockBodyExpr remain preserved and idempotent.
	weirdComma := `%let $w = {
  a = 1 # on value
  , # on comma
}
`
	w1, wd1 := syntax.FormatSource("weird.ell", []byte(weirdComma))
	if diag.HasErrors(wd1) {
		t.Fatalf("weird FormatSource failed: %v", wd1)
	}
	if !strings.Contains(string(w1), "# on value") || !strings.Contains(string(w1), "# on comma") {
		t.Errorf("expected both comments preserved, got:\n%s", w1)
	}
	w2, wd2 := syntax.FormatSource("weird2.ell", w1)
	if diag.HasErrors(wd2) || !bytes.Equal(w1, w2) {
		t.Errorf("weird comma comment not idempotent:\npass1:\n%s\npass2:\n%s", w1, w2)
	}
}

func TestLetSyntaxErrorsAndRecovery(t *testing.T) {
	cases := []struct {
		name    string
		code    string
		src     string
		wantRec bool
	}{
		{"missing_dollar", "E1010", "%let bad = {}\nok = 1\n", true},
		{"missing_equals", "E1011", "%let $x {}\nok = 1\n", true},
		{"unclosed_block_body", "E1014", "%let $x = {\n  a = 1\n", false},
		{"unclosed_block_body_comma", "E1014", "%let $x = {\n  a = 1,\n", false},
		{"missing_rhs_expr", "E1015", "%let $x =\n", false},
		{"newline_before_body_ref", "E1013", "circuit_breakers\n$cb\nok = 1\n", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)
			file, diags := syntax.Parse(tc.name+".ell", src)
			if !hasCode(diags, tc.code) {
				t.Errorf("expected diagnostic %s, got %v", tc.code, diags)
			}
			assertLossless(t, src, file)
			if out, _ := syntax.FormatSource(tc.name+".ell", src); out != nil {
				t.Errorf("FormatSource must return nil on syntax error")
			}
			if tc.wantRec {
				foundOK := false
				for _, it := range file.Items {
					if a, ok := it.(*syntax.Attribute); ok && a.KeyName() == "ok" {
						foundOK = true
					}
				}
				if !foundOK {
					t.Errorf("expected parser to recover and parse 'ok = 1', items=%+v", file.Items)
				}
			}
		})
	}
}

func TestLetBuildersMergeCommentsAndClone(t *testing.T) {
	// Build CST via new builders.
	letDecl := syntax.NewLetDecl("cb", syntax.NewBlockBody(
		syntax.NewAttribute("max_connections", syntax.NewInt(1024)),
	))
	syntax.AttachLeadingComments(letDecl, []string{"shared circuit breakers"})
	syntax.AttachInlineComment(letDecl, "end cb")

	cbBlk := syntax.NewBlockWithBodyRef("circuit_breakers", nil, syntax.Token{}, nil, "cb")
	syntax.AttachInlineComment(cbBlk, "use shared cb")

	foldedBlk := syntax.NewBlockWithBodyRef(
		"filter",
		[]syntax.Token{syntax.NewLabelString("f")},
		syntax.Token{Kind: syntax.TokenIdent, Raw: "typed"},
		[]syntax.Token{syntax.NewLabelQualified("a", "B")},
		"cfg",
	)
	inlineRef := syntax.NewInlineBlockWithBodyRef("typed", []syntax.Token{syntax.NewLabelQualified("a", "B")}, "cfg")

	built := syntax.NewFile("built.ell",
		letDecl,
		syntax.NewBlock("cluster", []string{"c"},
			cbBlk,
			foldedBlk,
			syntax.NewAttribute("typed_config", inlineRef),
			syntax.NewAttribute("x", syntax.NewVarRef("val")),
		),
	)

	formatted := syntax.Format(built)
	parsed, diags := syntax.Parse("built.ell", formatted)
	if diag.HasErrors(diags) {
		t.Fatalf("parse built failed: %v\n%s", diags, formatted)
	}
	if !bytes.Equal(formatted, syntax.Format(parsed)) {
		t.Fatalf("built format not idempotent:\n%s", formatted)
	}

	// Test MergeComments preserves comments on LetDecl, BlockBodyExpr, Block.BodyRef, InlineBlockExpr.BodyRef.
	existingSrc := []byte(`# leading let comment
%let $cb = { # body open
  # attr comment
  max_connections = 1024, # attr inline
  # body dangling
} # let inline

cluster "c" {
  # cb ref leading
  circuit_breakers $cb # cb ref inline
  # tc leading
  typed_config = typed a.B $cfg # tc inline
}
`)
	targetSrc := []byte(`%let $cb = {
  max_connections = 2048
}

cluster "c" {
  circuit_breakers $cb
  typed_config = typed a.B $cfg
}
`)
	existingCST, d1 := syntax.Parse("existing.ell", existingSrc)
	targetCST, d2 := syntax.Parse("target.ell", targetSrc)
	if diag.HasErrors(d1) || diag.HasErrors(d2) {
		t.Fatalf("parse failed: %v / %v", d1, d2)
	}
	merged := syntax.MergeComments(existingCST, targetCST)
	mergedOut := string(syntax.Format(merged))
	for _, wantComment := range []string{
		"# leading let comment",
		"# body open",
		"# attr comment",
		"# attr inline",
		"# body dangling",
		"# let inline",
		"# cb ref leading",
		"# cb ref inline",
		"# tc leading",
		"# tc inline",
	} {
		if !strings.Contains(mergedOut, wantComment) {
			t.Errorf("MergeComments dropped %q;\nmerged:\n%s", wantComment, mergedOut)
		}
	}
	if strings.Contains(mergedOut, syntax.UnmatchedCommentsSentinel) {
		t.Errorf("unexpected unmatched comments sentinel:\n%s", mergedOut)
	}

	// Test exported CloneFile, CloneItem, CloneExpr deep-clone without aliasing.
	clonedFile := syntax.CloneFile(existingCST)
	origFmt := syntax.Format(existingCST)
	clonedLet := clonedFile.Items[0].(*syntax.LetDecl)
	clonedLet.Name.Raw = "$mutated"
	clonedBody := clonedLet.Value.(*syntax.BlockBodyExpr)
	clonedBody.Items[0].(*syntax.Attribute).Key.Raw = "mutated_key"
	clonedBody.Commas[0].Raw = "X"
	clonedCluster := clonedFile.Items[1].(*syntax.Block)
	clonedCluster.Items[0].(*syntax.Block).BodyRef.Raw = "$mut_cb"
	clonedCluster.Items[1].(*syntax.Attribute).Value.(*syntax.InlineBlockExpr).BodyRef.Raw = "$mut_cfg"

	if !bytes.Equal(syntax.Format(existingCST), origFmt) {
		t.Errorf("CloneFile mutation leaked into original CST")
	}

	clonedItem := syntax.CloneItem(existingCST.Items[0]).(*syntax.LetDecl)
	clonedItem.Directive.Raw = "%mut"
	if existingCST.Items[0].(*syntax.LetDecl).Directive.Raw != "%let" {
		t.Errorf("CloneItem mutation leaked into original")
	}

	origRef := syntax.NewVarRef("orig")
	clonedRef := syntax.CloneExpr(origRef).(*syntax.VarRefExpr)
	clonedRef.Token.Raw = "$changed"
	if origRef.Token.Raw != "$orig" {
		t.Errorf("CloneExpr mutation leaked into original VarRefExpr")
	}
}
