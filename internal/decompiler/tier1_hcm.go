package decompiler

import (
	"math"

	accesslogv3 "github.com/envoyproxy/go-control-plane/envoy/config/accesslog/v3"
	tracev3 "github.com/envoyproxy/go-control-plane/envoy/config/trace/v3"
	filelogv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/access_loggers/file/v3"
	streamlogv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/access_loggers/stream/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	tcpv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/tcp_proxy/v3"
	"github.com/envoy-little-lang/ell/internal/ir"
	"google.golang.org/protobuf/reflect/protoreflect"
)

var tier1HttpFilterShorts = map[string]string{
	"envoy.extensions.filters.http.router.v3.Router":                   "router",
	"envoy.extensions.filters.http.cors.v3.Cors":                       "cors",
	"envoy.extensions.filters.http.rbac.v3.RBAC":                       "rbac",
	"envoy.extensions.filters.http.ext_authz.v3.ExtAuthz":              "ext_authz",
	"envoy.extensions.filters.http.jwt_authn.v3.JwtAuthentication":     "jwt_authn",
	"envoy.extensions.filters.http.local_ratelimit.v3.LocalRateLimit":  "local_ratelimit",
	"envoy.extensions.filters.http.lua.v3.Lua":                         "lua",
	"envoy.extensions.filters.http.compressor.v3.Compressor":           "compressor",
	"envoy.extensions.filters.http.fault.v3.HTTPFault":                 "fault",
	"envoy.extensions.filters.http.health_check.v3.HealthCheck":        "health_check",
	"envoy.extensions.filters.http.grpc_web.v3.GrpcWeb":                "grpc_web",
}

func (l *liftContext) liftHCM(hcm *hcmv3.HttpConnectionManager, protoPath string) *ir.HttpConnectionManagerSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(hcm)
	out := &ir.HttpConnectionManagerSpec{}

	if hcm.StatPrefix != "" {
		ft.markByName("stat_prefix")
		out.StatPrefix = hcm.StatPrefix
	}

	if hcm.CodecType != hcmv3.HttpConnectionManager_AUTO {
		ft.markByName("codec_type")
		name, _ := enumValueNameOrOpen(hcm.CodecType.Descriptor(), protoreflect.EnumNumber(hcm.CodecType))
		out.CodecType = name
	}

	switch rs := hcm.RouteSpecifier.(type) {
	case *hcmv3.HttpConnectionManager_RouteConfig:
		if rs.RouteConfig != nil {
			ft.markByName("route_config")
			out.RouteConfig = l.liftRouteConfig(rs.RouteConfig, joinProtoPath(protoPath, "route_config"))
		}
	case *hcmv3.HttpConnectionManager_Rds:
		if rs.Rds != nil {
			ft.markByName("rds")
			out.RDS = l.liftRds(rs.Rds, joinProtoPath(protoPath, "rds"))
		}
	}

	if len(hcm.AccessLog) > 0 {
		ft.markByName("access_log")
		for i, al := range hcm.AccessLog {
			if al == nil {
				continue
			}
			out.AccessLogs = append(out.AccessLogs, l.liftAccessLog(al, joinIndexPath(protoPath, "access_log", i)))
		}
	}

	if len(hcm.HttpFilters) > 0 {
		ft.markByName("http_filters")
		for i, hf := range hcm.HttpFilters {
			if hf == nil {
				continue
			}
			out.HttpFilters = append(out.HttpFilters, l.liftHttpFilter(hf, joinIndexPath(protoPath, "http_filters", i)))
		}
	}

	if hcm.UseRemoteAddress != nil {
		ft.markByName("use_remote_address")
		out.UseRemoteAddress = liftBoolPtr(hcm.UseRemoteAddress)
	}

	if hcm.XffNumTrustedHops != 0 {
		ft.markByName("xff_num_trusted_hops")
		out.XffNumTrustedHops = hcm.XffNumTrustedHops
	}

	if hcm.StreamIdleTimeout != nil {
		ft.markByName("stream_idle_timeout")
		out.StreamIdleTimeout = l.liftDuration(hcm.StreamIdleTimeout, joinProtoPath(protoPath, "stream_idle_timeout"))
	}

	if hcm.RequestTimeout != nil {
		ft.markByName("request_timeout")
		out.RequestTimeout = l.liftDuration(hcm.RequestTimeout, joinProtoPath(protoPath, "request_timeout"))
	}

	if hcm.RequestHeadersTimeout != nil {
		ft.markByName("request_headers_timeout")
		out.RequestHeadersTimeout = l.liftDuration(hcm.RequestHeadersTimeout, joinProtoPath(protoPath, "request_headers_timeout"))
	}

	if hcm.DrainTimeout != nil {
		ft.markByName("drain_timeout")
		out.DrainTimeout = l.liftDuration(hcm.DrainTimeout, joinProtoPath(protoPath, "drain_timeout"))
	}

	if hcm.DelayedCloseTimeout != nil {
		ft.markByName("delayed_close_timeout")
		out.DelayedCloseTimeout = l.liftDuration(hcm.DelayedCloseTimeout, joinProtoPath(protoPath, "delayed_close_timeout"))
	}

	if hcm.ServerName != "" {
		ft.markByName("server_name")
		out.ServerName = hcm.ServerName
	}

	if hcm.GenerateRequestId != nil {
		ft.markByName("generate_request_id")
		out.GenerateRequestID = liftBoolPtr(hcm.GenerateRequestId)
	}

	if len(hcm.UpgradeConfigs) > 0 {
		ft.markByName("upgrade_configs")
		for i, uc := range hcm.UpgradeConfigs {
			if uc == nil {
				continue
			}
			out.UpgradeConfigs = append(out.UpgradeConfigs, l.liftUpgradeConfig(uc, joinIndexPath(protoPath, "upgrade_configs", i)))
		}
	}

	if hcm.CommonHttpProtocolOptions != nil {
		ft.markByName("common_http_protocol_options")
		out.CommonHttpProtocolOptions = l.liftTypedMessage(
			hcm.CommonHttpProtocolOptions.ProtoReflect(),
			"",
			joinProtoPath(protoPath, "common_http_protocol_options"),
		)
	}

	if hcm.Http2ProtocolOptions != nil {
		ft.markByName("http2_protocol_options")
		out.Http2 = l.liftHttp2Options(hcm.Http2ProtocolOptions, joinProtoPath(protoPath, "http2_protocol_options"))
	}

	if hcm.Tracing != nil {
		ft.markByName("tracing")
		out.Tracing = l.liftTracing(hcm.Tracing, joinProtoPath(protoPath, "tracing"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftTracing(tr *hcmv3.HttpConnectionManager_Tracing, protoPath string) *ir.TracingSpec {
	ft := newFieldTracker(tr)
	out := &ir.TracingSpec{}

	if rs := tr.RandomSampling; rs != nil {
		rsFT := newFieldTracker(rs)
		rsFT.markByName("value")
		if !rsFT.hasUnconsumedFields() && !rsFT.hasUnknownBytes() && !math.IsNaN(rs.Value) && !math.IsInf(rs.Value, 0) {
			ft.markByName("random_sampling")
			v := rs.Value
			out.RandomSampling = &v
		}
	}

	if p := tr.Provider; p != nil {
		ft.markByName("provider")
		out.Provider = l.liftTracingProvider(p, joinProtoPath(protoPath, "provider"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftTracingProvider(p *tracev3.Tracing_Http, protoPath string) *ir.GenericExtensionSpec {
	ft := newFieldTracker(p)
	out := &ir.GenericExtensionSpec{}

	if p.Name != "" {
		ft.markByName("name")
		out.Name = p.Name
	}
	if tc := p.GetTypedConfig(); tc != nil {
		ft.markByName("typed_config")
		out.Typed, out.Raw = l.liftAnyExtension(tc, joinProtoPath(protoPath, "typed_config"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftRds(rds *hcmv3.Rds, protoPath string) *ir.RdsSpec {
	ft := newFieldTracker(rds)
	out := &ir.RdsSpec{}

	if rds.RouteConfigName != "" {
		ft.markByName("route_config_name")
		out.RouteConfigName = rds.RouteConfigName
	}
	if rds.ConfigSource != nil {
		ft.markByName("config_source")
		out.ConfigSource = l.liftTypedMessage(rds.ConfigSource.ProtoReflect(), "", joinProtoPath(protoPath, "config_source"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftUpgradeConfig(uc *hcmv3.HttpConnectionManager_UpgradeConfig, protoPath string) *ir.UpgradeConfigSpec {
	ft := newFieldTracker(uc)
	out := &ir.UpgradeConfigSpec{}

	if uc.UpgradeType != "" {
		ft.markByName("upgrade_type")
		out.UpgradeType = uc.UpgradeType
	}
	if uc.Enabled != nil {
		ft.markByName("enabled")
		out.Enabled = liftBoolPtr(uc.Enabled)
	}
	if len(uc.Filters) > 0 {
		ft.markByName("filters")
		for i, hf := range uc.Filters {
			if hf == nil {
				continue
			}
			out.Filters = append(out.Filters, l.liftHttpFilter(hf, joinIndexPath(protoPath, "filters", i)))
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftAccessLog(al *accesslogv3.AccessLog, protoPath string) *ir.AccessLogSpec {
	ft := newFieldTracker(al)
	out := &ir.AccessLogSpec{}

	if al.Name != "" {
		ft.markByName("name")
	}
	if al.Filter != nil {
		ft.markByName("filter")
		out.Filter = l.liftTypedMessage(al.Filter.ProtoReflect(), "", joinProtoPath(protoPath, "filter"))
	}

	tc := al.GetTypedConfig()
	if tc != nil {
		tcPath := joinProtoPath(protoPath, "typed_config")
		ft.markByName("typed_config")

		fullName := extractFullNameFromURL(tc.GetTypeUrl())
		switch fullName {
		case "envoy.extensions.access_loggers.file.v3.FileAccessLog":
			msg, registered, ok := l.unpackRegisteredAny(tc, tcPath)
			if registered && ok {
				if fal, castOK := msg.(*filelogv3.FileAccessLog); castOK && canLiftFileAccessLogSugar(fal) {
					l.stats.Tier1Nodes++
					out.ShortName = "file"
					out.Path = fal.GetPath()
					if lf := fal.GetLogFormat(); lf != nil {
						out.LogFormat = l.liftTypedMessage(lf.ProtoReflect(), "", joinProtoPath(tcPath, "log_format"))
					}
					canonName, _ := l.reg.CanonicalFilterName(fullName)
					if al.Name != canonName {
						out.Name = al.Name
						l.addWarning(
							CodeNonCanonicalName,
							joinProtoPath(protoPath, "name"),
							"canonical Envoy v3 access logger name is "+canonName,
							"non-canonical access_log name %q preserved via explicit filter_name",
							al.Name,
						)
					}
					ft.finalize(l, &out.Passthrough, protoPath)
					return out
				}
				// Legacy format/json_format or unknown fields on FileAccessLog: fall back to Tier-2 typed.
				out.Name = al.Name
				out.Typed = l.liftTypedMessage(msg.ProtoReflect(), tc.GetTypeUrl(), tcPath)
				ft.finalize(l, &out.Passthrough, protoPath)
				return out
			}
			if registered {
				out.Name = al.Name
				ft.finalize(l, &out.Passthrough, protoPath)
				return out
			}

		case "envoy.extensions.access_loggers.stream.v3.StdoutAccessLog":
			msg, registered, ok := l.unpackRegisteredAny(tc, tcPath)
			if registered && ok {
				if sal, castOK := msg.(*streamlogv3.StdoutAccessLog); castOK && canLiftStdoutAccessLogSugar(sal) {
					l.stats.Tier1Nodes++
					out.ShortName = "stdout"
					if lf := sal.GetLogFormat(); lf != nil {
						out.LogFormat = l.liftTypedMessage(lf.ProtoReflect(), "", joinProtoPath(tcPath, "log_format"))
					}
					canonName, _ := l.reg.CanonicalFilterName(fullName)
					if al.Name != canonName {
						out.Name = al.Name
						l.addWarning(
							CodeNonCanonicalName,
							joinProtoPath(protoPath, "name"),
							"canonical Envoy v3 access logger name is "+canonName,
							"non-canonical access_log name %q preserved via explicit filter_name",
							al.Name,
						)
					}
					ft.finalize(l, &out.Passthrough, protoPath)
					return out
				}
				out.Name = al.Name
				out.Typed = l.liftTypedMessage(msg.ProtoReflect(), tc.GetTypeUrl(), tcPath)
				ft.finalize(l, &out.Passthrough, protoPath)
				return out
			}
			if registered {
				out.Name = al.Name
				ft.finalize(l, &out.Passthrough, protoPath)
				return out
			}

		case "envoy.extensions.access_loggers.stream.v3.StderrAccessLog":
			msg, registered, ok := l.unpackRegisteredAny(tc, tcPath)
			if registered && ok {
				if sal, castOK := msg.(*streamlogv3.StderrAccessLog); castOK && canLiftStderrAccessLogSugar(sal) {
					l.stats.Tier1Nodes++
					out.ShortName = "stderr"
					if lf := sal.GetLogFormat(); lf != nil {
						out.LogFormat = l.liftTypedMessage(lf.ProtoReflect(), "", joinProtoPath(tcPath, "log_format"))
					}
					canonName, _ := l.reg.CanonicalFilterName(fullName)
					if al.Name != canonName {
						out.Name = al.Name
						l.addWarning(
							CodeNonCanonicalName,
							joinProtoPath(protoPath, "name"),
							"canonical Envoy v3 access logger name is "+canonName,
							"non-canonical access_log name %q preserved via explicit filter_name",
							al.Name,
						)
					}
					ft.finalize(l, &out.Passthrough, protoPath)
					return out
				}
				out.Name = al.Name
				out.Typed = l.liftTypedMessage(msg.ProtoReflect(), tc.GetTypeUrl(), tcPath)
				ft.finalize(l, &out.Passthrough, protoPath)
				return out
			}
			if registered {
				out.Name = al.Name
				ft.finalize(l, &out.Passthrough, protoPath)
				return out
			}
		}

		// Generic Tier-2 or Tier-3 access logger.
		out.Name = al.Name
		out.Typed, out.Raw = l.liftAnyExtension(tc, tcPath)
	} else {
		out.Name = al.Name
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func canLiftFileAccessLogSugar(fal *filelogv3.FileAccessLog) bool {
	ft := newFieldTracker(fal)
	if ft.hasUnknownBytes() {
		return false
	}
	ft.markByName("path")
	if _, isLogFmt := fal.AccessLogFormat.(*filelogv3.FileAccessLog_LogFormat); isLogFmt {
		ft.markByName("log_format")
	}
	return !ft.hasUnconsumedFields()
}

func canLiftStdoutAccessLogSugar(sal *streamlogv3.StdoutAccessLog) bool {
	ft := newFieldTracker(sal)
	if ft.hasUnknownBytes() {
		return false
	}
	if _, isLogFmt := sal.AccessLogFormat.(*streamlogv3.StdoutAccessLog_LogFormat); isLogFmt {
		ft.markByName("log_format")
	}
	return !ft.hasUnconsumedFields()
}

func canLiftStderrAccessLogSugar(sal *streamlogv3.StderrAccessLog) bool {
	ft := newFieldTracker(sal)
	if ft.hasUnknownBytes() {
		return false
	}
	if _, isLogFmt := sal.AccessLogFormat.(*streamlogv3.StderrAccessLog_LogFormat); isLogFmt {
		ft.markByName("log_format")
	}
	return !ft.hasUnconsumedFields()
}

func (l *liftContext) liftHttpFilter(hf *hcmv3.HttpFilter, protoPath string) *ir.HttpFilterSpec {
	ft := newFieldTracker(hf)
	out := &ir.HttpFilterSpec{}

	if hf.Name != "" {
		ft.markByName("name")
	}
	if hf.IsOptional {
		ft.markByName("is_optional")
		out.IsOptional = true
	}
	if hf.Disabled {
		ft.markByName("disabled")
		out.Disabled = true
	}

	tc := hf.GetTypedConfig()
	if tc != nil && hf.GetConfigDiscovery() == nil {
		tcPath := joinProtoPath(protoPath, "typed_config")
		ft.markByName("typed_config")

		fullName := extractFullNameFromURL(tc.GetTypeUrl())
		if shortName, isTier1 := tier1HttpFilterShorts[fullName]; isTier1 {
			msg, registered, ok := l.unpackRegisteredAny(tc, tcPath)
			if registered && ok {
				// If both outer HttpFilter and inner filter config carry unknown fields
				// or outer has residuals that could be ambiguous with flattened fields,
				// fall back cleanly to generic filter "<name>" { typed "..." {} }.
				innerHasUnknown := len(msg.ProtoReflect().GetUnknown()) > 0
				if !ft.hasUnconsumedFields() && (!ft.hasUnknownBytes() || !innerHasUnknown) {
					l.stats.Tier1Nodes++
					out.ShortName = shortName
					canonName, _ := l.reg.CanonicalFilterName(fullName)
					if hf.Name != canonName {
						out.FilterName = hf.Name
						l.addWarning(
							CodeNonCanonicalName,
							joinProtoPath(protoPath, "name"),
							"canonical Envoy v3 HTTP filter name is "+canonName,
							"non-canonical HTTP filter name %q preserved via explicit filter_name",
							hf.Name,
						)
					}
					if isMessageEmpty(msg.ProtoReflect()) {
						out.HasEmptyConfig = true
					} else {
						out.Typed = l.liftTypedMessage(msg.ProtoReflect(), tc.GetTypeUrl(), tcPath)
					}
					ft.finalize(l, &out.Passthrough, protoPath)
					return out
				}
				// Fallback to generic filter "<name>" { typed "..." { ... } }
				out.FilterName = hf.Name
				out.Typed = l.liftTypedMessage(msg.ProtoReflect(), tc.GetTypeUrl(), tcPath)
				ft.finalize(l, &out.Passthrough, protoPath)
				return out
			}
			if registered {
				out.FilterName = hf.Name
				ft.finalize(l, &out.Passthrough, protoPath)
				return out
			}
		}

		// Tier-2 or Tier-3 HTTP filter.
		out.FilterName = hf.Name
		out.Typed, out.Raw = l.liftAnyExtension(tc, tcPath)
	} else {
		// No typed_config (or config_discovery set): generic filter block.
		out.FilterName = hf.Name
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftTcpProxy(tp *tcpv3.TcpProxy, protoPath string) *ir.TcpProxySpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(tp)
	out := &ir.TcpProxySpec{}

	if tp.StatPrefix != "" {
		ft.markByName("stat_prefix")
		out.StatPrefix = tp.StatPrefix
	}

	switch cs := tp.ClusterSpecifier.(type) {
	case *tcpv3.TcpProxy_Cluster:
		ft.markByName("cluster")
		out.Cluster = cs.Cluster
	case *tcpv3.TcpProxy_WeightedClusters:
		if cs.WeightedClusters != nil && len(cs.WeightedClusters.ProtoReflect().GetUnknown()) == 0 {
			wcFT := newFieldTracker(cs.WeightedClusters)
			wcFT.markByName("clusters")
			if !wcFT.hasUnconsumedFields() {
				ft.markByName("weighted_clusters")
				wcBase := joinProtoPath(protoPath, "weighted_clusters")
				for i, c := range cs.WeightedClusters.Clusters {
					if c == nil {
						continue
					}
					out.WeightedClusters = append(out.WeightedClusters, l.liftTcpWeightedCluster(c, joinIndexPath(wcBase, "clusters", i)))
				}
			}
		}
	}

	if tp.IdleTimeout != nil {
		ft.markByName("idle_timeout")
		out.IdleTimeout = l.liftDuration(tp.IdleTimeout, joinProtoPath(protoPath, "idle_timeout"))
	}

	if len(tp.AccessLog) > 0 {
		ft.markByName("access_log")
		for i, al := range tp.AccessLog {
			if al == nil {
				continue
			}
			out.AccessLogs = append(out.AccessLogs, l.liftAccessLog(al, joinIndexPath(protoPath, "access_log", i)))
		}
	}

	if tp.MaxConnectAttempts != nil {
		ft.markByName("max_connect_attempts")
		out.MaxConnectAttempts = liftUint32Ptr(tp.MaxConnectAttempts)
	}

	if tp.TunnelingConfig != nil {
		ft.markByName("tunneling_config")
		out.TunnelingConfig = l.liftTcpTunnelingConfig(tp.TunnelingConfig, joinProtoPath(protoPath, "tunneling_config"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftTcpTunnelingConfig(tc *tcpv3.TcpProxy_TunnelingConfig, protoPath string) *ir.TcpTunnelingConfigSpec {
	ft := newFieldTracker(tc)
	out := &ir.TcpTunnelingConfigSpec{}

	if tc.Hostname != "" {
		ft.markByName("hostname")
		out.Hostname = tc.Hostname
	}
	if tc.UsePost {
		ft.markByName("use_post")
		out.UsePost = true
	}
	if len(tc.HeadersToAdd) > 0 {
		ft.markByName("headers_to_add")
		out.HeadersToAdd = l.liftHeaderMutations(tc.HeadersToAdd, nil, "headers_to_add", protoPath)
	}
	if tc.PropagateResponseHeaders {
		ft.markByName("propagate_response_headers")
		out.PropagateResponseHeaders = true
	}
	if tc.PostPath != "" {
		ft.markByName("post_path")
		out.PostPath = tc.PostPath
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftTcpWeightedCluster(c *tcpv3.TcpProxy_WeightedCluster_ClusterWeight, protoPath string) *ir.WeightedClusterSpec {
	ft := newFieldTracker(c)
	out := &ir.WeightedClusterSpec{}

	if c.Name != "" {
		ft.markByName("name")
		out.Name = c.Name
	}
	if c.Weight != 0 {
		ft.markByName("weight")
		w := c.Weight
		out.Weight = &w
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}
