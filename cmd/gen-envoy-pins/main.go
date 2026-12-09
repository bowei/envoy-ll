// Command gen-envoy-pins generates internal/envoyver/version_gen.go from
// build/envoy-version.env and optionally synchronizes version metadata chips
// in docs/language-reference.html so Go packages, CLI metadata, docs, and
// lockstep tests share a single authoritative Envoy version manifest.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"regexp"

	"github.com/envoy-little-lang/ell/internal/envoyver"
)

var (
	reLangRefPill = regexp.MustCompile(`<span class="version-pill">envoy_api = "[^"]+" · Envoy [^<]+</span>`)
	reLangRefChip = regexp.MustCompile(`<span class="meta-chip">go-control-plane/envoy [^<]+</span>`)
)

func main() {
	var (
		manifestPath string
		outPath      string
		langRefPath  string
		checkOnly    bool
	)
	flag.StringVar(&manifestPath, "manifest", "build/envoy-version.env", "path to build/envoy-version.env")
	flag.StringVar(&outPath, "out", "internal/envoyver/version_gen.go", "output Go source file path")
	flag.StringVar(&langRefPath, "lang-ref", "", "optional docs/language-reference.html path whose version chips should be synchronized")
	flag.BoolVar(&checkOnly, "check", false, "verify output files match generated content without writing")
	flag.Parse()

	m, err := envoyver.ParseEnvFile(manifestPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	src, err := renderVersionGo(m)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error rendering Go source: %v\n", err)
		os.Exit(1)
	}

	if checkOnly {
		existing, err := os.ReadFile(outPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error reading %s: %v\n", outPath, err)
			os.Exit(1)
		}
		if !bytes.Equal(existing, src) {
			fmt.Fprintf(os.Stderr, "%s is out of date with %s; run 'make gen-envoy'\n", outPath, manifestPath)
			os.Exit(1)
		}
		if langRefPath != "" {
			if err := syncLangRef(langRefPath, m, true); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
		}
		return
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "error creating directory for %s: %v\n", outPath, err)
		os.Exit(1)
	}
	if err := os.WriteFile(outPath, src, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error writing %s: %v\n", outPath, err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%d bytes)\n", outPath, len(src))

	if langRefPath != "" {
		if err := syncLangRef(langRefPath, m, false); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	}
}

func syncLangRef(path string, m envoyver.Manifest, checkOnly bool) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if !reLangRefPill.Match(raw) {
		return fmt.Errorf("%s missing expected .version-pill Envoy version marker", path)
	}
	if !reLangRefChip.Match(raw) {
		return fmt.Errorf("%s missing expected .meta-chip go-control-plane/envoy marker", path)
	}

	wantPill := fmt.Sprintf(`<span class="version-pill">envoy_api = %q · Envoy %s</span>`, m.APIVersion, m.EnvoyReleaseVersion)
	wantChip := fmt.Sprintf(`<span class="meta-chip">go-control-plane/envoy %s</span>`, m.GoControlPlaneEnvoyVersion)

	updated := reLangRefPill.ReplaceAll(raw, []byte(wantPill))
	updated = reLangRefChip.ReplaceAll(updated, []byte(wantChip))

	if bytes.Equal(raw, updated) {
		return nil
	}
	if checkOnly {
		return fmt.Errorf("%s version chips are out of date with build/envoy-version.env; run 'make gen-envoy'", path)
	}
	if err := os.WriteFile(path, updated, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	fmt.Fprintf(os.Stderr, "updated version chips in %s\n", path)
	return nil
}

func renderVersionGo(m envoyver.Manifest) ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintln(&buf, "// Code generated from build/envoy-version.env by cmd/gen-envoy-pins; DO NOT EDIT.")
	fmt.Fprintln(&buf)
	fmt.Fprintln(&buf, "package envoyver")
	fmt.Fprintln(&buf)
	fmt.Fprintln(&buf, "const (")
	fmt.Fprintf(&buf, "\tAPIVersion                 = %q\n", m.APIVersion)
	fmt.Fprintf(&buf, "\tGoControlPlaneEnvoyVersion = %q\n", m.GoControlPlaneEnvoyVersion)
	fmt.Fprintf(&buf, "\tCNCFXDSVersion             = %q\n", m.CNCFXDSVersion)
	fmt.Fprintf(&buf, "\tProtobufVersion            = %q\n", m.ProtobufVersion)
	fmt.Fprintf(&buf, "\tPGVVersion                 = %q\n", m.PGVVersion)
	fmt.Fprintf(&buf, "\tCELExprVersion             = %q\n", m.CELExprVersion)
	fmt.Fprintln(&buf)
	fmt.Fprintf(&buf, "\tEnvoyProtoCommit      = %q\n", m.EnvoyProtoCommit)
	fmt.Fprintf(&buf, "\tCNCFXDSCommit         = %q\n", m.CNCFXDSCommit)
	fmt.Fprintf(&buf, "\tGoogleapisProtoCommit = %q\n", m.GoogleapisProtoCommit)
	fmt.Fprintf(&buf, "\tGRPCProtoCommit       = %q\n", m.GRPCProtoCommit)
	fmt.Fprintln(&buf)
	fmt.Fprintf(&buf, "\tEnvoyReleaseVersion = %q\n", m.EnvoyReleaseVersion)
	fmt.Fprintf(&buf, "\tEnvoyDocsVersion    = %q\n", m.EnvoyDocsVersion)
	fmt.Fprintf(&buf, "\tEnvoyImage          = %q\n", m.EnvoyImage)
	fmt.Fprintln(&buf)
	fmt.Fprintf(&buf, "\tProtocVersion            = %q\n", m.ProtocVersion)
	fmt.Fprintf(&buf, "\tProtocSHA256LinuxX8664   = %q\n", m.ProtocSHA256LinuxX8664)
	fmt.Fprintf(&buf, "\tProtocSHA256LinuxAArch64 = %q\n", m.ProtocSHA256LinuxAArch64)
	fmt.Fprintf(&buf, "\tProtocSHA256DarwinARM64  = %q\n", m.ProtocSHA256DarwinARM64)
	fmt.Fprintf(&buf, "\tProtocSHA256DarwinX8664  = %q\n", m.ProtocSHA256DarwinX8664)
	fmt.Fprintln(&buf, ")")
	fmt.Fprintln(&buf)
	fmt.Fprintln(&buf, "// Current returns the compile-time Envoy version manifest baked into this binary.")
	fmt.Fprintln(&buf, "func Current() Manifest {")
	fmt.Fprintln(&buf, "\treturn Manifest{")
	fmt.Fprintln(&buf, "\t\tAPIVersion:                 APIVersion,")
	fmt.Fprintln(&buf, "\t\tGoControlPlaneEnvoyVersion: GoControlPlaneEnvoyVersion,")
	fmt.Fprintln(&buf, "\t\tCNCFXDSVersion:             CNCFXDSVersion,")
	fmt.Fprintln(&buf, "\t\tProtobufVersion:            ProtobufVersion,")
	fmt.Fprintln(&buf, "\t\tPGVVersion:                 PGVVersion,")
	fmt.Fprintln(&buf, "\t\tCELExprVersion:             CELExprVersion,")
	fmt.Fprintln(&buf, "\t\tEnvoyProtoCommit:           EnvoyProtoCommit,")
	fmt.Fprintln(&buf, "\t\tCNCFXDSCommit:              CNCFXDSCommit,")
	fmt.Fprintln(&buf, "\t\tGoogleapisProtoCommit:      GoogleapisProtoCommit,")
	fmt.Fprintln(&buf, "\t\tGRPCProtoCommit:            GRPCProtoCommit,")
	fmt.Fprintln(&buf, "\t\tEnvoyReleaseVersion:        EnvoyReleaseVersion,")
	fmt.Fprintln(&buf, "\t\tEnvoyDocsVersion:           EnvoyDocsVersion,")
	fmt.Fprintln(&buf, "\t\tEnvoyImage:                 EnvoyImage,")
	fmt.Fprintln(&buf, "\t\tProtocVersion:              ProtocVersion,")
	fmt.Fprintln(&buf, "\t\tProtocSHA256LinuxX8664:     ProtocSHA256LinuxX8664,")
	fmt.Fprintln(&buf, "\t\tProtocSHA256LinuxAArch64:   ProtocSHA256LinuxAArch64,")
	fmt.Fprintln(&buf, "\t\tProtocSHA256DarwinARM64:    ProtocSHA256DarwinARM64,")
	fmt.Fprintln(&buf, "\t\tProtocSHA256DarwinX8664:    ProtocSHA256DarwinX8664,")
	fmt.Fprintln(&buf, "\t}")
	fmt.Fprintln(&buf, "}")

	return format.Source(buf.Bytes())
}
