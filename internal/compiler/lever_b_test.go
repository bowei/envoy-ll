package compiler_test

import (
	"context"
	"strings"
	"testing"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	tracev3 "github.com/envoyproxy/go-control-plane/envoy/config/trace/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	tcpproxyv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/tcp_proxy/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	httpupv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/upstreams/http/v3"
	tcpupv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/upstreams/tcp/v3"
	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/proto"
)

func compileLeverB(t *testing.T, src string, format schema.WireFormat) (*compiler.CompileResult, []diag.Diagnostic) {
	t.Helper()
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	f, pDiags := syntax.Parse("lever_b.ell", []byte(src))
	if len(pDiags) > 0 {
		t.Fatalf("parse failed: %v", pDiags)
	}
	return compiler.Compile(context.Background(), []*syntax.File{f}, compiler.CompileOptions{
		Registry:      reg,
		Format:        format,
		ValidateProto: true,
	})
}

func assertNoErrors(t *testing.T, diags []diag.Diagnostic) {
	t.Helper()
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected compiler errors: %v", diags)
	}
}

func assertHasDiagCode(t *testing.T, diags []diag.Diagnostic, code, substr string) {
	t.Helper()
	for _, d := range diags {
		if d.Code == code && (substr == "" || strings.Contains(d.Message, substr)) {
			return
		}
	}
	t.Fatalf("expected diagnostic %s (substr=%q), got: %v", code, substr, diags)
}

func TestLeverB1BootstrapExtensions(t *testing.T) {
	t.Run("tier1_bootstrap_extension_and_internal_listener_sema", func(t *testing.T) {
		src := `
bootstrap {
  node { id = "n1" cluster = "c1" }
  bootstrap_extension "envoy.bootstrap.internal_listener" {
    typed "envoy.extensions.bootstrap.internal_listener.v3.InternalListener" {
      buffer_size_kb = 1024
    }
  }
}

listener "internal_in" {
  internal_listener {}
  filter_chain {
    tcp_proxy {
      stat_prefix = "internal_tcp"
      cluster = "backend"
    }
  }
}

cluster "backend" {
  type = STATIC
  connect_timeout = 1s
}
`
		res, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertNoErrors(t, diags)
		for _, d := range diags {
			if d.Code == compiler.CodeWarnUnresolvedRef {
				t.Fatalf("unexpected warning when bootstrap_extension is present: %v", d)
			}
		}
		boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
		if len(boot.BootstrapExtensions) != 1 {
			t.Fatalf("expected 1 bootstrap extension, got %d", len(boot.BootstrapExtensions))
		}
		ext := boot.BootstrapExtensions[0]
		if ext.Name != "envoy.bootstrap.internal_listener" {
			t.Fatalf("unexpected extension name %q", ext.Name)
		}
		if ext.TypedConfig == nil || !strings.HasSuffix(ext.TypedConfig.TypeUrl, "InternalListener") {
			t.Fatalf("unexpected typed_config: %v", ext.TypedConfig)
		}
	})

	t.Run("raw_collision_on_bootstrap_extensions", func(t *testing.T) {
		src := `
bootstrap {
  bootstrap_extension "envoy.bootstrap.internal_listener" {
    typed "envoy.extensions.bootstrap.internal_listener.v3.InternalListener" {}
  }
  raw {
    bootstrap_extensions = []
  }
}
`
		_, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertHasDiagCode(t, diags, compiler.CodeRawCollision, "bootstrap_extensions")
	})

	t.Run("attribute_form_bootstrap_extensions_still_works", func(t *testing.T) {
		src := `
bootstrap {
  bootstrap_extensions = [
    {
      name = "envoy.bootstrap.internal_listener",
      typed_config = typed "envoy.extensions.bootstrap.internal_listener.v3.InternalListener" {},
    },
  ]
}
`
		res, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertNoErrors(t, diags)
		boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
		if len(boot.BootstrapExtensions) != 1 || boot.BootstrapExtensions[0].Name != "envoy.bootstrap.internal_listener" {
			t.Fatalf("expected attribute bootstrap_extensions to emit, got %v", boot.BootstrapExtensions)
		}
	})
}

func TestLeverB2ListenerNewFields(t *testing.T) {
	t.Run("tier1_listener_fields_and_internal_listener", func(t *testing.T) {
		src := `
listener "edge_in" {
  stat_prefix = "custom_listener"
  address = "0.0.0.0:8080"
  listener_filters_timeout = 15s
  continue_on_listener_filters_timeout = true
  access_log "stdout" {}
  access_log "file" {
    path = "/var/log/envoy/listener.log"
  }
  filter_chain {
    tcp_proxy {
      stat_prefix = "tcp"
      cluster = "c1"
    }
  }
}

listener "int_in" {
  stat_prefix = "internal_stats"
  internal_listener {}
  filter_chain {
    tcp_proxy {
      stat_prefix = "int_tcp"
      cluster = "c1"
    }
  }
}

cluster "c1" {
  type = STATIC
  connect_timeout = 1s
}
`
		res, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertNoErrors(t, diags)
		boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
		listeners := boot.StaticResources.Listeners
		if len(listeners) != 2 {
			t.Fatalf("expected 2 listeners, got %d", len(listeners))
		}
		l0 := listeners[0]
		if l0.StatPrefix != "custom_listener" {
			t.Errorf("StatPrefix = %q, want custom_listener", l0.StatPrefix)
		}
		if l0.ListenerFiltersTimeout == nil || l0.ListenerFiltersTimeout.Seconds != 15 {
			t.Errorf("ListenerFiltersTimeout = %v, want 15s", l0.ListenerFiltersTimeout)
		}
		if !l0.ContinueOnListenerFiltersTimeout {
			t.Errorf("ContinueOnListenerFiltersTimeout = false, want true")
		}
		if len(l0.AccessLog) != 2 {
			t.Fatalf("expected 2 listener access logs, got %d", len(l0.AccessLog))
		}
		if l0.AccessLog[0].Name != "envoy.access_loggers.stdout" || l0.AccessLog[1].Name != "envoy.access_loggers.file" {
			t.Errorf("unexpected listener access log names: %q, %q", l0.AccessLog[0].Name, l0.AccessLog[1].Name)
		}

		l1 := listeners[1]
		if l1.StatPrefix != "internal_stats" {
			t.Errorf("l1.StatPrefix = %q, want internal_stats", l1.StatPrefix)
		}
		if l1.GetInternalListener() == nil {
			t.Errorf("expected l1.InternalListener to be set")
		}
		if l1.Address != nil {
			t.Errorf("expected l1.Address to be nil for internal_listener")
		}
	})

	t.Run("listener_negative_filters_timeout_error", func(t *testing.T) {
		src := `
listener "bad_timeout" {
  address = "0.0.0.0:8080"
  listener_filters_timeout = -5s
  filter_chain {
    tcp_proxy { stat_prefix = "tcp" cluster = "c1" }
  }
}
cluster "c1" { type = STATIC connect_timeout = 1s }
`
		_, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertHasDiagCode(t, diags, compiler.CodeRangeOverflow, "listener_filters_timeout")
	})

	t.Run("listener_access_log_attribute_still_works", func(t *testing.T) {
		src := `
listener "attr_al" {
  address = "0.0.0.0:8080"
  access_log = [
    {
      name = "envoy.access_loggers.stdout",
      typed_config = typed "envoy.extensions.access_loggers.stream.v3.StdoutAccessLog" {},
    },
  ]
  filter_chain {
    tcp_proxy { stat_prefix = "tcp" cluster = "c1" }
  }
}
cluster "c1" { type = STATIC connect_timeout = 1s }
`
		res, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertNoErrors(t, diags)
		boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
		if len(boot.StaticResources.Listeners[0].AccessLog) != 1 {
			t.Fatalf("expected 1 access_log from attribute form")
		}
	})
}

func TestLeverB3And4CombinedValidationAndWatchedDirectory(t *testing.T) {
	t.Run("combined_validation_context_and_watched_directory_forms", func(t *testing.T) {
		src := `
listener "tls_attr_sds" {
  address = "0.0.0.0:8443"
  filter_chain {
    tls {
      certificate {
        chain = file("/etc/certs/server.pem")
        private_key = file("/etc/certs/server.key")
        watched_directory = "/etc/certs"
      }
      combined_validation_context {
        default_validation_context {
          trusted_ca = file("/etc/ca/root.pem")
          watched_directory {
            path = "/etc/ca"
          }
        }
        validation_context_sds_secret_config = sds("ca_bundle", typed "envoy.config.core.v3.ConfigSource" {
          ads = {}
          resource_api_version = V3
        })
      }
    }
    tcp_proxy { stat_prefix = "tcp" cluster = "c1" }
  }
}

listener "tls_block_sds" {
  address = "0.0.0.0:8444"
  filter_chain {
    tls {
      certificate {
        chain = file("/etc/certs/server.pem")
        private_key = file("/etc/certs/server.key")
        watched_directory {
          path = "/etc/certs-block"
        }
      }
      combined_validation_context {
        default_validation_context {
          trusted_ca = file("/etc/ca/root.pem")
          watched_directory = "/etc/ca-attr"
        }
        validation_context_sds_secret_config "ca_bundle_block" {
          sds_config {
            ads = {}
            resource_api_version = V3
          }
        }
      }
    }
    tcp_proxy { stat_prefix = "tcp" cluster = "c1" }
  }
}

cluster "c1" { type = STATIC connect_timeout = 1s }
`
		res, diags := compileLeverB(t, src, schema.FormatXDSSnapshotYAML)
		assertNoErrors(t, diags)
		// Sema must warn about unresolved SDS secrets inside combined_validation_context in snapshot mode.
		assertHasDiagCode(t, diags, compiler.CodeWarnUnresolvedRef, "ca_bundle")
		assertHasDiagCode(t, diags, compiler.CodeWarnUnresolvedRef, "ca_bundle_block")

		var lAttr, lBlock *listenerv3.Listener
		for _, env := range res.Envelopes {
			if l, ok := env.Message.(*listenerv3.Listener); ok {
				switch l.Name {
				case "tls_attr_sds":
					lAttr = l
				case "tls_block_sds":
					lBlock = l
				}
			}
		}
		if lAttr == nil || lBlock == nil {
			t.Fatalf("missing emitted listeners")
		}

		// Verify listener 1 (attr SDS + attr cert watched_directory + block vc watched_directory).
		var d1 tlsv3.DownstreamTlsContext
		if err := proto.Unmarshal(lAttr.FilterChains[0].TransportSocket.GetTypedConfig().Value, &d1); err != nil {
			t.Fatalf("unmarshal d1: %v", err)
		}
		if got := d1.CommonTlsContext.TlsCertificates[0].GetWatchedDirectory().GetPath(); got != "/etc/certs" {
			t.Errorf("cert watched_directory path = %q, want /etc/certs", got)
		}
		cvc1 := d1.CommonTlsContext.GetCombinedValidationContext()
		if cvc1 == nil {
			t.Fatalf("expected CombinedValidationContext on lAttr")
		}
		if got := cvc1.GetDefaultValidationContext().GetWatchedDirectory().GetPath(); got != "/etc/ca" {
			t.Errorf("vc watched_directory path = %q, want /etc/ca", got)
		}
		if got := cvc1.GetValidationContextSdsSecretConfig().GetName(); got != "ca_bundle" {
			t.Errorf("cvc1 sds name = %q, want ca_bundle", got)
		}

		// Verify listener 2 (block SDS + block cert watched_directory + attr vc watched_directory).
		var d2 tlsv3.DownstreamTlsContext
		if err := proto.Unmarshal(lBlock.FilterChains[0].TransportSocket.GetTypedConfig().Value, &d2); err != nil {
			t.Fatalf("unmarshal d2: %v", err)
		}
		if got := d2.CommonTlsContext.TlsCertificates[0].GetWatchedDirectory().GetPath(); got != "/etc/certs-block" {
			t.Errorf("cert block watched_directory path = %q, want /etc/certs-block", got)
		}
		cvc2 := d2.CommonTlsContext.GetCombinedValidationContext()
		if cvc2 == nil {
			t.Fatalf("expected CombinedValidationContext on lBlock")
		}
		if got := cvc2.GetDefaultValidationContext().GetWatchedDirectory().GetPath(); got != "/etc/ca-attr" {
			t.Errorf("vc attr watched_directory path = %q, want /etc/ca-attr", got)
		}
		if got := cvc2.GetValidationContextSdsSecretConfig().GetName(); got != "ca_bundle_block" {
			t.Errorf("cvc2 sds name = %q, want ca_bundle_block", got)
		}
	})

	t.Run("combined_validation_context_oneof_conflict", func(t *testing.T) {
		src := `
listener "tls_conflict" {
  address = "0.0.0.0:8443"
  filter_chain {
    tls {
      validation { trusted_ca = file("/etc/ca.pem") }
      combined_validation_context {
        default_validation_context { trusted_ca = file("/etc/ca.pem") }
      }
    }
    tcp_proxy { stat_prefix = "tcp" cluster = "c1" }
  }
}
cluster "c1" { type = STATIC connect_timeout = 1s }
`
		_, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertHasDiagCode(t, diags, compiler.CodeOneofConflict, "validation")
	})
}

func TestLeverB5ConnectMatcherAndRouteUpgradeConfigs(t *testing.T) {
	t.Run("connect_matcher_and_upgrade_config_connect_config", func(t *testing.T) {
		src := `
listener "h2_connect" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "connect_proxy"
      http2_protocol_options {
        allow_connect = true
        max_concurrent_streams = 256
      }
      upgrade_config "CONNECT" {}
      route_config "connect_routes" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match {
              connect_matcher {}
            }
            forward {
              cluster = "upstream_tcp"
              upgrade_config "CONNECT" {
                enabled = true
                connect_config {
                  allow_post = true
                }
              }
            }
          }
        }
      }
      http_filters { router {} }
    }
  }
}

cluster "upstream_tcp" {
  type = STATIC
  connect_timeout = 1s
  http2 {
    allow_connect = true
  }
}
`
		res, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertNoErrors(t, diags)
		boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)

		var hcm hcmv3.HttpConnectionManager
		if err := proto.Unmarshal(boot.StaticResources.Listeners[0].FilterChains[0].Filters[0].GetTypedConfig().Value, &hcm); err != nil {
			t.Fatalf("unmarshal hcm: %v", err)
		}
		if hcm.Http2ProtocolOptions == nil || !hcm.Http2ProtocolOptions.AllowConnect || hcm.Http2ProtocolOptions.MaxConcurrentStreams.GetValue() != 256 {
			t.Fatalf("unexpected HCM Http2ProtocolOptions: %v", hcm.Http2ProtocolOptions)
		}
		rt := hcm.GetRouteConfig().VirtualHosts[0].Routes[0]
		if _, ok := rt.Match.PathSpecifier.(*routev3.RouteMatch_ConnectMatcher_); !ok {
			t.Fatalf("expected RouteMatch_ConnectMatcher_, got %T", rt.Match.PathSpecifier)
		}
		ra := rt.GetRoute()
		if len(ra.UpgradeConfigs) != 1 {
			t.Fatalf("expected 1 route upgrade_config, got %d", len(ra.UpgradeConfigs))
		}
		uc := ra.UpgradeConfigs[0]
		if uc.UpgradeType != "CONNECT" || !uc.GetEnabled().GetValue() {
			t.Errorf("unexpected upgrade_config: %v", uc)
		}
		if uc.ConnectConfig == nil || !uc.ConnectConfig.AllowPost {
			t.Errorf("expected ConnectConfig.AllowPost=true, got %v", uc.ConnectConfig)
		}

		c := boot.StaticResources.Clusters[0]
		if c.Http2ProtocolOptions == nil || !c.Http2ProtocolOptions.AllowConnect {
			t.Errorf("expected cluster Http2ProtocolOptions.AllowConnect=true")
		}
	})

	t.Run("connect_matcher_conflicts_with_prefix", func(t *testing.T) {
		src := `
route_config "r" {
  virtual_host "vh" {
    domains = ["*"]
    route {
      match {
        prefix = "/"
        connect_matcher {}
      }
      direct_response { status = 200 }
    }
  }
}
`
		_, diags := compileLeverB(t, src, schema.FormatResourceYAML)
		assertHasDiagCode(t, diags, compiler.CodeOneofConflict, "connect_matcher")
	})

	t.Run("forward_upgrade_configs_attribute_still_works", func(t *testing.T) {
		src := `
route_config "r" {
  virtual_host "vh" {
    domains = ["*"]
    route {
      match { connect_matcher {} }
      forward {
        cluster = "c1"
        upgrade_configs = [
          {
            upgrade_type = "CONNECT",
            connect_config = {},
          },
        ]
      }
    }
  }
}
`
		res, diags := compileLeverB(t, src, schema.FormatResourceYAML)
		assertNoErrors(t, diags)
		rc := res.Envelopes[0].Message.(*routev3.RouteConfiguration)
		if len(rc.VirtualHosts[0].Routes[0].GetRoute().UpgradeConfigs) != 1 {
			t.Fatalf("expected attribute upgrade_configs to emit")
		}
	})
}

func TestLeverB6TcpProxyTunnelingConfig(t *testing.T) {
	t.Run("tier1_tunneling_config_with_headers_to_add_block", func(t *testing.T) {
		src := `
listener "tcp_tunnel" {
  address = "0.0.0.0:9000"
  filter_chain {
    tcp_proxy {
      stat_prefix = "tunnel"
      cluster = "proxy_cluster"
      tunneling_config {
        hostname = "%REQUESTED_SERVER_NAME%:443"
        use_post = true
        propagate_response_headers = true
        post_path = "/tunnel"
        headers_to_add {
          add {
            "x-tunnel-id" = "abc"
          }
        }
      }
    }
  }
}
cluster "proxy_cluster" { type = STATIC connect_timeout = 1s }
`
		res, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertNoErrors(t, diags)
		boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
		var tp tcpproxyv3.TcpProxy
		if err := proto.Unmarshal(boot.StaticResources.Listeners[0].FilterChains[0].Filters[0].GetTypedConfig().Value, &tp); err != nil {
			t.Fatalf("unmarshal tcp_proxy: %v", err)
		}
		tc := tp.TunnelingConfig
		if tc == nil {
			t.Fatalf("expected TunnelingConfig to be set")
		}
		if tc.Hostname != "%REQUESTED_SERVER_NAME%:443" || !tc.UsePost || !tc.PropagateResponseHeaders || tc.PostPath != "/tunnel" {
			t.Errorf("unexpected TunnelingConfig: %+v", tc)
		}
		if len(tc.HeadersToAdd) != 1 || tc.HeadersToAdd[0].Header.Key != "x-tunnel-id" || tc.HeadersToAdd[0].Header.Value != "abc" {
			t.Errorf("unexpected TunnelingConfig.HeadersToAdd: %v", tc.HeadersToAdd)
		}
	})

	t.Run("tunneling_config_headers_to_add_attribute_still_works", func(t *testing.T) {
		src := `
listener "tcp_tunnel_attr" {
  address = "0.0.0.0:9001"
  filter_chain {
    tcp_proxy {
      stat_prefix = "tunnel"
      cluster = "proxy_cluster"
      tunneling_config {
        hostname = "example.com:443"
        headers_to_add = [
          {
            header = { key = "x-attr", value = "1" },
          },
        ]
      }
    }
  }
}
cluster "proxy_cluster" { type = STATIC connect_timeout = 1s }
`
		res, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertNoErrors(t, diags)
		boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
		var tp tcpproxyv3.TcpProxy
		if err := proto.Unmarshal(boot.StaticResources.Listeners[0].FilterChains[0].Filters[0].GetTypedConfig().Value, &tp); err != nil {
			t.Fatalf("unmarshal tcp_proxy: %v", err)
		}
		if len(tp.TunnelingConfig.HeadersToAdd) != 1 || tp.TunnelingConfig.HeadersToAdd[0].Header.Key != "x-attr" {
			t.Errorf("expected headers_to_add attribute to emit, got %v", tp.TunnelingConfig.HeadersToAdd)
		}
	})
}

func TestLeverB7HCMTracing(t *testing.T) {
	t.Run("tier1_tracing_with_float_and_provider_block", func(t *testing.T) {
		src := `
listener "http_traced" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "traced"
      tracing {
        random_sampling = 25.5
        provider "envoy.tracers.opentelemetry" {
          typed "envoy.config.trace.v3.OpenTelemetryConfig" {
            grpc_service = {
              envoy_grpc = { cluster_name = "otel_cluster" },
            }
          }
        }
      }
      route_config "r" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            direct_response { status = 200 }
          }
        }
      }
      http_filters { router {} }
    }
  }
}
cluster "otel_cluster" { type = STATIC connect_timeout = 1s }
`
		res, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertNoErrors(t, diags)
		for _, d := range diags {
			if d.Code == compiler.CodeWarnUnresolvedRef {
				t.Fatalf("unexpected unresolved ref warning: %v", d)
			}
		}
		boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
		var hcm hcmv3.HttpConnectionManager
		if err := proto.Unmarshal(boot.StaticResources.Listeners[0].FilterChains[0].Filters[0].GetTypedConfig().Value, &hcm); err != nil {
			t.Fatalf("unmarshal hcm: %v", err)
		}
		if hcm.Tracing == nil {
			t.Fatalf("expected Tracing to be set")
		}
		if hcm.Tracing.GetRandomSampling().GetValue() != 25.5 {
			t.Errorf("RandomSampling = %v, want 25.5", hcm.Tracing.GetRandomSampling())
		}
		prov := hcm.Tracing.GetProvider()
		if prov == nil || prov.Name != "envoy.tracers.opentelemetry" {
			t.Fatalf("unexpected tracing provider: %v", prov)
		}
		var otel tracev3.OpenTelemetryConfig
		if err := proto.Unmarshal(prov.GetTypedConfig().Value, &otel); err != nil {
			t.Fatalf("unmarshal otel: %v", err)
		}
		if otel.GetGrpcService().GetEnvoyGrpc().GetClusterName() != "otel_cluster" {
			t.Errorf("unexpected otel cluster_name: %v", otel.GetGrpcService())
		}
	})

	t.Run("tracing_int_sampling_and_unresolved_cluster_sema", func(t *testing.T) {
		src := `
listener "http_traced_missing" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "traced"
      tracing {
        random_sampling = 100
        provider "envoy.tracers.opentelemetry" {
          typed "envoy.config.trace.v3.OpenTelemetryConfig" {
            grpc_service = {
              envoy_grpc = { cluster_name = "missing_tracer_cluster" },
            }
          }
        }
      }
      route_config "r" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            direct_response { status = 200 }
          }
        }
      }
      http_filters { router {} }
    }
  }
}
`
		res, diags := compileLeverB(t, src, schema.FormatBootstrapYAML)
		assertNoErrors(t, diags)
		assertHasDiagCode(t, diags, compiler.CodeWarnUnresolvedRef, "missing_tracer_cluster")

		boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
		var hcm hcmv3.HttpConnectionManager
		if err := proto.Unmarshal(boot.StaticResources.Listeners[0].FilterChains[0].Filters[0].GetTypedConfig().Value, &hcm); err != nil {
			t.Fatalf("unmarshal hcm: %v", err)
		}
		if hcm.Tracing.GetRandomSampling().GetValue() != 100.0 {
			t.Errorf("RandomSampling = %v, want 100", hcm.Tracing.GetRandomSampling())
		}
	})
}

func TestLeverB8ClusterProtocolOptions(t *testing.T) {
	t.Run("upstream_protocol_options_and_protocol_option_combined", func(t *testing.T) {
		src := `
cluster "multi_proto" {
  type = STATIC
  connect_timeout = 2s
  upstream_protocol_options {
    explicit_http_config {
      http2_protocol_options {}
    }
  }
  protocol_option "envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions" {
    typed "envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions" {
      idle_timeout = 30s
    }
  }
}
`
		res, diags := compileLeverB(t, src, schema.FormatResourceYAML)
		assertNoErrors(t, diags)
		c := res.Envelopes[0].Message.(*clusterv3.Cluster)
		if len(c.TypedExtensionProtocolOptions) != 2 {
			t.Fatalf("expected 2 typed_extension_protocol_options entries, got %d", len(c.TypedExtensionProtocolOptions))
		}
		httpAny := c.TypedExtensionProtocolOptions["envoy.extensions.upstreams.http.v3.HttpProtocolOptions"]
		if httpAny == nil {
			t.Fatalf("missing HttpProtocolOptions entry")
		}
		var hpo httpupv3.HttpProtocolOptions
		if err := proto.Unmarshal(httpAny.Value, &hpo); err != nil {
			t.Fatalf("unmarshal HttpProtocolOptions: %v", err)
		}
		if hpo.GetExplicitHttpConfig().GetHttp2ProtocolOptions() == nil {
			t.Errorf("expected explicit_http_config.http2_protocol_options")
		}

		tcpAny := c.TypedExtensionProtocolOptions["envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions"]
		if tcpAny == nil {
			t.Fatalf("missing TcpProtocolOptions entry")
		}
		var tpo tcpupv3.TcpProtocolOptions
		if err := proto.Unmarshal(tcpAny.Value, &tpo); err != nil {
			t.Fatalf("unmarshal TcpProtocolOptions: %v", err)
		}
		if tpo.GetIdleTimeout().GetSeconds() != 30 {
			t.Errorf("TcpProtocolOptions.IdleTimeout = %v, want 30s", tpo.GetIdleTimeout())
		}
	})

	t.Run("duplicate_protocol_option_key_emits_E3008", func(t *testing.T) {
		src := `
cluster "dup_proto" {
  type = STATIC
  connect_timeout = 1s
  upstream_protocol_options {
    explicit_http_config {
      http2_protocol_options {}
    }
  }
  protocol_option "envoy.extensions.upstreams.http.v3.HttpProtocolOptions" {
    typed "envoy.extensions.upstreams.http.v3.HttpProtocolOptions" {
      explicit_http_config {
        http_protocol_options {}
      }
    }
  }
}
`
		_, diags := compileLeverB(t, src, schema.FormatResourceYAML)
		assertHasDiagCode(t, diags, compiler.CodeRawCollision, "envoy.extensions.upstreams.http.v3.HttpProtocolOptions")
	})

	t.Run("protocol_option_raw_collision_emits_E3008", func(t *testing.T) {
		src := `
cluster "raw_dup_proto" {
  type = STATIC
  connect_timeout = 1s
  protocol_option "envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions" {
    typed "envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions" {
      idle_timeout = 10s
    }
  }
  raw {
    typed_extension_protocol_options = {
      "envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions" = typed "envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions" {
        idle_timeout = 20s
      },
    }
  }
}
`
		_, diags := compileLeverB(t, src, schema.FormatResourceYAML)
		assertHasDiagCode(t, diags, compiler.CodeRawCollision, "envoy.extensions.upstreams.tcp.v3.TcpProtocolOptions")
	})
}
