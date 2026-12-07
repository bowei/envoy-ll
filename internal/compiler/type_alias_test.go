package compiler_test

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func TestTypeAliasAllSitesEndToEnd(t *testing.T) {
	rawBytes := base64.StdEncoding.EncodeToString([]byte{0x08, 0x01})
	src := `
envoy_api = "v3"

%type_alias {
  rb       = "envoy.extensions.transport_sockets.raw_buffer.v3"
  cors     = "envoy.extensions.filters.http.cors.v3"
  router   = "envoy.extensions.filters.http.router.v3"
  core     = "envoy.config.core.v3"
  up_tcp   = "envoy.extensions.upstreams.tcp.v3"
  cluster  = "envoy.config.cluster.v3"
  acme     = "type.googleprod.com/acme.v1/"
  acme_dot = "type.googleapis.com/acme.dot.v1"
}

# Top-level typed block with alias (including nested message check below).
typed cluster.Cluster {
  name = "typed_top"
  type = STATIC
  connect_timeout = 2s
  common_lb_config = typed cluster.Cluster.CommonLbConfig {}
}

listener "edge" {
  address = "0.0.0.0:8443"
  filter_chain {
    tls {
      certificate_sds = sds("server_cert", typed core.ConfigSource {
        ads {}
      })
    }
    http_connection_manager {
      stat_prefix = "ingress_http"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          typed_per_filter_config {
            filter cors.CorsPolicy {
              typed cors.CorsPolicy {}
            }
          }
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
            typed_per_filter_config = {
              "envoy.filters.http.cors" = typed cors.CorsPolicy {}
              "custom_any" = any acme."AuditConfig" {
                mode = "STRICT"
              }
              "custom_any_dot" = any acme_dot.Policy {
                enabled = true
              }
              "custom_raw" = any_raw acme.WirePayload {
                value_base64 = "` + rawBytes + `"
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
  filter_chain "raw_chain" {
    transport_socket "envoy.transport_sockets.raw_buffer" {
      typed rb.RawBuffer {}
    }
    network_filter "custom_nf" {
      any acme."AuditConfig" {
        mode = "AUDIT"
      }
    }
  }
}

cluster "backend" {
  type = STATIC
  connect_timeout = 1s
  protocol_option up_tcp.TcpProtocolOptions {
    typed up_tcp.TcpProtocolOptions {}
  }
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`
	f := parseELL(t, "all_sites.ell", src)
	doc, lowerDiags := compiler.LowerCST([]*syntax.File{f}, nil)
	if len(lowerDiags) != 0 {
		t.Fatalf("expected 0 lower diags, got: %v", lowerDiags)
	}

	// Verify top-level typed resource resolved both outer and nested message aliases.
	if len(doc.Resources) != 3 {
		t.Fatalf("expected 3 resources, got %d", len(doc.Resources))
	}
	topTM, ok := doc.Resources[0].Spec.(*ir.TypedMessage)
	if !ok {
		t.Fatalf("expected *ir.TypedMessage for resource 0, got %T", doc.Resources[0].Spec)
	}
	if topTM.TypeURL != "envoy.config.cluster.v3.Cluster" {
		t.Errorf("top-level TypeURL = %q, want envoy.config.cluster.v3.Cluster", topTM.TypeURL)
	}
	var foundNested bool
	for _, fe := range topTM.Fields {
		if fe.Name == "common_lb_config" {
			tmv, ok := fe.Value.(*ir.TypedMessageValue)
			if !ok || tmv.Message == nil {
				t.Fatalf("expected TypedMessageValue for common_lb_config, got %T", fe.Value)
			}
			if tmv.Message.TypeURL != "envoy.config.cluster.v3.Cluster.CommonLbConfig" {
				t.Errorf("nested TypeURL = %q, want envoy.config.cluster.v3.Cluster.CommonLbConfig", tmv.Message.TypeURL)
			}
			foundNested = true
		}
	}
	if !foundNested {
		t.Fatalf("did not find common_lb_config field on top-level typed cluster")
	}

	// Verify listener IR: sds() inline typed, typed_per_filter_config block & map, any, any_raw, custom domain prefix.
	ls, ok := doc.Resources[1].Spec.(*ir.ListenerSpec)
	if !ok {
		t.Fatalf("expected *ir.ListenerSpec, got %T", doc.Resources[1].Spec)
	}
	sdsCfg := ls.FilterChains[0].TransportSocket.TLS.CertificateSDS[0].SDSConfig
	if sdsCfg == nil || sdsCfg.TypeURL != "envoy.config.core.v3.ConfigSource" {
		t.Fatalf("sds() inline typed TypeURL = %+v, want envoy.config.core.v3.ConfigSource", sdsCfg)
	}
	vh := ls.FilterChains[0].Filters[0].HCM.RouteConfig.VirtualHosts[0]
	if len(vh.TypedPerFilterConfig) != 1 || vh.TypedPerFilterConfig[0].Key != "envoy.extensions.filters.http.cors.v3.CorsPolicy" {
		t.Errorf("vh typed_per_filter_config block = %+v", vh.TypedPerFilterConfig)
	}
	routeTPFC := vh.Routes[0].TypedPerFilterConfig
	if len(routeTPFC) != 4 {
		t.Fatalf("expected 4 route typed_per_filter_config entries, got %d", len(routeTPFC))
	}
	if routeTPFC[0].Typed == nil || routeTPFC[0].Typed.TypeURL != "envoy.extensions.filters.http.cors.v3.CorsPolicy" {
		t.Errorf("routeTPFC[0] = %+v", routeTPFC[0])
	}
	if routeTPFC[1].Raw == nil || routeTPFC[1].Raw.TypeURL != "type.googleprod.com/acme.v1/AuditConfig" {
		t.Errorf("routeTPFC[1] custom domain slash prefix = %+v, want type.googleprod.com/acme.v1/AuditConfig", routeTPFC[1].Raw)
	}
	if routeTPFC[2].Raw == nil || routeTPFC[2].Raw.TypeURL != "type.googleapis.com/acme.dot.v1.Policy" {
		t.Errorf("routeTPFC[2] custom domain dot prefix = %+v, want type.googleapis.com/acme.dot.v1.Policy", routeTPFC[2].Raw)
	}
	if routeTPFC[3].Raw == nil || routeTPFC[3].Raw.TypeURL != "type.googleprod.com/acme.v1/WirePayload" {
		t.Errorf("routeTPFC[3] any_raw = %+v, want type.googleprod.com/acme.v1/WirePayload", routeTPFC[3].Raw)
	}

	// Verify cluster protocol_option key and inner typed block.
	cs, ok := doc.Resources[2].Spec.(*ir.ClusterSpec)
	if !ok {
		t.Fatalf("expected *ir.ClusterSpec, got %T", doc.Resources[2].Spec)
	}
	if len(cs.ProtocolOptions) != 1 {
		t.Fatalf("expected 1 protocol_option, got %d", len(cs.ProtocolOptions))
	}
	po := cs.ProtocolOptions[0]
	if po.Key != "envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions" {
		t.Errorf("protocol_option key = %q, want envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions", po.Key)
	}
	if po.Typed == nil || po.Typed.TypeURL != "envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions" {
		t.Errorf("protocol_option typed TypeURL = %+v", po.Typed)
	}

	// Compile end-to-end (SkipEncode because of any_raw) and verify emitted protos.
	opts := defaultOpts(nil, schema.FormatBootstrapYAML)
	opts.SkipEncode = true
	res, compileDiags := compiler.Compile(context.Background(), []*syntax.File{f}, opts)
	assertNoErrors(t, compileDiags)
	if len(res.Envelopes) != 1 {
		t.Fatalf("expected 1 bootstrap envelope, got %d", len(res.Envelopes))
	}
	boot, ok := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
	if !ok {
		t.Fatalf("expected *bootstrapv3.Bootstrap, got %T", res.Envelopes[0].Message)
	}
	if len(boot.StaticResources.Clusters) != 2 {
		t.Fatalf("expected 2 static clusters, got %d", len(boot.StaticResources.Clusters))
	}
	var backendCluster *clusterv3.Cluster
	for _, c := range boot.StaticResources.Clusters {
		if c.Name == "backend" {
			backendCluster = c
		}
	}
	if backendCluster == nil {
		t.Fatalf("backend cluster missing from compiled bootstrap")
	}
	if _, ok := backendCluster.TypedExtensionProtocolOptions["envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions"]; !ok {
		t.Errorf("expected TcpProtocolOptions key in TypedExtensionProtocolOptions, got keys: %v", backendCluster.TypedExtensionProtocolOptions)
	}
}

func TestTypeAliasInlineListAndNestedObjectBlock(t *testing.T) {
	// Tests %type_alias declared AFTER the resource that uses it, inline blocks inside lists,
	// and typed/any/any_raw blocks inside lowerBlockAsObjectValue.
	src := `
envoy_api = "v3"

typed custom.Outer {
  items = [
    typed rb.RawBuffer {},
    any acme.Entry { k = "v" },
    any_raw acme.RawEntry { value_base64 = "CAEB" }
  ]
  sub {
    typed rb.RawBuffer {}
    any acme.SubAny { x = 1 }
    any_raw acme.SubRaw { value_base64 = "CAEB" }
  }
}

%type_alias {
  custom = "acme.custom.v1"
  rb     = "envoy.extensions.transport_sockets.raw_buffer.v3"
  acme   = "type.googleprod.com/acme.v1/"
}
`
	f := parseELL(t, "after.ell", src)
	doc, diags := compiler.LowerCST([]*syntax.File{f}, nil)
	if len(diags) != 0 {
		t.Fatalf("expected 0 diags, got: %v", diags)
	}
	tm := doc.Resources[0].Spec.(*ir.TypedMessage)
	if tm.TypeURL != "acme.custom.v1.Outer" {
		t.Errorf("Outer TypeURL = %q", tm.TypeURL)
	}
	listVal := tm.Fields[0].Value.(*ir.ListValue)
	if got := listVal.Elements[0].(*ir.TypedMessageValue).Message.TypeURL; got != "envoy.extensions.transport_sockets.raw_buffer.v3.RawBuffer" {
		t.Errorf("list[0] TypeURL = %q", got)
	}
	if got := listVal.Elements[1].(*ir.RawExtensionValue).Extension.TypeURL; got != "type.googleprod.com/acme.v1/Entry" {
		t.Errorf("list[1] TypeURL = %q", got)
	}
	if got := listVal.Elements[2].(*ir.RawExtensionValue).Extension.TypeURL; got != "type.googleprod.com/acme.v1/RawEntry" {
		t.Errorf("list[2] TypeURL = %q", got)
	}
	objVal := tm.Fields[1].Value.(*ir.ObjectValue)
	if got := objVal.Entries[0].Value.(*ir.TypedMessageValue).Message.TypeURL; got != "envoy.extensions.transport_sockets.raw_buffer.v3.RawBuffer" {
		t.Errorf("sub.typed TypeURL = %q", got)
	}
	if got := objVal.Entries[1].Value.(*ir.RawExtensionValue).Extension.TypeURL; got != "type.googleprod.com/acme.v1/SubAny" {
		t.Errorf("sub.any TypeURL = %q", got)
	}
	if got := objVal.Entries[2].Value.(*ir.RawExtensionValue).Extension.TypeURL; got != "type.googleprod.com/acme.v1/SubRaw" {
		t.Errorf("sub.any_raw TypeURL = %q", got)
	}
}

func TestTypeAliasMultiFileIsolation(t *testing.T) {
	t.Run("same_alias_name_different_packages_per_file", func(t *testing.T) {
		fA := parseELL(t, "a.ell", `
envoy_api = "v3"
%type_alias {
  ext = "envoy.extensions.transport_sockets.raw_buffer.v3"
}
listener "l_a" {
  address = "0.0.0.0:8080"
  filter_chain {
    transport_socket "envoy.transport_sockets.raw_buffer" {
      typed ext.RawBuffer {}
    }
  }
}
`)
		fB := parseELL(t, "b.ell", `
envoy_api = "v3"
%type_alias {
  ext = "envoy.extensions.filters.http.router.v3"
}
listener "l_b" {
  address = "0.0.0.0:8081"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc_b" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            direct_response { status = 200 }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.router" {
          typed ext.Router {}
        }
      }
    }
  }
}
`)
		doc, diags := compiler.LowerCST([]*syntax.File{fA, fB}, nil)
		if len(diags) != 0 {
			t.Fatalf("expected 0 diags, got: %v", diags)
		}
		lsA := doc.Resources[0].Spec.(*ir.ListenerSpec)
		if got := lsA.FilterChains[0].TransportSocket.Typed.TypeURL; got != "envoy.extensions.transport_sockets.raw_buffer.v3.RawBuffer" {
			t.Errorf("file A resolved %q, want raw_buffer RawBuffer", got)
		}
		lsB := doc.Resources[1].Spec.(*ir.ListenerSpec)
		if got := lsB.FilterChains[0].Filters[0].HCM.HttpFilters[0].Typed.TypeURL; got != "envoy.extensions.filters.http.router.v3.Router" {
			t.Errorf("file B resolved %q, want router Router", got)
		}
	})

	t.Run("no_cross_file_leakage", func(t *testing.T) {
		fA := parseELL(t, "a.ell", `
envoy_api = "v3"
%type_alias {
  rb = "envoy.extensions.transport_sockets.raw_buffer.v3"
}
listener "l_a" {
  address = "0.0.0.0:8080"
  filter_chain {
    transport_socket "envoy.transport_sockets.raw_buffer" {
      typed rb.RawBuffer {}
    }
  }
}
`)
		fB := parseELL(t, "b.ell", `
envoy_api = "v3"
listener "l_b" {
  address = "0.0.0.0:8081"
  filter_chain {
    transport_socket "envoy.transport_sockets.raw_buffer" {
      typed rb.RawBuffer {}
    }
  }
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{fA, fB}, nil)
		d := requireDiagCode(t, diags, compiler.CodeInvalidTypeAlias, diag.SeverityError)
		if d.Span.File != "b.ell" {
			t.Errorf("expected E3018 in b.ell, got %s: %v", d.Span.File, d)
		}
		if !strings.Contains(d.Message, "undefined type alias") {
			t.Errorf("expected undefined type alias error, got: %s", d.Message)
		}
	})
}

func TestTypeAliasErrorsAndWarnings(t *testing.T) {
	t.Run("undefined_alias_with_levenshtein_hint", func(t *testing.T) {
		f := parseELL(t, "typo.ell", `
envoy_api = "v3"
%type_alias {
  txsock_rb = "envoy.extensions.transport_sockets.raw_buffer.v3"
}
listener "l" {
  address = "0.0.0.0:8080"
  filter_chain {
    transport_socket "envoy.transport_sockets.raw_buffer" {
      typed txsock_r.RawBuffer {}
    }
  }
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		d := requireDiagCode(t, diags, compiler.CodeInvalidTypeAlias, diag.SeverityError)
		if !strings.Contains(d.Hint, "txsock_rb") {
			t.Errorf("expected Levenshtein hint suggesting txsock_rb, got hint=%q", d.Hint)
		}
		// txsock_rb was never validly referenced, so W3006 is also expected.
		requireDiagCode(t, diags, compiler.CodeWarnUnusedTypeAlias, diag.SeverityWarning)
	})

	t.Run("duplicate_alias_in_same_and_multiple_blocks", func(t *testing.T) {
		f := parseELL(t, "dup.ell", `
envoy_api = "v3"
%type_alias {
  rb = "envoy.extensions.transport_sockets.raw_buffer.v3"
  rb = "envoy.extensions.transport_sockets.tls.v3"
}
%type_alias {
  rb = "envoy.config.core.v3"
}
typed rb.RawBuffer {}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		count := 0
		for _, d := range diags {
			if d.Code == compiler.CodeInvalidTypeAlias && d.Severity == diag.SeverityError && strings.Contains(d.Message, "duplicate type alias") {
				count++
				if !strings.Contains(d.Hint, "previous alias declaration") {
					t.Errorf("expected hint pointing to previous alias declaration, got %q", d.Hint)
				}
			}
		}
		if count != 2 {
			t.Fatalf("expected 2 duplicate alias E3018 errors, got %d: %v", count, diags)
		}
	})

	t.Run("invalid_alias_entries_and_block_shape", func(t *testing.T) {
		f := parseELL(t, "invalid.ell", `
envoy_api = "v3"
%type_alias "unexpected_label" {
  a = "envoy.config.core.v3"
}
%type_alias {
  nested {}
  "bad-key" = "envoy.config.core.v3"
  not_str = 42
  empty_val = ""
  lead_dot = ".envoy.config.core.v3"
  trail_dot = "envoy.config.core.v3."
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		count := 0
		for _, d := range diags {
			if d.Code == compiler.CodeInvalidTypeAlias && d.Severity == diag.SeverityError {
				count++
			}
		}
		// 1 labeled %type_alias + 1 nested block + 1 invalid key + 1 non-string + 1 empty + 1 leading dot + 1 trailing dot = 7.
		if count != 7 {
			t.Fatalf("expected 7 E3018 errors, got %d: %v", count, diags)
		}
	})

	t.Run("empty_quoted_suffix_in_qualified_label", func(t *testing.T) {
		f := parseELL(t, "empty_suffix.ell", `
envoy_api = "v3"
%type_alias {
  rb = "envoy.extensions.transport_sockets.raw_buffer.v3"
}
typed rb."" {}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		requireDiagCode(t, diags, compiler.CodeInvalidTypeAlias, diag.SeverityError)
	})

	t.Run("qualified_label_rejected_on_non_type_blocks", func(t *testing.T) {
		f := parseELL(t, "non_type.ell", `
envoy_api = "v3"
%type_alias {
  rb = "envoy.extensions.transport_sockets.raw_buffer.v3"
}
listener rb.RawBuffer {
  address = "0.0.0.0:8080"
}
cluster rb.RawBuffer {
  type = STATIC
  connect_timeout = 1s
}
secret rb.RawBuffer {}
route_config rb.RawBuffer {}
route_config "rc_ok" {
  virtual_host rb.RawBuffer {
    domains = ["*"]
  }
}
listener "ok_l" {
  address = "0.0.0.0:8081"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      http_filters {
        filter rb.RawBuffer {}
      }
    }
  }
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		e3018 := 0
		for _, d := range diags {
			if d.Code == compiler.CodeInvalidTypeAlias && d.Severity == diag.SeverityError {
				e3018++
				if !strings.Contains(d.Hint, "typed, any, any_raw, and protocol_option") {
					t.Errorf("unexpected hint for qualified label on non-type block: %q", d.Hint)
				}
			}
		}
		// listener, cluster, secret, route_config, virtual_host, filter -> 6.
		if e3018 != 6 {
			t.Fatalf("expected 6 E3018 errors for non-type blocks, got %d: %v", e3018, diags)
		}
	})

	t.Run("unknown_top_level_directive_and_nested_directive", func(t *testing.T) {
		f := parseELL(t, "directives.ell", `
envoy_api = "v3"
%unknown_dir {
  a = "b"
}
listener "l" {
  address = "0.0.0.0:8080"
  %type_alias {
    rb = "envoy.extensions.transport_sockets.raw_buffer.v3"
  }
}
typed "envoy.config.core.v3.ConfigSource" {
  %type_alias {
    x = "envoy.config.core.v3"
  }
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		e3018 := 0
		for _, d := range diags {
			if d.Code == compiler.CodeInvalidTypeAlias && d.Severity == diag.SeverityError {
				e3018++
			}
			if d.Code == compiler.CodeUnknownConstruct {
				t.Errorf("directive should emit E3018, not E3005: %v", d)
			}
		}
		if e3018 != 3 {
			t.Fatalf("expected 3 E3018 errors (1 unknown top-level + 2 nested), got %d: %v", e3018, diags)
		}
	})

	t.Run("unused_alias_warning_deterministic_and_strict", func(t *testing.T) {
		f := parseELL(t, "unused.ell", `
envoy_api = "v3"
%type_alias {
  zeta = "envoy.config.core.v3"
  alpha = "envoy.extensions.transport_sockets.raw_buffer.v3"
  used = "envoy.extensions.filters.http.router.v3"
}
listener "l" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            direct_response { status = 200 }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.router" {
          typed used.Router {}
        }
      }
    }
  }
}
`)
		_, diags := compiler.LowerCST([]*syntax.File{f}, nil)
		var unused []diag.Diagnostic
		for _, d := range diags {
			if d.Code == compiler.CodeWarnUnusedTypeAlias {
				if d.Severity != diag.SeverityWarning {
					t.Errorf("expected W3006 severity Warning, got %s", d.Severity)
				}
				unused = append(unused, d)
			}
		}
		if len(unused) != 2 {
			t.Fatalf("expected 2 W3006 diagnostics, got %d: %v", len(unused), diags)
		}
		// Ensure Strict mode promotes W3006 to SeverityError.
		opts := defaultOpts(nil, schema.FormatBootstrapYAML)
		opts.Strict = true
		_, strictDiags := compiler.Compile(context.Background(), []*syntax.File{f}, opts)
		requireDiagCode(t, strictDiags, compiler.CodeWarnUnusedTypeAlias, diag.SeverityError)

		// Verify deterministic sorted alias-name ordering even with zero spans (synthetic CST).
		synth := syntax.NewFile("synth.ell",
			syntax.NewDirectiveBlock("%type_alias",
				syntax.NewAttribute("zeta", syntax.NewString("envoy.config.core.v3")),
				syntax.NewAttribute("alpha", syntax.NewString("envoy.extensions.transport_sockets.raw_buffer.v3")),
			),
		)
		_, synthDiags := compiler.LowerCST([]*syntax.File{synth}, nil)
		if len(synthDiags) != 2 || !strings.Contains(synthDiags[0].Message, `"alpha"`) || !strings.Contains(synthDiags[1].Message, `"zeta"`) {
			t.Fatalf("expected deterministic alpha then zeta W3006 order, got: %v", synthDiags)
		}
	})
}
