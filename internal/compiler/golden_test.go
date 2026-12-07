package compiler_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/proto"
	"gopkg.in/yaml.v3"
)

func parseELL(t *testing.T, filename, src string) *syntax.File {
	t.Helper()
	f, diags := syntax.Parse(filename, []byte(src))
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected parse errors in %s: %v", filename, diags)
	}
	return f
}

func defaultOpts(reg *schema.SchemaRegistry, fmt schema.WireFormat) compiler.CompileOptions {
	return compiler.CompileOptions{
		Registry:        reg,
		Format:          fmt,
		ValidateProto:   true,
		AllowUnresolved: true,
	}
}

func TestGoldenGatewayELL(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases")
	ellBytes, err := os.ReadFile(filepath.Join(corpusDir, "gateway.ell"))
	if err != nil {
		t.Fatalf("read gateway.ell: %v", err)
	}
	wantYAMLBytes, err := os.ReadFile(filepath.Join(corpusDir, "gateway.yaml"))
	if err != nil {
		t.Fatalf("read gateway.yaml: %v", err)
	}

	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	file := parseELL(t, "gateway.ell", string(ellBytes))
	res, diags := compiler.Compile(context.Background(), []*syntax.File{file}, defaultOpts(reg, schema.FormatBootstrapYAML))
	if len(diags) != 0 {
		t.Fatalf("expected 0 diagnostics compiling gateway.ell, got %d:\n%v", len(diags), diags)
	}
	if len(res.Output) == 0 {
		t.Fatalf("expected non-empty YAML output")
	}
	if len(res.Envelopes) != 1 {
		t.Fatalf("expected 1 Bootstrap envelope, got %d", len(res.Envelopes))
	}
	if len(res.Envelopes[0].UnregisteredAnys) != 1 {
		t.Fatalf("expected 1 UnregisteredAnyOverlay, got %d", len(res.Envelopes[0].UnregisteredAnys))
	}
	ov := res.Envelopes[0].UnregisteredAnys[0]
	wantPath := "static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config"
	if ov.ProtoPath != wantPath {
		t.Errorf("overlay ProtoPath = %q, want %q", ov.ProtoPath, wantPath)
	}
	if ov.TypeURL != "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" {
		t.Errorf("overlay TypeURL = %q", ov.TypeURL)
	}
	if string(ov.RawJSON) != `{"mode":"STRICT","sample_rate":100}` {
		t.Errorf("overlay RawJSON = %s", ov.RawJSON)
	}

	// PureProtos must fail because of unregistered AuditConfig overlay.
	if _, err := res.PureProtos(); err == nil {
		t.Errorf("expected PureProtos() error when UnregisteredAnys exist, got nil")
	}

	// Verify semantic YAML equality against golden gateway.yaml by decoding both via schema.DecodeWire.
	gotEnvs, _, gotDecodeDiags := schema.DecodeWire(res.Output, schema.FormatBootstrapYAML, reg, schema.DefaultDecodeOptions())
	if diag.HasErrors(gotDecodeDiags) {
		t.Fatalf("DecodeWire(compiled output) errors: %v\nOutput:\n%s", gotDecodeDiags, string(res.Output))
	}
	wantEnvs, _, wantDecodeDiags := schema.DecodeWire(wantYAMLBytes, schema.FormatBootstrapYAML, reg, schema.DefaultDecodeOptions())
	if diag.HasErrors(wantDecodeDiags) {
		t.Fatalf("DecodeWire(golden gateway.yaml) errors: %v", wantDecodeDiags)
	}
	if len(gotEnvs) != 1 || len(wantEnvs) != 1 {
		t.Fatalf("envelope count mismatch: got %d want %d", len(gotEnvs), len(wantEnvs))
	}
	if !proto.Equal(gotEnvs[0].Message, wantEnvs[0].Message) {
		t.Errorf("compiled Bootstrap proto differs from golden gateway.yaml!\nCompiled YAML:\n%s\nGolden YAML:\n%s", string(res.Output), string(wantYAMLBytes))
	}
	if len(gotEnvs[0].UnregisteredAnys) != len(wantEnvs[0].UnregisteredAnys) {
		t.Fatalf("UnregisteredAnys count mismatch: got %d want %d", len(gotEnvs[0].UnregisteredAnys), len(wantEnvs[0].UnregisteredAnys))
	}
	if gotEnvs[0].UnregisteredAnys[0].ProtoPath != wantEnvs[0].UnregisteredAnys[0].ProtoPath ||
		gotEnvs[0].UnregisteredAnys[0].TypeURL != wantEnvs[0].UnregisteredAnys[0].TypeURL ||
		string(gotEnvs[0].UnregisteredAnys[0].RawJSON) != string(wantEnvs[0].UnregisteredAnys[0].RawJSON) {
		t.Errorf("UnregisteredAnys mismatch:\ngot:  %+v\nwant: %+v", gotEnvs[0].UnregisteredAnys[0], wantEnvs[0].UnregisteredAnys[0])
	}

	// Also verify structural YAML equality directly.
	var gotObj, wantObj any
	if err := yaml.Unmarshal(res.Output, &gotObj); err != nil {
		t.Fatalf("yaml.Unmarshal compiled output: %v", err)
	}
	if err := yaml.Unmarshal(wantYAMLBytes, &wantObj); err != nil {
		t.Fatalf("yaml.Unmarshal golden yaml: %v", err)
	}
	gotJSON, _ := json.Marshal(gotObj)
	wantJSON, _ := json.Marshal(wantObj)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Errorf("YAML structure differs from golden gateway.yaml:\ngot:  %s\nwant: %s\nCompiled YAML:\n%s", gotJSON, wantJSON, string(res.Output))
	}
}

func TestGoldenGatewayDeterminism50xParallel(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases")
	ellBytes, err := os.ReadFile(filepath.Join(corpusDir, "gateway.ell"))
	if err != nil {
		t.Fatalf("read gateway.ell: %v", err)
	}
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	file := parseELL(t, "gateway.ell", string(ellBytes))

	const runs = 50
	hashes := make([][32]byte, runs)
	var wg sync.WaitGroup
	wg.Add(runs)
	for i := 0; i < runs; i++ {
		idx := i
		go func() {
			defer wg.Done()
			res, diags := compiler.Compile(context.Background(), []*syntax.File{file}, defaultOpts(reg, schema.FormatBootstrapYAML))
			if len(diags) != 0 {
				t.Errorf("run %d: unexpected diagnostics: %v", idx, diags)
				return
			}
			hashes[idx] = sha256.Sum256(res.Output)
		}()
	}
	wg.Wait()

	for i := 1; i < runs; i++ {
		if hashes[i] != hashes[0] {
			t.Fatalf("nondeterministic output on run %d: hash %x != %x", i, hashes[i], hashes[0])
		}
	}
}

func TestAllSixOutputWireFormats(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	bootstrapSrc := `
envoy_api = "v3"

bootstrap {
  node { id = "n1" cluster = "c1" }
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
            forward { cluster = "c1" }
          }
        }
      }
      http_filters { router {} }
    }
  }
}

cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  endpoints {
    locality {
      endpoint "127.0.0.1:9000" {}
    }
  }
}
`
	fBoot := parseELL(t, "boot.ell", bootstrapSrc)

	for _, format := range []schema.WireFormat{schema.FormatBootstrapYAML, schema.FormatBootstrapJSON} {
		res, diags := compiler.Compile(context.Background(), []*syntax.File{fBoot}, defaultOpts(reg, format))
		if diag.HasErrors(diags) {
			t.Fatalf("format %s errors: %v", format, diags)
		}
		if len(res.Output) == 0 {
			t.Fatalf("format %s produced empty output", format)
		}
		protos, err := res.PureProtos()
		if err != nil || len(protos) != 1 {
			t.Fatalf("format %s PureProtos: len=%d err=%v", format, len(protos), err)
		}
	}

	// Standalone resources including route_config, endpoints, secret, and bootstrap.
	fullSrc := `
envoy_api = "v3"

bootstrap {
  node { id = "n1" cluster = "c1" }
}

listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      rds {
        route_config_name = "r1"
        config_source { ads {} }
      }
      http_filters { router {} }
    }
  }
}

route_config "r1" {
  virtual_host "vh1" {
    domains = ["*"]
    route {
      match { prefix = "/" }
      forward { cluster = "c1" }
    }
  }
}

cluster "c1" {
  type = EDS
  connect_timeout = 1s
  eds {
    service_name = "c1_ep"
    eds_config { ads {} }
  }
}

endpoints "c1_ep" {
  locality {
    endpoint "127.0.0.1:9000" {}
  }
}

secret "s1" {
  generic_secret = inline("topsecret")
}
`
	fFull := parseELL(t, "full.ell", fullSrc)

	for _, format := range []schema.WireFormat{schema.FormatResourceYAML, schema.FormatResourceJSON} {
		res, diags := compiler.Compile(context.Background(), []*syntax.File{fFull}, defaultOpts(reg, format))
		if diag.HasErrors(diags) {
			t.Fatalf("format %s errors: %v", format, diags)
		}
		if len(res.Envelopes) != 6 {
			t.Fatalf("format %s: expected 6 envelopes (Bootstrap + 5 resources), got %d", format, len(res.Envelopes))
		}
		boot, ok := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
		if !ok {
			t.Fatalf("format %s: envelope[0] is %T, want *bootstrapv3.Bootstrap", format, res.Envelopes[0].Message)
		}
		if boot.StaticResources != nil {
			t.Errorf("format %s: Bootstrap.StaticResources must be cleared in resource-* format", format)
		}
		// Verify DecodeWire can decode back cleanly.
		dec, _, decDiags := schema.DecodeWire(res.Output, format, reg, schema.DefaultDecodeOptions())
		if diag.HasErrors(decDiags) || len(dec) != 6 {
			t.Fatalf("format %s DecodeWire round-trip: len=%d diags=%v", format, len(dec), decDiags)
		}
	}

	for _, format := range []schema.WireFormat{schema.FormatXDSSnapshotYAML, schema.FormatXDSSnapshotJSON} {
		res, diags := compiler.Compile(context.Background(), []*syntax.File{fFull}, defaultOpts(reg, format))
		if diag.HasErrors(diags) {
			t.Fatalf("format %s unexpected errors: %v", format, diags)
		}
		// Must have W3005 for ignored bootstrap.
		foundW3005 := false
		for _, d := range diags {
			if d.Code == compiler.CodeWarnBootstrapIgnored && d.Severity == diag.SeverityWarning {
				foundW3005 = true
			}
		}
		if !foundW3005 {
			t.Errorf("format %s: expected W3005 for ignored bootstrap, got %v", format, diags)
		}
		if len(res.Envelopes) != 5 {
			t.Fatalf("format %s: expected 5 snapshot envelopes, got %d", format, len(res.Envelopes))
		}
		dec, _, decDiags := schema.DecodeWire(res.Output, format, reg, schema.DefaultDecodeOptions())
		if diag.HasErrors(decDiags) || len(dec) != 5 {
			t.Fatalf("format %s DecodeWire round-trip: len=%d diags=%v", format, len(dec), decDiags)
		}
	}
}

func TestNoSugarTopLevelTypedRouting(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	src := `
envoy_api = "v3"

typed "envoy.config.bootstrap.v3.Bootstrap" {
  node = {
    id = "nosugar-node"
    cluster = "nosugar-cluster"
  }
}

typed "envoy.config.listener.v3.Listener" {
  name = "http_in"
  address = {
    socket_address = {
      address = "0.0.0.0"
      port_value = 8080
    }
  }
}

typed "envoy.config.cluster.v3.Cluster" {
  name = "svc_a"
  type = STATIC
  connect_timeout = 1s
}
`
	f := parseELL(t, "nosugar.ell", src)

	// 1. Bootstrap YAML routing.
	res, diags := compiler.Compile(context.Background(), []*syntax.File{f}, defaultOpts(reg, schema.FormatBootstrapYAML))
	if diag.HasErrors(diags) {
		t.Fatalf("bootstrap-yaml errors: %v", diags)
	}
	boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
	if boot.Node.GetId() != "nosugar-node" {
		t.Errorf("Node.Id = %q, want nosugar-node", boot.Node.GetId())
	}
	if len(boot.StaticResources.GetListeners()) != 1 || boot.StaticResources.Listeners[0].Name != "http_in" {
		t.Errorf("unexpected listeners: %+v", boot.StaticResources.GetListeners())
	}
	if len(boot.StaticResources.GetClusters()) != 1 || boot.StaticResources.Clusters[0].Name != "svc_a" {
		t.Errorf("unexpected clusters: %+v", boot.StaticResources.GetClusters())
	}

	// 2. Resource YAML routing.
	res2, diags2 := compiler.Compile(context.Background(), []*syntax.File{f}, defaultOpts(reg, schema.FormatResourceYAML))
	if diag.HasErrors(diags2) || len(res2.Envelopes) != 3 {
		t.Fatalf("resource-yaml: len=%d diags=%v", len(res2.Envelopes), diags2)
	}

	// 3. xDS Snapshot JSON routing (warns W3005 on typed Bootstrap, keeps Listener + Cluster).
	res3, diags3 := compiler.Compile(context.Background(), []*syntax.File{f}, defaultOpts(reg, schema.FormatXDSSnapshotJSON))
	if diag.HasErrors(diags3) || len(res3.Envelopes) != 2 {
		t.Fatalf("xds-snapshot-json: len=%d diags=%v", len(res3.Envelopes), diags3)
	}
}
