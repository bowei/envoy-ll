package htmlview

import (
	"encoding/json"
	"fmt"
	"html"
	"strconv"
	"strings"

	"github.com/envoy-little-lang/ell/internal/protodocs"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

type outlineEntry struct {
	Category string // "%type_alias", "%let", "bootstrap", "listener", "filter_chain", "cluster", "route_config", "endpoints", "secret"
	Label    string
	Anchor   string
	Line     int
}

type htmlBackref struct {
	RefID   string `json:"refId"`
	Line    int    `json:"line"`
	Context string `json:"context,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

type htmlBackrefGroup struct {
	Label string        `json:"label"`
	Refs  []htmlBackref `json:"refs"`
}

type htmlSymbolIndex struct {
	aliases      map[string]string // alias -> anchor
	aliasPkg     map[string]string // alias -> proto package string
	lets         map[string]string // varName (no $) -> anchor
	clusters     map[string]string // cluster name -> anchor
	listeners    map[string]string // listener name -> anchor
	routeConfigs map[string]string // route_config name -> anchor
	secrets      map[string]string // secret name -> anchor
	endpoints    map[string]string // endpoints name -> anchor
	filterChains map[string]string // named filter_chain -> anchor
	bootstrapID  string

	// nodeAnchor maps specific CST node pointers to their definition anchor ID.
	blockAnchor map[*syntax.Block]string
	attrAnchor  map[*syntax.Attribute]string
	letAnchor   map[*syntax.LetDecl]string

	// defLabel maps a definition anchor ID to a human-readable display name.
	defLabel map[string]string

	outline   []outlineEntry
	refCounts map[string]int
	backrefs  map[string][]htmlBackref
}

func makeAnchorID(kind, name string, used map[string]int) string {
	var b strings.Builder
	b.WriteString("def-")
	b.WriteString(kind)
	if name != "" {
		b.WriteByte('-')
		for i := 0; i < len(name); i++ {
			c := name[i]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
				b.WriteByte(c)
			} else {
				b.WriteByte('_')
			}
		}
	}
	base := b.String()
	n := used[base]
	used[base] = n + 1
	if n == 0 {
		return base
	}
	return fmt.Sprintf("%s-%d", base, n+1)
}

func collectHTMLSymbols(file *syntax.File) *htmlSymbolIndex {
	idx := &htmlSymbolIndex{
		aliases:      make(map[string]string),
		aliasPkg:     make(map[string]string),
		lets:         make(map[string]string),
		clusters:     make(map[string]string),
		listeners:    make(map[string]string),
		routeConfigs: make(map[string]string),
		secrets:      make(map[string]string),
		endpoints:    make(map[string]string),
		filterChains: make(map[string]string),
		blockAnchor:  make(map[*syntax.Block]string),
		attrAnchor:   make(map[*syntax.Attribute]string),
		letAnchor:    make(map[*syntax.LetDecl]string),
		defLabel:     make(map[string]string),
		refCounts:    make(map[string]int),
		backrefs:     make(map[string][]htmlBackref),
	}
	if file == nil {
		return idx
	}
	usedIDs := make(map[string]int)

	for _, item := range file.Items {
		switch it := item.(type) {
		case *syntax.LetDecl:
			name := it.VarName()
			if name == "" {
				continue
			}
			id := makeAnchorID("let", name, usedIDs)
			if _, exists := idx.lets[name]; !exists {
				idx.lets[name] = id
			}
			idx.letAnchor[it] = id
			idx.defLabel[id] = "%let $" + name
			idx.outline = append(idx.outline, outlineEntry{
				Category: "%let",
				Label:    "$" + name,
				Anchor:   id,
				Line:     it.Span.Start.Line,
			})

		case *syntax.Block:
			if it.Type.Kind == syntax.TokenDirective && it.Type.Raw == "%type_alias" {
				id := makeAnchorID("directive", "type_alias", usedIDs)
				idx.blockAnchor[it] = id
				idx.defLabel[id] = "%type_alias"
				idx.outline = append(idx.outline, outlineEntry{
					Category: "%type_alias",
					Label:    "%type_alias",
					Anchor:   id,
					Line:     it.Span.Start.Line,
				})
				for _, child := range it.Items {
					if attr, ok := child.(*syntax.Attribute); ok {
						alias := attr.KeyName()
						if alias != "" {
							aid := makeAnchorID("alias", alias, usedIDs)
							if _, exists := idx.aliases[alias]; !exists {
								idx.aliases[alias] = aid
							}
							idx.attrAnchor[attr] = aid
							idx.defLabel[aid] = "%type_alias " + alias
							if lit, ok := attr.Value.(*syntax.LiteralExpr); ok && lit.Kind == syntax.LiteralString {
								idx.aliasPkg[alias] = lit.StrVal
							}
						}
					}
				}
				continue
			}

			addNamedBlock := func(kind string, blk *syntax.Block, table map[string]string) {
				name := firstBlockLabel(blk)
				id := makeAnchorID(kind, name, usedIDs)
				if name != "" {
					if _, exists := table[name]; !exists {
						table[name] = id
					}
				}
				idx.blockAnchor[blk] = id
				idx.defLabel[id] = fmt.Sprintf("%s %q", kind, name)
				idx.outline = append(idx.outline, outlineEntry{
					Category: kind,
					Label:    name,
					Anchor:   id,
					Line:     blk.Span.Start.Line,
				})
			}

			switch it.Type.Raw {
			case "bootstrap":
				id := makeAnchorID("bootstrap", "", usedIDs)
				idx.bootstrapID = id
				idx.blockAnchor[it] = id
				idx.defLabel[id] = "bootstrap"
				idx.outline = append(idx.outline, outlineEntry{
					Category: "bootstrap",
					Label:    "bootstrap",
					Anchor:   id,
					Line:     it.Span.Start.Line,
				})
			case "listener":
				addNamedBlock("listener", it, idx.listeners)
				// Index named filter_chains inside this listener for filter_chain_matcher links.
				for _, child := range it.Items {
					if fc, ok := child.(*syntax.Block); ok && fc.Type.Raw == "filter_chain" && firstBlockLabel(fc) != "" {
						addNamedBlock("filter_chain", fc, idx.filterChains)
					}
				}
			case "cluster":
				addNamedBlock("cluster", it, idx.clusters)
			case "route_config":
				addNamedBlock("route_config", it, idx.routeConfigs)
			case "endpoints":
				addNamedBlock("endpoints", it, idx.endpoints)
			case "secret":
				addNamedBlock("secret", it, idx.secrets)
			}
		}
	}

	return idx
}

func firstBlockLabel(blk *syntax.Block) string {
	vals := blk.LabelValues()
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

// stringRefKind classifies which definition table a string literal value may reference.
type stringRefKind uint8

const (
	strRefNone stringRefKind = iota
	strRefCluster
	strRefListener
	strRefRouteConfig
	strRefSecret
	strRefFilterChain
)

func refKindForAttrKey(key string) stringRefKind {
	// Support dotted keys like envoy_grpc.cluster_name by checking the leaf segment.
	leaf := key
	if dot := strings.LastIndexByte(key, '.'); dot >= 0 {
		leaf = key[dot+1:]
	}
	switch leaf {
	case "cluster", "cluster_name":
		return strRefCluster
	case "server_listener_name":
		return strRefListener
	case "route_config_name":
		return strRefRouteConfig
	default:
		return strRefNone
	}
}

func (idx *htmlSymbolIndex) lookupStringRef(kind stringRefKind, val string) string {
	if idx == nil || val == "" {
		return ""
	}
	switch kind {
	case strRefCluster:
		return idx.clusters[val]
	case strRefListener:
		return idx.listeners[val]
	case strRefRouteConfig:
		return idx.routeConfigs[val]
	case strRefSecret:
		return idx.secrets[val]
	case strRefFilterChain:
		return idx.filterChains[val]
	default:
		return ""
	}
}

type htmlRenderer struct {
	syms            *htmlSymbolIndex
	docSess         *docSession
	dfAnchors       *dfAnchorRegistry
	buf             strings.Builder
	lineNo          int
	atLineStart     bool
	foldDepth       int
	inWeightedClus  bool
	inStringValType bool // inside typed protobuf.StringValue (filter_chain_matcher actions)
	linkCount       int
	ctxStack        []string
	attrKey         string
	backrefSlots    []backrefSlot
}

func newHTMLRenderer(syms *htmlSymbolIndex, docSess *docSession, dfAnchors *dfAnchorRegistry) *htmlRenderer {
	return &htmlRenderer{
		syms:        syms,
		docSess:     docSess,
		dfAnchors:   dfAnchors,
		lineNo:      1,
		atLineStart: true,
	}
}

func (r *htmlRenderer) currentContext() string {
	return formatContextStack(r.ctxStack)
}

func (r *htmlRenderer) recordBackrefSlot(defID string) {
	if defID == "" {
		return
	}
	r.backrefSlots = append(r.backrefSlots, backrefSlot{
		offset: r.buf.Len(),
		defID:  defID,
	})
}

func (r *htmlRenderer) ensureLinePrefix() {
	if r.atLineStart {
		r.buf.WriteString(`<span class="ln" data-line="`)
		r.buf.WriteString(strconv.Itoa(r.lineNo))
		r.buf.WriteString(`"></span>`)
		r.atLineStart = false
	}
}

// writeRawEscaped writes plain text (such as whitespace/newlines), inserting a
// line-number gutter span after every newline while keeping line numbers true
// even when outer fold-bodies are hidden.
func (r *htmlRenderer) writeRawEscaped(text string) {
	if text == "" {
		return
	}
	for {
		nl := strings.IndexByte(text, '\n')
		if nl < 0 {
			if text != "" {
				r.ensureLinePrefix()
				r.buf.WriteString(html.EscapeString(text))
			}
			return
		}
		seg := text[:nl]
		if seg != "" {
			r.ensureLinePrefix()
			r.buf.WriteString(html.EscapeString(seg))
		} else if r.atLineStart {
			r.ensureLinePrefix()
		}
		r.buf.WriteByte('\n')
		r.lineNo++
		r.atLineStart = true
		text = text[nl+1:]
	}
}

func (r *htmlRenderer) writeSpan(class, text string) {
	r.writeSpanWithDoc(class, text, docRef{})
}

func (r *htmlRenderer) writeSpanWithDoc(class, text string, ref docRef) {
	if text == "" {
		return
	}
	hasDoc := r.docSess.Record(ref)
	effClass := class
	if hasDoc {
		if effClass != "" {
			effClass += " has-doc"
		} else {
			effClass = "has-doc"
		}
		if ref.isSugar() {
			effClass += " has-sugar"
		}
	}
	if !strings.ContainsRune(text, '\n') {
		r.ensureLinePrefix()
		if effClass == "" {
			r.buf.WriteString(html.EscapeString(text))
			return
		}
		r.buf.WriteString(`<span class="`)
		r.buf.WriteString(effClass)
		r.buf.WriteByte('"')
		if hasDoc {
			writeDocAttrs(&r.buf, ref)
		}
		r.buf.WriteByte('>')
		r.buf.WriteString(html.EscapeString(text))
		r.buf.WriteString(`</span>`)
		return
	}
	// Multi-line token (e.g., raw string): emit span per line so line numbers
	// remain cleanly anchored at the start of every line.
	parts := strings.Split(text, "\n")
	for i, part := range parts {
		if part != "" {
			r.ensureLinePrefix()
			if effClass != "" {
				r.buf.WriteString(`<span class="`)
				r.buf.WriteString(effClass)
				r.buf.WriteByte('"')
				if hasDoc {
					writeDocAttrs(&r.buf, ref)
				}
				r.buf.WriteByte('>')
				r.buf.WriteString(html.EscapeString(part))
				r.buf.WriteString(`</span>`)
			} else {
				r.buf.WriteString(html.EscapeString(part))
			}
		} else if r.atLineStart {
			r.ensureLinePrefix()
		}
		if i < len(parts)-1 {
			r.buf.WriteByte('\n')
			r.lineNo++
			r.atLineStart = true
		}
	}
}

func (r *htmlRenderer) writeLinkSpan(class, targetID, title, snippet, text string) {
	if targetID == "" {
		r.writeSpan(class, text)
		return
	}
	r.syms.refCounts[targetID]++
	r.linkCount++
	refID := "ref-" + strconv.Itoa(r.linkCount)
	r.ensureLinePrefix()
	if snippet == "" {
		snippet = text
	}
	r.syms.backrefs[targetID] = append(r.syms.backrefs[targetID], htmlBackref{
		RefID:   refID,
		Line:    r.lineNo,
		Context: r.currentContext(),
		Snippet: snippet,
	})
	r.buf.WriteString(`<a class="sym-ref `)
	r.buf.WriteString(class)
	r.buf.WriteString(`" id="`)
	r.buf.WriteString(refID)
	r.buf.WriteString(`" href="#`)
	r.buf.WriteString(html.EscapeString(targetID))
	r.buf.WriteString(`" data-target="`)
	r.buf.WriteString(html.EscapeString(targetID))
	r.buf.WriteString(`" title="`)
	r.buf.WriteString(html.EscapeString(title))
	r.buf.WriteString(`">`)
	r.buf.WriteString(html.EscapeString(text))
	r.buf.WriteString(`</a>`)
}

func (r *htmlRenderer) writeTrivia(trivia []syntax.Trivia) {
	for _, tr := range trivia {
		if tr.Kind == syntax.TriviaComment {
			r.writeSpan("tok-comment", tr.Text)
		} else {
			r.writeRawEscaped(tr.Text)
		}
	}
}

func (r *htmlRenderer) writeToken(tok *syntax.Token, role highlightRole) {
	r.writeTokenFull(tok, role, "", "", "", "", "")
}

func (r *htmlRenderer) writeTokenFull(
	tok *syntax.Token,
	role highlightRole,
	defID, refID, refTitle, refSnippet, slotDefID string,
) {
	if tok == nil || tok.IsZero() {
		return
	}
	r.writeTrivia(tok.Leading)
	r.ensureLinePrefix()
	if defID != "" {
		r.buf.WriteString(`<span class="sym-def" id="`)
		r.buf.WriteString(html.EscapeString(defID))
		r.buf.WriteString(`" data-def="`)
		r.buf.WriteString(html.EscapeString(defID))
		r.buf.WriteString(`">`)
	}
	td := r.docSess.Lookup(tok)
	if tok.Kind == syntax.TokenInvalid {
		r.writeSpan("tok-error", tok.Raw)
	} else if role == roleTypeName && tok.Kind == syntax.TokenQualifiedIdent {
		r.writeQualifiedType(tok.Raw, td.Single)
	} else if role == roleKey && tok.Kind == syntax.TokenQualifiedIdent {
		r.writeDottedKey(tok.Raw, td.Dotted)
	} else if refID != "" {
		r.writeLinkSpan(roleCSSClass(role), refID, refTitle, refSnippet, tok.Raw)
	} else {
		r.writeSpanWithDoc(roleCSSClass(role), tok.Raw, td.Single)
	}
	if defID != "" {
		r.buf.WriteString(`</span>`)
	}
	if slotDefID != "" {
		r.recordBackrefSlot(slotDefID)
	}
	r.writeTrivia(tok.Trailing)
}

func (r *htmlRenderer) writeQualifiedType(raw string, ref docRef) {
	dot := strings.IndexByte(raw, '.')
	if dot <= 0 || dot >= len(raw)-1 {
		r.writeSpanWithDoc("tok-type", raw, ref)
		return
	}
	alias := raw[:dot]
	if targetID := r.syms.aliases[alias]; targetID != "" {
		r.writeLinkSpan("tok-type-alias", targetID, "Jump to %type_alias "+alias, raw, alias)
	} else {
		r.writeSpan("tok-type-alias", alias)
	}
	r.writeSpan("tok-punct", ".")
	r.writeSpanWithDoc("tok-type", raw[dot+1:], ref)
}

func (r *htmlRenderer) writeDottedKey(raw string, refs []docRef) {
	parts := strings.Split(raw, ".")
	wrap := len(parts) > 1
	if wrap {
		r.ensureLinePrefix()
		r.buf.WriteString(`<span class="doc-dotted-chain">`)
	}
	for i, p := range parts {
		if i > 0 {
			r.writeSpan("tok-punct", ".")
		}
		var segRef docRef
		if i < len(refs) {
			segRef = refs[i]
		}
		r.writeSpanWithDoc("tok-key", p, segRef)
	}
	if wrap {
		r.buf.WriteString(`</span>`)
	}
}

// writeFoldedDelimiter emits an opening delimiter token, its inner body, and
// closing delimiter token. When the body spans multiple lines, it wraps the
// delimiter pair in a collapsible `.fold-wrap` container with a toggle button
// and a collapsed line-count pill.
func (r *htmlRenderer) writeFoldedDelimiter(openTok, closeTok *syntax.Token, emitInner func()) {
	startLine := openTok.Span.Start.Line
	endLine := closeTok.Span.End.Line
	multiline := startLine > 0 && endLine > startLine
	if !multiline {
		r.writeToken(openTok, rolePunct)
		emitInner()
		r.writeToken(closeTok, rolePunct)
		return
	}

	r.writeTrivia(openTok.Leading)
	r.ensureLinePrefix()

	foldDepth := r.foldDepth
	r.foldDepth++

	innerLines := endLine - startLine
	pillLabel := fmt.Sprintf("… %d lines", innerLines)
	if innerLines == 1 {
		pillLabel = "… 1 line"
	}

	r.buf.WriteString(`<span class="fold-wrap" data-depth="`)
	r.buf.WriteString(strconv.Itoa(foldDepth))
	r.buf.WriteString(`"><button class="fold-btn" type="button" aria-expanded="true" title="Toggle fold (click)">▾</button><span class="tok-punct">`)
	r.buf.WriteString(html.EscapeString(openTok.Raw))
	r.buf.WriteString(`</span><button class="fold-pill" type="button" title="Expand section">`)
	r.buf.WriteString(html.EscapeString(pillLabel))
	r.buf.WriteString(`</button><span class="fold-body">`)
	r.writeTrivia(openTok.Trailing)

	emitInner()

	r.writeTrivia(closeTok.Leading)
	r.ensureLinePrefix()
	r.buf.WriteString(`</span><span class="tok-punct">`)
	r.buf.WriteString(html.EscapeString(closeTok.Raw))
	r.buf.WriteString(`</span></span>`)
	r.writeTrivia(closeTok.Trailing)

	r.foldDepth = foldDepth
}

func (r *htmlRenderer) writeItem(item syntax.Item, depth int) {
	switch it := item.(type) {
	case *syntax.Attribute:
		symDefID := r.syms.attrAnchor[it]
		anchorID := symDefID
		if anchorID == "" {
			anchorID = r.dfAnchors.lookupAttr(it)
		}
		keySlot := ""
		valSlot := ""
		if symDefID != "" {
			if _, ok := it.Value.(*syntax.LiteralExpr); ok {
				valSlot = symDefID
			} else {
				keySlot = symDefID
			}
		}
		r.writeTokenFull(&it.Key, roleKey, anchorID, "", "", "", keySlot)
		r.writeToken(&it.Equals, rolePunct)
		refKind := refKindForAttrKey(it.KeyName())
		if refKind == strRefNone && r.inStringValType && it.KeyName() == "value" {
			refKind = strRefFilterChain
		}
		prevKey := r.attrKey
		r.attrKey = it.KeyName()
		if valSlot != "" {
			lit := it.Value.(*syntax.LiteralExpr)
			r.writeLiteralExprWithSlot(lit, refKind, valSlot)
		} else {
			r.writeExpr(it.Value, refKind)
		}
		r.attrKey = prevKey

	case *syntax.LetDecl:
		defID := r.syms.letAnchor[it]
		r.writeTokenFull(&it.Directive, roleDirective, defID, "", "", "", "")
		r.writeTokenFull(&it.Name, roleVarRef, "", "", "", "", defID)
		r.writeToken(&it.Equals, rolePunct)
		pushed := false
		if name := it.VarName(); name != "" {
			r.ctxStack = append(r.ctxStack, "%let $"+name)
			pushed = true
		}
		prevKey := r.attrKey
		r.attrKey = ""
		r.writeExpr(it.Value, strRefNone)
		r.attrKey = prevKey
		if pushed {
			r.ctxStack = r.ctxStack[:len(r.ctxStack)-1]
		}

	case *syntax.Block:
		symDefID := r.syms.blockAnchor[it]
		anchorID := symDefID
		if anchorID == "" {
			anchorID = r.dfAnchors.lookupBlock(it)
		}
		typeRole := roleBlockType
		if it.Type.Kind == syntax.TokenDirective {
			typeRole = roleDirective
		} else if syntax.IsTypeKeywordBlock(it.Type.Raw) {
			typeRole = roleKeyword
		}
		typeSlot := ""
		if symDefID != "" && len(it.Labels) == 0 {
			typeSlot = symDefID
		}
		r.writeTokenFull(&it.Type, typeRole, anchorID, "", "", "", typeSlot)

		lblRole := roleLabel
		if syntax.IsTypeKeywordBlock(it.Type.Raw) {
			lblRole = roleTypeName
		}
		for i := range it.Labels {
			lbl := &it.Labels[i]
			role := lblRole
			if lbl.Kind == syntax.TokenQualifiedIdent {
				role = roleTypeName
			}
			var refID, refTitle, refSnippet string
			if i == 0 && lbl.Kind == syntax.TokenString {
				if val, err := syntax.UnquoteString(*lbl); err == nil {
					if r.inWeightedClus && it.Type.Raw == "cluster" {
						if target := r.syms.clusters[val]; target != "" {
							refID = target
							refTitle = "Jump to cluster " + val
							refSnippet = it.Type.Raw + " " + lbl.Raw
						}
					} else if depth == 0 && it.Type.Raw == "endpoints" {
						if target := r.syms.clusters[val]; target != "" {
							refID = target
							refTitle = "Jump to cluster " + val
							refSnippet = it.Type.Raw + " " + lbl.Raw
						}
					}
				}
			}
			lblSlot := ""
			if symDefID != "" && i == len(it.Labels)-1 {
				lblSlot = symDefID
			}
			r.writeTokenFull(lbl, role, "", refID, refTitle, refSnippet, lblSlot)
		}
		if !it.FoldedType.IsZero() {
			r.writeToken(&it.FoldedType, roleKeyword)
			for i := range it.FoldedLabels {
				r.writeToken(&it.FoldedLabels[i], roleTypeName)
			}
		}
		if !it.BodyRef.IsZero() {
			varName := syntax.VarName(it.BodyRef)
			refID := r.syms.lets[varName]
			snip := it.Type.Raw + " " + it.BodyRef.Raw
			if first := firstBlockLabel(it); first != "" {
				snip = it.Type.Raw + " " + strconv.Quote(first) + " " + it.BodyRef.Raw
			}
			r.writeTokenFull(&it.BodyRef, roleVarRef, "", refID, "Jump to %let $"+varName, snip, "")
			return
		}

		pushed := false
		if first := firstBlockLabel(it); first != "" {
			r.ctxStack = append(r.ctxStack, it.Type.Raw+" "+strconv.Quote(first))
			pushed = true
		} else if depth == 0 && it.Type.Raw != "" {
			r.ctxStack = append(r.ctxStack, it.Type.Raw)
			pushed = true
		}
		prevWeighted := r.inWeightedClus
		if it.Type.Raw == "weighted_clusters" {
			r.inWeightedClus = true
		}
		r.writeFoldedDelimiter(&it.LBrace, &it.RBrace, func() {
			for _, child := range it.Items {
				r.writeItem(child, depth+1)
			}
		})
		r.inWeightedClus = prevWeighted
		if pushed {
			r.ctxStack = r.ctxStack[:len(r.ctxStack)-1]
		}

	case *syntax.BadItem:
		for i := range it.Tokens {
			r.writeToken(&it.Tokens[i], roleError)
		}
	}
}

func (r *htmlRenderer) writeLiteralExprWithSlot(e *syntax.LiteralExpr, refKind stringRefKind, slotDefID string) {
	switch e.Kind {
	case syntax.LiteralString:
		var refID, refTitle, refSnippet string
		if refKind != strRefNone {
			if target := r.syms.lookupStringRef(refKind, e.StrVal); target != "" {
				refID = target
				refTitle = "Jump to definition of " + e.StrVal
				if refKind == strRefSecret {
					refSnippet = "sds(" + e.Token.Raw + ")"
				} else if r.attrKey != "" {
					refSnippet = r.attrKey + " = " + e.Token.Raw
				} else {
					refSnippet = e.Token.Raw
				}
			}
		}
		r.writeTokenFull(&e.Token, roleString, "", refID, refTitle, refSnippet, slotDefID)
	case syntax.LiteralInt, syntax.LiteralFloat:
		r.writeTokenFull(&e.Token, roleNumber, "", "", "", "", slotDefID)
	case syntax.LiteralBool, syntax.LiteralNull:
		r.writeTokenFull(&e.Token, roleBoolNull, "", "", "", "", slotDefID)
	default:
		r.writeTokenFull(&e.Token, roleNone, "", "", "", "", slotDefID)
	}
}

func (r *htmlRenderer) writeExpr(expr syntax.Expr, refKind stringRefKind) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *syntax.LiteralExpr:
		r.writeLiteralExprWithSlot(e, refKind, "")

	case *syntax.ConcatStringExpr:
		r.writeFoldedDelimiter(&e.LParen, &e.RParen, func() {
			for i := range e.Parts {
				r.writeToken(&e.Parts[i], roleString)
			}
		})

	case *syntax.VarRefExpr:
		varName := e.VarName()
		refID := r.syms.lets[varName]
		snip := e.Token.Raw
		if r.attrKey != "" {
			snip = r.attrKey + " = " + e.Token.Raw
		}
		r.writeTokenFull(&e.Token, roleVarRef, "", refID, "Jump to %let $"+varName, snip, "")

	case *syntax.BlockBodyExpr:
		r.writeFoldedDelimiter(&e.LBrace, &e.RBrace, func() {
			for i, child := range e.Items {
				r.writeItem(child, 1)
				if i < len(e.Commas) {
					r.writeToken(&e.Commas[i], rolePunct)
				}
			}
			for i := len(e.Items); i < len(e.Commas); i++ {
				r.writeToken(&e.Commas[i], rolePunct)
			}
		})

	case *syntax.IdentExpr:
		r.writeToken(&e.Token, roleEnum)

	case *syntax.DurationExpr:
		r.writeToken(&e.Token, roleUnitLiteral)

	case *syntax.ByteSizeExpr:
		r.writeToken(&e.Token, roleUnitLiteral)

	case *syntax.ListExpr:
		r.writeFoldedDelimiter(&e.LBracket, &e.RBracket, func() {
			for i, elem := range e.Elements {
				r.writeExpr(elem, refKind)
				if i < len(e.Commas) {
					r.writeToken(&e.Commas[i], rolePunct)
				}
			}
			for i := len(e.Elements); i < len(e.Commas); i++ {
				r.writeToken(&e.Commas[i], rolePunct)
			}
		})

	case *syntax.ObjectExpr:
		r.writeFoldedDelimiter(&e.LBrace, &e.RBrace, func() {
			for i := range e.Entries {
				ent := &e.Entries[i]
				entID := r.dfAnchors.lookupEntry(ent)
				r.writeTokenFull(&ent.Key, roleKey, entID, "", "", "", "")
				r.writeToken(&ent.Equals, rolePunct)
				prevKey := r.attrKey
				r.attrKey = ent.KeyName()
				r.writeExpr(ent.Value, refKindForAttrKey(ent.KeyName()))
				r.attrKey = prevKey
				r.writeToken(&ent.Comma, rolePunct)
			}
		})

	case *syntax.CallExpr:
		r.writeToken(&e.Callee, roleFunction)
		r.writeToken(&e.LParen, rolePunct)
		for i, arg := range e.Args {
			argRef := strRefNone
			if i == 0 && e.Callee.Raw == "sds" {
				argRef = strRefSecret
			}
			r.writeExpr(arg, argRef)
			if i < len(e.Commas) {
				r.writeToken(&e.Commas[i], rolePunct)
			}
		}
		for i := len(e.Args); i < len(e.Commas); i++ {
			r.writeToken(&e.Commas[i], rolePunct)
		}
		r.writeToken(&e.RParen, rolePunct)

	case *syntax.InlineBlockExpr:
		r.writeToken(&e.Type, roleKeyword)
		for i := range e.Labels {
			r.writeToken(&e.Labels[i], roleTypeName)
		}
		if !e.BodyRef.IsZero() {
			varName := syntax.VarName(e.BodyRef)
			refID := r.syms.lets[varName]
			snip := e.Type.Raw + " " + e.BodyRef.Raw
			if r.attrKey != "" {
				snip = r.attrKey + " = " + e.Type.Raw + " … " + e.BodyRef.Raw
			}
			r.writeTokenFull(&e.BodyRef, roleVarRef, "", refID, "Jump to %let $"+varName, snip, "")
			return
		}
		prevStrVal := r.inStringValType
		if isStringValueInline(e, r.syms.aliasPkg) {
			r.inStringValType = true
		}
		r.writeFoldedDelimiter(&e.LBrace, &e.RBrace, func() {
			for _, child := range e.Items {
				r.writeItem(child, 1)
			}
		})
		r.inStringValType = prevStrVal

	case *syntax.BadExpr:
		for i := range e.Tokens {
			r.writeToken(&e.Tokens[i], roleError)
		}
	}
}

func spliceBackrefBadges(rawCode string, slots []backrefSlot, syms *htmlSymbolIndex) string {
	if len(slots) == 0 || syms == nil {
		return rawCode
	}
	var out strings.Builder
	out.Grow(len(rawCode) + len(slots)*96)
	pos := 0
	for _, slot := range slots {
		if slot.offset < pos || slot.offset > len(rawCode) {
			continue
		}
		refs := syms.backrefs[slot.defID]
		if len(refs) == 0 {
			continue
		}
		out.WriteString(rawCode[pos:slot.offset])
		pos = slot.offset
		if len(refs) == 1 {
			ref := refs[0]
			tip := fmt.Sprintf("1 reference: L%d", ref.Line)
			if ref.Context != "" {
				tip += " · " + ref.Context
			}
			if ref.Snippet != "" {
				tip += " — " + ref.Snippet
			}
			out.WriteString(`<a class="backref-badge" href="#`)
			out.WriteString(html.EscapeString(ref.RefID))
			out.WriteString(`" data-target="`)
			out.WriteString(html.EscapeString(ref.RefID))
			out.WriteString(`" data-from="`)
			out.WriteString(html.EscapeString(slot.defID))
			out.WriteString(`" data-backrefs-for="`)
			out.WriteString(html.EscapeString(slot.defID))
			out.WriteString(`" title="`)
			out.WriteString(html.EscapeString(tip))
			out.WriteString(`">← 1 ref</a>`)
		} else {
			writeMultiBackrefBadge(&out, slot.defID, len(refs))
		}
	}
	out.WriteString(rawCode[pos:])
	return out.String()
}

// RenderFile renders a standalone interactive HTML document for a single .ell
// CST with collapsible sections, cross-reference navigation, dataflow graph,
// and Envoy protobuf documentation. If docs is nil, bundled docs are loaded.
func RenderFile(file *syntax.File, title string, themeName string, showLineNumbers bool, docs *protodocs.DocIndex) string {
	if title == "" {
		title = "ELL Viewer"
	}
	themeName = normalizeThemeName(themeName)
	if docs == nil {
		docs, _ = protodocs.Bundled()
	}
	syms := collectHTMLSymbols(file)
	dfGraph, dfAnchors := extractFileDataflow(file, syms)
	docSess := newFileDocSession(file, docs)
	r := newHTMLRenderer(syms, docSess, dfAnchors)
	if file != nil {
		for _, item := range file.Items {
			r.writeItem(item, 0)
		}
		r.writeTrivia(file.EOFTrivia)
	}
	codeHTML := spliceBackrefBadges(r.buf.String(), r.backrefSlots, syms)
	totalLines := r.lineNo
	if r.atLineStart && totalLines > 1 {
		totalLines--
	}

	protoDocsJSONBytes := docSess.MarshalPrunedJSON()
	dataflowJSONBytes := dfGraph.MarshalJSONBytes()

	// Build outline sidebar HTML grouped by category in canonical order.
	var outlineBuf strings.Builder
	byCat := make(map[string][]outlineEntry)
	for _, entry := range syms.outline {
		byCat[entry.Category] = append(byCat[entry.Category], entry)
	}
	for _, cat := range outlineCategoryOrder {
		entries := byCat[cat]
		if len(entries) == 0 {
			continue
		}
		outlineBuf.WriteString(`<div class="outline-group"><div class="outline-heading">`)
		outlineBuf.WriteString(html.EscapeString(cat))
		outlineBuf.WriteString(` <span class="outline-count">`)
		outlineBuf.WriteString(strconv.Itoa(len(entries)))
		outlineBuf.WriteString(`</span></div>`)
		for _, ent := range entries {
			label := ent.Label
			if label == "" {
				label = ent.Category
			}
			refs := syms.backrefs[ent.Anchor]
			outlineBuf.WriteString(`<div class="outline-entry" data-label="`)
			outlineBuf.WriteString(html.EscapeString(strings.ToLower(cat + " " + label)))
			outlineBuf.WriteString(`"><div class="outline-row"><a class="outline-item" href="#`)
			outlineBuf.WriteString(html.EscapeString(ent.Anchor))
			outlineBuf.WriteString(`" data-target="`)
			outlineBuf.WriteString(html.EscapeString(ent.Anchor))
			outlineBuf.WriteString(`"><span class="outline-name">`)
			outlineBuf.WriteString(html.EscapeString(label))
			outlineBuf.WriteString(`</span></a>`)
			if len(refs) > 0 {
				writeOutlineRefToggleButton(&outlineBuf, ent.Anchor, len(refs))
			}
			outlineBuf.WriteString(`</div>`)
			if len(refs) > 0 {
				outlineBuf.WriteString(`<div class="outline-backrefs" id="refs-list-`)
				outlineBuf.WriteString(html.EscapeString(ent.Anchor))
				outlineBuf.WriteString(`">`)
				for _, br := range refs {
					outlineBuf.WriteString(`<a class="backref-item" href="#`)
					outlineBuf.WriteString(html.EscapeString(br.RefID))
					outlineBuf.WriteString(`" data-target="`)
					outlineBuf.WriteString(html.EscapeString(br.RefID))
					outlineBuf.WriteString(`" data-from="`)
					outlineBuf.WriteString(html.EscapeString(ent.Anchor))
					outlineBuf.WriteString(`"><span class="backref-line">L`)
					outlineBuf.WriteString(strconv.Itoa(br.Line))
					outlineBuf.WriteString(`</span><span class="backref-meta">`)
					if br.Context != "" {
						outlineBuf.WriteString(`<span class="backref-ctx">`)
						outlineBuf.WriteString(html.EscapeString(br.Context))
						outlineBuf.WriteString(`</span>`)
					}
					if br.Snippet != "" {
						outlineBuf.WriteString(`<span class="backref-snip">`)
						outlineBuf.WriteString(html.EscapeString(br.Snippet))
						outlineBuf.WriteString(`</span>`)
					}
					outlineBuf.WriteString(`</span></a>`)
				}
				outlineBuf.WriteString(`</div>`)
			}
			outlineBuf.WriteString(`</div>`)
		}
		outlineBuf.WriteString(`</div>`)
	}

	// Build JSON map of backreferences for the inline popover.
	// Go's json.Marshal escapes '<', '>', and '&' as \u003c/\u003e/\u0026 so
	// it is safe to embed directly inside <script type="application/json">.
	backrefPayload := make(map[string]htmlBackrefGroup, len(syms.backrefs))
	for defID, refs := range syms.backrefs {
		if len(refs) == 0 {
			continue
		}
		lbl := syms.defLabel[defID]
		if lbl == "" {
			lbl = defID
		}
		backrefPayload[defID] = htmlBackrefGroup{
			Label: lbl,
			Refs:  refs,
		}
	}
	backrefJSONBytes, _ := json.Marshal(backrefPayload)
	if len(backrefJSONBytes) == 0 {
		backrefJSONBytes = []byte("{}")
	}

	lnClass := ""
	if !showLineNumbers {
		lnClass = " hide-ln"
	}

	var doc strings.Builder
	doc.Grow(len(codeHTML) + 12000)
	writeHTMLDocumentHead(&doc, themeName, title+" — ELL View", "")
	doc.WriteString(`<div class="app">
  <header class="toolbar">
    <span class="title">`)
	doc.WriteString(html.EscapeString(title))
	doc.WriteString(`</span>
    <span class="meta">`)
	doc.WriteString(fmt.Sprintf("%d lines · %d symbols · %d links", totalLines, len(syms.outline), r.linkCount))
	doc.WriteString(`</span>
    <button id="btn-nav-back" type="button" disabled title="Jump back (Alt+←)">←</button>
    <button id="btn-nav-fwd" type="button" disabled title="Jump forward (Alt+→)">→</button>
    <button id="btn-outline" type="button" title="Toggle outline sidebar">Outline</button>
    <button id="btn-expand-all" type="button">Expand All</button>
    <button id="btn-collapse-top" type="button" title="Collapse top-level blocks">Collapse Top</button>
    <button id="btn-collapse-all" type="button">Collapse All</button>
    <button id="btn-line-nums" type="button">Line Numbers</button>
    `)
	writeDataflowToolbarButton(&doc, dfGraph)
	doc.WriteString(`
    `)
	writeDocToolbarButton(&doc)
	doc.WriteString(`
    <select id="sel-theme" aria-label="Color theme">`)
	writeThemeOptions(&doc, themeName)
	doc.WriteString(`</select>
  </header>
  <div class="workspace">
    <aside id="sidebar" class="sidebar">
      <div class="sidebar-search">
        <input id="outline-filter" type="search" placeholder="Filter symbols..." autocomplete="off">
      </div>
      <nav id="outline-list" class="outline-list">`)
	doc.WriteString(outlineBuf.String())
	doc.WriteString(`</nav>
    </aside>
    <main class="code-pane">
      <pre id="ell-code" class="ell-code`)
	doc.WriteString(lnClass)
	doc.WriteString(`">`)
	doc.WriteString(codeHTML)
	doc.WriteString(`</pre>
    </main>
`)
	writeDocDrawerHTML(&doc, "file")
	doc.WriteString(`
  </div>
`)
	writeDataflowPanelHTML(&doc, "view")
	doc.WriteString(`
</div>
`)
	writeBackrefPopoverAndScripts(&doc, backrefJSONBytes, protoDocsJSONBytes, dataflowJSONBytes)
	return doc.String()
}
