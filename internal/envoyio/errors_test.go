package envoyio

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCodeClassificationHelpers(t *testing.T) {
	tests := []struct {
		code         string
		wantUsage    bool
		wantEnvoyErr bool
	}{
		{CodeInvalidAdminURL, true, false},
		{CodeInvalidTLSConfig, true, false},
		{CodeMissingNodeID, true, false},
		{CodeValidatorFormatError, true, false},
		{CodeValidatorRejected, false, false},
		{CodeAdminConnError, false, true},
		{CodeAdminHTTPStatus, false, true},
		{CodeAdminBodyTooLarge, false, true},
		{CodeAdminTimeout, false, true},
		{CodeADSStreamError, false, true},
		{CodeADSTimeout, false, true},
		{CodeValidatorBinNotFound, false, true},
		{CodeValidatorTimeout, false, true},
		{CodeValidatorExecError, false, true},
		{CodeWarnMixedConfigDump, false, false},
		{CodeWarnADSPartial, false, false},
		{CodeWarnADSUnregistered, false, false},
		{CodeInfoValidateOK, false, false},
		{"E3001", false, false},
	}

	for _, tc := range tests {
		if IsUsageCode(tc.code) != tc.wantUsage {
			t.Errorf("IsUsageCode(%q) = %v, want %v", tc.code, !tc.wantUsage, tc.wantUsage)
		}
		if IsEnvoyFailureCode(tc.code) != tc.wantEnvoyErr {
			t.Errorf("IsEnvoyFailureCode(%q) = %v, want %v", tc.code, !tc.wantEnvoyErr, tc.wantEnvoyErr)
		}
	}
}

func TestIOError(t *testing.T) {
	cause := errors.New("boom")
	ioErr := newIOError(CodeInvalidTLSConfig, "bad cert", "fix cert", cause)
	if !errors.Is(ioErr, cause) {
		t.Fatalf("expected Unwrap() to expose cause")
	}
	if !IsUsageCode(ioErr.Diagnostic.Code) {
		t.Fatalf("expected IsUsageCode(%q) == true", ioErr.Diagnostic.Code)
	}
	if ioErr.Error() == "" {
		t.Fatalf("expected non-empty Error() string")
	}
}

func TestBuildTLSConfigErrors(t *testing.T) {
	// Missing file -> E5004
	_, err := buildTLSConfig(filepath.Join(t.TempDir(), "missing.pem"))
	if err == nil {
		t.Fatalf("expected error for missing CA cert file")
	}
	var ioErr *IOError
	if !errors.As(err, &ioErr) || ioErr.Diagnostic.Code != CodeInvalidTLSConfig || !IsUsageCode(ioErr.Diagnostic.Code) {
		t.Fatalf("unexpected error: %v", err)
	}

	// Corrupt PEM -> E5004
	badPEM := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(badPEM, []byte("not-a-pem-cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = buildTLSConfig(badPEM)
	if !errors.As(err, &ioErr) || ioErr.Diagnostic.Code != CodeInvalidTLSConfig || !IsUsageCode(ioErr.Diagnostic.Code) {
		t.Fatalf("unexpected error for invalid PEM: %v", err)
	}
}
