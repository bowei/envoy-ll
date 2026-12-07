package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// =============================================================================
// 1. CLI Help, Flag Parsing, Theme Resolution & Mutual Exclusion
// =============================================================================

func TestDiffCLIHelpAndFlags(t *testing.T) {
	// `ell diff --help` and `ell help diff` both document --html, -o, --theme.
	for _, args := range [][]string{
		{"diff", "--help"},
		{"help", "diff"},
	} {
		code, stdout, stderr := runCLI(args, "", nil)
		if code != ExitOK {
			t.Fatalf("%v: got exit %d, want 0; stderr=%s", args, code, stderr)
		}
		for _, want := range []string{"--html", "-o <path>", "--theme <name>", "--json"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("%v: usage missing %q\nstdout:\n%s", args, want, stdout)
			}
		}
	}

	tmpDir := t.TempDir()
	leftPath := filepath.Join(tmpDir, "left.ell")
	rightPath := filepath.Join(tmpDir, "right.ell")
	if err := os.WriteFile(leftPath, []byte(minimalClusterELL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rightPath, []byte(minimalClusterELL), 0o644); err != nil {
		t.Fatal(err)
	}

	// `--html` and `--json` are mutually exclusive -> E5007, ExitUsage (2).
	t.Run("mutually_exclusive_html_json", func(t *testing.T) {
		outPath := filepath.Join(tmpDir, "should_not_exist.html")
		code, stdout, stderr := runCLI([]string{"diff", "--html", "--json", "-o", outPath, leftPath, rightPath}, "", nil)
		if code != ExitUsage {
			t.Fatalf("got exit %d, want %d; stderr=%s", code, ExitUsage, stderr)
		}
		if !strings.Contains(stderr, CodeMutuallyExclusive) {
			t.Errorf("expected %s in stderr, got:\n%s", CodeMutuallyExclusive, stderr)
		}
		if stdout != "" {
			t.Errorf("expected empty stdout, got %q", stdout)
		}
		if _, err := os.Stat(outPath); !os.IsNotExist(err) {
			t.Errorf("expected -o file not to be created on usage error")
		}
	})

	// Valid themes via --theme flag (interspersed).
	for _, themeName := range viewThemeOrder {
		t.Run("theme_flag_"+themeName, func(t *testing.T) {
			code, stdout, stderr := runCLI([]string{"diff", leftPath, "--html", rightPath, "--theme", themeName}, "", nil)
			if code != ExitOK {
				t.Fatalf("theme %s: got exit %d, want 0; stderr=%s", themeName, code, stderr)
			}
			validateDiffHTMLDocument(t, stdout)
			if !strings.Contains(stdout, `data-theme="`+themeName+`"`) {
				t.Errorf("expected data-theme=%q in HTML", themeName)
			}
			if !strings.Contains(stdout, `<option value="`+themeName+`" selected>`) {
				t.Errorf("expected selected theme option for %q", themeName)
			}
		})
	}

	// $ELL_THEME fallback when --theme omitted, and --theme override of $ELL_THEME.
	t.Run("env_theme_fallback_and_override", func(t *testing.T) {
		code, stdout, stderr := runCLI([]string{"diff", "--html", leftPath, rightPath}, "", func(ioCfg *IO) {
			ioCfg.Env = func(k string) string {
				if k == "ELL_THEME" {
					return "  nord  "
				}
				return ""
			}
		})
		if code != ExitOK {
			t.Fatalf("ELL_THEME fallback: got exit %d, want 0; stderr=%s", code, stderr)
		}
		if !strings.Contains(stdout, `data-theme="nord"`) {
			t.Errorf("expected data-theme=\"nord\" from ELL_THEME")
		}

		// Explicit --theme overrides $ELL_THEME.
		code, stdout, stderr = runCLI([]string{"diff", "--html", "--theme", "monokai", leftPath, rightPath}, "", func(ioCfg *IO) {
			ioCfg.Env = func(k string) string {
				if k == "ELL_THEME" {
					return "nord"
				}
				return ""
			}
		})
		if code != ExitOK {
			t.Fatalf("theme override: got exit %d, want 0; stderr=%s", code, stderr)
		}
		if !strings.Contains(stdout, `data-theme="monokai"`) {
			t.Errorf("expected explicit --theme monokai to override ELL_THEME")
		}
	})

	// Unknown theme fails with ExitUsage (2) both with and without --html, listing viewThemeOrder.
	t.Run("invalid_theme", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args []string
			env  string
		}{
			{
				name: "flag_with_html",
				args: []string{"diff", "--html", "--theme", "bogus", leftPath, rightPath},
			},
			{
				name: "flag_without_html",
				args: []string{"diff", "--theme", "bogus", leftPath, rightPath},
			},
			{
				name: "env_with_html",
				args: []string{"diff", "--html", leftPath, rightPath},
				env:  "bogus",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var custom func(*IO)
				if tc.env != "" {
					envVal := tc.env
					custom = func(ioCfg *IO) {
						ioCfg.Env = func(k string) string {
							if k == "ELL_THEME" {
								return envVal
							}
							return ""
						}
					}
				}
				code, stdout, stderr := runCLI(tc.args, "", custom)
				if code != ExitUsage {
					t.Fatalf("%s: got exit %d, want %d; stderr=%s", tc.name, code, ExitUsage, stderr)
				}
				if stdout != "" {
					t.Errorf("%s: expected empty stdout, got %q", tc.name, stdout)
				}
				if !strings.Contains(stderr, CodeUsage) {
					t.Errorf("%s: expected %s in stderr, got:\n%s", tc.name, CodeUsage, stderr)
				}
				for _, th := range viewThemeOrder {
					if !strings.Contains(stderr, th) {
						t.Errorf("%s: expected theme %q listed in stderr hint:\n%s", tc.name, th, stderr)
					}
				}
			})
		}

		// Invalid $ELL_THEME does NOT fail non-HTML diff when --theme is not provided.
		code, stdout, stderr := runCLI([]string{"diff", leftPath, rightPath}, "", func(ioCfg *IO) {
			ioCfg.Env = func(k string) string {
				if k == "ELL_THEME" {
					return "bogus"
				}
				return ""
			}
		})
		if code != ExitOK || stdout != "" || stderr != "" {
			t.Fatalf("non-HTML diff with invalid ELL_THEME: got code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

// =============================================================================
// 2. Output Atomic Writes (-o), Exit Codes & Preservation of Text / JSON Modes
// =============================================================================

func TestDiffCLIOutputAndExitCodes(t *testing.T) {
	tmpDir := t.TempDir()
	leftPath := filepath.Join(tmpDir, "a.ell")
	rightSamePath := filepath.Join(tmpDir, "b_same.ell")
	rightDiffPath := filepath.Join(tmpDir, "b_diff.ell")
	brokenPath := filepath.Join(tmpDir, "broken.ell")

	diffELL := strings.Replace(minimalClusterELL, "connect_timeout = 2s", "connect_timeout = 9s", 1)
	if err := os.WriteFile(leftPath, []byte(minimalClusterELL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rightSamePath, []byte(minimalClusterELL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rightDiffPath, []byte(diffELL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brokenPath, []byte(`cluster "bad" { connect_timeout = `), 0o644); err != nil {
		t.Fatal(err)
	}

	// HTML equivalent -> exit 0, complete valid HTML written to -o, stdout empty.
	t.Run("html_equiv_exit0_atomic_out", func(t *testing.T) {
		outHTML := filepath.Join(tmpDir, "equiv.html")
		code, stdout, stderr := runCLI([]string{"diff", "--html", "-o", outHTML, leftPath, rightSamePath}, "", nil)
		if code != ExitOK {
			t.Fatalf("got exit %d, want 0; stderr=%s", code, stderr)
		}
		if stdout != "" {
			t.Errorf("expected empty stdout when -o is set, got %d bytes", len(stdout))
		}
		raw, err := os.ReadFile(outHTML)
		if err != nil {
			t.Fatalf("failed reading %s: %v", outHTML, err)
		}
		htmlStr := string(raw)
		validateDiffHTMLDocument(t, htmlStr)
		if !strings.Contains(htmlStr, "Equivalent · 0 changes") {
			t.Errorf("expected Equivalent status badge in HTML")
		}
		if !strings.Contains(htmlStr, `data-has-changes="false"`) {
			t.Errorf("expected data-has-changes=\"false\"")
		}
	})

	// HTML mismatch -> exit 3, STILL writes complete valid HTML to -o, stdout empty.
	t.Run("html_mismatch_exit3_atomic_out", func(t *testing.T) {
		outHTML := filepath.Join(tmpDir, "diff.html")
		code, stdout, stderr := runCLI([]string{"diff", "--html", "-o", outHTML, leftPath, rightDiffPath}, "", nil)
		if code != ExitMismatch {
			t.Fatalf("got exit %d, want %d; stderr=%s", code, ExitMismatch, stderr)
		}
		if stdout != "" {
			t.Errorf("expected empty stdout when -o is set, got %d bytes", len(stdout))
		}
		raw, err := os.ReadFile(outHTML)
		if err != nil {
			t.Fatalf("failed reading %s: %v", outHTML, err)
		}
		htmlStr := string(raw)
		validateDiffHTMLDocument(t, htmlStr)
		if !strings.Contains(htmlStr, `data-has-changes="true"`) {
			t.Errorf("expected data-has-changes=\"true\"")
		}
		if !strings.Contains(htmlStr, "diff-line-removed") || !strings.Contains(htmlStr, "diff-line-added") {
			t.Errorf("expected removed and added diff lines in HTML")
		}
	})

	// Parse error -> exit 1, MUST NOT write -o file.
	t.Run("parse_error_exit1_no_output_file", func(t *testing.T) {
		outHTML := filepath.Join(tmpDir, "err.html")
		code, stdout, stderr := runCLI([]string{"diff", "--html", "-o", outHTML, leftPath, brokenPath}, "", nil)
		if code != ExitError {
			t.Fatalf("got exit %d, want %d; stderr=%s", code, ExitError, stderr)
		}
		if stdout != "" {
			t.Errorf("expected empty stdout on parse error")
		}
		if _, err := os.Stat(outHTML); !os.IsNotExist(err) {
			t.Errorf("expected -o file NOT to be written on parse error")
		}
	})

	// Writing -o to a directory -> exit 2 (CodeLocalIO).
	t.Run("output_write_error_exit2", func(t *testing.T) {
		code, _, stderr := runCLI([]string{"diff", "--html", "-o", tmpDir, leftPath, rightDiffPath}, "", nil)
		if code != ExitUsage || !strings.Contains(stderr, CodeLocalIO) {
			t.Fatalf("got exit %d stderr=%q, want exit %d with %s", code, stderr, ExitUsage, CodeLocalIO)
		}
	})

	// Text mode: preserve stdout byte-for-byte; support -o including 0-byte file on equivalent.
	t.Run("text_mode_preserved_and_out_file", func(t *testing.T) {
		// Equivalent without -o -> empty stdout, exit 0.
		code, stdout, stderr := runCLI([]string{"diff", leftPath, rightSamePath}, "", nil)
		if code != ExitOK || stdout != "" || stderr != "" {
			t.Fatalf("equiv text stdout: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}

		// Equivalent with -o -> 0-byte file, empty stdout, exit 0.
		outEquivTxt := filepath.Join(tmpDir, "equiv.txt")
		code, stdout, stderr = runCLI([]string{"diff", "-o", outEquivTxt, leftPath, rightSamePath}, "", nil)
		if code != ExitOK || stdout != "" || stderr != "" {
			t.Fatalf("equiv text -o: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		raw, err := os.ReadFile(outEquivTxt)
		if err != nil {
			t.Fatalf("expected 0-byte file %s to exist: %v", outEquivTxt, err)
		}
		if len(raw) != 0 {
			t.Errorf("expected 0-byte file for equivalent text diff, got %d bytes: %q", len(raw), string(raw))
		}

		// Mismatch without -o vs with -o -> identical bytes, exit 3.
		code1, stdout1, stderr1 := runCLI([]string{"diff", leftPath, rightDiffPath}, "", nil)
		if code1 != ExitMismatch || stderr1 != "" || !strings.Contains(stdout1, "connect_timeout") {
			t.Fatalf("mismatch text stdout: code=%d stdout=%q stderr=%q", code1, stdout1, stderr1)
		}
		outDiffTxt := filepath.Join(tmpDir, "diff.txt")
		code2, stdout2, stderr2 := runCLI([]string{"diff", "-o", outDiffTxt, leftPath, rightDiffPath}, "", nil)
		if code2 != ExitMismatch || stdout2 != "" || stderr2 != "" {
			t.Fatalf("mismatch text -o: code=%d stdout=%q stderr=%q", code2, stdout2, stderr2)
		}
		rawDiff, err := os.ReadFile(outDiffTxt)
		if err != nil {
			t.Fatal(err)
		}
		if string(rawDiff) != stdout1 {
			t.Errorf("text -o differs from stdout:\n--- file ---\n%s\n--- stdout ---\n%s", string(rawDiff), stdout1)
		}
	})

	// JSON mode: preserve stdout byte-for-byte; support -o.
	t.Run("json_mode_preserved_and_out_file", func(t *testing.T) {
		code1, stdout1, stderr1 := runCLI([]string{"diff", "--json", leftPath, rightDiffPath}, "", nil)
		if code1 != ExitMismatch || stderr1 != "" {
			t.Fatalf("json stdout: code=%d stderr=%q", code1, stderr1)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(stdout1), &parsed); err != nil {
			t.Fatalf("invalid json stdout: %v", err)
		}

		outDiffJSON := filepath.Join(tmpDir, "diff.json")
		code2, stdout2, stderr2 := runCLI([]string{"diff", "--json", "-o", outDiffJSON, leftPath, rightDiffPath}, "", nil)
		if code2 != ExitMismatch || stdout2 != "" || stderr2 != "" {
			t.Fatalf("json -o: code=%d stdout=%q stderr=%q", code2, stdout2, stderr2)
		}
		rawJSON, err := os.ReadFile(outDiffJSON)
		if err != nil {
			t.Fatal(err)
		}
		if string(rawJSON) != stdout1 {
			t.Errorf("json -o differs from stdout:\n--- file ---\n%s\n--- stdout ---\n%s", string(rawJSON), stdout1)
		}
	})
}

// =============================================================================
// 3. Input Format Combinations (ELL-vs-ELL, Wire-vs-Wire, Mixed, Empty Guard)
// =============================================================================

func TestDiffCLIInputFormatCombinations(t *testing.T) {
	tmpDir := t.TempDir()

	// A. ELL vs ELL: formatting, comment, unit-normalization, and order-only differences -> 0 structural changes & exit 0.
	t.Run("ell_vs_ell_formatting_comment_order_only", func(t *testing.T) {
		leftSrc := `# Left header comment
bootstrap {
  node {
    id = "n1"
    cluster = "edge"
  }
}

cluster "alpha" {
  type = STRICT_DNS
  connect_timeout = 1m
  per_connection_buffer_limit = 64KiB
}

cluster "beta" {
  type = STATIC
  connect_timeout = 1.5s
}
`
		rightSrc := `# Different comment text, whitespace, unit forms, and reordered fields
cluster "alpha" {
  per_connection_buffer_limit = 65536
  connect_timeout             = 60s
  type                        = STRICT_DNS
}

cluster "beta" {
    connect_timeout = 1500ms
    type            = STATIC
}

bootstrap {
  node {
    cluster = "edge"
    id      = ("n" "1")
  }
}
`
		lPath := filepath.Join(tmpDir, "fmt_a.ell")
		rPath := filepath.Join(tmpDir, "fmt_b.ell")
		if err := os.WriteFile(lPath, []byte(leftSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rPath, []byte(rightSrc), 0o644); err != nil {
			t.Fatal(err)
		}

		code, stdout, stderr := runCLI([]string{"diff", "--html", lPath, rPath}, "", nil)
		if code != ExitOK {
			t.Fatalf("got exit %d, want 0; stderr=%s", code, stderr)
		}
		validateDiffHTMLDocument(t, stdout)
		if !strings.Contains(stdout, `data-has-changes="false"`) {
			t.Errorf("expected 0 structural changes for formatting/comment/order/unit-only diff")
		}
		if !strings.Contains(stdout, "Equivalent · 0 changes") {
			t.Errorf("expected Equivalent · 0 changes badge")
		}
		if strings.Contains(stdout, `class="diff-line diff-line-removed"`) || strings.Contains(stdout, `class="diff-line diff-line-added"`) {
			t.Errorf("expected zero removed/added lines for equivalent structural diff")
		}
	})

	// A2. Reordered repeated top-level clusters: 0 structural ELL changes, xDS order differs -> exit 3 & Quadrant 4 status badge.
	t.Run("ell_vs_ell_reordered_clusters_xds_differs_quadrant4", func(t *testing.T) {
		leftSrc := "cluster \"alpha\" {\n  type = STATIC\n  connect_timeout = 1s\n}\ncluster \"beta\" {\n  type = STATIC\n  connect_timeout = 2s\n}\n"
		rightSrc := "cluster \"beta\" {\n  type = STATIC\n  connect_timeout = 2s\n}\ncluster \"alpha\" {\n  type = STATIC\n  connect_timeout = 1s\n}\n"
		lPath := filepath.Join(tmpDir, "order_a.ell")
		rPath := filepath.Join(tmpDir, "order_b.ell")
		if err := os.WriteFile(lPath, []byte(leftSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rPath, []byte(rightSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := runCLI([]string{"diff", "--html", lPath, rPath}, "", nil)
		if code != ExitMismatch {
			t.Fatalf("reordered clusters: got exit %d, want %d; stderr=%s", code, ExitMismatch, stderr)
		}
		validateDiffHTMLDocument(t, stdout)
		if !strings.Contains(stdout, `0 structural changes · xDS differs`) {
			t.Errorf("expected Quadrant 4 status badge '0 structural changes · xDS differs'")
		}
		if strings.Contains(stdout, `Equivalent · 0 changes`) {
			t.Errorf("must never display 'Equivalent · 0 changes' when exiting 3")
		}
	})

	// B. Mixed ELL vs Wire and Wire vs ELL (gateway.ell vs gateway.yaml).
	gwELL := corpusPath(t, filepath.Join("tier_a_edge_cases", "gateway.ell"))
	gwYAML := corpusPath(t, filepath.Join("tier_a_edge_cases", "gateway.yaml"))

	t.Run("mixed_ell_vs_wire_equiv", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			l, r string
		}{
			{"ell_vs_yaml", gwELL, gwYAML},
			{"yaml_vs_ell", gwYAML, gwELL},
		} {
			t.Run(tc.name, func(t *testing.T) {
				code, stdout, stderr := runCLI([]string{"diff", "--html", tc.l, tc.r}, "", nil)
				if code != ExitOK {
					t.Fatalf("%s: got exit %d, want 0; stderr=%s", tc.name, code, stderr)
				}
				validateDiffHTMLDocument(t, stdout)
				if !strings.Contains(stdout, `data-has-changes="false"`) {
					t.Errorf("%s: expected 0 structural changes", tc.name)
				}
				if !strings.Contains(stdout, "Equivalent · 0 changes") {
					t.Errorf("%s: expected Equivalent · 0 changes status", tc.name)
				}
			})
		}
	})

	t.Run("mixed_ell_vs_wire_mutated", func(t *testing.T) {
		origBytes, err := os.ReadFile(gwELL)
		if err != nil {
			t.Fatal(err)
		}
		mutated := strings.Replace(string(origBytes), "max_connections = 0", "max_connections = 42", 1)
		if mutated == string(origBytes) {
			t.Fatal("failed to mutate max_connections in gateway.ell")
		}
		mutPath := filepath.Join(tmpDir, "gateway_mutated.ell")
		if err := os.WriteFile(mutPath, []byte(mutated), 0o644); err != nil {
			t.Fatal(err)
		}

		for _, tc := range []struct {
			name string
			l, r string
		}{
			{"mutated_ell_vs_yaml", mutPath, gwYAML},
			{"yaml_vs_mutated_ell", gwYAML, mutPath},
		} {
			t.Run(tc.name, func(t *testing.T) {
				code, stdout, stderr := runCLI([]string{"diff", "--html", tc.l, tc.r}, "", nil)
				if code != ExitMismatch {
					t.Fatalf("%s: got exit %d, want %d; stderr=%s", tc.name, code, ExitMismatch, stderr)
				}
				validateDiffHTMLDocument(t, stdout)
				if !strings.Contains(stdout, `data-has-changes="true"`) {
					t.Errorf("%s: expected structural changes", tc.name)
				}
				if !strings.Contains(stdout, "max_connections") || !strings.Contains(stdout, "42") {
					t.Errorf("%s: expected mutated max_connections=42 in HTML", tc.name)
				}
				if !strings.Contains(stdout, "diff-line-removed") || !strings.Contains(stdout, "diff-line-added") {
					t.Errorf("%s: expected removed and added lines", tc.name)
				}
			})
		}
	})

	// C. Wire vs Wire (YAML vs YAML, JSON vs JSON) + empty-envelope guard (len(envs) == 0).
	t.Run("wire_vs_wire_and_empty_guard", func(t *testing.T) {
		// Identical wire vs wire.
		code, stdout, stderr := runCLI([]string{"diff", "--html", gwYAML, gwYAML}, "", nil)
		if code != ExitOK {
			t.Fatalf("wire vs wire identical: got exit %d, want 0; stderr=%s", code, stderr)
		}
		validateDiffHTMLDocument(t, stdout)
		if !strings.Contains(stdout, `data-has-changes="false"`) {
			t.Errorf("expected 0 structural changes for identical wire files")
		}

		// Empty resource array [] vs non-empty resource array (must NOT fail with E4001).
		resArr := corpusPath(t, filepath.Join("tier_a_edge_cases", "formats_resource_array.json"))
		emptyArr := filepath.Join(tmpDir, "empty_resources.json")
		if err := os.WriteFile(emptyArr, []byte("[]\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		code, stdout, stderr = runCLI([]string{
			"diff", "--html",
			"--left-format", "resource-json",
			"--right-format", "resource-json",
			emptyArr, resArr,
		}, "", nil)
		if code != ExitMismatch {
			t.Fatalf("empty vs nonempty wire: got exit %d, want %d; stderr=%s", code, ExitMismatch, stderr)
		}
		if strings.Contains(stderr, "E4001") {
			t.Fatalf("unexpected E4001 on empty wire input: %s", stderr)
		}
		validateDiffHTMLDocument(t, stdout)
		if !strings.Contains(stdout, "diff-line-added") {
			t.Errorf("expected added lines when diffing empty vs non-empty wire")
		}

		// Reverse: non-empty vs empty.
		code, stdout, stderr = runCLI([]string{
			"diff", "--html",
			"--left-format", "resource-json",
			"--right-format", "resource-json",
			resArr, emptyArr,
		}, "", nil)
		if code != ExitMismatch {
			t.Fatalf("nonempty vs empty wire: got exit %d, want %d; stderr=%s", code, ExitMismatch, stderr)
		}
		validateDiffHTMLDocument(t, stdout)
		if !strings.Contains(stdout, "diff-line-removed") {
			t.Errorf("expected removed lines when diffing non-empty vs empty wire")
		}
	})
}

// =============================================================================
// 4. Production Corpus Configs (egress_bootstrap, ingress_bootstrap, optional egress-1/2)
// =============================================================================

func TestDiffCLICorpusProductionConfigs(t *testing.T) {
	tmpDir := t.TempDir()

	// Tracked egress_bootstrap.yaml decompiled + mutated.
	t.Run("egress_bootstrap_decompiled_and_mutated", func(t *testing.T) {
		egressYAML := corpusPath(t, filepath.Join("tier_c_control_plane", "egress_bootstrap.yaml"))
		origELL := filepath.Join(tmpDir, "egress_orig.ell")
		code, _, stderr := runCLI([]string{"decompile", egressYAML, "-o", origELL}, "", nil)
		if code != ExitOK {
			t.Fatalf("decompile egress_bootstrap.yaml failed (exit %d): %s", code, stderr)
		}
		origBytes, err := os.ReadFile(origELL)
		if err != nil {
			t.Fatal(err)
		}
		origStr := string(origBytes)
		mutStr := strings.Replace(origStr, "connect_timeout", "connect_timeout", 1)
		// Mutate a numeric timeout and append an extra cluster so there are both modified & added symbols.
		if strings.Contains(origStr, "5s") {
			mutStr = strings.Replace(origStr, "5s", "12s", 1)
		} else {
			mutStr = origStr
		}
		mutStr += `
cluster "added_canary_backend" {
  type = STRICT_DNS
  connect_timeout = 4s
}
`
		mutELL := filepath.Join(tmpDir, "egress_mut.ell")
		if err := os.WriteFile(mutELL, []byte(mutStr), 0o644); err != nil {
			t.Fatal(err)
		}

		// ELL vs ELL on full production egress config.
		code, stdout, stderr := runCLI([]string{"diff", "--html", origELL, mutELL}, "", nil)
		if code != ExitMismatch {
			t.Fatalf("egress diff: got exit %d, want %d; stderr=%s", code, ExitMismatch, stderr)
		}
		stats := validateDiffHTMLDocument(t, stdout)
		if len(stats.backrefsJSON) == 0 {
			t.Errorf("expected backrefs in production egress HTML diff")
		}
		if !strings.Contains(stdout, "added_canary_backend") || !strings.Contains(stdout, "diff-badge-add") {
			t.Errorf("expected added_canary_backend with outline add badge")
		}
		runNodeDOMVerifier(t, "smoke", stdout)
	})

	// Tracked ingress_bootstrap.yaml wire vs wire (identical and mutated).
	t.Run("ingress_bootstrap_wire", func(t *testing.T) {
		ingressYAML := corpusPath(t, filepath.Join("tier_c_control_plane", "ingress_bootstrap.yaml"))
		code, stdout, stderr := runCLI([]string{"diff", "--html", ingressYAML, ingressYAML}, "", nil)
		if code != ExitOK {
			t.Fatalf("ingress identical: got exit %d, want 0; stderr=%s", code, stderr)
		}
		validateDiffHTMLDocument(t, stdout)
		if !strings.Contains(stdout, "Equivalent · 0 changes") {
			t.Errorf("expected Equivalent · 0 changes on identical ingress_bootstrap.yaml")
		}

		raw, err := os.ReadFile(ingressYAML)
		if err != nil {
			t.Fatal(err)
		}
		mutYAML := filepath.Join(tmpDir, "ingress_mut.yaml")
		mutated := strings.Replace(string(raw), "port_value:", "port_value: # mutated", 1)
		if strings.Contains(string(raw), "10000") {
			mutated = strings.Replace(string(raw), "10000", "10443", 1)
		} else if strings.Contains(string(raw), "8080") {
			mutated = strings.Replace(string(raw), "8080", "8443", 1)
		} else if strings.Contains(string(raw), "0.25s") {
			mutated = strings.Replace(string(raw), "0.25s", "1s", 1)
		} else {
			mutated = strings.Replace(string(raw), "connect_timeout: 5s", "connect_timeout: 9s", 1)
		}
		if err := os.WriteFile(mutYAML, []byte(mutated), 0o644); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr = runCLI([]string{"diff", "--html", ingressYAML, mutYAML}, "", nil)
		if code != ExitOK && code != ExitMismatch {
			t.Fatalf("ingress mutated: unexpected exit %d; stderr=%s", code, stderr)
		}
		validateDiffHTMLDocument(t, stdout)
	})

	// Optional local egress-1.ell vs egress-2.ell (guarded with os.Stat + t.Skip when absent).
	t.Run("optional_local_egress_1_vs_2", func(t *testing.T) {
		e1 := filepath.Join("..", "..", "egress-1.ell")
		e2 := filepath.Join("..", "..", "egress-2.ell")
		if _, err := os.Stat(e1); err != nil {
			t.Skip("local egress-1.ell absent; skipping optional fixture test")
		}
		if _, err := os.Stat(e2); err != nil {
			t.Skip("local egress-2.ell absent; skipping optional fixture test")
		}

		code, stdout, stderr := runCLI([]string{"diff", "--html", e1, e2}, "", nil)
		if code != ExitMismatch && code != ExitOK {
			t.Fatalf("egress-1 vs egress-2: got exit %d; stderr=%s", code, stderr)
		}
		stats := validateDiffHTMLDocument(t, stdout)
		if len(stats.backrefsJSON) == 0 {
			t.Errorf("expected backrefs in egress-1 vs egress-2 HTML diff")
		}
		if !strings.Contains(stdout, "diff-line-removed") && !strings.Contains(stdout, "diff-line-added") {
			t.Errorf("expected structural diff lines in egress-1 vs egress-2")
		}
		runNodeDOMVerifier(t, "smoke", stdout)
	})
}

// =============================================================================
// 5. Rich Synthetic Pair: All Reference Types, Cross-Side Combos, XSS & HTML Integrity
// =============================================================================

func richSyntheticDiffPair() (string, string) {
	left := `%type_alias {
  core   = "envoy.config.core.v3"
  pb     = "google.protobuf"
  buffer = "envoy.extensions.filters.http.buffer.v3"
}

%let $shared_cb = {
  default { max_connections = 1024 }
}

%let $mod_cb = {
  default { max_connections = 512 }
}

%let $old_timeout = 3s

bootstrap {
  node {
    id = "</script><img src=x onerror=alert(1)>"
    cluster = "edge-a"
  }
}

listener "internal_target" {
  address = "0.0.0.0:9090"
  filter_chain {
    http_connection_manager {
      stat_prefix = "internal_http"
      http_filters { router {} }
    }
  }
}

listener "ingress" {
  address = "0.0.0.0:8080"

  filter_chain "fc_shared" {
    http_connection_manager {
      stat_prefix = "shared_http"
      rds {
        route_config_name = "rc_main"
        config_source {
          ads {}
        }
      }
      http_filters {
        router {}
      }
    }
  }

  filter_chain "fc_removed" {
    tls {
      certificate_sds = sds("sec_removed", typed core.ConfigSource {
        ads {}
      })
    }
    http_connection_manager {
      stat_prefix = "removed_http"
      route_config "rc_inline_old" {
        virtual_host "vh_old" {
          domains = ["old.example.com"]
          route {
            match { prefix = "/" }
            forward { cluster = "clus_removed" }
          }
          route {
            match { prefix = "/drop-shared" }
            forward { cluster = "clus_shared" }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.buffer" typed buffer.Buffer {
          max_request_bytes = 1MiB
        }
        router {}
      }
    }
  }

  filter_chain "fc_main" {
    tls {
      certificate_sds = sds("sec_shared", typed core.ConfigSource {
        ads {}
      })
    }
    http_connection_manager {
      stat_prefix = "main_http"
      route_config "rc_main_inline" {
        virtual_host "vh_main" {
          domains = ["*"]
          route {
            match { prefix = "/shared" }
            forward { cluster = "clus_shared" }
          }
          route {
            match { prefix = "/drop-shared" }
            forward { cluster = "clus_shared" }
          }
          route {
            match { prefix = "/old" }
            forward { cluster = "clus_removed" }
          }
          route {
            match { prefix = "/dangling-removed" }
            forward { cluster = "clus_dangling_removed" }
          }
          route {
            match { prefix = "/dangling-added" }
            forward { cluster = "clus_dangling_added" }
          }
          route {
            match { prefix = "/weighted" }
            forward {
              weighted_clusters {
                cluster "clus_shared" { weight = 50 }
                cluster "clus_modified" { weight = 50 }
              }
            }
          }
        }
      }
      http_filters {
        router {}
      }
    }
  }
}

route_config "rc_main" {
  virtual_host "vh_rds" {
    domains = ["api.example.com"]
    route {
      match { prefix = "/v1" }
      forward { cluster = "clus_shared" }
    }
  }
}

cluster "clus_shared" {
  type = EDS
  connect_timeout = 5s
  circuit_breakers $shared_cb
  raw {
    metadata = {
      typed_filter_metadata = {
        fc_link = typed pb.StringValue {
          value = "fc_shared"
        }
      }
    }
  }
}

cluster "clus_modified" {
  type = STATIC
  connect_timeout = 2s
  circuit_breakers $mod_cb
  raw {
    load_assignment = {
      cluster_name = "clus_modified"
      endpoints = [{
        lb_endpoints = [{
          endpoint = {
            address = {
              envoy_internal_address = {
                server_listener_name = "internal_target"
              }
            }
          }
        }]
      }]
    }
  }
}

cluster "clus_removed" {
  type = STATIC
  connect_timeout = $old_timeout
}

cluster "clus_dangling_removed" {
  type = STATIC
  connect_timeout = 1s
}

endpoints "clus_shared" {
  locality {
    endpoint "127.0.0.1:9001" {}
  }
}

secret "sec_shared" {
  tls_certificate {
    certificate_chain = inline("CERT-SHARED")
    private_key       = inline("KEY-SHARED")
  }
}

secret "sec_removed" {
  tls_certificate {
    certificate_chain = inline("CERT-OLD")
    private_key       = inline("KEY-OLD")
  }
}
`

	right := `%type_alias {
  core  = "envoy.config.core.v3"
  pb    = "google.protobuf"
  fault = "envoy.extensions.filters.http.fault.v3"
}

%let $shared_cb = {
  default { max_connections = 1024 }
}

%let $mod_cb = {
  default { max_connections = 2048 }
}

%let $new_timeout = 7s

bootstrap {
  node {
    id = "</script><img src=x onerror=alert(2)>"
    cluster = "edge-b"
  }
}

listener "internal_target" {
  address = "0.0.0.0:9090"
  filter_chain {
    http_connection_manager {
      stat_prefix = "internal_http"
      http_filters { router {} }
    }
  }
}

listener "ingress" {
  address = "0.0.0.0:8080"

  filter_chain "fc_shared" {
    http_connection_manager {
      stat_prefix = "shared_http"
      rds {
        route_config_name = "rc_main"
        config_source {
          ads {}
        }
      }
      http_filters {
        router {}
      }
    }
  }

  filter_chain "fc_added" {
    tls {
      certificate_sds = sds("sec_added", typed core.ConfigSource {
        ads {}
      })
    }
    http_connection_manager {
      stat_prefix = "added_http"
      route_config "rc_inline_new" {
        virtual_host "vh_new" {
          domains = ["new.example.com"]
          route {
            match { prefix = "/" }
            forward { cluster = "clus_added" }
          }
          route {
            match { prefix = "/add-shared" }
            forward { cluster = "clus_shared" }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.fault" typed fault.HTTPFault {}
        router {}
      }
    }
  }

  filter_chain "fc_main" {
    tls {
      certificate_sds = sds("sec_shared", typed core.ConfigSource {
        ads {}
      })
    }
    http_connection_manager {
      stat_prefix = "main_http"
      route_config "rc_main_inline" {
        virtual_host "vh_main" {
          domains = ["*"]
          route {
            match { prefix = "/shared" }
            forward { cluster = "clus_shared" }
          }
          route {
            match { prefix = "/add-shared" }
            forward { cluster = "clus_shared" }
          }
          route {
            match { prefix = "/new" }
            forward { cluster = "clus_added" }
          }
          route {
            match { prefix = "/dangling-removed" }
            forward { cluster = "clus_dangling_removed" }
          }
          route {
            match { prefix = "/dangling-added" }
            forward { cluster = "clus_dangling_added" }
          }
          route {
            match { prefix = "/weighted" }
            forward {
              weighted_clusters {
                cluster "clus_shared" { weight = 70 }
                cluster "clus_modified" { weight = 30 }
              }
            }
          }
        }
      }
      http_filters {
        router {}
      }
    }
  }
}

route_config "rc_main" {
  virtual_host "vh_rds" {
    domains = ["api.example.com"]
    route {
      match { prefix = "/v1" }
      forward { cluster = "clus_shared" }
    }
  }
}

cluster "clus_shared" {
  type = EDS
  connect_timeout = 5s
  circuit_breakers $shared_cb
  raw {
    metadata = {
      typed_filter_metadata = {
        fc_link = typed pb.StringValue {
          value = "fc_shared"
        }
      }
    }
  }
}

cluster "clus_modified" {
  type = STATIC
  connect_timeout = 6s
  circuit_breakers $mod_cb
  raw {
    load_assignment = {
      cluster_name = "clus_modified"
      endpoints = [{
        lb_endpoints = [{
          endpoint = {
            address = {
              envoy_internal_address = {
                server_listener_name = "internal_target"
              }
            }
          }
        }]
      }]
    }
  }
}

cluster "clus_added" {
  type = STATIC
  connect_timeout = $new_timeout
}

cluster "clus_dangling_added" {
  type = STATIC
  connect_timeout = 1s
}

endpoints "clus_shared" {
  locality {
    endpoint "127.0.0.1:9001" {}
  }
}

secret "sec_shared" {
  tls_certificate {
    certificate_chain = inline("CERT-SHARED")
    private_key       = inline("KEY-SHARED")
  }
}

secret "sec_added" {
  tls_certificate {
    certificate_chain = inline("CERT-NEW")
    private_key       = inline("KEY-NEW")
  }
}
`
	return left, right
}

func TestDiffCLIRichRefsXSSAndHTMLIntegrity(t *testing.T) {
	tmpDir := t.TempDir()
	leftSrc, rightSrc := richSyntheticDiffPair()
	lPath := filepath.Join(tmpDir, "rich_a.ell")
	rPath := filepath.Join(tmpDir, "rich_b.ell")
	if err := os.WriteFile(lPath, []byte(leftSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rPath, []byte(rightSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	code, htmlOut, stderr := runCLI([]string{"diff", "--html", lPath, rPath}, "", nil)
	if code != ExitMismatch {
		t.Fatalf("rich diff: got exit %d, want %d; stderr=%s", code, ExitMismatch, stderr)
	}

	stats := validateDiffHTMLDocument(t, htmlOut)

	// 1. XSS escaping: raw payloads MUST NOT appear unescaped anywhere in HTML.
	for _, forbidden := range []string{
		`</script><img src=x onerror=alert(1)>`,
		`</script><img src=x onerror=alert(2)>`,
		`<img src=x onerror=alert`,
	} {
		if strings.Contains(htmlOut, forbidden) {
			t.Errorf("unescaped XSS payload found in HTML output: %q", forbidden)
		}
	}

	// 2. Red removed and green added CSS variables and row classes.
	for _, want := range []string{
		"--diff-del-bg:",
		"--diff-del-border:",
		"--diff-add-bg:",
		"--diff-add-border:",
		"diff-line-removed",
		"diff-line-added",
		"diff-badge-del",
		"diff-badge-add",
		"diff-badge-mod",
		"outline-delta",
	} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("expected %q in generated HTML", want)
		}
	}

	// 3. Cross-side forward reference diff combinations.
	for _, wantAttr := range []string{
		`data-ref-diff="unchanged" data-target-diff="unchanged"`,
		`data-ref-diff="removed" data-target-diff="removed"`,
		`data-ref-diff="added" data-target-diff="added"`,
		`data-ref-diff="removed" data-target-diff="unchanged"`,
		`data-ref-diff="added" data-target-diff="unchanged"`,
		`data-ref-diff="unchanged" data-target-diff="removed"`,
		`data-ref-diff="unchanged" data-target-diff="added"`,
		`data-ref-diff="unchanged" data-target-diff="modified"`,
	} {
		if !strings.Contains(htmlOut, wantAttr) {
			t.Errorf("expected forward link combination %s in generated HTML", wantAttr)
		}
	}

	// 4. Every symbol kind has working backrefs in #ell-backrefs.
	for _, expectedDefID := range []string{
		"def-alias-core",
		"def-alias-pb",
		"def-alias-buffer",
		"def-alias-fault",
		"def-let-shared_cb",
		"def-let-mod_cb",
		"def-let-old_timeout",
		"def-let-new_timeout",
		"def-listener-internal_target",
		"def-filter_chain-fc_shared",
		"def-route_config-rc_main",
		"def-cluster-clus_shared",
		"def-cluster-clus_modified",
		"def-cluster-clus_removed",
		"def-cluster-clus_added",
		"def-cluster-clus_dangling_removed",
		"def-cluster-clus_dangling_added",
		"def-secret-sec_shared",
		"def-secret-sec_removed",
		"def-secret-sec_added",
	} {
		grp, ok := stats.backrefsJSON[expectedDefID]
		if !ok || len(grp.Refs) == 0 {
			t.Errorf("expected non-empty backrefs for %q in #ell-backrefs", expectedDefID)
		}
	}

	// clus_shared must have unchanged, removed, AND added backrefs (multi-ref button popover).
	sharedGrp := stats.backrefsJSON["def-cluster-clus_shared"]
	seenRefDiffs := map[string]bool{}
	for _, br := range sharedGrp.Refs {
		seenRefDiffs[br.Diff] = true
	}
	for _, wantDiff := range []string{"unchanged", "removed", "added"} {
		if !seenRefDiffs[wantDiff] {
			t.Errorf("expected %q backref on def-cluster-clus_shared, got refs=%+v", wantDiff, sharedGrp.Refs)
		}
	}

	// Both single-backref <a class="backref-badge"> and multi-backref <button class="backref-badge"> present.
	if !strings.Contains(htmlOut, `<a class="backref-badge"`) {
		t.Errorf("expected single-ref <a class=\"backref-badge\">")
	}
	if !strings.Contains(htmlOut, `<button class="backref-badge"`) {
		t.Errorf("expected multi-ref <button class=\"backref-badge\">")
	}
	if !strings.Contains(htmlOut, `data-toggle-refs="def-cluster-clus_shared"`) {
		t.Errorf("expected sidebar backref toggle button for def-cluster-clus_shared")
	}
}

// =============================================================================
// 6. Automated Node.js Interactive DOM/JS Verification Against Actual <script>
// =============================================================================

// nodeDOMVerifierJS parses an actual HTML document generated by `ell diff --html`
// into a lightweight DOM tree, runs the embedded `<script>` via node:vm, and
// exercises every interactive UI behavior end-to-end.
const nodeDOMVerifierJS = `
const fs = require("node:fs");
const vm = require("node:vm");

const mode = process.argv[2]; // "rich" or "equiv"
const htmlPath = process.argv[3];
const html = fs.readFileSync(htmlPath, "utf8");

function assert(cond, msg) {
  if (!cond) {
    throw new Error("ASSERTION FAILED: " + msg);
  }
}

function decodeEntities(s) {
  return s
    .replace(/&quot;/g, '"')
    .replace(/&#34;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&apos;/g, "'")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&amp;/g, "&");
}

const VOID_TAGS = new Set([
  "area","base","br","col","embed","hr","img","input","link","meta","param","source","track","wbr"
]);

class ClassList {
  constructor(el) { this.el = el; }
  _set() {
    const raw = this.el.attrs.get("class") || "";
    const out = new Set();
    for (const p of raw.trim().split(/\s+/)) {
      if (p) out.add(p);
    }
    return out;
  }
  _save(set) {
    this.el.attrs.set("class", Array.from(set).join(" "));
  }
  contains(c) { return this._set().has(c); }
  add(...cs) {
    const s = this._set();
    for (const c of cs) if (c) s.add(c);
    this._save(s);
  }
  remove(...cs) {
    const s = this._set();
    for (const c of cs) s.delete(c);
    this._save(s);
  }
  toggle(c, force) {
    const s = this._set();
    const has = s.has(c);
    const want = (force === undefined) ? !has : !!force;
    if (want) s.add(c); else s.delete(c);
    this._save(s);
    return want;
  }
}

function parseSimpleSelector(part) {
  // Parses tag, #id, .cls1.cls2, [attr], [attr="val"]
  let rest = part.trim();
  const cond = { tag: null, id: null, classes: [], attrs: [] };
  while (rest.length > 0) {
    if (rest[0] === "#") {
      const m = rest.match(/^#([a-zA-Z0-9_-]+)/);
      if (!m) throw new Error("Unsupported selector part: " + part);
      cond.id = m[1];
      rest = rest.slice(m[0].length);
    } else if (rest[0] === ".") {
      const m = rest.match(/^\.([a-zA-Z0-9_-]+)/);
      if (!m) throw new Error("Unsupported selector part: " + part);
      cond.classes.push(m[1]);
      rest = rest.slice(m[0].length);
    } else if (rest[0] === "[") {
      const m = rest.match(/^\[([a-zA-Z0-9_-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/);
      if (!m) throw new Error("Unsupported attr selector: " + part);
      const val = m[2] !== undefined ? m[2] : (m[3] !== undefined ? m[3] : (m[4] !== undefined ? m[4] : null));
      cond.attrs.push({ name: m[1], val });
      rest = rest.slice(m[0].length);
    } else {
      const m = rest.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
      if (!m) throw new Error("Unsupported selector token: " + rest + " in " + part);
      cond.tag = m[1].toLowerCase();
      rest = rest.slice(m[0].length);
    }
  }
  return cond;
}

function matchesSimple(el, cond) {
  if (!el || el.nodeType !== 1) return false;
  if (cond.tag && el.tagName !== cond.tag) return false;
  if (cond.id && el.id !== cond.id) return false;
  for (const c of cond.classes) {
    if (!el.classList.contains(c)) return false;
  }
  for (const a of cond.attrs) {
    if (!el.attrs.has(a.name)) return false;
    if (a.val !== null && el.attrs.get(a.name) !== a.val) return false;
  }
  return true;
}

function tokenizeSelector(sel) {
  // Split into sequence of { combinator: null | " " | ">", simple }
  // Supports optional leading ":scope"
  const tokens = [];
  let i = 0;
  let pendingComb = null;
  let scoped = false;
  const s = sel.trim();
  while (i < s.length) {
    while (i < s.length && /\s/.test(s[i])) i++;
    if (i >= s.length) break;
    if (s[i] === ">") {
      pendingComb = ">";
      i++;
      continue;
    }
    let start = i;
    let inBracket = false;
    let inQuote = null;
    while (i < s.length) {
      const ch = s[i];
      if (inQuote) {
        if (ch === inQuote) inQuote = null;
        i++;
        continue;
      }
      if (ch === '"' || ch === "'") {
        inQuote = ch;
        i++;
        continue;
      }
      if (ch === "[") inBracket = true;
      else if (ch === "]") inBracket = false;
      else if (!inBracket && (/\s/.test(ch) || ch === ">")) break;
      i++;
    }
    const piece = s.slice(start, i);
    if (piece === ":scope") {
      scoped = true;
      pendingComb = " ";
      continue;
    }
    tokens.push({ comb: pendingComb, simple: parseSimpleSelector(piece) });
    pendingComb = " ";
  }
  return { scoped, tokens };
}

function matchesChain(el, parsed, scopeRoot) {
  const { scoped, tokens } = parsed;
  if (tokens.length === 0) return false;
  function matchAt(node, idx) {
    if (!matchesSimple(node, tokens[idx].simple)) return false;
    if (idx === 0) {
      if (!scoped) return true;
      if (tokens[0].comb === ">") return node.parentElement === scopeRoot;
      let p = node.parentElement;
      while (p) {
        if (p === scopeRoot) return true;
        p = p.parentElement;
      }
      return false;
    }
    const comb = tokens[idx].comb;
    if (comb === ">") {
      return node.parentElement ? matchAt(node.parentElement, idx - 1) : false;
    }
    let p = node.parentElement;
    while (p) {
      if (matchAt(p, idx - 1)) return true;
      p = p.parentElement;
    }
    return false;
  }
  return matchAt(el, tokens.length - 1);
}

function splitSelectorList(sel) {
  const parts = [];
  let start = 0;
  let inBracket = false;
  let inQuote = null;
  for (let i = 0; i < sel.length; i++) {
    const ch = sel[i];
    if (inQuote) {
      if (ch === inQuote) inQuote = null;
      continue;
    }
    if (ch === '"' || ch === "'") {
      inQuote = ch;
      continue;
    }
    if (ch === "[") inBracket = true;
    else if (ch === "]") inBracket = false;
    else if (!inBracket && ch === ",") {
      const piece = sel.slice(start, i).trim();
      if (piece) parts.push(piece);
      start = i + 1;
    }
  }
  const tail = sel.slice(start).trim();
  if (tail) parts.push(tail);
  return parts;
}

function parseSelectorList(sel) {
  return splitSelectorList(sel).map(tokenizeSelector);
}

function matchesAnyChain(el, chains, scopeRoot) {
  for (const ch of chains) {
    if (matchesChain(el, ch, scopeRoot)) return true;
  }
  return false;
}

class Element {
  constructor(tag, doc) {
    this.nodeType = 1;
    this.tagName = tag.toLowerCase();
    this.ownerDocument = doc;
    this.attrs = new Map();
    this.children = [];
    this.parentElement = null;
    this.style = { display: "", left: "", top: "" };
    this._text = "";
    this.value = "";
    this.listeners = new Map();
    this.classList = new ClassList(this);
    this.offsetWidth = 320;
    this.offsetHeight = 160;
    this.scrolledCount = 0;
  }
  get id() { return this.attrs.get("id") || ""; }
  set id(v) {
    const old = this.attrs.get("id");
    if (old && this.ownerDocument) this.ownerDocument._byId.delete(old);
    this.attrs.set("id", String(v));
    if (v && this.ownerDocument) this.ownerDocument._byId.set(String(v), this);
  }
  get className() { return this.attrs.get("class") || ""; }
  set className(v) { this.attrs.set("class", String(v)); }
  get href() { return this.attrs.get("href") || ""; }
  set href(v) { this.attrs.set("href", String(v)); }
  get disabled() { return this.attrs.has("disabled"); }
  set disabled(v) {
    if (v) this.attrs.set("disabled", "");
    else this.attrs.delete("disabled");
  }
  get textContent() {
    if (this.children.length === 0) return this._text;
    let out = this._text;
    for (const ch of this.children) out += ch.textContent;
    return out;
  }
  set textContent(v) {
    this.children = [];
    this._text = String(v);
  }
  getAttribute(k) {
    return this.attrs.has(k) ? this.attrs.get(k) : null;
  }
  setAttribute(k, v) {
    if (k === "id") { this.id = v; return; }
    this.attrs.set(k, String(v));
  }
  appendChild(child) {
    child.parentElement = this;
    this.children.push(child);
    if (child.id && this.ownerDocument) this.ownerDocument._byId.set(child.id, child);
    return child;
  }
  contains(other) {
    let cur = other;
    while (cur) {
      if (cur === this) return true;
      cur = cur.parentElement;
    }
    return false;
  }
  matches(sel) {
    const chains = parseSelectorList(sel);
    return matchesAnyChain(this, chains, null);
  }
  closest(sel) {
    const chains = parseSelectorList(sel);
    let cur = this;
    while (cur) {
      if (matchesAnyChain(cur, chains, null)) return cur;
      cur = cur.parentElement;
    }
    return null;
  }
  querySelectorAll(sel) {
    const chains = parseSelectorList(sel);
    const out = [];
    const walk = (node) => {
      for (const ch of node.children) {
        if (matchesAnyChain(ch, chains, this)) out.push(ch);
        walk(ch);
      }
    };
    walk(this);
    return out;
  }
  querySelector(sel) {
    const all = this.querySelectorAll(sel);
    return all.length > 0 ? all[0] : null;
  }
  getBoundingClientRect() {
    return { left: 120, top: 80, right: 200, bottom: 100, width: 80, height: 20 };
  }
  scrollIntoView() {
    this.scrolledCount++;
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }
  dispatchEvent(ev) {
    ev.target = ev.target || this;
    let cur = this;
    while (cur) {
      const fns = cur.listeners.get(ev.type) || [];
      for (const fn of fns) {
        fn.call(cur, ev);
      }
      if (ev._stopped) return;
      cur = cur.parentElement;
    }
    if (this.ownerDocument && !ev._stopped) {
      const dfns = this.ownerDocument.listeners.get(ev.type) || [];
      for (const fn of dfns) fn.call(this.ownerDocument, ev);
    }
  }
  click() {
    this.dispatchEvent(makeEvent("click"));
  }
}

function makeEvent(type, extra) {
  return Object.assign({
    type,
    _stopped: false,
    defaultPrevented: false,
    stopPropagation() { this._stopped = true; },
    preventDefault() { this.defaultPrevented = true; },
  }, extra || {});
}

class Document {
  constructor() {
    this._byId = new Map();
    this.listeners = new Map();
    this.root = new Element("#document", this);
    this.documentElement = null;
  }
  createElement(tag) {
    return new Element(tag, this);
  }
  createTextNode(text) {
    return { nodeType: 3, textContent: String(text), parentElement: null, children: [] };
  }
  getElementById(id) {
    return this._byId.get(id) || null;
  }
  querySelectorAll(sel) {
    return this.root.querySelectorAll(sel);
  }
  querySelector(sel) {
    return this.root.querySelector(sel);
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }
  dispatchEvent(ev) {
    const fns = this.listeners.get(ev.type) || [];
    for (const fn of fns) fn.call(this, ev);
  }
}

// Parse HTML into lightweight DOM and extract inline script.
function parseHTML(src) {
  const doc = new Document();
  const stack = [doc.root];
  let inlineScript = "";
  let pos = 0;

  while (pos < src.length) {
    const lt = src.indexOf("<", pos);
    if (lt < 0) {
      const txt = src.slice(pos);
      if (txt) stack[stack.length - 1]._text += decodeEntities(txt);
      break;
    }
    if (lt > pos) {
      const txt = src.slice(pos, lt);
      stack[stack.length - 1]._text += decodeEntities(txt);
    }
    if (src.startsWith("<!--", lt)) {
      const end = src.indexOf("-->", lt + 4);
      pos = end < 0 ? src.length : end + 3;
      continue;
    }
    if (src.slice(lt, lt + 9).toLowerCase() === "<!doctype") {
      const end = src.indexOf(">", lt);
      pos = end < 0 ? src.length : end + 1;
      continue;
    }
    const gt = src.indexOf(">", lt + 1);
    if (gt < 0) break;
    const rawTag = src.slice(lt + 1, gt);
    pos = gt + 1;

    if (rawTag.startsWith("/")) {
      const closeName = rawTag.slice(1).trim().toLowerCase();
      while (stack.length > 1) {
        const top = stack.pop();
        if (top.tagName === closeName) break;
      }
      continue;
    }

    const selfClose = rawTag.endsWith("/");
    const cleanTag = selfClose ? rawTag.slice(0, -1).trim() : rawTag.trim();
    const spaceIdx = cleanTag.search(/\s/);
    const tagName = (spaceIdx < 0 ? cleanTag : cleanTag.slice(0, spaceIdx)).toLowerCase();
    const attrStr = spaceIdx < 0 ? "" : cleanTag.slice(spaceIdx + 1);

    const el = doc.createElement(tagName);
    const attrRe = /([a-zA-Z0-9_-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?/g;
    let m;
    while ((m = attrRe.exec(attrStr)) !== null) {
      const k = m[1];
      const v = m[2] !== undefined ? decodeEntities(m[2])
              : m[3] !== undefined ? decodeEntities(m[3])
              : m[4] !== undefined ? decodeEntities(m[4])
              : "";
      el.setAttribute(k, v);
    }

    stack[stack.length - 1].appendChild(el);
    if (tagName === "html") doc.documentElement = el;

    if (tagName === "script" || tagName === "style") {
      const closeNeedle = "</" + tagName + ">";
      const closeIdx = src.toLowerCase().indexOf(closeNeedle, pos);
      const body = closeIdx < 0 ? src.slice(pos) : src.slice(pos, closeIdx);
      el._text = body;
      if (tagName === "script" && el.getAttribute("type") !== "application/json") {
        inlineScript += body + "\n";
      }
      pos = closeIdx < 0 ? src.length : closeIdx + closeNeedle.length;
      continue;
    }

    if (!selfClose && !VOID_TAGS.has(tagName)) {
      stack.push(el);
    }
  }

  // Initialize <select> value from selected <option>.
  for (const sel of doc.querySelectorAll("select")) {
    const opt = sel.querySelector("option[selected]") || sel.querySelector("option");
    if (opt) sel.value = opt.getAttribute("value") || opt.textContent;
  }

  return { doc, inlineScript };
}

const { doc, inlineScript } = parseHTML(html);
assert(inlineScript.trim().length > 0, "inline <script> must be present");

const historyLog = [];
const loc = { hash: "" };
const winListeners = new Map();
const win = {
  innerWidth: 1440,
  innerHeight: 900,
  addEventListener(t, fn) {
    if (!winListeners.has(t)) winListeners.set(t, []);
    winListeners.get(t).push(fn);
  },
};
const hist = {
  pushState(state, title, url) {
    historyLog.push({ state, url });
    if (typeof url === "string" && url.startsWith("#")) {
      loc.hash = url;
    }
  },
};

const scheduledTimers = [];
const sandbox = {
  document: doc,
  window: win,
  location: loc,
  history: hist,
  console,
  setTimeout(fn, ms) { scheduledTimers.push({ fn, ms }); return scheduledTimers.length; },
  clearTimeout() {},
};

// Execute the actual embedded script — must run with zero syntax/runtime errors.
vm.runInNewContext(inlineScript, sandbox, { filename: "ell-diff-embedded.js" });

const code = doc.getElementById("ell-code");
const sidebar = doc.getElementById("sidebar");
const btnModeFull = doc.getElementById("btn-mode-full");
const btnModeChanges = doc.getElementById("btn-mode-changes");
const btnPrevChange = doc.getElementById("btn-prev-change");
const btnNextChange = doc.getElementById("btn-next-change");
const btnBack = doc.getElementById("btn-nav-back");
const btnFwd = doc.getElementById("btn-nav-fwd");
const btnOutline = doc.getElementById("btn-outline");
const btnExpandAll = doc.getElementById("btn-expand-all");
const btnCollapseTop = doc.getElementById("btn-collapse-top");
const btnCollapseAll = doc.getElementById("btn-collapse-all");
const btnLineNums = doc.getElementById("btn-line-nums");
const selTheme = doc.getElementById("sel-theme");
const filterInput = doc.getElementById("outline-filter");
const emptyBanner = doc.getElementById("empty-changes-banner");
const popover = doc.getElementById("backref-popover");
const popoverBody = doc.getElementById("backref-popover-body");

assert(code && btnModeFull && btnModeChanges && emptyBanner, "required core DOM elements present");

if (mode === "equiv") {
  assert(code.getAttribute("data-has-changes") === "false", "equiv: data-has-changes must be false");
  assert(btnNextChange.disabled === true, "equiv: btn-next-change must be disabled");
  assert(btnPrevChange.disabled === true, "equiv: btn-prev-change must be disabled");
  assert(emptyBanner.classList.contains("hidden"), "equiv: empty banner hidden initially");
  assert(btnModeFull.getAttribute("aria-pressed") === "true", "equiv: full mode active initially");

  // Toggle to Changes-Only -> reveals #empty-changes-banner and hides all unchanged outline entries/groups.
  btnModeChanges.click();
  assert(code.classList.contains("changes-only"), "equiv: #ell-code gains .changes-only");
  assert(code.getAttribute("data-mode") === "changes", "equiv: data-mode becomes changes");
  assert(btnModeChanges.getAttribute("aria-pressed") === "true", "equiv: btn-mode-changes aria-pressed=true");
  assert(btnModeFull.getAttribute("aria-pressed") === "false", "equiv: btn-mode-full aria-pressed=false");
  assert(!emptyBanner.classList.contains("hidden"), "equiv: #empty-changes-banner revealed in changes-only");
  for (const ent of doc.querySelectorAll("#outline-list .outline-entry")) {
    assert(ent.style.display === "none", "equiv: all unchanged outline entries hidden");
  }
  for (const grp of doc.querySelectorAll("#outline-list .outline-group")) {
    assert(grp.style.display === "none", "equiv: all empty outline groups hidden");
  }

  // Toggle back to Full Context -> hides banner and restores outline.
  btnModeFull.click();
  assert(!code.classList.contains("changes-only"), "equiv: #ell-code removes .changes-only");
  assert(emptyBanner.classList.contains("hidden"), "equiv: #empty-changes-banner re-hidden in full mode");
  for (const ent of doc.querySelectorAll("#outline-list .outline-entry")) {
    assert(ent.style.display === "", "equiv: outline entries restored in full mode");
  }
  for (const grp of doc.querySelectorAll("#outline-list .outline-group")) {
    assert(grp.style.display === "", "equiv: outline groups restored in full mode");
  }
  process.exit(0);
}

if (mode === "smoke") {
  // Generic interactive verification on arbitrary real-world production configs.
  assert(code.getAttribute("data-has-changes") === "true", "smoke: expected changes");
  btnCollapseAll.click();
  btnModeChanges.click();
  assert(code.classList.contains("changes-only"), "smoke: changes-only toggled");
  assert(emptyBanner.classList.contains("hidden"), "smoke: empty banner hidden");
  for (const ent of doc.querySelectorAll("#outline-list .outline-entry[data-diff=\"unchanged\"]")) {
    assert(ent.style.display === "none", "smoke: unchanged outline entries hidden");
  }
  const anyRef = code.querySelector("a.sym-ref[data-target]");
  if (anyRef) {
    const tgt = doc.getElementById(anyRef.getAttribute("data-target"));
    assert(tgt, "smoke: forward ref target exists");
    anyRef.click();
    assert(tgt.classList.contains("jump-flash"), "smoke: forward ref jump flashes target");
    assert(btnBack.disabled === false, "smoke: nav back enabled");
    btnBack.click();
    assert(btnFwd.disabled === false, "smoke: nav fwd enabled");
  }
  const anyMultiBr = code.querySelector("button.backref-badge[data-backrefs-for]");
  if (anyMultiBr) {
    anyMultiBr.click();
    assert(!popover.classList.contains("hidden"), "smoke: backref popover opened");
    const pr = popoverBody.querySelector(".popover-ref");
    assert(pr, "smoke: popover has ref items");
    pr.click();
    assert(popover.classList.contains("hidden"), "smoke: popover closed after jump");
  }
  btnNextChange.click();
  btnModeFull.click();
  assert(!code.classList.contains("changes-only"), "smoke: restored full context");
  process.exit(0);
}

// =============================================================================
// Rich diff mode interactive checks
// =============================================================================
assert(code.getAttribute("data-has-changes") === "true", "rich: data-has-changes must be true");
assert(!code.classList.contains("changes-only"), "rich: starts in full mode");
assert(btnModeFull.getAttribute("aria-pressed") === "true", "rich: full mode pressed initially");
assert(btnModeChanges.getAttribute("aria-pressed") === "false", "rich: changes mode not pressed initially");
assert(btnNextChange.disabled === false, "rich: btn-next-change enabled");
assert(btnPrevChange.disabled === false, "rich: btn-prev-change enabled");
assert(btnBack.disabled === true, "rich: btn-nav-back initially disabled");
assert(btnFwd.disabled === true, "rich: btn-nav-fwd initially disabled");

// 1. Folding: individual fold-btn & fold-pill, plus toolbar collapse/expand controls.
const allFolds = code.querySelectorAll(".fold-wrap");
assert(allFolds.length > 0, "rich: expected collapsible .fold-wrap elements");
const firstFold = allFolds[0];
const firstFoldBtn = firstFold.querySelector(":scope > .fold-head .fold-btn");
const firstFoldPill = firstFold.querySelector(":scope > .fold-head .fold-pill");
assert(firstFoldBtn && firstFoldPill, "rich: fold-btn and fold-pill present");
firstFoldBtn.click();
assert(firstFold.classList.contains("collapsed"), "fold-btn click collapses .fold-wrap");
assert(firstFoldBtn.getAttribute("aria-expanded") === "false", "fold-btn aria-expanded=false");
firstFoldPill.click();
assert(!firstFold.classList.contains("collapsed"), "fold-pill click expands .fold-wrap");
assert(firstFoldBtn.getAttribute("aria-expanded") === "true", "fold-btn aria-expanded=true");

btnCollapseAll.click();
for (const w of allFolds) {
  assert(w.classList.contains("collapsed"), "btn-collapse-all collapses every .fold-wrap");
}
btnExpandAll.click();
for (const w of allFolds) {
  assert(!w.classList.contains("collapsed"), "btn-expand-all expands every .fold-wrap");
}
btnCollapseTop.click();
let sawDepth0 = false, sawDeeper = false;
for (const w of allFolds) {
  if (w.getAttribute("data-depth") === "0") {
    sawDepth0 = true;
    assert(w.classList.contains("collapsed"), "btn-collapse-top collapses depth 0");
  } else {
    sawDeeper = true;
    assert(!w.classList.contains("collapsed"), "btn-collapse-top leaves deeper folds expanded");
  }
}
assert(sawDepth0 && sawDeeper, "rich: expected both depth=0 and deeper folds");

// 2. Changes-Only mode: auto-expands ancestors of change hunks, hides unchanged outline entries & empty groups.
btnCollapseAll.click();
btnModeChanges.click();
assert(code.classList.contains("changes-only"), "btn-mode-changes adds .changes-only");
assert(code.getAttribute("data-mode") === "changes", "data-mode becomes changes");
assert(btnModeChanges.getAttribute("aria-pressed") === "true", "btn-mode-changes aria-pressed=true");
assert(btnModeFull.getAttribute("aria-pressed") === "false", "btn-mode-full aria-pressed=false");
assert(emptyBanner.classList.contains("hidden"), "empty banner stays hidden when changes exist");

// Verify unchanged outline entries are hidden and changed ones stay visible.
let unchangedOutlineCount = 0, changedOutlineCount = 0, hiddenGroupCount = 0;
for (const ent of doc.querySelectorAll("#outline-list .outline-entry")) {
  if (ent.getAttribute("data-diff") === "unchanged") {
    unchangedOutlineCount++;
    assert(ent.style.display === "none", "unchanged outline entry hidden in changes-only");
  } else {
    changedOutlineCount++;
    assert(ent.style.display === "", "changed outline entry visible in changes-only");
  }
}
for (const grp of doc.querySelectorAll("#outline-list .outline-group")) {
  if (grp.style.display === "none") hiddenGroupCount++;
}
assert(unchangedOutlineCount > 0 && changedOutlineCount > 0, "rich: has both unchanged and changed outline entries");
assert(hiddenGroupCount > 0, "rich: empty outline group (e.g. route_config/endpoints) hidden in changes-only");

// Verify ancestors of change hunks were auto-expanded.
const hunks = code.querySelectorAll('[data-change-hunk="true"]');
assert(hunks.length >= 2, "rich: expected multiple change hunks");
for (const h of hunks) {
  let p = h.parentElement;
  while (p) {
    if (p.classList.contains("fold-wrap")) {
      assert(!p.classList.contains("collapsed"), "ancestor fold-wrap of change hunk auto-expanded in changes-only");
    }
    p = p.parentElement;
  }
}

// 3. #outline-filter composes with Changes-Only mode.
filterInput.value = "clus_shared"; // clus_shared is unchanged -> must remain hidden in changes-only!
filterInput.dispatchEvent(makeEvent("input"));
for (const ent of doc.querySelectorAll("#outline-list .outline-entry")) {
  assert(ent.style.display === "none", "filter for unchanged symbol yields 0 visible entries in changes-only");
}
filterInput.value = "clus_added"; // clus_added is added -> must be visible!
filterInput.dispatchEvent(makeEvent("input"));
let visibleAfterFilter = 0;
for (const ent of doc.querySelectorAll("#outline-list .outline-entry")) {
  if (ent.style.display === "") visibleAfterFilter++;
}
assert(visibleAfterFilter === 1, "filter for clus_added in changes-only shows exactly 1 entry, got " + visibleAfterFilter);
filterInput.value = "";
filterInput.dispatchEvent(makeEvent("input"));

// 4. Reveal-on-jump: click a forward link targeting an unchanged hidden def while in Changes-Only mode.
const refToUnchanged = code.querySelector('a.sym-ref[data-target="def-cluster-clus_shared"]');
assert(refToUnchanged, "expected forward link to def-cluster-clus_shared");
const targetDef = doc.getElementById("def-cluster-clus_shared");
assert(targetDef, "expected def-cluster-clus_shared element");
const unchangedAncestor = targetDef.closest(".diff-node.diff-unchanged");
assert(unchangedAncestor, "def-cluster-clus_shared must reside inside .diff-node.diff-unchanged");
// Also collapse its fold-wrap if any to verify expandAncestors on jump.
const targetFold = targetDef.closest(".fold-wrap");
if (targetFold) targetFold.classList.add("collapsed");

refToUnchanged.click();
assert(unchangedAncestor.classList.contains("force-visible"), "jump in changes-only adds .force-visible to hidden unchanged ancestor");
if (targetFold) {
  assert(!targetFold.classList.contains("collapsed"), "jump auto-expands collapsed ancestor fold-wrap");
}
assert(targetDef.classList.contains("jump-flash"), "jump flashes target with .jump-flash");
assert(btnBack.disabled === false, "jump pushes origin to backStack enabling #btn-nav-back");
assert(btnFwd.disabled === true, "#btn-nav-fwd stays disabled after fresh navigation");

// 5. Navigation history back/forward buttons + Alt+ArrowLeft / Alt+ArrowRight.
btnBack.click();
assert(btnFwd.disabled === false, "btn-nav-back enables #btn-nav-fwd");
assert(refToUnchanged.classList.contains("jump-flash"), "btn-nav-back returns to and flashes origin link");
btnFwd.click();
assert(targetDef.classList.contains("jump-flash"), "btn-nav-fwd returns to and flashes target def");

// Keyboard shortcuts Alt+ArrowLeft / Alt+ArrowRight.
doc.dispatchEvent(makeEvent("keydown", { key: "ArrowLeft", altKey: true }));
assert(btnFwd.disabled === false, "Alt+ArrowLeft navigates back");
doc.dispatchEvent(makeEvent("keydown", { key: "ArrowRight", altKey: true }));
assert(targetDef.classList.contains("jump-flash"), "Alt+ArrowRight navigates forward");

// 6. Switch back to Full Context -> clears .force-visible and restores outline entries.
btnModeFull.click();
assert(!code.classList.contains("changes-only"), "btn-mode-full removes .changes-only");
assert(!unchangedAncestor.classList.contains("force-visible"), "btn-mode-full clears .force-visible");
for (const ent of doc.querySelectorAll("#outline-list .outline-entry")) {
  assert(ent.style.display === "", "btn-mode-full restores all outline entries");
}

// 7. Single backref badge (<a class="backref-badge">).
const singleBrLink = code.querySelector("a.backref-badge[data-target]");
assert(singleBrLink, "expected single-ref a.backref-badge");
const singleBrTarget = doc.getElementById(singleBrLink.getAttribute("data-target"));
assert(singleBrTarget, "single-ref target element exists");
singleBrLink.click();
assert(singleBrTarget.classList.contains("jump-flash"), "clicking single backref badge jumps to ref");

// 8. Multi-backref badge (<button class="backref-badge">) -> opens #backref-popover, click .popover-ref navigates & closes.
const multiBrBtn = code.querySelector('button.backref-badge[data-backrefs-for="def-cluster-clus_shared"]');
assert(multiBrBtn, "expected multi-ref button for def-cluster-clus_shared");
assert(popover.classList.contains("hidden"), "popover starts hidden");
multiBrBtn.click();
assert(!popover.classList.contains("hidden"), "clicking multi-ref badge opens popover");
assert(multiBrBtn.getAttribute("aria-expanded") === "true", "multi-ref badge aria-expanded=true");
const popRefs = popoverBody.querySelectorAll(".popover-ref");
assert(popRefs.length >= 3, "clus_shared popover lists all backrefs (>=3), got " + popRefs.length);
assert(popoverBody.querySelector(".br-diff-del") !== null, "popover shows removed ref diff pill");
assert(popoverBody.querySelector(".br-diff-add") !== null, "popover shows added ref diff pill");

const firstPopRef = popRefs[0];
const popTarget = doc.getElementById(firstPopRef.getAttribute("data-target"));
assert(popTarget, "popover ref target exists");
firstPopRef.click();
assert(popover.classList.contains("hidden"), "clicking .popover-ref closes popover");
assert(popTarget.classList.contains("jump-flash"), "clicking .popover-ref jumps to and flashes ref");

// Escape key closes open popover.
multiBrBtn.click();
assert(!popover.classList.contains("hidden"), "re-opened popover");
doc.dispatchEvent(makeEvent("keydown", { key: "Escape" }));
assert(popover.classList.contains("hidden"), "Escape closes popover");

// 9. Sidebar backref toggle (button[data-toggle-refs]) & clicking sidebar .backref-item.
const sideToggle = doc.querySelector('button[data-toggle-refs="def-cluster-clus_shared"]');
assert(sideToggle, "expected sidebar backref toggle button");
const sideList = doc.getElementById("refs-list-def-cluster-clus_shared");
assert(sideList && !sideList.classList.contains("open"), "sidebar backref list starts closed");
sideToggle.click();
assert(sideList.classList.contains("open"), "clicking sidebar toggle opens backref list");
assert(sideToggle.getAttribute("aria-expanded") === "true", "sidebar toggle aria-expanded=true");
const sideLink = sideList.querySelector("a.backref-item[data-target]");
assert(sideLink, "sidebar backref link present");
const sideTarget = doc.getElementById(sideLink.getAttribute("data-target"));
sideLink.click();
assert(sideTarget.classList.contains("jump-flash"), "clicking sidebar backref link jumps to target");

// 10. Line numbers, Outline toggle, Theme selector.
assert(!code.classList.contains("hide-ln"), "line numbers initially visible");
btnLineNums.click();
assert(code.classList.contains("hide-ln"), "btn-line-nums toggles .hide-ln on");
btnLineNums.click();
assert(!code.classList.contains("hide-ln"), "btn-line-nums toggles .hide-ln off");

assert(!sidebar.classList.contains("hidden"), "sidebar initially visible");
btnOutline.click();
assert(sidebar.classList.contains("hidden"), "btn-outline hides sidebar");
btnOutline.click();
assert(!sidebar.classList.contains("hidden"), "btn-outline restores sidebar");

selTheme.value = "nord";
selTheme.dispatchEvent(makeEvent("change"));
assert(doc.documentElement.getAttribute("data-theme") === "nord", "sel-theme updates html[data-theme]");

// 11. Next / Prev change hunk stepping auto-expands collapsed folds and flashes hunks.
btnCollapseAll.click();
btnNextChange.click();
assert(hunks[0].classList.contains("jump-flash"), "first btn-next-change flashes hunk 0");
let anc = hunks[0].parentElement;
while (anc) {
  if (anc.classList.contains("fold-wrap")) {
    assert(!anc.classList.contains("collapsed"), "btn-next-change auto-expands collapsed ancestor fold-wrap");
  }
  anc = anc.parentElement;
}
btnNextChange.click();
assert(hunks[1].classList.contains("jump-flash"), "second btn-next-change flashes hunk 1");
btnPrevChange.click();
assert(hunks[0].classList.contains("jump-flash"), "btn-prev-change returns to hunk 0");

// 12. Proto Docs inspector drawer (open via toolbar, click .has-doc tokens, Only set toggle, history, Escape close).
const docDrawer = doc.getElementById("doc-drawer");
const docDrawerTitle = doc.getElementById("doc-drawer-title");
const docDrawerBody = doc.getElementById("doc-drawer-body");
const btnProtoDocs = doc.getElementById("btn-proto-docs");
const btnDocBack = doc.getElementById("btn-doc-back");
const btnDocIndex = doc.getElementById("btn-doc-index");
const btnDocClose = doc.getElementById("btn-doc-close");
assert(docDrawer && btnProtoDocs && docDrawerBody, "proto docs drawer elements must exist");
assert(docDrawer.classList.contains("hidden"), "doc-drawer starts hidden");

btnProtoDocs.click();
assert(!docDrawer.classList.contains("hidden"), "btn-proto-docs opens doc-drawer");
assert(docDrawerTitle.textContent.indexOf("Docs (") === 0, "initial proto docs view shows Docs index, got: " + docDrawerTitle.textContent);

const docBlockTok = code.querySelector('.has-doc[data-doc-type="envoy.config.cluster.v3.Cluster"]');
assert(docBlockTok, "expected .has-doc token for Cluster message");
docBlockTok.click();
assert(!docDrawer.classList.contains("hidden"), "clicking .has-doc token keeps doc-drawer open");
assert(docBlockTok.classList.contains("doc-active"), "clicked .has-doc token gets .doc-active");
assert(!btnDocBack.disabled, "doc back button enabled after navigating from index to message");

const fieldsToggle = docDrawerBody.querySelector('[data-doc-fields-toggle="true"]');
assert(fieldsToggle, "expected Only set / Used in diff fields toggle in message doc view");
const beforeToggleCount = docDrawerBody.querySelectorAll(".doc-member").length;
assert(fieldsToggle.getAttribute("aria-pressed") === "false", "fields toggle starts aria-pressed=false");
fieldsToggle.click();
const fieldsToggleAfter = docDrawerBody.querySelector('[data-doc-fields-toggle="true"]');
assert(fieldsToggleAfter && fieldsToggleAfter.getAttribute("aria-pressed") === "true", "fields toggle switches to aria-pressed=true");
const afterToggleCount = docDrawerBody.querySelectorAll(".doc-member").length;
assert(afterToggleCount > 0 && afterToggleCount <= beforeToggleCount, "Only set toggle filters fields to set subset");

const docFieldTok = code.querySelector('.has-doc[data-doc-type="envoy.config.cluster.v3.Cluster"][data-doc-field="connect_timeout"]');
assert(docFieldTok, "expected .has-doc token for Cluster.connect_timeout");
docFieldTok.click();
assert(docDrawerTitle.textContent === "Cluster.connect_timeout", "clicking field token opens Cluster.connect_timeout doc view");

btnDocBack.click();
assert(docDrawerTitle.textContent === "Cluster", "btn-doc-back navigates back to Cluster doc view");

const docLangTok = code.querySelector('.has-doc[data-doc-lang="%let"]');
if (docLangTok) {
  docLangTok.click();
  assert(docDrawerTitle.textContent === "%let", "clicking %let language token opens %let doc view");
}

btnDocIndex.click();
assert(docDrawerTitle.textContent.indexOf("Docs (") === 0, "btn-doc-index returns to Docs index, got: " + docDrawerTitle.textContent);

doc.dispatchEvent(makeEvent("keydown", { key: "Escape" }));
assert(docDrawer.classList.contains("hidden"), "Escape closes doc-drawer");
assert(!docFieldTok.classList.contains("doc-active"), "closing doc-drawer clears .doc-active");

btnProtoDocs.click();
assert(!docDrawer.classList.contains("hidden"), "btn-proto-docs re-opens doc-drawer");
btnDocClose.click();
assert(docDrawer.classList.contains("hidden"), "btn-doc-close closes doc-drawer");

// 13. Collapsed section diff indicators: mixed -> '±', added -> '+', removed -> '-', unchanged stays ' ', restored on expand.
btnExpandAll.click();
function directChildWithClass(parent, cls) {
  for (let i = 0; i < parent.children.length; i++) {
    if (parent.children[i].classList && parent.children[i].classList.contains(cls)) return parent.children[i];
  }
  return null;
}
const mixedFold = code.querySelector('.fold-wrap[data-fold-diff="mixed"]');
assert(mixedFold, "expected a fold-wrap with data-fold-diff=mixed in rich diff");
const mixedHead = directChildWithClass(mixedFold, "fold-head");
const mixedSign = directChildWithClass(mixedHead, "diff-sign");
const mixedBtn = mixedHead.querySelector(".fold-btn");
const mixedOrigSign = mixedSign.textContent;
mixedBtn.click();
assert(mixedFold.classList.contains("collapsed"), "mixed fold collapses on click");
assert(mixedSign.textContent === "\u00b1", "collapsed mixed fold changes diff-sign to ±, got: " + JSON.stringify(mixedSign.textContent));
mixedBtn.click();
assert(!mixedFold.classList.contains("collapsed"), "mixed fold expands on second click");
assert(mixedSign.textContent === mixedOrigSign, "expanding mixed fold restores original diff-sign");

const addedFold = code.querySelector('.fold-wrap[data-fold-diff="added"]');
assert(addedFold, "expected a fold-wrap with data-fold-diff=added in rich diff");
const addedHead = directChildWithClass(addedFold, "fold-head");
const addedSign = directChildWithClass(addedHead, "diff-sign");
const addedBtn = addedHead.querySelector(".fold-btn");
const addedOrigSign = addedSign.textContent;
addedBtn.click();
assert(addedSign.textContent === "+", "collapsed added fold shows + sign");
addedBtn.click();
assert(addedSign.textContent === addedOrigSign, "expanding added fold restores original sign");

const removedFold = code.querySelector('.fold-wrap[data-fold-diff="removed"]');
assert(removedFold, "expected a fold-wrap with data-fold-diff=removed in rich diff");
const removedHead = directChildWithClass(removedFold, "fold-head");
const removedSign = directChildWithClass(removedHead, "diff-sign");
const removedBtn = removedHead.querySelector(".fold-btn");
const removedOrigSign = removedSign.textContent;
removedBtn.click();
assert(removedSign.textContent === "-", "collapsed removed fold shows - sign");
removedBtn.click();
assert(removedSign.textContent === removedOrigSign, "expanding removed fold restores original sign");

const unchangedFold = code.querySelector('.diff-node.diff-unchanged .fold-wrap');
if (unchangedFold) {
  assert(!unchangedFold.getAttribute("data-fold-diff"), "unchanged fold must not have data-fold-diff");
  const uHead = directChildWithClass(unchangedFold, "fold-head");
  const uSign = directChildWithClass(uHead, "diff-sign");
  const uBtn = uHead.querySelector(".fold-btn");
  uBtn.click();
  assert(uSign.textContent === " ", "collapsed unchanged fold keeps space sign");
  uBtn.click();
}

process.exit(0);
`

func runNodeDOMVerifier(t *testing.T, mode string, htmlContent string) {
	t.Helper()
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node binary required for interactive DOM/JS verification: %v", err)
	}
	tmpDir := t.TempDir()
	scriptPath := filepath.Join(tmpDir, "verify_dom.js")
	htmlPath := filepath.Join(tmpDir, "diff.html")
	if err := os.WriteFile(scriptPath, []byte(nodeDOMVerifierJS), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(htmlPath, []byte(htmlContent), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(nodeBin, scriptPath, mode, htmlPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("Node.js interactive DOM verification (%s) failed: %v\nOutput:\n%s", mode, err, out.String())
	}
}

func TestDiffCLIInteractiveNodeJS(t *testing.T) {
	tmpDir := t.TempDir()

	// Case 1: Rich differing config pair via `ell diff --html`.
	t.Run("rich_diff_interactive_dom", func(t *testing.T) {
		leftSrc, rightSrc := richSyntheticDiffPair()
		lPath := filepath.Join(tmpDir, "node_rich_a.ell")
		rPath := filepath.Join(tmpDir, "node_rich_b.ell")
		if err := os.WriteFile(lPath, []byte(leftSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rPath, []byte(rightSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		code, htmlOut, stderr := runCLI([]string{"diff", "--html", lPath, rPath}, "", nil)
		if code != ExitMismatch {
			t.Fatalf("got exit %d, want %d; stderr=%s", code, ExitMismatch, stderr)
		}
		validateDiffHTMLDocument(t, htmlOut)
		runNodeDOMVerifier(t, "rich", htmlOut)
	})

	// Case 2: Equivalent config pair via `ell diff --html`.
	t.Run("equiv_diff_interactive_dom", func(t *testing.T) {
		gwELL := corpusPath(t, filepath.Join("tier_a_edge_cases", "gateway.ell"))
		gwYAML := corpusPath(t, filepath.Join("tier_a_edge_cases", "gateway.yaml"))
		code, htmlOut, stderr := runCLI([]string{"diff", "--html", gwELL, gwYAML}, "", nil)
		if code != ExitOK {
			t.Fatalf("got exit %d, want 0; stderr=%s", code, stderr)
		}
		validateDiffHTMLDocument(t, htmlOut)
		runNodeDOMVerifier(t, "equiv", htmlOut)
	})
}

func TestDiffCLIHTMLCustomDescriptorSetProtoDocs(t *testing.T) {
	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("acme/custom/v1/diffdemo.proto"),
				Package: proto.String("acme.custom.v1"),
				Syntax:  proto.String("proto3"),
				MessageType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("DiffDemoConfig"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{
								Name:     proto.String("greeting"),
								JsonName: proto.String("greeting"),
								Number:   proto.Int32(1),
								Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
						},
					},
				},
				SourceCodeInfo: &descriptorpb.SourceCodeInfo{
					Location: []*descriptorpb.SourceCodeInfo_Location{
						{Path: []int32{4, 0}, Span: []int32{1, 0, 3, 1}, LeadingComments: proto.String(" Custom Acme diff demo config.\n")},
						{Path: []int32{4, 0, 2, 0}, Span: []int32{2, 2, 24}, LeadingComments: proto.String(" Greeting text for diff.\n")},
					},
				},
			},
		},
	}
	pbBytes, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("marshal fds: %v", err)
	}
	tmpDir := t.TempDir()
	dsPath := filepath.Join(tmpDir, "custom.pb")
	if err := os.WriteFile(dsPath, pbBytes, 0o644); err != nil {
		t.Fatalf("write fds: %v", err)
	}

	left := `envoy_api = "v3"
listener "edge" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress_http"
      http_filters {
        filter "acme.demo" typed "acme.custom.v1.DiffDemoConfig" {
          greeting = "hello"
        }
        router {}
      }
    }
  }
}
`
	right := `envoy_api = "v3"
listener "edge" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress_http"
      http_filters {
        filter "acme.demo" typed "acme.custom.v1.DiffDemoConfig" {
          greeting = "goodbye"
        }
        router {}
      }
    }
  }
}
`
	lPath := filepath.Join(tmpDir, "a.ell")
	rPath := filepath.Join(tmpDir, "b.ell")
	if err := os.WriteFile(lPath, []byte(left), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rPath, []byte(right), 0o644); err != nil {
		t.Fatal(err)
	}

	code, htmlOut, stderr := runCLI([]string{"diff", "--html", "--descriptor-set", dsPath, lPath, rPath}, "", nil)
	if code != ExitMismatch {
		t.Fatalf("diff --html --descriptor-set exit = %d, want %d; stderr=%s", code, ExitMismatch, stderr)
	}
	validateDiffHTMLDocument(t, htmlOut)

	if !strings.Contains(htmlOut, `data-doc-type="acme.custom.v1.DiffDemoConfig" data-doc-field="greeting"`) {
		t.Error("diff HTML missing custom descriptor-set field doc annotation")
	}
	pruned := extractProtoDocsPayload(t, htmlOut)
	msg := pruned.Messages["acme.custom.v1.DiffDemoConfig"]
	if msg == nil || msg.Doc != "Custom Acme diff demo config." {
		t.Fatalf("custom message doc missing from pruned #ell-protodocs JSON: %+v", msg)
	}
	if f := msg.Fields["greeting"]; f == nil || f.Doc != "Greeting text for diff." {
		t.Fatalf("custom field doc missing from pruned #ell-protodocs JSON: %+v", f)
	}
}
