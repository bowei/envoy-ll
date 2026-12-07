package equiv_test

import (
	"fmt"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	bufferv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/buffer/v3"
	routerv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestRepeatedFieldPermutationAndLengthMismatch(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// 1. Scalar permutation: domains reordered -> single DiffOrderChanged.
	vh1 := &routev3.VirtualHost{Name: "v", Domains: []string{"a.example.com", "b.example.com", "c.example.com"}}
	vh2 := &routev3.VirtualHost{Name: "v", Domains: []string{"c.example.com", "a.example.com", "b.example.com"}}
	rep, err := equiv.CompareProtos([]proto.Message{vh1}, []proto.Message{vh2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected 1 DiffOrderChanged, rep=%+v err=%v", rep, err)
	}
	d := rep.Differences[0]
	if d.Kind != equiv.DiffOrderChanged || d.Path != "domains" {
		t.Errorf("unexpected diff: %+v", d)
	}

	// 2. Duplicate elements in valid permutation: [a, a, b] vs [b, a, a] -> DiffOrderChanged.
	dup1 := &routev3.VirtualHost{Name: "v", Domains: []string{"a", "a", "b"}}
	dup2 := &routev3.VirtualHost{Name: "v", Domains: []string{"b", "a", "a"}}
	rep, err = equiv.CompareProtos([]proto.Message{dup1}, []proto.Message{dup2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 || rep.Differences[0].Kind != equiv.DiffOrderChanged {
		t.Fatalf("expected DiffOrderChanged for duplicate multiset permutation, rep=%+v err=%v", rep, err)
	}

	// 3. Different multiset counts: [a, a, b] vs [a, b, b] -> NOT a permutation -> index diff!
	dup3 := &routev3.VirtualHost{Name: "v", Domains: []string{"a", "b", "b"}}
	rep, err = equiv.CompareProtos([]proto.Message{dup1}, []proto.Message{dup3}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected 1 index diff, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Kind != equiv.DiffValueChanged || rep.Differences[0].Path != "domains[1]" {
		t.Errorf("expected DiffValueChanged at domains[1], got %+v", rep.Differences[0])
	}

	// 4. Length mismatch -> trailing DiffMissingLeft / DiffMissingRight.
	short := &routev3.VirtualHost{Name: "v", Domains: []string{"a"}}
	long := &routev3.VirtualHost{Name: "v", Domains: []string{"a", "b", "c"}}
	rep, err = equiv.CompareProtos([]proto.Message{short}, []proto.Message{long}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 2 {
		t.Fatalf("expected 2 trailing diffs, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Path != "domains[1]" || rep.Differences[0].Kind != equiv.DiffMissingLeft {
		t.Errorf("unexpected diff[0]: %+v", rep.Differences[0])
	}
	if rep.Differences[1].Path != "domains[2]" || rep.Differences[1].Kind != equiv.DiffMissingLeft {
		t.Errorf("unexpected diff[1]: %+v", rep.Differences[1])
	}
}

func TestRepeatedHttpFiltersPermutationWithUnregisteredOverlay(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	bufAny, err := anypb.New(&bufferv3.Buffer{MaxRequestBytes: wrapperspb.UInt32(1048576)})
	if err != nil {
		t.Fatalf("anypb.New(Buffer): %v", err)
	}
	routerAny, err := anypb.New(&routerv3.Router{})
	if err != nil {
		t.Fatalf("anypb.New(Router): %v", err)
	}
	auditPlaceholder := &anypb.Any{TypeUrl: "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"}

	fBuf := &hcmv3.HttpFilter{Name: "envoy.filters.http.buffer", ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: bufAny}}
	fAudit := &hcmv3.HttpFilter{Name: "acme.filters.http.audit", ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: auditPlaceholder}}
	fRouter := &hcmv3.HttpFilter{Name: "envoy.filters.http.router", ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: routerAny}}

	left := &schema.XDSMessage{
		Message: &hcmv3.HttpConnectionManager{
			StatPrefix:  "ingress_http",
			HttpFilters: []*hcmv3.HttpFilter{fBuf, fAudit, fRouter},
		},
		UnregisteredAnys: []schema.UnregisteredAnyOverlay{
			{
				ProtoPath: "http_filters[1].typed_config",
				TypeURL:   "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig",
				RawJSON:   []byte(`{"mode":"STRICT","sample_rate":100}`),
			},
		},
	}
	right := &schema.XDSMessage{
		Message: &hcmv3.HttpConnectionManager{
			StatPrefix:  "ingress_http",
			HttpFilters: []*hcmv3.HttpFilter{fRouter, fBuf, fAudit},
		},
		UnregisteredAnys: []schema.UnregisteredAnyOverlay{
			{
				ProtoPath: "http_filters[2].typed_config",
				TypeURL:   "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig",
				RawJSON:   []byte(`{"sample_rate":100.0,"mode":"STRICT"}`),
			},
		},
	}

	rep, err := equiv.CompareEnvelopes([]*schema.XDSMessage{left}, []*schema.XDSMessage{right}, opts)
	if err != nil {
		t.Fatalf("CompareEnvelopes: %v", err)
	}
	if rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected 1 DiffOrderChanged, got %+v", rep)
	}
	d := rep.Differences[0]
	if d.Kind != equiv.DiffOrderChanged || d.Path != "http_filters" {
		t.Errorf("unexpected diff: %+v", d)
	}
	wantLeft := "[0:envoy.filters.http.buffer, 1:acme.filters.http.audit, 2:envoy.filters.http.router]"
	wantRight := "[0:envoy.filters.http.router, 1:envoy.filters.http.buffer, 2:acme.filters.http.audit]"
	if d.Left != wantLeft || d.Right != wantRight {
		t.Errorf("order summary mismatch:\ngot  left=%s right=%s\nwant left=%s right=%s", d.Left, d.Right, wantLeft, wantRight)
	}
}

func TestRepeatedFieldExceedingPermutationCap(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// 257 elements (> maxPermutationLen = 256) reversed falls back cleanly to index diffs.
	const n = 257
	d1 := make([]string, n)
	d2 := make([]string, n)
	for i := 0; i < n; i++ {
		d1[i] = fmt.Sprintf("host-%03d.example.com", i)
		d2[n-1-i] = d1[i]
	}
	vh1 := &routev3.VirtualHost{Name: "big", Domains: d1}
	vh2 := &routev3.VirtualHost{Name: "big", Domains: d2}
	rep, err := equiv.CompareProtos([]proto.Message{vh1}, []proto.Message{vh2}, opts)
	if err != nil {
		t.Fatalf("CompareProtos: %v", err)
	}
	if rep.Equivalent {
		t.Fatal("expected non-equivalent for reversed 257-element list")
	}
	// Element 128 is the midpoint and matches; 256 elements differ by index.
	if len(rep.Differences) != 256 {
		t.Fatalf("expected 256 index diffs above permutation cap, got %d", len(rep.Differences))
	}
	if rep.Differences[0].Kind != equiv.DiffValueChanged || rep.Differences[0].Path != "domains[0]" {
		t.Errorf("unexpected first diff: %+v", rep.Differences[0])
	}
}

func TestMapOrderInsensitivitySortedPathsAndW6001(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// String-keyed map (Metadata.FilterMetadata) with keys inserted in different orders.
	sA, _ := structpb.NewStruct(map[string]any{"x": 1, "y": "hello"})
	sB, _ := structpb.NewStruct(map[string]any{"y": "hello", "x": 1})
	m1 := &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{
		"envoy.filters.http.cors": sA,
		"acme.custom":             sB,
	}}
	m2 := &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{
		"acme.custom":             sA,
		"envoy.filters.http.cors": sB,
	}}

	rep, err := equiv.CompareProtos([]proto.Message{m1}, []proto.Message{m2}, opts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected equivalent maps, rep=%+v err=%v", rep, err)
	}

	// Missing map key formats with escaped quoted string key.
	m3 := &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{
		"acme.custom": sA,
	}}
	rep, err = equiv.CompareProtos([]proto.Message{m1}, []proto.Message{m3}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected 1 missing map key diff, rep=%+v err=%v", rep, err)
	}
	wantPath := `filter_metadata["envoy.filters.http.cors"]`
	if rep.Differences[0].Path != wantPath || rep.Differences[0].Kind != equiv.DiffMissingRight {
		t.Errorf("got diff %+v, want path=%s kind=missing_right", rep.Differences[0], wantPath)
	}

	// IgnoreMapKeyOrder: false emits W6001 and falls back to sorted-key comparison.
	noIgnore := equiv.DefaultCompareOptions(reg)
	noIgnore.IgnoreMapKeyOrder = false
	rep, err = equiv.CompareProtos([]proto.Message{m1}, []proto.Message{m2}, noIgnore)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected equivalent with W6001 fallback, rep=%+v err=%v", rep, err)
	}
	if len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Code != "W6001" {
		t.Errorf("expected single W6001 advisory, got %+v", rep.Diagnostics)
	}

	// Int and bool map keys formatting: [404], [true].
	mapFD := buildIntBoolMapDescriptor(t)
	dm1 := dynamicpb.NewMessage(mapFD)
	dm2 := dynamicpb.NewMessage(mapFD)
	intMapFD := mapFD.Fields().ByName("status_codes")
	boolMapFD := mapFD.Fields().ByName("flags")
	dm1.Mutable(intMapFD).Map().Set(protoreflect.ValueOfInt32(404).MapKey(), protoreflect.ValueOfString("not_found"))
	dm2.Mutable(boolMapFD).Map().Set(protoreflect.ValueOfBool(true).MapKey(), protoreflect.ValueOfString("enabled"))

	rep, err = equiv.CompareProtos([]proto.Message{dm1}, []proto.Message{dm2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 2 {
		t.Fatalf("expected 2 int/bool map diffs, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Path != "status_codes[404]" || rep.Differences[0].Kind != equiv.DiffMissingRight {
		t.Errorf("unexpected int map diff: %+v", rep.Differences[0])
	}
	if rep.Differences[1].Path != "flags[true]" || rep.Differences[1].Kind != equiv.DiffMissingLeft {
		t.Errorf("unexpected bool map diff: %+v", rep.Differences[1])
	}
}

func buildIntBoolMapDescriptor(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	mapEntryOpt := true
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("equiv_test_maps.proto"),
		Package: proto.String("equiv.test"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("MapBag"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("status_codes"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".equiv.test.MapBag.StatusCodesEntry")},
					{Name: proto.String("flags"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".equiv.test.MapBag.FlagsEntry")},
				},
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name:    proto.String("StatusCodesEntry"),
						Options: &descriptorpb.MessageOptions{MapEntry: &mapEntryOpt},
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("key"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
							{Name: proto.String("value"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
						},
					},
					{
						Name:    proto.String("FlagsEntry"),
						Options: &descriptorpb.MessageOptions{MapEntry: &mapEntryOpt},
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("key"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum()},
							{Name: proto.String("value"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
						},
					},
				},
			},
		},
	}
	fd, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		t.Fatalf("protodesc.NewFile: %v", err)
	}
	return fd.Messages().ByName("MapBag")
}
