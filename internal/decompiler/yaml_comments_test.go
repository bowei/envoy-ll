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

func TestExtractYAMLCommentsRealFixtures(t *testing.T) {
	egressPath := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "egress_bootstrap.yaml")
	raw, err := os.ReadFile(egressPath)
	if err != nil {
		t.Fatalf("read egress_bootstrap.yaml: %v", err)
	}
	idx := extractYAMLComments(raw, schema.FormatBootstrapYAML)
	if idx == nil {
		t.Fatal("expected non-nil yamlCommentIndex for egress_bootstrap.yaml")
	}

	t.Logf("egress fileHeader=%d entries=%d eof=%d", len(idx.fileHeader), len(idx.entries), len(idx.eof))
	for i, e := range idx.entries {
		if i < 25 {
			t.Logf("  [%02d] path=%q leading=%d inline=%q", i, e.path, len(e.leading), e.inline)
		}
	}

	// Verify key comments landed on the exact expected paths!
	wantLeading := []string{
		"admin.address.socket_address",
		"admin.allow_paths",
		"admin.allow_paths[0]",
		"admin.allow_paths[4]",
		"layered_runtime",
		"bootstrap_extensions",
		"static_resources.listeners[0].address.socket_address",
		"static_resources.listeners[0].per_connection_buffer_limit_bytes",
		"static_resources.listeners[0].socket_options",
		"static_resources.listeners[0].filter_chains[0]",
	}
	for _, p := range wantLeading {
		if e, ok := idx.byPath[p]; !ok || len(e.leading) == 0 {
			t.Errorf("missing leading comment at path %q", p)
		}
	}

	wantInline := map[string]string{
		"admin.allow_paths[0].exact":                       "# Read-only. The kubelet probes.",
		"static_resources.listeners[0].socket_options[0].level": "# IPPROTO_TCP",
		"static_resources.listeners[0].socket_options[0].name":  "# TCP_NOTSENT_LOWAT",
	}
	for p, want := range wantInline {
		e, ok := idx.byPath[p]
		if !ok || e.inline != want {
			got := ""
			if ok {
				got = e.inline
			}
			t.Errorf("inline at %q = %q, want %q", p, got, want)
		}
	}
}

func TestDecompileYAMLCommentsRealFixtures(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane")
	fixtures := []struct {
		name           string
		wantSubstrings []string
	}{
		{
			name: "egress_bootstrap.yaml",
			wantSubstrings: []string{
				"# Requires Envoy 1.37 or newer",
				"# Loopback only. The admin API is unauthenticated",
				"# The gateway needs these four to run and to shut down.",
				`{ exact = "/ready" },`,
				"# Read-only. The kubelet probes.",
				"# /runtime_modify writes to the admin layer.",
				"# Required by the mitm_listener below.",
				"# ipv4_compat rather than a second socket",
				"# Limit single I/O read to 64 Kb",
				"# IPPROTO_TCP",
				"# TCP_NOTSENT_LOWAT",
				"# Gateway server identity (servicedns signer)",
				"# Actors authenticate with an actor-identity client cert.",
				"# Listener B: the MITM leg.",
				"#ATE_MITM_EXTPROC_FILTER",
				"# default_value is required.",
				"# Closes a connection no tunnel holds.",
				"# The MITM must not weaken upstream authentication.",
				"# Avoid hotspotting origins by piling all requests into one connection.",
				"# Envoy refuses to build a dynamic forward proxy cluster",
			},
		},
		{
			name: "ingress_bootstrap.yaml",
			wantSubstrings: []string{
				"# Ingress Envoy configuration (atenet-router) for the basic install.",
				"# Loopback only. The admin API is unauthenticated",
				"# Required for main_internal",
				"# envoy_metrics is the only pod-IP-reachable view of the admin API",
			},
		},
		{
			name: "ingress_xds_snapshot.yaml",
			wantSubstrings: []string{
				"# Ingress Envoy configuration (atenet-router) for the basic install.",
				"# Sources:",
			},
		},
	}

	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(corpusDir, tc.name))
			if err != nil {
				t.Fatalf("read %s: %v", tc.name, err)
			}

			opts := DefaultDecompileOptions()
			res, diags := Decompile(context.Background(), raw, opts)
			if diag.HasErrors(diags) || res == nil {
				t.Fatalf("Decompile(%s) failed: %v", tc.name, diags)
			}

			w4009Count := 0
			for _, d := range diags {
				if d.Code == CodeUnmatchedYAMLComments {
					w4009Count++
					t.Errorf("%s emitted W4009: %s", tc.name, d.Message)
				}
			}
			t.Logf("%s: detectedFmt=%s W4009=%d len=%d", tc.name, res.DetectedFormat, w4009Count, len(res.Source))

			out := string(res.Source)
			if strings.Contains(out, syntax.UnmatchedCommentsSentinel) {
				idx := strings.Index(out, syntax.UnmatchedCommentsSentinel)
				t.Errorf("%s has unmatched comments:\n%s", tc.name, out[idx:])
			}

			for _, want := range tc.wantSubstrings {
				if !strings.Contains(out, want) {
					t.Errorf("%s output missing expected comment substring %q", tc.name, want)
				}
			}

			// Verify syntax.Parse + formatter idempotence.
			parsed, pDiags := syntax.Parse(tc.name+".ell", res.Source)
			if diag.HasErrors(pDiags) {
				t.Fatalf("%s syntax.Parse failed: %v", tc.name, pDiags)
			}
			reformatted := syntax.Format(parsed)
			if !bytes.Equal(res.Source, reformatted) {
				t.Fatalf("%s is not formatter-idempotent!\n--- FIRST DIFF ---\n%s", tc.name, firstLineDiff(out, string(reformatted)))
			}

			// Verify DisableYAMLComments: true strips all comments cleanly.
			noCommentOpts := DefaultDecompileOptions()
			noCommentOpts.DisableYAMLComments = true
			resNoComments, ncDiags := Decompile(context.Background(), raw, noCommentOpts)
			if diag.HasErrors(ncDiags) || resNoComments == nil {
				t.Fatalf("Decompile(%s, DisableYAMLComments=true) failed: %v", tc.name, ncDiags)
			}
			for _, line := range strings.Split(string(resNoComments.Source), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "#") {
					t.Errorf("%s with DisableYAMLComments=true still has comment line: %q", tc.name, line)
				}
			}
		})
	}
}

func TestDecompileYAMLCommentsInlineAlignmentAndSingleKeyList(t *testing.T) {
	egressPath := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "egress_bootstrap.yaml")
	raw, err := os.ReadFile(egressPath)
	if err != nil {
		t.Fatalf("read egress_bootstrap.yaml: %v", err)
	}
	res, diags := Decompile(context.Background(), raw, DefaultDecompileOptions())
	if diag.HasErrors(diags) || res == nil {
		t.Fatalf("Decompile failed: %v", diags)
	}
	out := string(res.Source)

	// Single-key list elements in admin.allow_paths should stay single-line
	// with aligned trailing '#' comments!
	wantBlock := strings.Join([]string{
		`    allow_paths = [`,
		`      # The gateway needs these four to run and to shut down.`,
		`      { exact = "/ready" },            # Read-only. The kubelet probes.`,
		`      { prefix = "/stats" },           # Read-only. Scrapes and the drain sequence.`,
		`      { exact = "/healthcheck/fail" }, # The drain sequence.`,
		`      { prefix = "/drain_listeners" }, # The drain sequence.`,
		`      # Operators use these two for the access_log runtime keys.`,
		`      { exact = "/runtime" },         # Read-only.`,
		`      { prefix = "/runtime_modify" }, # Sets any runtime key.`,
		`    ]`,
	}, "\n")
	if !strings.Contains(out, wantBlock) {
		t.Fatalf("allow_paths block did not match expected aligned formatting.\nWANT:\n%s\n\nGOT SNIPPET:\n%s", wantBlock, extractSnippet(out, "allow_paths", 14))
	}

	// Socket option inline comments should also be aligned (now inside %let $socket_options)!
	wantSockOpts := strings.Join([]string{
		`    level       = 6,  # IPPROTO_TCP`,
		`    name        = 25, # TCP_NOTSENT_LOWAT`,
	}, "\n")
	if !strings.Contains(out, wantSockOpts) {
		t.Fatalf("socket_options inline comments did not align as expected.\nWANT:\n%s\n\nGOT SNIPPET:\n%s", wantSockOpts, extractSnippet(out, "socket_options", 10))
	}
}

func TestDecompileYAMLCommentsUnmatchedEmitsW4009(t *testing.T) {
	// Proto3 default scalar values (like `lb_policy: ROUND_ROBIN` which is the
	// default enum value 0 and omitted during Tier-1 lifting) leave a comment
	// on that YAML key unmatched -> must emit W4009 and preserve it under
	// `# ell:unmatched-comments` at the bottom of the file.
	input := []byte(`static_resources:
  clusters:
  - name: backend
    type: STATIC
    connect_timeout: 1s
    # Explicit default ROUND_ROBIN comment that proto3 omits.
    lb_policy: ROUND_ROBIN
`)
	res, diags := Decompile(context.Background(), input, DefaultDecompileOptions())
	if diag.HasErrors(diags) || res == nil {
		t.Fatalf("Decompile failed: %v", diags)
	}

	foundW4009 := false
	for _, d := range diags {
		if d.Code == CodeUnmatchedYAMLComments && d.Severity == diag.SeverityWarning {
			foundW4009 = true
			if !strings.Contains(d.Hint, "# ell:unmatched-comments") {
				t.Errorf("W4009 hint = %q, want mention of # ell:unmatched-comments", d.Hint)
			}
		}
	}
	if !foundW4009 {
		t.Fatalf("expected W4009 warning diagnostic, got: %v\noutput:\n%s", diags, string(res.Source))
	}

	out := string(res.Source)
	if !strings.Contains(out, syntax.UnmatchedCommentsSentinel) {
		t.Fatalf("expected %s sentinel in output:\n%s", syntax.UnmatchedCommentsSentinel, out)
	}
	if !strings.Contains(out, "# Explicit default ROUND_ROBIN comment that proto3 omits.") {
		t.Fatalf("expected unmatched comment to be preserved in output:\n%s", out)
	}

	// Must still parse cleanly and be formatter-idempotent!
	parsed, pDiags := syntax.Parse("unmatched.ell", res.Source)
	if diag.HasErrors(pDiags) {
		t.Fatalf("syntax.Parse failed: %v\n%s", pDiags, out)
	}
	if reformatted := syntax.Format(parsed); !bytes.Equal(res.Source, reformatted) {
		t.Fatalf("not formatter-idempotent:\n--- PASS 1 ---\n%s\n--- PASS 2 ---\n%s", out, string(reformatted))
	}
}

func TestYAMLCommentsFromResourceYAMLBootstrap(t *testing.T) {
	egressPath := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "egress_bootstrap.yaml")
	raw, err := os.ReadFile(egressPath)
	if err != nil {
		t.Fatalf("read egress_bootstrap.yaml: %v", err)
	}

	opts := DefaultDecompileOptions()
	opts.Format = schema.FormatResourceYAML
	res, diags := Decompile(context.Background(), raw, opts)
	if diag.HasErrors(diags) {
		t.Fatalf("Decompile(--from resource-yaml) failed: %v", diags)
	}
	for _, d := range diags {
		if d.Code == CodeUnmatchedYAMLComments {
			t.Errorf("unexpected W4009 unmatched YAML comments under --from resource-yaml: %s", d.Message)
		}
	}
	if strings.Contains(string(res.Source), syntax.UnmatchedCommentsSentinel) {
		t.Errorf("unexpected unmatched comments sentinel under --from resource-yaml")
	}
	if !strings.Contains(string(res.Source), "# IPPROTO_TCP") {
		t.Errorf("expected preserved comments under --from resource-yaml")
	}
}

func extractSnippet(src, needle string, maxLines int) string {
	lines := strings.Split(src, "\n")
	for i, l := range lines {
		if strings.Contains(l, needle) {
			end := i + maxLines
			if end > len(lines) {
				end = len(lines)
			}
			return strings.Join(lines[i:end], "\n")
		}
	}
	return "(not found)"
}

func firstLineDiff(a, b string) string {
	la := strings.Split(a, "\n")
	lb := strings.Split(b, "\n")
	n := len(la)
	if len(lb) < n {
		n = len(lb)
	}
	for i := 0; i < n; i++ {
		if la[i] != lb[i] {
			return "line " + string(rune('0'+((i+1)%10))) + ":\n  got:  " + la[i] + "\n  want: " + lb[i]
		}
	}
	return "line count differs"
}
