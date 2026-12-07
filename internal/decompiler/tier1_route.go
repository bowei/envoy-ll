package decompiler

import (
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	"github.com/envoy-little-lang/ell/internal/ir"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
)

func canLiftAnyMap(m map[string]*anypb.Any) bool {
	for _, a := range m {
		if a == nil || a.GetTypeUrl() == "" {
			return false
		}
	}
	return true
}

func (l *liftContext) liftRouteConfig(rc *routev3.RouteConfiguration, protoPath string) *ir.RouteConfigSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(rc)
	out := &ir.RouteConfigSpec{}

	if rc.Name != "" {
		ft.markByName("name")
		out.Name = rc.Name
	}

	if len(rc.VirtualHosts) > 0 {
		ft.markByName("virtual_hosts")
		for i, vh := range rc.VirtualHosts {
			if vh == nil {
				continue
			}
			out.VirtualHosts = append(out.VirtualHosts, l.liftVirtualHost(vh, joinIndexPath(protoPath, "virtual_hosts", i)))
		}
	}

	if len(rc.InternalOnlyHeaders) > 0 {
		ft.markByName("internal_only_headers")
		out.InternalOnlyHeaders = append([]string(nil), rc.InternalOnlyHeaders...)
	}

	if len(rc.RequestHeadersToAdd) > 0 || len(rc.RequestHeadersToRemove) > 0 {
		ft.markByName("request_headers_to_add")
		ft.markByName("request_headers_to_remove")
		out.RequestHeaders = l.liftHeaderMutations(rc.RequestHeadersToAdd, rc.RequestHeadersToRemove, "request_headers_to_add", protoPath)
	}

	if len(rc.ResponseHeadersToAdd) > 0 || len(rc.ResponseHeadersToRemove) > 0 {
		ft.markByName("response_headers_to_add")
		ft.markByName("response_headers_to_remove")
		out.ResponseHeaders = l.liftHeaderMutations(rc.ResponseHeadersToAdd, rc.ResponseHeadersToRemove, "response_headers_to_add", protoPath)
	}

	if rc.ValidateClusters != nil {
		ft.markByName("validate_clusters")
		out.ValidateClusters = liftBoolPtr(rc.ValidateClusters)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftVirtualHost(vh *routev3.VirtualHost, protoPath string) *ir.VirtualHostSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(vh)
	out := &ir.VirtualHostSpec{}

	if vh.Name != "" {
		ft.markByName("name")
		out.Name = vh.Name
	}

	if len(vh.Domains) > 0 {
		ft.markByName("domains")
		out.Domains = append([]string(nil), vh.Domains...)
	}

	if len(vh.Routes) > 0 {
		ft.markByName("routes")
		for i, r := range vh.Routes {
			if r == nil {
				continue
			}
			out.Routes = append(out.Routes, l.liftRoute(r, joinIndexPath(protoPath, "routes", i)))
		}
	}

	if len(vh.RequestHeadersToAdd) > 0 || len(vh.RequestHeadersToRemove) > 0 {
		ft.markByName("request_headers_to_add")
		ft.markByName("request_headers_to_remove")
		out.RequestHeaders = l.liftHeaderMutations(vh.RequestHeadersToAdd, vh.RequestHeadersToRemove, "request_headers_to_add", protoPath)
	}

	if len(vh.ResponseHeadersToAdd) > 0 || len(vh.ResponseHeadersToRemove) > 0 {
		ft.markByName("response_headers_to_add")
		ft.markByName("response_headers_to_remove")
		out.ResponseHeaders = l.liftHeaderMutations(vh.ResponseHeadersToAdd, vh.ResponseHeadersToRemove, "response_headers_to_add", protoPath)
	}

	if vh.RetryPolicy != nil {
		ft.markByName("retry_policy")
		out.RetryPolicy = l.liftRetryPolicy(vh.RetryPolicy, joinProtoPath(protoPath, "retry_policy"))
	}

	if len(vh.TypedPerFilterConfig) > 0 && canLiftAnyMap(vh.TypedPerFilterConfig) {
		ft.markByName("typed_per_filter_config")
		out.TypedPerFilterConfig = l.liftTypedPerFilterConfigMap(vh.TypedPerFilterConfig, "typed_per_filter_config", protoPath)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftRoute(r *routev3.Route, protoPath string) *ir.RouteSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(r)
	out := &ir.RouteSpec{}

	if r.Name != "" {
		ft.markByName("name")
		out.Name = r.Name
	}

	if r.Match != nil {
		ft.markByName("match")
		out.Match = l.liftRouteMatch(r.Match, joinProtoPath(protoPath, "match"))
	}

	switch act := r.Action.(type) {
	case *routev3.Route_Route:
		if act.Route != nil {
			ft.markByName("route")
			out.ActionKind = ir.RouteActionForward
			out.Forward = l.liftForwardAction(act.Route, joinProtoPath(protoPath, "route"))
		}
	case *routev3.Route_Redirect:
		if act.Redirect != nil {
			ft.markByName("redirect")
			out.ActionKind = ir.RouteActionRedirect
			out.Redirect = l.liftRedirectAction(act.Redirect, joinProtoPath(protoPath, "redirect"))
		}
	case *routev3.Route_DirectResponse:
		if act.DirectResponse != nil {
			ft.markByName("direct_response")
			out.ActionKind = ir.RouteActionDirectResponse
			out.DirectResponse = l.liftDirectResponseAction(act.DirectResponse, joinProtoPath(protoPath, "direct_response"))
		}
	}

	if len(r.RequestHeadersToAdd) > 0 || len(r.RequestHeadersToRemove) > 0 {
		ft.markByName("request_headers_to_add")
		ft.markByName("request_headers_to_remove")
		out.RequestHeaders = l.liftHeaderMutations(r.RequestHeadersToAdd, r.RequestHeadersToRemove, "request_headers_to_add", protoPath)
	}

	if len(r.ResponseHeadersToAdd) > 0 || len(r.ResponseHeadersToRemove) > 0 {
		ft.markByName("response_headers_to_add")
		ft.markByName("response_headers_to_remove")
		out.ResponseHeaders = l.liftHeaderMutations(r.ResponseHeadersToAdd, r.ResponseHeadersToRemove, "response_headers_to_add", protoPath)
	}

	if len(r.TypedPerFilterConfig) > 0 && canLiftAnyMap(r.TypedPerFilterConfig) {
		ft.markByName("typed_per_filter_config")
		out.TypedPerFilterConfig = l.liftTypedPerFilterConfigMap(r.TypedPerFilterConfig, "typed_per_filter_config", protoPath)
	}

	if r.Metadata != nil {
		if mdObj, ok := tryLiftSimpleCoreMetadata(r.Metadata); ok {
			ft.markByName("metadata")
			out.Metadata = mdObj
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftRouteMatch(m *routev3.RouteMatch, protoPath string) *ir.RouteMatchSpec {
	ft := newFieldTracker(m)
	out := &ir.RouteMatchSpec{}

	switch ps := m.PathSpecifier.(type) {
	case *routev3.RouteMatch_Prefix:
		ft.markByName("prefix")
		out.PathKind = ir.PathMatchPrefix
		out.PathValue = ps.Prefix
	case *routev3.RouteMatch_Path:
		ft.markByName("path")
		out.PathKind = ir.PathMatchExact
		out.PathValue = ps.Path
	case *routev3.RouteMatch_SafeRegex:
		if ps.SafeRegex != nil {
			// Only use Tier-1 regex shorthand when solely regex string is set (no google_re2 engine config or unknown fields).
			srFT := newFieldTracker(ps.SafeRegex)
			srFT.markByName("regex")
			if !srFT.hasUnconsumedFields() && !srFT.hasUnknownBytes() {
				ft.markByName("safe_regex")
				out.PathKind = ir.PathMatchSafeRegex
				out.PathValue = ps.SafeRegex.Regex
			}
		}
	case *routev3.RouteMatch_PathSeparatedPrefix:
		ft.markByName("path_separated_prefix")
		out.PathKind = ir.PathMatchPathSeparatedPrefix
		out.PathValue = ps.PathSeparatedPrefix
	case *routev3.RouteMatch_ConnectMatcher_:
		if ps.ConnectMatcher != nil {
			ft.markByName("connect_matcher")
			out.PathKind = ir.PathMatchConnectMatcher
			cmFT := newFieldTracker(ps.ConnectMatcher)
			cmSpec := &ir.EmptySpec{}
			cmFT.finalize(l, &cmSpec.Passthrough, joinProtoPath(protoPath, "connect_matcher"))
			out.ConnectMatcher = cmSpec
		}
	}

	if m.CaseSensitive != nil {
		ft.markByName("case_sensitive")
		out.CaseSensitive = liftBoolPtr(m.CaseSensitive)
	}

	if len(m.Headers) > 0 {
		ft.markByName("headers")
		for i, hm := range m.Headers {
			if hm == nil {
				continue
			}
			out.Headers = append(out.Headers, l.liftTypedMessage(hm.ProtoReflect(), "", joinIndexPath(protoPath, "headers", i)))
		}
	}

	if len(m.QueryParameters) > 0 {
		ft.markByName("query_parameters")
		for i, qp := range m.QueryParameters {
			if qp == nil {
				continue
			}
			out.QueryParams = append(out.QueryParams, l.liftTypedMessage(qp.ProtoReflect(), "", joinIndexPath(protoPath, "query_parameters", i)))
		}
	}

	if m.Grpc != nil {
		ft.markByName("grpc")
		grpcFT := newFieldTracker(m.Grpc)
		grpcSpec := &ir.EmptySpec{}
		grpcFT.finalize(l, &grpcSpec.Passthrough, joinProtoPath(protoPath, "grpc"))
		out.Grpc = grpcSpec
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftForwardAction(ra *routev3.RouteAction, protoPath string) *ir.ForwardActionSpec {
	ft := newFieldTracker(ra)
	out := &ir.ForwardActionSpec{}

	switch cs := ra.ClusterSpecifier.(type) {
	case *routev3.RouteAction_Cluster:
		ft.markByName("cluster")
		out.Cluster = cs.Cluster
	case *routev3.RouteAction_ClusterHeader:
		ft.markByName("cluster_header")
		out.ClusterHeader = cs.ClusterHeader
	case *routev3.RouteAction_WeightedClusters:
		if cs.WeightedClusters != nil && len(cs.WeightedClusters.ProtoReflect().GetUnknown()) == 0 {
			wcFT := newFieldTracker(cs.WeightedClusters)
			wcFT.markByName("clusters")
			if !wcFT.hasUnconsumedFields() && len(cs.WeightedClusters.Clusters) > 0 {
				ft.markByName("weighted_clusters")
				wcBase := joinProtoPath(protoPath, "weighted_clusters")
				for i, cw := range cs.WeightedClusters.Clusters {
					if cw == nil {
						continue
					}
					out.WeightedClusters = append(out.WeightedClusters, l.liftRouteWeightedCluster(cw, joinIndexPath(wcBase, "clusters", i)))
				}
			}
		}
	}

	if ra.PrefixRewrite != "" {
		ft.markByName("prefix_rewrite")
		out.PrefixRewrite = ra.PrefixRewrite
	}

	if hr, ok := ra.HostRewriteSpecifier.(*routev3.RouteAction_HostRewriteLiteral); ok {
		ft.markByName("host_rewrite_literal")
		out.HostRewriteLiteral = hr.HostRewriteLiteral
	}

	if ra.Timeout != nil {
		ft.markByName("timeout")
		out.Timeout = l.liftDuration(ra.Timeout, joinProtoPath(protoPath, "timeout"))
	}

	if ra.IdleTimeout != nil {
		ft.markByName("idle_timeout")
		out.IdleTimeout = l.liftDuration(ra.IdleTimeout, joinProtoPath(protoPath, "idle_timeout"))
	}

	if ra.RetryPolicy != nil {
		ft.markByName("retry_policy")
		out.RetryPolicy = l.liftRetryPolicy(ra.RetryPolicy, joinProtoPath(protoPath, "retry_policy"))
	}

	if ra.Priority != 0 {
		ft.markByName("priority")
		name, _ := enumValueNameOrOpen(ra.Priority.Descriptor(), protoreflect.EnumNumber(ra.Priority))
		out.Priority = name
	}

	if len(ra.UpgradeConfigs) > 0 {
		ft.markByName("upgrade_configs")
		for i, uc := range ra.UpgradeConfigs {
			if uc == nil {
				continue
			}
			out.UpgradeConfigs = append(out.UpgradeConfigs, l.liftRouteUpgradeConfig(uc, joinIndexPath(protoPath, "upgrade_configs", i)))
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftRouteUpgradeConfig(uc *routev3.RouteAction_UpgradeConfig, protoPath string) *ir.RouteUpgradeConfigSpec {
	ft := newFieldTracker(uc)
	out := &ir.RouteUpgradeConfigSpec{}

	if uc.UpgradeType != "" {
		ft.markByName("upgrade_type")
		out.UpgradeType = uc.UpgradeType
	}
	if uc.Enabled != nil {
		ft.markByName("enabled")
		out.Enabled = liftBoolPtr(uc.Enabled)
	}
	if uc.ConnectConfig != nil {
		ft.markByName("connect_config")
		ccFT := newFieldTracker(uc.ConnectConfig)
		ccSpec := &ir.EmptySpec{}
		ccFT.finalize(l, &ccSpec.Passthrough, joinProtoPath(protoPath, "connect_config"))
		out.ConnectConfig = ccSpec
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftRouteWeightedCluster(cw *routev3.WeightedCluster_ClusterWeight, protoPath string) *ir.WeightedClusterSpec {
	ft := newFieldTracker(cw)
	out := &ir.WeightedClusterSpec{}

	if cw.Name != "" {
		ft.markByName("name")
		out.Name = cw.Name
	}
	if cw.Weight != nil {
		ft.markByName("weight")
		out.Weight = liftUint32Ptr(cw.Weight)
	}
	if len(cw.RequestHeadersToAdd) > 0 || len(cw.RequestHeadersToRemove) > 0 {
		ft.markByName("request_headers_to_add")
		ft.markByName("request_headers_to_remove")
		out.RequestHeaders = l.liftHeaderMutations(cw.RequestHeadersToAdd, cw.RequestHeadersToRemove, "request_headers_to_add", protoPath)
	}
	if len(cw.ResponseHeadersToAdd) > 0 || len(cw.ResponseHeadersToRemove) > 0 {
		ft.markByName("response_headers_to_add")
		ft.markByName("response_headers_to_remove")
		out.ResponseHeaders = l.liftHeaderMutations(cw.ResponseHeadersToAdd, cw.ResponseHeadersToRemove, "response_headers_to_add", protoPath)
	}
	if len(cw.TypedPerFilterConfig) > 0 && canLiftAnyMap(cw.TypedPerFilterConfig) {
		ft.markByName("typed_per_filter_config")
		out.TypedPerFilterConfig = l.liftTypedPerFilterConfigMap(cw.TypedPerFilterConfig, "typed_per_filter_config", protoPath)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftRedirectAction(ra *routev3.RedirectAction, protoPath string) *ir.RedirectActionSpec {
	ft := newFieldTracker(ra)
	out := &ir.RedirectActionSpec{}

	if ra.HostRedirect != "" {
		ft.markByName("host_redirect")
		out.HostRedirect = ra.HostRedirect
	}

	switch pr := ra.PathRewriteSpecifier.(type) {
	case *routev3.RedirectAction_PathRedirect:
		ft.markByName("path_redirect")
		out.PathRedirect = pr.PathRedirect
	case *routev3.RedirectAction_PrefixRewrite:
		ft.markByName("prefix_rewrite")
		out.PrefixRewrite = pr.PrefixRewrite
	}

	switch sr := ra.SchemeRewriteSpecifier.(type) {
	case *routev3.RedirectAction_HttpsRedirect:
		ft.markByName("https_redirect")
		v := sr.HttpsRedirect
		out.HttpsRedirect = &v
	case *routev3.RedirectAction_SchemeRedirect:
		ft.markByName("scheme_redirect")
		out.SchemeRedirect = sr.SchemeRedirect
	}

	if ra.PortRedirect != 0 {
		ft.markByName("port_redirect")
		out.PortRedirect = ra.PortRedirect
	}

	if ra.ResponseCode != routev3.RedirectAction_MOVED_PERMANENTLY {
		ft.markByName("response_code")
		name, _ := enumValueNameOrOpen(ra.ResponseCode.Descriptor(), protoreflect.EnumNumber(ra.ResponseCode))
		out.ResponseCode = name
	}

	if ra.StripQuery {
		ft.markByName("strip_query")
		out.StripQuery = true
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftDirectResponseAction(dr *routev3.DirectResponseAction, protoPath string) *ir.DirectResponseSpec {
	ft := newFieldTracker(dr)
	out := &ir.DirectResponseSpec{}

	if dr.Status != 0 {
		ft.markByName("status")
		out.Status = dr.Status
	}
	if dr.Body != nil {
		ft.markByName("body")
		out.Body = l.liftDataSource(dr.Body, joinProtoPath(protoPath, "body"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}
