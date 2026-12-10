package schema

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	adminv3 "github.com/envoyproxy/go-control-plane/envoy/admin/v3"
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
)

type extractedResource struct {
	env      *XDSMessage
	priority int
	name     string
	hash     string
}

type staticNamedKey struct {
	kind string
	name string
}

type staticHashKey struct {
	kind string
	hash string
}

type configDumpExtractor struct {
	reg             *SchemaRegistry
	rawOverlays     []UnregisteredAnyOverlay
	seenStaticNamed map[staticNamedKey]bool
	seenStaticHash  map[staticHashKey]bool
	seenInlineHash  map[staticHashKey]bool
	resources       []extractedResource
	diags           []diag.Diagnostic
}

func (x *configDumpExtractor) addResource(msg proto.Message, overlays []UnregisteredAnyOverlay) extractedResource {
	sortOverlays(overlays)
	er := extractedResource{
		env: &XDSMessage{
			Message:          msg,
			UnregisteredAnys: overlays,
		},
		priority: ResourceKindPriority(msg),
		name:     ExtractResourceName(msg),
		hash:     canonicalContentHash(msg, overlays),
	}
	x.resources = append(x.resources, er)
	return er
}

func (x *configDumpExtractor) recordStatic(kind, name, hash string) {
	if name != "" {
		x.seenStaticNamed[staticNamedKey{kind: kind, name: name}] = true
	}
	x.seenStaticHash[staticHashKey{kind: kind, hash: hash}] = true
}

func (x *configDumpExtractor) addDiag(code string, sev diag.Severity, path, format string, args ...any) {
	x.diags = append(x.diags, diag.Diagnostic{
		Code:      code,
		Severity:  sev,
		Message:   fmt.Sprintf(format, args...),
		ProtoPath: path,
	})
}

func (x *configDumpExtractor) skipState(cond bool, path, format string, args ...any) {
	if cond {
		x.addDiag("I2002", diag.SeverityInfo, path, format, args...)
	}
}

func (x *configDumpExtractor) promoteBootstrap(bcd *adminv3.BootstrapConfigDump, cfgIdx int) *XDSMessage {
	bootPrefix := fmt.Sprintf("configs[%d].bootstrap", cfgIdx)
	boot := proto.Clone(bcd.GetBootstrap()).(*bootstrapv3.Bootstrap)

	if sr := boot.GetStaticResources(); sr != nil {
		for j, l := range sr.GetListeners() {
			if l == nil {
				continue
			}
			lPrefix := fmt.Sprintf("%s.static_resources.listeners[%d]", bootPrefix, j)
			er := x.addResource(l, rebaseOverlays(x.rawOverlays, lPrefix))
			x.recordStatic("listener", er.name, er.hash)
			x.collectInlineRouteConfigs(l, lPrefix)
		}

		for j, c := range sr.GetClusters() {
			if c == nil {
				continue
			}
			cPrefix := fmt.Sprintf("%s.static_resources.clusters[%d]", bootPrefix, j)
			er := x.addResource(c, rebaseOverlays(x.rawOverlays, cPrefix))
			x.recordStatic("cluster", er.name, er.hash)
			if cla := c.GetLoadAssignment(); cla != nil {
				claPrefix := cPrefix + ".load_assignment"
				claHash := canonicalContentHash(cla, rebaseOverlays(x.rawOverlays, claPrefix))
				x.seenInlineHash[staticHashKey{kind: "endpoints", hash: claHash}] = true
			}
		}

		for j, s := range sr.GetSecrets() {
			if s == nil {
				continue
			}
			sPrefix := fmt.Sprintf("%s.static_resources.secrets[%d]", bootPrefix, j)
			er := x.addResource(s, rebaseOverlays(x.rawOverlays, sPrefix))
			x.recordStatic("secret", er.name, er.hash)
		}

		// Clear promoted static_resources collections; drop static_resources
		// altogether if no other fields or unknown fields remain on it.
		sr.Listeners = nil
		sr.Clusters = nil
		sr.Secrets = nil
		if !hasAnyPopulatedFields(sr.ProtoReflect()) {
			boot.StaticResources = nil
		}
	}

	bootOverlays := rebaseOverlaysExcluding(x.rawOverlays, bootPrefix, []string{
		"static_resources.listeners[",
		"static_resources.clusters[",
		"static_resources.secrets[",
	})
	return &XDSMessage{
		Message:          boot,
		UnregisteredAnys: bootOverlays,
	}
}

type staticExtractSpec struct {
	kind             string
	display          string
	unpackLabel      string
	fallbackName     string
	dupNamedSuffix   string
	dupUnnamedSuffix string
	inlineDupNote    string
}

func (x *configDumpExtractor) extractStaticAny(anyMsg *anypb.Any, path string, spec staticExtractSpec) {
	if anyMsg == nil {
		return
	}
	msg, err := UnpackAny(anyMsg, x.reg)
	if err != nil {
		x.addDiag("E2017", diag.SeverityError, path, "failed to unpack %s: %v", spec.unpackLabel, err)
		return
	}
	ov := rebaseOverlays(x.rawOverlays, path)
	name := ExtractResourceName(msg)
	if name == "" {
		name = spec.fallbackName
	}
	hash := canonicalContentHash(msg, ov)

	if spec.inlineDupNote != "" && x.seenInlineHash[staticHashKey{kind: spec.kind, hash: hash}] {
		x.addDiag("W2004", diag.SeverityWarning, path, "duplicate inline static %s %q skipped (%s)", spec.display, name, spec.inlineDupNote)
		return
	}
	if name != "" && x.seenStaticNamed[staticNamedKey{kind: spec.kind, name: name}] {
		x.addDiag("W2004", diag.SeverityWarning, path, "duplicate static %s %q skipped%s", spec.display, name, spec.dupNamedSuffix)
		return
	}
	if name == "" && x.seenStaticHash[staticHashKey{kind: spec.kind, hash: hash}] {
		x.addDiag("W2004", diag.SeverityWarning, path, "duplicate unnamed static %s skipped%s", spec.display, spec.dupUnnamedSuffix)
		return
	}
	x.recordStatic(spec.kind, name, hash)
	x.addResource(msg, ov)
}

func (x *configDumpExtractor) extractDynamicAny(anyMsg *anypb.Any, path, unpackLabel string) {
	if anyMsg == nil {
		return
	}
	msg, err := UnpackAny(anyMsg, x.reg)
	if err != nil {
		x.addDiag("E2017", diag.SeverityError, path, "failed to unpack %s: %v", unpackLabel, err)
		return
	}
	x.addResource(msg, rebaseOverlays(x.rawOverlays, path))
}

// ExtractConfigDumpEnvelopes is the sole wire-level extractor for Envoy Admin
// envoy.admin.v3.ConfigDump payloads (§2.4.6). It performs three-way static
// deduplication (named via BootstrapConfigDump, unnamed via canonical content
// hash, and inline static routes/endpoints via canonical content hash), skips
// warming/draining/error states (I2002), rebases UnregisteredAnyOverlay paths
// relative to each extracted envelope root, and emits the canonical normalized
// projection:
//
//	[Bootstrap (static_resources.{listeners,clusters,secrets} cleared), ...sorted static+dynamic resources]
func ExtractConfigDumpEnvelopes(cd *adminv3.ConfigDump, rawOverlays []UnregisteredAnyOverlay, reg *SchemaRegistry, opts DecodeOptions) ([]*XDSMessage, []diag.Diagnostic) {
	if cd == nil {
		return nil, []diag.Diagnostic{diag.Errorf("E2017", diag.Span{}, "nil ConfigDump passed to ExtractConfigDumpEnvelopes")}
	}
	if reg == nil {
		return nil, []diag.Diagnostic{diag.Errorf("E2001", diag.Span{}, "nil SchemaRegistry passed to ExtractConfigDumpEnvelopes")}
	}

	x := &configDumpExtractor{
		reg:             reg,
		rawOverlays:     rawOverlays,
		seenStaticNamed: make(map[staticNamedKey]bool),
		seenStaticHash:  make(map[staticHashKey]bool),
		seenInlineHash:  make(map[staticHashKey]bool),
	}

	// Unpack all ConfigDump entries first while preserving their configs[i] index.
	type unpackedDump struct {
		index int
		msg   proto.Message
	}
	dumps := make([]unpackedDump, 0, len(cd.GetConfigs()))
	for i, cfgAny := range cd.GetConfigs() {
		if cfgAny == nil {
			continue
		}
		m, err := UnpackAny(cfgAny, reg)
		if err != nil {
			x.addDiag("E2017", diag.SeverityError, fmt.Sprintf("configs[%d]", i), "failed to unpack ConfigDump entry configs[%d] (%s): %v", i, cfgAny.GetTypeUrl(), err)
			continue
		}
		dumps = append(dumps, unpackedDump{index: i, msg: m})
	}
	if diag.HasErrors(x.diags) {
		diag.Sort(x.diags)
		return nil, x.diags
	}

	var bootstrapEnv *XDSMessage

	// Pass 1: Process BootstrapConfigDump first so Bootstrap.static_resources is
	// authoritative for named, unnamed, and inline static deduplication.
	if opts.IncludeStatic {
		for _, d := range dumps {
			if bcd, ok := d.msg.(*adminv3.BootstrapConfigDump); ok && bcd.GetBootstrap() != nil {
				bootstrapEnv = x.promoteBootstrap(bcd, d.index)
			}
		}
	}

	// Pass 2: Process all remaining ConfigDump entries.
	for _, d := range dumps {
		cfgPrefix := fmt.Sprintf("configs[%d]", d.index)
		switch dump := d.msg.(type) {
		case *adminv3.BootstrapConfigDump:
			// Already handled in Pass 1.

		case *adminv3.ListenersConfigDump:
			if opts.IncludeStatic {
				for j, sl := range dump.GetStaticListeners() {
					if sl == nil {
						continue
					}
					x.extractStaticAny(sl.GetListener(), fmt.Sprintf("%s.static_listeners[%d].listener", cfgPrefix, j), staticExtractSpec{
						kind:             "listener",
						display:          "listener",
						unpackLabel:      "static listener",
						dupNamedSuffix:   " (Bootstrap static_resources is authoritative)",
						dupUnnamedSuffix: " (matched canonical content hash)",
					})
				}
			}
			if opts.IncludeDynamic {
				for j, dl := range dump.GetDynamicListeners() {
					if dl == nil {
						continue
					}
					x.skipState(dl.GetWarmingState() != nil, fmt.Sprintf("%s.dynamic_listeners[%d].warming_state", cfgPrefix, j), "skipped warming dynamic listener %q", dl.GetName())
					x.skipState(dl.GetDrainingState() != nil, fmt.Sprintf("%s.dynamic_listeners[%d].draining_state", cfgPrefix, j), "skipped draining dynamic listener %q", dl.GetName())
					x.skipState(dl.GetErrorState() != nil, fmt.Sprintf("%s.dynamic_listeners[%d].error_state", cfgPrefix, j), "skipped error_state on dynamic listener %q", dl.GetName())
					if as := dl.GetActiveState(); as != nil {
						x.extractDynamicAny(as.GetListener(), fmt.Sprintf("%s.dynamic_listeners[%d].active_state.listener", cfgPrefix, j), fmt.Sprintf("active dynamic listener %q", dl.GetName()))
					}
				}
			}

		case *adminv3.ClustersConfigDump:
			if opts.IncludeStatic {
				for j, sc := range dump.GetStaticClusters() {
					if sc == nil {
						continue
					}
					x.extractStaticAny(sc.GetCluster(), fmt.Sprintf("%s.static_clusters[%d].cluster", cfgPrefix, j), staticExtractSpec{
						kind:             "cluster",
						display:          "cluster",
						unpackLabel:      "static cluster",
						dupNamedSuffix:   " (Bootstrap static_resources is authoritative)",
						dupUnnamedSuffix: " (matched canonical content hash)",
					})
				}
			}
			if opts.IncludeDynamic {
				for j, dc := range dump.GetDynamicActiveClusters() {
					if dc == nil {
						continue
					}
					x.skipState(dc.GetErrorState() != nil, fmt.Sprintf("%s.dynamic_active_clusters[%d].error_state", cfgPrefix, j), "skipped error_state on dynamic active cluster")
					x.extractDynamicAny(dc.GetCluster(), fmt.Sprintf("%s.dynamic_active_clusters[%d].cluster", cfgPrefix, j), "dynamic active cluster")
				}
				for j := range dump.GetDynamicWarmingClusters() {
					x.skipState(true, fmt.Sprintf("%s.dynamic_warming_clusters[%d]", cfgPrefix, j), "skipped warming dynamic cluster")
				}
			}

		case *adminv3.RoutesConfigDump:
			if opts.IncludeStatic {
				for j, sr := range dump.GetStaticRouteConfigs() {
					if sr == nil {
						continue
					}
					x.extractStaticAny(sr.GetRouteConfig(), fmt.Sprintf("%s.static_route_configs[%d].route_config", cfgPrefix, j), staticExtractSpec{
						kind:          "route_config",
						display:       "route_config",
						unpackLabel:   "static route config",
						inlineDupNote: "already embedded in Bootstrap listener",
					})
				}
			}
			if opts.IncludeDynamic {
				for j, dr := range dump.GetDynamicRouteConfigs() {
					if dr == nil {
						continue
					}
					x.skipState(dr.GetErrorState() != nil, fmt.Sprintf("%s.dynamic_route_configs[%d].error_state", cfgPrefix, j), "skipped error_state on dynamic route_config")
					x.extractDynamicAny(dr.GetRouteConfig(), fmt.Sprintf("%s.dynamic_route_configs[%d].route_config", cfgPrefix, j), "dynamic route_config")
				}
			}

		case *adminv3.EndpointsConfigDump:
			if opts.IncludeStatic {
				for j, se := range dump.GetStaticEndpointConfigs() {
					if se == nil {
						continue
					}
					x.extractStaticAny(se.GetEndpointConfig(), fmt.Sprintf("%s.static_endpoint_configs[%d].endpoint_config", cfgPrefix, j), staticExtractSpec{
						kind:          "endpoints",
						display:       "endpoints",
						unpackLabel:   "static endpoint config",
						inlineDupNote: "already embedded in Bootstrap cluster",
					})
				}
			}
			if opts.IncludeDynamic {
				for j, de := range dump.GetDynamicEndpointConfigs() {
					if de == nil {
						continue
					}
					x.skipState(de.GetErrorState() != nil, fmt.Sprintf("%s.dynamic_endpoint_configs[%d].error_state", cfgPrefix, j), "skipped error_state on dynamic endpoint config")
					x.extractDynamicAny(de.GetEndpointConfig(), fmt.Sprintf("%s.dynamic_endpoint_configs[%d].endpoint_config", cfgPrefix, j), "dynamic endpoint config")
				}
			}

		case *adminv3.SecretsConfigDump:
			if opts.IncludeStatic {
				for j, ss := range dump.GetStaticSecrets() {
					if ss == nil {
						continue
					}
					x.extractStaticAny(ss.GetSecret(), fmt.Sprintf("%s.static_secrets[%d].secret", cfgPrefix, j), staticExtractSpec{
						kind:           "secret",
						display:        "secret",
						unpackLabel:    fmt.Sprintf("static secret %q", ss.GetName()),
						fallbackName:   ss.GetName(),
						dupNamedSuffix: " (Bootstrap static_resources is authoritative)",
					})
				}
			}
			if opts.IncludeDynamic {
				for j, ds := range dump.GetDynamicActiveSecrets() {
					if ds == nil {
						continue
					}
					x.skipState(ds.GetErrorState() != nil, fmt.Sprintf("%s.dynamic_active_secrets[%d].error_state", cfgPrefix, j), "skipped error_state on dynamic secret %q", ds.GetName())
					x.extractDynamicAny(ds.GetSecret(), fmt.Sprintf("%s.dynamic_active_secrets[%d].secret", cfgPrefix, j), fmt.Sprintf("dynamic active secret %q", ds.GetName()))
				}
				for j, ws := range dump.GetDynamicWarmingSecrets() {
					name := ""
					if ws != nil {
						name = ws.GetName()
					}
					x.skipState(true, fmt.Sprintf("%s.dynamic_warming_secrets[%d]", cfgPrefix, j), "skipped warming dynamic secret %q", name)
				}
			}

		case *adminv3.ScopedRoutesConfigDump:
			if opts.IncludeStatic {
				for j, isr := range dump.GetInlineScopedRouteConfigs() {
					if isr == nil {
						continue
					}
					for k, rcAny := range isr.GetScopedRouteConfigs() {
						x.extractStaticAny(rcAny, fmt.Sprintf("%s.inline_scoped_route_configs[%d].scoped_route_configs[%d]", cfgPrefix, j, k), staticExtractSpec{
							kind:        "scoped_route",
							display:     "scoped route",
							unpackLabel: "inline scoped route config",
						})
					}
				}
			}
			if opts.IncludeDynamic {
				for j, dsr := range dump.GetDynamicScopedRouteConfigs() {
					if dsr == nil {
						continue
					}
					x.skipState(dsr.GetErrorState() != nil, fmt.Sprintf("%s.dynamic_scoped_route_configs[%d].error_state", cfgPrefix, j), "skipped error_state on dynamic scoped route config %q", dsr.GetName())
					for k, rcAny := range dsr.GetScopedRouteConfigs() {
						x.extractDynamicAny(rcAny, fmt.Sprintf("%s.dynamic_scoped_route_configs[%d].scoped_route_configs[%d]", cfgPrefix, j, k), "dynamic scoped route config")
					}
				}
			}

		case *adminv3.EcdsConfigDump:
			if opts.IncludeDynamic {
				for j, ef := range dump.GetEcdsFilters() {
					if ef == nil {
						continue
					}
					x.skipState(ef.GetErrorState() != nil, fmt.Sprintf("%s.ecds_filters[%d].error_state", cfgPrefix, j), "skipped error_state on ECDS filter config")
					x.extractDynamicAny(ef.GetEcdsFilter(), fmt.Sprintf("%s.ecds_filters[%d].ecds_filter", cfgPrefix, j), "ECDS filter config")
				}
			}
		}
	}

	// Deterministic sort by (ResourceKindPriority, Name, CanonicalContentHash).
	slices.SortFunc(x.resources, func(a, b extractedResource) int {
		return cmp.Or(
			cmp.Compare(a.priority, b.priority),
			cmp.Compare(a.name, b.name),
			cmp.Compare(a.hash, b.hash),
		)
	})

	out := make([]*XDSMessage, 0, len(x.resources)+1)
	if bootstrapEnv != nil {
		out = append(out, bootstrapEnv)
	}
	for _, r := range x.resources {
		out = append(out, r.env)
	}

	diag.Sort(x.diags)
	return out, x.diags
}

func (x *configDumpExtractor) collectInlineRouteConfigs(l *listenerv3.Listener, listenerPrefix string) {
	inspectChain := func(fc *listenerv3.FilterChain, fcPrefix string) {
		if fc == nil {
			return
		}
		for fi, f := range fc.GetFilters() {
			if f == nil {
				continue
			}
			tc := f.GetTypedConfig()
			if tc == nil {
				continue
			}
			if ExtractFullName(tc.GetTypeUrl()) != "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager" {
				continue
			}
			msg, err := UnpackAny(tc, x.reg)
			if err != nil {
				continue
			}
			hcm, ok := msg.(*hcmv3.HttpConnectionManager)
			if !ok {
				continue
			}
			rc := hcm.GetRouteConfig()
			if rc == nil {
				continue
			}
			rcPrefix := fmt.Sprintf("%s.filters[%d].typed_config.route_config", fcPrefix, fi)
			rcHash := canonicalContentHash(rc, rebaseOverlays(x.rawOverlays, rcPrefix))
			x.seenInlineHash[staticHashKey{kind: "route_config", hash: rcHash}] = true
		}
	}

	for ci, fc := range l.GetFilterChains() {
		inspectChain(fc, fmt.Sprintf("%s.filter_chains[%d]", listenerPrefix, ci))
	}
	if dfc := l.GetDefaultFilterChain(); dfc != nil {
		inspectChain(dfc, listenerPrefix+".default_filter_chain")
	}
}

func rebaseOverlays(rawOverlays []UnregisteredAnyOverlay, prefix string) []UnregisteredAnyOverlay {
	if len(rawOverlays) == 0 {
		return nil
	}
	dotPrefix := prefix + "."
	bracketPrefix := prefix + "["
	var out []UnregisteredAnyOverlay
	for _, ov := range rawOverlays {
		switch {
		case ov.ProtoPath == prefix:
			out = append(out, UnregisteredAnyOverlay{
				ProtoPath: "",
				TypeURL:   ov.TypeURL,
				RawJSON:   ov.RawJSON,
			})
		case strings.HasPrefix(ov.ProtoPath, dotPrefix):
			out = append(out, UnregisteredAnyOverlay{
				ProtoPath: strings.TrimPrefix(ov.ProtoPath, dotPrefix),
				TypeURL:   ov.TypeURL,
				RawJSON:   ov.RawJSON,
			})
		case strings.HasPrefix(ov.ProtoPath, bracketPrefix):
			out = append(out, UnregisteredAnyOverlay{
				ProtoPath: strings.TrimPrefix(ov.ProtoPath, prefix),
				TypeURL:   ov.TypeURL,
				RawJSON:   ov.RawJSON,
			})
		}
	}
	sortOverlays(out)
	return out
}

func rebaseOverlaysExcluding(rawOverlays []UnregisteredAnyOverlay, prefix string, excludedSubPrefixes []string) []UnregisteredAnyOverlay {
	rebased := rebaseOverlays(rawOverlays, prefix)
	if len(rebased) == 0 {
		return nil
	}
	var out []UnregisteredAnyOverlay
	for _, ov := range rebased {
		skip := false
		for _, ex := range excludedSubPrefixes {
			if strings.HasPrefix(ov.ProtoPath, ex) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, ov)
		}
	}
	return out
}

func sortOverlays(overlays []UnregisteredAnyOverlay) {
	if len(overlays) <= 1 {
		return
	}
	slices.SortFunc(overlays, func(a, b UnregisteredAnyOverlay) int {
		return cmp.Compare(a.ProtoPath, b.ProtoPath)
	})
}

// ResourceKindPriority returns the canonical sort rank for top-level Envoy xDS
// v3 resource types (Listener=0, Route=1, Cluster=2, Endpoint=3, Secret=4,
// ScopedRoute=5, other=6).
func ResourceKindPriority(msg proto.Message) int {
	if msg == nil {
		return 6
	}
	return ResourceKindPriorityByName(string(msg.ProtoReflect().Descriptor().FullName()))
}

// ResourceKindPriorityByName returns the canonical sort rank for a protobuf
// full name.
func ResourceKindPriorityByName(fullName string) int {
	switch fullName {
	case ListenerFullName:
		return 0
	case RouteConfigFullName:
		return 1
	case ClusterFullName:
		return 2
	case EndpointsFullName:
		return 3
	case SecretFullName:
		return 4
	case ScopedRouteFullName:
		return 5
	default:
		return 6
	}
}

// ExtractResourceName extracts the canonical name (or cluster_name for
// ClusterLoadAssignment) from an Envoy xDS v3 resource message.
func ExtractResourceName(msg proto.Message) string {
	if msg == nil {
		return ""
	}
	switch m := msg.(type) {
	case *listenerv3.Listener:
		return m.GetName()
	case *routev3.RouteConfiguration:
		return m.GetName()
	case *clusterv3.Cluster:
		return m.GetName()
	case *endpointv3.ClusterLoadAssignment:
		return m.GetClusterName()
	case *tlsv3.Secret:
		return m.GetName()
	case *routev3.ScopedRouteConfiguration:
		return m.GetName()
	default:
		r := msg.ProtoReflect()
		if fd := r.Descriptor().Fields().ByName("name"); fd != nil && fd.Kind() == protoreflect.StringKind {
			return r.Get(fd).String()
		}
		if fd := r.Descriptor().Fields().ByName("cluster_name"); fd != nil && fd.Kind() == protoreflect.StringKind {
			return r.Get(fd).String()
		}
		return ""
	}
}

func canonicalContentHash(msg proto.Message, overlays []UnregisteredAnyOverlay) string {
	h := sha256.New()
	if msg != nil {
		h.Write([]byte(msg.ProtoReflect().Descriptor().FullName()))
		h.Write([]byte{0})
		b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
		h.Write(b)
	}
	for _, ov := range overlays {
		h.Write([]byte{1})
		h.Write([]byte(ov.ProtoPath))
		h.Write([]byte{0})
		h.Write([]byte(ov.TypeURL))
		h.Write([]byte{0})
		h.Write(ov.RawJSON)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hasAnyPopulatedFields(m protoreflect.Message) bool {
	if len(m.GetUnknown()) > 0 {
		return true
	}
	populated := false
	m.Range(func(_ protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		populated = true
		return false
	})
	return populated
}
