package envoyio

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
)

const (
	helperEnvMode     = "ELL_TEST_ENVOY_MODE"
	helperEnvTmpTrack = "ELL_TEST_ENVOY_TMP_TRACK"
)

// TestHelperProcess is invoked as a fake `envoy` subprocess via os.Args[0].
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv(helperEnvMode)
	if mode == "" {
		return
	}

	// Parse --config-path from args after "--".
	var configPath string
	args := os.Args
	for i := 0; i < len(args); i++ {
		if args[i] == "--config-path" && i+1 < len(args) {
			configPath = args[i+1]
		}
	}

	// Record the temp file path and verify 0600 permissions if requested.
	if trackFile := os.Getenv(helperEnvTmpTrack); trackFile != "" && configPath != "" {
		info, err := os.Stat(configPath)
		perm := os.FileMode(0)
		if err == nil {
			perm = info.Mode().Perm()
		}
		_ = os.WriteFile(trackFile, []byte(fmt.Sprintf("%s|%04o", configPath, perm)), 0o600)
	}

	switch mode {
	case "ok":
		fmt.Fprintf(os.Stdout, "configuration '%s' OK\n", configPath)
		os.Exit(0)
	case "reject_pgv":
		fmt.Fprintf(os.Stderr,
			"[2026-12-07 12:00:00.000][1234][critical][main] [source/exe/main_common.cc:150] error initializing configuration '%s': Proto constraint validation failed (BootstrapValidationError.StaticResources: embedded message failed validation | caused by StaticResourcesValidationError.Clusters[0]: embedded message failed validation | caused by ClusterValidationError.ConnectTimeout: value must be greater than 0s)\n",
			configPath,
		)
		os.Exit(1)
	case "reject_unregistered":
		fmt.Fprintf(os.Stderr,
			"[2026-12-07 12:00:00.000][1234][critical][main] [source/exe/main_common.cc:150] error initializing configuration '%s': Didn't find a registered implementation for 'acme.filters.http.audit' with type URL: 'acme.filters.http.audit.v1.AuditConfig'\n",
			configPath,
		)
		os.Exit(1)
	case "reject_invalid_arg":
		fmt.Fprintf(os.Stderr,
			"[2026-12-07 12:00:00.000][1234][critical][main] [source/exe/main_common.cc:150] error initializing configuration '%s': Unable to parse JSON as proto (INVALID_ARGUMENT:(static_resources.clusters[0].lb_policy): invalid value \"BOGUS\" for type TYPE_ENUM)\n",
			configPath,
		)
		os.Exit(1)
	case "hang":
		time.Sleep(10 * time.Second)
		os.Exit(0)
	case "crash":
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(time.Second)
		os.Exit(2)
	default:
		fmt.Fprintf(os.Stderr, "unknown test mode %q\n", mode)
		os.Exit(2)
	}
}

func newHelperValidator(t *testing.T, mode, logicalName string, timeout time.Duration) (*EnvoyValidator, string) {
	t.Helper()
	trackPath := filepath.Join(t.TempDir(), "tracked-tmp.txt")
	t.Setenv(helperEnvMode, mode)
	t.Setenv(helperEnvTmpTrack, trackPath)

	return NewEnvoyValidator(ValidatorOptions{
		EnvoyBin:    os.Args[0],
		Timeout:     timeout,
		LogicalName: logicalName,
		ExtraArgs:   []string{"-test.run=^TestHelperProcess$", "--"},
	}), trackPath
}

func readTrackedTemp(t *testing.T, trackPath string) (tmpPath string, perm string) {
	t.Helper()
	b, err := os.ReadFile(trackPath)
	if err != nil {
		t.Fatalf("failed to read tracked temp file %q: %v", trackPath, err)
	}
	parts := strings.SplitN(string(b), "|", 2)
	if len(parts) != 2 {
		t.Fatalf("unexpected tracked content: %q", string(b))
	}
	return parts[0], parts[1]
}

func TestEnvoyValidatorFormatGuardE5201(t *testing.T) {
	badFormats := []schema.WireFormat{
		schema.FormatAuto,
		schema.FormatResourceYAML,
		schema.FormatResourceJSON,
		schema.FormatXDSSnapshotYAML,
		schema.FormatXDSSnapshotJSON,
		schema.FormatConfigDump,
	}

	v := NewEnvoyValidator(ValidatorOptions{EnvoyBin: "/nonexistent/envoy"})
	for _, fmtKind := range badFormats {
		t.Run(string(fmtKind), func(t *testing.T) {
			diags := v.Validate(context.Background(), []byte("{}"), fmtKind)
			if len(diags) != 1 || diags[0].Code != CodeValidatorFormatError {
				t.Fatalf("expected E5201 for format %q, got %v", fmtKind, diags)
			}
			if ClassifyDiagnostics(diags) != CategoryUsage {
				t.Fatalf("expected CategoryUsage (exit 2) for E5201")
			}
		})
	}
}

func TestEnvoyValidatorMissingBinaryE5202(t *testing.T) {
	v := NewEnvoyValidator(ValidatorOptions{
		EnvoyBin: filepath.Join(t.TempDir(), "does-not-exist-envoy"),
	})
	diags := v.Validate(context.Background(), []byte("static_resources: {}"), schema.FormatBootstrapYAML)
	if len(diags) != 1 || diags[0].Code != CodeValidatorBinNotFound {
		t.Fatalf("expected E5202, got %v", diags)
	}
	if ClassifyDiagnostics(diags) != CategoryEnvoyFailure {
		t.Fatalf("expected CategoryEnvoyFailure (exit 4) for E5202")
	}

	// Missing via ELL_ENVOY_BIN env var.
	vEnv := NewEnvoyValidator(ValidatorOptions{
		Env: func(k string) string {
			if k == "ELL_ENVOY_BIN" {
				return filepath.Join(t.TempDir(), "missing-from-env")
			}
			return ""
		},
	})
	diags = vEnv.Validate(context.Background(), []byte("{}"), schema.FormatBootstrapJSON)
	if len(diags) != 1 || diags[0].Code != CodeValidatorBinNotFound {
		t.Fatalf("expected E5202 from ELL_ENVOY_BIN, got %v", diags)
	}

	// Missing via PATH.
	t.Setenv("PATH", t.TempDir())
	vPath := NewEnvoyValidator(ValidatorOptions{
		Env: func(string) string { return "" },
	})
	diags = vPath.Validate(context.Background(), []byte("{}"), schema.FormatBootstrapJSON)
	if len(diags) != 1 || diags[0].Code != CodeValidatorBinNotFound {
		t.Fatalf("expected E5202 from empty PATH, got %v", diags)
	}
}

func TestEnvoyValidatorBinaryResolutionPrecedence(t *testing.T) {
	// Verify ELL_ENVOY_BIN resolves and executes a real executable script when --envoy-bin is unset.
	scriptDir := t.TempDir()
	scriptPath := filepath.Join(scriptDir, "fake-envoy-env")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	v := NewEnvoyValidator(ValidatorOptions{
		Env: func(k string) string {
			if k == "ELL_ENVOY_BIN" {
				return scriptPath
			}
			return ""
		},
	})
	diags := v.Validate(context.Background(), []byte("static_resources: {}"), schema.FormatBootstrapYAML)
	if diag.HasErrors(diags) {
		t.Fatalf("expected success via ELL_ENVOY_BIN, got %v", diags)
	}
	if len(diags) != 1 || diags[0].Code != CodeInfoValidateOK {
		t.Fatalf("expected I5201, got %v", diags)
	}
}

func TestEnvoyValidatorSuccessI5201AndTempFileCleanup(t *testing.T) {
	v, trackPath := newHelperValidator(t, "ok", "gateway.ell", 5*time.Second)

	diags := v.Validate(context.Background(), []byte("static_resources: {}\n"), schema.FormatBootstrapYAML)
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	if len(diags) != 1 || diags[0].Code != CodeInfoValidateOK || diags[0].Severity != diag.SeverityInfo {
		t.Fatalf("expected I5201 info diagnostic, got %v", diags)
	}
	if diags[0].Span.File != "gateway.ell" {
		t.Fatalf("Span.File = %q, want gateway.ell", diags[0].Span.File)
	}

	tmpPath, perm := readTrackedTemp(t, trackPath)
	if !strings.HasSuffix(tmpPath, ".yaml") {
		t.Fatalf("expected .yaml temp file, got %q", tmpPath)
	}
	if perm != "0600" {
		t.Fatalf("expected 0600 temp file permissions, got %s", perm)
	}
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp file %q to be removed after Validate", tmpPath)
	}
}

func TestEnvoyValidatorRejectionPGVProtoPathE5203(t *testing.T) {
	v, trackPath := newHelperValidator(t, "reject_pgv", "gateway.ell", 5*time.Second)

	diags := v.Validate(context.Background(), []byte("{}"), schema.FormatBootstrapJSON)
	if len(diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %v", diags)
	}
	d := diags[0]
	if d.Code != CodeValidatorRejected || d.Severity != diag.SeverityError {
		t.Fatalf("expected E5203 error, got %+v", d)
	}
	if ClassifyDiagnostics(diags) != CategoryConfigRejection {
		t.Fatalf("expected CategoryConfigRejection (exit 1) for E5203")
	}
	if d.ProtoPath != "static_resources.clusters[0].connect_timeout" {
		t.Fatalf("ProtoPath = %q, want static_resources.clusters[0].connect_timeout", d.ProtoPath)
	}
	if d.Span.File != "gateway.ell" {
		t.Fatalf("Span.File = %q, want gateway.ell", d.Span.File)
	}
	tmpPath, _ := readTrackedTemp(t, trackPath)
	if !strings.HasSuffix(tmpPath, ".json") {
		t.Fatalf("expected .json temp file for bootstrap-json, got %q", tmpPath)
	}
	if strings.Contains(d.Message, tmpPath) {
		t.Fatalf("temp path %q leaked into diagnostic message: %q", tmpPath, d.Message)
	}
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp file %q to be removed", tmpPath)
	}
}

func TestEnvoyValidatorRejectionUnregisteredExtensionE5203(t *testing.T) {
	v, _ := newHelperValidator(t, "reject_unregistered", "gateway.ell", 5*time.Second)

	diags := v.Validate(context.Background(), []byte("static_resources: {}"), schema.FormatBootstrapYAML)
	if len(diags) != 1 || diags[0].Code != CodeValidatorRejected {
		t.Fatalf("expected E5203, got %v", diags)
	}
	if !strings.Contains(diags[0].Message, "acme.filters.http.audit.v1.AuditConfig") {
		t.Fatalf("expected unregistered extension details in message, got %q", diags[0].Message)
	}
	if !strings.Contains(diags[0].Hint, "--envoy-bin") {
		t.Fatalf("expected --envoy-bin hint for unregistered extension, got %q", diags[0].Hint)
	}
}

func TestEnvoyValidatorRejectionInvalidArgumentProtoPathE5203(t *testing.T) {
	v, _ := newHelperValidator(t, "reject_invalid_arg", "gateway.ell", 5*time.Second)

	diags := v.Validate(context.Background(), []byte("{}"), schema.FormatBootstrapJSON)
	if len(diags) != 1 || diags[0].Code != CodeValidatorRejected {
		t.Fatalf("expected E5203, got %v", diags)
	}
	if diags[0].ProtoPath != "static_resources.clusters[0].lb_policy" {
		t.Fatalf("ProtoPath = %q, want static_resources.clusters[0].lb_policy", diags[0].ProtoPath)
	}
}

func TestEnvoyValidatorTimeoutE5204(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)

	v, _ := newHelperValidator(t, "hang", "gateway.ell", 400*time.Millisecond)

	diags := v.Validate(context.Background(), []byte("static_resources: {}"), schema.FormatBootstrapYAML)
	if len(diags) != 1 || diags[0].Code != CodeValidatorTimeout {
		t.Fatalf("expected E5204 timeout, got %v", diags)
	}
	if ClassifyDiagnostics(diags) != CategoryEnvoyFailure {
		t.Fatalf("expected CategoryEnvoyFailure (exit 4) for E5204")
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "ell-validate-") {
			t.Fatalf("expected temp file %q to be cleaned up after timeout", entry.Name())
		}
	}
}

func TestEnvoyValidatorSignalCrashE5205(t *testing.T) {
	v, trackPath := newHelperValidator(t, "crash", "gateway.ell", 5*time.Second)

	diags := v.Validate(context.Background(), []byte("static_resources: {}"), schema.FormatBootstrapYAML)
	if len(diags) != 1 || diags[0].Code != CodeValidatorExecError {
		t.Fatalf("expected E5205 signal crash, got %v", diags)
	}
	if ClassifyDiagnostics(diags) != CategoryEnvoyFailure {
		t.Fatalf("expected CategoryEnvoyFailure (exit 4) for E5205")
	}
	if !strings.Contains(diags[0].Message, "signal") {
		t.Fatalf("expected signal mention in E5205 message, got %q", diags[0].Message)
	}

	tmpPath, _ := readTrackedTemp(t, trackPath)
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp file %q to be cleaned up after signal crash", tmpPath)
	}
}

func TestPascalFieldToSnake(t *testing.T) {
	cases := map[string]string{
		"StaticResources": "static_resources",
		"Clusters[0]":     "clusters[0]",
		"ConnectTimeout":  "connect_timeout",
		"HTTPFilters[2]":  "http_filters[2]",
		"lb_policy":       "lb_policy",
	}
	for in, want := range cases {
		if got := pascalFieldToSnake(in); got != want {
			t.Errorf("pascalFieldToSnake(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEnvoyVersionMatchesPinned(t *testing.T) {
	cases := []struct {
		actual, pinned string
		want           bool
	}{
		{"v1.40.0", "v1.40.0", true},
		{"v1.40.2", "v1.40.0", true},
		{"1.40.0", "v1.40.0", true},
		{"v1.39.6", "v1.40.0", false},
		{"v1.41.0", "v1.40.0", false},
		{"", "v1.40.0", true},
	}
	for _, tc := range cases {
		if got := envoyVersionMatchesPinned(tc.actual, tc.pinned); got != tc.want {
			t.Errorf("envoyVersionMatchesPinned(%q, %q) = %v, want %v", tc.actual, tc.pinned, got, tc.want)
		}
	}
}
