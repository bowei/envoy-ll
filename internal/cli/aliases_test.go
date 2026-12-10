package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecompileNoAliasesFlag(t *testing.T) {
	egressPath := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "egress_bootstrap.yaml")

	// Default decompile emits %type_alias.
	var outDefault, errDefault bytes.Buffer
	code := Run(context.Background(), []string{"decompile", egressPath}, IO{
		Stdout: &outDefault,
		Stderr: &errDefault,
	})
	if code != exitOK {
		t.Fatalf("ell decompile failed with exit %d: %s", code, errDefault.String())
	}
	if !strings.Contains(outDefault.String(), "%type_alias {") {
		t.Fatalf("expected %%type_alias block by default")
	}
	if !strings.Contains(outDefault.String(), "%let $") {
		t.Fatalf("expected %%let declarations by default")
	}

	// With --no-let, %let declarations are suppressed.
	var outNoLet, errNoLet bytes.Buffer
	code = Run(context.Background(), []string{"decompile", "--no-let", egressPath}, IO{
		Stdout: &outNoLet,
		Stderr: &errNoLet,
	})
	if code != exitOK {
		t.Fatalf("ell decompile --no-let failed with exit %d: %s", code, errNoLet.String())
	}
	if strings.Contains(outNoLet.String(), "%let ") {
		t.Fatalf("expected --no-let to suppress %%let declarations")
	}

	// With --no-aliases, %type_alias is suppressed.
	var outNoAliases, errNoAliases bytes.Buffer
	code = Run(context.Background(), []string{"decompile", "--no-aliases", egressPath}, IO{
		Stdout: &outNoAliases,
		Stderr: &errNoAliases,
	})
	if code != exitOK {
		t.Fatalf("ell decompile --no-aliases failed with exit %d: %s", code, errNoAliases.String())
	}
	if strings.Contains(outNoAliases.String(), "%type_alias") {
		t.Fatalf("expected --no-aliases to suppress %%type_alias block")
	}

	// Default decompile splits long strings (>100 chars).
	if !strings.Contains(outDefault.String(), "inline_string = (\n") {
		t.Fatalf("expected long inline_string to be split by default")
	}

	// With --no-string-split, long strings stay on a single line.
	var outNoSplit, errNoSplit bytes.Buffer
	code = Run(context.Background(), []string{"decompile", "--no-string-split", egressPath}, IO{
		Stdout: &outNoSplit,
		Stderr: &errNoSplit,
	})
	if code != exitOK {
		t.Fatalf("ell decompile --no-string-split failed with exit %d: %s", code, errNoSplit.String())
	}
	if strings.Contains(outNoSplit.String(), "inline_string = (\n") {
		t.Fatalf("expected --no-string-split to suppress parenthesized string splitting")
	}

	// Default decompile preserves YAML comments.
	if !strings.Contains(outDefault.String(), "# Loopback only. The admin API is unauthenticated") {
		t.Fatalf("expected default decompile to preserve YAML comments")
	}
	if !strings.Contains(outDefault.String(), "# Read-only. The kubelet probes.") {
		t.Fatalf("expected default decompile to preserve inline YAML comments")
	}

	// With --no-comments, YAML comments are suppressed.
	var outNoComments, errNoComments bytes.Buffer
	code = Run(context.Background(), []string{"decompile", "--no-comments", egressPath}, IO{
		Stdout: &outNoComments,
		Stderr: &errNoComments,
	})
	if code != exitOK {
		t.Fatalf("ell decompile --no-comments failed with exit %d: %s", code, errNoComments.String())
	}
	for _, line := range strings.Split(outNoComments.String(), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			t.Fatalf("expected --no-comments to suppress YAML comments, found: %q", line)
		}
	}
	if strings.Contains(outNoComments.String(), "# Read-only. The kubelet probes.") {
		t.Fatalf("expected --no-comments to suppress inline YAML comments")
	}

	// Help output documents --no-aliases and --no-string-split for both decompile and inspect,
	// and --no-comments for decompile.
	for _, cmd := range []string{"decompile", "inspect"} {
		var hOut, hErr bytes.Buffer
		if c := Run(context.Background(), []string{cmd, "--help"}, IO{Stdout: &hOut, Stderr: &hErr}); c != exitOK {
			t.Fatalf("ell %s --help exit %d: %s", cmd, c, hErr.String())
		}
		if !strings.Contains(hOut.String(), "--no-aliases") {
			t.Errorf("ell %s --help missing --no-aliases flag documentation", cmd)
		}
		if !strings.Contains(hOut.String(), "--no-let") {
			t.Errorf("ell %s --help missing --no-let flag documentation", cmd)
		}
		if !strings.Contains(hOut.String(), "--no-string-split") {
			t.Errorf("ell %s --help missing --no-string-split flag documentation", cmd)
		}
		if cmd == "decompile" && !strings.Contains(hOut.String(), "--no-comments") {
			t.Errorf("ell decompile --help missing --no-comments flag documentation")
		}
	}
}
