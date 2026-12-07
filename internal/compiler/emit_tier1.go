package compiler

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	accesslogv3 "github.com/envoyproxy/go-control-plane/envoy/config/accesslog/v3"
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	metricsv3 "github.com/envoyproxy/go-control-plane/envoy/config/metrics/v3"
	overloadv3 "github.com/envoyproxy/go-control-plane/envoy/config/overload/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	tracev3 "github.com/envoyproxy/go-control-plane/envoy/config/trace/v3"
	fileaccesslogv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/access_loggers/file/v3"
	streamaccesslogv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/access_loggers/stream/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	tcpproxyv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/tcp_proxy/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	matcherv3 "github.com/envoyproxy/go-control-plane/envoy/type/matcher/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func markByName(pop *populatedTree, msg proto.Message, fieldName string, sp diag.Span) {
	if pop == nil || msg == nil {
		return
	}
	fd := msg.ProtoReflect().Descriptor().Fields().ByName(protoreflect.Name(fieldName))
	if fd != nil {
		pop.markFieldDesc(fd, sp)
	}
}

func markChildByName(pop *populatedTree, msg proto.Message, fieldName string, child *populatedTree, sp diag.Span) {
	if pop == nil || msg == nil || child == nil {
		return
	}
	fd := msg.ProtoReflect().Descriptor().Fields().ByName(protoreflect.Name(fieldName))
	if fd != nil {
		pop.markChildDesc(fd, child, sp)
	}
}

func durationToPB(d *ir.DurationValue) *durationpb.Duration {
	if d == nil {
		return nil
	}
	return &durationpb.Duration{
		Seconds: d.Seconds,
		Nanos:   d.Nanos,
	}
}

func (e *emitter) lookupEnumByName(ed protoreflect.EnumDescriptor, name string, protoPath string, sp diag.Span) (protoreflect.EnumNumber, bool) {
	if strings.HasPrefix(name, "enum(") && strings.HasSuffix(name, ")") {
		rawNum := strings.TrimSuffix(strings.TrimPrefix(name, "enum("), ")")
		n, err := strconv.ParseInt(rawNum, 10, 32)
		if err == nil {
			return protoreflect.EnumNumber(n), true
		}
	}
	ev := ed.Values().ByName(protoreflect.Name(name))
	if ev == nil {
		e.dc.errf(
			CodeTypeMismatch,
			sp,
			protoPath,
			fmt.Sprintf("valid values: %v", enumValueNames(ed)),
			"unknown enum value %q for %s",
			name, ed.FullName(),
		)
		return 0, false
	}
	return ev.Number(), true
}

func (e *emitter) emitTypedInto(tm *ir.TypedMessage, target proto.Message, protoPath string) bool {
	if tm == nil || target == nil {
		return false
	}
	built := e.emitTypedMessage(tm, protoPath)
	if built == nil {
		return false
	}
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(built)
	if err != nil {
		e.dc.errf(CodeEncodeFailed, tm.Span, protoPath, "", "failed to marshal typed message %q: %v", tm.TypeURL, err)
		return false
	}
	if err := proto.Unmarshal(raw, target); err != nil {
		e.dc.errf(CodeEncodeFailed, tm.Span, protoPath, "", "failed to unmarshal typed message %q into %s: %v", tm.TypeURL, target.ProtoReflect().Descriptor().FullName(), err)
		return false
	}
	return true
}

// --- Bootstrap ---

func (e *emitter) emitBootstrapNode(b *ir.BootstrapNode, path string) *bootstrapv3.Bootstrap {
	out := &bootstrapv3.Bootstrap{}
	pop := newPopulatedTree()
	e.curProv.Record(path, b.Span)

	if b.Node != nil {
		p := joinProtoPath(path, "node")
		nodeMsg, nodePop := e.emitNode(b.Node, p)
		out.Node = nodeMsg
		markChildByName(pop, out, "node", nodePop, b.Node.Span)
	}
	if b.Admin != nil {
		p := joinProtoPath(path, "admin")
		adminMsg, adminPop := e.emitAdmin(b.Admin, p)
		out.Admin = adminMsg
		markChildByName(pop, out, "admin", adminPop, b.Admin.Span)
	}
	if b.DynamicResources != nil {
		p := joinProtoPath(path, "dynamic_resources")
		drMsg, drPop := e.emitDynamicResources(b.DynamicResources, p)
		out.DynamicResources = drMsg
		markChildByName(pop, out, "dynamic_resources", drPop, b.DynamicResources.Span)
	}
	if b.LayeredRuntime != nil {
		p := joinProtoPath(path, "layered_runtime")
		lr := &bootstrapv3.LayeredRuntime{}
		if e.emitTypedInto(b.LayeredRuntime, lr, p) {
			out.LayeredRuntime = lr
			markByName(pop, out, "layered_runtime", b.LayeredRuntime.Span)
		}
	}
	if len(b.StatsSinks) > 0 {
		for i, sink := range b.StatsSinks {
			p := joinProtoIndex(joinProtoPath(path, "stats_sinks"), i)
			out.StatsSinks = append(out.StatsSinks, e.emitStatsSink(sink, p))
		}
		markByName(pop, out, "stats_sinks", b.Span)
	}
	if len(b.BootstrapExtensions) > 0 {
		bePath := joinProtoPath(path, "bootstrap_extensions")
		e.curProv.Record(bePath, b.Span)
		for i, ext := range b.BootstrapExtensions {
			p := joinProtoIndex(bePath, i)
			out.BootstrapExtensions = append(out.BootstrapExtensions, e.emitTypedExtensionConfig(ext, p))
		}
		markByName(pop, out, "bootstrap_extensions", b.Span)
	}
	if b.OverloadManager != nil {
		p := joinProtoPath(path, "overload_manager")
		om := &overloadv3.OverloadManager{}
		if e.emitTypedInto(b.OverloadManager, om, p) {
			out.OverloadManager = om
			markByName(pop, out, "overload_manager", b.OverloadManager.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), b.Passthrough, pop, path, b.Span)
	return out
}

func (e *emitter) emitNode(n *ir.NodeSpec, path string) (*corev3.Node, *populatedTree) {
	out := &corev3.Node{}
	pop := newPopulatedTree()
	e.curProv.Record(path, n.Span)

	if n.ID != "" {
		out.Id = n.ID
		markByName(pop, out, "id", n.Span)
		e.curProv.Record(joinProtoPath(path, "id"), n.Span)
	}
	if n.Cluster != "" {
		out.Cluster = n.Cluster
		markByName(pop, out, "cluster", n.Span)
		e.curProv.Record(joinProtoPath(path, "cluster"), n.Span)
	}
	if n.Locality != nil {
		p := joinProtoPath(path, "locality")
		locMsg, locPop := e.emitLocalityID(n.Locality, p)
		out.Locality = locMsg
		markChildByName(pop, out, "locality", locPop, n.Locality.Span)
	}
	if n.Metadata != nil {
		p := joinProtoPath(path, "metadata")
		st, err := buildStructPB(n.Metadata)
		if err != nil {
			e.dc.errf(CodeTypeMismatch, n.Metadata.Span, p, "", "invalid node metadata: %v", err)
		} else {
			out.Metadata = st
			markByName(pop, out, "metadata", n.Metadata.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), n.Passthrough, pop, path, n.Span)
	return out, pop
}

func (e *emitter) emitLocalityID(loc *ir.LocalityIDSpec, path string) (*corev3.Locality, *populatedTree) {
	out := &corev3.Locality{}
	pop := newPopulatedTree()
	e.curProv.Record(path, loc.Span)

	if loc.Region != "" {
		out.Region = loc.Region
		markByName(pop, out, "region", loc.Span)
	}
	if loc.Zone != "" {
		out.Zone = loc.Zone
		markByName(pop, out, "zone", loc.Span)
	}
	if loc.SubZone != "" {
		out.SubZone = loc.SubZone
		markByName(pop, out, "sub_zone", loc.Span)
	}
	e.applyPassthrough(out.ProtoReflect(), loc.Passthrough, pop, path, loc.Span)
	return out, pop
}

func (e *emitter) emitAdmin(a *ir.AdminSpec, path string) (*bootstrapv3.Admin, *populatedTree) {
	out := &bootstrapv3.Admin{}
	pop := newPopulatedTree()
	e.curProv.Record(path, a.Span)

	if a.Address != nil {
		p := joinProtoPath(path, "address")
		addrMsg, addrPop := e.emitAddress(a.Address, p)
		out.Address = addrMsg
		markChildByName(pop, out, "address", addrPop, a.Address.Span)
	}
	if len(a.AccessLogs) > 0 {
		for i, al := range a.AccessLogs {
			p := joinProtoIndex(joinProtoPath(path, "access_log"), i)
			out.AccessLog = append(out.AccessLog, e.emitAccessLog(al, p))
		}
		markByName(pop, out, "access_log", a.Span)
	}
	if a.AccessLogPath != "" {
		out.AccessLogPath = a.AccessLogPath
		markByName(pop, out, "access_log_path", a.Span)
	}
	if a.ProfilePath != "" {
		out.ProfilePath = a.ProfilePath
		markByName(pop, out, "profile_path", a.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), a.Passthrough, pop, path, a.Span)
	return out, pop
}

func (e *emitter) emitDynamicResources(dr *ir.DynamicResourcesSpec, path string) (*bootstrapv3.Bootstrap_DynamicResources, *populatedTree) {
	out := &bootstrapv3.Bootstrap_DynamicResources{}
	pop := newPopulatedTree()
	e.curProv.Record(path, dr.Span)

	if dr.LDSConfig != nil {
		p := joinProtoPath(path, "lds_config")
		cs := &corev3.ConfigSource{}
		if e.emitTypedInto(dr.LDSConfig, cs, p) {
			out.LdsConfig = cs
			markByName(pop, out, "lds_config", dr.LDSConfig.Span)
		}
	}
	if dr.CDSConfig != nil {
		p := joinProtoPath(path, "cds_config")
		cs := &corev3.ConfigSource{}
		if e.emitTypedInto(dr.CDSConfig, cs, p) {
			out.CdsConfig = cs
			markByName(pop, out, "cds_config", dr.CDSConfig.Span)
		}
	}
	if dr.ADSConfig != nil {
		p := joinProtoPath(path, "ads_config")
		acs := &corev3.ApiConfigSource{}
		if e.emitTypedInto(dr.ADSConfig, acs, p) {
			out.AdsConfig = acs
			markByName(pop, out, "ads_config", dr.ADSConfig.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), dr.Passthrough, pop, path, dr.Span)
	return out, pop
}

func (e *emitter) emitGenericExtensionAny(ge *ir.GenericExtensionSpec, tcPath string) (*anypb.Any, diag.Span) {
	if ge == nil {
		return nil, diag.Span{}
	}
	if ge.Typed != nil {
		if inner := e.emitTypedMessage(ge.Typed, tcPath); inner != nil {
			return e.packAnyOrError(inner, normalizeTypeURLPreservingDomain(ge.Typed.TypeURL), tcPath, ge.Typed.Span), ge.Typed.Span
		}
		return nil, ge.Typed.Span
	}
	if ge.Raw != nil {
		return e.emitRawAny(ge.Raw, tcPath), ge.Raw.Span
	}
	return nil, ge.Span
}

func (e *emitter) emitTypedExtensionConfig(ge *ir.GenericExtensionSpec, path string) *corev3.TypedExtensionConfig {
	out := &corev3.TypedExtensionConfig{Name: ge.Name}
	pop := newPopulatedTree()
	e.curProv.Record(path, ge.Span)
	if ge.Name != "" {
		markByName(pop, out, "name", ge.Span)
		e.curProv.Record(joinProtoPath(path, "name"), ge.Span)
	}
	tcPath := joinProtoPath(path, "typed_config")
	if a, sp := e.emitGenericExtensionAny(ge, tcPath); a != nil {
		out.TypedConfig = a
		markByName(pop, out, "typed_config", sp)
		e.curProv.Record(tcPath, sp)
	}
	e.applyPassthrough(out.ProtoReflect(), ge.Passthrough, pop, path, ge.Span)
	return out
}

func (e *emitter) emitStatsSink(ge *ir.GenericExtensionSpec, path string) *metricsv3.StatsSink {
	out := &metricsv3.StatsSink{Name: ge.Name}
	pop := newPopulatedTree()
	e.curProv.Record(path, ge.Span)
	if ge.Name != "" {
		markByName(pop, out, "name", ge.Span)
	}
	tcPath := joinProtoPath(path, "typed_config")
	if a, sp := e.emitGenericExtensionAny(ge, tcPath); a != nil {
		out.ConfigType = &metricsv3.StatsSink_TypedConfig{TypedConfig: a}
		markByName(pop, out, "typed_config", sp)
	}
	e.applyPassthrough(out.ProtoReflect(), ge.Passthrough, pop, path, ge.Span)
	return out
}

// --- Shared Core: Address, DataSource, CidrRange, HeaderMutations, Metadata ---

func (e *emitter) emitAddress(a *ir.AddressSpec, path string) (*corev3.Address, *populatedTree) {
	out := &corev3.Address{}
	pop := newPopulatedTree()
	e.curProv.Record(path, a.Span)

	switch a.Kind {
	case ir.AddressSocket:
		sa := &corev3.SocketAddress{}
		saPop := newPopulatedTree()
		saPath := joinProtoPath(path, "socket_address")
		e.curProv.Record(saPath, a.Span)

		if a.IP != "" {
			sa.Address = a.IP
			markByName(saPop, sa, "address", a.Span)
			e.curProv.Record(joinProtoPath(saPath, "address"), a.Span)
		}
		if a.HasPort {
			sa.PortSpecifier = &corev3.SocketAddress_PortValue{PortValue: a.Port}
			markByName(saPop, sa, "port_value", a.Span)
			e.curProv.Record(joinProtoPath(saPath, "port_value"), a.Span)
		} else if a.NamedPort != "" {
			sa.PortSpecifier = &corev3.SocketAddress_NamedPort{NamedPort: a.NamedPort}
			markByName(saPop, sa, "named_port", a.Span)
			e.curProv.Record(joinProtoPath(saPath, "named_port"), a.Span)
		}
		if a.Protocol != "" {
			if ev, ok := e.lookupEnumByName(sa.Protocol.Descriptor(), a.Protocol, joinProtoPath(saPath, "protocol"), a.Span); ok {
				sa.Protocol = corev3.SocketAddress_Protocol(ev)
				markByName(saPop, sa, "protocol", a.Span)
			}
		}
		if a.ResolverName != "" {
			sa.ResolverName = a.ResolverName
			markByName(saPop, sa, "resolver_name", a.Span)
		}
		if a.IPv4Compat {
			sa.Ipv4Compat = true
			markByName(saPop, sa, "ipv4_compat", a.Span)
		}
		out.Address = &corev3.Address_SocketAddress{SocketAddress: sa}
		markChildByName(pop, out, "socket_address", saPop, a.Span)

	case ir.AddressPipe:
		pipe := &corev3.Pipe{}
		pipePop := newPopulatedTree()
		pipePath := joinProtoPath(path, "pipe")
		e.curProv.Record(pipePath, a.Span)
		if a.PipePath != "" {
			pipe.Path = a.PipePath
			markByName(pipePop, pipe, "path", a.Span)
		}
		if a.PipeMode != 0 {
			pipe.Mode = a.PipeMode
			markByName(pipePop, pipe, "mode", a.Span)
		}
		out.Address = &corev3.Address_Pipe{Pipe: pipe}
		markChildByName(pop, out, "pipe", pipePop, a.Span)

	case ir.AddressEnvoyInternal:
		ei := &corev3.EnvoyInternalAddress{}
		eiPop := newPopulatedTree()
		eiPath := joinProtoPath(path, "envoy_internal_address")
		e.curProv.Record(eiPath, a.Span)
		if a.InternalServerListener != "" {
			ei.AddressNameSpecifier = &corev3.EnvoyInternalAddress_ServerListenerName{ServerListenerName: a.InternalServerListener}
			markByName(eiPop, ei, "server_listener_name", a.Span)
		}
		if a.InternalEndpointID != "" {
			ei.EndpointId = a.InternalEndpointID
			markByName(eiPop, ei, "endpoint_id", a.Span)
		}
		out.Address = &corev3.Address_EnvoyInternalAddress{EnvoyInternalAddress: ei}
		markChildByName(pop, out, "envoy_internal_address", eiPop, a.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), a.Passthrough, pop, path, a.Span)
	return out, pop
}

func (e *emitter) emitDataSource(ds *ir.DataSource, path string) *corev3.DataSource {
	if ds == nil {
		return nil
	}
	out := &corev3.DataSource{}
	pop := newPopulatedTree()
	e.curProv.Record(path, ds.Span)

	switch ds.Kind {
	case ir.DataSourceFilename:
		out.Specifier = &corev3.DataSource_Filename{Filename: ds.Value}
		markByName(pop, out, "filename", ds.Span)
	case ir.DataSourceInlineString:
		out.Specifier = &corev3.DataSource_InlineString{InlineString: ds.Value}
		markByName(pop, out, "inline_string", ds.Span)
	case ir.DataSourceInlineBytes:
		out.Specifier = &corev3.DataSource_InlineBytes{InlineBytes: append([]byte(nil), ds.Bytes...)}
		markByName(pop, out, "inline_bytes", ds.Span)
	case ir.DataSourceEnvironmentVariable:
		out.Specifier = &corev3.DataSource_EnvironmentVariable{EnvironmentVariable: ds.Value}
		markByName(pop, out, "environment_variable", ds.Span)
	}
	if ds.WatchedDirectory != nil {
		p := joinProtoPath(path, "watched_directory")
		wd := &corev3.WatchedDirectory{}
		if e.emitTypedInto(ds.WatchedDirectory, wd, p) {
			out.WatchedDirectory = wd
			markByName(pop, out, "watched_directory", ds.WatchedDirectory.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), ds.Passthrough, pop, path, ds.Span)
	return out
}

func (e *emitter) emitCidrRange(cr *ir.CidrRangeSpec, path string) *corev3.CidrRange {
	out := &corev3.CidrRange{}
	pop := newPopulatedTree()
	e.curProv.Record(path, cr.Span)
	if cr.AddressPrefix != "" {
		out.AddressPrefix = cr.AddressPrefix
		markByName(pop, out, "address_prefix", cr.Span)
	}
	if cr.PrefixLen != nil {
		out.PrefixLen = wrapperspb.UInt32(*cr.PrefixLen)
		markByName(pop, out, "prefix_len", cr.Span)
	}
	e.applyPassthrough(out.ProtoReflect(), cr.Passthrough, pop, path, cr.Span)
	return out
}

func (e *emitter) emitHeaderValueOption(h *ir.HeaderValueOptionSpec, path string) *corev3.HeaderValueOption {
	hv := &corev3.HeaderValue{
		Key:   h.Key,
		Value: h.Value,
	}
	hvPop := newPopulatedTree()
	if h.Key != "" {
		markByName(hvPop, hv, "key", h.Span)
	}
	if h.Value != "" {
		markByName(hvPop, hv, "value", h.Span)
	}

	out := &corev3.HeaderValueOption{
		Header: hv,
	}
	pop := newPopulatedTree()
	e.curProv.Record(path, h.Span)
	markChildByName(pop, out, "header", hvPop, h.Span)

	if h.AppendDeprecated != nil {
		out.Append = wrapperspb.Bool(*h.AppendDeprecated)
		markByName(pop, out, "append", h.Span)
	}
	if h.AppendAction != "" {
		if ev, ok := e.lookupEnumByName(out.AppendAction.Descriptor(), h.AppendAction, joinProtoPath(path, "append_action"), h.Span); ok {
			out.AppendAction = corev3.HeaderValueOption_HeaderAppendAction(ev)
			markByName(pop, out, "append_action", h.Span)
		}
	}
	if h.KeepEmptyValue {
		out.KeepEmptyValue = true
		markByName(pop, out, "keep_empty_value", h.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), h.Passthrough, pop, path, h.Span)
	return out
}

func (e *emitter) emitHeaderMutations(hm *ir.HeaderMutationsSpec, addPath, removePath string) ([]*corev3.HeaderValueOption, []string) {
	if hm == nil {
		return nil, nil
	}
	var add []*corev3.HeaderValueOption
	for i, h := range hm.Options {
		p := joinProtoIndex(addPath, i)
		add = append(add, e.emitHeaderValueOption(h, p))
	}
	var rem []string
	if len(hm.Remove) > 0 {
		rem = append([]string(nil), hm.Remove...)
		e.curProv.Record(removePath, hm.Span)
	}
	return add, rem
}

func (e *emitter) emitMetadataObject(ov *ir.ObjectValue, path string) *corev3.Metadata {
	if ov == nil {
		return nil
	}
	e.curProv.Record(path, ov.Span)
	filterMeta := make(map[string]*structpb.Struct, len(ov.Entries))
	for _, fe := range ov.Entries {
		if subObj, ok := fe.Value.(*ir.ObjectValue); ok {
			st, err := buildStructPB(subObj)
			if err != nil {
				e.dc.errf(CodeTypeMismatch, fe.Span, joinProtoPath(path, fe.Name), "", "invalid metadata[%q]: %v", fe.Name, err)
				continue
			}
			filterMeta[fe.Name] = st
		} else {
			// Single non-object entry wrapped into "envoy.lb" or error.
			e.dc.errf(CodeTypeMismatch, fe.Span, joinProtoPath(path, fe.Name), "metadata maps filter namespace names to objects, e.g. metadata = { \"envoy.lb\" = { canary = true } }", "metadata[%q] must be an object", fe.Name)
		}
	}
	return &corev3.Metadata{FilterMetadata: filterMeta}
}

func (e *emitter) emitNamedExtensionsMap(exts []*ir.NamedExtension, path string, pop *populatedTree, owner proto.Message, fieldName string) map[string]*anypb.Any {
	if len(exts) == 0 {
		return nil
	}
	sorted := make([]*ir.NamedExtension, len(exts))
	copy(sorted, exts)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Key < sorted[j].Key
	})

	fd := owner.ProtoReflect().Descriptor().Fields().ByName(protoreflect.Name(fieldName))
	out := make(map[string]*anypb.Any, len(sorted))
	for _, ne := range sorted {
		if ne == nil {
			continue
		}
		elemPath := joinProtoMapKey(path, protoreflect.StringKind, ne.Key)
		e.curProv.Record(elemPath, ne.Span)
		var a *anypb.Any
		if ne.Typed != nil {
			if inner := e.emitTypedMessage(ne.Typed, elemPath); inner != nil {
				a = e.packAnyOrError(inner, normalizeTypeURLPreservingDomain(ne.Typed.TypeURL), elemPath, ne.Typed.Span)
			}
		} else if ne.Raw != nil {
			a = e.emitRawAny(ne.Raw, elemPath)
		}
		if a != nil {
			out[ne.Key] = a
			if fd != nil {
				pop.markMapKey(fd.Number(), ne.Key, ne.Span)
			}
		}
	}
	return out
}

// --- Listener (LDS) ---

func (e *emitter) emitListener(name string, ls *ir.ListenerSpec, resPT ir.Passthrough, path string) *listenerv3.Listener {
	out := &listenerv3.Listener{}
	pop := newPopulatedTree()
	e.curProv.Record(path, ls.Span)

	if name != "" {
		out.Name = name
		markByName(pop, out, "name", ls.Span)
	}
	if ls.StatPrefix != "" {
		out.StatPrefix = ls.StatPrefix
		markByName(pop, out, "stat_prefix", ls.Span)
		e.curProv.Record(joinProtoPath(path, "stat_prefix"), ls.Span)
	}
	if ls.Address != nil {
		p := joinProtoPath(path, "address")
		addrMsg, addrPop := e.emitAddress(ls.Address, p)
		out.Address = addrMsg
		markChildByName(pop, out, "address", addrPop, ls.Address.Span)
	}
	if len(ls.AdditionalAddresses) > 0 {
		for i, a := range ls.AdditionalAddresses {
			p := joinProtoIndex(joinProtoPath(path, "additional_addresses"), i)
			addrMsg, _ := e.emitAddress(a, joinProtoPath(p, "address"))
			out.AdditionalAddresses = append(out.AdditionalAddresses, &listenerv3.AdditionalAddress{Address: addrMsg})
		}
		markByName(pop, out, "additional_addresses", ls.Span)
	}
	if ls.InternalListener != nil {
		p := joinProtoPath(path, "internal_listener")
		il := &listenerv3.Listener_InternalListenerConfig{}
		e.curProv.Record(p, ls.InternalListener.Span)
		e.applyPassthrough(il.ProtoReflect(), ls.InternalListener.Passthrough, newPopulatedTree(), p, ls.InternalListener.Span)
		out.ListenerSpecifier = &listenerv3.Listener_InternalListener{InternalListener: il}
		markByName(pop, out, "internal_listener", ls.InternalListener.Span)
	}
	if len(ls.ListenerFilters) > 0 {
		for i, lf := range ls.ListenerFilters {
			p := joinProtoIndex(joinProtoPath(path, "listener_filters"), i)
			out.ListenerFilters = append(out.ListenerFilters, e.emitListenerFilter(lf, p))
		}
		markByName(pop, out, "listener_filters", ls.Span)
	}
	if ls.ListenerFiltersTimeout != nil {
		out.ListenerFiltersTimeout = durationToPB(ls.ListenerFiltersTimeout)
		markByName(pop, out, "listener_filters_timeout", ls.ListenerFiltersTimeout.Span)
		e.curProv.Record(joinProtoPath(path, "listener_filters_timeout"), ls.ListenerFiltersTimeout.Span)
	}
	if ls.ContinueOnListenerFiltersTimeout {
		out.ContinueOnListenerFiltersTimeout = true
		markByName(pop, out, "continue_on_listener_filters_timeout", ls.Span)
	}
	if len(ls.AccessLogs) > 0 {
		for i, al := range ls.AccessLogs {
			p := joinProtoIndex(joinProtoPath(path, "access_log"), i)
			out.AccessLog = append(out.AccessLog, e.emitAccessLog(al, p))
		}
		markByName(pop, out, "access_log", ls.Span)
	}
	if len(ls.FilterChains) > 0 {
		for i, fc := range ls.FilterChains {
			p := joinProtoIndex(joinProtoPath(path, "filter_chains"), i)
			out.FilterChains = append(out.FilterChains, e.emitFilterChain(fc, p))
		}
		markByName(pop, out, "filter_chains", ls.Span)
	}
	if ls.DefaultFilterChain != nil {
		p := joinProtoPath(path, "default_filter_chain")
		out.DefaultFilterChain = e.emitFilterChain(ls.DefaultFilterChain, p)
		markByName(pop, out, "default_filter_chain", ls.DefaultFilterChain.Span)
	}
	if ls.PerConnectionBufferLimit != nil {
		out.PerConnectionBufferLimitBytes = wrapperspb.UInt32(*ls.PerConnectionBufferLimit)
		markByName(pop, out, "per_connection_buffer_limit_bytes", ls.Span)
		e.curProv.Record(joinProtoPath(path, "per_connection_buffer_limit_bytes"), ls.Span)
	}
	if ls.EnableReusePort != nil {
		out.EnableReusePort = wrapperspb.Bool(*ls.EnableReusePort)
		markByName(pop, out, "enable_reuse_port", ls.Span)
	}
	if ls.Transparent != nil {
		out.Transparent = wrapperspb.Bool(*ls.Transparent)
		markByName(pop, out, "transparent", ls.Span)
	}
	if ls.Freebind != nil {
		out.Freebind = wrapperspb.Bool(*ls.Freebind)
		markByName(pop, out, "freebind", ls.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), mergePassthroughs(ls.Passthrough, resPT), pop, path, ls.Span)
	return out
}

func (e *emitter) emitListenerFilter(lf *ir.ListenerFilterSpec, path string) *listenerv3.ListenerFilter {
	out := &listenerv3.ListenerFilter{}
	pop := newPopulatedTree()
	e.curProv.Record(path, lf.Span)

	typeURL := ""
	if lf.ShortName != "" {
		typeURL, _ = e.reg.TypeURLForShortName(lf.ShortName)
	} else if lf.Typed != nil {
		typeURL = normalizeTypeURLPreservingDomain(lf.Typed.TypeURL)
	}

	filterName := lf.FilterName
	if filterName == "" && typeURL != "" {
		if canon, ok := e.reg.CanonicalFilterName(typeURL); ok {
			filterName = canon
		}
	}
	if filterName != "" {
		out.Name = filterName
		markByName(pop, out, "name", lf.Span)
	}

	tcPath := joinProtoPath(path, "typed_config")
	switch {
	case lf.Typed != nil:
		if inner := e.emitTypedMessage(lf.Typed, tcPath); inner != nil {
			if a := e.packAnyOrError(inner, normalizeTypeURLPreservingDomain(lf.Typed.TypeURL), tcPath, lf.Typed.Span); a != nil {
				out.ConfigType = &listenerv3.ListenerFilter_TypedConfig{TypedConfig: a}
				markByName(pop, out, "typed_config", lf.Typed.Span)
			}
		}
	case lf.Raw != nil:
		if a := e.emitRawAny(lf.Raw, tcPath); a != nil {
			out.ConfigType = &listenerv3.ListenerFilter_TypedConfig{TypedConfig: a}
			markByName(pop, out, "typed_config", lf.Raw.Span)
		}
	case lf.HasEmptyConfig && typeURL != "":
		if mt, ok := e.reg.FindMessageByURL(typeURL); ok {
			if a := e.packAnyOrError(mt.New().Interface(), typeURL, tcPath, lf.Span); a != nil {
				out.ConfigType = &listenerv3.ListenerFilter_TypedConfig{TypedConfig: a}
				markByName(pop, out, "typed_config", lf.Span)
			}
		}
	}

	if lf.FilterDisabled != nil {
		p := joinProtoPath(path, "filter_disabled")
		pred := &listenerv3.ListenerFilterChainMatchPredicate{}
		if e.emitTypedInto(lf.FilterDisabled, pred, p) {
			out.FilterDisabled = pred
			markByName(pop, out, "filter_disabled", lf.FilterDisabled.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), lf.Passthrough, pop, path, lf.Span)
	return out
}

func (e *emitter) emitFilterChain(fc *ir.FilterChainSpec, path string) *listenerv3.FilterChain {
	out := &listenerv3.FilterChain{}
	pop := newPopulatedTree()
	e.curProv.Record(path, fc.Span)

	if fc.Name != "" {
		out.Name = fc.Name
		markByName(pop, out, "name", fc.Span)
	}
	if fc.Match != nil {
		p := joinProtoPath(path, "filter_chain_match")
		mMsg, mPop := e.emitFilterChainMatch(fc.Match, p)
		out.FilterChainMatch = mMsg
		markChildByName(pop, out, "filter_chain_match", mPop, fc.Match.Span)
	}
	if fc.TransportSocket != nil {
		p := joinProtoPath(path, "transport_socket")
		out.TransportSocket = e.emitTransportSocket(fc.TransportSocket, p)
		markByName(pop, out, "transport_socket", fc.TransportSocket.Span)
	}
	if len(fc.Filters) > 0 {
		for i, nf := range fc.Filters {
			p := joinProtoIndex(joinProtoPath(path, "filters"), i)
			out.Filters = append(out.Filters, e.emitNetworkFilter(nf, p))
		}
		markByName(pop, out, "filters", fc.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), fc.Passthrough, pop, path, fc.Span)
	return out
}

func (e *emitter) emitFilterChainMatch(m *ir.FilterChainMatchSpec, path string) (*listenerv3.FilterChainMatch, *populatedTree) {
	out := &listenerv3.FilterChainMatch{}
	pop := newPopulatedTree()
	e.curProv.Record(path, m.Span)

	if m.DestinationPort != nil {
		out.DestinationPort = wrapperspb.UInt32(*m.DestinationPort)
		markByName(pop, out, "destination_port", m.Span)
	}
	if len(m.PrefixRanges) > 0 {
		for i, cr := range m.PrefixRanges {
			out.PrefixRanges = append(out.PrefixRanges, e.emitCidrRange(cr, joinProtoIndex(joinProtoPath(path, "prefix_ranges"), i)))
		}
		markByName(pop, out, "prefix_ranges", m.Span)
	}
	if len(m.ServerNames) > 0 {
		out.ServerNames = append([]string(nil), m.ServerNames...)
		markByName(pop, out, "server_names", m.Span)
	}
	if m.TransportProtocol != "" {
		out.TransportProtocol = m.TransportProtocol
		markByName(pop, out, "transport_protocol", m.Span)
	}
	if len(m.ApplicationProtocols) > 0 {
		out.ApplicationProtocols = append([]string(nil), m.ApplicationProtocols...)
		markByName(pop, out, "application_protocols", m.Span)
	}
	if len(m.SourcePrefixRanges) > 0 {
		for i, cr := range m.SourcePrefixRanges {
			out.SourcePrefixRanges = append(out.SourcePrefixRanges, e.emitCidrRange(cr, joinProtoIndex(joinProtoPath(path, "source_prefix_ranges"), i)))
		}
		markByName(pop, out, "source_prefix_ranges", m.Span)
	}
	if len(m.SourcePorts) > 0 {
		out.SourcePorts = append([]uint32(nil), m.SourcePorts...)
		markByName(pop, out, "source_ports", m.Span)
	}
	if m.AddressSuffix != "" {
		out.AddressSuffix = m.AddressSuffix
		markByName(pop, out, "address_suffix", m.Span)
	}
	if m.SuffixLen != nil {
		out.SuffixLen = wrapperspb.UInt32(*m.SuffixLen)
		markByName(pop, out, "suffix_len", m.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), m.Passthrough, pop, path, m.Span)
	return out, pop
}

// --- TLS & TransportSocket ---

func (e *emitter) emitTransportSocket(ts *ir.TransportSocketSpec, path string) *corev3.TransportSocket {
	out := &corev3.TransportSocket{}
	pop := newPopulatedTree()
	e.curProv.Record(path, ts.Span)

	tcPath := joinProtoPath(path, "typed_config")
	socketName := ts.SocketName

	switch {
	case ts.TLS != nil:
		var tlsMsg proto.Message
		var typeURL string
		if ts.TLS.IsDownstream {
			typeURL = "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext"
			tlsMsg = e.emitDownstreamTlsContext(ts.TLS, tcPath)
		} else {
			typeURL = "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext"
			tlsMsg = e.emitUpstreamTlsContext(ts.TLS, tcPath)
		}
		if socketName == "" {
			if canon, ok := e.reg.CanonicalFilterName(typeURL); ok {
				socketName = canon
			} else {
				socketName = "envoy.transport_sockets.tls"
			}
		}
		if a := e.packAnyOrError(tlsMsg, typeURL, tcPath, ts.TLS.Span); a != nil {
			out.ConfigType = &corev3.TransportSocket_TypedConfig{TypedConfig: a}
			markByName(pop, out, "typed_config", ts.TLS.Span)
		}

	case ts.Typed != nil:
		normURL := normalizeTypeURLPreservingDomain(ts.Typed.TypeURL)
		if socketName == "" {
			if canon, ok := e.reg.CanonicalFilterName(normURL); ok {
				socketName = canon
			}
		}
		if inner := e.emitTypedMessage(ts.Typed, tcPath); inner != nil {
			if a := e.packAnyOrError(inner, normURL, tcPath, ts.Typed.Span); a != nil {
				out.ConfigType = &corev3.TransportSocket_TypedConfig{TypedConfig: a}
				markByName(pop, out, "typed_config", ts.Typed.Span)
			}
		}

	case ts.Raw != nil:
		if a := e.emitRawAny(ts.Raw, tcPath); a != nil {
			out.ConfigType = &corev3.TransportSocket_TypedConfig{TypedConfig: a}
			markByName(pop, out, "typed_config", ts.Raw.Span)
		}
	}

	if socketName != "" {
		out.Name = socketName
		markByName(pop, out, "name", ts.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), ts.Passthrough, pop, path, ts.Span)
	return out
}

func (e *emitter) emitCommonTlsContext(tls *ir.TlsContextSpec, path string) (*tlsv3.CommonTlsContext, *populatedTree, bool) {
	ctc := &tlsv3.CommonTlsContext{}
	ctcPop := newPopulatedTree()
	hasAny := false

	if tls.MinVersion != "" || tls.MaxVersion != "" || len(tls.CipherSuites) > 0 {
		hasAny = true
		tp := &tlsv3.TlsParameters{}
		tpPop := newPopulatedTree()
		tpPath := joinProtoPath(path, "tls_params")
		if tls.MinVersion != "" {
			if ev, ok := e.lookupEnumByName(tp.TlsMinimumProtocolVersion.Descriptor(), tls.MinVersion, joinProtoPath(tpPath, "tls_minimum_protocol_version"), tls.Span); ok {
				tp.TlsMinimumProtocolVersion = tlsv3.TlsParameters_TlsProtocol(ev)
				markByName(tpPop, tp, "tls_minimum_protocol_version", tls.Span)
			}
		}
		if tls.MaxVersion != "" {
			if ev, ok := e.lookupEnumByName(tp.TlsMaximumProtocolVersion.Descriptor(), tls.MaxVersion, joinProtoPath(tpPath, "tls_maximum_protocol_version"), tls.Span); ok {
				tp.TlsMaximumProtocolVersion = tlsv3.TlsParameters_TlsProtocol(ev)
				markByName(tpPop, tp, "tls_maximum_protocol_version", tls.Span)
			}
		}
		if len(tls.CipherSuites) > 0 {
			tp.CipherSuites = append([]string(nil), tls.CipherSuites...)
			markByName(tpPop, tp, "cipher_suites", tls.Span)
		}
		ctc.TlsParams = tp
		markChildByName(ctcPop, ctc, "tls_params", tpPop, tls.Span)
	}

	if len(tls.Certificates) > 0 {
		hasAny = true
		for i, cert := range tls.Certificates {
			p := joinProtoIndex(joinProtoPath(path, "tls_certificates"), i)
			ctc.TlsCertificates = append(ctc.TlsCertificates, e.emitTlsCertificate(cert, p))
		}
		markByName(ctcPop, ctc, "tls_certificates", tls.Span)
	}

	if len(tls.CertificateSDS) > 0 {
		hasAny = true
		for i, ref := range tls.CertificateSDS {
			p := joinProtoIndex(joinProtoPath(path, "tls_certificate_sds_secret_configs"), i)
			ctc.TlsCertificateSdsSecretConfigs = append(ctc.TlsCertificateSdsSecretConfigs, e.emitSdsSecretConfig(ref, p))
		}
		markByName(ctcPop, ctc, "tls_certificate_sds_secret_configs", tls.Span)
	}

	if tls.Validation != nil {
		hasAny = true
		p := joinProtoPath(path, "validation_context")
		vc, vcPop := e.emitValidationContext(tls.Validation, p)
		ctc.ValidationContextType = &tlsv3.CommonTlsContext_ValidationContext{ValidationContext: vc}
		markChildByName(ctcPop, ctc, "validation_context", vcPop, tls.Validation.Span)
	} else if tls.ValidationSDS != nil {
		hasAny = true
		p := joinProtoPath(path, "validation_context_sds_secret_config")
		ctc.ValidationContextType = &tlsv3.CommonTlsContext_ValidationContextSdsSecretConfig{
			ValidationContextSdsSecretConfig: e.emitSdsSecretConfig(tls.ValidationSDS, p),
		}
		markByName(ctcPop, ctc, "validation_context_sds_secret_config", tls.ValidationSDS.Span)
	} else if tls.CombinedValidation != nil {
		hasAny = true
		p := joinProtoPath(path, "combined_validation_context")
		cvc, cvcPop := e.emitCombinedValidationContext(tls.CombinedValidation, p)
		ctc.ValidationContextType = &tlsv3.CommonTlsContext_CombinedValidationContext{
			CombinedValidationContext: cvc,
		}
		markChildByName(ctcPop, ctc, "combined_validation_context", cvcPop, tls.CombinedValidation.Span)
	}

	if len(tls.ALPNProtocols) > 0 {
		hasAny = true
		ctc.AlpnProtocols = append([]string(nil), tls.ALPNProtocols...)
		markByName(ctcPop, ctc, "alpn_protocols", tls.Span)
	}

	return ctc, ctcPop, hasAny
}

func (e *emitter) emitDownstreamTlsContext(tls *ir.TlsContextSpec, path string) *tlsv3.DownstreamTlsContext {
	out := &tlsv3.DownstreamTlsContext{}
	pop := newPopulatedTree()
	e.curProv.Record(path, tls.Span)

	ctcPath := joinProtoPath(path, "common_tls_context")
	if ctc, ctcPop, hasCTC := e.emitCommonTlsContext(tls, ctcPath); hasCTC {
		out.CommonTlsContext = ctc
		markChildByName(pop, out, "common_tls_context", ctcPop, tls.Span)
	}
	if tls.RequireClientCertificate != nil {
		out.RequireClientCertificate = wrapperspb.Bool(*tls.RequireClientCertificate)
		markByName(pop, out, "require_client_certificate", tls.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), tls.Passthrough, pop, path, tls.Span)
	return out
}

func (e *emitter) emitUpstreamTlsContext(tls *ir.TlsContextSpec, path string) *tlsv3.UpstreamTlsContext {
	out := &tlsv3.UpstreamTlsContext{}
	pop := newPopulatedTree()
	e.curProv.Record(path, tls.Span)

	ctcPath := joinProtoPath(path, "common_tls_context")
	if ctc, ctcPop, hasCTC := e.emitCommonTlsContext(tls, ctcPath); hasCTC {
		out.CommonTlsContext = ctc
		markChildByName(pop, out, "common_tls_context", ctcPop, tls.Span)
	}
	if tls.SNI != "" {
		out.Sni = tls.SNI
		markByName(pop, out, "sni", tls.Span)
	}
	if tls.AllowRenegotiation {
		out.AllowRenegotiation = true
		markByName(pop, out, "allow_renegotiation", tls.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), tls.Passthrough, pop, path, tls.Span)
	return out
}

func (e *emitter) emitTlsCertificate(cert *ir.TlsCertificateSpec, path string) *tlsv3.TlsCertificate {
	out := &tlsv3.TlsCertificate{}
	pop := newPopulatedTree()
	e.curProv.Record(path, cert.Span)

	if cert.Chain != nil {
		out.CertificateChain = e.emitDataSource(cert.Chain, joinProtoPath(path, "certificate_chain"))
		markByName(pop, out, "certificate_chain", cert.Chain.Span)
	}
	if cert.PrivateKey != nil {
		out.PrivateKey = e.emitDataSource(cert.PrivateKey, joinProtoPath(path, "private_key"))
		markByName(pop, out, "private_key", cert.PrivateKey.Span)
	}
	if cert.Password != nil {
		out.Password = e.emitDataSource(cert.Password, joinProtoPath(path, "password"))
		markByName(pop, out, "password", cert.Password.Span)
	}
	if cert.OCSPStaple != nil {
		out.OcspStaple = e.emitDataSource(cert.OCSPStaple, joinProtoPath(path, "ocsp_staple"))
		markByName(pop, out, "ocsp_staple", cert.OCSPStaple.Span)
	}
	if cert.WatchedDirectory != nil {
		p := joinProtoPath(path, "watched_directory")
		wd := &corev3.WatchedDirectory{}
		if e.emitTypedInto(cert.WatchedDirectory, wd, p) {
			out.WatchedDirectory = wd
			markByName(pop, out, "watched_directory", cert.WatchedDirectory.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), cert.Passthrough, pop, path, cert.Span)
	return out
}

func (e *emitter) emitCombinedValidationContext(cvc *ir.CombinedValidationContextSpec, path string) (*tlsv3.CommonTlsContext_CombinedCertificateValidationContext, *populatedTree) {
	out := &tlsv3.CommonTlsContext_CombinedCertificateValidationContext{}
	pop := newPopulatedTree()
	e.curProv.Record(path, cvc.Span)

	if cvc.DefaultValidation != nil {
		p := joinProtoPath(path, "default_validation_context")
		vc, vcPop := e.emitValidationContext(cvc.DefaultValidation, p)
		out.DefaultValidationContext = vc
		markChildByName(pop, out, "default_validation_context", vcPop, cvc.DefaultValidation.Span)
	}
	if cvc.ValidationSDS != nil {
		p := joinProtoPath(path, "validation_context_sds_secret_config")
		out.ValidationContextSdsSecretConfig = e.emitSdsSecretConfig(cvc.ValidationSDS, p)
		markByName(pop, out, "validation_context_sds_secret_config", cvc.ValidationSDS.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), cvc.Passthrough, pop, path, cvc.Span)
	return out, pop
}

func (e *emitter) emitValidationContext(vc *ir.ValidationContextSpec, path string) (*tlsv3.CertificateValidationContext, *populatedTree) {
	out := &tlsv3.CertificateValidationContext{}
	pop := newPopulatedTree()
	e.curProv.Record(path, vc.Span)

	if vc.TrustedCA != nil {
		out.TrustedCa = e.emitDataSource(vc.TrustedCA, joinProtoPath(path, "trusted_ca"))
		markByName(pop, out, "trusted_ca", vc.TrustedCA.Span)
	}
	if vc.CRL != nil {
		out.Crl = e.emitDataSource(vc.CRL, joinProtoPath(path, "crl"))
		markByName(pop, out, "crl", vc.CRL.Span)
	}
	if len(vc.MatchTypedSubjectAltNames) > 0 {
		for i, tm := range vc.MatchTypedSubjectAltNames {
			p := joinProtoIndex(joinProtoPath(path, "match_typed_subject_alt_names"), i)
			san := &tlsv3.SubjectAltNameMatcher{}
			if e.emitTypedInto(tm, san, p) {
				out.MatchTypedSubjectAltNames = append(out.MatchTypedSubjectAltNames, san)
			}
		}
		markByName(pop, out, "match_typed_subject_alt_names", vc.Span)
	}
	if vc.OnlyVerifyLeafCertCRL {
		out.OnlyVerifyLeafCertCrl = true
		markByName(pop, out, "only_verify_leaf_cert_crl", vc.Span)
	}
	if vc.WatchedDirectory != nil {
		p := joinProtoPath(path, "watched_directory")
		wd := &corev3.WatchedDirectory{}
		if e.emitTypedInto(vc.WatchedDirectory, wd, p) {
			out.WatchedDirectory = wd
			markByName(pop, out, "watched_directory", vc.WatchedDirectory.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), vc.Passthrough, pop, path, vc.Span)
	return out, pop
}

func (e *emitter) emitSdsSecretConfig(ref *ir.SDSRefValue, path string) *tlsv3.SdsSecretConfig {
	out := &tlsv3.SdsSecretConfig{
		Name: ref.Name,
	}
	e.curProv.Record(path, ref.Span)
	if ref.SDSConfig != nil {
		cs := &corev3.ConfigSource{}
		if e.emitTypedInto(ref.SDSConfig, cs, joinProtoPath(path, "sds_config")) {
			out.SdsConfig = cs
		}
	}
	return out
}

// --- Network Filters: HCM, TcpProxy, Generic ---

func (e *emitter) emitNetworkFilter(nf *ir.NetworkFilterSpec, path string) *listenerv3.Filter {
	out := &listenerv3.Filter{}
	pop := newPopulatedTree()
	e.curProv.Record(path, nf.Span)

	tcPath := joinProtoPath(path, "typed_config")
	name := nf.FilterName

	switch nf.Kind {
	case ir.NetworkFilterHCM:
		typeURL := "type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager"
		if name == "" && nf.HCM != nil {
			name = nf.HCM.FilterName
		}
		if name == "" {
			if canon, ok := e.reg.CanonicalFilterName(typeURL); ok {
				name = canon
			} else {
				name = "envoy.filters.network.http_connection_manager"
			}
		}
		if nf.HCM != nil {
			hcmMsg := e.emitHCM(nf.HCM, tcPath)
			if a := e.packAnyOrError(hcmMsg, typeURL, tcPath, nf.HCM.Span); a != nil {
				out.ConfigType = &listenerv3.Filter_TypedConfig{TypedConfig: a}
				markByName(pop, out, "typed_config", nf.HCM.Span)
			}
		}

	case ir.NetworkFilterTcpProxy:
		typeURL := "type.googleapis.com/envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy"
		if name == "" && nf.TcpProxy != nil {
			name = nf.TcpProxy.FilterName
		}
		if name == "" {
			if canon, ok := e.reg.CanonicalFilterName(typeURL); ok {
				name = canon
			} else {
				name = "envoy.filters.network.tcp_proxy"
			}
		}
		if nf.TcpProxy != nil {
			tpMsg := e.emitTcpProxy(nf.TcpProxy, tcPath)
			if a := e.packAnyOrError(tpMsg, typeURL, tcPath, nf.TcpProxy.Span); a != nil {
				out.ConfigType = &listenerv3.Filter_TypedConfig{TypedConfig: a}
				markByName(pop, out, "typed_config", nf.TcpProxy.Span)
			}
		}

	case ir.NetworkFilterGeneric:
		if nf.Typed != nil {
			normURL := normalizeTypeURLPreservingDomain(nf.Typed.TypeURL)
			if name == "" {
				if canon, ok := e.reg.CanonicalFilterName(normURL); ok {
					name = canon
				}
			}
			if inner := e.emitTypedMessage(nf.Typed, tcPath); inner != nil {
				if a := e.packAnyOrError(inner, normURL, tcPath, nf.Typed.Span); a != nil {
					out.ConfigType = &listenerv3.Filter_TypedConfig{TypedConfig: a}
					markByName(pop, out, "typed_config", nf.Typed.Span)
				}
			}
		} else if nf.Raw != nil {
			if a := e.emitRawAny(nf.Raw, tcPath); a != nil {
				out.ConfigType = &listenerv3.Filter_TypedConfig{TypedConfig: a}
				markByName(pop, out, "typed_config", nf.Raw.Span)
			}
		}
	}

	if name != "" {
		out.Name = name
		markByName(pop, out, "name", nf.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), nf.Passthrough, pop, path, nf.Span)
	return out
}

func (e *emitter) emitHCM(h *ir.HttpConnectionManagerSpec, path string) *hcmv3.HttpConnectionManager {
	out := &hcmv3.HttpConnectionManager{}
	pop := newPopulatedTree()
	e.curProv.Record(path, h.Span)

	if h.StatPrefix != "" {
		out.StatPrefix = h.StatPrefix
		markByName(pop, out, "stat_prefix", h.Span)
		e.curProv.Record(joinProtoPath(path, "stat_prefix"), h.Span)
	}
	if h.CodecType != "" {
		if ev, ok := e.lookupEnumByName(out.CodecType.Descriptor(), h.CodecType, joinProtoPath(path, "codec_type"), h.Span); ok {
			out.CodecType = hcmv3.HttpConnectionManager_CodecType(ev)
			markByName(pop, out, "codec_type", h.Span)
		}
	}
	if h.RouteConfig != nil {
		p := joinProtoPath(path, "route_config")
		out.RouteSpecifier = &hcmv3.HttpConnectionManager_RouteConfig{
			RouteConfig: e.emitRouteConfig(h.RouteConfig.Name, h.RouteConfig, ir.Passthrough{}, p),
		}
		markByName(pop, out, "route_config", h.RouteConfig.Span)
	} else if h.RDS != nil {
		p := joinProtoPath(path, "rds")
		out.RouteSpecifier = &hcmv3.HttpConnectionManager_Rds{
			Rds: e.emitRds(h.RDS, p),
		}
		markByName(pop, out, "rds", h.RDS.Span)
	}
	if len(h.AccessLogs) > 0 {
		for i, al := range h.AccessLogs {
			p := joinProtoIndex(joinProtoPath(path, "access_log"), i)
			out.AccessLog = append(out.AccessLog, e.emitAccessLog(al, p))
		}
		markByName(pop, out, "access_log", h.Span)
	}
	if len(h.HttpFilters) > 0 {
		for i, hf := range h.HttpFilters {
			p := joinProtoIndex(joinProtoPath(path, "http_filters"), i)
			out.HttpFilters = append(out.HttpFilters, e.emitHttpFilter(hf, p))
		}
		markByName(pop, out, "http_filters", h.Span)
	}
	if h.UseRemoteAddress != nil {
		out.UseRemoteAddress = wrapperspb.Bool(*h.UseRemoteAddress)
		markByName(pop, out, "use_remote_address", h.Span)
		e.curProv.Record(joinProtoPath(path, "use_remote_address"), h.Span)
	}
	if h.XffNumTrustedHops != 0 {
		out.XffNumTrustedHops = h.XffNumTrustedHops
		markByName(pop, out, "xff_num_trusted_hops", h.Span)
	}
	if h.StreamIdleTimeout != nil {
		out.StreamIdleTimeout = durationToPB(h.StreamIdleTimeout)
		markByName(pop, out, "stream_idle_timeout", h.StreamIdleTimeout.Span)
		e.curProv.Record(joinProtoPath(path, "stream_idle_timeout"), h.StreamIdleTimeout.Span)
	}
	if h.RequestTimeout != nil {
		out.RequestTimeout = durationToPB(h.RequestTimeout)
		markByName(pop, out, "request_timeout", h.RequestTimeout.Span)
		e.curProv.Record(joinProtoPath(path, "request_timeout"), h.RequestTimeout.Span)
	}
	if h.RequestHeadersTimeout != nil {
		out.RequestHeadersTimeout = durationToPB(h.RequestHeadersTimeout)
		markByName(pop, out, "request_headers_timeout", h.RequestHeadersTimeout.Span)
		e.curProv.Record(joinProtoPath(path, "request_headers_timeout"), h.RequestHeadersTimeout.Span)
	}
	if h.DrainTimeout != nil {
		out.DrainTimeout = durationToPB(h.DrainTimeout)
		markByName(pop, out, "drain_timeout", h.DrainTimeout.Span)
		e.curProv.Record(joinProtoPath(path, "drain_timeout"), h.DrainTimeout.Span)
	}
	if h.DelayedCloseTimeout != nil {
		out.DelayedCloseTimeout = durationToPB(h.DelayedCloseTimeout)
		markByName(pop, out, "delayed_close_timeout", h.DelayedCloseTimeout.Span)
		e.curProv.Record(joinProtoPath(path, "delayed_close_timeout"), h.DelayedCloseTimeout.Span)
	}
	if h.ServerName != "" {
		out.ServerName = h.ServerName
		markByName(pop, out, "server_name", h.Span)
	}
	if h.GenerateRequestID != nil {
		out.GenerateRequestId = wrapperspb.Bool(*h.GenerateRequestID)
		markByName(pop, out, "generate_request_id", h.Span)
	}
	if len(h.UpgradeConfigs) > 0 {
		for i, uc := range h.UpgradeConfigs {
			p := joinProtoIndex(joinProtoPath(path, "upgrade_configs"), i)
			out.UpgradeConfigs = append(out.UpgradeConfigs, e.emitUpgradeConfig(uc, p))
		}
		markByName(pop, out, "upgrade_configs", h.Span)
	}
	if h.CommonHttpProtocolOptions != nil {
		p := joinProtoPath(path, "common_http_protocol_options")
		opts := &corev3.HttpProtocolOptions{}
		if e.emitTypedInto(h.CommonHttpProtocolOptions, opts, p) {
			out.CommonHttpProtocolOptions = opts
			markByName(pop, out, "common_http_protocol_options", h.CommonHttpProtocolOptions.Span)
		}
	}
	if h.Http2 != nil {
		out.Http2ProtocolOptions = e.emitHttp2Options(h.Http2, joinProtoPath(path, "http2_protocol_options"))
		markByName(pop, out, "http2_protocol_options", h.Http2.Span)
	}
	if h.Tracing != nil {
		p := joinProtoPath(path, "tracing")
		trMsg, trPop := e.emitTracing(h.Tracing, p)
		out.Tracing = trMsg
		markChildByName(pop, out, "tracing", trPop, h.Tracing.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), h.Passthrough, pop, path, h.Span)
	return out
}

func (e *emitter) emitTracing(tr *ir.TracingSpec, path string) (*hcmv3.HttpConnectionManager_Tracing, *populatedTree) {
	out := &hcmv3.HttpConnectionManager_Tracing{}
	pop := newPopulatedTree()
	e.curProv.Record(path, tr.Span)

	if tr.RandomSampling != nil {
		out.RandomSampling = &typev3.Percent{Value: *tr.RandomSampling}
		markByName(pop, out, "random_sampling", tr.Span)
		e.curProv.Record(joinProtoPath(path, "random_sampling"), tr.Span)
	}
	if tr.Provider != nil {
		p := joinProtoPath(path, "provider")
		prov := &tracev3.Tracing_Http{Name: tr.Provider.Name}
		provPop := newPopulatedTree()
		e.curProv.Record(p, tr.Provider.Span)
		if tr.Provider.Name != "" {
			markByName(provPop, prov, "name", tr.Provider.Span)
			e.curProv.Record(joinProtoPath(p, "name"), tr.Provider.Span)
		}
		tcPath := joinProtoPath(p, "typed_config")
		if a, sp := e.emitGenericExtensionAny(tr.Provider, tcPath); a != nil {
			prov.ConfigType = &tracev3.Tracing_Http_TypedConfig{TypedConfig: a}
			markByName(provPop, prov, "typed_config", sp)
			e.curProv.Record(tcPath, sp)
		}
		e.applyPassthrough(prov.ProtoReflect(), tr.Provider.Passthrough, provPop, p, tr.Provider.Span)
		out.Provider = prov
		markChildByName(pop, out, "provider", provPop, tr.Provider.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), tr.Passthrough, pop, path, tr.Span)
	return out, pop
}

func (e *emitter) emitRds(r *ir.RdsSpec, path string) *hcmv3.Rds {
	out := &hcmv3.Rds{}
	pop := newPopulatedTree()
	e.curProv.Record(path, r.Span)

	if r.RouteConfigName != "" {
		out.RouteConfigName = r.RouteConfigName
		markByName(pop, out, "route_config_name", r.Span)
	}
	if r.ConfigSource != nil {
		cs := &corev3.ConfigSource{}
		if e.emitTypedInto(r.ConfigSource, cs, joinProtoPath(path, "config_source")) {
			out.ConfigSource = cs
			markByName(pop, out, "config_source", r.ConfigSource.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), r.Passthrough, pop, path, r.Span)
	return out
}

func (e *emitter) emitUpgradeConfig(uc *ir.UpgradeConfigSpec, path string) *hcmv3.HttpConnectionManager_UpgradeConfig {
	out := &hcmv3.HttpConnectionManager_UpgradeConfig{}
	pop := newPopulatedTree()
	e.curProv.Record(path, uc.Span)

	if uc.UpgradeType != "" {
		out.UpgradeType = uc.UpgradeType
		markByName(pop, out, "upgrade_type", uc.Span)
	}
	if uc.Enabled != nil {
		out.Enabled = wrapperspb.Bool(*uc.Enabled)
		markByName(pop, out, "enabled", uc.Span)
	}
	if len(uc.Filters) > 0 {
		for i, hf := range uc.Filters {
			out.Filters = append(out.Filters, e.emitHttpFilter(hf, joinProtoIndex(joinProtoPath(path, "filters"), i)))
		}
		markByName(pop, out, "filters", uc.Span)
	}
	e.applyPassthrough(out.ProtoReflect(), uc.Passthrough, pop, path, uc.Span)
	return out
}

func (e *emitter) emitAccessLog(al *ir.AccessLogSpec, path string) *accesslogv3.AccessLog {
	out := &accesslogv3.AccessLog{}
	pop := newPopulatedTree()
	e.curProv.Record(path, al.Span)

	tcPath := joinProtoPath(path, "typed_config")
	name := al.Name

	switch al.ShortName {
	case "file":
		typeURL := "type.googleapis.com/envoy.extensions.access_loggers.file.v3.FileAccessLog"
		if name == "" {
			name = "envoy.access_loggers.file"
		}
		fal := &fileaccesslogv3.FileAccessLog{Path: al.Path}
		if al.LogFormat != nil {
			sfs := &corev3.SubstitutionFormatString{}
			if e.emitTypedInto(al.LogFormat, sfs, joinProtoPath(tcPath, "log_format")) {
				fal.AccessLogFormat = &fileaccesslogv3.FileAccessLog_LogFormat{LogFormat: sfs}
			}
		}
		if a := e.packAnyOrError(fal, typeURL, tcPath, al.Span); a != nil {
			out.ConfigType = &accesslogv3.AccessLog_TypedConfig{TypedConfig: a}
			markByName(pop, out, "typed_config", al.Span)
		}

	case "stdout":
		typeURL := "type.googleapis.com/envoy.extensions.access_loggers.stream.v3.StdoutAccessLog"
		if name == "" {
			name = "envoy.access_loggers.stdout"
		}
		sal := &streamaccesslogv3.StdoutAccessLog{}
		if al.LogFormat != nil {
			sfs := &corev3.SubstitutionFormatString{}
			if e.emitTypedInto(al.LogFormat, sfs, joinProtoPath(tcPath, "log_format")) {
				sal.AccessLogFormat = &streamaccesslogv3.StdoutAccessLog_LogFormat{LogFormat: sfs}
			}
		}
		if a := e.packAnyOrError(sal, typeURL, tcPath, al.Span); a != nil {
			out.ConfigType = &accesslogv3.AccessLog_TypedConfig{TypedConfig: a}
			markByName(pop, out, "typed_config", al.Span)
		}

	case "stderr":
		typeURL := "type.googleapis.com/envoy.extensions.access_loggers.stream.v3.StderrAccessLog"
		if name == "" {
			name = "envoy.access_loggers.stderr"
		}
		sal := &streamaccesslogv3.StderrAccessLog{}
		if al.LogFormat != nil {
			sfs := &corev3.SubstitutionFormatString{}
			if e.emitTypedInto(al.LogFormat, sfs, joinProtoPath(tcPath, "log_format")) {
				sal.AccessLogFormat = &streamaccesslogv3.StderrAccessLog_LogFormat{LogFormat: sfs}
			}
		}
		if a := e.packAnyOrError(sal, typeURL, tcPath, al.Span); a != nil {
			out.ConfigType = &accesslogv3.AccessLog_TypedConfig{TypedConfig: a}
			markByName(pop, out, "typed_config", al.Span)
		}

	default:
		if al.Typed != nil {
			normURL := normalizeTypeURLPreservingDomain(al.Typed.TypeURL)
			if name == "" {
				if canon, ok := e.reg.CanonicalFilterName(normURL); ok {
					name = canon
				}
			}
			if inner := e.emitTypedMessage(al.Typed, tcPath); inner != nil {
				if a := e.packAnyOrError(inner, normURL, tcPath, al.Typed.Span); a != nil {
					out.ConfigType = &accesslogv3.AccessLog_TypedConfig{TypedConfig: a}
					markByName(pop, out, "typed_config", al.Typed.Span)
				}
			}
		} else if al.Raw != nil {
			if a := e.emitRawAny(al.Raw, tcPath); a != nil {
				out.ConfigType = &accesslogv3.AccessLog_TypedConfig{TypedConfig: a}
				markByName(pop, out, "typed_config", al.Raw.Span)
			}
		}
	}

	if name != "" {
		out.Name = name
		markByName(pop, out, "name", al.Span)
	}
	if al.Filter != nil {
		flt := &accesslogv3.AccessLogFilter{}
		if e.emitTypedInto(al.Filter, flt, joinProtoPath(path, "filter")) {
			out.Filter = flt
			markByName(pop, out, "filter", al.Filter.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), al.Passthrough, pop, path, al.Span)
	return out
}

func (e *emitter) emitHttpFilter(hf *ir.HttpFilterSpec, path string) *hcmv3.HttpFilter {
	out := &hcmv3.HttpFilter{}
	pop := newPopulatedTree()
	e.curProv.Record(path, hf.Span)

	typeURL := ""
	if hf.ShortName != "" {
		typeURL, _ = e.reg.TypeURLForShortName(hf.ShortName)
	} else if hf.Typed != nil {
		typeURL = normalizeTypeURLPreservingDomain(hf.Typed.TypeURL)
	}

	name := hf.FilterName
	if name == "" && typeURL != "" {
		if canon, ok := e.reg.CanonicalFilterName(typeURL); ok {
			name = canon
		}
	}
	if name != "" {
		out.Name = name
		markByName(pop, out, "name", hf.Span)
	}
	if hf.IsOptional {
		out.IsOptional = true
		markByName(pop, out, "is_optional", hf.Span)
	}
	if hf.Disabled {
		out.Disabled = true
		markByName(pop, out, "disabled", hf.Span)
	}

	tcPath := joinProtoPath(path, "typed_config")
	switch {
	case hf.Typed != nil:
		normURL := normalizeTypeURLPreservingDomain(hf.Typed.TypeURL)
		if inner := e.emitTypedMessage(hf.Typed, tcPath); inner != nil {
			if a := e.packAnyOrError(inner, normURL, tcPath, hf.Typed.Span); a != nil {
				out.ConfigType = &hcmv3.HttpFilter_TypedConfig{TypedConfig: a}
				markByName(pop, out, "typed_config", hf.Typed.Span)
			}
		}
	case hf.Raw != nil:
		if a := e.emitRawAny(hf.Raw, tcPath); a != nil {
			out.ConfigType = &hcmv3.HttpFilter_TypedConfig{TypedConfig: a}
			markByName(pop, out, "typed_config", hf.Raw.Span)
		}
	case hf.HasEmptyConfig && typeURL != "":
		if mt, ok := e.reg.FindMessageByURL(typeURL); ok {
			if a := e.packAnyOrError(mt.New().Interface(), typeURL, tcPath, hf.Span); a != nil {
				out.ConfigType = &hcmv3.HttpFilter_TypedConfig{TypedConfig: a}
				markByName(pop, out, "typed_config", hf.Span)
			}
		}
	}

	e.applyPassthrough(out.ProtoReflect(), hf.Passthrough, pop, path, hf.Span)
	return out
}

func (e *emitter) emitTcpProxy(tp *ir.TcpProxySpec, path string) *tcpproxyv3.TcpProxy {
	out := &tcpproxyv3.TcpProxy{}
	pop := newPopulatedTree()
	e.curProv.Record(path, tp.Span)

	if tp.StatPrefix != "" {
		out.StatPrefix = tp.StatPrefix
		markByName(pop, out, "stat_prefix", tp.Span)
	}
	if tp.Cluster != "" {
		out.ClusterSpecifier = &tcpproxyv3.TcpProxy_Cluster{Cluster: tp.Cluster}
		markByName(pop, out, "cluster", tp.Span)
	} else if len(tp.WeightedClusters) > 0 {
		wc := &tcpproxyv3.TcpProxy_WeightedCluster{}
		for _, c := range tp.WeightedClusters {
			entry := &tcpproxyv3.TcpProxy_WeightedCluster_ClusterWeight{Name: c.Name}
			if c.Weight != nil {
				entry.Weight = *c.Weight
			}
			wc.Clusters = append(wc.Clusters, entry)
		}
		out.ClusterSpecifier = &tcpproxyv3.TcpProxy_WeightedClusters{WeightedClusters: wc}
		markByName(pop, out, "weighted_clusters", tp.Span)
	}
	if tp.IdleTimeout != nil {
		out.IdleTimeout = durationToPB(tp.IdleTimeout)
		markByName(pop, out, "idle_timeout", tp.IdleTimeout.Span)
	}
	if len(tp.AccessLogs) > 0 {
		for i, al := range tp.AccessLogs {
			out.AccessLog = append(out.AccessLog, e.emitAccessLog(al, joinProtoIndex(joinProtoPath(path, "access_log"), i)))
		}
		markByName(pop, out, "access_log", tp.Span)
	}
	if tp.MaxConnectAttempts != nil {
		out.MaxConnectAttempts = wrapperspb.UInt32(*tp.MaxConnectAttempts)
		markByName(pop, out, "max_connect_attempts", tp.Span)
	}
	if tp.TunnelingConfig != nil {
		p := joinProtoPath(path, "tunneling_config")
		tcMsg, tcPop := e.emitTcpTunnelingConfig(tp.TunnelingConfig, p)
		out.TunnelingConfig = tcMsg
		markChildByName(pop, out, "tunneling_config", tcPop, tp.TunnelingConfig.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), tp.Passthrough, pop, path, tp.Span)
	return out
}

func (e *emitter) emitTcpTunnelingConfig(tc *ir.TcpTunnelingConfigSpec, path string) (*tcpproxyv3.TcpProxy_TunnelingConfig, *populatedTree) {
	out := &tcpproxyv3.TcpProxy_TunnelingConfig{}
	pop := newPopulatedTree()
	e.curProv.Record(path, tc.Span)

	if tc.Hostname != "" {
		out.Hostname = tc.Hostname
		markByName(pop, out, "hostname", tc.Span)
		e.curProv.Record(joinProtoPath(path, "hostname"), tc.Span)
	}
	if tc.UsePost {
		out.UsePost = true
		markByName(pop, out, "use_post", tc.Span)
	}
	if tc.HeadersToAdd != nil {
		add, _ := e.emitHeaderMutations(tc.HeadersToAdd, joinProtoPath(path, "headers_to_add"), "")
		if len(add) > 0 {
			out.HeadersToAdd = add
			markByName(pop, out, "headers_to_add", tc.HeadersToAdd.Span)
		}
	}
	if tc.PropagateResponseHeaders {
		out.PropagateResponseHeaders = true
		markByName(pop, out, "propagate_response_headers", tc.Span)
	}
	if tc.PostPath != "" {
		out.PostPath = tc.PostPath
		markByName(pop, out, "post_path", tc.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), tc.Passthrough, pop, path, tc.Span)
	return out, pop
}

// --- RouteConfiguration (RDS) ---

func (e *emitter) emitRouteConfig(name string, rc *ir.RouteConfigSpec, resPT ir.Passthrough, path string) *routev3.RouteConfiguration {
	out := &routev3.RouteConfiguration{}
	pop := newPopulatedTree()
	e.curProv.Record(path, rc.Span)

	effName := name
	if effName == "" {
		effName = rc.Name
	}
	if effName != "" {
		out.Name = effName
		markByName(pop, out, "name", rc.Span)
	}
	if len(rc.VirtualHosts) > 0 {
		for i, vh := range rc.VirtualHosts {
			p := joinProtoIndex(joinProtoPath(path, "virtual_hosts"), i)
			out.VirtualHosts = append(out.VirtualHosts, e.emitVirtualHost(vh, p))
		}
		markByName(pop, out, "virtual_hosts", rc.Span)
	}
	if len(rc.InternalOnlyHeaders) > 0 {
		out.InternalOnlyHeaders = append([]string(nil), rc.InternalOnlyHeaders...)
		markByName(pop, out, "internal_only_headers", rc.Span)
	}
	if rc.RequestHeaders != nil {
		add, rem := e.emitHeaderMutations(rc.RequestHeaders, joinProtoPath(path, "request_headers_to_add"), joinProtoPath(path, "request_headers_to_remove"))
		if len(add) > 0 {
			out.RequestHeadersToAdd = add
			markByName(pop, out, "request_headers_to_add", rc.RequestHeaders.Span)
		}
		if len(rem) > 0 {
			out.RequestHeadersToRemove = rem
			markByName(pop, out, "request_headers_to_remove", rc.RequestHeaders.Span)
		}
	}
	if rc.ResponseHeaders != nil {
		add, rem := e.emitHeaderMutations(rc.ResponseHeaders, joinProtoPath(path, "response_headers_to_add"), joinProtoPath(path, "response_headers_to_remove"))
		if len(add) > 0 {
			out.ResponseHeadersToAdd = add
			markByName(pop, out, "response_headers_to_add", rc.ResponseHeaders.Span)
		}
		if len(rem) > 0 {
			out.ResponseHeadersToRemove = rem
			markByName(pop, out, "response_headers_to_remove", rc.ResponseHeaders.Span)
		}
	}
	if rc.ValidateClusters != nil {
		out.ValidateClusters = wrapperspb.Bool(*rc.ValidateClusters)
		markByName(pop, out, "validate_clusters", rc.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), mergePassthroughs(rc.Passthrough, resPT), pop, path, rc.Span)
	return out
}

func (e *emitter) emitVirtualHost(vh *ir.VirtualHostSpec, path string) *routev3.VirtualHost {
	out := &routev3.VirtualHost{}
	pop := newPopulatedTree()
	e.curProv.Record(path, vh.Span)

	if vh.Name != "" {
		out.Name = vh.Name
		markByName(pop, out, "name", vh.Span)
	}
	if len(vh.Domains) > 0 {
		out.Domains = append([]string(nil), vh.Domains...)
		markByName(pop, out, "domains", vh.Span)
		e.curProv.Record(joinProtoPath(path, "domains"), vh.Span)
	}
	if len(vh.Routes) > 0 {
		for i, r := range vh.Routes {
			p := joinProtoIndex(joinProtoPath(path, "routes"), i)
			out.Routes = append(out.Routes, e.emitRoute(r, p))
		}
		markByName(pop, out, "routes", vh.Span)
	}
	if vh.RequestHeaders != nil {
		add, rem := e.emitHeaderMutations(vh.RequestHeaders, joinProtoPath(path, "request_headers_to_add"), joinProtoPath(path, "request_headers_to_remove"))
		if len(add) > 0 {
			out.RequestHeadersToAdd = add
			markByName(pop, out, "request_headers_to_add", vh.RequestHeaders.Span)
		}
		if len(rem) > 0 {
			out.RequestHeadersToRemove = rem
			markByName(pop, out, "request_headers_to_remove", vh.RequestHeaders.Span)
		}
	}
	if vh.ResponseHeaders != nil {
		add, rem := e.emitHeaderMutations(vh.ResponseHeaders, joinProtoPath(path, "response_headers_to_add"), joinProtoPath(path, "response_headers_to_remove"))
		if len(add) > 0 {
			out.ResponseHeadersToAdd = add
			markByName(pop, out, "response_headers_to_add", vh.ResponseHeaders.Span)
		}
		if len(rem) > 0 {
			out.ResponseHeadersToRemove = rem
			markByName(pop, out, "response_headers_to_remove", vh.ResponseHeaders.Span)
		}
	}
	if vh.RetryPolicy != nil {
		out.RetryPolicy = e.emitRetryPolicy(vh.RetryPolicy, joinProtoPath(path, "retry_policy"))
		markByName(pop, out, "retry_policy", vh.RetryPolicy.Span)
	}
	if len(vh.TypedPerFilterConfig) > 0 {
		out.TypedPerFilterConfig = e.emitNamedExtensionsMap(vh.TypedPerFilterConfig, joinProtoPath(path, "typed_per_filter_config"), pop, out, "typed_per_filter_config")
	}

	e.applyPassthrough(out.ProtoReflect(), vh.Passthrough, pop, path, vh.Span)
	return out
}

func (e *emitter) emitRoute(r *ir.RouteSpec, path string) *routev3.Route {
	out := &routev3.Route{}
	pop := newPopulatedTree()
	e.curProv.Record(path, r.Span)

	if r.Name != "" {
		out.Name = r.Name
		markByName(pop, out, "name", r.Span)
	}
	if r.Match != nil {
		p := joinProtoPath(path, "match")
		mMsg, mPop := e.emitRouteMatch(r.Match, p)
		out.Match = mMsg
		markChildByName(pop, out, "match", mPop, r.Match.Span)
	}
	switch {
	case r.Forward != nil:
		p := joinProtoPath(path, "route")
		out.Action = &routev3.Route_Route{Route: e.emitForwardAction(r.Forward, p)}
		markByName(pop, out, "route", r.Forward.Span)
	case r.Redirect != nil:
		p := joinProtoPath(path, "redirect")
		out.Action = &routev3.Route_Redirect{Redirect: e.emitRedirectAction(r.Redirect, p)}
		markByName(pop, out, "redirect", r.Redirect.Span)
	case r.DirectResponse != nil:
		p := joinProtoPath(path, "direct_response")
		out.Action = &routev3.Route_DirectResponse{DirectResponse: e.emitDirectResponse(r.DirectResponse, p)}
		markByName(pop, out, "direct_response", r.DirectResponse.Span)
	}
	if r.RequestHeaders != nil {
		add, rem := e.emitHeaderMutations(r.RequestHeaders, joinProtoPath(path, "request_headers_to_add"), joinProtoPath(path, "request_headers_to_remove"))
		if len(add) > 0 {
			out.RequestHeadersToAdd = add
			markByName(pop, out, "request_headers_to_add", r.RequestHeaders.Span)
		}
		if len(rem) > 0 {
			out.RequestHeadersToRemove = rem
			markByName(pop, out, "request_headers_to_remove", r.RequestHeaders.Span)
		}
	}
	if r.ResponseHeaders != nil {
		add, rem := e.emitHeaderMutations(r.ResponseHeaders, joinProtoPath(path, "response_headers_to_add"), joinProtoPath(path, "response_headers_to_remove"))
		if len(add) > 0 {
			out.ResponseHeadersToAdd = add
			markByName(pop, out, "response_headers_to_add", r.ResponseHeaders.Span)
		}
		if len(rem) > 0 {
			out.ResponseHeadersToRemove = rem
			markByName(pop, out, "response_headers_to_remove", r.ResponseHeaders.Span)
		}
	}
	if len(r.TypedPerFilterConfig) > 0 {
		out.TypedPerFilterConfig = e.emitNamedExtensionsMap(r.TypedPerFilterConfig, joinProtoPath(path, "typed_per_filter_config"), pop, out, "typed_per_filter_config")
	}
	if r.Metadata != nil {
		out.Metadata = e.emitMetadataObject(r.Metadata, joinProtoPath(path, "metadata"))
		markByName(pop, out, "metadata", r.Metadata.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), r.Passthrough, pop, path, r.Span)
	return out
}

func (e *emitter) emitRouteMatch(m *ir.RouteMatchSpec, path string) (*routev3.RouteMatch, *populatedTree) {
	out := &routev3.RouteMatch{}
	pop := newPopulatedTree()
	e.curProv.Record(path, m.Span)

	switch m.PathKind {
	case ir.PathMatchPrefix:
		out.PathSpecifier = &routev3.RouteMatch_Prefix{Prefix: m.PathValue}
		markByName(pop, out, "prefix", m.Span)
	case ir.PathMatchExact:
		out.PathSpecifier = &routev3.RouteMatch_Path{Path: m.PathValue}
		markByName(pop, out, "path", m.Span)
	case ir.PathMatchSafeRegex:
		out.PathSpecifier = &routev3.RouteMatch_SafeRegex{
			SafeRegex: &matcherv3.RegexMatcher{Regex: m.PathValue},
		}
		markByName(pop, out, "safe_regex", m.Span)
	case ir.PathMatchPathSeparatedPrefix:
		out.PathSpecifier = &routev3.RouteMatch_PathSeparatedPrefix{PathSeparatedPrefix: m.PathValue}
		markByName(pop, out, "path_separated_prefix", m.Span)
	case ir.PathMatchConnectMatcher:
		cm := &routev3.RouteMatch_ConnectMatcher{}
		cmPath := joinProtoPath(path, "connect_matcher")
		cmSpan := m.Span
		if m.ConnectMatcher != nil {
			cmSpan = m.ConnectMatcher.Span
			e.curProv.Record(cmPath, cmSpan)
			e.applyPassthrough(cm.ProtoReflect(), m.ConnectMatcher.Passthrough, newPopulatedTree(), cmPath, cmSpan)
		} else {
			e.curProv.Record(cmPath, cmSpan)
		}
		out.PathSpecifier = &routev3.RouteMatch_ConnectMatcher_{ConnectMatcher: cm}
		markByName(pop, out, "connect_matcher", cmSpan)
	}
	if m.CaseSensitive != nil {
		out.CaseSensitive = wrapperspb.Bool(*m.CaseSensitive)
		markByName(pop, out, "case_sensitive", m.Span)
	}
	if len(m.Headers) > 0 {
		for i, tm := range m.Headers {
			hm := &routev3.HeaderMatcher{}
			if e.emitTypedInto(tm, hm, joinProtoIndex(joinProtoPath(path, "headers"), i)) {
				out.Headers = append(out.Headers, hm)
			}
		}
		markByName(pop, out, "headers", m.Span)
	}
	if len(m.QueryParams) > 0 {
		for i, tm := range m.QueryParams {
			qm := &routev3.QueryParameterMatcher{}
			if e.emitTypedInto(tm, qm, joinProtoIndex(joinProtoPath(path, "query_parameters"), i)) {
				out.QueryParameters = append(out.QueryParameters, qm)
			}
		}
		markByName(pop, out, "query_parameters", m.Span)
	}
	if m.Grpc != nil {
		gm := &routev3.RouteMatch_GrpcRouteMatchOptions{}
		e.applyPassthrough(gm.ProtoReflect(), m.Grpc.Passthrough, newPopulatedTree(), joinProtoPath(path, "grpc"), m.Grpc.Span)
		out.Grpc = gm
		markByName(pop, out, "grpc", m.Grpc.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), m.Passthrough, pop, path, m.Span)
	return out, pop
}

func (e *emitter) emitForwardAction(f *ir.ForwardActionSpec, path string) *routev3.RouteAction {
	out := &routev3.RouteAction{}
	pop := newPopulatedTree()
	e.curProv.Record(path, f.Span)

	if f.Cluster != "" {
		out.ClusterSpecifier = &routev3.RouteAction_Cluster{Cluster: f.Cluster}
		markByName(pop, out, "cluster", f.Span)
		e.curProv.Record(joinProtoPath(path, "cluster"), f.Span)
	} else if f.ClusterHeader != "" {
		out.ClusterSpecifier = &routev3.RouteAction_ClusterHeader{ClusterHeader: f.ClusterHeader}
		markByName(pop, out, "cluster_header", f.Span)
	} else if len(f.WeightedClusters) > 0 {
		wc := &routev3.WeightedCluster{}
		wcPath := joinProtoPath(path, "weighted_clusters")
		for i, c := range f.WeightedClusters {
			cp := joinProtoIndex(joinProtoPath(wcPath, "clusters"), i)
			cw := &routev3.WeightedCluster_ClusterWeight{Name: c.Name}
			cwPop := newPopulatedTree()
			markByName(cwPop, cw, "name", c.Span)
			if c.Weight != nil {
				cw.Weight = wrapperspb.UInt32(*c.Weight)
				markByName(cwPop, cw, "weight", c.Span)
			}
			if c.RequestHeaders != nil {
				add, rem := e.emitHeaderMutations(c.RequestHeaders, joinProtoPath(cp, "request_headers_to_add"), joinProtoPath(cp, "request_headers_to_remove"))
				cw.RequestHeadersToAdd = add
				cw.RequestHeadersToRemove = rem
			}
			if c.ResponseHeaders != nil {
				add, rem := e.emitHeaderMutations(c.ResponseHeaders, joinProtoPath(cp, "response_headers_to_add"), joinProtoPath(cp, "response_headers_to_remove"))
				cw.ResponseHeadersToAdd = add
				cw.ResponseHeadersToRemove = rem
			}
			if len(c.TypedPerFilterConfig) > 0 {
				cw.TypedPerFilterConfig = e.emitNamedExtensionsMap(c.TypedPerFilterConfig, joinProtoPath(cp, "typed_per_filter_config"), cwPop, cw, "typed_per_filter_config")
			}
			e.applyPassthrough(cw.ProtoReflect(), c.Passthrough, cwPop, cp, c.Span)
			wc.Clusters = append(wc.Clusters, cw)
		}
		out.ClusterSpecifier = &routev3.RouteAction_WeightedClusters{WeightedClusters: wc}
		markByName(pop, out, "weighted_clusters", f.Span)
	}

	if f.PrefixRewrite != "" {
		out.PrefixRewrite = f.PrefixRewrite
		markByName(pop, out, "prefix_rewrite", f.Span)
	}
	if f.HostRewriteLiteral != "" {
		out.HostRewriteSpecifier = &routev3.RouteAction_HostRewriteLiteral{HostRewriteLiteral: f.HostRewriteLiteral}
		markByName(pop, out, "host_rewrite_literal", f.Span)
	}
	if f.Timeout != nil {
		out.Timeout = durationToPB(f.Timeout)
		markByName(pop, out, "timeout", f.Timeout.Span)
		e.curProv.Record(joinProtoPath(path, "timeout"), f.Timeout.Span)
	}
	if f.IdleTimeout != nil {
		out.IdleTimeout = durationToPB(f.IdleTimeout)
		markByName(pop, out, "idle_timeout", f.IdleTimeout.Span)
		e.curProv.Record(joinProtoPath(path, "idle_timeout"), f.IdleTimeout.Span)
	}
	if f.RetryPolicy != nil {
		out.RetryPolicy = e.emitRetryPolicy(f.RetryPolicy, joinProtoPath(path, "retry_policy"))
		markByName(pop, out, "retry_policy", f.RetryPolicy.Span)
	}
	if f.Priority != "" {
		if ev, ok := e.lookupEnumByName(out.Priority.Descriptor(), f.Priority, joinProtoPath(path, "priority"), f.Span); ok {
			out.Priority = corev3.RoutingPriority(ev)
			markByName(pop, out, "priority", f.Span)
		}
	}
	if len(f.UpgradeConfigs) > 0 {
		for i, uc := range f.UpgradeConfigs {
			p := joinProtoIndex(joinProtoPath(path, "upgrade_configs"), i)
			out.UpgradeConfigs = append(out.UpgradeConfigs, e.emitRouteUpgradeConfig(uc, p))
		}
		markByName(pop, out, "upgrade_configs", f.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), f.Passthrough, pop, path, f.Span)
	return out
}

func (e *emitter) emitRouteUpgradeConfig(uc *ir.RouteUpgradeConfigSpec, path string) *routev3.RouteAction_UpgradeConfig {
	out := &routev3.RouteAction_UpgradeConfig{}
	pop := newPopulatedTree()
	e.curProv.Record(path, uc.Span)

	if uc.UpgradeType != "" {
		out.UpgradeType = uc.UpgradeType
		markByName(pop, out, "upgrade_type", uc.Span)
	}
	if uc.Enabled != nil {
		out.Enabled = wrapperspb.Bool(*uc.Enabled)
		markByName(pop, out, "enabled", uc.Span)
	}
	if uc.ConnectConfig != nil {
		cc := &routev3.RouteAction_UpgradeConfig_ConnectConfig{}
		ccPath := joinProtoPath(path, "connect_config")
		e.curProv.Record(ccPath, uc.ConnectConfig.Span)
		e.applyPassthrough(cc.ProtoReflect(), uc.ConnectConfig.Passthrough, newPopulatedTree(), ccPath, uc.ConnectConfig.Span)
		out.ConnectConfig = cc
		markByName(pop, out, "connect_config", uc.ConnectConfig.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), uc.Passthrough, pop, path, uc.Span)
	return out
}

func (e *emitter) emitRedirectAction(rd *ir.RedirectActionSpec, path string) *routev3.RedirectAction {
	out := &routev3.RedirectAction{}
	pop := newPopulatedTree()
	e.curProv.Record(path, rd.Span)

	if rd.HostRedirect != "" {
		out.HostRedirect = rd.HostRedirect
		markByName(pop, out, "host_redirect", rd.Span)
	}
	if rd.PathRedirect != "" {
		out.PathRewriteSpecifier = &routev3.RedirectAction_PathRedirect{PathRedirect: rd.PathRedirect}
		markByName(pop, out, "path_redirect", rd.Span)
	} else if rd.PrefixRewrite != "" {
		out.PathRewriteSpecifier = &routev3.RedirectAction_PrefixRewrite{PrefixRewrite: rd.PrefixRewrite}
		markByName(pop, out, "prefix_rewrite", rd.Span)
	}
	if rd.HttpsRedirect != nil {
		out.SchemeRewriteSpecifier = &routev3.RedirectAction_HttpsRedirect{HttpsRedirect: *rd.HttpsRedirect}
		markByName(pop, out, "https_redirect", rd.Span)
	} else if rd.SchemeRedirect != "" {
		out.SchemeRewriteSpecifier = &routev3.RedirectAction_SchemeRedirect{SchemeRedirect: rd.SchemeRedirect}
		markByName(pop, out, "scheme_redirect", rd.Span)
	}
	if rd.PortRedirect != 0 {
		out.PortRedirect = rd.PortRedirect
		markByName(pop, out, "port_redirect", rd.Span)
	}
	if rd.ResponseCode != "" {
		if ev, ok := e.lookupEnumByName(out.ResponseCode.Descriptor(), rd.ResponseCode, joinProtoPath(path, "response_code"), rd.Span); ok {
			out.ResponseCode = routev3.RedirectAction_RedirectResponseCode(ev)
			markByName(pop, out, "response_code", rd.Span)
		}
	}
	if rd.StripQuery {
		out.StripQuery = true
		markByName(pop, out, "strip_query", rd.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), rd.Passthrough, pop, path, rd.Span)
	return out
}

func (e *emitter) emitDirectResponse(dr *ir.DirectResponseSpec, path string) *routev3.DirectResponseAction {
	out := &routev3.DirectResponseAction{}
	pop := newPopulatedTree()
	e.curProv.Record(path, dr.Span)

	if dr.Status != 0 {
		out.Status = dr.Status
		markByName(pop, out, "status", dr.Span)
		e.curProv.Record(joinProtoPath(path, "status"), dr.Span)
	}
	if dr.Body != nil {
		out.Body = e.emitDataSource(dr.Body, joinProtoPath(path, "body"))
		markByName(pop, out, "body", dr.Body.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), dr.Passthrough, pop, path, dr.Span)
	return out
}

func (e *emitter) emitRetryPolicy(rp *ir.RetryPolicySpec, path string) *routev3.RetryPolicy {
	out := &routev3.RetryPolicy{}
	pop := newPopulatedTree()
	e.curProv.Record(path, rp.Span)

	if rp.RetryOnRaw != "" {
		out.RetryOn = rp.RetryOnRaw
		markByName(pop, out, "retry_on", rp.Span)
	}
	if rp.NumRetries != nil {
		out.NumRetries = wrapperspb.UInt32(*rp.NumRetries)
		markByName(pop, out, "num_retries", rp.Span)
	}
	if rp.PerTryTimeout != nil {
		out.PerTryTimeout = durationToPB(rp.PerTryTimeout)
		markByName(pop, out, "per_try_timeout", rp.PerTryTimeout.Span)
	}
	if len(rp.RetriableStatusCodes) > 0 {
		out.RetriableStatusCodes = append([]uint32(nil), rp.RetriableStatusCodes...)
		markByName(pop, out, "retriable_status_codes", rp.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), rp.Passthrough, pop, path, rp.Span)
	return out
}

// --- Cluster (CDS) ---

func (e *emitter) emitCluster(name string, c *ir.ClusterSpec, resPT ir.Passthrough, path string) *clusterv3.Cluster {
	out := &clusterv3.Cluster{}
	pop := newPopulatedTree()
	e.curProv.Record(path, c.Span)

	if name != "" {
		out.Name = name
		markByName(pop, out, "name", c.Span)
	}
	if c.DiscoveryType != "" {
		if ev, ok := e.lookupEnumByName(clusterv3.Cluster_DiscoveryType(0).Descriptor(), c.DiscoveryType, joinProtoPath(path, "type"), c.Span); ok {
			out.ClusterDiscoveryType = &clusterv3.Cluster_Type{Type: clusterv3.Cluster_DiscoveryType(ev)}
			markByName(pop, out, "type", c.Span)
		}
	} else if c.CustomClusterType != nil {
		ct := &clusterv3.Cluster_CustomClusterType{}
		if e.emitTypedInto(c.CustomClusterType, ct, joinProtoPath(path, "cluster_type")) {
			out.ClusterDiscoveryType = &clusterv3.Cluster_ClusterType{ClusterType: ct}
			markByName(pop, out, "cluster_type", c.CustomClusterType.Span)
		}
	}
	if c.ConnectTimeout != nil {
		out.ConnectTimeout = durationToPB(c.ConnectTimeout)
		markByName(pop, out, "connect_timeout", c.ConnectTimeout.Span)
		e.curProv.Record(joinProtoPath(path, "connect_timeout"), c.ConnectTimeout.Span)
	}
	if c.LbPolicy != "" {
		if ev, ok := e.lookupEnumByName(out.LbPolicy.Descriptor(), c.LbPolicy, joinProtoPath(path, "lb_policy"), c.Span); ok {
			out.LbPolicy = clusterv3.Cluster_LbPolicy(ev)
			markByName(pop, out, "lb_policy", c.Span)
		}
	}
	if c.PerConnectionBufferLimit != nil {
		out.PerConnectionBufferLimitBytes = wrapperspb.UInt32(*c.PerConnectionBufferLimit)
		markByName(pop, out, "per_connection_buffer_limit_bytes", c.Span)
		e.curProv.Record(joinProtoPath(path, "per_connection_buffer_limit_bytes"), c.Span)
	}
	if c.CircuitBreakers != nil {
		out.CircuitBreakers = e.emitCircuitBreakers(c.CircuitBreakers, joinProtoPath(path, "circuit_breakers"))
		markByName(pop, out, "circuit_breakers", c.CircuitBreakers.Span)
	}
	if c.OutlierDetection != nil {
		out.OutlierDetection = e.emitOutlierDetection(c.OutlierDetection, joinProtoPath(path, "outlier_detection"))
		markByName(pop, out, "outlier_detection", c.OutlierDetection.Span)
	}
	if len(c.HealthChecks) > 0 {
		for i, hc := range c.HealthChecks {
			out.HealthChecks = append(out.HealthChecks, e.emitHealthCheck(hc, joinProtoIndex(joinProtoPath(path, "health_checks"), i)))
		}
		markByName(pop, out, "health_checks", c.Span)
	}
	if c.TransportSocket != nil {
		out.TransportSocket = e.emitTransportSocket(c.TransportSocket, joinProtoPath(path, "transport_socket"))
		markByName(pop, out, "transport_socket", c.TransportSocket.Span)
	}
	if c.Endpoints != nil {
		epName := c.Endpoints.ClusterName
		if epName == "" {
			epName = name
		}
		out.LoadAssignment = e.emitEndpoints(epName, c.Endpoints, ir.Passthrough{}, joinProtoPath(path, "load_assignment"))
		markByName(pop, out, "load_assignment", c.Endpoints.Span)
	}
	if c.EDS != nil {
		out.EdsClusterConfig = e.emitEdsClusterConfig(c.EDS, joinProtoPath(path, "eds_cluster_config"))
		markByName(pop, out, "eds_cluster_config", c.EDS.Span)
	}
	if c.Http2 != nil {
		out.Http2ProtocolOptions = e.emitHttp2Options(c.Http2, joinProtoPath(path, "http2_protocol_options"))
		markByName(pop, out, "http2_protocol_options", c.Http2.Span)
	}
	if c.UpstreamProtocolOptions != nil || len(c.ProtocolOptions) > 0 {
		protoOptsPath := joinProtoPath(path, "typed_extension_protocol_options")
		fd := out.ProtoReflect().Descriptor().Fields().ByName("typed_extension_protocol_options")
		out.TypedExtensionProtocolOptions = make(map[string]*anypb.Any, len(c.ProtocolOptions)+1)
		seenKeys := make(map[string]diag.Span, len(c.ProtocolOptions)+1)

		if c.UpstreamProtocolOptions != nil {
			const key = "envoy.extensions.upstreams.http.v3.HttpProtocolOptions"
			elemPath := joinProtoMapKey(protoOptsPath, protoreflect.StringKind, key)
			e.curProv.Record(elemPath, c.UpstreamProtocolOptions.Span)
			seenKeys[key] = c.UpstreamProtocolOptions.Span
			if inner := e.emitTypedMessage(c.UpstreamProtocolOptions, elemPath); inner != nil {
				if a := e.packAnyOrError(inner, normalizeTypeURLPreservingDomain(c.UpstreamProtocolOptions.TypeURL), elemPath, c.UpstreamProtocolOptions.Span); a != nil {
					out.TypedExtensionProtocolOptions[key] = a
					if fd != nil {
						pop.markMapKey(fd.Number(), key, c.UpstreamProtocolOptions.Span)
					}
				}
			}
		}

		for _, po := range c.ProtocolOptions {
			if po == nil {
				continue
			}
			elemPath := joinProtoMapKey(protoOptsPath, protoreflect.StringKind, po.Key)
			if prev, dup := seenKeys[po.Key]; dup {
				e.dc.errf(
					CodeRawCollision,
					po.Span,
					elemPath,
					"previous protocol_option entry at "+formatSpanLocation(prev),
					"duplicate typed_extension_protocol_options key %q in cluster",
					po.Key,
				)
				continue
			}
			seenKeys[po.Key] = po.Span
			e.curProv.Record(elemPath, po.Span)
			var a *anypb.Any
			if po.Typed != nil {
				if inner := e.emitTypedMessage(po.Typed, elemPath); inner != nil {
					a = e.packAnyOrError(inner, normalizeTypeURLPreservingDomain(po.Typed.TypeURL), elemPath, po.Typed.Span)
				}
			} else if po.Raw != nil {
				a = e.emitRawAny(po.Raw, elemPath)
			}
			if a != nil {
				out.TypedExtensionProtocolOptions[po.Key] = a
				if fd != nil {
					pop.markMapKey(fd.Number(), po.Key, po.Span)
				}
			}
		}

		if len(out.TypedExtensionProtocolOptions) == 0 {
			out.TypedExtensionProtocolOptions = nil
		}
	}
	if c.DnsRefreshRate != nil {
		out.DnsRefreshRate = durationToPB(c.DnsRefreshRate)
		markByName(pop, out, "dns_refresh_rate", c.DnsRefreshRate.Span)
	}
	if c.RespectDnsTTL {
		out.RespectDnsTtl = true
		markByName(pop, out, "respect_dns_ttl", c.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), mergePassthroughs(c.Passthrough, resPT), pop, path, c.Span)
	return out
}

func (e *emitter) emitCircuitBreakers(cb *ir.CircuitBreakersSpec, path string) *clusterv3.CircuitBreakers {
	out := &clusterv3.CircuitBreakers{}
	pop := newPopulatedTree()
	e.curProv.Record(path, cb.Span)

	for i, th := range cb.Thresholds {
		tp := joinProtoIndex(joinProtoPath(path, "thresholds"), i)
		tMsg := &clusterv3.CircuitBreakers_Thresholds{}
		tPop := newPopulatedTree()
		e.curProv.Record(tp, th.Span)
		if th.Priority != "" {
			if ev, ok := e.lookupEnumByName(tMsg.Priority.Descriptor(), th.Priority, joinProtoPath(tp, "priority"), th.Span); ok {
				tMsg.Priority = corev3.RoutingPriority(ev)
				markByName(tPop, tMsg, "priority", th.Span)
			}
		}
		if th.MaxConnections != nil {
			tMsg.MaxConnections = wrapperspb.UInt32(*th.MaxConnections)
			markByName(tPop, tMsg, "max_connections", th.Span)
		}
		if th.MaxPendingRequests != nil {
			tMsg.MaxPendingRequests = wrapperspb.UInt32(*th.MaxPendingRequests)
			markByName(tPop, tMsg, "max_pending_requests", th.Span)
		}
		if th.MaxRequests != nil {
			tMsg.MaxRequests = wrapperspb.UInt32(*th.MaxRequests)
			markByName(tPop, tMsg, "max_requests", th.Span)
		}
		if th.MaxRetries != nil {
			tMsg.MaxRetries = wrapperspb.UInt32(*th.MaxRetries)
			markByName(tPop, tMsg, "max_retries", th.Span)
		}
		if th.TrackRemaining {
			tMsg.TrackRemaining = true
			markByName(tPop, tMsg, "track_remaining", th.Span)
		}
		e.applyPassthrough(tMsg.ProtoReflect(), th.Passthrough, tPop, tp, th.Span)
		out.Thresholds = append(out.Thresholds, tMsg)
	}
	if len(out.Thresholds) > 0 {
		markByName(pop, out, "thresholds", cb.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), cb.Passthrough, pop, path, cb.Span)
	return out
}

func (e *emitter) emitOutlierDetection(od *ir.OutlierDetectionSpec, path string) *clusterv3.OutlierDetection {
	out := &clusterv3.OutlierDetection{}
	pop := newPopulatedTree()
	e.curProv.Record(path, od.Span)

	if od.Consecutive5xx != nil {
		out.Consecutive_5Xx = wrapperspb.UInt32(*od.Consecutive5xx)
		markByName(pop, out, "consecutive_5xx", od.Span)
	}
	if od.Interval != nil {
		out.Interval = durationToPB(od.Interval)
		markByName(pop, out, "interval", od.Interval.Span)
	}
	if od.BaseEjectionTime != nil {
		out.BaseEjectionTime = durationToPB(od.BaseEjectionTime)
		markByName(pop, out, "base_ejection_time", od.BaseEjectionTime.Span)
	}
	if od.MaxEjectionPercent != nil {
		out.MaxEjectionPercent = wrapperspb.UInt32(*od.MaxEjectionPercent)
		markByName(pop, out, "max_ejection_percent", od.Span)
	}
	if od.EnforcingConsecutive5xx != nil {
		out.EnforcingConsecutive_5Xx = wrapperspb.UInt32(*od.EnforcingConsecutive5xx)
		markByName(pop, out, "enforcing_consecutive_5xx", od.Span)
	}
	if od.SuccessRateMinimumHosts != nil {
		out.SuccessRateMinimumHosts = wrapperspb.UInt32(*od.SuccessRateMinimumHosts)
		markByName(pop, out, "success_rate_minimum_hosts", od.Span)
	}
	if od.SuccessRateRequestVolume != nil {
		out.SuccessRateRequestVolume = wrapperspb.UInt32(*od.SuccessRateRequestVolume)
		markByName(pop, out, "success_rate_request_volume", od.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), od.Passthrough, pop, path, od.Span)
	return out
}

func (e *emitter) emitHealthCheck(hc *ir.HealthCheckSpec, path string) *corev3.HealthCheck {
	out := &corev3.HealthCheck{}
	pop := newPopulatedTree()
	e.curProv.Record(path, hc.Span)

	if hc.Timeout != nil {
		out.Timeout = durationToPB(hc.Timeout)
		markByName(pop, out, "timeout", hc.Timeout.Span)
	}
	if hc.Interval != nil {
		out.Interval = durationToPB(hc.Interval)
		markByName(pop, out, "interval", hc.Interval.Span)
	}
	if hc.UnhealthyThreshold != nil {
		out.UnhealthyThreshold = wrapperspb.UInt32(*hc.UnhealthyThreshold)
		markByName(pop, out, "unhealthy_threshold", hc.Span)
	}
	if hc.HealthyThreshold != nil {
		out.HealthyThreshold = wrapperspb.UInt32(*hc.HealthyThreshold)
		markByName(pop, out, "healthy_threshold", hc.Span)
	}
	if hc.InitialJitter != nil {
		out.InitialJitter = durationToPB(hc.InitialJitter)
		markByName(pop, out, "initial_jitter", hc.InitialJitter.Span)
	}
	if hc.IntervalJitter != nil {
		out.IntervalJitter = durationToPB(hc.IntervalJitter)
		markByName(pop, out, "interval_jitter", hc.IntervalJitter.Span)
	}
	if hc.NoTrafficInterval != nil {
		out.NoTrafficInterval = durationToPB(hc.NoTrafficInterval)
		markByName(pop, out, "no_traffic_interval", hc.NoTrafficInterval.Span)
	}
	if hc.ReuseConnection != nil {
		out.ReuseConnection = wrapperspb.Bool(*hc.ReuseConnection)
		markByName(pop, out, "reuse_connection", hc.Span)
	}

	switch {
	case hc.HTTP != nil:
		p := joinProtoPath(path, "http_health_check")
		hMsg := &corev3.HealthCheck_HttpHealthCheck{}
		hPop := newPopulatedTree()
		e.curProv.Record(p, hc.HTTP.Span)
		if hc.HTTP.Host != "" {
			hMsg.Host = hc.HTTP.Host
			markByName(hPop, hMsg, "host", hc.HTTP.Span)
		}
		if hc.HTTP.Path != "" {
			hMsg.Path = hc.HTTP.Path
			markByName(hPop, hMsg, "path", hc.HTTP.Span)
		}
		if hc.HTTP.ServiceName != "" {
			hMsg.ServiceNameMatcher = &matcherv3.StringMatcher{
				MatchPattern: &matcherv3.StringMatcher_Exact{Exact: hc.HTTP.ServiceName},
			}
			markByName(hPop, hMsg, "service_name_matcher", hc.HTTP.Span)
		}
		if hc.HTTP.CodecClientType != "" {
			if ev, ok := e.lookupEnumByName(hMsg.CodecClientType.Descriptor(), hc.HTTP.CodecClientType, joinProtoPath(p, "codec_client_type"), hc.HTTP.Span); ok {
				hMsg.CodecClientType = typev3.CodecClientType(ev)
				markByName(hPop, hMsg, "codec_client_type", hc.HTTP.Span)
			}
		}
		for _, r := range hc.HTTP.ExpectedStatuses {
			hMsg.ExpectedStatuses = append(hMsg.ExpectedStatuses, &typev3.Int64Range{Start: r.Start, End: r.End})
		}
		if len(hc.HTTP.ExpectedStatuses) > 0 {
			markByName(hPop, hMsg, "expected_statuses", hc.HTTP.Span)
		}
		e.applyPassthrough(hMsg.ProtoReflect(), hc.HTTP.Passthrough, hPop, p, hc.HTTP.Span)
		out.HealthChecker = &corev3.HealthCheck_HttpHealthCheck_{HttpHealthCheck: hMsg}
		markChildByName(pop, out, "http_health_check", hPop, hc.HTTP.Span)

	case hc.TCP != nil:
		p := joinProtoPath(path, "tcp_health_check")
		tMsg := &corev3.HealthCheck_TcpHealthCheck{}
		tPop := newPopulatedTree()
		e.curProv.Record(p, hc.TCP.Span)
		if hc.TCP.Send != nil {
			tMsg.Send = emitHealthCheckPayload(hc.TCP.Send)
			markByName(tPop, tMsg, "send", hc.TCP.Send.Span)
		}
		for _, recv := range hc.TCP.Receive {
			tMsg.Receive = append(tMsg.Receive, emitHealthCheckPayload(recv))
		}
		if len(hc.TCP.Receive) > 0 {
			markByName(tPop, tMsg, "receive", hc.TCP.Span)
		}
		e.applyPassthrough(tMsg.ProtoReflect(), hc.TCP.Passthrough, tPop, p, hc.TCP.Span)
		out.HealthChecker = &corev3.HealthCheck_TcpHealthCheck_{TcpHealthCheck: tMsg}
		markChildByName(pop, out, "tcp_health_check", tPop, hc.TCP.Span)

	case hc.GRPC != nil:
		p := joinProtoPath(path, "grpc_health_check")
		gMsg := &corev3.HealthCheck_GrpcHealthCheck{}
		gPop := newPopulatedTree()
		e.curProv.Record(p, hc.GRPC.Span)
		if hc.GRPC.ServiceName != "" {
			gMsg.ServiceName = hc.GRPC.ServiceName
			markByName(gPop, gMsg, "service_name", hc.GRPC.Span)
		}
		if hc.GRPC.Authority != "" {
			gMsg.Authority = hc.GRPC.Authority
			markByName(gPop, gMsg, "authority", hc.GRPC.Span)
		}
		e.applyPassthrough(gMsg.ProtoReflect(), hc.GRPC.Passthrough, gPop, p, hc.GRPC.Span)
		out.HealthChecker = &corev3.HealthCheck_GrpcHealthCheck_{GrpcHealthCheck: gMsg}
		markChildByName(pop, out, "grpc_health_check", gPop, hc.GRPC.Span)

	case hc.Custom != nil:
		p := joinProtoPath(path, "custom_health_check")
		cMsg := &corev3.HealthCheck_CustomHealthCheck{}
		if e.emitTypedInto(hc.Custom, cMsg, p) {
			out.HealthChecker = &corev3.HealthCheck_CustomHealthCheck_{CustomHealthCheck: cMsg}
			markByName(pop, out, "custom_health_check", hc.Custom.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), hc.Passthrough, pop, path, hc.Span)
	return out
}

func emitHealthCheckPayload(p *ir.HealthCheckPayloadSpec) *corev3.HealthCheck_Payload {
	if p == nil {
		return nil
	}
	out := &corev3.HealthCheck_Payload{}
	if len(p.Binary) > 0 {
		out.Payload = &corev3.HealthCheck_Payload_Binary{Binary: append([]byte(nil), p.Binary...)}
	} else if p.Text != "" {
		out.Payload = &corev3.HealthCheck_Payload_Text{Text: p.Text}
	}
	return out
}

func (e *emitter) emitEdsClusterConfig(eds *ir.EdsSpec, path string) *clusterv3.Cluster_EdsClusterConfig {
	out := &clusterv3.Cluster_EdsClusterConfig{}
	pop := newPopulatedTree()
	e.curProv.Record(path, eds.Span)

	if eds.ServiceName != "" {
		out.ServiceName = eds.ServiceName
		markByName(pop, out, "service_name", eds.Span)
	}
	if eds.EDSConfig != nil {
		cs := &corev3.ConfigSource{}
		if e.emitTypedInto(eds.EDSConfig, cs, joinProtoPath(path, "eds_config")) {
			out.EdsConfig = cs
			markByName(pop, out, "eds_config", eds.EDSConfig.Span)
		}
	}
	e.applyPassthrough(out.ProtoReflect(), eds.Passthrough, pop, path, eds.Span)
	return out
}

func (e *emitter) emitHttp2Options(h2 *ir.Http2OptionsSpec, path string) *corev3.Http2ProtocolOptions {
	out := &corev3.Http2ProtocolOptions{}
	pop := newPopulatedTree()
	e.curProv.Record(path, h2.Span)

	if h2.MaxConcurrentStreams != nil {
		out.MaxConcurrentStreams = wrapperspb.UInt32(*h2.MaxConcurrentStreams)
		markByName(pop, out, "max_concurrent_streams", h2.Span)
	}
	if h2.InitialStreamWindowSize != nil {
		out.InitialStreamWindowSize = wrapperspb.UInt32(*h2.InitialStreamWindowSize)
		markByName(pop, out, "initial_stream_window_size", h2.Span)
	}
	if h2.InitialConnectionWindowSize != nil {
		out.InitialConnectionWindowSize = wrapperspb.UInt32(*h2.InitialConnectionWindowSize)
		markByName(pop, out, "initial_connection_window_size", h2.Span)
	}
	if h2.AllowConnect {
		out.AllowConnect = true
		markByName(pop, out, "allow_connect", h2.Span)
	}
	e.applyPassthrough(out.ProtoReflect(), h2.Passthrough, pop, path, h2.Span)
	return out
}

// --- Endpoints (EDS) ---

func (e *emitter) emitEndpoints(name string, ep *ir.EndpointsSpec, resPT ir.Passthrough, path string) *endpointv3.ClusterLoadAssignment {
	out := &endpointv3.ClusterLoadAssignment{}
	pop := newPopulatedTree()
	e.curProv.Record(path, ep.Span)

	effName := name
	if effName == "" {
		effName = ep.ClusterName
	}
	if effName != "" {
		out.ClusterName = effName
		markByName(pop, out, "cluster_name", ep.Span)
	}
	if len(ep.Localities) > 0 {
		for i, loc := range ep.Localities {
			p := joinProtoIndex(joinProtoPath(path, "endpoints"), i)
			out.Endpoints = append(out.Endpoints, e.emitLocalityEndpoints(loc, p))
		}
		markByName(pop, out, "endpoints", ep.Span)
	}
	if ep.Policy != nil {
		pol := &endpointv3.ClusterLoadAssignment_Policy{}
		if e.emitTypedInto(ep.Policy, pol, joinProtoPath(path, "policy")) {
			out.Policy = pol
			markByName(pop, out, "policy", ep.Policy.Span)
		}
	}

	e.applyPassthrough(out.ProtoReflect(), mergePassthroughs(ep.Passthrough, resPT), pop, path, ep.Span)
	return out
}

func (e *emitter) emitLocalityEndpoints(loc *ir.LocalityEndpointsSpec, path string) *endpointv3.LocalityLbEndpoints {
	out := &endpointv3.LocalityLbEndpoints{}
	pop := newPopulatedTree()
	e.curProv.Record(path, loc.Span)

	if loc.Region != "" || loc.Zone != "" || loc.SubZone != "" {
		l := &corev3.Locality{
			Region:  loc.Region,
			Zone:    loc.Zone,
			SubZone: loc.SubZone,
		}
		lPop := newPopulatedTree()
		if loc.Region != "" {
			markByName(lPop, l, "region", loc.Span)
		}
		if loc.Zone != "" {
			markByName(lPop, l, "zone", loc.Span)
		}
		if loc.SubZone != "" {
			markByName(lPop, l, "sub_zone", loc.Span)
		}
		out.Locality = l
		markChildByName(pop, out, "locality", lPop, loc.Span)
	}
	if len(loc.Endpoints) > 0 {
		for i, ep := range loc.Endpoints {
			p := joinProtoIndex(joinProtoPath(path, "lb_endpoints"), i)
			out.LbEndpoints = append(out.LbEndpoints, e.emitEndpoint(ep, p))
		}
		markByName(pop, out, "lb_endpoints", loc.Span)
	}
	if loc.Priority != 0 {
		out.Priority = loc.Priority
		markByName(pop, out, "priority", loc.Span)
	}
	if loc.LoadBalancingWeight != nil {
		out.LoadBalancingWeight = wrapperspb.UInt32(*loc.LoadBalancingWeight)
		markByName(pop, out, "load_balancing_weight", loc.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), loc.Passthrough, pop, path, loc.Span)
	return out
}

func (e *emitter) emitEndpoint(ep *ir.EndpointSpec, path string) *endpointv3.LbEndpoint {
	out := &endpointv3.LbEndpoint{}
	pop := newPopulatedTree()
	e.curProv.Record(path, ep.Span)

	if ep.Address != nil || ep.Hostname != "" {
		epMsg := &endpointv3.Endpoint{}
		epPop := newPopulatedTree()
		epPath := joinProtoPath(path, "endpoint")
		if ep.Address != nil {
			addrMsg, addrPop := e.emitAddress(ep.Address, joinProtoPath(epPath, "address"))
			epMsg.Address = addrMsg
			markChildByName(epPop, epMsg, "address", addrPop, ep.Address.Span)
		}
		if ep.Hostname != "" {
			epMsg.Hostname = ep.Hostname
			markByName(epPop, epMsg, "hostname", ep.Span)
		}
		out.HostIdentifier = &endpointv3.LbEndpoint_Endpoint{Endpoint: epMsg}
		markChildByName(pop, out, "endpoint", epPop, ep.Span)
	}
	if ep.HealthStatus != "" {
		if ev, ok := e.lookupEnumByName(out.HealthStatus.Descriptor(), ep.HealthStatus, joinProtoPath(path, "health_status"), ep.Span); ok {
			out.HealthStatus = corev3.HealthStatus(ev)
			markByName(pop, out, "health_status", ep.Span)
		}
	}
	if ep.Weight != nil {
		out.LoadBalancingWeight = wrapperspb.UInt32(*ep.Weight)
		markByName(pop, out, "load_balancing_weight", ep.Span)
	}
	if ep.Metadata != nil {
		out.Metadata = e.emitMetadataObject(ep.Metadata, joinProtoPath(path, "metadata"))
		markByName(pop, out, "metadata", ep.Metadata.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), ep.Passthrough, pop, path, ep.Span)
	return out
}

// --- Secret (SDS) ---

func (e *emitter) emitSecret(name string, s *ir.SecretSpec, resPT ir.Passthrough, path string) *tlsv3.Secret {
	out := &tlsv3.Secret{}
	pop := newPopulatedTree()
	e.curProv.Record(path, s.Span)

	effName := name
	if effName == "" {
		effName = s.Name
	}
	if effName != "" {
		out.Name = effName
		markByName(pop, out, "name", s.Span)
	}

	switch {
	case s.TlsCertificate != nil:
		out.Type = &tlsv3.Secret_TlsCertificate{
			TlsCertificate: e.emitTlsCertificate(s.TlsCertificate, joinProtoPath(path, "tls_certificate")),
		}
		markByName(pop, out, "tls_certificate", s.TlsCertificate.Span)
	case s.ValidationContext != nil:
		vc, vcPop := e.emitValidationContext(s.ValidationContext, joinProtoPath(path, "validation_context"))
		out.Type = &tlsv3.Secret_ValidationContext{ValidationContext: vc}
		markChildByName(pop, out, "validation_context", vcPop, s.ValidationContext.Span)
	case len(s.SessionTicketKeys) > 0:
		stk := &tlsv3.TlsSessionTicketKeys{}
		for i, ds := range s.SessionTicketKeys {
			stk.Keys = append(stk.Keys, e.emitDataSource(ds, joinProtoIndex(joinProtoPath(path, "session_ticket_keys.keys"), i)))
		}
		out.Type = &tlsv3.Secret_SessionTicketKeys{SessionTicketKeys: stk}
		markByName(pop, out, "session_ticket_keys", s.Span)
	case s.GenericSecret != nil:
		out.Type = &tlsv3.Secret_GenericSecret{
			GenericSecret: &tlsv3.GenericSecret{
				Secret: e.emitDataSource(s.GenericSecret, joinProtoPath(path, "generic_secret.secret")),
			},
		}
		markByName(pop, out, "generic_secret", s.GenericSecret.Span)
	}

	e.applyPassthrough(out.ProtoReflect(), mergePassthroughs(s.Passthrough, resPT), pop, path, s.Span)
	return out
}
