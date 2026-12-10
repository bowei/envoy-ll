package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/envoy-little-lang/ell/internal/diag"
	"gopkg.in/yaml.v3"
)

const (
	maxYAMLExpandedNodes = 1_000_000
	defaultMaxJSONDepth  = 128
)

// ErrJSONDepthExceeded is returned by ParseJSON when JSON nesting exceeds maxDepth.
var ErrJSONDepthExceeded = errors.New("JSON nesting depth exceeded")

// JSONKind classifies a decoded JSON AST node.
type JSONKind uint8

const (
	JSONNull JSONKind = iota
	JSONBool
	JSONNumber
	JSONString
	JSONArray
	JSONObject
)

// String returns the canonical lowercase JSON type name.
func (k JSONKind) String() string {
	switch k {
	case JSONNull:
		return "null"
	case JSONBool:
		return "bool"
	case JSONNumber:
		return "number"
	case JSONString:
		return "string"
	case JSONArray:
		return "array"
	case JSONObject:
		return "object"
	default:
		return "unknown"
	}
}

type jKind = JSONKind

const (
	jKindNull   = JSONNull
	jKindBool   = JSONBool
	jKindNumber = JSONNumber
	jKindString = JSONString
	jKindArray  = JSONArray
	jKindObject = JSONObject
)

// JSONEntry is a single key/value pair inside an ordered JSONNode object.
type JSONEntry struct {
	Key string
	Val *jNode
}

type jKV struct {
	key string
	val *jNode
}

// jNode is an ordered, lossless JSON AST that preserves object key order and
// exact lexical numeric tokens (no float64 coercion of int64/uint64 scalars).
type jNode struct {
	kind    jKind
	boolVal bool
	strVal  string
	numRaw  string
	elems   []*jNode
	entries []jKV
	line    int
	col     int
}

// JSONNode is the exported view of an ordered, lossless JSON AST node.
type JSONNode = jNode

func (n *JSONNode) Kind() JSONKind   { return n.kind }
func (n *JSONNode) Bool() bool       { return n.boolVal }
func (n *JSONNode) String() string   { return n.strVal }
func (n *JSONNode) Number() string   { return n.numRaw }
func (n *JSONNode) Elems() []*jNode  { return n.elems }
func (n *JSONNode) Entries() []JSONEntry {
	out := make([]JSONEntry, len(n.entries))
	for i, kv := range n.entries {
		out[i] = JSONEntry{Key: kv.key, Val: kv.val}
	}
	return out
}

func (n *jNode) get(key string) (*jNode, bool) {
	if n == nil || n.kind != jKindObject {
		return nil, false
	}
	for _, kv := range n.entries {
		if kv.key == key {
			return kv.val, true
		}
	}
	return nil, false
}

func (n *jNode) deleteKey(key string) (*jNode, bool) {
	if n == nil || n.kind != jKindObject {
		return nil, false
	}
	for i, kv := range n.entries {
		if kv.key == key {
			n.entries = append(n.entries[:i], n.entries[i+1:]...)
			return kv.val, true
		}
	}
	return nil, false
}

func (n *jNode) prependKey(key string, val *jNode) {
	if n == nil || n.kind != jKindObject {
		return
	}
	n.deleteKey(key)
	n.entries = append([]jKV{{key: key, val: val}}, n.entries...)
}

func (n *jNode) sortKeysRecursive() {
	if n == nil {
		return
	}
	switch n.kind {
	case jKindObject:
		sort.Slice(n.entries, func(i, j int) bool {
			return n.entries[i].key < n.entries[j].key
		})
		for _, kv := range n.entries {
			kv.val.sortKeysRecursive()
		}
	case jKindArray:
		for _, el := range n.elems {
			el.sortKeysRecursive()
		}
	}
}

func (n *jNode) marshalJSON(pretty bool) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeJSONNode(&buf, n, pretty, 0); err != nil {
		return nil, err
	}
	if pretty {
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

func writeJSONNode(buf *bytes.Buffer, n *jNode, pretty bool, depth int) error {
	if n == nil {
		buf.WriteString("null")
		return nil
	}
	switch n.kind {
	case jKindNull:
		buf.WriteString("null")
	case jKindBool:
		if n.boolVal {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case jKindNumber:
		buf.WriteString(n.numRaw)
	case jKindString:
		writeJSONString(buf, n.strVal)
	case jKindArray:
		if len(n.elems) == 0 {
			buf.WriteString("[]")
			return nil
		}
		buf.WriteByte('[')
		for i, el := range n.elems {
			if i > 0 {
				buf.WriteByte(',')
			}
			if pretty {
				buf.WriteByte('\n')
				writeIndent(buf, depth+1)
			}
			if err := writeJSONNode(buf, el, pretty, depth+1); err != nil {
				return err
			}
		}
		if pretty {
			buf.WriteByte('\n')
			writeIndent(buf, depth)
		}
		buf.WriteByte(']')
	case jKindObject:
		if len(n.entries) == 0 {
			buf.WriteString("{}")
			return nil
		}
		buf.WriteByte('{')
		for i, kv := range n.entries {
			if i > 0 {
				buf.WriteByte(',')
			}
			if pretty {
				buf.WriteByte('\n')
				writeIndent(buf, depth+1)
			}
			writeJSONString(buf, kv.key)
			if pretty {
				buf.WriteString(": ")
			} else {
				buf.WriteByte(':')
			}
			if err := writeJSONNode(buf, kv.val, pretty, depth+1); err != nil {
				return err
			}
		}
		if pretty {
			buf.WriteByte('\n')
			writeIndent(buf, depth)
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("unknown JSON AST kind %d", n.kind)
	}
	return nil
}

func writeIndent(buf *bytes.Buffer, depth int) {
	for i := 0; i < depth; i++ {
		buf.WriteString("  ")
	}
}

// writeJSONString writes s as a valid JSON string literal without HTML escaping
// (<, >, & are preserved verbatim).
func writeJSONString(buf *bytes.Buffer, s string) {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b := tmp.Bytes()
	// json.Encoder.Encode always appends a trailing '\n'.
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	buf.Write(b)
}

// ParseJSON parses a single JSON value into an ordered JSONNode AST using
// json.Decoder.UseNumber() so 64-bit integers never pass through float64,
// enforcing maxDepth (defaulting to 128 when <= 0).
func ParseJSON(data []byte, maxDepth int) (*JSONNode, error) {
	if maxDepth <= 0 {
		maxDepth = defaultMaxJSONDepth
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	node, err := decodeJSONValue(dec, 0, maxDepth)
	if err != nil {
		return nil, err
	}
	// Ensure no trailing non-whitespace tokens remain.
	if tok, err := dec.Token(); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("unexpected trailing JSON token %v", tok)
	}
	return node, nil
}

// parseJSONSingle parses a single JSON value into an ordered jNode AST using
// json.Decoder.UseNumber() so 64-bit integers never pass through float64.
func parseJSONSingle(data []byte) (*jNode, error) {
	return ParseJSON(data, defaultMaxJSONDepth)
}

func decodeJSONValue(dec *json.Decoder, depth, maxDepth int) (*jNode, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%w (%d)", ErrJSONDepthExceeded, maxDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return decodeJSONToken(dec, tok, depth, maxDepth)
}

func decodeJSONToken(dec *json.Decoder, tok json.Token, depth, maxDepth int) (*jNode, error) {
	switch v := tok.(type) {
	case nil:
		return &jNode{kind: jKindNull}, nil
	case bool:
		return &jNode{kind: jKindBool, boolVal: v}, nil
	case json.Number:
		return &jNode{kind: jKindNumber, numRaw: v.String()}, nil
	case string:
		return &jNode{kind: jKindString, strVal: v}, nil
	case json.Delim:
		switch v {
		case '{':
			obj := &jNode{kind: jKindObject}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				keyStr, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("expected string JSON object key, got %T", keyTok)
				}
				val, err := decodeJSONValue(dec, depth+1, maxDepth)
				if err != nil {
					return nil, err
				}
				obj.entries = append(obj.entries, jKV{key: keyStr, val: val})
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if endTok != json.Delim('}') {
				return nil, fmt.Errorf("expected '}', got %v", endTok)
			}
			return obj, nil
		case '[':
			arr := &jNode{kind: jKindArray}
			for dec.More() {
				el, err := decodeJSONValue(dec, depth+1, maxDepth)
				if err != nil {
					return nil, err
				}
				arr.elems = append(arr.elems, el)
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if endTok != json.Delim(']') {
				return nil, fmt.Errorf("expected ']', got %v", endTok)
			}
			return arr, nil
		default:
			return nil, fmt.Errorf("unexpected JSON delimiter %q", v)
		}
	default:
		return nil, fmt.Errorf("unexpected JSON token %T", tok)
	}
}

// yamlConverter walks a *yaml.Node tree into ordered *jNode ASTs while
// enforcing anchor cycle detection, expansion budget limits, key validation,
// timestamp string preservation, and 64-bit integer fidelity.
type yamlConverter struct {
	expanded int
	diags    []diag.Diagnostic
}

func parseYAMLStream(data []byte) ([]*jNode, []diag.Diagnostic) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	conv := &yamlConverter{}
	var docs []*jNode

	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			conv.diags = append(conv.diags, diag.Errorf("E2010", diag.Span{}, "invalid YAML syntax: %v", err))
			return nil, conv.diags
		}
		if doc.Kind == 0 || (doc.Kind == yaml.DocumentNode && len(doc.Content) == 0) {
			continue
		}
		active := make(map[*yaml.Node]bool)
		jn, ok := conv.convert(&doc, active)
		if !ok {
			return nil, conv.diags
		}
		if jn != nil && jn.kind == jKindNull && doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 && doc.Content[0].Value == "" && doc.Content[0].Tag == "!!null" {
			// Skip empty YAML document separators (e.g., trailing "---").
			continue
		}
		docs = append(docs, jn)
	}
	return docs, conv.diags
}

func yamlNodeSpan(n *yaml.Node) diag.Span {
	if n == nil || n.Line <= 0 {
		return diag.Span{}
	}
	p := diag.Pos{Line: n.Line, Column: n.Column}
	return diag.Span{Start: p, End: p}
}

func (c *yamlConverter) bumpNodes(n *yaml.Node) bool {
	c.expanded++
	if c.expanded > maxYAMLExpandedNodes {
		c.diags = append(c.diags, diag.Errorf("E2010", yamlNodeSpan(n), "YAML alias expansion budget exceeded (%d nodes)", maxYAMLExpandedNodes))
		return false
	}
	return true
}

func (c *yamlConverter) convert(n *yaml.Node, active map[*yaml.Node]bool) (*jNode, bool) {
	if n == nil {
		return &jNode{kind: jKindNull}, true
	}
	if !c.bumpNodes(n) {
		return nil, false
	}

	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return &jNode{kind: jKindNull}, true
		}
		return c.convert(n.Content[0], active)

	case yaml.AliasNode:
		target := n.Alias
		if target == nil {
			c.diags = append(c.diags, diag.Errorf("E2010", yamlNodeSpan(n), "unresolved YAML alias %q", n.Value))
			return nil, false
		}
		if active[target] {
			c.diags = append(c.diags, diag.Errorf("E2010", yamlNodeSpan(n), "cyclic YAML anchor/alias reference %q", n.Value))
			return nil, false
		}
		active[target] = true
		res, ok := c.convert(target, active)
		delete(active, target)
		return res, ok

	case yaml.MappingNode:
		return c.convertMapping(n, active)

	case yaml.SequenceNode:
		arr := &jNode{kind: jKindArray, line: n.Line, col: n.Column}
		arr.elems = make([]*jNode, 0, len(n.Content))
		for _, child := range n.Content {
			el, ok := c.convert(child, active)
			if !ok {
				return nil, false
			}
			arr.elems = append(arr.elems, el)
		}
		return arr, true

	case yaml.ScalarNode:
		return c.convertScalar(n)

	default:
		c.diags = append(c.diags, diag.Errorf("E2010", yamlNodeSpan(n), "unsupported YAML node kind %d", n.Kind))
		return nil, false
	}
}

func (c *yamlConverter) convertMapping(n *yaml.Node, active map[*yaml.Node]bool) (*jNode, bool) {
	if len(n.Content)%2 != 0 {
		c.diags = append(c.diags, diag.Errorf("E2010", yamlNodeSpan(n), "malformed YAML mapping with odd number of child nodes"))
		return nil, false
	}

	obj := &jNode{kind: jKindObject, line: n.Line, col: n.Column}
	explicitKeys := make(map[string]bool, len(n.Content)/2)
	var mergeSources []*jNode

	for i := 0; i < len(n.Content); i += 2 {
		keyNode := n.Content[i]
		valNode := n.Content[i+1]

		// Handle YAML merge key "<<".
		if keyNode.Kind == yaml.ScalarNode && keyNode.ShortTag() == "!!merge" {
			mergedVal, ok := c.convert(valNode, active)
			if !ok {
				return nil, false
			}
			switch mergedVal.kind {
			case jKindObject:
				mergeSources = append(mergeSources, mergedVal)
			case jKindArray:
				for _, elem := range mergedVal.elems {
					if elem.kind != jKindObject {
						c.diags = append(c.diags, diag.Errorf("E2011", yamlNodeSpan(valNode), "YAML merge key '<<' sequence element must be a mapping"))
						return nil, false
					}
					mergeSources = append(mergeSources, elem)
				}
			default:
				c.diags = append(c.diags, diag.Errorf("E2011", yamlNodeSpan(valNode), "YAML merge key '<<' value must be a mapping or sequence of mappings"))
				return nil, false
			}
			continue
		}

		keyStr, ok := c.resolveMappingKey(keyNode, active)
		if !ok {
			return nil, false
		}
		if explicitKeys[keyStr] {
			c.diags = append(c.diags, diag.Errorf("E2011", yamlNodeSpan(keyNode), "duplicate YAML mapping key %q", keyStr))
			return nil, false
		}
		explicitKeys[keyStr] = true

		val, ok := c.convert(valNode, active)
		if !ok {
			return nil, false
		}
		obj.entries = append(obj.entries, jKV{key: keyStr, val: val})
	}

	// Apply YAML merge keys (keys not explicitly overridden in the mapping).
	if len(mergeSources) > 0 {
		mergedSeen := make(map[string]bool, len(explicitKeys))
		for k := range explicitKeys {
			mergedSeen[k] = true
		}
		for _, src := range mergeSources {
			for _, kv := range src.entries {
				if !mergedSeen[kv.key] {
					mergedSeen[kv.key] = true
					obj.entries = append(obj.entries, kv)
				}
			}
		}
	}

	return obj, true
}

func (c *yamlConverter) resolveMappingKey(keyNode *yaml.Node, active map[*yaml.Node]bool) (string, bool) {
	// Resolve alias chains on keys.
	curr := keyNode
	for curr != nil && curr.Kind == yaml.AliasNode {
		if curr.Alias == nil {
			c.diags = append(c.diags, diag.Errorf("E2010", yamlNodeSpan(curr), "unresolved YAML alias key %q", curr.Value))
			return "", false
		}
		if active[curr.Alias] {
			c.diags = append(c.diags, diag.Errorf("E2010", yamlNodeSpan(curr), "cyclic YAML alias key %q", curr.Value))
			return "", false
		}
		curr = curr.Alias
	}
	if curr == nil || curr.Kind != yaml.ScalarNode {
		c.diags = append(c.diags, diag.Errorf("E2011", yamlNodeSpan(keyNode), "invalid non-scalar YAML mapping key"))
		return "", false
	}

	tag := curr.ShortTag()
	switch tag {
	case "!!str", "":
		return curr.Value, true
	case "!!int":
		norm, err := normalizeYAMLInt(curr.Value)
		if err != nil {
			c.diags = append(c.diags, diag.Errorf("E2011", yamlNodeSpan(keyNode), "invalid integer YAML mapping key %q: %v", curr.Value, err))
			return "", false
		}
		return norm, true
	case "!!null", "!!bool", "!!float":
		c.diags = append(c.diags, diag.Errorf("E2011", yamlNodeSpan(keyNode), "invalid YAML mapping key %q of type %s (expected string or integer)", curr.Value, tag))
		return "", false
	default:
		c.diags = append(c.diags, diag.Errorf("E2011", yamlNodeSpan(keyNode), "invalid YAML mapping key %q of type %s", curr.Value, tag))
		return "", false
	}
}

func (c *yamlConverter) convertScalar(n *yaml.Node) (*jNode, bool) {
	tag := n.ShortTag()
	switch tag {
	case "!!str", "":
		return &jNode{kind: jKindString, strVal: n.Value, line: n.Line, col: n.Column}, true

	case "!!timestamp":
		c.diags = append(c.diags, diag.Warningf("W2002", yamlNodeSpan(n), "unquoted YAML timestamp %q preserved as string", n.Value))
		return &jNode{kind: jKindString, strVal: n.Value, line: n.Line, col: n.Column}, true

	case "!!null":
		return &jNode{kind: jKindNull, line: n.Line, col: n.Column}, true

	case "!!bool":
		switch strings.ToLower(n.Value) {
		case "true", "yes", "on", "y":
			return &jNode{kind: jKindBool, boolVal: true, line: n.Line, col: n.Column}, true
		case "false", "no", "off", "n":
			return &jNode{kind: jKindBool, boolVal: false, line: n.Line, col: n.Column}, true
		default:
			c.diags = append(c.diags, diag.Errorf("E2010", yamlNodeSpan(n), "invalid YAML boolean scalar %q", n.Value))
			return nil, false
		}

	case "!!int":
		norm, err := normalizeYAMLInt(n.Value)
		if err != nil {
			c.diags = append(c.diags, diag.Errorf("E2010", yamlNodeSpan(n), "invalid YAML integer scalar %q: %v", n.Value, err))
			return nil, false
		}
		return &jNode{kind: jKindNumber, numRaw: norm, line: n.Line, col: n.Column}, true

	case "!!float":
		low := strings.ToLower(strings.TrimSpace(n.Value))
		switch low {
		case ".inf", "+.inf":
			return &jNode{kind: jKindString, strVal: "Infinity", line: n.Line, col: n.Column}, true
		case "-.inf":
			return &jNode{kind: jKindString, strVal: "-Infinity", line: n.Line, col: n.Column}, true
		case ".nan":
			return &jNode{kind: jKindString, strVal: "NaN", line: n.Line, col: n.Column}, true
		}
		clean := strings.ReplaceAll(strings.TrimPrefix(n.Value, "+"), "_", "")
		if _, err := strconv.ParseFloat(clean, 64); err != nil {
			c.diags = append(c.diags, diag.Errorf("E2010", yamlNodeSpan(n), "invalid YAML float scalar %q: %v", n.Value, err))
			return nil, false
		}
		// Normalize JSON-illegal leading dot (".5" -> "0.5", "-.5" -> "-0.5") or trailing dot ("1." -> "1.0").
		if strings.HasPrefix(clean, ".") {
			clean = "0" + clean
		} else if strings.HasPrefix(clean, "-.") {
			clean = "-0." + clean[2:]
		}
		if strings.HasSuffix(clean, ".") {
			clean += "0"
		}
		return &jNode{kind: jKindNumber, numRaw: clean, line: n.Line, col: n.Column}, true

	case "!!binary":
		clean := strings.Join(strings.Fields(n.Value), "")
		return &jNode{kind: jKindString, strVal: clean, line: n.Line, col: n.Column}, true

	default:
		return &jNode{kind: jKindString, strVal: n.Value, line: n.Line, col: n.Column}, true
	}
}

// normalizeYAMLInt converts YAML integer literals (decimal, 0x, 0o, 0b, with
// optional sign and '_' separators) into canonical base-10 digits without ever
// passing through float64.
func normalizeYAMLInt(raw string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "_", "")
	if s == "" {
		return "", fmt.Errorf("empty integer")
	}
	neg := false
	if s[0] == '+' {
		s = s[1:]
	} else if s[0] == '-' {
		neg = true
		s = s[1:]
	}
	if s == "" {
		return "", fmt.Errorf("missing digits")
	}

	base := 10
	digits := s
	switch {
	case strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X"):
		base = 16
		digits = s[2:]
	case strings.HasPrefix(s, "0o") || strings.HasPrefix(s, "0O"):
		base = 8
		digits = s[2:]
	case strings.HasPrefix(s, "0b") || strings.HasPrefix(s, "0B"):
		base = 2
		digits = s[2:]
	}
	if digits == "" {
		return "", fmt.Errorf("missing digits after radix prefix")
	}

	// Fast path: uint64 / int64.
	if !neg {
		if u, err := strconv.ParseUint(digits, base, 64); err == nil {
			return strconv.FormatUint(u, 10), nil
		}
	} else {
		if base == 10 {
			if i, err := strconv.ParseInt("-"+digits, 10, 64); err == nil {
				return strconv.FormatInt(i, 10), nil
			}
		} else if u, err := strconv.ParseUint(digits, base, 64); err == nil {
			if u == 0 {
				return "0", nil
			}
			return "-" + strconv.FormatUint(u, 10), nil
		}
	}

	// Arbitrary precision fallback so protojson reports E2014 overflow cleanly.
	var bi big.Int
	if _, ok := bi.SetString(digits, base); !ok {
		return "", fmt.Errorf("invalid base-%d integer %q", base, raw)
	}
	if neg && bi.Sign() != 0 {
		bi.Neg(&bi)
	}
	return bi.String(), nil
}

// encodeYAMLDocs renders one or more ordered jNode documents to canonical
// 2-space-indented YAML, preserving exact 64-bit numeric literals and quoting
// YAML 1.1/1.2 ambiguous strings.
func encodeYAMLDocs(docs []*jNode) ([]byte, error) {
	if len(docs) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	for _, doc := range docs {
		yn := jNodeToYAML(doc)
		if err := enc.Encode(yn); err != nil {
			_ = enc.Close()
			return nil, err
		}
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func jNodeToYAML(n *jNode) *yaml.Node {
	if n == nil {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
	switch n.kind {
	case jKindNull:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	case jKindBool:
		val := "false"
		if n.boolVal {
			val = "true"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: val}
	case jKindNumber:
		tag := "!!int"
		if strings.ContainsAny(n.numRaw, ".eE") {
			tag = "!!float"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: n.numRaw}
	case jKindString:
		yn := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: n.strVal}
		if needsYAMLQuoting(n.strVal) {
			yn.Style = yaml.DoubleQuotedStyle
		}
		return yn
	case jKindArray:
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		seq.Content = make([]*yaml.Node, 0, len(n.elems))
		for _, el := range n.elems {
			seq.Content = append(seq.Content, jNodeToYAML(el))
		}
		return seq
	case jKindObject:
		m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		m.Content = make([]*yaml.Node, 0, len(n.entries)*2)
		for _, kv := range n.entries {
			kNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: kv.key}
			if needsYAMLQuoting(kv.key) {
				kNode.Style = yaml.DoubleQuotedStyle
			}
			m.Content = append(m.Content, kNode, jNodeToYAML(kv.val))
		}
		return m
	default:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
}

var yamlAmbiguousKeywords = map[string]struct{}{
	"true": {}, "false": {},
	"yes": {}, "no": {},
	"on": {}, "off": {},
	"y": {}, "n": {},
	"null": {}, "~": {},
	".inf": {}, "+.inf": {}, "-.inf": {}, ".nan": {},
	"infinity": {}, "+infinity": {}, "-infinity": {}, "nan": {},
}

// needsYAMLQuoting returns true if s could be misinterpreted as a non-string
// scalar or syntax construct by either YAML 1.1 or YAML 1.2 parsers (including
// Envoy's YAML parser).
func needsYAMLQuoting(s string) bool {
	if s == "" {
		return true
	}
	if _, ok := yamlAmbiguousKeywords[strings.ToLower(s)]; ok {
		return true
	}

	// Leading or trailing whitespace.
	first := rune(s[0])
	if unicode.IsSpace(first) || unicode.IsSpace(rune(s[len(s)-1])) {
		return true
	}

	// Leading YAML indicator characters.
	switch s[0] {
	case '@', '`', '!', '&', '*', '?', ':', '-', '[', ']', '{', '}', '#', ',', '|', '>', '\'', '"', '%':
		return true
	}

	// Control characters, newlines, tabs, or inline comment/mapping hazards.
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			return true
		}
		if b == '#' && i > 0 && s[i-1] == ' ' {
			return true
		}
		if b == ':' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
			return true
		}
	}

	// Numeric-looking strings (int, octal "0123", hex, binary, float, sexagesimal, timestamp).
	if looksNumericOrTimestamp(s) {
		return true
	}

	return false
}

func looksNumericOrTimestamp(s string) bool {
	// Check sign + digit or leading dot + digit.
	check := s
	if check[0] == '+' || check[0] == '-' {
		check = check[1:]
		if check == "" {
			return true
		}
	}
	if (check[0] >= '0' && check[0] <= '9') || (check[0] == '.' && len(check) > 1 && check[1] >= '0' && check[1] <= '9') {
		clean := strings.ReplaceAll(s, "_", "")
		if _, err := strconv.ParseInt(clean, 0, 64); err == nil {
			return true
		}
		if _, err := strconv.ParseUint(clean, 0, 64); err == nil {
			return true
		}
		if _, err := strconv.ParseFloat(clean, 64); err == nil {
			return true
		}
		// Big decimal integer (e.g., > uint64 or leading zero digits like "0123").
		allDigits := true
		for i := 0; i < len(check); i++ {
			if check[i] < '0' || check[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return true
		}
		// YAML 1.1 sexagesimal (e.g., "12:34") or ISO date/timestamp ("2026-01-01...").
		if strings.ContainsRune(check, ':') || (len(check) >= 10 && check[4] == '-' && check[7] == '-') {
			return true
		}
	}
	return false
}
