package decompiler

import (
	"bytes"
	"context"
	"testing"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	tcpv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/tcp_proxy/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// TestReflectiveFieldAccountingZeroSilentDrops is the Proposal 04 §7.1 #2
// zero-silent-drop proof: for EVERY FieldDescriptor on EVERY Tier-1 Envoy v3
// message (including flattened inner submessages), mutating that single field
// to a non-default value MUST change the decompiled ELL output, produce zero
// decompile/IR/parse errors, and never silently drop the field.
func TestReflectiveFieldAccountingZeroSilentDrops(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	opts := DefaultDecompileOptions()
	opts.Registry = reg

	type target struct {
		name      string
		makeBase  func() proto.Message
		wrapRoot  func(m proto.Message) proto.Message
		skipField map[string]bool // fields whose non-default empty container collapses intentionally (e.g., empty static_resources)
	}

	targets := []target{
		{
			name:     "Bootstrap",
			makeBase: func() proto.Message { return &bootstrapv3.Bootstrap{Node: &corev3.Node{Id: "base"}} },
			wrapRoot: func(m proto.Message) proto.Message { return m },
			// An empty static_resources{} with 0 listeners/clusters/secrets is intentionally equivalent to nil.
			skipField: map[string]bool{"static_resources": true},
		},
		{
			name:     "Node",
			makeBase: func() proto.Message { return &corev3.Node{Id: "base"} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &bootstrapv3.Bootstrap{Node: m.(*corev3.Node)}
			},
		},
		{
			name:     "Admin",
			makeBase: func() proto.Message { return &bootstrapv3.Admin{ProfilePath: "/base"} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &bootstrapv3.Bootstrap{Admin: m.(*bootstrapv3.Admin)}
			},
		},
		{
			name:     "Listener",
			makeBase: func() proto.Message { return &listenerv3.Listener{Name: "base_lis"} },
			wrapRoot: func(m proto.Message) proto.Message { return m },
		},
		{
			name:     "FilterChain",
			makeBase: func() proto.Message { return &listenerv3.FilterChain{Name: "fc_base"} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &listenerv3.Listener{Name: "l", FilterChains: []*listenerv3.FilterChain{m.(*listenerv3.FilterChain)}}
			},
		},
		{
			name:     "FilterChainMatch",
			makeBase: func() proto.Message { return &listenerv3.FilterChainMatch{ServerNames: []string{"base.local"}} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &listenerv3.Listener{
					Name:         "l",
					FilterChains: []*listenerv3.FilterChain{{FilterChainMatch: m.(*listenerv3.FilterChainMatch)}},
				}
			},
		},
		{
			name:     "HttpConnectionManager",
			makeBase: func() proto.Message { return &hcmv3.HttpConnectionManager{StatPrefix: "base"} },
			wrapRoot: func(m proto.Message) proto.Message {
				a, _ := anypb.New(m)
				return &listenerv3.Listener{
					Name: "l",
					FilterChains: []*listenerv3.FilterChain{
						{Filters: []*listenerv3.Filter{{Name: "envoy.filters.network.http_connection_manager", ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: a}}}},
					},
				}
			},
		},
		{
			name:     "TcpProxy",
			makeBase: func() proto.Message { return &tcpv3.TcpProxy{StatPrefix: "base_tcp"} },
			wrapRoot: func(m proto.Message) proto.Message {
				a, _ := anypb.New(m)
				return &listenerv3.Listener{
					Name: "l",
					FilterChains: []*listenerv3.FilterChain{
						{Filters: []*listenerv3.Filter{{Name: "envoy.filters.network.tcp_proxy", ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: a}}}},
					},
				}
			},
		},
		{
			name:     "RouteConfiguration",
			makeBase: func() proto.Message { return &routev3.RouteConfiguration{Name: "base_rc"} },
			wrapRoot: func(m proto.Message) proto.Message { return m },
		},
		{
			name:     "VirtualHost",
			makeBase: func() proto.Message { return &routev3.VirtualHost{Name: "base_vh", Domains: []string{"*"}} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &routev3.RouteConfiguration{Name: "rc", VirtualHosts: []*routev3.VirtualHost{m.(*routev3.VirtualHost)}}
			},
		},
		{
			name: "Route",
			makeBase: func() proto.Message {
				return &routev3.Route{Name: "base_r", Match: &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/"}}}
			},
			wrapRoot: func(m proto.Message) proto.Message {
				return &routev3.RouteConfiguration{
					Name:         "rc",
					VirtualHosts: []*routev3.VirtualHost{{Name: "vh", Domains: []string{"*"}, Routes: []*routev3.Route{m.(*routev3.Route)}}},
				}
			},
		},
		{
			name:     "RouteMatch",
			makeBase: func() proto.Message { return &routev3.RouteMatch{PathSpecifier: &routev3.RouteMatch_Prefix{Prefix: "/base"}} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &routev3.RouteConfiguration{
					Name:         "rc",
					VirtualHosts: []*routev3.VirtualHost{{Name: "vh", Domains: []string{"*"}, Routes: []*routev3.Route{{Match: m.(*routev3.RouteMatch)}}}},
				}
			},
		},
		{
			name:     "RouteAction",
			makeBase: func() proto.Message { return &routev3.RouteAction{ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: "base_c"}} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &routev3.RouteConfiguration{
					Name: "rc",
					VirtualHosts: []*routev3.VirtualHost{{
						Name:    "vh",
						Domains: []string{"*"},
						Routes:  []*routev3.Route{{Action: &routev3.Route_Route{Route: m.(*routev3.RouteAction)}}},
					}},
				}
			},
		},
		{
			name:     "RetryPolicy",
			makeBase: func() proto.Message { return &routev3.RetryPolicy{RetryOn: "5xx"} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &routev3.RouteConfiguration{
					Name:         "rc",
					VirtualHosts: []*routev3.VirtualHost{{Name: "vh", Domains: []string{"*"}, RetryPolicy: m.(*routev3.RetryPolicy)}},
				}
			},
		},
		{
			name:     "Cluster",
			makeBase: func() proto.Message { return &clusterv3.Cluster{Name: "base_c"} },
			wrapRoot: func(m proto.Message) proto.Message { return m },
		},
		{
			name:     "OutlierDetection",
			makeBase: func() proto.Message { return &clusterv3.OutlierDetection{Consecutive_5Xx: wrapperspb.UInt32(5)} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &clusterv3.Cluster{Name: "c", OutlierDetection: m.(*clusterv3.OutlierDetection)}
			},
		},
		{
			name:     "HealthCheck",
			makeBase: func() proto.Message { return &corev3.HealthCheck{Timeout: durationpb.New(0)} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &clusterv3.Cluster{Name: "c", HealthChecks: []*corev3.HealthCheck{m.(*corev3.HealthCheck)}}
			},
		},
		{
			name:     "ClusterLoadAssignment",
			makeBase: func() proto.Message { return &endpointv3.ClusterLoadAssignment{ClusterName: "base_cla"} },
			wrapRoot: func(m proto.Message) proto.Message { return m },
		},
		{
			name:     "LocalityLbEndpoints",
			makeBase: func() proto.Message { return &endpointv3.LocalityLbEndpoints{Priority: 1} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &endpointv3.ClusterLoadAssignment{ClusterName: "c", Endpoints: []*endpointv3.LocalityLbEndpoints{m.(*endpointv3.LocalityLbEndpoints)}}
			},
		},
		{
			name: "LbEndpoint",
			makeBase: func() proto.Message {
				return &endpointv3.LbEndpoint{
					HostIdentifier: &endpointv3.LbEndpoint_Endpoint{
						Endpoint: &endpointv3.Endpoint{
							Address: &corev3.Address{Address: &corev3.Address_SocketAddress{SocketAddress: &corev3.SocketAddress{Address: "127.0.0.1", PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 80}}}},
						},
					},
				}
			},
			wrapRoot: func(m proto.Message) proto.Message {
				return &endpointv3.ClusterLoadAssignment{
					ClusterName: "c",
					Endpoints:   []*endpointv3.LocalityLbEndpoints{{LbEndpoints: []*endpointv3.LbEndpoint{m.(*endpointv3.LbEndpoint)}}},
				}
			},
		},
		{
			name: "Endpoint_Flattened",
			makeBase: func() proto.Message {
				return &endpointv3.Endpoint{
					Address: &corev3.Address{Address: &corev3.Address_SocketAddress{SocketAddress: &corev3.SocketAddress{Address: "127.0.0.1", PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 80}}}},
				}
			},
			wrapRoot: func(m proto.Message) proto.Message {
				return &endpointv3.ClusterLoadAssignment{
					ClusterName: "c",
					Endpoints: []*endpointv3.LocalityLbEndpoints{{
						LbEndpoints: []*endpointv3.LbEndpoint{{HostIdentifier: &endpointv3.LbEndpoint_Endpoint{Endpoint: m.(*endpointv3.Endpoint)}}},
					}},
				}
			},
		},
		{
			name:     "DownstreamTlsContext",
			makeBase: func() proto.Message { return &tlsv3.DownstreamTlsContext{} },
			wrapRoot: func(m proto.Message) proto.Message {
				a, _ := anypb.New(m)
				return &listenerv3.Listener{
					Name: "l",
					FilterChains: []*listenerv3.FilterChain{{
						TransportSocket: &corev3.TransportSocket{Name: "envoy.transport_sockets.tls", ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: a}},
					}},
				}
			},
		},
		{
			name:     "UpstreamTlsContext",
			makeBase: func() proto.Message { return &tlsv3.UpstreamTlsContext{Sni: "base.sni"} },
			wrapRoot: func(m proto.Message) proto.Message {
				a, _ := anypb.New(m)
				return &clusterv3.Cluster{
					Name:            "c",
					TransportSocket: &corev3.TransportSocket{Name: "envoy.transport_sockets.tls", ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: a}},
				}
			},
		},
		{
			name:     "CommonTlsContext_Flattened",
			makeBase: func() proto.Message { return &tlsv3.CommonTlsContext{AlpnProtocols: []string{"h2"}} },
			wrapRoot: func(m proto.Message) proto.Message {
				a, _ := anypb.New(&tlsv3.UpstreamTlsContext{Sni: "base.sni", CommonTlsContext: m.(*tlsv3.CommonTlsContext)})
				return &clusterv3.Cluster{
					Name:            "c",
					TransportSocket: &corev3.TransportSocket{Name: "envoy.transport_sockets.tls", ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: a}},
				}
			},
		},
		{
			name:     "TlsParameters_Flattened",
			makeBase: func() proto.Message { return &tlsv3.TlsParameters{TlsMinimumProtocolVersion: tlsv3.TlsParameters_TLSv1_2} },
			wrapRoot: func(m proto.Message) proto.Message {
				a, _ := anypb.New(&tlsv3.UpstreamTlsContext{Sni: "base.sni", CommonTlsContext: &tlsv3.CommonTlsContext{TlsParams: m.(*tlsv3.TlsParameters)}})
				return &clusterv3.Cluster{
					Name:            "c",
					TransportSocket: &corev3.TransportSocket{Name: "envoy.transport_sockets.tls", ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: a}},
				}
			},
		},
		{
			name:     "Secret",
			makeBase: func() proto.Message { return &tlsv3.Secret{Name: "base_sec"} },
			wrapRoot: func(m proto.Message) proto.Message { return m },
		},
		{
			name: "DataSource",
			makeBase: func() proto.Message {
				return &corev3.DataSource{Specifier: &corev3.DataSource_InlineString{InlineString: "base"}}
			},
			wrapRoot: func(m proto.Message) proto.Message {
				return &tlsv3.Secret{Name: "s", Type: &tlsv3.Secret_GenericSecret{GenericSecret: &tlsv3.GenericSecret{Secret: m.(*corev3.DataSource)}}}
			},
		},
		{
			name: "SocketAddress_Flattened",
			makeBase: func() proto.Message {
				return &corev3.SocketAddress{Address: "127.0.0.1", PortSpecifier: &corev3.SocketAddress_PortValue{PortValue: 8080}}
			},
			wrapRoot: func(m proto.Message) proto.Message {
				return &listenerv3.Listener{Name: "l", Address: &corev3.Address{Address: &corev3.Address_SocketAddress{SocketAddress: m.(*corev3.SocketAddress)}}}
			},
		},
		{
			name: "HeaderValueOption_Flattened",
			makeBase: func() proto.Message {
				return &corev3.HeaderValueOption{Header: &corev3.HeaderValue{Key: "x-base", Value: "v"}}
			},
			wrapRoot: func(m proto.Message) proto.Message {
				return &routev3.RouteConfiguration{Name: "rc", RequestHeadersToAdd: []*corev3.HeaderValueOption{m.(*corev3.HeaderValueOption)}}
			},
		},
		{
			name: "CombinedCertificateValidationContext",
			makeBase: func() proto.Message {
				return &tlsv3.CommonTlsContext_CombinedCertificateValidationContext{
					DefaultValidationContext: &tlsv3.CertificateValidationContext{},
				}
			},
			wrapRoot: func(m proto.Message) proto.Message {
				a, _ := anypb.New(&tlsv3.UpstreamTlsContext{
					Sni: "base.sni",
					CommonTlsContext: &tlsv3.CommonTlsContext{
						ValidationContextType: &tlsv3.CommonTlsContext_CombinedValidationContext{
							CombinedValidationContext: m.(*tlsv3.CommonTlsContext_CombinedCertificateValidationContext),
						},
					},
				})
				return &clusterv3.Cluster{
					Name:            "c",
					TransportSocket: &corev3.TransportSocket{Name: "envoy.transport_sockets.tls", ConfigType: &corev3.TransportSocket_TypedConfig{TypedConfig: a}},
				}
			},
		},
		{
			name: "TlsCertificate",
			makeBase: func() proto.Message {
				return &tlsv3.TlsCertificate{
					CertificateChain: &corev3.DataSource{Specifier: &corev3.DataSource_Filename{Filename: "/base.crt"}},
				}
			},
			wrapRoot: func(m proto.Message) proto.Message {
				return &tlsv3.Secret{
					Name: "s",
					Type: &tlsv3.Secret_TlsCertificate{TlsCertificate: m.(*tlsv3.TlsCertificate)},
				}
			},
		},
		{
			name: "CertificateValidationContext",
			makeBase: func() proto.Message {
				return &tlsv3.CertificateValidationContext{
					TrustedCa: &corev3.DataSource{Specifier: &corev3.DataSource_Filename{Filename: "/base-ca.pem"}},
				}
			},
			wrapRoot: func(m proto.Message) proto.Message {
				return &tlsv3.Secret{
					Name: "s",
					Type: &tlsv3.Secret_ValidationContext{ValidationContext: m.(*tlsv3.CertificateValidationContext)},
				}
			},
		},
		{
			name:     "HttpConnectionManager_Tracing",
			makeBase: func() proto.Message { return &hcmv3.HttpConnectionManager_Tracing{} },
			wrapRoot: func(m proto.Message) proto.Message {
				a, _ := anypb.New(&hcmv3.HttpConnectionManager{
					StatPrefix: "base",
					Tracing:    m.(*hcmv3.HttpConnectionManager_Tracing),
				})
				return &listenerv3.Listener{
					Name: "l",
					FilterChains: []*listenerv3.FilterChain{
						{Filters: []*listenerv3.Filter{{Name: "envoy.filters.network.http_connection_manager", ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: a}}}},
					},
				}
			},
		},
		{
			name:     "TcpProxy_TunnelingConfig",
			makeBase: func() proto.Message { return &tcpv3.TcpProxy_TunnelingConfig{Hostname: "base:443"} },
			wrapRoot: func(m proto.Message) proto.Message {
				a, _ := anypb.New(&tcpv3.TcpProxy{
					StatPrefix:      "base_tcp",
					TunnelingConfig: m.(*tcpv3.TcpProxy_TunnelingConfig),
				})
				return &listenerv3.Listener{
					Name: "l",
					FilterChains: []*listenerv3.FilterChain{
						{Filters: []*listenerv3.Filter{{Name: "envoy.filters.network.tcp_proxy", ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: a}}}},
					},
				}
			},
		},
		{
			name:     "RouteAction_UpgradeConfig",
			makeBase: func() proto.Message { return &routev3.RouteAction_UpgradeConfig{UpgradeType: "base_up"} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &routev3.RouteConfiguration{
					Name: "rc",
					VirtualHosts: []*routev3.VirtualHost{{
						Name:    "vh",
						Domains: []string{"*"},
						Routes: []*routev3.Route{{
							Action: &routev3.Route_Route{
								Route: &routev3.RouteAction{
									ClusterSpecifier: &routev3.RouteAction_Cluster{Cluster: "c"},
									UpgradeConfigs:   []*routev3.RouteAction_UpgradeConfig{m.(*routev3.RouteAction_UpgradeConfig)},
								},
							},
						}},
					}},
				}
			},
		},
		{
			name:     "Http2ProtocolOptions",
			makeBase: func() proto.Message { return &corev3.Http2ProtocolOptions{} },
			wrapRoot: func(m proto.Message) proto.Message {
				return &clusterv3.Cluster{
					Name:                 "c",
					Http2ProtocolOptions: m.(*corev3.Http2ProtocolOptions),
				}
			},
		},
	}

	totalFieldsTested := 0
	for _, tgt := range targets {
		t.Run(tgt.name, func(t *testing.T) {
			baseRoot := tgt.wrapRoot(tgt.makeBase())
			baseRes, baseDiags := DecompileProtos(context.Background(), []proto.Message{baseRoot}, opts)
			if diag.HasErrors(baseDiags) {
				t.Fatalf("baseline decompile failed: %v", baseDiags)
			}

			md := tgt.makeBase().ProtoReflect().Descriptor()
			fields := md.Fields()
			for i := 0; i < fields.Len(); i++ {
				fd := fields.Get(i)
				fname := string(fd.Name())
				if tgt.skipField[fname] {
					continue
				}
				mutMsg := tgt.makeBase()
				if !mutateSingleField(mutMsg.ProtoReflect(), fd) {
					continue
				}
				totalFieldsTested++

				mutRoot := tgt.wrapRoot(mutMsg)
				mutRes, mutDiags := DecompileProtos(context.Background(), []proto.Message{mutRoot}, opts)
				if diag.HasErrors(mutDiags) {
					t.Errorf("%s.%s: decompile failed: %v", tgt.name, fname, mutDiags)
					continue
				}
				if irDiags := ir.VerifyIR(mutRes.IR); diag.HasErrors(irDiags) {
					t.Errorf("%s.%s: VerifyIR failed: %v", tgt.name, fname, irDiags)
					continue
				}
				if _, pDiags := syntax.Parse(tgt.name+"_"+fname+".ell", mutRes.Source); diag.HasErrors(pDiags) {
					t.Errorf("%s.%s: syntax.Parse failed: %v\n%s", tgt.name, fname, pDiags, string(mutRes.Source))
					continue
				}
				if bytes.Equal(baseRes.Source, mutRes.Source) {
					t.Errorf("SILENT FIELD DROP detected on %s.%s (number %d): decompiled output identical to unmutated baseline!\n--- OUTPUT ---\n%s",
						tgt.name, fname, fd.Number(), string(mutRes.Source))
				}
			}
		})
	}
	if totalFieldsTested < 300 {
		t.Errorf("expected at least 300 mutated fields tested across Tier-1 protos, got %d", totalFieldsTested)
	}
	t.Logf("Verified zero silent drops across %d mutated fields on %d Envoy v3 message types", totalFieldsTested, len(targets))
}

func mutateSingleField(msg protoreflect.Message, fd protoreflect.FieldDescriptor) bool {
	if fd.IsMap() {
		mp := msg.Mutable(fd).Map()
		k := sampleMapKey(fd.MapKey().Kind())
		v := sampleSingularValue(fd.MapValue(), mp.NewValue(), 0)
		mp.Set(k, v)
		return true
	}
	if fd.IsList() {
		list := msg.Mutable(fd).List()
		v := sampleSingularValue(fd, list.NewElement(), 0)
		list.Append(v)
		return true
	}
	// If field is already populated on baseline (e.g. "name" = "base_c"), mutate to a distinct value!
	v := sampleSingularValue(fd, msg.NewField(fd), 0)
	msg.Set(fd, v)
	return true
}

func sampleMapKey(kind protoreflect.Kind) protoreflect.MapKey {
	switch kind {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString("mut_key_sentinel").MapKey()
	case protoreflect.BoolKind:
		return protoreflect.ValueOfBool(true).MapKey()
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return protoreflect.ValueOfInt32(42).MapKey()
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return protoreflect.ValueOfInt64(42).MapKey()
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return protoreflect.ValueOfUint32(42).MapKey()
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return protoreflect.ValueOfUint64(42).MapKey()
	default:
		return protoreflect.ValueOfString("mut_key_sentinel").MapKey()
	}
}

func sampleSingularValue(fd protoreflect.FieldDescriptor, zeroVal protoreflect.Value, depth int) protoreflect.Value {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return protoreflect.ValueOfBool(true)
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return protoreflect.ValueOfInt32(137)
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return protoreflect.ValueOfInt64(137)
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return protoreflect.ValueOfUint32(137)
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return protoreflect.ValueOfUint64(137)
	case protoreflect.FloatKind:
		return protoreflect.ValueOfFloat32(3.5)
	case protoreflect.DoubleKind:
		return protoreflect.ValueOfFloat64(3.5)
	case protoreflect.StringKind:
		return protoreflect.ValueOfString("mut_val_" + string(fd.Name()))
	case protoreflect.BytesKind:
		return protoreflect.ValueOfBytes([]byte("mut_bytes"))
	case protoreflect.EnumKind:
		vals := fd.Enum().Values()
		for i := 0; i < vals.Len(); i++ {
			if vals.Get(i).Number() != 0 {
				return protoreflect.ValueOfEnum(vals.Get(i).Number())
			}
		}
		return protoreflect.ValueOfEnum(77)
	case protoreflect.MessageKind, protoreflect.GroupKind:
		m := zeroVal.Message()
		populateSampleMessage(m, depth)
		return protoreflect.ValueOfMessage(m)
	default:
		return zeroVal
	}
}

func populateSampleMessage(m protoreflect.Message, depth int) {
	switch m.Descriptor().FullName() {
	case "google.protobuf.Duration":
		proto.Merge(m.Interface(), &durationpb.Duration{Seconds: 7})
		return
	case "google.protobuf.Timestamp":
		proto.Merge(m.Interface(), &timestamppb.Timestamp{Seconds: 1700000000})
		return
	case "google.protobuf.BoolValue":
		proto.Merge(m.Interface(), wrapperspb.Bool(true))
		return
	case "google.protobuf.Int32Value":
		proto.Merge(m.Interface(), wrapperspb.Int32(7))
		return
	case "google.protobuf.Int64Value":
		proto.Merge(m.Interface(), wrapperspb.Int64(7))
		return
	case "google.protobuf.UInt32Value":
		proto.Merge(m.Interface(), wrapperspb.UInt32(7))
		return
	case "google.protobuf.UInt64Value":
		proto.Merge(m.Interface(), wrapperspb.UInt64(7))
		return
	case "google.protobuf.FloatValue":
		proto.Merge(m.Interface(), wrapperspb.Float(1.5))
		return
	case "google.protobuf.DoubleValue":
		proto.Merge(m.Interface(), wrapperspb.Double(1.5))
		return
	case "google.protobuf.StringValue":
		proto.Merge(m.Interface(), wrapperspb.String("mut_wrapped"))
		return
	case "google.protobuf.BytesValue":
		proto.Merge(m.Interface(), wrapperspb.Bytes([]byte("mut_wb")))
		return
	case "google.protobuf.Empty":
		return
	case "google.protobuf.Struct":
		st, _ := structpb.NewStruct(map[string]any{"mut_k": "mut_v"})
		proto.Merge(m.Interface(), st)
		return
	case "google.protobuf.Value":
		proto.Merge(m.Interface(), structpb.NewStringValue("mut_sv"))
		return
	case "google.protobuf.ListValue":
		lv, _ := structpb.NewList([]any{"mut_lv"})
		proto.Merge(m.Interface(), lv)
		return
	case "google.protobuf.Any":
		a, _ := anypb.New(&emptypb.Empty{})
		proto.Merge(m.Interface(), a)
		return
	}

	if depth >= 2 {
		return
	}
	// Populate the first scalar/enum field on the child message so the message is
	// clearly non-empty even when flattened.
	fields := m.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		f := fields.Get(i)
		if !f.IsList() && !f.IsMap() && f.Kind() != protoreflect.MessageKind && f.Kind() != protoreflect.GroupKind {
			m.Set(f, sampleSingularValue(f, m.NewField(f), depth+1))
			return
		}
	}
	// If all fields are messages/lists/maps, populate the first non-recursive child.
	if fields.Len() > 0 {
		f := fields.Get(0)
		if f.IsList() {
			list := m.Mutable(f).List()
			list.Append(sampleSingularValue(f, list.NewElement(), depth+1))
		} else if f.IsMap() {
			mp := m.Mutable(f).Map()
			mp.Set(sampleMapKey(f.MapKey().Kind()), sampleSingularValue(f.MapValue(), mp.NewValue(), depth+1))
		} else {
			m.Set(f, sampleSingularValue(f, m.NewField(f), depth+1))
		}
	}
}
