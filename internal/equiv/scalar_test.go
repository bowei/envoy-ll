package equiv_test

import (
	"math"
	"testing"

	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

func mustRegistry(t *testing.T) *schema.SchemaRegistry {
	t.Helper()
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("schema.NewRegistry: %v", err)
	}
	return reg
}

func buildScalarTestMessageDescriptor(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	proto3Optional := true
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("equiv_test_scalars.proto"),
		Package: proto.String("equiv.test"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("ScalarBag"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("plain_int32"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
					{Name: proto.String("opt_int32"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(), OneofIndex: proto.Int32(0), Proto3Optional: &proto3Optional},
					{Name: proto.String("f32"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_FLOAT.Enum()},
					{Name: proto.String("f64"), Number: proto.Int32(4), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_DOUBLE.Enum()},
					{Name: proto.String("raw_bytes"), Number: proto.Int32(5), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BYTES.Enum()},
					{Name: proto.String("str"), Number: proto.Int32(6), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
				},
				OneofDecl: []*descriptorpb.OneofDescriptorProto{
					{Name: proto.String("_opt_int32")},
				},
			},
		},
	}
	fd, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		t.Fatalf("protodesc.NewFile: %v", err)
	}
	return fd.Messages().ByName("ScalarBag")
}

func TestScalarProto3PresenceAndOptional(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)
	md := buildScalarTestMessageDescriptor(t)

	// Non-optional proto3 scalar: unset == explicit zero.
	a := dynamicpb.NewMessage(md)
	b := dynamicpb.NewMessage(md)
	b.Set(md.Fields().ByName("plain_int32"), protoreflect.ValueOfInt32(0))
	rep, err := equiv.CompareProtos([]proto.Message{a}, []proto.Message{b}, opts)
	if err != nil {
		t.Fatalf("CompareProtos: %v", err)
	}
	if !rep.Equivalent {
		t.Fatalf("expected unset == explicit zero for non-optional proto3 scalar, got %+v", rep.Differences)
	}

	// proto3 optional scalar: unset != explicit zero.
	c := dynamicpb.NewMessage(md)
	d := dynamicpb.NewMessage(md)
	d.Set(md.Fields().ByName("opt_int32"), protoreflect.ValueOfInt32(0))
	rep, err = equiv.CompareProtos([]proto.Message{c}, []proto.Message{d}, opts)
	if err != nil {
		t.Fatalf("CompareProtos: %v", err)
	}
	if rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected 1 diff for proto3 optional presence, got %+v", rep)
	}
	if rep.Differences[0].Kind != equiv.DiffMissingLeft || rep.Differences[0].Path != "opt_int32" {
		t.Errorf("unexpected diff: %+v", rep.Differences[0])
	}
}

func TestScalarFloatNaNAndSignedZero(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)
	md := buildScalarTestMessageDescriptor(t)

	// NaN == NaN (reflexivity, even with distinct NaN payloads).
	nan1 := math.Float64frombits(0x7ff8000000000001)
	nan2 := math.Float64frombits(0x7ff8000000000042)
	nan32a := math.Float32frombits(0x7fc00001)
	nan32b := math.Float32frombits(0x7fc00009)

	a := dynamicpb.NewMessage(md)
	a.Set(md.Fields().ByName("f64"), protoreflect.ValueOfFloat64(nan1))
	a.Set(md.Fields().ByName("f32"), protoreflect.ValueOfFloat32(nan32a))

	b := dynamicpb.NewMessage(md)
	b.Set(md.Fields().ByName("f64"), protoreflect.ValueOfFloat64(nan2))
	b.Set(md.Fields().ByName("f32"), protoreflect.ValueOfFloat32(nan32b))

	rep, err := equiv.CompareProtos([]proto.Message{a}, []proto.Message{b}, opts)
	if err != nil {
		t.Fatalf("CompareProtos: %v", err)
	}
	if !rep.Equivalent {
		t.Fatalf("expected NaN == NaN, got diffs: %+v", rep.Differences)
	}

	// Signed zero: -0.0 != +0.0 (both float32 and float64).
	negZero64 := math.Copysign(0, -1)
	negZero32 := float32(math.Copysign(0, -1))
	zPos := dynamicpb.NewMessage(md)
	zPos.Set(md.Fields().ByName("f64"), protoreflect.ValueOfFloat64(0.0))
	zPos.Set(md.Fields().ByName("f32"), protoreflect.ValueOfFloat32(0.0))

	zNeg := dynamicpb.NewMessage(md)
	zNeg.Set(md.Fields().ByName("f64"), protoreflect.ValueOfFloat64(negZero64))
	zNeg.Set(md.Fields().ByName("f32"), protoreflect.ValueOfFloat32(negZero32))

	rep, err = equiv.CompareProtos([]proto.Message{zPos}, []proto.Message{zNeg}, opts)
	if err != nil {
		t.Fatalf("CompareProtos: %v", err)
	}
	if rep.Equivalent || len(rep.Differences) != 2 {
		t.Fatalf("expected 2 diffs for -0.0 vs +0.0, got %+v", rep)
	}
	if rep.Differences[0].Path != "f32" || rep.Differences[0].Kind != equiv.DiffValueChanged {
		t.Errorf("unexpected f32 diff: %+v", rep.Differences[0])
	}
	if rep.Differences[1].Path != "f64" || rep.Differences[1].Kind != equiv.DiffValueChanged {
		t.Errorf("unexpected f64 diff: %+v", rep.Differences[1])
	}

	// +Inf == +Inf and +Inf != -Inf.
	infPos := dynamicpb.NewMessage(md)
	infPos.Set(md.Fields().ByName("f64"), protoreflect.ValueOfFloat64(math.Inf(1)))
	infNeg := dynamicpb.NewMessage(md)
	infNeg.Set(md.Fields().ByName("f64"), protoreflect.ValueOfFloat64(math.Inf(-1)))

	rep, err = equiv.CompareProtos([]proto.Message{infPos}, []proto.Message{infPos}, opts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("+Inf == +Inf failed: rep=%+v err=%v", rep, err)
	}
	rep, err = equiv.CompareProtos([]proto.Message{infPos}, []proto.Message{infNeg}, opts)
	if err != nil || rep.Equivalent {
		t.Fatalf("+Inf != -Inf failed: rep=%+v err=%v", rep, err)
	}
}

func TestScalarOpenEnumAndBytes(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// Open unknown enum integer 99 == 99.
	c1 := &clusterv3.Cluster{Name: "c", LbPolicy: clusterv3.Cluster_LbPolicy(99)}
	c2 := &clusterv3.Cluster{Name: "c", LbPolicy: clusterv3.Cluster_LbPolicy(99)}
	rep, err := equiv.CompareProtos([]proto.Message{c1}, []proto.Message{c2}, opts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected unknown enum 99 == 99, rep=%+v err=%v", rep, err)
	}

	// Unknown enum 99 vs known LEAST_REQUEST formats as "enum(99)" vs "LEAST_REQUEST".
	c3 := &clusterv3.Cluster{Name: "c", LbPolicy: clusterv3.Cluster_LEAST_REQUEST}
	rep, err = equiv.CompareProtos([]proto.Message{c1}, []proto.Message{c3}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected 1 diff for enum mismatch, rep=%+v err=%v", rep, err)
	}
	d := rep.Differences[0]
	if d.Path != "lb_policy" || d.Kind != equiv.DiffValueChanged || d.Left != "enum(99)" || d.Right != "LEAST_REQUEST" {
		t.Errorf("unexpected enum diff: %+v", d)
	}

	// Bytes comparison on DataSource.InlineBytes.
	ds1 := &corev3.DataSource{Specifier: &corev3.DataSource_InlineBytes{InlineBytes: []byte{0x01, 0x02}}}
	ds2 := &corev3.DataSource{Specifier: &corev3.DataSource_InlineBytes{InlineBytes: []byte{0x01, 0x03}}}
	rep, err = equiv.CompareProtos([]proto.Message{ds1}, []proto.Message{ds2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected bytes mismatch, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Path != "inline_bytes" || rep.Differences[0].Kind != equiv.DiffValueChanged {
		t.Errorf("unexpected bytes diff: %+v", rep.Differences[0])
	}
}
