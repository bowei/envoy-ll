// Package envoyver holds the pinned Envoy xDS v3 baseline metadata generated
// from build/envoy-version.env, along with a zero-dependency parser and
// validator for the manifest file.
package envoyver

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// Manifest represents the parsed contents of build/envoy-version.env.
type Manifest struct {
	APIVersion                 string
	GoControlPlaneEnvoyVersion string
	CNCFXDSVersion             string
	ProtobufVersion            string
	PGVVersion                 string
	CELExprVersion             string

	EnvoyProtoCommit      string
	CNCFXDSCommit         string
	GoogleapisProtoCommit string
	GRPCProtoCommit       string

	EnvoyReleaseVersion string
	EnvoyDocsVersion    string
	EnvoyImage          string

	ProtocVersion            string
	ProtocSHA256LinuxX8664   string
	ProtocSHA256LinuxAArch64 string
	ProtocSHA256DarwinARM64  string
	ProtocSHA256DarwinX8664  string
}

var (
	reHex40  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reHex64  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reImage  = regexp.MustCompile(`^[^\s@]+@sha256:[0-9a-f]{64}$`)
	reSemver = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+`)
	reProtoc = regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+)?$`)
)

// ParseEnvFile reads and validates a build/envoy-version.env manifest from disk.
func ParseEnvFile(path string) (Manifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("open %q: %w", path, err)
	}
	defer f.Close()
	return ParseEnv(f)
}

// ParseEnv parses and validates KEY=VALUE entries from r.
func ParseEnv(r io.Reader) (Manifest, error) {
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
			return Manifest{}, fmt.Errorf("line %d: expected KEY=VALUE, got %q", lineNo, line)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" {
			return Manifest{}, fmt.Errorf("line %d: empty key", lineNo)
		}
		if _, dup := kv[k]; dup {
			return Manifest{}, fmt.Errorf("line %d: duplicate key %q", lineNo, k)
		}
		// Strip optional matching surrounding quotes.
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		kv[k] = v
	}
	if err := sc.Err(); err != nil {
		return Manifest{}, err
	}

	known := map[string]*string{}
	m := Manifest{}
	known["ENVOY_API_VERSION"] = &m.APIVersion
	known["GO_CONTROL_PLANE_ENVOY_VERSION"] = &m.GoControlPlaneEnvoyVersion
	known["CNCF_XDS_VERSION"] = &m.CNCFXDSVersion
	known["PROTOBUF_VERSION"] = &m.ProtobufVersion
	known["PGV_VERSION"] = &m.PGVVersion
	known["CEL_EXPR_VERSION"] = &m.CELExprVersion
	known["ENVOY_PROTO_COMMIT"] = &m.EnvoyProtoCommit
	known["CNCF_XDS_COMMIT"] = &m.CNCFXDSCommit
	known["GOOGLEAPIS_PROTO_COMMIT"] = &m.GoogleapisProtoCommit
	known["GRPC_PROTO_COMMIT"] = &m.GRPCProtoCommit
	known["ENVOY_RELEASE_VERSION"] = &m.EnvoyReleaseVersion
	known["ENVOY_DOCS_VERSION"] = &m.EnvoyDocsVersion
	known["ENVOY_IMAGE"] = &m.EnvoyImage
	known["PROTOC_VERSION"] = &m.ProtocVersion
	known["PROTOC_SHA256_LINUX_X86_64"] = &m.ProtocSHA256LinuxX8664
	known["PROTOC_SHA256_LINUX_AARCH64"] = &m.ProtocSHA256LinuxAArch64
	known["PROTOC_SHA256_DARWIN_ARM64"] = &m.ProtocSHA256DarwinARM64
	known["PROTOC_SHA256_DARWIN_X86_64"] = &m.ProtocSHA256DarwinX8664

	for k, v := range kv {
		dst, ok := known[k]
		if !ok {
			return Manifest{}, fmt.Errorf("unknown manifest key %q", k)
		}
		*dst = v
	}

	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// Validate checks that all required fields in m are populated and well-formed.
func (m Manifest) Validate() error {
	if m.APIVersion != "v3" {
		return fmt.Errorf("ENVOY_API_VERSION must be \"v3\", got %q", m.APIVersion)
	}
	for _, item := range []struct {
		name, val string
	}{
		{"GO_CONTROL_PLANE_ENVOY_VERSION", m.GoControlPlaneEnvoyVersion},
		{"CNCF_XDS_VERSION", m.CNCFXDSVersion},
		{"PROTOBUF_VERSION", m.ProtobufVersion},
		{"PGV_VERSION", m.PGVVersion},
		{"CEL_EXPR_VERSION", m.CELExprVersion},
		{"ENVOY_RELEASE_VERSION", m.EnvoyReleaseVersion},
		{"ENVOY_DOCS_VERSION", m.EnvoyDocsVersion},
	} {
		if !reSemver.MatchString(item.val) {
			return fmt.Errorf("%s=%q must be a semver tag starting with 'v'", item.name, item.val)
		}
	}
	for _, item := range []struct {
		name, val string
	}{
		{"ENVOY_PROTO_COMMIT", m.EnvoyProtoCommit},
		{"CNCF_XDS_COMMIT", m.CNCFXDSCommit},
		{"GOOGLEAPIS_PROTO_COMMIT", m.GoogleapisProtoCommit},
		{"GRPC_PROTO_COMMIT", m.GRPCProtoCommit},
	} {
		if !reHex40.MatchString(item.val) {
			return fmt.Errorf("%s=%q must be a 40-char lowercase git SHA", item.name, item.val)
		}
	}
	if !reImage.MatchString(m.EnvoyImage) {
		return fmt.Errorf("ENVOY_IMAGE=%q must be digest-pinned (<repo>:<tag>@sha256:<64-hex>)", m.EnvoyImage)
	}
	if !reProtoc.MatchString(m.ProtocVersion) {
		return fmt.Errorf("PROTOC_VERSION=%q must be a numeric release version (e.g., 35.1)", m.ProtocVersion)
	}
	for _, item := range []struct {
		name, val string
	}{
		{"PROTOC_SHA256_LINUX_X86_64", m.ProtocSHA256LinuxX8664},
		{"PROTOC_SHA256_LINUX_AARCH64", m.ProtocSHA256LinuxAArch64},
		{"PROTOC_SHA256_DARWIN_ARM64", m.ProtocSHA256DarwinARM64},
		{"PROTOC_SHA256_DARWIN_X86_64", m.ProtocSHA256DarwinX8664},
	} {
		if !reHex64.MatchString(item.val) {
			return fmt.Errorf("%s=%q must be a 64-char lowercase SHA-256 hex digest", item.name, item.val)
		}
	}
	return nil
}

// DisplayVersion returns the canonical human-readable Envoy API version label
// shown by `ell version`.
func DisplayVersion() string {
	return fmt.Sprintf("%s (envoy %s / go-control-plane/envoy %s)", APIVersion, EnvoyReleaseVersion, GoControlPlaneEnvoyVersion)
}

// ShortEnvoyProtoCommit returns the 12-character abbreviated Envoy proto commit SHA.
func ShortEnvoyProtoCommit() string {
	if len(EnvoyProtoCommit) > 12 {
		return EnvoyProtoCommit[:12]
	}
	return EnvoyProtoCommit
}
