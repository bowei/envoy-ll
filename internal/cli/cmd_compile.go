package cli

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/envoyio"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func printCompileUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  ell compile [files...] [flags]

Compile one or more .ell files (or stdin when omitted / '-') into Envoy xDS v3.

Flags:
  -o <path>                     Write output atomically to path (default: stdout)
  --format <WireFormat>         Target format: bootstrap-yaml, bootstrap-json,
                                resource-yaml, resource-json, xds-snapshot-yaml,
                                xds-snapshot-json (default: bootstrap-yaml)
  --descriptor-set <pb>         Additional FileDescriptorSet .pb file (repeatable)
  --strict                      Promote warnings to errors
  --validate-envoy              Run external 'envoy --mode validate' on Bootstrap output
  --envoy-bin <path>            Explicit Envoy binary path (fallback: $ELL_ENVOY_BIN, PATH)
  --diag-format <fmt>           Diagnostic format on stderr: text, json, sarif (default: text)
  --color <mode>                ANSI color mode: auto, always, never (default: auto)
  -h, --help                    Show help
`)
}

func runCompile(ctx context.Context, args []string, ioCfg IO, gopts globalOpts) int {
	fs := flag.NewFlagSet("compile", flag.ContinueOnError)
	var (
		outPath        string
		formatStr      string
		descriptorSets stringSliceFlag
		strict         bool
		validateEnvoy  bool
		envoyBin       string
	)
	fs.StringVar(&outPath, "o", "", "output file path")
	fs.StringVar(&formatStr, "format", string(schema.FormatBootstrapYAML), "target wire format")
	fs.Var(&descriptorSets, "descriptor-set", "protobuf FileDescriptorSet path")
	fs.BoolVar(&strict, "strict", false, "promote warnings to errors")
	fs.BoolVar(&validateEnvoy, "validate-envoy", false, "run external envoy --mode validate")
	fs.StringVar(&envoyBin, "envoy-bin", "", "path to envoy binary")
	diagFmtStr, colorStr := registerCommonDiagFlags(fs, gopts)

	positionals, help, err := parseFlagsInterspersed(fs, args)
	if help {
		printCompileUsage(ioCfg.Stdout)
		return ExitOK
	}
	if err != nil {
		return finishOutcome(usageErrorOutcome(err.Error(), "run 'ell compile --help' for usage"), ioCfg, gopts)
	}

	gopts, diagErr := resolveCommonDiagFlags(*diagFmtStr, *colorStr, gopts)
	if diagErr != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*diagErr}, usageErr: true}, ioCfg, gopts)
	}

	return executeCompileOrCheck(ctx, compileCheckRequest{
		isCheck:        false,
		files:          positionals,
		outPath:        outPath,
		formatStr:      formatStr,
		descriptorSets: descriptorSets,
		strict:         strict,
		validateEnvoy:  validateEnvoy,
		envoyBin:       envoyBin,
	}, ioCfg, gopts)
}

type compileCheckRequest struct {
	isCheck        bool
	files          []string
	outPath        string
	formatStr      string
	descriptorSets []string
	strict         bool
	validateEnvoy  bool
	envoyBin       string
}

func executeCompileOrCheck(ctx context.Context, req compileCheckRequest, ioCfg IO, gopts globalOpts) int {
	targetFmt, err := schema.ParseWireFormat(req.formatStr)
	if err != nil || !targetFmt.IsOutputCapable() {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("invalid --format %q for %s", req.formatStr, cmdName(req.isCheck)),
			"supported output formats: bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, xds-snapshot-json",
		), ioCfg, gopts)
	}

	// Format guard for --validate-envoy before compiling or spawning envoy (E5201, exit 2).
	if req.validateEnvoy && targetFmt != schema.FormatBootstrapYAML && targetFmt != schema.FormatBootstrapJSON {
		d := diag.Diagnostic{
			Code:     envoyio.CodeValidatorFormatError,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("--validate-envoy only supports bootstrap-yaml or bootstrap-json format, got %q", targetFmt),
			Hint:     "compile with --format bootstrap-yaml or --format bootstrap-json, or omit --validate-envoy to rely on static PGV validation",
		}
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
	}

	// Load schema registry with optional --descriptor-set overlays.
	reg, regDiags := loadRegistry(req.descriptorSets)
	if len(regDiags) > 0 {
		return finishOutcome(runOutcome{diags: regDiags}, ioCfg, gopts)
	}

	// Read all input files (or stdin) into SourceCache.
	inputs, sources, ioDiag := readMultiInputs(req.files, ioCfg.Stdin)
	if ioDiag != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*ioDiag}, sources: sources, usageErr: true}, ioCfg, gopts)
	}

	// Parse all files, collecting every E1xxx diagnostic across all files before stopping.
	cstFiles := make([]*syntax.File, 0, len(inputs))
	var allDiags []diag.Diagnostic
	for _, in := range inputs {
		fileCST, parseDiags := syntax.Parse(in.name, in.data)
		allDiags = append(allDiags, parseDiags...)
		if fileCST != nil {
			cstFiles = append(cstFiles, fileCST)
		}
	}
	if diag.HasErrors(allDiags) {
		return finishOutcome(runOutcome{diags: allDiags, sources: sources, strict: req.strict}, ioCfg, gopts)
	}

	// Forward compile: ell check without --validate-envoy skips wire encoding
	// so any_raw blocks validate cleanly in-memory without triggering E3012.
	skipEncode := req.isCheck && !req.validateEnvoy
	res, compileDiags := compiler.Compile(ctx, cstFiles, compiler.CompileOptions{
		Registry:        reg,
		Format:          targetFmt,
		Strict:          req.strict,
		ValidateProto:   true,
		AllowUnresolved: true,
		SkipEncode:      skipEncode,
	})
	allDiags = append(allDiags, compileDiags...)

	hasErr := diag.HasErrors(allDiags) || (req.strict && hasWarnings(allDiags))
	if hasErr {
		return finishOutcome(runOutcome{diags: allDiags, sources: sources, strict: req.strict}, ioCfg, gopts)
	}

	// Optional live Envoy validation (`envoy --mode validate`).
	if req.validateEnvoy {
		logicalName := inputs[0].name
		validator := ioCfg.NewValidator(envoyio.ValidatorOptions{
			EnvoyBin:    req.envoyBin,
			LogicalName: logicalName,
			Env:         ioCfg.Env,
		})
		valDiags := validator.Validate(ctx, res.Output, res.Format)
		allDiags = append(allDiags, valDiags...)
		if diag.HasErrors(allDiags) || (req.strict && hasWarnings(allDiags)) {
			return finishOutcome(runOutcome{diags: allDiags, sources: sources, strict: req.strict}, ioCfg, gopts)
		}
	}

	// Emit compiled bytes for `ell compile`; `ell check` suppresses stdout payload.
	if !req.isCheck {
		if writeDiag := writeOutput(req.outPath, res.Output, ioCfg.Stdout); writeDiag != nil {
			allDiags = append(allDiags, *writeDiag)
			return finishOutcome(runOutcome{diags: allDiags, sources: sources, strict: req.strict, usageErr: true}, ioCfg, gopts)
		}
	}

	return finishOutcome(runOutcome{diags: allDiags, sources: sources, strict: req.strict}, ioCfg, gopts)
}

func cmdName(isCheck bool) string {
	if isCheck {
		return "check"
	}
	return "compile"
}

func hasWarnings(diags []diag.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == diag.SeverityWarning {
			return true
		}
	}
	return false
}
