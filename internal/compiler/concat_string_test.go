package compiler_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

func TestConcatStringCompilesIdenticallyToSingleString(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	singleSrc := `envoy_api = "v3"

listener "l1" {
  address = "0.0.0.0:8080"

  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress_http"

      access_log "envoy.access_loggers.stdout" {
        typed "envoy.extensions.access_loggers.stream.v3.StdoutAccessLog" {
          log_format = {
            text_format_source = {
              inline_string = "[egress] authority=%REQ(:AUTHORITY)% down_bytes=%BYTES_SENT%\n",
            },
          }
        }
      }

      route_config "r1" {
        virtual_host "vh1" {
          domains = ["api.example.com"]

          route {
            match {
              prefix = "/"
            }
            direct_response {
              status = 200
              body = inline("hello world from inline\n")
            }
          }
        }
      }

      http_filters {
        router {}
      }
    }
  }
}
`

	concatSrc := `envoy_api = "v3"

listener "l1" {
  address = (
    "0.0.0.0"
    ":8080"
  )

  filter_chain {
    http_connection_manager {
      stat_prefix = "ingress_http"

      access_log "envoy.access_loggers.stdout" {
        typed "envoy.extensions.access_loggers.stream.v3.StdoutAccessLog" {
          log_format = {
            text_format_source = {
              inline_string = (
                "[egress] "
                "authority=%REQ(:AUTHORITY)% "
                "down_bytes=%BYTES_SENT%\n"
              ),
            },
          }
        }
      }

      route_config "r1" {
        virtual_host "vh1" {
          domains = [
            (
              "api."
              "example.com"
            ),
          ]

          route {
            match {
              prefix = "/"
            }
            direct_response {
              status = 200
              body = inline((
                "hello "
                "world from "
                "inline\n"
              ))
            }
          }
        }
      }

      http_filters {
        router {}
      }
    }
  }
}
`

	compileSrc := func(name, src string) *compiler.CompileResult {
		t.Helper()
		f, pDiags := syntax.Parse(name, []byte(src))
		if diag.HasErrors(pDiags) {
			t.Fatalf("Parse(%s): %v", name, pDiags)
		}
		res, cDiags := compiler.Compile(context.Background(), []*syntax.File{f}, defaultOpts(reg, schema.FormatBootstrapYAML))
		if diag.HasErrors(cDiags) {
			t.Fatalf("Compile(%s): %v", name, cDiags)
		}
		return res
	}

	resSingle := compileSrc("single.ell", singleSrc)
	resConcat := compileSrc("concat.ell", concatSrc)

	if !bytes.Equal(resSingle.Output, resConcat.Output) {
		t.Fatalf("concatenated string compilation differs from single string:\n--- single ---\n%s\n--- concat ---\n%s", resSingle.Output, resConcat.Output)
	}
}

func TestConcatStringRejectedInTypeAlias(t *testing.T) {
	src := `envoy_api = "v3"

%type_alias {
  core = (
    "envoy.config."
    "core.v3"
  )
}
`
	f, pDiags := syntax.Parse("bad_alias.ell", []byte(src))
	if diag.HasErrors(pDiags) {
		t.Fatalf("Parse: %v", pDiags)
	}
	_, cDiags := compiler.Compile(context.Background(), []*syntax.File{f}, compiler.CompileOptions{
		Format: schema.FormatBootstrapYAML,
	})
	found := false
	for _, d := range cDiags {
		if d.Code == compiler.CodeInvalidTypeAlias {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected %s for ConcatStringExpr in %%type_alias, got %v", compiler.CodeInvalidTypeAlias, cDiags)
	}
}
