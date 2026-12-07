package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/envoyio"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/types/known/durationpb"
)

func runCLI(args []string, stdin string, customize func(*IO)) (int, string, string) {
	var stdout, stderr bytes.Buffer
	ioCfg := IO{
		Stdin:  strings.NewReader(stdin),
		Stdout: &stdout,
		Stderr: &stderr,
		Build: BuildInfo{
			Version:         "0.1.0-test",
			Commit:          "abc1234",
			BuildDate:       "2026-12-07T00:00:00Z",
			GoVersion:       "go1.26.0",
			EnvoyAPIVersion: "v3",
		},
	}
	if customize != nil {
		customize(&ioCfg)
	}
	code := Run(context.Background(), args, ioCfg)
	return code, stdout.String(), stderr.String()
}

func corpusPath(t *testing.T, rel string) string {
	t.Helper()
	p := filepath.Join("..", "..", "test", "conformance", "corpus", rel)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("corpus file missing at %s: %v", p, err)
	}
	return p
}

// -----------------------------------------------------------------------------
// 1. End-to-End Gateway Corpus: compile + decompile + merge-comments + diff
// -----------------------------------------------------------------------------

func TestGatewayEndToEndCompileDecompileDiff(t *testing.T) {
	gwELL := corpusPath(t, filepath.Join("tier_a_edge_cases", "gateway.ell"))
	gwYAML := corpusPath(t, filepath.Join("tier_a_edge_cases", "gateway.yaml"))

	// 1. `ell diff gateway.ell gateway.yaml` must exit 0.
	code, stdout, stderr := runCLI([]string{"diff", gwELL, gwYAML}, "", nil)
	if code != ExitOK {
		t.Fatalf("ell diff gateway.ell gateway.yaml: got exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if stdout != "" {
		t.Errorf("expected empty stdout for equivalent text diff, got:\n%s", stdout)
	}

	// 2. `ell diff --json gateway.ell gateway.yaml`
	code, stdout, stderr = runCLI([]string{"diff", "--json", gwELL, gwYAML}, "", nil)
	if code != ExitOK {
		t.Fatalf("ell diff --json: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}
	var diffRep struct {
		LeftFormat  string            `json:"left_format"`
		RightFormat string            `json:"right_format"`
		Equivalent  bool              `json:"equivalent"`
		Summary     string            `json:"summary"`
		Differences []json.RawMessage `json:"differences"`
		Diagnostics []json.RawMessage `json:"diagnostics"`
	}
	if err := json.Unmarshal([]byte(stdout), &diffRep); err != nil {
		t.Fatalf("invalid diff --json output: %v\nraw:\n%s", err, stdout)
	}
	if !diffRep.Equivalent || diffRep.LeftFormat != "ell" || diffRep.RightFormat != "bootstrap-yaml" {
		t.Errorf("unexpected diff JSON: %+v", diffRep)
	}
	if diffRep.Differences == nil || len(diffRep.Differences) != 0 {
		t.Errorf("expected empty [] differences, got %v", diffRep.Differences)
	}

	// 3. `ell compile gateway.ell -o <tmp>/compiled.yaml`
	tmpDir := t.TempDir()
	compiledPath := filepath.Join(tmpDir, "compiled.yaml")
	code, stdout, stderr = runCLI([]string{"compile", gwELL, "-o", compiledPath}, "", nil)
	if code != ExitOK {
		t.Fatalf("ell compile gateway.ell: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("expected empty stdout when -o is set, got %q", stdout)
	}

	// 4. `ell diff compiled.yaml gateway.yaml` (wire vs wire)
	code, stdout, stderr = runCLI([]string{"diff", compiledPath, gwYAML}, "", nil)
	if code != ExitOK {
		t.Fatalf("ell diff compiled.yaml gateway.yaml: got exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	// 5. `ell decompile compiled.yaml --stats --merge-comments gateway.ell -o roundtrip.ell`
	roundtripPath := filepath.Join(tmpDir, "roundtrip.ell")
	code, stdout, stderr = runCLI([]string{
		"decompile", compiledPath,
		"--stats",
		"--merge-comments", gwELL,
		"-o", roundtripPath,
	}, "", nil)
	if code != ExitOK {
		t.Fatalf("ell decompile: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "format: bootstrap-yaml") || !strings.Contains(stderr, "tier1:") {
		t.Errorf("expected --stats summary on stderr, got:\n%s", stderr)
	}
	if strings.Contains(stderr, "W5002") {
		t.Errorf("did not expect W5002 for exact round-trip comments, got:\n%s", stderr)
	}
	rtBytes, err := os.ReadFile(roundtripPath)
	if err != nil {
		t.Fatalf("failed reading roundtrip.ell: %v", err)
	}
	if !strings.Contains(string(rtBytes), "# Canonical ELL example:") {
		t.Errorf("expected file header comment preserved in roundtrip.ell, got:\n%s", string(rtBytes))
	}

	// 6. `ell diff roundtrip.ell gateway.ell` (ELL vs ELL)
	code, stdout, stderr = runCLI([]string{"diff", roundtripPath, gwELL}, "", nil)
	if code != ExitOK {
		t.Fatalf("ell diff roundtrip.ell gateway.ell: got exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	// 7. Mutated gateway.ell vs gateway.yaml -> exit 3 (ExitMismatch)
	origBytes, err := os.ReadFile(gwELL)
	if err != nil {
		t.Fatal(err)
	}
	mutated := strings.Replace(string(origBytes), "max_connections = 0", "max_connections = 10", 1)
	if mutated == string(origBytes) {
		t.Fatal("failed to mutate max_connections in gateway.ell")
	}
	mutatedPath := filepath.Join(tmpDir, "mutated.ell")
	if err := os.WriteFile(mutatedPath, []byte(mutated), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr = runCLI([]string{"diff", mutatedPath, gwYAML}, "", nil)
	if code != ExitMismatch {
		t.Fatalf("ell diff mutated vs gateway.yaml: got exit %d, want %d\nstdout:\n%s\nstderr:\n%s", code, ExitMismatch, stdout, stderr)
	}
	if !strings.Contains(stdout, "max_connections") || !strings.Contains(stdout, "~ ") {
		t.Errorf("expected structural diff on stdout, got:\n%s", stdout)
	}

	code, stdout, _ = runCLI([]string{"diff", "--json", mutatedPath, gwYAML}, "", nil)
	if code != ExitMismatch {
		t.Fatalf("ell diff --json mutated: got exit %d, want %d", code, ExitMismatch)
	}
	if err := json.Unmarshal([]byte(stdout), &diffRep); err != nil {
		t.Fatalf("invalid mutated diff --json: %v", err)
	}
	if diffRep.Equivalent || len(diffRep.Differences) == 0 {
		t.Errorf("expected non-equivalent diff JSON with differences, got %+v", diffRep)
	}
}

// -----------------------------------------------------------------------------
// 2. Compile & Check Subcommands + Mock ConfigValidator
// -----------------------------------------------------------------------------

type mockValidator struct {
	diags  []diag.Diagnostic
	called bool
	gotFmt schema.WireFormat
}

func (m *mockValidator) Validate(_ context.Context, _ []byte, format schema.WireFormat) []diag.Diagnostic {
	m.called = true
	m.gotFmt = format
	return m.diags
}

const minimalClusterELL = `bootstrap {
  node {
    id = "n1"
  }
}

cluster "api" {
  type = STRICT_DNS
  connect_timeout = 2s
}
`

func TestCompileSubcommandVariants(t *testing.T) {
	// Stdin -> stdout bootstrap-json
	code, stdout, stderr := runCLI([]string{"compile", "--format", "bootstrap-json", "-"}, minimalClusterELL, nil)
	if code != ExitOK {
		t.Fatalf("compile stdin: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}
	if !strings.Contains(stdout, `"static_resources"`) || !strings.Contains(stdout, `"api"`) {
		t.Errorf("unexpected bootstrap-json output:\n%s", stdout)
	}

	// Reject decode-only formats (auto, config-dump) with E5001 / exit 2
	for _, badFmt := range []string{"auto", "config-dump", "bogus"} {
		code, _, stderr = runCLI([]string{"compile", "--format", badFmt}, minimalClusterELL, nil)
		if code != ExitUsage || !strings.Contains(stderr, CodeUsage) {
			t.Errorf("compile --format %s: got exit %d stderr=%q, want exit 2 with E5001", badFmt, code, stderr)
		}
	}

	// Duplicate '-' stdin rejected with E5002 / exit 2
	code, _, stderr = runCLI([]string{"compile", "-", "-"}, minimalClusterELL, nil)
	if code != ExitUsage || !strings.Contains(stderr, CodeDuplicateStdin) {
		t.Errorf("compile - -: got exit %d stderr=%q, want exit 2 with E5002", code, stderr)
	}

	// Multi-file compile
	tmpDir := t.TempDir()
	f1 := filepath.Join(tmpDir, "a.ell")
	f2 := filepath.Join(tmpDir, "b.ell")
	if err := os.WriteFile(f1, []byte("bootstrap {\n  node {\n    id = \"multi\"\n  }\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("cluster \"c1\" {\n  type = STATIC\n  connect_timeout = 1s\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runCLI([]string{"compile", f1, f2}, "", nil)
	if code != ExitOK {
		t.Fatalf("multi-file compile: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}
	if !strings.Contains(stdout, "multi") || !strings.Contains(stdout, "c1") {
		t.Errorf("multi-file output missing merged resources:\n%s", stdout)
	}

	// Syntax error -> exit 1
	code, _, stderr = runCLI([]string{"compile"}, "cluster \"bad\" { connect_timeout = ", nil)
	if code != ExitError || !strings.Contains(stderr, "E1") {
		t.Errorf("syntax error: got exit %d stderr=%q, want exit 1 with E1xxx", code, stderr)
	}

	// Semantic raw collision E3008 -> exit 1
	colliding := `cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  raw {
    connect_timeout = "5s"
  }
}
`
	code, _, stderr = runCLI([]string{"compile"}, colliding, nil)
	if code != ExitError || !strings.Contains(stderr, "E3008") {
		t.Errorf("raw collision: got exit %d stderr=%q, want exit 1 with E3008", code, stderr)
	}
}

func TestCheckAnyRawSkipEncodeAndStrict(t *testing.T) {
	// any_raw fails wire serialization (E3012) on compile, but passes `ell check` without --validate-envoy (SkipEncode: true).
	anyRawELL := `listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress"
      route_config "r1" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            direct_response { status = 200 }
          }
        }
      }
      http_filters {
        filter "acme.binary.filter" {
          any_raw "type.googleapis.com/acme.v1.OpaqueBinary" {
            value_base64 = "CgR0ZXN0"
          }
        }
        router {}
      }
    }
  }
}
`
	code, stdout, stderr := runCLI([]string{"check"}, anyRawELL, nil)
	if code != ExitOK {
		t.Fatalf("ell check on any_raw: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("ell check should suppress stdout, got %q", stdout)
	}

	// Verify `ell compile` DOES emit E3012 on the same input.
	code, _, stderr = runCLI([]string{"compile"}, anyRawELL, nil)
	if code != ExitError || !strings.Contains(stderr, "E3012") {
		t.Errorf("ell compile on any_raw: got exit %d stderr=%q, want exit 1 with E3012", code, stderr)
	}

	// --strict promotes W3005 (bootstrap block with xds-snapshot-yaml) to exit 1.
	code, _, stderr = runCLI([]string{"check", "--format", "xds-snapshot-yaml"}, minimalClusterELL, nil)
	if code != ExitOK || !strings.Contains(stderr, "W3005") {
		t.Errorf("non-strict check xds-snapshot with bootstrap: got exit %d stderr=%q, want exit 0 with W3005", code, stderr)
	}
	code, _, stderr = runCLI([]string{"check", "--strict", "--format", "xds-snapshot-yaml"}, minimalClusterELL, nil)
	if code != ExitError || !strings.Contains(stderr, "W3005") {
		t.Errorf("strict check xds-snapshot with bootstrap: got exit %d stderr=%q, want exit 1 with W3005", code, stderr)
	}
}

func TestCheckValidateEnvoyMock(t *testing.T) {
	// Format guard: non-bootstrap format with --validate-envoy -> E5201, exit 2 (validator not called).
	mv := &mockValidator{}
	code, _, stderr := runCLI([]string{"check", "--format", "xds-snapshot-yaml", "--validate-envoy"}, minimalClusterELL, func(io *IO) {
		io.NewValidator = func(envoyio.ValidatorOptions) envoyio.ConfigValidator { return mv }
	})
	if code != ExitUsage || !strings.Contains(stderr, envoyio.CodeValidatorFormatError) {
		t.Fatalf("--validate-envoy non-bootstrap: got exit %d stderr=%q, want exit 2 with E5201", code, stderr)
	}
	if mv.called {
		t.Error("validator must not be called when format guard fails")
	}

	// Exit 0 when validator returns I5201 (suppressed in text mode, visible in JSON mode).
	mv = &mockValidator{
		diags: []diag.Diagnostic{{
			Code:     envoyio.CodeInfoValidateOK,
			Severity: diag.SeverityInfo,
			Message:  "envoy --mode validate passed (configuration OK)",
		}},
	}
	code, stdout, stderr := runCLI([]string{"check", "--validate-envoy"}, minimalClusterELL, func(io *IO) {
		io.NewValidator = func(envoyio.ValidatorOptions) envoyio.ConfigValidator { return mv }
	})
	if code != ExitOK || !mv.called || mv.gotFmt != schema.FormatBootstrapYAML {
		t.Fatalf("validator OK: got exit %d called=%v fmt=%s stderr=%q", code, mv.called, mv.gotFmt, stderr)
	}
	if stdout != "" || stderr != "" {
		t.Errorf("expected silent stdout/stderr on OK text validation, got stdout=%q stderr=%q", stdout, stderr)
	}

	// JSON diag-format surfaces I5201 cleanly.
	code, _, stderr = runCLI([]string{"check", "--validate-envoy", "--diag-format", "json"}, minimalClusterELL, func(io *IO) {
		io.NewValidator = func(envoyio.ValidatorOptions) envoyio.ConfigValidator { return mv }
	})
	if code != ExitOK || !strings.Contains(stderr, envoyio.CodeInfoValidateOK) {
		t.Errorf("validator OK json: got exit %d stderr=%q, want exit 0 with I5201", code, stderr)
	}

	// Exit 1 on E5203 (config rejected by Envoy).
	mv = &mockValidator{
		diags: []diag.Diagnostic{{
			Code:      envoyio.CodeValidatorRejected,
			Severity:  diag.SeverityError,
			Message:   "envoy --mode validate rejected configuration: bad cluster",
			ProtoPath: "static_resources.clusters[0]",
		}},
	}
	code, _, stderr = runCLI([]string{"check", "--validate-envoy"}, minimalClusterELL, func(io *IO) {
		io.NewValidator = func(envoyio.ValidatorOptions) envoyio.ConfigValidator { return mv }
	})
	if code != ExitError || !strings.Contains(stderr, envoyio.CodeValidatorRejected) {
		t.Errorf("validator rejected: got exit %d stderr=%q, want exit 1 with E5203", code, stderr)
	}

	// Exit 4 on E5202 (binary not found) and E5204 (timeout).
	for _, errCode := range []string{envoyio.CodeValidatorBinNotFound, envoyio.CodeValidatorTimeout, envoyio.CodeValidatorExecError} {
		mv = &mockValidator{
			diags: []diag.Diagnostic{{
				Code:     errCode,
				Severity: diag.SeverityError,
				Message:  "envoy execution failure " + errCode,
			}},
		}
		code, _, stderr = runCLI([]string{"check", "--validate-envoy"}, minimalClusterELL, func(io *IO) {
			io.NewValidator = func(envoyio.ValidatorOptions) envoyio.ConfigValidator { return mv }
		})
		if code != ExitEnvoyFailure || !strings.Contains(stderr, errCode) {
			t.Errorf("validator %s: got exit %d stderr=%q, want exit 4", errCode, code, stderr)
		}
	}
}

// -----------------------------------------------------------------------------
// 3. Decompile & --merge-comments (W5002, E5011, E5012, --no-sugar)
// -----------------------------------------------------------------------------

func TestDecompileMergeCommentsAndNoSugar(t *testing.T) {
	// First compile minimalClusterELL to YAML.
	code, compiledYAML, stderr := runCLI([]string{"compile"}, minimalClusterELL, nil)
	if code != ExitOK {
		t.Fatalf("compile failed: %s", stderr)
	}

	tmpDir := t.TempDir()
	yamlPath := filepath.Join(tmpDir, "envoy.yaml")
	if err := os.WriteFile(yamlPath, []byte(compiledYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// Existing .ell with one matched comment (on cluster "api") and two unmatched comments (on removed cluster "old").
	existingPath := filepath.Join(tmpDir, "existing.ell")
	existingELL := `# Kept cluster comment
cluster "api" {
  type = STRICT_DNS
  connect_timeout = 2s
}

# Orphan comment 1
# Orphan comment 2
cluster "removed_cluster" {
  type = STATIC
  connect_timeout = 1s
}
`
	if err := os.WriteFile(existingPath, []byte(existingELL), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCLI([]string{"decompile", yamlPath, "--merge-comments", existingPath}, "", nil)
	if code != ExitOK {
		t.Fatalf("decompile --merge-comments: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}
	if !strings.Contains(stdout, "# Kept cluster comment") {
		t.Errorf("expected matched comment preserved:\n%s", stdout)
	}
	if !strings.Contains(stdout, "# ell:unmatched-comments") || !strings.Contains(stdout, "# Orphan comment 1") || !strings.Contains(stdout, "# Orphan comment 2") {
		t.Errorf("expected unmatched comments preserved at EOF:\n%s", stdout)
	}
	if !strings.Contains(stderr, CodeWarnUnmatchedComments) || !strings.Contains(stderr, "2 comment(s)") {
		t.Errorf("expected W5002 warning reporting 2 unmatched comments on stderr, got:\n%s", stderr)
	}

	// Missing --merge-comments file -> E5011, exit 2.
	code, _, stderr = runCLI([]string{"decompile", yamlPath, "--merge-comments", filepath.Join(tmpDir, "missing.ell")}, "", nil)
	if code != ExitUsage || !strings.Contains(stderr, CodeMergeCommentsRead) {
		t.Errorf("missing merge-comments: got exit %d stderr=%q, want exit 2 with E5011", code, stderr)
	}

	// Invalid ELL in --merge-comments -> E1xxx + E5012, exit 1.
	brokenPath := filepath.Join(tmpDir, "broken.ell")
	if err := os.WriteFile(brokenPath, []byte("cluster \"x\" { broken = "), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runCLI([]string{"decompile", yamlPath, "--merge-comments", brokenPath}, "", nil)
	if code != ExitError || !strings.Contains(stderr, CodeMergeCommentsParse) {
		t.Errorf("invalid merge-comments: got exit %d stderr=%q, want exit 1 with E5012", code, stderr)
	}

	// --no-sugar emits Tier-2 typed blocks.
	code, stdout, stderr = runCLI([]string{"decompile", "--no-sugar", yamlPath}, "", nil)
	if code != ExitOK {
		t.Fatalf("decompile --no-sugar: got exit %d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, `typed "envoy.config.bootstrap.v3.Bootstrap"`) {
		t.Errorf("expected Tier-2 typed Bootstrap block under --no-sugar, got:\n%s", stdout)
	}
}

// -----------------------------------------------------------------------------
// 4. Fmt Subcommand, Atomic Write Safety, Mtime Preservation & Exit 3
// -----------------------------------------------------------------------------

func TestFmtSubcommandAndAtomicSafety(t *testing.T) {
	unformatted := "cluster \"api\"{\ntype=STRICT_DNS\nconnect_timeout=2s\n}\n"

	// Stdin -> stdout formatting
	code, stdout, stderr := runCLI([]string{"fmt"}, unformatted, nil)
	if code != ExitOK {
		t.Fatalf("fmt stdin: got exit %d stderr=%q", code, stderr)
	}
	expectedFormatted := "cluster \"api\" {\n  type            = STRICT_DNS\n  connect_timeout = 2s\n}\n"
	if stdout != expectedFormatted {
		t.Errorf("fmt stdout mismatch:\ngot:\n%q\nwant:\n%q", stdout, expectedFormatted)
	}

	// Mutually exclusive -w --check -> E5007, exit 2
	code, _, stderr = runCLI([]string{"fmt", "-w", "--check", "a.ell"}, "", nil)
	if code != ExitUsage || !strings.Contains(stderr, CodeMutuallyExclusive) {
		t.Errorf("fmt -w --check: got exit %d stderr=%q, want exit 2 with E5007", code, stderr)
	}

	// -w with stdin -> E5006, exit 2
	code, _, stderr = runCLI([]string{"fmt", "-w"}, unformatted, nil)
	if code != ExitUsage || !strings.Contains(stderr, CodeFmtWriteStdin) {
		t.Errorf("fmt -w stdin: got exit %d stderr=%q, want exit 2 with E5006", code, stderr)
	}
	code, _, stderr = runCLI([]string{"fmt", "-w", "-"}, unformatted, nil)
	if code != ExitUsage || !strings.Contains(stderr, CodeFmtWriteStdin) {
		t.Errorf("fmt -w -: got exit %d stderr=%q, want exit 2 with E5006", code, stderr)
	}

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "unformatted.ell")
	if err := os.WriteFile(filePath, []byte(unformatted), 0o600); err != nil {
		t.Fatal(err)
	}

	// --check detects unformatted file -> exit 3
	code, _, stderr = runCLI([]string{"fmt", "--check", filePath}, "", nil)
	if code != ExitMismatch || !strings.Contains(stderr, filePath) {
		t.Fatalf("fmt --check unformatted: got exit %d stderr=%q, want exit 3 listing file", code, stderr)
	}

	// -w formats atomically and preserves 0600 permissions
	code, _, stderr = runCLI([]string{"fmt", "-w", filePath}, "", nil)
	if code != ExitOK {
		t.Fatalf("fmt -w: got exit %d stderr=%q", code, stderr)
	}
	fi, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("fmt -w did not preserve permissions: got %o, want 0600", fi.Mode().Perm())
	}

	// --check on formatted file -> exit 0
	code, _, _ = runCLI([]string{"fmt", "--check", filePath}, "", nil)
	if code != ExitOK {
		t.Fatalf("fmt --check formatted: got exit %d, want 0", code)
	}

	// No-op fmt -w preserves mtime (does not rewrite unchanged file)
	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(filePath, past, past); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runCLI([]string{"fmt", "-w", filePath}, "", nil)
	if code != ExitOK {
		t.Fatalf("fmt -w no-op: got exit %d stderr=%q", code, stderr)
	}
	fiAfter, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if !fiAfter.ModTime().Equal(past) {
		t.Errorf("fmt -w no-op modified mtime: got %v, want %v", fiAfter.ModTime(), past)
	}

	// Safety invariant: fmt -w on file with syntax error NEVER overwrites file
	brokenContent := "cluster \"broken\" {\n  connect_timeout = \n"
	brokenPath := filepath.Join(tmpDir, "broken.ell")
	if err := os.WriteFile(brokenPath, []byte(brokenContent), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runCLI([]string{"fmt", "-w", brokenPath}, "", nil)
	if code != ExitError {
		t.Fatalf("fmt -w broken: got exit %d, want 1\nstderr:\n%s", code, stderr)
	}
	afterBroken, err := os.ReadFile(brokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBroken) != brokenContent {
		t.Errorf("fmt -w overwrote file with syntax error!\ngot: %q\nwant: %q", string(afterBroken), brokenContent)
	}
	// Ensure no leftover temp files.
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".ell-tmp-") {
			t.Errorf("leftover temp file found: %s", e.Name())
		}
	}
}

// -----------------------------------------------------------------------------
// 5. Inspect Subcommand with Injected Mock AdminFetcher & ADSFetcher
// -----------------------------------------------------------------------------

type mockAdminFetcher struct {
	body  []byte
	diags []diag.Diagnostic
}

func (m *mockAdminFetcher) FetchConfigDump(context.Context) ([]byte, []diag.Diagnostic) {
	return m.body, m.diags
}

type mockADSFetcher struct {
	snap  *envoyio.ADSSnapshot
	diags []diag.Diagnostic
}

func (m *mockADSFetcher) FetchSnapshot(context.Context) (*envoyio.ADSSnapshot, []diag.Diagnostic) {
	return m.snap, m.diags
}

func TestInspectSubcommand(t *testing.T) {
	// Missing source -> E5003, exit 2
	code, _, stderr := runCLI([]string{"inspect"}, "", nil)
	if code != ExitUsage || !strings.Contains(stderr, CodeInvalidAdminURL) {
		t.Errorf("inspect no source: got exit %d stderr=%q, want exit 2 with E5003", code, stderr)
	}

	// Both --admin-url and --xds-server -> E5003, exit 2
	code, _, stderr = runCLI([]string{"inspect", "--admin-url", "http://127.0.0.1:9901", "--xds-server", "127.0.0.1:18000", "--node-id", "n1"}, "", nil)
	if code != ExitUsage || !strings.Contains(stderr, CodeInvalidAdminURL) {
		t.Errorf("inspect both sources: got exit %d stderr=%q, want exit 2 with E5003", code, stderr)
	}

	// --xds-server without --node-id -> E5005, exit 2
	code, _, stderr = runCLI([]string{"inspect", "--xds-server", "127.0.0.1:18000"}, "", nil)
	if code != ExitUsage || !strings.Contains(stderr, CodeMissingNodeID) {
		t.Errorf("inspect xds missing node-id: got exit %d stderr=%q, want exit 2 with E5005", code, stderr)
	}

	// Mock AdminFetcher success
	configDumpJSON := `{
  "configs": [
    {
      "@type": "type.googleapis.com/envoy.admin.v3.BootstrapConfigDump",
      "bootstrap": {
        "node": { "id": "live-node", "cluster": "prod" },
        "static_resources": {
          "clusters": [
            {
              "name": "live_cluster",
              "type": "STATIC",
              "connect_timeout": "3s"
            }
          ]
        }
      }
    }
  ]
}`
	var gotAdminOpts envoyio.AdminOptions
	code, stdout, stderr := runCLI([]string{"inspect", "--admin-url", "http://127.0.0.1:9901", "--include-eds"}, "", func(io *IO) {
		io.NewAdminClient = func(opts envoyio.AdminOptions) (envoyio.AdminFetcher, error) {
			gotAdminOpts = opts
			return &mockAdminFetcher{body: []byte(configDumpJSON)}, nil
		}
	})
	if code != ExitOK {
		t.Fatalf("inspect admin success: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}
	if !gotAdminOpts.IncludeEDS || gotAdminOpts.BaseURL != "http://127.0.0.1:9901" {
		t.Errorf("unexpected AdminOptions: %+v", gotAdminOpts)
	}
	if !strings.Contains(stdout, `cluster "live_cluster"`) || !strings.Contains(stdout, `id      = "live-node"`) {
		t.Errorf("unexpected decompiled admin output:\n%s", stdout)
	}

	// Mock AdminFetcher failure (E5101) -> exit 4
	code, _, stderr = runCLI([]string{"inspect", "--admin-url", "http://127.0.0.1:9901"}, "", func(io *IO) {
		io.NewAdminClient = func(envoyio.AdminOptions) (envoyio.AdminFetcher, error) {
			return &mockAdminFetcher{
				diags: []diag.Diagnostic{{
					Code:     envoyio.CodeAdminConnError,
					Severity: diag.SeverityError,
					Message:  "connection refused",
				}},
			}, nil
		}
	})
	if code != ExitEnvoyFailure || !strings.Contains(stderr, envoyio.CodeAdminConnError) {
		t.Errorf("inspect admin conn fail: got exit %d stderr=%q, want exit 4", code, stderr)
	}

	// Mock ADSFetcher success with SDS secret advisory (no secret payload echoed to stderr!)
	secretPayload := "SUPER_SECRET_PRIVATE_KEY_MATERIAL"
	var gotADSOpts envoyio.ADSOptions
	code, stdout, stderr = runCLI([]string{"inspect", "--xds-server", "127.0.0.1:18000", "--node-id", "ads-node", "--node-cluster", "ads-cluster"}, "", func(io *IO) {
		io.NewADSClient = func(opts envoyio.ADSOptions) (envoyio.ADSFetcher, error) {
			gotADSOpts = opts
			return &mockADSFetcher{
				snap: &envoyio.ADSSnapshot{
					Envelopes: []*schema.XDSMessage{
						{
							Message: &clusterv3.Cluster{
								Name:           "ads_backend",
								ConnectTimeout: durationpb.New(4 * time.Second),
							},
						},
						{
							Message: &tlsv3.Secret{
								Name: "edge_tls_cert",
								Type: &tlsv3.Secret_GenericSecret{
									GenericSecret: &tlsv3.GenericSecret{
										Secret: &corev3.DataSource{
											Specifier: &corev3.DataSource_InlineString{
												InlineString: secretPayload,
											},
										},
									},
								},
							},
						},
					},
					SecretNames: []string{"edge_tls_cert"},
				},
			}, nil
		}
	})
	if code != ExitOK {
		t.Fatalf("inspect ads success: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}
	if !gotADSOpts.IncludeEDS || gotADSOpts.NodeID != "ads-node" || gotADSOpts.NodeCluster != "ads-cluster" {
		t.Errorf("unexpected ADSOptions: %+v", gotADSOpts)
	}
	if !strings.Contains(stdout, `cluster "ads_backend"`) || !strings.Contains(stdout, `secret "edge_tls_cert"`) {
		t.Errorf("unexpected decompiled ADS output:\n%s", stdout)
	}
	if !strings.Contains(stderr, "edge_tls_cert") || !strings.Contains(stderr, "sensitive") {
		t.Errorf("expected SDS secret advisory on stderr, got:\n%s", stderr)
	}
	if strings.Contains(stderr, secretPayload) {
		t.Errorf("stderr MUST NOT echo secret payloads, got:\n%s", stderr)
	}

	// Mock ADSFetcher timeout (E5106) -> exit 4
	code, _, stderr = runCLI([]string{"inspect", "--xds-server", "127.0.0.1:18000", "--node-id", "ads-node"}, "", func(io *IO) {
		io.NewADSClient = func(envoyio.ADSOptions) (envoyio.ADSFetcher, error) {
			return &mockADSFetcher{
				diags: []diag.Diagnostic{{
					Code:     envoyio.CodeADSTimeout,
					Severity: diag.SeverityError,
					Message:  "ADS snapshot timed out",
				}},
			}, nil
		}
	})
	if code != ExitEnvoyFailure || !strings.Contains(stderr, envoyio.CodeADSTimeout) {
		t.Errorf("inspect ads timeout: got exit %d stderr=%q, want exit 4", code, stderr)
	}
}

// -----------------------------------------------------------------------------
// 6. Schema & Version Subcommands
// -----------------------------------------------------------------------------

func TestSchemaAndVersionSubcommands(t *testing.T) {
	// `ell schema list envoy.extensions.filters.http.buffer`
	code, stdout, stderr := runCLI([]string{"schema", "list", "envoy.extensions.filters.http.buffer"}, "", nil)
	if code != ExitOK {
		t.Fatalf("schema list: got exit %d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "FULL NAME") || !strings.Contains(stdout, "envoy.extensions.filters.http.buffer.v3.Buffer") {
		t.Errorf("unexpected schema list output:\n%s", stdout)
	}

	// `ell schema list --json`
	code, stdout, stderr = runCLI([]string{"schema", "list", "--json", "envoy.extensions.filters.http.buffer"}, "", nil)
	if code != ExitOK {
		t.Fatalf("schema list --json: got exit %d stderr=%q", code, stderr)
	}
	var listJSON []schemaListJSONEntry
	if err := json.Unmarshal([]byte(stdout), &listJSON); err != nil {
		t.Fatalf("invalid schema list JSON: %v", err)
	}
	if len(listJSON) == 0 {
		t.Fatal("expected at least one buffer type in schema list JSON")
	}

	// `ell schema describe envoy.extensions.filters.http.buffer.v3.Buffer`
	code, stdout, stderr = runCLI([]string{"schema", "describe", "envoy.extensions.filters.http.buffer.v3.Buffer"}, "", nil)
	if code != ExitOK {
		t.Fatalf("schema describe Buffer: got exit %d stderr=%q", code, stderr)
	}
	for _, want := range []string{
		"Type:       envoy.extensions.filters.http.buffer.v3.Buffer",
		"Type URL:   type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer",
		"Tier-2 (Schema-Driven)",
		"max_request_bytes",
		"byte-size unit eligible",
		`typed "envoy.extensions.filters.http.buffer.v3.Buffer"`,
		"1MiB",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("schema describe Buffer missing %q in:\n%s", want, stdout)
		}
	}

	// `ell schema describe router` (short name lookup)
	code, stdout, stderr = runCLI([]string{"schema", "describe", "router"}, "", nil)
	if code != ExitOK || !strings.Contains(stdout, "envoy.extensions.filters.http.router.v3.Router") {
		t.Errorf("schema describe router: got exit %d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// `ell schema describe --json`
	code, stdout, stderr = runCLI([]string{"schema", "describe", "--json", "type.googleapis.com/envoy.config.cluster.v3.Cluster"}, "", nil)
	if code != ExitOK {
		t.Fatalf("schema describe Cluster --json: got exit %d stderr=%q", code, stderr)
	}
	var descJSON schemaDescribeJSON
	if err := json.Unmarshal([]byte(stdout), &descJSON); err != nil {
		t.Fatalf("invalid schema describe JSON: %v", err)
	}
	if descJSON.FullName != "envoy.config.cluster.v3.Cluster" || len(descJSON.Oneofs) == 0 || descJSON.ELLSkeleton == "" {
		t.Errorf("unexpected schema describe JSON: %+v", descJSON)
	}

	// Unknown type -> E5013, exit 1
	code, _, stderr = runCLI([]string{"schema", "describe", "acme.does.not.Exist"}, "", nil)
	if code != ExitError || !strings.Contains(stderr, CodeSchemaNotFound) {
		t.Errorf("schema describe unknown: got exit %d stderr=%q, want exit 1 with E5013", code, stderr)
	}

	// `ell version` & `ell --version` & `ell version --json`
	code, stdout, stderr = runCLI([]string{"version"}, "", nil)
	if code != ExitOK || !strings.Contains(stdout, "0.1.0-test") || !strings.Contains(stdout, "abc1234") {
		t.Errorf("ell version: got exit %d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, _ = runCLI([]string{"--version"}, "", nil)
	if code != ExitOK || !strings.Contains(stdout, "0.1.0-test") {
		t.Errorf("ell --version: got exit %d stdout=%q", code, stdout)
	}
	code, stdout, _ = runCLI([]string{"version", "--json"}, "", nil)
	if code != ExitOK {
		t.Fatalf("ell version --json: got exit %d", code)
	}
	var bi BuildInfo
	if err := json.Unmarshal([]byte(stdout), &bi); err != nil {
		t.Fatalf("invalid version JSON: %v", err)
	}
	if bi.Version != "0.1.0-test" || bi.Commit != "abc1234" {
		t.Errorf("unexpected BuildInfo JSON: %+v", bi)
	}
}

// -----------------------------------------------------------------------------
// 7. Diagnostic Renderers (text, json, sarif v2.1.0) & Color Auto-Detection
// -----------------------------------------------------------------------------

func TestDiagnosticRenderersTextJSONSARIF(t *testing.T) {
	src := "cluster \"日本語\" {\n  connect_timeout = \"bad\"\n}\n"
	sources := map[string][]byte{"test.ell": []byte(src)}
	diags := []diag.Diagnostic{
		{
			Code:      "E3008",
			Severity:  diag.SeverityError,
			Message:   `raw field "connect_timeout" collides with Tier-1 attribute`,
			Span:      diag.Span{File: "test.ell", Start: diag.Pos{Offset: 24, Line: 2, Column: 3}, End: diag.Pos{Offset: 39, Line: 2, Column: 18}},
			ProtoPath: "static_resources.clusters[0].connect_timeout",
			Hint:      `remove "connect_timeout" from raw {}`,
		},
		{
			Code:     "W5002",
			Severity: diag.SeverityWarning,
			Message:  "1 unmatched comment preserved",
			Span:     diag.Span{File: "test.ell"},
		},
	}

	// Text renderer (no color)
	tr, err := NewDiagnosticRenderer(DiagFormatText, ColorAuto, false, nil, DefaultBuildInfo())
	if err != nil {
		t.Fatal(err)
	}
	var textBuf bytes.Buffer
	if err := tr.Render(&textBuf, diags, sources); err != nil {
		t.Fatal(err)
	}
	textOut := textBuf.String()
	for _, want := range []string{
		"error[E3008]:",
		"--> test.ell:2:3",
		`connect_timeout = "bad"`,
		"^^^^^^^^^^^^^^^",
		"= proto: static_resources.clusters[0].connect_timeout",
		`= hint: remove "connect_timeout" from raw {}`,
		"warning[W5002]:",
	} {
		if !strings.Contains(textOut, want) {
			t.Errorf("text renderer missing %q in:\n%s", want, textOut)
		}
	}
	if strings.Contains(textOut, "\x1b[") {
		t.Errorf("expected no ANSI escapes when not TTY, got:\n%q", textOut)
	}

	// Color auto-detection: TTY=true + NO_COLOR unset -> ANSI enabled; NO_COLOR=1 -> ANSI disabled.
	trColor, _ := NewDiagnosticRenderer(DiagFormatText, ColorAuto, true, func(string) string { return "" }, DefaultBuildInfo())
	var colorBuf bytes.Buffer
	_ = trColor.Render(&colorBuf, diags[:1], sources)
	if !strings.Contains(colorBuf.String(), "\x1b[") {
		t.Error("expected ANSI escapes when TTY=true and NO_COLOR is unset")
	}
	trNoColor, _ := NewDiagnosticRenderer(DiagFormatText, ColorAuto, true, func(k string) string {
		if k == "NO_COLOR" {
			return "1"
		}
		return ""
	}, DefaultBuildInfo())
	var noColorBuf bytes.Buffer
	_ = trNoColor.Render(&noColorBuf, diags[:1], sources)
	if strings.Contains(noColorBuf.String(), "\x1b[") {
		t.Error("expected NO_COLOR=1 to suppress ANSI escapes")
	}

	// JSON renderer
	jr, err := NewDiagnosticRenderer(DiagFormatJSON, ColorNever, false, nil, DefaultBuildInfo())
	if err != nil {
		t.Fatal(err)
	}
	var jsonBuf bytes.Buffer
	if err := jr.Render(&jsonBuf, diags, sources); err != nil {
		t.Fatal(err)
	}
	var parsedJSON jsonDiagEnvelope
	if err := json.Unmarshal(jsonBuf.Bytes(), &parsedJSON); err != nil {
		t.Fatalf("invalid JSON renderer output: %v\n%s", err, jsonBuf.String())
	}
	if parsedJSON.SchemaVersion != "1" || parsedJSON.Tool != "ell" || len(parsedJSON.Diagnostics) != 2 {
		t.Errorf("unexpected JSON diag envelope: %+v", parsedJSON)
	}

	// SARIF v2.1.0 renderer
	sr, err := NewDiagnosticRenderer(DiagFormatSARIF, ColorNever, false, nil, BuildInfo{Version: "0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	var sarifBuf bytes.Buffer
	if err := sr.Render(&sarifBuf, diags, sources); err != nil {
		t.Fatal(err)
	}
	var parsedSARIF sarifReport
	if err := json.Unmarshal(sarifBuf.Bytes(), &parsedSARIF); err != nil {
		t.Fatalf("invalid SARIF JSON: %v\n%s", err, sarifBuf.String())
	}
	if parsedSARIF.Schema != sarifSchemaURL || parsedSARIF.Version != "2.1.0" {
		t.Errorf("invalid SARIF header: schema=%q version=%q", parsedSARIF.Schema, parsedSARIF.Version)
	}
	if len(parsedSARIF.Runs) != 1 || parsedSARIF.Runs[0].Tool.Driver.Name != "ell" {
		t.Fatalf("invalid SARIF tool driver: %+v", parsedSARIF.Runs)
	}
	run := parsedSARIF.Runs[0]
	if len(run.Tool.Driver.Rules) != 2 || len(run.Results) != 2 {
		t.Fatalf("expected 2 rules and 2 results, got rules=%d results=%d", len(run.Tool.Driver.Rules), len(run.Results))
	}
	// Find E3008 result and validate physicalLocation & region.
	var foundE3008 bool
	for _, r := range run.Results {
		if r.RuleID == "E3008" {
			foundE3008 = true
			if r.Level != "error" || len(r.Locations) != 1 {
				t.Errorf("bad E3008 result: %+v", r)
			}
			pl := r.Locations[0].PhysicalLocation
			if pl.ArtifactLocation.URI != "test.ell" || pl.Region == nil || pl.Region.StartLine != 2 || pl.Region.StartColumn != 3 || pl.Region.EndLine != 2 || pl.Region.EndColumn != 18 {
				t.Errorf("bad E3008 physicalLocation: %+v", pl)
			}
			if r.Properties["protoPath"] != "static_resources.clusters[0].connect_timeout" || r.Properties["hint"] == "" {
				t.Errorf("bad E3008 properties: %+v", r.Properties)
			}
		}
	}
	if !foundE3008 {
		t.Error("SARIF output missing E3008 result")
	}
}

// -----------------------------------------------------------------------------
// 8. Exit-Code Precedence, Descriptor-Set Errors, Help & Diff Edge Cases
// -----------------------------------------------------------------------------

func TestExitCodePrecedenceAndDescriptorErrors(t *testing.T) {
	// Strict precedence: 2 > 4 > 1 > 3 > 0
	tests := []struct {
		name string
		out  runOutcome
		want int
	}{
		{
			name: "usage beats envoy failure, error, and mismatch",
			out: runOutcome{
				diags: []diag.Diagnostic{
					{Code: CodeUsage, Severity: diag.SeverityError},
					{Code: envoyio.CodeAdminConnError, Severity: diag.SeverityError},
					{Code: "E3008", Severity: diag.SeverityError},
				},
				mismatch: true,
			},
			want: ExitUsage,
		},
		{
			name: "envoy failure beats language error and mismatch",
			out: runOutcome{
				diags: []diag.Diagnostic{
					{Code: envoyio.CodeValidatorTimeout, Severity: diag.SeverityError},
					{Code: "E3008", Severity: diag.SeverityError},
				},
				mismatch: true,
			},
			want: ExitEnvoyFailure,
		},
		{
			name: "language error beats mismatch",
			out: runOutcome{
				diags: []diag.Diagnostic{
					{Code: "E3008", Severity: diag.SeverityError},
				},
				mismatch: true,
			},
			want: ExitError,
		},
		{
			name: "mismatch beats ok",
			out:  runOutcome{mismatch: true},
			want: ExitMismatch,
		},
		{
			name: "warnings alone exit 0 unless strict",
			out: runOutcome{
				diags: []diag.Diagnostic{{Code: "W5002", Severity: diag.SeverityWarning}},
			},
			want: ExitOK,
		},
		{
			name: "warning under strict exits 1",
			out: runOutcome{
				diags:  []diag.Diagnostic{{Code: "W5002", Severity: diag.SeverityWarning}},
				strict: true,
			},
			want: ExitError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyExitCode(tc.out); got != tc.want {
				t.Errorf("classifyExitCode() = %d, want %d", got, tc.want)
			}
		})
	}

	// Missing --descriptor-set -> E5008, exit 2.
	tmpDir := t.TempDir()
	code, _, stderr := runCLI([]string{"compile", "--descriptor-set", filepath.Join(tmpDir, "missing.pb")}, minimalClusterELL, nil)
	if code != ExitUsage || !strings.Contains(stderr, CodeDescriptorRead) {
		t.Errorf("missing descriptor-set: got exit %d stderr=%q, want exit 2 with E5008", code, stderr)
	}

	// Corrupt --descriptor-set -> E5009, exit 1.
	corruptPB := filepath.Join(tmpDir, "corrupt.pb")
	if err := os.WriteFile(corruptPB, []byte{0xff, 0xff, 0xff, 0xff, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runCLI([]string{"compile", "--descriptor-set", corruptPB}, minimalClusterELL, nil)
	if code != ExitError || !strings.Contains(stderr, CodeDescriptorParse) {
		t.Errorf("corrupt descriptor-set: got exit %d stderr=%q, want exit 1 with E5009", code, stderr)
	}
}

func TestHelpAndDiffEdgeCases(t *testing.T) {
	// Top-level help & all subcommand helps exit 0.
	helpInvocations := [][]string{
		{"--help"},
		{"-h"},
		{"help"},
		{"help", "compile"},
		{"compile", "--help"},
		{"decompile", "--help"},
		{"fmt", "--help"},
		{"check", "--help"},
		{"diff", "--help"},
		{"inspect", "--help"},
		{"schema", "--help"},
		{"version", "--help"},
	}
	for _, args := range helpInvocations {
		code, stdout, stderr := runCLI(args, "", nil)
		if code != ExitOK || stdout == "" {
			t.Errorf("help %v: got exit %d stdout_len=%d stderr=%q", args, code, len(stdout), stderr)
		}
	}

	// Empty args and unknown subcommand -> exit 2.
	if code, _, _ := runCLI(nil, "", nil); code != ExitUsage {
		t.Errorf("empty args: got exit %d, want 2", code)
	}
	if code, _, stderr := runCLI([]string{"bogus"}, "", nil); code != ExitUsage || !strings.Contains(stderr, CodeUsage) {
		t.Errorf("unknown subcommand: got exit %d stderr=%q, want 2 with E5001", code, stderr)
	}

	// `ell diff - -` -> E5002, exit 2.
	if code, _, stderr := runCLI([]string{"diff", "-", "-"}, "", nil); code != ExitUsage || !strings.Contains(stderr, CodeDuplicateStdin) {
		t.Errorf("diff - -: got exit %d stderr=%q, want 2 with E5002", code, stderr)
	}

	// Standalone route_config ELL vs ELL auto-selects resource-yaml without E3004.
	tmpDir := t.TempDir()
	rc1 := filepath.Join(tmpDir, "r1.ell")
	rc2 := filepath.Join(tmpDir, "r2.ell")
	rcSrc := `route_config "routes_a" {
  virtual_host "vh" {
    domains = ["*"]
    route {
      match { prefix = "/" }
      direct_response { status = 200 }
    }
  }
}
`
	if err := os.WriteFile(rc1, []byte(rcSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rc2, []byte(rcSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runCLI([]string{"diff", rc1, rc2}, "", nil)
	if code != ExitOK {
		t.Fatalf("diff standalone route_config ELL vs ELL: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}

	// Diff stdin ELL vs file YAML via content sniffing.
	gwELL := corpusPath(t, filepath.Join("tier_a_edge_cases", "gateway.ell"))
	gwYAML := corpusPath(t, filepath.Join("tier_a_edge_cases", "gateway.yaml"))
	gwELLBytes, err := os.ReadFile(gwELL)
	if err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runCLI([]string{"diff", "-", gwYAML}, string(gwELLBytes), nil)
	if code != ExitOK {
		t.Fatalf("diff stdin ELL vs gateway.yaml: got exit %d, want 0\nstderr:\n%s", code, stderr)
	}
}
