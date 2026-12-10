package envoyio

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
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
	"google.golang.org/protobuf/types/known/anypb"
)

// Canonical Envoy xDS v3 type URLs used by the SotW ADS client.
const (
	typeURLListener = "type.googleapis.com/" + schema.ListenerFullName
	typeURLRoute    = "type.googleapis.com/" + schema.RouteConfigFullName
	typeURLCluster  = "type.googleapis.com/" + schema.ClusterFullName
	typeURLEndpoint = "type.googleapis.com/" + schema.EndpointsFullName
	typeURLSecret   = "type.googleapis.com/" + schema.SecretFullName

	typeURLHCM                  = "type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager"
	typeURLDownstreamTLSContext = "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext"
	typeURLUpstreamTLSContext   = "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext"
)

const (
	defaultADSTimeout           = 10 * time.Second
	defaultADSQuiescenceTimeout = 500 * time.Millisecond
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

	// dialContext optionally overrides the network dialer (for in-process bufconn tests).
	dialContext func(ctx context.Context, addr string) (net.Conn, error)
}

// DefaultADSOptions returns ADSOptions initialized with Proposal 05 defaults
// (IncludeEDS: true, Timeout: 10s, QuiescenceTimeout: 500ms).
func DefaultADSOptions() ADSOptions {
	return ADSOptions{
		IncludeEDS:        true,
		Timeout:           defaultADSTimeout,
		QuiescenceTimeout: defaultADSQuiescenceTimeout,
	}
}

// ADSSnapshot holds the ordered resource envelopes collected from a SotW ADS server.
type ADSSnapshot struct {
	Envelopes   []*schema.XDSMessage // Ordered LDS -> RDS -> CDS -> EDS -> SDS
	Versions    map[string]string    // TypeURL -> last VersionInfo
	Partial     bool                 // True if a Wave-2 dependent type timed out after quiescence
	SecretNames []string             // Sorted SDS secret names collected (never includes secret payloads)
}

// ADSClient implements Envoy xDS v3 State-of-the-World (SotW) ADS snapshot
// collection over AggregatedDiscoveryService/StreamAggregatedResources.
type ADSClient struct {
	opts      ADSOptions
	tlsConfig *tls.Config
}

// NewADSClient validates opts and constructs an ADSClient.
func NewADSClient(opts ADSOptions) (*ADSClient, error) {
	addr := strings.TrimSpace(opts.ServerAddr)
	if addr == "" {
		return nil, newIOError(
			CodeInvalidAdminURL,
			"xDS server address is empty",
			"provide a host:port target via --xds-server",
			nil,
		)
	}
	nodeID := strings.TrimSpace(opts.NodeID)
	if nodeID == "" {
		return nil, newIOError(
			CodeMissingNodeID,
			"--node-id is required when connecting to an xDS ADS server",
			"specify a node identifier via --node-id <id>",
			nil,
		)
	}
	if opts.CACertPath != "" && !opts.TLS {
		return nil, newIOError(
			CodeInvalidTLSConfig,
			"--ca-cert requires --tls when connecting to --xds-server",
			"pass --tls alongside --ca-cert",
			nil,
		)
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
		reg, err = schema.DefaultRegistry()
		if err != nil {
			return nil, newIOError(
				CodeADSStreamError,
				fmt.Sprintf("failed to initialize default SchemaRegistry: %v", err),
				"",
				err,
			)
		}
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultADSTimeout
	}
	quiescence := opts.QuiescenceTimeout
	if quiescence <= 0 {
		quiescence = defaultADSQuiescenceTimeout
	}
	if quiescence > timeout {
		quiescence = timeout
	}

	opts.ServerAddr = addr
	opts.NodeID = nodeID
	opts.Registry = reg
	opts.Timeout = timeout
	opts.QuiescenceTimeout = quiescence

	return &ADSClient{
		opts:      opts,
		tlsConfig: tlsCfg,
	}, nil
}

type adsRecvResult struct {
	resp *discoveryv3.DiscoveryResponse
	err  error
}

type adsSession struct {
	client          *ADSClient
	ctx             context.Context
	cancel          context.CancelFunc
	stream          discoveryv3.AggregatedDiscoveryService_StreamAggregatedResourcesClient
	node            *corev3.Node
	recvCh          chan adsRecvResult
	requestedNames  map[string][]string
	receivedTypes   map[string]bool
	versions        map[string]string
	resourcesByType map[string][]*schema.XDSMessage
	diags           []diag.Diagnostic
	anyReceived     bool
	wave2Started    bool
	partial         bool
	quiesceTimer    *time.Timer
	quiesceCh       <-chan time.Time
}

func (s *adsSession) startReceiver() {
	go func() {
		defer close(s.recvCh)
		for {
			resp, rerr := s.stream.Recv()
			select {
			case s.recvCh <- adsRecvResult{resp: resp, err: rerr}:
			case <-s.ctx.Done():
				return
			}
			if rerr != nil {
				return
			}
		}
	}()
}

func (s *adsSession) abort() {
	_ = s.stream.CloseSend()
	s.cancel()
	for range s.recvCh {
	}
}

// closeGraceful flushes CloseSend() (ensuring the final ACK reaches the server
// before teardown) and waits briefly for the server to close its half before
// cancelling the stream context.
func (s *adsSession) closeGraceful() {
	_ = s.stream.CloseSend()
	grace := time.NewTimer(100 * time.Millisecond)
	defer grace.Stop()
drain:
	for {
		select {
		case _, ok := <-s.recvCh:
			if !ok {
				break drain
			}
		case <-grace.C:
			break drain
		}
	}
	s.cancel()
	for range s.recvCh {
	}
}

func (s *adsSession) sendRequest(typeURL string, names []string, version, nonce string) error {
	return s.stream.Send(&discoveryv3.DiscoveryRequest{
		VersionInfo:   version,
		Node:          s.node,
		ResourceNames: names,
		TypeUrl:       typeURL,
		ResponseNonce: nonce,
	})
}

func (s *adsSession) armQuiescence() {
	if s.quiesceTimer == nil {
		s.quiesceTimer = time.NewTimer(s.client.opts.QuiescenceTimeout)
	} else {
		s.quiesceTimer.Reset(s.client.opts.QuiescenceTimeout)
	}
	s.quiesceCh = s.quiesceTimer.C
}

func (s *adsSession) stopQuiescence() {
	if s.quiesceTimer != nil {
		s.quiesceTimer.Stop()
	}
	s.quiesceCh = nil
}

func (s *adsSession) allPendingSatisfied() bool {
	for typeURL := range s.requestedNames {
		if !s.receivedTypes[typeURL] {
			return false
		}
	}
	return true
}

func (s *adsSession) startWave2() (sentAny bool, sendErr error) {
	s.wave2Started = true
	refs := extractADSReferences(s.resourcesByType[typeURLCluster], s.resourcesByType[typeURLListener], s.client.opts.Registry)

	type wave2Sub struct {
		typeURL string
		names   []string
	}
	var subs []wave2Sub
	if s.client.opts.IncludeEDS && len(refs.edsNames) > 0 {
		subs = append(subs, wave2Sub{typeURL: typeURLEndpoint, names: refs.edsNames})
	}
	if len(refs.rdsNames) > 0 {
		subs = append(subs, wave2Sub{typeURL: typeURLRoute, names: refs.rdsNames})
	}
	if len(refs.sdsNames) > 0 {
		subs = append(subs, wave2Sub{typeURL: typeURLSecret, names: refs.sdsNames})
	}

	for _, sub := range subs {
		s.requestedNames[sub.typeURL] = sub.names
		if err := s.sendRequest(sub.typeURL, sub.names, "", ""); err != nil && !errors.Is(err, io.EOF) {
			return sentAny, err
		}
		sentAny = true
	}
	return sentAny, nil
}

func (s *adsSession) handleResponse(resp *discoveryv3.DiscoveryResponse) (done bool, fatalDiag *diag.Diagnostic) {
	s.anyReceived = true
	rawTypeURL := resp.GetTypeUrl()
	normTypeURL := s.client.opts.Registry.NormalizeTypeURL(rawTypeURL)
	if normTypeURL == "" {
		normTypeURL = rawTypeURL
	}

	// Immediate ACK carrying VersionInfo, ResponseNonce, TypeUrl, and exact requested ResourceNames.
	ackNames := s.requestedNames[normTypeURL]
	if err := s.sendRequest(rawTypeURL, ackNames, resp.GetVersionInfo(), resp.GetNonce()); err != nil && !errors.Is(err, io.EOF) {
		d := classifyADSError(err, s.ctx, s.client.opts.ServerAddr, s.client.opts.Timeout, s.anyReceived)
		return true, &d
	}

	s.versions[normTypeURL] = resp.GetVersionInfo()
	s.receivedTypes[normTypeURL] = true

	envelopes, unpackDiags, fatalErr := unpackDiscoveryResources(resp, s.client.opts.Registry)
	s.diags = append(s.diags, unpackDiags...)
	if fatalErr != nil {
		d := diag.Diagnostic{
			Code:     CodeADSStreamError,
			Severity: diag.SeverityError,
			Message:  fmt.Sprintf("failed to decode xDS resource in %q response from %q: %v", normTypeURL, s.client.opts.ServerAddr, fatalErr),
		}
		return true, &d
	}
	// SotW replaces the current set for this type URL.
	s.resourcesByType[normTypeURL] = envelopes

	// Transition from Wave 1 to Wave 2 once both CDS and LDS have arrived.
	if !s.wave2Started && s.receivedTypes[typeURLCluster] && s.receivedTypes[typeURLListener] {
		sentAny, sendErr := s.startWave2()
		if sendErr != nil {
			d := classifyADSError(sendErr, s.ctx, s.client.opts.ServerAddr, s.client.opts.Timeout, s.anyReceived)
			return true, &d
		}
		if !sentAny {
			return true, nil
		}
		s.armQuiescence()
		return false, nil
	}

	if s.wave2Started && s.allPendingSatisfied() {
		return true, nil
	}

	// Keep quiescence timer active after any response so partial servers never hang until --timeout.
	s.armQuiescence()
	return false, nil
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

	streamCtx, streamCancel := context.WithTimeout(ctx, c.opts.Timeout)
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

	stream, err := discoveryv3.NewAggregatedDiscoveryServiceClient(conn).StreamAggregatedResources(streamCtx)
	if err != nil {
		return nil, []diag.Diagnostic{classifyADSError(err, streamCtx, c.opts.ServerAddr, c.opts.Timeout, false)}
	}

	sess := &adsSession{
		client: c,
		ctx:    streamCtx,
		cancel: streamCancel,
		stream: stream,
		node: &corev3.Node{
			Id:            c.opts.NodeID,
			Cluster:       c.opts.NodeCluster,
			UserAgentName: "ell",
		},
		recvCh: make(chan adsRecvResult, 8),
		requestedNames: map[string][]string{
			typeURLCluster:  nil,
			typeURLListener: nil,
		},
		receivedTypes:   make(map[string]bool, 5),
		versions:        make(map[string]string, 5),
		resourcesByType: make(map[string][]*schema.XDSMessage, 5),
	}
	sess.startReceiver()
	defer sess.stopQuiescence()

	// Wave 1: wildcard CDS and LDS requests.
	for _, wave1Type := range []string{typeURLCluster, typeURLListener} {
		if err := sess.sendRequest(wave1Type, nil, "", ""); err != nil && !errors.Is(err, io.EOF) {
			sess.abort()
			return nil, []diag.Diagnostic{classifyADSError(err, streamCtx, c.opts.ServerAddr, c.opts.Timeout, false)}
		}
	}

	if fatal := sess.collectLoop(); fatal != nil {
		sess.abort()
		return nil, append(sess.diags, *fatal)
	}

	sess.stopQuiescence()
	sess.closeGraceful()

	if sess.partial {
		if missingDesc := formatMissingADSTypes(sess.requestedNames, sess.receivedTypes); missingDesc != "" {
			sess.diags = append(sess.diags, diag.Diagnostic{
				Code:     CodeWarnADSPartial,
				Severity: diag.SeverityWarning,
				Message:  fmt.Sprintf("SotW ADS snapshot is partial after %s quiescence window; missing responses for: %s", c.opts.QuiescenceTimeout, missingDesc),
				Hint:     "verify that the xDS control plane serves all referenced EDS/RDS/SDS resources or increase --timeout",
			})
		}
	}

	envelopes, secretNames := assembleAndSortADSEnvelopes(sess.resourcesByType)
	return &ADSSnapshot{
		Envelopes:   envelopes,
		Versions:    sess.versions,
		Partial:     sess.partial,
		SecretNames: secretNames,
	}, sess.diags
}

func (s *adsSession) collectLoop() *diag.Diagnostic {
	for {
		select {
		case item, ok := <-s.recvCh:
			if !ok {
				if !s.anyReceived {
					d := classifyADSError(s.ctx.Err(), s.ctx, s.client.opts.ServerAddr, s.client.opts.Timeout, false)
					return &d
				}
				if !s.allPendingSatisfied() {
					s.partial = true
				}
				return nil
			}
			if item.err != nil {
				if errors.Is(item.err, io.EOF) {
					if !s.anyReceived {
						return &diag.Diagnostic{
							Code:     CodeADSStreamError,
							Severity: diag.SeverityError,
							Message:  fmt.Sprintf("xDS ADS server %q closed stream before sending any resources", s.client.opts.ServerAddr),
							Hint:     "verify node ID, cluster name, and control-plane snapshot configuration",
						}
					}
					if !s.allPendingSatisfied() {
						s.partial = true
					}
					return nil
				}
				if isADSTimeoutError(item.err, s.ctx) {
					if !s.anyReceived {
						d := classifyADSError(item.err, s.ctx, s.client.opts.ServerAddr, s.client.opts.Timeout, false)
						return &d
					}
					s.partial = true
					return nil
				}
				d := classifyADSError(item.err, s.ctx, s.client.opts.ServerAddr, s.client.opts.Timeout, s.anyReceived)
				return &d
			}
			if item.resp == nil {
				continue
			}
			if done, fatal := s.handleResponse(item.resp); done {
				return fatal
			}

		case <-s.quiesceCh:
			// If Wave 1 partially responded (e.g., CDS without LDS), trigger Wave 2 for whatever refs we have.
			if !s.wave2Started {
				sentAny, sendErr := s.startWave2()
				if sendErr != nil {
					d := classifyADSError(sendErr, s.ctx, s.client.opts.ServerAddr, s.client.opts.Timeout, s.anyReceived)
					return &d
				}
				if sentAny {
					s.armQuiescence()
					continue
				}
			}
			if !s.allPendingSatisfied() {
				s.partial = true
			}
			return nil

		case <-s.ctx.Done():
			if !s.anyReceived {
				d := classifyADSError(s.ctx.Err(), s.ctx, s.client.opts.ServerAddr, s.client.opts.Timeout, false)
				return &d
			}
			if !s.allPendingSatisfied() {
				s.partial = true
			}
			return nil
		}
	}
}

func (c *ADSClient) dial() (*grpc.ClientConn, error) {
	target := c.opts.ServerAddr
	var dialOpts []grpc.DialOption

	if c.opts.TLS {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(credentials.NewTLS(c.tlsConfig.Clone())))
	} else {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}

	if c.opts.dialContext != nil {
		dialOpts = append(dialOpts, grpc.WithContextDialer(c.opts.dialContext))
		if !strings.Contains(target, "://") {
			target = "passthrough:///" + target
		}
	}

	return grpc.NewClient(target, dialOpts...)
}

func isADSTimeoutError(err error, streamCtx context.Context) bool {
	if isDeadlineExceeded(err, streamCtx) {
		return true
	}
	if err != nil {
		if st, ok := status.FromError(err); ok && st.Code() == codes.DeadlineExceeded {
			return true
		}
	}
	return false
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

func unmarshalTypedAny[T any, PT interface {
	*T
	proto.Message
}](a *anypb.Any, expectedTypeURL string, reg *schema.SchemaRegistry) (PT, bool) {
	if a == nil || reg.NormalizeTypeURL(a.GetTypeUrl()) != expectedTypeURL {
		return nil, false
	}
	dst := PT(new(T))
	if err := proto.Unmarshal(a.GetValue(), dst); err != nil {
		return nil, false
	}
	return dst, true
}

func extractRDSFromAny(a *anypb.Any, reg *schema.SchemaRegistry, rdsSet map[string]struct{}) {
	hcm, ok := unmarshalTypedAny[hcmv3.HttpConnectionManager](a, typeURLHCM, reg)
	if !ok {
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
	if utc, ok := unmarshalTypedAny[tlsv3.UpstreamTlsContext](ts.GetTypedConfig(), typeURLUpstreamTLSContext, reg); ok {
		extractSDSFromCommonTLSContext(utc.GetCommonTlsContext(), sdsSet)
	}
}

func extractDownstreamSDSFromTransportSocket(ts *corev3.TransportSocket, reg *schema.SchemaRegistry, sdsSet map[string]struct{}) {
	if ts == nil {
		return
	}
	if dtc, ok := unmarshalTypedAny[tlsv3.DownstreamTlsContext](ts.GetTypedConfig(), typeURLDownstreamTLSContext, reg); ok {
		extractSDSFromCommonTLSContext(dtc.GetCommonTlsContext(), sdsSet)
		if stk := dtc.GetSessionTicketKeysSdsSecretConfig(); stk != nil && stk.GetName() != "" {
			sdsSet[stk.GetName()] = struct{}{}
		}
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
	return slices.Sorted(maps.Keys(m))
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

	slices.SortStableFunc(all, func(a, b *schema.XDSMessage) int {
		aName := string(a.Message.ProtoReflect().Descriptor().FullName())
		bName := string(b.Message.ProtoReflect().Descriptor().FullName())
		return cmp.Or(
			cmp.Compare(schema.ResourceKindPriorityByName(aName), schema.ResourceKindPriorityByName(bName)),
			cmp.Compare(aName, bName),
			cmp.Compare(schema.ExtractResourceName(a.Message), schema.ExtractResourceName(b.Message)),
		)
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
	slices.SortFunc(missing, func(a, b string) int {
		fa := strings.TrimPrefix(a, "type.googleapis.com/")
		fb := strings.TrimPrefix(b, "type.googleapis.com/")
		return cmp.Or(
			cmp.Compare(schema.ResourceKindPriorityByName(fa), schema.ResourceKindPriorityByName(fb)),
			cmp.Compare(a, b),
		)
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
