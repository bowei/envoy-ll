// Package envoyio implements all out-of-process and network interactions with
// live Envoy instances and xDS control planes:
//   - AdminClient: HTTP/HTTPS Envoy Admin /config_dump fetcher
//   - ADSClient: Envoy xDS v3 State-of-the-World (SotW) ADS gRPC snapshot collector
//   - EnvoyValidator: external `envoy --mode validate` subprocess runner
package envoyio

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"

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

// IOError wraps a structured diag.Diagnostic (E5xxx) alongside an optional
// underlying cause error.
type IOError struct {
	Diagnostic diag.Diagnostic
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

func newIOError(code, message, hint string, cause error) *IOError {
	return &IOError{
		Diagnostic: diag.Diagnostic{
			Code:     code,
			Severity: diag.SeverityError,
			Message:  message,
			Hint:     hint,
		},
		Cause: cause,
	}
}

// IsUsageCode reports whether code maps to CLI exit code 2.
func IsUsageCode(code string) bool {
	switch code {
	case CodeInvalidAdminURL, CodeInvalidTLSConfig, CodeMissingNodeID, CodeValidatorFormatError:
		return true
	default:
		return false
	}
}

// IsEnvoyFailureCode reports whether code maps to CLI exit code 4.
func IsEnvoyFailureCode(code string) bool {
	switch code {
	case CodeAdminConnError, CodeAdminHTTPStatus, CodeAdminBodyTooLarge, CodeAdminTimeout,
		CodeADSStreamError, CodeADSTimeout,
		CodeValidatorBinNotFound, CodeValidatorTimeout, CodeValidatorExecError:
		return true
	default:
		return false
	}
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
		return nil, newIOError(
			CodeInvalidTLSConfig,
			fmt.Sprintf("failed to read CA certificate file %q: %v", caCertPath, err),
			"verify that --ca-cert points to a readable PEM certificate bundle",
			err,
		)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, newIOError(
			CodeInvalidTLSConfig,
			fmt.Sprintf("CA certificate file %q contains no valid PEM certificates", caCertPath),
			"provide a valid PEM-encoded CA certificate bundle via --ca-cert",
			nil,
		)
	}
	cfg.RootCAs = pool
	return cfg, nil
}

func isDeadlineExceeded(err error, ctx context.Context) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
}

func isTLSError(err error) bool {
	var certErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invErr x509.CertificateInvalidError
	var recErr tls.RecordHeaderError
	if errors.As(err, &certErr) || errors.As(err, &hostErr) || errors.As(err, &invErr) || errors.As(err, &recErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "x509:") || strings.Contains(msg, "tls:")
}
