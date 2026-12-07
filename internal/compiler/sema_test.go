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
)

func TestSemaFormatValidationE3013AndMatrixE3004W3005(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	f := parseELL(t, "m.ell", `
bootstrap { node { id = "n1" } }
route_config "r1" { virtual_host "vh" { domains = ["*"] } }
endpoints "e1" { locality { endpoint "127.0.0.1:80" {} } }
typed "envoy.extensions.filters.http.buffer.v3.Buffer" { max_request_bytes = 1024 }
`)

	// E3013 for FormatAuto, FormatConfigDump, and unknown format.
	for _, badFmt := range []schema.WireFormat{schema.FormatAuto, schema.FormatConfigDump, schema.WireFormat("bogus")} {
		_, diags := compiler.Compile(context.Background(), []*syntax.File{f}, defaultOpts(reg, badFmt))
		requireDiagCode(t, diags, compiler.CodeUnsupportedFormat, diag.SeverityError)
	}

	// E3004 for route_config, endpoints, custom typed in bootstrap-yaml.
	_, diags := compiler.Compile(context.Background(), []*syntax.File{f}, defaultOpts(reg, schema.FormatBootstrapYAML))
	e3004Count := 0
	for _, d := range diags {
		if d.Code == compiler.CodeFormatIncompatible {
			e3004Count++
		}
	}
	if e3004Count != 3 {
		t.Errorf("expected 3 E3004 diagnostics in bootstrap-yaml, got %d: %v", e3004Count, diags)
	}

	// W3005 for bootstrap and E3004 for custom typed in xds-snapshot-yaml.
	_, diags = compiler.Compile(context.Background(), []*syntax.File{f}, defaultOpts(reg, schema.FormatXDSSnapshotYAML))
	requireDiagCode(t, diags, compiler.CodeWarnBootstrapIgnored, diag.SeverityWarning)
	requireDiagCode(t, diags, compiler.CodeFormatIncompatible, diag.SeverityError)

	// Strict promotes W3005 to SeverityError.
	strictOpts := defaultOpts(reg, schema.FormatXDSSnapshotYAML)
	strictOpts.Strict = true
	fBootOnly := parseELL(t, "b.ell", `
bootstrap { node { id = "n1" } }
cluster "c1" { type = STATIC connect_timeout = 1s }
`)
	res, diags := compiler.Compile(context.Background(), []*syntax.File{fBootOnly}, strictOpts)
	requireDiagCode(t, diags, compiler.CodeWarnBootstrapIgnored, diag.SeverityError)
	if res.Output != nil {
		t.Errorf("expected Output == nil when Strict promotes W3005 to error")
	}
}

func TestSemaOneofE3016AndRequiredE3017AndBoundsE3007(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// E3016: HCM with both route_config and rds; cluster with both eds and endpoints; route with forward + direct_response.
	fOneof := parseELL(t, "oneof.ell", `
listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "r1" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "c1" }
            direct_response { status = 200 }
          }
        }
      }
      rds {
        route_config_name = "r2"
        config_source { ads {} }
      }
      http_filters { router {} }
    }
  }
}
cluster "c1" {
  type = EDS
  connect_timeout = 1s
  eds { eds_config { ads {} } }
  endpoints { locality { endpoint "127.0.0.1:80" {} } }
}
`)
	_, diags := compiler.Compile(context.Background(), []*syntax.File{fOneof}, defaultOpts(reg, schema.FormatBootstrapYAML))
	e3016 := 0
	for _, d := range diags {
		if d.Code == compiler.CodeOneofConflict {
			e3016++
		}
	}
	if e3016 < 3 {
		t.Errorf("expected at least 3 E3016 diagnostics, got %d: %v", e3016, diags)
	}

	// E3017: listener missing address, HCM missing stat_prefix, health_check missing checker, rds missing config_source in bootstrap mode.
	fReq := parseELL(t, "req.ell", `
listener "l_no_addr" {
  filter_chain {
    http_connection_manager {
      rds { route_config_name = "r1" }
      http_filters { router {} }
    }
  }
}
cluster "c_hc" {
  type = STATIC
  connect_timeout = 1s
  health_check {
    interval = 5s
    timeout = 1s
    unhealthy_threshold = 2
    healthy_threshold = 1
  }
}
`)
	_, diags = compiler.Compile(context.Background(), []*syntax.File{fReq}, defaultOpts(reg, schema.FormatBootstrapYAML))
	e3017 := 0
	for _, d := range diags {
		if d.Code == compiler.CodeMissingRequired {
			e3017++
		}
	}
	if e3017 < 4 {
		t.Errorf("expected at least 4 E3017 diagnostics, got %d: %v", e3017, diags)
	}

	// E3007: direct IR out-of-range DurationValue and invalid status code.
	doc := &ir.IRDocument{
		APIVersion: "v3",
		Resources: []*ir.ResourceNode{
			{
				Kind: ir.KindCluster,
				Name: "bad_dur",
				Spec: &ir.ClusterSpec{
					DiscoveryType:  "STATIC",
					ConnectTimeout: &ir.DurationValue{Seconds: 999999999999},
				},
			},
			{
				Kind: ir.KindListener,
				Name: "bad_status",
				Spec: &ir.ListenerSpec{
					Address: &ir.AddressSpec{Kind: ir.AddressSocket, IP: "0.0.0.0", Port: 8080, HasPort: true},
					FilterChains: []*ir.FilterChainSpec{{
						Filters: []*ir.NetworkFilterSpec{{
							Kind: ir.NetworkFilterHCM,
							HCM: &ir.HttpConnectionManagerSpec{
								StatPrefix: "http",
								RouteConfig: &ir.RouteConfigSpec{
									Name: "rc",
									VirtualHosts: []*ir.VirtualHostSpec{{
										Name:    "vh",
										Domains: []string{"*"},
										Routes: []*ir.RouteSpec{{
											Match:          &ir.RouteMatchSpec{PathKind: ir.PathMatchPrefix, PathValue: "/"},
											ActionKind:     ir.RouteActionDirectResponse,
											DirectResponse: &ir.DirectResponseSpec{Status: 999},
										}},
									}},
								},
								HttpFilters: []*ir.HttpFilterSpec{{ShortName: "router", HasEmptyConfig: true}},
							},
						}},
					}},
				},
			},
		},
	}
	_, diags = compiler.CompileIR(context.Background(), doc, defaultOpts(reg, schema.FormatBootstrapYAML))
	e3007 := 0
	for _, d := range diags {
		if d.Code == compiler.CodeRangeOverflow {
			e3007++
		}
	}
	if e3007 < 2 {
		t.Errorf("expected at least 2 E3007 diagnostics, got %d: %v", e3007, diags)
	}
}

func TestSemaCrossRefsW3001W3002I3003AndStrict(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Unresolved cluster ref with near-match Levenshtein hint + duplicate vhost + router not last (W3001, W3002).
	src := `
listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "r1" {
        virtual_host "vh1" {
          domains = ["a.example.com"]
          route {
            match { prefix = "/" }
            forward { cluster = "backend_ap1" }
          }
        }
        virtual_host "vh1" {
          domains = ["b.example.com"]
          route {
            match { prefix = "/" }
            forward { cluster = "backend_api" }
          }
        }
      }
      http_filters {
        router {}
        cors {}
      }
    }
  }
}
cluster "backend_api" {
  type = STATIC
  connect_timeout = 1s
}
`
	f := parseELL(t, "refs.ell", src)
	_, diags := compiler.Compile(context.Background(), []*syntax.File{f}, defaultOpts(reg, schema.FormatBootstrapYAML))
	w1 := requireDiagCode(t, diags, compiler.CodeWarnUnresolvedRef, diag.SeverityWarning)
	if !strings.Contains(w1.Hint, "backend_api") {
		t.Errorf("expected W3001 hint suggesting 'backend_api', got %q", w1.Hint)
	}
	w2Count := 0
	for _, d := range diags {
		if d.Code == compiler.CodeWarnDuplicateOrOrder && d.Severity == diag.SeverityWarning {
			w2Count++
		}
	}
	if w2Count != 2 {
		t.Errorf("expected 2 W3002 warnings (dup vhost + router not last), got %d: %v", w2Count, diags)
	}

	// Under Strict: true, W3001 & W3002 become SeverityError.
	strictOpts := defaultOpts(reg, schema.FormatBootstrapYAML)
	strictOpts.Strict = true
	res, strictDiags := compiler.Compile(context.Background(), []*syntax.File{f}, strictOpts)
	requireDiagCode(t, strictDiags, compiler.CodeWarnUnresolvedRef, diag.SeverityError)
	requireDiagCode(t, strictDiags, compiler.CodeWarnDuplicateOrOrder, diag.SeverityError)
	if res.Output != nil {
		t.Errorf("expected Output == nil under Strict error")
	}

	// With dynamic_resources.cds_config present, missing local cluster emits I3003 (NOT W3001, NOT promoted under Strict).
	dynSrc := `
bootstrap {
  node { id = "n1" cluster = "c1" }
  dynamic_resources {
    cds_config { ads {} }
  }
}
listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "r1" {
        virtual_host "vh1" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "dynamic_backend" }
          }
        }
      }
      http_filters { router {} }
    }
  }
}
`
	fDyn := parseELL(t, "dyn.ell", dynSrc)
	strictOpts2 := defaultOpts(reg, schema.FormatBootstrapYAML)
	strictOpts2.Strict = true
	resDyn, dynDiags := compiler.Compile(context.Background(), []*syntax.File{fDyn}, strictOpts2)
	requireDiagCode(t, dynDiags, compiler.CodeInfoDynamicCDS, diag.SeverityInfo)
	if diag.HasErrors(dynDiags) {
		t.Errorf("I3003 must NOT be promoted to error under Strict: %v", dynDiags)
	}
	if len(resDyn.Output) == 0 {
		t.Errorf("expected valid YAML output with dynamic CDS I3003")
	}
}
