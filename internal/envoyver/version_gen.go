// Code generated from build/envoy-version.env by cmd/gen-envoy-pins; DO NOT EDIT.

package envoyver

const (
	APIVersion                 = "v3"
	GoControlPlaneEnvoyVersion = "v1.40.0"
	CNCFXDSVersion             = "v0.0.0-20260202195803-dba9d589def2"
	ProtobufVersion            = "v1.36.12"
	PGVVersion                 = "v1.3.3"
	CELExprVersion             = "v0.25.3"

	EnvoyProtoCommit      = "37b04b2316a368523cc1a547a888b8780e388e64"
	CNCFXDSCommit         = "dba9d589def2cd10099a3a64887d859188c2f57a"
	GoogleapisProtoCommit = "fe631592a02195dc8e308f94aa5c38b289258541"
	GRPCProtoCommit       = "a0515b76877ff1298b0f430198043705a216541d"

	EnvoyReleaseVersion = "v1.40.0"
	EnvoyDocsVersion    = "v1.40.0"
	EnvoyImage          = "docker.io/envoyproxy/envoy:v1.40.0@sha256:459f2a6404c340fe6afccd69d85527012d47f3c036765493e6f8f3113fa384de"

	ProtocVersion            = "35.1"
	ProtocSHA256LinuxX8664   = "6930ebf62bd4ea607b98fff052596c6ee564b9835b4ce172c75a3f53ae9d91b7"
	ProtocSHA256LinuxAArch64 = "01bf9d08808c7f96678b63f4bd8efa559bb4f83d5a7a270d5edaf507f9d5d9cf"
	ProtocSHA256DarwinARM64  = "193289af0470c6a1aada357d4fba0bbf8d78bfaac8b5e42ca30af2ef75583de2"
	ProtocSHA256DarwinX8664  = "537d73604a344ded6fc94e98e07e529d4fe3e4a0b09e59905353950fafc2a1f7"
)

// Current returns the compile-time Envoy version manifest baked into this binary.
func Current() Manifest {
	return Manifest{
		APIVersion:                 APIVersion,
		GoControlPlaneEnvoyVersion: GoControlPlaneEnvoyVersion,
		CNCFXDSVersion:             CNCFXDSVersion,
		ProtobufVersion:            ProtobufVersion,
		PGVVersion:                 PGVVersion,
		CELExprVersion:             CELExprVersion,
		EnvoyProtoCommit:           EnvoyProtoCommit,
		CNCFXDSCommit:              CNCFXDSCommit,
		GoogleapisProtoCommit:      GoogleapisProtoCommit,
		GRPCProtoCommit:            GRPCProtoCommit,
		EnvoyReleaseVersion:        EnvoyReleaseVersion,
		EnvoyDocsVersion:           EnvoyDocsVersion,
		EnvoyImage:                 EnvoyImage,
		ProtocVersion:              ProtocVersion,
		ProtocSHA256LinuxX8664:     ProtocSHA256LinuxX8664,
		ProtocSHA256LinuxAArch64:   ProtocSHA256LinuxAArch64,
		ProtocSHA256DarwinARM64:    ProtocSHA256DarwinARM64,
		ProtocSHA256DarwinX8664:    ProtocSHA256DarwinX8664,
	}
}
