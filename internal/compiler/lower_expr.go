package compiler

import (
	"encoding/base64"
	"math"
	"net"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	minProtoDurationSec int64 = -315576000000
	maxProtoDurationSec int64 = 315576000000
	maxProtoFieldNum    int64 = (1 << 29) - 1 // 536870911
)

// lowerValue converts any syntax.Expr into an ir.Value.
func (l *lowerer) lowerValue(expr syntax.Expr) ir.Value {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *syntax.BadExpr:
		return nil

	case *syntax.LiteralExpr:
		switch e.Kind {
		case syntax.LiteralString:
			return &ir.StringValue{Val: e.StrVal, Span: e.Span}
		case syntax.LiteralBool:
			return &ir.BoolValue{Val: e.BoolVal, Span: e.Span}
		case syntax.LiteralNull:
			return &ir.NullValue{Span: e.Span}
		case syntax.LiteralFloat:
			return &ir.FloatValue{Val: e.FloatVal, Span: e.Span}
		case syntax.LiteralInt:
			if v, err := e.Int64Value(); err == nil {
				return &ir.IntValue{Val: v, Span: e.Span}
			}
			if u, err := e.Uint64Value(); err == nil {
				return &ir.UintValue{Val: u, Span: e.Span}
			}
			l.diags.errf(
				CodeRangeOverflow,
				e.Span,
				"",
				"integer literal must fit within signed int64 or unsigned uint64",
				"integer literal %q overflows 64-bit integer range",
				e.Token.Raw,
			)
			return nil
		default:
			l.diags.errf(CodeTypeMismatch, e.Span, "", "", "unsupported literal kind %s", e.Kind)
			return nil
		}

	case *syntax.ConcatStringExpr:
		return &ir.StringValue{Val: e.Value, Span: e.Span}

	case *syntax.IdentExpr:
		return &ir.EnumValue{Name: e.Token.Raw, Span: e.Span}

	case *syntax.DurationExpr:
		sec, nanos := e.Seconds, e.Nanos
		if sec == 0 && nanos == 0 && e.Token.Raw != "" && e.Token.Raw != "0s" {
			dv, err := ir.ParseDurationLiteral(e.Token.Raw)
			if err != nil {
				l.diags.errf(CodeRangeOverflow, e.Span, "", "", "invalid duration literal %q: %v", e.Token.Raw, err)
				return nil
			}
			sec, nanos = dv.Seconds, dv.Nanos
		}
		if sec < minProtoDurationSec || sec > maxProtoDurationSec || nanos < -999999999 || nanos > 999999999 || (sec > 0 && nanos < 0) || (sec < 0 && nanos > 0) {
			l.diags.errf(CodeRangeOverflow, e.Span, "", "", "duration %q exceeds google.protobuf.Duration bounds", e.Token.Raw)
			return nil
		}
		return &ir.DurationValue{Seconds: sec, Nanos: nanos, Span: e.Span}

	case *syntax.ByteSizeExpr:
		b := e.Bytes
		raw := e.Token.Raw
		if b == 0 && raw != "" && raw[0] != '0' {
			parsed, err := schema.ParseByteSizeLiteral(raw)
			if err != nil {
				l.diags.errf(CodeRangeOverflow, e.Span, "", "", "invalid byte-size literal %q: %v", raw, err)
				return nil
			}
			b = parsed
		}
		return &ir.ByteSizeValue{Bytes: b, Raw: raw, Span: e.Span}

	case *syntax.ListExpr:
		elems := make([]ir.Value, 0, len(e.Elements))
		for _, el := range e.Elements {
			v := l.lowerValue(el)
			if v != nil {
				elems = append(elems, v)
			}
		}
		return &ir.ListValue{Elements: elems, Span: e.Span}

	case *syntax.ObjectExpr:
		entries := make([]ir.FieldEntry, 0, len(e.Entries))
		for i := range e.Entries {
			ent := &e.Entries[i]
			val := l.lowerValue(ent.Value)
			if val != nil {
				fe := expandDottedEntry(ent.Key, ent.KeyName(), val, ent.Span)
				l.mergeFieldEntry(&entries, fe, "object literal")
			}
		}
		return &ir.ObjectValue{Entries: entries, Span: e.Span}

	case *syntax.CallExpr:
		return l.lowerCallValue(e)

	case *syntax.InlineBlockExpr:
		return l.lowerInlineBlockValue(e)

	default:
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "unsupported expression node %T", expr)
		return nil
	}
}

func (l *lowerer) lowerCallValue(c *syntax.CallExpr) ir.Value {
	callee := c.Callee.Raw
	switch callee {
	case "file", "inline", "inline_bytes", "env":
		ds := l.lowerDataSourceCall(c)
		if ds == nil {
			return nil
		}
		return &ir.DataSourceValue{Source: ds, Span: c.Span}

	case "sds":
		if len(c.Args) < 1 || len(c.Args) > 2 {
			l.diags.errf(CodeTypeMismatch, c.Span, "", "use sds(\"<secret_name>\") or sds(\"<secret_name>\", typed \"envoy.config.core.v3.ConfigSource\" { ... })", "sds() expects 1 or 2 arguments, got %d", len(c.Args))
			return nil
		}
		name, ok := l.expectString(c.Args[0], "sds()")
		if !ok {
			return nil
		}
		ref := &ir.SDSRefValue{Name: name, Span: c.Span}
		if len(c.Args) == 2 {
			ib, ok := c.Args[1].(*syntax.InlineBlockExpr)
			if !ok || ib.Type.Raw != "typed" {
				l.diags.errf(CodeTypeMismatch, c.Args[1].NodeSpan(), "", "pass typed \"envoy.config.core.v3.ConfigSource\" { ... } as the second argument", "sds() second argument must be a typed block")
				return nil
			}
			v := l.lowerInlineBlockValue(ib)
			tmv, ok := v.(*ir.TypedMessageValue)
			if !ok || tmv == nil || tmv.Message == nil {
				return nil
			}
			ref.SDSConfig = tmv.Message
		}
		return ref

	case "enum":
		if len(c.Args) != 1 {
			l.diags.errf(CodeTypeMismatch, c.Span, "", "use enum(<int32>)", "enum() expects 1 integer argument, got %d", len(c.Args))
			return nil
		}
		lit, ok := c.Args[0].(*syntax.LiteralExpr)
		if !ok || lit.Kind != syntax.LiteralInt {
			l.diags.errf(CodeTypeMismatch, c.Args[0].NodeSpan(), "", "pass an integer enum number, e.g. enum(99)", "enum() argument must be an integer")
			return nil
		}
		v, err := lit.Int64Value()
		if err != nil || v < math.MinInt32 || v > math.MaxInt32 {
			l.diags.errf(CodeRangeOverflow, lit.Span, "", "", "enum() value %q overflows int32", lit.Token.Raw)
			return nil
		}
		return &ir.EnumValue{Number: int32(v), IsExplicitNumber: true, Span: c.Span}

	default:
		l.diags.errf(
			CodeUnknownConstruct,
			c.Span,
			"",
			"supported constructors: file, inline, inline_bytes, env, sds, enum",
			"unknown constructor call %q",
			callee,
		)
		return nil
	}
}

func (l *lowerer) lowerInlineBlockValue(blk *syntax.InlineBlockExpr) ir.Value {
	switch blk.Type.Raw {
	case "typed":
		if !l.expectInlineTypeLabels(blk, 1, 1) {
			return nil
		}
		typeURL, ok := l.resolveTypeLabel(blk.Labels[0])
		if !ok {
			_ = l.lowerTypedItems("", blk.Items, blk.Span)
			return nil
		}
		tm := l.lowerTypedItems(typeURL, blk.Items, blk.Span)
		return &ir.TypedMessageValue{Message: tm, Span: blk.Span}

	case "any":
		if !l.expectInlineTypeLabels(blk, 1, 1) {
			return nil
		}
		typeURL, ok := l.resolveTypeLabel(blk.Labels[0])
		if !ok {
			_ = l.lowerAnyItems("", blk.Items, blk.Span)
			return nil
		}
		ext := l.lowerAnyItems(typeURL, blk.Items, blk.Span)
		return &ir.RawExtensionValue{Extension: ext, Span: blk.Span}

	case "any_raw":
		if !l.expectInlineTypeLabels(blk, 1, 1) {
			return nil
		}
		typeURL, ok := l.resolveTypeLabel(blk.Labels[0])
		if !ok {
			_ = l.lowerAnyRawItems("", blk.Items, blk.Span)
			return nil
		}
		ext := l.lowerAnyRawItems(typeURL, blk.Items, blk.Span)
		return &ir.RawExtensionValue{Extension: ext, Span: blk.Span}

	case "unknown_fields":
		l.diags.errf(
			CodeTypeMismatch,
			blk.Span,
			"",
			"place unknown_fields { ... } as a child block inside a message block rather than as a standalone value",
			"unknown_fields {} cannot be used in scalar or list value position",
		)
		return nil

	default:
		l.diags.errf(
			CodeUnknownConstruct,
			blk.Span,
			"",
			"supported inline block expressions: typed, any, any_raw",
			"unsupported inline block expression %q",
			blk.Type.Raw,
		)
		return nil
	}
}

// expandDottedSegments wraps val into nested *ir.ObjectValue entries for a
// multi-segment dotted identifier path (e.g., ["a", "b", "c"] -> a: {b: {c: val}}).
func expandDottedSegments(segs []string, val ir.Value, span diag.Span) ir.FieldEntry {
	cur := val
	for i := len(segs) - 1; i >= 1; i-- {
		cur = &ir.ObjectValue{
			Entries: []ir.FieldEntry{{
				Name:  segs[i],
				Value: cur,
				Span:  span,
			}},
			Span: span,
		}
	}
	return ir.FieldEntry{
		Name:  segs[0],
		Value: cur,
		Span:  span,
	}
}

func expandDottedEntry(keyTok syntax.Token, keyName string, val ir.Value, span diag.Span) ir.FieldEntry {
	if segs, ok := syntax.DottedKeySegments(keyTok); ok {
		return expandDottedSegments(segs, val, span)
	}
	return ir.FieldEntry{Name: keyName, Value: val, Span: span}
}

func expandDottedAttr(it *syntax.Attribute, val ir.Value) ir.FieldEntry {
	return expandDottedEntry(it.Key, it.KeyName(), val, it.Span)
}

// mergeFieldEntry inserts entry into *entries preserving source order. When an
// entry with the same Name already exists and both values are *ir.ObjectValue
// (with non-empty incoming entries), it recursively merges child entries.
// Duplicate leaf keys or leaf-vs-object conflicts emit CodeUnknownConstruct (E3005).
func (l *lowerer) mergeFieldEntry(entries *[]ir.FieldEntry, entry ir.FieldEntry, context string) {
	for i := range *entries {
		existing := &(*entries)[i]
		if existing.Name != entry.Name {
			continue
		}
		existingObj, ok1 := existing.Value.(*ir.ObjectValue)
		newObj, ok2 := entry.Value.(*ir.ObjectValue)
		if ok1 && ok2 && len(newObj.Entries) > 0 {
			for _, child := range newObj.Entries {
				l.mergeFieldEntry(&existingObj.Entries, child, context)
			}
			return
		}
		l.diags.errf(
			CodeUnknownConstruct,
			entry.Span,
			"",
			"previous assignment at "+formatSpanLocation(existing.Span),
			"duplicate or conflicting field %q in %s",
			entry.Name, context,
		)
		return
	}
	*entries = append(*entries, entry)
}

// --- Typed / Any / AnyRaw / Raw / UnknownFields lowering ---

func (l *lowerer) lowerTypedBlock(blk *syntax.Block) *ir.TypedMessage {
	if !l.expectTypeLabels(blk, 1, 1) {
		return nil
	}
	typeURL, ok := l.resolveTypeLabel(blk.Labels[0])
	if !ok {
		_ = l.lowerTypedItems("", blk.Items, blk.Span)
		return nil
	}
	return l.lowerTypedItems(typeURL, blk.Items, blk.Span)
}

func (l *lowerer) lowerTypedItems(typeURL string, items []syntax.Item, span diag.Span) *ir.TypedMessage {
	tm := &ir.TypedMessage{
		TypeURL: typeURL,
		Span:    span,
	}
	ctxName := "typed " + strconv.Quote(typeURL) + " block"
	for _, item := range items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			key := it.KeyName()
			if it.Key.Kind != syntax.TokenQualifiedIdent {
				if ib, ok := it.Value.(*syntax.InlineBlockExpr); ok && ib.Type.Raw == "unknown_fields" && key == "unknown_fields" {
					if l.expectInlineLabels(ib, 0, 0) {
						l.lowerUnknownFieldsItems(ib.Items, &tm.Passthrough)
					}
					continue
				}
			}
			v := l.lowerValue(it.Value)
			if v != nil {
				fe := expandDottedAttr(it, v)
				l.mergeFieldEntry(&tm.Fields, fe, ctxName)
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				if l.expectLabels(it, 0, 0) {
					l.lowerRawItems(it.Items, &tm.Passthrough)
				}
			case "unknown_fields":
				if l.expectLabels(it, 0, 0) {
					l.lowerUnknownFieldsItems(it.Items, &tm.Passthrough)
				}
			default:
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				ov := l.lowerBlockAsObjectValue(it)
				tm.Fields = append(tm.Fields, ir.FieldEntry{
					Name:  it.Type.Raw,
					Value: ov,
					Span:  it.Span,
				})
			}
		}
	}
	return tm
}

func (l *lowerer) lowerBlockAsObjectValue(blk *syntax.Block) *ir.ObjectValue {
	ov := &ir.ObjectValue{Span: blk.Span}
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			v := l.lowerValue(it.Value)
			if v != nil {
				fe := expandDottedAttr(it, v)
				l.mergeFieldEntry(&ov.Entries, fe, blk.Type.Raw+" block")
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "typed":
				if l.expectTypeLabels(it, 1, 1) {
					if typeURL, ok := l.resolveTypeLabel(it.Labels[0]); ok {
						tm := l.lowerTypedItems(typeURL, it.Items, it.Span)
						ov.Entries = append(ov.Entries, ir.FieldEntry{
							Name:  it.Type.Raw,
							Value: &ir.TypedMessageValue{Message: tm, Span: it.Span},
							Span:  it.Span,
						})
					} else {
						_ = l.lowerTypedItems("", it.Items, it.Span)
					}
				}
			case "any":
				if l.expectTypeLabels(it, 1, 1) {
					if typeURL, ok := l.resolveTypeLabel(it.Labels[0]); ok {
						ext := l.lowerAnyItems(typeURL, it.Items, it.Span)
						ov.Entries = append(ov.Entries, ir.FieldEntry{
							Name:  it.Type.Raw,
							Value: &ir.RawExtensionValue{Extension: ext, Span: it.Span},
							Span:  it.Span,
						})
					} else {
						_ = l.lowerAnyItems("", it.Items, it.Span)
					}
				}
			case "any_raw":
				if l.expectTypeLabels(it, 1, 1) {
					if typeURL, ok := l.resolveTypeLabel(it.Labels[0]); ok {
						ext := l.lowerAnyRawItems(typeURL, it.Items, it.Span)
						ov.Entries = append(ov.Entries, ir.FieldEntry{
							Name:  it.Type.Raw,
							Value: &ir.RawExtensionValue{Extension: ext, Span: it.Span},
							Span:  it.Span,
						})
					} else {
						_ = l.lowerAnyRawItems("", it.Items, it.Span)
					}
				}
			default:
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				child := l.lowerBlockAsObjectValue(it)
				ov.Entries = append(ov.Entries, ir.FieldEntry{
					Name:  it.Type.Raw,
					Value: child,
					Span:  it.Span,
				})
			}
		}
	}
	return ov
}

func (l *lowerer) lowerAnyBlock(blk *syntax.Block) *ir.RawExtension {
	if !l.expectTypeLabels(blk, 1, 1) {
		return nil
	}
	typeURL, ok := l.resolveTypeLabel(blk.Labels[0])
	if !ok {
		_ = l.lowerAnyItems("", blk.Items, blk.Span)
		return nil
	}
	return l.lowerAnyItems(typeURL, blk.Items, blk.Span)
}

func (l *lowerer) lowerAnyItems(typeURL string, items []syntax.Item, span diag.Span) *ir.RawExtension {
	ext := &ir.RawExtension{
		TypeURL:  typeURL,
		Encoding: ir.EncodingJSON,
		Span:     span,
	}
	ctxName := "any " + strconv.Quote(typeURL) + " block"
	for _, item := range items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			v := l.lowerValue(it.Value)
			if v != nil {
				fe := expandDottedAttr(it, v)
				l.mergeFieldEntry(&ext.JSONFields, fe, ctxName)
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			if !l.expectLabels(it, 0, 0) {
				continue
			}
			child := l.lowerBlockAsObjectValue(it)
			ext.JSONFields = append(ext.JSONFields, ir.FieldEntry{
				Name:  it.Type.Raw,
				Value: child,
				Span:  it.Span,
			})
		}
	}
	return ext
}

func (l *lowerer) lowerAnyRawBlock(blk *syntax.Block) *ir.RawExtension {
	if !l.expectTypeLabels(blk, 1, 1) {
		return nil
	}
	typeURL, ok := l.resolveTypeLabel(blk.Labels[0])
	if !ok {
		_ = l.lowerAnyRawItems("", blk.Items, blk.Span)
		return nil
	}
	return l.lowerAnyRawItems(typeURL, blk.Items, blk.Span)
}

func (l *lowerer) lowerAnyRawItems(typeURL string, items []syntax.Item, span diag.Span) *ir.RawExtension {
	ext := &ir.RawExtension{
		TypeURL:  typeURL,
		Encoding: ir.EncodingWireBytes,
		Span:     span,
	}
	seenVal := false
	for _, item := range items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			key := it.KeyName()
			if key != "value_base64" {
				l.diags.errf(
					CodeUnknownConstruct,
					it.Span,
					"",
					"any_raw blocks only accept value_base64 = \"<base64>\"",
					"unknown attribute %q in any_raw block",
					key,
				)
				continue
			}
			if seenVal {
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate value_base64 attribute in any_raw block")
				continue
			}
			seenVal = true
			b64, ok := l.expectString(it.Value, "value_base64")
			if !ok {
				continue
			}
			decoded, err := decodeStrictBase64(b64)
			if err != nil {
				l.diags.errf(
					CodeInvalidWirePayload,
					it.Value.NodeSpan(),
					"",
					"provide valid RFC 4648 standard base64",
					"invalid base64 in any_raw value_base64: %v",
					err,
				)
				continue
			}
			ext.RawBytes = decoded
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unexpected child block %q in any_raw block", it.Type.Raw)
		}
	}
	return ext
}

func (l *lowerer) lowerRawBlock(blk *syntax.Block, pt *ir.Passthrough) {
	if !l.expectLabels(blk, 0, 0) {
		return
	}
	l.lowerRawItems(blk.Items, pt)
}

func (l *lowerer) lowerRawItems(items []syntax.Item, pt *ir.Passthrough) {
	for _, item := range items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			v := l.lowerValue(it.Value)
			if v != nil {
				fe := expandDottedAttr(it, v)
				l.mergeFieldEntry(&pt.RawFields, fe, "raw block")
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			if it.Type.Raw == "unknown_fields" {
				if l.expectLabels(it, 0, 0) {
					l.lowerUnknownFieldsItems(it.Items, pt)
				}
				continue
			}
			if !l.expectLabels(it, 0, 0) {
				continue
			}
			ov := l.lowerBlockAsObjectValue(it)
			pt.RawFields = append(pt.RawFields, ir.FieldEntry{
				Name:  it.Type.Raw,
				Value: ov,
				Span:  it.Span,
			})
		}
	}
}

func (l *lowerer) lowerUnknownFieldsBlock(blk *syntax.Block, pt *ir.Passthrough) {
	if !l.expectLabels(blk, 0, 0) {
		return
	}
	l.lowerUnknownFieldsItems(blk.Items, pt)
}

func (l *lowerer) lowerUnknownFieldsItems(items []syntax.Item, pt *ir.Passthrough) {
	for _, item := range items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			if it.Type.Raw != "field" {
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "use 'field { number = ... wire_type = ... data_base64 = \"...\" }'", "unknown block %q in unknown_fields", it.Type.Raw)
				continue
			}
			if !l.expectLabels(it, 0, 0) {
				continue
			}
			if uf, ok := l.lowerUnknownFieldEntry(it); ok {
				pt.UnknownFields = append(pt.UnknownFields, uf)
			}
		case *syntax.Attribute:
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "use child 'field { ... }' blocks inside unknown_fields", "unexpected attribute %q in unknown_fields", it.KeyName())
		}
	}
}

func (l *lowerer) lowerUnknownFieldEntry(blk *syntax.Block) (ir.UnknownField, bool) {
	var (
		hasNum  bool
		hasWT   bool
		hasData bool
		numVal  int64
		wtVal   int64
		data    []byte
		seen    = make(map[string]diag.Span)
		valid   = true
	)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "unknown_fields.field") {
				valid = false
				continue
			}
			switch it.KeyName() {
			case "number":
				v, ok := l.expectInt64(it.Value, "number")
				if !ok {
					valid = false
					continue
				}
				if v < 1 || v > maxProtoFieldNum || (v >= 19000 && v <= 19999) {
					l.diags.errf(
						CodeInvalidWirePayload,
						it.Span,
						"",
						"protobuf field numbers must be in [1, 536870911] excluding reserved range [19000, 19999]",
						"invalid protobuf field number %d in unknown_fields",
						v,
					)
					valid = false
					continue
				}
				hasNum = true
				numVal = v
			case "wire_type":
				v, ok := l.expectInt64(it.Value, "wire_type")
				if !ok {
					valid = false
					continue
				}
				switch v {
				case 0, 1, 2, 3, 5:
					hasWT = true
					wtVal = v
				default:
					l.diags.errf(
						CodeInvalidWirePayload,
						it.Span,
						"",
						"valid protobuf wire types are 0 (Varint), 1 (Fixed64), 2 (Bytes), 3 (StartGroup), 5 (Fixed32)",
						"invalid protobuf wire_type %d in unknown_fields",
						v,
					)
					valid = false
				}
			case "data_base64":
				b64, ok := l.expectString(it.Value, "data_base64")
				if !ok {
					valid = false
					continue
				}
				dec, err := decodeStrictBase64(b64)
				if err != nil {
					l.diags.errf(
						CodeInvalidWirePayload,
						it.Value.NodeSpan(),
						"",
						"provide valid RFC 4648 standard base64",
						"invalid base64 in unknown_fields.field.data_base64: %v",
						err,
					)
					valid = false
					continue
				}
				hasData = true
				data = dec
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: number, wire_type, data_base64", "unknown attribute %q in unknown_fields.field", it.KeyName())
				valid = false
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				valid = false
				continue
			}
			l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unexpected block %q in unknown_fields.field", it.Type.Raw)
			valid = false
		}
	}

	if !hasNum || !hasWT || !hasData {
		if valid {
			l.diags.errf(CodeInvalidWirePayload, blk.Span, "", "specify number, wire_type, and data_base64", "incomplete unknown_fields.field block")
		}
		return ir.UnknownField{}, false
	}
	if !valid {
		return ir.UnknownField{}, false
	}

	n := protowire.ConsumeFieldValue(protowire.Number(numVal), protowire.Type(wtVal), data)
	if n < 0 || n != len(data) {
		l.diags.errf(
			CodeInvalidWirePayload,
			blk.Span,
			"",
			"data_base64 must encode the exact post-tag wire value returned by protowire.ConsumeFieldValue (including length prefix for wire_type 2 and balanced EndGroup for wire_type 3)",
			"malformed wire value bytes for field %d (wire_type %d)",
			numVal, wtVal,
		)
		return ir.UnknownField{}, false
	}

	return ir.UnknownField{
		Number:   int32(numVal),
		WireType: int32(wtVal),
		Data:     data,
	}, true
}

func decodeStrictBase64(s string) ([]byte, error) {
	if s == "" {
		return []byte{}, nil
	}
	return base64.StdEncoding.DecodeString(s)
}

// --- DataSource lowering ---

func (l *lowerer) lowerDataSourceExpr(expr syntax.Expr, allowBareString bool, fieldName string) *ir.DataSource {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *syntax.BadExpr:
		return nil
	case *syntax.CallExpr:
		return l.lowerDataSourceCall(e)
	case *syntax.ConcatStringExpr:
		if allowBareString {
			return &ir.DataSource{
				Kind:  ir.DataSourceInlineString,
				Value: e.Value,
				Span:  e.Span,
			}
		}
		l.diags.errf(
			CodeTypeMismatch,
			e.Span,
			"",
			"use file(\"...\"), inline(\"...\"), inline_bytes(\"...\"), or env(\"...\")",
			"bare string shorthand is not allowed for DataSource field %q",
			fieldName,
		)
		return nil
	case *syntax.LiteralExpr:
		if e.Kind == syntax.LiteralString {
			if allowBareString {
				return &ir.DataSource{
					Kind:  ir.DataSourceInlineString,
					Value: e.StrVal,
					Span:  e.Span,
				}
			}
			l.diags.errf(
				CodeTypeMismatch,
				e.Span,
				"",
				"use file(\"...\"), inline(\"...\"), inline_bytes(\"...\"), or env(\"...\")",
				"bare string shorthand is not allowed for DataSource field %q",
				fieldName,
			)
			return nil
		}
		l.diags.errf(
			CodeTypeMismatch,
			e.Span,
			"",
			"use file(\"...\"), inline(\"...\"), inline_bytes(\"...\"), or env(\"...\")",
			"expected DataSource constructor for %q, got %s",
			fieldName, e.Kind,
		)
		return nil
	default:
		l.diags.errf(
			CodeTypeMismatch,
			expr.NodeSpan(),
			"",
			"use file(\"...\"), inline(\"...\"), inline_bytes(\"...\"), or env(\"...\")",
			"expected DataSource constructor for %q",
			fieldName,
		)
		return nil
	}
}

func (l *lowerer) lowerDataSourceCall(c *syntax.CallExpr) *ir.DataSource {
	callee := c.Callee.Raw
	if len(c.Args) != 1 {
		l.diags.errf(CodeTypeMismatch, c.Span, "", "", "%s() expects 1 string argument, got %d", callee, len(c.Args))
		return nil
	}
	arg, ok := l.expectString(c.Args[0], callee+"()")
	if !ok {
		return nil
	}
	switch callee {
	case "file":
		return &ir.DataSource{Kind: ir.DataSourceFilename, Value: arg, Span: c.Span}
	case "inline":
		return &ir.DataSource{Kind: ir.DataSourceInlineString, Value: arg, Span: c.Span}
	case "inline_bytes":
		dec, err := decodeStrictBase64(arg)
		if err != nil {
			l.diags.errf(
				CodeInvalidWirePayload,
				c.Args[0].NodeSpan(),
				"",
				"provide valid RFC 4648 standard base64",
				"invalid base64 in inline_bytes(): %v",
				err,
			)
			return nil
		}
		return &ir.DataSource{Kind: ir.DataSourceInlineBytes, Bytes: dec, Span: c.Span}
	case "env":
		return &ir.DataSource{Kind: ir.DataSourceEnvironmentVariable, Value: arg, Span: c.Span}
	default:
		l.diags.errf(
			CodeTypeMismatch,
			c.Span,
			"",
			"use file(\"...\"), inline(\"...\"), inline_bytes(\"...\"), or env(\"...\")",
			"invalid DataSource constructor %q",
			callee,
		)
		return nil
	}
}

func (l *lowerer) lowerDataSourceBlock(blk *syntax.Block) *ir.DataSource {
	ds := &ir.DataSource{
		UseBlockForm: true,
		Span:         blk.Span,
	}
	seen := make(map[string]diag.Span)
	var specSet string
	setSpecifier := func(kind ir.DataSourceKind, name string, sp diag.Span) bool {
		if specSet != "" {
			l.diags.errf(CodeOneofConflict, sp, "", "", "DataSource specifier %q conflicts with %q", name, specSet)
			return false
		}
		specSet = name
		ds.Kind = kind
		return true
	}

	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, blk.Type.Raw) {
				continue
			}
			switch it.KeyName() {
			case "filename":
				if s, ok := l.expectString(it.Value, "filename"); ok && setSpecifier(ir.DataSourceFilename, "filename", it.Span) {
					ds.Value = s
				}
			case "inline_string":
				if s, ok := l.expectString(it.Value, "inline_string"); ok && setSpecifier(ir.DataSourceInlineString, "inline_string", it.Span) {
					ds.Value = s
				}
			case "inline_bytes":
				if s, ok := l.expectString(it.Value, "inline_bytes"); ok {
					dec, err := decodeStrictBase64(s)
					if err != nil {
						l.diags.errf(CodeInvalidWirePayload, it.Value.NodeSpan(), "", "provide valid RFC 4648 standard base64", "invalid base64 in inline_bytes: %v", err)
						continue
					}
					if setSpecifier(ir.DataSourceInlineBytes, "inline_bytes", it.Span) {
						ds.Bytes = dec
					}
				}
			case "environment_variable":
				if s, ok := l.expectString(it.Value, "environment_variable"); ok && setSpecifier(ir.DataSourceEnvironmentVariable, "environment_variable", it.Span) {
					ds.Value = s
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.core.v3.DataSource", it, &ds.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: filename, inline_string, inline_bytes, environment_variable", "unknown attribute %q in DataSource block", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "watched_directory":
				if l.expectLabels(it, 0, 0) {
					ds.WatchedDirectory = l.lowerTypedItems("type.googleapis.com/envoy.config.core.v3.WatchedDirectory", it.Items, it.Span)
				}
			case "raw":
				l.lowerRawBlock(it, &ds.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &ds.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.DataSource", it, &ds.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in DataSource block", it.Type.Raw)
			}
		}
	}
	return ds
}

// --- Address lowering ---

func (l *lowerer) lowerAddressExpr(expr syntax.Expr) *ir.AddressSpec {
	s, ok := l.expectString(expr, "address")
	if !ok {
		return nil
	}
	return l.parseAddressString(s, expr.NodeSpan())
}

func (l *lowerer) parseAddressString(s string, span diag.Span) *ir.AddressSpec {
	if strings.HasPrefix(s, "unix://") {
		path := strings.TrimPrefix(s, "unix://")
		if path == "" {
			l.diags.errf(CodeTypeMismatch, span, "", "use unix:///path/to/socket.sock", "empty unix pipe path in address %q", s)
			return nil
		}
		return &ir.AddressSpec{
			Kind:     ir.AddressPipe,
			PipePath: path,
			Span:     span,
		}
	}
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		l.diags.errf(
			CodeTypeMismatch,
			span,
			"",
			"use \"host:port\", \"[ipv6]:port\", \"unix:///path\", or block form address { ... }",
			"invalid address shorthand %q: %v",
			s, err,
		)
		return nil
	}
	if host == "" {
		l.diags.errf(CodeTypeMismatch, span, "", "specify host/IP before ':port'", "empty host in address %q", s)
		return nil
	}
	portNum, err := strconv.ParseInt(portStr, 10, 64)
	if err != nil {
		l.diags.errf(CodeTypeMismatch, span, "", "port must be an integer in [0, 65535]", "invalid port %q in address %q", portStr, s)
		return nil
	}
	if portNum < 0 || portNum > 65535 {
		l.diags.errf(CodeRangeOverflow, span, "", "port must be in [0, 65535]", "port %d out of range [0, 65535] in address %q", portNum, s)
		return nil
	}
	return &ir.AddressSpec{
		Kind:    ir.AddressSocket,
		IP:      host,
		Port:    uint32(portNum),
		HasPort: true,
		Span:    span,
	}
}

func (l *lowerer) lowerAddressBlock(blk *syntax.Block) *ir.AddressSpec {
	if !l.expectLabels(blk, 0, 0) {
		return nil
	}
	addr := &ir.AddressSpec{
		UseBlockForm: true,
		Span:         blk.Span,
	}
	seen := make(map[string]diag.Span)
	var hasSocket, hasPipe, hasInternal bool

	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "address") {
				continue
			}
			switch it.KeyName() {
			case "ip", "address":
				hasSocket = true
				if s, ok := l.expectString(it.Value, it.KeyName()); ok {
					addr.IP = s
				}
			case "port", "port_value":
				hasSocket = true
				if p, ok := l.expectPort(it.Value, it.KeyName()); ok {
					addr.Port = p
					addr.HasPort = true
				}
			case "named_port":
				hasSocket = true
				if s, ok := l.expectString(it.Value, "named_port"); ok {
					addr.NamedPort = s
				}
			case "protocol":
				hasSocket = true
				if s, ok := l.expectEnumOrString(it.Value, "protocol"); ok {
					if s != "TCP" && s != "UDP" {
						l.diags.errf(CodeTypeMismatch, it.Value.NodeSpan(), "", "valid protocols: TCP, UDP", "invalid socket address protocol %q", s)
					} else {
						addr.Protocol = s
					}
				}
			case "resolver_name":
				hasSocket = true
				if s, ok := l.expectString(it.Value, "resolver_name"); ok {
					addr.ResolverName = s
				}
			case "ipv4_compat":
				hasSocket = true
				if b, ok := l.expectBool(it.Value, "ipv4_compat"); ok {
					addr.IPv4Compat = b
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.core.v3.Address", it, &addr.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: ip, port, named_port, protocol, resolver_name, ipv4_compat", "unknown attribute %q in address block", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "pipe":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				hasPipe = true
				pipeSeen := make(map[string]diag.Span)
				for _, pi := range it.Items {
					switch p := pi.(type) {
					case *syntax.BadItem:
						continue
					case *syntax.Attribute:
						if !l.checkDupAttr(pipeSeen, p, "address.pipe") {
							continue
						}
						switch p.KeyName() {
						case "path":
							if s, ok := l.expectString(p.Value, "path"); ok {
								addr.PipePath = s
							}
						case "mode":
							if m, ok := l.expectUint32(p.Value, "mode"); ok {
								addr.PipeMode = m
							}
						default:
							l.diags.errf(CodeUnknownConstruct, p.Span, "", "", "unknown attribute %q in address.pipe", p.KeyName())
						}
					case *syntax.Block:
						if l.rejectNestedDirective(p) {
							continue
						}
						l.diags.errf(CodeUnknownConstruct, p.Span, "", "", "unknown block %q in address.pipe", p.Type.Raw)
					}
				}
			case "envoy_internal":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				hasInternal = true
				intSeen := make(map[string]diag.Span)
				for _, ii := range it.Items {
					switch iit := ii.(type) {
					case *syntax.BadItem:
						continue
					case *syntax.Attribute:
						if !l.checkDupAttr(intSeen, iit, "address.envoy_internal") {
							continue
						}
						switch iit.KeyName() {
						case "server_listener_name":
							if s, ok := l.expectString(iit.Value, "server_listener_name"); ok {
								addr.InternalServerListener = s
							}
						case "endpoint_id":
							if s, ok := l.expectString(iit.Value, "endpoint_id"); ok {
								addr.InternalEndpointID = s
							}
						default:
							l.diags.errf(CodeUnknownConstruct, iit.Span, "", "", "unknown attribute %q in address.envoy_internal", iit.KeyName())
						}
					case *syntax.Block:
						if l.rejectNestedDirective(iit) {
							continue
						}
						l.diags.errf(CodeUnknownConstruct, iit.Span, "", "", "unknown block %q in address.envoy_internal", iit.Type.Raw)
					}
				}
			case "raw":
				l.lowerRawBlock(it, &addr.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &addr.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.Address", it, &addr.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed child blocks: pipe, envoy_internal, raw, unknown_fields", "unknown block %q in address block", it.Type.Raw)
			}
		}
	}

	variants := 0
	if hasSocket {
		variants++
		addr.Kind = ir.AddressSocket
	}
	if hasPipe {
		variants++
		addr.Kind = ir.AddressPipe
	}
	if hasInternal {
		variants++
		addr.Kind = ir.AddressEnvoyInternal
	}
	if variants > 1 {
		l.diags.errf(CodeOneofConflict, blk.Span, "", "an address block may specify only one of socket fields, pipe, or envoy_internal", "conflicting address variants in address block")
	}
	if hasSocket && addr.HasPort && addr.NamedPort != "" {
		l.diags.errf(CodeOneofConflict, blk.Span, "", "specify either port or named_port, not both", "conflicting port and named_port in address block")
	}
	return addr
}

// --- HeaderMutations lowering ---

func (l *lowerer) lowerHeaderMutationsBlock(blk *syntax.Block) *ir.HeaderMutationsSpec {
	if !l.expectLabels(blk, 0, 0) {
		return nil
	}
	hm := &ir.HeaderMutationsSpec{
		Span: blk.Span,
	}
	seenRemove := false
	usedShorthand := false
	usedHeaderBlock := false

	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			switch it.KeyName() {
			case "remove":
				if seenRemove {
					l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "duplicate 'remove' attribute in %s block", blk.Type.Raw)
					continue
				}
				seenRemove = true
				if list, ok := l.expectStringList(it.Value, "remove"); ok {
					hm.Remove = list
				}
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed items: add {}, set {}, header \"<k>\" {}, remove = [...]", "unknown attribute %q in %s block", it.KeyName(), blk.Type.Raw)
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "add":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				usedShorthand = true
				for _, child := range it.Items {
					switch c := child.(type) {
					case *syntax.BadItem:
						continue
					case *syntax.Attribute:
						if c.Key.Kind == syntax.TokenQualifiedIdent {
							l.diags.errf(
								CodeUnknownConstruct,
								c.Key.Span,
								"",
								"quote header names containing dots, e.g. \"x.custom.header\" = \"value\"",
								"dotted key %q is not allowed in add {} header shorthand",
								c.Key.Raw,
							)
							continue
						}
						if val, ok := l.expectString(c.Value, c.KeyName()); ok {
							hm.Options = append(hm.Options, &ir.HeaderValueOptionSpec{
								Key:          c.KeyName(),
								Value:        val,
								AppendAction: "APPEND_IF_EXISTS_OR_ADD",
								Span:         c.Span,
							})
						}
					case *syntax.Block:
						if l.rejectNestedDirective(c) {
							continue
						}
						l.diags.errf(CodeUnknownConstruct, c.Span, "", "", "unexpected block %q inside add {}", c.Type.Raw)
					}
				}
			case "set":
				if !l.expectLabels(it, 0, 0) {
					continue
				}
				usedShorthand = true
				for _, child := range it.Items {
					switch c := child.(type) {
					case *syntax.BadItem:
						continue
					case *syntax.Attribute:
						if c.Key.Kind == syntax.TokenQualifiedIdent {
							l.diags.errf(
								CodeUnknownConstruct,
								c.Key.Span,
								"",
								"quote header names containing dots, e.g. \"x.custom.header\" = \"value\"",
								"dotted key %q is not allowed in set {} header shorthand",
								c.Key.Raw,
							)
							continue
						}
						if val, ok := l.expectString(c.Value, c.KeyName()); ok {
							hm.Options = append(hm.Options, &ir.HeaderValueOptionSpec{
								Key:          c.KeyName(),
								Value:        val,
								AppendAction: "OVERWRITE_IF_EXISTS_OR_ADD",
								Span:         c.Span,
							})
						}
					case *syntax.Block:
						if l.rejectNestedDirective(c) {
							continue
						}
						l.diags.errf(CodeUnknownConstruct, c.Span, "", "", "unexpected block %q inside set {}", c.Type.Raw)
					}
				}
			case "header":
				if !l.expectLabels(it, 1, 1) {
					continue
				}
				usedHeaderBlock = true
				hm.Options = append(hm.Options, l.lowerHeaderOptionBlock(it, it.LabelValues()[0]))
			case "raw":
				l.lowerRawBlock(it, &hm.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &hm.Passthrough)
			default:
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed blocks: add, set, header, raw, unknown_fields", "unknown block %q in %s block", it.Type.Raw, blk.Type.Raw)
			}
		}
	}

	hm.UseShorthand = usedShorthand && !usedHeaderBlock
	return hm
}

func (l *lowerer) lowerHeaderOptionBlock(blk *syntax.Block, key string) *ir.HeaderValueOptionSpec {
	h := &ir.HeaderValueOptionSpec{
		Key:  key,
		Span: blk.Span,
	}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "header") {
				continue
			}
			switch it.KeyName() {
			case "value":
				if s, ok := l.expectString(it.Value, "value"); ok {
					h.Value = s
				}
			case "append_action":
				if s, ok := l.expectEnumOrString(it.Value, "append_action"); ok {
					h.AppendAction = s
				}
			case "append":
				if b, ok := l.expectBool(it.Value, "append"); ok {
					h.AppendDeprecated = &b
				}
			case "keep_empty_value":
				if b, ok := l.expectBool(it.Value, "keep_empty_value"); ok {
					h.KeepEmptyValue = b
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.core.v3.HeaderValueOption", it, &h.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: value, append_action, append, keep_empty_value", "unknown attribute %q in header block", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &h.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &h.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.core.v3.HeaderValueOption", it, &h.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in header block", it.Type.Raw)
			}
		}
	}
	return h
}

// --- RetryPolicy lowering ---

func (l *lowerer) lowerRetryPolicyBlock(blk *syntax.Block) *ir.RetryPolicySpec {
	if !l.expectLabels(blk, 0, 0) {
		return nil
	}
	rp := &ir.RetryPolicySpec{Span: blk.Span}
	seen := make(map[string]diag.Span)
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			if !l.checkDupAttr(seen, it, "retry_policy") {
				continue
			}
			switch it.KeyName() {
			case "retry_on":
				switch v := it.Value.(type) {
				case *syntax.ListExpr:
					tokens, ok := l.expectStringList(v, "retry_on")
					if ok {
						for i, tok := range tokens {
							if tok == "" {
								l.diags.errf(CodeTypeMismatch, v.Elements[i].NodeSpan(), "", "retry_on list elements must be non-empty strings", "empty string in retry_on list")
							}
						}
						rp.RetryOnTokens = tokens
						rp.RetryOnRaw = strings.Join(tokens, ",")
						rp.UseListForm = true
					}
				case *syntax.ConcatStringExpr:
					rp.RetryOnRaw = v.Value
					rp.UseListForm = false
				case *syntax.LiteralExpr:
					if v.Kind == syntax.LiteralString {
						rp.RetryOnRaw = v.StrVal
						rp.UseListForm = false
					} else {
						l.diags.errf(CodeTypeMismatch, v.Span, "", "retry_on must be a string or list of strings", "invalid retry_on type %s", v.Kind)
					}
				default:
					l.diags.errf(CodeTypeMismatch, it.Value.NodeSpan(), "", "retry_on must be a string or list of strings", "invalid retry_on expression")
				}
			case "num_retries":
				if u, ok := l.expectUint32(it.Value, "num_retries"); ok {
					rp.NumRetries = &u
				}
			case "per_try_timeout":
				if d, ok := l.expectDuration(it.Value, "per_try_timeout"); ok {
					rp.PerTryTimeout = d
				}
			case "retriable_status_codes":
				if list, ok := l.expectUint32List(it.Value, "retriable_status_codes"); ok {
					rp.RetriableStatusCodes = list
				}
			default:
				if l.tryLowerExtraAttr("envoy.config.route.v3.RetryPolicy", it, &rp.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "allowed attributes: retry_on, num_retries, per_try_timeout, retriable_status_codes", "unknown attribute %q in retry_policy", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			switch it.Type.Raw {
			case "raw":
				l.lowerRawBlock(it, &rp.Passthrough)
			case "unknown_fields":
				l.lowerUnknownFieldsBlock(it, &rp.Passthrough)
			default:
				if l.tryLowerExtraBlock("envoy.config.route.v3.RetryPolicy", it, &rp.Passthrough) {
					continue
				}
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in retry_policy", it.Type.Raw)
			}
		}
	}
	return rp
}

// --- NamedExtension (typed_per_filter_config) lowering ---

func (l *lowerer) lowerTypedPerFilterConfigAttr(expr syntax.Expr) []*ir.NamedExtension {
	obj, ok := expr.(*syntax.ObjectExpr)
	if !ok {
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "use typed_per_filter_config = { \"<filter>\" = typed \"...\" { ... } }", "typed_per_filter_config must be an object mapping filter names to typed/any/any_raw inline blocks")
		return nil
	}
	out := make([]*ir.NamedExtension, 0, len(obj.Entries))
	for i := range obj.Entries {
		ent := &obj.Entries[i]
		v := l.lowerValue(ent.Value)
		switch x := v.(type) {
		case *ir.TypedMessageValue:
			out = append(out, &ir.NamedExtension{
				Key:   ent.KeyName(),
				Typed: x.Message,
				Span:  ent.Span,
			})
		case *ir.RawExtensionValue:
			out = append(out, &ir.NamedExtension{
				Key:  ent.KeyName(),
				Raw:  x.Extension,
				Span: ent.Span,
			})
		case nil:
			// Already diagnosed.
		default:
			l.diags.errf(CodeTypeMismatch, ent.Value.NodeSpan(), "", "use typed \"...\" { ... }, any \"...\" { ... }, or any_raw \"...\" { ... }", "typed_per_filter_config[%q] must be a typed, any, or any_raw inline block", ent.KeyName())
		}
	}
	return out
}

func (l *lowerer) lowerTypedPerFilterConfigBlock(blk *syntax.Block) []*ir.NamedExtension {
	if !l.expectLabels(blk, 0, 0) {
		return nil
	}
	var out []*ir.NamedExtension
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Attribute:
			v := l.lowerValue(it.Value)
			switch x := v.(type) {
			case *ir.TypedMessageValue:
				out = append(out, &ir.NamedExtension{Key: it.KeyName(), Typed: x.Message, Span: it.Span})
			case *ir.RawExtensionValue:
				out = append(out, &ir.NamedExtension{Key: it.KeyName(), Raw: x.Extension, Span: it.Span})
			case nil:
			default:
				l.diags.errf(CodeTypeMismatch, it.Value.NodeSpan(), "", "use typed/any/any_raw inline block", "typed_per_filter_config[%q] must be typed, any, or any_raw", it.KeyName())
			}
		case *syntax.Block:
			if l.rejectNestedDirective(it) {
				continue
			}
			if it.Type.Raw == "filter" {
				if !l.expectTypeLabelsAllowFolded(it, 1, 1) {
					continue
				}
				key, keyOK := l.resolveTypeLabel(it.Labels[0])
				ne := &ir.NamedExtension{Key: key, Span: it.Span}
				if !it.FoldedType.IsZero() {
					ne.Typed, ne.Raw = l.lowerFoldedExtensionConfig(it)
				} else {
					for _, child := range it.Items {
						if cb, ok := child.(*syntax.Block); ok {
							if l.rejectNestedDirective(cb) {
								continue
							}
							switch cb.Type.Raw {
							case "typed":
								if ne.Typed != nil || ne.Raw != nil {
									l.diags.errf(CodeOneofConflict, cb.Span, "", "", "duplicate config in typed_per_filter_config")
								} else {
									ne.Typed = l.lowerTypedBlock(cb)
								}
							case "any":
								if ne.Typed != nil || ne.Raw != nil {
									l.diags.errf(CodeOneofConflict, cb.Span, "", "", "duplicate config in typed_per_filter_config")
								} else {
									ne.Raw = l.lowerAnyBlock(cb)
								}
							case "any_raw":
								if ne.Typed != nil || ne.Raw != nil {
									l.diags.errf(CodeOneofConflict, cb.Span, "", "", "duplicate config in typed_per_filter_config")
								} else {
									ne.Raw = l.lowerAnyRawBlock(cb)
								}
							default:
								l.diags.errf(CodeUnknownConstruct, cb.Span, "", "", "unknown block %q in typed_per_filter_config.filter", cb.Type.Raw)
							}
						}
					}
				}
				if keyOK && (ne.Typed != nil || ne.Raw != nil) {
					out = append(out, ne)
				}
			} else {
				l.diags.errf(CodeUnknownConstruct, it.Span, "", "", "unknown block %q in typed_per_filter_config", it.Type.Raw)
			}
		}
	}
	return out
}

// --- Typed scalar/list/object extractors ---

func (l *lowerer) expectString(expr syntax.Expr, fieldName string) (string, bool) {
	if expr == nil {
		return "", false
	}
	switch e := expr.(type) {
	case *syntax.BadExpr:
		return "", false
	case *syntax.ConcatStringExpr:
		return e.Value, true
	case *syntax.LiteralExpr:
		if e.Kind == syntax.LiteralString {
			return e.StrVal, true
		}
	}
	l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected string for %q", fieldName)
	return "", false
}

func (l *lowerer) expectEnumOrString(expr syntax.Expr, fieldName string) (string, bool) {
	if expr == nil {
		return "", false
	}
	switch e := expr.(type) {
	case *syntax.BadExpr:
		return "", false
	case *syntax.IdentExpr:
		return e.Token.Raw, true
	case *syntax.ConcatStringExpr:
		return e.Value, true
	case *syntax.LiteralExpr:
		if e.Kind == syntax.LiteralString {
			return e.StrVal, true
		}
	case *syntax.CallExpr:
		if e.Callee.Raw == "enum" {
			v := l.lowerCallValue(e)
			if ev, ok := v.(*ir.EnumValue); ok && ev != nil && ev.IsExplicitNumber {
				return "enum(" + strconv.FormatInt(int64(ev.Number), 10) + ")", true
			}
			return "", false
		}
	}
	l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected enum identifier, enum(N), or string for %q", fieldName)
	return "", false
}

func (l *lowerer) expectBool(expr syntax.Expr, fieldName string) (bool, bool) {
	if expr == nil {
		return false, false
	}
	if _, bad := expr.(*syntax.BadExpr); bad {
		return false, false
	}
	lit, ok := expr.(*syntax.LiteralExpr)
	if !ok || lit.Kind != syntax.LiteralBool {
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected boolean for %q", fieldName)
		return false, false
	}
	return lit.BoolVal, true
}

func (l *lowerer) expectInt64(expr syntax.Expr, fieldName string) (int64, bool) {
	if expr == nil {
		return 0, false
	}
	if _, bad := expr.(*syntax.BadExpr); bad {
		return 0, false
	}
	lit, ok := expr.(*syntax.LiteralExpr)
	if !ok || lit.Kind != syntax.LiteralInt {
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected integer for %q", fieldName)
		return 0, false
	}
	v, err := lit.Int64Value()
	if err != nil {
		l.diags.errf(CodeRangeOverflow, lit.Span, "", "", "integer %q for %q overflows int64", lit.Token.Raw, fieldName)
		return 0, false
	}
	return v, true
}

func (l *lowerer) expectUint32(expr syntax.Expr, fieldName string) (uint32, bool) {
	if expr == nil {
		return 0, false
	}
	if _, bad := expr.(*syntax.BadExpr); bad {
		return 0, false
	}
	lit, ok := expr.(*syntax.LiteralExpr)
	if !ok || lit.Kind != syntax.LiteralInt {
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected non-negative integer for %q", fieldName)
		return 0, false
	}
	if strings.HasPrefix(lit.Token.Raw, "-") {
		l.diags.errf(CodeRangeOverflow, lit.Span, "", "value must be in [0, 4294967295]", "negative value %q out of uint32 range for %q", lit.Token.Raw, fieldName)
		return 0, false
	}
	u, err := lit.Uint64Value()
	if err != nil || u > math.MaxUint32 {
		l.diags.errf(CodeRangeOverflow, lit.Span, "", "value must be in [0, 4294967295]", "value %q overflows uint32 for %q", lit.Token.Raw, fieldName)
		return 0, false
	}
	return uint32(u), true
}

func (l *lowerer) expectUint32OrByteSize(expr syntax.Expr, fieldName string) (uint32, bool) {
	if expr == nil {
		return 0, false
	}
	switch e := expr.(type) {
	case *syntax.BadExpr:
		return 0, false
	case *syntax.ByteSizeExpr:
		b := e.Bytes
		if b == 0 && e.Token.Raw != "" && e.Token.Raw[0] != '0' {
			parsed, err := schema.ParseByteSizeLiteral(e.Token.Raw)
			if err != nil {
				l.diags.errf(CodeRangeOverflow, e.Span, "", "", "invalid byte-size %q for %q: %v", e.Token.Raw, fieldName, err)
				return 0, false
			}
			b = parsed
		}
		if b > math.MaxUint32 {
			l.diags.errf(CodeRangeOverflow, e.Span, "", "value must fit within uint32 (<= 4294967295 bytes)", "byte-size %q (%d bytes) overflows uint32 for %q", e.Token.Raw, b, fieldName)
			return 0, false
		}
		return uint32(b), true
	case *syntax.LiteralExpr:
		return l.expectUint32(e, fieldName)
	default:
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected integer or byte-size literal for %q", fieldName)
		return 0, false
	}
}

func (l *lowerer) expectPort(expr syntax.Expr, fieldName string) (uint32, bool) {
	u, ok := l.expectUint32(expr, fieldName)
	if !ok {
		return 0, false
	}
	if u > 65535 {
		l.diags.errf(CodeRangeOverflow, expr.NodeSpan(), "", "port must be in [0, 65535]", "port %d out of range [0, 65535] for %q", u, fieldName)
		return 0, false
	}
	return u, true
}

func (l *lowerer) expectDuration(expr syntax.Expr, fieldName string) (*ir.DurationValue, bool) {
	if expr == nil {
		return nil, false
	}
	if _, bad := expr.(*syntax.BadExpr); bad {
		return nil, false
	}
	de, ok := expr.(*syntax.DurationExpr)
	if !ok {
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "use a duration literal such as 5s, 500ms, or 1m30s", "expected duration literal for %q", fieldName)
		return nil, false
	}
	v := l.lowerValue(de)
	dv, ok := v.(*ir.DurationValue)
	return dv, ok
}

func (l *lowerer) expectStringList(expr syntax.Expr, fieldName string) ([]string, bool) {
	if expr == nil {
		return nil, false
	}
	if _, bad := expr.(*syntax.BadExpr); bad {
		return nil, false
	}
	list, ok := expr.(*syntax.ListExpr)
	if !ok {
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected list of strings for %q", fieldName)
		return nil, false
	}
	out := make([]string, 0, len(list.Elements))
	for _, el := range list.Elements {
		s, ok := l.expectString(el, fieldName)
		if ok {
			out = append(out, s)
		}
	}
	return out, true
}

func (l *lowerer) expectUint32List(expr syntax.Expr, fieldName string) ([]uint32, bool) {
	if expr == nil {
		return nil, false
	}
	if _, bad := expr.(*syntax.BadExpr); bad {
		return nil, false
	}
	list, ok := expr.(*syntax.ListExpr)
	if !ok {
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected list of integers for %q", fieldName)
		return nil, false
	}
	out := make([]uint32, 0, len(list.Elements))
	for _, el := range list.Elements {
		u, ok := l.expectUint32(el, fieldName)
		if ok {
			out = append(out, u)
		}
	}
	return out, true
}

func (l *lowerer) expectObjectValue(expr syntax.Expr, fieldName string) (*ir.ObjectValue, bool) {
	if expr == nil {
		return nil, false
	}
	if _, bad := expr.(*syntax.BadExpr); bad {
		return nil, false
	}
	if _, ok := expr.(*syntax.ObjectExpr); !ok {
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected object literal { ... } for %q", fieldName)
		return nil, false
	}
	v := l.lowerValue(expr)
	ov, ok := v.(*ir.ObjectValue)
	return ov, ok
}

func (l *lowerer) expectFloat64(expr syntax.Expr, fieldName string) (float64, bool) {
	if expr == nil {
		return 0, false
	}
	if _, bad := expr.(*syntax.BadExpr); bad {
		return 0, false
	}
	lit, ok := expr.(*syntax.LiteralExpr)
	if !ok {
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected number for %q", fieldName)
		return 0, false
	}
	switch lit.Kind {
	case syntax.LiteralFloat:
		return lit.FloatVal, true
	case syntax.LiteralInt:
		if v, err := lit.Int64Value(); err == nil {
			return float64(v), true
		}
		if u, err := lit.Uint64Value(); err == nil {
			return float64(u), true
		}
		l.diags.errf(CodeRangeOverflow, lit.Span, "", "", "number %q for %q overflows float64", lit.Token.Raw, fieldName)
		return 0, false
	default:
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "", "expected number for %q", fieldName)
		return 0, false
	}
}

func (l *lowerer) expectSDSRef(expr syntax.Expr, fieldName string) (*ir.SDSRefValue, bool) {
	if expr == nil {
		return nil, false
	}
	if _, bad := expr.(*syntax.BadExpr); bad {
		return nil, false
	}
	c, ok := expr.(*syntax.CallExpr)
	if !ok || c.Callee.Raw != "sds" {
		l.diags.errf(CodeTypeMismatch, expr.NodeSpan(), "", "use sds(\"<secret_name>\")", "expected sds(\"...\") call for %q", fieldName)
		return nil, false
	}
	v := l.lowerCallValue(c)
	ref, ok := v.(*ir.SDSRefValue)
	return ref, ok
}
