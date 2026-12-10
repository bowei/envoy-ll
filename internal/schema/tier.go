package schema

import (
	"slices"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// SupportTier classifies every protobuf message type URL under the ADR-003
// Three-Tier coverage model.
type SupportTier uint8

const (
	Tier1Sugared SupportTier = iota + 1
	Tier2SchemaDriven
	Tier3Opaque
)

// String returns the canonical lowercase tier label ("tier1", "tier2", "tier3").
func (t SupportTier) String() string {
	switch t {
	case Tier1Sugared:
		return "tier1"
	case Tier2SchemaDriven:
		return "tier2"
	case Tier3Opaque:
		return "tier3"
	default:
		return "unknown"
	}
}

// TypeInfo describes a protobuf message registered in a SchemaRegistry.
type TypeInfo struct {
	FullName   string
	TypeURL    string
	Tier       SupportTier
	ShortNames []string
	FilePath   string
}

const typeURLPrefix = "type.googleapis.com/"

// Canonical Envoy v3 top-level resource protobuf full names.
const (
	BootstrapFullName   = "envoy.config.bootstrap.v3.Bootstrap"
	ListenerFullName    = "envoy.config.listener.v3.Listener"
	RouteConfigFullName = "envoy.config.route.v3.RouteConfiguration"
	ClusterFullName     = "envoy.config.cluster.v3.Cluster"
	EndpointsFullName   = "envoy.config.endpoint.v3.ClusterLoadAssignment"
	SecretFullName      = "envoy.extensions.transport_sockets.tls.v3.Secret"
	ScopedRouteFullName = "envoy.config.route.v3.ScopedRouteConfiguration"
	ConfigDumpFullName  = "envoy.admin.v3.ConfigDump"
)

// tier1FullNames is the curated set of Envoy v3 protobuf full names classified
// as Tier1Sugared per Component 2 Proposal §2.3.2.
var tier1FullNames = map[string]struct{}{
	"envoy.config.bootstrap.v3.Bootstrap":                                              {},
	"envoy.config.listener.v3.Listener":                                                {},
	"envoy.config.listener.v3.FilterChain":                                             {},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy":                           {},
	"envoy.config.route.v3.RouteConfiguration":                                         {},
	"envoy.config.route.v3.VirtualHost":                                                {},
	"envoy.config.route.v3.Route":                                                      {},
	"envoy.config.cluster.v3.Cluster":                                                  {},
	"envoy.config.endpoint.v3.ClusterLoadAssignment":                                   {},
	"envoy.extensions.transport_sockets.tls.v3.Secret":                                 {},
	"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext":                   {},
	"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext":                     {},
	"envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector":                  {},
	"envoy.extensions.filters.listener.http_inspector.v3.HttpInspector":                {},
	"envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol":                {},
	"envoy.extensions.access_loggers.file.v3.FileAccessLog":                            {},
	"envoy.extensions.access_loggers.stream.v3.StdoutAccessLog":                        {},
	"envoy.extensions.access_loggers.stream.v3.StderrAccessLog":                        {},
	// 11 Tier-1 HTTP filters:
	"envoy.extensions.filters.http.router.v3.Router":                   {},
	"envoy.extensions.filters.http.cors.v3.Cors":                       {},
	"envoy.extensions.filters.http.rbac.v3.RBAC":                       {},
	"envoy.extensions.filters.http.ext_authz.v3.ExtAuthz":              {},
	"envoy.extensions.filters.http.jwt_authn.v3.JwtAuthentication":     {},
	"envoy.extensions.filters.http.local_ratelimit.v3.LocalRateLimit":  {},
	"envoy.extensions.filters.http.lua.v3.Lua":                         {},
	"envoy.extensions.filters.http.compressor.v3.Compressor":           {},
	"envoy.extensions.filters.http.fault.v3.HTTPFault":                 {},
	"envoy.extensions.filters.http.health_check.v3.HealthCheck":        {},
	"envoy.extensions.filters.http.grpc_web.v3.GrpcWeb":                {},
}

// explicitTier2TypedStructs enforces the ADR-003 Explicit TypedStruct Law:
// both xds.type.v3.TypedStruct and udpa.type.v1.TypedStruct are registered
// Tier-2 schema-driven types and are NEVER classified as Tier3Opaque.
var explicitTier2TypedStructs = map[string]struct{}{
	"xds.type.v3.TypedStruct":  {},
	"udpa.type.v1.TypedStruct": {},
}

// ExtensionCategory classifies canonical Envoy v3 extensions in canonicalExtensionTable.
type ExtensionCategory uint8

const (
	ExtOther ExtensionCategory = iota
	ExtListenerFilter
	ExtNetworkFilter
	ExtHTTPFilter
	ExtAccessLogger
	ExtTransportSocket
)

// ExtensionMapping records a bidirectional mapping between an ELL short name,
// canonical Envoy v3 extension name, and protobuf full name.
type ExtensionMapping struct {
	ShortName     string
	CanonicalName string
	FullName      string
	Category      ExtensionCategory
}

// Tier1FullNames returns the sorted list of canonical Envoy v3 protobuf full
// names classified as Tier1Sugared.
func Tier1FullNames() []string {
	out := make([]string, 0, len(tier1FullNames))
	for k := range tier1FullNames {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CanonicalExtensions returns a copy of the canonical extension mapping table.
func CanonicalExtensions() []ExtensionMapping {
	return slices.Clone(canonicalExtensionTable)
}

// ExtensionsByCategory returns all canonical extensions matching cat.
func ExtensionsByCategory(cat ExtensionCategory) []ExtensionMapping {
	var out []ExtensionMapping
	for _, m := range canonicalExtensionTable {
		if m.Category == cat {
			out = append(out, m)
		}
	}
	return out
}

// Tier1ExtensionsByCategory returns all extensions matching cat that have an
// ELL Tier-1 short name.
func Tier1ExtensionsByCategory(cat ExtensionCategory) []ExtensionMapping {
	var out []ExtensionMapping
	for _, m := range canonicalExtensionTable {
		if m.Category == cat && m.ShortName != "" {
			out = append(out, m)
		}
	}
	return out
}

// canonicalExtensionTable is the single source of truth for bidirectional
// mapping between ELL short names, canonical Envoy v3 extension names, and
// protobuf type URLs (§2.3.3).
var canonicalExtensionTable = []ExtensionMapping{
	// Listener filters (Tier 1)
	{ShortName: "tls_inspector", CanonicalName: "envoy.filters.listener.tls_inspector", FullName: "envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector", Category: ExtListenerFilter},
	{ShortName: "http_inspector", CanonicalName: "envoy.filters.listener.http_inspector", FullName: "envoy.extensions.filters.listener.http_inspector.v3.HttpInspector", Category: ExtListenerFilter},
	{ShortName: "proxy_protocol", CanonicalName: "envoy.filters.listener.proxy_protocol", FullName: "envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol", Category: ExtListenerFilter},

	// Network filters (Tier 1)
	{ShortName: "http_connection_manager", CanonicalName: "envoy.filters.network.http_connection_manager", FullName: "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager", Category: ExtNetworkFilter},
	{ShortName: "tcp_proxy", CanonicalName: "envoy.filters.network.tcp_proxy", FullName: "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy", Category: ExtNetworkFilter},

	// HTTP filters (11 Tier 1)
	{ShortName: "router", CanonicalName: "envoy.filters.http.router", FullName: "envoy.extensions.filters.http.router.v3.Router", Category: ExtHTTPFilter},
	{ShortName: "cors", CanonicalName: "envoy.filters.http.cors", FullName: "envoy.extensions.filters.http.cors.v3.Cors", Category: ExtHTTPFilter},
	{ShortName: "rbac", CanonicalName: "envoy.filters.http.rbac", FullName: "envoy.extensions.filters.http.rbac.v3.RBAC", Category: ExtHTTPFilter},
	{ShortName: "ext_authz", CanonicalName: "envoy.filters.http.ext_authz", FullName: "envoy.extensions.filters.http.ext_authz.v3.ExtAuthz", Category: ExtHTTPFilter},
	{ShortName: "jwt_authn", CanonicalName: "envoy.filters.http.jwt_authn", FullName: "envoy.extensions.filters.http.jwt_authn.v3.JwtAuthentication", Category: ExtHTTPFilter},
	{ShortName: "local_ratelimit", CanonicalName: "envoy.filters.http.local_ratelimit", FullName: "envoy.extensions.filters.http.local_ratelimit.v3.LocalRateLimit", Category: ExtHTTPFilter},
	{ShortName: "lua", CanonicalName: "envoy.filters.http.lua", FullName: "envoy.extensions.filters.http.lua.v3.Lua", Category: ExtHTTPFilter},
	{ShortName: "compressor", CanonicalName: "envoy.filters.http.compressor", FullName: "envoy.extensions.filters.http.compressor.v3.Compressor", Category: ExtHTTPFilter},
	{ShortName: "fault", CanonicalName: "envoy.filters.http.fault", FullName: "envoy.extensions.filters.http.fault.v3.HTTPFault", Category: ExtHTTPFilter},
	{ShortName: "health_check", CanonicalName: "envoy.filters.http.health_check", FullName: "envoy.extensions.filters.http.health_check.v3.HealthCheck", Category: ExtHTTPFilter},
	{ShortName: "grpc_web", CanonicalName: "envoy.filters.http.grpc_web", FullName: "envoy.extensions.filters.http.grpc_web.v3.GrpcWeb", Category: ExtHTTPFilter},

	// Access loggers (Tier 1)
	{ShortName: "file", CanonicalName: "envoy.access_loggers.file", FullName: "envoy.extensions.access_loggers.file.v3.FileAccessLog", Category: ExtAccessLogger},
	{ShortName: "stdout", CanonicalName: "envoy.access_loggers.stdout", FullName: "envoy.extensions.access_loggers.stream.v3.StdoutAccessLog", Category: ExtAccessLogger},
	{ShortName: "stderr", CanonicalName: "envoy.access_loggers.stderr", FullName: "envoy.extensions.access_loggers.stream.v3.StderrAccessLog", Category: ExtAccessLogger},

	// Transport sockets (Tier 1 TLS + Tier 2 raw_buffer)
	{ShortName: "downstream_tls", CanonicalName: "envoy.transport_sockets.tls", FullName: "envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext", Category: ExtTransportSocket},
	{ShortName: "upstream_tls", CanonicalName: "envoy.transport_sockets.tls", FullName: "envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext", Category: ExtTransportSocket},
	{ShortName: "raw_buffer", CanonicalName: "envoy.transport_sockets.raw_buffer", FullName: "envoy.extensions.transport_sockets.raw_buffer.v3.RawBuffer", Category: ExtTransportSocket},

	// Well-known Tier-2 Envoy extensions (no ELL short name; canonical Envoy v3 name lookup)
	{CanonicalName: "envoy.filters.http.buffer", FullName: "envoy.extensions.filters.http.buffer.v3.Buffer", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.decompressor", FullName: "envoy.extensions.filters.http.decompressor.v3.Decompressor", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.ratelimit", FullName: "envoy.extensions.filters.http.ratelimit.v3.RateLimit", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.ext_proc", FullName: "envoy.extensions.filters.http.ext_proc.v3.ExternalProcessor", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.dynamic_forward_proxy", FullName: "envoy.extensions.filters.http.dynamic_forward_proxy.v3.FilterConfig", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.grpc_json_transcoder", FullName: "envoy.extensions.filters.http.grpc_json_transcoder.v3.GrpcJsonTranscoder", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.grpc_stats", FullName: "envoy.extensions.filters.http.grpc_stats.v3.FilterConfig", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.header_to_metadata", FullName: "envoy.extensions.filters.http.header_to_metadata.v3.Config", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.header_mutation", FullName: "envoy.extensions.filters.http.header_mutation.v3.HeaderMutation", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.ip_tagging", FullName: "envoy.extensions.filters.http.ip_tagging.v3.IPTagging", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.oauth2", FullName: "envoy.extensions.filters.http.oauth2.v3.OAuth2", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.basic_auth", FullName: "envoy.extensions.filters.http.basic_auth.v3.BasicAuth", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.api_key_auth", FullName: "envoy.extensions.filters.http.api_key_auth.v3.ApiKeyAuth", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.csrf", FullName: "envoy.extensions.filters.http.csrf.v3.CsrfPolicy", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.tap", FullName: "envoy.extensions.filters.http.tap.v3.Tap", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.wasm", FullName: "envoy.extensions.filters.http.wasm.v3.Wasm", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.bandwidth_limit", FullName: "envoy.extensions.filters.http.bandwidth_limit.v3.BandwidthLimit", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.admission_control", FullName: "envoy.extensions.filters.http.admission_control.v3.AdmissionControl", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.adaptive_concurrency", FullName: "envoy.extensions.filters.http.adaptive_concurrency.v3.AdaptiveConcurrency", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.custom_response", FullName: "envoy.extensions.filters.http.custom_response.v3.CustomResponse", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.set_metadata", FullName: "envoy.extensions.filters.http.set_metadata.v3.Config", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.stateful_session", FullName: "envoy.extensions.filters.http.stateful_session.v3.StatefulSession", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.upstream_codec", FullName: "envoy.extensions.filters.http.upstream_codec.v3.UpstreamCodec", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.http.composite", FullName: "envoy.extensions.filters.http.composite.v3.Composite", Category: ExtHTTPFilter},
	{CanonicalName: "envoy.filters.network.direct_response", FullName: "envoy.extensions.filters.network.direct_response.v3.Config", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.network.echo", FullName: "envoy.extensions.filters.network.echo.v3.Echo", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.network.ext_authz", FullName: "envoy.extensions.filters.network.ext_authz.v3.ExtAuthz", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.network.local_ratelimit", FullName: "envoy.extensions.filters.network.local_ratelimit.v3.LocalRateLimit", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.network.ratelimit", FullName: "envoy.extensions.filters.network.ratelimit.v3.RateLimit", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.network.rbac", FullName: "envoy.extensions.filters.network.rbac.v3.RBAC", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.network.redis_proxy", FullName: "envoy.extensions.filters.network.redis_proxy.v3.RedisProxy", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.network.sni_cluster", FullName: "envoy.extensions.filters.network.sni_cluster.v3.SniCluster", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.network.sni_dynamic_forward_proxy", FullName: "envoy.extensions.filters.network.sni_dynamic_forward_proxy.v3.FilterConfig", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.network.wasm", FullName: "envoy.extensions.filters.network.wasm.v3.Wasm", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.network.connection_limit", FullName: "envoy.extensions.filters.network.connection_limit.v3.ConnectionLimit", Category: ExtNetworkFilter},
	{CanonicalName: "envoy.filters.listener.original_dst", FullName: "envoy.extensions.filters.listener.original_dst.v3.OriginalDst", Category: ExtListenerFilter},
	{CanonicalName: "envoy.filters.listener.original_src", FullName: "envoy.extensions.filters.listener.original_src.v3.OriginalSrc", Category: ExtListenerFilter},
	{CanonicalName: "envoy.filters.listener.local_ratelimit", FullName: "envoy.extensions.filters.listener.local_ratelimit.v3.LocalRateLimit", Category: ExtListenerFilter},
	{CanonicalName: "envoy.access_loggers.http_grpc", FullName: "envoy.extensions.access_loggers.grpc.v3.HttpGrpcAccessLogConfig", Category: ExtAccessLogger},
	{CanonicalName: "envoy.access_loggers.tcp_grpc", FullName: "envoy.extensions.access_loggers.grpc.v3.TcpGrpcAccessLogConfig", Category: ExtAccessLogger},
	{CanonicalName: "envoy.access_loggers.fluentd", FullName: "envoy.extensions.access_loggers.fluentd.v3.FluentdAccessLogConfig", Category: ExtAccessLogger},
	{CanonicalName: "envoy.access_loggers.wasm", FullName: "envoy.extensions.access_loggers.wasm.v3.WasmAccessLog", Category: ExtAccessLogger},
	{CanonicalName: "envoy.compression.gzip.compressor", FullName: "envoy.extensions.compression.gzip.compressor.v3.Gzip", Category: ExtOther},
	{CanonicalName: "envoy.compression.gzip.decompressor", FullName: "envoy.extensions.compression.gzip.decompressor.v3.Gzip", Category: ExtOther},
	{CanonicalName: "envoy.compression.brotli.compressor", FullName: "envoy.extensions.compression.brotli.compressor.v3.Brotli", Category: ExtOther},
	{CanonicalName: "envoy.compression.brotli.decompressor", FullName: "envoy.extensions.compression.brotli.decompressor.v3.Brotli", Category: ExtOther},
	{CanonicalName: "envoy.compression.zstd.compressor", FullName: "envoy.extensions.compression.zstd.compressor.v3.Zstd", Category: ExtOther},
	{CanonicalName: "envoy.compression.zstd.decompressor", FullName: "envoy.extensions.compression.zstd.decompressor.v3.Zstd", Category: ExtOther},
	{CanonicalName: "envoy.transport_sockets.upstream_proxy_protocol", FullName: "envoy.extensions.transport_sockets.proxy_protocol.v3.ProxyProtocolUpstreamTransport", Category: ExtTransportSocket},
	{CanonicalName: "envoy.transport_sockets.quic", FullName: "envoy.extensions.transport_sockets.quic.v3.QuicDownstreamTransport", Category: ExtTransportSocket},
	{CanonicalName: "envoy.transport_sockets.starttls", FullName: "envoy.extensions.transport_sockets.starttls.v3.StartTlsConfig", Category: ExtTransportSocket},
	{CanonicalName: "envoy.transport_sockets.tap", FullName: "envoy.extensions.transport_sockets.tap.v3.Tap", Category: ExtTransportSocket},
	{CanonicalName: "envoy.extensions.upstreams.http.v3.HttpProtocolOptions", FullName: "envoy.extensions.upstreams.http.v3.HttpProtocolOptions", Category: ExtOther},
}

var (
	shortNameToTypeURL   map[string]string
	fullNameToCanonName  map[string]string
	fullNameToShortNames map[string][]string
)

func init() {
	shortNameToTypeURL = make(map[string]string, len(canonicalExtensionTable))
	fullNameToCanonName = make(map[string]string, len(canonicalExtensionTable))
	fullNameToShortNames = make(map[string][]string, len(canonicalExtensionTable))
	for _, m := range canonicalExtensionTable {
		if m.CanonicalName != "" {
			fullNameToCanonName[m.FullName] = m.CanonicalName
		}
		if m.ShortName != "" {
			shortNameToTypeURL[m.ShortName] = typeURLPrefix + m.FullName
			fullNameToShortNames[m.FullName] = append(fullNameToShortNames[m.FullName], m.ShortName)
		}
	}
}

// ExtractFullName strips any type URL prefix (up to and including the last '/')
// and any leading '.' without allocating when no trimming is needed.
func ExtractFullName(nameOrURL string) string {
	s := strings.TrimSpace(nameOrURL)
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.TrimPrefix(s, ".")
	return s
}

// NormalizeTypeURL ensures a canonical "type.googleapis.com/<full_name>" URL.
// Custom prefixes (e.g., "type.googleprod.com/...") and bare full names are
// normalized cleanly to the canonical prefix.
func NormalizeTypeURL(nameOrURL string) string {
	fullName := ExtractFullName(nameOrURL)
	if fullName == "" {
		return ""
	}
	return typeURLPrefix + fullName
}

// NormalizeTypeURLPreservingDomain normalizes a type name or URL while
// preserving any explicit domain prefix ("<domain>/<full_name>") verbatim.
func NormalizeTypeURLPreservingDomain(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "/") {
		return s
	}
	return typeURLPrefix + strings.TrimPrefix(s, ".")
}

// ClassifyType classifies a protobuf type URL or full name into Tier1Sugared,
// Tier2SchemaDriven, or Tier3Opaque per ADR-003 and §2.3.2.
func (r *SchemaRegistry) ClassifyType(typeURL string) SupportTier {
	fullName := ExtractFullName(typeURL)
	if fullName == "" {
		return Tier3Opaque
	}
	if _, ok := tier1FullNames[fullName]; ok {
		return Tier1Sugared
	}
	if _, ok := explicitTier2TypedStructs[fullName]; ok {
		return Tier2SchemaDriven
	}
	if r != nil {
		if _, ok := r.FindMessageByName(protoreflect.FullName(fullName)); ok {
			return Tier2SchemaDriven
		}
	}
	return Tier3Opaque
}

// CanonicalFilterName returns the canonical Envoy v3 extension name (e.g.,
// "envoy.filters.http.router", "envoy.transport_sockets.tls") for a given
// protobuf type URL or full name.
func (r *SchemaRegistry) CanonicalFilterName(typeURL string) (string, bool) {
	return CanonicalExtensionName(typeURL)
}

// CanonicalExtensionName returns the canonical Envoy v3 extension name for a
// protobuf type URL or full name without requiring a SchemaRegistry receiver.
func CanonicalExtensionName(typeURL string) (string, bool) {
	name, ok := fullNameToCanonName[ExtractFullName(typeURL)]
	return name, ok
}

// TypeURLForShortName returns the canonical "type.googleapis.com/..." URL for
// an ELL Tier-1/well-known short name (e.g., "router", "tls_inspector",
// "downstream_tls", "upstream_tls", "raw_buffer").
func (r *SchemaRegistry) TypeURLForShortName(shortName string) (string, bool) {
	return TypeURLForExtensionShortName(shortName)
}

// TypeURLForExtensionShortName returns the canonical "type.googleapis.com/..."
// URL for an ELL short name without requiring a SchemaRegistry receiver.
func TypeURLForExtensionShortName(shortName string) (string, bool) {
	u, ok := shortNameToTypeURL[shortName]
	return u, ok
}

// ReservedTier1Keys returns a deep copy of the Tier-1 reserved keyword table
// mapping Envoy v3 protobuf full names to reserved ELL block/attribute names.
func ReservedTier1Keys() map[string]map[string]bool {
	out := make(map[string]map[string]bool, len(reservedTier1Keys))
	for msg, keys := range reservedTier1Keys {
		cp := make(map[string]bool, len(keys))
		for k, v := range keys {
			cp[k] = v
		}
		out[string(msg)] = cp
	}
	return out
}

// IsReservedTier1Key reports whether fieldName is reserved by Tier-1 ELL sugar
// (or universal escape blocks "raw"/"unknown_fields") on msgFullName.
func IsReservedTier1Key(msgFullName protoreflect.FullName, fieldName string) bool {
	if fieldName == "raw" || fieldName == "unknown_fields" {
		return true
	}
	if m, ok := reservedTier1Keys[msgFullName]; ok {
		return m[fieldName]
	}
	return false
}

// reservedTier1Keys maps each Tier-1 Envoy v3 protobuf message full name to the
// set of ELL attribute/block names reserved by Tier-1 sugar. Any residual proto
// field whose name is NOT in this set is emitted as a schema-native Tier-2 field
// (Passthrough.ExtraFields); colliding residual fields are routed to raw { ... }.
var reservedTier1Keys = map[protoreflect.FullName]map[string]bool{
	"envoy.config.bootstrap.v3.Bootstrap": {
		"node": true, "admin": true, "dynamic_resources": true, "layered_runtime": true,
		"stats_sinks": true, "stats_sink": true, "bootstrap_extension": true, "overload_manager": true,
	},
	"envoy.config.core.v3.Node": {
		"id": true, "cluster": true, "locality": true, "metadata": true,
	},
	"envoy.config.bootstrap.v3.Admin": {
		"address": true, "access_log": true, "access_log_path": true, "profile_path": true,
	},
	"envoy.config.bootstrap.v3.Bootstrap.DynamicResources": {
		"lds_config": true, "cds_config": true, "ads_config": true,
	},
	"envoy.config.listener.v3.Listener": {
		"stat_prefix": true, "address": true, "additional_address": true,
		"internal_listener": true, "listener_filters_timeout": true,
		"continue_on_listener_filters_timeout": true, "access_log": true,
		"per_connection_buffer_limit": true, "per_connection_buffer_limit_bytes": true,
		"enable_reuse_port": true, "transparent": true, "freebind": true,
		"listener_filter": true, "filter_chain": true, "default_filter_chain": true,
	},
	"envoy.config.listener.v3.ListenerFilter": {
		"filter_name": true, "typed": true, "any": true, "any_raw": true, "filter_disabled": true,
	},
	"envoy.config.listener.v3.FilterChain": {
		"name": true, "match": true, "tls": true, "transport_socket": true,
		"http_connection_manager": true, "tcp_proxy": true, "network_filter": true,
	},
	"envoy.config.listener.v3.FilterChainMatch": {
		"destination_port": true, "server_names": true, "transport_protocol": true,
		"application_protocols": true, "source_ports": true, "address_suffix": true,
		"suffix_len": true, "prefix_range": true, "source_prefix_range": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext": {
		"name": true, "socket_name": true, "sni": true, "alpn_protocols": true,
		"min_version": true, "max_version": true, "cipher_suites": true,
		"require_client_certificate": true, "allow_renegotiation": true,
		"certificate_sds": true, "certificates_sds": true, "validation_sds": true,
		"certificate": true, "validation": true, "combined_validation_context": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext": {
		"name": true, "socket_name": true, "sni": true, "alpn_protocols": true,
		"min_version": true, "max_version": true, "cipher_suites": true,
		"require_client_certificate": true, "allow_renegotiation": true,
		"certificate_sds": true, "certificates_sds": true, "validation_sds": true,
		"certificate": true, "validation": true, "combined_validation_context": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.CommonTlsContext.CombinedCertificateValidationContext": {
		"default_validation_context": true, "validation_context_sds_secret_config": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.TlsCertificate": {
		"chain": true, "certificate_chain": true, "private_key": true, "password": true, "ocsp_staple": true,
		"watched_directory": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext": {
		"trusted_ca": true, "crl": true, "only_verify_leaf_cert_crl": true,
		"match_typed_subject_alt_name": true, "match_typed_subject_alt_names": true,
		"watched_directory": true,
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {
		"filter_name": true, "stat_prefix": true, "codec_type": true,
		"use_remote_address": true, "xff_num_trusted_hops": true,
		"stream_idle_timeout": true, "request_timeout": true, "request_headers_timeout": true,
		"drain_timeout": true, "delayed_close_timeout": true, "server_name": true,
		"generate_request_id": true, "route_config": true, "rds": true,
		"access_log": true, "http_filters": true, "upgrade_config": true,
		"upgrade_configs": true, "common_http_protocol_options": true,
		"http2_protocol_options": true, "tracing": true,
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.Tracing": {
		"random_sampling": true, "provider": true,
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.Rds": {
		"route_config_name": true, "config_source": true,
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.UpgradeConfig": {
		"upgrade_type": true, "enabled": true, "filters": true, "http_filters": true,
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy": {
		"filter_name": true, "stat_prefix": true, "cluster": true, "idle_timeout": true,
		"max_connect_attempts": true, "weighted_clusters": true, "weighted_cluster": true,
		"access_log": true, "tunneling_config": true,
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.TunnelingConfig": {
		"hostname": true, "use_post": true, "headers_to_add": true,
		"propagate_response_headers": true, "post_path": true,
	},
	"envoy.config.route.v3.RouteConfiguration": {
		"virtual_host": true, "request_headers": true, "response_headers": true,
		"internal_only_headers": true, "validate_clusters": true,
	},
	"envoy.config.route.v3.VirtualHost": {
		"domains": true, "route": true, "request_headers": true, "response_headers": true,
		"retry_policy": true, "typed_per_filter_config": true,
	},
	"envoy.config.route.v3.Route": {
		"name": true, "match": true, "forward": true, "redirect": true, "direct_response": true,
		"request_headers": true, "response_headers": true, "typed_per_filter_config": true,
		"metadata": true,
	},
	"envoy.config.route.v3.RouteMatch": {
		"prefix": true, "exact": true, "path": true, "regex": true, "safe_regex": true,
		"path_separated_prefix": true, "connect_matcher": true, "case_sensitive": true,
		"header": true, "query_param": true, "query_parameter": true, "grpc": true,
	},
	"envoy.config.route.v3.RouteAction": {
		"cluster": true, "cluster_header": true, "prefix_rewrite": true,
		"host_rewrite": true, "host_rewrite_literal": true, "timeout": true,
		"idle_timeout": true, "priority": true, "weighted_clusters": true,
		"weighted_cluster": true, "retry_policy": true, "upgrade_config": true,
	},
	"envoy.config.route.v3.RouteAction.UpgradeConfig": {
		"upgrade_type": true, "enabled": true, "connect_config": true,
	},
	"envoy.config.route.v3.WeightedCluster.ClusterWeight": {
		"name": true, "weight": true, "request_headers": true,
		"response_headers": true, "typed_per_filter_config": true,
	},
	"envoy.config.route.v3.RedirectAction": {
		"host_redirect": true, "path_redirect": true, "prefix_rewrite": true,
		"response_code": true, "https_redirect": true, "scheme_redirect": true,
		"strip_query": true, "port_redirect": true,
	},
	"envoy.config.route.v3.DirectResponseAction": {
		"status": true, "body": true,
	},
	"envoy.config.route.v3.RetryPolicy": {
		"retry_on": true, "num_retries": true, "per_try_timeout": true,
		"retriable_status_codes": true,
	},
	"envoy.config.cluster.v3.Cluster": {
		"type": true, "connect_timeout": true, "lb_policy": true,
		"per_connection_buffer_limit": true, "per_connection_buffer_limit_bytes": true,
		"dns_refresh_rate": true, "respect_dns_ttl": true,
		"cluster_type": true, "custom_cluster_type": true,
		"circuit_breakers": true, "outlier_detection": true, "health_check": true,
		"tls": true, "transport_socket": true, "endpoints": true, "eds": true,
		"http2": true, "upstream_protocol_options": true, "protocol_option": true,
	},
	"envoy.config.cluster.v3.Cluster.EdsClusterConfig": {
		"service_name": true, "eds_config": true, "config_source": true,
	},
	"envoy.config.cluster.v3.CircuitBreakers": {
		"default": true, "high": true, "threshold": true,
	},
	"envoy.config.cluster.v3.CircuitBreakers.Thresholds": {
		"priority": true, "max_connections": true, "max_pending_requests": true,
		"max_requests": true, "max_retries": true, "track_remaining": true,
	},
	"envoy.config.cluster.v3.OutlierDetection": {
		"consecutive_5xx": true, "interval": true, "base_ejection_time": true,
		"max_ejection_percent": true, "enforcing_consecutive_5xx": true,
		"success_rate_minimum_hosts": true, "success_rate_request_volume": true,
	},
	"envoy.config.core.v3.HealthCheck": {
		"timeout": true, "interval": true, "unhealthy_threshold": true,
		"healthy_threshold": true, "initial_jitter": true, "interval_jitter": true,
		"no_traffic_interval": true, "reuse_connection": true,
		"http": true, "tcp": true, "grpc": true, "custom": true,
	},
	"envoy.config.core.v3.HealthCheck.HttpHealthCheck": {
		"host": true, "path": true, "service_name": true, "codec_client_type": true, "expected_statuses": true,
	},
	"envoy.config.core.v3.HealthCheck.TcpHealthCheck": {
		"send": true, "receive": true,
	},
	"envoy.config.core.v3.HealthCheck.GrpcHealthCheck": {
		"service_name": true, "authority": true,
	},
	"envoy.config.core.v3.Http2ProtocolOptions": {
		"max_concurrent_streams": true, "initial_stream_window_size": true,
		"initial_connection_window_size": true, "allow_connect": true,
	},
	"envoy.config.endpoint.v3.ClusterLoadAssignment": {
		"cluster_name": true, "locality": true, "policy": true,
	},
	"envoy.config.endpoint.v3.LocalityLbEndpoints": {
		"region": true, "zone": true, "sub_zone": true,
		"priority": true, "load_balancing_weight": true, "weight": true, "endpoint": true,
	},
	"envoy.config.endpoint.v3.LbEndpoint": {
		"address": true, "hostname": true, "health_status": true,
		"weight": true, "load_balancing_weight": true, "metadata": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.Secret": {
		"name": true, "tls_certificate": true, "certificate": true,
		"validation_context": true, "validation": true,
		"session_ticket_keys": true, "generic_secret": true,
	},
	"envoy.config.core.v3.Address": {
		"ip": true, "address": true, "port": true, "port_value": true,
		"named_port": true, "protocol": true, "ipv4_compat": true, "resolver_name": true,
		"pipe": true, "path": true, "mode": true,
		"envoy_internal": true, "server_listener_name": true, "endpoint_id": true,
	},
	"envoy.config.core.v3.CidrRange": {
		"address_prefix": true, "prefix_len": true,
	},
	"envoy.config.core.v3.DataSource": {
		"filename": true, "inline_string": true, "inline_bytes": true,
		"environment_variable": true, "watched_directory": true,
	},
	"envoy.config.core.v3.HeaderValueOption": {
		"value": true, "append_action": true, "append": true, "keep_empty_value": true,
	},
	"envoy.config.core.v3.Locality": {
		"region": true, "zone": true, "sub_zone": true,
	},
}
