package equiv

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"math"
	"sort"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// structHash is a 128-bit cryptographic structural fingerprint (SHA-256 truncated
// to 16 bytes) guaranteed to satisfy: a ≡_xDS b => hash(a) == hash(b).
type structHash [16]byte

const (
	canonNaN32Bits uint32 = 0x7fc00000
	canonNaN64Bits uint64 = 0x7ff8000000000000
)

func finalizeHash(h hash.Hash) structHash {
	var full [32]byte
	h.Sum(full[:0])
	var out structHash
	copy(out[:], full[:16])
	return out
}

func writeLenBytes(h hash.Hash, tag byte, b []byte) {
	var buf [9]byte
	buf[0] = tag
	binary.LittleEndian.PutUint64(buf[1:], uint64(len(b)))
	_, _ = h.Write(buf[:])
	_, _ = h.Write(b)
}

func writeLenString(h hash.Hash, tag byte, s string) {
	var buf [9]byte
	buf[0] = tag
	binary.LittleEndian.PutUint64(buf[1:], uint64(len(s)))
	_, _ = h.Write(buf[:])
	_, _ = h.Write([]byte(s))
}

func writeUint64(h hash.Hash, tag byte, v uint64) {
	var buf [9]byte
	buf[0] = tag
	binary.LittleEndian.PutUint64(buf[1:], v)
	_, _ = h.Write(buf[:])
}

func writeUint32(h hash.Hash, tag byte, v uint32) {
	var buf [5]byte
	buf[0] = tag
	binary.LittleEndian.PutUint32(buf[1:], v)
	_, _ = h.Write(buf[:])
}

func writeByte(h hash.Hash, b byte) {
	var buf [1]byte
	buf[0] = b
	_, _ = h.Write(buf[:])
}

func hashJSONNode(n *jsonNode, depth int) (structHash, error) {
	h := sha256.New()
	if err := writeJSONNodeHash(h, n, depth); err != nil {
		return structHash{}, err
	}
	return finalizeHash(h), nil
}

func writeJSONNodeHash(h hash.Hash, n *jsonNode, depth int) error {
	if depth > maxCompareDepth {
		return newEquivError("E6009", "", "reduce nesting depth below 128", nil, "maximum recursion depth (%d) exceeded while hashing JSON overlay", maxCompareDepth)
	}
	writeByte(h, byte(n.kind))
	switch n.kind {
	case jsonNull:
		return nil
	case jsonBool:
		if n.boolVal {
			writeByte(h, 1)
		} else {
			writeByte(h, 0)
		}
		return nil
	case jsonNumber:
		// RatString produces a unique canonical reduced rational ("p/q" or "p"),
		// so 100, 100.0, and 1e2 hash identically while preserving 64-bit precision.
		writeLenString(h, 'N', n.numRat.RatString())
		return nil
	case jsonString:
		writeLenString(h, 'S', n.strVal)
		return nil
	case jsonArray:
		writeUint64(h, 'A', uint64(len(n.elems)))
		for _, el := range n.elems {
			if err := writeJSONNodeHash(h, el, depth+1); err != nil {
				return err
			}
		}
		return nil
	case jsonObject:
		keys := make([]string, 0, len(n.fields))
		for k := range n.fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		writeUint64(h, 'O', uint64(len(keys)))
		for _, k := range keys {
			writeLenString(h, 'K', k)
			if err := writeJSONNodeHash(h, n.fields[k], depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return nil
}

func hashListElement(
	fd protoreflect.FieldDescriptor,
	v protoreflect.Value,
	ovIdx *overlayIndex,
	relPath string,
	opts CompareOptions,
	depth int,
) (structHash, error) {
	h := sha256.New()
	if fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
		if err := writeMessageHash(h, v.Message(), ovIdx, relPath, opts, depth); err != nil {
			return structHash{}, err
		}
	} else {
		writeScalarHash(h, fd.Kind(), v)
	}
	return finalizeHash(h), nil
}

func writeScalarHash(h hash.Hash, kind protoreflect.Kind, v protoreflect.Value) {
	switch kind {
	case protoreflect.BoolKind:
		if v.Bool() {
			writeByte(h, 1)
		} else {
			writeByte(h, 0)
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		writeUint32(h, 'i', uint32(int32(v.Int())))
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		writeUint64(h, 'I', uint64(v.Int()))
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		writeUint32(h, 'u', uint32(v.Uint()))
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		writeUint64(h, 'U', v.Uint())
	case protoreflect.FloatKind:
		f := float32(v.Float())
		if math.IsNaN(float64(f)) {
			writeUint32(h, 'f', canonNaN32Bits)
		} else {
			writeUint32(h, 'f', math.Float32bits(f))
		}
	case protoreflect.DoubleKind:
		f := v.Float()
		if math.IsNaN(f) {
			writeUint64(h, 'd', canonNaN64Bits)
		} else {
			writeUint64(h, 'd', math.Float64bits(f))
		}
	case protoreflect.StringKind:
		writeLenString(h, 's', v.String())
	case protoreflect.BytesKind:
		writeLenBytes(h, 'b', v.Bytes())
	case protoreflect.EnumKind:
		writeUint32(h, 'e', uint32(int32(v.Enum())))
	}
}

func writeMessageHash(
	h hash.Hash,
	msg protoreflect.Message,
	ovIdx *overlayIndex,
	relPath string,
	opts CompareOptions,
	depth int,
) error {
	if depth > maxCompareDepth {
		return newEquivError("E6009", relPath, "reduce nesting depth below 128", nil, "maximum recursion depth (%d) exceeded while hashing message", maxCompareDepth)
	}
	md := msg.Descriptor()
	fullName := md.FullName()
	writeLenString(h, 'M', string(fullName))

	switch fullName {
	case "google.protobuf.Any":
		if err := writeAnyHash(h, msg, ovIdx, relPath, opts, depth); err != nil {
			return err
		}
		if opts.CheckUnknownFields {
			return writeUnknownFieldsHash(h, msg.GetUnknown(), relPath)
		}
		return nil

	case "google.protobuf.Duration":
		total, err := readDuration(msg, relPath)
		if err != nil {
			return err
		}
		if total.Sign() < 0 {
			writeByte(h, '-')
		} else {
			writeByte(h, '+')
		}
		writeLenBytes(h, 'D', total.Bytes())
		if opts.CheckUnknownFields {
			return writeUnknownFieldsHash(h, msg.GetUnknown(), relPath)
		}
		return nil

	case "google.protobuf.Timestamp":
		secs, nanos, err := readTimestamp(msg, relPath)
		if err != nil {
			return err
		}
		writeUint64(h, 'T', uint64(secs))
		writeUint32(h, 't', uint32(nanos))
		if opts.CheckUnknownFields {
			return writeUnknownFieldsHash(h, msg.GetUnknown(), relPath)
		}
		return nil

	case "google.protobuf.Struct":
		fieldsFD := md.Fields().ByNumber(1)
		if fieldsFD != nil {
			if err := writeMapHash(h, msg.Get(fieldsFD).Map(), fieldsFD, ovIdx, joinField(relPath, string(fieldsFD.Name())), opts, depth+1); err != nil {
				return err
			}
		}
		if opts.CheckUnknownFields {
			return writeUnknownFieldsHash(h, msg.GetUnknown(), relPath)
		}
		return nil

	case "google.protobuf.Value":
		kindOneof := md.Oneofs().ByName("kind")
		if kindOneof != nil {
			which := msg.WhichOneof(kindOneof)
			if which == nil {
				writeUint32(h, 'V', 0)
			} else {
				writeUint32(h, 'V', uint32(which.Number()))
				if which.Kind() == protoreflect.MessageKind {
					if err := writeMessageHash(h, msg.Get(which).Message(), ovIdx, relPath, opts, depth+1); err != nil {
						return err
					}
				} else {
					writeScalarHash(h, which.Kind(), msg.Get(which))
				}
			}
		}
		if opts.CheckUnknownFields {
			return writeUnknownFieldsHash(h, msg.GetUnknown(), relPath)
		}
		return nil

	case "google.protobuf.ListValue":
		valsFD := md.Fields().ByNumber(1)
		if valsFD != nil {
			if err := writeListHash(h, msg.Get(valsFD).List(), valsFD, ovIdx, joinField(relPath, string(valsFD.Name())), opts, depth+1); err != nil {
				return err
			}
		}
		if opts.CheckUnknownFields {
			return writeUnknownFieldsHash(h, msg.GetUnknown(), relPath)
		}
		return nil

	case "google.protobuf.FieldMask":
		pathsFD := md.Fields().ByNumber(1)
		if pathsFD != nil {
			if err := writeListHash(h, msg.Get(pathsFD).List(), pathsFD, ovIdx, joinField(relPath, string(pathsFD.Name())), opts, depth+1); err != nil {
				return err
			}
		}
		if opts.CheckUnknownFields {
			return writeUnknownFieldsHash(h, msg.GetUnknown(), relPath)
		}
		return nil
	}

	if isWrapperType(fullName) {
		valFD := md.Fields().ByNumber(1)
		if valFD != nil {
			writeScalarHash(h, valFD.Kind(), msg.Get(valFD))
		}
		if opts.CheckUnknownFields {
			return writeUnknownFieldsHash(h, msg.GetUnknown(), relPath)
		}
		return nil
	}

	// General message: iterate declared fields in ascending field-number order.
	fields := getSortedFields(md)
	var seenOneofs map[int]bool
	for _, fd := range fields {
		oo := fd.ContainingOneof()
		if oo != nil && !oo.IsSynthetic() {
			if seenOneofs == nil {
				seenOneofs = make(map[int]bool)
			}
			if seenOneofs[oo.Index()] {
				continue
			}
			seenOneofs[oo.Index()] = true
			which := msg.WhichOneof(oo)
			writeUint32(h, 'O', uint32(oo.Index()))
			if which == nil {
				writeUint32(h, 'o', 0)
				continue
			}
			writeUint32(h, 'o', uint32(which.Number()))
			childRel := joinField(relPath, string(which.Name()))
			if which.Kind() == protoreflect.MessageKind || which.Kind() == protoreflect.GroupKind {
				if err := writeMessageHash(h, msg.Get(which).Message(), ovIdx, childRel, opts, depth+1); err != nil {
					return err
				}
			} else {
				writeScalarHash(h, which.Kind(), msg.Get(which))
			}
			continue
		}

		writeUint32(h, 'F', uint32(fd.Number()))
		childRel := joinField(relPath, string(fd.Name()))
		switch {
		case fd.IsMap():
			if err := writeMapHash(h, msg.Get(fd).Map(), fd, ovIdx, childRel, opts, depth+1); err != nil {
				return err
			}
		case fd.IsList():
			if err := writeListHash(h, msg.Get(fd).List(), fd, ovIdx, childRel, opts, depth+1); err != nil {
				return err
			}
		case fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind:
			has := msg.Has(fd)
			if has && isWrapperType(fd.Message().FullName()) && opts.NormalizeEmptyWrapper {
				wMsg := msg.Get(fd).Message()
				if wrapperInnerZero(wMsg) && (!opts.CheckUnknownFields || len(wMsg.GetUnknown()) == 0) {
					has = false
				}
			}
			if !has {
				writeByte(h, 0)
			} else {
				writeByte(h, 1)
				if err := writeMessageHash(h, msg.Get(fd).Message(), ovIdx, childRel, opts, depth+1); err != nil {
					return err
				}
			}
		default:
			if fd.HasPresence() {
				if !msg.Has(fd) {
					writeByte(h, 0)
				} else {
					writeByte(h, 1)
					writeScalarHash(h, fd.Kind(), msg.Get(fd))
				}
			} else {
				writeScalarHash(h, fd.Kind(), msg.Get(fd))
			}
		}
	}

	// Populated extension fields sorted by field number.
	exts := collectExtensions(msg)
	writeUint64(h, 'X', uint64(len(exts)))
	for _, fd := range exts {
		writeUint32(h, 'x', uint32(fd.Number()))
		childRel := joinField(relPath, fd.TextName())
		switch {
		case fd.IsList():
			if err := writeListHash(h, msg.Get(fd).List(), fd, ovIdx, childRel, opts, depth+1); err != nil {
				return err
			}
		case fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind:
			if err := writeMessageHash(h, msg.Get(fd).Message(), ovIdx, childRel, opts, depth+1); err != nil {
				return err
			}
		default:
			writeScalarHash(h, fd.Kind(), msg.Get(fd))
		}
	}

	if opts.CheckUnknownFields {
		return writeUnknownFieldsHash(h, msg.GetUnknown(), relPath)
	}
	return nil
}

func writeAnyHash(
	h hash.Hash,
	msg protoreflect.Message,
	ovIdx *overlayIndex,
	relPath string,
	opts CompareOptions,
	depth int,
) error {
	rawURL, valBytes := readAnyFields(msg)
	normURL := opts.Registry.NormalizeTypeURL(rawURL)
	writeLenString(h, 'Y', normURL)

	ov, hasOvl := ovIdx.peek(relPath)
	if normURL == "" {
		writeLenBytes(h, '0', valBytes)
		return nil
	}
	if mt, ok := opts.Registry.FindMessageByURL(normURL); ok {
		unpacked, err := unpackRegisteredAny(mt, valBytes, hasOvl, ov, opts.Registry, relPath, "element")
		if err != nil {
			return err
		}
		writeByte(h, 'R')
		return writeMessageHash(h, unpacked.ProtoReflect(), ovIdx, relPath, opts, depth+1)
	}
	if hasOvl {
		ast, err := parseJSONOverlay(ov.RawJSON, relPath, "element")
		if err != nil {
			return err
		}
		writeByte(h, 'J')
		return writeJSONNodeHash(h, ast, depth+1)
	}
	writeByte(h, 'B')
	writeLenBytes(h, 'v', valBytes)
	return nil
}

func writeListHash(
	h hash.Hash,
	list protoreflect.List,
	fd protoreflect.FieldDescriptor,
	ovIdx *overlayIndex,
	relPath string,
	opts CompareOptions,
	depth int,
) error {
	n := list.Len()
	writeUint64(h, 'L', uint64(n))
	isMsg := fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind
	for i := 0; i < n; i++ {
		if isMsg {
			if err := writeMessageHash(h, list.Get(i).Message(), ovIdx, joinIndex(relPath, i), opts, depth+1); err != nil {
				return err
			}
		} else {
			writeScalarHash(h, fd.Kind(), list.Get(i))
		}
	}
	return nil
}

func writeMapHash(
	h hash.Hash,
	m protoreflect.Map,
	fd protoreflect.FieldDescriptor,
	ovIdx *overlayIndex,
	relPath string,
	opts CompareOptions,
	depth int,
) error {
	keyKind := fd.MapKey().Kind()
	valFD := fd.MapValue()
	keys := make([]protoreflect.MapKey, 0, m.Len())
	m.Range(func(k protoreflect.MapKey, _ protoreflect.Value) bool {
		keys = append(keys, k)
		return true
	})
	sortMapKeys(keyKind, keys)

	writeUint64(h, 'P', uint64(len(keys)))
	isMsg := valFD.Kind() == protoreflect.MessageKind || valFD.Kind() == protoreflect.GroupKind
	for _, k := range keys {
		writeScalarHash(h, keyKind, k.Value())
		if isMsg {
			elemRel := joinMapKey(relPath, keyKind, k)
			if err := writeMessageHash(h, m.Get(k).Message(), ovIdx, elemRel, opts, depth+1); err != nil {
				return err
			}
		} else {
			writeScalarHash(h, valFD.Kind(), m.Get(k))
		}
	}
	return nil
}

func writeUnknownFieldsHash(h hash.Hash, raw protoreflect.RawFields, relPath string) error {
	if len(raw) == 0 {
		writeUint64(h, '?', 0)
		return nil
	}
	grouped, err := parseUnknownWireFields(raw, relPath)
	if err != nil {
		return err
	}
	nums := make([]protowire.Number, 0, len(grouped))
	for num := range grouped {
		nums = append(nums, num)
	}
	sort.Slice(nums, func(i, j int) bool { return nums[i] < nums[j] })
	writeUint64(h, '?', uint64(len(nums)))
	for _, num := range nums {
		writeUint32(h, '#', uint32(num))
		list := grouped[num]
		writeUint64(h, 'c', uint64(len(list)))
		for _, item := range list {
			writeByte(h, byte(item.Type))
			writeLenBytes(h, 'w', item.ValueBytes)
		}
	}
	return nil
}
