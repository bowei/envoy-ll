package decompiler

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

// typeAliasEntry represents a single deterministic `%type_alias` binding.
type typeAliasEntry struct {
	Alias  string
	Prefix string
}

// typeAliasTable maps eligible package/URL prefixes to short collision-free
// ELL identifiers emitted in a top-level `%type_alias` directive block.
type typeAliasTable struct {
	entries       []typeAliasEntry
	prefixToAlias map[string]string
}

// maxUnaliasedTypeLabelLen is the maximum length of an emitted type label that
// remains inline when its package prefix occurs only once. Any type label
// strictly longer than this threshold is shortened via `%type_alias` even when
// used only once.
const maxUnaliasedTypeLabelLen = 45

// applyTypeAliases runs a pure, deterministic CST post-pass over file:
//  1. Walks every emitted type-label site (`typed`, `any`, `any_raw`, and
//     `protocol_option`, including folded extension blocks and inline blocks)
//     and counts eligible package/URL prefixes.
//  2. Selects every prefix occurring >= 2 times or whose emitted label exceeds
//     maxUnaliasedTypeLabelLen (45) characters and assigns deterministic,
//     collision-free aliases sorted lexicographically by Alias.
//  3. Rewrites matching string label tokens in place to qualified identifier
//     labels (`alias.Rest`) and inserts the `%type_alias` directive block
//     immediately after `envoy_api` (or at the top of the file).
func applyTypeAliases(file *syntax.File, reg *schema.SchemaRegistry) {
	if file == nil {
		return
	}

	counts := make(map[string]int)
	maxLen := make(map[string]int)
	walkTypeLabelSites(file, func(allowDomain bool, lbl *syntax.Token) {
		if lbl.Kind != syntax.TokenString {
			return
		}
		raw, err := syntax.UnquoteString(*lbl)
		if err != nil {
			return
		}
		if pkgPrefix, _, ok := splitTypeLabel(raw, reg, allowDomain); ok {
			counts[pkgPrefix]++
			if len(raw) > maxLen[pkgPrefix] {
				maxLen[pkgPrefix] = len(raw)
			}
		}
	})

	var selected []string
	for pkgPrefix, count := range counts {
		if count >= 2 || maxLen[pkgPrefix] > maxUnaliasedTypeLabelLen {
			selected = append(selected, pkgPrefix)
		}
	}
	if len(selected) == 0 {
		return
	}
	slices.Sort(selected)

	table := assignDeterministicAliases(selected)
	if table == nil || len(table.entries) == 0 {
		return
	}

	walkTypeLabelSites(file, func(allowDomain bool, lbl *syntax.Token) {
		if lbl.Kind != syntax.TokenString {
			return
		}
		raw, err := syntax.UnquoteString(*lbl)
		if err != nil {
			return
		}
		pkgPrefix, rest, ok := splitTypeLabel(raw, reg, allowDomain)
		if !ok {
			return
		}
		alias, found := table.prefixToAlias[pkgPrefix]
		if !found {
			return
		}
		tok := syntax.NewLabelQualified(alias, rest)
		tok.Leading = lbl.Leading
		tok.Trailing = lbl.Trailing
		*lbl = tok
	})

	aliasItems := make([]syntax.Item, len(table.entries))
	for i, entry := range table.entries {
		aliasItems[i] = syntax.NewAttribute(entry.Alias, syntax.NewString(entry.Prefix))
	}
	aliasBlk := syntax.NewDirectiveBlock("%type_alias", aliasItems...)

	insertIdx := 0
	if len(file.Items) > 0 {
		if attr, ok := file.Items[0].(*syntax.Attribute); ok && attr.Key.Raw == "envoy_api" {
			insertIdx = 1
		}
	}
	file.Items = slices.Insert(file.Items, insertIdx, syntax.Item(aliasBlk))
}

func walkTypeLabelSites(file *syntax.File, fn func(allowDomain bool, lbl *syntax.Token)) {
	visit := func(blockType string, labels []syntax.Token) {
		if blockType != "typed" && blockType != "any" && blockType != "any_raw" && blockType != "protocol_option" {
			return
		}
		allowDomain := blockType != "protocol_option"
		for i := range labels {
			fn(allowDomain, &labels[i])
		}
	}
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Block:
			visit(x.Type.Raw, x.Labels)
			if !x.FoldedType.IsZero() {
				visit(x.FoldedType.Raw, x.FoldedLabels)
			}
		case *syntax.InlineBlockExpr:
			visit(x.Type.Raw, x.Labels)
		}
		return true
	})
}

type aliasCandidate struct {
	pkgPrefix  string
	segs       []string // non-version segments after stripping leading boilerplate (len >= 1)
	version    string   // optional trailing version segment (e.g., "v3", "v2alpha1")
	depth      int      // starts at 1
	useVersion bool     // true once non-version segments are exhausted and still colliding
	alias      string   // current sanitized candidate alias
}

func parseAliasCandidate(pkgPrefix string) *aliasCandidate {
	s := pkgPrefix
	if slash := strings.LastIndexByte(s, '/'); slash >= 0 {
		s = s[slash+1:]
	}
	s = strings.TrimPrefix(s, ".")

	rawSegs := strings.Split(s, ".")
	segs := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg != "" {
			segs = append(segs, seg)
		}
	}

	var version string
	if len(segs) > 1 && isVersionSegment(segs[len(segs)-1]) {
		version = segs[len(segs)-1]
		segs = segs[:len(segs)-1]
	}

	for len(segs) > 1 && isBoilerplateSegment(segs[0]) {
		segs = segs[1:]
	}
	if len(segs) == 0 {
		segs = []string{"t"}
	}

	return &aliasCandidate{
		pkgPrefix: pkgPrefix,
		segs:      segs,
		version:   version,
		depth:     1,
	}
}

func (c *aliasCandidate) computeAlias() string {
	d := min(c.depth, len(c.segs))
	base := strings.Join(c.segs[len(c.segs)-d:], "_")
	if c.useVersion && c.version != "" {
		base += "_" + c.version
	}
	return sanitizeAliasIdent(base)
}

func assignDeterministicAliases(sortedPrefixes []string) *typeAliasTable {
	candidates := make([]*aliasCandidate, len(sortedPrefixes))
	for i, p := range sortedPrefixes {
		c := parseAliasCandidate(p)
		c.alias = c.computeAlias()
		candidates[i] = c
	}

	// Iteratively widen colliding groups by increasing segment depth, then
	// appending the version segment if all non-version segments are exhausted.
	for {
		groups := make(map[string][]*aliasCandidate, len(candidates))
		for _, c := range candidates {
			groups[c.alias] = append(groups[c.alias], c)
		}
		progressed := false
		for _, grp := range groups {
			if len(grp) <= 1 {
				continue
			}
			for _, c := range grp {
				if c.depth < len(c.segs) {
					c.depth++
					c.alias = c.computeAlias()
					progressed = true
				} else if !c.useVersion && c.version != "" {
					c.useVersion = true
					c.alias = c.computeAlias()
					progressed = true
				}
			}
		}
		if !progressed {
			break
		}
	}

	// Deterministic _2, _3, ... disambiguation for any remaining collisions
	// (candidates are already sorted lexicographically by pkgPrefix).
	groups := make(map[string][]*aliasCandidate, len(candidates))
	used := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		groups[c.alias] = append(groups[c.alias], c)
		used[c.alias] = true
	}

	var collidingAliases []string
	for alias, grp := range groups {
		if len(grp) > 1 {
			collidingAliases = append(collidingAliases, alias)
		}
	}
	slices.Sort(collidingAliases)

	for _, alias := range collidingAliases {
		grp := groups[alias]
		suffix := 2
		for _, c := range grp[1:] {
			for {
				cand := fmt.Sprintf("%s_%d", alias, suffix)
				suffix++
				if !used[cand] {
					c.alias = cand
					used[cand] = true
					break
				}
			}
		}
	}

	entries := make([]typeAliasEntry, len(candidates))
	prefixToAlias := make(map[string]string, len(candidates))
	for i, c := range candidates {
		entries[i] = typeAliasEntry{
			Alias:  c.alias,
			Prefix: c.pkgPrefix,
		}
		prefixToAlias[c.pkgPrefix] = c.alias
	}
	slices.SortFunc(entries, func(a, b typeAliasEntry) int {
		return cmp.Compare(a.Alias, b.Alias)
	})

	return &typeAliasTable{
		entries:       entries,
		prefixToAlias: prefixToAlias,
	}
}

// isVersionSegment reports whether seg matches `^v[0-9]+([a-z0-9_]*)$`.
func isVersionSegment(seg string) bool {
	if len(seg) < 2 || seg[0] != 'v' {
		return false
	}
	if seg[1] < '0' || seg[1] > '9' {
		return false
	}
	i := 2
	for i < len(seg) && seg[i] >= '0' && seg[i] <= '9' {
		i++
	}
	for ; i < len(seg); i++ {
		c := seg[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func isBoilerplateSegment(seg string) bool {
	switch seg {
	case "envoy", "extensions", "config", "google":
		return true
	default:
		return false
	}
}

func sanitizeAliasIdent(s string) string {
	if s == "" {
		return "t"
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if !syntax.IsValidIdent(out) {
		out = "_" + out
	}
	return out
}

// splitTypeLabel splits a type URL or dotted protobuf full name into
// (pkgPrefix, rest, ok) such that `pkgPrefix + "." + rest == raw`.
//
// When allowDomain is false (used for ClusterSpec.ProtocolOptions keys), any
// string containing '/' or non-identifier segments is rejected so only genuine
// dotted protobuf full names are eligible for aliasing.
func splitTypeLabel(raw string, reg *schema.SchemaRegistry, allowDomain bool) (pkgPrefix, rest string, ok bool) {
	if raw == "" {
		return "", "", false
	}

	var domainPrefix, namePart string
	if slash := strings.LastIndexByte(raw, '/'); slash >= 0 {
		if !allowDomain {
			return "", "", false
		}
		domainPrefix = raw[:slash+1]
		namePart = raw[slash+1:]
	} else {
		namePart = raw
	}

	if namePart == "" || strings.HasPrefix(namePart, ".") || strings.HasSuffix(namePart, ".") {
		return "", "", false
	}

	// Prefer SchemaRegistry descriptor lookup so nested message types such as
	// `envoy.config.core.v3.GrpcService.EnvoyGrpc` split cleanly at the
	// protobuf package boundary (`envoy.config.core.v3` + `GrpcService.EnvoyGrpc`).
	if reg != nil {
		if mt, found := reg.FindMessageByURL(raw); found {
			md := mt.Descriptor()
			full := string(md.FullName())
			var pkg string
			if pf := md.ParentFile(); pf != nil {
				pkg = string(pf.Package())
			}
			if pkg != "" && namePart == full && strings.HasPrefix(full, pkg+".") {
				rest = strings.TrimPrefix(full, pkg+".")
				if rest != "" {
					return domainPrefix + pkg, rest, true
				}
			}
		}
	}

	// Fallback: split at the final '.'.
	dot := strings.LastIndexByte(namePart, '.')
	if dot <= 0 || dot >= len(namePart)-1 {
		return "", "", false
	}
	pkg := namePart[:dot]
	rest = namePart[dot+1:]
	if !isDottedProtoIdent(pkg) {
		return "", "", false
	}
	if !allowDomain && !syntax.IsValidIdent(rest) {
		return "", "", false
	}
	return domainPrefix + pkg, rest, true
}

func isDottedProtoIdent(s string) bool {
	if s == "" {
		return false
	}
	for _, seg := range strings.Split(s, ".") {
		if !syntax.IsValidIdent(seg) {
			return false
		}
	}
	return true
}
