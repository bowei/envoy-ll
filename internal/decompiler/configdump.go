package decompiler

import (
	"context"
	"fmt"

	adminv3 "github.com/envoyproxy/go-control-plane/envoy/admin/v3"
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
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
		var prefix string
		scan := true
		switch m := env.Message.(type) {
		case *tlsv3.Secret:
			prefix = namedOrIndexedPrefix("secret", "secrets", m.GetName(), i)
		case *listenerv3.Listener:
			prefix = namedOrIndexedPrefix("listener", "listeners", m.GetName(), i)
		case *clusterv3.Cluster:
			if m.GetType() == clusterv3.Cluster_EDS {
				edsClusters++
			}
			prefix = namedOrIndexedPrefix("cluster", "clusters", m.GetName(), i)
		case *endpointv3.ClusterLoadAssignment:
			endpointResources++
			scan = false
		case *bootstrapv3.Bootstrap:
			if sr := m.GetStaticResources(); sr != nil {
				for _, c := range sr.GetClusters() {
					if c.GetType() == clusterv3.Cluster_EDS {
						edsClusters++
					}
				}
			}
		default:
			scan = false
		}
		if scan {
			scanMessageForRedactedSecrets(env.Message, prefix, env.UnregisteredAnys, reg, &diags)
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

func namedOrIndexedPrefix(singular, plural, name string, idx int) string {
	if name != "" {
		return fmt.Sprintf("%s[%q]", singular, name)
	}
	return fmt.Sprintf("%s[%d]", plural, idx)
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

func scanMessageForRedactedSecrets(msg proto.Message, prefix string, overlays []schema.UnregisteredAnyOverlay, reg *schema.SchemaRegistry, diags *[]diag.Diagnostic) {
	if msg == nil {
		return
	}
	var skip map[string]bool
	if len(overlays) > 0 {
		skip = make(map[string]bool, len(overlays))
		for _, ov := range overlays {
			skip[joinProtoPath(prefix, ov.ProtoPath)] = true
		}
	}
	schema.WalkProtoMessages(msg.ProtoReflect(), prefix, schema.WalkProtoOptions{
		Reg:          reg,
		SkipAnyPaths: skip,
	}, func(m protoreflect.Message, path string, _ bool) bool {
		if m.Descriptor().FullName() != "envoy.config.core.v3.DataSource" {
			return true
		}
		fields := m.Descriptor().Fields()
		if fd := fields.ByName("inline_string"); fd != nil && m.Has(fd) && m.Get(fd).String() == redactedSentinel {
			*diags = append(*diags, diagWarn(
				CodeRedactedSecret,
				joinProtoPath(path, "inline_string"),
				"Envoy Admin /config_dump redacts secret material; replace this placeholder with real credentials or SDS before deploying",
				"redacted secret value %q detected in /config_dump",
				redactedSentinel,
			))
		} else if fd := fields.ByName("inline_bytes"); fd != nil && m.Has(fd) && string(m.Get(fd).Bytes()) == redactedSentinel {
			*diags = append(*diags, diagWarn(
				CodeRedactedSecret,
				joinProtoPath(path, "inline_bytes"),
				"Envoy Admin /config_dump redacts secret material; replace this placeholder with real credentials or SDS before deploying",
				"redacted secret value %q detected in /config_dump",
				redactedSentinel,
			))
		}
		return false
	})
}
