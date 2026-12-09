package envoyver

import (
	"bufio"
	"bytes"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const (
	EnvoyModulePath = "github.com/envoyproxy/go-control-plane/envoy"
	XDSModulePath   = "github.com/cncf/xds/go"
)

// ExcludedExternalModulePrefixes lists optional external module prefixes
// referenced by a small subset of Envoy v3 packages that ELL intentionally does
// not pull into go.mod (such types remain usable at runtime via --descriptor-set).
// Any package in go-control-plane/envoy or cncf/xds/go importing an external
// module neither in go.mod nor listed here causes package discovery to fail closed.
var ExcludedExternalModulePrefixes = map[string]string{
	"go.opentelemetry.io/proto/otlp":    "optional OpenTelemetry OTLP proto dependency excluded from go.mod",
	"github.com/prometheus/client_model": "optional Prometheus client_model proto dependency excluded from go.mod",
}

// WellKnownTypePackages is the fixed set of protobuf WKT Go packages registered
// alongside Envoy v3 and CNCF xDS descriptors.
var WellKnownTypePackages = []string{
	"google.golang.org/protobuf/types/known/anypb",
	"google.golang.org/protobuf/types/known/durationpb",
	"google.golang.org/protobuf/types/known/emptypb",
	"google.golang.org/protobuf/types/known/fieldmaskpb",
	"google.golang.org/protobuf/types/known/structpb",
	"google.golang.org/protobuf/types/known/timestamppb",
	"google.golang.org/protobuf/types/known/wrapperspb",
}

// DiscoveredInitPackages holds the deterministically classified package lists
// for internal/schema/envoyv3init/init.go.
type DiscoveredInitPackages struct {
	EnvoyPackages    []string
	XDSPackages      []string
	WKTPackages      []string
	ExcludedPackages map[string]string // importPath -> reason
}

// ParseGoModRequires reads all required module -> version entries from go.mod.
func ParseGoModRequires(goModPath string) (map[string]string, error) {
	f, err := os.Open(goModPath)
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", goModPath, err)
	}
	defer f.Close()

	reqs := make(map[string]string)
	inBlock := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "require (") || line == "require(" {
			inBlock = true
			continue
		}
		if inBlock && line == ")" {
			inBlock = false
			continue
		}
		if strings.HasPrefix(line, "require ") {
			fields := strings.Fields(strings.TrimPrefix(line, "require "))
			if len(fields) >= 2 {
				reqs[fields[0]] = fields[1]
			}
			continue
		}
		if inBlock {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				reqs[fields[0]] = fields[1]
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan %q: %w", goModPath, err)
	}
	return reqs, nil
}

// ModuleDir resolves the local Go module cache directory for modPath within repoRoot.
func ModuleDir(repoRoot, modPath string) (string, error) {
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", modPath)
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go list -m %s: %w (%s)", modPath, err, strings.TrimSpace(string(out)))
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", fmt.Errorf("module %s has empty local directory", modPath)
	}
	return dir, nil
}

// DiscoverEnvoyV3InitPackages scans the pinned go-control-plane/envoy and
// cncf/xds/go modules on disk and returns the exact set of compatible packages
// for internal/schema/envoyv3init/init.go.
//
// It fails closed if any candidate package imports an external module that is
// neither present in go.mod nor explicitly listed in ExcludedExternalModulePrefixes.
func DiscoverEnvoyV3InitPackages(repoRoot string) (*DiscoveredInitPackages, error) {
	goModReqs, err := ParseGoModRequires(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		return nil, err
	}
	allowedMods := make([]string, 0, len(goModReqs))
	for mod := range goModReqs {
		allowedMods = append(allowedMods, mod)
	}
	sort.Strings(allowedMods)

	envoyDir, err := ModuleDir(repoRoot, EnvoyModulePath)
	if err != nil {
		return nil, err
	}
	xdsDir, err := ModuleDir(repoRoot, XDSModulePath)
	if err != nil {
		return nil, err
	}

	// Collect all packages and their direct imports across both modules so
	// transitive exclusions propagate accurately.
	pkgImports := make(map[string][]string)
	envoyCandidates := make(map[string]bool)
	xdsCandidates := make(map[string]bool)

	if err := scanModulePackages(envoyDir, EnvoyModulePath, func(pkg string) bool {
		return strings.HasSuffix(pkg, "/v3")
	}, pkgImports, envoyCandidates); err != nil {
		return nil, err
	}
	if err := scanModulePackages(xdsDir, XDSModulePath, func(pkg string) bool {
		return true
	}, pkgImports, xdsCandidates); err != nil {
		return nil, err
	}

	// Build reverse import graph within scanned packages and classify direct
	// external dependencies.
	excluded := make(map[string]string)
	revDeps := make(map[string][]string)
	var unknownErrors []string

	allScanned := make([]string, 0, len(pkgImports))
	for pkg := range pkgImports {
		allScanned = append(allScanned, pkg)
	}
	sort.Strings(allScanned)

	for _, pkg := range allScanned {
		for _, imp := range pkgImports[pkg] {
			if _, internal := pkgImports[imp]; internal {
				revDeps[imp] = append(revDeps[imp], pkg)
				continue
			}
			if isStdlibImport(imp) {
				continue
			}
			if matchesAnyModule(imp, allowedMods) {
				continue
			}
			if reason, ok := matchExcludedExternal(imp); ok {
				if _, already := excluded[pkg]; !already {
					excluded[pkg] = fmt.Sprintf("imports %s (%s)", imp, reason)
				}
				continue
			}
			if envoyCandidates[pkg] || xdsCandidates[pkg] {
				unknownErrors = append(unknownErrors, fmt.Sprintf("package %s imports unapproved external package %q (add module to go.mod or ExcludedExternalModulePrefixes)", pkg, imp))
			}
		}
	}

	if len(unknownErrors) > 0 {
		sort.Strings(unknownErrors)
		return nil, fmt.Errorf("unapproved external dependencies discovered:\n  - %s", strings.Join(unknownErrors, "\n  - "))
	}

	// Propagate exclusions transitively backward through in-module imports.
	queue := make([]string, 0, len(excluded))
	for pkg := range excluded {
		queue = append(queue, pkg)
	}
	sort.Strings(queue)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, parent := range revDeps[cur] {
			if _, already := excluded[parent]; !already {
				excluded[parent] = fmt.Sprintf("transitively imports excluded package %s", cur)
				queue = append(queue, parent)
			}
		}
	}

	res := &DiscoveredInitPackages{
		WKTPackages:      append([]string(nil), WellKnownTypePackages...),
		ExcludedPackages: make(map[string]string),
	}
	for pkg := range envoyCandidates {
		if reason, skip := excluded[pkg]; skip {
			res.ExcludedPackages[pkg] = reason
			continue
		}
		res.EnvoyPackages = append(res.EnvoyPackages, pkg)
	}
	for pkg := range xdsCandidates {
		if reason, skip := excluded[pkg]; skip {
			res.ExcludedPackages[pkg] = reason
			continue
		}
		res.XDSPackages = append(res.XDSPackages, pkg)
	}
	sort.Strings(res.EnvoyPackages)
	sort.Strings(res.XDSPackages)
	return res, nil
}

func scanModulePackages(
	modDir, modPath string,
	isCandidate func(pkg string) bool,
	pkgImports map[string][]string,
	candidates map[string]bool,
) error {
	fset := token.NewFileSet()
	return filepath.WalkDir(modDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			return nil
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		var goFiles []string
		hasPB := false
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			if strings.HasSuffix(name, ".pb.go") {
				hasPB = true
			}
			if strings.HasSuffix(name, ".go") {
				goFiles = append(goFiles, filepath.Join(path, name))
			}
		}
		if !hasPB {
			return nil
		}
		rel, err := filepath.Rel(modDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		pkg := modPath
		if rel != "." {
			pkg = modPath + "/" + rel
		}

		seenImp := make(map[string]bool)
		for _, gf := range goFiles {
			af, err := parser.ParseFile(fset, gf, nil, parser.ImportsOnly)
			if err != nil {
				return fmt.Errorf("parse %s: %w", gf, err)
			}
			for _, imp := range af.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				seenImp[p] = true
			}
		}
		imps := make([]string, 0, len(seenImp))
		for p := range seenImp {
			imps = append(imps, p)
		}
		sort.Strings(imps)
		pkgImports[pkg] = imps

		if isCandidate(pkg) {
			candidates[pkg] = true
		}
		return nil
	})
}

func isStdlibImport(imp string) bool {
	first, _, _ := strings.Cut(imp, "/")
	return !strings.Contains(first, ".")
}

func matchesAnyModule(imp string, mods []string) bool {
	for _, m := range mods {
		if imp == m || strings.HasPrefix(imp, m+"/") {
			return true
		}
	}
	return false
}

func matchExcludedExternal(imp string) (string, bool) {
	for prefix, reason := range ExcludedExternalModulePrefixes {
		if imp == prefix || strings.HasPrefix(imp, prefix+"/") {
			return reason, true
		}
	}
	return "", false
}

// RenderEnvoyV3InitGo renders the canonical, gofmt-formatted source for
// internal/schema/envoyv3init/init.go.
func RenderEnvoyV3InitGo(pkgs *DiscoveredInitPackages) ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintln(&buf, "// Code generated by cmd/gen-envoyv3init; DO NOT EDIT.")
	fmt.Fprintln(&buf, "//")
	fmt.Fprintln(&buf, "// Package envoyv3init registers all compatible Envoy xDS v3, CNCF xDS/UDPA,")
	fmt.Fprintln(&buf, "// and protobuf well-known descriptors into Go's init-time descriptor registry")
	fmt.Fprintln(&buf, "// so internal/schema can snapshot them once into an immutable base layer.")
	fmt.Fprintln(&buf, "//")
	fmt.Fprintln(&buf, "// Packages requiring external optional dependencies not in go.mod (such as")
	fmt.Fprintln(&buf, "// open_telemetry and prometheus client_model) are excluded; they can still be")
	fmt.Fprintln(&buf, "// supplied at runtime via --descriptor-set.")
	if len(pkgs.ExcludedPackages) > 0 {
		fmt.Fprintln(&buf, "//")
		fmt.Fprintln(&buf, "// Excluded Envoy v3 packages:")
		excl := make([]string, 0, len(pkgs.ExcludedPackages))
		for p := range pkgs.ExcludedPackages {
			excl = append(excl, p)
		}
		sort.Strings(excl)
		for _, p := range excl {
			fmt.Fprintf(&buf, "//   - %s (%s)\n", p, pkgs.ExcludedPackages[p])
		}
	}
	fmt.Fprintln(&buf, "package envoyv3init")
	fmt.Fprintln(&buf)
	fmt.Fprintln(&buf, "import (")
	fmt.Fprintln(&buf, "\t// Envoy xDS v3 packages from github.com/envoyproxy/go-control-plane/envoy.")
	for _, p := range pkgs.EnvoyPackages {
		fmt.Fprintf(&buf, "\t_ %q\n", p)
	}
	fmt.Fprintln(&buf)
	fmt.Fprintln(&buf, "\t// CNCF xDS / UDPA packages.")
	for _, p := range pkgs.XDSPackages {
		fmt.Fprintf(&buf, "\t_ %q\n", p)
	}
	fmt.Fprintln(&buf)
	fmt.Fprintln(&buf, "\t// Protobuf Well-Known Types.")
	for _, p := range pkgs.WKTPackages {
		fmt.Fprintf(&buf, "\t_ %q\n", p)
	}
	fmt.Fprintln(&buf, ")")

	return format.Source(buf.Bytes())
}
