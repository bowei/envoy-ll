package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/envoy-little-lang/ell/internal/decompiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func printDecompileUsage(w io.Writer) {
	_, _ = io.WriteString(w, `Usage:
  ell decompile [file] [flags]

Decompile an Envoy xDS v3 YAML/JSON, xDS snapshot, or Admin /config_dump payload
(from file or stdin when omitted / '-') into canonical .ell source.

Flags:
  -o <path>                     Write output atomically to path (default: stdout)
  --from <WireFormat>           Input format: auto, bootstrap-yaml, bootstrap-json,
                                resource-yaml, resource-json, xds-snapshot-yaml,
                                xds-snapshot-json, config-dump (default: auto)
  --descriptor-set <pb>         Additional FileDescriptorSet .pb file (repeatable)
  --no-sugar                    Emit pure Tier-2 typed blocks instead of Tier-1 sugar
  --no-aliases                  Disable automatic %type_alias shortening
  --no-let                      Disable automatic %let deduplication
  --no-string-split             Disable automatic long-string splitting
  --no-comments                 Disable preserving comments from input YAML
  --include-static              Include static resources from /config_dump (default: true)
  --include-dynamic             Include dynamic active resources from /config_dump (default: true)
  --merge-comments <file.ell>   Re-attach comments from an existing .ell file
  --stats                       Print Tier-1/2/3 coverage summary to stderr
  --diag-format <fmt>           Diagnostic format on stderr: text, json, sarif (default: text)
  --color <mode>                ANSI color mode: auto, always, never (default: auto)
  -h, --help                    Show help
`)
}

func runDecompile(ctx context.Context, args []string, ioCfg IO, gopts globalOpts) int {
	fs := flag.NewFlagSet("decompile", flag.ContinueOnError)
	var (
		outPath           string
		fromStr           string
		descriptorSets    stringSliceFlag
		noSugar           bool
		noAliases         bool
		noLet             bool
		noStringSplit     bool
		noComments        bool
		includeStatic     bool
		includeDynamic    bool
		mergeCommentsPath string
		showStats         bool
	)
	fs.StringVar(&outPath, "o", "", "output file path")
	fs.StringVar(&fromStr, "from", string(schema.FormatAuto), "input wire format")
	fs.Var(&descriptorSets, "descriptor-set", "protobuf FileDescriptorSet path")
	fs.BoolVar(&noSugar, "no-sugar", false, "emit Tier-2 typed blocks instead of Tier-1 sugar")
	fs.BoolVar(&noAliases, "no-aliases", false, "disable automatic %type_alias shortening")
	fs.BoolVar(&noLet, "no-let", false, "disable automatic %let deduplication")
	fs.BoolVar(&noStringSplit, "no-string-split", false, "disable automatic long-string splitting")
	fs.BoolVar(&noComments, "no-comments", false, "disable preserving comments from input YAML")
	fs.BoolVar(&includeStatic, "include-static", true, "include static resources from config-dump")
	fs.BoolVar(&includeDynamic, "include-dynamic", true, "include dynamic active resources from config-dump")
	fs.StringVar(&mergeCommentsPath, "merge-comments", "", "existing .ell file whose comments should be preserved")
	fs.BoolVar(&showStats, "stats", false, "print decompilation tier stats to stderr")
	diagFmtStr, colorStr := registerCommonDiagFlags(fs, gopts)

	positionals, help, err := parseFlagsInterspersed(fs, args)
	if help {
		printDecompileUsage(ioCfg.Stdout)
		return ExitOK
	}
	if err != nil {
		return finishOutcome(usageErrorOutcome(err.Error(), "run 'ell decompile --help' for usage"), ioCfg, gopts)
	}

	gopts, diagErr := resolveCommonDiagFlags(*diagFmtStr, *colorStr, gopts)
	if diagErr != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*diagErr}, usageErr: true}, ioCfg, gopts)
	}

	if len(positionals) > 1 {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("ell decompile accepts at most one input file, got %d", len(positionals)),
			"pass a single file path or omit to read from stdin",
		), ioCfg, gopts)
	}

	fromFmt, err := schema.ParseWireFormat(fromStr)
	if err != nil {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("invalid --from format %q", fromStr),
			"supported formats: auto, bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, xds-snapshot-json, config-dump",
		), ioCfg, gopts)
	}

	reg, regDiags := loadRegistry(descriptorSets)
	if len(regDiags) > 0 {
		return finishOutcome(runOutcome{diags: regDiags}, ioCfg, gopts)
	}

	inPath := ""
	if len(positionals) == 1 {
		inPath = positionals[0]
	}
	in, ioDiag := readSingleInput(inPath, ioCfg.Stdin)
	if ioDiag != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*ioDiag}, usageErr: true}, ioCfg, gopts)
	}

	sources := map[string][]byte{in.name: in.data}

	opts := decompiler.DefaultDecompileOptions()
	opts.Registry = reg
	opts.Format = fromFmt
	opts.NoSugar = noSugar
	opts.DisableTypeAliases = noAliases
	opts.DisableLetExtraction = noLet
	opts.DisableStringSplit = noStringSplit
	opts.DisableYAMLComments = noComments || mergeCommentsPath != ""
	opts.IncludeStatic = includeStatic
	opts.IncludeDynamic = includeDynamic
	opts.PreserveByteUnits = true

	res, decompDiags := decompiler.Decompile(ctx, in.data, opts)
	return finalizeDecompileOutput(res, decompDiags, sources, mergeCommentsPath, showStats, outPath, ioCfg, gopts)
}

func finalizeDecompileOutput(
	res *decompiler.DecompileResult,
	allDiags []diag.Diagnostic,
	sources map[string][]byte,
	mergeCommentsPath string,
	showStats bool,
	outPath string,
	ioCfg IO,
	gopts globalOpts,
) int {
	if diag.HasErrors(allDiags) || res == nil {
		return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
	}

	outputBytes := res.Source

	if mergeCommentsPath != "" {
		mergedBytes, mergeDiags, usageErr := applyMergeComments(mergeCommentsPath, res.CST, sources)
		allDiags = append(allDiags, mergeDiags...)
		if usageErr || diag.HasErrors(allDiags) {
			return finishOutcome(runOutcome{diags: allDiags, sources: sources, usageErr: usageErr}, ioCfg, gopts)
		}
		outputBytes = mergedBytes
	}

	if writeDiag := writeOutput(outPath, outputBytes, ioCfg.Stdout); writeDiag != nil {
		allDiags = append(allDiags, *writeDiag)
		return finishOutcome(runOutcome{diags: allDiags, sources: sources, usageErr: true}, ioCfg, gopts)
	}

	if showStats && gopts.diagFormat == DiagFormatText {
		writeDecompileStats(ioCfg.Stderr, res)
	}

	return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
}

func writeDecompileStats(w io.Writer, res *decompiler.DecompileResult) {
	if res == nil {
		return
	}
	fmt.Fprintf(w, "format: %s | tier1: %d | tier2: %d | tier3: %d | unknown_fields: %d\n",
		res.DetectedFormat,
		res.Stats.Tier1Nodes,
		res.Stats.Tier2Nodes,
		res.Stats.Tier3Nodes,
		res.Stats.UnknownFields,
	)
}

// applyMergeComments reads and parses existingPath, merges comments onto
// targetCST using syntax.MergeComments, counts unmatched comments placed after
// syntax.UnmatchedCommentsSentinel in EOFTrivia to emit W5002, and formats the
// merged CST canonically.
func applyMergeComments(existingPath string, targetCST *syntax.File, sources map[string][]byte) ([]byte, []diag.Diagnostic, bool) {
	raw, err := os.ReadFile(existingPath)
	if err != nil {
		return nil, []diag.Diagnostic{{
			Code:     CodeMergeCommentsRead,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to read --merge-comments file %q: %v", existingPath, err),
			Hint:     "verify that the existing .ell file exists and is readable",
		}}, true
	}
	if sources != nil {
		sources[existingPath] = raw
	}

	existingCST, parseDiags := syntax.Parse(existingPath, raw)
	if diag.HasErrors(parseDiags) {
		diags := append([]diag.Diagnostic(nil), parseDiags...)
		diags = append(diags, diag.Diagnostic{
			Code:     CodeMergeCommentsParse,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("cannot merge comments from invalid ELL file %q", existingPath),
			Span:     diag.Span{File: existingPath},
			Hint:     "fix the syntax errors in the existing .ell file or omit --merge-comments",
		})
		return nil, diags, false
	}

	mergedCST := syntax.MergeComments(existingCST, targetCST)
	diags := append([]diag.Diagnostic(nil), parseDiags...)

	if unmatched := countUnmatchedComments(mergedCST); unmatched > 0 {
		diags = append(diags, diag.Diagnostic{
			Code:     CodeWarnUnmatchedComments,
			Severity: diag.SeverityWarning,
			Message: fmt.Sprintf(
				"%d comment(s) from %s had no matching block/attribute in the decompiled config and were preserved at end of file under %s",
				unmatched, existingPath, syntax.UnmatchedCommentsSentinel,
			),
			Span: diag.Span{File: existingPath},
			Hint: "review the preserved comments at the end of the decompiled file",
		})
	}

	return syntax.Format(mergedCST), diags, false
}

// countUnmatchedComments counts TriviaComment entries in file.EOFTrivia that
// follow the canonical syntax.UnmatchedCommentsSentinel ("# ell:unmatched-comments").
func countUnmatchedComments(file *syntax.File) int {
	if file == nil {
		return 0
	}
	seenSentinel := false
	count := 0
	for _, tr := range file.EOFTrivia {
		if tr.Kind != syntax.TriviaComment {
			continue
		}
		trimmed := strings.TrimSpace(tr.Text)
		if !seenSentinel {
			if trimmed == syntax.UnmatchedCommentsSentinel {
				seenSentinel = true
			}
			continue
		}
		if trimmed != syntax.UnmatchedCommentsSentinel {
			count++
		}
	}
	return count
}
