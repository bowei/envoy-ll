package schema

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
)

// ProtoPathStepKind classifies a single navigation step in a canonical ProtoPath.
type ProtoPathStepKind uint8

const (
	StepField ProtoPathStepKind = iota
	StepListIndex
	StepMapKey
)

// ProtoPathStep represents one parsed segment of a canonical ProtoPath
// (field name, repeated index, or map key).
type ProtoPathStep struct {
	Kind      ProtoPathStepKind
	Field     string
	ListIndex int
	MapKeyRaw string
}

// JoinProtoField appends a canonical snake_case field name to prefix.
func JoinProtoField(prefix, field string) string {
	if prefix == "" {
		return field
	}
	if field == "" {
		return prefix
	}
	return prefix + "." + field
}

// JoinProtoIndex appends a repeated-element index suffix ("[idx]") to prefix.
func JoinProtoIndex(prefix string, idx int) string {
	return prefix + "[" + strconv.Itoa(idx) + "]"
}

// EncodeJSONString encodes s as a JSON string literal with HTML escaping
// disabled (<, >, & preserved verbatim).
func EncodeJSONString(s string) string {
	var buf bytes.Buffer
	writeJSONString(&buf, s)
	return buf.String()
}

// FormatMapKeySuffix formats a canonical ProtoPath map-key suffix:
// ["escaped"] for string keys, [404]/[true] for integer/bool keys.
func FormatMapKeySuffix(keyKind protoreflect.Kind, rawKey string) string {
	switch keyKind {
	case protoreflect.StringKind:
		var buf bytes.Buffer
		buf.WriteByte('[')
		writeJSONString(&buf, rawKey)
		buf.WriteByte(']')
		return buf.String()
	default:
		return "[" + rawKey + "]"
	}
}

// FormatReflectMapKeySuffix formats a protoreflect.MapKey as a canonical
// ProtoPath map-key suffix.
func FormatReflectMapKeySuffix(keyKind protoreflect.Kind, key protoreflect.MapKey) string {
	switch keyKind {
	case protoreflect.StringKind:
		return FormatMapKeySuffix(keyKind, key.String())
	case protoreflect.BoolKind:
		return "[" + strconv.FormatBool(key.Bool()) + "]"
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return "[" + strconv.FormatInt(key.Int(), 10) + "]"
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return "[" + strconv.FormatUint(key.Uint(), 10) + "]"
	default:
		return "[" + key.String() + "]"
	}
}

// JoinProtoMapKey appends a canonical map-key suffix to prefix.
func JoinProtoMapKey(prefix string, keyKind protoreflect.Kind, rawKey string) string {
	return prefix + FormatMapKeySuffix(keyKind, rawKey)
}

// ParseProtoPath parses a canonical ProtoPath according to §2.4.2 EBNF,
// properly handling JSON-escaped string map keys containing '.', '[', ']'.
func ParseProtoPath(path string) ([]ProtoPathStep, error) {
	if path == "" {
		return nil, nil
	}
	var steps []ProtoPathStep
	i := 0
	n := len(path)
	for i < n {
		if len(steps) > 0 {
			if path[i] != '.' {
				return nil, fmt.Errorf("expected '.' at offset %d in %q", i, path)
			}
			i++
			if i >= n {
				return nil, fmt.Errorf("trailing '.' in %q", path)
			}
		}

		// Parse field_name up to '.' or '['.
		start := i
		for i < n && path[i] != '.' && path[i] != '[' {
			i++
		}
		if i == start {
			return nil, fmt.Errorf("empty field segment at offset %d in %q", start, path)
		}
		steps = append(steps, ProtoPathStep{
			Kind:  StepField,
			Field: path[start:i],
		})

		// Parse zero or more index_suffix brackets.
		for i < n && path[i] == '[' {
			i++ // consume '['
			if i >= n {
				return nil, fmt.Errorf("unterminated '[' in %q", path)
			}
			if path[i] == '"' {
				// JSON quoted string map key.
				strStart := i
				i++
				escaped := false
				closed := false
				for i < n {
					c := path[i]
					if escaped {
						escaped = false
						i++
						continue
					}
					if c == '\\' {
						escaped = true
						i++
						continue
					}
					if c == '"' {
						i++
						closed = true
						break
					}
					i++
				}
				if !closed || i >= n || path[i] != ']' {
					return nil, fmt.Errorf("unterminated quoted map key in %q", path)
				}
				var decoded string
				if err := json.Unmarshal([]byte(path[strStart:i]), &decoded); err != nil {
					return nil, fmt.Errorf("invalid JSON map key in %q: %w", path, err)
				}
				i++ // consume ']'
				steps = append(steps, ProtoPathStep{
					Kind:      StepMapKey,
					MapKeyRaw: decoded,
				})
			} else {
				litStart := i
				for i < n && path[i] != ']' {
					i++
				}
				if i >= n || path[i] != ']' {
					return nil, fmt.Errorf("unterminated '[' in %q", path)
				}
				lit := path[litStart:i]
				i++ // consume ']'
				if lit == "" {
					return nil, fmt.Errorf("empty bracket suffix in %q", path)
				}
				if idx, err := strconv.Atoi(lit); err == nil && idx >= 0 && !strings.HasPrefix(lit, "+") && !strings.HasPrefix(lit, "-") {
					steps = append(steps, ProtoPathStep{
						Kind:      StepListIndex,
						ListIndex: idx,
						MapKeyRaw: lit,
					})
				} else {
					steps = append(steps, ProtoPathStep{
						Kind:      StepMapKey,
						MapKeyRaw: lit,
					})
				}
			}
		}
	}
	return steps, nil
}

// ParseProtoMapKey converts a lexical map key string to a protoreflect.MapKey
// of the given protobuf scalar key kind.
func ParseProtoMapKey(kind protoreflect.Kind, raw string) (protoreflect.MapKey, error) {
	switch kind {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(raw).MapKey(), nil
	case protoreflect.BoolKind:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfBool(b).MapKey(), nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfInt32(int32(v)).MapKey(), nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfInt64(v).MapKey(), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		v, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfUint32(uint32(v)).MapKey(), nil
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfUint64(v).MapKey(), nil
	default:
		return protoreflect.MapKey{}, fmt.Errorf("unsupported map key kind %v", kind)
	}
}

// ReadAnyFields extracts (type_url, value) from either a concrete *anypb.Any
// or a dynamic google.protobuf.Any protoreflect.Message.
func ReadAnyFields(msg protoreflect.Message) (string, []byte) {
	if msg == nil {
		return "", nil
	}
	if a, ok := msg.Interface().(*anypb.Any); ok {
		return a.GetTypeUrl(), a.GetValue()
	}
	fields := msg.Descriptor().Fields()
	var typeURL string
	var val []byte
	if fd := fields.ByNumber(1); fd != nil && msg.Has(fd) {
		typeURL = msg.Get(fd).String()
	}
	if fd := fields.ByNumber(2); fd != nil && msg.Has(fd) {
		val = msg.Get(fd).Bytes()
	}
	return typeURL, val
}

// WriteAnyFields populates (type_url, value) on either a concrete *anypb.Any
// or a dynamic google.protobuf.Any protoreflect.Message.
func WriteAnyFields(msg protoreflect.Message, typeURL string, val []byte) {
	if msg == nil {
		return
	}
	if a, ok := msg.Interface().(*anypb.Any); ok {
		a.TypeUrl = typeURL
		a.Value = val
		return
	}
	fields := msg.Descriptor().Fields()
	if fd := fields.ByNumber(1); fd != nil {
		if typeURL == "" {
			msg.Clear(fd)
		} else {
			msg.Set(fd, protoreflect.ValueOfString(typeURL))
		}
	}
	if fd := fields.ByNumber(2); fd != nil {
		if len(val) == 0 {
			msg.Clear(fd)
		} else {
			msg.Set(fd, protoreflect.ValueOfBytes(val))
		}
	}
}

// UnpackAny resolves a.GetTypeUrl() in reg and unmarshals a.GetValue() into
// the concrete or dynamic protobuf message type.
func UnpackAny(a *anypb.Any, reg *SchemaRegistry) (proto.Message, error) {
	if a == nil {
		return nil, fmt.Errorf("nil Any")
	}
	mt, ok := reg.FindMessageByURL(a.GetTypeUrl())
	if !ok {
		return nil, fmt.Errorf("unregistered type %q", a.GetTypeUrl())
	}
	msg := mt.New().Interface()
	if err := proto.Unmarshal(a.GetValue(), msg); err != nil {
		return nil, err
	}
	return msg, nil
}

// UnknownWireField represents a single parsed unknown protobuf wire-format entry
// storing the exact post-tag wire value bytes.
type UnknownWireField struct {
	Number     protowire.Number
	Type       protowire.Type
	ValueBytes []byte
}

// ParseUnknownWireFields parses raw unknown protobuf wire bytes into ordered
// UnknownWireField entries using protowire.ConsumeTag / ConsumeFieldValue.
func ParseUnknownWireFields(raw protoreflect.RawFields) ([]UnknownWireField, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out []UnknownWireField
	b := []byte(raw)
	for len(b) > 0 {
		num, typ, tagLen := protowire.ConsumeTag(b)
		if tagLen < 0 {
			return nil, fmt.Errorf("malformed unknown protobuf wire tag: %w", protowire.ParseError(tagLen))
		}
		valStart := b[tagLen:]
		valLen := protowire.ConsumeFieldValue(num, typ, valStart)
		if valLen < 0 {
			return nil, fmt.Errorf("malformed unknown protobuf wire value for field %d (wire_type=%d): %w", num, typ, protowire.ParseError(valLen))
		}
		valBytes := make([]byte, valLen)
		copy(valBytes, valStart[:valLen])
		out = append(out, UnknownWireField{
			Number:     num,
			Type:       typ,
			ValueBytes: valBytes,
		})
		b = valStart[valLen:]
	}
	return out, nil
}

// IsWrapperType reports whether fullName is one of the 9 google.protobuf.*Value
// scalar wrapper messages.
func IsWrapperType(fullName protoreflect.FullName) bool {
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
		return true
	default:
		return false
	}
}

// IsOpaqueWellKnownType reports whether fullName is a well-known protobuf
// message carrying unstructured JSON data (Struct/Value/ListValue) or custom
// JSON syntax (Duration/Timestamp/FieldMask/Wrappers/Empty) that must not be
// traversed as a normal protobuf message for nested google.protobuf.Any slots.
func IsOpaqueWellKnownType(fullName protoreflect.FullName) bool {
	if IsWrapperType(fullName) {
		return true
	}
	switch fullName {
	case "google.protobuf.Struct",
		"google.protobuf.Value",
		"google.protobuf.ListValue",
		"google.protobuf.Duration",
		"google.protobuf.Timestamp",
		"google.protobuf.FieldMask",
		"google.protobuf.Empty":
		return true
	default:
		return false
	}
}

// WalkProtoOptions configures deterministic recursive protobuf message walking
// including registered google.protobuf.Any unpacking.
type WalkProtoOptions struct {
	Reg          *SchemaRegistry
	SkipAnyPaths map[string]bool
	MaxAnyDepth  int // Defaults to 32 when <= 0
	OnAnyError   func(path, typeURL string, err error)
}

// WalkProtoMessages deterministically walks msg and every populated nested
// message (including unpacked registered google.protobuf.Any payloads).
// Opaque well-known types (Struct/Value/ListValue/wrappers/Duration/etc.) are
// visited if they are the root/Any target but are not descended into.
//
// visit receives each message, its canonical ProtoPath, and isBoundary (true
// for the root message and every unpacked Any payload, false for ordinary
// nested fields). Returning false skips descending into that message's fields.
func WalkProtoMessages(msg protoreflect.Message, rootPath string, opts WalkProtoOptions, visit func(m protoreflect.Message, path string, isBoundary bool) bool) {
	maxDepth := opts.MaxAnyDepth
	if maxDepth <= 0 {
		maxDepth = maxAnyNestingDepth
	}
	var walk func(m protoreflect.Message, path string, anyDepth int, isBoundary bool)
	walk = func(m protoreflect.Message, path string, anyDepth int, isBoundary bool) {
		if m == nil || !m.IsValid() || anyDepth > maxDepth {
			return
		}
		md := m.Descriptor()
		fullName := md.FullName()
		if fullName == "google.protobuf.Any" {
			if opts.SkipAnyPaths[path] || opts.Reg == nil {
				return
			}
			typeURL, valBytes := ReadAnyFields(m)
			if typeURL == "" {
				return
			}
			mt, ok := opts.Reg.FindMessageByURL(typeURL)
			if !ok {
				return
			}
			inner := mt.New().Interface()
			if len(valBytes) > 0 {
				if err := proto.Unmarshal(valBytes, inner); err != nil {
					if opts.OnAnyError != nil {
						opts.OnAnyError(path, typeURL, err)
					}
					return
				}
			}
			walk(inner.ProtoReflect(), path, anyDepth+1, true)
			return
		}
		if visit != nil && !visit(m, path, isBoundary) {
			return
		}
		if IsOpaqueWellKnownType(fullName) {
			return
		}

		var populated []protoreflect.FieldDescriptor
		m.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
			if fd.Kind() == protoreflect.MessageKind || fd.IsMap() {
				populated = append(populated, fd)
			}
			return true
		})
		slices.SortFunc(populated, func(a, b protoreflect.FieldDescriptor) int {
			return cmp.Compare(string(a.Name()), string(b.Name()))
		})

		for _, fd := range populated {
			v := m.Get(fd)
			childPath := JoinProtoField(path, string(fd.Name()))
			switch {
			case fd.IsMap():
				if fd.MapValue().Kind() != protoreflect.MessageKind {
					continue
				}
				keyKind := fd.MapKey().Kind()
				type mapEntry struct {
					keyStr string
					msg    protoreflect.Message
				}
				var entries []mapEntry
				v.Map().Range(func(mk protoreflect.MapKey, mv protoreflect.Value) bool {
					entries = append(entries, mapEntry{keyStr: mk.String(), msg: mv.Message()})
					return true
				})
				slices.SortFunc(entries, func(a, b mapEntry) int {
					return cmp.Compare(a.keyStr, b.keyStr)
				})
				for _, ent := range entries {
					walk(ent.msg, JoinProtoMapKey(childPath, keyKind, ent.keyStr), anyDepth, false)
				}

			case fd.IsList():
				if fd.Kind() != protoreflect.MessageKind {
					continue
				}
				list := v.List()
				for i := 0; i < list.Len(); i++ {
					walk(list.Get(i).Message(), JoinProtoIndex(childPath, i), anyDepth, false)
				}

			case fd.Kind() == protoreflect.MessageKind:
				walk(v.Message(), childPath, anyDepth, false)
			}
		}
	}
	walk(msg, rootPath, 0, true)
}
