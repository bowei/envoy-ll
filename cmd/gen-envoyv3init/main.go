// Command gen-envoyv3init deterministically generates
// internal/schema/envoyv3init/init.go by discovering all compatible Envoy v3
// and CNCF xDS/UDPA protobuf packages in the pinned go.mod modules.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/envoy-little-lang/ell/internal/envoyver"
)

func main() {
	var (
		repoRoot  string
		outPath   string
		checkOnly bool
	)
	flag.StringVar(&repoRoot, "repo-root", ".", "repository root containing go.mod")
	flag.StringVar(&outPath, "out", "internal/schema/envoyv3init/init.go", "output Go source file path")
	flag.BoolVar(&checkOnly, "check", false, "verify output file matches generated content without writing")
	flag.Parse()

	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error resolving repo root: %v\n", err)
		os.Exit(1)
	}

	pkgs, err := envoyver.DiscoverEnvoyV3InitPackages(absRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	src, err := envoyver.RenderEnvoyV3InitGo(pkgs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error rendering init.go: %v\n", err)
		os.Exit(1)
	}

	if checkOnly {
		existing, err := os.ReadFile(outPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error reading %s: %v\n", outPath, err)
			os.Exit(1)
		}
		if !bytes.Equal(existing, src) {
			fmt.Fprintf(os.Stderr, "%s is out of date; run 'make gen-envoy'\n", outPath)
			os.Exit(1)
		}
		return
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "error creating directory: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(outPath, src, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error writing %s: %v\n", outPath, err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%d Envoy v3, %d xDS/UDPA, %d WKT packages; %d excluded)\n",
		outPath, len(pkgs.EnvoyPackages), len(pkgs.XDSPackages), len(pkgs.WKTPackages), len(pkgs.ExcludedPackages))
}
