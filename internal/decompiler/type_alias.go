package decompiler

import (
	"fmt"
	"sort"
	"strings"

	"github.com/envoy-little-lang/ell/internal/ir"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
)

// typeAliasEntry represents a single deterministic `%type_alias` binding.
type typeAliasEntry struct {
	Alias  string
	Prefix string
}

// typeAliasTable maps eligible package/URL prefixes to short collision-free
// ELL identifiers emitted in a top-level `%type_alias` directive block.
type typeAliasTable struct {
	entries       []typeAliasEntry
	prefixToAlias map[string]string
}

// maxUnaliasedTypeLabelLen is the maximum length of an emitted type label that
// remains inline when its package prefix occurs only once. Any type label
// strictly longer than this threshold is shortened via `%type_alias` even when
// used only once.
const maxUnaliasedTypeLabelLen = 45

// buildTypeAliasTable runs a pure, deterministic pre-CST pass over doc,
// counting ONLY type labels that emit_cst.go actually emits with a type label
// (`typed`, `any`, `any_raw`, and `protocol_option` with dotted protobuf full
// name keys). Every prefix occurring >= 2 times, or whose emitted type label
// exceeds maxUnaliasedTypeLabelLen (45) characters, receives a deterministic,
// collision-free alias sorted lexicographically by Alias.
func buildTypeAliasTable(doc *ir.IRDocument, reg *schema.SchemaRegistry) *typeAliasTable {
	if doc == nil {
		return nil
	}

	col := &typeAliasCollector{
		reg:    reg,
		counts: make(map[string]int),
		maxLen: make(map[string]int),
	}
	col.walkDocument(doc)

	var selected []string
	for pkgPrefix, count := range col.counts {
		if count >= 2 || col.maxLen[pkgPrefix] > maxUnaliasedTypeLabelLen {
			selected = append(selected, pkgPrefix)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	sort.Strings(selected)

	return assignDeterministicAliases(selected)
}

type aliasCandidate struct {
	pkgPrefix  string
	segs       []string // non-version segments after stripping leading boilerplate (len >= 1)
	version    string   // optional trailing version segment (e.g., "v3", "v2alpha1")
	depth      int      // starts at 1
	useVersion bool     // true once non-version segments are exhausted and still colliding
	alias      string   // current sanitized candidate alias
}

func parseAliasCandidate(pkgPrefix string) *aliasCandidate {
	s := pkgPrefix
	if slash := strings.LastIndexByte(s, '/'); slash >= 0 {
		s = s[slash+1:]
	}
	s = strings.TrimPrefix(s, ".")

	rawSegs := strings.Split(s, ".")
	segs := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg != "" {
			segs = append(segs, seg)
		}
	}

	var version string
	if len(segs) > 1 && isVersionSegment(segs[len(segs)-1]) {
		version = segs[len(segs)-1]
		segs = segs[:len(segs)-1]
	}

	for len(segs) > 1 && isBoilerplateSegment(segs[0]) {
		segs = segs[1:]
	}
	if len(segs) == 0 {
		segs = []string{"t"}
	}

	return &aliasCandidate{
		pkgPrefix: pkgPrefix,
		segs:      segs,
		version:   version,
		depth:     1,
	}
}

func (c *aliasCandidate) computeAlias() string {
	d := c.depth
	if d > len(c.segs) {
		d = len(c.segs)
	}
	base := strings.Join(c.segs[len(c.segs)-d:], "_")
	if c.useVersion && c.version != "" {
		base += "_" + c.version
	}
	return sanitizeAliasIdent(base)
}

func assignDeterministicAliases(sortedPrefixes []string) *typeAliasTable {
	candidates := make([]*aliasCandidate, len(sortedPrefixes))
	for i, p := range sortedPrefixes {
		c := parseAliasCandidate(p)
		c.alias = c.computeAlias()
		candidates[i] = c
	}

	// Iteratively widen colliding groups by increasing segment depth, then
	// appending the version segment if all non-version segments are exhausted.
	for {
		groups := make(map[string][]*aliasCandidate, len(candidates))
		for _, c := range candidates {
			groups[c.alias] = append(groups[c.alias], c)
		}
		progressed := false
		for _, grp := range groups {
			if len(grp) <= 1 {
				continue
			}
			for _, c := range grp {
				if c.depth < len(c.segs) {
					c.depth++
					c.alias = c.computeAlias()
					progressed = true
				} else if !c.useVersion && c.version != "" {
					c.useVersion = true
					c.alias = c.computeAlias()
					progressed = true
				}
			}
		}
		if !progressed {
			break
		}
	}

	// Deterministic _2, _3, ... disambiguation for any remaining collisions
	// (candidates are already sorted lexicographically by pkgPrefix).
	groups := make(map[string][]*aliasCandidate, len(candidates))
	used := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		groups[c.alias] = append(groups[c.alias], c)
		used[c.alias] = true
	}

	var collidingAliases []string
	for alias, grp := range groups {
		if len(grp) > 1 {
			collidingAliases = append(collidingAliases, alias)
		}
	}
	sort.Strings(collidingAliases)

	for _, alias := range collidingAliases {
		grp := groups[alias]
		suffix := 2
		for _, c := range grp[1:] {
			for {
				cand := fmt.Sprintf("%s_%d", alias, suffix)
				suffix++
				if !used[cand] {
					c.alias = cand
					used[cand] = true
					break
				}
			}
		}
	}

	entries := make([]typeAliasEntry, len(candidates))
	prefixToAlias := make(map[string]string, len(candidates))
	for i, c := range candidates {
		entries[i] = typeAliasEntry{
			Alias:  c.alias,
			Prefix: c.pkgPrefix,
		}
		prefixToAlias[c.pkgPrefix] = c.alias
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Alias < entries[j].Alias
	})

	return &typeAliasTable{
		entries:       entries,
		prefixToAlias: prefixToAlias,
	}
}

// isVersionSegment reports whether seg matches `^v[0-9]+([a-z0-9_]*)$`.
func isVersionSegment(seg string) bool {
	if len(seg) < 2 || seg[0] != 'v' {
		return false
	}
	if seg[1] < '0' || seg[1] > '9' {
		return false
	}
	i := 2
	for i < len(seg) && seg[i] >= '0' && seg[i] <= '9' {
		i++
	}
	for ; i < len(seg); i++ {
		c := seg[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func isBoilerplateSegment(seg string) bool {
	switch seg {
	case "envoy", "extensions", "config", "google":
		return true
	default:
		return false
	}
}

func sanitizeAliasIdent(s string) string {
	if s == "" {
		return "t"
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if !syntax.IsValidIdent(out) {
		out = "_" + out
	}
	return out
}

// splitTypeLabel splits a type URL or dotted protobuf full name into
// (pkgPrefix, rest, ok) such that `pkgPrefix + "." + rest == raw`.
//
// When allowDomain is false (used for ClusterSpec.ProtocolOptions keys), any
// string containing '/' or non-identifier segments is rejected so only genuine
// dotted protobuf full names are eligible for aliasing.
func splitTypeLabel(raw string, reg *schema.SchemaRegistry, allowDomain bool) (pkgPrefix, rest string, ok bool) {
	if raw == "" {
		return "", "", false
	}

	var domainPrefix, namePart string
	if slash := strings.LastIndexByte(raw, '/'); slash >= 0 {
		if !allowDomain {
			return "", "", false
		}
		domainPrefix = raw[:slash+1]
		namePart = raw[slash+1:]
	} else {
		namePart = raw
	}

	if namePart == "" || strings.HasPrefix(namePart, ".") || strings.HasSuffix(namePart, ".") {
		return "", "", false
	}

	// Prefer SchemaRegistry descriptor lookup so nested message types such as
	// `envoy.config.core.v3.GrpcService.EnvoyGrpc` split cleanly at the
	// protobuf package boundary (`envoy.config.core.v3` + `GrpcService.EnvoyGrpc`).
	if reg != nil {
		if mt, found := reg.FindMessageByURL(raw); found {
			md := mt.Descriptor()
			full := string(md.FullName())
			var pkg string
			if pf := md.ParentFile(); pf != nil {
				pkg = string(pf.Package())
			}
			if pkg != "" && namePart == full && strings.HasPrefix(full, pkg+".") {
				rest = strings.TrimPrefix(full, pkg+".")
				if rest != "" {
					return domainPrefix + pkg, rest, true
				}
			}
		}
	}

	// Fallback: split at the final '.'.
	dot := strings.LastIndexByte(namePart, '.')
	if dot <= 0 || dot >= len(namePart)-1 {
		return "", "", false
	}
	pkg := namePart[:dot]
	rest = namePart[dot+1:]
	if !isDottedProtoIdent(pkg) {
		return "", "", false
	}
	if !allowDomain && !syntax.IsValidIdent(rest) {
		return "", "", false
	}
	return domainPrefix + pkg, rest, true
}

func isDottedProtoIdent(s string) bool {
	if s == "" {
		return false
	}
	for _, seg := range strings.Split(s, ".") {
		if !syntax.IsValidIdent(seg) {
			return false
		}
	}
	return true
}

// --- Pre-CST IR Walker (mirrors emit_cst.go label emission 1:1) ---

type typeAliasCollector struct {
	reg    *schema.SchemaRegistry
	counts map[string]int
	maxLen map[string]int
}

func (c *typeAliasCollector) record(raw string, allowDomain bool) {
	if pkgPrefix, _, ok := splitTypeLabel(raw, c.reg, allowDomain); ok {
		c.counts[pkgPrefix]++
		if len(raw) > c.maxLen[pkgPrefix] {
			c.maxLen[pkgPrefix] = len(raw)
		}
	}
}

func (c *typeAliasCollector) walkDocument(doc *ir.IRDocument) {
	if doc == nil {
		return
	}
	if doc.Bootstrap != nil {
		c.walkBootstrap(doc.Bootstrap)
	}
	for _, res := range doc.Resources {
		if res != nil {
			c.walkResource(res)
		}
	}
}

func (c *typeAliasCollector) walkPassthrough(pt ir.Passthrough) {
	for _, fe := range pt.ExtraFields {
		c.walkValue(fe.Value)
	}
	for _, fe := range pt.RawFields {
		c.walkValue(fe.Value)
	}
}

func (c *typeAliasCollector) walkTypedBlock(tm *ir.TypedMessage) {
	if tm == nil {
		return
	}
	c.record(tm.TypeURL, true)
	c.walkTypedMessageBody(tm)
}

func (c *typeAliasCollector) walkTypedMessageBody(tm *ir.TypedMessage) {
	if tm == nil {
		return
	}
	for _, fe := range tm.Fields {
		c.walkValue(fe.Value)
	}
	c.walkPassthrough(tm.Passthrough)
}

func (c *typeAliasCollector) walkRawExtension(ext *ir.RawExtension) {
	if ext == nil {
		return
	}
	c.record(ext.TypeURL, true)
	if ext.Encoding != ir.EncodingWireBytes {
		for _, fe := range ext.JSONFields {
			c.walkValue(fe.Value)
		}
	}
}

func (c *typeAliasCollector) walkValue(val ir.Value) {
	switch v := val.(type) {
	case *ir.SDSRefValue:
		c.walkSDSRef(v)
	case *ir.ListValue:
		if v == nil {
			return
		}
		for _, el := range v.Elements {
			c.walkValue(el)
		}
	case *ir.ObjectValue:
		if v == nil {
			return
		}
		for _, fe := range v.Entries {
			c.walkValue(fe.Value)
		}
	case *ir.TypedMessageValue:
		if v != nil && v.Message != nil {
			c.walkTypedBlock(v.Message)
		}
	case *ir.RawExtensionValue:
		if v != nil && v.Extension != nil {
			c.walkRawExtension(v.Extension)
		}
	}
}

func (c *typeAliasCollector) walkSDSRef(ref *ir.SDSRefValue) {
	if ref != nil && ref.SDSConfig != nil {
		c.walkTypedBlock(ref.SDSConfig)
	}
}

func (c *typeAliasCollector) walkDataSourceItem(ds *ir.DataSource) {
	if ds == nil || !ds.UseBlockForm {
		return
	}
	if ds.WatchedDirectory != nil {
		c.walkTypedMessageBody(ds.WatchedDirectory)
	}
	c.walkPassthrough(ds.Passthrough)
}

func (c *typeAliasCollector) walkAddressItem(addr *ir.AddressSpec) {
	if addr == nil {
		return
	}
	if _, ok := formatAddressShorthand(addr); ok {
		return
	}
	c.walkPassthrough(addr.Passthrough)
}

func (c *typeAliasCollector) walkHeaderMutations(hm *ir.HeaderMutationsSpec) {
	if hm == nil {
		return
	}
	if !(hm.UseShorthand && len(hm.Options) > 0) {
		for _, opt := range hm.Options {
			if opt != nil {
				c.walkPassthrough(opt.Passthrough)
			}
		}
	}
	c.walkPassthrough(hm.Passthrough)
}

func (c *typeAliasCollector) walkTypedPerFilterConfig(exts []*ir.NamedExtension) {
	for _, ext := range exts {
		if ext == nil {
			continue
		}
		if ext.Typed != nil {
			c.walkTypedBlock(ext.Typed)
		} else if ext.Raw != nil {
			c.walkRawExtension(ext.Raw)
		}
	}
}

func (c *typeAliasCollector) walkBootstrap(bn *ir.BootstrapNode) {
	if bn.Node != nil {
		if bn.Node.Locality != nil {
			c.walkPassthrough(bn.Node.Locality.Passthrough)
		}
		if bn.Node.Metadata != nil {
			c.walkValue(bn.Node.Metadata)
		}
		c.walkPassthrough(bn.Node.Passthrough)
	}
	if bn.Admin != nil {
		c.walkAddressItem(bn.Admin.Address)
		for _, al := range bn.Admin.AccessLogs {
			c.walkAccessLog(al)
		}
		c.walkPassthrough(bn.Admin.Passthrough)
	}
	if bn.DynamicResources != nil {
		c.walkTypedMessageBody(bn.DynamicResources.LDSConfig)
		c.walkTypedMessageBody(bn.DynamicResources.CDSConfig)
		c.walkTypedMessageBody(bn.DynamicResources.ADSConfig)
		c.walkPassthrough(bn.DynamicResources.Passthrough)
	}
	if bn.LayeredRuntime != nil {
		c.walkTypedMessageBody(bn.LayeredRuntime)
	}
	for _, sink := range bn.StatsSinks {
		if sink == nil {
			continue
		}
		if sink.Typed != nil {
			c.walkTypedBlock(sink.Typed)
		} else if sink.Raw != nil {
			c.walkRawExtension(sink.Raw)
		}
		c.walkPassthrough(sink.Passthrough)
	}
	for _, ext := range bn.BootstrapExtensions {
		if ext == nil {
			continue
		}
		if ext.Typed != nil {
			c.walkTypedBlock(ext.Typed)
		} else if ext.Raw != nil {
			c.walkRawExtension(ext.Raw)
		}
		c.walkPassthrough(ext.Passthrough)
	}
	if bn.OverloadManager != nil {
		c.walkTypedMessageBody(bn.OverloadManager)
	}
	c.walkPassthrough(bn.Passthrough)
}

func (c *typeAliasCollector) walkResource(res *ir.ResourceNode) {
	switch res.Kind {
	case ir.KindListener:
		if spec, ok := res.Spec.(*ir.ListenerSpec); ok && spec != nil {
			c.walkListener(spec)
		}
	case ir.KindRouteConfig:
		if spec, ok := res.Spec.(*ir.RouteConfigSpec); ok && spec != nil {
			c.walkRouteConfig(spec)
		}
	case ir.KindCluster:
		if spec, ok := res.Spec.(*ir.ClusterSpec); ok && spec != nil {
			c.walkCluster(spec)
		}
	case ir.KindEndpoints:
		if spec, ok := res.Spec.(*ir.EndpointsSpec); ok && spec != nil {
			c.walkEndpoints(spec)
		}
	case ir.KindSecret:
		if spec, ok := res.Spec.(*ir.SecretSpec); ok && spec != nil {
			c.walkSecret(spec)
		}
	case ir.KindTypedResource:
		if tm, ok := res.Spec.(*ir.TypedMessage); ok && tm != nil {
			c.walkTypedBlock(tm)
		}
	}
}

func (c *typeAliasCollector) walkListener(l *ir.ListenerSpec) {
	c.walkAddressItem(l.Address)
	for _, aa := range l.AdditionalAddresses {
		c.walkAddressItem(aa)
	}
	if l.InternalListener != nil {
		c.walkPassthrough(l.InternalListener.Passthrough)
	}
	for _, al := range l.AccessLogs {
		c.walkAccessLog(al)
	}
	for _, lf := range l.ListenerFilters {
		c.walkListenerFilter(lf)
	}
	for _, fc := range l.FilterChains {
		c.walkFilterChain(fc)
	}
	if l.DefaultFilterChain != nil {
		c.walkFilterChain(l.DefaultFilterChain)
	}
	c.walkPassthrough(l.Passthrough)
}

func (c *typeAliasCollector) walkListenerFilter(lf *ir.ListenerFilterSpec) {
	if lf == nil {
		return
	}
	if lf.Typed != nil {
		if lf.ShortName != "" {
			c.walkTypedMessageBody(lf.Typed)
		} else {
			c.walkTypedBlock(lf.Typed)
		}
	} else if lf.Raw != nil {
		c.walkRawExtension(lf.Raw)
	}
	if lf.FilterDisabled != nil {
		c.walkTypedMessageBody(lf.FilterDisabled)
	}
	c.walkPassthrough(lf.Passthrough)
}

func (c *typeAliasCollector) walkFilterChain(fc *ir.FilterChainSpec) {
	if fc == nil {
		return
	}
	if fc.Match != nil {
		for _, cr := range fc.Match.PrefixRanges {
			if cr != nil {
				c.walkPassthrough(cr.Passthrough)
			}
		}
		for _, cr := range fc.Match.SourcePrefixRanges {
			if cr != nil {
				c.walkPassthrough(cr.Passthrough)
			}
		}
		c.walkPassthrough(fc.Match.Passthrough)
	}
	if fc.TransportSocket != nil {
		c.walkTransportSocket(fc.TransportSocket)
	}
	for _, nf := range fc.Filters {
		c.walkNetworkFilter(nf)
	}
	c.walkPassthrough(fc.Passthrough)
}

func (c *typeAliasCollector) walkTransportSocket(ts *ir.TransportSocketSpec) {
	if ts == nil {
		return
	}
	if ts.TLS != nil {
		c.walkTlsContext(ts.TLS)
		return
	}
	if ts.Typed != nil {
		c.walkTypedBlock(ts.Typed)
	} else if ts.Raw != nil {
		c.walkRawExtension(ts.Raw)
	}
	c.walkPassthrough(ts.Passthrough)
}

func (c *typeAliasCollector) walkTlsContext(tc *ir.TlsContextSpec) {
	if tc == nil {
		return
	}
	for _, cert := range tc.Certificates {
		c.walkTlsCertificate(cert)
	}
	for _, ref := range tc.CertificateSDS {
		c.walkSDSRef(ref)
	}
	if tc.Validation != nil {
		c.walkValidationContext(tc.Validation)
	}
	c.walkSDSRef(tc.ValidationSDS)
	if tc.CombinedValidation != nil {
		if tc.CombinedValidation.DefaultValidation != nil {
			c.walkValidationContext(tc.CombinedValidation.DefaultValidation)
		}
		c.walkSDSRef(tc.CombinedValidation.ValidationSDS)
		c.walkPassthrough(tc.CombinedValidation.Passthrough)
	}
	c.walkPassthrough(tc.Passthrough)
}

func (c *typeAliasCollector) walkTlsCertificate(cert *ir.TlsCertificateSpec) {
	if cert == nil {
		return
	}
	c.walkDataSourceItem(cert.Chain)
	c.walkDataSourceItem(cert.PrivateKey)
	c.walkDataSourceItem(cert.Password)
	c.walkDataSourceItem(cert.OCSPStaple)
	if cert.WatchedDirectory != nil {
		c.walkTypedMessageBody(cert.WatchedDirectory)
	}
	c.walkPassthrough(cert.Passthrough)
}

func (c *typeAliasCollector) walkValidationContext(vc *ir.ValidationContextSpec) {
	if vc == nil {
		return
	}
	c.walkDataSourceItem(vc.TrustedCA)
	c.walkDataSourceItem(vc.CRL)
	for _, san := range vc.MatchTypedSubjectAltNames {
		c.walkTypedMessageBody(san)
	}
	if vc.WatchedDirectory != nil {
		c.walkTypedMessageBody(vc.WatchedDirectory)
	}
	c.walkPassthrough(vc.Passthrough)
}

func (c *typeAliasCollector) walkNetworkFilter(nf *ir.NetworkFilterSpec) {
	if nf == nil {
		return
	}
	switch nf.Kind {
	case ir.NetworkFilterHCM:
		if nf.HCM != nil {
			c.walkHCM(nf.HCM)
			return
		}
	case ir.NetworkFilterTcpProxy:
		if nf.TcpProxy != nil {
			c.walkTcpProxy(nf.TcpProxy)
			return
		}
	}
	if nf.Typed != nil {
		c.walkTypedBlock(nf.Typed)
	} else if nf.Raw != nil {
		c.walkRawExtension(nf.Raw)
	}
	c.walkPassthrough(nf.Passthrough)
}

func (c *typeAliasCollector) walkHCM(hcm *ir.HttpConnectionManagerSpec) {
	for _, al := range hcm.AccessLogs {
		c.walkAccessLog(al)
	}
	if hcm.RouteConfig != nil {
		c.walkRouteConfig(hcm.RouteConfig)
	}
	if hcm.RDS != nil {
		c.walkTypedMessageBody(hcm.RDS.ConfigSource)
		c.walkPassthrough(hcm.RDS.Passthrough)
	}
	for _, hf := range hcm.HttpFilters {
		c.walkHttpFilter(hf)
	}
	for _, uc := range hcm.UpgradeConfigs {
		if uc == nil {
			continue
		}
		for _, hf := range uc.Filters {
			c.walkHttpFilter(hf)
		}
		c.walkPassthrough(uc.Passthrough)
	}
	if hcm.CommonHttpProtocolOptions != nil {
		c.walkTypedMessageBody(hcm.CommonHttpProtocolOptions)
	}
	if hcm.Http2 != nil {
		c.walkPassthrough(hcm.Http2.Passthrough)
	}
	if hcm.Tracing != nil {
		if hcm.Tracing.Provider != nil {
			if hcm.Tracing.Provider.Typed != nil {
				c.walkTypedBlock(hcm.Tracing.Provider.Typed)
			} else if hcm.Tracing.Provider.Raw != nil {
				c.walkRawExtension(hcm.Tracing.Provider.Raw)
			}
			c.walkPassthrough(hcm.Tracing.Provider.Passthrough)
		}
		c.walkPassthrough(hcm.Tracing.Passthrough)
	}
	c.walkPassthrough(hcm.Passthrough)
}

func (c *typeAliasCollector) walkAccessLog(al *ir.AccessLogSpec) {
	if al == nil {
		return
	}
	if al.LogFormat != nil {
		c.walkTypedMessageBody(al.LogFormat)
	}
	if al.Typed != nil {
		c.walkTypedBlock(al.Typed)
	} else if al.Raw != nil {
		c.walkRawExtension(al.Raw)
	}
	if al.Filter != nil {
		c.walkTypedMessageBody(al.Filter)
	}
	c.walkPassthrough(al.Passthrough)
}

func (c *typeAliasCollector) walkHttpFilter(hf *ir.HttpFilterSpec) {
	if hf == nil {
		return
	}
	if hf.ShortName != "" {
		if hf.Typed != nil {
			c.walkTypedMessageBody(hf.Typed)
		}
		c.walkPassthrough(hf.Passthrough)
		return
	}
	if hf.Typed != nil {
		c.walkTypedBlock(hf.Typed)
	} else if hf.Raw != nil {
		c.walkRawExtension(hf.Raw)
	}
	c.walkPassthrough(hf.Passthrough)
}

func (c *typeAliasCollector) walkTcpProxy(tp *ir.TcpProxySpec) {
	for _, wc := range tp.WeightedClusters {
		c.walkWeightedCluster(wc)
	}
	for _, al := range tp.AccessLogs {
		c.walkAccessLog(al)
	}
	if tp.TunnelingConfig != nil {
		c.walkHeaderMutations(tp.TunnelingConfig.HeadersToAdd)
		c.walkPassthrough(tp.TunnelingConfig.Passthrough)
	}
	c.walkPassthrough(tp.Passthrough)
}

func (c *typeAliasCollector) walkRouteConfig(rc *ir.RouteConfigSpec) {
	for _, vh := range rc.VirtualHosts {
		c.walkVirtualHost(vh)
	}
	c.walkHeaderMutations(rc.RequestHeaders)
	c.walkHeaderMutations(rc.ResponseHeaders)
	c.walkPassthrough(rc.Passthrough)
}

func (c *typeAliasCollector) walkVirtualHost(vh *ir.VirtualHostSpec) {
	if vh == nil {
		return
	}
	for _, r := range vh.Routes {
		c.walkRoute(r)
	}
	c.walkHeaderMutations(vh.RequestHeaders)
	c.walkHeaderMutations(vh.ResponseHeaders)
	if vh.RetryPolicy != nil {
		c.walkPassthrough(vh.RetryPolicy.Passthrough)
	}
	c.walkTypedPerFilterConfig(vh.TypedPerFilterConfig)
	c.walkPassthrough(vh.Passthrough)
}

func (c *typeAliasCollector) walkRoute(r *ir.RouteSpec) {
	if r == nil {
		return
	}
	if r.Match != nil {
		if r.Match.PathKind == ir.PathMatchConnectMatcher && r.Match.ConnectMatcher != nil {
			c.walkPassthrough(r.Match.ConnectMatcher.Passthrough)
		}
		for _, h := range r.Match.Headers {
			c.walkTypedMessageBody(h)
		}
		for _, qp := range r.Match.QueryParams {
			c.walkTypedMessageBody(qp)
		}
		if r.Match.Grpc != nil {
			c.walkPassthrough(r.Match.Grpc.Passthrough)
		}
		c.walkPassthrough(r.Match.Passthrough)
	}
	switch r.ActionKind {
	case ir.RouteActionForward:
		if r.Forward != nil {
			for _, wc := range r.Forward.WeightedClusters {
				c.walkWeightedCluster(wc)
			}
			if r.Forward.RetryPolicy != nil {
				c.walkPassthrough(r.Forward.RetryPolicy.Passthrough)
			}
			for _, uc := range r.Forward.UpgradeConfigs {
				if uc == nil {
					continue
				}
				if uc.ConnectConfig != nil {
					c.walkPassthrough(uc.ConnectConfig.Passthrough)
				}
				c.walkPassthrough(uc.Passthrough)
			}
			c.walkPassthrough(r.Forward.Passthrough)
		}
	case ir.RouteActionRedirect:
		if r.Redirect != nil {
			c.walkPassthrough(r.Redirect.Passthrough)
		}
	case ir.RouteActionDirectResponse:
		if r.DirectResponse != nil {
			c.walkDataSourceItem(r.DirectResponse.Body)
			c.walkPassthrough(r.DirectResponse.Passthrough)
		}
	}
	c.walkHeaderMutations(r.RequestHeaders)
	c.walkHeaderMutations(r.ResponseHeaders)
	c.walkTypedPerFilterConfig(r.TypedPerFilterConfig)
	if r.Metadata != nil {
		c.walkValue(r.Metadata)
	}
	c.walkPassthrough(r.Passthrough)
}

func (c *typeAliasCollector) walkWeightedCluster(wc *ir.WeightedClusterSpec) {
	if wc == nil {
		return
	}
	c.walkHeaderMutations(wc.RequestHeaders)
	c.walkHeaderMutations(wc.ResponseHeaders)
	c.walkTypedPerFilterConfig(wc.TypedPerFilterConfig)
	c.walkPassthrough(wc.Passthrough)
}

func (c *typeAliasCollector) walkCluster(cl *ir.ClusterSpec) {
	if cl.CustomClusterType != nil {
		c.walkTypedMessageBody(cl.CustomClusterType)
	}
	if cl.CircuitBreakers != nil {
		for _, th := range cl.CircuitBreakers.Thresholds {
			if th != nil {
				c.walkPassthrough(th.Passthrough)
			}
		}
		c.walkPassthrough(cl.CircuitBreakers.Passthrough)
	}
	if cl.OutlierDetection != nil {
		c.walkPassthrough(cl.OutlierDetection.Passthrough)
	}
	for _, hc := range cl.HealthChecks {
		if hc == nil {
			continue
		}
		switch hc.Kind {
		case ir.HealthCheckHTTP:
			if hc.HTTP != nil {
				for _, r := range hc.HTTP.ExpectedStatuses {
					if r != nil {
						c.walkPassthrough(r.Passthrough)
					}
				}
				c.walkPassthrough(hc.HTTP.Passthrough)
			}
		case ir.HealthCheckTCP:
			if hc.TCP != nil {
				if hc.TCP.Send != nil {
					c.walkPassthrough(hc.TCP.Send.Passthrough)
				}
				for _, r := range hc.TCP.Receive {
					if r != nil {
						c.walkPassthrough(r.Passthrough)
					}
				}
				c.walkPassthrough(hc.TCP.Passthrough)
			}
		case ir.HealthCheckGRPC:
			if hc.GRPC != nil {
				c.walkPassthrough(hc.GRPC.Passthrough)
			}
		case ir.HealthCheckCustom:
			if hc.Custom != nil {
				c.walkTypedMessageBody(hc.Custom)
			}
		}
		c.walkPassthrough(hc.Passthrough)
	}
	if cl.TransportSocket != nil {
		c.walkTransportSocket(cl.TransportSocket)
	}
	if cl.Endpoints != nil {
		c.walkEndpoints(cl.Endpoints)
	}
	if cl.EDS != nil {
		c.walkTypedMessageBody(cl.EDS.EDSConfig)
		c.walkPassthrough(cl.EDS.Passthrough)
	}
	if cl.Http2 != nil {
		c.walkPassthrough(cl.Http2.Passthrough)
	}
	if cl.UpstreamProtocolOptions != nil {
		c.walkTypedMessageBody(cl.UpstreamProtocolOptions)
	}
	for _, po := range cl.ProtocolOptions {
		if po == nil {
			continue
		}
		c.record(po.Key, false)
		if po.Typed != nil {
			c.walkTypedBlock(po.Typed)
		} else if po.Raw != nil {
			c.walkRawExtension(po.Raw)
		}
	}
	c.walkPassthrough(cl.Passthrough)
}

func (c *typeAliasCollector) walkEndpoints(ep *ir.EndpointsSpec) {
	for _, loc := range ep.Localities {
		if loc == nil {
			continue
		}
		for _, e := range loc.Endpoints {
			if e == nil {
				continue
			}
			c.walkAddressItem(e.Address)
			if e.Metadata != nil {
				c.walkValue(e.Metadata)
			}
			c.walkPassthrough(e.Passthrough)
		}
		c.walkPassthrough(loc.Passthrough)
	}
	if ep.Policy != nil {
		c.walkTypedMessageBody(ep.Policy)
	}
	c.walkPassthrough(ep.Passthrough)
}

func (c *typeAliasCollector) walkSecret(s *ir.SecretSpec) {
	switch s.Kind {
	case ir.SecretTlsCertificate:
		c.walkTlsCertificate(s.TlsCertificate)
	case ir.SecretValidationContext:
		c.walkValidationContext(s.ValidationContext)
	case ir.SecretSessionTicketKeys:
		for _, k := range s.SessionTicketKeys {
			c.walkDataSourceItem(k)
		}
	case ir.SecretGenericSecret:
		c.walkDataSourceItem(s.GenericSecret)
	}
	c.walkPassthrough(s.Passthrough)
}
