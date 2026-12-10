package compiler_test

import (
	"encoding/base64"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"

	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/encoding/protowire"
)

func requireDiagCode(t *testing.T, diags []diag.Diagnostic, code string, sev diag.Severity) diag.Diagnostic {
	t.Helper()
	for _, d := range diags {
		if d.Code == code && d.Severity == sev {
			return d
		}
	}
	t.Fatalf("expected diagnostic %s (%s), got: %v", code, sev, diags)
	return diag.Diagnostic{}
}

func TestLowerMultiFileMergeAndUniqueness(t *testing.T) {
	f1 := parseELL(t, "a.ell", `
envoy_api = "v3"
bootstrap { node { id = "n1" } }
listener "l1" { address = "0.0.0.0:8080" }
listener "" { address = "0.0.0.0:8081" }
`)
	f2 := parseELL(t, "b.ell", `
envoy_api = "v3"
listener "" { address = "0.0.0.0:8082" }
cluster "c1" { type = STATIC connect_timeout = 1s }
`)

	doc, diags := compiler.LowerCST([]*syntax.File{f1, f2}, nil)
	if len(diags) != 0 {
		t.Fatalf("expected 0 diags, got: %v", diags)
	}
	if doc.APIVersion != "v3" {
		t.Errorf("APIVersion = %q, want v3", doc.APIVersion)
	}
	if doc.Bootstrap == nil || doc.Bootstrap.Node.ID != "n1" {
		t.Fatalf("unexpected Bootstrap: %+v", doc.Bootstrap)
	}
	if len(doc.Resources) != 4 {
		t.Fatalf("expected 4 resources in CLI order, got %d", len(doc.Resources))
	}
	if doc.Resources[0].Name != "l1" || doc.Resources[1].Name != "" || doc.Resources[2].Name != "" || doc.Resources[3].Name != "c1" {
		t.Errorf("unexpected resource order: %+v", doc.Resources)
	}
}

func TestLowerErrorsE3001E3002E3003E3005(t *testing.T) {
	// E3001: Duplicate bootstrap across files.
	f1 := parseELL(t, "a.ell", `bootstrap { node { id = "1" } }`)
	f2 := parseELL(t, "b.ell", `bootstrap { node { id = "2" } }`)
	_, diags := compiler.LowerCST([]*syntax.File{f1, f2}, nil)
	d := requireDiagCode(t, diags, compiler.CodeDupBootstrap, diag.SeverityError)
	if d.Hint == "" {
		t.Errorf("E3001 should include hint citing first declaration")
	}

	// E3002: Duplicate named resource across files.
	f3 := parseELL(t, "c.ell", `cluster "api" { type = STATIC connect_timeout = 1s }`)
	f4 := parseELL(t, "d.ell", `cluster "api" { type = STATIC connect_timeout = 2s }`)
	_, diags = compiler.LowerCST([]*syntax.File{f3, f4}, nil)
	requireDiagCode(t, diags, compiler.CodeDupResource, diag.SeverityError)

	// E3003: Unsupported envoy_api version.
	f5 := parseELL(t, "e.ell", `envoy_api = "v2"`)
	_, diags = compiler.LowerCST([]*syntax.File{f5}, nil)
	requireDiagCode(t, diags, compiler.CodeUnsupportedAPI, diag.SeverityError)

	// E3005: Unknown top-level block, bad label arity, duplicate attribute.
	f6 := parseELL(t, "f.ell", `
unknown_top {}
listener "a" "b" {}
cluster "c" {
  connect_timeout = 1s
  connect_timeout = 2s
}
`)
	_, diags = compiler.LowerCST([]*syntax.File{f6}, nil)
	count := 0
	for _, dd := range diags {
		if dd.Code == compiler.CodeUnknownConstruct {
			count++
		}
	}
	if count < 3 {
		t.Errorf("expected at least 3 E3005 diagnostics, got %d: %v", count, diags)
	}
}

func TestLowerDataSourceRules(t *testing.T) {
	// Bare string allowed ONLY on direct_response.body.
	okFile := parseELL(t, "ds_ok.ell", `
route_config "r" {
  virtual_host "vh" {
    domains = ["*"]
    route {
      match { exact = "/ok" }
      direct_response {
        status = 200
        body = "hello\n"
      }
    }
  }
}
secret "s1" {
  tls_certificate {
    chain = file("/a.crt")
    private_key = env("TLS_KEY")
    password = inline("secret")
    ocsp_staple = inline_bytes("AQID")
  }
}
secret "s2" {
  tls_certificate {
    chain {
      filename = "/b.crt"
      watched_directory { path = "/etc/certs" }
    }
  }
}
`)
	doc, diags := compiler.LowerCST([]*syntax.File{okFile}, nil)
	if len(diags) != 0 {
		t.Fatalf("unexpected diags: %v", diags)
	}
	rc := doc.Resources[0].Spec.(*ir.RouteConfigSpec)
	body := rc.VirtualHosts[0].Routes[0].DirectResponse.Body
	if body == nil || body.Kind != ir.DataSourceInlineString || body.Value != "hello\n" {
		t.Fatalf("unexpected direct_response.body: %+v", body)
	}
	s2 := doc.Resources[2].Spec.(*ir.SecretSpec)
	if !s2.TlsCertificate.Chain.UseBlockForm || s2.TlsCertificate.Chain.WatchedDirectory == nil {
		t.Errorf("expected block-form DataSource with WatchedDirectory: %+v", s2.TlsCertificate.Chain)
	}

	// Bare string on TLS certificate chain must emit E3006.
	badBare := parseELL(t, "ds_bad.ell", `
secret "bad" {
  tls_certificate {
    chain = "/etc/cert.pem"
  }
}
`)
	_, diags = compiler.LowerCST([]*syntax.File{badBare}, nil)
	requireDiagCode(t, diags, compiler.CodeTypeMismatch, diag.SeverityError)

	// Invalid base64 in inline_bytes must emit E3011.
	badB64 := parseELL(t, "ds_b64.ell", `
secret "badb64" {
  generic_secret = inline_bytes("!!!not-base64!!!")
}
`)
	_, diags = compiler.LowerCST([]*syntax.File{badB64}, nil)
	requireDiagCode(t, diags, compiler.CodeInvalidWirePayload, diag.SeverityError)
}

func TestLowerAddressShorthandAndBlock(t *testing.T) {
	f := parseELL(t, "addr.ell", `
listener "ipv4" { address = "127.0.0.1:8080" }
listener "ipv6" { address = "[::1]:8443" }
listener "unix" { address = "unix:///var/run/envoy.sock" }
listener "udp" {
  address {
    ip = "0.0.0.0"
    port = 443
    protocol = UDP
    ipv4_compat = true
  }
}
listener "pipe_mode" {
  address {
    pipe {
      path = "/tmp/e.sock"
      mode = 384
    }
  }
}
listener "internal" {
  address {
    envoy_internal {
      server_listener_name = "internal_in"
      endpoint_id = "ep1"
    }
  }
}
`)
	doc, diags := compiler.LowerCST([]*syntax.File{f}, nil)
	if len(diags) != 0 {
		t.Fatalf("unexpected diags: %v", diags)
	}
	if a := doc.Resources[1].Spec.(*ir.ListenerSpec).Address; a.IP != "::1" || a.Port != 8443 {
		t.Errorf("unexpected ipv6 address: %+v", a)
	}
	if a := doc.Resources[2].Spec.(*ir.ListenerSpec).Address; a.Kind != ir.AddressPipe || a.PipePath != "/var/run/envoy.sock" {
		t.Errorf("unexpected unix address: %+v", a)
	}
	if a := doc.Resources[4].Spec.(*ir.ListenerSpec).Address; a.Kind != ir.AddressPipe || a.PipeMode != 384 || !a.UseBlockForm {
		t.Errorf("unexpected pipe block address: %+v", a)
	}
	if a := doc.Resources[5].Spec.(*ir.ListenerSpec).Address; a.Kind != ir.AddressEnvoyInternal || a.InternalServerListener != "internal_in" {
		t.Errorf("unexpected internal address: %+v", a)
	}

	// Bad port overflow -> E3007; bad format -> E3006; mixed variants -> E3016.
	bad := parseELL(t, "addr_bad.ell", `
listener "p" { address = "127.0.0.1:70000" }
listener "s" { address = "not-an-addr" }
listener "mix" {
  address {
    ip = "127.0.0.1"
    port = 80
    pipe { path = "/tmp/a" }
  }
}
`)
	_, diags = compiler.LowerCST([]*syntax.File{bad}, nil)
	requireDiagCode(t, diags, compiler.CodeRangeOverflow, diag.SeverityError)
	requireDiagCode(t, diags, compiler.CodeTypeMismatch, diag.SeverityError)
	requireDiagCode(t, diags, compiler.CodeOneofConflict, diag.SeverityError)
}

func TestLowerHeadersAndRetryOnAndByteSizeOverflow(t *testing.T) {
	f := parseELL(t, "hdr_retry.ell", `
route_config "r" {
  virtual_host "vh" {
    domains = ["*"]
    route {
      match { prefix = "/" }
      forward {
        cluster = "c1"
        retry_policy {
          retry_on = "5xx, reset"
          num_retries = 2
        }
      }
      request_headers {
        add { "x-a" = "1" }
        set { "x-b" = "2" }
        header "x-a" {
          value = "3"
          append_action = ADD_IF_ABSENT
          keep_empty_value = true
        }
        remove = ["x-drop"]
      }
    }
  }
}
`)
	doc, diags := compiler.LowerCST([]*syntax.File{f}, nil)
	if len(diags) != 0 {
		t.Fatalf("unexpected diags: %v", diags)
	}
	route := doc.Resources[0].Spec.(*ir.RouteConfigSpec).VirtualHosts[0].Routes[0]
	if route.Forward.RetryPolicy.UseListForm || route.Forward.RetryPolicy.RetryOnRaw != "5xx, reset" {
		t.Errorf("expected verbatim retry_on raw string, got %+v", route.Forward.RetryPolicy)
	}
	if len(route.RequestHeaders.Options) != 3 || route.RequestHeaders.Options[2].AppendAction != "ADD_IF_ABSENT" || !route.RequestHeaders.Options[2].KeepEmptyValue {
		t.Errorf("unexpected header mutations: %+v", route.RequestHeaders)
	}

	// Byte-size overflow on uint32 field -> E3007.
	overflow := parseELL(t, "bs_over.ell", `
cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  per_connection_buffer_limit = 6GiB
}
`)
	_, diags = compiler.LowerCST([]*syntax.File{overflow}, nil)
	requireDiagCode(t, diags, compiler.CodeRangeOverflow, diag.SeverityError)
}

func TestLowerUnknownFieldsValidation(t *testing.T) {
	// Valid wire types 0, 1, 2, 3, 5.
	varintData := protowire.AppendVarint(nil, 42)
	fixed64Data := protowire.AppendFixed64(nil, 0x0102030405060708)
	bytesData := protowire.AppendBytes(nil, []byte("hello"))
	groupData := protowire.AppendTag(nil, 903, protowire.EndGroupType)
	fixed32Data := protowire.AppendFixed32(nil, 0x11223344)

	src := `
cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  unknown_fields {
    field { number = 900 wire_type = 0 data_base64 = "` + base64.StdEncoding.EncodeToString(varintData) + `" }
    field { number = 901 wire_type = 1 data_base64 = "` + base64.StdEncoding.EncodeToString(fixed64Data) + `" }
    field { number = 902 wire_type = 2 data_base64 = "` + base64.StdEncoding.EncodeToString(bytesData) + `" }
    field { number = 903 wire_type = 3 data_base64 = "` + base64.StdEncoding.EncodeToString(groupData) + `" }
    field { number = 904 wire_type = 5 data_base64 = "` + base64.StdEncoding.EncodeToString(fixed32Data) + `" }
  }
}
`
	doc, diags := compiler.LowerCST([]*syntax.File{parseELL(t, "uf.ell", src)}, nil)
	if len(diags) != 0 {
		t.Fatalf("unexpected diags: %v", diags)
	}
	cs := doc.Resources[0].Spec.(*ir.ClusterSpec)
	if len(cs.Passthrough.UnknownFields) != 5 {
		t.Fatalf("expected 5 unknown fields, got %d", len(cs.Passthrough.UnknownFields))
	}

	// Invalid wire type 4 (EndGroup), invalid field number, bad framing -> E3011.
	badSrc := `
cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  unknown_fields {
    field { number = 100 wire_type = 4 data_base64 = "" }
    field { number = 0 wire_type = 0 data_base64 = "Kg==" }
    field { number = 101 wire_type = 2 data_base64 = "AQID" }
  }
}
`
	_, diags = compiler.LowerCST([]*syntax.File{parseELL(t, "uf_bad.ell", badSrc)}, nil)
	e3011 := 0
	for _, d := range diags {
		if d.Code == compiler.CodeInvalidWirePayload {
			e3011++
		}
	}
	if e3011 != 3 {
		t.Errorf("expected 3 E3011 diagnostics, got %d: %v", e3011, diags)
	}
}

// TestReservedTier1KeysLockstep parses lower_tier1.go and lower_expr.go to
// ensure every Tier-1 attribute/block keyword handled in a blockBodySpec with a
// protoName is registered in schema.ReservedTier1Keys().
func TestReservedTier1KeysLockstep(t *testing.T) {
	fset := token.NewFileSet()
	reserved := schema.ReservedTier1Keys()

	constMap := map[string]string{
		"schema.BootstrapFullName":   schema.BootstrapFullName,
		"schema.ListenerFullName":    schema.ListenerFullName,
		"schema.RouteConfigFullName": schema.RouteConfigFullName,
		"schema.ClusterFullName":     schema.ClusterFullName,
		"schema.EndpointsFullName":   schema.EndpointsFullName,
		"schema.SecretFullName":      schema.SecretFullName,
	}

	resolveProtoName := func(expr ast.Expr) []string {
		switch e := expr.(type) {
		case *ast.BasicLit:
			if s, err := strconv.Unquote(e.Value); err == nil && s != "" {
				return []string{s}
			}
		case *ast.SelectorExpr:
			if id, ok := e.X.(*ast.Ident); ok {
				if v, ok := constMap[id.Name+"."+e.Sel.Name]; ok {
					return []string{v}
				}
			}
		case *ast.Ident:
			switch e.Name {
			case "tlsProtoName":
				return []string{
					"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext",
					"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext",
				}
			case "protoName":
				// Resolved via surrounding const when present; handled below if needed.
				return nil
			}
		}
		return nil
	}

	collectSwitchKeys := func(fn *ast.FuncLit) []string {
		var keys []string
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if _, isNested := n.(*ast.FuncLit); isNested && n != fn {
				return false
			}
			switch st := n.(type) {
			case *ast.SwitchStmt:
				for _, clause := range st.Body.List {
					cc, ok := clause.(*ast.CaseClause)
					if !ok {
						continue
					}
					for _, ex := range cc.List {
						if lit, ok := ex.(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if s, err := strconv.Unquote(lit.Value); err == nil {
								keys = append(keys, s)
							}
						}
					}
				}
				return false
			case *ast.IfStmt:
				// Catch simple `if it.KeyName() == "foo"` or `if it.Type.Raw == "bar"` guards.
				ast.Inspect(st.Cond, func(cn ast.Node) bool {
					if bin, ok := cn.(*ast.BinaryExpr); ok && bin.Op == token.EQL {
						if lit, ok := bin.Y.(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if s, err := strconv.Unquote(lit.Value); err == nil {
								keys = append(keys, s)
							}
						}
					}
					return true
				})
			}
			return true
		})
		return keys
	}

	checkedSpecs := 0
	for _, filename := range []string{"lower_tier1.go", "lower_expr.go"} {
		f, err := parser.ParseFile(fset, filename, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", filename, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			id, ok := cl.Type.(*ast.Ident)
			if !ok || id.Name != "blockBodySpec" {
				return true
			}
			var protoNames []string
			var keys []string
			for _, elt := range cl.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				kIdent, ok := kv.Key.(*ast.Ident)
				if !ok {
					continue
				}
				switch kIdent.Name {
				case "protoName":
					protoNames = resolveProtoName(kv.Value)
				case "onAttr", "onBlock":
					if fl, ok := kv.Value.(*ast.FuncLit); ok {
						keys = append(keys, collectSwitchKeys(fl)...)
					}
				}
			}
			if len(protoNames) == 0 {
				return true
			}
			checkedSpecs++
			for _, pn := range protoNames {
				resSet, ok := reserved[pn]
				if !ok {
					t.Errorf("%s: protoName %q missing from schema.ReservedTier1Keys()", filename, pn)
					continue
				}
				for _, k := range keys {
					if k == "raw" || k == "unknown_fields" {
						continue
					}
					if !resSet[k] {
						t.Errorf("%s: Tier-1 key %q on %s is missing from schema.ReservedTier1Keys()", filename, k, pn)
					}
				}
			}
			return true
		})
	}
	if checkedSpecs < 25 {
		t.Fatalf("expected at least 25 blockBodySpec literals with protoName, found %d", checkedSpecs)
	}
}
