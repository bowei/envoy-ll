package compiler

import (
	"context"
	"fmt"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
)

type rawAnyRef struct {
	envIndex  int
	protoPath string
	typeURL   string
	span      diag.Span
}

type emitResult struct {
	envelopes           []*schema.XDSMessage
	provenances         []*ProvenanceTable // 1:1 with envelopes
	unregisteredRawAnys []rawAnyRef
}

type emitter struct {
	reg                 *schema.SchemaRegistry
	opts                CompileOptions
	dc                  *diagCollector
	curEnvIdx           int
	curProv             *ProvenanceTable
	curOverlays         *[]schema.UnregisteredAnyOverlay
	unregisteredRawAnys []rawAnyRef
}

type oneofPopulation struct {
	fieldNum protoreflect.FieldNumber
	span     diag.Span
}

// populatedTree recursively tracks which protobuf fields, map keys, oneofs,
// and singular message children have been populated by Tier-1 sugar or Tier-2
// fields, enabling strict E3008 collision detection alongside recursive
// non-overlapping submessage merge for Tier-3 raw {} overlays.
type populatedTree struct {
	fields   map[protoreflect.FieldNumber]diag.Span
	mapKeys  map[protoreflect.FieldNumber]map[string]diag.Span
	oneofs   map[protoreflect.Name]oneofPopulation
	children map[protoreflect.FieldNumber]*populatedTree
}

func newPopulatedTree() *populatedTree {
	return &populatedTree{}
}

func (p *populatedTree) markField(num protoreflect.FieldNumber, sp diag.Span) {
	if p == nil {
		return
	}
	if p.fields == nil {
		p.fields = make(map[protoreflect.FieldNumber]diag.Span, 8)
	}
	p.fields[num] = sp
}

func (p *populatedTree) markOneof(oo protoreflect.Name, num protoreflect.FieldNumber, sp diag.Span) {
	if p == nil || oo == "" {
		return
	}
	if p.oneofs == nil {
		p.oneofs = make(map[protoreflect.Name]oneofPopulation, 4)
	}
	p.oneofs[oo] = oneofPopulation{fieldNum: num, span: sp}
}

func (p *populatedTree) markFieldDesc(fd protoreflect.FieldDescriptor, sp diag.Span) {
	if p == nil || fd == nil {
		return
	}
	p.markField(fd.Number(), sp)
	if oo := fd.ContainingOneof(); oo != nil && !oo.IsSynthetic() {
		p.markOneof(oo.Name(), fd.Number(), sp)
	}
}

func (p *populatedTree) markMapKey(num protoreflect.FieldNumber, key string, sp diag.Span) {
	if p == nil {
		return
	}
	if p.mapKeys == nil {
		p.mapKeys = make(map[protoreflect.FieldNumber]map[string]diag.Span, 4)
	}
	if p.mapKeys[num] == nil {
		p.mapKeys[num] = make(map[string]diag.Span, 4)
	}
	p.mapKeys[num][key] = sp
}

func (p *populatedTree) ensureChild(num protoreflect.FieldNumber) *populatedTree {
	if p == nil {
		return nil
	}
	if p.children == nil {
		p.children = make(map[protoreflect.FieldNumber]*populatedTree, 4)
	}
	c := p.children[num]
	if c == nil {
		c = newPopulatedTree()
		p.children[num] = c
	}
	return c
}

func (p *populatedTree) setChild(num protoreflect.FieldNumber, child *populatedTree) {
	if p == nil || child == nil {
		return
	}
	if p.children == nil {
		p.children = make(map[protoreflect.FieldNumber]*populatedTree, 4)
	}
	p.children[num] = child
}

func (p *populatedTree) markChildDesc(fd protoreflect.FieldDescriptor, child *populatedTree, sp diag.Span) {
	if p == nil || fd == nil {
		return
	}
	p.setChild(fd.Number(), child)
	if oo := fd.ContainingOneof(); oo != nil && !oo.IsSynthetic() {
		p.markOneof(oo.Name(), fd.Number(), sp)
	}
}

func packAnyDeterministic(msg proto.Message, typeURL string) (*anypb.Any, error) {
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(msg)
	if err != nil {
		return nil, err
	}
	if typeURL == "" {
		typeURL = "type.googleapis.com/" + string(msg.ProtoReflect().Descriptor().FullName())
	}
	return &anypb.Any{
		TypeUrl: typeURL,
		Value:   raw,
	}, nil
}

func runEmit(ctx context.Context, doc *ir.IRDocument, semaRes *semaResult, opts CompileOptions, dc *diagCollector) *emitResult {
	em := &emitter{
		reg:  opts.Registry,
		opts: opts,
		dc:   dc,
	}
	out := &emitResult{}

	switch opts.Format {
	case schema.FormatBootstrapYAML, schema.FormatBootstrapJSON:
		env, prov := em.emitBootstrapEnvelope(ctx, doc, semaRes)
		if env != nil {
			out.envelopes = append(out.envelopes, env)
			out.provenances = append(out.provenances, prov)
		}

	case schema.FormatXDSSnapshotYAML, schema.FormatXDSSnapshotJSON:
		// Canonical deterministic collection order: listeners -> routes -> clusters -> endpoints -> secrets.
		roleOrder := []routingRole{
			roleListener,
			roleRouteConfig,
			roleCluster,
			roleEndpoints,
			roleSecret,
		}
		for _, wantRole := range roleOrder {
			for _, rr := range semaRes.resources {
				if err := ctx.Err(); err != nil {
					return out
				}
				if rr.skip || rr.role != wantRole {
					continue
				}
				envIdx := len(out.envelopes)
				env, prov := em.emitStandaloneResource(envIdx, rr)
				if env != nil {
					out.envelopes = append(out.envelopes, env)
					out.provenances = append(out.provenances, prov)
				}
			}
		}

	case schema.FormatResourceYAML, schema.FormatResourceJSON:
		// Emit Bootstrap first (with static_resources.{listeners,clusters,secrets} cleared), if present.
		if doc.Bootstrap != nil || semaRes.typedBootNode != nil {
			envIdx := len(out.envelopes)
			env, prov := em.emitStandaloneBootstrap(envIdx, doc, semaRes)
			if env != nil {
				out.envelopes = append(out.envelopes, env)
				out.provenances = append(out.provenances, prov)
			}
		}
		// Emit each non-bootstrap top-level resource in declaration order.
		for _, rr := range semaRes.resources {
			if err := ctx.Err(); err != nil {
				return out
			}
			if rr.skip || rr.role == roleBootstrap {
				continue
			}
			envIdx := len(out.envelopes)
			env, prov := em.emitStandaloneResource(envIdx, rr)
			if env != nil {
				out.envelopes = append(out.envelopes, env)
				out.provenances = append(out.provenances, prov)
			}
		}
	}

	out.unregisteredRawAnys = em.unregisteredRawAnys
	return out
}

func (e *emitter) emitBootstrapEnvelope(ctx context.Context, doc *ir.IRDocument, semaRes *semaResult) (*schema.XDSMessage, *ProvenanceTable) {
	prov := newProvenanceTable()
	var overlays []schema.UnregisteredAnyOverlay
	e.curEnvIdx = 0
	e.curProv = prov
	e.curOverlays = &overlays

	var boot *bootstrapv3.Bootstrap
	if doc.Bootstrap != nil {
		boot = e.emitBootstrapNode(doc.Bootstrap, "")
	} else if semaRes.typedBootNode != nil {
		if tm, ok := semaRes.typedBootNode.Spec.(*ir.TypedMessage); ok && tm != nil {
			m := e.emitTypedMessage(tm, "")
			if b, ok := m.(*bootstrapv3.Bootstrap); ok {
				boot = b
			} else if m != nil {
				boot = &bootstrapv3.Bootstrap{}
				if raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(m); err == nil {
					_ = proto.Unmarshal(raw, boot)
				}
			}
		}
	}
	if boot == nil {
		boot = &bootstrapv3.Bootstrap{}
	}

	ensureStatic := func() *bootstrapv3.Bootstrap_StaticResources {
		if boot.StaticResources == nil {
			boot.StaticResources = &bootstrapv3.Bootstrap_StaticResources{}
		}
		return boot.StaticResources
	}

	for _, rr := range semaRes.resources {
		if err := ctx.Err(); err != nil {
			break
		}
		if rr.skip || rr.role == roleBootstrap {
			continue
		}
		switch rr.role {
		case roleListener:
			sr := ensureStatic()
			idx := len(sr.Listeners)
			p := joinProtoIndex("static_resources.listeners", idx)
			msg := e.emitResourceProto(rr, p)
			if lMsg, ok := asConcreteListener(msg); ok {
				sr.Listeners = append(sr.Listeners, lMsg)
			}
		case roleCluster:
			sr := ensureStatic()
			idx := len(sr.Clusters)
			p := joinProtoIndex("static_resources.clusters", idx)
			msg := e.emitResourceProto(rr, p)
			if cMsg, ok := asConcreteCluster(msg); ok {
				sr.Clusters = append(sr.Clusters, cMsg)
			}
		case roleSecret:
			sr := ensureStatic()
			idx := len(sr.Secrets)
			p := joinProtoIndex("static_resources.secrets", idx)
			msg := e.emitResourceProto(rr, p)
			if sMsg, ok := asConcreteSecret(msg); ok {
				sr.Secrets = append(sr.Secrets, sMsg)
			}
		}
	}

	return &schema.XDSMessage{
		Message:          boot,
		UnregisteredAnys: overlays,
	}, prov
}

func (e *emitter) emitStandaloneBootstrap(envIdx int, doc *ir.IRDocument, semaRes *semaResult) (*schema.XDSMessage, *ProvenanceTable) {
	prov := newProvenanceTable()
	var overlays []schema.UnregisteredAnyOverlay
	e.curEnvIdx = envIdx
	e.curProv = prov
	e.curOverlays = &overlays

	var boot *bootstrapv3.Bootstrap
	if doc.Bootstrap != nil {
		boot = e.emitBootstrapNode(doc.Bootstrap, "")
	} else if semaRes.typedBootNode != nil {
		if tm, ok := semaRes.typedBootNode.Spec.(*ir.TypedMessage); ok && tm != nil {
			m := e.emitTypedMessage(tm, "")
			if b, ok := m.(*bootstrapv3.Bootstrap); ok {
				boot = b
			}
		}
	}
	if boot == nil {
		boot = &bootstrapv3.Bootstrap{}
	}

	// Clear static_resources.{listeners, clusters, secrets} only when standalone
	// listener/cluster/secret resources are being emitted alongside a Tier-1 Bootstrap,
	// preserving inline static_resources on standalone --no-sugar typed Bootstrap documents
	// and preserving explicit empty static_resources {} submessages.
	hasStandaloneResources := false
	for _, rr := range semaRes.resources {
		if !rr.skip && rr.role != roleBootstrap {
			hasStandaloneResources = true
			break
		}
	}
	if doc.Bootstrap != nil && hasStandaloneResources && boot.StaticResources != nil {
		hadResources := len(boot.StaticResources.Listeners) > 0 ||
			len(boot.StaticResources.Clusters) > 0 ||
			len(boot.StaticResources.Secrets) > 0
		if hadResources {
			boot.StaticResources.Listeners = nil
			boot.StaticResources.Clusters = nil
			boot.StaticResources.Secrets = nil
			if len(boot.StaticResources.ProtoReflect().GetUnknown()) == 0 {
				hasOther := false
				boot.StaticResources.ProtoReflect().Range(func(_ protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
					hasOther = true
					return false
				})
				if !hasOther {
					boot.StaticResources = nil
				}
			}
		}
	}

	return &schema.XDSMessage{
		Message:          boot,
		UnregisteredAnys: overlays,
	}, prov
}

func (e *emitter) emitStandaloneResource(envIdx int, rr resolvedResource) (*schema.XDSMessage, *ProvenanceTable) {
	prov := newProvenanceTable()
	var overlays []schema.UnregisteredAnyOverlay
	e.curEnvIdx = envIdx
	e.curProv = prov
	e.curOverlays = &overlays

	msg := e.emitResourceProto(rr, "")
	if msg == nil {
		return nil, nil
	}
	return &schema.XDSMessage{
		Message:          msg,
		UnregisteredAnys: overlays,
	}, prov
}

func (e *emitter) emitResourceProto(rr resolvedResource, path string) proto.Message {
	rn := rr.node
	if rn == nil {
		return nil
	}
	e.curProv.Record(path, rn.Span)
	var msg proto.Message
	switch spec := rn.Spec.(type) {
	case *ir.ListenerSpec:
		msg = e.emitListener(rn.Name, spec, rn.Passthrough, path)
	case *ir.RouteConfigSpec:
		msg = e.emitRouteConfig(rn.Name, spec, rn.Passthrough, path)
	case *ir.ClusterSpec:
		msg = e.emitCluster(rn.Name, spec, rn.Passthrough, path)
	case *ir.EndpointsSpec:
		msg = e.emitEndpoints(rn.Name, spec, rn.Passthrough, path)
	case *ir.SecretSpec:
		msg = e.emitSecret(rn.Name, spec, rn.Passthrough, path)
	case *ir.TypedMessage:
		msg = e.emitTypedMessage(spec, path)
		if msg != nil && (len(rn.Passthrough.ExtraFields) > 0 || len(rn.Passthrough.RawFields) > 0 || len(rn.Passthrough.UnknownFields) > 0) {
			e.applyPassthrough(msg.ProtoReflect(), rn.Passthrough, newPopulatedTree(), path, rn.Span)
		}
	default:
		e.dc.errf(CodeEncodeFailed, rn.Span, path, "", "unsupported resource spec %T", rn.Spec)
		return nil
	}
	return msg
}

func asConcreteListener(m proto.Message) (*listenerv3.Listener, bool) {
	if m == nil {
		return nil, false
	}
	if l, ok := m.(*listenerv3.Listener); ok {
		return l, true
	}
	out := &listenerv3.Listener{}
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(m)
	if err != nil || proto.Unmarshal(raw, out) != nil {
		return nil, false
	}
	return out, true
}

func asConcreteCluster(m proto.Message) (*clusterv3.Cluster, bool) {
	if m == nil {
		return nil, false
	}
	if c, ok := m.(*clusterv3.Cluster); ok {
		return c, true
	}
	out := &clusterv3.Cluster{}
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(m)
	if err != nil || proto.Unmarshal(raw, out) != nil {
		return nil, false
	}
	return out, true
}

func asConcreteSecret(m proto.Message) (*tlsv3.Secret, bool) {
	if m == nil {
		return nil, false
	}
	if s, ok := m.(*tlsv3.Secret); ok {
		return s, true
	}
	out := &tlsv3.Secret{}
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(m)
	if err != nil || proto.Unmarshal(raw, out) != nil {
		return nil, false
	}
	return out, true
}

func (e *emitter) packAnyOrError(msg proto.Message, typeURL, protoPath string, span diag.Span) *anypb.Any {
	if msg == nil {
		return nil
	}
	a, err := packAnyDeterministic(msg, typeURL)
	if err != nil {
		e.dc.errf(CodeEncodeFailed, span, protoPath, "", "failed to pack Any %q: %v", typeURL, err)
		return nil
	}
	return a
}

func mergePassthroughs(a, b ir.Passthrough) ir.Passthrough {
	if len(a.ExtraFields) == 0 && len(a.RawFields) == 0 && len(a.UnknownFields) == 0 {
		return b
	}
	if len(b.ExtraFields) == 0 && len(b.RawFields) == 0 && len(b.UnknownFields) == 0 {
		return a
	}
	out := ir.Passthrough{
		ExtraFields:   make([]ir.FieldEntry, 0, len(a.ExtraFields)+len(b.ExtraFields)),
		RawFields:     make([]ir.FieldEntry, 0, len(a.RawFields)+len(b.RawFields)),
		UnknownFields: make([]ir.UnknownField, 0, len(a.UnknownFields)+len(b.UnknownFields)),
	}
	out.ExtraFields = append(out.ExtraFields, a.ExtraFields...)
	out.ExtraFields = append(out.ExtraFields, b.ExtraFields...)
	out.RawFields = append(out.RawFields, a.RawFields...)
	out.RawFields = append(out.RawFields, b.RawFields...)
	out.UnknownFields = append(out.UnknownFields, a.UnknownFields...)
	out.UnknownFields = append(out.UnknownFields, b.UnknownFields...)
	return out
}

func (e *emitter) recordRawAny(protoPath, typeURL string, span diag.Span) {
	e.unregisteredRawAnys = append(e.unregisteredRawAnys, rawAnyRef{
		envIndex:  e.curEnvIdx,
		protoPath: protoPath,
		typeURL:   typeURL,
		span:      span,
	})
}

func (e *emitter) addUnregisteredOverlay(ov schema.UnregisteredAnyOverlay) {
	if e.curOverlays != nil {
		*e.curOverlays = append(*e.curOverlays, ov)
	}
}

func isWellKnownAtomicMessage(fullName protoreflect.FullName) bool {
	switch fullName {
	case "google.protobuf.BoolValue",
		"google.protobuf.Int32Value",
		"google.protobuf.Int64Value",
		"google.protobuf.UInt32Value",
		"google.protobuf.UInt64Value",
		"google.protobuf.FloatValue",
		"google.protobuf.DoubleValue",
		"google.protobuf.StringValue",
		"google.protobuf.BytesValue",
		"google.protobuf.Duration",
		"google.protobuf.Timestamp",
		"google.protobuf.Any",
		"google.protobuf.Empty",
		"google.protobuf.Struct",
		"google.protobuf.Value",
		"google.protobuf.ListValue":
		return true
	default:
		return false
	}
}

func fieldNamesOfDescriptor(md protoreflect.MessageDescriptor) []string {
	fields := md.Fields()
	out := make([]string, 0, fields.Len())
	for i := 0; i < fields.Len(); i++ {
		out = append(out, string(fields.Get(i).Name()))
	}
	return out
}

func enumValueNames(ed protoreflect.EnumDescriptor) []string {
	vals := ed.Values()
	out := make([]string, 0, vals.Len())
	for i := 0; i < vals.Len(); i++ {
		out = append(out, string(vals.Get(i).Name()))
	}
	return out
}

func formatFieldHint(name string, md protoreflect.MessageDescriptor) string {
	similar := suggestSimilar(name, fieldNamesOfDescriptor(md), 2)
	if len(similar) > 0 {
		return fmt.Sprintf("did you mean %v?", similar)
	}
	return ""
}
