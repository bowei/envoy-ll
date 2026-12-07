package compiler

import (
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

var tier1HTTPFilterNames = map[string]bool{
	"router":          true,
	"cors":            true,
	"rbac":            true,
	"ext_authz":       true,
	"jwt_authn":       true,
	"local_ratelimit": true,
	"lua":             true,
	"compressor":      true,
	"fault":           true,
	"health_check":    true,
	"grpc_web":        true,
}

var tier1ListenerFilterNames = map[string]bool{
	"tls_inspector":  true,
	"http_inspector": true,
	"proxy_protocol": true,
}

// --- Bootstrap ---

func (l *lowerer) lowerBootstrapBlock(blk *syntax.Block) *ir.BootstrapNode {
	b := &ir.BootstrapNode{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "bootstrap") {
				continue
			}
			if l.tryLowerExtraAttr("envoy.config.bootstrap.v3.Bootstrap", it, &b.Passthrough) {
				continue
			}
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "use child blocks (node, admin, dynamic_resources, layered_runtime, stats_sink, overload_manager, raw, unknown_fields)", "unknown attribute %q in bootstrap block", it.KeyName())
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "node":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if b.Node != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate node block in bootstrap")
					continue
				}
				b.Node = l.lowerNodeBlock(it)
			case "admin":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if b.Admin != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate admin block in bootstrap")
					continue
				}
				b.Admin = l.lowerAdminBlock(it)
			case "dynamic_resources":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if b.DynamicResources != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate dynamic_resources block in bootstrap")
					continue
				}
				b.DynamicResources = l.lowerDynamicResourcesBlock(it)
			case "layered_runtime":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if b.LayeredRuntime != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate layered_runtime block in bootstrap")
					continue
				}
				b.LayeredRuntime = l.lowerTypedItems("type.googleapis.com/envoy.config.bootstrap.v3.LayeredRuntime", it.Items, it.Span)
			case "stats_sink":
				if !l.expectLabelsAllowFolded(it, 1, 1) {
					continue
				}
				b.StatsSinks = append(b.StatsSinks, l.lowerGenericExtensionBlock(it, it.LabelValues()[0]))
			case "bootstrap_extension":
				if !l.expectLabelsAllowFolded(it, 1, 1) {
					continue
				}
				b.BootstrapExtensions = append(b.BootstrapExtensions, l.lowerGenericExtensionBlock(it, it.LabelValues()[0]))
			case "overload_manager":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if b.OverloadManager != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate overload_manager block in bootstrap")
					continue
				}
				b.OverloadManager = l.lowerTypedItems("type.googleapis.com/envoy.config.overload.v3.OverloadManager", it.Items, it.Span)
			case "raw":
				l.lowerRawBlock(it, &b.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &b.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.bootstrap.v3.Bootstrap", it, &b.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: node, admin, dynamic_resources, layered_runtime, stats_sink, bootstrap_extension, overload_manager, raw, unknown_fields", "unknown block %q in bootstrap", it.Type.Raw)
			}
		}
	}
	return b
}

func (l *lowerer) lowerNodeBlock(blk *syntax.Block) *ir.NodeSpec {
	n := &ir.NodeSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "node") {
				continue
			}
			switch it.KeyName() {
			case "id":
				if s, ok := l.expectString(it.Value, "id"); ok {
					n.ID = s
				}
			case "cluster":
				if s, ok := l.expectString(it.Value, "cluster"); ok {
					n.Cluster = s
				}
			case "metadata":
				if ov, ok := l.expectObjectValue(it.Value, "metadata"); ok {
					n.Metadata = ov
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.core.v3.Node", it, &n.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: id, cluster, metadata", "unknown attribute %q in node block", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "locality":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if n.Locality != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate locality block in node")
					continue
				}
				n.Locality = l.lowerLocalityIDBlock(it)
			case "metadata":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				n.Metadata = l.lowerBlockAsObjectValue(it)
			case "raw":
				l.lowerRawBlock(it, &n.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &n.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.Node", it, &n.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in node", it.Type.Raw)
			}
		}
	}
	return n
}

func (l *lowerer) lowerLocalityIDBlock(blk *syntax.Block) *ir.LocalityIDSpec {
	loc := &ir.LocalityIDSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "locality") {
				continue
			}
			switch it.KeyName() {
			case "region":
				if s, ok := l.expectString(it.Value, "region"); ok {
					loc.Region = s
				}
			case "zone":
				if s, ok := l.expectString(it.Value, "zone"); ok {
					loc.Zone = s
				}
			case "sub_zone":
				if s, ok := l.expectString(it.Value, "sub_zone"); ok {
					loc.SubZone = s
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.core.v3.Locality", it, &loc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: region, zone, sub_zone", "unknown attribute %q in locality", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &loc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &loc.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.Locality", it, &loc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in locality", it.Type.Raw)
			}
		}
	}
	return loc
}

func (l *lowerer) lowerAdminBlock(blk *syntax.Block) *ir.AdminSpec {
	a := &ir.AdminSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "admin") {
				continue
			}
			switch it.KeyName() {
			case "address":
				if a.Address != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate address in admin block")
					continue
				}
				a.Address = l.lowerAddressExpr(it.Value)
			case "access_log_path":
				if s, ok := l.expectString(it.Value, "access_log_path"); ok {
					a.AccessLogPath = s
				}
			case "profile_path":
				if s, ok := l.expectString(it.Value, "profile_path"); ok {
					a.ProfilePath = s
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.bootstrap.v3.Admin", it, &a.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: address, access_log_path, profile_path", "unknown attribute %q in admin block", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "address":
				if a.Address != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate address in admin block")
					continue
				}
				a.Address = l.lowerAddressBlock(it)
			case "access_log":
				if al := l.lowerAccessLogBlock(it); al != nil {
					a.AccessLogs = append(a.AccessLogs, al)
				}
			case "raw":
				l.lowerRawBlock(it, &a.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &a.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.bootstrap.v3.Admin", it, &a.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in admin block", it.Type.Raw)
			}
		}
	}
	return a
}

func (l *lowerer) lowerDynamicResourcesBlock(blk *syntax.Block) *ir.DynamicResourcesSpec {
	dr := &ir.DynamicResourcesSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "dynamic_resources") {
				continue
			}
			if l.tryLowerExtraAttr("envoy.config.bootstrap.v3.Bootstrap.DynamicResources", it, &dr.Passthrough) {
				continue
			}
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "use lds_config, cds_config, ads_config blocks", "unknown attribute %q in dynamic_resources", it.KeyName())
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "lds_config":
				if l.expectLabels(it, 0, 0) {
					dr.LDSConfig = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.ConfigSource", it.Items, it.Span)
				}
			case "cds_config":
				if l.expectLabels(it, 0, 0) {
					dr.CDSConfig = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.ConfigSource", it.Items, it.Span)
				}
			case "ads_config":
				if l.expectLabels(it, 0, 0) {
					dr.ADSConfig = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.ApiConfigSource", it.Items, it.Span)
				}
			case "raw":
				l.lowerRawBlock(it, &dr.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &dr.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.bootstrap.v3.Bootstrap.DynamicResources", it, &dr.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: lds_config, cds_config, ads_config, raw, unknown_fields", "unknown block %q in dynamic_resources", it.Type.Raw)
			}
		}
	}
	return dr
}

func (l *lowerer) lowerGenericExtensionBlock(blk *syntax.Block, name string) *ir.GenericExtensionSpec {
	ge := &ir.GenericExtensionSpec{Name: name, Span: blk.Span}
	if !blk.FoldedType.IsZero() {
		ge.Typed, ge.Raw = l.lowerFoldedExtensionConfig(blk)
		return ge
	}
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in %s block", it.KeyName(), blk.Type.Raw)
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "typed":
				if ge.Typed != nil || ge.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config blocks in %s", blk.Type.Raw)
				} else {
					ge.Typed = l.lowerTypedBlock(it)
				}
			case "any":
				if ge.Typed != nil || ge.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config blocks in %s", blk.Type.Raw)
				} else {
					ge.Raw = l.lowerAnyBlock(it)
				}
			case "any_raw":
				if ge.Typed != nil || ge.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config blocks in %s", blk.Type.Raw)
				} else {
					ge.Raw = l.lowerAnyRawBlock(it)
				}
			case "raw":
				l.lowerRawBlock(it, &ge.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &ge.Passthrough)
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in %s", it.Type.Raw, blk.Type.Raw)
			}
		}
	}
	return ge
}

// --- Listener (LDS) ---

func (l *lowerer) lowerListenerBlock(blk *syntax.Block) *ir.ListenerSpec {
	ls := &ir.ListenerSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if it.KeyName() == "additional_address" {
				if addr := l.lowerAddressExpr(it.Value); addr != nil {
					ls.AdditionalAddresses = append(ls.AdditionalAddresses, addr)
				}
				continue
			}
			if !l.checkDupAttr(seen, it, "listener") {
				continue
			}
			switch it.KeyName() {
			case "stat_prefix":
				if s, ok := l.expectString(it.Value, "stat_prefix"); ok {
					ls.StatPrefix = s
				}
			case "address":
				if ls.Address != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate address in listener")
					continue
				}
				ls.Address = l.lowerAddressExpr(it.Value)
			case "listener_filters_timeout":
				if d, ok := l.expectDuration(it.Value, "listener_filters_timeout"); ok {
					ls.ListenerFiltersTimeout = d
				}
			case "continue_on_listener_filters_timeout":
				if b, ok := l.expectBool(it.Value, "continue_on_listener_filters_timeout"); ok {
					ls.ContinueOnListenerFiltersTimeout = b
				}
			case "per_connection_buffer_limit", "per_connection_buffer_limit_bytes":
				if u, ok := l.expectUint32OrByteSize(it.Value, it.KeyName()); ok {
					ls.PerConnectionBufferLimit = &u
				}
			case "enable_reuse_port":
				if b, ok := l.expectBool(it.Value, "enable_reuse_port"); ok {
					ls.EnableReusePort = &b
				}
			case "transparent":
				if b, ok := l.expectBool(it.Value, "transparent"); ok {
					ls.Transparent = &b
				}
			case "freebind":
				if b, ok := l.expectBool(it.Value, "freebind"); ok {
					ls.Freebind = &b
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.listener.v3.Listener", it, &ls.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: stat_prefix, address, additional_address, listener_filters_timeout, continue_on_listener_filters_timeout, per_connection_buffer_limit, enable_reuse_port, transparent, freebind", "unknown attribute %q in listener", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "address":
				if ls.Address != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate address in listener")
					continue
				}
				ls.Address = l.lowerAddressBlock(it)
			case "additional_address":
				if addr := l.lowerAddressBlock(it); addr != nil {
					ls.AdditionalAddresses = append(ls.AdditionalAddresses, addr)
				}
			case "internal_listener":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if ls.InternalListener != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate internal_listener in listener")
					continue
				}
				ls.InternalListener = l.lowerEmptySpecBlock(it, "envoy.config.listener.v3.Listener.InternalListenerConfig")
			case "listener_filter":
				if lf := l.lowerListenerFilterBlock(it); lf != nil {
					ls.ListenerFilters = append(ls.ListenerFilters, lf)
				}
			case "access_log":
				if al := l.lowerAccessLogBlock(it); al != nil {
					ls.AccessLogs = append(ls.AccessLogs, al)
				}
			case "filter_chain":
				if fc := l.lowerFilterChainBlock(it); fc != nil {
					ls.FilterChains = append(ls.FilterChains, fc)
				}
			case "default_filter_chain":
				if ls.DefaultFilterChain != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate default_filter_chain in listener")
					continue
				}
				ls.DefaultFilterChain = l.lowerFilterChainBlock(it)
			case "raw":
				l.lowerRawBlock(it, &ls.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &ls.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.listener.v3.Listener", it, &ls.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: address, additional_address, internal_listener, listener_filter, access_log, filter_chain, default_filter_chain, raw, unknown_fields", "unknown block %q in listener", it.Type.Raw)
			}
		}
	}
	return ls
}

func (l *lowerer) lowerEmptySpecBlock(blk *syntax.Block, protoFullName string) *ir.EmptySpec {
	es := &ir.EmptySpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, blk.Type.Raw) {
				continue
			}
			if protoFullName != "" && l.tryLowerExtraAttr(protoFullName, it, &es.Passthrough) {
				continue
			}
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in %s", it.KeyName(), blk.Type.Raw)
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &es.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &es.Passthrough)
			default:
				if protoFullName != "" && l.tryLowerExtraBlock(protoFullName, it, &es.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in %s", it.Type.Raw, blk.Type.Raw)
			}
		}
	}
	return es
}

func (l *lowerer) lowerListenerFilterBlock(blk *syntax.Block) *ir.ListenerFilterSpec {
	if !l.expectLabelsAllowFolded(blk, 1, 1) {
		return nil
	}
	label := blk.LabelValues()[0]
	lf := &ir.ListenerFilterSpec{Span: blk.Span}
	if !blk.FoldedType.IsZero() {
		lf.FilterName = label
		lf.Typed, lf.Raw = l.lowerFoldedExtensionConfig(blk)
		return lf
	}

	isTier1 := tier1ListenerFilterNames[label]
	var typeURL string
	if isTier1 {
		lf.ShortName = label
		typeURL, _ = l.reg.TypeURLForShortName(label)
	} else {
		lf.FilterName = label
	}

	var configFields []ir.FieldEntry
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "listener_filter") {
				continue
			}
			switch it.KeyName() {
			case "filter_name":
				if s, ok := l.expectString(it.Value, "filter_name"); ok {
					lf.FilterName = s
				}
			default:
				if isTier1 {
					if v := l.lowerValue(it.Value); v != nil {
						fe := expandDottedAttr(it, v)
						l.mergeFieldEntry(&configFields, fe, "listener_filter "+label)
					}
				} else if l.tryLowerExtraAttr("envoy.config.listener.v3.ListenerFilter", it, &lf.Passthrough) {
					continue
				} else {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "use typed/any/any_raw block inside generic listener_filter", "unknown attribute %q in listener_filter %q", it.KeyName(), label)
				}
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "typed":
				if lf.Typed != nil || lf.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in listener_filter")
				} else {
					lf.Typed = l.lowerTypedBlock(it)
				}
			case "any":
				if lf.Typed != nil || lf.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in listener_filter")
				} else {
					lf.Raw = l.lowerAnyBlock(it)
				}
			case "any_raw":
				if lf.Typed != nil || lf.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in listener_filter")
				} else {
					lf.Raw = l.lowerAnyRawBlock(it)
				}
			case "filter_disabled":
				if l.expectLabels(it, 0, 0) {
					lf.FilterDisabled = l.lowerTypedItems("type.googleapis.com/envoy.config.listener.v3.ListenerFilterChainMatchPredicate", it.Items, it.Span)
				}
			case "raw":
				l.lowerRawBlock(it, &lf.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &lf.Passthrough)
			default:
				if isTier1 {
					if l.expectLabels(it, 0, 0) {
						configFields = append(configFields, ir.FieldEntry{Name: it.Type.Raw, Value: l.lowerBlockAsObjectValue(it), Span: it.Span})
					}
				} else if l.tryLowerExtraBlock("envoy.config.listener.v3.ListenerFilter", it, &lf.Passthrough) {
					continue
				} else {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in listener_filter", it.Type.Raw)
				}
			}
		}
	}

	if isTier1 && lf.Typed == nil && lf.Raw == nil {
		if len(configFields) > 0 {
			lf.Typed = &ir.TypedMessage{
				TypeURL: typeURL,
				Fields:  configFields,
				Span:    blk.Span,
			}
		} else {
			lf.HasEmptyConfig = true
		}
	}
	return lf
}

func (l *lowerer) lowerFilterChainBlock(blk *syntax.Block) *ir.FilterChainSpec {
	if !l.expectLabels(blk, 0, 1) {
		return nil
	}
	fc := &ir.FilterChainSpec{Span: blk.Span}
	if len(blk.Labels) == 1 {
		fc.Name = blk.LabelValues()[0]
	}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "filter_chain") {
				continue
			}
			switch it.KeyName() {
			case "name":
				if s, ok := l.expectString(it.Value, "name"); ok {
					fc.Name = s
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.listener.v3.FilterChain", it, &fc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: name", "unknown attribute %q in filter_chain", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "match":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if fc.Match != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate match block in filter_chain")
					continue
				}
				fc.Match = l.lowerFilterChainMatchBlock(it)
			case "tls":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if fc.TransportSocket != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify either tls {} or transport_socket {}, not both", "conflicting transport socket in filter_chain")
					continue
				}
				fc.TransportSocket = l.lowerTlsTransportSocketBlock(it, true)
			case "transport_socket":
				if fc.TransportSocket != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify either tls {} or transport_socket {}, not both", "conflicting transport socket in filter_chain")
					continue
				}
				fc.TransportSocket = l.lowerGenericTransportSocketBlock(it)
			case "http_connection_manager":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				hcm := l.lowerHCMBlock(it)
				fc.Filters = append(fc.Filters, &ir.NetworkFilterSpec{
					Kind:       ir.NetworkFilterHCM,
					FilterName: hcm.FilterName,
					HCM:        hcm,
					Span:       it.Span,
				})
			case "tcp_proxy":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				tp := l.lowerTcpProxyBlock(it)
				fc.Filters = append(fc.Filters, &ir.NetworkFilterSpec{
					Kind:       ir.NetworkFilterTcpProxy,
					FilterName: tp.FilterName,
					TcpProxy:   tp,
					Span:       it.Span,
				})
			case "network_filter":
				if nf := l.lowerGenericNetworkFilterBlock(it); nf != nil {
					fc.Filters = append(fc.Filters, nf)
				}
			case "raw":
				l.lowerRawBlock(it, &fc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &fc.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.listener.v3.FilterChain", it, &fc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: match, tls, transport_socket, http_connection_manager, tcp_proxy, network_filter, raw, unknown_fields", "unknown block %q in filter_chain", it.Type.Raw)
			}
		}
	}
	return fc
}

func (l *lowerer) lowerFilterChainMatchBlock(blk *syntax.Block) *ir.FilterChainMatchSpec {
	m := &ir.FilterChainMatchSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "filter_chain.match") {
				continue
			}
			switch it.KeyName() {
			case "destination_port":
				if p, ok := l.expectPort(it.Value, "destination_port"); ok {
					m.DestinationPort = &p
				}
			case "server_names":
				if list, ok := l.expectStringList(it.Value, "server_names"); ok {
					m.ServerNames = list
				}
			case "transport_protocol":
				if s, ok := l.expectString(it.Value, "transport_protocol"); ok {
					m.TransportProtocol = s
				}
			case "application_protocols":
				if list, ok := l.expectStringList(it.Value, "application_protocols"); ok {
					m.ApplicationProtocols = list
				}
			case "source_ports":
				if list, ok := l.expectUint32List(it.Value, "source_ports"); ok {
					for _, p := range list {
						if p > 65535 {
							l.diags.errf(CodeRangeOverflow, it.Value.NodeSpan(), "", "port must be in [0, 65535]", "source_port %d out of range", p)
						}
					}
					m.SourcePorts = list
				}
			case "address_suffix":
				if s, ok := l.expectString(it.Value, "address_suffix"); ok {
					m.AddressSuffix = s
				}
			case "suffix_len":
				if u, ok := l.expectUint32(it.Value, "suffix_len"); ok {
					m.SuffixLen = &u
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.listener.v3.FilterChainMatch", it, &m.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: destination_port, server_names, transport_protocol, application_protocols, source_ports, address_suffix, suffix_len", "unknown attribute %q in filter_chain.match", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "prefix_range":
				if cr := l.lowerCidrRangeBlock(it); cr != nil {
					m.PrefixRanges = append(m.PrefixRanges, cr)
				}
			case "source_prefix_range":
				if cr := l.lowerCidrRangeBlock(it); cr != nil {
					m.SourcePrefixRanges = append(m.SourcePrefixRanges, cr)
				}
			case "raw":
				l.lowerRawBlock(it, &m.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &m.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.listener.v3.FilterChainMatch", it, &m.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in filter_chain.match", it.Type.Raw)
			}
		}
	}
	return m
}

func (l *lowerer) lowerCidrRangeBlock(blk *syntax.Block) *ir.CidrRangeSpec {
	if !l.expectLabels(blk, 0, 0) {
		return nil
	}
	cr := &ir.CidrRangeSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, blk.Type.Raw) {
				continue
			}
			switch it.KeyName() {
			case "address_prefix":
				if s, ok := l.expectString(it.Value, "address_prefix"); ok {
					cr.AddressPrefix = s
				}
			case "prefix_len":
				if u, ok := l.expectUint32(it.Value, "prefix_len"); ok {
					cr.PrefixLen = &u
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.core.v3.CidrRange", it, &cr.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in %s", it.KeyName(), blk.Type.Raw)
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &cr.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &cr.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.CidrRange", it, &cr.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in %s", it.Type.Raw, blk.Type.Raw)
			}
		}
	}
	return cr
}

// --- TLS & TransportSocket ---

func (l *lowerer) lowerTlsTransportSocketBlock(blk *syntax.Block, isDownstream bool) *ir.TransportSocketSpec {
	tlsProtoName := "envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext"
	if isDownstream {
		tlsProtoName = "envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext"
	}
	tls := &ir.TlsContextSpec{
		IsDownstream: isDownstream,
		Span:         blk.Span,
	}
	ts := &ir.TransportSocketSpec{
		TLS:  tls,
		Span: blk.Span,
	}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "tls") {
				continue
			}
			switch it.KeyName() {
			case "name", "socket_name":
				if s, ok := l.expectString(it.Value, it.KeyName()); ok {
					ts.SocketName = s
				}
			case "sni":
				if isDownstream {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "sni is valid only on upstream cluster tls blocks", "attribute \"sni\" is not valid on downstream listener tls")
					continue
				}
				if s, ok := l.expectString(it.Value, "sni"); ok {
					tls.SNI = s
				}
			case "alpn_protocols":
				if list, ok := l.expectStringList(it.Value, "alpn_protocols"); ok {
					tls.ALPNProtocols = list
				}
			case "min_version":
				if s, ok := l.expectEnumOrString(it.Value, "min_version"); ok {
					tls.MinVersion = s
				}
			case "max_version":
				if s, ok := l.expectEnumOrString(it.Value, "max_version"); ok {
					tls.MaxVersion = s
				}
			case "cipher_suites":
				if list, ok := l.expectStringList(it.Value, "cipher_suites"); ok {
					tls.CipherSuites = list
				}
			case "require_client_certificate":
				if !isDownstream {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "require_client_certificate is valid only on downstream listener tls blocks", "attribute \"require_client_certificate\" is not valid on upstream cluster tls")
					continue
				}
				if b, ok := l.expectBool(it.Value, "require_client_certificate"); ok {
					tls.RequireClientCertificate = &b
				}
			case "allow_renegotiation":
				if isDownstream {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "allow_renegotiation is valid only on upstream cluster tls blocks", "attribute \"allow_renegotiation\" is not valid on downstream listener tls")
					continue
				}
				if b, ok := l.expectBool(it.Value, "allow_renegotiation"); ok {
					tls.AllowRenegotiation = b
				}
			case "certificate_sds":
				if ref, ok := l.expectSDSRef(it.Value, "certificate_sds"); ok {
					tls.CertificateSDS = append(tls.CertificateSDS, ref)
				}
			case "certificates_sds":
				if list, ok := it.Value.(*syntax.ListExpr); ok {
					for _, el := range list.Elements {
						if ref, ok := l.expectSDSRef(el, "certificates_sds"); ok {
							tls.CertificateSDS = append(tls.CertificateSDS, ref)
						}
					}
				} else if ref, ok := l.expectSDSRef(it.Value, "certificates_sds"); ok {
					tls.CertificateSDS = append(tls.CertificateSDS, ref)
				}
			case "validation_sds":
				if tls.Validation != nil || tls.ValidationSDS != nil || tls.CombinedValidation != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify at most one of validation {}, validation_sds, or combined_validation_context {}", "conflicting TLS validation context")
					continue
				}
				if ref, ok := l.expectSDSRef(it.Value, "validation_sds"); ok {
					tls.ValidationSDS = ref
				}
			default:
				if l.tryLowerExtraAttr(tlsProtoName, it, &tls.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: name, sni, alpn_protocols, min_version, max_version, cipher_suites, require_client_certificate, allow_renegotiation, certificate_sds, validation_sds", "unknown attribute %q in tls block", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "certificate":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				tls.Certificates = append(tls.Certificates, l.lowerTlsCertificateBlock(it))
			case "certificate_sds":
				if l.expectLabels(it, 1, 1) {
					tls.CertificateSDS = append(tls.CertificateSDS, l.lowerSDSConfigBlock(it, it.LabelValues()[0]))
				}
			case "validation":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if tls.Validation != nil || tls.ValidationSDS != nil || tls.CombinedValidation != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify at most one of validation {}, validation_sds, or combined_validation_context {}", "conflicting TLS validation context")
					continue
				}
				tls.Validation = l.lowerValidationContextBlock(it)
			case "validation_sds":
				if !l.expectLabels(it, 1, 1) {
					continue
				}
				if tls.Validation != nil || tls.ValidationSDS != nil || tls.CombinedValidation != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify at most one of validation {}, validation_sds, or combined_validation_context {}", "conflicting TLS validation context")
					continue
				}
				tls.ValidationSDS = l.lowerSDSConfigBlock(it, it.LabelValues()[0])
			case "combined_validation_context":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if tls.Validation != nil || tls.ValidationSDS != nil || tls.CombinedValidation != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify at most one of validation {}, validation_sds, or combined_validation_context {}", "conflicting TLS validation context")
					continue
				}
				tls.CombinedValidation = l.lowerCombinedValidationContextBlock(it)
			case "raw":
				l.lowerRawBlock(it, &tls.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &tls.Passthrough)
			default:
				if l.tryLowerExtraBlock(tlsProtoName, it, &tls.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: certificate, certificate_sds, validation, validation_sds, combined_validation_context, raw, unknown_fields", "unknown block %q in tls", it.Type.Raw)
			}
		}
	}
	return ts
}

func (l *lowerer) lowerCombinedValidationContextBlock(blk *syntax.Block) *ir.CombinedValidationContextSpec {
	const protoName = "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext.CombinedCertificateValidationContext"
	cvc := &ir.CombinedValidationContextSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "combined_validation_context") {
				continue
			}
			switch it.KeyName() {
			case "validation_context_sds_secret_config":
				if cvc.ValidationSDS != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate validation_context_sds_secret_config in combined_validation_context")
					continue
				}
				if ref, ok := l.expectSDSRef(it.Value, "validation_context_sds_secret_config"); ok {
					cvc.ValidationSDS = ref
				}
			default:
				if l.tryLowerExtraAttr(protoName, it, &cvc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: validation_context_sds_secret_config", "unknown attribute %q in combined_validation_context", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "default_validation_context":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if cvc.DefaultValidation != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate default_validation_context in combined_validation_context")
					continue
				}
				cvc.DefaultValidation = l.lowerValidationContextBlock(it)
			case "validation_context_sds_secret_config":
				if !l.expectLabels(it, 1, 1) {
					continue
				}
				if cvc.ValidationSDS != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate validation_context_sds_secret_config in combined_validation_context")
					continue
				}
				cvc.ValidationSDS = l.lowerSDSConfigBlock(it, it.LabelValues()[0])
			case "raw":
				l.lowerRawBlock(it, &cvc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &cvc.Passthrough)
			default:
				if l.tryLowerExtraBlock(protoName, it, &cvc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: default_validation_context, validation_context_sds_secret_config, raw, unknown_fields", "unknown block %q in combined_validation_context", it.Type.Raw)
			}
		}
	}
	return cvc
}

func (l *lowerer) lowerSDSConfigBlock(blk *syntax.Block, name string) *ir.SDSRefValue {
	ref := &ir.SDSRefValue{Name: name, Span: blk.Span}
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			if it.Type.Raw == "sds_config" && l.expectLabels(it, 0, 0) {
				ref.SDSConfig = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.ConfigSource", it.Items, it.Span)
			} else {
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in %s", it.Type.Raw, blk.Type.Raw)
			}
		case *syntax.Attribute:
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in %s", it.KeyName(), blk.Type.Raw)
		}
	}
	return ref
}

func (l *lowerer) lowerTlsCertificateBlock(blk *syntax.Block) *ir.TlsCertificateSpec {
	cert := &ir.TlsCertificateSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "certificate") {
				continue
			}
			switch it.KeyName() {
			case "chain", "certificate_chain":
				cert.Chain = l.lowerDataSourceExpr(it.Value, false, it.KeyName())
			case "private_key":
				cert.PrivateKey = l.lowerDataSourceExpr(it.Value, false, "private_key")
			case "password":
				cert.Password = l.lowerDataSourceExpr(it.Value, false, "password")
			case "ocsp_staple":
				cert.OCSPStaple = l.lowerDataSourceExpr(it.Value, false, "ocsp_staple")
			case "watched_directory":
				if cert.WatchedDirectory != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate watched_directory in certificate")
					continue
				}
				if s, ok := l.expectString(it.Value, "watched_directory"); ok {
					cert.WatchedDirectory = &ir.TypedMessage{
						TypeURL: "type.googleapis.com/envoy.config.core.v3.WatchedDirectory",
						Fields:  []ir.FieldEntry{{Name: "path", Value: &ir.StringValue{Val: s, Span: it.Span}, Span: it.Span}},
						Span:    it.Span,
					}
				}
			default:
				if l.tryLowerExtraAttr("envoy.extensions.transport_sockets.tls.v3.TlsCertificate", it, &cert.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: chain, private_key, password, ocsp_staple, watched_directory", "unknown attribute %q in certificate", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "chain", "certificate_chain":
				if l.expectLabels(it, 0, 0) {
					cert.Chain = l.lowerDataSourceBlock(it)
				}
			case "private_key":
				if l.expectLabels(it, 0, 0) {
					cert.PrivateKey = l.lowerDataSourceBlock(it)
				}
			case "password":
				if l.expectLabels(it, 0, 0) {
					cert.Password = l.lowerDataSourceBlock(it)
				}
			case "ocsp_staple":
				if l.expectLabels(it, 0, 0) {
					cert.OCSPStaple = l.lowerDataSourceBlock(it)
				}
			case "watched_directory":
				if l.expectLabels(it, 0, 0) {
					if cert.WatchedDirectory != nil {
						l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate watched_directory in certificate")
						continue
					}
					cert.WatchedDirectory = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.WatchedDirectory", it.Items, it.Span)
				}
			case "raw":
				l.lowerRawBlock(it, &cert.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &cert.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.extensions.transport_sockets.tls.v3.TlsCertificate", it, &cert.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in certificate", it.Type.Raw)
			}
		}
	}
	return cert
}

func (l *lowerer) lowerValidationContextBlock(blk *syntax.Block) *ir.ValidationContextSpec {
	vc := &ir.ValidationContextSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "validation") {
				continue
			}
			switch it.KeyName() {
			case "trusted_ca":
				vc.TrustedCA = l.lowerDataSourceExpr(it.Value, false, "trusted_ca")
			case "crl":
				vc.CRL = l.lowerDataSourceExpr(it.Value, false, "crl")
			case "only_verify_leaf_cert_crl":
				if b, ok := l.expectBool(it.Value, "only_verify_leaf_cert_crl"); ok {
					vc.OnlyVerifyLeafCertCRL = b
				}
			case "watched_directory":
				if vc.WatchedDirectory != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate watched_directory in validation")
					continue
				}
				if s, ok := l.expectString(it.Value, "watched_directory"); ok {
					vc.WatchedDirectory = &ir.TypedMessage{
						TypeURL: "type.googleapis.com/envoy.config.core.v3.WatchedDirectory",
						Fields:  []ir.FieldEntry{{Name: "path", Value: &ir.StringValue{Val: s, Span: it.Span}, Span: it.Span}},
						Span:    it.Span,
					}
				}
			default:
				if l.tryLowerExtraAttr("envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext", it, &vc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: trusted_ca, crl, only_verify_leaf_cert_crl, watched_directory", "unknown attribute %q in validation", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "trusted_ca":
				if l.expectLabels(it, 0, 0) {
					vc.TrustedCA = l.lowerDataSourceBlock(it)
				}
			case "crl":
				if l.expectLabels(it, 0, 0) {
					vc.CRL = l.lowerDataSourceBlock(it)
				}
			case "match_typed_subject_alt_name", "match_typed_subject_alt_names":
				if l.expectLabels(it, 0, 0) {
					vc.MatchTypedSubjectAltNames = append(vc.MatchTypedSubjectAltNames, l.lowerTypedItems("type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.SubjectAltNameMatcher", it.Items, it.Span))
				}
			case "watched_directory":
				if l.expectLabels(it, 0, 0) {
					if vc.WatchedDirectory != nil {
						l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate watched_directory in validation")
						continue
					}
					vc.WatchedDirectory = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.WatchedDirectory", it.Items, it.Span)
				}
			case "raw":
				l.lowerRawBlock(it, &vc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &vc.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext", it, &vc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in validation", it.Type.Raw)
			}
		}
	}
	return vc
}

func (l *lowerer) lowerGenericTransportSocketBlock(blk *syntax.Block) *ir.TransportSocketSpec {
	if !l.expectLabelsAllowFolded(blk, 1, 1) {
		return nil
	}
	ts := &ir.TransportSocketSpec{
		SocketName: blk.LabelValues()[0],
		Span:       blk.Span,
	}
	if !blk.FoldedType.IsZero() {
		ts.Typed, ts.Raw = l.lowerFoldedExtensionConfig(blk)
		return ts
	}
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in transport_socket", it.KeyName())
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "typed":
				if ts.Typed != nil || ts.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in transport_socket")
				} else {
					ts.Typed = l.lowerTypedBlock(it)
				}
			case "any":
				if ts.Typed != nil || ts.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in transport_socket")
				} else {
					ts.Raw = l.lowerAnyBlock(it)
				}
			case "any_raw":
				if ts.Typed != nil || ts.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in transport_socket")
				} else {
					ts.Raw = l.lowerAnyRawBlock(it)
				}
			case "raw":
				l.lowerRawBlock(it, &ts.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &ts.Passthrough)
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in transport_socket", it.Type.Raw)
			}
		}
	}
	return ts
}

func (l *lowerer) lowerGenericNetworkFilterBlock(blk *syntax.Block) *ir.NetworkFilterSpec {
	if !l.expectLabelsAllowFolded(blk, 1, 1) {
		return nil
	}
	nf := &ir.NetworkFilterSpec{
		Kind:       ir.NetworkFilterGeneric,
		FilterName: blk.LabelValues()[0],
		Span:       blk.Span,
	}
	if !blk.FoldedType.IsZero() {
		nf.Typed, nf.Raw = l.lowerFoldedExtensionConfig(blk)
		return nf
	}
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in network_filter", it.KeyName())
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "typed":
				if nf.Typed != nil || nf.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in network_filter")
				} else {
					nf.Typed = l.lowerTypedBlock(it)
				}
			case "any":
				if nf.Typed != nil || nf.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in network_filter")
				} else {
					nf.Raw = l.lowerAnyBlock(it)
				}
			case "any_raw":
				if nf.Typed != nil || nf.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in network_filter")
				} else {
					nf.Raw = l.lowerAnyRawBlock(it)
				}
			case "raw":
				l.lowerRawBlock(it, &nf.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &nf.Passthrough)
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in network_filter", it.Type.Raw)
			}
		}
	}
	return nf
}

// --- HTTP Connection Manager & AccessLog & HTTP Filters ---

func (l *lowerer) lowerHCMBlock(blk *syntax.Block) *ir.HttpConnectionManagerSpec {
	h := &ir.HttpConnectionManagerSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "http_connection_manager") {
				continue
			}
			switch it.KeyName() {
			case "filter_name":
				if s, ok := l.expectString(it.Value, "filter_name"); ok {
					h.FilterName = s
				}
			case "stat_prefix":
				if s, ok := l.expectString(it.Value, "stat_prefix"); ok {
					h.StatPrefix = s
				}
			case "codec_type":
				if s, ok := l.expectEnumOrString(it.Value, "codec_type"); ok {
					h.CodecType = s
				}
			case "use_remote_address":
				if b, ok := l.expectBool(it.Value, "use_remote_address"); ok {
					h.UseRemoteAddress = &b
				}
			case "xff_num_trusted_hops":
				if u, ok := l.expectUint32(it.Value, "xff_num_trusted_hops"); ok {
					h.XffNumTrustedHops = u
				}
			case "stream_idle_timeout":
				if d, ok := l.expectDuration(it.Value, "stream_idle_timeout"); ok {
					h.StreamIdleTimeout = d
				}
			case "request_timeout":
				if d, ok := l.expectDuration(it.Value, "request_timeout"); ok {
					h.RequestTimeout = d
				}
			case "request_headers_timeout":
				if d, ok := l.expectDuration(it.Value, "request_headers_timeout"); ok {
					h.RequestHeadersTimeout = d
				}
			case "drain_timeout":
				if d, ok := l.expectDuration(it.Value, "drain_timeout"); ok {
					h.DrainTimeout = d
				}
			case "delayed_close_timeout":
				if d, ok := l.expectDuration(it.Value, "delayed_close_timeout"); ok {
					h.DelayedCloseTimeout = d
				}
			case "server_name":
				if s, ok := l.expectString(it.Value, "server_name"); ok {
					h.ServerName = s
				}
			case "generate_request_id":
				if b, ok := l.expectBool(it.Value, "generate_request_id"); ok {
					h.GenerateRequestID = &b
				}
			default:
				if l.tryLowerExtraAttr("envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager", it, &h.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in http_connection_manager", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "route_config":
				if !l.expectLabels(it, 0, 1) {
					continue
				}
				if h.RouteConfig != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate route_config in http_connection_manager")
					continue
				}
				name := ""
				if len(it.Labels) == 1 {
					name = it.LabelValues()[0]
				}
				h.RouteConfig = l.lowerRouteConfigBlock(it, name)
			case "rds":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if h.RDS != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate rds block in http_connection_manager")
					continue
				}
				h.RDS = l.lowerRdsBlock(it)
			case "access_log":
				if al := l.lowerAccessLogBlock(it); al != nil {
					h.AccessLogs = append(h.AccessLogs, al)
				}
			case "http_filters":
				if l.expectLabels(it, 0, 0) {
					h.HttpFilters = append(h.HttpFilters, l.lowerHttpFiltersBlock(it)...)
				}
			case "upgrade_config":
				if uc := l.lowerUpgradeConfigBlock(it); uc != nil {
					h.UpgradeConfigs = append(h.UpgradeConfigs, uc)
				}
			case "common_http_protocol_options":
				if l.expectLabels(it, 0, 0) {
					h.CommonHttpProtocolOptions = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.HttpProtocolOptions", it.Items, it.Span)
				}
			case "http2_protocol_options":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if h.Http2 != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate http2_protocol_options in http_connection_manager")
					continue
				}
				h.Http2 = l.lowerHttp2OptionsBlock(it)
			case "tracing":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if h.Tracing != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate tracing in http_connection_manager")
					continue
				}
				h.Tracing = l.lowerTracingBlock(it)
			case "raw":
				l.lowerRawBlock(it, &h.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &h.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager", it, &h.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in http_connection_manager", it.Type.Raw)
			}
		}
	}
	return h
}

func (l *lowerer) lowerTracingBlock(blk *syntax.Block) *ir.TracingSpec {
	const protoName = "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.Tracing"
	tr := &ir.TracingSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "tracing") {
				continue
			}
			switch it.KeyName() {
			case "random_sampling":
				if _, isObj := it.Value.(*syntax.ObjectExpr); isObj {
					if l.tryLowerExtraAttr(protoName, it, &tr.Passthrough) {
						continue
					}
				}
				if f, ok := l.expectFloat64(it.Value, "random_sampling"); ok {
					tr.RandomSampling = &f
				}
			default:
				if l.tryLowerExtraAttr(protoName, it, &tr.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: random_sampling", "unknown attribute %q in tracing", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "provider":
				if !l.expectLabelsAllowFolded(it, 1, 1) {
					continue
				}
				if tr.Provider != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate provider in tracing")
					continue
				}
				tr.Provider = l.lowerGenericExtensionBlock(it, it.LabelValues()[0])
			case "raw":
				l.lowerRawBlock(it, &tr.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &tr.Passthrough)
			default:
				if l.tryLowerExtraBlock(protoName, it, &tr.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: provider, raw, unknown_fields", "unknown block %q in tracing", it.Type.Raw)
			}
		}
	}
	return tr
}

func (l *lowerer) lowerRdsBlock(blk *syntax.Block) *ir.RdsSpec {
	r := &ir.RdsSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "rds") {
				continue
			}
			switch it.KeyName() {
			case "route_config_name":
				if s, ok := l.expectString(it.Value, "route_config_name"); ok {
					r.RouteConfigName = s
				}
			default:
				if l.tryLowerExtraAttr("envoy.extensions.filters.network.http_connection_manager.v3.Rds", it, &r.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in rds", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "config_source":
				if l.expectLabels(it, 0, 0) {
					r.ConfigSource = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.ConfigSource", it.Items, it.Span)
				}
			case "raw":
				l.lowerRawBlock(it, &r.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &r.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.extensions.filters.network.http_connection_manager.v3.Rds", it, &r.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in rds", it.Type.Raw)
			}
		}
	}
	return r
}

func (l *lowerer) lowerUpgradeConfigBlock(blk *syntax.Block) *ir.UpgradeConfigSpec {
	if !l.expectLabels(blk, 0, 1) {
		return nil
	}
	uc := &ir.UpgradeConfigSpec{Span: blk.Span}
	if len(blk.Labels) == 1 {
		uc.UpgradeType = blk.LabelValues()[0]
	}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "upgrade_config") {
				continue
			}
			switch it.KeyName() {
			case "upgrade_type":
				if s, ok := l.expectString(it.Value, "upgrade_type"); ok {
					uc.UpgradeType = s
				}
			case "enabled":
				if b, ok := l.expectBool(it.Value, "enabled"); ok {
					uc.Enabled = &b
				}
			default:
				if l.tryLowerExtraAttr("envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.UpgradeConfig", it, &uc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in upgrade_config", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "filters", "http_filters":
				if l.expectLabels(it, 0, 0) {
					uc.Filters = append(uc.Filters, l.lowerHttpFiltersBlock(it)...)
				}
			case "raw":
				l.lowerRawBlock(it, &uc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &uc.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.UpgradeConfig", it, &uc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in upgrade_config", it.Type.Raw)
			}
		}
	}
	return uc
}

func (l *lowerer) lowerAccessLogBlock(blk *syntax.Block) *ir.AccessLogSpec {
	if !l.expectLabelsAllowFolded(blk, 1, 1) {
		return nil
	}
	label := blk.LabelValues()[0]
	al := &ir.AccessLogSpec{Span: blk.Span}
	if !blk.FoldedType.IsZero() {
		al.Name = label
		al.Typed, al.Raw = l.lowerFoldedExtensionConfig(blk)
		return al
	}

	isShort := label == "file" || label == "stdout" || label == "stderr"
	if isShort {
		al.ShortName = label
	} else {
		al.Name = label
	}

	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "access_log") {
				continue
			}
			switch it.KeyName() {
			case "name", "filter_name":
				if s, ok := l.expectString(it.Value, it.KeyName()); ok {
					al.Name = s
				}
			case "path":
				if label != "file" {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "path is valid only on access_log \"file\"", "attribute \"path\" is not valid on access_log %q", label)
					continue
				}
				if s, ok := l.expectString(it.Value, "path"); ok {
					al.Path = s
				}
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in access_log", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "log_format":
				if l.expectLabels(it, 0, 0) {
					al.LogFormat = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.SubstitutionFormatString", it.Items, it.Span)
				}
			case "filter":
				if l.expectLabels(it, 0, 0) {
					al.Filter = l.lowerTypedItems("type.googleapis.com/envoy.config.accesslog.v3.AccessLogFilter", it.Items, it.Span)
				}
			case "typed":
				if al.Typed != nil || al.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in access_log")
				} else {
					al.Typed = l.lowerTypedBlock(it)
				}
			case "any":
				if al.Typed != nil || al.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in access_log")
				} else {
					al.Raw = l.lowerAnyBlock(it)
				}
			case "any_raw":
				if al.Typed != nil || al.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in access_log")
				} else {
					al.Raw = l.lowerAnyRawBlock(it)
				}
			case "raw":
				l.lowerRawBlock(it, &al.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &al.Passthrough)
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in access_log", it.Type.Raw)
			}
		}
	}
	return al
}

func (l *lowerer) lowerHttpFiltersBlock(blk *syntax.Block) []*ir.HttpFilterSpec {
	var out []*ir.HttpFilterSpec
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "declare HTTP filters as child blocks inside http_filters { ... }", "unexpected attribute %q in http_filters", it.KeyName())
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			if it.Type.Raw == "filter" {
				if hf := l.lowerGenericHttpFilterBlock(it); hf != nil {
					out = append(out, hf)
				}
				continue
			}
			if tier1HTTPFilterNames[it.Type.Raw] {
				if hf := l.lowerTier1HttpFilterBlock(it); hf != nil {
					out = append(out, hf)
				}
				continue
			}
			l.diags.errf(
				CodeUnknownConstruct,
				it.Span,
				"",
				"use a Tier-1 HTTP filter (router, cors, rbac, ext_authz, jwt_authn, local_ratelimit, lua, compressor, fault, health_check, grpc_web) or generic filter \"<name>\" { typed ... }",
				"unknown HTTP filter block %q",
				it.Type.Raw,
			)
		}
	}
	return out
}

func (l *lowerer) lowerTier1HttpFilterBlock(blk *syntax.Block) *ir.HttpFilterSpec {
	if !l.expectLabels(blk, 0, 0) {
		return nil
	}
	short := blk.Type.Raw
	typeURL, _ := l.reg.TypeURLForShortName(short)
	hf := &ir.HttpFilterSpec{
		ShortName: short,
		Span:      blk.Span,
	}

	var fields []ir.FieldEntry
	var innerPT ir.Passthrough
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, short) {
				continue
			}
			switch it.KeyName() {
			case "filter_name":
				if s, ok := l.expectString(it.Value, "filter_name"); ok {
					hf.FilterName = s
				}
			case "is_optional":
				if b, ok := l.expectBool(it.Value, "is_optional"); ok {
					hf.IsOptional = b
				}
			case "disabled":
				if b, ok := l.expectBool(it.Value, "disabled"); ok {
					hf.Disabled = b
				}
			default:
				if v := l.lowerValue(it.Value); v != nil {
					fe := expandDottedAttr(it, v)
					l.mergeFieldEntry(&fields, fe, short+" filter")
				}
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &innerPT)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &innerPT)
			default:
				if l.expectLabels(it, 0, 0) {
					fields = append(fields, ir.FieldEntry{Name: it.Type.Raw, Value: l.lowerBlockAsObjectValue(it), Span: it.Span})
				}
			}
		}
	}

	if len(fields) > 0 || len(innerPT.ExtraFields) > 0 || len(innerPT.RawFields) > 0 || len(innerPT.UnknownFields) > 0 {
		hf.Typed = &ir.TypedMessage{
			TypeURL:     typeURL,
			Fields:      fields,
			Span:        blk.Span,
			Passthrough: innerPT,
		}
	} else {
		hf.HasEmptyConfig = true
	}
	return hf
}

func (l *lowerer) lowerGenericHttpFilterBlock(blk *syntax.Block) *ir.HttpFilterSpec {
	if !l.expectLabelsAllowFolded(blk, 1, 1) {
		return nil
	}
	hf := &ir.HttpFilterSpec{
		FilterName: blk.LabelValues()[0],
		Span:       blk.Span,
	}
	if !blk.FoldedType.IsZero() {
		hf.Typed, hf.Raw = l.lowerFoldedExtensionConfig(blk)
		return hf
	}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "filter") {
				continue
			}
			switch it.KeyName() {
			case "is_optional":
				if b, ok := l.expectBool(it.Value, "is_optional"); ok {
					hf.IsOptional = b
				}
			case "disabled":
				if b, ok := l.expectBool(it.Value, "disabled"); ok {
					hf.Disabled = b
				}
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: is_optional, disabled", "unknown attribute %q in filter", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "typed":
				if hf.Typed != nil || hf.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in filter %q", hf.FilterName)
				} else {
					hf.Typed = l.lowerTypedBlock(it)
				}
			case "any":
				if hf.Typed != nil || hf.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in filter %q", hf.FilterName)
				} else {
					hf.Raw = l.lowerAnyBlock(it)
				}
			case "any_raw":
				if hf.Typed != nil || hf.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config in filter %q", hf.FilterName)
				} else {
					hf.Raw = l.lowerAnyRawBlock(it)
				}
			case "raw":
				l.lowerRawBlock(it, &hf.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &hf.Passthrough)
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in filter", it.Type.Raw)
			}
		}
	}
	return hf
}

// --- TcpProxy ---

func (l *lowerer) lowerTcpProxyBlock(blk *syntax.Block) *ir.TcpProxySpec {
	tp := &ir.TcpProxySpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "tcp_proxy") {
				continue
			}
			switch it.KeyName() {
			case "filter_name":
				if s, ok := l.expectString(it.Value, "filter_name"); ok {
					tp.FilterName = s
				}
			case "stat_prefix":
				if s, ok := l.expectString(it.Value, "stat_prefix"); ok {
					tp.StatPrefix = s
				}
			case "cluster":
				if s, ok := l.expectString(it.Value, "cluster"); ok {
					tp.Cluster = s
				}
			case "idle_timeout":
				if d, ok := l.expectDuration(it.Value, "idle_timeout"); ok {
					tp.IdleTimeout = d
				}
			case "max_connect_attempts":
				if u, ok := l.expectUint32(it.Value, "max_connect_attempts"); ok {
					tp.MaxConnectAttempts = &u
				}
			default:
				if l.tryLowerExtraAttr("envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy", it, &tp.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in tcp_proxy", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "weighted_cluster":
				if wc := l.lowerWeightedClusterBlock(it); wc != nil {
					tp.WeightedClusters = append(tp.WeightedClusters, wc)
				}
			case "weighted_clusters":
				if l.expectLabels(it, 0, 0) {
					tp.WeightedClusters = append(tp.WeightedClusters, l.lowerWeightedClustersBlock(it)...)
				}
			case "access_log":
				if al := l.lowerAccessLogBlock(it); al != nil {
					tp.AccessLogs = append(tp.AccessLogs, al)
				}
			case "tunneling_config":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if tp.TunnelingConfig != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate tunneling_config in tcp_proxy")
					continue
				}
				tp.TunnelingConfig = l.lowerTcpTunnelingConfigBlock(it)
			case "raw":
				l.lowerRawBlock(it, &tp.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &tp.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy", it, &tp.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in tcp_proxy", it.Type.Raw)
			}
		}
	}
	return tp
}

func (l *lowerer) lowerTcpTunnelingConfigBlock(blk *syntax.Block) *ir.TcpTunnelingConfigSpec {
	const protoName = "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.TunnelingConfig"
	tc := &ir.TcpTunnelingConfigSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "tunneling_config") {
				continue
			}
			switch it.KeyName() {
			case "hostname":
				if s, ok := l.expectString(it.Value, "hostname"); ok {
					tc.Hostname = s
				}
			case "use_post":
				if b, ok := l.expectBool(it.Value, "use_post"); ok {
					tc.UsePost = b
				}
			case "propagate_response_headers":
				if b, ok := l.expectBool(it.Value, "propagate_response_headers"); ok {
					tc.PropagateResponseHeaders = b
				}
			case "post_path":
				if s, ok := l.expectString(it.Value, "post_path"); ok {
					tc.PostPath = s
				}
			default:
				if l.tryLowerExtraAttr(protoName, it, &tc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: hostname, use_post, propagate_response_headers, post_path", "unknown attribute %q in tunneling_config", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "headers_to_add":
				if tc.HeadersToAdd != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate headers_to_add in tunneling_config")
					continue
				}
				tc.HeadersToAdd = l.lowerHeaderMutationsBlock(it)
			case "raw":
				l.lowerRawBlock(it, &tc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &tc.Passthrough)
			default:
				if l.tryLowerExtraBlock(protoName, it, &tc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: headers_to_add, raw, unknown_fields", "unknown block %q in tunneling_config", it.Type.Raw)
			}
		}
	}
	return tc
}

// --- RouteConfiguration (RDS) ---

func (l *lowerer) lowerRouteConfigBlock(blk *syntax.Block, name string) *ir.RouteConfigSpec {
	rc := &ir.RouteConfigSpec{Name: name, Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "route_config") {
				continue
			}
			switch it.KeyName() {
			case "internal_only_headers":
				if list, ok := l.expectStringList(it.Value, "internal_only_headers"); ok {
					rc.InternalOnlyHeaders = list
				}
			case "validate_clusters":
				if b, ok := l.expectBool(it.Value, "validate_clusters"); ok {
					rc.ValidateClusters = &b
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.route.v3.RouteConfiguration", it, &rc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in route_config", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "virtual_host":
				if vh := l.lowerVirtualHostBlock(it); vh != nil {
					rc.VirtualHosts = append(rc.VirtualHosts, vh)
				}
			case "request_headers":
				if rc.RequestHeaders != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate request_headers in route_config")
					continue
				}
				rc.RequestHeaders = l.lowerHeaderMutationsBlock(it)
			case "response_headers":
				if rc.ResponseHeaders != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate response_headers in route_config")
					continue
				}
				rc.ResponseHeaders = l.lowerHeaderMutationsBlock(it)
			case "raw":
				l.lowerRawBlock(it, &rc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &rc.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.route.v3.RouteConfiguration", it, &rc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in route_config", it.Type.Raw)
			}
		}
	}
	return rc
}

func (l *lowerer) lowerVirtualHostBlock(blk *syntax.Block) *ir.VirtualHostSpec {
	if !l.expectLabels(blk, 1, 1) {
		return nil
	}
	vh := &ir.VirtualHostSpec{
		Name: blk.LabelValues()[0],
		Span: blk.Span,
	}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "virtual_host") {
				continue
			}
			switch it.KeyName() {
			case "domains":
				if list, ok := l.expectStringList(it.Value, "domains"); ok {
					vh.Domains = list
				}
			case "typed_per_filter_config":
				vh.TypedPerFilterConfig = append(vh.TypedPerFilterConfig, l.lowerTypedPerFilterConfigAttr(it.Value)...)
			default:
				if l.tryLowerExtraAttr("envoy.config.route.v3.VirtualHost", it, &vh.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in virtual_host", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "route":
				if r := l.lowerRouteBlock(it); r != nil {
					vh.Routes = append(vh.Routes, r)
				}
			case "request_headers":
				if vh.RequestHeaders != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate request_headers in virtual_host")
					continue
				}
				vh.RequestHeaders = l.lowerHeaderMutationsBlock(it)
			case "response_headers":
				if vh.ResponseHeaders != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate response_headers in virtual_host")
					continue
				}
				vh.ResponseHeaders = l.lowerHeaderMutationsBlock(it)
			case "retry_policy":
				if vh.RetryPolicy != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate retry_policy in virtual_host")
					continue
				}
				vh.RetryPolicy = l.lowerRetryPolicyBlock(it)
			case "typed_per_filter_config":
				vh.TypedPerFilterConfig = append(vh.TypedPerFilterConfig, l.lowerTypedPerFilterConfigBlock(it)...)
			case "raw":
				l.lowerRawBlock(it, &vh.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &vh.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.route.v3.VirtualHost", it, &vh.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in virtual_host", it.Type.Raw)
			}
		}
	}
	return vh
}

func (l *lowerer) lowerRouteBlock(blk *syntax.Block) *ir.RouteSpec {
	if !l.expectLabels(blk, 0, 1) {
		return nil
	}
	r := &ir.RouteSpec{Span: blk.Span}
	if len(blk.Labels) == 1 {
		r.Name = blk.LabelValues()[0]
	}
	seen := make(map[string]diag.Span)
	actionCount := 0
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "route") {
				continue
			}
			switch it.KeyName() {
			case "typed_per_filter_config":
				r.TypedPerFilterConfig = append(r.TypedPerFilterConfig, l.lowerTypedPerFilterConfigAttr(it.Value)...)
			case "metadata":
				if ov, ok := l.expectObjectValue(it.Value, "metadata"); ok {
					r.Metadata = ov
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.route.v3.Route", it, &r.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in route", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "match":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if r.Match != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate match block in route")
					continue
				}
				r.Match = l.lowerRouteMatchBlock(it)
			case "forward":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				actionCount++
				if actionCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "a route may specify at most one of forward, redirect, or direct_response", "conflicting route action 'forward'")
				}
				r.ActionKind = ir.RouteActionForward
				r.Forward = l.lowerForwardActionBlock(it)
			case "redirect":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				actionCount++
				if actionCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "a route may specify at most one of forward, redirect, or direct_response", "conflicting route action 'redirect'")
				}
				r.ActionKind = ir.RouteActionRedirect
				r.Redirect = l.lowerRedirectActionBlock(it)
			case "direct_response":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				actionCount++
				if actionCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "a route may specify at most one of forward, redirect, or direct_response", "conflicting route action 'direct_response'")
				}
				r.ActionKind = ir.RouteActionDirectResponse
				r.DirectResponse = l.lowerDirectResponseBlock(it)
			case "request_headers":
				if r.RequestHeaders != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate request_headers in route")
					continue
				}
				r.RequestHeaders = l.lowerHeaderMutationsBlock(it)
			case "response_headers":
				if r.ResponseHeaders != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate response_headers in route")
					continue
				}
				r.ResponseHeaders = l.lowerHeaderMutationsBlock(it)
			case "typed_per_filter_config":
				r.TypedPerFilterConfig = append(r.TypedPerFilterConfig, l.lowerTypedPerFilterConfigBlock(it)...)
			case "metadata":
				if l.expectLabels(it, 0, 0) {
					r.Metadata = l.lowerBlockAsObjectValue(it)
				}
			case "raw":
				l.lowerRawBlock(it, &r.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &r.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.route.v3.Route", it, &r.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in route", it.Type.Raw)
			}
		}
	}
	return r
}

func (l *lowerer) lowerRouteMatchBlock(blk *syntax.Block) *ir.RouteMatchSpec {
	m := &ir.RouteMatchSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	var pathSet string
	setPath := func(kind ir.PathMatchKind, name, val string, sp diag.Span) {
		if pathSet != "" {
			l.diags.errf(CodeOneofConflict, sp, "", "specify at most one of prefix, exact, regex, path_separated_prefix, or connect_matcher", "route.match %q conflicts with %q", name, pathSet)
			return
		}
		pathSet = name
		m.PathKind = kind
		m.PathValue = val
	}

	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "route.match") {
				continue
			}
			switch it.KeyName() {
			case "prefix":
				if s, ok := l.expectString(it.Value, "prefix"); ok {
					setPath(ir.PathMatchPrefix, "prefix", s, it.Span)
				}
			case "exact", "path":
				if s, ok := l.expectString(it.Value, it.KeyName()); ok {
					setPath(ir.PathMatchExact, it.KeyName(), s, it.Span)
				}
			case "regex", "safe_regex":
				if s, ok := l.expectString(it.Value, it.KeyName()); ok {
					setPath(ir.PathMatchSafeRegex, it.KeyName(), s, it.Span)
				}
			case "path_separated_prefix":
				if s, ok := l.expectString(it.Value, "path_separated_prefix"); ok {
					setPath(ir.PathMatchPathSeparatedPrefix, "path_separated_prefix", s, it.Span)
				}
			case "case_sensitive":
				if b, ok := l.expectBool(it.Value, "case_sensitive"); ok {
					m.CaseSensitive = &b
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.route.v3.RouteMatch", it, &m.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in route.match", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "header":
				if l.expectLabels(it, 0, 1) {
					tm := l.lowerTypedItems("type.googleapis.com/envoy.config.route.v3.HeaderMatcher", it.Items, it.Span)
					if len(it.Labels) == 1 {
						tm.Fields = append([]ir.FieldEntry{{Name: "name", Value: &ir.StringValue{Val: it.LabelValues()[0], Span: it.Labels[0].Span}, Span: it.Labels[0].Span}}, tm.Fields...)
					}
					m.Headers = append(m.Headers, tm)
				}
			case "query_param", "query_parameter":
				if l.expectLabels(it, 0, 1) {
					tm := l.lowerTypedItems("type.googleapis.com/envoy.config.route.v3.QueryParameterMatcher", it.Items, it.Span)
					if len(it.Labels) == 1 {
						tm.Fields = append([]ir.FieldEntry{{Name: "name", Value: &ir.StringValue{Val: it.LabelValues()[0], Span: it.Labels[0].Span}, Span: it.Labels[0].Span}}, tm.Fields...)
					}
					m.QueryParams = append(m.QueryParams, tm)
				}
			case "connect_matcher":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if pathSet != "" {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify at most one of prefix, exact, regex, path_separated_prefix, or connect_matcher", "route.match %q conflicts with %q", "connect_matcher", pathSet)
					continue
				}
				pathSet = "connect_matcher"
				m.PathKind = ir.PathMatchConnectMatcher
				m.ConnectMatcher = l.lowerEmptySpecBlock(it, "envoy.config.route.v3.RouteMatch.ConnectMatcher")
			case "grpc":
				if l.expectLabels(it, 0, 0) {
					es := &ir.EmptySpec{Span: it.Span}
					for _, child := range it.Items {
						if cb, ok := child.(*syntax.Block); ok {
							if l.rejectNestedDirective(cb) {
								continue
							}
							switch cb.Type.Raw {
							case "raw":
								l.lowerRawBlock(cb, &es.Passthrough)
							case "unknown_fields":
								l.lowerUnknownFieldsBlock(cb, &es.Passthrough)
							default:
								l.diags.errf(CodeUnknownConstruct, cb.Span, "", "", "unknown block %q in route.match.grpc", cb.Type.Raw)
							}
						} else if ca, ok := child.(*syntax.Attribute); ok {
							l.diags.errf(CodeUnknownConstruct, ca.Span, "", "", "unknown attribute %q in route.match.grpc", ca.KeyName())
						}
					}
					m.Grpc = es
				}
			case "raw":
				l.lowerRawBlock(it, &m.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &m.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.route.v3.RouteMatch", it, &m.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in route.match", it.Type.Raw)
			}
		}
	}
	return m
}

func (l *lowerer) lowerForwardActionBlock(blk *syntax.Block) *ir.ForwardActionSpec {
	f := &ir.ForwardActionSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "forward") {
				continue
			}
			switch it.KeyName() {
			case "cluster":
				if s, ok := l.expectString(it.Value, "cluster"); ok {
					f.Cluster = s
				}
			case "cluster_header":
				if s, ok := l.expectString(it.Value, "cluster_header"); ok {
					f.ClusterHeader = s
				}
			case "prefix_rewrite":
				if s, ok := l.expectString(it.Value, "prefix_rewrite"); ok {
					f.PrefixRewrite = s
				}
			case "host_rewrite", "host_rewrite_literal":
				if s, ok := l.expectString(it.Value, it.KeyName()); ok {
					f.HostRewriteLiteral = s
				}
			case "timeout":
				if d, ok := l.expectDuration(it.Value, "timeout"); ok {
					f.Timeout = d
				}
			case "idle_timeout":
				if d, ok := l.expectDuration(it.Value, "idle_timeout"); ok {
					f.IdleTimeout = d
				}
			case "priority":
				if s, ok := l.expectEnumOrString(it.Value, "priority"); ok {
					f.Priority = s
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.route.v3.RouteAction", it, &f.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in forward", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "weighted_cluster":
				if wc := l.lowerWeightedClusterBlock(it); wc != nil {
					f.WeightedClusters = append(f.WeightedClusters, wc)
				}
			case "weighted_clusters":
				if l.expectLabels(it, 0, 0) {
					f.WeightedClusters = append(f.WeightedClusters, l.lowerWeightedClustersBlock(it)...)
				}
			case "retry_policy":
				if f.RetryPolicy != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate retry_policy in forward")
					continue
				}
				f.RetryPolicy = l.lowerRetryPolicyBlock(it)
			case "upgrade_config":
				if uc := l.lowerRouteUpgradeConfigBlock(it); uc != nil {
					f.UpgradeConfigs = append(f.UpgradeConfigs, uc)
				}
			case "raw":
				l.lowerRawBlock(it, &f.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &f.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.route.v3.RouteAction", it, &f.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in forward", it.Type.Raw)
			}
		}
	}
	return f
}

func (l *lowerer) lowerRouteUpgradeConfigBlock(blk *syntax.Block) *ir.RouteUpgradeConfigSpec {
	const protoName = "envoy.config.route.v3.RouteAction.UpgradeConfig"
	if !l.expectLabels(blk, 1, 1) {
		return nil
	}
	uc := &ir.RouteUpgradeConfigSpec{
		UpgradeType: blk.LabelValues()[0],
		Span:        blk.Span,
	}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "upgrade_config") {
				continue
			}
			switch it.KeyName() {
			case "enabled":
				if b, ok := l.expectBool(it.Value, "enabled"); ok {
					uc.Enabled = &b
				}
			default:
				if l.tryLowerExtraAttr(protoName, it, &uc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: enabled", "unknown attribute %q in upgrade_config", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "connect_config":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if uc.ConnectConfig != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate connect_config in upgrade_config")
					continue
				}
				uc.ConnectConfig = l.lowerEmptySpecBlock(it, "envoy.config.route.v3.RouteAction.UpgradeConfig.ConnectConfig")
			case "raw":
				l.lowerRawBlock(it, &uc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &uc.Passthrough)
			default:
				if l.tryLowerExtraBlock(protoName, it, &uc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: connect_config, raw, unknown_fields", "unknown block %q in upgrade_config", it.Type.Raw)
			}
		}
	}
	return uc
}

func (l *lowerer) lowerWeightedClustersBlock(blk *syntax.Block) []*ir.WeightedClusterSpec {
	var out []*ir.WeightedClusterSpec
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			if it.Type.Raw == "cluster" || it.Type.Raw == "weighted_cluster" {
				if wc := l.lowerWeightedClusterBlock(it); wc != nil {
					out = append(out, wc)
				}
			} else {
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "use cluster \"<name>\" { weight = ... } inside weighted_clusters", "unknown block %q in weighted_clusters", it.Type.Raw)
			}
		case *syntax.Attribute:
			if w, ok := l.expectUint32(it.Value, it.KeyName()); ok {
				out = append(out, &ir.WeightedClusterSpec{
					Name:   it.KeyName(),
					Weight: &w,
					Span:   it.Span,
				})
			}
		}
	}
	return out
}

func (l *lowerer) lowerWeightedClusterBlock(blk *syntax.Block) *ir.WeightedClusterSpec {
	if !l.expectLabels(blk, 1, 1) {
		return nil
	}
	wc := &ir.WeightedClusterSpec{
		Name: blk.LabelValues()[0],
		Span: blk.Span,
	}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, blk.Type.Raw) {
				continue
			}
			switch it.KeyName() {
			case "weight":
				if u, ok := l.expectUint32(it.Value, "weight"); ok {
					wc.Weight = &u
				}
			case "typed_per_filter_config":
				wc.TypedPerFilterConfig = append(wc.TypedPerFilterConfig, l.lowerTypedPerFilterConfigAttr(it.Value)...)
			default:
				if l.tryLowerExtraAttr("envoy.config.route.v3.WeightedCluster.ClusterWeight", it, &wc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in weighted cluster", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "request_headers":
				wc.RequestHeaders = l.lowerHeaderMutationsBlock(it)
			case "response_headers":
				wc.ResponseHeaders = l.lowerHeaderMutationsBlock(it)
			case "typed_per_filter_config":
				wc.TypedPerFilterConfig = append(wc.TypedPerFilterConfig, l.lowerTypedPerFilterConfigBlock(it)...)
			case "raw":
				l.lowerRawBlock(it, &wc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &wc.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.route.v3.WeightedCluster.ClusterWeight", it, &wc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in weighted cluster", it.Type.Raw)
			}
		}
	}
	return wc
}

func (l *lowerer) lowerRedirectActionBlock(blk *syntax.Block) *ir.RedirectActionSpec {
	rd := &ir.RedirectActionSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "redirect") {
				continue
			}
			switch it.KeyName() {
			case "host_redirect":
				if s, ok := l.expectString(it.Value, "host_redirect"); ok {
					rd.HostRedirect = s
				}
			case "path_redirect":
				if s, ok := l.expectString(it.Value, "path_redirect"); ok {
					rd.PathRedirect = s
				}
			case "prefix_rewrite":
				if s, ok := l.expectString(it.Value, "prefix_rewrite"); ok {
					rd.PrefixRewrite = s
				}
			case "https_redirect":
				if b, ok := l.expectBool(it.Value, "https_redirect"); ok {
					rd.HttpsRedirect = &b
				}
			case "scheme_redirect":
				if s, ok := l.expectString(it.Value, "scheme_redirect"); ok {
					rd.SchemeRedirect = s
				}
			case "port_redirect":
				if p, ok := l.expectPort(it.Value, "port_redirect"); ok {
					rd.PortRedirect = p
				}
			case "response_code":
				if s, ok := l.expectEnumOrString(it.Value, "response_code"); ok {
					rd.ResponseCode = s
				}
			case "strip_query":
				if b, ok := l.expectBool(it.Value, "strip_query"); ok {
					rd.StripQuery = b
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.route.v3.RedirectAction", it, &rd.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in redirect", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &rd.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &rd.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.route.v3.RedirectAction", it, &rd.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in redirect", it.Type.Raw)
			}
		}
	}
	return rd
}

func (l *lowerer) lowerDirectResponseBlock(blk *syntax.Block) *ir.DirectResponseSpec {
	dr := &ir.DirectResponseSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "direct_response") {
				continue
			}
			switch it.KeyName() {
			case "status":
				if u, ok := l.expectUint32(it.Value, "status"); ok {
					dr.Status = u
				}
			case "body":
				// Bare string shorthand is explicitly allowed ONLY on DirectResponseAction.body (ADR-004).
				dr.Body = l.lowerDataSourceExpr(it.Value, true, "body")
			default:
				if l.tryLowerExtraAttr("envoy.config.route.v3.DirectResponseAction", it, &dr.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in direct_response", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "body":
				if l.expectLabels(it, 0, 0) {
					dr.Body = l.lowerDataSourceBlock(it)
				}
			case "raw":
				l.lowerRawBlock(it, &dr.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &dr.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.route.v3.DirectResponseAction", it, &dr.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in direct_response", it.Type.Raw)
			}
		}
	}
	return dr
}

// --- Cluster (CDS) ---

func (l *lowerer) lowerClusterBlock(blk *syntax.Block, clusterName string) *ir.ClusterSpec {
	c := &ir.ClusterSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "cluster") {
				continue
			}
			switch it.KeyName() {
			case "type":
				if s, ok := l.expectEnumOrString(it.Value, "type"); ok {
					c.DiscoveryType = s
				}
			case "connect_timeout":
				if d, ok := l.expectDuration(it.Value, "connect_timeout"); ok {
					c.ConnectTimeout = d
				}
			case "lb_policy":
				if s, ok := l.expectEnumOrString(it.Value, "lb_policy"); ok {
					c.LbPolicy = s
				}
			case "per_connection_buffer_limit", "per_connection_buffer_limit_bytes":
				if u, ok := l.expectUint32OrByteSize(it.Value, it.KeyName()); ok {
					c.PerConnectionBufferLimit = &u
				}
			case "dns_refresh_rate":
				if d, ok := l.expectDuration(it.Value, "dns_refresh_rate"); ok {
					c.DnsRefreshRate = d
				}
			case "respect_dns_ttl":
				if b, ok := l.expectBool(it.Value, "respect_dns_ttl"); ok {
					c.RespectDnsTTL = b
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.cluster.v3.Cluster", it, &c.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in cluster", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "custom_cluster_type":
				if l.expectLabels(it, 0, 0) {
					c.CustomClusterType = l.lowerTypedItems("type.googleapis.com/envoy.config.cluster.v3.Cluster.CustomClusterType", it.Items, it.Span)
				}
			case "circuit_breakers":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if c.CircuitBreakers != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate circuit_breakers in cluster")
					continue
				}
				c.CircuitBreakers = l.lowerCircuitBreakersBlock(it)
			case "outlier_detection":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if c.OutlierDetection != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate outlier_detection in cluster")
					continue
				}
				c.OutlierDetection = l.lowerOutlierDetectionBlock(it)
			case "health_check":
				if hc := l.lowerHealthCheckBlock(it); hc != nil {
					c.HealthChecks = append(c.HealthChecks, hc)
				}
			case "tls":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if c.TransportSocket != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify either tls {} or transport_socket {}, not both", "conflicting transport socket in cluster")
					continue
				}
				c.TransportSocket = l.lowerTlsTransportSocketBlock(it, false)
			case "transport_socket":
				if c.TransportSocket != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify either tls {} or transport_socket {}, not both", "conflicting transport socket in cluster")
					continue
				}
				c.TransportSocket = l.lowerGenericTransportSocketBlock(it)
			case "endpoints":
				if !l.expectLabels(it, 0, 1) {
					continue
				}
				if c.Endpoints != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate endpoints block in cluster")
					continue
				}
				epName := clusterName
				if len(it.Labels) == 1 {
					epName = it.LabelValues()[0]
				}
				c.Endpoints = l.lowerEndpointsBlock(it, epName)
			case "eds":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if c.EDS != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate eds block in cluster")
					continue
				}
				c.EDS = l.lowerEdsBlock(it)
			case "http2":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				c.Http2 = l.lowerHttp2OptionsBlock(it)
			case "cluster_type":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				if c.DiscoveryType != "" || c.CustomClusterType != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify either type or cluster_type, not both", "conflicting cluster discovery type in cluster")
					continue
				}
				c.CustomClusterType = l.lowerTypedItems("type.googleapis.com/envoy.config.cluster.v3.Cluster.CustomClusterType", it.Items, it.Span)
			case "upstream_protocol_options":
				if l.expectLabels(it, 0, 0) {
					c.UpstreamProtocolOptions = l.lowerTypedItems("type.googleapis.com/envoy.extensions.upstreams.http.v3.HttpProtocolOptions", it.Items, it.Span)
				}
			case "protocol_option":
				if ne := l.lowerNamedExtensionBlock(it); ne != nil {
					c.ProtocolOptions = append(c.ProtocolOptions, ne)
				}
			case "raw":
				l.lowerRawBlock(it, &c.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &c.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.cluster.v3.Cluster", it, &c.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in cluster", it.Type.Raw)
			}
		}
	}
	return c
}

func (l *lowerer) lowerNamedExtensionBlock(blk *syntax.Block) *ir.NamedExtension {
	if !l.expectTypeLabelsAllowFolded(blk, 1, 1) {
		return nil
	}
	key, keyOK := l.resolveTypeLabel(blk.Labels[0])
	ne := &ir.NamedExtension{
		Key:  key,
		Span: blk.Span,
	}
	if !blk.FoldedType.IsZero() {
		ne.Typed, ne.Raw = l.lowerFoldedExtensionConfig(blk)
		if !keyOK {
			return nil
		}
		return ne
	}
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "use typed, any, or any_raw child block inside "+blk.Type.Raw, "unknown attribute %q in %s", it.KeyName(), blk.Type.Raw)
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "typed":
				if ne.Typed != nil || ne.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config blocks in %s", blk.Type.Raw)
				} else {
					ne.Typed = l.lowerTypedBlock(it)
				}
			case "any":
				if ne.Typed != nil || ne.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config blocks in %s", blk.Type.Raw)
				} else {
					ne.Raw = l.lowerAnyBlock(it)
				}
			case "any_raw":
				if ne.Typed != nil || ne.Raw != nil {
					l.diags.errf(CodeOneofConflict, it.Span, "", "", "conflicting config blocks in %s", blk.Type.Raw)
				} else {
					ne.Raw = l.lowerAnyRawBlock(it)
				}
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: typed, any, any_raw", "unknown block %q in %s", it.Type.Raw, blk.Type.Raw)
			}
		}
	}
	if !keyOK {
		return nil
	}
	return ne
}

func (l *lowerer) lowerCircuitBreakersBlock(blk *syntax.Block) *ir.CircuitBreakersSpec {
	cb := &ir.CircuitBreakersSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "circuit_breakers") {
				continue
			}
			if l.tryLowerExtraAttr("envoy.config.cluster.v3.CircuitBreakers", it, &cb.Passthrough) {
				continue
			}
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "use default {} or high {} threshold blocks inside circuit_breakers", "unknown attribute %q in circuit_breakers", it.KeyName())
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "default":
				if l.expectLabels(it, 0, 0) {
					cb.Thresholds = append(cb.Thresholds, l.lowerCircuitBreakerThresholdBlock(it, "DEFAULT"))
				}
			case "high":
				if l.expectLabels(it, 0, 0) {
					cb.Thresholds = append(cb.Thresholds, l.lowerCircuitBreakerThresholdBlock(it, "HIGH"))
				}
			case "threshold":
				if l.expectLabels(it, 0, 1) {
					prio := "DEFAULT"
					if len(it.Labels) == 1 {
						prio = it.LabelValues()[0]
					}
					cb.Thresholds = append(cb.Thresholds, l.lowerCircuitBreakerThresholdBlock(it, prio))
				}
			case "raw":
				l.lowerRawBlock(it, &cb.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &cb.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.cluster.v3.CircuitBreakers", it, &cb.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: default, high, threshold, raw, unknown_fields", "unknown block %q in circuit_breakers", it.Type.Raw)
			}
		}
	}
	return cb
}

func (l *lowerer) lowerCircuitBreakerThresholdBlock(blk *syntax.Block, priority string) *ir.CircuitBreakerThresholdSpec {
	t := &ir.CircuitBreakerThresholdSpec{Priority: priority, Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, blk.Type.Raw) {
				continue
			}
			switch it.KeyName() {
			case "priority":
				if s, ok := l.expectEnumOrString(it.Value, "priority"); ok {
					t.Priority = s
				}
			case "max_connections":
				if u, ok := l.expectUint32(it.Value, "max_connections"); ok {
					t.MaxConnections = &u
				}
			case "max_pending_requests":
				if u, ok := l.expectUint32(it.Value, "max_pending_requests"); ok {
					t.MaxPendingRequests = &u
				}
			case "max_requests":
				if u, ok := l.expectUint32(it.Value, "max_requests"); ok {
					t.MaxRequests = &u
				}
			case "max_retries":
				if u, ok := l.expectUint32(it.Value, "max_retries"); ok {
					t.MaxRetries = &u
				}
			case "track_remaining":
				if b, ok := l.expectBool(it.Value, "track_remaining"); ok {
					t.TrackRemaining = b
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.cluster.v3.CircuitBreakers.Thresholds", it, &t.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in circuit_breakers threshold", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &t.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &t.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.cluster.v3.CircuitBreakers.Thresholds", it, &t.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in circuit_breakers threshold", it.Type.Raw)
			}
		}
	}
	return t
}

func (l *lowerer) lowerOutlierDetectionBlock(blk *syntax.Block) *ir.OutlierDetectionSpec {
	od := &ir.OutlierDetectionSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "outlier_detection") {
				continue
			}
			switch it.KeyName() {
			case "consecutive_5xx":
				if u, ok := l.expectUint32(it.Value, "consecutive_5xx"); ok {
					od.Consecutive5xx = &u
				}
			case "interval":
				if d, ok := l.expectDuration(it.Value, "interval"); ok {
					od.Interval = d
				}
			case "base_ejection_time":
				if d, ok := l.expectDuration(it.Value, "base_ejection_time"); ok {
					od.BaseEjectionTime = d
				}
			case "max_ejection_percent":
				if u, ok := l.expectUint32(it.Value, "max_ejection_percent"); ok {
					od.MaxEjectionPercent = &u
				}
			case "enforcing_consecutive_5xx":
				if u, ok := l.expectUint32(it.Value, "enforcing_consecutive_5xx"); ok {
					od.EnforcingConsecutive5xx = &u
				}
			case "success_rate_minimum_hosts":
				if u, ok := l.expectUint32(it.Value, "success_rate_minimum_hosts"); ok {
					od.SuccessRateMinimumHosts = &u
				}
			case "success_rate_request_volume":
				if u, ok := l.expectUint32(it.Value, "success_rate_request_volume"); ok {
					od.SuccessRateRequestVolume = &u
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.cluster.v3.OutlierDetection", it, &od.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in outlier_detection", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &od.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &od.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.cluster.v3.OutlierDetection", it, &od.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in outlier_detection", it.Type.Raw)
			}
		}
	}
	return od
}

func (l *lowerer) lowerHealthCheckBlock(blk *syntax.Block) *ir.HealthCheckSpec {
	if !l.expectLabels(blk, 0, 0) {
		return nil
	}
	hc := &ir.HealthCheckSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	checkerCount := 0
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "health_check") {
				continue
			}
			switch it.KeyName() {
			case "timeout":
				if d, ok := l.expectDuration(it.Value, "timeout"); ok {
					hc.Timeout = d
				}
			case "interval":
				if d, ok := l.expectDuration(it.Value, "interval"); ok {
					hc.Interval = d
				}
			case "unhealthy_threshold":
				if u, ok := l.expectUint32(it.Value, "unhealthy_threshold"); ok {
					hc.UnhealthyThreshold = &u
				}
			case "healthy_threshold":
				if u, ok := l.expectUint32(it.Value, "healthy_threshold"); ok {
					hc.HealthyThreshold = &u
				}
			case "initial_jitter":
				if d, ok := l.expectDuration(it.Value, "initial_jitter"); ok {
					hc.InitialJitter = d
				}
			case "interval_jitter":
				if d, ok := l.expectDuration(it.Value, "interval_jitter"); ok {
					hc.IntervalJitter = d
				}
			case "no_traffic_interval":
				if d, ok := l.expectDuration(it.Value, "no_traffic_interval"); ok {
					hc.NoTrafficInterval = d
				}
			case "reuse_connection":
				if b, ok := l.expectBool(it.Value, "reuse_connection"); ok {
					hc.ReuseConnection = &b
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.core.v3.HealthCheck", it, &hc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in health_check", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "http":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				checkerCount++
				if checkerCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify exactly one of http, tcp, grpc, or custom in health_check", "conflicting health checker 'http'")
				}
				hc.Kind = ir.HealthCheckHTTP
				hc.HTTP = l.lowerHttpHealthCheckBlock(it)
			case "tcp":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				checkerCount++
				if checkerCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify exactly one of http, tcp, grpc, or custom in health_check", "conflicting health checker 'tcp'")
				}
				hc.Kind = ir.HealthCheckTCP
				hc.TCP = l.lowerTcpHealthCheckBlock(it)
			case "grpc":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				checkerCount++
				if checkerCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify exactly one of http, tcp, grpc, or custom in health_check", "conflicting health checker 'grpc'")
				}
				hc.Kind = ir.HealthCheckGRPC
				hc.GRPC = l.lowerGrpcHealthCheckBlock(it)
			case "custom":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				checkerCount++
				if checkerCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "specify exactly one of http, tcp, grpc, or custom in health_check", "conflicting health checker 'custom'")
				}
				hc.Kind = ir.HealthCheckCustom
				hc.Custom = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.HealthCheck.CustomHealthCheck", it.Items, it.Span)
			case "raw":
				l.lowerRawBlock(it, &hc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &hc.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.HealthCheck", it, &hc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in health_check", it.Type.Raw)
			}
		}
	}
	return hc
}

func (l *lowerer) lowerHttpHealthCheckBlock(blk *syntax.Block) *ir.HttpHealthCheckSpec {
	h := &ir.HttpHealthCheckSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "health_check.http") {
				continue
			}
			switch it.KeyName() {
			case "host":
				if s, ok := l.expectString(it.Value, "host"); ok {
					h.Host = s
				}
			case "path":
				if s, ok := l.expectString(it.Value, "path"); ok {
					h.Path = s
				}
			case "service_name":
				if s, ok := l.expectString(it.Value, "service_name"); ok {
					h.ServiceName = s
				}
			case "codec_client_type":
				if s, ok := l.expectEnumOrString(it.Value, "codec_client_type"); ok {
					h.CodecClientType = s
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.core.v3.HealthCheck.HttpHealthCheck", it, &h.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in health_check.http", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "expected_statuses":
				if l.expectLabels(it, 0, 0) {
					h.ExpectedStatuses = append(h.ExpectedStatuses, l.lowerInt64RangeBlock(it))
				}
			case "raw":
				l.lowerRawBlock(it, &h.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &h.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.HealthCheck.HttpHealthCheck", it, &h.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in health_check.http", it.Type.Raw)
			}
		}
	}
	return h
}

func (l *lowerer) lowerInt64RangeBlock(blk *syntax.Block) *ir.Int64RangeSpec {
	r := &ir.Int64RangeSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, blk.Type.Raw) {
				continue
			}
			switch it.KeyName() {
			case "start":
				if v, ok := l.expectInt64(it.Value, "start"); ok {
					r.Start = v
				}
			case "end":
				if v, ok := l.expectInt64(it.Value, "end"); ok {
					r.End = v
				}
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in %s", it.KeyName(), blk.Type.Raw)
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &r.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &r.Passthrough)
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in %s", it.Type.Raw, blk.Type.Raw)
			}
		}
	}
	return r
}

func (l *lowerer) lowerTcpHealthCheckBlock(blk *syntax.Block) *ir.TcpHealthCheckSpec {
	t := &ir.TcpHealthCheckSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "health_check.tcp") {
				continue
			}
			if l.tryLowerExtraAttr("envoy.config.core.v3.HealthCheck.TcpHealthCheck", it, &t.Passthrough) {
				continue
			}
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in health_check.tcp", it.KeyName())
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "send":
				if l.expectLabels(it, 0, 0) {
					t.Send = l.lowerHealthCheckPayloadBlock(it)
				}
			case "receive":
				if l.expectLabels(it, 0, 0) {
					t.Receive = append(t.Receive, l.lowerHealthCheckPayloadBlock(it))
				}
			case "raw":
				l.lowerRawBlock(it, &t.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &t.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.HealthCheck.TcpHealthCheck", it, &t.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in health_check.tcp", it.Type.Raw)
			}
		}
	}
	return t
}

func (l *lowerer) lowerHealthCheckPayloadBlock(blk *syntax.Block) *ir.HealthCheckPayloadSpec {
	p := &ir.HealthCheckPayloadSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, blk.Type.Raw) {
				continue
			}
			switch it.KeyName() {
			case "text":
				if s, ok := l.expectString(it.Value, "text"); ok {
					p.Text = s
				}
			case "binary":
				if s, ok := l.expectString(it.Value, "binary"); ok {
					dec, err := decodeStrictBase64(s)
					if err != nil {
						l.diags.errf(CodeInvalidWirePayload, it.Value.NodeSpan(), "", "provide valid RFC 4648 base64", "invalid base64 in payload binary: %v", err)
						continue
					}
					p.Binary = dec
				}
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in payload", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &p.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &p.Passthrough)
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in payload", it.Type.Raw)
			}
		}
	}
	return p
}

func (l *lowerer) lowerGrpcHealthCheckBlock(blk *syntax.Block) *ir.GrpcHealthCheckSpec {
	g := &ir.GrpcHealthCheckSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "health_check.grpc") {
				continue
			}
			switch it.KeyName() {
			case "service_name":
				if s, ok := l.expectString(it.Value, "service_name"); ok {
					g.ServiceName = s
				}
			case "authority":
				if s, ok := l.expectString(it.Value, "authority"); ok {
					g.Authority = s
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.core.v3.HealthCheck.GrpcHealthCheck", it, &g.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in health_check.grpc", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &g.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &g.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.HealthCheck.GrpcHealthCheck", it, &g.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in health_check.grpc", it.Type.Raw)
			}
		}
	}
	return g
}

func (l *lowerer) lowerEdsBlock(blk *syntax.Block) *ir.EdsSpec {
	e := &ir.EdsSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "eds") {
				continue
			}
			switch it.KeyName() {
			case "service_name":
				if s, ok := l.expectString(it.Value, "service_name"); ok {
					e.ServiceName = s
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.cluster.v3.Cluster.EdsClusterConfig", it, &e.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in eds", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "eds_config", "config_source":
				if l.expectLabels(it, 0, 0) {
					e.EDSConfig = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.ConfigSource", it.Items, it.Span)
				}
			case "raw":
				l.lowerRawBlock(it, &e.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &e.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.cluster.v3.Cluster.EdsClusterConfig", it, &e.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in eds", it.Type.Raw)
			}
		}
	}
	return e
}

func (l *lowerer) lowerHttp2OptionsBlock(blk *syntax.Block) *ir.Http2OptionsSpec {
	h2 := &ir.Http2OptionsSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "http2") {
				continue
			}
			switch it.KeyName() {
			case "max_concurrent_streams":
				if u, ok := l.expectUint32(it.Value, "max_concurrent_streams"); ok {
					h2.MaxConcurrentStreams = &u
				}
			case "initial_stream_window_size":
				if u, ok := l.expectUint32OrByteSize(it.Value, "initial_stream_window_size"); ok {
					h2.InitialStreamWindowSize = &u
				}
			case "initial_connection_window_size":
				if u, ok := l.expectUint32OrByteSize(it.Value, "initial_connection_window_size"); ok {
					h2.InitialConnectionWindowSize = &u
				}
			case "allow_connect":
				if b, ok := l.expectBool(it.Value, "allow_connect"); ok {
					h2.AllowConnect = b
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.core.v3.Http2ProtocolOptions", it, &h2.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in http2", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &h2.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &h2.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.Http2ProtocolOptions", it, &h2.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in http2", it.Type.Raw)
			}
		}
	}
	return h2
}

// --- Endpoints (EDS) ---

func (l *lowerer) lowerEndpointsBlock(blk *syntax.Block, clusterName string) *ir.EndpointsSpec {
	ep := &ir.EndpointsSpec{
		ClusterName: clusterName,
		Span:        blk.Span,
	}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "endpoints") {
				continue
			}
			if l.tryLowerExtraAttr("envoy.config.endpoint.v3.ClusterLoadAssignment", it, &ep.Passthrough) {
				continue
			}
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in endpoints", it.KeyName())
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "locality":
				if loc := l.lowerLocalityEndpointsBlock(it); loc != nil {
					ep.Localities = append(ep.Localities, loc)
				}
			case "policy":
				if l.expectLabels(it, 0, 0) {
					ep.Policy = l.lowerTypedItems("type.googleapis.com/envoy.config.endpoint.v3.ClusterLoadAssignment.Policy", it.Items, it.Span)
				}
			case "raw":
				l.lowerRawBlock(it, &ep.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &ep.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.endpoint.v3.ClusterLoadAssignment", it, &ep.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in endpoints", it.Type.Raw)
			}
		}
	}
	return ep
}

func (l *lowerer) lowerLocalityEndpointsBlock(blk *syntax.Block) *ir.LocalityEndpointsSpec {
	if !l.expectLabels(blk, 0, 0) {
		return nil
	}
	loc := &ir.LocalityEndpointsSpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "locality") {
				continue
			}
			switch it.KeyName() {
			case "region":
				if s, ok := l.expectString(it.Value, "region"); ok {
					loc.Region = s
				}
			case "zone":
				if s, ok := l.expectString(it.Value, "zone"); ok {
					loc.Zone = s
				}
			case "sub_zone":
				if s, ok := l.expectString(it.Value, "sub_zone"); ok {
					loc.SubZone = s
				}
			case "priority":
				if u, ok := l.expectUint32(it.Value, "priority"); ok {
					loc.Priority = u
				}
			case "load_balancing_weight", "weight":
				if u, ok := l.expectUint32(it.Value, it.KeyName()); ok {
					loc.LoadBalancingWeight = &u
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.endpoint.v3.LocalityLbEndpoints", it, &loc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in locality", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "endpoint":
				if e := l.lowerEndpointBlock(it); e != nil {
					loc.Endpoints = append(loc.Endpoints, e)
				}
			case "raw":
				l.lowerRawBlock(it, &loc.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &loc.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.endpoint.v3.LocalityLbEndpoints", it, &loc.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in locality", it.Type.Raw)
			}
		}
	}
	return loc
}

func (l *lowerer) lowerEndpointBlock(blk *syntax.Block) *ir.EndpointSpec {
	if !l.expectLabels(blk, 0, 1) {
		return nil
	}
	e := &ir.EndpointSpec{Span: blk.Span}
	if len(blk.Labels) == 1 {
		e.Address = l.parseAddressString(blk.LabelValues()[0], blk.Labels[0].Span)
	}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "endpoint") {
				continue
			}
			switch it.KeyName() {
			case "address":
				if e.Address != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate address in endpoint")
					continue
				}
				e.Address = l.lowerAddressExpr(it.Value)
			case "weight", "load_balancing_weight":
				if u, ok := l.expectUint32(it.Value, it.KeyName()); ok {
					e.Weight = &u
				}
			case "health_status":
				if s, ok := l.expectEnumOrString(it.Value, "health_status"); ok {
					e.HealthStatus = s
				}
			case "hostname":
				if s, ok := l.expectString(it.Value, "hostname"); ok {
					e.Hostname = s
				}
			case "metadata":
				if ov, ok := l.expectObjectValue(it.Value, "metadata"); ok {
					e.Metadata = ov
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.endpoint.v3.LbEndpoint", it, &e.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in endpoint", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "address":
				if e.Address != nil {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate address in endpoint")
					continue
				}
				e.Address = l.lowerAddressBlock(it)
			case "metadata":
				if l.expectLabels(it, 0, 0) {
					e.Metadata = l.lowerBlockAsObjectValue(it)
				}
			case "raw":
				l.lowerRawBlock(it, &e.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &e.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.endpoint.v3.LbEndpoint", it, &e.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in endpoint", it.Type.Raw)
			}
		}
	}
	return e
}

// --- Secret (SDS) ---

func (l *lowerer) lowerSecretBlock(blk *syntax.Block, name string) *ir.SecretSpec {
	s := &ir.SecretSpec{Name: name, Span: blk.Span}
	seen := make(map[string]diag.Span)
	variantCount := 0
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "secret") {
				continue
			}
			switch it.KeyName() {
			case "generic_secret":
				variantCount++
				if variantCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "a secret may specify only one variant", "conflicting secret variant 'generic_secret'")
				}
				s.Kind = ir.SecretGenericSecret
				s.GenericSecret = l.lowerDataSourceExpr(it.Value, false, "generic_secret")
			case "session_ticket_keys":
				variantCount++
				if variantCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "a secret may specify only one variant", "conflicting secret variant 'session_ticket_keys'")
				}
				s.Kind = ir.SecretSessionTicketKeys
				if list, ok := it.Value.(*syntax.ListExpr); ok {
					for _, el := range list.Elements {
						if ds := l.lowerDataSourceExpr(el, false, "session_ticket_keys"); ds != nil {
							s.SessionTicketKeys = append(s.SessionTicketKeys, ds)
						}
					}
				} else {
					l.diags.errf(CodeTypeMismatch, it.Value.NodeSpan(), "", "use a list of DataSource constructors", "session_ticket_keys must be a list of DataSource constructors")
				}
			default:
				if l.tryLowerExtraAttr("envoy.extensions.transport_sockets.tls.v3.Secret", it, &s.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown attribute %q in secret", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "tls_certificate", "certificate":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				variantCount++
				if variantCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "a secret may specify only one variant", "conflicting secret variant 'tls_certificate'")
				}
				s.Kind = ir.SecretTlsCertificate
				s.TlsCertificate = l.lowerTlsCertificateBlock(it)
			case "validation_context", "validation":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				variantCount++
				if variantCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "a secret may specify only one variant", "conflicting secret variant 'validation_context'")
				}
				s.Kind = ir.SecretValidationContext
				s.ValidationContext = l.lowerValidationContextBlock(it)
			case "session_ticket_keys":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				variantCount++
				if variantCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "a secret may specify only one variant", "conflicting secret variant 'session_ticket_keys'")
				}
				s.Kind = ir.SecretSessionTicketKeys
				for _, child := range it.Items {
					if ca, ok := child.(*syntax.Attribute); ok && ca.KeyName() == "keys" {
						if list, ok := ca.Value.(*syntax.ListExpr); ok {
							for _, el := range list.Elements {
								if ds := l.lowerDataSourceExpr(el, false, "keys"); ds != nil {
									s.SessionTicketKeys = append(s.SessionTicketKeys, ds)
								}
							}
						}
					} else if cb, ok := child.(*syntax.Block); ok {
						if l.rejectNestedDirective(cb) {
							continue
						}
						if cb.Type.Raw == "key" && l.expectLabels(cb, 0, 0) {
							s.SessionTicketKeys = append(s.SessionTicketKeys, l.lowerDataSourceBlock(cb))
						}
					}
				}
			case "generic_secret":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				variantCount++
				if variantCount > 1 {
					l.diags.errf(CodeOneofConflict, it.Span, "", "a secret may specify only one variant", "conflicting secret variant 'generic_secret'")
				}
				s.Kind = ir.SecretGenericSecret
				// Support either generic_secret { secret = file("...") } or direct DataSource block fields.
				hasSecretAttr := false
				for _, child := range it.Items {
					if ca, ok := child.(*syntax.Attribute); ok && ca.KeyName() == "secret" {
						hasSecretAttr = true
						s.GenericSecret = l.lowerDataSourceExpr(ca.Value, false, "secret")
					} else if cb, ok := child.(*syntax.Block); ok && l.rejectNestedDirective(cb) {
						continue
					}
				}
				if !hasSecretAttr {
					s.GenericSecret = l.lowerDataSourceBlock(it)
				}
			case "raw":
				l.lowerRawBlock(it, &s.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &s.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.extensions.transport_sockets.tls.v3.Secret", it, &s.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in secret", it.Type.Raw)
			}
		}
	}
	return s
}
