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
			var prov *provenanceTable
			if i < len(emitRes.provenances) {
				prov = emitRes.provenances[i]
			}
			overlayPaths := make(map[string]bool, len(env.UnregisteredAnys))
			for _, ov := range env.UnregisteredAnys {
				overlayPaths[ov.ProtoPath] = true
			}
			validateMessageEnvelope(env.Message, prov, overlayPaths, seenDynamicSkip, opts.Registry, dc)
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
	if dc.hasErrors() || (opts.Strict && diag.HasWarnings(dc.diags)) {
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

func validateMessageEnvelope(
	root proto.Message,
	prov *provenanceTable,
	overlayPaths map[string]bool,
	seenDynamicSkip map[string]bool,
	reg *schema.SchemaRegistry,
	dc *diagCollector,
) {
	if root == nil {
		return
	}
	schema.WalkProtoMessages(root.ProtoReflect(), "", schema.WalkProtoOptions{
		Reg:          reg,
		SkipAnyPaths: overlayPaths,
		MaxAnyDepth:  maxValidateAnyDepth,
		OnAnyError: func(path, typeURL string, err error) {
			dc.errf(
				CodeValidationFailed,
				prov.Lookup(path),
				path,
				"",
				"failed to unpack registered Any %q for validation: %v",
				typeURL, err,
			)
		},
	}, func(m protoreflect.Message, path string, isBoundary bool) bool {
		if !isBoundary {
			return true
		}
		msg := m.Interface()
		md := m.Descriptor()
		if _, isDyn := msg.(*dynamicpb.Message); isDyn {
			typeURL := "type.googleapis.com/" + string(md.FullName())
			if !seenDynamicSkip[typeURL] {
				seenDynamicSkip[typeURL] = true
				dc.infof(
					CodeInfoDynamicPGVSkip,
					prov.Lookup(path),
					path,
					"use --validate-envoy for full Envoy validation",
					"static PGV validation skipped for dynamically loaded type %s; use --validate-envoy for full Envoy validation",
					typeURL,
				)
			}
			return true
		}
		var valErr error
		if va, ok := msg.(pgvValidateAller); ok {
			valErr = va.ValidateAll()
		} else if v, ok := msg.(pgvValidater); ok {
			valErr = v.Validate()
		}
		if valErr != nil {
			collectPGVErrors(valErr, md, path, prov, dc)
		}
		return true
	})
}

func collectPGVErrors(err error, md protoreflect.MessageDescriptor, pathPrefix string, prov *provenanceTable, dc *diagCollector) {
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
