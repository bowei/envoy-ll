package ir

import (
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
)

func ptr[T any](v T) *T { return &v }

// TestPackageDependencyIsolation ensures internal/ir depends ONLY on Go stdlib
// and github.com/envoy-little-lang/ell/internal/diag (zero protobuf/schema/syntax imports).
func TestPackageDependencyIsolation(t *testing.T) {
	fset := token.NewFileSet()
	matches, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob *.go: %v", err)
	}
	if len(matches) == 0 {
		t.Fatal("no .go files found in internal/ir")
	}

	for _, path := range matches {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, imp := range file.Imports {
			importPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("unquote import in %s: %v", path, err)
			}
			if importPath == "github.com/envoy-little-lang/ell/internal/diag" {
				continue
			}
			// Any third-party or sibling module import contains a dot in the first path element.
			firstElem := importPath
			if idx := strings.IndexByte(firstElem, '/'); idx >= 0 {
				firstElem = firstElem[:idx]
			}
			if strings.Contains(firstElem, ".") {
				t.Errorf("%s imports disallowed external/sibling package %q", path, importPath)
			}
		}
	}
}

// TestAllBlockSpecsEmbedPassthroughAndSpan uses both AST discovery and runtime reflection
// to prove EVERY exported *Spec struct plus BootstrapNode, ResourceNode, TypedMessage,
// and DataSource embeds Passthrough and carries Span diag.Span, and that no exported IR
// struct contains an unordered Go map field.
func TestAllBlockSpecsEmbedPassthroughAndSpan(t *testing.T) {
	// Concrete instances of every exported block-level struct in internal/ir.
	blockStructs := []any{
		// Core document & tier-2/core nodes
		BootstrapNode{},
		ResourceNode{},
		TypedMessage{},
		DataSource{},

		// Shared Core *Spec
		AddressSpec{},
		CidrRangeSpec{},
		HeaderValueOptionSpec{},
		HeaderMutationsSpec{},

		// Bootstrap *Spec
		NodeSpec{},
		LocalityIDSpec{},
		AdminSpec{},
		DynamicResourcesSpec{},
		GenericExtensionSpec{},

		// LDS / TLS / NetworkFilter *Spec
		ListenerSpec{},
		ListenerFilterSpec{},
		FilterChainSpec{},
		FilterChainMatchSpec{},
		TransportSocketSpec{},
		TlsContextSpec{},
		CombinedValidationContextSpec{},
		TlsCertificateSpec{},
		ValidationContextSpec{},
		NetworkFilterSpec{},

		// HCM / AccessLog / HTTP Filter / TcpProxy *Spec
		HttpConnectionManagerSpec{},
		TracingSpec{},
		RdsSpec{},
		UpgradeConfigSpec{},
		AccessLogSpec{},
		HttpFilterSpec{},
		TcpProxySpec{},
		TcpTunnelingConfigSpec{},

		// RDS *Spec
		RouteConfigSpec{},
		VirtualHostSpec{},
		RouteMatchSpec{},
		EmptySpec{},
		RouteSpec{},
		ForwardActionSpec{},
		RouteUpgradeConfigSpec{},
		WeightedClusterSpec{},
		RedirectActionSpec{},
		DirectResponseSpec{},
		RetryPolicySpec{},

		// CDS *Spec
		ClusterSpec{},
		CircuitBreakersSpec{},
		CircuitBreakerThresholdSpec{},
		OutlierDetectionSpec{},
		HealthCheckSpec{},
		HttpHealthCheckSpec{},
		Int64RangeSpec{},
		TcpHealthCheckSpec{},
		HealthCheckPayloadSpec{},
		GrpcHealthCheckSpec{},
		EdsSpec{},
		Http2OptionsSpec{},

		// EDS *Spec
		EndpointsSpec{},
		LocalityEndpointsSpec{},
		EndpointSpec{},

		// SDS *Spec
		SecretSpec{},
	}

	tested := make(map[string]bool, len(blockStructs))
	passthroughType := reflect.TypeOf(Passthrough{})
	spanType := reflect.TypeOf(diag.Span{})

	for _, s := range blockStructs {
		rt := reflect.TypeOf(s)
		name := rt.Name()
		if tested[name] {
			t.Fatalf("duplicate entry %s in blockStructs", name)
		}
		tested[name] = true

		ptField, ok := rt.FieldByName("Passthrough")
		if !ok {
			t.Errorf("%s does not have a Passthrough field", name)
		} else {
			if !ptField.Anonymous {
				t.Errorf("%s.Passthrough must be embedded (anonymous)", name)
			}
			if ptField.Type != passthroughType {
				t.Errorf("%s.Passthrough has type %v, want %v", name, ptField.Type, passthroughType)
			}
		}

		spanField, ok := rt.FieldByName("Span")
		if !ok {
			t.Errorf("%s does not have a Span field", name)
		} else if spanField.Type != spanType {
			t.Errorf("%s.Span has type %v, want %v", name, spanField.Type, spanType)
		}

		// Verify no map fields (determinism invariant).
		for i := 0; i < rt.NumField(); i++ {
			if rt.Field(i).Type.Kind() == reflect.Map {
				t.Errorf("%s.%s uses Go map; IR must use ordered slices for determinism", name, rt.Field(i).Name)
			}
		}
	}

	// Cross-check against AST of all non-test *.go files so no exported *Spec struct is ever missed,
	// and verify total exported struct count matches Proposal 02 (75 structs).
	fset := token.NewFileSet()
	matches, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob *.go: %v", err)
	}
	exportedStructs := map[string]bool{}
	for _, path := range matches {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || !ts.Name.IsExported() {
					continue
				}
				if _, isStruct := ts.Type.(*ast.StructType); isStruct {
					name := ts.Name.Name
					exportedStructs[name] = true
					if strings.HasSuffix(name, "Spec") && !tested[name] {
						t.Errorf("exported *Spec struct %s is missing from reflection check", name)
					}
				}
			}
		}
	}

	if got, want := len(exportedStructs), 79; got != want {
		t.Errorf("exported struct count = %d, want %d", got, want)
	}
}

func TestValueSumTypeImplementations(t *testing.T) {
	span := diag.Span{
		File:  "test.ell",
		Start: diag.Pos{Offset: 10, Line: 2, Column: 3},
		End:   diag.Pos{Offset: 15, Line: 2, Column: 8},
	}

	vals := []Value{
		&StringValue{Val: "abc", Span: span},
		&IntValue{Val: -42, Span: span},
		&UintValue{Val: math.MaxUint64, Span: span},
		&FloatValue{Val: 3.14, Span: span},
		&BoolValue{Val: true, Span: span},
		&NullValue{Span: span},
		&EnumValue{Name: "ROUND_ROBIN", Span: span},
		&DurationValue{Seconds: 5, Span: span},
		&ByteSizeValue{Bytes: 1048576, Raw: "1MiB", Span: span},
		&DataSourceValue{Source: &DataSource{Kind: DataSourceFilename, Value: "/a"}, Span: span},
		&SDSRefValue{Name: "cert", Span: span},
		&ListValue{Elements: []Value{&IntValue{Val: 1}}, Span: span},
		&ObjectValue{Entries: []FieldEntry{{Name: "k", Value: &StringValue{Val: "v"}}}, Span: span},
		&TypedMessageValue{Message: &TypedMessage{TypeURL: "type.googleapis.com/x"}, Span: span},
		&RawExtensionValue{Extension: &RawExtension{TypeURL: "type.googleapis.com/y", Encoding: EncodingJSON}, Span: span},
	}

	for _, v := range vals {
		if got := v.ValueSpan(); got != span {
			t.Errorf("%T.ValueSpan() = %+v, want %+v", v, got, span)
		}
	}

	// Typed nil ValueSpan safety.
	var nilStr *StringValue
	var nilDur *DurationValue
	if !nilStr.ValueSpan().IsZero() || !nilDur.ValueSpan().IsZero() {
		t.Error("expected zero Span for nil concrete Value pointers")
	}
}

func TestDurationFormatCanonical(t *testing.T) {
	tests := []struct {
		name string
		d    DurationValue
		want string
	}{
		{"zero", DurationValue{Seconds: 0, Nanos: 0}, "0s"},
		{"seconds", DurationValue{Seconds: 30, Nanos: 0}, "30s"},
		{"90s_not_minutes", DurationValue{Seconds: 90, Nanos: 0}, "90s"},
		{"exact_minute", DurationValue{Seconds: 60, Nanos: 0}, "1m"},
		{"exact_minutes", DurationValue{Seconds: 120, Nanos: 0}, "2m"},
		{"exact_hour", DurationValue{Seconds: 3600, Nanos: 0}, "1h"},
		{"negative_seconds", DurationValue{Seconds: -5, Nanos: 0}, "-5s"},
		{"negative_minute", DurationValue{Seconds: -60, Nanos: 0}, "-1m"},
		{"negative_hour", DurationValue{Seconds: -7200, Nanos: 0}, "-2h"},
		{"subsec_ms", DurationValue{Seconds: 0, Nanos: 500_000_000}, "500ms"},
		{"neg_subsec_ms", DurationValue{Seconds: 0, Nanos: -500_000_000}, "-500ms"},
		{"subsec_us", DurationValue{Seconds: 0, Nanos: 250_000}, "250us"},
		{"neg_subsec_us", DurationValue{Seconds: 0, Nanos: -1_000}, "-1us"},
		{"subsec_ns", DurationValue{Seconds: 0, Nanos: 42}, "42ns"},
		{"neg_subsec_ns", DurationValue{Seconds: 0, Nanos: -1}, "-1ns"},
		{"fractional_sec", DurationValue{Seconds: 1, Nanos: 500_000_000}, "1.5s"},
		{"neg_fractional_sec", DurationValue{Seconds: -1, Nanos: -500_000_000}, "-1.5s"},
		{"fractional_1ns", DurationValue{Seconds: 1, Nanos: 1}, "1.000000001s"},
		{"neg_fractional_max_nanos", DurationValue{Seconds: -1, Nanos: -999_999_999}, "-1.999999999s"},
		{"max_proto_duration", DurationValue{Seconds: 315576000000, Nanos: 0}, "87660000h"},
		{"min_proto_duration", DurationValue{Seconds: -315576000000, Nanos: 0}, "-87660000h"},
		{"max_proto_duration_with_nanos", DurationValue{Seconds: 315576000000, Nanos: 999_999_999}, "315576000000.999999999s"},
		{"min_proto_duration_with_nanos", DurationValue{Seconds: -315576000000, Nanos: -999_999_999}, "-315576000000.999999999s"},
		// Overflow safety at math.MinInt64 / math.MaxInt64 (must never panic or wrap).
		{"min_int64_safety", DurationValue{Seconds: math.MinInt64, Nanos: 0}, "-9223372036854775808s"},
		{"min_int64_min_nanos", DurationValue{Seconds: math.MinInt64, Nanos: -999_999_999}, "-9223372036854775808.999999999s"},
		{"max_int64_safety", DurationValue{Seconds: math.MaxInt64, Nanos: 0}, "9223372036854775807s"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.d.FormatCanonical(); got != tc.want {
				t.Errorf("FormatCanonical() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseDurationLiteralValid(t *testing.T) {
	tests := []struct {
		raw       string
		want      DurationValue
		canonical string
	}{
		{"0s", DurationValue{0, 0, diag.Span{}}, "0s"},
		{"-0s", DurationValue{0, 0, diag.Span{}}, "0s"},
		{"0.0s", DurationValue{0, 0, diag.Span{}}, "0s"},
		{"-0.000ms", DurationValue{0, 0, diag.Span{}}, "0s"},
		{"5s", DurationValue{5, 0, diag.Span{}}, "5s"},
		{"-5s", DurationValue{-5, 0, diag.Span{}}, "-5s"},
		{"30s", DurationValue{30, 0, diag.Span{}}, "30s"},
		{"1m", DurationValue{60, 0, diag.Span{}}, "1m"},
		{"1h", DurationValue{3600, 0, diag.Span{}}, "1h"},
		{"500ms", DurationValue{0, 500_000_000, diag.Span{}}, "500ms"},
		{"-500ms", DurationValue{0, -500_000_000, diag.Span{}}, "-500ms"},
		{"250us", DurationValue{0, 250_000, diag.Span{}}, "250us"},
		{"250\u00b5s", DurationValue{0, 250_000, diag.Span{}}, "250us"}, // U+00B5 micro sign
		{"250\u03bcs", DurationValue{0, 250_000, diag.Span{}}, "250us"}, // U+03BC Greek mu
		{"42ns", DurationValue{0, 42, diag.Span{}}, "42ns"},
		{"-42ns", DurationValue{0, -42, diag.Span{}}, "-42ns"},
		// Fractional literals (exact decimal scaling, zero float drift)
		{"1.5s", DurationValue{1, 500_000_000, diag.Span{}}, "1.5s"},
		{"-1.5s", DurationValue{-1, -500_000_000, diag.Span{}}, "-1.5s"},
		{"1.500000000000s", DurationValue{1, 500_000_000, diag.Span{}}, "1.5s"},
		{"0.25ms", DurationValue{0, 250_000, diag.Span{}}, "250us"},
		{"-0.25ms", DurationValue{0, -250_000, diag.Span{}}, "-250us"},
		{"0.0001ms", DurationValue{0, 100, diag.Span{}}, "100ns"},
		{"1.5h", DurationValue{5400, 0, diag.Span{}}, "90m"},
		{"0.5m", DurationValue{30, 0, diag.Span{}}, "30s"},
		{"0.000000001h", DurationValue{0, 3600, diag.Span{}}, "3600ns"},
		{"1.000000001s", DurationValue{1, 1, diag.Span{}}, "1.000000001s"},
		// Compound durations
		{"1m30s", DurationValue{90, 0, diag.Span{}}, "90s"},
		{"-1h15m500ms", DurationValue{-4500, -500_000_000, diag.Span{}}, "-4500.5s"},
		{"1h2m3s4ms5us6ns", DurationValue{3723, 4_005_006, diag.Span{}}, "3723.004005006s"},
		{"1500ms", DurationValue{1, 500_000_000, diag.Span{}}, "1.5s"},
		// Full protobuf Duration boundary values (±10,000 years = ±315,576,000,000s)
		{"87660000h", DurationValue{315576000000, 0, diag.Span{}}, "87660000h"},
		{"-87660000h", DurationValue{-315576000000, 0, diag.Span{}}, "-87660000h"},
		{"315576000000s", DurationValue{315576000000, 0, diag.Span{}}, "87660000h"},
		{"-315576000000s", DurationValue{-315576000000, 0, diag.Span{}}, "-87660000h"},
		{"315576000000.999999999s", DurationValue{315576000000, 999_999_999, diag.Span{}}, "315576000000.999999999s"},
		{"-315576000000.999999999s", DurationValue{-315576000000, -999_999_999, diag.Span{}}, "-315576000000.999999999s"},
		{"315576000000999999999ns", DurationValue{315576000000, 999_999_999, diag.Span{}}, "315576000000.999999999s"},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseDurationLiteral(tc.raw)
			if err != nil {
				t.Fatalf("ParseDurationLiteral(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Errorf("ParseDurationLiteral(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
			canon := got.FormatCanonical()
			if canon != tc.canonical {
				t.Errorf("FormatCanonical() = %q, want %q", canon, tc.canonical)
			}
			// Idempotence: ParseDurationLiteral(FormatCanonical()) == got
			reparsed, err := ParseDurationLiteral(canon)
			if err != nil {
				t.Fatalf("re-parse canonical %q failed: %v", canon, err)
			}
			if reparsed != got {
				t.Errorf("re-parse canonical %q = %+v, want %+v", canon, reparsed, got)
			}
		})
	}
}

func TestParseDurationLiteralInvalid(t *testing.T) {
	invalid := []string{
		"",
		"-",
		"+5s",
		"5",
		"s",
		" 5s",
		"5s ",
		"01s",
		"00s",
		"1.s",
		".5s",
		"1d",
		"10kb",
		"1.5m30s",              // compound with fractional
		"1m30.5s",              // compound with fractional
		"30s1m",                // ascending units
		"1s2s",                 // duplicate units
		"1us2\u00b5s",          // duplicate microsecond units
		"0.5ns",                // sub-nanosecond
		"0.0000000001s",        // sub-nanosecond
		"1.00000000000000001h", // sub-nanosecond
		"315576000001s",        // > +315,576,000,000s
		"-315576000001s",       // < -315,576,000,000s
		"87660000h1s",          // > max
		"-87660000h1s",         // < min
		"9999999999999999999999999999999s",
		"1s-2ms",
		"1s_000ms",
	}

	for _, raw := range invalid {
		t.Run(raw, func(t *testing.T) {
			if d, err := ParseDurationLiteral(raw); err == nil {
				t.Errorf("ParseDurationLiteral(%q) succeeded with %+v, expected error", raw, d)
			}
		})
	}
}

func FuzzDurationRoundTrip(f *testing.F) {
	f.Add(int64(0), int32(0))
	f.Add(int64(30), int32(0))
	f.Add(int64(-1), int32(-500_000_000))
	f.Add(int64(0), int32(250_000))
	f.Add(int64(315576000000), int32(0))
	f.Add(int64(-315576000000), int32(-999_999_999))

	f.Fuzz(func(t *testing.T, secs int64, nanos int32) {
		// Clamp into valid protobuf Duration domain with matching sign.
		if secs > maxDurationSeconds {
			secs = secs % (maxDurationSeconds + 1)
		}
		if secs < minDurationSeconds {
			secs = secs % (maxDurationSeconds + 1)
		}
		nanos = nanos % int32(nanosPerSecond)
		if secs > 0 && nanos < 0 {
			nanos = -nanos
		} else if secs < 0 && nanos > 0 {
			nanos = -nanos
		}

		d := DurationValue{Seconds: secs, Nanos: nanos}
		canon := d.FormatCanonical()
		got, err := ParseDurationLiteral(canon)
		if err != nil {
			t.Fatalf("ParseDurationLiteral(%q) for (%d, %d) failed: %v", canon, secs, nanos, err)
		}
		if got != d {
			t.Fatalf("round-trip mismatch for (%d, %d): canon=%q got=%+v", secs, nanos, canon, got)
		}
	})
}

// buildGatewayDoc constructs the canonical gateway.ell IRDocument from Proposal 02 §4.2.
func buildGatewayDoc() *IRDocument {
	return &IRDocument{
		APIVersion: "v3",
		Bootstrap: &BootstrapNode{
			Node:  &NodeSpec{ID: "edge-proxy-1", Cluster: "edge-gateway"},
			Admin: &AdminSpec{Address: &AddressSpec{Kind: AddressSocket, IP: "127.0.0.1", Port: 9901, HasPort: true}},
		},
		Resources: []*ResourceNode{
			{
				Kind: KindListener,
				Name: "https_ingress",
				Spec: &ListenerSpec{
					Address: &AddressSpec{Kind: AddressSocket, IP: "0.0.0.0", Port: 8443, HasPort: true},
					ListenerFilters: []*ListenerFilterSpec{
						{ShortName: "tls_inspector", HasEmptyConfig: true},
					},
					FilterChains: []*FilterChainSpec{{
						Match: &FilterChainMatchSpec{ServerNames: []string{"api.example.com"}},
						TransportSocket: &TransportSocketSpec{
							TLS: &TlsContextSpec{
								IsDownstream: true,
								Certificates: []*TlsCertificateSpec{{
									Chain:      &DataSource{Kind: DataSourceFilename, Value: "/etc/envoy/certs/api.crt"},
									PrivateKey: &DataSource{Kind: DataSourceFilename, Value: "/etc/envoy/certs/api.key"},
								}},
								ALPNProtocols: []string{"h2", "http/1.1"},
								MinVersion:    "TLSv1_2",
							},
						},
						Filters: []*NetworkFilterSpec{{
							Kind: NetworkFilterHCM,
							HCM: &HttpConnectionManagerSpec{
								StatPrefix:        "ingress_http",
								UseRemoteAddress:  ptr(false),
								StreamIdleTimeout: &DurationValue{Seconds: 30},
								AccessLogs: []*AccessLogSpec{
									{ShortName: "file", Path: "/dev/stdout"},
								},
								RouteConfig: &RouteConfigSpec{
									Name: "local_routes",
									VirtualHosts: []*VirtualHostSpec{{
										Name:    "api_vhost",
										Domains: []string{"api.example.com"},
										Routes: []*RouteSpec{
											{
												Match:      &RouteMatchSpec{PathKind: PathMatchPrefix, PathValue: "/v1/"},
												ActionKind: RouteActionForward,
												Forward: &ForwardActionSpec{
													Cluster: "backend_api",
													Timeout: &DurationValue{Seconds: 5},
													RetryPolicy: &RetryPolicySpec{
														RetryOnRaw:    "5xx,reset",
														RetryOnTokens: []string{"5xx", "reset"},
														UseListForm:   true,
														NumRetries:    ptr(uint32(3)),
													},
												},
												RequestHeaders: &HeaderMutationsSpec{
													UseShorthand: true,
													Options: []*HeaderValueOptionSpec{
														{Key: "x-gateway", Value: "ell", AppendAction: "APPEND_IF_EXISTS_OR_ADD"},
													},
												},
											},
											{
												Match:      &RouteMatchSpec{PathKind: PathMatchExact, PathValue: "/healthz"},
												ActionKind: RouteActionDirectResponse,
												DirectResponse: &DirectResponseSpec{
													Status: 200,
													Body:   &DataSource{Kind: DataSourceInlineString, Value: "ok\n"},
												},
											},
										},
									}},
								},
								HttpFilters: []*HttpFilterSpec{
									{
										FilterName: "envoy.filters.http.buffer",
										Typed: &TypedMessage{
											TypeURL: "type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer",
											Fields: []FieldEntry{
												{Name: "max_request_bytes", Value: &ByteSizeValue{Bytes: 1048576, Raw: "1MiB"}},
											},
										},
									},
									{
										FilterName: "acme.filters.http.audit",
										Raw: &RawExtension{
											TypeURL:  "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig",
											Encoding: EncodingJSON,
											JSONFields: []FieldEntry{
												{Name: "mode", Value: &StringValue{Val: "STRICT"}},
												{Name: "sample_rate", Value: &IntValue{Val: 100}},
											},
										},
									},
									{
										ShortName:      "router",
										HasEmptyConfig: true,
									},
								},
							},
						}},
					}},
				},
			},
			{
				Kind: KindCluster,
				Name: "backend_api",
				Spec: &ClusterSpec{
					DiscoveryType:            "STRICT_DNS",
					ConnectTimeout:           &DurationValue{Seconds: 2},
					LbPolicy:                 "LEAST_REQUEST",
					PerConnectionBufferLimit: ptr(uint32(65536)),
					CircuitBreakers: &CircuitBreakersSpec{
						Thresholds: []*CircuitBreakerThresholdSpec{
							{Priority: "DEFAULT", MaxConnections: ptr(uint32(0))},
						},
					},
					HealthChecks: []*HealthCheckSpec{{
						Interval:           &DurationValue{Seconds: 10},
						Timeout:            &DurationValue{Seconds: 2},
						UnhealthyThreshold: ptr(uint32(3)),
						HealthyThreshold:   ptr(uint32(1)),
						Kind:               HealthCheckHTTP,
						HTTP:               &HttpHealthCheckSpec{Path: "/healthz"},
					}},
					TransportSocket: &TransportSocketSpec{
						TLS: &TlsContextSpec{
							IsDownstream: false,
							SNI:          "backend.internal",
							Validation: &ValidationContextSpec{
								TrustedCA: &DataSource{Kind: DataSourceFilename, Value: "/etc/ssl/certs/ca.pem"},
							},
						},
					},
					Endpoints: &EndpointsSpec{
						ClusterName: "backend_api",
						Localities: []*LocalityEndpointsSpec{{
							Region: "us-west-2",
							Zone:   "us-west-2a",
							Endpoints: []*EndpointSpec{
								{Address: &AddressSpec{Kind: AddressSocket, IP: "10.0.1.10", Port: 8080, HasPort: true}, Weight: ptr(uint32(1))},
								{Address: &AddressSpec{Kind: AddressSocket, IP: "10.0.1.11", Port: 8080, HasPort: true}, Weight: ptr(uint32(2))},
							},
						}},
					},
					Passthrough: Passthrough{
						RawFields: []FieldEntry{
							{Name: "dns_lookup_family", Value: &StringValue{Val: "V4_ONLY"}},
						},
						UnknownFields: []UnknownField{
							{Number: 99, WireType: 0, Data: []byte{0x01}},                    // varint
							{Number: 100, WireType: 1, Data: []byte{1, 2, 3, 4, 5, 6, 7, 8}}, // fixed64
							{Number: 101, WireType: 2, Data: []byte{0x03, 'a', 'b', 'c'}},    // length-delimited (with length prefix)
							{Number: 102, WireType: 3, Data: []byte{0x08, 0x01, 0x34}},       // start group + end group
							{Number: 103, WireType: 5, Data: []byte{1, 2, 3, 4}},             // fixed32
						},
					},
				},
			},
			{
				Kind: KindRouteConfig,
				Name: "standalone_rc",
				Spec: &RouteConfigSpec{Name: "standalone_rc"},
			},
			{
				Kind: KindEndpoints,
				Name: "standalone_eds",
				Spec: &EndpointsSpec{ClusterName: "standalone_eds"},
			},
			{
				Kind: KindSecret,
				Name: "tls_cert",
				Spec: &SecretSpec{
					Name: "tls_cert",
					Kind: SecretTlsCertificate,
					TlsCertificate: &TlsCertificateSpec{
						Chain: &DataSource{Kind: DataSourceInlineBytes, Bytes: []byte{0x01, 0x02}},
					},
				},
			},
			{
				Kind: KindTypedResource,
				Name: "custom_res",
				Spec: &TypedMessage{
					TypeURL: "type.googleapis.com/envoy.config.cluster.v3.Cluster",
					Fields: []FieldEntry{
						{Name: "open_enum", Value: &EnumValue{Number: 99, IsExplicitNumber: true}},
						{Name: "named_enum", Value: &EnumValue{Name: "STRICT_DNS"}},
						{Name: "dur", Value: &DurationValue{Seconds: -315576000000, Nanos: -999_999_999}},
						{Name: "raw_ext", Value: &RawExtensionValue{Extension: &RawExtension{
							TypeURL:  "type.googleapis.com/acme.Bin",
							Encoding: EncodingWireBytes,
							RawBytes: []byte{0x08, 0x96, 0x01},
						}}},
					},
				},
			},
		},
	}
}

func TestVerifyIRValidGatewayDocument(t *testing.T) {
	doc := buildGatewayDoc()
	if diags := VerifyIR(doc); len(diags) != 0 {
		t.Fatalf("VerifyIR(gatewayDoc) returned unexpected diagnostics: %v", diags)
	}
}

func assertHasDiagCode(t *testing.T, diags []diag.Diagnostic, wantCode string) {
	t.Helper()
	if len(diags) == 0 {
		t.Fatalf("expected diagnostic %s, got none", wantCode)
	}
	for _, d := range diags {
		if d.Code == wantCode {
			if d.Severity != diag.SeverityError {
				t.Errorf("diagnostic %s has severity %v, want SeverityError", wantCode, d.Severity)
			}
			return
		}
	}
	t.Errorf("expected diagnostic code %s in %v", wantCode, diags)
}

func TestVerifyIRDurationE2020(t *testing.T) {
	tests := []struct {
		name string
		dur  *DurationValue
	}{
		{"seconds_above_max", &DurationValue{Seconds: 315576000001}},
		{"seconds_below_min", &DurationValue{Seconds: -315576000001}},
		{"nanos_above_max", &DurationValue{Seconds: 0, Nanos: 1_000_000_000}},
		{"nanos_below_min", &DurationValue{Seconds: 0, Nanos: -1_000_000_000}},
		{"mixed_pos_sec_neg_nanos", &DurationValue{Seconds: 1, Nanos: -1}},
		{"mixed_neg_sec_pos_nanos", &DurationValue{Seconds: -1, Nanos: 1}},
	}

	for _, tc := range tests {
		t.Run("spec_"+tc.name, func(t *testing.T) {
			doc := &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindCluster,
					Name: "c",
					Spec: &ClusterSpec{ConnectTimeout: tc.dur},
				}},
			}
			assertHasDiagCode(t, VerifyIR(doc), "E2020")
		})
		t.Run("raw_value_"+tc.name, func(t *testing.T) {
			doc := &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindTypedResource,
					Name: "t",
					Spec: &TypedMessage{
						TypeURL: "type.googleapis.com/test.Msg",
						Fields: []FieldEntry{
							{Name: "timeout", Value: tc.dur},
						},
					},
				}},
			}
			assertHasDiagCode(t, VerifyIR(doc), "E2020")
		})
	}
}

func TestVerifyIRStructuralInvariantsE2022(t *testing.T) {
	tests := []struct {
		name string
		doc  *IRDocument
	}{
		{
			name: "nil_doc",
			doc:  nil,
		},
		{
			name: "nil_resource_node",
			doc:  &IRDocument{Resources: []*ResourceNode{nil}},
		},
		{
			name: "resource_kind_spec_mismatch",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindListener,
					Name: "l",
					Spec: &ClusterSpec{},
				}},
			},
		},
		{
			name: "resource_nil_spec",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindCluster,
					Name: "c",
					Spec: (*ClusterSpec)(nil),
				}},
			},
		},
		{
			name: "unknown_resource_kind",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: ResourceKind("bogus"),
					Spec: &ClusterSpec{},
				}},
			},
		},
		{
			name: "raw_extension_json_with_bytes",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindTypedResource,
					Spec: &TypedMessage{
						TypeURL: "type.googleapis.com/test.Msg",
						Fields: []FieldEntry{{
							Name: "ext",
							Value: &RawExtensionValue{Extension: &RawExtension{
								TypeURL:  "type.googleapis.com/acme.Ext",
								Encoding: EncodingJSON,
								RawBytes: []byte{0x01},
							}},
						}},
					},
				}},
			},
		},
		{
			name: "raw_extension_wire_with_json_fields",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindTypedResource,
					Spec: &TypedMessage{
						TypeURL: "type.googleapis.com/test.Msg",
						Fields: []FieldEntry{{
							Name: "ext",
							Value: &RawExtensionValue{Extension: &RawExtension{
								TypeURL:    "type.googleapis.com/acme.Ext",
								Encoding:   EncodingWireBytes,
								JSONFields: []FieldEntry{{Name: "a", Value: &IntValue{Val: 1}}},
							}},
						}},
					},
				}},
			},
		},
		{
			name: "raw_extension_invalid_encoding",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindTypedResource,
					Spec: &TypedMessage{
						TypeURL: "type.googleapis.com/test.Msg",
						Fields: []FieldEntry{{
							Name: "ext",
							Value: &RawExtensionValue{Extension: &RawExtension{
								TypeURL:  "type.googleapis.com/acme.Ext",
								Encoding: 0,
							}},
						}},
					},
				}},
			},
		},
		{
			name: "raw_extension_empty_type_url",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindTypedResource,
					Spec: &TypedMessage{
						TypeURL: "type.googleapis.com/test.Msg",
						Fields: []FieldEntry{{
							Name: "ext",
							Value: &RawExtensionValue{Extension: &RawExtension{
								Encoding: EncodingJSON,
							}},
						}},
					},
				}},
			},
		},
		{
			name: "typed_message_empty_type_url",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindTypedResource,
					Spec: &TypedMessage{},
				}},
			},
		},
		{
			name: "unknown_field_invalid_wire_type_end_group",
			doc: &IRDocument{
				Bootstrap: &BootstrapNode{
					Passthrough: Passthrough{
						UnknownFields: []UnknownField{{Number: 10, WireType: 4, Data: []byte{0x00}}},
					},
				},
			},
		},
		{
			name: "unknown_field_invalid_number_zero",
			doc: &IRDocument{
				Bootstrap: &BootstrapNode{
					Passthrough: Passthrough{
						UnknownFields: []UnknownField{{Number: 0, WireType: 0, Data: []byte{0x01}}},
					},
				},
			},
		},
		{
			name: "unknown_field_reserved_number",
			doc: &IRDocument{
				Bootstrap: &BootstrapNode{
					Passthrough: Passthrough{
						UnknownFields: []UnknownField{{Number: 19000, WireType: 0, Data: []byte{0x01}}},
					},
				},
			},
		},
		{
			name: "unknown_field_empty_data",
			doc: &IRDocument{
				Bootstrap: &BootstrapNode{
					Passthrough: Passthrough{
						UnknownFields: []UnknownField{{Number: 99, WireType: 2, Data: nil}},
					},
				},
			},
		},
		{
			name: "unknown_field_fixed32_wrong_len",
			doc: &IRDocument{
				Bootstrap: &BootstrapNode{
					Passthrough: Passthrough{
						UnknownFields: []UnknownField{{Number: 99, WireType: 5, Data: []byte{1, 2, 3}}},
					},
				},
			},
		},
		{
			name: "unknown_field_fixed64_wrong_len",
			doc: &IRDocument{
				Bootstrap: &BootstrapNode{
					Passthrough: Passthrough{
						UnknownFields: []UnknownField{{Number: 99, WireType: 1, Data: []byte{1, 2, 3, 4}}},
					},
				},
			},
		},
		{
			name: "hcm_both_route_config_and_rds",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindListener,
					Spec: &ListenerSpec{
						FilterChains: []*FilterChainSpec{{
							Filters: []*NetworkFilterSpec{{
								Kind: NetworkFilterHCM,
								HCM: &HttpConnectionManagerSpec{
									RouteConfig: &RouteConfigSpec{},
									RDS:         &RdsSpec{RouteConfigName: "r"},
								},
							}},
						}},
					},
				}},
			},
		},
		{
			name: "network_filter_kind_mismatch",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindListener,
					Spec: &ListenerSpec{
						FilterChains: []*FilterChainSpec{{
							Filters: []*NetworkFilterSpec{{
								Kind:     NetworkFilterHCM,
								TcpProxy: &TcpProxySpec{StatPrefix: "tcp"},
							}},
						}},
					},
				}},
			},
		},
		{
			name: "transport_socket_mutually_exclusive",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindCluster,
					Spec: &ClusterSpec{
						TransportSocket: &TransportSocketSpec{
							TLS:   &TlsContextSpec{},
							Typed: &TypedMessage{TypeURL: "type.googleapis.com/x"},
						},
					},
				}},
			},
		},
		{
			name: "tls_validation_and_validation_sds",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindCluster,
					Spec: &ClusterSpec{
						TransportSocket: &TransportSocketSpec{
							TLS: &TlsContextSpec{
								Validation:    &ValidationContextSpec{},
								ValidationSDS: &SDSRefValue{Name: "ca"},
							},
						},
					},
				}},
			},
		},
		{
			name: "http_filter_empty_and_typed",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindListener,
					Spec: &ListenerSpec{
						FilterChains: []*FilterChainSpec{{
							Filters: []*NetworkFilterSpec{{
								Kind: NetworkFilterHCM,
								HCM: &HttpConnectionManagerSpec{
									HttpFilters: []*HttpFilterSpec{{
										ShortName:      "router",
										HasEmptyConfig: true,
										Typed:          &TypedMessage{TypeURL: "type.googleapis.com/x"},
									}},
								},
							}},
						}},
					},
				}},
			},
		},
		{
			name: "route_action_mismatch",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindRouteConfig,
					Spec: &RouteConfigSpec{
						VirtualHosts: []*VirtualHostSpec{{
							Routes: []*RouteSpec{{
								ActionKind: RouteActionForward,
								Redirect:   &RedirectActionSpec{HostRedirect: "example.com"},
							}},
						}},
					},
				}},
			},
		},
		{
			name: "forward_action_cluster_and_weighted",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindRouteConfig,
					Spec: &RouteConfigSpec{
						VirtualHosts: []*VirtualHostSpec{{
							Routes: []*RouteSpec{{
								ActionKind: RouteActionForward,
								Forward: &ForwardActionSpec{
									Cluster:          "c1",
									WeightedClusters: []*WeightedClusterSpec{{Name: "c2"}},
								},
							}},
						}},
					},
				}},
			},
		},
		{
			name: "cluster_discovery_and_custom_type",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindCluster,
					Spec: &ClusterSpec{
						DiscoveryType:     "STATIC",
						CustomClusterType: &TypedMessage{TypeURL: "type.googleapis.com/custom"},
					},
				}},
			},
		},
		{
			name: "health_check_kind_mismatch",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindCluster,
					Spec: &ClusterSpec{
						HealthChecks: []*HealthCheckSpec{{
							Kind: HealthCheckTCP,
							HTTP: &HttpHealthCheckSpec{Path: "/"},
						}},
					},
				}},
			},
		},
		{
			name: "health_check_payload_text_and_binary",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindCluster,
					Spec: &ClusterSpec{
						HealthChecks: []*HealthCheckSpec{{
							Kind: HealthCheckTCP,
							TCP: &TcpHealthCheckSpec{
								Send: &HealthCheckPayloadSpec{Text: "00", Binary: []byte{0}},
							},
						}},
					},
				}},
			},
		},
		{
			name: "address_port_and_named_port",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindListener,
					Spec: &ListenerSpec{
						Address: &AddressSpec{Kind: AddressSocket, IP: "0.0.0.0", HasPort: true, Port: 80, NamedPort: "http"},
					},
				}},
			},
		},
		{
			name: "data_source_bytes_with_filename_kind",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindSecret,
					Spec: &SecretSpec{
						Kind:          SecretGenericSecret,
						GenericSecret: &DataSource{Kind: DataSourceFilename, Bytes: []byte{1, 2}},
					},
				}},
			},
		},
		{
			name: "secret_kind_mismatch",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindSecret,
					Spec: &SecretSpec{
						Kind:           SecretGenericSecret,
						TlsCertificate: &TlsCertificateSpec{},
					},
				}},
			},
		},
		{
			name: "access_log_path_on_stdout",
			doc: &IRDocument{
				Bootstrap: &BootstrapNode{
					Admin: &AdminSpec{
						AccessLogs: []*AccessLogSpec{{ShortName: "stdout", Path: "/tmp/a.log"}},
					},
				},
			},
		},
		{
			name: "enum_value_missing_name",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindTypedResource,
					Spec: &TypedMessage{
						TypeURL: "type.googleapis.com/x",
						Fields:  []FieldEntry{{Name: "e", Value: &EnumValue{}}},
					},
				}},
			},
		},
		{
			name: "field_entry_nil_value",
			doc: &IRDocument{
				Bootstrap: &BootstrapNode{
					Passthrough: Passthrough{
						RawFields: []FieldEntry{{Name: "k", Value: nil}},
					},
				},
			},
		},
		{
			name: "named_extension_both_typed_and_raw",
			doc: &IRDocument{
				Resources: []*ResourceNode{{
					Kind: KindRouteConfig,
					Spec: &RouteConfigSpec{
						VirtualHosts: []*VirtualHostSpec{{
							TypedPerFilterConfig: []*NamedExtension{{
								Key:   "f",
								Typed: &TypedMessage{TypeURL: "type.googleapis.com/a"},
								Raw:   &RawExtension{TypeURL: "type.googleapis.com/b", Encoding: EncodingJSON},
							}},
						}},
					},
				}},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			diags := VerifyIR(tc.doc)
			assertHasDiagCode(t, diags, "E2022")
		})
	}
}

func TestWrapperPresenceDistinction(t *testing.T) {
	// Verify nil vs explicit zero/false representation on wrapper fields.
	hcmOmitted := &HttpConnectionManagerSpec{}
	hcmFalse := &HttpConnectionManagerSpec{UseRemoteAddress: ptr(false)}
	if hcmOmitted.UseRemoteAddress != nil {
		t.Fatal("expected nil UseRemoteAddress when omitted")
	}
	if hcmFalse.UseRemoteAddress == nil || *hcmFalse.UseRemoteAddress != false {
		t.Fatal("expected non-nil pointer to false for explicit false wrapper")
	}

	cbOmitted := &CircuitBreakerThresholdSpec{}
	cbZero := &CircuitBreakerThresholdSpec{MaxConnections: ptr(uint32(0))}
	if cbOmitted.MaxConnections != nil {
		t.Fatal("expected nil MaxConnections when omitted")
	}
	if cbZero.MaxConnections == nil || *cbZero.MaxConnections != 0 {
		t.Fatal("expected non-nil pointer to 0 for explicit zero wrapper")
	}
}
