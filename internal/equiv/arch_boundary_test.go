package equiv_test

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestEquivNoTranslatorImports enforces the critical isolation guarantee from
// Proposal 06 §2.1 & §6.1: internal/equiv MUST NEVER directly or transitively
// import internal/syntax, internal/ir, internal/compiler, internal/decompiler,
// internal/cli, or internal/envoyio.
func TestEquivNoTranslatorImports(t *testing.T) {
	forbidden := []string{
		"github.com/envoy-little-lang/ell/internal/syntax",
		"github.com/envoy-little-lang/ell/internal/ir",
		"github.com/envoy-little-lang/ell/internal/compiler",
		"github.com/envoy-little-lang/ell/internal/decompiler",
		"github.com/envoy-little-lang/ell/internal/cli",
		"github.com/envoy-little-lang/ell/internal/htmlview",
		"github.com/envoy-little-lang/ell/internal/envoyio",
	}

	// 1. Direct AST import scan of every non-test .go file in internal/equiv.
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir(.): %v", err)
	}
	fset := token.NewFileSet()
	checkedFiles := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checkedFiles++
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		for _, imp := range f.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbidden {
				if impPath == bad || strings.HasPrefix(impPath, bad+"/") {
					t.Errorf("file %s directly imports forbidden package %q", name, impPath)
				}
			}
		}
	}
	if checkedFiles == 0 {
		t.Fatal("expected at least one non-test .go file in internal/equiv")
	}

	// 2. Transitive dependency graph scan via `go list -f '{{join .Deps "\n"}}' .`.
	cmd := exec.Command("go", "list", "-f", `{{join .Deps "\n"}}`, ".")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list deps failed: %v\n%s", err, string(out))
	}
	for _, dep := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		dep = strings.TrimSpace(dep)
		if dep == "" {
			continue
		}
		for _, bad := range forbidden {
			if dep == bad || strings.HasPrefix(dep, bad+"/") {
				t.Errorf("internal/equiv transitively depends on forbidden package %q", dep)
			}
		}
	}
}
