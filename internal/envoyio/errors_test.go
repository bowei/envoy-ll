package envoyio

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
)

func TestClassifyCodeAndHelpers(t *testing.T) {
	tests := []struct {
		code string
		want ErrorCategory
	}{
		{CodeInvalidAdminURL, CategoryUsage},
		{CodeInvalidTLSConfig, CategoryUsage},
		{CodeMissingNodeID, CategoryUsage},
		{CodeValidatorFormatError, CategoryUsage},
		{CodeValidatorRejected, CategoryConfigRejection},
		{CodeAdminConnError, CategoryEnvoyFailure},
		{CodeAdminHTTPStatus, CategoryEnvoyFailure},
		{CodeAdminBodyTooLarge, CategoryEnvoyFailure},
		{CodeAdminTimeout, CategoryEnvoyFailure},
		{CodeADSStreamError, CategoryEnvoyFailure},
		{CodeADSTimeout, CategoryEnvoyFailure},
		{CodeValidatorBinNotFound, CategoryEnvoyFailure},
		{CodeValidatorTimeout, CategoryEnvoyFailure},
		{CodeValidatorExecError, CategoryEnvoyFailure},
		{CodeWarnMixedConfigDump, CategoryNone},
		{CodeWarnADSPartial, CategoryNone},
		{CodeWarnADSUnregistered, CategoryNone},
		{CodeInfoValidateOK, CategoryNone},
		{"E3001", CategoryNone},
	}

	for _, tc := range tests {
		got := ClassifyCode(tc.code)
		if got != tc.want {
			t.Errorf("ClassifyCode(%q) = %v, want %v", tc.code, got, tc.want)
		}
		if IsUsageCode(tc.code) != (tc.want == CategoryUsage) {
			t.Errorf("IsUsageCode(%q) mismatch", tc.code)
		}
		if IsConfigRejectionCode(tc.code) != (tc.want == CategoryConfigRejection) {
			t.Errorf("IsConfigRejectionCode(%q) mismatch", tc.code)
		}
		if IsEnvoyFailureCode(tc.code) != (tc.want == CategoryEnvoyFailure) {
			t.Errorf("IsEnvoyFailureCode(%q) mismatch", tc.code)
		}
	}
}

func TestClassifyDiagnosticsPrecedence(t *testing.T) {
	// Usage (exit 2) > EnvoyFailure (exit 4) > ConfigRejection (exit 1) > None
	cases := []struct {
		name  string
		diags []diag.Diagnostic
		want  ErrorCategory
	}{
		{
			name: "empty",
			want: CategoryNone,
		},
		{
			name: "warnings_and_info_only",
			diags: []diag.Diagnostic{
				{Code: CodeWarnMixedConfigDump, Severity: diag.SeverityWarning},
				{Code: CodeInfoValidateOK, Severity: diag.SeverityInfo},
			},
			want: CategoryNone,
		},
		{
			name: "config_rejection_only",
			diags: []diag.Diagnostic{
				{Code: CodeValidatorRejected, Severity: diag.SeverityError},
			},
			want: CategoryConfigRejection,
		},
		{
			name: "envoy_failure_beats_config_rejection",
			diags: []diag.Diagnostic{
				{Code: CodeValidatorRejected, Severity: diag.SeverityError},
				{Code: CodeAdminTimeout, Severity: diag.SeverityError},
			},
			want: CategoryEnvoyFailure,
		},
		{
			name: "usage_beats_envoy_failure_and_rejection",
			diags: []diag.Diagnostic{
				{Code: CodeValidatorRejected, Severity: diag.SeverityError},
				{Code: CodeADSStreamError, Severity: diag.SeverityError},
				{Code: CodeValidatorFormatError, Severity: diag.SeverityError},
			},
			want: CategoryUsage,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyDiagnostics(tc.diags); got != tc.want {
				t.Fatalf("ClassifyDiagnostics() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIOErrorAndClassifyError(t *testing.T) {
	cause := errors.New("boom")
	ioErr := &IOError{
		Diagnostic: diag.Errorf(CodeInvalidTLSConfig, diag.Span{}, "bad cert"),
		Category:   CategoryUsage,
		Cause:      cause,
	}
	if !errors.Is(ioErr, cause) {
		t.Fatalf("expected Unwrap() to expose cause")
	}
	if got := ClassifyError(ioErr); got != CategoryUsage {
		t.Fatalf("ClassifyError() = %v, want %v", got, CategoryUsage)
	}
	if got := ClassifyError(errors.New("plain")); got != CategoryNone {
		t.Fatalf("ClassifyError(plain) = %v, want CategoryNone", got)
	}
	if got := ClassifyError(nil); got != CategoryNone {
		t.Fatalf("ClassifyError(nil) = %v, want CategoryNone", got)
	}
	if ioErr.Error() == "" {
		t.Fatalf("expected non-empty Error() string")
	}
	if CategoryUsage.String() != "usage" || CategoryConfigRejection.String() != "config_rejection" || CategoryEnvoyFailure.String() != "envoy_failure" || CategoryNone.String() != "none" {
		t.Fatalf("unexpected ErrorCategory.String() output")
	}
}

func TestBuildTLSConfigErrors(t *testing.T) {
	// Missing file -> E5004
	_, err := buildTLSConfig(filepath.Join(t.TempDir(), "missing.pem"))
	if err == nil {
		t.Fatalf("expected error for missing CA cert file")
	}
	var ioErr *IOError
	if !errors.As(err, &ioErr) || ioErr.Diagnostic.Code != CodeInvalidTLSConfig || ioErr.Category != CategoryUsage {
		t.Fatalf("unexpected error: %v", err)
	}

	// Corrupt PEM -> E5004
	badPEM := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(badPEM, []byte("not-a-pem-cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = buildTLSConfig(badPEM)
	if !errors.As(err, &ioErr) || ioErr.Diagnostic.Code != CodeInvalidTLSConfig || ioErr.Category != CategoryUsage {
		t.Fatalf("unexpected error for invalid PEM: %v", err)
	}
}
