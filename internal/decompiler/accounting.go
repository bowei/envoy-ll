package decompiler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// overlayIndex provides O(1) lookup and completeness tracking over an envelope's
// UnregisteredAnyOverlay slice. At the end of Stage 3 for each envelope,
// assertAllConsumed enforces the fail-closed E4099 invariant.
type overlayIndex struct {
	byPath   map[string]schema.UnregisteredAnyOverlay
	consumed map[string]bool
}

func newOverlayIndex(overlays []schema.UnregisteredAnyOverlay) *overlayIndex {
	idx := &overlayIndex{
		byPath:   make(map[string]schema.UnregisteredAnyOverlay, len(overlays)),
		consumed: make(map[string]bool, len(overlays)),
	}
	for _, ov := range overlays {
		idx.byPath[ov.ProtoPath] = ov
	}
	return idx
}

func (idx *overlayIndex) lookupAndConsume(protoPath string) (schema.UnregisteredAnyOverlay, bool) {
	if idx == nil {
		return schema.UnregisteredAnyOverlay{}, false
	}
	ov, ok := idx.byPath[protoPath]
	if !ok {
		return schema.UnregisteredAnyOverlay{}, false
	}
	idx.consumed[protoPath] = true
	return ov, true
}

func (idx *overlayIndex) unconsumedPaths() []string {
	if idx == nil || len(idx.byPath) == 0 {
		return nil
	}
	var missing []string
	for p := range idx.byPath {
		if !idx.consumed[p] {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	return missing
}

// fieldTracker enforces mandatory consumed-field accounting on every protobuf
// message lifted in Stage 3. Any populated field not explicitly marked consumed
// by a verified Tier-1 lifter is automatically captured into Passthrough.RawFields,
// and any wire-level unknown fields are captured into Passthrough.UnknownFields.
type fieldTracker struct {
	msg      protoreflect.Message
	consumed map[protoreflect.FieldNumber]bool
}

func newFieldTracker(m proto.Message) *fieldTracker {
	return newFieldTrackerReflect(m.ProtoReflect())
}

func newFieldTrackerReflect(m protoreflect.Message) *fieldTracker {
	return &fieldTracker{
		msg:      m,
		consumed: make(map[protoreflect.FieldNumber]bool, 16),
	}
}

func (ft *fieldTracker) mark(num protoreflect.FieldNumber) {
	ft.consumed[num] = true
}

func (ft *fieldTracker) markByName(name protoreflect.Name) {
	if fd := ft.msg.Descriptor().Fields().ByName(name); fd != nil {
		ft.consumed[fd.Number()] = true
	}
}

func (ft *fieldTracker) hasUnconsumedFields() bool {
	found := false
	ft.msg.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if !ft.consumed[fd.Number()] {
			found = true
			return false
		}
		return true
	})
	return found
}

func (ft *fieldTracker) hasUnknownBytes() bool {
	return len(ft.msg.GetUnknown()) > 0
}

// ReservedTier1Keys returns a deep copy of the Tier-1 reserved keyword table
// mapping Envoy v3 protobuf full names to reserved ELL block/attribute names.
func ReservedTier1Keys() map[string]map[string]bool {
	out := make(map[string]map[string]bool, len(reservedTier1Keys))
	for msg, keys := range reservedTier1Keys {
		cp := make(map[string]bool, len(keys))
		for k, v := range keys {
			cp[k] = v
		}
		out[string(msg)] = cp
	}
	return out
}

// reservedTier1Keys maps each Tier-1 Envoy v3 protobuf message full name to the
// set of ELL attribute/block names reserved by Tier-1 sugar (or universal escape
// blocks). Any residual proto field whose name is NOT in this set is emitted
// directly as a schema-native Tier-2 field (Passthrough.ExtraFields) with full
// static typing; any residual field whose name collides with a reserved Tier-1
// keyword is safely routed to Passthrough.RawFields (`raw { ... }`).
var reservedTier1Keys = map[protoreflect.FullName]map[string]bool{
	"envoy.config.bootstrap.v3.Bootstrap": {
		"node": true, "admin": true, "dynamic_resources": true, "layered_runtime": true,
		"stats_sinks": true, "stats_sink": true, "bootstrap_extension": true, "overload_manager": true,
	},
	"envoy.config.core.v3.Node": {
		"id": true, "cluster": true, "locality": true, "metadata": true,
	},
	"envoy.config.bootstrap.v3.Admin": {
		"address": true, "access_log": true, "access_log_path": true, "profile_path": true,
	},
	"envoy.config.bootstrap.v3.Bootstrap.DynamicResources": {
		"lds_config": true, "cds_config": true, "ads_config": true,
	},
	"envoy.config.listener.v3.Listener": {
		"stat_prefix": true, "address": true, "additional_address": true,
		"internal_listener": true, "listener_filters_timeout": true,
		"continue_on_listener_filters_timeout": true, "access_log": true,
		"per_connection_buffer_limit": true, "per_connection_buffer_limit_bytes": true,
		"enable_reuse_port": true, "transparent": true, "freebind": true,
		"listener_filter": true, "filter_chain": true, "default_filter_chain": true,
	},
	"envoy.config.listener.v3.ListenerFilter": {
		"filter_name": true, "typed": true, "any": true, "any_raw": true, "filter_disabled": true,
	},
	"envoy.config.listener.v3.FilterChain": {
		"name": true, "match": true, "tls": true, "transport_socket": true,
		"http_connection_manager": true, "tcp_proxy": true, "network_filter": true,
	},
	"envoy.config.listener.v3.FilterChainMatch": {
		"destination_port": true, "server_names": true, "transport_protocol": true,
		"application_protocols": true, "source_ports": true, "address_suffix": true,
		"suffix_len": true, "prefix_range": true, "source_prefix_range": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext": {
		"socket_name": true, "sni": true, "alpn_protocols": true,
		"min_version": true, "max_version": true, "cipher_suites": true,
		"require_client_certificate": true, "allow_renegotiation": true,
		"certificate_sds": true, "validation_sds": true, "certificate": true, "validation": true,
		"combined_validation_context": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext": {
		"socket_name": true, "sni": true, "alpn_protocols": true,
		"min_version": true, "max_version": true, "cipher_suites": true,
		"require_client_certificate": true, "allow_renegotiation": true,
		"certificate_sds": true, "validation_sds": true, "certificate": true, "validation": true,
		"combined_validation_context": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.CommonTlsContext.CombinedCertificateValidationContext": {
		"default_validation_context": true, "validation_context_sds_secret_config": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.TlsCertificate": {
		"chain": true, "certificate_chain": true, "private_key": true, "password": true, "ocsp_staple": true,
		"watched_directory": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.CertificateValidationContext": {
		"trusted_ca": true, "crl": true, "only_verify_leaf_cert_crl": true,
		"match_typed_subject_alt_name": true, "match_typed_subject_alt_names": true,
		"watched_directory": true,
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager": {
		"filter_name": true, "stat_prefix": true, "codec_type": true,
		"use_remote_address": true, "xff_num_trusted_hops": true,
		"stream_idle_timeout": true, "request_timeout": true, "request_headers_timeout": true,
		"drain_timeout": true, "delayed_close_timeout": true, "server_name": true,
		"generate_request_id": true, "route_config": true, "rds": true,
		"access_log": true, "http_filters": true, "upgrade_config": true,
		"upgrade_configs": true, "common_http_protocol_options": true,
		"http2_protocol_options": true, "tracing": true,
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.Tracing": {
		"random_sampling": true, "provider": true,
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.Rds": {
		"route_config_name": true, "config_source": true,
	},
	"envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager.UpgradeConfig": {
		"upgrade_type": true, "enabled": true,
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy": {
		"filter_name": true, "stat_prefix": true, "cluster": true, "idle_timeout": true,
		"max_connect_attempts": true, "weighted_clusters": true, "weighted_cluster": true,
		"access_log": true, "tunneling_config": true,
	},
	"envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy.TunnelingConfig": {
		"hostname": true, "use_post": true, "headers_to_add": true,
		"propagate_response_headers": true, "post_path": true,
	},
	"envoy.config.route.v3.RouteConfiguration": {
		"virtual_host": true, "request_headers": true, "response_headers": true,
		"internal_only_headers": true, "validate_clusters": true,
	},
	"envoy.config.route.v3.VirtualHost": {
		"domains": true, "route": true, "request_headers": true, "response_headers": true,
		"retry_policy": true, "typed_per_filter_config": true,
	},
	"envoy.config.route.v3.Route": {
		"name": true, "match": true, "forward": true, "redirect": true, "direct_response": true,
		"request_headers": true, "response_headers": true, "typed_per_filter_config": true,
	},
	"envoy.config.route.v3.RouteMatch": {
		"prefix": true, "exact": true, "path": true, "regex": true, "safe_regex": true,
		"path_separated_prefix": true, "connect_matcher": true, "case_sensitive": true,
		"header": true, "query_parameter": true, "grpc": true,
	},
	"envoy.config.route.v3.RouteAction": {
		"cluster": true, "cluster_header": true, "prefix_rewrite": true,
		"host_rewrite": true, "host_rewrite_literal": true, "timeout": true,
		"idle_timeout": true, "priority": true, "weighted_clusters": true,
		"weighted_cluster": true, "retry_policy": true, "upgrade_config": true,
	},
	"envoy.config.route.v3.RouteAction.UpgradeConfig": {
		"upgrade_type": true, "enabled": true, "connect_config": true,
	},
	"envoy.config.route.v3.WeightedCluster.ClusterWeight": {
		"name": true, "weight": true, "request_headers": true,
		"response_headers": true, "typed_per_filter_config": true,
	},
	"envoy.config.route.v3.RedirectAction": {
		"host_redirect": true, "path_redirect": true, "prefix_rewrite": true,
		"response_code": true, "https_redirect": true, "strip_query": true, "port_redirect": true,
	},
	"envoy.config.route.v3.DirectResponseAction": {
		"status": true, "body": true,
	},
	"envoy.config.route.v3.RetryPolicy": {
		"retry_on": true, "num_retries": true, "per_try_timeout": true,
		"retry_host_predicate": true, "host_selection_retry_max_attempts": true,
		"retriable_status_codes": true,
	},
	"envoy.config.cluster.v3.Cluster": {
		"type": true, "connect_timeout": true, "lb_policy": true,
		"per_connection_buffer_limit": true, "per_connection_buffer_limit_bytes": true,
		"dns_refresh_rate": true, "respect_dns_ttl": true, "cluster_type": true,
		"circuit_breakers": true, "outlier_detection": true, "health_check": true,
		"tls": true, "transport_socket": true, "endpoints": true, "eds": true,
		"http2": true, "upstream_protocol_options": true, "protocol_option": true,
	},
	"envoy.config.cluster.v3.Cluster.EdsClusterConfig": {
		"service_name": true, "eds_config": true,
	},
	"envoy.config.cluster.v3.CircuitBreakers": {
		"default": true, "high": true, "threshold": true,
	},
	"envoy.config.cluster.v3.CircuitBreakers.Thresholds": {
		"priority": true, "max_connections": true, "max_pending_requests": true,
		"max_requests": true, "max_retries": true, "track_remaining": true,
	},
	"envoy.config.cluster.v3.OutlierDetection": {
		"consecutive_5xx": true, "interval": true, "base_ejection_time": true,
		"max_ejection_percent": true, "enforcing_consecutive_5xx": true,
		"success_rate_minimum_hosts": true, "success_rate_request_volume": true,
	},
	"envoy.config.core.v3.HealthCheck": {
		"timeout": true, "interval": true, "unhealthy_threshold": true,
		"healthy_threshold": true, "initial_jitter": true, "interval_jitter": true,
		"no_traffic_interval": true, "reuse_connection": true,
		"http": true, "tcp": true, "grpc": true, "custom": true,
	},
	"envoy.config.core.v3.HealthCheck.HttpHealthCheck": {
		"host": true, "path": true, "codec_client_type": true, "expected_statuses": true,
	},
	"envoy.config.core.v3.HealthCheck.TcpHealthCheck": {
		"send": true, "receive": true,
	},
	"envoy.config.core.v3.HealthCheck.GrpcHealthCheck": {
		"service_name": true, "authority": true,
	},
	"envoy.config.core.v3.Http2ProtocolOptions": {
		"max_concurrent_streams": true, "initial_stream_window_size": true,
		"initial_connection_window_size": true, "allow_connect": true,
	},
	"envoy.config.endpoint.v3.ClusterLoadAssignment": {
		"cluster_name": true, "locality": true, "policy": true,
	},
	"envoy.config.endpoint.v3.LocalityLbEndpoints": {
		"region": true, "zone": true, "sub_zone": true,
		"priority": true, "load_balancing_weight": true, "endpoint": true,
	},
	"envoy.config.endpoint.v3.LbEndpoint": {
		"address": true, "hostname": true, "health_status": true,
		"weight": true, "load_balancing_weight": true, "metadata": true,
	},
	"envoy.extensions.transport_sockets.tls.v3.Secret": {
		"name": true, "tls_certificate": true, "validation_context": true,
		"session_ticket_keys": true, "generic_secret": true,
	},
	"envoy.config.core.v3.Address": {
		"ip": true, "port": true, "named_port": true, "protocol": true,
		"ipv4_compat": true, "resolver_name": true, "pipe": true, "envoy_internal": true,
	},
	"envoy.config.core.v3.CidrRange": {
		"address_prefix": true, "prefix_len": true,
	},
	"envoy.config.core.v3.DataSource": {
		"filename": true, "inline_string": true, "inline_bytes": true,
		"environment_variable": true, "watched_directory": true,
	},
	"envoy.config.core.v3.HeaderValueOption": {
		"value": true, "append_action": true, "append": true, "keep_empty_value": true,
	},
	"envoy.config.core.v3.Locality": {
		"region": true, "zone": true, "sub_zone": true,
	},
}

func isReservedTier1Key(msgFullName protoreflect.FullName, fieldName string) bool {
	if fieldName == "raw" || fieldName == "unknown_fields" {
		return true
	}
	if m, ok := reservedTier1Keys[msgFullName]; ok {
		return m[fieldName]
	}
	return false
}

// collectResidualEntries lifts all unconsumed populated fields in sorted proto
// snake_case order without mutating a Passthrough struct (useful for flattened
// inner submessages whose non-overlapping residuals merge into a parent block).
func (ft *fieldTracker) collectResidualEntries(lctx *liftContext, protoPath string) []ir.FieldEntry {
	return ft.collectResidualEntriesMode(lctx, protoPath, false)
}

func (ft *fieldTracker) collectResidualEntriesMode(lctx *liftContext, protoPath string, inRaw bool) []ir.FieldEntry {
	var residual []protoreflect.FieldDescriptor
	ft.msg.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if !ft.consumed[fd.Number()] {
			residual = append(residual, fd)
		}
		return true
	})
	if len(residual) == 0 {
		return nil
	}
	sort.Slice(residual, func(i, j int) bool {
		return string(residual[i].Name()) < string(residual[j].Name())
	})
	entries := make([]ir.FieldEntry, 0, len(residual))
	for _, fd := range residual {
		childPath := joinProtoPath(protoPath, string(fd.Name()))
		val := ft.msg.Get(fd)
		irVal := lctx.liftFieldValue(fd, val, childPath, inRaw)
		entries = append(entries, ir.FieldEntry{
			Name:  string(fd.Name()),
			Value: irVal,
		})
	}
	return entries
}

// finalize accounts for EVERY populated protobuf field not consumed by Tier-1
// sugar: known fields whose names do not collide with Tier-1 keywords are lifted
// directly as schema-native Tier-2 fields (pt.ExtraFields), colliding field names
// fall back to pt.RawFields (`raw {}`), and wire-level unknown fields are
// preserved in pt.UnknownFields.
func (ft *fieldTracker) finalize(lctx *liftContext, pt *ir.Passthrough, protoPath string) {
	mdName := ft.msg.Descriptor().FullName()
	var residual []protoreflect.FieldDescriptor
	ft.msg.Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if !ft.consumed[fd.Number()] {
			residual = append(residual, fd)
		}
		return true
	})
	if len(residual) > 0 {
		sort.Slice(residual, func(i, j int) bool {
			return string(residual[i].Name()) < string(residual[j].Name())
		})
		rawWasEmpty := len(pt.RawFields) == 0
		addedRaw := false
		for _, fd := range residual {
			fname := string(fd.Name())
			childPath := joinProtoPath(protoPath, fname)
			val := ft.msg.Get(fd)
			if isReservedTier1Key(mdName, fname) {
				irVal := lctx.liftFieldValue(fd, val, childPath, true)
				pt.RawFields = append(pt.RawFields, ir.FieldEntry{Name: fname, Value: irVal})
				addedRaw = true
			} else {
				irVal := lctx.liftFieldValue(fd, val, childPath, false)
				pt.ExtraFields = append(pt.ExtraFields, ir.FieldEntry{Name: fname, Value: irVal})
				lctx.stats.Tier2Nodes++
			}
		}
		if len(pt.ExtraFields) > 0 {
			sortFieldEntries(pt.ExtraFields)
		}
		if addedRaw {
			sortFieldEntries(pt.RawFields)
			if rawWasEmpty {
				lctx.stats.Tier3Nodes++
			}
		}
	}

	if raw := ft.msg.GetUnknown(); len(raw) > 0 {
		lctx.collectUnknownFields(raw, pt, protoPath)
	}
}

// appendNestedResidual attaches a non-overlapping inner submessage's residual
// fields (e.g., common_tls_context inside tls {}, endpoint inside endpoint {})
// onto an enclosing Tier-1 Passthrough, routing to ExtraFields unless fieldName
// collides with a reserved Tier-1 keyword on parentMsgName.
func appendNestedResidual(lctx *liftContext, pt *ir.Passthrough, parentMsgName protoreflect.FullName, fieldName string, entries []ir.FieldEntry) {
	if len(entries) == 0 {
		return
	}
	sortFieldEntries(entries)
	fe := ir.FieldEntry{
		Name:  fieldName,
		Value: &ir.ObjectValue{Entries: entries},
	}
	if isReservedTier1Key(parentMsgName, fieldName) {
		wasEmpty := len(pt.RawFields) == 0
		pt.RawFields = append(pt.RawFields, fe)
		sortFieldEntries(pt.RawFields)
		if wasEmpty {
			lctx.stats.Tier3Nodes++
		}
		return
	}
	pt.ExtraFields = append(pt.ExtraFields, fe)
	sortFieldEntries(pt.ExtraFields)
	lctx.stats.Tier2Nodes++
}

func sortFieldEntries(entries []ir.FieldEntry) {
	if len(entries) <= 1 {
		return
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})
}

// parseUnknownFields decodes raw protobuf unknown field wire bytes sequentially
// via protowire.ConsumeTag + protowire.ConsumeFieldValue, storing exact raw
// post-tag wire-value bytes in ir.UnknownField.Data across all 5 valid wire types
// (Varint=0, Fixed64=1, Bytes=2 including its length prefix, StartGroup..EndGroup=3
// including the closing EndGroup tag, Fixed32=5) per SPEC.md §4.3.
func parseUnknownFields(raw []byte) ([]ir.UnknownField, error) {
	var out []ir.UnknownField
	for len(raw) > 0 {
		num, typ, tagLen := protowire.ConsumeTag(raw)
		if tagLen < 0 {
			return nil, protowire.ParseError(tagLen)
		}
		valStart := raw[tagLen:]
		valLen := protowire.ConsumeFieldValue(num, typ, valStart)
		if valLen < 0 {
			return nil, protowire.ParseError(valLen)
		}
		data := make([]byte, valLen)
		copy(data, valStart[:valLen])
		out = append(out, ir.UnknownField{
			Number:   int32(num),
			WireType: int32(typ),
			Data:     data,
		})
		raw = valStart[valLen:]
	}
	return out, nil
}

// --- Canonical ProtoPath helpers (mirroring internal/schema/wire.go) ---

func joinProtoPath(prefix, field string) string {
	if prefix == "" {
		return field
	}
	return prefix + "." + field
}

func joinIndexPath(prefix, field string, idx int) string {
	return fmt.Sprintf("%s[%d]", joinProtoPath(prefix, field), idx)
}

func joinMapPath(prefix, field string, keyKind protoreflect.Kind, rawKey string) string {
	base := joinProtoPath(prefix, field)
	switch keyKind {
	case protoreflect.StringKind:
		var buf bytes.Buffer
		buf.WriteString(base)
		buf.WriteByte('[')
		writeJSONString(&buf, rawKey)
		buf.WriteByte(']')
		return buf.String()
	default:
		return base + "[" + rawKey + "]"
	}
}

func writeJSONString(buf *bytes.Buffer, s string) {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b := tmp.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	buf.Write(b)
}

func extractFullNameFromURL(nameOrURL string) string {
	s := strings.TrimSpace(nameOrURL)
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	return strings.TrimPrefix(s, ".")
}

const defaultTypeURLPrefix = "type.googleapis.com/"

// formatTypedLabel returns the canonical label for a Tier-2 typed block:
// bare full protobuf name when using the default "type.googleapis.com/" prefix,
// or the full custom-domain URL verbatim when using a non-default prefix.
func formatTypedLabel(typeURL string, fullName string) string {
	if typeURL == "" {
		return fullName
	}
	if strings.HasPrefix(typeURL, defaultTypeURLPrefix) {
		return strings.TrimPrefix(typeURL, defaultTypeURLPrefix)
	}
	if strings.Contains(typeURL, "/") {
		return typeURL
	}
	return strings.TrimPrefix(typeURL, ".")
}

// preserveRawTypeURL preserves a custom non-default domain prefix verbatim, or
// ensures the canonical "type.googleapis.com/<full_name>" form for Tier-3 any/any_raw.
func preserveRawTypeURL(typeURL string, reg *schema.SchemaRegistry) string {
	s := strings.TrimSpace(typeURL)
	if strings.Contains(s, "/") {
		return s
	}
	if reg != nil {
		return reg.NormalizeTypeURL(s)
	}
	return defaultTypeURLPrefix + strings.TrimPrefix(s, ".")
}
