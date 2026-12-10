package envoyver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/envoyver"
	"github.com/envoy-little-lang/ell/internal/envoyver/pinning"
	"github.com/envoy-little-lang/ell/internal/protodocs"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return root
}

func TestEnvoyVersionManifestLockstep(t *testing.T) {
	root := repoRoot(t)

	// 1. build/envoy-version.env must parse cleanly and match generated envoyver.Current().
	manifestPath := filepath.Join(root, "build", "envoy-version.env")
	fromDisk, err := pinning.ParseEnvFile(manifestPath)
	if err != nil {
		t.Fatalf("ParseEnvFile(%s): %v", manifestPath, err)
	}
	current := envoyver.Current()
	if fromDisk != current {
		t.Fatalf("internal/envoyver/version_gen.go is out of sync with build/envoy-version.env (run 'make gen-envoy')\ndisk:    %+v\ncurrent: %+v", fromDisk, current)
	}

	// 2. go.mod required versions must match build/envoy-version.env exactly.
	reqs, err := pinning.ParseGoModRequires(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatalf("ParseGoModRequires: %v", err)
	}
	wantModules := map[string]string{
		"github.com/envoyproxy/go-control-plane/envoy": current.GoControlPlaneEnvoyVersion,
		"github.com/cncf/xds/go":                       current.CNCFXDSVersion,
		"google.golang.org/protobuf":                   current.ProtobufVersion,
		"github.com/envoyproxy/protoc-gen-validate":    current.PGVVersion,
		"cel.dev/expr":                                 current.CELExprVersion,
	}
	for mod, wantVer := range wantModules {
		gotVer, ok := reqs[mod]
		if !ok {
			t.Errorf("go.mod missing required module %q (manifest wants %s)", mod, wantVer)
			continue
		}
		if gotVer != wantVer {
			t.Errorf("go.mod %s = %q, build/envoy-version.env wants %q", mod, gotVer, wantVer)
		}
	}

	// 3. Bundled protodocs metadata and source provenance must match build/envoy-version.env.
	idx, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("protodocs.Bundled(): %v", err)
	}
	if idx.EnvoyVersion != current.GoControlPlaneEnvoyVersion {
		t.Errorf("protodocs.EnvoyVersion = %q, want %q (run 'make gen-envoy')", idx.EnvoyVersion, current.GoControlPlaneEnvoyVersion)
	}
	if idx.EnvoyReleaseVersion != current.EnvoyReleaseVersion {
		t.Errorf("protodocs.EnvoyReleaseVersion = %q, want %q (run 'make gen-envoy')", idx.EnvoyReleaseVersion, current.EnvoyReleaseVersion)
	}
	if idx.EnvoyDocsVersion != current.EnvoyDocsVersion {
		t.Errorf("protodocs.EnvoyDocsVersion = %q, want %q (run 'make gen-envoy')", idx.EnvoyDocsVersion, current.EnvoyDocsVersion)
	}
	wantSources := map[string]string{
		"envoy":      current.EnvoyProtoCommit,
		"xds":        current.CNCFXDSCommit,
		"googleapis": current.GoogleapisProtoCommit,
		"grpc":       current.GRPCProtoCommit,
		"pgv":        current.PGVVersion,
		"cel":        current.CELExprVersion,
		"protoc":     current.ProtocVersion,
	}
	for k, wantVal := range wantSources {
		if got := idx.Sources[k]; got != wantVal {
			t.Errorf("protodocs.Sources[%q] = %q, want %q (run 'make gen-envoy')", k, got, wantVal)
		}
	}

	// 4. Static language reference HTML must reflect the pinned Envoy versions.
	langRefPath := filepath.Join(root, "docs", "language-reference.html")
	langRefBytes, err := os.ReadFile(langRefPath)
	if err != nil {
		t.Fatalf("read %s: %v", langRefPath, err)
	}
	langRef := string(langRefBytes)
	if !strings.Contains(langRef, "Envoy "+current.EnvoyReleaseVersion) {
		t.Errorf("%s missing pinned release label %q", langRefPath, "Envoy "+current.EnvoyReleaseVersion)
	}
	if !strings.Contains(langRef, "go-control-plane/envoy "+current.GoControlPlaneEnvoyVersion) {
		t.Errorf("%s missing pinned module label %q", langRefPath, "go-control-plane/envoy "+current.GoControlPlaneEnvoyVersion)
	}
}

func TestParseEnvValidation(t *testing.T) {
	if _, err := pinning.ParseEnv(strings.NewReader("UNKNOWN_KEY=foo\n")); err == nil {
		t.Fatal("expected error for unknown manifest key")
	}
	if _, err := pinning.ParseEnv(strings.NewReader("ENVOY_API_VERSION=v2\n")); err == nil {
		t.Fatal("expected error for unsupported ENVOY_API_VERSION")
	}
	if got := envoyver.DisplayVersion(); !strings.Contains(got, envoyver.EnvoyReleaseVersion) || !strings.Contains(got, envoyver.GoControlPlaneEnvoyVersion) {
		t.Errorf("DisplayVersion() = %q missing pinned versions", got)
	}
	if got := envoyver.ShortEnvoyProtoCommit(); len(got) != 12 {
		t.Errorf("ShortEnvoyProtoCommit() = %q (len %d), want len 12", got, len(got))
	}
}
