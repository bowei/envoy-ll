package decompiler

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func stripCommentsForGolden(src []byte) []byte {
	file, diags := syntax.Parse("gateway.ell", src)
	if diag.HasErrors(diags) {
		panic("failed to parse golden gateway.ell: " + diags[0].String())
	}
	// Strip comment lines while preserving blank-line intent from the canonical file,
	// then format cleanly through syntax.Format.
	var lines []string
	for _, line := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		lines = append(lines, line)
	}
	stripped := strings.TrimLeft(strings.Join(lines, "\n"), "\n")
	parsed, pDiags := syntax.Parse("gateway_nocomments.ell", []byte(stripped))
	if diag.HasErrors(pDiags) {
		panic("failed to parse comment-stripped gateway.ell: " + pDiags[0].String())
	}
	_ = file
	return syntax.Format(parsed)
}

func TestDecompileGoldenGatewayYAML(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases")
	yamlBytes, err := os.ReadFile(filepath.Join(corpusDir, "gateway.yaml"))
	if err != nil {
		t.Fatalf("read gateway.yaml: %v", err)
	}
	goldenELL, err := os.ReadFile(filepath.Join(corpusDir, "gateway.ell"))
	if err != nil {
		t.Fatalf("read gateway.ell: %v", err)
	}
	expected := stripCommentsForGolden(goldenELL)

	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	opts := DefaultDecompileOptions()
	opts.Registry = reg

	res, diags := Decompile(context.Background(), yamlBytes, opts)
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected error diagnostics: %v", diags)
	}
	if res == nil {
		t.Fatal("expected non-nil DecompileResult")
	}

	if res.DetectedFormat != schema.FormatBootstrapYAML {
		t.Errorf("DetectedFormat = %q, want %q", res.DetectedFormat, schema.FormatBootstrapYAML)
	}

	// Verify exact byte-for-byte match with comment-free canonical gateway.ell.
	if !bytes.Equal(res.Source, expected) {
		t.Errorf("decompiled gateway.yaml does not match canonical comment-free gateway.ell byte-for-byte.\n--- GOT ---\n%s\n--- WANT ---\n%s", string(res.Source), string(expected))
	}

	// Verify syntax.Format(res.CST) == res.Source.
	if formattedCST := syntax.Format(res.CST); !bytes.Equal(res.Source, formattedCST) {
		t.Errorf("res.Source differs from syntax.Format(res.CST)")
	}

	// Verify res.Source parses cleanly and is formatter-idempotent.
	parsed, pDiags := syntax.Parse("gateway.ell", res.Source)
	if diag.HasErrors(pDiags) {
		t.Fatalf("syntax.Parse failed on decompiled output: %v", pDiags)
	}
	if reformat := syntax.Format(parsed); !bytes.Equal(res.Source, reformat) {
		t.Errorf("decompiled output is not formatter-idempotent:\n--- GOT ---\n%s\n--- REFORMAT ---\n%s", string(res.Source), string(reformat))
	}

	// Verify IR structural invariants pass.
	if irDiags := ir.VerifyIR(res.IR); diag.HasErrors(irDiags) {
		t.Errorf("ir.VerifyIR failed: %v", irDiags)
	}

	// Verify exact DecompileStats (dns_lookup_family is lifted as a Tier-2 schema-native field).
	wantStats := DecompileStats{
		Tier1Nodes:    20,
		Tier2Nodes:    2,
		Tier3Nodes:    1,
		UnknownFields: 0,
	}
	if res.Stats != wantStats {
		t.Errorf("Stats = %+v, want %+v", res.Stats, wantStats)
	}

	// Verify exactly 1 warning: W4003 at the AuditConfig unregistered Any path.
	wantPath := "static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config"
	if len(diags) != 1 {
		t.Fatalf("len(diags) = %d (%v), want 1 W4003 warning", len(diags), diags)
	}
	if diags[0].Code != CodeUnregisteredJSONAny || diags[0].Severity != diag.SeverityWarning {
		t.Errorf("diag[0] = %+v, want W4003 warning", diags[0])
	}
	if diags[0].ProtoPath != wantPath {
		t.Errorf("diag[0].ProtoPath = %q, want %q", diags[0].ProtoPath, wantPath)
	}
}

func TestDecompileGatewayNoSugar(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases")
	yamlBytes, err := os.ReadFile(filepath.Join(corpusDir, "gateway.yaml"))
	if err != nil {
		t.Fatalf("read gateway.yaml: %v", err)
	}

	opts := DefaultDecompileOptions()
	opts.NoSugar = true

	res, diags := Decompile(context.Background(), yamlBytes, opts)
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected error diagnostics: %v", diags)
	}
	if res == nil {
		t.Fatal("expected non-nil result")
	}

	if res.Stats.Tier1Nodes != 0 {
		t.Errorf("Tier1Nodes = %d, want 0 in NoSugar mode", res.Stats.Tier1Nodes)
	}
	if res.Stats.Tier2Nodes == 0 {
		t.Errorf("expected Tier2Nodes > 0 in NoSugar mode")
	}
	if !hasDiagCode(diags, CodeNoSugarActive) {
		t.Errorf("expected %s diagnostic, got %v", CodeNoSugarActive, diags)
	}
	if !hasDiagCode(diags, CodeUnregisteredJSONAny) {
		t.Errorf("expected %s diagnostic for AuditConfig, got %v", CodeUnregisteredJSONAny, diags)
	}

	src := string(res.Source)
	if !strings.Contains(src, `typed "envoy.config.bootstrap.v3.Bootstrap"`) {
		t.Errorf("expected top-level typed Bootstrap block in NoSugar output:\n%s", src)
	}
	if !strings.Contains(src, `any audit.AuditConfig`) {
		t.Errorf("expected inline any block in NoSugar output:\n%s", src)
	}

	// Must parse cleanly under LL(1) parser (validating InlineBlockExpr syntax) and verify IR.
	if _, pDiags := syntax.Parse("nosugar.ell", res.Source); diag.HasErrors(pDiags) {
		t.Fatalf("NoSugar output failed syntax.Parse: %v\n%s", pDiags, src)
	}
	if irDiags := ir.VerifyIR(res.IR); diag.HasErrors(irDiags) {
		t.Fatalf("NoSugar IR failed VerifyIR: %v", irDiags)
	}
}

func TestDecompileAllWireFormats(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	tests := []struct {
		name       string
		format     schema.WireFormat
		wantFormat schema.WireFormat
		input      string
		wantSubstr []string
	}{
		{
			name:       "bootstrap-json",
			format:     schema.FormatAuto,
			wantFormat: schema.FormatBootstrapJSON,
			input:      `{"node":{"id":"n1","cluster":"c1"}}`,
			wantSubstr: []string{`bootstrap {`, `id      = "n1"`, `cluster = "c1"`},
		},
		{
			name:       "resource-yaml multi-doc",
			format:     schema.FormatAuto,
			wantFormat: schema.FormatResourceYAML,
			input: `
"@type": type.googleapis.com/envoy.config.cluster.v3.Cluster
name: svc_a
type: STRICT_DNS
connect_timeout: 1s
---
"@type": type.googleapis.com/envoy.config.route.v3.RouteConfiguration
name: routes_a
virtual_hosts:
  - name: vh1
    domains: ["*"]
`,
			wantSubstr: []string{`cluster "svc_a"`, `route_config "routes_a"`, `virtual_host "vh1"`},
		},
		{
			name:       "resource-json array",
			format:     schema.FormatAuto,
			wantFormat: schema.FormatResourceJSON,
			input: `[
				{"@type":"type.googleapis.com/envoy.config.cluster.v3.Cluster","name":"c1","type":"STATIC","connect_timeout":"2s"},
				{"@type":"type.googleapis.com/envoy.config.endpoint.v3.ClusterLoadAssignment","cluster_name":"c1"}
			]`,
			wantSubstr: []string{`cluster "c1"`, `endpoints "c1"`},
		},
		{
			name:       "xds-snapshot-yaml",
			format:     schema.FormatAuto,
			wantFormat: schema.FormatXDSSnapshotYAML,
			input: `
clusters:
  - name: snap_c
    type: STATIC
    connect_timeout: 5s
secrets:
  - name: snap_s
    generic_secret:
      secret:
        inline_string: token123
`,
			wantSubstr: []string{`cluster "snap_c"`, `secret "snap_s"`, `generic_secret = inline("token123")`},
		},
		{
			name:       "xds-snapshot-json",
			format:     schema.FormatAuto,
			wantFormat: schema.FormatXDSSnapshotJSON,
			input:      `{"routes":[{"name":"r1","virtual_hosts":[{"name":"v1","domains":["example.com"]}]}]}`,
			wantSubstr: []string{`route_config "r1"`, `virtual_host "v1"`},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultDecompileOptions()
			opts.Registry = reg
			opts.Format = tc.format

			res, diags := Decompile(context.Background(), []byte(tc.input), opts)
			if diag.HasErrors(diags) {
				t.Fatalf("unexpected errors: %v", diags)
			}
			if res.DetectedFormat != tc.wantFormat {
				t.Errorf("DetectedFormat = %q, want %q", res.DetectedFormat, tc.wantFormat)
			}
			if _, pDiags := syntax.Parse(tc.name+".ell", res.Source); diag.HasErrors(pDiags) {
				t.Fatalf("syntax.Parse failed: %v\n%s", pDiags, string(res.Source))
			}
			if irDiags := ir.VerifyIR(res.IR); diag.HasErrors(irDiags) {
				t.Fatalf("VerifyIR failed: %v", irDiags)
			}
			out := string(res.Source)
			for _, sub := range tc.wantSubstr {
				if !strings.Contains(out, sub) {
					t.Errorf("output missing %q:\n%s", sub, out)
				}
			}
		})
	}
}

func hasDiagCode(diags []diag.Diagnostic, code string) bool {
	for _, d := range diags {
		if d.Code == code {
			return true
		}
	}
	return false
}
