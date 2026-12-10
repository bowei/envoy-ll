package cli

import (
	"context"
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
	positionals, gopts, exitCode, done := parseSubcommand(fs, args, printVersionUsage, ioCfg, gopts)
	if done {
		return exitCode
	}

	if len(positionals) > 0 {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("ell version takes no positional arguments, got %q", positionals[0]),
			"usage: ell version [--json]",
		), ioCfg, gopts)
	}

	info := ioCfg.Build
	if jsonOut {
		data, jDiag := marshalIndentedJSON(info, "version")
		if jDiag != nil {
			return finishOutcome(runOutcome{diags: []diag.Diagnostic{*jDiag}, usageErr: true}, ioCfg, gopts)
		}
		_, _ = ioCfg.Stdout.Write(data)
		return exitOK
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
	return exitOK
}
