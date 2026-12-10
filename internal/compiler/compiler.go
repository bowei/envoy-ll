package compiler

import (
	"context"
	"fmt"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/proto"
)

// CompileOptions configures forward compilation from ELL CST or IR to Envoy xDS v3.
type CompileOptions struct {
	Registry              *schema.SchemaRegistry
	Format                schema.WireFormat // Output-capable WireFormat (default: schema.FormatBootstrapYAML; rejects FormatAuto/FormatConfigDump)
	Strict                bool              // Promote warnings (e.g., unresolved local cluster refs, W3005) to errors
	ValidateProto         bool              // Run PGV ValidateAll() / protovalidate checks (default: true for CLI)
	AllowUnresolved       bool              // Allow Tier-3 any blocks with unregistered @type URLs (default: true for CLI)
	AllowUnknownRawFields bool              // Allow raw {} field names absent from loaded descriptors (default: false)
	SkipEncode            bool              // Build and validate Envelopes without YAML/JSON wire serialization (avoids E3012 on any_raw)
}

// DefaultCompileOptions returns CompileOptions with standard CLI defaults
// (BootstrapYAML, ValidateProto=true, AllowUnresolved=true).
func DefaultCompileOptions() CompileOptions {
	return CompileOptions{
		Format:          schema.FormatBootstrapYAML,
		ValidateProto:   true,
		AllowUnresolved: true,
	}
}

// CompileResult holds the compiled lossless Envoy xDS envelopes, serialized wire output,
// and lowered IR document.
type CompileResult struct {
	Format    schema.WireFormat
	Output    []byte
	Envelopes []*schema.XDSMessage // Lossless Envoy v3 envelopes (Bootstrap or typed resources + UnregisteredAnys)
	IR        *ir.IRDocument
}

// PureProtos returns plain proto.Message values when no UnregisteredAnys exist,
// or an error listing the offending ProtoPath and TypeURL otherwise.
func (r *CompileResult) PureProtos() ([]proto.Message, error) {
	if r == nil {
		return nil, fmt.Errorf("compiler: nil CompileResult")
	}
	var offending []string
	out := make([]proto.Message, 0, len(r.Envelopes))
	for i, env := range r.Envelopes {
		if env == nil {
			return nil, fmt.Errorf("compiler: nil envelope at index %d", i)
		}
		for _, ov := range env.UnregisteredAnys {
			offending = append(offending, fmt.Sprintf("%s (%s)", ov.ProtoPath, ov.TypeURL))
		}
		out = append(out, env.Message)
	}
	if len(offending) > 0 {
		return nil, fmt.Errorf("compiler: cannot return PureProtos because %d unregistered Any overlay(s) exist: %s", len(offending), strings.Join(offending, ", "))
	}
	return out, nil
}

func resolveRegistry(reg *schema.SchemaRegistry) *schema.SchemaRegistry {
	if reg != nil {
		return reg
	}
	r, err := schema.DefaultRegistry()
	if err != nil {
		panic(fmt.Sprintf("compiler: failed to initialize default SchemaRegistry: %v", err))
	}
	return r
}

// LowerCST executes Pass 1, lowering one or more parsed ELL CST files in argument
// order into a single canonical *ir.IRDocument.
func LowerCST(files []*syntax.File, reg *schema.SchemaRegistry) (*ir.IRDocument, []diag.Diagnostic) {
	return lowerCST(files, resolveRegistry(reg))
}

// CompileIR executes Passes 2, 3, and 4 on an *ir.IRDocument: semantic & cross-reference
// validation, three-tier Envoy v3 protobuf emission, recursive PGV validation, and
// deterministic wire encoding (unless opts.SkipEncode is set).
func CompileIR(ctx context.Context, doc *ir.IRDocument, opts CompileOptions) (*CompileResult, []diag.Diagnostic) {
	return compileIRInternal(ctx, doc, opts, nil)
}

// Compile executes the full four-pass forward compilation pipeline from parsed ELL CST
// files to validated, deterministic Envoy xDS v3 output.
func Compile(ctx context.Context, files []*syntax.File, opts CompileOptions) (*CompileResult, []diag.Diagnostic) {
	reg := resolveRegistry(opts.Registry)
	opts.Registry = reg

	doc, lowerDiags := LowerCST(files, reg)
	return compileIRInternal(ctx, doc, opts, lowerDiags)
}

func compileIRInternal(ctx context.Context, doc *ir.IRDocument, opts CompileOptions, priorDiags []diag.Diagnostic) (*CompileResult, []diag.Diagnostic) {
	if ctx == nil {
		ctx = context.Background()
	}
	reg := resolveRegistry(opts.Registry)
	opts.Registry = reg

	format := opts.Format
	if format == "" {
		format = schema.FormatBootstrapYAML
		opts.Format = format
	}

	res := &CompileResult{
		Format: format,
		IR:     doc,
	}

	var dc diagCollector
	for _, d := range priorDiags {
		dc.add(d)
	}

	if err := ctx.Err(); err != nil {
		dc.errf(CodeEncodeFailed, diag.Span{}, "", "", "compilation cancelled: %v", err)
		return res, dc.sorted()
	}

	if doc == nil {
		dc.errf(CodeMissingRequired, diag.Span{}, "", "", "nil IRDocument passed to CompileIR")
		return res, dc.sorted()
	}

	// Pass 2: Semantic analysis, target format validation, cross-reference checking.
	semaRes, ok := runSema(ctx, doc, opts, &dc)
	if !ok {
		if opts.Strict {
			dc.promoteStrict()
		}
		return res, dc.sorted()
	}

	if err := ctx.Err(); err != nil {
		dc.errf(CodeEncodeFailed, diag.Span{}, "", "", "compilation cancelled: %v", err)
		if opts.Strict {
			dc.promoteStrict()
		}
		return res, dc.sorted()
	}

	// Pass 3: Three-tier Envoy v3 protobuf emission.
	emitRes := runEmit(ctx, doc, semaRes, opts, &dc)
	res.Envelopes = emitRes.envelopes

	if err := ctx.Err(); err != nil {
		dc.errf(CodeEncodeFailed, diag.Span{}, "", "", "compilation cancelled: %v", err)
		if opts.Strict {
			dc.promoteStrict()
		}
		return res, dc.sorted()
	}

	// Pass 3b: Generic descriptor-driven cross-reference & semantic checks across all emitted protos.
	runProtoSemanticChecks(ctx, res, emitRes, semaRes, opts, &dc)

	// Pass 4: Static PGV validation, envelope canonicalization, and deterministic wire encoding.
	runValidateAndEncode(ctx, res, emitRes, opts, &dc)

	if opts.Strict {
		dc.promoteStrict()
	}
	// If strict promotion turned a warning into an error after encoding, suppress Output.
	if dc.hasErrors() {
		res.Output = nil
	}

	return res, dc.sorted()
}
