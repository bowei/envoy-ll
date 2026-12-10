package equiv

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// sortedFieldsCache caches declared fields sorted by ascending protobuf field
// number per MessageDescriptor to avoid repeated allocations during traversal.
var sortedFieldsCache sync.Map // map[protoreflect.MessageDescriptor][]protoreflect.FieldDescriptor

func getSortedFields(md protoreflect.MessageDescriptor) []protoreflect.FieldDescriptor {
	if cached, ok := sortedFieldsCache.Load(md); ok {
		return cached.([]protoreflect.FieldDescriptor)
	}
	fields := md.Fields()
	sorted := make([]protoreflect.FieldDescriptor, fields.Len())
	for i := 0; i < fields.Len(); i++ {
		sorted[i] = fields.Get(i)
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Number() < sorted[j].Number()
	})
	actual, _ := sortedFieldsCache.LoadOrStore(md, sorted)
	return actual.([]protoreflect.FieldDescriptor)
}

func collectExtensions(msg protoreflect.Message) []protoreflect.FieldDescriptor {
	var exts []protoreflect.FieldDescriptor
	msg.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if fd.IsExtension() {
			exts = append(exts, fd)
		}
		return true
	})
	sort.Slice(exts, func(i, j int) bool {
		return exts[i].Number() < exts[j].Number()
	})
	return exts
}

// CompareProtos is a convenience wrapper around CompareEnvelopes for slices of
// plain proto.Message values without UnregisteredAnyOverlays.
func CompareProtos(left, right []proto.Message, opts CompareOptions) (*EquivalenceReport, error) {
	lEnvs := make([]*schema.XDSMessage, len(left))
	for i, m := range left {
		if m != nil {
			lEnvs[i] = &schema.XDSMessage{Message: m}
		}
	}
	rEnvs := make([]*schema.XDSMessage, len(right))
	for i, m := range right {
		if m != nil {
			rEnvs[i] = &schema.XDSMessage{Message: m}
		}
	}
	return CompareEnvelopes(lEnvs, rEnvs, opts)
}

// CompareSerialized decodes two serialized Envoy xDS wire payloads (which may
// use different WireFormats, e.g. bootstrap-yaml vs bootstrap-json) via
// schema.DecodeWire and compares the resulting lossless XDSMessage envelopes.
func CompareSerialized(
	left []byte,
	leftFormat schema.WireFormat,
	right []byte,
	rightFormat schema.WireFormat,
	opts CompareOptions,
) (*EquivalenceReport, error) {
	if opts.Registry == nil {
		return nil, newEquivError(
			"E6000",
			"",
			"construct a SchemaRegistry via schema.NewRegistry and pass it in CompareOptions.Registry",
			nil,
			"missing SchemaRegistry in CompareOptions",
		)
	}

	leftEnvs, _, leftDiags := schema.DecodeWire(left, leftFormat, opts.Registry, schema.DefaultDecodeOptions())
	if diag.HasErrors(leftDiags) {
		return nil, newEquivError(
			"E6001",
			firstErrorProtoPath(leftDiags),
			"fix syntax or schema errors in the left input payload",
			nil,
			"failed to decode left serialized input (%s): %s",
			leftFormat, joinErrorMessages(leftDiags),
		)
	}

	rightEnvs, _, rightDiags := schema.DecodeWire(right, rightFormat, opts.Registry, schema.DefaultDecodeOptions())
	if diag.HasErrors(rightDiags) {
		return nil, newEquivError(
			"E6002",
			firstErrorProtoPath(rightDiags),
			"fix syntax or schema errors in the right input payload",
			nil,
			"failed to decode right serialized input (%s): %s",
			rightFormat, joinErrorMessages(rightDiags),
		)
	}

	return CompareEnvelopes(leftEnvs, rightEnvs, opts)
}

func firstErrorProtoPath(diags []diag.Diagnostic) string {
	for _, d := range diags {
		if d.Severity == diag.SeverityError && d.ProtoPath != "" {
			return d.ProtoPath
		}
	}
	return ""
}

func joinErrorMessages(diags []diag.Diagnostic) string {
	var parts []string
	for _, d := range diags {
		if d.Severity == diag.SeverityError {
			parts = append(parts, d.String())
		}
	}
	return strings.Join(parts, "; ")
}

// CompareEnvelopes implements Protobuf Semantic Equivalence (≡_xDS) over two
// slices of lossless *schema.XDSMessage envelopes according to Rules 1–10.
func CompareEnvelopes(left, right []*schema.XDSMessage, opts CompareOptions) (*EquivalenceReport, error) {
	if opts.Registry == nil {
		return nil, newEquivError(
			"E6000",
			"",
			"construct a SchemaRegistry via schema.NewRegistry and pass it in CompareOptions.Registry",
			nil,
			"missing SchemaRegistry in CompareOptions",
		)
	}

	c := &comparator{opts: opts}
	maxLen := len(left)
	if len(right) > maxLen {
		maxLen = len(right)
	}
	multi := len(left) > 1 || len(right) > 1

	for i := 0; i < maxLen; i++ {
		rootDisplay := ""
		if multi {
			rootDisplay = fmt.Sprintf("[%d]", i)
		}

		var lEnv, rEnv *schema.XDSMessage
		hasLeft := i < len(left)
		hasRight := i < len(right)
		if hasLeft {
			lEnv = left[i]
		}
		if hasRight {
			rEnv = right[i]
		}

		lIdx, err := newOverlayIndex(lEnv, rootDisplay)
		if err != nil {
			return nil, err
		}
		rIdx, err := newOverlayIndex(rEnv, rootDisplay)
		if err != nil {
			return nil, err
		}

		c.leftOv = lIdx
		c.rightOv = rIdx

		lNil := lEnv == nil || lEnv.Message == nil
		rNil := rEnv == nil || rEnv.Message == nil
		switch {
		case lNil && rNil:
			// Both absent/nil: equal unless either carries orphaned overlays (checked below).
		case lNil:
			c.addDiff(DiffEntry{
				Path:     rootDisplay,
				Kind:     DiffMissingLeft,
				Left:     "<unset>",
				Right:    summarizeEnvelope(rEnv),
				Severity: diag.SeverityError,
			})
		case rNil:
			c.addDiff(DiffEntry{
				Path:     rootDisplay,
				Kind:     DiffMissingRight,
				Left:     summarizeEnvelope(lEnv),
				Right:    "<unset>",
				Severity: diag.SeverityError,
			})
		default:
			lMsg := lEnv.Message.ProtoReflect()
			rMsg := rEnv.Message.ProtoReflect()
			lName := lMsg.Descriptor().FullName()
			rName := rMsg.Descriptor().FullName()
			if lName != rName {
				c.addDiff(DiffEntry{
					Path:     rootDisplay,
					Kind:     DiffTypeChanged,
					Left:     string(lName),
					Right:    string(rName),
					Severity: diag.SeverityError,
				})
			} else if err := c.compareMessage(lMsg, rMsg, rootDisplay, "", "", 0); err != nil {
				return nil, err
			}
		}

		// Validate any overlays not visited during traversal so corrupt or
		// dangling UnregisteredAnyOverlays never silently disappear (E6004).
		if err := lIdx.validateUnvisited(opts.Registry); err != nil {
			return nil, err
		}
		if err := rIdx.validateUnvisited(opts.Registry); err != nil {
			return nil, err
		}
	}

	return c.buildReport(maxLen), nil
}

func summarizeEnvelope(env *schema.XDSMessage) string {
	if env == nil || env.Message == nil {
		return "<nil>"
	}
	return string(env.Message.ProtoReflect().Descriptor().FullName())
}

// comparator holds traversal state for a single CompareEnvelopes execution.
type comparator struct {
	opts           CompareOptions
	leftOv         *overlayIndex
	rightOv        *overlayIndex
	diffs          []DiffEntry
	totalDiffs     int
	truncated      bool
	diags          []diag.Diagnostic
	warnedMapOrder bool
	silent         bool // true during internal permutation verification probes
}

type compSnapshot struct {
	diffLen        int
	totalDiffs     int
	truncated      bool
	diagLen        int
	warnedMapOrder bool
}

func (c *comparator) snapshot() compSnapshot {
	return compSnapshot{
		diffLen:        len(c.diffs),
		totalDiffs:     c.totalDiffs,
		truncated:      c.truncated,
		diagLen:        len(c.diags),
		warnedMapOrder: c.warnedMapOrder,
	}
}

func (c *comparator) restore(s compSnapshot) {
	c.diffs = c.diffs[:s.diffLen]
	c.totalDiffs = s.totalDiffs
	c.truncated = s.truncated
	c.diags = c.diags[:s.diagLen]
	c.warnedMapOrder = s.warnedMapOrder
}

func (c *comparator) addDiff(d DiffEntry) {
	c.totalDiffs++
	if c.silent {
		return
	}
	if len(c.diffs) >= maxReportDiffs {
		c.truncated = true
		return
	}
	c.diffs = append(c.diffs, d)
}

func (c *comparator) addDiag(d diag.Diagnostic) {
	if c.silent {
		return
	}
	c.diags = append(c.diags, d)
}

func (c *comparator) lookupLeftOverlay(relPath string) (schema.UnregisteredAnyOverlay, bool) {
	if c.silent {
		return c.leftOv.peek(relPath)
	}
	return c.leftOv.lookup(relPath)
}

func (c *comparator) lookupRightOverlay(relPath string) (schema.UnregisteredAnyOverlay, bool) {
	if c.silent {
		return c.rightOv.peek(relPath)
	}
	return c.rightOv.lookup(relPath)
}

func (c *comparator) buildReport(envelopeCount int) *EquivalenceReport {
	equivalent := true
	for _, d := range c.diffs {
		if d.Severity == diag.SeverityError {
			equivalent = false
			break
		}
	}
	if c.totalDiffs > 0 && len(c.diffs) == 0 {
		equivalent = false
	}

	var summary string
	if equivalent {
		noun := "envelopes"
		if envelopeCount == 1 {
			noun = "envelope"
		}
		summary = fmt.Sprintf("equivalent: %d %s compared, 0 differences", envelopeCount, noun)
	} else {
		noun := "differences"
		if c.totalDiffs == 1 {
			noun = "difference"
		}
		var order []DiffKind
		counts := make(map[DiffKind]int)
		for _, d := range c.diffs {
			if counts[d.Kind] == 0 {
				order = append(order, d.Kind)
			}
			counts[d.Kind]++
		}
		parts := make([]string, len(order))
		for i, k := range order {
			parts[i] = fmt.Sprintf("%d %s", counts[k], k)
		}
		summary = fmt.Sprintf("not equivalent: %d %s (%s)", c.totalDiffs, noun, strings.Join(parts, ", "))
		if c.truncated {
			summary += fmt.Sprintf(", truncated at %d differences", maxReportDiffs)
		}
	}

	return &EquivalenceReport{
		Equivalent:  equivalent,
		Differences: c.diffs,
		Diagnostics: c.diags,
		Summary:     summary,
	}
}

// --- Rule 2 & Rule 5: Deterministic Message Traversal ---

func (c *comparator) compareMessage(
	left, right protoreflect.Message,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	if depth > maxCompareDepth {
		return newEquivError(
			"E6009",
			displayPath,
			"reduce message/Any/Struct nesting depth below 128",
			nil,
			"maximum recursion depth (%d) exceeded",
			maxCompareDepth,
		)
	}

	md := left.Descriptor()
	fullName := md.FullName()

	// Dispatch well-known types & google.protobuf.Any (Rules 4, 8, 9).
	var bodyErr error
	switch fullName {
	case "google.protobuf.Any":
		return c.compareAny(left, right, displayPath, leftRelPath, rightRelPath, depth)
	case "google.protobuf.Duration":
		bodyErr = c.compareDurationBody(left, right, displayPath)
	case "google.protobuf.Timestamp":
		bodyErr = c.compareTimestampBody(left, right, displayPath)
	case "google.protobuf.Struct":
		bodyErr = c.compareStructBody(left, right, displayPath, leftRelPath, rightRelPath, depth)
	case "google.protobuf.Value":
		bodyErr = c.compareStructValueBody(left, right, displayPath, leftRelPath, rightRelPath, depth)
	case "google.protobuf.ListValue", "google.protobuf.FieldMask":
		bodyErr = c.compareSingleListWKTBody(left, right, displayPath, leftRelPath, rightRelPath, depth)
	default:
		if isWrapperType(fullName) {
			c.compareWrapperScalar(left, right, displayPath)
		} else {
			bodyErr = c.compareGeneralMessageBody(left, right, md, displayPath, leftRelPath, rightRelPath, depth)
		}
	}
	if bodyErr != nil {
		return bodyErr
	}

	// Rule 10: Unknown wire fields.
	if c.opts.CheckUnknownFields {
		if err := c.compareUnknownFields(left.GetUnknown(), right.GetUnknown(), displayPath); err != nil {
			return err
		}
	}
	return nil
}

func (c *comparator) compareGeneralMessageBody(
	left, right protoreflect.Message,
	md protoreflect.MessageDescriptor,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	fields := getSortedFields(md)
	var seenOneofs map[int]bool

	for _, fd := range fields {
		oo := fd.ContainingOneof()
		if oo != nil && !oo.IsSynthetic() {
			if seenOneofs == nil {
				seenOneofs = make(map[int]bool)
			}
			if seenOneofs[oo.Index()] {
				continue
			}
			seenOneofs[oo.Index()] = true
			if err := c.compareRealOneof(left, right, oo, displayPath, leftRelPath, rightRelPath, depth); err != nil {
				return err
			}
			continue
		}

		fieldName := string(fd.Name())
		childDisplay := joinField(displayPath, fieldName)
		childLeftRel := joinField(leftRelPath, fieldName)
		childRightRel := joinField(rightRelPath, fieldName)

		switch {
		case fd.IsMap():
			if err := c.compareMapField(left, right, fd, childDisplay, childLeftRel, childRightRel, depth); err != nil {
				return err
			}
		case fd.IsList():
			if err := c.compareListField(left, right, fd, childDisplay, childLeftRel, childRightRel, depth); err != nil {
				return err
			}
		case fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind:
			if isWrapperType(fd.Message().FullName()) {
				if err := c.compareWrapperField(left, right, fd, childDisplay); err != nil {
					return err
				}
			} else {
				if err := c.compareMessageField(left, right, fd, childDisplay, childLeftRel, childRightRel, depth); err != nil {
					return err
				}
			}
		default:
			c.compareScalarField(left, right, fd, childDisplay)
		}
	}

	// Compare any populated proto2/proto3 extension fields in ascending field-number order.
	return c.compareExtensions(left, right, displayPath, leftRelPath, rightRelPath, depth)
}

func (c *comparator) compareRealOneof(
	left, right protoreflect.Message,
	oo protoreflect.OneofDescriptor,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	lWhich := left.WhichOneof(oo)
	rWhich := right.WhichOneof(oo)
	switch {
	case lWhich == nil && rWhich == nil:
		return nil
	case lWhich == nil && rWhich != nil:
		path := joinField(displayPath, string(rWhich.Name()))
		c.addDiff(DiffEntry{
			Path:     path,
			Kind:     DiffMissingLeft,
			Left:     "<unset>",
			Right:    formatFieldValue(rWhich, right.Get(rWhich)),
			Severity: diag.SeverityError,
		})
		return nil
	case lWhich != nil && rWhich == nil:
		path := joinField(displayPath, string(lWhich.Name()))
		c.addDiff(DiffEntry{
			Path:     path,
			Kind:     DiffMissingRight,
			Left:     formatFieldValue(lWhich, left.Get(lWhich)),
			Right:    "<unset>",
			Severity: diag.SeverityError,
		})
		return nil
	case lWhich.Number() != rWhich.Number():
		path := joinField(displayPath, string(oo.Name()))
		c.addDiff(DiffEntry{
			Path:     path,
			Kind:     DiffTypeChanged,
			Left:     string(lWhich.Name()),
			Right:    string(rWhich.Name()),
			Severity: diag.SeverityError,
		})
		return nil
	default:
		name := string(lWhich.Name())
		childDisplay := joinField(displayPath, name)
		childLeftRel := joinField(leftRelPath, name)
		childRightRel := joinField(rightRelPath, name)
		if lWhich.Kind() == protoreflect.MessageKind || lWhich.Kind() == protoreflect.GroupKind {
			return c.compareMessage(
				left.Get(lWhich).Message(),
				right.Get(rWhich).Message(),
				childDisplay,
				childLeftRel,
				childRightRel,
				depth+1,
			)
		}
		lv := left.Get(lWhich)
		rv := right.Get(rWhich)
		if !scalarsEqual(lWhich, lv, rv) {
			c.addDiff(DiffEntry{
				Path:     childDisplay,
				Kind:     DiffValueChanged,
				Left:     formatScalarValue(lWhich, lv),
				Right:    formatScalarValue(rWhich, rv),
				Severity: diag.SeverityError,
			})
		}
		return nil
	}
}

func (c *comparator) compareMessageField(
	left, right protoreflect.Message,
	fd protoreflect.FieldDescriptor,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	lHas := left.Has(fd)
	rHas := right.Has(fd)
	if !lHas && !rHas {
		return nil
	}
	if !lHas && rHas {
		c.addDiff(DiffEntry{
			Path:     displayPath,
			Kind:     DiffMissingLeft,
			Left:     "<unset>",
			Right:    summarizeMessage(right.Get(fd).Message()),
			Severity: diag.SeverityError,
		})
		return nil
	}
	if lHas && !rHas {
		c.addDiff(DiffEntry{
			Path:     displayPath,
			Kind:     DiffMissingRight,
			Left:     summarizeMessage(left.Get(fd).Message()),
			Right:    "<unset>",
			Severity: diag.SeverityError,
		})
		return nil
	}
	return c.compareMessage(
		left.Get(fd).Message(),
		right.Get(fd).Message(),
		displayPath,
		leftRelPath,
		rightRelPath,
		depth+1,
	)
}

func (c *comparator) compareExtensions(
	left, right protoreflect.Message,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	lExts := collectExtensions(left)
	rExts := collectExtensions(right)
	if len(lExts) == 0 && len(rExts) == 0 {
		return nil
	}
	byNum := make(map[protoreflect.FieldNumber]protoreflect.FieldDescriptor, len(lExts)+len(rExts))
	for _, fd := range lExts {
		byNum[fd.Number()] = fd
	}
	for _, fd := range rExts {
		byNum[fd.Number()] = fd
	}
	all := make([]protoreflect.FieldDescriptor, 0, len(byNum))
	for _, fd := range byNum {
		all = append(all, fd)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Number() < all[j].Number() })

	for _, fd := range all {
		name := fd.TextName()
		childDisplay := joinField(displayPath, name)
		childLeftRel := joinField(leftRelPath, name)
		childRightRel := joinField(rightRelPath, name)
		switch {
		case fd.IsList():
			if err := c.compareListField(left, right, fd, childDisplay, childLeftRel, childRightRel, depth); err != nil {
				return err
			}
		case fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind:
			if isWrapperType(fd.Message().FullName()) {
				if err := c.compareWrapperField(left, right, fd, childDisplay); err != nil {
					return err
				}
			} else {
				if err := c.compareMessageField(left, right, fd, childDisplay, childLeftRel, childRightRel, depth); err != nil {
					return err
				}
			}
		default:
			c.compareScalarField(left, right, fd, childDisplay)
		}
	}
	return nil
}

// --- Rule 3: Scalar Comparison ---

func (c *comparator) compareScalarField(
	left, right protoreflect.Message,
	fd protoreflect.FieldDescriptor,
	displayPath string,
) {
	if fd.HasPresence() {
		lHas := left.Has(fd)
		rHas := right.Has(fd)
		if !lHas && !rHas {
			return
		}
		if !lHas && rHas {
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffMissingLeft,
				Left:     "<unset>",
				Right:    formatScalarValue(fd, right.Get(fd)),
				Severity: diag.SeverityError,
			})
			return
		}
		if lHas && !rHas {
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffMissingRight,
				Left:     formatScalarValue(fd, left.Get(fd)),
				Right:    "<unset>",
				Severity: diag.SeverityError,
			})
			return
		}
	}

	lv := left.Get(fd)
	rv := right.Get(fd)
	if !scalarsEqual(fd, lv, rv) {
		c.addDiff(DiffEntry{
			Path:     displayPath,
			Kind:     DiffValueChanged,
			Left:     formatScalarValue(fd, lv),
			Right:    formatScalarValue(fd, rv),
			Severity: diag.SeverityError,
		})
	}
}

func scalarsEqual(fd protoreflect.FieldDescriptor, lv, rv protoreflect.Value) bool {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return lv.Bool() == rv.Bool()
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return int32(lv.Int()) == int32(rv.Int())
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return lv.Int() == rv.Int()
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return uint32(lv.Uint()) == uint32(rv.Uint())
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return lv.Uint() == rv.Uint()
	case protoreflect.FloatKind:
		la, ra := float32(lv.Float()), float32(rv.Float())
		if math.IsNaN(float64(la)) && math.IsNaN(float64(ra)) {
			return true
		}
		if math.IsNaN(float64(la)) || math.IsNaN(float64(ra)) {
			return false
		}
		return math.Float32bits(la) == math.Float32bits(ra)
	case protoreflect.DoubleKind:
		la, ra := lv.Float(), rv.Float()
		if math.IsNaN(la) && math.IsNaN(ra) {
			return true
		}
		if math.IsNaN(la) || math.IsNaN(ra) {
			return false
		}
		return math.Float64bits(la) == math.Float64bits(ra)
	case protoreflect.StringKind:
		return lv.String() == rv.String()
	case protoreflect.BytesKind:
		return bytes.Equal(lv.Bytes(), rv.Bytes())
	case protoreflect.EnumKind:
		return lv.Enum() == rv.Enum()
	default:
		return lv.Equal(rv)
	}
}

func formatScalarValue(fd protoreflect.FieldDescriptor, v protoreflect.Value) string {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return strconv.FormatBool(v.Bool())
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return strconv.FormatInt(v.Int(), 10)
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return strconv.FormatUint(v.Uint(), 10)
	case protoreflect.FloatKind:
		f := float32(v.Float())
		if math.IsNaN(float64(f)) {
			return "NaN"
		}
		if f == 0 {
			if math.Signbit(float64(f)) {
				return "-0.0"
			}
			return "0.0"
		}
		return strconv.FormatFloat(float64(f), 'g', -1, 32)
	case protoreflect.DoubleKind:
		f := v.Float()
		if math.IsNaN(f) {
			return "NaN"
		}
		if f == 0 {
			if math.Signbit(f) {
				return "-0.0"
			}
			return "0.0"
		}
		return strconv.FormatFloat(f, 'g', -1, 64)
	case protoreflect.StringKind:
		return encodeJSONString(v.String())
	case protoreflect.BytesKind:
		return formatBytesPreview(v.Bytes())
	case protoreflect.EnumKind:
		n := v.Enum()
		if fd.Enum() != nil {
			if ev := fd.Enum().Values().ByNumber(n); ev != nil {
				return string(ev.Name())
			}
		}
		return fmt.Sprintf("enum(%d)", n)
	default:
		return v.String()
	}
}

func formatFieldValue(fd protoreflect.FieldDescriptor, v protoreflect.Value) string {
	if fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
		return summarizeMessage(v.Message())
	}
	return formatScalarValue(fd, v)
}

func summarizeMessage(msg protoreflect.Message) string {
	md := msg.Descriptor()
	fullName := md.FullName()
	if isWrapperType(fullName) {
		return formatWrapperValue(msg)
	}
	if fullName == "google.protobuf.Duration" {
		if total, err := readDuration(msg, ""); err == nil {
			return formatDurationNanos(total)
		}
	}
	if fullName == "google.protobuf.Timestamp" {
		if secs, nanos, err := readTimestamp(msg, ""); err == nil {
			return formatTimestamp(secs, nanos)
		}
	}
	if fullName == "google.protobuf.Any" {
		typeURL, _ := readAnyFields(msg)
		if typeURL != "" {
			return fmt.Sprintf("Any(%s)", typeURL)
		}
		return "Any{}"
	}
	// Check if message has any populated fields.
	populated := 0
	msg.Range(func(_ protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		populated++
		return false
	})
	if populated == 0 && len(msg.GetUnknown()) == 0 {
		return "{}"
	}
	if label := extractMessageLabel(msg); label != "" {
		return fmt.Sprintf("%s{%s}", md.Name(), label)
	}
	return fmt.Sprintf("%s{...}", md.Name())
}

// --- Rule 6: Repeated Fields (Order-Sensitive + Permutation Detection) ---

func (c *comparator) compareListField(
	left, right protoreflect.Message,
	fd protoreflect.FieldDescriptor,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	lList := left.Get(fd).List()
	rList := right.Get(fd).List()
	p, q := lList.Len(), rList.Len()
	if p == 0 && q == 0 {
		return nil
	}

	isMsg := fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind
	minLen := p
	if q < minLen {
		minLen = q
	}

	snap := c.snapshot()
	for i := 0; i < minLen; i++ {
		elemDisplay := joinIndex(displayPath, i)
		elemLeftRel := joinIndex(leftRelPath, i)
		elemRightRel := joinIndex(rightRelPath, i)
		if isMsg {
			if err := c.compareMessage(
				lList.Get(i).Message(),
				rList.Get(i).Message(),
				elemDisplay,
				elemLeftRel,
				elemRightRel,
				depth+1,
			); err != nil {
				return err
			}
		} else {
			lv := lList.Get(i)
			rv := rList.Get(i)
			if !scalarsEqual(fd, lv, rv) {
				c.addDiff(DiffEntry{
					Path:     elemDisplay,
					Kind:     DiffValueChanged,
					Left:     formatScalarValue(fd, lv),
					Right:    formatScalarValue(fd, rv),
					Severity: diag.SeverityError,
				})
			}
		}
	}

	if p == q {
		// Fast path: all elements equivalent in-order (zero fingerprinting allocations).
		if c.totalDiffs == snap.totalDiffs {
			return nil
		}
		// Permutation detection (Rule 6), bounded by maxPermutationLen.
		if !c.silent && p > 1 && p <= maxPermutationLen {
			isPerm, err := c.isListPermutation(fd, lList, rList, leftRelPath, rightRelPath, depth+1)
			if err != nil {
				return err
			}
			if isPerm {
				c.restore(snap)
				c.addDiff(DiffEntry{
					Path:     displayPath,
					Kind:     DiffOrderChanged,
					Left:     formatListOrderSummary(fd, lList),
					Right:    formatListOrderSummary(fd, rList),
					Severity: diag.SeverityError,
				})
				return nil
			}
		}
		return nil
	}

	// Trailing missing elements on left or right.
	for i := minLen; i < q; i++ {
		c.addDiff(DiffEntry{
			Path:     joinIndex(displayPath, i),
			Kind:     DiffMissingLeft,
			Left:     "<unset>",
			Right:    formatFieldValue(fd, rList.Get(i)),
			Severity: diag.SeverityError,
		})
	}
	for i := minLen; i < p; i++ {
		c.addDiff(DiffEntry{
			Path:     joinIndex(displayPath, i),
			Kind:     DiffMissingRight,
			Left:     formatFieldValue(fd, lList.Get(i)),
			Right:    "<unset>",
			Severity: diag.SeverityError,
		})
	}
	return nil
}

// isPermutation checks whether two equal-length sequences are exact multiset
// permutations by bucketing elements via structural hash and verifying 1-to-1
// semantic equality within each bucket.
func isPermutation(
	n int,
	hashLeft, hashRight func(i int) (structHash, error),
	eq func(li, ri int) (bool, error),
) (bool, error) {
	lBuckets := make(map[structHash][]int, n)
	rBuckets := make(map[structHash][]int, n)
	for i := 0; i < n; i++ {
		lh, err := hashLeft(i)
		if err != nil {
			return false, err
		}
		lBuckets[lh] = append(lBuckets[lh], i)

		rh, err := hashRight(i)
		if err != nil {
			return false, err
		}
		rBuckets[rh] = append(rBuckets[rh], i)
	}
	if len(lBuckets) != len(rBuckets) {
		return false, nil
	}
	for h, lIdxs := range lBuckets {
		rIdxs := rBuckets[h]
		if len(lIdxs) != len(rIdxs) {
			return false, nil
		}
		used := make([]bool, len(rIdxs))
		for _, li := range lIdxs {
			matched := false
			for j, ri := range rIdxs {
				if used[j] {
					continue
				}
				same, err := eq(li, ri)
				if err != nil {
					return false, err
				}
				if same {
					used[j] = true
					matched = true
					break
				}
			}
			if !matched {
				return false, nil
			}
		}
	}
	return true, nil
}

func (c *comparator) isListPermutation(
	fd protoreflect.FieldDescriptor,
	lList, rList protoreflect.List,
	leftRelPath, rightRelPath string,
	depth int,
) (bool, error) {
	isMsg := fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind
	return isPermutation(
		lList.Len(),
		func(i int) (structHash, error) {
			return hashListElement(fd, lList.Get(i), c.leftOv, joinIndex(leftRelPath, i), c.opts, depth)
		},
		func(i int) (structHash, error) {
			return hashListElement(fd, rList.Get(i), c.rightOv, joinIndex(rightRelPath, i), c.opts, depth)
		},
		func(li, ri int) (bool, error) {
			if isMsg {
				return c.messagesEqualSilent(
					lList.Get(li).Message(),
					rList.Get(ri).Message(),
					joinIndex(leftRelPath, li),
					joinIndex(rightRelPath, ri),
					depth,
				)
			}
			return scalarsEqual(fd, lList.Get(li), rList.Get(ri)), nil
		},
	)
}

func (c *comparator) messagesEqualSilent(
	left, right protoreflect.Message,
	leftRelPath, rightRelPath string,
	depth int,
) (bool, error) {
	probe := &comparator{
		opts:    c.opts,
		leftOv:  c.leftOv,
		rightOv: c.rightOv,
		silent:  true,
	}
	if err := probe.compareMessage(left, right, "", leftRelPath, rightRelPath, depth); err != nil {
		return false, err
	}
	return probe.totalDiffs == 0, nil
}

func formatListOrderSummary(fd protoreflect.FieldDescriptor, list protoreflect.List) string {
	n := list.Len()
	isMsg := fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind
	parts := make([]string, n)
	for i := 0; i < n; i++ {
		var label string
		if isMsg {
			label = extractMessageLabel(list.Get(i).Message())
			if label == "" {
				label = summarizeMessage(list.Get(i).Message())
			}
		} else {
			if fd.Kind() == protoreflect.StringKind {
				label = list.Get(i).String()
			} else {
				label = formatScalarValue(fd, list.Get(i))
			}
		}
		parts[i] = fmt.Sprintf("%d:%s", i, label)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func extractMessageLabel(msg protoreflect.Message) string {
	md := msg.Descriptor()
	if md.FullName() == "google.protobuf.Any" {
		typeURL, _ := readAnyFields(msg)
		if idx := strings.LastIndexByte(typeURL, '/'); idx >= 0 {
			return typeURL[idx+1:]
		}
		return typeURL
	}
	fields := md.Fields()
	for _, candidate := range []protoreflect.Name{"name", "cluster_name", "stat_prefix", "prefix", "path", "id", "key"} {
		if fd := fields.ByName(candidate); fd != nil && fd.Kind() == protoreflect.StringKind && !fd.IsList() && !fd.IsMap() {
			if s := msg.Get(fd).String(); s != "" {
				return s
			}
		}
	}
	return ""
}

// --- Rule 7: Map Fields (Order-Insensitive Sorted-Key Comparison) ---

func (c *comparator) compareMapField(
	left, right protoreflect.Message,
	fd protoreflect.FieldDescriptor,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	lMap := left.Get(fd).Map()
	rMap := right.Get(fd).Map()
	if lMap.Len() == 0 && rMap.Len() == 0 {
		return nil
	}

	if !c.opts.IgnoreMapKeyOrder && !c.warnedMapOrder {
		c.warnedMapOrder = true
		c.addDiag(diag.Diagnostic{
			Code:      "W6001",
			Severity:  diag.SeverityWarning,
			Message:   "IgnoreMapKeyOrder == false is unsupported for Go protoreflect.Map; falling back to deterministic sorted-key comparison",
			ProtoPath: displayPath,
			Hint:      "use DefaultCompareOptions (IgnoreMapKeyOrder: true)",
		})
	}

	keyKind := fd.MapKey().Kind()
	valFD := fd.MapValue()

	keySet := make(map[any]protoreflect.MapKey, lMap.Len()+rMap.Len())
	lMap.Range(func(k protoreflect.MapKey, _ protoreflect.Value) bool {
		keySet[k.Interface()] = k
		return true
	})
	rMap.Range(func(k protoreflect.MapKey, _ protoreflect.Value) bool {
		keySet[k.Interface()] = k
		return true
	})

	keys := make([]protoreflect.MapKey, 0, len(keySet))
	for _, k := range keySet {
		keys = append(keys, k)
	}
	sortMapKeys(keyKind, keys)

	isMsg := valFD.Kind() == protoreflect.MessageKind || valFD.Kind() == protoreflect.GroupKind
	for _, k := range keys {
		lHas := lMap.Has(k)
		rHas := rMap.Has(k)
		elemDisplay := joinMapKey(displayPath, keyKind, k)
		elemLeftRel := joinMapKey(leftRelPath, keyKind, k)
		elemRightRel := joinMapKey(rightRelPath, keyKind, k)

		switch {
		case !lHas && rHas:
			c.addDiff(DiffEntry{
				Path:     elemDisplay,
				Kind:     DiffMissingLeft,
				Left:     "<unset>",
				Right:    formatFieldValue(valFD, rMap.Get(k)),
				Severity: diag.SeverityError,
			})
		case lHas && !rHas:
			c.addDiff(DiffEntry{
				Path:     elemDisplay,
				Kind:     DiffMissingRight,
				Left:     formatFieldValue(valFD, lMap.Get(k)),
				Right:    "<unset>",
				Severity: diag.SeverityError,
			})
		default:
			if isMsg {
				if err := c.compareMessage(
					lMap.Get(k).Message(),
					rMap.Get(k).Message(),
					elemDisplay,
					elemLeftRel,
					elemRightRel,
					depth+1,
				); err != nil {
					return err
				}
			} else {
				lv := lMap.Get(k)
				rv := rMap.Get(k)
				if !scalarsEqual(valFD, lv, rv) {
					c.addDiff(DiffEntry{
						Path:     elemDisplay,
						Kind:     DiffValueChanged,
						Left:     formatScalarValue(valFD, lv),
						Right:    formatScalarValue(valFD, rv),
						Severity: diag.SeverityError,
					})
				}
			}
		}
	}
	return nil
}

func sortMapKeys(kind protoreflect.Kind, keys []protoreflect.MapKey) {
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		switch kind {
		case protoreflect.StringKind:
			return a.String() < b.String()
		case protoreflect.BoolKind:
			return !a.Bool() && b.Bool()
		case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
			protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
			return a.Int() < b.Int()
		case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
			protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
			return a.Uint() < b.Uint()
		default:
			return a.String() < b.String()
		}
	})
}
