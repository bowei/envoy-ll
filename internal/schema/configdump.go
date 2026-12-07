package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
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

type inlineStaticKey struct {
	kind string
	name string
	hash string
}

// ExtractConfigDumpEnvelopes is the sole wire-level extractor for Envoy Admin
// envoy.admin.v3.ConfigDump payloads (§2.4.6). It performs three-way static
// deduplication (named via BootstrapConfigDump, unnamed via canonical content
// hash, and inline static routes/endpoints via seenInlineStatic), skips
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

	var diags []diag.Diagnostic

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
		m, err := unpackAnyWithRegistry(cfgAny, reg)
		if err != nil {
			diags = append(diags, diag.Diagnostic{
				Code:      "E2017",
				Severity:  diag.SeverityError,
				Message:   fmt.Sprintf("failed to unpack ConfigDump entry configs[%d] (%s): %v", i, cfgAny.GetTypeUrl(), err),
				ProtoPath: fmt.Sprintf("configs[%d]", i),
			})
			continue
		}
		dumps = append(dumps, unpackedDump{index: i, msg: m})
	}
	if diag.HasErrors(diags) {
		diag.Sort(diags)
		return nil, diags
	}

	seenStaticNamed := make(map[staticNamedKey]bool)
	seenStaticHash := make(map[staticHashKey]bool)
	seenInlineStatic := make(map[inlineStaticKey]bool)
	seenInlineHashOnly := make(map[staticHashKey]bool)

	var bootstrapEnv *XDSMessage
	var resources []extractedResource

	addResource := func(msg proto.Message, overlays []UnregisteredAnyOverlay) extractedResource {
		sortOverlays(overlays)
		env := &XDSMessage{
			Message:          msg,
			UnregisteredAnys: overlays,
		}
		er := extractedResource{
			env:      env,
			priority: resourceKindPriority(msg),
			name:     extractResourceName(msg),
			hash:     canonicalContentHash(msg, overlays),
		}
		resources = append(resources, er)
		return er
	}

	// Pass 1: Process BootstrapConfigDump first so Bootstrap.static_resources is
	// authoritative for named, unnamed, and inline static deduplication.
	if opts.IncludeStatic {
		for _, d := range dumps {
			bcd, ok := d.msg.(*adminv3.BootstrapConfigDump)
			if !ok || bcd.GetBootstrap() == nil {
				continue
			}

			bootPrefix := fmt.Sprintf("configs[%d].bootstrap", d.index)
			boot := proto.Clone(bcd.GetBootstrap()).(*bootstrapv3.Bootstrap)

			if sr := boot.GetStaticResources(); sr != nil {
				// Promote static listeners.
				for j, l := range sr.GetListeners() {
					if l == nil {
						continue
					}
					lPrefix := fmt.Sprintf("%s.static_resources.listeners[%d]", bootPrefix, j)
					lOverlays := rebaseOverlays(rawOverlays, lPrefix)
					er := addResource(l, lOverlays)
					if er.name != "" {
						seenStaticNamed[staticNamedKey{kind: "listener", name: er.name}] = true
					}
					seenStaticHash[staticHashKey{kind: "listener", hash: er.hash}] = true

					// Inspect inline route_config inside HttpConnectionManager filters.
					collectInlineRouteConfigs(l, lPrefix, rawOverlays, reg, seenInlineStatic, seenInlineHashOnly)
				}

				// Promote static clusters.
				for j, c := range sr.GetClusters() {
					if c == nil {
						continue
					}
					cPrefix := fmt.Sprintf("%s.static_resources.clusters[%d]", bootPrefix, j)
					cOverlays := rebaseOverlays(rawOverlays, cPrefix)
					er := addResource(c, cOverlays)
					if er.name != "" {
						seenStaticNamed[staticNamedKey{kind: "cluster", name: er.name}] = true
					}
					seenStaticHash[staticHashKey{kind: "cluster", hash: er.hash}] = true

					// Inspect inline load_assignment.
					if cla := c.GetLoadAssignment(); cla != nil {
						claPrefix := cPrefix + ".load_assignment"
						claOverlays := rebaseOverlays(rawOverlays, claPrefix)
						claHash := canonicalContentHash(cla, claOverlays)
						seenInlineStatic[inlineStaticKey{kind: "endpoints", name: cla.GetClusterName(), hash: claHash}] = true
						seenInlineHashOnly[staticHashKey{kind: "endpoints", hash: claHash}] = true
					}
				}

				// Promote static secrets.
				for j, s := range sr.GetSecrets() {
					if s == nil {
						continue
					}
					sPrefix := fmt.Sprintf("%s.static_resources.secrets[%d]", bootPrefix, j)
					sOverlays := rebaseOverlays(rawOverlays, sPrefix)
					er := addResource(s, sOverlays)
					if er.name != "" {
						seenStaticNamed[staticNamedKey{kind: "secret", name: er.name}] = true
					}
					seenStaticHash[staticHashKey{kind: "secret", hash: er.hash}] = true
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

			bootOverlays := rebaseOverlaysExcluding(rawOverlays, bootPrefix, []string{
				"static_resources.listeners[",
				"static_resources.clusters[",
				"static_resources.secrets[",
			})
			bootstrapEnv = &XDSMessage{
				Message:          boot,
				UnregisteredAnys: bootOverlays,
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
					if sl == nil || sl.GetListener() == nil {
						continue
					}
					p := fmt.Sprintf("%s.static_listeners[%d].listener", cfgPrefix, j)
					msg, err := unpackAnyWithRegistry(sl.GetListener(), reg)
					if err != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "E2017",
							Severity:  diag.SeverityError,
							Message:   fmt.Sprintf("failed to unpack static listener: %v", err),
							ProtoPath: p,
						})
						continue
					}
					ov := rebaseOverlays(rawOverlays, p)
					name := extractResourceName(msg)
					hash := canonicalContentHash(msg, ov)
					if name != "" && seenStaticNamed[staticNamedKey{kind: "listener", name: name}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   fmt.Sprintf("duplicate static listener %q skipped (Bootstrap static_resources is authoritative)", name),
							ProtoPath: p,
						})
						continue
					}
					if name == "" && seenStaticHash[staticHashKey{kind: "listener", hash: hash}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   "duplicate unnamed static listener skipped (matched canonical content hash)",
							ProtoPath: p,
						})
						continue
					}
					if name != "" {
						seenStaticNamed[staticNamedKey{kind: "listener", name: name}] = true
					}
					seenStaticHash[staticHashKey{kind: "listener", hash: hash}] = true
					addResource(msg, ov)
				}
			}
			if opts.IncludeDynamic {
				for j, dl := range dump.GetDynamicListeners() {
					if dl == nil {
						continue
					}
					if dl.GetWarmingState() != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "I2002",
							Severity:  diag.SeverityInfo,
							Message:   fmt.Sprintf("skipped warming dynamic listener %q", dl.GetName()),
							ProtoPath: fmt.Sprintf("%s.dynamic_listeners[%d].warming_state", cfgPrefix, j),
						})
					}
					if dl.GetDrainingState() != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "I2002",
							Severity:  diag.SeverityInfo,
							Message:   fmt.Sprintf("skipped draining dynamic listener %q", dl.GetName()),
							ProtoPath: fmt.Sprintf("%s.dynamic_listeners[%d].draining_state", cfgPrefix, j),
						})
					}
					if dl.GetErrorState() != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "I2002",
							Severity:  diag.SeverityInfo,
							Message:   fmt.Sprintf("skipped error_state on dynamic listener %q", dl.GetName()),
							ProtoPath: fmt.Sprintf("%s.dynamic_listeners[%d].error_state", cfgPrefix, j),
						})
					}
					if as := dl.GetActiveState(); as != nil && as.GetListener() != nil {
						p := fmt.Sprintf("%s.dynamic_listeners[%d].active_state.listener", cfgPrefix, j)
						msg, err := unpackAnyWithRegistry(as.GetListener(), reg)
						if err != nil {
							diags = append(diags, diag.Diagnostic{
								Code:      "E2017",
								Severity:  diag.SeverityError,
								Message:   fmt.Sprintf("failed to unpack active dynamic listener %q: %v", dl.GetName(), err),
								ProtoPath: p,
							})
							continue
						}
						addResource(msg, rebaseOverlays(rawOverlays, p))
					}
				}
			}

		case *adminv3.ClustersConfigDump:
			if opts.IncludeStatic {
				for j, sc := range dump.GetStaticClusters() {
					if sc == nil || sc.GetCluster() == nil {
						continue
					}
					p := fmt.Sprintf("%s.static_clusters[%d].cluster", cfgPrefix, j)
					msg, err := unpackAnyWithRegistry(sc.GetCluster(), reg)
					if err != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "E2017",
							Severity:  diag.SeverityError,
							Message:   fmt.Sprintf("failed to unpack static cluster: %v", err),
							ProtoPath: p,
						})
						continue
					}
					ov := rebaseOverlays(rawOverlays, p)
					name := extractResourceName(msg)
					hash := canonicalContentHash(msg, ov)
					if name != "" && seenStaticNamed[staticNamedKey{kind: "cluster", name: name}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   fmt.Sprintf("duplicate static cluster %q skipped (Bootstrap static_resources is authoritative)", name),
							ProtoPath: p,
						})
						continue
					}
					if name == "" && seenStaticHash[staticHashKey{kind: "cluster", hash: hash}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   "duplicate unnamed static cluster skipped (matched canonical content hash)",
							ProtoPath: p,
						})
						continue
					}
					if name != "" {
						seenStaticNamed[staticNamedKey{kind: "cluster", name: name}] = true
					}
					seenStaticHash[staticHashKey{kind: "cluster", hash: hash}] = true
					addResource(msg, ov)
				}
			}
			if opts.IncludeDynamic {
				for j, dc := range dump.GetDynamicActiveClusters() {
					if dc == nil {
						continue
					}
					if dc.GetErrorState() != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "I2002",
							Severity:  diag.SeverityInfo,
							Message:   "skipped error_state on dynamic active cluster",
							ProtoPath: fmt.Sprintf("%s.dynamic_active_clusters[%d].error_state", cfgPrefix, j),
						})
					}
					if dc.GetCluster() != nil {
						p := fmt.Sprintf("%s.dynamic_active_clusters[%d].cluster", cfgPrefix, j)
						msg, err := unpackAnyWithRegistry(dc.GetCluster(), reg)
						if err != nil {
							diags = append(diags, diag.Diagnostic{
								Code:      "E2017",
								Severity:  diag.SeverityError,
								Message:   fmt.Sprintf("failed to unpack dynamic active cluster: %v", err),
								ProtoPath: p,
							})
							continue
						}
						addResource(msg, rebaseOverlays(rawOverlays, p))
					}
				}
				for j := range dump.GetDynamicWarmingClusters() {
					diags = append(diags, diag.Diagnostic{
						Code:      "I2002",
						Severity:  diag.SeverityInfo,
						Message:   "skipped warming dynamic cluster",
						ProtoPath: fmt.Sprintf("%s.dynamic_warming_clusters[%d]", cfgPrefix, j),
					})
				}
			}

		case *adminv3.RoutesConfigDump:
			if opts.IncludeStatic {
				for j, sr := range dump.GetStaticRouteConfigs() {
					if sr == nil || sr.GetRouteConfig() == nil {
						continue
					}
					p := fmt.Sprintf("%s.static_route_configs[%d].route_config", cfgPrefix, j)
					msg, err := unpackAnyWithRegistry(sr.GetRouteConfig(), reg)
					if err != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "E2017",
							Severity:  diag.SeverityError,
							Message:   fmt.Sprintf("failed to unpack static route config: %v", err),
							ProtoPath: p,
						})
						continue
					}
					ov := rebaseOverlays(rawOverlays, p)
					name := extractResourceName(msg)
					hash := canonicalContentHash(msg, ov)
					if seenInlineStatic[inlineStaticKey{kind: "route_config", name: name, hash: hash}] ||
						seenInlineHashOnly[staticHashKey{kind: "route_config", hash: hash}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   fmt.Sprintf("duplicate inline static route_config %q skipped (already embedded in Bootstrap listener)", name),
							ProtoPath: p,
						})
						continue
					}
					if name != "" && seenStaticNamed[staticNamedKey{kind: "route_config", name: name}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   fmt.Sprintf("duplicate static route_config %q skipped", name),
							ProtoPath: p,
						})
						continue
					}
					if name == "" && seenStaticHash[staticHashKey{kind: "route_config", hash: hash}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   "duplicate unnamed static route_config skipped",
							ProtoPath: p,
						})
						continue
					}
					if name != "" {
						seenStaticNamed[staticNamedKey{kind: "route_config", name: name}] = true
					}
					seenStaticHash[staticHashKey{kind: "route_config", hash: hash}] = true
					addResource(msg, ov)
				}
			}
			if opts.IncludeDynamic {
				for j, dr := range dump.GetDynamicRouteConfigs() {
					if dr == nil {
						continue
					}
					if dr.GetErrorState() != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "I2002",
							Severity:  diag.SeverityInfo,
							Message:   "skipped error_state on dynamic route_config",
							ProtoPath: fmt.Sprintf("%s.dynamic_route_configs[%d].error_state", cfgPrefix, j),
						})
					}
					if dr.GetRouteConfig() != nil {
						p := fmt.Sprintf("%s.dynamic_route_configs[%d].route_config", cfgPrefix, j)
						msg, err := unpackAnyWithRegistry(dr.GetRouteConfig(), reg)
						if err != nil {
							diags = append(diags, diag.Diagnostic{
								Code:      "E2017",
								Severity:  diag.SeverityError,
								Message:   fmt.Sprintf("failed to unpack dynamic route_config: %v", err),
								ProtoPath: p,
							})
							continue
						}
						addResource(msg, rebaseOverlays(rawOverlays, p))
					}
				}
			}

		case *adminv3.EndpointsConfigDump:
			if opts.IncludeStatic {
				for j, se := range dump.GetStaticEndpointConfigs() {
					if se == nil || se.GetEndpointConfig() == nil {
						continue
					}
					p := fmt.Sprintf("%s.static_endpoint_configs[%d].endpoint_config", cfgPrefix, j)
					msg, err := unpackAnyWithRegistry(se.GetEndpointConfig(), reg)
					if err != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "E2017",
							Severity:  diag.SeverityError,
							Message:   fmt.Sprintf("failed to unpack static endpoint config: %v", err),
							ProtoPath: p,
						})
						continue
					}
					ov := rebaseOverlays(rawOverlays, p)
					name := extractResourceName(msg)
					hash := canonicalContentHash(msg, ov)
					if seenInlineStatic[inlineStaticKey{kind: "endpoints", name: name, hash: hash}] ||
						seenInlineHashOnly[staticHashKey{kind: "endpoints", hash: hash}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   fmt.Sprintf("duplicate inline static endpoints %q skipped (already embedded in Bootstrap cluster)", name),
							ProtoPath: p,
						})
						continue
					}
					if name != "" && seenStaticNamed[staticNamedKey{kind: "endpoints", name: name}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   fmt.Sprintf("duplicate static endpoints %q skipped", name),
							ProtoPath: p,
						})
						continue
					}
					if name == "" && seenStaticHash[staticHashKey{kind: "endpoints", hash: hash}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   "duplicate unnamed static endpoints skipped",
							ProtoPath: p,
						})
						continue
					}
					if name != "" {
						seenStaticNamed[staticNamedKey{kind: "endpoints", name: name}] = true
					}
					seenStaticHash[staticHashKey{kind: "endpoints", hash: hash}] = true
					addResource(msg, ov)
				}
			}
			if opts.IncludeDynamic {
				for j, de := range dump.GetDynamicEndpointConfigs() {
					if de == nil {
						continue
					}
					if de.GetErrorState() != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "I2002",
							Severity:  diag.SeverityInfo,
							Message:   "skipped error_state on dynamic endpoint config",
							ProtoPath: fmt.Sprintf("%s.dynamic_endpoint_configs[%d].error_state", cfgPrefix, j),
						})
					}
					if de.GetEndpointConfig() != nil {
						p := fmt.Sprintf("%s.dynamic_endpoint_configs[%d].endpoint_config", cfgPrefix, j)
						msg, err := unpackAnyWithRegistry(de.GetEndpointConfig(), reg)
						if err != nil {
							diags = append(diags, diag.Diagnostic{
								Code:      "E2017",
								Severity:  diag.SeverityError,
								Message:   fmt.Sprintf("failed to unpack dynamic endpoint config: %v", err),
								ProtoPath: p,
							})
							continue
						}
						addResource(msg, rebaseOverlays(rawOverlays, p))
					}
				}
			}

		case *adminv3.SecretsConfigDump:
			if opts.IncludeStatic {
				for j, ss := range dump.GetStaticSecrets() {
					if ss == nil || ss.GetSecret() == nil {
						continue
					}
					p := fmt.Sprintf("%s.static_secrets[%d].secret", cfgPrefix, j)
					msg, err := unpackAnyWithRegistry(ss.GetSecret(), reg)
					if err != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "E2017",
							Severity:  diag.SeverityError,
							Message:   fmt.Sprintf("failed to unpack static secret %q: %v", ss.GetName(), err),
							ProtoPath: p,
						})
						continue
					}
					ov := rebaseOverlays(rawOverlays, p)
					name := extractResourceName(msg)
					if name == "" {
						name = ss.GetName()
					}
					hash := canonicalContentHash(msg, ov)
					if name != "" && seenStaticNamed[staticNamedKey{kind: "secret", name: name}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   fmt.Sprintf("duplicate static secret %q skipped (Bootstrap static_resources is authoritative)", name),
							ProtoPath: p,
						})
						continue
					}
					if name == "" && seenStaticHash[staticHashKey{kind: "secret", hash: hash}] {
						diags = append(diags, diag.Diagnostic{
							Code:      "W2004",
							Severity:  diag.SeverityWarning,
							Message:   "duplicate unnamed static secret skipped",
							ProtoPath: p,
						})
						continue
					}
					if name != "" {
						seenStaticNamed[staticNamedKey{kind: "secret", name: name}] = true
					}
					seenStaticHash[staticHashKey{kind: "secret", hash: hash}] = true
					addResource(msg, ov)
				}
			}
			if opts.IncludeDynamic {
				for j, ds := range dump.GetDynamicActiveSecrets() {
					if ds == nil {
						continue
					}
					if ds.GetErrorState() != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "I2002",
							Severity:  diag.SeverityInfo,
							Message:   fmt.Sprintf("skipped error_state on dynamic secret %q", ds.GetName()),
							ProtoPath: fmt.Sprintf("%s.dynamic_active_secrets[%d].error_state", cfgPrefix, j),
						})
					}
					if ds.GetSecret() != nil {
						p := fmt.Sprintf("%s.dynamic_active_secrets[%d].secret", cfgPrefix, j)
						msg, err := unpackAnyWithRegistry(ds.GetSecret(), reg)
						if err != nil {
							diags = append(diags, diag.Diagnostic{
								Code:      "E2017",
								Severity:  diag.SeverityError,
								Message:   fmt.Sprintf("failed to unpack dynamic active secret %q: %v", ds.GetName(), err),
								ProtoPath: p,
							})
							continue
						}
						addResource(msg, rebaseOverlays(rawOverlays, p))
					}
				}
				for j, ws := range dump.GetDynamicWarmingSecrets() {
					name := ""
					if ws != nil {
						name = ws.GetName()
					}
					diags = append(diags, diag.Diagnostic{
						Code:      "I2002",
						Severity:  diag.SeverityInfo,
						Message:   fmt.Sprintf("skipped warming dynamic secret %q", name),
						ProtoPath: fmt.Sprintf("%s.dynamic_warming_secrets[%d]", cfgPrefix, j),
					})
				}
			}

		case *adminv3.ScopedRoutesConfigDump:
			if opts.IncludeStatic {
				for j, isr := range dump.GetInlineScopedRouteConfigs() {
					if isr == nil {
						continue
					}
					for k, rcAny := range isr.GetScopedRouteConfigs() {
						if rcAny == nil {
							continue
						}
						p := fmt.Sprintf("%s.inline_scoped_route_configs[%d].scoped_route_configs[%d]", cfgPrefix, j, k)
						msg, err := unpackAnyWithRegistry(rcAny, reg)
						if err != nil {
							diags = append(diags, diag.Diagnostic{
								Code:      "E2017",
								Severity:  diag.SeverityError,
								Message:   fmt.Sprintf("failed to unpack inline scoped route config: %v", err),
								ProtoPath: p,
							})
							continue
						}
						ov := rebaseOverlays(rawOverlays, p)
						name := extractResourceName(msg)
						hash := canonicalContentHash(msg, ov)
						if name != "" && seenStaticNamed[staticNamedKey{kind: "scoped_route", name: name}] {
							diags = append(diags, diag.Diagnostic{
								Code:      "W2004",
								Severity:  diag.SeverityWarning,
								Message:   fmt.Sprintf("duplicate static scoped route %q skipped", name),
								ProtoPath: p,
							})
							continue
						}
						if name == "" && seenStaticHash[staticHashKey{kind: "scoped_route", hash: hash}] {
							diags = append(diags, diag.Diagnostic{
								Code:      "W2004",
								Severity:  diag.SeverityWarning,
								Message:   "duplicate unnamed static scoped route skipped",
								ProtoPath: p,
							})
							continue
						}
						if name != "" {
							seenStaticNamed[staticNamedKey{kind: "scoped_route", name: name}] = true
						}
						seenStaticHash[staticHashKey{kind: "scoped_route", hash: hash}] = true
						addResource(msg, ov)
					}
				}
			}
			if opts.IncludeDynamic {
				for j, dsr := range dump.GetDynamicScopedRouteConfigs() {
					if dsr == nil {
						continue
					}
					if dsr.GetErrorState() != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "I2002",
							Severity:  diag.SeverityInfo,
							Message:   fmt.Sprintf("skipped error_state on dynamic scoped route config %q", dsr.GetName()),
							ProtoPath: fmt.Sprintf("%s.dynamic_scoped_route_configs[%d].error_state", cfgPrefix, j),
						})
					}
					for k, rcAny := range dsr.GetScopedRouteConfigs() {
						if rcAny == nil {
							continue
						}
						p := fmt.Sprintf("%s.dynamic_scoped_route_configs[%d].scoped_route_configs[%d]", cfgPrefix, j, k)
						msg, err := unpackAnyWithRegistry(rcAny, reg)
						if err != nil {
							diags = append(diags, diag.Diagnostic{
								Code:      "E2017",
								Severity:  diag.SeverityError,
								Message:   fmt.Sprintf("failed to unpack dynamic scoped route config: %v", err),
								ProtoPath: p,
							})
							continue
						}
						addResource(msg, rebaseOverlays(rawOverlays, p))
					}
				}
			}

		case *adminv3.EcdsConfigDump:
			if opts.IncludeDynamic {
				for j, ef := range dump.GetEcdsFilters() {
					if ef == nil {
						continue
					}
					if ef.GetErrorState() != nil {
						diags = append(diags, diag.Diagnostic{
							Code:      "I2002",
							Severity:  diag.SeverityInfo,
							Message:   "skipped error_state on ECDS filter config",
							ProtoPath: fmt.Sprintf("%s.ecds_filters[%d].error_state", cfgPrefix, j),
						})
					}
					if ef.GetEcdsFilter() != nil {
						p := fmt.Sprintf("%s.ecds_filters[%d].ecds_filter", cfgPrefix, j)
						msg, err := unpackAnyWithRegistry(ef.GetEcdsFilter(), reg)
						if err != nil {
							diags = append(diags, diag.Diagnostic{
								Code:      "E2017",
								Severity:  diag.SeverityError,
								Message:   fmt.Sprintf("failed to unpack ECDS filter config: %v", err),
								ProtoPath: p,
							})
							continue
						}
						addResource(msg, rebaseOverlays(rawOverlays, p))
					}
				}
			}
		}
	}

	// Deterministic sort by (ResourceKindPriority, Name, CanonicalContentHash).
	sort.Slice(resources, func(i, j int) bool {
		if resources[i].priority != resources[j].priority {
			return resources[i].priority < resources[j].priority
		}
		if resources[i].name != resources[j].name {
			return resources[i].name < resources[j].name
		}
		return resources[i].hash < resources[j].hash
	})

	out := make([]*XDSMessage, 0, len(resources)+1)
	if bootstrapEnv != nil {
		out = append(out, bootstrapEnv)
	}
	for _, r := range resources {
		out = append(out, r.env)
	}

	diag.Sort(diags)
	return out, diags
}

func collectInlineRouteConfigs(
	l *listenerv3.Listener,
	listenerPrefix string,
	rawOverlays []UnregisteredAnyOverlay,
	reg *SchemaRegistry,
	seenInline map[inlineStaticKey]bool,
	seenHashOnly map[staticHashKey]bool,
) {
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
			if extractFullName(tc.GetTypeUrl()) != "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager" {
				continue
			}
			msg, err := unpackAnyWithRegistry(tc, reg)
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
			rcOverlays := rebaseOverlays(rawOverlays, rcPrefix)
			rcHash := canonicalContentHash(rc, rcOverlays)
			seenInline[inlineStaticKey{kind: "route_config", name: rc.GetName(), hash: rcHash}] = true
			seenHashOnly[staticHashKey{kind: "route_config", hash: rcHash}] = true
		}
	}

	for ci, fc := range l.GetFilterChains() {
		inspectChain(fc, fmt.Sprintf("%s.filter_chains[%d]", listenerPrefix, ci))
	}
	if dfc := l.GetDefaultFilterChain(); dfc != nil {
		inspectChain(dfc, listenerPrefix+".default_filter_chain")
	}
}

func unpackAnyWithRegistry(a *anypb.Any, reg *SchemaRegistry) (proto.Message, error) {
	if a == nil {
		return nil, fmt.Errorf("nil Any")
	}
	mt, ok := reg.FindMessageByURL(a.GetTypeUrl())
	if !ok {
		return nil, fmt.Errorf("unregistered type %q", a.GetTypeUrl())
	}
	msg := mt.New().Interface()
	if err := proto.Unmarshal(a.GetValue(), msg); err != nil {
		return nil, err
	}
	return msg, nil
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
	sort.Slice(overlays, func(i, j int) bool {
		return overlays[i].ProtoPath < overlays[j].ProtoPath
	})
}

func resourceKindPriority(msg proto.Message) int {
	switch string(msg.ProtoReflect().Descriptor().FullName()) {
	case listenerFullName:
		return 0
	case routeConfigFullName:
		return 1
	case clusterFullName:
		return 2
	case endpointsFullName:
		return 3
	case secretFullName:
		return 4
	case scopedRouteFullName:
		return 5
	default:
		return 6
	}
}

func extractResourceName(msg proto.Message) string {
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
