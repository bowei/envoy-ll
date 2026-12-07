package decompiler

import (
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	tcpv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/tcp_proxy/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/ir"
)

var tier1ListenerFilterShorts = map[string]string{
	"envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector":   "tls_inspector",
	"envoy.extensions.filters.listener.http_inspector.v3.HttpInspector": "http_inspector",
	"envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol": "proxy_protocol",
}

func (l *liftContext) liftListener(lis *listenerv3.Listener, protoPath string) *ir.ListenerSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(lis)
	out := &ir.ListenerSpec{}

	// name is carried on the enclosing ResourceNode.Name.
	if lis.Name != "" {
		ft.markByName("name")
	}

	if lis.StatPrefix != "" {
		ft.markByName("stat_prefix")
		out.StatPrefix = lis.StatPrefix
	}

	if lis.Address != nil {
		ft.markByName("address")
		out.Address = l.liftAddress(lis.Address, joinProtoPath(protoPath, "address"))
	}

	if il := lis.GetInternalListener(); il != nil {
		ft.markByName("internal_listener")
		ilFT := newFieldTracker(il)
		ilSpec := &ir.EmptySpec{}
		ilFT.finalize(l, &ilSpec.Passthrough, joinProtoPath(protoPath, "internal_listener"))
		out.InternalListener = ilSpec
	}

	if len(lis.AdditionalAddresses) > 0 {
		// Only consume additional_addresses when every entry has solely address (#1)
		// and no socket_options / unknown fields; otherwise leave in raw {}.
		canLiftAll := true
		for _, aa := range lis.AdditionalAddresses {
			if aa == nil || aa.Address == nil || aa.SocketOptions != nil || len(aa.ProtoReflect().GetUnknown()) > 0 {
				canLiftAll = false
				break
			}
			aaFT := newFieldTracker(aa)
			aaFT.markByName("address")
			if aaFT.hasUnconsumedFields() {
				canLiftAll = false
				break
			}
		}
		if canLiftAll {
			ft.markByName("additional_addresses")
			for i, aa := range lis.AdditionalAddresses {
				addrPath := joinProtoPath(joinIndexPath(protoPath, "additional_addresses", i), "address")
				out.AdditionalAddresses = append(out.AdditionalAddresses, l.liftAddress(aa.Address, addrPath))
			}
		}
	}

	if len(lis.ListenerFilters) > 0 {
		ft.markByName("listener_filters")
		for i, lf := range lis.ListenerFilters {
			if lf == nil {
				continue
			}
			out.ListenerFilters = append(out.ListenerFilters, l.liftListenerFilter(lf, joinIndexPath(protoPath, "listener_filters", i)))
		}
	}

	if lis.ListenerFiltersTimeout != nil {
		ft.markByName("listener_filters_timeout")
		out.ListenerFiltersTimeout = l.liftDuration(lis.ListenerFiltersTimeout, joinProtoPath(protoPath, "listener_filters_timeout"))
	}

	if lis.ContinueOnListenerFiltersTimeout {
		ft.markByName("continue_on_listener_filters_timeout")
		out.ContinueOnListenerFiltersTimeout = true
	}

	if len(lis.AccessLog) > 0 {
		ft.markByName("access_log")
		for i, al := range lis.AccessLog {
			if al == nil {
				continue
			}
			out.AccessLogs = append(out.AccessLogs, l.liftAccessLog(al, joinIndexPath(protoPath, "access_log", i)))
		}
	}

	if len(lis.FilterChains) > 0 {
		ft.markByName("filter_chains")
		for i, fc := range lis.FilterChains {
			if fc == nil {
				continue
			}
			out.FilterChains = append(out.FilterChains, l.liftFilterChain(fc, joinIndexPath(protoPath, "filter_chains", i)))
		}
	}

	if lis.DefaultFilterChain != nil {
		ft.markByName("default_filter_chain")
		out.DefaultFilterChain = l.liftFilterChain(lis.DefaultFilterChain, joinProtoPath(protoPath, "default_filter_chain"))
	}

	if lis.PerConnectionBufferLimitBytes != nil {
		ft.markByName("per_connection_buffer_limit_bytes")
		out.PerConnectionBufferLimit = liftUint32Ptr(lis.PerConnectionBufferLimitBytes)
	}

	if lis.EnableReusePort != nil {
		ft.markByName("enable_reuse_port")
		out.EnableReusePort = liftBoolPtr(lis.EnableReusePort)
	}

	if lis.Transparent != nil {
		ft.markByName("transparent")
		out.Transparent = liftBoolPtr(lis.Transparent)
	}

	if lis.Freebind != nil {
		ft.markByName("freebind")
		out.Freebind = liftBoolPtr(lis.Freebind)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftListenerFilter(lf *listenerv3.ListenerFilter, protoPath string) *ir.ListenerFilterSpec {
	ft := newFieldTracker(lf)
	out := &ir.ListenerFilterSpec{}

	if lf.Name != "" {
		ft.markByName("name")
	}

	if lf.FilterDisabled != nil {
		ft.markByName("filter_disabled")
		out.FilterDisabled = l.liftTypedMessage(lf.FilterDisabled.ProtoReflect(), "", joinProtoPath(protoPath, "filter_disabled"))
	}

	tc := lf.GetTypedConfig()
	if tc != nil && lf.GetConfigDiscovery() == nil {
		tcPath := joinProtoPath(protoPath, "typed_config")
		ft.markByName("typed_config")

		fullName := extractFullNameFromURL(tc.GetTypeUrl())
		if shortName, isTier1 := tier1ListenerFilterShorts[fullName]; isTier1 {
			msg, registered, ok := l.unpackRegisteredAny(tc, tcPath)
			if registered && ok {
				l.stats.Tier1Nodes++
				out.ShortName = shortName
				canonName, _ := l.reg.CanonicalFilterName(fullName)
				if lf.Name != canonName {
					out.FilterName = lf.Name
					l.addWarning(
						CodeNonCanonicalName,
						joinProtoPath(protoPath, "name"),
						"canonical Envoy v3 listener filter name is "+canonName,
						"non-canonical listener filter name %q preserved via explicit filter_name",
						lf.Name,
					)
				}
				if isMessageEmpty(msg.ProtoReflect()) {
					out.HasEmptyConfig = true
				} else {
					out.Typed = l.liftTypedMessage(msg.ProtoReflect(), tc.GetTypeUrl(), tcPath)
				}
			} else if !registered {
				out.FilterName = lf.Name
				out.Typed, out.Raw = l.liftAnyExtension(tc, tcPath)
			}
		} else {
			out.FilterName = lf.Name
			out.Typed, out.Raw = l.liftAnyExtension(tc, tcPath)
		}
	} else {
		// No typed_config (or config_discovery present): never use Tier-1 empty sugar.
		out.FilterName = lf.Name
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftFilterChain(fc *listenerv3.FilterChain, protoPath string) *ir.FilterChainSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(fc)
	out := &ir.FilterChainSpec{}

	if fc.Name != "" {
		ft.markByName("name")
		out.Name = fc.Name
	}

	if fc.FilterChainMatch != nil {
		ft.markByName("filter_chain_match")
		out.Match = l.liftFilterChainMatch(fc.FilterChainMatch, joinProtoPath(protoPath, "filter_chain_match"))
	}

	if fc.TransportSocket != nil {
		ft.markByName("transport_socket")
		out.TransportSocket = l.liftTransportSocket(fc.TransportSocket, true, joinProtoPath(protoPath, "transport_socket"))
	}

	if len(fc.Filters) > 0 {
		ft.markByName("filters")
		for i, nf := range fc.Filters {
			if nf == nil {
				continue
			}
			out.Filters = append(out.Filters, l.liftNetworkFilter(nf, joinIndexPath(protoPath, "filters", i)))
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftFilterChainMatch(m *listenerv3.FilterChainMatch, protoPath string) *ir.FilterChainMatchSpec {
	ft := newFieldTracker(m)
	out := &ir.FilterChainMatchSpec{}

	if m.DestinationPort != nil {
		ft.markByName("destination_port")
		out.DestinationPort = liftUint32Ptr(m.DestinationPort)
	}
	if len(m.PrefixRanges) > 0 {
		ft.markByName("prefix_ranges")
		for i, cr := range m.PrefixRanges {
			if cr == nil {
				continue
			}
			out.PrefixRanges = append(out.PrefixRanges, l.liftCidrRange(cr, joinIndexPath(protoPath, "prefix_ranges", i)))
		}
	}
	if len(m.ServerNames) > 0 {
		ft.markByName("server_names")
		out.ServerNames = append([]string(nil), m.ServerNames...)
	}
	if m.TransportProtocol != "" {
		ft.markByName("transport_protocol")
		out.TransportProtocol = m.TransportProtocol
	}
	if len(m.ApplicationProtocols) > 0 {
		ft.markByName("application_protocols")
		out.ApplicationProtocols = append([]string(nil), m.ApplicationProtocols...)
	}
	if len(m.SourcePrefixRanges) > 0 {
		ft.markByName("source_prefix_ranges")
		for i, cr := range m.SourcePrefixRanges {
			if cr == nil {
				continue
			}
			out.SourcePrefixRanges = append(out.SourcePrefixRanges, l.liftCidrRange(cr, joinIndexPath(protoPath, "source_prefix_ranges", i)))
		}
	}
	if len(m.SourcePorts) > 0 {
		ft.markByName("source_ports")
		out.SourcePorts = append([]uint32(nil), m.SourcePorts...)
	}
	if m.AddressSuffix != "" {
		ft.markByName("address_suffix")
		out.AddressSuffix = m.AddressSuffix
	}
	if m.SuffixLen != nil {
		ft.markByName("suffix_len")
		out.SuffixLen = liftUint32Ptr(m.SuffixLen)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftTransportSocket(ts *corev3.TransportSocket, isDownstream bool, protoPath string) *ir.TransportSocketSpec {
	ft := newFieldTracker(ts)
	out := &ir.TransportSocketSpec{}

	if ts.Name != "" {
		ft.markByName("name")
	}

	tc := ts.GetTypedConfig()
	if tc != nil {
		tcPath := joinProtoPath(protoPath, "typed_config")
		ft.markByName("typed_config")

		fullName := extractFullNameFromURL(tc.GetTypeUrl())
		expectedFullName := "envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext"
		if isDownstream {
			expectedFullName = "envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext"
		}

		// Only lift to Tier-1 tls {} if outer TransportSocket has no unknown fields
		// and typed_config unpacks to the expected Downstream/Upstream TLS context.
		if fullName == expectedFullName && !ft.hasUnknownBytes() && !ft.hasUnconsumedFields() {
			msg, registered, ok := l.unpackRegisteredAny(tc, tcPath)
			if registered && ok {
				var tlsSpec *ir.TlsContextSpec
				var liftOK bool
				if isDownstream {
					if dtc, castOK := msg.(*tlsv3.DownstreamTlsContext); castOK {
						tlsSpec, liftOK = l.tryLiftDownstreamTls(dtc, tcPath)
					}
				} else {
					if utc, castOK := msg.(*tlsv3.UpstreamTlsContext); castOK {
						tlsSpec, liftOK = l.tryLiftUpstreamTls(utc, tcPath)
					}
				}
				if liftOK {
					out.TLS = tlsSpec
					canonName, _ := l.reg.CanonicalFilterName(fullName)
					if ts.Name != canonName {
						out.SocketName = ts.Name
						l.addWarning(
							CodeNonCanonicalName,
							joinProtoPath(protoPath, "name"),
							"canonical Envoy v3 TLS transport socket name is "+canonName,
							"non-canonical transport socket name %q preserved via explicit name",
							ts.Name,
						)
					}
					ft.finalize(l, &out.Passthrough, protoPath)
					return out
				}
				// Inner collision or nested unknown fields: fall back cleanly to Tier-2 typed.
				out.SocketName = ts.Name
				out.Typed = l.liftTypedMessage(msg.ProtoReflect(), tc.GetTypeUrl(), tcPath)
				ft.finalize(l, &out.Passthrough, protoPath)
				return out
			}
			if registered {
				// E4008 already emitted.
				out.SocketName = ts.Name
				ft.finalize(l, &out.Passthrough, protoPath)
				return out
			}
		}

		// Non-TLS or generic transport socket -> Tier-2 typed or Tier-3 any/any_raw.
		out.SocketName = ts.Name
		out.Typed, out.Raw = l.liftAnyExtension(tc, tcPath)
	} else {
		out.SocketName = ts.Name
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftNetworkFilter(nf *listenerv3.Filter, protoPath string) *ir.NetworkFilterSpec {
	ft := newFieldTracker(nf)
	out := &ir.NetworkFilterSpec{
		Kind: ir.NetworkFilterGeneric,
	}

	if nf.Name != "" {
		ft.markByName("name")
	}

	tc := nf.GetTypedConfig()
	if tc != nil && nf.GetConfigDiscovery() == nil {
		tcPath := joinProtoPath(protoPath, "typed_config")
		ft.markByName("typed_config")

		fullName := extractFullNameFromURL(tc.GetTypeUrl())
		switch fullName {
		case "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager":
			if !ft.hasUnknownBytes() && !ft.hasUnconsumedFields() {
				msg, registered, ok := l.unpackRegisteredAny(tc, tcPath)
				if registered && ok {
					if hcm, castOK := msg.(*hcmv3.HttpConnectionManager); castOK {
						out.Kind = ir.NetworkFilterHCM
						out.HCM = l.liftHCM(hcm, tcPath)
						canonName, _ := l.reg.CanonicalFilterName(fullName)
						if nf.Name != canonName {
							out.FilterName = nf.Name
							out.HCM.FilterName = nf.Name
							l.addWarning(
								CodeNonCanonicalName,
								joinProtoPath(protoPath, "name"),
								"canonical Envoy v3 network filter name is "+canonName,
								"non-canonical network filter name %q preserved via explicit filter_name",
								nf.Name,
							)
						}
						ft.finalize(l, &out.Passthrough, protoPath)
						return out
					}
				} else if registered {
					out.FilterName = nf.Name
					ft.finalize(l, &out.Passthrough, protoPath)
					return out
				}
			}

		case "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy":
			if !ft.hasUnknownBytes() && !ft.hasUnconsumedFields() {
				msg, registered, ok := l.unpackRegisteredAny(tc, tcPath)
				if registered && ok {
					if tp, castOK := msg.(*tcpv3.TcpProxy); castOK {
						out.Kind = ir.NetworkFilterTcpProxy
						out.TcpProxy = l.liftTcpProxy(tp, tcPath)
						canonName, _ := l.reg.CanonicalFilterName(fullName)
						if nf.Name != canonName {
							out.FilterName = nf.Name
							out.TcpProxy.FilterName = nf.Name
							l.addWarning(
								CodeNonCanonicalName,
								joinProtoPath(protoPath, "name"),
								"canonical Envoy v3 network filter name is "+canonName,
								"non-canonical network filter name %q preserved via explicit filter_name",
								nf.Name,
							)
						}
						ft.finalize(l, &out.Passthrough, protoPath)
						return out
					}
				} else if registered {
					out.FilterName = nf.Name
					ft.finalize(l, &out.Passthrough, protoPath)
					return out
				}
			}
		}

		// Generic Tier-2 or Tier-3 network filter.
		out.FilterName = nf.Name
		out.Typed, out.Raw = l.liftAnyExtension(tc, tcPath)
	} else {
		out.FilterName = nf.Name
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}
