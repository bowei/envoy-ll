package equiv_test

import (
	"math"
	"testing"

	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestWKTDurationAndTimestamp(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// Duration mathematical normalization: (1s, -500ms) == (0s, +500ms).
	d1 := &durationpb.Duration{Seconds: 1, Nanos: -500_000_000}
	d2 := &durationpb.Duration{Seconds: 0, Nanos: 500_000_000}
	rep, err := equiv.CompareProtos([]proto.Message{d1}, []proto.Message{d2}, opts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected normalized durations equal, rep=%+v err=%v", rep, err)
	}

	// Extreme near-max protobuf Duration (no int64 overflow!).
	dHuge1 := &durationpb.Duration{Seconds: 315576000000, Nanos: 999999999}
	dHuge2 := &durationpb.Duration{Seconds: 315576000000, Nanos: 999999998}
	rep, err = equiv.CompareProtos([]proto.Message{dHuge1}, []proto.Message{dHuge1}, opts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected huge duration reflexive, rep=%+v err=%v", rep, err)
	}
	rep, err = equiv.CompareProtos([]proto.Message{dHuge1}, []proto.Message{dHuge2}, opts)
	if err != nil || rep.Equivalent {
		t.Fatalf("expected huge duration mismatch, rep=%+v err=%v", rep, err)
	}

	// Canonical duration formatting in DiffEntry (5s vs 1.5s, 500ms).
	c1 := &clusterv3.Cluster{Name: "c", ConnectTimeout: &durationpb.Duration{Seconds: 5}}
	c2 := &clusterv3.Cluster{Name: "c", ConnectTimeout: &durationpb.Duration{Seconds: 1, Nanos: 500_000_000}}
	rep, err = equiv.CompareProtos([]proto.Message{c1}, []proto.Message{c2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected duration diff, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Left != "5s" || rep.Differences[0].Right != "1.5s" {
		t.Errorf("unexpected duration formatting: %+v", rep.Differences[0])
	}

	// Invalid out-of-range Duration -> E6006.
	dBad := &durationpb.Duration{Seconds: 0, Nanos: 1_000_000_000}
	_, err = equiv.CompareProtos([]proto.Message{dBad}, []proto.Message{d1}, opts)
	assertEquivErrCode(t, err, "E6006")

	// Timestamp equality, RFC 3339 formatting, and E6006 negative nanos.
	t1 := &timestamppb.Timestamp{Seconds: 1796673600, Nanos: 0}
	t2 := &timestamppb.Timestamp{Seconds: 1796673601, Nanos: 0}
	rep, err = equiv.CompareProtos([]proto.Message{t1}, []proto.Message{t2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected timestamp diff, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Kind != equiv.DiffValueChanged {
		t.Errorf("unexpected timestamp diff: %+v", rep.Differences[0])
	}
	tBad := &timestamppb.Timestamp{Seconds: 100, Nanos: -1}
	_, err = equiv.CompareProtos([]proto.Message{tBad}, []proto.Message{t1}, opts)
	assertEquivErrCode(t, err, "E6006")
}

func TestWKTStructValueListValueAndFieldMask(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// Struct with NaN == NaN, list_value, nested struct_value, bool_value, null_value.
	s1 := &structpb.Struct{
		Fields: map[string]*structpb.Value{
			"nan":  structpb.NewNumberValue(math.NaN()),
			"null": structpb.NewNullValue(),
			"list": structpb.NewListValue(&structpb.ListValue{Values: []*structpb.Value{
				structpb.NewStringValue("a"),
				structpb.NewBoolValue(true),
			}}),
		},
	}
	s2 := &structpb.Struct{
		Fields: map[string]*structpb.Value{
			"list": structpb.NewListValue(&structpb.ListValue{Values: []*structpb.Value{
				structpb.NewStringValue("a"),
				structpb.NewBoolValue(true),
			}}),
			"null": structpb.NewNullValue(),
			"nan":  structpb.NewNumberValue(math.NaN()),
		},
	}
	rep, err := equiv.CompareProtos([]proto.Message{s1}, []proto.Message{s2}, opts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected Struct equivalence (with NaN == NaN), rep=%+v err=%v", rep, err)
	}

	// Distinct Value kinds -> DiffTypeChanged.
	vNum := structpb.NewNumberValue(42)
	vStr := structpb.NewStringValue("42")
	rep, err = equiv.CompareProtos([]proto.Message{vNum}, []proto.Message{vStr}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 || rep.Differences[0].Kind != equiv.DiffTypeChanged {
		t.Fatalf("expected DiffTypeChanged for Struct Value kind mismatch, rep=%+v err=%v", rep, err)
	}

	// FieldMask order sensitivity + permutation detection.
	fm1 := &fieldmaskpb.FieldMask{Paths: []string{"a", "b"}}
	fm2 := &fieldmaskpb.FieldMask{Paths: []string{"b", "a"}}
	rep, err = equiv.CompareProtos([]proto.Message{fm1}, []proto.Message{fm2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 || rep.Differences[0].Kind != equiv.DiffOrderChanged {
		t.Fatalf("expected DiffOrderChanged for FieldMask permutation, rep=%+v err=%v", rep, err)
	}
}

func TestUnknownWireFieldsRule10(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)

	// Build two unknown byte blobs with distinct field numbers 999 and 1000
	// serialized in opposite order -> MUST compare equal!
	var f999, f1000 []byte
	f999 = protowire.AppendTag(f999, 999, protowire.VarintType)
	f999 = protowire.AppendVarint(f999, 42)
	f1000 = protowire.AppendTag(f1000, 1000, protowire.BytesType)
	f1000 = protowire.AppendString(f1000, "custom-wire")

	c1 := &clusterv3.Cluster{Name: "c"}
	c1.ProtoReflect().SetUnknown(append(append([]byte(nil), f999...), f1000...))

	c2 := &clusterv3.Cluster{Name: "c"}
	c2.ProtoReflect().SetUnknown(append(append([]byte(nil), f1000...), f999...))

	rep, err := equiv.CompareProtos([]proto.Message{c1}, []proto.Message{c2}, opts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected cross-tag unknown field order insensitivity, rep=%+v err=%v", rep, err)
	}

	// Same field number repeated in different order -> MUST emit DiffUnknownField!
	var r1, r2 []byte
	r1 = protowire.AppendTag(r1, 999, protowire.VarintType)
	r1 = protowire.AppendVarint(r1, 1)
	r1 = protowire.AppendTag(r1, 999, protowire.VarintType)
	r1 = protowire.AppendVarint(r1, 2)

	r2 = protowire.AppendTag(r2, 999, protowire.VarintType)
	r2 = protowire.AppendVarint(r2, 2)
	r2 = protowire.AppendTag(r2, 999, protowire.VarintType)
	r2 = protowire.AppendVarint(r2, 1)

	cRep1 := &clusterv3.Cluster{Name: "c"}
	cRep1.ProtoReflect().SetUnknown(r1)
	cRep2 := &clusterv3.Cluster{Name: "c"}
	cRep2.ProtoReflect().SetUnknown(r2)

	rep, err = equiv.CompareProtos([]proto.Message{cRep1}, []proto.Message{cRep2}, opts)
	if err != nil || rep.Equivalent || len(rep.Differences) != 1 {
		t.Fatalf("expected DiffUnknownField for same-tag repetition order change, rep=%+v err=%v", rep, err)
	}
	if rep.Differences[0].Kind != equiv.DiffUnknownField || rep.Differences[0].Path != "__unknown_field__[999]" {
		t.Errorf("unexpected unknown field diff: %+v", rep.Differences[0])
	}

	// CheckUnknownFields: false ignores unknown wire fields.
	ignoreOpts := equiv.DefaultCompareOptions(reg)
	ignoreOpts.CheckUnknownFields = false
	rep, err = equiv.CompareProtos([]proto.Message{cRep1}, []proto.Message{cRep2}, ignoreOpts)
	if err != nil || !rep.Equivalent {
		t.Fatalf("expected CheckUnknownFields=false to ignore unknown fields, rep=%+v err=%v", rep, err)
	}

	// Malformed unknown wire bytes -> fatal E6008.
	cBad := &clusterv3.Cluster{Name: "c"}
	cBad.ProtoReflect().SetUnknown([]byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80})
	_, err = equiv.CompareProtos([]proto.Message{cBad}, []proto.Message{c1}, opts)
	assertEquivErrCode(t, err, "E6008")
}
