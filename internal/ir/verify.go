package ir

import (
	"fmt"

	"github.com/envoy-little-lang/ell/internal/diag"
)

const (
	codeInvalidDuration = "E2020"
	codeInvalidIR       = "E2022"

	maxProtoFieldNumber      int32 = (1 << 29) - 1 // 536870911
	firstReservedFieldNumber int32 = 19000
	lastReservedFieldNumber  int32 = 19999
	wireTypeVarint           int32 = 0
	wireTypeFixed64          int32 = 1
	wireTypeBytes            int32 = 2
	wireTypeStartGroup       int32 = 3
	wireTypeFixed32          int32 = 5
)

// ValidateFieldNumber checks whether num is a valid non-reserved protobuf field number.
func ValidateFieldNumber(num int32) error {
	if num < 1 || num > maxProtoFieldNumber || (num >= firstReservedFieldNumber && num <= lastReservedFieldNumber) {
		return fmt.Errorf("UnknownField.Number (%d) is outside valid protobuf field number range", num)
	}
	return nil
}

// ValidateWireType checks whether wireType is a valid protobuf wire type (0, 1, 2, 3, or 5).
func ValidateWireType(wireType int32) error {
	switch wireType {
	case wireTypeVarint, wireTypeFixed64, wireTypeBytes, wireTypeStartGroup, wireTypeFixed32:
		return nil
	default:
		return fmt.Errorf("UnknownField.WireType (%d) is not a valid protobuf wire type (expected 0, 1, 2, 3, or 5)", wireType)
	}
}

// ValidateHeader checks field number, wire type, and wire-type byte-length invariants on uf.
func (uf UnknownField) ValidateHeader() error {
	if err := ValidateFieldNumber(uf.Number); err != nil {
		return err
	}
	switch uf.WireType {
	case wireTypeVarint, wireTypeBytes, wireTypeStartGroup:
		if len(uf.Data) == 0 {
			return fmt.Errorf("UnknownField.Data must not be empty for wire_type %d", uf.WireType)
		}
	case wireTypeFixed64:
		if len(uf.Data) != 8 {
			return fmt.Errorf("UnknownField.Data must be exactly 8 bytes for wire_type 1 (fixed64), got %d", len(uf.Data))
		}
	case wireTypeFixed32:
		if len(uf.Data) != 4 {
			return fmt.Errorf("UnknownField.Data must be exactly 4 bytes for wire_type 5 (fixed32), got %d", len(uf.Data))
		}
	default:
		return ValidateWireType(uf.WireType)
	}
	return nil
}

func spanOr(primary, fallback diag.Span) diag.Span {
	if !primary.IsZero() {
		return primary
	}
	return fallback
}

func countTrue(conds ...bool) int {
	n := 0
	for _, c := range conds {
		if c {
			n++
		}
	}
	return n
}

func verifySlice[T any](v *verifier, items []*T, parentSpan diag.Span, basePath, typeName string, fn func(*T, string)) {
	for i, item := range items {
		elemPath := fmt.Sprintf("%s[%d]", basePath, i)
		if item == nil {
			v.err(codeInvalidIR, parentSpan, elemPath, "%s must not be nil", typeName)
			continue
		}
		fn(item, elemPath)
	}
}

// VerifyIR validates structural invariants across an entire IRDocument tree
// (E2020 for invalid DurationValue range/sign, E2022 for structural IR violations).
func VerifyIR(doc *IRDocument) []diag.Diagnostic {
	var v verifier
	if doc == nil {
		v.err(codeInvalidIR, diag.Span{}, "", "IRDocument must not be nil")
		return v.diags
	}
	if doc.Bootstrap != nil {
		v.verifyBootstrap(doc.Bootstrap, "bootstrap")
	}
	verifySlice(&v, doc.Resources, doc.Span, "resources", "ResourceNode", v.verifyResource)
	diag.Sort(v.diags)
	return v.diags
}

type verifier struct {
	diags []diag.Diagnostic
}

func (v *verifier) err(code string, span diag.Span, path, format string, args ...any) {
	v.diags = append(v.diags, diag.Diagnostic{
		Code:      code,
		Severity:  diag.SeverityError,
		Message:   fmt.Sprintf(format, args...),
		Span:      span,
		ProtoPath: path,
	})
}

func (v *verifier) verifyDuration(d *DurationValue, fallbackSpan diag.Span, path string) {
	if d == nil {
		return
	}
	if err := d.Validate(); err != nil {
		v.err(codeInvalidDuration, spanOr(d.Span, fallbackSpan), path, "%s", err.Error())
	}
}

func (v *verifier) verifyPassthrough(pt Passthrough, span diag.Span, path string) {
	for i, fe := range pt.ExtraFields {
		v.verifyFieldEntry(fe, span, fmt.Sprintf("%s.extra[%d]", path, i))
	}
	for i, fe := range pt.RawFields {
		v.verifyFieldEntry(fe, span, fmt.Sprintf("%s.raw[%d]", path, i))
	}
	for i, uf := range pt.UnknownFields {
		v.verifyUnknownField(uf, span, fmt.Sprintf("%s.unknown_fields[%d]", path, i))
	}
}

func (v *verifier) verifyUnknownField(uf UnknownField, span diag.Span, path string) {
	if err := uf.ValidateHeader(); err != nil {
		v.err(codeInvalidIR, span, path, "%s", err.Error())
	}
}

func (v *verifier) verifyFieldEntry(fe FieldEntry, fallbackSpan diag.Span, path string) {
	span := spanOr(fe.Span, fallbackSpan)
	if fe.Name == "" {
		v.err(codeInvalidIR, span, path, "FieldEntry.Name must not be empty")
	}
	if fe.Value == nil {
		v.err(codeInvalidIR, span, path, "FieldEntry %q Value must not be nil", fe.Name)
		return
	}
	v.verifyValue(fe.Value, span, path)
}

func (v *verifier) verifyValue(val Value, fallbackSpan diag.Span, path string) {
	if val == nil {
		v.err(codeInvalidIR, fallbackSpan, path, "Value must not be nil")
		return
	}
	switch x := val.(type) {
	case *StringValue, *IntValue, *UintValue, *FloatValue, *BoolValue, *NullValue, *ByteSizeValue:
		if isTypedNilValue(val) {
			v.err(codeInvalidIR, fallbackSpan, path, "Value holds typed nil pointer %T", val)
		}
	case *EnumValue:
		if x == nil {
			v.err(codeInvalidIR, fallbackSpan, path, "EnumValue must not be nil")
			return
		}
		if !x.IsExplicitNumber && x.Name == "" {
			v.err(codeInvalidIR, spanOr(x.Span, fallbackSpan), path, "EnumValue must set Name when IsExplicitNumber is false")
		}
	case *DurationValue:
		if x == nil {
			v.err(codeInvalidIR, fallbackSpan, path, "DurationValue must not be nil")
			return
		}
		v.verifyDuration(x, fallbackSpan, path)
	case *DataSourceValue:
		if x == nil {
			v.err(codeInvalidIR, fallbackSpan, path, "DataSourceValue must not be nil")
			return
		}
		if x.Source == nil {
			v.err(codeInvalidIR, spanOr(x.Span, fallbackSpan), path, "DataSourceValue.Source must not be nil")
			return
		}
		v.verifyDataSource(x.Source, path)
	case *SDSRefValue:
		if x == nil {
			v.err(codeInvalidIR, fallbackSpan, path, "SDSRefValue must not be nil")
			return
		}
		if x.SDSConfig != nil {
			v.verifyTypedMessage(x.SDSConfig, path+".sds_config")
		}
	case *ListValue:
		if x == nil {
			v.err(codeInvalidIR, fallbackSpan, path, "ListValue must not be nil")
			return
		}
		span := spanOr(x.Span, fallbackSpan)
		for i, elem := range x.Elements {
			v.verifyValue(elem, span, fmt.Sprintf("%s[%d]", path, i))
		}
	case *ObjectValue:
		if x == nil {
			v.err(codeInvalidIR, fallbackSpan, path, "ObjectValue must not be nil")
			return
		}
		span := spanOr(x.Span, fallbackSpan)
		for i, entry := range x.Entries {
			v.verifyFieldEntry(entry, span, fmt.Sprintf("%s.%s", path, entryOrIdx(entry.Name, i)))
		}
	case *TypedMessageValue:
		if x == nil {
			v.err(codeInvalidIR, fallbackSpan, path, "TypedMessageValue must not be nil")
			return
		}
		if x.Message == nil {
			v.err(codeInvalidIR, spanOr(x.Span, fallbackSpan), path, "TypedMessageValue.Message must not be nil")
			return
		}
		v.verifyTypedMessage(x.Message, path)
	case *RawExtensionValue:
		if x == nil {
			v.err(codeInvalidIR, fallbackSpan, path, "RawExtensionValue must not be nil")
			return
		}
		if x.Extension == nil {
			v.err(codeInvalidIR, spanOr(x.Span, fallbackSpan), path, "RawExtensionValue.Extension must not be nil")
			return
		}
		v.verifyRawExtension(x.Extension, path)
	default:
		v.err(codeInvalidIR, fallbackSpan, path, "unsupported Value concrete type %T", val)
	}
}

func isTypedNilValue(val Value) bool {
	switch x := val.(type) {
	case *StringValue:
		return x == nil
	case *IntValue:
		return x == nil
	case *UintValue:
		return x == nil
	case *FloatValue:
		return x == nil
	case *BoolValue:
		return x == nil
	case *NullValue:
		return x == nil
	case *ByteSizeValue:
		return x == nil
	default:
		return false
	}
}

func entryOrIdx(name string, idx int) string {
	if name != "" {
		return name
	}
	return fmt.Sprintf("[%d]", idx)
}

func (v *verifier) verifyTypedMessage(tm *TypedMessage, path string) {
	if tm == nil {
		return
	}
	if tm.TypeURL == "" {
		v.err(codeInvalidIR, tm.Span, path, "TypedMessage.TypeURL must not be empty")
	}
	for i, fe := range tm.Fields {
		v.verifyFieldEntry(fe, tm.Span, fmt.Sprintf("%s.%s", path, entryOrIdx(fe.Name, i)))
	}
	v.verifyPassthrough(tm.Passthrough, tm.Span, path)
}

func (v *verifier) verifyRawExtension(ext *RawExtension, path string) {
	if ext == nil {
		return
	}
	if ext.TypeURL == "" {
		v.err(codeInvalidIR, ext.Span, path, "RawExtension.TypeURL must not be empty")
	}
	switch ext.Encoding {
	case EncodingJSON:
		if len(ext.RawBytes) > 0 {
			v.err(codeInvalidIR, ext.Span, path, "RawExtension with EncodingJSON must not populate RawBytes")
		}
		for i, fe := range ext.JSONFields {
			v.verifyFieldEntry(fe, ext.Span, fmt.Sprintf("%s.%s", path, entryOrIdx(fe.Name, i)))
		}
	case EncodingWireBytes:
		if len(ext.JSONFields) > 0 {
			v.err(codeInvalidIR, ext.Span, path, "RawExtension with EncodingWireBytes must not populate JSONFields")
		}
	default:
		v.err(codeInvalidIR, ext.Span, path, "RawExtension.Encoding (%d) is invalid (expected EncodingJSON or EncodingWireBytes)", ext.Encoding)
	}
}

func (v *verifier) verifyNamedExtension(ne *NamedExtension, path string) {
	if ne.Typed != nil && ne.Raw != nil {
		v.err(codeInvalidIR, ne.Span, path, "NamedExtension %q cannot populate both Typed and Raw", ne.Key)
	}
	if ne.Typed == nil && ne.Raw == nil {
		v.err(codeInvalidIR, ne.Span, path, "NamedExtension %q must populate either Typed or Raw", ne.Key)
	}
	if ne.Typed != nil {
		v.verifyTypedMessage(ne.Typed, path+".typed")
	}
	if ne.Raw != nil {
		v.verifyRawExtension(ne.Raw, path+".raw")
	}
}

func (v *verifier) verifyResource(res *ResourceNode, path string) {
	switch res.Kind {
	case KindListener:
		spec, ok := res.Spec.(*ListenerSpec)
		if !ok || spec == nil {
			v.err(codeInvalidIR, res.Span, path, "ResourceNode with Kind %q requires non-nil *ListenerSpec, got %T", res.Kind, res.Spec)
		} else {
			v.verifyListener(spec, path)
		}
	case KindRouteConfig:
		spec, ok := res.Spec.(*RouteConfigSpec)
		if !ok || spec == nil {
			v.err(codeInvalidIR, res.Span, path, "ResourceNode with Kind %q requires non-nil *RouteConfigSpec, got %T", res.Kind, res.Spec)
		} else {
			v.verifyRouteConfig(spec, path)
		}
	case KindCluster:
		spec, ok := res.Spec.(*ClusterSpec)
		if !ok || spec == nil {
			v.err(codeInvalidIR, res.Span, path, "ResourceNode with Kind %q requires non-nil *ClusterSpec, got %T", res.Kind, res.Spec)
		} else {
			v.verifyCluster(spec, path)
		}
	case KindEndpoints:
		spec, ok := res.Spec.(*EndpointsSpec)
		if !ok || spec == nil {
			v.err(codeInvalidIR, res.Span, path, "ResourceNode with Kind %q requires non-nil *EndpointsSpec, got %T", res.Kind, res.Spec)
		} else {
			v.verifyEndpoints(spec, path)
		}
	case KindSecret:
		spec, ok := res.Spec.(*SecretSpec)
		if !ok || spec == nil {
			v.err(codeInvalidIR, res.Span, path, "ResourceNode with Kind %q requires non-nil *SecretSpec, got %T", res.Kind, res.Spec)
		} else {
			v.verifySecret(spec, path)
		}
	case KindTypedResource:
		spec, ok := res.Spec.(*TypedMessage)
		if !ok || spec == nil {
			v.err(codeInvalidIR, res.Span, path, "ResourceNode with Kind %q requires non-nil *TypedMessage, got %T", res.Kind, res.Spec)
		} else {
			v.verifyTypedMessage(spec, path)
		}
	default:
		v.err(codeInvalidIR, res.Span, path, "unknown ResourceNode.Kind %q", res.Kind)
	}
	v.verifyPassthrough(res.Passthrough, res.Span, path)
}

func (v *verifier) verifyBootstrap(b *BootstrapNode, path string) {
	if b.Node != nil {
		v.verifyNode(b.Node, path+".node")
	}
	if b.Admin != nil {
		v.verifyAdmin(b.Admin, path+".admin")
	}
	if b.DynamicResources != nil {
		v.verifyDynamicResources(b.DynamicResources, path+".dynamic_resources")
	}
	if b.LayeredRuntime != nil {
		v.verifyTypedMessage(b.LayeredRuntime, path+".layered_runtime")
	}
	verifySlice(v, b.StatsSinks, b.Span, path+".stats_sinks", "GenericExtensionSpec", v.verifyGenericExtension)
	verifySlice(v, b.BootstrapExtensions, b.Span, path+".bootstrap_extensions", "GenericExtensionSpec", v.verifyGenericExtension)
	if b.OverloadManager != nil {
		v.verifyTypedMessage(b.OverloadManager, path+".overload_manager")
	}
	v.verifyPassthrough(b.Passthrough, b.Span, path)
}

func (v *verifier) verifyNode(n *NodeSpec, path string) {
	if n.Locality != nil {
		v.verifyPassthrough(n.Locality.Passthrough, n.Locality.Span, path+".locality")
	}
	if n.Metadata != nil {
		v.verifyValue(n.Metadata, n.Span, path+".metadata")
	}
	v.verifyPassthrough(n.Passthrough, n.Span, path)
}

func (v *verifier) verifyAdmin(a *AdminSpec, path string) {
	if a.Address != nil {
		v.verifyAddress(a.Address, path+".address")
	}
	verifySlice(v, a.AccessLogs, a.Span, path+".access_log", "AccessLogSpec", v.verifyAccessLog)
	v.verifyPassthrough(a.Passthrough, a.Span, path)
}

func (v *verifier) verifyDynamicResources(dr *DynamicResourcesSpec, path string) {
	if dr.LDSConfig != nil {
		v.verifyTypedMessage(dr.LDSConfig, path+".lds_config")
	}
	if dr.CDSConfig != nil {
		v.verifyTypedMessage(dr.CDSConfig, path+".cds_config")
	}
	if dr.ADSConfig != nil {
		v.verifyTypedMessage(dr.ADSConfig, path+".ads_config")
	}
	v.verifyPassthrough(dr.Passthrough, dr.Span, path)
}

func (v *verifier) verifyGenericExtension(ge *GenericExtensionSpec, path string) {
	if ge.Typed != nil && ge.Raw != nil {
		v.err(codeInvalidIR, ge.Span, path, "GenericExtensionSpec %q cannot populate both Typed and Raw", ge.Name)
	}
	if ge.Typed != nil {
		v.verifyTypedMessage(ge.Typed, path+".typed")
	}
	if ge.Raw != nil {
		v.verifyRawExtension(ge.Raw, path+".raw")
	}
	v.verifyPassthrough(ge.Passthrough, ge.Span, path)
}

func (v *verifier) verifyDataSource(ds *DataSource, path string) {
	if ds == nil {
		return
	}
	switch ds.Kind {
	case DataSourceUnset:
		if ds.Value != "" || len(ds.Bytes) > 0 {
			v.err(codeInvalidIR, ds.Span, path, "DataSource with Kind DataSourceUnset must not set Value or Bytes")
		}
	case DataSourceFilename, DataSourceInlineString, DataSourceEnvironmentVariable:
		if len(ds.Bytes) > 0 {
			v.err(codeInvalidIR, ds.Span, path, "DataSource with Kind %d must not set Bytes", ds.Kind)
		}
	case DataSourceInlineBytes:
		if ds.Value != "" {
			v.err(codeInvalidIR, ds.Span, path, "DataSource with Kind DataSourceInlineBytes must not set Value")
		}
	default:
		v.err(codeInvalidIR, ds.Span, path, "DataSource.Kind (%d) is invalid", ds.Kind)
	}
	if ds.WatchedDirectory != nil {
		v.verifyTypedMessage(ds.WatchedDirectory, path+".watched_directory")
	}
	v.verifyPassthrough(ds.Passthrough, ds.Span, path)
}

func (v *verifier) verifyAddress(a *AddressSpec, path string) {
	if a == nil {
		return
	}
	switch a.Kind {
	case AddressUnset, AddressPipe, AddressEnvoyInternal:
	case AddressSocket:
		if a.HasPort && a.NamedPort != "" {
			v.err(codeInvalidIR, a.Span, path, "AddressSpec cannot set both Port (HasPort=true) and NamedPort")
		}
	default:
		v.err(codeInvalidIR, a.Span, path, "AddressSpec.Kind (%d) is invalid", a.Kind)
	}
	v.verifyPassthrough(a.Passthrough, a.Span, path)
}

func (v *verifier) verifyHeaderMutations(hm *HeaderMutationsSpec, path string) {
	if hm == nil {
		return
	}
	verifySlice(v, hm.Options, hm.Span, path+".options", "HeaderValueOptionSpec", func(opt *HeaderValueOptionSpec, p string) {
		v.verifyPassthrough(opt.Passthrough, opt.Span, p)
	})
	v.verifyPassthrough(hm.Passthrough, hm.Span, path)
}

func (v *verifier) verifyListener(l *ListenerSpec, path string) {
	if l.Address != nil {
		v.verifyAddress(l.Address, path+".address")
	}
	verifySlice(v, l.AdditionalAddresses, l.Span, path+".additional_addresses", "AddressSpec", v.verifyAddress)
	if l.InternalListener != nil {
		v.verifyPassthrough(l.InternalListener.Passthrough, l.InternalListener.Span, path+".internal_listener")
	}
	v.verifyDuration(l.ListenerFiltersTimeout, l.Span, path+".listener_filters_timeout")
	verifySlice(v, l.AccessLogs, l.Span, path+".access_log", "AccessLogSpec", v.verifyAccessLog)
	verifySlice(v, l.ListenerFilters, l.Span, path+".listener_filters", "ListenerFilterSpec", v.verifyListenerFilter)
	verifySlice(v, l.FilterChains, l.Span, path+".filter_chains", "FilterChainSpec", v.verifyFilterChain)
	if l.DefaultFilterChain != nil {
		v.verifyFilterChain(l.DefaultFilterChain, path+".default_filter_chain")
	}
	v.verifyPassthrough(l.Passthrough, l.Span, path)
}

func (v *verifier) verifyListenerFilter(lf *ListenerFilterSpec, path string) {
	if countTrue(lf.HasEmptyConfig, lf.Typed != nil, lf.Raw != nil) > 1 {
		v.err(codeInvalidIR, lf.Span, path, "ListenerFilterSpec can set at most one of HasEmptyConfig, Typed, Raw")
	}
	if lf.Typed != nil {
		v.verifyTypedMessage(lf.Typed, path+".typed")
	}
	if lf.Raw != nil {
		v.verifyRawExtension(lf.Raw, path+".raw")
	}
	if lf.FilterDisabled != nil {
		v.verifyTypedMessage(lf.FilterDisabled, path+".filter_disabled")
	}
	v.verifyPassthrough(lf.Passthrough, lf.Span, path)
}

func (v *verifier) verifyFilterChain(fc *FilterChainSpec, path string) {
	if fc.Match != nil {
		v.verifyFilterChainMatch(fc.Match, path+".filter_chain_match")
	}
	if fc.TransportSocket != nil {
		v.verifyTransportSocket(fc.TransportSocket, path+".transport_socket")
	}
	verifySlice(v, fc.Filters, fc.Span, path+".filters", "NetworkFilterSpec", v.verifyNetworkFilter)
	v.verifyPassthrough(fc.Passthrough, fc.Span, path)
}

func (v *verifier) verifyFilterChainMatch(m *FilterChainMatchSpec, path string) {
	verifyCidr := func(cr *CidrRangeSpec, p string) { v.verifyPassthrough(cr.Passthrough, cr.Span, p) }
	verifySlice(v, m.PrefixRanges, m.Span, path+".prefix_ranges", "CidrRangeSpec", verifyCidr)
	verifySlice(v, m.SourcePrefixRanges, m.Span, path+".source_prefix_ranges", "CidrRangeSpec", verifyCidr)
	v.verifyPassthrough(m.Passthrough, m.Span, path)
}

func (v *verifier) verifyTransportSocket(ts *TransportSocketSpec, path string) {
	if countTrue(ts.TLS != nil, ts.Typed != nil, ts.Raw != nil) > 1 {
		v.err(codeInvalidIR, ts.Span, path, "TransportSocketSpec can set at most one of TLS, Typed, Raw")
	}
	if ts.TLS != nil {
		v.verifyTlsContext(ts.TLS, path+".tls")
	}
	if ts.Typed != nil {
		v.verifyTypedMessage(ts.Typed, path+".typed")
	}
	if ts.Raw != nil {
		v.verifyRawExtension(ts.Raw, path+".raw")
	}
	v.verifyPassthrough(ts.Passthrough, ts.Span, path)
}

func (v *verifier) verifyTlsContext(tc *TlsContextSpec, path string) {
	verifySlice(v, tc.Certificates, tc.Span, path+".certificates", "TlsCertificateSpec", v.verifyTlsCertificate)
	verifySlice(v, tc.CertificateSDS, tc.Span, path+".certificate_sds", "SDSRefValue", func(ref *SDSRefValue, p string) {
		v.verifyValue(ref, tc.Span, p)
	})
	if countTrue(tc.Validation != nil, tc.ValidationSDS != nil, tc.CombinedValidation != nil) > 1 {
		v.err(codeInvalidIR, tc.Span, path, "TlsContextSpec can populate at most one of Validation, ValidationSDS, CombinedValidation")
	}
	if tc.Validation != nil {
		v.verifyValidationContext(tc.Validation, path+".validation")
	}
	if tc.ValidationSDS != nil {
		v.verifyValue(tc.ValidationSDS, tc.Span, path+".validation_sds")
	}
	if tc.CombinedValidation != nil {
		cvc := tc.CombinedValidation
		if cvc.DefaultValidation != nil {
			v.verifyValidationContext(cvc.DefaultValidation, path+".combined_validation_context.default_validation_context")
		}
		if cvc.ValidationSDS != nil {
			v.verifyValue(cvc.ValidationSDS, cvc.Span, path+".combined_validation_context.validation_context_sds_secret_config")
		}
		v.verifyPassthrough(cvc.Passthrough, cvc.Span, path+".combined_validation_context")
	}
	v.verifyPassthrough(tc.Passthrough, tc.Span, path)
}

func (v *verifier) verifyTlsCertificate(c *TlsCertificateSpec, path string) {
	v.verifyDataSource(c.Chain, path+".chain")
	v.verifyDataSource(c.PrivateKey, path+".private_key")
	v.verifyDataSource(c.Password, path+".password")
	v.verifyDataSource(c.OCSPStaple, path+".ocsp_staple")
	if c.WatchedDirectory != nil {
		v.verifyTypedMessage(c.WatchedDirectory, path+".watched_directory")
	}
	v.verifyPassthrough(c.Passthrough, c.Span, path)
}

func (v *verifier) verifyValidationContext(vc *ValidationContextSpec, path string) {
	v.verifyDataSource(vc.TrustedCA, path+".trusted_ca")
	v.verifyDataSource(vc.CRL, path+".crl")
	verifySlice(v, vc.MatchTypedSubjectAltNames, vc.Span, path+".match_typed_subject_alt_names", "TypedMessage", v.verifyTypedMessage)
	if vc.WatchedDirectory != nil {
		v.verifyTypedMessage(vc.WatchedDirectory, path+".watched_directory")
	}
	v.verifyPassthrough(vc.Passthrough, vc.Span, path)
}

func (v *verifier) verifyNetworkFilter(nf *NetworkFilterSpec, path string) {
	switch nf.Kind {
	case NetworkFilterHCM:
		if nf.HCM == nil {
			v.err(codeInvalidIR, nf.Span, path, "NetworkFilterSpec with Kind NetworkFilterHCM requires non-nil HCM")
		}
		if nf.TcpProxy != nil || nf.Typed != nil || nf.Raw != nil {
			v.err(codeInvalidIR, nf.Span, path, "NetworkFilterSpec with Kind NetworkFilterHCM must not populate TcpProxy, Typed, or Raw")
		}
	case NetworkFilterTcpProxy:
		if nf.TcpProxy == nil {
			v.err(codeInvalidIR, nf.Span, path, "NetworkFilterSpec with Kind NetworkFilterTcpProxy requires non-nil TcpProxy")
		}
		if nf.HCM != nil || nf.Typed != nil || nf.Raw != nil {
			v.err(codeInvalidIR, nf.Span, path, "NetworkFilterSpec with Kind NetworkFilterTcpProxy must not populate HCM, Typed, or Raw")
		}
	case NetworkFilterGeneric:
		if nf.HCM != nil || nf.TcpProxy != nil {
			v.err(codeInvalidIR, nf.Span, path, "NetworkFilterSpec with Kind NetworkFilterGeneric must not populate HCM or TcpProxy")
		}
		if nf.Typed != nil && nf.Raw != nil {
			v.err(codeInvalidIR, nf.Span, path, "NetworkFilterSpec with Kind NetworkFilterGeneric cannot populate both Typed and Raw")
		}
	default:
		v.err(codeInvalidIR, nf.Span, path, "NetworkFilterSpec.Kind (%d) is invalid", nf.Kind)
	}
	if nf.HCM != nil {
		v.verifyHCM(nf.HCM, path+".http_connection_manager")
	}
	if nf.TcpProxy != nil {
		v.verifyTcpProxy(nf.TcpProxy, path+".tcp_proxy")
	}
	if nf.Typed != nil {
		v.verifyTypedMessage(nf.Typed, path+".typed")
	}
	if nf.Raw != nil {
		v.verifyRawExtension(nf.Raw, path+".raw")
	}
	v.verifyPassthrough(nf.Passthrough, nf.Span, path)
}

func (v *verifier) verifyHCM(hcm *HttpConnectionManagerSpec, path string) {
	if hcm.RouteConfig != nil && hcm.RDS != nil {
		v.err(codeInvalidIR, hcm.Span, path, "HttpConnectionManagerSpec cannot populate both RouteConfig and RDS")
	}
	if hcm.RouteConfig != nil {
		v.verifyRouteConfig(hcm.RouteConfig, path+".route_config")
	}
	if hcm.RDS != nil {
		if hcm.RDS.ConfigSource != nil {
			v.verifyTypedMessage(hcm.RDS.ConfigSource, path+".rds.config_source")
		}
		v.verifyPassthrough(hcm.RDS.Passthrough, hcm.RDS.Span, path+".rds")
	}
	verifySlice(v, hcm.AccessLogs, hcm.Span, path+".access_log", "AccessLogSpec", v.verifyAccessLog)
	verifySlice(v, hcm.HttpFilters, hcm.Span, path+".http_filters", "HttpFilterSpec", v.verifyHttpFilter)
	v.verifyDuration(hcm.StreamIdleTimeout, hcm.Span, path+".stream_idle_timeout")
	v.verifyDuration(hcm.RequestTimeout, hcm.Span, path+".request_timeout")
	v.verifyDuration(hcm.RequestHeadersTimeout, hcm.Span, path+".request_headers_timeout")
	v.verifyDuration(hcm.DrainTimeout, hcm.Span, path+".drain_timeout")
	v.verifyDuration(hcm.DelayedCloseTimeout, hcm.Span, path+".delayed_close_timeout")
	verifySlice(v, hcm.UpgradeConfigs, hcm.Span, path+".upgrade_configs", "UpgradeConfigSpec", func(uc *UpgradeConfigSpec, p string) {
		verifySlice(v, uc.Filters, uc.Span, p+".filters", "HttpFilterSpec", v.verifyHttpFilter)
		v.verifyPassthrough(uc.Passthrough, uc.Span, p)
	})
	if hcm.CommonHttpProtocolOptions != nil {
		v.verifyTypedMessage(hcm.CommonHttpProtocolOptions, path+".common_http_protocol_options")
	}
	if hcm.Http2 != nil {
		v.verifyPassthrough(hcm.Http2.Passthrough, hcm.Http2.Span, path+".http2_protocol_options")
	}
	if hcm.Tracing != nil {
		if hcm.Tracing.Provider != nil {
			v.verifyGenericExtension(hcm.Tracing.Provider, path+".tracing.provider")
		}
		v.verifyPassthrough(hcm.Tracing.Passthrough, hcm.Tracing.Span, path+".tracing")
	}
	v.verifyPassthrough(hcm.Passthrough, hcm.Span, path)
}

func (v *verifier) verifyAccessLog(al *AccessLogSpec, path string) {
	if al.Typed != nil && al.Raw != nil {
		v.err(codeInvalidIR, al.Span, path, "AccessLogSpec cannot populate both Typed and Raw")
	}
	if al.ShortName != "" && al.ShortName != "file" && al.Path != "" {
		v.err(codeInvalidIR, al.Span, path, "AccessLogSpec.Path is only valid when ShortName is \"file\", got %q", al.ShortName)
	}
	if al.LogFormat != nil {
		v.verifyTypedMessage(al.LogFormat, path+".log_format")
	}
	if al.Typed != nil {
		v.verifyTypedMessage(al.Typed, path+".typed")
	}
	if al.Raw != nil {
		v.verifyRawExtension(al.Raw, path+".raw")
	}
	if al.Filter != nil {
		v.verifyTypedMessage(al.Filter, path+".filter")
	}
	v.verifyPassthrough(al.Passthrough, al.Span, path)
}

func (v *verifier) verifyHttpFilter(hf *HttpFilterSpec, path string) {
	if countTrue(hf.HasEmptyConfig, hf.Typed != nil, hf.Raw != nil) > 1 {
		v.err(codeInvalidIR, hf.Span, path, "HttpFilterSpec can set at most one of HasEmptyConfig, Typed, Raw")
	}
	if hf.Typed != nil {
		v.verifyTypedMessage(hf.Typed, path+".typed")
	}
	if hf.Raw != nil {
		v.verifyRawExtension(hf.Raw, path+".raw")
	}
	v.verifyPassthrough(hf.Passthrough, hf.Span, path)
}

func (v *verifier) verifyTcpProxy(tp *TcpProxySpec, path string) {
	if tp.Cluster != "" && len(tp.WeightedClusters) > 0 {
		v.err(codeInvalidIR, tp.Span, path, "TcpProxySpec cannot populate both Cluster and WeightedClusters")
	}
	verifySlice(v, tp.WeightedClusters, tp.Span, path+".weighted_clusters", "WeightedClusterSpec", v.verifyWeightedCluster)
	v.verifyDuration(tp.IdleTimeout, tp.Span, path+".idle_timeout")
	verifySlice(v, tp.AccessLogs, tp.Span, path+".access_log", "AccessLogSpec", v.verifyAccessLog)
	if tp.TunnelingConfig != nil {
		v.verifyHeaderMutations(tp.TunnelingConfig.HeadersToAdd, path+".tunneling_config.headers_to_add")
		v.verifyPassthrough(tp.TunnelingConfig.Passthrough, tp.TunnelingConfig.Span, path+".tunneling_config")
	}
	v.verifyPassthrough(tp.Passthrough, tp.Span, path)
}

func (v *verifier) verifyRouteConfig(rc *RouteConfigSpec, path string) {
	verifySlice(v, rc.VirtualHosts, rc.Span, path+".virtual_hosts", "VirtualHostSpec", v.verifyVirtualHost)
	v.verifyHeaderMutations(rc.RequestHeaders, path+".request_headers")
	v.verifyHeaderMutations(rc.ResponseHeaders, path+".response_headers")
	v.verifyPassthrough(rc.Passthrough, rc.Span, path)
}

func (v *verifier) verifyVirtualHost(vh *VirtualHostSpec, path string) {
	verifySlice(v, vh.Routes, vh.Span, path+".routes", "RouteSpec", v.verifyRoute)
	v.verifyHeaderMutations(vh.RequestHeaders, path+".request_headers")
	v.verifyHeaderMutations(vh.ResponseHeaders, path+".response_headers")
	if vh.RetryPolicy != nil {
		v.verifyRetryPolicy(vh.RetryPolicy, path+".retry_policy")
	}
	verifySlice(v, vh.TypedPerFilterConfig, vh.Span, path+".typed_per_filter_config", "NamedExtension", v.verifyNamedExtension)
	v.verifyPassthrough(vh.Passthrough, vh.Span, path)
}

func (v *verifier) verifyRoute(r *RouteSpec, path string) {
	if r.Match != nil {
		v.verifyRouteMatch(r.Match, path+".match")
	}
	switch r.ActionKind {
	case RouteActionUnset:
		if r.Forward != nil || r.Redirect != nil || r.DirectResponse != nil {
			v.err(codeInvalidIR, r.Span, path, "RouteSpec with ActionKind RouteActionUnset must not populate Forward, Redirect, or DirectResponse")
		}
	case RouteActionForward:
		if r.Forward == nil {
			v.err(codeInvalidIR, r.Span, path, "RouteSpec with ActionKind RouteActionForward requires non-nil Forward")
		}
		if r.Redirect != nil || r.DirectResponse != nil {
			v.err(codeInvalidIR, r.Span, path, "RouteSpec with ActionKind RouteActionForward must not populate Redirect or DirectResponse")
		}
	case RouteActionRedirect:
		if r.Redirect == nil {
			v.err(codeInvalidIR, r.Span, path, "RouteSpec with ActionKind RouteActionRedirect requires non-nil Redirect")
		}
		if r.Forward != nil || r.DirectResponse != nil {
			v.err(codeInvalidIR, r.Span, path, "RouteSpec with ActionKind RouteActionRedirect must not populate Forward or DirectResponse")
		}
	case RouteActionDirectResponse:
		if r.DirectResponse == nil {
			v.err(codeInvalidIR, r.Span, path, "RouteSpec with ActionKind RouteActionDirectResponse requires non-nil DirectResponse")
		}
		if r.Forward != nil || r.Redirect != nil {
			v.err(codeInvalidIR, r.Span, path, "RouteSpec with ActionKind RouteActionDirectResponse must not populate Forward or Redirect")
		}
	default:
		v.err(codeInvalidIR, r.Span, path, "RouteSpec.ActionKind (%d) is invalid", r.ActionKind)
	}
	if r.Forward != nil {
		v.verifyForwardAction(r.Forward, path+".route")
	}
	if r.Redirect != nil {
		v.verifyPassthrough(r.Redirect.Passthrough, r.Redirect.Span, path+".redirect")
	}
	if r.DirectResponse != nil {
		v.verifyDataSource(r.DirectResponse.Body, path+".direct_response.body")
		v.verifyPassthrough(r.DirectResponse.Passthrough, r.DirectResponse.Span, path+".direct_response")
	}
	v.verifyHeaderMutations(r.RequestHeaders, path+".request_headers")
	v.verifyHeaderMutations(r.ResponseHeaders, path+".response_headers")
	verifySlice(v, r.TypedPerFilterConfig, r.Span, path+".typed_per_filter_config", "NamedExtension", v.verifyNamedExtension)
	if r.Metadata != nil {
		v.verifyValue(r.Metadata, r.Span, path+".metadata")
	}
	v.verifyPassthrough(r.Passthrough, r.Span, path)
}

func (v *verifier) verifyRouteMatch(m *RouteMatchSpec, path string) {
	switch m.PathKind {
	case PathMatchUnset:
		if m.PathValue != "" {
			v.err(codeInvalidIR, m.Span, path, "RouteMatchSpec with PathKind PathMatchUnset must not set PathValue")
		}
	case PathMatchPrefix, PathMatchExact, PathMatchSafeRegex, PathMatchPathSeparatedPrefix:
	case PathMatchConnectMatcher:
		if m.ConnectMatcher != nil {
			v.verifyPassthrough(m.ConnectMatcher.Passthrough, m.ConnectMatcher.Span, path+".connect_matcher")
		}
	default:
		v.err(codeInvalidIR, m.Span, path, "RouteMatchSpec.PathKind (%d) is invalid", m.PathKind)
	}
	verifySlice(v, m.Headers, m.Span, path+".headers", "HeaderMatcher TypedMessage", v.verifyTypedMessage)
	verifySlice(v, m.QueryParams, m.Span, path+".query_parameters", "QueryParameterMatcher TypedMessage", v.verifyTypedMessage)
	if m.Grpc != nil {
		v.verifyPassthrough(m.Grpc.Passthrough, m.Grpc.Span, path+".grpc")
	}
	v.verifyPassthrough(m.Passthrough, m.Span, path)
}

func (v *verifier) verifyForwardAction(fa *ForwardActionSpec, path string) {
	if countTrue(fa.Cluster != "", fa.ClusterHeader != "", len(fa.WeightedClusters) > 0) > 1 {
		v.err(codeInvalidIR, fa.Span, path, "ForwardActionSpec can set at most one of Cluster, ClusterHeader, WeightedClusters")
	}
	verifySlice(v, fa.WeightedClusters, fa.Span, path+".weighted_clusters", "WeightedClusterSpec", v.verifyWeightedCluster)
	v.verifyDuration(fa.Timeout, fa.Span, path+".timeout")
	v.verifyDuration(fa.IdleTimeout, fa.Span, path+".idle_timeout")
	if fa.RetryPolicy != nil {
		v.verifyRetryPolicy(fa.RetryPolicy, path+".retry_policy")
	}
	verifySlice(v, fa.UpgradeConfigs, fa.Span, path+".upgrade_configs", "RouteUpgradeConfigSpec", func(uc *RouteUpgradeConfigSpec, p string) {
		if uc.ConnectConfig != nil {
			v.verifyPassthrough(uc.ConnectConfig.Passthrough, uc.ConnectConfig.Span, p+".connect_config")
		}
		v.verifyPassthrough(uc.Passthrough, uc.Span, p)
	})
	v.verifyPassthrough(fa.Passthrough, fa.Span, path)
}

func (v *verifier) verifyWeightedCluster(wc *WeightedClusterSpec, path string) {
	v.verifyHeaderMutations(wc.RequestHeaders, path+".request_headers")
	v.verifyHeaderMutations(wc.ResponseHeaders, path+".response_headers")
	verifySlice(v, wc.TypedPerFilterConfig, wc.Span, path+".typed_per_filter_config", "NamedExtension", v.verifyNamedExtension)
	v.verifyPassthrough(wc.Passthrough, wc.Span, path)
}

func (v *verifier) verifyRetryPolicy(rp *RetryPolicySpec, path string) {
	v.verifyDuration(rp.PerTryTimeout, rp.Span, path+".per_try_timeout")
	v.verifyPassthrough(rp.Passthrough, rp.Span, path)
}

func (v *verifier) verifyCluster(c *ClusterSpec, path string) {
	if c.DiscoveryType != "" && c.CustomClusterType != nil {
		v.err(codeInvalidIR, c.Span, path, "ClusterSpec cannot populate both DiscoveryType and CustomClusterType")
	}
	if c.CustomClusterType != nil {
		v.verifyTypedMessage(c.CustomClusterType, path+".cluster_type")
	}
	v.verifyDuration(c.ConnectTimeout, c.Span, path+".connect_timeout")
	if c.CircuitBreakers != nil {
		verifySlice(v, c.CircuitBreakers.Thresholds, c.CircuitBreakers.Span, path+".circuit_breakers.thresholds", "CircuitBreakerThresholdSpec", func(th *CircuitBreakerThresholdSpec, p string) {
			v.verifyPassthrough(th.Passthrough, th.Span, p)
		})
		v.verifyPassthrough(c.CircuitBreakers.Passthrough, c.CircuitBreakers.Span, path+".circuit_breakers")
	}
	if c.OutlierDetection != nil {
		od := c.OutlierDetection
		v.verifyDuration(od.Interval, od.Span, path+".outlier_detection.interval")
		v.verifyDuration(od.BaseEjectionTime, od.Span, path+".outlier_detection.base_ejection_time")
		v.verifyPassthrough(od.Passthrough, od.Span, path+".outlier_detection")
	}
	verifySlice(v, c.HealthChecks, c.Span, path+".health_checks", "HealthCheckSpec", v.verifyHealthCheck)
	if c.TransportSocket != nil {
		v.verifyTransportSocket(c.TransportSocket, path+".transport_socket")
	}
	if c.Endpoints != nil {
		v.verifyEndpoints(c.Endpoints, path+".load_assignment")
	}
	if c.EDS != nil {
		if c.EDS.EDSConfig != nil {
			v.verifyTypedMessage(c.EDS.EDSConfig, path+".eds_cluster_config.eds_config")
		}
		v.verifyPassthrough(c.EDS.Passthrough, c.EDS.Span, path+".eds_cluster_config")
	}
	if c.Http2 != nil {
		v.verifyPassthrough(c.Http2.Passthrough, c.Http2.Span, path+".http2_protocol_options")
	}
	if c.UpstreamProtocolOptions != nil {
		v.verifyTypedMessage(c.UpstreamProtocolOptions, path+".typed_extension_protocol_options")
	}
	verifySlice(v, c.ProtocolOptions, c.Span, path+".protocol_options", "NamedExtension", v.verifyNamedExtension)
	v.verifyDuration(c.DnsRefreshRate, c.Span, path+".dns_refresh_rate")
	v.verifyPassthrough(c.Passthrough, c.Span, path)
}

func (v *verifier) verifyHealthCheck(hc *HealthCheckSpec, path string) {
	v.verifyDuration(hc.Timeout, hc.Span, path+".timeout")
	v.verifyDuration(hc.Interval, hc.Span, path+".interval")
	v.verifyDuration(hc.InitialJitter, hc.Span, path+".initial_jitter")
	v.verifyDuration(hc.IntervalJitter, hc.Span, path+".interval_jitter")
	v.verifyDuration(hc.NoTrafficInterval, hc.Span, path+".no_traffic_interval")

	switch hc.Kind {
	case HealthCheckUnset:
		if hc.HTTP != nil || hc.TCP != nil || hc.GRPC != nil || hc.Custom != nil {
			v.err(codeInvalidIR, hc.Span, path, "HealthCheckSpec with Kind HealthCheckUnset must not populate HTTP, TCP, GRPC, or Custom")
		}
	case HealthCheckHTTP:
		if hc.HTTP == nil {
			v.err(codeInvalidIR, hc.Span, path, "HealthCheckSpec with Kind HealthCheckHTTP requires non-nil HTTP")
		}
		if hc.TCP != nil || hc.GRPC != nil || hc.Custom != nil {
			v.err(codeInvalidIR, hc.Span, path, "HealthCheckSpec with Kind HealthCheckHTTP must not populate TCP, GRPC, or Custom")
		}
	case HealthCheckTCP:
		if hc.TCP == nil {
			v.err(codeInvalidIR, hc.Span, path, "HealthCheckSpec with Kind HealthCheckTCP requires non-nil TCP")
		}
		if hc.HTTP != nil || hc.GRPC != nil || hc.Custom != nil {
			v.err(codeInvalidIR, hc.Span, path, "HealthCheckSpec with Kind HealthCheckTCP must not populate HTTP, GRPC, or Custom")
		}
	case HealthCheckGRPC:
		if hc.GRPC == nil {
			v.err(codeInvalidIR, hc.Span, path, "HealthCheckSpec with Kind HealthCheckGRPC requires non-nil GRPC")
		}
		if hc.HTTP != nil || hc.TCP != nil || hc.Custom != nil {
			v.err(codeInvalidIR, hc.Span, path, "HealthCheckSpec with Kind HealthCheckGRPC must not populate HTTP, TCP, or Custom")
		}
	case HealthCheckCustom:
		if hc.Custom == nil {
			v.err(codeInvalidIR, hc.Span, path, "HealthCheckSpec with Kind HealthCheckCustom requires non-nil Custom")
		}
		if hc.HTTP != nil || hc.TCP != nil || hc.GRPC != nil {
			v.err(codeInvalidIR, hc.Span, path, "HealthCheckSpec with Kind HealthCheckCustom must not populate HTTP, TCP, or GRPC")
		}
	default:
		v.err(codeInvalidIR, hc.Span, path, "HealthCheckSpec.Kind (%d) is invalid", hc.Kind)
	}

	if hc.HTTP != nil {
		verifySlice(v, hc.HTTP.ExpectedStatuses, hc.HTTP.Span, path+".http_health_check.expected_statuses", "Int64RangeSpec", func(r *Int64RangeSpec, p string) {
			v.verifyPassthrough(r.Passthrough, r.Span, p)
		})
		v.verifyPassthrough(hc.HTTP.Passthrough, hc.HTTP.Span, path+".http_health_check")
	}
	if hc.TCP != nil {
		if hc.TCP.Send != nil {
			v.verifyHealthCheckPayload(hc.TCP.Send, path+".tcp_health_check.send")
		}
		verifySlice(v, hc.TCP.Receive, hc.TCP.Span, path+".tcp_health_check.receive", "HealthCheckPayloadSpec", v.verifyHealthCheckPayload)
		v.verifyPassthrough(hc.TCP.Passthrough, hc.TCP.Span, path+".tcp_health_check")
	}
	if hc.GRPC != nil {
		v.verifyPassthrough(hc.GRPC.Passthrough, hc.GRPC.Span, path+".grpc_health_check")
	}
	if hc.Custom != nil {
		v.verifyTypedMessage(hc.Custom, path+".custom_health_check")
	}
	v.verifyPassthrough(hc.Passthrough, hc.Span, path)
}

func (v *verifier) verifyHealthCheckPayload(p *HealthCheckPayloadSpec, path string) {
	if p.Text != "" && len(p.Binary) > 0 {
		v.err(codeInvalidIR, p.Span, path, "HealthCheckPayloadSpec cannot populate both Text and Binary")
	}
	v.verifyPassthrough(p.Passthrough, p.Span, path)
}

func (v *verifier) verifyEndpoints(e *EndpointsSpec, path string) {
	verifySlice(v, e.Localities, e.Span, path+".endpoints", "LocalityEndpointsSpec", func(loc *LocalityEndpointsSpec, locPath string) {
		verifySlice(v, loc.Endpoints, loc.Span, locPath+".lb_endpoints", "EndpointSpec", func(ep *EndpointSpec, epPath string) {
			if ep.Address != nil {
				v.verifyAddress(ep.Address, epPath+".address")
			}
			if ep.Metadata != nil {
				v.verifyValue(ep.Metadata, ep.Span, epPath+".metadata")
			}
			v.verifyPassthrough(ep.Passthrough, ep.Span, epPath)
		})
		v.verifyPassthrough(loc.Passthrough, loc.Span, locPath)
	})
	if e.Policy != nil {
		v.verifyTypedMessage(e.Policy, path+".policy")
	}
	v.verifyPassthrough(e.Passthrough, e.Span, path)
}

func (v *verifier) verifySecret(s *SecretSpec, path string) {
	switch s.Kind {
	case SecretUnset:
		if s.TlsCertificate != nil || s.ValidationContext != nil || len(s.SessionTicketKeys) > 0 || s.GenericSecret != nil {
			v.err(codeInvalidIR, s.Span, path, "SecretSpec with Kind SecretUnset must not populate secret payload fields")
		}
	case SecretTlsCertificate:
		if s.TlsCertificate == nil {
			v.err(codeInvalidIR, s.Span, path, "SecretSpec with Kind SecretTlsCertificate requires non-nil TlsCertificate")
		}
		if s.ValidationContext != nil || len(s.SessionTicketKeys) > 0 || s.GenericSecret != nil {
			v.err(codeInvalidIR, s.Span, path, "SecretSpec with Kind SecretTlsCertificate must not populate other secret kinds")
		}
	case SecretValidationContext:
		if s.ValidationContext == nil {
			v.err(codeInvalidIR, s.Span, path, "SecretSpec with Kind SecretValidationContext requires non-nil ValidationContext")
		}
		if s.TlsCertificate != nil || len(s.SessionTicketKeys) > 0 || s.GenericSecret != nil {
			v.err(codeInvalidIR, s.Span, path, "SecretSpec with Kind SecretValidationContext must not populate other secret kinds")
		}
	case SecretSessionTicketKeys:
		if s.TlsCertificate != nil || s.ValidationContext != nil || s.GenericSecret != nil {
			v.err(codeInvalidIR, s.Span, path, "SecretSpec with Kind SecretSessionTicketKeys must not populate other secret kinds")
		}
	case SecretGenericSecret:
		if s.GenericSecret == nil {
			v.err(codeInvalidIR, s.Span, path, "SecretSpec with Kind SecretGenericSecret requires non-nil GenericSecret")
		}
		if s.TlsCertificate != nil || s.ValidationContext != nil || len(s.SessionTicketKeys) > 0 {
			v.err(codeInvalidIR, s.Span, path, "SecretSpec with Kind SecretGenericSecret must not populate other secret kinds")
		}
	default:
		v.err(codeInvalidIR, s.Span, path, "SecretSpec.Kind (%d) is invalid", s.Kind)
	}
	if s.TlsCertificate != nil {
		v.verifyTlsCertificate(s.TlsCertificate, path+".tls_certificate")
	}
	if s.ValidationContext != nil {
		v.verifyValidationContext(s.ValidationContext, path+".validation_context")
	}
	verifySlice(v, s.SessionTicketKeys, s.Span, path+".session_ticket_keys", "DataSource", v.verifyDataSource)
	if s.GenericSecret != nil {
		v.verifyDataSource(s.GenericSecret, path+".generic_secret")
	}
	v.verifyPassthrough(s.Passthrough, s.Span, path)
}
