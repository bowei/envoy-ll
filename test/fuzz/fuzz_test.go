package fuzz_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/decompiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	"google.golang.org/protobuf/proto"
)

var (
	sharedRegOnce sync.Once
	sharedReg     *schema.SchemaRegistry
)

func getRegistry(tb testing.TB) *schema.SchemaRegistry {
	tb.Helper()
	sharedRegOnce.Do(func() {
		var err error
		sharedReg, err = schema.NewRegistry(schema.RegistryOptions{})
		if err != nil {
			panic("fuzz_test: schema.NewRegistry failed: " + err.Error())
		}
	})
	return sharedReg
}

var allConcreteFormats = []schema.WireFormat{
	schema.FormatBootstrapYAML,
	schema.FormatBootstrapJSON,
	schema.FormatResourceYAML,
	schema.FormatResourceJSON,
	schema.FormatXDSSnapshotYAML,
	schema.FormatXDSSnapshotJSON,
	schema.FormatConfigDump,
}

var allOutputFormats = []schema.WireFormat{
	schema.FormatBootstrapYAML,
	schema.FormatBootstrapJSON,
	schema.FormatResourceYAML,
	schema.FormatResourceJSON,
	schema.FormatXDSSnapshotYAML,
	schema.FormatXDSSnapshotJSON,
}

func formatIndexForWireFormat(f schema.WireFormat) uint8 {
	for i, cand := range allConcreteFormats {
		if cand == f {
			return uint8(i)
		}
	}
	return 0
}

func pairedCompileFormat(in schema.WireFormat) schema.WireFormat {
	switch in {
	case schema.FormatBootstrapYAML, schema.FormatBootstrapJSON:
		return schema.FormatBootstrapYAML
	case schema.FormatResourceYAML, schema.FormatResourceJSON:
		return schema.FormatResourceYAML
	case schema.FormatXDSSnapshotYAML, schema.FormatXDSSnapshotJSON:
		return schema.FormatXDSSnapshotYAML
	case schema.FormatConfigDump:
		return schema.FormatResourceYAML
	default:
		return schema.FormatBootstrapYAML
	}
}

func isPathologicalEquivErr(err error) bool {
	var ee *equiv.EquivError
	if errors.As(err, &ee) {
		// E6006: invalid Duration/Timestamp range on arbitrary fuzzed wire bytes.
		// E6009: excessive nesting depth (>128) on pathological fuzz inputs.
		return ee.Diag.Code == "E6006" || ee.Diag.Code == "E6009"
	}
	return false
}

type corpusWireSeed struct {
	path   string
	data   []byte
	format schema.WireFormat
}

func inferSeedFormat(path string, data []byte, reg *schema.SchemaRegistry) (schema.WireFormat, bool) {
	base := filepath.Base(path)
	switch {
	case strings.Contains(base, "config_dump"):
		return schema.FormatConfigDump, true
	case strings.Contains(base, "snapshot") && strings.HasSuffix(base, ".json"):
		return schema.FormatXDSSnapshotJSON, true
	case strings.Contains(base, "snapshot") && strings.HasSuffix(base, ".yaml"):
		return schema.FormatXDSSnapshotYAML, true
	case strings.Contains(base, "resource") && strings.HasSuffix(base, ".json"):
		return schema.FormatResourceJSON, true
	case strings.Contains(base, "resource") && strings.HasSuffix(base, ".yaml"):
		return schema.FormatResourceYAML, true
	case strings.HasSuffix(base, ".json"):
		return schema.FormatBootstrapJSON, true
	case strings.HasSuffix(base, ".yaml"):
		return schema.FormatBootstrapYAML, true
	default:
		_, det, diags := schema.DecodeWire(data, schema.FormatAuto, reg, schema.DefaultDecodeOptions())
		if !diag.HasErrors(diags) && det != "" {
			return det, true
		}
		return "", false
	}
}

func loadCorpusWireSeeds(tb testing.TB) []corpusWireSeed {
	tb.Helper()
	reg := getRegistry(tb)
	corpusRoot := filepath.Join("..", "conformance", "corpus")
	var seeds []corpusWireSeed
	err := filepath.WalkDir(corpusRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		ext := filepath.Ext(path)
		if ext != ".yaml" && ext != ".json" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if fmtHint, ok := inferSeedFormat(path, raw, reg); ok {
			seeds = append(seeds, corpusWireSeed{
				path:   path,
				data:   raw,
				format: fmtHint,
			})
		}
		return nil
	})
	if err != nil {
		tb.Fatalf("walk conformance corpus: %v", err)
	}
	return seeds
}

func loadCorpusELLSeeds(tb testing.TB) [][]byte {
	tb.Helper()
	corpusRoot := filepath.Join("..", "conformance", "corpus")
	var seeds [][]byte
	err := filepath.WalkDir(corpusRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || filepath.Ext(path) != ".ell" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		seeds = append(seeds, raw)
		return nil
	})
	if err != nil {
		tb.Fatalf("walk conformance .ell corpus: %v", err)
	}
	return seeds
}

// FuzzSyntaxParseFormat verifies crash freedom, lossless CST byte
// reconstruction, FormatSource error safety (nil on syntax error), and strict
// formatter idempotence F(F(e)) == F(e).
func FuzzSyntaxParseFormat(f *testing.F) {
	for _, src := range loadCorpusELLSeeds(f) {
		f.Add(src)
	}
	extraSeeds := []string{
		"",
		"# comment only\n",
		"envoy_api = \"v3\"\n",
		"bootstrap {\n  node {\n    id = \"n1\"\n  }\n}\n",
		"listener \"l\" {\n  address = \"0.0.0.0:8080\"\n  listener_filter \"tls_inspector\" {}\n}\n",
		"cluster \"c\" {\n  connect_timeout = 1.5s\n  per_connection_buffer_limit = 64KiB\n  lb_policy = enum(99)\n}\n",
		"x = { \"a.b\" = typed \"foo.Bar\" { n = 1MiB }, c = any \"type.googleapis.com/x.Y\" { k = [1, 2, null, false] } }\n",
		"s = \"\"\"\n  line 1\n  line 2\n  \"\"\"\n",
		"// invalid comment\n",
		"unclosed \"string\n",
		"a = [1, 2\n",
	}
	for _, s := range extraSeeds {
		f.Add([]byte(s))
	}

	f.Fuzz(func(t *testing.T, src []byte) {
		file, diags := syntax.Parse("fuzz.ell", src)
		if file == nil {
			t.Fatal("syntax.Parse returned nil *syntax.File")
		}

		// Lossless CST byte reconstruction must hold on EVERY input (valid or invalid).
		want := bytes.TrimPrefix(src, []byte{0xEF, 0xBB, 0xBF})
		if got := file.ReconstructBytes(); !bytes.Equal(got, want) {
			t.Fatalf("lossless CST ReconstructBytes mismatch:\nwant=%q\ngot=%q", want, got)
		}

		if diag.HasErrors(diags) {
			if out, _ := syntax.FormatSource("fuzz.ell", src); out != nil {
				t.Fatalf("FormatSource returned non-nil bytes on syntax error input: %q", src)
			}
			return
		}

		out1, fDiags1 := syntax.FormatSource("fuzz.ell", src)
		if diag.HasErrors(fDiags1) {
			t.Fatalf("FormatSource failed after clean Parse: %v", fDiags1)
		}
		if cstOut := syntax.Format(file); !bytes.Equal(out1, cstOut) {
			t.Fatalf("FormatSource != Format(file)")
		}

		file2, pDiags2 := syntax.Parse("fuzz.fmt.ell", out1)
		if diag.HasErrors(pDiags2) {
			t.Fatalf("formatted ELL failed re-parse:\norig=%q\nfmt1=%q\ndiags=%v", src, out1, pDiags2)
		}
		out2 := syntax.Format(file2)
		if !bytes.Equal(out1, out2) {
			t.Fatalf("Format not idempotent F(F(e)) != F(e):\norig=%q\nfmt1=%q\nfmt2=%q", src, out1, out2)
		}
	})
}

// FuzzDecompileCompileRoundTrip verifies that arbitrary YAML/JSON inputs never
// panic, and whenever DecodeWire succeeds cleanly, Decompile -> Compile
// preserves semantic equivalence (C(D(x)) ≡_xDS x) and canonical decompile
// idempotence (D(C(D(x))) == D(x)).
func FuzzDecompileCompileRoundTrip(f *testing.F) {
	for _, seed := range loadCorpusWireSeeds(f) {
		idx := formatIndexForWireFormat(seed.format)
		f.Add(seed.data, idx, false)
		f.Add(seed.data, idx, true)
	}

	reg := getRegistry(f)
	ctx := context.Background()

	f.Fuzz(func(t *testing.T, raw []byte, fmtIdx uint8, noSugar bool) {
		inFmt := allConcreteFormats[int(fmtIdx)%len(allConcreteFormats)]

		origEnvs, detectedFmt, decDiags := schema.DecodeWire(raw, inFmt, reg, schema.DefaultDecodeOptions())
		if diag.HasErrors(decDiags) || len(origEnvs) == 0 {
			return
		}

		dOpts := decompiler.DefaultDecompileOptions()
		dOpts.Registry = reg
		dOpts.Format = inFmt
		dOpts.NoSugar = noSugar

		d1, dDiags := decompiler.Decompile(ctx, raw, dOpts)
		if diag.HasErrors(dDiags) {
			for _, d := range dDiags {
				if d.Code == decompiler.CodeEmptyInput {
					return // Expected clean rejection on empty /config_dump or zero-resource input
				}
			}
			t.Fatalf("Decompile failed after clean DecodeWire(fmt=%s, noSugar=%v): %v\ninput=%q", inFmt, noSugar, dDiags, raw)
		}

		parsed, pDiags := syntax.Parse("fuzz_rt.ell", d1.Source)
		if diag.HasErrors(pDiags) {
			t.Fatalf("syntax.Parse failed on decompiled ELL (fmt=%s, noSugar=%v): %v\n--- ELL ---\n%s", inFmt, noSugar, pDiags, string(d1.Source))
		}

		targetFmt := pairedCompileFormat(detectedFmt)
		if (targetFmt == schema.FormatResourceYAML || targetFmt == schema.FormatResourceJSON) && len(origEnvs) == 1 {
			if b, ok := origEnvs[0].Message.(*bootstrapv3.Bootstrap); ok && b.GetStaticResources() != nil {
				sr := b.GetStaticResources()
				if len(sr.GetListeners()) > 0 || len(sr.GetClusters()) > 0 || len(sr.GetSecrets()) > 0 {
					targetFmt = schema.FormatBootstrapYAML
				}
			}
		}
		cRes, cDiags := compiler.Compile(ctx, []*syntax.File{parsed}, compiler.CompileOptions{
			Registry:        reg,
			Format:          targetFmt,
			ValidateProto:   false,
			AllowUnresolved: true,
			SkipEncode:      true,
		})
		if diag.HasErrors(cDiags) {
			// ADR-005 Invariant 1 applies to ValidXDS inputs. If the mutated wire input
			// itself fails Envoy's PGV ValidateAll() (e.g. an empty Listener{} missing
			// its required address), clean rejection by Compile is expected.
			if !envelopesPassPGV(origEnvs) {
				return
			}
			t.Fatalf("Compile failed on decompiled valid xDS (inFmt=%s, targetFmt=%s, noSugar=%v): %v\n--- ELL ---\n%s", inFmt, targetFmt, noSugar, cDiags, string(d1.Source))
		}

		rep, err := equiv.CompareEnvelopes(origEnvs, cRes.Envelopes, equiv.DefaultCompareOptions(reg))
		if err != nil {
			if isPathologicalEquivErr(err) {
				return
			}
			t.Fatalf("CompareEnvelopes fatal error (fmt=%s, noSugar=%v): %v", inFmt, noSugar, err)
		}
		if !rep.Equivalent {
			t.Fatalf("round-trip equivalence violated (fmt=%s, noSugar=%v): %s\ndiffs=%+v\n--- INPUT ---\n%s\n--- ELL ---\n%s",
				inFmt, noSugar, rep.Summary, rep.Differences, string(raw), string(d1.Source))
		}

		d2Opts := dOpts
		d2Opts.Format = ""
		d2, d2Diags := decompiler.DecompileEnvelopes(ctx, cRes.Envelopes, d2Opts)
		if diag.HasErrors(d2Diags) {
			t.Fatalf("second DecompileEnvelopes failed (fmt=%s, noSugar=%v): %v", inFmt, noSugar, d2Diags)
		}
		wantD2 := d1.Source
		if bytes.ContainsRune(raw, '#') {
			ncOpts := dOpts
			ncOpts.DisableYAMLComments = true
			d1NoComments, ncDiags := decompiler.Decompile(ctx, raw, ncOpts)
			if diag.HasErrors(ncDiags) {
				t.Fatalf("comment-free Decompile failed (fmt=%s, noSugar=%v): %v", inFmt, noSugar, ncDiags)
			}
			wantD2 = d1NoComments.Source
		}
		if !bytes.Equal(wantD2, d2.Source) {
			t.Fatalf("decompile idempotence violated D(C(D(x))) != D(x) (fmt=%s, noSugar=%v)\n--- D(x) ---\n%s\n--- D(C(D(x))) ---\n%s",
				inFmt, noSugar, string(wantD2), string(d2.Source))
		}
	})
}

// FuzzCompileDecompileIdempotence verifies that arbitrary .ell inputs never
// panic during Parse -> Compile, and whenever Compile succeeds cleanly into
// envelopes E1, D(E1) compiles back equivalently (E1 ≡_xDS E2) and decompiles
// byte-for-byte identically (D(E1) == D(E2)).
func FuzzCompileDecompileIdempotence(f *testing.F) {
	reg := getRegistry(f)
	ctx := context.Background()

	for _, src := range loadCorpusELLSeeds(f) {
		f.Add(src, uint8(0))
	}
	// Seed additional valid ELL files by decompiling corpus fixtures.
	for _, seed := range loadCorpusWireSeeds(f) {
		dOpts := decompiler.DefaultDecompileOptions()
		dOpts.Registry = reg
		dOpts.Format = seed.format
		if res, diags := decompiler.Decompile(ctx, seed.data, dOpts); !diag.HasErrors(diags) && res != nil {
			targetFmt := pairedCompileFormat(seed.format)
			var outIdx uint8
			for i, of := range allOutputFormats {
				if of == targetFmt {
					outIdx = uint8(i)
					break
				}
			}
			f.Add(res.Source, outIdx)
		}
	}

	f.Fuzz(func(t *testing.T, src []byte, fmtIdx uint8) {
		file, pDiags := syntax.Parse("fuzz_compile.ell", src)
		if diag.HasErrors(pDiags) || file == nil {
			return
		}

		outFmt := allOutputFormats[int(fmtIdx)%len(allOutputFormats)]
		cOpts := compiler.CompileOptions{
			Registry:        reg,
			Format:          outFmt,
			ValidateProto:   false,
			AllowUnresolved: true,
			SkipEncode:      true,
		}
		c1, cDiags1 := compiler.Compile(ctx, []*syntax.File{file}, cOpts)
		if diag.HasErrors(cDiags1) || c1 == nil || len(c1.Envelopes) == 0 {
			return
		}

		dOpts := decompiler.DefaultDecompileOptions()
		dOpts.Registry = reg
		d1, dDiags1 := decompiler.DecompileEnvelopes(ctx, c1.Envelopes, dOpts)
		if diag.HasErrors(dDiags1) {
			t.Fatalf("DecompileEnvelopes(E1) failed (fmt=%s): %v\n--- SRC ---\n%s", outFmt, dDiags1, string(src))
		}

		parsed1, pDiags1 := syntax.Parse("fuzz_d1.ell", d1.Source)
		if diag.HasErrors(pDiags1) {
			t.Fatalf("Parse(D(E1)) failed: %v\n--- D(E1) ---\n%s", pDiags1, string(d1.Source))
		}

		c2, cDiags2 := compiler.Compile(ctx, []*syntax.File{parsed1}, cOpts)
		if diag.HasErrors(cDiags2) {
			t.Fatalf("Compile(D(E1)) failed (fmt=%s): %v\n--- D(E1) ---\n%s", outFmt, cDiags2, string(d1.Source))
		}

		rep, err := equiv.CompareEnvelopes(c1.Envelopes, c2.Envelopes, equiv.DefaultCompareOptions(reg))
		if err != nil {
			if isPathologicalEquivErr(err) {
				return
			}
			t.Fatalf("CompareEnvelopes(E1, E2) fatal error: %v", err)
		}
		if !rep.Equivalent {
			t.Fatalf("E1 != E2 after C(D(C(e))) (fmt=%s): %s\ndiffs=%+v\n--- SRC ---\n%s\n--- D(E1) ---\n%s",
				outFmt, rep.Summary, rep.Differences, string(src), string(d1.Source))
		}

		d2, dDiags2 := decompiler.DecompileEnvelopes(ctx, c2.Envelopes, dOpts)
		if diag.HasErrors(dDiags2) {
			t.Fatalf("DecompileEnvelopes(E2) failed: %v", dDiags2)
		}
		if !bytes.Equal(d1.Source, d2.Source) {
			t.Fatalf("D(E1) != D(E2) idempotence violation (fmt=%s)\n--- D(E1) ---\n%s\n--- D(E2) ---\n%s",
				outFmt, string(d1.Source), string(d2.Source))
		}
	})
}

func remarshalEnvelopesNonDeterministic(envs []*schema.XDSMessage) ([]*schema.XDSMessage, bool) {
	out := make([]*schema.XDSMessage, len(envs))
	for i, env := range envs {
		if env == nil || env.Message == nil {
			out[i] = env
			continue
		}
		wb, err := proto.MarshalOptions{Deterministic: false}.Marshal(env.Message)
		if err != nil {
			return nil, false
		}
		clone := env.Message.ProtoReflect().New().Interface()
		if err := proto.Unmarshal(wb, clone); err != nil {
			return nil, false
		}
		ovs := make([]schema.UnregisteredAnyOverlay, len(env.UnregisteredAnys))
		copy(ovs, env.UnregisteredAnys)
		out[i] = &schema.XDSMessage{
			Message:          clone,
			UnregisteredAnys: ovs,
		}
	}
	return out, true
}

// FuzzEquivSymmetryReflexivity verifies that internal/equiv never panics on
// arbitrary decoded Envoy proto pairs, satisfies Reflexivity (x ≡ x),
// non-deterministic wire re-marshal invariance, and Symmetry (x ≡ y ⇔ y ≡ x
// with mirrored DiffMissingLeft <-> DiffMissingRight entries).
func FuzzEquivSymmetryReflexivity(f *testing.F) {
	seeds := loadCorpusWireSeeds(f)
	for i := 0; i < len(seeds); i++ {
		s1 := seeds[i]
		s2 := seeds[(i+1)%len(seeds)]
		idx := formatIndexForWireFormat(s1.format)
		f.Add(s1.data, s1.data, idx)
		if s1.format == s2.format {
			f.Add(s1.data, s2.data, idx)
		}
	}

	reg := getRegistry(f)

	f.Fuzz(func(t *testing.T, leftRaw, rightRaw []byte, fmtIdx uint8) {
		inFmt := allConcreteFormats[int(fmtIdx)%len(allConcreteFormats)]
		eqOpts := equiv.DefaultCompareOptions(reg)

		leftEnvs, _, leftDiags := schema.DecodeWire(leftRaw, inFmt, reg, schema.DefaultDecodeOptions())
		leftOK := !diag.HasErrors(leftDiags) && len(leftEnvs) > 0

		if leftOK {
			// Reflexivity: L ≡ L.
			repRefl, errRefl := equiv.CompareEnvelopes(leftEnvs, leftEnvs, eqOpts)
			if errRefl != nil {
				if isPathologicalEquivErr(errRefl) {
					return
				}
				t.Fatalf("Reflexivity fatal error: %v", errRefl)
			}
			if !repRefl.Equivalent {
				t.Fatalf("Reflexivity violated: %s (%+v)", repRefl.Summary, repRefl.Differences)
			}

			// Wire re-marshal invariance: L ≡ remarshal(L).
			if rem, ok := remarshalEnvelopesNonDeterministic(leftEnvs); ok {
				repRem, errRem := equiv.CompareEnvelopes(leftEnvs, rem, eqOpts)
				if errRem != nil {
					if isPathologicalEquivErr(errRem) {
						return
					}
					t.Fatalf("Remarshal invariance fatal error: %v", errRem)
				}
				if !repRem.Equivalent {
					t.Fatalf("Remarshal invariance violated: %s (%+v)", repRem.Summary, repRem.Differences)
				}
			}
		}

		rightEnvs, _, rightDiags := schema.DecodeWire(rightRaw, inFmt, reg, schema.DefaultDecodeOptions())
		rightOK := !diag.HasErrors(rightDiags) && len(rightEnvs) > 0
		if !leftOK || !rightOK {
			return
		}

		// Symmetry: Compare(L, R) mirrors Compare(R, L).
		repLR, errLR := equiv.CompareEnvelopes(leftEnvs, rightEnvs, eqOpts)
		repRL, errRL := equiv.CompareEnvelopes(rightEnvs, leftEnvs, eqOpts)
		if (errLR != nil) != (errRL != nil) {
			t.Fatalf("Symmetry error mismatch: errLR=%v errRL=%v", errLR, errRL)
		}
		if errLR != nil {
			return
		}
		if repLR.Equivalent != repRL.Equivalent {
			t.Fatalf("Symmetry Equivalent mismatch: LR=%v (%s) RL=%v (%s)", repLR.Equivalent, repLR.Summary, repRL.Equivalent, repRL.Summary)
		}
		if len(repLR.Differences) != len(repRL.Differences) {
			t.Fatalf("Symmetry diff count mismatch: len(LR)=%d len(RL)=%d", len(repLR.Differences), len(repRL.Differences))
		}

		// Verify every DiffMissingLeft at Path in LR has a mirrored DiffMissingRight at the exact same Path in RL.
		type pathKind struct {
			path string
			kind equiv.DiffKind
		}
		mirrorKind := func(k equiv.DiffKind) equiv.DiffKind {
			switch k {
			case equiv.DiffMissingLeft:
				return equiv.DiffMissingRight
			case equiv.DiffMissingRight:
				return equiv.DiffMissingLeft
			default:
				return k
			}
		}
		counts := make(map[pathKind]int, len(repLR.Differences))
		for _, d := range repLR.Differences {
			counts[pathKind{path: d.Path, kind: mirrorKind(d.Kind)}]++
		}
		for _, d := range repRL.Differences {
			counts[pathKind{path: d.Path, kind: d.Kind}]--
		}
		for pk, rem := range counts {
			if rem != 0 {
				t.Fatalf("Symmetry diff mirror mismatch for %+v (delta=%d)\nLR=%+v\nRL=%+v", pk, rem, repLR.Differences, repRL.Differences)
			}
		}
	})
}

func envelopesPassPGV(envs []*schema.XDSMessage) bool {
	type validateAller interface{ ValidateAll() error }
	type validater interface{ Validate() error }
	for _, env := range envs {
		if env == nil || env.Message == nil {
			return false
		}
		if v, ok := env.Message.(validateAller); ok {
			if err := v.ValidateAll(); err != nil {
				return false
			}
		} else if v, ok := env.Message.(validater); ok {
			if err := v.Validate(); err != nil {
				return false
			}
		}
	}
	return true
}
