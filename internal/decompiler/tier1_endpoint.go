package decompiler

import (
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	"github.com/envoy-little-lang/ell/internal/ir"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func (l *liftContext) liftEndpoints(cla *endpointv3.ClusterLoadAssignment, protoPath string) *ir.EndpointsSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(cla)
	out := &ir.EndpointsSpec{}

	if cla.ClusterName != "" {
		ft.markByName("cluster_name")
		out.ClusterName = cla.ClusterName
	}

	if len(cla.Endpoints) > 0 {
		ft.markByName("endpoints")
		for i, loc := range cla.Endpoints {
			if loc == nil {
				continue
			}
			out.Localities = append(out.Localities, l.liftLocalityEndpoints(loc, joinIndexPath(protoPath, "endpoints", i)))
		}
	}

	if cla.Policy != nil {
		ft.markByName("policy")
		out.Policy = l.liftTypedMessage(cla.Policy.ProtoReflect(), "", joinProtoPath(protoPath, "policy"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftLocalityEndpoints(loc *endpointv3.LocalityLbEndpoints, protoPath string) *ir.LocalityEndpointsSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(loc)
	out := &ir.LocalityEndpointsSpec{}

	if lcl := loc.GetLocality(); lcl != nil {
		lclPath := joinProtoPath(protoPath, "locality")
		lclFT := newFieldTracker(lcl)
		if !lclFT.hasUnknownBytes() {
			ft.markByName("locality")
			if lcl.Region != "" {
				lclFT.markByName("region")
				out.Region = lcl.Region
			}
			if lcl.Zone != "" {
				lclFT.markByName("zone")
				out.Zone = lcl.Zone
			}
			if lcl.SubZone != "" {
				lclFT.markByName("sub_zone")
				out.SubZone = lcl.SubZone
			}
			if residual := lclFT.collectResidualEntries(l, lclPath); len(residual) > 0 {
				appendNestedResidual(l, &out.Passthrough, loc.ProtoReflect().Descriptor().FullName(), "locality", residual)
			}
		}
	}

	if len(loc.LbEndpoints) > 0 {
		ft.markByName("lb_endpoints")
		for i, ep := range loc.LbEndpoints {
			if ep == nil {
				continue
			}
			out.Endpoints = append(out.Endpoints, l.liftLbEndpoint(ep, joinIndexPath(protoPath, "lb_endpoints", i)))
		}
	}

	if loc.Priority != 0 {
		ft.markByName("priority")
		out.Priority = loc.Priority
	}

	if loc.LoadBalancingWeight != nil {
		ft.markByName("load_balancing_weight")
		out.LoadBalancingWeight = liftUint32Ptr(loc.LoadBalancingWeight)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftLbEndpoint(lb *endpointv3.LbEndpoint, protoPath string) *ir.EndpointSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(lb)
	out := &ir.EndpointSpec{}

	// Flattened inner Endpoint submessage (host_identifier oneof).
	if epWrapper, ok := lb.HostIdentifier.(*endpointv3.LbEndpoint_Endpoint); ok && epWrapper.Endpoint != nil {
		ep := epWrapper.Endpoint
		epPath := joinProtoPath(protoPath, "endpoint")
		epFT := newFieldTracker(ep)
		if !epFT.hasUnknownBytes() {
			ft.markByName("endpoint")
			if ep.Address != nil {
				epFT.markByName("address")
				out.Address = l.liftAddress(ep.Address, joinProtoPath(epPath, "address"))
			}
			if ep.Hostname != "" {
				epFT.markByName("hostname")
				out.Hostname = ep.Hostname
			}
			if residual := epFT.collectResidualEntries(l, epPath); len(residual) > 0 {
				appendNestedResidual(l, &out.Passthrough, lb.ProtoReflect().Descriptor().FullName(), "endpoint", residual)
			}
		}
	}

	if lb.HealthStatus != corev3.HealthStatus_UNKNOWN {
		ft.markByName("health_status")
		name, _ := enumValueNameOrOpen(lb.HealthStatus.Descriptor(), protoreflect.EnumNumber(lb.HealthStatus))
		out.HealthStatus = name
	}

	if lb.LoadBalancingWeight != nil {
		ft.markByName("load_balancing_weight")
		out.Weight = liftUint32Ptr(lb.LoadBalancingWeight)
	}

	if lb.Metadata != nil {
		if mdObj, ok := tryLiftSimpleCoreMetadata(lb.Metadata); ok {
			ft.markByName("metadata")
			out.Metadata = mdObj
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}
