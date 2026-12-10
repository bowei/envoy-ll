package compiler

import (
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// provenanceTable maps canonical snake_case Envoy xDS proto paths
// (e.g., "static_resources.clusters[0].connect_timeout") to originating ELL spans.
type provenanceTable struct {
	entries map[string]diag.Span
}

func newprovenanceTable() *provenanceTable {
	return &provenanceTable{
		entries: make(map[string]diag.Span, 64),
	}
}

// Record stores a non-zero source span for protoPath.
func (pt *provenanceTable) Record(protoPath string, span diag.Span) {
	if pt == nil || span.IsZero() {
		return
	}
	pt.entries[protoPath] = span
}

// Lookup finds the exact diag.Span for protoPath, or falls back to the longest
// ancestor prefix (stripping trailing ".field" or "[...]" segments) until an
// enclosing ELL block span is found.
func (pt *provenanceTable) Lookup(protoPath string) diag.Span {
	if pt == nil {
		return diag.Span{}
	}
	cur := protoPath
	for {
		if sp, ok := pt.entries[cur]; ok && !sp.IsZero() {
			return sp
		}
		if cur == "" {
			return diag.Span{}
		}
		next := stripLastProtoSegment(cur)
		if next == cur {
			return diag.Span{}
		}
		cur = next
	}
}

// stripLastProtoSegment removes the final "[...]" index/map-key suffix or
// ".field" segment from a canonical proto path, respecting JSON-quoted map keys.
func stripLastProtoSegment(path string) string {
	if path == "" {
		return ""
	}
	if path[len(path)-1] == ']' {
		// Find matching '[' while skipping quoted strings backwards.
		inQuotes := false
		for i := len(path) - 2; i >= 0; i-- {
			c := path[i]
			if c == '"' {
				// Count preceding backslashes to see if quote is escaped.
				bs := 0
				for j := i - 1; j >= 0 && path[j] == '\\'; j-- {
					bs++
				}
				if bs%2 == 0 {
					inQuotes = !inQuotes
				}
				continue
			}
			if !inQuotes && c == '[' {
				return path[:i]
			}
		}
	}
	// Otherwise strip trailing ".field" outside brackets/quotes.
	inQuotes := false
	bracketDepth := 0
	for i := len(path) - 1; i >= 0; i-- {
		c := path[i]
		if c == '"' {
			bs := 0
			for j := i - 1; j >= 0 && path[j] == '\\'; j-- {
				bs++
			}
			if bs%2 == 0 {
				inQuotes = !inQuotes
			}
			continue
		}
		if inQuotes {
			continue
		}
		switch c {
		case ']':
			bracketDepth++
		case '[':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '.':
			if bracketDepth == 0 {
				return path[:i]
			}
		}
	}
	return ""
}

func joinProtoPath(prefix, field string) string {
	return schema.JoinProtoField(prefix, field)
}

func joinProtoIndex(prefix string, idx int) string {
	return schema.JoinProtoIndex(prefix, idx)
}

func joinProtoMapKey(prefix string, keyKind protoreflect.Kind, rawKey string) string {
	return schema.JoinProtoMapKey(prefix, keyKind, rawKey)
}

func normalizeTypeURLPreservingDomain(raw string) string {
	return schema.NormalizeTypeURLPreservingDomain(raw)
}

func extractProtoFullName(nameOrURL string) string {
	return schema.ExtractFullName(nameOrURL)
}
