package syntax_test

import (
	"bytes"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func TestDirectiveAndQualifiedLabelsParseFormatReconstruct(t *testing.T) {
	src := `# Header comment
envoy_api = "v3"

%type_alias {
  sni_dfp = "envoy.extensions.filters.network.sni_dynamic_forward_proxy.v3"
  txsock_rb = "envoy.extensions.transport_sockets.raw_buffer.v3"
  acme = "type.googleapis.com/acme.v1"
}

listener "l" {
  address = "0.0.0.0:8080"
  filter_chain {
    network_filter "sni" {
      typed sni_dfp.FilterConfig {
        port_value = 443
      }
    }
    transport_socket "raw" {
      typed txsock_rb.RawBuffer {}
    }
    filter "custom" {
      any acme."AuditConfig" {
        mode = "STRICT"
      }
    }
  }
}

cluster "c" {
  type = STATIC
  connect_timeout = 1s
  protocol_option txsock_rb.RawBuffer {
    typed_config = typed sni_dfp.FilterConfig {}
  }
}
`
	file, diags := syntax.Parse("alias.ell", []byte(src))
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected parse errors: %v", diags)
	}
	if got := file.ReconstructBytes(); !bytes.Equal(got, []byte(src)) {
		t.Fatalf("lossless byte reconstruction mismatch")
	}

	// Verify directive block token kind.
	var foundDirective bool
	var foundQualified int
	for _, item := range file.Items {
		blk, ok := item.(*syntax.Block)
		if !ok {
			continue
		}
		if blk.Type.Kind == syntax.TokenDirective && blk.Type.Raw == "%type_alias" {
			foundDirective = true
		}
	}
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Block:
			for _, lbl := range x.Labels {
				if lbl.Kind == syntax.TokenQualifiedIdent {
					foundQualified++
					alias, rest, ok := syntax.ParseQualifiedLabel(lbl)
					if !ok || alias == "" || rest == "" {
						t.Errorf("ParseQualifiedLabel(%q) failed: (%q, %q, %v)", lbl.Raw, alias, rest, ok)
					}
				}
			}
		case *syntax.InlineBlockExpr:
			for _, lbl := range x.Labels {
				if lbl.Kind == syntax.TokenQualifiedIdent {
					foundQualified++
					alias, rest, ok := syntax.ParseQualifiedLabel(lbl)
					if !ok || alias == "" || rest == "" {
						t.Errorf("ParseQualifiedLabel(%q) failed: (%q, %q, %v)", lbl.Raw, alias, rest, ok)
					}
				}
			}
		}
		return true
	})

	if !foundDirective {
		t.Fatalf("expected %%type_alias directive block")
	}
	if foundQualified != 5 {
		t.Fatalf("foundQualified = %d, want 5", foundQualified)
	}

	// Verify FormatSource idempotence.
	f1, d1 := syntax.FormatSource("alias.ell", []byte(src))
	if diag.HasErrors(d1) {
		t.Fatalf("FormatSource 1 failed: %v", d1)
	}
	f2, d2 := syntax.FormatSource("alias.ell", f1)
	if diag.HasErrors(d2) {
		t.Fatalf("FormatSource 2 failed: %v", d2)
	}
	if !bytes.Equal(f1, f2) {
		t.Fatalf("FormatSource not idempotent:\n--- f1 ---\n%s\n--- f2 ---\n%s", f1, f2)
	}

	// Verify builders produce valid canonical syntax.
	built := syntax.NewFile("built.ell",
		syntax.NewDirectiveBlock("%type_alias",
			syntax.NewAttribute("rb", syntax.NewString("envoy.extensions.transport_sockets.raw_buffer.v3")),
		),
		syntax.NewBlockWithLabels("typed", []syntax.Token{syntax.NewLabelQualified("rb", "RawBuffer")}),
	)
	out := syntax.Format(built)
	parsed, pDiags := syntax.Parse("built.ell", out)
	if diag.HasErrors(pDiags) {
		t.Fatalf("parse built CST failed: %v\n%s", pDiags, out)
	}
	if !bytes.Equal(out, syntax.Format(parsed)) {
		t.Fatalf("built CST format not idempotent:\n%s", out)
	}
}
