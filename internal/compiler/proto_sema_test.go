package compiler

import (
	"context"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func TestProtoSemanticChecksAcrossTier2AndExtraFields(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	t.Run("unresolved_grpc_cluster_in_extra_tracing_field", func(t *testing.T) {
		src := `
listener "http_in" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress"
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
      tracing {
        provider = {
          name = "envoy.tracers.opentelemetry",
          typed_config = typed "envoy.config.trace.v3.OpenTelemetryConfig" {
            grpc_service = {
              envoy_grpc = { cluster_name = "missing_otel_cluster" },
            }
          },
        }
      }
    }
  }
}
`
		f, pDiags := syntax.Parse("test.ell", []byte(src))
		if len(pDiags) > 0 {
			t.Fatalf("parse: %v", pDiags)
		}
		_, diags := Compile(context.Background(), []*syntax.File{f}, CompileOptions{
			Registry:      reg,
			Format:        schema.FormatBootstrapYAML,
			ValidateProto: true,
		})
		found := false
		for _, d := range diags {
			if d.Code == CodeWarnUnresolvedRef && strings.Contains(d.Message, "missing_otel_cluster") {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected W3001 for missing_otel_cluster inside schema-native tracing field, got: %v", diags)
		}
	})

	t.Run("unresolved_internal_listener_and_missing_bootstrap_ext", func(t *testing.T) {
		src := `
bootstrap {
  node { id = "n1" cluster = "c1" }
}

listener "my_internal" {
  internal_listener {}
  filter_chain {
    tcp_proxy {
      stat_prefix = "tcp"
      cluster = "c_internal"
    }
  }
}

cluster "c_internal" {
  type = STATIC
  connect_timeout = 1s
  endpoints {
    locality {
      endpoint {
        address {
          envoy_internal {
            server_listener_name = "does_not_exist"
          }
        }
      }
    }
  }
}
`
		f, pDiags := syntax.Parse("test.ell", []byte(src))
		if len(pDiags) > 0 {
			t.Fatalf("parse: %v", pDiags)
		}
		_, diags := Compile(context.Background(), []*syntax.File{f}, CompileOptions{
			Registry:      reg,
			Format:        schema.FormatBootstrapYAML,
			ValidateProto: true,
		})
		var sawInternalRef, sawBootstrapExt bool
		for _, d := range diags {
			if d.Code == CodeWarnUnresolvedRef && strings.Contains(d.Message, "does_not_exist") {
				sawInternalRef = true
			}
			if d.Code == CodeWarnUnresolvedRef && strings.Contains(d.Message, "envoy.bootstrap.internal_listener") {
				sawBootstrapExt = true
			}
		}
		if !sawInternalRef {
			t.Errorf("expected W3001 for unresolved internal listener 'does_not_exist', got: %v", diags)
		}
		if !sawBootstrapExt {
			t.Errorf("expected W3001 for missing envoy.bootstrap.internal_listener bootstrap_extension, got: %v", diags)
		}
	})

	t.Run("unresolved_sds_secret_in_combined_validation_context", func(t *testing.T) {
		src := `
listener "https_in" {
  address = "0.0.0.0:8443"
  filter_chain {
    tls {
      common_tls_context {
        combined_validation_context = {
          default_validation_context = {},
          validation_context_sds_secret_config = {
            name = "missing_trust_bundle",
            sds_config = { ads = {}, resource_api_version = V3 },
          },
        }
      }
    }
    tcp_proxy {
      stat_prefix = "tcp"
      cluster = "backend"
    }
  }
}

cluster "backend" {
  type = STATIC
  connect_timeout = 1s
}
`
		f, pDiags := syntax.Parse("test.ell", []byte(src))
		if len(pDiags) > 0 {
			t.Fatalf("parse: %v", pDiags)
		}
		_, diags := Compile(context.Background(), []*syntax.File{f}, CompileOptions{
			Registry:      reg,
			Format:        schema.FormatXDSSnapshotYAML,
			ValidateProto: true,
		})
		found := false
		for _, d := range diags {
			if d.Code == CodeWarnUnresolvedRef && strings.Contains(d.Message, "missing_trust_bundle") {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected W3001 for missing_trust_bundle inside common_tls_context, got: %v", diags)
		}
	})
}
