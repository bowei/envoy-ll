package decompiler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
)

type liftContext struct {
	ctx      context.Context
	reg      *schema.SchemaRegistry
	opts     DecompileOptions
	overlays *overlayIndex
	stats    DecompileStats
	diags    []diag.Diagnostic
}

func (l *liftContext) addError(code, protoPath, hint, format string, args ...any) {
	l.diags = append(l.diags, diagErr(code, protoPath, hint, format, args...))
}

func (l *liftContext) addWarning(code, protoPath, hint, format string, args ...any) {
	l.diags = append(l.diags, diagWarn(code, protoPath, hint, format, args...))
}

func (l *liftContext) addInfo(code, protoPath, hint, format string, args ...any) {
	l.diags = append(l.diags, diagInfo(code, protoPath, hint, format, args...))
}

// checkCanonicalName compares actualName against the registry's canonical
// Envoy v3 name for fullName. When they differ, it emits W4001 and returns
// actualName so callers preserve it via an explicit name/filter_name field;
// otherwise it returns "".
func (l *liftContext) checkCanonicalName(actualName, fullName, protoPath, hintKind, msgKind, overrideAttr string) string {
	canonName, _ := l.reg.CanonicalFilterName(fullName)
	if actualName == canonName {
		return ""
	}
	l.addWarning(
		CodeNonCanonicalName,
		joinProtoPath(protoPath, "name"),
		"canonical Envoy v3 "+hintKind+" name is "+canonName,
		"non-canonical "+msgKind+" name %q preserved via explicit "+overrideAttr,
		actualName,
	)
	return actualName
}

// liftGenericExtension lifts any standard `{name, typed_config}` extension
// wrapper (StatsSink, TypedExtensionConfig, Tracing_Http) into GenericExtensionSpec.
func (l *liftContext) liftGenericExtension(msg proto.Message, name string, tc *anypb.Any, protoPath string) *ir.GenericExtensionSpec {
	ft := newFieldTracker(msg)
	out := &ir.GenericExtensionSpec{}
	if name != "" {
		ft.markByName("name")
		out.Name = name
	}
	if tc != nil {
		ft.markByName("typed_config")
		out.Typed, out.Raw = l.liftAnyExtension(tc, joinProtoPath(protoPath, "typed_config"))
	}
	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) collectUnknownFields(raw []byte, pt *ir.Passthrough, protoPath string) {
	if len(raw) == 0 {
		return
	}
	ufs, err := parseUnknownFields(raw)
	if err != nil {
		l.addError(CodeCorruptUnknownWireBytes, protoPath, "", "corrupt protobuf unknown field wire bytes: %v", err)
		return
	}
	pt.UnknownFields = append(pt.UnknownFields, ufs...)
	l.stats.UnknownFields += len(ufs)
	l.addWarning(
		CodeUnknownWireFields,
		protoPath,
		"pass an updated --descriptor-set if this config targets a newer Envoy version",
		"preserved %d raw protobuf unknown field(s) via unknown_fields {}",
		len(ufs),
	)
}

// liftEnvelopes executes Stage 3 over all normalized envelopes, producing a
// complete *ir.IRDocument, telemetry DecompileStats, and diagnostics.
func liftEnvelopes(
	ctx context.Context,
	envs []*schema.XDSMessage,
	reg *schema.SchemaRegistry,
	opts DecompileOptions,
) (*ir.IRDocument, DecompileStats, []diag.Diagnostic) {
	lctx := &liftContext{
		ctx:  ctx,
		reg:  reg,
		opts: opts,
	}

	if opts.NoSugar {
		lctx.addInfo(CodeNoSugarActive, "", "", "NoSugar: true active; all resources lifted as Tier-2 typed blocks")
	}

	doc := &ir.IRDocument{
		APIVersion: "v3",
	}

	for _, env := range envs {
		if err := ctx.Err(); err != nil {
			lctx.addError(CodeContextCanceled, "", "", "decompilation canceled during lifting: %v", err)
			return nil, lctx.stats, lctx.diags
		}

		lctx.overlays = newOverlayIndex(env.UnregisteredAnys)
		lctx.liftTopLevelMessage(doc, env.Message)

		// Fail-closed completeness invariant (E4099): every UnregisteredAnyOverlay
		// on this envelope MUST have been consumed during Stage 3.
		if unconsumed := lctx.overlays.unconsumedPaths(); len(unconsumed) > 0 {
			for _, p := range unconsumed {
				lctx.addError(
					CodeUnconsumedOverlay,
					p,
					"this indicates an internal decompiler accounting bug or an invalid overlay ProtoPath",
					"internal invariant violation: UnregisteredAnyOverlay at %q was not consumed during lifting",
					p,
				)
			}
		}
		lctx.overlays = nil
	}

	return doc, lctx.stats, lctx.diags
}

func (l *liftContext) liftTopLevelMessage(doc *ir.IRDocument, msg proto.Message) {
	if msg == nil {
		return
	}

	if l.opts.NoSugar {
		tm := l.liftTypedMessage(msg.ProtoReflect(), "", "")
		name := extractTopLevelName(msg)
		doc.Resources = append(doc.Resources, &ir.ResourceNode{
			Kind: ir.KindTypedResource,
			Name: name,
			Spec: tm,
		})
		return
	}

	switch m := msg.(type) {
	case *bootstrapv3.Bootstrap:
		l.liftBootstrapIntoDocument(doc, m, "")
	case *listenerv3.Listener:
		spec := l.liftListener(m, "")
		doc.Resources = append(doc.Resources, &ir.ResourceNode{
			Kind: ir.KindListener,
			Name: m.GetName(),
			Spec: spec,
		})
	case *routev3.RouteConfiguration:
		spec := l.liftRouteConfig(m, "")
		doc.Resources = append(doc.Resources, &ir.ResourceNode{
			Kind: ir.KindRouteConfig,
			Name: m.GetName(),
			Spec: spec,
		})
	case *clusterv3.Cluster:
		spec := l.liftCluster(m, "")
		doc.Resources = append(doc.Resources, &ir.ResourceNode{
			Kind: ir.KindCluster,
			Name: m.GetName(),
			Spec: spec,
		})
	case *endpointv3.ClusterLoadAssignment:
		spec := l.liftEndpoints(m, "")
		doc.Resources = append(doc.Resources, &ir.ResourceNode{
			Kind: ir.KindEndpoints,
			Name: m.GetClusterName(),
			Spec: spec,
		})
	case *tlsv3.Secret:
		spec := l.liftSecret(m, "")
		doc.Resources = append(doc.Resources, &ir.ResourceNode{
			Kind: ir.KindSecret,
			Name: m.GetName(),
			Spec: spec,
		})
	default:
		// Non-Tier-1 top-level Envoy resource (e.g., ScopedRouteConfiguration or custom descriptor).
		fullName := string(msg.ProtoReflect().Descriptor().FullName())
		l.addInfo(
			CodeNonTier1TypedResource,
			"",
			"",
			"lifted non-Tier-1 top-level Envoy resource %q as Tier-2 typed block",
			fullName,
		)
		tm := l.liftTypedMessage(msg.ProtoReflect(), "", "")
		doc.Resources = append(doc.Resources, &ir.ResourceNode{
			Kind: ir.KindTypedResource,
			Name: extractTopLevelName(msg),
			Spec: tm,
		})
	}
}

func extractTopLevelName(msg proto.Message) string {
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
	default:
		r := msg.ProtoReflect()
		if fd := r.Descriptor().Fields().ByName("name"); fd != nil && fd.Kind() == protoreflect.StringKind {
			return r.Get(fd).String()
		}
		return ""
	}
}

// unpackRegisteredAny attempts to resolve and unmarshal a google.protobuf.Any
// using l.reg. Returns:
//   - (msg, true, true): registered and successfully unmarshaled
//   - (nil, true, false): registered, but wire bytes were corrupt (E4008 emitted)
//   - (nil, false, false): not registered in SchemaRegistry
func (l *liftContext) unpackRegisteredAny(a *anypb.Any, protoPath string) (proto.Message, bool, bool) {
	if a == nil || a.GetTypeUrl() == "" {
		return nil, false, false
	}
	mt, ok := l.reg.FindMessageByURL(a.GetTypeUrl())
	if !ok {
		return nil, false, false
	}
	msg := mt.New().Interface()
	if err := proto.Unmarshal(a.GetValue(), msg); err != nil {
		l.addError(
			CodeCorruptRegisteredAny,
			protoPath,
			"verify the serialized google.protobuf.Any wire bytes match its declared @type",
			"failed to unmarshal registered Any %q: %v",
			a.GetTypeUrl(), err,
		)
		return nil, true, false
	}
	return msg, true, true
}

// liftAnyExtension lifts a google.protobuf.Any into either a Tier-2 *ir.TypedMessage
// (for registered types, including xds.type.v3.TypedStruct and udpa.type.v1.TypedStruct)
// or a Tier-3 *ir.RawExtension (EncodingJSON via overlayIndex + W4003, or
// EncodingWireBytes via any_raw + W4004).
func (l *liftContext) liftAnyExtension(a *anypb.Any, protoPath string) (*ir.TypedMessage, *ir.RawExtension) {
	if a == nil {
		return nil, nil
	}

	// 1. Check overlayIndex FIRST for unregistered JSON Any payloads.
	if ov, ok := l.overlays.lookupAndConsume(protoPath); ok {
		fields, err := decodeOverlayJSON(ov.RawJSON)
		if err != nil {
			l.addError(CodeWireDecodeFailed, protoPath, "", "failed to decode unregistered Any JSON overlay for %q: %v", ov.TypeURL, err)
			return nil, nil
		}
		typeURL := preserveRawTypeURL(ov.TypeURL, l.reg)
		l.stats.Tier3Nodes++
		l.addWarning(
			CodeUnregisteredJSONAny,
			protoPath,
			"supply --descriptor-set for Tier-2 schema-driven lifting of this extension",
			"unregistered JSON google.protobuf.Any %q preserved via Tier-3 any escape hatch",
			typeURL,
		)
		return nil, &ir.RawExtension{
			TypeURL:    typeURL,
			Encoding:   ir.EncodingJSON,
			JSONFields: fields,
		}
	}

	// 2. Check SchemaRegistry for registered types (including TypedStruct v3 & v1).
	if msg, registered, ok := l.unpackRegisteredAny(a, protoPath); registered {
		if !ok {
			return nil, nil
		}
		tm := l.liftTypedMessage(msg.ProtoReflect(), a.GetTypeUrl(), protoPath)
		return tm, nil
	}

	// 3. Unregistered binary Any -> Tier-3 any_raw (W4004).
	typeURL := preserveRawTypeURL(a.GetTypeUrl(), l.reg)
	if typeURL == "" || typeURL == defaultTypeURLPrefix {
		typeURL = a.GetTypeUrl()
	}
	rawBytes := make([]byte, len(a.GetValue()))
	copy(rawBytes, a.GetValue())
	l.stats.Tier3Nodes++
	l.addWarning(
		CodeUnregisteredRawAny,
		protoPath,
		"supply --descriptor-set to lift this binary extension to Tier-2 or re-serialize it to JSON/YAML",
		"unregistered binary google.protobuf.Any %q preserved via Tier-3 any_raw escape hatch",
		typeURL,
	)
	return nil, &ir.RawExtension{
		TypeURL:  typeURL,
		Encoding: ir.EncodingWireBytes,
		RawBytes: rawBytes,
	}
}

// decodeOverlayJSON decodes an UnregisteredAnyOverlay.RawJSON object into sorted
// []ir.FieldEntry using json.Decoder.UseNumber() so int64 and uint64 > 2^53 never
// lose lexical precision to float64.
func decodeOverlayJSON(raw json.RawMessage) ([]ir.FieldEntry, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	val, err := decodeJSONValueToIR(dec)
	if err != nil {
		return nil, err
	}
	if tok, err := dec.Token(); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("unexpected trailing JSON token %v", tok)
	}
	obj, ok := val.(*ir.ObjectValue)
	if !ok {
		return nil, fmt.Errorf("expected JSON object for Any overlay, got %T", val)
	}
	return obj.Entries, nil
}

func decodeJSONValueToIR(dec *json.Decoder) (ir.Value, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return decodeJSONTokenToIR(dec, tok)
}

func decodeJSONTokenToIR(dec *json.Decoder, tok json.Token) (ir.Value, error) {
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			var entries []ir.FieldEntry
			for dec.More() {
				ktok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := ktok.(string)
				if !ok {
					return nil, fmt.Errorf("expected string key in JSON object, got %T", ktok)
				}
				val, err := decodeJSONValueToIR(dec)
				if err != nil {
					return nil, err
				}
				entries = append(entries, ir.FieldEntry{Name: key, Value: val})
			}
			// Consume closing '}'.
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			sortFieldEntries(entries)
			return &ir.ObjectValue{Entries: entries}, nil

		case '[':
			var elems []ir.Value
			for dec.More() {
				el, err := decodeJSONValueToIR(dec)
				if err != nil {
					return nil, err
				}
				elems = append(elems, el)
			}
			// Consume closing ']'.
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return &ir.ListValue{Elements: elems}, nil

		default:
			return nil, fmt.Errorf("unexpected JSON delimiter %q", v)
		}

	case string:
		return &ir.StringValue{Val: v}, nil
	case bool:
		return &ir.BoolValue{Val: v}, nil
	case nil:
		return &ir.NullValue{}, nil
	case json.Number:
		return parseJSONNumberToIR(v.String())
	case float64:
		return &ir.FloatValue{Val: v}, nil
	default:
		return nil, fmt.Errorf("unsupported JSON token type %T", tok)
	}
}

func parseJSONNumberToIR(s string) (ir.Value, error) {
	if !strings.ContainsAny(s, ".eE") {
		if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
			return &ir.IntValue{Val: iv}, nil
		}
		if uv, err := strconv.ParseUint(s, 10, 64); err == nil {
			return &ir.UintValue{Val: uv}, nil
		}
	}
	fv, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid JSON number %q: %w", s, err)
	}
	return &ir.FloatValue{Val: fv}, nil
}

// isMessageEmpty reports whether msg has zero populated known fields and zero unknown wire bytes.
func isMessageEmpty(msg protoreflect.Message) bool {
	if len(msg.GetUnknown()) > 0 {
		return false
	}
	populated := false
	msg.Range(func(_ protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		populated = true
		return false
	})
	return !populated
}

// enumValueNameOrOpen returns either the canonical proto enum value name or
// "enum(<n>)" for unknown open proto3 enum values.
func enumValueNameOrOpen(ed protoreflect.EnumDescriptor, num protoreflect.EnumNumber) (string, bool) {
	if ed != nil {
		if ev := ed.Values().ByNumber(num); ev != nil {
			return string(ev.Name()), true
		}
	}
	return fmt.Sprintf("enum(%d)", num), false
}
