// Package cli implements the Envoy Little Language (`ell`) command-line
// interface: subcommand routing, flag parsing, atomic file I/O, exit-code
// classification, and text/JSON/SARIF v2.1.0 diagnostic rendering.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/envoyio"
	"github.com/envoy-little-lang/ell/internal/envoyver"
	"github.com/envoy-little-lang/ell/internal/schema"
)

// Build metadata injected via -ldflags at build time (see Makefile).
var (
	Version         = "0.1.0-dev"
	Commit          = "unknown"
	BuildDate       = "unknown"
	EnvoyAPIVersion = envoyver.DisplayVersion()
)

// Canonical CLI exit codes (Proposal 05 §3.1).
const (
	exitOK           = 0
	exitError        = 1
	exitUsage        = 2
	exitMismatch     = 3
	exitEnvoyFailure = 4
)

// Diagnostic codes owned by internal/cli (Proposal 05 §3.5).
const (
	codeUsage                 = "E5001"
	codeDuplicateStdin        = "E5002"
	codeFmtWriteStdin         = "E5006"
	codeMutuallyExclusive     = "E5007"
	codeDescriptorRead        = "E5008"
	codeDescriptorParse       = "E5009"
	codeLocalIO               = "E5010"
	codeMergeCommentsRead     = "E5011"
	codeMergeCommentsParse    = "E5012"
	codeSchemaNotFound        = "E5013"
	codeWarnAutoDetect        = "W5001"
	codeWarnUnmatchedComments = "W5002"
	codeInfoADSSecretsFetched = "I5101"
)

// diagFormat selects the stderr diagnostic output format.
type diagFormat string

const (
	diagFormatText  diagFormat = "text"
	diagFormatJSON  diagFormat = "json"
	diagFormatSARIF diagFormat = "sarif"
)

func parseDiagFormat(s string) (diagFormat, *diag.Diagnostic) {
	f := diagFormat(strings.ToLower(strings.TrimSpace(s)))
	switch f {
	case "", diagFormatText:
		return diagFormatText, nil
	case diagFormatJSON:
		return diagFormatJSON, nil
	case diagFormatSARIF:
		return diagFormatSARIF, nil
	default:
		d := diag.Diagnostic{
			Code:     codeUsage,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("invalid --diag-format %q", s),
			Hint:     "supported values: text, json, sarif",
		}
		return "", &d
	}
}

// colorMode controls ANSI color emission for the text diagnostic renderer.
type colorMode string

const (
	colorAuto   colorMode = "auto"
	colorAlways colorMode = "always"
	colorNever  colorMode = "never"
)

func parseColorMode(s string) (colorMode, *diag.Diagnostic) {
	m := colorMode(strings.ToLower(strings.TrimSpace(s)))
	switch m {
	case "", colorAuto:
		return colorAuto, nil
	case colorAlways:
		return colorAlways, nil
	case colorNever:
		return colorNever, nil
	default:
		d := diag.Diagnostic{
			Code:     codeUsage,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("invalid --color mode %q", s),
			Hint:     "supported values: auto, always, never",
		}
		return "", &d
	}
}

// Consumer-side interfaces for testing live Envoy Admin, ADS, and validator paths.
type adminFetcher interface {
	FetchConfigDump(ctx context.Context) ([]byte, []diag.Diagnostic)
}

type adsFetcher interface {
	FetchSnapshot(ctx context.Context) (*envoyio.ADSSnapshot, []diag.Diagnostic)
}

type configValidator interface {
	Validate(ctx context.Context, configBytes []byte, format schema.WireFormat) []diag.Diagnostic
}

// BuildInfo carries version metadata injected via -ldflags at build time and
// pinned Envoy xDS v3 coordinates from internal/envoyver.
type BuildInfo struct {
	Version                    string `json:"version"`
	Commit                     string `json:"commit"`
	BuildDate                  string `json:"build_date,omitempty"`
	GoVersion                  string `json:"go_version"`
	EnvoyAPIVersion            string `json:"envoy_api_version"`
	EnvoyReleaseVersion        string `json:"envoy_release_version,omitempty"`
	GoControlPlaneEnvoyVersion string `json:"go_control_plane_envoy_version,omitempty"`
	EnvoyProtoCommit           string `json:"envoy_proto_commit,omitempty"`
}

func defaultBuildInfo() BuildInfo {
	return BuildInfo{
		Version:                    Version,
		Commit:                     Commit,
		BuildDate:                  BuildDate,
		GoVersion:                  runtime.Version(),
		EnvoyAPIVersion:            EnvoyAPIVersion,
		EnvoyReleaseVersion:        envoyver.EnvoyReleaseVersion,
		GoControlPlaneEnvoyVersion: envoyver.GoControlPlaneEnvoyVersion,
		EnvoyProtoCommit:           envoyver.ShortEnvoyProtoCommit(),
	}
}

// IO encapsulates all process-level I/O and external runner dependencies for
// deterministic in-process testing without global mutable state.
type IO struct {
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	StdoutIsTTY bool
	StderrIsTTY bool
	Env         func(key string) string
	Build       BuildInfo

	// Optional overrides for unit/integration testing; nil uses real internal/envoyio implementations.
	newAdminClient func(opts envoyio.AdminOptions) (adminFetcher, error)
	newADSClient   func(opts envoyio.ADSOptions) (adsFetcher, error)
	newValidator   func(opts envoyio.ValidatorOptions) configValidator
}

// DefaultIO wires os.Stdin/Stdout/Stderr, TTY detection, os.Getenv, and real
// envoyio client implementations.
func DefaultIO() IO {
	return IO{
		Stdin:       os.Stdin,
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
		StdoutIsTTY: isTerminalFile(os.Stdout),
		StderrIsTTY: isTerminalFile(os.Stderr),
		Env:         os.Getenv,
		Build:       defaultBuildInfo(),
	}
}

func isTerminalFile(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func normalizeIO(in IO) IO {
	out := in
	if out.Stdin == nil {
		out.Stdin = bytes.NewReader(nil)
	}
	if out.Stdout == nil {
		out.Stdout = io.Discard
	}
	if out.Stderr == nil {
		out.Stderr = io.Discard
	}
	if out.Env == nil {
		out.Env = func(string) string { return "" }
	}
	def := defaultBuildInfo()
	if out.Build.Version == "" {
		out.Build.Version = def.Version
	}
	if out.Build.Commit == "" {
		out.Build.Commit = def.Commit
	}
	if out.Build.BuildDate == "" {
		out.Build.BuildDate = def.BuildDate
	}
	if out.Build.GoVersion == "" {
		out.Build.GoVersion = def.GoVersion
	}
	if out.Build.EnvoyAPIVersion == "" {
		out.Build.EnvoyAPIVersion = def.EnvoyAPIVersion
	}
	if out.Build.EnvoyReleaseVersion == "" {
		out.Build.EnvoyReleaseVersion = def.EnvoyReleaseVersion
	}
	if out.Build.GoControlPlaneEnvoyVersion == "" {
		out.Build.GoControlPlaneEnvoyVersion = def.GoControlPlaneEnvoyVersion
	}
	if out.Build.EnvoyProtoCommit == "" {
		out.Build.EnvoyProtoCommit = def.EnvoyProtoCommit
	}
	if out.newAdminClient == nil {
		out.newAdminClient = func(opts envoyio.AdminOptions) (adminFetcher, error) {
			return envoyio.NewAdminClient(opts)
		}
	}
	if out.newADSClient == nil {
		out.newADSClient = func(opts envoyio.ADSOptions) (adsFetcher, error) {
			return envoyio.NewADSClient(opts)
		}
	}
	if out.newValidator == nil {
		out.newValidator = func(opts envoyio.ValidatorOptions) configValidator {
			return envoyio.NewEnvoyValidator(opts)
		}
	}
	return out
}

type globalOpts struct {
	diagFormat diagFormat
	colorMode  colorMode
}

type runOutcome struct {
	diags    []diag.Diagnostic
	sources  map[string][]byte
	mismatch bool
	strict   bool
	usageErr bool
	envoyErr bool
}

type subcommandDef struct {
	run   func(context.Context, []string, IO, globalOpts) int
	usage func(io.Writer)
}

var subcommands = map[string]subcommandDef{
	"compile":   {run: runCompile, usage: printCompileUsage},
	"decompile": {run: runDecompile, usage: printDecompileUsage},
	"fmt":       {run: runFmt, usage: printFmtUsage},
	"view":      {run: runView, usage: printViewUsage},
	"check":     {run: runCheck, usage: printCheckUsage},
	"diff":      {run: runDiff, usage: printDiffUsage},
	"inspect":   {run: runInspect, usage: printInspectUsage},
	"schema":    {run: runSchema, usage: printSchemaUsage},
	"version":   {run: runVersion, usage: printVersionUsage},
}

// Run executes the ell CLI for the given arguments (excluding argv[0]) and
// returns a deterministic exit code (0..4).
func Run(ctx context.Context, args []string, ioCfg IO) int {
	if ctx == nil {
		ctx = context.Background()
	}
	ioCfg = normalizeIO(ioCfg)

	gopts := globalOpts{
		diagFormat: diagFormatText,
		colorMode:  colorAuto,
	}

	// Parse leading global flags before the subcommand name.
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-h" || a == "--help" || a == "-help" {
			printTopLevelUsage(ioCfg.Stdout)
			return exitOK
		}
		if a == "--version" || a == "-V" {
			return runVersion(ctx, nil, ioCfg, gopts)
		}
		if a == "--diag-format" && i+1 < len(args) {
			df, d := parseDiagFormat(args[i+1])
			if d != nil {
				return finishOutcome(runOutcome{diags: []diag.Diagnostic{*d}, usageErr: true}, ioCfg, gopts)
			}
			gopts.diagFormat = df
			i += 2
			continue
		}
		if strings.HasPrefix(a, "--diag-format=") {
			df, d := parseDiagFormat(strings.TrimPrefix(a, "--diag-format="))
			if d != nil {
				return finishOutcome(runOutcome{diags: []diag.Diagnostic{*d}, usageErr: true}, ioCfg, gopts)
			}
			gopts.diagFormat = df
			i++
			continue
		}
		if a == "--color" && i+1 < len(args) {
			cm, d := parseColorMode(args[i+1])
			if d != nil {
				return finishOutcome(runOutcome{diags: []diag.Diagnostic{*d}, usageErr: true}, ioCfg, gopts)
			}
			gopts.colorMode = cm
			i += 2
			continue
		}
		if strings.HasPrefix(a, "--color=") {
			cm, d := parseColorMode(strings.TrimPrefix(a, "--color="))
			if d != nil {
				return finishOutcome(runOutcome{diags: []diag.Diagnostic{*d}, usageErr: true}, ioCfg, gopts)
			}
			gopts.colorMode = cm
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			d := diag.Diagnostic{
				Code:     codeUsage,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("unknown flag %q", a),
				Hint:     "run 'ell --help' for usage",
			}
			return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
		}
		break
	}

	if i >= len(args) {
		printTopLevelUsage(ioCfg.Stderr)
		return exitUsage
	}

	subcmd := args[i]
	subArgs := args[i+1:]

	if subcmd == "help" {
		return runHelp(subArgs, ioCfg)
	}
	if def, ok := subcommands[subcmd]; ok {
		return def.run(ctx, subArgs, ioCfg, gopts)
	}

	d := diag.Diagnostic{
		Code:     codeUsage,
		Severity: diag.SeverityError,
		Message:  fmt.Sprintf("unknown subcommand %q", subcmd),
		Hint:     "available subcommands: compile, decompile, fmt, view, check, diff, inspect, schema, version",
	}
	return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
}

func runHelp(args []string, ioCfg IO) int {
	if len(args) == 0 {
		printTopLevelUsage(ioCfg.Stdout)
		return exitOK
	}
	if def, ok := subcommands[args[0]]; ok {
		def.usage(ioCfg.Stdout)
		return exitOK
	}
	d := diag.Diagnostic{
		Code:     codeUsage,
		Severity: diag.SeverityError,
		Message:  fmt.Sprintf("unknown help topic %q", args[0]),
		Hint:     "available subcommands: compile, decompile, fmt, view, check, diff, inspect, schema, version",
	}
	return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, globalOpts{
		diagFormat: diagFormatText,
		colorMode:  colorAuto,
	})
}

func printTopLevelUsage(w io.Writer) {
	fmt.Fprint(w, `ell — Envoy Little Language (ELL <-> Envoy xDS v3)

Usage:
  ell [global-flags] <command> [flags] [arguments]

Commands:
  compile     Compile .ell source file(s) to Envoy xDS v3 YAML/JSON
  decompile   Decompile Envoy xDS v3 YAML/JSON or /config_dump to canonical .ell
  fmt         Format .ell source file(s) canonically
  view        Render syntax-highlighted .ell source to the terminal
  check       Validate .ell source file(s) without writing output
  diff        Compare two configs (.ell or Envoy xDS) for semantic equivalence
  inspect     Pull live Envoy Admin /config_dump or SotW ADS snapshot to .ell
  schema      List or describe registered Envoy xDS v3 schemas
  version     Print ell version, Go version, and Envoy xDS API version

Global Flags:
  --diag-format <text|json|sarif>  Diagnostic output format on stderr (default: text)
  --color <auto|always|never>      ANSI color mode for text diagnostics (default: auto)
  -h, --help                       Show help
  --version                        Show version

Run 'ell <command> --help' for command-specific flags.
`)
}

// finishOutcome renders diagnostics to ioCfg.Stderr and returns the canonical
// exit code according to Proposal 05 §2.2 strict precedence rules.
func finishOutcome(out runOutcome, ioCfg IO, gopts globalOpts) int {
	if out.strict {
		diag.PromoteWarnings(out.diags)
	}

	renderer, err := newDiagnosticRenderer(gopts.diagFormat, gopts.colorMode, ioCfg.StderrIsTTY, ioCfg.Env, ioCfg.Build)
	if err != nil {
		// Fallback to text renderer if invalid format leaked here.
		renderer, _ = newDiagnosticRenderer(diagFormatText, colorNever, false, ioCfg.Env, ioCfg.Build)
	}

	shouldRender := len(out.diags) > 0 || gopts.diagFormat == diagFormatJSON || gopts.diagFormat == diagFormatSARIF
	if shouldRender {
		_ = renderer.Render(ioCfg.Stderr, out.diags, out.sources)
	}

	return classifyExitCode(out)
}

// classifyExitCode resolves the final exit code using strict priority
// (Proposal 05 §2.2):
//  1. exitUsage (2): usage/CLI flag/local I/O errors
//  2. exitEnvoyFailure (4): live Envoy HTTP/ADS or validator exec failures
//  3. exitError (1): language/schema/compile/decompile/validation/equiv errors
//  4. exitMismatch (3): fmt --check unformatted or diff !Equivalent
//  5. exitOK (0): success
func classifyExitCode(out runOutcome) int {
	var hasUsage bool
	var hasEnvoyFailure bool
	var hasError bool

	if out.usageErr {
		hasUsage = true
	}
	if out.envoyErr {
		hasEnvoyFailure = true
	}

	for _, d := range out.diags {
		if d.Severity == diag.SeverityWarning && out.strict {
			hasError = true
			continue
		}
		if d.Severity != diag.SeverityError {
			continue
		}
		if isUsageDiagCode(d.Code) {
			hasUsage = true
			continue
		}
		if envoyio.IsEnvoyFailureCode(d.Code) {
			hasEnvoyFailure = true
			continue
		}
		hasError = true
	}

	switch {
	case hasUsage:
		return exitUsage
	case hasEnvoyFailure:
		return exitEnvoyFailure
	case hasError:
		return exitError
	case out.mismatch:
		return exitMismatch
	default:
		return exitOK
	}
}

func isUsageDiagCode(code string) bool {
	if envoyio.IsUsageCode(code) {
		return true
	}
	switch code {
	case codeUsage,
		codeDuplicateStdin,
		codeFmtWriteStdin,
		codeMutuallyExclusive,
		codeDescriptorRead,
		codeLocalIO,
		codeMergeCommentsRead:
		return true
	default:
		return false
	}
}

// stringSliceFlag implements flag.Value for repeatable string flags such as
// --descriptor-set a.pb --descriptor-set b.pb.
type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(val string) error {
	*s = append(*s, val)
	return nil
}

// trackedBoolFlag implements flag.Value (with IsBoolFlag) and records whether
// the flag was explicitly set on the command line.
type trackedBoolFlag struct {
	val bool
	set bool
}

func (b *trackedBoolFlag) String() string {
	if b.val {
		return "true"
	}
	return "false"
}

func (b *trackedBoolFlag) Set(s string) error {
	b.set = true
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "t", "true":
		b.val = true
		return nil
	case "0", "f", "false":
		b.val = false
		return nil
	default:
		return fmt.Errorf("invalid boolean value %q", s)
	}
}

func (b *trackedBoolFlag) IsBoolFlag() bool { return true }

type boolFlag interface {
	IsBoolFlag() bool
}

// parseFlagsInterspersed parses flags using Go's flag.FlagSet while allowing
// flags to appear both before and after positional arguments (and honoring
// "--" to end flag parsing and "-" as a stdin positional argument).
func parseFlagsInterspersed(fs *flag.FlagSet, args []string) (positionals []string, helpRequested bool, err error) {
	fs.SetOutput(io.Discard)

	var flagArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			positionals = append(positionals, a)
			continue
		}

		// Strip one or two leading dashes.
		trimmed := strings.TrimPrefix(a, "-")
		trimmed = strings.TrimPrefix(trimmed, "-")
		if trimmed == "" {
			positionals = append(positionals, a)
			continue
		}

		name := trimmed
		hasEq := false
		if eqIdx := strings.IndexByte(trimmed, '='); eqIdx >= 0 {
			name = trimmed[:eqIdx]
			hasEq = true
		}

		if name == "h" || name == "help" {
			return nil, true, nil
		}

		f := fs.Lookup(name)
		if f == nil {
			return nil, false, fmt.Errorf("unknown flag %q", a)
		}

		if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
			flagArgs = append(flagArgs, a)
			continue
		}

		if hasEq {
			flagArgs = append(flagArgs, a)
			continue
		}

		if i+1 >= len(args) {
			return nil, false, fmt.Errorf("flag %q requires a value", a)
		}
		flagArgs = append(flagArgs, a, args[i+1])
		i++
	}

	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return nil, true, nil
		}
		return nil, false, err
	}
	return positionals, false, nil
}

// parseSubcommand registers --diag-format and --color on fs, parses args
// interspersed with positional arguments, handles --help and parse errors, and
// returns (positionals, resolvedOpts, exitCode, handled). When handled is true,
// the caller should return exitCode immediately.
func parseSubcommand(
	fs *flag.FlagSet,
	args []string,
	usage func(io.Writer),
	ioCfg IO,
	gopts globalOpts,
) ([]string, globalOpts, int, bool) {
	diagFmtStr := fs.String("diag-format", string(gopts.diagFormat), "diagnostic output format (text|json|sarif)")
	colorStr := fs.String("color", string(gopts.colorMode), "ANSI color mode (auto|always|never)")

	positionals, help, err := parseFlagsInterspersed(fs, args)
	if help {
		usage(ioCfg.Stdout)
		return nil, gopts, exitOK, true
	}
	if err != nil {
		return nil, gopts, finishOutcome(usageErrorOutcome(err.Error(), fmt.Sprintf("run 'ell %s --help' for usage", fs.Name())), ioCfg, gopts), true
	}

	df, d := parseDiagFormat(*diagFmtStr)
	if d != nil {
		return nil, gopts, finishOutcome(runOutcome{diags: []diag.Diagnostic{*d}, usageErr: true}, ioCfg, gopts), true
	}
	cm, d := parseColorMode(*colorStr)
	if d != nil {
		return nil, gopts, finishOutcome(runOutcome{diags: []diag.Diagnostic{*d}, usageErr: true}, ioCfg, gopts), true
	}
	return positionals, globalOpts{diagFormat: df, colorMode: cm}, 0, false
}

func marshalIndentedJSON(v any, label string) ([]byte, *diag.Diagnostic) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		d := diag.Diagnostic{
			Code:     codeLocalIO,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to marshal %s JSON: %v", label, err),
		}
		return nil, &d
	}
	return append(data, '\n'), nil
}

func usageErrorOutcome(msg, hint string) runOutcome {
	return runOutcome{
		diags: []diag.Diagnostic{{
			Code:     codeUsage,
			Severity: diag.SeverityError,
			Message:  msg,
			Hint:     hint,
		}},
		usageErr: true,
	}
}
