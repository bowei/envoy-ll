package decompiler

import (
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// overlayIndex provides O(1) lookup and completeness tracking over an envelope's
// UnregisteredAnyOverlay slice. At the end of Stage 3 for each envelope,
// assertAllConsumed enforces the fail-closed E4099 invariant.
type overlayIndex struct {
	byPath   map[string]schema.UnregisteredAnyOverlay
	consumed map[string]bool
}

func newOverlayIndex(overlays []schema.UnregisteredAnyOverlay) *overlayIndex {
	idx := &overlayIndex{
		byPath:   make(map[string]schema.UnregisteredAnyOverlay, len(overlays)),
		consumed: make(map[string]bool, len(overlays)),
	}
	for _, ov := range overlays {
		idx.byPath[ov.ProtoPath] = ov
	}
	return idx
}

func (idx *overlayIndex) lookupAndConsume(protoPath string) (schema.UnregisteredAnyOverlay, bool) {
	if idx == nil {
		return schema.UnregisteredAnyOverlay{}, false
	}
	ov, ok := idx.byPath[protoPath]
	if !ok {
		return schema.UnregisteredAnyOverlay{}, false
	}
	idx.consumed[protoPath] = true
	return ov, true
}

func (idx *overlayIndex) unconsumedPaths() []string {
	if idx == nil || len(idx.byPath) == 0 {
		return nil
	}
	var missing []string
	for p := range idx.byPath {
		if !idx.consumed[p] {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	return missing
}

// fieldTracker enforces mandatory consumed-field accounting on every protobuf
// message lifted in Stage 3. Any populated field not explicitly marked consumed
// by a verified Tier-1 lifter is automatically captured into Passthrough.RawFields,
// and any wire-level unknown fields are captured into Passthrough.UnknownFields.
type fieldTracker struct {
	msg      protoreflect.Message
	consumed map[protoreflect.FieldNumber]bool
}

func newFieldTracker(m proto.Message) *fieldTracker {
	return newFieldTrackerReflect(m.ProtoReflect())
}

func newFieldTrackerReflect(m protoreflect.Message) *fieldTracker {
	return &fieldTracker{
		msg:      m,
		consumed: make(map[protoreflect.FieldNumber]bool, 16),
	}
}

func (ft *fieldTracker) mark(num protoreflect.FieldNumber) {
	ft.consumed[num] = true
}

func (ft *fieldTracker) markByName(name protoreflect.Name) {
	if fd := ft.msg.Descriptor().Fields().ByName(name); fd != nil {
		ft.consumed[fd.Number()] = true
	}
}

func (ft *fieldTracker) hasUnconsumedFields() bool {
	found := false
	ft.msg.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if !ft.consumed[fd.Number()] {
			found = true
			return false
		}
		return true
	})
	return found
}

func (ft *fieldTracker) hasUnknownBytes() bool {
	return len(ft.msg.GetUnknown()) > 0
}

func isReservedTier1Key(msgFullName protoreflect.FullName, fieldName string) bool {
	return schema.IsReservedTier1Key(msgFullName, fieldName)
}

// collectResidualEntries lifts all unconsumed populated fields in sorted proto
// snake_case order without mutating a Passthrough struct (useful for flattened
// inner submessages whose non-overlapping residuals merge into a parent block).
func (ft *fieldTracker) collectResidualEntries(lctx *liftContext, protoPath string) []ir.FieldEntry {
	return ft.collectResidualEntriesMode(lctx, protoPath, false)
}

func (ft *fieldTracker) collectResidualEntriesMode(lctx *liftContext, protoPath string, inRaw bool) []ir.FieldEntry {
	var residual []protoreflect.FieldDescriptor
	ft.msg.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if !ft.consumed[fd.Number()] {
			residual = append(residual, fd)
		}
		return true
	})
	if len(residual) == 0 {
		return nil
	}
	sort.Slice(residual, func(i, j int) bool {
		return string(residual[i].Name()) < string(residual[j].Name())
	})
	entries := make([]ir.FieldEntry, 0, len(residual))
	for _, fd := range residual {
		childPath := joinProtoPath(protoPath, string(fd.Name()))
		val := ft.msg.Get(fd)
		irVal := lctx.liftFieldValue(fd, val, childPath, inRaw)
		entries = append(entries, ir.FieldEntry{
			Name:  string(fd.Name()),
			Value: irVal,
		})
	}
	return entries
}

// finalize accounts for EVERY populated protobuf field not consumed by Tier-1
// sugar: known fields whose names do not collide with Tier-1 keywords are lifted
// directly as schema-native Tier-2 fields (pt.ExtraFields), colliding field names
// fall back to pt.RawFields (`raw {}`), and wire-level unknown fields are
// preserved in pt.UnknownFields.
func (ft *fieldTracker) finalize(lctx *liftContext, pt *ir.Passthrough, protoPath string) {
	mdName := ft.msg.Descriptor().FullName()
	var residual []protoreflect.FieldDescriptor
	ft.msg.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if !ft.consumed[fd.Number()] {
			residual = append(residual, fd)
		}
		return true
	})
	if len(residual) > 0 {
		sort.Slice(residual, func(i, j int) bool {
			return string(residual[i].Name()) < string(residual[j].Name())
		})
		rawWasEmpty := len(pt.RawFields) == 0
		addedRaw := false
		for _, fd := range residual {
			fname := string(fd.Name())
			childPath := joinProtoPath(protoPath, fname)
			val := ft.msg.Get(fd)
			if isReservedTier1Key(mdName, fname) {
				irVal := lctx.liftFieldValue(fd, val, childPath, true)
				pt.RawFields = append(pt.RawFields, ir.FieldEntry{Name: fname, Value: irVal})
				addedRaw = true
			} else {
				irVal := lctx.liftFieldValue(fd, val, childPath, false)
				pt.ExtraFields = append(pt.ExtraFields, ir.FieldEntry{Name: fname, Value: irVal})
				lctx.stats.Tier2Nodes++
			}
		}
		if len(pt.ExtraFields) > 0 {
			sortFieldEntries(pt.ExtraFields)
		}
		if addedRaw {
			sortFieldEntries(pt.RawFields)
			if rawWasEmpty {
				lctx.stats.Tier3Nodes++
			}
		}
	}

	if raw := ft.msg.GetUnknown(); len(raw) > 0 {
		lctx.collectUnknownFields(raw, pt, protoPath)
	}
}

// appendNestedResidual attaches a non-overlapping inner submessage's residual
// fields (e.g., common_tls_context inside tls {}, endpoint inside endpoint {})
// onto an enclosing Tier-1 Passthrough, routing to ExtraFields unless fieldName
// collides with a reserved Tier-1 keyword on parentMsgName.
func appendNestedResidual(lctx *liftContext, pt *ir.Passthrough, parentMsgName protoreflect.FullName, fieldName string, entries []ir.FieldEntry) {
	if len(entries) == 0 {
		return
	}
	sortFieldEntries(entries)
	fe := ir.FieldEntry{
		Name:  fieldName,
		Value: &ir.ObjectValue{Entries: entries},
	}
	if isReservedTier1Key(parentMsgName, fieldName) {
		wasEmpty := len(pt.RawFields) == 0
		pt.RawFields = append(pt.RawFields, fe)
		sortFieldEntries(pt.RawFields)
		if wasEmpty {
			lctx.stats.Tier3Nodes++
		}
		return
	}
	pt.ExtraFields = append(pt.ExtraFields, fe)
	sortFieldEntries(pt.ExtraFields)
	lctx.stats.Tier2Nodes++
}

func sortFieldEntries(entries []ir.FieldEntry) {
	if len(entries) <= 1 {
		return
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})
}

// parseUnknownFields decodes raw protobuf unknown field wire bytes sequentially
// via protowire.ConsumeTag + protowire.ConsumeFieldValue, storing exact raw
// post-tag wire-value bytes in ir.UnknownField.Data across all 5 valid wire types
// (Varint=0, Fixed64=1, Bytes=2 including its length prefix, StartGroup..EndGroup=3
// including the closing EndGroup tag, Fixed32=5) per SPEC.md §4.3.
func parseUnknownFields(raw []byte) ([]ir.UnknownField, error) {
	fields, err := schema.ParseUnknownWireFields(raw)
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return nil, nil
	}
	out := make([]ir.UnknownField, len(fields))
	for i, f := range fields {
		out[i] = ir.UnknownField{
			Number:   int32(f.Number),
			WireType: int32(f.Type),
			Data:     f.ValueBytes,
		}
	}
	return out, nil
}

// --- Canonical ProtoPath helpers (delegated to internal/schema) ---

func joinProtoPath(prefix, field string) string {
	return schema.JoinProtoField(prefix, field)
}

func joinIndexPath(prefix, field string, idx int) string {
	return schema.JoinProtoIndex(schema.JoinProtoField(prefix, field), idx)
}

func joinMapPath(prefix, field string, keyKind protoreflect.Kind, rawKey string) string {
	return schema.JoinProtoMapKey(schema.JoinProtoField(prefix, field), keyKind, rawKey)
}

func extractFullNameFromURL(nameOrURL string) string {
	return schema.ExtractFullName(nameOrURL)
}

const defaultTypeURLPrefix = "type.googleapis.com/"

// formatTypedLabel returns the canonical label for a Tier-2 typed block:
// bare full protobuf name when using the default "type.googleapis.com/" prefix,
// or the full custom-domain URL verbatim when using a non-default prefix.
func formatTypedLabel(typeURL string, fullName string) string {
	if typeURL == "" {
		return fullName
	}
	if strings.HasPrefix(typeURL, defaultTypeURLPrefix) {
		return strings.TrimPrefix(typeURL, defaultTypeURLPrefix)
	}
	if strings.Contains(typeURL, "/") {
		return typeURL
	}
	return strings.TrimPrefix(typeURL, ".")
}

// preserveRawTypeURL preserves a custom non-default domain prefix verbatim, or
// ensures the canonical "type.googleapis.com/<full_name>" form for Tier-3 any/any_raw.
func preserveRawTypeURL(typeURL string, _ *schema.SchemaRegistry) string {
	return schema.NormalizeTypeURLPreservingDomain(typeURL)
}
