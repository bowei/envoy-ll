package ir

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/envoy-little-lang/ell/internal/diag"
)

const (
	MinDurationSeconds int64 = -315576000000
	MaxDurationSeconds int64 = 315576000000
	minDurationSeconds       = MinDurationSeconds
	maxDurationSeconds       = MaxDurationSeconds
	minDurationNanos   int32 = -999999999
	maxDurationNanos   int32 = 999999999
	nanosPerSecond     int64 = 1_000_000_000
)

// FormatOpenEnum formats an unknown open proto3 enum value as "enum(<n>)".
func FormatOpenEnum(num int32) string {
	return fmt.Sprintf("enum(%d)", num)
}

// ParseOpenEnum parses an "enum(<n>)" string back into its int32 value.
func ParseOpenEnum(val string) (int32, bool) {
	if !strings.HasPrefix(val, "enum(") || !strings.HasSuffix(val, ")") {
		return 0, false
	}
	n, err := strconv.ParseInt(val[len("enum("):len(val)-1], 10, 32)
	if err != nil {
		return 0, false
	}
	return int32(n), true
}

// Validate checks protobuf Duration range and sign invariants on d.
func (d DurationValue) Validate() error {
	if d.Seconds < minDurationSeconds || d.Seconds > maxDurationSeconds {
		return fmt.Errorf("DurationValue.Seconds (%d) out of protobuf Duration range [%d, %d]", d.Seconds, minDurationSeconds, maxDurationSeconds)
	}
	if d.Nanos < minDurationNanos || d.Nanos > maxDurationNanos {
		return fmt.Errorf("DurationValue.Nanos (%d) out of range [%d, %d]", d.Nanos, minDurationNanos, maxDurationNanos)
	}
	if (d.Seconds > 0 && d.Nanos < 0) || (d.Seconds < 0 && d.Nanos > 0) {
		return fmt.Errorf("DurationValue.Seconds (%d) and Nanos (%d) have opposite signs", d.Seconds, d.Nanos)
	}
	return nil
}

// FormatProtoJSON formats d into canonical ProtoJSON duration string syntax
// (e.g., "0s", "5s", "1.5s", "-0.001s") without int64 overflow.
func (d DurationValue) FormatProtoJSON() string {
	if d.Seconds == 0 && d.Nanos == 0 {
		return "0s"
	}
	neg := d.Seconds < 0 || d.Nanos < 0
	var sec uint64
	if d.Seconds < 0 {
		sec = uint64(-(d.Seconds + 1)) + 1
	} else {
		sec = uint64(d.Seconds)
	}
	var nanos uint64
	if d.Nanos < 0 {
		nanos = uint64(-int64(d.Nanos))
	} else {
		nanos = uint64(d.Nanos)
	}
	prefix := ""
	if neg {
		prefix = "-"
	}
	if nanos == 0 {
		return fmt.Sprintf("%s%ds", prefix, sec)
	}
	frac := strings.TrimRight(fmt.Sprintf("%09d", nanos), "0")
	return fmt.Sprintf("%s%d.%ss", prefix, sec, frac)
}

// Value is the sealed sum type representing any attribute or expression value in IR.
type Value interface {
	irValue()
	ValueSpan() diag.Span
}

type StringValue struct {
	Val  string
	Span diag.Span
}

func (*StringValue) irValue() {}
func (v *StringValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type IntValue struct {
	Val  int64
	Span diag.Span
}

func (*IntValue) irValue() {}
func (v *IntValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type UintValue struct {
	Val  uint64
	Span diag.Span
}

func (*UintValue) irValue() {}
func (v *UintValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type FloatValue struct {
	Val  float64
	Span diag.Span
}

func (*FloatValue) irValue() {}
func (v *FloatValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type BoolValue struct {
	Val  bool
	Span diag.Span
}

func (*BoolValue) irValue() {}
func (v *BoolValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type NullValue struct {
	Span diag.Span
}

func (*NullValue) irValue() {}
func (v *NullValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type EnumValue struct {
	Name             string // Bare enum identifier (e.g., "ROUND_ROBIN"), empty when IsExplicitNumber == true
	Number           int32  // Populated for enum(n) unknown open proto3 enum values
	IsExplicitNumber bool   // True => emit enum(Number); False => emit Name
	Span             diag.Span
}

func (*EnumValue) irValue() {}
func (v *EnumValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type DurationValue struct {
	Seconds int64 // Protobuf Duration range: [-315576000000, +315576000000]
	Nanos   int32 // Same sign as Seconds (or 0); [-999999999, +999999999]
	Span    diag.Span
}

func (*DurationValue) irValue() {}
func (v *DurationValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

// FormatCanonical formats d into ELL's unique canonical duration normal form
// without ever overflowing int64 nanoseconds (safe across the entire int64/int32 range,
// including math.MinInt64 and the full ±315,576,000,000s google.protobuf.Duration range).
func (d DurationValue) FormatCanonical() string {
	if d.Seconds == 0 && d.Nanos == 0 {
		return "0s"
	}

	neg := d.Seconds < 0 || d.Nanos < 0

	var sec uint64
	if d.Seconds < 0 {
		// Overflow-free negation for math.MinInt64: -(x + 1) + 1.
		sec = uint64(-(d.Seconds + 1)) + 1
	} else {
		sec = uint64(d.Seconds)
	}

	var nanos uint64
	if d.Nanos < 0 {
		nanos = uint64(-int64(d.Nanos))
	} else {
		nanos = uint64(d.Nanos)
	}

	var body string
	switch {
	case nanos == 0:
		switch {
		case sec%3600 == 0:
			body = fmt.Sprintf("%dh", sec/3600)
		case sec%60 == 0:
			body = fmt.Sprintf("%dm", sec/60)
		default:
			body = fmt.Sprintf("%ds", sec)
		}
	case sec == 0:
		switch {
		case nanos%1_000_000 == 0:
			body = fmt.Sprintf("%dms", nanos/1_000_000)
		case nanos%1_000 == 0:
			body = fmt.Sprintf("%dus", nanos/1_000)
		default:
			body = fmt.Sprintf("%dns", nanos)
		}
	default:
		frac := strings.TrimRight(fmt.Sprintf("%09d", nanos), "0")
		body = fmt.Sprintf("%d.%ss", sec, frac)
	}

	if neg {
		return "-" + body
	}
	return body
}

type durationUnit struct {
	rank   int
	nanos  int64
	length int
}

func matchDurationUnit(s string) (durationUnit, bool) {
	if len(s) == 0 {
		return durationUnit{}, false
	}
	switch {
	case strings.HasPrefix(s, "ns"):
		return durationUnit{rank: 0, nanos: 1, length: 2}, true
	case strings.HasPrefix(s, "us"):
		return durationUnit{rank: 1, nanos: 1_000, length: 2}, true
	case strings.HasPrefix(s, "ms"):
		return durationUnit{rank: 2, nanos: 1_000_000, length: 2}, true
	case strings.HasPrefix(s, "s"):
		return durationUnit{rank: 3, nanos: 1_000_000_000, length: 1}, true
	case strings.HasPrefix(s, "m"):
		return durationUnit{rank: 4, nanos: 60 * 1_000_000_000, length: 1}, true
	case strings.HasPrefix(s, "h"):
		return durationUnit{rank: 5, nanos: 3600 * 1_000_000_000, length: 1}, true
	}
	// Accept Unicode micro signs U+00B5 (µs) and U+03BC (μs).
	r, size := utf8.DecodeRuneInString(s)
	if (r == '\u00b5' || r == '\u03bc') && len(s) > size && s[size] == 's' {
		return durationUnit{rank: 1, nanos: 1_000, length: size + 1}, true
	}
	return durationUnit{}, false
}

// ParseDurationLiteral parses an ELL duration literal (single, fractional, or strictly
// descending compound integer segments, with optional leading '-') using exact arbitrary-
// precision arithmetic over the full google.protobuf.Duration range
// [-315,576,000,000s, +315,576,000,000s].
func ParseDurationLiteral(raw string) (DurationValue, error) {
	if raw == "" {
		return DurationValue{}, fmt.Errorf("invalid duration literal %q: empty", raw)
	}

	s := raw
	neg := false
	if s[0] == '-' {
		neg = true
		s = s[1:]
		if s == "" {
			return DurationValue{}, fmt.Errorf("invalid duration literal %q: missing magnitude", raw)
		}
	}

	totalNanos := new(big.Int)
	bigTen := big.NewInt(10)
	bigNanosPerSec := big.NewInt(nanosPerSecond)
	bigMaxSec := big.NewInt(maxDurationSeconds)

	prevRank := 6 // strictly greater than max unit rank (5 for "h")
	segmentCount := 0

	for len(s) > 0 {
		// Scan integer part: '0' or [1-9][0-9]*
		i := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == 0 {
			return DurationValue{}, fmt.Errorf("invalid duration literal %q: expected digit at %q", raw, s)
		}
		intPart := s[:i]
		if len(intPart) > 1 && intPart[0] == '0' {
			return DurationValue{}, fmt.Errorf("invalid duration literal %q: leading zero in %q", raw, intPart)
		}
		s = s[i:]

		// Scan optional fractional part: '.' [0-9]+
		hasFrac := false
		fracPart := ""
		if len(s) > 0 && s[0] == '.' {
			hasFrac = true
			s = s[1:]
			j := 0
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			if j == 0 {
				return DurationValue{}, fmt.Errorf("invalid duration literal %q: expected digits after '.'", raw)
			}
			fracPart = s[:j]
			s = s[j:]
		}

		unit, ok := matchDurationUnit(s)
		if !ok {
			return DurationValue{}, fmt.Errorf("invalid duration literal %q: invalid or missing unit at %q", raw, s)
		}
		s = s[unit.length:]

		// Fractional durations cannot be combined in compound literals.
		if hasFrac && (segmentCount > 0 || len(s) > 0) {
			return DurationValue{}, fmt.Errorf("invalid duration literal %q: fractional segment cannot be used in compound duration", raw)
		}

		// Compound segments must have strictly descending units (h > m > s > ms > us > ns).
		if unit.rank >= prevRank {
			return DurationValue{}, fmt.Errorf("invalid duration literal %q: duration units must be strictly descending without duplicates", raw)
		}
		prevRank = unit.rank
		segmentCount++

		// Guard against absurdly long integer inputs before allocating big.Int.
		// Max duration in nanoseconds is ~3.16e20 (21 digits).
		if len(intPart) > 25 {
			return DurationValue{}, fmt.Errorf("invalid duration literal %q: exceeds protobuf Duration range", raw)
		}

		intVal, ok := new(big.Int).SetString(intPart, 10)
		if !ok {
			return DurationValue{}, fmt.Errorf("invalid duration literal %q: invalid integer %q", raw, intPart)
		}

		unitMul := big.NewInt(unit.nanos)
		segNanos := new(big.Int).Mul(intVal, unitMul)
		totalNanos.Add(totalNanos, segNanos)

		if hasFrac {
			trimmed := strings.TrimRight(fracPart, "0")
			if trimmed != "" {
				// Max unit multiplier is 3600 * 10^9 = 2^13 * 3^2 * 5^11; any non-trailing-zero
				// decimal fraction longer than 13 digits is guaranteed to have a sub-nanosecond remainder.
				if len(trimmed) > 13 {
					return DurationValue{}, fmt.Errorf("invalid duration literal %q: sub-nanosecond precision is not supported", raw)
				}
				fracVal, ok := new(big.Int).SetString(trimmed, 10)
				if !ok {
					return DurationValue{}, fmt.Errorf("invalid duration literal %q: invalid fraction %q", raw, fracPart)
				}
				num := new(big.Int).Mul(fracVal, unitMul)
				den := new(big.Int).Exp(bigTen, big.NewInt(int64(len(trimmed))), nil)
				q, r := new(big.Int).QuoRem(num, den, new(big.Int))
				if r.Sign() != 0 {
					return DurationValue{}, fmt.Errorf("invalid duration literal %q: sub-nanosecond precision is not supported", raw)
				}
				totalNanos.Add(totalNanos, q)
			}
		}
	}

	if segmentCount == 0 {
		return DurationValue{}, fmt.Errorf("invalid duration literal %q: empty duration", raw)
	}

	secsBig, nanosBig := new(big.Int).QuoRem(totalNanos, bigNanosPerSec, new(big.Int))
	if secsBig.Cmp(bigMaxSec) > 0 {
		return DurationValue{}, fmt.Errorf("invalid duration literal %q: exceeds protobuf Duration range [-%ds, +%ds]", raw, maxDurationSeconds, maxDurationSeconds)
	}

	secs := secsBig.Int64()
	nanos := int32(nanosBig.Int64())
	if neg && (secs != 0 || nanos != 0) {
		secs = -secs
		nanos = -nanos
	}

	return DurationValue{
		Seconds: secs,
		Nanos:   nanos,
	}, nil
}

type ByteSizeValue struct {
	Bytes uint64 // Exact byte count (e.g., 1MiB => 1048576, 64KiB => 65536)
	Raw   string // Original or canonical literal text (e.g., "1MiB")
	Span  diag.Span
}

func (*ByteSizeValue) irValue() {}
func (v *ByteSizeValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type DataSourceValue struct {
	Source *DataSource
	Span   diag.Span
}

func (*DataSourceValue) irValue() {}
func (v *DataSourceValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type SDSRefValue struct {
	Name      string        // sds("server_cert")
	SDSConfig *TypedMessage // Optional explicit ADS/SDS config source when non-default
	Span      diag.Span
}

func (*SDSRefValue) irValue() {}
func (v *SDSRefValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type ListValue struct {
	Elements []Value
	Span     diag.Span
}

func (*ListValue) irValue() {}
func (v *ListValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type ObjectValue struct {
	Entries []FieldEntry // Deterministic order (lexicographically sorted on decompile)
	Span    diag.Span
}

func (*ObjectValue) irValue() {}
func (v *ObjectValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type TypedMessageValue struct {
	Message *TypedMessage
	Span    diag.Span
}

func (*TypedMessageValue) irValue() {}
func (v *TypedMessageValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}

type RawExtensionValue struct {
	Extension *RawExtension
	Span      diag.Span
}

func (*RawExtensionValue) irValue() {}
func (v *RawExtensionValue) ValueSpan() diag.Span {
	if v == nil {
		return diag.Span{}
	}
	return v.Span
}
