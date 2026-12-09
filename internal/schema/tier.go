package schema

import (
	"sort"
	"strings"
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

// ExtensionMapping records a bidirectional mapping between an ELL short name,
// canonical Envoy v3 extension name, and protobuf full name.
type ExtensionMapping struct {
	ShortName     string
	CanonicalName string
	FullName      string
}

type extensionMapping struct {
	shortName     string
	canonicalName string
	fullName      string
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
	out := make([]ExtensionMapping, len(canonicalExtensionTable))
	for i, m := range canonicalExtensionTable {
		out[i] = ExtensionMapping{
			ShortName:     m.shortName,
			CanonicalName: m.canonicalName,
			FullName:      m.fullName,
		}
	}
	return out
}

// canonicalExtensionTable is the single source of truth for bidirectional
// mapping between ELL short names, canonical Envoy v3 extension names, and
// protobuf type URLs (§2.3.3).
var canonicalExtensionTable = []extensionMapping{
	// Listener filters (Tier 1)
	{shortName: "tls_inspector", canonicalName: "envoy.filters.listener.tls_inspector", fullName: "envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector"},
	{shortName: "http_inspector", canonicalName: "envoy.filters.listener.http_inspector", fullName: "envoy.extensions.filters.listener.http_inspector.v3.HttpInspector"},
	{shortName: "proxy_protocol", canonicalName: "envoy.filters.listener.proxy_protocol", fullName: "envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol"},

	// Network filters (Tier 1)
	{shortName: "http_connection_manager", canonicalName: "envoy.filters.network.http_connection_manager", fullName: "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager"},
	{shortName: "tcp_proxy", canonicalName: "envoy.filters.network.tcp_proxy", fullName: "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy"},

	// HTTP filters (11 Tier 1)
	{shortName: "router", canonicalName: "envoy.filters.http.router", fullName: "envoy.extensions.filters.http.router.v3.Router"},
	{shortName: "cors", canonicalName: "envoy.filters.http.cors", fullName: "envoy.extensions.filters.http.cors.v3.Cors"},
	{shortName: "rbac", canonicalName: "envoy.filters.http.rbac", fullName: "envoy.extensions.filters.http.rbac.v3.RBAC"},
	{shortName: "ext_authz", canonicalName: "envoy.filters.http.ext_authz", fullName: "envoy.extensions.filters.http.ext_authz.v3.ExtAuthz"},
	{shortName: "jwt_authn", canonicalName: "envoy.filters.http.jwt_authn", fullName: "envoy.extensions.filters.http.jwt_authn.v3.JwtAuthentication"},
	{shortName: "local_ratelimit", canonicalName: "envoy.filters.http.local_ratelimit", fullName: "envoy.extensions.filters.http.local_ratelimit.v3.LocalRateLimit"},
	{shortName: "lua", canonicalName: "envoy.filters.http.lua", fullName: "envoy.extensions.filters.http.lua.v3.Lua"},
	{shortName: "compressor", canonicalName: "envoy.filters.http.compressor", fullName: "envoy.extensions.filters.http.compressor.v3.Compressor"},
	{shortName: "fault", canonicalName: "envoy.filters.http.fault", fullName: "envoy.extensions.filters.http.fault.v3.HTTPFault"},
	{shortName: "health_check", canonicalName: "envoy.filters.http.health_check", fullName: "envoy.extensions.filters.http.health_check.v3.HealthCheck"},
	{shortName: "grpc_web", canonicalName: "envoy.filters.http.grpc_web", fullName: "envoy.extensions.filters.http.grpc_web.v3.GrpcWeb"},

	// Access loggers (Tier 1)
	{shortName: "file", canonicalName: "envoy.access_loggers.file", fullName: "envoy.extensions.access_loggers.file.v3.FileAccessLog"},
	{shortName: "stdout", canonicalName: "envoy.access_loggers.stdout", fullName: "envoy.extensions.access_loggers.stream.v3.StdoutAccessLog"},
	{shortName: "stderr", canonicalName: "envoy.access_loggers.stderr", fullName: "envoy.extensions.access_loggers.stream.v3.StderrAccessLog"},

	// Transport sockets (Tier 1 TLS + Tier 2 raw_buffer)
	{shortName: "downstream_tls", canonicalName: "envoy.transport_sockets.tls", fullName: "envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext"},
	{shortName: "upstream_tls", canonicalName: "envoy.transport_sockets.tls", fullName: "envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext"},
	{shortName: "raw_buffer", canonicalName: "envoy.transport_sockets.raw_buffer", fullName: "envoy.extensions.transport_sockets.raw_buffer.v3.RawBuffer"},

	// Well-known Tier-2 Envoy extensions (no ELL short name; canonical Envoy v3 name lookup)
	{canonicalName: "envoy.filters.http.buffer", fullName: "envoy.extensions.filters.http.buffer.v3.Buffer"},
	{canonicalName: "envoy.filters.http.decompressor", fullName: "envoy.extensions.filters.http.decompressor.v3.Decompressor"},
	{canonicalName: "envoy.filters.http.ratelimit", fullName: "envoy.extensions.filters.http.ratelimit.v3.RateLimit"},
	{canonicalName: "envoy.filters.http.ext_proc", fullName: "envoy.extensions.filters.http.ext_proc.v3.ExternalProcessor"},
	{canonicalName: "envoy.filters.http.dynamic_forward_proxy", fullName: "envoy.extensions.filters.http.dynamic_forward_proxy.v3.FilterConfig"},
	{canonicalName: "envoy.filters.http.grpc_json_transcoder", fullName: "envoy.extensions.filters.http.grpc_json_transcoder.v3.GrpcJsonTranscoder"},
	{canonicalName: "envoy.filters.http.grpc_stats", fullName: "envoy.extensions.filters.http.grpc_stats.v3.FilterConfig"},
	{canonicalName: "envoy.filters.http.header_to_metadata", fullName: "envoy.extensions.filters.http.header_to_metadata.v3.Config"},
	{canonicalName: "envoy.filters.http.header_mutation", fullName: "envoy.extensions.filters.http.header_mutation.v3.HeaderMutation"},
	{canonicalName: "envoy.filters.http.ip_tagging", fullName: "envoy.extensions.filters.http.ip_tagging.v3.IPTagging"},
	{canonicalName: "envoy.filters.http.oauth2", fullName: "envoy.extensions.filters.http.oauth2.v3.OAuth2"},
	{canonicalName: "envoy.filters.http.basic_auth", fullName: "envoy.extensions.filters.http.basic_auth.v3.BasicAuth"},
	{canonicalName: "envoy.filters.http.api_key_auth", fullName: "envoy.extensions.filters.http.api_key_auth.v3.ApiKeyAuth"},
	{canonicalName: "envoy.filters.http.csrf", fullName: "envoy.extensions.filters.http.csrf.v3.CsrfPolicy"},
	{canonicalName: "envoy.filters.http.tap", fullName: "envoy.extensions.filters.http.tap.v3.Tap"},
	{canonicalName: "envoy.filters.http.wasm", fullName: "envoy.extensions.filters.http.wasm.v3.Wasm"},
	{canonicalName: "envoy.filters.http.bandwidth_limit", fullName: "envoy.extensions.filters.http.bandwidth_limit.v3.BandwidthLimit"},
	{canonicalName: "envoy.filters.http.admission_control", fullName: "envoy.extensions.filters.http.admission_control.v3.AdmissionControl"},
	{canonicalName: "envoy.filters.http.adaptive_concurrency", fullName: "envoy.extensions.filters.http.adaptive_concurrency.v3.AdaptiveConcurrency"},
	{canonicalName: "envoy.filters.http.custom_response", fullName: "envoy.extensions.filters.http.custom_response.v3.CustomResponse"},
	{canonicalName: "envoy.filters.http.set_metadata", fullName: "envoy.extensions.filters.http.set_metadata.v3.Config"},
	{canonicalName: "envoy.filters.http.stateful_session", fullName: "envoy.extensions.filters.http.stateful_session.v3.StatefulSession"},
	{canonicalName: "envoy.filters.http.upstream_codec", fullName: "envoy.extensions.filters.http.upstream_codec.v3.UpstreamCodec"},
	{canonicalName: "envoy.filters.http.composite", fullName: "envoy.extensions.filters.http.composite.v3.Composite"},
	{canonicalName: "envoy.filters.network.direct_response", fullName: "envoy.extensions.filters.network.direct_response.v3.Config"},
	{canonicalName: "envoy.filters.network.echo", fullName: "envoy.extensions.filters.network.echo.v3.Echo"},
	{canonicalName: "envoy.filters.network.ext_authz", fullName: "envoy.extensions.filters.network.ext_authz.v3.ExtAuthz"},
	{canonicalName: "envoy.filters.network.local_ratelimit", fullName: "envoy.extensions.filters.network.local_ratelimit.v3.LocalRateLimit"},
	{canonicalName: "envoy.filters.network.ratelimit", fullName: "envoy.extensions.filters.network.ratelimit.v3.RateLimit"},
	{canonicalName: "envoy.filters.network.rbac", fullName: "envoy.extensions.filters.network.rbac.v3.RBAC"},
	{canonicalName: "envoy.filters.network.redis_proxy", fullName: "envoy.extensions.filters.network.redis_proxy.v3.RedisProxy"},
	{canonicalName: "envoy.filters.network.sni_cluster", fullName: "envoy.extensions.filters.network.sni_cluster.v3.SniCluster"},
	{canonicalName: "envoy.filters.network.sni_dynamic_forward_proxy", fullName: "envoy.extensions.filters.network.sni_dynamic_forward_proxy.v3.FilterConfig"},
	{canonicalName: "envoy.filters.network.wasm", fullName: "envoy.extensions.filters.network.wasm.v3.Wasm"},
	{canonicalName: "envoy.filters.network.connection_limit", fullName: "envoy.extensions.filters.network.connection_limit.v3.ConnectionLimit"},
	{canonicalName: "envoy.filters.listener.original_dst", fullName: "envoy.extensions.filters.listener.original_dst.v3.OriginalDst"},
	{canonicalName: "envoy.filters.listener.original_src", fullName: "envoy.extensions.filters.listener.original_src.v3.OriginalSrc"},
	{canonicalName: "envoy.filters.listener.local_ratelimit", fullName: "envoy.extensions.filters.listener.local_ratelimit.v3.LocalRateLimit"},
	{canonicalName: "envoy.access_loggers.http_grpc", fullName: "envoy.extensions.access_loggers.grpc.v3.HttpGrpcAccessLogConfig"},
	{canonicalName: "envoy.access_loggers.tcp_grpc", fullName: "envoy.extensions.access_loggers.grpc.v3.TcpGrpcAccessLogConfig"},
	{canonicalName: "envoy.access_loggers.fluentd", fullName: "envoy.extensions.access_loggers.fluentd.v3.FluentdAccessLogConfig"},
	{canonicalName: "envoy.access_loggers.wasm", fullName: "envoy.extensions.access_loggers.wasm.v3.WasmAccessLog"},
	{canonicalName: "envoy.compression.gzip.compressor", fullName: "envoy.extensions.compression.gzip.compressor.v3.Gzip"},
	{canonicalName: "envoy.compression.gzip.decompressor", fullName: "envoy.extensions.compression.gzip.decompressor.v3.Gzip"},
	{canonicalName: "envoy.compression.brotli.compressor", fullName: "envoy.extensions.compression.brotli.compressor.v3.Brotli"},
	{canonicalName: "envoy.compression.brotli.decompressor", fullName: "envoy.extensions.compression.brotli.decompressor.v3.Brotli"},
	{canonicalName: "envoy.compression.zstd.compressor", fullName: "envoy.extensions.compression.zstd.compressor.v3.Zstd"},
	{canonicalName: "envoy.compression.zstd.decompressor", fullName: "envoy.extensions.compression.zstd.decompressor.v3.Zstd"},
	{canonicalName: "envoy.transport_sockets.upstream_proxy_protocol", fullName: "envoy.extensions.transport_sockets.proxy_protocol.v3.ProxyProtocolUpstreamTransport"},
	{canonicalName: "envoy.transport_sockets.quic", fullName: "envoy.extensions.transport_sockets.quic.v3.QuicDownstreamTransport"},
	{canonicalName: "envoy.transport_sockets.starttls", fullName: "envoy.extensions.transport_sockets.starttls.v3.StartTlsConfig"},
	{canonicalName: "envoy.transport_sockets.tap", fullName: "envoy.extensions.transport_sockets.tap.v3.Tap"},
	{canonicalName: "envoy.extensions.upstreams.http.v3.HttpProtocolOptions", fullName: "envoy.extensions.upstreams.http.v3.HttpProtocolOptions"},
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
		if m.canonicalName != "" {
			fullNameToCanonName[m.fullName] = m.canonicalName
		}
		if m.shortName != "" {
			shortNameToTypeURL[m.shortName] = typeURLPrefix + m.fullName
			fullNameToShortNames[m.fullName] = append(fullNameToShortNames[m.fullName], m.shortName)
		}
	}
}

// extractFullName strips any type URL prefix (up to and including the last '/')
// and any leading '.' without allocating when no trimming is needed.
func extractFullName(nameOrURL string) string {
	s := strings.TrimSpace(nameOrURL)
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.TrimPrefix(s, ".")
	return s
}

// ClassifyType classifies a protobuf type URL or full name into Tier1Sugared,
// Tier2SchemaDriven, or Tier3Opaque per ADR-003 and §2.3.2.
func (r *SchemaRegistry) ClassifyType(typeURL string) SupportTier {
	fullName := extractFullName(typeURL)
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
		if _, ok := r.FindMessageByName(protoreflectFullName(fullName)); ok {
			return Tier2SchemaDriven
		}
	}
	return Tier3Opaque
}

// CanonicalFilterName returns the canonical Envoy v3 extension name (e.g.,
// "envoy.filters.http.router", "envoy.transport_sockets.tls") for a given
// protobuf type URL or full name.
func (r *SchemaRegistry) CanonicalFilterName(typeURL string) (string, bool) {
	fullName := extractFullName(typeURL)
	name, ok := fullNameToCanonName[fullName]
	return name, ok
}

// TypeURLForShortName returns the canonical "type.googleapis.com/..." URL for
// an ELL Tier-1/well-known short name (e.g., "router", "tls_inspector",
// "downstream_tls", "upstream_tls", "raw_buffer").
func (r *SchemaRegistry) TypeURLForShortName(shortName string) (string, bool) {
	u, ok := shortNameToTypeURL[shortName]
	return u, ok
}
