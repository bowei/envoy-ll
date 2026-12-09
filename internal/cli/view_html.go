package cli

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

type backrefSlot struct {
	offset int
	defID  string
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
				name := firstBlockLabel(it)
				id := makeAnchorID("listener", name, usedIDs)
				if name != "" {
					if _, exists := idx.listeners[name]; !exists {
						idx.listeners[name] = id
					}
				}
				idx.blockAnchor[it] = id
				idx.defLabel[id] = fmt.Sprintf("listener %q", name)
				idx.outline = append(idx.outline, outlineEntry{
					Category: "listener",
					Label:    name,
					Anchor:   id,
					Line:     it.Span.Start.Line,
				})
				// Index named filter_chains inside this listener for filter_chain_matcher links.
				for _, child := range it.Items {
					if fc, ok := child.(*syntax.Block); ok && fc.Type.Raw == "filter_chain" {
						fcName := firstBlockLabel(fc)
						if fcName != "" {
							fcID := makeAnchorID("filter_chain", fcName, usedIDs)
							if _, exists := idx.filterChains[fcName]; !exists {
								idx.filterChains[fcName] = fcID
							}
							idx.blockAnchor[fc] = fcID
							idx.defLabel[fcID] = fmt.Sprintf("filter_chain %q", fcName)
							idx.outline = append(idx.outline, outlineEntry{
								Category: "filter_chain",
								Label:    fcName,
								Anchor:   fcID,
								Line:     fc.Span.Start.Line,
							})
						}
					}
				}
			case "cluster":
				name := firstBlockLabel(it)
				id := makeAnchorID("cluster", name, usedIDs)
				if name != "" {
					if _, exists := idx.clusters[name]; !exists {
						idx.clusters[name] = id
					}
				}
				idx.blockAnchor[it] = id
				idx.defLabel[id] = fmt.Sprintf("cluster %q", name)
				idx.outline = append(idx.outline, outlineEntry{
					Category: "cluster",
					Label:    name,
					Anchor:   id,
					Line:     it.Span.Start.Line,
				})
			case "route_config":
				name := firstBlockLabel(it)
				id := makeAnchorID("route_config", name, usedIDs)
				if name != "" {
					if _, exists := idx.routeConfigs[name]; !exists {
						idx.routeConfigs[name] = id
					}
				}
				idx.blockAnchor[it] = id
				idx.defLabel[id] = fmt.Sprintf("route_config %q", name)
				idx.outline = append(idx.outline, outlineEntry{
					Category: "route_config",
					Label:    name,
					Anchor:   id,
					Line:     it.Span.Start.Line,
				})
			case "endpoints":
				name := firstBlockLabel(it)
				id := makeAnchorID("endpoints", name, usedIDs)
				if name != "" {
					if _, exists := idx.endpoints[name]; !exists {
						idx.endpoints[name] = id
					}
				}
				idx.blockAnchor[it] = id
				idx.defLabel[id] = fmt.Sprintf("endpoints %q", name)
				idx.outline = append(idx.outline, outlineEntry{
					Category: "endpoints",
					Label:    name,
					Anchor:   id,
					Line:     it.Span.Start.Line,
				})
			case "secret":
				name := firstBlockLabel(it)
				id := makeAnchorID("secret", name, usedIDs)
				if name != "" {
					if _, exists := idx.secrets[name]; !exists {
						idx.secrets[name] = id
					}
				}
				idx.blockAnchor[it] = id
				idx.defLabel[id] = fmt.Sprintf("secret %q", name)
				idx.outline = append(idx.outline, outlineEntry{
					Category: "secret",
					Label:    name,
					Anchor:   id,
					Line:     it.Span.Start.Line,
				})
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
	if len(r.ctxStack) == 0 {
		return ""
	}
	if len(r.ctxStack) <= 3 {
		return strings.Join(r.ctxStack, " › ")
	}
	return r.ctxStack[0] + " › … › " + r.ctxStack[len(r.ctxStack)-1]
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

func roleCSSClass(role highlightRole) string {
	switch role {
	case roleComment:
		return "tok-comment"
	case roleDirective:
		return "tok-directive"
	case roleVarRef:
		return "tok-var"
	case roleBlockType:
		return "tok-block"
	case roleKeyword:
		return "tok-keyword"
	case roleLabel:
		return "tok-label"
	case roleTypeName:
		return "tok-type"
	case roleKey:
		return "tok-key"
	case roleFunction:
		return "tok-fn"
	case roleString:
		return "tok-string"
	case roleNumber:
		return "tok-number"
	case roleUnitLiteral:
		return "tok-unit"
	case roleBoolNull:
		return "tok-bool"
	case roleEnum:
		return "tok-enum"
	case rolePunct:
		return "tok-punct"
	case roleError:
		return "tok-error"
	default:
		return ""
	}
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
		} else if isTypeKeywordBlock(it.Type.Raw) {
			typeRole = roleKeyword
		}
		typeSlot := ""
		if symDefID != "" && len(it.Labels) == 0 {
			typeSlot = symDefID
		}
		r.writeTokenFull(&it.Type, typeRole, anchorID, "", "", "", typeSlot)

		lblRole := roleLabel
		if isTypeKeywordBlock(it.Type.Raw) {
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
			out.WriteString(`<button class="backref-badge" type="button" data-backrefs-for="`)
			out.WriteString(html.EscapeString(slot.defID))
			out.WriteString(`" aria-haspopup="true" aria-expanded="false" title="Show `)
			out.WriteString(strconv.Itoa(len(refs)))
			out.WriteString(` backreferences">← `)
			out.WriteString(strconv.Itoa(len(refs)))
			out.WriteString(` refs</button>`)
		}
	}
	out.WriteString(rawCode[pos:])
	return out.String()
}

func renderHTMLELL(file *syntax.File, title string, themeName string, showLineNumbers bool) string {
	docs, _ := protodocs.Bundled()
	return renderHTMLELLWithDocs(file, title, themeName, showLineNumbers, docs)
}

func renderHTMLELLWithDocs(file *syntax.File, title string, themeName string, showLineNumbers bool, docs *protodocs.DocIndex) string {
	if title == "" {
		title = "ELL Viewer"
	}
	if _, ok := lookupViewTheme(themeName); !ok {
		themeName = "dark"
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
	catOrder := []string{"%type_alias", "%let", "bootstrap", "listener", "filter_chain", "route_config", "cluster", "endpoints", "secret"}
	byCat := make(map[string][]outlineEntry)
	for _, entry := range syms.outline {
		byCat[entry.Category] = append(byCat[entry.Category], entry)
	}
	for _, cat := range catOrder {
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
				outlineBuf.WriteString(`<button class="ref-badge" type="button" data-toggle-refs="`)
				outlineBuf.WriteString(html.EscapeString(ent.Anchor))
				outlineBuf.WriteString(`" data-refs-for="`)
				outlineBuf.WriteString(html.EscapeString(ent.Anchor))
				outlineBuf.WriteString(`" aria-expanded="false" title="Toggle `)
				outlineBuf.WriteString(strconv.Itoa(len(refs)))
				outlineBuf.WriteString(` backreference`)
				if len(refs) != 1 {
					outlineBuf.WriteByte('s')
				}
				outlineBuf.WriteString(`">← `)
				outlineBuf.WriteString(strconv.Itoa(len(refs)))
				outlineBuf.WriteString(`</button>`)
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

	// Build theme <option> list.
	var themeOpts strings.Builder
	for _, name := range viewThemeOrder {
		themeOpts.WriteString(`<option value="`)
		themeOpts.WriteString(html.EscapeString(name))
		themeOpts.WriteByte('"')
		if name == themeName {
			themeOpts.WriteString(` selected`)
		}
		themeOpts.WriteByte('>')
		themeOpts.WriteString(html.EscapeString(name))
		themeOpts.WriteString(`</option>`)
	}

	lnClass := ""
	if !showLineNumbers {
		lnClass = " hide-ln"
	}

	var doc strings.Builder
	doc.Grow(len(codeHTML) + 12000)
	doc.WriteString(`<!DOCTYPE html>
<html lang="en" data-theme="`)
	doc.WriteString(html.EscapeString(themeName))
	doc.WriteString(`">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>`)
	doc.WriteString(html.EscapeString(title))
	doc.WriteString(` — ELL View</title>
<style>
:root {
  --font-mono: ui-monospace, "SFMono-Regular", Menlo, Monaco, Consolas, "Liberation Mono", monospace;
  --font-ui: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif;
}

/* Themes */
html[data-theme="dark"] {
  --bg: #0f1419; --bg-panel: #151b23; --bg-elev: #1d2633; --border: #283344;
  --fg: #e6edf3; --fg-muted: #8b949e; --accent: #58a6ff; --flash: rgba(88,166,255,0.28);
  --tok-comment: #7d8590; --tok-directive: #ff7edb; --tok-var: #56d4dd;
  --tok-block: #79c0ff; --tok-keyword: #d2a8ff; --tok-label: #f2cc60;
  --tok-type-alias: #d4a373; --tok-type: #ffa657; --tok-key: #9cdcfe;
  --tok-fn: #ffd580; --tok-string: #7ee787; --tok-number: #ff9e64;
  --tok-unit: #ffb86c; --tok-bool: #ff7b72; --tok-enum: #d2a8ff;
  --tok-punct: #8b949e; --tok-error: #ff5555;
}
html[data-theme="light"] {
  --bg: #ffffff; --bg-panel: #f6f8fa; --bg-elev: #eaeef2; --border: #d0d7de;
  --fg: #1f2328; --fg-muted: #57606a; --accent: #0969da; --flash: rgba(9,105,218,0.18);
  --tok-comment: #6e7781; --tok-directive: #8250df; --tok-var: #0e7490;
  --tok-block: #0550ae; --tok-keyword: #8250df; --tok-label: #953800;
  --tok-type-alias: #7c4d00; --tok-type: #bc4c00; --tok-key: #0a3069;
  --tok-fn: #9a6700; --tok-string: #116329; --tok-number: #cf222e;
  --tok-unit: #953800; --tok-bool: #a40e26; --tok-enum: #6639ba;
  --tok-punct: #57606a; --tok-error: #cf222e;
}
html[data-theme="monokai"] {
  --bg: #272822; --bg-panel: #1e1f1c; --bg-elev: #3e3d32; --border: #49483e;
  --fg: #f8f8f2; --fg-muted: #75715e; --accent: #66d9ef; --flash: rgba(102,217,239,0.25);
  --tok-comment: #75715e; --tok-directive: #f92672; --tok-var: #fd971f;
  --tok-block: #66d9ef; --tok-keyword: #f92672; --tok-label: #a6e22e;
  --tok-type-alias: #66d9ef; --tok-type: #66d9ef; --tok-key: #f8f8f2;
  --tok-fn: #a6e22e; --tok-string: #e6db74; --tok-number: #ae81ff;
  --tok-unit: #ae81ff; --tok-bool: #ae81ff; --tok-enum: #fd971f;
  --tok-punct: #a6a69c; --tok-error: #f92672;
}
html[data-theme="nord"] {
  --bg: #2e3440; --bg-panel: #272c36; --bg-elev: #3b4252; --border: #434c5e;
  --fg: #eceff4; --fg-muted: #7b88a1; --accent: #88c0d0; --flash: rgba(136,192,208,0.28);
  --tok-comment: #616e88; --tok-directive: #b48ead; --tok-var: #81a1c1;
  --tok-block: #88c0d0; --tok-keyword: #81a1c1; --tok-label: #ebcb8b;
  --tok-type-alias: #88c0d0; --tok-type: #8fbcbb; --tok-key: #d8dee9;
  --tok-fn: #8fbcbb; --tok-string: #a3be8c; --tok-number: #b48ead;
  --tok-unit: #d08770; --tok-bool: #bf616a; --tok-enum: #b48ead;
  --tok-punct: #81a1c1; --tok-error: #bf616a;
}
html[data-theme="solarized"] {
  --bg: #002b36; --bg-panel: #073642; --bg-elev: #0c4452; --border: #195363;
  --fg: #93a1a1; --fg-muted: #657b83; --accent: #268bd2; --flash: rgba(38,139,210,0.3);
  --tok-comment: #586e75; --tok-directive: #d33682; --tok-var: #cb4b16;
  --tok-block: #268bd2; --tok-keyword: #859900; --tok-label: #b58900;
  --tok-type-alias: #6c71c4; --tok-type: #b58900; --tok-key: #268bd2;
  --tok-fn: #2aa198; --tok-string: #2aa198; --tok-number: #d33682;
  --tok-unit: #cb4b16; --tok-bool: #dc322f; --tok-enum: #6c71c4;
  --tok-punct: #839496; --tok-error: #dc322f;
}
html[data-theme="ansi16"] {
  --bg: #111111; --bg-panel: #1a1a1a; --bg-elev: #262626; --border: #333333;
  --fg: #e5e5e5; --fg-muted: #808080; --accent: #3b8eea; --flash: rgba(59,142,234,0.3);
  --tok-comment: #808080; --tok-directive: #d670d6; --tok-var: #29b8db;
  --tok-block: #3b8eea; --tok-keyword: #d670d6; --tok-label: #e5e510;
  --tok-type-alias: #e5e510; --tok-type: #f5f543; --tok-key: #11a8cd;
  --tok-fn: #f5f543; --tok-string: #23d18b; --tok-number: #bc3fbc;
  --tok-unit: #e5e510; --tok-bool: #f14c4c; --tok-enum: #d670d6;
  --tok-punct: #cccccc; --tok-error: #f14c4c;
}

* { box-sizing: border-box; }
html, body { margin: 0; padding: 0; height: 100%; background: var(--bg); color: var(--fg); font-family: var(--font-ui); }

.app { display: flex; flex-direction: column; height: 100vh; }

.toolbar {
  display: flex; align-items: center; gap: 8px; flex-wrap: wrap;
  padding: 8px 14px; background: var(--bg-panel); border-bottom: 1px solid var(--border);
  font-size: 13px; flex-shrink: 0;
}
.title { font-family: var(--font-mono); font-weight: 600; color: var(--fg); margin-right: 4px; }
.meta { color: var(--fg-muted); font-size: 12px; margin-right: auto; }
.toolbar button, .toolbar select {
  background: var(--bg-elev); color: var(--fg); border: 1px solid var(--border);
  border-radius: 5px; padding: 4px 9px; font-size: 12px; cursor: pointer; font-family: var(--font-ui);
}
.toolbar button:hover:not(:disabled), .toolbar select:hover { border-color: var(--accent); }
.toolbar button:disabled { opacity: 0.4; cursor: default; }

.workspace { display: flex; flex: 1; min-height: 0; overflow: hidden; }

.sidebar {
  width: 280px; flex-shrink: 0; background: var(--bg-panel); border-right: 1px solid var(--border);
  display: flex; flex-direction: column; overflow: hidden;
}
.sidebar.hidden { display: none; }
.sidebar-search {
  padding: 8px; border-bottom: 1px solid var(--border);
}
.sidebar-search input {
  width: 100%; padding: 5px 8px; border-radius: 5px; border: 1px solid var(--border);
  background: var(--bg); color: var(--fg); font-size: 12px; font-family: var(--font-mono);
}
.sidebar-search input:focus { outline: none; border-color: var(--accent); }
.outline-list { overflow-y: auto; padding: 6px 0 24px; flex: 1; }
.outline-group { margin-bottom: 10px; }
.outline-heading {
  padding: 4px 12px; font-size: 11px; font-weight: 700; text-transform: uppercase;
  letter-spacing: 0.04em; color: var(--fg-muted); display: flex; justify-content: space-between;
}
.outline-count { opacity: 0.7; }
.outline-row {
  display: flex; align-items: center; gap: 4px; padding-right: 8px;
  border-left: 2px solid transparent;
}
.outline-row:hover { background: var(--bg-elev); border-left-color: var(--accent); }
.outline-item {
  display: flex; align-items: center; flex: 1; min-width: 0;
  padding: 3px 4px 3px 10px; font-family: var(--font-mono); font-size: 12px;
  color: var(--fg); text-decoration: none;
}
.outline-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ref-badge {
  font-size: 10px; padding: 1px 6px; border-radius: 9px; background: var(--bg-elev);
  color: var(--fg-muted); border: 1px solid var(--border); flex-shrink: 0;
  cursor: pointer; font-family: var(--font-mono); line-height: 1.3;
}
.ref-badge:hover, .ref-badge[aria-expanded="true"] {
  border-color: var(--accent); color: var(--accent);
}
.outline-backrefs {
  display: none; margin: 2px 8px 6px 14px; padding-left: 8px;
  border-left: 1px solid var(--border);
}
.outline-backrefs.open { display: block; }
.backref-item {
  display: flex; align-items: flex-start; gap: 6px; padding: 3px 6px; border-radius: 4px;
  text-decoration: none; color: var(--fg); font-family: var(--font-mono); font-size: 11px;
}
.backref-item:hover { background: var(--bg-elev); }
.backref-line {
  color: var(--accent); font-weight: 600; flex-shrink: 0; min-width: 3.4ch;
}
.backref-meta { display: flex; flex-direction: column; min-width: 0; gap: 1px; }
.backref-ctx {
  color: var(--fg-muted); font-size: 10px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.backref-snip {
  color: var(--fg); overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}

.code-pane { flex: 1; overflow: auto; padding: 14px 18px 48px; }
pre.ell-code {
  margin: 0; font-family: var(--font-mono); font-size: 13px; line-height: 1.5;
  white-space: pre; tab-size: 2;
}

/* Line numbers (excluded from selection/copy via ::before) */
.ln {
  display: inline-block; width: 4.5ch; margin-right: 1.4ch; padding-right: 0.8ch;
  text-align: right; color: var(--fg-muted); opacity: 0.55;
  border-right: 1px solid var(--border); user-select: none; -webkit-user-select: none;
}
.ln::before { content: attr(data-line); }
.hide-ln .ln { display: none; }

/* Token colors */
.tok-comment    { color: var(--tok-comment); font-style: italic; }
.tok-directive  { color: var(--tok-directive); font-weight: 700; }
.tok-var        { color: var(--tok-var); font-weight: 600; }
.tok-block      { color: var(--tok-block); font-weight: 700; }
.tok-keyword    { color: var(--tok-keyword); font-weight: 700; }
.tok-label      { color: var(--tok-label); }
.tok-type-alias { color: var(--tok-type-alias); }
.tok-type       { color: var(--tok-type); }
.tok-key        { color: var(--tok-key); }
.tok-fn         { color: var(--tok-fn); }
.tok-string     { color: var(--tok-string); }
.tok-number     { color: var(--tok-number); }
.tok-unit       { color: var(--tok-unit); }
.tok-bool       { color: var(--tok-bool); font-weight: 700; }
.tok-enum       { color: var(--tok-enum); }
.tok-punct      { color: var(--tok-punct); }
.tok-error      { color: var(--tok-error); font-weight: 700; text-decoration: wavy underline; }

/* Cross-reference links & inline backreference badges */
a.sym-ref {
  text-decoration: underline; text-decoration-style: dotted; text-underline-offset: 2px;
  border-radius: 3px; cursor: pointer;
}
a.sym-ref:hover { text-decoration-style: solid; background: var(--flash); }
.sym-def { border-radius: 3px; transition: background 0.3s ease; }
.jump-flash { background: var(--flash); outline: 2px solid var(--accent); border-radius: 3px; }
.backref-badge {
  display: inline-block; margin-left: 7px; padding: 0 6px; border-radius: 9px;
  border: 1px solid var(--border); background: var(--bg-elev); color: var(--fg-muted);
  font-family: var(--font-mono); font-size: 11px; line-height: 1.45; text-decoration: none;
  cursor: pointer; vertical-align: baseline; user-select: none; -webkit-user-select: none;
}
.backref-badge:hover, .backref-badge[aria-expanded="true"] {
  border-color: var(--accent); color: var(--accent); background: var(--bg-panel);
}

/* Floating backreferences popover */
.backref-popover {
  position: fixed; z-index: 1000; min-width: 300px; max-width: min(520px, calc(100vw - 24px));
  max-height: 360px; display: flex; flex-direction: column;
  background: var(--bg-panel); border: 1px solid var(--border); border-radius: 8px;
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.35); overflow: hidden;
}
.backref-popover.hidden { display: none; }
.backref-popover-head {
  display: flex; align-items: center; justify-content: space-between; gap: 10px;
  padding: 8px 12px; border-bottom: 1px solid var(--border); background: var(--bg-elev);
  font-size: 12px; font-weight: 600; font-family: var(--font-mono);
}
.backref-popover-close {
  border: none; background: transparent; color: var(--fg-muted); cursor: pointer;
  font-size: 16px; line-height: 1; padding: 0 4px;
}
.backref-popover-close:hover { color: var(--fg); }
.backref-popover-body { overflow-y: auto; padding: 6px; }
.popover-ref {
  display: flex; align-items: flex-start; gap: 8px; padding: 5px 8px; border-radius: 5px;
  text-decoration: none; color: var(--fg); font-family: var(--font-mono); font-size: 12px;
}
.popover-ref:hover { background: var(--bg-elev); }

/* Collapsible sections */
.fold-btn {
  display: inline-block; padding: 0 2px; margin: 0 1px 0 -2px; border: none; background: transparent;
  color: var(--fg-muted); font-family: var(--font-mono); font-size: 11px; line-height: 1;
  cursor: pointer; user-select: none; -webkit-user-select: none; transition: transform 0.12s ease;
}
.fold-btn:hover { color: var(--accent); }
.fold-pill {
  display: none; margin: 0 4px; padding: 0 6px; border-radius: 4px;
  border: 1px solid var(--border); background: var(--bg-elev); color: var(--fg-muted);
  font-family: var(--font-mono); font-size: 11px; cursor: pointer;
  user-select: none; -webkit-user-select: none;
}
.fold-pill:hover { border-color: var(--accent); color: var(--fg); }
.fold-wrap.collapsed > .fold-body { display: none; }
.fold-wrap.collapsed > .fold-pill { display: inline-block; }
.fold-wrap.collapsed > .fold-btn { transform: rotate(-90deg); color: var(--accent); }

`)
	doc.WriteString(docInspectorCSS)
	doc.WriteString("\n")
	doc.WriteString(dataflowGraphCSS)
	doc.WriteString(`
@media (max-width: 780px) {
  .sidebar { width: 200px; }
}
</style>
</head>
<body>
<div class="app">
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
	doc.WriteString(themeOpts.String())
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
<div id="backref-popover" class="backref-popover hidden" role="dialog" aria-label="Backreferences">
  <div class="backref-popover-head">
    <span id="backref-popover-title">References</span>
    <button id="backref-popover-close" class="backref-popover-close" type="button" aria-label="Close">×</button>
  </div>
  <div id="backref-popover-body" class="backref-popover-body"></div>
</div>
<script id="ell-backrefs" type="application/json">`)
	doc.Write(backrefJSONBytes)
	doc.WriteString(`</script>
`)
	writeProtoDocsScript(&doc, protoDocsJSONBytes)
	doc.WriteString("\n")
	writeDataflowScript(&doc, dataflowJSONBytes)
	doc.WriteString(`
<script>
`)
	doc.WriteString(docInspectorJS)
	doc.WriteString(`
(function() {
  const code = document.getElementById("ell-code");
  const sidebar = document.getElementById("sidebar");
  const selTheme = document.getElementById("sel-theme");
  const btnBack = document.getElementById("btn-nav-back");
  const btnFwd = document.getElementById("btn-nav-fwd");
  const popover = document.getElementById("backref-popover");
  const popoverTitle = document.getElementById("backref-popover-title");
  const popoverBody = document.getElementById("backref-popover-body");
  const popoverClose = document.getElementById("backref-popover-close");

  let backrefsData = {};
  const backrefsEl = document.getElementById("ell-backrefs");
  if (backrefsEl) {
    try { backrefsData = JSON.parse(backrefsEl.textContent || "{}"); } catch (_) {}
  }

  let activePopoverBtn = null;
  const backStack = [];
  const fwdStack = [];
  const navListeners = [];
  let currentAnchor = location.hash.length > 1 ? location.hash.slice(1) : "";

  function updateNavButtons() {
    if (btnBack) btnBack.disabled = backStack.length === 0;
    if (btnFwd) btnFwd.disabled = fwdStack.length === 0;
  }

  function closePopover() {
    if (!popover) return;
    popover.classList.add("hidden");
    if (activePopoverBtn) {
      activePopoverBtn.setAttribute("aria-expanded", "false");
      activePopoverBtn = null;
    }
  }

  function openPopover(defId, anchorEl) {
    if (!popover || !popoverBody || !popoverTitle) return;
    const grp = backrefsData[defId];
    if (!grp || !grp.refs || grp.refs.length === 0) return;

    if (activePopoverBtn === anchorEl && !popover.classList.contains("hidden")) {
      closePopover();
      return;
    }
    closePopover();

    activePopoverBtn = anchorEl;
    anchorEl.setAttribute("aria-expanded", "true");
    popoverTitle.textContent = grp.label + " — " + grp.refs.length + (grp.refs.length === 1 ? " reference" : " references");
    popoverBody.textContent = "";

    grp.refs.forEach(function(ref) {
      const a = document.createElement("a");
      a.className = "popover-ref";
      a.href = "#" + ref.refId;
      a.setAttribute("data-target", ref.refId);
      a.setAttribute("data-from", defId);

      const ln = document.createElement("span");
      ln.className = "backref-line";
      ln.textContent = "L" + ref.line;
      a.appendChild(ln);

      const meta = document.createElement("span");
      meta.className = "backref-meta";
      if (ref.context) {
        const ctx = document.createElement("span");
        ctx.className = "backref-ctx";
        ctx.textContent = ref.context;
        meta.appendChild(ctx);
      }
      if (ref.snippet) {
        const snip = document.createElement("span");
        snip.className = "backref-snip";
        snip.textContent = ref.snippet;
        meta.appendChild(snip);
      }
      a.appendChild(meta);
      popoverBody.appendChild(a);
    });

    popover.classList.remove("hidden");
    const rect = anchorEl.getBoundingClientRect();
    const pw = popover.offsetWidth || 340;
    const ph = popover.offsetHeight || 200;
    let left = rect.left;
    let top = rect.bottom + 6;
    if (left + pw > window.innerWidth - 12) {
      left = Math.max(12, window.innerWidth - pw - 12);
    }
    if (top + ph > window.innerHeight - 12) {
      top = Math.max(12, rect.top - ph - 6);
    }
    popover.style.left = left + "px";
    popover.style.top = top + "px";
  }

  function setCollapsed(wrap, collapsed) {
    wrap.classList.toggle("collapsed", collapsed);
    const btn = wrap.querySelector(":scope > .fold-btn");
    if (btn) btn.setAttribute("aria-expanded", String(!collapsed));
  }

  code.addEventListener("click", function(e) {
    const foldBtn = e.target.closest(".fold-btn");
    if (foldBtn) {
      const wrap = foldBtn.closest(".fold-wrap");
      if (wrap) setCollapsed(wrap, !wrap.classList.contains("collapsed"));
      return;
    }
    const pill = e.target.closest(".fold-pill");
    if (pill) {
      const wrap = pill.closest(".fold-wrap");
      if (wrap) setCollapsed(wrap, false);
      return;
    }
    const brBtn = e.target.closest("button.backref-badge[data-backrefs-for]");
    if (brBtn) {
      e.stopPropagation();
      openPopover(brBtn.getAttribute("data-backrefs-for"), brBtn);
      return;
    }
  });

  function jumpToTarget(id) {
    if (!id) return;
    const el = document.getElementById(id);
    if (!el) return;
    let cur = el.parentElement;
    while (cur) {
      if (cur.classList && cur.classList.contains("fold-wrap") && cur.classList.contains("collapsed")) {
        setCollapsed(cur, false);
      }
      cur = cur.parentElement;
    }
    el.scrollIntoView({ behavior: "smooth", block: "center" });
    el.classList.remove("jump-flash");
    void el.offsetWidth;
    el.classList.add("jump-flash");
    setTimeout(function() { el.classList.remove("jump-flash"); }, 1400);
    currentAnchor = id;
    navListeners.forEach(function(fn) { try { fn(id); } catch (_) {} });
  }

  function navigateTo(targetId, originId) {
    if (!targetId) return;
    const prev = originId || currentAnchor;
    if (prev && prev !== targetId) {
      backStack.push(prev);
      fwdStack.length = 0;
      updateNavButtons();
    }
    closePopover();
    if (history.pushState) {
      history.pushState({ target: targetId }, "", "#" + targetId);
    } else {
      location.hash = targetId;
    }
    jumpToTarget(targetId);
  }

  function goBack() {
    if (backStack.length === 0) return;
    const prev = backStack.pop();
    if (currentAnchor) fwdStack.push(currentAnchor);
    updateNavButtons();
    closePopover();
    if (history.pushState) {
      history.pushState({ target: prev }, "", "#" + prev);
    } else {
      location.hash = prev;
    }
    jumpToTarget(prev);
  }

  function goForward() {
    if (fwdStack.length === 0) return;
    const next = fwdStack.pop();
    if (currentAnchor) backStack.push(currentAnchor);
    updateNavButtons();
    closePopover();
    if (history.pushState) {
      history.pushState({ target: next }, "", "#" + next);
    } else {
      location.hash = next;
    }
    jumpToTarget(next);
  }

  document.addEventListener("click", function(e) {
    const toggleBtn = e.target.closest("button[data-toggle-refs]");
    if (toggleBtn) {
      const defId = toggleBtn.getAttribute("data-toggle-refs");
      const list = document.getElementById("refs-list-" + defId);
      if (list) {
        const open = list.classList.toggle("open");
        toggleBtn.setAttribute("aria-expanded", String(open));
      }
      return;
    }
    const link = e.target.closest("a[data-target]");
    if (link) {
      const id = link.getAttribute("data-target");
      if (!id) return;
      e.preventDefault();
      const origin = link.getAttribute("data-from") || link.id || currentAnchor;
      navigateTo(id, origin);
      return;
    }
    if (popover && !popover.classList.contains("hidden") && !popover.contains(e.target)) {
      closePopover();
    }
  });

  if (popoverClose) popoverClose.addEventListener("click", closePopover);
  if (btnBack) btnBack.addEventListener("click", goBack);
  if (btnFwd) btnFwd.addEventListener("click", goForward);

  document.addEventListener("keydown", function(e) {
    if (e.key === "Escape") {
      closePopover();
    } else if (e.altKey && e.key === "ArrowLeft") {
      e.preventDefault();
      goBack();
    } else if (e.altKey && e.key === "ArrowRight") {
      e.preventDefault();
      goForward();
    }
  });

  if (typeof window !== "undefined" && window.addEventListener) {
    window.addEventListener("hashchange", function() {
      if (location.hash.length > 1) jumpToTarget(location.hash.slice(1));
    });
    window.addEventListener("popstate", function(e) {
      const id = (e.state && e.state.target) || (location.hash.length > 1 ? location.hash.slice(1) : "");
      if (id) jumpToTarget(id);
    });
  }

  document.getElementById("btn-expand-all").addEventListener("click", function() {
    code.querySelectorAll(".fold-wrap.collapsed").forEach(function(w) { setCollapsed(w, false); });
  });
  document.getElementById("btn-collapse-all").addEventListener("click", function() {
    code.querySelectorAll(".fold-wrap").forEach(function(w) { setCollapsed(w, true); });
  });
  document.getElementById("btn-collapse-top").addEventListener("click", function() {
    code.querySelectorAll(".fold-wrap").forEach(function(w) {
      setCollapsed(w, w.getAttribute("data-depth") === "0");
    });
  });
  document.getElementById("btn-line-nums").addEventListener("click", function() {
    code.classList.toggle("hide-ln");
  });
  document.getElementById("btn-outline").addEventListener("click", function() {
    sidebar.classList.toggle("hidden");
  });
  selTheme.addEventListener("change", function() {
    document.documentElement.setAttribute("data-theme", selTheme.value);
  });

  const filterInput = document.getElementById("outline-filter");
  if (filterInput) {
    filterInput.addEventListener("input", function() {
      const q = filterInput.value.trim().toLowerCase();
      document.querySelectorAll("#outline-list .outline-group").forEach(function(grp) {
        let visible = 0;
        grp.querySelectorAll(".outline-entry").forEach(function(entry) {
          const match = !q || (entry.getAttribute("data-label") || "").indexOf(q) >= 0;
          entry.style.display = match ? "" : "none";
          if (match) visible++;
        });
        grp.style.display = visible > 0 ? "" : "none";
      });
    });
  }

  if (typeof window !== "undefined") {
    window.__ellNav = {
      navigateTo: navigateTo,
      jumpToTarget: jumpToTarget,
      getCurrentAnchor: function() { return currentAnchor; },
      onNavigate: function(fn) { if (typeof fn === "function") navListeners.push(fn); },
      openProtoDoc: function(typeName) {
        if (typeof window.__ellOpenProtoDoc === "function") window.__ellOpenProtoDoc(typeName);
      }
    };
    if (typeof window.dispatchEvent === "function" && typeof Event === "function") {
      window.dispatchEvent(new Event("ell:nav-ready"));
    }
  }

  updateNavButtons();
  if (location.hash.length > 1) {
    jumpToTarget(location.hash.slice(1));
  }
})();
`)
	doc.WriteString(dataflowGraphJS)
	doc.WriteString(`
</script>
</body>
</html>
`)
	return doc.String()
}
