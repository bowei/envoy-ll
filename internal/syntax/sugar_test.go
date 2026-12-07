package syntax_test

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/envoy-little-lang/ell/internal/syntax"
)

func TestSyntaxSugarSingleLineDottedKeysAndFoldedHeaders(t *testing.T) {
	src := []byte(`envoy_api = "v3"

%type_alias {
  internal_listener = "envoy.extensions.bootstrap.internal_listener.v3"
  protobuf          = "google.protobuf"
  set_filter_state  = "envoy.extensions.filters.http.set_filter_state.v3"
}

bootstrap {
  admin { address = "127.0.0.1:9901" }

  bootstrap_extension "envoy.bootstrap.internal_listener" typed internal_listener.InternalListener {}
}

listener "demo" {
  filter_chain {
    http_connection_manager {
      http_filters {
        filter "envoy.filters.http.set_filter_state" typed set_filter_state.Config {
          metadata_options.receiving_namespaces.untyped = ["ns1", "ns2"]
          on_request_headers = [
            {
              factory_key = "envoy.string",
              format_string.text_format_source.inline_string = "%REQ(:authority)%",
              object_key  = "dev.ate.authority",
            },
          ]
        }

        filter "buf" typed buffer.Buffer { max_request_bytes = 1MiB }
      }
    }
  }

  filter_chain_matcher {
    matcher_tree = {
      exact_match_map.map = {
        cleartext.action = {
          name         = "ok",
          typed_config = typed protobuf.StringValue { value = "ok" },
        },
      },
    }
  }
}
`)

	file, diags := syntax.Parse("sugar.ell", src)
	if len(diags) > 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	assertLossless(t, src, file)

	// Verify FoldedType/FoldedLabels parsed cleanly.
	bs := file.Items[2].(*syntax.Block)
	bext := bs.Items[1].(*syntax.Block)
	if bext.Type.Raw != "bootstrap_extension" || bext.FoldedType.Raw != "typed" || len(bext.FoldedLabels) != 1 || bext.FoldedLabels[0].Raw != "internal_listener.InternalListener" {
		t.Fatalf("unexpected folded block: %+v", bext)
	}

	// Verify DottedKeySegments on attribute and object entry.
	lis := file.Items[3].(*syntax.Block)
	fc := lis.Items[0].(*syntax.Block)
	hcm := fc.Items[0].(*syntax.Block)
	hfs := hcm.Items[0].(*syntax.Block)
	sfs := hfs.Items[0].(*syntax.Block)
	dottedAttr := sfs.Items[0].(*syntax.Attribute)
	segs, ok := syntax.DottedKeySegments(dottedAttr.Key)
	if !ok || !reflect.DeepEqual(segs, []string{"metadata_options", "receiving_namespaces", "untyped"}) {
		t.Fatalf("DottedKeySegments = (%v, %v), want [metadata_options receiving_namespaces untyped]", segs, ok)
	}

	// Verify formatter idempotence and canonical match.
	out1 := syntax.Format(file)
	if !bytes.Equal(out1, src) {
		t.Errorf("Format mismatch:\n--- got ---\n%s\n--- want ---\n%s", string(out1), string(src))
	}
	parsed2, diags2 := syntax.Parse("sugar2.ell", out1)
	if len(diags2) > 0 {
		t.Fatalf("reparse failed: %v", diags2)
	}
	if out2 := syntax.Format(parsed2); !bytes.Equal(out1, out2) {
		t.Errorf("formatter not idempotent:\npass1:\n%s\npass2:\n%s", string(out1), string(out2))
	}
}

func TestSingleLineBlockRespectsWidthAndComments(t *testing.T) {
	// Block with comment stays multi-line; long 1-attr block (>80 cols) stays multi-line;
	// short 1-attr block collapses to single line; top-level directive %type_alias stays multi-line.
	in := `envoy_api = "v3"

%type_alias {
  core = "envoy.config.core.v3"
}

listener "l" {
  forward {
    cluster = "short"
  }
  forward {
    # keep multi-line due to comment
    cluster = "commented"
  }
  forward {
    cluster = "this_cluster_name_is_intentionally_very_long_so_it_exceeds_eighty_columns"
  }
}
`
	want := `envoy_api = "v3"

%type_alias {
  core = "envoy.config.core.v3"
}

listener "l" {
  forward { cluster = "short" }
  forward {
    # keep multi-line due to comment
    cluster = "commented"
  }
  forward {
    cluster = "this_cluster_name_is_intentionally_very_long_so_it_exceeds_eighty_columns"
  }
}
`
	out1, diags := syntax.FormatSource("width.ell", []byte(in))
	if len(diags) > 0 {
		t.Fatalf("FormatSource: %v", diags)
	}
	if string(out1) != want {
		t.Errorf("mismatch:\n--- got ---\n%s\n--- want ---\n%s", string(out1), want)
	}
	out2, _ := syntax.FormatSource("width2.ell", out1)
	if !bytes.Equal(out1, out2) {
		t.Errorf("not idempotent")
	}
}
