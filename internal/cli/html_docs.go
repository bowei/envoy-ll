package cli

import (
	"encoding/json"
	"fmt"
	"html"
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/elldiff"
	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/protodocs"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

// loadProtoDocs loads the bundled Envoy/xDS/WKT docstring index and merges any
// additional --descriptor-set .pb files on top of it.
func loadProtoDocs(descriptorSets []string) (*protodocs.DocIndex, []diag.Diagnostic) {
	docs, err := protodocs.Bundled()
	if err != nil {
		return nil, []diag.Diagnostic{
			diag.Errorf(CodeLocalIO, diag.Span{}, "failed to load bundled proto docs: %v", err),
		}
	}
	for _, dsPath := range descriptorSets {
		overlay, dsErr := protodocs.ExtractFromDescriptorSetFile(dsPath, protodocs.ExtractOptions{})
		if dsErr != nil {
			return nil, []diag.Diagnostic{
				diag.Errorf(CodeLocalIO, diag.Span{}, "failed to load proto docs from %q: %v", dsPath, dsErr),
			}
		}
		docs = docs.Merge(overlay)
	}
	return docs, nil
}

// docRef identifies a protobuf symbol (message, message field, or enum/value)
// or an ELL language-level construct to attach to an HTML token via data-doc-*
// attributes.
type docRef struct {
	Type     string   // canonical proto message or enum full name
	Field    string   // optional field name on Type (when Type is a message)
	EnumVal  string   // optional enum value name on Type (when Type is an enum)
	Present  []string // sorted canonical proto field names set in this struct/field instance
	Lang     string   // ELL language-level construct key (e.g. "%type_alias", "%let", "typed", "sds")
	Sugar    string   // optional ELL sugar transformation ID (key into DocIndex.Sugars)
	SugarVal string   // optional compact instance payload for live expansion (e.g. "0.0.0.0:8443")
}

func (d docRef) isEmpty() bool {
	return d.Type == "" && d.Lang == "" && d.Sugar == ""
}

func (d docRef) isSugar() bool {
	return d.Sugar != "" || isSugarLang(d.Lang)
}

func langDocFor(name string) docRef {
	if _, ok := ellLanguageDocs[name]; ok {
		return docRef{Lang: name}
	}
	return docRef{}
}

// ellLanguageDocs holds documentation for ELL language-level constructs
// (directives, keywords/escape hatches, top-level attributes, and builtins).
var ellLanguageDocs = map[string]*protodocs.LangDoc{
	"%type_alias": {
		Name:     "%type_alias",
		Category: "directive",
		Syntax:   "%type_alias {\n  <alias> = \"<protobuf.package.prefix>\"\n}",
		Sugar:    "lang.type_alias",
		Doc: `Declares file-local shorthand aliases for Envoy protobuf package prefixes so [typed](lang:typed) blocks can reference messages concisely as ` + "`<alias>.<Message>`" + ` instead of full protobuf names or type URLs.

* Must appear at the top level of the file with no block labels.
* Aliases are scoped strictly to the current ` + "`.ell`" + ` file and cannot use ` + "`%let`" + ` variable references.
* Unused aliases emit a compiler warning; duplicate alias names in the same file are an error.

` + "```ell\n%type_alias {\n  core     = \"envoy.config.core.v3\"\n  ext_proc = \"envoy.extensions.filters.http.ext_proc.v3\"\n}\n\nfilter \"envoy.filters.http.ext_proc\" typed ext_proc.ExternalProcessor {\n  grpc_service.envoy_grpc.cluster_name = \"ext_proc_server\"\n}\n```",
	},
	"%let": {
		Name:     "%let",
		Category: "directive",
		Syntax:   "%let $<name> = <value_or_block_body>",
		Sugar:    "lang.let",
		Doc: `Declares a file-local named constant, expression, or reusable block body that can be referenced anywhere in the same file as ` + "`$<name>`" + `.

* **Value reference:** assign ` + "`$<name>`" + ` to any attribute or list/object entry (e.g., ` + "`dns_cache_config = $dns_cache_config`" + `).
* **Block-body reference:** pass ` + "`$<name>`" + ` in place of a ` + "`{ ... }`" + ` block body (e.g., ` + "`circuit_breakers $circuit_breakers`" + `).
* Strictly file-local, top-level only, and non-recursive (cycles are rejected; max expansion depth is 32).
* Expanded deterministically before lowering, so ` + "`%let`" + ` has zero runtime or wire-format footprint in the compiled Envoy xDS config.

` + "```ell\n%let $cb = {\n  default {\n    max_connections = 65536\n  }\n}\n\ncluster \"backend\" {\n  circuit_breakers $cb\n}\n```",
	},
	"envoy_api": {
		Name:     "envoy_api",
		Category: "attribute",
		Syntax:   `envoy_api = "v3"`,
		Doc: `Optional top-level header attribute declaring the target Envoy xDS API version for the file.

Currently ELL targets Envoy xDS ` + "`\"v3\"`" + ` exclusively (defaults to ` + "`\"v3\"`" + ` when omitted).`,
	},
	"typed": {
		Name:     "typed",
		Category: "keyword",
		Syntax:   `typed <alias.Message | "full.proto.Name"> { ... }`,
		Doc: `Tier-2 schema-driven protobuf message block. Compiles and decompiles any Envoy v3 protobuf type registered in ` + "`go-control-plane`" + ` (or supplied via ` + "`--descriptor-set`" + `) using runtime ` + "`protoreflect`" + ` validation.

* Packs automatically into ` + "[google.protobuf.Any](proto:google.protobuf.Any)" + ` when used in ` + "`typed_config`" + `, ` + "`typed_per_filter_config`" + `, or folded filter headers (` + "`filter \"...\" typed ...`" + `).
* Accepts either a qualified identifier using an alias from [%type_alias](lang:%type_alias) (e.g., ` + "`typed core.ConfigSource { ... }`" + `) or a quoted full proto name / type URL.
* Supports ELL duration (` + "`5s`" + `), byte-size (` + "`1MiB`" + `), bare enum identifiers, dotted keys, and [%let](lang:%let) body references.`,
	},
	"any": {
		Name:     "any",
		Category: "keyword",
		Syntax:   `any "<type_url>" { ... }`,
		Doc: `Tier-3 lossless escape hatch for a structured JSON/YAML ` + "[google.protobuf.Any](proto:google.protobuf.Any)" + ` payload whose protobuf type is not registered in the built-in Envoy v3 schema or any ` + "`--descriptor-set`" + `.

Preserves the exact ` + "`@type`" + ` URL and structured fields across decompile/compile round-trips without silently dropping unknown extension configs. Pass ` + "`--descriptor-set <file.pb>`" + ` to promote an unregistered type to a schema-checked [typed](lang:typed) block.`,
	},
	"any_raw": {
		Name:     "any_raw",
		Category: "keyword",
		Syntax:   "any_raw \"<type_url>\" {\n  value_base64 = \"<base64_wire_bytes>\"\n}",
		Doc: `Tier-3 lossless binary escape hatch for an unregistered ` + "[google.protobuf.Any](proto:google.protobuf.Any)" + ` payload received in binary wire format (e.g., from gRPC ADS).

Stores the raw serialized protobuf bytes in ` + "`value_base64`" + ` so binary round-trips remain lossless even without a matching ` + "`--descriptor-set`" + `.`,
	},
	"raw": {
		Name:     "raw",
		Category: "keyword",
		Syntax:   "raw {\n  <proto_snake_case_field> = <value>\n}",
		Doc: `Tier-3 pass-through escape hatch usable inside any Tier-1 or Tier-2 block to set canonical Envoy protobuf ` + "`snake_case`" + ` fields directly without colliding with ELL Tier-1 sugared fields.

* Merges non-overlapping fields recursively onto the enclosing protobuf message.
* Colliding with a field or active ` + "`oneof`" + ` already populated by the enclosing Tier-1 block is a compile error (never a silent overwrite).`,
	},
	"unknown_fields": {
		Name:     "unknown_fields",
		Category: "keyword",
		Syntax:   "unknown_fields {\n  field { number = <int> wire_type = <int> data_base64 = \"<b64>\" }\n}",
		Doc:      `Tier-3 wire-level escape hatch preserving unrecognized binary protobuf fields (including repeated occurrences and wire order) on any Tier-1 or Tier-2 block across round-trips.`,
	},
	"sds": {
		Name:     "sds",
		Category: "builtin",
		Syntax:   `sds("<secret_name>"[, typed core.ConfigSource { ... }])`,
		Sugar:    "lang.sds",
		Doc: `Constructs an Envoy Secret Discovery Service reference ([SdsSecretConfig](proto:envoy.extensions.transport_sockets.tls.v3.SdsSecretConfig)).

* **1 argument:** ` + "`sds(\"cert_name\")`" + ` references a secret by name using Envoy's default ADS/inline SDS config.
* **2 arguments:** passes an explicit [ConfigSource](proto:envoy.config.core.v3.ConfigSource) via a [typed](lang:typed) block (e.g., ` + "`path_config_source`" + ` or ` + "`api_config_source`" + `).`,
	},
	"file": {
		Name:     "file",
		Category: "builtin",
		Syntax:   `file("<path>")`,
		Sugar:    "lang.file",
		Doc:      `Constructs an Envoy [DataSource](proto:envoy.config.core.v3.DataSource) reading content from a local filesystem path (` + "`filename`" + `).`,
	},
	"inline": {
		Name:     "inline",
		Category: "builtin",
		Syntax:   `inline("<text>")`,
		Sugar:    "lang.inline",
		Doc:      `Constructs an Envoy [DataSource](proto:envoy.config.core.v3.DataSource) with UTF-8 string content (` + "`inline_string`" + `).`,
	},
	"inline_bytes": {
		Name:     "inline_bytes",
		Category: "builtin",
		Syntax:   `inline_bytes("<base64>")`,
		Sugar:    "lang.inline_bytes",
		Doc:      `Constructs an Envoy [DataSource](proto:envoy.config.core.v3.DataSource) with base64-encoded binary content (` + "`inline_bytes`" + `).`,
	},
	"env": {
		Name:     "env",
		Category: "builtin",
		Syntax:   `env("<VAR_NAME>")`,
		Sugar:    "lang.env",
		Doc:      `Constructs an Envoy [DataSource](proto:envoy.config.core.v3.DataSource) reading content from an environment variable (` + "`environment_variable`" + `).`,
	},
	"enum": {
		Name:     "enum",
		Category: "builtin",
		Syntax:   `enum(<int32>)`,
		Doc:      `Explicit numeric enum literal used as an open-enum fallback when an Envoy protobuf enum carries an integer value not defined in the compiled proto schema.`,
	},
}

// tier1TopBlockTypes maps top-level ELL block keywords to canonical Envoy v3 message names.
var tier1TopBlockTypes = map[string]string{
	"bootstrap":    "envoy.config.bootstrap.v3.Bootstrap",
	"listener":     "envoy.config.listener.v3.Listener",
	"cluster":      "envoy.config.cluster.v3.Cluster",
	"route_config": "envoy.config.route.v3.RouteConfiguration",
	"endpoints":    "envoy.config.endpoint.v3.ClusterLoadAssignment",
	"secret":       "envoy.extensions.transport_sockets.tls.v3.Secret",
}

// accessLogLabelTypes maps ELL Tier-1 access_log short-name labels to their
// concrete Envoy v3 access logger config message.
var accessLogLabelTypes = map[string]string{
	"file":   "envoy.extensions.access_loggers.file.v3.FileAccessLog",
	"stdout": "envoy.extensions.access_loggers.stream.v3.StdoutAccessLog",
	"stderr": "envoy.extensions.access_loggers.stream.v3.StderrAccessLog",
}

// tier1ChildBlockTypes maps (parentMessageFullName, childBlockKeyword) to
// canonical Envoy v3 message names for ELL Tier-1 sugared child blocks.
var tier1ChildBlockTypes = map[string]map[string]string{
	"envoy.config.bootstrap.v3.Bootstrap": {
		"node":                "envoy.config.core.v3.Node",
		"admin":               "envoy.config.bootstrap.v3.Admin",
		"dynamic_resources":   "envoy.config.bootstrap.v3.Bootstrap.DynamicResources",
		"layered_runtime":     "envoy.config.bootstrap.v3.LayeredRuntime",
		"overload_manager":    "envoy.config.overload.v3.OverloadManager",
		"stats_sink":          "envoy.config.metrics.v3.StatsSink",
		"bootstrap_extension": "envoy.config.core.v3.TypedExtensionConfig",
		"listener":            "envoy.config.listener.v3.Listener",
		"cluster":             "envoy.config.cluster.v3.Cluster",
		"secret":              "envoy.extensions.transport_sockets.tls.v3.Secret",
	},
	"envoy.config.core.v3.Node": {
		"locality": "envoy.config.core.v3.Locality",
	},
	"envoy.config.bootstrap.v3.Admin": {
		"address":    "envoy.config.core.v3.Address",
		"access_log": "envoy.config.accesslog.v3.AccessLog",
	},
	"envoy.config.core.v3.Address": {
		"socket_address": "envoy.config.core.v3.SocketAddress",
		"pipe":           "envoy.config.core.v3.Pipe",
		"envoy_internal": "envoy.config.core.v3.EnvoyInternalAddress",
	},
	"envoy.config.listener.v3.Listener": {
		"address":              "envoy.config.core.v3.Address",
		"additional_address":   "envoy.config.listener.v3.AdditionalAddress",
		"internal_listener":    "envoy.config.listener.v3.Listener.InternalListenerConfig",
		"filter_chain":         "envoy.config.listener.v3.FilterChain",
		"default_filter_chain": "envoy.config.listener.v3.FilterChain",
		"listener_filter":      "envoy.config.listener.v3.ListenerFilter",
		"tls_inspector":        "envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector",
		"http_inspector":       "envoy.extensions.filters.listener.http_inspector.v3.HttpInspector",
		"proxy_protocol":       "envoy.extensions.filters.listener.proxy_protocol.v3.ProxyProtocol",
		"access_log":           "envoy.config.accesslog.v3.AccessLog",
	},
	"envoy.config.listener.v3.FilterChain": {
		"match":                   "envoy.config.listener.v3.FilterChainMatch",
		"tls":                     "envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext",
		"transport_socket":        "envoy.config.core.v3.TransportSocket",
		"http_connection_manager": "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager",
		"tcp_proxy":               "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy",
		"network_filter":          "envoy.config.listener.v3.Filter",
		"filter":                  "envoy.config.listener.v3.Filter",
	},
	"envoy.config.listener.v3.FilterChainMatch": {
		"prefix_range":        "envoy.config.core.v3.CidrRange",
		"source_prefix_range": "envoy.config.core.v3.CidrRange",
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {
		"route_config":                 "envoy.config.route.v3.RouteConfiguration",
		"rds":                          "envoy.extensions.filters.network.http_connection_manager.v3.Rds",
		"access_log":                   "envoy.config.accesslog.v3.AccessLog",
		"http_filters":                 "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter",
		"upgrade_config":               "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.UpgradeConfig",
		"common_http_protocol_options": "envoy.config.core.v3.HttpProtocolOptions",
		"http2_protocol_options":       "envoy.config.core.v3.Http2ProtocolOptions",
		"tracing":                      "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.Tracing",
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.Tracing": {
		"provider": "envoy.config.trace.v3.Tracing.Http",
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter": {
		"filter":          "envoy.extensions.filters.network.http_connection_manager.v3.HttpFilter",
		"router":          "envoy.extensions.filters.http.router.v3.Router",
		"cors":            "envoy.extensions.filters.http.cors.v3.Cors",
		"rbac":            "envoy.extensions.filters.http.rbac.v3.RBAC",
		"ext_authz":       "envoy.extensions.filters.http.ext_authz.v3.ExtAuthz",
		"jwt_authn":       "envoy.extensions.filters.http.jwt_authn.v3.JwtAuthentication",
		"local_ratelimit": "envoy.extensions.filters.http.local_ratelimit.v3.LocalRateLimit",
		"lua":             "envoy.extensions.filters.http.lua.v3.Lua",
		"compressor":      "envoy.extensions.filters.http.compressor.v3.Compressor",
		"fault":           "envoy.extensions.filters.http.fault.v3.HTTPFault",
		"health_check":    "envoy.extensions.filters.http.health_check.v3.HealthCheck",
		"grpc_web":        "envoy.extensions.filters.http.grpc_web.v3.GrpcWeb",
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy": {
		"access_log":        "envoy.config.accesslog.v3.AccessLog",
		"weighted_clusters": "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster",
		"weighted_cluster":  "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster",
		"tunneling_config":  "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.TunnelingConfig",
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster": {
		"cluster": "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.WeightedCluster.ClusterWeight",
	},
	"envoy.config.accesslog.v3.AccessLog": {
		"file":       "envoy.extensions.access_loggers.file.v3.FileAccessLog",
		"stdout":     "envoy.extensions.access_loggers.stream.v3.StdoutAccessLog",
		"stderr":     "envoy.extensions.access_loggers.stream.v3.StderrAccessLog",
		"log_format": "envoy.config.core.v3.SubstitutionFormatString",
		"filter":     "envoy.config.accesslog.v3.AccessLogFilter",
	},
	"envoy.extensions.access_loggers.file.v3.FileAccessLog": {
		"log_format": "envoy.config.core.v3.SubstitutionFormatString",
		"filter":     "envoy.config.accesslog.v3.AccessLogFilter",
	},
	"envoy.extensions.access_loggers.stream.v3.StdoutAccessLog": {
		"log_format": "envoy.config.core.v3.SubstitutionFormatString",
		"filter":     "envoy.config.accesslog.v3.AccessLogFilter",
	},
	"envoy.extensions.access_loggers.stream.v3.StderrAccessLog": {
		"log_format": "envoy.config.core.v3.SubstitutionFormatString",
		"filter":     "envoy.config.accesslog.v3.AccessLogFilter",
	},
	"envoy.config.route.v3.RouteConfiguration": {
		"virtual_host": "envoy.config.route.v3.VirtualHost",
	},
	"envoy.config.route.v3.VirtualHost": {
		"route":        "envoy.config.route.v3.Route",
		"cors":         "envoy.config.route.v3.CorsPolicy",
		"retry_policy": "envoy.config.route.v3.RetryPolicy",
	},
	"envoy.config.route.v3.Route": {
		"match":             "envoy.config.route.v3.RouteMatch",
		"forward":           "envoy.config.route.v3.RouteAction",
		"redirect":          "envoy.config.route.v3.RedirectAction",
		"direct_response":   "envoy.config.route.v3.DirectResponseAction",
		"weighted_clusters": "envoy.config.route.v3.WeightedCluster",
		"retry_policy":      "envoy.config.route.v3.RetryPolicy",
	},
	"envoy.config.route.v3.RouteMatch": {
		"header":          "envoy.config.route.v3.HeaderMatcher",
		"query_param":     "envoy.config.route.v3.QueryParameterMatcher",
		"query_parameter": "envoy.config.route.v3.QueryParameterMatcher",
		"connect_matcher": "envoy.config.route.v3.RouteMatch.ConnectMatcher",
		"grpc":            "envoy.config.route.v3.RouteMatch.GrpcRouteMatchOptions",
	},
	"envoy.config.route.v3.RouteAction": {
		"weighted_cluster":  "envoy.config.route.v3.WeightedCluster",
		"weighted_clusters": "envoy.config.route.v3.WeightedCluster",
		"retry_policy":      "envoy.config.route.v3.RetryPolicy",
		"upgrade_config":    "envoy.config.route.v3.RouteAction.UpgradeConfig",
	},
	"envoy.config.route.v3.RouteAction.UpgradeConfig": {
		"connect_config": "envoy.config.route.v3.RouteAction.UpgradeConfig.ConnectConfig",
	},
	"envoy.config.route.v3.WeightedCluster": {
		"cluster": "envoy.config.route.v3.WeightedCluster.ClusterWeight",
	},
	"envoy.config.cluster.v3.Cluster": {
		"tls":                       "envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext",
		"transport_socket":          "envoy.config.core.v3.TransportSocket",
		"circuit_breakers":          "envoy.config.cluster.v3.CircuitBreakers",
		"outlier_detection":         "envoy.config.cluster.v3.OutlierDetection",
		"health_check":              "envoy.config.core.v3.HealthCheck",
		"endpoints":                 "envoy.config.endpoint.v3.ClusterLoadAssignment",
		"eds":                       "envoy.config.cluster.v3.Cluster.EdsClusterConfig",
		"http2":                     "envoy.config.core.v3.Http2ProtocolOptions",
		"cluster_type":              "envoy.config.cluster.v3.Cluster.CustomClusterType",
		"upstream_http":             "envoy.extensions.upstreams.http.v3.HttpProtocolOptions",
		"upstream_protocol_options": "envoy.extensions.upstreams.http.v3.HttpProtocolOptions",
		"protocol_option":           "envoy.extensions.upstreams.http.v3.HttpProtocolOptions",
	},
	"envoy.config.cluster.v3.CircuitBreakers": {
		"default":   "envoy.config.cluster.v3.CircuitBreakers.Thresholds",
		"high":      "envoy.config.cluster.v3.CircuitBreakers.Thresholds",
		"threshold": "envoy.config.cluster.v3.CircuitBreakers.Thresholds",
	},
	"envoy.config.core.v3.HealthCheck": {
		"http":   "envoy.config.core.v3.HealthCheck.HttpHealthCheck",
		"tcp":    "envoy.config.core.v3.HealthCheck.TcpHealthCheck",
		"grpc":   "envoy.config.core.v3.HealthCheck.GrpcHealthCheck",
		"custom": "envoy.config.core.v3.HealthCheck.CustomHealthCheck",
	},
	"envoy.config.endpoint.v3.ClusterLoadAssignment": {
		"locality": "envoy.config.endpoint.v3.LocalityLbEndpoints",
		"policy":   "envoy.config.endpoint.v3.ClusterLoadAssignment.Policy",
	},
	"envoy.config.endpoint.v3.LocalityLbEndpoints": {
		"endpoint": "envoy.config.endpoint.v3.LbEndpoint",
	},
	"envoy.config.endpoint.v3.LbEndpoint": {
		"address":  "envoy.config.core.v3.Address",
		"metadata": "envoy.config.core.v3.Metadata",
	},
	"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext": {
		"certificate":                 "envoy.extensions.transport_sockets.tls.v3.TlsCertificate",
		"tls_certificate":             "envoy.extensions.transport_sockets.tls.v3.TlsCertificate",
		"validation":                  "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext",
		"validation_context":          "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext",
		"combined_validation_context": "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext.CombinedCertificateValidationContext",
		"common_tls_context":          "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext",
		"session_ticket_keys":         "envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys",
	},
	"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext": {
		"certificate":                 "envoy.extensions.transport_sockets.tls.v3.TlsCertificate",
		"tls_certificate":             "envoy.extensions.transport_sockets.tls.v3.TlsCertificate",
		"validation":                  "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext",
		"validation_context":          "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext",
		"combined_validation_context": "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext.CombinedCertificateValidationContext",
		"common_tls_context":          "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext",
	},
	"envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext": {
		"match_typed_subject_alt_name":  "envoy.extensions.transport_sockets.tls.v3.SubjectAltNameMatcher",
		"match_typed_subject_alt_names": "envoy.extensions.transport_sockets.tls.v3.SubjectAltNameMatcher",
	},
	"envoy.extensions.transport_sockets.tls.v3.Secret": {
		"certificate":         "envoy.extensions.transport_sockets.tls.v3.TlsCertificate",
		"tls_certificate":     "envoy.extensions.transport_sockets.tls.v3.TlsCertificate",
		"validation":          "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext",
		"validation_context":  "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext",
		"session_ticket_keys": "envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys",
		"generic_secret":      "envoy.extensions.transport_sockets.tls.v3.GenericSecret",
	},
}

// tier1AttrFieldTargets maps (enclosingMessageType, ellAttributeKey) to the
// canonical protobuf (message, field) target for ELL Tier-1 sugared or flattened
// attributes (e.g., tls.alpn_protocols -> CommonTlsContext.alpn_protocols,
// address.ip -> SocketAddress.address, route.match.exact -> RouteMatch.path).
var tier1AttrFieldTargets = map[string]map[string]docRef{
	"envoy.config.listener.v3.Listener": {
		"per_connection_buffer_limit": {Type: "envoy.config.listener.v3.Listener", Field: "per_connection_buffer_limit_bytes"},
		"additional_address":          {Type: "envoy.config.listener.v3.Listener", Field: "additional_addresses"},
	},
	"envoy.config.cluster.v3.Cluster": {
		"per_connection_buffer_limit": {Type: "envoy.config.cluster.v3.Cluster", Field: "per_connection_buffer_limit_bytes"},
		"custom_cluster_type":         {Type: "envoy.config.cluster.v3.Cluster", Field: "cluster_type"},
	},
	"envoy.config.core.v3.Address": {
		"ip":            {Type: "envoy.config.core.v3.SocketAddress", Field: "address"},
		"address":       {Type: "envoy.config.core.v3.SocketAddress", Field: "address"},
		"port":          {Type: "envoy.config.core.v3.SocketAddress", Field: "port_value"},
		"port_value":    {Type: "envoy.config.core.v3.SocketAddress", Field: "port_value"},
		"named_port":    {Type: "envoy.config.core.v3.SocketAddress", Field: "named_port"},
		"ipv4_compat":   {Type: "envoy.config.core.v3.SocketAddress", Field: "ipv4_compat"},
		"protocol":      {Type: "envoy.config.core.v3.SocketAddress", Field: "protocol"},
		"resolver_name": {Type: "envoy.config.core.v3.SocketAddress", Field: "resolver_name"},
	},
	"envoy.config.route.v3.RouteMatch": {
		"exact": {Type: "envoy.config.route.v3.RouteMatch", Field: "path"},
		"regex": {Type: "envoy.config.route.v3.RouteMatch", Field: "safe_regex"},
	},
	"envoy.config.route.v3.RouteAction": {
		"host_rewrite": {Type: "envoy.config.route.v3.RouteAction", Field: "host_rewrite_literal"},
	},
	"envoy.config.endpoint.v3.LocalityLbEndpoints": {
		"region":   {Type: "envoy.config.core.v3.Locality", Field: "region"},
		"zone":     {Type: "envoy.config.core.v3.Locality", Field: "zone"},
		"sub_zone": {Type: "envoy.config.core.v3.Locality", Field: "sub_zone"},
		"weight":   {Type: "envoy.config.endpoint.v3.LocalityLbEndpoints", Field: "load_balancing_weight"},
	},
	"envoy.config.endpoint.v3.LbEndpoint": {
		"weight":   {Type: "envoy.config.endpoint.v3.LbEndpoint", Field: "load_balancing_weight"},
		"hostname": {Type: "envoy.config.endpoint.v3.Endpoint", Field: "hostname"},
		"address":  {Type: "envoy.config.endpoint.v3.Endpoint", Field: "address"},
	},
	"envoy.extensions.transport_sockets.tls.v3.TlsCertificate": {
		"chain": {Type: "envoy.extensions.transport_sockets.tls.v3.TlsCertificate", Field: "certificate_chain"},
	},
	"envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys": {
		"key": {Type: "envoy.extensions.transport_sockets.tls.v3.TlsSessionTicketKeys", Field: "keys"},
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {
		"filter_name": {Type: "envoy.config.listener.v3.Filter", Field: "name"},
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy": {
		"filter_name": {Type: "envoy.config.listener.v3.Filter", Field: "name"},
	},
	"envoy.extensions.access_loggers.file.v3.FileAccessLog": {
		"name":         {Type: "envoy.config.accesslog.v3.AccessLog", Field: "name"},
		"filter_name":  {Type: "envoy.config.accesslog.v3.AccessLog", Field: "name"},
		"filter":       {Type: "envoy.config.accesslog.v3.AccessLog", Field: "filter"},
		"typed_config": {Type: "envoy.config.accesslog.v3.AccessLog", Field: "typed_config"},
	},
	"envoy.extensions.access_loggers.stream.v3.StdoutAccessLog": {
		"name":         {Type: "envoy.config.accesslog.v3.AccessLog", Field: "name"},
		"filter_name":  {Type: "envoy.config.accesslog.v3.AccessLog", Field: "name"},
		"filter":       {Type: "envoy.config.accesslog.v3.AccessLog", Field: "filter"},
		"typed_config": {Type: "envoy.config.accesslog.v3.AccessLog", Field: "typed_config"},
	},
	"envoy.extensions.access_loggers.stream.v3.StderrAccessLog": {
		"name":         {Type: "envoy.config.accesslog.v3.AccessLog", Field: "name"},
		"filter_name":  {Type: "envoy.config.accesslog.v3.AccessLog", Field: "name"},
		"filter":       {Type: "envoy.config.accesslog.v3.AccessLog", Field: "filter"},
		"typed_config": {Type: "envoy.config.accesslog.v3.AccessLog", Field: "typed_config"},
	},
	"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext": {
		"name":             {Type: "envoy.config.core.v3.TransportSocket", Field: "name"},
		"socket_name":      {Type: "envoy.config.core.v3.TransportSocket", Field: "name"},
		"alpn_protocols":   {Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "alpn_protocols"},
		"certificate_sds":  {Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "tls_certificate_sds_secret_configs"},
		"certificates_sds": {Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "tls_certificate_sds_secret_configs"},
		"validation_sds":   {Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "validation_context_sds_secret_config"},
		"min_version":      {Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "tls_minimum_protocol_version"},
		"max_version":      {Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "tls_maximum_protocol_version"},
		"cipher_suites":    {Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "cipher_suites"},
	},
	"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext": {
		"name":             {Type: "envoy.config.core.v3.TransportSocket", Field: "name"},
		"socket_name":      {Type: "envoy.config.core.v3.TransportSocket", Field: "name"},
		"alpn_protocols":   {Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "alpn_protocols"},
		"certificate_sds":  {Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "tls_certificate_sds_secret_configs"},
		"certificates_sds": {Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "tls_certificate_sds_secret_configs"},
		"validation_sds":   {Type: "envoy.extensions.transport_sockets.tls.v3.CommonTlsContext", Field: "validation_context_sds_secret_config"},
		"min_version":      {Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "tls_minimum_protocol_version"},
		"max_version":      {Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "tls_maximum_protocol_version"},
		"cipher_suites":    {Type: "envoy.extensions.transport_sockets.tls.v3.TlsParameters", Field: "cipher_suites"},
	},
}

// tier1ChildBlockFieldNames maps (parentMessageType, childBlockKeyword) to the
// canonical protobuf field name on parentMessageType that the child block
// populates. Used to compute which fields of a struct are set in a given block.
var tier1ChildBlockFieldNames = map[string]map[string]string{
	"envoy.config.bootstrap.v3.Bootstrap": {
		"node":                "node",
		"admin":               "admin",
		"dynamic_resources":   "dynamic_resources",
		"layered_runtime":     "layered_runtime",
		"overload_manager":    "overload_manager",
		"stats_sink":          "stats_sinks",
		"bootstrap_extension": "bootstrap_extensions",
		"listener":            "static_resources",
		"cluster":             "static_resources",
		"secret":              "static_resources",
	},
	"envoy.config.core.v3.Node": {
		"locality": "locality",
	},
	"envoy.config.bootstrap.v3.Admin": {
		"address":    "address",
		"access_log": "access_log",
	},
	"envoy.config.core.v3.Address": {
		"socket_address": "socket_address",
		"pipe":           "pipe",
		"envoy_internal": "envoy_internal_address",
	},
	"envoy.config.listener.v3.Listener": {
		"address":              "address",
		"additional_address":   "additional_addresses",
		"internal_listener":    "internal_listener",
		"filter_chain":         "filter_chains",
		"default_filter_chain": "default_filter_chain",
		"listener_filter":      "listener_filters",
		"tls_inspector":        "listener_filters",
		"http_inspector":       "listener_filters",
		"proxy_protocol":       "listener_filters",
		"access_log":           "access_log",
	},
	"envoy.config.listener.v3.FilterChain": {
		"match":                   "filter_chain_match",
		"tls":                     "transport_socket",
		"transport_socket":        "transport_socket",
		"http_connection_manager": "filters",
		"tcp_proxy":               "filters",
		"network_filter":          "filters",
		"filter":                  "filters",
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {
		"route_config":                 "route_config",
		"rds":                          "rds",
		"access_log":                   "access_log",
		"http_filters":                 "http_filters",
		"upgrade_config":               "upgrade_configs",
		"common_http_protocol_options": "common_http_protocol_options",
		"http2_protocol_options":       "http2_protocol_options",
		"tracing":                      "tracing",
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy": {
		"access_log":        "access_log",
		"weighted_clusters": "weighted_clusters",
		"tunneling_config":  "tunneling_config",
	},
	"envoy.config.route.v3.RouteConfiguration": {
		"virtual_host": "virtual_hosts",
	},
	"envoy.config.route.v3.VirtualHost": {
		"route":        "routes",
		"cors":         "cors",
		"retry_policy": "retry_policy",
	},
	"envoy.config.route.v3.Route": {
		"match":           "match",
		"forward":         "route",
		"redirect":        "redirect",
		"direct_response": "direct_response",
	},
	"envoy.config.route.v3.RouteMatch": {
		"header":          "headers",
		"query_param":     "query_parameters",
		"query_parameter": "query_parameters",
		"connect_matcher": "connect_matcher",
		"grpc":            "grpc",
	},
	"envoy.config.route.v3.RouteAction": {
		"weighted_cluster":  "weighted_clusters",
		"weighted_clusters": "weighted_clusters",
		"retry_policy":      "retry_policy",
		"upgrade_config":    "upgrade_configs",
	},
	"envoy.config.route.v3.RouteAction.UpgradeConfig": {
		"connect_config": "connect_config",
	},
	"envoy.config.route.v3.WeightedCluster": {
		"cluster": "clusters",
	},
	"envoy.config.cluster.v3.Cluster": {
		"tls":                       "transport_socket",
		"transport_socket":          "transport_socket",
		"circuit_breakers":          "circuit_breakers",
		"outlier_detection":         "outlier_detection",
		"health_check":              "health_checks",
		"endpoints":                 "load_assignment",
		"eds":                       "eds_cluster_config",
		"http2":                     "http2_protocol_options",
		"cluster_type":              "cluster_type",
		"upstream_http":             "typed_extension_protocol_options",
		"upstream_protocol_options": "typed_extension_protocol_options",
		"protocol_option":           "typed_extension_protocol_options",
	},
	"envoy.config.cluster.v3.CircuitBreakers": {
		"default":   "thresholds",
		"high":      "thresholds",
		"threshold": "thresholds",
	},
	"envoy.config.core.v3.HealthCheck": {
		"http":   "http_health_check",
		"tcp":    "tcp_health_check",
		"grpc":   "grpc_health_check",
		"custom": "custom_health_check",
	},
	"envoy.config.endpoint.v3.ClusterLoadAssignment": {
		"locality": "endpoints",
		"policy":   "policy",
	},
	"envoy.config.endpoint.v3.LocalityLbEndpoints": {
		"endpoint": "lb_endpoints",
	},
	"envoy.config.endpoint.v3.LbEndpoint": {
		"address":  "endpoint",
		"metadata": "metadata",
	},
	"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext": {
		"certificate":                 "common_tls_context",
		"tls_certificate":             "common_tls_context",
		"validation":                  "common_tls_context",
		"validation_context":          "common_tls_context",
		"combined_validation_context": "common_tls_context",
		"common_tls_context":          "common_tls_context",
		"session_ticket_keys":         "session_ticket_keys",
	},
	"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext": {
		"certificate":                 "common_tls_context",
		"tls_certificate":             "common_tls_context",
		"validation":                  "common_tls_context",
		"validation_context":          "common_tls_context",
		"combined_validation_context": "common_tls_context",
		"common_tls_context":          "common_tls_context",
	},
	"envoy.config.listener.v3.FilterChainMatch": {
		"prefix_range":        "prefix_ranges",
		"source_prefix_range": "source_prefix_ranges",
	},
	"envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext": {
		"match_typed_subject_alt_name":  "match_typed_subject_alt_names",
		"match_typed_subject_alt_names": "match_typed_subject_alt_names",
	},
	"envoy.extensions.transport_sockets.tls.v3.Secret": {
		"certificate":         "tls_certificate",
		"tls_certificate":     "tls_certificate",
		"validation":          "validation_context",
		"validation_context":  "validation_context",
		"session_ticket_keys": "session_ticket_keys",
		"generic_secret":      "generic_secret",
	},
}

// tier1FlattenedOwnerField maps (enclosingMessageType, flattenedSubMessageType)
// to the canonical field on enclosingMessageType that owns the submessage
// (e.g., Address.ip -> SocketAddress.address contributes "socket_address" to Address).
var tier1FlattenedOwnerField = map[string]map[string]string{
	"envoy.config.core.v3.Address": {
		"envoy.config.core.v3.SocketAddress": "socket_address",
	},
	"envoy.config.endpoint.v3.LocalityLbEndpoints": {
		"envoy.config.core.v3.Locality": "locality",
	},
	"envoy.config.endpoint.v3.LbEndpoint": {
		"envoy.config.endpoint.v3.Endpoint": "endpoint",
	},
	"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext": {
		"envoy.extensions.transport_sockets.tls.v3.CommonTlsContext": "common_tls_context",
		"envoy.extensions.transport_sockets.tls.v3.TlsParameters":    "common_tls_context",
	},
	"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext": {
		"envoy.extensions.transport_sockets.tls.v3.CommonTlsContext": "common_tls_context",
		"envoy.extensions.transport_sockets.tls.v3.TlsParameters":    "common_tls_context",
	},
}

// collectPresentFieldsInItems returns the sorted list of canonical protobuf
// field names on msgType that are populated by items (including through `raw {}`
// blocks and `%let` body references).
func collectPresentFieldsInItems(
	docs *protodocs.DocIndex,
	msgType string,
	items []syntax.Item,
	letDecls map[string]*syntax.LetDecl,
) []string {
	if docs == nil || msgType == "" || len(items) == 0 {
		return nil
	}
	md := docs.Messages[msgType]
	if md == nil {
		return nil
	}
	seen := make(map[string]bool)
	visitedLets := make(map[string]bool)
	collectItemsInto(docs, msgType, md, items, letDecls, visitedLets, seen)
	return sortedTrueKeys(seen)
}

func collectItemsInto(
	docs *protodocs.DocIndex,
	msgType string,
	md *protodocs.MessageDoc,
	items []syntax.Item,
	letDecls map[string]*syntax.LetDecl,
	visitedLets map[string]bool,
	seen map[string]bool,
) {
	for _, item := range items {
		switch it := item.(type) {
		case *syntax.Attribute:
			refs, _, _ := resolveFieldChain(docs, msgType, it.KeyName())
			if len(refs) > 0 && refs[0].Field != "" {
				if refs[0].Type == msgType && md.Fields[refs[0].Field] != nil {
					seen[refs[0].Field] = true
				} else if owners, ok := tier1FlattenedOwnerField[msgType]; ok {
					if ownerField := owners[refs[0].Type]; ownerField != "" && md.Fields[ownerField] != nil {
						seen[ownerField] = true
					}
				}
			}
		case *syntax.Block:
			if it.Type.Kind == syntax.TokenDirective {
				continue
			}
			raw := it.Type.Raw
			if raw == "raw" {
				if !it.BodyRef.IsZero() {
					collectLetRefInto(docs, msgType, md, syntax.VarName(it.BodyRef), letDecls, visitedLets, seen)
				} else {
					collectItemsInto(docs, msgType, md, it.Items, letDecls, visitedLets, seen)
				}
				continue
			}
			if raw == "request_headers" || raw == "response_headers" {
				prefix := "request_headers_to_"
				if raw == "response_headers" {
					prefix = "response_headers_to_"
				}
				for _, child := range it.Items {
					switch ch := child.(type) {
					case *syntax.Block:
						if ch.Type.Raw == "add" || ch.Type.Raw == "set" || ch.Type.Raw == "header" {
							if md.Fields[prefix+"add"] != nil {
								seen[prefix+"add"] = true
							}
						}
					case *syntax.Attribute:
						if ch.KeyName() == "remove" && md.Fields[prefix+"remove"] != nil {
							seen[prefix+"remove"] = true
						}
					}
				}
				continue
			}
			if fields, ok := tier1ChildBlockFieldNames[msgType]; ok {
				if fn := fields[raw]; fn != "" && md.Fields[fn] != nil {
					seen[fn] = true
					continue
				}
			}
			if md.Fields[raw] != nil {
				seen[raw] = true
			}
		}
	}
}

// collectPresentFieldsInExpr returns the sorted list of canonical protobuf
// field names on msgType populated by expr (following `%let` references,
// BlockBodyExpr, ObjectExpr, InlineBlockExpr, and ListExpr elements).
func collectPresentFieldsInExpr(
	docs *protodocs.DocIndex,
	msgType string,
	isMap bool,
	expr syntax.Expr,
	letDecls map[string]*syntax.LetDecl,
) []string {
	if docs == nil || msgType == "" || expr == nil {
		return nil
	}
	md := docs.Messages[msgType]
	if md == nil {
		return nil
	}
	seen := make(map[string]bool)
	visitedLets := make(map[string]bool)
	collectExprInto(docs, msgType, md, isMap, expr, letDecls, visitedLets, seen)
	return sortedTrueKeys(seen)
}

func collectLetRefInto(
	docs *protodocs.DocIndex,
	msgType string,
	md *protodocs.MessageDoc,
	varName string,
	letDecls map[string]*syntax.LetDecl,
	visitedLets map[string]bool,
	seen map[string]bool,
) {
	if varName == "" || visitedLets[varName] || letDecls == nil {
		return
	}
	ld := letDecls[varName]
	if ld == nil {
		return
	}
	visitedLets[varName] = true
	collectExprInto(docs, msgType, md, false, ld.Value, letDecls, visitedLets, seen)
}

func collectExprInto(
	docs *protodocs.DocIndex,
	msgType string,
	md *protodocs.MessageDoc,
	isMap bool,
	expr syntax.Expr,
	letDecls map[string]*syntax.LetDecl,
	visitedLets map[string]bool,
	seen map[string]bool,
) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *syntax.VarRefExpr:
		collectLetRefInto(docs, msgType, md, e.VarName(), letDecls, visitedLets, seen)
	case *syntax.BlockBodyExpr:
		collectItemsInto(docs, msgType, md, e.Items, letDecls, visitedLets, seen)
	case *syntax.InlineBlockExpr:
		if !e.BodyRef.IsZero() {
			collectLetRefInto(docs, msgType, md, syntax.VarName(e.BodyRef), letDecls, visitedLets, seen)
			return
		}
		collectItemsInto(docs, msgType, md, e.Items, letDecls, visitedLets, seen)
	case *syntax.ListExpr:
		for _, elem := range e.Elements {
			collectExprInto(docs, msgType, md, false, elem, letDecls, visitedLets, seen)
		}
	case *syntax.ObjectExpr:
		for i := range e.Entries {
			ent := &e.Entries[i]
			if isMap {
				refs, nextType, nextIsMap := resolveObjectEntry(docs, msgType, true, ent.KeyName())
				if len(refs) > 1 && refs[1].Type == msgType && refs[1].Field != "" && md.Fields[refs[1].Field] != nil {
					seen[refs[1].Field] = true
				} else if len(refs) == 1 && nextType == msgType && !nextIsMap {
					collectExprInto(docs, msgType, md, false, ent.Value, letDecls, visitedLets, seen)
				}
				continue
			}
			refs, _, _ := resolveFieldChain(docs, msgType, ent.KeyName())
			if len(refs) > 0 && refs[0].Field != "" {
				if refs[0].Type == msgType && md.Fields[refs[0].Field] != nil {
					seen[refs[0].Field] = true
				} else if owners, ok := tier1FlattenedOwnerField[msgType]; ok {
					if ownerField := owners[refs[0].Type]; ownerField != "" && md.Fields[ownerField] != nil {
						seen[ownerField] = true
					}
				}
			}
		}
	}
}

func sortedTrueKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k, ok := range m {
		if ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func unionSortedStrings(a, b []string) []string {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	seen := make(map[string]bool, len(a)+len(b))
	for _, s := range a {
		seen[s] = true
	}
	for _, s := range b {
		seen[s] = true
	}
	return sortedTrueKeys(seen)
}

func canonProtoTypeName(s string) string {
	s = strings.TrimSpace(s)
	if slash := strings.LastIndexByte(s, '/'); slash >= 0 {
		s = s[slash+1:]
	}
	return strings.TrimPrefix(s, ".")
}

// resolveTypeLabel resolves a type token (either a quoted full name/URL like
// "envoy.config.core.v3.ConfigSource" or an aliased qualified identifier like
// core.ConfigSource) to a canonical protobuf full name.
func resolveTypeLabel(tok syntax.Token, aliasPkg map[string]string) string {
	switch tok.Kind {
	case syntax.TokenString, syntax.TokenRawString:
		raw, err := syntax.UnquoteString(tok)
		if err != nil {
			return ""
		}
		return canonProtoTypeName(raw)
	case syntax.TokenQualifiedIdent:
		alias, rest, ok := syntax.ParseQualifiedLabel(tok)
		if !ok {
			return ""
		}
		if pkg := aliasPkg[alias]; pkg != "" {
			return canonProtoTypeName(strings.TrimSuffix(pkg, ".") + "." + rest)
		}
		return canonProtoTypeName(alias + "." + rest)
	default:
		return ""
	}
}

func isStringValueInline(e *syntax.InlineBlockExpr, aliases map[string]string) bool {
	if e == nil {
		return false
	}
	for _, lbl := range e.Labels {
		if resolveTypeLabel(lbl, aliases) == "google.protobuf.StringValue" {
			return true
		}
	}
	return false
}

// resolveChildBlockType determines the protobuf message type of a block given
// its parent message type, ELL block syntax, and DocIndex.
func resolveChildBlockType(
	docs *protodocs.DocIndex,
	parentType string,
	blk *syntax.Block,
	depth int,
	aliasPkg map[string]string,
) (blockType string, foldedType string) {
	if blk == nil {
		return "", ""
	}
	raw := blk.Type.Raw

	// Folded typed block: e.g. `filter "name" typed ext_proc.ExternalProcessor { ... }`
	if !blk.FoldedType.IsZero() && isTypeKeywordBlock(blk.FoldedType.Raw) {
		for _, lbl := range blk.FoldedLabels {
			if t := resolveTypeLabel(lbl, aliasPkg); t != "" {
				foldedType = t
				break
			}
		}
	}

	// Direct typed/any/protocol_option block: `typed core.ConfigSource { ... }`
	if isTypeKeywordBlock(raw) {
		for _, lbl := range blk.Labels {
			if t := resolveTypeLabel(lbl, aliasPkg); t != "" {
				return t, foldedType
			}
		}
		return parentType, foldedType
	}

	// raw {} inherits enclosing proto message type.
	if raw == "raw" {
		return parentType, foldedType
	}

	// Tier-1 access_log "<short_name>" { ... } dispatches its body to the
	// concrete access logger config message (FileAccessLog, StdoutAccessLog, StderrAccessLog).
	if raw == "access_log" && foldedType == "" {
		if t, ok := accessLogLabelTypes[firstBlockLabel(blk)]; ok {
			return t, ""
		}
	}

	// Tier-1 listener_filter "<short_name>" { ... } dispatches its body to the
	// concrete listener filter config message (TlsInspector, HttpInspector, ProxyProtocol).
	if raw == "listener_filter" && foldedType == "" {
		if t, ok := listenerFilterLabelTypes[firstBlockLabel(blk)]; ok {
			return t, ""
		}
	}

	if depth == 0 {
		if t, ok := tier1TopBlockTypes[raw]; ok {
			return t, foldedType
		}
	}

	if parentType != "" {
		if children, ok := tier1ChildBlockTypes[parentType]; ok {
			if t, ok := children[raw]; ok {
				if foldedType != "" {
					return foldedType, foldedType
				}
				return t, ""
			}
		}
		// Generic schema-driven descent: if the block keyword matches a field on parentType.
		if docs != nil {
			if md := docs.Messages[parentType]; md != nil {
				if fd := md.Fields[raw]; fd != nil && fd.TypeRef != "" {
					if _, isMsg := docs.Messages[fd.TypeRef]; isMsg {
						if foldedType != "" {
							return foldedType, foldedType
						}
						return fd.TypeRef, ""
					}
				}
			}
		}
	}

	if foldedType != "" {
		return foldedType, foldedType
	}
	return "", ""
}

// resolveFieldChain walks a possibly dotted attribute key (e.g.,
// "resolved_address_filter.ranges" or "value.string_match.exact") starting
// from startType in docs. It returns one docRef per dot-separated segment,
// the final field's TypeRef (which may be a message or enum full name), and
// whether the final field is a protobuf map<K, V>.
func resolveFieldChain(docs *protodocs.DocIndex, startType string, rawKey string) ([]docRef, string, bool) {
	parts := strings.Split(rawKey, ".")
	refs := make([]docRef, len(parts))
	if docs == nil || startType == "" {
		return refs, "", false
	}
	cur := startType
	var lastTypeRef string
	var lastIsMap bool
	for i, seg := range parts {
		targetType := cur
		fieldName := seg
		md := docs.Messages[targetType]
		var fd *protodocs.FieldDoc
		if md != nil {
			fd = md.Fields[fieldName]
		}
		if fd == nil {
			if aliases, ok := tier1AttrFieldTargets[cur]; ok {
				if mapped, ok := aliases[seg]; ok {
					if mmd := docs.Messages[mapped.Type]; mmd != nil {
						if mfd := mmd.Fields[mapped.Field]; mfd != nil {
							targetType = mapped.Type
							fieldName = mapped.Field
							fd = mfd
						}
					}
				}
			}
		}
		if fd == nil {
			break
		}
		refs[i] = docRef{Type: targetType, Field: fieldName}
		lastTypeRef = fd.TypeRef
		lastIsMap = strings.HasPrefix(fd.Type, "map<")
		if lastIsMap {
			// Remaining dotted segments after a map field: next segment is the map key,
			// followed by fields on the map value type (if message).
			if i+2 < len(parts) && fd.TypeRef != "" {
				if _, isMsg := docs.Messages[fd.TypeRef]; isMsg {
					subRefs, subType, subMap := resolveFieldChain(docs, fd.TypeRef, strings.Join(parts[i+2:], "."))
					copy(refs[i+2:], subRefs)
					return refs, subType, subMap
				}
			}
			if i+1 < len(parts) {
				// One trailing segment is the map key itself; value has the map's value type.
				return refs, fd.TypeRef, false
			}
			return refs, fd.TypeRef, true
		}
		if fd.TypeRef != "" {
			if _, isMsg := docs.Messages[fd.TypeRef]; isMsg {
				cur = fd.TypeRef
			} else {
				cur = ""
			}
		} else {
			cur = ""
		}
	}
	return refs, lastTypeRef, lastIsMap
}

// resolveObjectEntry resolves an ObjectExpr entry key given whether the object
// represents a protobuf message or a protobuf map<K, V>.
func resolveObjectEntry(docs *protodocs.DocIndex, expectedType string, expectedIsMap bool, rawKey string) ([]docRef, string, bool) {
	if docs == nil || expectedType == "" {
		return nil, "", false
	}
	if !expectedIsMap {
		return resolveFieldChain(docs, expectedType, rawKey)
	}
	parts := strings.Split(rawKey, ".")
	refs := make([]docRef, len(parts))
	if len(parts) == 1 {
		// Single key is the map key; its value has expectedType (no longer a map).
		return refs, expectedType, false
	}
	// Dotted key inside a map: parts[0] is the map key, parts[1:] are fields on expectedType.
	subRefs, subType, subMap := resolveFieldChain(docs, expectedType, strings.Join(parts[1:], "."))
	copy(refs[1:], subRefs)
	return refs, subType, subMap
}

// inferLetVarTypes does a lightweight pre-pass over the CST to infer the
// protobuf message type of `%let $var = ...` definitions from how `$var` is
// assigned to typed attributes or block bodies (e.g. `dns_cache_config = $dns_cache_config`,
// `circuit_breakers $circuit_breakers`, `filter $filter`). That allows attributes
// inside `%let` bodies to carry accurate Envoy docstrings as well.
func inferLetVarTypes(file *syntax.File, docs *protodocs.DocIndex, aliasPkg map[string]string) map[string]string {
	inferred := make(map[string]string)
	if file == nil || docs == nil {
		return inferred
	}

	var walkItems func(items []syntax.Item, curType string, depth int)
	var walkExpr func(expr syntax.Expr, expectedType string, expectedIsMap bool)

	walkExpr = func(expr syntax.Expr, expectedType string, expectedIsMap bool) {
		if expr == nil {
			return
		}
		switch e := expr.(type) {
		case *syntax.VarRefExpr:
			if expectedType != "" && !expectedIsMap {
				name := e.VarName()
				if name != "" {
					if _, exists := inferred[name]; !exists {
						inferred[name] = expectedType
					}
				}
			}
		case *syntax.ListExpr:
			for _, elem := range e.Elements {
				walkExpr(elem, expectedType, false)
			}
		case *syntax.ObjectExpr:
			for i := range e.Entries {
				ent := &e.Entries[i]
				_, nextType, nextIsMap := resolveObjectEntry(docs, expectedType, expectedIsMap, ent.KeyName())
				walkExpr(ent.Value, nextType, nextIsMap)
			}
		case *syntax.BlockBodyExpr:
			walkItems(e.Items, expectedType, 1)
		case *syntax.InlineBlockExpr:
			inlineType := expectedType
			if isTypeKeywordBlock(e.Type.Raw) {
				for _, lbl := range e.Labels {
					if t := resolveTypeLabel(lbl, aliasPkg); t != "" {
						inlineType = t
						break
					}
				}
			}
			if !e.BodyRef.IsZero() {
				if inlineType != "" {
					name := syntax.VarName(e.BodyRef)
					if name != "" {
						if _, exists := inferred[name]; !exists {
							inferred[name] = inlineType
						}
					}
				}
				return
			}
			walkItems(e.Items, inlineType, 1)
		case *syntax.CallExpr:
			for _, arg := range e.Args {
				walkExpr(arg, "", false)
			}
		}
	}

	walkItems = func(items []syntax.Item, curType string, depth int) {
		for _, item := range items {
			switch it := item.(type) {
			case *syntax.Attribute:
				_, nextType, nextIsMap := resolveFieldChain(docs, curType, it.KeyName())
				walkExpr(it.Value, nextType, nextIsMap)
			case *syntax.Block:
				if it.Type.Kind == syntax.TokenDirective {
					continue
				}
				childType, _ := resolveChildBlockType(docs, curType, it, depth, aliasPkg)
				if !it.BodyRef.IsZero() {
					if childType != "" {
						name := syntax.VarName(it.BodyRef)
						if name != "" {
							if _, exists := inferred[name]; !exists {
								inferred[name] = childType
							}
						}
					}
					continue
				}
				walkItems(it.Items, childType, depth+1)
			}
		}
	}

	// Pass 1: infer types from top-level blocks.
	walkItems(file.Items, "", 0)

	// Pass 2 (fixed-point, up to 3 iterations): propagate types through chained %let declarations
	// (e.g., $cluster_type references $dns_cache_config).
	for pass := 0; pass < 3; pass++ {
		before := len(inferred)
		for _, item := range file.Items {
			ld, ok := item.(*syntax.LetDecl)
			if !ok {
				continue
			}
			t := inferred[ld.VarName()]
			if t == "" {
				walkExpr(ld.Value, "", false)
				continue
			}
			walkExpr(ld.Value, t, false)
		}
		if len(inferred) == before && pass > 0 {
			break
		}
	}

	return inferred
}

// =============================================================================
// Pre-Pass CST Token Annotator & Shared Doc Session
// =============================================================================

// tokenDoc stores the resolved docstring annotation for a single CST token.
type tokenDoc struct {
	Single docRef   // non-empty for single-token doc refs
	Dotted []docRef // non-empty for dotted-key tokens (TokenQualifiedIdent keys)
}

// docAnnotations maps CST token addresses to their resolved docstring annotations.
type docAnnotations struct {
	tokens map[*syntax.Token]tokenDoc
}

func newDocAnnotations() *docAnnotations {
	return &docAnnotations{
		tokens: make(map[*syntax.Token]tokenDoc),
	}
}

func (a *docAnnotations) setSingle(tok *syntax.Token, ref docRef) {
	if a == nil || tok == nil || ref.isEmpty() {
		return
	}
	a.tokens[tok] = tokenDoc{Single: ref}
}

func (a *docAnnotations) setDotted(tok *syntax.Token, refs []docRef) {
	if a == nil || tok == nil || len(refs) == 0 {
		return
	}
	hasAny := false
	for _, r := range refs {
		if !r.isEmpty() {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return
	}
	a.tokens[tok] = tokenDoc{Dotted: refs}
}

// docSession holds the pre-computed CST doc annotations and tracks which proto
// messages, enums, ELL language constructs, and ELL sugar transformations were
// actually emitted so the embedded #ell-protodocs JSON payload can be pruned cleanly.
type docSession struct {
	docs       *protodocs.DocIndex
	ann        *docAnnotations
	usedMsgs   map[string]bool
	usedEnums  map[string]bool
	usedLang   map[string]bool
	usedSugars map[string]bool
}

func newDocSession(docs *protodocs.DocIndex, ann *docAnnotations) *docSession {
	return &docSession{
		docs:       docs,
		ann:        ann,
		usedMsgs:   make(map[string]bool),
		usedEnums:  make(map[string]bool),
		usedLang:   make(map[string]bool),
		usedSugars: make(map[string]bool),
	}
}

// newFileDocSession runs the shared CST doc annotation pass for a single ELL file.
func newFileDocSession(file *syntax.File, docs *protodocs.DocIndex) *docSession {
	ann := newDocAnnotations()
	if file != nil {
		aliases, letDecls := extractFileAliasesAndLets(file.Items)
		letTypes := inferLetVarTypes(file, docs, aliases)
		annotateFileDocsInto(ann, file, docs, aliases, letDecls, letTypes)
	}
	return newDocSession(docs, ann)
}

// newDiffDocSession runs the shared CST doc annotation pass over both sides of a
// DocumentDiff, cross-fills %let type inference across sides, and unions Present
// fields on matched Modified/Unchanged container headers.
func newDiffDocSession(diff *elldiff.DocumentDiff, docs *protodocs.DocIndex) *docSession {
	ann := newDocAnnotations()
	if diff != nil {
		var leftItems, rightItems []syntax.Item
		for _, it := range diff.Items {
			if it == nil {
				continue
			}
			if it.LeftItem != nil {
				leftItems = append(leftItems, it.LeftItem)
			}
			if it.RightItem != nil {
				rightItems = append(rightItems, it.RightItem)
			}
		}
		leftFile := &syntax.File{Items: leftItems}
		rightFile := &syntax.File{Items: rightItems}

		leftAliases, leftLetDecls := extractFileAliasesAndLets(leftItems)
		for k, v := range diff.LeftAliases {
			leftAliases[k] = v
		}
		rightAliases, rightLetDecls := extractFileAliasesAndLets(rightItems)
		for k, v := range diff.RightAliases {
			rightAliases[k] = v
		}

		leftLetTypes := inferLetVarTypes(leftFile, docs, leftAliases)
		rightLetTypes := inferLetVarTypes(rightFile, docs, rightAliases)
		// Cross-fill missing %let types so a %let declaration referenced on only
		// one side still carries accurate docstrings on the other side.
		for k, v := range rightLetTypes {
			if leftLetTypes[k] == "" {
				leftLetTypes[k] = v
			}
		}
		for k, v := range leftLetTypes {
			if rightLetTypes[k] == "" {
				rightLetTypes[k] = v
			}
		}

		annotateFileDocsInto(ann, leftFile, docs, leftAliases, leftLetDecls, leftLetTypes)
		annotateFileDocsInto(ann, rightFile, docs, rightAliases, rightLetDecls, rightLetTypes)
		mergeDiffPresentFields(diff, ann)
	}
	return newDocSession(docs, ann)
}

// Lookup returns the pre-computed docstring annotation for tok, if any.
func (s *docSession) Lookup(tok *syntax.Token) tokenDoc {
	if s == nil || s.ann == nil || tok == nil {
		return tokenDoc{}
	}
	return s.ann.tokens[tok]
}

func (s *docSession) recordTypeIfKnown(fqn string) {
	if s == nil || s.docs == nil || fqn == "" {
		return
	}
	if s.docs.Messages[fqn] != nil {
		s.usedMsgs[fqn] = true
	} else if s.docs.Enums[fqn] != nil {
		s.usedEnums[fqn] = true
	}
}

func (s *docSession) recordSugar(sugarID, sugarVal string) bool {
	if sugarID == "" {
		return false
	}
	sd, ok := ellSugarDocs[sugarID]
	if !ok {
		return false
	}
	s.usedSugars[sugarID] = true
	for _, st := range sd.Path {
		s.recordTypeIfKnown(st.Type)
	}
	for _, mp := range sd.Mappings {
		s.recordTypeIfKnown(mp.Type)
	}
	// For live folded headers ("wrapperKw|wrapperType|label|foldedKw|innerType")
	// and byte-size literals ("raw|bytes|wrapperType"), ensure dynamically
	// referenced proto types are included in the pruned bundle so links resolve.
	if sugarID == "folded_ext" && sugarVal != "" {
		parts := strings.Split(sugarVal, "|")
		if len(parts) >= 2 {
			s.recordTypeIfKnown(parts[1])
		}
		if len(parts) >= 5 {
			s.recordTypeIfKnown(parts[4])
		}
	} else if sugarID == "literal.bytesize" && sugarVal != "" {
		parts := strings.Split(sugarVal, "|")
		if len(parts) >= 3 {
			s.recordTypeIfKnown(parts[2])
		}
	} else if sugarID == "literal.duration" {
		s.recordTypeIfKnown("google.protobuf.Duration")
	}
	return true
}

// Record validates ref against the loaded docs/language/sugar registry and records it
// as used for JSON pruning. Returns true if ref should be emitted as .has-doc.
func (s *docSession) Record(ref docRef) bool {
	if s == nil || ref.isEmpty() {
		return false
	}
	if ref.Lang != "" {
		if ld, ok := ellLanguageDocs[ref.Lang]; ok {
			s.usedLang[ref.Lang] = true
			if ld.Sugar != "" {
				s.recordSugar(ld.Sugar, "")
			}
			if ref.Sugar != "" {
				s.recordSugar(ref.Sugar, ref.SugarVal)
			}
			return true
		}
		return false
	}
	if ref.Type != "" {
		if s.docs == nil {
			return false
		}
		if md := s.docs.Messages[ref.Type]; md != nil {
			if ref.Field != "" && md.Fields[ref.Field] == nil {
				return false
			}
			s.usedMsgs[ref.Type] = true
			if ref.Sugar != "" {
				s.recordSugar(ref.Sugar, ref.SugarVal)
			}
			return true
		}
		if ed := s.docs.Enums[ref.Type]; ed != nil {
			if ref.EnumVal != "" && ed.Values[ref.EnumVal] == nil {
				return false
			}
			s.usedEnums[ref.Type] = true
			if ref.Sugar != "" {
				s.recordSugar(ref.Sugar, ref.SugarVal)
			}
			return true
		}
		return false
	}
	// Pure synthetic sugar construct or standalone literal (Type == "" && Lang == "").
	if ref.Sugar != "" {
		return s.recordSugar(ref.Sugar, ref.SugarVal)
	}
	return false
}

// MarshalPrunedJSON builds the pruned, self-contained JSON payload for
// <script id="ell-protodocs" type="application/json">.
func (s *docSession) MarshalPrunedJSON() []byte {
	if s == nil {
		return []byte("{}")
	}
	usedMsgList := make([]string, 0, len(s.usedMsgs))
	for k := range s.usedMsgs {
		usedMsgList = append(usedMsgList, k)
	}
	sort.Strings(usedMsgList)
	usedEnumList := make([]string, 0, len(s.usedEnums))
	for k := range s.usedEnums {
		usedEnumList = append(usedEnumList, k)
	}
	sort.Strings(usedEnumList)

	pruned := s.docs.Subset(usedMsgList, usedEnumList, 1)
	if len(s.usedLang) > 0 {
		pruned.Language = make(map[string]*protodocs.LangDoc, len(s.usedLang))
		for k := range s.usedLang {
			if ld, ok := ellLanguageDocs[k]; ok {
				pruned.Language[k] = ld
			}
		}
	}
	if len(s.usedSugars) > 0 {
		pruned.Sugars = make(map[string]*protodocs.SugarDoc, len(s.usedSugars))
		for k := range s.usedSugars {
			if sd, ok := ellSugarDocs[k]; ok {
				pruned.Sugars[k] = sd
			}
		}
	}
	// Prune reverse field hints (proto field -> ELL sugar name) to messages
	// present in the pruned payload.
	if len(pruned.Messages) > 0 {
		var hints map[string]map[string]string
		for msgName := range pruned.Messages {
			if fh, ok := ellFieldHints[msgName]; ok && len(fh) > 0 {
				if hints == nil {
					hints = make(map[string]map[string]string)
				}
				hints[msgName] = fh
			}
		}
		if len(hints) > 0 {
			pruned.FieldHints = hints
		}
	}
	data, _ := json.Marshal(pruned)
	if len(data) == 0 {
		return []byte("{}")
	}
	return data
}

func writeDocAttrs(b *strings.Builder, ref docRef) {
	if ref.Lang != "" {
		b.WriteString(` data-doc-lang="`)
		b.WriteString(html.EscapeString(ref.Lang))
		b.WriteByte('"')
		if ref.Sugar != "" {
			b.WriteString(` data-doc-sugar="`)
			b.WriteString(html.EscapeString(ref.Sugar))
			b.WriteByte('"')
		}
		if ref.SugarVal != "" {
			b.WriteString(` data-doc-sugar-val="`)
			b.WriteString(html.EscapeString(ref.SugarVal))
			b.WriteByte('"')
		}
		b.WriteString(` title="`)
		b.WriteString(html.EscapeString(docTooltip(ref)))
		b.WriteByte('"')
		return
	}
	if ref.Type != "" {
		b.WriteString(` data-doc-type="`)
		b.WriteString(html.EscapeString(ref.Type))
		b.WriteByte('"')
		if ref.Field != "" {
			b.WriteString(` data-doc-field="`)
			b.WriteString(html.EscapeString(ref.Field))
			b.WriteByte('"')
		}
		if ref.EnumVal != "" {
			b.WriteString(` data-doc-enum-val="`)
			b.WriteString(html.EscapeString(ref.EnumVal))
			b.WriteByte('"')
		}
		if len(ref.Present) > 0 {
			b.WriteString(` data-doc-present="`)
			b.WriteString(html.EscapeString(strings.Join(ref.Present, ",")))
			b.WriteByte('"')
		}
	}
	if ref.Sugar != "" {
		b.WriteString(` data-doc-sugar="`)
		b.WriteString(html.EscapeString(ref.Sugar))
		b.WriteByte('"')
	}
	if ref.SugarVal != "" {
		b.WriteString(` data-doc-sugar-val="`)
		b.WriteString(html.EscapeString(ref.SugarVal))
		b.WriteByte('"')
	}
	b.WriteString(` title="`)
	b.WriteString(html.EscapeString(docTooltip(ref)))
	b.WriteByte('"')
}

func docTooltip(ref docRef) string {
	if ref.Sugar != "" {
		if sd, ok := ellSugarDocs[ref.Sugar]; ok && sd.Badge != "" {
			return fmt.Sprintf("ELL sugar (%s) — click for transformation & docs", sd.Badge)
		}
		return "ELL syntactic sugar — click for transformation & docs"
	}
	if ref.Lang != "" {
		if ld, ok := ellLanguageDocs[ref.Lang]; ok && ld.Sugar != "" {
			if sd, ok := ellSugarDocs[ld.Sugar]; ok && sd.Badge != "" {
				return fmt.Sprintf("ELL %s (%s) — click for docs", ld.Category, sd.Badge)
			}
		}
		return "Inspect ELL language docs"
	}
	return "Inspect Envoy proto docs"
}

func extractFileAliasesAndLets(items []syntax.Item) (map[string]string, map[string]*syntax.LetDecl) {
	aliases := make(map[string]string)
	letDecls := make(map[string]*syntax.LetDecl)
	for _, item := range items {
		switch it := item.(type) {
		case *syntax.LetDecl:
			name := it.VarName()
			if name != "" {
				if _, exists := letDecls[name]; !exists {
					letDecls[name] = it
				}
			}
		case *syntax.Block:
			if it.Type.Kind == syntax.TokenDirective && it.Type.Raw == "%type_alias" {
				for _, child := range it.Items {
					if attr, ok := child.(*syntax.Attribute); ok {
						alias := attr.KeyName()
						if alias != "" {
							if lit, ok := attr.Value.(*syntax.LiteralExpr); ok && lit.Kind == syntax.LiteralString {
								if _, exists := aliases[alias]; !exists {
									aliases[alias] = lit.StrVal
								}
							}
						}
					}
				}
			}
		}
	}
	return aliases, letDecls
}

const (
	synHeadersReqPrefix  = "__ell_headers_req:"
	synHeadersRespPrefix = "__ell_headers_resp:"
	synHeadersTunnel     = "__ell_headers_tunnel"
	synHeaderItem        = "__ell_header_item"
	synPerFilterCfg      = "__ell_per_filter_cfg"
)

func isHeaderMutationContainer(curType string) bool {
	switch curType {
	case "envoy.config.route.v3.RouteConfiguration",
		"envoy.config.route.v3.VirtualHost",
		"envoy.config.route.v3.Route",
		"envoy.config.route.v3.WeightedCluster.ClusterWeight":
		return true
	default:
		return false
	}
}

func isPerFilterConfigContainer(curType string) bool {
	switch curType {
	case "envoy.config.route.v3.VirtualHost",
		"envoy.config.route.v3.Route",
		"envoy.config.route.v3.WeightedCluster.ClusterWeight":
		return true
	default:
		return false
	}
}

func exprStringLiteral(expr syntax.Expr) (string, bool) {
	switch e := expr.(type) {
	case *syntax.LiteralExpr:
		if e.Kind == syntax.LiteralString {
			return e.StrVal, true
		}
	case *syntax.ConcatStringExpr:
		return e.Value, true
	}
	return "", false
}

func isNumericLiteral(expr syntax.Expr) bool {
	lit, ok := expr.(*syntax.LiteralExpr)
	return ok && (lit.Kind == syntax.LiteralInt || lit.Kind == syntax.LiteralFloat)
}

func isAddressFlattenedBlock(blk *syntax.Block) bool {
	if blk == nil {
		return false
	}
	for _, child := range blk.Items {
		attr, ok := child.(*syntax.Attribute)
		if !ok {
			continue
		}
		switch attr.KeyName() {
		case "ip", "port", "address", "port_value", "named_port", "ipv4_compat", "protocol", "resolver_name":
			return true
		}
	}
	return false
}

func foldedWrapperLabel(blk *syntax.Block, aliasPkg map[string]string) string {
	if blk == nil || len(blk.Labels) == 0 {
		return ""
	}
	lbl := blk.Labels[0]
	if lbl.Kind == syntax.TokenQualifiedIdent {
		if t := resolveTypeLabel(lbl, aliasPkg); t != "" {
			return t
		}
		return lbl.Raw
	}
	if s, err := syntax.UnquoteString(lbl); err == nil {
		return s
	}
	return lbl.Raw
}

func resolveAttrSugar(curType, key string, val syntax.Expr, inRaw bool) (string, string) {
	if inRaw || curType == "" || key == "" {
		return "", ""
	}
	// Value-sensitive Tier-1 attribute sugars.
	switch key {
	case "address":
		if curType == "envoy.config.listener.v3.Listener" || curType == "envoy.config.bootstrap.v3.Admin" || curType == "envoy.config.endpoint.v3.LbEndpoint" {
			if s, ok := exprStringLiteral(val); ok {
				if strings.HasPrefix(s, "unix://") {
					return "addr.unix_string", s
				}
				return "addr.tcp_string", s
			}
		}
	case "additional_address":
		if curType == "envoy.config.listener.v3.Listener" {
			if s, ok := exprStringLiteral(val); ok {
				return "addr.additional_string", s
			}
		}
	case "watched_directory":
		if curType == "envoy.extensions.transport_sockets.tls.v3.TlsCertificate" ||
			curType == "envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext" ||
			curType == "envoy.config.core.v3.DataSource" {
			if s, ok := exprStringLiteral(val); ok {
				return "watched_directory.string", s
			}
		}
	case "retry_on":
		if curType == "envoy.config.route.v3.RetryPolicy" {
			if _, isList := val.(*syntax.ListExpr); isList {
				return "retry.retry_on_list", ""
			}
		}
	case "body":
		if curType == "envoy.config.route.v3.DirectResponseAction" {
			if s, ok := exprStringLiteral(val); ok {
				return "direct_response.body_string", s
			}
		}
	case "random_sampling":
		if curType == "envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.Tracing" {
			if isNumericLiteral(val) {
				return "tracing.random_sampling", ""
			}
		}
	case "metadata":
		if curType == "envoy.config.route.v3.Route" || curType == "envoy.config.endpoint.v3.LbEndpoint" {
			if _, isObj := val.(*syntax.ObjectExpr); isObj {
				return "metadata.flattened", ""
			}
		}
	case "generic_secret":
		if curType == "envoy.extensions.transport_sockets.tls.v3.Secret" {
			return "secret.generic_secret", ""
		}
	case "session_ticket_keys":
		if curType == "envoy.extensions.transport_sockets.tls.v3.Secret" {
			return "secret.session_ticket_keys", ""
		}
	}
	if m, ok := tier1AttrSugarIDs[curType]; ok {
		if sid := m[key]; sid != "" {
			return sid, ""
		}
	}
	return "", ""
}

// annotateFileDocsInto walks file once and populates ann with the resolved
// docstring annotation for every relevant CST token pointer.
func annotateFileDocsInto(
	ann *docAnnotations,
	file *syntax.File,
	docs *protodocs.DocIndex,
	aliasPkg map[string]string,
	letDecls map[string]*syntax.LetDecl,
	letTypes map[string]string,
) {
	if ann == nil || file == nil {
		return
	}

	var walkItem func(item syntax.Item, curType string, depth int, inRaw bool)
	var walkExpr func(expr syntax.Expr, expectedType string, expectedIsMap bool, inRaw bool)

	annotateKeyAndRefs := func(keyTok *syntax.Token, refs []docRef, nextType string, nextIsMap bool, val syntax.Expr, allowDottedFallback bool) {
		for i := 0; i < len(refs)-1; i++ {
			if !refs[i].isEmpty() && refs[i+1].Field != "" {
				refs[i].Present = []string{refs[i+1].Field}
			}
		}
		if len(refs) > 0 && !refs[len(refs)-1].isEmpty() && nextType != "" {
			if p := collectPresentFieldsInExpr(docs, nextType, nextIsMap, val, letDecls); len(p) > 0 {
				refs[len(refs)-1].Present = p
			}
		}
		if keyTok.Kind == syntax.TokenQualifiedIdent {
			hasResolved := false
			for i := range refs {
				if !refs[i].isEmpty() {
					hasResolved = true
					if refs[i].Sugar == "" {
						refs[i].Sugar = "dotted_key"
					}
				}
			}
			if !hasResolved && allowDottedFallback {
				parts := strings.Split(keyTok.Raw, ".")
				refs = make([]docRef, len(parts))
				for i := range refs {
					refs[i] = docRef{Sugar: "dotted_key"}
				}
			}
			ann.setDotted(keyTok, refs)
		} else if len(refs) == 1 {
			ann.setSingle(keyTok, refs[0])
		}
	}

	walkItem = func(item syntax.Item, curType string, depth int, inRaw bool) {
		switch it := item.(type) {
		case *syntax.Attribute:
			var valExpectedType string
			var valExpectedIsMap bool

			// Synthetic header mutation containers (request_headers / response_headers / headers_to_add)
			if strings.HasPrefix(curType, synHeadersReqPrefix) || strings.HasPrefix(curType, synHeadersRespPrefix) {
				if it.KeyName() == "remove" {
					parentType := strings.TrimPrefix(curType, synHeadersReqPrefix)
					fieldName := "request_headers_to_remove"
					if strings.HasPrefix(curType, synHeadersRespPrefix) {
						parentType = strings.TrimPrefix(curType, synHeadersRespPrefix)
						fieldName = "response_headers_to_remove"
					}
					ann.setSingle(&it.Key, docRef{Type: parentType, Field: fieldName, Sugar: "headers.remove"})
				}
				walkExpr(it.Value, "", false, inRaw)
				return
			}
			if curType == synHeadersTunnel {
				walkExpr(it.Value, "", false, inRaw)
				return
			}
			if curType == synHeaderItem {
				if it.KeyName() == "value" {
					ann.setSingle(&it.Key, docRef{
						Type:  "envoy.config.core.v3.HeaderValue",
						Field: "value",
						Sugar: "headers.header_value",
					})
					walkExpr(it.Value, "", false, inRaw)
					return
				}
				// Delegate other fields (append_action, append, keep_empty_value) to HeaderValueOption.
				curType = "envoy.config.core.v3.HeaderValueOption"
			}

			if curType != "" && !strings.HasPrefix(curType, "__ell_") && it.Key.Kind != syntax.TokenInvalid && docs != nil {
				refs, nextType, nextIsMap := resolveFieldChain(docs, curType, it.KeyName())
				valExpectedType = nextType
				valExpectedIsMap = nextIsMap
				if len(refs) == 1 && !refs[0].isEmpty() {
					if sid, sval := resolveAttrSugar(curType, it.KeyName(), it.Value, inRaw); sid != "" {
						refs[0].Sugar = sid
						refs[0].SugarVal = sval
					}
				}
				annotateKeyAndRefs(&it.Key, refs, nextType, nextIsMap, it.Value, false)
			} else if curType == "" && depth == 0 && it.KeyName() == "envoy_api" {
				ann.setSingle(&it.Key, langDocFor("envoy_api"))
			} else if curType == "" && depth > 0 && it.Key.Kind == syntax.TokenQualifiedIdent {
				// Dotted keys inside unregistered `any` blocks still get dotted-path sugar docs.
				annotateKeyAndRefs(&it.Key, nil, "", false, it.Value, true)
			}
			walkExpr(it.Value, valExpectedType, valExpectedIsMap, inRaw)

		case *syntax.LetDecl:
			ann.setSingle(&it.Directive, langDocFor("%let"))
			letType := ""
			if name := it.VarName(); name != "" {
				letType = letTypes[name]
			}
			walkExpr(it.Value, letType, false, false)

		case *syntax.Block:
			if it.Type.Kind == syntax.TokenDirective {
				ann.setSingle(&it.Type, langDocFor(it.Type.Raw))
				for _, child := range it.Items {
					walkItem(child, "", depth+1, false)
				}
				return
			}

			// Synthetic header mutation blocks (request_headers / response_headers / headers_to_add).
			if !inRaw && (it.Type.Raw == "request_headers" || it.Type.Raw == "response_headers") && isHeaderMutationContainer(curType) {
				sugarID := "headers.request"
				childCtx := synHeadersReqPrefix + curType
				if it.Type.Raw == "response_headers" {
					sugarID = "headers.response"
					childCtx = synHeadersRespPrefix + curType
				}
				ann.setSingle(&it.Type, docRef{Sugar: sugarID})
				if it.BodyRef.IsZero() {
					for _, child := range it.Items {
						walkItem(child, childCtx, depth+1, false)
					}
				}
				return
			}
			if !inRaw && it.Type.Raw == "headers_to_add" && curType == "envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.TunnelingConfig" {
				ann.setSingle(&it.Type, docRef{
					Type:  "envoy.config.core.v3.HeaderValueOption",
					Sugar: "headers.tunneling",
				})
				if it.BodyRef.IsZero() {
					for _, child := range it.Items {
						walkItem(child, synHeadersTunnel, depth+1, false)
					}
				}
				return
			}
			if strings.HasPrefix(curType, synHeadersReqPrefix) || strings.HasPrefix(curType, synHeadersRespPrefix) || curType == synHeadersTunnel {
				switch it.Type.Raw {
				case "add":
					ann.setSingle(&it.Type, docRef{Sugar: "headers.add"})
					return
				case "set":
					ann.setSingle(&it.Type, docRef{Sugar: "headers.set"})
					return
				case "header":
					hvoType := "envoy.config.core.v3.HeaderValueOption"
					var present []string
					if docs != nil && it.BodyRef.IsZero() {
						present = collectPresentFieldsInItems(docs, hvoType, it.Items, letDecls)
						if firstBlockLabel(it) != "" {
							present = unionSortedStrings(present, []string{"header"})
						}
					}
					ann.setSingle(&it.Type, docRef{Type: hvoType, Present: present, Sugar: "headers.header"})
					if it.BodyRef.IsZero() {
						for _, child := range it.Items {
							walkItem(child, synHeaderItem, depth+1, false)
						}
					}
					return
				}
			}

			// typed_per_filter_config block form on VirtualHost / Route / ClusterWeight.
			if !inRaw && it.Type.Raw == "typed_per_filter_config" && isPerFilterConfigContainer(curType) {
				ann.setSingle(&it.Type, docRef{
					Type:  curType,
					Field: "typed_per_filter_config",
					Sugar: "route.typed_per_filter_config",
				})
				if it.BodyRef.IsZero() {
					for _, child := range it.Items {
						walkItem(child, synPerFilterCfg, depth+1, false)
					}
				}
				return
			}

			effCurType := curType
			if curType == synHeaderItem {
				effCurType = "envoy.config.core.v3.HeaderValueOption"
			} else if curType == synPerFilterCfg {
				effCurType = ""
			}

			childType, foldedType := resolveChildBlockType(docs, effCurType, it, depth, aliasPkg)
			var bodyPresent []string
			if childType != "" && docs != nil {
				if !it.BodyRef.IsZero() {
					bodyPresent = collectPresentFieldsInExpr(docs, childType, false, &syntax.VarRefExpr{Token: it.BodyRef}, letDecls)
				} else {
					bodyPresent = collectPresentFieldsInItems(docs, childType, it.Items, letDecls)
				}
				// endpoint "<addr>" {} populates LbEndpoint.endpoint via its block label.
				if it.Type.Raw == "endpoint" && childType == "envoy.config.endpoint.v3.LbEndpoint" && firstBlockLabel(it) != "" {
					bodyPresent = unionSortedStrings(bodyPresent, []string{"endpoint"})
				}
			}

			// Compute folded header context when block uses `<wrapper> "<name>" typed|any|any_raw <Type> { ... }`.
			var foldedVal string
			var wrapperType string
			if !it.FoldedType.IsZero() {
				if effCurType != "" {
					if children, ok := tier1ChildBlockTypes[effCurType]; ok {
						wrapperType = children[it.Type.Raw]
					}
				}
				lblName := foldedWrapperLabel(it, aliasPkg)
				innerName := foldedType
				if innerName == "" && len(it.FoldedLabels) > 0 {
					innerName = resolveTypeLabel(it.FoldedLabels[0], aliasPkg)
				}
				foldedVal = strings.Join([]string{it.Type.Raw, wrapperType, lblName, it.FoldedType.Raw, innerName}, "|")
			}

			var blockKeyDoc docRef
			if _, isLangKw := ellLanguageDocs[it.Type.Raw]; isLangKw && (isTypeKeywordBlock(it.Type.Raw) || it.Type.Raw == "raw" || it.Type.Raw == "unknown_fields") {
				blockKeyDoc = docRef{Lang: it.Type.Raw}
			} else if !isTypeKeywordBlock(it.Type.Raw) && it.Type.Raw != "raw" {
				if !it.FoldedType.IsZero() {
					if wrapperType != "" {
						blockKeyDoc = docRef{Type: wrapperType, Sugar: "folded_ext", SugarVal: foldedVal}
					} else if curType == synPerFilterCfg && it.Type.Raw == "filter" {
						blockKeyDoc = docRef{Sugar: "folded_ext", SugarVal: foldedVal}
					}
				}
				if blockKeyDoc.isEmpty() && childType != "" {
					blockKeyDoc = docRef{Type: childType, Present: bodyPresent}
				}
				// Attach Tier-1 block-level sugar IDs when outside `raw {}`.
				if !inRaw && blockKeyDoc.Sugar == "" {
					if !it.FoldedType.IsZero() {
						blockKeyDoc.Sugar = "folded_ext"
						blockKeyDoc.SugarVal = foldedVal
					} else if it.Type.Raw == "access_log" {
						if lbl := firstBlockLabel(it); accessLogLabelTypes[lbl] != "" {
							blockKeyDoc.Sugar = "access_log." + lbl
						}
					} else if it.Type.Raw == "listener_filter" {
						if lbl := firstBlockLabel(it); listenerFilterLabelTypes[lbl] != "" {
							blockKeyDoc.Sugar = "listener_filter." + lbl
						}
					} else if it.Type.Raw == "address" && childType == "envoy.config.core.v3.Address" && isAddressFlattenedBlock(it) {
						blockKeyDoc.Sugar = "addr.socket_block"
					} else if depth == 0 {
						if sid := tier1TopBlockSugars[it.Type.Raw]; sid != "" {
							blockKeyDoc.Sugar = sid
						}
					} else if effCurType != "" {
						if m, ok := tier1ChildBlockSugars[effCurType]; ok {
							if sid := m[it.Type.Raw]; sid != "" {
								blockKeyDoc.Sugar = sid
								if sid == "endpoints.endpoint" {
									if lbl := firstBlockLabel(it); lbl != "" {
										blockKeyDoc.SugarVal = lbl
									}
								}
							}
						}
					}
				}
			}
			ann.setSingle(&it.Type, blockKeyDoc)

			isTypeBlk := isTypeKeywordBlock(it.Type.Raw)
			for i := range it.Labels {
				lbl := &it.Labels[i]
				if isTypeBlk || lbl.Kind == syntax.TokenQualifiedIdent {
					if t := resolveTypeLabel(*lbl, aliasPkg); t != "" {
						lblDoc := docRef{Type: t}
						if t == childType {
							lblDoc.Present = bodyPresent
						}
						ann.setSingle(lbl, lblDoc)
					}
				}
			}
			if !it.FoldedType.IsZero() {
				ftDoc := langDocFor(it.FoldedType.Raw)
				ftDoc.Sugar = "folded_ext"
				ftDoc.SugarVal = foldedVal
				ann.setSingle(&it.FoldedType, ftDoc)
				for i := range it.FoldedLabels {
					fl := &it.FoldedLabels[i]
					var flDoc docRef
					if t := resolveTypeLabel(*fl, aliasPkg); t != "" {
						flDoc = docRef{Type: t}
					} else if foldedType != "" {
						flDoc = docRef{Type: foldedType}
					}
					if flDoc.Type == childType {
						flDoc.Present = bodyPresent
					}
					if docs != nil && flDoc.Type != "" && docs.Messages[flDoc.Type] != nil {
						flDoc.Sugar = "folded_ext"
						flDoc.SugarVal = foldedVal
					}
					ann.setSingle(fl, flDoc)
				}
			}
			if !it.BodyRef.IsZero() {
				return
			}
			childInRaw := inRaw || it.Type.Raw == "raw"
			for _, child := range it.Items {
				walkItem(child, childType, depth+1, childInRaw)
			}
		}
	}

	walkExpr = func(expr syntax.Expr, expectedType string, expectedIsMap bool, inRaw bool) {
		if expr == nil {
			return
		}
		switch e := expr.(type) {
		case *syntax.BlockBodyExpr:
			for _, child := range e.Items {
				walkItem(child, expectedType, 1, inRaw)
			}

		case *syntax.IdentExpr:
			if docs != nil && expectedType != "" {
				if ed := docs.Enums[expectedType]; ed != nil && ed.Values[e.Token.Raw] != nil {
					ann.setSingle(&e.Token, docRef{Type: expectedType, EnumVal: e.Token.Raw})
				}
			}

		case *syntax.DurationExpr:
			sec, nanos := e.Seconds, e.Nanos
			if sec == 0 && nanos == 0 && e.Token.Raw != "" && e.Token.Raw != "0s" {
				if dv, err := ir.ParseDurationLiteral(e.Token.Raw); err == nil {
					sec, nanos = dv.Seconds, dv.Nanos
				}
			}
			ann.setSingle(&e.Token, docRef{
				Sugar:    "literal.duration",
				SugarVal: fmt.Sprintf("%s|%d|%d", e.Token.Raw, sec, nanos),
			})

		case *syntax.ByteSizeExpr:
			b := e.Bytes
			if b == 0 && e.Token.Raw != "" && e.Token.Raw[0] != '0' {
				if parsed, err := schema.ParseByteSizeLiteral(e.Token.Raw); err == nil {
					b = parsed
				}
			}
			ann.setSingle(&e.Token, docRef{
				Sugar:    "literal.bytesize",
				SugarVal: fmt.Sprintf("%s|%d|%s", e.Token.Raw, b, expectedType),
			})

		case *syntax.ListExpr:
			for _, elem := range e.Elements {
				walkExpr(elem, expectedType, false, inRaw)
			}

		case *syntax.ObjectExpr:
			for i := range e.Entries {
				ent := &e.Entries[i]
				var nextType string
				var nextIsMap bool
				if expectedType != "" && ent.Key.Kind != syntax.TokenInvalid && docs != nil {
					refs, nt, nm := resolveObjectEntry(docs, expectedType, expectedIsMap, ent.KeyName())
					nextType = nt
					nextIsMap = nm
					annotateKeyAndRefs(&ent.Key, refs, nt, nm, ent.Value, false)
				} else if expectedType == "" && ent.Key.Kind == syntax.TokenQualifiedIdent {
					annotateKeyAndRefs(&ent.Key, nil, "", false, ent.Value, true)
				}
				walkExpr(ent.Value, nextType, nextIsMap, inRaw)
			}

		case *syntax.CallExpr:
			ann.setSingle(&e.Callee, langDocFor(e.Callee.Raw))
			for _, arg := range e.Args {
				walkExpr(arg, "", false, inRaw)
			}

		case *syntax.InlineBlockExpr:
			ann.setSingle(&e.Type, langDocFor(e.Type.Raw))
			inlineType := expectedType
			for i := range e.Labels {
				if t := resolveTypeLabel(e.Labels[i], aliasPkg); t != "" {
					inlineType = t
				}
			}
			var inlinePresent []string
			if inlineType != "" && docs != nil {
				if !e.BodyRef.IsZero() {
					inlinePresent = collectPresentFieldsInExpr(docs, inlineType, false, &syntax.VarRefExpr{Token: e.BodyRef}, letDecls)
				} else {
					inlinePresent = collectPresentFieldsInItems(docs, inlineType, e.Items, letDecls)
				}
			}
			for i := range e.Labels {
				lbl := &e.Labels[i]
				if t := resolveTypeLabel(*lbl, aliasPkg); t != "" {
					lblDoc := docRef{Type: t}
					if t == inlineType {
						lblDoc.Present = inlinePresent
					}
					ann.setSingle(lbl, lblDoc)
				}
			}
			if !e.BodyRef.IsZero() {
				return
			}
			for _, child := range e.Items {
				walkItem(child, inlineType, 1, inRaw)
			}
		}
	}

	for _, item := range file.Items {
		walkItem(item, "", 0, false)
	}
}

// mergeDiffPresentFields unions Present field lists from Left CST tokens into
// matched Right CST tokens whenever diff HTML renders a shared context header
// or key representing both A and B.
func mergeDiffPresentFields(diff *elldiff.DocumentDiff, ann *docAnnotations) {
	if diff == nil || ann == nil {
		return
	}

	mergeToken := func(leftTok, rightTok *syntax.Token) {
		if leftTok == nil || rightTok == nil || leftTok == rightTok {
			return
		}
		lt, lok := ann.tokens[leftTok]
		rt, rok := ann.tokens[rightTok]
		if !lok || !rok {
			return
		}
		changed := false
		if lt.Single.Type != "" && lt.Single.Type == rt.Single.Type && lt.Single.Field == rt.Single.Field && len(lt.Single.Present) > 0 {
			rt.Single.Present = unionSortedStrings(rt.Single.Present, lt.Single.Present)
			changed = true
		}
		if len(lt.Dotted) > 0 && len(lt.Dotted) == len(rt.Dotted) {
			cloned := make([]docRef, len(rt.Dotted))
			copy(cloned, rt.Dotted)
			dottedChanged := false
			for i := range cloned {
				if lt.Dotted[i].Type != "" && lt.Dotted[i].Type == cloned[i].Type && lt.Dotted[i].Field == cloned[i].Field && len(lt.Dotted[i].Present) > 0 {
					cloned[i].Present = unionSortedStrings(cloned[i].Present, lt.Dotted[i].Present)
					dottedChanged = true
				}
			}
			if dottedChanged {
				rt.Dotted = cloned
				changed = true
			}
		}
		if changed {
			ann.tokens[rightTok] = rt
		}
	}

	var walkItemDiff func(it *elldiff.ItemDiff)
	var walkExprDiff func(ed *elldiff.ExprDiff)

	mergeBlockHeaders := func(lb, rb *syntax.Block) {
		if lb == nil || rb == nil {
			return
		}
		mergeToken(&lb.Type, &rb.Type)
		for i := 0; i < len(lb.Labels) && i < len(rb.Labels); i++ {
			mergeToken(&lb.Labels[i], &rb.Labels[i])
		}
		for i := 0; i < len(lb.FoldedLabels) && i < len(rb.FoldedLabels); i++ {
			mergeToken(&lb.FoldedLabels[i], &rb.FoldedLabels[i])
		}
	}

	mergeInlineHeaders := func(li, ri *syntax.InlineBlockExpr) {
		if li == nil || ri == nil {
			return
		}
		for i := 0; i < len(li.Labels) && i < len(ri.Labels); i++ {
			mergeToken(&li.Labels[i], &ri.Labels[i])
		}
	}

	walkExprDiff = func(ed *elldiff.ExprDiff) {
		if ed == nil {
			return
		}
		switch ed.Change {
		case elldiff.Unchanged:
			if li, okL := ed.LeftExpr.(*syntax.InlineBlockExpr); okL {
				if ri, okR := ed.RightExpr.(*syntax.InlineBlockExpr); okR {
					mergeInlineHeaders(li, ri)
				}
			}
		case elldiff.Modified:
			switch ed.Kind {
			case elldiff.ExprList:
				for _, el := range ed.Elements {
					walkExprDiff(el)
				}
			case elldiff.ExprObject:
				for _, ent := range ed.Entries {
					if ent == nil || ent.LeftEntry == nil || ent.RightEntry == nil {
						continue
					}
					if ent.Change == elldiff.Unchanged {
						mergeToken(&ent.LeftEntry.Key, &ent.RightEntry.Key)
					} else if ent.Change == elldiff.Modified && !isAtomicModifiedExpr(ent.ValueDiff) {
						mergeToken(&ent.LeftEntry.Key, &ent.RightEntry.Key)
						walkExprDiff(ent.ValueDiff)
					}
				}
			case elldiff.ExprBlockBody:
				for _, ch := range ed.Children {
					walkItemDiff(ch)
				}
			case elldiff.ExprInlineBlock:
				if len(ed.Children) > 0 {
					if li, okL := ed.LeftExpr.(*syntax.InlineBlockExpr); okL {
						if ri, okR := ed.RightExpr.(*syntax.InlineBlockExpr); okR {
							mergeInlineHeaders(li, ri)
						}
					}
					for _, ch := range ed.Children {
						walkItemDiff(ch)
					}
				}
			case elldiff.ExprCall:
				for _, arg := range ed.Args {
					walkExprDiff(arg)
				}
			}
		}
	}

	walkItemDiff = func(it *elldiff.ItemDiff) {
		if it == nil {
			return
		}
		switch it.Change {
		case elldiff.Unchanged:
			switch it.Kind {
			case elldiff.ItemAttribute:
				if la, okL := it.LeftItem.(*syntax.Attribute); okL {
					if ra, okR := it.RightItem.(*syntax.Attribute); okR {
						mergeToken(&la.Key, &ra.Key)
					}
				}
			case elldiff.ItemBlock:
				if lb, okL := it.LeftItem.(*syntax.Block); okL {
					if rb, okR := it.RightItem.(*syntax.Block); okR {
						mergeBlockHeaders(lb, rb)
					}
				}
			}
		case elldiff.Modified:
			switch it.Kind {
			case elldiff.ItemAttribute:
				if !isAtomicModifiedExpr(it.ValueDiff) {
					if la, okL := it.LeftItem.(*syntax.Attribute); okL {
						if ra, okR := it.RightItem.(*syntax.Attribute); okR {
							mergeToken(&la.Key, &ra.Key)
						}
					}
					walkExprDiff(it.ValueDiff)
				}
			case elldiff.ItemLetDecl:
				if !isAtomicModifiedExpr(it.LetDiff) {
					walkExprDiff(it.LetDiff)
				}
			case elldiff.ItemBlock:
				if isWholesaleBlockModified(it) {
					return
				}
				if !it.HeaderChanged {
					if lb, okL := it.LeftItem.(*syntax.Block); okL {
						if rb, okR := it.RightItem.(*syntax.Block); okR {
							mergeBlockHeaders(lb, rb)
						}
					}
				}
				for _, ch := range it.Children {
					walkItemDiff(ch)
				}
			}
		}
	}

	for _, it := range diff.Items {
		walkItemDiff(it)
	}
}
