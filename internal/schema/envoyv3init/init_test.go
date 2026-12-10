package envoyv3init_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/envoy-little-lang/ell/internal/envoyver/pinning"
)

func TestEnvoyV3InitUpToDate(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	pkgs, err := pinning.DiscoverEnvoyV3InitPackages(repoRoot)
	if err != nil {
		t.Fatalf("DiscoverEnvoyV3InitPackages: %v", err)
	}
	want, err := pinning.RenderEnvoyV3InitGo(pkgs)
	if err != nil {
		t.Fatalf("RenderEnvoyV3InitGo: %v", err)
	}
	got, err := os.ReadFile("init.go")
	if err != nil {
		t.Fatalf("read init.go: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("internal/schema/envoyv3init/init.go is out of sync with go.mod packages (run 'make gen-envoy')")
	}
}
