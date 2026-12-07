package decompiler

import (
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	"github.com/envoy-little-lang/ell/internal/ir"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func (l *liftContext) liftCluster(c *clusterv3.Cluster, protoPath string) *ir.ClusterSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(c)
	out := &ir.ClusterSpec{}

	// name is carried on the enclosing ResourceNode.Name.
	if c.Name != "" {
		ft.markByName("name")
	}

	switch dt := c.ClusterDiscoveryType.(type) {
	case *clusterv3.Cluster_Type:
		ft.markByName("type")
		name, _ := enumValueNameOrOpen(dt.Type.Descriptor(), protoreflect.EnumNumber(dt.Type))
		out.DiscoveryType = name
	case *clusterv3.Cluster_ClusterType:
		if dt.ClusterType != nil {
			ft.markByName("cluster_type")
			out.CustomClusterType = l.liftTypedMessage(dt.ClusterType.ProtoReflect(), "", joinProtoPath(protoPath, "cluster_type"))
		}
	}

	if c.ConnectTimeout != nil {
		ft.markByName("connect_timeout")
		out.ConnectTimeout = l.liftDuration(c.ConnectTimeout, joinProtoPath(protoPath, "connect_timeout"))
	}

	if c.LbPolicy != clusterv3.Cluster_ROUND_ROBIN {
		ft.markByName("lb_policy")
		name, _ := enumValueNameOrOpen(c.LbPolicy.Descriptor(), protoreflect.EnumNumber(c.LbPolicy))
		out.LbPolicy = name
	}

	if c.PerConnectionBufferLimitBytes != nil {
		ft.markByName("per_connection_buffer_limit_bytes")
		out.PerConnectionBufferLimit = liftUint32Ptr(c.PerConnectionBufferLimitBytes)
	}

	if c.CircuitBreakers != nil {
		ft.markByName("circuit_breakers")
		out.CircuitBreakers = l.liftCircuitBreakers(c.CircuitBreakers, joinProtoPath(protoPath, "circuit_breakers"))
	}

	if c.OutlierDetection != nil {
		ft.markByName("outlier_detection")
		out.OutlierDetection = l.liftOutlierDetection(c.OutlierDetection, joinProtoPath(protoPath, "outlier_detection"))
	}

	if len(c.HealthChecks) > 0 {
		ft.markByName("health_checks")
		for i, hc := range c.HealthChecks {
			if hc == nil {
				continue
			}
			out.HealthChecks = append(out.HealthChecks, l.liftHealthCheck(hc, joinIndexPath(protoPath, "health_checks", i)))
		}
	}

	if c.TransportSocket != nil {
		ft.markByName("transport_socket")
		out.TransportSocket = l.liftTransportSocket(c.TransportSocket, false, joinProtoPath(protoPath, "transport_socket"))
	}

	if c.LoadAssignment != nil {
		ft.markByName("load_assignment")
		out.Endpoints = l.liftEndpoints(c.LoadAssignment, joinProtoPath(protoPath, "load_assignment"))
	}

	if c.EdsClusterConfig != nil {
		ft.markByName("eds_cluster_config")
		out.EDS = l.liftEdsClusterConfig(c.EdsClusterConfig, joinProtoPath(protoPath, "eds_cluster_config"))
	}

	if c.Http2ProtocolOptions != nil {
		ft.markByName("http2_protocol_options")
		out.Http2 = l.liftHttp2Options(c.Http2ProtocolOptions, joinProtoPath(protoPath, "http2_protocol_options"))
	}

	if c.DnsRefreshRate != nil {
		ft.markByName("dns_refresh_rate")
		out.DnsRefreshRate = l.liftDuration(c.DnsRefreshRate, joinProtoPath(protoPath, "dns_refresh_rate"))
	}

	if c.RespectDnsTtl {
		ft.markByName("respect_dns_ttl")
		out.RespectDnsTTL = true
	}

	// If typed_extension_protocol_options contains solely the single canonical
	// HttpProtocolOptions entry, lift to UpstreamProtocolOptions; otherwise lift
	// all entries sorted lexicographically by key into ProtocolOptions.
	if len(c.TypedExtensionProtocolOptions) > 0 {
		liftedUpstream := false
		corruptRegistered := false
		if len(c.TypedExtensionProtocolOptions) == 1 {
			const httpProtoKey = "envoy.extensions.upstreams.http.v3.HttpProtocolOptions"
			if anyVal, ok := c.TypedExtensionProtocolOptions[httpProtoKey]; ok && anyVal != nil &&
				extractFullNameFromURL(anyVal.GetTypeUrl()) == httpProtoKey {
				elemPath := joinMapPath(protoPath, "typed_extension_protocol_options", protoreflect.StringKind, httpProtoKey)
				msg, registered, unpackOK := l.unpackRegisteredAny(anyVal, elemPath)
				if registered && unpackOK {
					ft.markByName("typed_extension_protocol_options")
					out.UpstreamProtocolOptions = l.liftTypedMessage(msg.ProtoReflect(), anyVal.GetTypeUrl(), elemPath)
					liftedUpstream = true
				} else if registered {
					// E4008 already emitted.
					ft.markByName("typed_extension_protocol_options")
					corruptRegistered = true
				}
			}
		}
		if !liftedUpstream && !corruptRegistered && canLiftAnyMap(c.TypedExtensionProtocolOptions) {
			ft.markByName("typed_extension_protocol_options")
			out.ProtocolOptions = l.liftTypedPerFilterConfigMap(c.TypedExtensionProtocolOptions, "typed_extension_protocol_options", protoPath)
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftCircuitBreakers(cb *clusterv3.CircuitBreakers, protoPath string) *ir.CircuitBreakersSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(cb)
	out := &ir.CircuitBreakersSpec{}

	if len(cb.Thresholds) > 0 {
		ft.markByName("thresholds")
		for i, th := range cb.Thresholds {
			if th == nil {
				continue
			}
			out.Thresholds = append(out.Thresholds, l.liftCircuitBreakerThreshold(th, joinIndexPath(protoPath, "thresholds", i)))
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftCircuitBreakerThreshold(th *clusterv3.CircuitBreakers_Thresholds, protoPath string) *ir.CircuitBreakerThresholdSpec {
	ft := newFieldTracker(th)
	out := &ir.CircuitBreakerThresholdSpec{}

	if th.Priority != corev3.RoutingPriority_DEFAULT {
		ft.markByName("priority")
		name, _ := enumValueNameOrOpen(th.Priority.Descriptor(), protoreflect.EnumNumber(th.Priority))
		out.Priority = name
	} else {
		out.Priority = "DEFAULT"
	}

	if th.MaxConnections != nil {
		ft.markByName("max_connections")
		out.MaxConnections = liftUint32Ptr(th.MaxConnections)
	}
	if th.MaxPendingRequests != nil {
		ft.markByName("max_pending_requests")
		out.MaxPendingRequests = liftUint32Ptr(th.MaxPendingRequests)
	}
	if th.MaxRequests != nil {
		ft.markByName("max_requests")
		out.MaxRequests = liftUint32Ptr(th.MaxRequests)
	}
	if th.MaxRetries != nil {
		ft.markByName("max_retries")
		out.MaxRetries = liftUint32Ptr(th.MaxRetries)
	}
	if th.TrackRemaining {
		ft.markByName("track_remaining")
		out.TrackRemaining = true
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftOutlierDetection(od *clusterv3.OutlierDetection, protoPath string) *ir.OutlierDetectionSpec {
	ft := newFieldTracker(od)
	out := &ir.OutlierDetectionSpec{}

	if od.Consecutive_5Xx != nil {
		ft.markByName("consecutive_5xx")
		out.Consecutive5xx = liftUint32Ptr(od.Consecutive_5Xx)
	}
	if od.Interval != nil {
		ft.markByName("interval")
		out.Interval = l.liftDuration(od.Interval, joinProtoPath(protoPath, "interval"))
	}
	if od.BaseEjectionTime != nil {
		ft.markByName("base_ejection_time")
		out.BaseEjectionTime = l.liftDuration(od.BaseEjectionTime, joinProtoPath(protoPath, "base_ejection_time"))
	}
	if od.MaxEjectionPercent != nil {
		ft.markByName("max_ejection_percent")
		out.MaxEjectionPercent = liftUint32Ptr(od.MaxEjectionPercent)
	}
	if od.EnforcingConsecutive_5Xx != nil {
		ft.markByName("enforcing_consecutive_5xx")
		out.EnforcingConsecutive5xx = liftUint32Ptr(od.EnforcingConsecutive_5Xx)
	}
	if od.SuccessRateMinimumHosts != nil {
		ft.markByName("success_rate_minimum_hosts")
		out.SuccessRateMinimumHosts = liftUint32Ptr(od.SuccessRateMinimumHosts)
	}
	if od.SuccessRateRequestVolume != nil {
		ft.markByName("success_rate_request_volume")
		out.SuccessRateRequestVolume = liftUint32Ptr(od.SuccessRateRequestVolume)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftHealthCheck(hc *corev3.HealthCheck, protoPath string) *ir.HealthCheckSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(hc)
	out := &ir.HealthCheckSpec{}

	if hc.Timeout != nil {
		ft.markByName("timeout")
		out.Timeout = l.liftDuration(hc.Timeout, joinProtoPath(protoPath, "timeout"))
	}
	if hc.Interval != nil {
		ft.markByName("interval")
		out.Interval = l.liftDuration(hc.Interval, joinProtoPath(protoPath, "interval"))
	}
	if hc.UnhealthyThreshold != nil {
		ft.markByName("unhealthy_threshold")
		out.UnhealthyThreshold = liftUint32Ptr(hc.UnhealthyThreshold)
	}
	if hc.HealthyThreshold != nil {
		ft.markByName("healthy_threshold")
		out.HealthyThreshold = liftUint32Ptr(hc.HealthyThreshold)
	}
	if hc.InitialJitter != nil {
		ft.markByName("initial_jitter")
		out.InitialJitter = l.liftDuration(hc.InitialJitter, joinProtoPath(protoPath, "initial_jitter"))
	}
	if hc.IntervalJitter != nil {
		ft.markByName("interval_jitter")
		out.IntervalJitter = l.liftDuration(hc.IntervalJitter, joinProtoPath(protoPath, "interval_jitter"))
	}
	if hc.NoTrafficInterval != nil {
		ft.markByName("no_traffic_interval")
		out.NoTrafficInterval = l.liftDuration(hc.NoTrafficInterval, joinProtoPath(protoPath, "no_traffic_interval"))
	}
	if hc.ReuseConnection != nil {
		ft.markByName("reuse_connection")
		out.ReuseConnection = liftBoolPtr(hc.ReuseConnection)
	}

	switch ch := hc.HealthChecker.(type) {
	case *corev3.HealthCheck_HttpHealthCheck_:
		if ch.HttpHealthCheck != nil {
			ft.markByName("http_health_check")
			out.Kind = ir.HealthCheckHTTP
			out.HTTP = l.liftHttpHealthCheck(ch.HttpHealthCheck, joinProtoPath(protoPath, "http_health_check"))
		}
	case *corev3.HealthCheck_TcpHealthCheck_:
		if ch.TcpHealthCheck != nil {
			ft.markByName("tcp_health_check")
			out.Kind = ir.HealthCheckTCP
			out.TCP = l.liftTcpHealthCheck(ch.TcpHealthCheck, joinProtoPath(protoPath, "tcp_health_check"))
		}
	case *corev3.HealthCheck_GrpcHealthCheck_:
		if ch.GrpcHealthCheck != nil {
			ft.markByName("grpc_health_check")
			out.Kind = ir.HealthCheckGRPC
			out.GRPC = l.liftGrpcHealthCheck(ch.GrpcHealthCheck, joinProtoPath(protoPath, "grpc_health_check"))
		}
	case *corev3.HealthCheck_CustomHealthCheck_:
		if ch.CustomHealthCheck != nil {
			ft.markByName("custom_health_check")
			out.Kind = ir.HealthCheckCustom
			out.Custom = l.liftTypedMessage(ch.CustomHealthCheck.ProtoReflect(), "", joinProtoPath(protoPath, "custom_health_check"))
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftHttpHealthCheck(h *corev3.HealthCheck_HttpHealthCheck, protoPath string) *ir.HttpHealthCheckSpec {
	ft := newFieldTracker(h)
	out := &ir.HttpHealthCheckSpec{}

	if h.Host != "" {
		ft.markByName("host")
		out.Host = h.Host
	}
	if h.Path != "" {
		ft.markByName("path")
		out.Path = h.Path
	}
	if h.ServiceNameMatcher == nil {
		// ServiceName (deprecated string) if present via reflection: check if non-empty.
		if fd := h.ProtoReflect().Descriptor().Fields().ByName("service_name"); fd != nil && h.ProtoReflect().Has(fd) {
			ft.mark(fd.Number())
			out.ServiceName = h.ProtoReflect().Get(fd).String()
		}
	}
	if h.CodecClientType != 0 {
		ft.markByName("codec_client_type")
		name, _ := enumValueNameOrOpen(h.CodecClientType.Descriptor(), protoreflect.EnumNumber(h.CodecClientType))
		out.CodecClientType = name
	}
	if len(h.ExpectedStatuses) > 0 {
		ft.markByName("expected_statuses")
		for i, r := range h.ExpectedStatuses {
			if r == nil {
				continue
			}
			rFT := newFieldTracker(r)
			spec := &ir.Int64RangeSpec{}
			if r.Start != 0 {
				rFT.markByName("start")
				spec.Start = r.Start
			}
			if r.End != 0 {
				rFT.markByName("end")
				spec.End = r.End
			}
			rFT.finalize(l, &spec.Passthrough, joinIndexPath(protoPath, "expected_statuses", i))
			out.ExpectedStatuses = append(out.ExpectedStatuses, spec)
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftTcpHealthCheck(t *corev3.HealthCheck_TcpHealthCheck, protoPath string) *ir.TcpHealthCheckSpec {
	ft := newFieldTracker(t)
	out := &ir.TcpHealthCheckSpec{}

	if t.Send != nil {
		ft.markByName("send")
		out.Send = l.liftHealthCheckPayload(t.Send, joinProtoPath(protoPath, "send"))
	}
	if len(t.Receive) > 0 {
		ft.markByName("receive")
		for i, p := range t.Receive {
			if p == nil {
				continue
			}
			out.Receive = append(out.Receive, l.liftHealthCheckPayload(p, joinIndexPath(protoPath, "receive", i)))
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftHealthCheckPayload(p *corev3.HealthCheck_Payload, protoPath string) *ir.HealthCheckPayloadSpec {
	ft := newFieldTracker(p)
	out := &ir.HealthCheckPayloadSpec{}

	switch pl := p.Payload.(type) {
	case *corev3.HealthCheck_Payload_Text:
		ft.markByName("text")
		out.Text = pl.Text
	case *corev3.HealthCheck_Payload_Binary:
		ft.markByName("binary")
		out.Binary = append([]byte(nil), pl.Binary...)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftGrpcHealthCheck(g *corev3.HealthCheck_GrpcHealthCheck, protoPath string) *ir.GrpcHealthCheckSpec {
	ft := newFieldTracker(g)
	out := &ir.GrpcHealthCheckSpec{}

	if g.ServiceName != "" {
		ft.markByName("service_name")
		out.ServiceName = g.ServiceName
	}
	if g.Authority != "" {
		ft.markByName("authority")
		out.Authority = g.Authority
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftEdsClusterConfig(eds *clusterv3.Cluster_EdsClusterConfig, protoPath string) *ir.EdsSpec {
	ft := newFieldTracker(eds)
	out := &ir.EdsSpec{}

	if eds.ServiceName != "" {
		ft.markByName("service_name")
		out.ServiceName = eds.ServiceName
	}
	if eds.EdsConfig != nil {
		ft.markByName("eds_config")
		out.EDSConfig = l.liftTypedMessage(eds.EdsConfig.ProtoReflect(), "", joinProtoPath(protoPath, "eds_config"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftHttp2Options(h2 *corev3.Http2ProtocolOptions, protoPath string) *ir.Http2OptionsSpec {
	ft := newFieldTracker(h2)
	out := &ir.Http2OptionsSpec{}

	if h2.MaxConcurrentStreams != nil {
		ft.markByName("max_concurrent_streams")
		out.MaxConcurrentStreams = liftUint32Ptr(h2.MaxConcurrentStreams)
	}
	if h2.InitialStreamWindowSize != nil {
		ft.markByName("initial_stream_window_size")
		out.InitialStreamWindowSize = liftUint32Ptr(h2.InitialStreamWindowSize)
	}
	if h2.InitialConnectionWindowSize != nil {
		ft.markByName("initial_connection_window_size")
		out.InitialConnectionWindowSize = liftUint32Ptr(h2.InitialConnectionWindowSize)
	}
	if h2.AllowConnect {
		ft.markByName("allow_connect")
		out.AllowConnect = true
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}
