package schema

import (
	"math"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestIsByteSizeField(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	fieldOf := func(msgName, fieldName string) protoreflect.FieldDescriptor {
		t.Helper()
		mt, ok := reg.FindMessageByURL(msgName)
		if !ok {
			t.Fatalf("message %q not found", msgName)
		}
		fd := mt.Descriptor().Fields().ByName(protoreflect.Name(fieldName))
		if fd == nil {
			t.Fatalf("field %q not found on %q", fieldName, msgName)
		}
		return fd
	}

	tests := []struct {
		msg   string
		field string
		want  bool
	}{
		// Positive _bytes fields
		{"envoy.config.cluster.v3.Cluster", "per_connection_buffer_limit_bytes", true},
		{"envoy.config.listener.v3.Listener", "per_connection_buffer_limit_bytes", true},
		{"envoy.extensions.filters.http.buffer.v3.Buffer", "max_request_bytes", true},

		// Curated Envoy v3 table fields
		{"envoy.config.core.v3.Http2ProtocolOptions", "initial_stream_window_size", true},
		{"envoy.config.core.v3.Http2ProtocolOptions", "initial_connection_window_size", true},
		{"envoy.config.core.v3.Http2ProtocolOptions", "hpack_table_size", true},
		{"envoy.extensions.compression.gzip.compressor.v3.Gzip", "chunk_size", true},
		{"envoy.extensions.filters.http.compressor.v3.Compressor", "content_length", true},
		{"envoy.extensions.filters.http.compressor.v3.Compressor.CommonDirectionConfig", "min_content_length", true},

		// Unit exclusion gate: _kb must be false!
		{"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager", "max_request_headers_kb", false},

		// Non-byte-size integer/wrapper/string/repeated fields
		{"envoy.config.core.v3.Http2ProtocolOptions", "max_concurrent_streams", false},
		{"envoy.config.core.v3.Http2ProtocolOptions", "max_outbound_frames", false},
		{"envoy.config.cluster.v3.Cluster", "name", false},
		{"envoy.config.listener.v3.Listener", "filter_chains", false},
		{"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager", "use_remote_address", false},
	}

	for _, tc := range tests {
		fd := fieldOf(tc.msg, tc.field)
		if got := reg.IsByteSizeField(fd); got != tc.want {
			t.Errorf("IsByteSizeField(%s.%s) = %v, want %v", tc.msg, tc.field, got, tc.want)
		}
	}

	if reg.IsByteSizeField(nil) {
		t.Errorf("IsByteSizeField(nil) = true, want false")
	}
}

func TestFormatByteSizeCanonical(t *testing.T) {
	tests := []struct {
		in     uint64
		wantS  string
		wantOK bool
	}{
		{0, "", false},
		{1, "", false},
		{1023, "", false},
		{1024, "1KiB", true},
		{65535, "", false},
		{65536, "64KiB", true},
		{1048576, "1MiB", true},
		{1572864, "1536KiB", true},
		{1073741824, "1GiB", true},
		{2 * 1073741824, "2GiB", true},
		{10_000_000, "", false}, // 10MB is not a multiple of 1024
		{math.MaxUint64, "", false},
	}
	for _, tc := range tests {
		s, ok := FormatByteSizeCanonical(tc.in)
		if s != tc.wantS || ok != tc.wantOK {
			t.Errorf("FormatByteSizeCanonical(%d) = (%q, %v), want (%q, %v)", tc.in, s, ok, tc.wantS, tc.wantOK)
		}
	}
}

func TestParseByteSizeLiteral(t *testing.T) {
	valid := []struct {
		raw  string
		want uint64
	}{
		{"0B", 0},
		{"0KiB", 0},
		{"512B", 512},
		{"1KB", 1000},
		{"10MB", 10_000_000},
		{"2GB", 2_000_000_000},
		{"1TB", 1_000_000_000_000},
		{"64KiB", 65536},
		{"1MiB", 1048576},
		{"2GiB", 2 * 1024 * 1024 * 1024},
		{"1TiB", 1024 * 1024 * 1024 * 1024},
	}
	for _, tc := range valid {
		got, err := ParseByteSizeLiteral(tc.raw)
		if err != nil {
			t.Errorf("ParseByteSizeLiteral(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseByteSizeLiteral(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"-64KiB",
		"1.5MiB",
		"064KiB",
		"10kb",
		"10mib",
		"1024",
		"64 KiB",
		"KiB",
		"99999999999999999999TiB",
		"18446744073709551616B",
	}
	for _, raw := range invalid {
		_, err := ParseByteSizeLiteral(raw)
		assertSchemaErrorCode(t, err, "E2021")
	}
}
