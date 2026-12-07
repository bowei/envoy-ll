package compiler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/anypb"
)

// applyPassthrough applies Tier-2 schema-native ExtraFields, Tier-3 raw {}
// reflection overlays (with recursive non-overlapping submessage merge and
// strict E3008/E3009 guards), and attaches raw protobuf unknown_fields {} via
// protoreflect.Message.SetUnknown.
func (e *emitter) applyPassthrough(msg protoreflect.Message, pt ir.Passthrough, pop *populatedTree, protoPath string, ownerSpan diag.Span) {
	if !msg.IsValid() {
		return
	}
	if pop == nil {
		pop = newPopulatedTree()
	}

	if len(pt.ExtraFields) > 0 {
		e.applyOverlayEntries(msg, pt.ExtraFields, pop, protoPath, false)
	}

	if len(pt.RawFields) > 0 {
		e.applyOverlayEntries(msg, pt.RawFields, pop, protoPath, true)
	}

	if len(pt.UnknownFields) > 0 {
		e.applyUnknownFields(msg, pt.UnknownFields, protoPath, ownerSpan)
	}
}

func (e *emitter) applyOverlayEntries(msg protoreflect.Message, entries []ir.FieldEntry, pop *populatedTree, protoPath string, isRaw bool) {
	md := msg.Descriptor()
	for _, entry := range entries {
		fieldPath := joinProtoPath(protoPath, entry.Name)
		fd := md.Fields().ByName(protoreflect.Name(entry.Name))
		if fd == nil {
			if isRaw && e.opts.AllowUnknownRawFields {
				e.dc.warnf(
					CodeWarnUnknownRawOmitted,
					entry.Span,
					fieldPath,
					"load a --descriptor-set defining this field so it can be serialized",
					"unknown raw field %q on %s has no descriptor field number and will be omitted from serialized output",
					entry.Name, md.FullName(),
				)
				continue
			}
			hint := "load a --descriptor-set defining it or check field spelling"
			if sugg := suggestSimilar(entry.Name, fieldNamesOfDescriptor(md), 2); len(sugg) > 0 {
				hint = fmt.Sprintf("did you mean %s? (or load a --descriptor-set)", strings.Join(sugg, ", "))
			}
			code := CodeUnknownRawField
			if !isRaw {
				code = CodeUnknownConstruct
			}
			e.dc.errf(
				code,
				entry.Span,
				fieldPath,
				hint,
				"unknown protobuf field %q on %s",
				entry.Name, md.FullName(),
			)
			continue
		}

		// Check deprecated field option (W3003).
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

		// 1. Check oneof conflicts.
		if oo := fd.ContainingOneof(); oo != nil && !oo.IsSynthetic() && pop.oneofs != nil {
			if prev, exists := pop.oneofs[oo.Name()]; exists {
				if prev.fieldNum != fd.Number() {
					e.dc.errf(
						CodeRawCollision,
						entry.Span,
						fieldPath,
						"remove conflicting raw field or the Tier-1 attribute at "+formatSpanLocation(prev.span),
						"raw field %q conflicts with oneof %q already populated at %s",
						entry.Name, oo.Name(), formatSpanLocation(prev.span),
					)
					continue
				}
				// Same field in oneof: allow ONLY if it is a singular non-well-known message already tracked as a child.
				if !(fd.Kind() == protoreflect.MessageKind && !fd.IsList() && !fd.IsMap() && !isWellKnownAtomicMessage(fd.Message().FullName()) && pop.children != nil && pop.children[fd.Number()] != nil) {
					e.dc.errf(
						CodeRawCollision,
						entry.Span,
						fieldPath,
						"remove duplicate raw field or the attribute at "+formatSpanLocation(prev.span),
						"raw field %q collides with field already set at %s",
						entry.Name, formatSpanLocation(prev.span),
					)
					continue
				}
			}
		}

		// 2. Map field: merge non-overlapping keys, reject colliding keys with E3008.
		if fd.IsMap() {
			e.applyRawMapField(msg, fd, entry, pop, fieldPath)
			continue
		}

		// 3. Singular non-well-known message field: recursive non-overlapping submessage merge!
		if fd.Kind() == protoreflect.MessageKind && !fd.IsList() && !isWellKnownAtomicMessage(fd.Message().FullName()) {
			if prevSpan, atomicallySet := pop.fields[fd.Number()]; atomicallySet {
				e.dc.errf(
					CodeRawCollision,
					entry.Span,
					fieldPath,
					"remove conflicting raw field or the attribute at "+formatSpanLocation(prevSpan),
					"raw field %q collides with field already set at %s",
					entry.Name, formatSpanLocation(prevSpan),
				)
				continue
			}
			ov, ok := entry.Value.(*ir.ObjectValue)
			if !ok {
				e.dc.errf(
					CodeTypeMismatch,
					entry.Span,
					fieldPath,
					"use an object/block { ... } for message field "+entry.Name,
					"expected object/block for message field %q in raw {}",
					entry.Name,
				)
				continue
			}
			childPop := pop.ensureChild(fd.Number())
			if oo := fd.ContainingOneof(); oo != nil && !oo.IsSynthetic() {
				pop.markOneof(oo.Name(), fd.Number(), entry.Span)
			}
			e.curProv.Record(fieldPath, entry.Span)
			childMsg := msg.Mutable(fd).Message()
			e.applyOverlayEntries(childMsg, ov.Entries, childPop, fieldPath, isRaw)
			continue
		}

		// 4. Leaf scalar / enum / well-known atomic message / repeated list field: strict collision check.
		if prevSpan, exists := pop.fields[fd.Number()]; exists {
			e.dc.errf(
				CodeRawCollision,
				entry.Span,
				fieldPath,
				"remove conflicting raw field or the attribute at "+formatSpanLocation(prevSpan),
				"raw field %q collides with field already set at %s",
				entry.Name, formatSpanLocation(prevSpan),
			)
			continue
		}

		e.curProv.Record(fieldPath, entry.Span)
		if e.assignFieldValue(msg, fd, entry.Value, fieldPath, entry.Span, isRaw) {
			pop.markFieldDesc(fd, entry.Span)
		}
	}
}

func (e *emitter) applyRawMapField(msg protoreflect.Message, fd protoreflect.FieldDescriptor, entry ir.FieldEntry, pop *populatedTree, fieldPath string) {
	ov, ok := entry.Value.(*ir.ObjectValue)
	if !ok {
		e.dc.errf(CodeTypeMismatch, entry.Span, fieldPath, "", "expected object { ... } for map field %q in raw {}", entry.Name)
		return
	}
	e.curProv.Record(fieldPath, entry.Span)
	m := msg.Mutable(fd).Map()
	keyDesc := fd.MapKey()
	valDesc := fd.MapValue()

	// Sort entries deterministically by key name.
	entries := make([]ir.FieldEntry, len(ov.Entries))
	copy(entries, ov.Entries)
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})

	for _, kv := range entries {
		elemPath := joinProtoMapKey(fieldPath, keyDesc.Kind(), kv.Name)
		if pop.mapKeys != nil && pop.mapKeys[fd.Number()] != nil {
			if prevSpan, exists := pop.mapKeys[fd.Number()][kv.Name]; exists {
				e.dc.errf(
					CodeRawCollision,
					kv.Span,
					elemPath,
					"remove conflicting map key or the entry at "+formatSpanLocation(prevSpan),
					"raw map key %q on field %q collides with key already set at %s",
					kv.Name, entry.Name, formatSpanLocation(prevSpan),
				)
				continue
			}
		}
		mk, ok := e.parseMapKey(keyDesc.Kind(), kv.Name, kv.Span, elemPath)
		if !ok {
			continue
		}
		e.curProv.Record(elemPath, kv.Span)
		mv, ok := e.buildMapValue(m, valDesc, kv.Value, elemPath, kv.Span)
		if !ok {
			continue
		}
		m.Set(mk, mv)
		pop.markMapKey(fd.Number(), kv.Name, kv.Span)
	}
}

func (e *emitter) applyUnknownFields(msg protoreflect.Message, ufs []ir.UnknownField, protoPath string, ownerSpan diag.Span) {
	var buf []byte
	for _, uf := range ufs {
		if uf.Number < 1 || int64(uf.Number) > maxProtoFieldNum || (uf.Number >= 19000 && uf.Number <= 19999) {
			e.dc.errf(CodeInvalidWirePayload, ownerSpan, protoPath, "", "invalid unknown_fields field number %d", uf.Number)
			continue
		}
		switch uf.WireType {
		case 0, 1, 2, 3, 5:
		default:
			e.dc.errf(CodeInvalidWirePayload, ownerSpan, protoPath, "", "invalid unknown_fields wire_type %d", uf.WireType)
			continue
		}
		n := protowire.ConsumeFieldValue(protowire.Number(uf.Number), protowire.Type(uf.WireType), uf.Data)
		if n < 0 || n != len(uf.Data) {
			e.dc.errf(
				CodeInvalidWirePayload,
				ownerSpan,
				protoPath,
				"UnknownField.Data must hold the exact post-tag wire value bytes returned by protowire.ConsumeFieldValue",
				"malformed unknown_fields wire payload for field %d (wire_type %d)",
				uf.Number, uf.WireType,
			)
			continue
		}
		buf = protowire.AppendTag(buf, protowire.Number(uf.Number), protowire.Type(uf.WireType))
		buf = append(buf, uf.Data...)
	}
	if len(buf) > 0 {
		existing := msg.GetUnknown()
		combined := make([]byte, 0, len(existing)+len(buf))
		combined = append(combined, existing...)
		combined = append(combined, buf...)
		msg.SetUnknown(combined)
	}
}

// emitRawAny handles Tier-3 `any "<url>" { ... }` and `any_raw "<url>" { value_base64 = "..." }`.
func (e *emitter) emitRawAny(ext *ir.RawExtension, protoPath string) *anypb.Any {
	if ext == nil {
		return nil
	}
	e.curProv.Record(protoPath, ext.Span)
	normURL := normalizeTypeURLPreservingDomain(ext.TypeURL)

	switch ext.Encoding {
	case ir.EncodingJSON:
		// Case A: Type IS registered in SchemaRegistry -> emit I3002 and delegate to Tier-2!
		if _, found := e.reg.FindMessageByURL(normURL); found {
			e.dc.infof(
				CodeInfoAnyRegistered,
				ext.Span,
				protoPath,
				fmt.Sprintf("consider replacing 'any %q' with 'typed %q'", ext.TypeURL, ext.TypeURL),
				"type %q is registered in SchemaRegistry; compiling via Tier-2 schema reflection",
				normURL,
			)
			tm := &ir.TypedMessage{
				TypeURL: normURL,
				Fields:  ext.JSONFields,
				Span:    ext.Span,
			}
			msg := e.emitTypedMessage(tm, protoPath)
			if msg == nil {
				return nil
			}
			return e.packAnyOrError(msg, normURL, protoPath, ext.Span)
		}

		// Case B: Unregistered type.
		if !e.opts.AllowUnresolved {
			e.dc.errf(
				CodeUnregisteredType,
				ext.Span,
				protoPath,
				"provide --descriptor-set defining this type or enable AllowUnresolved",
				"unregistered @type %q disallowed when AllowUnresolved is false",
				normURL,
			)
			return nil
		}

		rawJSON, err := encodeFieldEntriesCanonicalJSON(ext.JSONFields)
		if err != nil {
			e.dc.errf(CodeEncodeFailed, ext.Span, protoPath, "", "failed to encode any %q JSON payload: %v", normURL, err)
			return nil
		}

		e.addUnregisteredOverlay(schema.UnregisteredAnyOverlay{
			ProtoPath: protoPath,
			TypeURL:   normURL,
			RawJSON:   json.RawMessage(rawJSON),
		})
		return &anypb.Any{
			TypeUrl: normURL,
			Value:   nil,
		}

	case ir.EncodingWireBytes:
		// Preserve exact raw bytes on the Any slot.
		if _, found := e.reg.FindMessageByURL(normURL); !found {
			e.recordRawAny(protoPath, normURL, ext.Span)
		}
		return &anypb.Any{
			TypeUrl: normURL,
			Value:   bytes.Clone(ext.RawBytes),
		}

	default:
		e.dc.errf(CodeInvalidWirePayload, ext.Span, protoPath, "", "invalid RawExtension encoding %d", ext.Encoding)
		return nil
	}
}

// encodeFieldEntriesCanonicalJSON deterministically serializes []ir.FieldEntry
// into canonical sorted JSON object bytes preserving exact int64/uint64 lexical
// precision (never converting through float64) and excluding "@type".
func encodeFieldEntriesCanonicalJSON(entries []ir.FieldEntry) ([]byte, error) {
	sorted := make([]ir.FieldEntry, 0, len(entries))
	for _, fe := range entries {
		if fe.Name == "@type" {
			continue
		}
		sorted = append(sorted, fe)
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Name < sorted[j].Name
	})

	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, fe := range sorted {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(fe.Name)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		if err := writeIRValueJSON(&buf, fe.Value); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func writeIRValueJSON(buf *bytes.Buffer, v ir.Value) error {
	switch x := v.(type) {
	case nil, *ir.NullValue:
		buf.WriteString("null")
	case *ir.StringValue:
		b, err := json.Marshal(x.Val)
		if err != nil {
			return err
		}
		buf.Write(b)
	case *ir.IntValue:
		buf.WriteString(strconv.FormatInt(x.Val, 10))
	case *ir.UintValue:
		buf.WriteString(strconv.FormatUint(x.Val, 10))
	case *ir.FloatValue:
		b, err := json.Marshal(x.Val)
		if err != nil {
			return err
		}
		buf.Write(b)
	case *ir.BoolValue:
		if x.Val {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case *ir.EnumValue:
		if x.IsExplicitNumber {
			buf.WriteString(strconv.FormatInt(int64(x.Number), 10))
		} else {
			b, err := json.Marshal(x.Name)
			if err != nil {
				return err
			}
			buf.Write(b)
		}
	case *ir.DurationValue:
		b, err := json.Marshal(formatProtoJSONDuration(x.Seconds, x.Nanos))
		if err != nil {
			return err
		}
		buf.Write(b)
	case *ir.ByteSizeValue:
		buf.WriteString(strconv.FormatUint(x.Bytes, 10))
	case *ir.ListValue:
		buf.WriteByte('[')
		for i, el := range x.Elements {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeIRValueJSON(buf, el); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case *ir.ObjectValue:
		b, err := encodeFieldEntriesCanonicalJSON(x.Entries)
		if err != nil {
			return err
		}
		buf.Write(b)
	case *ir.DataSourceValue:
		ds := x.Source
		if ds == nil {
			buf.WriteString("null")
			return nil
		}
		var entries []ir.FieldEntry
		switch ds.Kind {
		case ir.DataSourceFilename:
			entries = append(entries, ir.FieldEntry{Name: "filename", Value: &ir.StringValue{Val: ds.Value}})
		case ir.DataSourceInlineString:
			entries = append(entries, ir.FieldEntry{Name: "inline_string", Value: &ir.StringValue{Val: ds.Value}})
		case ir.DataSourceInlineBytes:
			entries = append(entries, ir.FieldEntry{Name: "inline_bytes", Value: &ir.StringValue{Val: base64.StdEncoding.EncodeToString(ds.Bytes)}})
		case ir.DataSourceEnvironmentVariable:
			entries = append(entries, ir.FieldEntry{Name: "environment_variable", Value: &ir.StringValue{Val: ds.Value}})
		}
		b, err := encodeFieldEntriesCanonicalJSON(entries)
		if err != nil {
			return err
		}
		buf.Write(b)
	case *ir.TypedMessageValue:
		if x.Message == nil {
			buf.WriteString("null")
			return nil
		}
		return writeTypedOrRawAnyJSON(buf, normalizeTypeURLPreservingDomain(x.Message.TypeURL), x.Message.Fields)
	case *ir.RawExtensionValue:
		if x.Extension == nil {
			buf.WriteString("null")
			return nil
		}
		return writeTypedOrRawAnyJSON(buf, normalizeTypeURLPreservingDomain(x.Extension.TypeURL), x.Extension.JSONFields)
	default:
		return fmt.Errorf("unsupported IR value %T in JSON payload", v)
	}
	return nil
}

func writeTypedOrRawAnyJSON(buf *bytes.Buffer, typeURL string, fields []ir.FieldEntry) error {
	sorted := make([]ir.FieldEntry, 0, len(fields))
	for _, fe := range fields {
		if fe.Name == "@type" {
			continue
		}
		sorted = append(sorted, fe)
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Name < sorted[j].Name
	})
	buf.WriteString(`{"@type":`)
	tb, err := json.Marshal(typeURL)
	if err != nil {
		return err
	}
	buf.Write(tb)
	for _, fe := range sorted {
		buf.WriteByte(',')
		kb, err := json.Marshal(fe.Name)
		if err != nil {
			return err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		if err := writeIRValueJSON(buf, fe.Value); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

func formatProtoJSONDuration(sec int64, nanos int32) string {
	if sec == 0 && nanos == 0 {
		return "0s"
	}
	neg := sec < 0 || nanos < 0
	var absSec uint64
	if sec < 0 {
		absSec = uint64(-(sec + 1)) + 1
	} else {
		absSec = uint64(sec)
	}
	var absNanos uint32
	if nanos < 0 {
		absNanos = uint32(-int64(nanos))
	} else {
		absNanos = uint32(nanos)
	}
	var out string
	if absNanos == 0 {
		out = fmt.Sprintf("%ds", absSec)
	} else {
		frac := strings.TrimRight(fmt.Sprintf("%09d", absNanos), "0")
		out = fmt.Sprintf("%d.%ss", absSec, frac)
	}
	if neg {
		return "-" + out
	}
	return out
}
