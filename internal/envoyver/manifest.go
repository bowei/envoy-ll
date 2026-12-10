// Package envoyver holds the pinned Envoy xDS v3 baseline metadata generated
// from build/envoy-version.env. Build-time manifest parsing and Go module
// discovery live in internal/envoyver/pinning so production binaries do not
// link regexp or go/* compiler packages.
package envoyver

import "fmt"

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
