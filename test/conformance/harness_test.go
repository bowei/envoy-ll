package conformance_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/decompiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/envoyio"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

func hasDiagCode(diags []diag.Diagnostic, code string) bool {
	for _, d := range diags {
		if d.Code == code {
			return true
		}
	}
	return false
}

// runRoundTripMode executes C-1a/C-1b (equiv), C-2a (decompile idempotence),
// and C-2b (formatter idempotence + lossless CST reconstruction) for a fixture
// under the requested NoSugar mode.
func runRoundTripMode(
	t *testing.T,
	ctx context.Context,
	f conformanceFixture,
	reg *schema.SchemaRegistry,
	origEnvs []*schema.XDSMessage,
	rawInput []byte,
	detectedFmt schema.WireFormat,
	noSugar bool,
) ([]byte, *compiler.CompileResult) {
	t.Helper()

	dOpts := decompiler.DefaultDecompileOptions()
	dOpts.Registry = reg
	dOpts.Format = detectedFmt
	dOpts.NoSugar = noSugar

	// Step 1: Decompile x -> D(x).
	var (
		d1    *decompiler.DecompileResult
		dDiag []diag.Diagnostic
	)
	if rawInput != nil {
		d1, dDiag = decompiler.Decompile(ctx, rawInput, dOpts)
	} else {
		d1, dDiag = decompiler.DecompileEnvelopes(ctx, origEnvs, dOpts)
	}
	if diag.HasErrors(dDiag) {
		t.Fatalf("Decompile(noSugar=%v) failed: %v", noSugar, dDiag)
	}
	if d1 == nil {
		t.Fatalf("Decompile(noSugar=%v) returned nil result", noSugar)
	}
	if irDiags := ir.VerifyIR(d1.IR); diag.HasErrors(irDiags) {
		t.Fatalf("ir.VerifyIR(noSugar=%v) failed: %v", noSugar, irDiags)
	}

	// C-2b: Formatter idempotence F(F(e)) == F(e), CST format match, lossless reconstruction.
	if cstFmt := syntax.Format(d1.CST); !bytes.Equal(d1.Source, cstFmt) {
		t.Fatalf("C-2b failed: DecompileResult.Source != syntax.Format(CST)")
	}
	parsed1, pDiags1 := syntax.Parse(f.name+".ell", d1.Source)
	if diag.HasErrors(pDiags1) {
		t.Fatalf("C-2b failed: syntax.Parse on D(x) failed: %v\n--- ELL ---\n%s", pDiags1, string(d1.Source))
	}
	if recon := parsed1.ReconstructBytes(); !bytes.Equal(recon, d1.Source) {
		t.Fatalf("C-2b failed: lossless CST ReconstructBytes mismatch")
	}
	fmt1, fDiags1 := syntax.FormatSource(f.name+".ell", d1.Source)
	if diag.HasErrors(fDiags1) {
		t.Fatalf("C-2b failed: FormatSource(e) errors: %v", fDiags1)
	}
	if !bytes.Equal(fmt1, d1.Source) {
		t.Fatalf("C-2b failed: F(D(x)) != D(x)\n--- D(x) ---\n%s\n--- F(D(x)) ---\n%s", string(d1.Source), string(fmt1))
	}
	fmt2, fDiags2 := syntax.FormatSource(f.name+".ell", fmt1)
	if diag.HasErrors(fDiags2) {
		t.Fatalf("C-2b failed: FormatSource(F(e)) errors: %v", fDiags2)
	}
	if !bytes.Equal(fmt1, fmt2) {
		t.Fatalf("C-2b failed: F(F(e)) != F(e)")
	}

	// Step 2: Compile D(x) -> C(D(x)).
	cOpts := compiler.CompileOptions{
		Registry:        reg,
		Format:          f.compileFormat,
		ValidateProto:   f.validateProto,
		AllowUnresolved: true,
		SkipEncode:      f.skipEncode,
	}
	c1, cDiag1 := compiler.Compile(ctx, []*syntax.File{parsed1}, cOpts)
	if diag.HasErrors(cDiag1) {
		t.Fatalf("Compile(noSugar=%v, fmt=%s) failed: %v\n--- ELL ---\n%s", noSugar, f.compileFormat, cDiag1, string(d1.Source))
	}

	// C-1a / C-1b: Verify C(D(x)) ≡_xDS x via independent equiv.CompareEnvelopes.
	eqOpts := equiv.DefaultCompareOptions(reg)
	rep, err := equiv.CompareEnvelopes(origEnvs, c1.Envelopes, eqOpts)
	if err != nil {
		t.Fatalf("CompareEnvelopes(noSugar=%v) returned fatal error: %v", noSugar, err)
	}
	if !rep.Equivalent {
		t.Fatalf("C-1(noSugar=%v) equivalence failed: %s\ndiffs: %+v\n--- ELL ---\n%s", noSugar, rep.Summary, rep.Differences, string(d1.Source))
	}

	// Cross-check serialized YAML <-> JSON equivalence for output-encoded wire fixtures.
	if !f.skipEncode && rawInput != nil && f.format != schema.FormatConfigDump && !noSugar {
		serRep, serErr := equiv.CompareSerialized(rawInput, f.format, c1.Output, f.compileFormat, eqOpts)
		if serErr != nil {
			t.Fatalf("CompareSerialized(%s vs %s) fatal error: %v", f.format, f.compileFormat, serErr)
		}
		if !serRep.Equivalent {
			t.Fatalf("CompareSerialized(%s vs %s) failed: %s\ndiffs: %+v", f.format, f.compileFormat, serRep.Summary, serRep.Differences)
		}

		if altFmt, ok := pairedAltWireFormat(f.compileFormat); ok {
			altOpts := cOpts
			altOpts.Format = altFmt
			cAlt, altDiags := compiler.Compile(ctx, []*syntax.File{parsed1}, altOpts)
			if diag.HasErrors(altDiags) {
				t.Fatalf("Compile(altFormat=%s) failed: %v", altFmt, altDiags)
			}
			altRep, altErr := equiv.CompareSerialized(c1.Output, f.compileFormat, cAlt.Output, altFmt, eqOpts)
			if altErr != nil {
				t.Fatalf("CompareSerialized(%s vs %s) fatal error: %v", f.compileFormat, altFmt, altErr)
			}
			if !altRep.Equivalent {
				t.Fatalf("CompareSerialized(%s vs %s) mismatch: %s\ndiffs: %+v", f.compileFormat, altFmt, altRep.Summary, altRep.Differences)
			}
		}
	}

	// C-2a: Canonical decompile idempotence D(C(D(x))) == D(x) (byte-for-byte!).
	// Protobuf envelopes produced by C(D(x)) do not carry YAML comments, so for
	// raw YAML inputs containing '#' comments, compare D(C(D(x))) against the
	// comment-free canonical decompilation D_nocomments(x).
	d2Opts := dOpts
	d2Opts.Format = ""
	d2, d2Diag := decompiler.DecompileEnvelopes(ctx, c1.Envelopes, d2Opts)
	if diag.HasErrors(d2Diag) {
		t.Fatalf("C-2a: second DecompileEnvelopes(noSugar=%v) failed: %v", noSugar, d2Diag)
	}
	wantD2 := d1.Source
	if rawInput != nil && bytes.ContainsRune(rawInput, '#') {
		ncOpts := dOpts
		ncOpts.DisableYAMLComments = true
		d1NoComments, ncDiag := decompiler.Decompile(ctx, rawInput, ncOpts)
		if diag.HasErrors(ncDiag) {
			t.Fatalf("C-2a: comment-free Decompile(noSugar=%v) failed: %v", noSugar, ncDiag)
		}
		wantD2 = d1NoComments.Source
	}
	if !bytes.Equal(wantD2, d2.Source) {
		t.Fatalf("C-2a failed (noSugar=%v): D(C(D(x))) != D(x)\n--- D(x) ---\n%s\n--- D(C(D(x))) ---\n%s", noSugar, string(wantD2), string(d2.Source))
	}

	return d1.Source, c1
}

// TestConformanceMatrix executes ADR-005 checks C-1a, C-1b, C-2a, C-2b, and C-3
// across the entire Tier A, Tier B, and Tier C conformance corpus.
func TestConformanceMatrix(t *testing.T) {
	ctx := context.Background()
	defaultReg := mustNewRegistry(t)
	fixtures := allConformanceFixtures()

	for _, f := range fixtures {
		f := f
		t.Run(f.name, func(t *testing.T) {
			reg := defaultReg
			if len(f.descriptorSets) > 0 {
				reg = mustNewRegistry(t, f.descriptorSets...)
			}
			origEnvs, rawInput, detectedFmt := f.loadInput(t, reg)

			// C-1a, C-2a, C-2b (Tier-1 default mode)
			var defaultELL []byte
			t.Run("C1a_C2a_C2b_default", func(t *testing.T) {
				defaultELL, _ = runRoundTripMode(t, ctx, f, reg, origEnvs, rawInput, detectedFmt, false)
			})

			// C-1b, C-2a, C-2b (--no-sugar Tier-2 mode)
			t.Run("C1b_C2a_C2b_no_sugar", func(t *testing.T) {
				runRoundTripMode(t, ctx, f, reg, origEnvs, rawInput, detectedFmt, true)
			})

			// C-3: Determinism (N=5 parallel runs produce identical SHA-256 hashes for Decompile and Compile)
			t.Run("C3_determinism_N5", func(t *testing.T) {
				const runs = 5
				decompHashes := make([][32]byte, runs)
				compileHashes := make([][32]byte, runs)
				errs := make([]string, runs)

				var wg sync.WaitGroup
				for i := 0; i < runs; i++ {
					i := i
					wg.Add(1)
					go func() {
						defer wg.Done()
						dOpts := decompiler.DefaultDecompileOptions()
						dOpts.Registry = reg
						dOpts.Format = detectedFmt

						var (
							dRes  *decompiler.DecompileResult
							dDiag []diag.Diagnostic
						)
						if rawInput != nil {
							dRes, dDiag = decompiler.Decompile(ctx, rawInput, dOpts)
						} else {
							dRes, dDiag = decompiler.DecompileEnvelopes(ctx, origEnvs, dOpts)
						}
						if diag.HasErrors(dDiag) {
							errs[i] = "decompile failed: " + dDiag[0].String()
							return
						}
						decompHashes[i] = sha256.Sum256(dRes.Source)

						parsed, pDiag := syntax.Parse(f.name+".ell", dRes.Source)
						if diag.HasErrors(pDiag) {
							errs[i] = "parse failed: " + pDiag[0].String()
							return
						}
						cRes, cDiag := compiler.Compile(ctx, []*syntax.File{parsed}, compiler.CompileOptions{
							Registry:        reg,
							Format:          f.compileFormat,
							ValidateProto:   f.validateProto,
							AllowUnresolved: true,
							SkipEncode:      f.skipEncode,
						})
						if diag.HasErrors(cDiag) {
							errs[i] = "compile failed: " + cDiag[0].String()
							return
						}
						if !f.skipEncode {
							compileHashes[i] = sha256.Sum256(cRes.Output)
						} else {
							// Hash deterministic protobuf wire bytes of all envelopes + overlay JSON.
							h := sha256.New()
							for _, env := range cRes.Envelopes {
								wb, mErr := proto.MarshalOptions{Deterministic: true}.Marshal(env.Message)
								if mErr != nil {
									errs[i] = "deterministic marshal failed: " + mErr.Error()
									return
								}
								h.Write(wb)
								for _, ov := range env.UnregisteredAnys {
									h.Write([]byte(ov.ProtoPath))
									h.Write([]byte(ov.TypeURL))
									h.Write(ov.RawJSON)
								}
							}
							copy(compileHashes[i][:], h.Sum(nil))
						}
					}()
				}
				wg.Wait()

				for i := 0; i < runs; i++ {
					if errs[i] != "" {
						t.Fatalf("run %d error: %s", i, errs[i])
					}
					if decompHashes[i] != decompHashes[0] {
						t.Fatalf("C-3 determinism violation in Decompile: run %d hash %x != run 0 hash %x", i, decompHashes[i], decompHashes[0])
					}
					if compileHashes[i] != compileHashes[0] {
						t.Fatalf("C-3 determinism violation in Compile: run %d hash %x != run 0 hash %x", i, compileHashes[i], compileHashes[0])
					}
				}
				if len(defaultELL) > 0 && sha256.Sum256(defaultELL) != decompHashes[0] {
					t.Fatalf("C-3 determinism mismatch against C-1a Decompile output")
				}
			})
		})
	}
}

// TestConformanceC4Fidelity verifies ADR-005 Invariant 4 checks:
// zero comment pollution, strict wrapper presence, empty submessages,
// non-canonical names, _kb byte-unit exclusion, TypedStruct Tier-2 law,
// raw {} recursive submessage merge, /config_dump diagnostics, any_raw,
// unknown_fields, --descriptor-set promotion, and all 6 output WireFormats.
func TestConformanceC4Fidelity(t *testing.T) {
	ctx := context.Background()
	reg := mustNewRegistry(t)
	tierA := filepath.Join("corpus", "tier_a_edge_cases")
	tierC := filepath.Join("corpus", "tier_c_control_plane")

	t.Run("zero_comment_pollution_and_gateway_ell_fidelity", func(t *testing.T) {
		ellBytes, err := os.ReadFile(filepath.Join(tierA, "gateway.ell"))
		if err != nil {
			t.Fatalf("read gateway.ell: %v", err)
		}
		yamlBytes, err := os.ReadFile(filepath.Join(tierA, "gateway.yaml"))
		if err != nil {
			t.Fatalf("read gateway.yaml: %v", err)
		}
		if !bytes.Contains(ellBytes, []byte("#")) {
			t.Fatal("expected gateway.ell to contain # comments")
		}

		file, pDiags := syntax.Parse("gateway.ell", ellBytes)
		if diag.HasErrors(pDiags) {
			t.Fatalf("Parse gateway.ell: %v", pDiags)
		}
		compRes, cDiags := compiler.Compile(ctx, []*syntax.File{file}, compiler.CompileOptions{
			Registry:        reg,
			Format:          schema.FormatBootstrapYAML,
			ValidateProto:   true,
			AllowUnresolved: true,
		})
		if diag.HasErrors(cDiags) {
			t.Fatalf("Compile gateway.ell: %v", cDiags)
		}
		if bytes.Contains(compRes.Output, []byte("#")) {
			t.Fatalf("C-4 violation: compiled YAML contains '#' comment pollution:\n%s", string(compRes.Output))
		}
		rep, err := equiv.CompareSerialized(yamlBytes, schema.FormatBootstrapYAML, compRes.Output, schema.FormatBootstrapYAML, equiv.DefaultCompareOptions(reg))
		if err != nil {
			t.Fatalf("CompareSerialized: %v", err)
		}
		if !rep.Equivalent {
			t.Fatalf("gateway.ell compiled output != gateway.yaml: %s (%+v)", rep.Summary, rep.Differences)
		}
	})

	t.Run("raw_recursive_submessage_merge_in_tls", func(t *testing.T) {
		ellBytes, err := os.ReadFile(filepath.Join(tierA, "raw_nested_and_merge.ell"))
		if err != nil {
			t.Fatalf("read raw_nested_and_merge.ell: %v", err)
		}
		yamlBytes, err := os.ReadFile(filepath.Join(tierA, "raw_nested_and_merge.yaml"))
		if err != nil {
			t.Fatalf("read raw_nested_and_merge.yaml: %v", err)
		}
		file, pDiags := syntax.Parse("raw_nested_and_merge.ell", ellBytes)
		if diag.HasErrors(pDiags) {
			t.Fatalf("Parse raw_nested_and_merge.ell: %v", pDiags)
		}
		compRes, cDiags := compiler.Compile(ctx, []*syntax.File{file}, compiler.CompileOptions{
			Registry:        reg,
			Format:          schema.FormatBootstrapYAML,
			ValidateProto:   true,
			AllowUnresolved: true,
		})
		if diag.HasErrors(cDiags) {
			t.Fatalf("Compile raw_nested_and_merge.ell failed: %v", cDiags)
		}
		if bytes.Contains(compRes.Output, []byte("#")) {
			t.Fatalf("C-4 violation: compiled output contains comment bytes")
		}
		rep, err := equiv.CompareSerialized(yamlBytes, schema.FormatBootstrapYAML, compRes.Output, schema.FormatBootstrapYAML, equiv.DefaultCompareOptions(reg))
		if err != nil {
			t.Fatalf("CompareSerialized: %v", err)
		}
		if !rep.Equivalent {
			t.Fatalf("raw_nested_and_merge.ell mismatch vs yaml: %s (%+v)", rep.Summary, rep.Differences)
		}
	})

	t.Run("all_9_wrapper_types_strict_zero_presence", func(t *testing.T) {
		wReg := mustNewRegistry(t, buildAllWrappersDescriptorSet())
		orig := buildAllNineWrappersEnvelopes(t, wReg)

		dOpts := decompiler.DefaultDecompileOptions()
		dOpts.Registry = wReg
		dRes, dDiags := decompiler.DecompileEnvelopes(ctx, orig, dOpts)
		if diag.HasErrors(dDiags) {
			t.Fatalf("DecompileEnvelopes: %v", dDiags)
		}
		parsed, pDiags := syntax.Parse("all_wrappers.ell", dRes.Source)
		if diag.HasErrors(pDiags) {
			t.Fatalf("Parse: %v", pDiags)
		}
		cRes, cDiags := compiler.Compile(ctx, []*syntax.File{parsed}, compiler.CompileOptions{
			Registry:        wReg,
			Format:          schema.FormatBootstrapYAML,
			ValidateProto:   true,
			AllowUnresolved: true,
		})
		if diag.HasErrors(cDiags) {
			t.Fatalf("Compile: %v", cDiags)
		}
		rep, err := equiv.CompareEnvelopes(orig, cRes.Envelopes, equiv.DefaultCompareOptions(wReg))
		if err != nil || !rep.Equivalent {
			t.Fatalf("all 9 wrappers round-trip failed: err=%v rep=%+v", err, rep)
		}

		// Verify clearing any single wrapper field to nil is strictly detected as DiffMissingRight.
		mt, _ := wReg.FindMessageByURL("type.googleapis.com/acme.test.v1.AllWrappers")
		wrapperFields := []string{"w_bool", "w_int32", "w_int64", "w_uint32", "w_uint64", "w_float", "w_double", "w_string", "w_bytes"}
		for _, fieldName := range wrapperFields {
			mutated := proto.Clone(cRes.Envelopes[0].Message)
			bs := mutated.ProtoReflect()
			sr := bs.Get(bs.Descriptor().Fields().ByName("static_resources")).Message()
			lis := sr.Get(sr.Descriptor().Fields().ByName("listeners")).List().Get(0).Message()
			fc := lis.Get(lis.Descriptor().Fields().ByName("filter_chains")).List().Get(0).Message()
			nf := fc.Get(fc.Descriptor().Fields().ByName("filters")).List().Get(0).Message()
			hcmAny := nf.Get(nf.Descriptor().Fields().ByName("typed_config")).Message()
			var hcmBytes []byte
			hcmBytes = hcmAny.Get(hcmAny.Descriptor().Fields().ByName("value")).Bytes()
			hcmMT, _ := wReg.FindMessageByURL("type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager")
			hcmMsg := hcmMT.New()
			if err := proto.Unmarshal(hcmBytes, hcmMsg.Interface()); err != nil {
				t.Fatalf("unmarshal hcm: %v", err)
			}
			hf := hcmMsg.Get(hcmMsg.Descriptor().Fields().ByName("http_filters")).List().Get(0).Message()
			wAny := hf.Get(hf.Descriptor().Fields().ByName("typed_config")).Message()
			dm := dynamicpb.NewMessage(mt.Descriptor())
			if err := proto.Unmarshal(wAny.Get(wAny.Descriptor().Fields().ByName("value")).Bytes(), dm); err != nil {
				t.Fatalf("unmarshal AllWrappers: %v", err)
			}
			dm.Clear(mt.Descriptor().Fields().ByName(protoreflect.Name(fieldName)))
			newWBytes, err := proto.Marshal(dm)
			if err != nil {
				t.Fatalf("marshal mutated AllWrappers: %v", err)
			}
			wAny.Set(wAny.Descriptor().Fields().ByName("value"), protoreflect.ValueOfBytes(newWBytes))
			newHCMBytes, err := proto.Marshal(hcmMsg.Interface())
			if err != nil {
				t.Fatalf("marshal mutated HCM: %v", err)
			}
			hcmAny.Set(hcmAny.Descriptor().Fields().ByName("value"), protoreflect.ValueOfBytes(newHCMBytes))

			mRep, mErr := equiv.CompareEnvelopes(orig, []*schema.XDSMessage{{Message: mutated}}, equiv.DefaultCompareOptions(wReg))
			if mErr != nil {
				t.Fatalf("CompareEnvelopes(%s cleared): %v", fieldName, mErr)
			}
			if mRep.Equivalent {
				t.Fatalf("C-4 violation: clearing wrapper %s to nil was NOT detected!", fieldName)
			}
			if len(mRep.Differences) != 1 || mRep.Differences[0].Kind != equiv.DiffMissingRight {
				t.Fatalf("clearing wrapper %s: got diffs %+v, want single DiffMissingRight", fieldName, mRep.Differences)
			}
		}
	})

	t.Run("non_canonical_names_emit_W4001_and_preserve_names", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(tierA, "non_canonical_names.yaml"))
		if err != nil {
			t.Fatalf("read non_canonical_names.yaml: %v", err)
		}
		dOpts := decompiler.DefaultDecompileOptions()
		dOpts.Registry = reg
		dRes, dDiags := decompiler.Decompile(ctx, raw, dOpts)
		if diag.HasErrors(dDiags) {
			t.Fatalf("Decompile: %v", dDiags)
		}
		if !hasDiagCode(dDiags, decompiler.CodeNonCanonicalName) {
			t.Errorf("expected W4001 diagnostic for non-canonical names, got %v", dDiags)
		}
		src := string(dRes.Source)
		for _, want := range []string{
			`envoy.http_connection_manager`,
			`envoy.router`,
			`envoy.listener.tls_inspector`,
			`custom.tls.downstream_socket`,
			`custom.tls.upstream_socket`,
		} {
			if !strings.Contains(src, want) {
				t.Errorf("expected non-canonical name %q in decompiled ELL:\n%s", want, src)
			}
		}
	})

	t.Run("bytesize_kb_exclusion_and_binary_units", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(tierA, "durations_and_bytesizes.yaml"))
		if err != nil {
			t.Fatalf("read durations_and_bytesizes.yaml: %v", err)
		}
		dOpts := decompiler.DefaultDecompileOptions()
		dOpts.Registry = reg
		dRes, dDiags := decompiler.Decompile(ctx, raw, dOpts)
		if diag.HasErrors(dDiags) {
			t.Fatalf("Decompile: %v", dDiags)
		}
		src := string(dRes.Source)
		if !strings.Contains(src, "max_request_headers_kb = 64") {
			t.Errorf("expected max_request_headers_kb = 64 (not KiB!) in ELL:\n%s", src)
		}
		if strings.Contains(src, "max_request_headers_kb = 64KiB") {
			t.Errorf("_kb exclusion violated: max_request_headers_kb formatted with KiB:\n%s", src)
		}
		if !strings.Contains(src, "64KiB") || !strings.Contains(src, "1MiB") {
			t.Errorf("expected canonical 64KiB and 1MiB byte units in ELL:\n%s", src)
		}
		if !strings.Contains(src, "per_connection_buffer_limit = 1000") {
			t.Errorf("expected non-multiple 1000 to stay plain integer:\n%s", src)
		}
	})

	t.Run("typed_struct_stays_tier2_never_tier3", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(tierA, "typed_struct_v3_v1.yaml"))
		if err != nil {
			t.Fatalf("read typed_struct_v3_v1.yaml: %v", err)
		}
		dOpts := decompiler.DefaultDecompileOptions()
		dOpts.Registry = reg
		dRes, dDiags := decompiler.Decompile(ctx, raw, dOpts)
		if diag.HasErrors(dDiags) {
			t.Fatalf("Decompile: %v", dDiags)
		}
		if hasDiagCode(dDiags, decompiler.CodeUnregisteredJSONAny) || hasDiagCode(dDiags, decompiler.CodeUnregisteredRawAny) {
			t.Errorf("TypedStruct must never emit W4003/W4004, got %v", dDiags)
		}
		src := string(dRes.Source)
		if !strings.Contains(src, `typed "xds.type.v3.TypedStruct"`) || !strings.Contains(src, `typed "udpa.type.v1.TypedStruct"`) {
			t.Errorf("expected both TypedStruct types in Tier-2 typed blocks:\n%s", src)
		}
	})

	t.Run("descriptor_set_promotes_audit_config_to_tier2", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(tierA, "gateway.yaml"))
		if err != nil {
			t.Fatalf("read gateway.yaml: %v", err)
		}
		customReg := mustNewRegistry(t, buildAuditDescriptorSet())
		dOpts := decompiler.DefaultDecompileOptions()
		dOpts.Registry = customReg
		dRes, dDiags := decompiler.Decompile(ctx, raw, dOpts)
		if diag.HasErrors(dDiags) {
			t.Fatalf("Decompile with descriptor set: %v", dDiags)
		}
		if hasDiagCode(dDiags, decompiler.CodeUnregisteredJSONAny) {
			t.Errorf("expected zero W4003 when AuditConfig descriptor set is loaded, got %v", dDiags)
		}
		src := string(dRes.Source)
		if !strings.Contains(src, `typed "acme.filters.http.audit.v1.AuditConfig"`) {
			t.Errorf("expected AuditConfig promoted to Tier-2 typed block:\n%s", src)
		}
		// Ensure default registry remains isolated (no global mutation).
		if _, ok := reg.FindMessageByURL("type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"); ok {
			t.Errorf("descriptor set mutated default global SchemaRegistry!")
		}
	})

	t.Run("any_raw_emits_W4004_and_unknown_fields_emits_W4006", func(t *testing.T) {
		dOpts := decompiler.DefaultDecompileOptions()
		dOpts.Registry = reg

		anyRawRes, anyRawDiags := decompiler.DecompileEnvelopes(ctx, buildAnyRawBinaryEnvelopes(t, reg), dOpts)
		if diag.HasErrors(anyRawDiags) {
			t.Fatalf("DecompileEnvelopes(any_raw): %v", anyRawDiags)
		}
		if !hasDiagCode(anyRawDiags, decompiler.CodeUnregisteredRawAny) {
			t.Errorf("expected W4004 for any_raw, got %v", anyRawDiags)
		}
		if !strings.Contains(string(anyRawRes.Source), "any_raw ") {
			t.Errorf("expected any_raw block in decompiled source:\n%s", string(anyRawRes.Source))
		}

		unkRes, unkDiags := decompiler.DecompileEnvelopes(ctx, buildUnknownFieldsEnvelopes(t, reg), dOpts)
		if diag.HasErrors(unkDiags) {
			t.Fatalf("DecompileEnvelopes(unknown_fields): %v", unkDiags)
		}
		if !hasDiagCode(unkDiags, decompiler.CodeUnknownWireFields) {
			t.Errorf("expected W4006 for unknown_fields, got %v", unkDiags)
		}
		if !strings.Contains(string(unkRes.Source), "unknown_fields ") {
			t.Errorf("expected unknown_fields block in decompiled source:\n%s", string(unkRes.Source))
		}
	})

	t.Run("config_dump_dedup_W2004_skip_I2002_and_redacted_secret_W4005", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(tierC, "config_dump_mixed_static_dynamic.json"))
		if err != nil {
			t.Fatalf("read config_dump_mixed_static_dynamic.json: %v", err)
		}
		dOpts := decompiler.DefaultDecompileOptions()
		dOpts.Registry = reg
		dOpts.Format = schema.FormatConfigDump
		dRes, dDiags := decompiler.Decompile(ctx, raw, dOpts)
		if diag.HasErrors(dDiags) {
			t.Fatalf("Decompile(config_dump): %v", dDiags)
		}
		if dRes.DetectedFormat != schema.FormatConfigDump {
			t.Errorf("DetectedFormat = %q, want %q", dRes.DetectedFormat, schema.FormatConfigDump)
		}
		if !hasDiagCode(dDiags, "W2004") {
			t.Errorf("expected W2004 (static resource deduplication), got %v", dDiags)
		}
		if !hasDiagCode(dDiags, "I2002") {
			t.Errorf("expected I2002 (warming/draining resource skipped), got %v", dDiags)
		}
		if !hasDiagCode(dDiags, decompiler.CodeRedactedSecret) {
			t.Errorf("expected W4005 (redacted secret), got %v", dDiags)
		}
		if !hasDiagCode(dDiags, decompiler.CodeUnregisteredJSONAny) {
			t.Errorf("expected W4003 (nested unregistered Any overlays), got %v", dDiags)
		}
	})

	t.Run("all_6_output_wire_formats_roundtrip", func(t *testing.T) {
		cases := []struct {
			format schema.WireFormat
			file   string
		}{
			{schema.FormatBootstrapYAML, filepath.Join(tierA, "empty_submessages.yaml")},
			{schema.FormatBootstrapJSON, filepath.Join(tierA, "formats_bootstrap.json")},
			{schema.FormatResourceYAML, filepath.Join(tierA, "formats_resource_multi.yaml")},
			{schema.FormatResourceJSON, filepath.Join(tierA, "formats_resource_array.json")},
			{schema.FormatXDSSnapshotYAML, filepath.Join(tierA, "formats_snapshot.yaml")},
			{schema.FormatXDSSnapshotJSON, filepath.Join(tierA, "formats_snapshot.json")},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(string(tc.format), func(t *testing.T) {
				raw, err := os.ReadFile(tc.file)
				if err != nil {
					t.Fatalf("read %s: %v", tc.file, err)
				}
				dOpts := decompiler.DefaultDecompileOptions()
				dOpts.Registry = reg
				dOpts.Format = schema.FormatAuto
				dRes, dDiags := decompiler.Decompile(ctx, raw, dOpts)
				if diag.HasErrors(dDiags) {
					t.Fatalf("Decompile(%s): %v", tc.format, dDiags)
				}
				if dRes.DetectedFormat != tc.format {
					t.Errorf("FormatAuto detected %q, want %q", dRes.DetectedFormat, tc.format)
				}
				parsed, pDiags := syntax.Parse(string(tc.format)+".ell", dRes.Source)
				if diag.HasErrors(pDiags) {
					t.Fatalf("Parse: %v", pDiags)
				}
				cRes, cDiags := compiler.Compile(ctx, []*syntax.File{parsed}, compiler.CompileOptions{
					Registry:        reg,
					Format:          tc.format,
					ValidateProto:   true,
					AllowUnresolved: true,
				})
				if diag.HasErrors(cDiags) {
					t.Fatalf("Compile(%s): %v", tc.format, cDiags)
				}
				rep, err := equiv.CompareSerialized(raw, tc.format, cRes.Output, tc.format, equiv.DefaultCompareOptions(reg))
				if err != nil {
					t.Fatalf("CompareSerialized(%s): %v", tc.format, err)
				}
				if !rep.Equivalent {
					t.Fatalf("CompareSerialized(%s) mismatch: %s (%+v)", tc.format, rep.Summary, rep.Differences)
				}
			})
		}
	})
}

func findEnvoyBinary() string {
	for _, envKey := range []string{"ELL_ENVOY_BIN", "ELL_CONFORMANCE_ENVOY_BIN"} {
		if p := strings.TrimSpace(os.Getenv(envKey)); p != "" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	if p, err := exec.LookPath("envoy"); err == nil {
		return p
	}
	return ""
}

// TestConformanceC5EnvoyOracle runs live `envoy --mode validate` against all
// compiled bootstrap fixtures marked envoyValidatable: true when an Envoy
// binary is available via ELL_ENVOY_BIN, ELL_CONFORMANCE_ENVOY_BIN, or PATH.
func TestConformanceC5EnvoyOracle(t *testing.T) {
	envoyBin := findEnvoyBinary()
	if envoyBin == "" {
		if strings.TrimSpace(os.Getenv("ELL_REQUIRE_ENVOY_ORACLE")) == "1" {
			t.Fatal("ELL_REQUIRE_ENVOY_ORACLE=1 is set, but no Envoy binary was found via ELL_ENVOY_BIN, ELL_CONFORMANCE_ENVOY_BIN, or PATH")
		}
		t.Skip("I6001: skipping C-5 live Envoy validation oracle (set ELL_ENVOY_BIN or run 'make test-envoy-oracle' to enable)")
	}

	ctx := context.Background()
	reg := mustNewRegistry(t)
	validator := envoyio.NewEnvoyValidator(envoyio.ValidatorOptions{
		EnvoyBin: envoyBin,
	})

	for _, f := range allConformanceFixtures() {
		f := f
		if !f.envoyValidatable {
			continue
		}
		t.Run(f.name, func(t *testing.T) {
			origEnvs, rawInput, detectedFmt := f.loadInput(t, reg)
			dOpts := decompiler.DefaultDecompileOptions()
			dOpts.Registry = reg
			dOpts.Format = detectedFmt

			var (
				dRes  *decompiler.DecompileResult
				dDiag []diag.Diagnostic
			)
			if rawInput != nil {
				dRes, dDiag = decompiler.Decompile(ctx, rawInput, dOpts)
			} else {
				dRes, dDiag = decompiler.DecompileEnvelopes(ctx, origEnvs, dOpts)
			}
			if diag.HasErrors(dDiag) {
				t.Fatalf("Decompile failed: %v", dDiag)
			}
			parsed, pDiag := syntax.Parse(f.name+".ell", dRes.Source)
			if diag.HasErrors(pDiag) {
				t.Fatalf("Parse failed: %v", pDiag)
			}
			cRes, cDiag := compiler.Compile(ctx, []*syntax.File{parsed}, compiler.CompileOptions{
				Registry:        reg,
				Format:          f.compileFormat,
				ValidateProto:   true,
				AllowUnresolved: true,
			})
			if diag.HasErrors(cDiag) {
				t.Fatalf("Compile failed: %v", cDiag)
			}
			vDiags := validator.Validate(ctx, cRes.Output, f.compileFormat)
			if diag.HasErrors(vDiags) {
				t.Fatalf("C-5 envoy --mode validate failed for %s: %v", f.name, vDiags)
			}
		})
	}
}
