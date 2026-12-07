package compiler_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func compileYAML(t *testing.T, files ...*syntax.File) ([]byte, []diag.Diagnostic) {
	t.Helper()
	opts := defaultOpts(nil, schema.FormatBootstrapYAML)
	res, diags := compiler.Compile(context.Background(), files, opts)
	if res == nil {
		return nil, diags
	}
	return res.Output, diags
}

func TestLetExpressionByteForByteIdentical(t *testing.T) {
	withLet := `
envoy_api = "v3"

%type_alias {
  buf    = "envoy.extensions.filters.http.buffer.v3"
  router = "envoy.extensions.filters.http.router.v3"
  stream = "envoy.extensions.access_loggers.stream.v3"
}

%let $domains = ["api.example.com", "*.example.com"]

%let $stat_prefix = (
  "ingress_"
  "http"
)

%let $connect_timeout = 2s

%let $max_bytes = 1MiB

%let $buf_typed = typed buf.Buffer {
  max_request_bytes = $max_bytes
}

%let $meta_with_commas = {
  env = "prod",
  tier = "edge",
}

%let $meta_no_commas = {
  region = "us-west"
  owner  = "platform"
}

%let $resp_body = "ok"

%let $stdout_al = typed stream.StdoutAccessLog {}

listener "http_edge" {
  address = "0.0.0.0:8080"
  access_log = [
    {
      name         = "envoy.access_loggers.stdout",
      typed_config = $stdout_al,
    },
  ]
  filter_chain {
    http_connection_manager {
      stat_prefix = $stat_prefix
      route_config "rc" {
        virtual_host "vh" {
          domains = $domains
          route {
            match { prefix = "/health" }
            direct_response {
              status = 200
              body   = inline($resp_body)
            }
          }
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
            typed_per_filter_config = {
              "envoy.filters.http.buffer" = $buf_typed
            }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.router" {
          typed router.Router {}
        }
      }
    }
  }
}

cluster "backend" {
  type            = STATIC
  connect_timeout = $connect_timeout
  metadata = {
    filter_metadata = {
      "acme.commas"    = $meta_with_commas
      "acme.no_commas" = $meta_no_commas
    }
  }
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`

	inlined := `
envoy_api = "v3"

%type_alias {
  buf    = "envoy.extensions.filters.http.buffer.v3"
  router = "envoy.extensions.filters.http.router.v3"
  stream = "envoy.extensions.access_loggers.stream.v3"
}

listener "http_edge" {
  address = "0.0.0.0:8080"
  access_log = [
    {
      name         = "envoy.access_loggers.stdout",
      typed_config = typed stream.StdoutAccessLog {},
    },
  ]
  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress_http"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["api.example.com", "*.example.com"]
          route {
            match { prefix = "/health" }
            direct_response {
              status = 200
              body   = inline("ok")
            }
          }
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
            typed_per_filter_config = {
              "envoy.filters.http.buffer" = typed buf.Buffer {
                max_request_bytes = 1MiB
              }
            }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.router" {
          typed router.Router {}
        }
      }
    }
  }
}

cluster "backend" {
  type            = STATIC
  connect_timeout = 2s
  metadata = {
    filter_metadata = {
      "acme.commas" = {
        env  = "prod",
        tier = "edge",
      }
      "acme.no_commas" = {
        region = "us-west"
        owner  = "platform"
      }
    }
  }
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`

	fLet := parseELL(t, "expr_let.ell", withLet)
	origFormatted := syntax.Format(fLet)

	fInline := parseELL(t, "expr_inline.ell", inlined)

	outLet, diagsLet := compileYAML(t, fLet)
	if len(diagsLet) != 0 {
		t.Fatalf("unexpected diagnostics for withLet: %v", diagsLet)
	}
	outInline, diagsInline := compileYAML(t, fInline)
	if len(diagsInline) != 0 {
		t.Fatalf("unexpected diagnostics for inlined: %v", diagsInline)
	}

	if !bytes.Equal(outLet, outInline) {
		t.Fatalf("compiled YAML mismatch:\n--- with %%let ---\n%s\n--- inlined ---\n%s", outLet, outInline)
	}

	// Input CST must remain completely unmutated.
	if !bytes.Equal(syntax.Format(fLet), origFormatted) {
		t.Fatalf("expandFileLets mutated input *syntax.File CST")
	}
}

func TestLetBlockBodyByteForByteIdentical(t *testing.T) {
	withLet := `
envoy_api = "v3"

%type_alias {
  buf    = "envoy.extensions.filters.http.buffer.v3"
  router = "envoy.extensions.filters.http.router.v3"
}

%let $cb = {
  default {
    max_connections      = 1024
    max_pending_requests = 2048
  }
}

%let $ub = {
  source_address = {
    address    = "0.0.0.0"
    port_value = 0
  }
}

%let $al = {}

%let $buf_cfg = {
  max_request_bytes = 2MiB
}

listener "edge" {
  address = "0.0.0.0:8080"
  access_log "stdout" $al
  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress_http"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
            typed_per_filter_config = {
              "envoy.filters.http.buffer" = typed buf.Buffer $buf_cfg
            }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.buffer" typed buf.Buffer $buf_cfg
        filter "envoy.filters.http.router" {
          typed router.Router {}
        }
      }
    }
  }
}

cluster "backend" {
  type            = STATIC
  connect_timeout = 1s
  circuit_breakers $cb
  upstream_bind_config $ub
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`

	inlined := `
envoy_api = "v3"

%type_alias {
  buf    = "envoy.extensions.filters.http.buffer.v3"
  router = "envoy.extensions.filters.http.router.v3"
}

listener "edge" {
  address = "0.0.0.0:8080"
  access_log "stdout" {}
  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress_http"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
            typed_per_filter_config = {
              "envoy.filters.http.buffer" = typed buf.Buffer {
                max_request_bytes = 2MiB
              }
            }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.buffer" typed buf.Buffer {
          max_request_bytes = 2MiB
        }
        filter "envoy.filters.http.router" {
          typed router.Router {}
        }
      }
    }
  }
}

cluster "backend" {
  type            = STATIC
  connect_timeout = 1s
  circuit_breakers {
    default {
      max_connections      = 1024
      max_pending_requests = 2048
    }
  }
  upstream_bind_config {
    source_address = {
      address    = "0.0.0.0"
      port_value = 0
    }
  }
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`

	outLet, diagsLet := compileYAML(t, parseELL(t, "body_let.ell", withLet))
	if len(diagsLet) != 0 {
		t.Fatalf("unexpected diagnostics for body withLet: %v", diagsLet)
	}
	outInline, diagsInline := compileYAML(t, parseELL(t, "body_inline.ell", inlined))
	if len(diagsInline) != 0 {
		t.Fatalf("unexpected diagnostics for body inlined: %v", diagsInline)
	}
	if !bytes.Equal(outLet, outInline) {
		t.Fatalf("compiled YAML mismatch:\n--- with %%let ---\n%s\n--- inlined ---\n%s", outLet, outInline)
	}
}

func TestLetSyntheticObjectExprInBlockBodyPosition(t *testing.T) {
	// Programmatic CST where %let binds a *syntax.ObjectExpr (not *syntax.BlockBodyExpr)
	// and is referenced in Block.BodyRef and InlineBlockExpr.BodyRef positions.
	objLet := syntax.NewLetDecl("ub", syntax.NewObject(
		syntax.NewObjectEntry("source_address", syntax.NewObject(
			syntax.NewObjectEntry("address", syntax.NewString("0.0.0.0")),
			syntax.NewObjectEntry("port_value", syntax.NewInt(0)),
		)),
	))
	bufLet := syntax.NewLetDecl("buf_cfg", syntax.NewObject(
		syntax.NewObjectEntry("max_request_bytes", syntax.NewByteSize(1024*1024, syntax.UnitMiB)),
	))
	synth := syntax.NewFile("synth_obj_body.ell",
		syntax.NewAttribute("envoy_api", syntax.NewString("v3")),
		objLet,
		bufLet,
		syntax.NewBlock("cluster", []string{"backend"},
			syntax.NewAttribute("type", syntax.NewIdent("STATIC")),
			syntax.NewAttribute("connect_timeout", syntax.NewDuration(1, 0)),
			syntax.NewBlockWithBodyRef("upstream_bind_config", nil, syntax.Token{}, nil, "ub"),
			syntax.NewBlock("endpoints", nil,
				syntax.NewBlock("locality", nil,
					syntax.NewBlock("endpoint", []string{"10.0.0.1:8080"}),
				),
			),
		),
		syntax.NewBlock("listener", []string{"edge"},
			syntax.NewAttribute("address", syntax.NewString("0.0.0.0:8080")),
			syntax.NewBlock("filter_chain", nil,
				syntax.NewBlock("http_connection_manager", nil,
					syntax.NewAttribute("stat_prefix", syntax.NewString("http")),
					syntax.NewBlock("route_config", []string{"rc"},
						syntax.NewBlock("virtual_host", []string{"vh"},
							syntax.NewAttribute("domains", syntax.NewList(syntax.NewString("*"))),
							syntax.NewBlock("route", nil,
								syntax.NewBlock("match", nil, syntax.NewAttribute("prefix", syntax.NewString("/"))),
								syntax.NewBlock("forward", nil, syntax.NewAttribute("cluster", syntax.NewString("backend"))),
								syntax.NewAttribute("typed_per_filter_config", syntax.NewObject(
									syntax.NewObjectEntry("envoy.filters.http.buffer", syntax.NewInlineBlockWithBodyRef(
										"typed",
										[]syntax.Token{syntax.NewLabelString("envoy.extensions.filters.http.buffer.v3.Buffer")},
										"buf_cfg",
									)),
								)),
							),
						),
					),
					syntax.NewBlock("http_filters", nil,
						syntax.NewBlock("filter", []string{"envoy.filters.http.router"},
							syntax.NewBlock("typed", []string{"envoy.extensions.filters.http.router.v3.Router"}),
						),
					),
				),
			),
		),
	)

	out, diags := compileYAML(t, synth)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics for synthetic ObjectExpr body ref: %v", diags)
	}
	if !strings.Contains(string(out), "upstream_bind_config:") || !strings.Contains(string(out), "max_request_bytes: 1048576") {
		t.Fatalf("expected upstream_bind_config and max_request_bytes in YAML:\n%s", out)
	}
}

func TestLetComposableDAGAndTypeAlias(t *testing.T) {
	// %let declared BEFORE %type_alias; $outer composes $inner and uses alias-qualified
	// labels; $cb_alias forwards to $cb_outer which composes $cb_default.
	withLet := `
envoy_api = "v3"

%let $cb_default = {
  max_connections = 512
}

%let $cb_outer = {
  default $cb_default
}

%let $cb_alias = $cb_outer

%let $buf_bytes = 512KiB

%let $buf_cfg = {
  max_request_bytes = $buf_bytes
}

%let $http_filters_body = {
  filter "envoy.filters.http.buffer" typed buf.Buffer $buf_cfg
  filter "envoy.filters.http.router" typed router.Router {}
}

%type_alias {
  buf    = "envoy.extensions.filters.http.buffer.v3"
  router = "envoy.extensions.filters.http.router.v3"
}

listener "edge" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
          }
        }
      }
      http_filters $http_filters_body
    }
  }
}

cluster "backend" {
  type            = STATIC
  connect_timeout = 1s
  circuit_breakers $cb_alias
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`

	inlined := `
envoy_api = "v3"

%type_alias {
  buf    = "envoy.extensions.filters.http.buffer.v3"
  router = "envoy.extensions.filters.http.router.v3"
}

listener "edge" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.buffer" typed buf.Buffer {
          max_request_bytes = 512KiB
        }
        filter "envoy.filters.http.router" typed router.Router {}
      }
    }
  }
}

cluster "backend" {
  type            = STATIC
  connect_timeout = 1s
  circuit_breakers {
    default {
      max_connections = 512
    }
  }
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`

	outLet, diagsLet := compileYAML(t, parseELL(t, "dag_let.ell", withLet))
	if len(diagsLet) != 0 {
		t.Fatalf("unexpected diagnostics for DAG let: %v", diagsLet)
	}
	outInline, diagsInline := compileYAML(t, parseELL(t, "dag_inline.ell", inlined))
	if len(diagsInline) != 0 {
		t.Fatalf("unexpected diagnostics for DAG inline: %v", diagsInline)
	}
	if !bytes.Equal(outLet, outInline) {
		t.Fatalf("DAG YAML mismatch:\n--- with %%let ---\n%s\n--- inlined ---\n%s", outLet, outInline)
	}
}

func TestLetTypeAliasNotExpanded(t *testing.T) {
	t.Run("var_ref_inside_type_alias_rejected_with_E3018", func(t *testing.T) {
		f := parseELL(t, "ta_var.ell", `
envoy_api = "v3"
%let $prefix = "envoy.extensions.filters.http.router.v3"
%type_alias {
  router = $prefix
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		requireDiagCode(t, diags, compiler.CodeInvalidTypeAlias, diag.SeverityError)
		for _, d := range diags {
			if d.Code == compiler.CodeInvalidLet {
				t.Errorf("unexpected E3019 when $var is inside %%type_alias: %v", d)
			}
		}
	})

	t.Run("body_ref_on_type_alias_rejected_with_E3018", func(t *testing.T) {
		f := parseELL(t, "ta_bodyref.ell", `
envoy_api = "v3"
%let $aliases = {
  router = "envoy.extensions.filters.http.router.v3"
}
%type_alias $aliases
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		requireDiagCode(t, diags, compiler.CodeInvalidTypeAlias, diag.SeverityError)
	})
}

func TestLetMultiFileIsolation(t *testing.T) {
	t.Run("same_var_name_different_values_per_file", func(t *testing.T) {
		f1 := parseELL(t, "file1.ell", `
envoy_api = "v3"
%let $timeout = 1s
%let $cb = {
  default { max_connections = 100 }
}
cluster "c1" {
  type            = STATIC
  connect_timeout = $timeout
  circuit_breakers $cb
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`)
		f2 := parseELL(t, "file2.ell", `
%let $timeout = 5s
%let $cb = {
  default { max_connections = 999 }
}
cluster "c2" {
  type            = STATIC
  connect_timeout = $timeout
  circuit_breakers $cb
  endpoints {
    locality {
      endpoint "10.0.0.2:8080" {}
    }
  }
}
`)
		out, diags := compileYAML(t, f1, f2)
		if len(diags) != 0 {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		yamlStr := string(out)
		if !strings.Contains(yamlStr, "connect_timeout: 1s") || !strings.Contains(yamlStr, "max_connections: 100") {
			t.Errorf("file1 values missing from YAML:\n%s", yamlStr)
		}
		if !strings.Contains(yamlStr, "connect_timeout: 5s") || !strings.Contains(yamlStr, "max_connections: 999") {
			t.Errorf("file2 values missing from YAML:\n%s", yamlStr)
		}
	})

	t.Run("cross_file_reference_rejected_with_E3019", func(t *testing.T) {
		f1 := parseELL(t, "file1.ell", `
envoy_api = "v3"
%let $shared = 2s
cluster "c1" {
  type            = STATIC
  connect_timeout = $shared
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`)
		f2 := parseELL(t, "file2.ell", `
cluster "c2" {
  type            = STATIC
  connect_timeout = $shared
  endpoints {
    locality {
      endpoint "10.0.0.2:8080" {}
    }
  }
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f1, f2}, nil)
		d := requireDiagCode(t, diags, compiler.CodeInvalidLet, diag.SeverityError)
		if d.Span.File != "file2.ell" {
			t.Errorf("expected E3019 in file2.ell, got span %+v", d.Span)
		}
		if !strings.Contains(d.Message, "$shared") {
			t.Errorf("expected undefined $shared message, got %q", d.Message)
		}
	})
}

func TestLetDiagnostics(t *testing.T) {
	t.Run("duplicate_let", func(t *testing.T) {
		f := parseELL(t, "dup.ell", `
envoy_api = "v3"
%let $t = 1s
%let $t = 2s
cluster "c" {
  type            = STATIC
  connect_timeout = $t
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		d := requireDiagCode(t, diags, compiler.CodeInvalidLet, diag.SeverityError)
		if !strings.Contains(d.Message, "duplicate") || !strings.Contains(d.Message, "$t") {
			t.Errorf("unexpected duplicate message: %q", d.Message)
		}
		if !strings.Contains(d.Hint, "previous %let $t declaration") {
			t.Errorf("expected hint pointing to previous declaration, got %q", d.Hint)
		}
	})

	t.Run("nested_let_in_block_inline_let_and_type_alias", func(t *testing.T) {
		f := parseELL(t, "nested.ell", `
envoy_api = "v3"
%type_alias {
  %let $in_ta = "a"
}
%let $outer = {
  %let $in_let = 1s
  default { max_connections = 10 }
}
cluster "c" {
  %let $in_block = 2s
  type            = STATIC
  connect_timeout = 1s
  circuit_breakers $outer
  metadata = {
    x = typed "envoy.extensions.filters.http.buffer.v3.Buffer" {
      %let $in_inline = 1MiB
      max_request_bytes = 1MiB
    }
  }
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		nestedCount := 0
		for _, d := range diags {
			if d.Code == compiler.CodeInvalidLet && d.Severity == diag.SeverityError &&
				strings.Contains(d.Hint, "move %let declarations to the top level of the file") {
				nestedCount++
			}
		}
		if nestedCount != 4 {
			t.Fatalf("expected 4 nested %%let E3019 diagnostics, got %d: %v", nestedCount, diags)
		}
	})

	t.Run("undefined_with_levenshtein_hint", func(t *testing.T) {
		f := parseELL(t, "undef.ell", `
envoy_api = "v3"
%let $circuit_breakers = {
  default { max_connections = 100 }
}
%let $connect_timeout = 2s
cluster "c" {
  type            = STATIC
  connect_timeout = $connect_timeou
  circuit_breakers $circuit_breake
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		var hints []string
		for _, d := range diags {
			if d.Code == compiler.CodeInvalidLet && d.Severity == diag.SeverityError {
				hints = append(hints, d.Hint)
			}
		}
		if len(hints) != 2 {
			t.Fatalf("expected 2 undefined E3019 diagnostics, got %d: %v", len(hints), diags)
		}
		joined := strings.Join(hints, " | ")
		if !strings.Contains(joined, "$connect_timeout") || !strings.Contains(joined, "$circuit_breakers") {
			t.Errorf("expected Levenshtein suggestions for both typos, got hints: %v", hints)
		}
	})

	t.Run("direct_self_cycle", func(t *testing.T) {
		f := parseELL(t, "self_cycle.ell", `
envoy_api = "v3"
%let $a = $a
cluster "c" {
  type            = STATIC
  connect_timeout = $a
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		d := requireDiagCode(t, diags, compiler.CodeInvalidLet, diag.SeverityError)
		if !strings.Contains(d.Message, "$a -> $a") {
			t.Errorf("expected self cycle '$a -> $a' in message, got %q", d.Message)
		}
	})

	t.Run("indirect_cycle_unused_and_referenced", func(t *testing.T) {
		f := parseELL(t, "indirect_cycle.ell", `
envoy_api = "v3"
%let $a = {
  sub $b
}
%let $b = {
  sub $c
}
%let $c = {
  sub $a
}
cluster "c" {
  type            = STATIC
  connect_timeout = 1s
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		d := requireDiagCode(t, diags, compiler.CodeInvalidLet, diag.SeverityError)
		if !strings.Contains(d.Message, "$a -> $b -> $c -> $a") {
			t.Errorf("expected cycle '$a -> $b -> $c -> $a' in message, got %q", d.Message)
		}
	})

	t.Run("block_body_in_expression_position", func(t *testing.T) {
		f := parseELL(t, "body_in_expr.ell", `
envoy_api = "v3"
%let $cb = {
  default {
    max_connections = 100
  }
}
%let $cb_alias = $cb
cluster "c" {
  type            = STATIC
  connect_timeout = 1s
  metadata = {
    a = $cb
    b = $cb_alias
  }
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		var msgs []string
		for _, d := range diags {
			if d.Code == compiler.CodeInvalidLet && d.Severity == diag.SeverityError {
				msgs = append(msgs, d.Message)
			}
		}
		if len(msgs) != 2 {
			t.Fatalf("expected 2 E3019 diagnostics, got %d: %v", len(msgs), diags)
		}
		if !strings.Contains(msgs[0], "cannot use block-body %let $cb in expression position") {
			t.Errorf("unexpected message[0]: %q", msgs[0])
		}
		if !strings.Contains(msgs[1], "cannot use block-body %let $cb_alias in expression position") {
			t.Errorf("unexpected message[1]: %q", msgs[1])
		}
	})

	t.Run("non_object_in_block_body_position", func(t *testing.T) {
		f := parseELL(t, "scalar_in_body.ell", `
envoy_api = "v3"
%let $list_v   = [1, 2]
%let $str_v    = "hello"
%let $int_v    = 42
%let $inline_v = typed "envoy.extensions.filters.http.buffer.v3.Buffer" { max_request_bytes = 1MiB }
cluster "c" {
  type            = STATIC
  connect_timeout = 1s
  circuit_breakers $list_v
  upstream_bind_config $str_v
  outlier_detection $int_v
  metadata = {
    x = typed "envoy.extensions.filters.http.buffer.v3.Buffer" $inline_v
  }
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		expected := []string{
			"block body reference $list_v must bind a { ... } structure",
			"block body reference $str_v must bind a { ... } structure",
			"block body reference $int_v must bind a { ... } structure",
			"block body reference $inline_v must bind a { ... } structure",
		}
		var gotMsgs []string
		for _, d := range diags {
			if d.Code == compiler.CodeInvalidLet && d.Severity == diag.SeverityError {
				gotMsgs = append(gotMsgs, d.Message)
			}
		}
		if len(gotMsgs) != len(expected) {
			t.Fatalf("expected %d E3019 diagnostics, got %d: %v", len(expected), len(gotMsgs), diags)
		}
		for i, want := range expected {
			if !strings.Contains(gotMsgs[i], want) {
				t.Errorf("diag[%d] = %q, want substring %q", i, gotMsgs[i], want)
			}
		}
	})

	t.Run("depth_limit_32_allowed_33_rejected", func(t *testing.T) {
		buildChain := func(n int) string {
			var sb strings.Builder
			sb.WriteString("envoy_api = \"v3\"\n")
			sb.WriteString("%let $v0 = 1s\n")
			for i := 1; i < n; i++ {
				fmt.Fprintf(&sb, "%%let $v%d = $v%d\n", i, i-1)
			}
			fmt.Fprintf(&sb, "cluster \"c\" {\n  type = STATIC\n  connect_timeout = $v%d\n}\n", n-1)
			return sb.String()
		}

		// Depth 32 (v31 -> v30 -> ... -> v0) must succeed with 0 diagnostics.
		_, diags32 := compiler.LowerCST([]*syntax.File{parseELL(t, "depth32.ell", buildChain(32))}, nil)
		if len(diags32) != 0 {
			t.Fatalf("expected 0 diagnostics at depth 32, got: %v", diags32)
		}

		// Depth 33 (v32 -> v31 -> ... -> v0) must emit E3019.
		_, diags33 := compiler.LowerCST([]*syntax.File{parseELL(t, "depth33.ell", buildChain(33))}, nil)
		d := requireDiagCode(t, diags33, compiler.CodeInvalidLet, diag.SeverityError)
		if !strings.Contains(d.Message, "depth") {
			t.Errorf("expected depth limit message, got %q", d.Message)
		}
	})

	t.Run("expanded_cst_node_cap_100000", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("envoy_api = \"v3\"\n")
		sb.WriteString("%let $a0 = [1, 1]\n")
		for i := 1; i <= 17; i++ {
			fmt.Fprintf(&sb, "%%let $a%d = [$a%d, $a%d]\n", i, i-1, i-1)
		}
		sb.WriteString("cluster \"c\" {\n  type = STATIC\n  connect_timeout = 1s\n  metadata = { boom = $a17 }\n}\n")

		_, diags := compiler.LowerCST([]*syntax.File{parseELL(t, "bomb.ell", sb.String())}, nil)
		var limitDiags []diag.Diagnostic
		for _, d := range diags {
			if d.Code == compiler.CodeInvalidLet && d.Severity == diag.SeverityError && strings.Contains(d.Message, "node limit") {
				limitDiags = append(limitDiags, d)
			}
		}
		if len(limitDiags) != 1 {
			t.Fatalf("expected exactly 1 E3019 node-limit diagnostic, got %d: %v", len(limitDiags), diags)
		}
	})

	t.Run("unused_let_warning_transitive_deterministic_and_strict", func(t *testing.T) {
		f := parseELL(t, "unused.ell", `
envoy_api = "v3"
%let $used_inner = 1s
%let $used_outer = $used_inner
%let $dead_inner = 2s
%let $dead_outer = $dead_inner
%let $zeta       = 3s
%let $alpha      = 4s

cluster "c" {
  type            = STATIC
  connect_timeout = $used_outer
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		var unused []diag.Diagnostic
		for _, d := range diags {
			if d.Code == compiler.CodeWarnUnusedLet {
				if d.Severity != diag.SeverityWarning {
					t.Errorf("expected W3007 severity Warning, got %s", d.Severity)
				}
				unused = append(unused, d)
			}
		}
		// Expect $dead_inner, $dead_outer, $zeta, $alpha (4 unused); neither $used_inner nor $used_outer.
		if len(unused) != 4 {
			t.Fatalf("expected 4 W3007 warnings, got %d: %v", len(unused), diags)
		}
		for _, d := range unused {
			if strings.Contains(d.Message, "$used_inner") || strings.Contains(d.Message, "$used_outer") {
				t.Errorf("transitively used %%let should not warn: %v", d)
			}
		}

		// Under Strict mode, W3007 is promoted to SeverityError and Output is nil.
		opts := defaultOpts(nil, schema.FormatBootstrapYAML)
		opts.Strict = true
		res, strictDiags := compiler.Compile(context.Background(), []*syntax.File{f}, opts)
		requireDiagCode(t, strictDiags, compiler.CodeWarnUnusedLet, diag.SeverityError)
		if res.Output != nil {
			t.Errorf("expected nil Output under Strict mode with W3007, got %d bytes", len(res.Output))
		}

		// Verify deterministic sorted variable-name ordering even with zero spans (synthetic CST).
		synth := syntax.NewFile("synth_unused.ell",
			syntax.NewLetDecl("zeta", syntax.NewInt(1)),
			syntax.NewLetDecl("middle", syntax.NewInt(2)),
			syntax.NewLetDecl("alpha", syntax.NewInt(3)),
		)
		_, synthDiags := compiler.LowerCST([]*syntax.File{synth}, nil)
		if len(synthDiags) != 3 {
			t.Fatalf("expected 3 W3007 warnings on synthetic CST, got %d: %v", len(synthDiags), synthDiags)
		}
		if !strings.Contains(synthDiags[0].Message, "$alpha") ||
			!strings.Contains(synthDiags[1].Message, "$middle") ||
			!strings.Contains(synthDiags[2].Message, "$zeta") {
			t.Fatalf("expected deterministic $alpha, $middle, $zeta W3007 order, got: %v", synthDiags)
		}
	})
}
