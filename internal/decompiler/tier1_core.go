package decompiler

import (
	"net"
	"sort"
	"strconv"
	"strings"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/ir"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const (
	minProtoDurationSec int64 = -315576000000
	maxProtoDurationSec int64 = 315576000000
	nanosPerSec         int64 = 1_000_000_000
)

// --- Duration ---

func (l *liftContext) liftDuration(d *durationpb.Duration, protoPath string) *ir.DurationValue {
	if d == nil {
		return nil
	}
	return l.normalizeDuration(d.GetSeconds(), d.GetNanos(), protoPath)
}

func (l *liftContext) normalizeDuration(sec int64, nanos int32, protoPath string) *ir.DurationValue {
	if nanos >= 1_000_000_000 || nanos <= -1_000_000_000 {
		sec += int64(nanos / 1_000_000_000)
		nanos %= 1_000_000_000
	}
	if sec > 0 && nanos < 0 {
		sec--
		nanos += 1_000_000_000
	} else if sec < 0 && nanos > 0 {
		sec++
		nanos -= 1_000_000_000
	}
	if sec < minProtoDurationSec || sec > maxProtoDurationSec {
		l.addError(
			CodeWireDecodeFailed,
			protoPath,
			"google.protobuf.Duration must be within [-315576000000s, +315576000000s]",
			"duration seconds %d out of google.protobuf.Duration range",
			sec,
		)
	}
	return &ir.DurationValue{
		Seconds: sec,
		Nanos:   nanos,
	}
}

// formatCanonicalDuration formats a protobuf (seconds, nanos) pair into ELL's
// unique overflow-free canonical duration normal form.
func formatCanonicalDuration(sec int64, nanos int32) string {
	return (ir.DurationValue{Seconds: sec, Nanos: nanos}).FormatCanonical()
}

// --- Wrappers ---

func liftBoolPtr(w *wrapperspb.BoolValue) *bool {
	if w == nil {
		return nil
	}
	v := w.GetValue()
	return &v
}

func liftUint32Ptr(w *wrapperspb.UInt32Value) *uint32 {
	if w == nil {
		return nil
	}
	v := w.GetValue()
	return &v
}

// --- DataSource ---

func (l *liftContext) liftDataSource(ds *corev3.DataSource, protoPath string) *ir.DataSource {
	if ds == nil {
		return nil
	}
	ft := newFieldTracker(ds)
	out := &ir.DataSource{}

	switch s := ds.Specifier.(type) {
	case *corev3.DataSource_Filename:
		ft.mark(1)
		out.Kind = ir.DataSourceFilename
		out.Value = s.Filename
	case *corev3.DataSource_InlineBytes:
		ft.mark(2)
		out.Kind = ir.DataSourceInlineBytes
		out.Bytes = append([]byte(nil), s.InlineBytes...)
	case *corev3.DataSource_InlineString:
		ft.mark(3)
		out.Kind = ir.DataSourceInlineString
		out.Value = s.InlineString
	case *corev3.DataSource_EnvironmentVariable:
		ft.mark(4)
		out.Kind = ir.DataSourceEnvironmentVariable
		out.Value = s.EnvironmentVariable
	}

	if wd := ds.GetWatchedDirectory(); wd != nil {
		ft.mark(5)
		out.WatchedDirectory = l.liftTypedMessage(wd.ProtoReflect(), "", joinProtoPath(protoPath, "watched_directory"))
		out.UseBlockForm = true
	}

	ft.finalize(l, &out.Passthrough, protoPath)

	if out.Kind == ir.DataSourceUnset || len(out.ExtraFields) > 0 || len(out.RawFields) > 0 || len(out.UnknownFields) > 0 {
		out.UseBlockForm = true
	}
	return out
}

// --- Address ---

func (l *liftContext) liftAddress(addr *corev3.Address, protoPath string) *ir.AddressSpec {
	if addr == nil {
		return nil
	}
	ft := newFieldTracker(addr)
	out := &ir.AddressSpec{}

	switch a := addr.Address.(type) {
	case *corev3.Address_SocketAddress:
		sa := a.SocketAddress
		if sa != nil {
			saPath := joinProtoPath(protoPath, "socket_address")
			saFT := newFieldTracker(sa)
			if saFT.hasUnknownBytes() {
				// Leave socket_address unmarked on addr so raw {} preserves the
				// nested message + its wire-level unknown fields losslessly.
				out.UseBlockForm = true
			} else {
				ft.mark(1)
				out.Kind = ir.AddressSocket

				// protocol (#1)
				if sa.Protocol != corev3.SocketAddress_TCP {
					saFT.mark(1)
					name, _ := enumValueNameOrOpen(sa.Protocol.Descriptor(), protoreflect.EnumNumber(sa.Protocol))
					out.Protocol = name
					out.UseBlockForm = true
				}
				// address (#2)
				if sa.Address != "" {
					saFT.mark(2)
					out.IP = sa.Address
				}
				// port_specifier (#3 port_value, #4 named_port)
				switch ps := sa.PortSpecifier.(type) {
				case *corev3.SocketAddress_PortValue:
					saFT.mark(3)
					out.Port = ps.PortValue
					out.HasPort = true
				case *corev3.SocketAddress_NamedPort:
					saFT.mark(4)
					out.NamedPort = ps.NamedPort
					out.UseBlockForm = true
				default:
					// Port specifier omitted -> cannot use "ip:port" shorthand.
					out.UseBlockForm = true
				}
				// resolver_name (#5)
				if sa.ResolverName != "" {
					saFT.mark(5)
					out.ResolverName = sa.ResolverName
					out.UseBlockForm = true
				}
				// ipv4_compat (#6)
				if sa.Ipv4Compat {
					saFT.mark(6)
					out.IPv4Compat = true
					out.UseBlockForm = true
				}

				if residual := saFT.collectResidualEntries(l, saPath); len(residual) > 0 {
					appendNestedResidual(l, &out.Passthrough, addr.ProtoReflect().Descriptor().FullName(), "socket_address", residual)
					out.UseBlockForm = true
				}

				// Verify shorthand round-trips cleanly via net.SplitHostPort.
				if !out.UseBlockForm {
					portStr := strconv.FormatUint(uint64(out.Port), 10)
					joined := net.JoinHostPort(out.IP, portStr)
					h, p, err := net.SplitHostPort(joined)
					if err != nil || h != out.IP || p != portStr {
						out.UseBlockForm = true
					}
				}
			}
		} else {
			ft.mark(1)
			out.Kind = ir.AddressSocket
			out.UseBlockForm = true
		}

	case *corev3.Address_Pipe:
		pipe := a.Pipe
		if pipe != nil {
			pipePath := joinProtoPath(protoPath, "pipe")
			pipeFT := newFieldTracker(pipe)
			if pipeFT.hasUnknownBytes() {
				out.UseBlockForm = true
			} else {
				ft.mark(2)
				out.Kind = ir.AddressPipe
				if pipe.Path != "" {
					pipeFT.mark(1)
					out.PipePath = pipe.Path
				} else {
					out.UseBlockForm = true
				}
				if pipe.Mode != 0 {
					pipeFT.mark(2)
					out.PipeMode = pipe.Mode
					out.UseBlockForm = true
				}
				if residual := pipeFT.collectResidualEntriesMode(l, pipePath, true); len(residual) > 0 {
					appendNestedResidual(l, &out.Passthrough, addr.ProtoReflect().Descriptor().FullName(), "pipe", residual)
					out.UseBlockForm = true
				}
			}
		} else {
			ft.mark(2)
			out.Kind = ir.AddressPipe
			out.UseBlockForm = true
		}

	case *corev3.Address_EnvoyInternalAddress:
		eia := a.EnvoyInternalAddress
		out.UseBlockForm = true
		if eia != nil {
			eiaPath := joinProtoPath(protoPath, "envoy_internal_address")
			eiaFT := newFieldTracker(eia)
			if !eiaFT.hasUnknownBytes() {
				ft.mark(3)
				out.Kind = ir.AddressEnvoyInternal
				if sln, ok := eia.AddressNameSpecifier.(*corev3.EnvoyInternalAddress_ServerListenerName); ok {
					eiaFT.mark(1)
					out.InternalServerListener = sln.ServerListenerName
				}
				if eia.EndpointId != "" {
					eiaFT.mark(2)
					out.InternalEndpointID = eia.EndpointId
				}
				if residual := eiaFT.collectResidualEntries(l, eiaPath); len(residual) > 0 {
					appendNestedResidual(l, &out.Passthrough, addr.ProtoReflect().Descriptor().FullName(), "envoy_internal_address", residual)
				}
			}
		} else {
			ft.mark(3)
			out.Kind = ir.AddressEnvoyInternal
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	if out.Kind == ir.AddressUnset || len(out.ExtraFields) > 0 || len(out.RawFields) > 0 || len(out.UnknownFields) > 0 {
		out.UseBlockForm = true
	}
	return out
}

// formatAddressShorthand returns the canonical string shorthand for a Socket or
// Pipe AddressSpec when UseBlockForm is false.
func formatAddressShorthand(a *ir.AddressSpec) (string, bool) {
	if a == nil || a.UseBlockForm {
		return "", false
	}
	switch a.Kind {
	case ir.AddressSocket:
		if !a.HasPort || a.NamedPort != "" || a.Protocol != "" || a.IPv4Compat || a.ResolverName != "" {
			return "", false
		}
		return net.JoinHostPort(a.IP, strconv.FormatUint(uint64(a.Port), 10)), true
	case ir.AddressPipe:
		if a.PipePath == "" || a.PipeMode != 0 {
			return "", false
		}
		return "unix://" + a.PipePath, true
	default:
		return "", false
	}
}

// --- CidrRange ---

func (l *liftContext) liftCidrRange(cr *corev3.CidrRange, protoPath string) *ir.CidrRangeSpec {
	if cr == nil {
		return nil
	}
	ft := newFieldTracker(cr)
	out := &ir.CidrRangeSpec{}
	if cr.AddressPrefix != "" {
		ft.mark(1)
		out.AddressPrefix = cr.AddressPrefix
	}
	if cr.PrefixLen != nil {
		ft.mark(2)
		out.PrefixLen = liftUint32Ptr(cr.PrefixLen)
	}
	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

// --- Header Mutations ---

func (l *liftContext) liftHeaderMutations(
	toAdd []*corev3.HeaderValueOption,
	toRemove []string,
	addFieldName string,
	parentPath string,
) *ir.HeaderMutationsSpec {
	if len(toAdd) == 0 && len(toRemove) == 0 {
		return nil
	}

	out := &ir.HeaderMutationsSpec{}
	if len(toRemove) > 0 {
		out.Remove = append([]string(nil), toRemove...)
	}

	canUseShorthand := len(toAdd) > 0
	var uniformAction corev3.HeaderValueOption_HeaderAppendAction
	seenKeys := make(map[string]bool, len(toAdd))

	for i, hvo := range toAdd {
		if hvo == nil {
			canUseShorthand = false
			continue
		}
		hvoPath := joinIndexPath(parentPath, addFieldName, i)
		ft := newFieldTracker(hvo)
		opt := &ir.HeaderValueOptionSpec{}

		// header (#1)
		if hv := hvo.GetHeader(); hv != nil {
			hvPath := joinProtoPath(hvoPath, "header")
			hvFT := newFieldTracker(hv)
			if hvFT.hasUnknownBytes() {
				canUseShorthand = false
			} else {
				ft.mark(1)
				if hv.Key != "" {
					hvFT.mark(1)
					opt.Key = hv.Key
				}
				if hv.Value != "" {
					hvFT.mark(2)
					opt.Value = hv.Value
				}
				if residual := hvFT.collectResidualEntries(l, hvPath); len(residual) > 0 {
					appendNestedResidual(l, &opt.Passthrough, hvo.ProtoReflect().Descriptor().FullName(), "header", residual)
					canUseShorthand = false
				}
			}
		} else {
			canUseShorthand = false
		}

		// append (#2, deprecated BoolValue)
		if hvo.Append != nil {
			ft.mark(2)
			opt.AppendDeprecated = liftBoolPtr(hvo.Append)
			canUseShorthand = false
			l.addWarning(
				CodeDeprecatedField,
				joinProtoPath(hvoPath, "append"),
				"use append_action instead of deprecated HeaderValueOption.append",
				"deprecated Envoy v3 field HeaderValueOption.append preserved losslessly",
			)
		}

		// append_action (#3)
		if hvo.AppendAction != corev3.HeaderValueOption_APPEND_IF_EXISTS_OR_ADD {
			ft.mark(3)
			name, ok := enumValueNameOrOpen(hvo.AppendAction.Descriptor(), protoreflect.EnumNumber(hvo.AppendAction))
			opt.AppendAction = name
			if !ok || (hvo.AppendAction != corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD) {
				canUseShorthand = false
			}
		}

		// keep_empty_value (#4)
		if hvo.KeepEmptyValue {
			ft.mark(4)
			opt.KeepEmptyValue = true
			canUseShorthand = false
		}

		ft.finalize(l, &opt.Passthrough, hvoPath)
		if len(opt.ExtraFields) > 0 || len(opt.RawFields) > 0 || len(opt.UnknownFields) > 0 {
			canUseShorthand = false
		}

		if canUseShorthand {
			if i == 0 {
				uniformAction = hvo.AppendAction
			} else if hvo.AppendAction != uniformAction {
				canUseShorthand = false
			}
			if seenKeys[opt.Key] {
				canUseShorthand = false
			}
			seenKeys[opt.Key] = true
		}

		out.Options = append(out.Options, opt)
	}

	if canUseShorthand {
		if uniformAction != corev3.HeaderValueOption_APPEND_IF_EXISTS_OR_ADD &&
			uniformAction != corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD {
			canUseShorthand = false
		}
	}
	out.UseShorthand = canUseShorthand
	return out
}

// --- RetryPolicy ---

func (l *liftContext) liftRetryPolicy(rp *routev3.RetryPolicy, protoPath string) *ir.RetryPolicySpec {
	if rp == nil {
		return nil
	}
	ft := newFieldTracker(rp)
	out := &ir.RetryPolicySpec{}

	if rp.RetryOn != "" {
		ft.mark(1)
		out.RetryOnRaw = rp.RetryOn
		if tokens, ok := splitCanonicalRetryOn(rp.RetryOn); ok {
			out.RetryOnTokens = tokens
			out.UseListForm = true
		}
	}
	if rp.NumRetries != nil {
		ft.mark(2)
		out.NumRetries = liftUint32Ptr(rp.NumRetries)
	}
	if rp.PerTryTimeout != nil {
		ft.mark(3)
		out.PerTryTimeout = l.liftDuration(rp.PerTryTimeout, joinProtoPath(protoPath, "per_try_timeout"))
	}
	if len(rp.RetriableStatusCodes) > 0 {
		ft.mark(7)
		out.RetriableStatusCodes = append([]uint32(nil), rp.RetriableStatusCodes...)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func splitCanonicalRetryOn(raw string) ([]string, bool) {
	if raw == "" {
		return nil, false
	}
	parts := strings.Split(raw, ",")
	for _, p := range parts {
		if p == "" || strings.TrimSpace(p) != p {
			return nil, false
		}
	}
	if strings.Join(parts, ",") != raw {
		return nil, false
	}
	return parts, true
}

// --- Metadata (corev3.Metadata) ---

// tryLiftSimpleCoreMetadata lifts corev3.Metadata to *ir.ObjectValue ONLY when
// solely filter_metadata is populated (no typed_filter_metadata and no unknown
// fields); otherwise returns (nil, false) so the caller leaves metadata unmarked
// for lossless raw {} capture.
func tryLiftSimpleCoreMetadata(md *corev3.Metadata) (*ir.ObjectValue, bool) {
	if md == nil {
		return nil, false
	}
	if len(md.ProtoReflect().GetUnknown()) > 0 {
		return nil, false
	}
	if len(md.GetTypedFilterMetadata()) > 0 {
		return nil, false
	}
	// Verify no unexpected fields beyond filter_metadata (#1) are populated.
	extra := false
	md.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if fd.Number() != 1 {
			extra = true
			return false
		}
		return true
	})
	if extra || len(md.GetFilterMetadata()) == 0 {
		return nil, false
	}
	keys := make([]string, 0, len(md.FilterMetadata))
	for k := range md.FilterMetadata {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	entries := make([]ir.FieldEntry, len(keys))
	for i, k := range keys {
		entries[i] = ir.FieldEntry{
			Name:  k,
			Value: liftStructPB(md.FilterMetadata[k]),
		}
	}
	return &ir.ObjectValue{Entries: entries}, true
}

// --- TypedPerFilterConfig (map<string, google.protobuf.Any>) ---

func (l *liftContext) liftTypedPerFilterConfigMap(
	m map[string]*anypb.Any,
	fieldName string,
	parentPath string,
) []*ir.NamedExtension {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]*ir.NamedExtension, 0, len(keys))
	for _, k := range keys {
		a := m[k]
		elemPath := joinMapPath(parentPath, fieldName, protoreflect.StringKind, k)
		tm, rawExt := l.liftAnyExtension(a, elemPath)
		if tm == nil && rawExt == nil {
			// Empty Any without type_url: synthesize empty TypedMessage? Actually
			// avoid invalid NamedExtension (VerifyIR requires Typed or Raw).
			rawExt = &ir.RawExtension{
				TypeURL:  defaultTypeURLPrefix + "google.protobuf.Empty",
				Encoding: ir.EncodingJSON,
			}
		}
		out = append(out, &ir.NamedExtension{
			Key:   k,
			Typed: tm,
			Raw:   rawExt,
		})
	}
	return out
}

// --- SDS Secret Config ---

func (l *liftContext) tryLiftSdsSecretConfig(sc *tlsv3.SdsSecretConfig, protoPath string) (*ir.SDSRefValue, bool) {
	if sc == nil {
		return nil, false
	}
	ft := newFieldTracker(sc)
	if ft.hasUnknownBytes() {
		return nil, false
	}
	out := &ir.SDSRefValue{}
	if sc.Name != "" {
		ft.mark(1)
		out.Name = sc.Name
	}
	if sc.SdsConfig != nil {
		ft.mark(2)
		out.SDSConfig = l.liftTypedMessage(sc.SdsConfig.ProtoReflect(), "", joinProtoPath(protoPath, "sds_config"))
	}
	if ft.hasUnconsumedFields() {
		return nil, false
	}
	return out, true
}

// --- Locality ID ---

func (l *liftContext) liftLocalityID(loc *corev3.Locality, protoPath string) *ir.LocalityIDSpec {
	if loc == nil {
		return nil
	}
	ft := newFieldTracker(loc)
	out := &ir.LocalityIDSpec{}
	if loc.Region != "" {
		ft.mark(1)
		out.Region = loc.Region
	}
	if loc.Zone != "" {
		ft.mark(2)
		out.Zone = loc.Zone
	}
	if loc.SubZone != "" {
		ft.mark(3)
		out.SubZone = loc.SubZone
	}
	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}
