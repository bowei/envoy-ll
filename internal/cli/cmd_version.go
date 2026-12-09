package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/envoy-little-lang/ell/internal/diag"
)

func printVersionUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  ell version [--json]

Print ell version, git commit, Go toolchain version, and bundled Envoy xDS v3 API version.

Flags:
  --json    Emit version metadata as JSON to stdout
  -h, --help Show help
`)
}

// runVersion reports version metadata without initializing SchemaRegistry so
// cold startup latency remains minimal.
func runVersion(_ context.Context, args []string, ioCfg IO, gopts globalOpts) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	var jsonOut bool
	fs.BoolVar(&jsonOut, "json", false, "emit JSON output")
	diagFmtStr, colorStr := registerCommonDiagFlags(fs, gopts)

	positionals, help, err := parseFlagsInterspersed(fs, args)
	if help {
		printVersionUsage(ioCfg.Stdout)
		return ExitOK
	}
	if err != nil {
		return finishOutcome(usageErrorOutcome(err.Error(), "run 'ell version --help' for usage"), ioCfg, gopts)
	}

	gopts, diagErr := resolveCommonDiagFlags(*diagFmtStr, *colorStr, gopts)
	if diagErr != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*diagErr}, usageErr: true}, ioCfg, gopts)
	}

	if len(positionals) > 0 {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("ell version takes no positional arguments, got %q", positionals[0]),
			"usage: ell version [--json]",
		), ioCfg, gopts)
	}

	info := ioCfg.Build
	if jsonOut {
		data, mErr := json.MarshalIndent(info, "", "  ")
		if mErr != nil {
			return finishOutcome(runOutcome{
				diags:    []diag.Diagnostic{{Code: CodeLocalIO, Severity: diag.SeverityError, Message: mErr.Error()}},
				usageErr: true,
			}, ioCfg, gopts)
		}
		data = append(data, '\n')
		_, _ = ioCfg.Stdout.Write(data)
		return ExitOK
	}

	fmt.Fprintf(ioCfg.Stdout, "ell %s\ncommit:    %s\nbuilt:     %s\ngo:        %s\nenvoy-api: %s\n",
		info.Version,
		info.Commit,
		info.BuildDate,
		info.GoVersion,
		info.EnvoyAPIVersion,
	)
	if info.EnvoyProtoCommit != "" {
		fmt.Fprintf(ioCfg.Stdout, "envoy-sha: %s\n", info.EnvoyProtoCommit)
	}
	return ExitOK
}
