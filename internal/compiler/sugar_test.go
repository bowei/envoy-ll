package compiler_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/proto"
)

func newSugarRegistry(t *testing.T) *schema.SchemaRegistry {
	t.Helper()
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("schema.NewRegistry: %v", err)
	}
	return reg
}

func compileSugarYAML(t *testing.T, reg *schema.SchemaRegistry, name, src string) []byte {
	t.Helper()
	f := parseELL(t, name, src)
	res, diags := compiler.Compile(context.Background(), []*syntax.File{f}, defaultOpts(reg, schema.FormatBootstrapYAML))
	if diag.HasErrors(diags) {
		t.Fatalf("%s: unexpected compile errors: %v", name, diags)
	}
	return res.Output
}

func compileSugarProto(t *testing.T, reg *schema.SchemaRegistry, name, src string) proto.Message {
	t.Helper()
	f := parseELL(t, name, src)
	opts := defaultOpts(reg, schema.FormatBootstrapYAML)
	opts.SkipEncode = true
	res, diags := compiler.Compile(context.Background(), []*syntax.File{f}, opts)
	if diag.HasErrors(diags) {
		t.Fatalf("%s: unexpected compile errors: %v", name, diags)
	}
	if len(res.Envelopes) != 1 {
		t.Fatalf("%s: expected 1 envelope, got %d", name, len(res.Envelopes))
	}
	return res.Envelopes[0].Message
}

func TestDottedKeysEquivalenceAcrossConstructs(t *testing.T) {
	reg := newSugarRegistry(t)

	// Covers dotted keys in:
	// 1. typed block (including merging shared prefixes)
	// 2. any block (JSON fields with merged shared prefixes)
	// 3. ObjectExpr (inside list/object fields and metadata, including quoted literal dotted keys)
	// 4. lowerBlockAsObjectValue (log_format / nested block)
	// 5. raw block
	// 6. Tier-1 ExtraFields (cluster common_lb_config.* and listener filter_chain_matcher.*)
	dottedSrc := `envoy_api = "v3"

%type_alias {
  sfs       = "envoy.extensions.filters.http.set_filter_state.v3"
  local_rl  = "envoy.extensions.filters.http.local_ratelimit.v3"
  net_match = "envoy.extensions.matching.common_inputs.network.v3"
  protobuf  = "google.protobuf"
}

listener "demo" {
  address = "0.0.0.0:8080"

  filter_chain_matcher.matcher_tree.input = {
    name         = "transport_protocol",
    typed_config = typed net_match.TransportProtocolInput {},
  }
  filter_chain_matcher.matcher_tree.exact_match_map.map = {
    cleartext.action = {
      name         = "ok",
      typed_config = typed protobuf.StringValue { value = "ok" },
    },
  }

  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
            metadata {
              filter_metadata.my_ns = {
                "a.b" = "literal-dot",
              }
              filter_metadata.my_ns.nested.k1 = "v1"
              filter_metadata.my_ns.nested.k2 = "v2"
            }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.set_filter_state" {
          typed sfs.Config {
            on_request_headers = [
              {
                factory_key = "envoy.string",
                format_string.text_format_source.inline_string = "%REQ(:authority)%",
                object_key = "dev.ate.authority",
              },
            ]
          }
        }
        filter "envoy.filters.http.local_ratelimit" {
          typed local_rl.LocalRateLimit {
            stat_prefix = "rl"
            token_bucket.max_tokens = 100
            token_bucket.tokens_per_fill = 10
            token_bucket.fill_interval = 1s
          }
        }
        filter "acme.custom" {
          any "type.googleprod.com/acme.v1.CustomCfg" {
            a.b = 1
            a.c = 2
            "a.b" = "quoted-literal"
            nested.deep.x = true
            nested.deep.y = "ok"
          }
        }
        router {}
      }
    }
  }
}

cluster "backend" {
  type = STATIC
  connect_timeout = 1s
  common_lb_config.healthy_panic_threshold.value = 50.0
  common_lb_config.update_merge_window = 2s
  raw {
    upstream_connection_options.tcp_keepalive.keepalive_probes = 3
    upstream_connection_options.tcp_keepalive.keepalive_time = 60
  }
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`

	expandedSrc := `envoy_api = "v3"

%type_alias {
  sfs       = "envoy.extensions.filters.http.set_filter_state.v3"
  local_rl  = "envoy.extensions.filters.http.local_ratelimit.v3"
  net_match = "envoy.extensions.matching.common_inputs.network.v3"
  protobuf  = "google.protobuf"
}

listener "demo" {
  address = "0.0.0.0:8080"

  filter_chain_matcher = {
    matcher_tree = {
      input = {
        name         = "transport_protocol",
        typed_config = typed net_match.TransportProtocolInput {},
      },
      exact_match_map = {
        map = {
          cleartext = {
            action = {
              name         = "ok",
              typed_config = typed protobuf.StringValue { value = "ok" },
            },
          },
        },
      },
    },
  }

  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
            metadata {
              filter_metadata = {
                my_ns = {
                  "a.b" = "literal-dot",
                  nested = {
                    k1 = "v1",
                    k2 = "v2",
                  },
                },
              }
            }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.set_filter_state" {
          typed sfs.Config {
            on_request_headers = [
              {
                factory_key = "envoy.string",
                format_string = {
                  text_format_source = {
                    inline_string = "%REQ(:authority)%",
                  },
                },
                object_key = "dev.ate.authority",
              },
            ]
          }
        }
        filter "envoy.filters.http.local_ratelimit" {
          typed local_rl.LocalRateLimit {
            stat_prefix = "rl"
            token_bucket = {
              max_tokens = 100,
              tokens_per_fill = 10,
              fill_interval = 1s,
            }
          }
        }
        filter "acme.custom" {
          any "type.googleprod.com/acme.v1.CustomCfg" {
            a = {
              b = 1,
              c = 2,
            }
            "a.b" = "quoted-literal"
            nested = {
              deep = {
                x = true,
                y = "ok",
              },
            }
          }
        }
        router {}
      }
    }
  }
}

cluster "backend" {
  type = STATIC
  connect_timeout = 1s
  common_lb_config = {
    healthy_panic_threshold = {
      value = 50.0,
    },
    update_merge_window = 2s,
  }
  raw {
    upstream_connection_options = {
      tcp_keepalive = {
        keepalive_probes = 3,
        keepalive_time = 60,
      },
    }
  }
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`

	gotDotted := compileSugarYAML(t, reg, "dotted.ell", dottedSrc)
	gotExpanded := compileSugarYAML(t, reg, "expanded.ell", expandedSrc)
	if !bytes.Equal(gotDotted, gotExpanded) {
		t.Fatalf("compiled YAML mismatch between dotted and expanded forms:\n--- dotted ---\n%s\n--- expanded ---\n%s", string(gotDotted), string(gotExpanded))
	}

	// Verify quoted dotted key "a.b" stayed literal (not split into nested a: { b: ... }) in output.
	if !strings.Contains(string(gotDotted), "a.b: literal-dot") && !strings.Contains(string(gotDotted), `"a.b": literal-dot`) {
		t.Errorf("expected literal key a.b in YAML output, got:\n%s", string(gotDotted))
	}
}

func TestDottedKeysQuotedLiteralNotSplitInIR(t *testing.T) {
	src := `
typed "envoy.config.core.v3.Metadata" {
  filter_metadata = {
    ns = {
      "a.b" = 1,
      a.c = 2,
      a.d = 3,
    },
  }
}
`
	f := parseELL(t, "quoted_dot.ell", src)
	doc, diags := compiler.LowerCST([]*syntax.File{f}, newSugarRegistry(t))
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected lowering errors: %v", diags)
	}
	tm := doc.Resources[0].Spec.(*ir.TypedMessage)
	fm := tm.Fields[0].Value.(*ir.ObjectValue)
	ns := fm.Entries[0].Value.(*ir.ObjectValue)
	if len(ns.Entries) != 2 {
		t.Fatalf("expected 2 entries in ns (literal \"a.b\" and merged \"a\"), got %d: %+v", len(ns.Entries), ns.Entries)
	}
	if ns.Entries[0].Name != "a.b" {
		t.Errorf("entry[0].Name = %q, want literal \"a.b\"", ns.Entries[0].Name)
	}
	if ns.Entries[1].Name != "a" {
		t.Errorf("entry[1].Name = %q, want \"a\"", ns.Entries[1].Name)
	}
	aObj, ok := ns.Entries[1].Value.(*ir.ObjectValue)
	if !ok || len(aObj.Entries) != 2 || aObj.Entries[0].Name != "c" || aObj.Entries[1].Name != "d" {
		t.Errorf("expected merged a = {c: 2, d: 3}, got %+v", ns.Entries[1].Value)
	}
}

func TestDottedKeysConflictsRejected(t *testing.T) {
	reg := newSugarRegistry(t)

	cases := []struct {
		name string
		src  string
	}{
		{
			name: "typed_duplicate_leaf",
			src: `
typed "envoy.extensions.filters.http.set_filter_state.v3.Config" {
  metadata_options.receiving_namespaces.untyped = ["a"]
  metadata_options.receiving_namespaces.untyped = ["b"]
}
`,
		},
		{
			name: "typed_leaf_vs_object",
			src: `
typed "envoy.extensions.filters.http.set_filter_state.v3.Config" {
  metadata_options = 1
  metadata_options.receiving_namespaces.untyped = ["a"]
}
`,
		},
		{
			name: "typed_object_vs_leaf",
			src: `
typed "envoy.extensions.filters.http.set_filter_state.v3.Config" {
  metadata_options.receiving_namespaces.untyped = ["a"]
  metadata_options = 1
}
`,
		},
		{
			name: "object_expr_duplicate_leaf",
			src: `
typed "envoy.config.core.v3.Metadata" {
  filter_metadata = {
    a.b = 1,
    a.b = 2,
  }
}
`,
		},
		{
			name: "object_expr_leaf_vs_object",
			src: `
typed "envoy.config.core.v3.Metadata" {
  filter_metadata = {
    a = 1,
    a.b = 2,
  }
}
`,
		},
		{
			name: "any_duplicate_leaf",
			src: `
listener "l" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "s"
      route_config "r" {}
      http_filters {
        filter "acme.f" any "type.googleprod.com/acme.Cfg" {
          a.b = 1
          a.b = 2
        }
        router {}
      }
    }
  }
}
`,
		},
		{
			name: "any_leaf_vs_object",
			src: `
listener "l" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "s"
      route_config "r" {}
      http_filters {
        filter "acme.f" any "type.googleprod.com/acme.Cfg" {
          a = 1
          a.b = 2
        }
        router {}
      }
    }
  }
}
`,
		},
		{
			name: "extra_fields_duplicate_leaf",
			src: `
cluster "c" {
  type = STATIC
  connect_timeout = 1s
  common_lb_config.update_merge_window = 1s
  common_lb_config.update_merge_window = 2s
}
`,
		},
		{
			name: "extra_fields_leaf_vs_object",
			src: `
cluster "c" {
  type = STATIC
  connect_timeout = 1s
  common_lb_config = 1
  common_lb_config.update_merge_window = 2s
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := parseELL(t, tc.name+".ell", tc.src)
			_, diags := compiler.LowerCST([]*syntax.File{f}, reg)
			requireDiagCode(t, diags, compiler.CodeUnknownConstruct, diag.SeverityError)
		})
	}
}

func TestDottedKeysRejectedInHeadersAndTypeAlias(t *testing.T) {
	reg := newSugarRegistry(t)

	// 1. Header mutations add {} / set {} reject unquoted dotted keys, allow quoted dotted keys.
	badHeaders := `
route_config "rc" {
  virtual_host "vh" {
    domains = ["*"]
    request_headers {
      add {
        x.custom.header = "v1"
      }
      set {
        y.custom.header = "v2"
      }
    }
    route {
      match { prefix = "/" }
      direct_response { status = 200 }
    }
  }
}
`
	_, diags := compiler.LowerCST([]*syntax.File{parseELL(t, "bad_hdr.ell", badHeaders)}, reg)
	e3005 := 0
	for _, d := range diags {
		if d.Code == compiler.CodeUnknownConstruct && d.Severity == diag.SeverityError && strings.Contains(d.Message, "dotted key") {
			e3005++
		}
	}
	if e3005 != 2 {
		t.Fatalf("expected 2 dotted-key E3005 errors in add/set shorthands, got %d: %v", e3005, diags)
	}

	okQuotedHeaders := `
route_config "rc" {
  virtual_host "vh" {
    domains = ["*"]
    request_headers {
      add {
        "x.custom.header" = "v1"
      }
      set {
        "y.custom.header" = "v2"
      }
    }
    route {
      match { prefix = "/" }
      direct_response { status = 200 }
    }
  }
}
`
	_, diagsOK := compiler.LowerCST([]*syntax.File{parseELL(t, "ok_hdr.ell", okQuotedHeaders)}, reg)
	if diag.HasErrors(diagsOK) {
		t.Fatalf("quoted dotted header names should be accepted, got: %v", diagsOK)
	}

	// 2. %type_alias rejects dotted alias names with E3018.
	badAlias := `
%type_alias {
  foo.bar = "envoy.config.core.v3"
}
`
	_, aliasDiags := compiler.LowerCST([]*syntax.File{parseELL(t, "bad_alias.ell", badAlias)}, reg)
	requireDiagCode(t, aliasDiags, compiler.CodeInvalidTypeAlias, diag.SeverityError)
}

func TestFoldedExtensionHeadersEquivalence(t *testing.T) {
	reg := newSugarRegistry(t)

	// Tests folded `typed` and `any` headers (including %type_alias qualified labels) across:
	// bootstrap_extension, stats_sink, provider, listener_filter, transport_socket (filter_chain & cluster),
	// network_filter, filter (http_filters), access_log, filter (typed_per_filter_config), protocol_option.
	foldedSrc := `envoy_api = "v3"

%type_alias {
  internal_listener = "envoy.extensions.bootstrap.internal_listener.v3"
  stats             = "envoy.config.metrics.v3"
  zipkin            = "envoy.config.trace.v3"
  tls_insp          = "envoy.extensions.filters.listener.tls_inspector.v3"
  raw_buf           = "envoy.extensions.transport_sockets.raw_buffer.v3"
  echo_nf           = "envoy.extensions.filters.network.echo.v3"
  buffer            = "envoy.extensions.filters.http.buffer.v3"
  cors              = "envoy.extensions.filters.http.cors.v3"
  file_log          = "envoy.extensions.access_loggers.file.v3"
  http_up           = "envoy.extensions.upstreams.http.v3"
  acme              = "type.googleprod.com/acme.v1"
}

bootstrap {
  node { id = "n1" cluster = "c1" }
  bootstrap_extension "envoy.bootstrap.internal_listener" typed internal_listener.InternalListener {
    buffer_size_kb = 1024
  }
  stats_sink "envoy.stat_sinks.dog_statsd" typed stats.DogStatsdSink {
    prefix = "envoy"
    address.socket_address.address = "127.0.0.1"
    address.socket_address.port_value = 8125
  }
}

listener "l1" {
  address = "0.0.0.0:8080"
  listener_filter "envoy.filters.listener.tls_inspector" typed tls_insp.TlsInspector {}
  listener_filter "tls_inspector" typed tls_insp.TlsInspector {}
  access_log "envoy.access_loggers.file" typed file_log.FileAccessLog {
    path = "/dev/stdout"
  }
  access_log "file" typed file_log.FileAccessLog {
    path = "/tmp/override.log"
  }
  filter_chain "fc_http" {
    transport_socket "envoy.transport_sockets.raw_buffer" typed raw_buf.RawBuffer {}
    http_connection_manager {
      stat_prefix = "http"
      tracing {
        provider "envoy.tracers.zipkin" typed zipkin.ZipkinConfig {
          collector_cluster = "backend"
          collector_endpoint = "/api/v2/spans"
        }
      }
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          typed_per_filter_config {
            filter cors.CorsPolicy typed cors.CorsPolicy {}
            filter "acme.vh" any acme.PerRouteCfg {
              a.b = true
            }
          }
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.buffer" typed buffer.Buffer {
          max_request_bytes = 1MiB
        }
        filter "acme.custom" any acme.FilterCfg {
          mode = "ENFORCE"
        }
        router {}
      }
    }
  }
  filter_chain "fc_echo" {
    network_filter "envoy.filters.network.echo" typed echo_nf.Echo {}
  }
}

cluster "backend" {
  type = STATIC
  connect_timeout = 1s
  transport_socket "envoy.transport_sockets.raw_buffer" typed raw_buf.RawBuffer {}
  protocol_option http_up.HttpProtocolOptions typed http_up.HttpProtocolOptions {
    explicit_http_config.http_protocol_options = {}
  }
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`

	unfoldedSrc := `envoy_api = "v3"

%type_alias {
  internal_listener = "envoy.extensions.bootstrap.internal_listener.v3"
  stats             = "envoy.config.metrics.v3"
  zipkin            = "envoy.config.trace.v3"
  tls_insp          = "envoy.extensions.filters.listener.tls_inspector.v3"
  raw_buf           = "envoy.extensions.transport_sockets.raw_buffer.v3"
  echo_nf           = "envoy.extensions.filters.network.echo.v3"
  buffer            = "envoy.extensions.filters.http.buffer.v3"
  cors              = "envoy.extensions.filters.http.cors.v3"
  file_log          = "envoy.extensions.access_loggers.file.v3"
  http_up           = "envoy.extensions.upstreams.http.v3"
  acme              = "type.googleprod.com/acme.v1"
}

bootstrap {
  node { id = "n1" cluster = "c1" }
  bootstrap_extension "envoy.bootstrap.internal_listener" {
    typed internal_listener.InternalListener {
      buffer_size_kb = 1024
    }
  }
  stats_sink "envoy.stat_sinks.dog_statsd" {
    typed stats.DogStatsdSink {
      prefix = "envoy"
      address = {
        socket_address = {
          address = "127.0.0.1",
          port_value = 8125,
        },
      }
    }
  }
}

listener "l1" {
  address = "0.0.0.0:8080"
  listener_filter "envoy.filters.listener.tls_inspector" {
    typed tls_insp.TlsInspector {}
  }
  listener_filter "tls_inspector" {
    filter_name = "tls_inspector"
    typed tls_insp.TlsInspector {}
  }
  access_log "envoy.access_loggers.file" {
    typed file_log.FileAccessLog {
      path = "/dev/stdout"
    }
  }
  access_log "envoy.access_loggers.file" {
    name = "file"
    typed file_log.FileAccessLog {
      path = "/tmp/override.log"
    }
  }
  filter_chain "fc_http" {
    transport_socket "envoy.transport_sockets.raw_buffer" {
      typed raw_buf.RawBuffer {}
    }
    http_connection_manager {
      stat_prefix = "http"
      tracing {
        provider "envoy.tracers.zipkin" {
          typed zipkin.ZipkinConfig {
            collector_cluster = "backend"
            collector_endpoint = "/api/v2/spans"
          }
        }
      }
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          typed_per_filter_config {
            filter cors.CorsPolicy {
              typed cors.CorsPolicy {}
            }
            filter "acme.vh" {
              any acme.PerRouteCfg {
                a.b = true
              }
            }
          }
          route {
            match { prefix = "/" }
            forward { cluster = "backend" }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.buffer" {
          typed buffer.Buffer {
            max_request_bytes = 1MiB
          }
        }
        filter "acme.custom" {
          any acme.FilterCfg {
            mode = "ENFORCE"
          }
        }
        router {}
      }
    }
  }
  filter_chain "fc_echo" {
    network_filter "envoy.filters.network.echo" {
      typed echo_nf.Echo {}
    }
  }
}

cluster "backend" {
  type = STATIC
  connect_timeout = 1s
  transport_socket "envoy.transport_sockets.raw_buffer" {
    typed raw_buf.RawBuffer {}
  }
  protocol_option http_up.HttpProtocolOptions {
    typed http_up.HttpProtocolOptions {
      explicit_http_config.http_protocol_options = {}
    }
  }
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {}
    }
  }
}
`

	gotFolded := compileSugarYAML(t, reg, "folded.ell", foldedSrc)
	gotUnfolded := compileSugarYAML(t, reg, "unfolded.ell", unfoldedSrc)
	if !bytes.Equal(gotFolded, gotUnfolded) {
		t.Fatalf("compiled YAML mismatch between folded and unfolded forms:\n--- folded ---\n%s\n--- unfolded ---\n%s", string(gotFolded), string(gotUnfolded))
	}
}

func TestFoldedExtensionHeadersAnyRawEquivalence(t *testing.T) {
	reg := newSugarRegistry(t)
	rawB64 := base64.StdEncoding.EncodeToString([]byte{0x08, 0x96, 0x01})

	foldedSrc := `
%type_alias {
  acme = "type.googleprod.com/acme.bin.v1"
}

bootstrap {
  bootstrap_extension "acme.boot" any_raw acme.BootCfg {
    value_base64 = "` + rawB64 + `"
  }
  stats_sink "acme.sink" any_raw acme.SinkCfg {
    value_base64 = "` + rawB64 + `"
  }
}

listener "l1" {
  address = "0.0.0.0:8080"
  listener_filter "acme.lf" any_raw acme.LfCfg {
    value_base64 = "` + rawB64 + `"
  }
  access_log "acme.al" any_raw acme.AlCfg {
    value_base64 = "` + rawB64 + `"
  }
  filter_chain {
    transport_socket "acme.ts" any_raw acme.TsCfg {
      value_base64 = "` + rawB64 + `"
    }
    network_filter "acme.nf" any_raw acme.NfCfg {
      value_base64 = "` + rawB64 + `"
    }
    http_connection_manager {
      stat_prefix = "http"
      tracing {
        provider "acme.tr" any_raw acme.TrCfg {
          value_base64 = "` + rawB64 + `"
        }
      }
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          typed_per_filter_config {
            filter "acme.tpfc" any_raw acme.TpfcCfg {
              value_base64 = "` + rawB64 + `"
            }
          }
          route {
            match { prefix = "/" }
            forward { cluster = "c1" }
          }
        }
      }
      http_filters {
        filter "acme.hf" any_raw acme.HfCfg {
          value_base64 = "` + rawB64 + `"
        }
        router {}
      }
    }
  }
}

cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  protocol_option "acme.po" any_raw acme.PoCfg {
    value_base64 = "` + rawB64 + `"
  }
}
`

	unfoldedSrc := `
%type_alias {
  acme = "type.googleprod.com/acme.bin.v1"
}

bootstrap {
  bootstrap_extension "acme.boot" {
    any_raw acme.BootCfg {
      value_base64 = "` + rawB64 + `"
    }
  }
  stats_sink "acme.sink" {
    any_raw acme.SinkCfg {
      value_base64 = "` + rawB64 + `"
    }
  }
}

listener "l1" {
  address = "0.0.0.0:8080"
  listener_filter "acme.lf" {
    any_raw acme.LfCfg {
      value_base64 = "` + rawB64 + `"
    }
  }
  access_log "acme.al" {
    any_raw acme.AlCfg {
      value_base64 = "` + rawB64 + `"
    }
  }
  filter_chain {
    transport_socket "acme.ts" {
      any_raw acme.TsCfg {
        value_base64 = "` + rawB64 + `"
      }
    }
    network_filter "acme.nf" {
      any_raw acme.NfCfg {
        value_base64 = "` + rawB64 + `"
      }
    }
    http_connection_manager {
      stat_prefix = "http"
      tracing {
        provider "acme.tr" {
          any_raw acme.TrCfg {
            value_base64 = "` + rawB64 + `"
          }
        }
      }
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          typed_per_filter_config {
            filter "acme.tpfc" {
              any_raw acme.TpfcCfg {
                value_base64 = "` + rawB64 + `"
              }
            }
          }
          route {
            match { prefix = "/" }
            forward { cluster = "c1" }
          }
        }
      }
      http_filters {
        filter "acme.hf" {
          any_raw acme.HfCfg {
            value_base64 = "` + rawB64 + `"
          }
        }
        router {}
      }
    }
  }
}

cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  protocol_option "acme.po" {
    any_raw acme.PoCfg {
      value_base64 = "` + rawB64 + `"
    }
  }
}
`

	gotFolded := compileSugarProto(t, reg, "folded_raw.ell", foldedSrc)
	gotUnfolded := compileSugarProto(t, reg, "unfolded_raw.ell", unfoldedSrc)
	if !proto.Equal(gotFolded, gotUnfolded) {
		t.Fatalf("compiled proto mismatch between folded and unfolded any_raw forms")
	}
}

func TestFoldedHeadersRejectedOnNonExtensionBlocks(t *testing.T) {
	reg := newSugarRegistry(t)

	cases := []struct {
		name string
		src  string
	}{
		{
			name: "listener",
			src:  `listener "l" typed "envoy.config.listener.v3.Listener" {}`,
		},
		{
			name: "cluster",
			src:  `cluster "c" typed "envoy.config.cluster.v3.Cluster" {}`,
		},
		{
			name: "route_config",
			src:  `route_config "rc" any "envoy.config.route.v3.RouteConfiguration" {}`,
		},
		{
			name: "endpoints",
			src:  `endpoints "ep" typed "envoy.config.endpoint.v3.ClusterLoadAssignment" {}`,
		},
		{
			name: "secret",
			src:  `secret "s" typed "envoy.extensions.transport_sockets.tls.v3.Secret" {}`,
		},
		{
			name: "typed_top_level",
			src:  `typed "envoy.config.cluster.v3.Cluster" typed "envoy.config.cluster.v3.Cluster" {}`,
		},
		{
			name: "filter_chain",
			src: `
listener "l" {
  filter_chain "fc" typed "envoy.config.listener.v3.FilterChain" {}
}
`,
		},
		{
			name: "route",
			src: `
route_config "rc" {
  virtual_host "vh" {
    domains = ["*"]
    route "r1" any "envoy.config.route.v3.Route" {}
  }
}
`,
		},
		{
			name: "bootstrap_with_label_and_folded",
			src:  `bootstrap "b" typed "envoy.config.bootstrap.v3.Bootstrap" {}`,
		},
		{
			name: "tls_with_label_and_folded",
			src: `
cluster "c" {
  tls "t" typed "envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext" {}
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := parseELL(t, tc.name+".ell", tc.src)
			_, diags := compiler.LowerCST([]*syntax.File{f}, reg)
			d := requireDiagCode(t, diags, compiler.CodeUnknownConstruct, diag.SeverityError)
			if !strings.Contains(d.Message, "folded") {
				t.Errorf("expected error mentioning folded header, got: %v", d)
			}
		})
	}
}
