// Command gen-envoyv3init deterministically generates
// internal/schema/envoyv3init/init.go by discovering all compatible Envoy v3
// and CNCF xDS/UDPA protobuf packages in the pinned go.mod modules.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/envoy-little-lang/ell/internal/envoyver/pinning"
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

	pkgs, err := pinning.DiscoverEnvoyV3InitPackages(absRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	src, err := pinning.RenderEnvoyV3InitGo(pkgs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error rendering init.go: %v\n", err)
		os.Exit(1)
	}

	outOfDate := fmt.Sprintf("%s is out of date; run 'make gen-envoy'", outPath)
	if err := pinning.WriteOrCheckFile(outPath, src, checkOnly, outOfDate); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if !checkOnly {
		fmt.Fprintf(os.Stderr, "wrote %s (%d Envoy v3, %d xDS/UDPA, %d WKT packages; %d excluded)\n",
			outPath, len(pkgs.EnvoyPackages), len(pkgs.XDSPackages), len(pkgs.WKTPackages), len(pkgs.ExcludedPackages))
	}
}
