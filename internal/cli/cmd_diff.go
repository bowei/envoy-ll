package cli

import (
	"bytes"
	"context"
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
	"github.com/envoy-little-lang/ell/internal/htmlview"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/types/descriptorpb"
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

type loadedDiffSides struct {
	leftEnvs, rightEnvs []*schema.XDSMessage
	leftCST, rightCST   *syntax.File
	leftLabel           string
	rightLabel          string
	diags               []diag.Diagnostic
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

	positionals, gopts, exitCode, done := parseSubcommand(fs, args, printDiffUsage, ioCfg, gopts)
	if done {
		return exitCode
	}

	if htmlOut && jsonOut {
		d := diag.Diagnostic{
			Code:     codeMutuallyExclusive,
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
		t, themeErr := resolveViewTheme(themeName, ioCfg.Env)
		if themeErr != nil {
			return finishOutcome(*themeErr, ioCfg, gopts)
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
			Code:     codeDuplicateStdin,
			Severity: diag.SeverityError,
			Message:  "stdin ('-') cannot be used for both <left> and <right> in ell diff",
			Hint:     "pass at least one file path alongside '-'",
		}
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
	}

	// Validate explicit --left-format / --right-format flags before reading files.
	const formatHint = "supported values: auto, ell, bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, xds-snapshot-json, config-dump"
	if err := validateDiffFormatFlag(leftFormatStr); err != nil {
		return finishOutcome(usageErrorOutcome(fmt.Sprintf("invalid --left-format %q", leftFormatStr), formatHint), ioCfg, gopts)
	}
	if err := validateDiffFormatFlag(rightFormatStr); err != nil {
		return finishOutcome(usageErrorOutcome(fmt.Sprintf("invalid --right-format %q", rightFormatStr), formatHint), ioCfg, gopts)
	}

	reg, fdsList, regDiags := loadRegistryWithDescriptors(descriptorSets)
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

	sides := loadDiffSidePair(ctx, leftIn, rightIn, leftKind, rightKind, reg)
	if diag.HasErrors(sides.diags) {
		return finishOutcome(runOutcome{diags: sides.diags, sources: sources}, ioCfg, gopts)
	}

	report, cmpErr := equiv.CompareEnvelopes(sides.leftEnvs, sides.rightEnvs, equiv.DefaultCompareOptions(reg))
	if cmpErr != nil {
		var eqErr *equiv.EquivError
		if errors.As(cmpErr, &eqErr) {
			sides.diags = append(sides.diags, eqErr.Diag)
		} else {
			sides.diags = append(sides.diags, diag.Diagnostic{
				Code:     "E6000",
				Severity: diag.SeverityError,
				Message:  cmpErr.Error(),
			})
		}
		return finishOutcome(runOutcome{diags: sides.diags, sources: sources}, ioCfg, gopts)
	}

	allDiags := append(sides.diags, report.Diagnostics...)
	usageErr := emitDiffOutput(ctx, diffOutputParams{
		leftIn:        leftIn,
		rightIn:       rightIn,
		leftKind:      leftKind,
		rightKind:     rightKind,
		sides:         sides,
		report:        report,
		reg:           reg,
		fdsList:       fdsList,
		htmlOut:       htmlOut,
		jsonOut:       jsonOut,
		outPath:       outPath,
		resolvedTheme: resolvedTheme.Name,
		ioCfg:         ioCfg,
	}, &allDiags)
	return finishOutcome(runOutcome{
		diags:    allDiags,
		sources:  sources,
		mismatch: !report.Equivalent,
		usageErr: usageErr,
	}, ioCfg, gopts)
}

func loadWireAndELLPair(
	ctx context.Context,
	wireIn namedInput, wireKind diffSideKind,
	ellIn namedInput,
	reg *schema.SchemaRegistry,
) (wireEnvs, ellEnvs []*schema.XDSMessage, wireLabel string, diags []diag.Diagnostic) {
	var wireDet schema.WireFormat
	wireEnvs, wireDet, diags = schema.DecodeWire(wireIn.data, wireKind.wireFormat, reg, schema.DefaultDecodeOptions())
	if diag.HasErrors(diags) {
		return nil, nil, "", diags
	}
	targetFmt := pairCompileTargetForWire(wireDet)
	var ellDiags []diag.Diagnostic
	ellEnvs, ellDiags = compileELLForDiff(ctx, ellIn, targetFmt, reg)
	diags = append(diags, ellDiags...)
	return wireEnvs, ellEnvs, string(wireDet), diags
}

func loadDiffSidePair(
	ctx context.Context,
	leftIn, rightIn namedInput,
	leftKind, rightKind diffSideKind,
	reg *schema.SchemaRegistry,
) loadedDiffSides {
	var out loadedDiffSides
	if leftKind.ambiguous {
		out.diags = append(out.diags, diag.Diagnostic{
			Code:     codeWarnAutoDetect,
			Severity: diag.SeverityWarning,
			Message:  fmt.Sprintf("inferred format %q for %s without a file extension", diffKindLabel(leftKind), leftIn.name),
			Hint:     "pass --left-format explicitly to suppress auto-detection ambiguity",
		})
	}
	if rightKind.ambiguous {
		out.diags = append(out.diags, diag.Diagnostic{
			Code:     codeWarnAutoDetect,
			Severity: diag.SeverityWarning,
			Message:  fmt.Sprintf("inferred format %q for %s without a file extension", diffKindLabel(rightKind), rightIn.name),
			Hint:     "pass --right-format explicitly to suppress auto-detection ambiguity",
		})
	}

	switch {
	case !leftKind.isELL && !rightKind.isELL:
		var leftDet, rightDet schema.WireFormat
		var leftDiags, rightDiags []diag.Diagnostic
		out.leftEnvs, leftDet, leftDiags = schema.DecodeWire(leftIn.data, leftKind.wireFormat, reg, schema.DefaultDecodeOptions())
		out.diags = append(out.diags, leftDiags...)
		out.rightEnvs, rightDet, rightDiags = schema.DecodeWire(rightIn.data, rightKind.wireFormat, reg, schema.DefaultDecodeOptions())
		out.diags = append(out.diags, rightDiags...)
		out.leftLabel = string(leftDet)
		out.rightLabel = string(rightDet)

	case leftKind.isELL && !rightKind.isELL:
		var diags []diag.Diagnostic
		out.rightEnvs, out.leftEnvs, out.rightLabel, diags = loadWireAndELLPair(ctx, rightIn, rightKind, leftIn, reg)
		out.diags = append(out.diags, diags...)
		out.leftLabel = "ell"

	case !leftKind.isELL && rightKind.isELL:
		var diags []diag.Diagnostic
		out.leftEnvs, out.rightEnvs, out.leftLabel, diags = loadWireAndELLPair(ctx, leftIn, leftKind, rightIn, reg)
		out.diags = append(out.diags, diags...)
		out.rightLabel = "ell"

	default:
		var leftParseDiags, rightParseDiags []diag.Diagnostic
		out.leftCST, leftParseDiags = syntax.Parse(leftIn.name, leftIn.data)
		out.rightCST, rightParseDiags = syntax.Parse(rightIn.name, rightIn.data)
		out.diags = append(out.diags, leftParseDiags...)
		out.diags = append(out.diags, rightParseDiags...)
		if diag.HasErrors(out.diags) {
			return out
		}

		leftDoc, leftLowerDiags := compiler.LowerCST([]*syntax.File{out.leftCST}, reg)
		rightDoc, rightLowerDiags := compiler.LowerCST([]*syntax.File{out.rightCST}, reg)
		out.diags = append(out.diags, leftLowerDiags...)
		out.diags = append(out.diags, rightLowerDiags...)
		if diag.HasErrors(out.diags) {
			return out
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
		out.diags = append(out.diags, lDiags...)
		out.diags = append(out.diags, rDiags...)
		if diag.HasErrors(out.diags) {
			return out
		}
		out.leftEnvs = leftRes.Envelopes
		out.rightEnvs = rightRes.Envelopes
		out.leftLabel = "ell"
		out.rightLabel = "ell"
	}
	return out
}

type diffOutputParams struct {
	leftIn, rightIn     namedInput
	leftKind, rightKind diffSideKind
	sides               loadedDiffSides
	report              *equiv.EquivalenceReport
	reg                 *schema.SchemaRegistry
	fdsList             []*descriptorpb.FileDescriptorSet
	htmlOut, jsonOut    bool
	outPath             string
	resolvedTheme       string
	ioCfg               IO
}

func emitDiffOutput(ctx context.Context, p diffOutputParams, allDiags *[]diag.Diagnostic) (usageErr bool) {
	switch {
	case p.htmlOut:
		leftCST, rightCST := p.sides.leftCST, p.sides.rightCST
		if !(p.leftKind.isELL && p.rightKind.isELL) {
			var leftDecDiags, rightDecDiags []diag.Diagnostic
			leftCST, leftDecDiags = decompileEnvelopesForHTMLDiff(ctx, p.leftIn.name, p.sides.leftEnvs, p.reg)
			*allDiags = append(*allDiags, leftDecDiags...)
			rightCST, rightDecDiags = decompileEnvelopesForHTMLDiff(ctx, p.rightIn.name, p.sides.rightEnvs, p.reg)
			*allDiags = append(*allDiags, rightDecDiags...)
			if diag.HasErrors(*allDiags) {
				return false
			}
		}

		docs, docErr := htmlview.LoadProtoDocsFromDescriptorSets(p.fdsList)
		if docErr != nil {
			*allDiags = append(*allDiags, diag.Errorf(codeLocalIO, diag.Span{}, "%v", docErr))
			return true
		}

		docDiff := elldiff.CompareFiles(leftCST, rightCST)
		xdsSummary := ""
		if !p.report.Equivalent {
			xdsSummary = p.report.Summary
			if xdsSummary == "" && len(p.report.Differences) > 0 {
				xdsSummary = fmt.Sprintf("%d xDS difference(s)", len(p.report.Differences))
			}
		}
		rendered := htmlview.RenderDiff(docDiff, htmlview.DiffOptions{
			LeftTitle:           p.leftIn.name,
			RightTitle:          p.rightIn.name,
			LeftFormat:          p.sides.leftLabel,
			RightFormat:         p.sides.rightLabel,
			ThemeName:           p.resolvedTheme,
			ShowLineNumbers:     true,
			XDSReportEquivalent: p.report.Equivalent,
			XDSReportSummary:    xdsSummary,
			XDSDiffCount:        len(p.report.Differences),
			Docs:                docs,
		})
		if writeDiag := writeOutput(p.outPath, []byte(rendered), p.ioCfg.Stdout); writeDiag != nil {
			*allDiags = append(*allDiags, *writeDiag)
			return true
		}

	case p.jsonOut:
		diffs := p.report.Differences
		if diffs == nil {
			diffs = []equiv.DiffEntry{}
		}
		payload := diffJSONOutput{
			LeftFormat:  p.sides.leftLabel,
			RightFormat: p.sides.rightLabel,
			Equivalent:  p.report.Equivalent,
			Summary:     p.report.Summary,
			Differences: diffs,
			Diagnostics: toJSONDiagnostics(p.report.Diagnostics),
		}
		data, jDiag := marshalIndentedJSON(payload, "diff")
		if jDiag != nil {
			*allDiags = append(*allDiags, *jDiag)
			return true
		}
		if writeDiag := writeOutput(p.outPath, data, p.ioCfg.Stdout); writeDiag != nil {
			*allDiags = append(*allDiags, *writeDiag)
			return true
		}

	case !p.report.Equivalent:
		var buf bytes.Buffer
		renderTextDiff(&buf, p.leftIn.name, p.sides.leftLabel, p.rightIn.name, p.sides.rightLabel, p.report)
		if writeDiag := writeOutput(p.outPath, buf.Bytes(), p.ioCfg.Stdout); writeDiag != nil {
			*allDiags = append(*allDiags, *writeDiag)
			return true
		}

	case p.outPath != "":
		if writeDiag := writeOutput(p.outPath, nil, p.ioCfg.Stdout); writeDiag != nil {
			*allDiags = append(*allDiags, *writeDiag)
			return true
		}
	}
	return false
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
