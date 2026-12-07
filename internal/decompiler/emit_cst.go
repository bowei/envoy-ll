package decompiler

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

type cstEmitter struct {
	reg               *schema.SchemaRegistry
	preserveByteUnits bool
	enableStringSplit bool
	aliases           *typeAliasTable
	comments          *yamlCommentIndex
}

// emitDocumentCST synthesizes a canonical zero-span *syntax.File CST from an
// *ir.IRDocument ready for syntax.Format(cst).
func emitDocumentCST(doc *ir.IRDocument, reg *schema.SchemaRegistry, preserveByteUnits bool, enableTypeAliases bool, enableStringSplit bool) *syntax.File {
	file, _ := emitDocumentCSTWithComments(doc, reg, preserveByteUnits, enableTypeAliases, enableStringSplit, "", nil)
	return file
}

// emitDocumentCSTWithComments synthesizes a canonical zero-span *syntax.File CST
// from an *ir.IRDocument, attaching preserved YAML comments when comments != nil,
// and returning the count of unmatched YAML comment anchors (if any).
func emitDocumentCSTWithComments(
	doc *ir.IRDocument,
	reg *schema.SchemaRegistry,
	preserveByteUnits bool,
	enableTypeAliases bool,
	enableStringSplit bool,
	detectedFmt schema.WireFormat,
	comments *yamlCommentIndex,
) (*syntax.File, int) {
	var aliases *typeAliasTable
	if enableTypeAliases {
		aliases = buildTypeAliasTable(doc, reg)
	}
	e := &cstEmitter{
		reg:               reg,
		preserveByteUnits: preserveByteUnits,
		enableStringSplit: enableStringSplit,
		aliases:           aliases,
		comments:          comments,
	}
	var items []syntax.Item

	if doc.APIVersion != "" {
		items = append(items, syntax.NewAttribute("envoy_api", syntax.NewString(doc.APIVersion)))
	}

	if e.aliases != nil && len(e.aliases.entries) > 0 {
		aliasItems := make([]syntax.Item, len(e.aliases.entries))
		for i, entry := range e.aliases.entries {
			aliasItems[i] = syntax.NewAttribute(entry.Alias, syntax.NewString(entry.Prefix))
		}
		items = append(items, syntax.NewDirectiveBlock("%type_alias", aliasItems...))
	}

	bootstrapBase := ""
	if doc.Bootstrap != nil {
		if detectedFmt == schema.FormatResourceYAML {
			bootstrapBase = "doc[0]"
		}
		items = append(items, e.emitBootstrap(doc.Bootstrap, bootstrapBase))
	}

	counts := make(map[string]int)
	firstStatic := true
	for resIdx, res := range doc.Resources {
		if res == nil {
			continue
		}
		resPath, claimPaths := resolveTopLevelResourcePaths(detectedFmt, doc.Bootstrap != nil, res, resIdx, counts, &firstStatic)
		if blk := e.emitResource(res, resPath, claimPaths...); blk != nil {
			items = append(items, blk)
		}
	}

	file := syntax.NewFile("", items...)
	unmatchedCount := 0
	if e.comments != nil {
		if len(e.comments.fileHeader) > 0 {
			syntax.AttachFileHeaderComments(file, e.comments.fileHeader)
		}
		if len(e.comments.eof) > 0 {
			syntax.AttachEOFComments(file, e.comments.eof)
		}
		if unmatched, count := e.comments.unclaimedComments(); len(unmatched) > 0 {
			syntax.AttachUnmatchedComments(file, unmatched)
			unmatchedCount = count
		}
	}
	return file, unmatchedCount
}

func resolveTopLevelResourcePaths(
	detectedFmt schema.WireFormat,
	hasBootstrap bool,
	res *ir.ResourceNode,
	resIdx int,
	counts map[string]int,
	firstStatic *bool,
) (basePath string, claimPaths []string) {
	switch detectedFmt {
	case schema.FormatBootstrapYAML:
		if res.Kind == ir.KindTypedResource {
			// NoSugar top-level Bootstrap: fields live directly at root "".
			return "", nil
		}
		return resolveBootstrapStaticResourcePaths("", res, counts, firstStatic)

	case schema.FormatXDSSnapshotYAML:
		key := xdsSnapshotListKey(res)
		if key == "" {
			return "", nil
		}
		idx := counts[key]
		counts[key] = idx + 1
		basePath = indexPath(key, idx)
		if idx == 0 {
			claimPaths = append(claimPaths, key)
		}
		claimPaths = append(claimPaths, basePath)
		return basePath, claimPaths

	case schema.FormatResourceYAML:
		if hasBootstrap {
			return resolveBootstrapStaticResourcePaths("doc[0]", res, counts, firstStatic)
		}
		basePath = fmt.Sprintf("doc[%d]", resIdx)
		return basePath, []string{basePath}

	default:
		return "", nil
	}
}

func resolveBootstrapStaticResourcePaths(
	rootPrefix string,
	res *ir.ResourceNode,
	counts map[string]int,
	firstStatic *bool,
) (basePath string, claimPaths []string) {
	var key string
	switch res.Kind {
	case ir.KindListener:
		key = "listeners"
	case ir.KindCluster:
		key = "clusters"
	case ir.KindSecret:
		key = "secrets"
	default:
		return "", nil
	}
	staticRoot := childPath(rootPrefix, "static_resources")
	listPath := childPath(staticRoot, key)
	idx := counts[key]
	counts[key] = idx + 1
	basePath = indexPath(listPath, idx)
	if *firstStatic {
		claimPaths = append(claimPaths, staticRoot)
		*firstStatic = false
	}
	if idx == 0 {
		claimPaths = append(claimPaths, listPath)
	}
	claimPaths = append(claimPaths, basePath)
	return basePath, claimPaths
}

func xdsSnapshotListKey(res *ir.ResourceNode) string {
	switch res.Kind {
	case ir.KindListener:
		return "listeners"
	case ir.KindRouteConfig:
		return "routes"
	case ir.KindCluster:
		return "clusters"
	case ir.KindEndpoints:
		return "endpoints"
	case ir.KindSecret:
		return "secrets"
	case ir.KindTypedResource:
		if tm, ok := res.Spec.(*ir.TypedMessage); ok && tm != nil {
			switch {
			case strings.HasSuffix(tm.TypeURL, ".Listener"):
				return "listeners"
			case strings.HasSuffix(tm.TypeURL, ".RouteConfiguration"):
				return "routes"
			case strings.HasSuffix(tm.TypeURL, ".Cluster"):
				return "clusters"
			case strings.HasSuffix(tm.TypeURL, ".ClusterLoadAssignment"):
				return "endpoints"
			case strings.HasSuffix(tm.TypeURL, ".Secret"):
				return "secrets"
			}
		}
	}
	return ""
}

func childPath(base, key string) string {
	if base == "" {
		return key
	}
	if key == "" {
		return base
	}
	return base + "." + key
}

func indexPath(base string, idx int) string {
	if base == "" {
		return fmt.Sprintf("[%d]", idx)
	}
	return fmt.Sprintf("%s[%d]", base, idx)
}

func dottedPaths(basePath string, segs []string) (outerToInner []string, innerToOuter []string, leafPath string) {
	outerToInner = make([]string, len(segs))
	cur := basePath
	for i, seg := range segs {
		cur = childPath(cur, seg)
		outerToInner[i] = cur
	}
	leafPath = cur
	innerToOuter = make([]string, len(segs))
	for i := range segs {
		innerToOuter[i] = outerToInner[len(segs)-1-i]
	}
	return outerToInner, innerToOuter, leafPath
}

func (e *cstEmitter) claimAllLeadingAndInline(paths ...string) (leading []string, inline string) {
	if e.comments == nil || len(paths) == 0 {
		return nil, ""
	}
	leading = e.comments.claimLeading(paths...)
	for _, p := range paths {
		if c := e.comments.claimInline(p); c != "" {
			if inline == "" {
				inline = c
			} else {
				leading = append(leading, c)
			}
		}
	}
	return leading, inline
}

func (e *cstEmitter) attachItemComments(item syntax.Item, paths ...string) {
	if e.comments == nil || item == nil || len(paths) == 0 {
		return
	}
	leading, inline := e.claimAllLeadingAndInline(paths...)
	if len(leading) > 0 {
		syntax.AttachLeadingComments(item, leading)
	}
	if inline != "" {
		syntax.AttachInlineComment(item, inline)
	}
}

func (e *cstEmitter) attachItemCommentsWithSubtree(item syntax.Item, subtreePath string, directPaths ...string) {
	if e.comments == nil || item == nil {
		return
	}
	leading, inline := e.claimAllLeadingAndInline(directPaths...)
	if subtreePath != "" {
		if sub := e.comments.claimSubtreeLeading(subtreePath); len(sub) > 0 {
			leading = append(leading, sub...)
		}
		for {
			sub := e.comments.claimSubtreeInline(subtreePath)
			if sub == "" {
				break
			}
			if inline == "" {
				inline = sub
			} else {
				leading = append(leading, sub)
			}
		}
	}
	if len(leading) > 0 {
		syntax.AttachLeadingComments(item, leading)
	}
	if inline != "" {
		syntax.AttachInlineComment(item, inline)
	}
}

func (e *cstEmitter) emitAttr(key string, val syntax.Expr, paths ...string) *syntax.Attribute {
	attr := syntax.NewAttribute(key, val)
	e.attachItemComments(attr, paths...)
	return attr
}

func (e *cstEmitter) emitDottedAttr(basePath string, segs []string, leafVal ir.Value) *syntax.Attribute {
	outerToInner, innerToOuter, leafPath := dottedPaths(basePath, segs)
	expr := e.emitValueExpr(leafVal, leafPath)
	attr := syntax.NewDottedAttribute(segs, expr)
	if e.comments != nil {
		leading := e.comments.claimLeading(outerToInner...)
		inline := ""
		for _, p := range innerToOuter {
			if c := e.comments.claimInline(p); c != "" {
				if inline == "" {
					inline = c
				} else {
					leading = append(leading, c)
				}
			}
		}
		if len(leading) > 0 {
			syntax.AttachLeadingComments(attr, leading)
		}
		if inline != "" {
			syntax.AttachInlineComment(attr, inline)
		}
	}
	return attr
}

func (e *cstEmitter) emitDottedObjectEntry(basePath string, segs []string, leafVal ir.Value) syntax.ObjectEntry {
	outerToInner, innerToOuter, leafPath := dottedPaths(basePath, segs)
	expr := e.emitValueExpr(leafVal, leafPath)
	ent := syntax.NewDottedObjectEntry(segs, expr)
	if e.comments != nil {
		leading := e.comments.claimLeading(outerToInner...)
		inline := ""
		for _, p := range innerToOuter {
			if c := e.comments.claimInline(p); c != "" {
				if inline == "" {
					inline = c
				} else {
					leading = append(leading, c)
				}
			}
		}
		if len(leading) > 0 {
			syntax.AttachObjectEntryLeadingComments(&ent, leading)
		}
		if inline != "" {
			syntax.AttachObjectEntryInlineComment(&ent, inline)
		}
	}
	return ent
}

func (e *cstEmitter) isSingleLineScalarValue(val ir.Value) bool {
	switch v := val.(type) {
	case *ir.StringValue:
		if e.enableStringSplit {
			if _, split := splitLongString(v.Val); split {
				return false
			}
		}
		return true
	case *ir.IntValue, *ir.UintValue, *ir.FloatValue, *ir.BoolValue,
		*ir.NullValue, *ir.EnumValue, *ir.DurationValue, *ir.ByteSizeValue:
		return true
	default:
		return false
	}
}

func (e *cstEmitter) typeLabelToken(raw string, allowDomain bool) syntax.Token {
	if e.aliases != nil {
		if pkgPrefix, rest, ok := splitTypeLabel(raw, e.reg, allowDomain); ok {
			if alias, found := e.aliases.prefixToAlias[pkgPrefix]; found {
				return syntax.NewLabelQualified(alias, rest)
			}
		}
	}
	return syntax.NewLabelString(raw)
}

func appendSection(items *[]syntax.Item, item syntax.Item) {
	if item == nil {
		return
	}
	if len(*items) > 0 {
		item = syntax.WithBlankLineBefore(item)
	}
	*items = append(*items, item)
}

func (e *cstEmitter) appendPassthrough(items *[]syntax.Item, pt ir.Passthrough, blankBefore bool, basePath string) {
	if len(pt.ExtraFields) > 0 {
		first := true
		for _, fe := range pt.ExtraFields {
			item := e.emitExtraFieldItem(fe, basePath)
			if first && blankBefore {
				appendSection(items, item)
			} else {
				*items = append(*items, item)
			}
			first = false
		}
	}
	if len(pt.RawFields) > 0 {
		rawBlk := e.emitRawBlock(pt.RawFields, basePath)
		if blankBefore {
			appendSection(items, rawBlk)
		} else {
			*items = append(*items, rawBlk)
		}
	}
	if len(pt.UnknownFields) > 0 {
		ufBlk := e.emitUnknownFieldsBlock(pt.UnknownFields)
		if blankBefore {
			appendSection(items, ufBlk)
		} else {
			*items = append(*items, ufBlk)
		}
	}
}

func passthroughIsEmpty(pt ir.Passthrough) bool {
	return len(pt.ExtraFields) == 0 && len(pt.RawFields) == 0 && len(pt.UnknownFields) == 0
}

func foldDottedPath(name string, val ir.Value) ([]string, ir.Value) {
	path := []string{name}
	if !syntax.IsValidIdent(name) {
		return path, val
	}
	for {
		ov, ok := val.(*ir.ObjectValue)
		if !ok || ov == nil || len(ov.Entries) != 1 || !syntax.IsValidIdent(ov.Entries[0].Name) {
			break
		}
		path = append(path, ov.Entries[0].Name)
		val = ov.Entries[0].Value
	}
	return path, val
}

func (e *cstEmitter) tryEmitFoldedExtension(blockType, name string, tm *ir.TypedMessage, raw *ir.RawExtension, canFold bool, innerPath string, claimPaths ...string) (*syntax.Block, bool) {
	return e.tryEmitFoldedExtensionWithLabel(blockType, syntax.NewLabelString(name), tm, raw, canFold, innerPath, claimPaths...)
}

func (e *cstEmitter) tryEmitFoldedExtensionWithLabel(blockType string, label syntax.Token, tm *ir.TypedMessage, raw *ir.RawExtension, canFold bool, innerPath string, claimPaths ...string) (*syntax.Block, bool) {
	if !canFold || (tm == nil && raw == nil) {
		return nil, false
	}
	var blk *syntax.Block
	if tm != nil {
		blk = syntax.NewFoldedBlock(blockType, "", "typed", e.typeLabelToken(tm.TypeURL, true), e.emitTypedMessageItems(tm, innerPath)...)
	} else if raw.Encoding == ir.EncodingWireBytes {
		blk = syntax.NewFoldedBlock(blockType, "", "any_raw", e.typeLabelToken(raw.TypeURL, true),
			syntax.NewAttribute("value_base64", syntax.NewString(base64.StdEncoding.EncodeToString(raw.RawBytes))),
		)
	} else {
		items := make([]syntax.Item, 0, len(raw.JSONFields))
		for _, fe := range raw.JSONFields {
			path, leafVal := foldDottedPath(fe.Name, fe.Value)
			items = append(items, e.emitDottedAttr(innerPath, path, leafVal))
		}
		blk = syntax.NewFoldedBlock(blockType, "", "any", e.typeLabelToken(raw.TypeURL, true), items...)
	}
	blk.Labels = []syntax.Token{label}
	e.attachItemComments(blk, claimPaths...)
	return blk, true
}

func (e *cstEmitter) emitExtraFieldItem(fe ir.FieldEntry, basePath string) syntax.Item {
	fePath := childPath(basePath, fe.Name)
	if ov, ok := fe.Value.(*ir.ObjectValue); ok && ov != nil && syntax.IsValidIdent(fe.Name) {
		subItems := make([]syntax.Item, 0, len(ov.Entries))
		for _, child := range ov.Entries {
			path, leafVal := foldDottedPath(child.Name, child.Value)
			subItems = append(subItems, e.emitDottedAttr(fePath, path, leafVal))
		}
		blk := syntax.NewBlock(fe.Name, nil, subItems...)
		e.attachItemComments(blk, fePath)
		return blk
	}
	return e.emitAttr(fe.Name, e.emitValueExpr(fe.Value, fePath), fePath)
}

func (e *cstEmitter) emitRawBlock(entries []ir.FieldEntry, basePath string) *syntax.Block {
	items := make([]syntax.Item, 0, len(entries))
	for _, fe := range entries {
		path, leafVal := foldDottedPath(fe.Name, fe.Value)
		items = append(items, e.emitDottedAttr(basePath, path, leafVal))
	}
	return syntax.NewBlock("raw", nil, items...)
}

func (e *cstEmitter) emitUnknownFieldsBlock(ufs []ir.UnknownField) *syntax.Block {
	items := make([]syntax.Item, 0, len(ufs))
	for _, uf := range ufs {
		items = append(items, syntax.NewBlock("field", nil,
			syntax.NewAttribute("number", syntax.NewInt(int64(uf.Number))),
			syntax.NewAttribute("wire_type", syntax.NewInt(int64(uf.WireType))),
			syntax.NewAttribute("data_base64", syntax.NewString(base64.StdEncoding.EncodeToString(uf.Data))),
		))
	}
	return syntax.NewBlock("unknown_fields", nil, items...)
}

func (e *cstEmitter) emitTypedBlock(tm *ir.TypedMessage, basePath string, claimPaths ...string) *syntax.Block {
	blk := syntax.NewBlockWithLabels("typed", []syntax.Token{e.typeLabelToken(tm.TypeURL, true)}, e.emitTypedMessageItems(tm, basePath)...)
	if len(claimPaths) > 0 {
		e.attachItemComments(blk, claimPaths...)
	} else if basePath != "" {
		e.attachItemComments(blk, basePath)
	}
	return blk
}

func (e *cstEmitter) emitTypedInlineBlock(tm *ir.TypedMessage, basePath string) *syntax.InlineBlockExpr {
	return syntax.NewInlineBlockWithLabels("typed", []syntax.Token{e.typeLabelToken(tm.TypeURL, true)}, e.emitTypedMessageItems(tm, basePath)...)
}

func (e *cstEmitter) emitTypedMessageItems(tm *ir.TypedMessage, basePath string) []syntax.Item {
	var items []syntax.Item
	for _, fe := range tm.Fields {
		path, leafVal := foldDottedPath(fe.Name, fe.Value)
		items = append(items, e.emitDottedAttr(basePath, path, leafVal))
	}
	e.appendPassthrough(&items, tm.Passthrough, len(items) > 0, basePath)
	return items
}

func (e *cstEmitter) emitRawExtensionBlock(ext *ir.RawExtension, basePath string, claimPaths ...string) *syntax.Block {
	lbl := e.typeLabelToken(ext.TypeURL, true)
	var blk *syntax.Block
	if ext.Encoding == ir.EncodingWireBytes {
		blk = syntax.NewBlockWithLabels("any_raw", []syntax.Token{lbl},
			syntax.NewAttribute("value_base64", syntax.NewString(base64.StdEncoding.EncodeToString(ext.RawBytes))),
		)
	} else {
		items := make([]syntax.Item, 0, len(ext.JSONFields))
		for _, fe := range ext.JSONFields {
			path, leafVal := foldDottedPath(fe.Name, fe.Value)
			items = append(items, e.emitDottedAttr(basePath, path, leafVal))
		}
		blk = syntax.NewBlockWithLabels("any", []syntax.Token{lbl}, items...)
	}
	if len(claimPaths) > 0 {
		e.attachItemComments(blk, claimPaths...)
	} else if basePath != "" {
		e.attachItemComments(blk, basePath)
	}
	return blk
}

func (e *cstEmitter) emitRawExtensionInlineBlock(ext *ir.RawExtension, basePath string) *syntax.InlineBlockExpr {
	lbl := e.typeLabelToken(ext.TypeURL, true)
	if ext.Encoding == ir.EncodingWireBytes {
		return syntax.NewInlineBlockWithLabels("any_raw", []syntax.Token{lbl},
			syntax.NewAttribute("value_base64", syntax.NewString(base64.StdEncoding.EncodeToString(ext.RawBytes))),
		)
	}
	items := make([]syntax.Item, 0, len(ext.JSONFields))
	for _, fe := range ext.JSONFields {
		path, leafVal := foldDottedPath(fe.Name, fe.Value)
		items = append(items, e.emitDottedAttr(basePath, path, leafVal))
	}
	return syntax.NewInlineBlockWithLabels("any", []syntax.Token{lbl}, items...)
}

// --- Value & Primitive Expression Emitters ---

// emitStringExpr emits either a parenthesized multi-line ConcatStringExpr (when
// string splitting is enabled and s exceeds 100 chars with a clear split point)
// or a plain double-quoted string LiteralExpr.
func (e *cstEmitter) emitStringExpr(s string) syntax.Expr {
	if e.enableStringSplit {
		if chunks, ok := splitLongString(s); ok {
			return syntax.NewConcatString(chunks...)
		}
	}
	return syntax.NewString(s)
}

func (e *cstEmitter) emitValueExpr(val ir.Value, basePath string) syntax.Expr {
	switch v := val.(type) {
	case *ir.StringValue:
		return e.emitStringExpr(v.Val)
	case *ir.IntValue:
		return syntax.NewInt(v.Val)
	case *ir.UintValue:
		return syntax.NewUint(v.Val)
	case *ir.FloatValue:
		return syntax.NewFloat(v.Val)
	case *ir.BoolValue:
		return syntax.NewBool(v.Val)
	case *ir.NullValue:
		return syntax.NewNull()
	case *ir.EnumValue:
		if v.IsExplicitNumber {
			return syntax.NewCall("enum", syntax.NewInt(int64(v.Number)))
		}
		return syntax.NewIdent(v.Name)
	case *ir.DurationValue:
		return syntax.NewDuration(v.Seconds, v.Nanos)
	case *ir.ByteSizeValue:
		return byteSizeExprFromRaw(v.Bytes, v.Raw)
	case *ir.DataSourceValue:
		return e.emitDataSourceExpr(v.Source)
	case *ir.SDSRefValue:
		return e.emitSDSRefExpr(v, basePath)
	case *ir.ListValue:
		elems := make([]syntax.Expr, len(v.Elements))
		for i, el := range v.Elements {
			elemPath := indexPath(basePath, i)
			var promotedInline string
			var promotedExtraLead []string
			if e.comments != nil {
				if ov, ok := el.(*ir.ObjectValue); ok && ov != nil && len(ov.Entries) == 1 {
					segs, leafVal := foldDottedPath(ov.Entries[0].Name, ov.Entries[0].Value)
					if e.isSingleLineScalarValue(leafVal) {
						outerToInner, innerToOuter, _ := dottedPaths(elemPath, segs)
						if !e.comments.hasUnclaimedLeading(outerToInner...) {
							for _, p := range innerToOuter {
								if c := e.comments.claimInline(p); c != "" {
									if promotedInline == "" {
										promotedInline = c
									} else {
										promotedExtraLead = append(promotedExtraLead, c)
									}
								}
							}
						}
					}
				}
			}
			expr := e.emitValueExpr(el, elemPath)
			if e.comments != nil {
				leading, inline := e.claimAllLeadingAndInline(elemPath)
				if promotedInline != "" {
					if inline == "" {
						inline = promotedInline
					} else {
						leading = append(leading, promotedInline)
					}
				}
				if len(promotedExtraLead) > 0 {
					leading = append(leading, promotedExtraLead...)
				}
				if len(leading) > 0 {
					syntax.AttachExprLeadingComments(expr, leading)
				}
				if inline != "" {
					syntax.AttachExprInlineComment(expr, inline)
				}
			}
			elems[i] = expr
		}
		return syntax.NewList(elems...)
	case *ir.ObjectValue:
		entries := make([]syntax.ObjectEntry, len(v.Entries))
		for i, fe := range v.Entries {
			path, leafVal := foldDottedPath(fe.Name, fe.Value)
			entries[i] = e.emitDottedObjectEntry(basePath, path, leafVal)
		}
		return syntax.NewObject(entries...)
	case *ir.TypedMessageValue:
		return e.emitTypedInlineBlock(v.Message, basePath)
	case *ir.RawExtensionValue:
		return e.emitRawExtensionInlineBlock(v.Extension, basePath)
	default:
		return syntax.NewNull()
	}
}

func byteSizeExprFromRaw(bytes uint64, raw string) syntax.Expr {
	for _, unit := range []syntax.ByteUnit{
		syntax.UnitTiB, syntax.UnitGiB, syntax.UnitMiB, syntax.UnitKiB,
		syntax.UnitTB, syntax.UnitGB, syntax.UnitMB, syntax.UnitKB, syntax.UnitB,
	} {
		if strings.HasSuffix(raw, string(unit)) {
			return syntax.NewByteSize(bytes, unit)
		}
	}
	return syntax.NewUint(bytes)
}

func (e *cstEmitter) emitByteSizeOrUint(v uint64) syntax.Expr {
	if e.preserveByteUnits {
		if raw, ok := schema.FormatByteSizeCanonical(v); ok {
			return byteSizeExprFromRaw(v, raw)
		}
	}
	return syntax.NewUint(v)
}

func emitEnumExpr(val string) syntax.Expr {
	if strings.HasPrefix(val, "enum(") && strings.HasSuffix(val, ")") {
		numStr := val[len("enum(") : len(val)-1]
		if n, err := strconv.ParseInt(numStr, 10, 32); err == nil {
			return syntax.NewCall("enum", syntax.NewInt(n))
		}
	}
	return syntax.NewIdent(val)
}

func (e *cstEmitter) emitStringList(ss []string, basePath string) *syntax.ListExpr {
	elems := make([]syntax.Expr, len(ss))
	for i, s := range ss {
		expr := syntax.NewString(s)
		if e.comments != nil && basePath != "" {
			elemPath := indexPath(basePath, i)
			leading, inline := e.claimAllLeadingAndInline(elemPath)
			if len(leading) > 0 {
				syntax.AttachExprLeadingComments(expr, leading)
			}
			if inline != "" {
				syntax.AttachExprInlineComment(expr, inline)
			}
		}
		elems[i] = expr
	}
	return syntax.NewList(elems...)
}

func (e *cstEmitter) emitUint32List(nums []uint32, basePath string) *syntax.ListExpr {
	elems := make([]syntax.Expr, len(nums))
	for i, n := range nums {
		expr := syntax.NewUint(uint64(n))
		if e.comments != nil && basePath != "" {
			elemPath := indexPath(basePath, i)
			leading, inline := e.claimAllLeadingAndInline(elemPath)
			if len(leading) > 0 {
				syntax.AttachExprLeadingComments(expr, leading)
			}
			if inline != "" {
				syntax.AttachExprInlineComment(expr, inline)
			}
		}
		elems[i] = expr
	}
	return syntax.NewList(elems...)
}

func (e *cstEmitter) emitDataSourceExpr(ds *ir.DataSource) syntax.Expr {
	if ds == nil {
		return syntax.NewNull()
	}
	switch ds.Kind {
	case ir.DataSourceFilename:
		return syntax.NewCall("file", syntax.NewString(ds.Value))
	case ir.DataSourceInlineString:
		return syntax.NewCall("inline", e.emitStringExpr(ds.Value))
	case ir.DataSourceInlineBytes:
		return syntax.NewCall("inline_bytes", syntax.NewString(base64.StdEncoding.EncodeToString(ds.Bytes)))
	case ir.DataSourceEnvironmentVariable:
		return syntax.NewCall("env", syntax.NewString(ds.Value))
	default:
		return syntax.NewObject()
	}
}

func (e *cstEmitter) emitDataSourceItem(fieldName string, ds *ir.DataSource, dsPath string, extraClaimPaths ...string) syntax.Item {
	if ds == nil {
		return nil
	}
	claim := append(append([]string(nil), extraClaimPaths...), dsPath)
	if !ds.UseBlockForm {
		attr := syntax.NewAttribute(fieldName, e.emitDataSourceExpr(ds))
		e.attachItemCommentsWithSubtree(attr, dsPath, claim...)
		return attr
	}
	var items []syntax.Item
	switch ds.Kind {
	case ir.DataSourceFilename:
		items = append(items, e.emitAttr("filename", syntax.NewString(ds.Value), childPath(dsPath, "filename")))
	case ir.DataSourceInlineString:
		items = append(items, e.emitAttr("inline_string", e.emitStringExpr(ds.Value), childPath(dsPath, "inline_string")))
	case ir.DataSourceInlineBytes:
		items = append(items, e.emitAttr("inline_bytes", syntax.NewString(base64.StdEncoding.EncodeToString(ds.Bytes)), childPath(dsPath, "inline_bytes")))
	case ir.DataSourceEnvironmentVariable:
		items = append(items, e.emitAttr("environment_variable", syntax.NewString(ds.Value), childPath(dsPath, "environment_variable")))
	}
	if ds.WatchedDirectory != nil {
		wdPath := childPath(dsPath, "watched_directory")
		wdBlk := syntax.NewBlock("watched_directory", nil, e.emitTypedMessageItems(ds.WatchedDirectory, wdPath)...)
		e.attachItemComments(wdBlk, wdPath)
		items = append(items, wdBlk)
	}
	e.appendPassthrough(&items, ds.Passthrough, false, dsPath)
	blk := syntax.NewBlock(fieldName, nil, items...)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitAddressItem(fieldName string, addr *ir.AddressSpec, addrPath string, extraClaimPaths ...string) syntax.Item {
	if addr == nil {
		return nil
	}
	if shorthand, ok := formatAddressShorthand(addr); ok {
		attr := syntax.NewAttribute(fieldName, syntax.NewString(shorthand))
		claim := append(append([]string(nil), extraClaimPaths...), addrPath, childPath(addrPath, "socket_address"), childPath(addrPath, "pipe"))
		e.attachItemCommentsWithSubtree(attr, addrPath, claim...)
		return attr
	}
	return e.emitAddressBlock(fieldName, addr, addrPath, extraClaimPaths...)
}

func (e *cstEmitter) emitAddressBlock(blockName string, addr *ir.AddressSpec, addrPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item
	claim := append(append([]string(nil), extraClaimPaths...), addrPath)
	switch addr.Kind {
	case ir.AddressSocket:
		saPath := childPath(addrPath, "socket_address")
		claim = append(claim, saPath)
		if addr.IP != "" {
			items = append(items, e.emitAttr("ip", syntax.NewString(addr.IP), childPath(saPath, "address")))
		}
		if addr.HasPort {
			items = append(items, e.emitAttr("port", syntax.NewUint(uint64(addr.Port)), childPath(saPath, "port_value")))
		}
		if addr.NamedPort != "" {
			items = append(items, e.emitAttr("named_port", syntax.NewString(addr.NamedPort), childPath(saPath, "named_port")))
		}
		if addr.Protocol != "" {
			items = append(items, e.emitAttr("protocol", emitEnumExpr(addr.Protocol), childPath(saPath, "protocol")))
		}
		if addr.ResolverName != "" {
			items = append(items, e.emitAttr("resolver_name", syntax.NewString(addr.ResolverName), childPath(saPath, "resolver_name")))
		}
		if addr.IPv4Compat {
			items = append(items, e.emitAttr("ipv4_compat", syntax.NewBool(true), childPath(saPath, "ipv4_compat")))
		}
	case ir.AddressPipe:
		pipePath := childPath(addrPath, "pipe")
		var pipeItems []syntax.Item
		if addr.PipePath != "" {
			pipeItems = append(pipeItems, e.emitAttr("path", syntax.NewString(addr.PipePath), childPath(pipePath, "path")))
		}
		if addr.PipeMode != 0 {
			pipeItems = append(pipeItems, e.emitAttr("mode", syntax.NewUint(uint64(addr.PipeMode)), childPath(pipePath, "mode")))
		}
		pipeBlk := syntax.NewBlock("pipe", nil, pipeItems...)
		e.attachItemComments(pipeBlk, pipePath)
		items = append(items, pipeBlk)
	case ir.AddressEnvoyInternal:
		eiaPath := childPath(addrPath, "envoy_internal_address")
		var intItems []syntax.Item
		if addr.InternalServerListener != "" {
			intItems = append(intItems, e.emitAttr("server_listener_name", syntax.NewString(addr.InternalServerListener), childPath(eiaPath, "server_listener_name")))
		}
		if addr.InternalEndpointID != "" {
			intItems = append(intItems, e.emitAttr("endpoint_id", syntax.NewString(addr.InternalEndpointID), childPath(eiaPath, "endpoint_id")))
		}
		intBlk := syntax.NewBlock("envoy_internal", nil, intItems...)
		e.attachItemComments(intBlk, eiaPath)
		items = append(items, intBlk)
	}
	e.appendPassthrough(&items, addr.Passthrough, false, addrPath)
	blk := syntax.NewBlock(blockName, nil, items...)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitSDSRefExpr(ref *ir.SDSRefValue, sdsPath string) syntax.Expr {
	if ref == nil {
		return syntax.NewNull()
	}
	if ref.SDSConfig == nil {
		return syntax.NewCall("sds", syntax.NewString(ref.Name))
	}
	return syntax.NewCall("sds", syntax.NewString(ref.Name), e.emitTypedInlineBlock(ref.SDSConfig, childPath(sdsPath, "sds_config")))
}

func (e *cstEmitter) emitCidrRangeBlock(blockName string, cr *ir.CidrRangeSpec, crPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item
	if cr.AddressPrefix != "" {
		items = append(items, e.emitAttr("address_prefix", syntax.NewString(cr.AddressPrefix), childPath(crPath, "address_prefix")))
	}
	if cr.PrefixLen != nil {
		items = append(items, e.emitAttr("prefix_len", syntax.NewUint(uint64(*cr.PrefixLen)), childPath(crPath, "prefix_len")))
	}
	e.appendPassthrough(&items, cr.Passthrough, false, crPath)
	blk := syntax.NewBlock(blockName, nil, items...)
	claim := append(append([]string(nil), extraClaimPaths...), crPath)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitHeaderMutationsBlock(blockName string, hm *ir.HeaderMutationsSpec, parentPath, addField, removeField string) *syntax.Block {
	addListPath := childPath(parentPath, addField)
	removeListPath := ""
	if removeField != "" {
		removeListPath = childPath(parentPath, removeField)
	}
	var items []syntax.Item
	if hm.UseShorthand && len(hm.Options) > 0 {
		subKind := "add"
		if hm.Options[0].AppendAction == "OVERWRITE_IF_EXISTS_OR_ADD" {
			subKind = "set"
		}
		subItems := make([]syntax.Item, len(hm.Options))
		for i, opt := range hm.Options {
			optPath := indexPath(addListPath, i)
			attr := syntax.NewQuotedAttribute(opt.Key, e.emitStringExpr(opt.Value))
			e.attachItemCommentsWithSubtree(attr, optPath, optPath)
			subItems[i] = attr
		}
		subBlk := syntax.NewBlock(subKind, nil, subItems...)
		if addField != blockName {
			e.attachItemComments(subBlk, addListPath)
		}
		items = append(items, subBlk)
	} else {
		for i, opt := range hm.Options {
			optPath := indexPath(addListPath, i)
			hdrPath := childPath(optPath, "header")
			var hItems []syntax.Item
			hItems = append(hItems, e.emitAttr("value", e.emitStringExpr(opt.Value), childPath(hdrPath, "value")))
			if opt.AppendAction != "" {
				hItems = append(hItems, e.emitAttr("append_action", emitEnumExpr(opt.AppendAction), childPath(optPath, "append_action")))
			}
			if opt.AppendDeprecated != nil {
				hItems = append(hItems, e.emitAttr("append", syntax.NewBool(*opt.AppendDeprecated), childPath(optPath, "append")))
			}
			if opt.KeepEmptyValue {
				hItems = append(hItems, e.emitAttr("keep_empty_value", syntax.NewBool(true), childPath(optPath, "keep_empty_value")))
			}
			e.appendPassthrough(&hItems, opt.Passthrough, false, optPath)
			hBlk := syntax.NewBlock("header", []string{opt.Key}, hItems...)
			var claim []string
			if i == 0 && addField != blockName {
				claim = append(claim, addListPath)
			}
			claim = append(claim, optPath, hdrPath, childPath(hdrPath, "key"))
			e.attachItemComments(hBlk, claim...)
			items = append(items, hBlk)
		}
	}
	if len(hm.Remove) > 0 {
		items = append(items, e.emitAttr("remove", e.emitStringList(hm.Remove, removeListPath), removeListPath))
	}
	e.appendPassthrough(&items, hm.Passthrough, false, "")
	blk := syntax.NewBlock(blockName, nil, items...)
	if addField == blockName {
		e.attachItemComments(blk, addListPath)
	}
	return blk
}

func (e *cstEmitter) emitRetryPolicyBlock(rp *ir.RetryPolicySpec, rpPath string) *syntax.Block {
	var items []syntax.Item
	if rp.UseListForm {
		roPath := childPath(rpPath, "retry_on")
		items = append(items, e.emitAttr("retry_on", e.emitStringList(rp.RetryOnTokens, roPath), roPath))
	} else if rp.RetryOnRaw != "" {
		items = append(items, e.emitAttr("retry_on", e.emitStringExpr(rp.RetryOnRaw), childPath(rpPath, "retry_on")))
	}
	if rp.NumRetries != nil {
		items = append(items, e.emitAttr("num_retries", syntax.NewUint(uint64(*rp.NumRetries)), childPath(rpPath, "num_retries")))
	}
	if rp.PerTryTimeout != nil {
		items = append(items, e.emitAttr("per_try_timeout", syntax.NewDuration(rp.PerTryTimeout.Seconds, rp.PerTryTimeout.Nanos), childPath(rpPath, "per_try_timeout")))
	}
	if len(rp.RetriableStatusCodes) > 0 {
		rscPath := childPath(rpPath, "retriable_status_codes")
		items = append(items, e.emitAttr("retriable_status_codes", e.emitUint32List(rp.RetriableStatusCodes, rscPath), rscPath))
	}
	e.appendPassthrough(&items, rp.Passthrough, false, rpPath)
	blk := syntax.NewBlock("retry_policy", nil, items...)
	e.attachItemComments(blk, rpPath)
	return blk
}

func (e *cstEmitter) emitTypedPerFilterConfigAttr(exts []*ir.NamedExtension, mapPath string) *syntax.Attribute {
	entries := make([]syntax.ObjectEntry, 0, len(exts))
	for _, ext := range exts {
		extPath := childPath(mapPath, ext.Key)
		var expr syntax.Expr
		if ext.Typed != nil {
			expr = e.emitTypedInlineBlock(ext.Typed, extPath)
		} else if ext.Raw != nil {
			expr = e.emitRawExtensionInlineBlock(ext.Raw, extPath)
		}
		ent := syntax.NewObjectEntry(ext.Key, expr)
		if e.comments != nil {
			leading, inline := e.claimAllLeadingAndInline(extPath)
			if len(leading) > 0 {
				syntax.AttachObjectEntryLeadingComments(&ent, leading)
			}
			if inline != "" {
				syntax.AttachObjectEntryInlineComment(&ent, inline)
			}
		}
		entries = append(entries, ent)
	}
	return e.emitAttr("typed_per_filter_config", syntax.NewObject(entries...), mapPath)
}

// --- Top-Level Bootstrap & Resources ---

func (e *cstEmitter) emitBootstrap(bn *ir.BootstrapNode, basePath string) *syntax.Block {
	var items []syntax.Item

	if bn.Node != nil {
		appendSection(&items, e.emitNode(bn.Node, childPath(basePath, "node")))
	}
	if bn.Admin != nil {
		appendSection(&items, e.emitAdmin(bn.Admin, childPath(basePath, "admin")))
	}
	if bn.DynamicResources != nil {
		appendSection(&items, e.emitDynamicResources(bn.DynamicResources, childPath(basePath, "dynamic_resources")))
	}
	if bn.LayeredRuntime != nil {
		lrPath := childPath(basePath, "layered_runtime")
		lrBlk := syntax.NewBlock("layered_runtime", nil, e.emitTypedMessageItems(bn.LayeredRuntime, lrPath)...)
		e.attachItemComments(lrBlk, lrPath)
		appendSection(&items, lrBlk)
	}
	statsSinksPath := childPath(basePath, "stats_sinks")
	for i, sink := range bn.StatsSinks {
		sinkPath := indexPath(statsSinksPath, i)
		tcPath := childPath(sinkPath, "typed_config")
		var claim []string
		if i == 0 {
			claim = append(claim, statsSinksPath)
		}
		claim = append(claim, sinkPath)
		if blk, ok := e.tryEmitFoldedExtension("stats_sink", sink.Name, sink.Typed, sink.Raw, passthroughIsEmpty(sink.Passthrough), tcPath, append(claim, tcPath)...); ok {
			appendSection(&items, blk)
			continue
		}
		var sItems []syntax.Item
		if sink.Typed != nil {
			sItems = append(sItems, e.emitTypedBlock(sink.Typed, tcPath))
		} else if sink.Raw != nil {
			sItems = append(sItems, e.emitRawExtensionBlock(sink.Raw, tcPath))
		}
		e.appendPassthrough(&sItems, sink.Passthrough, false, sinkPath)
		sBlk := syntax.NewBlock("stats_sink", []string{sink.Name}, sItems...)
		e.attachItemComments(sBlk, claim...)
		appendSection(&items, sBlk)
	}
	bootExtsPath := childPath(basePath, "bootstrap_extensions")
	for i, ext := range bn.BootstrapExtensions {
		extPath := indexPath(bootExtsPath, i)
		tcPath := childPath(extPath, "typed_config")
		var claim []string
		if i == 0 {
			claim = append(claim, bootExtsPath)
		}
		claim = append(claim, extPath)
		if blk, ok := e.tryEmitFoldedExtension("bootstrap_extension", ext.Name, ext.Typed, ext.Raw, passthroughIsEmpty(ext.Passthrough), tcPath, append(claim, tcPath)...); ok {
			appendSection(&items, blk)
			continue
		}
		var eItems []syntax.Item
		if ext.Typed != nil {
			eItems = append(eItems, e.emitTypedBlock(ext.Typed, tcPath))
		} else if ext.Raw != nil {
			eItems = append(eItems, e.emitRawExtensionBlock(ext.Raw, tcPath))
		}
		e.appendPassthrough(&eItems, ext.Passthrough, false, extPath)
		eBlk := syntax.NewBlock("bootstrap_extension", []string{ext.Name}, eItems...)
		e.attachItemComments(eBlk, claim...)
		appendSection(&items, eBlk)
	}
	if bn.OverloadManager != nil {
		omPath := childPath(basePath, "overload_manager")
		omBlk := syntax.NewBlock("overload_manager", nil, e.emitTypedMessageItems(bn.OverloadManager, omPath)...)
		e.attachItemComments(omBlk, omPath)
		appendSection(&items, omBlk)
	}
	e.appendPassthrough(&items, bn.Passthrough, true, basePath)

	bsBlk := syntax.NewBlock("bootstrap", nil, items...)
	if basePath != "" {
		e.attachItemComments(bsBlk, basePath)
	}
	return bsBlk
}

func (e *cstEmitter) emitNode(n *ir.NodeSpec, basePath string) *syntax.Block {
	var items []syntax.Item
	if n.ID != "" {
		items = append(items, e.emitAttr("id", syntax.NewString(n.ID), childPath(basePath, "id")))
	}
	if n.Cluster != "" {
		items = append(items, e.emitAttr("cluster", syntax.NewString(n.Cluster), childPath(basePath, "cluster")))
	}
	if n.Locality != nil {
		locPath := childPath(basePath, "locality")
		var lItems []syntax.Item
		if n.Locality.Region != "" {
			lItems = append(lItems, e.emitAttr("region", syntax.NewString(n.Locality.Region), childPath(locPath, "region")))
		}
		if n.Locality.Zone != "" {
			lItems = append(lItems, e.emitAttr("zone", syntax.NewString(n.Locality.Zone), childPath(locPath, "zone")))
		}
		if n.Locality.SubZone != "" {
			lItems = append(lItems, e.emitAttr("sub_zone", syntax.NewString(n.Locality.SubZone), childPath(locPath, "sub_zone")))
		}
		e.appendPassthrough(&lItems, n.Locality.Passthrough, false, locPath)
		locBlk := syntax.NewBlock("locality", nil, lItems...)
		e.attachItemComments(locBlk, locPath)
		items = append(items, locBlk)
	}
	if n.Metadata != nil {
		mdPath := childPath(basePath, "metadata")
		items = append(items, e.emitAttr("metadata", e.emitValueExpr(n.Metadata, mdPath), mdPath))
	}
	e.appendPassthrough(&items, n.Passthrough, false, basePath)
	blk := syntax.NewBlock("node", nil, items...)
	e.attachItemComments(blk, basePath)
	return blk
}

func (e *cstEmitter) emitAdmin(a *ir.AdminSpec, basePath string) *syntax.Block {
	var items []syntax.Item
	if a.Address != nil {
		items = append(items, e.emitAddressItem("address", a.Address, childPath(basePath, "address")))
	}
	if a.AccessLogPath != "" {
		items = append(items, e.emitAttr("access_log_path", syntax.NewString(a.AccessLogPath), childPath(basePath, "access_log_path")))
	}
	if a.ProfilePath != "" {
		items = append(items, e.emitAttr("profile_path", syntax.NewString(a.ProfilePath), childPath(basePath, "profile_path")))
	}
	alListPath := childPath(basePath, "access_log")
	for i, al := range a.AccessLogs {
		var extra []string
		if i == 0 {
			extra = []string{alListPath}
		}
		items = append(items, e.emitAccessLog(al, indexPath(alListPath, i), extra...))
	}
	e.appendPassthrough(&items, a.Passthrough, false, basePath)
	blk := syntax.NewBlock("admin", nil, items...)
	e.attachItemComments(blk, basePath)
	return blk
}

func (e *cstEmitter) emitDynamicResources(dr *ir.DynamicResourcesSpec, basePath string) *syntax.Block {
	var items []syntax.Item
	if dr.LDSConfig != nil {
		p := childPath(basePath, "lds_config")
		blk := syntax.NewBlock("lds_config", nil, e.emitTypedMessageItems(dr.LDSConfig, p)...)
		e.attachItemComments(blk, p)
		items = append(items, blk)
	}
	if dr.CDSConfig != nil {
		p := childPath(basePath, "cds_config")
		blk := syntax.NewBlock("cds_config", nil, e.emitTypedMessageItems(dr.CDSConfig, p)...)
		e.attachItemComments(blk, p)
		items = append(items, blk)
	}
	if dr.ADSConfig != nil {
		p := childPath(basePath, "ads_config")
		blk := syntax.NewBlock("ads_config", nil, e.emitTypedMessageItems(dr.ADSConfig, p)...)
		e.attachItemComments(blk, p)
		items = append(items, blk)
	}
	e.appendPassthrough(&items, dr.Passthrough, false, basePath)
	blk := syntax.NewBlock("dynamic_resources", nil, items...)
	e.attachItemComments(blk, basePath)
	return blk
}

func (e *cstEmitter) emitResource(res *ir.ResourceNode, basePath string, claimPaths ...string) *syntax.Block {
	switch res.Kind {
	case ir.KindListener:
		if spec, ok := res.Spec.(*ir.ListenerSpec); ok {
			return e.emitListener(res.Name, spec, basePath, claimPaths...)
		}
	case ir.KindRouteConfig:
		if spec, ok := res.Spec.(*ir.RouteConfigSpec); ok {
			return e.emitRouteConfig(res.Name, spec, basePath, claimPaths...)
		}
	case ir.KindCluster:
		if spec, ok := res.Spec.(*ir.ClusterSpec); ok {
			return e.emitCluster(res.Name, spec, basePath, claimPaths...)
		}
	case ir.KindEndpoints:
		if spec, ok := res.Spec.(*ir.EndpointsSpec); ok {
			return e.emitEndpoints(res.Name, spec, false, basePath, claimPaths...)
		}
	case ir.KindSecret:
		if spec, ok := res.Spec.(*ir.SecretSpec); ok {
			return e.emitSecret(res.Name, spec, basePath, claimPaths...)
		}
	case ir.KindTypedResource:
		if tm, ok := res.Spec.(*ir.TypedMessage); ok {
			return e.emitTypedBlock(tm, basePath, claimPaths...)
		}
	}
	return nil
}

// --- Listener ---

func (e *cstEmitter) emitListener(name string, l *ir.ListenerSpec, basePath string, claimPaths ...string) *syntax.Block {
	var items []syntax.Item

	if l.StatPrefix != "" {
		items = append(items, e.emitAttr("stat_prefix", syntax.NewString(l.StatPrefix), childPath(basePath, "stat_prefix")))
	}
	if l.Address != nil {
		items = append(items, e.emitAddressItem("address", l.Address, childPath(basePath, "address")))
	}
	aaListPath := childPath(basePath, "additional_addresses")
	for i, aa := range l.AdditionalAddresses {
		aaElemPath := indexPath(aaListPath, i)
		aaAddrPath := childPath(aaElemPath, "address")
		var extra []string
		if i == 0 {
			extra = append(extra, aaListPath)
		}
		extra = append(extra, aaElemPath)
		items = append(items, e.emitAddressItem("additional_address", aa, aaAddrPath, extra...))
	}
	if l.PerConnectionBufferLimit != nil {
		items = append(items, e.emitAttr("per_connection_buffer_limit", e.emitByteSizeOrUint(uint64(*l.PerConnectionBufferLimit)), childPath(basePath, "per_connection_buffer_limit_bytes")))
	}
	if l.EnableReusePort != nil {
		items = append(items, e.emitAttr("enable_reuse_port", syntax.NewBool(*l.EnableReusePort), childPath(basePath, "enable_reuse_port")))
	}
	if l.Transparent != nil {
		items = append(items, e.emitAttr("transparent", syntax.NewBool(*l.Transparent), childPath(basePath, "transparent")))
	}
	if l.Freebind != nil {
		items = append(items, e.emitAttr("freebind", syntax.NewBool(*l.Freebind), childPath(basePath, "freebind")))
	}
	if l.ListenerFiltersTimeout != nil {
		items = append(items, e.emitAttr("listener_filters_timeout", syntax.NewDuration(l.ListenerFiltersTimeout.Seconds, l.ListenerFiltersTimeout.Nanos), childPath(basePath, "listener_filters_timeout")))
	}
	if l.ContinueOnListenerFiltersTimeout {
		items = append(items, e.emitAttr("continue_on_listener_filters_timeout", syntax.NewBool(true), childPath(basePath, "continue_on_listener_filters_timeout")))
	}
	if l.InternalListener != nil {
		ilPath := childPath(basePath, "internal_listener")
		var ilItems []syntax.Item
		e.appendPassthrough(&ilItems, l.InternalListener.Passthrough, false, ilPath)
		ilBlk := syntax.NewBlock("internal_listener", nil, ilItems...)
		e.attachItemComments(ilBlk, ilPath)
		appendSection(&items, ilBlk)
	}
	alListPath := childPath(basePath, "access_log")
	for i, al := range l.AccessLogs {
		var extra []string
		if i == 0 {
			extra = []string{alListPath}
		}
		blk := e.emitAccessLog(al, indexPath(alListPath, i), extra...)
		if i == 0 {
			appendSection(&items, blk)
		} else {
			items = append(items, blk)
		}
	}

	lfListPath := childPath(basePath, "listener_filters")
	for i, lf := range l.ListenerFilters {
		var extra []string
		if i == 0 {
			extra = []string{lfListPath}
		}
		blk := e.emitListenerFilter(lf, indexPath(lfListPath, i), extra...)
		if i == 0 {
			appendSection(&items, blk)
		} else {
			items = append(items, blk)
		}
	}

	fcListPath := childPath(basePath, "filter_chains")
	for i, fc := range l.FilterChains {
		var extra []string
		if i == 0 {
			extra = []string{fcListPath}
		}
		appendSection(&items, e.emitFilterChain("filter_chain", fc, indexPath(fcListPath, i), extra...))
	}

	if l.DefaultFilterChain != nil {
		appendSection(&items, e.emitFilterChain("default_filter_chain", l.DefaultFilterChain, childPath(basePath, "default_filter_chain")))
	}

	e.appendPassthrough(&items, l.Passthrough, true, basePath)
	blk := syntax.NewBlock("listener", []string{name}, items...)
	e.attachItemComments(blk, claimPaths...)
	return blk
}

func (e *cstEmitter) emitListenerFilter(lf *ir.ListenerFilterSpec, lfPath string, extraClaimPaths ...string) *syntax.Block {
	tcPath := childPath(lfPath, "typed_config")
	claim := append(append([]string(nil), extraClaimPaths...), lfPath)
	canFold := lf.ShortName == "" && lf.FilterDisabled == nil && passthroughIsEmpty(lf.Passthrough)
	if blk, ok := e.tryEmitFoldedExtension("listener_filter", lf.FilterName, lf.Typed, lf.Raw, canFold, tcPath, append(claim, tcPath)...); ok {
		return blk
	}
	var items []syntax.Item
	label := lf.ShortName
	if label == "" {
		label = lf.FilterName
	} else if lf.FilterName != "" {
		items = append(items, e.emitAttr("filter_name", syntax.NewString(lf.FilterName), childPath(lfPath, "name")))
	}

	if lf.Typed != nil {
		if lf.ShortName != "" {
			items = append(items, e.emitTypedMessageItems(lf.Typed, tcPath)...)
		} else {
			items = append(items, e.emitTypedBlock(lf.Typed, tcPath))
		}
	} else if lf.Raw != nil {
		items = append(items, e.emitRawExtensionBlock(lf.Raw, tcPath))
	}

	if lf.FilterDisabled != nil {
		fdPath := childPath(lfPath, "filter_disabled")
		fdBlk := syntax.NewBlock("filter_disabled", nil, e.emitTypedMessageItems(lf.FilterDisabled, fdPath)...)
		e.attachItemComments(fdBlk, fdPath)
		items = append(items, fdBlk)
	}
	e.appendPassthrough(&items, lf.Passthrough, false, lfPath)
	blk := syntax.NewBlock("listener_filter", []string{label}, items...)
	if lf.ShortName != "" {
		e.attachItemComments(blk, append(claim, tcPath)...)
	} else {
		e.attachItemComments(blk, claim...)
	}
	return blk
}

func (e *cstEmitter) emitFilterChain(blockName string, fc *ir.FilterChainSpec, fcPath string, extraClaimPaths ...string) *syntax.Block {
	var labels []string
	if fc.Name != "" {
		labels = []string{fc.Name}
	}
	var items []syntax.Item

	if fc.Match != nil {
		appendSection(&items, e.emitFilterChainMatch(fc.Match, childPath(fcPath, "filter_chain_match")))
	}
	if fc.TransportSocket != nil {
		appendSection(&items, e.emitTransportSocket(fc.TransportSocket, childPath(fcPath, "transport_socket")))
	}
	fListPath := childPath(fcPath, "filters")
	for i, nf := range fc.Filters {
		var extra []string
		if i == 0 {
			extra = []string{fListPath}
		}
		appendSection(&items, e.emitNetworkFilter(nf, indexPath(fListPath, i), extra...))
	}
	e.appendPassthrough(&items, fc.Passthrough, true, fcPath)
	blk := syntax.NewBlock(blockName, labels, items...)
	claim := append(append([]string(nil), extraClaimPaths...), fcPath)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitFilterChainMatch(m *ir.FilterChainMatchSpec, basePath string) *syntax.Block {
	var items []syntax.Item
	if m.DestinationPort != nil {
		items = append(items, e.emitAttr("destination_port", syntax.NewUint(uint64(*m.DestinationPort)), childPath(basePath, "destination_port")))
	}
	prList := childPath(basePath, "prefix_ranges")
	for i, cr := range m.PrefixRanges {
		var extra []string
		if i == 0 {
			extra = []string{prList}
		}
		items = append(items, e.emitCidrRangeBlock("prefix_range", cr, indexPath(prList, i), extra...))
	}
	if len(m.ServerNames) > 0 {
		p := childPath(basePath, "server_names")
		items = append(items, e.emitAttr("server_names", e.emitStringList(m.ServerNames, p), p))
	}
	if m.TransportProtocol != "" {
		items = append(items, e.emitAttr("transport_protocol", syntax.NewString(m.TransportProtocol), childPath(basePath, "transport_protocol")))
	}
	if len(m.ApplicationProtocols) > 0 {
		p := childPath(basePath, "application_protocols")
		items = append(items, e.emitAttr("application_protocols", e.emitStringList(m.ApplicationProtocols, p), p))
	}
	sprList := childPath(basePath, "source_prefix_ranges")
	for i, cr := range m.SourcePrefixRanges {
		var extra []string
		if i == 0 {
			extra = []string{sprList}
		}
		items = append(items, e.emitCidrRangeBlock("source_prefix_range", cr, indexPath(sprList, i), extra...))
	}
	if len(m.SourcePorts) > 0 {
		p := childPath(basePath, "source_ports")
		items = append(items, e.emitAttr("source_ports", e.emitUint32List(m.SourcePorts, p), p))
	}
	if m.AddressSuffix != "" {
		items = append(items, e.emitAttr("address_suffix", syntax.NewString(m.AddressSuffix), childPath(basePath, "address_suffix")))
	}
	if m.SuffixLen != nil {
		items = append(items, e.emitAttr("suffix_len", syntax.NewUint(uint64(*m.SuffixLen)), childPath(basePath, "suffix_len")))
	}
	e.appendPassthrough(&items, m.Passthrough, false, basePath)
	blk := syntax.NewBlock("match", nil, items...)
	e.attachItemComments(blk, basePath)
	return blk
}

func (e *cstEmitter) emitTransportSocket(ts *ir.TransportSocketSpec, tsPath string) *syntax.Block {
	if ts.TLS != nil {
		return e.emitTlsContext(ts.SocketName, ts.TLS, tsPath)
	}
	tcPath := childPath(tsPath, "typed_config")
	if blk, ok := e.tryEmitFoldedExtension("transport_socket", ts.SocketName, ts.Typed, ts.Raw, passthroughIsEmpty(ts.Passthrough), tcPath, tsPath, tcPath); ok {
		return blk
	}
	var items []syntax.Item
	if ts.Typed != nil {
		items = append(items, e.emitTypedBlock(ts.Typed, tcPath))
	} else if ts.Raw != nil {
		items = append(items, e.emitRawExtensionBlock(ts.Raw, tcPath))
	}
	e.appendPassthrough(&items, ts.Passthrough, false, tsPath)
	blk := syntax.NewBlock("transport_socket", []string{ts.SocketName}, items...)
	e.attachItemComments(blk, tsPath)
	return blk
}

func (e *cstEmitter) emitTlsContext(socketNameOverride string, tc *ir.TlsContextSpec, tsPath string) *syntax.Block {
	tcPath := childPath(tsPath, "typed_config")
	ctcPath := childPath(tcPath, "common_tls_context")
	tpPath := childPath(ctcPath, "tls_params")
	var items []syntax.Item
	if socketNameOverride != "" {
		items = append(items, e.emitAttr("name", syntax.NewString(socketNameOverride), childPath(tsPath, "name")))
	}
	if tc.SNI != "" {
		items = append(items, e.emitAttr("sni", syntax.NewString(tc.SNI), childPath(tcPath, "sni")))
	}
	certList := childPath(ctcPath, "tls_certificates")
	for i, cert := range tc.Certificates {
		var extra []string
		if i == 0 {
			extra = []string{certList}
		}
		items = append(items, e.emitTlsCertificate("certificate", cert, indexPath(certList, i), extra...))
	}
	sdsList := childPath(ctcPath, "tls_certificate_sds_secret_configs")
	if len(tc.CertificateSDS) == 1 {
		sds0 := indexPath(sdsList, 0)
		expr := e.emitSDSRefExpr(tc.CertificateSDS[0], sds0)
		items = append(items, e.emitAttr("certificate_sds", expr, sdsList, sds0, childPath(sds0, "name"), childPath(sds0, "sds_config")))
	} else if len(tc.CertificateSDS) > 1 {
		elems := make([]syntax.Expr, len(tc.CertificateSDS))
		for i, ref := range tc.CertificateSDS {
			sdsi := indexPath(sdsList, i)
			expr := e.emitSDSRefExpr(ref, sdsi)
			if e.comments != nil {
				leading, inline := e.claimAllLeadingAndInline(sdsi, childPath(sdsi, "name"), childPath(sdsi, "sds_config"))
				if len(leading) > 0 {
					syntax.AttachExprLeadingComments(expr, leading)
				}
				if inline != "" {
					syntax.AttachExprInlineComment(expr, inline)
				}
			}
			elems[i] = expr
		}
		items = append(items, e.emitAttr("certificate_sds", syntax.NewList(elems...), sdsList))
	}
	if tc.Validation != nil {
		items = append(items, e.emitValidationContext("validation", tc.Validation, childPath(ctcPath, "validation_context")))
	}
	if tc.ValidationSDS != nil {
		vsdsPath := childPath(ctcPath, "validation_context_sds_secret_config")
		expr := e.emitSDSRefExpr(tc.ValidationSDS, vsdsPath)
		items = append(items, e.emitAttr("validation_sds", expr, vsdsPath, childPath(vsdsPath, "name"), childPath(vsdsPath, "sds_config")))
	}
	if tc.CombinedValidation != nil {
		items = append(items, e.emitCombinedValidationContext(tc.CombinedValidation, childPath(ctcPath, "combined_validation_context")))
	}
	if len(tc.ALPNProtocols) > 0 {
		p := childPath(ctcPath, "alpn_protocols")
		items = append(items, e.emitAttr("alpn_protocols", e.emitStringList(tc.ALPNProtocols, p), p))
	}
	if tc.MinVersion != "" {
		items = append(items, e.emitAttr("min_version", emitEnumExpr(tc.MinVersion), tpPath, childPath(tpPath, "tls_minimum_protocol_version")))
	}
	if tc.MaxVersion != "" {
		items = append(items, e.emitAttr("max_version", emitEnumExpr(tc.MaxVersion), tpPath, childPath(tpPath, "tls_maximum_protocol_version")))
	}
	if len(tc.CipherSuites) > 0 {
		p := childPath(tpPath, "cipher_suites")
		items = append(items, e.emitAttr("cipher_suites", e.emitStringList(tc.CipherSuites, p), tpPath, p))
	}
	if tc.RequireClientCertificate != nil {
		items = append(items, e.emitAttr("require_client_certificate", syntax.NewBool(*tc.RequireClientCertificate), childPath(tcPath, "require_client_certificate")))
	}
	if tc.AllowRenegotiation {
		items = append(items, e.emitAttr("allow_renegotiation", syntax.NewBool(true), childPath(tcPath, "allow_renegotiation")))
	}
	e.appendPassthrough(&items, tc.Passthrough, false, tcPath)
	blk := syntax.NewBlock("tls", nil, items...)
	e.attachItemComments(blk, tsPath, tcPath, ctcPath)
	return blk
}

func (e *cstEmitter) emitCombinedValidationContext(cvc *ir.CombinedValidationContextSpec, cvcPath string) *syntax.Block {
	var items []syntax.Item
	if cvc.DefaultValidation != nil {
		items = append(items, e.emitValidationContext("default_validation_context", cvc.DefaultValidation, childPath(cvcPath, "default_validation_context")))
	}
	if cvc.ValidationSDS != nil {
		vsdsPath := childPath(cvcPath, "validation_context_sds_secret_config")
		expr := e.emitSDSRefExpr(cvc.ValidationSDS, vsdsPath)
		items = append(items, e.emitAttr("validation_context_sds_secret_config", expr, vsdsPath, childPath(vsdsPath, "name"), childPath(vsdsPath, "sds_config")))
	}
	e.appendPassthrough(&items, cvc.Passthrough, false, cvcPath)
	blk := syntax.NewBlock("combined_validation_context", nil, items...)
	e.attachItemComments(blk, cvcPath)
	return blk
}

func (e *cstEmitter) emitWatchedDirectoryItem(wd *ir.TypedMessage, wdPath string) syntax.Item {
	if len(wd.Fields) == 1 && wd.Fields[0].Name == "path" &&
		len(wd.ExtraFields) == 0 && len(wd.RawFields) == 0 && len(wd.UnknownFields) == 0 {
		if sv, ok := wd.Fields[0].Value.(*ir.StringValue); ok {
			attr := syntax.NewAttribute("watched_directory", syntax.NewString(sv.Val))
			e.attachItemCommentsWithSubtree(attr, wdPath, wdPath)
			return attr
		}
	}
	blk := syntax.NewBlock("watched_directory", nil, e.emitTypedMessageItems(wd, wdPath)...)
	e.attachItemComments(blk, wdPath)
	return blk
}

func (e *cstEmitter) emitTlsCertificate(blockName string, c *ir.TlsCertificateSpec, certPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item
	if c.Chain != nil {
		items = append(items, e.emitDataSourceItem("chain", c.Chain, childPath(certPath, "certificate_chain")))
	}
	if c.PrivateKey != nil {
		items = append(items, e.emitDataSourceItem("private_key", c.PrivateKey, childPath(certPath, "private_key")))
	}
	if c.Password != nil {
		items = append(items, e.emitDataSourceItem("password", c.Password, childPath(certPath, "password")))
	}
	if c.OCSPStaple != nil {
		items = append(items, e.emitDataSourceItem("ocsp_staple", c.OCSPStaple, childPath(certPath, "ocsp_staple")))
	}
	if c.WatchedDirectory != nil {
		items = append(items, e.emitWatchedDirectoryItem(c.WatchedDirectory, childPath(certPath, "watched_directory")))
	}
	e.appendPassthrough(&items, c.Passthrough, false, certPath)
	blk := syntax.NewBlock(blockName, nil, items...)
	claim := append(append([]string(nil), extraClaimPaths...), certPath)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitValidationContext(blockName string, vc *ir.ValidationContextSpec, vcPath string) *syntax.Block {
	var items []syntax.Item
	if vc.TrustedCA != nil {
		items = append(items, e.emitDataSourceItem("trusted_ca", vc.TrustedCA, childPath(vcPath, "trusted_ca")))
	}
	if vc.CRL != nil {
		items = append(items, e.emitDataSourceItem("crl", vc.CRL, childPath(vcPath, "crl")))
	}
	sanList := childPath(vcPath, "match_typed_subject_alt_names")
	for i, san := range vc.MatchTypedSubjectAltNames {
		sanPath := indexPath(sanList, i)
		sanBlk := syntax.NewBlock("match_typed_subject_alt_name", nil, e.emitTypedMessageItems(san, sanPath)...)
		if i == 0 {
			e.attachItemComments(sanBlk, sanList, sanPath)
		} else {
			e.attachItemComments(sanBlk, sanPath)
		}
		items = append(items, sanBlk)
	}
	if vc.OnlyVerifyLeafCertCRL {
		items = append(items, e.emitAttr("only_verify_leaf_cert_crl", syntax.NewBool(true), childPath(vcPath, "only_verify_leaf_cert_crl")))
	}
	if vc.WatchedDirectory != nil {
		items = append(items, e.emitWatchedDirectoryItem(vc.WatchedDirectory, childPath(vcPath, "watched_directory")))
	}
	e.appendPassthrough(&items, vc.Passthrough, false, vcPath)
	blk := syntax.NewBlock(blockName, nil, items...)
	e.attachItemComments(blk, vcPath)
	return blk
}

func (e *cstEmitter) emitNetworkFilter(nf *ir.NetworkFilterSpec, nfPath string, extraClaimPaths ...string) *syntax.Block {
	tcPath := childPath(nfPath, "typed_config")
	claim := append(append([]string(nil), extraClaimPaths...), nfPath)
	switch nf.Kind {
	case ir.NetworkFilterHCM:
		if nf.HCM != nil {
			return e.emitHCM(nf.HCM, nfPath, tcPath, claim...)
		}
	case ir.NetworkFilterTcpProxy:
		if nf.TcpProxy != nil {
			return e.emitTcpProxy(nf.TcpProxy, nfPath, tcPath, claim...)
		}
	}
	if blk, ok := e.tryEmitFoldedExtension("network_filter", nf.FilterName, nf.Typed, nf.Raw, passthroughIsEmpty(nf.Passthrough), tcPath, append(claim, tcPath)...); ok {
		return blk
	}
	var items []syntax.Item
	if nf.Typed != nil {
		items = append(items, e.emitTypedBlock(nf.Typed, tcPath))
	} else if nf.Raw != nil {
		items = append(items, e.emitRawExtensionBlock(nf.Raw, tcPath))
	}
	e.appendPassthrough(&items, nf.Passthrough, false, nfPath)
	blk := syntax.NewBlock("network_filter", []string{nf.FilterName}, items...)
	e.attachItemComments(blk, claim...)
	return blk
}

// --- HCM, AccessLog, HTTP Filters, TcpProxy ---

func (e *cstEmitter) emitHCM(hcm *ir.HttpConnectionManagerSpec, nfPath, tcPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item

	if hcm.FilterName != "" {
		items = append(items, e.emitAttr("filter_name", syntax.NewString(hcm.FilterName), childPath(nfPath, "name")))
	}
	if hcm.StatPrefix != "" {
		items = append(items, e.emitAttr("stat_prefix", syntax.NewString(hcm.StatPrefix), childPath(tcPath, "stat_prefix")))
	}
	if hcm.CodecType != "" {
		items = append(items, e.emitAttr("codec_type", emitEnumExpr(hcm.CodecType), childPath(tcPath, "codec_type")))
	}
	if hcm.UseRemoteAddress != nil {
		items = append(items, e.emitAttr("use_remote_address", syntax.NewBool(*hcm.UseRemoteAddress), childPath(tcPath, "use_remote_address")))
	}
	if hcm.XffNumTrustedHops != 0 {
		items = append(items, e.emitAttr("xff_num_trusted_hops", syntax.NewUint(uint64(hcm.XffNumTrustedHops)), childPath(tcPath, "xff_num_trusted_hops")))
	}
	if hcm.StreamIdleTimeout != nil {
		items = append(items, e.emitAttr("stream_idle_timeout", syntax.NewDuration(hcm.StreamIdleTimeout.Seconds, hcm.StreamIdleTimeout.Nanos), childPath(tcPath, "stream_idle_timeout")))
	}
	if hcm.RequestTimeout != nil {
		items = append(items, e.emitAttr("request_timeout", syntax.NewDuration(hcm.RequestTimeout.Seconds, hcm.RequestTimeout.Nanos), childPath(tcPath, "request_timeout")))
	}
	if hcm.RequestHeadersTimeout != nil {
		items = append(items, e.emitAttr("request_headers_timeout", syntax.NewDuration(hcm.RequestHeadersTimeout.Seconds, hcm.RequestHeadersTimeout.Nanos), childPath(tcPath, "request_headers_timeout")))
	}
	if hcm.DrainTimeout != nil {
		items = append(items, e.emitAttr("drain_timeout", syntax.NewDuration(hcm.DrainTimeout.Seconds, hcm.DrainTimeout.Nanos), childPath(tcPath, "drain_timeout")))
	}
	if hcm.DelayedCloseTimeout != nil {
		items = append(items, e.emitAttr("delayed_close_timeout", syntax.NewDuration(hcm.DelayedCloseTimeout.Seconds, hcm.DelayedCloseTimeout.Nanos), childPath(tcPath, "delayed_close_timeout")))
	}
	if hcm.ServerName != "" {
		items = append(items, e.emitAttr("server_name", syntax.NewString(hcm.ServerName), childPath(tcPath, "server_name")))
	}
	if hcm.GenerateRequestID != nil {
		items = append(items, e.emitAttr("generate_request_id", syntax.NewBool(*hcm.GenerateRequestID), childPath(tcPath, "generate_request_id")))
	}

	alListPath := childPath(tcPath, "access_log")
	for i, al := range hcm.AccessLogs {
		var extra []string
		if i == 0 {
			extra = []string{alListPath}
		}
		blk := e.emitAccessLog(al, indexPath(alListPath, i), extra...)
		if i == 0 {
			appendSection(&items, blk)
		} else {
			items = append(items, blk)
		}
	}

	if hcm.RouteConfig != nil {
		rcPath := childPath(tcPath, "route_config")
		appendSection(&items, e.emitRouteConfig(hcm.RouteConfig.Name, hcm.RouteConfig, rcPath, rcPath))
	}
	if hcm.RDS != nil {
		appendSection(&items, e.emitRds(hcm.RDS, childPath(tcPath, "rds")))
	}

	if len(hcm.HttpFilters) > 0 {
		appendSection(&items, e.emitHttpFiltersBlock("http_filters", hcm.HttpFilters, childPath(tcPath, "http_filters")))
	}

	ucListPath := childPath(tcPath, "upgrade_configs")
	for i, uc := range hcm.UpgradeConfigs {
		var extra []string
		if i == 0 {
			extra = []string{ucListPath}
		}
		appendSection(&items, e.emitUpgradeConfig(uc, indexPath(ucListPath, i), extra...))
	}

	if hcm.CommonHttpProtocolOptions != nil {
		chpoPath := childPath(tcPath, "common_http_protocol_options")
		chpoBlk := syntax.NewBlock("common_http_protocol_options", nil, e.emitTypedMessageItems(hcm.CommonHttpProtocolOptions, chpoPath)...)
		e.attachItemComments(chpoBlk, chpoPath)
		appendSection(&items, chpoBlk)
	}
	if hcm.Http2 != nil {
		appendSection(&items, e.emitHttp2Options("http2_protocol_options", hcm.Http2, childPath(tcPath, "http2_protocol_options")))
	}
	if hcm.Tracing != nil {
		appendSection(&items, e.emitTracing(hcm.Tracing, childPath(tcPath, "tracing")))
	}

	e.appendPassthrough(&items, hcm.Passthrough, true, tcPath)
	blk := syntax.NewBlock("http_connection_manager", nil, items...)
	claim := append(append([]string(nil), extraClaimPaths...), tcPath)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitTracing(tr *ir.TracingSpec, trPath string) *syntax.Block {
	var items []syntax.Item
	if tr.RandomSampling != nil {
		rsPath := childPath(trPath, "random_sampling")
		attr := syntax.NewAttribute("random_sampling", syntax.NewFloat(*tr.RandomSampling))
		e.attachItemCommentsWithSubtree(attr, rsPath, rsPath)
		items = append(items, attr)
	}
	if tr.Provider != nil {
		pPath := childPath(trPath, "provider")
		ptcPath := childPath(pPath, "typed_config")
		if blk, ok := e.tryEmitFoldedExtension("provider", tr.Provider.Name, tr.Provider.Typed, tr.Provider.Raw, passthroughIsEmpty(tr.Provider.Passthrough), ptcPath, pPath, ptcPath); ok {
			items = append(items, blk)
		} else {
			var pItems []syntax.Item
			if tr.Provider.Typed != nil {
				pItems = append(pItems, e.emitTypedBlock(tr.Provider.Typed, ptcPath))
			} else if tr.Provider.Raw != nil {
				pItems = append(pItems, e.emitRawExtensionBlock(tr.Provider.Raw, ptcPath))
			}
			e.appendPassthrough(&pItems, tr.Provider.Passthrough, false, pPath)
			pBlk := syntax.NewBlock("provider", []string{tr.Provider.Name}, pItems...)
			e.attachItemComments(pBlk, pPath)
			items = append(items, pBlk)
		}
	}
	e.appendPassthrough(&items, tr.Passthrough, false, trPath)
	blk := syntax.NewBlock("tracing", nil, items...)
	e.attachItemComments(blk, trPath)
	return blk
}

func (e *cstEmitter) emitRds(rds *ir.RdsSpec, rdsPath string) *syntax.Block {
	var items []syntax.Item
	if rds.RouteConfigName != "" {
		items = append(items, e.emitAttr("route_config_name", syntax.NewString(rds.RouteConfigName), childPath(rdsPath, "route_config_name")))
	}
	if rds.ConfigSource != nil {
		csPath := childPath(rdsPath, "config_source")
		csBlk := syntax.NewBlock("config_source", nil, e.emitTypedMessageItems(rds.ConfigSource, csPath)...)
		e.attachItemComments(csBlk, csPath)
		items = append(items, csBlk)
	}
	e.appendPassthrough(&items, rds.Passthrough, false, rdsPath)
	blk := syntax.NewBlock("rds", nil, items...)
	e.attachItemComments(blk, rdsPath)
	return blk
}

func (e *cstEmitter) emitAccessLog(al *ir.AccessLogSpec, alPath string, extraClaimPaths ...string) *syntax.Block {
	tcPath := childPath(alPath, "typed_config")
	claim := append(append([]string(nil), extraClaimPaths...), alPath)
	canFold := al.ShortName == "" && al.Path == "" && al.LogFormat == nil && al.Filter == nil && passthroughIsEmpty(al.Passthrough)
	if blk, ok := e.tryEmitFoldedExtension("access_log", al.Name, al.Typed, al.Raw, canFold, tcPath, append(claim, tcPath)...); ok {
		return blk
	}
	var items []syntax.Item
	label := al.ShortName
	if label == "" {
		label = al.Name
	} else if al.Name != "" {
		items = append(items, e.emitAttr("filter_name", syntax.NewString(al.Name), childPath(alPath, "name")))
	}
	if al.Path != "" {
		items = append(items, e.emitAttr("path", syntax.NewString(al.Path), childPath(tcPath, "path")))
	}
	if al.LogFormat != nil {
		lfPath := childPath(tcPath, "log_format")
		lfBlk := syntax.NewBlock("log_format", nil, e.emitTypedMessageItems(al.LogFormat, lfPath)...)
		e.attachItemComments(lfBlk, lfPath)
		items = append(items, lfBlk)
	}
	if al.Typed != nil {
		items = append(items, e.emitTypedBlock(al.Typed, tcPath))
	} else if al.Raw != nil {
		items = append(items, e.emitRawExtensionBlock(al.Raw, tcPath))
	}
	if al.Filter != nil {
		fPath := childPath(alPath, "filter")
		fBlk := syntax.NewBlock("filter", nil, e.emitTypedMessageItems(al.Filter, fPath)...)
		e.attachItemComments(fBlk, fPath)
		items = append(items, fBlk)
	}
	e.appendPassthrough(&items, al.Passthrough, false, alPath)
	blk := syntax.NewBlock("access_log", []string{label}, items...)
	if al.ShortName != "" {
		e.attachItemComments(blk, append(claim, tcPath)...)
	} else {
		e.attachItemComments(blk, claim...)
	}
	return blk
}

func (e *cstEmitter) emitHttpFiltersBlock(blockName string, filters []*ir.HttpFilterSpec, listPath string) *syntax.Block {
	var items []syntax.Item
	for i, hf := range filters {
		appendSection(&items, e.emitHttpFilter(hf, indexPath(listPath, i)))
	}
	blk := syntax.NewBlock(blockName, nil, items...)
	e.attachItemComments(blk, listPath)
	return blk
}

func (e *cstEmitter) emitHttpFilter(hf *ir.HttpFilterSpec, hfPath string) *syntax.Block {
	tcPath := childPath(hfPath, "typed_config")
	var items []syntax.Item
	if hf.ShortName != "" {
		if hf.FilterName != "" {
			items = append(items, e.emitAttr("filter_name", syntax.NewString(hf.FilterName), childPath(hfPath, "name")))
		}
		if hf.IsOptional {
			items = append(items, e.emitAttr("is_optional", syntax.NewBool(true), childPath(hfPath, "is_optional")))
		}
		if hf.Disabled {
			items = append(items, e.emitAttr("disabled", syntax.NewBool(true), childPath(hfPath, "disabled")))
		}
		if hf.Typed != nil {
			items = append(items, e.emitTypedMessageItems(hf.Typed, tcPath)...)
		}
		e.appendPassthrough(&items, hf.Passthrough, false, hfPath)
		blk := syntax.NewBlock(hf.ShortName, nil, items...)
		e.attachItemComments(blk, hfPath, tcPath)
		return blk
	}

	canFold := !hf.IsOptional && !hf.Disabled && passthroughIsEmpty(hf.Passthrough)
	if blk, ok := e.tryEmitFoldedExtension("filter", hf.FilterName, hf.Typed, hf.Raw, canFold, tcPath, hfPath, tcPath); ok {
		return blk
	}
	if hf.IsOptional {
		items = append(items, e.emitAttr("is_optional", syntax.NewBool(true), childPath(hfPath, "is_optional")))
	}
	if hf.Disabled {
		items = append(items, e.emitAttr("disabled", syntax.NewBool(true), childPath(hfPath, "disabled")))
	}
	if hf.Typed != nil {
		items = append(items, e.emitTypedBlock(hf.Typed, tcPath))
	} else if hf.Raw != nil {
		items = append(items, e.emitRawExtensionBlock(hf.Raw, tcPath))
	}
	e.appendPassthrough(&items, hf.Passthrough, false, hfPath)
	blk := syntax.NewBlock("filter", []string{hf.FilterName}, items...)
	e.attachItemComments(blk, hfPath)
	return blk
}

func (e *cstEmitter) emitUpgradeConfig(uc *ir.UpgradeConfigSpec, ucPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item
	if uc.UpgradeType != "" {
		items = append(items, e.emitAttr("upgrade_type", syntax.NewString(uc.UpgradeType), childPath(ucPath, "upgrade_type")))
	}
	if uc.Enabled != nil {
		items = append(items, e.emitAttr("enabled", syntax.NewBool(*uc.Enabled), childPath(ucPath, "enabled")))
	}
	if len(uc.Filters) > 0 {
		items = append(items, e.emitHttpFiltersBlock("filters", uc.Filters, childPath(ucPath, "filters")))
	}
	e.appendPassthrough(&items, uc.Passthrough, false, ucPath)
	blk := syntax.NewBlock("upgrade_config", nil, items...)
	claim := append(append([]string(nil), extraClaimPaths...), ucPath)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitTcpProxy(tp *ir.TcpProxySpec, nfPath, tcPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item
	if tp.FilterName != "" {
		items = append(items, e.emitAttr("filter_name", syntax.NewString(tp.FilterName), childPath(nfPath, "name")))
	}
	if tp.StatPrefix != "" {
		items = append(items, e.emitAttr("stat_prefix", syntax.NewString(tp.StatPrefix), childPath(tcPath, "stat_prefix")))
	}
	if tp.Cluster != "" {
		items = append(items, e.emitAttr("cluster", syntax.NewString(tp.Cluster), childPath(tcPath, "cluster")))
	}
	if tp.IdleTimeout != nil {
		items = append(items, e.emitAttr("idle_timeout", syntax.NewDuration(tp.IdleTimeout.Seconds, tp.IdleTimeout.Nanos), childPath(tcPath, "idle_timeout")))
	}
	if tp.MaxConnectAttempts != nil {
		items = append(items, e.emitAttr("max_connect_attempts", syntax.NewUint(uint64(*tp.MaxConnectAttempts)), childPath(tcPath, "max_connect_attempts")))
	}
	if len(tp.WeightedClusters) > 0 {
		wcPath := childPath(tcPath, "weighted_clusters")
		wcList := childPath(wcPath, "clusters")
		var wcItems []syntax.Item
		for i, wc := range tp.WeightedClusters {
			var extra []string
			if i == 0 {
				extra = []string{wcList}
			}
			wcItems = append(wcItems, e.emitWeightedCluster(wc, indexPath(wcList, i), extra...))
		}
		wcBlk := syntax.NewBlock("weighted_clusters", nil, wcItems...)
		e.attachItemComments(wcBlk, wcPath)
		appendSection(&items, wcBlk)
	}
	alListPath := childPath(tcPath, "access_log")
	for i, al := range tp.AccessLogs {
		var extra []string
		if i == 0 {
			extra = []string{alListPath}
		}
		blk := e.emitAccessLog(al, indexPath(alListPath, i), extra...)
		if i == 0 {
			appendSection(&items, blk)
		} else {
			items = append(items, blk)
		}
	}
	if tp.TunnelingConfig != nil {
		appendSection(&items, e.emitTcpTunnelingConfig(tp.TunnelingConfig, childPath(tcPath, "tunneling_config")))
	}
	e.appendPassthrough(&items, tp.Passthrough, true, tcPath)
	blk := syntax.NewBlock("tcp_proxy", nil, items...)
	claim := append(append([]string(nil), extraClaimPaths...), tcPath)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitTcpTunnelingConfig(tc *ir.TcpTunnelingConfigSpec, tcPath string) *syntax.Block {
	var items []syntax.Item
	if tc.Hostname != "" {
		items = append(items, e.emitAttr("hostname", syntax.NewString(tc.Hostname), childPath(tcPath, "hostname")))
	}
	if tc.UsePost {
		items = append(items, e.emitAttr("use_post", syntax.NewBool(true), childPath(tcPath, "use_post")))
	}
	if tc.PostPath != "" {
		items = append(items, e.emitAttr("post_path", syntax.NewString(tc.PostPath), childPath(tcPath, "post_path")))
	}
	if tc.PropagateResponseHeaders {
		items = append(items, e.emitAttr("propagate_response_headers", syntax.NewBool(true), childPath(tcPath, "propagate_response_headers")))
	}
	if tc.HeadersToAdd != nil {
		items = append(items, e.emitHeaderMutationsBlock("headers_to_add", tc.HeadersToAdd, tcPath, "headers_to_add", ""))
	}
	e.appendPassthrough(&items, tc.Passthrough, false, tcPath)
	blk := syntax.NewBlock("tunneling_config", nil, items...)
	e.attachItemComments(blk, tcPath)
	return blk
}

// --- RouteConfiguration, VirtualHost, Route ---

func (e *cstEmitter) emitRouteConfig(name string, rc *ir.RouteConfigSpec, basePath string, claimPaths ...string) *syntax.Block {
	var items []syntax.Item
	if len(rc.InternalOnlyHeaders) > 0 {
		p := childPath(basePath, "internal_only_headers")
		items = append(items, e.emitAttr("internal_only_headers", e.emitStringList(rc.InternalOnlyHeaders, p), p))
	}
	if rc.ValidateClusters != nil {
		items = append(items, e.emitAttr("validate_clusters", syntax.NewBool(*rc.ValidateClusters), childPath(basePath, "validate_clusters")))
	}
	vhList := childPath(basePath, "virtual_hosts")
	for i, vh := range rc.VirtualHosts {
		var extra []string
		if i == 0 {
			extra = []string{vhList}
		}
		appendSection(&items, e.emitVirtualHost(vh, indexPath(vhList, i), extra...))
	}
	if rc.RequestHeaders != nil {
		appendSection(&items, e.emitHeaderMutationsBlock("request_headers", rc.RequestHeaders, basePath, "request_headers_to_add", "request_headers_to_remove"))
	}
	if rc.ResponseHeaders != nil {
		appendSection(&items, e.emitHeaderMutationsBlock("response_headers", rc.ResponseHeaders, basePath, "response_headers_to_add", "response_headers_to_remove"))
	}
	e.appendPassthrough(&items, rc.Passthrough, true, basePath)
	blk := syntax.NewBlock("route_config", []string{name}, items...)
	e.attachItemComments(blk, claimPaths...)
	return blk
}

func (e *cstEmitter) emitVirtualHost(vh *ir.VirtualHostSpec, vhPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item
	if len(vh.Domains) > 0 {
		p := childPath(vhPath, "domains")
		items = append(items, e.emitAttr("domains", e.emitStringList(vh.Domains, p), p))
	}
	rList := childPath(vhPath, "routes")
	for i, r := range vh.Routes {
		var extra []string
		if i == 0 {
			extra = []string{rList}
		}
		appendSection(&items, e.emitRoute(r, indexPath(rList, i), extra...))
	}
	if vh.RequestHeaders != nil {
		appendSection(&items, e.emitHeaderMutationsBlock("request_headers", vh.RequestHeaders, vhPath, "request_headers_to_add", "request_headers_to_remove"))
	}
	if vh.ResponseHeaders != nil {
		appendSection(&items, e.emitHeaderMutationsBlock("response_headers", vh.ResponseHeaders, vhPath, "response_headers_to_add", "response_headers_to_remove"))
	}
	if vh.RetryPolicy != nil {
		appendSection(&items, e.emitRetryPolicyBlock(vh.RetryPolicy, childPath(vhPath, "retry_policy")))
	}
	if len(vh.TypedPerFilterConfig) > 0 {
		appendSection(&items, e.emitTypedPerFilterConfigAttr(vh.TypedPerFilterConfig, childPath(vhPath, "typed_per_filter_config")))
	}
	e.appendPassthrough(&items, vh.Passthrough, true, vhPath)
	blk := syntax.NewBlock("virtual_host", []string{vh.Name}, items...)
	claim := append(append([]string(nil), extraClaimPaths...), vhPath)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitRoute(r *ir.RouteSpec, rPath string, extraClaimPaths ...string) *syntax.Block {
	var labels []string
	if r.Name != "" {
		labels = []string{r.Name}
	}
	var items []syntax.Item
	if r.Match != nil {
		items = append(items, e.emitRouteMatch(r.Match, childPath(rPath, "match")))
	}
	switch r.ActionKind {
	case ir.RouteActionForward:
		if r.Forward != nil {
			items = append(items, e.emitForwardAction(r.Forward, childPath(rPath, "route")))
		}
	case ir.RouteActionRedirect:
		if r.Redirect != nil {
			items = append(items, e.emitRedirectAction(r.Redirect, childPath(rPath, "redirect")))
		}
	case ir.RouteActionDirectResponse:
		if r.DirectResponse != nil {
			items = append(items, e.emitDirectResponseAction(r.DirectResponse, childPath(rPath, "direct_response")))
		}
	}
	if r.RequestHeaders != nil {
		items = append(items, e.emitHeaderMutationsBlock("request_headers", r.RequestHeaders, rPath, "request_headers_to_add", "request_headers_to_remove"))
	}
	if r.ResponseHeaders != nil {
		items = append(items, e.emitHeaderMutationsBlock("response_headers", r.ResponseHeaders, rPath, "response_headers_to_add", "response_headers_to_remove"))
	}
	if len(r.TypedPerFilterConfig) > 0 {
		items = append(items, e.emitTypedPerFilterConfigAttr(r.TypedPerFilterConfig, childPath(rPath, "typed_per_filter_config")))
	}
	if r.Metadata != nil {
		mdPath := childPath(rPath, "metadata")
		fmPath := childPath(mdPath, "filter_metadata")
		items = append(items, e.emitAttr("metadata", e.emitValueExpr(r.Metadata, fmPath), mdPath, fmPath))
	}
	e.appendPassthrough(&items, r.Passthrough, false, rPath)
	blk := syntax.NewBlock("route", labels, items...)
	claim := append(append([]string(nil), extraClaimPaths...), rPath)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitRouteMatch(m *ir.RouteMatchSpec, mPath string) *syntax.Block {
	var items []syntax.Item
	switch m.PathKind {
	case ir.PathMatchPrefix:
		items = append(items, e.emitAttr("prefix", syntax.NewString(m.PathValue), childPath(mPath, "prefix")))
	case ir.PathMatchExact:
		items = append(items, e.emitAttr("exact", syntax.NewString(m.PathValue), childPath(mPath, "path")))
	case ir.PathMatchSafeRegex:
		srPath := childPath(mPath, "safe_regex")
		attr := syntax.NewAttribute("regex", syntax.NewString(m.PathValue))
		e.attachItemCommentsWithSubtree(attr, srPath, srPath)
		items = append(items, attr)
	case ir.PathMatchPathSeparatedPrefix:
		items = append(items, e.emitAttr("path_separated_prefix", syntax.NewString(m.PathValue), childPath(mPath, "path_separated_prefix")))
	case ir.PathMatchConnectMatcher:
		cmPath := childPath(mPath, "connect_matcher")
		var cmItems []syntax.Item
		if m.ConnectMatcher != nil {
			e.appendPassthrough(&cmItems, m.ConnectMatcher.Passthrough, false, cmPath)
		}
		cmBlk := syntax.NewBlock("connect_matcher", nil, cmItems...)
		e.attachItemComments(cmBlk, cmPath)
		items = append(items, cmBlk)
	}
	if m.CaseSensitive != nil {
		items = append(items, e.emitAttr("case_sensitive", syntax.NewBool(*m.CaseSensitive), childPath(mPath, "case_sensitive")))
	}
	hList := childPath(mPath, "headers")
	for i, h := range m.Headers {
		hPath := indexPath(hList, i)
		hBlk := syntax.NewBlock("header", nil, e.emitTypedMessageItems(h, hPath)...)
		if i == 0 {
			e.attachItemComments(hBlk, hList, hPath)
		} else {
			e.attachItemComments(hBlk, hPath)
		}
		items = append(items, hBlk)
	}
	qpList := childPath(mPath, "query_parameters")
	for i, qp := range m.QueryParams {
		qpPath := indexPath(qpList, i)
		qpBlk := syntax.NewBlock("query_parameter", nil, e.emitTypedMessageItems(qp, qpPath)...)
		if i == 0 {
			e.attachItemComments(qpBlk, qpList, qpPath)
		} else {
			e.attachItemComments(qpBlk, qpPath)
		}
		items = append(items, qpBlk)
	}
	if m.Grpc != nil {
		gPath := childPath(mPath, "grpc")
		var gItems []syntax.Item
		e.appendPassthrough(&gItems, m.Grpc.Passthrough, false, gPath)
		gBlk := syntax.NewBlock("grpc", nil, gItems...)
		e.attachItemComments(gBlk, gPath)
		items = append(items, gBlk)
	}
	e.appendPassthrough(&items, m.Passthrough, false, mPath)
	blk := syntax.NewBlock("match", nil, items...)
	e.attachItemComments(blk, mPath)
	return blk
}

func (e *cstEmitter) emitForwardAction(fa *ir.ForwardActionSpec, faPath string) *syntax.Block {
	var items []syntax.Item
	if fa.Cluster != "" {
		items = append(items, e.emitAttr("cluster", syntax.NewString(fa.Cluster), childPath(faPath, "cluster")))
	}
	if fa.ClusterHeader != "" {
		items = append(items, e.emitAttr("cluster_header", syntax.NewString(fa.ClusterHeader), childPath(faPath, "cluster_header")))
	}
	if fa.PrefixRewrite != "" {
		items = append(items, e.emitAttr("prefix_rewrite", syntax.NewString(fa.PrefixRewrite), childPath(faPath, "prefix_rewrite")))
	}
	if fa.HostRewriteLiteral != "" {
		items = append(items, e.emitAttr("host_rewrite_literal", syntax.NewString(fa.HostRewriteLiteral), childPath(faPath, "host_rewrite_literal")))
	}
	if fa.Timeout != nil {
		items = append(items, e.emitAttr("timeout", syntax.NewDuration(fa.Timeout.Seconds, fa.Timeout.Nanos), childPath(faPath, "timeout")))
	}
	if fa.IdleTimeout != nil {
		items = append(items, e.emitAttr("idle_timeout", syntax.NewDuration(fa.IdleTimeout.Seconds, fa.IdleTimeout.Nanos), childPath(faPath, "idle_timeout")))
	}
	if fa.Priority != "" {
		items = append(items, e.emitAttr("priority", emitEnumExpr(fa.Priority), childPath(faPath, "priority")))
	}
	if len(fa.WeightedClusters) > 0 {
		wcPath := childPath(faPath, "weighted_clusters")
		wcList := childPath(wcPath, "clusters")
		var wcItems []syntax.Item
		for i, wc := range fa.WeightedClusters {
			var extra []string
			if i == 0 {
				extra = []string{wcList}
			}
			wcItems = append(wcItems, e.emitWeightedCluster(wc, indexPath(wcList, i), extra...))
		}
		wcBlk := syntax.NewBlock("weighted_clusters", nil, wcItems...)
		e.attachItemComments(wcBlk, wcPath)
		items = append(items, wcBlk)
	}
	if fa.RetryPolicy != nil {
		items = append(items, e.emitRetryPolicyBlock(fa.RetryPolicy, childPath(faPath, "retry_policy")))
	}
	ucList := childPath(faPath, "upgrade_configs")
	for i, uc := range fa.UpgradeConfigs {
		var extra []string
		if i == 0 {
			extra = []string{ucList}
		}
		items = append(items, e.emitRouteUpgradeConfig(uc, indexPath(ucList, i), extra...))
	}
	e.appendPassthrough(&items, fa.Passthrough, false, faPath)
	blk := syntax.NewBlock("forward", nil, items...)
	e.attachItemComments(blk, faPath)
	return blk
}

func (e *cstEmitter) emitRouteUpgradeConfig(uc *ir.RouteUpgradeConfigSpec, ucPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item
	if uc.Enabled != nil {
		items = append(items, e.emitAttr("enabled", syntax.NewBool(*uc.Enabled), childPath(ucPath, "enabled")))
	}
	if uc.ConnectConfig != nil {
		ccPath := childPath(ucPath, "connect_config")
		var ccItems []syntax.Item
		e.appendPassthrough(&ccItems, uc.ConnectConfig.Passthrough, false, ccPath)
		ccBlk := syntax.NewBlock("connect_config", nil, ccItems...)
		e.attachItemComments(ccBlk, ccPath)
		items = append(items, ccBlk)
	}
	e.appendPassthrough(&items, uc.Passthrough, false, ucPath)
	blk := syntax.NewBlock("upgrade_config", []string{uc.UpgradeType}, items...)
	claim := append(append([]string(nil), extraClaimPaths...), ucPath, childPath(ucPath, "upgrade_type"))
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitWeightedCluster(wc *ir.WeightedClusterSpec, wcPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item
	if wc.Weight != nil {
		items = append(items, e.emitAttr("weight", syntax.NewUint(uint64(*wc.Weight)), childPath(wcPath, "weight")))
	}
	if wc.RequestHeaders != nil {
		items = append(items, e.emitHeaderMutationsBlock("request_headers", wc.RequestHeaders, wcPath, "request_headers_to_add", "request_headers_to_remove"))
	}
	if wc.ResponseHeaders != nil {
		items = append(items, e.emitHeaderMutationsBlock("response_headers", wc.ResponseHeaders, wcPath, "response_headers_to_add", "response_headers_to_remove"))
	}
	if len(wc.TypedPerFilterConfig) > 0 {
		items = append(items, e.emitTypedPerFilterConfigAttr(wc.TypedPerFilterConfig, childPath(wcPath, "typed_per_filter_config")))
	}
	e.appendPassthrough(&items, wc.Passthrough, false, wcPath)
	blk := syntax.NewBlock("cluster", []string{wc.Name}, items...)
	claim := append(append([]string(nil), extraClaimPaths...), wcPath, childPath(wcPath, "name"))
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitRedirectAction(ra *ir.RedirectActionSpec, raPath string) *syntax.Block {
	var items []syntax.Item
	if ra.HostRedirect != "" {
		items = append(items, e.emitAttr("host_redirect", syntax.NewString(ra.HostRedirect), childPath(raPath, "host_redirect")))
	}
	if ra.PathRedirect != "" {
		items = append(items, e.emitAttr("path_redirect", syntax.NewString(ra.PathRedirect), childPath(raPath, "path_redirect")))
	}
	if ra.PrefixRewrite != "" {
		items = append(items, e.emitAttr("prefix_rewrite", syntax.NewString(ra.PrefixRewrite), childPath(raPath, "prefix_rewrite")))
	}
	if ra.HttpsRedirect != nil {
		items = append(items, e.emitAttr("https_redirect", syntax.NewBool(*ra.HttpsRedirect), childPath(raPath, "https_redirect")))
	}
	if ra.SchemeRedirect != "" {
		items = append(items, e.emitAttr("scheme_redirect", syntax.NewString(ra.SchemeRedirect), childPath(raPath, "scheme_redirect")))
	}
	if ra.PortRedirect != 0 {
		items = append(items, e.emitAttr("port_redirect", syntax.NewUint(uint64(ra.PortRedirect)), childPath(raPath, "port_redirect")))
	}
	if ra.ResponseCode != "" {
		items = append(items, e.emitAttr("response_code", emitEnumExpr(ra.ResponseCode), childPath(raPath, "response_code")))
	}
	if ra.StripQuery {
		items = append(items, e.emitAttr("strip_query", syntax.NewBool(true), childPath(raPath, "strip_query")))
	}
	e.appendPassthrough(&items, ra.Passthrough, false, raPath)
	blk := syntax.NewBlock("redirect", nil, items...)
	e.attachItemComments(blk, raPath)
	return blk
}

func (e *cstEmitter) emitDirectResponseAction(dr *ir.DirectResponseSpec, drPath string) *syntax.Block {
	var items []syntax.Item
	if dr.Status != 0 {
		items = append(items, e.emitAttr("status", syntax.NewUint(uint64(dr.Status)), childPath(drPath, "status")))
	}
	if dr.Body != nil {
		items = append(items, e.emitDataSourceItem("body", dr.Body, childPath(drPath, "body")))
	}
	e.appendPassthrough(&items, dr.Passthrough, false, drPath)
	blk := syntax.NewBlock("direct_response", nil, items...)
	e.attachItemComments(blk, drPath)
	return blk
}

// --- Cluster ---

func (e *cstEmitter) emitCluster(name string, c *ir.ClusterSpec, cPath string, claimPaths ...string) *syntax.Block {
	var items []syntax.Item

	if c.DiscoveryType != "" {
		items = append(items, e.emitAttr("type", emitEnumExpr(c.DiscoveryType), childPath(cPath, "type")))
	}
	if c.ConnectTimeout != nil {
		items = append(items, e.emitAttr("connect_timeout", syntax.NewDuration(c.ConnectTimeout.Seconds, c.ConnectTimeout.Nanos), childPath(cPath, "connect_timeout")))
	}
	if c.LbPolicy != "" {
		items = append(items, e.emitAttr("lb_policy", emitEnumExpr(c.LbPolicy), childPath(cPath, "lb_policy")))
	}
	if c.PerConnectionBufferLimit != nil {
		items = append(items, e.emitAttr("per_connection_buffer_limit", e.emitByteSizeOrUint(uint64(*c.PerConnectionBufferLimit)), childPath(cPath, "per_connection_buffer_limit_bytes")))
	}
	if c.DnsRefreshRate != nil {
		items = append(items, e.emitAttr("dns_refresh_rate", syntax.NewDuration(c.DnsRefreshRate.Seconds, c.DnsRefreshRate.Nanos), childPath(cPath, "dns_refresh_rate")))
	}
	if c.RespectDnsTTL {
		items = append(items, e.emitAttr("respect_dns_ttl", syntax.NewBool(true), childPath(cPath, "respect_dns_ttl")))
	}
	if c.CustomClusterType != nil {
		ctPath := childPath(cPath, "cluster_type")
		ctBlk := syntax.NewBlock("cluster_type", nil, e.emitTypedMessageItems(c.CustomClusterType, ctPath)...)
		e.attachItemComments(ctBlk, ctPath)
		appendSection(&items, ctBlk)
	}
	if c.CircuitBreakers != nil {
		appendSection(&items, e.emitCircuitBreakers(c.CircuitBreakers, childPath(cPath, "circuit_breakers")))
	}
	if c.OutlierDetection != nil {
		appendSection(&items, e.emitOutlierDetection(c.OutlierDetection, childPath(cPath, "outlier_detection")))
	}
	hcList := childPath(cPath, "health_checks")
	for i, hc := range c.HealthChecks {
		var extra []string
		if i == 0 {
			extra = []string{hcList}
		}
		appendSection(&items, e.emitHealthCheck(hc, indexPath(hcList, i), extra...))
	}
	if c.TransportSocket != nil {
		appendSection(&items, e.emitTransportSocket(c.TransportSocket, childPath(cPath, "transport_socket")))
	}
	if c.Endpoints != nil {
		laPath := childPath(cPath, "load_assignment")
		appendSection(&items, e.emitEndpoints(name, c.Endpoints, true, laPath, laPath))
	}
	if c.EDS != nil {
		appendSection(&items, e.emitEds(c.EDS, childPath(cPath, "eds_cluster_config")))
	}
	if c.Http2 != nil {
		appendSection(&items, e.emitHttp2Options("http2", c.Http2, childPath(cPath, "http2_protocol_options")))
	}
	if c.UpstreamProtocolOptions != nil {
		const httpProtoKey = "envoy.extensions.upstreams.http.v3.HttpProtocolOptions"
		tepoMap := childPath(cPath, "typed_extension_protocol_options")
		upoPath := childPath(tepoMap, httpProtoKey)
		upoBlk := syntax.NewBlock("upstream_protocol_options", nil, e.emitTypedMessageItems(c.UpstreamProtocolOptions, upoPath)...)
		e.attachItemComments(upoBlk, tepoMap, upoPath)
		appendSection(&items, upoBlk)
	}
	tepoMap := childPath(cPath, "typed_extension_protocol_options")
	for i, po := range c.ProtocolOptions {
		poPath := childPath(tepoMap, po.Key)
		var claim []string
		if i == 0 {
			claim = append(claim, tepoMap)
		}
		claim = append(claim, poPath)
		keyTok := e.typeLabelToken(po.Key, false)
		if blk, ok := e.tryEmitFoldedExtensionWithLabel("protocol_option", keyTok, po.Typed, po.Raw, true, poPath, claim...); ok {
			appendSection(&items, blk)
			continue
		}
		var pItems []syntax.Item
		if po.Typed != nil {
			pItems = append(pItems, e.emitTypedBlock(po.Typed, poPath))
		} else if po.Raw != nil {
			pItems = append(pItems, e.emitRawExtensionBlock(po.Raw, poPath))
		}
		pBlk := syntax.NewBlockWithLabels("protocol_option", []syntax.Token{keyTok}, pItems...)
		e.attachItemComments(pBlk, claim...)
		appendSection(&items, pBlk)
	}

	e.appendPassthrough(&items, c.Passthrough, true, cPath)
	blk := syntax.NewBlock("cluster", []string{name}, items...)
	e.attachItemComments(blk, claimPaths...)
	return blk
}

func (e *cstEmitter) emitCircuitBreakers(cb *ir.CircuitBreakersSpec, cbPath string) *syntax.Block {
	var items []syntax.Item
	thList := childPath(cbPath, "thresholds")
	for i, th := range cb.Thresholds {
		thPath := indexPath(thList, i)
		var thItems []syntax.Item
		blockType := "default"
		switch th.Priority {
		case "", "DEFAULT":
			blockType = "default"
		case "HIGH":
			blockType = "high"
		default:
			blockType = "threshold"
			thItems = append(thItems, e.emitAttr("priority", emitEnumExpr(th.Priority), childPath(thPath, "priority")))
		}
		if th.MaxConnections != nil {
			thItems = append(thItems, e.emitAttr("max_connections", syntax.NewUint(uint64(*th.MaxConnections)), childPath(thPath, "max_connections")))
		}
		if th.MaxPendingRequests != nil {
			thItems = append(thItems, e.emitAttr("max_pending_requests", syntax.NewUint(uint64(*th.MaxPendingRequests)), childPath(thPath, "max_pending_requests")))
		}
		if th.MaxRequests != nil {
			thItems = append(thItems, e.emitAttr("max_requests", syntax.NewUint(uint64(*th.MaxRequests)), childPath(thPath, "max_requests")))
		}
		if th.MaxRetries != nil {
			thItems = append(thItems, e.emitAttr("max_retries", syntax.NewUint(uint64(*th.MaxRetries)), childPath(thPath, "max_retries")))
		}
		if th.TrackRemaining {
			thItems = append(thItems, e.emitAttr("track_remaining", syntax.NewBool(true), childPath(thPath, "track_remaining")))
		}
		e.appendPassthrough(&thItems, th.Passthrough, false, thPath)
		thBlk := syntax.NewBlock(blockType, nil, thItems...)
		var claim []string
		if i == 0 {
			claim = append(claim, thList)
		}
		claim = append(claim, thPath)
		if blockType != "threshold" {
			claim = append(claim, childPath(thPath, "priority"))
		}
		e.attachItemComments(thBlk, claim...)
		items = append(items, thBlk)
	}
	e.appendPassthrough(&items, cb.Passthrough, false, cbPath)
	blk := syntax.NewBlock("circuit_breakers", nil, items...)
	e.attachItemComments(blk, cbPath)
	return blk
}

func (e *cstEmitter) emitOutlierDetection(od *ir.OutlierDetectionSpec, odPath string) *syntax.Block {
	var items []syntax.Item
	if od.Consecutive5xx != nil {
		items = append(items, e.emitAttr("consecutive_5xx", syntax.NewUint(uint64(*od.Consecutive5xx)), childPath(odPath, "consecutive_5xx")))
	}
	if od.Interval != nil {
		items = append(items, e.emitAttr("interval", syntax.NewDuration(od.Interval.Seconds, od.Interval.Nanos), childPath(odPath, "interval")))
	}
	if od.BaseEjectionTime != nil {
		items = append(items, e.emitAttr("base_ejection_time", syntax.NewDuration(od.BaseEjectionTime.Seconds, od.BaseEjectionTime.Nanos), childPath(odPath, "base_ejection_time")))
	}
	if od.MaxEjectionPercent != nil {
		items = append(items, e.emitAttr("max_ejection_percent", syntax.NewUint(uint64(*od.MaxEjectionPercent)), childPath(odPath, "max_ejection_percent")))
	}
	if od.EnforcingConsecutive5xx != nil {
		items = append(items, e.emitAttr("enforcing_consecutive_5xx", syntax.NewUint(uint64(*od.EnforcingConsecutive5xx)), childPath(odPath, "enforcing_consecutive_5xx")))
	}
	if od.SuccessRateMinimumHosts != nil {
		items = append(items, e.emitAttr("success_rate_minimum_hosts", syntax.NewUint(uint64(*od.SuccessRateMinimumHosts)), childPath(odPath, "success_rate_minimum_hosts")))
	}
	if od.SuccessRateRequestVolume != nil {
		items = append(items, e.emitAttr("success_rate_request_volume", syntax.NewUint(uint64(*od.SuccessRateRequestVolume)), childPath(odPath, "success_rate_request_volume")))
	}
	e.appendPassthrough(&items, od.Passthrough, false, odPath)
	blk := syntax.NewBlock("outlier_detection", nil, items...)
	e.attachItemComments(blk, odPath)
	return blk
}

func (e *cstEmitter) emitHealthCheck(hc *ir.HealthCheckSpec, hcPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item
	// Canonical order matching gateway.ell: interval, timeout, unhealthy_threshold, healthy_threshold, ...
	if hc.Interval != nil {
		items = append(items, e.emitAttr("interval", syntax.NewDuration(hc.Interval.Seconds, hc.Interval.Nanos), childPath(hcPath, "interval")))
	}
	if hc.Timeout != nil {
		items = append(items, e.emitAttr("timeout", syntax.NewDuration(hc.Timeout.Seconds, hc.Timeout.Nanos), childPath(hcPath, "timeout")))
	}
	if hc.UnhealthyThreshold != nil {
		items = append(items, e.emitAttr("unhealthy_threshold", syntax.NewUint(uint64(*hc.UnhealthyThreshold)), childPath(hcPath, "unhealthy_threshold")))
	}
	if hc.HealthyThreshold != nil {
		items = append(items, e.emitAttr("healthy_threshold", syntax.NewUint(uint64(*hc.HealthyThreshold)), childPath(hcPath, "healthy_threshold")))
	}
	if hc.InitialJitter != nil {
		items = append(items, e.emitAttr("initial_jitter", syntax.NewDuration(hc.InitialJitter.Seconds, hc.InitialJitter.Nanos), childPath(hcPath, "initial_jitter")))
	}
	if hc.IntervalJitter != nil {
		items = append(items, e.emitAttr("interval_jitter", syntax.NewDuration(hc.IntervalJitter.Seconds, hc.IntervalJitter.Nanos), childPath(hcPath, "interval_jitter")))
	}
	if hc.NoTrafficInterval != nil {
		items = append(items, e.emitAttr("no_traffic_interval", syntax.NewDuration(hc.NoTrafficInterval.Seconds, hc.NoTrafficInterval.Nanos), childPath(hcPath, "no_traffic_interval")))
	}
	if hc.ReuseConnection != nil {
		items = append(items, e.emitAttr("reuse_connection", syntax.NewBool(*hc.ReuseConnection), childPath(hcPath, "reuse_connection")))
	}

	switch hc.Kind {
	case ir.HealthCheckHTTP:
		if hc.HTTP != nil {
			items = append(items, e.emitHttpHealthCheck(hc.HTTP, childPath(hcPath, "http_health_check")))
		}
	case ir.HealthCheckTCP:
		if hc.TCP != nil {
			items = append(items, e.emitTcpHealthCheck(hc.TCP, childPath(hcPath, "tcp_health_check")))
		}
	case ir.HealthCheckGRPC:
		if hc.GRPC != nil {
			items = append(items, e.emitGrpcHealthCheck(hc.GRPC, childPath(hcPath, "grpc_health_check")))
		}
	case ir.HealthCheckCustom:
		if hc.Custom != nil {
			cPath := childPath(hcPath, "custom_health_check")
			cBlk := syntax.NewBlock("custom", nil, e.emitTypedMessageItems(hc.Custom, cPath)...)
			e.attachItemComments(cBlk, cPath)
			items = append(items, cBlk)
		}
	}

	e.appendPassthrough(&items, hc.Passthrough, false, hcPath)
	blk := syntax.NewBlock("health_check", nil, items...)
	claim := append(append([]string(nil), extraClaimPaths...), hcPath)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitHttpHealthCheck(h *ir.HttpHealthCheckSpec, hPath string) *syntax.Block {
	var items []syntax.Item
	if h.Host != "" {
		items = append(items, e.emitAttr("host", syntax.NewString(h.Host), childPath(hPath, "host")))
	}
	if h.Path != "" {
		items = append(items, e.emitAttr("path", syntax.NewString(h.Path), childPath(hPath, "path")))
	}
	if h.ServiceName != "" {
		items = append(items, e.emitAttr("service_name", syntax.NewString(h.ServiceName), childPath(hPath, "service_name")))
	}
	if h.CodecClientType != "" {
		items = append(items, e.emitAttr("codec_client_type", emitEnumExpr(h.CodecClientType), childPath(hPath, "codec_client_type")))
	}
	esList := childPath(hPath, "expected_statuses")
	for i, r := range h.ExpectedStatuses {
		rPath := indexPath(esList, i)
		var rItems []syntax.Item
		rItems = append(rItems, e.emitAttr("start", syntax.NewInt(r.Start), childPath(rPath, "start")))
		rItems = append(rItems, e.emitAttr("end", syntax.NewInt(r.End), childPath(rPath, "end")))
		e.appendPassthrough(&rItems, r.Passthrough, false, rPath)
		rBlk := syntax.NewBlock("expected_status", nil, rItems...)
		if i == 0 {
			e.attachItemComments(rBlk, esList, rPath)
		} else {
			e.attachItemComments(rBlk, rPath)
		}
		items = append(items, rBlk)
	}
	e.appendPassthrough(&items, h.Passthrough, false, hPath)
	blk := syntax.NewBlock("http", nil, items...)
	e.attachItemComments(blk, hPath)
	return blk
}

func (e *cstEmitter) emitTcpHealthCheck(t *ir.TcpHealthCheckSpec, tPath string) *syntax.Block {
	var items []syntax.Item
	if t.Send != nil {
		items = append(items, e.emitHealthCheckPayload("send", t.Send, childPath(tPath, "send")))
	}
	recList := childPath(tPath, "receive")
	for i, r := range t.Receive {
		var extra []string
		if i == 0 {
			extra = []string{recList}
		}
		items = append(items, e.emitHealthCheckPayload("receive", r, indexPath(recList, i), extra...))
	}
	e.appendPassthrough(&items, t.Passthrough, false, tPath)
	blk := syntax.NewBlock("tcp", nil, items...)
	e.attachItemComments(blk, tPath)
	return blk
}

func (e *cstEmitter) emitHealthCheckPayload(blockName string, p *ir.HealthCheckPayloadSpec, pPath string, extraClaimPaths ...string) *syntax.Block {
	var items []syntax.Item
	if p.Text != "" {
		items = append(items, e.emitAttr("text", e.emitStringExpr(p.Text), childPath(pPath, "text")))
	}
	if len(p.Binary) > 0 {
		items = append(items, e.emitAttr("binary", syntax.NewString(base64.StdEncoding.EncodeToString(p.Binary)), childPath(pPath, "binary")))
	}
	e.appendPassthrough(&items, p.Passthrough, false, pPath)
	blk := syntax.NewBlock(blockName, nil, items...)
	claim := append(append([]string(nil), extraClaimPaths...), pPath)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitGrpcHealthCheck(g *ir.GrpcHealthCheckSpec, gPath string) *syntax.Block {
	var items []syntax.Item
	if g.ServiceName != "" {
		items = append(items, e.emitAttr("service_name", syntax.NewString(g.ServiceName), childPath(gPath, "service_name")))
	}
	if g.Authority != "" {
		items = append(items, e.emitAttr("authority", syntax.NewString(g.Authority), childPath(gPath, "authority")))
	}
	e.appendPassthrough(&items, g.Passthrough, false, gPath)
	blk := syntax.NewBlock("grpc", nil, items...)
	e.attachItemComments(blk, gPath)
	return blk
}

func (e *cstEmitter) emitEds(eds *ir.EdsSpec, edsPath string) *syntax.Block {
	var items []syntax.Item
	if eds.ServiceName != "" {
		items = append(items, e.emitAttr("service_name", syntax.NewString(eds.ServiceName), childPath(edsPath, "service_name")))
	}
	if eds.EDSConfig != nil {
		cfgPath := childPath(edsPath, "eds_config")
		cfgBlk := syntax.NewBlock("eds_config", nil, e.emitTypedMessageItems(eds.EDSConfig, cfgPath)...)
		e.attachItemComments(cfgBlk, cfgPath)
		items = append(items, cfgBlk)
	}
	e.appendPassthrough(&items, eds.Passthrough, false, edsPath)
	blk := syntax.NewBlock("eds", nil, items...)
	e.attachItemComments(blk, edsPath)
	return blk
}

func (e *cstEmitter) emitHttp2Options(blockName string, h2 *ir.Http2OptionsSpec, h2Path string) *syntax.Block {
	var items []syntax.Item
	if h2.MaxConcurrentStreams != nil {
		items = append(items, e.emitAttr("max_concurrent_streams", syntax.NewUint(uint64(*h2.MaxConcurrentStreams)), childPath(h2Path, "max_concurrent_streams")))
	}
	if h2.InitialStreamWindowSize != nil {
		items = append(items, e.emitAttr("initial_stream_window_size", e.emitByteSizeOrUint(uint64(*h2.InitialStreamWindowSize)), childPath(h2Path, "initial_stream_window_size")))
	}
	if h2.InitialConnectionWindowSize != nil {
		items = append(items, e.emitAttr("initial_connection_window_size", e.emitByteSizeOrUint(uint64(*h2.InitialConnectionWindowSize)), childPath(h2Path, "initial_connection_window_size")))
	}
	if h2.AllowConnect {
		items = append(items, e.emitAttr("allow_connect", syntax.NewBool(true), childPath(h2Path, "allow_connect")))
	}
	e.appendPassthrough(&items, h2.Passthrough, false, h2Path)
	blk := syntax.NewBlock(blockName, nil, items...)
	e.attachItemComments(blk, h2Path)
	return blk
}

// --- Endpoints (EDS) ---

func (e *cstEmitter) emitEndpoints(parentName string, ep *ir.EndpointsSpec, inline bool, basePath string, claimPaths ...string) *syntax.Block {
	var labels []string
	var items []syntax.Item

	if !inline {
		labels = []string{parentName}
	} else if ep.ClusterName != "" && ep.ClusterName != parentName {
		items = append(items, e.emitAttr("cluster_name", syntax.NewString(ep.ClusterName), childPath(basePath, "cluster_name")))
	}

	locList := childPath(basePath, "endpoints")
	for i, loc := range ep.Localities {
		var extra []string
		if i == 0 {
			extra = []string{locList}
		}
		blk := e.emitLocalityEndpoints(loc, indexPath(locList, i), extra...)
		if i > 0 || len(items) > 0 {
			appendSection(&items, blk)
		} else {
			items = append(items, blk)
		}
	}

	if ep.Policy != nil {
		pPath := childPath(basePath, "policy")
		pBlk := syntax.NewBlock("policy", nil, e.emitTypedMessageItems(ep.Policy, pPath)...)
		e.attachItemComments(pBlk, pPath)
		appendSection(&items, pBlk)
	}

	e.appendPassthrough(&items, ep.Passthrough, true, basePath)
	blk := syntax.NewBlock("endpoints", labels, items...)
	claim := append(append([]string(nil), claimPaths...), childPath(basePath, "cluster_name"))
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitLocalityEndpoints(loc *ir.LocalityEndpointsSpec, locPath string, extraClaimPaths ...string) *syntax.Block {
	lclSub := childPath(locPath, "locality")
	var items []syntax.Item
	if loc.Region != "" {
		items = append(items, e.emitAttr("region", syntax.NewString(loc.Region), childPath(lclSub, "region")))
	}
	if loc.Zone != "" {
		items = append(items, e.emitAttr("zone", syntax.NewString(loc.Zone), childPath(lclSub, "zone")))
	}
	if loc.SubZone != "" {
		items = append(items, e.emitAttr("sub_zone", syntax.NewString(loc.SubZone), childPath(lclSub, "sub_zone")))
	}
	if loc.Priority != 0 {
		items = append(items, e.emitAttr("priority", syntax.NewUint(uint64(loc.Priority)), childPath(locPath, "priority")))
	}
	if loc.LoadBalancingWeight != nil {
		items = append(items, e.emitAttr("load_balancing_weight", syntax.NewUint(uint64(*loc.LoadBalancingWeight)), childPath(locPath, "load_balancing_weight")))
	}

	epList := childPath(locPath, "lb_endpoints")
	for i, ep := range loc.Endpoints {
		var extra []string
		if i == 0 {
			extra = []string{epList}
		}
		blk := e.emitEndpoint(ep, indexPath(epList, i), extra...)
		if i == 0 && len(items) > 0 {
			appendSection(&items, blk)
		} else {
			items = append(items, blk)
		}
	}

	e.appendPassthrough(&items, loc.Passthrough, len(items) > 0, locPath)
	blk := syntax.NewBlock("locality", nil, items...)
	claim := append(append([]string(nil), extraClaimPaths...), locPath, lclSub)
	e.attachItemComments(blk, claim...)
	return blk
}

func (e *cstEmitter) emitEndpoint(ep *ir.EndpointSpec, lbPath string, extraClaimPaths ...string) *syntax.Block {
	epSub := childPath(lbPath, "endpoint")
	addrPath := childPath(epSub, "address")
	var labels []string
	var items []syntax.Item
	addressShorthand := false

	if ep.Address != nil {
		if shorthand, ok := formatAddressShorthand(ep.Address); ok {
			labels = []string{shorthand}
			addressShorthand = true
		} else {
			items = append(items, e.emitAddressBlock("address", ep.Address, addrPath))
		}
	}
	if ep.Hostname != "" {
		items = append(items, e.emitAttr("hostname", syntax.NewString(ep.Hostname), childPath(epSub, "hostname")))
	}
	if ep.Weight != nil {
		items = append(items, e.emitAttr("weight", syntax.NewUint(uint64(*ep.Weight)), childPath(lbPath, "load_balancing_weight")))
	}
	if ep.HealthStatus != "" {
		items = append(items, e.emitAttr("health_status", emitEnumExpr(ep.HealthStatus), childPath(lbPath, "health_status")))
	}
	if ep.Metadata != nil {
		mdPath := childPath(lbPath, "metadata")
		fmPath := childPath(mdPath, "filter_metadata")
		items = append(items, e.emitAttr("metadata", e.emitValueExpr(ep.Metadata, fmPath), mdPath, fmPath))
	}
	e.appendPassthrough(&items, ep.Passthrough, false, lbPath)
	blk := syntax.NewBlock("endpoint", labels, items...)
	claim := append(append([]string(nil), extraClaimPaths...), lbPath, epSub)
	if addressShorthand {
		claim = append(claim, addrPath, childPath(addrPath, "socket_address"), childPath(addrPath, "pipe"))
		e.attachItemCommentsWithSubtree(blk, addrPath, claim...)
	} else {
		e.attachItemComments(blk, claim...)
	}
	return blk
}

// --- Secret (SDS) ---

func (e *cstEmitter) emitSecret(name string, s *ir.SecretSpec, sPath string, claimPaths ...string) *syntax.Block {
	var items []syntax.Item
	switch s.Kind {
	case ir.SecretTlsCertificate:
		if s.TlsCertificate != nil {
			items = append(items, e.emitTlsCertificate("tls_certificate", s.TlsCertificate, childPath(sPath, "tls_certificate")))
		}
	case ir.SecretValidationContext:
		if s.ValidationContext != nil {
			items = append(items, e.emitValidationContext("validation_context", s.ValidationContext, childPath(sPath, "validation_context")))
		}
	case ir.SecretSessionTicketKeys:
		stkPath := childPath(sPath, "session_ticket_keys")
		keysList := childPath(stkPath, "keys")
		var stkItems []syntax.Item
		for i, k := range s.SessionTicketKeys {
			var extra []string
			if i == 0 {
				extra = []string{keysList}
			}
			stkItems = append(stkItems, e.emitDataSourceItem("key", k, indexPath(keysList, i), extra...))
		}
		stkBlk := syntax.NewBlock("session_ticket_keys", nil, stkItems...)
		e.attachItemComments(stkBlk, stkPath)
		items = append(items, stkBlk)
	case ir.SecretGenericSecret:
		if s.GenericSecret != nil {
			gsPath := childPath(sPath, "generic_secret")
			items = append(items, e.emitDataSourceItem("generic_secret", s.GenericSecret, childPath(gsPath, "secret"), gsPath))
		}
	}
	e.appendPassthrough(&items, s.Passthrough, true, sPath)
	blk := syntax.NewBlock("secret", []string{name}, items...)
	e.attachItemComments(blk, claimPaths...)
	return blk
}
