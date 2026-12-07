package ir

import "github.com/envoy-little-lang/ell/internal/diag"

// --- Shared Core Specs ---

type DataSourceKind uint8

const (
	DataSourceUnset DataSourceKind = iota
	DataSourceFilename
	DataSourceInlineString
	DataSourceInlineBytes
	DataSourceEnvironmentVariable
)

type DataSource struct {
	Kind             DataSourceKind
	Value            string        // Filename, InlineString, or EnvironmentVariable
	Bytes            []byte        // InlineBytes
	WatchedDirectory *TypedMessage // Optional corev3.WatchedDirectory -> forces block form
	UseBlockForm     bool          // True when extra fields/Passthrough require block form
	Span             diag.Span
	Passthrough
}

type AddressKind uint8

const (
	AddressUnset AddressKind = iota
	AddressSocket
	AddressPipe
	AddressEnvoyInternal
)

type AddressSpec struct {
	Kind                   AddressKind
	IP                     string // SocketAddress.Address
	Port                   uint32 // SocketAddress.PortValue
	HasPort                bool   // Preserves explicit port = 0
	NamedPort              string // SocketAddress.NamedPort
	Protocol               string // "" or "TCP" (default), "UDP"
	IPv4Compat             bool
	ResolverName           string
	PipePath               string // Pipe.Path
	PipeMode               uint32 // Pipe.Mode (non-zero triggers block form)
	InternalServerListener string // EnvoyInternalAddress.ServerListenerName
	InternalEndpointID     string // EnvoyInternalAddress.EndpointId
	UseBlockForm           bool   // True when non-default fields or Passthrough present
	Span                   diag.Span
	Passthrough
}

type CidrRangeSpec struct {
	AddressPrefix string
	PrefixLen     *uint32
	Span          diag.Span
	Passthrough
}

type NamedExtension struct {
	Key   string        // Map key (e.g., filter name in typed_per_filter_config)
	Typed *TypedMessage // Mutually exclusive with Raw
	Raw   *RawExtension
	Span  diag.Span
}

type HeaderValueOptionSpec struct {
	Key              string
	Value            string
	AppendAction     string // "" (default APPEND_IF_EXISTS_OR_ADD), OVERWRITE_IF_EXISTS_OR_ADD, ADD_IF_ABSENT, OVERWRITE_IF_EXISTS
	AppendDeprecated *bool  // Preserves legacy BoolValue append field if set in input xDS
	KeepEmptyValue   bool
	Span             diag.Span
	Passthrough
}

type HeaderMutationsSpec struct {
	Options      []*HeaderValueOptionSpec // Ordered list preserving duplicates and interleaved actions
	Remove       []string
	UseShorthand bool // True => emit add {} / set {} shorthands; False => ordered header "<k>" {} blocks
	Span         diag.Span
	Passthrough
}

// --- Bootstrap ---

type BootstrapNode struct {
	Node                *NodeSpec
	Admin               *AdminSpec
	DynamicResources    *DynamicResourcesSpec
	LayeredRuntime      *TypedMessage
	StatsSinks          []*GenericExtensionSpec
	BootstrapExtensions []*GenericExtensionSpec
	OverloadManager     *TypedMessage
	Span                diag.Span
	Passthrough
}

type NodeSpec struct {
	ID       string
	Cluster  string
	Locality *LocalityIDSpec
	Metadata *ObjectValue
	Span     diag.Span
	Passthrough
}

type LocalityIDSpec struct {
	Region  string
	Zone    string
	SubZone string
	Span    diag.Span
	Passthrough
}

type AdminSpec struct {
	Address       *AddressSpec
	AccessLogs    []*AccessLogSpec
	AccessLogPath string
	ProfilePath   string
	Span          diag.Span
	Passthrough
}

type DynamicResourcesSpec struct {
	LDSConfig *TypedMessage
	CDSConfig *TypedMessage
	ADSConfig *TypedMessage
	Span      diag.Span
	Passthrough
}

type GenericExtensionSpec struct {
	Name  string
	Typed *TypedMessage
	Raw   *RawExtension
	Span  diag.Span
	Passthrough
}

// --- LDS (Listener, FilterChain, TLS, Network Filters) ---

type ListenerSpec struct {
	StatPrefix                       string
	Address                          *AddressSpec
	AdditionalAddresses              []*AddressSpec
	InternalListener                 *EmptySpec
	ListenerFilters                  []*ListenerFilterSpec
	ListenerFiltersTimeout           *DurationValue
	ContinueOnListenerFiltersTimeout bool
	AccessLogs                       []*AccessLogSpec
	FilterChains                     []*FilterChainSpec
	DefaultFilterChain               *FilterChainSpec
	PerConnectionBufferLimit         *uint32 // wrapperspb.UInt32Value
	EnableReusePort                  *bool   // wrapperspb.BoolValue
	Transparent                      *bool   // wrapperspb.BoolValue
	Freebind                         *bool   // wrapperspb.BoolValue
	Span                             diag.Span
	Passthrough
}

type ListenerFilterSpec struct {
	ShortName      string        // "tls_inspector", "http_inspector", "proxy_protocol", or ""
	FilterName     string        // Explicit Envoy filter name when non-canonical or Tier-2/3
	HasEmptyConfig bool          // True => emit empty typed_config submessage (e.g., TlsInspector{})
	Typed          *TypedMessage // Populated for non-empty Tier-1/Tier-2 config
	Raw            *RawExtension // Populated for Tier-3 any/any_raw
	FilterDisabled *TypedMessage
	Span           diag.Span
	Passthrough
}

type FilterChainSpec struct {
	Name            string
	Match           *FilterChainMatchSpec
	TransportSocket *TransportSocketSpec
	Filters         []*NetworkFilterSpec // Strict declaration order preserved
	Span            diag.Span
	Passthrough
}

type FilterChainMatchSpec struct {
	DestinationPort      *uint32
	PrefixRanges         []*CidrRangeSpec
	ServerNames          []string
	TransportProtocol    string
	ApplicationProtocols []string
	SourcePrefixRanges   []*CidrRangeSpec
	SourcePorts          []uint32
	AddressSuffix        string
	SuffixLen            *uint32
	Span                 diag.Span
	Passthrough
}

type TransportSocketSpec struct {
	SocketName string          // Empty => canonical "envoy.transport_sockets.tls"; non-empty preserves custom/legacy name
	TLS        *TlsContextSpec // Populated for Tier-1 tls { ... }
	Typed      *TypedMessage   // Populated for Tier-2 transport_socket "<name>" { typed ... }
	Raw        *RawExtension   // Populated for Tier-3 transport_socket "<name>" { any / any_raw ... }
	Span       diag.Span
	Passthrough
}

type TlsContextSpec struct {
	IsDownstream             bool
	SNI                      string // UpstreamTlsContext.Sni
	Certificates             []*TlsCertificateSpec
	CertificateSDS           []*SDSRefValue
	Validation               *ValidationContextSpec
	ValidationSDS            *SDSRefValue
	CombinedValidation       *CombinedValidationContextSpec
	ALPNProtocols            []string
	MinVersion               string // e.g., "TLSv1_2"
	MaxVersion               string
	CipherSuites             []string
	RequireClientCertificate *bool // DownstreamTlsContext.RequireClientCertificate
	AllowRenegotiation       bool  // UpstreamTlsContext.AllowRenegotiation
	Span                     diag.Span
	Passthrough
}

type CombinedValidationContextSpec struct {
	DefaultValidation *ValidationContextSpec
	ValidationSDS     *SDSRefValue
	Span              diag.Span
	Passthrough
}

type TlsCertificateSpec struct {
	Chain            *DataSource
	PrivateKey       *DataSource
	Password         *DataSource
	OCSPStaple       *DataSource
	WatchedDirectory *TypedMessage
	Span             diag.Span
	Passthrough
}

type ValidationContextSpec struct {
	TrustedCA                 *DataSource
	CRL                       *DataSource
	MatchTypedSubjectAltNames []*TypedMessage
	OnlyVerifyLeafCertCRL     bool
	WatchedDirectory          *TypedMessage
	Span                      diag.Span
	Passthrough
}

type NetworkFilterKind uint8

const (
	NetworkFilterHCM NetworkFilterKind = iota + 1
	NetworkFilterTcpProxy
	NetworkFilterGeneric
)

type NetworkFilterSpec struct {
	Kind       NetworkFilterKind
	FilterName string // Empty => canonical Tier-1 name; non-empty preserves custom/legacy name
	HCM        *HttpConnectionManagerSpec
	TcpProxy   *TcpProxySpec
	Typed      *TypedMessage // Kind == NetworkFilterGeneric (Tier-2)
	Raw        *RawExtension // Kind == NetworkFilterGeneric (Tier-3)
	Span       diag.Span
	Passthrough
}

// --- HCM, AccessLog, HTTP Filters & TcpProxy ---

type HttpConnectionManagerSpec struct {
	FilterName                string // Non-empty when non-canonical (e.g., "envoy.http_connection_manager")
	StatPrefix                string
	RouteConfig               *RouteConfigSpec // Inline route_config
	RDS                       *RdsSpec         // Dynamic RDS
	AccessLogs                []*AccessLogSpec
	HttpFilters               []*HttpFilterSpec // Strict evaluation order preserved
	CodecType                 string
	UseRemoteAddress          *bool // wrapperspb.BoolValue (false != nil)
	XffNumTrustedHops         uint32
	StreamIdleTimeout         *DurationValue
	RequestTimeout            *DurationValue
	RequestHeadersTimeout     *DurationValue
	DrainTimeout              *DurationValue
	DelayedCloseTimeout       *DurationValue
	ServerName                string
	GenerateRequestID         *bool // wrapperspb.BoolValue
	UpgradeConfigs            []*UpgradeConfigSpec
	CommonHttpProtocolOptions *TypedMessage
	Http2                     *Http2OptionsSpec
	Tracing                   *TracingSpec
	Span                      diag.Span
	Passthrough
}

type TracingSpec struct {
	RandomSampling *float64 // envoy.type.v3.Percent.Value
	Provider       *GenericExtensionSpec
	Span           diag.Span
	Passthrough
}

type RdsSpec struct {
	RouteConfigName string
	ConfigSource    *TypedMessage
	Span            diag.Span
	Passthrough
}

type UpgradeConfigSpec struct {
	UpgradeType string
	Enabled     *bool
	Filters     []*HttpFilterSpec
	Span        diag.Span
	Passthrough
}

type AccessLogSpec struct {
	ShortName string        // "file", "stdout", "stderr", or ""
	Name      string        // Explicit Envoy name if non-canonical or Tier-2/3
	Path      string        // FileAccessLog.Path (valid only for "file")
	LogFormat *TypedMessage // Optional structured format
	Typed     *TypedMessage // Generic Tier-2 access_log
	Raw       *RawExtension // Generic Tier-3 access_log
	Filter    *TypedMessage // AccessLogFilter
	Span      diag.Span
	Passthrough
}

type HttpFilterSpec struct {
	ShortName      string // Tier-1 shorthand ("router", "cors", "rbac", ...) or ""
	FilterName     string // Explicit Envoy filter name (always set for Tier-2/3 or non-canonical Tier-1)
	IsOptional     bool
	Disabled       bool
	HasEmptyConfig bool          // True => empty typed_config submessage (e.g., Router{})
	Typed          *TypedMessage // Tier-1 configured fields or Tier-2 typed "..." { ... }
	Raw            *RawExtension // Tier-3 any / any_raw
	Span           diag.Span
	Passthrough
}

type TcpProxySpec struct {
	FilterName         string
	StatPrefix         string
	Cluster            string
	WeightedClusters   []*WeightedClusterSpec
	IdleTimeout        *DurationValue
	AccessLogs         []*AccessLogSpec
	MaxConnectAttempts *uint32
	TunnelingConfig    *TcpTunnelingConfigSpec
	Span               diag.Span
	Passthrough
}

type TcpTunnelingConfigSpec struct {
	Hostname                 string
	UsePost                  bool
	HeadersToAdd             *HeaderMutationsSpec
	PropagateResponseHeaders bool
	PostPath                 string
	Span                     diag.Span
	Passthrough
}

// --- RDS (RouteConfiguration, VirtualHost, Route) ---

type RouteConfigSpec struct {
	Name                string
	VirtualHosts        []*VirtualHostSpec
	InternalOnlyHeaders []string
	RequestHeaders      *HeaderMutationsSpec
	ResponseHeaders     *HeaderMutationsSpec
	ValidateClusters    *bool
	Span                diag.Span
	Passthrough
}

type VirtualHostSpec struct {
	Name                 string
	Domains              []string
	Routes               []*RouteSpec // Strict match order preserved
	RequestHeaders       *HeaderMutationsSpec
	ResponseHeaders      *HeaderMutationsSpec
	RetryPolicy          *RetryPolicySpec
	TypedPerFilterConfig []*NamedExtension // Sorted by Key on decompile
	Span                 diag.Span
	Passthrough
}

type PathMatchKind uint8

const (
	PathMatchUnset PathMatchKind = iota
	PathMatchPrefix
	PathMatchExact
	PathMatchSafeRegex
	PathMatchPathSeparatedPrefix
	PathMatchConnectMatcher
)

type RouteMatchSpec struct {
	PathKind       PathMatchKind
	PathValue      string
	ConnectMatcher *EmptySpec // Non-nil when PathKind == PathMatchConnectMatcher
	CaseSensitive  *bool
	Headers        []*TypedMessage // HeaderMatcher entries
	QueryParams    []*TypedMessage // QueryParameterMatcher entries
	Grpc           *EmptySpec      // Non-nil => GrpcRouteMatch{} present
	Span           diag.Span
	Passthrough
}

type EmptySpec struct {
	Span diag.Span
	Passthrough
}

type RouteActionKind uint8

const (
	RouteActionUnset RouteActionKind = iota
	RouteActionForward
	RouteActionRedirect
	RouteActionDirectResponse
)

type RouteSpec struct {
	Name                 string
	Match                *RouteMatchSpec
	ActionKind           RouteActionKind
	Forward              *ForwardActionSpec
	Redirect             *RedirectActionSpec
	DirectResponse       *DirectResponseSpec
	RequestHeaders       *HeaderMutationsSpec
	ResponseHeaders      *HeaderMutationsSpec
	TypedPerFilterConfig []*NamedExtension
	Metadata             *ObjectValue
	Span                 diag.Span
	Passthrough
}

type ForwardActionSpec struct {
	Cluster            string
	ClusterHeader      string
	WeightedClusters   []*WeightedClusterSpec
	PrefixRewrite      string
	HostRewriteLiteral string
	Timeout            *DurationValue
	IdleTimeout        *DurationValue
	RetryPolicy        *RetryPolicySpec
	Priority           string
	UpgradeConfigs     []*RouteUpgradeConfigSpec
	Span               diag.Span
	Passthrough
}

type RouteUpgradeConfigSpec struct {
	UpgradeType   string
	Enabled       *bool
	ConnectConfig *EmptySpec
	Span          diag.Span
	Passthrough
}

type WeightedClusterSpec struct {
	Name                 string
	Weight               *uint32
	RequestHeaders       *HeaderMutationsSpec
	ResponseHeaders      *HeaderMutationsSpec
	TypedPerFilterConfig []*NamedExtension
	Span                 diag.Span
	Passthrough
}

type RedirectActionSpec struct {
	HostRedirect   string
	PathRedirect   string
	PrefixRewrite  string
	HttpsRedirect  *bool
	SchemeRedirect string
	PortRedirect   uint32
	ResponseCode   string
	StripQuery     bool
	Span           diag.Span
	Passthrough
}

type DirectResponseSpec struct {
	Status uint32
	Body   *DataSource
	Span   diag.Span
	Passthrough
}

type RetryPolicySpec struct {
	RetryOnRaw           string   // Exact original string (preserved when UseListForm == false)
	RetryOnTokens        []string // Populated when UseListForm == true
	UseListForm          bool     // True iff strings.Join(tokens, ",") == raw with trimmed non-empty tokens
	NumRetries           *uint32  // wrapperspb.UInt32Value
	PerTryTimeout        *DurationValue
	RetriableStatusCodes []uint32
	Span                 diag.Span
	Passthrough
}

// --- CDS (Cluster, CircuitBreakers, OutlierDetection, HealthCheck) ---

type ClusterSpec struct {
	DiscoveryType            string        // STATIC, STRICT_DNS, LOGICAL_DNS, EDS, ORIGINAL_DST
	CustomClusterType        *TypedMessage // Cluster.CustomClusterType
	ConnectTimeout           *DurationValue
	LbPolicy                 string
	PerConnectionBufferLimit *uint32 // wrapperspb.UInt32Value (byte-size field)
	CircuitBreakers          *CircuitBreakersSpec
	OutlierDetection         *OutlierDetectionSpec
	HealthChecks             []*HealthCheckSpec
	TransportSocket          *TransportSocketSpec
	Endpoints                *EndpointsSpec // Inline load_assignment
	EDS                      *EdsSpec       // Dynamic EDS config
	Http2                    *Http2OptionsSpec
	UpstreamProtocolOptions  *TypedMessage
	ProtocolOptions          []*NamedExtension // Non-HttpProtocolOptions or multi-entry typed_extension_protocol_options
	DnsRefreshRate           *DurationValue
	RespectDnsTTL            bool
	Span                     diag.Span
	Passthrough
}

type CircuitBreakersSpec struct {
	Thresholds []*CircuitBreakerThresholdSpec
	Span       diag.Span
	Passthrough
}

type CircuitBreakerThresholdSpec struct {
	Priority           string  // "DEFAULT" or "HIGH"
	MaxConnections     *uint32 // wrapperspb.UInt32Value (0 != nil)
	MaxPendingRequests *uint32
	MaxRequests        *uint32
	MaxRetries         *uint32
	TrackRemaining     bool
	Span               diag.Span
	Passthrough
}

type OutlierDetectionSpec struct {
	Consecutive5xx           *uint32
	Interval                 *DurationValue
	BaseEjectionTime         *DurationValue
	MaxEjectionPercent       *uint32
	EnforcingConsecutive5xx  *uint32
	SuccessRateMinimumHosts  *uint32
	SuccessRateRequestVolume *uint32
	Span                     diag.Span
	Passthrough
}

type HealthCheckKind uint8

const (
	HealthCheckUnset HealthCheckKind = iota
	HealthCheckHTTP
	HealthCheckTCP
	HealthCheckGRPC
	HealthCheckCustom
)

type HealthCheckSpec struct {
	Timeout            *DurationValue
	Interval           *DurationValue
	UnhealthyThreshold *uint32 // wrapperspb.UInt32Value
	HealthyThreshold   *uint32 // wrapperspb.UInt32Value
	InitialJitter      *DurationValue
	IntervalJitter     *DurationValue
	NoTrafficInterval  *DurationValue
	ReuseConnection    *bool // wrapperspb.BoolValue
	Kind               HealthCheckKind
	HTTP               *HttpHealthCheckSpec
	TCP                *TcpHealthCheckSpec
	GRPC               *GrpcHealthCheckSpec
	Custom             *TypedMessage
	Span               diag.Span
	Passthrough
}

type HttpHealthCheckSpec struct {
	Host             string
	Path             string
	ServiceName      string
	CodecClientType  string
	ExpectedStatuses []*Int64RangeSpec
	Span             diag.Span
	Passthrough
}

type Int64RangeSpec struct {
	Start int64
	End   int64
	Span  diag.Span
	Passthrough
}

type TcpHealthCheckSpec struct {
	Send    *HealthCheckPayloadSpec
	Receive []*HealthCheckPayloadSpec
	Span    diag.Span
	Passthrough
}

type HealthCheckPayloadSpec struct {
	Text   string
	Binary []byte
	Span   diag.Span
	Passthrough
}

type GrpcHealthCheckSpec struct {
	ServiceName string
	Authority   string
	Span        diag.Span
	Passthrough
}

type EdsSpec struct {
	ServiceName string
	EDSConfig   *TypedMessage
	Span        diag.Span
	Passthrough
}

type Http2OptionsSpec struct {
	MaxConcurrentStreams        *uint32
	InitialStreamWindowSize     *uint32 // Byte-size field
	InitialConnectionWindowSize *uint32 // Byte-size field
	AllowConnect                bool
	Span                        diag.Span
	Passthrough
}

// --- EDS (ClusterLoadAssignment, Locality, Endpoint) ---

type EndpointsSpec struct {
	ClusterName string
	Localities  []*LocalityEndpointsSpec
	Policy      *TypedMessage
	Span        diag.Span
	Passthrough
}

type LocalityEndpointsSpec struct {
	Region              string
	Zone                string
	SubZone             string
	Endpoints           []*EndpointSpec
	Priority            uint32
	LoadBalancingWeight *uint32
	Span                diag.Span
	Passthrough
}

type EndpointSpec struct {
	Address      *AddressSpec
	HealthStatus string
	Weight       *uint32 // wrapperspb.UInt32Value
	Hostname     string
	Metadata     *ObjectValue
	Span         diag.Span
	Passthrough
}

// --- SDS (Secret) ---

type SecretKind uint8

const (
	SecretUnset SecretKind = iota
	SecretTlsCertificate
	SecretValidationContext
	SecretSessionTicketKeys
	SecretGenericSecret
)

type SecretSpec struct {
	Name              string
	Kind              SecretKind
	TlsCertificate    *TlsCertificateSpec
	ValidationContext *ValidationContextSpec
	SessionTicketKeys []*DataSource
	GenericSecret     *DataSource
	Span              diag.Span
	Passthrough
}
