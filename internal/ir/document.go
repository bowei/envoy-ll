package ir

import "github.com/envoy-little-lang/ell/internal/diag"

// ResourceKind identifies the top-level Envoy xDS resource type represented by a ResourceNode.
type ResourceKind string

const (
	KindListener      ResourceKind = "listener"
	KindRouteConfig   ResourceKind = "route_config"
	KindCluster       ResourceKind = "cluster"
	KindEndpoints     ResourceKind = "endpoints"
	KindSecret        ResourceKind = "secret"
	KindTypedResource ResourceKind = "typed"
)

// Passthrough MUST be embedded in BootstrapNode, ResourceNode, TypedMessage,
// and EVERY nested Tier-1 *Spec struct so schema-native Tier-2 fields, raw {},
// and unknown_fields {} work everywhere.
type Passthrough struct {
	ExtraFields   []FieldEntry   // Tier-2 schema-native fields directly on a Tier-1 block (ordered)
	RawFields     []FieldEntry   // Tier-3 raw { ... } field overlays (ordered)
	UnknownFields []UnknownField // Wire-level protobuf unknown fields (ordered)
}

// IRDocument is the root typed Intermediate Representation of one or more ELL source files
// or a decompiled Envoy xDS payload.
type IRDocument struct {
	APIVersion string          // Defaults to "v3"
	Bootstrap  *BootstrapNode  // Nil for standalone / xDS snapshot documents (embeds Passthrough)
	Resources  []*ResourceNode // Declaration order preserved
	Span       diag.Span
}

// ResourceNode wraps a top-level xDS resource (Tier-1 sugared or Tier-2 typed).
type ResourceNode struct {
	Kind ResourceKind
	Name string
	Span diag.Span
	Spec any // *ListenerSpec, *RouteConfigSpec, *ClusterSpec, *EndpointsSpec, *SecretSpec, or *TypedMessage
	Passthrough
}

// TypedMessage represents a Tier-2 schema-driven protobuf message resolved via SchemaRegistry.
type TypedMessage struct {
	TypeURL string
	Fields  []FieldEntry
	Span    diag.Span
	Passthrough
}

// RawEncoding distinguishes Tier-3 structured JSON (any) vs binary protobuf wire bytes (any_raw).
type RawEncoding uint8

const (
	EncodingJSON RawEncoding = iota + 1
	EncodingWireBytes
)

// RawExtension carries a Tier-3 unregistered google.protobuf.Any payload.
type RawExtension struct {
	TypeURL    string
	Encoding   RawEncoding
	JSONFields []FieldEntry // Populated when Encoding == EncodingJSON
	RawBytes   []byte       // Populated when Encoding == EncodingWireBytes
	Span       diag.Span
}

// UnknownField preserves a single raw protobuf wire field bit-for-bit.
// Data MUST store the exact raw wire-value bytes returned by protowire.ConsumeFieldValue
// immediately after protowire.ConsumeTag (preserving varint, fixed32/64, length-prefixed
// wire_type == 2 including its length prefix, and StartGroup..EndGroup wire_type == 3
// uniformly across IR, Forward Compiler, and Reverse Decompiler).
type UnknownField struct {
	Number   int32
	WireType int32
	Data     []byte
}

// FieldEntry is an ordered name-value pair used in TypedMessage, ObjectValue,
// RawExtension.JSONFields, and Passthrough.RawFields.
type FieldEntry struct {
	Name  string
	Value Value
	Span  diag.Span
}
