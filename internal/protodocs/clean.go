package protodocs

import (
	"regexp"
	"strings"
)

// protodocMeta holds structured metadata parsed out of Envoy [#...] directives.
type protodocMeta struct {
	Title             string
	Extension         string
	ExtensionCategory string
	NotImplemented    bool
}

var (
	// Envoy directive tags such as [#next-free-field: 63], [#comment: ...],
	// [#protodoc-title: ...], [#extension: ...], [#extension-category: ...],
	// [#not-implemented-hide:], etc. May span multiple lines.
	reEnvoyDirective = regexp.MustCompile(`(?s)\[#([a-zA-Z0-9_-]+)\s*:?\s*(.*?)\]`)

	// Sphinx :ref:`label <target>` (with optional whitespace/newlines inside).
	reSphinxRefAngle = regexp.MustCompile(`(?s):ref:` + "`" + `([^` + "`" + `<>]+?)\s*<([^` + "`" + `<>]+?)>` + "`")
	// Sphinx :ref:`target` (without explicit angle-bracket label).
	reSphinxRefBare = regexp.MustCompile(`:ref:` + "`" + `([^` + "`" + `]+?)` + "`")
	// Sphinx :option:`...` and :envvar:`...` and :doc:`...`.
	reSphinxRole = regexp.MustCompile(`:(?:option|envvar|doc|code):` + "`" + `([^` + "`" + `]+?)` + "`")
	// Sphinx RST inline code ``foo`` -> `foo`.
	reRSTInlineCode = regexp.MustCompile("``([^`]+)``")
	// RST external links `label <https://...>`_ -> [label](https://...).
	reRSTExternalLink = regexp.MustCompile("`([^`<>]+?)\\s*<(https?://[^`<>]+?)>`_")
	// RST directive lines such as ".. note::", ".. code-block:: yaml", ".. validated-code-block:: yaml".
	reRSTDirective = regexp.MustCompile(`^\.\.\s+([a-zA-Z0-9_-]+)::(.*)$`)
)

// cleanComment normalizes raw protobuf/Envoy RST comments into clean Markdown
// and extracts structured Envoy [#...] directives.
func cleanComment(raw string) (string, protodocMeta) {
	var meta protodocMeta
	if strings.TrimSpace(raw) == "" {
		return "", meta
	}

	// Normalize line endings and strip single leading space that protoc preserves after "//".
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for i, l := range lines {
		l = strings.TrimPrefix(l, " ")
		lines[i] = strings.TrimRight(l, " \t")
	}
	text := strings.Join(lines, "\n")

	// Extract and strip Envoy [#...] directives.
	text = replaceSubmatch(reEnvoyDirective, text, func(sub []string) string {
		tag := strings.ToLower(strings.TrimSpace(sub[1]))
		val := collapseSpaces(sub[2])
		switch tag {
		case "protodoc-title":
			if meta.Title == "" && val != "" {
				meta.Title = val
			}
		case "extension":
			if meta.Extension == "" && val != "" {
				meta.Extension = val
			}
		case "extension-category":
			if meta.ExtensionCategory == "" && val != "" {
				meta.ExtensionCategory = val
			}
		case "not-implemented-hide":
			meta.NotImplemented = true
		default:
			// Strip internal/unknown [#...] metadata tags so they don't clutter UI docs.
		}
		return ""
	})

	// Normalize Sphinx :ref: and external links before block/paragraph reflow so
	// multi-line :ref:`... \n <target>` tags are collapsed cleanly.
	text = normalizeSphinxInline(text)

	// Convert RST block directives (.. code-block::, .. note::, etc.) and unwrap prose.
	text = normalizeRSTBlocks(text)

	// Final cleanup of excessive blank lines.
	for strings.Contains(text, "\n\n\n") {
		text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(text), meta
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// replaceSubmatch replaces each match of re in s in a single regex pass,
// passing the matched full string and capture groups to fn.
func replaceSubmatch(re *regexp.Regexp, s string, fn func(sub []string) string) string {
	idxs := re.FindAllStringSubmatchIndex(s, -1)
	if len(idxs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, loc := range idxs {
		b.WriteString(s[last:loc[0]])
		sub := make([]string, len(loc)/2)
		for i := range sub {
			if loc[2*i] >= 0 {
				sub[i] = s[loc[2*i]:loc[2*i+1]]
			}
		}
		b.WriteString(fn(sub))
		last = loc[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func normalizeSphinxInline(s string) string {
	s = replaceSubmatch(reSphinxRefAngle, s, func(sub []string) string {
		label := collapseSpaces(sub[1])
		target := collapseSpaces(sub[2])
		if protoTarget, ok := resolveEnvoyRefTarget(target); ok {
			return "[" + label + "](" + protoTarget + ")"
		}
		return label
	})

	s = replaceSubmatch(reSphinxRefBare, s, func(sub []string) string {
		target := collapseSpaces(sub[1])
		if protoTarget, ok := resolveEnvoyRefTarget(target); ok {
			label := shortLabelForProtoTarget(protoTarget)
			return "[" + label + "](" + protoTarget + ")"
		}
		return target
	})

	s = replaceSubmatch(reRSTExternalLink, s, func(sub []string) string {
		return "[" + collapseSpaces(sub[1]) + "](" + strings.TrimSpace(sub[2]) + ")"
	})

	s = reSphinxRole.ReplaceAllString(s, "`$1`")
	s = reRSTInlineCode.ReplaceAllString(s, "`$1`")
	return s
}

// resolveEnvoyRefTarget converts Envoy Sphinx anchor names into canonical
// "proto:<fullName>" or "proto:<fullName>#<member>" URIs.
func resolveEnvoyRefTarget(target string) (string, bool) {
	for _, p := range []struct {
		prefix   string
		isMember bool
	}{
		{"envoy_v3_api_msg_", false},
		{"envoy_v3_api_enum_value_", true},
		{"envoy_v3_api_enum_", false},
		{"envoy_v3_api_field_", true},
	} {
		if rest, ok := strings.CutPrefix(target, p.prefix); ok {
			sym := qualifyEnvoySymbol(rest)
			if p.isMember {
				if dot := strings.LastIndexByte(sym, '.'); dot > 0 {
					return "proto:" + sym[:dot] + "#" + sym[dot+1:], true
				}
			}
			return "proto:" + sym, true
		}
	}
	if rest, ok := strings.CutPrefix(target, "envoy_v3_api_file_"); ok {
		return "file:" + rest, true
	}
	return "", false
}

func qualifyEnvoySymbol(rest string) string {
	rest = strings.TrimPrefix(rest, ".")
	if strings.HasPrefix(rest, "envoy.") ||
		strings.HasPrefix(rest, "xds.") ||
		strings.HasPrefix(rest, "udpa.") ||
		strings.HasPrefix(rest, "google.") ||
		strings.HasPrefix(rest, "cel.") ||
		strings.HasPrefix(rest, "grpc.") {
		return rest
	}
	return "envoy." + rest
}

func shortLabelForProtoTarget(uri string) string {
	s := strings.TrimPrefix(uri, "proto:")
	s = strings.TrimPrefix(s, "file:")
	if hash := strings.LastIndexByte(s, '#'); hash >= 0 {
		return s[hash+1:]
	}
	if dot := strings.LastIndexByte(s, '.'); dot >= 0 {
		return s[dot+1:]
	}
	return s
}

func normalizeRSTBlocks(text string) string {
	lines := strings.Split(text, "\n")
	var out []string
	var para []string

	flushPara := func() {
		if len(para) == 0 {
			return
		}
		out = append(out, strings.Join(para, " "))
		para = para[:0]
	}

	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		if trimmed == "" {
			flushPara()
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			i++
			continue
		}

		// Handle RST directives: .. code-block::, .. note::, .. warning::, etc.
		if m := reRSTDirective.FindStringSubmatch(trimmed); m != nil {
			flushPara()
			dir := strings.ToLower(m[1])
			arg := strings.TrimSpace(m[2])
			i++
			// Skip RST directive options like ":type-name: ..." or ":caption: ...".
			for i < len(lines) {
				t := strings.TrimSpace(lines[i])
				if t == "" {
					i++
					break
				}
				if strings.HasPrefix(t, ":") && strings.Contains(t[1:], ":") {
					i++
					continue
				}
				break
			}
			// Collect indented body lines belonging to the directive.
			var body []string
			baseIndent := -1
			for i < len(lines) {
				l := lines[i]
				if strings.TrimSpace(l) == "" {
					// Peek ahead: keep blank line only if next non-empty line is still indented.
					j := i + 1
					for j < len(lines) && strings.TrimSpace(lines[j]) == "" {
						j++
					}
					if j < len(lines) && leadingIndent(lines[j]) > 0 {
						body = append(body, "")
						i++
						continue
					}
					break
				}
				ind := leadingIndent(l)
				if ind == 0 {
					break
				}
				if baseIndent < 0 || ind < baseIndent {
					baseIndent = ind
				}
				body = append(body, l)
				i++
			}
			if baseIndent > 0 {
				for k, b := range body {
					if len(b) >= baseIndent {
						body[k] = b[baseIndent:]
					}
				}
			}

			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			switch dir {
			case "code-block", "validated-code-block", "code":
				lang := arg
				if lang == "none" {
					lang = ""
				}
				out = append(out, "```"+lang)
				out = append(out, body...)
				out = append(out, "```", "")
			case "note", "attention", "warning", "tip", "caution", "important":
				label := strings.ToUpper(dir[:1]) + dir[1:]
				joined := strings.TrimSpace(normalizeRSTBlocks(strings.Join(body, "\n")))
				if joined != "" {
					bLines := strings.Split(joined, "\n")
					out = append(out, "> **"+label+":** "+bLines[0])
					for _, bl := range bLines[1:] {
						if bl == "" {
							out = append(out, ">")
						} else {
							out = append(out, "> "+bl)
						}
					}
					out = append(out, "")
				}
			default:
				// Other directives (e.g., csv-table, literalinclude): emit body cleanly if any.
				if len(body) > 0 {
					out = append(out, body...)
					out = append(out, "")
				}
			}
			continue
		}

		// Preserve bullet / numbered list items as distinct lines.
		if isListItem(trimmed) {
			flushPara()
			itemLines := []string{line}
			itemIndent := leadingIndent(line)
			i++
			for i < len(lines) {
				next := lines[i]
				nt := strings.TrimSpace(next)
				if nt == "" || isListItem(nt) || reRSTDirective.MatchString(nt) {
					break
				}
				if leadingIndent(next) > itemIndent {
					itemLines = append(itemLines, nt)
					i++
					continue
				}
				break
			}
			out = append(out, strings.Join(itemLines, " "))
			continue
		}

		// Regular prose line: accumulate into current paragraph.
		para = append(para, trimmed)
		i++
	}

	flushPara()
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func leadingIndent(s string) int {
	n := 0
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	return n
}

func isListItem(trimmed string) bool {
	if strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "- ") {
		return true
	}
	// Numbered list: "1. foo" or "12. foo"
	idx := 0
	for idx < len(trimmed) && trimmed[idx] >= '0' && trimmed[idx] <= '9' {
		idx++
	}
	return idx > 0 && idx+1 < len(trimmed) && trimmed[idx] == '.' && trimmed[idx+1] == ' '
}
