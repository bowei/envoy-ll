package schema

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// byteSizeCuratedFields lists Envoy v3 fields representing raw byte counts
// whose proto names omit the "_bytes" / "_byte_size" suffix (§2.3.4).
var byteSizeCuratedFields = map[protoreflect.FullName]struct{}{
	"envoy.config.core.v3.Http2ProtocolOptions.initial_stream_window_size":                         {},
	"envoy.config.core.v3.Http2ProtocolOptions.initial_connection_window_size":                     {},
	"envoy.config.core.v3.Http2ProtocolOptions.hpack_table_size":                                   {},
	"envoy.config.core.v3.Http2ProtocolOptions.max_outbound_frame_size":                            {},
	"envoy.extensions.compression.gzip.compressor.v3.Gzip.chunk_size":                                       {},
	"envoy.extensions.filters.http.compressor.v3.Compressor.CommonDirectionConfig.min_content_length":       {},
	"envoy.extensions.filters.http.decompressor.v3.Decompressor.CommonDirectionConfig.min_content_length":   {},
	"envoy.extensions.filters.http.compressor.v3.Compressor.content_length":                                 {},
}

var intWrapperFullNames = map[protoreflect.FullName]struct{}{
	"google.protobuf.UInt32Value": {},
	"google.protobuf.UInt64Value": {},
	"google.protobuf.Int32Value":  {},
	"google.protobuf.Int64Value":  {},
}

// IsByteSizeField reports whether fd represents a raw byte count eligible for
// canonical binary byte-size unit formatting (KiB/MiB/GiB) per ADR-004 & §2.3.4.
func (r *SchemaRegistry) IsByteSizeField(fd protoreflect.FieldDescriptor) bool {
	if fd == nil || fd.IsList() || fd.IsMap() {
		return false
	}

	// 1. Type Gate: integer scalar or integer wrapper message.
	switch fd.Kind() {
	case protoreflect.Int32Kind, protoreflect.Uint32Kind,
		protoreflect.Int64Kind, protoreflect.Uint64Kind,
		protoreflect.Sint32Kind, protoreflect.Sint64Kind,
		protoreflect.Fixed32Kind, protoreflect.Fixed64Kind,
		protoreflect.Sfixed32Kind, protoreflect.Sfixed64Kind:
	case protoreflect.MessageKind:
		md := fd.Message()
		if md == nil {
			return false
		}
		if _, ok := intWrapperFullNames[md.FullName()]; !ok {
			return false
		}
	default:
		return false
	}

	// 2. Unit Exclusion Gate: fields whose unit is already KB/MB/GB/KiB/MiB/GiB.
	name := string(fd.Name())
	if strings.HasSuffix(name, "_kb") ||
		strings.HasSuffix(name, "_mb") ||
		strings.HasSuffix(name, "_gb") ||
		strings.HasSuffix(name, "_kib") ||
		strings.HasSuffix(name, "_mib") ||
		strings.HasSuffix(name, "_gib") {
		return false
	}

	// 3. Suffix Rule: _bytes or _byte_size.
	if strings.HasSuffix(name, "_bytes") || strings.HasSuffix(name, "_byte_size") {
		return true
	}

	// 4. Curated Envoy v3 table.
	_, ok := byteSizeCuratedFields[fd.FullName()]
	return ok
}

const (
	byteKiB uint64 = 1024
	byteMiB uint64 = 1024 * 1024
	byteGiB uint64 = 1024 * 1024 * 1024
	byteTiB uint64 = 1024 * 1024 * 1024 * 1024

	byteKB uint64 = 1000
	byteMB uint64 = 1000 * 1000
	byteGB uint64 = 1000 * 1000 * 1000
	byteTB uint64 = 1000 * 1000 * 1000 * 1000
)

// FormatByteSizeCanonical formats bytes using the largest exact binary unit
// (GiB, MiB, KiB) when bytes is a positive multiple of 1024. Otherwise returns
// ("", false), signaling that callers should emit a plain decimal integer.
func FormatByteSizeCanonical(bytes uint64) (string, bool) {
	if bytes == 0 || bytes%byteKiB != 0 {
		return "", false
	}
	if bytes%byteGiB == 0 {
		return fmt.Sprintf("%dGiB", bytes/byteGiB), true
	}
	if bytes%byteMiB == 0 {
		return fmt.Sprintf("%dMiB", bytes/byteMiB), true
	}
	return fmt.Sprintf("%dKiB", bytes/byteKiB), true
}

var byteSizeUnits = map[string]uint64{
	"B":   1,
	"KB":  byteKB,
	"MB":  byteMB,
	"GB":  byteGB,
	"TB":  byteTB,
	"KiB": byteKiB,
	"MiB": byteMiB,
	"GiB": byteGiB,
	"TiB": byteTiB,
}

// ParseByteSizeLiteral parses an ELL byte-size literal (e.g., "64KiB", "1MiB",
// "10MB", "512B") into exact uint64 bytes. Rejects invalid syntax, negative or
// fractional values, unknown/wrong-case units, leading zeros (except "0"), and
// uint64 overflow with *SchemaError carrying code E2021.
func ParseByteSizeLiteral(raw string) (uint64, error) {
	if raw == "" {
		return 0, &SchemaError{
			Diagnostic: diag.Errorf("E2021", diag.Span{}, "empty byte-size literal"),
		}
	}

	// Scan leading ASCII digits.
	i := 0
	for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, &SchemaError{
			Diagnostic: diag.Diagnostic{
				Code:     "E2021",
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("invalid byte-size literal %q: expected non-negative integer followed by unit", raw),
				Hint:     "use non-negative integer magnitudes with B, KB, MB, GB, TB, KiB, MiB, GiB, or TiB",
			},
		}
	}

	numStr := raw[:i]
	unitStr := raw[i:]

	// Disallow leading zeros such as "064KiB" (matching ELL TokenByteSize grammar).
	if len(numStr) > 1 && numStr[0] == '0' {
		return 0, &SchemaError{
			Diagnostic: diag.Diagnostic{
				Code:     "E2021",
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("invalid byte-size literal %q: leading zeros are not permitted", raw),
				Hint:     "remove leading zeros from byte-size magnitude",
			},
		}
	}

	factor, ok := byteSizeUnits[unitStr]
	if !ok {
		return 0, &SchemaError{
			Diagnostic: diag.Diagnostic{
				Code:     "E2021",
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("invalid byte-size unit %q in literal %q", unitStr, raw),
				Hint:     "supported case-sensitive units are B, KB, MB, GB, TB, KiB, MiB, GiB, TiB",
			},
		}
	}

	mag, err := strconv.ParseUint(numStr, 10, 64)
	if err != nil {
		return 0, &SchemaError{
			Diagnostic: diag.Errorf("E2021", diag.Span{}, "byte-size literal %q overflows uint64", raw),
			Cause:      err,
		}
	}

	if factor > 1 && mag > math.MaxUint64/factor {
		return 0, &SchemaError{
			Diagnostic: diag.Errorf("E2021", diag.Span{}, "byte-size literal %q overflows uint64", raw),
		}
	}

	return mag * factor, nil
}
