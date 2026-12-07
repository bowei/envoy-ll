package cli

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
)

func printCheckUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  ell check [files...] [flags]

Validate one or more .ell files (or stdin when omitted / '-') without emitting output.

Flags:
  --format <WireFormat>         Target format to validate against: bootstrap-yaml,
                                bootstrap-json, resource-yaml, resource-json,
                                xds-snapshot-yaml, xds-snapshot-json
                                (default: bootstrap-yaml)
  --descriptor-set <pb>         Additional FileDescriptorSet .pb file (repeatable)
  --strict                      Promote warnings to errors
  --validate-envoy              Run external 'envoy --mode validate' on Bootstrap output
  --envoy-bin <path>            Explicit Envoy binary path (fallback: $ELL_ENVOY_BIN, PATH)
  --diag-format <fmt>           Diagnostic format on stderr: text, json, sarif (default: text)
  --color <mode>                ANSI color mode: auto, always, never (default: auto)
  -h, --help                    Show help
`)
}

func runCheck(ctx context.Context, args []string, ioCfg IO, gopts globalOpts) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	var (
		formatStr      string
		descriptorSets stringSliceFlag
		strict         bool
		validateEnvoy  bool
		envoyBin       string
	)
	fs.StringVar(&formatStr, "format", string(schema.FormatBootstrapYAML), "target wire format")
	fs.Var(&descriptorSets, "descriptor-set", "protobuf FileDescriptorSet path")
	fs.BoolVar(&strict, "strict", false, "promote warnings to errors")
	fs.BoolVar(&validateEnvoy, "validate-envoy", false, "run external envoy --mode validate")
	fs.StringVar(&envoyBin, "envoy-bin", "", "path to envoy binary")
	diagFmtStr, colorStr := registerCommonDiagFlags(fs, gopts)

	positionals, help, err := parseFlagsInterspersed(fs, args)
	if help {
		printCheckUsage(ioCfg.Stdout)
		return ExitOK
	}
	if err != nil {
		return finishOutcome(usageErrorOutcome(err.Error(), "run 'ell check --help' for usage"), ioCfg, gopts)
	}

	gopts, diagErr := resolveCommonDiagFlags(*diagFmtStr, *colorStr, gopts)
	if diagErr != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*diagErr}, usageErr: true}, ioCfg, gopts)
	}

	return executeCompileOrCheck(ctx, compileCheckRequest{
		isCheck:        true,
		files:          positionals,
		formatStr:      formatStr,
		descriptorSets: descriptorSets,
		strict:         strict,
		validateEnvoy:  validateEnvoy,
		envoyBin:       envoyBin,
	}, ioCfg, gopts)
}
