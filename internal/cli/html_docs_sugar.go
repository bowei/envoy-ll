package cli

import (
	"fmt"
	"strings"

	"github.com/envoy-little-lang/ell/internal/protodocs"
)

// ellSugarDocs is the deduplicated catalog of ELL syntactic sugar
// transformation rules, keyed by stable sugar ID. Pruned into
// #ell-protodocs JSON to only the sugars actually referenced in a rendered file.
var ellSugarDocs map[string]*protodocs.SugarDoc

// ellFieldHints maps canonical (protoMessageFQN -> protoFieldName -> ELL sugar label)
// so browsing an Envoy message's field list in the doc drawer shows reverse
// "ELL: <name>" pills alongside the "set" pill.
var ellFieldHints = map[string]map[string]string{
	"envoy.config.bootstrap.v3.Bootstrap": {
		"static_resources": "top-level listener / cluster / secret",
	},
	"envoy.config.listener.v3.Listener": {
		"address":                           `address = "ip:port"`,
		"additional_addresses":              "additional_address",
		"filter_chains":                     "filter_chain",
		"listener_filters":                  "listener_filter",
		"per_connection_buffer_limit_bytes": "per_connection_buffer_limit",
	},
	"envoy.config.core.v3.Address": {
		"socket_address":         `address = "ip:port" / address { ip, port }`,
		"pipe":                   `address = "unix://..."`,
		"envoy_internal_address": "envoy_internal",
	},
	"envoy.config.core.v3.SocketAddress": {
		"address":    "ip",
		"port_value": "port",
	},
	"envoy.config.listener.v3.FilterChain": {
		"filter_chain_match": "match",
		"transport_socket":   "tls {}",
		"filters":            "http_connection_manager / tcp_proxy / network_filter",
	},
	"envoy.config.listener.v3.FilterChainMatch": {
		"prefix_ranges":        "prefix_range",
		"source_prefix_ranges": "source_prefix_range",
	},
	"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext": {
		"common_tls_context": "flattened into tls {}",
	},
	"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext": {
		"common_tls_context": "flattened into tls {}",
	},
	"envoy.extensions.transport_sockets.tls.v3.CommonTlsContext": {
		"tls_certificates":                     "certificate {}",
		"tls_certificate_sds_secret_configs":   "certificate_sds = sds(...)",
		"validation_context":                   "validation {}",
		"validation_context_sds_secret_config": "validation_sds = sds(...)",
		"tls_params":                           "min_version / max_version / cipher_suites",
	},
	"envoy.extensions.transport_sockets.tls.v3.TlsParameters": {
		"tls_minimum_protocol_version": "min_version",
		"tls_maximum_protocol_version": "max_version",
	},
	"envoy.extensions.transport_sockets.tls.v3.TlsCertificate": {
		"certificate_chain": "chain",
		"watched_directory": `watched_directory = "/path"`,
	},
	"envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext": {
		"match_typed_subject_alt_names": "match_typed_subject_alt_name",
		"watched_directory":             `watched_directory = "/path"`,
	},
	"envoy.config.core.v3.DataSource": {
		"filename":             `file("...")`,
		"inline_string":        `inline("...")`,
		"inline_bytes":         `inline_bytes("...")`,
		"environment_variable": `env("...")`,
	},
	"envoy.config.core.v3.WatchedDirectory": {
		"path": `watched_directory = "/path"`,
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {
		"upgrade_configs": "upgrade_config",
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.Tracing": {
		"random_sampling": "random_sampling = <float>",
	},
	"envoy.config.route.v3.RouteConfiguration": {
		"virtual_hosts":              "virtual_host",
		"request_headers_to_add":     "request_headers { add/set/header }",
		"request_headers_to_remove":  "request_headers { remove = [...] }",
		"response_headers_to_add":    "response_headers { add/set/header }",
		"response_headers_to_remove": "response_headers { remove = [...] }",
	},
	"envoy.config.route.v3.VirtualHost": {
		"routes":                     "route",
		"request_headers_to_add":     "request_headers { add/set/header }",
		"request_headers_to_remove":  "request_headers { remove = [...] }",
		"response_headers_to_add":    "response_headers { add/set/header }",
		"response_headers_to_remove": "response_headers { remove = [...] }",
	},
	"envoy.config.route.v3.Route": {
		"route":                      "forward {}",
		"request_headers_to_add":     "request_headers { add/set/header }",
		"request_headers_to_remove":  "request_headers { remove = [...] }",
		"response_headers_to_add":    "response_headers { add/set/header }",
		"response_headers_to_remove": "response_headers { remove = [...] }",
		"metadata":                   "metadata = { ... } (filter_metadata)",
	},
	"envoy.config.route.v3.RouteMatch": {
		"path":             "exact",
		"safe_regex":       "regex",
		"headers":          "header",
		"query_parameters": "query_parameter / query_param",
	},
	"envoy.config.route.v3.RouteAction": {
		"host_rewrite_literal": "host_rewrite",
		"upgrade_configs":      `upgrade_config "<type>"`,
	},
	"envoy.config.route.v3.WeightedCluster": {
		"clusters": `cluster "<name>" {}`,
	},
	"envoy.config.route.v3.WeightedCluster.ClusterWeight": {
		"request_headers_to_add":     "request_headers { add/set/header }",
		"request_headers_to_remove":  "request_headers { remove = [...] }",
		"response_headers_to_add":    "response_headers { add/set/header }",
		"response_headers_to_remove": "response_headers { remove = [...] }",
	},
	"envoy.config.route.v3.RetryPolicy": {
		"retry_on": "retry_on = [...] (list ↔ CSV)",
	},
	"envoy.config.route.v3.DirectResponseAction": {
		"body": `body = inline("...") or "..."`,
	},
	"envoy.config.core.v3.HeaderValueOption": {
		"header": `header "<key>" { value = "..." }`,
	},
	"envoy.config.cluster.v3.Cluster": {
		"per_connection_buffer_limit_bytes": "per_connection_buffer_limit",
		"transport_socket":                  "tls {}",
		"health_checks":                     "health_check",
		"load_assignment":                   "endpoints {}",
		"eds_cluster_config":                "eds {}",
		"http2_protocol_options":            "http2 {}",
		"typed_extension_protocol_options":  "upstream_protocol_options / protocol_option",
	},
	"envoy.config.cluster.v3.CircuitBreakers": {
		"thresholds": "default {} / high {}",
	},
	"envoy.config.core.v3.HealthCheck": {
		"http_health_check":   "http {}",
		"tcp_health_check":    "tcp {}",
		"grpc_health_check":   "grpc {}",
		"custom_health_check": "custom {}",
	},
	"envoy.config.endpoint.v3.ClusterLoadAssignment": {
		"cluster_name": "inherited from enclosing cluster",
		"endpoints":    "locality {}",
	},
	"envoy.config.endpoint.v3.LocalityLbEndpoints": {
		"locality":              "region / zone / sub_zone",
		"lb_endpoints":          `endpoint "<addr>" {}`,
		"load_balancing_weight": "weight",
	},
	"envoy.config.endpoint.v3.LbEndpoint": {
		"endpoint":              `endpoint "<addr>" { hostname }`,
		"load_balancing_weight": "weight",
		"metadata":              "metadata = { ... } (filter_metadata)",
	},
	"envoy.config.endpoint.v3.Endpoint": {
		"address": "block label on endpoint",
	},
	"envoy.extensions.transport_sockets.tls.v3.Secret": {
		"tls_certificate":    "certificate {}",
		"validation_context": "validation {}",
	},
	"envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys": {
		"keys": "key = file(...)",
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.TunnelingConfig": {
		"headers_to_add": "headers_to_add { add/set/header }",
	},
}

// isSugarLang reports whether an ellLanguageDocs key represents syntactic
// sugar (directives & shorthand constructors) that should be highlighted by
// the optional "Highlight sugar" toggle.
func isSugarLang(lang string) bool {
	switch lang {
	case "%type_alias", "%let", "sds", "file", "inline", "inline_bytes", "env":
		return true
	default:
		return false
	}
}

// listenerFilterLabelTypes maps ELL Tier-1 listener_filter short labels to
// their concrete Envoy v3 listener filter config message.
var listenerFilterLabelTypes = map[string]string{
	"tls_inspector":  "envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector",
	"http_inspector": "envoy.extensions.filters.listener.http_inspector.v3.HttpInspector",
	"proxy_protocol": "envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol",
}

// tier1ChildBlockSugars maps (parentMessageType, childBlockKeyword) to the
// sugar ID describing the structural transformation performed by that block.
var tier1ChildBlockSugars = map[string]map[string]string{
	"envoy.config.listener.v3.Listener": {
		"additional_address": "addr.additional_block",
	},
	"envoy.config.core.v3.Address": {
		"envoy_internal": "addr.envoy_internal",
	},
	"envoy.config.listener.v3.FilterChain": {
		"match":                   "filter_chain.match",
		"tls":                     "tls.downstream",
		"http_connection_manager": "net_filter.http_connection_manager",
		"tcp_proxy":               "net_filter.tcp_proxy",
	},
	"envoy.config.listener.v3.FilterChainMatch": {
		"prefix_range":        "filter_chain.prefix_range",
		"source_prefix_range": "filter_chain.source_prefix_range",
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {
		"http_filters":   "hcm.http_filters",
		"upgrade_config": "route.upgrade_config",
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter": {
		"router":          "http_filter.router",
		"cors":            "http_filter.cors",
		"rbac":            "http_filter.rbac",
		"ext_authz":       "http_filter.ext_authz",
		"jwt_authn":       "http_filter.jwt_authn",
		"local_ratelimit": "http_filter.local_ratelimit",
		"lua":             "http_filter.lua",
		"compressor":      "http_filter.compressor",
		"fault":           "http_filter.fault",
		"health_check":    "http_filter.health_check",
		"grpc_web":        "http_filter.grpc_web",
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy": {
		"weighted_clusters": "tcp_proxy.weighted_clusters",
		"weighted_cluster":  "tcp_proxy.weighted_clusters",
	},
	"envoy.config.route.v3.Route": {
		"forward": "route.forward",
	},
	"envoy.config.route.v3.RouteMatch": {
		"header":          "match.header",
		"query_param":     "match.query_param",
		"query_parameter": "match.query_param",
	},
	"envoy.config.route.v3.RouteAction": {
		"weighted_clusters": "route.weighted_clusters",
		"weighted_cluster":  "route.weighted_clusters",
		"upgrade_config":    "route.upgrade_config",
	},
	"envoy.config.route.v3.WeightedCluster": {
		"cluster": "route.weighted_cluster_item",
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster": {
		"cluster": "tcp_proxy.weighted_cluster_item",
	},
	"envoy.config.cluster.v3.Cluster": {
		"tls":                       "tls.upstream",
		"endpoints":                 "endpoints.inline",
		"eds":                       "cluster.eds",
		"http2":                     "cluster.http2",
		"upstream_protocol_options": "cluster.upstream_protocol_options",
		"upstream_http":             "cluster.upstream_protocol_options",
		"protocol_option":           "cluster.protocol_option",
		"circuit_breakers":          "cluster.circuit_breakers",
		"custom_cluster_type":       "cluster.custom_cluster_type",
	},
	"envoy.config.cluster.v3.CircuitBreakers": {
		"default":   "cb.default",
		"high":      "cb.high",
		"threshold": "cb.threshold",
	},
	"envoy.config.core.v3.HealthCheck": {
		"http":   "health_check.http",
		"tcp":    "health_check.tcp",
		"grpc":   "health_check.grpc",
		"custom": "health_check.custom",
	},
	"envoy.config.endpoint.v3.ClusterLoadAssignment": {
		"locality": "endpoints.locality",
	},
	"envoy.config.endpoint.v3.LocalityLbEndpoints": {
		"endpoint": "endpoints.endpoint",
	},
	"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext": {
		"certificate":                 "tls.downstream.certificate",
		"tls_certificate":             "tls.downstream.certificate",
		"validation":                  "tls.downstream.validation",
		"validation_context":          "tls.downstream.validation",
		"combined_validation_context": "tls.downstream.combined_validation",
	},
	"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext": {
		"certificate":                 "tls.upstream.certificate",
		"tls_certificate":             "tls.upstream.certificate",
		"validation":                  "tls.upstream.validation",
		"validation_context":          "tls.upstream.validation",
		"combined_validation_context": "tls.upstream.combined_validation",
	},
	"envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext": {
		"match_typed_subject_alt_name": "validation.match_san",
	},
	"envoy.extensions.transport_sockets.tls.v3.Secret": {
		"certificate":         "secret.certificate",
		"validation":          "secret.validation",
		"session_ticket_keys": "secret.session_ticket_keys",
	},
}

// tier1TopBlockSugars maps top-level ELL block keywords (depth == 0) to
// contextual sugar notes (Bootstrap static_resources promotion).
var tier1TopBlockSugars = map[string]string{
	"listener": "bootstrap.listener",
	"cluster":  "bootstrap.cluster",
	"secret":   "bootstrap.secret",
}

// tier1AttrSugarIDs maps (enclosingMessageType, ellAttributeKey) to the sugar
// ID explaining the field rename or structural hoisting.
var tier1AttrSugarIDs = map[string]map[string]string{
	"envoy.config.listener.v3.Listener": {
		"per_connection_buffer_limit": "listener.buffer_limit",
	},
	"envoy.config.cluster.v3.Cluster": {
		"per_connection_buffer_limit": "cluster.buffer_limit",
		"custom_cluster_type":         "cluster.custom_cluster_type",
	},
	"envoy.config.core.v3.Address": {
		"ip":            "addr.ip",
		"port":          "addr.port",
		"ipv4_compat":   "addr.ipv4_compat",
		"protocol":      "addr.protocol",
		"resolver_name": "addr.resolver_name",
		"named_port":    "addr.named_port",
		"address":       "addr.ip",
		"port_value":    "addr.port",
	},
	"envoy.config.route.v3.RouteMatch": {
		"exact": "match.exact",
		"regex": "match.regex",
	},
	"envoy.config.route.v3.RouteAction": {
		"host_rewrite": "route.host_rewrite",
	},
	"envoy.config.endpoint.v3.LocalityLbEndpoints": {
		"region":   "locality.region",
		"zone":     "locality.zone",
		"sub_zone": "locality.sub_zone",
		"weight":   "locality.weight",
	},
	"envoy.config.endpoint.v3.LbEndpoint": {
		"weight":   "endpoint.weight",
		"hostname": "endpoint.hostname",
		"address":  "endpoint.address",
	},
	"envoy.extensions.transport_sockets.tls.v3.TlsCertificate": {
		"chain": "cert.chain",
	},
	"envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys": {
		"key": "secret.session_ticket_key",
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {
		"filter_name": "net_filter.filter_name",
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy": {
		"filter_name": "net_filter.filter_name",
	},
	"envoy.extensions.access_loggers.file.v3.FileAccessLog": {
		"name":        "access_log.outer_name",
		"filter_name": "access_log.outer_name",
		"filter":      "access_log.outer_filter",
	},
	"envoy.extensions.access_loggers.stream.v3.StdoutAccessLog": {
		"name":        "access_log.outer_name",
		"filter_name": "access_log.outer_name",
		"filter":      "access_log.outer_filter",
	},
	"envoy.extensions.access_loggers.stream.v3.StderrAccessLog": {
		"name":        "access_log.outer_name",
		"filter_name": "access_log.outer_name",
		"filter":      "access_log.outer_filter",
	},
	"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext": {
		"name":             "tls.downstream.name",
		"socket_name":      "tls.downstream.name",
		"alpn_protocols":   "tls.downstream.alpn_protocols",
		"certificate_sds":  "tls.downstream.certificate_sds",
		"certificates_sds": "tls.downstream.certificate_sds",
		"validation_sds":   "tls.downstream.validation_sds",
		"min_version":      "tls.downstream.min_version",
		"max_version":      "tls.downstream.max_version",
		"cipher_suites":    "tls.downstream.cipher_suites",
	},
	"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext": {
		"name":             "tls.upstream.name",
		"socket_name":      "tls.upstream.name",
		"alpn_protocols":   "tls.upstream.alpn_protocols",
		"certificate_sds":  "tls.upstream.certificate_sds",
		"certificates_sds": "tls.upstream.certificate_sds",
		"validation_sds":   "tls.upstream.validation_sds",
		"min_version":      "tls.upstream.min_version",
		"max_version":      "tls.upstream.max_version",
		"cipher_suites":    "tls.upstream.cipher_suites",
	},
}

func init() {
	ellSugarDocs = buildSugarDocsRegistry()

	// Register outer HttpFilter hoisted attributes on all 11 Tier-1 HTTP filters.
	for _, f := range tier1HttpFilterMeta {
		if tier1AttrSugarIDs[f.protoType] == nil {
			tier1AttrSugarIDs[f.protoType] = make(map[string]string)
		}
		tier1AttrSugarIDs[f.protoType]["filter_name"] = "http_filter.outer_name"
		tier1AttrSugarIDs[f.protoType]["is_optional"] = "http_filter.outer_is_optional"
		tier1AttrSugarIDs[f.protoType]["disabled"] = "http_filter.outer_disabled"

		if tier1AttrFieldTargets[f.protoType] == nil {
			tier1AttrFieldTargets[f.protoType] = make(map[string]docRef)
		}
		tier1AttrFieldTargets[f.protoType]["filter_name"] = docRef{Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Field: "name"}
		tier1AttrFieldTargets[f.protoType]["is_optional"] = docRef{Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Field: "is_optional"}
		tier1AttrFieldTargets[f.protoType]["disabled"] = docRef{Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Field: "disabled"}
	}

	// Register outer ListenerFilter hoisted attributes on all 3 Tier-1 listener filters.
	for _, lf := range tier1ListenerFilterMeta {
		if tier1AttrSugarIDs[lf.protoType] == nil {
			tier1AttrSugarIDs[lf.protoType] = make(map[string]string)
		}
		tier1AttrSugarIDs[lf.protoType]["filter_name"] = "listener_filter.outer_name"
		tier1AttrSugarIDs[lf.protoType]["filter_disabled"] = "listener_filter.outer_disabled"

		if tier1AttrFieldTargets[lf.protoType] == nil {
			tier1AttrFieldTargets[lf.protoType] = make(map[string]docRef)
		}
		tier1AttrFieldTargets[lf.protoType]["filter_name"] = docRef{Type: "envoy.config.listener.v3.ListenerFilter", Field: "name"}
		tier1AttrFieldTargets[lf.protoType]["filter_disabled"] = docRef{Type: "envoy.config.listener.v3.ListenerFilter", Field: "filter_disabled"}
	}
}

type tier1ExtMeta struct {
	shortName     string
	canonicalName string
	protoType     string
}

var tier1HttpFilterMeta = []tier1ExtMeta{
	{"router", "envoy.filters.http.router", "envoy.extensions.filters.http.router.v3.Router"},
	{"cors", "envoy.filters.http.cors", "envoy.extensions.filters.http.cors.v3.Cors"},
	{"rbac", "envoy.filters.http.rbac", "envoy.extensions.filters.http.rbac.v3.RBAC"},
	{"ext_authz", "envoy.filters.http.ext_authz", "envoy.extensions.filters.http.ext_authz.v3.ExtAuthz"},
	{"jwt_authn", "envoy.filters.http.jwt_authn", "envoy.extensions.filters.http.jwt_authn.v3.JwtAuthentication"},
	{"local_ratelimit", "envoy.filters.http.local_ratelimit", "envoy.extensions.filters.http.local_ratelimit.v3.LocalRateLimit"},
	{"lua", "envoy.filters.http.lua", "envoy.extensions.filters.http.lua.v3.Lua"},
	{"compressor", "envoy.filters.http.compressor", "envoy.extensions.filters.http.compressor.v3.Compressor"},
	{"fault", "envoy.filters.http.fault", "envoy.extensions.filters.http.fault.v3.HTTPFault"},
	{"health_check", "envoy.filters.http.health_check", "envoy.extensions.filters.http.health_check.v3.HealthCheck"},
	{"grpc_web", "envoy.filters.http.grpc_web", "envoy.extensions.filters.http.grpc_web.v3.GrpcWeb"},
}

var tier1ListenerFilterMeta = []tier1ExtMeta{
	{"tls_inspector", "envoy.filters.listener.tls_inspector", "envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector"},
	{"http_inspector", "envoy.filters.listener.http_inspector", "envoy.extensions.filters.listener.http_inspector.v3.HttpInspector"},
	{"proxy_protocol", "envoy.filters.listener.proxy_protocol", "envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol"},
}

var tier1AccessLogMeta = []tier1ExtMeta{
	{"file", "envoy.access_loggers.file", "envoy.extensions.access_loggers.file.v3.FileAccessLog"},
	{"stdout", "envoy.access_loggers.stdout", "envoy.extensions.access_loggers.stream.v3.StdoutAccessLog"},
	{"stderr", "envoy.access_loggers.stderr", "envoy.extensions.access_loggers.stream.v3.StderrAccessLog"},
}

func shortProtoLeaf(fqn string) string {
	if i := strings.LastIndexByte(fqn, '.'); i >= 0 {
		return fqn[i+1:]
	}
	return fqn
}

func buildSugarDocsRegistry() map[string]*protodocs.SugarDoc {
	m := make(map[string]*protodocs.SugarDoc, 96)
	add := func(d *protodocs.SugarDoc) {
		m[d.ID] = d
	}

	// =========================================================================
	// 1. Generic Structural & Value Literal Sugars
	// =========================================================================
	add(&protodocs.SugarDoc{
		ID:         "dotted_key",
		Kind:       "dotted_key",
		Tier:       "B",
		Badge:      "Dotted path",
		Title:      "Dotted-Key Path Folding",
		Summary:    "Collapses chains of single-field nested protobuf objects into one dotted key (`a.b.c = value`). Sibling dotted keys sharing a prefix merge recursively on compile.",
		ExampleELL: `filter_enabled.default_value.numerator = 100`,
		ExampleYAML: `filter_enabled:
  default_value:
    numerator: 100`,
		Fallback: "Folding stops at empty objects (`{}`), multi-field objects, or keys requiring quotes (such as headers or dotted map keys).",
	})

	add(&protodocs.SugarDoc{
		ID:      "folded_ext",
		Kind:    "folded_header",
		Tier:    "B",
		Badge:   "Folded header",
		Title:   "Folded Extension Header",
		Summary: "Folds an Envoy extension wrapper (`name`) and its nested `typed_config` (`google.protobuf.Any`) onto a single block header line (`<wrapper> \"<name>\" typed|any|any_raw <Type> { ... }`), removing one level of braces.",
		ExampleELL: `filter "envoy.filters.http.buffer" typed buffer.Buffer {
  max_request_bytes = 1MiB
}`,
		ExampleYAML: `- name: envoy.filters.http.buffer
  typed_config:
    "@type": type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer
    max_request_bytes: 1048576`,
		Fallback: "Stays unfolded (`filter \"...\" { is_optional = true; typed ... {} }`) whenever the outer wrapper sets sibling fields (`is_optional`, `disabled`, `filter_disabled`, `filter`) or carries unknown wire bytes.",
	})

	add(&protodocs.SugarDoc{
		ID:        "literal.duration",
		Kind:      "literal",
		Tier:      "A",
		Badge:     "Duration literal",
		Title:     "Duration Literal",
		ELLForm:   "30s / 1m30s / 500ms",
		ProtoForm: "google.protobuf.Duration",
		Summary:   "Compiles human-readable duration units (`h`, `m`, `s`, `ms`, `us`, `ns`) with exact integer arithmetic into [google.protobuf.Duration](proto:google.protobuf.Duration) (`seconds` + `nanos`).",
	})

	add(&protodocs.SugarDoc{
		ID:        "literal.bytesize",
		Kind:      "literal",
		Tier:      "A",
		Badge:     "Byte-size literal",
		Title:     "Byte-Size Literal",
		ELLForm:   "64KiB / 1MiB / 10MB",
		ProtoForm: "uint64 / UInt32Value bytes",
		Summary:   "Compiles binary IEC (`KiB`, `MiB`, `GiB`, `TiB`) or decimal SI (`B`, `KB`, `MB`, `GB`, `TB`) byte units into an exact integer byte count (wrapping in `UInt32Value` / `UInt64Value` when the target field is a protobuf wrapper).",
	})

	// =========================================================================
	// 2. Language Directives & Builtin Constructors (linked from LangDoc.Sugar)
	// =========================================================================
	add(&protodocs.SugarDoc{
		ID:      "lang.type_alias",
		Kind:    "shorthand",
		Tier:    "B",
		Badge:   "Package alias",
		ELLName: "%type_alias",
		Summary: "Eliminates repeated long protobuf package prefixes and `type.googleapis.com/...` URLs inside `typed`, `any`, `any_raw`, and `protocol_option` labels. Expanded at compile time with zero wire footprint.",
		ExampleELL: `%type_alias { buffer = "envoy.extensions.filters.http.buffer.v3" }
filter "envoy.filters.http.buffer" typed buffer.Buffer {}`,
		ExampleYAML: `- name: envoy.filters.http.buffer
  typed_config:
    "@type": type.googleapis.com/envoy.extensions.filters.http.buffer.v3.Buffer`,
	})

	add(&protodocs.SugarDoc{
		ID:      "lang.let",
		Kind:    "shorthand",
		Tier:    "B",
		Badge:   "Hoisted constant",
		ELLName: "%let",
		Summary: "Hoists repeated expressions or block bodies into file-local `$name` variables and expands them deterministically at the CST level before lowering, eliminating config duplication with zero xDS footprint.",
		ExampleELL: `%let $cb = { default { max_connections = 1024 } }
cluster "backend" { circuit_breakers $cb }`,
		ExampleYAML: `name: backend
circuit_breakers:
  thresholds:
    - priority: DEFAULT
      max_connections: 1024`,
	})

	add(&protodocs.SugarDoc{
		ID:      "lang.sds",
		Kind:    "shorthand",
		Tier:    "B",
		Badge:   "Flattens SdsSecretConfig",
		ELLName: "sds(...)",
		Summary: "Constructs an [SdsSecretConfig](proto:envoy.extensions.transport_sockets.tls.v3.SdsSecretConfig) inline from a secret name and optional [ConfigSource](proto:envoy.config.core.v3.ConfigSource).",
		Path: []protodocs.SugarStep{
			{Field: "name", Type: "envoy.extensions.transport_sockets.tls.v3.SdsSecretConfig", Note: "1st argument"},
			{Field: "sds_config", Type: "envoy.config.core.v3.ConfigSource", Note: "optional 2nd argument", Target: true},
		},
		ExampleYAML: `name: server_cert
sds_config:
  ads: {}
  resource_api_version: V3`,
	})

	add(&protodocs.SugarDoc{
		ID:        "lang.file",
		Kind:      "shorthand",
		Tier:      "A",
		Badge:     "DataSource constructor",
		ELLName:   "file(...)",
		ELLForm:   `file("/path/to/file")`,
		ProtoForm: `DataSource { filename: "/path/to/file" }`,
		Summary:   "Flattens a [DataSource](proto:envoy.config.core.v3.DataSource) message setting the `filename` oneof branch into a single constructor call.",
		Path: []protodocs.SugarStep{
			{Field: "filename", Type: "envoy.config.core.v3.DataSource", Note: "oneof specifier", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:        "lang.inline",
		Kind:      "shorthand",
		Tier:      "A",
		Badge:     "DataSource constructor",
		ELLName:   "inline(...)",
		ELLForm:   `inline("text")`,
		ProtoForm: `DataSource { inline_string: "text" }`,
		Summary:   "Flattens a [DataSource](proto:envoy.config.core.v3.DataSource) message setting the `inline_string` oneof branch into a single constructor call.",
		Path: []protodocs.SugarStep{
			{Field: "inline_string", Type: "envoy.config.core.v3.DataSource", Note: "oneof specifier", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:        "lang.inline_bytes",
		Kind:      "shorthand",
		Tier:      "A",
		Badge:     "DataSource constructor",
		ELLName:   "inline_bytes(...)",
		ELLForm:   `inline_bytes("<base64>")`,
		ProtoForm: `DataSource { inline_bytes: "<base64>" }`,
		Summary:   "Flattens a [DataSource](proto:envoy.config.core.v3.DataSource) message setting the `inline_bytes` oneof branch into a single constructor call.",
		Path: []protodocs.SugarStep{
			{Field: "inline_bytes", Type: "envoy.config.core.v3.DataSource", Note: "oneof specifier", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:        "lang.env",
		Kind:      "shorthand",
		Tier:      "A",
		Badge:     "DataSource constructor",
		ELLName:   "env(...)",
		ELLForm:   `env("VAR_NAME")`,
		ProtoForm: `DataSource { environment_variable: "VAR_NAME" }`,
		Summary:   "Flattens a [DataSource](proto:envoy.config.core.v3.DataSource) message setting the `environment_variable` oneof branch into a single constructor call.",
		Path: []protodocs.SugarStep{
			{Field: "environment_variable", Type: "envoy.config.core.v3.DataSource", Note: "oneof specifier", Target: true},
		},
	})

	// =========================================================================
	// 3. Bootstrap static_resources Promotion (Brief Contextual Note)
	// =========================================================================
	for _, br := range []struct {
		id, kw, listField, protoType string
	}{
		{"bootstrap.listener", "listener", "listeners", "envoy.config.listener.v3.Listener"},
		{"bootstrap.cluster", "cluster", "clusters", "envoy.config.cluster.v3.Cluster"},
		{"bootstrap.secret", "secret", "secrets", "envoy.extensions.transport_sockets.tls.v3.Secret"},
	} {
		add(&protodocs.SugarDoc{
			ID:        br.id,
			Kind:      "flatten",
			Tier:      "A",
			Badge:     "Top-level promotion",
			ELLName:   br.kw,
			ELLForm:   fmt.Sprintf(`%s "<name>" { ... }`, br.kw),
			ProtoForm: fmt.Sprintf("Bootstrap.static_resources.%s[]", br.listField),
			Summary:   fmt.Sprintf("Promotes `%s.name` into the block label. In Bootstrap format, top-level `%s` blocks pack into [Bootstrap.static_resources](proto:envoy.config.bootstrap.v3.Bootstrap#static_resources).`%s` (in xDS Snapshot / standalone resource formats they remain top-level resources).", shortProtoLeaf(br.protoType), br.kw, br.listField),
			Path: []protodocs.SugarStep{
				{Field: "static_resources", Type: "envoy.config.bootstrap.v3.Bootstrap.StaticResources", Note: "in Bootstrap format"},
				{Field: br.listField + "[]", Type: br.protoType, Note: "label sets name", Target: true},
			},
		})
	}

	// =========================================================================
	// 4. Address / SocketAddress / Pipe / AdditionalAddress Flattening
	// =========================================================================
	add(&protodocs.SugarDoc{
		ID:      "addr.tcp_string",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens 2 levels",
		ELLName: "address",
		Summary: "Collapses a TCP [Address](proto:envoy.config.core.v3.Address).[socket_address](proto:envoy.config.core.v3.SocketAddress) (`address` + `port_value`) into a single `\"ip:port\"` string shorthand.",
		Path: []protodocs.SugarStep{
			{Field: "address", Type: "envoy.config.core.v3.Address"},
			{Field: "socket_address", Type: "envoy.config.core.v3.SocketAddress", Note: "protocol = TCP (default)", Target: true},
		},
		ExampleYAML: `address:
  socket_address:
    address: "0.0.0.0"
    port_value: 8443`,
		Fallback: "Falls back to block form `address { ip = ...; port = ...; protocol = UDP }` whenever `protocol != TCP` or `named_port` / `ipv4_compat` / `resolver_name` is set.",
	})

	add(&protodocs.SugarDoc{
		ID:      "addr.unix_string",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens 2 levels",
		ELLName: "address",
		Summary: "Collapses a Unix domain socket [Address](proto:envoy.config.core.v3.Address).[pipe](proto:envoy.config.core.v3.Pipe) (`path` with default `mode == 0`) into a `\"unix://...\"` string shorthand.",
		Path: []protodocs.SugarStep{
			{Field: "address", Type: "envoy.config.core.v3.Address"},
			{Field: "pipe", Type: "envoy.config.core.v3.Pipe", Note: "mode = 0 (default)", Target: true},
		},
		ExampleYAML: `address:
  pipe:
    path: /var/run/envoy.sock`,
		Fallback: "Falls back to `address { pipe { path = ...; mode = ... } }` when a non-zero `mode` is specified.",
	})

	add(&protodocs.SugarDoc{
		ID:      "addr.socket_block",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens socket_address",
		ELLName: "address",
		Summary: "Flattens [SocketAddress](proto:envoy.config.core.v3.SocketAddress) fields (`ip`, `port`, `protocol`, `ipv4_compat`, `resolver_name`, `named_port`) directly inside `address { ... }`, omitting the nested `socket_address` sub-block.",
		Path: []protodocs.SugarStep{
			{Field: "address", Type: "envoy.config.core.v3.Address"},
			{Field: "socket_address", Type: "envoy.config.core.v3.SocketAddress", Note: "fields hoisted into address {}", Target: true},
		},
		ExampleYAML: `address:
  socket_address:
    address: "0.0.0.0"
    port_value: 443
    protocol: UDP`,
	})

	add(&protodocs.SugarDoc{
		ID:      "addr.additional_string",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens 3 levels",
		ELLName: "additional_address",
		Summary: "Unwraps [Listener.additional_addresses](proto:envoy.config.listener.v3.Listener#additional_addresses) → [AdditionalAddress](proto:envoy.config.listener.v3.AdditionalAddress) → [Address](proto:envoy.config.core.v3.Address) → [SocketAddress](proto:envoy.config.core.v3.SocketAddress) into a single string attribute.",
		Path: []protodocs.SugarStep{
			{Field: "additional_addresses[]", Type: "envoy.config.listener.v3.AdditionalAddress"},
			{Field: "address", Type: "envoy.config.core.v3.Address"},
			{Field: "socket_address", Type: "envoy.config.core.v3.SocketAddress", Target: true},
		},
		ExampleYAML: `additional_addresses:
  - address:
      socket_address:
        address: "::"
        port_value: 8443`,
		Fallback: "Falls back to schema-native `additional_addresses = [...]` if any entry sets `socket_options` or carries unknown wire bytes.",
	})

	add(&protodocs.SugarDoc{
		ID:      "addr.additional_block",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens 2 levels",
		ELLName: "additional_address",
		Summary: "Drops the intermediate [AdditionalAddress](proto:envoy.config.listener.v3.AdditionalAddress) wrapper and flattens [SocketAddress](proto:envoy.config.core.v3.SocketAddress) fields directly inside `additional_address { ... }`.",
		Path: []protodocs.SugarStep{
			{Field: "additional_addresses[]", Type: "envoy.config.listener.v3.AdditionalAddress"},
			{Field: "address", Type: "envoy.config.core.v3.Address", Target: true},
			{Field: "socket_address", Type: "envoy.config.core.v3.SocketAddress"},
		},
	})

	for _, sa := range []struct {
		id, ell, protoField, summary string
	}{
		{"addr.ip", "ip", "address", "Hoists `SocketAddress.address` directly into `address {}` under the shorter key `ip` (compiler accepts both `ip` and `address`)."},
		{"addr.port", "port", "port_value", "Hoists `SocketAddress.port_value` directly into `address {}` under the shorter key `port` (compiler accepts both `port` and `port_value`)."},
		{"addr.protocol", "protocol", "protocol", "Hoists `SocketAddress.protocol` directly into `address {}`, removing the intermediate `socket_address` level."},
		{"addr.ipv4_compat", "ipv4_compat", "ipv4_compat", "Hoists `SocketAddress.ipv4_compat` directly into `address {}`, removing the intermediate `socket_address` level."},
		{"addr.resolver_name", "resolver_name", "resolver_name", "Hoists `SocketAddress.resolver_name` directly into `address {}`, removing the intermediate `socket_address` level."},
		{"addr.named_port", "named_port", "named_port", "Hoists `SocketAddress.named_port` directly into `address {}`, removing the intermediate `socket_address` level."},
	} {
		add(&protodocs.SugarDoc{
			ID:      sa.id,
			Kind:    "flatten",
			Tier:    "B",
			Badge:   "Flattens 2 levels",
			ELLName: sa.ell,
			Summary: sa.summary,
			Path: []protodocs.SugarStep{
				{Field: "address", Type: "envoy.config.core.v3.Address"},
				{Field: "socket_address", Type: "envoy.config.core.v3.SocketAddress"},
				{Field: sa.protoField, Type: "envoy.config.core.v3.SocketAddress", Target: true},
			},
			ExampleYAML: fmt.Sprintf("address:\n  socket_address:\n    %s: ...", sa.protoField),
		})
	}

	add(&protodocs.SugarDoc{
		ID:        "addr.envoy_internal",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Block alias",
		ELLName:   "envoy_internal",
		ELLForm:   "address { envoy_internal { ... } }",
		ProtoForm: "Address.envoy_internal_address",
		Summary:   "Short alias for `envoy_internal_address` inside `address {}`.",
	})

	// =========================================================================
	// 5. TLS 4-Level Flattening (Downstream & Upstream)
	// =========================================================================
	for _, tlsCtx := range []struct {
		prefix, parentField, parentType, ctxType, ctxShort, extraELL, extraField string
	}{
		{
			prefix:      "tls.downstream",
			parentField: "transport_socket",
			parentType:  "envoy.config.listener.v3.FilterChain",
			ctxType:     "envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext",
			ctxShort:    "DownstreamTlsContext",
			extraELL:    "require_client_certificate",
			extraField:  "require_client_certificate",
		},
		{
			prefix:      "tls.upstream",
			parentField: "transport_socket",
			parentType:  "envoy.config.cluster.v3.Cluster",
			ctxType:     "envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext",
			ctxShort:    "UpstreamTlsContext",
			extraELL:    "sni",
			extraField:  "sni",
		},
	} {
		add(&protodocs.SugarDoc{
			ID:      tlsCtx.prefix,
			Kind:    "flatten",
			Tier:    "C",
			Badge:   "Flattens 4 levels",
			ELLName: "tls",
			Summary: fmt.Sprintf("Collapses 4 protobuf layers ([TransportSocket](proto:envoy.config.core.v3.TransportSocket) → `typed_config` `Any` → [%s](proto:%s) → [CommonTlsContext](proto:envoy.extensions.transport_sockets.tls.v3.CommonTlsContext) → [TlsParameters](proto:envoy.extensions.transport_sockets.tls.v3.TlsParameters)) into one flat `tls {}` block.", tlsCtx.ctxShort, tlsCtx.ctxType),
			Path: []protodocs.SugarStep{
				{Field: tlsCtx.parentField, Type: "envoy.config.core.v3.TransportSocket", Note: `sets name = "envoy.transport_sockets.tls"`},
				{Field: "typed_config", Type: tlsCtx.ctxType, Note: "Any wrapper", Target: true},
				{Field: "common_tls_context", Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Note: "members hoisted into tls {}"},
				{Field: "tls_params", Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Note: "min_version / max_version / cipher_suites"},
			},
			Mappings: []protodocs.SugarMap{
				{ELL: "certificate {}", ProtoPath: "common_tls_context.tls_certificates[]", Type: "envoy.extensions.transport_sockets.tls.v3.TlsCertificate"},
				{ELL: "certificate_sds = sds(...)", ProtoPath: "common_tls_context.tls_certificate_sds_secret_configs[]", Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "tls_certificate_sds_secret_configs"},
				{ELL: "validation {}", ProtoPath: "common_tls_context.validation_context", Type: "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext"},
				{ELL: "validation_sds = sds(...)", ProtoPath: "common_tls_context.validation_context_sds_secret_config", Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "validation_context_sds_secret_config"},
				{ELL: "alpn_protocols", ProtoPath: "common_tls_context.alpn_protocols", Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "alpn_protocols"},
				{ELL: "min_version / max_version", ProtoPath: "common_tls_context.tls_params.tls_{minimum,maximum}_protocol_version", Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "tls_minimum_protocol_version"},
				{ELL: "cipher_suites", ProtoPath: "common_tls_context.tls_params.cipher_suites", Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "cipher_suites"},
				{ELL: tlsCtx.extraELL, ProtoPath: tlsCtx.extraField, Type: tlsCtx.ctxType, Field: tlsCtx.extraField},
			},
			ExampleELL: `tls {
  certificate { chain = file("/certs/api.crt") }
  alpn_protocols = ["h2", "http/1.1"]
  min_version    = TLSv1_2
}`,
			ExampleYAML: fmt.Sprintf(`transport_socket:
  name: envoy.transport_sockets.tls
  typed_config:
    "@type": type.googleapis.com/%s
    common_tls_context:
      alpn_protocols: ["h2", "http/1.1"]
      tls_params:
        tls_minimum_protocol_version: TLSv1_2
      tls_certificates:
        - certificate_chain: { filename: /certs/api.crt }`, tlsCtx.ctxType),
			Fallback: "Unmodeled `CommonTlsContext` / `TlsParameters` fields merge into a sibling `common_tls_context {}` block. If `TransportSocket`, `CommonTlsContext`, or `TlsParameters` carries unknown wire bytes, falls back to `transport_socket \"...\" typed ... {}`.",
		})

		// Outer TransportSocket.name override
		add(&protodocs.SugarDoc{
			ID:      tlsCtx.prefix + ".name",
			Kind:    "flatten",
			Tier:    "B",
			Badge:   "Outer wrapper field",
			ELLName: "name",
			Summary: "Overrides the outer [TransportSocket.name](proto:envoy.config.core.v3.TransportSocket#name) (defaults to `\"envoy.transport_sockets.tls\"` when omitted; compiler also accepts `socket_name`).",
			Path: []protodocs.SugarStep{
				{Field: "transport_socket", Type: "envoy.config.core.v3.TransportSocket"},
				{Field: "name", Type: "envoy.config.core.v3.TransportSocket", Target: true},
			},
		})

		// Hoisted CommonTlsContext fields (3 levels)
		for _, cf := range []struct {
			key, ell, field, summary string
		}{
			{"alpn_protocols", "alpn_protocols", "alpn_protocols", "Hoists `common_tls_context.alpn_protocols` directly into `tls {}`."},
			{"certificate_sds", "certificate_sds", "tls_certificate_sds_secret_configs", "Hoists `common_tls_context.tls_certificate_sds_secret_configs` directly into `tls {}` and unwraps a single-element list into a scalar `sds(...)` attribute."},
			{"validation_sds", "validation_sds", "validation_context_sds_secret_config", "Hoists `common_tls_context.validation_context_sds_secret_config` directly into `tls {}` under the shorter key `validation_sds`."},
		} {
			add(&protodocs.SugarDoc{
				ID:      tlsCtx.prefix + "." + cf.key,
				Kind:    "flatten",
				Tier:    "B",
				Badge:   "Flattens 3 levels",
				ELLName: cf.ell,
				Summary: cf.summary,
				Path: []protodocs.SugarStep{
					{Field: "transport_socket", Type: "envoy.config.core.v3.TransportSocket", Note: `name = "envoy.transport_sockets.tls"`},
					{Field: "typed_config", Type: tlsCtx.ctxType, Note: "Any"},
					{Field: "common_tls_context", Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext"},
					{Field: cf.field, Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Target: true},
				},
				ExampleYAML: fmt.Sprintf("common_tls_context:\n  %s: ...", cf.field),
			})
		}

		// Hoisted CommonTlsContext child blocks (3 levels)
		for _, cb := range []struct {
			key, ell, field, childType, summary string
		}{
			{"certificate", "certificate", "tls_certificates[]", "envoy.extensions.transport_sockets.tls.v3.TlsCertificate", "Hoists `common_tls_context.tls_certificates[]` directly inside `tls {}` as repeated `certificate {}` blocks."},
			{"validation", "validation", "validation_context", "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext", "Hoists `common_tls_context.validation_context` directly inside `tls {}` as `validation {}`."},
			{"combined_validation", "combined_validation_context", "combined_validation_context", "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext.CombinedCertificateValidationContext", "Hoists `common_tls_context.combined_validation_context` directly inside `tls {}`."},
		} {
			add(&protodocs.SugarDoc{
				ID:      tlsCtx.prefix + "." + cb.key,
				Kind:    "flatten",
				Tier:    "B",
				Badge:   "Flattens 3 levels",
				ELLName: cb.ell,
				Summary: cb.summary,
				Path: []protodocs.SugarStep{
					{Field: "transport_socket", Type: "envoy.config.core.v3.TransportSocket", Note: `name = "envoy.transport_sockets.tls"`},
					{Field: "typed_config", Type: tlsCtx.ctxType, Note: "Any"},
					{Field: "common_tls_context", Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext"},
					{Field: cb.field, Type: cb.childType, Target: true},
				},
			})
		}

		// Hoisted TlsParameters fields (4 levels)
		for _, tp := range []struct {
			key, ell, field, summary string
		}{
			{"min_version", "min_version", "tls_minimum_protocol_version", "Hoists `tls_minimum_protocol_version` out of `common_tls_context.tls_params` directly into `tls {}` under the shorter key `min_version`."},
			{"max_version", "max_version", "tls_maximum_protocol_version", "Hoists `tls_maximum_protocol_version` out of `common_tls_context.tls_params` directly into `tls {}` under the shorter key `max_version`."},
			{"cipher_suites", "cipher_suites", "cipher_suites", "Hoists `cipher_suites` out of `common_tls_context.tls_params` directly into `tls {}`."},
		} {
			add(&protodocs.SugarDoc{
				ID:      tlsCtx.prefix + "." + tp.key,
				Kind:    "flatten",
				Tier:    "B",
				Badge:   "Flattens 4 levels",
				ELLName: tp.ell,
				Summary: tp.summary,
				Path: []protodocs.SugarStep{
					{Field: "transport_socket", Type: "envoy.config.core.v3.TransportSocket", Note: `name = "envoy.transport_sockets.tls"`},
					{Field: "typed_config", Type: tlsCtx.ctxType, Note: "Any"},
					{Field: "common_tls_context", Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext"},
					{Field: "tls_params", Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters"},
					{Field: tp.field, Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Target: true},
				},
				ExampleYAML: fmt.Sprintf("common_tls_context:\n  tls_params:\n    %s: ...", tp.field),
			})
		}
	}

	add(&protodocs.SugarDoc{
		ID:        "cert.chain",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Field alias",
		ELLName:   "chain",
		ELLForm:   "chain = file(...)",
		ProtoForm: "TlsCertificate.certificate_chain",
		Summary:   "Short alias for `certificate_chain` inside `certificate {}` (compiler accepts both `chain` and `certificate_chain`).",
	})

	add(&protodocs.SugarDoc{
		ID:        "watched_directory.string",
		Kind:      "flatten",
		Tier:      "A",
		Badge:     "String shorthand",
		ELLName:   "watched_directory",
		ELLForm:   `watched_directory = "/etc/envoy/certs"`,
		ProtoForm: `WatchedDirectory { path: "/etc/envoy/certs" }`,
		Summary:   "Flattens [WatchedDirectory](proto:envoy.config.core.v3.WatchedDirectory) to a plain path string when `path` is the sole populated field.",
		Path: []protodocs.SugarStep{
			{Field: "watched_directory", Type: "envoy.config.core.v3.WatchedDirectory"},
			{Field: "path", Type: "envoy.config.core.v3.WatchedDirectory", Target: true},
		},
		Fallback: "Falls back to block form `watched_directory { path = \"...\" }` if residuals or unknown wire bytes exist.",
	})

	add(&protodocs.SugarDoc{
		ID:        "validation.match_san",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Block alias",
		ELLName:   "match_typed_subject_alt_name",
		ELLForm:   "match_typed_subject_alt_name { ... }",
		ProtoForm: "CertificateValidationContext.match_typed_subject_alt_names[]",
		Summary:   "Singular repeatable block form for `match_typed_subject_alt_names`.",
	})

	// =========================================================================
	// 6. Curated Tier-1 Extensions (Unwrapping Wrapper + Any)
	// =========================================================================
	for _, nf := range []tier1ExtMeta{
		{"http_connection_manager", "envoy.filters.network.http_connection_manager", "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager"},
		{"tcp_proxy", "envoy.filters.network.tcp_proxy", "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy"},
	} {
		add(&protodocs.SugarDoc{
			ID:      "net_filter." + nf.shortName,
			Kind:    "unwrap",
			Tier:    "B",
			Badge:   "Unwraps Any",
			ELLName: nf.shortName,
			Summary: fmt.Sprintf("Drops the outer [Filter](proto:envoy.config.listener.v3.Filter) wrapper (`name` + `typed_config` `Any`) and promotes [%s](proto:%s) directly inside `filter_chain {}`.", shortProtoLeaf(nf.protoType), nf.protoType),
			Path: []protodocs.SugarStep{
				{Field: "filters[]", Type: "envoy.config.listener.v3.Filter", Note: fmt.Sprintf(`sets name = %q`, nf.canonicalName)},
				{Field: "typed_config", Type: nf.protoType, Note: "Any wrapper", Target: true},
			},
			ExampleYAML: fmt.Sprintf("filters:\n  - name: %s\n    typed_config:\n      \"@type\": type.googleapis.com/%s\n      ...", nf.canonicalName, nf.protoType),
			Fallback:    "Non-canonical legacy filter names are preserved via explicit `filter_name = \"...\"` (`W4001`).",
		})
	}

	add(&protodocs.SugarDoc{
		ID:      "net_filter.filter_name",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Outer wrapper field",
		ELLName: "filter_name",
		Summary: "Overrides the outer [Filter.name](proto:envoy.config.listener.v3.Filter#name) when a non-canonical legacy filter name must be preserved.",
		Path: []protodocs.SugarStep{
			{Field: "filters[]", Type: "envoy.config.listener.v3.Filter"},
			{Field: "name", Type: "envoy.config.listener.v3.Filter", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:      "hcm.http_filters",
		Kind:    "synthetic",
		Tier:    "B",
		Badge:   "Filter chain block",
		Title:   "http_filters",
		ELLName: "http_filters",
		Summary: "Groups ordered [HttpFilter](proto:envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter) entries for [HttpConnectionManager.http_filters](proto:envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager#http_filters), accepting 11 Tier-1 short blocks (`router {}`, `cors {}`, etc.) alongside folded `filter \"...\" typed ... {}` entries.",
		Path: []protodocs.SugarStep{
			{Field: "http_filters[]", Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Target: true},
		},
	})

	for _, hf := range tier1HttpFilterMeta {
		add(&protodocs.SugarDoc{
			ID:      "http_filter." + hf.shortName,
			Kind:    "unwrap",
			Tier:    "B",
			Badge:   "Unwraps Any",
			ELLName: hf.shortName,
			Summary: fmt.Sprintf("Unwraps the [HttpFilter](proto:envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter) wrapper and automatically supplies canonical `name = %q` and `typed_config` `Any`.", hf.canonicalName),
			Path: []protodocs.SugarStep{
				{Field: "http_filters[]", Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Note: fmt.Sprintf(`sets name = %q`, hf.canonicalName)},
				{Field: "typed_config", Type: hf.protoType, Note: "Any wrapper", Target: true},
			},
			ExampleYAML: fmt.Sprintf("http_filters:\n  - name: %s\n    typed_config:\n      \"@type\": type.googleapis.com/%s", hf.canonicalName, hf.protoType),
			Fallback:    "Outer `is_optional`, `disabled`, and non-canonical `filter_name` may be set directly inside this block. Falls back to `filter \"...\" { typed ... {} }` if outer `HttpFilter` carries unknown wire fields or ECDS `config_discovery`.",
		})
	}

	for _, of := range []struct {
		id, ell, field, summary string
	}{
		{"http_filter.outer_name", "filter_name", "name", "Overrides the outer [HttpFilter.name](proto:envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter#name) when preserving a non-canonical filter name."},
		{"http_filter.outer_is_optional", "is_optional", "is_optional", "Hoisted from the outer [HttpFilter](proto:envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter) wrapper directly into the Tier-1 HTTP filter block."},
		{"http_filter.outer_disabled", "disabled", "disabled", "Hoisted from the outer [HttpFilter](proto:envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter) wrapper directly into the Tier-1 HTTP filter block."},
	} {
		add(&protodocs.SugarDoc{
			ID:      of.id,
			Kind:    "flatten",
			Tier:    "B",
			Badge:   "Outer wrapper field",
			ELLName: of.ell,
			Summary: of.summary,
			Path: []protodocs.SugarStep{
				{Field: "http_filters[]", Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter"},
				{Field: of.field, Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Target: true},
			},
		})
	}

	for _, lf := range tier1ListenerFilterMeta {
		add(&protodocs.SugarDoc{
			ID:      "listener_filter." + lf.shortName,
			Kind:    "unwrap",
			Tier:    "B",
			Badge:   "Unwraps Any",
			ELLName: fmt.Sprintf(`listener_filter %q`, lf.shortName),
			Summary: fmt.Sprintf("Expands short label `%q` into a [ListenerFilter](proto:envoy.config.listener.v3.ListenerFilter) with canonical `name = %q` and `typed_config` `Any` packing [%s](proto:%s).", lf.shortName, lf.canonicalName, shortProtoLeaf(lf.protoType), lf.protoType),
			Path: []protodocs.SugarStep{
				{Field: "listener_filters[]", Type: "envoy.config.listener.v3.ListenerFilter", Note: fmt.Sprintf(`sets name = %q`, lf.canonicalName)},
				{Field: "typed_config", Type: lf.protoType, Note: "Any wrapper", Target: true},
			},
			ExampleYAML: fmt.Sprintf("listener_filters:\n  - name: %s\n    typed_config:\n      \"@type\": type.googleapis.com/%s", lf.canonicalName, lf.protoType),
			Fallback:    "Non-canonical names preserve via `filter_name = \"...\"`. Filters without `typed_config` or with ECDS `config_discovery` use generic `listener_filter` form.",
		})
	}

	add(&protodocs.SugarDoc{
		ID:      "listener_filter.outer_name",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Outer wrapper field",
		ELLName: "filter_name",
		Summary: "Overrides the outer [ListenerFilter.name](proto:envoy.config.listener.v3.ListenerFilter#name) when preserving a non-canonical listener filter name.",
		Path: []protodocs.SugarStep{
			{Field: "listener_filters[]", Type: "envoy.config.listener.v3.ListenerFilter"},
			{Field: "name", Type: "envoy.config.listener.v3.ListenerFilter", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:      "listener_filter.outer_disabled",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Outer wrapper field",
		ELLName: "filter_disabled",
		Summary: "Hoisted from the outer [ListenerFilter](proto:envoy.config.listener.v3.ListenerFilter) wrapper directly into the short-named `listener_filter` block.",
		Path: []protodocs.SugarStep{
			{Field: "listener_filters[]", Type: "envoy.config.listener.v3.ListenerFilter"},
			{Field: "filter_disabled", Type: "envoy.config.listener.v3.ListenerFilter", Target: true},
		},
	})

	for _, al := range tier1AccessLogMeta {
		add(&protodocs.SugarDoc{
			ID:      "access_log." + al.shortName,
			Kind:    "unwrap",
			Tier:    "B",
			Badge:   "Unwraps Any",
			ELLName: fmt.Sprintf(`access_log %q`, al.shortName),
			Summary: fmt.Sprintf("Expands short label `%q` into an [AccessLog](proto:envoy.config.accesslog.v3.AccessLog) with canonical `name = %q` and `typed_config` `Any` packing [%s](proto:%s).", al.shortName, al.canonicalName, shortProtoLeaf(al.protoType), al.protoType),
			Path: []protodocs.SugarStep{
				{Field: "access_log[]", Type: "envoy.config.accesslog.v3.AccessLog", Note: fmt.Sprintf(`sets name = %q`, al.canonicalName)},
				{Field: "typed_config", Type: al.protoType, Note: "Any wrapper", Target: true},
			},
			ExampleYAML: fmt.Sprintf("access_log:\n  - name: %s\n    typed_config:\n      \"@type\": type.googleapis.com/%s\n      ...", al.canonicalName, al.protoType),
			Fallback:    "Outer `filter {}` and non-canonical `name`/`filter_name` are hoisted inside this block. Legacy deprecated `format`/`json_format` fields fall back to folded `access_log \"...\" typed ... {}`.",
		})
	}

	add(&protodocs.SugarDoc{
		ID:      "access_log.outer_name",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Outer wrapper field",
		ELLName: "name",
		Summary: "Overrides the outer [AccessLog.name](proto:envoy.config.accesslog.v3.AccessLog#name) (compiler accepts `name` or `filter_name`).",
		Path: []protodocs.SugarStep{
			{Field: "access_log[]", Type: "envoy.config.accesslog.v3.AccessLog"},
			{Field: "name", Type: "envoy.config.accesslog.v3.AccessLog", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:      "access_log.outer_filter",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Outer wrapper field",
		ELLName: "filter",
		Summary: "Hoisted from the outer [AccessLog](proto:envoy.config.accesslog.v3.AccessLog) wrapper directly into the Tier-1 `access_log` block.",
		Path: []protodocs.SugarStep{
			{Field: "access_log[]", Type: "envoy.config.accesslog.v3.AccessLog"},
			{Field: "filter", Type: "envoy.config.accesslog.v3.AccessLog", Target: true},
		},
	})

	// =========================================================================
	// 7. Endpoints & Localities (3-Level Flatten)
	// =========================================================================
	add(&protodocs.SugarDoc{
		ID:      "endpoints.inline",
		Kind:    "flatten",
		Tier:    "C",
		Badge:   "Flattens 3 levels",
		ELLName: "endpoints",
		Summary: "Renames [Cluster.load_assignment](proto:envoy.config.cluster.v3.Cluster#load_assignment) to `endpoints {}`, inherits `cluster_name` from the enclosing `cluster`, and flattens `Locality` and `Endpoint.address` inside child blocks.",
		Path: []protodocs.SugarStep{
			{Field: "load_assignment", Type: "envoy.config.endpoint.v3.ClusterLoadAssignment", Note: "inherits cluster_name", Target: true},
			{Field: "endpoints[]", Type: "envoy.config.endpoint.v3.LocalityLbEndpoints", Note: "locality {} (hoists region/zone/sub_zone)"},
			{Field: "lb_endpoints[]", Type: "envoy.config.endpoint.v3.LbEndpoint", Note: `endpoint "<ip>:<port>" {}`},
		},
		Mappings: []protodocs.SugarMap{
			{ELL: "locality { region, zone, sub_zone }", ProtoPath: "endpoints[].locality.{region, zone, sub_zone}", Type: "envoy.config.core.v3.Locality"},
			{ELL: `endpoint "10.0.1.10:8080" {}`, ProtoPath: "lb_endpoints[].endpoint.address.socket_address", Type: "envoy.config.endpoint.v3.LbEndpoint"},
			{ELL: "hostname", ProtoPath: "lb_endpoints[].endpoint.hostname", Type: "envoy.config.endpoint.v3.Endpoint", Field: "hostname"},
			{ELL: "weight", ProtoPath: "lb_endpoints[].load_balancing_weight", Type: "envoy.config.endpoint.v3.LbEndpoint", Field: "load_balancing_weight"},
		},
		ExampleELL: `endpoints {
  locality {
    region = "us-west-2"
    endpoint "10.0.1.10:8080" { weight = 2 }
  }
}`,
		ExampleYAML: `load_assignment:
  cluster_name: backend_api
  endpoints:
    - locality: { region: us-west-2 }
      lb_endpoints:
        - endpoint:
            address:
              socket_address: { address: "10.0.1.10", port_value: 8080 }
          load_balancing_weight: 2`,
	})

	add(&protodocs.SugarDoc{
		ID:      "endpoints.locality",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens 2 levels",
		ELLName: "locality",
		Summary: "Merges [LocalityLbEndpoints](proto:envoy.config.endpoint.v3.LocalityLbEndpoints) and its inner [core.Locality](proto:envoy.config.core.v3.Locality) (`region`, `zone`, `sub_zone`) into one `locality {}` block, removing redundant `locality.locality` nesting.",
		Path: []protodocs.SugarStep{
			{Field: "endpoints[]", Type: "envoy.config.endpoint.v3.LocalityLbEndpoints", Target: true},
			{Field: "locality", Type: "envoy.config.core.v3.Locality", Note: "region / zone / sub_zone hoisted"},
		},
		ExampleYAML: `endpoints:
  - locality:
      region: us-west-2
      zone: us-west-2a
    lb_endpoints: [...]`,
	})

	for _, lf := range []string{"region", "zone", "sub_zone"} {
		add(&protodocs.SugarDoc{
			ID:      "locality." + lf,
			Kind:    "flatten",
			Tier:    "B",
			Badge:   "Flattens 2 levels",
			ELLName: lf,
			Summary: fmt.Sprintf("Hoists `core.Locality.%s` directly into `locality {}`, removing nested `locality: { %s: ... }` boilerplate.", lf, lf),
			Path: []protodocs.SugarStep{
				{Field: "endpoints[]", Type: "envoy.config.endpoint.v3.LocalityLbEndpoints"},
				{Field: "locality", Type: "envoy.config.core.v3.Locality"},
				{Field: lf, Type: "envoy.config.core.v3.Locality", Target: true},
			},
			ExampleYAML: fmt.Sprintf("endpoints:\n  - locality:\n      %s: ...", lf),
		})
	}

	add(&protodocs.SugarDoc{
		ID:        "locality.weight",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Field alias",
		ELLName:   "weight",
		ELLForm:   "weight = 10",
		ProtoForm: "LocalityLbEndpoints.load_balancing_weight",
		Summary:   "Short alias for `load_balancing_weight` inside `locality {}` (compiler accepts both).",
	})

	add(&protodocs.SugarDoc{
		ID:      "endpoints.endpoint",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens 3 levels",
		ELLName: "endpoint",
		Summary: "Collapses [LbEndpoint](proto:envoy.config.endpoint.v3.LbEndpoint) → [Endpoint](proto:envoy.config.endpoint.v3.Endpoint) → [Address](proto:envoy.config.core.v3.Address) → [SocketAddress](proto:envoy.config.core.v3.SocketAddress): promotes the TCP/Unix address into the block label and hoists `hostname` and `weight` directly inside.",
		Path: []protodocs.SugarStep{
			{Field: "lb_endpoints[]", Type: "envoy.config.endpoint.v3.LbEndpoint", Target: true},
			{Field: "endpoint", Type: "envoy.config.endpoint.v3.Endpoint", Note: "hostname & address hoisted"},
			{Field: "address", Type: "envoy.config.core.v3.Address", Note: `block label "ip:port"`},
			{Field: "socket_address", Type: "envoy.config.core.v3.SocketAddress"},
		},
		ExampleYAML: `lb_endpoints:
  - endpoint:
      address:
        socket_address:
          address: "10.0.1.10"
          port_value: 8080`,
		Fallback: "Extra fields on `Endpoint` (e.g. `health_check_config`) attach as a nested `endpoint {}` sibling block; non-shorthand addresses emit an explicit `address {}` child block.",
	})

	add(&protodocs.SugarDoc{
		ID:      "endpoint.hostname",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens 2 levels",
		ELLName: "hostname",
		Summary: "Hoists `Endpoint.hostname` directly into `endpoint {}`, dropping the intermediate `endpoint` wrapper.",
		Path: []protodocs.SugarStep{
			{Field: "lb_endpoints[]", Type: "envoy.config.endpoint.v3.LbEndpoint"},
			{Field: "endpoint", Type: "envoy.config.endpoint.v3.Endpoint"},
			{Field: "hostname", Type: "envoy.config.endpoint.v3.Endpoint", Target: true},
		},
		ExampleYAML: `endpoint:
  hostname: api-1.internal`,
	})

	add(&protodocs.SugarDoc{
		ID:      "endpoint.address",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens 2 levels",
		ELLName: "address",
		Summary: "Hoists `Endpoint.address` directly into `endpoint {}` (dropping the intermediate `endpoint` wrapper).",
		Path: []protodocs.SugarStep{
			{Field: "lb_endpoints[]", Type: "envoy.config.endpoint.v3.LbEndpoint"},
			{Field: "endpoint", Type: "envoy.config.endpoint.v3.Endpoint"},
			{Field: "address", Type: "envoy.config.core.v3.Address", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:        "endpoint.weight",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Field alias",
		ELLName:   "weight",
		ELLForm:   "weight = 2",
		ProtoForm: "LbEndpoint.load_balancing_weight",
		Summary:   "Short alias for `load_balancing_weight` inside `endpoint {}` (compiler accepts both).",
	})

	// =========================================================================
	// 8. FilterChain Match, Routes, Match, Weighted Clusters, Upgrades
	// =========================================================================
	add(&protodocs.SugarDoc{
		ID:        "filter_chain.match",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Block alias",
		ELLName:   "match",
		ELLForm:   "filter_chain { match { ... } }",
		ProtoForm: "FilterChain.filter_chain_match",
		Summary:   "Short alias for `filter_chain_match` inside `filter_chain {}`.",
	})

	add(&protodocs.SugarDoc{
		ID:        "filter_chain.prefix_range",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Repeatable block",
		ELLName:   "prefix_range",
		ELLForm:   "prefix_range { address_prefix = ...; prefix_len = ... }",
		ProtoForm: "FilterChainMatch.prefix_ranges[]",
		Summary:   "Singular repeatable block form for `prefix_ranges` ([CidrRange](proto:envoy.config.core.v3.CidrRange)).",
	})

	add(&protodocs.SugarDoc{
		ID:        "filter_chain.source_prefix_range",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Repeatable block",
		ELLName:   "source_prefix_range",
		ELLForm:   "source_prefix_range { address_prefix = ...; prefix_len = ... }",
		ProtoForm: "FilterChainMatch.source_prefix_ranges[]",
		Summary:   "Singular repeatable block form for `source_prefix_ranges` ([CidrRange](proto:envoy.config.core.v3.CidrRange)).",
	})

	add(&protodocs.SugarDoc{
		ID:        "route.forward",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Block alias",
		ELLName:   "forward",
		ELLForm:   "route { forward { ... } }",
		ProtoForm: "Route.route (RouteAction)",
		Summary:   "Renames `Route.route` to `forward` to avoid awkward `route { route { ... } }` nesting.",
	})

	add(&protodocs.SugarDoc{
		ID:        "match.exact",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Field alias",
		ELLName:   "exact",
		ELLForm:   `exact = "/healthz"`,
		ProtoForm: "RouteMatch.path",
		Summary:   "Clarifies exact path match alongside `prefix`; compiler accepts both `exact` and `path`.",
	})

	add(&protodocs.SugarDoc{
		ID:      "match.regex",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens RegexMatcher",
		ELLName: "regex",
		Summary: "Flattens `RouteMatch.safe_regex.regex` ([RegexMatcher](proto:envoy.type.matcher.v3.RegexMatcher)) into a single string attribute (compiler accepts both `regex` and `safe_regex`).",
		Path: []protodocs.SugarStep{
			{Field: "safe_regex", Type: "envoy.type.matcher.v3.RegexMatcher"},
			{Field: "regex", Type: "envoy.type.matcher.v3.RegexMatcher", Target: true},
		},
		ExampleYAML: `safe_regex:
  regex: "^/v[0-9]+/items$"`,
		Fallback: "Falls back to `raw { safe_regex = { ... } }` when `google_re2` engine options or unknown wire bytes are set.",
	})

	add(&protodocs.SugarDoc{
		ID:        "match.header",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Label promotion",
		ELLName:   "header",
		ELLForm:   `header "x-env" { exact_match = "prod" }`,
		ProtoForm: "RouteMatch.headers[] (HeaderMatcher)",
		Summary:   "Singular repeatable block for `RouteMatch.headers` with optional `name` promotion into the block label.",
	})

	add(&protodocs.SugarDoc{
		ID:        "match.query_param",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Label promotion",
		ELLName:   "query_parameter",
		ELLForm:   `query_parameter "v" { ... }`,
		ProtoForm: "RouteMatch.query_parameters[] (QueryParameterMatcher)",
		Summary:   "Singular repeatable block for `RouteMatch.query_parameters` (compiler alias: `query_param`), with optional `name` label promotion.",
	})

	add(&protodocs.SugarDoc{
		ID:        "route.host_rewrite",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Field alias",
		ELLName:   "host_rewrite",
		ELLForm:   `host_rewrite = "api.internal"`,
		ProtoForm: "RouteAction.host_rewrite_literal",
		Summary:   "Short alias for `host_rewrite_literal` inside `forward {}`.",
	})

	add(&protodocs.SugarDoc{
		ID:      "route.weighted_clusters",
		Kind:    "flatten",
		Tier:    "C",
		Badge:   "Flattens clusters[]",
		ELLName: "weighted_clusters",
		Summary: "Drops the intermediate `clusters` list inside [WeightedCluster](proto:envoy.config.route.v3.WeightedCluster) and promotes each cluster's `name` into a `cluster \"<name>\" { weight = ... }` block label.",
		Path: []protodocs.SugarStep{
			{Field: "weighted_clusters", Type: "envoy.config.route.v3.WeightedCluster", Target: true},
			{Field: "clusters[]", Type: "envoy.config.route.v3.WeightedCluster.ClusterWeight", Note: `cluster "<name>" { weight = N }`},
		},
		ExampleELL: `weighted_clusters {
  cluster "api_v1" { weight = 90 }
  cluster "api_v2" { weight = 10 }
}`,
		ExampleYAML: `weighted_clusters:
  clusters:
    - name: api_v1
      weight: 90
    - name: api_v2
      weight: 10`,
		Fallback: "Falls back to `raw { weighted_clusters = { ... } }` when outer fields like `total_weight`, `runtime_key_prefix`, or `header_name` are set.",
	})

	add(&protodocs.SugarDoc{
		ID:        "route.weighted_cluster_item",
		Kind:      "flatten",
		Tier:      "A",
		Badge:     "Label promotion",
		ELLName:   "cluster",
		ELLForm:   `cluster "api_v1" { weight = 90 }`,
		ProtoForm: "WeightedCluster.clusters[] { name, weight }",
		Summary:   "Promotes `ClusterWeight.name` into the block label and drops the intermediate `clusters` list wrapper.",
	})

	add(&protodocs.SugarDoc{
		ID:      "tcp_proxy.weighted_clusters",
		Kind:    "flatten",
		Tier:    "C",
		Badge:   "Flattens clusters[]",
		ELLName: "weighted_clusters",
		Summary: "Drops the intermediate `clusters` list inside [TcpProxy.WeightedCluster](proto:envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster) and promotes each cluster's `name` into a `cluster \"<name>\" { weight = ... }` block label.",
		Path: []protodocs.SugarStep{
			{Field: "weighted_clusters", Type: "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster", Target: true},
			{Field: "clusters[]", Type: "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster.ClusterWeight", Note: `cluster "<name>" { weight = N }`},
		},
	})

	add(&protodocs.SugarDoc{
		ID:        "tcp_proxy.weighted_cluster_item",
		Kind:      "flatten",
		Tier:      "A",
		Badge:     "Label promotion",
		ELLName:   "cluster",
		ELLForm:   `cluster "tcp_v1" { weight = 50 }`,
		ProtoForm: "TcpProxy.WeightedCluster.clusters[] { name, weight }",
		Summary:   "Promotes `ClusterWeight.name` into the block label and drops the intermediate `clusters` list wrapper.",
	})

	add(&protodocs.SugarDoc{
		ID:        "route.upgrade_config",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Label promotion",
		ELLName:   "upgrade_config",
		ELLForm:   `upgrade_config "websocket" { enabled = true }`,
		ProtoForm: "upgrade_configs[] { upgrade_type, ... }",
		Summary:   "Singular repeatable block promoting `upgrade_type` into the block label.",
	})

	add(&protodocs.SugarDoc{
		ID:        "direct_response.body_string",
		Kind:      "shorthand",
		Tier:      "A",
		Badge:     "String → DataSource",
		ELLName:   "body",
		ELLForm:   `body = "ok\n"`,
		ProtoForm: `DataSource { inline_string: "ok\n" }`,
		Summary:   "Bare string shorthand (accepted exclusively on `direct_response.body`) wraps directly into [DataSource.inline_string](proto:envoy.config.core.v3.DataSource#inline_string).",
	})

	// =========================================================================
	// 9. Header Mutations (Synthetic Grouping & Shorthand Blocks)
	// =========================================================================
	for _, hm := range []struct {
		id, title, addField, remField string
	}{
		{"headers.request", "request_headers", "request_headers_to_add", "request_headers_to_remove"},
		{"headers.response", "response_headers", "response_headers_to_add", "response_headers_to_remove"},
	} {
		add(&protodocs.SugarDoc{
			ID:      hm.id,
			Kind:    "synthetic",
			Tier:    "C",
			Badge:   "Unifies 2 fields · 3 levels",
			Title:   hm.title,
			ELLName: hm.title,
			Summary: fmt.Sprintf("Synthetic ELL block unifying Envoy's split `%s` ([HeaderValueOption](proto:envoy.config.core.v3.HeaderValueOption).`header.{key, value}` + `append_action`) and `%s` into one block.", hm.addField, hm.remField),
			Path: []protodocs.SugarStep{
				{Field: hm.addField + "[]", Type: "envoy.config.core.v3.HeaderValueOption", Note: "add {} → APPEND · set {} → OVERWRITE"},
				{Field: "header", Type: "envoy.config.core.v3.HeaderValue", Note: "{ key, value } flattened"},
				{Field: hm.remField + "[]", Note: "remove = [...]"},
			},
			Mappings: []protodocs.SugarMap{
				{ELL: `add { "k" = "v" }`, ProtoPath: hm.addField + "[] (APPEND_IF_EXISTS_OR_ADD)", Type: "envoy.config.core.v3.HeaderValueOption"},
				{ELL: `set { "k" = "v" }`, ProtoPath: hm.addField + "[] (OVERWRITE_IF_EXISTS_OR_ADD)", Type: "envoy.config.core.v3.HeaderValueOption"},
				{ELL: `header "k" { value = "v" }`, ProtoPath: hm.addField + "[] (per-header options)", Type: "envoy.config.core.v3.HeaderValueOption"},
				{ELL: `remove = ["k"]`, ProtoPath: hm.remField + "[]"},
			},
			ExampleELL: fmt.Sprintf(`%s {
  set { "x-gateway" = "ell" }
  remove = ["x-internal-debug"]
}`, hm.title),
			ExampleYAML: fmt.Sprintf(`%s:
  - header:
      key: x-gateway
      value: ell
    append_action: OVERWRITE_IF_EXISTS_OR_ADD
%s:
  - x-internal-debug`, hm.addField, hm.remField),
			Fallback: "Shorthand `add {}` / `set {}` is emitted only when keys are unique and all entries share one append action with no extra flags; otherwise each header emits an explicit `header \"<key>\" { ... }` block.",
		})
	}

	add(&protodocs.SugarDoc{
		ID:      "headers.tunneling",
		Kind:    "flatten",
		Tier:    "C",
		Badge:   "Flattens HeaderValueOption",
		Title:   "headers_to_add",
		ELLName: "headers_to_add",
		Summary: "Flattens `TcpProxy.TunnelingConfig.headers_to_add` ([HeaderValueOption](proto:envoy.config.core.v3.HeaderValueOption).`header.{key, value}`) into `add {}`, `set {}`, or `header \"<key>\" { value = \"...\" }` blocks.",
		Path: []protodocs.SugarStep{
			{Field: "headers_to_add[]", Type: "envoy.config.core.v3.HeaderValueOption", Target: true},
			{Field: "header", Type: "envoy.config.core.v3.HeaderValue", Note: "{ key, value } flattened"},
		},
	})

	add(&protodocs.SugarDoc{
		ID:      "headers.add",
		Kind:    "synthetic",
		Tier:    "B",
		Badge:   "Header shorthand · APPEND",
		Title:   "add",
		ELLName: "add",
		Summary: "Shorthand map of `\"<key>\" = \"<value>\"` entries that each expand to a [HeaderValueOption](proto:envoy.config.core.v3.HeaderValueOption) with `append_action = APPEND_IF_EXISTS_OR_ADD`.",
		Path: []protodocs.SugarStep{
			{Field: "*_headers_to_add[]", Type: "envoy.config.core.v3.HeaderValueOption", Note: "sets append_action = APPEND_IF_EXISTS_OR_ADD"},
			{Field: "header", Type: "envoy.config.core.v3.HeaderValue", Note: "{ key, value }", Target: true},
		},
		ExampleYAML: `- header:
    key: x-gateway
    value: ell
  append_action: APPEND_IF_EXISTS_OR_ADD`,
	})

	add(&protodocs.SugarDoc{
		ID:      "headers.set",
		Kind:    "synthetic",
		Tier:    "B",
		Badge:   "Header shorthand · OVERWRITE",
		Title:   "set",
		ELLName: "set",
		Summary: "Shorthand map of `\"<key>\" = \"<value>\"` entries that each expand to a [HeaderValueOption](proto:envoy.config.core.v3.HeaderValueOption) with `append_action = OVERWRITE_IF_EXISTS_OR_ADD`.",
		Path: []protodocs.SugarStep{
			{Field: "*_headers_to_add[]", Type: "envoy.config.core.v3.HeaderValueOption", Note: "sets append_action = OVERWRITE_IF_EXISTS_OR_ADD"},
			{Field: "header", Type: "envoy.config.core.v3.HeaderValue", Note: "{ key, value }", Target: true},
		},
		ExampleYAML: `- header:
    key: x-gateway
    value: ell
  append_action: OVERWRITE_IF_EXISTS_OR_ADD`,
	})

	add(&protodocs.SugarDoc{
		ID:      "headers.header",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens HeaderValue",
		ELLName: "header",
		Summary: "Flattens `HeaderValueOption.header.key` into the block label and `header.value` to a direct `value = \"...\"` attribute while preserving per-header flags (`append_action`, `keep_empty_value`).",
		Path: []protodocs.SugarStep{
			{Field: "*_headers_to_add[]", Type: "envoy.config.core.v3.HeaderValueOption", Target: true},
			{Field: "header", Type: "envoy.config.core.v3.HeaderValue", Note: "label = key; value = value"},
		},
		ExampleYAML: `- header:
    key: x-custom
    value: val
  append_action: OVERWRITE_IF_EXISTS_OR_ADD`,
	})

	add(&protodocs.SugarDoc{
		ID:      "headers.header_value",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens 2 levels",
		ELLName: "value",
		Summary: "Hoists `HeaderValueOption.header.value` directly inside `header \"<key>\" { ... }`.",
		Path: []protodocs.SugarStep{
			{Field: "HeaderValueOption", Type: "envoy.config.core.v3.HeaderValueOption"},
			{Field: "header", Type: "envoy.config.core.v3.HeaderValue"},
			{Field: "value", Type: "envoy.config.core.v3.HeaderValue", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:        "headers.remove",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Unified field",
		ELLName:   "remove",
		ELLForm:   `remove = ["x-debug"]`,
		ProtoForm: "*_headers_to_remove[]",
		Summary:   "Short attribute inside `request_headers {}` / `response_headers {}` mapping to `request_headers_to_remove` or `response_headers_to_remove`.",
	})

	// =========================================================================
	// 10. RetryPolicy & Metadata
	// =========================================================================
	add(&protodocs.SugarDoc{
		ID:        "retry.retry_on_list",
		Kind:      "shorthand",
		Tier:      "A",
		Badge:     "CSV ↔ list",
		ELLName:   "retry_on",
		ELLForm:   `retry_on = ["5xx", "reset"]`,
		ProtoForm: `RetryPolicy.retry_on: "5xx,reset"`,
		Summary:   "Splits Envoy's comma-separated `retry_on` string into an ELL string list and rejoins with `,` on compile.",
		Fallback:  "Non-canonical strings with extra whitespace or empty segments stay as literal strings for lossless round-tripping.",
	})

	add(&protodocs.SugarDoc{
		ID:      "metadata.flattened",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens filter_metadata",
		ELLName: "metadata",
		Summary: "Unwraps [Metadata.filter_metadata](proto:envoy.config.core.v3.Metadata#filter_metadata) (`map<string, Struct>`) directly into `metadata = { \"envoy.lb\" = { ... } }`.",
		Path: []protodocs.SugarStep{
			{Field: "metadata", Type: "envoy.config.core.v3.Metadata"},
			{Field: "filter_metadata", Type: "envoy.config.core.v3.Metadata", Target: true},
		},
		ExampleYAML: `metadata:
  filter_metadata:
    envoy.lb:
      canary: true`,
		Fallback: "Applies only when `filter_metadata` is non-empty and neither `typed_filter_metadata` nor unknown wire bytes are present; otherwise falls back to `raw { metadata = { ... } }`.",
	})

	// =========================================================================
	// 11. Cluster & Listener Sub-Structures
	// =========================================================================
	add(&protodocs.SugarDoc{
		ID:        "listener.buffer_limit",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Field alias",
		ELLName:   "per_connection_buffer_limit",
		ELLForm:   "per_connection_buffer_limit = 64KiB",
		ProtoForm: "Listener.per_connection_buffer_limit_bytes",
		Summary:   "Drops the redundant `_bytes` suffix (compiler accepts both) and accepts IEC/SI byte-size literals (`64KiB` → `UInt32Value{ value: 65536 }`).",
	})

	add(&protodocs.SugarDoc{
		ID:        "cluster.buffer_limit",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Field alias",
		ELLName:   "per_connection_buffer_limit",
		ELLForm:   "per_connection_buffer_limit = 64KiB",
		ProtoForm: "Cluster.per_connection_buffer_limit_bytes",
		Summary:   "Drops the redundant `_bytes` suffix (compiler accepts both) and accepts IEC/SI byte-size literals (`64KiB` → `UInt32Value{ value: 65536 }`).",
	})

	add(&protodocs.SugarDoc{
		ID:      "cluster.circuit_breakers",
		Kind:    "flatten",
		Tier:    "C",
		Badge:   "Priority blocks",
		ELLName: "circuit_breakers",
		Summary: "Drops the intermediate `thresholds` list inside [CircuitBreakers](proto:envoy.config.cluster.v3.CircuitBreakers) and promotes `priority` (`DEFAULT` / `HIGH`) into named child blocks `default {}` and `high {}`.",
		Path: []protodocs.SugarStep{
			{Field: "circuit_breakers", Type: "envoy.config.cluster.v3.CircuitBreakers", Target: true},
			{Field: "thresholds[]", Type: "envoy.config.cluster.v3.CircuitBreakers.Thresholds", Note: "default {} / high {}"},
		},
		Mappings: []protodocs.SugarMap{
			{ELL: "default { ... }", ProtoPath: "thresholds[] (priority: DEFAULT)", Type: "envoy.config.cluster.v3.CircuitBreakers.Thresholds"},
			{ELL: "high { ... }", ProtoPath: "thresholds[] (priority: HIGH)", Type: "envoy.config.cluster.v3.CircuitBreakers.Thresholds"},
			{ELL: "threshold { priority = enum(N) }", ProtoPath: "thresholds[] (custom/open enum priority)", Type: "envoy.config.cluster.v3.CircuitBreakers.Thresholds"},
		},
		ExampleELL: `circuit_breakers {
  default { max_connections = 1024 }
  high { max_retries = 10 }
}`,
		ExampleYAML: `circuit_breakers:
  thresholds:
    - priority: DEFAULT
      max_connections: 1024
    - priority: HIGH
      max_retries: 10`,
	})

	for _, pr := range []struct {
		id, ell, prio string
	}{
		{"cb.default", "default", "DEFAULT"},
		{"cb.high", "high", "HIGH"},
	} {
		add(&protodocs.SugarDoc{
			ID:      pr.id,
			Kind:    "flatten",
			Tier:    "B",
			Badge:   "Priority block",
			ELLName: pr.ell,
			Summary: fmt.Sprintf("Eliminates the `thresholds` list wrapper and automatically sets `priority = %s` on [CircuitBreakers.Thresholds](proto:envoy.config.cluster.v3.CircuitBreakers.Thresholds).", pr.prio),
			Path: []protodocs.SugarStep{
				{Field: "circuit_breakers", Type: "envoy.config.cluster.v3.CircuitBreakers"},
				{Field: "thresholds[]", Type: "envoy.config.cluster.v3.CircuitBreakers.Thresholds", Note: "sets priority = " + pr.prio, Target: true},
			},
			ExampleYAML: fmt.Sprintf("circuit_breakers:\n  thresholds:\n    - priority: %s\n      ...", pr.prio),
		})
	}

	add(&protodocs.SugarDoc{
		ID:      "cb.threshold",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Thresholds entry",
		ELLName: "threshold",
		Summary: "Singular repeatable block for an entry in `CircuitBreakers.thresholds[]` (used when `priority` is a custom/open enum value).",
		Path: []protodocs.SugarStep{
			{Field: "circuit_breakers", Type: "envoy.config.cluster.v3.CircuitBreakers"},
			{Field: "thresholds[]", Type: "envoy.config.cluster.v3.CircuitBreakers.Thresholds", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:      "cluster.upstream_protocol_options",
		Kind:    "unwrap",
		Tier:    "B",
		Badge:   "Unwraps map + Any",
		ELLName: "upstream_protocol_options",
		Summary: "Drops both the `typed_extension_protocol_options` map key (`\"envoy.extensions.upstreams.http.v3.HttpProtocolOptions\"`) and the `google.protobuf.Any` wrapper when it is the sole entry.",
		Path: []protodocs.SugarStep{
			{Field: "typed_extension_protocol_options", Type: "envoy.config.cluster.v3.Cluster", Note: `key = "envoy.extensions.upstreams.http.v3.HttpProtocolOptions"`},
			{Field: "value", Type: "envoy.extensions.upstreams.http.v3.HttpProtocolOptions", Note: "Any wrapper", Target: true},
		},
		ExampleYAML: `typed_extension_protocol_options:
  envoy.extensions.upstreams.http.v3.HttpProtocolOptions:
    "@type": type.googleapis.com/envoy.extensions.upstreams.http.v3.HttpProtocolOptions
    ...`,
		Fallback: "When multiple keys or a non-canonical key exist, emits `protocol_option <Key> typed <Type> { ... }` entries instead.",
	})

	add(&protodocs.SugarDoc{
		ID:      "cluster.protocol_option",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Map entry block",
		ELLName: "protocol_option",
		Summary: "Represents one entry in [Cluster.typed_extension_protocol_options](proto:envoy.config.cluster.v3.Cluster#typed_extension_protocol_options), supporting `%type_alias` shortening on the map key and folded `typed`/`any` headers.",
		Path: []protodocs.SugarStep{
			{Field: "typed_extension_protocol_options[<key>]", Type: "envoy.config.cluster.v3.Cluster", Note: "map<string, Any>", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:        "cluster.http2",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Block alias",
		ELLName:   "http2",
		ELLForm:   "cluster { http2 { ... } }",
		ProtoForm: "Cluster.http2_protocol_options",
		Summary:   "Short alias for `http2_protocol_options` inside `cluster {}` (inside `http_connection_manager` the full name `http2_protocol_options` is used).",
	})

	add(&protodocs.SugarDoc{
		ID:        "cluster.eds",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Block alias",
		ELLName:   "eds",
		ELLForm:   "cluster { eds { ... } }",
		ProtoForm: "Cluster.eds_cluster_config",
		Summary:   "Short alias for `eds_cluster_config` inside `cluster {}`.",
	})

	add(&protodocs.SugarDoc{
		ID:        "cluster.custom_cluster_type",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Alias",
		ELLName:   "custom_cluster_type",
		ELLForm:   "custom_cluster_type { ... }",
		ProtoForm: "Cluster.cluster_type",
		Summary:   "Compiler alias for `Cluster.cluster_type` ([Cluster.CustomClusterType](proto:envoy.config.cluster.v3.Cluster.CustomClusterType)).",
	})

	for _, hc := range []struct {
		kw, field, protoType string
	}{
		{"http", "http_health_check", "envoy.config.core.v3.HealthCheck.HttpHealthCheck"},
		{"tcp", "tcp_health_check", "envoy.config.core.v3.HealthCheck.TcpHealthCheck"},
		{"grpc", "grpc_health_check", "envoy.config.core.v3.HealthCheck.GrpcHealthCheck"},
		{"custom", "custom_health_check", "envoy.config.core.v3.HealthCheck.CustomHealthCheck"},
	} {
		add(&protodocs.SugarDoc{
			ID:        "health_check." + hc.kw,
			Kind:      "alias",
			Tier:      "A",
			Badge:     "Block alias",
			ELLName:   hc.kw,
			ELLForm:   fmt.Sprintf("health_check { %s { ... } }", hc.kw),
			ProtoForm: "HealthCheck." + hc.field,
			Summary:   fmt.Sprintf("Short oneof branch block for [HealthCheck.%s](proto:envoy.config.core.v3.HealthCheck#%s).", hc.field, hc.field),
		})
	}

	// =========================================================================
	// 12. HCM Tracing & Secret Variants & Typed Per-Filter Config
	// =========================================================================
	add(&protodocs.SugarDoc{
		ID:        "tracing.random_sampling",
		Kind:      "flatten",
		Tier:      "A",
		Badge:     "Flattens Percent",
		ELLName:   "random_sampling",
		ELLForm:   "random_sampling = 10",
		ProtoForm: "envoy.type.v3.Percent { value: 10.0 }",
		Summary:   "Unwraps [envoy.type.v3.Percent](proto:envoy.type.v3.Percent) into a bare numeric literal inside `tracing {}` (compiler also accepts object form `{ value = 10 }`).",
		Path: []protodocs.SugarStep{
			{Field: "random_sampling", Type: "envoy.type.v3.Percent"},
			{Field: "value", Type: "envoy.type.v3.Percent", Target: true},
		},
	})

	add(&protodocs.SugarDoc{
		ID:      "secret.generic_secret",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens GenericSecret",
		ELLName: "generic_secret",
		Summary: "Drops the intermediate [GenericSecret](proto:envoy.extensions.transport_sockets.tls.v3.GenericSecret) (`{ secret: DataSource }`) wrapper directly into `generic_secret = file(...)` / `inline(...)`.",
		Path: []protodocs.SugarStep{
			{Field: "generic_secret", Type: "envoy.extensions.transport_sockets.tls.v3.GenericSecret"},
			{Field: "secret", Type: "envoy.config.core.v3.DataSource", Target: true},
		},
		ExampleYAML: `generic_secret:
  secret:
    filename: /etc/envoy/hmac.key`,
	})

	add(&protodocs.SugarDoc{
		ID:      "secret.session_ticket_keys",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Flattens keys[]",
		ELLName: "session_ticket_keys",
		Summary: "Unwraps [TlsSessionTicketKeys](proto:envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys)`.keys[]` into repeated `key = file(...)` attributes (or list shorthand `session_ticket_keys = [file(...)]`).",
		Path: []protodocs.SugarStep{
			{Field: "session_ticket_keys", Type: "envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys", Target: true},
			{Field: "keys[]", Type: "envoy.config.core.v3.DataSource", Note: "key = file(...)"},
		},
	})

	add(&protodocs.SugarDoc{
		ID:        "secret.session_ticket_key",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Repeatable entry",
		ELLName:   "key",
		ELLForm:   "key = file(...)",
		ProtoForm: "TlsSessionTicketKeys.keys[]",
		Summary:   "Singular repeatable attribute appending a [DataSource](proto:envoy.config.core.v3.DataSource) entry to `TlsSessionTicketKeys.keys`.",
	})

	add(&protodocs.SugarDoc{
		ID:        "secret.certificate",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Block alias",
		ELLName:   "certificate",
		ELLForm:   "secret { certificate { ... } }",
		ProtoForm: "Secret.tls_certificate",
		Summary:   "Short alias for `Secret.tls_certificate` (compiler accepts both `certificate` and `tls_certificate`).",
	})

	add(&protodocs.SugarDoc{
		ID:        "secret.validation",
		Kind:      "alias",
		Tier:      "A",
		Badge:     "Block alias",
		ELLName:   "validation",
		ELLForm:   "secret { validation { ... } }",
		ProtoForm: "Secret.validation_context",
		Summary:   "Short alias for `Secret.validation_context` (compiler accepts both `validation` and `validation_context`).",
	})

	add(&protodocs.SugarDoc{
		ID:      "route.typed_per_filter_config",
		Kind:    "flatten",
		Tier:    "B",
		Badge:   "Map block form",
		Title:   "typed_per_filter_config",
		ELLName: "typed_per_filter_config",
		Summary: "Expresses `map<string, google.protobuf.Any>` entries as folded `filter <key> typed|any <Type> { ... }` child blocks instead of verbose nested map-of-Any objects.",
		ExampleELL: `typed_per_filter_config {
  filter cors.CorsPolicy typed cors.CorsPolicy {}
}`,
		ExampleYAML: `typed_per_filter_config:
  envoy.extensions.filters.http.cors.v3.CorsPolicy:
    "@type": type.googleapis.com/envoy.extensions.filters.http.cors.v3.CorsPolicy`,
	})

	return m
}
