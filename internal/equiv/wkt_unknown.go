package equiv

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/envoy-little-lang/ell/internal/diag"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	// Protobuf Duration valid bounds: +/- 10,000 years (+/- 315,576,000,000s).
	minDurationSeconds = -315576000000
	maxDurationSeconds = 315576000000

	// Protobuf Timestamp valid bounds: 0001-01-01T00:00:00Z to 9999-12-31T23:59:59Z.
	minTimestampSeconds = -62135596800
	maxTimestampSeconds = 253402300799

	maxNanos = 999999999
	minNanos = -999999999

	// Maximum raw byte length encoded directly in base64 previews before truncation.
	maxPreviewRawBytes = 128
)

var bigOneBillion = big.NewInt(1_000_000_000)

// isWrapperType reports whether fullName is one of the 9 google.protobuf.*Value
// well-known wrapper message types (Rule 4).
func isWrapperType(fullName protoreflect.FullName) bool {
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

// wrapperInnerZero reports whether a populated wrapper message holds the Go
// zero value of its inner scalar (false, 0, "", empty bytes, or +0.0).
// Note: -0.0 has its IEEE-754 sign bit set and is NOT treated as zero.
func wrapperInnerZero(msg protoreflect.Message) bool {
	valFD := msg.Descriptor().Fields().ByNumber(1)
	if valFD == nil {
		return true
	}
	v := msg.Get(valFD)
	switch valFD.Kind() {
	case protoreflect.BoolKind:
		return !v.Bool()
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return v.Int() == 0
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return v.Uint() == 0
	case protoreflect.FloatKind:
		f := float32(v.Float())
		return !math.IsNaN(float64(f)) && math.Float32bits(f) == 0
	case protoreflect.DoubleKind:
		f := v.Float()
		return !math.IsNaN(f) && math.Float64bits(f) == 0
	case protoreflect.StringKind:
		return v.String() == ""
	case protoreflect.BytesKind:
		return len(v.Bytes()) == 0
	default:
		return false
	}
}

func formatWrapperValue(msg protoreflect.Message) string {
	valFD := msg.Descriptor().Fields().ByNumber(1)
	if valFD == nil {
		return "{}"
	}
	return formatScalarValue(valFD, msg.Get(valFD))
}

// compareWrapperField implements Rule 4 for message-typed wrapper fields.
func (c *comparator) compareWrapperField(
	leftParent, rightParent protoreflect.Message,
	fd protoreflect.FieldDescriptor,
	displayPath string,
) error {
	lHas := leftParent.Has(fd)
	rHas := rightParent.Has(fd)
	if !lHas && !rHas {
		return nil
	}

	if lHas != rHas {
		if c.opts.NormalizeEmptyWrapper {
			present := leftParent
			if !lHas {
				present = rightParent
			}
			wMsg := present.Get(fd).Message()
			// Only collapse to nil when inner scalar is zero AND no unknown wire fields exist.
			hasUnknown := c.opts.CheckUnknownFields && len(wMsg.GetUnknown()) > 0
			if wrapperInnerZero(wMsg) && !hasUnknown {
				c.addDiag(diag.Diagnostic{
					Code:      "W6002",
					Severity:  diag.SeverityWarning,
					Message:   "NormalizeEmptyWrapper collapsed a populated zero/false wrapper against nil",
					ProtoPath: displayPath,
					Hint:      "use DefaultCompareOptions (NormalizeEmptyWrapper: false) for strict proto3 wrapper presence",
				})
				return nil
			}
		}
		if !lHas {
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffMissingLeft,
				Left:     "<unset>",
				Right:    formatWrapperValue(rightParent.Get(fd).Message()),
				Severity: diag.SeverityError,
			})
		} else {
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffMissingRight,
				Left:     formatWrapperValue(leftParent.Get(fd).Message()),
				Right:    "<unset>",
				Severity: diag.SeverityError,
			})
		}
		return nil
	}

	return c.compareWrapperMessages(leftParent.Get(fd).Message(), rightParent.Get(fd).Message(), displayPath)
}

func (c *comparator) compareWrapperMessages(left, right protoreflect.Message, displayPath string) error {
	valFD := left.Descriptor().Fields().ByNumber(1)
	if valFD != nil {
		lv := left.Get(valFD)
		rv := right.Get(valFD)
		if !scalarsEqual(valFD, lv, rv) {
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffValueChanged,
				Left:     formatScalarValue(valFD, lv),
				Right:    formatScalarValue(valFD, rv),
				Severity: diag.SeverityError,
			})
		}
	}
	if c.opts.CheckUnknownFields {
		return c.compareUnknownFields(left.GetUnknown(), right.GetUnknown(), displayPath)
	}
	return nil
}

// --- Rule 9: Well-Known Types ---

func readDuration(msg protoreflect.Message, displayPath string) (*big.Int, error) {
	fields := msg.Descriptor().Fields()
	var secs int64
	var nanos int32
	if fd := fields.ByNumber(1); fd != nil {
		secs = msg.Get(fd).Int()
	}
	if fd := fields.ByNumber(2); fd != nil {
		nanos = int32(msg.Get(fd).Int())
	}
	if secs < minDurationSeconds || secs > maxDurationSeconds || nanos < minNanos || nanos > maxNanos {
		return nil, newEquivError(
			"E6006",
			displayPath,
			"google.protobuf.Duration seconds must be in [-315576000000, +315576000000] and nanos in [-999999999, +999999999]",
			nil,
			"invalid google.protobuf.Duration (seconds=%d, nanos=%d)",
			secs, nanos,
		)
	}
	total := new(big.Int).Mul(big.NewInt(secs), bigOneBillion)
	total.Add(total, big.NewInt(int64(nanos)))
	return total, nil
}

func formatDurationNanos(total *big.Int) string {
	if total.Sign() == 0 {
		return "0s"
	}
	sign := ""
	abs := new(big.Int).Set(total)
	if abs.Sign() < 0 {
		sign = "-"
		abs.Neg(abs)
	}
	secs, rem := new(big.Int).QuoRem(abs, bigOneBillion, new(big.Int))
	remNanos := rem.Int64()
	if remNanos == 0 {
		return sign + secs.String() + "s"
	}
	if secs.Sign() == 0 {
		if remNanos%1_000_000 == 0 {
			return sign + strconv.FormatInt(remNanos/1_000_000, 10) + "ms"
		}
		if remNanos%1_000 == 0 {
			return sign + strconv.FormatInt(remNanos/1_000, 10) + "us"
		}
		return sign + strconv.FormatInt(remNanos, 10) + "ns"
	}
	frac := fmt.Sprintf("%09d", remNanos)
	frac = strings.TrimRight(frac, "0")
	return sign + secs.String() + "." + frac + "s"
}

func (c *comparator) compareDuration(left, right protoreflect.Message, displayPath string) error {
	lTotal, err := readDuration(left, displayPath)
	if err != nil {
		return err
	}
	rTotal, err := readDuration(right, displayPath)
	if err != nil {
		return err
	}
	if lTotal.Cmp(rTotal) != 0 {
		c.addDiff(DiffEntry{
			Path:     displayPath,
			Kind:     DiffValueChanged,
			Left:     formatDurationNanos(lTotal),
			Right:    formatDurationNanos(rTotal),
			Severity: diag.SeverityError,
		})
	}
	if c.opts.CheckUnknownFields {
		return c.compareUnknownFields(left.GetUnknown(), right.GetUnknown(), displayPath)
	}
	return nil
}

func readTimestamp(msg protoreflect.Message, displayPath string) (int64, int32, error) {
	fields := msg.Descriptor().Fields()
	var secs int64
	var nanos int32
	if fd := fields.ByNumber(1); fd != nil {
		secs = msg.Get(fd).Int()
	}
	if fd := fields.ByNumber(2); fd != nil {
		nanos = int32(msg.Get(fd).Int())
	}
	if secs < minTimestampSeconds || secs > maxTimestampSeconds || nanos < 0 || nanos > maxNanos {
		return 0, 0, newEquivError(
			"E6006",
			displayPath,
			"google.protobuf.Timestamp seconds must be in [-62135596800, 253402300799] and nanos in [0, 999999999]",
			nil,
			"invalid google.protobuf.Timestamp (seconds=%d, nanos=%d)",
			secs, nanos,
		)
	}
	return secs, nanos, nil
}

func formatTimestamp(secs int64, nanos int32) string {
	return time.Unix(secs, int64(nanos)).UTC().Format(time.RFC3339Nano)
}

func (c *comparator) compareTimestamp(left, right protoreflect.Message, displayPath string) error {
	lSecs, lNanos, err := readTimestamp(left, displayPath)
	if err != nil {
		return err
	}
	rSecs, rNanos, err := readTimestamp(right, displayPath)
	if err != nil {
		return err
	}
	if lSecs != rSecs || lNanos != rNanos {
		c.addDiff(DiffEntry{
			Path:     displayPath,
			Kind:     DiffValueChanged,
			Left:     formatTimestamp(lSecs, lNanos),
			Right:    formatTimestamp(rSecs, rNanos),
			Severity: diag.SeverityError,
		})
	}
	if c.opts.CheckUnknownFields {
		return c.compareUnknownFields(left.GetUnknown(), right.GetUnknown(), displayPath)
	}
	return nil
}

func (c *comparator) compareStruct(
	left, right protoreflect.Message,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	fieldsFD := left.Descriptor().Fields().ByNumber(1) // map<string, Value> fields
	if fieldsFD != nil {
		if err := c.compareMapField(
			left, right, fieldsFD,
			joinField(displayPath, string(fieldsFD.Name())),
			joinField(leftRelPath, string(fieldsFD.Name())),
			joinField(rightRelPath, string(fieldsFD.Name())),
			depth+1,
		); err != nil {
			return err
		}
	}
	if c.opts.CheckUnknownFields {
		return c.compareUnknownFields(left.GetUnknown(), right.GetUnknown(), displayPath)
	}
	return nil
}

func (c *comparator) compareStructValue(
	left, right protoreflect.Message,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	kindOneof := left.Descriptor().Oneofs().ByName("kind")
	if kindOneof != nil {
		lWhich := left.WhichOneof(kindOneof)
		rWhich := right.WhichOneof(kindOneof)
		switch {
		case lWhich == nil && rWhich == nil:
			// Both unset google.protobuf.Value.
		case lWhich == nil && rWhich != nil:
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffMissingLeft,
				Left:     "<unset>",
				Right:    formatStructValueSummary(rWhich, right.Get(rWhich)),
				Severity: diag.SeverityError,
			})
		case lWhich != nil && rWhich == nil:
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffMissingRight,
				Left:     formatStructValueSummary(lWhich, left.Get(lWhich)),
				Right:    "<unset>",
				Severity: diag.SeverityError,
			})
		case lWhich.Number() != rWhich.Number():
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffTypeChanged,
				Left:     string(lWhich.Name()),
				Right:    string(rWhich.Name()),
				Severity: diag.SeverityError,
			})
		default:
			switch lWhich.Kind() {
			case protoreflect.MessageKind:
				if err := c.compareMessage(
					left.Get(lWhich).Message(),
					right.Get(rWhich).Message(),
					displayPath,
					leftRelPath,
					rightRelPath,
					depth+1,
				); err != nil {
					return err
				}
			default:
				lv := left.Get(lWhich)
				rv := right.Get(rWhich)
				if !scalarsEqual(lWhich, lv, rv) {
					c.addDiff(DiffEntry{
						Path:     displayPath,
						Kind:     DiffValueChanged,
						Left:     formatScalarValue(lWhich, lv),
						Right:    formatScalarValue(rWhich, rv),
						Severity: diag.SeverityError,
					})
				}
			}
		}
	}
	if c.opts.CheckUnknownFields {
		return c.compareUnknownFields(left.GetUnknown(), right.GetUnknown(), displayPath)
	}
	return nil
}

func formatStructValueSummary(fd protoreflect.FieldDescriptor, v protoreflect.Value) string {
	switch fd.Name() {
	case "null_value":
		return "null"
	case "struct_value":
		return "{...}"
	case "list_value":
		return "[...]"
	default:
		return formatScalarValue(fd, v)
	}
}

func (c *comparator) compareListValue(
	left, right protoreflect.Message,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	valsFD := left.Descriptor().Fields().ByNumber(1) // repeated Value values
	if valsFD != nil {
		if err := c.compareListField(
			left, right, valsFD,
			joinField(displayPath, string(valsFD.Name())),
			joinField(leftRelPath, string(valsFD.Name())),
			joinField(rightRelPath, string(valsFD.Name())),
			depth+1,
		); err != nil {
			return err
		}
	}
	if c.opts.CheckUnknownFields {
		return c.compareUnknownFields(left.GetUnknown(), right.GetUnknown(), displayPath)
	}
	return nil
}

func (c *comparator) compareFieldMask(
	left, right protoreflect.Message,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	pathsFD := left.Descriptor().Fields().ByNumber(1) // repeated string paths
	if pathsFD != nil {
		if err := c.compareListField(
			left, right, pathsFD,
			joinField(displayPath, string(pathsFD.Name())),
			joinField(leftRelPath, string(pathsFD.Name())),
			joinField(rightRelPath, string(pathsFD.Name())),
			depth+1,
		); err != nil {
			return err
		}
	}
	if c.opts.CheckUnknownFields {
		return c.compareUnknownFields(left.GetUnknown(), right.GetUnknown(), displayPath)
	}
	return nil
}

// --- Rule 10: Unknown Wire Fields ---

type rawUnknownField struct {
	Number     protowire.Number
	Type       protowire.Type
	ValueBytes []byte
}

func parseUnknownWireFields(raw protoreflect.RawFields, displayPath string) (map[protowire.Number][]rawUnknownField, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	grouped := make(map[protowire.Number][]rawUnknownField)
	b := []byte(raw)
	for len(b) > 0 {
		num, typ, tagLen := protowire.ConsumeTag(b)
		if tagLen < 0 {
			perr := protowire.ParseError(tagLen)
			return nil, newEquivError(
				"E6008",
				displayPath,
				"ensure unknown wire fields contain valid protobuf wire framing",
				perr,
				"malformed unknown protobuf wire tag: %v",
				perr,
			)
		}
		valLen := protowire.ConsumeFieldValue(num, typ, b[tagLen:])
		if valLen < 0 {
			perr := protowire.ParseError(valLen)
			return nil, newEquivError(
				"E6008",
				displayPath,
				"ensure unknown wire fields contain valid protobuf wire framing",
				perr,
				"malformed unknown protobuf wire value for field %d (wire_type=%d): %v",
				num, typ, perr,
			)
		}
		valBytes := b[tagLen : tagLen+valLen]
		grouped[num] = append(grouped[num], rawUnknownField{
			Number:     num,
			Type:       typ,
			ValueBytes: valBytes,
		})
		b = b[tagLen+valLen:]
	}
	return grouped, nil
}

func (c *comparator) compareUnknownFields(leftRaw, rightRaw protoreflect.RawFields, displayPath string) error {
	if len(leftRaw) == 0 && len(rightRaw) == 0 {
		return nil
	}
	lMap, err := parseUnknownWireFields(leftRaw, displayPath)
	if err != nil {
		return err
	}
	rMap, err := parseUnknownWireFields(rightRaw, displayPath)
	if err != nil {
		return err
	}

	numSet := make(map[protowire.Number]struct{}, len(lMap)+len(rMap))
	for k := range lMap {
		numSet[k] = struct{}{}
	}
	for k := range rMap {
		numSet[k] = struct{}{}
	}
	nums := make([]protowire.Number, 0, len(numSet))
	for k := range numSet {
		nums = append(nums, k)
	}
	sort.Slice(nums, func(i, j int) bool { return nums[i] < nums[j] })

	for _, num := range nums {
		lFields := lMap[num]
		rFields := rMap[num]
		if !unknownFieldSlicesEqual(lFields, rFields) {
			path := joinField(displayPath, fmt.Sprintf("__unknown_field__[%d]", num))
			c.addDiff(DiffEntry{
				Path:     path,
				Kind:     DiffUnknownField,
				Left:     formatUnknownFieldSlice(lFields),
				Right:    formatUnknownFieldSlice(rFields),
				Severity: diag.SeverityError,
			})
		}
	}
	return nil
}

func unknownFieldSlicesEqual(a, b []rawUnknownField) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Type != b[i].Type || !bytes.Equal(a[i].ValueBytes, b[i].ValueBytes) {
			return false
		}
	}
	return true
}

func formatUnknownFieldSlice(fields []rawUnknownField) string {
	if len(fields) == 0 {
		return "<unset>"
	}
	if len(fields) == 1 {
		return fmt.Sprintf("wire_type=%d %s", fields[0].Type, formatBytesPreview(fields[0].ValueBytes))
	}
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i] = fmt.Sprintf("wire_type=%d %s", f.Type, formatBytesPreview(f.ValueBytes))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func formatBytesPreview(b []byte) string {
	if len(b) == 0 {
		return "base64()"
	}
	if len(b) <= maxPreviewRawBytes {
		return "base64(" + base64.StdEncoding.EncodeToString(b) + ")"
	}
	sum := sha256.Sum256(b)
	return fmt.Sprintf(
		"base64(%s...) (len=%d, sha256=%s)",
		base64.StdEncoding.EncodeToString(b[:maxPreviewRawBytes]),
		len(b),
		hex.EncodeToString(sum[:8]),
	)
}
