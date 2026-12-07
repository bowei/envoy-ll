package syntax_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func buildSynthesizedGatewayCST() *syntax.File {
	return syntax.NewFile("gateway.ell",
		syntax.NewAttribute("envoy_api", syntax.NewString("v3")),
		syntax.NewDirectiveBlock("%type_alias",
			syntax.NewAttribute("audit", syntax.NewString("type.googleapis.com/acme.filters.http.audit.v1")),
			syntax.NewAttribute("buffer", syntax.NewString("envoy.extensions.filters.http.buffer.v3")),
		),
		syntax.NewBlock("bootstrap", nil,
			syntax.NewBlock("node", nil,
				syntax.NewAttribute("id", syntax.NewString("edge-proxy-1")),
				syntax.NewAttribute("cluster", syntax.NewString("edge-gateway")),
			),
			syntax.WithBlankLineBefore(syntax.NewBlock("admin", nil,
				syntax.NewAttribute("address", syntax.NewString("127.0.0.1:9901")),
			)),
		),
		syntax.NewBlock("listener", []string{"https_ingress"},
			syntax.NewAttribute("address", syntax.NewString("0.0.0.0:8443")),
			syntax.WithBlankLineBefore(syntax.NewBlock("listener_filter", []string{"tls_inspector"})),
			syntax.WithBlankLineBefore(syntax.NewBlock("filter_chain", nil,
				syntax.NewBlock("match", nil,
					syntax.NewAttribute("server_names", syntax.NewList(syntax.NewString("api.example.com"))),
				),
				syntax.WithBlankLineBefore(syntax.NewBlock("tls", nil,
					syntax.NewBlock("certificate", nil,
						syntax.NewAttribute("chain", syntax.NewCall("file", syntax.NewString("/etc/envoy/certs/api.crt"))),
						syntax.NewAttribute("private_key", syntax.NewCall("file", syntax.NewString("/etc/envoy/certs/api.key"))),
					),
					syntax.NewAttribute("alpn_protocols", syntax.NewList(syntax.NewString("h2"), syntax.NewString("http/1.1"))),
					syntax.NewAttribute("min_version", syntax.NewIdent("TLSv1_2")),
				)),
				syntax.WithBlankLineBefore(syntax.NewBlock("http_connection_manager", nil,
					syntax.NewAttribute("stat_prefix", syntax.NewString("ingress_http")),
					syntax.NewAttribute("use_remote_address", syntax.NewBool(false)),
					syntax.NewAttribute("stream_idle_timeout", syntax.NewDuration(30, 0)),
					syntax.WithBlankLineBefore(syntax.NewBlock("access_log", []string{"file"},
						syntax.NewAttribute("path", syntax.NewString("/dev/stdout")),
					)),
					syntax.WithBlankLineBefore(syntax.NewBlock("route_config", []string{"local_routes"},
						syntax.NewBlock("virtual_host", []string{"api_vhost"},
							syntax.NewAttribute("domains", syntax.NewList(syntax.NewString("api.example.com"))),
							syntax.WithBlankLineBefore(syntax.NewBlock("route", nil,
								syntax.NewBlock("match", nil,
									syntax.NewAttribute("prefix", syntax.NewString("/v1/")),
								),
								syntax.NewBlock("forward", nil,
									syntax.NewAttribute("cluster", syntax.NewString("backend_api")),
									syntax.NewAttribute("timeout", syntax.NewDuration(5, 0)),
									syntax.NewBlock("retry_policy", nil,
										syntax.NewAttribute("retry_on", syntax.NewList(syntax.NewString("5xx"), syntax.NewString("reset"))),
										syntax.NewAttribute("num_retries", syntax.NewUint(3)),
									),
								),
								syntax.NewBlock("request_headers", nil,
									syntax.NewBlock("add", nil,
										syntax.NewAttribute("x-gateway", syntax.NewString("ell")),
									),
								),
							)),
							syntax.WithBlankLineBefore(syntax.NewBlock("route", nil,
								syntax.NewBlock("match", nil,
									syntax.NewAttribute("exact", syntax.NewString("/healthz")),
								),
								syntax.NewBlock("direct_response", nil,
									syntax.NewAttribute("status", syntax.NewUint(200)),
									syntax.NewAttribute("body", syntax.NewCall("inline", syntax.NewString("ok\n"))),
								),
							)),
						),
					)),
					syntax.WithBlankLineBefore(syntax.NewBlock("http_filters", nil,
						syntax.NewFoldedBlock("filter", "envoy.filters.http.buffer", "typed", syntax.NewLabelQualified("buffer", "Buffer"),
							syntax.NewAttribute("max_request_bytes", syntax.NewByteSize(1048576, syntax.UnitMiB)),
						),
						syntax.WithBlankLineBefore(syntax.NewFoldedBlock("filter", "acme.filters.http.audit", "any", syntax.NewLabelQualified("audit", "AuditConfig"),
							syntax.NewAttribute("mode", syntax.NewString("STRICT")),
							syntax.NewAttribute("sample_rate", syntax.NewInt(100)),
						)),
						syntax.WithBlankLineBefore(syntax.NewBlock("router", nil)),
					)),
				)),
			)),
		),
		syntax.NewBlock("cluster", []string{"backend_api"},
			syntax.NewAttribute("type", syntax.NewIdent("STRICT_DNS")),
			syntax.NewAttribute("connect_timeout", syntax.NewDuration(2, 0)),
			syntax.NewAttribute("lb_policy", syntax.NewIdent("LEAST_REQUEST")),
			syntax.NewAttribute("per_connection_buffer_limit", syntax.NewByteSize(65536, syntax.UnitKiB)),
			syntax.WithBlankLineBefore(syntax.NewBlock("circuit_breakers", nil,
				syntax.NewBlock("default", nil,
					syntax.NewAttribute("max_connections", syntax.NewUint(0)),
				),
			)),
			syntax.WithBlankLineBefore(syntax.NewBlock("health_check", nil,
				syntax.NewAttribute("interval", syntax.NewDuration(10, 0)),
				syntax.NewAttribute("timeout", syntax.NewDuration(2, 0)),
				syntax.NewAttribute("unhealthy_threshold", syntax.NewUint(3)),
				syntax.NewAttribute("healthy_threshold", syntax.NewUint(1)),
				syntax.NewBlock("http", nil,
					syntax.NewAttribute("path", syntax.NewString("/healthz")),
				),
			)),
			syntax.WithBlankLineBefore(syntax.NewBlock("tls", nil,
				syntax.NewAttribute("sni", syntax.NewString("backend.internal")),
				syntax.NewBlock("validation", nil,
					syntax.NewAttribute("trusted_ca", syntax.NewCall("file", syntax.NewString("/etc/ssl/certs/ca.pem"))),
				),
			)),
			syntax.WithBlankLineBefore(syntax.NewBlock("endpoints", nil,
				syntax.NewBlock("locality", nil,
					syntax.NewAttribute("region", syntax.NewString("us-west-2")),
					syntax.NewAttribute("zone", syntax.NewString("us-west-2a")),
					syntax.WithBlankLineBefore(syntax.NewBlock("endpoint", []string{"10.0.1.10:8080"},
						syntax.NewAttribute("weight", syntax.NewUint(1)),
					)),
					syntax.NewBlock("endpoint", []string{"10.0.1.11:8080"},
						syntax.NewAttribute("weight", syntax.NewUint(2)),
					),
				),
			)),
			syntax.WithBlankLineBefore(syntax.NewAttribute("dns_lookup_family", syntax.NewIdent("V4_ONLY"))),
		),
	)
}

func TestFormatGatewayELLIdempotence(t *testing.T) {
	src := loadGatewayELL(t)
	formatted1, diags1 := syntax.FormatSource("gateway.ell", src)
	if len(diags1) > 0 {
		t.Fatalf("unexpected diagnostics: %v", diags1)
	}

	// gateway.ell is already canonical (except possibly missing trailing newline on disk).
	wantCanonical := src
	if !bytes.HasSuffix(wantCanonical, []byte("\n")) {
		wantCanonical = append(append([]byte(nil), wantCanonical...), '\n')
	}
	if !bytes.Equal(formatted1, wantCanonical) {
		t.Errorf("FormatSource(gateway.ell) differed from canonical gateway.ell:\n--- got ---\n%s\n--- want ---\n%s", formatted1, wantCanonical)
	}

	// Strict idempotence: F(F(e)) == F(e).
	formatted2, diags2 := syntax.FormatSource("gateway.ell", formatted1)
	if len(diags2) > 0 {
		t.Fatalf("re-parse diagnostics: %v", diags2)
	}
	if !bytes.Equal(formatted1, formatted2) {
		t.Errorf("formatter not idempotent on gateway.ell")
	}

	// Synthesized CST idempotence: Format(Parse(Format(cst))) == Format(cst).
	synth := buildSynthesizedGatewayCST()
	synthOut1 := syntax.Format(synth)
	synthParsed, pDiags := syntax.Parse("synth.ell", synthOut1)
	if len(pDiags) > 0 {
		t.Fatalf("synthesized CST failed re-parse: %v", pDiags)
	}
	synthOut2 := syntax.Format(synthParsed)
	if !bytes.Equal(synthOut1, synthOut2) {
		t.Errorf("synthesized CST not idempotent under Format(Parse(Format(cst)))")
	}
}

func TestFormatLayoutRulesAndIdempotence(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "empty_file",
			in:   "",
			want: "",
		},
		{
			name: "whitespace_only_file",
			in:   "   \n\t\n\r\n",
			want: "",
		},
		{
			name: "comment_only_file",
			in:   "\n\n  # hello  \n\n\n# world\n\n",
			want: "# hello\n\n# world\n",
		},
		{
			name: "messy_indent_crlf_and_blank_clamp",
			in: "\r\n\r\nenvoy_api=\"v3\"\r\nbootstrap{\r\n\r\n\tnode{\r\n\t\tid=\"a\"\r\n\r\n\r\n\t\tcluster=\"b\"\r\n\t}\r\n\r\n}\r\n",
			want: "envoy_api = \"v3\"\n\nbootstrap {\n  node {\n    id = \"a\"\n\n    cluster = \"b\"\n  }\n}\n",
		},
		{
			name: "empty_block_collapse_vs_commented_empty_block",
			in: "router {\n}\nfilter \"a\" { # keep open\n}\nother {\n  # keep body\n}\n",
			want: "router {}\n\nfilter \"a\" { # keep open\n}\n\nother {\n  # keep body\n}\n",
		},
		{
			name: "inline_multi_stmt_block_expands",
			in:   "address { ip = \"127.0.0.1\" port = 8443 protocol = UDP }\n",
			want: "address {\n  ip       = \"127.0.0.1\"\n  port     = 8443\n  protocol = UDP\n}\n",
		},
		{
			name: "micro_unit_normalized_to_ascii_us",
			in:   "t = 250\u00b5s\nt2 = 100\u03bcs\n",
			want: "t = 250us\nt2 = 100us\n",
		},
		{
			name: "inline_block_expr_in_object_and_list",
			in: `typed_per_filter_config = { "envoy.filters.http.cors" = typed "envoy.extensions.filters.http.cors.v3.CorsPolicy" { allow_credentials = true }, "empty" = typed "google.protobuf.Empty" {} }
anys = [typed "google.protobuf.Empty" {}, typed "envoy.extensions.filters.http.buffer.v3.Buffer" { max_request_bytes = 1MiB }]
`,
			want: `typed_per_filter_config = {
  "envoy.filters.http.cors" = typed "envoy.extensions.filters.http.cors.v3.CorsPolicy" {
    allow_credentials = true
  },
  "empty" = typed "google.protobuf.Empty" {},
}
anys = [
  typed "google.protobuf.Empty" {},
  typed "envoy.extensions.filters.http.buffer.v3.Buffer" {
    max_request_bytes = 1MiB
  },
]
`,
		},
		{
			name: "raw_multiline_string_reindent",
			in: "lua {\n  inline_code = \"\"\"\n      function f()\n        return 1\n      end\n      \"\"\"\n}\n",
			want: "lua {\n  inline_code = \"\"\"\n    function f()\n      return 1\n    end\n    \"\"\"\n}\n",
		},
		{
			name: "objects_inline_vs_multiline_entry_count",
			in: "o0 = {}\no1 = { a = 1 }\no2 = { a = 1, b = 2 }\no3 = { a = 1, b = 2, c = 3 }\n",
			want: "o0 = {}\no1 = { a = 1 }\no2 = { a = 1, b = 2 }\no3 = {\n  a = 1,\n  b = 2,\n  c = 3,\n}\n",
		},
		{
			name: "never_reorders_siblings",
			in:   "z = 1\na = 2\nm = { z = 1, a = 2 }\nb \"z\" {}\nb \"a\" {}\n",
			want: "z = 1\na = 2\nm = { z = 1, a = 2 }\n\nb \"z\" {}\n\nb \"a\" {}\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out1, diags1 := syntax.FormatSource(tc.name+".ell", []byte(tc.in))
			if diag.HasErrors(diags1) {
				t.Fatalf("unexpected errors: %v", diags1)
			}
			if string(out1) != tc.want {
				t.Errorf("format mismatch:\n--- got ---\n%q\n--- want ---\n%q", string(out1), tc.want)
			}
			// Idempotence check.
			out2, diags2 := syntax.FormatSource(tc.name+".ell", out1)
			if diag.HasErrors(diags2) {
				t.Fatalf("re-parse errors: %v", diags2)
			}
			if !bytes.Equal(out1, out2) {
				t.Errorf("not idempotent:\npass1: %q\npass2: %q", string(out1), string(out2))
			}
		})
	}
}

func TestFormatEqualsAlignmentOptionB(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "exact_20_space_boundary_aligns",
			in:   "b {\n  a = 1\n  " + strings.Repeat("x", 21) + " = 2\n}\n",
			want: "b {\n  a" + strings.Repeat(" ", 20) + " = 1\n  " + strings.Repeat("x", 21) + " = 2\n}\n",
		},
		{
			name: "21_space_spread_excluded_as_outlier",
			in:   "b {\n  a = 1\n  medium_key = 2\n  " + strings.Repeat("x", 22) + " = 3\n}\n",
			want: "b {\n  a          = 1\n  medium_key = 2\n  " + strings.Repeat("x", 22) + " = 3\n}\n",
		},
		{
			name: "blank_lines_blocks_and_comments_break_runs",
			in: `cluster "c" {
  # section 1 header stays with run
  id = "a" # inline keeps run
  long_name = "b"

  # blank line broke run
  x = 1
  yy = 2
  # mid-run comment breaks run
  short = 3
  very_long_key = 4
  nested {}
  k = 5
  kkk = 6
}
`,
			want: `cluster "c" {
  # section 1 header stays with run
  id        = "a" # inline keeps run
  long_name = "b"

  # blank line broke run
  x  = 1
  yy = 2
  # mid-run comment breaks run
  short         = 3
  very_long_key = 4
  nested {}
  k   = 5
  kkk = 6
}
`,
		},
		{
			name: "multiline_values_not_aligned_and_break_runs",
			in: `tls {
  certificate_sds = sds("servicedns_serving_cert", typed core.ConfigSource {
    path_config_source = { path = "/etc/envoy/sds-servicedns-cert.yaml" }
    resource_api_version = V3
  })
  validation_sds = sds("actor_identity_validation_context", typed core.ConfigSource {
    path_config_source = {
      path = "/etc/envoy/sds-actor-identity-validation.yaml",
    }
    resource_api_version = V3
  })
  alpn_protocols = ["h2", "http/1.1"]
  require_client_certificate = true
}
`,
			want: `tls {
  certificate_sds = sds("servicedns_serving_cert", typed core.ConfigSource {
    path_config_source   = { path = "/etc/envoy/sds-servicedns-cert.yaml" }
    resource_api_version = V3
  })
  validation_sds = sds("actor_identity_validation_context", typed core.ConfigSource {
    path_config_source = {
      path = "/etc/envoy/sds-actor-identity-validation.yaml",
    }
    resource_api_version = V3
  })
  alpn_protocols             = ["h2", "http/1.1"]
  require_client_certificate = true
}
`,
		},
		{
			name: "multiline_object_aligns_inline_object_does_not",
			in: `b {
  inline_obj = { a = 1, long_key = 2 }
  multi_obj = {
    a = 1,
    medium = 2,
    this_key_is_way_too_long_outlier = 3,
    bb = 4,
  }
}
`,
			want: `b {
  inline_obj = { a = 1, long_key = 2 }
  multi_obj = {
    a      = 1,
    medium = 2,
    this_key_is_way_too_long_outlier = 3,
    bb     = 4,
  }
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out1, diags1 := syntax.FormatSource(tc.name+".ell", []byte(tc.in))
			if diag.HasErrors(diags1) {
				t.Fatalf("unexpected errors: %v", diags1)
			}
			if string(out1) != tc.want {
				t.Errorf("mismatch:\n--- got ---\n%s\n--- want ---\n%s", string(out1), tc.want)
			}
			out2, diags2 := syntax.FormatSource(tc.name+".ell", out1)
			if diag.HasErrors(diags2) {
				t.Fatalf("reparse errors: %v", diags2)
			}
			if !bytes.Equal(out1, out2) {
				t.Errorf("not idempotent:\npass1:\n%s\npass2:\n%s", string(out1), string(out2))
			}
		})
	}
}

func TestFormatInlineCommentAlignmentOptionB(t *testing.T) {
	in := `admin {
  allow_paths = [
    # The gateway needs these four.
    { exact = "/ready" }, # Read-only.
    { prefix = "/stats" }, # Scrapes.
    { exact = "/healthcheck/fail" }, # Drain.
    { prefix = "/drain_listeners" }, # Drain.
    # Operators use these two.
    { exact = "/runtime" }, # Read-only.
    { prefix = "/runtime_modify" }, # Sets key.
  ]
  socket_options = [
    {
      description = "TCP_NOTSENT_LOWAT",
      level = 6, # IPPROTO_TCP
      name = 25, # TCP_NOTSENT_LOWAT
      very_long_val = "this_line_exceeds_twenty_chars_past_shortest", # outlier
    },
  ]
  a = 1 # one
  bbb = 222 # two
}
`
	want := `admin {
  allow_paths = [
    # The gateway needs these four.
    { exact = "/ready" },            # Read-only.
    { prefix = "/stats" },           # Scrapes.
    { exact = "/healthcheck/fail" }, # Drain.
    { prefix = "/drain_listeners" }, # Drain.
    # Operators use these two.
    { exact = "/runtime" },         # Read-only.
    { prefix = "/runtime_modify" }, # Sets key.
  ]
  socket_options = [
    {
      description   = "TCP_NOTSENT_LOWAT",
      level         = 6,  # IPPROTO_TCP
      name          = 25, # TCP_NOTSENT_LOWAT
      very_long_val = "this_line_exceeds_twenty_chars_past_shortest", # outlier
    },
  ]
  a   = 1   # one
  bbb = 222 # two
}
`
	out1, diags := syntax.FormatSource("comments.ell", []byte(in))
	if diag.HasErrors(diags) {
		t.Fatalf("FormatSource: %v", diags)
	}
	if string(out1) != want {
		t.Errorf("mismatch:\n--- got ---\n%s\n--- want ---\n%s", string(out1), want)
	}
	out2, _ := syntax.FormatSource("comments2.ell", out1)
	if !bytes.Equal(out1, out2) {
		t.Errorf("not idempotent:\npass1:\n%s\npass2:\n%s", string(out1), string(out2))
	}
}

func TestFormatLineWidthBoundary79_80_81(t *testing.T) {
	// `x = ["..."]` has overhead len(`x = [""]`) = 8 chars.
	// So inner string length 71 => 79 cols, 72 => 80 cols, 73 => 81 cols.
	for _, tc := range []struct {
		innerLen  int
		multiline bool
	}{
		{71, false}, // 79 columns -> single-line
		{72, false}, // 80 columns -> single-line
		{73, true},  // 81 columns -> multi-line
	} {
		src := "x = [\"" + strings.Repeat("a", tc.innerLen) + "\"]\n"
		out, diags := syntax.FormatSource("width.ell", []byte(src))
		if len(diags) > 0 {
			t.Fatalf("unexpected diags: %v", diags)
		}
		gotMultiline := strings.Count(string(out), "\n") > 1
		if gotMultiline != tc.multiline {
			t.Errorf("width=%d: got multiline=%v, want %v\noutput:\n%s", tc.innerLen+8, gotMultiline, tc.multiline, out)
		}
		// Idempotent!
		out2, _ := syntax.FormatSource("width.ell", out)
		if !bytes.Equal(out, out2) {
			t.Errorf("width=%d: not idempotent", tc.innerLen+8)
		}
	}
}

func TestFormatSourceWarningsStillFormat(t *testing.T) {
	// W1001 (BOM) + W1002 (µs) should return formatted output AND the warnings.
	src := append([]byte{0xEF, 0xBB, 0xBF}, []byte("t = 250\u00b5s\n")...)
	out, diags := syntax.FormatSource("warn.ell", src)
	if out == nil {
		t.Fatalf("expected non-nil formatted output on warnings-only input, diags=%v", diags)
	}
	if string(out) != "t = 250us\n" {
		t.Errorf("got %q, want %q", string(out), "t = 250us\n")
	}
	if !hasCode(diags, "W1001") || !hasCode(diags, "W1002") {
		t.Errorf("expected both W1001 and W1002, got %v", diags)
	}
}

func TestBuildersAndHelpers(t *testing.T) {
	if !syntax.IsValidIdent("foo_123") || !syntax.IsValidIdent("_x") {
		t.Errorf("expected valid idents")
	}
	if syntax.IsValidIdent("") || syntax.IsValidIdent("1abc") || syntax.IsValidIdent("x-gateway") {
		t.Errorf("expected invalid idents")
	}

	// NewRawString falls back to standard TokenString when value contains """, \r,
	// control bytes, or non-empty whitespace-only lines.
	if r := syntax.NewRawString("hello\nworld"); r.Token.Kind != syntax.TokenRawString {
		t.Errorf("expected TokenRawString for safe multiline, got %s", r.Token.Kind)
	}
	for _, unsafe := range []string{`has """ triple`, "has\rcr", "has\x01ctrl", "a\n   \nb"} {
		r := syntax.NewRawString(unsafe)
		if r.Token.Kind != syntax.TokenString {
			t.Errorf("NewRawString(%q): expected fallback to TokenString, got %s", unsafe, r.Token.Kind)
		}
	}

	// Build a file exercising every builder constructor.
	f := syntax.NewFile("builders.ell",
		syntax.NewAttribute("int_neg", syntax.NewInt(-42)),
		syntax.NewAttribute("uint_max", syntax.NewUint(18446744073709551615)),
		syntax.NewAttribute("flt_int", syntax.NewFloat(1.0)),
		syntax.NewAttribute("flt_frac", syntax.NewFloat(0.25)),
		syntax.NewAttribute("b_true", syntax.NewBool(true)),
		syntax.NewAttribute("n_null", syntax.NewNull()),
		syntax.NewAttribute("dur_zero", syntax.NewDuration(0, 0)),
		syntax.NewAttribute("dur_neg", syntax.NewDuration(-1, -500_000_000)),
		syntax.NewAttribute("dur_max", syntax.NewDuration(315576000000, 0)),
		syntax.NewAttribute("dur_ms", syntax.NewDuration(0, 250_000_000)),
		syntax.NewAttribute("dur_us", syntax.NewDuration(0, 50_000)),
		syntax.NewAttribute("dur_ns", syntax.NewDuration(0, 7)),
		syntax.NewAttribute("bs_exact", syntax.NewByteSize(65536, syntax.UnitKiB)),
		syntax.NewAttribute("bs_fallback", syntax.NewByteSize(1500, syntax.UnitKiB)),
		syntax.NewQuotedAttribute("forced_quote", syntax.NewString("v")),
		syntax.NewAttribute("raw_s", syntax.NewRawString("line1\n  line2")),
		syntax.NewAttribute("obj", syntax.NewObject(
			syntax.NewObjectEntry("plain", syntax.NewIdent("ENUM_A")),
			syntax.NewObjectEntry("x-hdr", syntax.NewInlineBlock("typed", []string{"foo.Bar"},
				syntax.NewAttribute("k", syntax.NewInt(1)),
			)),
		)),
	)

	out1 := syntax.Format(f)
	parsed, diags := syntax.Parse("builders.ell", out1)
	if len(diags) > 0 {
		t.Fatalf("builder output failed re-parse:\n%s\ndiags: %v", out1, diags)
	}
	out2 := syntax.Format(parsed)
	if !bytes.Equal(out1, out2) {
		t.Errorf("builder output not idempotent:\n--- pass1 ---\n%s\n--- pass2 ---\n%s", out1, out2)
	}
	// Verify 1.0 re-parses as LiteralFloat, dur_max as 87660000h, bs_fallback as 1500B.
	if !strings.Contains(string(out1), "flt_int = 1.0\n") {
		t.Errorf("expected flt_int = 1.0 in:\n%s", out1)
	}
	if !strings.Contains(string(out1), "dur_max = 87660000h\n") {
		t.Errorf("expected dur_max = 87660000h in:\n%s", out1)
	}
	if !strings.Contains(string(out1), "dur_neg = -1.5s\n") {
		t.Errorf("expected dur_neg = -1.5s in:\n%s", out1)
	}
	if !strings.Contains(string(out1), "bs_fallback = 1500B\n") {
		t.Errorf("expected bs_fallback = 1500B in:\n%s", out1)
	}
	if !strings.Contains(string(out1), "\"forced_quote\" = \"v\"\n") {
		t.Errorf("expected quoted key in:\n%s", out1)
	}
}
