package schema

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	adminv3 "github.com/envoyproxy/go-control-plane/envoy/admin/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
)

// WireFormat enumerates all supported Envoy xDS v3 wire serialization formats.
type WireFormat string

const (
	FormatAuto            WireFormat = "auto"              // Decode input only
	FormatBootstrapYAML   WireFormat = "bootstrap-yaml"
	FormatBootstrapJSON   WireFormat = "bootstrap-json"
	FormatResourceYAML    WireFormat = "resource-yaml"
	FormatResourceJSON    WireFormat = "resource-json"
	FormatXDSSnapshotYAML WireFormat = "xds-snapshot-yaml"
	FormatXDSSnapshotJSON WireFormat = "xds-snapshot-json"
	FormatConfigDump      WireFormat = "config-dump" // Decode input only
)

// IsOutputCapable reports whether f is a valid output format for EncodeWire.
func (f WireFormat) IsOutputCapable() bool {
	switch f {
	case FormatBootstrapYAML, FormatBootstrapJSON,
		FormatResourceYAML, FormatResourceJSON,
		FormatXDSSnapshotYAML, FormatXDSSnapshotJSON:
		return true
	default:
		return false
	}
}

// IsYAML reports whether f uses YAML encoding.
func (f WireFormat) IsYAML() bool {
	switch f {
	case FormatBootstrapYAML, FormatResourceYAML, FormatXDSSnapshotYAML:
		return true
	default:
		return false
	}
}

// IsJSON reports whether f uses JSON encoding.
func (f WireFormat) IsJSON() bool {
	switch f {
	case FormatBootstrapJSON, FormatResourceJSON, FormatXDSSnapshotJSON, FormatConfigDump:
		return true
	default:
		return false
	}
}

// AlternateEncoding returns the counterpart YAML/JSON WireFormat for f, or
// false if f has no paired alternate encoding (e.g., FormatAuto, FormatConfigDump).
func (f WireFormat) AlternateEncoding() (WireFormat, bool) {
	switch f {
	case FormatBootstrapYAML:
		return FormatBootstrapJSON, true
	case FormatBootstrapJSON:
		return FormatBootstrapYAML, true
	case FormatResourceYAML:
		return FormatResourceJSON, true
	case FormatResourceJSON:
		return FormatResourceYAML, true
	case FormatXDSSnapshotYAML:
		return FormatXDSSnapshotJSON, true
	case FormatXDSSnapshotJSON:
		return FormatXDSSnapshotYAML, true
	default:
		return "", false
	}
}

// ParseWireFormat parses a CLI/API format string into a validated WireFormat.
func ParseWireFormat(s string) (WireFormat, error) {
	f := WireFormat(strings.TrimSpace(s))
	switch f {
	case FormatAuto, FormatBootstrapYAML, FormatBootstrapJSON,
		FormatResourceYAML, FormatResourceJSON,
		FormatXDSSnapshotYAML, FormatXDSSnapshotJSON,
		FormatConfigDump:
		return f, nil
	default:
		return "", newSchemaErr("E2012", "", "supported formats: auto, bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, xds-snapshot-json, config-dump", nil, "unrecognized wire format %q", s)
	}
}

// UnregisteredAnyOverlay carries a Tier-3 JSON-encoded google.protobuf.Any
// payload whose @type URL has no loaded protobuf descriptor, avoiding corrupt
// anypb.Any.Value bytes.
type UnregisteredAnyOverlay struct {
	ProtoPath string          // Canonical proto path, e.g. "static_resources.listeners[0]...http_filters[1].typed_config"
	TypeURL   string          // Normalized "type.googleapis.com/..." URL
	RawJSON   json.RawMessage // Canonical JSON object payload (fields without "@type")
}

// XDSMessage is the lossless carrier envelope shared across schema, compiler,
// decompiler, and equiv.
type XDSMessage struct {
	Message          proto.Message            // Valid Envoy v3 proto.Message (unregistered Any slots hold placeholder Any{TypeUrl, Value: nil})
	UnregisteredAnys []UnregisteredAnyOverlay // Sorted by ProtoPath; empty when all Any types are registered
}

// DecodeOptions configures wire decoding and /config_dump extraction.
type DecodeOptions struct {
	IncludeStatic  bool // For FormatConfigDump (default: true via DefaultDecodeOptions())
	IncludeDynamic bool // For FormatConfigDump (default: true via DefaultDecodeOptions())
}

// DefaultDecodeOptions returns DecodeOptions with both static and dynamic
// resource extraction enabled.
func DefaultDecodeOptions() DecodeOptions {
	return DecodeOptions{
		IncludeStatic:  true,
		IncludeDynamic: true,
	}
}

const (
	emptyTypeURL        = "type.googleapis.com/google.protobuf.Empty"
	maxAnyNestingDepth  = 32
	bootstrapFullName   = BootstrapFullName
	listenerFullName    = ListenerFullName
	routeConfigFullName = RouteConfigFullName
	clusterFullName     = ClusterFullName
	endpointsFullName   = EndpointsFullName
	secretFullName      = SecretFullName
	scopedRouteFullName = ScopedRouteFullName
	configDumpFullName  = ConfigDumpFullName
)

func newSchemaErr(code, protoPath, hint string, cause error, format string, args ...any) *SchemaError {
	return &SchemaError{
		Diagnostic: diag.Diagnostic{
			Code:      code,
			Severity:  diag.SeverityError,
			Message:   fmt.Sprintf(format, args...),
			ProtoPath: protoPath,
			Hint:      hint,
		},
		Cause: cause,
	}
}

var snapshotBuckets = []struct {
	key      string
	fullName string
}{
	{key: "listeners", fullName: listenerFullName},
	{key: "routes", fullName: routeConfigFullName},
	{key: "clusters", fullName: clusterFullName},
	{key: "endpoints", fullName: endpointsFullName},
	{key: "secrets", fullName: secretFullName},
}

func isSnapshotBucketKey(key string) bool {
	for _, b := range snapshotBuckets {
		if b.key == key {
			return true
		}
	}
	return false
}

func snapshotBucketForType(fullName string) (string, bool) {
	for _, b := range snapshotBuckets {
		if b.fullName == fullName {
			return b.key, true
		}
	}
	return "", false
}

// DecodeWire decodes Envoy xDS v3 wire bytes (YAML, JSON, multi-doc resource
// stream, xDS snapshot, or Admin /config_dump) into lossless XDSMessage
// envelopes while preserving 64-bit integer precision and unregistered Any
// overlays.
func DecodeWire(input []byte, format WireFormat, reg *SchemaRegistry, opts DecodeOptions) ([]*XDSMessage, WireFormat, []diag.Diagnostic) {
	if _, err := ParseWireFormat(string(format)); err != nil {
		se := err.(*SchemaError)
		return nil, "", []diag.Diagnostic{se.Diagnostic}
	}
	if reg == nil {
		return nil, "", []diag.Diagnostic{diag.Errorf("E2001", diag.Span{}, "nil SchemaRegistry passed to DecodeWire")}
	}

	// Strip optional UTF-8 BOM.
	trimmed := bytes.TrimPrefix(input, []byte{0xef, 0xbb, 0xbf})
	trimmed = bytes.TrimSpace(trimmed)
	if len(trimmed) == 0 {
		return nil, "", []diag.Diagnostic{diag.Diagnostic{
			Code:     "E2013",
			Severity: diag.SeverityError,
			Message:  "empty input payload; unable to decode Envoy xDS wire format",
			Hint:     "provide a valid Envoy xDS YAML or JSON document",
		}}
	}

	var docs []*jNode
	var diags []diag.Diagnostic
	isJSON := false

	looksJSON := trimmed[0] == '{' || trimmed[0] == '['
	if format.IsJSON() {
		jn, err := parseJSONSingle(trimmed)
		if err != nil {
			diags = append(diags, diag.Errorf("E2010", diag.Span{}, "invalid JSON syntax: %v", err))
			return nil, format, diags
		}
		docs = []*jNode{jn}
		isJSON = true
	} else if format == FormatAuto && looksJSON {
		if jn, err := parseJSONSingle(trimmed); err == nil {
			docs = []*jNode{jn}
			isJSON = true
		} else {
			// Fall back to YAML parser for YAML flow mappings/sequences.
			var yamlDiags []diag.Diagnostic
			docs, yamlDiags = parseYAMLStream(trimmed)
			diags = append(diags, yamlDiags...)
			if diag.HasErrors(diags) {
				diag.Sort(diags)
				return nil, "", diags
			}
		}
	} else {
		var yamlDiags []diag.Diagnostic
		docs, yamlDiags = parseYAMLStream(trimmed)
		diags = append(diags, yamlDiags...)
		if diag.HasErrors(diags) {
			diag.Sort(diags)
			return nil, format, diags
		}
	}

	if len(docs) == 0 {
		diags = append(diags, diag.Diagnostic{
			Code:     "E2013",
			Severity: diag.SeverityError,
			Message:  "input contains no YAML/JSON documents",
			Hint:     "pass explicit --from <format> or provide a non-empty Envoy xDS document",
		})
		diag.Sort(diags)
		return nil, "", diags
	}

	detected := format
	if format == FormatAuto {
		var ok bool
		detected, ok = sniffWireFormat(docs, isJSON)
		if !ok {
			diags = append(diags, diag.Diagnostic{
				Code:     "E2013",
				Severity: diag.SeverityError,
				Message:  "unable to auto-detect Envoy xDS wire format from input payload",
				Hint:     "pass explicit --from <format> (e.g., bootstrap-yaml, resource-yaml, xds-snapshot-yaml, config-dump)",
			})
			diag.Sort(diags)
			return nil, "", diags
		}
	}

	var result []*XDSMessage
	var decodeDiags []diag.Diagnostic
	switch detected {
	case FormatBootstrapYAML, FormatBootstrapJSON:
		result, decodeDiags = decodeBootstrapDocs(docs, detected, reg)
	case FormatXDSSnapshotYAML, FormatXDSSnapshotJSON:
		result, decodeDiags = decodeSnapshotDocs(docs, detected, reg)
	case FormatResourceYAML, FormatResourceJSON:
		result, decodeDiags = decodeResourceDocs(docs, detected, reg)
	case FormatConfigDump:
		result, decodeDiags = decodeConfigDumpDocs(docs, reg, opts)
	}
	diags = append(diags, decodeDiags...)

	diag.Sort(diags)
	if diag.HasErrors(diags) {
		return nil, detected, diags
	}
	return result, detected, diags
}

func decodeBootstrapDocs(docs []*jNode, detected WireFormat, reg *SchemaRegistry) ([]*XDSMessage, []diag.Diagnostic) {
	if len(docs) != 1 || docs[0].kind != jKindObject {
		return nil, []diag.Diagnostic{diag.Errorf("E2012", diag.Span{}, "%s expects a single root object document", detected)}
	}
	mt, ok := reg.FindMessageByName(bootstrapFullName)
	if !ok {
		return nil, []diag.Diagnostic{diag.Errorf("E2001", diag.Span{}, "bundled Bootstrap descriptor missing from registry")}
	}
	// Allow optional root "@type" if it matches Bootstrap.
	if atType, has := docs[0].get("@type"); has && atType.kind == jKindString {
		if ExtractFullName(atType.strVal) == bootstrapFullName {
			docs[0].deleteKey("@type")
		}
	}
	env, diags := decodeSingleMessage(docs[0], mt, reg)
	if !diag.HasErrors(diags) && env != nil {
		return []*XDSMessage{env}, diags
	}
	return nil, diags
}

func decodeSnapshotDocs(docs []*jNode, detected WireFormat, reg *SchemaRegistry) ([]*XDSMessage, []diag.Diagnostic) {
	if len(docs) != 1 || docs[0].kind != jKindObject {
		return nil, []diag.Diagnostic{diag.Errorf("E2012", diag.Span{}, "%s expects a single root object document", detected)}
	}
	root := docs[0]
	var diags []diag.Diagnostic
	for _, kv := range root.entries {
		if !isSnapshotBucketKey(kv.key) {
			diags = append(diags, diag.Errorf("E2014", diag.Span{}, "unknown xDS snapshot collection %q", kv.key))
		}
	}
	if diag.HasErrors(diags) {
		return nil, diags
	}
	var result []*XDSMessage
	for _, bucket := range snapshotBuckets {
		val, ok := root.get(bucket.key)
		if !ok || val.kind == jKindNull {
			continue
		}
		if val.kind != jKindArray {
			diags = append(diags, diag.Errorf("E2014", diag.Span{}, "xDS snapshot field %q must be an array", bucket.key))
			continue
		}
		mt, ok := reg.FindMessageByName(protoreflect.FullName(bucket.fullName))
		if !ok {
			diags = append(diags, diag.Errorf("E2001", diag.Span{}, "missing descriptor %q", bucket.fullName))
			continue
		}
		for _, elem := range val.elems {
			if elem.kind != jKindObject {
				diags = append(diags, diag.Errorf("E2014", diag.Span{}, "xDS snapshot %q element must be an object", bucket.key))
				continue
			}
			if atType, has := elem.get("@type"); has && atType.kind == jKindString && ExtractFullName(atType.strVal) == bucket.fullName {
				elem.deleteKey("@type")
			}
			env, d := decodeSingleMessage(elem, mt, reg)
			diags = append(diags, d...)
			if env != nil {
				result = append(result, env)
			}
		}
	}
	return result, diags
}

func decodeResourceDocs(docs []*jNode, detected WireFormat, reg *SchemaRegistry) ([]*XDSMessage, []diag.Diagnostic) {
	var resourceObjs []*jNode
	var diags []diag.Diagnostic
	for _, doc := range docs {
		switch doc.kind {
		case jKindObject:
			resourceObjs = append(resourceObjs, doc)
		case jKindArray:
			for _, el := range doc.elems {
				if el.kind != jKindObject {
					diags = append(diags, diag.Errorf("E2014", diag.Span{}, "%s array element must be an object", detected))
					continue
				}
				resourceObjs = append(resourceObjs, el)
			}
		default:
			diags = append(diags, diag.Errorf("E2012", diag.Span{}, "%s document must be an object or array of objects", detected))
		}
	}
	if diag.HasErrors(diags) {
		return nil, diags
	}
	var result []*XDSMessage
	for _, obj := range resourceObjs {
		mt, errDiag := resolveResourceMessageType(obj, reg)
		if errDiag != nil {
			diags = append(diags, *errDiag)
			continue
		}
		env, d := decodeSingleMessage(obj, mt, reg)
		diags = append(diags, d...)
		if env != nil {
			result = append(result, env)
		}
	}
	return result, diags
}

func decodeConfigDumpDocs(docs []*jNode, reg *SchemaRegistry, opts DecodeOptions) ([]*XDSMessage, []diag.Diagnostic) {
	if len(docs) != 1 || docs[0].kind != jKindObject {
		return nil, []diag.Diagnostic{diag.Errorf("E2017", diag.Span{}, "config-dump expects a single root JSON/YAML object")}
	}
	root := docs[0]
	if atType, has := root.get("@type"); has && atType.kind == jKindString {
		if ExtractFullName(atType.strVal) != configDumpFullName {
			return nil, []diag.Diagnostic{diag.Errorf("E2017", diag.Span{}, "unexpected root @type %q for config-dump", atType.strVal)}
		}
		root.deleteKey("@type")
	}
	configsVal, hasConfigs := root.get("configs")
	if !hasConfigs || (configsVal.kind != jKindArray && configsVal.kind != jKindNull) {
		return nil, []diag.Diagnostic{diag.Errorf("E2017", diag.Span{}, "malformed /config_dump envelope: missing or non-array 'configs' field")}
	}
	mt, ok := reg.FindMessageByName(configDumpFullName)
	if !ok {
		return nil, []diag.Diagnostic{diag.Errorf("E2001", diag.Span{}, "bundled ConfigDump descriptor missing from registry")}
	}
	cdEnv, diags := decodeSingleMessage(root, mt, reg)
	if diag.HasErrors(diags) || cdEnv == nil {
		return nil, diags
	}
	cd, ok := cdEnv.Message.(*adminv3.ConfigDump)
	if !ok {
		diags = append(diags, diag.Errorf("E2017", diag.Span{}, "decoded config-dump message has unexpected Go type %T", cdEnv.Message))
		return nil, diags
	}
	extracted, extDiags := ExtractConfigDumpEnvelopes(cd, cdEnv.UnregisteredAnys, reg, opts)
	diags = append(diags, extDiags...)
	return extracted, diags
}

func sniffWireFormat(docs []*jNode, isJSON bool) (WireFormat, bool) {
	if len(docs) > 1 {
		if isJSON {
			return FormatResourceJSON, true
		}
		return FormatResourceYAML, true
	}

	root := docs[0]
	if root.kind == jKindArray {
		if isJSON {
			return FormatResourceJSON, true
		}
		return FormatResourceYAML, true
	}
	if root.kind != jKindObject {
		return "", false
	}

	// Check for /config_dump.
	if cfgs, ok := root.get("configs"); ok && cfgs.kind == jKindArray {
		if len(cfgs.elems) == 0 && len(root.entries) == 1 {
			return FormatConfigDump, true
		}
		for _, el := range cfgs.elems {
			if el.kind == jKindObject {
				if at, has := el.get("@type"); has && at.kind == jKindString {
					fn := ExtractFullName(at.strVal)
					if strings.HasPrefix(fn, "envoy.admin.v3.") && strings.HasSuffix(fn, "ConfigDump") {
						return FormatConfigDump, true
					}
				}
			}
		}
	}

	// Check root "@type".
	if at, ok := root.get("@type"); ok && at.kind == jKindString {
		if ExtractFullName(at.strVal) == configDumpFullName {
			return FormatConfigDump, true
		}
		if isJSON {
			return FormatResourceJSON, true
		}
		return FormatResourceYAML, true
	}

	// Check Bootstrap top-level keys.
	bootstrapKeys := []string{
		"static_resources", "staticResources",
		"dynamic_resources", "dynamicResources",
		"node", "admin",
		"layered_runtime", "layeredRuntime",
		"overload_manager", "overloadManager",
		"stats_sinks", "statsSinks",
		"cluster_manager", "clusterManager",
		"bootstrap_extensions", "bootstrapExtensions",
		"stats_config", "statsConfig",
		"hds_config", "hdsConfig",
	}
	for _, k := range bootstrapKeys {
		if _, ok := root.get(k); ok {
			if isJSON {
				return FormatBootstrapJSON, true
			}
			return FormatBootstrapYAML, true
		}
	}

	// Check xDS snapshot: non-empty subset of {listeners, routes, clusters, endpoints, secrets} with array values.
	if len(root.entries) > 0 {
		allSnapshot := true
		for _, kv := range root.entries {
			if !isSnapshotBucketKey(kv.key) || kv.val.kind != jKindArray {
				allSnapshot = false
				break
			}
		}
		if allSnapshot {
			if isJSON {
				return FormatXDSSnapshotJSON, true
			}
			return FormatXDSSnapshotYAML, true
		}
	}

	// Check standalone resource field signatures.
	resourceKeys := []string{
		"virtual_hosts", "virtualHosts",
		"load_assignment", "loadAssignment",
		"endpoints",
		"filter_chains", "filterChains",
		"listener_filters", "listenerFilters",
		"tls_certificate", "tlsCertificate",
		"validation_context", "validationContext",
		"session_ticket_keys", "sessionTicketKeys",
		"generic_secret", "genericSecret",
		"connect_timeout", "connectTimeout",
		"lb_policy", "lbPolicy",
		"cluster_name", "clusterName",
	}
	for _, k := range resourceKeys {
		if _, ok := root.get(k); ok {
			if isJSON {
				return FormatResourceJSON, true
			}
			return FormatResourceYAML, true
		}
	}

	return "", false
}

// resolveResourceMessageType extracts and strips root "@type" if present, or
// infers a standalone Envoy resource MessageType via field-signature heuristics.
func resolveResourceMessageType(obj *jNode, reg *SchemaRegistry) (protoreflect.MessageType, *diag.Diagnostic) {
	if at, has := obj.get("@type"); has {
		if at.kind != jKindString || strings.TrimSpace(at.strVal) == "" {
			d := diag.Errorf("E2005", diag.Span{}, "root @type must be a non-empty string")
			return nil, &d
		}
		norm := reg.NormalizeTypeURL(at.strVal)
		mt, ok := reg.FindMessageByURL(norm)
		if !ok {
			d := diag.Diagnostic{
				Code:     "E2005",
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("unknown or unregistered root @type %q", at.strVal),
				Hint:     "supply --descriptor-set containing the protobuf descriptor for this resource type",
			}
			return nil, &d
		}
		// Strip root "@type" so protojson.UnmarshalOptions{DiscardUnknown: false} succeeds.
		obj.deleteKey("@type")
		return mt, nil
	}

	// Heuristic inference for third-party standalone resources lacking root "@type".
	hasAny := func(keys ...string) bool {
		for _, k := range keys {
			if _, ok := obj.get(k); ok {
				return true
			}
		}
		return false
	}

	var inferred string
	switch {
	case hasAny("static_resources", "staticResources", "dynamic_resources", "dynamicResources", "admin", "node", "layered_runtime", "overload_manager"):
		inferred = bootstrapFullName
	case hasAny("filter_chains", "filterChains", "listener_filters", "listenerFilters", "default_filter_chain", "defaultFilterChain"):
		inferred = listenerFullName
	case hasAny("virtual_hosts", "virtualHosts", "internal_only_headers", "internalOnlyHeaders"):
		inferred = routeConfigFullName
	case hasAny("connect_timeout", "connectTimeout", "lb_policy", "lbPolicy", "load_assignment", "loadAssignment", "eds_cluster_config", "edsClusterConfig", "circuit_breakers", "circuitBreakers", "outlier_detection", "outlierDetection", "health_checks", "healthChecks"):
		inferred = clusterFullName
	case hasAny("cluster_name", "clusterName", "endpoints"):
		inferred = endpointsFullName
	case hasAny("tls_certificate", "tlsCertificate", "validation_context", "validationContext", "session_ticket_keys", "sessionTicketKeys", "generic_secret", "genericSecret"):
		inferred = secretFullName
	default:
		d := diag.Diagnostic{
			Code:     "E2013",
			Severity: diag.SeverityError,
			Message:  "unable to infer Envoy resource type for standalone document without root \"@type\"",
			Hint:     "add root \"@type\": \"type.googleapis.com/<envoy.proto.Message>\" or specify an explicit --from format",
		}
		return nil, &d
	}

	mt, ok := reg.FindMessageByName(protoreflect.FullName(inferred))
	if !ok {
		d := diag.Errorf("E2001", diag.Span{}, "inferred Envoy descriptor %q missing from registry", inferred)
		return nil, &d
	}
	return mt, nil
}

// decodeSingleMessage runs the descriptor-guided pre-protojson overlay
// extraction, protojson.Unmarshal(DiscardUnknown: false), and post-unmarshal
// placeholder swap on a single root jObject.
func decodeSingleMessage(obj *jNode, mt protoreflect.MessageType, reg *SchemaRegistry) (*XDSMessage, []diag.Diagnostic) {
	w := &decodeWalker{reg: reg}
	w.walkMessage(obj, mt.Descriptor(), "", false, 0)
	if diag.HasErrors(w.diags) {
		return nil, w.diags
	}

	jsonBytes, err := obj.marshalJSON(false)
	if err != nil {
		w.diags = append(w.diags, diag.Errorf("E2014", diag.Span{}, "failed to encode normalized JSON AST: %v", err))
		return nil, w.diags
	}

	msg := mt.New().Interface()
	unmarshalOpts := protojson.UnmarshalOptions{
		Resolver:       layeredTypeResolver{reg: reg},
		DiscardUnknown: false,
	}
	if err := unmarshalOpts.Unmarshal(jsonBytes, msg); err != nil {
		w.diags = append(w.diags, diag.Errorf("E2014", diag.Span{}, "failed to unmarshal %s: %v", mt.Descriptor().FullName(), err))
		return nil, w.diags
	}

	if len(w.overlays) > 0 {
		sortOverlays(w.overlays)
		if err := applyAnySwaps(msg, w.overlays, reg, func(_ *anypb.Any, ov UnregisteredAnyOverlay) (*anypb.Any, error) {
			return &anypb.Any{TypeUrl: ov.TypeURL, Value: nil}, nil
		}); err != nil {
			if se, ok := err.(*SchemaError); ok {
				w.diags = append(w.diags, se.Diagnostic)
			} else {
				w.diags = append(w.diags, diag.Errorf("E2016", diag.Span{}, "post-unmarshal Any placeholder swap failed: %v", err))
			}
			return nil, w.diags
		}
	}

	return &XDSMessage{
		Message:          msg,
		UnregisteredAnys: w.overlays,
	}, w.diags
}

type decodeWalker struct {
	reg      *SchemaRegistry
	overlays []UnregisteredAnyOverlay
	diags    []diag.Diagnostic
}

func (w *decodeWalker) walkMessage(node *jNode, md protoreflect.MessageDescriptor, pathPrefix string, skipAtType bool, anyDepth int) {
	if node == nil || node.kind != jKindObject || md == nil {
		return
	}
	if anyDepth > maxAnyNestingDepth {
		w.diags = append(w.diags, diag.Diagnostic{
			Code:      "E2014",
			Severity:  diag.SeverityError,
			Message:   fmt.Sprintf("google.protobuf.Any nesting depth exceeded limit (%d)", maxAnyNestingDepth),
			ProtoPath: pathPrefix,
		})
		return
	}

	fullName := md.FullName()
	if IsOpaqueWellKnownType(fullName) {
		// STOP recursion immediately! Never inspect user keys inside
		// google.protobuf.Struct / TypedStruct.value / google.protobuf.Value.
		return
	}
	if fullName == "google.protobuf.Any" {
		w.handleAnyNode(node, pathPrefix, anyDepth)
		return
	}

	fields := md.Fields()
	for _, entry := range node.entries {
		if skipAtType && entry.key == "@type" {
			continue
		}
		fd := fields.ByTextName(entry.key)
		if fd == nil {
			fd = fields.ByJSONName(entry.key)
		}
		if fd == nil {
			// Unknown field: leave for protojson.Unmarshal(DiscardUnknown: false) -> E2014.
			continue
		}
		canonName := string(fd.Name())
		childPath := JoinProtoField(pathPrefix, canonName)
		if entry.key != canonName {
			w.diags = append(w.diags, diag.Diagnostic{
				Code:      "W2001",
				Severity:  diag.SeverityWarning,
				Message:   fmt.Sprintf("non-canonical camelCase field %q normalized to %q", entry.key, canonName),
				ProtoPath: childPath,
			})
		}

		switch {
		case fd.IsMap():
			valFD := fd.MapValue()
			if valFD.Kind() != protoreflect.MessageKind || entry.val.kind != jKindObject {
				continue
			}
			valMD := valFD.Message()
			keyKind := fd.MapKey().Kind()
			for _, mkv := range entry.val.entries {
				elemPath := childPath + FormatMapKeySuffix(keyKind, mkv.key)
				w.walkMessage(mkv.val, valMD, elemPath, false, anyDepth)
			}

		case fd.IsList():
			if fd.Kind() != protoreflect.MessageKind || entry.val.kind != jKindArray {
				continue
			}
			elemMD := fd.Message()
			for i, el := range entry.val.elems {
				elemPath := fmt.Sprintf("%s[%d]", childPath, i)
				w.walkMessage(el, elemMD, elemPath, false, anyDepth)
			}

		case fd.Kind() == protoreflect.MessageKind:
			w.walkMessage(entry.val, fd.Message(), childPath, false, anyDepth)
		}
	}
}

func (w *decodeWalker) handleAnyNode(node *jNode, path string, anyDepth int) {
	atVal, has := node.get("@type")
	if !has || atVal.kind != jKindString || strings.TrimSpace(atVal.strVal) == "" {
		// Empty Any {} or malformed @type: leave for protojson.
		return
	}

	normURL := w.reg.NormalizeTypeURL(atVal.strVal)
	if mt, ok := w.reg.FindMessageByURL(normURL); ok {
		// Registered Any (including xds.type.v3.TypedStruct & udpa.type.v1.TypedStruct).
		// Recurse descriptor-guided into sibling fields using mt.Descriptor().
		// Note: TypedStruct.value has descriptor google.protobuf.Struct and stops safely.
		w.walkMessage(node, mt.Descriptor(), path, true, anyDepth+1)
		return
	}

	// Unregistered Any: extract sibling fields into canonical sorted JSON overlay
	// and temporarily substitute google.protobuf.Empty for protojson.Unmarshal.
	payload := &jNode{kind: jKindObject}
	for _, kv := range node.entries {
		if kv.key == "@type" {
			continue
		}
		payload.entries = append(payload.entries, kv)
	}
	payload.sortKeysRecursive()
	rawJSON, err := payload.marshalJSON(false)
	if err != nil {
		w.diags = append(w.diags, diag.Diagnostic{
			Code:      "E2014",
			Severity:  diag.SeverityError,
			Message:   fmt.Sprintf("failed to serialize unregistered Any payload for %q: %v", normURL, err),
			ProtoPath: path,
		})
		return
	}

	w.overlays = append(w.overlays, UnregisteredAnyOverlay{
		ProtoPath: path,
		TypeURL:   normURL,
		RawJSON:   json.RawMessage(rawJSON),
	})
	w.diags = append(w.diags, diag.Diagnostic{
		Code:      "W2003",
		Severity:  diag.SeverityWarning,
		Message:   fmt.Sprintf("unregistered @type %q preserved losslessly via UnregisteredAnyOverlay", normURL),
		ProtoPath: path,
		Hint:      "supply --descriptor-set for typed schema validation of this extension",
	})

	// Substitute Empty placeholder in-place.
	node.entries = []jKV{
		{key: "@type", val: &jNode{kind: jKindString, strVal: emptyTypeURL}},
	}
}

// EncodeWire serializes one or more XDSMessage envelopes into canonical Envoy
// xDS v3 YAML or JSON using UseProtoNames: true, EmitUnpopulated: false,
// splicing UnregisteredAnys back with "@type" first and injecting root "@type"
// for FormatResource* formats.
//
// EncodeWire never mutates the caller's XDSMessage structs.
func EncodeWire(msgs []*XDSMessage, format WireFormat, reg *SchemaRegistry) ([]byte, error) {
	if !format.IsOutputCapable() {
		return nil, newSchemaErr("E2012", "", "use bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, or xds-snapshot-json", nil, "wire format %q is not valid for output encoding", format)
	}
	if reg == nil {
		return nil, newSchemaErr("E2001", "", "", nil, "nil SchemaRegistry passed to EncodeWire")
	}

	encodedNodes := make([]*jNode, 0, len(msgs))
	for i, env := range msgs {
		if env == nil || env.Message == nil {
			return nil, newSchemaErr("E2012", "", "", nil, "nil XDSMessage at index %d", i)
		}
		jn, err := encodeSingleMessage(env, format, reg)
		if err != nil {
			return nil, err
		}
		encodedNodes = append(encodedNodes, jn)
	}

	switch format {
	case FormatBootstrapYAML, FormatBootstrapJSON:
		if len(msgs) != 1 {
			return nil, newSchemaErr("E2012", "", "", nil, "%s requires exactly 1 Bootstrap message, got %d", format, len(msgs))
		}
		if fn := string(msgs[0].Message.ProtoReflect().Descriptor().FullName()); fn != bootstrapFullName {
			return nil, newSchemaErr("E2012", "", "", nil, "%s requires %s, got %s", format, bootstrapFullName, fn)
		}
		if format.IsJSON() {
			return encodedNodes[0].marshalJSON(true)
		}
		return encodeYAMLDocs([]*jNode{encodedNodes[0]})

	case FormatResourceJSON:
		if len(encodedNodes) == 1 {
			return encodedNodes[0].marshalJSON(true)
		}
		arr := &jNode{kind: jKindArray, elems: encodedNodes}
		return arr.marshalJSON(true)

	case FormatResourceYAML:
		return encodeYAMLDocs(encodedNodes)

	case FormatXDSSnapshotYAML, FormatXDSSnapshotJSON:
		buckets := make(map[string][]*jNode, len(snapshotBuckets))
		for i, env := range msgs {
			fn := string(env.Message.ProtoReflect().Descriptor().FullName())
			bName, ok := snapshotBucketForType(fn)
			if !ok {
				return nil, newSchemaErr("E2012", "", "", nil, "resource type %q is not supported in %s", fn, format)
			}
			buckets[bName] = append(buckets[bName], encodedNodes[i])
		}
		root := &jNode{kind: jKindObject}
		for _, b := range snapshotBuckets {
			if elems := buckets[b.key]; len(elems) > 0 {
				root.entries = append(root.entries, jKV{
					key: b.key,
					val: &jNode{kind: jKindArray, elems: elems},
				})
			}
		}
		if format.IsJSON() {
			return root.marshalJSON(true)
		}
		return encodeYAMLDocs([]*jNode{root})

	default:
		return nil, newSchemaErr("E2012", "", "", nil, "unsupported output wire format %q", format)
	}
}

func encodeSingleMessage(env *XDSMessage, format WireFormat, reg *SchemaRegistry) (*jNode, error) {
	msgToMarshal := env.Message
	if len(env.UnregisteredAnys) > 0 {
		// Clone before swapping placeholder slots so caller's XDSMessage is NEVER mutated.
		msgToMarshal = proto.Clone(env.Message)
		if err := applyAnySwaps(msgToMarshal, env.UnregisteredAnys, reg, func(cur *anypb.Any, ov UnregisteredAnyOverlay) (*anypb.Any, error) {
			if reg.NormalizeTypeURL(cur.GetTypeUrl()) != reg.NormalizeTypeURL(ov.TypeURL) {
				return nil, newSchemaErr("E2016", ov.ProtoPath, "", nil, "UnregisteredAnyOverlay mismatch at %q: placeholder type_url %q != overlay %q", ov.ProtoPath, cur.GetTypeUrl(), ov.TypeURL)
			}
			if len(cur.GetValue()) != 0 {
				return nil, newSchemaErr("E2016", ov.ProtoPath, "", nil, "UnregisteredAnyOverlay mismatch at %q: placeholder Any must have empty Value bytes, got %d bytes", ov.ProtoPath, len(cur.GetValue()))
			}
			return &anypb.Any{TypeUrl: emptyTypeURL, Value: nil}, nil
		}); err != nil {
			return nil, err
		}
	}

	// Pre-marshal guard: reject any unregistered Any (such as binary any_raw
	// with non-empty Value bytes) with E2015 before protojson fails opaquely.
	if err := checkUnregisteredAnyRaw(msgToMarshal.ProtoReflect(), "", reg, 0); err != nil {
		return nil, err
	}

	marshalOpts := protojson.MarshalOptions{
		UseProtoNames:   true,
		EmitUnpopulated: false,
		Resolver:        layeredTypeResolver{reg: reg},
	}
	jsonBytes, err := marshalOpts.Marshal(msgToMarshal)
	if err != nil {
		return nil, newSchemaErr("E2014", "", "", err, "failed to marshal %s to JSON: %v", msgToMarshal.ProtoReflect().Descriptor().FullName(), err)
	}

	rootNode, err := parseJSONSingle(jsonBytes)
	if err != nil {
		return nil, newSchemaErr("E2014", "", "", err, "failed to parse marshaled JSON AST: %v", err)
	}

	// Splice overlays back shallowest-to-deepest.
	if len(env.UnregisteredAnys) > 0 {
		type parsedOv struct {
			ov    UnregisteredAnyOverlay
			steps []ProtoPathStep
		}
		parsed := make([]parsedOv, 0, len(env.UnregisteredAnys))
		for _, ov := range env.UnregisteredAnys {
			steps, err := ParseProtoPath(ov.ProtoPath)
			if err != nil {
				return nil, newSchemaErr("E2016", ov.ProtoPath, "", err, "invalid overlay ProtoPath %q: %v", ov.ProtoPath, err)
			}
			parsed = append(parsed, parsedOv{ov: ov, steps: steps})
		}
		slices.SortFunc(parsed, func(a, b parsedOv) int {
			return cmp.Or(cmp.Compare(len(a.steps), len(b.steps)), cmp.Compare(a.ov.ProtoPath, b.ov.ProtoPath))
		})

		for _, item := range parsed {
			target, err := locateJNode(rootNode, item.steps)
			if err != nil || target == nil || target.kind != jKindObject {
				return nil, newSchemaErr("E2016", item.ov.ProtoPath, "", err, "UnregisteredAnyOverlay path %q not found in marshaled JSON", item.ov.ProtoPath)
			}
			atVal, hasAt := target.get("@type")
			if !hasAt || atVal.kind != jKindString || atVal.strVal != emptyTypeURL {
				return nil, newSchemaErr("E2016", item.ov.ProtoPath, "", nil, "UnregisteredAnyOverlay path %q did not match Empty placeholder in marshaled JSON", item.ov.ProtoPath)
			}

			var payloadObj *jNode
			rawTrimmed := bytes.TrimSpace(item.ov.RawJSON)
			if len(rawTrimmed) == 0 {
				payloadObj = &jNode{kind: jKindObject}
			} else {
				payloadObj, err = parseJSONSingle(rawTrimmed)
				if err != nil || payloadObj.kind != jKindObject {
					return nil, newSchemaErr("E2016", item.ov.ProtoPath, "", err, "UnregisteredAnyOverlay RawJSON at %q must be a valid JSON object", item.ov.ProtoPath)
				}
			}
			payloadObj.sortKeysRecursive()

			normURL := reg.NormalizeTypeURL(item.ov.TypeURL)
			if normURL == "" {
				normURL = item.ov.TypeURL
			}
			spliced := make([]jKV, 0, len(payloadObj.entries)+1)
			spliced = append(spliced, jKV{
				key: "@type",
				val: &jNode{kind: jKindString, strVal: normURL},
			})
			for _, kv := range payloadObj.entries {
				if kv.key == "@type" {
					continue
				}
				spliced = append(spliced, kv)
			}
			target.entries = spliced
		}
	}

	// For FormatResource*, ALWAYS inject root "@type" as the FIRST key.
	if format == FormatResourceYAML || format == FormatResourceJSON {
		rootTypeURL := typeURLPrefix + string(env.Message.ProtoReflect().Descriptor().FullName())
		rootNode.prependKey("@type", &jNode{kind: jKindString, strVal: rootTypeURL})
	}

	return rootNode, nil
}

// checkUnregisteredAnyRaw recursively walks msg to detect any unregistered
// google.protobuf.Any (such as binary any_raw with non-empty Value bytes and no
// loaded descriptor) before protojson.Marshal runs, returning E2015.
func checkUnregisteredAnyRaw(msg protoreflect.Message, pathPrefix string, reg *SchemaRegistry, anyDepth int) error {
	if !msg.IsValid() || anyDepth > maxAnyNestingDepth {
		return nil
	}
	md := msg.Descriptor()
	if IsOpaqueWellKnownType(md.FullName()) {
		return nil
	}
	if md.FullName() == "google.protobuf.Any" {
		typeURL, valBytes := ReadAnyFields(msg)
		if typeURL == "" {
			return nil
		}
		normURL := reg.NormalizeTypeURL(typeURL)
		mt, ok := reg.FindMessageByURL(normURL)
		if !ok {
			return newSchemaErr("E2015", pathPrefix, "supply --descriptor-set for this extension type or emit binary protobuf", nil, "cannot JSON/YAML-encode unregistered google.protobuf.Any %q without a loaded descriptor", normURL)
		}
		if len(valBytes) == 0 || IsOpaqueWellKnownType(mt.Descriptor().FullName()) {
			return nil
		}
		child := mt.New().Interface()
		if err := proto.Unmarshal(valBytes, child); err != nil {
			return newSchemaErr("E2014", pathPrefix, "", err, "failed to unpack registered Any %q: %v", normURL, err)
		}
		return checkUnregisteredAnyRaw(child.ProtoReflect(), pathPrefix, reg, anyDepth+1)
	}

	var firstErr error
	msg.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		childPath := JoinProtoField(pathPrefix, string(fd.Name()))
		switch {
		case fd.IsMap():
			if fd.MapValue().Kind() != protoreflect.MessageKind {
				return true
			}
			keyKind := fd.MapKey().Kind()
			v.Map().Range(func(mk protoreflect.MapKey, mv protoreflect.Value) bool {
				elemPath := childPath + FormatMapKeySuffix(keyKind, mk.String())
				if err := checkUnregisteredAnyRaw(mv.Message(), elemPath, reg, anyDepth); err != nil {
					firstErr = err
					return false
				}
				return true
			})
			return firstErr == nil

		case fd.IsList():
			if fd.Kind() != protoreflect.MessageKind {
				return true
			}
			list := v.List()
			for i := 0; i < list.Len(); i++ {
				elemPath := fmt.Sprintf("%s[%d]", childPath, i)
				if err := checkUnregisteredAnyRaw(list.Get(i).Message(), elemPath, reg, anyDepth); err != nil {
					firstErr = err
					return false
				}
			}
			return true

		case fd.Kind() == protoreflect.MessageKind:
			if err := checkUnregisteredAnyRaw(v.Message(), childPath, reg, anyDepth); err != nil {
				firstErr = err
				return false
			}
			return true
		}
		return true
	})
	return firstErr
}

// --- Canonical ProtoPath parsing, construction, and grouped Any swapping ---

func locateJNode(root *jNode, steps []ProtoPathStep) (*jNode, error) {
	curr := root
	for _, st := range steps {
		if curr == nil {
			return nil, fmt.Errorf("nil node encountered")
		}
		switch st.Kind {
		case StepField:
			if curr.kind != jKindObject {
				return nil, fmt.Errorf("expected object for field %q", st.Field)
			}
			next, ok := curr.get(st.Field)
			if !ok {
				return nil, fmt.Errorf("field %q not found", st.Field)
			}
			curr = next
		case StepListIndex:
			if curr.kind == jKindArray {
				if st.ListIndex < 0 || st.ListIndex >= len(curr.elems) {
					return nil, fmt.Errorf("index %d out of range", st.ListIndex)
				}
				curr = curr.elems[st.ListIndex]
			} else if curr.kind == jKindObject {
				// Integer map key rendered as JSON string key.
				next, ok := curr.get(st.MapKeyRaw)
				if !ok {
					return nil, fmt.Errorf("map key %q not found", st.MapKeyRaw)
				}
				curr = next
			} else {
				return nil, fmt.Errorf("expected array or object for [%s]", st.MapKeyRaw)
			}
		case StepMapKey:
			if curr.kind != jKindObject {
				return nil, fmt.Errorf("expected object for map key %q", st.MapKeyRaw)
			}
			next, ok := curr.get(st.MapKeyRaw)
			if !ok {
				return nil, fmt.Errorf("map key %q not found", st.MapKeyRaw)
			}
			curr = next
		}
	}
	return curr, nil
}

type leafSwapFn func(cur *anypb.Any, ov UnregisteredAnyOverlay) (*anypb.Any, error)

type pendingSwap struct {
	ov    UnregisteredAnyOverlay
	steps []ProtoPathStep
}

// applyAnySwaps walks root along all overlay ProtoPaths, grouping overlays
// that share intermediate registered Any ancestors so each intermediate Any is
// unpacked once, all child swaps are applied, and it is re-packed once
// deterministically (deepest-first re-packing).
func applyAnySwaps(root proto.Message, overlays []UnregisteredAnyOverlay, reg *SchemaRegistry, swapLeaf leafSwapFn) error {
	items := make([]pendingSwap, 0, len(overlays))
	for _, ov := range overlays {
		steps, err := ParseProtoPath(ov.ProtoPath)
		if err != nil {
			return newSchemaErr("E2016", ov.ProtoPath, "", err, "invalid ProtoPath %q: %v", ov.ProtoPath, err)
		}
		items = append(items, pendingSwap{ov: ov, steps: steps})
	}
	return applySwapsAtMessage(root.ProtoReflect(), items, reg, swapLeaf, 0)
}

func applySwapsAtMessage(msg protoreflect.Message, items []pendingSwap, reg *SchemaRegistry, swapLeaf leafSwapFn, anyDepth int) error {
	if len(items) == 0 {
		return nil
	}
	if anyDepth > maxAnyNestingDepth {
		return newSchemaErr("E2016", items[0].ov.ProtoPath, "", nil, "Any nesting depth exceeded limit (%d)", maxAnyNestingDepth)
	}

	md := msg.Descriptor()
	if md.FullName() == "google.protobuf.Any" {
		var leafItems []pendingSwap
		var nestedItems []pendingSwap
		for _, it := range items {
			if len(it.steps) == 0 {
				leafItems = append(leafItems, it)
			} else {
				nestedItems = append(nestedItems, it)
			}
		}
		if len(leafItems) > 0 && len(nestedItems) > 0 {
			return newSchemaErr("E2016", leafItems[0].ov.ProtoPath, "", nil, "conflicting leaf and nested overlays at %q", leafItems[0].ov.ProtoPath)
		}
		if len(leafItems) > 0 {
			if len(leafItems) > 1 {
				return newSchemaErr("E2016", leafItems[0].ov.ProtoPath, "", nil, "duplicate overlay at %q", leafItems[0].ov.ProtoPath)
			}
			typeURL, valBytes := ReadAnyFields(msg)
			swapped, err := swapLeaf(&anypb.Any{TypeUrl: typeURL, Value: valBytes}, leafItems[0].ov)
			if err != nil {
				return err
			}
			WriteAnyFields(msg, swapped.GetTypeUrl(), swapped.GetValue())
			return nil
		}

		// Intermediate registered Any: unpack once, apply all nested swaps, re-pack once deterministically.
		typeURL, valBytes := ReadAnyFields(msg)
		mt, ok := reg.FindMessageByURL(typeURL)
		if !ok {
			return newSchemaErr("E2016", nestedItems[0].ov.ProtoPath, "", nil, "intermediate Any %q is not registered while traversing %q", typeURL, nestedItems[0].ov.ProtoPath)
		}
		child := mt.New().Interface()
		if err := proto.Unmarshal(valBytes, child); err != nil {
			return newSchemaErr("E2016", nestedItems[0].ov.ProtoPath, "", err, "failed to unpack intermediate Any %q: %v", typeURL, err)
		}
		if err := applySwapsAtMessage(child.ProtoReflect(), nestedItems, reg, swapLeaf, anyDepth+1); err != nil {
			return err
		}
		repacked, err := proto.MarshalOptions{Deterministic: true}.Marshal(child)
		if err != nil {
			return newSchemaErr("E2016", nestedItems[0].ov.ProtoPath, "", err, "failed to re-pack intermediate Any %q: %v", typeURL, err)
		}
		WriteAnyFields(msg, typeURL, repacked)
		return nil
	}

	// Group items by first field segment (preserving deterministic order).
	var fieldOrder []string
	byField := make(map[string][]pendingSwap)
	for _, it := range items {
		if len(it.steps) == 0 || it.steps[0].Kind != StepField {
			return newSchemaErr("E2016", it.ov.ProtoPath, "", nil, "overlay path %q does not terminate at a google.protobuf.Any field", it.ov.ProtoPath)
		}
		fn := it.steps[0].Field
		if _, seen := byField[fn]; !seen {
			fieldOrder = append(fieldOrder, fn)
		}
		byField[fn] = append(byField[fn], it)
	}

	for _, fn := range fieldOrder {
		group := byField[fn]
		fd := md.Fields().ByName(protoreflect.Name(fn))
		if fd == nil {
			return newSchemaErr("E2016", group[0].ov.ProtoPath, "", nil, "field %q not found on %s while traversing %q", fn, md.FullName(), group[0].ov.ProtoPath)
		}

		switch {
		case fd.IsList():
			var idxOrder []int
			byIdx := make(map[int][]pendingSwap)
			for _, it := range group {
				if len(it.steps) < 2 || it.steps[1].Kind != StepListIndex {
					return newSchemaErr("E2016", it.ov.ProtoPath, "", nil, "expected list index for repeated field %q in %q", fn, it.ov.ProtoPath)
				}
				idx := it.steps[1].ListIndex
				if _, seen := byIdx[idx]; !seen {
					idxOrder = append(idxOrder, idx)
				}
				byIdx[idx] = append(byIdx[idx], pendingSwap{ov: it.ov, steps: it.steps[2:]})
			}
			list := msg.Mutable(fd).List()
			for _, idx := range idxOrder {
				if idx < 0 || idx >= list.Len() {
					return newSchemaErr("E2016", byIdx[idx][0].ov.ProtoPath, "", nil, "list index %d out of range for %q (len=%d)", idx, fn, list.Len())
				}
				if err := applySwapsAtMessage(list.Get(idx).Message(), byIdx[idx], reg, swapLeaf, anyDepth); err != nil {
					return err
				}
			}

		case fd.IsMap():
			var keyOrder []string
			byKey := make(map[string][]pendingSwap)
			for _, it := range group {
				if len(it.steps) < 2 || (it.steps[1].Kind != StepMapKey && it.steps[1].Kind != StepListIndex) {
					return newSchemaErr("E2016", it.ov.ProtoPath, "", nil, "expected map key for map field %q in %q", fn, it.ov.ProtoPath)
				}
				rawKey := it.steps[1].MapKeyRaw
				if _, seen := byKey[rawKey]; !seen {
					keyOrder = append(keyOrder, rawKey)
				}
				byKey[rawKey] = append(byKey[rawKey], pendingSwap{ov: it.ov, steps: it.steps[2:]})
			}
			m := msg.Mutable(fd).Map()
			for _, rawKey := range keyOrder {
				mk, err := ParseProtoMapKey(fd.MapKey().Kind(), rawKey)
				if err != nil || !m.Has(mk) {
					return newSchemaErr("E2016", byKey[rawKey][0].ov.ProtoPath, "", err, "map key %q not found on field %q", rawKey, fn)
				}
				if err := applySwapsAtMessage(m.Get(mk).Message(), byKey[rawKey], reg, swapLeaf, anyDepth); err != nil {
					return err
				}
			}

		case fd.Kind() == protoreflect.MessageKind:
			if !msg.Has(fd) {
				return newSchemaErr("E2016", group[0].ov.ProtoPath, "", nil, "message field %q is unset while traversing %q", fn, group[0].ov.ProtoPath)
			}
			sub := make([]pendingSwap, len(group))
			for i, it := range group {
				sub[i] = pendingSwap{ov: it.ov, steps: it.steps[1:]}
			}
			if err := applySwapsAtMessage(msg.Mutable(fd).Message(), sub, reg, swapLeaf, anyDepth); err != nil {
				return err
			}

		default:
			return newSchemaErr("E2016", group[0].ov.ProtoPath, "", nil, "non-message field %q cannot contain Any in %q", fn, group[0].ov.ProtoPath)
		}
	}
	return nil
}
