package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/decompiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/elldiff"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func printDiffUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  ell diff <left> <right> [flags]

Semantically compare two Envoy configurations (.ell or any Envoy xDS v3 wire
format: bootstrap, resource, xds-snapshot, or /config_dump).
Exits 0 if semantically equivalent, 3 if differences are found, 1 on error.

Flags:
  --left-format <fmt>           Left input format: auto, ell, or WireFormat (default: auto)
  --right-format <fmt>          Right input format: auto, ell, or WireFormat (default: auto)
  --descriptor-set <pb>         Additional FileDescriptorSet .pb file (repeatable)
  --html                        Emit standalone interactive HTML structural diff with dataflow graph and proto docs
  -o <path>                     Write diff output atomically to path (default: stdout)
  --theme <name>                Color theme for --html: dark, light, monokai, nord, solarized, ansi16
                                (default: $ELL_THEME or dark)
  --json                        Emit structured JSON diff report
  --diag-format <fmt>           Diagnostic format on stderr: text, json, sarif (default: text)
  --color <mode>                ANSI color mode: auto, always, never (default: auto)
  -h, --help                    Show help
`)
}

type diffSideKind struct {
	isELL      bool
	wireFormat schema.WireFormat
	ambiguous  bool
}

type diffJSONOutput struct {
	LeftFormat  string            `json:"left_format"`
	RightFormat string            `json:"right_format"`
	Equivalent  bool              `json:"equivalent"`
	Summary     string            `json:"summary"`
	Differences []equiv.DiffEntry `json:"differences"`
	Diagnostics []jsonDiagnostic  `json:"diagnostics"`
}

func runDiff(ctx context.Context, args []string, ioCfg IO, gopts globalOpts) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	var (
		leftFormatStr  string
		rightFormatStr string
		descriptorSets stringSliceFlag
		jsonOut        bool
		htmlOut        bool
		outPath        string
		themeName      string
	)
	fs.StringVar(&leftFormatStr, "left-format", "auto", "left side format (auto|ell|<WireFormat>)")
	fs.StringVar(&rightFormatStr, "right-format", "auto", "right side format (auto|ell|<WireFormat>)")
	fs.Var(&descriptorSets, "descriptor-set", "protobuf FileDescriptorSet path")
	fs.BoolVar(&jsonOut, "json", false, "emit structured JSON diff report")
	fs.BoolVar(&htmlOut, "html", false, "emit standalone interactive HTML structural diff")
	fs.StringVar(&outPath, "o", "", "output file path")
	fs.StringVar(&themeName, "theme", "", "color theme for --html output")
	diagFmtStr, colorStr := registerCommonDiagFlags(fs, gopts)

	positionals, help, err := parseFlagsInterspersed(fs, args)
	if help {
		printDiffUsage(ioCfg.Stdout)
		return ExitOK
	}
	if err != nil {
		return finishOutcome(usageErrorOutcome(err.Error(), "run 'ell diff --help' for usage"), ioCfg, gopts)
	}

	gopts, diagErr := resolveCommonDiagFlags(*diagFmtStr, *colorStr, gopts)
	if diagErr != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*diagErr}, usageErr: true}, ioCfg, gopts)
	}

	if htmlOut && jsonOut {
		d := diag.Diagnostic{
			Code:     CodeMutuallyExclusive,
			Severity: diag.SeverityError,
			Message:  "--html and --json are mutually exclusive",
			Hint:     "specify either --html or --json, not both",
		}
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
	}

	themeExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "theme" {
			themeExplicit = true
		}
	})
	var resolvedTheme viewTheme
	if htmlOut || themeExplicit {
		resolvedName := strings.TrimSpace(themeName)
		if resolvedName == "" {
			resolvedName = strings.TrimSpace(ioCfg.Env("ELL_THEME"))
		}
		if resolvedName == "" {
			resolvedName = "dark"
		}
		t, ok := lookupViewTheme(resolvedName)
		if !ok {
			return finishOutcome(usageErrorOutcome(
				fmt.Sprintf("unknown --theme %q", resolvedName),
				"available themes: "+strings.Join(viewThemeOrder, ", "),
			), ioCfg, gopts)
		}
		resolvedTheme = t
	}

	if len(positionals) != 2 {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("ell diff requires exactly 2 arguments (<left> <right>), got %d", len(positionals)),
			"usage: ell diff <left> <right>",
		), ioCfg, gopts)
	}

	if positionals[0] == "-" && positionals[1] == "-" {
		d := diag.Diagnostic{
			Code:     CodeDuplicateStdin,
			Severity: diag.SeverityError,
			Message:  "stdin ('-') cannot be used for both <left> and <right> in ell diff",
			Hint:     "pass at least one file path alongside '-'",
		}
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
	}

	// Validate explicit --left-format / --right-format flags before reading files.
	if err := validateDiffFormatFlag(leftFormatStr); err != nil {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("invalid --left-format %q", leftFormatStr),
			"supported values: auto, ell, bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, xds-snapshot-json, config-dump",
		), ioCfg, gopts)
	}
	if err := validateDiffFormatFlag(rightFormatStr); err != nil {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("invalid --right-format %q", rightFormatStr),
			"supported values: auto, ell, bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, xds-snapshot-json, config-dump",
		), ioCfg, gopts)
	}

	reg, regDiags := loadRegistry(descriptorSets)
	if len(regDiags) > 0 {
		return finishOutcome(runOutcome{diags: regDiags}, ioCfg, gopts)
	}

	leftIn, ioDiag := readSingleInput(positionals[0], ioCfg.Stdin)
	if ioDiag != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*ioDiag}, usageErr: true}, ioCfg, gopts)
	}
	rightIn, ioDiag := readSingleInput(positionals[1], ioCfg.Stdin)
	if ioDiag != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*ioDiag}, usageErr: true}, ioCfg, gopts)
	}

	sources := map[string][]byte{
		leftIn.name:  leftIn.data,
		rightIn.name: rightIn.data,
	}

	leftKind := resolveDiffSideKind(leftIn.path, leftFormatStr, leftIn.data)
	rightKind := resolveDiffSideKind(rightIn.path, rightFormatStr, rightIn.data)

	var allDiags []diag.Diagnostic
	if leftKind.ambiguous {
		allDiags = append(allDiags, diag.Diagnostic{
			Code:     CodeWarnAutoDetect,
			Severity: diag.SeverityWarning,
			Message:  fmt.Sprintf("inferred format %q for %s without a file extension", diffKindLabel(leftKind), leftIn.name),
			Hint:     "pass --left-format explicitly to suppress auto-detection ambiguity",
		})
	}
	if rightKind.ambiguous {
		allDiags = append(allDiags, diag.Diagnostic{
			Code:     CodeWarnAutoDetect,
			Severity: diag.SeverityWarning,
			Message:  fmt.Sprintf("inferred format %q for %s without a file extension", diffKindLabel(rightKind), rightIn.name),
			Hint:     "pass --right-format explicitly to suppress auto-detection ambiguity",
		})
	}

	var (
		leftEnvs, rightEnvs []*schema.XDSMessage
		leftCST, rightCST   *syntax.File
		leftLabel           string
		rightLabel          string
	)

	switch {
	case !leftKind.isELL && !rightKind.isELL:
		// Both sides are Envoy wire formats.
		var leftDet, rightDet schema.WireFormat
		var leftDiags, rightDiags []diag.Diagnostic
		leftEnvs, leftDet, leftDiags = schema.DecodeWire(leftIn.data, leftKind.wireFormat, reg, schema.DefaultDecodeOptions())
		allDiags = append(allDiags, leftDiags...)
		rightEnvs, rightDet, rightDiags = schema.DecodeWire(rightIn.data, rightKind.wireFormat, reg, schema.DefaultDecodeOptions())
		allDiags = append(allDiags, rightDiags...)
		if diag.HasErrors(allDiags) {
			return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
		}
		leftLabel = string(leftDet)
		rightLabel = string(rightDet)

	case leftKind.isELL && !rightKind.isELL:
		// Decode wire side first to select matching compile target format.
		var rightDet schema.WireFormat
		var wireDiags []diag.Diagnostic
		rightEnvs, rightDet, wireDiags = schema.DecodeWire(rightIn.data, rightKind.wireFormat, reg, schema.DefaultDecodeOptions())
		allDiags = append(allDiags, wireDiags...)
		if diag.HasErrors(allDiags) {
			return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
		}
		targetFmt := pairCompileTargetForWire(rightDet)
		var ellDiags []diag.Diagnostic
		leftEnvs, ellDiags = compileELLForDiff(ctx, leftIn, targetFmt, reg)
		allDiags = append(allDiags, ellDiags...)
		if diag.HasErrors(allDiags) {
			return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
		}
		leftLabel = "ell"
		rightLabel = string(rightDet)

	case !leftKind.isELL && rightKind.isELL:
		// Decode wire side first to select matching compile target format.
		var leftDet schema.WireFormat
		var wireDiags []diag.Diagnostic
		leftEnvs, leftDet, wireDiags = schema.DecodeWire(leftIn.data, leftKind.wireFormat, reg, schema.DefaultDecodeOptions())
		allDiags = append(allDiags, wireDiags...)
		if diag.HasErrors(allDiags) {
			return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
		}
		targetFmt := pairCompileTargetForWire(leftDet)
		var ellDiags []diag.Diagnostic
		rightEnvs, ellDiags = compileELLForDiff(ctx, rightIn, targetFmt, reg)
		allDiags = append(allDiags, ellDiags...)
		if diag.HasErrors(allDiags) {
			return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
		}
		leftLabel = string(leftDet)
		rightLabel = "ell"

	default:
		// Both sides are ELL.
		var leftParseDiags, rightParseDiags []diag.Diagnostic
		leftCST, leftParseDiags = syntax.Parse(leftIn.name, leftIn.data)
		rightCST, rightParseDiags = syntax.Parse(rightIn.name, rightIn.data)
		allDiags = append(allDiags, leftParseDiags...)
		allDiags = append(allDiags, rightParseDiags...)
		if diag.HasErrors(allDiags) {
			return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
		}

		leftDoc, leftLowerDiags := compiler.LowerCST([]*syntax.File{leftCST}, reg)
		rightDoc, rightLowerDiags := compiler.LowerCST([]*syntax.File{rightCST}, reg)
		allDiags = append(allDiags, leftLowerDiags...)
		allDiags = append(allDiags, rightLowerDiags...)
		if diag.HasErrors(allDiags) {
			return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
		}

		targetFmt := schema.FormatResourceYAML
		if isBootstrapCompatibleIR(leftDoc) && isBootstrapCompatibleIR(rightDoc) {
			targetFmt = schema.FormatBootstrapYAML
		}

		opts := compiler.CompileOptions{
			Registry:        reg,
			Format:          targetFmt,
			ValidateProto:   false,
			AllowUnresolved: true,
			SkipEncode:      true,
		}
		leftRes, lDiags := compiler.CompileIR(ctx, leftDoc, opts)
		rightRes, rDiags := compiler.CompileIR(ctx, rightDoc, opts)
		allDiags = append(allDiags, lDiags...)
		allDiags = append(allDiags, rDiags...)
		if diag.HasErrors(allDiags) {
			return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
		}
		leftEnvs = leftRes.Envelopes
		rightEnvs = rightRes.Envelopes
		leftLabel = "ell"
		rightLabel = "ell"
	}

	report, cmpErr := equiv.CompareEnvelopes(leftEnvs, rightEnvs, equiv.DefaultCompareOptions(reg))
	if cmpErr != nil {
		var eqErr *equiv.EquivError
		if errors.As(cmpErr, &eqErr) {
			allDiags = append(allDiags, eqErr.Diag)
		} else {
			allDiags = append(allDiags, diag.Diagnostic{
				Code:     "E6000",
				Severity: diag.SeverityError,
				Message:  cmpErr.Error(),
			})
		}
		return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
	}

	allDiags = append(allDiags, report.Diagnostics...)

	if htmlOut {
		if !(leftKind.isELL && rightKind.isELL) {
			var leftDecDiags, rightDecDiags []diag.Diagnostic
			leftCST, leftDecDiags = decompileEnvelopesForHTMLDiff(ctx, leftIn.name, leftEnvs, reg)
			allDiags = append(allDiags, leftDecDiags...)
			rightCST, rightDecDiags = decompileEnvelopesForHTMLDiff(ctx, rightIn.name, rightEnvs, reg)
			allDiags = append(allDiags, rightDecDiags...)
			if diag.HasErrors(allDiags) {
				return finishOutcome(runOutcome{diags: allDiags, sources: sources}, ioCfg, gopts)
			}
		}

		docs, docDiags := loadProtoDocs(descriptorSets)
		if len(docDiags) > 0 {
			allDiags = append(allDiags, docDiags...)
			return finishOutcome(runOutcome{diags: allDiags, sources: sources, usageErr: true}, ioCfg, gopts)
		}

		docDiff := elldiff.CompareFiles(leftCST, rightCST)
		xdsSummary := ""
		if !report.Equivalent {
			xdsSummary = report.Summary
			if xdsSummary == "" && len(report.Differences) > 0 {
				xdsSummary = fmt.Sprintf("%d xDS difference(s)", len(report.Differences))
			}
		}
		rendered := renderHTMLDiff(docDiff, diffHTMLOptions{
			LeftTitle:           leftIn.name,
			RightTitle:          rightIn.name,
			LeftFormat:          leftLabel,
			RightFormat:         rightLabel,
			ThemeName:           resolvedTheme.Name,
			ShowLineNumbers:     true,
			XDSReportEquivalent: report.Equivalent,
			XDSReportSummary:    xdsSummary,
			XDSDiffCount:        len(report.Differences),
			Docs:                docs,
		})
		if writeDiag := writeOutput(outPath, []byte(rendered), ioCfg.Stdout); writeDiag != nil {
			allDiags = append(allDiags, *writeDiag)
			return finishOutcome(runOutcome{diags: allDiags, sources: sources, usageErr: true}, ioCfg, gopts)
		}
	} else if jsonOut {
		diffs := report.Differences
		if diffs == nil {
			diffs = []equiv.DiffEntry{}
		}
		payload := diffJSONOutput{
			LeftFormat:  leftLabel,
			RightFormat: rightLabel,
			Equivalent:  report.Equivalent,
			Summary:     report.Summary,
			Differences: diffs,
			Diagnostics: toJSONDiagnostics(report.Diagnostics),
		}
		data, mErr := json.MarshalIndent(payload, "", "  ")
		if mErr != nil {
			allDiags = append(allDiags, diag.Diagnostic{
				Code:     CodeLocalIO,
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("failed to marshal diff JSON: %v", mErr),
			})
			return finishOutcome(runOutcome{diags: allDiags, sources: sources, usageErr: true}, ioCfg, gopts)
		}
		data = append(data, '\n')
		if writeDiag := writeOutput(outPath, data, ioCfg.Stdout); writeDiag != nil {
			allDiags = append(allDiags, *writeDiag)
			return finishOutcome(runOutcome{diags: allDiags, sources: sources, usageErr: true}, ioCfg, gopts)
		}
	} else if !report.Equivalent {
		var buf bytes.Buffer
		renderTextDiff(&buf, leftIn.name, leftLabel, rightIn.name, rightLabel, report)
		if writeDiag := writeOutput(outPath, buf.Bytes(), ioCfg.Stdout); writeDiag != nil {
			allDiags = append(allDiags, *writeDiag)
			return finishOutcome(runOutcome{diags: allDiags, sources: sources, usageErr: true}, ioCfg, gopts)
		}
	} else if outPath != "" {
		if writeDiag := writeOutput(outPath, nil, ioCfg.Stdout); writeDiag != nil {
			allDiags = append(allDiags, *writeDiag)
			return finishOutcome(runOutcome{diags: allDiags, sources: sources, usageErr: true}, ioCfg, gopts)
		}
	}

	return finishOutcome(runOutcome{
		diags:    allDiags,
		sources:  sources,
		mismatch: !report.Equivalent,
	}, ioCfg, gopts)
}

func decompileEnvelopesForHTMLDiff(
	ctx context.Context,
	name string,
	envs []*schema.XDSMessage,
	reg *schema.SchemaRegistry,
) (*syntax.File, []diag.Diagnostic) {
	if len(envs) == 0 {
		return &syntax.File{Path: name}, nil
	}
	decOpts := decompiler.DefaultDecompileOptions()
	decOpts.Registry = reg
	decOpts.DisableLetExtraction = true
	res, decDiags := decompiler.DecompileEnvelopes(ctx, envs, decOpts)
	if diag.HasErrors(decDiags) || res == nil {
		return nil, decDiags
	}
	fileCST, parseDiags := syntax.Parse(name, res.Source)
	all := append(decDiags, parseDiags...)
	if diag.HasErrors(all) {
		return nil, all
	}
	return fileCST, all
}

func validateDiffFormatFlag(s string) error {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || trimmed == "auto" || trimmed == "ell" {
		return nil
	}
	_, err := schema.ParseWireFormat(trimmed)
	return err
}

func resolveDiffSideKind(path, flagFmt string, data []byte) diffSideKind {
	trimmed := strings.TrimSpace(flagFmt)
	if trimmed != "" && trimmed != "auto" {
		if trimmed == "ell" {
			return diffSideKind{isELL: true}
		}
		wf, _ := schema.ParseWireFormat(trimmed)
		return diffSideKind{isELL: false, wireFormat: wf}
	}

	// Extension-based detection first.
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".ell":
		return diffSideKind{isELL: true}
	case ".yaml", ".yml", ".json":
		return diffSideKind{isELL: false, wireFormat: schema.FormatAuto}
	}

	// Content sniffing for stdin or extensionless paths.
	return sniffDiffContent(data)
}

func sniffDiffContent(data []byte) diffSideKind {
	trimmed := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	trimmed = bytes.TrimSpace(trimmed)
	if len(trimmed) == 0 {
		return diffSideKind{isELL: false, wireFormat: schema.FormatAuto}
	}
	// JSON object or array.
	if trimmed[0] == '{' || trimmed[0] == '[' {
		return diffSideKind{isELL: false, wireFormat: schema.FormatAuto}
	}
	// YAML multi-document separator.
	if bytes.HasPrefix(trimmed, []byte("---")) {
		return diffSideKind{isELL: false, wireFormat: schema.FormatAuto}
	}

	// Inspect first non-empty, non-comment line.
	lines := strings.Split(string(trimmed), "\n")
	for _, line := range lines {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		// ELL top-level statements: `envoy_api = "v3"` or `bootstrap {` or `listener "x" {`
		if strings.Contains(l, "=") || strings.HasSuffix(l, "{") {
			return diffSideKind{isELL: true}
		}
		// YAML mapping key: `static_resources:` or `node:`
		if strings.Contains(l, ":") {
			return diffSideKind{isELL: false, wireFormat: schema.FormatAuto}
		}
		break
	}

	// Fallback: try parsing as ELL cleanly.
	if _, diags := syntax.Parse("<sniff>", data); !diag.HasErrors(diags) {
		return diffSideKind{isELL: true, ambiguous: true}
	}
	return diffSideKind{isELL: false, wireFormat: schema.FormatAuto, ambiguous: true}
}

func diffKindLabel(k diffSideKind) string {
	if k.isELL {
		return "ell"
	}
	return string(k.wireFormat)
}

func pairCompileTargetForWire(detected schema.WireFormat) schema.WireFormat {
	switch detected {
	case schema.FormatXDSSnapshotYAML, schema.FormatXDSSnapshotJSON:
		return schema.FormatXDSSnapshotYAML
	case schema.FormatResourceYAML, schema.FormatResourceJSON, schema.FormatConfigDump:
		return schema.FormatResourceYAML
	default:
		return schema.FormatBootstrapYAML
	}
}

func compileELLForDiff(ctx context.Context, in namedInput, targetFmt schema.WireFormat, reg *schema.SchemaRegistry) ([]*schema.XDSMessage, []diag.Diagnostic) {
	fileCST, parseDiags := syntax.Parse(in.name, in.data)
	if diag.HasErrors(parseDiags) {
		return nil, parseDiags
	}
	res, compileDiags := compiler.Compile(ctx, []*syntax.File{fileCST}, compiler.CompileOptions{
		Registry:        reg,
		Format:          targetFmt,
		ValidateProto:   false,
		AllowUnresolved: true,
		SkipEncode:      true,
	})
	all := append(parseDiags, compileDiags...)
	if diag.HasErrors(all) || res == nil {
		return nil, all
	}
	return res.Envelopes, all
}

// isBootstrapCompatibleIR reports whether doc can be compiled to Bootstrap
// without triggering E3004 (i.e. contains no standalone route_config/endpoints
// or non-Bootstrap-embeddable typed roots).
func isBootstrapCompatibleIR(doc *ir.IRDocument) bool {
	if doc == nil {
		return true
	}
	for _, r := range doc.Resources {
		if r == nil {
			continue
		}
		switch r.Kind {
		case ir.KindRouteConfig, ir.KindEndpoints:
			return false
		case ir.KindTypedResource:
			if tm, ok := r.Spec.(*ir.TypedMessage); ok && tm != nil {
				u := tm.TypeURL
				if !strings.HasSuffix(u, "envoy.config.bootstrap.v3.Bootstrap") &&
					!strings.HasSuffix(u, "envoy.config.listener.v3.Listener") &&
					!strings.HasSuffix(u, "envoy.config.cluster.v3.Cluster") &&
					!strings.HasSuffix(u, "envoy.extensions.transport_sockets.tls.v3.Secret") {
					return false
				}
			}
		}
	}
	return true
}

func renderTextDiff(w io.Writer, leftName, leftFmt, rightName, rightFmt string, report *equiv.EquivalenceReport) {
	fmt.Fprintf(w, "diff %s (%s) vs %s (%s)\n", leftName, leftFmt, rightName, rightFmt)
	for _, d := range report.Differences {
		path := d.Path
		if path == "" {
			path = "<root>"
		}
		switch d.Kind {
		case equiv.DiffMissingRight:
			fmt.Fprintf(w, "- %s: %s (missing in right)\n", path, d.Left)
		case equiv.DiffMissingLeft:
			fmt.Fprintf(w, "+ %s: %s (missing in left)\n", path, d.Right)
		case equiv.DiffValueChanged:
			fmt.Fprintf(w, "~ %s: %s != %s\n", path, d.Left, d.Right)
		case equiv.DiffTypeChanged:
			fmt.Fprintf(w, "~ %s: type %s != %s\n", path, d.Left, d.Right)
		case equiv.DiffOrderChanged:
			fmt.Fprintf(w, "↕ %s: %s != %s\n", path, d.Left, d.Right)
		case equiv.DiffUnknownField:
			fmt.Fprintf(w, "? %s: %s != %s\n", path, d.Left, d.Right)
		default:
			fmt.Fprintf(w, "~ %s: %s != %s\n", path, d.Left, d.Right)
		}
	}
	if report.Summary != "" {
		fmt.Fprintf(w, "%s\n", report.Summary)
	}
}
