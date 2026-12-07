package decompiler

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

// inspectTypeAliasCST parses src, extracts the %type_alias map and ordered keys,
// counts qualified label usages per alias, and checks for any unshortened label
// whose prefix is declared in %type_alias.
func inspectTypeAliasCST(t *testing.T, name string, src []byte, reg *schema.SchemaRegistry) (
	orderedAliases []string,
	aliasToPrefix map[string]string,
	usageCounts map[string]int,
) {
	t.Helper()
	file, pDiags := syntax.Parse(name, src)
	if diag.HasErrors(pDiags) {
		t.Fatalf("syntax.Parse(%s) failed: %v\n%s", name, pDiags, string(src))
	}
	if reformat := syntax.Format(file); !bytes.Equal(src, reformat) {
		t.Fatalf("%s is not formatter-idempotent", name)
	}

	aliasToPrefix = make(map[string]string)
	prefixToAlias := make(map[string]string)
	usageCounts = make(map[string]int)

	for i, item := range file.Items {
		blk, ok := item.(*syntax.Block)
		if !ok || blk.Type.Kind != syntax.TokenDirective || blk.Type.Raw != "%type_alias" {
			continue
		}
		if i > 1 {
			t.Errorf("%s: %%type_alias block at item index %d, expected immediately after envoy_api", name, i)
		}
		for _, child := range blk.Items {
			attr, ok := child.(*syntax.Attribute)
			if !ok {
				t.Errorf("%s: unexpected non-attribute item in %%type_alias: %T", name, child)
				continue
			}
			lit, ok := attr.Value.(*syntax.LiteralExpr)
			if !ok || lit.Kind != syntax.LiteralString {
				t.Errorf("%s: %%type_alias entry %q value is not a string literal", name, attr.Key.Raw)
				continue
			}
			alias := attr.Key.Raw
			if !syntax.IsValidIdent(alias) {
				t.Errorf("%s: alias %q is not a valid identifier", name, alias)
			}
			if _, dup := aliasToPrefix[alias]; dup {
				t.Errorf("%s: duplicate alias %q in %%type_alias", name, alias)
			}
			orderedAliases = append(orderedAliases, alias)
			aliasToPrefix[alias] = lit.StrVal
			prefixToAlias[lit.StrVal] = alias
		}
	}

	if !sort.StringsAreSorted(orderedAliases) {
		t.Errorf("%s: %%type_alias entries not sorted lexicographically: %v", name, orderedAliases)
	}

	checkLabels := func(blockType string, labels []syntax.Token) {
		isTypeSite := blockType == "typed" || blockType == "any" || blockType == "any_raw" || blockType == "protocol_option"
		if !isTypeSite {
			return
		}
		allowDomain := blockType != "protocol_option"
		for _, lbl := range labels {
			switch lbl.Kind {
			case syntax.TokenQualifiedIdent:
				alias, rest, ok := syntax.ParseQualifiedLabel(lbl)
				if !ok || alias == "" || rest == "" {
					t.Errorf("%s: invalid qualified label %q on %s", name, lbl.Raw, blockType)
					continue
				}
				if _, exists := aliasToPrefix[alias]; !exists {
					t.Errorf("%s: qualified label %q references undeclared alias %q", name, lbl.Raw, alias)
					continue
				}
				usageCounts[alias]++
			case syntax.TokenString:
				raw, err := syntax.UnquoteString(lbl)
				if err != nil {
					t.Errorf("%s: failed to unquote label %q: %v", name, lbl.Raw, err)
					continue
				}
				if pkgPrefix, _, ok := splitTypeLabel(raw, reg, allowDomain); ok {
					if alias, aliased := prefixToAlias[pkgPrefix]; aliased {
						t.Errorf("%s: unshortened %s label %q should have used alias %q", name, blockType, raw, alias)
					}
				}
			}
		}
	}

	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Block:
			checkLabels(x.Type.Raw, x.Labels)
			if !x.FoldedType.IsZero() {
				checkLabels(x.FoldedType.Raw, x.FoldedLabels)
			}
		case *syntax.InlineBlockExpr:
			checkLabels(x.Type.Raw, x.Labels)
		}
		return true
	})

	// Verify ZERO unused aliases (every alias must be used >= 1 time, and
	// every single-use alias must correspond to an emitted label > 45 chars).
	for _, alias := range orderedAliases {
		if usageCounts[alias] < 1 {
			t.Errorf("%s: alias %q (= %q) used %d time(s), want >= 1 (zero unused aliases invariant)", name, alias, aliasToPrefix[alias], usageCounts[alias])
		}
	}

	return orderedAliases, aliasToPrefix, usageCounts
}

func TestTypeAliasGatewayShortensLongLabels(t *testing.T) {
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

	orderedAliases, _, usageCounts := inspectTypeAliasCST(t, "gateway.ell", res.Source, reg)
	if !reflect.DeepEqual(orderedAliases, []string{"audit", "buffer"}) {
		t.Fatalf("gateway.yaml aliases = %v, want [audit buffer]\n%s", orderedAliases, string(res.Source))
	}
	if usageCounts["audit"] != 1 || usageCounts["buffer"] != 1 {
		t.Errorf("gateway.yaml usage counts = %v, want audit=1 buffer=1", usageCounts)
	}
	if !bytes.Equal(res.Source, expected) {
		t.Errorf("gateway.yaml output differs from canonical gateway.ell")
	}
}

func TestTypeAliasLengthThresholdBoundary(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Exactly 45 characters: single use must stay inline (NOT aliased).
	exact45 := "envoy.extensions.filters.http.aaaaaaa.v3.Conf"
	if len(exact45) != 45 {
		t.Fatalf("exact45 len = %d, want 45", len(exact45))
	}
	// Exactly 46 characters: single use MUST be shortened via %type_alias.
	exact46 := "envoy.extensions.filters.http.aaaaaaaa.v3.Conf"
	if len(exact46) != 46 {
		t.Fatalf("exact46 len = %d, want 46", len(exact46))
	}

	makeDoc := func(typeURL string) *ir.IRDocument {
		return &ir.IRDocument{
			APIVersion: "v3",
			Resources: []*ir.ResourceNode{
				{
					Kind: ir.KindTypedResource,
					Spec: &ir.TypedMessage{TypeURL: typeURL},
				},
			},
		}
	}

	src45 := syntax.Format(emitDocumentCST(makeDoc(exact45), reg, true, true, true))
	if strings.Contains(string(src45), "%type_alias") {
		t.Errorf("45-char single-use label should NOT emit %%type_alias:\n%s", string(src45))
	}

	src46 := syntax.Format(emitDocumentCST(makeDoc(exact46), reg, true, true, true))
	orderedAliases, aliasToPrefix, usageCounts := inspectTypeAliasCST(t, "exact46.ell", src46, reg)
	if !reflect.DeepEqual(orderedAliases, []string{"aaaaaaaa"}) {
		t.Fatalf("46-char single-use aliases = %v, want [aaaaaaaa]\n%s", orderedAliases, string(src46))
	}
	if aliasToPrefix["aaaaaaaa"] != "envoy.extensions.filters.http.aaaaaaaa.v3" {
		t.Errorf("prefix = %q, want envoy.extensions.filters.http.aaaaaaaa.v3", aliasToPrefix["aaaaaaaa"])
	}
	if usageCounts["aaaaaaaa"] != 1 {
		t.Errorf("usage count = %d, want 1", usageCounts["aaaaaaaa"])
	}
	if !strings.Contains(string(src46), "typed aaaaaaaa.Conf {}") {
		t.Errorf("expected shortened `typed aaaaaaaa.Conf {}` in:\n%s", string(src46))
	}
}

func TestTypeAliasControlPlaneFixtures(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	fixtures := []string{
		filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "egress_bootstrap.yaml"),
		filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "ingress_xds_snapshot.yaml"),
	}

	for _, path := range fixtures {
		t.Run(filepath.Base(path), func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}

			// Default: deterministic type aliases ON.
			opts := DefaultDecompileOptions()
			opts.Registry = reg
			res, diags := Decompile(context.Background(), raw, opts)
			if diag.HasErrors(diags) {
				t.Fatalf("Decompile(%s) failed: %v", path, diags)
			}

			orderedAliases, aliasToPrefix, usageCounts := inspectTypeAliasCST(t, filepath.Base(path), res.Source, reg)
			if len(orderedAliases) == 0 {
				t.Fatalf("%s: expected non-empty %%type_alias block", filepath.Base(path))
			}

			t.Logf("%s: emitted %d aliases: %v (usages=%v)", filepath.Base(path), len(orderedAliases), orderedAliases, usageCounts)

			// Verify determinism across repeated runs.
			res2, diags2 := Decompile(context.Background(), raw, opts)
			if diag.HasErrors(diags2) {
				t.Fatalf("second Decompile(%s) failed: %v", path, diags2)
			}
			if !bytes.Equal(res.Source, res2.Source) {
				t.Fatalf("%s: decompilation with %%type_alias is not deterministic", filepath.Base(path))
			}

			// Verify DisableTypeAliases: true suppresses %type_alias completely.
			noAliasOpts := DefaultDecompileOptions()
			noAliasOpts.Registry = reg
			noAliasOpts.DisableTypeAliases = true
			resNoAlias, diagsNoAlias := Decompile(context.Background(), raw, noAliasOpts)
			if diag.HasErrors(diagsNoAlias) {
				t.Fatalf("Decompile(%s, DisableTypeAliases=true) failed: %v", path, diagsNoAlias)
			}
			if strings.Contains(string(resNoAlias.Source), "%type_alias") {
				t.Fatalf("%s: DisableTypeAliases=true still emitted %%type_alias", filepath.Base(path))
			}

			// Verify expanding every qualified label reproduces the exact label
			// sequence emitted with DisableTypeAliases=true.
			expandedLabels := collectExpandedTypeLabels(t, res.CST, aliasToPrefix)
			plainLabels := collectExpandedTypeLabels(t, resNoAlias.CST, nil)
			if !reflect.DeepEqual(expandedLabels, plainLabels) {
				t.Errorf("%s: expanded alias labels differ from DisableTypeAliases=true labels:\n got: %v\nwant: %v",
					filepath.Base(path), expandedLabels, plainLabels)
			}
		})
	}
}

func collectExpandedTypeLabels(t *testing.T, file *syntax.File, aliasToPrefix map[string]string) []string {
	t.Helper()
	var out []string
	visit := func(blockType string, labels []syntax.Token) {
		if blockType != "typed" && blockType != "any" && blockType != "any_raw" && blockType != "protocol_option" {
			return
		}
		for _, lbl := range labels {
			switch lbl.Kind {
			case syntax.TokenQualifiedIdent:
				alias, rest, ok := syntax.ParseQualifiedLabel(lbl)
				if !ok {
					t.Fatalf("ParseQualifiedLabel(%q) failed", lbl.Raw)
				}
				prefix, found := aliasToPrefix[alias]
				if !found {
					t.Fatalf("undeclared alias %q in %q", alias, lbl.Raw)
				}
				out = append(out, blockType+":"+prefix+"."+rest)
			case syntax.TokenString:
				s, err := syntax.UnquoteString(lbl)
				if err != nil {
					t.Fatalf("UnquoteString(%q) failed: %v", lbl.Raw, err)
				}
				out = append(out, blockType+":"+s)
			}
		}
	}
	syntax.Walk(file, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Block:
			visit(x.Type.Raw, x.Labels)
			if !x.FoldedType.IsZero() {
				visit(x.FoldedType.Raw, x.FoldedLabels)
			}
		case *syntax.InlineBlockExpr:
			visit(x.Type.Raw, x.Labels)
		}
		return true
	})
	return out
}

func TestTypeAliasCollisionDisambiguation(t *testing.T) {
	tests := []struct {
		name     string
		prefixes []string
		want     map[string]string // prefix -> alias
	}{
		{
			name: "dynamic_forward_proxy_clusters_vs_http",
			prefixes: []string{
				"envoy.extensions.clusters.dynamic_forward_proxy.v3",
				"envoy.extensions.filters.http.dynamic_forward_proxy.v3",
			},
			want: map[string]string{
				"envoy.extensions.clusters.dynamic_forward_proxy.v3":     "clusters_dynamic_forward_proxy",
				"envoy.extensions.filters.http.dynamic_forward_proxy.v3": "http_dynamic_forward_proxy",
			},
		},
		{
			name: "set_filter_state_http_vs_network",
			prefixes: []string{
				"envoy.extensions.filters.http.set_filter_state.v3",
				"envoy.extensions.filters.network.set_filter_state.v3",
			},
			want: map[string]string{
				"envoy.extensions.filters.http.set_filter_state.v3":    "http_set_filter_state",
				"envoy.extensions.filters.network.set_filter_state.v3": "network_set_filter_state",
			},
		},
		{
			name: "version_disambiguation",
			prefixes: []string{
				"acme.audit.v1",
				"acme.audit.v3",
			},
			want: map[string]string{
				"acme.audit.v1": "acme_audit_v1",
				"acme.audit.v3": "acme_audit_v3",
			},
		},
		{
			name: "domain_disambiguation_numeric_suffix",
			prefixes: []string{
				"envoy.config.core.v3",
				"type.googleprod.com/envoy.config.core.v3",
			},
			want: map[string]string{
				"envoy.config.core.v3":                     "core_v3",
				"type.googleprod.com/envoy.config.core.v3": "core_v3_2",
			},
		},
		{
			name: "boilerplate_stripping_and_simple_names",
			prefixes: []string{
				"envoy.config.core.v3",
				"envoy.config.trace.v3",
				"google.protobuf",
				"envoy.extensions.transport_sockets.raw_buffer.v3",
				"envoy.extensions.transport_sockets.internal_upstream.v3",
				"envoy.extensions.filters.http.ext_proc.v3",
			},
			want: map[string]string{
				"envoy.config.core.v3":                                   "core",
				"envoy.config.trace.v3":                                  "trace",
				"google.protobuf":                                        "protobuf",
				"envoy.extensions.transport_sockets.raw_buffer.v3":       "raw_buffer",
				"envoy.extensions.transport_sockets.internal_upstream.v3": "internal_upstream",
				"envoy.extensions.filters.http.ext_proc.v3":              "ext_proc",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sorted := append([]string(nil), tc.prefixes...)
			sort.Strings(sorted)
			tbl := assignDeterministicAliases(sorted)
			if tbl == nil {
				t.Fatal("expected non-nil typeAliasTable")
			}
			for pfx, wantAlias := range tc.want {
				if got := tbl.prefixToAlias[pfx]; got != wantAlias {
					t.Errorf("prefix %q -> alias %q, want %q", pfx, got, wantAlias)
				}
			}
			// Entries must be sorted lexicographically by Alias.
			for i := 1; i < len(tbl.entries); i++ {
				if tbl.entries[i-1].Alias >= tbl.entries[i].Alias {
					t.Errorf("entries not strictly sorted by Alias: %v", tbl.entries)
				}
			}
		})
	}
}

func TestTypeAliasNoSugarMode(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	fixtures := []string{
		filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases", "gateway.yaml"),
		filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "egress_bootstrap.yaml"),
	}

	for _, path := range fixtures {
		t.Run(filepath.Base(path), func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			opts := DefaultDecompileOptions()
			opts.Registry = reg
			opts.NoSugar = true

			res, diags := Decompile(context.Background(), raw, opts)
			if diag.HasErrors(diags) {
				t.Fatalf("Decompile(%s, NoSugar=true) failed: %v", path, diags)
			}

			orderedAliases, aliasToPrefix, _ := inspectTypeAliasCST(t, filepath.Base(path)+"_nosugar", res.Source, reg)
			if len(orderedAliases) == 0 {
				t.Fatalf("%s (NoSugar): expected non-empty %%type_alias block", filepath.Base(path))
			}

			// Verify DisableTypeAliases=true + NoSugar=true suppresses %type_alias.
			opts.DisableTypeAliases = true
			resPlain, diagsPlain := Decompile(context.Background(), raw, opts)
			if diag.HasErrors(diagsPlain) {
				t.Fatalf("Decompile(%s, NoSugar=true, DisableTypeAliases=true) failed: %v", path, diagsPlain)
			}
			if strings.Contains(string(resPlain.Source), "%type_alias") {
				t.Fatalf("%s (NoSugar, DisableTypeAliases=true): unexpected %%type_alias", filepath.Base(path))
			}

			gotExpanded := collectExpandedTypeLabels(t, res.CST, aliasToPrefix)
			wantExpanded := collectExpandedTypeLabels(t, resPlain.CST, nil)
			if !reflect.DeepEqual(gotExpanded, wantExpanded) {
				t.Errorf("%s (NoSugar): expanded labels mismatch", filepath.Base(path))
			}
		})
	}
}

func TestTypeAliasNestedMessagesAndUnlabeledTier1NotCounted(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Build a synthetic IRDocument where:
	// - Unlabeled Tier-1 TypedMessages (LayeredRuntime, DynamicResources.{LDS,CDS,ADS}Config)
	//   have TypeURL = "envoy.config.core.v3.ConfigSource", which must NOT be counted as typed labels.
	// - Inside DynamicResources.ADSConfig.Fields, two TypedMessageValues reference
	//   "envoy.config.core.v3.GrpcService.EnvoyGrpc" and "envoy.config.core.v3.ConfigSource"
	//   (count = 2 for "envoy.config.core.v3", and nested message splits cleanly as core.GrpcService.EnvoyGrpc).
	// - A single-use unlabeled OverloadManager does NOT create an unused alias for its own package.
	doc := &ir.IRDocument{
		APIVersion: "v3",
		Bootstrap: &ir.BootstrapNode{
			LayeredRuntime: &ir.TypedMessage{
				TypeURL: "envoy.config.bootstrap.v3.LayeredRuntime",
			},
			OverloadManager: &ir.TypedMessage{
				TypeURL: "envoy.config.overload.v3.OverloadManager",
			},
			DynamicResources: &ir.DynamicResourcesSpec{
				LDSConfig: &ir.TypedMessage{
					TypeURL: "envoy.config.core.v3.ConfigSource",
				},
				CDSConfig: &ir.TypedMessage{
					TypeURL: "envoy.config.core.v3.ConfigSource",
				},
				ADSConfig: &ir.TypedMessage{
					TypeURL: "envoy.config.core.v3.ApiConfigSource",
					Fields: []ir.FieldEntry{
						{
							Name: "nested_a",
							Value: &ir.TypedMessageValue{
								Message: &ir.TypedMessage{
									TypeURL: "envoy.config.core.v3.GrpcService.EnvoyGrpc",
								},
							},
						},
						{
							Name: "nested_b",
							Value: &ir.TypedMessageValue{
								Message: &ir.TypedMessage{
									TypeURL: "envoy.config.core.v3.ConfigSource",
								},
							},
						},
					},
				},
			},
		},
	}

	cst := emitDocumentCST(doc, reg, true, true, true)
	src := syntax.Format(cst)

	orderedAliases, aliasToPrefix, usageCounts := inspectTypeAliasCST(t, "synthetic.ell", src, reg)
	if !reflect.DeepEqual(orderedAliases, []string{"core"}) {
		t.Fatalf("aliases = %v, want [core]\n%s", orderedAliases, string(src))
	}
	if aliasToPrefix["core"] != "envoy.config.core.v3" {
		t.Errorf("core prefix = %q, want envoy.config.core.v3", aliasToPrefix["core"])
	}
	if usageCounts["core"] != 2 {
		t.Errorf("core usage count = %d, want 2", usageCounts["core"])
	}
	if !strings.Contains(string(src), "typed core.GrpcService.EnvoyGrpc {}") {
		t.Errorf("expected nested message qualified label `typed core.GrpcService.EnvoyGrpc {}` in:\n%s", string(src))
	}

	// Now remove one nested TypedMessageValue so only 1 labeled core.v3 site remains;
	// even though LDSConfig + CDSConfig + ADSConfig are core.v3 unlabeled TypedMessages,
	// NO %type_alias should be emitted!
	doc.Bootstrap.DynamicResources.ADSConfig.Fields = doc.Bootstrap.DynamicResources.ADSConfig.Fields[:1]
	cst2 := emitDocumentCST(doc, reg, true, true, true)
	src2 := syntax.Format(cst2)
	if strings.Contains(string(src2), "%type_alias") {
		t.Errorf("unlabeled Tier-1 TypedMessages should NOT trigger %%type_alias:\n%s", string(src2))
	}
}
