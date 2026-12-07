package decompiler

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func TestSplitLongStringHeuristics(t *testing.T) {
	t.Run("threshold_100_vs_101", func(t *testing.T) {
		s100 := strings.Repeat("word ", 20)
		if len(s100) != 100 {
			t.Fatalf("len(s100) = %d, want 100", len(s100))
		}
		if _, ok := splitLongString(s100); ok {
			t.Errorf("100-char string should NOT be split")
		}

		s101 := s100 + "x"
		chunks, ok := splitLongString(s101)
		if !ok {
			t.Fatalf("101-char space-separated string SHOULD be split")
		}
		if got := strings.Join(chunks, ""); got != s101 {
			t.Errorf("lossy split: got %q, want %q", got, s101)
		}
		if len(chunks) < 2 {
			t.Errorf("expected >= 2 chunks, got %d", len(chunks))
		}
	})

	t.Run("priority_semicolon_over_comma_and_space", func(t *testing.T) {
		s := "default-src 'self' https://a.example.com; script-src 'self', 'unsafe-inline'; style-src 'self' https://cdn.example.com; img-src 'self' data:"
		chunks, ok := splitLongString(s)
		if !ok {
			t.Fatalf("expected semicolon split")
		}
		if strings.Join(chunks, "") != s {
			t.Fatalf("lossy split")
		}
		// Every non-final chunk must end with "; " (not split mid-clause on ',' or ' ').
		for i := 0; i < len(chunks)-1; i++ {
			if !strings.HasSuffix(chunks[i], "; ") {
				t.Errorf("chunk %d = %q does not end with '; '", i, chunks[i])
			}
		}
	})

	t.Run("priority_comma_over_space_and_pipe", func(t *testing.T) {
		s := "alpha_key=one|two, beta_key=three four, gamma_key=five six seven, delta_key=eight nine ten, epsilon_key=eleven twelve"
		chunks, ok := splitLongString(s)
		if !ok {
			t.Fatalf("expected comma split")
		}
		if strings.Join(chunks, "") != s {
			t.Fatalf("lossy split")
		}
		for i := 0; i < len(chunks)-1; i++ {
			if !strings.HasSuffix(chunks[i], ", ") {
				t.Errorf("chunk %d = %q does not end with ', '", i, chunks[i])
			}
		}
	})

	t.Run("stray_semicolon_falls_through_to_space", func(t *testing.T) {
		// One semicolon near the very end should NOT hijack splitting; fall through to ' '.
		s := "[egress] authority=%REQ(:AUTHORITY)% peer_san=%DOWNSTREAM_PEER_URI_SAN% peer_serial=%DOWNSTREAM_PEER_SERIAL% protocol=%PROTOCOL% code=%RESPONSE_CODE%;end"
		chunks, ok := splitLongString(s)
		if !ok {
			t.Fatalf("expected fallback to space split")
		}
		if strings.Join(chunks, "") != s {
			t.Fatalf("lossy split")
		}
		if len(chunks) < 3 {
			t.Errorf("expected multiple space-packed chunks, got %q", chunks)
		}
	})

	t.Run("pipe_fallback_when_no_semicolon_comma_space", func(t *testing.T) {
		s := "%DYNAMIC_METADATA(envoy.filters.listener.original_dst:local)%|%REQ(ate-target-actor)%|%DYNAMIC_METADATA(envoy.filters.listener.original_dst:port)%"
		chunks, ok := splitLongString(s)
		if !ok {
			t.Fatalf("expected pipe split for %q", s)
		}
		if strings.Join(chunks, "") != s {
			t.Fatalf("lossy split")
		}
		if len(chunks) != 3 {
			t.Errorf("len(chunks) = %d (%q), want 3", len(chunks), chunks)
		}
	})

	t.Run("packs_short_adjacent_words", func(t *testing.T) {
		s := "the quick brown fox jumps over the lazy dog again and again until this sentence easily exceeds one hundred characters in length"
		chunks, ok := splitLongString(s)
		if !ok {
			t.Fatalf("expected space split")
		}
		if strings.Join(chunks, "") != s {
			t.Fatalf("lossy split")
		}
		// 127 chars packed to <=60 should yield 3 lines, NOT 22 one-word lines.
		if len(chunks) > 4 {
			t.Errorf("short words were not packed: got %d chunks %q", len(chunks), chunks)
		}
	})

	t.Run("no_clear_split_point_stays_unsplit", func(t *testing.T) {
		// Long base64 / token with no delimiter.
		s := strings.Repeat("AbCdEf0123456789+/", 10)
		if _, ok := splitLongString(s); ok {
			t.Errorf("delimiter-free string should stay unsplit")
		}
		// Embedded multi-line string (internal newlines) stays unsplit.
		multiline := strings.Repeat("line with spaces here\n", 8)
		if _, ok := splitLongString(multiline); ok {
			t.Errorf("multi-line string with internal newlines should stay unsplit")
		}
	})
}

func TestDecompileStringSplitControlPlaneFixtures(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	fixtures := []string{
		filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "egress_bootstrap.yaml"),
		filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "ingress_xds_snapshot.yaml"),
	}

	for _, path := range fixtures {
		t.Run(filepath.Base(path), func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}

			opts := DefaultDecompileOptions()
			opts.Registry = reg
			res, diags := Decompile(context.Background(), raw, opts)
			if diag.HasErrors(diags) {
				t.Fatalf("Decompile(%s): %v", path, diags)
			}

			var concatCount int
			syntax.Walk(res.CST, func(n syntax.Node) bool {
				if cs, ok := n.(*syntax.ConcatStringExpr); ok {
					concatCount++
					if len(cs.Parts) < 2 {
						t.Errorf("%s: ConcatStringExpr has %d part(s), want >= 2", filepath.Base(path), len(cs.Parts))
					}
				}
				return true
			})
			if concatCount == 0 {
				t.Fatalf("%s: expected at least one ConcatStringExpr in default decompile", filepath.Base(path))
			}

			// Verify DisableStringSplit: true emits 0 ConcatStringExprs.
			optsNoSplit := DefaultDecompileOptions()
			optsNoSplit.Registry = reg
			optsNoSplit.DisableStringSplit = true
			resNoSplit, diagsNoSplit := Decompile(context.Background(), raw, optsNoSplit)
			if diag.HasErrors(diagsNoSplit) {
				t.Fatalf("Decompile(%s, DisableStringSplit=true): %v", path, diagsNoSplit)
			}
			syntax.Walk(resNoSplit.CST, func(n syntax.Node) bool {
				if _, ok := n.(*syntax.ConcatStringExpr); ok {
					t.Errorf("%s: DisableStringSplit=true emitted unexpected ConcatStringExpr", filepath.Base(path))
				}
				return true
			})

			// Verify determinism.
			res2, _ := Decompile(context.Background(), raw, opts)
			if !bytes.Equal(res.Source, res2.Source) {
				t.Errorf("%s: decompilation with string splitting is not deterministic", filepath.Base(path))
			}
		})
	}
}
