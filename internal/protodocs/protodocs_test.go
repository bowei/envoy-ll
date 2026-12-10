package protodocs_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/envoy-little-lang/ell/internal/protodocs"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestBundledCoverageAgainstSchemaRegistry(t *testing.T) {
	idx, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("Bundled() error: %v", err)
	}
	if idx.SchemaVersion != protodocs.SchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", idx.SchemaVersion, protodocs.SchemaVersion)
	}
	if idx.EnvoyVersion == "" {
		t.Fatal("EnvoyVersion should not be empty")
	}

	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry() error: %v", err)
	}

	var missingEnvoy []string
	var envoyTotal, envoyDocumented int
	for _, ti := range reg.ListTypes("") {
		if !strings.HasPrefix(ti.FullName, "envoy.") && !strings.HasPrefix(ti.FullName, "xds.") {
			continue
		}
		envoyTotal++
		md, ok := idx.Messages[ti.FullName]
		if !ok {
			missingEnvoy = append(missingEnvoy, ti.FullName)
			continue
		}
		if md.Doc != "" {
			envoyDocumented++
		}
	}
	if len(missingEnvoy) > 0 {
		t.Fatalf("missing %d Envoy/xDS types from bundled docs (first 10): %v", len(missingEnvoy), missingEnvoy[:min(10, len(missingEnvoy))])
	}
	if envoyTotal < 1000 {
		t.Fatalf("expected >= 1000 Envoy/xDS types, got %d", envoyTotal)
	}
	if pct := float64(envoyDocumented) / float64(envoyTotal); pct < 0.70 {
		t.Fatalf("documented message ratio %.1f%% (%d/%d) below 70%% threshold", pct*100, envoyDocumented, envoyTotal)
	}
}

func TestBundledSpotChecksAndCleaning(t *testing.T) {
	idx, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("Bundled() error: %v", err)
	}

	// Cluster message, fields, oneofs, and nested enum.
	cluster := idx.Messages["envoy.config.cluster.v3.Cluster"]
	if cluster == nil {
		t.Fatal("missing Cluster doc")
	}
	if cluster.Title != "Cluster configuration" {
		t.Errorf("Cluster.Title = %q, want %q", cluster.Title, "Cluster configuration")
	}
	if !strings.Contains(cluster.Doc, "upstream cluster") {
		t.Errorf("Cluster.Doc unexpected: %q", cluster.Doc)
	}
	if strings.Contains(cluster.Doc, "[#next-free-field") {
		t.Errorf("Cluster.Doc leaked internal directive: %q", cluster.Doc)
	}
	ct := cluster.Fields["connect_timeout"]
	if ct == nil || !strings.Contains(ct.Doc, "timeout") || ct.TypeRef != "google.protobuf.Duration" {
		t.Errorf("Cluster.connect_timeout unexpected: %+v", ct)
	}
	typeField := cluster.Fields["type"]
	if typeField == nil || typeField.Oneof != "cluster_discovery_type" {
		t.Errorf("Cluster.type unexpected: %+v", typeField)
	}
	if typeField.TypeRef != "envoy.config.cluster.v3.Cluster.DiscoveryType" {
		t.Errorf("Cluster.type TypeRef = %q", typeField.TypeRef)
	}
	discEnum := idx.Enums["envoy.config.cluster.v3.Cluster.DiscoveryType"]
	if discEnum == nil || discEnum.Values["STATIC"] == nil || discEnum.Values["STRICT_DNS"] == nil {
		t.Errorf("Cluster.DiscoveryType enum incomplete: %+v", discEnum)
	}

	// HttpConnectionManager inherits file-level [#protodoc-title:] and [#extension:].
	hcm := idx.Messages["envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager"]
	if hcm == nil {
		t.Fatal("missing HttpConnectionManager doc")
	}
	if hcm.Title != "HTTP connection manager" {
		t.Errorf("HCM.Title = %q", hcm.Title)
	}
	if hcm.Extension != "envoy.filters.network.http_connection_manager" {
		t.Errorf("HCM.Extension = %q", hcm.Extension)
	}
	if hcm.Doc == "" {
		t.Error("HCM.Doc should inherit file overview")
	}

	// Listener inherits file-level title/overview even though it is not message index 0.
	listener := idx.Messages["envoy.config.listener.v3.Listener"]
	if listener == nil || listener.Title != "Listener configuration" || listener.Doc == "" {
		t.Errorf("Listener primary doc unexpected: %+v", listener)
	}

	// CNCF xDS Matcher (stripped in cncf/xds/go .pb.go, present from upstream .proto).
	matcher := idx.Messages["xds.type.matcher.v3.Matcher"]
	if matcher == nil || !strings.Contains(matcher.Doc, "matching tree") {
		t.Errorf("xds Matcher doc missing or unexpected: %+v", matcher)
	}

	// Protobuf WKT Duration.
	dur := idx.Messages["google.protobuf.Duration"]
	if dur == nil || !strings.Contains(dur.Doc, "span of time") {
		t.Errorf("Duration doc missing or unexpected: %+v", dur)
	}
}

func TestSubsetPruningAndDeterminism(t *testing.T) {
	idx, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("Bundled() error: %v", err)
	}

	sub := idx.Subset([]string{"envoy.config.cluster.v3.Cluster"}, nil, 0)
	if len(sub.Messages) != 1 {
		t.Fatalf("expected 1 message at depth 0, got %d", len(sub.Messages))
	}
	if sub.Enums["envoy.config.cluster.v3.Cluster.DiscoveryType"] == nil {
		t.Fatal("expected directly referenced enum Cluster.DiscoveryType in depth-0 subset")
	}

	sub1 := idx.Subset([]string{"envoy.config.cluster.v3.Cluster"}, nil, 1)
	if len(sub1.Messages) <= 1 || len(sub1.Messages) >= len(idx.Messages)/2 {
		t.Fatalf("unexpected depth-1 subset size: %d (full=%d)", len(sub1.Messages), len(idx.Messages))
	}
	if sub1.Messages["google.protobuf.Duration"] == nil {
		t.Fatal("expected direct field target google.protobuf.Duration in depth-1 subset")
	}

	gz1, err := protodocs.MarshalGzip(sub1)
	if err != nil {
		t.Fatalf("MarshalGzip #1: %v", err)
	}
	gz2, err := protodocs.MarshalGzip(sub1)
	if err != nil {
		t.Fatalf("MarshalGzip #2: %v", err)
	}
	if !bytes.Equal(gz1, gz2) {
		t.Fatal("MarshalGzip output is non-deterministic")
	}
	roundTrip, err := protodocs.UnmarshalGzip(gz1)
	if err != nil {
		t.Fatalf("UnmarshalGzip: %v", err)
	}
	if len(roundTrip.Messages) != len(sub1.Messages) || len(roundTrip.Enums) != len(sub1.Enums) {
		t.Fatalf("round-trip mismatch: got %d msgs / %d enums", len(roundTrip.Messages), len(roundTrip.Enums))
	}
}

func TestExtractFromSyntheticDescriptorSet(t *testing.T) {
	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("acme/custom/v1/filter.proto"),
				Package: proto.String("acme.custom.v1"),
				MessageType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("CustomFilter"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{
								Name:     proto.String("mode"),
								Number:   proto.Int32(1),
								Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:     descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(),
								TypeName: proto.String(".acme.custom.v1.Mode"),
							},
						},
					},
				},
				EnumType: []*descriptorpb.EnumDescriptorProto{
					{
						Name: proto.String("Mode"),
						Value: []*descriptorpb.EnumValueDescriptorProto{
							{Name: proto.String("MODE_UNSPECIFIED"), Number: proto.Int32(0)},
							{Name: proto.String("MODE_STRICT"), Number: proto.Int32(1)},
						},
					},
				},
				SourceCodeInfo: &descriptorpb.SourceCodeInfo{
					Location: []*descriptorpb.SourceCodeInfo_Location{
						{Path: []int32{4, 0}, LeadingComments: proto.String(" Custom filter config.\n")},
						{Path: []int32{4, 0, 2, 0}, LeadingComments: proto.String(" Operating mode.\n")},
						{Path: []int32{5, 0}, LeadingComments: proto.String(" Mode enum.\n")},
						{Path: []int32{5, 0, 2, 1}, LeadingComments: proto.String(" Enforce strict checks.\n")},
					},
				},
			},
		},
	}

	extracted, err := protodocs.ExtractFromDescriptorSet(fds, protodocs.ExtractOptions{})
	if err != nil {
		t.Fatalf("ExtractFromDescriptorSet error: %v", err)
	}
	msg := extracted.Messages["acme.custom.v1.CustomFilter"]
	if msg == nil || msg.Doc != "Custom filter config." {
		t.Fatalf("CustomFilter doc unexpected: %+v", msg)
	}
	if f := msg.Fields["mode"]; f == nil || f.Doc != "Operating mode." || f.TypeRef != "acme.custom.v1.Mode" {
		t.Fatalf("mode field unexpected: %+v", f)
	}
	ev := extracted.Enums["acme.custom.v1.Mode"].Values["MODE_STRICT"]
	if ev == nil || ev.Doc != "Enforce strict checks." {
		t.Fatalf("MODE_STRICT unexpected: %+v", ev)
	}
}

func TestBundledProtoDocsFieldParity(t *testing.T) {
	idx, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("Bundled() error: %v", err)
	}
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry() error: %v", err)
	}

	types := reg.ListTypes("")
	mds := make([]protoreflect.MessageDescriptor, 0, len(types))
	for _, ti := range types {
		if md, _, ok := reg.DescribeType(ti.FullName); ok && md != nil {
			mds = append(mds, md)
		}
	}

	mismatches := protodocs.VerifyDescriptorParity(idx, mds)
	if len(mismatches) > 0 {
		limit := min(20, len(mismatches))
		t.Fatalf("protodocs/SchemaRegistry parity failed with %d mismatch(es) (first %d):\n  %s",
			len(mismatches), limit, strings.Join(mismatches[:limit], "\n  "))
	}
}

func TestCanonicalExtensionsMatchProtoMeta(t *testing.T) {
	idx, err := protodocs.Bundled()
	if err != nil {
		t.Fatalf("Bundled() error: %v", err)
	}

	// Cluster.typed_extension_protocol_options uses the protobuf full name as its
	// canonical map key rather than the [#extension:] name declared on the proto.
	knownMapKeyOverrides := map[string]string{
		"envoy.extensions.upstreams.http.v3.HttpProtocolOptions": "envoy.extensions.upstreams.http.v3.HttpProtocolOptions",
	}

	checked := 0
	for _, ext := range schema.CanonicalExtensions() {
		md := idx.Messages[ext.FullName]
		if md == nil {
			t.Errorf("canonicalExtensionTable message %q missing from bundled protodocs", ext.FullName)
			continue
		}
		if md.Extension == "" || ext.CanonicalName == "" {
			continue
		}
		if wantOverride, ok := knownMapKeyOverrides[ext.FullName]; ok && ext.CanonicalName == wantOverride {
			checked++
			continue
		}
		checked++
		if md.Extension != ext.CanonicalName {
			t.Errorf("canonicalExtensionTable[%q].CanonicalName = %q, but Envoy proto [#extension:] declares %q",
				ext.FullName, ext.CanonicalName, md.Extension)
		}
	}
	if checked < 20 {
		t.Fatalf("expected >= 20 extensions with [#extension:] metadata verified, got %d", checked)
	}
}
