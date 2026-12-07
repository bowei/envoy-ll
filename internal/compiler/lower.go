package compiler

import (
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

type typeAliasEntry struct {
	prefix string
	span   diag.Span
	used   bool
}

type lowerer struct {
	reg         *schema.SchemaRegistry
	diags       diagCollector
	fileAliases map[string]*typeAliasEntry
}

type lowerResourceKey struct {
	kind     ir.ResourceKind
	typeName string // non-empty only for KindTypedResource
	name     string
}

func lowerCST(files []*syntax.File, reg *schema.SchemaRegistry) (*ir.IRDocument, []diag.Diagnostic) {
	l := &lowerer{
		reg: resolveRegistry(reg),
	}

	doc := &ir.IRDocument{
		APIVersion: "v3",
	}

	var apiDeclared bool
	var apiVersion string
	var apiFirstSpan diag.Span

	var bootstrapFirstSpan diag.Span
	seenResources := make(map[lowerResourceKey]diag.Span)

	for _, f := range files {
		if f == nil {
			continue
		}
		if doc.Span.IsZero() && !f.Span.IsZero() {
			doc.Span = f.Span
		}

		// File-local %let expansion: strictly per-file, before %type_alias and
		// resource lowering so aliases inside %let bodies resolve normally and
		// bindings never leak across files.
		f = l.expandFileLets(f)

		// File-local %type_alias table: initialized fresh for each file so aliases
		// never leak across files in multi-file compilations.
		l.fileAliases = make(map[string]*typeAliasEntry)
		for _, item := range f.Items {
			blk, ok := item.(*syntax.Block)
			if !ok || blk.Type.Kind != syntax.TokenDirective {
				continue
			}
			if blk.Type.Raw == "%type_alias" {
				l.lowerTypeAliasBlock(blk)
			} else {
				l.diags.errf(
					CodeInvalidTypeAlias,
					blk.Span,
					"",
					"the only supported directive is %type_alias",
					"unknown directive %q",
					blk.Type.Raw,
				)
			}
		}

		fileAPISeen := false
		for _, item := range f.Items {
			switch it := item.(type) {
			case *syntax.BadItem:
				// Parser already emitted a syntax diagnostic; skip safely.
				continue

			case *syntax.Attribute:
				key := it.KeyName()
				if key != "envoy_api" {
					l.diags.errf(
						CodeUnknownConstruct,
						it.Span,
						"",
						"only 'envoy_api = \"v3\"' is permitted as a top-level attribute",
						"unknown top-level attribute %q",
						key,
					)
					continue
				}
				val, ok := l.expectString(it.Value, "envoy_api")
				if !ok {
					l.diags.errf(
						CodeUnsupportedAPI,
						it.Span,
						"",
						"set envoy_api = \"v3\"",
						"envoy_api must be string \"v3\"",
					)
					continue
				}
				if val != "v3" {
					l.diags.errf(
						CodeUnsupportedAPI,
						it.Span,
						"",
						"ELL targets Envoy xDS v3 exclusively; set envoy_api = \"v3\"",
						"unsupported envoy_api version %q (only \"v3\" is supported)",
						val,
					)
					continue
				}
				if apiDeclared && apiVersion != val {
					l.diags.errf(
						CodeUnsupportedAPI,
						it.Span,
						"",
						"previous envoy_api declaration at "+formatSpanLocation(apiFirstSpan),
						"conflicting envoy_api version %q (previously %q)",
						val, apiVersion,
					)
					continue
				}
				if fileAPISeen {
					// Duplicate envoy_api within same file with same value is redundant;
					// only conflicting declarations emit E3003, duplicate single-valued attr emits E3005.
					l.diags.errf(
						CodeUnknownConstruct,
						it.Span,
						"",
						"remove duplicate envoy_api attribute",
						"duplicate envoy_api attribute in the same file",
					)
					continue
				}
				fileAPISeen = true
				if !apiDeclared {
					apiDeclared = true
					apiVersion = val
					apiFirstSpan = it.Span
					doc.APIVersion = val
				}

			case *syntax.Block:
				if it.Type.Kind == syntax.TokenDirective {
					// Already processed in the file-level directive pre-pass.
					continue
				}
				blkType := it.Type.Raw
				switch blkType {
				case "bootstrap":
					if !l.expectLabels(it, 0, 0) {
						continue
					}
					if doc.Bootstrap != nil {
						l.diags.errf(
							CodeDupBootstrap,
							it.Span,
							"",
							"first bootstrap block declared at "+formatSpanLocation(bootstrapFirstSpan),
							"duplicate bootstrap block",
						)
						// Still lower to surface any inner diagnostics, but do not overwrite doc.Bootstrap.
						_ = l.lowerBootstrapBlock(it)
						continue
					}
					bootstrapFirstSpan = it.Span
					doc.Bootstrap = l.lowerBootstrapBlock(it)

				case "listener":
					if !l.expectLabels(it, 1, 1) {
						continue
					}
					name := it.LabelValues()[0]
					l.checkDupResource(seenResources, lowerResourceKey{kind: ir.KindListener, name: name}, it.Span)
					spec := l.lowerListenerBlock(it)
					doc.Resources = append(doc.Resources, &ir.ResourceNode{
						Kind: ir.KindListener,
						Name: name,
						Span: it.Span,
						Spec: spec,
					})

				case "route_config":
					if !l.expectLabels(it, 1, 1) {
						continue
					}
					name := it.LabelValues()[0]
					l.checkDupResource(seenResources, lowerResourceKey{kind: ir.KindRouteConfig, name: name}, it.Span)
					spec := l.lowerRouteConfigBlock(it, name)
					doc.Resources = append(doc.Resources, &ir.ResourceNode{
						Kind: ir.KindRouteConfig,
						Name: name,
						Span: it.Span,
						Spec: spec,
					})

				case "cluster":
					if !l.expectLabels(it, 1, 1) {
						continue
					}
					name := it.LabelValues()[0]
					l.checkDupResource(seenResources, lowerResourceKey{kind: ir.KindCluster, name: name}, it.Span)
					spec := l.lowerClusterBlock(it, name)
					doc.Resources = append(doc.Resources, &ir.ResourceNode{
						Kind: ir.KindCluster,
						Name: name,
						Span: it.Span,
						Spec: spec,
					})

				case "endpoints":
					if !l.expectLabels(it, 1, 1) {
						continue
					}
					name := it.LabelValues()[0]
					l.checkDupResource(seenResources, lowerResourceKey{kind: ir.KindEndpoints, name: name}, it.Span)
					spec := l.lowerEndpointsBlock(it, name)
					doc.Resources = append(doc.Resources, &ir.ResourceNode{
						Kind: ir.KindEndpoints,
						Name: name,
						Span: it.Span,
						Spec: spec,
					})

				case "secret":
					if !l.expectLabels(it, 1, 1) {
						continue
					}
					name := it.LabelValues()[0]
					l.checkDupResource(seenResources, lowerResourceKey{kind: ir.KindSecret, name: name}, it.Span)
					spec := l.lowerSecretBlock(it, name)
					doc.Resources = append(doc.Resources, &ir.ResourceNode{
						Kind: ir.KindSecret,
						Name: name,
						Span: it.Span,
						Spec: spec,
					})

				case "typed":
					if !l.expectTypeLabels(it, 1, 1) {
						continue
					}
					tm := l.lowerTypedBlock(it)
					if tm == nil {
						continue
					}
					name := extractTypedName(tm)
					if name != "" {
						l.checkDupResource(seenResources, lowerResourceKey{
							kind:     ir.KindTypedResource,
							typeName: extractProtoFullName(tm.TypeURL),
							name:     name,
						}, it.Span)
					}
					doc.Resources = append(doc.Resources, &ir.ResourceNode{
						Kind: ir.KindTypedResource,
						Name: name,
						Span: it.Span,
						Spec: tm,
					})

				default:
					l.diags.errf(
						CodeUnknownConstruct,
						it.Span,
						"",
						"permitted top-level blocks: bootstrap, listener, route_config, cluster, endpoints, secret, typed",
						"unknown top-level block %q",
						blkType,
					)
				}
			}
		}
		l.warnUnusedTypeAliases()
		l.fileAliases = nil
	}

	return doc, l.diags.sorted()
}

func (l *lowerer) lowerTypeAliasBlock(blk *syntax.Block) {
	if !l.rejectFoldedHeader(blk) {
		return
	}
	if !blk.BodyRef.IsZero() {
		l.diags.errf(
			CodeInvalidTypeAlias,
			blk.BodyRef.Span,
			"",
			"write %type_alias { alias = \"<prefix>\" } directly instead of using a %let reference",
			"%%type_alias block cannot use variable reference %s",
			blk.BodyRef.Raw,
		)
		return
	}
	if len(blk.Labels) != 0 {
		l.diags.errf(
			CodeInvalidTypeAlias,
			blk.Span,
			"",
			"remove labels from %type_alias { ... }",
			"%%type_alias block expects 0 labels, got %d",
			len(blk.Labels),
		)
		return
	}
	for _, item := range blk.Items {
		switch it := item.(type) {
		case *syntax.BadItem:
			continue
		case *syntax.Block:
			l.diags.errf(
				CodeInvalidTypeAlias,
				it.Span,
				"",
				"%type_alias blocks may only contain alias = \"<prefix>\" attributes",
				"unexpected nested block %q in %%type_alias",
				it.Type.Raw,
			)
		case *syntax.Attribute:
			key := it.KeyName()
			if !syntax.IsValidIdent(key) {
				l.diags.errf(
					CodeInvalidTypeAlias,
					it.Key.Span,
					"",
					"alias names must be valid identifiers matching [A-Za-z_][A-Za-z0-9_]*",
					"invalid type alias name %q",
					key,
				)
				continue
			}
			if prev, dup := l.fileAliases[key]; dup {
				l.diags.errf(
					CodeInvalidTypeAlias,
					it.Span,
					"",
					"previous alias declaration at "+formatSpanLocation(prev.span),
					"duplicate type alias %q",
					key,
				)
				continue
			}
			if it.Value == nil {
				l.diags.errf(
					CodeInvalidTypeAlias,
					it.Span,
					"",
					"assign a non-empty protobuf package or type URL prefix string",
					"missing value for type alias %q",
					key,
				)
				continue
			}
			if _, bad := it.Value.(*syntax.BadExpr); bad {
				continue
			}
			lit, ok := it.Value.(*syntax.LiteralExpr)
			if !ok || lit.Kind != syntax.LiteralString {
				l.diags.errf(
					CodeInvalidTypeAlias,
					it.Value.NodeSpan(),
					"",
					"assign a protobuf package or type URL prefix string, e.g. \"envoy.extensions.filters.http.cors.v3\"",
					"type alias %q value must be a string literal",
					key,
				)
				continue
			}
			val := lit.StrVal
			if val == "" {
				l.diags.errf(
					CodeInvalidTypeAlias,
					it.Value.NodeSpan(),
					"",
					"provide a non-empty protobuf package or type URL prefix",
					"type alias %q prefix must not be empty",
					key,
				)
				continue
			}
			if strings.HasPrefix(val, ".") || strings.HasSuffix(val, ".") {
				l.diags.errf(
					CodeInvalidTypeAlias,
					it.Value.NodeSpan(),
					"",
					"omit leading and trailing '.' from the package prefix",
					"type alias %q prefix %q must not have a leading or trailing '.'",
					key, val,
				)
				continue
			}
			l.fileAliases[key] = &typeAliasEntry{
				prefix: val,
				span:   it.Span,
			}
		}
	}
}

func (l *lowerer) warnUnusedTypeAliases() {
	if len(l.fileAliases) == 0 {
		return
	}
	names := make([]string, 0, len(l.fileAliases))
	for k := range l.fileAliases {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		entry := l.fileAliases[name]
		if !entry.used {
			l.diags.warnf(
				CodeWarnUnusedTypeAlias,
				entry.span,
				"",
				"remove unused alias \""+name+"\" from %type_alias",
				"unused type alias %q",
				name,
			)
		}
	}
}

func (l *lowerer) resolveTypeLabel(tok syntax.Token) (string, bool) {
	if tok.Kind == syntax.TokenString || tok.Kind == syntax.TokenRawString {
		if s, err := syntax.UnquoteString(tok); err == nil {
			return s, true
		}
		return tok.Raw, true
	}
	if tok.Kind == syntax.TokenQualifiedIdent {
		alias, rest, ok := syntax.ParseQualifiedLabel(tok)
		if !ok || rest == "" {
			l.diags.errf(
				CodeInvalidTypeAlias,
				tok.Span,
				"",
				"use <alias>.<MessageName> (for example: my_pkg.MyMessage)",
				"invalid qualified type alias label %q",
				tok.Raw,
			)
			return "", false
		}
		entry, exists := l.fileAliases[alias]
		if !exists {
			cands := make([]string, 0, len(l.fileAliases))
			for k := range l.fileAliases {
				cands = append(cands, k)
			}
			hint := "declare " + alias + " in a top-level %type_alias { ... } block in this file"
			if similar := suggestSimilar(alias, cands, 2); len(similar) > 0 {
				hint = "did you mean " + strings.Join(similar, ", ") + "?"
			}
			l.diags.errf(
				CodeInvalidTypeAlias,
				tok.Span,
				"",
				hint,
				"undefined type alias %q in %q",
				alias, tok.Raw,
			)
			return "", false
		}
		entry.used = true
		if strings.HasSuffix(entry.prefix, "/") {
			return entry.prefix + rest, true
		}
		return entry.prefix + "." + rest, true
	}
	l.diags.errf(
		CodeInvalidTypeAlias,
		tok.Span,
		"",
		"use a quoted type name string or an alias-qualified label (<alias>.<MessageName>)",
		"invalid type label %q",
		tok.Raw,
	)
	return "", false
}

func (l *lowerer) rejectNestedDirective(blk *syntax.Block) bool {
	if blk.Type.Kind != syntax.TokenDirective {
		return false
	}
	l.diags.errf(
		CodeInvalidTypeAlias,
		blk.Span,
		"",
		"move %type_alias declarations to the top level of the file",
		"directive %q is only allowed at the top level of a file",
		blk.Type.Raw,
	)
	return true
}

func (l *lowerer) checkDupResource(seen map[lowerResourceKey]diag.Span, key lowerResourceKey, span diag.Span) {
	if key.name == "" {
		return
	}
	if prev, exists := seen[key]; exists {
		kindLabel := string(key.kind)
		if key.typeName != "" {
			kindLabel = key.typeName
		}
		l.diags.errf(
			CodeDupResource,
			span,
			"",
			"previous definition at "+formatSpanLocation(prev),
			"duplicate %s resource %q",
			kindLabel, key.name,
		)
		return
	}
	seen[key] = span
}

func extractTypedName(tm *ir.TypedMessage) string {
	if tm == nil {
		return ""
	}
	for _, fe := range tm.Fields {
		if fe.Name == "name" {
			if sv, ok := fe.Value.(*ir.StringValue); ok {
				return sv.Val
			}
		}
		if fe.Name == "cluster_name" {
			if sv, ok := fe.Value.(*ir.StringValue); ok {
				return sv.Val
			}
		}
	}
	return ""
}

func (l *lowerer) expectLabels(blk *syntax.Block, minLabels, maxLabels int) bool {
	if !l.rejectFoldedHeader(blk) {
		return false
	}
	if !l.expectLabelArity(blk.Type.Raw, blk.Span, len(blk.Labels), minLabels, maxLabels, false) {
		return false
	}
	return l.rejectQualifiedLabels(blk.Type.Raw, blk.Labels)
}

func (l *lowerer) expectLabelsAllowFolded(blk *syntax.Block, minLabels, maxLabels int) bool {
	if !l.expectLabelArity(blk.Type.Raw, blk.Span, len(blk.Labels), minLabels, maxLabels, false) {
		return false
	}
	return l.rejectQualifiedLabels(blk.Type.Raw, blk.Labels)
}

func (l *lowerer) expectTypeLabels(blk *syntax.Block, minLabels, maxLabels int) bool {
	if !l.rejectFoldedHeader(blk) {
		return false
	}
	return l.expectLabelArity(blk.Type.Raw, blk.Span, len(blk.Labels), minLabels, maxLabels, false)
}

func (l *lowerer) expectTypeLabelsAllowFolded(blk *syntax.Block, minLabels, maxLabels int) bool {
	return l.expectLabelArity(blk.Type.Raw, blk.Span, len(blk.Labels), minLabels, maxLabels, false)
}

func (l *lowerer) rejectFoldedHeader(blk *syntax.Block) bool {
	if blk.FoldedType.IsZero() {
		return true
	}
	sp := blk.FoldedType.Span
	if sp.IsZero() {
		sp = blk.Span
	}
	l.diags.errf(
		CodeUnknownConstruct,
		sp,
		"",
		"folded typed/any/any_raw headers are only allowed on extension blocks (bootstrap_extension, stats_sink, provider, listener_filter, transport_socket, network_filter, filter, access_log, protocol_option)",
		"folded %q header is not allowed on %q block",
		blk.FoldedType.Raw, blk.Type.Raw,
	)
	return false
}

// unfoldExtensionSubBlock synthesizes the unfolded typed/any/any_raw child block
// represented by a folded extension wrapper block header.
func unfoldExtensionSubBlock(blk *syntax.Block) *syntax.Block {
	return &syntax.Block{
		Type:   blk.FoldedType,
		Labels: blk.FoldedLabels,
		LBrace: blk.LBrace,
		Items:  blk.Items,
		RBrace: blk.RBrace,
		Span:   blk.Span,
	}
}

func (l *lowerer) lowerFoldedExtensionConfig(blk *syntax.Block) (*ir.TypedMessage, *ir.RawExtension) {
	sub := unfoldExtensionSubBlock(blk)
	switch sub.Type.Raw {
	case "typed":
		return l.lowerTypedBlock(sub), nil
	case "any":
		return nil, l.lowerAnyBlock(sub)
	case "any_raw":
		return nil, l.lowerAnyRawBlock(sub)
	default:
		sp := blk.FoldedType.Span
		if sp.IsZero() {
			sp = blk.Span
		}
		l.diags.errf(
			CodeUnknownConstruct,
			sp,
			"",
			"folded extension headers must use typed, any, or any_raw",
			"unsupported folded extension header %q on %q block",
			blk.FoldedType.Raw, blk.Type.Raw,
		)
		return nil, nil
	}
}

func (l *lowerer) expectInlineLabels(blk *syntax.InlineBlockExpr, minLabels, maxLabels int) bool {
	if !l.expectLabelArity(blk.Type.Raw, blk.Span, len(blk.Labels), minLabels, maxLabels, true) {
		return false
	}
	return l.rejectQualifiedLabels(blk.Type.Raw, blk.Labels)
}

func (l *lowerer) expectInlineTypeLabels(blk *syntax.InlineBlockExpr, minLabels, maxLabels int) bool {
	return l.expectLabelArity(blk.Type.Raw, blk.Span, len(blk.Labels), minLabels, maxLabels, true)
}

func (l *lowerer) expectLabelArity(blockType string, span diag.Span, n, minLabels, maxLabels int, inline bool) bool {
	if n < minLabels || n > maxLabels {
		if inline {
			l.diags.errf(
				CodeUnknownConstruct,
				span,
				"",
				"",
				"inline block %q expects %d label(s), got %d",
				blockType, minLabels, n,
			)
		} else if minLabels == maxLabels {
			l.diags.errf(
				CodeUnknownConstruct,
				span,
				"",
				"",
				"block %q expects %d label(s), got %d",
				blockType, minLabels, n,
			)
		} else {
			l.diags.errf(
				CodeUnknownConstruct,
				span,
				"",
				"",
				"block %q expects %d to %d label(s), got %d",
				blockType, minLabels, maxLabels, n,
			)
		}
		return false
	}
	return true
}

func (l *lowerer) rejectQualifiedLabels(blockType string, labels []syntax.Token) bool {
	ok := true
	for _, lbl := range labels {
		if lbl.Kind == syntax.TokenQualifiedIdent {
			l.diags.errf(
				CodeInvalidTypeAlias,
				lbl.Span,
				"",
				"type alias labels are only allowed on typed, any, any_raw, and protocol_option blocks",
				"qualified type alias label %q is not allowed on %q block",
				lbl.Raw, blockType,
			)
			ok = false
		}
	}
	return ok
}

func (l *lowerer) checkDupAttr(seen map[string]diag.Span, attr *syntax.Attribute, blockName string) bool {
	key := attr.KeyName()
	if prev, ok := seen[key]; ok {
		l.diags.errf(
			CodeUnknownConstruct,
			attr.Span,
			"",
			"previous assignment at "+formatSpanLocation(prev),
			"duplicate attribute %q in %s block",
			key, blockName,
		)
		return false
	}
	seen[key] = attr.Span
	return true
}
