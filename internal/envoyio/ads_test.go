package envoyio

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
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
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

func mustPackAny(t *testing.T, msg proto.Message) *anypb.Any {
	t.Helper()
	a, err := anypb.New(msg)
	if err != nil {
		t.Fatalf("anypb.New(%T): %v", msg, err)
	}
	return a
}

type fakeADSServer struct {
	discoveryv3.UnimplementedAggregatedDiscoveryServiceServer

	mu            sync.Mutex
	requests      []*discoveryv3.DiscoveryRequest
	acks          []*discoveryv3.DiscoveryRequest
	responses     map[string]*discoveryv3.DiscoveryResponse
	ignoreTypes   map[string]bool
	failWithErr   error
	hangForever   bool
	extraUnregRes *anypb.Any
}

func (s *fakeADSServer) StreamAggregatedResources(stream discoveryv3.AggregatedDiscoveryService_StreamAggregatedResourcesServer) error {
	if s.failWithErr != nil {
		return s.failWithErr
	}
	if s.hangForever {
		<-stream.Context().Done()
		return stream.Context().Err()
	}

	sentNonce := make(map[string]string)
	for {
		req, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}

		// Clone request for thread-safe inspection.
		cloned := proto.Clone(req).(*discoveryv3.DiscoveryRequest)
		s.mu.Lock()
		if cloned.GetResponseNonce() != "" {
			s.acks = append(s.acks, cloned)
			s.mu.Unlock()
			continue
		}
		s.requests = append(s.requests, cloned)
		ignore := s.ignoreTypes[cloned.GetTypeUrl()]
		resp := s.responses[cloned.GetTypeUrl()]
		extra := s.extraUnregRes
		s.mu.Unlock()

		if ignore {
			continue
		}
		if resp == nil {
			continue
		}
		out := proto.Clone(resp).(*discoveryv3.DiscoveryResponse)
		if extra != nil && cloned.GetTypeUrl() == TypeURLCluster {
			out.Resources = append(out.Resources, extra)
		}
		sentNonce[out.GetTypeUrl()] = out.GetNonce()
		if err := stream.Send(out); err != nil {
			return err
		}
	}
}

func startBufconnADSServer(t *testing.T, srv *fakeADSServer, opts ...grpc.ServerOption) func(context.Context, string) (net.Conn, error) {
	t.Helper()
	lis := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer(opts...)
	discoveryv3.RegisterAggregatedDiscoveryServiceServer(grpcServer, srv)

	go func() {
		_ = grpcServer.Serve(lis)
	}()
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = lis.Close()
	})
	return func(ctx context.Context, _ string) (net.Conn, error) {
		return lis.DialContext(ctx)
	}
}

func buildFullADSFixtureResponses(t *testing.T) map[string]*discoveryv3.DiscoveryResponse {
	t.Helper()

	// Two clusters (deliberately out of lexicographical order):
	// - "z_cluster": EDS with explicit service_name "svc_z" + upstream SDS secret "client_cert"
	// - "a_cluster": EDS falling back to cluster name "a_cluster"
	upstreamTLS := mustPackAny(t, &tlsv3.UpstreamTlsContext{
		CommonTlsContext: &tlsv3.CommonTlsContext{
			TlsCertificateSdsSecretConfigs: []*tlsv3.SdsSecretConfig{
				{Name: "client_cert"},
			},
			ValidationContextType: &tlsv3.CommonTlsContext_ValidationContextSdsSecretConfig{
				ValidationContextSdsSecretConfig: &tlsv3.SdsSecretConfig{Name: "upstream_ca"},
			},
		},
	})
	clusterZ := &clusterv3.Cluster{
		Name: "z_cluster",
		ClusterDiscoveryType: &clusterv3.Cluster_Type{
			Type: clusterv3.Cluster_EDS,
		},
		EdsClusterConfig: &clusterv3.Cluster_EdsClusterConfig{
			ServiceName: "svc_z",
		},
		TransportSocket: &corev3.TransportSocket{
			Name: "envoy.transport_sockets.tls",
			ConfigType: &corev3.TransportSocket_TypedConfig{
				TypedConfig: upstreamTLS,
			},
		},
	}
	clusterA := &clusterv3.Cluster{
		Name: "a_cluster",
		ClusterDiscoveryType: &clusterv3.Cluster_Type{
			Type: clusterv3.Cluster_EDS,
		},
	}

	// Two listeners (deliberately out of order) with HCM referencing RDS + nested unregistered custom HTTP filter + downstream SDS secret.
	hcm1 := mustPackAny(t, &hcmv3.HttpConnectionManager{
		StatPrefix: "ingress_http",
		RouteSpecifier: &hcmv3.HttpConnectionManager_Rds{
			Rds: &hcmv3.Rds{RouteConfigName: "route_z"},
		},
		HttpFilters: []*hcmv3.HttpFilter{
			{
				Name: "acme.filters.http.custom",
				ConfigType: &hcmv3.HttpFilter_TypedConfig{
					TypedConfig: &anypb.Any{
						TypeUrl: "type.googleapis.com/acme.filters.http.custom.v1.Config",
						Value:   []byte{0x08, 0x2a},
					},
				},
			},
		},
	})
	hcm2 := mustPackAny(t, &hcmv3.HttpConnectionManager{
		StatPrefix: "ingress_admin",
		RouteSpecifier: &hcmv3.HttpConnectionManager_Rds{
			Rds: &hcmv3.Rds{RouteConfigName: "route_a"},
		},
	})
	downstreamTLS := mustPackAny(t, &tlsv3.DownstreamTlsContext{
		CommonTlsContext: &tlsv3.CommonTlsContext{
			TlsCertificateSdsSecretConfigs: []*tlsv3.SdsSecretConfig{
				{Name: "server_cert"},
			},
		},
		SessionTicketKeysType: &tlsv3.DownstreamTlsContext_SessionTicketKeysSdsSecretConfig{
			SessionTicketKeysSdsSecretConfig: &tlsv3.SdsSecretConfig{Name: "ticket_keys"},
		},
	})
	listenerZ := &listenerv3.Listener{
		Name: "z_listener",
		FilterChains: []*listenerv3.FilterChain{
			{
				TransportSocket: &corev3.TransportSocket{
					Name: "envoy.transport_sockets.tls",
					ConfigType: &corev3.TransportSocket_TypedConfig{
						TypedConfig: downstreamTLS,
					},
				},
				Filters: []*listenerv3.Filter{
					{
						Name:       "envoy.filters.network.http_connection_manager",
						ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: hcm1},
					},
				},
			},
		},
	}
	listenerA := &listenerv3.Listener{
		Name: "a_listener",
		FilterChains: []*listenerv3.FilterChain{
			{
				Filters: []*listenerv3.Filter{
					{
						Name:       "envoy.filters.network.http_connection_manager",
						ConfigType: &listenerv3.Filter_TypedConfig{TypedConfig: hcm2},
					},
				},
			},
		},
	}

	routeZ := &routev3.RouteConfiguration{Name: "route_z"}
	routeA := &routev3.RouteConfiguration{Name: "route_a"}

	edsZ := &endpointv3.ClusterLoadAssignment{ClusterName: "svc_z"}
	edsA := &endpointv3.ClusterLoadAssignment{ClusterName: "a_cluster"}

	secServer := &tlsv3.Secret{
		Name: "server_cert",
		Type: &tlsv3.Secret_TlsCertificate{
			TlsCertificate: &tlsv3.TlsCertificate{
				PrivateKey: &corev3.DataSource{
					Specifier: &corev3.DataSource_InlineString{InlineString: "SUPER-SECRET-PRIVATE-KEY"},
				},
			},
		},
	}
	secClient := &tlsv3.Secret{Name: "client_cert"}
	secTicket := &tlsv3.Secret{Name: "ticket_keys"}
	secCA := &tlsv3.Secret{Name: "upstream_ca"}

	return map[string]*discoveryv3.DiscoveryResponse{
		TypeURLCluster: {
			VersionInfo: "v1-cds",
			Nonce:       "nonce-cds-1",
			TypeUrl:     TypeURLCluster,
			Resources:   []*anypb.Any{mustPackAny(t, clusterZ), mustPackAny(t, clusterA)},
		},
		TypeURLListener: {
			VersionInfo: "v1-lds",
			Nonce:       "nonce-lds-1",
			TypeUrl:     TypeURLListener,
			Resources:   []*anypb.Any{mustPackAny(t, listenerZ), mustPackAny(t, listenerA)},
		},
		TypeURLRoute: {
			VersionInfo: "v1-rds",
			Nonce:       "nonce-rds-1",
			TypeUrl:     TypeURLRoute,
			Resources:   []*anypb.Any{mustPackAny(t, routeZ), mustPackAny(t, routeA)},
		},
		TypeURLEndpoint: {
			VersionInfo: "v1-eds",
			Nonce:       "nonce-eds-1",
			TypeUrl:     TypeURLEndpoint,
			Resources:   []*anypb.Any{mustPackAny(t, edsZ), mustPackAny(t, edsA)},
		},
		TypeURLSecret: {
			VersionInfo: "v1-sds",
			Nonce:       "nonce-sds-1",
			TypeUrl:     TypeURLSecret,
			Resources: []*anypb.Any{
				mustPackAny(t, secServer),
				mustPackAny(t, secTicket),
				mustPackAny(t, secClient),
				mustPackAny(t, secCA),
			},
		},
	}
}

func TestNewADSClientValidation(t *testing.T) {
	tests := []struct {
		name     string
		opts     ADSOptions
		wantCode string
	}{
		{
			name:     "empty_server",
			opts:     ADSOptions{NodeID: "n1"},
			wantCode: CodeInvalidAdminURL,
		},
		{
			name:     "missing_node_id",
			opts:     ADSOptions{ServerAddr: "127.0.0.1:18000"},
			wantCode: CodeMissingNodeID,
		},
		{
			name:     "ca_cert_without_tls",
			opts:     ADSOptions{ServerAddr: "127.0.0.1:18000", NodeID: "n1", CACertPath: "/tmp/ca.pem"},
			wantCode: CodeInvalidTLSConfig,
		},
		{
			name:     "missing_ca_cert_with_tls",
			opts:     ADSOptions{ServerAddr: "127.0.0.1:18000", NodeID: "n1", TLS: true, CACertPath: filepath.Join(t.TempDir(), "missing.pem")},
			wantCode: CodeInvalidTLSConfig,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewADSClient(tc.opts)
			if err == nil {
				t.Fatalf("expected error")
			}
			var ioErr *IOError
			if !errors.As(err, &ioErr) || ioErr.Diagnostic.Code != tc.wantCode || ioErr.Category != CategoryUsage {
				t.Fatalf("got %v, want code %s CategoryUsage", err, tc.wantCode)
			}
		})
	}
}

func TestADSClientFullTwoWaveCollectionAndDeterministicOrder(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatal(err)
	}

	srv := &fakeADSServer{
		responses: buildFullADSFixtureResponses(t),
	}
	dialFn := startBufconnADSServer(t, srv)

	opts := DefaultADSOptions()
	opts.ServerAddr = "bufnet"
	opts.NodeID = "edge-node-1"
	opts.NodeCluster = "edge-cluster"
	opts.Registry = reg
	opts.DialContext = dialFn
	opts.Timeout = 5 * time.Second
	opts.QuiescenceTimeout = 200 * time.Millisecond

	client, err := NewADSClient(opts)
	if err != nil {
		t.Fatal(err)
	}

	snap, diags := client.FetchSnapshot(context.Background())
	if diag.HasErrors(diags) {
		t.Fatalf("unexpected errors: %v", diags)
	}
	if len(diags) != 0 {
		t.Fatalf("expected zero diagnostics on clean snapshot, got %v", diags)
	}
	if snap == nil {
		t.Fatal("expected non-nil snapshot")
	}
	if snap.Partial {
		t.Fatalf("expected Partial == false")
	}

	// Verify deterministic LDS -> RDS -> CDS -> EDS -> SDS ordering and name sorting.
	type gotEntry struct {
		fullName string
		resName  string
	}
	var gotOrder []gotEntry
	for _, env := range snap.Envelopes {
		gotOrder = append(gotOrder, gotEntry{
			fullName: string(env.Message.ProtoReflect().Descriptor().FullName()),
			resName:  adsResourceName(env.Message),
		})
	}
	wantOrder := []gotEntry{
		{"envoy.config.listener.v3.Listener", "a_listener"},
		{"envoy.config.listener.v3.Listener", "z_listener"},
		{"envoy.config.route.v3.RouteConfiguration", "route_a"},
		{"envoy.config.route.v3.RouteConfiguration", "route_z"},
		{"envoy.config.cluster.v3.Cluster", "a_cluster"},
		{"envoy.config.cluster.v3.Cluster", "z_cluster"},
		{"envoy.config.endpoint.v3.ClusterLoadAssignment", "a_cluster"},
		{"envoy.config.endpoint.v3.ClusterLoadAssignment", "svc_z"},
		{"envoy.extensions.transport_sockets.tls.v3.Secret", "client_cert"},
		{"envoy.extensions.transport_sockets.tls.v3.Secret", "server_cert"},
		{"envoy.extensions.transport_sockets.tls.v3.Secret", "ticket_keys"},
		{"envoy.extensions.transport_sockets.tls.v3.Secret", "upstream_ca"},
	}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("envelope order mismatch:\ngot:  %v\nwant: %v", gotOrder, wantOrder)
	}

	// Verify nested unregistered Any on z_listener HCM HTTP filter survived intact.
	zLis := snap.Envelopes[1].Message.(*listenerv3.Listener)
	var hcm hcmv3.HttpConnectionManager
	if err := proto.Unmarshal(zLis.FilterChains[0].Filters[0].GetTypedConfig().GetValue(), &hcm); err != nil {
		t.Fatalf("unmarshal HCM: %v", err)
	}
	nestedAny := hcm.HttpFilters[0].GetTypedConfig()
	if nestedAny.GetTypeUrl() != "type.googleapis.com/acme.filters.http.custom.v1.Config" || !reflect.DeepEqual(nestedAny.GetValue(), []byte{0x08, 0x2a}) {
		t.Fatalf("nested unregistered Any corrupted: %v", nestedAny)
	}

	// Verify SecretNames tracked without leaking private key payload.
	wantSecrets := []string{"client_cert", "server_cert", "ticket_keys", "upstream_ca"}
	if !reflect.DeepEqual(snap.SecretNames, wantSecrets) {
		t.Fatalf("SecretNames = %v, want %v", snap.SecretNames, wantSecrets)
	}

	// Verify Versions map.
	wantVersions := map[string]string{
		TypeURLCluster:  "v1-cds",
		TypeURLListener: "v1-lds",
		TypeURLRoute:    "v1-rds",
		TypeURLEndpoint: "v1-eds",
		TypeURLSecret:   "v1-sds",
	}
	if !reflect.DeepEqual(snap.Versions, wantVersions) {
		t.Fatalf("Versions = %v, want %v", snap.Versions, wantVersions)
	}

	// Verify Wave 1 requests, Wave 2 targeted requests, and ACKs.
	srv.mu.Lock()
	reqs := append([]*discoveryv3.DiscoveryRequest(nil), srv.requests...)
	acks := append([]*discoveryv3.DiscoveryRequest(nil), srv.acks...)
	srv.mu.Unlock()

	if len(reqs) != 5 {
		t.Fatalf("expected 5 initial/wave2 requests, got %d", len(reqs))
	}
	if reqs[0].GetNode().GetId() != "edge-node-1" || reqs[0].GetNode().GetCluster() != "edge-cluster" || reqs[0].GetNode().GetUserAgentName() != "ell" {
		t.Fatalf("unexpected Node: %+v", reqs[0].GetNode())
	}
	reqByType := make(map[string][]string)
	for _, r := range reqs {
		reqByType[r.GetTypeUrl()] = r.GetResourceNames()
	}
	if len(reqByType[TypeURLCluster]) != 0 || len(reqByType[TypeURLListener]) != 0 {
		t.Fatalf("Wave 1 should be wildcard, got CDS=%v LDS=%v", reqByType[TypeURLCluster], reqByType[TypeURLListener])
	}
	if !reflect.DeepEqual(reqByType[TypeURLEndpoint], []string{"a_cluster", "svc_z"}) {
		t.Fatalf("EDS names = %v, want [a_cluster svc_z]", reqByType[TypeURLEndpoint])
	}
	if !reflect.DeepEqual(reqByType[TypeURLRoute], []string{"route_a", "route_z"}) {
		t.Fatalf("RDS names = %v, want [route_a route_z]", reqByType[TypeURLRoute])
	}
	if !reflect.DeepEqual(reqByType[TypeURLSecret], wantSecrets) {
		t.Fatalf("SDS names = %v, want %v", reqByType[TypeURLSecret], wantSecrets)
	}

	// Verify ACKs echoed exact nonce, version, and resource names.
	if len(acks) != 5 {
		t.Fatalf("expected 5 ACKs, got %d", len(acks))
	}
	ackByType := make(map[string]*discoveryv3.DiscoveryRequest)
	for _, a := range acks {
		ackByType[a.GetTypeUrl()] = a
	}
	if ackByType[TypeURLEndpoint].GetVersionInfo() != "v1-eds" || ackByType[TypeURLEndpoint].GetResponseNonce() != "nonce-eds-1" || !reflect.DeepEqual(ackByType[TypeURLEndpoint].GetResourceNames(), []string{"a_cluster", "svc_z"}) {
		t.Fatalf("unexpected EDS ACK: %+v", ackByType[TypeURLEndpoint])
	}
}

func TestADSClientIncludeEDSFalseSkipsEDS(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	srv := &fakeADSServer{
		responses: buildFullADSFixtureResponses(t),
	}
	dialFn := startBufconnADSServer(t, srv)

	client, err := NewADSClient(ADSOptions{
		ServerAddr:        "bufnet",
		NodeID:            "node-no-eds",
		IncludeEDS:        false,
		Timeout:           3 * time.Second,
		QuiescenceTimeout: 150 * time.Millisecond,
		Registry:          reg,
		DialContext:       dialFn,
	})
	if err != nil {
		t.Fatal(err)
	}

	snap, diags := client.FetchSnapshot(context.Background())
	if diag.HasErrors(diags) || snap == nil || snap.Partial {
		t.Fatalf("unexpected result: snap=%v diags=%v", snap, diags)
	}
	if _, hasEDS := snap.Versions[TypeURLEndpoint]; hasEDS {
		t.Fatalf("expected EDS to be skipped when IncludeEDS=false")
	}
	for _, env := range snap.Envelopes {
		if _, isEDS := env.Message.(*endpointv3.ClusterLoadAssignment); isEDS {
			t.Fatalf("unexpected EDS envelope when IncludeEDS=false")
		}
	}
}

func TestADSClientQuiescencePartialW5102(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	srv := &fakeADSServer{
		responses: buildFullADSFixtureResponses(t),
		ignoreTypes: map[string]bool{
			TypeURLEndpoint: true,
			TypeURLSecret:   true,
		},
	}
	dialFn := startBufconnADSServer(t, srv)

	client, err := NewADSClient(ADSOptions{
		ServerAddr:        "bufnet",
		NodeID:            "node-partial",
		IncludeEDS:        true,
		Timeout:           5 * time.Second,
		QuiescenceTimeout: 100 * time.Millisecond,
		Registry:          reg,
		DialContext:       dialFn,
	})
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	snap, diags := client.FetchSnapshot(context.Background())
	elapsed := time.Since(start)

	if elapsed > 2*time.Second {
		t.Fatalf("expected quiescence cutoff (~100ms), took %s", elapsed)
	}
	if diag.HasErrors(diags) {
		t.Fatalf("expected warning only, got errors: %v", diags)
	}
	if snap == nil || !snap.Partial {
		t.Fatalf("expected Partial == true, got %+v", snap)
	}
	if len(snap.Envelopes) != 6 { // 2 LDS + 2 RDS + 2 CDS
		t.Fatalf("expected 6 envelopes (LDS+RDS+CDS), got %d", len(snap.Envelopes))
	}
	var foundW5102 bool
	for _, d := range diags {
		if d.Code == CodeWarnADSPartial && d.Severity == diag.SeverityWarning {
			foundW5102 = true
			if !strings.Contains(d.Message, "ClusterLoadAssignment") || !strings.Contains(d.Message, "Secret") {
				t.Fatalf("expected W5102 to name missing EDS and SDS types, got %q", d.Message)
			}
		}
	}
	if !foundW5102 {
		t.Fatalf("expected W5102 warning, got %v", diags)
	}
}

func TestADSClientUnregisteredTopLevelTypeW5103(t *testing.T) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	srv := &fakeADSServer{
		responses: buildFullADSFixtureResponses(t),
		extraUnregRes: &anypb.Any{
			TypeUrl: "type.googleapis.com/acme.unknown.v1.MysteryResource",
			Value:   []byte{0x0a, 0x03, 'f', 'o', 'o'},
		},
	}
	dialFn := startBufconnADSServer(t, srv)

	client, err := NewADSClient(ADSOptions{
		ServerAddr:        "bufnet",
		NodeID:            "node-unreg",
		IncludeEDS:        true,
		Timeout:           3 * time.Second,
		QuiescenceTimeout: 150 * time.Millisecond,
		Registry:          reg,
		DialContext:       dialFn,
	})
	if err != nil {
		t.Fatal(err)
	}

	snap, diags := client.FetchSnapshot(context.Background())
	if diag.HasErrors(diags) || snap == nil {
		t.Fatalf("expected non-fatal W5103, got snap=%v diags=%v", snap, diags)
	}
	var foundW5103 bool
	for _, d := range diags {
		if d.Code == CodeWarnADSUnregistered && d.Severity == diag.SeverityWarning {
			foundW5103 = true
			if !strings.Contains(d.Message, "acme.unknown.v1.MysteryResource") || !strings.Contains(d.Hint, "--descriptor-set") {
				t.Fatalf("unexpected W5103 diagnostic: %+v", d)
			}
		}
	}
	if !foundW5103 {
		t.Fatalf("expected W5103 warning, got %v", diags)
	}
}

func TestADSClientServerErrorE5105(t *testing.T) {
	srv := &fakeADSServer{
		failWithErr: status.Error(codes.PermissionDenied, "unauthorized node"),
	}
	dialFn := startBufconnADSServer(t, srv)

	client, err := NewADSClient(ADSOptions{
		ServerAddr:  "bufnet",
		NodeID:      "bad-node",
		Timeout:     3 * time.Second,
		DialContext: dialFn,
	})
	if err != nil {
		t.Fatal(err)
	}

	snap, diags := client.FetchSnapshot(context.Background())
	if snap != nil {
		t.Fatalf("expected nil snapshot on server error")
	}
	if len(diags) != 1 || diags[0].Code != CodeADSStreamError {
		t.Fatalf("expected E5105, got %v", diags)
	}
	if ClassifyDiagnostics(diags) != CategoryEnvoyFailure {
		t.Fatalf("expected CategoryEnvoyFailure for E5105")
	}
}

func TestADSClientTimeoutZeroResponsesE5106(t *testing.T) {
	srv := &fakeADSServer{
		hangForever: true,
	}
	dialFn := startBufconnADSServer(t, srv)

	client, err := NewADSClient(ADSOptions{
		ServerAddr:        "bufnet",
		NodeID:            "slow-node",
		Timeout:           120 * time.Millisecond,
		QuiescenceTimeout: 50 * time.Millisecond,
		DialContext:       dialFn,
	})
	if err != nil {
		t.Fatal(err)
	}

	snap, diags := client.FetchSnapshot(context.Background())
	if snap != nil {
		t.Fatalf("expected nil snapshot on timeout")
	}
	if len(diags) != 1 || diags[0].Code != CodeADSTimeout {
		t.Fatalf("expected E5106, got %v", diags)
	}
	if ClassifyDiagnostics(diags) != CategoryEnvoyFailure {
		t.Fatalf("expected CategoryEnvoyFailure for E5106")
	}
}

func TestADSClientTLSWithCustomCA(t *testing.T) {
	certPath, tlsCert := generateLocalhostTLSCert(t)

	srv := &fakeADSServer{
		responses: map[string]*discoveryv3.DiscoveryResponse{
			TypeURLCluster:  {VersionInfo: "1", Nonce: "n1", TypeUrl: TypeURLCluster},
			TypeURLListener: {VersionInfo: "1", Nonce: "n2", TypeUrl: TypeURLListener},
		},
	}
	dialFn := startBufconnADSServer(t, srv, grpc.Creds(credentials.NewServerTLSFromCert(&tlsCert)))

	// Valid CA succeeds.
	cOK, err := NewADSClient(ADSOptions{
		ServerAddr:  "localhost",
		NodeID:      "tls-node",
		TLS:         true,
		CACertPath:  certPath,
		Timeout:     3 * time.Second,
		DialContext: dialFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, diags := cOK.FetchSnapshot(context.Background())
	if diag.HasErrors(diags) || snap == nil {
		t.Fatalf("expected TLS ADS success, got snap=%v diags=%v", snap, diags)
	}

	// Wrong CA fails with E5105.
	wrongCA := writeSelfSignedCertPEM(t, "wrong-ads-ca")
	cBad, err := NewADSClient(ADSOptions{
		ServerAddr:  "localhost",
		NodeID:      "tls-node",
		TLS:         true,
		CACertPath:  wrongCA,
		Timeout:     2 * time.Second,
		DialContext: dialFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, diags = cBad.FetchSnapshot(context.Background())
	if snap != nil {
		t.Fatalf("expected nil snapshot with wrong CA")
	}
	if len(diags) != 1 || diags[0].Code != CodeADSStreamError {
		t.Fatalf("expected E5105 on TLS CA mismatch, got %v", diags)
	}
}

func generateLocalhostTLSCert(t *testing.T) (caPath string, cert tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	caPath = filepath.Join(t.TempDir(), "ads-ca.pem")
	if err := os.WriteFile(caPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return caPath, tlsCert
}
