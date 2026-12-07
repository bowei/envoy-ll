package schema

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	udpatypev1 "github.com/cncf/xds/go/udpa/type/v1"
	xdstypev3 "github.com/cncf/xds/go/xds/type/v3"
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func hasDiagCode(diags []diag.Diagnostic, code string) bool {
	for _, d := range diags {
		if d.Code == code {
			return true
		}
	}
	return false
}

func TestGatewayYAMLRoundTrip(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	gatewayPath := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases", "gateway.yaml")
	rawYAML, err := os.ReadFile(gatewayPath)
	if err != nil {
		t.Fatalf("read gateway.yaml: %v", err)
	}

	// Step 1: DecodeWire with FormatAuto.
	envs1, detected, diags1 := DecodeWire(rawYAML, FormatAuto, reg, DefaultDecodeOptions())
	if diag.HasErrors(diags1) {
		t.Fatalf("DecodeWire(gateway.yaml) errors: %v", diags1)
	}
	if detected != FormatBootstrapYAML {
		t.Fatalf("detected format = %q, want %q", detected, FormatBootstrapYAML)
	}
	if len(envs1) != 1 {
		t.Fatalf("len(envs1) = %d, want 1", len(envs1))
	}
	if !hasDiagCode(diags1, "W2003") {
		t.Fatalf("expected W2003 warning for unregistered AuditConfig, got %v", diags1)
	}

	// Verify exact UnregisteredAnyOverlay path & payload.
	const wantPath = "static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config"
	if len(envs1[0].UnregisteredAnys) != 1 {
		t.Fatalf("len(UnregisteredAnys) = %d, want 1", len(envs1[0].UnregisteredAnys))
	}
	ov := envs1[0].UnregisteredAnys[0]
	if ov.ProtoPath != wantPath {
		t.Errorf("overlay ProtoPath = %q, want %q", ov.ProtoPath, wantPath)
	}
	if ov.TypeURL != "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig" {
		t.Errorf("overlay TypeURL = %q", ov.TypeURL)
	}
	if string(ov.RawJSON) != `{"mode":"STRICT","sample_rate":100}` {
		t.Errorf("overlay RawJSON = %s", string(ov.RawJSON))
	}

	// Verify caller's XDSMessage is NOT mutated by EncodeWire.
	origBeforeEncode := proto.Clone(envs1[0].Message)

	// Step 2: EncodeWire -> YAML and JSON.
	for _, outFmt := range []WireFormat{FormatBootstrapYAML, FormatBootstrapJSON} {
		encoded, err := EncodeWire(envs1, outFmt, reg)
		if err != nil {
			t.Fatalf("EncodeWire(%s) failed: %v", outFmt, err)
		}
		if !proto.Equal(origBeforeEncode, envs1[0].Message) {
			t.Fatalf("EncodeWire(%s) mutated caller's XDSMessage.Message!", outFmt)
		}
		if !strings.Contains(string(encoded), "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig") {
			t.Errorf("EncodeWire(%s) missing AuditConfig @type:\n%s", outFmt, string(encoded))
		}
		if !strings.Contains(string(encoded), "use_remote_address") {
			t.Errorf("EncodeWire(%s) missing snake_case use_remote_address", outFmt)
		}

		// Step 3: DecodeWire again and verify exact equivalence.
		envs2, det2, diags2 := DecodeWire(encoded, FormatAuto, reg, DefaultDecodeOptions())
		if diag.HasErrors(diags2) {
			t.Fatalf("DecodeWire(re-encoded %s) errors: %v\nencoded:\n%s", outFmt, diags2, string(encoded))
		}
		if det2 != outFmt {
			t.Errorf("re-decoded format = %q, want %q", det2, outFmt)
		}
		if len(envs2) != 1 {
			t.Fatalf("len(envs2) = %d, want 1", len(envs2))
		}
		if !proto.Equal(envs1[0].Message, envs2[0].Message) {
			t.Errorf("round-trip proto mismatch for %s", outFmt)
		}
		if len(envs2[0].UnregisteredAnys) != 1 ||
			envs2[0].UnregisteredAnys[0].ProtoPath != ov.ProtoPath ||
			envs2[0].UnregisteredAnys[0].TypeURL != ov.TypeURL ||
			string(envs2[0].UnregisteredAnys[0].RawJSON) != string(ov.RawJSON) {
			t.Errorf("round-trip overlay mismatch for %s: got %+v, want %+v", outFmt, envs2[0].UnregisteredAnys, envs1[0].UnregisteredAnys)
		}
	}

	// Step 4: With dynamic AuditConfig descriptor loaded, DecodeWire resolves
	// AuditConfig natively with ZERO UnregisteredAnys!
	regWithAudit, err := NewRegistry(RegistryOptions{
		AdditionalFiles: []*descriptorpb.FileDescriptorSet{buildAuditDescriptorSet(true)},
	})
	if err != nil {
		t.Fatalf("NewRegistry with audit: %v", err)
	}
	envsTyped, _, diagsTyped := DecodeWire(rawYAML, FormatBootstrapYAML, regWithAudit, DefaultDecodeOptions())
	if diag.HasErrors(diagsTyped) {
		t.Fatalf("DecodeWire with AuditConfig descriptor errors: %v", diagsTyped)
	}
	if len(envsTyped[0].UnregisteredAnys) != 0 {
		t.Fatalf("expected 0 UnregisteredAnys with AuditConfig loaded, got %+v", envsTyped[0].UnregisteredAnys)
	}
}

func TestMultipleSiblingAndMapUnregisteredAnys(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	input := `
static_resources:
  listeners:
    - name: multi_any
      address:
        socket_address:
          address: 127.0.0.1
          port_value: 8080
      filter_chains:
        - filters:
            - name: envoy.filters.network.http_connection_manager
              typed_config:
                "@type": type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager
                stat_prefix: test
                route_config:
                  name: r1
                  virtual_hosts:
                    - name: vh1
                      domains: ["*"]
                      typed_per_filter_config:
                        acme.filters.http.audit:
                          "@type": type.googleapis.com/acme.filters.http.audit.v1.PerRouteAudit
                          disabled: true
                      routes:
                        - match: { prefix: "/" }
                          direct_response: { status: 200 }
                http_filters:
                  - name: acme.audit.one
                    typed_config:
                      "@type": type.googleapis.com/acme.filters.http.audit.v1.AuditOne
                      alpha: 1
                  - name: acme.audit.two
                    typed_config:
                      "@type": type.googleapis.com/acme.filters.http.audit.v1.AuditTwo
                      beta: "two"
                  - name: envoy.filters.http.router
                    typed_config:
                      "@type": type.googleapis.com/envoy.extensions.filters.http.router.v3.Router
`
	envs, _, diags := DecodeWire([]byte(input), FormatBootstrapYAML, reg, DefaultDecodeOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("DecodeWire errors: %v", diags)
	}
	if len(envs[0].UnregisteredAnys) != 3 {
		t.Fatalf("expected 3 overlays (2 sibling http_filters + 1 map entry), got %d: %+v", len(envs[0].UnregisteredAnys), envs[0].UnregisteredAnys)
	}

	// Verify map key path contains exact JSON-quoted dotted key.
	foundMap := false
	for _, ov := range envs[0].UnregisteredAnys {
		if strings.Contains(ov.ProtoPath, `typed_per_filter_config["acme.filters.http.audit"]`) {
			foundMap = true
		}
	}
	if !foundMap {
		t.Errorf("expected canonical quoted map key path, got %+v", envs[0].UnregisteredAnys)
	}

	encoded, err := EncodeWire(envs, FormatBootstrapYAML, reg)
	if err != nil {
		t.Fatalf("EncodeWire: %v", err)
	}
	envs2, _, diags2 := DecodeWire(encoded, FormatBootstrapYAML, reg, DefaultDecodeOptions())
	if diag.HasErrors(diags2) {
		t.Fatalf("re-DecodeWire errors: %v", diags2)
	}
	if !proto.Equal(envs[0].Message, envs2[0].Message) {
		t.Errorf("proto mismatch after multi-Any round-trip")
	}
	if len(envs2[0].UnregisteredAnys) != 3 {
		t.Errorf("expected 3 overlays after round-trip, got %d", len(envs2[0].UnregisteredAnys))
	}
}

func TestTypedStructAndStructWithLiteralAtTypeKey(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	input := `
node:
  id: n1
  metadata:
    "@type": "type.googleapis.com/fake.should.not.be.extracted"
    nested:
      "@type": "also.literal.struct.key"
static_resources:
  listeners:
    - name: l_ts
      address:
        socket_address:
          address: 127.0.0.1
          port_value: 8081
      filter_chains:
        - filters:
            - name: envoy.filters.network.http_connection_manager
              typed_config:
                "@type": type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager
                stat_prefix: ts_test
                http_filters:
                  - name: custom.typed_struct_v3
                    typed_config:
                      "@type": type.googleapis.com/xds.type.v3.TypedStruct
                      type_url: type.googleapis.com/my.custom.V3Config
                      value:
                        "@type": "literal-key-inside-typed-struct-v3"
                        enabled: true
                  - name: custom.typed_struct_udpa_v1
                    typed_config:
                      "@type": type.googleapis.com/udpa.type.v1.TypedStruct
                      type_url: type.googleapis.com/my.custom.UdpaV1Config
                      value:
                        "@type": "literal-key-inside-udpa-v1"
                        count: 42
                  - name: envoy.filters.http.router
                    typed_config:
                      "@type": type.googleapis.com/envoy.extensions.filters.http.router.v3.Router
`

	envs, _, diags := DecodeWire([]byte(input), FormatBootstrapYAML, reg, DefaultDecodeOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("DecodeWire errors: %v", diags)
	}
	if len(envs[0].UnregisteredAnys) != 0 {
		t.Fatalf("TypedStruct and Struct literal @type MUST NOT produce UnregisteredAnys, got: %+v", envs[0].UnregisteredAnys)
	}

	boot := envs[0].Message.(*bootstrapv3.Bootstrap)
	if got := boot.Node.Metadata.Fields["@type"].GetStringValue(); got != "type.googleapis.com/fake.should.not.be.extracted" {
		t.Fatalf("Node.metadata[@type] corrupted: %q", got)
	}

	// Verify both TypedStruct v3 and udpa v1 unpacked intact.
	hcmAny := boot.StaticResources.Listeners[0].FilterChains[0].Filters[0].GetTypedConfig()
	var hcm hcmv3.HttpConnectionManager
	if err := hcmAny.UnmarshalTo(&hcm); err != nil {
		t.Fatalf("unmarshal HCM: %v", err)
	}
	var tsV3 xdstypev3.TypedStruct
	if err := hcm.HttpFilters[0].GetTypedConfig().UnmarshalTo(&tsV3); err != nil {
		t.Fatalf("unmarshal xds.type.v3.TypedStruct: %v", err)
	}
	if tsV3.TypeUrl != "type.googleapis.com/my.custom.V3Config" || tsV3.Value.Fields["@type"].GetStringValue() != "literal-key-inside-typed-struct-v3" {
		t.Errorf("TypedStruct v3 mismatch: %+v", &tsV3)
	}

	var tsV1 udpatypev1.TypedStruct
	if err := hcm.HttpFilters[1].GetTypedConfig().UnmarshalTo(&tsV1); err != nil {
		t.Fatalf("unmarshal udpa.type.v1.TypedStruct: %v", err)
	}
	if tsV1.TypeUrl != "type.googleapis.com/my.custom.UdpaV1Config" || tsV1.Value.Fields["@type"].GetStringValue() != "literal-key-inside-udpa-v1" {
		t.Errorf("TypedStruct udpa v1 mismatch: %+v", &tsV1)
	}

	// Round-trip through EncodeWire -> DecodeWire.
	out, err := EncodeWire(envs, FormatBootstrapYAML, reg)
	if err != nil {
		t.Fatalf("EncodeWire: %v", err)
	}
	envs2, _, diags2 := DecodeWire(out, FormatBootstrapYAML, reg, DefaultDecodeOptions())
	if diag.HasErrors(diags2) {
		t.Fatalf("re-DecodeWire: %v", diags2)
	}
	if !proto.Equal(envs[0].Message, envs2[0].Message) {
		t.Errorf("TypedStruct round-trip mismatch")
	}
}

func TestInt64Uint64PrecisionPreservation(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Uses unquoted MaxInt64, MinInt64, and MaxUint64 in YAML — values far
	// beyond float64's 2^53 precision limit — across both protobuf fields AND
	// an unregistered Any overlay.
	input := `
static_resources:
  clusters:
    - name: big_nums
      type: STATIC
      connect_timeout: 1s
      lb_policy: RING_HASH
      ring_hash_lb_config:
        minimum_ring_size: 18446744073709551615
      health_checks:
        - timeout: 1s
          interval: 5s
          unhealthy_threshold: 1
          healthy_threshold: 1
          http_health_check:
            path: /hc
            expected_statuses:
              - start: -9223372036854775808
                end: 9223372036854775807
      upstream_bind_config:
        source_address:
          address: 127.0.0.1
          port_value: 0
        socket_options:
          - level: 1
            name: 2
            int_value: 9223372036854775807
      typed_extension_protocol_options:
        acme.big_numbers:
          "@type": type.googleapis.com/acme.v1.BigNumbers
          max_i64: 9223372036854775807
          min_i64: -9223372036854775808
          max_u64: 18446744073709551615
`

	envs, _, diags := DecodeWire([]byte(input), FormatBootstrapYAML, reg, DefaultDecodeOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("DecodeWire errors: %v", diags)
	}

	boot := envs[0].Message.(*bootstrapv3.Bootstrap)
	cl := boot.StaticResources.Clusters[0]
	if got := cl.GetRingHashLbConfig().GetMinimumRingSize().GetValue(); got != math.MaxUint64 {
		t.Fatalf("minimum_ring_size = %d, want MaxUint64 (%d)", got, uint64(math.MaxUint64))
	}
	rng := cl.HealthChecks[0].GetHttpHealthCheck().ExpectedStatuses[0]
	if rng.Start != math.MinInt64 || rng.End != math.MaxInt64 {
		t.Fatalf("expected_statuses = [%d, %d], want [%d, %d]", rng.Start, rng.End, int64(math.MinInt64), int64(math.MaxInt64))
	}
	if got := cl.UpstreamBindConfig.SocketOptions[0].GetIntValue(); got != math.MaxInt64 {
		t.Fatalf("socket_option int_value = %d, want MaxInt64", got)
	}

	// Verify overlay preserved exact 64-bit tokens without float64 loss.
	if len(envs[0].UnregisteredAnys) != 1 {
		t.Fatalf("expected 1 overlay, got %d", len(envs[0].UnregisteredAnys))
	}
	rawOv := string(envs[0].UnregisteredAnys[0].RawJSON)
	for _, wantTok := range []string{"9223372036854775807", "-9223372036854775808", "18446744073709551615"} {
		if !strings.Contains(rawOv, wantTok) {
			t.Errorf("overlay RawJSON missing exact 64-bit token %s: %s", wantTok, rawOv)
		}
	}

	// Round-trip through both YAML and JSON.
	for _, fmtOut := range []WireFormat{FormatBootstrapYAML, FormatBootstrapJSON} {
		out, err := EncodeWire(envs, fmtOut, reg)
		if err != nil {
			t.Fatalf("EncodeWire(%s): %v", fmtOut, err)
		}
		envs2, _, diags2 := DecodeWire(out, fmtOut, reg, DefaultDecodeOptions())
		if diag.HasErrors(diags2) {
			t.Fatalf("re-DecodeWire(%s): %v\nout:\n%s", fmtOut, diags2, string(out))
		}
		cl2 := envs2[0].Message.(*bootstrapv3.Bootstrap).StaticResources.Clusters[0]
		if cl2.GetRingHashLbConfig().GetMinimumRingSize().GetValue() != math.MaxUint64 {
			t.Errorf("%s lost MaxUint64 precision: got %d", fmtOut, cl2.GetRingHashLbConfig().GetMinimumRingSize().GetValue())
		}
		if cl2.UpstreamBindConfig.SocketOptions[0].GetIntValue() != math.MaxInt64 {
			t.Errorf("%s lost MaxInt64 precision: got %d", fmtOut, cl2.UpstreamBindConfig.SocketOptions[0].GetIntValue())
		}
		if string(envs2[0].UnregisteredAnys[0].RawJSON) != rawOv {
			t.Errorf("%s overlay 64-bit drift: got %s, want %s", fmtOut, string(envs2[0].UnregisteredAnys[0].RawJSON), rawOv)
		}
	}
}

func TestResourceMultiDocAndXDSSnapshotFormats(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	envs := []*XDSMessage{
		{
			Message: &listenerv3.Listener{
				Name: "l1",
				Address: &corev3.Address{
					Address: &corev3.Address_SocketAddress{
						SocketAddress: &corev3.SocketAddress{
							Address:       "0.0.0.0",
							PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 8080},
						},
					},
				},
			},
		},
		{
			Message: &routev3.RouteConfiguration{
				Name: "r1",
				VirtualHosts: []*routev3.VirtualHost{
					{Name: "vh1", Domains: []string{"*"}},
				},
			},
		},
		{
			Message: &clusterv3.Cluster{
				Name:                     "c1",
				PerConnectionBufferLimitBytes: wrapperspb.UInt32(65536),
			},
		},
	}

	// Test resource-yaml (multi-doc with root "@type") and resource-json (array with root "@type").
	for _, fmtOut := range []WireFormat{FormatResourceYAML, FormatResourceJSON} {
		out, err := EncodeWire(envs, fmtOut, reg)
		if err != nil {
			t.Fatalf("EncodeWire(%s): %v", fmtOut, err)
		}
		if !strings.Contains(string(out), `"@type"`) {
			t.Errorf("EncodeWire(%s) must inject root @type:\n%s", fmtOut, string(out))
		}
		decoded, det, diags := DecodeWire(out, FormatAuto, reg, DefaultDecodeOptions())
		if diag.HasErrors(diags) {
			t.Fatalf("DecodeWire(%s) errors: %v\noutput:\n%s", fmtOut, diags, string(out))
		}
		if det != fmtOut {
			t.Errorf("FormatAuto detected %q, want %q", det, fmtOut)
		}
		if len(decoded) != len(envs) {
			t.Fatalf("decoded len = %d, want %d", len(decoded), len(envs))
		}
		for i := range envs {
			if !proto.Equal(envs[i].Message, decoded[i].Message) {
				t.Errorf("%s message[%d] mismatch", fmtOut, i)
			}
		}
	}

	// Test xds-snapshot-yaml and xds-snapshot-json.
	for _, fmtOut := range []WireFormat{FormatXDSSnapshotYAML, FormatXDSSnapshotJSON} {
		out, err := EncodeWire(envs, fmtOut, reg)
		if err != nil {
			t.Fatalf("EncodeWire(%s): %v", fmtOut, err)
		}
		decoded, det, diags := DecodeWire(out, FormatAuto, reg, DefaultDecodeOptions())
		if diag.HasErrors(diags) {
			t.Fatalf("DecodeWire(%s) errors: %v\noutput:\n%s", fmtOut, diags, string(out))
		}
		if det != fmtOut {
			t.Errorf("FormatAuto detected %q, want %q", det, fmtOut)
		}
		if len(decoded) != len(envs) {
			t.Fatalf("decoded len = %d, want %d", len(decoded), len(envs))
		}
		for i := range envs {
			if !proto.Equal(envs[i].Message, decoded[i].Message) {
				t.Errorf("%s message[%d] mismatch", fmtOut, i)
			}
		}
	}
}

func TestYAMLEdgeCasesCamelCaseAnchorsKeysStringsAndErrors(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// 1. camelCase input -> W2001 + canonical snake_case ProtoPath.
	camelInput := `
staticResources:
  listeners:
    - name: camel_l
      listenerFilters:
        - name: acme.custom
          typedConfig:
            "@type": type.googleapis.com/acme.v1.CustomLF
            flag: true
`
	envs, _, diags := DecodeWire([]byte(camelInput), FormatBootstrapYAML, reg, DefaultDecodeOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("camelCase decode errors: %v", diags)
	}
	if !hasDiagCode(diags, "W2001") {
		t.Errorf("expected W2001 warning for camelCase fields, got %v", diags)
	}
	if len(envs[0].UnregisteredAnys) != 1 || envs[0].UnregisteredAnys[0].ProtoPath != "static_resources.listeners[0].listener_filters[0].typed_config" {
		t.Errorf("expected canonical snake_case ProtoPath, got %+v", envs[0].UnregisteredAnys)
	}

	// 2. Valid YAML anchor/alias + merge key "<<" + unquoted timestamp -> W2002 + ambiguous YAML strings.
	anchorAndStrings := `
node: &base_node
  id: 2026-01-01
  cluster: "on"
  locality:
    region: "yes"
    zone: "0123"
    sub_zone: "1.0"
admin:
  profile_path: "false"
`
	envsStr, _, diagsStr := DecodeWire([]byte(anchorAndStrings), FormatBootstrapYAML, reg, DefaultDecodeOptions())
	if diag.HasErrors(diagsStr) {
		t.Fatalf("anchorAndStrings decode errors: %v", diagsStr)
	}
	if !hasDiagCode(diagsStr, "W2002") {
		t.Errorf("expected W2002 warning for unquoted timestamp, got %v", diagsStr)
	}
	boot := envsStr[0].Message.(*bootstrapv3.Bootstrap)
	if boot.Node.Id != "2026-01-01" || boot.Node.Cluster != "on" || boot.Node.Locality.Region != "yes" || boot.Node.Locality.Zone != "0123" || boot.Node.Locality.SubZone != "1.0" {
		t.Fatalf("string fidelity broken: %+v", boot.Node)
	}
	reYAML, err := EncodeWire(envsStr, FormatBootstrapYAML, reg)
	if err != nil {
		t.Fatalf("EncodeWire ambiguous strings: %v", err)
	}
	// Verify ambiguous strings are explicitly double-quoted in YAML output.
	for _, wantQuoted := range []string{`"2026-01-01"`, `"on"`, `"yes"`, `"0123"`, `"1.0"`, `"false"`} {
		if !strings.Contains(string(reYAML), wantQuoted) {
			t.Errorf("expected YAML output to double-quote %s:\n%s", wantQuoted, string(reYAML))
		}
	}

	// 3. Cyclic YAML alias -> E2010.
	cyclicYAML := `
a: &loop
  b: *loop
`
	_, _, cycDiags := DecodeWire([]byte(cyclicYAML), FormatBootstrapYAML, reg, DefaultDecodeOptions())
	if !hasDiagCode(cycDiags, "E2010") {
		t.Errorf("expected E2010 for cyclic YAML alias, got %v", cycDiags)
	}

	// 4. YAML billion-laughs alias bomb -> E2010.
	bombYAML := `
a: &a [1, 1, 1, 1, 1, 1, 1, 1, 1, 1]
b: &b [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a]
c: &c [*b, *b, *b, *b, *b, *b, *b, *b, *b, *b]
d: &d [*c, *c, *c, *c, *c, *c, *c, *c, *c, *c]
e: &e [*d, *d, *d, *d, *d, *d, *d, *d, *d, *d]
f: &f [*e, *e, *e, *e, *e, *e, *e, *e, *e, *e]
g: [*f, *f, *f, *f, *f, *f, *f, *f, *f, *f]
`
	_, _, bombDiags := DecodeWire([]byte(bombYAML), FormatBootstrapYAML, reg, DefaultDecodeOptions())
	if !hasDiagCode(bombDiags, "E2010") {
		t.Errorf("expected E2010 for YAML alias bomb, got %v", bombDiags)
	}

	// 5. Invalid YAML map keys (bool, float, null, non-scalar, duplicate) -> E2011.
	badKeyInputs := []string{
		"true: foo\n",
		"1.5: foo\n",
		"null: foo\n",
		"[1, 2]: foo\n",
		"node:\n  id: a\n  id: b\n",
	}
	for _, bad := range badKeyInputs {
		_, _, d := DecodeWire([]byte(bad), FormatBootstrapYAML, reg, DefaultDecodeOptions())
		if !hasDiagCode(d, "E2011") {
			t.Errorf("input %q: expected E2011, got %v", bad, d)
		}
	}

	// 6. Unknown field on registered Envoy proto -> E2014 (DiscardUnknown: false).
	_, _, unkDiags := DecodeWire([]byte("node:\n  id: ok\n  nonexistent_field: 123\n"), FormatBootstrapYAML, reg, DefaultDecodeOptions())
	if !hasDiagCode(unkDiags, "E2014") {
		t.Errorf("expected E2014 for unknown proto field, got %v", unkDiags)
	}

	// 7. Unrecognized FormatAuto payload -> E2013.
	_, _, autoDiags := DecodeWire([]byte("foo: bar\n"), FormatAuto, reg, DefaultDecodeOptions())
	if !hasDiagCode(autoDiags, "E2013") {
		t.Errorf("expected E2013 for unrecognized FormatAuto payload, got %v", autoDiags)
	}

	// 8. ParseWireFormat & non-output formats -> E2012.
	if _, err := ParseWireFormat("not-a-format"); err == nil {
		t.Fatalf("expected error from ParseWireFormat")
	} else {
		assertSchemaErrorCode(t, err, "E2012")
	}
	if FormatAuto.IsOutputCapable() || FormatConfigDump.IsOutputCapable() {
		t.Errorf("FormatAuto and FormatConfigDump must not be output-capable")
	}
	_, err = EncodeWire(envsStr, FormatAuto, reg)
	assertSchemaErrorCode(t, err, "E2012")
	_, err = EncodeWire(envsStr, FormatConfigDump, reg)
	assertSchemaErrorCode(t, err, "E2012")
}

func TestEncodeWireE2015AnyRawAndE2016OverlayMismatch(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Case 1: Unregistered binary any_raw (Any with non-empty Value bytes and no descriptor)
	// nested inside a registered HttpConnectionManager -> E2015!
	hcm := &hcmv3.HttpConnectionManager{
		StatPrefix: "raw_test",
		HttpFilters: []*hcmv3.HttpFilter{
			{
				Name: "acme.binary.filter",
				ConfigType: &hcmv3.HttpFilter_TypedConfig{
					TypedConfig: &anypb.Any{
						TypeUrl: "type.googleapis.com/acme.binary.v1.OpaqueFilter",
						Value:   []byte{0x08, 0x2a}, // raw wire bytes
					},
				},
			},
		},
	}
	hcmAny, err := anypb.New(hcm)
	if err != nil {
		t.Fatalf("anypb.New(hcm): %v", err)
	}
	boot := &bootstrapv3.Bootstrap{
		StaticResources: &bootstrapv3.Bootstrap_StaticResources{
			Listeners: []*listenerv3.Listener{
				{
					Name: "l_raw",
					FilterChains: []*listenerv3.FilterChain{
						{
							Filters: []*listenerv3.Filter{
								{
									Name: "envoy.filters.network.http_connection_manager",
									ConfigType: &listenerv3.Filter_TypedConfig{
										TypedConfig: hcmAny,
									},
								},
							},
						},
					},
				},
			},
		},
	}

	_, err = EncodeWire([]*XDSMessage{{Message: boot}}, FormatBootstrapYAML, reg)
	assertSchemaErrorCode(t, err, "E2015")
	_, err = EncodeWire([]*XDSMessage{{Message: boot}}, FormatBootstrapJSON, reg)
	assertSchemaErrorCode(t, err, "E2015")

	// Case 2: UnregisteredAnyOverlay mismatch (placeholder has non-empty Value or wrong TypeURL) -> E2016!
	_, err = EncodeWire([]*XDSMessage{
		{
			Message: boot,
			UnregisteredAnys: []UnregisteredAnyOverlay{
				{
					ProtoPath: "static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[0].typed_config",
					TypeURL:   "type.googleapis.com/acme.binary.v1.OpaqueFilter",
					RawJSON:   json.RawMessage(`{"x":1}`),
				},
			},
		},
	}, FormatBootstrapYAML, reg)
	assertSchemaErrorCode(t, err, "E2016")
}
