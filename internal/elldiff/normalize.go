package elldiff

import (
	"math"
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/syntax"
)

const (
	maxDiffDepth = 128
	maxEqDepth   = 256
)

const (
	fnvOffset64 uint64 = 14695981039346656037
	fnvPrime64  uint64 = 1099511628211
)

type fnvHasher struct {
	h uint64
}

func newFNVHasher() fnvHasher {
	return fnvHasher{h: fnvOffset64}
}

func (f *fnvHasher) writeByte(b byte) {
	f.h ^= uint64(b)
	f.h *= fnvPrime64
}

func (f *fnvHasher) writeUint64(v uint64) {
	for i := 0; i < 8; i++ {
		f.h ^= (v >> (i * 8)) & 0xff
		f.h *= fnvPrime64
	}
}

func (f *fnvHasher) writeInt64(v int64) {
	f.writeUint64(uint64(v))
}

func (f *fnvHasher) writeString(s string) {
	f.writeUint64(uint64(len(s)))
	for i := 0; i < len(s); i++ {
		f.h ^= uint64(s[i])
		f.h *= fnvPrime64
	}
}

func (f *fnvHasher) sum64() uint64 {
	return f.h
}

const (
	tagNil byte = iota
	tagString
	tagUint64
	tagNegInt64
	tagRawInt
	tagFloat
	tagBool
	tagNull
	tagDuration
	tagIdent
	tagVarRef
	tagList
	tagObject
	tagBlockBody
	tagInlineBlock
	tagCall
	tagBadExpr

	tagItemAttr byte = 64 + iota
	tagItemLet
	tagItemBlock
	tagItemBad
	tagDepthCutoff
)

// isTypeKeywordBlock reports whether a block keyword carries protobuf type labels.
func isTypeKeywordBlock(raw string) bool {
	return raw == "typed" || raw == "any" || raw == "any_raw" || raw == "protocol_option"
}

// isOrderSensitiveContainer reports whether all children of a block form an
// order-sensitive sequence (Envoy HTTP filter pipeline).
func isOrderSensitiveContainer(blockType string) bool {
	return blockType == "http_filters"
}

// isListenerFilterBlock reports whether a block type inside `listener` belongs
// to the order-sensitive listener filter pipeline.
func isListenerFilterBlock(blockType string) bool {
	switch blockType {
	case "listener_filter", "tls_inspector", "http_inspector", "proxy_protocol":
		return true
	default:
		return false
	}
}

// isNetworkFilterBlock reports whether a block type inside `filter_chain`
// belongs to the order-sensitive network filter pipeline.
func isNetworkFilterBlock(blockType string) bool {
	switch blockType {
	case "filter", "network_filter", "http_connection_manager", "tcp_proxy":
		return true
	default:
		return false
	}
}

func canonicalizeTypeName(s string) string {
	s = strings.TrimPrefix(s, "type.googleapis.com/")
	s = strings.TrimPrefix(s, ".")
	return s
}

func decodeTokenLabel(tok syntax.Token) string {
	if tok.Kind == syntax.TokenString || tok.Kind == syntax.TokenRawString {
		if s, err := syntax.UnquoteString(tok); err == nil {
			return s
		}
	}
	return tok.Raw
}

func decodeLabels(tokens []syntax.Token) []string {
	if len(tokens) == 0 {
		return nil
	}
	out := make([]string, len(tokens))
	for i, tok := range tokens {
		out[i] = decodeTokenLabel(tok)
	}
	return out
}

// extractTypeAliases extracts alias -> canonical proto package entries from
// top-level %type_alias blocks in f.
func extractTypeAliases(f *syntax.File) map[string]string {
	aliases := make(map[string]string)
	if f == nil {
		return aliases
	}
	for _, item := range f.Items {
		blk, ok := item.(*syntax.Block)
		if !ok || blk.Type.Raw != "%type_alias" {
			continue
		}
		for _, child := range blk.Items {
			attr, ok := child.(*syntax.Attribute)
			if !ok {
				continue
			}
			key := attr.KeyName()
			if key == "" {
				continue
			}
			val, ok := exprStringValue(attr.Value)
			if !ok {
				continue
			}
			pkg := strings.TrimSuffix(canonicalizeTypeName(val), ".")
			if pkg != "" {
				aliases[key] = pkg
			}
		}
	}
	return aliases
}

// resolveTypeLabel expands an alias-qualified or string type label token into
// its canonical protobuf full type name.
func resolveTypeLabel(tok syntax.Token, aliases map[string]string) string {
	if tok.Kind == syntax.TokenQualifiedIdent {
		if alias, rest, ok := syntax.ParseQualifiedLabel(tok); ok {
			if pkg, found := aliases[alias]; found && pkg != "" {
				return canonicalizeTypeName(pkg + "." + rest)
			}
			return canonicalizeTypeName(alias + "." + rest)
		}
	}
	return canonicalizeTypeName(decodeTokenLabel(tok))
}

func normalizedBlockLabels(blockType string, labels []syntax.Token, aliases map[string]string) []string {
	if len(labels) == 0 {
		return nil
	}
	isType := isTypeKeywordBlock(blockType)
	out := make([]string, len(labels))
	for i, tok := range labels {
		if isType || tok.Kind == syntax.TokenQualifiedIdent {
			out[i] = resolveTypeLabel(tok, aliases)
		} else {
			out[i] = decodeTokenLabel(tok)
		}
	}
	return out
}

func normalizedFoldedLabels(labels []syntax.Token, aliases map[string]string) []string {
	if len(labels) == 0 {
		return nil
	}
	out := make([]string, len(labels))
	for i, tok := range labels {
		out[i] = resolveTypeLabel(tok, aliases)
	}
	return out
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func exprStringValue(expr syntax.Expr) (string, bool) {
	switch e := expr.(type) {
	case *syntax.LiteralExpr:
		if e.Kind == syntax.LiteralString {
			return e.StrVal, true
		}
	case *syntax.ConcatStringExpr:
		return e.Value, true
	}
	return "", false
}

// exprUint64Value extracts a non-negative integer value from either a
// *syntax.ByteSizeExpr or a non-negative *syntax.LiteralExpr (LiteralInt).
func exprUint64Value(expr syntax.Expr) (uint64, bool) {
	switch e := expr.(type) {
	case *syntax.ByteSizeExpr:
		return e.Bytes, true
	case *syntax.LiteralExpr:
		if e.Kind != syntax.LiteralInt {
			return 0, false
		}
		if u, err := e.Uint64Value(); err == nil {
			return u, true
		}
		if i, err := e.Int64Value(); err == nil && i >= 0 {
			return uint64(i), true
		}
	}
	return 0, false
}

func normalizeDuration(sec int64, nanos int32) (int64, int32) {
	const nanosPerSec int64 = 1_000_000_000
	n := int64(nanos)
	sec += n / nanosPerSec
	n %= nanosPerSec
	if sec > 0 && n < 0 {
		sec--
		n += nanosPerSec
	} else if sec < 0 && n > 0 {
		sec++
		n -= nanosPerSec
	}
	return sec, int32(n)
}

func canonicalFloatBits(v float64) uint64 {
	if math.IsNaN(v) {
		return 0x7ff8000000000001
	}
	if v == 0 {
		v = 0 // normalize -0.0 to +0.0
	}
	return math.Float64bits(v)
}

func itemGroupKey(item syntax.Item, parentBlockType string, aliases map[string]string) string {
	switch it := item.(type) {
	case *syntax.Block:
		if parentBlockType == "listener" && isListenerFilterBlock(it.Type.Raw) {
			return "pipeline:listener_filter"
		}
		if parentBlockType == "filter_chain" && isNetworkFilterBlock(it.Type.Raw) {
			return "pipeline:network_filter"
		}
		labels := normalizedBlockLabels(it.Type.Raw, it.Labels, aliases)
		return "block\x00" + it.Type.Raw + "\x00" + strings.Join(labels, "\x00")
	case *syntax.Attribute:
		return "attr\x00" + it.KeyName()
	case *syntax.LetDecl:
		return "let\x00" + it.VarName()
	case *syntax.BadItem:
		return "bad"
	default:
		return "nil"
	}
}

func isPipelineGroupKey(k string) bool {
	return k == "pipeline:listener_filter" || k == "pipeline:network_filter"
}

// itemStructHash computes a canonical 64-bit FNV-1a structural hash of item.
func itemStructHash(item syntax.Item, aliases map[string]string, depth int) uint64 {
	h := newFNVHasher()
	hashItem(&h, item, aliases, depth)
	return h.sum64()
}

// exprStructHash computes a canonical 64-bit FNV-1a structural hash of expr.
func exprStructHash(expr syntax.Expr, aliases map[string]string, depth int) uint64 {
	h := newFNVHasher()
	hashExpr(&h, expr, aliases, depth)
	return h.sum64()
}

func hashItem(h *fnvHasher, item syntax.Item, aliases map[string]string, depth int) {
	if item == nil {
		h.writeByte(tagNil)
		return
	}
	if depth > maxEqDepth {
		h.writeByte(tagDepthCutoff)
		return
	}
	switch it := item.(type) {
	case *syntax.Attribute:
		h.writeByte(tagItemAttr)
		h.writeString(it.KeyName())
		hashExpr(h, it.Value, aliases, depth+1)
	case *syntax.LetDecl:
		h.writeByte(tagItemLet)
		h.writeString(it.VarName())
		hashExpr(h, it.Value, aliases, depth+1)
	case *syntax.Block:
		h.writeByte(tagItemBlock)
		h.writeString(it.Type.Raw)
		labels := normalizedBlockLabels(it.Type.Raw, it.Labels, aliases)
		h.writeUint64(uint64(len(labels)))
		for _, l := range labels {
			h.writeString(l)
		}
		h.writeString(it.FoldedType.Raw)
		flabels := normalizedFoldedLabels(it.FoldedLabels, aliases)
		h.writeUint64(uint64(len(flabels)))
		for _, l := range flabels {
			h.writeString(l)
		}
		if !it.BodyRef.IsZero() {
			h.writeByte(1)
			h.writeString(syntax.VarName(it.BodyRef))
		} else {
			h.writeByte(0)
			hashItemSlice(h, it.Items, it.Type.Raw, aliases, depth+1)
		}
	case *syntax.BadItem:
		h.writeByte(tagItemBad)
		h.writeUint64(uint64(len(it.Tokens)))
		for _, tok := range it.Tokens {
			h.writeByte(byte(tok.Kind))
			h.writeString(tok.Raw)
		}
	default:
		h.writeByte(tagNil)
	}
}

func hashItemSlice(h *fnvHasher, items []syntax.Item, parentBlockType string, aliases map[string]string, depth int) {
	if isOrderSensitiveContainer(parentBlockType) {
		h.writeByte(1)
		h.writeUint64(uint64(len(items)))
		for _, it := range items {
			hashItem(h, it, aliases, depth)
		}
		return
	}
	h.writeByte(0)
	groups := make(map[string][]syntax.Item, len(items))
	keys := make([]string, 0, len(items))
	for _, it := range items {
		k := itemGroupKey(it, parentBlockType, aliases)
		if _, seen := groups[k]; !seen {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], it)
	}
	sort.Strings(keys)
	h.writeUint64(uint64(len(keys)))
	for _, k := range keys {
		h.writeString(k)
		grp := groups[k]
		h.writeUint64(uint64(len(grp)))
		for _, it := range grp {
			hashItem(h, it, aliases, depth)
		}
	}
}

func hashExpr(h *fnvHasher, expr syntax.Expr, aliases map[string]string, depth int) {
	if expr == nil {
		h.writeByte(tagNil)
		return
	}
	if depth > maxEqDepth {
		h.writeByte(tagDepthCutoff)
		return
	}
	if s, ok := exprStringValue(expr); ok {
		h.writeByte(tagString)
		h.writeString(s)
		return
	}
	if u, ok := exprUint64Value(expr); ok {
		h.writeByte(tagUint64)
		h.writeUint64(u)
		return
	}
	switch e := expr.(type) {
	case *syntax.LiteralExpr:
		switch e.Kind {
		case syntax.LiteralInt:
			if i, err := e.Int64Value(); err == nil {
				h.writeByte(tagNegInt64)
				h.writeInt64(i)
			} else {
				h.writeByte(tagRawInt)
				h.writeString(e.Token.Raw)
			}
		case syntax.LiteralFloat:
			h.writeByte(tagFloat)
			h.writeUint64(canonicalFloatBits(e.FloatVal))
		case syntax.LiteralBool:
			h.writeByte(tagBool)
			if e.BoolVal {
				h.writeByte(1)
			} else {
				h.writeByte(0)
			}
		case syntax.LiteralNull:
			h.writeByte(tagNull)
		default:
			h.writeByte(tagNil)
		}
	case *syntax.DurationExpr:
		sec, nanos := normalizeDuration(e.Seconds, e.Nanos)
		h.writeByte(tagDuration)
		h.writeInt64(sec)
		h.writeInt64(int64(nanos))
	case *syntax.IdentExpr:
		h.writeByte(tagIdent)
		h.writeString(e.Token.Raw)
	case *syntax.VarRefExpr:
		h.writeByte(tagVarRef)
		h.writeString(e.VarName())
	case *syntax.ListExpr:
		h.writeByte(tagList)
		h.writeUint64(uint64(len(e.Elements)))
		for _, el := range e.Elements {
			hashExpr(h, el, aliases, depth+1)
		}
	case *syntax.ObjectExpr:
		h.writeByte(tagObject)
		groups := make(map[string][]*syntax.ObjectEntry, len(e.Entries))
		keys := make([]string, 0, len(e.Entries))
		for i := range e.Entries {
			ent := &e.Entries[i]
			k := ent.KeyName()
			if _, seen := groups[k]; !seen {
				keys = append(keys, k)
			}
			groups[k] = append(groups[k], ent)
		}
		sort.Strings(keys)
		h.writeUint64(uint64(len(keys)))
		for _, k := range keys {
			h.writeString(k)
			grp := groups[k]
			h.writeUint64(uint64(len(grp)))
			for _, ent := range grp {
				hashExpr(h, ent.Value, aliases, depth+1)
			}
		}
	case *syntax.BlockBodyExpr:
		h.writeByte(tagBlockBody)
		hashItemSlice(h, e.Items, "", aliases, depth+1)
	case *syntax.InlineBlockExpr:
		h.writeByte(tagInlineBlock)
		h.writeString(e.Type.Raw)
		labels := normalizedBlockLabels(e.Type.Raw, e.Labels, aliases)
		h.writeUint64(uint64(len(labels)))
		for _, l := range labels {
			h.writeString(l)
		}
		if !e.BodyRef.IsZero() {
			h.writeByte(1)
			h.writeString(syntax.VarName(e.BodyRef))
		} else {
			h.writeByte(0)
			hashItemSlice(h, e.Items, e.Type.Raw, aliases, depth+1)
		}
	case *syntax.CallExpr:
		h.writeByte(tagCall)
		h.writeString(e.Callee.Raw)
		h.writeUint64(uint64(len(e.Args)))
		for _, arg := range e.Args {
			hashExpr(h, arg, aliases, depth+1)
		}
	case *syntax.BadExpr:
		h.writeByte(tagBadExpr)
		h.writeUint64(uint64(len(e.Tokens)))
		for _, tok := range e.Tokens {
			h.writeByte(byte(tok.Kind))
			h.writeString(tok.Raw)
		}
	default:
		h.writeByte(tagNil)
	}
}

// itemsStructEqual confirms exact normalized structural equality of two items.
func itemsStructEqual(a, b syntax.Item, leftAliases, rightAliases map[string]string, depth int) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if depth > maxEqDepth {
		return false
	}
	switch la := a.(type) {
	case *syntax.Attribute:
		rb, ok := b.(*syntax.Attribute)
		if !ok {
			return false
		}
		return la.KeyName() == rb.KeyName() && exprsStructEqual(la.Value, rb.Value, leftAliases, rightAliases, depth+1)
	case *syntax.LetDecl:
		rb, ok := b.(*syntax.LetDecl)
		if !ok {
			return false
		}
		return la.VarName() == rb.VarName() && exprsStructEqual(la.Value, rb.Value, leftAliases, rightAliases, depth+1)
	case *syntax.Block:
		rb, ok := b.(*syntax.Block)
		if !ok {
			return false
		}
		if la.Type.Raw != rb.Type.Raw {
			return false
		}
		if !stringSlicesEqual(
			normalizedBlockLabels(la.Type.Raw, la.Labels, leftAliases),
			normalizedBlockLabels(rb.Type.Raw, rb.Labels, rightAliases),
		) {
			return false
		}
		if la.FoldedType.Raw != rb.FoldedType.Raw {
			return false
		}
		if !stringSlicesEqual(
			normalizedFoldedLabels(la.FoldedLabels, leftAliases),
			normalizedFoldedLabels(rb.FoldedLabels, rightAliases),
		) {
			return false
		}
		leftRef := !la.BodyRef.IsZero()
		rightRef := !rb.BodyRef.IsZero()
		if leftRef != rightRef {
			return false
		}
		if leftRef {
			return syntax.VarName(la.BodyRef) == syntax.VarName(rb.BodyRef)
		}
		return itemSlicesStructEqual(la.Items, rb.Items, la.Type.Raw, leftAliases, rightAliases, depth+1)
	case *syntax.BadItem:
		rb, ok := b.(*syntax.BadItem)
		if !ok {
			return false
		}
		return tokensEqual(la.Tokens, rb.Tokens)
	default:
		return false
	}
}

func itemSlicesStructEqual(a, b []syntax.Item, parentBlockType string, leftAliases, rightAliases map[string]string, depth int) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	if isOrderSensitiveContainer(parentBlockType) {
		for i := range a {
			if !itemsStructEqual(a[i], b[i], leftAliases, rightAliases, depth) {
				return false
			}
		}
		return true
	}
	groupsA := make(map[string][]syntax.Item, len(a))
	for _, it := range a {
		k := itemGroupKey(it, parentBlockType, leftAliases)
		groupsA[k] = append(groupsA[k], it)
	}
	groupsB := make(map[string][]syntax.Item, len(b))
	for _, it := range b {
		k := itemGroupKey(it, parentBlockType, rightAliases)
		groupsB[k] = append(groupsB[k], it)
	}
	if len(groupsA) != len(groupsB) {
		return false
	}
	for k, gA := range groupsA {
		gB := groupsB[k]
		if len(gA) != len(gB) {
			return false
		}
		for i := range gA {
			if !itemsStructEqual(gA[i], gB[i], leftAliases, rightAliases, depth) {
				return false
			}
		}
	}
	return true
}

// exprsStructEqual confirms exact normalized structural equality of two expressions.
func exprsStructEqual(a, b syntax.Expr, leftAliases, rightAliases map[string]string, depth int) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if depth > maxEqDepth {
		return false
	}
	// Normalized string comparison (LiteralString and ConcatStringExpr).
	if sa, okA := exprStringValue(a); okA {
		sb, okB := exprStringValue(b)
		return okB && sa == sb
	}
	if _, okB := exprStringValue(b); okB {
		return false
	}
	// Normalized non-negative int / byte-size comparison.
	if ua, okA := exprUint64Value(a); okA {
		ub, okB := exprUint64Value(b)
		return okB && ua == ub
	}
	if _, okB := exprUint64Value(b); okB {
		return false
	}

	switch la := a.(type) {
	case *syntax.LiteralExpr:
		rb, ok := b.(*syntax.LiteralExpr)
		if !ok || la.Kind != rb.Kind {
			return false
		}
		switch la.Kind {
		case syntax.LiteralInt:
			ia, errA := la.Int64Value()
			ib, errB := rb.Int64Value()
			if errA == nil && errB == nil {
				return ia == ib
			}
			return la.Token.Raw == rb.Token.Raw
		case syntax.LiteralFloat:
			return canonicalFloatBits(la.FloatVal) == canonicalFloatBits(rb.FloatVal)
		case syntax.LiteralBool:
			return la.BoolVal == rb.BoolVal
		case syntax.LiteralNull:
			return true
		default:
			return false
		}
	case *syntax.DurationExpr:
		rb, ok := b.(*syntax.DurationExpr)
		if !ok {
			return false
		}
		sa, na := normalizeDuration(la.Seconds, la.Nanos)
		sb, nb := normalizeDuration(rb.Seconds, rb.Nanos)
		return sa == sb && na == nb
	case *syntax.IdentExpr:
		rb, ok := b.(*syntax.IdentExpr)
		return ok && la.Token.Raw == rb.Token.Raw
	case *syntax.VarRefExpr:
		rb, ok := b.(*syntax.VarRefExpr)
		return ok && la.VarName() == rb.VarName()
	case *syntax.ListExpr:
		rb, ok := b.(*syntax.ListExpr)
		if !ok || len(la.Elements) != len(rb.Elements) {
			return false
		}
		for i := range la.Elements {
			if !exprsStructEqual(la.Elements[i], rb.Elements[i], leftAliases, rightAliases, depth+1) {
				return false
			}
		}
		return true
	case *syntax.ObjectExpr:
		rb, ok := b.(*syntax.ObjectExpr)
		if !ok || len(la.Entries) != len(rb.Entries) {
			return false
		}
		if len(la.Entries) == 0 {
			return true
		}
		groupsA := make(map[string][]*syntax.ObjectEntry, len(la.Entries))
		for i := range la.Entries {
			ent := &la.Entries[i]
			k := ent.KeyName()
			groupsA[k] = append(groupsA[k], ent)
		}
		groupsB := make(map[string][]*syntax.ObjectEntry, len(rb.Entries))
		for i := range rb.Entries {
			ent := &rb.Entries[i]
			k := ent.KeyName()
			groupsB[k] = append(groupsB[k], ent)
		}
		if len(groupsA) != len(groupsB) {
			return false
		}
		for k, gA := range groupsA {
			gB := groupsB[k]
			if len(gA) != len(gB) {
				return false
			}
			for i := range gA {
				if !exprsStructEqual(gA[i].Value, gB[i].Value, leftAliases, rightAliases, depth+1) {
					return false
				}
			}
		}
		return true
	case *syntax.BlockBodyExpr:
		rb, ok := b.(*syntax.BlockBodyExpr)
		if !ok {
			return false
		}
		return itemSlicesStructEqual(la.Items, rb.Items, "", leftAliases, rightAliases, depth+1)
	case *syntax.InlineBlockExpr:
		rb, ok := b.(*syntax.InlineBlockExpr)
		if !ok {
			return false
		}
		if la.Type.Raw != rb.Type.Raw {
			return false
		}
		if !stringSlicesEqual(
			normalizedBlockLabels(la.Type.Raw, la.Labels, leftAliases),
			normalizedBlockLabels(rb.Type.Raw, rb.Labels, rightAliases),
		) {
			return false
		}
		leftRef := !la.BodyRef.IsZero()
		rightRef := !rb.BodyRef.IsZero()
		if leftRef != rightRef {
			return false
		}
		if leftRef {
			return syntax.VarName(la.BodyRef) == syntax.VarName(rb.BodyRef)
		}
		return itemSlicesStructEqual(la.Items, rb.Items, la.Type.Raw, leftAliases, rightAliases, depth+1)
	case *syntax.CallExpr:
		rb, ok := b.(*syntax.CallExpr)
		if !ok || la.Callee.Raw != rb.Callee.Raw || len(la.Args) != len(rb.Args) {
			return false
		}
		for i := range la.Args {
			if !exprsStructEqual(la.Args[i], rb.Args[i], leftAliases, rightAliases, depth+1) {
				return false
			}
		}
		return true
	case *syntax.BadExpr:
		rb, ok := b.(*syntax.BadExpr)
		return ok && tokensEqual(la.Tokens, rb.Tokens)
	default:
		return false
	}
}

func tokensEqual(a, b []syntax.Token) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Kind != b[i].Kind || a[i].Raw != b[i].Raw {
			return false
		}
	}
	return true
}
