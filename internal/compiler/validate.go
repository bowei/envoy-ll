package compiler

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"
)

const maxValidateAnyDepth = 32

type pgvValidateAller interface {
	ValidateAll() error
}

type pgvValidater interface {
	Validate() error
}

type pgvMultiError interface {
	AllErrors() []error
}

type pgvValidationError interface {
	error
	Field() string
	Reason() string
	Cause() error
	Key() bool
	ErrorName() string
}

func runValidateAndEncode(ctx context.Context, res *CompileResult, emitRes *emitResult, opts CompileOptions, dc *diagCollector) {
	// 1. Always canonicalize UnregisteredAnys order on every envelope (even when SkipEncode is true).
	for _, env := range res.Envelopes {
		if env == nil || len(env.UnregisteredAnys) <= 1 {
			continue
		}
		sort.SliceStable(env.UnregisteredAnys, func(i, j int) bool {
			return env.UnregisteredAnys[i].ProtoPath < env.UnregisteredAnys[j].ProtoPath
		})
	}

	// 2. Static validation (PGV ValidateAll() recursively + dynamicpb I3001).
	if opts.ValidateProto {
		seenDynamicSkip := make(map[string]bool)
		for i, env := range res.Envelopes {
			if err := ctx.Err(); err != nil {
				return
			}
			if env == nil || env.Message == nil {
				continue
			}
			var prov *ProvenanceTable
			if i < len(emitRes.provenances) {
				prov = emitRes.provenances[i]
			}
			overlayPaths := make(map[string]bool, len(env.UnregisteredAnys))
			for _, ov := range env.UnregisteredAnys {
				overlayPaths[ov.ProtoPath] = true
			}
			validateMessageRecursive(env.Message, "", prov, overlayPaths, seenDynamicSkip, opts.Registry, dc, 0)
		}
	}

	// 3. SkipEncode short-circuit: leave Output nil and bypass JSON/YAML E3012 guard and EncodeWire.
	if opts.SkipEncode {
		res.Output = nil
		return
	}

	// 4. Reject unregistered any_raw payloads when serializing to JSON/YAML wire formats (E3012).
	for _, rawRef := range emitRes.unregisteredRawAnys {
		dc.errf(
			CodeAnyRawWireEncode,
			rawRef.span,
			rawRef.protoPath,
			"provide --descriptor-set defining this type, or set CompileOptions.SkipEncode to inspect CompileResult.Envelopes directly",
			"cannot serialize unregistered any_raw %q to %s",
			rawRef.typeURL, opts.Format,
		)
	}

	// Suppress wire encoding if any error exists (or any warning under Strict mode).
	if dc.hasErrors() || (opts.Strict && hasWarnings(dc.diags)) {
		res.Output = nil
		return
	}

	if err := ctx.Err(); err != nil {
		return
	}

	// 5. Deterministic wire serialization via Component 2 (schema.EncodeWire).
	out, err := schema.EncodeWire(res.Envelopes, opts.Format, opts.Registry)
	if err != nil {
		dc.errf(CodeEncodeFailed, diag.Span{}, "", "", "wire encoding failed: %v", err)
		res.Output = nil
		return
	}
	res.Output = out
}

func hasWarnings(diags []diag.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == diag.SeverityWarning {
			return true
		}
	}
	return false
}

func validateMessageRecursive(
	msg proto.Message,
	pathPrefix string,
	prov *ProvenanceTable,
	overlayPaths map[string]bool,
	seenDynamicSkip map[string]bool,
	reg *schema.SchemaRegistry,
	dc *diagCollector,
	anyDepth int,
) {
	if msg == nil || anyDepth > maxValidateAnyDepth {
		return
	}
	rm := msg.ProtoReflect()
	if !rm.IsValid() {
		return
	}
	md := rm.Descriptor()

	// Check dynamicpb.Message (no generated PGV ValidateAll method).
	if _, isDyn := msg.(*dynamicpb.Message); isDyn {
		typeURL := "type.googleapis.com/" + string(md.FullName())
		if !seenDynamicSkip[typeURL] {
			seenDynamicSkip[typeURL] = true
			dc.infof(
				CodeInfoDynamicPGVSkip,
				prov.Lookup(pathPrefix),
				pathPrefix,
				"use --validate-envoy for full Envoy validation",
				"static PGV validation skipped for dynamically loaded type %s; use --validate-envoy for full Envoy validation",
				typeURL,
			)
		}
	} else {
		var valErr error
		if va, ok := msg.(pgvValidateAller); ok {
			valErr = va.ValidateAll()
		} else if v, ok := msg.(pgvValidater); ok {
			valErr = v.Validate()
		}
		if valErr != nil {
			collectPGVErrors(valErr, md, pathPrefix, prov, dc)
		}
	}

	// Recursively walk populated fields to unpack and validate registered google.protobuf.Any payloads.
	walkAnysForValidation(rm, pathPrefix, prov, overlayPaths, seenDynamicSkip, reg, dc, anyDepth)
}

func walkAnysForValidation(
	rm protoreflect.Message,
	pathPrefix string,
	prov *ProvenanceTable,
	overlayPaths map[string]bool,
	seenDynamicSkip map[string]bool,
	reg *schema.SchemaRegistry,
	dc *diagCollector,
	anyDepth int,
) {
	if !rm.IsValid() || anyDepth > maxValidateAnyDepth {
		return
	}
	md := rm.Descriptor()
	fullName := md.FullName()
	if fullName == "google.protobuf.Struct" || fullName == "google.protobuf.Value" || fullName == "google.protobuf.ListValue" {
		return
	}

	if fullName == "google.protobuf.Any" {
		if overlayPaths[pathPrefix] {
			// Intentionally placeholder Any{TypeUrl, Value: nil} for Tier-3 any overlay.
			return
		}
		typeURL, valBytes := readAnyFields(rm)
		if typeURL == "" {
			return
		}
		mt, ok := reg.FindMessageByURL(typeURL)
		if !ok {
			// Unregistered any_raw; no descriptor to validate against.
			return
		}
		inner := mt.New().Interface()
		if len(valBytes) > 0 {
			if err := proto.Unmarshal(valBytes, inner); err != nil {
				dc.errf(
					CodeValidationFailed,
					prov.Lookup(pathPrefix),
					pathPrefix,
					"",
					"failed to unpack registered Any %q for validation: %v",
					typeURL, err,
				)
				return
			}
		}
		validateMessageRecursive(inner, pathPrefix, prov, overlayPaths, seenDynamicSkip, reg, dc, anyDepth+1)
		return
	}

	// Sort populated fields deterministically by field name for reproducible diagnostic order.
	var populated []protoreflect.FieldDescriptor
	rm.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if fd.Kind() == protoreflect.MessageKind || fd.IsMap() {
			populated = append(populated, fd)
		}
		return true
	})
	sort.Slice(populated, func(i, j int) bool {
		return string(populated[i].Name()) < string(populated[j].Name())
	})

	for _, fd := range populated {
		v := rm.Get(fd)
		childPath := joinProtoPath(pathPrefix, string(fd.Name()))
		switch {
		case fd.IsMap():
			if fd.MapValue().Kind() != protoreflect.MessageKind {
				continue
			}
			keyKind := fd.MapKey().Kind()
			type mapEntry struct {
				keyStr string
				msg    protoreflect.Message
			}
			var entries []mapEntry
			v.Map().Range(func(mk protoreflect.MapKey, mv protoreflect.Value) bool {
				entries = append(entries, mapEntry{keyStr: mk.String(), msg: mv.Message()})
				return true
			})
			sort.Slice(entries, func(i, j int) bool {
				return entries[i].keyStr < entries[j].keyStr
			})
			for _, ent := range entries {
				elemPath := joinProtoMapKey(childPath, keyKind, ent.keyStr)
				walkAnysForValidation(ent.msg, elemPath, prov, overlayPaths, seenDynamicSkip, reg, dc, anyDepth)
			}

		case fd.IsList():
			if fd.Kind() != protoreflect.MessageKind {
				continue
			}
			list := v.List()
			for i := 0; i < list.Len(); i++ {
				elemPath := joinProtoIndex(childPath, i)
				walkAnysForValidation(list.Get(i).Message(), elemPath, prov, overlayPaths, seenDynamicSkip, reg, dc, anyDepth)
			}

		case fd.Kind() == protoreflect.MessageKind:
			walkAnysForValidation(v.Message(), childPath, prov, overlayPaths, seenDynamicSkip, reg, dc, anyDepth)
		}
	}
}

func readAnyFields(rm protoreflect.Message) (string, []byte) {
	if a, ok := rm.Interface().(*anypb.Any); ok {
		return a.GetTypeUrl(), a.GetValue()
	}
	fields := rm.Descriptor().Fields()
	var typeURL string
	var val []byte
	if fd := fields.ByName("type_url"); fd != nil && rm.Has(fd) {
		typeURL = rm.Get(fd).String()
	}
	if fd := fields.ByName("value"); fd != nil && rm.Has(fd) {
		val = rm.Get(fd).Bytes()
	}
	return typeURL, val
}

func collectPGVErrors(err error, md protoreflect.MessageDescriptor, pathPrefix string, prov *ProvenanceTable, dc *diagCollector) {
	if err == nil {
		return
	}
	if me, ok := err.(pgvMultiError); ok {
		for _, sub := range me.AllErrors() {
			collectPGVErrors(sub, md, pathPrefix, prov, dc)
		}
		return
	}
	if ve, ok := err.(pgvValidationError); ok {
		seg, childMD := resolvePGVFieldSegment(md, ve.Field())
		nextPath := joinProtoPath(pathPrefix, seg)
		if cause := ve.Cause(); cause != nil {
			collectPGVErrors(cause, childMD, nextPath, prov, dc)
			return
		}
		reason := ve.Reason()
		if reason == "" {
			reason = ve.Error()
		}
		msg := fmt.Sprintf("xDS validation error on %s: %s", nextPath, reason)
		if nextPath == "" {
			msg = fmt.Sprintf("xDS validation error: %s", reason)
		}
		dc.errf(
			CodeValidationFailed,
			prov.Lookup(nextPath),
			nextPath,
			"check Envoy v3 field constraints",
			"%s",
			msg,
		)
		return
	}

	// Fallback for non-structured validation error.
	dc.errf(
		CodeValidationFailed,
		prov.Lookup(pathPrefix),
		pathPrefix,
		"",
		"xDS validation error: %v",
		err,
	)
}

func resolvePGVFieldSegment(md protoreflect.MessageDescriptor, rawField string) (string, protoreflect.MessageDescriptor) {
	if rawField == "" {
		return "", md
	}
	base := rawField
	suffix := ""
	if idx := strings.IndexByte(rawField, '['); idx >= 0 {
		base = rawField[:idx]
		suffix = rawField[idx:]
	}

	if md != nil {
		normTarget := normalizeFieldMatchKey(base)
		fields := md.Fields()
		for i := 0; i < fields.Len(); i++ {
			fd := fields.Get(i)
			if string(fd.Name()) == base || fd.JSONName() == base || normalizeFieldMatchKey(string(fd.Name())) == normTarget {
				var childMD protoreflect.MessageDescriptor
				if fd.IsMap() && fd.MapValue().Kind() == protoreflect.MessageKind {
					childMD = fd.MapValue().Message()
				} else if fd.Kind() == protoreflect.MessageKind {
					childMD = fd.Message()
				}
				return string(fd.Name()) + suffix, childMD
			}
		}
		oneofs := md.Oneofs()
		for i := 0; i < oneofs.Len(); i++ {
			oo := oneofs.Get(i)
			if string(oo.Name()) == base || normalizeFieldMatchKey(string(oo.Name())) == normTarget {
				return string(oo.Name()) + suffix, md
			}
		}
	}

	return camelToSnake(base) + suffix, nil
}

func normalizeFieldMatchKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' {
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

func camelToSnake(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if i > 0 && s[i-1] != '_' {
				b.WriteByte('_')
			}
			b.WriteByte(c + ('a' - 'A'))
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}
