package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/htmlview"
	"github.com/envoy-little-lang/ell/internal/protodocs"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string {
	return ansiEscapeRe.ReplaceAllString(s, "")
}

func TestViewCommandLosslessHighlightingAndThemes(t *testing.T) {
	sample := `# File header comment
envoy_api = "v3"

%type_alias {
  core             = "envoy.config.core.v3"
  set_filter_state = "envoy.extensions.filters.http.set_filter_state.v3"
}

%let $cb = {
  default {
    max_connections = 65536 # inline comment
  }
}

%let $log_fmt = (
  "[egress] "
  "code=%RESPONSE_CODE%\n"
)

listener "edge" {
  address = "0.0.0.0:443"
  filter_chain {
    tls {
      certificate_sds = sds("cert", typed core.ConfigSource {
        path_config_source.path = "/etc/envoy/sds.yaml"
        resource_api_version    = V3
      })
      require_client_certificate = true
    }
    http_connection_manager {
      stream_idle_timeout = 30s
      http_filters {
        filter "envoy.filters.http.set_filter_state" typed set_filter_state.Config {
          max_bytes = 1MiB
        }
        router {}
      }
    }
  }
}

cluster "backend" {
  type = STATIC
  circuit_breakers $cb
  format = $log_fmt
}
`

	// Verify every theme renders lossless text (stripANSI == exact input) and
	// emits ANSI sequences for comments, directives, $vars, strings, etc.
	outputs := make(map[string]string, len(viewThemeOrder))
	for _, themeName := range viewThemeOrder {
		t.Run("theme_"+themeName, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := Run(context.Background(), []string{"view", "--theme", themeName, "--color", "always"}, IO{
				Stdin:  strings.NewReader(sample),
				Stdout: &out,
				Stderr: &errBuf,
			})
			if code != exitOK {
				t.Fatalf("ell view --theme %s failed (exit %d): %s", themeName, code, errBuf.String())
			}
			got := out.String()
			if !strings.Contains(got, "\x1b[") {
				t.Fatalf("theme %s emitted no ANSI escape codes", themeName)
			}
			if plain := stripANSI(got); plain != sample {
				t.Fatalf("theme %s altered source text:\n--- got ---\n%s\n--- want ---\n%s", themeName, plain, sample)
			}
			th := viewThemes[themeName]
			for _, want := range []string{
				th.Comment + "# File header comment" + ansiReset,
				th.Directive + "%type_alias" + ansiReset,
				th.Directive + "%let" + ansiReset,
				th.VarRef + "$cb" + ansiReset,
				th.VarRef + "$log_fmt" + ansiReset,
				th.String + `"[egress] "` + ansiReset,
				th.UnitLiteral + "30s" + ansiReset,
				th.UnitLiteral + "1MiB" + ansiReset,
				th.BoolNull + "true" + ansiReset,
				th.Enum + "STATIC" + ansiReset,
				th.Function + "sds" + ansiReset,
			} {
				if !strings.Contains(got, want) {
					t.Errorf("theme %s missing expected highlighted sequence %q", themeName, want)
				}
			}
			outputs[themeName] = got
		})
	}

	// Ensure themes actually differ from each other.
	if outputs["dark"] == outputs["light"] || outputs["dark"] == outputs["monokai"] || outputs["dark"] == outputs["ansi16"] {
		t.Errorf("expected distinct ANSI outputs across themes")
	}
}

func TestViewCommandColorModesEnvLineNumbersAndErrors(t *testing.T) {
	gwPath := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases", "gateway.ell")
	gwBytes, err := os.ReadFile(gwPath)
	if err != nil {
		t.Fatalf("read gateway.ell: %v", err)
	}

	// 1. --color never -> zero ANSI escapes, exact original bytes.
	var outNever, errNever bytes.Buffer
	code := Run(context.Background(), []string{"view", "--color", "never", gwPath}, IO{
		Stdout:      &outNever,
		Stderr:      &errNever,
		StdoutIsTTY: true,
	})
	if code != exitOK {
		t.Fatalf("ell view --color never exit %d: %s", code, errNever.String())
	}
	if strings.Contains(outNever.String(), "\x1b[") {
		t.Errorf("--color never should not emit ANSI codes")
	}
	if outNever.String() != string(gwBytes) {
		t.Errorf("--color never output differed from gateway.ell")
	}

	// 2. --color auto respects StdoutIsTTY and NO_COLOR.
	var outTTY, outPipe, outNoColor bytes.Buffer
	Run(context.Background(), []string{"view", gwPath}, IO{Stdout: &outTTY, StdoutIsTTY: true})
	Run(context.Background(), []string{"view", gwPath}, IO{Stdout: &outPipe, StdoutIsTTY: false})
	Run(context.Background(), []string{"view", gwPath}, IO{
		Stdout:      &outNoColor,
		StdoutIsTTY: true,
		Env:         func(k string) string { if k == "NO_COLOR" { return "1" }; return "" },
	})
	if !strings.Contains(outTTY.String(), "\x1b[") {
		t.Errorf("--color auto with StdoutIsTTY=true should emit ANSI colors")
	}
	if strings.Contains(outPipe.String(), "\x1b[") {
		t.Errorf("--color auto with StdoutIsTTY=false should not emit ANSI colors")
	}
	if strings.Contains(outNoColor.String(), "\x1b[") {
		t.Errorf("--color auto with NO_COLOR=1 should not emit ANSI colors")
	}

	// 3. ELL_THEME env var works and --theme overrides it.
	var outEnv, outOverride bytes.Buffer
	Run(context.Background(), []string{"view", "--color", "always", gwPath}, IO{
		Stdout: &outEnv,
		Env:    func(k string) string { if k == "ELL_THEME" { return "nord" }; return "" },
	})
	Run(context.Background(), []string{"view", "--color", "always", "--theme", "monokai", gwPath}, IO{
		Stdout: &outOverride,
		Env:    func(k string) string { if k == "ELL_THEME" { return "nord" }; return "" },
	})
	if !strings.Contains(outEnv.String(), viewThemes["nord"].Directive) {
		t.Errorf("ELL_THEME=nord not applied")
	}
	if !strings.Contains(outOverride.String(), viewThemes["monokai"].Directive) {
		t.Errorf("--theme monokai did not override ELL_THEME=nord")
	}

	// 4. --line-numbers / -n adds clean line gutters and preserves content.
	var outNum bytes.Buffer
	code = Run(context.Background(), []string{"view", "-n", "--color", "never"}, IO{
		Stdin:  strings.NewReader("envoy_api = \"v3\"\n# hi\n"),
		Stdout: &outNum,
	})
	if code != exitOK {
		t.Fatalf("ell view -n exit %d", code)
	}
	wantNum := "1 │ envoy_api = \"v3\"\n2 │ # hi\n"
	if outNum.String() != wantNum {
		t.Errorf("line numbers mismatch:\ngot:\n%q\nwant:\n%q", outNum.String(), wantNum)
	}

	// 5. --list-themes lists all themes.
	var outList bytes.Buffer
	code = Run(context.Background(), []string{"view", "--list-themes", "--color", "always"}, IO{Stdout: &outList})
	if code != exitOK {
		t.Fatalf("--list-themes exit %d", code)
	}
	for _, name := range viewThemeOrder {
		if !strings.Contains(outList.String(), name) {
			t.Errorf("--list-themes missing %q", name)
		}
	}

	// 6. Unknown theme -> exitUsage (2).
	var errBad bytes.Buffer
	code = Run(context.Background(), []string{"view", "--theme", "neon_rainbow", gwPath}, IO{Stderr: &errBad})
	if code != exitUsage {
		t.Errorf("unknown theme exit = %d, want %d", code, exitUsage)
	}

	// 7. Syntax error in input: still renders highlighted output (with error styling) and returns exitError (1).
	var outErr, errDiag bytes.Buffer
	code = Run(context.Background(), []string{"view", "--color", "always"}, IO{
		Stdin:  strings.NewReader("envoy_api = ;\n"),
		Stdout: &outErr,
		Stderr: &errDiag,
	})
	if code != exitError {
		t.Errorf("syntax error view exit = %d, want %d", code, exitError)
	}
	if stripANSI(outErr.String()) != "envoy_api = ;\n" {
		t.Errorf("broken file view output not lossless: %q", stripANSI(outErr.String()))
	}
	if !strings.Contains(outErr.String(), viewThemes["dark"].Error+";"+ansiReset) {
		t.Errorf("expected invalid ';' token highlighted in error color")
	}

	// 8. Help documentation for `ell view --help`, `ell help view`, and `ell --help`.
	for _, args := range [][]string{{"view", "--help"}, {"help", "view"}, {"--help"}} {
		var hOut bytes.Buffer
		if c := Run(context.Background(), args, IO{Stdout: &hOut}); c != exitOK {
			t.Fatalf("ell %v exit %d", args, c)
		}
		if !strings.Contains(hOut.String(), "view") {
			t.Errorf("ell %v missing view documentation", args)
		}
	}
}

func TestViewHTMLStandaloneFoldingHyperlinksAndOutputFile(t *testing.T) {
	sample := `# HTML <script>alert("xss")</script> comment
envoy_api = "v3"

%type_alias {
  core = "envoy.config.core.v3"
}

%let $shared_breakers = {
  default {
    max_connections = 1024
  }
}

%let $shared_opts = [
  {
    level = 6,
    name  = 25,
  },
]

listener "edge" {
  address = "0.0.0.0:443"

  filter_chain "egress_chain" {
    tls {
      certificate_sds = sds("tls_cert", typed core.ConfigSource {
        ads                  = {}
        resource_api_version = V3
      })
      validation_sds = sds("external_undef_secret")
    }

    http_connection_manager {
      stat_prefix = "edge"
      rds { route_config_name = "main_routes" }
      http_filters { router {} }
    }
  }
}

listener "inner_mitm" {
  internal_listener {}
}

route_config "main_routes" {
  virtual_host "vh" {
    domains = ["*"]
    route {
      match { prefix = "/" }
      forward { cluster = "backend_svc" }
    }
    route {
      match { prefix = "/missing" }
      forward { cluster = "does_not_exist" }
    }
    route {
      match { prefix = "/split" }
      forward {
        weighted_clusters {
          cluster "backend_svc" { weight = 100 }
        }
      }
    }
  }
}

cluster "backend_svc" {
  type            = STATIC
  connect_timeout = 2s
  circuit_breakers $shared_breakers
  upstream_bind_config { socket_options = $shared_opts }

  endpoints {
    locality {
      endpoint {
        envoy_internal {
          server_listener_name = "inner_mitm"
        }
      }
    }
  }
}

secret "tls_cert" {
  generic_secret = inline("tok")
}
`

	// Write to atomic output file with --html --theme nord -o <path>.
	outFile := filepath.Join(t.TempDir(), "view.html")
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"view", "--html", "--theme", "nord", "-o", outFile}, IO{
		Stdin:  strings.NewReader(sample),
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if code != exitOK {
		t.Fatalf("ell view --html exit %d: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout when -o is used, got %d bytes", stdout.Len())
	}

	rawHTML, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read generated HTML: %v", err)
	}
	doc := string(rawHTML)

	// 1. Valid standalone HTML with selected theme and zero unescaped XSS.
	if !strings.HasPrefix(doc, "<!DOCTYPE html>") || !strings.Contains(doc, `data-theme="nord"`) || !strings.Contains(doc, "</html>") {
		t.Fatalf("malformed standalone HTML document")
	}
	if strings.Contains(doc, `<script>alert("xss")</script>`) {
		t.Fatalf("unescaped HTML found in comment output")
	}
	if !strings.Contains(doc, `&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;`) {
		t.Errorf("expected escaped comment HTML")
	}

	// 2. Collapsible fold containers and controls.
	for _, want := range []string{
		`class="fold-wrap"`,
		`class="fold-btn"`,
		`class="fold-pill"`,
		`class="fold-body"`,
		`id="btn-expand-all"`,
		`id="btn-collapse-all"`,
		`id="btn-collapse-top"`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("HTML missing fold UI element %q", want)
		}
	}

	// 3. Definition anchors & hyperlinks for clusters, listeners, route_configs, secrets, %let, %type_alias.
	for _, want := range []string{
		`id="def-alias-core"`,
		`href="#def-alias-core"`,
		`id="def-let-shared_breakers"`,
		`href="#def-let-shared_breakers"`,
		`id="def-let-shared_opts"`,
		`href="#def-let-shared_opts"`,
		`id="def-listener-inner_mitm"`,
		`href="#def-listener-inner_mitm"`,
		`id="def-route_config-main_routes"`,
		`href="#def-route_config-main_routes"`,
		`id="def-cluster-backend_svc"`,
		`href="#def-cluster-backend_svc"`,
		`id="def-secret-tls_cert"`,
		`href="#def-secret-tls_cert"`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("HTML missing expected anchor/hyperlink %q", want)
		}
	}

	// 4. Undefined targets must NOT produce broken links.
	if strings.Contains(doc, `href="#def-cluster-does_not_exist"`) {
		t.Errorf("undefined cluster 'does_not_exist' should not be linked")
	}
	if strings.Contains(doc, `href="#def-secret-external_undef_secret"`) {
		t.Errorf("undefined secret 'external_undef_secret' should not be linked")
	}

	// 5. Backreferences: inline badges, popover UI, sidebar backreference lists, nav buttons, and JSON payload.
	for _, want := range []string{
		`id="btn-nav-back"`,
		`id="btn-nav-fwd"`,
		`id="backref-popover"`,
		`id="ell-backrefs"`,
		`data-backrefs-for="def-cluster-backend_svc"`,
		`>← 2 refs</button>`,
		`data-backrefs-for="def-route_config-main_routes"`,
		`>← 1 ref</a>`,
		`data-backrefs-for="def-let-shared_breakers"`,
		`data-backrefs-for="def-alias-core"`,
		`id="refs-list-def-cluster-backend_svc"`,
		`data-toggle-refs="def-cluster-backend_svc"`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("HTML missing expected backreference element %q", want)
		}
	}
	// Unreferenced definitions should not have a backref badge.
	if strings.Contains(doc, `data-backrefs-for="def-listener-edge"`) {
		t.Errorf("unreferenced listener 'edge' should not have an inline backreference badge")
	}

	// Verify every href="#..." resolves to an id="..." in the document (forward + backward links).
	idRe := regexp.MustCompile(`id="([^"]+)"`)
	hrefRe := regexp.MustCompile(`href="#([^"]+)"`)
	ids := make(map[string]bool)
	for _, m := range idRe.FindAllStringSubmatch(doc, -1) {
		ids[m[1]] = true
	}
	backrefLinkCount := 0
	for _, m := range hrefRe.FindAllStringSubmatch(doc, -1) {
		target := m[1]
		if !ids[target] {
			t.Errorf("dead href target #%s not found in document IDs", target)
		}
		if strings.HasPrefix(target, "ref-") {
			backrefLinkCount++
		}
	}
	if backrefLinkCount == 0 {
		t.Errorf("expected at least one #ref-N backreference hyperlink")
	}

	// Parse embedded backrefs JSON and verify contexts & snippets.
	const jsonPrefix = `<script id="ell-backrefs" type="application/json">`
	jStart := strings.Index(doc, jsonPrefix)
	if jStart < 0 {
		t.Fatalf("missing embedded backrefs JSON script")
	}
	jStart += len(jsonPrefix)
	jEnd := strings.Index(doc[jStart:], `</script>`)
	if jEnd < 0 {
		t.Fatalf("unterminated backrefs JSON script")
	}
	var payload map[string]cliBackrefGroup
	if err := json.Unmarshal([]byte(doc[jStart:jStart+jEnd]), &payload); err != nil {
		t.Fatalf("invalid backrefs JSON: %v", err)
	}
	be := payload["def-cluster-backend_svc"]
	if len(be.Refs) != 2 {
		t.Fatalf("backend_svc backrefs = %d, want 2 (%+v)", len(be.Refs), be)
	}
	if !strings.Contains(be.Refs[0].Context, `route_config "main_routes"`) || !strings.Contains(be.Refs[0].Snippet, `"backend_svc"`) {
		t.Errorf("unexpected backend_svc backref[0]: %+v", be.Refs[0])
	}
	if be.Refs[1].Snippet != `cluster "backend_svc"` {
		t.Errorf("unexpected weighted_clusters backref[1] snippet: %q", be.Refs[1].Snippet)
	}
	sec := payload["def-secret-tls_cert"]
	if len(sec.Refs) != 1 || sec.Refs[0].Snippet != `sds("tls_cert")` {
		t.Errorf("unexpected secret backref: %+v", sec)
	}

	// 6. Every line in <pre id="ell-code"> must have its line-number gutter BEFORE any token on that line
	//    (including column-1 closing braces/brackets like `}` and `]`).
	preStart := strings.Index(doc, `<pre id="ell-code"`)
	preContentStart := strings.Index(doc[preStart:], `>`) + preStart + 1
	preEnd := strings.Index(doc[preContentStart:], `</pre>`) + preContentStart
	preHTML := doc[preContentStart:preEnd]
	tagRe := regexp.MustCompile(`<[^>]+>`)
	lnRe := regexp.MustCompile(`<span class="ln" data-line="(\d+)"></span>`)
	lines := strings.Split(strings.TrimSuffix(preHTML, "\n"), "\n")
	for i, line := range lines {
		wantLine := i + 1
		m := lnRe.FindStringSubmatchIndex(line)
		if m == nil {
			t.Fatalf("line %d missing .ln span: %q", wantLine, line)
		}
		// Any non-empty visible text before the .ln span means a token rendered before its line number!
		before := tagRe.ReplaceAllString(line[:m[0]], "")
		if before != "" {
			t.Errorf("line %d has visible text %q BEFORE its line-number span: %q", wantLine, before, line)
		}
	}
}

func TestViewHTMLOnRealEgressAndIngressConfigs(t *testing.T) {
	egressPath := filepath.Join("..", "..", "test", "conformance", "corpus", "tier_c_control_plane", "egress_bootstrap.yaml")
	var ellOut, ellErr bytes.Buffer
	if c := Run(context.Background(), []string{"decompile", egressPath}, IO{Stdout: &ellOut, Stderr: &ellErr}); c != exitOK {
		t.Fatalf("decompile egress failed: %s", ellErr.String())
	}

	var htmlOut, htmlErr bytes.Buffer
	if c := Run(context.Background(), []string{"view", "--html"}, IO{
		Stdin:  bytes.NewReader(ellOut.Bytes()),
		Stdout: &htmlOut,
		Stderr: &htmlErr,
	}); c != exitOK {
		t.Fatalf("view --html egress failed (exit %d): %s", c, htmlErr.String())
	}
	doc := htmlOut.String()
	for _, want := range []string{
		`href="#def-cluster-mitm_internal"`,
		`href="#def-cluster-ext_proc_server"`,
		`href="#def-listener-mitm_listener"`,
		`href="#def-let-dns_cache_config"`,
		`href="#def-let-socket_options"`,
		`href="#def-let-circuit_breakers"`,
		`href="#def-alias-set_filter_state"`,
		`data-backrefs-for="def-cluster-mitm_internal"`,
		`data-backrefs-for="def-cluster-ext_proc_server"`,
		`data-backrefs-for="def-listener-mitm_listener"`,
		`data-backrefs-for="def-let-socket_options"`,
		`data-backrefs-for="def-alias-set_filter_state"`,
		`data-backrefs-for="def-filter_chain-egress_cleartext"`,
		// Proto docs inside Tier-1 sugared blocks, nested structs, and maps:
		`data-doc-type="envoy.extensions.access_loggers.file.v3.FileAccessLog"`,
		`data-doc-type="envoy.extensions.access_loggers.file.v3.FileAccessLog" data-doc-field="path"`,
		`data-doc-type="envoy.extensions.access_loggers.stream.v3.StdoutAccessLog"`,
		`data-doc-type="envoy.config.core.v3.SubstitutionFormatString" data-doc-field="json_format"`,
		`data-doc-type="envoy.config.core.v3.SubstitutionFormatString" data-doc-field="text_format_source"`,
		`data-doc-type="envoy.config.accesslog.v3.AccessLogFilter" data-doc-field="or_filter"`,
		`data-doc-type="envoy.config.core.v3.SocketAddress" data-doc-field="address"`,
		`data-doc-type="envoy.config.core.v3.SocketAddress" data-doc-field="port_value"`,
		`data-doc-type="envoy.config.core.v3.EnvoyInternalAddress" data-doc-field="server_listener_name"`,
		`data-doc-type="envoy.extensions.transport_sockets.tls.v3.CommonTlsContext" data-doc-field="alpn_protocols"`,
		`data-doc-type="envoy.extensions.transport_sockets.tls.v3.CommonTlsContext" data-doc-field="validation_context_sds_secret_config"`,
		`data-doc-type="envoy.extensions.upstreams.http.v3.HttpProtocolOptions" data-doc-field="explicit_http_config"`,
		`data-doc-type="envoy.config.route.v3.RouteAction.UpgradeConfig.ConnectConfig"`,
		`data-doc-type="xds.type.matcher.v3.Matcher.OnMatch" data-doc-field="action"`,
		`data-doc-type="envoy.config.core.v3.TypedExtensionConfig" data-doc-field="typed_config"`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("egress HTML view missing expected hyperlink/backref/doc %q", want)
		}
	}
}

func extractProtoDocsPayload(t *testing.T, htmlDoc string) *htmlview.DocsPayload {
	t.Helper()
	const openTag = `<script id="ell-protodocs" type="application/json">`
	s := strings.Index(htmlDoc, openTag)
	if s < 0 {
		t.Fatal("HTML missing #ell-protodocs JSON script block")
	}
	s += len(openTag)
	e := strings.Index(htmlDoc[s:], `</script>`)
	if e < 0 {
		t.Fatal("HTML missing closing </script> for #ell-protodocs")
	}
	idx, err := htmlview.UnmarshalDocsPayload([]byte(htmlDoc[s : s+e]))
	if err != nil {
		t.Fatalf("invalid #ell-protodocs JSON: %v", err)
	}
	return idx
}

func TestViewHTMLProtoDocsPrunedAndAnnotated(t *testing.T) {
	sample := `envoy_api = "v3"

%type_alias {
  core = "envoy.config.core.v3"
  set_filter_state = "envoy.extensions.filters.http.set_filter_state.v3"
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
      certificate_sds = sds("cert")
    }
    http_connection_manager {
      stat_prefix = "ingress_http"
      stream_idle_timeout = 30s
      http_filters {
        filter "envoy.filters.http.set_filter_state" typed set_filter_state.Config {}
        router {}
      }
    }
  }
}

cluster "backend" {
  type = STRICT_DNS
  connect_timeout = 5s
  lb_policy = ROUND_ROBIN
  circuit_breakers $cb
  raw {
    alt_stat_name = "be"
  }
}
`
	var out, stderr bytes.Buffer
	if c := Run(context.Background(), []string{"view", "--html"}, IO{
		Stdin:  strings.NewReader(sample),
		Stdout: &out,
		Stderr: &stderr,
	}); c != exitOK {
		t.Fatalf("view --html failed (exit %d): %s", c, stderr.String())
	}
	doc := out.String()

	// Verify data-doc-* annotations on ELL language constructs, Tier-1 blocks, fields, enums, typed blocks, and %let-inferred fields.
	for _, want := range []string{
		`id="doc-drawer"`,
		`id="btn-proto-docs"`,
		`data-doc-fields-toggle`,
		`data-doc-lang="%type_alias"`,
		`data-doc-lang="%let"`,
		`data-doc-lang="envoy_api"`,
		`data-doc-lang="typed"`,
		`data-doc-lang="raw"`,
		`data-doc-lang="sds"`,
		`data-doc-type="envoy.config.listener.v3.Listener"`,
		`data-doc-type="envoy.config.listener.v3.Listener" data-doc-present="address,filter_chains"`,
		`data-doc-type="envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager"`,
		`data-doc-type="envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager" data-doc-present="http_filters,stat_prefix,stream_idle_timeout"`,
		`data-doc-type="envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager" data-doc-field="stream_idle_timeout"`,
		`data-doc-type="envoy.extensions.filters.http.set_filter_state.v3.Config"`,
		`data-doc-type="envoy.config.cluster.v3.Cluster" data-doc-present="alt_stat_name,circuit_breakers,connect_timeout,lb_policy,type"`,
		`data-doc-type="envoy.config.cluster.v3.Cluster" data-doc-field="connect_timeout"`,
		`data-doc-type="envoy.config.cluster.v3.Cluster.DiscoveryType" data-doc-enum-val="STRICT_DNS"`,
		`data-doc-type="envoy.config.cluster.v3.Cluster.LbPolicy" data-doc-enum-val="ROUND_ROBIN"`,
		`data-doc-type="envoy.config.cluster.v3.CircuitBreakers" data-doc-present="thresholds"`,
		`data-doc-type="envoy.config.cluster.v3.CircuitBreakers.Thresholds" data-doc-field="max_connections"`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("HTML missing expected doc annotation %q", want)
		}
	}

	// Verify the embedded JSON is pruned (much smaller than the full ~1593-type bundled index).
	full, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("Bundled() error: %v", err)
	}
	pruned := extractProtoDocsPayload(t, doc)
	if len(pruned.Messages) == 0 || len(pruned.Messages) >= len(full.Messages)/4 {
		t.Fatalf("expected pruned message count well below full (%d), got %d", len(full.Messages), len(pruned.Messages))
	}
	for _, wantLang := range []string{"%type_alias", "%let", "envoy_api", "typed", "raw", "sds"} {
		if pruned.Language[wantLang] == nil || pruned.Language[wantLang].Doc == "" {
			t.Errorf("pruned JSON missing language doc %q", wantLang)
		}
	}
	if pruned.Language["any_raw"] != nil {
		t.Error("unused language construct any_raw should be pruned from JSON")
	}
	for _, wantMsg := range []string{
		"envoy.config.listener.v3.Listener",
		"envoy.config.cluster.v3.Cluster",
		"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager",
		"envoy.extensions.filters.http.set_filter_state.v3.Config",
		"envoy.config.cluster.v3.CircuitBreakers.Thresholds",
	} {
		if pruned.Messages[wantMsg] == nil {
			t.Errorf("pruned JSON missing referenced message %q", wantMsg)
		}
	}
	if pruned.Enums["envoy.config.cluster.v3.Cluster.DiscoveryType"] == nil {
		t.Error("pruned JSON missing referenced enum Cluster.DiscoveryType")
	}
}

func TestViewHTMLCustomDescriptorSetDocs(t *testing.T) {
	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("acme/custom/v1/demo.proto"),
				Package: proto.String("acme.custom.v1"),
				MessageType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("DemoConfig"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{
								Name:   proto.String("greeting"),
								Number: proto.Int32(1),
								Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
						},
					},
				},
				SourceCodeInfo: &descriptorpb.SourceCodeInfo{
					Location: []*descriptorpb.SourceCodeInfo_Location{
						{Path: []int32{4, 0}, LeadingComments: proto.String(" Custom Acme demo config.\n")},
						{Path: []int32{4, 0, 2, 0}, LeadingComments: proto.String(" Greeting text.\n")},
					},
				},
			},
		},
	}
	pbBytes, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("marshal fds: %v", err)
	}
	dsPath := filepath.Join(t.TempDir(), "custom.pb")
	if err := os.WriteFile(dsPath, pbBytes, 0o644); err != nil {
		t.Fatalf("write fds: %v", err)
	}

	sample := `listener "edge" {
  filter_chain {
    http_connection_manager {
      http_filters {
        filter "acme.demo" typed "acme.custom.v1.DemoConfig" {
          greeting = "hello"
        }
      }
    }
  }
}
`
	var out, stderr bytes.Buffer
	if c := Run(context.Background(), []string{"view", "--html", "--descriptor-set", dsPath}, IO{
		Stdin:  strings.NewReader(sample),
		Stdout: &out,
		Stderr: &stderr,
	}); c != exitOK {
		t.Fatalf("view --html --descriptor-set failed (exit %d): %s", c, stderr.String())
	}
	doc := out.String()
	if !strings.Contains(doc, `data-doc-type="acme.custom.v1.DemoConfig" data-doc-field="greeting"`) {
		t.Error("HTML missing custom descriptor-set field doc annotation")
	}
	pruned := extractProtoDocsPayload(t, doc)
	msg := pruned.Messages["acme.custom.v1.DemoConfig"]
	if msg == nil || msg.Doc != "Custom Acme demo config." {
		t.Fatalf("custom message doc missing from pruned JSON: %+v", msg)
	}
	if f := msg.Fields["greeting"]; f == nil || f.Doc != "Greeting text." {
		t.Fatalf("custom field doc missing from pruned JSON: %+v", f)
	}
}
