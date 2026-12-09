package envoyio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/envoyver"
	"github.com/envoy-little-lang/ell/internal/schema"
)

const (
	// DefaultValidatorTimeout is the default timeout for `envoy --mode validate`.
	DefaultValidatorTimeout = 30 * time.Second

	validatorWaitDelay      = 2 * time.Second
	maxValidatorOutputBytes = 1 * 1024 * 1024 // 1 MiB cap per stream
	envEnvoyBin             = "ELL_ENVOY_BIN"
)

// ValidatorOptions configures the external `envoy --mode validate` subprocess runner.
type ValidatorOptions struct {
	EnvoyBin    string        // Explicit path; falls back to ELL_ENVOY_BIN, then PATH lookup
	Timeout     time.Duration // Default: 30s
	LogicalName string        // Display filename substituted for ephemeral temp path in diagnostics

	// Env optionally overrides os.Getenv for deterministic binary resolution tests.
	Env func(key string) string
	// ExtraArgs optionally prepends arguments before "--mode validate" (used for TestHelperProcess).
	ExtraArgs []string
}

// ConfigValidator validates compiled Bootstrap configuration bytes against an
// external Envoy binary.
type ConfigValidator interface {
	Validate(ctx context.Context, configBytes []byte, format schema.WireFormat) []diag.Diagnostic
}

// EnvoyValidator executes `envoy --mode validate` on a temporary Bootstrap
// config file and extracts structured diagnostics from Envoy stderr.
type EnvoyValidator struct {
	opts ValidatorOptions
}

var _ ConfigValidator = (*EnvoyValidator)(nil)

// NewEnvoyValidator constructs an EnvoyValidator from opts.
func NewEnvoyValidator(opts ValidatorOptions) *EnvoyValidator {
	return &EnvoyValidator{opts: opts}
}

// Validate checks format eligibility, resolves the Envoy binary, writes
// configBytes to a 0600 temporary file (always removed on return), runs
// `envoy --mode validate --config-path <tmp> --log-level warn`, and maps the
// result to E5201–E5205 or I5201 diagnostics.
func (v *EnvoyValidator) Validate(ctx context.Context, configBytes []byte, format schema.WireFormat) []diag.Diagnostic {
	if v == nil {
		return []diag.Diagnostic{{
			Code:     CodeValidatorExecError,
			Severity: diag.SeverityError,
			Message:  "uninitialized EnvoyValidator",
		}}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// 1. Format guard (before binary lookup or process spawn).
	var ext string
	switch format {
	case schema.FormatBootstrapYAML:
		ext = ".yaml"
	case schema.FormatBootstrapJSON:
		ext = ".json"
	default:
		return []diag.Diagnostic{{
			Code:     CodeValidatorFormatError,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("envoy --mode validate only supports bootstrap-yaml or bootstrap-json format, got %q", format),
			Hint:     "compile with --format bootstrap-yaml or --format bootstrap-json, or omit --validate-envoy to rely on static PGV validation",
		}}
	}

	// 2. Binary resolution: --envoy-bin -> ELL_ENVOY_BIN -> PATH lookup.
	binPath, errDiag := v.resolveBinary()
	if errDiag != nil {
		return []diag.Diagnostic{*errDiag}
	}

	// 3. Isolated 0600 temp file with guaranteed cleanup.
	tmpFile, err := os.CreateTemp("", "ell-validate-*"+ext)
	if err != nil {
		return []diag.Diagnostic{{
			Code:     CodeValidatorExecError,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to create temporary validation file: %v", err),
		}}
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return []diag.Diagnostic{{
			Code:     CodeValidatorExecError,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to set 0600 permissions on temporary validation file: %v", err),
		}}
	}
	if _, err := tmpFile.Write(configBytes); err != nil {
		_ = tmpFile.Close()
		return []diag.Diagnostic{{
			Code:     CodeValidatorExecError,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to write temporary validation file: %v", err),
		}}
	}
	if err := tmpFile.Close(); err != nil {
		return []diag.Diagnostic{{
			Code:     CodeValidatorExecError,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to close temporary validation file: %v", err),
		}}
	}

	// 4. Execute `envoy --mode validate --config-path <tmp> --log-level warn`.
	timeout := v.opts.Timeout
	if timeout <= 0 {
		timeout = DefaultValidatorTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := make([]string, 0, len(v.opts.ExtraArgs)+6)
	args = append(args, v.opts.ExtraArgs...)
	args = append(args, "--mode", "validate", "--config-path", tmpPath, "--log-level", "warn")

	cmd := exec.CommandContext(runCtx, binPath, args...)
	cmd.Stdin = nil
	cmd.WaitDelay = validatorWaitDelay

	stdoutBuf := &limitedBuffer{limit: maxValidatorOutputBytes}
	stderrBuf := &limitedBuffer{limit: maxValidatorOutputBytes}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	start := time.Now()
	runErr := cmd.Run()
	elapsed := time.Since(start)

	if runErr == nil {
		var span diag.Span
		if v.opts.LogicalName != "" {
			span = diag.Span{File: v.opts.LogicalName}
		}
		return []diag.Diagnostic{{
			Code:     CodeInfoValidateOK,
			Severity: diag.SeverityInfo,
			Message:  fmt.Sprintf("envoy --mode validate passed (configuration OK via %s in %s)", binPath, elapsed.Round(time.Millisecond)),
			Span:     span,
		}}
	}

	// 5. Timeout vs cancellation vs signal crash vs clean config rejection.
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return []diag.Diagnostic{{
			Code:     CodeValidatorTimeout,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("envoy --mode validate timed out after %s", timeout),
			Hint:     "verify that the Envoy binary does not hang on startup or increase the validation timeout",
		}}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return []diag.Diagnostic{{
			Code:     CodeValidatorExecError,
			Severity: diag.SeverityError,
			Message:  "envoy --mode validate was canceled",
		}}
	}

	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return []diag.Diagnostic{{
				Code:     CodeValidatorExecError,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("envoy --mode validate terminated abnormally by signal %s", ws.Signal()),
				Hint:     "inspect the Envoy binary health or run with --envoy-bin pointing to a healthy build",
			}}
		}
		if exitErr.ExitCode() == -1 {
			return []diag.Diagnostic{{
				Code:     CodeValidatorExecError,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("envoy --mode validate terminated abnormally: %v", runErr),
			}}
		}
		// Clean non-zero exit (e.g., exit 1): Envoy rejected the Bootstrap configuration.
		d := parseEnvoyValidationFailure(stderrBuf.String(), stdoutBuf.String(), tmpPath, v.opts.LogicalName, exitErr.ExitCode())
		if len(v.opts.ExtraArgs) == 0 {
			if binVer := probeEnvoyVersion(ctx, binPath); binVer != "" && !envoyVersionMatchesPinned(binVer, envoyver.EnvoyReleaseVersion) {
				skewNote := fmt.Sprintf("local envoy binary is %s while ell is pinned to Envoy %s", binVer, envoyver.EnvoyReleaseVersion)
				if d.Hint != "" {
					d.Hint = d.Hint + "; " + skewNote
				} else {
					d.Hint = skewNote
				}
			}
		}
		return []diag.Diagnostic{d}
	}

	// Spawn / exec error (e.g., EACCES, ENOEXEC).
	return []diag.Diagnostic{{
		Code:     CodeValidatorExecError,
		Severity: diag.SeverityError,
		Message:  fmt.Sprintf("failed to execute Envoy binary %q: %v", binPath, runErr),
		Hint:     "verify that --envoy-bin points to an executable Envoy binary for this platform",
	}}
}

func (v *EnvoyValidator) resolveBinary() (string, *diag.Diagnostic) {
	envFn := v.opts.Env
	if envFn == nil {
		envFn = os.Getenv
	}

	if explicit := strings.TrimSpace(v.opts.EnvoyBin); explicit != "" {
		resolved, err := exec.LookPath(explicit)
		if err != nil {
			return "", &diag.Diagnostic{
				Code:     CodeValidatorBinNotFound,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("Envoy binary %q (from --envoy-bin) not found or not executable: %v", explicit, err),
				Hint:     "verify --envoy-bin points to an existing executable Envoy binary",
			}
		}
		return resolved, nil
	}

	if fromEnv := strings.TrimSpace(envFn(envEnvoyBin)); fromEnv != "" {
		resolved, err := exec.LookPath(fromEnv)
		if err != nil {
			return "", &diag.Diagnostic{
				Code:     CodeValidatorBinNotFound,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("Envoy binary %q (from %s) not found or not executable: %v", fromEnv, envEnvoyBin, err),
				Hint:     fmt.Sprintf("update %s or pass --envoy-bin <path>", envEnvoyBin),
			}
		}
		return resolved, nil
	}

	resolved, err := exec.LookPath("envoy")
	if err != nil {
		return "", &diag.Diagnostic{
			Code:     CodeValidatorBinNotFound,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("Envoy binary \"envoy\" not found in PATH: %v", err),
			Hint:     fmt.Sprintf("install envoy in PATH, set %s, or pass --envoy-bin <path>", envEnvoyBin),
		}
	}
	return resolved, nil
}

// limitedBuffer captures up to limit bytes and discards any excess without error.
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	remaining := l.limit - l.buf.Len()
	if remaining <= 0 {
		return origLen, nil
	}
	if len(p) > remaining {
		p = p[:remaining]
	}
	_, _ = l.buf.Write(p)
	return origLen, nil
}

func (l *limitedBuffer) String() string {
	return l.buf.String()
}

var (
	// Matches Envoy log prefix like:
	// [2026-01-01 00:00:00.000][123][critical][main] [source/exe/main_common.cc:150]
	envoyLogPrefixRe = regexp.MustCompile(`^\[[^\]]+\](?:\[[^\]]+\]){2,3}\s+(?:\[[^\]]+\]\s+)?`)

	// Matches `error initializing configuration '<path>': <reason>`
	errorInitConfigRe = regexp.MustCompile(`error initializing configuration '[^']*':\s*(.+)`)

	// Matches PGV validation segments like `BootstrapValidationError.StaticResources` or `StaticResourcesValidationError.Clusters[0]`
	pgvSegmentRe = regexp.MustCompile(`([A-Za-z0-9_]+)ValidationError\.([A-Za-z0-9_]+(?:\[[0-9]+\])?)`)

	// Matches `Proto constraint validation failed (<Message>.<Field>: <reason>)` where Message may lack ValidationError suffix
	pgvGenericFieldRe = regexp.MustCompile(`Proto constraint validation failed \(([^:)]+):`)

	// Matches `INVALID_ARGUMENT:(path.to.field):`
	invalidArgPathRe = regexp.MustCompile(`INVALID_ARGUMENT:\(([^)]+)\):`)

	// Matches unregistered extension error.
	unregisteredImplRe = regexp.MustCompile(`Didn't find a registered implementation for\s+`)

	// Matches Envoy --version output like `version: <sha>/1.40.0/Clean/RELEASE/BoringSSL`
	envoyVersionLineRe = regexp.MustCompile(`/[0-9]+\.[0-9]+\.[0-9]+`)
)

func probeEnvoyVersion(ctx context.Context, binPath string) string {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, binPath, "--version").CombinedOutput()
	if err != nil {
		return ""
	}
	if m := envoyVersionLineRe.FindString(string(out)); m != "" {
		return "v" + strings.TrimPrefix(m, "/")
	}
	return ""
}

func envoyVersionMatchesPinned(actual, pinned string) bool {
	a := strings.TrimPrefix(strings.TrimSpace(actual), "v")
	p := strings.TrimPrefix(strings.TrimSpace(pinned), "v")
	if a == "" || p == "" {
		return true
	}
	// Match on major.minor so patch releases (e.g. 1.40.2 vs 1.40.0) stay quiet.
	aParts := strings.Split(a, ".")
	pParts := strings.Split(p, ".")
	if len(aParts) >= 2 && len(pParts) >= 2 {
		return aParts[0] == pParts[0] && aParts[1] == pParts[1]
	}
	return a == p
}

func parseEnvoyValidationFailure(stderr, stdout, tmpPath, logicalName string, exitCode int) diag.Diagnostic {
	raw := strings.TrimSpace(stderr)
	if raw == "" {
		raw = strings.TrimSpace(stdout)
	}

	displayName := logicalName
	if displayName == "" {
		displayName = "<config>"
	}
	scrubbed := strings.ReplaceAll(raw, tmpPath, displayName)

	primaryLine := extractPrimaryEnvoyError(scrubbed)
	if primaryLine == "" {
		primaryLine = fmt.Sprintf("envoy exited with status %d without diagnostic output", exitCode)
	}

	protoPath := extractEnvoyProtoPath(scrubbed)
	hint := ""
	if unregisteredImplRe.MatchString(scrubbed) {
		hint = "validate against a custom Envoy binary containing this extension (--envoy-bin) or omit --validate-envoy to rely on static PGV validation"
	}

	var span diag.Span
	if logicalName != "" {
		span = diag.Span{File: logicalName}
	}

	return diag.Diagnostic{
		Code:      CodeValidatorRejected,
		Severity:  diag.SeverityError,
		Message:   fmt.Sprintf("envoy --mode validate rejected configuration: %s", primaryLine),
		Span:      span,
		Hint:      hint,
		ProtoPath: protoPath,
	}
}

func extractPrimaryEnvoyError(scrubbed string) string {
	if scrubbed == "" {
		return ""
	}
	lines := strings.Split(scrubbed, "\n")

	// First pass: look for canonical Envoy initialization/validation error lines.
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		cleaned := strings.TrimSpace(envoyLogPrefixRe.ReplaceAllString(trimmed, ""))
		if m := errorInitConfigRe.FindStringSubmatch(cleaned); len(m) == 2 {
			return strings.TrimSpace(m[1])
		}
		if strings.Contains(cleaned, "Proto constraint validation failed") ||
			unregisteredImplRe.MatchString(cleaned) ||
			strings.Contains(cleaned, "Unable to parse") {
			return cleaned
		}
	}

	// Second pass: prefer [critical] or [error] log lines.
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "[critical]") || strings.Contains(trimmed, "[error]") {
			cleaned := strings.TrimSpace(envoyLogPrefixRe.ReplaceAllString(trimmed, ""))
			if cleaned != "" {
				return cleaned
			}
		}
	}

	// Fallback: first non-empty line with prefix stripped.
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return strings.TrimSpace(envoyLogPrefixRe.ReplaceAllString(trimmed, ""))
		}
	}
	return ""
}

func extractEnvoyProtoPath(scrubbed string) string {
	// 1. PGV ValidationError chain: e.g. BootstrapValidationError.StaticResources | caused by ClusterValidationError.ConnectTimeout
	if matches := pgvSegmentRe.FindAllStringSubmatch(scrubbed, -1); len(matches) > 0 {
		parts := make([]string, 0, len(matches))
		for _, m := range matches {
			parts = append(parts, pascalFieldToSnake(m[2]))
		}
		return strings.Join(parts, ".")
	}

	// 2. Protojson / Envoy INVALID_ARGUMENT:(static_resources.clusters[0].lb_policy):
	if m := invalidArgPathRe.FindStringSubmatch(scrubbed); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}

	// 3. Generic `Proto constraint validation failed (<Message>.<Field>: ...)`
	if m := pgvGenericFieldRe.FindStringSubmatch(scrubbed); len(m) == 2 {
		candidate := strings.TrimSpace(m[1])
		if dot := strings.IndexByte(candidate, '.'); dot >= 0 && dot+1 < len(candidate) {
			fieldSegs := strings.Split(candidate[dot+1:], ".")
			for i, seg := range fieldSegs {
				fieldSegs[i] = pascalFieldToSnake(seg)
			}
			return strings.Join(fieldSegs, ".")
		}
	}

	return ""
}

// pascalFieldToSnake converts a PascalCase proto field segment (preserving any
// trailing `[index]` subscript) to canonical proto snake_case.
func pascalFieldToSnake(seg string) string {
	bracketIdx := strings.IndexByte(seg, '[')
	suffix := ""
	name := seg
	if bracketIdx >= 0 {
		name = seg[:bracketIdx]
		suffix = seg[bracketIdx:]
	}
	if strings.ContainsRune(name, '_') || name == strings.ToLower(name) {
		return strings.ToLower(name) + suffix
	}

	runes := []rune(name)
	var b strings.Builder
	b.Grow(len(name) + 4)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 {
				prev := runes[i-1]
				nextIsLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextIsLower) {
					b.WriteByte('_')
				}
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String() + suffix
}
