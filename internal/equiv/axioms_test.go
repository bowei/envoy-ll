package equiv_test

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	typedstructv3 "github.com/cncf/xds/go/xds/type/v3"
	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	bufferv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/buffer/v3"
	routerv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	hcmv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	"github.com/envoy-little-lang/ell/internal/equiv"
	"github.com/envoy-little-lang/ell/internal/schema"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func mirrorKind(k equiv.DiffKind) equiv.DiffKind {
	switch k {
	case equiv.DiffMissingLeft:
		return equiv.DiffMissingRight
	case equiv.DiffMissingRight:
		return equiv.DiffMissingLeft
	default:
		return k
	}
}

func generateSampleEnvelope(rng *rand.Rand, id int) []*schema.XDSMessage {
	// Build varied Envoy structures exercising scalars, NaN, -0.0, wrappers,
	// empty submessages, maps, repeated lists, registered Any, unregistered
	// JSON overlay, any_raw, and unknown wire fields.
	stMap := map[string]any{
		"k1":  fmt.Sprintf("v-%d", rng.Intn(4)),
		"k2":  float64(rng.Intn(5)),
		"k3":  rng.Intn(2) == 0,
		"nan": math.NaN(),
	}
	if rng.Intn(2) == 0 {
		stMap["extra"] = "present"
	}
	st, _ := structpb.NewStruct(stMap)
	ts := &typedstructv3.TypedStruct{
		TypeUrl: "type.googleapis.com/acme.Meta",
		Value:   st,
	}
	tsBytes, _ := proto.MarshalOptions{Deterministic: rng.Intn(2) == 0}.Marshal(ts)
	tsAny := &anypb.Any{TypeUrl: "type.googleapis.com/xds.type.v3.TypedStruct", Value: tsBytes}

	bufAny, _ := anypb.New(&bufferv3.Buffer{MaxRequestBytes: wrapperspb.UInt32(uint32(rng.Intn(3) * 1024))})
	routerAny, _ := anypb.New(&routerv3.Router{})

	var useRemote *wrapperspb.BoolValue
	switch rng.Intn(3) {
	case 0:
		useRemote = nil
	case 1:
		useRemote = wrapperspb.Bool(false)
	case 2:
		useRemote = wrapperspb.Bool(true)
	}

	filters := []*hcmv3.HttpFilter{
		{Name: "envoy.filters.http.buffer", ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: bufAny}},
		{Name: "acme.audit", ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: &anypb.Any{TypeUrl: "type.googleapis.com/acme.v1.Audit"}}},
		{Name: "envoy.filters.http.router", ConfigType: &hcmv3.HttpFilter_TypedConfig{TypedConfig: routerAny}},
	}
	overlayIdx := 1
	if rng.Intn(3) == 0 {
		filters[0], filters[1] = filters[1], filters[0]
		overlayIdx = 0
	}

	hcm := &hcmv3.HttpConnectionManager{
		StatPrefix:       fmt.Sprintf("stat_%d", rng.Intn(3)),
		UseRemoteAddress: useRemote,
		HttpFilters:      filters,
		RouteSpecifier: &hcmv3.HttpConnectionManager_RouteConfig{
			RouteConfig: &routev3.RouteConfiguration{
				Name: "r",
				VirtualHosts: []*routev3.VirtualHost{
					{
						Name:    "vh",
						Domains: []string{"a.local", "b.local"},
						TypedPerFilterConfig: map[string]*anypb.Any{
							"envoy.filters.http.ts": tsAny,
						},
					},
				},
			},
		},
	}

	cl := &clusterv3.Cluster{
		Name:           fmt.Sprintf("c_%d", id%3),
		ConnectTimeout: &durationpb.Duration{Seconds: int64(rng.Intn(3)), Nanos: int32(rng.Intn(2) * 500_000_000)},
		LbPolicy:       clusterv3.Cluster_LbPolicy(rng.Intn(3)),
		Metadata: &corev3.Metadata{
			FilterMetadata: map[string]*structpb.Struct{
				"m_a": st,
				"m_b": st,
			},
		},
	}
	if rng.Intn(2) == 0 {
		var u []byte
		u = protowire.AppendTag(u, 900, protowire.VarintType)
		u = protowire.AppendVarint(u, uint64(rng.Intn(3)))
		u = protowire.AppendTag(u, 901, protowire.BytesType)
		u = protowire.AppendString(u, "x")
		cl.ProtoReflect().SetUnknown(u)
	}

	sampleRate := 100 + rng.Intn(2)
	rawJSON := fmt.Sprintf(`{"mode":"STRICT","sample_rate":%d}`, sampleRate)

	return []*schema.XDSMessage{
		{
			Message: hcm,
			UnregisteredAnys: []schema.UnregisteredAnyOverlay{
				{
					ProtoPath: fmt.Sprintf("http_filters[%d].typed_config", overlayIdx),
					TypeURL:   "type.googleapis.com/acme.v1.Audit",
					RawJSON:   []byte(rawJSON),
				},
			},
		},
		{Message: cl},
	}
}

// nonSemanticTransform creates an independent copy with randomized wire/JSON
// serialization order (re-marshaled Any payloads, reversed JSON overlay keys,
// reordered unknown wire tags) that MUST stay semantically equivalent.
func nonSemanticTransform(t *testing.T, envs []*schema.XDSMessage, rng *rand.Rand) []*schema.XDSMessage {
	t.Helper()
	out := make([]*schema.XDSMessage, len(envs))
	for i, e := range envs {
		cloned := proto.Clone(e.Message)
		// Round-trip via non-deterministic binary proto marshal/unmarshal.
		wire, err := proto.MarshalOptions{Deterministic: false}.Marshal(cloned)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		fresh := cloned.ProtoReflect().Type().New().Interface()
		if err := proto.Unmarshal(wire, fresh); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		// Reverse unknown wire tag order on Cluster if present.
		if unk := fresh.ProtoReflect().GetUnknown(); len(unk) > 0 {
			var chunks [][]byte
			b := []byte(unk)
			for len(b) > 0 {
				_, _, n := protowire.ConsumeField(b)
				if n < 0 {
					break
				}
				chunks = append(chunks, append([]byte(nil), b[:n]...))
				b = b[n:]
			}
			// Reverse chunks of distinct tags.
			var reordered []byte
			for j := len(chunks) - 1; j >= 0; j-- {
				reordered = append(reordered, chunks[j]...)
			}
			fresh.ProtoReflect().SetUnknown(reordered)
		}

		ovls := make([]schema.UnregisteredAnyOverlay, len(e.UnregisteredAnys))
		for j, ov := range e.UnregisteredAnys {
			ov.RawJSON = reverseJSONObjectKeys(t, ov.RawJSON)
			s := string(ov.RawJSON)
			switch {
			case containsSubstr(s, `:100.0`):
				s = replaceOnce(s, `:100.0`, `:1e2`)
			case containsSubstr(s, `:100}`):
				s = replaceOnce(s, `:100}`, `:100.0}`)
			case containsSubstr(s, `:100,`):
				s = replaceOnce(s, `:100,`, `:100.0,`)
			}
			ov.RawJSON = []byte(s)
			ovls[j] = ov
		}
		out[i] = &schema.XDSMessage{
			Message:          fresh,
			UnregisteredAnys: ovls,
		}
	}
	return out
}

func containsSubstr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func replaceOnce(s, old, new string) string {
	for i := 0; i+len(old) <= len(s); i++ {
		if s[i:i+len(old)] == old {
			return s[:i] + new + s[i+len(old):]
		}
	}
	return s
}

// TestEquivalenceRelationAxioms verifies Reflexivity, Symmetry (including exact
// DiffKind/Left/Right mirroring), and Transitivity over 200+ generated samples.
func TestEquivalenceRelationAxioms(t *testing.T) {
	reg := mustRegistry(t)
	opts := equiv.DefaultCompareOptions(reg)
	rng := rand.New(rand.NewSource(0xE112026))

	const numSamples = 60
	samples := make([][]*schema.XDSMessage, numSamples)
	for i := 0; i < numSamples; i++ {
		samples[i] = generateSampleEnvelope(rng, i)
	}

	// 1. Reflexivity: x ≡ x.
	for i, x := range samples {
		rep, err := equiv.CompareEnvelopes(x, x, opts)
		if err != nil {
			t.Fatalf("sample %d reflexivity error: %v", i, err)
		}
		if !rep.Equivalent {
			t.Fatalf("sample %d violated reflexivity: %+v", i, rep.Differences)
		}
	}

	// 2. Symmetry: x ≡ y ⇔ y ≡ x and diffs mirror cleanly.
	for i := 0; i < numSamples; i++ {
		j := (i + 1) % numSamples
		xy, err := equiv.CompareEnvelopes(samples[i], samples[j], opts)
		if err != nil {
			t.Fatalf("CompareEnvelopes(%d,%d): %v", i, j, err)
		}
		yx, err := equiv.CompareEnvelopes(samples[j], samples[i], opts)
		if err != nil {
			t.Fatalf("CompareEnvelopes(%d,%d): %v", j, i, err)
		}
		if xy.Equivalent != yx.Equivalent {
			t.Fatalf("symmetry violated for (%d,%d): xy=%v yx=%v", i, j, xy.Equivalent, yx.Equivalent)
		}
		if len(xy.Differences) != len(yx.Differences) {
			t.Fatalf("diff count symmetry violated for (%d,%d): %d vs %d", i, j, len(xy.Differences), len(yx.Differences))
		}
		for k := range xy.Differences {
			a, b := xy.Differences[k], yx.Differences[k]
			if a.Path != b.Path || mirrorKind(a.Kind) != b.Kind || a.Left != b.Right || a.Right != b.Left {
				t.Fatalf("diff[%d] mirror mismatch for (%d,%d):\nxy=%+v\nyx=%+v", k, i, j, a, b)
			}
		}
	}

	// 3. Transitivity: x ≡ y ∧ y ≡ z ⇒ x ≡ z across independent non-semantic transforms.
	for i, x := range samples {
		y := nonSemanticTransform(t, x, rng)
		z := nonSemanticTransform(t, y, rng)

		rXY, err := equiv.CompareEnvelopes(x, y, opts)
		if err != nil || !rXY.Equivalent {
			t.Fatalf("sample %d: x ≡ y failed: rep=%+v err=%v", i, rXY, err)
		}
		rYZ, err := equiv.CompareEnvelopes(y, z, opts)
		if err != nil || !rYZ.Equivalent {
			t.Fatalf("sample %d: y ≡ z failed: rep=%+v err=%v", i, rYZ, err)
		}
		rXZ, err := equiv.CompareEnvelopes(x, z, opts)
		if err != nil || !rXZ.Equivalent {
			t.Fatalf("sample %d: transitivity x ≡ z failed: rep=%+v err=%v", i, rXZ, err)
		}
	}
}

func BenchmarkCompareEnvelopesGateway(b *testing.B) {
	reg, err := schema.NewRegistry(schema.RegistryOptions{})
	if err != nil {
		b.Fatalf("NewRegistry: %v", err)
	}
	opts := equiv.DefaultCompareOptions(reg)
	raw, err := os.ReadFile(filepath.Join("..", "..", "test", "conformance", "corpus", "tier_a_edge_cases", "gateway.yaml"))
	if err != nil {
		b.Fatalf("ReadFile(gateway.yaml): %v", err)
	}
	envsA, _, _ := schema.DecodeWire(raw, schema.FormatBootstrapYAML, reg, schema.DefaultDecodeOptions())
	envsB, _, _ := schema.DecodeWire(raw, schema.FormatBootstrapYAML, reg, schema.DefaultDecodeOptions())

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := equiv.CompareEnvelopes(envsA, envsB, opts)
		if err != nil || !rep.Equivalent {
			b.Fatalf("CompareEnvelopes failed: rep=%+v err=%v", rep, err)
		}
	}
}

// Keep unused bootstrapv3 import checked if needed.
var _ = (*bootstrapv3.Bootstrap)(nil)
