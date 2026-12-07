package conformance_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	routerv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type conformanceFixture struct {
	name             string
	tier             string
	filePath         string                        // Non-empty for file-backed wire fixtures
	format           schema.WireFormat             // Input decode format
	compileFormat    schema.WireFormat             // Paired round-trip compile output format
	buildEnvelopes   func(t testing.TB, reg *schema.SchemaRegistry) []*schema.XDSMessage
	buildRaw         func(t testing.TB) []byte     // Optional programmatic serialized wire bytes
	descriptorSets   []*descriptorpb.FileDescriptorSet
	validateProto    bool
	skipEncode       bool
	envoyValidatable bool
}

func pairedCompileFormat(in schema.WireFormat) schema.WireFormat {
	switch in {
	case schema.FormatBootstrapYAML, schema.FormatBootstrapJSON:
		return schema.FormatBootstrapYAML
	case schema.FormatResourceYAML, schema.FormatResourceJSON:
		return schema.FormatResourceYAML
	case schema.FormatXDSSnapshotYAML, schema.FormatXDSSnapshotJSON:
		return schema.FormatXDSSnapshotYAML
	case schema.FormatConfigDump:
		return schema.FormatResourceYAML
	default:
		return schema.FormatBootstrapYAML
	}
}

func pairedAltWireFormat(in schema.WireFormat) (schema.WireFormat, bool) {
	switch in {
	case schema.FormatBootstrapYAML:
		return schema.FormatBootstrapJSON, true
	case schema.FormatBootstrapJSON:
		return schema.FormatBootstrapYAML, true
	case schema.FormatResourceYAML:
		return schema.FormatResourceJSON, true
	case schema.FormatResourceJSON:
		return schema.FormatResourceYAML, true
	case schema.FormatXDSSnapshotYAML:
		return schema.FormatXDSSnapshotJSON, true
	case schema.FormatXDSSnapshotJSON:
		return schema.FormatXDSSnapshotYAML, true
	default:
		return "", false
	}
}

func mustNewRegistry(t testing.TB, fds ...*descriptorpb.FileDescriptorSet) *schema.SchemaRegistry {
	t.Helper()
	reg, err := schema.NewRegistry(schema.RegistryOptions{
		AdditionalFiles: fds,
	})
	if err != nil {
		t.Fatalf("schema.NewRegistry: %v", err)
	}
	return reg
}

func mustPackAny(t testing.TB, msg proto.Message) *anypb.Any {
	t.Helper()
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal Any payload %T: %v", msg, err)
	}
	return &anypb.Any{
		TypeUrl: "type.googleapis.com/" + string(msg.ProtoReflect().Descriptor().FullName()),
		Value:   b,
	}
}

// buildAuditDescriptorSet defines acme.filters.http.audit.v1.AuditConfig
// (matching gateway.ell's unregistered AuditConfig example) so --descriptor-set
// tests can verify dynamic Tier-3 -> Tier-2 promotion in an isolated registry.
func buildAuditDescriptorSet() *descriptorpb.FileDescriptorSet {
	commonFile := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("acme/filters/http/audit/v1/common.proto"),
		Package: proto.String("acme.filters.http.audit.v1"),
		Syntax:  proto.String("proto3"),
		EnumType: []*descriptorpb.EnumDescriptorProto{
			{
				Name: proto.String("AuditMode"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: proto.String("AUDIT_MODE_UNSPECIFIED"), Number: proto.Int32(0)},
					{Name: proto.String("STRICT"), Number: proto.Int32(1)},
					{Name: proto.String("PERMISSIVE"), Number: proto.Int32(2)},
				},
			},
		},
	}

	auditFile := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("acme/filters/http/audit/v1/audit.proto"),
		Package: proto.String("acme.filters.http.audit.v1"),
		Syntax:  proto.String("proto3"),
		Dependency: []string{
			"acme/filters/http/audit/v1/common.proto",
			"google/protobuf/duration.proto",
		},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("AuditConfig"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("mode"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(),
						TypeName: proto.String(".acme.filters.http.audit.v1.AuditMode"),
					},
					{
						Name:   proto.String("sample_rate"),
						Number: proto.Int32(2),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_UINT32.Enum(),
					},
					{
						Name:     proto.String("flush_interval"),
						Number:   proto.Int32(3),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".google.protobuf.Duration"),
					},
					{
						Name:     proto.String("tags"),
						Number:   proto.Int32(4),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".acme.filters.http.audit.v1.AuditConfig.TagsEntry"),
					},
				},
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name:    proto.String("TagsEntry"),
						Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
						Field: []*descriptorpb.FieldDescriptorProto{
							{
								Name:   proto.String("key"),
								Number: proto.Int32(1),
								Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
							{
								Name:   proto.String("value"),
								Number: proto.Int32(2),
								Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
						},
					},
				},
			},
		},
	}

	return &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			auditFile,
			commonFile,
			protodesc.ToFileDescriptorProto(durationpb.File_google_protobuf_duration_proto),
		},
	}
}

// buildAllWrappersDescriptorSet defines acme.test.v1.AllWrappers holding all 9
// protobuf well-known wrapper types plus extreme Duration fields.
func buildAllWrappersDescriptorSet() *descriptorpb.FileDescriptorSet {
	msgFile := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("acme/test/v1/all_wrappers.proto"),
		Package: proto.String("acme.test.v1"),
		Syntax:  proto.String("proto3"),
		Dependency: []string{
			"google/protobuf/wrappers.proto",
			"google/protobuf/duration.proto",
		},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("AllWrappers"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("w_bool"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.BoolValue")},
					{Name: proto.String("w_int32"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.Int32Value")},
					{Name: proto.String("w_int64"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.Int64Value")},
					{Name: proto.String("w_uint32"), Number: proto.Int32(4), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.UInt32Value")},
					{Name: proto.String("w_uint64"), Number: proto.Int32(5), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.UInt64Value")},
					{Name: proto.String("w_float"), Number: proto.Int32(6), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.FloatValue")},
					{Name: proto.String("w_double"), Number: proto.Int32(7), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.DoubleValue")},
					{Name: proto.String("w_string"), Number: proto.Int32(8), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.StringValue")},
					{Name: proto.String("w_bytes"), Number: proto.Int32(9), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.BytesValue")},
					{Name: proto.String("d_zero"), Number: proto.Int32(10), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.Duration")},
					{Name: proto.String("d_neg"), Number: proto.Int32(11), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.Duration")},
					{Name: proto.String("d_max"), Number: proto.Int32(12), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.Duration")},
					{Name: proto.String("d_min"), Number: proto.Int32(13), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.Duration")},
					{Name: proto.String("d_nano"), Number: proto.Int32(14), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".google.protobuf.Duration")},
				},
			},
		},
	}

	return &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			msgFile,
			protodesc.ToFileDescriptorProto(wrapperspb.File_google_protobuf_wrappers_proto),
			protodesc.ToFileDescriptorProto(durationpb.File_google_protobuf_duration_proto),
		},
	}
}

func buildAllNineWrappersEnvelopes(t testing.TB, reg *schema.SchemaRegistry) []*schema.XDSMessage {
	t.Helper()
	mt, ok := reg.FindMessageByURL("type.googleapis.com/acme.test.v1.AllWrappers")
	if !ok {
		t.Fatal("acme.test.v1.AllWrappers not found in registry")
	}
	dm := dynamicpb.NewMessage(mt.Descriptor())
	setWrapper := func(fieldName string, w proto.Message) {
		fd := mt.Descriptor().Fields().ByName(protoreflect.Name(fieldName))
		if fd == nil {
			t.Fatalf("missing field %s", fieldName)
		}
		// Copy concrete wrapper into dynamic message submessage to match dynamicpb descriptor identity.
		raw, err := proto.Marshal(w)
		if err != nil {
			t.Fatalf("marshal %s: %v", fieldName, err)
		}
		sub := dm.Mutable(fd).Message()
		if err := proto.Unmarshal(raw, sub.Interface()); err != nil {
			t.Fatalf("unmarshal %s: %v", fieldName, err)
		}
	}

	// All 9 wrapper types explicitly populated with zero / false / empty values.
	setWrapper("w_bool", wrapperspb.Bool(false))
	setWrapper("w_int32", wrapperspb.Int32(0))
	setWrapper("w_int64", wrapperspb.Int64(0))
	setWrapper("w_uint32", wrapperspb.UInt32(0))
	setWrapper("w_uint64", wrapperspb.UInt64(0))
	setWrapper("w_float", wrapperspb.Float(0))
	setWrapper("w_double", wrapperspb.Double(0))
	setWrapper("w_string", wrapperspb.String(""))
	setWrapper("w_bytes", wrapperspb.Bytes([]byte{}))

	// Extreme Durations: 0s, negative fractional, max valid (+315576000000s), min valid (-315576000000s), 1ns.
	setWrapper("d_zero", &durationpb.Duration{Seconds: 0, Nanos: 0})
	setWrapper("d_neg", &durationpb.Duration{Seconds: -1, Nanos: -500000000})
	setWrapper("d_max", &durationpb.Duration{Seconds: 315576000000, Nanos: 999999999})
	setWrapper("d_min", &durationpb.Duration{Seconds: -315576000000, Nanos: -999999999})
	setWrapper("d_nano", &durationpb.Duration{Seconds: 0, Nanos: 1})

	anyPayload := mustPackAny(t, dm)
	bs := &bootstrapv3.Bootstrap{
		StaticResources: &bootstrapv3.Bootstrap_StaticResources{
			Listeners: []*listenerv3.Listener{
				{
					Name: "all_wrappers_listener",
					Address: &corev3.Address{
						Address: &corev3.Address_SocketAddress{
							SocketAddress: &corev3.SocketAddress{
								Address:       "0.0.0.0",
								PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 8080},
							},
						},
					},
					FilterChains: []*listenerv3.FilterChain{
						{
							Filters: []*listenerv3.Filter{
								{
									Name: "envoy.filters.network.http_connection_manager",
									ConfigType: &listenerv3.Filter_TypedConfig{
										TypedConfig: mustPackAny(t, &hcmv3.HttpConnectionManager{
											StatPrefix: "all_wrappers_http",
											RouteSpecifier: &hcmv3.HttpConnectionManager_RouteConfig{
												RouteConfig: &routev3.RouteConfiguration{
													Name: "rc",
													VirtualHosts: []*routev3.VirtualHost{
														{
															Name:    "vh",
															Domains: []string{"*"},
															Routes: []*routev3.Route{
																{
																	Match: &routev3.RouteMatch{
																		PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/"},
																	},
																	Action: &routev3.Route_DirectResponse{
																		DirectResponse: &routev3.DirectResponseAction{Status: 200},
																	},
																},
															},
														},
													},
												},
											},
											HttpFilters: []*hcmv3.HttpFilter{
												{
													Name: "acme.test.all_wrappers",
													ConfigType: &hcmv3.HttpFilter_TypedConfig{
														TypedConfig: anyPayload,
													},
												},
												{
													Name: "envoy.filters.http.router",
													ConfigType: &hcmv3.HttpFilter_TypedConfig{
														TypedConfig: mustPackAny(t, &routerv3.Router{}),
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
			},
		},
	}
	return []*schema.XDSMessage{{Message: bs}}
}

func buildAnyRawBinaryEnvelopes(t testing.TB, _ *schema.SchemaRegistry) []*schema.XDSMessage {
	t.Helper()
	// Build opaque protobuf wire bytes for an unregistered extension.
	var opaqueBytes []byte
	opaqueBytes = protowire.AppendTag(opaqueBytes, 1, protowire.BytesType)
	opaqueBytes = protowire.AppendString(opaqueBytes, "opaque-policy-v1")
	opaqueBytes = protowire.AppendTag(opaqueBytes, 2, protowire.VarintType)
	opaqueBytes = protowire.AppendVarint(opaqueBytes, 4242)

	hcm := &hcmv3.HttpConnectionManager{
		StatPrefix: "any_raw_http",
		RouteSpecifier: &hcmv3.HttpConnectionManager_RouteConfig{
			RouteConfig: &routev3.RouteConfiguration{
				Name: "any_raw_rc",
				VirtualHosts: []*routev3.VirtualHost{
					{
						Name:    "vh",
						Domains: []string{"*"},
						Routes: []*routev3.Route{
							{
								Match: &routev3.RouteMatch{
									PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/"},
								},
								Action: &routev3.Route_DirectResponse{
									DirectResponse: &routev3.DirectResponseAction{Status: 200},
								},
							},
						},
					},
				},
			},
		},
		HttpFilters: []*hcmv3.HttpFilter{
			{
				Name: "acme.filters.http.binary_opaque",
				ConfigType: &hcmv3.HttpFilter_TypedConfig{
					TypedConfig: &anypb.Any{
						TypeUrl: "type.googleapis.com/acme.binary.v1.OpaqueFilterConfig",
						Value:   opaqueBytes,
					},
				},
			},
			{
				Name: "envoy.filters.http.router",
				ConfigType: &hcmv3.HttpFilter_TypedConfig{
					TypedConfig: mustPackAny(t, &routerv3.Router{}),
				},
			},
		},
	}

	bs := &bootstrapv3.Bootstrap{
		Node: &corev3.Node{Id: "any-raw-node", Cluster: "any-raw-cluster"},
		StaticResources: &bootstrapv3.Bootstrap_StaticResources{
			Listeners: []*listenerv3.Listener{
				{
					Name: "any_raw_listener",
					Address: &corev3.Address{
						Address: &corev3.Address_SocketAddress{
							SocketAddress: &corev3.SocketAddress{
								Address:       "0.0.0.0",
								PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 8080},
							},
						},
					},
					FilterChains: []*listenerv3.FilterChain{
						{
							Filters: []*listenerv3.Filter{
								{
									Name: "envoy.filters.network.http_connection_manager",
									ConfigType: &listenerv3.Filter_TypedConfig{
										TypedConfig: mustPackAny(t, hcm),
									},
								},
							},
						},
					},
				},
			},
		},
	}
	return []*schema.XDSMessage{{Message: bs}}
}

func buildUnknownFieldsEnvelopes(t testing.TB, _ *schema.SchemaRegistry) []*schema.XDSMessage {
	t.Helper()
	// Construct unknown wire fields covering varint (0), fixed64 (1), bytes (2),
	// fixed32 (5), and repeated occurrences of the same field number (903).
	var clusterUnknown []byte
	clusterUnknown = protowire.AppendTag(clusterUnknown, 901, protowire.VarintType)
	clusterUnknown = protowire.AppendVarint(clusterUnknown, 123456789)
	clusterUnknown = protowire.AppendTag(clusterUnknown, 902, protowire.Fixed64Type)
	clusterUnknown = protowire.AppendFixed64(clusterUnknown, 0x0102030405060708)
	clusterUnknown = protowire.AppendTag(clusterUnknown, 903, protowire.BytesType)
	clusterUnknown = protowire.AppendString(clusterUnknown, "first-repeated-entry")
	clusterUnknown = protowire.AppendTag(clusterUnknown, 903, protowire.BytesType)
	clusterUnknown = protowire.AppendString(clusterUnknown, "second-repeated-entry")
	clusterUnknown = protowire.AppendTag(clusterUnknown, 904, protowire.Fixed32Type)
	clusterUnknown = protowire.AppendFixed32(clusterUnknown, 0xdeadbeef)

	var bootstrapUnknown []byte
	bootstrapUnknown = protowire.AppendTag(bootstrapUnknown, 950, protowire.BytesType)
	bootstrapUnknown = protowire.AppendString(bootstrapUnknown, "root-unknown-payload")

	cl := &clusterv3.Cluster{
		Name:                 "unknown_fields_cluster",
		ClusterDiscoveryType: &clusterv3.Cluster_Type{Type: clusterv3.Cluster_STATIC},
		ConnectTimeout:       durationpb.New(2_000_000_000),
		LoadAssignment: &endpointv3.ClusterLoadAssignment{
			ClusterName: "unknown_fields_cluster",
			Endpoints: []*endpointv3.LocalityLbEndpoints{
				{
					LbEndpoints: []*endpointv3.LbEndpoint{
						{
							HostIdentifier: &endpointv3.LbEndpoint_Endpoint{
								Endpoint: &endpointv3.Endpoint{
									Address: &corev3.Address{
										Address: &corev3.Address_SocketAddress{
											SocketAddress: &corev3.SocketAddress{
												Address:       "10.0.0.50",
												PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 8080},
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
	cl.ProtoReflect().SetUnknown(clusterUnknown)

	bs := &bootstrapv3.Bootstrap{
		Node: &corev3.Node{Id: "unk-node", Cluster: "unk-cluster"},
		StaticResources: &bootstrapv3.Bootstrap_StaticResources{
			Clusters: []*clusterv3.Cluster{cl},
		},
	}
	bs.ProtoReflect().SetUnknown(bootstrapUnknown)

	return []*schema.XDSMessage{{Message: bs}}
}

// buildLargeRoutesBootstrap constructs a realistic multi-hundred-route Bootstrap
// with numVHosts virtual hosts, routesPerVHost routes each, and numClusters backends.
func buildLargeRoutesBootstrap(t testing.TB, numVHosts, routesPerVHost, numClusters int) []*schema.XDSMessage {
	t.Helper()
	clusters := make([]*clusterv3.Cluster, 0, numClusters)
	for i := 0; i < numClusters; i++ {
		cName := fmt.Sprintf("svc_cluster_%03d", i)
		clusters = append(clusters, &clusterv3.Cluster{
			Name:                 cName,
			ClusterDiscoveryType: &clusterv3.Cluster_Type{Type: clusterv3.Cluster_STATIC},
			ConnectTimeout:       durationpb.New(2_000_000_000),
			LbPolicy:             clusterv3.Cluster_ROUND_ROBIN,
			LoadAssignment: &endpointv3.ClusterLoadAssignment{
				ClusterName: cName,
				Endpoints: []*endpointv3.LocalityLbEndpoints{
					{
						Locality: &corev3.Locality{Region: "us-west-2", Zone: fmt.Sprintf("us-west-2%c", 'a'+(i%3))},
						LbEndpoints: []*endpointv3.LbEndpoint{
							{
								HostIdentifier: &endpointv3.LbEndpoint_Endpoint{
									Endpoint: &endpointv3.Endpoint{
										Address: &corev3.Address{
											Address: &corev3.Address_SocketAddress{
												SocketAddress: &corev3.SocketAddress{
													Address:       fmt.Sprintf("10.100.%d.%d", i/250, (i%250)+1),
													PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 8080},
												},
											},
										},
									},
								},
								LoadBalancingWeight: wrapperspb.UInt32(10),
							},
						},
					},
				},
			},
		})
	}

	vhosts := make([]*routev3.VirtualHost, 0, numVHosts)
	for v := 0; v < numVHosts; v++ {
		routes := make([]*routev3.Route, 0, routesPerVHost)
		for r := 0; r < routesPerVHost; r++ {
			target := fmt.Sprintf("svc_cluster_%03d", (v*routesPerVHost+r)%numClusters)
			routes = append(routes, &routev3.Route{
				Name: fmt.Sprintf("r_%02d_%03d", v, r),
				Match: &routev3.RouteMatch{
					PathSpecifier: &routev3.RouteMatch_Prefix{
						Prefix: fmt.Sprintf("/v%d/api/resource/%03d/", v, r),
					},
				},
				Action: &routev3.Route_Route{
					Route: &routev3.RouteAction{
						ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: target},
						Timeout:          durationpb.New(5_000_000_000),
					},
				},
			})
		}
		vhosts = append(vhosts, &routev3.VirtualHost{
			Name:    fmt.Sprintf("vhost_%02d", v),
			Domains: []string{fmt.Sprintf("svc-%02d.example.com", v)},
			Routes:  routes,
		})
	}

	hcm := &hcmv3.HttpConnectionManager{
		StatPrefix: "scale_http",
		RouteSpecifier: &hcmv3.HttpConnectionManager_RouteConfig{
			RouteConfig: &routev3.RouteConfiguration{
				Name:         "scale_routes",
				VirtualHosts: vhosts,
			},
		},
		HttpFilters: []*hcmv3.HttpFilter{
			{
				Name: "envoy.filters.http.router",
				ConfigType: &hcmv3.HttpFilter_TypedConfig{
					TypedConfig: mustPackAny(t, &routerv3.Router{}),
				},
			},
		},
	}

	bs := &bootstrapv3.Bootstrap{
		Node: &corev3.Node{Id: "scale-edge-01", Cluster: "scale-edge"},
		StaticResources: &bootstrapv3.Bootstrap_StaticResources{
			Listeners: []*listenerv3.Listener{
				{
					Name: "scale_ingress",
					Address: &corev3.Address{
						Address: &corev3.Address_SocketAddress{
							SocketAddress: &corev3.SocketAddress{
								Address:       "0.0.0.0",
								PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 8080},
							},
						},
					},
					FilterChains: []*listenerv3.FilterChain{
						{
							Filters: []*listenerv3.Filter{
								{
									Name: "envoy.filters.network.http_connection_manager",
									ConfigType: &listenerv3.Filter_TypedConfig{
										TypedConfig: mustPackAny(t, hcm),
									},
								},
							},
						},
					},
				},
			},
			Clusters: clusters,
		},
	}
	return []*schema.XDSMessage{{Message: bs}}
}

// buildLargeConfigDumpJSON builds a large synthetic Envoy Admin /config_dump
// JSON with numClusters dynamic clusters, endpoints, routes, static dedup, and a redacted secret.
func buildLargeConfigDumpJSON(t testing.TB, numClusters, numRoutes int) []byte {
	t.Helper()
	type obj = map[string]any

	dynClusters := make([]any, 0, numClusters)
	dynEndpoints := make([]any, 0, numClusters)
	for i := 0; i < numClusters; i++ {
		cName := fmt.Sprintf("dyn_svc_%04d", i)
		dynClusters = append(dynClusters, obj{
			"version_info": "v100",
			"cluster": obj{
				"@type":           "type.googleapis.com/envoy.config.cluster.v3.Cluster",
				"name":            cName,
				"type":            "EDS",
				"connect_timeout": "2s",
				"eds_cluster_config": obj{
					"eds_config": obj{
						"resource_api_version": "V3",
						"ads":                  obj{},
					},
				},
			},
		})
		dynEndpoints = append(dynEndpoints, obj{
			"version_info": "v100",
			"endpoint_config": obj{
				"@type":        "type.googleapis.com/envoy.config.endpoint.v3.ClusterLoadAssignment",
				"cluster_name": cName,
				"endpoints": []any{
					obj{
						"lb_endpoints": []any{
							obj{
								"endpoint": obj{
									"address": obj{
										"socket_address": obj{
											"address":    fmt.Sprintf("10.200.%d.%d", i/250, (i%250)+1),
											"port_value": 8080,
										},
									},
								},
							},
						},
					},
				},
			},
		})
	}

	routes := make([]any, 0, numRoutes)
	for r := 0; r < numRoutes; r++ {
		routes = append(routes, obj{
			"name": fmt.Sprintf("route_%04d", r),
			"match": obj{
				"prefix": fmt.Sprintf("/service/%04d/", r),
			},
			"route": obj{
				"cluster": fmt.Sprintf("dyn_svc_%04d", r%numClusters),
				"timeout": "5s",
			},
		})
	}

	dump := obj{
		"configs": []any{
			obj{
				"@type": "type.googleapis.com/envoy.admin.v3.BootstrapConfigDump",
				"bootstrap": obj{
					"node": obj{"id": "large-cd-node", "cluster": "large-cd"},
					"admin": obj{
						"address": obj{
							"socket_address": obj{"address": "127.0.0.1", "port_value": 9901},
						},
					},
					"static_resources": obj{
						"clusters": []any{
							obj{
								"name":            "xds_static",
								"type":            "STATIC",
								"connect_timeout": "2s",
								"load_assignment": obj{
									"cluster_name": "xds_static",
									"endpoints": []any{
										obj{
											"lb_endpoints": []any{
												obj{
													"endpoint": obj{
														"address": obj{
															"socket_address": obj{"address": "10.0.0.1", "port_value": 18000},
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
			obj{
				"@type": "type.googleapis.com/envoy.admin.v3.ListenersConfigDump",
				"dynamic_listeners": []any{
					obj{
						"name": "large_ingress",
						"active_state": obj{
							"version_info": "v100",
							"listener": obj{
								"@type": "type.googleapis.com/envoy.config.listener.v3.Listener",
								"name":  "large_ingress",
								"address": obj{
									"socket_address": obj{"address": "0.0.0.0", "port_value": 8080},
								},
								"filter_chains": []any{
									obj{
										"filters": []any{
											obj{
												"name": "envoy.filters.network.http_connection_manager",
												"typed_config": obj{
													"@type":       "type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager",
													"stat_prefix": "large_http",
													"rds": obj{
														"route_config_name": "large_rc",
														"config_source": obj{
															"resource_api_version": "V3",
															"ads":                  obj{},
														},
													},
													"http_filters": []any{
														obj{
															"name": "envoy.filters.http.router",
															"typed_config": obj{
																"@type": "type.googleapis.com/envoy.extensions.filters.http.router.v3.Router",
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
			obj{
				"@type": "type.googleapis.com/envoy.admin.v3.RoutesConfigDump",
				"dynamic_route_configs": []any{
					obj{
						"version_info": "v100",
						"route_config": obj{
							"@type": "type.googleapis.com/envoy.config.route.v3.RouteConfiguration",
							"name":  "large_rc",
							"virtual_hosts": []any{
								obj{
									"name":    "large_vh",
									"domains": []any{"*"},
									"routes":  routes,
								},
							},
						},
					},
				},
			},
			obj{
				"@type": "type.googleapis.com/envoy.admin.v3.ClustersConfigDump",
				"static_clusters": []any{
					obj{
						"cluster": obj{
							"@type":           "type.googleapis.com/envoy.config.cluster.v3.Cluster",
							"name":            "xds_static",
							"type":            "STATIC",
							"connect_timeout": "2s",
						},
					},
				},
				"dynamic_active_clusters": dynClusters,
			},
			obj{
				"@type":                    "type.googleapis.com/envoy.admin.v3.EndpointsConfigDump",
				"dynamic_endpoint_configs": dynEndpoints,
			},
			obj{
				"@type": "type.googleapis.com/envoy.admin.v3.SecretsConfigDump",
				"dynamic_active_secrets": []any{
					obj{
						"name":         "mesh_secret",
						"version_info": "v100",
						"secret": obj{
							"@type": "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.Secret",
							"name":  "mesh_secret",
							"generic_secret": obj{
								"secret": obj{"inline_string": "[redacted]"},
							},
						},
					},
				},
			},
		},
	}

	raw, err := json.Marshal(dump)
	if err != nil {
		t.Fatalf("marshal large config_dump: %v", err)
	}
	return raw
}

func allConformanceFixtures() []conformanceFixture {
	tierA := filepath.Join("corpus", "tier_a_edge_cases")
	tierB := filepath.Join("corpus", "tier_b_envoy_examples")
	tierC := filepath.Join("corpus", "tier_c_control_plane")

	return []conformanceFixture{
		// --- Tier A: Edge Cases ---
		{
			name:             "tier_a/gateway_yaml",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "gateway.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: false, // contains unregistered acme.filters.http.audit.v1.AuditConfig
		},
		{
			name:             "tier_a/gateway_with_descriptor_set",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "gateway.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			descriptorSets:   []*descriptorpb.FileDescriptorSet{buildAuditDescriptorSet()},
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_a/wrappers_zero_false",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "wrappers_zero_false.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    false, // max_request_headers_kb: 0 / num_retries: 0 test wrapper-zero fidelity
			envoyValidatable: false,
		},
		{
			name:             "tier_a/all_9_wrappers_and_extreme_durations",
			tier:             "tier_a",
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			descriptorSets:   []*descriptorpb.FileDescriptorSet{buildAllWrappersDescriptorSet()},
			buildEnvelopes:   buildAllNineWrappersEnvelopes,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_a/empty_submessages",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "empty_submessages.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_a/non_canonical_names",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "non_canonical_names.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: false, // custom transport socket names
		},
		{
			name:             "tier_a/typed_struct_v3_v1",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "typed_struct_v3_v1.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_a/unregistered_any_json",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "unregistered_any_json.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_a/any_raw_binary_envelope",
			tier:             "tier_a",
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			buildEnvelopes:   buildAnyRawBinaryEnvelopes,
			validateProto:    true,
			skipEncode:       true, // Avoids E3012 on unregistered any_raw JSON/YAML serialization
			envoyValidatable: false,
		},
		{
			name:             "tier_a/unknown_fields_wire",
			tier:             "tier_a",
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			buildEnvelopes:   buildUnknownFieldsEnvelopes,
			validateProto:    true,
			skipEncode:       true, // protojson drops wire unknown fields; test envelope-level fidelity
			envoyValidatable: false,
		},
		{
			name:             "tier_a/raw_nested_and_merge",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "raw_nested_and_merge.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: false, // references /etc/envoy/certs paths
		},
		{
			name:             "tier_a/header_mutations_fallback",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "header_mutations_fallback.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_a/retry_on_non_canonical",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "retry_on_non_canonical.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_a/addresses_udp_pipe_internal",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "addresses_udp_pipe_internal.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_a/open_enum_unknown",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "open_enum_unknown.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    false, // PGV rejects unknown enum number 99
			envoyValidatable: false,
		},
		{
			name:             "tier_a/durations_and_bytesizes",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "durations_and_bytesizes.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_a/datasources_and_unnamed",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "datasources_and_unnamed.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_a/formats_bootstrap_json",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "formats_bootstrap.json"),
			format:           schema.FormatBootstrapJSON,
			compileFormat:    schema.FormatBootstrapJSON,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_a/formats_resource_multi_yaml",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "formats_resource_multi.yaml"),
			format:           schema.FormatResourceYAML,
			compileFormat:    schema.FormatResourceYAML,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_a/formats_resource_array_json",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "formats_resource_array.json"),
			format:           schema.FormatResourceJSON,
			compileFormat:    schema.FormatResourceJSON,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_a/formats_snapshot_yaml",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "formats_snapshot.yaml"),
			format:           schema.FormatXDSSnapshotYAML,
			compileFormat:    schema.FormatXDSSnapshotYAML,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_a/formats_snapshot_json",
			tier:             "tier_a",
			filePath:         filepath.Join(tierA, "formats_snapshot.json"),
			format:           schema.FormatXDSSnapshotJSON,
			compileFormat:    schema.FormatXDSSnapshotJSON,
			validateProto:    true,
			envoyValidatable: false,
		},

		// --- Tier B: Envoy Real-World Examples ---
		{
			name:             "tier_b/front_proxy",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "front_proxy.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_b/mtls_downstream_upstream",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "mtls_downstream_upstream.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: false, // references cert filenames
		},
		{
			name:             "tier_b/weighted_clusters_traffic_split",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "weighted_clusters_traffic_split.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_b/http_filters_all_tier1",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "http_filters_all_tier1.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_b/tcp_proxy",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "tcp_proxy.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_b/dynamic_ads_bootstrap",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "dynamic_ads_bootstrap.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_b/multi_listener_sni_chains",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "multi_listener_sni_chains.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: false, // references cert filenames
		},
		{
			name:             "tier_b/http2_outlier_circuit_breakers",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "http2_outlier_circuit_breakers.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_b/bootstrap_json_gateway",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "bootstrap_json_gateway.json"),
			format:           schema.FormatBootstrapJSON,
			compileFormat:    schema.FormatBootstrapJSON,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_b/tier2_filters_brotli_buffer_ratelimit",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "tier2_filters_brotli_buffer_ratelimit.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_b/standalone_multi_resource_yaml",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "standalone_multi_resource.yaml"),
			format:           schema.FormatResourceYAML,
			compileFormat:    schema.FormatResourceYAML,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_b/standalone_multi_resource_json",
			tier:             "tier_b",
			filePath:         filepath.Join(tierB, "standalone_multi_resource.json"),
			format:           schema.FormatResourceJSON,
			compileFormat:    schema.FormatResourceJSON,
			validateProto:    true,
			envoyValidatable: false,
		},

		// --- Tier C: Control Plane & Admin /config_dump ---
		{
			name:             "tier_c/istio_sidecar_snapshot",
			tier:             "tier_c",
			filePath:         filepath.Join(tierC, "istio_sidecar_snapshot.json"),
			format:           schema.FormatXDSSnapshotJSON,
			compileFormat:    schema.FormatXDSSnapshotJSON,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_c/envoy_gateway_snapshot",
			tier:             "tier_c",
			filePath:         filepath.Join(tierC, "envoy_gateway_snapshot.yaml"),
			format:           schema.FormatXDSSnapshotYAML,
			compileFormat:    schema.FormatXDSSnapshotYAML,
			validateProto:    true,
			envoyValidatable: false,
		},
		{
			name:             "tier_c/config_dump_mixed_static_dynamic",
			tier:             "tier_c",
			filePath:         filepath.Join(tierC, "config_dump_mixed_static_dynamic.json"),
			format:           schema.FormatConfigDump,
			compileFormat:    schema.FormatResourceYAML,
			validateProto:    true,
			skipEncode:       true,
			envoyValidatable: false,
		},
		{
			name:             "tier_c/config_dump_static_only",
			tier:             "tier_c",
			filePath:         filepath.Join(tierC, "config_dump_static_only.json"),
			format:           schema.FormatConfigDump,
			compileFormat:    schema.FormatResourceYAML,
			validateProto:    true,
			skipEncode:       true,
			envoyValidatable: false,
		},
		{
			name:             "tier_c/egress_bootstrap",
			tier:             "tier_c",
			filePath:         filepath.Join(tierC, "egress_bootstrap.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: false, // references filesystem SDS & dynamic module paths
		},
		{
			name:             "tier_c/ingress_bootstrap",
			tier:             "tier_c",
			filePath:         filepath.Join(tierC, "ingress_bootstrap.yaml"),
			format:           schema.FormatBootstrapYAML,
			compileFormat:    schema.FormatBootstrapYAML,
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:             "tier_c/ingress_xds_snapshot",
			tier:             "tier_c",
			filePath:         filepath.Join(tierC, "ingress_xds_snapshot.yaml"),
			format:           schema.FormatXDSSnapshotYAML,
			compileFormat:    schema.FormatXDSSnapshotYAML,
			validateProto:    true,
			envoyValidatable: false, // xDS snapshot (not standalone bootstrap)
		},
		{
			name:          "tier_c/scale_300_routes_bootstrap",
			tier:          "tier_c",
			format:        schema.FormatBootstrapYAML,
			compileFormat: schema.FormatBootstrapYAML,
			buildEnvelopes: func(t testing.TB, _ *schema.SchemaRegistry) []*schema.XDSMessage {
				return buildLargeRoutesBootstrap(t, 10, 30, 20)
			},
			validateProto:    true,
			envoyValidatable: true,
		},
		{
			name:          "tier_c/scale_config_dump_100_clusters_200_routes",
			tier:          "tier_c",
			format:        schema.FormatConfigDump,
			compileFormat: schema.FormatResourceYAML,
			buildRaw: func(t testing.TB) []byte {
				return buildLargeConfigDumpJSON(t, 100, 200)
			},
			validateProto:    true,
			skipEncode:       true,
			envoyValidatable: false,
		},
	}
}

func (f conformanceFixture) loadInput(t testing.TB, reg *schema.SchemaRegistry) ([]*schema.XDSMessage, []byte, schema.WireFormat) {
	t.Helper()
	if f.buildEnvelopes != nil {
		return f.buildEnvelopes(t, reg), nil, f.format
	}
	var raw []byte
	if f.buildRaw != nil {
		raw = f.buildRaw(t)
	} else {
		var err error
		raw, err = os.ReadFile(f.filePath)
		if err != nil {
			t.Fatalf("read fixture %s: %v", f.filePath, err)
		}
	}
	envs, detected, decDiags := schema.DecodeWire(raw, f.format, reg, schema.DefaultDecodeOptions())
	if len(decDiags) > 0 {
		for _, d := range decDiags {
			if d.Severity == 1 { // SeverityError
				t.Fatalf("DecodeWire(%s, %s) failed: %v", f.name, f.format, decDiags)
			}
		}
	}
	return envs, raw, detected
}
