package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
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
		return "", &SchemaError{
			Diagnostic: diag.Diagnostic{
				Code:     "E2012",
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("unrecognized wire format %q", s),
				Hint:     "supported formats: auto, bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, xds-snapshot-json, config-dump",
			},
		}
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
	emptyTypeURL           = "type.googleapis.com/google.protobuf.Empty"
	maxAnyNestingDepth     = 32
	bootstrapFullName      = "envoy.config.bootstrap.v3.Bootstrap"
	listenerFullName       = "envoy.config.listener.v3.Listener"
	routeConfigFullName    = "envoy.config.route.v3.RouteConfiguration"
	clusterFullName        = "envoy.config.cluster.v3.Cluster"
	endpointsFullName      = "envoy.config.endpoint.v3.ClusterLoadAssignment"
	secretFullName         = "envoy.extensions.transport_sockets.tls.v3.Secret"
	scopedRouteFullName    = "envoy.config.route.v3.ScopedRouteConfiguration"
	configDumpFullName     = "envoy.admin.v3.ConfigDump"
)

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
	switch detected {
	case FormatBootstrapYAML, FormatBootstrapJSON:
		if len(docs) != 1 || docs[0].kind != jKindObject {
			diags = append(diags, diag.Errorf("E2012", diag.Span{}, "%s expects a single root object document", detected))
			diag.Sort(diags)
			return nil, detected, diags
		}
		mt, ok := reg.FindMessageByName(bootstrapFullName)
		if !ok {
			diags = append(diags, diag.Errorf("E2001", diag.Span{}, "bundled Bootstrap descriptor missing from registry"))
			return nil, detected, diags
		}
		// Allow optional root "@type" if it matches Bootstrap.
		if atType, has := docs[0].get("@type"); has && atType.kind == jKindString {
			if extractFullName(atType.strVal) == bootstrapFullName {
				docs[0].deleteKey("@type")
			}
		}
		env, d := decodeSingleMessage(docs[0], mt, reg)
		diags = append(diags, d...)
		if !diag.HasErrors(diags) && env != nil {
			result = []*XDSMessage{env}
		}

	case FormatXDSSnapshotYAML, FormatXDSSnapshotJSON:
		if len(docs) != 1 || docs[0].kind != jKindObject {
			diags = append(diags, diag.Errorf("E2012", diag.Span{}, "%s expects a single root object document", detected))
			diag.Sort(diags)
			return nil, detected, diags
		}
		root := docs[0]
		validBucket := map[string]string{
			"listeners": listenerFullName,
			"routes":    routeConfigFullName,
			"clusters":  clusterFullName,
			"endpoints": endpointsFullName,
			"secrets":   secretFullName,
		}
		for _, kv := range root.entries {
			if _, ok := validBucket[kv.key]; !ok {
				diags = append(diags, diag.Errorf("E2014", diag.Span{}, "unknown xDS snapshot collection %q", kv.key))
			}
		}
		if diag.HasErrors(diags) {
			diag.Sort(diags)
			return nil, detected, diags
		}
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
				if atType, has := elem.get("@type"); has && atType.kind == jKindString && extractFullName(atType.strVal) == bucket.fullName {
					elem.deleteKey("@type")
				}
				env, d := decodeSingleMessage(elem, mt, reg)
				diags = append(diags, d...)
				if env != nil {
					result = append(result, env)
				}
			}
		}

	case FormatResourceYAML, FormatResourceJSON:
		var resourceObjs []*jNode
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
			diag.Sort(diags)
			return nil, detected, diags
		}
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

	case FormatConfigDump:
		if len(docs) != 1 || docs[0].kind != jKindObject {
			diags = append(diags, diag.Errorf("E2017", diag.Span{}, "config-dump expects a single root JSON/YAML object"))
			diag.Sort(diags)
			return nil, detected, diags
		}
		root := docs[0]
		if atType, has := root.get("@type"); has && atType.kind == jKindString {
			if extractFullName(atType.strVal) != configDumpFullName {
				diags = append(diags, diag.Errorf("E2017", diag.Span{}, "unexpected root @type %q for config-dump", atType.strVal))
				diag.Sort(diags)
				return nil, detected, diags
			}
			root.deleteKey("@type")
		}
		configsVal, hasConfigs := root.get("configs")
		if !hasConfigs || (configsVal.kind != jKindArray && configsVal.kind != jKindNull) {
			diags = append(diags, diag.Errorf("E2017", diag.Span{}, "malformed /config_dump envelope: missing or non-array 'configs' field"))
			diag.Sort(diags)
			return nil, detected, diags
		}
		mt, ok := reg.FindMessageByName(configDumpFullName)
		if !ok {
			diags = append(diags, diag.Errorf("E2001", diag.Span{}, "bundled ConfigDump descriptor missing from registry"))
			return nil, detected, diags
		}
		cdEnv, d := decodeSingleMessage(root, mt, reg)
		diags = append(diags, d...)
		if diag.HasErrors(diags) || cdEnv == nil {
			diag.Sort(diags)
			return nil, detected, diags
		}
		cd, ok := cdEnv.Message.(*adminv3.ConfigDump)
		if !ok {
			diags = append(diags, diag.Errorf("E2017", diag.Span{}, "decoded config-dump message has unexpected Go type %T", cdEnv.Message))
			diag.Sort(diags)
			return nil, detected, diags
		}
		extracted, extDiags := ExtractConfigDumpEnvelopes(cd, cdEnv.UnregisteredAnys, reg, opts)
		diags = append(diags, extDiags...)
		result = extracted
	}

	diag.Sort(diags)
	if diag.HasErrors(diags) {
		return nil, detected, diags
	}
	return result, detected, diags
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
					fn := extractFullName(at.strVal)
					if strings.HasPrefix(fn, "envoy.admin.v3.") && strings.HasSuffix(fn, "ConfigDump") {
						return FormatConfigDump, true
					}
				}
			}
		}
	}

	// Check root "@type".
	if at, ok := root.get("@type"); ok && at.kind == jKindString {
		if extractFullName(at.strVal) == configDumpFullName {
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
			switch kv.key {
			case "listeners", "routes", "clusters", "endpoints", "secrets":
				if kv.val.kind != jKindArray {
					allSnapshot = false
				}
			default:
				allSnapshot = false
			}
			if !allSnapshot {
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
		sort.Slice(w.overlays, func(i, j int) bool {
			return w.overlays[i].ProtoPath < w.overlays[j].ProtoPath
		})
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

// isOpaqueWellKnownMessage returns true for well-known protobuf messages that
// carry unstructured JSON data (Struct/Value/ListValue) or custom JSON syntax
// (Duration/Timestamp/FieldMask/Wrappers/Empty) and MUST NOT be traversed for
// nested google.protobuf.Any objects.
func isOpaqueWellKnownMessage(fullName protoreflect.FullName) bool {
	switch fullName {
	case "google.protobuf.Struct",
		"google.protobuf.Value",
		"google.protobuf.ListValue",
		"google.protobuf.Duration",
		"google.protobuf.Timestamp",
		"google.protobuf.FieldMask",
		"google.protobuf.Empty",
		"google.protobuf.BoolValue",
		"google.protobuf.Int32Value",
		"google.protobuf.Int64Value",
		"google.protobuf.UInt32Value",
		"google.protobuf.UInt64Value",
		"google.protobuf.FloatValue",
		"google.protobuf.DoubleValue",
		"google.protobuf.StringValue",
		"google.protobuf.BytesValue":
		return true
	default:
		return false
	}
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
	if isOpaqueWellKnownMessage(fullName) {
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
		childPath := joinProtoPath(pathPrefix, canonName)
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
				elemPath := childPath + formatMapKeySuffix(keyKind, mkv.key)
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
		return nil, &SchemaError{
			Diagnostic: diag.Diagnostic{
				Code:     "E2012",
				Severity: diag.SeverityError,
				Message:  fmt.Sprintf("wire format %q is not valid for output encoding", format),
				Hint:     "use bootstrap-yaml, bootstrap-json, resource-yaml, resource-json, xds-snapshot-yaml, or xds-snapshot-json",
			},
		}
	}
	if reg == nil {
		return nil, &SchemaError{
			Diagnostic: diag.Errorf("E2001", diag.Span{}, "nil SchemaRegistry passed to EncodeWire"),
		}
	}

	encodedNodes := make([]*jNode, 0, len(msgs))
	for i, env := range msgs {
		if env == nil || env.Message == nil {
			return nil, &SchemaError{
				Diagnostic: diag.Errorf("E2012", diag.Span{}, "nil XDSMessage at index %d", i),
			}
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
			return nil, &SchemaError{
				Diagnostic: diag.Errorf("E2012", diag.Span{}, "%s requires exactly 1 Bootstrap message, got %d", format, len(msgs)),
			}
		}
		if fn := string(msgs[0].Message.ProtoReflect().Descriptor().FullName()); fn != bootstrapFullName {
			return nil, &SchemaError{
				Diagnostic: diag.Errorf("E2012", diag.Span{}, "%s requires %s, got %s", format, bootstrapFullName, fn),
			}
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
		buckets := map[string][]*jNode{
			"listeners": nil,
			"routes":    nil,
			"clusters":  nil,
			"endpoints": nil,
			"secrets":   nil,
		}
		typeToBucket := map[string]string{
			listenerFullName:    "listeners",
			routeConfigFullName: "routes",
			clusterFullName:     "clusters",
			endpointsFullName:   "endpoints",
			secretFullName:      "secrets",
		}
		for i, env := range msgs {
			fn := string(env.Message.ProtoReflect().Descriptor().FullName())
			bName, ok := typeToBucket[fn]
			if !ok {
				return nil, &SchemaError{
					Diagnostic: diag.Errorf("E2012", diag.Span{}, "resource type %q is not supported in %s", fn, format),
				}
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
		return nil, &SchemaError{
			Diagnostic: diag.Errorf("E2012", diag.Span{}, "unsupported output wire format %q", format),
		}
	}
}

func encodeSingleMessage(env *XDSMessage, format WireFormat, reg *SchemaRegistry) (*jNode, error) {
	msgToMarshal := env.Message
	if len(env.UnregisteredAnys) > 0 {
		// Clone before swapping placeholder slots so caller's XDSMessage is NEVER mutated.
		msgToMarshal = proto.Clone(env.Message)
		if err := applyAnySwaps(msgToMarshal, env.UnregisteredAnys, reg, func(cur *anypb.Any, ov UnregisteredAnyOverlay) (*anypb.Any, error) {
			if reg.NormalizeTypeURL(cur.GetTypeUrl()) != reg.NormalizeTypeURL(ov.TypeURL) {
				return nil, &SchemaError{
					Diagnostic: diag.Diagnostic{
						Code:      "E2016",
						Severity:  diag.SeverityError,
						Message:   fmt.Sprintf("UnregisteredAnyOverlay mismatch at %q: placeholder type_url %q != overlay %q", ov.ProtoPath, cur.GetTypeUrl(), ov.TypeURL),
						ProtoPath: ov.ProtoPath,
					},
				}
			}
			if len(cur.GetValue()) != 0 {
				return nil, &SchemaError{
					Diagnostic: diag.Diagnostic{
						Code:      "E2016",
						Severity:  diag.SeverityError,
						Message:   fmt.Sprintf("UnregisteredAnyOverlay mismatch at %q: placeholder Any must have empty Value bytes, got %d bytes", ov.ProtoPath, len(cur.GetValue())),
						ProtoPath: ov.ProtoPath,
					},
				}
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
		return nil, &SchemaError{
			Diagnostic: diag.Errorf("E2014", diag.Span{}, "failed to marshal %s to JSON: %v", msgToMarshal.ProtoReflect().Descriptor().FullName(), err),
			Cause:      err,
		}
	}

	rootNode, err := parseJSONSingle(jsonBytes)
	if err != nil {
		return nil, &SchemaError{
			Diagnostic: diag.Errorf("E2014", diag.Span{}, "failed to parse marshaled JSON AST: %v", err),
			Cause:      err,
		}
	}

	// Splice overlays back shallowest-to-deepest.
	if len(env.UnregisteredAnys) > 0 {
		type parsedOv struct {
			ov    UnregisteredAnyOverlay
			steps []pathStep
		}
		parsed := make([]parsedOv, 0, len(env.UnregisteredAnys))
		for _, ov := range env.UnregisteredAnys {
			steps, err := parseProtoPath(ov.ProtoPath)
			if err != nil {
				return nil, &SchemaError{
					Diagnostic: diag.Diagnostic{
						Code:      "E2016",
						Severity:  diag.SeverityError,
						Message:   fmt.Sprintf("invalid overlay ProtoPath %q: %v", ov.ProtoPath, err),
						ProtoPath: ov.ProtoPath,
					},
					Cause: err,
				}
			}
			parsed = append(parsed, parsedOv{ov: ov, steps: steps})
		}
		sort.Slice(parsed, func(i, j int) bool {
			if len(parsed[i].steps) != len(parsed[j].steps) {
				return len(parsed[i].steps) < len(parsed[j].steps)
			}
			return parsed[i].ov.ProtoPath < parsed[j].ov.ProtoPath
		})

		for _, item := range parsed {
			target, err := locateJNode(rootNode, item.steps)
			if err != nil || target == nil || target.kind != jKindObject {
				return nil, &SchemaError{
					Diagnostic: diag.Diagnostic{
						Code:      "E2016",
						Severity:  diag.SeverityError,
						Message:   fmt.Sprintf("UnregisteredAnyOverlay path %q not found in marshaled JSON", item.ov.ProtoPath),
						ProtoPath: item.ov.ProtoPath,
					},
					Cause: err,
				}
			}
			atVal, hasAt := target.get("@type")
			if !hasAt || atVal.kind != jKindString || atVal.strVal != emptyTypeURL {
				return nil, &SchemaError{
					Diagnostic: diag.Diagnostic{
						Code:      "E2016",
						Severity:  diag.SeverityError,
						Message:   fmt.Sprintf("UnregisteredAnyOverlay path %q did not match Empty placeholder in marshaled JSON", item.ov.ProtoPath),
						ProtoPath: item.ov.ProtoPath,
					},
				}
			}

			var payloadObj *jNode
			rawTrimmed := bytes.TrimSpace(item.ov.RawJSON)
			if len(rawTrimmed) == 0 {
				payloadObj = &jNode{kind: jKindObject}
			} else {
				payloadObj, err = parseJSONSingle(rawTrimmed)
				if err != nil || payloadObj.kind != jKindObject {
					return nil, &SchemaError{
						Diagnostic: diag.Diagnostic{
							Code:      "E2016",
							Severity:  diag.SeverityError,
							Message:   fmt.Sprintf("UnregisteredAnyOverlay RawJSON at %q must be a valid JSON object", item.ov.ProtoPath),
							ProtoPath: item.ov.ProtoPath,
						},
						Cause: err,
					}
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
	if isOpaqueWellKnownMessage(md.FullName()) {
		return nil
	}
	if md.FullName() == "google.protobuf.Any" {
		typeURL, valBytes := readAnyReflect(msg)
		if typeURL == "" {
			return nil
		}
		normURL := reg.NormalizeTypeURL(typeURL)
		mt, ok := reg.FindMessageByURL(normURL)
		if !ok {
			return &SchemaError{
				Diagnostic: diag.Diagnostic{
					Code:      "E2015",
					Severity:  diag.SeverityError,
					Message:   fmt.Sprintf("cannot JSON/YAML-encode unregistered google.protobuf.Any %q without a loaded descriptor", normURL),
					ProtoPath: pathPrefix,
					Hint:      "supply --descriptor-set for this extension type or emit binary protobuf",
				},
			}
		}
		if len(valBytes) == 0 || isOpaqueWellKnownMessage(mt.Descriptor().FullName()) {
			return nil
		}
		child := mt.New().Interface()
		if err := proto.Unmarshal(valBytes, child); err != nil {
			return &SchemaError{
				Diagnostic: diag.Diagnostic{
					Code:      "E2014",
					Severity:  diag.SeverityError,
					Message:   fmt.Sprintf("failed to unpack registered Any %q: %v", normURL, err),
					ProtoPath: pathPrefix,
				},
				Cause: err,
			}
		}
		return checkUnregisteredAnyRaw(child.ProtoReflect(), pathPrefix, reg, anyDepth+1)
	}

	var firstErr error
	msg.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		childPath := joinProtoPath(pathPrefix, string(fd.Name()))
		switch {
		case fd.IsMap():
			if fd.MapValue().Kind() != protoreflect.MessageKind {
				return true
			}
			keyKind := fd.MapKey().Kind()
			v.Map().Range(func(mk protoreflect.MapKey, mv protoreflect.Value) bool {
				elemPath := childPath + formatMapKeySuffix(keyKind, mk.String())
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

type pathStepKind uint8

const (
	stepField pathStepKind = iota
	stepListIndex
	stepMapKey
)

type pathStep struct {
	kind      pathStepKind
	field     string
	listIndex int
	mapKeyRaw string
	mapKeyStr bool
}

func joinProtoPath(prefix, field string) string {
	if prefix == "" {
		return field
	}
	return prefix + "." + field
}

func formatMapKeySuffix(keyKind protoreflect.Kind, rawKey string) string {
	switch keyKind {
	case protoreflect.StringKind:
		var buf bytes.Buffer
		buf.WriteByte('[')
		writeJSONString(&buf, rawKey)
		buf.WriteByte(']')
		return buf.String()
	default:
		return "[" + rawKey + "]"
	}
}

// parseProtoPath parses a canonical ProtoPath according to §2.4.2 EBNF,
// properly handling JSON-escaped string map keys containing '.', '[', ']'.
func parseProtoPath(path string) ([]pathStep, error) {
	if path == "" {
		return nil, nil
	}
	var steps []pathStep
	i := 0
	n := len(path)
	for i < n {
		if len(steps) > 0 {
			if path[i] != '.' {
				return nil, fmt.Errorf("expected '.' at offset %d in %q", i, path)
			}
			i++
			if i >= n {
				return nil, fmt.Errorf("trailing '.' in %q", path)
			}
		}

		// Parse field_name up to '.' or '['.
		start := i
		for i < n && path[i] != '.' && path[i] != '[' {
			i++
		}
		if i == start {
			return nil, fmt.Errorf("empty field segment at offset %d in %q", start, path)
		}
		steps = append(steps, pathStep{
			kind:  stepField,
			field: path[start:i],
		})

		// Parse zero or more index_suffix brackets.
		for i < n && path[i] == '[' {
			i++ // consume '['
			if i >= n {
				return nil, fmt.Errorf("unterminated '[' in %q", path)
			}
			if path[i] == '"' {
				// JSON quoted string map key.
				strStart := i
				i++
				escaped := false
				closed := false
				for i < n {
					c := path[i]
					if escaped {
						escaped = false
						i++
						continue
					}
					if c == '\\' {
						escaped = true
						i++
						continue
					}
					if c == '"' {
						i++
						closed = true
						break
					}
					i++
				}
				if !closed || i >= n || path[i] != ']' {
					return nil, fmt.Errorf("unterminated quoted map key in %q", path)
				}
				var decoded string
				if err := json.Unmarshal([]byte(path[strStart:i]), &decoded); err != nil {
					return nil, fmt.Errorf("invalid JSON map key in %q: %w", path, err)
				}
				i++ // consume ']'
				steps = append(steps, pathStep{
					kind:      stepMapKey,
					mapKeyRaw: decoded,
					mapKeyStr: true,
				})
			} else {
				litStart := i
				for i < n && path[i] != ']' {
					i++
				}
				if i >= n || path[i] != ']' {
					return nil, fmt.Errorf("unterminated '[' in %q", path)
				}
				lit := path[litStart:i]
				i++ // consume ']'
				if lit == "" {
					return nil, fmt.Errorf("empty bracket suffix in %q", path)
				}
				if idx, err := strconv.Atoi(lit); err == nil && idx >= 0 && lit[0] != '+' && lit[0] != '-' {
					// Could be list index OR non-negative integer map key;
					// applySwapsAtMessage disambiguates via fd.IsList() vs fd.IsMap().
					steps = append(steps, pathStep{
						kind:      stepListIndex,
						listIndex: idx,
						mapKeyRaw: lit,
					})
				} else {
					steps = append(steps, pathStep{
						kind:      stepMapKey,
						mapKeyRaw: lit,
					})
				}
			}
		}
	}
	return steps, nil
}

func locateJNode(root *jNode, steps []pathStep) (*jNode, error) {
	curr := root
	for _, st := range steps {
		if curr == nil {
			return nil, fmt.Errorf("nil node encountered")
		}
		switch st.kind {
		case stepField:
			if curr.kind != jKindObject {
				return nil, fmt.Errorf("expected object for field %q", st.field)
			}
			next, ok := curr.get(st.field)
			if !ok {
				return nil, fmt.Errorf("field %q not found", st.field)
			}
			curr = next
		case stepListIndex:
			if curr.kind == jKindArray {
				if st.listIndex < 0 || st.listIndex >= len(curr.elems) {
					return nil, fmt.Errorf("index %d out of range", st.listIndex)
				}
				curr = curr.elems[st.listIndex]
			} else if curr.kind == jKindObject {
				// Integer map key rendered as JSON string key.
				next, ok := curr.get(st.mapKeyRaw)
				if !ok {
					return nil, fmt.Errorf("map key %q not found", st.mapKeyRaw)
				}
				curr = next
			} else {
				return nil, fmt.Errorf("expected array or object for [%s]", st.mapKeyRaw)
			}
		case stepMapKey:
			if curr.kind != jKindObject {
				return nil, fmt.Errorf("expected object for map key %q", st.mapKeyRaw)
			}
			next, ok := curr.get(st.mapKeyRaw)
			if !ok {
				return nil, fmt.Errorf("map key %q not found", st.mapKeyRaw)
			}
			curr = next
		}
	}
	return curr, nil
}

type leafSwapFn func(cur *anypb.Any, ov UnregisteredAnyOverlay) (*anypb.Any, error)

type pendingSwap struct {
	ov    UnregisteredAnyOverlay
	steps []pathStep
}

// applyAnySwaps walks root along all overlay ProtoPaths, grouping overlays
// that share intermediate registered Any ancestors so each intermediate Any is
// unpacked once, all child swaps are applied, and it is re-packed once
// deterministically (deepest-first re-packing).
func applyAnySwaps(root proto.Message, overlays []UnregisteredAnyOverlay, reg *SchemaRegistry, swapLeaf leafSwapFn) error {
	items := make([]pendingSwap, 0, len(overlays))
	for _, ov := range overlays {
		steps, err := parseProtoPath(ov.ProtoPath)
		if err != nil {
			return &SchemaError{
				Diagnostic: diag.Diagnostic{
					Code:      "E2016",
					Severity:  diag.SeverityError,
					Message:   fmt.Sprintf("invalid ProtoPath %q: %v", ov.ProtoPath, err),
					ProtoPath: ov.ProtoPath,
				},
				Cause: err,
			}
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
		return &SchemaError{
			Diagnostic: diag.Diagnostic{
				Code:      "E2016",
				Severity:  diag.SeverityError,
				Message:   fmt.Sprintf("Any nesting depth exceeded limit (%d)", maxAnyNestingDepth),
				ProtoPath: items[0].ov.ProtoPath,
			},
		}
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
			return &SchemaError{
				Diagnostic: diag.Diagnostic{
					Code:      "E2016",
					Severity:  diag.SeverityError,
					Message:   fmt.Sprintf("conflicting leaf and nested overlays at %q", leafItems[0].ov.ProtoPath),
					ProtoPath: leafItems[0].ov.ProtoPath,
				},
			}
		}
		if len(leafItems) > 0 {
			if len(leafItems) > 1 {
				return &SchemaError{
					Diagnostic: diag.Diagnostic{
						Code:      "E2016",
						Severity:  diag.SeverityError,
						Message:   fmt.Sprintf("duplicate overlay at %q", leafItems[0].ov.ProtoPath),
						ProtoPath: leafItems[0].ov.ProtoPath,
					},
				}
			}
			typeURL, valBytes := readAnyReflect(msg)
			swapped, err := swapLeaf(&anypb.Any{TypeUrl: typeURL, Value: valBytes}, leafItems[0].ov)
			if err != nil {
				return err
			}
			writeAnyReflect(msg, swapped.GetTypeUrl(), swapped.GetValue())
			return nil
		}

		// Intermediate registered Any: unpack once, apply all nested swaps, re-pack once deterministically.
		typeURL, valBytes := readAnyReflect(msg)
		mt, ok := reg.FindMessageByURL(typeURL)
		if !ok {
			return &SchemaError{
				Diagnostic: diag.Diagnostic{
					Code:      "E2016",
					Severity:  diag.SeverityError,
					Message:   fmt.Sprintf("intermediate Any %q is not registered while traversing %q", typeURL, nestedItems[0].ov.ProtoPath),
					ProtoPath: nestedItems[0].ov.ProtoPath,
				},
			}
		}
		child := mt.New().Interface()
		if err := proto.Unmarshal(valBytes, child); err != nil {
			return &SchemaError{
				Diagnostic: diag.Diagnostic{
					Code:      "E2016",
					Severity:  diag.SeverityError,
					Message:   fmt.Sprintf("failed to unpack intermediate Any %q: %v", typeURL, err),
					ProtoPath: nestedItems[0].ov.ProtoPath,
				},
				Cause: err,
			}
		}
		if err := applySwapsAtMessage(child.ProtoReflect(), nestedItems, reg, swapLeaf, anyDepth+1); err != nil {
			return err
		}
		repacked, err := proto.MarshalOptions{Deterministic: true}.Marshal(child)
		if err != nil {
			return &SchemaError{
				Diagnostic: diag.Diagnostic{
					Code:      "E2016",
					Severity:  diag.SeverityError,
					Message:   fmt.Sprintf("failed to re-pack intermediate Any %q: %v", typeURL, err),
					ProtoPath: nestedItems[0].ov.ProtoPath,
				},
				Cause: err,
			}
		}
		writeAnyReflect(msg, typeURL, repacked)
		return nil
	}

	// Group items by first field segment (preserving deterministic order).
	var fieldOrder []string
	byField := make(map[string][]pendingSwap)
	for _, it := range items {
		if len(it.steps) == 0 || it.steps[0].kind != stepField {
			return &SchemaError{
				Diagnostic: diag.Diagnostic{
					Code:      "E2016",
					Severity:  diag.SeverityError,
					Message:   fmt.Sprintf("overlay path %q does not terminate at a google.protobuf.Any field", it.ov.ProtoPath),
					ProtoPath: it.ov.ProtoPath,
				},
			}
		}
		fn := it.steps[0].field
		if _, seen := byField[fn]; !seen {
			fieldOrder = append(fieldOrder, fn)
		}
		byField[fn] = append(byField[fn], it)
	}

	for _, fn := range fieldOrder {
		group := byField[fn]
		fd := md.Fields().ByName(protoreflect.Name(fn))
		if fd == nil {
			return &SchemaError{
				Diagnostic: diag.Diagnostic{
					Code:      "E2016",
					Severity:  diag.SeverityError,
					Message:   fmt.Sprintf("field %q not found on %s while traversing %q", fn, md.FullName(), group[0].ov.ProtoPath),
					ProtoPath: group[0].ov.ProtoPath,
				},
			}
		}

		switch {
		case fd.IsList():
			var idxOrder []int
			byIdx := make(map[int][]pendingSwap)
			for _, it := range group {
				if len(it.steps) < 2 || it.steps[1].kind != stepListIndex {
					return &SchemaError{
						Diagnostic: diag.Diagnostic{
							Code:      "E2016",
							Severity:  diag.SeverityError,
							Message:   fmt.Sprintf("expected list index for repeated field %q in %q", fn, it.ov.ProtoPath),
							ProtoPath: it.ov.ProtoPath,
						},
					}
				}
				idx := it.steps[1].listIndex
				if _, seen := byIdx[idx]; !seen {
					idxOrder = append(idxOrder, idx)
				}
				byIdx[idx] = append(byIdx[idx], pendingSwap{ov: it.ov, steps: it.steps[2:]})
			}
			list := msg.Mutable(fd).List()
			for _, idx := range idxOrder {
				if idx < 0 || idx >= list.Len() {
					return &SchemaError{
						Diagnostic: diag.Diagnostic{
							Code:      "E2016",
							Severity:  diag.SeverityError,
							Message:   fmt.Sprintf("list index %d out of range for %q (len=%d)", idx, fn, list.Len()),
							ProtoPath: byIdx[idx][0].ov.ProtoPath,
						},
					}
				}
				if err := applySwapsAtMessage(list.Get(idx).Message(), byIdx[idx], reg, swapLeaf, anyDepth); err != nil {
					return err
				}
			}

		case fd.IsMap():
			var keyOrder []string
			byKey := make(map[string][]pendingSwap)
			for _, it := range group {
				if len(it.steps) < 2 || (it.steps[1].kind != stepMapKey && it.steps[1].kind != stepListIndex) {
					return &SchemaError{
						Diagnostic: diag.Diagnostic{
							Code:      "E2016",
							Severity:  diag.SeverityError,
							Message:   fmt.Sprintf("expected map key for map field %q in %q", fn, it.ov.ProtoPath),
							ProtoPath: it.ov.ProtoPath,
						},
					}
				}
				rawKey := it.steps[1].mapKeyRaw
				if _, seen := byKey[rawKey]; !seen {
					keyOrder = append(keyOrder, rawKey)
				}
				byKey[rawKey] = append(byKey[rawKey], pendingSwap{ov: it.ov, steps: it.steps[2:]})
			}
			m := msg.Mutable(fd).Map()
			for _, rawKey := range keyOrder {
				mk, err := parseProtoMapKey(fd.MapKey().Kind(), rawKey)
				if err != nil || !m.Has(mk) {
					return &SchemaError{
						Diagnostic: diag.Diagnostic{
							Code:      "E2016",
							Severity:  diag.SeverityError,
							Message:   fmt.Sprintf("map key %q not found on field %q", rawKey, fn),
							ProtoPath: byKey[rawKey][0].ov.ProtoPath,
						},
						Cause: err,
					}
				}
				if err := applySwapsAtMessage(m.Get(mk).Message(), byKey[rawKey], reg, swapLeaf, anyDepth); err != nil {
					return err
				}
			}

		case fd.Kind() == protoreflect.MessageKind:
			if !msg.Has(fd) {
				return &SchemaError{
					Diagnostic: diag.Diagnostic{
						Code:      "E2016",
						Severity:  diag.SeverityError,
						Message:   fmt.Sprintf("message field %q is unset while traversing %q", fn, group[0].ov.ProtoPath),
						ProtoPath: group[0].ov.ProtoPath,
					},
				}
			}
			sub := make([]pendingSwap, len(group))
			for i, it := range group {
				sub[i] = pendingSwap{ov: it.ov, steps: it.steps[1:]}
			}
			if err := applySwapsAtMessage(msg.Mutable(fd).Message(), sub, reg, swapLeaf, anyDepth); err != nil {
				return err
			}

		default:
			return &SchemaError{
				Diagnostic: diag.Diagnostic{
					Code:      "E2016",
					Severity:  diag.SeverityError,
					Message:   fmt.Sprintf("non-message field %q cannot contain Any in %q", fn, group[0].ov.ProtoPath),
					ProtoPath: group[0].ov.ProtoPath,
				},
			}
		}
	}
	return nil
}

func parseProtoMapKey(kind protoreflect.Kind, raw string) (protoreflect.MapKey, error) {
	switch kind {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(raw).MapKey(), nil
	case protoreflect.BoolKind:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfBool(b).MapKey(), nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfInt32(int32(v)).MapKey(), nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfInt64(v).MapKey(), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		v, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfUint32(uint32(v)).MapKey(), nil
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return protoreflect.MapKey{}, err
		}
		return protoreflect.ValueOfUint64(v).MapKey(), nil
	default:
		return protoreflect.MapKey{}, fmt.Errorf("unsupported map key kind %v", kind)
	}
}

func readAnyReflect(msg protoreflect.Message) (string, []byte) {
	if a, ok := msg.Interface().(*anypb.Any); ok {
		return a.GetTypeUrl(), a.GetValue()
	}
	fields := msg.Descriptor().Fields()
	var typeURL string
	var val []byte
	if fd := fields.ByName("type_url"); fd != nil && msg.Has(fd) {
		typeURL = msg.Get(fd).String()
	}
	if fd := fields.ByName("value"); fd != nil && msg.Has(fd) {
		val = msg.Get(fd).Bytes()
	}
	return typeURL, val
}

func writeAnyReflect(msg protoreflect.Message, typeURL string, val []byte) {
	if a, ok := msg.Interface().(*anypb.Any); ok {
		a.TypeUrl = typeURL
		a.Value = val
		return
	}
	fields := msg.Descriptor().Fields()
	if fd := fields.ByName("type_url"); fd != nil {
		if typeURL == "" {
			msg.Clear(fd)
		} else {
			msg.Set(fd, protoreflect.ValueOfString(typeURL))
		}
	}
	if fd := fields.ByName("value"); fd != nil {
		if len(val) == 0 {
			msg.Clear(fd)
		} else {
			msg.Set(fd, protoreflect.ValueOfBytes(val))
		}
	}
}
