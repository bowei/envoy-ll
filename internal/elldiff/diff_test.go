package elldiff

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/syntax"
)

func parseELL(t *testing.T, name, src string) *syntax.File {
	t.Helper()
	f, diags := syntax.Parse(name, []byte(src))
	for _, d := range diags {
		t.Fatalf("unexpected parse diagnostic in %s: %v", name, d)
	}
	return f
}

// assertInvariants enforces the SPEC §3.1 Population Invariant and §3.3 DiffStats invariants.
func assertInvariants(t *testing.T, doc *DocumentDiff) {
	t.Helper()
	if doc == nil {
		t.Fatalf("DocumentDiff is nil")
	}
	hasChanges := doc.HasChanges()
	totalChanges := doc.Stats.Added + doc.Stats.Removed + doc.Stats.Modified
	if hasChanges != (totalChanges > 0) {
		t.Errorf("HasChanges()=%v disagrees with Stats=%+v", hasChanges, doc.Stats)
	}
	for _, it := range doc.Items {
		assertItemInvariants(t, it)
	}
}

func assertItemInvariants(t *testing.T, it *ItemDiff) {
	t.Helper()
	if it == nil {
		t.Fatalf("nil *ItemDiff")
	}
	switch it.Change {
	case Unchanged:
		if it.LeftItem == nil || it.RightItem == nil {
			t.Errorf("Unchanged ItemDiff missing Left/Right: %+v", it)
		}
		if it.Children != nil || it.ValueDiff != nil || it.LetDiff != nil {
			t.Errorf("Unchanged ItemDiff violates Population Invariant (non-nil child diff): %+v", it)
		}
	case Removed:
		if it.LeftItem == nil || it.RightItem != nil {
			t.Errorf("Removed ItemDiff must have Left!=nil, Right==nil: %+v", it)
		}
		if it.Children != nil || it.ValueDiff != nil || it.LetDiff != nil {
			t.Errorf("Removed ItemDiff violates Population Invariant: %+v", it)
		}
	case Added:
		if it.LeftItem != nil || it.RightItem == nil {
			t.Errorf("Added ItemDiff must have Left==nil, Right!=nil: %+v", it)
		}
		if it.Children != nil || it.ValueDiff != nil || it.LetDiff != nil {
			t.Errorf("Added ItemDiff violates Population Invariant: %+v", it)
		}
	case Modified:
		if it.LeftItem == nil || it.RightItem == nil {
			t.Errorf("Modified ItemDiff missing Left/Right: %+v", it)
		}
		if it.ValueDiff != nil {
			assertExprInvariants(t, it.ValueDiff)
		}
		if it.LetDiff != nil {
			assertExprInvariants(t, it.LetDiff)
		}
		for _, ch := range it.Children {
			assertItemInvariants(t, ch)
		}
	}
}

func assertExprInvariants(t *testing.T, ed *ExprDiff) {
	t.Helper()
	if ed == nil {
		t.Fatalf("nil *ExprDiff")
	}
	switch ed.Change {
	case Unchanged:
		if ed.LeftExpr == nil || ed.RightExpr == nil {
			t.Errorf("Unchanged ExprDiff missing Left/Right: %+v", ed)
		}
		if ed.Elements != nil || ed.Entries != nil || ed.Children != nil || ed.Args != nil {
			t.Errorf("Unchanged ExprDiff violates Population Invariant: %+v", ed)
		}
	case Removed:
		if ed.LeftExpr == nil || ed.RightExpr != nil {
			t.Errorf("Removed ExprDiff must have Left!=nil, Right==nil: %+v", ed)
		}
		if ed.Elements != nil || ed.Entries != nil || ed.Children != nil || ed.Args != nil {
			t.Errorf("Removed ExprDiff violates Population Invariant: %+v", ed)
		}
	case Added:
		if ed.LeftExpr != nil || ed.RightExpr == nil {
			t.Errorf("Added ExprDiff must have Left==nil, Right!=nil: %+v", ed)
		}
		if ed.Elements != nil || ed.Entries != nil || ed.Children != nil || ed.Args != nil {
			t.Errorf("Added ExprDiff violates Population Invariant: %+v", ed)
		}
	case Modified:
		if ed.LeftExpr == nil || ed.RightExpr == nil {
			t.Errorf("Modified ExprDiff missing Left/Right: %+v", ed)
		}
		for _, el := range ed.Elements {
			assertExprInvariants(t, el)
		}
		for _, ent := range ed.Entries {
			assertObjectEntryInvariants(t, ent)
		}
		for _, ch := range ed.Children {
			assertItemInvariants(t, ch)
		}
		for _, arg := range ed.Args {
			assertExprInvariants(t, arg)
		}
	}
}

func assertObjectEntryInvariants(t *testing.T, ent *ObjectEntryDiff) {
	t.Helper()
	if ent == nil {
		t.Fatalf("nil *ObjectEntryDiff")
	}
	switch ent.Change {
	case Unchanged:
		if ent.LeftEntry == nil || ent.RightEntry == nil || ent.ValueDiff != nil {
			t.Errorf("Unchanged ObjectEntryDiff violates invariants: %+v", ent)
		}
	case Removed:
		if ent.LeftEntry == nil || ent.RightEntry != nil || ent.ValueDiff != nil {
			t.Errorf("Removed ObjectEntryDiff violates invariants: %+v", ent)
		}
	case Added:
		if ent.LeftEntry != nil || ent.RightEntry == nil || ent.ValueDiff != nil {
			t.Errorf("Added ObjectEntryDiff violates invariants: %+v", ent)
		}
	case Modified:
		if ent.LeftEntry == nil || ent.RightEntry == nil || ent.ValueDiff == nil {
			t.Errorf("Modified ObjectEntryDiff violates invariants: %+v", ent)
		}
		assertExprInvariants(t, ent.ValueDiff)
	}
}

func TestChangeKindString(t *testing.T) {
	cases := []struct {
		k    ChangeKind
		want string
	}{
		{Unchanged, "unchanged"},
		{Removed, "removed"},
		{Added, "added"},
		{Modified, "modified"},
		{ChangeKind(99), "unknown"},
	}
	for _, tc := range cases {
		if got := tc.k.String(); got != tc.want {
			t.Errorf("ChangeKind(%d).String() = %q, want %q", tc.k, got, tc.want)
		}
	}
}

func TestCompareFilesNilEmptyIdentical(t *testing.T) {
	// Nil vs nil.
	doc := CompareFiles(nil, nil)
	assertInvariants(t, doc)
	if doc.HasChanges() || len(doc.Items) != 0 {
		t.Fatalf("nil vs nil: got HasChanges=%v items=%d", doc.HasChanges(), len(doc.Items))
	}

	// Empty vs empty.
	emptyA := parseELL(t, "a.ell", "# just a comment\n\n")
	emptyB := parseELL(t, "b.ell", "   \n")
	doc = CompareFiles(emptyA, emptyB)
	assertInvariants(t, doc)
	if doc.HasChanges() || len(doc.Items) != 0 {
		t.Fatalf("empty vs empty: got HasChanges=%v items=%d", doc.HasChanges(), len(doc.Items))
	}

	// Nil vs non-empty.
	nonEmpty := parseELL(t, "c.ell", `
envoy_api = "v3"
cluster "a" { connect_timeout = 1s }
`)
	doc = CompareFiles(nil, nonEmpty)
	assertInvariants(t, doc)
	if !doc.HasChanges() || doc.Stats.Added != 2 || doc.Stats.Removed != 0 {
		t.Fatalf("nil vs nonEmpty: stats=%+v", doc.Stats)
	}

	// Non-empty vs nil.
	doc = CompareFiles(nonEmpty, nil)
	assertInvariants(t, doc)
	if !doc.HasChanges() || doc.Stats.Removed != 2 || doc.Stats.Added != 0 {
		t.Fatalf("nonEmpty vs nil: stats=%+v", doc.Stats)
	}

	// Identical file.
	doc = CompareFiles(nonEmpty, nonEmpty)
	assertInvariants(t, doc)
	if doc.HasChanges() || doc.Stats.Unchanged != 2 {
		t.Fatalf("identical: HasChanges=%v stats=%+v", doc.HasChanges(), doc.Stats)
	}
}

func TestCompareFilesNormalizationZeroFalseDiffs(t *testing.T) {
	srcA := `
# Header comment A
envoy_api = "v3"

%type_alias {
  core = "envoy.config.core.v3"
  buf  = "envoy.extensions.filters.http.buffer.v3"
}

%let $shared = {
  timeout = 1m
  limit   = 64KiB
}

cluster "alpha" {
  # Inline comment
  connect_timeout             = 1.5s
  per_connection_buffer_limit = 1MiB
  ratio                       = 1.0
  neg                         = -42
  enabled                     = true
  nothing                     = null
  policy                      = LEAST_REQUEST
  ref                         = $shared
  msg                         = "hello\nworld"
  concat_msg                  = ("foo" "bar")
  tags                        = [
    "a",
    "b",
  ]
  meta = {
    k1 = "v1",
    k2 = 1000,
  }
  protocol_option core.HttpProtocolOptions {
    typed_config = typed buf.Buffer {
      max_request_bytes = 64KiB
    }
  }
}

cluster "beta" {
  filter "x" typed buf.Buffer {
    max_request_bytes = 1KB
  }
}
`

	srcB := `
envoy_api = "v3"

%type_alias {
  buf  = "envoy.extensions.filters.http.buffer.v3"
  core = "envoy.config.core.v3"
}

cluster "beta" {
  filter "x" typed "envoy.extensions.filters.http.buffer.v3.Buffer" {
    max_request_bytes = 1000
  }
}

cluster "alpha" {
  meta = {
    k2 = 1KB
    k1 = ("v" "1")
  }
  tags = ["a", "b"]
  concat_msg = "foobar"
  msg = """
    hello
    world
    """
  ref                         = $shared
  policy                      = LEAST_REQUEST
  nothing                     = null
  enabled                     = true
  neg                         = -42
  ratio                       = 1.00
  per_connection_buffer_limit = 1048576
  connect_timeout             = 1500ms
  protocol_option "type.googleapis.com/envoy.config.core.v3.HttpProtocolOptions" {
    typed_config = typed "envoy.extensions.filters.http.buffer.v3.Buffer" {
      max_request_bytes = 65536
    }
  }
}

%let $shared = {
  limit   = 65536,
  timeout = 60s,
}
`

	fileA := parseELL(t, "a.ell", srcA)
	fileB := parseELL(t, "b.ell", srcB)
	doc := CompareFiles(fileA, fileB)
	assertInvariants(t, doc)
	if doc.HasChanges() {
		for _, it := range doc.Items {
			if it.Change != Unchanged {
				t.Errorf("unexpected diff on item kind=%d change=%s key=%q block=%q labels=%v", it.Kind, it.Change, it.Key, it.BlockType, it.Labels)
			}
		}
		t.Fatalf("expected 0 false diffs, got stats=%+v", doc.Stats)
	}
	if doc.LeftAliases["core"] != "envoy.config.core.v3" || doc.RightAliases["buf"] != "envoy.extensions.filters.http.buffer.v3" {
		t.Fatalf("unexpected aliases: left=%v right=%v", doc.LeftAliases, doc.RightAliases)
	}
}

func TestCompareFilesTypeAliasUnaliasedBlockMatch(t *testing.T) {
	// A uses %type_alias + qualified labels; B uses fully-qualified strings without %type_alias.
	// The %type_alias block itself is Removed, while the typed block, folded block, and inline block are Unchanged!
	srcA := `
%type_alias {
  core = "envoy.config.core.v3"
}

typed core.ConfigSource {
  resource_api_version = V3
}

cluster "c" {
  filter "f" typed core.ConfigSource {
    typed_config = typed core.DataSource {
      inline_string = "ok"
    }
  }
}
`
	srcB := `
typed "envoy.config.core.v3.ConfigSource" {
  resource_api_version = V3
}

cluster "c" {
  filter "f" typed "type.googleapis.com/envoy.config.core.v3.ConfigSource" {
    typed_config = typed ".envoy.config.core.v3.DataSource" {
      inline_string = "ok"
    }
  }
}
`
	doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
	assertInvariants(t, doc)
	if doc.Stats.Removed != 1 || doc.Stats.Added != 0 || doc.Stats.Modified != 0 || doc.Stats.Unchanged != 2 {
		t.Fatalf("expected only %%type_alias Removed and 2 Unchanged blocks, got stats=%+v", doc.Stats)
	}
	if doc.Items[0].BlockType != "%type_alias" || doc.Items[0].Change != Removed {
		t.Fatalf("expected Items[0] to be Removed %%type_alias, got %+v", doc.Items[0])
	}
}

func TestCompareFilesTopLevelAndNestedCRUDAndDisplayOrder(t *testing.T) {
	srcA := `
envoy_api = "v3"

%let $a = 10
%let $removed_let = "bye"

cluster "first" {
  connect_timeout = 1s
  lb_policy       = ROUND_ROBIN
  meta = {
    keep = "yes",
    drop = "no",
    chg  = 1,
  }
  src = file("/old.crt")
}

cluster "removed_mid" {
  connect_timeout = 2s
}

cluster "last" {
  connect_timeout = 3s
}
`
	srcB := `
envoy_api = "v3"

%let $a = 20
%let $added_let = "hi"

cluster "first" {
  connect_timeout = 1s
  lb_policy       = LEAST_REQUEST
  new_attr        = true
  meta = {
    keep  = "yes",
    chg   = 2,
    extra = 3,
  }
  src = file("/new.crt")
}

cluster "last" {
  connect_timeout = 3s
}

cluster "added_end" {
  connect_timeout = 4s
}
`

	doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
	assertInvariants(t, doc)
	if !doc.HasChanges() {
		t.Fatalf("expected changes")
	}

	// Verify deterministic display order:
	// cluster "removed_mid" must be spliced immediately before cluster "last" (its next surviving sibling in A).
	var names []string
	for _, it := range doc.Items {
		switch it.Kind {
		case ItemAttribute:
			names = append(names, fmt.Sprintf("attr:%s(%s)", it.Key, it.Change))
		case ItemLetDecl:
			names = append(names, fmt.Sprintf("let:%s(%s)", it.VarName, it.Change))
		case ItemBlock:
			lbl := ""
			if len(it.Labels) > 0 {
				lbl = ":" + it.Labels[0]
			}
			names = append(names, fmt.Sprintf("blk:%s%s(%s)", it.BlockType, lbl, it.Change))
		}
	}
	wantOrder := []string{
		"attr:envoy_api(unchanged)",
		"let:a(modified)",
		"let:added_let(added)",
		"let:removed_let(removed)",
		"blk:cluster:first(modified)",
		"blk:cluster:removed_mid(removed)",
		"blk:cluster:last(unchanged)",
		"blk:cluster:added_end(added)",
	}
	if strings.Join(names, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("display order mismatch:\n got: %v\nwant: %v", names, wantOrder)
	}

	// Verify CallExpr args diff on `src = file("/old.crt")` -> `file("/new.crt")`.
	firstBlk := doc.Items[4]
	var srcAttr *ItemDiff
	for _, ch := range firstBlk.Children {
		if ch.Kind == ItemAttribute && ch.Key == "src" {
			srcAttr = ch
		}
	}
	if srcAttr == nil || srcAttr.Change != Modified || srcAttr.ValueDiff == nil || srcAttr.ValueDiff.Kind != ExprCall {
		t.Fatalf("expected modified CallExpr for src, got %+v", srcAttr)
	}
	if srcAttr.ValueDiff.Callee != "file" || len(srcAttr.ValueDiff.Args) != 1 || srcAttr.ValueDiff.Args[0].Change != Modified {
		t.Fatalf("expected CallExpr with 1 modified arg, got %+v", srcAttr.ValueDiff)
	}

	// Verify Stats:
	// Added: $added_let (1), new_attr (1), meta.extra (1), cluster "added_end" (1) => 4
	// Removed: $removed_let (1), meta.drop (1), cluster "removed_mid" (1) => 3
	// Modified: $a (1), lb_policy (1), meta.chg (1), src arg[0] (1) => 4
	if doc.Stats.Added != 4 || doc.Stats.Removed != 3 || doc.Stats.Modified != 4 {
		t.Fatalf("unexpected stats: got %+v, want Added=4 Removed=3 Modified=4", doc.Stats)
	}
}

func TestCompareFilesOrderSensitiveFilterPipelines(t *testing.T) {
	t.Run("http_filters reorder detected", func(t *testing.T) {
		srcA := `
http_filters {
  filter "envoy.filters.http.cors" {}
  filter "envoy.filters.http.router" {}
}
`
		srcB := `
http_filters {
  filter "envoy.filters.http.router" {}
  filter "envoy.filters.http.cors" {}
}
`
		doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
		assertInvariants(t, doc)
		if !doc.HasChanges() {
			t.Fatalf("expected http_filters reorder to be detected as structural change")
		}
		if doc.Stats.Added != 1 || doc.Stats.Removed != 1 {
			t.Fatalf("expected 1 Added + 1 Removed for swapped http_filters, got %+v", doc.Stats)
		}
	})

	t.Run("listener filter pipeline reorder detected but keyed attrs ignore order", func(t *testing.T) {
		srcA := `
listener "l" {
  address = "0.0.0.0:8080"
  tls_inspector {}
  http_inspector {}
  filter_chain "fc1" {}
}
`
		srcB := `
listener "l" {
  filter_chain "fc1" {}
  http_inspector {}
  tls_inspector {}
  address = "0.0.0.0:8080"
}
`
		doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
		assertInvariants(t, doc)
		if !doc.HasChanges() {
			t.Fatalf("expected listener filter reorder to be detected")
		}
		if doc.Stats.Added != 1 || doc.Stats.Removed != 1 || doc.Stats.Modified != 0 {
			t.Fatalf("expected only listener filter reorder (1 Added, 1 Removed), got %+v", doc.Stats)
		}

		// Keeping listener filter order while swapping address & filter_chain -> 0 changes!
		srcC := `
listener "l" {
  filter_chain "fc1" {}
  tls_inspector {}
  address = "0.0.0.0:8080"
  http_inspector {}
}
`
		docC := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "c.ell", srcC))
		assertInvariants(t, docC)
		if docC.HasChanges() {
			t.Fatalf("expected 0 changes when only keyed items move around preserved listener filter order, got %+v", docC.Stats)
		}
	})

	t.Run("network filter pipeline reorder inside filter_chain detected", func(t *testing.T) {
		srcA := `
filter_chain {
  network_filter "sni" {}
  tcp_proxy { cluster = "c" }
}
`
		srcB := `
filter_chain {
  tcp_proxy { cluster = "c" }
  network_filter "sni" {}
}
`
		doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
		assertInvariants(t, doc)
		if !doc.HasChanges() {
			t.Fatalf("expected network filter reorder inside filter_chain to be detected")
		}
		if doc.Stats.Added != 1 || doc.Stats.Removed != 1 {
			t.Fatalf("expected 1 Added + 1 Removed, got %+v", doc.Stats)
		}
	})

	t.Run("ListExpr reorder detected", func(t *testing.T) {
		srcA := `alpn_protocols = ["h2", "http/1.1"]`
		srcB := `alpn_protocols = ["http/1.1", "h2"]`
		doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
		assertInvariants(t, doc)
		if !doc.HasChanges() {
			t.Fatalf("expected list reorder to be detected")
		}
	})
}

func TestCompareFilesRepeatedSiblingsAndSimilarityGapPairing(t *testing.T) {
	t.Run("1-to-2 repeated route blocks", func(t *testing.T) {
		srcA := `
virtual_host "vh" {
  domains = ["*"]
  route {
    match { prefix = "/v1/" }
    forward { cluster = "a" }
  }
}
`
		srcB := `
virtual_host "vh" {
  domains = ["*"]
  route {
    match { prefix = "/v1/" }
    forward { cluster = "a" }
  }
  route {
    match { exact = "/healthz" }
    direct_response { status = 200 }
  }
}
`
		doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
		assertInvariants(t, doc)
		if !doc.HasChanges() || doc.Stats.Added != 1 || doc.Stats.Removed != 0 || doc.Stats.Modified != 0 {
			t.Fatalf("expected 1 Added route, got %+v", doc.Stats)
		}
	})

	t.Run("object list gap pairing: shared keys paired vs 0-similarity removed+added", func(t *testing.T) {
		srcA := `
allow_paths = [
  { exact = "/ready" },
  { prefix = "/stats" },
  { exact = "/healthcheck/fail" },
  { exact = "/a" },
]
`
		srcB := `
allow_paths = [
  { exact = "/readyz" },
  { prefix = "/statsz" },
  { exact = "/healthcheck/fail" },
  { prefix = "/b" },
]
`
		doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
		assertInvariants(t, doc)
		elems := doc.Items[0].ValueDiff.Elements
		// Expect:
		// [0] Modified { exact = "/ready" -> "/readyz" }
		// [1] Modified { prefix = "/stats" -> "/statsz" }
		// [2] Unchanged { exact = "/healthcheck/fail" }
		// [3] Removed { exact = "/a" }
		// [4] Added { prefix = "/b" }
		if len(elems) != 5 {
			t.Fatalf("expected 5 element diffs, got %d", len(elems))
		}
		if elems[0].Change != Modified || elems[0].Kind != ExprObject || len(elems[0].Entries) != 1 || elems[0].Entries[0].Key != "exact" {
			t.Fatalf("elems[0] expected Modified Object(exact), got %+v", elems[0])
		}
		if elems[1].Change != Modified || elems[1].Kind != ExprObject || len(elems[1].Entries) != 1 || elems[1].Entries[0].Key != "prefix" {
			t.Fatalf("elems[1] expected Modified Object(prefix), got %+v", elems[1])
		}
		if elems[2].Change != Unchanged {
			t.Fatalf("elems[2] expected Unchanged, got %+v", elems[2])
		}
		if elems[3].Change != Removed || elems[4].Change != Added {
			t.Fatalf("elems[3..4] expected Removed then Added for 0-similarity objects, got %s, %s", elems[3].Change, elems[4].Change)
		}
	})

	t.Run("single-element scalar gap pairing vs multi-element scalar gap", func(t *testing.T) {
		// Single-element gap -> paired as Modified scalar.
		doc1 := CompareFiles(
			parseELL(t, "a.ell", `items = ["a", "old", "c"]`),
			parseELL(t, "b.ell", `items = ["a", "new", "c"]`),
		)
		assertInvariants(t, doc1)
		elems1 := doc1.Items[0].ValueDiff.Elements
		if len(elems1) != 3 || elems1[1].Change != Modified {
			t.Fatalf("expected single scalar gap to pair as Modified, got len=%d change=%v", len(elems1), elems1)
		}

		// Multi-element scalar gap -> Removed then Added (not paired).
		doc2 := CompareFiles(
			parseELL(t, "a.ell", `items = ["a", "x", "y", "c"]`),
			parseELL(t, "b.ell", `items = ["a", "p", "q", "c"]`),
		)
		assertInvariants(t, doc2)
		elems2 := doc2.Items[0].ValueDiff.Elements
		if len(elems2) != 6 || elems2[1].Change != Removed || elems2[2].Change != Removed || elems2[3].Change != Added || elems2[4].Change != Added {
			t.Fatalf("expected multi scalar gap to emit 2 Removed + 2 Added, got len=%d", len(elems2))
		}
	})

	t.Run("route similarity prefers matching route match prefix", func(t *testing.T) {
		srcA := `
virtual_host "vh" {
  route {
    match { prefix = "/v1/" }
    forward {
      cluster = "c1"
      timeout = 5s
    }
  }
  route {
    match { exact = "/healthz" }
    direct_response { status = 200 }
  }
}
`
		srcB := `
virtual_host "vh" {
  route {
    match { prefix = "/v1/" }
    forward {
      cluster = "c1"
      timeout = 10s
    }
  }
  route {
    match { exact = "/healthz" }
    direct_response { status = 204 }
  }
}
`
		doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
		assertInvariants(t, doc)
		if doc.Stats.Modified != 2 || doc.Stats.Added != 0 || doc.Stats.Removed != 0 {
			t.Fatalf("expected both routes paired and recursively diffed (Modified=2), got %+v", doc.Stats)
		}
	})
}

func TestCompareFilesBodyRefHeaderChangedAndInlineBlockTransitions(t *testing.T) {
	t.Run("Block BodyRef transitions", func(t *testing.T) {
		// $a -> $a (Unchanged)
		docSame := CompareFiles(
			parseELL(t, "a.ell", `circuit_breakers $cb`),
			parseELL(t, "b.ell", `circuit_breakers $cb`),
		)
		assertInvariants(t, docSame)
		if docSame.HasChanges() || docSame.Items[0].LeftBodyRef != "cb" || docSame.Items[0].RightBodyRef != "cb" {
			t.Fatalf("expected Unchanged $cb, got %+v", docSame.Items[0])
		}

		// $a -> $b (Modified, Children nil)
		docRefChange := CompareFiles(
			parseELL(t, "a.ell", `circuit_breakers $cb1`),
			parseELL(t, "b.ell", `circuit_breakers $cb2`),
		)
		assertInvariants(t, docRefChange)
		it := docRefChange.Items[0]
		if it.Change != Modified || it.Children != nil || it.LeftBodyRef != "cb1" || it.RightBodyRef != "cb2" {
			t.Fatalf("expected Modified $cb1->$cb2 with Children==nil, got %+v", it)
		}
		if docRefChange.Stats.Modified != 1 {
			t.Fatalf("expected Modified=1, got %+v", docRefChange.Stats)
		}

		// $a -> { ... } (Modified, Children nil)
		docRefToInline := CompareFiles(
			parseELL(t, "a.ell", `circuit_breakers $cb1`),
			parseELL(t, "b.ell", `circuit_breakers { default { max_connections = 10 } }`),
		)
		assertInvariants(t, docRefToInline)
		it2 := docRefToInline.Items[0]
		if it2.Change != Modified || it2.Children != nil || it2.LeftBodyRef != "cb1" || it2.RightBodyRef != "" {
			t.Fatalf("expected Modified $cb1->{...} with Children==nil, got %+v", it2)
		}
	})

	t.Run("Block HeaderChanged with recursive Children diff", func(t *testing.T) {
		srcA := `
filter "x" typed "acme.v1.Config" {
  keep = true
  rate = 10
}
`
		srcB := `
filter "x" typed "acme.v2.Config" {
  keep = true
  rate = 20
}
`
		doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
		assertInvariants(t, doc)
		it := doc.Items[0]
		if it.Change != Modified || !it.HeaderChanged || len(it.Children) != 2 {
			t.Fatalf("expected Modified with HeaderChanged=true and 2 children, got %+v", it)
		}
		if it.Children[0].Change != Unchanged || it.Children[1].Change != Modified {
			t.Fatalf("expected children [Unchanged, Modified], got [%s, %s]", it.Children[0].Change, it.Children[1].Change)
		}
		if doc.Stats.Modified != 2 {
			t.Fatalf("expected Stats.Modified=2 (header + rate), got %+v", doc.Stats)
		}
	})

	t.Run("InlineBlockExpr type change and BodyRef form change", func(t *testing.T) {
		// Type label change -> wholesale Modified, Children == nil.
		docTypeChg := CompareFiles(
			parseELL(t, "a.ell", `cfg = typed "acme.v1.A" { x = 1 }`),
			parseELL(t, "b.ell", `cfg = typed "acme.v2.B" { x = 1 }`),
		)
		assertInvariants(t, docTypeChg)
		vd := docTypeChg.Items[0].ValueDiff
		if vd.Kind != ExprInlineBlock || vd.Change != Modified || vd.Children != nil {
			t.Fatalf("expected wholesale Modified InlineBlockExpr with Children==nil, got %+v", vd)
		}

		// InlineBlockExpr BodyRef -> inline body: wholesale Modified, Children == nil.
		docFormChg := CompareFiles(
			parseELL(t, "a.ell", `cfg = typed "acme.v1.A" $ref`),
			parseELL(t, "b.ell", `cfg = typed "acme.v1.A" { x = 1 }`),
		)
		assertInvariants(t, docFormChg)
		vd2 := docFormChg.Items[0].ValueDiff
		if vd2.Kind != ExprInlineBlock || vd2.Change != Modified || vd2.Children != nil || vd2.LeftBodyRef != "ref" || vd2.RightBodyRef != "" {
			t.Fatalf("expected wholesale Modified InlineBlockExpr for BodyRef->inline, got %+v", vd2)
		}

		// InlineBlockExpr same resolved type, both inline -> recursively diffed Children!
		docRec := CompareFiles(
			parseELL(t, "a.ell", `
%type_alias { acme = "acme.v1" }
cfg = typed acme.A {
  x = 1
  y = 2
}
`),
			parseELL(t, "b.ell", `
%type_alias { acme = "acme.v1" }
cfg = typed "acme.v1.A" {
  x = 1
  y = 3
}
`),
		)
		assertInvariants(t, docRec)
		vd3 := docRec.Items[1].ValueDiff
		if vd3.Kind != ExprInlineBlock || vd3.Change != Modified || len(vd3.Children) != 2 {
			t.Fatalf("expected recursive InlineBlockExpr diff with 2 children, got %+v", vd3)
		}
	})

	t.Run("CallExpr callee or arity change is wholesale replacement", func(t *testing.T) {
		docCallee := CompareFiles(
			parseELL(t, "a.ell", `v = file("/a")`),
			parseELL(t, "b.ell", `v = inline("/a")`),
		)
		assertInvariants(t, docCallee)
		if vd := docCallee.Items[0].ValueDiff; vd.Kind != ExprCall || vd.Change != Modified || vd.Args != nil {
			t.Fatalf("expected wholesale CallExpr on callee change, got %+v", vd)
		}

		docArity := CompareFiles(
			parseELL(t, "a.ell", `v = sds("a")`),
			parseELL(t, "b.ell", `v = sds("a", "b")`),
		)
		assertInvariants(t, docArity)
		if vd := docArity.Items[0].ValueDiff; vd.Kind != ExprCall || vd.Change != Modified || vd.Args != nil {
			t.Fatalf("expected wholesale CallExpr on arity change, got %+v", vd)
		}
	})
}

func TestCompareFilesDepthGuardAndLargeListLCSSafety(t *testing.T) {
	t.Run("depth guard prevents stack overflow beyond maxDiffDepth", func(t *testing.T) {
		buildDeep := func(depth int, leaf string) *syntax.File {
			var cur syntax.Item = &syntax.Attribute{
				Key:   syntax.Token{Kind: syntax.TokenIdent, Raw: "leaf"},
				Value: &syntax.LiteralExpr{Kind: syntax.LiteralString, StrVal: leaf},
			}
			for i := 0; i < depth; i++ {
				cur = &syntax.Block{
					Type:  syntax.Token{Kind: syntax.TokenIdent, Raw: "b"},
					Items: []syntax.Item{cur},
				}
			}
			return &syntax.File{Items: []syntax.Item{cur}}
		}

		// Same deep tree (depth 140) -> Unchanged.
		aSame := buildDeep(140, "x")
		bSame := buildDeep(140, "x")
		docSame := CompareFiles(aSame, bSame)
		assertInvariants(t, docSame)
		if docSame.HasChanges() {
			t.Fatalf("expected identical depth-140 tree to be Unchanged")
		}

		// Differing leaf at depth 140 -> Modified, stops recursing at maxDiffDepth.
		bDiff := buildDeep(140, "y")
		docDiff := CompareFiles(aSame, bDiff)
		assertInvariants(t, docDiff)
		if !docDiff.HasChanges() || docDiff.Stats.Modified != 1 {
			t.Fatalf("expected Modified=1 for depth-140 diff, got %+v", docDiff.Stats)
		}

		// Verify recursion depth bounded at maxDiffDepth.
		depthSeen := 0
		cur := docDiff.Items[0]
		for cur != nil && len(cur.Children) > 0 {
			depthSeen++
			cur = cur.Children[0]
		}
		if depthSeen > maxDiffDepth {
			t.Fatalf("diff recursion exceeded maxDiffDepth: depthSeen=%d > %d", depthSeen, maxDiffDepth)
		}
	})

	t.Run("large list (>500 differing elements) respects LCS safety bound", func(t *testing.T) {
		const n = 550 // 550 * 550 = 302_500 > maxLCSCells (250_000)
		var sbA, sbB strings.Builder
		sbA.WriteString("items = [\n")
		sbB.WriteString("items = [\n")
		sbA.WriteString("  \"prefix\",\n")
		sbB.WriteString("  \"prefix\",\n")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&sbA, "  \"a_%d\",\n", i)
			fmt.Fprintf(&sbB, "  \"b_%d\",\n", i)
		}
		sbA.WriteString("  \"suffix\",\n]\n")
		sbB.WriteString("  \"suffix\",\n]\n")

		doc := CompareFiles(parseELL(t, "a.ell", sbA.String()), parseELL(t, "b.ell", sbB.String()))
		assertInvariants(t, doc)
		if !doc.HasChanges() {
			t.Fatalf("expected changes in large list")
		}
		// Prefix & suffix should still be stripped as Unchanged!
		elems := doc.Items[0].ValueDiff.Elements
		if elems[0].Change != Unchanged || elems[len(elems)-1].Change != Unchanged {
			t.Fatalf("expected prefix and suffix Unchanged, got first=%s last=%s", elems[0].Change, elems[len(elems)-1].Change)
		}
	})
}

func TestCompareFilesTrackedCorpusGateway(t *testing.T) {
	path := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases", "gateway.ell")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read tracked fixture %s: %v", path, err)
	}
	fileA := parseELL(t, path, string(raw))

	// Self-comparison must have 0 changes.
	selfDoc := CompareFiles(fileA, fileA)
	assertInvariants(t, selfDoc)
	if selfDoc.HasChanges() {
		t.Fatalf("self-diff of gateway.ell produced changes: %+v", selfDoc.Stats)
	}

	// Mutated copy: change connect_timeout (2s -> 5s), change max_request_bytes (1MiB -> 2MiB), add a cluster.
	mutated := strings.Replace(string(raw), "connect_timeout = 2s", "connect_timeout = 5s", 1)
	mutated = strings.Replace(mutated, "max_request_bytes = 1MiB", "max_request_bytes = 2MiB", 1)
	mutated += "\ncluster \"canary_api\" {\n  type = STRICT_DNS\n  connect_timeout = 1s\n}\n"
	fileB := parseELL(t, "gateway-mutated.ell", mutated)

	doc := CompareFiles(fileA, fileB)
	assertInvariants(t, doc)
	if !doc.HasChanges() {
		t.Fatalf("expected changes on mutated gateway.ell")
	}
	if doc.Stats.Added != 1 || doc.Stats.Removed != 0 || doc.Stats.Modified != 2 {
		t.Fatalf("expected Added=1 Removed=0 Modified=2 on mutated gateway.ell, got %+v", doc.Stats)
	}
}

func TestCompareFilesOptionalEgress1VsEgress2(t *testing.T) {
	p1 := filepath.Join("..", "..", "egress-1.ell")
	p2 := filepath.Join("..", "..", "egress-2.ell")
	if _, err := os.Stat(p1); err != nil {
		t.Skipf("optional fixture %s not present: %v", p1, err)
	}
	if _, err := os.Stat(p2); err != nil {
		t.Skipf("optional fixture %s not present: %v", p2, err)
	}
	raw1, err := os.ReadFile(p1)
	if err != nil {
		t.Fatalf("read %s: %v", p1, err)
	}
	raw2, err := os.ReadFile(p2)
	if err != nil {
		t.Fatalf("read %s: %v", p2, err)
	}

	doc := CompareFiles(parseELL(t, p1, string(raw1)), parseELL(t, p2, string(raw2)))
	assertInvariants(t, doc)
	if !doc.HasChanges() {
		t.Fatalf("expected structural changes between egress-1.ell and egress-2.ell")
	}
	if doc.Stats.Modified != 3 || doc.Stats.Added != 0 || doc.Stats.Removed != 0 {
		t.Fatalf("expected exact 3 leaf modifications (/ready->/readyz, /stats->/statsz, require_client_certificate true->false), got %+v", doc.Stats)
	}
}

func TestCompareFilesAdditionalEdgeCases(t *testing.T) {
	t.Run("BlockBodyExpr inside %let declaration diffs children", func(t *testing.T) {
		srcA := `
%let $cb = {
  default {
    max_connections = 100
    max_requests    = 200
  }
  removed_key = true
}
`
		srcB := `
%let $cb = {
  default {
    max_connections = 100
    max_requests    = 500
  }
  added_key = false
}
`
		doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
		assertInvariants(t, doc)
		if doc.Stats.Modified != 1 || doc.Stats.Added != 1 || doc.Stats.Removed != 1 {
			t.Fatalf("expected Modified=1 Added=1 Removed=1, got %+v", doc.Stats)
		}
		if doc.Items[0].LetDiff == nil || doc.Items[0].LetDiff.Kind != ExprBlockBody || len(doc.Items[0].LetDiff.Children) != 3 {
			t.Fatalf("expected ExprBlockBody with 3 child diffs, got %+v", doc.Items[0].LetDiff)
		}
	})

	t.Run("InlineBlockExpr and CallExpr similarity gap-pairing inside list", func(t *testing.T) {
		srcA := `
%type_alias { core = "envoy.config.core.v3" }
items = [
  typed core.DataSource { inline_string = "a" },
  sds("cert_a", typed core.ConfigSource { resource_api_version = V3 }),
]
`
		srcB := `
%type_alias { core = "envoy.config.core.v3" }
items = [
  typed "envoy.config.core.v3.DataSource" { inline_string = "b" },
  sds("cert_a", typed "envoy.config.core.v3.ConfigSource" { resource_api_version = AUTO }),
]
`
		doc := CompareFiles(parseELL(t, "a.ell", srcA), parseELL(t, "b.ell", srcB))
		assertInvariants(t, doc)
		elems := doc.Items[1].ValueDiff.Elements
		if len(elems) != 2 {
			t.Fatalf("expected 2 paired elements, got %d", len(elems))
		}
		if elems[0].Change != Modified || elems[0].Kind != ExprInlineBlock || len(elems[0].Children) != 1 {
			t.Fatalf("expected elems[0] recursively diffed InlineBlockExpr, got %+v", elems[0])
		}
		if elems[1].Change != Modified || elems[1].Kind != ExprCall || len(elems[1].Args) != 2 {
			t.Fatalf("expected elems[1] recursively diffed CallExpr, got %+v", elems[1])
		}
		if elems[1].Args[0].Change != Unchanged || elems[1].Args[1].Change != Modified {
			t.Fatalf("expected sds arg0 Unchanged, arg1 Modified; got %s, %s", elems[1].Args[0].Change, elems[1].Args[1].Change)
		}
	})

	t.Run("float NaN and negative zero normalization", func(t *testing.T) {
		mkFloat := func(v float64) *syntax.File {
			return &syntax.File{
				Items: []syntax.Item{
					&syntax.Attribute{
						Key:   syntax.Token{Kind: syntax.TokenIdent, Raw: "x"},
						Value: &syntax.LiteralExpr{Kind: syntax.LiteralFloat, FloatVal: v},
					},
				},
			}
		}
		docNaN := CompareFiles(mkFloat(math.NaN()), mkFloat(math.NaN()))
		assertInvariants(t, docNaN)
		if docNaN.HasChanges() {
			t.Fatalf("expected NaN == NaN")
		}
		negZero := math.Copysign(0, -1)
		docZero := CompareFiles(mkFloat(negZero), mkFloat(0.0))
		assertInvariants(t, docZero)
		if docZero.HasChanges() {
			t.Fatalf("expected -0.0 == +0.0")
		}
	})

	t.Run("BadItem and BadExpr do not panic and satisfy invariants", func(t *testing.T) {
		fA, _ := syntax.Parse("badA.ell", []byte("@@@ invalid\nx = 1\n"))
		fB, _ := syntax.Parse("badB.ell", []byte("@@@ different\nx = 2\n"))
		doc := CompareFiles(fA, fB)
		assertInvariants(t, doc)
		if !doc.HasChanges() {
			t.Fatalf("expected changes between differing bad files")
		}
	})

	t.Run("tracked corpus raw_nested_and_merge.ell self-diff has 0 changes", func(t *testing.T) {
		path := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases", "raw_nested_and_merge.ell")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		f := parseELL(t, path, string(raw))
		doc := CompareFiles(f, f)
		assertInvariants(t, doc)
		if doc.HasChanges() {
			t.Fatalf("self-diff of raw_nested_and_merge.ell had changes: %+v", doc.Stats)
		}
	})
}
