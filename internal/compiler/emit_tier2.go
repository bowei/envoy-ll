package compiler

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
)

func (e *emitter) emitTypedMessage(tm *ir.TypedMessage, protoPath string) proto.Message {
	if tm == nil {
		return nil
	}
	e.curProv.Record(protoPath, tm.Span)

	normURL := normalizeTypeURLPreservingDomain(tm.TypeURL)
	mt, found := e.reg.FindMessageByURL(normURL)
	if !found {
		e.dc.errf(
			CodeUnregisteredType,
			tm.Span,
			protoPath,
			"provide --descriptor-set defining this message or use an any escape block",
			"unregistered protobuf type %q in typed block",
			tm.TypeURL,
		)
		return nil
	}

	msg := mt.New()
	pop := newPopulatedTree()
	e.populateMessageFields(msg, tm.Fields, pop, protoPath)
	e.applyPassthrough(msg, tm.Passthrough, pop, protoPath, tm.Span)
	return msg.Interface()
}

func (e *emitter) populateMessageFields(msg protoreflect.Message, entries []ir.FieldEntry, pop *populatedTree, protoPath string) {
	md := msg.Descriptor()
	for _, entry := range entries {
		fieldPath := joinProtoPath(protoPath, entry.Name)
		fd := md.Fields().ByName(protoreflect.Name(entry.Name))
		if fd == nil {
			e.dc.errf(
				CodeUnknownConstruct,
				entry.Span,
				fieldPath,
				formatFieldHint(entry.Name, md),
				"unknown protobuf field %q on %s",
				entry.Name, md.FullName(),
			)
			continue
		}

		// Deprecated field warning (W3003).
		if opts, ok := fd.Options().(*descriptorpb.FieldOptions); ok && opts != nil && opts.GetDeprecated() {
			e.dc.warnf(
				CodeWarnDeprecatedField,
				entry.Span,
				fieldPath,
				"",
				"field %q on %s is deprecated in Envoy v3",
				entry.Name, md.FullName(),
			)
		}

		// Enforce oneof mutual exclusivity within TypedMessage (E3016).
		if oo := fd.ContainingOneof(); oo != nil && !oo.IsSynthetic() && pop.oneofs != nil {
			if prev, exists := pop.oneofs[oo.Name()]; exists && prev.fieldNum != fd.Number() {
				e.dc.errf(
					CodeOneofConflict,
					entry.Span,
					fieldPath,
					"conflicting field previously set at "+formatSpanLocation(prev.span),
					"field %q conflicts with another branch of oneof %q on %s",
					entry.Name, oo.Name(), md.FullName(),
				)
				continue
			}
		}

		e.curProv.Record(fieldPath, entry.Span)
		if e.assignFieldValue(msg, fd, entry.Value, fieldPath, entry.Span, false) {
			if fd.IsMap() {
				if ov, ok := entry.Value.(*ir.ObjectValue); ok {
					for _, kv := range ov.Entries {
						pop.markMapKey(fd.Number(), kv.Name, kv.Span)
					}
				}
			} else if fd.Kind() == protoreflect.MessageKind && !fd.IsList() && !isWellKnownAtomicMessage(fd.Message().FullName()) {
				// Record recursively populated child tree so sibling raw {} can still merge non-overlapping child fields.
				if ov, ok := entry.Value.(*ir.ObjectValue); ok {
					childPop := pop.ensureChild(fd.Number())
					markObjectPopulated(msg.Get(fd).Message().Descriptor(), ov, childPop)
					if oo := fd.ContainingOneof(); oo != nil && !oo.IsSynthetic() {
						pop.markOneof(oo.Name(), fd.Number(), entry.Span)
					}
				} else {
					pop.markFieldDesc(fd, entry.Span)
				}
			} else {
				pop.markFieldDesc(fd, entry.Span)
			}
		}
	}
}

func markObjectPopulated(md protoreflect.MessageDescriptor, ov *ir.ObjectValue, pop *populatedTree) {
	if md == nil || ov == nil || pop == nil {
		return
	}
	for _, fe := range ov.Entries {
		fd := md.Fields().ByName(protoreflect.Name(fe.Name))
		if fd == nil {
			continue
		}
		if fd.IsMap() {
			if sub, ok := fe.Value.(*ir.ObjectValue); ok {
				for _, kv := range sub.Entries {
					pop.markMapKey(fd.Number(), kv.Name, kv.Span)
				}
			}
			continue
		}
		if fd.Kind() == protoreflect.MessageKind && !fd.IsList() && !isWellKnownAtomicMessage(fd.Message().FullName()) {
			if sub, ok := fe.Value.(*ir.ObjectValue); ok {
				childPop := pop.ensureChild(fd.Number())
				markObjectPopulated(fd.Message(), sub, childPop)
				if oo := fd.ContainingOneof(); oo != nil && !oo.IsSynthetic() {
					pop.markOneof(oo.Name(), fd.Number(), fe.Span)
				}
				continue
			}
		}
		pop.markFieldDesc(fd, fe.Span)
	}
}

func (e *emitter) assignFieldValue(msg protoreflect.Message, fd protoreflect.FieldDescriptor, val ir.Value, fieldPath string, span diag.Span, isRaw bool) bool {
	if val == nil {
		return false
	}
	if _, isNull := val.(*ir.NullValue); isNull {
		// Null value on google.protobuf.Value is meaningful; on other fields omit/leave unset.
		if fd.Kind() == protoreflect.MessageKind && !fd.IsList() && !fd.IsMap() && fd.Message().FullName() == "google.protobuf.Value" {
			sub := msg.Mutable(fd).Message()
			e.populateStructValue(sub, val, fieldPath, span)
			return true
		}
		return false
	}

	if fd.IsMap() {
		return e.assignMapField(msg, fd, val, fieldPath, span)
	}
	if fd.IsList() {
		return e.assignListField(msg, fd, val, fieldPath, span)
	}

	switch fd.Kind() {
	case protoreflect.MessageKind:
		sub := msg.Mutable(fd).Message()
		if !e.populateSubMessage(sub, fd.Message(), val, fieldPath, span) {
			return false
		}
		return true
	case protoreflect.EnumKind:
		ev, ok := e.convertEnumValue(fd.Enum(), val, fieldPath, span)
		if !ok {
			return false
		}
		msg.Set(fd, protoreflect.ValueOfEnum(ev))
		return true
	default:
		pv, ok := e.convertScalarValue(fd.Kind(), val, fieldPath, span)
		if !ok {
			return false
		}
		msg.Set(fd, pv)
		return true
	}
}

func (e *emitter) assignListField(msg protoreflect.Message, fd protoreflect.FieldDescriptor, val ir.Value, fieldPath string, span diag.Span) bool {
	list := msg.Mutable(fd).List()
	var elems []ir.Value
	if lv, ok := val.(*ir.ListValue); ok {
		elems = lv.Elements
	} else {
		// Support repeated child block form (e.g. `virtual_hosts { ... }` inside typed/raw).
		elems = []ir.Value{val}
	}

	okAny := true
	for _, el := range elems {
		idx := list.Len()
		elemPath := joinProtoIndex(fieldPath, idx)
		elSpan := el.ValueSpan()
		if elSpan.IsZero() {
			elSpan = span
		}
		e.curProv.Record(elemPath, elSpan)

		switch fd.Kind() {
		case protoreflect.MessageKind:
			elemVal := list.NewElement()
			if e.populateSubMessage(elemVal.Message(), fd.Message(), el, elemPath, elSpan) {
				list.Append(elemVal)
			} else {
				okAny = false
			}
		case protoreflect.EnumKind:
			if ev, ok := e.convertEnumValue(fd.Enum(), el, elemPath, elSpan); ok {
				list.Append(protoreflect.ValueOfEnum(ev))
			} else {
				okAny = false
			}
		default:
			if pv, ok := e.convertScalarValue(fd.Kind(), el, elemPath, elSpan); ok {
				list.Append(pv)
			} else {
				okAny = false
			}
		}
	}
	return okAny
}

func (e *emitter) assignMapField(msg protoreflect.Message, fd protoreflect.FieldDescriptor, val ir.Value, fieldPath string, span diag.Span) bool {
	ov, ok := val.(*ir.ObjectValue)
	if !ok {
		e.dc.errf(CodeTypeMismatch, span, fieldPath, "", "expected object { ... } for map field %q", fd.Name())
		return false
	}
	m := msg.Mutable(fd).Map()
	keyDesc := fd.MapKey()
	valDesc := fd.MapValue()

	// Sort deterministically by key name.
	entries := make([]ir.FieldEntry, len(ov.Entries))
	copy(entries, ov.Entries)
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})

	allOK := true
	for _, kv := range entries {
		elemPath := joinProtoMapKey(fieldPath, keyDesc.Kind(), kv.Name)
		mk, ok := e.parseMapKey(keyDesc.Kind(), kv.Name, kv.Span, elemPath)
		if !ok {
			allOK = false
			continue
		}
		e.curProv.Record(elemPath, kv.Span)
		mv, ok := e.buildMapValue(m, valDesc, kv.Value, elemPath, kv.Span)
		if !ok {
			allOK = false
			continue
		}
		m.Set(mk, mv)
	}
	return allOK
}

func (e *emitter) buildMapValue(m protoreflect.Map, valDesc protoreflect.FieldDescriptor, val ir.Value, elemPath string, span diag.Span) (protoreflect.Value, bool) {
	switch valDesc.Kind() {
	case protoreflect.MessageKind:
		mv := m.NewValue()
		if !e.populateSubMessage(mv.Message(), valDesc.Message(), val, elemPath, span) {
			return protoreflect.Value{}, false
		}
		return mv, true
	case protoreflect.EnumKind:
		ev, ok := e.convertEnumValue(valDesc.Enum(), val, elemPath, span)
		if !ok {
			return protoreflect.Value{}, false
		}
		return protoreflect.ValueOfEnum(ev), true
	default:
		return e.convertScalarValue(valDesc.Kind(), val, elemPath, span)
	}
}

func (e *emitter) parseMapKey(kind protoreflect.Kind, raw string, span diag.Span, protoPath string) (protoreflect.MapKey, bool) {
	switch kind {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(raw).MapKey(), true
	case protoreflect.BoolKind:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			e.dc.errf(CodeTypeMismatch, span, protoPath, "use \"true\" or \"false\"", "invalid boolean map key %q", raw)
			return protoreflect.MapKey{}, false
		}
		return protoreflect.ValueOfBool(b).MapKey(), true
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil {
			code := CodeTypeMismatch
			if _, ok := err.(*strconv.NumError); ok && err.(*strconv.NumError).Err == strconv.ErrRange {
				code = CodeRangeOverflow
			}
			e.dc.errf(code, span, protoPath, "", "invalid int32 map key %q: %v", raw, err)
			return protoreflect.MapKey{}, false
		}
		return protoreflect.ValueOfInt32(int32(v)).MapKey(), true
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			code := CodeTypeMismatch
			if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
				code = CodeRangeOverflow
			}
			e.dc.errf(code, span, protoPath, "", "invalid int64 map key %q: %v", raw, err)
			return protoreflect.MapKey{}, false
		}
		return protoreflect.ValueOfInt64(v).MapKey(), true
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		v, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			code := CodeTypeMismatch
			if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
				code = CodeRangeOverflow
			}
			e.dc.errf(code, span, protoPath, "", "invalid uint32 map key %q: %v", raw, err)
			return protoreflect.MapKey{}, false
		}
		return protoreflect.ValueOfUint32(uint32(v)).MapKey(), true
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			code := CodeTypeMismatch
			if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
				code = CodeRangeOverflow
			}
			e.dc.errf(code, span, protoPath, "", "invalid uint64 map key %q: %v", raw, err)
			return protoreflect.MapKey{}, false
		}
		return protoreflect.ValueOfUint64(v).MapKey(), true
	default:
		e.dc.errf(CodeTypeMismatch, span, protoPath, "", "unsupported protobuf map key kind %v", kind)
		return protoreflect.MapKey{}, false
	}
}

func (e *emitter) populateSubMessage(sub protoreflect.Message, md protoreflect.MessageDescriptor, val ir.Value, protoPath string, span diag.Span) bool {
	fullName := md.FullName()

	switch fullName {
	case "google.protobuf.BoolValue",
		"google.protobuf.Int32Value",
		"google.protobuf.Int64Value",
		"google.protobuf.UInt32Value",
		"google.protobuf.UInt64Value",
		"google.protobuf.FloatValue",
		"google.protobuf.DoubleValue",
		"google.protobuf.StringValue",
		"google.protobuf.BytesValue":
		return e.populateWrapperMessage(sub, md, val, protoPath, span)

	case "google.protobuf.Duration":
		return e.populateDurationMessage(sub, md, val, protoPath, span)

	case "google.protobuf.Timestamp":
		return e.populateTimestampMessage(sub, md, val, protoPath, span)

	case "google.protobuf.Empty":
		if ov, ok := val.(*ir.ObjectValue); ok && len(ov.Entries) > 0 {
			e.dc.errf(CodeUnknownConstruct, span, protoPath, "", "google.protobuf.Empty accepts no fields")
			return false
		}
		return true

	case "google.protobuf.Struct":
		return e.populateStructMessage(sub, val, protoPath, span)

	case "google.protobuf.Value":
		return e.populateStructValue(sub, val, protoPath, span)

	case "google.protobuf.ListValue":
		return e.populateStructListValue(sub, val, protoPath, span)

	case "google.protobuf.Any":
		return e.populateAnyMessage(sub, val, protoPath, span)

	case "envoy.config.core.v3.DataSource":
		if dsv, ok := val.(*ir.DataSourceValue); ok && dsv.Source != nil {
			dsMsg := e.emitDataSource(dsv.Source, protoPath)
			if dsMsg == nil {
				return false
			}
			raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(dsMsg)
			if err != nil {
				e.dc.errf(CodeEncodeFailed, span, protoPath, "", "failed to marshal DataSource: %v", err)
				return false
			}
			if err := proto.Unmarshal(raw, sub.Interface()); err != nil {
				e.dc.errf(CodeEncodeFailed, span, protoPath, "", "failed to populate DataSource: %v", err)
				return false
			}
			return true
		}
	}

	// Standard nested message (including xds.type.v3.TypedStruct and udpa.type.v1.TypedStruct verbatim!).
	switch x := val.(type) {
	case *ir.ObjectValue:
		pop := newPopulatedTree()
		e.populateMessageFields(sub, x.Entries, pop, protoPath)
		return true
	case *ir.TypedMessageValue:
		if x.Message == nil {
			return false
		}
		if extractProtoFullName(x.Message.TypeURL) != string(fullName) {
			e.dc.errf(CodeTypeMismatch, span, protoPath, "", "typed message %q does not match expected message type %s", x.Message.TypeURL, fullName)
			return false
		}
		pop := newPopulatedTree()
		e.populateMessageFields(sub, x.Message.Fields, pop, protoPath)
		e.applyPassthrough(sub, x.Message.Passthrough, pop, protoPath, x.Span)
		return true
	default:
		e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected object { ... } for message %s", fullName)
		return false
	}
}

func (e *emitter) populateWrapperMessage(sub protoreflect.Message, md protoreflect.MessageDescriptor, val ir.Value, protoPath string, span diag.Span) bool {
	valFD := md.Fields().ByName("value")
	if valFD == nil {
		return false
	}
	// Accept explicit { value = ... } object form as well as direct scalar/byte-size auto-boxing.
	if ov, ok := val.(*ir.ObjectValue); ok {
		if len(ov.Entries) == 0 {
			return true
		}
		for _, fe := range ov.Entries {
			if fe.Name != "value" {
				e.dc.errf(CodeUnknownConstruct, fe.Span, joinProtoPath(protoPath, fe.Name), "", "unknown field %q on wrapper %s", fe.Name, md.FullName())
				return false
			}
			pv, ok := e.convertScalarValue(valFD.Kind(), fe.Value, protoPath, fe.Span)
			if !ok {
				return false
			}
			sub.Set(valFD, pv)
		}
		return true
	}
	pv, ok := e.convertScalarValue(valFD.Kind(), val, protoPath, span)
	if !ok {
		return false
	}
	sub.Set(valFD, pv)
	return true
}

func (e *emitter) populateDurationMessage(sub protoreflect.Message, md protoreflect.MessageDescriptor, val ir.Value, protoPath string, span diag.Span) bool {
	secFD := md.Fields().ByName("seconds")
	nanosFD := md.Fields().ByName("nanos")
	switch x := val.(type) {
	case *ir.DurationValue:
		if x.Seconds < minProtoDurationSec || x.Seconds > maxProtoDurationSec || x.Nanos < -999999999 || x.Nanos > 999999999 || (x.Seconds > 0 && x.Nanos < 0) || (x.Seconds < 0 && x.Nanos > 0) {
			e.dc.errf(CodeRangeOverflow, span, protoPath, "", "duration out of google.protobuf.Duration range")
			return false
		}
		sub.Set(secFD, protoreflect.ValueOfInt64(x.Seconds))
		sub.Set(nanosFD, protoreflect.ValueOfInt32(x.Nanos))
		return true
	case *ir.StringValue:
		dv, err := ir.ParseDurationLiteral(x.Val)
		if err != nil {
			e.dc.errf(CodeTypeMismatch, span, protoPath, "use a duration literal such as 5s or 500ms", "invalid duration string %q: %v", x.Val, err)
			return false
		}
		sub.Set(secFD, protoreflect.ValueOfInt64(dv.Seconds))
		sub.Set(nanosFD, protoreflect.ValueOfInt32(dv.Nanos))
		return true
	case *ir.ObjectValue:
		pop := newPopulatedTree()
		e.populateMessageFields(sub, x.Entries, pop, protoPath)
		return true
	default:
		e.dc.errf(CodeTypeMismatch, span, protoPath, "use a duration literal such as 5s or 500ms", "expected duration literal for google.protobuf.Duration")
		return false
	}
}

func (e *emitter) populateTimestampMessage(sub protoreflect.Message, md protoreflect.MessageDescriptor, val ir.Value, protoPath string, span diag.Span) bool {
	secFD := md.Fields().ByName("seconds")
	nanosFD := md.Fields().ByName("nanos")
	switch x := val.(type) {
	case *ir.StringValue:
		t, err := time.Parse(time.RFC3339Nano, x.Val)
		if err != nil {
			e.dc.errf(CodeTypeMismatch, span, protoPath, "use RFC 3339 format, e.g. \"2025-01-01T00:00:00Z\"", "invalid RFC 3339 timestamp %q: %v", x.Val, err)
			return false
		}
		sub.Set(secFD, protoreflect.ValueOfInt64(t.Unix()))
		sub.Set(nanosFD, protoreflect.ValueOfInt32(int32(t.Nanosecond())))
		return true
	case *ir.ObjectValue:
		pop := newPopulatedTree()
		e.populateMessageFields(sub, x.Entries, pop, protoPath)
		return true
	default:
		e.dc.errf(CodeTypeMismatch, span, protoPath, "use RFC 3339 string for google.protobuf.Timestamp", "expected RFC 3339 string for google.protobuf.Timestamp")
		return false
	}
}

func (e *emitter) populateStructMessage(sub protoreflect.Message, val ir.Value, protoPath string, span diag.Span) bool {
	ov, ok := val.(*ir.ObjectValue)
	if !ok {
		e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected object { ... } for google.protobuf.Struct")
		return false
	}
	st, err := buildStructPB(ov)
	if err != nil {
		e.dc.errf(CodeTypeMismatch, span, protoPath, "", "invalid google.protobuf.Struct value: %v", err)
		return false
	}
	return copyProtoIntoReflect(st, sub, protoPath, span, e)
}

func (e *emitter) populateStructValue(sub protoreflect.Message, val ir.Value, protoPath string, span diag.Span) bool {
	sv, err := buildValuePB(val)
	if err != nil {
		e.dc.errf(CodeTypeMismatch, span, protoPath, "", "invalid google.protobuf.Value: %v", err)
		return false
	}
	return copyProtoIntoReflect(sv, sub, protoPath, span, e)
}

func (e *emitter) populateStructListValue(sub protoreflect.Message, val ir.Value, protoPath string, span diag.Span) bool {
	lv, ok := val.(*ir.ListValue)
	if !ok {
		e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected list [...] for google.protobuf.ListValue")
		return false
	}
	slv, err := buildListValuePB(lv)
	if err != nil {
		e.dc.errf(CodeTypeMismatch, span, protoPath, "", "invalid google.protobuf.ListValue: %v", err)
		return false
	}
	return copyProtoIntoReflect(slv, sub, protoPath, span, e)
}

func copyProtoIntoReflect(src proto.Message, dst protoreflect.Message, protoPath string, span diag.Span, e *emitter) bool {
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(src)
	if err != nil {
		e.dc.errf(CodeEncodeFailed, span, protoPath, "", "failed to marshal well-known message: %v", err)
		return false
	}
	if err := proto.Unmarshal(raw, dst.Interface()); err != nil {
		e.dc.errf(CodeEncodeFailed, span, protoPath, "", "failed to populate well-known message: %v", err)
		return false
	}
	return true
}

func buildStructPB(ov *ir.ObjectValue) (*structpb.Struct, error) {
	if ov == nil {
		return &structpb.Struct{}, nil
	}
	fields := make(map[string]*structpb.Value, len(ov.Entries))
	for _, fe := range ov.Entries {
		v, err := buildValuePB(fe.Value)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", fe.Name, err)
		}
		fields[fe.Name] = v
	}
	return &structpb.Struct{Fields: fields}, nil
}

func buildListValuePB(lv *ir.ListValue) (*structpb.ListValue, error) {
	vals := make([]*structpb.Value, 0, len(lv.Elements))
	for _, el := range lv.Elements {
		v, err := buildValuePB(el)
		if err != nil {
			return nil, err
		}
		vals = append(vals, v)
	}
	return &structpb.ListValue{Values: vals}, nil
}

func buildValuePB(val ir.Value) (*structpb.Value, error) {
	switch x := val.(type) {
	case nil, *ir.NullValue:
		return structpb.NewNullValue(), nil
	case *ir.StringValue:
		return structpb.NewStringValue(x.Val), nil
	case *ir.BoolValue:
		return structpb.NewBoolValue(x.Val), nil
	case *ir.IntValue:
		return structpb.NewNumberValue(float64(x.Val)), nil
	case *ir.UintValue:
		return structpb.NewNumberValue(float64(x.Val)), nil
	case *ir.FloatValue:
		return structpb.NewNumberValue(x.Val), nil
	case *ir.ByteSizeValue:
		return structpb.NewNumberValue(float64(x.Bytes)), nil
	case *ir.DurationValue:
		return structpb.NewStringValue(formatProtoJSONDuration(x.Seconds, x.Nanos)), nil
	case *ir.EnumValue:
		if x.IsExplicitNumber {
			return structpb.NewNumberValue(float64(x.Number)), nil
		}
		return structpb.NewStringValue(x.Name), nil
	case *ir.ListValue:
		lv, err := buildListValuePB(x)
		if err != nil {
			return nil, err
		}
		return structpb.NewListValue(lv), nil
	case *ir.ObjectValue:
		st, err := buildStructPB(x)
		if err != nil {
			return nil, err
		}
		return structpb.NewStructValue(st), nil
	default:
		return nil, fmt.Errorf("unsupported value %T in google.protobuf.Struct", val)
	}
}

func (e *emitter) populateAnyMessage(sub protoreflect.Message, val ir.Value, protoPath string, span diag.Span) bool {
	var anyMsg *anypb.Any
	switch x := val.(type) {
	case *ir.TypedMessageValue:
		if x.Message == nil {
			return false
		}
		normURL := normalizeTypeURLPreservingDomain(x.Message.TypeURL)
		inner := e.emitTypedMessage(x.Message, protoPath)
		if inner == nil {
			return false
		}
		anyMsg = e.packAnyOrError(inner, normURL, protoPath, x.Span)

	case *ir.RawExtensionValue:
		if x.Extension == nil {
			return false
		}
		anyMsg = e.emitRawAny(x.Extension, protoPath)

	case *ir.ObjectValue:
		// Support raw JSON-like object containing "@type" (e.g. inside raw {}) or { type_url = ..., value = ... }.
		var atType string
		var rest []ir.FieldEntry
		for _, fe := range x.Entries {
			if fe.Name == "@type" {
				if sv, ok := fe.Value.(*ir.StringValue); ok {
					atType = sv.Val
				}
			} else {
				rest = append(rest, fe)
			}
		}
		if atType != "" {
			normURL := normalizeTypeURLPreservingDomain(atType)
			if _, found := e.reg.FindMessageByURL(normURL); found {
				tm := &ir.TypedMessage{TypeURL: normURL, Fields: rest, Span: span}
				inner := e.emitTypedMessage(tm, protoPath)
				if inner == nil {
					return false
				}
				anyMsg = e.packAnyOrError(inner, normURL, protoPath, span)
			} else {
				anyMsg = e.emitRawAny(&ir.RawExtension{
					TypeURL:    normURL,
					Encoding:   ir.EncodingJSON,
					JSONFields: rest,
					Span:       span,
				}, protoPath)
			}
		} else {
			// Check for nested typed/any/any_raw block entry lowered as ObjectValue.
			if len(x.Entries) == 1 {
				switch inner := x.Entries[0].Value.(type) {
				case *ir.TypedMessageValue, *ir.RawExtensionValue:
					return e.populateAnyMessage(sub, inner, protoPath, span)
				}
			}
			e.dc.errf(
				CodeTypeMismatch,
				span,
				protoPath,
				"use typed \"<type_url>\" { ... }, any \"<type_url>\" { ... }, or any_raw \"<type_url>\" { value_base64 = \"...\" }",
				"expected typed/any/any_raw block for google.protobuf.Any field",
			)
			return false
		}

	default:
		e.dc.errf(
			CodeTypeMismatch,
			span,
			protoPath,
			"use typed \"<type_url>\" { ... }, any \"<type_url>\" { ... }, or any_raw \"<type_url>\" { value_base64 = \"...\" }",
			"expected typed/any/any_raw block for google.protobuf.Any field",
		)
		return false
	}

	if anyMsg == nil {
		return false
	}
	writeAnyToReflect(sub, anyMsg.TypeUrl, anyMsg.Value)
	return true
}

func writeAnyToReflect(msg protoreflect.Message, typeURL string, val []byte) {
	if a, ok := msg.Interface().(*anypb.Any); ok {
		a.TypeUrl = typeURL
		a.Value = val
		return
	}
	fields := msg.Descriptor().Fields()
	if fd := fields.ByName("type_url"); fd != nil {
		msg.Set(fd, protoreflect.ValueOfString(typeURL))
	}
	if fd := fields.ByName("value"); fd != nil && len(val) > 0 {
		msg.Set(fd, protoreflect.ValueOfBytes(val))
	}
}

func (e *emitter) convertEnumValue(ed protoreflect.EnumDescriptor, val ir.Value, protoPath string, span diag.Span) (protoreflect.EnumNumber, bool) {
	switch x := val.(type) {
	case *ir.EnumValue:
		if x.IsExplicitNumber {
			return protoreflect.EnumNumber(x.Number), true
		}
		ev := ed.Values().ByName(protoreflect.Name(x.Name))
		if ev == nil {
			e.dc.errf(
				CodeTypeMismatch,
				span,
				protoPath,
				"valid values: "+strings.Join(enumValueNames(ed), ", "),
				"unknown enum value %q for %s",
				x.Name, ed.FullName(),
			)
			return 0, false
		}
		return ev.Number(), true

	case *ir.StringValue:
		ev := ed.Values().ByName(protoreflect.Name(x.Val))
		if ev == nil {
			e.dc.errf(
				CodeTypeMismatch,
				span,
				protoPath,
				"valid values: "+strings.Join(enumValueNames(ed), ", "),
				"unknown enum value %q for %s",
				x.Val, ed.FullName(),
			)
			return 0, false
		}
		return ev.Number(), true

	case *ir.IntValue:
		if x.Val < math.MinInt32 || x.Val > math.MaxInt32 {
			e.dc.errf(CodeRangeOverflow, span, protoPath, "", "enum number %d overflows int32", x.Val)
			return 0, false
		}
		return protoreflect.EnumNumber(x.Val), true

	default:
		e.dc.errf(
			CodeTypeMismatch,
			span,
			protoPath,
			"valid values: "+strings.Join(enumValueNames(ed), ", "),
			"expected enum value for %s",
			ed.FullName(),
		)
		return 0, false
	}
}

func (e *emitter) convertScalarValue(kind protoreflect.Kind, val ir.Value, protoPath string, span diag.Span) (protoreflect.Value, bool) {
	switch kind {
	case protoreflect.BoolKind:
		bv, ok := val.(*ir.BoolValue)
		if !ok {
			e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected boolean value")
			return protoreflect.Value{}, false
		}
		return protoreflect.ValueOfBool(bv.Val), true

	case protoreflect.StringKind:
		sv, ok := val.(*ir.StringValue)
		if !ok {
			e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected string value")
			return protoreflect.Value{}, false
		}
		return protoreflect.ValueOfString(sv.Val), true

	case protoreflect.BytesKind:
		sv, ok := val.(*ir.StringValue)
		if !ok {
			e.dc.errf(CodeTypeMismatch, span, protoPath, "encode bytes as RFC 4648 base64 string", "expected base64 string for bytes field")
			return protoreflect.Value{}, false
		}
		dec, err := decodeStrictBase64(sv.Val)
		if err != nil {
			e.dc.errf(CodeInvalidWirePayload, span, protoPath, "provide valid RFC 4648 standard base64", "invalid base64 in bytes field: %v", err)
			return protoreflect.Value{}, false
		}
		return protoreflect.ValueOfBytes(dec), true

	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		switch x := val.(type) {
		case *ir.IntValue:
			if x.Val < math.MinInt32 || x.Val > math.MaxInt32 {
				e.dc.errf(CodeRangeOverflow, span, protoPath, "", "integer %d overflows int32", x.Val)
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfInt32(int32(x.Val)), true
		case *ir.UintValue:
			if x.Val > math.MaxInt32 {
				e.dc.errf(CodeRangeOverflow, span, protoPath, "", "integer %d overflows int32", x.Val)
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfInt32(int32(x.Val)), true
		case *ir.ByteSizeValue:
			if x.Bytes > math.MaxInt32 {
				e.dc.errf(CodeRangeOverflow, span, protoPath, "", "byte-size %q (%d bytes) overflows int32", x.Raw, x.Bytes)
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfInt32(int32(x.Bytes)), true
		default:
			e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected int32 value")
			return protoreflect.Value{}, false
		}

	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		switch x := val.(type) {
		case *ir.IntValue:
			return protoreflect.ValueOfInt64(x.Val), true
		case *ir.UintValue:
			if x.Val > math.MaxInt64 {
				e.dc.errf(CodeRangeOverflow, span, protoPath, "", "integer %d overflows int64", x.Val)
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfInt64(int64(x.Val)), true
		case *ir.ByteSizeValue:
			if x.Bytes > math.MaxInt64 {
				e.dc.errf(CodeRangeOverflow, span, protoPath, "", "byte-size %q (%d bytes) overflows int64", x.Raw, x.Bytes)
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfInt64(int64(x.Bytes)), true
		default:
			e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected int64 value")
			return protoreflect.Value{}, false
		}

	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		switch x := val.(type) {
		case *ir.IntValue:
			if x.Val < 0 || x.Val > math.MaxUint32 {
				e.dc.errf(CodeRangeOverflow, span, protoPath, "", "integer %d out of uint32 range [0, 4294967295]", x.Val)
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfUint32(uint32(x.Val)), true
		case *ir.UintValue:
			if x.Val > math.MaxUint32 {
				e.dc.errf(CodeRangeOverflow, span, protoPath, "", "integer %d overflows uint32", x.Val)
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfUint32(uint32(x.Val)), true
		case *ir.ByteSizeValue:
			if x.Bytes > math.MaxUint32 {
				e.dc.errf(CodeRangeOverflow, span, protoPath, "", "byte-size %q (%d bytes) overflows uint32", x.Raw, x.Bytes)
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfUint32(uint32(x.Bytes)), true
		default:
			e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected uint32 value")
			return protoreflect.Value{}, false
		}

	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		switch x := val.(type) {
		case *ir.IntValue:
			if x.Val < 0 {
				e.dc.errf(CodeRangeOverflow, span, protoPath, "", "negative integer %d out of uint64 range", x.Val)
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfUint64(uint64(x.Val)), true
		case *ir.UintValue:
			return protoreflect.ValueOfUint64(x.Val), true
		case *ir.ByteSizeValue:
			return protoreflect.ValueOfUint64(x.Bytes), true
		default:
			e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected uint64 value")
			return protoreflect.Value{}, false
		}

	case protoreflect.FloatKind:
		switch x := val.(type) {
		case *ir.FloatValue:
			if math.Abs(x.Val) > math.MaxFloat32 {
				e.dc.errf(CodeRangeOverflow, span, protoPath, "", "float %v overflows float32", x.Val)
				return protoreflect.Value{}, false
			}
			return protoreflect.ValueOfFloat32(float32(x.Val)), true
		case *ir.IntValue:
			return protoreflect.ValueOfFloat32(float32(x.Val)), true
		case *ir.UintValue:
			return protoreflect.ValueOfFloat32(float32(x.Val)), true
		default:
			e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected float32 value")
			return protoreflect.Value{}, false
		}

	case protoreflect.DoubleKind:
		switch x := val.(type) {
		case *ir.FloatValue:
			return protoreflect.ValueOfFloat64(x.Val), true
		case *ir.IntValue:
			return protoreflect.ValueOfFloat64(float64(x.Val)), true
		case *ir.UintValue:
			return protoreflect.ValueOfFloat64(float64(x.Val)), true
		default:
			e.dc.errf(CodeTypeMismatch, span, protoPath, "", "expected float64 value")
			return protoreflect.Value{}, false
		}

	default:
		e.dc.errf(CodeTypeMismatch, span, protoPath, "", "unsupported protobuf scalar kind %v", kind)
		return protoreflect.Value{}, false
	}
}
