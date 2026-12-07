package decompiler

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/envoy-little-lang/ell/internal/schema"
	"gopkg.in/yaml.v3"
)

type yamlCommentEntry struct {
	path           string
	leading        []string
	inline         string
	leadingClaimed bool
	inlineClaimed  bool
}

type yamlCommentIndex struct {
	fileHeader []string
	eof        []string
	entries    []*yamlCommentEntry
	byPath     map[string]*yamlCommentEntry
}

func newYAMLCommentIndex() *yamlCommentIndex {
	return &yamlCommentIndex{
		byPath: make(map[string]*yamlCommentEntry),
	}
}

func (idx *yamlCommentIndex) addLeading(path string, lines []string) {
	if idx == nil || len(lines) == 0 {
		return
	}
	e := idx.getOrCreate(path)
	e.leading = append(e.leading, lines...)
}

func (idx *yamlCommentIndex) addInline(path string, line string) {
	if idx == nil || line == "" {
		return
	}
	e := idx.getOrCreate(path)
	if e.inline == "" {
		e.inline = line
	} else {
		// Rare: two inline comments collapsed onto the same path; keep second as leading so nothing is lost.
		e.leading = append(e.leading, line)
	}
}

func (idx *yamlCommentIndex) getOrCreate(path string) *yamlCommentEntry {
	if e, ok := idx.byPath[path]; ok {
		return e
	}
	e := &yamlCommentEntry{path: path}
	idx.byPath[path] = e
	idx.entries = append(idx.entries, e)
	return e
}

func (idx *yamlCommentIndex) hasUnclaimedLeading(paths ...string) bool {
	if idx == nil {
		return false
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		if e, ok := idx.byPath[p]; ok && !e.leadingClaimed && len(e.leading) > 0 {
			return true
		}
	}
	return false
}

func (idx *yamlCommentIndex) claimLeading(paths ...string) []string {
	if idx == nil {
		return nil
	}
	var out []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		e, ok := idx.byPath[p]
		if !ok || e.leadingClaimed || len(e.leading) == 0 {
			continue
		}
		e.leadingClaimed = true
		out = append(out, e.leading...)
	}
	return out
}

func (idx *yamlCommentIndex) claimInline(paths ...string) string {
	if idx == nil {
		return ""
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		e, ok := idx.byPath[p]
		if !ok || e.inlineClaimed || e.inline == "" {
			continue
		}
		e.inlineClaimed = true
		return e.inline
	}
	return ""
}

// claimSubtreeLeading claims unclaimed leading comments on any descendant path
// strictly under prefix (used only when an entire proto submessage is collapsed
// into a scalar/shorthand, e.g. Address -> "127.0.0.1:15000").
func (idx *yamlCommentIndex) claimSubtreeLeading(prefix string) []string {
	if idx == nil || prefix == "" {
		return nil
	}
	dotPrefix := prefix + "."
	brPrefix := prefix + "["
	var out []string
	for _, e := range idx.entries {
		if !strings.HasPrefix(e.path, dotPrefix) && !strings.HasPrefix(e.path, brPrefix) {
			continue
		}
		if !e.leadingClaimed && len(e.leading) > 0 {
			e.leadingClaimed = true
			out = append(out, e.leading...)
		}
	}
	return out
}

// claimSubtreeInline claims the first unclaimed inline comment strictly under
// prefix (used when a small mapping collapses to a scalar/shorthand).
func (idx *yamlCommentIndex) claimSubtreeInline(prefix string) string {
	if idx == nil || prefix == "" {
		return ""
	}
	dotPrefix := prefix + "."
	brPrefix := prefix + "["
	for _, e := range idx.entries {
		if !strings.HasPrefix(e.path, dotPrefix) && !strings.HasPrefix(e.path, brPrefix) {
			continue
		}
		if !e.inlineClaimed && e.inline != "" {
			e.inlineClaimed = true
			return e.inline
		}
	}
	return ""
}

// unclaimedComments returns all comment lines that were not attached to any CST
// node, in deterministic YAML source order, along with the count of unmatched
// comment anchors.
func (idx *yamlCommentIndex) unclaimedComments() ([]string, int) {
	if idx == nil {
		return nil, 0
	}
	var out []string
	anchors := 0
	for _, e := range idx.entries {
		if !e.leadingClaimed && len(e.leading) > 0 {
			out = append(out, e.leading...)
			anchors++
		}
		if !e.inlineClaimed && e.inline != "" {
			out = append(out, e.inline)
			anchors++
		}
	}
	return out, anchors
}

func isYAMLWireFormat(f schema.WireFormat) bool {
	switch f {
	case schema.FormatBootstrapYAML, schema.FormatResourceYAML, schema.FormatXDSSnapshotYAML:
		return true
	default:
		return false
	}
}

// extractYAMLComments parses input with gopkg.in/yaml.v3 and extracts all
// preceding and inline comments indexed by canonical Envoy proto paths.
// Returns nil when the input is not YAML or contains no comments.
func extractYAMLComments(input []byte, detectedFmt schema.WireFormat) *yamlCommentIndex {
	if !isYAMLWireFormat(detectedFmt) || !bytes.ContainsRune(input, '#') {
		return nil
	}

	dec := yaml.NewDecoder(bytes.NewReader(input))
	idx := newYAMLCommentIndex()
	docIdx := 0

	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			// Fall back silently; main wire decoder already validated input.
			return nil
		}
		if doc.Kind == 0 || (doc.Kind == yaml.DocumentNode && len(doc.Content) == 0) {
			continue
		}

		basePath := ""
		if detectedFmt == schema.FormatResourceYAML {
			basePath = fmt.Sprintf("doc[%d]", docIdx)
		}

		if docIdx == 0 {
			idx.fileHeader = append(idx.fileHeader, splitYAMLComment(doc.HeadComment)...)
		} else if lines := splitYAMLComment(doc.HeadComment); len(lines) > 0 {
			idx.addLeading(basePath, lines)
		}

		root := &doc
		if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
			root = doc.Content[0]
		}

		if lines := splitYAMLComment(root.HeadComment); len(lines) > 0 {
			if docIdx == 0 && len(idx.fileHeader) == 0 {
				idx.fileHeader = append(idx.fileHeader, lines...)
			} else {
				idx.addLeading(basePath, lines)
			}
		}

		var rootPending []string
		// For root mapping in doc 0, promote a blank-line-separated file header
		// out of the very first key's HeadComment if present.
		if docIdx == 0 && root.Kind == yaml.MappingNode && len(root.Content) >= 2 && root.Content[0].HeadComment != "" {
			if hdr, rest := splitHeaderFromFirstComment(root.Content[0].HeadComment); len(hdr) > 0 {
				idx.fileHeader = append(idx.fileHeader, hdr...)
				root.Content[0].HeadComment = rest
			} else if leadingCommentSeparatedByBlankLine(input, root.Content[0].Line) {
				idx.fileHeader = append(idx.fileHeader, splitYAMLComment(root.Content[0].HeadComment)...)
				root.Content[0].HeadComment = ""
			}
		}

		foot := walkYAMLComments(idx, root, basePath, rootPending)
		if lines := splitYAMLComment(root.FootComment); len(lines) > 0 {
			foot = append(foot, lines...)
		}
		if lines := splitYAMLComment(doc.FootComment); len(lines) > 0 {
			foot = append(foot, lines...)
		}
		idx.eof = append(idx.eof, foot...)
		docIdx++
	}

	if len(idx.fileHeader) == 0 && len(idx.eof) == 0 && len(idx.entries) == 0 {
		return nil
	}
	return idx
}

// walkYAMLComments recursively collects comments from n at basePath and returns
// any trailing FootComment lines that belong to the next sibling (or EOF).
func walkYAMLComments(idx *yamlCommentIndex, n *yaml.Node, basePath string, pending []string) []string {
	if n == nil {
		return pending
	}
	switch n.Kind {
	case yaml.MappingNode:
		var carry []string
		carry = append(carry, pending...)
		for i := 0; i+1 < len(n.Content); i += 2 {
			kNode := n.Content[i]
			vNode := n.Content[i+1]
			key := kNode.Value
			childPath := joinYAMLPath(basePath, key)

			var leading []string
			if len(carry) > 0 {
				leading = append(leading, carry...)
				carry = nil
			}
			leading = append(leading, splitYAMLComment(kNode.HeadComment)...)

			// If a comment sits between `key:` and its indented sequence/mapping
			// value, yaml.v3 may place it on vNode.HeadComment.
			var childPending []string
			if vHead := splitYAMLComment(vNode.HeadComment); len(vHead) > 0 {
				if vNode.Kind == yaml.SequenceNode && len(vNode.Content) > 0 {
					childPending = vHead
				} else {
					leading = append(leading, vHead...)
				}
			}

			if len(leading) > 0 {
				idx.addLeading(childPath, leading)
			}

			if line := normalizeInlineYAMLComment(vNode.LineComment); line != "" {
				idx.addInline(childPath, line)
			} else if line := normalizeInlineYAMLComment(kNode.LineComment); line != "" {
				idx.addInline(childPath, line)
			}

			subFoot := walkYAMLComments(idx, vNode, childPath, childPending)
			if kf := splitYAMLComment(kNode.FootComment); len(kf) > 0 {
				carry = append(carry, kf...)
			}
			if len(subFoot) > 0 {
				carry = append(carry, subFoot...)
			}
			if vf := splitYAMLComment(vNode.FootComment); len(vf) > 0 {
				carry = append(carry, vf...)
			}
		}
		return carry

	case yaml.SequenceNode:
		var carry []string
		carry = append(carry, pending...)
		for i, elem := range n.Content {
			elemPath := fmt.Sprintf("%s[%d]", basePath, i)

			var leading []string
			if len(carry) > 0 {
				leading = append(leading, carry...)
				carry = nil
			}
			leading = append(leading, splitYAMLComment(elem.HeadComment)...)

			// yaml.v3 attaches comments directly above `- key: val` onto the first
			// mapping key's HeadComment when `-` and `key` share a line. Promote
			// those to the sequence element itself so they precede the element.
			if elem.Kind == yaml.MappingNode && len(elem.Content) >= 2 && elem.Content[0].Line == elem.Line {
				if kh := splitYAMLComment(elem.Content[0].HeadComment); len(kh) > 0 {
					leading = append(leading, kh...)
					elem.Content[0].HeadComment = ""
				}
			}

			if len(leading) > 0 {
				idx.addLeading(elemPath, leading)
			}

			if line := normalizeInlineYAMLComment(elem.LineComment); line != "" {
				idx.addInline(elemPath, line)
			}

			subFoot := walkYAMLComments(idx, elem, elemPath, nil)
			if len(subFoot) > 0 {
				carry = append(carry, subFoot...)
			}
			if ef := splitYAMLComment(elem.FootComment); len(ef) > 0 {
				carry = append(carry, ef...)
			}
		}
		return carry

	default:
		// Scalar or alias leaf: comments already handled by parent mapping/sequence.
		return pending
	}
}

func joinYAMLPath(base, key string) string {
	if base == "" {
		return key
	}
	return base + "." + key
}

// splitYAMLComment splits a yaml.v3 HeadComment/FootComment string into
// normalized "#..." comment lines (dropping blank lines).
func splitYAMLComment(raw string) []string {
	if raw == "" {
		return nil
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	parts := strings.Split(raw, "\n")
	var out []string
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			continue
		}
		if !strings.HasPrefix(t, "#") {
			t = "# " + t
		}
		out = append(out, t)
	}
	return out
}

func normalizeInlineYAMLComment(raw string) string {
	t := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", " "))
	if t == "" {
		return ""
	}
	if !strings.HasPrefix(t, "#") {
		t = "# " + t
	}
	return t
}

// splitHeaderFromFirstComment checks whether raw contains a blank line
// separating a top-of-file header comment from the first key's comment.
func splitHeaderFromFirstComment(raw string) (header []string, remaining string) {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	idx := strings.Index(norm, "\n\n")
	if idx < 0 {
		return nil, raw
	}
	hdr := splitYAMLComment(norm[:idx])
	rest := strings.TrimLeft(norm[idx+2:], "\n")
	return hdr, rest
}

// leadingCommentSeparatedByBlankLine reports whether the raw YAML input begins
// with a comment block that is followed by a blank line before firstKeyLine
// (1-based). yaml.v3 drops the trailing blank line from the first key's
// HeadComment, so checking the source lines lets us promote true file headers
// to the top of the emitted .ell file.
func leadingCommentSeparatedByBlankLine(input []byte, firstKeyLine int) bool {
	if firstKeyLine <= 2 {
		return false
	}
	lines := strings.Split(strings.ReplaceAll(string(input), "\r\n", "\n"), "\n")
	if firstKeyLine-1 > len(lines) {
		return false
	}
	seenComment := false
	for i := 0; i < firstKeyLine-1; i++ {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "#") {
			seenComment = true
			continue
		}
		if t == "" && seenComment {
			return true
		}
	}
	return false
}
