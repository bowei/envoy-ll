// Package pinning implements build-time parsing, validation, and Go package
// discovery for build/envoy-version.env and internal/schema/envoyv3init.
package pinning

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/envoy-little-lang/ell/internal/envoyver"
)

type fieldRule uint8

const (
	ruleAPIv3 fieldRule = iota
	ruleSemver
	ruleHex40
	ruleImage
	ruleProtoc
	ruleHex64
)

type manifestField struct {
	envKey string
	ptr    func(*envoyver.Manifest) *string
	rule   fieldRule
}

var manifestFields = []manifestField{
	{"ENVOY_API_VERSION", func(m *envoyver.Manifest) *string { return &m.APIVersion }, ruleAPIv3},
	{"GO_CONTROL_PLANE_ENVOY_VERSION", func(m *envoyver.Manifest) *string { return &m.GoControlPlaneEnvoyVersion }, ruleSemver},
	{"CNCF_XDS_VERSION", func(m *envoyver.Manifest) *string { return &m.CNCFXDSVersion }, ruleSemver},
	{"PROTOBUF_VERSION", func(m *envoyver.Manifest) *string { return &m.ProtobufVersion }, ruleSemver},
	{"PGV_VERSION", func(m *envoyver.Manifest) *string { return &m.PGVVersion }, ruleSemver},
	{"CEL_EXPR_VERSION", func(m *envoyver.Manifest) *string { return &m.CELExprVersion }, ruleSemver},
	{"ENVOY_PROTO_COMMIT", func(m *envoyver.Manifest) *string { return &m.EnvoyProtoCommit }, ruleHex40},
	{"CNCF_XDS_COMMIT", func(m *envoyver.Manifest) *string { return &m.CNCFXDSCommit }, ruleHex40},
	{"GOOGLEAPIS_PROTO_COMMIT", func(m *envoyver.Manifest) *string { return &m.GoogleapisProtoCommit }, ruleHex40},
	{"GRPC_PROTO_COMMIT", func(m *envoyver.Manifest) *string { return &m.GRPCProtoCommit }, ruleHex40},
	{"ENVOY_RELEASE_VERSION", func(m *envoyver.Manifest) *string { return &m.EnvoyReleaseVersion }, ruleSemver},
	{"ENVOY_DOCS_VERSION", func(m *envoyver.Manifest) *string { return &m.EnvoyDocsVersion }, ruleSemver},
	{"ENVOY_IMAGE", func(m *envoyver.Manifest) *string { return &m.EnvoyImage }, ruleImage},
	{"PROTOC_VERSION", func(m *envoyver.Manifest) *string { return &m.ProtocVersion }, ruleProtoc},
	{"PROTOC_SHA256_LINUX_X86_64", func(m *envoyver.Manifest) *string { return &m.ProtocSHA256LinuxX8664 }, ruleHex64},
	{"PROTOC_SHA256_LINUX_AARCH64", func(m *envoyver.Manifest) *string { return &m.ProtocSHA256LinuxAArch64 }, ruleHex64},
	{"PROTOC_SHA256_DARWIN_ARM64", func(m *envoyver.Manifest) *string { return &m.ProtocSHA256DarwinARM64 }, ruleHex64},
	{"PROTOC_SHA256_DARWIN_X86_64", func(m *envoyver.Manifest) *string { return &m.ProtocSHA256DarwinX8664 }, ruleHex64},
}

var (
	reHex40  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reHex64  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reImage  = regexp.MustCompile(`^[^\s@]+@sha256:[0-9a-f]{64}$`)
	reSemver = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+`)
	reProtoc = regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+)?$`)
)

// ParseEnvFile reads and validates a build/envoy-version.env manifest from disk.
func ParseEnvFile(path string) (envoyver.Manifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return envoyver.Manifest{}, fmt.Errorf("open %q: %w", path, err)
	}
	defer f.Close()
	return ParseEnv(f)
}

// ParseEnv parses and validates KEY=VALUE entries from r.
func ParseEnv(r io.Reader) (envoyver.Manifest, error) {
	kv := make(map[string]string)
	sc := bufio.NewScanner(r)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return envoyver.Manifest{}, fmt.Errorf("line %d: expected KEY=VALUE, got %q", lineNo, line)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" {
			return envoyver.Manifest{}, fmt.Errorf("line %d: empty key", lineNo)
		}
		if _, dup := kv[k]; dup {
			return envoyver.Manifest{}, fmt.Errorf("line %d: duplicate key %q", lineNo, k)
		}
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		kv[k] = v
	}
	if err := sc.Err(); err != nil {
		return envoyver.Manifest{}, err
	}

	var m envoyver.Manifest
	known := make(map[string]*string, len(manifestFields))
	for _, f := range manifestFields {
		known[f.envKey] = f.ptr(&m)
	}
	for k, v := range kv {
		dst, ok := known[k]
		if !ok {
			return envoyver.Manifest{}, fmt.Errorf("unknown manifest key %q", k)
		}
		*dst = v
	}

	if err := ValidateManifest(m); err != nil {
		return envoyver.Manifest{}, err
	}
	return m, nil
}

// ValidateManifest checks that all required fields in m are populated and well-formed.
func ValidateManifest(m envoyver.Manifest) error {
	for _, f := range manifestFields {
		val := *f.ptr(&m)
		switch f.rule {
		case ruleAPIv3:
			if val != "v3" {
				return fmt.Errorf("%s must be \"v3\", got %q", f.envKey, val)
			}
		case ruleSemver:
			if !reSemver.MatchString(val) {
				return fmt.Errorf("%s=%q must be a semver tag starting with 'v'", f.envKey, val)
			}
		case ruleHex40:
			if !reHex40.MatchString(val) {
				return fmt.Errorf("%s=%q must be a 40-char lowercase git SHA", f.envKey, val)
			}
		case ruleImage:
			if !reImage.MatchString(val) {
				return fmt.Errorf("%s=%q must be digest-pinned (<repo>:<tag>@sha256:<64-hex>)", f.envKey, val)
			}
		case ruleProtoc:
			if !reProtoc.MatchString(val) {
				return fmt.Errorf("%s=%q must be a numeric release version (e.g., 35.1)", f.envKey, val)
			}
		case ruleHex64:
			if !reHex64.MatchString(val) {
				return fmt.Errorf("%s=%q must be a 64-char lowercase SHA-256 hex digest", f.envKey, val)
			}
		}
	}
	return nil
}

// WriteOrCheckFile either verifies outPath equals content (when checkOnly is
// true) or creates parent directories and writes content to outPath.
func WriteOrCheckFile(outPath string, content []byte, checkOnly bool, outOfDateMsg string) error {
	if checkOnly {
		existing, err := os.ReadFile(outPath)
		if err != nil {
			return fmt.Errorf("reading %s: %w", outPath, err)
		}
		if !bytes.Equal(existing, content) {
			return fmt.Errorf("%s", outOfDateMsg)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return fmt.Errorf("creating directory for %s: %w", outPath, err)
	}
	if err := os.WriteFile(outPath, content, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", outPath, err)
	}
	return nil
}
