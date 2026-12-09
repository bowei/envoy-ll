package protodocs

import (
	"sort"
	"strings"
)

// SchemaVersion is the current JSON schema version emitted by DocIndex.
const SchemaVersion = 1

// DocIndex holds collated Envoy, xDS, and WKT protobuf docstrings keyed by
// canonical protobuf full names (without any "type.googleapis.com/" prefix),
// along with optional ELL language-level construct documentation.
type DocIndex struct {
	SchemaVersion       int                          `json:"schema_version"`
	EnvoyVersion        string                       `json:"envoy_version,omitempty"`
	EnvoyReleaseVersion string                       `json:"envoy_release_version,omitempty"`
	EnvoyDocsVersion    string                       `json:"envoy_docs_version,omitempty"`
	Sources             map[string]string            `json:"sources,omitempty"`
	Messages            map[string]*MessageDoc       `json:"messages,omitempty"`
	Enums               map[string]*EnumDoc          `json:"enums,omitempty"`
	Language            map[string]*LangDoc          `json:"language,omitempty"`
	Sugars              map[string]*SugarDoc         `json:"sugars,omitempty"`
	FieldHints          map[string]map[string]string `json:"field_hints,omitempty"`
}

// LangDoc describes an ELL language-level construct (directive, keyword,
// escape hatch, or builtin constructor).
type LangDoc struct {
	Name     string `json:"name"`
	Category string `json:"category,omitempty"`
	Syntax   string `json:"syntax,omitempty"`
	Doc      string `json:"doc"`
	Sugar    string `json:"sugar,omitempty"`
}

// SugarDoc describes an ELL syntactic sugar transformation that removes
// protobuf nesting, wrapper boilerplate, or redundancy.
type SugarDoc struct {
	ID          string      `json:"id"`
	Kind        string      `json:"kind"`                   // "flatten" | "unwrap" | "folded_header" | "dotted_key" | "alias" | "shorthand" | "synthetic" | "literal"
	Tier        string      `json:"tier"`                   // "A" | "B" | "C" (drives card density in drawer)
	Badge       string      `json:"badge"`                  // concise pill, e.g. "Flattens 4 levels", "Unwraps Any", "Field alias"
	Title       string      `json:"title,omitempty"`        // heading when rendered standalone (synthetic blocks / literals)
	ELLName     string      `json:"ell_name,omitempty"`     // ELL identifier (for "written as" chip when != proto field/message name)
	ELLForm     string      `json:"ell_form,omitempty"`     // concise ELL form for Density A inline mapping strip
	ProtoForm   string      `json:"proto_form,omitempty"`   // concise target summary for Density A inline mapping strip
	Summary     string      `json:"summary"`                // 1-2 sentence explanation (supports inline markdown)
	Path        []SugarStep `json:"path,omitempty"`         // clickable proto nesting ladder from enclosing message to target
	Mappings    []SugarMap  `json:"mappings,omitempty"`     // flattened member table (Density C)
	ExampleELL  string      `json:"example_ell,omitempty"`  // compact ELL snippet
	ExampleYAML string      `json:"example_yaml,omitempty"` // equivalent desugared Envoy xDS YAML snippet
	Fallback    string      `json:"fallback,omitempty"`     // guard / fallback rule (supports inline markdown)
}

// SugarStep is one hop in the proto hierarchy collapsed by a sugar rule.
type SugarStep struct {
	Field  string `json:"field,omitempty"`  // proto field name, e.g. "common_tls_context"
	Type   string `json:"type,omitempty"`   // canonical proto FQN (clickable link when present in Messages/Enums)
	Note   string `json:"note,omitempty"`   // e.g. "Any wrapper", `sets name = "envoy.filters.http.router"`
	Target bool   `json:"target,omitempty"` // highlights the active leaf/target step
}

// SugarMap maps one flattened ELL member inside a sugared container block to its proto target.
type SugarMap struct {
	ELL       string `json:"ell"`
	ProtoPath string `json:"proto_path"`
	Type      string `json:"type,omitempty"`
	Field     string `json:"field,omitempty"`
}

// MessageDoc holds documentation and field/oneof metadata for one protobuf message.
type MessageDoc struct {
	Title             string               `json:"title,omitempty"`
	Doc               string               `json:"doc,omitempty"`
	File              string               `json:"file,omitempty"`
	Deprecated        bool                 `json:"deprecated,omitempty"`
	Extension         string               `json:"extension,omitempty"`
	ExtensionCategory string               `json:"extension_category,omitempty"`
	NotImplemented    bool                 `json:"not_implemented,omitempty"`
	Oneofs            map[string]*OneofDoc `json:"oneofs,omitempty"`
	Fields            map[string]*FieldDoc `json:"fields,omitempty"`
}

// OneofDoc describes a protobuf oneof group within a message.
type OneofDoc struct {
	Doc    string   `json:"doc,omitempty"`
	Fields []string `json:"fields,omitempty"`
}

// FieldDoc describes a single protobuf message field keyed by canonical snake_case name.
type FieldDoc struct {
	Doc               string `json:"doc,omitempty"`
	Type              string `json:"type,omitempty"`
	TypeRef           string `json:"type_ref,omitempty"`
	Oneof             string `json:"oneof,omitempty"`
	Deprecated        bool   `json:"deprecated,omitempty"`
	ExtensionCategory string `json:"ext_category,omitempty"`
	NotImplemented    bool   `json:"not_implemented,omitempty"`
}

// EnumDoc describes a protobuf enum type.
type EnumDoc struct {
	Doc            string                   `json:"doc,omitempty"`
	File           string                   `json:"file,omitempty"`
	Deprecated     bool                     `json:"deprecated,omitempty"`
	NotImplemented bool                     `json:"not_implemented,omitempty"`
	Values         map[string]*EnumValueDoc `json:"values,omitempty"`
}

// EnumValueDoc describes a single enum value.
type EnumValueDoc struct {
	Number         int32  `json:"num"`
	Doc            string `json:"doc,omitempty"`
	Deprecated     bool   `json:"deprecated,omitempty"`
	NotImplemented bool   `json:"not_implemented,omitempty"`
}

// NewDocIndex creates an empty initialized DocIndex.
func NewDocIndex() *DocIndex {
	return &DocIndex{
		SchemaVersion: SchemaVersion,
		Sources:       make(map[string]string),
		Messages:      make(map[string]*MessageDoc),
		Enums:         make(map[string]*EnumDoc),
	}
}

// Merge returns a new DocIndex combining idx (base) with overlay (takes precedence).
// Neither input is mutated.
func (idx *DocIndex) Merge(overlay *DocIndex) *DocIndex {
	out := NewDocIndex()
	if idx != nil {
		out.EnvoyVersion = idx.EnvoyVersion
		out.EnvoyReleaseVersion = idx.EnvoyReleaseVersion
		out.EnvoyDocsVersion = idx.EnvoyDocsVersion
		for k, v := range idx.Sources {
			out.Sources[k] = v
		}
		for k, v := range idx.Messages {
			out.Messages[k] = v
		}
		for k, v := range idx.Enums {
			out.Enums[k] = v
		}
	}
	if overlay != nil {
		if overlay.EnvoyVersion != "" {
			out.EnvoyVersion = overlay.EnvoyVersion
		}
		if overlay.EnvoyReleaseVersion != "" {
			out.EnvoyReleaseVersion = overlay.EnvoyReleaseVersion
		}
		if overlay.EnvoyDocsVersion != "" {
			out.EnvoyDocsVersion = overlay.EnvoyDocsVersion
		}
		for k, v := range overlay.Sources {
			out.Sources[k] = v
		}
		for k, v := range overlay.Messages {
			out.Messages[k] = v
		}
		for k, v := range overlay.Enums {
			out.Enums[k] = v
		}
	}
	return out
}

// Subset returns a pruned, self-contained DocIndex containing only the
// requested root messages and enums plus:
//   - all enums referenced by included messages' fields
//   - field target messages up to msgDepth hops (0 = roots only, 1 = roots + direct field types)
//
// Returned MessageDoc/EnumDoc pointers are shared read-only with idx.
func (idx *DocIndex) Subset(rootMessages []string, rootEnums []string, msgDepth int) *DocIndex {
	out := &DocIndex{
		SchemaVersion: SchemaVersion,
		Messages:      make(map[string]*MessageDoc),
		Enums:         make(map[string]*EnumDoc),
	}
	if idx == nil {
		return out
	}
	out.EnvoyVersion = idx.EnvoyVersion
	out.EnvoyReleaseVersion = idx.EnvoyReleaseVersion
	out.EnvoyDocsVersion = idx.EnvoyDocsVersion

	type queueItem struct {
		name  string
		depth int
	}
	visitedMsg := make(map[string]bool)
	queue := make([]queueItem, 0, len(rootMessages))

	addMsg := func(raw string, depth int) {
		name := normalizeFullName(raw)
		if name == "" || visitedMsg[name] {
			return
		}
		if _, ok := idx.Messages[name]; !ok {
			return
		}
		visitedMsg[name] = true
		queue = append(queue, queueItem{name: name, depth: depth})
	}

	addEnum := func(raw string) {
		name := normalizeFullName(raw)
		if name == "" {
			return
		}
		if ed, ok := idx.Enums[name]; ok {
			out.Enums[name] = ed
		}
	}

	for _, m := range rootMessages {
		addMsg(m, 0)
	}
	for _, e := range rootEnums {
		addEnum(e)
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		md := idx.Messages[cur.name]
		if md == nil {
			continue
		}
		out.Messages[cur.name] = md

		// Sort field names for deterministic traversal order.
		fnames := make([]string, 0, len(md.Fields))
		for fn := range md.Fields {
			fnames = append(fnames, fn)
		}
		sort.Strings(fnames)

		for _, fn := range fnames {
			fd := md.Fields[fn]
			if fd == nil || fd.TypeRef == "" {
				continue
			}
			// Always include directly referenced enums (small & essential for enum values).
			if _, isEnum := idx.Enums[fd.TypeRef]; isEnum {
				addEnum(fd.TypeRef)
				continue
			}
			if cur.depth < msgDepth {
				addMsg(fd.TypeRef, cur.depth+1)
			}
		}
	}

	return out
}

func normalizeFullName(s string) string {
	s = strings.TrimSpace(s)
	if slash := strings.LastIndexByte(s, '/'); slash >= 0 {
		s = s[slash+1:]
	}
	return strings.TrimPrefix(s, ".")
}
