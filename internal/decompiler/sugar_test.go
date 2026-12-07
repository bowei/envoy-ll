package decompiler

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	accesslogv3 "github.com/envoyproxy/go-control-plane/envoy/config/accesslog/v3"
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	metricsv3 "github.com/envoyproxy/go-control-plane/envoy/config/metrics/v3"
	tracev3 "github.com/envoyproxy/go-control-plane/envoy/config/trace/v3"
	bufferv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/buffer/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	rawbufv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/raw_buffer/v3"
	httpupv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/upstreams/http/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestDottedPathFoldingInTypedObjectAndAny(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	doc := &ir.IRDocument{
		APIVersion: "v3",
		Resources: []*ir.ResourceNode{
			{
				Kind: ir.KindListener,
				Name: "dotted_demo",
				Spec: &ir.ListenerSpec{
					Passthrough: ir.Passthrough{
						ExtraFields: []ir.FieldEntry{
							{
								Name: "filter_chain_matcher",
								Value: &ir.ObjectValue{
									Entries: []ir.FieldEntry{
										{
											Name: "matcher_tree",
											Value: &ir.ObjectValue{
												Entries: []ir.FieldEntry{
													{
														Name: "exact_match_map",
														Value: &ir.ObjectValue{
															Entries: []ir.FieldEntry{
																{
																	Name: "map",
																	Value: &ir.ObjectValue{
																		Entries: []ir.FieldEntry{
																			{
																				Name: "cleartext",
																				Value: &ir.ObjectValue{
																					Entries: []ir.FieldEntry{
																						{
																							Name: "action",
																							Value: &ir.ObjectValue{
																								Entries: []ir.FieldEntry{
																									{Name: "name", Value: &ir.StringValue{Val: "ok"}},
																									{Name: "kind", Value: &ir.StringValue{Val: "allow"}},
																								},
																							},
																						},
																					},
																				},
																			},
																			{
																				Name: "tls",
																				Value: &ir.ObjectValue{
																					Entries: []ir.FieldEntry{
																						{Name: "action", Value: &ir.StringValue{Val: "pass"}},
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
										},
									},
								},
							},
						},
						RawFields: []ir.FieldEntry{
							{
								Name: "raw_outer",
								Value: &ir.ObjectValue{
									Entries: []ir.FieldEntry{
										{Name: "raw_inner", Value: &ir.UintValue{Val: 7}},
									},
								},
							},
						},
					},
					FilterChains: []*ir.FilterChainSpec{
						{
							Filters: []*ir.NetworkFilterSpec{
								{
									Kind: ir.NetworkFilterHCM,
									HCM: &ir.HttpConnectionManagerSpec{
										StatPrefix: "dotted",
										HttpFilters: []*ir.HttpFilterSpec{
											{
												FilterName: "envoy.filters.http.set_filter_state",
												Typed: &ir.TypedMessage{
													TypeURL: "envoy.extensions.filters.http.set_filter_state.v3.Config",
													Fields: []ir.FieldEntry{
														{
															Name: "metadata_options",
															Value: &ir.ObjectValue{
																Entries: []ir.FieldEntry{
																	{
																		Name: "receiving_namespaces",
																		Value: &ir.ObjectValue{
																			Entries: []ir.FieldEntry{
																				{
																					Name: "untyped",
																					Value: &ir.ListValue{
																						Elements: []ir.Value{&ir.StringValue{Val: "ns1"}},
																					},
																				},
																			},
																		},
																	},
																},
															},
														},
														{
															Name: "on_request_headers",
															Value: &ir.ListValue{
																Elements: []ir.Value{
																	&ir.ObjectValue{
																		Entries: []ir.FieldEntry{
																			{Name: "factory_key", Value: &ir.StringValue{Val: "envoy.string"}},
																			{
																				Name: "format_string",
																				Value: &ir.ObjectValue{
																					Entries: []ir.FieldEntry{
																						{
																							Name: "text_format_source",
																							Value: &ir.ObjectValue{
																								Entries: []ir.FieldEntry{
																									{Name: "inline_string", Value: &ir.StringValue{Val: "%REQ(:authority)%"}},
																								},
																							},
																						},
																					},
																				},
																			},
																			{
																				Name: "envoy.filters.http.cors",
																				Value: &ir.ObjectValue{
																					Entries: []ir.FieldEntry{
																						{
																							Name: "inner_a",
																							Value: &ir.ObjectValue{
																								Entries: []ir.FieldEntry{
																									{Name: "inner_b", Value: &ir.BoolValue{Val: true}},
																								},
																							},
																						},
																					},
																				},
																			},
																			{
																				Name: "stops_at_quoted_child",
																				Value: &ir.ObjectValue{
																					Entries: []ir.FieldEntry{
																						{Name: "x-gateway", Value: &ir.StringValue{Val: "ell"}},
																					},
																				},
																			},
																		},
																	},
																},
															},
														},
														{
															Name: "empty_chain",
															Value: &ir.ObjectValue{
																Entries: []ir.FieldEntry{
																	{Name: "leaf", Value: &ir.ObjectValue{}},
																},
															},
														},
													},
												},
											},
											{
												FilterName: "acme.custom.any",
												Raw: &ir.RawExtension{
													TypeURL:  "type.googleapis.com/acme.custom.v1.Cfg",
													Encoding: ir.EncodingJSON,
													JSONFields: []ir.FieldEntry{
														{
															Name: "nested",
															Value: &ir.ObjectValue{
																Entries: []ir.FieldEntry{
																	{Name: "leaf_key", Value: &ir.StringValue{Val: "val"}},
																},
															},
														},
														{
															Name: "quoted.dotted.key",
															Value: &ir.ObjectValue{
																Entries: []ir.FieldEntry{
																	{Name: "child", Value: &ir.IntValue{Val: 42}},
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
					},
				},
			},
		},
	}

	cst := emitDocumentCST(doc, reg, true, true, true)
	src := syntax.Format(cst)
	out := string(src)

	file, pDiags := syntax.Parse("dotted.ell", src)
	if diag.HasErrors(pDiags) {
		t.Fatalf("syntax.Parse failed: %v\n%s", pDiags, out)
	}
	if reformat := syntax.Format(file); !bytes.Equal(src, reformat) {
		t.Fatalf("not formatter-idempotent:\n--- PASS 1 ---\n%s\n--- PASS 2 ---\n%s", out, string(reformat))
	}

	// Verify expected dotted paths and preservation of quoted keys.
	for _, want := range []string{
		`filter_chain_matcher {`,
		`matcher_tree.exact_match_map.map = {`,
		`cleartext.action = {`,
		`tls.action       = "pass"`,
		`raw { raw_outer.raw_inner = 7 }`,
		`metadata_options.receiving_namespaces.untyped = ["ns1"]`,
		`format_string.text_format_source.inline_string = "%REQ(:authority)%"`,
		`"envoy.filters.http.cors" = { inner_a.inner_b = true }`,
		`stops_at_quoted_child     = { "x-gateway" = "ell" }`,
		`empty_chain.leaf = {}`,
		`nested.leaf_key     = "val"`,
		`"quoted.dotted.key" = { child = 42 }`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing expected output %q in:\n%s", want, out)
		}
	}

	// Verify quoted keys with dots were NEVER folded into dotted identifiers.
	for _, forbidden := range []string{
		`envoy.filters.http.cors.inner_a`,
		`"envoy.filters.http.cors".inner_a`,
		`stops_at_quoted_child.x-gateway`,
		`quoted.dotted.key.child`,
	} {
		if strings.Contains(out, forbidden) {
			t.Errorf("found forbidden folded quoted key %q in:\n%s", forbidden, out)
		}
	}

	// Verify DottedKeySegments on parsed CST nodes.
	var foundDotted [][]string
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Attribute:
			if segs, ok := syntax.DottedKeySegments(x.Key); ok {
				foundDotted = append(foundDotted, segs)
			}
		case *syntax.ObjectEntry:
			if segs, ok := syntax.DottedKeySegments(x.Key); ok {
				foundDotted = append(foundDotted, segs)
			}
		}
		return true
	})

	wantPaths := [][]string{
		{"metadata_options", "receiving_namespaces", "untyped"},
		{"format_string", "text_format_source", "inline_string"},
		{"inner_a", "inner_b"},
		{"empty_chain", "leaf"},
		{"nested", "leaf_key"},
		{"matcher_tree", "exact_match_map", "map"},
		{"cleartext", "action"},
		{"tls", "action"},
		{"raw_outer", "raw_inner"},
	}
	if !reflect.DeepEqual(foundDotted, wantPaths) {
		t.Errorf("parsed dotted key paths:\n got: %v\nwant: %v\n--- SOURCE ---\n%s", foundDotted, wantPaths, out)
	}
}

func TestFoldedExtensionHeadersAndUnfoldedFallbacks(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Unknown wire bytes helper to force outer wrapper Passthrough.UnknownFields.
	unkBytes := protowire.AppendVarint(protowire.AppendTag(nil, 250, protowire.VarintType), 1)

	unfoldedBootExt := &corev3.TypedExtensionConfig{
		Name:        "acme.boot.with_unknown",
		TypedConfig: mustAny(t, &emptypb.Empty{}),
	}
	unfoldedBootExt.ProtoReflect().SetUnknown(unkBytes)

	unfoldedTransportSocket := &corev3.TransportSocket{
		Name:       "envoy.transport_sockets.raw_buffer",
		ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: mustAny(t, &rawbufv3.RawBuffer{})},
	}
	unfoldedTransportSocket.ProtoReflect().SetUnknown(unkBytes)

	unfoldedNetFilter := &listenerv3.Filter{
		Name: "acme.net.with_unknown",
		ConfigType: &listenerv3.Filter_TypedConfig{
			TypedConfig: &anypb.Any{
				TypeUrl: "type.googleapis.com/acme.net.v1.Opaque",
				Value:   []byte{0x08, 0x02},
			},
		},
	}
	unfoldedNetFilter.ProtoReflect().SetUnknown(unkBytes)

	unfoldedHttpFilterWithUnknown := &hcmv3.HttpFilter{
		Name: "acme.http.with_unknown",
		ConfigType: &hcmv3.HttpFilter_TypedConfig{
			TypedConfig: mustAny(t, &bufferv3.Buffer{MaxRequestBytes: wrapperspb.UInt32(1024)}),
		},
	}
	unfoldedHttpFilterWithUnknown.ProtoReflect().SetUnknown(unkBytes)

	unfoldedProvider := &tracev3.Tracing_Http{
		Name: "envoy.tracers.zipkin",
		ConfigType: &tracev3.Tracing_Http_TypedConfig{
			TypedConfig: mustAny(t, &tracev3.ZipkinConfig{CollectorCluster: "zipkin_unk"}),
		},
	}
	unfoldedProvider.ProtoReflect().SetUnknown(unkBytes)

	boot := &bootstrapv3.Bootstrap{
		StatsSinks: []*metricsv3.StatsSink{
			{
				Name: "envoy.stat_sinks.statsd",
				ConfigType: &metricsv3.StatsSink_TypedConfig{
					TypedConfig: mustAny(t, &metricsv3.StatsdSink{Prefix: "edge"}),
				},
			},
		},
		BootstrapExtensions: []*corev3.TypedExtensionConfig{
			{
				Name:        "envoy.bootstrap.folded",
				TypedConfig: mustAny(t, &emptypb.Empty{}),
			},
			{
				Name: "acme.bootstrap.any_raw",
				TypedConfig: &anypb.Any{
					TypeUrl: "type.googleapis.com/acme.boot.v1.Bin",
					Value:   []byte{0x08, 0x01},
				},
			},
			unfoldedBootExt,
		},
		StaticResources: &bootstrapv3.Bootstrap_StaticResources{
			Listeners: []*listenerv3.Listener{
				{
					Name: "folded_and_unfolded",
					ListenerFilters: []*listenerv3.ListenerFilter{
						{
							// Pure generic listener_filter -> folded
							Name: "acme.listener.folded",
							ConfigType: &listenerv3.ListenerFilter_TypedConfig{
								TypedConfig: mustAny(t, &emptypb.Empty{}),
							},
						},
						{
							// Has filter_disabled sibling -> MUST stay unfolded
							Name: "acme.listener.unfolded",
							ConfigType: &listenerv3.ListenerFilter_TypedConfig{
								TypedConfig: mustAny(t, &emptypb.Empty{}),
							},
							FilterDisabled: &listenerv3.ListenerFilterChainMatchPredicate{
								Rule: &listenerv3.ListenerFilterChainMatchPredicate_AnyMatch{AnyMatch: true},
							},
						},
					},
					FilterChains: []*listenerv3.FilterChain{
						{
							// Pure generic transport_socket -> folded
							TransportSocket: &corev3.TransportSocket{
								Name:       "envoy.transport_sockets.raw_buffer",
								ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: mustAny(t, &rawbufv3.RawBuffer{})},
							},
							Filters: []*listenerv3.Filter{
								{
									// Pure generic network_filter -> folded
									Name: "acme.net.folded",
									ConfigType: &listenerv3.Filter_TypedConfig{
										TypedConfig: mustAny(t, &emptypb.Empty{}),
									},
								},
								unfoldedNetFilter,
								{
									Name: "envoy.filters.network.http_connection_manager",
									ConfigType: &listenerv3.Filter_TypedConfig{
										TypedConfig: mustAny(t, &hcmv3.HttpConnectionManager{
											StatPrefix: "folded_hcm",
											AccessLog: []*accesslogv3.AccessLog{
												{
													// Pure generic access_log -> folded
													Name: "acme.access_log.folded",
													ConfigType: &accesslogv3.AccessLog_TypedConfig{
														TypedConfig: mustAny(t, &emptypb.Empty{}),
													},
												},
												{
													// Generic access_log with sibling filter -> MUST stay unfolded
													Name: "acme.access_log.unfolded",
													ConfigType: &accesslogv3.AccessLog_TypedConfig{
														TypedConfig: mustAny(t, &emptypb.Empty{}),
													},
													Filter: &accesslogv3.AccessLogFilter{
														FilterSpecifier: &accesslogv3.AccessLogFilter_TraceableFilter{
															TraceableFilter: &accesslogv3.TraceableFilter{},
														},
													},
												},
											},
											Tracing: &hcmv3.HttpConnectionManager_Tracing{
												Provider: &tracev3.Tracing_Http{
													Name: "envoy.tracers.zipkin",
													ConfigType: &tracev3.Tracing_Http_TypedConfig{
														TypedConfig: mustAny(t, &tracev3.ZipkinConfig{CollectorCluster: "zipkin"}),
													},
												},
											},
											HttpFilters: []*hcmv3.HttpFilter{
												{
													// Pure generic filter -> folded
													Name: "envoy.filters.http.buffer",
													ConfigType: &hcmv3.HttpFilter_TypedConfig{
														TypedConfig: mustAny(t, &bufferv3.Buffer{MaxRequestBytes: wrapperspb.UInt32(65536)}),
													},
												},
												{
													// is_optional = true -> MUST stay unfolded
													Name:       "acme.http.optional",
													IsOptional: true,
													ConfigType: &hcmv3.HttpFilter_TypedConfig{
														TypedConfig: mustAny(t, &bufferv3.Buffer{MaxRequestBytes: wrapperspb.UInt32(4096)}),
													},
												},
												{
													// disabled = true -> MUST stay unfolded
													Name:     "acme.http.disabled",
													Disabled: true,
													ConfigType: &hcmv3.HttpFilter_TypedConfig{
														TypedConfig: mustAny(t, &bufferv3.Buffer{MaxRequestBytes: wrapperspb.UInt32(2048)}),
													},
												},
												unfoldedHttpFilterWithUnknown,
											},
										}),
									},
								},
							},
						},
						{
							// Outer transport_socket with unknown field -> MUST stay unfolded
							TransportSocket: unfoldedTransportSocket,
							Filters: []*listenerv3.Filter{
								{
									Name: "envoy.filters.network.http_connection_manager",
									ConfigType: &listenerv3.Filter_TypedConfig{
										TypedConfig: mustAny(t, &hcmv3.HttpConnectionManager{
											StatPrefix: "unfolded_provider_hcm",
											Tracing: &hcmv3.HttpConnectionManager_Tracing{
												Provider: unfoldedProvider,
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
					Name: "proto_opt_cluster",
					TypedExtensionProtocolOptions: map[string]*anypb.Any{
						"envoy.extensions.upstreams.http.v3.HttpProtocolOptions": mustAny(t, &httpupv3.HttpProtocolOptions{}),
						"z.custom.proto": mustAny(t, &emptypb.Empty{}),
					},
				},
			},
		},
	}

	opts := DefaultDecompileOptions()
	opts.Registry = reg
	res, diags := DecompileProtos(context.Background(), []proto.Message{boot}, opts)
	if diag.HasErrors(diags) {
		t.Fatalf("DecompileProtos failed: %v", diags)
	}
	assertValidELLAndIR(t, res)
	inspectTypeAliasCST(t, "folded.ell", res.Source, reg)

	src := string(res.Source)

	// Verify folded headers emitted for every pure extension wrapper.
	for _, want := range []string{
		`stats_sink "envoy.stat_sinks.statsd" typed "envoy.config.metrics.v3.StatsdSink" {`,
		`bootstrap_extension "envoy.bootstrap.folded" typed protobuf.Empty {}`,
		`bootstrap_extension "acme.bootstrap.any_raw" any_raw "type.googleapis.com/acme.boot.v1.Bin" {`,
		`listener_filter "acme.listener.folded" typed protobuf.Empty {}`,
		`transport_socket "envoy.transport_sockets.raw_buffer" typed raw_buffer.RawBuffer {}`,
		`network_filter "acme.net.folded" typed protobuf.Empty {}`,
		`access_log "acme.access_log.folded" typed protobuf.Empty {}`,
		`provider "envoy.tracers.zipkin" typed trace.ZipkinConfig {`,
		`filter "envoy.filters.http.buffer" typed buffer.Buffer {`,
		`protocol_option http.HttpProtocolOptions typed http.HttpProtocolOptions {}`,
		`protocol_option "z.custom.proto" typed protobuf.Empty {}`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing folded header %q in:\n%s", want, src)
		}
	}

	// Verify unfolded fallbacks preserved when sibling fields or outer passthrough exist.
	for _, want := range []string{
		"bootstrap_extension \"acme.boot.with_unknown\" {\n",
		"listener_filter \"acme.listener.unfolded\" {\n",
		"transport_socket \"envoy.transport_sockets.raw_buffer\" {\n",
		"network_filter \"acme.net.with_unknown\" {\n",
		"access_log \"acme.access_log.unfolded\" {\n",
		"provider \"envoy.tracers.zipkin\" {\n",
		"filter \"acme.http.optional\" {\n",
		"filter \"acme.http.disabled\" {\n",
		"filter \"acme.http.with_unknown\" {\n",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing unfolded fallback %q in:\n%s", want, src)
		}
	}
}

func TestControlPlaneFixturesSugarAndDeterminism(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	cases := []struct {
		file       string
		wantSubstr []string
	}{
		{
			file: filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "egress_bootstrap.yaml"),
			wantSubstr: []string{
				`bootstrap_extension "envoy.bootstrap.internal_listener" typed internal_listener.InternalListener {}`,
				`filter "envoy.filters.http.set_filter_state" typed set_filter_state.Config {`,
				`text_format_source.inline_string =`,
				`transport_socket "envoy.transport_sockets.internal_upstream" typed internal_upstream.InternalUpstreamTransport {`,
				`filter_chain_matcher {`,
			},
		},
		{
			file: filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "ingress_xds_snapshot.yaml"),
			wantSubstr: []string{
				`network_filter "envoy.filters.network.set_filter_state" typed network_set_filter_state.Config {`,
				`filter "envoy.filters.http.set_filter_state" typed http_set_filter_state.Config {`,
				`provider "envoy.tracers.opentelemetry" typed trace.OpenTelemetryConfig {`,
				`grpc_service.envoy_grpc.cluster_name = "otel_collector_cluster"`,
				`format_string.text_format_source.inline_string =`,
				`text_format_source.inline_string =`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(filepath.Base(tc.file), func(t *testing.T) {
			raw, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatalf("read %s: %v", tc.file, err)
			}
			opts := DefaultDecompileOptions()
			opts.Registry = reg

			res1, diags1 := Decompile(context.Background(), raw, opts)
			if diag.HasErrors(diags1) {
				t.Fatalf("Decompile(%s) failed: %v", tc.file, diags1)
			}
			assertValidELLAndIR(t, res1)

			// Verify determinism.
			res2, diags2 := Decompile(context.Background(), raw, opts)
			if diag.HasErrors(diags2) {
				t.Fatalf("second Decompile(%s) failed: %v", tc.file, diags2)
			}
			if !bytes.Equal(res1.Source, res2.Source) {
				t.Fatalf("%s: decompilation output is not deterministic", tc.file)
			}

			// Verify zero unused aliases and folded label coverage.
			inspectTypeAliasCST(t, filepath.Base(tc.file), res1.Source, reg)

			out := string(res1.Source)
			for _, sub := range tc.wantSubstr {
				if !strings.Contains(out, sub) {
					t.Errorf("%s: missing expected sugar %q", filepath.Base(tc.file), sub)
				}
			}

			// Count folded headers and dotted keys via CST walk.
			file, _ := syntax.Parse(filepath.Base(tc.file), res1.Source)
			foldedCount := 0
			dottedCount := 0
			syntax.Walk(file, func(n syntax.Node) bool {
				switch x := n.(type) {
				case *syntax.Block:
					if !x.FoldedType.IsZero() {
						foldedCount++
					}
				case *syntax.Attribute:
					if _, ok := syntax.DottedKeySegments(x.Key); ok {
						dottedCount++
					}
				case *syntax.ObjectEntry:
					if _, ok := syntax.DottedKeySegments(x.Key); ok {
						dottedCount++
					}
				}
				return true
			})
			if foldedCount == 0 || dottedCount == 0 {
				t.Errorf("%s: expected foldedCount > 0 and dottedCount > 0, got folded=%d dotted=%d", filepath.Base(tc.file), foldedCount, dottedCount)
			}
			t.Logf("%s: foldedHeaders=%d dottedKeys=%d lines=%d", filepath.Base(tc.file), foldedCount, dottedCount, strings.Count(out, "\n"))
		})
	}
}
