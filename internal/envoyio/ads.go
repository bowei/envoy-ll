package envoyio

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"time"

	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	discoveryv3 "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
)

// Canonical Envoy xDS v3 type URLs used by the SotW ADS client.
const (
	TypeURLListener = "type.googleapis.com/envoy.config.listener.v3.Listener"
	TypeURLRoute    = "type.googleapis.com/envoy.config.route.v3.RouteConfiguration"
	TypeURLCluster  = "type.googleapis.com/envoy.config.cluster.v3.Cluster"
	TypeURLEndpoint = "type.googleapis.com/envoy.config.endpoint.v3.ClusterLoadAssignment"
	TypeURLSecret   = "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.Secret"

	typeURLHCM                  = "type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager"
	typeURLDownstreamTLSContext = "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext"
	typeURLUpstreamTLSContext   = "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext"
)

const (
	// DefaultADSTimeout is the default overall collection deadline for ADS snapshots.
	DefaultADSTimeout = 10 * time.Second
	// DefaultADSQuiescenceTimeout is the default Wave-2 idle cutoff after the last received response.
	DefaultADSQuiescenceTimeout = 500 * time.Millisecond
)

// ADSOptions configures the Envoy xDS v3 SotW ADS gRPC snapshot client.
type ADSOptions struct {
	ServerAddr        string                 // "host:port"
	NodeID            string                 // Required corev3.Node.Id
	NodeCluster       string                 // Optional corev3.Node.Cluster
	IncludeEDS        bool                   // Controls Wave-2 EDS subscription (CLI defaults to true for ADS)
	Timeout           time.Duration          // Overall collection deadline (default: 10s)
	QuiescenceTimeout time.Duration          // Wave-2 idle cutoff (default: 500ms)
	TLS               bool                   // Use TLS transport credentials
	CACertPath        string                 // Optional PEM CA bundle path
	Registry          *schema.SchemaRegistry // Required for unpacking resources & extracting refs

	// DialContext optionally overrides the network dialer (for in-process bufconn tests).
	DialContext func(ctx context.Context, addr string) (net.Conn, error)
}

// DefaultADSOptions returns ADSOptions initialized with Proposal 05 defaults
// (IncludeEDS: true, Timeout: 10s, QuiescenceTimeout: 500ms).
func DefaultADSOptions() ADSOptions {
	return ADSOptions{
		IncludeEDS:        true,
		Timeout:           DefaultADSTimeout,
		QuiescenceTimeout: DefaultADSQuiescenceTimeout,
	}
}

// ADSSnapshot holds the ordered resource envelopes collected from a SotW ADS server.
type ADSSnapshot struct {
	Envelopes   []*schema.XDSMessage // Ordered LDS -> RDS -> CDS -> EDS -> SDS
	Versions    map[string]string    // TypeURL -> last VersionInfo
	Partial     bool                 // True if a Wave-2 dependent type timed out after quiescence
	SecretNames []string             // Sorted SDS secret names collected (never includes secret payloads)
}

// ADSFetcher collects a snapshot of xDS v3 resources from a SotW ADS server.
type ADSFetcher interface {
	FetchSnapshot(ctx context.Context) (*ADSSnapshot, []diag.Diagnostic)
}

// ADSClient implements Envoy xDS v3 State-of-the-World (SotW) ADS snapshot
// collection over AggregatedDiscoveryService/StreamAggregatedResources.
type ADSClient struct {
	opts       ADSOptions
	reg        *schema.SchemaRegistry
	tlsConfig  *tls.Config
	timeout    time.Duration
	quiescence time.Duration
}

var _ ADSFetcher = (*ADSClient)(nil)

// NewADSClient validates opts and constructs an ADSClient.
func NewADSClient(opts ADSOptions) (*ADSClient, error) {
	addr := strings.TrimSpace(opts.ServerAddr)
	if addr == "" {
		return nil, &IOError{
			Diagnostic: diag.Diagnostic{
				Code:     CodeInvalidAdminURL,
				Severity: diag.SeverityError,
				Message:  "xDS server address is empty",
				Hint:     "provide a host:port target via --xds-server",
			},
			Category: CategoryUsage,
		}
	}
	nodeID := strings.TrimSpace(opts.NodeID)
	if nodeID == "" {
		return nil, &IOError{
			Diagnostic: diag.Diagnostic{
				Code:     CodeMissingNodeID,
				Severity: diag.SeverityError,
				Message:  "--node-id is required when connecting to an xDS ADS server",
				Hint:     "specify a node identifier via --node-id <id>",
			},
			Category: CategoryUsage,
		}
	}
	if opts.CACertPath != "" && !opts.TLS {
		return nil, &IOError{
			Diagnostic: diag.Diagnostic{
				Code:     CodeInvalidTLSConfig,
				Severity: diag.SeverityError,
				Message:  "--ca-cert requires --tls when connecting to --xds-server",
				Hint:     "pass --tls alongside --ca-cert",
			},
			Category: CategoryUsage,
		}
	}

	var tlsCfg *tls.Config
	if opts.TLS {
		var err error
		tlsCfg, err = buildTLSConfig(opts.CACertPath)
		if err != nil {
			return nil, err
		}
	}

	reg := opts.Registry
	if reg == nil {
		var err error
		reg, err = schema.NewRegistry(schema.RegistryOptions{})
		if err != nil {
			return nil, &IOError{
				Diagnostic: diag.Diagnostic{
					Code:     CodeADSStreamError,
					Severity: diag.SeverityError,
					Message:  fmt.Sprintf("failed to initialize default SchemaRegistry: %v", err),
				},
				Category: CategoryEnvoyFailure,
				Cause:    err,
			}
		}
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultADSTimeout
	}
	quiescence := opts.QuiescenceTimeout
	if quiescence <= 0 {
		quiescence = DefaultADSQuiescenceTimeout
	}
	if quiescence > timeout {
		quiescence = timeout
	}

	opts.ServerAddr = addr
	opts.NodeID = nodeID
	opts.Registry = reg

	return &ADSClient{
		opts:       opts,
		reg:        reg,
		tlsConfig:  tlsCfg,
		timeout:    timeout,
		quiescence: quiescence,
	}, nil
}

// FetchSnapshot executes the deterministic two-wave SotW ADS collection
// algorithm (Wave 1: wildcard CDS + LDS; Wave 2: targeted EDS, RDS, SDS) and
// returns a deterministically ordered ADSSnapshot.
func (c *ADSClient) FetchSnapshot(ctx context.Context) (*ADSSnapshot, []diag.Diagnostic) {
	if c == nil {
		return nil, []diag.Diagnostic{{
			Code:     CodeADSStreamError,
			Severity: diag.SeverityError,
			Message:  "uninitialized ADS client",
		}}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	streamCtx, streamCancel := context.WithTimeout(ctx, c.timeout)
	defer streamCancel()

	conn, err := c.dial()
	if err != nil {
		return nil, []diag.Diagnostic{{
			Code:     CodeADSStreamError,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to create gRPC client for xDS server %q: %v", c.opts.ServerAddr, err),
			Hint:     "verify --xds-server address and TLS configuration",
		}}
	}
	defer conn.Close()

	adsClient := discoveryv3.NewAggregatedDiscoveryServiceClient(conn)
	stream, err := adsClient.StreamAggregatedResources(streamCtx)
	if err != nil {
		return nil, []diag.Diagnostic{classifyADSError(err, streamCtx, c.opts.ServerAddr, c.timeout, false)}
	}

	node := &corev3.Node{
		Id:            c.opts.NodeID,
		Cluster:       c.opts.NodeCluster,
		UserAgentName: "ell",
	}

	type recvResult struct {
		resp *discoveryv3.DiscoveryResponse
		err  error
	}
	recvCh := make(chan recvResult, 8)
	go func() {
		defer close(recvCh)
		for {
			resp, rerr := stream.Recv()
			select {
			case recvCh <- recvResult{resp: resp, err: rerr}:
			case <-streamCtx.Done():
				return
			}
			if rerr != nil {
				return
			}
		}
	}()

	abortStream := func() {
		_ = stream.CloseSend()
		streamCancel()
		for range recvCh {
		}
	}

	// closeStreamGraceful flushes CloseSend() (ensuring the final ACK reaches the
	// server before teardown) and waits briefly for the server to close its half
	// before cancelling the stream context.
	closeStreamGraceful := func() {
		_ = stream.CloseSend()
		grace := time.NewTimer(100 * time.Millisecond)
		defer grace.Stop()
	drain:
		for {
			select {
			case _, ok := <-recvCh:
				if !ok {
					break drain
				}
			case <-grace.C:
				break drain
			}
		}
		streamCancel()
		for range recvCh {
		}
	}

	// Track requested types, requested names, received flags, versions, and envelopes.
	requestedNames := map[string][]string{
		TypeURLCluster:  nil,
		TypeURLListener: nil,
	}
	receivedTypes := make(map[string]bool, 5)
	versions := make(map[string]string, 5)
	resourcesByType := make(map[string][]*schema.XDSMessage, 5)

	var diags []diag.Diagnostic
	var anyResponseReceived bool
	var wave2Started bool
	var partial bool

	sendRequest := func(typeURL string, names []string, version, nonce string) error {
		req := &discoveryv3.DiscoveryRequest{
			VersionInfo:   version,
			Node:          node,
			ResourceNames: names,
			TypeUrl:       typeURL,
			ResponseNonce: nonce,
		}
		return stream.Send(req)
	}

	// Wave 1: wildcard CDS and LDS requests.
	for _, wave1Type := range []string{TypeURLCluster, TypeURLListener} {
		if err := sendRequest(wave1Type, nil, "", ""); err != nil && !errors.Is(err, io.EOF) {
			abortStream()
			return nil, []diag.Diagnostic{classifyADSError(err, streamCtx, c.opts.ServerAddr, c.timeout, false)}
		}
	}

	var quiesceTimer *time.Timer
	var quiesceCh <-chan time.Time
	armQuiescence := func() {
		if quiesceTimer == nil {
			quiesceTimer = time.NewTimer(c.quiescence)
		} else {
			quiesceTimer.Reset(c.quiescence)
		}
		quiesceCh = quiesceTimer.C
	}
	stopQuiescence := func() {
		if quiesceTimer != nil {
			quiesceTimer.Stop()
		}
		quiesceCh = nil
	}
	defer stopQuiescence()

	startWave2 := func() (sentAny bool, sendErr error) {
		wave2Started = true
		refs := extractADSReferences(resourcesByType[TypeURLCluster], resourcesByType[TypeURLListener], c.reg)

		type wave2Sub struct {
			typeURL string
			names   []string
		}
		var subs []wave2Sub
		if c.opts.IncludeEDS && len(refs.edsNames) > 0 {
			subs = append(subs, wave2Sub{typeURL: TypeURLEndpoint, names: refs.edsNames})
		}
		if len(refs.rdsNames) > 0 {
			subs = append(subs, wave2Sub{typeURL: TypeURLRoute, names: refs.rdsNames})
		}
		if len(refs.sdsNames) > 0 {
			subs = append(subs, wave2Sub{typeURL: TypeURLSecret, names: refs.sdsNames})
		}

		for _, sub := range subs {
			requestedNames[sub.typeURL] = sub.names
			if err := sendRequest(sub.typeURL, sub.names, "", ""); err != nil && !errors.Is(err, io.EOF) {
				return sentAny, err
			}
			sentAny = true
		}
		return sentAny, nil
	}

	allPendingSatisfied := func() bool {
		for typeURL := range requestedNames {
			if !receivedTypes[typeURL] {
				return false
			}
		}
		return true
	}

loop:
	for {
		select {
		case item, ok := <-recvCh:
			if !ok {
				if !anyResponseReceived {
					abortStream()
					return nil, []diag.Diagnostic{classifyADSError(streamCtx.Err(), streamCtx, c.opts.ServerAddr, c.timeout, false)}
				}
				if !allPendingSatisfied() {
					partial = true
				}
				break loop
			}
			if item.err != nil {
				if errors.Is(item.err, io.EOF) {
					if !anyResponseReceived {
						abortStream()
						return nil, []diag.Diagnostic{{
							Code:     CodeADSStreamError,
							Severity: diag.SeverityError,
							Message:  fmt.Sprintf("xDS ADS server %q closed stream before sending any resources", c.opts.ServerAddr),
							Hint:     "verify node ID, cluster name, and control-plane snapshot configuration",
						}}
					}
					if !allPendingSatisfied() {
						partial = true
					}
					break loop
				}

				if isADSTimeoutError(item.err, streamCtx) {
					if !anyResponseReceived {
						abortStream()
						return nil, []diag.Diagnostic{classifyADSError(item.err, streamCtx, c.opts.ServerAddr, c.timeout, false)}
					}
					partial = true
					break loop
				}

				abortStream()
				return nil, []diag.Diagnostic{classifyADSError(item.err, streamCtx, c.opts.ServerAddr, c.timeout, anyResponseReceived)}
			}

			resp := item.resp
			if resp == nil {
				continue
			}

			anyResponseReceived = true
			rawTypeURL := resp.GetTypeUrl()
			normTypeURL := c.reg.NormalizeTypeURL(rawTypeURL)
			if normTypeURL == "" {
				normTypeURL = rawTypeURL
			}

			// Immediate ACK carrying VersionInfo, ResponseNonce, TypeUrl, and exact requested ResourceNames.
			ackNames := requestedNames[normTypeURL]
			if ackNames == nil {
				ackNames = requestedNames[rawTypeURL]
			}
			if err := sendRequest(rawTypeURL, ackNames, resp.GetVersionInfo(), resp.GetNonce()); err != nil && !errors.Is(err, io.EOF) {
				abortStream()
				return nil, []diag.Diagnostic{classifyADSError(err, streamCtx, c.opts.ServerAddr, c.timeout, anyResponseReceived)}
			}

			versions[normTypeURL] = resp.GetVersionInfo()
			receivedTypes[normTypeURL] = true

			envelopes, unpackDiags, fatalErr := unpackDiscoveryResources(resp, c.reg)
			diags = append(diags, unpackDiags...)
			if fatalErr != nil {
				abortStream()
				return nil, append(diags, diag.Diagnostic{
					Code:     CodeADSStreamError,
					Severity: diag.SeverityError,
					Message:  fmt.Sprintf("failed to decode xDS resource in %q response from %q: %v", normTypeURL, c.opts.ServerAddr, fatalErr),
				})
			}
			// SotW replaces the current set for this type URL.
			resourcesByType[normTypeURL] = envelopes

			// Transition from Wave 1 to Wave 2 once both CDS and LDS have arrived.
			if !wave2Started && receivedTypes[TypeURLCluster] && receivedTypes[TypeURLListener] {
				sentAny, sendErr := startWave2()
				if sendErr != nil {
					abortStream()
					return nil, append(diags, classifyADSError(sendErr, streamCtx, c.opts.ServerAddr, c.timeout, anyResponseReceived))
				}
				if !sentAny {
					break loop
				}
				armQuiescence()
				continue
			}

			if wave2Started && allPendingSatisfied() {
				break loop
			}

			// Keep quiescence timer active after any response so partial servers never hang until --timeout.
			armQuiescence()

		case <-quiesceCh:
			// If Wave 1 partially responded (e.g., CDS without LDS), trigger Wave 2 for whatever refs we have.
			if !wave2Started {
				sentAny, sendErr := startWave2()
				if sendErr != nil {
					abortStream()
					return nil, append(diags, classifyADSError(sendErr, streamCtx, c.opts.ServerAddr, c.timeout, anyResponseReceived))
				}
				if sentAny {
					armQuiescence()
					continue
				}
			}
			if !allPendingSatisfied() {
				partial = true
			}
			break loop

		case <-streamCtx.Done():
			if !anyResponseReceived {
				abortStream()
				return nil, []diag.Diagnostic{classifyADSError(streamCtx.Err(), streamCtx, c.opts.ServerAddr, c.timeout, false)}
			}
			if !allPendingSatisfied() {
				partial = true
			}
			break loop
		}
	}

	stopQuiescence()
	closeStreamGraceful()

	if partial {
		missingDesc := formatMissingADSTypes(requestedNames, receivedTypes)
		if missingDesc != "" {
			diags = append(diags, diag.Diagnostic{
				Code:     CodeWarnADSPartial,
				Severity: diag.SeverityWarning,
				Message:  fmt.Sprintf("SotW ADS snapshot is partial after %s quiescence window; missing responses for: %s", c.quiescence, missingDesc),
				Hint:     "verify that the xDS control plane serves all referenced EDS/RDS/SDS resources or increase --timeout",
			})
		}
	}

	envelopes, secretNames := assembleAndSortADSEnvelopes(resourcesByType)
	snap := &ADSSnapshot{
		Envelopes:   envelopes,
		Versions:    versions,
		Partial:     partial,
		SecretNames: secretNames,
	}
	return snap, diags
}

func (c *ADSClient) dial() (*grpc.ClientConn, error) {
	target := c.opts.ServerAddr
	var dialOpts []grpc.DialOption

	if c.opts.TLS {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(credentials.NewTLS(c.tlsConfig.Clone())))
	} else {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}

	if c.opts.DialContext != nil {
		dialOpts = append(dialOpts, grpc.WithContextDialer(c.opts.DialContext))
		if !strings.Contains(target, "://") {
			target = "passthrough:///" + target
		}
	}

	return grpc.NewClient(target, dialOpts...)
}

func isADSTimeoutError(err error, streamCtx context.Context) bool {
	if err == nil {
		return streamCtx != nil && errors.Is(streamCtx.Err(), context.DeadlineExceeded)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if st, ok := status.FromError(err); ok && st.Code() == codes.DeadlineExceeded {
		return true
	}
	return streamCtx != nil && errors.Is(streamCtx.Err(), context.DeadlineExceeded)
}

func classifyADSError(err error, streamCtx context.Context, addr string, timeout time.Duration, anyReceived bool) diag.Diagnostic {
	if !anyReceived && isADSTimeoutError(err, streamCtx) {
		return diag.Diagnostic{
			Code:     CodeADSTimeout,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("SotW ADS snapshot collection from %q timed out after %s with zero resources received", addr, timeout),
			Hint:     "verify --xds-server reachability, --node-id matching, or increase --timeout",
		}
	}
	hint := "verify --xds-server address, TLS/CA settings, and xDS v3 SotW ADS support"
	if err != nil && isTLSError(err) {
		hint = "verify --tls and supply the server's CA certificate bundle via --ca-cert"
	}
	return diag.Diagnostic{
		Code:     CodeADSStreamError,
		Severity: diag.SeverityError,
		Message:  fmt.Sprintf("SotW ADS gRPC error from %q: %v", addr, err),
		Hint:     hint,
	}
}

func unpackDiscoveryResources(resp *discoveryv3.DiscoveryResponse, reg *schema.SchemaRegistry) ([]*schema.XDSMessage, []diag.Diagnostic, error) {
	var envelopes []*schema.XDSMessage
	var diags []diag.Diagnostic

	for _, resAny := range resp.GetResources() {
		if resAny == nil {
			continue
		}
		resTypeURL := resAny.GetTypeUrl()
		if resTypeURL == "" {
			resTypeURL = resp.GetTypeUrl()
		}
		mt, ok := reg.FindMessageByURL(resTypeURL)
		if !ok {
			diags = append(diags, diag.Diagnostic{
				Code:     CodeWarnADSUnregistered,
				Severity: diag.SeverityWarning,
				Message:  fmt.Sprintf("SotW ADS response contained unregistered top-level resource type %q; skipping resource", resTypeURL),
				Hint:     "supply --descriptor-set containing this protobuf type to include it in the snapshot",
			})
			continue
		}

		msg := mt.New().Interface()
		if err := proto.Unmarshal(resAny.GetValue(), msg); err != nil {
			return nil, diags, fmt.Errorf("unmarshal %s: %w", resTypeURL, err)
		}
		envelopes = append(envelopes, &schema.XDSMessage{Message: msg})
	}
	return envelopes, diags, nil
}

type adsReferences struct {
	edsNames []string
	rdsNames []string
	sdsNames []string
}

func extractADSReferences(clusters, listeners []*schema.XDSMessage, reg *schema.SchemaRegistry) adsReferences {
	edsSet := make(map[string]struct{})
	rdsSet := make(map[string]struct{})
	sdsSet := make(map[string]struct{})

	for _, env := range clusters {
		if env == nil || env.Message == nil {
			continue
		}
		cl, ok := env.Message.(*clusterv3.Cluster)
		if !ok {
			continue
		}
		if cl.GetType() == clusterv3.Cluster_EDS || (cl.GetEdsClusterConfig() != nil && cl.GetEdsClusterConfig().GetServiceName() != "") {
			svcName := cl.GetEdsClusterConfig().GetServiceName()
			if svcName == "" {
				svcName = cl.GetName()
			}
			if svcName != "" {
				edsSet[svcName] = struct{}{}
			}
		}
		extractUpstreamSDSFromTransportSocket(cl.GetTransportSocket(), reg, sdsSet)
		for _, m := range cl.GetTransportSocketMatches() {
			if m != nil {
				extractUpstreamSDSFromTransportSocket(m.GetTransportSocket(), reg, sdsSet)
			}
		}
	}

	for _, env := range listeners {
		if env == nil || env.Message == nil {
			continue
		}
		lis, ok := env.Message.(*listenerv3.Listener)
		if !ok {
			continue
		}
		if apiLis := lis.GetApiListener(); apiLis != nil {
			extractRDSFromAny(apiLis.GetApiListener(), reg, rdsSet)
		}
		processFilterChain := func(fc *listenerv3.FilterChain) {
			if fc == nil {
				return
			}
			extractDownstreamSDSFromTransportSocket(fc.GetTransportSocket(), reg, sdsSet)
			for _, f := range fc.GetFilters() {
				if f == nil {
					continue
				}
				extractRDSFromAny(f.GetTypedConfig(), reg, rdsSet)
			}
		}
		for _, fc := range lis.GetFilterChains() {
			processFilterChain(fc)
		}
		processFilterChain(lis.GetDefaultFilterChain())
	}

	return adsReferences{
		edsNames: sortedKeys(edsSet),
		rdsNames: sortedKeys(rdsSet),
		sdsNames: sortedKeys(sdsSet),
	}
}

func extractRDSFromAny(a *anypb.Any, reg *schema.SchemaRegistry, rdsSet map[string]struct{}) {
	if a == nil {
		return
	}
	if reg.NormalizeTypeURL(a.GetTypeUrl()) != typeURLHCM {
		return
	}
	var hcm hcmv3.HttpConnectionManager
	if err := proto.Unmarshal(a.GetValue(), &hcm); err != nil {
		return
	}
	if rds := hcm.GetRds(); rds != nil && rds.GetRouteConfigName() != "" {
		rdsSet[rds.GetRouteConfigName()] = struct{}{}
	}
}

func extractUpstreamSDSFromTransportSocket(ts *corev3.TransportSocket, reg *schema.SchemaRegistry, sdsSet map[string]struct{}) {
	if ts == nil {
		return
	}
	tc := ts.GetTypedConfig()
	if tc == nil || reg.NormalizeTypeURL(tc.GetTypeUrl()) != typeURLUpstreamTLSContext {
		return
	}
	var utc tlsv3.UpstreamTlsContext
	if err := proto.Unmarshal(tc.GetValue(), &utc); err != nil {
		return
	}
	extractSDSFromCommonTLSContext(utc.GetCommonTlsContext(), sdsSet)
}

func extractDownstreamSDSFromTransportSocket(ts *corev3.TransportSocket, reg *schema.SchemaRegistry, sdsSet map[string]struct{}) {
	if ts == nil {
		return
	}
	tc := ts.GetTypedConfig()
	if tc == nil || reg.NormalizeTypeURL(tc.GetTypeUrl()) != typeURLDownstreamTLSContext {
		return
	}
	var dtc tlsv3.DownstreamTlsContext
	if err := proto.Unmarshal(tc.GetValue(), &dtc); err != nil {
		return
	}
	extractSDSFromCommonTLSContext(dtc.GetCommonTlsContext(), sdsSet)
	if stk := dtc.GetSessionTicketKeysSdsSecretConfig(); stk != nil && stk.GetName() != "" {
		sdsSet[stk.GetName()] = struct{}{}
	}
}

func extractSDSFromCommonTLSContext(common *tlsv3.CommonTlsContext, sdsSet map[string]struct{}) {
	if common == nil {
		return
	}
	for _, sdsCfg := range common.GetTlsCertificateSdsSecretConfigs() {
		if sdsCfg != nil && sdsCfg.GetName() != "" {
			sdsSet[sdsCfg.GetName()] = struct{}{}
		}
	}
	if vc := common.GetValidationContextSdsSecretConfig(); vc != nil && vc.GetName() != "" {
		sdsSet[vc.GetName()] = struct{}{}
	}
	if combined := common.GetCombinedValidationContext(); combined != nil {
		if vc := combined.GetValidationContextSdsSecretConfig(); vc != nil && vc.GetName() != "" {
			sdsSet[vc.GetName()] = struct{}{}
		}
	}
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func adsKindRank(fullName string) int {
	switch fullName {
	case "envoy.config.listener.v3.Listener":
		return 0
	case "envoy.config.route.v3.RouteConfiguration":
		return 1
	case "envoy.config.cluster.v3.Cluster":
		return 2
	case "envoy.config.endpoint.v3.ClusterLoadAssignment":
		return 3
	case "envoy.extensions.transport_sockets.tls.v3.Secret":
		return 4
	default:
		return 5
	}
}

func adsResourceName(msg proto.Message) string {
	switch m := msg.(type) {
	case *listenerv3.Listener:
		return m.GetName()
	case *routev3.RouteConfiguration:
		return m.GetName()
	case *clusterv3.Cluster:
		return m.GetName()
	case *endpointv3.ClusterLoadAssignment:
		return m.GetClusterName()
	case *tlsv3.Secret:
		return m.GetName()
	default:
		if msg == nil {
			return ""
		}
		refl := msg.ProtoReflect()
		fields := refl.Descriptor().Fields()
		for _, candidate := range []protoreflect.Name{"name", "cluster_name"} {
			if fd := fields.ByName(candidate); fd != nil && fd.Kind() == protoreflect.StringKind && !fd.IsList() {
				return refl.Get(fd).String()
			}
		}
		return ""
	}
}

func assembleAndSortADSEnvelopes(byType map[string][]*schema.XDSMessage) ([]*schema.XDSMessage, []string) {
	var all []*schema.XDSMessage
	secretSet := make(map[string]struct{})

	for _, list := range byType {
		for _, env := range list {
			if env == nil || env.Message == nil {
				continue
			}
			all = append(all, env)
			if sec, ok := env.Message.(*tlsv3.Secret); ok && sec.GetName() != "" {
				secretSet[sec.GetName()] = struct{}{}
			}
		}
	}

	sort.SliceStable(all, func(i, j int) bool {
		aName := string(all[i].Message.ProtoReflect().Descriptor().FullName())
		bName := string(all[j].Message.ProtoReflect().Descriptor().FullName())
		ra, rb := adsKindRank(aName), adsKindRank(bName)
		if ra != rb {
			return ra < rb
		}
		if aName != bName {
			return aName < bName
		}
		return adsResourceName(all[i].Message) < adsResourceName(all[j].Message)
	})

	return all, sortedKeys(secretSet)
}

func formatMissingADSTypes(requested map[string][]string, received map[string]bool) string {
	var missing []string
	for typeURL := range requested {
		if !received[typeURL] {
			missing = append(missing, typeURL)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	sort.Slice(missing, func(i, j int) bool {
		fi := strings.TrimPrefix(missing[i], "type.googleapis.com/")
		fj := strings.TrimPrefix(missing[j], "type.googleapis.com/")
		ri, rj := adsKindRank(fi), adsKindRank(fj)
		if ri != rj {
			return ri < rj
		}
		return missing[i] < missing[j]
	})

	parts := make([]string, 0, len(missing))
	for _, typeURL := range missing {
		names := requested[typeURL]
		if len(names) == 0 {
			parts = append(parts, typeURL+" [*]")
		} else {
			parts = append(parts, fmt.Sprintf("%s [%s]", typeURL, strings.Join(names, ", ")))
		}
	}
	return strings.Join(parts, ", ")
}
