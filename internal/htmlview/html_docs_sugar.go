package htmlview

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/envoy-little-lang/ell/internal/schema"
)

//go:embed assets/lang_docs.json
var langDocsJSON []byte

//go:embed assets/sugar_docs.json
var sugarDocsJSON []byte

// tier1ChildSpec unifies the protobuf child message type, enclosing parent
// field name, and optional sugar ID for a Tier-1 ELL child block keyword.
type tier1ChildSpec struct {
	childType string
	fieldName string
	sugarID   string
}

// tier1AttrSpec unifies the canonical protobuf (message, field) target and
// optional sugar ID for a Tier-1 sugared or hoisted attribute key.
type tier1AttrSpec struct {
	target  docRef
	sugarID string
}

var (
	sugarDocsOnce sync.Once

	// ellLanguageDocs holds documentation for ELL language-level constructs
	// (directives, keywords/escape hatches, top-level attributes, and builtins),
	// loaded lazily from assets/lang_docs.json.
	ellLanguageDocs map[string]*LangDoc

	// ellSugarDocs is the deduplicated catalog of ELL syntactic sugar
	// transformation rules, keyed by stable sugar ID. Pruned into
	// #ell-protodocs JSON to only the sugars actually referenced in a rendered file.
	ellSugarDocs map[string]*SugarDoc

	// accessLogLabelTypes maps ELL Tier-1 access_log short-name labels to their
	// concrete Envoy v3 access logger config message.
	accessLogLabelTypes map[string]string

	// listenerFilterLabelTypes maps ELL Tier-1 listener_filter short labels to
	// their concrete Envoy v3 listener filter config message.
	listenerFilterLabelTypes map[string]string

	// tier1ChildSpecs maps (parentMessageFullName, childBlockKeyword) to its
	// canonical child message type, parent field name, and optional sugar ID.
	tier1ChildSpecs map[string]map[string]tier1ChildSpec

	// tier1AttrSpecs maps (enclosingMessageFullName, ellAttributeKey) to its
	// canonical protobuf (message, field) target and optional sugar ID.
	tier1AttrSpecs map[string]map[string]tier1AttrSpec
)

// tier1TopBlockSugars maps top-level ELL block keywords (depth == 0) to
// contextual sugar notes (Bootstrap static_resources promotion).
var tier1TopBlockSugars = map[string]string{
	"listener": "bootstrap.listener",
	"cluster":  "bootstrap.cluster",
	"secret":   "bootstrap.secret",
}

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
	ld, ok := ellLanguageDocs[lang]
	return ok && ld.Sugar != ""
}

func shortProtoLeaf(fqn string) string {
	if i := strings.LastIndexByte(fqn, '.'); i >= 0 {
		return fqn[i+1:]
	}
	return fqn
}

// ensureSugarDocsInitialized lazily decodes the embedded language/sugar JSON
// catalogs and builds the unified Tier-1 child-block and attribute tables on
// first HTML rendering use, keeping non-HTML CLI startup allocation-free.
func ensureSugarDocsInitialized() {
	sugarDocsOnce.Do(func() {
		if err := json.Unmarshal(langDocsJSON, &ellLanguageDocs); err != nil {
			panic(fmt.Sprintf("htmlview: invalid embedded lang_docs.json: %v", err))
		}
		ellSugarDocs = buildSugarDocsRegistry()
		buildTier1SpecTables()
	})
}

func buildTier1SpecTables() {
	accessLogLabelTypes = make(map[string]string)
	listenerFilterLabelTypes = make(map[string]string)

	tier1ChildSpecs = map[string]map[string]tier1ChildSpec{
		"envoy.config.bootstrap.v3.Bootstrap": {
			"node":                {childType: "envoy.config.core.v3.Node", fieldName: "node"},
			"admin":               {childType: "envoy.config.bootstrap.v3.Admin", fieldName: "admin"},
			"dynamic_resources":   {childType: "envoy.config.bootstrap.v3.Bootstrap.DynamicResources", fieldName: "dynamic_resources"},
			"layered_runtime":     {childType: "envoy.config.bootstrap.v3.LayeredRuntime", fieldName: "layered_runtime"},
			"overload_manager":    {childType: "envoy.config.overload.v3.OverloadManager", fieldName: "overload_manager"},
			"stats_sink":          {childType: "envoy.config.metrics.v3.StatsSink", fieldName: "stats_sinks"},
			"bootstrap_extension": {childType: "envoy.config.core.v3.TypedExtensionConfig", fieldName: "bootstrap_extensions"},
			"listener":            {childType: "envoy.config.listener.v3.Listener", fieldName: "static_resources"},
			"cluster":             {childType: "envoy.config.cluster.v3.Cluster", fieldName: "static_resources"},
			"secret":              {childType: "envoy.extensions.transport_sockets.tls.v3.Secret", fieldName: "static_resources"},
		},
		"envoy.config.core.v3.Node": {
			"locality": {childType: "envoy.config.core.v3.Locality", fieldName: "locality"},
		},
		"envoy.config.bootstrap.v3.Admin": {
			"address":    {childType: "envoy.config.core.v3.Address", fieldName: "address"},
			"access_log": {childType: "envoy.config.accesslog.v3.AccessLog", fieldName: "access_log"},
		},
		"envoy.config.core.v3.Address": {
			"socket_address": {childType: "envoy.config.core.v3.SocketAddress", fieldName: "socket_address"},
			"pipe":           {childType: "envoy.config.core.v3.Pipe", fieldName: "pipe"},
			"envoy_internal": {childType: "envoy.config.core.v3.EnvoyInternalAddress", fieldName: "envoy_internal_address", sugarID: "addr.envoy_internal"},
		},
		"envoy.config.listener.v3.Listener": {
			"address":              {childType: "envoy.config.core.v3.Address", fieldName: "address"},
			"additional_address":   {childType: "envoy.config.listener.v3.AdditionalAddress", fieldName: "additional_addresses", sugarID: "addr.additional_block"},
			"internal_listener":    {childType: "envoy.config.listener.v3.Listener.InternalListenerConfig", fieldName: "internal_listener"},
			"filter_chain":         {childType: "envoy.config.listener.v3.FilterChain", fieldName: "filter_chains"},
			"default_filter_chain": {childType: "envoy.config.listener.v3.FilterChain", fieldName: "default_filter_chain"},
			"listener_filter":      {childType: "envoy.config.listener.v3.ListenerFilter", fieldName: "listener_filters"},
			"access_log":           {childType: "envoy.config.accesslog.v3.AccessLog", fieldName: "access_log"},
		},
		"envoy.config.listener.v3.FilterChain": {
			"match":                   {childType: "envoy.config.listener.v3.FilterChainMatch", fieldName: "filter_chain_match", sugarID: "filter_chain.match"},
			"tls":                     {childType: "envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext", fieldName: "transport_socket", sugarID: "tls.downstream"},
			"transport_socket":        {childType: "envoy.config.core.v3.TransportSocket", fieldName: "transport_socket"},
			"http_connection_manager": {childType: "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager", fieldName: "filters", sugarID: "net_filter.http_connection_manager"},
			"tcp_proxy":               {childType: "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy", fieldName: "filters", sugarID: "net_filter.tcp_proxy"},
			"network_filter":          {childType: "envoy.config.listener.v3.Filter", fieldName: "filters"},
			"filter":                  {childType: "envoy.config.listener.v3.Filter", fieldName: "filters"},
		},
		"envoy.config.listener.v3.FilterChainMatch": {
			"prefix_range":        {childType: "envoy.config.core.v3.CidrRange", fieldName: "prefix_ranges", sugarID: "filter_chain.prefix_range"},
			"source_prefix_range": {childType: "envoy.config.core.v3.CidrRange", fieldName: "source_prefix_ranges", sugarID: "filter_chain.source_prefix_range"},
		},
		"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {
			"route_config":                 {childType: "envoy.config.route.v3.RouteConfiguration", fieldName: "route_config"},
			"rds":                          {childType: "envoy.extensions.filters.network.http_connection_manager.v3.Rds", fieldName: "rds"},
			"access_log":                   {childType: "envoy.config.accesslog.v3.AccessLog", fieldName: "access_log"},
			"http_filters":                 {childType: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", fieldName: "http_filters", sugarID: "hcm.http_filters"},
			"upgrade_config":               {childType: "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.UpgradeConfig", fieldName: "upgrade_configs", sugarID: "route.upgrade_config"},
			"common_http_protocol_options": {childType: "envoy.config.core.v3.HttpProtocolOptions", fieldName: "common_http_protocol_options"},
			"http2_protocol_options":       {childType: "envoy.config.core.v3.Http2ProtocolOptions", fieldName: "http2_protocol_options"},
			"tracing":                      {childType: "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.Tracing", fieldName: "tracing"},
		},
		"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.Tracing": {
			"provider": {childType: "envoy.config.trace.v3.Tracing.Http"},
		},
		"envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter": {
			"filter": {childType: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter"},
		},
		"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy": {
			"access_log":        {childType: "envoy.config.accesslog.v3.AccessLog", fieldName: "access_log"},
			"weighted_clusters": {childType: "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster", fieldName: "weighted_clusters", sugarID: "tcp_proxy.weighted_clusters"},
			"weighted_cluster":  {childType: "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster", fieldName: "weighted_clusters", sugarID: "tcp_proxy.weighted_clusters"},
			"tunneling_config":  {childType: "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.TunnelingConfig", fieldName: "tunneling_config"},
		},
		"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster": {
			"cluster": {childType: "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster.ClusterWeight", fieldName: "clusters", sugarID: "tcp_proxy.weighted_cluster_item"},
		},
		"envoy.config.accesslog.v3.AccessLog": {
			"log_format": {childType: "envoy.config.core.v3.SubstitutionFormatString"},
			"filter":     {childType: "envoy.config.accesslog.v3.AccessLogFilter"},
		},
		"envoy.config.route.v3.RouteConfiguration": {
			"virtual_host": {childType: "envoy.config.route.v3.VirtualHost", fieldName: "virtual_hosts"},
		},
		"envoy.config.route.v3.VirtualHost": {
			"route":        {childType: "envoy.config.route.v3.Route", fieldName: "routes"},
			"cors":         {childType: "envoy.config.route.v3.CorsPolicy", fieldName: "cors"},
			"retry_policy": {childType: "envoy.config.route.v3.RetryPolicy", fieldName: "retry_policy"},
		},
		"envoy.config.route.v3.Route": {
			"match":             {childType: "envoy.config.route.v3.RouteMatch", fieldName: "match"},
			"forward":           {childType: "envoy.config.route.v3.RouteAction", fieldName: "route", sugarID: "route.forward"},
			"redirect":          {childType: "envoy.config.route.v3.RedirectAction", fieldName: "redirect"},
			"direct_response":   {childType: "envoy.config.route.v3.DirectResponseAction", fieldName: "direct_response"},
			"weighted_clusters": {childType: "envoy.config.route.v3.WeightedCluster"},
			"retry_policy":      {childType: "envoy.config.route.v3.RetryPolicy"},
		},
		"envoy.config.route.v3.RouteMatch": {
			"header":          {childType: "envoy.config.route.v3.HeaderMatcher", fieldName: "headers", sugarID: "match.header"},
			"query_param":     {childType: "envoy.config.route.v3.QueryParameterMatcher", fieldName: "query_parameters", sugarID: "match.query_param"},
			"query_parameter": {childType: "envoy.config.route.v3.QueryParameterMatcher", fieldName: "query_parameters", sugarID: "match.query_param"},
			"connect_matcher": {childType: "envoy.config.route.v3.RouteMatch.ConnectMatcher", fieldName: "connect_matcher"},
			"grpc":            {childType: "envoy.config.route.v3.RouteMatch.GrpcRouteMatchOptions", fieldName: "grpc"},
		},
		"envoy.config.route.v3.RouteAction": {
			"weighted_cluster":  {childType: "envoy.config.route.v3.WeightedCluster", fieldName: "weighted_clusters", sugarID: "route.weighted_clusters"},
			"weighted_clusters": {childType: "envoy.config.route.v3.WeightedCluster", fieldName: "weighted_clusters", sugarID: "route.weighted_clusters"},
			"retry_policy":      {childType: "envoy.config.route.v3.RetryPolicy", fieldName: "retry_policy"},
			"upgrade_config":    {childType: "envoy.config.route.v3.RouteAction.UpgradeConfig", fieldName: "upgrade_configs", sugarID: "route.upgrade_config"},
		},
		"envoy.config.route.v3.RouteAction.UpgradeConfig": {
			"connect_config": {childType: "envoy.config.route.v3.RouteAction.UpgradeConfig.ConnectConfig", fieldName: "connect_config"},
		},
		"envoy.config.route.v3.WeightedCluster": {
			"cluster": {childType: "envoy.config.route.v3.WeightedCluster.ClusterWeight", fieldName: "clusters", sugarID: "route.weighted_cluster_item"},
		},
		"envoy.config.cluster.v3.Cluster": {
			"tls":                       {childType: "envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext", fieldName: "transport_socket", sugarID: "tls.upstream"},
			"transport_socket":          {childType: "envoy.config.core.v3.TransportSocket", fieldName: "transport_socket"},
			"circuit_breakers":          {childType: "envoy.config.cluster.v3.CircuitBreakers", fieldName: "circuit_breakers", sugarID: "cluster.circuit_breakers"},
			"outlier_detection":         {childType: "envoy.config.cluster.v3.OutlierDetection", fieldName: "outlier_detection"},
			"health_check":              {childType: "envoy.config.core.v3.HealthCheck", fieldName: "health_checks"},
			"endpoints":                 {childType: "envoy.config.endpoint.v3.ClusterLoadAssignment", fieldName: "load_assignment", sugarID: "endpoints.inline"},
			"eds":                       {childType: "envoy.config.cluster.v3.Cluster.EdsClusterConfig", fieldName: "eds_cluster_config", sugarID: "cluster.eds"},
			"http2":                     {childType: "envoy.config.core.v3.Http2ProtocolOptions", fieldName: "http2_protocol_options", sugarID: "cluster.http2"},
			"cluster_type":              {childType: "envoy.config.cluster.v3.Cluster.CustomClusterType", fieldName: "cluster_type"},
			"custom_cluster_type":       {childType: "envoy.config.cluster.v3.Cluster.CustomClusterType", fieldName: "cluster_type", sugarID: "cluster.custom_cluster_type"},
			"upstream_http":             {childType: "envoy.extensions.upstreams.http.v3.HttpProtocolOptions", fieldName: "typed_extension_protocol_options", sugarID: "cluster.upstream_protocol_options"},
			"upstream_protocol_options": {childType: "envoy.extensions.upstreams.http.v3.HttpProtocolOptions", fieldName: "typed_extension_protocol_options", sugarID: "cluster.upstream_protocol_options"},
			"protocol_option":           {childType: "envoy.extensions.upstreams.http.v3.HttpProtocolOptions", fieldName: "typed_extension_protocol_options", sugarID: "cluster.protocol_option"},
		},
		"envoy.config.cluster.v3.CircuitBreakers": {
			"default":   {childType: "envoy.config.cluster.v3.CircuitBreakers.Thresholds", fieldName: "thresholds", sugarID: "cb.default"},
			"high":      {childType: "envoy.config.cluster.v3.CircuitBreakers.Thresholds", fieldName: "thresholds", sugarID: "cb.high"},
			"threshold": {childType: "envoy.config.cluster.v3.CircuitBreakers.Thresholds", fieldName: "thresholds", sugarID: "cb.threshold"},
		},
		"envoy.config.core.v3.HealthCheck": {
			"http":   {childType: "envoy.config.core.v3.HealthCheck.HttpHealthCheck", fieldName: "http_health_check", sugarID: "health_check.http"},
			"tcp":    {childType: "envoy.config.core.v3.HealthCheck.TcpHealthCheck", fieldName: "tcp_health_check", sugarID: "health_check.tcp"},
			"grpc":   {childType: "envoy.config.core.v3.HealthCheck.GrpcHealthCheck", fieldName: "grpc_health_check", sugarID: "health_check.grpc"},
			"custom": {childType: "envoy.config.core.v3.HealthCheck.CustomHealthCheck", fieldName: "custom_health_check", sugarID: "health_check.custom"},
		},
		"envoy.config.endpoint.v3.ClusterLoadAssignment": {
			"locality": {childType: "envoy.config.endpoint.v3.LocalityLbEndpoints", fieldName: "endpoints", sugarID: "endpoints.locality"},
			"policy":   {childType: "envoy.config.endpoint.v3.ClusterLoadAssignment.Policy", fieldName: "policy"},
		},
		"envoy.config.endpoint.v3.LocalityLbEndpoints": {
			"endpoint": {childType: "envoy.config.endpoint.v3.LbEndpoint", fieldName: "lb_endpoints", sugarID: "endpoints.endpoint"},
		},
		"envoy.config.endpoint.v3.LbEndpoint": {
			"address":  {childType: "envoy.config.core.v3.Address", fieldName: "endpoint"},
			"metadata": {childType: "envoy.config.core.v3.Metadata", fieldName: "metadata"},
		},
		"envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext": {
			"match_typed_subject_alt_name":  {childType: "envoy.extensions.transport_sockets.tls.v3.SubjectAltNameMatcher", fieldName: "match_typed_subject_alt_names", sugarID: "validation.match_san"},
			"match_typed_subject_alt_names": {childType: "envoy.extensions.transport_sockets.tls.v3.SubjectAltNameMatcher", fieldName: "match_typed_subject_alt_names"},
		},
		"envoy.extensions.transport_sockets.tls.v3.Secret": {
			"certificate":         {childType: "envoy.extensions.transport_sockets.tls.v3.TlsCertificate", fieldName: "tls_certificate", sugarID: "secret.certificate"},
			"tls_certificate":     {childType: "envoy.extensions.transport_sockets.tls.v3.TlsCertificate", fieldName: "tls_certificate"},
			"validation":          {childType: "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext", fieldName: "validation_context", sugarID: "secret.validation"},
			"validation_context":  {childType: "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext", fieldName: "validation_context"},
			"session_ticket_keys": {childType: "envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys", fieldName: "session_ticket_keys", sugarID: "secret.session_ticket_keys"},
			"generic_secret":      {childType: "envoy.extensions.transport_sockets.tls.v3.GenericSecret", fieldName: "generic_secret"},
		},
	}

	tier1AttrSpecs = map[string]map[string]tier1AttrSpec{
		"envoy.config.listener.v3.Listener": {
			"per_connection_buffer_limit": {target: docRef{Type: "envoy.config.listener.v3.Listener", Field: "per_connection_buffer_limit_bytes"}, sugarID: "listener.buffer_limit"},
			"additional_address":          {target: docRef{Type: "envoy.config.listener.v3.Listener", Field: "additional_addresses"}},
		},
		"envoy.config.cluster.v3.Cluster": {
			"per_connection_buffer_limit": {target: docRef{Type: "envoy.config.cluster.v3.Cluster", Field: "per_connection_buffer_limit_bytes"}, sugarID: "cluster.buffer_limit"},
			"custom_cluster_type":         {target: docRef{Type: "envoy.config.cluster.v3.Cluster", Field: "cluster_type"}, sugarID: "cluster.custom_cluster_type"},
		},
		"envoy.config.core.v3.Address": {
			"ip":            {target: docRef{Type: "envoy.config.core.v3.SocketAddress", Field: "address"}, sugarID: "addr.ip"},
			"address":       {target: docRef{Type: "envoy.config.core.v3.SocketAddress", Field: "address"}, sugarID: "addr.ip"},
			"port":          {target: docRef{Type: "envoy.config.core.v3.SocketAddress", Field: "port_value"}, sugarID: "addr.port"},
			"port_value":    {target: docRef{Type: "envoy.config.core.v3.SocketAddress", Field: "port_value"}, sugarID: "addr.port"},
			"named_port":    {target: docRef{Type: "envoy.config.core.v3.SocketAddress", Field: "named_port"}, sugarID: "addr.named_port"},
			"ipv4_compat":   {target: docRef{Type: "envoy.config.core.v3.SocketAddress", Field: "ipv4_compat"}, sugarID: "addr.ipv4_compat"},
			"protocol":      {target: docRef{Type: "envoy.config.core.v3.SocketAddress", Field: "protocol"}, sugarID: "addr.protocol"},
			"resolver_name": {target: docRef{Type: "envoy.config.core.v3.SocketAddress", Field: "resolver_name"}, sugarID: "addr.resolver_name"},
		},
		"envoy.config.route.v3.RouteMatch": {
			"exact": {target: docRef{Type: "envoy.config.route.v3.RouteMatch", Field: "path"}, sugarID: "match.exact"},
			"regex": {target: docRef{Type: "envoy.config.route.v3.RouteMatch", Field: "safe_regex"}, sugarID: "match.regex"},
		},
		"envoy.config.route.v3.RouteAction": {
			"host_rewrite": {target: docRef{Type: "envoy.config.route.v3.RouteAction", Field: "host_rewrite_literal"}, sugarID: "route.host_rewrite"},
		},
		"envoy.config.endpoint.v3.LocalityLbEndpoints": {
			"region":   {target: docRef{Type: "envoy.config.core.v3.Locality", Field: "region"}, sugarID: "locality.region"},
			"zone":     {target: docRef{Type: "envoy.config.core.v3.Locality", Field: "zone"}, sugarID: "locality.zone"},
			"sub_zone": {target: docRef{Type: "envoy.config.core.v3.Locality", Field: "sub_zone"}, sugarID: "locality.sub_zone"},
			"weight":   {target: docRef{Type: "envoy.config.endpoint.v3.LocalityLbEndpoints", Field: "load_balancing_weight"}, sugarID: "locality.weight"},
		},
		"envoy.config.endpoint.v3.LbEndpoint": {
			"weight":   {target: docRef{Type: "envoy.config.endpoint.v3.LbEndpoint", Field: "load_balancing_weight"}, sugarID: "endpoint.weight"},
			"hostname": {target: docRef{Type: "envoy.config.endpoint.v3.Endpoint", Field: "hostname"}, sugarID: "endpoint.hostname"},
			"address":  {target: docRef{Type: "envoy.config.endpoint.v3.Endpoint", Field: "address"}, sugarID: "endpoint.address"},
		},
		"envoy.extensions.transport_sockets.tls.v3.TlsCertificate": {
			"chain": {target: docRef{Type: "envoy.extensions.transport_sockets.tls.v3.TlsCertificate", Field: "certificate_chain"}, sugarID: "cert.chain"},
		},
		"envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys": {
			"key": {target: docRef{Type: "envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys", Field: "keys"}, sugarID: "secret.session_ticket_key"},
		},
		"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {
			"filter_name": {target: docRef{Type: "envoy.config.listener.v3.Filter", Field: "name"}, sugarID: "net_filter.filter_name"},
		},
		"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy": {
			"filter_name": {target: docRef{Type: "envoy.config.listener.v3.Filter", Field: "name"}, sugarID: "net_filter.filter_name"},
		},
	}

	// Register Tier-1 HTTP filters from schema's canonical extension table.
	httpFilterChildren := tier1ChildSpecs["envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter"]
	for _, f := range schema.Tier1ExtensionsByCategory(schema.ExtHTTPFilter) {
		httpFilterChildren[f.ShortName] = tier1ChildSpec{
			childType: f.FullName,
			sugarID:   "http_filter." + f.ShortName,
		}
		tier1AttrSpecs[f.FullName] = map[string]tier1AttrSpec{
			"filter_name": {target: docRef{Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Field: "name"}, sugarID: "http_filter.outer_name"},
			"is_optional": {target: docRef{Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Field: "is_optional"}, sugarID: "http_filter.outer_is_optional"},
			"disabled":    {target: docRef{Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Field: "disabled"}, sugarID: "http_filter.outer_disabled"},
		}
	}

	// Register Tier-1 listener filters from schema's canonical extension table.
	listenerChildren := tier1ChildSpecs["envoy.config.listener.v3.Listener"]
	for _, lf := range schema.Tier1ExtensionsByCategory(schema.ExtListenerFilter) {
		listenerFilterLabelTypes[lf.ShortName] = lf.FullName
		listenerChildren[lf.ShortName] = tier1ChildSpec{
			childType: lf.FullName,
			fieldName: "listener_filters",
		}
		tier1AttrSpecs[lf.FullName] = map[string]tier1AttrSpec{
			"filter_name":     {target: docRef{Type: "envoy.config.listener.v3.ListenerFilter", Field: "name"}, sugarID: "listener_filter.outer_name"},
			"filter_disabled": {target: docRef{Type: "envoy.config.listener.v3.ListenerFilter", Field: "filter_disabled"}, sugarID: "listener_filter.outer_disabled"},
		}
	}

	// Register Tier-1 access loggers from schema's canonical extension table.
	accessLogChildren := tier1ChildSpecs["envoy.config.accesslog.v3.AccessLog"]
	for _, al := range schema.Tier1ExtensionsByCategory(schema.ExtAccessLogger) {
		accessLogLabelTypes[al.ShortName] = al.FullName
		accessLogChildren[al.ShortName] = tier1ChildSpec{childType: al.FullName}
		tier1ChildSpecs[al.FullName] = map[string]tier1ChildSpec{
			"log_format": {childType: "envoy.config.core.v3.SubstitutionFormatString"},
			"filter":     {childType: "envoy.config.accesslog.v3.AccessLogFilter"},
		}
		tier1AttrSpecs[al.FullName] = map[string]tier1AttrSpec{
			"name":         {target: docRef{Type: "envoy.config.accesslog.v3.AccessLog", Field: "name"}, sugarID: "access_log.outer_name"},
			"filter_name":  {target: docRef{Type: "envoy.config.accesslog.v3.AccessLog", Field: "name"}, sugarID: "access_log.outer_name"},
			"filter":       {target: docRef{Type: "envoy.config.accesslog.v3.AccessLog", Field: "filter"}, sugarID: "access_log.outer_filter"},
			"typed_config": {target: docRef{Type: "envoy.config.accesslog.v3.AccessLog", Field: "typed_config"}},
		}
	}

	// Register shared DownstreamTlsContext and UpstreamTlsContext flattened children & attributes.
	for _, tc := range []struct {
		ctxType, prefix string
		downstream      bool
	}{
		{"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext", "tls.downstream", true},
		{"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext", "tls.upstream", false},
	} {
		children := map[string]tier1ChildSpec{
			"certificate":                 {childType: "envoy.extensions.transport_sockets.tls.v3.TlsCertificate", fieldName: "common_tls_context", sugarID: tc.prefix + ".certificate"},
			"tls_certificate":             {childType: "envoy.extensions.transport_sockets.tls.v3.TlsCertificate", fieldName: "common_tls_context", sugarID: tc.prefix + ".certificate"},
			"validation":                  {childType: "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext", fieldName: "common_tls_context", sugarID: tc.prefix + ".validation"},
			"validation_context":          {childType: "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext", fieldName: "common_tls_context", sugarID: tc.prefix + ".validation"},
			"combined_validation_context": {childType: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext.CombinedCertificateValidationContext", fieldName: "common_tls_context", sugarID: tc.prefix + ".combined_validation"},
			"common_tls_context":          {childType: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", fieldName: "common_tls_context"},
		}
		if tc.downstream {
			children["session_ticket_keys"] = tier1ChildSpec{
				childType: "envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys",
				fieldName: "session_ticket_keys",
			}
		}
		tier1ChildSpecs[tc.ctxType] = children

		tier1AttrSpecs[tc.ctxType] = map[string]tier1AttrSpec{
			"name":             {target: docRef{Type: "envoy.config.core.v3.TransportSocket", Field: "name"}, sugarID: tc.prefix + ".name"},
			"socket_name":      {target: docRef{Type: "envoy.config.core.v3.TransportSocket", Field: "name"}, sugarID: tc.prefix + ".name"},
			"alpn_protocols":   {target: docRef{Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "alpn_protocols"}, sugarID: tc.prefix + ".alpn_protocols"},
			"certificate_sds":  {target: docRef{Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "tls_certificate_sds_secret_configs"}, sugarID: tc.prefix + ".certificate_sds"},
			"certificates_sds": {target: docRef{Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "tls_certificate_sds_secret_configs"}, sugarID: tc.prefix + ".certificate_sds"},
			"validation_sds":   {target: docRef{Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "validation_context_sds_secret_config"}, sugarID: tc.prefix + ".validation_sds"},
			"min_version":      {target: docRef{Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "tls_minimum_protocol_version"}, sugarID: tc.prefix + ".min_version"},
			"max_version":      {target: docRef{Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "tls_maximum_protocol_version"}, sugarID: tc.prefix + ".max_version"},
			"cipher_suites":    {target: docRef{Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "cipher_suites"}, sugarID: tc.prefix + ".cipher_suites"},
		}
	}
}

func buildSugarDocsRegistry() map[string]*SugarDoc {
	m := make(map[string]*SugarDoc, 140)
	if err := json.Unmarshal(sugarDocsJSON, &m); err != nil {
		panic(fmt.Sprintf("htmlview: invalid embedded sugar_docs.json: %v", err))
	}
	add := func(d *SugarDoc) {
		m[d.ID] = d
	}

	// Bootstrap static_resources promotion (3 entries)
	for _, br := range []struct {
		id, kw, listField, protoType string
	}{
		{"bootstrap.listener", "listener", "listeners", "envoy.config.listener.v3.Listener"},
		{"bootstrap.cluster", "cluster", "clusters", "envoy.config.cluster.v3.Cluster"},
		{"bootstrap.secret", "secret", "secrets", "envoy.extensions.transport_sockets.tls.v3.Secret"},
	} {
		add(&SugarDoc{
			ID:        br.id,
			Kind:      "flatten",
			Tier:      "A",
			Badge:     "Top-level promotion",
			ELLName:   br.kw,
			ELLForm:   fmt.Sprintf(`%s "<name>" { ... }`, br.kw),
			ProtoForm: fmt.Sprintf("Bootstrap.static_resources.%s[]", br.listField),
			Summary:   fmt.Sprintf("Promotes `%s.name` into the block label. In Bootstrap format, top-level `%s` blocks pack into [Bootstrap.static_resources](proto:envoy.config.bootstrap.v3.Bootstrap#static_resources).`%s` (in xDS Snapshot / standalone resource formats they remain top-level resources).", shortProtoLeaf(br.protoType), br.kw, br.listField),
			Path: []SugarStep{
				{Field: "static_resources", Type: "envoy.config.bootstrap.v3.Bootstrap.StaticResources", Note: "in Bootstrap format"},
				{Field: br.listField + "[]", Type: br.protoType, Note: "label sets name", Target: true},
			},
		})
	}

	// SocketAddress hoisted attributes (6 entries)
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
		add(&SugarDoc{
			ID:      sa.id,
			Kind:    "flatten",
			Tier:    "B",
			Badge:   "Flattens 2 levels",
			ELLName: sa.ell,
			Summary: sa.summary,
			Path: []SugarStep{
				{Field: "address", Type: "envoy.config.core.v3.Address"},
				{Field: "socket_address", Type: "envoy.config.core.v3.SocketAddress"},
				{Field: sa.protoField, Type: "envoy.config.core.v3.SocketAddress", Target: true},
			},
			ExampleYAML: fmt.Sprintf("address:\n  socket_address:\n    %s: ...", sa.protoField),
		})
	}

	// TLS 4-level flattening (Downstream & Upstream — 20 entries)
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
		add(&SugarDoc{
			ID:      tlsCtx.prefix,
			Kind:    "flatten",
			Tier:    "C",
			Badge:   "Flattens 4 levels",
			ELLName: "tls",
			Summary: fmt.Sprintf("Collapses 4 protobuf layers ([TransportSocket](proto:envoy.config.core.v3.TransportSocket) → `typed_config` `Any` → [%s](proto:%s) → [CommonTlsContext](proto:envoy.extensions.transport_sockets.tls.v3.CommonTlsContext) → [TlsParameters](proto:envoy.extensions.transport_sockets.tls.v3.TlsParameters)) into one flat `tls {}` block.", tlsCtx.ctxShort, tlsCtx.ctxType),
			Path: []SugarStep{
				{Field: tlsCtx.parentField, Type: "envoy.config.core.v3.TransportSocket", Note: `sets name = "envoy.transport_sockets.tls"`},
				{Field: "typed_config", Type: tlsCtx.ctxType, Note: "Any wrapper", Target: true},
				{Field: "common_tls_context", Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Note: "members hoisted into tls {}"},
				{Field: "tls_params", Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Note: "min_version / max_version / cipher_suites"},
			},
			Mappings: []SugarMap{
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

		add(&SugarDoc{
			ID:      tlsCtx.prefix + ".name",
			Kind:    "flatten",
			Tier:    "B",
			Badge:   "Outer wrapper field",
			ELLName: "name",
			Summary: "Overrides the outer [TransportSocket.name](proto:envoy.config.core.v3.TransportSocket#name) (defaults to `\"envoy.transport_sockets.tls\"` when omitted; compiler also accepts `socket_name`).",
			Path: []SugarStep{
				{Field: "transport_socket", Type: "envoy.config.core.v3.TransportSocket"},
				{Field: "name", Type: "envoy.config.core.v3.TransportSocket", Target: true},
			},
		})

		for _, cf := range []struct {
			key, ell, field, summary string
		}{
			{"alpn_protocols", "alpn_protocols", "alpn_protocols", "Hoists `common_tls_context.alpn_protocols` directly into `tls {}`."},
			{"certificate_sds", "certificate_sds", "tls_certificate_sds_secret_configs", "Hoists `common_tls_context.tls_certificate_sds_secret_configs` directly into `tls {}` and unwraps a single-element list into a scalar `sds(...)` attribute."},
			{"validation_sds", "validation_sds", "validation_context_sds_secret_config", "Hoists `common_tls_context.validation_context_sds_secret_config` directly into `tls {}` under the shorter key `validation_sds`."},
		} {
			add(&SugarDoc{
				ID:      tlsCtx.prefix + "." + cf.key,
				Kind:    "flatten",
				Tier:    "B",
				Badge:   "Flattens 3 levels",
				ELLName: cf.ell,
				Summary: cf.summary,
				Path: []SugarStep{
					{Field: "transport_socket", Type: "envoy.config.core.v3.TransportSocket", Note: `name = "envoy.transport_sockets.tls"`},
					{Field: "typed_config", Type: tlsCtx.ctxType, Note: "Any"},
					{Field: "common_tls_context", Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext"},
					{Field: cf.field, Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Target: true},
				},
				ExampleYAML: fmt.Sprintf("common_tls_context:\n  %s: ...", cf.field),
			})
		}

		for _, cb := range []struct {
			key, ell, field, childType, summary string
		}{
			{"certificate", "certificate", "tls_certificates[]", "envoy.extensions.transport_sockets.tls.v3.TlsCertificate", "Hoists `common_tls_context.tls_certificates[]` directly inside `tls {}` as repeated `certificate {}` blocks."},
			{"validation", "validation", "validation_context", "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext", "Hoists `common_tls_context.validation_context` directly inside `tls {}` as `validation {}`."},
			{"combined_validation", "combined_validation_context", "combined_validation_context", "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext.CombinedCertificateValidationContext", "Hoists `common_tls_context.combined_validation_context` directly inside `tls {}`."},
		} {
			add(&SugarDoc{
				ID:      tlsCtx.prefix + "." + cb.key,
				Kind:    "flatten",
				Tier:    "B",
				Badge:   "Flattens 3 levels",
				ELLName: cb.ell,
				Summary: cb.summary,
				Path: []SugarStep{
					{Field: "transport_socket", Type: "envoy.config.core.v3.TransportSocket", Note: `name = "envoy.transport_sockets.tls"`},
					{Field: "typed_config", Type: tlsCtx.ctxType, Note: "Any"},
					{Field: "common_tls_context", Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext"},
					{Field: cb.field, Type: cb.childType, Target: true},
				},
			})
		}

		for _, tp := range []struct {
			key, ell, field, summary string
		}{
			{"min_version", "min_version", "tls_minimum_protocol_version", "Hoists `tls_minimum_protocol_version` out of `common_tls_context.tls_params` directly into `tls {}` under the shorter key `min_version`."},
			{"max_version", "max_version", "tls_maximum_protocol_version", "Hoists `tls_maximum_protocol_version` out of `common_tls_context.tls_params` directly into `tls {}` under the shorter key `max_version`."},
			{"cipher_suites", "cipher_suites", "cipher_suites", "Hoists `cipher_suites` out of `common_tls_context.tls_params` directly into `tls {}`."},
		} {
			add(&SugarDoc{
				ID:      tlsCtx.prefix + "." + tp.key,
				Kind:    "flatten",
				Tier:    "B",
				Badge:   "Flattens 4 levels",
				ELLName: tp.ell,
				Summary: tp.summary,
				Path: []SugarStep{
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

	// Curated Tier-1 extensions from schema's canonical extension table.
	for _, nf := range schema.Tier1ExtensionsByCategory(schema.ExtNetworkFilter) {
		add(&SugarDoc{
			ID:      "net_filter." + nf.ShortName,
			Kind:    "unwrap",
			Tier:    "B",
			Badge:   "Unwraps Any",
			ELLName: nf.ShortName,
			Summary: fmt.Sprintf("Drops the outer [Filter](proto:envoy.config.listener.v3.Filter) wrapper (`name` + `typed_config` `Any`) and promotes [%s](proto:%s) directly inside `filter_chain {}`.", shortProtoLeaf(nf.FullName), nf.FullName),
			Path: []SugarStep{
				{Field: "filters[]", Type: "envoy.config.listener.v3.Filter", Note: fmt.Sprintf(`sets name = %q`, nf.CanonicalName)},
				{Field: "typed_config", Type: nf.FullName, Note: "Any wrapper", Target: true},
			},
			ExampleYAML: fmt.Sprintf("filters:\n  - name: %s\n    typed_config:\n      \"@type\": type.googleapis.com/%s\n      ...", nf.CanonicalName, nf.FullName),
			Fallback:    "Non-canonical legacy filter names are preserved via explicit `filter_name = \"...\"` (`W4001`).",
		})
	}

	for _, hf := range schema.Tier1ExtensionsByCategory(schema.ExtHTTPFilter) {
		add(&SugarDoc{
			ID:      "http_filter." + hf.ShortName,
			Kind:    "unwrap",
			Tier:    "B",
			Badge:   "Unwraps Any",
			ELLName: hf.ShortName,
			Summary: fmt.Sprintf("Unwraps the [HttpFilter](proto:envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter) wrapper and automatically supplies canonical `name = %q` and `typed_config` `Any`.", hf.CanonicalName),
			Path: []SugarStep{
				{Field: "http_filters[]", Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Note: fmt.Sprintf(`sets name = %q`, hf.CanonicalName)},
				{Field: "typed_config", Type: hf.FullName, Note: "Any wrapper", Target: true},
			},
			ExampleYAML: fmt.Sprintf("http_filters:\n  - name: %s\n    typed_config:\n      \"@type\": type.googleapis.com/%s", hf.CanonicalName, hf.FullName),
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
		add(&SugarDoc{
			ID:      of.id,
			Kind:    "flatten",
			Tier:    "B",
			Badge:   "Outer wrapper field",
			ELLName: of.ell,
			Summary: of.summary,
			Path: []SugarStep{
				{Field: "http_filters[]", Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter"},
				{Field: of.field, Type: "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter", Target: true},
			},
		})
	}

	for _, lf := range schema.Tier1ExtensionsByCategory(schema.ExtListenerFilter) {
		add(&SugarDoc{
			ID:      "listener_filter." + lf.ShortName,
			Kind:    "unwrap",
			Tier:    "B",
			Badge:   "Unwraps Any",
			ELLName: fmt.Sprintf(`listener_filter %q`, lf.ShortName),
			Summary: fmt.Sprintf("Expands short label `%q` into a [ListenerFilter](proto:envoy.config.listener.v3.ListenerFilter) with canonical `name = %q` and `typed_config` `Any` packing [%s](proto:%s).", lf.ShortName, lf.CanonicalName, shortProtoLeaf(lf.FullName), lf.FullName),
			Path: []SugarStep{
				{Field: "listener_filters[]", Type: "envoy.config.listener.v3.ListenerFilter", Note: fmt.Sprintf(`sets name = %q`, lf.CanonicalName)},
				{Field: "typed_config", Type: lf.FullName, Note: "Any wrapper", Target: true},
			},
			ExampleYAML: fmt.Sprintf("listener_filters:\n  - name: %s\n    typed_config:\n      \"@type\": type.googleapis.com/%s", lf.CanonicalName, lf.FullName),
			Fallback:    "Non-canonical names preserve via `filter_name = \"...\"`. Filters without `typed_config` or with ECDS `config_discovery` use generic `listener_filter` form.",
		})
	}

	for _, al := range schema.Tier1ExtensionsByCategory(schema.ExtAccessLogger) {
		add(&SugarDoc{
			ID:      "access_log." + al.ShortName,
			Kind:    "unwrap",
			Tier:    "B",
			Badge:   "Unwraps Any",
			ELLName: fmt.Sprintf(`access_log %q`, al.ShortName),
			Summary: fmt.Sprintf("Expands short label `%q` into an [AccessLog](proto:envoy.config.accesslog.v3.AccessLog) with canonical `name = %q` and `typed_config` `Any` packing [%s](proto:%s).", al.ShortName, al.CanonicalName, shortProtoLeaf(al.FullName), al.FullName),
			Path: []SugarStep{
				{Field: "access_log[]", Type: "envoy.config.accesslog.v3.AccessLog", Note: fmt.Sprintf(`sets name = %q`, al.CanonicalName)},
				{Field: "typed_config", Type: al.FullName, Note: "Any wrapper", Target: true},
			},
			ExampleYAML: fmt.Sprintf("access_log:\n  - name: %s\n    typed_config:\n      \"@type\": type.googleapis.com/%s\n      ...", al.CanonicalName, al.FullName),
			Fallback:    "Outer `filter {}` and non-canonical `name`/`filter_name` are hoisted inside this block. Legacy deprecated `format`/`json_format` fields fall back to folded `access_log \"...\" typed ... {}`.",
		})
	}

	// Hoisted Locality attributes (3 entries)
	for _, lf := range []string{"region", "zone", "sub_zone"} {
		add(&SugarDoc{
			ID:      "locality." + lf,
			Kind:    "flatten",
			Tier:    "B",
			Badge:   "Flattens 2 levels",
			ELLName: lf,
			Summary: fmt.Sprintf("Hoists `core.Locality.%s` directly into `locality {}`, removing nested `locality: { %s: ... }` boilerplate.", lf, lf),
			Path: []SugarStep{
				{Field: "endpoints[]", Type: "envoy.config.endpoint.v3.LocalityLbEndpoints"},
				{Field: "locality", Type: "envoy.config.core.v3.Locality"},
				{Field: lf, Type: "envoy.config.core.v3.Locality", Target: true},
			},
			ExampleYAML: fmt.Sprintf("endpoints:\n  - locality:\n      %s: ...", lf),
		})
	}

	// Synthetic header mutation grouping blocks (2 entries)
	for _, hm := range []struct {
		id, title, addField, remField string
	}{
		{"headers.request", "request_headers", "request_headers_to_add", "request_headers_to_remove"},
		{"headers.response", "response_headers", "response_headers_to_add", "response_headers_to_remove"},
	} {
		add(&SugarDoc{
			ID:      hm.id,
			Kind:    "synthetic",
			Tier:    "C",
			Badge:   "Unifies 2 fields · 3 levels",
			Title:   hm.title,
			ELLName: hm.title,
			Summary: fmt.Sprintf("Synthetic ELL block unifying Envoy's split `%s` ([HeaderValueOption](proto:envoy.config.core.v3.HeaderValueOption).`header.{key, value}` + `append_action`) and `%s` into one block.", hm.addField, hm.remField),
			Path: []SugarStep{
				{Field: hm.addField + "[]", Type: "envoy.config.core.v3.HeaderValueOption", Note: "add {} → APPEND · set {} → OVERWRITE"},
				{Field: "header", Type: "envoy.config.core.v3.HeaderValue", Note: "{ key, value } flattened"},
				{Field: hm.remField + "[]", Note: "remove = [...]"},
			},
			Mappings: []SugarMap{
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

	// CircuitBreakers priority blocks (2 entries)
	for _, pr := range []struct {
		id, ell, prio string
	}{
		{"cb.default", "default", "DEFAULT"},
		{"cb.high", "high", "HIGH"},
	} {
		add(&SugarDoc{
			ID:      pr.id,
			Kind:    "flatten",
			Tier:    "B",
			Badge:   "Priority block",
			ELLName: pr.ell,
			Summary: fmt.Sprintf("Eliminates the `thresholds` list wrapper and automatically sets `priority = %s` on [CircuitBreakers.Thresholds](proto:envoy.config.cluster.v3.CircuitBreakers.Thresholds).", pr.prio),
			Path: []SugarStep{
				{Field: "circuit_breakers", Type: "envoy.config.cluster.v3.CircuitBreakers"},
				{Field: "thresholds[]", Type: "envoy.config.cluster.v3.CircuitBreakers.Thresholds", Note: "sets priority = " + pr.prio, Target: true},
			},
			ExampleYAML: fmt.Sprintf("circuit_breakers:\n  thresholds:\n    - priority: %s\n      ...", pr.prio),
		})
	}

	// HealthCheck oneof branch aliases (4 entries)
	for _, hc := range []struct {
		kw, field string
	}{
		{"http", "http_health_check"},
		{"tcp", "tcp_health_check"},
		{"grpc", "grpc_health_check"},
		{"custom", "custom_health_check"},
	} {
		add(&SugarDoc{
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

	return m
}
