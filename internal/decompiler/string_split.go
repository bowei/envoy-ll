package decompiler

import "strings"

const (
	// minSplitStringLen is the minimum length (strictly greater than this) before
	// the decompiler attempts to split a long inline string into a parenthesized
	// multi-line ConcatStringExpr.
	minSplitStringLen = 100

	// targetSplitChunkLen is the soft target line length used when greedily
	// packing adjacent short delimiter-separated chunks.
	targetSplitChunkLen = 60
)

// splitDelimiters defines deterministic split priority (highest to lowest).
var splitDelimiters = []byte{';', ',', ' ', '|'}

// splitLongString deterministically splits s into chunks for a parenthesized
// multi-line string literal `("..." "...")` when len(s) > 100 and a clear split
// delimiter exists (priority: ';', ',', ' ', '|').
//
// Invariant: whenever ok == true, len(chunks) >= 2 and strings.Join(chunks, "") == s.
func splitLongString(s string) ([]string, bool) {
	if len(s) <= minSplitStringLen {
		return nil, false
	}
	// Do not split multi-line strings containing internal newlines (a single
	// trailing '\n' is allowed, as in Envoy access log format strings).
	if strings.Contains(strings.TrimSuffix(s, "\n"), "\n") {
		return nil, false
	}

	maxAllowed := max(minSplitStringLen, (len(s)*3)/4)
	maxRatio := (len(s) * 9) / 10

	for _, delim := range splitDelimiters {
		raw := splitAfterDelimiter(s, delim)
		if len(raw) < 2 {
			continue
		}
		packed := packShortChunks(raw, targetSplitChunkLen)
		if len(packed) < 2 {
			continue
		}
		maxChunk := 0
		for _, ch := range packed {
			if len(ch) > maxChunk {
				maxChunk = len(ch)
			}
		}
		if maxChunk <= maxAllowed && maxChunk <= maxRatio {
			return packed, true
		}
	}
	return nil, false
}

// splitAfterDelimiter splits s immediately after each occurrence of delim,
// keeping the delimiter attached to the end of the left chunk. For ';' and ',',
// a single immediately following space is also kept on the left chunk so the
// next line does not begin with a leading space.
func splitAfterDelimiter(s string, delim byte) []string {
	var chunks []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] != delim {
			continue
		}
		end := i + 1
		if (delim == ';' || delim == ',') && end < len(s) && s[end] == ' ' {
			end++
			i++
		}
		// Never split right before a lone trailing newline; keep it on the chunk.
		if end == len(s)-1 && s[end] == '\n' {
			end = len(s)
			i = len(s)
		}
		chunks = append(chunks, s[start:end])
		start = end
	}
	if start < len(s) {
		chunks = append(chunks, s[start:])
	}
	return chunks
}

// packShortChunks greedily merges adjacent chunks while their combined length
// stays within targetLen, keeping individual chunks intact when a single chunk
// already exceeds targetLen.
func packShortChunks(raw []string, targetLen int) []string {
	if len(raw) <= 1 {
		return raw
	}
	packed := make([]string, 0, len(raw))
	cur := raw[0]
	for _, next := range raw[1:] {
		if len(cur)+len(next) <= targetLen {
			cur += next
		} else {
			packed = append(packed, cur)
			cur = next
		}
	}
	packed = append(packed, cur)
	return packed
}
