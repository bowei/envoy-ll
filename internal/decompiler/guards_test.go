package decompiler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	udpatypev1 "github.com/cncf/xds/go/udpa/type/v1"
	xdstypev3 "github.com/cncf/xds/go/xds/type/v3"
	accesslogv3 "github.com/envoyproxy/go-control-plane/envoy/config/accesslog/v3"
	adminv3 "github.com/envoyproxy/go-control-plane/envoy/admin/v3"
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	tracev3 "github.com/envoyproxy/go-control-plane/envoy/config/trace/v3"
	filelogv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/access_loggers/file/v3"
	streamlogv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/access_loggers/stream/v3"
	bufferv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/buffer/v3"
	routerv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	tlsinspv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/listener/tls_inspector/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	tcpv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/tcp_proxy/v3"
	rawbufv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/raw_buffer/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	httpupv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/upstreams/http/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func mustAny(t *testing.T, msg proto.Message) *anypb.Any {
	t.Helper()
	a, err := anypb.New(msg)
	if err != nil {
		t.Fatalf("anypb.New(%T): %v", msg, err)
	}
	return a
}

func assertValidELLAndIR(t *testing.T, res *DecompileResult) {
	t.Helper()
	if res == nil {
		t.Fatal("nil DecompileResult")
	}
	if irDiags := ir.VerifyIR(res.IR); diag.HasErrors(irDiags) {
		t.Errorf("VerifyIR failed: %v", irDiags)
	}
	if _, pDiags := syntax.Parse("test.ell", res.Source); diag.HasErrors(pDiags) {
		t.Errorf("syntax.Parse failed: %v\n--- SOURCE ---\n%s", pDiags, string(res.Source))
	}
	if !bytes.Equal(res.Source, syntax.Format(res.CST)) {
		t.Errorf("Source != syntax.Format(CST)")
	}
}

func TestNoCompilerImport(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, ent.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", ent.Name(), err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.Contains(p, "/internal/compiler") {
				t.Errorf("%s imports forbidden package %q", filepath.Base(ent.Name()), p)
			}
		}
	}
}

func TestTypedStructStaysTier2(t *testing.T) {
	v3Struct, _ := structpb.NewStruct(map[string]any{"enabled": true, "limit": 42})
	v1Struct, _ := structpb.NewStruct(map[string]any{"legacy": "yes"})

	hcm := &hcmv3.HttpConnectionManager{
		StatPrefix: "ts_test",
		HttpFilters: []*hcmv3.HttpFilter{
			{
				Name: "custom.v3.filter",
				ConfigType: &hcmv3.HttpFilter_TypedConfig{
					TypedConfig: mustAny(t, &xdstypev3.TypedStruct{
						TypeUrl: "type.googleapis.com/acme.custom.v3.Config",
						Value:   v3Struct,
					}),
				},
			},
			{
				Name: "custom.v1.filter",
				ConfigType: &hcmv3.HttpFilter_TypedConfig{
					TypedConfig: mustAny(t, &udpatypev1.TypedStruct{
						TypeUrl: "type.googleapis.com/acme.custom.v1.Legacy",
						Value:   v1Struct,
					}),
				},
			},
		},
	}

	lis := &listenerv3.Listener{
		Name: "ts_listener",
		FilterChains: []*listenerv3.FilterChain{
			{
				Filters: []*listenerv3.Filter{
					{
						Name:       "envoy.filters.network.http_connection_manager",
						ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: mustAny(t, hcm)},
					},
				},
			},
		},
	}

	res, diags := DecompileProtos(context.Background(), []proto.Message{lis}, DefaultDecompileOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertValidELLAndIR(t, res)

	if hasDiagCode(diags, CodeUnregisteredJSONAny) || hasDiagCode(diags, CodeUnregisteredRawAny) {
		t.Errorf("TypedStruct must NOT trigger W4003/W4004, got %v", diags)
	}
	src := string(res.Source)
	if !strings.Contains(src, `typed "xds.type.v3.TypedStruct"`) {
		t.Errorf("missing Tier-2 xds.type.v3.TypedStruct:\n%s", src)
	}
	if !strings.Contains(src, `typed "udpa.type.v1.TypedStruct"`) {
		t.Errorf("missing Tier-2 udpa.type.v1.TypedStruct:\n%s", src)
	}
	if strings.Contains(src, `any "`) {
		t.Errorf("TypedStruct must never be rewritten to Tier-3 any:\n%s", src)
	}
}

func TestUnregisteredAnyJSONPrecisionAndAnyRaw(t *testing.T) {
	// 1. JSON overlay with uint64 > 2^53 (18446744073709551615) via DecodeWire.
	yamlInput := `
"@type": type.googleapis.com/envoy.config.listener.v3.Listener
name: big_int_lis
filter_chains:
  - filters:
      - name: acme.custom.net
        typed_config:
          "@type": type.googleapis.com/acme.custom.v1.NetCfg
          big_uint: 18446744073709551615
          neg_int: -9223372036854775808
`
	res, diags := Decompile(context.Background(), []byte(yamlInput), DefaultDecompileOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertValidELLAndIR(t, res)
	if !hasDiagCode(diags, CodeUnregisteredJSONAny) {
		t.Errorf("expected W4003, got %v", diags)
	}
	src := string(res.Source)
	if !strings.Contains(src, "big_uint = 18446744073709551615") {
		t.Errorf("lost uint64 precision in any overlay:\n%s", src)
	}
	if !strings.Contains(src, "neg_int  = -9223372036854775808") {
		t.Errorf("lost int64 min precision in any overlay:\n%s", src)
	}

	// 2. Unregistered binary Any -> any_raw (W4004).
	rawBytes := []byte{0x0a, 0x04, 't', 'e', 's', 't'}
	lis := &listenerv3.Listener{
		Name: "raw_any_lis",
		FilterChains: []*listenerv3.FilterChain{
			{
				Filters: []*listenerv3.Filter{
					{
						Name: "acme.binary.net",
						ConfigType: &listenerv3.Filter_TypedConfig{
							TypedConfig: &anypb.Any{
								TypeUrl: "type.googleapis.com/acme.binary.v1.Opaque",
								Value:   rawBytes,
							},
						},
					},
				},
			},
		},
	}
	res2, diags2 := DecompileProtos(context.Background(), []proto.Message{lis}, DefaultDecompileOptions())
	if diag.HasErrors(diags2) {
		t.Fatalf("unexpected errors: %v", diags2)
	}
	assertValidELLAndIR(t, res2)
	if !hasDiagCode(diags2, CodeUnregisteredRawAny) {
		t.Errorf("expected W4004, got %v", diags2)
	}
	wantB64 := base64.StdEncoding.EncodeToString(rawBytes)
	if !strings.Contains(string(res2.Source), `any_raw "type.googleapis.com/acme.binary.v1.Opaque"`) ||
		!strings.Contains(string(res2.Source), `value_base64 = "`+wantB64+`"`) {
		t.Errorf("unexpected any_raw output:\n%s", string(res2.Source))
	}
}

func TestUnknownFieldsAllFiveWireTypes(t *testing.T) {
	var raw []byte
	// WireType 0: Varint (field 91, value 42)
	raw = protowire.AppendTag(raw, 91, protowire.VarintType)
	raw = protowire.AppendVarint(raw, 42)
	// WireType 1: Fixed64 (field 92)
	raw = protowire.AppendTag(raw, 92, protowire.Fixed64Type)
	raw = protowire.AppendFixed64(raw, 0x0102030405060708)
	// WireType 2: Bytes (field 93, "hello" — Data MUST include the varint length prefix!)
	raw = protowire.AppendTag(raw, 93, protowire.BytesType)
	raw = protowire.AppendString(raw, "hello")
	// WireType 3: StartGroup..EndGroup (field 94 containing inner field 1 = 7)
	raw = protowire.AppendTag(raw, 94, protowire.StartGroupType)
	raw = protowire.AppendTag(raw, 1, protowire.VarintType)
	raw = protowire.AppendVarint(raw, 7)
	raw = protowire.AppendTag(raw, 94, protowire.EndGroupType)
	// WireType 5: Fixed32 (field 95)
	raw = protowire.AppendTag(raw, 95, protowire.Fixed32Type)
	raw = protowire.AppendFixed32(raw, 0xdeadbeef)

	c := &clusterv3.Cluster{Name: "uf_cluster"}
	c.ProtoReflect().SetUnknown(raw)

	res, diags := DecompileProtos(context.Background(), []proto.Message{c}, DefaultDecompileOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertValidELLAndIR(t, res)

	if !hasDiagCode(diags, CodeUnknownWireFields) {
		t.Errorf("expected W4006, got %v", diags)
	}
	if res.Stats.UnknownFields != 5 {
		t.Errorf("Stats.UnknownFields = %d, want 5", res.Stats.UnknownFields)
	}

	// Re-assemble wire bytes directly from IR UnknownFields and verify bit-for-bit equality!
	cs := res.IR.Resources[0].Spec.(*ir.ClusterSpec)
	var rebuilt []byte
	for _, uf := range cs.UnknownFields {
		rebuilt = protowire.AppendTag(rebuilt, protowire.Number(uf.Number), protowire.Type(uf.WireType))
		rebuilt = append(rebuilt, uf.Data...)
	}
	if !bytes.Equal(rebuilt, raw) {
		t.Errorf("rebuilt unknown wire bytes mismatch:\ngot  %x\nwant %x", rebuilt, raw)
	}
}

func TestNonCanonicalFilterAndSocketNames(t *testing.T) {
	hcm := &hcmv3.HttpConnectionManager{
		StatPrefix: "legacy",
		AccessLog: []*accesslogv3.AccessLog{
			{
				Name:       "envoy.file_access_log", // legacy non-canonical name
				ConfigType: &accesslogv3.AccessLog_TypedConfig{TypedConfig: mustAny(t, &filelogv3.FileAccessLog{Path: "/tmp/a.log"})},
			},
		},
		HttpFilters: []*hcmv3.HttpFilter{
			{
				Name:       "envoy.router", // legacy non-canonical name
				ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: mustAny(t, &routerv3.Router{})},
			},
		},
	}

	lis := &listenerv3.Listener{
		Name: "legacy_lis",
		ListenerFilters: []*listenerv3.ListenerFilter{
			{
				Name:       "envoy.listener.tls_inspector", // legacy
				ConfigType: &listenerv3.ListenerFilter_TypedConfig{TypedConfig: mustAny(t, &tlsinspv3.TlsInspector{})},
			},
		},
		FilterChains: []*listenerv3.FilterChain{
			{
				TransportSocket: &corev3.TransportSocket{
					Name:       "tls", // non-canonical
					ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: mustAny(t, &tlsv3.DownstreamTlsContext{})},
				},
				Filters: []*listenerv3.Filter{
					{
						Name:       "envoy.http_connection_manager", // legacy
						ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: mustAny(t, hcm)},
					},
				},
			},
		},
	}

	res, diags := DecompileProtos(context.Background(), []proto.Message{lis}, DefaultDecompileOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertValidELLAndIR(t, res)

	w4001Count := 0
	for _, d := range diags {
		if d.Code == CodeNonCanonicalName {
			w4001Count++
		}
	}
	if w4001Count != 5 {
		t.Errorf("expected 5 W4001 warnings, got %d (%v)", w4001Count, diags)
	}
	src := string(res.Source)
	for _, want := range []string{
		`filter_name = "envoy.listener.tls_inspector"`,
		`name = "tls"`,
		`filter_name = "envoy.http_connection_manager"`,
		`filter_name = "envoy.file_access_log"`,
		`filter_name = "envoy.router"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("expected explicit override %s in:\n%s", want, src)
		}
	}
}

func TestHeaderMutationsShorthandAndFallbacks(t *testing.T) {
	rc := &routev3.RouteConfiguration{
		Name: "hdr_test",
		VirtualHosts: []*routev3.VirtualHost{
			{
				Name:    "vh",
				Domains: []string{"*"},
				Routes: []*routev3.Route{
					{
						Name:  "set_shorthand",
						Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/set"}},
						Action: &routev3.Route_Route{Route: &routev3.RouteAction{
							ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: "c1"},
						}},
						RequestHeadersToAdd: []*corev3.HeaderValueOption{
							{Header: &corev3.HeaderValue{Key: "x-one", Value: "1"}, AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD},
							{Header: &corev3.HeaderValue{Key: "x-two", Value: "2"}, AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD},
						},
						RequestHeadersToRemove: []string{"x-drop"},
					},
					{
						Name:  "mixed_and_dup_fallback",
						Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/fb"}},
						Action: &routev3.Route_Route{Route: &routev3.RouteAction{
							ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: "c1"},
						}},
						RequestHeadersToAdd: []*corev3.HeaderValueOption{
							{Header: &corev3.HeaderValue{Key: "x-a", Value: "1"}, AppendAction: corev3.HeaderValueOption_APPEND_IF_EXISTS_OR_ADD},
							{Header: &corev3.HeaderValue{Key: "x-b", Value: "2"}, AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD},
							{Header: &corev3.HeaderValue{Key: "x-a", Value: "3"}, Append: wrapperspb.Bool(false), KeepEmptyValue: true},
						},
					},
				},
			},
		},
	}

	res, diags := DecompileProtos(context.Background(), []proto.Message{rc}, DefaultDecompileOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertValidELLAndIR(t, res)

	if !hasDiagCode(diags, CodeDeprecatedField) {
		t.Errorf("expected W4002 for deprecated HeaderValueOption.append, got %v", diags)
	}

	src := string(res.Source)
	if !strings.Contains(src, "set {\n") || !strings.Contains(src, `remove = ["x-drop"]`) {
		t.Errorf("expected set {} shorthand and remove list:\n%s", src)
	}
	if !strings.Contains(src, `header "x-a" {`) || !strings.Contains(src, `append           = false`) || !strings.Contains(src, `keep_empty_value = true`) {
		t.Errorf("expected ordered header fallback with deprecated append & keep_empty_value:\n%s", src)
	}
}

func TestRetryOnAndAddressAndDataSourceFallbacks(t *testing.T) {
	rc := &routev3.RouteConfiguration{
		Name: "retry_ds",
		VirtualHosts: []*routev3.VirtualHost{
			{
				Name:    "vh",
				Domains: []string{"*"},
				Routes: []*routev3.Route{
					{
						Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/"}},
						Action: &routev3.Route_Route{
							Route: &routev3.RouteAction{
								ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: "c1"},
								RetryPolicy: &routev3.RetryPolicy{
									RetryOn: "5xx, reset", // whitespace -> MUST stay verbatim string
								},
							},
						},
					},
					{
						Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Path{Path: "/watched"}},
						Action: &routev3.Route_DirectResponse{
							DirectResponse: &routev3.DirectResponseAction{
								Status: 200,
								Body: &corev3.DataSource{
									Specifier:        &corev3.DataSource_Filename{Filename: "/etc/body.txt"},
									WatchedDirectory: &corev3.WatchedDirectory{Path: "/etc"},
								},
							},
						},
					},
				},
			},
		},
	}

	lisUDP := &listenerv3.Listener{
		Name: "udp_lis",
		Address: &corev3.Address{
			Address: &corev3.Address_SocketAddress{
				SocketAddress: &corev3.SocketAddress{
					Protocol:      corev3.SocketAddress_UDP,
					Address:       "::1",
					PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 5353},
					Ipv4Compat:    true,
				},
			},
		},
	}
	lisPipe := &listenerv3.Listener{
		Name: "pipe_lis",
		Address: &corev3.Address{
			Address: &corev3.Address_Pipe{
				Pipe: &corev3.Pipe{Path: "/var/run/envoy.sock", Mode: 0600},
			},
		},
	}
	lisInternal := &listenerv3.Listener{
		Name: "internal_lis",
		Address: &corev3.Address{
			Address: &corev3.Address_EnvoyInternalAddress{
				EnvoyInternalAddress: &corev3.EnvoyInternalAddress{
					AddressNameSpecifier: &corev3.EnvoyInternalAddress_ServerListenerName{ServerListenerName: "inner"},
					EndpointId:           "ep1",
				},
			},
		},
	}

	res, diags := DecompileProtos(context.Background(), []proto.Message{rc, lisUDP, lisPipe, lisInternal}, DefaultDecompileOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertValidELLAndIR(t, res)

	src := string(res.Source)
	for _, want := range []string{
		`retry_on = "5xx, reset"`,
		`body {`,
		`watched_directory {`,
		`protocol    = UDP`,
		`ipv4_compat = true`,
		`pipe {`,
		`mode = 384`,
		`envoy_internal {`,
		`server_listener_name = "inner"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}
}

func TestConfigDumpRedactedSecretsMissingEDSAndRawDelegation(t *testing.T) {
	cd := &adminv3.ConfigDump{
		Configs: []*anypb.Any{
			mustAny(t, &adminv3.BootstrapConfigDump{
				Bootstrap: &bootstrapv3.Bootstrap{
					Node: &corev3.Node{Id: "mesh-1"},
				},
			}),
			mustAny(t, &adminv3.ClustersConfigDump{
				DynamicActiveClusters: []*adminv3.ClustersConfigDump_DynamicCluster{
					{
						Cluster: mustAny(t, &clusterv3.Cluster{
							Name:                 "eds_svc",
							ClusterDiscoveryType: &clusterv3.Cluster_Type{Type: clusterv3.Cluster_EDS},
							ConnectTimeout:       durationpb.New(0),
						}),
					},
				},
			}),
			mustAny(t, &adminv3.SecretsConfigDump{
				DynamicActiveSecrets: []*adminv3.SecretsConfigDump_DynamicSecret{
					{
						Name: "app_tls",
						Secret: mustAny(t, &tlsv3.Secret{
							Name: "app_tls",
							Type: &tlsv3.Secret_TlsCertificate{
								TlsCertificate: &tlsv3.TlsCertificate{
									PrivateKey: &corev3.DataSource{
										Specifier: &corev3.DataSource_InlineBytes{InlineBytes: []byte("[redacted]")},
									},
								},
							},
						}),
					},
				},
			}),
		},
	}

	// Path B: Direct raw *adminv3.ConfigDump passed to DecompileProtos.
	resDirect, diagsDirect := DecompileProtos(context.Background(), []proto.Message{cd}, DefaultDecompileOptions())
	if diag.HasErrors(diagsDirect) {
		t.Fatalf("DecompileProtos(ConfigDump) errors: %v", diagsDirect)
	}
	assertValidELLAndIR(t, resDirect)

	if resDirect.DetectedFormat != schema.FormatConfigDump {
		t.Errorf("DetectedFormat = %q, want config-dump", resDirect.DetectedFormat)
	}
	if !hasDiagCode(diagsDirect, CodeRedactedSecret) {
		t.Errorf("expected W4005 redacted secret warning, got %v", diagsDirect)
	}
	if !hasDiagCode(diagsDirect, CodeMissingEDSSection) {
		t.Errorf("expected W4007 missing EDS warning, got %v", diagsDirect)
	}
	if !hasDiagCode(diagsDirect, CodeConfigDumpMetadataProjected) {
		t.Errorf("expected I4003 metadata projected info, got %v", diagsDirect)
	}

	// Path A: Wire JSON ConfigDump via Decompile MUST match Path B byte-for-byte!
	reg, _ := schema.NewRegistry(schema.RegistryOptions{})
	wireJSON, err := schema.EncodeWire([]*schema.XDSMessage{{Message: cd}}, schema.FormatResourceJSON, reg)
	if err != nil {
		t.Fatalf("EncodeWire: %v", err)
	}
	opts := DefaultDecompileOptions()
	opts.Registry = reg
	opts.Format = schema.FormatConfigDump
	resWire, diagsWire := Decompile(context.Background(), wireJSON, opts)
	if diag.HasErrors(diagsWire) {
		t.Fatalf("Decompile(ConfigDump wire) errors: %v", diagsWire)
	}
	if !bytes.Equal(resDirect.Source, resWire.Source) {
		t.Errorf("Direct ConfigDump vs Wire ConfigDump mismatch:\n--- DIRECT ---\n%s\n--- WIRE ---\n%s", string(resDirect.Source), string(resWire.Source))
	}

	// Zero-value DecompileOptions{} has IncludeStatic=false, IncludeDynamic=false -> E4010!
	_, zeroDiags := Decompile(context.Background(), wireJSON, DecompileOptions{Format: schema.FormatConfigDump})
	if !hasDiagCode(zeroDiags, CodeEmptyInput) {
		t.Errorf("expected E4010 when both IncludeStatic and IncludeDynamic are false, got %v", zeroDiags)
	}
}

func TestInlineBlockExprTypedPerFilterConfigAndDurationsAndByteUnits(t *testing.T) {
	rc := &routev3.RouteConfiguration{
		Name: "inline_expr_test",
		VirtualHosts: []*routev3.VirtualHost{
			{
				Name:    "vh",
				Domains: []string{"*"},
				TypedPerFilterConfig: map[string]*anypb.Any{
					"envoy.filters.http.buffer": mustAny(t, &bufferv3.BufferPerRoute{
						Override: &bufferv3.BufferPerRoute_Disabled{Disabled: true},
					}),
				},
				Routes: []*routev3.Route{
					{
						Match: &routev3.RouteMatch{
							PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/"},
							Grpc:          &routev3.RouteMatch_GrpcRouteMatchOptions{},
						},
						Action: &routev3.Route_Route{
							Route: &routev3.RouteAction{
								ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: "c1"},
								Timeout:          &durationpb.Duration{Seconds: 315576000000, Nanos: 0},
								IdleTimeout:      &durationpb.Duration{Seconds: -1, Nanos: -500000000},
							},
						},
					},
				},
			},
		},
	}

	c := &clusterv3.Cluster{
		Name:                          "c1",
		PerConnectionBufferLimitBytes: wrapperspb.UInt32(65536),
		TransportSocket: &corev3.TransportSocket{
			Name:       "envoy.transport_sockets.raw_buffer",
			ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: mustAny(t, &rawbufv3.RawBuffer{})},
		},
		LoadAssignment: &endpointv3.ClusterLoadAssignment{
			ClusterName: "c1",
			Endpoints: []*endpointv3.LocalityLbEndpoints{
				{
					LbEndpoints: []*endpointv3.LbEndpoint{
						{
							HostIdentifier: &endpointv3.LbEndpoint_Endpoint{
								Endpoint: &endpointv3.Endpoint{
									Address: &corev3.Address{
										Address: &corev3.Address_SocketAddress{
											SocketAddress: &corev3.SocketAddress{
												Address:       "10.0.0.1",
												PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 80},
											},
										},
									},
									HealthCheckConfig: &endpointv3.Endpoint_HealthCheckConfig{PortValue: 8081},
								},
							},
						},
					},
				},
			},
		},
	}

	// PreserveByteUnits: true
	res, diags := DecompileProtos(context.Background(), []proto.Message{rc, c}, DefaultDecompileOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertValidELLAndIR(t, res)
	src := string(res.Source)
	for _, want := range []string{
		`"envoy.filters.http.buffer" = typed buffer.BufferPerRoute`,
		`grpc {}`,
		`timeout      = 87660000h`,
		`idle_timeout = -1.5s`,
		`per_connection_buffer_limit = 64KiB`,
		`transport_socket "envoy.transport_sockets.raw_buffer"`,
		`port_value = 8081`, // flattened Endpoint nested raw {}
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}

	// PreserveByteUnits: false -> plain decimal 65536
	optsPlain := DefaultDecompileOptions()
	optsPlain.PreserveByteUnits = false
	resPlain, diagsPlain := DecompileProtos(context.Background(), []proto.Message{c}, optsPlain)
	if diag.HasErrors(diagsPlain) {
		t.Fatalf("unexpected errors: %v", diagsPlain)
	}
	if !strings.Contains(string(resPlain.Source), "per_connection_buffer_limit = 65536") {
		t.Errorf("expected plain decimal 65536 when PreserveByteUnits=false:\n%s", string(resPlain.Source))
	}
}

func TestOpenEnumAndStdoutAccessLogAndNestedTlsRaw(t *testing.T) {
	c := &clusterv3.Cluster{
		Name:     "open_enum_c",
		LbPolicy: clusterv3.Cluster_LbPolicy(99), // unknown open enum value
		TransportSocket: &corev3.TransportSocket{
			Name: "envoy.transport_sockets.tls",
			ConfigType: &corev3.TransportSocket_TypedConfig{
				TypedConfig: mustAny(t, &tlsv3.UpstreamTlsContext{
					Sni: "svc.local",
					CommonTlsContext: &tlsv3.CommonTlsContext{
						TlsParams: &tlsv3.TlsParameters{
							TlsMinimumProtocolVersion: tlsv3.TlsParameters_TLSv1_3,
							EcdhCurves:                []string{"X25519"}, // unmodeled inner field -> nested raw
						},
					},
				}),
			},
		},
	}

	hcm := &hcmv3.HttpConnectionManager{
		StatPrefix: "out_test",
		AccessLog: []*accesslogv3.AccessLog{
			{
				Name:       "envoy.access_loggers.stdout",
				ConfigType: &accesslogv3.AccessLog_TypedConfig{TypedConfig: mustAny(t, &streamlogv3.StdoutAccessLog{})},
			},
			{
				Name:       "envoy.access_loggers.stderr",
				ConfigType: &accesslogv3.AccessLog_TypedConfig{TypedConfig: mustAny(t, &streamlogv3.StderrAccessLog{})},
			},
		},
	}
	lis := &listenerv3.Listener{
		Name: "log_lis",
		FilterChains: []*listenerv3.FilterChain{
			{
				Filters: []*listenerv3.Filter{
					{
						Name:       "envoy.filters.network.http_connection_manager",
						ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: mustAny(t, hcm)},
					},
				},
			},
		},
	}

	res, diags := DecompileProtos(context.Background(), []proto.Message{lis, c}, DefaultDecompileOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertValidELLAndIR(t, res)

	src := string(res.Source)
	for _, want := range []string{
		`lb_policy = enum(99)`,
		`access_log "stdout" {}`,
		`access_log "stderr" {}`,
		`min_version = TLSv1_3`,
		`ecdh_curves = ["X25519"]`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}
}

func TestNegativeAndFailClosedDiagnostics(t *testing.T) {
	t.Run("E4002 canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res, diags := Decompile(ctx, []byte("node: {id: a}"), DefaultDecompileOptions())
		if res != nil || !hasDiagCode(diags, CodeContextCanceled) {
			t.Errorf("expected nil result + E4002, got res=%v diags=%v", res, diags)
		}
	})

	t.Run("E4003 unsupported wire format", func(t *testing.T) {
		opts := DefaultDecompileOptions()
		opts.Format = "invalid-format"
		res, diags := Decompile(context.Background(), []byte("{}"), opts)
		if res != nil || !hasDiagCode(diags, CodeUnsupportedWireFormat) {
			t.Errorf("expected nil result + E4003, got res=%v diags=%v", res, diags)
		}
	})

	t.Run("E4004 ambiguous auto format", func(t *testing.T) {
		res, diags := Decompile(context.Background(), []byte(`{"foo": "bar"}`), DefaultDecompileOptions())
		if res != nil || !hasDiagCode(diags, CodeAmbiguousAutoFormat) {
			t.Errorf("expected nil result + E4004, got res=%v diags=%v", res, diags)
		}
	})

	t.Run("E4007 nil envelope and nil message", func(t *testing.T) {
		res, diags := DecompileEnvelopes(context.Background(), []*schema.XDSMessage{nil, {Message: nil}}, DefaultDecompileOptions())
		if res != nil || !hasDiagCode(diags, CodeNilEnvelope) {
			t.Errorf("expected nil result + E4007, got res=%v diags=%v", res, diags)
		}
	})

	t.Run("E4008 corrupt registered Any bytes", func(t *testing.T) {
		lis := &listenerv3.Listener{
			Name: "bad_any",
			ListenerFilters: []*listenerv3.ListenerFilter{
				{
					Name: "envoy.filters.listener.tls_inspector",
					ConfigType: &listenerv3.ListenerFilter_TypedConfig{
						TypedConfig: &anypb.Any{
							TypeUrl: "type.googleapis.com/envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector",
							Value:   []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
						},
					},
				},
			},
		}
		res, diags := DecompileProtos(context.Background(), []proto.Message{lis}, DefaultDecompileOptions())
		if res != nil || !hasDiagCode(diags, CodeCorruptRegisteredAny) {
			t.Errorf("expected nil result + E4008, got res=%v diags=%v", res, diags)
		}
	})

	t.Run("E4009 corrupt unknown wire bytes", func(t *testing.T) {
		c := &clusterv3.Cluster{Name: "bad_uf"}
		c.ProtoReflect().SetUnknown([]byte{0xff, 0xff})
		res, diags := DecompileProtos(context.Background(), []proto.Message{c}, DefaultDecompileOptions())
		if res != nil || !hasDiagCode(diags, CodeCorruptUnknownWireBytes) {
			t.Errorf("expected nil result + E4009, got res=%v diags=%v", res, diags)
		}
	})

	t.Run("E4010 empty input", func(t *testing.T) {
		res, diags := Decompile(context.Background(), []byte("   \n\t "), DefaultDecompileOptions())
		if res != nil || !hasDiagCode(diags, CodeEmptyInput) {
			t.Errorf("expected nil result + E4010, got res=%v diags=%v", res, diags)
		}
	})

	t.Run("E4099 fail-closed unconsumed overlay", func(t *testing.T) {
		env := &schema.XDSMessage{
			Message: &clusterv3.Cluster{Name: "orphan_overlay_c"},
			UnregisteredAnys: []schema.UnregisteredAnyOverlay{
				{
					ProtoPath: "nonexistent_path.typed_config",
					TypeURL:   "type.googleapis.com/acme.orphan.v1.Lost",
					RawJSON:   json.RawMessage(`{"k":"v"}`),
				},
			},
		}
		res, diags := DecompileEnvelopes(context.Background(), []*schema.XDSMessage{env}, DefaultDecompileOptions())
		if res != nil || !hasDiagCode(diags, CodeUnconsumedOverlay) {
			t.Errorf("expected nil result + E4099, got res=%v diags=%v", res, diags)
		}
	})
}

func TestComprehensiveTier1AndTier2Features(t *testing.T) {
	// Weighted clusters, RedirectAction, TcpHealthCheck, GrpcHealthCheck, Http2Options,
	// EdsClusterConfig, SDS refs, non-Tier-1 top-level ScopedRouteConfiguration (I4004),
	// legacy FileAccessLog fallback, inner unknown-field TLS fallback, and ConfigDump W4008 + inline W4005.
	rc := &routev3.RouteConfiguration{
		Name: "full_rc",
		VirtualHosts: []*routev3.VirtualHost{
			{
				Name:    "vh1",
				Domains: []string{"app.example.com"},
				Routes: []*routev3.Route{
					{
						Name:  "weighted_route",
						Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/w/"}},
						Action: &routev3.Route_Route{
							Route: &routev3.RouteAction{
								ClusterSpecifier: &routev3.RouteAction_WeightedClusters{
									WeightedClusters: &routev3.WeightedCluster{
										Clusters: []*routev3.WeightedCluster_ClusterWeight{
											{
												Name:   "canary",
												Weight: wrapperspb.UInt32(10),
												RequestHeadersToAdd: []*corev3.HeaderValueOption{
													{Header: &corev3.HeaderValue{Key: "x-canary", Value: "1"}},
												},
											},
											{Name: "stable", Weight: wrapperspb.UInt32(90)},
										},
									},
								},
							},
						},
					},
					{
						Name:  "redir_route",
						Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_PathSeparatedPrefix{PathSeparatedPrefix: "/old"}},
						Action: &routev3.Route_Redirect{
							Redirect: &routev3.RedirectAction{
								HostRedirect:         "new.example.com",
								PathRewriteSpecifier: &routev3.RedirectAction_PathRedirect{PathRedirect: "/new"},
								SchemeRewriteSpecifier: &routev3.RedirectAction_HttpsRedirect{HttpsRedirect: true},
								PortRedirect:         443,
								ResponseCode:         routev3.RedirectAction_TEMPORARY_REDIRECT,
								StripQuery:           true,
							},
						},
					},
				},
			},
		},
	}

	// Cluster with TCP + gRPC health checks, HTTP/2 byte-size options, EDS config, SDS TLS, and legacy FileAccessLog.
	c := &clusterv3.Cluster{
		Name:                 "full_cluster",
		ClusterDiscoveryType: &clusterv3.Cluster_Type{Type: clusterv3.Cluster_EDS},
		EdsClusterConfig: &clusterv3.Cluster_EdsClusterConfig{
			ServiceName: "svc_eds",
			EdsConfig:   &corev3.ConfigSource{ConfigSourceSpecifier: &corev3.ConfigSource_Ads{Ads: &corev3.AggregatedConfigSource{}}},
		},
		Http2ProtocolOptions: &corev3.Http2ProtocolOptions{
			MaxConcurrentStreams:        wrapperspb.UInt32(100),
			InitialStreamWindowSize:     wrapperspb.UInt32(65536),
			InitialConnectionWindowSize: wrapperspb.UInt32(1048576),
		},
		HealthChecks: []*corev3.HealthCheck{
			{
				Timeout:  durationpb.New(0),
				Interval: durationpb.New(0),
				HealthChecker: &corev3.HealthCheck_TcpHealthCheck_{
					TcpHealthCheck: &corev3.HealthCheck_TcpHealthCheck{
						Send:    &corev3.HealthCheck_Payload{Payload: &corev3.HealthCheck_Payload_Text{Text: "50494e47"}},
						Receive: []*corev3.HealthCheck_Payload{{Payload: &corev3.HealthCheck_Payload_Binary{Binary: []byte("PONG")}}},
					},
				},
			},
			{
				Timeout:  durationpb.New(0),
				Interval: durationpb.New(0),
				HealthChecker: &corev3.HealthCheck_GrpcHealthCheck_{
					GrpcHealthCheck: &corev3.HealthCheck_GrpcHealthCheck{
						ServiceName: "pkg.Health",
						Authority:   "health.local",
					},
				},
			},
		},
		TransportSocket: &corev3.TransportSocket{
			Name: "envoy.transport_sockets.tls",
			ConfigType: &corev3.TransportSocket_TypedConfig{
				TypedConfig: mustAny(t, &tlsv3.UpstreamTlsContext{
					Sni: "sds.internal",
					CommonTlsContext: &tlsv3.CommonTlsContext{
						TlsCertificateSdsSecretConfigs: []*tlsv3.SdsSecretConfig{
							{Name: "client_cert"},
						},
						ValidationContextType: &tlsv3.CommonTlsContext_ValidationContextSdsSecretConfig{
							ValidationContextSdsSecretConfig: &tlsv3.SdsSecretConfig{Name: "root_ca"},
						},
					},
				}),
			},
		},
	}

	// Inner CommonTlsContext with unknown wire bytes -> falls back cleanly to Tier-2 transport_socket.
	ctcWithUnknown := &tlsv3.CommonTlsContext{}
	ctcWithUnknown.ProtoReflect().SetUnknown(protowire.AppendVarint(protowire.AppendTag(nil, 200, protowire.VarintType), 1))
	lis := &listenerv3.Listener{
		Name: "fallback_lis",
		FilterChains: []*listenerv3.FilterChain{
			{
				TransportSocket: &corev3.TransportSocket{
					Name: "envoy.transport_sockets.tls",
					ConfigType: &corev3.TransportSocket_TypedConfig{
						TypedConfig: mustAny(t, &tlsv3.DownstreamTlsContext{CommonTlsContext: ctcWithUnknown}),
					},
				},
				Filters: []*listenerv3.Filter{
					{
						Name: "envoy.filters.network.http_connection_manager",
						ConfigType: &listenerv3.Filter_TypedConfig{
							TypedConfig: mustAny(t, &hcmv3.HttpConnectionManager{
								StatPrefix: "fb_hcm",
								AccessLog: []*accesslogv3.AccessLog{
									{
										Name: "envoy.access_loggers.file",
										ConfigType: &accesslogv3.AccessLog_TypedConfig{
											TypedConfig: mustAny(t, &filelogv3.FileAccessLog{
												Path:            "/var/log/envoy.log",
												AccessLogFormat: &filelogv3.FileAccessLog_Format{Format: "%REQ(:METHOD)%\n"},
											}),
										},
									},
								},
								UpgradeConfigs: []*hcmv3.HttpConnectionManager_UpgradeConfig{
									{UpgradeType: "websocket", Enabled: wrapperspb.Bool(true)},
								},
							}),
						},
					},
				},
			},
		},
	}

	// Non-Tier-1 top-level resource -> I4004.
	scoped := &routev3.ScopedRouteConfiguration{
		Name:                   "scoped_1",
		RouteConfigurationName: "full_rc",
	}

	res, diags := DecompileProtos(context.Background(), []proto.Message{rc, c, lis, scoped}, DefaultDecompileOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertValidELLAndIR(t, res)

	if !hasDiagCode(diags, CodeNonTier1TypedResource) {
		t.Errorf("expected I4004 for ScopedRouteConfiguration, got %v", diags)
	}
	if !hasDiagCode(diags, CodeUnknownWireFields) {
		t.Errorf("expected W4006 for inner CommonTlsContext unknown field, got %v", diags)
	}

	src := string(res.Source)
	for _, want := range []string{
		`weighted_clusters {`,
		`cluster "canary"`,
		`redirect {`,
		`https_redirect = true`,
		`initial_stream_window_size     = 64KiB`,
		`initial_connection_window_size = 1MiB`,
		`tcp {`,
		`grpc {`,
		`certificate_sds = sds("client_cert")`,
		`validation_sds  = sds("root_ca")`,
		`transport_socket "envoy.transport_sockets.tls"`,
		`typed file.FileAccessLog`,
		`typed route.ScopedRouteConfiguration`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}

	// ConfigDump with unmapped section (W4008) and inline TLS redacted secret (W4005).
	cd := &adminv3.ConfigDump{
		Configs: []*anypb.Any{
			mustAny(t, &adminv3.BootstrapConfigDump{
				Bootstrap: &bootstrapv3.Bootstrap{
					StaticResources: &bootstrapv3.Bootstrap_StaticResources{
						Clusters: []*clusterv3.Cluster{
							{
								Name: "inline_redacted_c",
								TransportSocket: &corev3.TransportSocket{
									Name: "envoy.transport_sockets.tls",
									ConfigType: &corev3.TransportSocket_TypedConfig{
										TypedConfig: mustAny(t, &tlsv3.UpstreamTlsContext{
											CommonTlsContext: &tlsv3.CommonTlsContext{
												TlsCertificates: []*tlsv3.TlsCertificate{
													{
														PrivateKey: &corev3.DataSource{
															Specifier: &corev3.DataSource_InlineString{InlineString: "[redacted]"},
														},
													},
												},
											},
										}),
									},
								},
							},
						},
					},
				},
			}),
			mustAny(t, &corev3.Node{Id: "unmapped_section"}),
		},
	}
	resCD, diagsCD := DecompileProtos(context.Background(), []proto.Message{cd}, DefaultDecompileOptions())
	if diag.HasErrors(diagsCD) {
		t.Fatalf("unexpected errors: %v", diagsCD)
	}
	assertValidELLAndIR(t, resCD)
	if !hasDiagCode(diagsCD, CodeUnmappedConfigDump) {
		t.Errorf("expected W4008 for unmapped admin section, got %v", diagsCD)
	}
	if !hasDiagCode(diagsCD, CodeRedactedSecret) {
		t.Errorf("expected W4005 for inline redacted TLS private_key, got %v", diagsCD)
	}
}

func TestLeverBTier1SugarAndFallbacks(t *testing.T) {
	// 1. Bootstrap with only bootstrap_extensions + promoted static listener.
	wdWithUnknown := &corev3.WatchedDirectory{Path: "/etc/certs-extra"}
	wdWithUnknown.ProtoReflect().SetUnknown(protowire.AppendVarint(protowire.AppendTag(nil, 99, protowire.VarintType), 1))

	boot := &bootstrapv3.Bootstrap{
		BootstrapExtensions: []*corev3.TypedExtensionConfig{
			{
				Name:        "envoy.bootstrap.internal_listener",
				TypedConfig: mustAny(t, &emptypb.Empty{}),
			},
			{
				Name: "acme.bootstrap.opaque",
				TypedConfig: &anypb.Any{
					TypeUrl: "type.googleapis.com/acme.bootstrap.v1.Opaque",
					Value:   []byte{0x08, 0x01},
				},
			},
		},
		StaticResources: &bootstrapv3.Bootstrap_StaticResources{
			Listeners: []*listenerv3.Listener{
				{
					Name:                             "internal_edge",
					StatPrefix:                       "edge_stat",
					ListenerFiltersTimeout:           &durationpb.Duration{Seconds: 5},
					ContinueOnListenerFiltersTimeout: true,
					ListenerSpecifier: &listenerv3.Listener_InternalListener{
						InternalListener: &listenerv3.Listener_InternalListenerConfig{},
					},
					AccessLog: []*accesslogv3.AccessLog{
						{
							Name:       "envoy.access_loggers.stdout",
							ConfigType: &accesslogv3.AccessLog_TypedConfig{TypedConfig: mustAny(t, &streamlogv3.StdoutAccessLog{})},
						},
					},
					FilterChains: []*listenerv3.FilterChain{
						{
							TransportSocket: &corev3.TransportSocket{
								Name: "envoy.transport_sockets.tls",
								ConfigType: &corev3.TransportSocket_TypedConfig{
									TypedConfig: mustAny(t, &tlsv3.DownstreamTlsContext{
										CommonTlsContext: &tlsv3.CommonTlsContext{
											TlsCertificates: []*tlsv3.TlsCertificate{
												{
													CertificateChain: &corev3.DataSource{Specifier: &corev3.DataSource_Filename{Filename: "/etc/certs/tls.crt"}},
													PrivateKey:       &corev3.DataSource{Specifier: &corev3.DataSource_Filename{Filename: "/etc/certs/tls.key"}},
													WatchedDirectory: &corev3.WatchedDirectory{Path: "/etc/certs"},
												},
												{
													CertificateChain: &corev3.DataSource{Specifier: &corev3.DataSource_Filename{Filename: "/etc/certs-extra/tls.crt"}},
													WatchedDirectory: wdWithUnknown,
												},
											},
											ValidationContextType: &tlsv3.CommonTlsContext_CombinedValidationContext{
												CombinedValidationContext: &tlsv3.CommonTlsContext_CombinedCertificateValidationContext{
													DefaultValidationContext: &tlsv3.CertificateValidationContext{
														TrustedCa:        &corev3.DataSource{Specifier: &corev3.DataSource_Filename{Filename: "/etc/ca/ca.pem"}},
														WatchedDirectory: &corev3.WatchedDirectory{Path: "/etc/ca"},
													},
													ValidationContextSdsSecretConfig: &tlsv3.SdsSecretConfig{Name: "ca_sds"},
												},
											},
										},
									}),
								},
							},
							Filters: []*listenerv3.Filter{
								{
									Name: "envoy.filters.network.http_connection_manager",
									ConfigType: &listenerv3.Filter_TypedConfig{
										TypedConfig: mustAny(t, &hcmv3.HttpConnectionManager{
											StatPrefix: "hcm_connect",
											Http2ProtocolOptions: &corev3.Http2ProtocolOptions{
												MaxConcurrentStreams: wrapperspb.UInt32(256),
												AllowConnect:         true,
											},
											Tracing: &hcmv3.HttpConnectionManager_Tracing{
												RandomSampling: &typev3.Percent{Value: 100},
												Provider: &tracev3.Tracing_Http{
													Name: "envoy.tracers.zipkin",
													ConfigType: &tracev3.Tracing_Http_TypedConfig{
														TypedConfig: mustAny(t, &tracev3.ZipkinConfig{
															CollectorCluster:  "zipkin",
															CollectorEndpoint: "/api/v2/spans",
														}),
													},
												},
											},
											RouteSpecifier: &hcmv3.HttpConnectionManager_RouteConfig{
												RouteConfig: &routev3.RouteConfiguration{
													Name: "connect_routes",
													VirtualHosts: []*routev3.VirtualHost{
														{
															Name:    "connect_vh",
															Domains: []string{"*"},
															Routes: []*routev3.Route{
																{
																	Name: "connect_r",
																	Match: &routev3.RouteMatch{
																		PathSpecifier: &routev3.RouteMatch_ConnectMatcher_{
																			ConnectMatcher: &routev3.RouteMatch_ConnectMatcher{},
																		},
																	},
																	Action: &routev3.Route_Route{
																		Route: &routev3.RouteAction{
																			ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: "tunnel_cluster"},
																			UpgradeConfigs: []*routev3.RouteAction_UpgradeConfig{
																				{
																					UpgradeType: "CONNECT",
																					Enabled:     wrapperspb.Bool(true),
																					ConnectConfig: &routev3.RouteAction_UpgradeConfig_ConnectConfig{
																						AllowPost: true,
																					},
																				},
																			},
																		},
																	},
																},
															},
														},
													},
												},
											},
										}),
									},
								},
								{
									Name: "envoy.filters.network.tcp_proxy",
									ConfigType: &listenerv3.Filter_TypedConfig{
										TypedConfig: mustAny(t, &tcpv3.TcpProxy{
											StatPrefix:       "tcp_tunnel",
											ClusterSpecifier: &tcpv3.TcpProxy_Cluster{Cluster: "tunnel_cluster"},
											TunnelingConfig: &tcpv3.TcpProxy_TunnelingConfig{
												Hostname:                 "%REQUESTED_SERVER_NAME%:443",
												UsePost:                  true,
												PostPath:                 "/tunnel",
												PropagateResponseHeaders: true,
												HeadersToAdd: []*corev3.HeaderValueOption{
													{Header: &corev3.HeaderValue{Key: "x-tunnel", Value: "1"}},
												},
											},
										}),
									},
								},
							},
						},
					},
				},
			},
			Clusters: []*clusterv3.Cluster{
				{
					Name: "single_http_proto",
					Http2ProtocolOptions: &corev3.Http2ProtocolOptions{
						AllowConnect: true,
					},
					TypedExtensionProtocolOptions: map[string]*anypb.Any{
						"envoy.extensions.upstreams.http.v3.HttpProtocolOptions": mustAny(t, &httpupv3.HttpProtocolOptions{}),
					},
				},
				{
					Name: "multi_proto_opts",
					TypedExtensionProtocolOptions: map[string]*anypb.Any{
						"z.custom.proto": mustAny(t, &emptypb.Empty{}),
						"envoy.extensions.upstreams.http.v3.HttpProtocolOptions": mustAny(t, &httpupv3.HttpProtocolOptions{}),
					},
				},
			},
		},
	}

	res, diags := DecompileProtos(context.Background(), []proto.Message{boot}, DefaultDecompileOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	assertValidELLAndIR(t, res)

	src := string(res.Source)
	for _, want := range []string{
		`bootstrap_extension "envoy.bootstrap.internal_listener"`,
		`bootstrap_extension "acme.bootstrap.opaque"`,
		`any_raw "type.googleapis.com/acme.bootstrap.v1.Opaque"`,
		`stat_prefix              = "edge_stat"`,
		`listener_filters_timeout = 5s`,
		`continue_on_listener_filters_timeout = true`,
		`internal_listener {}`,
		`access_log "stdout" {}`,
		`watched_directory = "/etc/certs"`,
		"watched_directory {\n",
		`combined_validation_context {`,
		`default_validation_context {`,
		`watched_directory = "/etc/ca"`,
		`validation_context_sds_secret_config = sds("ca_sds")`,
		`http2_protocol_options {`,
		`allow_connect = true`,
		`tracing {`,
		`random_sampling = 100.0`,
		`provider "envoy.tracers.zipkin"`,
		`connect_matcher {}`,
		`upgrade_config "CONNECT"`,
		`connect_config {`,
		`allow_post = true`,
		`tunneling_config {`,
		`hostname                   = "%REQUESTED_SERVER_NAME%:443"`,
		`use_post                   = true`,
		`post_path                  = "/tunnel"`,
		`propagate_response_headers = true`,
		`headers_to_add {`,
		`upstream_protocol_options {}`,
		`http     = "envoy.extensions.upstreams.http.v3"`,
		`protocol_option http.HttpProtocolOptions`,
		`protocol_option "z.custom.proto"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}

	// Verify canonical listener ordering: stat_prefix < listener_filters_timeout < continue_on_listener_filters_timeout < internal_listener < access_log < filter_chain.
	order := []string{
		`stat_prefix              = "edge_stat"`,
		`listener_filters_timeout = 5s`,
		`continue_on_listener_filters_timeout = true`,
		`internal_listener {}`,
		`access_log "stdout" {}`,
		`filter_chain {`,
	}
	prev := -1
	for _, tok := range order {
		idx := strings.Index(src, tok)
		if idx < 0 {
			t.Fatalf("missing ordering token %q", tok)
		}
		if idx <= prev {
			t.Errorf("ordering violation: %q (at %d) should appear after previous token (at %d)", tok, idx, prev)
		}
		prev = idx
	}

	// Verify multi_proto_opts sorted lexicographically by key.
	idxHTTP := strings.Index(src, `protocol_option http.HttpProtocolOptions`)
	idxZ := strings.Index(src, `protocol_option "z.custom.proto"`)
	if idxHTTP < 0 || idxZ < 0 || idxHTTP >= idxZ {
		t.Errorf("protocol_option keys not sorted lexicographically: http=%d z=%d", idxHTTP, idxZ)
	}
}

