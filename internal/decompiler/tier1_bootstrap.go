package decompiler

import (
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	metricsv3 "github.com/envoyproxy/go-control-plane/envoy/config/metrics/v3"
	"github.com/envoy-little-lang/ell/internal/ir"
)

func (l *liftContext) liftBootstrapIntoDocument(doc *ir.IRDocument, b *bootstrapv3.Bootstrap, protoPath string) {
	if b == nil {
		return
	}
	ft := newFieldTracker(b)
	bn := &ir.BootstrapNode{}

	if node := b.GetNode(); node != nil {
		ft.markByName("node")
		bn.Node = l.liftNode(node, joinProtoPath(protoPath, "node"))
	}

	if admin := b.GetAdmin(); admin != nil {
		ft.markByName("admin")
		bn.Admin = l.liftAdmin(admin, joinProtoPath(protoPath, "admin"))
	}

	if dr := b.GetDynamicResources(); dr != nil {
		ft.markByName("dynamic_resources")
		bn.DynamicResources = l.liftDynamicResources(dr, joinProtoPath(protoPath, "dynamic_resources"))
	}

	if lr := b.GetLayeredRuntime(); lr != nil {
		ft.markByName("layered_runtime")
		bn.LayeredRuntime = l.liftTypedMessage(lr.ProtoReflect(), "", joinProtoPath(protoPath, "layered_runtime"))
	}

	if sinks := b.GetStatsSinks(); len(sinks) > 0 {
		ft.markByName("stats_sinks")
		for i, sink := range sinks {
			if sink == nil {
				continue
			}
			bn.StatsSinks = append(bn.StatsSinks, l.liftStatsSink(sink, joinIndexPath(protoPath, "stats_sinks", i)))
		}
	}

	if exts := b.GetBootstrapExtensions(); len(exts) > 0 {
		ft.markByName("bootstrap_extensions")
		for i, ext := range exts {
			if ext == nil {
				continue
			}
			bn.BootstrapExtensions = append(bn.BootstrapExtensions, l.liftTypedExtensionConfig(ext, joinIndexPath(protoPath, "bootstrap_extensions", i)))
		}
	}

	if om := b.GetOverloadManager(); om != nil {
		ft.markByName("overload_manager")
		bn.OverloadManager = l.liftTypedMessage(om.ProtoReflect(), "", joinProtoPath(protoPath, "overload_manager"))
	}

	// Promote static_resources.{listeners, clusters, secrets} to top-level IRDocument.Resources
	// while preserving exact static_resources.* ProtoPaths for overlayIndex lookup.
	promotedAny := false
	if sr := b.GetStaticResources(); sr != nil {
		srPath := joinProtoPath(protoPath, "static_resources")
		srFT := newFieldTracker(sr)

		if !srFT.hasUnknownBytes() {
			if len(sr.GetListeners()) > 0 {
				srFT.markByName("listeners")
				for i, lis := range sr.GetListeners() {
					if lis == nil {
						continue
					}
					lPath := joinIndexPath(srPath, "listeners", i)
					spec := l.liftListener(lis, lPath)
					doc.Resources = append(doc.Resources, &ir.ResourceNode{
						Kind: ir.KindListener,
						Name: lis.GetName(),
						Spec: spec,
					})
					promotedAny = true
				}
			}

			if len(sr.GetClusters()) > 0 {
				srFT.markByName("clusters")
				for i, cl := range sr.GetClusters() {
					if cl == nil {
						continue
					}
					cPath := joinIndexPath(srPath, "clusters", i)
					spec := l.liftCluster(cl, cPath)
					doc.Resources = append(doc.Resources, &ir.ResourceNode{
						Kind: ir.KindCluster,
						Name: cl.GetName(),
						Spec: spec,
					})
					promotedAny = true
				}
			}

			if len(sr.GetSecrets()) > 0 {
				srFT.markByName("secrets")
				for i, sec := range sr.GetSecrets() {
					if sec == nil {
						continue
					}
					sPath := joinIndexPath(srPath, "secrets", i)
					spec := l.liftSecret(sec, sPath)
					doc.Resources = append(doc.Resources, &ir.ResourceNode{
						Kind: ir.KindSecret,
						Name: sec.GetName(),
						Spec: spec,
					})
					promotedAny = true
				}
			}

			residual := srFT.collectResidualEntries(l, srPath)
			if promotedAny || len(residual) > 0 {
				ft.markByName("static_resources")
				if len(residual) > 0 {
					appendNestedResidual(l, &bn.Passthrough, b.ProtoReflect().Descriptor().FullName(), "static_resources", residual)
				}
			}
		}
	}

	ft.finalize(l, &bn.Passthrough, protoPath)

	// Only attach BootstrapNode if it has content (or if no resources were promoted
	// so an empty Bootstrap{} still produces a valid document).
	if !isBootstrapNodeEmpty(bn) || (!promotedAny && len(doc.Resources) == 0) {
		l.stats.Tier1Nodes++
		doc.Bootstrap = bn
	}
}

func isBootstrapNodeEmpty(bn *ir.BootstrapNode) bool {
	return bn == nil || (bn.Node == nil &&
		bn.Admin == nil &&
		bn.DynamicResources == nil &&
		bn.LayeredRuntime == nil &&
		len(bn.StatsSinks) == 0 &&
		len(bn.BootstrapExtensions) == 0 &&
		bn.OverloadManager == nil &&
		len(bn.ExtraFields) == 0 &&
		len(bn.RawFields) == 0 &&
		len(bn.UnknownFields) == 0)
}

func (l *liftContext) liftNode(n *corev3.Node, protoPath string) *ir.NodeSpec {
	ft := newFieldTracker(n)
	out := &ir.NodeSpec{}

	if n.Id != "" {
		ft.markByName("id")
		out.ID = n.Id
	}
	if n.Cluster != "" {
		ft.markByName("cluster")
		out.Cluster = n.Cluster
	}
	if n.Locality != nil {
		ft.markByName("locality")
		out.Locality = l.liftLocalityID(n.Locality, joinProtoPath(protoPath, "locality"))
	}
	if n.Metadata != nil && len(n.Metadata.ProtoReflect().GetUnknown()) == 0 {
		ft.markByName("metadata")
		out.Metadata = liftStructPB(n.Metadata)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftAdmin(a *bootstrapv3.Admin, protoPath string) *ir.AdminSpec {
	ft := newFieldTracker(a)
	out := &ir.AdminSpec{}

	if a.Address != nil {
		ft.markByName("address")
		out.Address = l.liftAddress(a.Address, joinProtoPath(protoPath, "address"))
	}
	if len(a.AccessLog) > 0 {
		ft.markByName("access_log")
		for i, al := range a.AccessLog {
			if al == nil {
				continue
			}
			out.AccessLogs = append(out.AccessLogs, l.liftAccessLog(al, joinIndexPath(protoPath, "access_log", i)))
		}
	}
	if a.AccessLogPath != "" {
		ft.markByName("access_log_path")
		out.AccessLogPath = a.AccessLogPath
	}
	if a.ProfilePath != "" {
		ft.markByName("profile_path")
		out.ProfilePath = a.ProfilePath
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftDynamicResources(dr *bootstrapv3.Bootstrap_DynamicResources, protoPath string) *ir.DynamicResourcesSpec {
	ft := newFieldTracker(dr)
	out := &ir.DynamicResourcesSpec{}

	if dr.LdsConfig != nil {
		ft.markByName("lds_config")
		out.LDSConfig = l.liftTypedMessage(dr.LdsConfig.ProtoReflect(), "", joinProtoPath(protoPath, "lds_config"))
	}
	if dr.CdsConfig != nil {
		ft.markByName("cds_config")
		out.CDSConfig = l.liftTypedMessage(dr.CdsConfig.ProtoReflect(), "", joinProtoPath(protoPath, "cds_config"))
	}
	if dr.AdsConfig != nil {
		ft.markByName("ads_config")
		out.ADSConfig = l.liftTypedMessage(dr.AdsConfig.ProtoReflect(), "", joinProtoPath(protoPath, "ads_config"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftStatsSink(sink *metricsv3.StatsSink, protoPath string) *ir.GenericExtensionSpec {
	ft := newFieldTracker(sink)
	out := &ir.GenericExtensionSpec{}

	if sink.Name != "" {
		ft.markByName("name")
		out.Name = sink.Name
	}
	if tc := sink.GetTypedConfig(); tc != nil {
		ft.markByName("typed_config")
		out.Typed, out.Raw = l.liftAnyExtension(tc, joinProtoPath(protoPath, "typed_config"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftTypedExtensionConfig(ext *corev3.TypedExtensionConfig, protoPath string) *ir.GenericExtensionSpec {
	ft := newFieldTracker(ext)
	out := &ir.GenericExtensionSpec{}

	if ext.Name != "" {
		ft.markByName("name")
		out.Name = ext.Name
	}
	if tc := ext.GetTypedConfig(); tc != nil {
		ft.markByName("typed_config")
		out.Typed, out.Raw = l.liftAnyExtension(tc, joinProtoPath(protoPath, "typed_config"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}
