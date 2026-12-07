package schema

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// buildAuditDescriptorSet constructs a synthetic FileDescriptorSet containing:
//   - acme/filters/http/audit/v1/audit.proto (depends on common.proto + duration.proto)
//   - acme/filters/http/audit/v1/common.proto
//
// Deliberately emitted out-of-order (audit.proto BEFORE common.proto) to verify
// Kahn topological sorting in LoadDescriptorSet.
func buildAuditDescriptorSet(includeDuration bool) *descriptorpb.FileDescriptorSet {
	commonFile := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("acme/filters/http/audit/v1/common.proto"),
		Package: proto.String("acme.filters.http.audit.v1"),
		Syntax:  proto.String("proto3"),
		EnumType: []*descriptorpb.EnumDescriptorProto{
			{
				Name: proto.String("AuditMode"),
				Value: []*descriptorpb.EnumValueDescriptorProto{
					{Name: proto.String("AUDIT_MODE_UNSPECIFIED"), Number: proto.Int32(0)},
					{Name: proto.String("STRICT"), Number: proto.Int32(1)},
					{Name: proto.String("PERMISSIVE"), Number: proto.Int32(2)},
				},
			},
		},
	}

	auditFile := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("acme/filters/http/audit/v1/audit.proto"),
		Package: proto.String("acme.filters.http.audit.v1"),
		Syntax:  proto.String("proto3"),
		Dependency: []string{
			"acme/filters/http/audit/v1/common.proto",
			"google/protobuf/duration.proto",
		},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("AuditConfig"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("mode"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(),
						TypeName: proto.String(".acme.filters.http.audit.v1.AuditMode"),
					},
					{
						Name:   proto.String("sample_rate"),
						Number: proto.Int32(2),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_UINT32.Enum(),
					},
					{
						Name:     proto.String("flush_interval"),
						Number:   proto.Int32(3),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".google.protobuf.Duration"),
					},
					{
						Name:     proto.String("tags"),
						Number:   proto.Int32(4),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".acme.filters.http.audit.v1.AuditConfig.TagsEntry"),
					},
				},
				NestedType: []*descriptorpb.DescriptorProto{
					{
						Name:    proto.String("TagsEntry"),
						Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
						Field: []*descriptorpb.FieldDescriptorProto{
							{
								Name:   proto.String("key"),
								Number: proto.Int32(1),
								Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
							{
								Name:   proto.String("value"),
								Number: proto.Int32(2),
								Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
						},
					},
				},
			},
		},
	}

	files := []*descriptorpb.FileDescriptorProto{auditFile, commonFile}
	if includeDuration {
		files = append(files, protodesc.ToFileDescriptorProto(durationpb.File_google_protobuf_duration_proto))
	}
	return &descriptorpb.FileDescriptorSet{File: files}
}

func assertSchemaErrorCode(t *testing.T, err error, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %s, got nil", wantCode)
	}
	var se *SchemaError
	if !errors.As(err, &se) {
		t.Fatalf("expected *SchemaError with code %s, got %T: %v", wantCode, err, err)
	}
	if se.Diagnostic.Code != wantCode {
		t.Fatalf("expected diagnostic code %s, got %s (%s)", wantCode, se.Diagnostic.Code, se.Diagnostic.Message)
	}
}

func TestRegistryBundledTypesAndTiers(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}

	// Verify Tier-1 types are registered and classified as Tier1Sugared.
	tier1Checks := []string{
		"envoy.config.bootstrap.v3.Bootstrap",
		"envoy.config.listener.v3.Listener",
		"envoy.config.listener.v3.FilterChain",
		"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager",
		"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy",
		"envoy.config.route.v3.RouteConfiguration",
		"envoy.config.route.v3.VirtualHost",
		"envoy.config.route.v3.Route",
		"envoy.config.cluster.v3.Cluster",
		"envoy.config.endpoint.v3.ClusterLoadAssignment",
		"envoy.extensions.transport_sockets.tls.v3.Secret",
		"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext",
		"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext",
		"envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector",
		"envoy.extensions.filters.listener.http_inspector.v3.HttpInspector",
		"envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol",
		"envoy.extensions.access_loggers.file.v3.FileAccessLog",
		"envoy.extensions.access_loggers.stream.v3.StdoutAccessLog",
		"envoy.extensions.access_loggers.stream.v3.StderrAccessLog",
		"envoy.extensions.filters.http.router.v3.Router",
		"envoy.extensions.filters.http.cors.v3.Cors",
		"envoy.extensions.filters.http.rbac.v3.RBAC",
		"envoy.extensions.filters.http.ext_authz.v3.ExtAuthz",
		"envoy.extensions.filters.http.jwt_authn.v3.JwtAuthentication",
		"envoy.extensions.filters.http.local_ratelimit.v3.LocalRateLimit",
		"envoy.extensions.filters.http.lua.v3.Lua",
		"envoy.extensions.filters.http.compressor.v3.Compressor",
		"envoy.extensions.filters.http.fault.v3.HTTPFault",
		"envoy.extensions.filters.http.health_check.v3.HealthCheck",
		"envoy.extensions.filters.http.grpc_web.v3.GrpcWeb",
	}
	for _, fn := range tier1Checks {
		if _, ok := reg.FindMessageByURL(fn); !ok {
			t.Errorf("expected bundled Tier-1 type %q to be registered", fn)
		}
		if got := reg.ClassifyType(fn); got != Tier1Sugared {
			t.Errorf("ClassifyType(%q) = %v, want Tier1Sugared", fn, got)
		}
		if got := reg.ClassifyType("type.googleapis.com/" + fn); got != Tier1Sugared {
			t.Errorf("ClassifyType(type.googleapis.com/%s) = %v, want Tier1Sugared", fn, got)
		}
	}

	// Explicit TypedStruct Law (ADR-003): both v3 and udpa v1 MUST be Tier2SchemaDriven.
	for _, ts := range []string{
		"xds.type.v3.TypedStruct",
		"type.googleapis.com/xds.type.v3.TypedStruct",
		"udpa.type.v1.TypedStruct",
		"type.googleapis.com/udpa.type.v1.TypedStruct",
		"envoy.extensions.filters.http.buffer.v3.Buffer",
		"envoy.extensions.transport_sockets.raw_buffer.v3.RawBuffer",
	} {
		if _, ok := reg.FindMessageByURL(ts); !ok {
			t.Errorf("expected Tier-2 type %q to be registered", ts)
		}
		if got := reg.ClassifyType(ts); got != Tier2SchemaDriven {
			t.Errorf("ClassifyType(%q) = %v, want Tier2SchemaDriven", ts, got)
		}
	}

	// Unregistered extension classifies as Tier3Opaque.
	if got := reg.ClassifyType("type.googleapis.com/acme.filters.http.audit.v1.AuditConfig"); got != Tier3Opaque {
		t.Errorf("ClassifyType(AuditConfig) = %v, want Tier3Opaque", got)
	}
	if Tier1Sugared.String() != "tier1" || Tier2SchemaDriven.String() != "tier2" || Tier3Opaque.String() != "tier3" {
		t.Errorf("unexpected SupportTier.String() outputs")
	}
}

func TestCanonicalFilterMappingsAndNormalize(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	shortTests := []struct {
		short     string
		wantCanon string
		wantURL   string
	}{
		{"tls_inspector", "envoy.filters.listener.tls_inspector", "type.googleapis.com/envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector"},
		{"http_inspector", "envoy.filters.listener.http_inspector", "type.googleapis.com/envoy.extensions.filters.listener.http_inspector.v3.HttpInspector"},
		{"proxy_protocol", "envoy.filters.listener.proxy_protocol", "type.googleapis.com/envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol"},
		{"http_connection_manager", "envoy.filters.network.http_connection_manager", "type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager"},
		{"tcp_proxy", "envoy.filters.network.tcp_proxy", "type.googleapis.com/envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy"},
		{"router", "envoy.filters.http.router", "type.googleapis.com/envoy.extensions.filters.http.router.v3.Router"},
		{"cors", "envoy.filters.http.cors", "type.googleapis.com/envoy.extensions.filters.http.cors.v3.Cors"},
		{"rbac", "envoy.filters.http.rbac", "type.googleapis.com/envoy.extensions.filters.http.rbac.v3.RBAC"},
		{"ext_authz", "envoy.filters.http.ext_authz", "type.googleapis.com/envoy.extensions.filters.http.ext_authz.v3.ExtAuthz"},
		{"jwt_authn", "envoy.filters.http.jwt_authn", "type.googleapis.com/envoy.extensions.filters.http.jwt_authn.v3.JwtAuthentication"},
		{"local_ratelimit", "envoy.filters.http.local_ratelimit", "type.googleapis.com/envoy.extensions.filters.http.local_ratelimit.v3.LocalRateLimit"},
		{"lua", "envoy.filters.http.lua", "type.googleapis.com/envoy.extensions.filters.http.lua.v3.Lua"},
		{"compressor", "envoy.filters.http.compressor", "type.googleapis.com/envoy.extensions.filters.http.compressor.v3.Compressor"},
		{"fault", "envoy.filters.http.fault", "type.googleapis.com/envoy.extensions.filters.http.fault.v3.HTTPFault"},
		{"health_check", "envoy.filters.http.health_check", "type.googleapis.com/envoy.extensions.filters.http.health_check.v3.HealthCheck"},
		{"grpc_web", "envoy.filters.http.grpc_web", "type.googleapis.com/envoy.extensions.filters.http.grpc_web.v3.GrpcWeb"},
		{"file", "envoy.access_loggers.file", "type.googleapis.com/envoy.extensions.access_loggers.file.v3.FileAccessLog"},
		{"stdout", "envoy.access_loggers.stdout", "type.googleapis.com/envoy.extensions.access_loggers.stream.v3.StdoutAccessLog"},
		{"stderr", "envoy.access_loggers.stderr", "type.googleapis.com/envoy.extensions.access_loggers.stream.v3.StderrAccessLog"},
		{"downstream_tls", "envoy.transport_sockets.tls", "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext"},
		{"upstream_tls", "envoy.transport_sockets.tls", "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext"},
		{"raw_buffer", "envoy.transport_sockets.raw_buffer", "type.googleapis.com/envoy.extensions.transport_sockets.raw_buffer.v3.RawBuffer"},
	}

	for _, tc := range shortTests {
		u, ok := reg.TypeURLForShortName(tc.short)
		if !ok || u != tc.wantURL {
			t.Errorf("TypeURLForShortName(%q) = (%q, %v), want (%q, true)", tc.short, u, ok, tc.wantURL)
		}
		canon, ok := reg.CanonicalFilterName(u)
		if !ok || canon != tc.wantCanon {
			t.Errorf("CanonicalFilterName(%q) = (%q, %v), want (%q, true)", u, canon, ok, tc.wantCanon)
		}
	}

	// Tier-2 Buffer canonical filter name.
	if canon, ok := reg.CanonicalFilterName("envoy.extensions.filters.http.buffer.v3.Buffer"); !ok || canon != "envoy.filters.http.buffer" {
		t.Errorf("CanonicalFilterName(Buffer) = (%q, %v), want (envoy.filters.http.buffer, true)", canon, ok)
	}

	// NormalizeTypeURL checks.
	if got := reg.NormalizeTypeURL("envoy.config.listener.v3.Listener"); got != "type.googleapis.com/envoy.config.listener.v3.Listener" {
		t.Errorf("NormalizeTypeURL bare = %q", got)
	}
	if got := reg.NormalizeTypeURL("type.googleprod.com/envoy.config.listener.v3.Listener"); got != "type.googleapis.com/envoy.config.listener.v3.Listener" {
		t.Errorf("NormalizeTypeURL custom prefix = %q", got)
	}
	if got := reg.NormalizeTypeURL(""); got != "" {
		t.Errorf("NormalizeTypeURL empty = %q", got)
	}

	// DescribeType & ListTypes deterministic ordering.
	md, ti, ok := reg.DescribeType("envoy.extensions.filters.http.router.v3.Router")
	if !ok || md == nil || ti.Tier != Tier1Sugared || ti.TypeURL != "type.googleapis.com/envoy.extensions.filters.http.router.v3.Router" {
		t.Fatalf("DescribeType(Router) unexpected: md=%v ti=%+v ok=%v", md, ti, ok)
	}
	listed := reg.ListTypes("envoy.extensions.filters.http.router.")
	if len(listed) == 0 {
		t.Fatalf("ListTypes returned empty for router prefix")
	}
	for i := 1; i < len(listed); i++ {
		if listed[i-1].FullName >= listed[i].FullName {
			t.Fatalf("ListTypes not strictly sorted: %q >= %q", listed[i-1].FullName, listed[i].FullName)
		}
	}
}

func TestDynamicDescriptorSetAndRaceIsolation(t *testing.T) {
	fds := buildAuditDescriptorSet(true)

	// Also test loading from a .pb file via RegistryOptions.DescriptorSetPaths.
	tmpDir := t.TempDir()
	pbPath := filepath.Join(tmpDir, "audit.pb")
	rawBytes, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("marshal fds: %v", err)
	}
	if err := os.WriteFile(pbPath, rawBytes, 0o600); err != nil {
		t.Fatalf("write pb: %v", err)
	}

	regWithAudit, err := NewRegistry(RegistryOptions{DescriptorSetPaths: []string{pbPath}})
	if err != nil {
		t.Fatalf("NewRegistry with audit.pb failed: %v", err)
	}
	regClean, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry clean failed: %v", err)
	}

	auditFullName := protoreflect.FullName("acme.filters.http.audit.v1.AuditConfig")

	// Verify AuditConfig is registered in regWithAudit (Tier2SchemaDriven),
	// NOT in regClean (Tier3Opaque), and NEVER mutated protoregistry.GlobalTypes/GlobalFiles.
	if _, ok := regWithAudit.FindMessageByName(auditFullName); !ok {
		t.Fatalf("expected AuditConfig in regWithAudit")
	}
	if got := regWithAudit.ClassifyType(string(auditFullName)); got != Tier2SchemaDriven {
		t.Fatalf("ClassifyType(AuditConfig) in regWithAudit = %v, want Tier2SchemaDriven", got)
	}
	if _, ok := regClean.FindMessageByName(auditFullName); ok {
		t.Fatalf("regClean should NOT see AuditConfig from regWithAudit")
	}
	if _, err := protoregistry.GlobalTypes.FindMessageByName(auditFullName); err == nil {
		t.Fatalf("protoregistry.GlobalTypes was mutated with AuditConfig!")
	}
	if _, err := protoregistry.GlobalFiles.FindFileByPath("acme/filters/http/audit/v1/audit.proto"); err == nil {
		t.Fatalf("protoregistry.GlobalFiles was mutated with audit.proto!")
	}

	// Idempotent re-load of identical descriptors (including bundled wrappers.proto) succeeds.
	idempotentFDS := &descriptorpb.FileDescriptorSet{
		File: append([]*descriptorpb.FileDescriptorProto{
			protodesc.ToFileDescriptorProto(wrapperspb.File_google_protobuf_wrappers_proto),
		}, fds.File...),
	}
	if err := regWithAudit.LoadDescriptorSet(idempotentFDS); err != nil {
		t.Fatalf("idempotent reload failed: %v", err)
	}

	// Incompatible descriptor conflict -> E2002.
	conflictFDS := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("acme/filters/http/audit/v1/common.proto"),
				Package: proto.String("acme.filters.http.audit.v1"),
				Syntax:  proto.String("proto3"),
				EnumType: []*descriptorpb.EnumDescriptorProto{
					{
						Name: proto.String("AuditMode"),
						Value: []*descriptorpb.EnumValueDescriptorProto{
							{Name: proto.String("AUDIT_MODE_UNSPECIFIED"), Number: proto.Int32(0)},
							{Name: proto.String("STRICT"), Number: proto.Int32(99)}, // conflicting enum number
						},
					},
				},
			},
		},
	}
	assertSchemaErrorCode(t, regWithAudit.LoadDescriptorSet(conflictFDS), "E2002")

	// Missing transitive import -> E2003.
	missingDepFDS := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:       proto.String("acme/missing/v1/foo.proto"),
				Package:    proto.String("acme.missing.v1"),
				Syntax:     proto.String("proto3"),
				Dependency: []string{"acme/does_not_exist/v1/bar.proto"},
			},
		},
	}
	assertSchemaErrorCode(t, regClean.LoadDescriptorSet(missingDepFDS), "E2003")

	// Cyclic import graph -> E2004.
	cycleFDS := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:       proto.String("acme/cycle/a.proto"),
				Package:    proto.String("acme.cycle"),
				Syntax:     proto.String("proto3"),
				Dependency: []string{"acme/cycle/b.proto"},
			},
			{
				Name:       proto.String("acme/cycle/b.proto"),
				Package:    proto.String("acme.cycle"),
				Syntax:     proto.String("proto3"),
				Dependency: []string{"acme/cycle/a.proto"},
			},
		},
	}
	assertSchemaErrorCode(t, regClean.LoadDescriptorSet(cycleFDS), "E2004")

	// Concurrency test under -race: concurrent readers & dynamic loaders on the
	// same SchemaRegistry instance.
	sharedReg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry shared: %v", err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for iter := 0; iter < 50; iter++ {
				if id%2 == 0 {
					_ = sharedReg.LoadDescriptorSet(fds)
				}
				_, _ = sharedReg.FindMessageByURL("type.googleapis.com/acme.filters.http.audit.v1.AuditConfig")
				_ = sharedReg.ClassifyType("acme.filters.http.audit.v1.AuditConfig")
				_, _, _ = sharedReg.DescribeType("envoy.config.bootstrap.v3.Bootstrap")
				_ = sharedReg.ListTypes("acme.")
				_, _ = sharedReg.Resolver().FindMessageByURL("type.googleapis.com/envoy.config.listener.v3.Listener")
				_, _ = sharedReg.ExtensionResolver().FindExtensionByName("does.not.exist")
			}
		}(g)
	}
	wg.Wait()
	if _, ok := sharedReg.FindMessageByName(auditFullName); !ok {
		t.Fatalf("expected AuditConfig to be present in sharedReg after concurrent loads")
	}
}
