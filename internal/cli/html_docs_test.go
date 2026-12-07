package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/elldiff"
	"github.com/envoy-little-lang/ell/internal/protodocs"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestDocInspectorAssetsSyntax(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node binary not available: %v", err)
	}
	assetPath := filepath.Join("assets", "doc_inspector.js")
	cmd := exec.Command(nodeBin, "--check", assetPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("node --check %s failed: %v\n%s", assetPath, err, out.String())
	}
	if strings.TrimSpace(docInspectorCSS) == "" {
		t.Fatal("embedded docInspectorCSS is empty")
	}
	if strings.TrimSpace(docInspectorJS) == "" {
		t.Fatal("embedded docInspectorJS is empty")
	}
}

type extractedDocSpan struct {
	Text    string
	Lang    string
	Type    string
	Field   string
	EnumVal string
	Present string
}

var (
	hasDocSpanRe = regexp.MustCompile(`<span class="[^"]*\bhas-doc\b[^"]*"([^>]*)>([^<]*)</span>`)
	spanAttrRe   = regexp.MustCompile(`([a-zA-Z0-9_-]+)="([^"]*)"`)
)

func extractCodeDocSpans(t *testing.T, htmlDoc string) []extractedDocSpan {
	t.Helper()
	// Restrict to the rendered code container (#ell-code) so drawer/toolbar markup is excluded.
	start := strings.Index(htmlDoc, `id="ell-code"`)
	if start < 0 {
		t.Fatal("HTML missing #ell-code element")
	}
	end := strings.Index(htmlDoc[start:], `</main>`)
	if end < 0 {
		t.Fatal("HTML missing closing </main>")
	}
	codeSection := htmlDoc[start : start+end]

	matches := hasDocSpanRe.FindAllStringSubmatch(codeSection, -1)
	out := make([]extractedDocSpan, 0, len(matches))
	for _, m := range matches {
		attrs := m[1]
		text := html.UnescapeString(m[2])
		sp := extractedDocSpan{Text: text}
		for _, am := range spanAttrRe.FindAllStringSubmatch(attrs, -1) {
			k, v := am[1], html.UnescapeString(am[2])
			switch k {
			case "data-doc-lang":
				sp.Lang = v
			case "data-doc-type":
				sp.Type = v
			case "data-doc-field":
				sp.Field = v
			case "data-doc-enum-val":
				sp.EnumVal = v
			case "data-doc-present":
				sp.Present = v
			}
		}
		out = append(out, sp)
	}
	return out
}

func makeCustomOverlayDocs(t *testing.T) *protodocs.DocIndex {
	t.Helper()
	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("acme/custom/v1/parity.proto"),
				Package: proto.String("acme.custom.v1"),
				Syntax:  proto.String("proto3"),
				MessageType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("ParityConfig"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{
								Name:     proto.String("greeting"),
								JsonName: proto.String("greeting"),
								Number:   proto.Int32(1),
								Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
						},
					},
				},
				SourceCodeInfo: &descriptorpb.SourceCodeInfo{
					Location: []*descriptorpb.SourceCodeInfo_Location{
						{Path: []int32{4, 0}, LeadingComments: proto.String(" Custom parity message doc.\n")},
						{Path: []int32{4, 0, 2, 0}, LeadingComments: proto.String(" Custom greeting field doc.\n")},
					},
				},
			},
		},
	}
	overlay, err := protodocs.ExtractFromDescriptorSet(fds, protodocs.ExtractOptions{})
	if err != nil {
		t.Fatalf("ExtractFromDescriptorSet: %v", err)
	}
	base, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("Bundled: %v", err)
	}
	return base.Merge(overlay)
}

func TestViewDiffDocsParity(t *testing.T) {
	src := `envoy_api = "v3"

%type_alias {
  core   = "envoy.config.core.v3"
  buffer = "envoy.extensions.filters.http.buffer.v3"
  csrf   = "envoy.extensions.filters.http.csrf.v3"
}

%let $cb_thresh = {
  max_connections = 1024
}

%let $cb = {
  default $cb_thresh
}

listener "edge" {
  address {
    ip   = "0.0.0.0"
    port = 443
  }
  filter_chain {
    tls {
      alpn_protocols  = ["h2", "http/1.1"]
      certificate_sds = sds("tls_cert", typed core.ConfigSource {
        path_config_source.path = "/etc/envoy/sds.yaml"
      })
    }
    http_connection_manager {
      stat_prefix         = "ingress_http"
      stream_idle_timeout = 30s
      access_log "file" {
        path = "/dev/stdout"
        log_format {
          text_format_source = inline("%START_TIME%\n")
        }
      }
      route_config {
        virtual_host "all" {
          domains = ["*"]
          route {
            match {
              exact = "/healthz"
            }
            forward {
              cluster = "backend"
            }
          }
        }
      }
      http_filters {
        filter "envoy.filters.http.buffer" typed buffer.Buffer {
          max_request_bytes = 1MiB
        }
        filter "envoy.filters.http.csrf" typed csrf.CsrfPolicy {
          filter_enabled.default_value.numerator = 100
        }
        filter "acme.parity" typed "acme.custom.v1.ParityConfig" {
          greeting = "hi"
        }
        filter "custom.unregistered" any "type.googleapis.com/acme.unknown.v1.Opaque" {
          flag = true
        }
        filter "custom.binary" any_raw "type.googleapis.com/acme.unknown.v1.Bin" {
          value_base64 = "Cg=="
        }
        router {}
      }
    }
  }
}

cluster "backend" {
  type             = STRICT_DNS
  connect_timeout  = 5s
  lb_policy        = ROUND_ROBIN
  circuit_breakers $cb
  raw {
    alt_stat_name = "be"
  }
  unknown_fields {
    field {
      number      = 999
      wire_type   = 0
      data_base64 = "AQ=="
    }
  }
}

secret "tls_cert" {
  certificate {
    certificate_chain = file("/etc/certs/cert.pem")
    private_key       = env("TLS_KEY")
  }
}
`
	docs := makeCustomOverlayDocs(t)

	parseFile := func(name, content string) *syntax.File {
		f, diags := syntax.Parse(name, []byte(content))
		if len(diags) > 0 {
			t.Fatalf("syntax.Parse(%s) diagnostics: %v", name, diags)
		}
		return f
	}

	viewFile := parseFile("parity.ell", src)
	viewHTML := renderHTMLELLWithDocs(viewFile, "parity.ell", "dark", true, docs)

	sameDiff := elldiff.CompareFiles(parseFile("left.ell", src), parseFile("right.ell", src))
	sameHTML := renderHTMLDiff(sameDiff, diffHTMLOptions{
		LeftTitle: "left.ell", RightTitle: "right.ell", ThemeName: "dark", ShowLineNumbers: true, Docs: docs,
	})

	addedDiff := elldiff.CompareFiles(parseFile("empty.ell", ""), parseFile("right.ell", src))
	addedHTML := renderHTMLDiff(addedDiff, diffHTMLOptions{
		LeftTitle: "empty.ell", RightTitle: "right.ell", ThemeName: "dark", ShowLineNumbers: true, Docs: docs,
	})

	removedDiff := elldiff.CompareFiles(parseFile("left.ell", src), parseFile("empty.ell", ""))
	removedHTML := renderHTMLDiff(removedDiff, diffHTMLOptions{
		LeftTitle: "left.ell", RightTitle: "empty.ell", ThemeName: "dark", ShowLineNumbers: true, Docs: docs,
	})

	wantSpans := extractCodeDocSpans(t, viewHTML)
	if len(wantSpans) < 30 {
		t.Fatalf("expected rich doc annotations in view HTML, got only %d", len(wantSpans))
	}
	wantPayload := extractProtoDocsPayload(t, viewHTML)
	wantJSON, err := json.Marshal(wantPayload)
	if err != nil {
		t.Fatalf("marshal view payload: %v", err)
	}

	// Spot-check that the parity fixture actually exercises language, proto, enum, dotted, and custom docs.
	if wantPayload.Messages["acme.custom.v1.ParityConfig"] == nil {
		t.Fatal("view payload missing custom ParityConfig doc")
	}
	for _, wantLang := range []string{"envoy_api", "%type_alias", "%let", "typed", "any", "any_raw", "raw", "unknown_fields", "sds", "inline", "file", "env"} {
		if wantPayload.Language[wantLang] == nil {
			t.Errorf("view payload missing language construct doc %q", wantLang)
		}
	}

	cases := []struct {
		name string
		html string
	}{
		{"diff_unchanged", sameHTML},
		{"diff_added", addedHTML},
		{"diff_removed", removedHTML},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			validateDiffHTMLDocument(t, tc.html)

			gotSpans := extractCodeDocSpans(t, tc.html)
			if !reflect.DeepEqual(gotSpans, wantSpans) {
				t.Fatalf("%s doc spans diverged from view!\ngot (%d):  %+v\nwant (%d): %+v",
					tc.name, len(gotSpans), gotSpans, len(wantSpans), wantSpans)
			}

			gotPayload := extractProtoDocsPayload(t, tc.html)
			gotJSON, err := json.Marshal(gotPayload)
			if err != nil {
				t.Fatalf("marshal %s payload: %v", tc.name, err)
			}
			if !bytes.Equal(gotJSON, wantJSON) {
				t.Errorf("%s #ell-protodocs JSON diverged from view", tc.name)
			}
		})
	}
}

func TestDiffDocsPresentUnionAndCrossSideLetFallback(t *testing.T) {
	left := `
%type_alias {
  buffer = "envoy.extensions.filters.http.buffer.v3"
}

%let $cb = {
  default {
    max_connections = 512
  }
}

listener "edge" {
  address = "0.0.0.0:443"
  filter_chain {
    http_connection_manager {
      http_filters {
        filter "f1" typed buffer.Buffer {
          max_request_bytes = 1MiB
        }
        router {}
      }
    }
  }
}

cluster "backend" {
  type            = STATIC
  connect_timeout = 2s
  lb_policy       = ROUND_ROBIN
}
`
	right := `
%type_alias {
  ratelimit = "envoy.extensions.filters.http.ratelimit.v3"
}

%let $cb = {
  default {
    max_connections = 1024
  }
}

listener "edge" {
  address = "0.0.0.0:443"
  filter_chain {
    http_connection_manager {
      http_filters {
        filter "f1" typed ratelimit.RateLimit {
          domain = "prod"
        }
        router {}
      }
    }
  }
}

cluster "backend" {
  type             = STATIC
  connect_timeout  = 2s
  alt_stat_name    = "be"
  circuit_breakers $cb
}
`
	diff := parseAndDiff(t, left, right)
	out := renderHTMLDiff(diff, diffHTMLOptions{
		LeftTitle: "left.ell", RightTitle: "right.ell", ThemeName: "dark", ShowLineNumbers: true,
	})
	validateDiffHTMLDocument(t, out)

	// 1. Modified cluster header shares context line and unions Present fields from both sides.
	wantClusterPresent := `data-doc-type="envoy.config.cluster.v3.Cluster" data-doc-present="alt_stat_name,circuit_breakers,connect_timeout,lb_policy,type"`
	if !strings.Contains(out, wantClusterPresent) {
		t.Errorf("expected unioned Cluster Present fields %q in diff HTML", wantClusterPresent)
	}

	// 2. HeaderChanged filter emits separate removed Buffer and added RateLimit headers without mixing Present fields.
	if !strings.Contains(out, `data-doc-type="envoy.extensions.filters.http.buffer.v3.Buffer" data-doc-present="max_request_bytes"`) {
		t.Errorf("expected removed Buffer header with max_request_bytes present")
	}
	if !strings.Contains(out, `data-doc-type="envoy.extensions.filters.http.ratelimit.v3.RateLimit" data-doc-present="domain"`) {
		t.Errorf("expected added RateLimit header with domain present")
	}

	// 3. Cross-side %let fallback: $cb is only referenced in Right, yet both removed (512) and added (1024)
	// lines of max_connections inside %let $cb get CircuitBreakers.Thresholds field docstrings.
	spans := extractCodeDocSpans(t, out)
	maxConnCount := 0
	for _, sp := range spans {
		if sp.Type == "envoy.config.cluster.v3.CircuitBreakers.Thresholds" && sp.Field == "max_connections" {
			maxConnCount++
		}
	}
	if maxConnCount != 2 {
		t.Errorf("expected 2 annotated max_connections tokens (removed + added via cross-side %%let fallback), got %d", maxConnCount)
	}
}

func TestResolveTypeLabelVariants(t *testing.T) {
	aliases := map[string]string{
		"core": "envoy.config.core.v3",
		"pb":   "google.protobuf",
	}
	cases := []struct {
		name string
		tok  syntax.Token
		want string
	}{
		{
			name: "quoted_full",
			tok:  syntax.Token{Kind: syntax.TokenString, Raw: `"type.googleapis.com/envoy.config.core.v3.ConfigSource"`},
			want: "envoy.config.core.v3.ConfigSource",
		},
		{
			name: "raw_string",
			tok:  syntax.Token{Kind: syntax.TokenRawString, Raw: "\"\"\"\nenvoy.config.core.v3.Node\n\"\"\""},
			want: "envoy.config.core.v3.Node",
		},
		{
			name: "qualified_alias",
			tok:  syntax.Token{Kind: syntax.TokenQualifiedIdent, Raw: `core.ConfigSource`},
			want: "envoy.config.core.v3.ConfigSource",
		},
		{
			name: "qualified_quoted_rhs",
			tok:  syntax.Token{Kind: syntax.TokenQualifiedIdent, Raw: `pb."StringValue"`},
			want: "google.protobuf.StringValue",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveTypeLabel(tc.tok, aliases); got != tc.want {
				t.Errorf("resolveTypeLabel(%s) = %q, want %q", tc.tok.Raw, got, tc.want)
			}
		})
	}
}

func TestSharedDocInspectorInteractiveDOMViewAndDiff(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node binary required for interactive DOM verification: %v", err)
	}

	leftSrc := `envoy_api = "v3"

%type_alias {
  core = "envoy.config.core.v3"
}

%let $cb = {
  default {
    max_connections = 512
  }
}

listener "edge" {
  address = "0.0.0.0:443"
  filter_chain {
    tls {
      certificate_sds = sds("tls_cert", typed core.ConfigSource {
        path_config_source.path = "/etc/envoy/sds-old.yaml"
      })
    }
    http_connection_manager {
      stat_prefix = "ingress_http"
      http_filters {
        router {}
      }
    }
  }
}

cluster "backend" {
  type             = STRICT_DNS
  connect_timeout  = 2s
  lb_policy        = ROUND_ROBIN
  circuit_breakers $cb
  raw {
    alt_stat_name = "old"
  }
}
`
	rightSrc := `envoy_api = "v3"

%type_alias {
  core = "envoy.config.core.v3"
}

%let $cb = {
  default {
    max_connections = 1024
  }
}

listener "edge" {
  address = "0.0.0.0:443"
  filter_chain {
    tls {
      certificate_sds = sds("tls_cert", typed core.ConfigSource {
        path_config_source.path = "/etc/envoy/sds-new.yaml"
      })
    }
    http_connection_manager {
      stat_prefix = "ingress_http"
      http_filters {
        router {}
      }
    }
  }
}

cluster "backend" {
  type             = STRICT_DNS
  connect_timeout  = 5s
  lb_policy        = ROUND_ROBIN
  circuit_breakers $cb
  raw {
    alt_stat_name = "new"
  }
}
`

	// Generate real CLI outputs for both `ell view --html` and `ell diff --html`.
	var viewOut, viewErr bytes.Buffer
	if c := Run(context.Background(), []string{"view", "--html"}, IO{
		Stdin:  strings.NewReader(rightSrc),
		Stdout: &viewOut,
		Stderr: &viewErr,
	}); c != ExitOK {
		t.Fatalf("view --html failed (exit %d): %s", c, viewErr.String())
	}

	tmpDir := t.TempDir()
	lPath := filepath.Join(tmpDir, "a.ell")
	rPath := filepath.Join(tmpDir, "b.ell")
	if err := os.WriteFile(lPath, []byte(leftSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rPath, []byte(rightSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	diffCode, diffOut, diffErr := runCLI([]string{"diff", "--html", lPath, rPath}, "", nil)
	if diffCode != ExitMismatch {
		t.Fatalf("diff --html exit = %d, want %d; stderr=%s", diffCode, ExitMismatch, diffErr)
	}

	// Build a shared doc-inspector DOM test script by reusing the lightweight DOM
	// parser prefix from nodeDOMVerifierJS up to vm.runInNewContext.
	const splitMarker = "// Execute the actual embedded script"
	idx := strings.Index(nodeDOMVerifierJS, splitMarker)
	if idx < 0 {
		t.Fatalf("nodeDOMVerifierJS missing marker %q", splitMarker)
	}
	harnessPrefix := nodeDOMVerifierJS[:idx]

	docInspectorAssertionsJS := harnessPrefix + `
vm.runInNewContext(inlineScript, sandbox, { filename: "ell-doc-inspector.js" });

const expectedScope = mode; // "file" for view, "diff" for diff
const code = doc.getElementById("ell-code");
const docDrawer = doc.getElementById("doc-drawer");
const docDrawerTitle = doc.getElementById("doc-drawer-title");
const docDrawerBody = doc.getElementById("doc-drawer-body");
const btnProtoDocs = doc.getElementById("btn-proto-docs");
const btnDocBack = doc.getElementById("btn-doc-back");
const btnDocIndex = doc.getElementById("btn-doc-index");
const btnDocClose = doc.getElementById("btn-doc-close");

assert(code && docDrawer && docDrawerTitle && docDrawerBody, "core doc DOM elements must exist");
assert(docDrawer.getAttribute("data-doc-scope") === expectedScope, "expected data-doc-scope=" + expectedScope + ", got " + docDrawer.getAttribute("data-doc-scope"));
assert(docDrawer.classList.contains("hidden"), "doc-drawer starts hidden");

// 1. Clicking a sym-ref link must NOT open the doc drawer.
const symRef = code.querySelector("a.sym-ref");
assert(symRef, "expected at least one sym-ref link");
symRef.click();
assert(docDrawer.classList.contains("hidden"), "clicking sym-ref link must not open doc-drawer");

// 2. Toolbar button opens Docs (N) index and filter narrows entries.
btnProtoDocs.click();
assert(!docDrawer.classList.contains("hidden"), "btn-proto-docs opens doc-drawer");
assert(docDrawerTitle.textContent.indexOf("Docs (") === 0, "expected Docs (N) title, got: " + docDrawerTitle.textContent);
const allIndexBtns = docDrawerBody.querySelectorAll(".doc-member");
assert(allIndexBtns.length > 5, "expected multiple docs entries in index");
const filterInput = docDrawerBody.querySelector("input.doc-filter");
assert(filterInput, "expected doc filter input");
filterInput.value = "typed";
filterInput.dispatchEvent(makeEvent("input"));
const filteredBtns = docDrawerBody.querySelectorAll(".doc-member");
assert(filteredBtns.length > 0 && filteredBtns.length < allIndexBtns.length, "filter narrows doc index list");

// 3. Language construct token opens lang doc view and internal lang: markdown link navigates.
const typedTok = code.querySelector('.has-doc[data-doc-lang="typed"]');
assert(typedTok, "expected .has-doc[data-doc-lang=typed] token");
typedTok.click();
assert(docDrawerTitle.textContent === "typed", "clicking typed opens typed lang doc, got: " + docDrawerTitle.textContent);
assert(typedTok.classList.contains("doc-active"), "clicked lang token gets .doc-active");
const langLink = docDrawerBody.querySelector('a.doc-link');
assert(langLink, "expected clickable cross-link inside typed lang doc");
langLink.click();
assert(docDrawerTitle.textContent !== "typed", "clicking cross-link navigates to target doc");

// 4. Message token opens Cluster view with Only set toggle.
const clusterTok = code.querySelector('.has-doc[data-doc-type="envoy.config.cluster.v3.Cluster"]');
assert(clusterTok, "expected Cluster token");
clusterTok.click();
assert(docDrawerTitle.textContent === "Cluster", "expected Cluster title");
const onlySetToggle = docDrawerBody.querySelector('[data-doc-fields-toggle="true"]');
assert(onlySetToggle && onlySetToggle.textContent.indexOf("Only set") === 0, "message token uses Only set toggle");
const fullCount = docDrawerBody.querySelectorAll(".doc-member").length;
onlySetToggle.click();
const setCount = docDrawerBody.querySelectorAll(".doc-member").length;
assert(setCount > 0 && setCount < fullCount, "Only set narrows fields list");
// Reset toggle for subsequent assertions.
docDrawerBody.querySelector('[data-doc-fields-toggle="true"]').click();

// 5. Field token opens Cluster.connect_timeout and parent badge navigates using file/diff scope noun.
const fieldTok = code.querySelector('.has-doc[data-doc-type="envoy.config.cluster.v3.Cluster"][data-doc-field="connect_timeout"]');
assert(fieldTok, "expected Cluster.connect_timeout token");
fieldTok.click();
assert(docDrawerTitle.textContent === "Cluster.connect_timeout", "expected Cluster.connect_timeout title");
const parentBadge = docDrawerBody.querySelector("button.doc-badge-type");
assert(parentBadge, "expected parent badge button");
parentBadge.click();
assert(docDrawerTitle.textContent === "Cluster", "parent badge navigates to Cluster");
const scopeToggle = docDrawerBody.querySelector('[data-doc-fields-toggle="true"]');
const wantScopeLabel = "Used in " + expectedScope;
assert(scopeToggle && scopeToggle.textContent.indexOf(wantScopeLabel) === 0, "expected toggle starting with " + wantScopeLabel + ", got: " + (scopeToggle && scopeToggle.textContent));

// 6. Enum token opens enum value view.
const enumTok = code.querySelector('.has-doc[data-doc-enum-val="STRICT_DNS"]');
assert(enumTok, "expected STRICT_DNS enum token");
enumTok.click();
assert(docDrawerTitle.textContent === "DiscoveryType.STRICT_DNS", "expected DiscoveryType.STRICT_DNS title, got: " + docDrawerTitle.textContent);

// 7. Back navigation, index button, Escape close, and close button.
assert(!btnDocBack.disabled, "btn-doc-back enabled");
btnDocBack.click();
assert(docDrawerTitle.textContent === "Cluster", "btn-doc-back returned to Cluster");
btnDocIndex.click();
assert(docDrawerTitle.textContent.indexOf("Docs (") === 0, "btn-doc-index returns to Docs index");

doc.dispatchEvent(makeEvent("keydown", { key: "Escape" }));
assert(docDrawer.classList.contains("hidden"), "Escape closes doc-drawer");
assert(!enumTok.classList.contains("doc-active"), "Escape clears .doc-active");

btnProtoDocs.click();
assert(!docDrawer.classList.contains("hidden"), "btn-proto-docs re-opens drawer");
btnDocClose.click();
assert(docDrawer.classList.contains("hidden"), "btn-doc-close closes drawer");

process.exit(0);
`

	runSharedVerifier := func(t *testing.T, scopeNoun, htmlContent string) {
		t.Helper()
		dir := t.TempDir()
		scriptPath := filepath.Join(dir, "verify_doc_inspector.js")
		htmlPath := filepath.Join(dir, "out.html")
		if err := os.WriteFile(scriptPath, []byte(docInspectorAssertionsJS), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(htmlPath, []byte(htmlContent), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(nodeBin, scriptPath, scopeNoun, htmlPath)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			t.Fatalf("shared doc-inspector DOM test (%s) failed: %v\n%s", scopeNoun, err, out.String())
		}
	}

	t.Run("view_html", func(t *testing.T) {
		runSharedVerifier(t, "file", viewOut.String())
	})
	t.Run("diff_html", func(t *testing.T) {
		runSharedVerifier(t, "diff", diffOut)
	})
}

func TestLoadProtoDocsErrors(t *testing.T) {
	if _, diags := loadProtoDocs([]string{"/nonexistent/path/to/missing.pb"}); len(diags) == 0 {
		t.Fatal("expected error diagnostic for missing descriptor set")
	}
	docs, diags := loadProtoDocs(nil)
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if docs == nil || len(docs.Messages) == 0 {
		t.Fatal("expected non-empty bundled proto docs")
	}
	// Deterministic sorted check on language docs map keys.
	keys := make([]string, 0, len(ellLanguageDocs))
	for k := range ellLanguageDocs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		t.Fatal("expected ellLanguageDocs to be populated")
	}
}
