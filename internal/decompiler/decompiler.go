package decompiler

import (
	"context"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/proto"
)

// DecompileOptions configures reverse decompilation from Envoy xDS v3 to ELL.
//
// Because Go bool fields default to false, programmatic callers SHOULD initialize
// options with DefaultDecompileOptions() and override individual fields as needed.
// An empty Format ("") is always normalized to schema.FormatAuto.
type DecompileOptions struct {
	Registry           *schema.SchemaRegistry
	Format             schema.WireFormat // Accepts all WireFormat values including FormatAuto & FormatConfigDump
	NoSugar            bool              // Emit Tier-2 typed blocks instead of Tier-1 sugar (debugging/inspection)
	DisableTypeAliases   bool              // Disable automatic deterministic %type_alias shortening (default: false)
	DisableStringSplit   bool              // Disable automatic deterministic long-string splitting (default: false)
	DisableYAMLComments  bool              // Disable preserving comments from input YAML (default: false)
	DisableLetExtraction bool              // Disable automatic deterministic %let deduplication (default: false)
	IncludeDynamic     bool              // For FormatConfigDump: include dynamic_active_* resources (default: true)
	IncludeStatic      bool              // For FormatConfigDump: include static_* resources (default: true)
	PreserveByteUnits  bool              // Format exact KiB/MiB/GiB on byte-size fields (default: true)
}

// DefaultDecompileOptions returns canonical defaults (FormatAuto, IncludeStatic: true,
// IncludeDynamic: true, PreserveByteUnits: true).
func DefaultDecompileOptions() DecompileOptions {
	return DecompileOptions{
		Format:            schema.FormatAuto,
		IncludeStatic:     true,
		IncludeDynamic:    true,
		PreserveByteUnits: true,
	}
}

// DecompileStats records node-level coverage telemetry across ELL's three tiers.
type DecompileStats struct {
	Tier1Nodes    int
	Tier2Nodes    int
	Tier3Nodes    int
	UnknownFields int
}

// DecompileResult holds the complete reverse-decompilation artifacts:
// canonically formatted ELL bytes, zero-span CST, typed IR, detected wire format,
// and tier coverage statistics.
type DecompileResult struct {
	Source         []byte // Canonically formatted ELL source
	CST            *syntax.File
	IR             *ir.IRDocument
	DetectedFormat schema.WireFormat
	Stats          DecompileStats
}

// Decompile decodes serialized Envoy xDS v3 wire bytes (Bootstrap YAML/JSON,
// standalone resources, xDS snapshots, or Admin /config_dump JSON) and lifts them
// losslessly into canonical ELL source, CST, and IR.
//
// On any SeverityError diagnostic, Decompile returns (nil, diags).
func Decompile(ctx context.Context, input []byte, opts DecompileOptions) (*DecompileResult, []diag.Diagnostic) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, []diag.Diagnostic{diagErr(CodeContextCanceled, "", "", "decompilation canceled before ingestion: %v", err)}
	}

	reg, regDiag := resolveRegistry(opts.Registry)
	if regDiag != nil {
		return nil, []diag.Diagnostic{*regDiag}
	}

	format, fmtDiag := normalizeWireFormat(opts.Format)
	if fmtDiag != nil {
		return nil, []diag.Diagnostic{*fmtDiag}
	}

	// Stage 1: Wire decoding & lossless ingestion.
	envs, detectedFmt, diags := ingestWire(ctx, input, format, reg, opts)
	if diag.HasErrors(diags) {
		diag.Sort(diags)
		return nil, diags
	}

	var comments *yamlCommentIndex
	if !opts.DisableYAMLComments {
		comments = extractYAMLComments(input, detectedFmt)
	}

	return decompilePipeline(ctx, envs, detectedFmt, detectedFmt == schema.FormatConfigDump, reg, opts, diags, comments)
}

// DecompileEnvelopes lifts already-decoded lossless *schema.XDSMessage envelopes
// (e.g., from live ADS gRPC snapshots, Component 6 round-trip harnesses, or raw
// *adminv3.ConfigDump envelopes) into canonical ELL source, CST, and IR.
//
// On any SeverityError diagnostic, DecompileEnvelopes returns (nil, diags).
func DecompileEnvelopes(ctx context.Context, msgs []*schema.XDSMessage, opts DecompileOptions) (*DecompileResult, []diag.Diagnostic) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, []diag.Diagnostic{diagErr(CodeContextCanceled, "", "", "decompilation canceled before ingestion: %v", err)}
	}

	reg, regDiag := resolveRegistry(opts.Registry)
	if regDiag != nil {
		return nil, []diag.Diagnostic{*regDiag}
	}

	if opts.Format != "" {
		if _, fmtDiag := normalizeWireFormat(opts.Format); fmtDiag != nil {
			return nil, []diag.Diagnostic{*fmtDiag}
		}
	}

	var diags []diag.Diagnostic
	if len(msgs) == 0 {
		diags = append(diags, diagErr(CodeEmptyInput, "", "provide at least one Envoy xDS message envelope", "empty input: zero Envoy xDS envelopes provided"))
		return nil, diags
	}

	if valDiags := validateEnvelopes(msgs); len(valDiags) > 0 {
		diag.Sort(valDiags)
		return nil, valDiags
	}

	detectedFmt := inferFormatFromEnvelopes(msgs)
	fromConfigDump := detectedFmt == schema.FormatConfigDump

	return decompilePipeline(ctx, msgs, detectedFmt, fromConfigDump, reg, opts, diags, nil)
}

// DecompileProtos is a convenience wrapper around DecompileEnvelopes for pure
// protobuf messages without UnregisteredAnyOverlay entries.
func DecompileProtos(ctx context.Context, msgs []proto.Message, opts DecompileOptions) (*DecompileResult, []diag.Diagnostic) {
	envs := make([]*schema.XDSMessage, len(msgs))
	for i, m := range msgs {
		envs[i] = &schema.XDSMessage{Message: m}
	}
	return DecompileEnvelopes(ctx, envs, opts)
}

func decompilePipeline(
	ctx context.Context,
	envs []*schema.XDSMessage,
	detectedFmt schema.WireFormat,
	fromConfigDump bool,
	reg *schema.SchemaRegistry,
	opts DecompileOptions,
	diags []diag.Diagnostic,
	comments *yamlCommentIndex,
) (*DecompileResult, []diag.Diagnostic) {
	// Stage 2: Raw ConfigDump delegation & post-extraction semantic checks.
	if err := ctx.Err(); err != nil {
		diags = append(diags, diagErr(CodeContextCanceled, "", "", "decompilation canceled before config_dump stage: %v", err))
		diag.Sort(diags)
		return nil, diags
	}
	envs, cdDiags := processConfigDumpStage(ctx, envs, fromConfigDump, reg, opts)
	diags = append(diags, cdDiags...)
	if diag.HasErrors(diags) {
		diag.Sort(diags)
		return nil, diags
	}

	if len(envs) == 0 {
		hint := "provide a non-empty Envoy xDS configuration"
		if fromConfigDump && !opts.IncludeStatic && !opts.IncludeDynamic {
			hint = "both IncludeStatic and IncludeDynamic are false; enable at least one (or initialize options with DefaultDecompileOptions())"
		} else if fromConfigDump {
			hint = "check --include-static / --include-dynamic filters or ensure /config_dump contains active resources"
		}
		diags = append(diags, diagErr(CodeEmptyInput, "", hint, "zero Envoy resources remaining to decompile"))
		diag.Sort(diags)
		return nil, diags
	}

	// Re-validate envelopes after potential Stage 2 extraction.
	if valDiags := validateEnvelopes(envs); len(valDiags) > 0 {
		diags = append(diags, valDiags...)
		diag.Sort(diags)
		return nil, diags
	}

	// Stage 3: Field-accounted Proto -> IR lifting & safe idiom recognition.
	if err := ctx.Err(); err != nil {
		diags = append(diags, diagErr(CodeContextCanceled, "", "", "decompilation canceled before lifting stage: %v", err))
		diag.Sort(diags)
		return nil, diags
	}
	doc, stats, liftDiags := liftEnvelopes(ctx, envs, reg, opts)
	diags = append(diags, liftDiags...)
	if diag.HasErrors(diags) {
		diag.Sort(diags)
		return nil, diags
	}

	// Stage 4: Canonical CST synthesis & formatting.
	if err := ctx.Err(); err != nil {
		diags = append(diags, diagErr(CodeContextCanceled, "", "", "decompilation canceled before CST emission: %v", err))
		diag.Sort(diags)
		return nil, diags
	}
	cst, unmatchedComments := emitDocumentCSTWithComments(
		doc,
		reg,
		opts.PreserveByteUnits,
		!opts.DisableTypeAliases,
		!opts.DisableStringSplit,
		detectedFmt,
		comments,
	)
	if !opts.DisableLetExtraction {
		cst = extractLetBindings(cst)
	}
	if unmatchedComments > 0 {
		diags = append(diags, diagWarn(
			CodeUnmatchedYAMLComments,
			"",
			"review '# ell:unmatched-comments' at the bottom of the file",
			"%d YAML comment(s) had no matching ELL node and were preserved at the bottom of the file",
			unmatchedComments,
		))
	}
	source := syntax.Format(cst)

	diag.Sort(diags)
	return &DecompileResult{
		Source:         source,
		CST:            cst,
		IR:             doc,
		DetectedFormat: detectedFmt,
		Stats:          stats,
	}, diags
}
