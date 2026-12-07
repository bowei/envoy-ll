package decompiler

import (
	"fmt"

	"github.com/envoy-little-lang/ell/internal/diag"
)

// Component 4 diagnostic codes (strictly within the 4000-4999 namespace per
// Proposal 04 §3.2; I4001 and I4002 are intentionally retired/unassigned).
const (
	CodeRegistryInitFailed      = "E4001"
	CodeContextCanceled         = "E4002"
	CodeUnsupportedWireFormat   = "E4003"
	CodeAmbiguousAutoFormat     = "E4004"
	CodeWireDecodeFailed        = "E4005"
	CodeMalformedConfigDump     = "E4006"
	CodeNilEnvelope             = "E4007"
	CodeCorruptRegisteredAny    = "E4008"
	CodeCorruptUnknownWireBytes = "E4009"
	CodeEmptyInput              = "E4010"
	CodeUnconsumedOverlay       = "E4099"

	CodeNonCanonicalName     = "W4001"
	CodeDeprecatedField      = "W4002"
	CodeUnregisteredJSONAny  = "W4003"
	CodeUnregisteredRawAny   = "W4004"
	CodeRedactedSecret       = "W4005"
	CodeUnknownWireFields    = "W4006"
	CodeMissingEDSSection     = "W4007"
	CodeUnmappedConfigDump    = "W4008"
	CodeUnmatchedYAMLComments = "W4009"

	CodeConfigDumpMetadataProjected = "I4003"
	CodeNonTier1TypedResource       = "I4004"
	CodeNoSugarActive               = "I4005"
)

func diagErr(code, protoPath, hint, format string, args ...any) diag.Diagnostic {
	return diag.Diagnostic{
		Code:      code,
		Severity:  diag.SeverityError,
		Message:   fmt.Sprintf(format, args...),
		ProtoPath: protoPath,
		Hint:      hint,
	}
}

func diagWarn(code, protoPath, hint, format string, args ...any) diag.Diagnostic {
	return diag.Diagnostic{
		Code:      code,
		Severity:  diag.SeverityWarning,
		Message:   fmt.Sprintf(format, args...),
		ProtoPath: protoPath,
		Hint:      hint,
	}
}

func diagInfo(code, protoPath, hint, format string, args ...any) diag.Diagnostic {
	return diag.Diagnostic{
		Code:      code,
		Severity:  diag.SeverityInfo,
		Message:   fmt.Sprintf(format, args...),
		ProtoPath: protoPath,
		Hint:      hint,
	}
}
