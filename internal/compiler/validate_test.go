package compiler_test

import (
	"context"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestValidatePGVRootAndNestedAnyE3014WithSpanProvenance(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// 1. Root cluster connect_timeout = 0s (PGV requires gt 0s).
	// 2. Deeply nested Buffer filter inside HCM Any with max_request_bytes = 0 (PGV requires gt 0).
	// 3. VirtualHost with empty domains = [] (PGV requires min_items: 1).
	src := `listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc" {
        virtual_host "vh" {
          domains = []
        }
      }
      http_filters {
        filter "envoy.filters.http.buffer" {
          typed "envoy.extensions.filters.http.buffer.v3.Buffer" {
            max_request_bytes = 0
          }
        }
        router {}
      }
    }
  }
}

cluster "c1" {
  type = STATIC
  connect_timeout = 0s
}
`
	f := parseELL(t, "pgv.ell", src)
	res, diags := compiler.Compile(context.Background(), []*syntax.File{f}, defaultOpts(reg, schema.FormatBootstrapYAML))
	if res.Output != nil {
		t.Errorf("expected nil Output when PGV E3014 errors exist")
	}

	var foundBuffer, foundConnectTimeout, foundDomains bool
	for _, d := range diags {
		if d.Code != compiler.CodeValidationFailed || d.Severity != diag.SeverityError {
			continue
		}
		if strings.Contains(d.ProtoPath, "http_filters[0].typed_config.max_request_bytes") {
			foundBuffer = true
			if d.Span.Start.Line != 14 {
				t.Errorf("Buffer E3014 span line = %d, want 14 (diag: %v)", d.Span.Start.Line, d)
			}
		}
		if strings.Contains(d.ProtoPath, "clusters[0].connect_timeout") {
			foundConnectTimeout = true
			if d.Span.Start.Line != 25 {
				t.Errorf("connect_timeout E3014 span line = %d, want 25 (diag: %v)", d.Span.Start.Line, d)
			}
		}
		if strings.Contains(d.ProtoPath, "virtual_hosts[0].domains") {
			foundDomains = true
			if d.Span.IsZero() {
				t.Errorf("domains E3014 expected non-zero Span (diag: %v)", d)
			}
		}
	}
	if !foundBuffer {
		t.Errorf("missing E3014 for nested unpacked Buffer.max_request_bytes = 0; got diags: %v", diags)
	}
	if !foundConnectTimeout {
		t.Errorf("missing E3014 for cluster.connect_timeout = 0s; got diags: %v", diags)
	}
	if !foundDomains {
		t.Errorf("missing E3014 for virtual_host.domains = []; got diags: %v", diags)
	}
}

func TestValidateDynamicPBEmitsI3001OncePerType(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{
		AdditionalFiles: []*descriptorpb.FileDescriptorSet{buildSyntheticDescriptorSet()},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	src := `
listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc" {}
      http_filters {
        filter "acme.custom.1" {
          typed "acme.custom.v1.CustomFilter" { max_bytes = 1024 }
        }
        filter "acme.custom.2" {
          typed "acme.custom.v1.CustomFilter" { max_bytes = 2048 }
        }
        router {}
      }
    }
  }
}
`
	_, diags := compiler.Compile(context.Background(), []*syntax.File{parseELL(t, "dup_dyn.ell", src)}, defaultOpts(reg, schema.FormatBootstrapYAML))
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	i3001Count := 0
	for _, d := range diags {
		if d.Code == compiler.CodeInfoDynamicPGVSkip && d.Severity == diag.SeverityInfo {
			i3001Count++
		}
	}
	if i3001Count != 1 {
		t.Errorf("expected I3001 emitted exactly once per unique dynamic TypeURL, got %d: %v", i3001Count, diags)
	}
}

func TestValidateContextCancellationAndEncodeErrorE3015(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Cancelled context returns cleanly with E3015.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	doc := &ir.IRDocument{APIVersion: "v3"}
	_, diags := compiler.CompileIR(ctx, doc, defaultOpts(reg, schema.FormatBootstrapYAML))
	requireDiagCode(t, diags, compiler.CodeEncodeFailed, diag.SeverityError)
}
