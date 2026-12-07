package syntax_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/syntax"
)

func TestConcatStringParseLosslessAndFormat(t *testing.T) {
	src := []byte(`envoy_api = "v3"

listener "demo" {
  # top comment
  format = ( # open comment
    # part 0 comment
    "[egress] " # inline 0
    "authority=%REQ(:AUTHORITY)% "
    "down_bytes=%BYTES_SENT%\n"
    # trailing comment
  )

  obj = {
    inline_string = (
      "partA"
      "partB"
    ),
  }

  list = [
    (
      "elem1-"
      "rest"
    ),
  ]

  body = inline((
    "hello "
    "world\n"
  ))
}
`)

	file, diags := syntax.Parse("concat.ell", src)
	if len(diags) > 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	assertLossless(t, src, file)

	blk := file.Items[1].(*syntax.Block)
	fmtAttr := blk.Items[0].(*syntax.Attribute)
	cs, ok := fmtAttr.Value.(*syntax.ConcatStringExpr)
	if !ok {
		t.Fatalf("expected *ConcatStringExpr, got %T", fmtAttr.Value)
	}
	wantVal := "[egress] authority=%REQ(:AUTHORITY)% down_bytes=%BYTES_SENT%\n"
	if cs.Value != wantVal {
		t.Errorf("Value = %q, want %q", cs.Value, wantVal)
	}
	if len(cs.Parts) != 3 {
		t.Errorf("len(Parts) = %d, want 3", len(cs.Parts))
	}

	// Formatter idempotence.
	f1 := syntax.Format(file)
	if !bytes.Equal(f1, src) {
		t.Errorf("Format differed from canonical input:\n--- got ---\n%s\n--- want ---\n%s", f1, src)
	}
	parsed2, diags2 := syntax.Parse("concat2.ell", f1)
	if len(diags2) > 0 {
		t.Fatalf("reparse failed: %v", diags2)
	}
	if f2 := syntax.Format(parsed2); !bytes.Equal(f1, f2) {
		t.Errorf("formatter not idempotent")
	}

	// Comment merge preserves comments inside ConcatStringExpr.
	synth := syntax.NewFile("concat.ell",
		syntax.NewAttribute("envoy_api", syntax.NewString("v3")),
		syntax.NewBlock("listener", []string{"demo"},
			syntax.NewAttribute("format", syntax.NewConcatString(
				"[egress] ",
				"authority=%REQ(:AUTHORITY)% ",
				"down_bytes=%BYTES_SENT%\n",
			)),
			syntax.WithBlankLineBefore(syntax.NewAttribute("obj", syntax.NewObject(
				syntax.NewObjectEntry("inline_string", syntax.NewConcatString("partA", "partB")),
			))),
			syntax.WithBlankLineBefore(syntax.NewAttribute("list", syntax.NewList(
				syntax.NewConcatString("elem1-", "rest"),
			))),
			syntax.WithBlankLineBefore(syntax.NewAttribute("body", syntax.NewCall("inline",
				syntax.NewConcatString("hello ", "world\n"),
			))),
		),
	)
	merged := syntax.MergeComments(file, synth)
	if got := syntax.Format(merged); !bytes.Equal(got, src) {
		t.Errorf("MergeComments did not preserve comments inside ConcatStringExpr:\n--- got ---\n%s\n--- want ---\n%s", got, src)
	}
}

func TestConcatStringSyntaxErrors(t *testing.T) {
	tests := []struct {
		name     string
		src      string
		wantCode string
	}{
		{
			name:     "empty_parens",
			src:      `x = ()`,
			wantCode: "E1015",
		},
		{
			name:     "non_string_inside",
			src:      `x = ("a" 123)`,
			wantCode: "E1015",
		},
		{
			name:     "comma_inside",
			src:      `x = ("a", "b")`,
			wantCode: "E1015",
		},
		{
			name:     "unclosed",
			src:      `x = ("a" "b"`,
			wantCode: "E1017",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			file, diags := syntax.Parse(tc.name+".ell", []byte(tc.src))
			if len(diags) == 0 {
				t.Fatalf("expected error %s, got 0 diagnostics", tc.wantCode)
			}
			found := false
			for _, d := range diags {
				if d.Code == tc.wantCode {
					found = true
				}
			}
			if !found {
				t.Errorf("expected diagnostic %s, got %v", tc.wantCode, diags)
			}
			assertLossless(t, []byte(tc.src), file)
		})
	}
}

func TestNewConcatStringBuilder(t *testing.T) {
	f := syntax.NewFile("b.ell",
		syntax.NewAttribute("s", syntax.NewConcatString("hello ", "world")),
	)
	out := string(syntax.Format(f))
	if !strings.Contains(out, "s = (\n  \"hello \"\n  \"world\"\n)\n") {
		t.Errorf("unexpected formatted builder output:\n%s", out)
	}
}
