package equiv_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
)

func loadGatewayYAML(t *testing.T) []byte {
	t.Helper()
	p := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases", "gateway.yaml")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", p, err)
	}
	return raw
}

// reverseJSONObjectKeys recursively rewrites JSON object keys in reverse
// alphabetical order (while preserving array order and number tokens) to prove
// CompareSerialized is insensitive to JSON/YAML object & map key ordering.
func reverseJSONObjectKeys(t *testing.T, data []byte) []byte {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	var buf bytes.Buffer
	writeReversedJSON(&buf, v)
	return buf.Bytes()
}

func writeReversedJSON(buf *bytes.Buffer, v any) {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.Number:
		buf.WriteString(x.String())
	case string:
		b, _ := json.Marshal(x)
		buf.Write(b)
	case []any:
		buf.WriteByte('[')
		for i, el := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeReversedJSON(buf, el)
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		// Sort descending (opposite of canonical ascending order) — except keep "@type"
		// anywhere in the object to ensure protojson/schema handles reordered "@type"!
		for i := 0; i < len(keys); i++ {
			for j := i + 1; j < len(keys); j++ {
				if keys[i] < keys[j] {
					keys[i], keys[j] = keys[j], keys[i]
				}
			}
		}
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			buf.Write(kb)
			buf.WriteByte(':')
			writeReversedJSON(buf, x[k])
		}
		buf.WriteByte('}')
	}
}

func TestCompareSerializedGatewayYAMLVsReorderedJSON(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	gatewayYAML := loadGatewayYAML(t)
	envs, _, decDiags := schema.DecodeWire(gatewayYAML, schema.FormatBootstrapYAML, reg, schema.DefaultDecodeOptions())
	if diag.HasErrors(decDiags) {
		t.Fatalf("DecodeWire(gateway.yaml) errors: %+v", decDiags)
	}
	gatewayJSON, err := schema.EncodeWire(envs, schema.FormatBootstrapJSON, reg)
	if err != nil {
		t.Fatalf("EncodeWire(BootstrapJSON): %v", err)
	}
	reorderedJSON := reverseJSONObjectKeys(t, gatewayJSON)

	// YAML vs reordered JSON must be semantically equivalent!
	rep, err := equiv.CompareSerialized(gatewayYAML, schema.FormatBootstrapYAML, reorderedJSON, schema.FormatBootstrapJSON, opts)
	if err != nil {
		t.Fatalf("CompareSerialized: %v", err)
	}
	if !rep.Equivalent || len(rep.Differences) != 0 {
		t.Fatalf("expected gateway.yaml ≡ reordered gateway.json, got %+v", rep)
	}
	if rep.Summary != "equivalent: 1 envelope compared, 0 differences" {
		t.Errorf("unexpected summary: %q", rep.Summary)
	}

	// Verify Proposal 06 §4.3 exact regression scenario:
	//   1) Reorder http_filters [buffer, audit, router] -> [router, buffer, audit]
	//   2) Drop max_connections = 0 wrapper to nil
	origEnvs, _, _ := schema.DecodeWire(gatewayYAML, schema.FormatBootstrapYAML, reg, schema.DefaultDecodeOptions())
	brokenEnvs, _, _ := schema.DecodeWire(gatewayYAML, schema.FormatBootstrapYAML, reg, schema.DefaultDecodeOptions())

	boot := brokenEnvs[0].Message.(*bootstrapv3.Bootstrap)
	boot.StaticResources.Clusters[0].CircuitBreakers.Thresholds[0].MaxConnections = nil

	hcmAny := boot.StaticResources.Listeners[0].FilterChains[0].Filters[0].GetTypedConfig()
	var hcm hcmv3.HttpConnectionManager
	if err := anypb.UnmarshalTo(hcmAny, &hcm, proto.UnmarshalOptions{}); err != nil {
		t.Fatalf("UnmarshalTo HCM: %v", err)
	}
	// [buffer(0), audit(1), router(2)] -> [router(0), buffer(1), audit(2)]
	hcm.HttpFilters = []*hcmv3.HttpFilter{hcm.HttpFilters[2], hcm.HttpFilters[0], hcm.HttpFilters[1]}
	repacked, err := anypb.New(&hcm)
	if err != nil {
		t.Fatalf("anypb.New HCM: %v", err)
	}
	boot.StaticResources.Listeners[0].FilterChains[0].Filters[0].GetTypedConfig().Value = repacked.Value
	// Update overlay path from http_filters[1] to http_filters[2].
	brokenEnvs[0].UnregisteredAnys[0].ProtoPath = strings.Replace(
		brokenEnvs[0].UnregisteredAnys[0].ProtoPath,
		"http_filters[1]",
		"http_filters[2]",
		1,
	)

	rep, err = equiv.CompareEnvelopes(origEnvs, brokenEnvs, opts)
	if err != nil {
		t.Fatalf("CompareEnvelopes regression: %v", err)
	}
	if rep.Equivalent || len(rep.Differences) != 2 {
		t.Fatalf("expected 2 diffs matching Proposal 06 §4.3, got %+v", rep)
	}
	d0, d1 := rep.Differences[0], rep.Differences[1]
	if d0.Path != "static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters" ||
		d0.Kind != equiv.DiffOrderChanged ||
		d0.Left != "[0:envoy.filters.http.buffer, 1:acme.filters.http.audit, 2:envoy.filters.http.router]" ||
		d0.Right != "[0:envoy.filters.http.router, 1:envoy.filters.http.buffer, 2:acme.filters.http.audit]" {
		t.Errorf("diff[0] mismatch: %+v", d0)
	}
	if d1.Path != "static_resources.clusters[0].circuit_breakers.thresholds[0].max_connections" ||
		d1.Kind != equiv.DiffMissingRight ||
		d1.Left != "0" || d1.Right != "<unset>" {
		t.Errorf("diff[1] mismatch: %+v", d1)
	}
	if rep.Summary != "not equivalent: 2 differences (1 order_changed, 1 missing_right)" {
		t.Errorf("summary mismatch: %q", rep.Summary)
	}

	// Verify JSON serialization matches Proposal 06 §4.3 schema ("severity": "error", "diagnostics": []).
	jsonBytes, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json.Marshal(report): %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(jsonBytes, &parsed); err != nil {
		t.Fatalf("json.Unmarshal(report): %v", err)
	}
	if parsed["equivalent"] != false {
		t.Errorf("expected JSON equivalent=false, got %v", parsed["equivalent"])
	}
	diagsArr, ok := parsed["diagnostics"].([]any)
	if !ok || len(diagsArr) != 0 {
		t.Errorf("expected JSON diagnostics=[], got %#v", parsed["diagnostics"])
	}
	diffsArr := parsed["differences"].([]any)
	firstDiff := diffsArr[0].(map[string]any)
	if firstDiff["severity"] != "error" {
		t.Errorf("expected JSON severity=\"error\", got %#v", firstDiff["severity"])
	}
}

func TestCompareSerializedMutationsAndErrorCodes(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	gatewayYAML := loadGatewayYAML(t)

	// Semantic mutation on YAML string: flip sample_rate 100 -> 200 inside unregistered AuditConfig.
	mutatedYAML := bytes.Replace(gatewayYAML, []byte("sample_rate: 100"), []byte("sample_rate: 200"), 1)
	rep, err := equiv.CompareSerialized(gatewayYAML, schema.FormatBootstrapYAML, mutatedYAML, schema.FormatBootstrapYAML, opts)
	if err != nil {
		t.Fatalf("CompareSerialized mutated: %v", err)
	}
	if rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected 1 diff for sample_rate mutation, got %+v", rep)
	}
	wantPath := "static_resources.listeners[0].filter_chains[0].filters[0].typed_config.http_filters[1].typed_config.sample_rate"
	if rep.Differences[0].Path != wantPath || rep.Differences[0].Kind != equiv.DiffValueChanged {
		t.Errorf("unexpected diff: %+v", rep.Differences[0])
	}

	// E6000: nil Registry.
	_, err = equiv.CompareEnvelopes(nil, nil, equiv.CompareOptions{})
	assertEquivErrCode(t, err, "E6000")
	_, err = equiv.CompareSerialized(gatewayYAML, schema.FormatBootstrapYAML, gatewayYAML, schema.FormatBootstrapYAML, equiv.CompareOptions{})
	assertEquivErrCode(t, err, "E6000")

	// E6001: left decode failure; E6002: right decode failure.
	_, err = equiv.CompareSerialized([]byte("{bad json"), schema.FormatBootstrapJSON, gatewayYAML, schema.FormatBootstrapYAML, opts)
	assertEquivErrCode(t, err, "E6001")
	_, err = equiv.CompareSerialized(gatewayYAML, schema.FormatBootstrapYAML, []byte("{bad json"), schema.FormatBootstrapJSON, opts)
	assertEquivErrCode(t, err, "E6002")

	// E6009: Max recursion depth (128) guard on deeply nested Struct and JSON overlay.
	deepStruct := buildDeepStruct(140)
	_, err = equiv.CompareProtos([]proto.Message{deepStruct}, []proto.Message{deepStruct}, opts)
	assertEquivErrCode(t, err, "E6009")

	deepJSON := strings.Repeat(`{"a":`, 140) + `1` + strings.Repeat(`}`, 140)
	deepOvl := &schema.XDSMessage{
		Message: &anypb.Any{TypeUrl: "type.googleapis.com/acme.v1.Deep"},
		UnregisteredAnys: []schema.UnregisteredAnyOverlay{
			{ProtoPath: "", TypeURL: "type.googleapis.com/acme.v1.Deep", RawJSON: []byte(deepJSON)},
		},
	}
	_, err = equiv.CompareEnvelopes([]*schema.XDSMessage{deepOvl}, []*schema.XDSMessage{deepOvl}, opts)
	assertEquivErrCode(t, err, "E6009")
}

func buildDeepStruct(depth int) *structpb.Struct {
	cur := &structpb.Struct{Fields: map[string]*structpb.Value{"leaf": structpb.NewNumberValue(1)}}
	for i := 0; i < depth; i++ {
		cur = &structpb.Struct{Fields: map[string]*structpb.Value{"n": structpb.NewStructValue(cur)}}
	}
	return cur
}
