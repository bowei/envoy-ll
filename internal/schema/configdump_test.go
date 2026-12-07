package schema

import (
	"testing"

	bootstrapv3 "github.com/envoyproxy/go-control-plane/envoy/config/bootstrap/v3"
	clusterv3 "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	endpointv3 "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerv3 "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	routev3 "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/diag"
	"google.golang.org/protobuf/proto"
)

func TestConfigDumpExtractionDedupAndOverlayRebasing(t *testing.T) {
	reg, err := NewRegistry(RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	// Comprehensive /config_dump exercising:
	// 1. BootstrapConfigDump with:
	//    - named static listener "l_static" (containing inline route_config "inline_rc" AND unregistered AuditConfig Any)
	//    - TWO distinct unnamed static listeners (port 9001 and port 9002)
	//    - named static cluster "c_static" (containing inline load_assignment "c_static")
	//    - named static secret "s_static"
	// 2. ListenersConfigDump with:
	//    - duplicate named static listener "l_static" (must skip -> W2004)
	//    - duplicate unnamed static listener (port 9001, must skip -> W2004)
	//    - active dynamic listener "l_dyn" (with unregistered DynamicAudit Any that must rebase!)
	//    - warming + draining + error_state dynamic listener (must emit I2002)
	// 3. ClustersConfigDump with:
	//    - duplicate static cluster "c_static" (must skip -> W2004)
	//    - dynamic active cluster "c_dyn"
	//    - dynamic warming cluster (must skip -> I2002)
	// 4. RoutesConfigDump with:
	//    - duplicate inline static route_config "inline_rc" (seenInlineStatic -> must skip -> W2004)
	//    - non-inline static route_config "extra_static_rc" (must keep!)
	//    - dynamic route_config "dyn_rc" (must keep!)
	// 5. EndpointsConfigDump with:
	//    - duplicate inline static endpoint_config "c_static" (seenInlineStatic -> must skip -> W2004)
	//    - dynamic endpoint_config "c_dyn" (must keep!)
	// 6. SecretsConfigDump with:
	//    - duplicate static secret "s_static" (must skip -> W2004)
	//    - dynamic active secret "s_dyn" (must keep!)
	//    - dynamic warming secret (must skip -> I2002)
	configDumpJSON := `{
  "configs": [
    {
      "@type": "type.googleapis.com/envoy.admin.v3.BootstrapConfigDump",
      "bootstrap": {
        "node": { "id": "cd-node", "cluster": "cd-cluster" },
        "admin": {
          "address": { "socket_address": { "address": "127.0.0.1", "port_value": 9901 } }
        },
        "static_resources": {
          "listeners": [
            {
              "name": "l_static",
              "address": { "socket_address": { "address": "0.0.0.0", "port_value": 8080 } },
              "filter_chains": [
                {
                  "filters": [
                    {
                      "name": "envoy.filters.network.http_connection_manager",
                      "typed_config": {
                        "@type": "type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager",
                        "stat_prefix": "ingress",
                        "route_config": {
                          "name": "inline_rc",
                          "virtual_hosts": [
                            { "name": "vh1", "domains": ["*"] }
                          ]
                        },
                        "http_filters": [
                          {
                            "name": "acme.audit",
                            "typed_config": {
                              "@type": "type.googleapis.com/acme.filters.http.audit.v1.AuditConfig",
                              "mode": "STRICT"
                            }
                          },
                          {
                            "name": "envoy.filters.http.router",
                            "typed_config": {
                              "@type": "type.googleapis.com/envoy.extensions.filters.http.router.v3.Router"
                            }
                          }
                        ]
                      }
                    }
                  ]
                }
              ]
            },
            {
              "address": { "socket_address": { "address": "0.0.0.0", "port_value": 9001 } }
            },
            {
              "address": { "socket_address": { "address": "0.0.0.0", "port_value": 9002 } }
            }
          ],
          "clusters": [
            {
              "name": "c_static",
              "type": "STATIC",
              "connect_timeout": "2s",
              "load_assignment": {
                "cluster_name": "c_static",
                "endpoints": [
                  {
                    "lb_endpoints": [
                      {
                        "endpoint": {
                          "address": { "socket_address": { "address": "10.0.0.1", "port_value": 80 } }
                        }
                      }
                    ]
                  }
                ]
              }
            }
          ],
          "secrets": [
            {
              "name": "s_static",
              "generic_secret": {
                "secret": { "inline_string": "[redacted]" }
              }
            }
          ]
        }
      }
    },
    {
      "@type": "type.googleapis.com/envoy.admin.v3.ListenersConfigDump",
      "static_listeners": [
        {
          "listener": {
            "@type": "type.googleapis.com/envoy.config.listener.v3.Listener",
            "name": "l_static",
            "address": { "socket_address": { "address": "0.0.0.0", "port_value": 8080 } }
          }
        },
        {
          "listener": {
            "@type": "type.googleapis.com/envoy.config.listener.v3.Listener",
            "address": { "socket_address": { "address": "0.0.0.0", "port_value": 9001 } }
          }
        }
      ],
      "dynamic_listeners": [
        {
          "name": "l_dyn",
          "active_state": {
            "listener": {
              "@type": "type.googleapis.com/envoy.config.listener.v3.Listener",
              "name": "l_dyn",
              "address": { "socket_address": { "address": "0.0.0.0", "port_value": 8443 } },
              "listener_filters": [
                {
                  "name": "acme.dyn_lf",
                  "typed_config": {
                    "@type": "type.googleapis.com/acme.v1.DynListenerFilter",
                    "level": 7
                  }
                }
              ]
            }
          },
          "warming_state": {
            "listener": {
              "@type": "type.googleapis.com/envoy.config.listener.v3.Listener",
              "name": "l_dyn_warming"
            }
          },
          "draining_state": {
            "listener": {
              "@type": "type.googleapis.com/envoy.config.listener.v3.Listener",
              "name": "l_dyn_draining"
            }
          }
        }
      ]
    },
    {
      "@type": "type.googleapis.com/envoy.admin.v3.ClustersConfigDump",
      "static_clusters": [
        {
          "cluster": {
            "@type": "type.googleapis.com/envoy.config.cluster.v3.Cluster",
            "name": "c_static",
            "type": "STATIC",
            "connect_timeout": "2s"
          }
        }
      ],
      "dynamic_active_clusters": [
        {
          "cluster": {
            "@type": "type.googleapis.com/envoy.config.cluster.v3.Cluster",
            "name": "c_dyn",
            "type": "EDS",
            "connect_timeout": "3s"
          }
        }
      ],
      "dynamic_warming_clusters": [
        {
          "cluster": {
            "@type": "type.googleapis.com/envoy.config.cluster.v3.Cluster",
            "name": "c_warming",
            "type": "EDS"
          }
        }
      ]
    },
    {
      "@type": "type.googleapis.com/envoy.admin.v3.RoutesConfigDump",
      "static_route_configs": [
        {
          "route_config": {
            "@type": "type.googleapis.com/envoy.config.route.v3.RouteConfiguration",
            "name": "inline_rc",
            "virtual_hosts": [
              { "name": "vh1", "domains": ["*"] }
            ]
          }
        },
        {
          "route_config": {
            "@type": "type.googleapis.com/envoy.config.route.v3.RouteConfiguration",
            "name": "extra_static_rc"
          }
        }
      ],
      "dynamic_route_configs": [
        {
          "route_config": {
            "@type": "type.googleapis.com/envoy.config.route.v3.RouteConfiguration",
            "name": "dyn_rc"
          }
        }
      ]
    },
    {
      "@type": "type.googleapis.com/envoy.admin.v3.EndpointsConfigDump",
      "static_endpoint_configs": [
        {
          "endpoint_config": {
            "@type": "type.googleapis.com/envoy.config.endpoint.v3.ClusterLoadAssignment",
            "cluster_name": "c_static",
            "endpoints": [
              {
                "lb_endpoints": [
                  {
                    "endpoint": {
                      "address": { "socket_address": { "address": "10.0.0.1", "port_value": 80 } }
                    }
                  }
                ]
              }
            ]
          }
        }
      ],
      "dynamic_endpoint_configs": [
        {
          "endpoint_config": {
            "@type": "type.googleapis.com/envoy.config.endpoint.v3.ClusterLoadAssignment",
            "cluster_name": "c_dyn"
          }
        }
      ]
    },
    {
      "@type": "type.googleapis.com/envoy.admin.v3.SecretsConfigDump",
      "static_secrets": [
        {
          "name": "s_static",
          "secret": {
            "@type": "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.Secret",
            "name": "s_static",
            "generic_secret": {
              "secret": { "inline_string": "[redacted]" }
            }
          }
        }
      ],
      "dynamic_active_secrets": [
        {
          "name": "s_dyn",
          "secret": {
            "@type": "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.Secret",
            "name": "s_dyn"
          }
        }
      ],
      "dynamic_warming_secrets": [
        {
          "name": "s_warming"
        }
      ]
    }
  ]
}`

	envs, detected, diags := DecodeWire([]byte(configDumpJSON), FormatAuto, reg, DefaultDecodeOptions())
	if diag.HasErrors(diags) {
		t.Fatalf("DecodeWire(config-dump) errors: %v", diags)
	}
	if detected != FormatConfigDump {
		t.Fatalf("detected = %q, want %q", detected, FormatConfigDump)
	}

	// Verify diagnostics include W2003 (unregistered Any), W2004 (dedups), and I2002 (warming/draining skipped).
	if !hasDiagCode(diags, "W2003") {
		t.Errorf("expected W2003 diagnostic")
	}
	if !hasDiagCode(diags, "W2004") {
		t.Errorf("expected W2004 duplicate-static diagnostic")
	}
	if !hasDiagCode(diags, "I2002") {
		t.Errorf("expected I2002 warming/draining skip diagnostic")
	}

	// Expected normalized projection:
	// [0] Bootstrap (static_resources cleared!)
	// [1] Listener "" (unnamed #1)
	// [2] Listener "" (unnamed #2)
	// [3] Listener "l_dyn" (with rebased overlay listener_filters[0].typed_config)
	// [4] Listener "l_static" (with rebased overlay filter_chains[0].filters[0].typed_config.http_filters[0].typed_config)
	// [5] RouteConfiguration "dyn_rc"
	// [6] RouteConfiguration "extra_static_rc"
	// [7] Cluster "c_dyn"
	// [8] Cluster "c_static"
	// [9] ClusterLoadAssignment "c_dyn"
	// [10] Secret "s_dyn"
	// [11] Secret "s_static"
	if len(envs) != 12 {
		for i, e := range envs {
			t.Logf("env[%d]: %s name=%q overlays=%+v", i, e.Message.ProtoReflect().Descriptor().FullName(), extractResourceName(e.Message), e.UnregisteredAnys)
		}
		t.Fatalf("expected 12 normalized envelopes, got %d", len(envs))
	}

	boot, ok := envs[0].Message.(*bootstrapv3.Bootstrap)
	if !ok {
		t.Fatalf("envs[0] is %T, want *bootstrapv3.Bootstrap", envs[0].Message)
	}
	if boot.StaticResources != nil {
		t.Errorf("expected Bootstrap.StaticResources to be cleared, got %+v", boot.StaticResources)
	}
	if boot.Node.GetId() != "cd-node" || boot.Admin == nil {
		t.Errorf("Bootstrap node/admin not preserved: %+v", boot)
	}

	// Verify both unnamed listeners were preserved (not collapsed to 1!).
	l0 := envs[1].Message.(*listenerv3.Listener)
	l1 := envs[2].Message.(*listenerv3.Listener)
	if l0.Name != "" || l1.Name != "" {
		t.Errorf("expected two unnamed listeners at [1],[2], got %q and %q", l0.Name, l1.Name)
	}
	p0 := l0.Address.GetSocketAddress().GetPortValue()
	p1 := l1.Address.GetSocketAddress().GetPortValue()
	if !((p0 == 9001 && p1 == 9002) || (p0 == 9002 && p1 == 9001)) {
		t.Errorf("unnamed listener ports = (%d, %d), want {9001, 9002}", p0, p1)
	}

	// Verify rebased overlay paths relative to each extracted listener root.
	lDyn := envs[3]
	if lDyn.Message.(*listenerv3.Listener).Name != "l_dyn" {
		t.Fatalf("envs[3] = %q, want l_dyn", lDyn.Message.(*listenerv3.Listener).Name)
	}
	if len(lDyn.UnregisteredAnys) != 1 || lDyn.UnregisteredAnys[0].ProtoPath != "listener_filters[0].typed_config" {
		t.Errorf("l_dyn rebased overlays = %+v, want listener_filters[0].typed_config", lDyn.UnregisteredAnys)
	}

	lStatic := envs[4]
	if lStatic.Message.(*listenerv3.Listener).Name != "l_static" {
		t.Fatalf("envs[4] = %q, want l_static", lStatic.Message.(*listenerv3.Listener).Name)
	}
	if len(lStatic.UnregisteredAnys) != 1 || lStatic.UnregisteredAnys[0].ProtoPath != "filter_chains[0].filters[0].typed_config.http_filters[0].typed_config" {
		t.Errorf("l_static rebased overlays = %+v", lStatic.UnregisteredAnys)
	}

	// Verify deterministic kind ordering for remaining items.
	if envs[5].Message.(*routev3.RouteConfiguration).Name != "dyn_rc" ||
		envs[6].Message.(*routev3.RouteConfiguration).Name != "extra_static_rc" ||
		envs[7].Message.(*clusterv3.Cluster).Name != "c_dyn" ||
		envs[8].Message.(*clusterv3.Cluster).Name != "c_static" ||
		envs[9].Message.(*endpointv3.ClusterLoadAssignment).ClusterName != "c_dyn" ||
		envs[10].Message.(*tlsv3.Secret).Name != "s_dyn" ||
		envs[11].Message.(*tlsv3.Secret).Name != "s_static" {
		t.Errorf("canonical resource ordering mismatch")
	}

	// Verify round-trip of normalized projection via EncodeWire(FormatResourceYAML) -> DecodeWire(FormatResourceYAML).
	resYAML, err := EncodeWire(envs, FormatResourceYAML, reg)
	if err != nil {
		t.Fatalf("EncodeWire(FormatResourceYAML) on config-dump projection: %v", err)
	}
	redecoded, _, reDiags := DecodeWire(resYAML, FormatResourceYAML, reg, DefaultDecodeOptions())
	if diag.HasErrors(reDiags) {
		t.Fatalf("re-DecodeWire(FormatResourceYAML) errors: %v", reDiags)
	}
	if len(redecoded) != len(envs) {
		t.Fatalf("redecoded len = %d, want %d", len(redecoded), len(envs))
	}
	for i := range envs {
		if !proto.Equal(envs[i].Message, redecoded[i].Message) {
			t.Errorf("config-dump round-trip mismatch at envelope %d", i)
		}
	}

	// Verify IncludeStatic=false returns only dynamic resources (no Bootstrap!).
	dynOnly, _, dynDiags := DecodeWire([]byte(configDumpJSON), FormatConfigDump, reg, DecodeOptions{IncludeStatic: false, IncludeDynamic: true})
	if diag.HasErrors(dynDiags) {
		t.Fatalf("IncludeStatic=false errors: %v", dynDiags)
	}
	// Expect 5 dynamic resources: l_dyn, dyn_rc, c_dyn, c_dyn (EDS), s_dyn.
	if len(dynOnly) != 5 {
		t.Fatalf("dynamic-only len = %d, want 5", len(dynOnly))
	}
}
