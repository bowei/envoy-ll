// Package envoyio implements all out-of-process and network interactions with
// live Envoy instances and xDS control planes:
//   - AdminClient: HTTP/HTTPS Envoy Admin /config_dump fetcher
//   - ADSClient: Envoy xDS v3 State-of-the-World (SotW) ADS gRPC snapshot collector
//   - EnvoyValidator: external `envoy --mode validate` subprocess runner
package envoyio

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"

	"github.com/envoy-little-lang/ell/internal/diag"
)

// Diagnostic codes owned by internal/envoyio (Proposal 05 §3.5).
const (
	// Usage / configuration errors (Exit 2).
	CodeInvalidAdminURL      = "E5003"
	CodeInvalidTLSConfig     = "E5004"
	CodeMissingNodeID        = "E5005"
	CodeValidatorFormatError = "E5201"

	// Live Envoy Admin HTTP / ADS gRPC runtime failures (Exit 4).
	CodeAdminConnError    = "E5101"
	CodeAdminHTTPStatus   = "E5102"
	CodeAdminBodyTooLarge = "E5103"
	CodeAdminTimeout      = "E5104"
	CodeADSStreamError    = "E5105"
	CodeADSTimeout        = "E5106"

	// Live Envoy validator subprocess outcomes.
	CodeValidatorBinNotFound = "E5202" // Exit 4
	CodeValidatorRejected    = "E5203" // Exit 1 (configuration validation failure)
	CodeValidatorTimeout     = "E5204" // Exit 4
	CodeValidatorExecError   = "E5205" // Exit 4

	// Warnings and informational diagnostics (Exit 0).
	CodeWarnMixedConfigDump = "W5101"
	CodeWarnADSPartial      = "W5102"
	CodeWarnADSUnregistered = "W5103"
	CodeInfoValidateOK      = "I5201"
)

// ErrorCategory classifies an envoyio diagnostic or error so internal/cli can
// map it deterministically to canonical exit codes (1, 2, or 4).
type ErrorCategory uint8

const (
	// CategoryNone indicates no error (success, warning, or info).
	CategoryNone ErrorCategory = iota
	// CategoryUsage maps to CLI exit code 2 (invalid URL/TLS/NodeID/format).
	CategoryUsage
	// CategoryConfigRejection maps to CLI exit code 1 (Envoy rejected config).
	CategoryConfigRejection
	// CategoryEnvoyFailure maps to CLI exit code 4 (network/timeout/missing-binary/crash).
	CategoryEnvoyFailure
)

// String returns the canonical human-readable name of the error category.
func (c ErrorCategory) String() string {
	switch c {
	case CategoryNone:
		return "none"
	case CategoryUsage:
		return "usage"
	case CategoryConfigRejection:
		return "config_rejection"
	case CategoryEnvoyFailure:
		return "envoy_failure"
	default:
		return "unknown"
	}
}

// IOError wraps a structured diag.Diagnostic (E5xxx) alongside its exit-code
// classification category and optional underlying cause.
type IOError struct {
	Diagnostic diag.Diagnostic
	Category   ErrorCategory
	Cause      error
}

// Error implements the error interface.
func (e *IOError) Error() string {
	if e == nil {
		return "<nil>"
	}
	return e.Diagnostic.String()
}

// Unwrap returns the underlying cause error, if any.
func (e *IOError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ClassifyCode maps an envoyio diagnostic code to its ErrorCategory.
func ClassifyCode(code string) ErrorCategory {
	switch code {
	case CodeInvalidAdminURL, CodeInvalidTLSConfig, CodeMissingNodeID, CodeValidatorFormatError:
		return CategoryUsage
	case CodeValidatorRejected:
		return CategoryConfigRejection
	case CodeAdminConnError, CodeAdminHTTPStatus, CodeAdminBodyTooLarge, CodeAdminTimeout,
		CodeADSStreamError, CodeADSTimeout,
		CodeValidatorBinNotFound, CodeValidatorTimeout, CodeValidatorExecError:
		return CategoryEnvoyFailure
	default:
		return CategoryNone
	}
}

// IsUsageCode reports whether code maps to CLI exit code 2.
func IsUsageCode(code string) bool {
	return ClassifyCode(code) == CategoryUsage
}

// IsConfigRejectionCode reports whether code maps to CLI exit code 1.
func IsConfigRejectionCode(code string) bool {
	return ClassifyCode(code) == CategoryConfigRejection
}

// IsEnvoyFailureCode reports whether code maps to CLI exit code 4.
func IsEnvoyFailureCode(code string) bool {
	return ClassifyCode(code) == CategoryEnvoyFailure
}

// ClassifyDiagnostics returns the highest-precedence ErrorCategory present in
// diags following Proposal 05 §2.2 exit-code precedence:
// CategoryUsage (exit 2) > CategoryEnvoyFailure (exit 4) > CategoryConfigRejection (exit 1).
func ClassifyDiagnostics(diags []diag.Diagnostic) ErrorCategory {
	var hasEnvoyFailure bool
	var hasConfigRejection bool
	for _, d := range diags {
		if d.Severity != diag.SeverityError {
			continue
		}
		switch ClassifyCode(d.Code) {
		case CategoryUsage:
			return CategoryUsage
		case CategoryEnvoyFailure:
			hasEnvoyFailure = true
		case CategoryConfigRejection:
			hasConfigRejection = true
		}
	}
	if hasEnvoyFailure {
		return CategoryEnvoyFailure
	}
	if hasConfigRejection {
		return CategoryConfigRejection
	}
	return CategoryNone
}

// ClassifyError extracts the ErrorCategory from an error (if it is an *IOError).
func ClassifyError(err error) ErrorCategory {
	if err == nil {
		return CategoryNone
	}
	var ioErr *IOError
	if errors.As(err, &ioErr) {
		if ioErr.Category != CategoryNone {
			return ioErr.Category
		}
		return ClassifyCode(ioErr.Diagnostic.Code)
	}
	return CategoryNone
}

// buildTLSConfig constructs a TLS 1.2+ configuration, optionally loading a custom
// PEM CA certificate bundle from caCertPath into an isolated x509.CertPool.
func buildTLSConfig(caCertPath string) (*tls.Config, error) {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
	}
	if caCertPath == "" {
		return cfg, nil
	}
	pemBytes, err := os.ReadFile(caCertPath)
	if err != nil {
		return nil, &IOError{
			Diagnostic: diag.Diagnostic{
				Code:     CodeInvalidTLSConfig,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("failed to read CA certificate file %q: %v", caCertPath, err),
				Hint:     "verify that --ca-cert points to a readable PEM certificate bundle",
			},
			Category: CategoryUsage,
			Cause:    err,
		}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, &IOError{
			Diagnostic: diag.Diagnostic{
				Code:     CodeInvalidTLSConfig,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("CA certificate file %q contains no valid PEM certificates", caCertPath),
				Hint:     "provide a valid PEM-encoded CA certificate bundle via --ca-cert",
			},
			Category: CategoryUsage,
		}
	}
	cfg.RootCAs = pool
	return cfg, nil
}
