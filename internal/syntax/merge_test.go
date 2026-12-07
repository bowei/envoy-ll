package syntax_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/syntax"
)

func TestMergeCommentsGatewayByteForByte(t *testing.T) {
	src := loadGatewayELL(t)
	existingCST, diags := syntax.Parse("gateway.ell", src)
	if len(diags) > 0 {
		t.Fatalf("parse gateway.ell: %v", diags)
	}

	targetCST := buildSynthesizedGatewayCST()
	targetBefore := syntax.Format(targetCST)
	existingBefore := syntax.Format(existingCST)

	merged := syntax.MergeComments(existingCST, targetCST)
	got := syntax.Format(merged)

	want := src
	if !bytes.HasSuffix(want, []byte("\n")) {
		want = append(append([]byte(nil), want...), '\n')
	}
	if !bytes.Equal(got, want) {
		t.Errorf("MergeComments(existing, synthesized) did not reproduce gateway.ell byte-for-byte:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}

	// Must have ZERO unmatched comments.
	for _, tr := range merged.EOFTrivia {
		if tr.Kind == syntax.TriviaComment && tr.Text == syntax.UnmatchedCommentsSentinel {
			t.Errorf("unexpected unmatched comments sentinel in gateway.ell merge: %+v", merged.EOFTrivia)
		}
	}

	// Immutability check: neither existing nor target was mutated.
	if !bytes.Equal(syntax.Format(targetCST), targetBefore) {
		t.Errorf("MergeComments mutated target CST")
	}
	if !bytes.Equal(syntax.Format(existingCST), existingBefore) {
		t.Errorf("MergeComments mutated existing CST")
	}
}

func TestMergeCommentsAllPositionsAndOrphans(t *testing.T) {
	existingSrc := []byte(`# File header line 1
# File header line 2

# Top-level attr comment
envoy_api = "v3" # api inline

# Cluster A leading
cluster "alpha" { # alpha lbrace
  # timeout comment
  connect_timeout = 2s # 2s inline
  # dangling inside alpha
} # alpha rbrace

# Cluster B leading (will be reordered in target)
cluster "beta" {
  connect_timeout = 5s
}

# Deleted cluster comment (should become orphan)
cluster "removed" {
  # Deleted attribute comment (should also become orphan)
  connect_timeout = 1s
}

# Route 0 comment
route {
  # Inline block comments
  typed_per_filter_config = {
    # cors entry comment
    "envoy.filters.http.cors" = typed "envoy.extensions.filters.http.cors.v3.CorsPolicy" {
      # allow_credentials comment
      allow_credentials = true
    },
  }
}

# File footer comment
`)

	targetSrc := []byte(`envoy_api = "v3"

cluster "beta" {
  connect_timeout = 5s
}

cluster "alpha" {
  connect_timeout = 2s
}

cluster "added" {
  connect_timeout = 3s
}

route {
  typed_per_filter_config = {
    "envoy.filters.http.cors" = typed "envoy.extensions.filters.http.cors.v3.CorsPolicy" {
      allow_credentials = true
    },
  }
}
`)

	existingCST, d1 := syntax.Parse("existing.ell", existingSrc)
	if len(d1) > 0 {
		t.Fatalf("parse existing: %v", d1)
	}
	targetCST, d2 := syntax.Parse("target.ell", targetSrc)
	if len(d2) > 0 {
		t.Fatalf("parse target: %v", d2)
	}

	merged1 := syntax.MergeComments(existingCST, targetCST)
	out1 := string(syntax.Format(merged1))

	// Check every expected comment survived in the right place!
	expectedSubstrings := []string{
		"# File header line 1\n# File header line 2\n\n# Top-level attr comment\nenvoy_api = \"v3\" # api inline\n",
		"# Cluster B leading (will be reordered in target)\ncluster \"beta\" {",
		"# Cluster A leading\ncluster \"alpha\" { # alpha lbrace\n  # timeout comment\n  connect_timeout = 2s # 2s inline\n  # dangling inside alpha\n} # alpha rbrace\n",
		"# Route 0 comment\nroute {",
		"# cors entry comment\n    \"envoy.filters.http.cors\" = typed",
		"# allow_credentials comment\n      allow_credentials = true",
		"# File footer comment\n\n# ell:unmatched-comments\n# Deleted cluster comment (should become orphan)\n# Deleted attribute comment (should also become orphan)\n",
	}
	for _, want := range expectedSubstrings {
		if !strings.Contains(out1, want) {
			t.Errorf("merged output missing expected block:\n--- want substring ---\n%s\n--- full output ---\n%s", want, out1)
		}
	}

	// Verify EOFTrivia exposes UnmatchedCommentsSentinel + exactly 2 orphan comments for Component 5 (W5002).
	sentinelSeen := false
	orphanCount := 0
	for _, tr := range merged1.EOFTrivia {
		if tr.Kind != syntax.TriviaComment {
			continue
		}
		if tr.Text == syntax.UnmatchedCommentsSentinel {
			sentinelSeen = true
			continue
		}
		if sentinelSeen {
			orphanCount++
		}
	}
	if !sentinelSeen || orphanCount != 2 {
		t.Errorf("expected sentinel + 2 orphans in EOFTrivia, got sentinel=%v orphans=%d trivia=%+v", sentinelSeen, orphanCount, merged1.EOFTrivia)
	}

	// Repeated merge MUST NOT duplicate the sentinel or any comments!
	reparsed1, d3 := syntax.Parse("merged1.ell", []byte(out1))
	if len(d3) > 0 {
		t.Fatalf("re-parse merged1: %v", d3)
	}
	merged2 := syntax.MergeComments(reparsed1, targetCST)
	out2 := string(syntax.Format(merged2))
	if out1 != out2 {
		t.Errorf("repeated MergeComments not idempotent:\n--- pass1 ---\n%s\n--- pass2 ---\n%s", out1, out2)
	}
	if strings.Count(out2, syntax.UnmatchedCommentsSentinel) != 1 {
		t.Errorf("expected exactly 1 sentinel after repeated merge, got %d", strings.Count(out2, syntax.UnmatchedCommentsSentinel))
	}
}
