package fuzz_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoy-little-lang/ell/internal/compiler"
	"github.com/envoy-little-lang/ell/internal/decompiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"github.com/envoy-little-lang/ell/internal/schema"
	"github.com/envoy-little-lang/ell/internal/syntax"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const mutationSeed int64 = 0xE112026

func cloneEnvelopes(envs []*schema.XDSMessage) []*schema.XDSMessage {
	out := make([]*schema.XDSMessage, len(envs))
	for i, env := range envs {
		if env == nil {
			continue
		}
		c := &schema.XDSMessage{}
		if env.Message != nil {
			c.Message = proto.Clone(env.Message)
		}
		if len(env.UnregisteredAnys) > 0 {
			c.UnregisteredAnys = make([]schema.UnregisteredAnyOverlay, len(env.UnregisteredAnys))
			for j, ov := range env.UnregisteredAnys {
				cp := make(json.RawMessage, len(ov.RawJSON))
				copy(cp, ov.RawJSON)
				c.UnregisteredAnys[j] = schema.UnregisteredAnyOverlay{
					ProtoPath: ov.ProtoPath,
					TypeURL:   ov.TypeURL,
					RawJSON:   cp,
				}
			}
		}
		out[i] = c
	}
	return out
}

// shuffleJSONObjectKeys rewrites a JSON object with randomly permuted key order
// recursively using rng, without changing any values or types.
func shuffleJSONObjectKeys(raw []byte, rng *rand.Rand) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	writeShuffledJSON(&buf, v, rng)
	return buf.Bytes(), nil
}

func writeShuffledJSON(buf *bytes.Buffer, v any, rng *rand.Rand) {
	switch val := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		rng.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			buf.Write(kb)
			buf.WriteByte(':')
			writeShuffledJSON(buf, val[k], rng)
		}
		buf.WriteByte('}')
	case []any:
		buf.WriteByte('[')
		for i, elem := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeShuffledJSON(buf, elem, rng)
		}
		buf.WriteByte(']')
	case json.Number:
		buf.WriteString(val.String())
	default:
		b, _ := json.Marshal(val)
		buf.Write(b)
	}
}

// repackRegisteredAnysNonDeterministic recursively walks a protobuf message and
// re-serializes every registered google.protobuf.Any using non-deterministic
// protobuf wire encoding (randomizing map entry wire order inside packed Anys).
func repackRegisteredAnysNonDeterministic(msg protoreflect.Message, reg *schema.SchemaRegistry) {
	if msg == nil || !msg.IsValid() {
		return
	}
	if msg.Descriptor().FullName() == "google.protobuf.Any" {
		typeURL := msg.Get(msg.Descriptor().Fields().ByName("type_url")).String()
		valBytes := msg.Get(msg.Descriptor().Fields().ByName("value")).Bytes()
		if len(valBytes) == 0 {
			return
		}
		mt, ok := reg.FindMessageByURL(typeURL)
		if !ok {
			return
		}
		inner := mt.New()
		if err := (proto.UnmarshalOptions{Resolver: reg.ExtensionResolver()}).Unmarshal(valBytes, inner.Interface()); err != nil {
			return
		}
		repackRegisteredAnysNonDeterministic(inner, reg)
		if newBytes, err := (proto.MarshalOptions{Deterministic: false}).Marshal(inner.Interface()); err == nil {
			msg.Set(msg.Descriptor().Fields().ByName("value"), protoreflect.ValueOfBytes(newBytes))
		}
		return
	}

	msg.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsList() && fd.Kind() == protoreflect.MessageKind:
			list := v.List()
			for i := 0; i < list.Len(); i++ {
				repackRegisteredAnysNonDeterministic(list.Get(i).Message(), reg)
			}
		case fd.IsMap() && fd.MapValue().Kind() == protoreflect.MessageKind:
			v.Map().Range(func(_ protoreflect.MapKey, mv protoreflect.Value) bool {
				repackRegisteredAnysNonDeterministic(mv.Message(), reg)
				return true
			})
		case fd.Kind() == protoreflect.MessageKind:
			repackRegisteredAnysNonDeterministic(v.Message(), reg)
		}
		return true
	})
}

func loadGatewayBootstrapEnvelopes(t *testing.T, reg *schema.SchemaRegistry) []*schema.XDSMessage {
	t.Helper()
	p := filepath.Join("..", "conformance", "corpus", "tier_a_edge_cases", "gateway.yaml")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read gateway.yaml: %v", err)
	}
	envs, _, diags := schema.DecodeWire(raw, schema.FormatBootstrapYAML, reg, schema.DefaultDecodeOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("DecodeWire(gateway.yaml): %v", diags)
	}
	return envs
}

func assertHasDiffKind(t *testing.T, rep *equiv.EquivalenceReport, wantKind equiv.DiffKind, pathSubstr string) {
	t.Helper()
	if rep.Equivalent {
		t.Fatalf("expected Equivalent == false (want %s containing %q), but got Equivalent == true (seed=0x%X)", wantKind, pathSubstr, mutationSeed)
	}
	for _, d := range rep.Differences {
		if d.Kind == wantKind && (pathSubstr == "" || strings.Contains(d.Path, pathSubstr)) {
			return
		}
	}
	t.Fatalf("expected DiffKind %q with path containing %q, got differences: %+v (seed=0x%X)", wantKind, pathSubstr, rep.Differences, mutationSeed)
}

// TestStructuredNonSemanticMutations verifies ZERO false positives across all
// non-semantic wire/format/order mutations on Tier A/B/C corpus fixtures.
func TestStructuredNonSemanticMutations(t *testing.T) {
	rng := rand.New(rand.NewSource(mutationSeed))
	reg := getRegistry(t)
	ctx := context.Background()
	eqOpts := equiv.DefaultCompareOptions(reg)
	seeds := loadCorpusWireSeeds(t)
	if len(seeds) == 0 {
		t.Fatal("expected non-empty conformance corpus seeds")
	}

	t.Run("yaml_json_wire_format_conversion", func(t *testing.T) {
		altFor := map[schema.WireFormat]schema.WireFormat{
			schema.FormatBootstrapYAML:   schema.FormatBootstrapJSON,
			schema.FormatBootstrapJSON:   schema.FormatBootstrapYAML,
			schema.FormatResourceYAML:    schema.FormatResourceJSON,
			schema.FormatResourceJSON:    schema.FormatResourceYAML,
			schema.FormatXDSSnapshotYAML: schema.FormatXDSSnapshotJSON,
			schema.FormatXDSSnapshotJSON: schema.FormatXDSSnapshotYAML,
		}
		for _, s := range seeds {
			altFmt, ok := altFor[s.format]
			if !ok {
				continue
			}
			envs, _, diags := schema.DecodeWire(s.data, s.format, reg, schema.DefaultDecodeOptions())
			if diag.HasErrors(diags) {
				t.Fatalf("DecodeWire(%s): %v", s.path, diags)
			}
			converted, err := schema.EncodeWire(envs, altFmt, reg)
			if err != nil {
				t.Fatalf("EncodeWire(%s -> %s): %v", s.path, altFmt, err)
			}
			rep, err := equiv.CompareSerialized(s.data, s.format, converted, altFmt, eqOpts)
			if err != nil {
				t.Fatalf("CompareSerialized(%s %s vs %s): %v (seed=0x%X)", s.path, s.format, altFmt, err, mutationSeed)
			}
			if !rep.Equivalent {
				t.Fatalf("false positive on YAML<->JSON conversion for %s: %s (%+v) (seed=0x%X)", s.path, rep.Summary, rep.Differences, mutationSeed)
			}
		}
	})

	t.Run("nondeterministic_proto_and_nested_any_remarshal", func(t *testing.T) {
		for _, s := range seeds {
			orig, _, diags := schema.DecodeWire(s.data, s.format, reg, schema.DefaultDecodeOptions())
			if diag.HasErrors(diags) {
				t.Fatalf("DecodeWire(%s): %v", s.path, diags)
			}
			for trial := 0; trial < 3; trial++ {
				mutated := cloneEnvelopes(orig)
				for _, env := range mutated {
					repackRegisteredAnysNonDeterministic(env.Message.ProtoReflect(), reg)
				}
				rem, ok := remarshalEnvelopesNonDeterministic(mutated)
				if !ok {
					t.Fatalf("remarshal failed for %s", s.path)
				}
				rep, err := equiv.CompareEnvelopes(orig, rem, eqOpts)
				if err != nil {
					t.Fatalf("CompareEnvelopes(%s, trial=%d): %v (seed=0x%X)", s.path, trial, err, mutationSeed)
				}
				if !rep.Equivalent {
					t.Fatalf("false positive on non-deterministic remarshal (%s, trial=%d): %s (%+v) (seed=0x%X)", s.path, trial, rep.Summary, rep.Differences, mutationSeed)
				}
			}
		}
	})

	t.Run("json_map_key_and_overlay_key_reordering", func(t *testing.T) {
		for _, s := range seeds {
			orig, _, diags := schema.DecodeWire(s.data, s.format, reg, schema.DefaultDecodeOptions())
			if diag.HasErrors(diags) {
				t.Fatalf("DecodeWire(%s): %v", s.path, diags)
			}
			// Shuffle UnregisteredAnyOverlay JSON key order.
			mutated := cloneEnvelopes(orig)
			for _, env := range mutated {
				for j := range env.UnregisteredAnys {
					shuffled, err := shuffleJSONObjectKeys(env.UnregisteredAnys[j].RawJSON, rng)
					if err != nil {
						t.Fatalf("shuffle overlay JSON (%s): %v", s.path, err)
					}
					env.UnregisteredAnys[j].RawJSON = shuffled
				}
			}
			rep, err := equiv.CompareEnvelopes(orig, mutated, eqOpts)
			if err != nil || !rep.Equivalent {
				t.Fatalf("false positive on shuffled overlay JSON keys (%s): err=%v rep=%+v (seed=0x%X)", s.path, err, rep, mutationSeed)
			}

			// For JSON wire fixtures, shuffle all JSON object keys across the entire document.
			if s.format.IsJSON() {
				shuffledDoc, err := shuffleJSONObjectKeys(s.data, rng)
				if err != nil {
					t.Fatalf("shuffle JSON doc (%s): %v", s.path, err)
				}
				serRep, serErr := equiv.CompareSerialized(s.data, s.format, shuffledDoc, s.format, eqOpts)
				if serErr != nil || !serRep.Equivalent {
					t.Fatalf("false positive on shuffled JSON document keys (%s): err=%v rep=%+v (seed=0x%X)", s.path, serErr, serRep, mutationSeed)
				}
			}
		}
	})

	t.Run("distinct_unknown_wire_field_tag_reordering", func(t *testing.T) {
		orig := loadGatewayBootstrapEnvelopes(t, reg)
		mut := cloneEnvelopes(orig)

		var u1 []byte
		u1 = protowire.AppendTag(u1, 901, protowire.VarintType)
		u1 = protowire.AppendVarint(u1, 777)
		u1 = protowire.AppendTag(u1, 902, protowire.BytesType)
		u1 = protowire.AppendString(u1, "payload-902")
		u1 = protowire.AppendTag(u1, 903, protowire.Fixed32Type)
		u1 = protowire.AppendFixed32(u1, 0x11223344)

		var u2 []byte
		u2 = protowire.AppendTag(u2, 903, protowire.Fixed32Type)
		u2 = protowire.AppendFixed32(u2, 0x11223344)
		u2 = protowire.AppendTag(u2, 901, protowire.VarintType)
		u2 = protowire.AppendVarint(u2, 777)
		u2 = protowire.AppendTag(u2, 902, protowire.BytesType)
		u2 = protowire.AppendString(u2, "payload-902")

		orig[0].Message.ProtoReflect().SetUnknown(u1)
		mut[0].Message.ProtoReflect().SetUnknown(u2)

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil || !rep.Equivalent {
			t.Fatalf("false positive on distinct unknown field tag reordering: err=%v rep=%+v (seed=0x%X)", err, rep, mutationSeed)
		}
	})

	t.Run("ell_comments_and_whitespace_invariance", func(t *testing.T) {
		ellPath := filepath.Join("..", "conformance", "corpus", "tier_a_edge_cases", "gateway.ell")
		ellBytes, err := os.ReadFile(ellPath)
		if err != nil {
			t.Fatalf("read gateway.ell: %v", err)
		}
		// Inject extra comments and blank lines between lines.
		var decorated strings.Builder
		decorated.WriteString("# injected header comment\n\n")
		for idx, line := range strings.Split(string(ellBytes), "\n") {
			if idx%7 == 0 {
				decorated.WriteString(fmt.Sprintf("# synthetic comment %d\n\n", rng.Intn(10000)))
			}
			decorated.WriteString(line)
			decorated.WriteByte('\n')
		}

		f1, d1 := syntax.Parse("gateway.ell", ellBytes)
		f2, d2 := syntax.Parse("gateway_decorated.ell", []byte(decorated.String()))
		if diag.HasErrors(d1) || diag.HasErrors(d2) {
			t.Fatalf("Parse failed: d1=%v d2=%v", d1, d2)
		}
		cOpts := compiler.CompileOptions{
			Registry:        reg,
			Format:          schema.FormatBootstrapYAML,
			ValidateProto:   true,
			AllowUnresolved: true,
		}
		r1, cd1 := compiler.Compile(ctx, []*syntax.File{f1}, cOpts)
		r2, cd2 := compiler.Compile(ctx, []*syntax.File{f2}, cOpts)
		if diag.HasErrors(cd1) || diag.HasErrors(cd2) {
			t.Fatalf("Compile failed: cd1=%v cd2=%v", cd1, cd2)
		}
		rep, err := equiv.CompareEnvelopes(r1.Envelopes, r2.Envelopes, eqOpts)
		if err != nil || !rep.Equivalent {
			t.Fatalf("false positive on ELL comment/whitespace mutation: err=%v rep=%+v (seed=0x%X)", err, rep, mutationSeed)
		}
	})
}

func unpackHCM(t *testing.T, bs *bootstrapv3.Bootstrap) (*hcmv3.HttpConnectionManager, *listenerv3.Filter) {
	t.Helper()
	nf := bs.StaticResources.Listeners[0].FilterChains[0].Filters[0]
	hcm := &hcmv3.HttpConnectionManager{}
	if err := nf.GetTypedConfig().UnmarshalTo(hcm); err != nil {
		t.Fatalf("unmarshal HCM: %v", err)
	}
	return hcm, nf
}

func repackHCM(t *testing.T, nf *listenerv3.Filter, hcm *hcmv3.HttpConnectionManager) {
	t.Helper()
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(hcm)
	if err != nil {
		t.Fatalf("marshal HCM: %v", err)
	}
	nf.ConfigType = &listenerv3.Filter_TypedConfig{
		TypedConfig: &anypb.Any{
			TypeUrl: "type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager",
			Value:   b,
		},
	}
}

// TestStructuredSemanticMutations verifies ZERO false negatives across every
// semantic mutation operator, checking both Equivalent == false and the exact
// expected DiffKind and path.
func TestStructuredSemanticMutations(t *testing.T) {
	reg := getRegistry(t)
	eqOpts := equiv.DefaultCompareOptions(reg)
	orig := loadGatewayBootstrapEnvelopes(t, reg)

	t.Run("changed_timeout_value", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		bs := mut[0].Message.(*bootstrapv3.Bootstrap)
		bs.StaticResources.Clusters[0].ConnectTimeout = durationpb.New(9_000_000_000)

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffValueChanged, "connect_timeout")
	})

	t.Run("flipped_wrapper_false_to_nil", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		bs := mut[0].Message.(*bootstrapv3.Bootstrap)
		hcm, nf := unpackHCM(t, bs)
		hcm.UseRemoteAddress = nil // was wrapperspb.Bool(false)
		repackHCM(t, nf, hcm)

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffMissingRight, "use_remote_address")
	})

	t.Run("flipped_wrapper_zero_to_nil", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		bs := mut[0].Message.(*bootstrapv3.Bootstrap)
		bs.StaticResources.Clusters[0].CircuitBreakers.Thresholds[0].MaxConnections = nil // was wrapperspb.UInt32(0)

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffMissingRight, "max_connections")
	})

	t.Run("removed_empty_submessage_tls_inspector", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		bs := mut[0].Message.(*bootstrapv3.Bootstrap)
		bs.StaticResources.Listeners[0].ListenerFilters[0].ConfigType = nil

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffMissingRight, "listener_filters[0].typed_config")
	})

	t.Run("swapped_http_filters_order", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		bs := mut[0].Message.(*bootstrapv3.Bootstrap)
		hcm, nf := unpackHCM(t, bs)
		// Swap buffer (0) and router (2) while keeping audit (1) at index 1 so overlay path stays valid.
		hcm.HttpFilters[0], hcm.HttpFilters[2] = hcm.HttpFilters[2], hcm.HttpFilters[0]
		repackHCM(t, nf, hcm)

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffOrderChanged, "http_filters")
	})

	t.Run("swapped_routes_order", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		bs := mut[0].Message.(*bootstrapv3.Bootstrap)
		hcm, nf := unpackHCM(t, bs)
		routes := hcm.GetRouteConfig().VirtualHosts[0].Routes
		routes[0], routes[1] = routes[1], routes[0]
		repackHCM(t, nf, hcm)

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffOrderChanged, "routes")
	})

	t.Run("changed_unregistered_any_overlay_value", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		if len(mut[0].UnregisteredAnys) == 0 {
			t.Fatal("expected UnregisteredAnys in gateway.yaml")
		}
		mut[0].UnregisteredAnys[0].RawJSON = json.RawMessage(`{"mode":"PERMISSIVE","sample_rate":100}`)

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffValueChanged, "http_filters[1].typed_config.mode")
	})

	t.Run("deleted_unregistered_any_overlay_key", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		mut[0].UnregisteredAnys[0].RawJSON = json.RawMessage(`{"mode":"STRICT"}`)

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffMissingRight, "http_filters[1].typed_config.sample_rate")
	})

	t.Run("changed_any_type_url", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		bs := mut[0].Message.(*bootstrapv3.Bootstrap)
		bs.StaticResources.Listeners[0].ListenerFilters[0].ConfigType = &listenerv3.ListenerFilter_TypedConfig{
			TypedConfig: &anypb.Any{
				TypeUrl: "type.googleapis.com/envoy.extensions.filters.listener.http_inspector.v3.HttpInspector",
			},
		}

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffTypeChanged, "listener_filters[0].typed_config")
	})

	t.Run("added_unknown_wire_field", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		var unk []byte
		unk = protowire.AppendTag(unk, 999, protowire.VarintType)
		unk = protowire.AppendVarint(unk, 42)
		mut[0].Message.(*bootstrapv3.Bootstrap).StaticResources.Clusters[0].ProtoReflect().SetUnknown(unk)

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffUnknownField, "__unknown_field__[999]")
	})

	t.Run("changed_oneof_branch_route_match", func(t *testing.T) {
		mut := cloneEnvelopes(orig)
		bs := mut[0].Message.(*bootstrapv3.Bootstrap)
		hcm, nf := unpackHCM(t, bs)
		hcm.GetRouteConfig().VirtualHosts[0].Routes[0].Match.PathSpecifier = &routev3.RouteMatch_Path{Path: "/v1/"}
		repackHCM(t, nf, hcm)

		rep, err := equiv.CompareEnvelopes(orig, mut, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffTypeChanged, "path_specifier")
	})

	t.Run("changed_open_enum_value", func(t *testing.T) {
		left := []*schema.XDSMessage{{
			Message: &clusterv3.Cluster{
				Name:           "c",
				LbPolicy:       clusterv3.Cluster_LbPolicy(99),
				ConnectTimeout: durationpb.New(1_000_000_000),
			},
		}}
		right := []*schema.XDSMessage{{
			Message: &clusterv3.Cluster{
				Name:           "c",
				LbPolicy:       clusterv3.Cluster_LbPolicy(100),
				ConnectTimeout: durationpb.New(1_000_000_000),
			},
		}}
		rep, err := equiv.CompareEnvelopes(left, right, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes: %v", err)
		}
		assertHasDiffKind(t, rep, equiv.DiffValueChanged, "lb_policy")
	})

	t.Run("wrapper_nil_vs_zero_asymmetry_check", func(t *testing.T) {
		left := []*schema.XDSMessage{{
			Message: &clusterv3.Cluster{
				Name: "c",
				CircuitBreakers: &clusterv3.CircuitBreakers{
					Thresholds: []*clusterv3.CircuitBreakers_Thresholds{{
						MaxConnections: nil,
					}},
				},
			},
		}}
		right := []*schema.XDSMessage{{
			Message: &clusterv3.Cluster{
				Name: "c",
				CircuitBreakers: &clusterv3.CircuitBreakers{
					Thresholds: []*clusterv3.CircuitBreakers_Thresholds{{
						MaxConnections: wrapperspb.UInt32(0),
					}},
				},
			},
		}}
		repLR, err := equiv.CompareEnvelopes(left, right, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes(L, R): %v", err)
		}
		assertHasDiffKind(t, repLR, equiv.DiffMissingLeft, "max_connections")

		repRL, err := equiv.CompareEnvelopes(right, left, eqOpts)
		if err != nil {
			t.Fatalf("CompareEnvelopes(R, L): %v", err)
		}
		assertHasDiffKind(t, repRL, equiv.DiffMissingRight, "max_connections")
	})
}

// TestEquivalenceRelationTransitivity verifies Reflexivity, Symmetry, and
// Transitivity (x ≡ y ∧ y ≡ z ⇒ x ≡ z) across equivalence classes built from
// corpus fixtures (original -> remarshaled -> round-tripped C(D(x))).
func TestEquivalenceRelationTransitivity(t *testing.T) {
	reg := getRegistry(t)
	ctx := context.Background()
	eqOpts := equiv.DefaultCompareOptions(reg)
	seeds := loadCorpusWireSeeds(t)

	for _, s := range seeds {
		s := s
		t.Run(filepath.Base(s.path), func(t *testing.T) {
			x, detFmt, decDiags := schema.DecodeWire(s.data, s.format, reg, schema.DefaultDecodeOptions())
			if diag.HasErrors(decDiags) {
				t.Fatalf("DecodeWire: %v", decDiags)
			}

			// y: non-deterministically re-marshaled copy of x.
			y, ok := remarshalEnvelopesNonDeterministic(cloneEnvelopes(x))
			if !ok {
				t.Fatal("remarshal failed")
			}

			// z: full round-trip C(D(x)).
			dOpts := decompiler.DefaultDecompileOptions()
			dOpts.Registry = reg
			dOpts.Format = s.format
			dRes, dDiags := decompiler.Decompile(ctx, s.data, dOpts)
			if diag.HasErrors(dDiags) {
				t.Fatalf("Decompile: %v", dDiags)
			}
			parsed, pDiags := syntax.Parse("trans.ell", dRes.Source)
			if diag.HasErrors(pDiags) {
				t.Fatalf("Parse: %v", pDiags)
			}
			cRes, cDiags := compiler.Compile(ctx, []*syntax.File{parsed}, compiler.CompileOptions{
				Registry:        reg,
				Format:          pairedCompileFormat(detFmt),
				ValidateProto:   false,
				AllowUnresolved: true,
				SkipEncode:      true,
			})
			if diag.HasErrors(cDiags) {
				t.Fatalf("Compile: %v", cDiags)
			}
			z := cRes.Envelopes

			for _, pair := range []struct {
				name string
				a, b []*schema.XDSMessage
			}{
				{"x==x", x, x},
				{"x==y", x, y},
				{"y==x", y, x},
				{"y==z", y, z},
				{"z==y", z, y},
				{"x==z", x, z},
				{"z==x", z, x},
			} {
				rep, err := equiv.CompareEnvelopes(pair.a, pair.b, eqOpts)
				if err != nil || !rep.Equivalent {
					t.Fatalf("equivalence axiom %s failed: err=%v rep=%+v", pair.name, err, rep)
				}
			}
		})
	}
}
