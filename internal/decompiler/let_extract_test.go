package decompiler

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func inspectLetDecls(t *testing.T, name string, src []byte) (declared []string, refCounts map[string]int) {
	t.Helper()
	file, pDiags := syntax.Parse(name, src)
	if diag.HasErrors(pDiags) {
		t.Fatalf("syntax.Parse(%s) failed: %v\n%s", name, pDiags, string(src))
	}
	if reformat := syntax.Format(file); !bytes.Equal(src, reformat) {
		t.Fatalf("%s is not formatter-idempotent:\n%s", name, firstLineDiff(string(src), string(reformat)))
	}

	declaredSet := make(map[string]bool)
	refCounts = make(map[string]int)

	// Walk items in file order so we also verify topological ordering:
	// every $ref inside a %let must refer to an already-declared %let.
	for _, item := range file.Items {
		if decl, ok := item.(*syntax.LetDecl); ok {
			varName := decl.VarName()
			if varName == "" {
				t.Errorf("%s: empty %%let variable name", name)
				continue
			}
			if declaredSet[varName] {
				t.Errorf("%s: duplicate %%let $%s", name, varName)
			}
			// Check references inside the RHS refer only to previously declared %lets.
			syntax.Walk(decl.Value, func(n syntax.Node) bool {
				switch x := n.(type) {
				case *syntax.VarRefExpr:
					ref := x.VarName()
					if !declaredSet[ref] {
						t.Errorf("%s: %%let $%s references undeclared or later-declared $%s", name, varName, ref)
					}
					refCounts[ref]++
				case *syntax.Block:
					if !x.BodyRef.IsZero() {
						ref := syntax.VarName(x.BodyRef)
						if !declaredSet[ref] {
							t.Errorf("%s: %%let $%s block references undeclared or later-declared $%s", name, varName, ref)
						}
						refCounts[ref]++
					}
				case *syntax.InlineBlockExpr:
					if !x.BodyRef.IsZero() {
						ref := syntax.VarName(x.BodyRef)
						if !declaredSet[ref] {
							t.Errorf("%s: %%let $%s inline block references undeclared or later-declared $%s", name, varName, ref)
						}
						refCounts[ref]++
					}
				}
				return true
			})
			declaredSet[varName] = true
			declared = append(declared, varName)
			continue
		}

		syntax.Walk(item, func(n syntax.Node) bool {
			switch x := n.(type) {
			case *syntax.VarRefExpr:
				ref := x.VarName()
				if !declaredSet[ref] {
					t.Errorf("%s: reference to undeclared $%s", name, ref)
				}
				refCounts[ref]++
			case *syntax.Block:
				if !x.BodyRef.IsZero() {
					ref := syntax.VarName(x.BodyRef)
					if !declaredSet[ref] {
						t.Errorf("%s: block BodyRef references undeclared $%s", name, ref)
					}
					refCounts[ref]++
				}
			case *syntax.InlineBlockExpr:
				if !x.BodyRef.IsZero() {
					ref := syntax.VarName(x.BodyRef)
					if !declaredSet[ref] {
						t.Errorf("%s: inline block BodyRef references undeclared $%s", name, ref)
					}
					refCounts[ref]++
				}
			}
			return true
		})
	}

	for _, varName := range declared {
		if refCounts[varName] < 1 {
			t.Errorf("%s: unused %%let $%s (0 references)", name, varName)
		}
	}

	return declared, refCounts
}

func TestLetExtractGatewayUnchanged(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases")
	yamlBytes, err := os.ReadFile(filepath.Join(corpusDir, "gateway.yaml"))
	if err != nil {
		t.Fatalf("read gateway.yaml: %v", err)
	}
	goldenELL, err := os.ReadFile(filepath.Join(corpusDir, "gateway.ell"))
	if err != nil {
		t.Fatalf("read gateway.ell: %v", err)
	}
	expected := stripCommentsForGolden(goldenELL)

	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	opts := DefaultDecompileOptions()
	opts.Registry = reg

	res, diags := Decompile(context.Background(), yamlBytes, opts)
	if diag.HasErrors(diags) {
		t.Fatalf("Decompile(gateway.yaml) failed: %v", diags)
	}

	declared, _ := inspectLetDecls(t, "gateway.ell", res.Source)
	if len(declared) != 0 {
		t.Fatalf("gateway.yaml emitted unexpected %%let decls: %v", declared)
	}
	if !bytes.Equal(res.Source, expected) {
		t.Fatalf("gateway.yaml output differs from canonical gateway.ell")
	}
}

func TestLetExtractControlPlaneFixtures(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	fixtures := []string{
		filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "egress_bootstrap.yaml"),
		filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "ingress_xds_snapshot.yaml"),
	}

	for _, path := range fixtures {
		base := filepath.Base(path)
		t.Run(base, func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}

			opts := DefaultDecompileOptions()
			opts.Registry = reg
			res, diags := Decompile(context.Background(), raw, opts)
			if diag.HasErrors(diags) || res == nil {
				t.Fatalf("Decompile(%s) failed: %v", base, diags)
			}

			// Verify W4009 = 0 (all YAML comments preserved).
			for _, d := range diags {
				if d.Code == CodeUnmatchedYAMLComments {
					t.Errorf("%s emitted W4009: %s", base, d.Message)
				}
			}
			if strings.Contains(string(res.Source), syntax.UnmatchedCommentsSentinel) {
				t.Errorf("%s contains unmatched comments sentinel", base)
			}

			// Verify %let declarations: valid parse, idempotent format, topological order, zero unused.
			declared, refCounts := inspectLetDecls(t, base, res.Source)
			if len(declared) == 0 {
				t.Fatalf("%s: expected %%let declarations, got 0", base)
			}

			// Verify %type_alias invariant still holds with 0 unused aliases.
			inspectTypeAliasCST(t, base, res.Source, reg)

			// Verify determinism across repeated runs.
			res2, diags2 := Decompile(context.Background(), raw, opts)
			if diag.HasErrors(diags2) || res2 == nil {
				t.Fatalf("second Decompile(%s) failed: %v", base, diags2)
			}
			if !bytes.Equal(res.Source, res2.Source) {
				t.Fatalf("%s: decompilation with %%let extraction is not deterministic", base)
			}

			// Verify DisableLetExtraction: true emits 0 %let decls and has significantly more lines.
			noLetOpts := DefaultDecompileOptions()
			noLetOpts.Registry = reg
			noLetOpts.DisableLetExtraction = true
			resNoLet, diagsNoLet := Decompile(context.Background(), raw, noLetOpts)
			if diag.HasErrors(diagsNoLet) || resNoLet == nil {
				t.Fatalf("Decompile(%s, DisableLetExtraction=true) failed: %v", base, diagsNoLet)
			}
			noLetDeclared, _ := inspectLetDecls(t, base+"_nolet", resNoLet.Source)
			if len(noLetDeclared) != 0 {
				t.Fatalf("%s: DisableLetExtraction=true still emitted %%let decls: %v", base, noLetDeclared)
			}

			linesBefore := strings.Count(string(resNoLet.Source), "\n")
			linesAfter := strings.Count(string(res.Source), "\n")
			saved := linesBefore - linesAfter
			t.Logf("%s: lines %d -> %d (saved %d, %.1f%%), %d %%let decls: %v (refs=%v)",
				base, linesBefore, linesAfter, saved, float64(saved)*100/float64(linesBefore),
				len(declared), declared, refCounts)

			if saved < 100 {
				t.Errorf("%s: expected significant line reduction (>= 100 lines), got %d (%d -> %d)", base, saved, linesBefore, linesAfter)
			}
		})
	}
}

func TestLetExtractCommentSafety(t *testing.T) {
	// Three repeated circuit_breakers blocks:
	// - c1 and c2 have identical internal comment ("# shared internal") -> deduplicated into %let.
	// - c3 has a unique internal comment ("# unique internal on c3") -> stays inline!
	// - Each site has unique outer leading comments and c1/c2 have outer trailing comments -> all preserved!
	src := []byte(`envoy_api = "v3"

cluster "c1" {
  # outer c1 leading
  circuit_breakers {
    default {
      # shared internal
      max_connections      = 1000
      max_pending_requests = 1000
      max_requests         = 1000
    }
  } # outer c1 trailing
}

cluster "c2" {
  # outer c2 leading
  circuit_breakers {
    default {
      # shared internal
      max_connections      = 1000
      max_pending_requests = 1000
      max_requests         = 1000
    }
  } # outer c2 trailing
}

cluster "c3" {
  # outer c3 leading
  circuit_breakers {
    default {
      # unique internal on c3
      max_connections      = 1000
      max_pending_requests = 1000
      max_requests         = 1000
    }
  }
}
`)

	file, pDiags := syntax.Parse("comments.ell", src)
	if diag.HasErrors(pDiags) {
		t.Fatalf("Parse failed: %v", pDiags)
	}
	origFormatted := syntax.Format(file)

	extracted := extractLetBindings(file)
	out := syntax.Format(extracted)
	outStr := string(out)

	// Verify purity: input CST was not mutated.
	if !bytes.Equal(syntax.Format(file), origFormatted) {
		t.Errorf("extractLetBindings mutated input CST")
	}

	declared, refCounts := inspectLetDecls(t, "comments_out.ell", out)
	if len(declared) != 1 || declared[0] != "circuit_breakers" {
		t.Fatalf("declared = %v, want [circuit_breakers]\n%s", declared, outStr)
	}
	if refCounts["circuit_breakers"] != 2 {
		t.Fatalf("refCounts[circuit_breakers] = %d, want 2\n%s", refCounts["circuit_breakers"], outStr)
	}

	// Verify every comment was preserved in the right place.
	for _, want := range []string{
		"# shared internal",
		"# unique internal on c3",
		"# outer c1 leading",
		"circuit_breakers $circuit_breakers # outer c1 trailing",
		"# outer c2 leading",
		"circuit_breakers $circuit_breakers # outer c2 trailing",
		"# outer c3 leading",
	} {
		if !strings.Contains(outStr, want) {
			t.Errorf("missing expected snippet %q in:\n%s", want, outStr)
		}
	}
	// "# shared internal" should appear exactly once (inside %let).
	if cnt := strings.Count(outStr, "# shared internal"); cnt != 1 {
		t.Errorf("expected '# shared internal' exactly once, got %d:\n%s", cnt, outStr)
	}
	// "# unique internal on c3" should appear exactly once (inline in c3, NOT in %let).
	if cnt := strings.Count(outStr, "# unique internal on c3"); cnt != 1 {
		t.Errorf("expected '# unique internal on c3' exactly once, got %d:\n%s", cnt, outStr)
	}

	// Also verify expression comment safety (ObjectExpr inside ListExpr with outer comments).
	exprSrc := []byte(`envoy_api = "v3"

cluster "a" {
  items = [
    # lead elem 1
    {
      a = 1,
      b = 2,
      c = 3,
      d = 4,
    }, # trail elem 1
    # lead elem 2
    {
      a = 1,
      b = 2,
      c = 3,
      d = 4,
    }, # trail elem 2
    # lead elem 3
    {
      # unique inner
      a = 1,
      b = 2,
      c = 3,
      d = 4,
    },
  ]
}
`)
	exprFile, epDiags := syntax.Parse("expr_comments.ell", exprSrc)
	if diag.HasErrors(epDiags) {
		t.Fatalf("Parse exprSrc failed: %v", epDiags)
	}
	exprOut := syntax.Format(extractLetBindings(exprFile))
	exprOutStr := string(exprOut)
	exprDeclared, exprRefs := inspectLetDecls(t, "expr_comments_out.ell", exprOut)
	if len(exprDeclared) != 1 || exprRefs[exprDeclared[0]] != 2 {
		t.Fatalf("exprDeclared=%v exprRefs=%v\n%s", exprDeclared, exprRefs, exprOutStr)
	}
	for _, want := range []string{"# lead elem 1", "# trail elem 1", "# lead elem 2", "# trail elem 2", "# lead elem 3", "# unique inner"} {
		if !strings.Contains(exprOutStr, want) {
			t.Errorf("expr output missing %q:\n%s", want, exprOutStr)
		}
	}
}

func TestLetExtractDominanceNestingAndThresholds(t *testing.T) {
	t.Run("dominated_inner_not_extracted_shared_inner_extracted_first", func(t *testing.T) {
		src := []byte(`envoy_api = "v3"

cluster "c1" {
  cluster_type {
    name = "envoy.clusters.dynamic_forward_proxy"
    typed_config = typed dfp.ClusterConfig {
      dns_cache_config = {
        a = 1,
        b = 2,
        c = 3,
        d = 4,
      }
    }
  }
  circuit_breakers {
    default {
      max_connections      = 65536
      max_pending_requests = 65536
      max_requests         = 65536
    }
  }
}

cluster "c2" {
  cluster_type {
    name = "envoy.clusters.dynamic_forward_proxy"
    typed_config = typed dfp.ClusterConfig {
      dns_cache_config = {
        a = 1,
        b = 2,
        c = 3,
        d = 4,
      }
    }
  }
  circuit_breakers {
    default {
      max_connections      = 65536
      max_pending_requests = 65536
      max_requests         = 65536
    }
  }
}

cluster "c3" {
  extra_filter {
    dns_cache_config = {
      a = 1,
      b = 2,
      c = 3,
      d = 4,
    }
  }
}
`)
		file, pDiags := syntax.Parse("dominance.ell", src)
		if diag.HasErrors(pDiags) {
			t.Fatalf("Parse failed: %v", pDiags)
		}
		out := syntax.Format(extractLetBindings(file))
		outStr := string(out)

		declared, refCounts := inspectLetDecls(t, "dominance_out.ell", out)
		// Expected:
		// - dns_cache_config is shared outside cluster_type -> extracted FIRST (3 refs: cluster_type %let + c3? Wait: c1+c2 inside cluster_type -> 1 inside %let $cluster_type + 1 in c3 = 2 refs!).
		// - circuit_breakers -> extracted (2 refs); inner `default` is dominated -> NOT extracted!
		// - cluster_type -> extracted AFTER dns_cache_config (2 refs) and references $dns_cache_config!
		idxDNS, idxCT, idxCB := -1, -1, -1
		for i, name := range declared {
			switch name {
			case "dns_cache_config":
				idxDNS = i
			case "cluster_type":
				idxCT = i
			case "circuit_breakers":
				idxCB = i
			case "default":
				t.Errorf("dominated inner block 'default' must NOT be extracted:\n%s", outStr)
			}
		}
		if idxDNS < 0 || idxCT < 0 || idxCB < 0 {
			t.Fatalf("expected dns_cache_config, cluster_type, circuit_breakers in %v\n%s", declared, outStr)
		}
		if idxDNS > idxCT {
			t.Errorf("dns_cache_config (idx %d) must be declared before cluster_type (idx %d):\n%s", idxDNS, idxCT, outStr)
		}
		if refCounts["dns_cache_config"] != 2 {
			t.Errorf("dns_cache_config refs = %d, want 2 (1 in %%let $cluster_type, 1 in c3):\n%s", refCounts["dns_cache_config"], outStr)
		}
		if refCounts["cluster_type"] != 2 || refCounts["circuit_breakers"] != 2 {
			t.Errorf("unexpected refCounts: %v\n%s", refCounts, outStr)
		}
	})

	t.Run("thresholds_and_concat_and_inline_block_and_collisions", func(t *testing.T) {
		src := []byte(`envoy_api = "v3"

cluster "a" {
  # 4-line block repeated 3x: below minLines=5 -> NOT extracted.
  short_blk {
    x = 1
    y = 2
  }
  # 5-line block repeated 2x: (2-1)*5 = 5 < 6 -> NOT extracted.
  five_twice {
    x = 1
    y = 2
    z = 3
  }
  # 5-line block repeated 3x: (3-1)*5 = 10 >= 6 -> EXTRACTED.
  five_thrice {
    a = 1
    b = 2
    c = 3
  }
  # Repeated 6-line ConcatStringExpr -> EXTRACTED.
  banner = (
    "line one of banner "
    "line two of banner "
    "line three of banner "
    "line four of banner"
  )
  # Repeated 6-line InlineBlockExpr -> EXTRACTED.
  typed_cfg = typed foo.Bar {
    p = 1
    q = 2
    r = 3
    s = 4
  }
  # Collision test: two distinct 6-line blocks named "dup_blk".
  dup_blk {
    k1 = 1
    k2 = 2
    k3 = 3
    k4 = 4
  }
}

cluster "b" {
  short_blk {
    x = 1
    y = 2
  }
  five_twice {
    x = 1
    y = 2
    z = 3
  }
  five_thrice {
    a = 1
    b = 2
    c = 3
  }
  banner = (
    "line one of banner "
    "line two of banner "
    "line three of banner "
    "line four of banner"
  )
  typed_cfg = typed foo.Bar {
    p = 1
    q = 2
    r = 3
    s = 4
  }
  dup_blk {
    k1 = 1
    k2 = 2
    k3 = 3
    k4 = 4
  }
}

cluster "c" {
  short_blk {
    x = 1
    y = 2
  }
  five_thrice {
    a = 1
    b = 2
    c = 3
  }
  dup_blk {
    m1 = 10
    m2 = 20
    m3 = 30
    m4 = 40
  }
}

cluster "d" {
  dup_blk {
    m1 = 10
    m2 = 20
    m3 = 30
    m4 = 40
  }
}
`)
		file, pDiags := syntax.Parse("thresholds.ell", src)
		if diag.HasErrors(pDiags) {
			t.Fatalf("Parse failed: %v", pDiags)
		}
		out := syntax.Format(extractLetBindings(file))
		outStr := string(out)

		declared, _ := inspectLetDecls(t, "thresholds_out.ell", out)
		declSet := make(map[string]bool)
		for _, d := range declared {
			declSet[d] = true
		}

		for _, mustNot := range []string{"short_blk", "five_twice"} {
			if declSet[mustNot] {
				t.Errorf("unexpected %%let $%s (below threshold):\n%s", mustNot, outStr)
			}
		}
		for _, mustHave := range []string{"five_thrice", "banner", "typed_cfg", "dup_blk", "dup_blk_2"} {
			if !declSet[mustHave] {
				t.Errorf("missing expected %%let $%s in %v:\n%s", mustHave, declared, outStr)
			}
		}
	})
}
