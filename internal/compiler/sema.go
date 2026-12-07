package compiler

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
)

type routingRole uint8

const (
	roleUnknown routingRole = iota
	roleBootstrap
	roleListener
	roleRouteConfig
	roleCluster
	roleEndpoints
	roleSecret
	roleCustom
)

func (r routingRole) String() string {
	switch r {
	case roleBootstrap:
		return "bootstrap"
	case roleListener:
		return "listener"
	case roleRouteConfig:
		return "route_config"
	case roleCluster:
		return "cluster"
	case roleEndpoints:
		return "endpoints"
	case roleSecret:
		return "secret"
	case roleCustom:
		return "typed"
	default:
		return "unknown"
	}
}

const (
	fullNameBootstrap   = "envoy.config.bootstrap.v3.Bootstrap"
	fullNameListener    = "envoy.config.listener.v3.Listener"
	fullNameRouteConfig = "envoy.config.route.v3.RouteConfiguration"
	fullNameCluster     = "envoy.config.cluster.v3.Cluster"
	fullNameEndpoints   = "envoy.config.endpoint.v3.ClusterLoadAssignment"
	fullNameSecret      = "envoy.extensions.transport_sockets.tls.v3.Secret"
)

type resolvedResource struct {
	node     *ir.ResourceNode
	role     routingRole
	fullName string
	name     string
	skip     bool // true when incompatible with target format or failed descriptor lookup
}

type semaResult struct {
	resources     []resolvedResource
	typedBootNode *ir.ResourceNode // non-nil when top-level typed Bootstrap is used instead of doc.Bootstrap
	hasDynamicCDS bool
}

func runSema(ctx context.Context, doc *ir.IRDocument, opts CompileOptions, dc *diagCollector) (*semaResult, bool) {
	// 1. Validate target output WireFormat (E3013 halts compilation).
	if !opts.Format.IsOutputCapable() {
		dc.errf(
			CodeUnsupportedFormat,
			doc.Span,
			"",
			"supported output formats: bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, xds-snapshot-json",
			"unsupported or decode-only output format %q",
			opts.Format,
		)
		return nil, false
	}

	reg := opts.Registry
	res := &semaResult{
		resources: make([]resolvedResource, 0, len(doc.Resources)),
	}

	isBootstrapFmt := opts.Format == schema.FormatBootstrapYAML || opts.Format == schema.FormatBootstrapJSON
	isSnapshotFmt := opts.Format == schema.FormatXDSSnapshotYAML || opts.Format == schema.FormatXDSSnapshotJSON

	// Track already-reported duplicate spans so we never double-report E3001/E3002 from Pass 1.
	reportedSpanCode := make(map[string]bool, len(dc.diags))
	for _, d := range dc.diags {
		if d.Code == CodeDupBootstrap || d.Code == CodeDupResource {
			reportedSpanCode[spanCodeKey(d.Code, d.Span)] = true
		}
	}

	var bootstrapSpan diag.Span
	hasBootstrap := doc.Bootstrap != nil
	if hasBootstrap {
		bootstrapSpan = doc.Bootstrap.Span
	}

	type dupKey struct {
		role     routingRole
		fullName string
		name     string
	}
	seenNamed := make(map[dupKey]diag.Span)

	// 2. Resolve effective routing role for every top-level resource and validate format matrix.
	for _, rn := range doc.Resources {
		if err := ctx.Err(); err != nil {
			return res, false
		}
		if rn == nil {
			continue
		}
		rr := resolvedResource{
			node: rn,
			name: rn.Name,
		}

		switch rn.Kind {
		case ir.KindListener:
			rr.role = roleListener
			rr.fullName = fullNameListener
		case ir.KindRouteConfig:
			rr.role = roleRouteConfig
			rr.fullName = fullNameRouteConfig
		case ir.KindCluster:
			rr.role = roleCluster
			rr.fullName = fullNameCluster
		case ir.KindEndpoints:
			rr.role = roleEndpoints
			rr.fullName = fullNameEndpoints
		case ir.KindSecret:
			rr.role = roleSecret
			rr.fullName = fullNameSecret
		case ir.KindTypedResource:
			tm, ok := rn.Spec.(*ir.TypedMessage)
			if !ok || tm == nil {
				dc.errf(CodeTypeMismatch, rn.Span, "", "", "typed resource missing *ir.TypedMessage spec")
				rr.skip = true
				res.resources = append(res.resources, rr)
				continue
			}
			normURL := reg.NormalizeTypeURL(tm.TypeURL)
			mt, found := reg.FindMessageByURL(normURL)
			if !found {
				dc.errf(
					CodeUnregisteredType,
					tm.Span,
					"",
					"supply --descriptor-set defining this message type or use an any escape block",
					"unregistered protobuf type %q in top-level typed block",
					tm.TypeURL,
				)
				rr.skip = true
				res.resources = append(res.resources, rr)
				continue
			}
			fn := string(mt.Descriptor().FullName())
			rr.fullName = fn
			if rr.name == "" {
				rr.name = extractTypedName(tm)
			}
			switch fn {
			case fullNameBootstrap:
				rr.role = roleBootstrap
			case fullNameListener:
				rr.role = roleListener
			case fullNameRouteConfig:
				rr.role = roleRouteConfig
			case fullNameCluster:
				rr.role = roleCluster
			case fullNameEndpoints:
				rr.role = roleEndpoints
			case fullNameSecret:
				rr.role = roleSecret
			default:
				rr.role = roleCustom
			}
		default:
			dc.errf(CodeUnknownConstruct, rn.Span, "", "", "unknown resource kind %q", rn.Kind)
			rr.skip = true
			res.resources = append(res.resources, rr)
			continue
		}

		// Re-check duplicate bootstrap across Tier-1 bootstrap and top-level typed Bootstrap.
		if rr.role == roleBootstrap {
			if hasBootstrap {
				if !reportedSpanCode[spanCodeKey(CodeDupBootstrap, rn.Span)] {
					dc.errf(
						CodeDupBootstrap,
						rn.Span,
						"",
						"first bootstrap declared at "+formatSpanLocation(bootstrapSpan),
						"duplicate bootstrap resource",
					)
				}
				rr.skip = true
			} else {
				hasBootstrap = true
				bootstrapSpan = rn.Span
				res.typedBootNode = rn
			}
		} else if rr.name != "" {
			// Re-check duplicate non-empty (role, name) across mixed Tier-1 & typed blocks.
			k := dupKey{role: rr.role, name: rr.name}
			if rr.role == roleCustom {
				k.fullName = rr.fullName
			}
			if prev, dup := seenNamed[k]; dup {
				if !reportedSpanCode[spanCodeKey(CodeDupResource, rn.Span)] {
					dc.errf(
						CodeDupResource,
						rn.Span,
						"",
						"previous definition at "+formatSpanLocation(prev),
						"duplicate %s resource %q",
						rr.role.String(), rr.name,
					)
				}
			} else {
				seenNamed[k] = rn.Span
			}
		}

		// Target format compatibility matrix.
		if isBootstrapFmt {
			switch rr.role {
			case roleRouteConfig, roleEndpoints:
				dc.errf(
					CodeFormatIncompatible,
					rn.Span,
					"",
					fmt.Sprintf("inline %s inside its parent resource or compile with --format xds-snapshot-yaml or resource-yaml", rr.role.String()),
					"top-level %s %q is not valid in %s output",
					rr.role.String(), rr.name, opts.Format,
				)
				rr.skip = true
			case roleCustom:
				dc.errf(
					CodeFormatIncompatible,
					rn.Span,
					"",
					"compile standalone custom typed resources with --format resource-yaml or resource-json",
					"top-level typed resource %q is not a valid Bootstrap static_resources entry for %s",
					rr.fullName, opts.Format,
				)
				rr.skip = true
			}
		} else if isSnapshotFmt {
			switch rr.role {
			case roleBootstrap:
				dc.warnf(
					CodeWarnBootstrapIgnored,
					rn.Span,
					"",
					"use --format bootstrap-yaml or resource-yaml to include bootstrap configuration",
					"top-level bootstrap block ignored when compiling to %s",
					opts.Format,
				)
				rr.skip = true
			case roleCustom:
				dc.errf(
					CodeFormatIncompatible,
					rn.Span,
					"",
					"xds-snapshot formats only accept Listener, RouteConfiguration, Cluster, ClusterLoadAssignment, and Secret; use --format resource-yaml",
					"top-level typed resource %q is not a standard xDS snapshot collection for %s",
					rr.fullName, opts.Format,
				)
				rr.skip = true
			}
		}

		res.resources = append(res.resources, rr)
	}

	// Warn if doc.Bootstrap is present in xds-snapshot-* format.
	if isSnapshotFmt && doc.Bootstrap != nil {
		dc.warnf(
			CodeWarnBootstrapIgnored,
			doc.Bootstrap.Span,
			"",
			"use --format bootstrap-yaml or resource-yaml to include bootstrap configuration",
			"top-level bootstrap block ignored when compiling to %s",
			opts.Format,
		)
	}

	// 3. Build symbol tables for cross-reference validation.
	declaredClusters := make(map[string]bool)
	declaredRoutes := make(map[string]bool)
	declaredEndpoints := make(map[string]bool)
	declaredSecrets := make(map[string]bool)

	for _, rr := range res.resources {
		if rr.skip {
			continue
		}
		switch rr.role {
		case roleCluster:
			if rr.name != "" {
				declaredClusters[rr.name] = true
			}
		case roleRouteConfig:
			if rr.name != "" {
				declaredRoutes[rr.name] = true
			}
		case roleEndpoints:
			if rr.name != "" {
				declaredEndpoints[rr.name] = true
			}
		case roleSecret:
			if rr.name != "" {
				declaredSecrets[rr.name] = true
			}
		}
	}

	// Also harvest statically declared clusters from bootstrap.raw.static_resources.clusters
	// or a top-level typed Bootstrap, and check for dynamic_resources.cds_config.
	if doc.Bootstrap != nil {
		if doc.Bootstrap.DynamicResources != nil && doc.Bootstrap.DynamicResources.CDSConfig != nil {
			res.hasDynamicCDS = true
		}
		harvestBootstrapRaw(doc.Bootstrap.Passthrough.ExtraFields, declaredClusters, &res.hasDynamicCDS)
		harvestBootstrapRaw(doc.Bootstrap.Passthrough.RawFields, declaredClusters, &res.hasDynamicCDS)
	}
	if res.typedBootNode != nil {
		if tm, ok := res.typedBootNode.Spec.(*ir.TypedMessage); ok && tm != nil {
			harvestBootstrapRaw(tm.Fields, declaredClusters, &res.hasDynamicCDS)
			harvestBootstrapRaw(tm.Passthrough.ExtraFields, declaredClusters, &res.hasDynamicCDS)
			harvestBootstrapRaw(tm.Passthrough.RawFields, declaredClusters, &res.hasDynamicCDS)
		}
	}

	clusterList := make([]string, 0, len(declaredClusters))
	for name := range declaredClusters {
		clusterList = append(clusterList, name)
	}
	sort.Strings(clusterList)

	routeList := make([]string, 0, len(declaredRoutes))
	for name := range declaredRoutes {
		routeList = append(routeList, name)
	}
	sort.Strings(routeList)

	endpointList := make([]string, 0, len(declaredEndpoints))
	for name := range declaredEndpoints {
		endpointList = append(endpointList, name)
	}
	sort.Strings(endpointList)

	secretList := make([]string, 0, len(declaredSecrets))
	for name := range declaredSecrets {
		secretList = append(secretList, name)
	}
	sort.Strings(secretList)

	sc := &semaChecker{
		dc:                dc,
		opts:              opts,
		isBootstrapFmt:    isBootstrapFmt,
		isSnapshotFmt:     isSnapshotFmt,
		hasDynamicCDS:     res.hasDynamicCDS,
		declaredClusters:  declaredClusters,
		declaredRoutes:    declaredRoutes,
		declaredEndpoints: declaredEndpoints,
		declaredSecrets:   declaredSecrets,
		clusterList:       clusterList,
		routeList:         routeList,
		endpointList:      endpointList,
		secretList:        secretList,
	}

	// 4. Validate Bootstrap and every Tier-1 resource spec.
	if doc.Bootstrap != nil {
		sc.checkBootstrap(doc.Bootstrap)
	}
	for _, rr := range res.resources {
		if err := ctx.Err(); err != nil {
			return res, false
		}
		if rr.skip {
			continue
		}
		switch spec := rr.node.Spec.(type) {
		case *ir.ListenerSpec:
			sc.checkListener(spec)
		case *ir.RouteConfigSpec:
			sc.checkRouteConfig(spec)
		case *ir.ClusterSpec:
			sc.checkCluster(spec, rr.name)
		case *ir.EndpointsSpec:
			sc.checkEndpoints(spec)
		case *ir.SecretSpec:
			sc.checkSecret(spec)
		case *ir.TypedMessage:
			sc.checkTypedDurations(spec)
		}
	}

	return res, true
}

func spanCodeKey(code string, sp diag.Span) string {
	return fmt.Sprintf("%s|%s|%d|%d", code, sp.File, sp.Start.Offset, sp.End.Offset)
}

func harvestBootstrapRaw(entries []ir.FieldEntry, clusters map[string]bool, hasDynamicCDS *bool) {
	for _, fe := range entries {
		switch fe.Name {
		case "dynamic_resources":
			if ov, ok := fe.Value.(*ir.ObjectValue); ok {
				for _, sub := range ov.Entries {
					if sub.Name == "cds_config" {
						*hasDynamicCDS = true
					}
				}
			}
		case "static_resources":
			if ov, ok := fe.Value.(*ir.ObjectValue); ok {
				for _, sub := range ov.Entries {
					if sub.Name == "clusters" {
						if lv, ok := sub.Value.(*ir.ListValue); ok {
							for _, el := range lv.Elements {
								if cov, ok := el.(*ir.ObjectValue); ok {
									for _, cf := range cov.Entries {
										if cf.Name == "name" {
											if sv, ok := cf.Value.(*ir.StringValue); ok && sv.Val != "" {
												clusters[sv.Val] = true
											}
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}
}

type semaChecker struct {
	dc                *diagCollector
	opts              CompileOptions
	isBootstrapFmt    bool
	isSnapshotFmt     bool
	hasDynamicCDS     bool
	declaredClusters  map[string]bool
	declaredRoutes    map[string]bool
	declaredEndpoints map[string]bool
	declaredSecrets   map[string]bool
	clusterList       []string
	routeList         []string
	endpointList      []string
	secretList        []string
}

func hasRawField(pt ir.Passthrough, name string) bool {
	for _, fe := range pt.ExtraFields {
		if fe.Name == name {
			return true
		}
	}
	for _, fe := range pt.RawFields {
		if fe.Name == name {
			return true
		}
	}
	return false
}

func (s *semaChecker) checkClusterRef(name string, span diag.Span) {
	if name == "" {
		return
	}
	if s.declaredClusters[name] {
		return
	}
	if s.hasDynamicCDS {
		s.dc.infof(
			CodeInfoDynamicCDS,
			span,
			"",
			"",
			"cluster %q not declared statically; expected via dynamic_resources.cds_config",
			name,
		)
		return
	}
	hint := ""
	if similar := suggestSimilar(name, s.clusterList, 2); len(similar) > 0 {
		hint = fmt.Sprintf("did you mean %s?", strings.Join(similar, ", "))
	} else if len(s.clusterList) > 0 {
		hint = fmt.Sprintf("declared clusters: %s", strings.Join(s.clusterList, ", "))
	}
	s.dc.warnf(
		CodeWarnUnresolvedRef,
		span,
		"",
		hint,
		"unresolved cluster reference %q",
		name,
	)
}

func (s *semaChecker) checkRouteRef(name string, span diag.Span) {
	if !s.isSnapshotFmt || name == "" || s.declaredRoutes[name] {
		return
	}
	hint := ""
	if similar := suggestSimilar(name, s.routeList, 2); len(similar) > 0 {
		hint = fmt.Sprintf("did you mean %s?", strings.Join(similar, ", "))
	}
	s.dc.warnf(CodeWarnUnresolvedRef, span, "", hint, "unresolved route_config reference %q", name)
}

func (s *semaChecker) checkEndpointRef(name string, span diag.Span) {
	if !s.isSnapshotFmt || name == "" || s.declaredEndpoints[name] {
		return
	}
	hint := ""
	if similar := suggestSimilar(name, s.endpointList, 2); len(similar) > 0 {
		hint = fmt.Sprintf("did you mean %s?", strings.Join(similar, ", "))
	}
	s.dc.warnf(CodeWarnUnresolvedRef, span, "", hint, "unresolved endpoints reference %q", name)
}

func (s *semaChecker) checkSecretRef(ref *ir.SDSRefValue) {
	if ref == nil {
		return
	}
	if !s.isSnapshotFmt || ref.Name == "" || s.declaredSecrets[ref.Name] {
		return
	}
	hint := ""
	if similar := suggestSimilar(ref.Name, s.secretList, 2); len(similar) > 0 {
		hint = fmt.Sprintf("did you mean %s?", strings.Join(similar, ", "))
	}
	s.dc.warnf(CodeWarnUnresolvedRef, ref.Span, "", hint, "unresolved secret reference %q", ref.Name)
}

func (s *semaChecker) checkDuration(d *ir.DurationValue, fallbackSpan diag.Span, fieldName string, requireNonNegative bool) {
	if d == nil {
		return
	}
	sp := d.Span
	if sp.IsZero() {
		sp = fallbackSpan
	}
	if d.Seconds < minProtoDurationSec || d.Seconds > maxProtoDurationSec || d.Nanos < -999999999 || d.Nanos > 999999999 || (d.Seconds > 0 && d.Nanos < 0) || (d.Seconds < 0 && d.Nanos > 0) {
		s.dc.errf(CodeRangeOverflow, sp, "", "google.protobuf.Duration must lie within [-315576000000s, +315576000000s]", "duration %q out of range", fieldName)
		return
	}
	if requireNonNegative && (d.Seconds < 0 || d.Nanos < 0) {
		s.dc.errf(CodeRangeOverflow, sp, "", "specify a non-negative duration", "negative duration not allowed for %q", fieldName)
	}
}

func (s *semaChecker) checkAddress(a *ir.AddressSpec) {
	if a == nil {
		return
	}
	if a.Kind == ir.AddressSocket {
		if a.HasPort && a.Port > 65535 {
			s.dc.errf(CodeRangeOverflow, a.Span, "", "port must be in [0, 65535]", "port %d out of range", a.Port)
		}
		if a.HasPort && a.NamedPort != "" {
			s.dc.errf(CodeOneofConflict, a.Span, "", "specify either port or named_port, not both", "conflicting port and named_port in address")
		}
	}
}

func (s *semaChecker) checkBootstrap(b *ir.BootstrapNode) {
	if b.Admin != nil {
		s.checkAddress(b.Admin.Address)
		for _, al := range b.Admin.AccessLogs {
			s.checkAccessLog(al)
		}
	}
	if b.DynamicResources != nil {
		s.checkTypedClusterRefs(b.DynamicResources.LDSConfig)
		s.checkTypedClusterRefs(b.DynamicResources.CDSConfig)
		s.checkTypedClusterRefs(b.DynamicResources.ADSConfig)
	}
}

func (s *semaChecker) checkListener(ls *ir.ListenerSpec) {
	if ls.Address == nil &&
		ls.InternalListener == nil &&
		!hasRawField(ls.Passthrough, "address") &&
		!hasRawField(ls.Passthrough, "internal_listener") &&
		!hasRawField(ls.Passthrough, "api_listener") {
		s.dc.errf(CodeMissingRequired, ls.Span, "", "add address = \"0.0.0.0:8080\" or an address { ... } block", "listener is missing required attribute \"address\"")
	}
	s.checkAddress(ls.Address)
	for _, add := range ls.AdditionalAddresses {
		s.checkAddress(add)
	}
	s.checkDuration(ls.ListenerFiltersTimeout, ls.Span, "listener_filters_timeout", true)
	for _, al := range ls.AccessLogs {
		s.checkAccessLog(al)
	}
	for _, fc := range ls.FilterChains {
		s.checkFilterChain(fc)
	}
	if ls.DefaultFilterChain != nil {
		s.checkFilterChain(ls.DefaultFilterChain)
	}
}

func (s *semaChecker) checkFilterChain(fc *ir.FilterChainSpec) {
	if fc == nil {
		return
	}
	if fc.Match != nil {
		if fc.Match.DestinationPort != nil && *fc.Match.DestinationPort > 65535 {
			s.dc.errf(CodeRangeOverflow, fc.Match.Span, "", "port must be in [0, 65535]", "destination_port %d out of range", *fc.Match.DestinationPort)
		}
		for _, p := range fc.Match.SourcePorts {
			if p > 65535 {
				s.dc.errf(CodeRangeOverflow, fc.Match.Span, "", "port must be in [0, 65535]", "source_port %d out of range", p)
			}
		}
	}
	s.checkTransportSocket(fc.TransportSocket)
	for _, nf := range fc.Filters {
		if nf == nil {
			continue
		}
		switch nf.Kind {
		case ir.NetworkFilterHCM:
			if nf.HCM != nil {
				s.checkHCM(nf.HCM)
			}
		case ir.NetworkFilterTcpProxy:
			if nf.TcpProxy != nil {
				s.checkTcpProxy(nf.TcpProxy)
			}
		case ir.NetworkFilterGeneric:
			s.checkTypedDurations(nf.Typed)
		}
	}
}

func (s *semaChecker) checkTransportSocket(ts *ir.TransportSocketSpec) {
	if ts == nil {
		return
	}
	variants := 0
	if ts.TLS != nil {
		variants++
	}
	if ts.Typed != nil {
		variants++
	}
	if ts.Raw != nil {
		variants++
	}
	if variants > 1 {
		s.dc.errf(CodeOneofConflict, ts.Span, "", "", "transport_socket cannot combine tls, typed, and raw configs")
	}
	if ts.TLS != nil {
		valVariants := 0
		if ts.TLS.Validation != nil {
			valVariants++
		}
		if ts.TLS.ValidationSDS != nil {
			valVariants++
		}
		if ts.TLS.CombinedValidation != nil {
			valVariants++
		}
		if valVariants > 1 {
			s.dc.errf(CodeOneofConflict, ts.TLS.Span, "", "specify at most one of validation {}, validation_sds, or combined_validation_context {}", "conflicting TLS validation contexts")
		}
		for _, ref := range ts.TLS.CertificateSDS {
			s.checkSecretRef(ref)
		}
		if ts.TLS.ValidationSDS != nil {
			s.checkSecretRef(ts.TLS.ValidationSDS)
		}
		if ts.TLS.CombinedValidation != nil && ts.TLS.CombinedValidation.ValidationSDS != nil {
			s.checkSecretRef(ts.TLS.CombinedValidation.ValidationSDS)
		}
	}
	s.checkTypedDurations(ts.Typed)
}

func (s *semaChecker) checkHCM(h *ir.HttpConnectionManagerSpec) {
	if h.StatPrefix == "" && !hasRawField(h.Passthrough, "stat_prefix") {
		s.dc.errf(CodeMissingRequired, h.Span, "", "add stat_prefix = \"ingress_http\"", "http_connection_manager is missing required attribute \"stat_prefix\"")
	}
	if h.RouteConfig != nil && h.RDS != nil {
		s.dc.errf(CodeOneofConflict, h.Span, "", "specify either inline route_config {} or rds {}, not both", "http_connection_manager cannot set both route_config and rds")
	}
	if h.RouteConfig != nil {
		s.checkRouteConfig(h.RouteConfig)
	}
	if h.RDS != nil {
		if s.isBootstrapFmt && h.RDS.ConfigSource == nil && !hasRawField(h.RDS.Passthrough, "config_source") {
			s.dc.errf(CodeMissingRequired, h.RDS.Span, "", "add a config_source { ... } block inside rds {}", "rds block in bootstrap mode is missing required config_source")
		}
		s.checkRouteRef(h.RDS.RouteConfigName, h.RDS.Span)
		s.checkTypedClusterRefs(h.RDS.ConfigSource)
	}
	s.checkDuration(h.StreamIdleTimeout, h.Span, "stream_idle_timeout", true)
	s.checkDuration(h.RequestTimeout, h.Span, "request_timeout", true)
	s.checkDuration(h.RequestHeadersTimeout, h.Span, "request_headers_timeout", true)
	s.checkDuration(h.DrainTimeout, h.Span, "drain_timeout", true)
	s.checkDuration(h.DelayedCloseTimeout, h.Span, "delayed_close_timeout", true)

	for _, al := range h.AccessLogs {
		s.checkAccessLog(al)
	}
	if h.Tracing != nil && h.Tracing.Provider != nil && h.Tracing.Provider.Typed != nil {
		s.checkTypedClusterRefs(h.Tracing.Provider.Typed)
		s.checkTypedDurations(h.Tracing.Provider.Typed)
	}

	// Check duplicate HTTP filter names & router position (W3002), plus nested cluster refs.
	seenFilterNames := make(map[string]diag.Span)
	for i, hf := range h.HttpFilters {
		if hf == nil {
			continue
		}
		effectiveName := hf.FilterName
		if effectiveName == "" && hf.ShortName != "" {
			if typeURL, ok := s.opts.Registry.TypeURLForShortName(hf.ShortName); ok {
				if canon, ok := s.opts.Registry.CanonicalFilterName(typeURL); ok {
					effectiveName = canon
				}
			}
		}
		if effectiveName != "" {
			if prev, dup := seenFilterNames[effectiveName]; dup {
				s.dc.warnf(
					CodeWarnDuplicateOrOrder,
					hf.Span,
					"",
					"previous filter declared at "+formatSpanLocation(prev),
					"duplicate HTTP filter name %q in http_connection_manager",
					effectiveName,
				)
			} else {
				seenFilterNames[effectiveName] = hf.Span
			}
		}
		isRouter := hf.ShortName == "router" || effectiveName == "envoy.filters.http.router" ||
			(hf.Typed != nil && extractProtoFullName(hf.Typed.TypeURL) == "envoy.extensions.filters.http.router.v3.Router")
		if isRouter && i < len(h.HttpFilters)-1 {
			s.dc.warnf(
				CodeWarnDuplicateOrOrder,
				hf.Span,
				"",
				"move the router filter to the end of http_filters",
				"terminal router HTTP filter appears before %d subsequent filter(s)",
				len(h.HttpFilters)-1-i,
			)
		}
		if hf.Typed != nil {
			s.checkTypedDurations(hf.Typed)
			if hf.ShortName == "ext_authz" || extractProtoFullName(hf.Typed.TypeURL) == "envoy.extensions.filters.http.ext_authz.v3.ExtAuthz" {
				s.checkTypedClusterRefs(hf.Typed)
			}
		}
	}
}

func (s *semaChecker) checkAccessLog(al *ir.AccessLogSpec) {
	if al == nil {
		return
	}
	if al.Typed != nil {
		s.checkTypedDurations(al.Typed)
		s.checkTypedClusterRefs(al.Typed)
	}
}

func (s *semaChecker) checkTcpProxy(tp *ir.TcpProxySpec) {
	if tp.StatPrefix == "" && !hasRawField(tp.Passthrough, "stat_prefix") {
		s.dc.errf(CodeMissingRequired, tp.Span, "", "add stat_prefix = \"tcp\"", "tcp_proxy is missing required attribute \"stat_prefix\"")
	}
	if tp.Cluster != "" && len(tp.WeightedClusters) > 0 {
		s.dc.errf(CodeOneofConflict, tp.Span, "", "specify either cluster or weighted_clusters, not both", "tcp_proxy cannot set both cluster and weighted_clusters")
	}
	if tp.Cluster != "" {
		s.checkClusterRef(tp.Cluster, tp.Span)
	}
	for _, wc := range tp.WeightedClusters {
		if wc != nil {
			s.checkClusterRef(wc.Name, wc.Span)
		}
	}
	s.checkDuration(tp.IdleTimeout, tp.Span, "idle_timeout", true)
	for _, al := range tp.AccessLogs {
		s.checkAccessLog(al)
	}
}

func (s *semaChecker) checkRouteConfig(rc *ir.RouteConfigSpec) {
	if rc == nil {
		return
	}
	seenVH := make(map[string]diag.Span)
	for _, vh := range rc.VirtualHosts {
		if vh == nil {
			continue
		}
		if vh.Name != "" {
			if prev, dup := seenVH[vh.Name]; dup {
				s.dc.warnf(
					CodeWarnDuplicateOrOrder,
					vh.Span,
					"",
					"previous virtual_host declared at "+formatSpanLocation(prev),
					"duplicate virtual_host name %q in route_config %q",
					vh.Name, rc.Name,
				)
			} else {
				seenVH[vh.Name] = vh.Span
			}
		}
		if vh.RetryPolicy != nil {
			s.checkDuration(vh.RetryPolicy.PerTryTimeout, vh.RetryPolicy.Span, "per_try_timeout", true)
		}
		for _, r := range vh.Routes {
			s.checkRoute(r)
		}
	}
}

func (s *semaChecker) checkRoute(r *ir.RouteSpec) {
	if r == nil {
		return
	}
	actions := 0
	if r.Forward != nil {
		actions++
	}
	if r.Redirect != nil {
		actions++
	}
	if r.DirectResponse != nil {
		actions++
	}
	if actions > 1 {
		s.dc.errf(CodeOneofConflict, r.Span, "", "specify at most one of forward, redirect, or direct_response", "route has multiple conflicting actions")
	}
	if r.Forward != nil {
		targets := 0
		if r.Forward.Cluster != "" {
			targets++
			s.checkClusterRef(r.Forward.Cluster, r.Forward.Span)
		}
		if r.Forward.ClusterHeader != "" {
			targets++
		}
		if len(r.Forward.WeightedClusters) > 0 {
			targets++
			for _, wc := range r.Forward.WeightedClusters {
				if wc != nil {
					s.checkClusterRef(wc.Name, wc.Span)
				}
			}
		}
		if targets > 1 {
			s.dc.errf(CodeOneofConflict, r.Forward.Span, "", "specify only one of cluster, cluster_header, or weighted_clusters", "conflicting cluster specifiers in route.forward")
		}
		s.checkDuration(r.Forward.Timeout, r.Forward.Span, "timeout", true)
		s.checkDuration(r.Forward.IdleTimeout, r.Forward.Span, "idle_timeout", true)
		if r.Forward.RetryPolicy != nil {
			s.checkDuration(r.Forward.RetryPolicy.PerTryTimeout, r.Forward.RetryPolicy.Span, "per_try_timeout", true)
		}
	}
	if r.Redirect != nil {
		if r.Redirect.PortRedirect > 65535 {
			s.dc.errf(CodeRangeOverflow, r.Redirect.Span, "", "port must be in [0, 65535]", "port_redirect %d out of range", r.Redirect.PortRedirect)
		}
	}
	if r.DirectResponse != nil {
		if !hasRawField(r.DirectResponse.Passthrough, "status") {
			if r.DirectResponse.Status < 100 || r.DirectResponse.Status > 599 {
				s.dc.errf(CodeRangeOverflow, r.DirectResponse.Span, "", "HTTP status code must be in [100, 599]", "direct_response status %d out of HTTP status range [100, 599]", r.DirectResponse.Status)
			}
		}
	}
}

func (s *semaChecker) checkCluster(c *ir.ClusterSpec, clusterName string) {
	if c == nil {
		return
	}
	if c.DiscoveryType != "" && c.CustomClusterType != nil {
		s.dc.errf(CodeOneofConflict, c.Span, "", "specify either type or custom_cluster_type, not both", "cluster cannot set both type and custom_cluster_type")
	}
	if c.EDS != nil && c.Endpoints != nil {
		s.dc.errf(CodeOneofConflict, c.Span, "", "specify either eds {} or inline endpoints {}, not both", "cluster cannot set both eds and inline endpoints")
	}
	s.checkDuration(c.ConnectTimeout, c.Span, "connect_timeout", true)
	s.checkDuration(c.DnsRefreshRate, c.Span, "dns_refresh_rate", true)
	if c.OutlierDetection != nil {
		s.checkDuration(c.OutlierDetection.Interval, c.OutlierDetection.Span, "interval", true)
		s.checkDuration(c.OutlierDetection.BaseEjectionTime, c.OutlierDetection.Span, "base_ejection_time", true)
	}
	for _, hc := range c.HealthChecks {
		s.checkHealthCheck(hc)
	}
	s.checkTransportSocket(c.TransportSocket)
	if c.Endpoints != nil {
		s.checkEndpoints(c.Endpoints)
	}
	if c.EDS != nil {
		if s.isBootstrapFmt && c.EDS.EDSConfig == nil && !hasRawField(c.EDS.Passthrough, "eds_config") {
			s.dc.errf(CodeMissingRequired, c.EDS.Span, "", "add an eds_config { ... } block inside eds {}", "eds block in bootstrap mode is missing required eds_config")
		}
		target := c.EDS.ServiceName
		if target == "" {
			target = clusterName
		}
		s.checkEndpointRef(target, c.EDS.Span)
		s.checkTypedClusterRefs(c.EDS.EDSConfig)
	}
	for _, po := range c.ProtocolOptions {
		if po != nil && po.Typed != nil {
			s.checkTypedDurations(po.Typed)
		}
	}
}

func (s *semaChecker) checkHealthCheck(hc *ir.HealthCheckSpec) {
	if hc == nil {
		return
	}
	s.checkDuration(hc.Timeout, hc.Span, "timeout", true)
	s.checkDuration(hc.Interval, hc.Span, "interval", true)
	s.checkDuration(hc.InitialJitter, hc.Span, "initial_jitter", true)
	s.checkDuration(hc.IntervalJitter, hc.Span, "interval_jitter", true)
	s.checkDuration(hc.NoTrafficInterval, hc.Span, "no_traffic_interval", true)

	checkers := 0
	if hc.HTTP != nil {
		checkers++
	}
	if hc.TCP != nil {
		checkers++
	}
	if hc.GRPC != nil {
		checkers++
	}
	if hc.Custom != nil {
		checkers++
	}
	if checkers > 1 {
		s.dc.errf(CodeOneofConflict, hc.Span, "", "specify exactly one of http, tcp, grpc, or custom", "health_check has multiple conflicting checker variants")
	}
	if checkers == 0 && hc.Kind == ir.HealthCheckUnset &&
		!hasRawField(hc.Passthrough, "http_health_check") &&
		!hasRawField(hc.Passthrough, "tcp_health_check") &&
		!hasRawField(hc.Passthrough, "grpc_health_check") &&
		!hasRawField(hc.Passthrough, "custom_health_check") {
		s.dc.errf(CodeMissingRequired, hc.Span, "", "add an http {}, tcp {}, grpc {}, or custom {} block inside health_check", "health_check is missing a required checker variant")
	}
}

func (s *semaChecker) checkEndpoints(ep *ir.EndpointsSpec) {
	if ep == nil {
		return
	}
	for _, loc := range ep.Localities {
		if loc == nil {
			continue
		}
		for _, e := range loc.Endpoints {
			if e != nil {
				s.checkAddress(e.Address)
			}
		}
	}
}

func (s *semaChecker) checkSecret(sec *ir.SecretSpec) {
	if sec == nil {
		return
	}
	variants := 0
	if sec.TlsCertificate != nil {
		variants++
	}
	if sec.ValidationContext != nil {
		variants++
	}
	if len(sec.SessionTicketKeys) > 0 {
		variants++
	}
	if sec.GenericSecret != nil {
		variants++
	}
	if variants > 1 {
		s.dc.errf(CodeOneofConflict, sec.Span, "", "specify only one secret variant", "secret %q has multiple conflicting variants", sec.Name)
	}
}

// checkTypedClusterRefs inspects well-known gRPC/HTTP cluster reference fields
// inside TypedMessage blocks (ext_authz, access_log, dynamic_resources, config_source).
func (s *semaChecker) checkTypedClusterRefs(tm *ir.TypedMessage) {
	if tm == nil {
		return
	}
	s.walkEntriesForClusterRefs(tm.Fields)
	s.walkEntriesForClusterRefs(tm.Passthrough.ExtraFields)
	s.walkEntriesForClusterRefs(tm.Passthrough.RawFields)
}

func (s *semaChecker) walkEntriesForClusterRefs(entries []ir.FieldEntry) {
	for _, fe := range entries {
		switch fe.Name {
		case "cluster_name":
			if sv, ok := fe.Value.(*ir.StringValue); ok && sv.Val != "" {
				s.checkClusterRef(sv.Val, fe.Span)
			}
		case "cluster":
			if sv, ok := fe.Value.(*ir.StringValue); ok && sv.Val != "" {
				s.checkClusterRef(sv.Val, fe.Span)
			}
		case "cluster_names":
			if lv, ok := fe.Value.(*ir.ListValue); ok {
				for _, el := range lv.Elements {
					if sv, ok := el.(*ir.StringValue); ok && sv.Val != "" {
						s.checkClusterRef(sv.Val, sv.Span)
					}
				}
			}
		default:
			s.walkValueForClusterRefs(fe.Value)
		}
	}
}

func (s *semaChecker) walkValueForClusterRefs(v ir.Value) {
	switch x := v.(type) {
	case *ir.ObjectValue:
		if x != nil {
			s.walkEntriesForClusterRefs(x.Entries)
		}
	case *ir.ListValue:
		if x != nil {
			for _, el := range x.Elements {
				s.walkValueForClusterRefs(el)
			}
		}
	case *ir.TypedMessageValue:
		if x != nil && x.Message != nil {
			s.checkTypedClusterRefs(x.Message)
		}
	}
}

func (s *semaChecker) checkTypedDurations(tm *ir.TypedMessage) {
	if tm == nil {
		return
	}
	s.walkEntriesForDurations(tm.Fields)
	s.walkEntriesForDurations(tm.Passthrough.ExtraFields)
	s.walkEntriesForDurations(tm.Passthrough.RawFields)
}

func (s *semaChecker) walkEntriesForDurations(entries []ir.FieldEntry) {
	for _, fe := range entries {
		s.walkValueForDurations(fe.Value, fe.Span, fe.Name)
	}
}

func (s *semaChecker) walkValueForDurations(v ir.Value, fallbackSpan diag.Span, name string) {
	switch x := v.(type) {
	case *ir.DurationValue:
		s.checkDuration(x, fallbackSpan, name, false)
	case *ir.ObjectValue:
		if x != nil {
			s.walkEntriesForDurations(x.Entries)
		}
	case *ir.ListValue:
		if x != nil {
			for _, el := range x.Elements {
				s.walkValueForDurations(el, fallbackSpan, name)
			}
		}
	case *ir.TypedMessageValue:
		if x != nil && x.Message != nil {
			s.checkTypedDurations(x.Message)
		}
	}
}
