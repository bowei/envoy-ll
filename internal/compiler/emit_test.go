package compiler_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

func strPtr(s string) *string { return &s }
func int32Ptr(v int32) *int32 { return &v }
func boolPtr(b bool) *bool    { return &b }

// buildSyntheticDescriptorSet builds a self-contained custom proto descriptor set
// defining acme.custom.v1.CustomFilter with wrappers, duration, timestamp, struct,
// enum, map<uint32, string>, map<string, Any>, repeated Any, and a deprecated field.
func buildSyntheticDescriptorSet() *descriptorpb.FileDescriptorSet {
	labOpt := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	labRep := descriptorpb.FieldDescriptorProto_LABEL_REPEATED

	tString := descriptorpb.FieldDescriptorProto_TYPE_STRING
	tUint32 := descriptorpb.FieldDescriptorProto_TYPE_UINT32
	tEnum := descriptorpb.FieldDescriptorProto_TYPE_ENUM
	tMsg := descriptorpb.FieldDescriptorProto_TYPE_MESSAGE

	codeMapEntry := &descriptorpb.DescriptorProto{
		Name:    strPtr("CodeMapEntry"),
		Options: &descriptorpb.MessageOptions{MapEntry: boolPtr(true)},
		Field: []*descriptorpb.FieldDescriptorProto{
			{Name: strPtr("key"), Number: int32Ptr(1), Label: &labOpt, Type: &tUint32},
			{Name: strPtr("value"), Number: int32Ptr(2), Label: &labOpt, Type: &tString},
		},
	}
	anyMapEntry := &descriptorpb.DescriptorProto{
		Name:    strPtr("AnyMapEntry"),
		Options: &descriptorpb.MessageOptions{MapEntry: boolPtr(true)},
		Field: []*descriptorpb.FieldDescriptorProto{
			{Name: strPtr("key"), Number: int32Ptr(1), Label: &labOpt, Type: &tString},
			{Name: strPtr("value"), Number: int32Ptr(2), Label: &labOpt, Type: &tMsg, TypeName: strPtr(".google.protobuf.Any")},
		},
	}

	fdp := &descriptorpb.FileDescriptorProto{
		Name:    strPtr("acme/custom/v1/custom.proto"),
		Package: strPtr("acme.custom.v1"),
		Syntax:  strPtr("proto3"),
		Dependency: []string{
			"google/protobuf/any.proto",
			"google/protobuf/duration.proto",
			"google/protobuf/empty.proto",
			"google/protobuf/struct.proto",
			"google/protobuf/timestamp.proto",
			"google/protobuf/wrappers.proto",
		},
		EnumType: []*descriptorpb.EnumDescriptorProto{
			{
				Name: strPtr("Mode"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: strPtr("MODE_UNSPECIFIED"), Number: int32Ptr(0)},
					{Name: strPtr("MODE_STRICT"), Number: int32Ptr(1)},
				},
			},
		},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name:       strPtr("CustomFilter"),
				NestedType: []*descriptorpb.DescriptorProto{codeMapEntry, anyMapEntry},
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: strPtr("max_bytes"), Number: int32Ptr(1), Label: &labOpt, Type: &tMsg, TypeName: strPtr(".google.protobuf.UInt32Value")},
					{Name: strPtr("timeout"), Number: int32Ptr(2), Label: &labOpt, Type: &tMsg, TypeName: strPtr(".google.protobuf.Duration")},
					{Name: strPtr("created_at"), Number: int32Ptr(3), Label: &labOpt, Type: &tMsg, TypeName: strPtr(".google.protobuf.Timestamp")},
					{Name: strPtr("empty_flag"), Number: int32Ptr(4), Label: &labOpt, Type: &tMsg, TypeName: strPtr(".google.protobuf.Empty")},
					{Name: strPtr("metadata"), Number: int32Ptr(5), Label: &labOpt, Type: &tMsg, TypeName: strPtr(".google.protobuf.Struct")},
					{Name: strPtr("mode"), Number: int32Ptr(6), Label: &labOpt, Type: &tEnum, TypeName: strPtr(".acme.custom.v1.Mode")},
					{Name: strPtr("code_map"), Number: int32Ptr(7), Label: &labRep, Type: &tMsg, TypeName: strPtr(".acme.custom.v1.CustomFilter.CodeMapEntry")},
					{Name: strPtr("any_map"), Number: int32Ptr(8), Label: &labRep, Type: &tMsg, TypeName: strPtr(".acme.custom.v1.CustomFilter.AnyMapEntry")},
					{Name: strPtr("any_list"), Number: int32Ptr(9), Label: &labRep, Type: &tMsg, TypeName: strPtr(".google.protobuf.Any")},
					{
						Name:    strPtr("legacy_name"),
						Number:  int32Ptr(10),
						Label:   &labOpt,
						Type:    &tString,
						Options: &descriptorpb.FieldOptions{Deprecated: boolPtr(true)},
					},
				},
			},
		},
	}

	return &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{fdp}}
}

func TestEmitTier1WrappersEmptySubmessagesNamesAndAll11HttpFilters(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	src := `
listener "l1" {
  address = "0.0.0.0:8080"
  listener_filter "tls_inspector" {}

  filter_chain {
    tls {
      name = "custom.legacy.tls"
      certificate {
        chain = file("/a.crt")
        private_key = file("/a.key")
      }
      require_client_certificate = false
    }

    http_connection_manager {
      filter_name = "envoy.http_connection_manager"
      stat_prefix = "http"
      use_remote_address = false
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "c1" }
          }
        }
      }
      http_filters {
        cors {}
        rbac {}
        ext_authz {
          http_service = {
            server_uri = {
              uri = "http://authz"
              cluster = "c1"
              timeout = 1s
            }
          }
        }
        jwt_authn {}
        local_ratelimit { stat_prefix = "rl" }
        lua { default_source_code = inline("function envoy_on_request(h) end") }
        compressor {
          compressor_library = {
            name = "gzip"
            typed_config = typed "envoy.extensions.compression.gzip.compressor.v3.Gzip" {}
          }
        }
        fault {}
        health_check { pass_through_mode = false }
        grpc_web {}
        router { filter_name = "envoy.router" }
      }
    }
  }
}

cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  circuit_breakers {
    default { max_connections = 0 }
  }
  endpoints {
    locality {
      endpoint "127.0.0.1:8080" { weight = 1 }
    }
  }
}
`
	res, diags := compiler.Compile(context.Background(), []*syntax.File{parseELL(t, "t1.ell", src)}, defaultOpts(reg, schema.FormatBootstrapYAML))
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	protos, err := res.PureProtos()
	if err != nil {
		t.Fatalf("PureProtos: %v", err)
	}
	boot := protos[0].(*bootstrapv3.Bootstrap)
	fc := boot.StaticResources.Listeners[0].FilterChains[0]

	// Non-canonical transport socket & HCM filter names preserved verbatim.
	if fc.TransportSocket.Name != "custom.legacy.tls" {
		t.Errorf("TransportSocket.Name = %q, want custom.legacy.tls", fc.TransportSocket.Name)
	}
	if fc.Filters[0].Name != "envoy.http_connection_manager" {
		t.Errorf("HCM filter name = %q, want envoy.http_connection_manager", fc.Filters[0].Name)
	}

	var hcm hcmv3.HttpConnectionManager
	if err := fc.Filters[0].GetTypedConfig().UnmarshalTo(&hcm); err != nil {
		t.Fatalf("unmarshal HCM: %v", err)
	}
	if hcm.UseRemoteAddress == nil || hcm.UseRemoteAddress.Value != false {
		t.Errorf("expected explicit UseRemoteAddress = BoolValue(false), got %v", hcm.UseRemoteAddress)
	}
	if len(hcm.HttpFilters) != 11 {
		t.Fatalf("expected all 11 Tier-1 HTTP filters, got %d", len(hcm.HttpFilters))
	}
	if hcm.HttpFilters[10].Name != "envoy.router" {
		t.Errorf("non-canonical router filter name = %q, want envoy.router", hcm.HttpFilters[10].Name)
	}
	cb := boot.StaticResources.Clusters[0].CircuitBreakers.Thresholds[0]
	if cb.MaxConnections == nil || cb.MaxConnections.Value != 0 {
		t.Errorf("expected explicit MaxConnections = UInt32Value(0), got %v", cb.MaxConnections)
	}
}

func TestEmitTier2TypedStructAndDynamicDescriptorSet(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{
		AdditionalFiles: []*descriptorpb.FileDescriptorSet{buildSyntheticDescriptorSet()},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	src := `
listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            direct_response { status = 200 }
            typed_per_filter_config = {
              "ts_v3" = typed "xds.type.v3.TypedStruct" {
                type_url = "type.googleapis.com/example.v3.Foo"
                value = { enabled = true, limit = 10 }
              }
              "ts_v1" = typed "udpa.type.v1.TypedStruct" {
                type_url = "type.googleapis.com/example.v1.Bar"
                value = { tag = "legacy" }
              }
            }
          }
        }
      }
      http_filters {
        filter "acme.custom" {
          typed "acme.custom.v1.CustomFilter" {
            max_bytes = 2MiB
            timeout = 5s
            created_at = "2026-01-02T03:04:05Z"
            empty_flag = {}
            metadata = { k = "v", n = 42, ok = true, nilv = null }
            mode = enum(99)
            code_map = { "404" = "not_found", "200" = "ok" }
            any_map = {
              "buf" = typed "envoy.extensions.filters.http.buffer.v3.Buffer" {
                max_request_bytes = 64KiB
              }
            }
            any_list = [
              typed "envoy.extensions.filters.http.router.v3.Router" {},
              any "type.googleprod.com/acme.unreg.v1.Ext" { flag = true }
            ]
            legacy_name = "old"
          }
        }
        router {}
      }
    }
  }
}
`
	res, diags := compiler.Compile(context.Background(), []*syntax.File{parseELL(t, "dyn.ell", src)}, defaultOpts(reg, schema.FormatBootstrapYAML))
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	// Expect W3003 for deprecated legacy_name and I3001 for dynamicpb CustomFilter.
	requireDiagCode(t, diags, compiler.CodeWarnDeprecatedField, diag.SeverityWarning)
	requireDiagCode(t, diags, compiler.CodeInfoDynamicPGVSkip, diag.SeverityInfo)

	// Verify TypedStruct v3 & v1 are preserved verbatim as Tier-2 Any (NOT UnregisteredAnys).
	if len(res.Envelopes[0].UnregisteredAnys) != 1 {
		t.Fatalf("expected exactly 1 unregistered Any overlay (acme.unreg.v1.Ext), got %d: %+v", len(res.Envelopes[0].UnregisteredAnys), res.Envelopes[0].UnregisteredAnys)
	}
	ov := res.Envelopes[0].UnregisteredAnys[0]
	if ov.TypeURL != "type.googleprod.com/acme.unreg.v1.Ext" {
		t.Errorf("custom domain prefix not preserved: got %q", ov.TypeURL)
	}
	if !strings.Contains(string(res.Output), "xds.type.v3.TypedStruct") || !strings.Contains(string(res.Output), "udpa.type.v1.TypedStruct") {
		t.Errorf("expected both TypedStruct v3 and v1 in YAML output:\n%s", string(res.Output))
	}
}

func TestEmitTier3RawRecursiveMergeVsCollisionAndUnknownRawFields(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Recursive non-overlapping submessage merge on tls (common_tls_context), endpoint (endpoint.hostname), and header (header.raw_value).
	mergeSrc := `
listener "l1" {
  address = "0.0.0.0:8443"
  filter_chain {
    tls {
      certificate {
        chain = file("/a.crt")
        private_key = file("/a.key")
      }
      min_version = TLSv1_2
      raw {
        common_tls_context = {
          tls_params = {
            cipher_suites = ["ECDHE-RSA-AES128-GCM-SHA256"]
          }
        }
      }
    }
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "c1" }
            request_headers {
              header "x-test" {
                value = "abc"
                raw {
                  append_action = "OVERWRITE_IF_EXISTS_OR_ADD"
                }
              }
            }
          }
        }
      }
      http_filters { router {} }
    }
  }
}

cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  endpoints {
    locality {
      endpoint "10.0.0.1:8080" {
        weight = 1
        raw {
          endpoint = {
            hostname = "pod-1.internal"
          }
        }
      }
    }
  }
}
`
	res, diags := compiler.Compile(context.Background(), []*syntax.File{parseELL(t, "merge.ell", mergeSrc)}, defaultOpts(reg, schema.FormatBootstrapYAML))
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors on recursive non-overlapping raw merge: %v", diags)
	}
	boot := res.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
	var dtls tlsv3.DownstreamTlsContext
	if err := boot.StaticResources.Listeners[0].FilterChains[0].TransportSocket.GetTypedConfig().UnmarshalTo(&dtls); err != nil {
		t.Fatalf("unmarshal DownstreamTlsContext: %v", err)
	}
	if dtls.CommonTlsContext.TlsParams.TlsMinimumProtocolVersion != tlsv3.TlsParameters_TLSv1_2 ||
		len(dtls.CommonTlsContext.TlsParams.CipherSuites) != 1 ||
		dtls.CommonTlsContext.TlsParams.CipherSuites[0] != "ECDHE-RSA-AES128-GCM-SHA256" {
		t.Errorf("recursive merge on tls_params failed: %+v", dtls.CommonTlsContext.TlsParams)
	}
	ep := boot.StaticResources.Clusters[0].LoadAssignment.Endpoints[0].LbEndpoints[0].GetEndpoint()
	if ep.GetAddress().GetSocketAddress().GetAddress() != "10.0.0.1" || ep.Hostname != "pod-1.internal" {
		t.Errorf("recursive merge on endpoint failed: %+v", ep)
	}

	// Collisions: leaf collision, inner submessage collision, map-key collision, oneof collision -> E3008.
	collideSrc := `
listener "l1" {
  address = "0.0.0.0:8443"
  filter_chain {
    tls {
      min_version = TLSv1_2
      validation {
        trusted_ca = file("/ca.pem")
      }
      raw {
        common_tls_context = {
          tls_params = {
            tls_minimum_protocol_version = "TLSv1_3"
          }
          validation_context_sds_secret_config = {
            name = "other_ca"
          }
        }
      }
    }
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc" {
        virtual_host "vh" {
          domains = ["*"]
          route {
            match { prefix = "/" }
            forward { cluster = "c1" }
            typed_per_filter_config = {
              "k1" = typed "envoy.extensions.filters.http.router.v3.Router" {}
            }
            raw {
              typed_per_filter_config = {
                "k1" = typed "envoy.extensions.filters.http.router.v3.Router" {}
              }
            }
          }
        }
      }
      http_filters { router {} }
    }
  }
}
cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  raw {
    connect_timeout = 5s
  }
}
`
	_, diags = compiler.Compile(context.Background(), []*syntax.File{parseELL(t, "collide.ell", collideSrc)}, defaultOpts(reg, schema.FormatBootstrapYAML))
	e3008 := 0
	for _, d := range diags {
		if d.Code == compiler.CodeRawCollision {
			e3008++
		}
	}
	if e3008 != 4 {
		t.Errorf("expected 4 E3008 collision errors (inner leaf, oneof, map key, root leaf), got %d: %v", e3008, diags)
	}

	// Unknown raw field -> E3009 by default, W3004 when AllowUnknownRawFields == true.
	unkRaw := parseELL(t, "unk.ell", `
cluster "c1" {
  type = STATIC
  connect_timeout = 1s
  raw {
    nonexistent_future_field = 123
  }
}
`)
	_, diags = compiler.Compile(context.Background(), []*syntax.File{unkRaw}, defaultOpts(reg, schema.FormatBootstrapYAML))
	requireDiagCode(t, diags, compiler.CodeUnknownRawField, diag.SeverityError)

	allowOpts := defaultOpts(reg, schema.FormatBootstrapYAML)
	allowOpts.AllowUnknownRawFields = true
	resAllow, diagsAllow := compiler.Compile(context.Background(), []*syntax.File{unkRaw}, allowOpts)
	requireDiagCode(t, diagsAllow, compiler.CodeWarnUnknownRawOmitted, diag.SeverityWarning)
	if len(resAllow.Output) == 0 {
		t.Errorf("expected output when AllowUnknownRawFields is true")
	}
}

func TestEmitTier3AnyOptionsAnyRawSkipEncodeAndUnknownFieldsWireRoundTrip(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// 1. E3010 on unregistered typed, and on unregistered any when AllowUnresolved == false.
	unregSrc := `
listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      http_filters {
        filter "f1" {
          typed "acme.missing.v1.Missing" {}
        }
        filter "f2" {
          any "acme.missing.v1.AlsoMissing" { a = 1 }
        }
        router {}
      }
    }
  }
}
`
	optsNoUnres := defaultOpts(reg, schema.FormatBootstrapYAML)
	optsNoUnres.AllowUnresolved = false
	_, diags := compiler.Compile(context.Background(), []*syntax.File{parseELL(t, "u.ell", unregSrc)}, optsNoUnres)
	e3010 := 0
	for _, d := range diags {
		if d.Code == compiler.CodeUnregisteredType {
			e3010++
		}
	}
	if e3010 != 2 {
		t.Errorf("expected 2 E3010 diagnostics, got %d: %v", e3010, diags)
	}

	// 2. I3002 when any "<registered_type>" matches a registered descriptor in SchemaRegistry.
	regAnySrc := `
listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc" {}
      http_filters {
        filter "envoy.filters.http.buffer" {
          any "type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer" {
            max_request_bytes = 1024
          }
        }
        router {}
      }
    }
  }
}
`
	resRegAny, diagsRegAny := compiler.Compile(context.Background(), []*syntax.File{parseELL(t, "ra.ell", regAnySrc)}, defaultOpts(reg, schema.FormatBootstrapYAML))
	requireDiagCode(t, diagsRegAny, compiler.CodeInfoAnyRegistered, diag.SeverityInfo)
	if _, err := resRegAny.PureProtos(); err != nil {
		t.Errorf("expected registered any to compile via Tier-2 with PureProtos() succeeding, got err: %v", err)
	}

	// 3. any_raw -> E3012 on YAML/JSON encode, bypassed cleanly when SkipEncode == true!
	rawBytes := []byte{0x08, 0x96, 0x01}
	anyRawSrc := `
listener "l1" {
  address = "0.0.0.0:8080"
  filter_chain {
    http_connection_manager {
      stat_prefix = "http"
      route_config "rc" {}
      http_filters {
        filter "acme.bin" {
          any_raw "type.googleprod.com/acme.bin.v1.Cfg" {
            value_base64 = "` + base64.StdEncoding.EncodeToString(rawBytes) + `"
          }
        }
        router {}
      }
    }
  }
}
`
	fAnyRaw := parseELL(t, "anyraw.ell", anyRawSrc)
	resErr, diagsErr := compiler.Compile(context.Background(), []*syntax.File{fAnyRaw}, defaultOpts(reg, schema.FormatBootstrapYAML))
	requireDiagCode(t, diagsErr, compiler.CodeAnyRawWireEncode, diag.SeverityError)
	if resErr.Output != nil {
		t.Errorf("expected nil Output on E3012")
	}

	skipOpts := defaultOpts(reg, schema.FormatBootstrapYAML)
	skipOpts.SkipEncode = true
	resSkip, diagsSkip := compiler.Compile(context.Background(), []*syntax.File{fAnyRaw}, skipOpts)
	if diag.HasErrors(diagsSkip) {
		t.Fatalf("expected 0 errors with SkipEncode: true on any_raw, got: %v", diagsSkip)
	}
	if resSkip.Output != nil {
		t.Errorf("expected Output == nil when SkipEncode == true")
	}
	boot := resSkip.Envelopes[0].Message.(*bootstrapv3.Bootstrap)
	var hcm hcmv3.HttpConnectionManager
	_ = boot.StaticResources.Listeners[0].FilterChains[0].Filters[0].GetTypedConfig().UnmarshalTo(&hcm)
	gotAny := hcm.HttpFilters[0].GetTypedConfig()
	if gotAny.TypeUrl != "type.googleprod.com/acme.bin.v1.Cfg" || !bytes.Equal(gotAny.Value, rawBytes) {
		t.Errorf("any_raw not preserved verbatim: TypeUrl=%q Value=%x", gotAny.TypeUrl, gotAny.Value)
	}

	// 4. unknown_fields wire round-trip across all 5 wire types (0, 1, 2, 3, 5).
	v0 := protowire.AppendVarint(nil, 12345)
	v1 := protowire.AppendFixed64(nil, 0xdeadbeefcafebabe)
	v2 := protowire.AppendBytes(nil, []byte("envoy-unknown"))
	innerField := protowire.AppendTag(nil, 1, protowire.VarintType)
	innerField = protowire.AppendVarint(innerField, 7)
	v3 := append(innerField, protowire.AppendTag(nil, 903, protowire.EndGroupType)...)
	v5 := protowire.AppendFixed32(nil, 0x12345678)

	ufSrc := `
cluster "uf_cluster" {
  type = STATIC
  connect_timeout = 1s
  unknown_fields {
    field { number = 900 wire_type = 0 data_base64 = "` + base64.StdEncoding.EncodeToString(v0) + `" }
    field { number = 901 wire_type = 1 data_base64 = "` + base64.StdEncoding.EncodeToString(v1) + `" }
    field { number = 902 wire_type = 2 data_base64 = "` + base64.StdEncoding.EncodeToString(v2) + `" }
    field { number = 903 wire_type = 3 data_base64 = "` + base64.StdEncoding.EncodeToString(v3) + `" }
    field { number = 904 wire_type = 5 data_base64 = "` + base64.StdEncoding.EncodeToString(v5) + `" }
  }
}
`
	resUF, diagsUF := compiler.Compile(context.Background(), []*syntax.File{parseELL(t, "uf_rt.ell", ufSrc)}, skipOpts)
	if diag.HasErrors(diagsUF) {
		t.Fatalf("unexpected errors: %v", diagsUF)
	}
	cOrig := resUF.Envelopes[0].Message.(*bootstrapv3.Bootstrap).StaticResources.Clusters[0]
	wireBytes, err := proto.Marshal(cOrig)
	if err != nil {
		t.Fatalf("proto.Marshal: %v", err)
	}
	var cDec clusterv3.Cluster
	if err := proto.Unmarshal(wireBytes, &cDec); err != nil {
		t.Fatalf("proto.Unmarshal: %v", err)
	}
	gotUnk := cDec.ProtoReflect().GetUnknown()
	if !bytes.Equal(gotUnk, cOrig.ProtoReflect().GetUnknown()) {
		t.Fatalf("unknown fields mismatch after proto.Marshal/Unmarshal")
	}

	// Parse decoded unknown fields to verify all 5 field numbers and wire types survived intact.
	type parsedUF struct {
		num protoreflect.FieldNumber
		wt  protowire.Type
		val []byte
	}
	var parsed []parsedUF
	rem := gotUnk
	for len(rem) > 0 {
		num, wt, n := protowire.ConsumeTag(rem)
		if n < 0 {
			t.Fatalf("ConsumeTag failed: %d", n)
		}
		rem = rem[n:]
		m := protowire.ConsumeFieldValue(num, wt, rem)
		if m < 0 {
			t.Fatalf("ConsumeFieldValue failed: %d", m)
		}
		parsed = append(parsed, parsedUF{num: num, wt: wt, val: rem[:m]})
		rem = rem[m:]
	}
	if len(parsed) != 5 {
		t.Fatalf("expected 5 decoded unknown fields, got %d", len(parsed))
	}
	wantVals := [][]byte{v0, v1, v2, v3, v5}
	for i, p := range parsed {
		if !bytes.Equal(p.val, wantVals[i]) {
			t.Errorf("unknown field %d value mismatch: got %x want %x", i, p.val, wantVals[i])
		}
	}
}
