package cli

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func printFmtUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  ell fmt [files...] [flags]

Format one or more .ell files (or stdin when omitted / '-') into canonical form.
Files with syntax errors are never modified.

Flags:
  -w                    Write formatted output atomically in-place (skip unchanged files)
  --check               Exit with status 3 if any file is not canonically formatted
  --diag-format <fmt>   Diagnostic format on stderr: text, json, sarif (default: text)
  --color <mode>        ANSI color mode: auto, always, never (default: auto)
  -h, --help            Show help
`)
}

// runFmt formats .ell files without initializing SchemaRegistry so cold startup
// stays well under 50ms.
func runFmt(_ context.Context, args []string, ioCfg IO, gopts globalOpts) int {
	fs := flag.NewFlagSet("fmt", flag.ContinueOnError)
	var (
		writeInPlace bool
		checkOnly    bool
	)
	fs.BoolVar(&writeInPlace, "w", false, "write result to source file instead of stdout")
	fs.BoolVar(&checkOnly, "check", false, "check if files are already formatted")
	diagFmtStr, colorStr := registerCommonDiagFlags(fs, gopts)

	positionals, help, err := parseFlagsInterspersed(fs, args)
	if help {
		printFmtUsage(ioCfg.Stdout)
		return ExitOK
	}
	if err != nil {
		return finishOutcome(usageErrorOutcome(err.Error(), "run 'ell fmt --help' for usage"), ioCfg, gopts)
	}

	gopts, diagErr := resolveCommonDiagFlags(*diagFmtStr, *colorStr, gopts)
	if diagErr != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*diagErr}, usageErr: true}, ioCfg, gopts)
	}

	if writeInPlace && checkOnly {
		d := diag.Diagnostic{
			Code:     CodeMutuallyExclusive,
			Severity: diag.SeverityError,
			Message:  "-w and --check are mutually exclusive",
			Hint:     "use -w to rewrite files in-place or --check to verify formatting without writing",
		}
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
	}

	if writeInPlace {
		if len(positionals) == 0 {
			d := diag.Diagnostic{
				Code:     CodeFmtWriteStdin,
				Severity: diag.SeverityError,
				Message:  "ell fmt -w requires one or more file paths (cannot write in-place to stdin)",
				Hint:     "pass file paths to 'ell fmt -w <file.ell>...' or omit -w to format stdin to stdout",
			}
			return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
		}
		for _, p := range positionals {
			if p == "-" {
				d := diag.Diagnostic{
					Code:     CodeFmtWriteStdin,
					Severity: diag.SeverityError,
					Message:  "ell fmt -w cannot be used with stdin ('-')",
					Hint:     "remove '-' or omit -w to format stdin to stdout",
				}
				return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
			}
		}
	}

	inputs, sources, ioDiag := readMultiInputs(positionals, ioCfg.Stdin)
	if ioDiag != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*ioDiag}, sources: sources, usageErr: true}, ioCfg, gopts)
	}

	type fmtResult struct {
		in        namedInput
		formatted []byte
		hasErr    bool
	}

	results := make([]fmtResult, 0, len(inputs))
	var allDiags []diag.Diagnostic
	var anySyntaxErr bool

	for _, in := range inputs {
		formatted, fileDiags := syntax.FormatSource(in.name, in.data)
		allDiags = append(allDiags, fileDiags...)
		fileHasErr := formatted == nil || diag.HasErrors(fileDiags)
		if fileHasErr {
			anySyntaxErr = true
		}
		results = append(results, fmtResult{
			in:        in,
			formatted: formatted,
			hasErr:    fileHasErr,
		})
	}

	if checkOnly {
		var mismatch bool
		if !anySyntaxErr {
			for _, r := range results {
				if !bytes.Equal(r.in.data, r.formatted) {
					mismatch = true
					if gopts.diagFormat == DiagFormatText {
						fmt.Fprintf(ioCfg.Stderr, "%s\n", r.in.name)
					}
				}
			}
		}
		return finishOutcome(runOutcome{
			diags:    allDiags,
			sources:  sources,
			mismatch: mismatch,
		}, ioCfg, gopts)
	}

	if writeInPlace {
		for _, r := range results {
			// Safety invariant: never overwrite a file that has syntax errors.
			if r.hasErr {
				continue
			}
			// Skip write completely on no-op formatting to avoid mtime/inode churn.
			if bytes.Equal(r.in.data, r.formatted) {
				continue
			}
			if wDiag := atomicWriteFile(r.in.path, r.formatted, 0o644); wDiag != nil {
				allDiags = append(allDiags, *wDiag)
				return finishOutcome(runOutcome{diags: allDiags, sources: sources, usageErr: true}, ioCfg, gopts)
			}
		}
		return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
	}

	// Default mode: write formatted output to stdout only when all inputs parsed cleanly.
	if !anySyntaxErr {
		for _, r := range results {
			if _, err := ioCfg.Stdout.Write(r.formatted); err != nil {
				allDiags = append(allDiags, diag.Diagnostic{
					Code:     CodeLocalIO,
					Severity: diag.SeverityError,
					Message:  fmt.Sprintf("failed to write formatted output to stdout: %v", err),
				})
				return finishOutcome(runOutcome{diags: allDiags, sources: sources, usageErr: true}, ioCfg, gopts)
			}
		}
	}

	return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
}
