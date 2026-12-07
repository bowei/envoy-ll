package conformance_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/decompiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func loadGatewayFixtures(b *testing.B) ([]byte, []byte, *schema.SchemaRegistry) {
	b.Helper()
	tierA := filepath.Join("corpus", "tier_a_edge_cases")
	ellBytes, err := os.ReadFile(filepath.Join(tierA, "gateway.ell"))
	if err != nil {
		b.Fatalf("read gateway.ell: %v", err)
	}
	yamlBytes, err := os.ReadFile(filepath.Join(tierA, "gateway.yaml"))
	if err != nil {
		b.Fatalf("read gateway.yaml: %v", err)
	}
	reg := mustNewRegistry(b)
	return ellBytes, yamlBytes, reg
}

func BenchmarkSyntaxParseGateway(b *testing.B) {
	ellBytes, _, _ := loadGatewayFixtures(b)
	b.ReportAllocs()
	b.SetBytes(int64(len(ellBytes)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, diags := syntax.Parse("gateway.ell", ellBytes)
		if diag.HasErrors(diags) {
			b.Fatalf("Parse failed: %v", diags)
		}
	}
}

func BenchmarkSyntaxFormatGateway(b *testing.B) {
	ellBytes, _, _ := loadGatewayFixtures(b)
	file, diags := syntax.Parse("gateway.ell", ellBytes)
	if diag.HasErrors(diags) {
		b.Fatalf("Parse failed: %v", diags)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(ellBytes)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out := syntax.Format(file)
		if len(out) == 0 {
			b.Fatal("empty formatted output")
		}
	}
}

func BenchmarkCompileGateway(b *testing.B) {
	ctx := context.Background()
	ellBytes, _, reg := loadGatewayFixtures(b)
	file, pDiags := syntax.Parse("gateway.ell", ellBytes)
	if diag.HasErrors(pDiags) {
		b.Fatalf("Parse failed: %v", pDiags)
	}
	opts := compiler.CompileOptions{
		Registry:        reg,
		Format:          schema.FormatBootstrapYAML,
		ValidateProto:   true,
		AllowUnresolved: true,
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(ellBytes)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, cDiags := compiler.Compile(ctx, []*syntax.File{file}, opts)
		if diag.HasErrors(cDiags) || len(res.Output) == 0 {
			b.Fatalf("Compile failed: %v", cDiags)
		}
	}
}

func BenchmarkDecompileGateway(b *testing.B) {
	ctx := context.Background()
	_, yamlBytes, reg := loadGatewayFixtures(b)
	opts := decompiler.DefaultDecompileOptions()
	opts.Registry = reg
	opts.Format = schema.FormatBootstrapYAML
	b.ReportAllocs()
	b.SetBytes(int64(len(yamlBytes)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, dDiags := decompiler.Decompile(ctx, yamlBytes, opts)
		if diag.HasErrors(dDiags) || len(res.Source) == 0 {
			b.Fatalf("Decompile failed: %v", dDiags)
		}
	}
}

func BenchmarkEquivGateway(b *testing.B) {
	ctx := context.Background()
	ellBytes, yamlBytes, reg := loadGatewayFixtures(b)
	origEnvs, _, decDiags := schema.DecodeWire(yamlBytes, schema.FormatBootstrapYAML, reg, schema.DefaultDecodeOptions())
	if diag.HasErrors(decDiags) {
		b.Fatalf("DecodeWire: %v", decDiags)
	}
	file, pDiags := syntax.Parse("gateway.ell", ellBytes)
	if diag.HasErrors(pDiags) {
		b.Fatalf("Parse: %v", pDiags)
	}
	compRes, cDiags := compiler.Compile(ctx, []*syntax.File{file}, compiler.CompileOptions{
		Registry:        reg,
		Format:          schema.FormatBootstrapYAML,
		ValidateProto:   true,
		AllowUnresolved: true,
	})
	if diag.HasErrors(cDiags) {
		b.Fatalf("Compile: %v", cDiags)
	}
	eqOpts := equiv.DefaultCompareOptions(reg)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := equiv.CompareEnvelopes(origEnvs, compRes.Envelopes, eqOpts)
		if err != nil || !rep.Equivalent {
			b.Fatalf("CompareEnvelopes failed: err=%v rep=%+v", err, rep)
		}
	}
}

func BenchmarkRoundTripGateway(b *testing.B) {
	ctx := context.Background()
	_, yamlBytes, reg := loadGatewayFixtures(b)
	origEnvs, _, decDiags := schema.DecodeWire(yamlBytes, schema.FormatBootstrapYAML, reg, schema.DefaultDecodeOptions())
	if diag.HasErrors(decDiags) {
		b.Fatalf("DecodeWire: %v", decDiags)
	}
	dOpts := decompiler.DefaultDecompileOptions()
	dOpts.Registry = reg
	dOpts.Format = schema.FormatBootstrapYAML
	cOpts := compiler.CompileOptions{
		Registry:        reg,
		Format:          schema.FormatBootstrapYAML,
		ValidateProto:   true,
		AllowUnresolved: true,
	}
	eqOpts := equiv.DefaultCompareOptions(reg)
	b.ReportAllocs()
	b.SetBytes(int64(len(yamlBytes)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dRes, dDiags := decompiler.Decompile(ctx, yamlBytes, dOpts)
		if diag.HasErrors(dDiags) {
			b.Fatalf("Decompile: %v", dDiags)
		}
		parsed, pDiags := syntax.Parse("gateway.ell", dRes.Source)
		if diag.HasErrors(pDiags) {
			b.Fatalf("Parse: %v", pDiags)
		}
		cRes, cDiags := compiler.Compile(ctx, []*syntax.File{parsed}, cOpts)
		if diag.HasErrors(cDiags) {
			b.Fatalf("Compile: %v", cDiags)
		}
		rep, err := equiv.CompareEnvelopes(origEnvs, cRes.Envelopes, eqOpts)
		if err != nil || !rep.Equivalent {
			b.Fatalf("CompareEnvelopes: err=%v rep=%+v", err, rep)
		}
	}
}

func BenchmarkCompileLargeRoutes500(b *testing.B) {
	ctx := context.Background()
	reg := mustNewRegistry(b)
	envs := buildLargeRoutesBootstrap(b, 10, 50, 25)
	dOpts := decompiler.DefaultDecompileOptions()
	dOpts.Registry = reg
	dRes, dDiags := decompiler.DecompileEnvelopes(ctx, envs, dOpts)
	if diag.HasErrors(dDiags) {
		b.Fatalf("DecompileEnvelopes: %v", dDiags)
	}
	parsed, pDiags := syntax.Parse("large_routes.ell", dRes.Source)
	if diag.HasErrors(pDiags) {
		b.Fatalf("Parse: %v", pDiags)
	}
	cOpts := compiler.CompileOptions{
		Registry:        reg,
		Format:          schema.FormatBootstrapYAML,
		ValidateProto:   true,
		AllowUnresolved: true,
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(dRes.Source)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, cDiags := compiler.Compile(ctx, []*syntax.File{parsed}, cOpts)
		if diag.HasErrors(cDiags) || len(res.Output) == 0 {
			b.Fatalf("Compile: %v", cDiags)
		}
	}
}

func BenchmarkDecompileLargeRoutes500(b *testing.B) {
	ctx := context.Background()
	reg := mustNewRegistry(b)
	envs := buildLargeRoutesBootstrap(b, 10, 50, 25)
	yamlBytes, err := schema.EncodeWire(envs, schema.FormatBootstrapYAML, reg)
	if err != nil {
		b.Fatalf("EncodeWire: %v", err)
	}
	dOpts := decompiler.DefaultDecompileOptions()
	dOpts.Registry = reg
	dOpts.Format = schema.FormatBootstrapYAML
	b.ReportAllocs()
	b.SetBytes(int64(len(yamlBytes)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, dDiags := decompiler.Decompile(ctx, yamlBytes, dOpts)
		if diag.HasErrors(dDiags) || len(res.Source) == 0 {
			b.Fatalf("Decompile: %v", dDiags)
		}
	}
}

func BenchmarkRoundTripLargeConfigDump(b *testing.B) {
	ctx := context.Background()
	reg := mustNewRegistry(b)
	dumpJSON := buildLargeConfigDumpJSON(b, 100, 300)
	origEnvs, _, decDiags := schema.DecodeWire(dumpJSON, schema.FormatConfigDump, reg, schema.DefaultDecodeOptions())
	if diag.HasErrors(decDiags) {
		b.Fatalf("DecodeWire: %v", decDiags)
	}
	dOpts := decompiler.DefaultDecompileOptions()
	dOpts.Registry = reg
	dOpts.Format = schema.FormatConfigDump
	cOpts := compiler.CompileOptions{
		Registry:        reg,
		Format:          schema.FormatResourceYAML,
		ValidateProto:   true,
		AllowUnresolved: true,
		SkipEncode:      true,
	}
	eqOpts := equiv.DefaultCompareOptions(reg)
	b.ReportAllocs()
	b.SetBytes(int64(len(dumpJSON)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dRes, dDiags := decompiler.Decompile(ctx, dumpJSON, dOpts)
		if diag.HasErrors(dDiags) {
			b.Fatalf("Decompile: %v", dDiags)
		}
		parsed, pDiags := syntax.Parse("large_dump.ell", dRes.Source)
		if diag.HasErrors(pDiags) {
			b.Fatalf("Parse: %v", pDiags)
		}
		cRes, cDiags := compiler.Compile(ctx, []*syntax.File{parsed}, cOpts)
		if diag.HasErrors(cDiags) {
			b.Fatalf("Compile: %v", cDiags)
		}
		rep, err := equiv.CompareEnvelopes(origEnvs, cRes.Envelopes, eqOpts)
		if err != nil || !rep.Equivalent {
			b.Fatalf("CompareEnvelopes: err=%v rep=%+v", err, rep)
		}
	}
}
