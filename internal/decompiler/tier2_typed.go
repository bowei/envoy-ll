package decompiler

import (
	"encoding/base64"
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// liftTypedMessage lifts any registered protobuf message via protoreflect into
// a Tier-2 *ir.TypedMessage, incrementing stats.Tier2Nodes and preserving wire-level
// unknown fields.
//
// explicitTypeURL, when non-empty, preserves a custom domain prefix (if any);
// otherwise the canonical bare full proto name is used.
func (l *liftContext) liftTypedMessage(msg protoreflect.Message, explicitTypeURL string, protoPath string) *ir.TypedMessage {
	l.stats.Tier2Nodes++
	fullName := string(msg.Descriptor().FullName())
	label := formatTypedLabel(explicitTypeURL, fullName)

	tm := &ir.TypedMessage{
		TypeURL: label,
	}

	var fds []protoreflect.FieldDescriptor
	msg.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		fds = append(fds, fd)
		return true
	})
	sort.Slice(fds, func(i, j int) bool {
		return string(fds[i].Name()) < string(fds[j].Name())
	})

	for _, fd := range fds {
		childPath := joinProtoPath(protoPath, string(fd.Name()))
		val := msg.Get(fd)
		irVal := l.liftFieldValue(fd, val, childPath, false)
		tm.Fields = append(tm.Fields, ir.FieldEntry{
			Name:  string(fd.Name()),
			Value: irVal,
		})
	}

	if raw := msg.GetUnknown(); len(raw) > 0 {
		l.collectUnknownFields(raw, &tm.Passthrough, protoPath)
	}

	return tm
}

// liftFieldValue lifts any protoreflect field value (scalar, enum, list, map,
// well-known type, Any, or nested message) into an ir.Value.
//
// When inRawBlock is true, known enum values emit as quoted strings ("V4_ONLY")
// per Proposal 04 §2.5.3; when false (Tier-2 typed), known enum values emit as
// bare identifiers (V4_ONLY). Unknown numeric enum values always emit enum(n).
func (l *liftContext) liftFieldValue(fd protoreflect.FieldDescriptor, v protoreflect.Value, protoPath string, inRawBlock bool) ir.Value {
	switch {
	case fd.IsMap():
		return l.liftMapValue(fd, v.Map(), protoPath, inRawBlock)
	case fd.IsList():
		return l.liftListValue(fd, v.List(), protoPath, inRawBlock)
	default:
		return l.liftSingularValue(fd, v, protoPath, inRawBlock)
	}
}

func (l *liftContext) liftListValue(fd protoreflect.FieldDescriptor, list protoreflect.List, protoPath string, inRawBlock bool) ir.Value {
	elems := make([]ir.Value, list.Len())
	for i := 0; i < list.Len(); i++ {
		elemPath := fmt.Sprintf("%s[%d]", protoPath, i)
		elems[i] = l.liftSingularValue(fd, list.Get(i), elemPath, inRawBlock)
	}
	return &ir.ListValue{Elements: elems}
}

func (l *liftContext) liftMapValue(fd protoreflect.FieldDescriptor, m protoreflect.Map, protoPath string, inRawBlock bool) ir.Value {
	keyKind := fd.MapKey().Kind()
	valFD := fd.MapValue()

	type mapItem struct {
		keyStr string
		val    protoreflect.Value
	}
	items := make([]mapItem, 0, m.Len())
	m.Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
		items = append(items, mapItem{
			keyStr: stringifyMapKey(keyKind, k),
			val:    v,
		})
		return true
	})
	sort.Slice(items, func(i, j int) bool {
		return items[i].keyStr < items[j].keyStr
	})

	entries := make([]ir.FieldEntry, len(items))
	for i, it := range items {
		elemPath := joinMapPath(stripLastSegment(protoPath, string(fd.Name())), string(fd.Name()), keyKind, it.keyStr)
		entries[i] = ir.FieldEntry{
			Name:  it.keyStr,
			Value: l.liftSingularValue(valFD, it.val, elemPath, inRawBlock),
		}
	}
	return &ir.ObjectValue{Entries: entries}
}

func stripLastSegment(protoPath, fieldName string) string {
	if protoPath == fieldName {
		return ""
	}
	suffix := "." + fieldName
	if len(protoPath) > len(suffix) && protoPath[len(protoPath)-len(suffix):] == suffix {
		return protoPath[:len(protoPath)-len(suffix)]
	}
	return ""
}

func stringifyMapKey(kind protoreflect.Kind, k protoreflect.MapKey) string {
	switch kind {
	case protoreflect.StringKind:
		return k.String()
	case protoreflect.BoolKind:
		return strconv.FormatBool(k.Bool())
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return strconv.FormatInt(k.Int(), 10)
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return strconv.FormatUint(k.Uint(), 10)
	default:
		return k.String()
	}
}

func (l *liftContext) liftSingularValue(fd protoreflect.FieldDescriptor, v protoreflect.Value, protoPath string, inRawBlock bool) ir.Value {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return &ir.BoolValue{Val: v.Bool()}

	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		iv := v.Int()
		if iv > 0 && l.opts.PreserveByteUnits && l.reg.IsByteSizeField(fd) {
			if raw, ok := schema.FormatByteSizeCanonical(uint64(iv)); ok {
				return &ir.ByteSizeValue{Bytes: uint64(iv), Raw: raw}
			}
		}
		return &ir.IntValue{Val: iv}

	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		uv := v.Uint()
		if uv > 0 && l.opts.PreserveByteUnits && l.reg.IsByteSizeField(fd) {
			if raw, ok := schema.FormatByteSizeCanonical(uv); ok {
				return &ir.ByteSizeValue{Bytes: uv, Raw: raw}
			}
		}
		return &ir.UintValue{Val: uv}

	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return &ir.FloatValue{Val: v.Float()}

	case protoreflect.StringKind:
		return &ir.StringValue{Val: v.String()}

	case protoreflect.BytesKind:
		return &ir.StringValue{Val: base64.StdEncoding.EncodeToString(v.Bytes())}

	case protoreflect.EnumKind:
		num := v.Enum()
		if ev := fd.Enum().Values().ByNumber(num); ev != nil {
			if inRawBlock {
				return &ir.StringValue{Val: string(ev.Name())}
			}
			return &ir.EnumValue{Name: string(ev.Name())}
		}
		return &ir.EnumValue{Number: int32(num), IsExplicitNumber: true}

	case protoreflect.MessageKind, protoreflect.GroupKind:
		return l.liftNestedMessageValue(fd, v.Message(), protoPath, inRawBlock)

	default:
		return &ir.StringValue{Val: v.String()}
	}
}

func (l *liftContext) liftNestedMessageValue(parentFD protoreflect.FieldDescriptor, msg protoreflect.Message, protoPath string, inRawBlock bool) ir.Value {
	fullName := msg.Descriptor().FullName()

	switch fullName {
	case "google.protobuf.Duration":
		return l.liftReflectDuration(msg, protoPath)

	case "google.protobuf.Timestamp":
		return l.liftReflectTimestamp(msg)

	case "google.protobuf.BoolValue":
		if len(msg.GetUnknown()) == 0 {
			return &ir.BoolValue{Val: readWrapperBool(msg)}
		}

	case "google.protobuf.Int32Value", "google.protobuf.Int64Value":
		if len(msg.GetUnknown()) == 0 {
			iv := readWrapperInt(msg)
			if iv > 0 && l.opts.PreserveByteUnits && parentFD != nil && l.reg.IsByteSizeField(parentFD) {
				if raw, ok := schema.FormatByteSizeCanonical(uint64(iv)); ok {
					return &ir.ByteSizeValue{Bytes: uint64(iv), Raw: raw}
				}
			}
			return &ir.IntValue{Val: iv}
		}

	case "google.protobuf.UInt32Value", "google.protobuf.UInt64Value":
		if len(msg.GetUnknown()) == 0 {
			uv := readWrapperUint(msg)
			if uv > 0 && l.opts.PreserveByteUnits && parentFD != nil && l.reg.IsByteSizeField(parentFD) {
				if raw, ok := schema.FormatByteSizeCanonical(uv); ok {
					return &ir.ByteSizeValue{Bytes: uv, Raw: raw}
				}
			}
			return &ir.UintValue{Val: uv}
		}

	case "google.protobuf.FloatValue", "google.protobuf.DoubleValue":
		if len(msg.GetUnknown()) == 0 {
			return &ir.FloatValue{Val: readWrapperFloat(msg)}
		}

	case "google.protobuf.StringValue":
		if len(msg.GetUnknown()) == 0 {
			return &ir.StringValue{Val: readWrapperString(msg)}
		}

	case "google.protobuf.BytesValue":
		if len(msg.GetUnknown()) == 0 {
			return &ir.StringValue{Val: base64.StdEncoding.EncodeToString(readWrapperBytes(msg))}
		}

	case "google.protobuf.Empty":
		if len(msg.GetUnknown()) == 0 {
			return &ir.ObjectValue{}
		}

	case "google.protobuf.Struct":
		if len(msg.GetUnknown()) == 0 {
			return liftStructReflect(msg)
		}

	case "google.protobuf.Value":
		if len(msg.GetUnknown()) == 0 {
			return liftStructValueReflect(msg)
		}

	case "google.protobuf.ListValue":
		if len(msg.GetUnknown()) == 0 {
			return liftStructListReflect(msg)
		}

	case "google.protobuf.Any":
		a := messageToAny(msg)
		tm, rawExt := l.liftAnyExtension(a, protoPath)
		if tm != nil {
			if len(msg.GetUnknown()) > 0 {
				l.collectUnknownFields(msg.GetUnknown(), &tm.Passthrough, protoPath)
			}
			return &ir.TypedMessageValue{Message: tm}
		}
		if rawExt != nil {
			return &ir.RawExtensionValue{Extension: rawExt}
		}
		// Empty Any {} (no type_url and no overlay): preserve as empty object.
		return &ir.ObjectValue{}
	}

	// If a nested message carries wire-level unknown fields, lift as a
	// TypedMessageValue so unknown_fields {} is preserved losslessly.
	if len(msg.GetUnknown()) > 0 {
		tm := l.liftTypedMessage(msg, "", protoPath)
		return &ir.TypedMessageValue{Message: tm}
	}

	// Regular nested message -> ObjectValue with sorted snake_case keys.
	var fds []protoreflect.FieldDescriptor
	msg.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		fds = append(fds, fd)
		return true
	})
	sort.Slice(fds, func(i, j int) bool {
		return string(fds[i].Name()) < string(fds[j].Name())
	})

	entries := make([]ir.FieldEntry, 0, len(fds))
	for _, fd := range fds {
		childPath := joinProtoPath(protoPath, string(fd.Name()))
		entries = append(entries, ir.FieldEntry{
			Name:  string(fd.Name()),
			Value: l.liftFieldValue(fd, msg.Get(fd), childPath, inRawBlock),
		})
	}
	return &ir.ObjectValue{Entries: entries}
}

func (l *liftContext) liftReflectDuration(msg protoreflect.Message, protoPath string) ir.Value {
	var sec int64
	var nanos int32
	if d, ok := msg.Interface().(*durationpb.Duration); ok {
		sec = d.GetSeconds()
		nanos = d.GetNanos()
	} else {
		fields := msg.Descriptor().Fields()
		if fd := fields.ByName("seconds"); fd != nil && msg.Has(fd) {
			sec = msg.Get(fd).Int()
		}
		if fd := fields.ByName("nanos"); fd != nil && msg.Has(fd) {
			nanos = int32(msg.Get(fd).Int())
		}
	}
	return l.normalizeDuration(sec, nanos, protoPath)
}

func (l *liftContext) liftReflectTimestamp(msg protoreflect.Message) ir.Value {
	var sec int64
	var nanos int32
	if ts, ok := msg.Interface().(*timestamppb.Timestamp); ok {
		sec = ts.GetSeconds()
		nanos = ts.GetNanos()
	} else {
		fields := msg.Descriptor().Fields()
		if fd := fields.ByName("seconds"); fd != nil && msg.Has(fd) {
			sec = msg.Get(fd).Int()
		}
		if fd := fields.ByName("nanos"); fd != nil && msg.Has(fd) {
			nanos = int32(msg.Get(fd).Int())
		}
	}
	t := (&timestamppb.Timestamp{Seconds: sec, Nanos: nanos}).AsTime().UTC()
	return &ir.StringValue{Val: t.Format("2006-01-02T15:04:05.999999999Z")}
}

func messageToAny(msg protoreflect.Message) *anypb.Any {
	if a, ok := msg.Interface().(*anypb.Any); ok {
		return a
	}
	fields := msg.Descriptor().Fields()
	var a anypb.Any
	if fd := fields.ByName("type_url"); fd != nil && msg.Has(fd) {
		a.TypeUrl = msg.Get(fd).String()
	}
	if fd := fields.ByName("value"); fd != nil && msg.Has(fd) {
		a.Value = msg.Get(fd).Bytes()
	}
	return &a
}

func readWrapperBool(msg protoreflect.Message) bool {
	if fd := msg.Descriptor().Fields().ByName("value"); fd != nil && msg.Has(fd) {
		return msg.Get(fd).Bool()
	}
	return false
}

func readWrapperInt(msg protoreflect.Message) int64 {
	if fd := msg.Descriptor().Fields().ByName("value"); fd != nil && msg.Has(fd) {
		return msg.Get(fd).Int()
	}
	return 0
}

func readWrapperUint(msg protoreflect.Message) uint64 {
	if fd := msg.Descriptor().Fields().ByName("value"); fd != nil && msg.Has(fd) {
		return msg.Get(fd).Uint()
	}
	return 0
}

func readWrapperFloat(msg protoreflect.Message) float64 {
	if fd := msg.Descriptor().Fields().ByName("value"); fd != nil && msg.Has(fd) {
		return msg.Get(fd).Float()
	}
	return 0
}

func readWrapperString(msg protoreflect.Message) string {
	if fd := msg.Descriptor().Fields().ByName("value"); fd != nil && msg.Has(fd) {
		return msg.Get(fd).String()
	}
	return ""
}

func readWrapperBytes(msg protoreflect.Message) []byte {
	if fd := msg.Descriptor().Fields().ByName("value"); fd != nil && msg.Has(fd) {
		return msg.Get(fd).Bytes()
	}
	return nil
}

// --- google.protobuf.Struct / Value / ListValue lifting ---

func liftStructPB(st *structpb.Struct) *ir.ObjectValue {
	if st == nil {
		return nil
	}
	return liftStructReflect(st.ProtoReflect())
}

func liftStructReflect(msg protoreflect.Message) *ir.ObjectValue {
	if st, ok := msg.Interface().(*structpb.Struct); ok {
		keys := make([]string, 0, len(st.GetFields()))
		for k := range st.GetFields() {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		entries := make([]ir.FieldEntry, len(keys))
		for i, k := range keys {
			entries[i] = ir.FieldEntry{
				Name:  k,
				Value: liftStructPBValue(st.Fields[k]),
			}
		}
		return &ir.ObjectValue{Entries: entries}
	}

	fd := msg.Descriptor().Fields().ByName("fields")
	if fd == nil || !msg.Has(fd) {
		return &ir.ObjectValue{}
	}
	m := msg.Get(fd).Map()
	type kv struct {
		k string
		v protoreflect.Message
	}
	items := make([]kv, 0, m.Len())
	m.Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
		items = append(items, kv{k: k.String(), v: v.Message()})
		return true
	})
	sort.Slice(items, func(i, j int) bool { return items[i].k < items[j].k })
	entries := make([]ir.FieldEntry, len(items))
	for i, it := range items {
		entries[i] = ir.FieldEntry{
			Name:  it.k,
			Value: liftStructValueReflect(it.v),
		}
	}
	return &ir.ObjectValue{Entries: entries}
}

func liftStructPBValue(v *structpb.Value) ir.Value {
	if v == nil {
		return &ir.NullValue{}
	}
	switch k := v.Kind.(type) {
	case *structpb.Value_NullValue:
		return &ir.NullValue{}
	case *structpb.Value_NumberValue:
		return structNumberToIR(k.NumberValue)
	case *structpb.Value_StringValue:
		return &ir.StringValue{Val: k.StringValue}
	case *structpb.Value_BoolValue:
		return &ir.BoolValue{Val: k.BoolValue}
	case *structpb.Value_StructValue:
		return liftStructPB(k.StructValue)
	case *structpb.Value_ListValue:
		elems := make([]ir.Value, len(k.ListValue.GetValues()))
		for i, el := range k.ListValue.GetValues() {
			elems[i] = liftStructPBValue(el)
		}
		return &ir.ListValue{Elements: elems}
	default:
		return &ir.NullValue{}
	}
}

func liftStructValueReflect(msg protoreflect.Message) ir.Value {
	if v, ok := msg.Interface().(*structpb.Value); ok {
		return liftStructPBValue(v)
	}
	fields := msg.Descriptor().Fields()
	if fd := fields.ByName("null_value"); fd != nil && msg.Has(fd) {
		return &ir.NullValue{}
	}
	if fd := fields.ByName("number_value"); fd != nil && msg.Has(fd) {
		return structNumberToIR(msg.Get(fd).Float())
	}
	if fd := fields.ByName("string_value"); fd != nil && msg.Has(fd) {
		return &ir.StringValue{Val: msg.Get(fd).String()}
	}
	if fd := fields.ByName("bool_value"); fd != nil && msg.Has(fd) {
		return &ir.BoolValue{Val: msg.Get(fd).Bool()}
	}
	if fd := fields.ByName("struct_value"); fd != nil && msg.Has(fd) {
		return liftStructReflect(msg.Get(fd).Message())
	}
	if fd := fields.ByName("list_value"); fd != nil && msg.Has(fd) {
		return liftStructListReflect(msg.Get(fd).Message())
	}
	return &ir.NullValue{}
}

func liftStructListReflect(msg protoreflect.Message) ir.Value {
	if lv, ok := msg.Interface().(*structpb.ListValue); ok {
		elems := make([]ir.Value, len(lv.GetValues()))
		for i, el := range lv.GetValues() {
			elems[i] = liftStructPBValue(el)
		}
		return &ir.ListValue{Elements: elems}
	}
	fd := msg.Descriptor().Fields().ByName("values")
	if fd == nil || !msg.Has(fd) {
		return &ir.ListValue{}
	}
	list := msg.Get(fd).List()
	elems := make([]ir.Value, list.Len())
	for i := 0; i < list.Len(); i++ {
		elems[i] = liftStructValueReflect(list.Get(i).Message())
	}
	return &ir.ListValue{Elements: elems}
}

// structNumberToIR converts a google.protobuf.Value.number_value (float64) to an
// integer IR value when it represents an exact safe integer, or FloatValue otherwise.
func structNumberToIR(f float64) ir.Value {
	if !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f && f >= -9007199254740992 && f <= 9007199254740992 {
		return &ir.IntValue{Val: int64(f)}
	}
	return &ir.FloatValue{Val: f}
}
