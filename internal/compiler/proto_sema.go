package compiler

import (
	"context"
	"fmt"
	"sort"
	"strings"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
)

// runProtoSemanticChecks performs descriptor-driven semantic cross-reference
// validation across all emitted Envoy v3 protobuf messages (including Tier-2
// typed blocks, schema-native ExtraFields, raw {}, and unpacked registered Any
// payloads). It catches references that live inside arbitrary Envoy extensions:
//   - envoy.config.core.v3.GrpcService.EnvoyGrpc.cluster_name -> declared clusters
//   - envoy.extensions.transport_sockets.tls.v3.SdsSecretConfig.name -> declared secrets (snapshot mode)
//   - envoy.config.core.v3.EnvoyInternalAddress.server_listener_name -> declared internal listeners
//   - Bootstrap with internal_listener -> missing envoy.bootstrap.internal_listener bootstrap_extension
func runProtoSemanticChecks(
	ctx context.Context,
	res *CompileResult,
	emitRes *emitResult,
	semaRes *semaResult,
	opts CompileOptions,
	dc *diagCollector,
) {
	if res == nil || emitRes == nil || semaRes == nil || opts.Registry == nil {
		return
	}

	isSnapshotFmt := opts.Format == schema.FormatXDSSnapshotYAML || opts.Format == schema.FormatXDSSnapshotJSON
	isBootstrapFmt := opts.Format == schema.FormatBootstrapYAML || opts.Format == schema.FormatBootstrapJSON

	// Collect symbol tables directly from the emitted envelopes so both Tier-1
	// and Tier-2/ExtraFields resources are accounted for uniformly.
	declaredClusters := make(map[string]bool)
	declaredSecrets := make(map[string]bool)
	declaredInternalListeners := make(map[string]bool)
	hasDynamicLDS := false
	hasDynamicCDS := semaRes.hasDynamicCDS
	hasBootstrapInternalExt := false
	hasAnyBootstrap := false
	var firstInternalListenerPath string
	var firstInternalListenerEnvIdx int

	collectListener := func(envIdx int, l *listenerv3.Listener, lPath string) {
		if l == nil {
			return
		}
		if l.GetInternalListener() != nil {
			if l.GetName() != "" {
				declaredInternalListeners[l.GetName()] = true
			}
			if firstInternalListenerPath == "" {
				firstInternalListenerPath = lPath
				firstInternalListenerEnvIdx = envIdx
			}
		}
	}

	for envIdx, env := range res.Envelopes {
		if env == nil || env.Message == nil {
			continue
		}
		switch m := env.Message.(type) {
		case *bootstrapv3.Bootstrap:
			hasAnyBootstrap = true
			if dr := m.GetDynamicResources(); dr != nil {
				if dr.GetCdsConfig() != nil {
					hasDynamicCDS = true
				}
				if dr.GetLdsConfig() != nil {
					hasDynamicLDS = true
				}
			}
			for _, ext := range m.GetBootstrapExtensions() {
				if ext == nil {
					continue
				}
				if ext.GetName() == "envoy.bootstrap.internal_listener" ||
					(ext.GetTypedConfig() != nil && extractProtoFullName(ext.GetTypedConfig().GetTypeUrl()) == "envoy.extensions.bootstrap.internal_listener.v3.InternalListener") {
					hasBootstrapInternalExt = true
				}
			}
			if sr := m.GetStaticResources(); sr != nil {
				for i, l := range sr.GetListeners() {
					collectListener(envIdx, l, joinProtoIndex("static_resources.listeners", i))
				}
				for _, c := range sr.GetClusters() {
					if c != nil && c.GetName() != "" {
						declaredClusters[c.GetName()] = true
					}
				}
				for _, s := range sr.GetSecrets() {
					if s != nil && s.GetName() != "" {
						declaredSecrets[s.GetName()] = true
					}
				}
			}
		case *listenerv3.Listener:
			collectListener(envIdx, m, "")
		default:
			rm := env.Message.ProtoReflect()
			switch rm.Descriptor().FullName() {
			case "envoy.config.cluster.v3.Cluster":
				if fd := rm.Descriptor().Fields().ByName("name"); fd != nil {
					if n := rm.Get(fd).String(); n != "" {
						declaredClusters[n] = true
					}
				}
			case "envoy.extensions.transport_sockets.tls.v3.Secret":
				if fd := rm.Descriptor().Fields().ByName("name"); fd != nil {
					if n := rm.Get(fd).String(); n != "" {
						declaredSecrets[n] = true
					}
				}
			}
		}
	}

	clusterList := sortedMapKeys(declaredClusters)
	secretList := sortedMapKeys(declaredSecrets)
	internalListenerList := sortedMapKeys(declaredInternalListeners)

	// Build a dedup set of warnings already emitted by Pass 2 so we never
	// double-report a cluster or secret reference already warned on by Tier-1.
	existingWarnings := make(map[string]bool, len(dc.diags))
	for _, d := range dc.diags {
		if d.Severity == diag.SeverityWarning || d.Severity == diag.SeverityInfo {
			existingWarnings[d.Code+"|"+d.Message] = true
		}
	}

	emitOnceWarn := func(code string, sp diag.Span, protoPath, hint, format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		key := code + "|" + msg
		if existingWarnings[key] {
			return
		}
		existingWarnings[key] = true
		dc.warnf(code, sp, protoPath, hint, "%s", msg)
	}

	// Check that a Bootstrap declaring an internal_listener registers the
	// mandatory envoy.bootstrap.internal_listener bootstrap extension.
	if isBootstrapFmt && hasAnyBootstrap && firstInternalListenerPath != "" && !hasBootstrapInternalExt {
		var prov *ProvenanceTable
		if firstInternalListenerEnvIdx < len(emitRes.provenances) {
			prov = emitRes.provenances[firstInternalListenerEnvIdx]
		}
		emitOnceWarn(
			CodeWarnUnresolvedRef,
			prov.Lookup(firstInternalListenerPath),
			firstInternalListenerPath,
			"add envoy.bootstrap.internal_listener to bootstrap.bootstrap_extensions",
			"listener uses internal_listener without envoy.bootstrap.internal_listener in bootstrap_extensions",
		)
	}

	// Walk every emitted envelope recursively (including unpacked registered Any).
	for i, env := range res.Envelopes {
		if err := ctx.Err(); err != nil {
			return
		}
		if env == nil || env.Message == nil {
			continue
		}
		var prov *ProvenanceTable
		if i < len(emitRes.provenances) {
			prov = emitRes.provenances[i]
		}
		overlayPaths := make(map[string]bool, len(env.UnregisteredAnys))
		for _, ov := range env.UnregisteredAnys {
			overlayPaths[ov.ProtoPath] = true
		}

		var walk func(m protoreflect.Message, path string, anyDepth int)
		walk = func(m protoreflect.Message, path string, anyDepth int) {
			if !m.IsValid() || anyDepth > maxValidateAnyDepth {
				return
			}
			md := m.Descriptor()
			fullName := md.FullName()

			switch fullName {
			case "envoy.config.core.v3.GrpcService.EnvoyGrpc":
				if fd := md.Fields().ByName("cluster_name"); fd != nil && m.Has(fd) {
					name := m.Get(fd).String()
					if name != "" && !declaredClusters[name] && !hasDynamicCDS {
						p := joinProtoPath(path, "cluster_name")
						hint := ""
						if similar := suggestSimilar(name, clusterList, 2); len(similar) > 0 {
							hint = fmt.Sprintf("did you mean %s?", strings.Join(similar, ", "))
						} else if len(clusterList) > 0 {
							hint = fmt.Sprintf("declared clusters: %s", strings.Join(clusterList, ", "))
						}
						emitOnceWarn(CodeWarnUnresolvedRef, prov.Lookup(p), p, hint, "unresolved cluster reference %q", name)
					}
				}

			case "envoy.extensions.transport_sockets.tls.v3.SdsSecretConfig":
				if isSnapshotFmt {
					if fd := md.Fields().ByName("name"); fd != nil && m.Has(fd) {
						name := m.Get(fd).String()
						if name != "" && !declaredSecrets[name] {
							p := joinProtoPath(path, "name")
							hint := ""
							if similar := suggestSimilar(name, secretList, 2); len(similar) > 0 {
								hint = fmt.Sprintf("did you mean %s?", strings.Join(similar, ", "))
							}
							emitOnceWarn(CodeWarnUnresolvedRef, prov.Lookup(p), p, hint, "unresolved secret reference %q", name)
						}
					}
				}

			case "envoy.config.core.v3.EnvoyInternalAddress":
				if (isBootstrapFmt || isSnapshotFmt) && !hasDynamicLDS {
					if fd := md.Fields().ByName("server_listener_name"); fd != nil && m.Has(fd) {
						name := m.Get(fd).String()
						if name != "" && !declaredInternalListeners[name] {
							p := joinProtoPath(path, "server_listener_name")
							hint := ""
							if similar := suggestSimilar(name, internalListenerList, 2); len(similar) > 0 {
								hint = fmt.Sprintf("did you mean %s?", strings.Join(similar, ", "))
							} else if len(internalListenerList) > 0 {
								hint = fmt.Sprintf("declared internal listeners: %s", strings.Join(internalListenerList, ", "))
							}
							emitOnceWarn(CodeWarnUnresolvedRef, prov.Lookup(p), p, hint, "unresolved internal listener reference %q", name)
						}
					}
				}

			case "google.protobuf.Any":
				if overlayPaths[path] {
					return
				}
				if a, ok := m.Interface().(*anypb.Any); ok && a != nil && a.TypeUrl != "" {
					if mt, found := opts.Registry.FindMessageByURL(a.TypeUrl); found {
						child := mt.New().Interface()
						if err := proto.Unmarshal(a.Value, child); err == nil {
							walk(child.ProtoReflect(), path, anyDepth+1)
						}
					}
				}
				return
			}

			// Deterministic ascending field-number traversal.
			fds := md.Fields()
			for j := 0; j < fds.Len(); j++ {
				fd := fds.Get(j)
				if !m.Has(fd) {
					continue
				}
				fp := joinProtoPath(path, string(fd.Name()))
				switch {
				case fd.IsList():
					if fd.Kind() != protoreflect.MessageKind {
						continue
					}
					list := m.Get(fd).List()
					for k := 0; k < list.Len(); k++ {
						walk(list.Get(k).Message(), joinProtoIndex(fp, k), anyDepth)
					}
				case fd.IsMap():
					if fd.MapValue().Kind() != protoreflect.MessageKind {
						continue
					}
					mp := m.Get(fd).Map()
					type mkv struct {
						k protoreflect.MapKey
						s string
						v protoreflect.Value
					}
					var items []mkv
					mp.Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
						items = append(items, mkv{k: k, s: k.String(), v: v})
						return true
					})
					sort.Slice(items, func(a, b int) bool { return items[a].s < items[b].s })
					for _, item := range items {
						walk(item.v.Message(), joinProtoMapKey(fp, fd.MapKey().Kind(), item.s), anyDepth)
					}
				case fd.Kind() == protoreflect.MessageKind:
					walk(m.Get(fd).Message(), fp, anyDepth)
				}
			}
		}

		walk(env.Message.ProtoReflect(), "", 0)
	}
}

func sortedMapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
