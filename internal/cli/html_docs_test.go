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
	"github.com/envoy-little-lang/ell/internal/envoyver"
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
	Text     string
	Lang     string
	Type     string
	Field    string
	EnumVal  string
	Present  string
	Sugar    string
	SugarVal string
	HasSugar bool
}

var (
	hasDocSpanRe = regexp.MustCompile(`<span class="([^"]*\bhas-doc\b[^"]*)"([^>]*)>([^<]*)</span>`)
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
		classes := " " + m[1] + " "
		attrs := m[2]
		text := html.UnescapeString(m[3])
		sp := extractedDocSpan{
			Text:     text,
			HasSugar: strings.Contains(classes, " has-sugar "),
		}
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
			case "data-doc-sugar":
				sp.Sugar = v
			case "data-doc-sugar-val":
				sp.SugarVal = v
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

// 4. Message token opens Cluster view with Only set toggle and pinned Envoy docs link.
const clusterTok = code.querySelector('.has-doc[data-doc-type="envoy.config.cluster.v3.Cluster"]');
assert(clusterTok, "expected Cluster token");
clusterTok.click();
assert(docDrawerTitle.textContent === "Cluster", "expected Cluster title");
const expectedEnvoyDocsVer = ` + "`" + envoyver.EnvoyDocsVersion + "`" + `;
const parsedDocs = JSON.parse(doc.getElementById("ell-protodocs").textContent);
assert(
  parsedDocs.envoy_docs_version === expectedEnvoyDocsVer,
  "expected envoy_docs_version=" + expectedEnvoyDocsVer + ", got " + parsedDocs.envoy_docs_version
);
const fileMetaLink = docDrawerBody.querySelector(".doc-file-meta a.doc-link");
assert(fileMetaLink, "expected external Envoy API docs link in Cluster footer");
assert(
  fileMetaLink.getAttribute("href") === "https://www.envoyproxy.io/docs/envoy/" + expectedEnvoyDocsVer + "/api-v3/config/cluster/v3/cluster.proto.html",
  "unexpected Envoy API docs href: " + fileMetaLink.getAttribute("href")
);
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

func TestSugarDocsReferentialIntegrity(t *testing.T) {
	docs, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("protodocs.Bundled: %v", err)
	}
	if len(ellSugarDocs) == 0 {
		t.Fatal("ellSugarDocs is empty")
	}

	validKinds := map[string]bool{
		"flatten": true, "unwrap": true, "folded_header": true, "dotted_key": true,
		"alias": true, "shorthand": true, "synthetic": true, "literal": true,
	}
	validTiers := map[string]bool{"A": true, "B": true, "C": true}

	for id, sd := range ellSugarDocs {
		if sd == nil {
			t.Fatalf("ellSugarDocs[%q] is nil", id)
		}
		if sd.ID != id {
			t.Errorf("ellSugarDocs[%q].ID = %q", id, sd.ID)
		}
		if !validKinds[sd.Kind] {
			t.Errorf("ellSugarDocs[%q].Kind = %q invalid", id, sd.Kind)
		}
		if !validTiers[sd.Tier] {
			t.Errorf("ellSugarDocs[%q].Tier = %q invalid", id, sd.Tier)
		}
		if strings.TrimSpace(sd.Badge) == "" {
			t.Errorf("ellSugarDocs[%q].Badge is empty", id)
		}
		if strings.TrimSpace(sd.Summary) == "" {
			t.Errorf("ellSugarDocs[%q].Summary is empty", id)
		}
		for i, st := range sd.Path {
			if st.Type != "" && docs.Messages[st.Type] == nil && docs.Enums[st.Type] == nil {
				t.Errorf("ellSugarDocs[%q].Path[%d].Type %q not found in bundled protodocs", id, i, st.Type)
			}
		}
		for i, mp := range sd.Mappings {
			if mp.Type != "" {
				md := docs.Messages[mp.Type]
				if md == nil && docs.Enums[mp.Type] == nil {
					t.Errorf("ellSugarDocs[%q].Mappings[%d].Type %q not found in bundled protodocs", id, i, mp.Type)
				}
				if mp.Field != "" && (md == nil || md.Fields[mp.Field] == nil) {
					t.Errorf("ellSugarDocs[%q].Mappings[%d] field %s.%s not found in bundled protodocs", id, i, mp.Type, mp.Field)
				}
			}
		}
	}

	// Verify all referenced sugar IDs exist in ellSugarDocs.
	for kw, sid := range tier1TopBlockSugars {
		if ellSugarDocs[sid] == nil {
			t.Errorf("tier1TopBlockSugars[%q] = %q missing from ellSugarDocs", kw, sid)
		}
	}
	for parent, m := range tier1ChildBlockSugars {
		if docs.Messages[parent] == nil {
			t.Errorf("tier1ChildBlockSugars parent %q not found in bundled protodocs", parent)
		}
		for kw, sid := range m {
			if ellSugarDocs[sid] == nil {
				t.Errorf("tier1ChildBlockSugars[%q][%q] = %q missing from ellSugarDocs", parent, kw, sid)
			}
		}
	}
	for parent, m := range tier1AttrSugarIDs {
		if docs.Messages[parent] == nil {
			t.Errorf("tier1AttrSugarIDs parent %q not found in bundled protodocs", parent)
		}
		for attr, sid := range m {
			if ellSugarDocs[sid] == nil {
				t.Errorf("tier1AttrSugarIDs[%q][%q] = %q missing from ellSugarDocs", parent, attr, sid)
			}
		}
	}
	for langKey, ld := range ellLanguageDocs {
		if ld.Sugar != "" && ellSugarDocs[ld.Sugar] == nil {
			t.Errorf("ellLanguageDocs[%q].Sugar = %q missing from ellSugarDocs", langKey, ld.Sugar)
		}
	}

	// Verify reverse field hints reference real proto messages and fields.
	for msgName, fields := range ellFieldHints {
		md := docs.Messages[msgName]
		if md == nil {
			t.Errorf("ellFieldHints message %q not found in bundled protodocs", msgName)
			continue
		}
		for fn, hint := range fields {
			if md.Fields[fn] == nil {
				t.Errorf("ellFieldHints[%q][%q] field not found in bundled protodocs", msgName, fn)
			}
			if strings.TrimSpace(hint) == "" {
				t.Errorf("ellFieldHints[%q][%q] hint is empty", msgName, fn)
			}
		}
	}

	// Verify tier1ChildBlockTypes and tier1AttrFieldTargets resolve against bundled protodocs.
	for parent, children := range tier1ChildBlockTypes {
		if docs.Messages[parent] == nil {
			t.Errorf("tier1ChildBlockTypes parent %q not found", parent)
		}
		for kw, childType := range children {
			if docs.Messages[childType] == nil {
				t.Errorf("tier1ChildBlockTypes[%q][%q] = %q not found", parent, kw, childType)
			}
		}
	}
	for parent, attrs := range tier1AttrFieldTargets {
		if docs.Messages[parent] == nil {
			t.Errorf("tier1AttrFieldTargets parent %q not found", parent)
		}
		for attr, target := range attrs {
			md := docs.Messages[target.Type]
			if md == nil || md.Fields[target.Field] == nil {
				t.Errorf("tier1AttrFieldTargets[%q][%q] -> %s.%s not found", parent, attr, target.Type, target.Field)
			}
		}
	}
}

func TestSugarAnnotationsAndGapFixes(t *testing.T) {
	src := `envoy_api = "v3"

%type_alias {
  buffer = "envoy.extensions.filters.http.buffer.v3"
  csrf   = "envoy.extensions.filters.http.csrf.v3"
}

listener "edge" {
  address = "0.0.0.0:8443"
  additional_address = "[::]:8443"
  listener_filter "tls_inspector" {}

  filter_chain {
    match {
      server_names = ["api.example.com"]
      prefix_range { address_prefix = "10.0.0.0" prefix_len = 8 }
    }
    tls {
      certificate {
        chain             = file("/certs/api.crt")
        watched_directory = "/certs"
      }
      alpn_protocols = ["h2"]
      min_version    = TLSv1_2
    }
    http_connection_manager {
      stat_prefix         = "ingress"
      use_remote_address  = false
      stream_idle_timeout = 30s
      tracing {
        random_sampling = 10
      }
      access_log "file" { path = "/dev/stdout" }
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route "r1" {
            match { exact = "/healthz" }
            forward {
              cluster      = "be"
              host_rewrite = "internal.svc"
              retry_policy { retry_on = ["5xx", "reset"] }
              weighted_clusters {
                cluster "be" { weight = 100 }
              }
              upgrade_config "websocket" { enabled = true }
            }
            request_headers {
              add { "x-a" = "1" }
              set { "x-b" = "2" }
              header "x-c" { value = "3" }
              remove = ["x-d"]
            }
            metadata = { "envoy.lb" = { canary = true } }
          }
          route "r2" {
            match { regex = "^/v1/" }
            direct_response {
              status = 200
              body   = "ok\n"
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
        router { is_optional = true }
      }
    }
  }
}

cluster "be" {
  type                        = STATIC
  connect_timeout             = 2s
  per_connection_buffer_limit = 64KiB
  circuit_breakers {
    default { max_connections = 1024 }
    high { max_retries = 10 }
  }
  health_check { http { path = "/h" } }
  http2 {}
  eds {}
  upstream_protocol_options {}
  endpoints {
    locality {
      region = "us-west-2"
      zone   = "us-west-2a"
      weight = 5
      endpoint "10.0.1.10:8080" {
        hostname = "api-1"
        weight   = 2
      }
    }
  }
  raw {
    alt_stat_name                     = "raw_be"
    per_connection_buffer_limit_bytes = 4096
  }
}

secret "hmac" {
  generic_secret = file("/etc/hmac.key")
}

secret "stk" {
  session_ticket_keys {
    key = file("/etc/stk.key")
  }
}
`
	file, diags := syntax.Parse("sugar_all.ell", []byte(src))
	if len(diags) > 0 {
		t.Fatalf("Parse failed: %v", diags)
	}
	docs, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("Bundled: %v", err)
	}
	viewHTML := renderHTMLELLWithDocs(file, "sugar_all.ell", "dark", true, docs)
	spans := extractCodeDocSpans(t, viewHTML)

	findSpan := func(text, sugar string) *extractedDocSpan {
		for i := range spans {
			if spans[i].Text == text && spans[i].Sugar == sugar {
				return &spans[i]
			}
		}
		return nil
	}

	checks := []struct {
		text  string
		sugar string
		val   string
	}{
		{"listener", "bootstrap.listener", ""},
		{"address", "addr.tcp_string", "0.0.0.0:8443"},
		{"additional_address", "addr.additional_string", "[::]:8443"},
		{"listener_filter", "listener_filter.tls_inspector", ""},
		{"prefix_range", "filter_chain.prefix_range", ""},
		{"tls", "tls.downstream", ""},
		{"chain", "cert.chain", ""},
		{"watched_directory", "watched_directory.string", "/certs"},
		{"alpn_protocols", "tls.downstream.alpn_protocols", ""},
		{"min_version", "tls.downstream.min_version", ""},
		{"http_connection_manager", "net_filter.http_connection_manager", ""},
		{"30s", "literal.duration", "30s|30|0"},
		{"random_sampling", "tracing.random_sampling", ""},
		{"access_log", "access_log.file", ""},
		{"exact", "match.exact", ""},
		{"regex", "match.regex", ""},
		{"forward", "route.forward", ""},
		{"host_rewrite", "route.host_rewrite", ""},
		{"retry_on", "retry.retry_on_list", ""},
		{"weighted_clusters", "route.weighted_clusters", ""},
		{"upgrade_config", "route.upgrade_config", ""},
		{"request_headers", "headers.request", ""},
		{"add", "headers.add", ""},
		{"set", "headers.set", ""},
		{"header", "headers.header", ""},
		{"value", "headers.header_value", ""},
		{"remove", "headers.remove", ""},
		{"metadata", "metadata.flattened", ""},
		{"body", "direct_response.body_string", "ok\n"},
		{"filter", "folded_ext", ""},
		{"1MiB", "literal.bytesize", "1MiB|1048576|google.protobuf.UInt32Value"},
		{"numerator", "dotted_key", ""},
		{"router", "http_filter.router", ""},
		{"is_optional", "http_filter.outer_is_optional", ""},
		{"per_connection_buffer_limit", "cluster.buffer_limit", ""},
		{"64KiB", "literal.bytesize", "64KiB|65536|google.protobuf.UInt32Value"},
		{"default", "cb.default", ""},
		{"high", "cb.high", ""},
		{"http", "health_check.http", ""},
		{"http2", "cluster.http2", ""},
		{"eds", "cluster.eds", ""},
		{"upstream_protocol_options", "cluster.upstream_protocol_options", ""},
		{"endpoints", "endpoints.inline", ""},
		{"locality", "endpoints.locality", ""},
		{"region", "locality.region", ""},
		{"zone", "locality.zone", ""},
		{"endpoint", "endpoints.endpoint", "10.0.1.10:8080"},
		{"hostname", "endpoint.hostname", ""},
		{"weight", "endpoint.weight", ""},
		{"generic_secret", "secret.generic_secret", ""},
		{"key", "secret.session_ticket_key", ""},
	}
	for _, c := range checks {
		sp := findSpan(c.text, c.sugar)
		if sp == nil {
			t.Errorf("missing expected sugared span text=%q sugar=%q", c.text, c.sugar)
			continue
		}
		if !sp.HasSugar {
			t.Errorf("span text=%q sugar=%q missing .has-sugar class", c.text, c.sugar)
		}
		if c.val != "" && sp.SugarVal != c.val {
			t.Errorf("span text=%q sugar=%q SugarVal = %q, want %q", c.text, c.sugar, sp.SugarVal, c.val)
		}
	}

	// Verify unsugared raw {} fields have NO sugar annotation or .has-sugar class.
	for _, rawField := range []string{"alt_stat_name", "per_connection_buffer_limit_bytes"} {
		found := false
		for _, sp := range spans {
			if sp.Text == rawField {
				found = true
				if sp.Sugar != "" || sp.HasSugar {
					t.Errorf("raw {} field %q should not be marked as sugar: %+v", rawField, sp)
				}
			}
		}
		if !found {
			t.Errorf("raw {} field %q missing proto doc span", rawField)
		}
	}

	// Verify pruned #ell-protodocs JSON includes sugars, field_hints, and intermediate ladder messages.
	payload := extractProtoDocsPayload(t, viewHTML)
	if len(payload.Sugars) < 25 {
		t.Errorf("expected rich pruned Sugars map, got %d", len(payload.Sugars))
	}
	if payload.FieldHints["envoy.config.route.v3.RouteMatch"]["path"] != "exact" {
		t.Errorf("expected RouteMatch.path reverse ELL hint, got %+v", payload.FieldHints["envoy.config.route.v3.RouteMatch"])
	}
	for _, wantMsg := range []string{
		"envoy.config.core.v3.TransportSocket",
		"envoy.extensions.transport_sockets.tls.v3.CommonTlsContext",
		"envoy.extensions.transport_sockets.tls.v3.TlsParameters",
		"envoy.config.core.v3.HeaderValueOption",
		"envoy.config.core.v3.HeaderValue",
		"envoy.config.core.v3.SocketAddress",
		"envoy.config.core.v3.Locality",
		"envoy.config.endpoint.v3.Endpoint",
		"google.protobuf.Duration",
	} {
		if payload.Messages[wantMsg] == nil {
			t.Errorf("pruned payload missing path-ladder target message %q", wantMsg)
		}
	}
}

func TestSugarDocInspectorInteractiveDOMViewAndDiff(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node binary required for interactive DOM verification: %v", err)
	}

	src := `envoy_api = "v3"

%type_alias {
  buffer = "envoy.extensions.filters.http.buffer.v3"
  csrf   = "envoy.extensions.filters.http.csrf.v3"
}

listener "edge" {
  address = "0.0.0.0:8443"
  filter_chain {
    tls {
      certificate { chain = file("/certs/api.crt") }
      min_version = TLSv1_2
    }
    http_connection_manager {
      stat_prefix         = "ingress"
      use_remote_address  = false
      stream_idle_timeout = 30s
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route "healthz" {
            match { exact = "/healthz" }
            forward { cluster = "be" }
            request_headers {
              add { "x-gw" = "ell" }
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
        router {}
      }
    }
  }
}

cluster "be" {
  type                        = STATIC
  connect_timeout             = 2s
  per_connection_buffer_limit = 64KiB
  raw {
    alt_stat_name = "raw_be"
  }
}
`
	var viewOut, viewErr bytes.Buffer
	if c := Run(context.Background(), []string{"view", "--html"}, IO{
		Stdin:  strings.NewReader(src),
		Stdout: &viewOut,
		Stderr: &viewErr,
	}); c != ExitOK {
		t.Fatalf("view --html failed (exit %d): %s", c, viewErr.String())
	}

	tmpDir := t.TempDir()
	lPath := filepath.Join(tmpDir, "a.ell")
	rPath := filepath.Join(tmpDir, "b.ell")
	if err := os.WriteFile(lPath, []byte(strings.Replace(src, "connect_timeout             = 2s", "connect_timeout             = 5s", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	diffCode, diffOut, diffErr := runCLI([]string{"diff", "--html", lPath, rPath}, "", nil)
	if diffCode != ExitMismatch {
		t.Fatalf("diff --html exit = %d, want %d; stderr=%s", diffCode, ExitMismatch, diffErr)
	}

	const splitMarker = "// Execute the actual embedded script"
	idx := strings.Index(nodeDOMVerifierJS, splitMarker)
	if idx < 0 {
		t.Fatalf("nodeDOMVerifierJS missing marker %q", splitMarker)
	}
	harnessPrefix := nodeDOMVerifierJS[:idx]

	sugarDOMAssertionsJS := harnessPrefix + `
vm.runInNewContext(inlineScript, sandbox, { filename: "ell-doc-inspector-sugar.js" });

const code = doc.getElementById("ell-code");
const docDrawerTitle = doc.getElementById("doc-drawer-title");
const docDrawerBody = doc.getElementById("doc-drawer-body");
const btnBack = doc.getElementById("btn-doc-back");
const btnIndex = doc.getElementById("btn-doc-index");
const btnSugar = doc.getElementById("btn-sugar-highlight");

assert(btnSugar, "expected #btn-sugar-highlight toggle button");
assert(btnSugar.getAttribute("aria-pressed") === "false", "sugar highlight starts off");
assert(!code.classList.contains("sugar-highlight"), "#ell-code starts without .sugar-highlight");
btnSugar.click();
assert(btnSugar.getAttribute("aria-pressed") === "true", "clicking Highlight Sugar turns aria-pressed=true");
assert(code.classList.contains("sugar-highlight"), "clicking Highlight Sugar adds .sugar-highlight to #ell-code");
btnSugar.click();
assert(!code.classList.contains("sugar-highlight"), "second click removes .sugar-highlight");

// 1. Density C: tls (4-level flatten) — sugar card starts collapsed; badge toggles open/closed; inner details stay auto-compact.
const tlsTok = code.querySelector('.has-doc[data-doc-sugar="tls.downstream"]');
assert(tlsTok && tlsTok.classList.contains("has-sugar"), "expected sugared tls token");
tlsTok.click();
assert(docDrawerTitle.textContent === "DownstreamTlsContext", "tls opens DownstreamTlsContext");
const tlsCard = docDrawerBody.querySelector('details[data-doc-sugar-card="tls.downstream"]');
assert(tlsCard, "tls renders collapsible <details> sugar transformation card");
assert(tlsCard.getAttribute("open") === null, "tls sugar card starts collapsed by default");
assert(tlsCard.querySelector("summary.doc-sugar-head"), "tls sugar card has clickable summary header");
assert(tlsCard.textContent.indexOf("Flattens 4 levels") >= 0, "tls card shows Flattens 4 levels");
const sugarToggleBadge = docDrawerBody.querySelector("button.doc-badge-sugar");
assert(sugarToggleBadge, "expected clickable ELL sugar badge toggle");
sugarToggleBadge.click();
assert(tlsCard.open === true, "clicking ELL sugar badge expands sugar card");
sugarToggleBadge.click();
assert(tlsCard.open === false, "clicking ELL sugar badge again collapses sugar card");
sugarToggleBadge.click();
assert(tlsCard.open === true, "re-expanded sugar card for inner checks");
const tlsDetails = tlsCard.querySelectorAll("details.doc-sugar-details");
assert(tlsDetails.length === 2, "tls card has Flattened members + YAML details, got " + tlsDetails.length);
assert(tlsDetails[0].getAttribute("open") === null && tlsDetails[1].getAttribute("open") === null, "auto-compact keeps Density C details collapsed by default");
// Click intermediate path ladder link (CommonTlsContext) and navigate back.
const ladderLinks = tlsCard.querySelectorAll(".doc-sugar-ladder a.doc-link");
assert(ladderLinks.length >= 2, "expected clickable links inside tls path ladder");
ladderLinks[0].click();
assert(docDrawerTitle.textContent !== "DownstreamTlsContext", "clicking path ladder link navigates inside drawer");
btnBack.click();
assert(docDrawerTitle.textContent === "DownstreamTlsContext", "Back returns to DownstreamTlsContext");

// 2. Density B: min_version (hoisted 4 levels) — outer card starts collapsed, inner concise YAML auto-opened when expanded.
const minVerTok = code.querySelector('.has-doc[data-doc-sugar="tls.downstream.min_version"]');
assert(minVerTok, "expected min_version token");
minVerTok.click();
assert(docDrawerTitle.textContent === "TlsParameters.tls_minimum_protocol_version", "min_version opens TlsParameters.tls_minimum_protocol_version");
assert(docDrawerBody.textContent.indexOf("written as: min_version") >= 0, "shows written as: min_version chip");
const mvCard = docDrawerBody.querySelector('details[data-doc-sugar-card="tls.downstream.min_version"]');
assert(mvCard && mvCard.getAttribute("open") === null, "min_version sugar card starts collapsed by default");
const mvDetails = mvCard.querySelector("details.doc-sugar-details");
assert(mvDetails && mvDetails.getAttribute("open") !== null, "concise <=5-line YAML auto-opens inside expanded card");

// 3. Live Density B: address = "0.0.0.0:8443" (starts collapsed).
const addrTok = code.querySelector('.has-doc[data-doc-sugar="addr.tcp_string"]');
assert(addrTok, "expected address tcp shorthand token");
addrTok.click();
const addrCard = docDrawerBody.querySelector('details[data-doc-sugar-card="addr.tcp_string"]');
assert(addrCard && addrCard.getAttribute("open") === null, "address sugar card starts collapsed by default");
assert(addrCard.textContent.indexOf('"0.0.0.0"') >= 0 && addrCard.textContent.indexOf("port_value: 8443") >= 0, "address card renders live expanded YAML");

// 4. Live dotted key: filter_enabled.default_value.numerator (starts collapsed).
const dottedTok = code.querySelector('.doc-dotted-chain .has-doc[data-doc-field="numerator"]');
assert(dottedTok, "expected dotted numerator token inside .doc-dotted-chain");
dottedTok.click();
const dotCard = docDrawerBody.querySelector('details[data-doc-sugar-card="dotted_key"]');
assert(dotCard && dotCard.getAttribute("open") === null, "dotted key sugar card starts collapsed by default");
assert(dotCard.textContent.indexOf("Dotted path · 3 levels") >= 0, "dotted key renders live 3-level badge");
assert(dotCard.textContent.indexOf("default_value:") >= 0 && dotCard.textContent.indexOf("numerator:") >= 0, "dotted key renders live nested YAML");

// 5. Live folded extension header: filter "envoy.filters.http.buffer" typed buffer.Buffer (starts collapsed).
const foldedTok = code.querySelector('.has-doc[data-doc-sugar="folded_ext"]');
assert(foldedTok, "expected folded extension header token");
foldedTok.click();
const foldedCard = docDrawerBody.querySelector('details[data-doc-sugar-card="folded_ext"]');
assert(foldedCard && foldedCard.getAttribute("open") === null, "folded header sugar card starts collapsed by default");
assert(foldedCard.textContent.indexOf("envoy.filters.http.buffer") >= 0 && foldedCard.textContent.indexOf("Buffer") >= 0, "folded header renders live filter name & Buffer type");

// 6. Synthetic Density C: request_headers (standalone sugar-only view: collapsible <details>, open by default).
const reqHdrTok = code.querySelector('.has-doc[data-doc-sugar="headers.request"]');
assert(reqHdrTok, "expected request_headers token");
reqHdrTok.click();
assert(docDrawerTitle.textContent === "request_headers", "request_headers opens standalone sugar view");
const reqHdrCard = docDrawerBody.querySelector('details[data-doc-sugar-card="headers.request"]');
assert(reqHdrCard && reqHdrCard.open === true, "standalone request_headers view opens its sole sugar card by default");
docDrawerBody.querySelector("button.doc-badge-sugar").click();
assert(reqHdrCard.open === false, "standalone request_headers card is also collapsible");

// 7. Density A: exact -> RouteMatch.path (starts collapsed) + reverse ELL: exact pill in RouteMatch fields.
const exactTok = code.querySelector('.has-doc[data-doc-sugar="match.exact"]');
assert(exactTok, "expected exact token");
exactTok.click();
assert(docDrawerTitle.textContent === "RouteMatch.path", "exact opens RouteMatch.path");
const exactCard = docDrawerBody.querySelector('details[data-doc-sugar-card="match.exact"]');
assert(exactCard && exactCard.getAttribute("open") === null, "Density A alias card starts collapsed by default");
assert(docDrawerBody.querySelector(".doc-sugar-strip"), "Density A renders inline mapping strip");
const parentBtn = docDrawerBody.querySelector("button.doc-badge-type");
assert(parentBtn, "expected parent: RouteMatch badge");
parentBtn.click();
assert(docDrawerTitle.textContent === "RouteMatch", "navigates to RouteMatch");
const ellPills = docDrawerBody.querySelectorAll(".doc-ell-pill");
assert(ellPills.length > 0 && docDrawerBody.textContent.indexOf("ELL: exact") >= 0, "RouteMatch fields list displays reverse ELL: exact pill");

// 8. Option A: Automatic WKT value sugar on use_remote_address (BoolValue) starts collapsed.
const boolValTok = code.querySelector('.has-doc[data-doc-field="use_remote_address"]');
assert(boolValTok, "expected use_remote_address token");
boolValTok.click();
const wktCard = docDrawerBody.querySelector('details[data-doc-sugar-card="value_sugar"]');
assert(wktCard && wktCard.getAttribute("open") === null, "auto WKT value sugar card starts collapsed by default");
assert(wktCard.textContent.indexOf("Unwraps BoolValue") >= 0, "auto WKT card renders for BoolValue");

// 9. Option B: Clickable Duration literal (30s) & ByteSize literal (64KiB).
const durTok = code.querySelector('.has-doc[data-doc-sugar="literal.duration"]');
assert(durTok, "expected clickable duration literal token");
durTok.click();
assert(docDrawerBody.querySelector('[data-doc-sugar-card="literal.duration"]'), "duration literal renders sugar card");
assert(docDrawerBody.textContent.indexOf("seconds: 30") >= 0, "duration literal shows exact seconds: 30");

const bsTok = code.querySelector('.has-doc[data-doc-sugar="literal.bytesize"][data-doc-sugar-val="64KiB|65536|google.protobuf.UInt32Value"]');
assert(bsTok, "expected clickable 64KiB byte-size literal token");
bsTok.click();
assert(docDrawerBody.querySelector('[data-doc-sugar-card="literal.bytesize"]'), "byte-size literal renders sugar card");
assert(docDrawerBody.textContent.indexOf("65536 bytes") >= 0, "byte-size literal shows exact 65536 bytes");

// 10. Unsugared raw {} field shows NO sugar card.
const rawTok = code.querySelector('.has-doc[data-doc-field="alt_stat_name"]');
assert(rawTok && !rawTok.classList.contains("has-sugar"), "raw alt_stat_name has no .has-sugar class");
rawTok.click();
assert(docDrawerTitle.textContent === "Cluster.alt_stat_name", "raw field opens Cluster.alt_stat_name");
assert(!docDrawerBody.querySelector("[data-doc-sugar-card]"), "unsugared raw field renders no sugar card");

// 11. Docs index includes synthetic sugar (request_headers).
btnIndex.click();
assert(docDrawerBody.textContent.indexOf("request_headers") >= 0, "Docs index includes synthetic request_headers sugar");

process.exit(0);
`
	runVerifier := func(t *testing.T, mode, htmlContent string) {
		t.Helper()
		dir := t.TempDir()
		scriptPath := filepath.Join(dir, "verify_sugar_inspector.js")
		htmlPath := filepath.Join(dir, "out.html")
		if err := os.WriteFile(scriptPath, []byte(sugarDOMAssertionsJS), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(htmlPath, []byte(htmlContent), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(nodeBin, scriptPath, mode, htmlPath)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			t.Fatalf("sugar DOM verifier (%s) failed: %v\n%s", mode, err, out.String())
		}
	}

	t.Run("view_html", func(t *testing.T) {
		runVerifier(t, "file", viewOut.String())
	})
	t.Run("diff_html", func(t *testing.T) {
		runVerifier(t, "diff", diffOut)
	})
}
