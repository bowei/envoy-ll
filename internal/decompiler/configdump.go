package decompiler

import (
	"context"
	"fmt"

	adminv3 "github.com/envoyproxy/go-control-plane/envoy/admin/v3"
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
)

const redactedSentinel = "[redacted]"

// processConfigDumpStage implements Stage 2:
//   - For non-ConfigDump inputs, passes envelopes straight through untouched.
//   - If raw *adminv3.ConfigDump envelopes were passed directly via DecompileEnvelopes /
//     DecompileProtos, delegates wire extraction solely to schema.ExtractConfigDumpEnvelopes
//     (zero duplicated unpacking/deduplication logic).
//   - Runs Component 4 post-extraction semantic checks on /config_dump results:
//     W4005 (redacted secrets), W4007 (EDS clusters without endpoints), W4008 (unmapped
//     admin config_dump sections), and I4003 (admin metadata projection notice).
func processConfigDumpStage(
	ctx context.Context,
	envs []*schema.XDSMessage,
	fromConfigDump bool,
	reg *schema.SchemaRegistry,
	opts DecompileOptions,
) ([]*schema.XDSMessage, []diag.Diagnostic) {
	if !fromConfigDump {
		return envs, nil
	}

	var diags []diag.Diagnostic
	var out []*schema.XDSMessage
	sawRawConfigDump := false

	decodeOpts := schema.DecodeOptions{
		IncludeStatic:  opts.IncludeStatic,
		IncludeDynamic: opts.IncludeDynamic,
	}

	for _, env := range envs {
		if err := ctx.Err(); err != nil {
			diags = append(diags, diagErr(CodeContextCanceled, "", "", "decompilation canceled during config_dump processing: %v", err))
			return nil, diags
		}
		if cd, ok := env.Message.(*adminv3.ConfigDump); ok {
			sawRawConfigDump = true

			// Check for unrecognized/unmapped admin ConfigDump sections before extraction (W4008).
			for i, cfgAny := range cd.GetConfigs() {
				if cfgAny == nil {
					continue
				}
				if !isKnownConfigDumpSection(cfgAny.GetTypeUrl()) {
					diags = append(diags, diagWarn(
						CodeUnmappedConfigDump,
						fmt.Sprintf("configs[%d]", i),
						"unrecognized Envoy admin /config_dump section was not mapped to a top-level xDS resource",
						"unmapped /config_dump section type %q at configs[%d]",
						cfgAny.GetTypeUrl(), i,
					))
				}
			}

			extracted, extDiags := schema.ExtractConfigDumpEnvelopes(cd, env.UnregisteredAnys, reg, decodeOpts)
			for _, d := range extDiags {
				if d.Severity == diag.SeverityError && d.Code == "E2017" {
					diags = append(diags, diagErr(CodeMalformedConfigDump, d.ProtoPath, d.Hint, "%s", d.Message))
					continue
				}
				if d.Code == "W2003" {
					continue
				}
				diags = append(diags, d)
			}
			if diag.HasErrors(diags) {
				return nil, diags
			}
			out = append(out, extracted...)
		} else {
			out = append(out, env)
		}
	}

	if !sawRawConfigDump {
		// Path A: schema.DecodeWire already extracted envelopes via ExtractConfigDumpEnvelopes.
		out = envs
	}

	// Emit I4003 noting admin envelope metadata projection.
	if len(out) > 0 {
		diags = append(diags, diagInfo(
			CodeConfigDumpMetadataProjected,
			"",
			"",
			"projected Envoy /config_dump admin metadata (last_updated, version_info, client_status) out of declarative ELL output",
		))
	}

	// Post-extraction semantic checks: W4005 (redacted secrets) & W4007 (missing EDS).
	edsClusters := 0
	endpointResources := 0

	for i, env := range out {
		if env == nil || env.Message == nil {
			continue
		}
		switch m := env.Message.(type) {
		case *tlsv3.Secret:
			prefix := fmt.Sprintf("secrets[%d]", i)
			if m.GetName() != "" {
				prefix = fmt.Sprintf("secret[%q]", m.GetName())
			}
			scanSecretForRedacted(m, prefix, &diags)

		case *listenerv3.Listener:
			prefix := fmt.Sprintf("listeners[%d]", i)
			if m.GetName() != "" {
				prefix = fmt.Sprintf("listener[%q]", m.GetName())
			}
			scanListenerTLSForRedacted(m, prefix, reg, &diags)

		case *clusterv3.Cluster:
			if m.GetType() == clusterv3.Cluster_EDS {
				edsClusters++
			}
			prefix := fmt.Sprintf("clusters[%d]", i)
			if m.GetName() != "" {
				prefix = fmt.Sprintf("cluster[%q]", m.GetName())
			}
			scanClusterTLSForRedacted(m, prefix, reg, &diags)

		case *endpointv3.ClusterLoadAssignment:
			endpointResources++

		case *bootstrapv3.Bootstrap:
			if sr := m.GetStaticResources(); sr != nil {
				for si, s := range sr.GetSecrets() {
					scanSecretForRedacted(s, fmt.Sprintf("static_resources.secrets[%d]", si), &diags)
				}
				for li, l := range sr.GetListeners() {
					scanListenerTLSForRedacted(l, fmt.Sprintf("static_resources.listeners[%d]", li), reg, &diags)
				}
				for ci, c := range sr.GetClusters() {
					if c.GetType() == clusterv3.Cluster_EDS {
						edsClusters++
					}
					scanClusterTLSForRedacted(c, fmt.Sprintf("static_resources.clusters[%d]", ci), reg, &diags)
				}
			}
		}
	}

	if edsClusters > 0 && endpointResources == 0 {
		diags = append(diags, diagWarn(
			CodeMissingEDSSection,
			"",
			"fetch /config_dump?include_eds to include ClusterLoadAssignment endpoints for EDS clusters",
			"/config_dump contains %d EDS cluster(s) without an EndpointsConfigDump section",
			edsClusters,
		))
	}

	return out, diags
}

func isKnownConfigDumpSection(typeURL string) bool {
	fullName := extractFullNameFromURL(typeURL)
	switch fullName {
	case "envoy.admin.v3.BootstrapConfigDump",
		"envoy.admin.v3.ListenersConfigDump",
		"envoy.admin.v3.ClustersConfigDump",
		"envoy.admin.v3.RoutesConfigDump",
		"envoy.admin.v3.ScopedRoutesConfigDump",
		"envoy.admin.v3.EndpointsConfigDump",
		"envoy.admin.v3.SecretsConfigDump",
		"envoy.admin.v3.EcdsConfigDump":
		return true
	default:
		return false
	}
}

func checkDataSourceRedacted(ds *corev3.DataSource, path string, diags *[]diag.Diagnostic) {
	if ds == nil {
		return
	}
	switch s := ds.Specifier.(type) {
	case *corev3.DataSource_InlineString:
		if s.InlineString == redactedSentinel {
			*diags = append(*diags, diagWarn(
				CodeRedactedSecret,
				joinProtoPath(path, "inline_string"),
				"Envoy Admin /config_dump redacts secret material; replace this placeholder with real credentials or SDS before deploying",
				"redacted secret value %q detected in /config_dump",
				redactedSentinel,
			))
		}
	case *corev3.DataSource_InlineBytes:
		if string(s.InlineBytes) == redactedSentinel {
			*diags = append(*diags, diagWarn(
				CodeRedactedSecret,
				joinProtoPath(path, "inline_bytes"),
				"Envoy Admin /config_dump redacts secret material; replace this placeholder with real credentials or SDS before deploying",
				"redacted secret value %q detected in /config_dump",
				redactedSentinel,
			))
		}
	}
}

func scanTlsCertificateForRedacted(cert *tlsv3.TlsCertificate, prefix string, diags *[]diag.Diagnostic) {
	if cert == nil {
		return
	}
	checkDataSourceRedacted(cert.GetCertificateChain(), joinProtoPath(prefix, "certificate_chain"), diags)
	checkDataSourceRedacted(cert.GetPrivateKey(), joinProtoPath(prefix, "private_key"), diags)
	checkDataSourceRedacted(cert.GetPassword(), joinProtoPath(prefix, "password"), diags)
	checkDataSourceRedacted(cert.GetOcspStaple(), joinProtoPath(prefix, "ocsp_staple"), diags)
}

func scanValidationContextForRedacted(vc *tlsv3.CertificateValidationContext, prefix string, diags *[]diag.Diagnostic) {
	if vc == nil {
		return
	}
	checkDataSourceRedacted(vc.GetTrustedCa(), joinProtoPath(prefix, "trusted_ca"), diags)
	checkDataSourceRedacted(vc.GetCrl(), joinProtoPath(prefix, "crl"), diags)
}

func scanCommonTlsContextForRedacted(ctc *tlsv3.CommonTlsContext, prefix string, diags *[]diag.Diagnostic) {
	if ctc == nil {
		return
	}
	for i, cert := range ctc.GetTlsCertificates() {
		scanTlsCertificateForRedacted(cert, joinIndexPath(prefix, "tls_certificates", i), diags)
	}
	if vc := ctc.GetValidationContext(); vc != nil {
		scanValidationContextForRedacted(vc, joinProtoPath(prefix, "validation_context"), diags)
	}
	if cvc := ctc.GetCombinedValidationContext(); cvc != nil {
		scanValidationContextForRedacted(cvc.GetDefaultValidationContext(), joinProtoPath(prefix, "combined_validation_context.default_validation_context"), diags)
	}
}

func scanSecretForRedacted(s *tlsv3.Secret, prefix string, diags *[]diag.Diagnostic) {
	if s == nil {
		return
	}
	if tc := s.GetTlsCertificate(); tc != nil {
		scanTlsCertificateForRedacted(tc, joinProtoPath(prefix, "tls_certificate"), diags)
	}
	if vc := s.GetValidationContext(); vc != nil {
		scanValidationContextForRedacted(vc, joinProtoPath(prefix, "validation_context"), diags)
	}
	if stk := s.GetSessionTicketKeys(); stk != nil {
		for i, k := range stk.GetKeys() {
			checkDataSourceRedacted(k, joinIndexPath(joinProtoPath(prefix, "session_ticket_keys"), "keys", i), diags)
		}
	}
	if gs := s.GetGenericSecret(); gs != nil {
		checkDataSourceRedacted(gs.GetSecret(), joinProtoPath(prefix, "generic_secret.secret"), diags)
	}
}

func scanTransportSocketForRedacted(ts *corev3.TransportSocket, prefix string, reg *schema.SchemaRegistry, diags *[]diag.Diagnostic) {
	if ts == nil || ts.GetTypedConfig() == nil {
		return
	}
	tc := ts.GetTypedConfig()
	fn := extractFullNameFromURL(tc.GetTypeUrl())
	switch fn {
	case "envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext":
		var dtc tlsv3.DownstreamTlsContext
		if err := proto.Unmarshal(tc.GetValue(), &dtc); err == nil {
			scanCommonTlsContextForRedacted(dtc.GetCommonTlsContext(), joinProtoPath(prefix, "typed_config.common_tls_context"), diags)
			if stk := dtc.GetSessionTicketKeys(); stk != nil {
				for i, k := range stk.GetKeys() {
					checkDataSourceRedacted(k, joinIndexPath(joinProtoPath(prefix, "typed_config.session_ticket_keys"), "keys", i), diags)
				}
			}
		}
	case "envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext":
		var utc tlsv3.UpstreamTlsContext
		if err := proto.Unmarshal(tc.GetValue(), &utc); err == nil {
			scanCommonTlsContextForRedacted(utc.GetCommonTlsContext(), joinProtoPath(prefix, "typed_config.common_tls_context"), diags)
		}
	}
}

func scanListenerTLSForRedacted(l *listenerv3.Listener, prefix string, reg *schema.SchemaRegistry, diags *[]diag.Diagnostic) {
	if l == nil {
		return
	}
	for i, fc := range l.GetFilterChains() {
		if fc == nil {
			continue
		}
		scanTransportSocketForRedacted(fc.GetTransportSocket(), joinProtoPath(joinIndexPath(prefix, "filter_chains", i), "transport_socket"), reg, diags)
	}
	if dfc := l.GetDefaultFilterChain(); dfc != nil {
		scanTransportSocketForRedacted(dfc.GetTransportSocket(), joinProtoPath(prefix, "default_filter_chain.transport_socket"), reg, diags)
	}
}

func scanClusterTLSForRedacted(c *clusterv3.Cluster, prefix string, reg *schema.SchemaRegistry, diags *[]diag.Diagnostic) {
	if c == nil {
		return
	}
	scanTransportSocketForRedacted(c.GetTransportSocket(), joinProtoPath(prefix, "transport_socket"), reg, diags)
	for i, tsm := range c.GetTransportSocketMatches() {
		if tsm == nil {
			continue
		}
		scanTransportSocketForRedacted(tsm.GetTransportSocket(), joinProtoPath(joinIndexPath(prefix, "transport_socket_matches", i), "transport_socket"), reg, diags)
	}
}
