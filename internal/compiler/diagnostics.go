package compiler

import (
	"fmt"
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
)

// Component 3 diagnostic codes (strictly within the 3000-3999 namespace).
const (
	CodeDupBootstrap       = "E3001"
	CodeDupResource        = "E3002"
	CodeUnsupportedAPI     = "E3003"
	CodeFormatIncompatible = "E3004"
	CodeUnknownConstruct   = "E3005"
	CodeTypeMismatch       = "E3006"
	CodeRangeOverflow      = "E3007"
	CodeRawCollision       = "E3008"
	CodeUnknownRawField    = "E3009"
	CodeUnregisteredType   = "E3010"
	CodeInvalidWirePayload = "E3011"
	CodeAnyRawWireEncode   = "E3012"
	CodeUnsupportedFormat  = "E3013"
	CodeValidationFailed   = "E3014"
	CodeEncodeFailed       = "E3015"
	CodeOneofConflict      = "E3016"
	CodeMissingRequired    = "E3017"
	CodeInvalidTypeAlias   = "E3018"
	CodeInvalidLet         = "E3019"

	CodeWarnUnresolvedRef     = "W3001"
	CodeWarnDuplicateOrOrder  = "W3002"
	CodeWarnDeprecatedField   = "W3003"
	CodeWarnUnknownRawOmitted = "W3004"
	CodeWarnBootstrapIgnored  = "W3005"
	CodeWarnUnusedTypeAlias   = "W3006"
	CodeWarnUnusedLet         = "W3007"

	CodeInfoDynamicPGVSkip = "I3001"
	CodeInfoAnyRegistered  = "I3002"
	CodeInfoDynamicCDS     = "I3003"
)

type diagCollector struct {
	diags []diag.Diagnostic
}

func (c *diagCollector) add(d diag.Diagnostic) {
	c.diags = append(c.diags, d)
}

func (c *diagCollector) errf(code string, span diag.Span, protoPath, hint, format string, args ...any) {
	c.diags = append(c.diags, diag.Diagnostic{
		Code:      code,
		Severity:  diag.SeverityError,
		Message:   fmt.Sprintf(format, args...),
		Span:      span,
		Hint:      hint,
		ProtoPath: protoPath,
	})
}

func (c *diagCollector) warnf(code string, span diag.Span, protoPath, hint, format string, args ...any) {
	c.diags = append(c.diags, diag.Diagnostic{
		Code:      code,
		Severity:  diag.SeverityWarning,
		Message:   fmt.Sprintf(format, args...),
		Span:      span,
		Hint:      hint,
		ProtoPath: protoPath,
	})
}

func (c *diagCollector) infof(code string, span diag.Span, protoPath, hint, format string, args ...any) {
	c.diags = append(c.diags, diag.Diagnostic{
		Code:      code,
		Severity:  diag.SeverityInfo,
		Message:   fmt.Sprintf(format, args...),
		Span:      span,
		Hint:      hint,
		ProtoPath: protoPath,
	})
}

func (c *diagCollector) hasErrors() bool {
	return diag.HasErrors(c.diags)
}

// promoteStrict promotes all SeverityWarning diagnostics to SeverityError.
// SeverityInfo diagnostics (I3001-I3003) are never promoted.
func (c *diagCollector) promoteStrict() {
	for i := range c.diags {
		if c.diags[i].Severity == diag.SeverityWarning {
			c.diags[i].Severity = diag.SeverityError
		}
	}
}

func (c *diagCollector) sorted() []diag.Diagnostic {
	if len(c.diags) == 0 {
		return nil
	}
	out := make([]diag.Diagnostic, len(c.diags))
	copy(out, c.diags)
	diag.Sort(out)
	return out
}

func formatSpanLocation(s diag.Span) string {
	if s.IsZero() {
		return "<unknown>"
	}
	file := s.File
	if file == "" {
		file = "<input>"
	}
	if s.Start.Line > 0 {
		return fmt.Sprintf("%s:%d:%d", file, s.Start.Line, s.Start.Column)
	}
	return file
}

// suggestSimilar returns sorted candidate names within Levenshtein distance <= maxDist.
func suggestSimilar(target string, candidates []string, maxDist int) []string {
	if target == "" || len(candidates) == 0 {
		return nil
	}
	lowerTarget := strings.ToLower(target)
	type scored struct {
		name string
		dist int
	}
	var matches []scored
	seen := make(map[string]bool, len(candidates))
	for _, cand := range candidates {
		if cand == "" || seen[cand] {
			continue
		}
		seen[cand] = true
		d := levenshtein(lowerTarget, strings.ToLower(cand))
		if d <= maxDist {
			matches = append(matches, scored{name: cand, dist: d})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].dist != matches[j].dist {
			return matches[i].dist < matches[j].dist
		}
		return matches[i].name < matches[j].name
	})
	out := make([]string, 0, min(len(matches), 3))
	for i := 0; i < len(matches) && i < 3; i++ {
		out = append(out, matches[i].name)
	}
	return out
}

func levenshtein(a, b string) int {
	ar := []rune(a)
	br := []rune(b)
	la, lb := len(ar), len(br)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			best := del
			if ins < best {
				best = ins
			}
			if sub < best {
				best = sub
			}
			curr[j] = best
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}
