package equiv_test

import (
	"math"
	"testing"

	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routerv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	tlsinspectorv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/listener/tls_inspector/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func buildAllNineWrappersDescriptor(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	fdp := &descriptorpb.FileDescriptorProto{
		Name:       proto.String("equiv_test_wrappers.proto"),
		Package:    proto.String("equiv.test"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"google/protobuf/wrappers.proto"},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("WrapperBag"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("w_bool"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.BoolValue")},
					{Name: proto.String("w_i32"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.Int32Value")},
					{Name: proto.String("w_i64"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.Int64Value")},
					{Name: proto.String("w_u32"), Number: proto.Int32(4), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.UInt32Value")},
					{Name: proto.String("w_u64"), Number: proto.Int32(5), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.UInt64Value")},
					{Name: proto.String("w_f32"), Number: proto.Int32(6), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.FloatValue")},
					{Name: proto.String("w_f64"), Number: proto.Int32(7), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.DoubleValue")},
					{Name: proto.String("w_str"), Number: proto.Int32(8), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.StringValue")},
					{Name: proto.String("w_bytes"), Number: proto.Int32(9), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.BytesValue")},
				},
			},
		},
	}
	fd, err := protodesc.NewFile(fdp, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatalf("protodesc.NewFile: %v", err)
	}
	return fd.Messages().ByName("WrapperBag")
}

func TestAllNineWrappersStrictAndNormalized(t *testing.T) {
	reg := mustRegistry(t)
	strictOpts := equiv.DefaultCompareOptions(reg)
	normOpts := equiv.DefaultCompareOptions(reg)
	normOpts.NormalizeEmptyWrapper = true

	md := buildAllNineWrappersDescriptor(t)

	zeroValues := []struct {
		field string
		val   proto.Message
	}{
		{"w_bool", wrapperspb.Bool(false)},
		{"w_i32", wrapperspb.Int32(0)},
		{"w_i64", wrapperspb.Int64(0)},
		{"w_u32", wrapperspb.UInt32(0)},
		{"w_u64", wrapperspb.UInt64(0)},
		{"w_f32", wrapperspb.Float(0)},
		{"w_f64", wrapperspb.Double(0)},
		{"w_str", wrapperspb.String("")},
		{"w_bytes", wrapperspb.Bytes(nil)},
	}

	for _, tc := range zeroValues {
		t.Run(tc.field, func(t *testing.T) {
			left := dynamicpb.NewMessage(md)
			right := dynamicpb.NewMessage(md)
			fd := md.Fields().ByName(protoreflect.Name(tc.field))
			// Copy wrapper into dynamicpb field.
			wDyn := dynamicpb.NewMessage(fd.Message())
			proto.Merge(wDyn, tc.val)
			right.Set(fd, protoreflect.ValueOfMessage(wDyn))

			// Strict mode: nil != explicit zero wrapper.
			rep, err := equiv.CompareProtos([]proto.Message{left}, []proto.Message{right}, strictOpts)
			if err != nil {
				t.Fatalf("CompareProtos strict: %v", err)
			}
			if rep.Equivalent || len(rep.Differences) != 1 {
				t.Fatalf("expected strict mismatch for %s, got %+v", tc.field, rep)
			}
			if rep.Differences[0].Kind != equiv.DiffMissingLeft || rep.Differences[0].Path != tc.field {
				t.Errorf("unexpected diff: %+v", rep.Differences[0])
			}

			// Normalized mode: nil == explicit zero wrapper + W6002 advisory.
			rep, err = equiv.CompareProtos([]proto.Message{left}, []proto.Message{right}, normOpts)
			if err != nil {
				t.Fatalf("CompareProtos norm: %v", err)
			}
			if !rep.Equivalent {
				t.Fatalf("expected normalized equivalence for %s, got diffs %+v", tc.field, rep.Differences)
			}
			if len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Code != "W6002" {
				t.Errorf("expected W6002 advisory for %s, got %+v", tc.field, rep.Diagnostics)
			}
		})
	}

	// -0.0 inside DoubleValue is NOT normalized to nil even when NormalizeEmptyWrapper == true.
	left := dynamicpb.NewMessage(md)
	right := dynamicpb.NewMessage(md)
	fd := md.Fields().ByName("w_f64")
	wDyn := dynamicpb.NewMessage(fd.Message())
	wDyn.Set(fd.Message().Fields().ByNumber(1), protoreflect.ValueOfFloat64(math.Copysign(0, -1)))
	right.Set(fd, protoreflect.ValueOfMessage(wDyn))
	rep, err := equiv.CompareProtos([]proto.Message{left}, []proto.Message{right}, normOpts)
	if err != nil || rep.Equivalent {
		t.Fatalf("expected -0.0 DoubleValue != nil even in normalized mode, rep=%+v err=%v", rep, err)
	}
}

func TestEnvoyWrapperAndEmptySubmessagePresence(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// 1. BoolValue{false} vs nil on HttpConnectionManager.use_remote_address.
	hcm1 := &hcmv3.HttpConnectionManager{StatPrefix: "ingress", UseRemoteAddress: wrapperspb.Bool(false)}
	hcm2 := &hcmv3.HttpConnectionManager{StatPrefix: "ingress", UseRemoteAddress: nil}
	rep, err := equiv.CompareProtos([]proto.Message{hcm1}, []proto.Message{hcm2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected use_remote_address diff, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Path != "use_remote_address" || rep.Differences[0].Kind != equiv.DiffMissingRight || rep.Differences[0].Left != "false" || rep.Differences[0].Right != "<unset>" {
		t.Errorf("unexpected diff: %+v", rep.Differences[0])
	}

	// 2. UInt32Value{0} vs UInt32Value{10} -> DiffValueChanged at field path (not .value).
	c1 := &clusterv3.Cluster{
		Name: "api",
		CircuitBreakers: &clusterv3.CircuitBreakers{
			Thresholds: []*clusterv3.CircuitBreakers_Thresholds{{MaxConnections: wrapperspb.UInt32(0)}},
		},
	}
	c2 := &clusterv3.Cluster{
		Name: "api",
		CircuitBreakers: &clusterv3.CircuitBreakers{
			Thresholds: []*clusterv3.CircuitBreakers_Thresholds{{MaxConnections: wrapperspb.UInt32(10)}},
		},
	}
	rep, err = equiv.CompareProtos([]proto.Message{c1}, []proto.Message{c2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected max_connections value diff, rep=%+v err=%v", rep, err)
	}
	d := rep.Differences[0]
	if d.Path != "circuit_breakers.thresholds[0].max_connections" || d.Kind != equiv.DiffValueChanged || d.Left != "0" || d.Right != "10" {
		t.Errorf("unexpected diff: %+v", d)
	}

	// 3. Empty submessage presence: Router{} / TlsInspector{} inside Any vs nil typed_config.
	tlsAny, err := anypb.New(&tlsinspectorv3.TlsInspector{})
	if err != nil {
		t.Fatalf("anypb.New: %v", err)
	}
	l1 := &listenerv3.Listener{
		Name: "l",
		ListenerFilters: []*listenerv3.ListenerFilter{
			{Name: "envoy.filters.listener.tls_inspector", ConfigType: &listenerv3.ListenerFilter_TypedConfig{TypedConfig: tlsAny}},
		},
	}
	l2 := &listenerv3.Listener{
		Name: "l",
		ListenerFilters: []*listenerv3.ListenerFilter{
			{Name: "envoy.filters.listener.tls_inspector"},
		},
	}
	rep, err = equiv.CompareProtos([]proto.Message{l1}, []proto.Message{l2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected empty submessage presence diff, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Path != "listener_filters[0].typed_config" || rep.Differences[0].Kind != equiv.DiffMissingRight {
		t.Errorf("unexpected diff: %+v", rep.Differences[0])
	}

	// Two empty Router{} submessages compare equal.
	rAny1, _ := anypb.New(&routerv3.Router{})
	rAny2, _ := anypb.New(&routerv3.Router{})
	rep, err = equiv.CompareProtos([]proto.Message{rAny1}, []proto.Message{rAny2}, opts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected Router{} == Router{}, rep=%+v err=%v", rep, err)
	}
}

func TestOneofBranchesAndZeroValueActiveOneof(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// Distinct active oneof branches -> DiffTypeChanged at oneof name.
	ds1 := &corev3.DataSource{Specifier: &corev3.DataSource_Filename{Filename: "/a"}}
	ds2 := &corev3.DataSource{Specifier: &corev3.DataSource_InlineString{InlineString: "/a"}}
	rep, err := equiv.CompareProtos([]proto.Message{ds1}, []proto.Message{ds2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected oneof DiffTypeChanged, rep=%+v err=%v", rep, err)
	}
	d := rep.Differences[0]
	if d.Path != "specifier" || d.Kind != equiv.DiffTypeChanged || d.Left != "filename" || d.Right != "inline_string" {
		t.Errorf("unexpected oneof diff: %+v", d)
	}

	// Active oneof branch set to empty string "" != unset oneof.
	dsEmpty := &corev3.DataSource{Specifier: &corev3.DataSource_InlineString{InlineString: ""}}
	dsUnset := &corev3.DataSource{}
	rep, err = equiv.CompareProtos([]proto.Message{dsEmpty}, []proto.Message{dsUnset}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected zero-value active oneof != unset, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Path != "inline_string" || rep.Differences[0].Kind != equiv.DiffMissingRight {
		t.Errorf("unexpected diff: %+v", rep.Differences[0])
	}
}
