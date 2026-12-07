package equiv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/anypb"
)

// overlayIndex indexes an envelope's UnregisteredAnys by canonical
// envelope-relative ProtoPath and tracks visited entries for E6004 detection.
type overlayIndex struct {
	rootDisplay string
	msg         proto.Message
	ordered     []schema.UnregisteredAnyOverlay
	byPath      map[string]schema.UnregisteredAnyOverlay
	visited     map[string]bool
}

func newOverlayIndex(env *schema.XDSMessage, rootDisplay string) (*overlayIndex, error) {
	idx := &overlayIndex{
		rootDisplay: rootDisplay,
		byPath:      make(map[string]schema.UnregisteredAnyOverlay),
		visited:     make(map[string]bool),
	}
	if env == nil {
		return idx, nil
	}
	idx.msg = env.Message
	if len(env.UnregisteredAnys) == 0 {
		return idx, nil
	}
	idx.ordered = make([]schema.UnregisteredAnyOverlay, len(env.UnregisteredAnys))
	copy(idx.ordered, env.UnregisteredAnys)
	sort.Slice(idx.ordered, func(i, j int) bool {
		return idx.ordered[i].ProtoPath < idx.ordered[j].ProtoPath
	})
	for _, ov := range idx.ordered {
		if _, dup := idx.byPath[ov.ProtoPath]; dup {
			return nil, newEquivError(
				"E6004",
				joinOverlayDisplayPath(rootDisplay, ov.ProtoPath),
				"remove duplicate UnregisteredAnyOverlay entries for the same ProtoPath",
				nil,
				"duplicate UnregisteredAnyOverlay at ProtoPath %q",
				ov.ProtoPath,
			)
		}
		idx.byPath[ov.ProtoPath] = ov
	}
	return idx, nil
}

func (idx *overlayIndex) lookup(relPath string) (schema.UnregisteredAnyOverlay, bool) {
	if idx == nil {
		return schema.UnregisteredAnyOverlay{}, false
	}
	ov, ok := idx.byPath[relPath]
	if ok {
		idx.visited[relPath] = true
	}
	return ov, ok
}

func (idx *overlayIndex) peek(relPath string) (schema.UnregisteredAnyOverlay, bool) {
	if idx == nil {
		return schema.UnregisteredAnyOverlay{}, false
	}
	ov, ok := idx.byPath[relPath]
	return ov, ok
}

func joinOverlayDisplayPath(rootDisplay, relPath string) string {
	if rootDisplay == "" {
		return relPath
	}
	if relPath == "" {
		return rootDisplay
	}
	return rootDisplay + "." + relPath
}

// validateUnvisited verifies every UnregisteredAnyOverlay that was not directly
// visited during comparison against its own envelope's proto.Message. Overlays
// inside a valid one-sided subtree succeed; dangling/corrupt paths abort with
// fatal E6004.
func (idx *overlayIndex) validateUnvisited(reg *schema.SchemaRegistry) error {
	if idx == nil || len(idx.ordered) == 0 {
		return nil
	}
	for _, ov := range idx.ordered {
		if idx.visited[ov.ProtoPath] {
			continue
		}
		dPath := joinOverlayDisplayPath(idx.rootDisplay, ov.ProtoPath)
		if idx.msg == nil {
			return newEquivError(
				"E6004",
				dPath,
				"ensure every UnregisteredAnyOverlay ProtoPath references a present google.protobuf.Any in XDSMessage.Message",
				nil,
				"orphaned UnregisteredAnyOverlay at %q: envelope Message is nil",
				ov.ProtoPath,
			)
		}
		if err := validateOverlayAgainstMessage(idx.msg.ProtoReflect(), ov, reg, dPath); err != nil {
			return err
		}
	}
	return nil
}

func validateOverlayAgainstMessage(
	root protoreflect.Message,
	ov schema.UnregisteredAnyOverlay,
	reg *schema.SchemaRegistry,
	displayPath string,
) error {
	steps, err := parseOverlayPath(ov.ProtoPath)
	if err != nil {
		return newEquivError(
			"E6004",
			displayPath,
			"ensure UnregisteredAnyOverlay.ProtoPath uses canonical snake_case protobuf path syntax",
			err,
			"invalid UnregisteredAnyOverlay ProtoPath %q: %v",
			ov.ProtoPath, err,
		)
	}
	return walkOverlaySteps(root, steps, ov, reg, displayPath, 0)
}

func walkOverlaySteps(
	msg protoreflect.Message,
	steps []overlayPathStep,
	ov schema.UnregisteredAnyOverlay,
	reg *schema.SchemaRegistry,
	displayPath string,
	depth int,
) error {
	if depth > maxCompareDepth {
		return newEquivError(
			"E6009",
			displayPath,
			"reduce nesting depth below 128",
			nil,
			"maximum recursion depth (%d) exceeded while validating overlay path %q",
			maxCompareDepth, ov.ProtoPath,
		)
	}
	md := msg.Descriptor()
	if md.FullName() == "google.protobuf.Any" {
		typeURL, valBytes := readAnyFields(msg)
		if len(steps) == 0 {
			if typeURL == "" && ov.TypeURL != "" {
				return newEquivError(
					"E6004",
					displayPath,
					"ensure placeholder Any.TypeUrl matches UnregisteredAnyOverlay.TypeURL",
					nil,
					"orphaned UnregisteredAnyOverlay at %q: target Any has empty type_url",
					ov.ProtoPath,
				)
			}
			if ov.TypeURL != "" && reg.NormalizeTypeURL(typeURL) != reg.NormalizeTypeURL(ov.TypeURL) {
				return newEquivError(
					"E6004",
					displayPath,
					"ensure placeholder Any.TypeUrl matches UnregisteredAnyOverlay.TypeURL",
					nil,
					"corrupt UnregisteredAnyOverlay at %q: placeholder type_url %q != overlay type_url %q",
					ov.ProtoPath, typeURL, ov.TypeURL,
				)
			}
			return nil
		}
		// Intermediate registered Any: unpack and continue walking steps.
		normURL := reg.NormalizeTypeURL(typeURL)
		mt, ok := reg.FindMessageByURL(normURL)
		if !ok {
			return newEquivError(
				"E6004",
				displayPath,
				"supply --descriptor-set for intermediate Any type or fix overlay ProtoPath",
				nil,
				"orphaned UnregisteredAnyOverlay at %q: intermediate Any %q is not registered",
				ov.ProtoPath, normURL,
			)
		}
		child := mt.New().Interface()
		if err := (proto.UnmarshalOptions{Resolver: reg.ExtensionResolver()}).Unmarshal(valBytes, child); err != nil {
			return newEquivError(
				"E6005",
				displayPath,
				"verify protobuf wire encoding of intermediate Any payload",
				err,
				"failed to unmarshal intermediate Any %q: %v",
				normURL, err,
			)
		}
		return walkOverlaySteps(child.ProtoReflect(), steps, ov, reg, displayPath, depth+1)
	}

	if len(steps) == 0 || steps[0].kind != ovStepField {
		return newEquivError(
			"E6004",
			displayPath,
			"ensure UnregisteredAnyOverlay.ProtoPath terminates at a google.protobuf.Any field",
			nil,
			"orphaned UnregisteredAnyOverlay at %q: path terminates at %s instead of google.protobuf.Any",
			ov.ProtoPath, md.FullName(),
		)
	}

	fd := md.Fields().ByName(protoreflect.Name(steps[0].field))
	if fd == nil {
		return newEquivError(
			"E6004",
			displayPath,
			"ensure UnregisteredAnyOverlay.ProtoPath references valid snake_case proto fields",
			nil,
			"orphaned UnregisteredAnyOverlay at %q: field %q does not exist on %s",
			ov.ProtoPath, steps[0].field, md.FullName(),
		)
	}

	switch {
	case fd.IsList():
		if len(steps) < 2 || steps[1].kind != ovStepListIndex || fd.Kind() != protoreflect.MessageKind {
			return newEquivError(
				"E6004",
				displayPath,
				"ensure repeated field segment in ProtoPath includes a valid list index",
				nil,
				"orphaned UnregisteredAnyOverlay at %q: invalid list segment for %q",
				ov.ProtoPath, steps[0].field,
			)
		}
		list := msg.Get(fd).List()
		idx := steps[1].listIndex
		if idx < 0 || idx >= list.Len() {
			return newEquivError(
				"E6004",
				displayPath,
				"ensure list index in UnregisteredAnyOverlay.ProtoPath is within bounds",
				nil,
				"orphaned UnregisteredAnyOverlay at %q: list index %d out of range for %q (len=%d)",
				ov.ProtoPath, idx, steps[0].field, list.Len(),
			)
		}
		return walkOverlaySteps(list.Get(idx).Message(), steps[2:], ov, reg, displayPath, depth+1)

	case fd.IsMap():
		if len(steps) < 2 || (steps[1].kind != ovStepMapKey && steps[1].kind != ovStepListIndex) || fd.MapValue().Kind() != protoreflect.MessageKind {
			return newEquivError(
				"E6004",
				displayPath,
				"ensure map field segment in ProtoPath includes a valid map key",
				nil,
				"orphaned UnregisteredAnyOverlay at %q: invalid map segment for %q",
				ov.ProtoPath, steps[0].field,
			)
		}
		mk, err := parseMapKeyFromString(fd.MapKey().Kind(), steps[1].mapKeyRaw)
		if err != nil {
			return newEquivError(
				"E6004",
				displayPath,
				"ensure map key in UnregisteredAnyOverlay.ProtoPath matches map key type",
				err,
				"orphaned UnregisteredAnyOverlay at %q: invalid map key %q for %q",
				ov.ProtoPath, steps[1].mapKeyRaw, steps[0].field,
			)
		}
		m := msg.Get(fd).Map()
		if !m.Has(mk) {
			return newEquivError(
				"E6004",
				displayPath,
				"ensure map key in UnregisteredAnyOverlay.ProtoPath exists in message",
				nil,
				"orphaned UnregisteredAnyOverlay at %q: map key %q not present in %q",
				ov.ProtoPath, steps[1].mapKeyRaw, steps[0].field,
			)
		}
		return walkOverlaySteps(m.Get(mk).Message(), steps[2:], ov, reg, displayPath, depth+1)

	case fd.Kind() == protoreflect.MessageKind:
		if !msg.Has(fd) {
			return newEquivError(
				"E6004",
				displayPath,
				"ensure UnregisteredAnyOverlay.ProtoPath references a populated message field",
				nil,
				"orphaned UnregisteredAnyOverlay at %q: field %q is unset on %s",
				ov.ProtoPath, steps[0].field, md.FullName(),
			)
		}
		return walkOverlaySteps(msg.Get(fd).Message(), steps[1:], ov, reg, displayPath, depth+1)

	default:
		return newEquivError(
			"E6004",
			displayPath,
			"ensure UnregisteredAnyOverlay.ProtoPath traverses message fields",
			nil,
			"orphaned UnregisteredAnyOverlay at %q: non-message field %q on %s",
			ov.ProtoPath, steps[0].field, md.FullName(),
		)
	}
}

func readAnyFields(msg protoreflect.Message) (string, []byte) {
	if a, ok := msg.Interface().(*anypb.Any); ok {
		return a.GetTypeUrl(), a.GetValue()
	}
	fields := msg.Descriptor().Fields()
	var typeURL string
	var val []byte
	if fd := fields.ByNumber(1); fd != nil {
		typeURL = msg.Get(fd).String()
	}
	if fd := fields.ByNumber(2); fd != nil {
		val = msg.Get(fd).Bytes()
	}
	return typeURL, val
}

// --- Rule 8: Recursive google.protobuf.Any Comparison ---

func (c *comparator) compareAny(
	left, right protoreflect.Message,
	displayPath, leftRelPath, rightRelPath string,
	depth int,
) error {
	if c.opts.CheckUnknownFields {
		if err := c.compareUnknownFields(left.GetUnknown(), right.GetUnknown(), displayPath); err != nil {
			return err
		}
	}

	leftRawURL, leftVal := readAnyFields(left)
	rightRawURL, rightVal := readAnyFields(right)

	leftURL := c.opts.Registry.NormalizeTypeURL(leftRawURL)
	rightURL := c.opts.Registry.NormalizeTypeURL(rightRawURL)

	leftOvl, hasLeftOvl := c.lookupLeftOverlay(leftRelPath)
	rightOvl, hasRightOvl := c.lookupRightOverlay(rightRelPath)

	// Verify overlay TypeURL consistency if an overlay is attached.
	if hasLeftOvl && leftOvl.TypeURL != "" && leftURL != "" && c.opts.Registry.NormalizeTypeURL(leftOvl.TypeURL) != leftURL {
		return newEquivError(
			"E6004",
			displayPath,
			"ensure placeholder Any.TypeUrl matches UnregisteredAnyOverlay.TypeURL",
			nil,
			"left UnregisteredAnyOverlay type_url %q disagrees with Any.type_url %q",
			leftOvl.TypeURL, leftRawURL,
		)
	}
	if hasRightOvl && rightOvl.TypeURL != "" && rightURL != "" && c.opts.Registry.NormalizeTypeURL(rightOvl.TypeURL) != rightURL {
		return newEquivError(
			"E6004",
			displayPath,
			"ensure placeholder Any.TypeUrl matches UnregisteredAnyOverlay.TypeURL",
			nil,
			"right UnregisteredAnyOverlay type_url %q disagrees with Any.type_url %q",
			rightOvl.TypeURL, rightRawURL,
		)
	}

	if leftURL != rightURL {
		c.addDiff(DiffEntry{
			Path:     displayPath,
			Kind:     DiffTypeChanged,
			Left:     formatTypeURL(leftURL),
			Right:    formatTypeURL(rightURL),
			Severity: diag.SeverityError,
		})
		return nil
	}

	// Empty Any (no type_url on either side).
	if leftURL == "" {
		if !bytes.Equal(leftVal, rightVal) {
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffValueChanged,
				Left:     formatBytesPreview(leftVal),
				Right:    formatBytesPreview(rightVal),
				Severity: diag.SeverityError,
			})
		}
		return nil
	}

	// Case A: Registered Type (includes built-in Envoy v3, TypedStruct v3/udpa v1,
	// and dynamically loaded --descriptor-set types).
	if mt, ok := c.opts.Registry.FindMessageByURL(leftURL); ok {
		leftUnpacked, err := unpackRegisteredAny(mt, leftVal, hasLeftOvl, leftOvl, c.opts.Registry, displayPath, "left")
		if err != nil {
			return err
		}
		rightUnpacked, err := unpackRegisteredAny(mt, rightVal, hasRightOvl, rightOvl, c.opts.Registry, displayPath, "right")
		if err != nil {
			return err
		}
		return c.compareMessage(
			leftUnpacked.ProtoReflect(),
			rightUnpacked.ProtoReflect(),
			displayPath,
			leftRelPath,
			rightRelPath,
			depth+1,
		)
	}

	// Case B: Both sides hold UnregisteredAnyOverlay JSON payloads.
	if hasLeftOvl && hasRightOvl {
		lAST, err := parseJSONOverlay(leftOvl.RawJSON, displayPath, "left")
		if err != nil {
			return err
		}
		rAST, err := parseJSONOverlay(rightOvl.RawJSON, displayPath, "right")
		if err != nil {
			return err
		}
		return c.compareJSONNode(lAST, rAST, displayPath, depth+1)
	}

	// Case C: Both sides hold unregistered binary Any payloads (any_raw).
	if !hasLeftOvl && !hasRightOvl {
		if !bytes.Equal(leftVal, rightVal) {
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffValueChanged,
				Left:     formatBytesPreview(leftVal),
				Right:    formatBytesPreview(rightVal),
				Severity: diag.SeverityError,
			})
			c.addDiag(diag.Diagnostic{
				Code:      "W6003",
				Severity:  diag.SeverityWarning,
				Message:   fmt.Sprintf("unregistered binary Any %q compared by opaque wire bytes", leftURL),
				ProtoPath: displayPath,
				Hint:      "supply --descriptor-set for structural comparison of this extension",
			})
		}
		return nil
	}

	// Case D: Mixed unregistered representation (JSON overlay vs binary any_raw).
	leftRepr := "unregistered_binary_any"
	rightRepr := "unregistered_binary_any"
	if hasLeftOvl {
		leftRepr = "unregistered_json_any"
	}
	if hasRightOvl {
		rightRepr = "unregistered_json_any"
	}
	c.addDiff(DiffEntry{
		Path:     displayPath,
		Kind:     DiffTypeChanged,
		Left:     leftRepr,
		Right:    rightRepr,
		Severity: diag.SeverityError,
	})
	c.addDiag(diag.Diagnostic{
		Code:      "W6004",
		Severity:  diag.SeverityWarning,
		Message:   fmt.Sprintf("mixed unregistered Any representations (%s vs %s) for %q cannot be compared without a descriptor", leftRepr, rightRepr, leftURL),
		ProtoPath: displayPath,
		Hint:      "supply --descriptor-set so both sides can be decoded and compared structurally",
	})
	return nil
}

func formatTypeURL(u string) string {
	if u == "" {
		return "<empty>"
	}
	return u
}

type combinedResolver struct {
	protoregistry.MessageTypeResolver
	protoregistry.ExtensionTypeResolver
}

func unpackRegisteredAny(
	mt protoreflect.MessageType,
	valBytes []byte,
	hasOverlay bool,
	ov schema.UnregisteredAnyOverlay,
	reg *schema.SchemaRegistry,
	displayPath string,
	side string,
) (proto.Message, error) {
	msg := mt.New().Interface()
	if hasOverlay {
		raw := bytes.TrimSpace(ov.RawJSON)
		if len(raw) == 0 {
			raw = []byte("{}")
		}
		unm := protojson.UnmarshalOptions{
			Resolver: combinedResolver{
				MessageTypeResolver:   reg.Resolver(),
				ExtensionTypeResolver: reg.ExtensionResolver(),
			},
			DiscardUnknown: false,
		}
		if err := unm.Unmarshal(raw, msg); err != nil {
			return nil, newEquivError(
				"E6005",
				displayPath,
				"verify that the JSON overlay conforms to the registered protobuf schema",
				err,
				"failed to unmarshal %s registered Any overlay for %s: %v",
				side, mt.Descriptor().FullName(), err,
			)
		}
		return msg, nil
	}
	unm := proto.UnmarshalOptions{
		Resolver: reg.ExtensionResolver(),
	}
	if err := unm.Unmarshal(valBytes, msg); err != nil {
		return nil, newEquivError(
			"E6005",
			displayPath,
			"verify that google.protobuf.Any.value contains valid protobuf wire bytes",
			err,
			"failed to unmarshal %s registered Any payload for %s: %v",
			side, mt.Descriptor().FullName(), err,
		)
	}
	return msg, nil
}

// --- Canonical JSON AST for UnregisteredAnyOverlay (big.Rat exact numbers) ---

type jsonKind uint8

const (
	jsonNull jsonKind = iota
	jsonBool
	jsonNumber
	jsonString
	jsonArray
	jsonObject
)

func (k jsonKind) String() string {
	switch k {
	case jsonNull:
		return "null"
	case jsonBool:
		return "bool"
	case jsonNumber:
		return "number"
	case jsonString:
		return "string"
	case jsonArray:
		return "array"
	case jsonObject:
		return "object"
	default:
		return "unknown"
	}
}

type jsonNode struct {
	kind    jsonKind
	boolVal bool
	numRaw  string
	numRat  *big.Rat
	strVal  string
	elems   []*jsonNode
	fields  map[string]*jsonNode
}

func (n *jsonNode) summary() string {
	switch n.kind {
	case jsonNull:
		return "null"
	case jsonBool:
		return strconv.FormatBool(n.boolVal)
	case jsonNumber:
		return n.numRaw
	case jsonString:
		return encodeJSONString(n.strVal)
	case jsonArray:
		return fmt.Sprintf("[len=%d]", len(n.elems))
	case jsonObject:
		return fmt.Sprintf("{keys=%d}", len(n.fields))
	default:
		return "<unknown>"
	}
}

func (n *jsonNode) elemLabel() string {
	switch n.kind {
	case jsonNull:
		return "null"
	case jsonBool:
		return strconv.FormatBool(n.boolVal)
	case jsonNumber:
		return n.numRaw
	case jsonString:
		return n.strVal
	case jsonObject:
		for _, k := range []string{"name", "id", "key", "type"} {
			if child, ok := n.fields[k]; ok && child.kind == jsonString && child.strVal != "" {
				return child.strVal
			}
		}
		return fmt.Sprintf("{keys=%d}", len(n.fields))
	case jsonArray:
		return fmt.Sprintf("[len=%d]", len(n.elems))
	default:
		return "?"
	}
}

func parseJSONOverlay(raw json.RawMessage, displayPath, side string) (*jsonNode, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, newEquivError(
			"E6007",
			displayPath,
			"UnregisteredAnyOverlay.RawJSON must be a valid JSON object",
			nil,
			"empty %s UnregisteredAnyOverlay RawJSON",
			side,
		)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()

	node, err := decodeJSONValue(dec, displayPath, side, 0)
	if err != nil {
		return nil, err
	}
	// Ensure no trailing tokens exist.
	if tok, err := dec.Token(); err != io.EOF {
		if err != nil {
			return nil, newEquivError("E6007", displayPath, "fix malformed JSON in UnregisteredAnyOverlay", err, "invalid %s UnregisteredAnyOverlay JSON: %v", side, err)
		}
		return nil, newEquivError("E6007", displayPath, "fix trailing JSON tokens in UnregisteredAnyOverlay", nil, "unexpected trailing token %v in %s UnregisteredAnyOverlay JSON", tok, side)
	}
	if node.kind != jsonObject {
		return nil, newEquivError(
			"E6007",
			displayPath,
			"UnregisteredAnyOverlay.RawJSON must be a JSON object",
			nil,
			"%s UnregisteredAnyOverlay RawJSON root must be a JSON object, got %s",
			side, node.kind,
		)
	}
	return node, nil
}

func decodeJSONValue(dec *json.Decoder, displayPath, side string, depth int) (*jsonNode, error) {
	if depth > maxCompareDepth {
		return nil, newEquivError(
			"E6009",
			displayPath,
			"reduce JSON overlay nesting depth below 128",
			nil,
			"maximum recursion depth (%d) exceeded parsing %s UnregisteredAnyOverlay JSON",
			maxCompareDepth, side,
		)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, newEquivError("E6007", displayPath, "fix malformed JSON in UnregisteredAnyOverlay", err, "invalid %s UnregisteredAnyOverlay JSON: %v", side, err)
	}
	return decodeJSONToken(dec, tok, displayPath, side, depth)
}

func decodeJSONToken(dec *json.Decoder, tok json.Token, displayPath, side string, depth int) (*jsonNode, error) {
	switch t := tok.(type) {
	case nil:
		return &jsonNode{kind: jsonNull}, nil
	case bool:
		return &jsonNode{kind: jsonBool, boolVal: t}, nil
	case string:
		return &jsonNode{kind: jsonString, strVal: t}, nil
	case json.Number:
		s := t.String()
		rat, ok := new(big.Rat).SetString(s)
		if !ok {
			return nil, newEquivError(
				"E6007",
				displayPath,
				"ensure all JSON numeric literals are valid decimal/scientific numbers",
				nil,
				"invalid JSON number %q in %s UnregisteredAnyOverlay",
				s, side,
			)
		}
		return &jsonNode{kind: jsonNumber, numRaw: s, numRat: rat}, nil
	case json.Delim:
		switch t {
		case '{':
			fields := make(map[string]*jsonNode)
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, newEquivError("E6007", displayPath, "fix malformed JSON object in UnregisteredAnyOverlay", err, "invalid %s JSON object key: %v", side, err)
				}
				keyStr, ok := keyTok.(string)
				if !ok {
					return nil, newEquivError("E6007", displayPath, "JSON object keys must be strings", nil, "expected string key in %s JSON object, got %T", side, keyTok)
				}
				val, err := decodeJSONValue(dec, displayPath, side, depth+1)
				if err != nil {
					return nil, err
				}
				fields[keyStr] = val
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim('}') {
				return nil, newEquivError("E6007", displayPath, "fix unterminated JSON object in UnregisteredAnyOverlay", err, "unterminated %s JSON object", side)
			}
			return &jsonNode{kind: jsonObject, fields: fields}, nil

		case '[':
			var elems []*jsonNode
			for dec.More() {
				el, err := decodeJSONValue(dec, displayPath, side, depth+1)
				if err != nil {
					return nil, err
				}
				elems = append(elems, el)
			}
			endTok, err := dec.Token()
			if err != nil || endTok != json.Delim(']') {
				return nil, newEquivError("E6007", displayPath, "fix unterminated JSON array in UnregisteredAnyOverlay", err, "unterminated %s JSON array", side)
			}
			return &jsonNode{kind: jsonArray, elems: elems}, nil

		default:
			return nil, newEquivError("E6007", displayPath, "fix malformed JSON delimiter in UnregisteredAnyOverlay", nil, "unexpected JSON delimiter %q in %s overlay", t, side)
		}
	default:
		return nil, newEquivError("E6007", displayPath, "fix malformed JSON token in UnregisteredAnyOverlay", nil, "unexpected JSON token %T in %s overlay", tok, side)
	}
}

func (c *comparator) compareJSONNode(left, right *jsonNode, displayPath string, depth int) error {
	if depth > maxCompareDepth {
		return newEquivError(
			"E6009",
			displayPath,
			"reduce nesting depth below 128",
			nil,
			"maximum recursion depth (%d) exceeded comparing JSON overlay",
			maxCompareDepth,
		)
	}
	if left.kind != right.kind {
		c.addDiff(DiffEntry{
			Path:     displayPath,
			Kind:     DiffTypeChanged,
			Left:     fmt.Sprintf("%s(%s)", left.kind, left.summary()),
			Right:    fmt.Sprintf("%s(%s)", right.kind, right.summary()),
			Severity: diag.SeverityError,
		})
		return nil
	}

	switch left.kind {
	case jsonNull:
		return nil
	case jsonBool:
		if left.boolVal != right.boolVal {
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffValueChanged,
				Left:     strconv.FormatBool(left.boolVal),
				Right:    strconv.FormatBool(right.boolVal),
				Severity: diag.SeverityError,
			})
		}
		return nil
	case jsonNumber:
		if left.numRat.Cmp(right.numRat) != 0 {
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffValueChanged,
				Left:     left.numRaw,
				Right:    right.numRaw,
				Severity: diag.SeverityError,
			})
		}
		return nil
	case jsonString:
		if left.strVal != right.strVal {
			c.addDiff(DiffEntry{
				Path:     displayPath,
				Kind:     DiffValueChanged,
				Left:     encodeJSONString(left.strVal),
				Right:    encodeJSONString(right.strVal),
				Severity: diag.SeverityError,
			})
		}
		return nil
	case jsonObject:
		keySet := make(map[string]struct{}, len(left.fields)+len(right.fields))
		for k := range left.fields {
			keySet[k] = struct{}{}
		}
		for k := range right.fields {
			keySet[k] = struct{}{}
		}
		keys := make([]string, 0, len(keySet))
		for k := range keySet {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			lv, lOk := left.fields[k]
			rv, rOk := right.fields[k]
			childPath := joinJSONField(displayPath, k)
			switch {
			case !lOk && rOk:
				c.addDiff(DiffEntry{
					Path:     childPath,
					Kind:     DiffMissingLeft,
					Left:     "<unset>",
					Right:    rv.summary(),
					Severity: diag.SeverityError,
				})
			case lOk && !rOk:
				c.addDiff(DiffEntry{
					Path:     childPath,
					Kind:     DiffMissingRight,
					Left:     lv.summary(),
					Right:    "<unset>",
					Severity: diag.SeverityError,
				})
			default:
				if err := c.compareJSONNode(lv, rv, childPath, depth+1); err != nil {
					return err
				}
			}
		}
		return nil

	case jsonArray:
		return c.compareJSONArray(left.elems, right.elems, displayPath, depth)
	}
	return nil
}

func (c *comparator) compareJSONArray(left, right []*jsonNode, displayPath string, depth int) error {
	p, q := len(left), len(right)
	if p == 0 && q == 0 {
		return nil
	}

	snap := c.snapshot()
	minLen := p
	if q < minLen {
		minLen = q
	}
	for i := 0; i < minLen; i++ {
		if err := c.compareJSONNode(left[i], right[i], joinIndex(displayPath, i), depth+1); err != nil {
			return err
		}
	}

	if p == q {
		// Fast path: all elements equal.
		if c.totalDiffs == snap.totalDiffs {
			return nil
		}
		// Check exact permutation within maxPermutationLen cap.
		if p > 1 && p <= maxPermutationLen {
			isPerm, err := isJSONArrayPermutation(left, right, depth+1)
			if err != nil {
				return err
			}
			if isPerm {
				c.restore(snap)
				c.addDiff(DiffEntry{
					Path:     displayPath,
					Kind:     DiffOrderChanged,
					Left:     formatJSONArrayOrder(left),
					Right:    formatJSONArrayOrder(right),
					Severity: diag.SeverityError,
				})
				return nil
			}
		}
		return nil
	}

	for i := minLen; i < q; i++ {
		c.addDiff(DiffEntry{
			Path:     joinIndex(displayPath, i),
			Kind:     DiffMissingLeft,
			Left:     "<unset>",
			Right:    right[i].summary(),
			Severity: diag.SeverityError,
		})
	}
	for i := minLen; i < p; i++ {
		c.addDiff(DiffEntry{
			Path:     joinIndex(displayPath, i),
			Kind:     DiffMissingRight,
			Left:     left[i].summary(),
			Right:    "<unset>",
			Severity: diag.SeverityError,
		})
	}
	return nil
}

func jsonNodesEqual(a, b *jsonNode, depth int) (bool, error) {
	if depth > maxCompareDepth {
		return false, newEquivError("E6009", "", "reduce nesting depth below 128", nil, "maximum recursion depth (%d) exceeded", maxCompareDepth)
	}
	if a.kind != b.kind {
		return false, nil
	}
	switch a.kind {
	case jsonNull:
		return true, nil
	case jsonBool:
		return a.boolVal == b.boolVal, nil
	case jsonNumber:
		return a.numRat.Cmp(b.numRat) == 0, nil
	case jsonString:
		return a.strVal == b.strVal, nil
	case jsonArray:
		if len(a.elems) != len(b.elems) {
			return false, nil
		}
		for i := range a.elems {
			eq, err := jsonNodesEqual(a.elems[i], b.elems[i], depth+1)
			if err != nil || !eq {
				return false, err
			}
		}
		return true, nil
	case jsonObject:
		if len(a.fields) != len(b.fields) {
			return false, nil
		}
		for k, av := range a.fields {
			bv, ok := b.fields[k]
			if !ok {
				return false, nil
			}
			eq, err := jsonNodesEqual(av, bv, depth+1)
			if err != nil || !eq {
				return false, err
			}
		}
		return true, nil
	default:
		return false, nil
	}
}

func isJSONArrayPermutation(left, right []*jsonNode, depth int) (bool, error) {
	n := len(left)
	lBuckets := make(map[structHash][]int, n)
	rBuckets := make(map[structHash][]int, n)
	for i := 0; i < n; i++ {
		lh, err := hashJSONNode(left[i], depth)
		if err != nil {
			return false, err
		}
		lBuckets[lh] = append(lBuckets[lh], i)

		rh, err := hashJSONNode(right[i], depth)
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
				eq, err := jsonNodesEqual(left[li], right[ri], depth)
				if err != nil {
					return false, err
				}
				if eq {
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

func formatJSONArrayOrder(elems []*jsonNode) string {
	parts := make([]string, len(elems))
	for i, el := range elems {
		parts[i] = fmt.Sprintf("%d:%s", i, el.elemLabel())
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
