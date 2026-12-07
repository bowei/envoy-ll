package equiv_test

import (
	"bytes"
	"errors"
	"testing"

	typedstructv3 "github.com/cncf/xds/go/xds/type/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	bufferv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/buffer/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// TestRegisteredAnyNeverComparesRawWireBytes verifies that two registered
// google.protobuf.Any messages with different underlying wire byte ordering
// (where proto.Equal returns false!) compare Equivalent == true.
func TestRegisteredAnyNeverComparesRawWireBytes(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// Construct two semantically identical TypedStruct values, then marshal
	// their inner Struct fields in opposite wire order manually so Any.Value
	// raw bytes strictly differ!
	st1, _ := structpb.NewStruct(map[string]any{"alpha": "1", "beta": "2", "gamma": "3", "delta": "4"})
	ts := &typedstructv3.TypedStruct{
		TypeUrl: "type.googleapis.com/acme.Custom",
		Value:   st1,
	}

	bDet, err := proto.MarshalOptions{Deterministic: true}.Marshal(ts)
	if err != nil {
		t.Fatalf("Marshal deterministic: %v", err)
	}
	// Re-marshal with Deterministic: false until wire bytes differ from bDet.
	var bOther []byte
	for i := 0; i < 64; i++ {
		cand, err := proto.MarshalOptions{Deterministic: false}.Marshal(ts)
		if err != nil {
			t.Fatalf("Marshal nondeterministic: %v", err)
		}
		if !bytes.Equal(cand, bDet) {
			bOther = cand
			break
		}
	}
	if len(bOther) == 0 {
		t.Fatal("failed to produce distinct non-deterministic wire bytes for TypedStruct map")
	}

	anyA := &anypb.Any{TypeUrl: "type.googleapis.com/xds.type.v3.TypedStruct", Value: bDet}
	anyB := &anypb.Any{TypeUrl: "type.googleapis.com/xds.type.v3.TypedStruct", Value: bOther}

	if proto.Equal(anyA, anyB) {
		t.Fatal("precondition failed: expected proto.Equal to return false on differently ordered Any.Value bytes")
	}

	rep, err := equiv.CompareProtos([]proto.Message{anyA}, []proto.Message{anyB}, opts)
	if err != nil {
		t.Fatalf("CompareProtos: %v", err)
	}
	if !rep.Equivalent {
		t.Fatalf("expected Equivalent == true when unpacking registered Any, got diffs: %+v", rep.Differences)
	}
}

func TestTypedStructVsUnregisteredAnyOverlayDistinct(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	st, _ := structpb.NewStruct(map[string]any{"mode": "STRICT"})
	tsAny, err := anypb.New(&typedstructv3.TypedStruct{
		TypeUrl: "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig",
		Value:   st,
	})
	if err != nil {
		t.Fatalf("anypb.New: %v", err)
	}

	left := &schema.XDSMessage{
		Message: &hcmv3.HttpFilter{
			Name:       "acme.filters.http.audit",
			ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: tsAny},
		},
	}
	right := &schema.XDSMessage{
		Message: &hcmv3.HttpFilter{
			Name:       "acme.filters.http.audit",
			ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: &anypb.Any{TypeUrl: "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"}},
		},
		UnregisteredAnys: []schema.UnregisteredAnyOverlay{
			{
				ProtoPath: "typed_config",
				TypeURL:   "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig",
				RawJSON:   []byte(`{"mode":"STRICT"}`),
			},
		},
	}

	rep, err := equiv.CompareEnvelopes([]*schema.XDSMessage{left}, []*schema.XDSMessage{right}, opts)
	if err != nil {
		t.Fatalf("CompareEnvelopes: %v", err)
	}
	if rep.Equivalent || len(rep.Differences) != 1 || rep.Differences[0].Kind != equiv.DiffTypeChanged {
		t.Fatalf("expected DiffTypeChanged between TypedStruct and UnregisteredAnyOverlay, got %+v", rep)
	}
}

func TestUnregisteredAnyOverlayBigRatAndJSONAST(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	makeFilterEnv := func(rawJSON string) *schema.XDSMessage {
		return &schema.XDSMessage{
			Message: &hcmv3.HttpFilter{
				Name: "acme.audit",
				ConfigType: &hcmv3.HttpFilter_TypedConfig{
					TypedConfig: &anypb.Any{TypeUrl: "type.googleapis.com/acme.audit.v1.Config"},
				},
			},
			UnregisteredAnys: []schema.UnregisteredAnyOverlay{
				{
					ProtoPath: "typed_config",
					TypeURL:   "type.googleapis.com/acme.audit.v1.Config",
					RawJSON:   []byte(rawJSON),
				},
			},
		}
	}

	// 1. Key order insensitivity + big.Rat exact equality (100 == 100.0 == 1e2).
	a := makeFilterEnv(`{"b":100,"a":"ok","c":1e2,"nested":{"y":true,"x":null}}`)
	b := makeFilterEnv(`{"nested":{"x":null,"y":true},"c":100.0,"a":"ok","b":1e2}`)
	rep, err := equiv.CompareEnvelopes([]*schema.XDSMessage{a}, []*schema.XDSMessage{b}, opts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected JSON overlay equivalence, rep=%+v err=%v", rep, err)
	}

	// 2. Full 64-bit integer precision beyond float64 53-bit mantissa (9007199254740993 != 9007199254740992).
	i64a := makeFilterEnv(`{"big_id":9007199254740993}`)
	i64b := makeFilterEnv(`{"big_id":9007199254740992}`)
	rep, err = equiv.CompareEnvelopes([]*schema.XDSMessage{i64a}, []*schema.XDSMessage{i64b}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected 64-bit integer difference via big.Rat, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Path != "typed_config.big_id" || rep.Differences[0].Kind != equiv.DiffValueChanged {
		t.Errorf("unexpected diff: %+v", rep.Differences[0])
	}

	// 3. String "100" vs number 100 -> DiffTypeChanged.
	strNum := makeFilterEnv(`{"rate":"100"}`)
	numNum := makeFilterEnv(`{"rate":100}`)
	rep, err = equiv.CompareEnvelopes([]*schema.XDSMessage{strNum}, []*schema.XDSMessage{numNum}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 || rep.Differences[0].Kind != equiv.DiffTypeChanged {
		t.Fatalf("expected DiffTypeChanged for string vs number, rep=%+v err=%v", rep, err)
	}

	// 4. JSON array permutation detection -> DiffOrderChanged.
	arr1 := makeFilterEnv(`{"items":[{"name":"first"},{"name":"second"}]}`)
	arr2 := makeFilterEnv(`{"items":[{"name":"second"},{"name":"first"}]}`)
	rep, err = equiv.CompareEnvelopes([]*schema.XDSMessage{arr1}, []*schema.XDSMessage{arr2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 || rep.Differences[0].Kind != equiv.DiffOrderChanged {
		t.Fatalf("expected DiffOrderChanged for JSON array permutation, rep=%+v err=%v", rep, err)
	}

	// 5. Dotted JSON key formats cleanly with bracket quotes.
	dot1 := makeFilterEnv(`{"a.b":1}`)
	dot2 := makeFilterEnv(`{}`)
	rep, err = equiv.CompareEnvelopes([]*schema.XDSMessage{dot1}, []*schema.XDSMessage{dot2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 || rep.Differences[0].Path != `typed_config["a.b"]` {
		t.Fatalf("expected quoted path for dotted JSON key, rep=%+v err=%v", rep, err)
	}

	// 6. Malformed JSON overlay -> fatal E6007.
	badJSON := makeFilterEnv(`{not valid json}`)
	_, err = equiv.CompareEnvelopes([]*schema.XDSMessage{a}, []*schema.XDSMessage{badJSON}, opts)
	assertEquivErrCode(t, err, "E6007")

	// 7. Non-object JSON overlay -> fatal E6007.
	arrRoot := makeFilterEnv(`[1, 2, 3]`)
	_, err = equiv.CompareEnvelopes([]*schema.XDSMessage{a}, []*schema.XDSMessage{arrRoot}, opts)
	assertEquivErrCode(t, err, "E6007")
}

func TestMultiEnvelopeOverlayLookupAndOrphanedE6004(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// Two envelopes where envelope [1] carries an UnregisteredAnyOverlay with
	// envelope-relative ProtoPath (no "[1]." prefix). Must NOT false-trigger E6004!
	bufAny, _ := anypb.New(&bufferv3.Buffer{MaxRequestBytes: wrapperspb.UInt32(1024)})
	env0 := &schema.XDSMessage{
		Message: &listenerv3.Listener{Name: "l0"},
	}
	env1Left := &schema.XDSMessage{
		Message: &hcmv3.HttpConnectionManager{
			StatPrefix: "hcm1",
			HttpFilters: []*hcmv3.HttpFilter{
				{Name: "buf", ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: bufAny}},
				{Name: "acme", ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: &anypb.Any{TypeUrl: "type.googleapis.com/acme.v1.Ext"}}},
			},
		},
		UnregisteredAnys: []schema.UnregisteredAnyOverlay{
			{
				ProtoPath: "http_filters[1].typed_config",
				TypeURL:   "type.googleapis.com/acme.v1.Ext",
				RawJSON:   []byte(`{"k":1}`),
			},
		},
	}
	env1Right := &schema.XDSMessage{
		Message: proto.Clone(env1Left.Message),
		UnregisteredAnys: []schema.UnregisteredAnyOverlay{
			{
				ProtoPath: "http_filters[1].typed_config",
				TypeURL:   "type.googleapis.com/acme.v1.Ext",
				RawJSON:   []byte(`{"k":2}`),
			},
		},
	}

	rep, err := equiv.CompareEnvelopes([]*schema.XDSMessage{env0, env1Left}, []*schema.XDSMessage{env0, env1Right}, opts)
	if err != nil {
		t.Fatalf("multi-envelope comparison failed unexpectedly: %v", err)
	}
	if rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected 1 diff in envelope [1], got %+v", rep)
	}
	wantDisplayPath := "[1].http_filters[1].typed_config.k"
	if rep.Differences[0].Path != wantDisplayPath {
		t.Errorf("got displayPath=%q, want %q", rep.Differences[0].Path, wantDisplayPath)
	}

	// Valid overlay inside a one-sided missing subtree must NOT trigger E6004.
	envEmptyFilters := &schema.XDSMessage{
		Message: &hcmv3.HttpConnectionManager{StatPrefix: "hcm1"},
	}
	rep, err = equiv.CompareEnvelopes([]*schema.XDSMessage{env1Left}, []*schema.XDSMessage{envEmptyFilters}, opts)
	if err != nil {
		t.Fatalf("valid overlay in one-sided subtree should not error, got: %v", err)
	}
	if rep.Equivalent {
		t.Fatal("expected non-equivalent when right has empty http_filters")
	}

	// Orphaned overlay (path does not match any Any in Message) -> fatal E6004!
	orphan := &schema.XDSMessage{
		Message: &hcmv3.HttpConnectionManager{StatPrefix: "hcm1"},
		UnregisteredAnys: []schema.UnregisteredAnyOverlay{
			{
				ProtoPath: "http_filters[9].typed_config",
				TypeURL:   "type.googleapis.com/acme.v1.Ghost",
				RawJSON:   []byte(`{"ghost":true}`),
			},
		},
	}
	_, err = equiv.CompareEnvelopes([]*schema.XDSMessage{env0, orphan}, []*schema.XDSMessage{env0, envEmptyFilters}, opts)
	ee := assertEquivErrCode(t, err, "E6004")
	if ee.Diag.ProtoPath != "[1].http_filters[9].typed_config" {
		t.Errorf("expected multi-envelope displayPath in E6004, got %q", ee.Diag.ProtoPath)
	}
}

func TestAnyRawBinaryW6003AndMixedW6004AndDescriptorSetPromotion(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// Encode wire bytes for a custom unregistered message:
	//   message AuditConfig { string mode = 1; int64 sample_rate = 2; }
	var wireBytesA []byte
	wireBytesA = protowire.AppendTag(wireBytesA, 1, protowire.BytesType)
	wireBytesA = protowire.AppendString(wireBytesA, "STRICT")
	wireBytesA = protowire.AppendTag(wireBytesA, 2, protowire.VarintType)
	wireBytesA = protowire.AppendVarint(wireBytesA, 100)

	// Same logical fields, reversed wire tag order!
	var wireBytesB []byte
	wireBytesB = protowire.AppendTag(wireBytesB, 2, protowire.VarintType)
	wireBytesB = protowire.AppendVarint(wireBytesB, 100)
	wireBytesB = protowire.AppendTag(wireBytesB, 1, protowire.BytesType)
	wireBytesB = protowire.AppendString(wireBytesB, "STRICT")

	typeURL := "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"

	envRawA := &schema.XDSMessage{
		Message: &hcmv3.HttpFilter{
			Name:       "acme.audit",
			ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: &anypb.Any{TypeUrl: typeURL, Value: wireBytesA}},
		},
	}
	envRawB := &schema.XDSMessage{
		Message: &hcmv3.HttpFilter{
			Name:       "acme.audit",
			ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: &anypb.Any{TypeUrl: typeURL, Value: wireBytesB}},
		},
	}
	envJSON := &schema.XDSMessage{
		Message: &hcmv3.HttpFilter{
			Name:       "acme.audit",
			ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: &anypb.Any{TypeUrl: typeURL}},
		},
		UnregisteredAnys: []schema.UnregisteredAnyOverlay{
			{
				ProtoPath: "typed_config",
				TypeURL:   typeURL,
				RawJSON:   []byte(`{"mode":"STRICT","sample_rate":100}`),
			},
		},
	}

	// 1. Equal any_raw bytes -> Equivalent == true, no warning.
	rep, err := equiv.CompareEnvelopes([]*schema.XDSMessage{envRawA}, []*schema.XDSMessage{envRawA}, opts)
	if err != nil || !rep.Equivalent || len(rep.Diagnostics) != 0 {
		t.Fatalf("expected equal any_raw, rep=%+v err=%v", rep, err)
	}

	// 2. Unequal any_raw bytes -> DiffValueChanged + W6003.
	rep, err = equiv.CompareEnvelopes([]*schema.XDSMessage{envRawA}, []*schema.XDSMessage{envRawB}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 || rep.Differences[0].Kind != equiv.DiffValueChanged {
		t.Fatalf("expected any_raw DiffValueChanged, rep=%+v err=%v", rep, err)
	}
	if len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Code != "W6003" {
		t.Errorf("expected W6003 advisory, got %+v", rep.Diagnostics)
	}

	// 3. Mixed any (JSON overlay) vs any_raw (binary) -> DiffTypeChanged + non-fatal W6004
	//    AND sibling fields are still compared (not aborted).
	envJSONDiffName := &schema.XDSMessage{
		Message: &hcmv3.HttpFilter{
			Name:       "acme.audit.renamed",
			ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: &anypb.Any{TypeUrl: typeURL}},
		},
		UnregisteredAnys: envJSON.UnregisteredAnys,
	}
	rep, err = equiv.CompareEnvelopes([]*schema.XDSMessage{envJSONDiffName}, []*schema.XDSMessage{envRawA}, opts)
	if err != nil {
		t.Fatalf("mixed any/any_raw must NOT return fatal error, got: %v", err)
	}
	if rep.Equivalent || len(rep.Differences) != 2 {
		t.Fatalf("expected 2 diffs (name + typed_config), got %+v", rep)
	}
	if rep.Differences[0].Path != "name" || rep.Differences[0].Kind != equiv.DiffValueChanged {
		t.Errorf("unexpected diff[0]: %+v", rep.Differences[0])
	}
	if rep.Differences[1].Path != "typed_config" || rep.Differences[1].Kind != equiv.DiffTypeChanged ||
		rep.Differences[1].Left != "unregistered_json_any" || rep.Differences[1].Right != "unregistered_binary_any" {
		t.Errorf("unexpected diff[1]: %+v", rep.Differences[1])
	}
	if len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Code != "W6004" {
		t.Errorf("expected W6004 advisory, got %+v", rep.Diagnostics)
	}

	// 4. Supply dynamic --descriptor-set for acme.filters.http.audit.v1.AuditConfig!
	//    Now BOTH (envRawA vs envRawB) AND (envJSON vs envRawA) promote to Case A
	//    structural comparison and report Equivalent == true!
	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("acme/filters/http/audit/v1/audit.proto"),
				Package: proto.String("acme.filters.http.audit.v1"),
				Syntax:  proto.String("proto3"),
				MessageType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("AuditConfig"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("mode"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
							{Name: proto.String("sample_rate"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum()},
						},
					},
				},
			},
		},
	}
	dynReg, err := schema.NewRegistry(schema.RegistryOptions{AdditionalFiles: []*descriptorpb.FileDescriptorSet{fds}})
	if err != nil {
		t.Fatalf("NewRegistry with custom descriptor set: %v", err)
	}
	dynOpts := equiv.DefaultCompareOptions(dynReg)

	rep, err = equiv.CompareEnvelopes([]*schema.XDSMessage{envRawA}, []*schema.XDSMessage{envRawB}, dynOpts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected dynamic descriptor promotion for wire bytes, rep=%+v err=%v", rep, err)
	}
	rep, err = equiv.CompareEnvelopes([]*schema.XDSMessage{envJSON}, []*schema.XDSMessage{envRawA}, dynOpts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected dynamic descriptor promotion for JSON overlay vs binary Any, rep=%+v err=%v", rep, err)
	}

	// 5. Corrupted registered Any wire bytes -> fatal E6005.
	corrupt := &corev3.TypedExtensionConfig{
		Name: "bad_buf",
		TypedConfig: &anypb.Any{
			TypeUrl: "type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer",
			Value:   []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		},
	}
	_, err = equiv.CompareProtos([]proto.Message{corrupt}, []proto.Message{corrupt}, opts)
	assertEquivErrCode(t, err, "E6005")
}

func assertEquivErrCode(t *testing.T, err error, wantCode string) *equiv.EquivError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected *equiv.EquivError with code %s, got nil", wantCode)
	}
	var ee *equiv.EquivError
	if !errors.As(err, &ee) {
		t.Fatalf("expected *equiv.EquivError, got %T (%v)", err, err)
	}
	if ee.Diag.Code != wantCode {
		t.Fatalf("expected EquivError code %s, got %s (%s)", wantCode, ee.Diag.Code, ee.Error())
	}
	return ee
}
