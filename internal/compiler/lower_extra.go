package compiler

import (
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// tryLowerExtraAttr checks whether attr.KeyName() is a known protobuf field on
// protoFullName in the active SchemaRegistry. If so, it lowers the attribute
// value directly into pt.ExtraFields (schema-native Tier-2 field on a Tier-1
// block) and returns true. Otherwise it returns false so the caller emits E3005.
func (l *lowerer) tryLowerExtraAttr(protoFullName string, it *syntax.Attribute, pt *ir.Passthrough) bool {
	if l.reg == nil || pt == nil || it == nil {
		return false
	}
	mt, ok := l.reg.FindMessageByName(protoreflect.FullName(protoFullName))
	if !ok {
		return false
	}
	rootKey := it.KeyName()
	if segs, isDotted := syntax.DottedKeySegments(it.Key); isDotted {
		rootKey = segs[0]
	}
	fd := mt.Descriptor().Fields().ByName(protoreflect.Name(rootKey))
	if fd == nil {
		return false
	}
	if v := l.lowerValue(it.Value); v != nil {
		fe := expandDottedAttr(it, v)
		l.mergeFieldEntry(&pt.ExtraFields, fe, protoFullName)
	}
	return true
}

// tryLowerExtraBlock checks whether an unlabeled block it.Type.Raw is a known
// singular message (or map) protobuf field on protoFullName in the active
// SchemaRegistry. If so, it lowers the block into an *ir.ObjectValue inside
// pt.ExtraFields and returns true. Otherwise it returns false so the caller
// emits E3005.
func (l *lowerer) tryLowerExtraBlock(protoFullName string, it *syntax.Block, pt *ir.Passthrough) bool {
	if l.reg == nil || pt == nil || it == nil || len(it.Labels) != 0 || !it.FoldedType.IsZero() {
		return false
	}
	mt, ok := l.reg.FindMessageByName(protoreflect.FullName(protoFullName))
	if !ok {
		return false
	}
	fd := mt.Descriptor().Fields().ByName(protoreflect.Name(it.Type.Raw))
	if fd == nil || fd.Kind() != protoreflect.MessageKind || fd.IsList() {
		return false
	}
	ov := l.lowerBlockAsObjectValue(it)
	l.mergeFieldEntry(&pt.ExtraFields, ir.FieldEntry{
		Name:  it.Type.Raw,
		Value: ov,
		Span:  it.Span,
	}, protoFullName)
	return true
}
