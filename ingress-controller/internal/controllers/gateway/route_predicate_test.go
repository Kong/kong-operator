package gateway

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/samber/mo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers"
	"github.com/kong/kong-operator/v2/ingress-controller/pkg/manager/scheme"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

func TestIsRouteAttachedToReconciledGateway(t *testing.T) {
	type httpRouteTestCase struct {
		name      string
		objects   []client.Object
		route     *gwtypes.HTTPRoute
		gatewayNN controllers.OptionalNamespacedName
		// listenerSetEnabled tells whether ListenerSet parentRefs are resolved.
		listenerSetEnabled bool
		// watched is the set of namespaces the cache watches. Nil means all.
		watched        sets.Set[string]
		expectedResult bool
	}

	kongGWClass := &gwtypes.GatewayClass{
		Name: "kong",
		Spec: gwtypes.GatewayClassSpec{
			ControllerName: "konghq.com/kic-gateway-controller",
		},
	}

	anotherGWClass := &gwtypes.GatewayClass{
		Name: "another",
		Spec: gwtypes.GatewayClassSpec{
			ControllerName: "another",
		},
	}

	kongGW := &gwtypes.Gateway{
		Name:      "kong",
		Namespace: "default",
		Spec: gwtypes.GatewaySpec{
			GatewayClassName: "kong",
		},
	}

	anotherGW := &gwtypes.Gateway{
		Name:      "another",
		Namespace: "default",
		Spec: gwtypes.GatewaySpec{
			GatewayClassName: "another",
		},
	}

	sharedGW := &gwtypes.Gateway{
		Name:      "shared",
		Namespace: "infra",
		Spec: gwtypes.GatewaySpec{
			GatewayClassName: "kong",
		},
	}
	sharedGatewayNN := controllers.NewOptionalNamespacedName(mo.Some(
		k8stypes.NamespacedName{Namespace: "infra", Name: "shared"},
	))
	newListenerSet := func(gatewayName string) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			Name:      "ls",
			Namespace: "team-a",
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{
					Name:      gwtypes.ObjectName(gatewayName),
					Namespace: new(gwtypes.Namespace("infra")),
				},
			},
		}
	}
	listenerSetRoute := &gwtypes.HTTPRoute{
		Name:      "ls-httproute",
		Namespace: "team-a",
		Spec: gwtypes.HTTPRouteSpec{
			CommonRouteSpec: gwtypes.CommonRouteSpec{
				ParentRefs: []gwtypes.ParentReference{
					{
						Group: new(gwtypes.V1Group),
						Kind:  new(gwtypes.KindListenerSet),
						Name:  gwtypes.ObjectName("ls"),
					},
				},
			},
		},
	}

	httpRouteTestCases := []httpRouteTestCase{
		{
			name:               "ListenerSet parent ref whose set targets the specified gateway",
			objects:            []client.Object{newListenerSet("shared")},
			route:              listenerSetRoute,
			gatewayNN:          sharedGatewayNN,
			listenerSetEnabled: true,
			expectedResult:     true,
		},
		{
			name:               "ListenerSet parent ref whose set targets another gateway",
			objects:            []client.Object{newListenerSet("other")},
			route:              listenerSetRoute,
			gatewayNN:          sharedGatewayNN,
			listenerSetEnabled: true,
			expectedResult:     false,
		},
		{
			name:               "ListenerSet parent ref with ListenerSet support disabled",
			objects:            []client.Object{newListenerSet("shared")},
			route:              listenerSetRoute,
			gatewayNN:          sharedGatewayNN,
			listenerSetEnabled: false,
			expectedResult:     false,
		},
		{
			name:               "ListenerSet parent ref whose set targets a gateway with expected class",
			objects:            []client.Object{newListenerSet("shared"), sharedGW, kongGWClass},
			route:              listenerSetRoute,
			listenerSetEnabled: true,
			expectedResult:     true,
		},
		{
			name: "ListenerSet parent ref whose set targets a gateway with another class",
			objects: []client.Object{newListenerSet("shared"), anotherGWClass, &gwtypes.Gateway{
				Name:      "shared",
				Namespace: "infra",
				Spec:      gwtypes.GatewaySpec{GatewayClassName: "another"},
			}},
			route:              listenerSetRoute,
			listenerSetEnabled: true,
			expectedResult:     false,
		},
		{
			name: "single parent ref to gateway with expected class",
			objects: []client.Object{
				kongGW,
				kongGWClass,
			},
			route: &gwtypes.HTTPRoute{
				Name:      "kong-httproute",
				Namespace: "default",
				Spec: gwtypes.HTTPRouteSpec{
					CommonRouteSpec: gwtypes.CommonRouteSpec{
						ParentRefs: []gwtypes.ParentReference{
							{
								Group:     new(gwtypes.V1Group),
								Kind:      new(gwtypes.Kind("Gateway")),
								Namespace: new(gwtypes.Namespace("default")),
								Name:      gwtypes.ObjectName("kong"),
							},
						},
					},
				},
			},
			expectedResult: true,
		},
		{
			name: "single parent ref to gateway with another class",
			objects: []client.Object{
				anotherGW,
				anotherGWClass,
			},
			route: &gwtypes.HTTPRoute{
				Name:      "kong-httproute",
				Namespace: "default",
				Spec: gwtypes.HTTPRouteSpec{
					CommonRouteSpec: gwtypes.CommonRouteSpec{
						ParentRefs: []gwtypes.ParentReference{
							{
								Group:     new(gwtypes.V1Group),
								Kind:      new(gwtypes.Kind("Gateway")),
								Namespace: new(gwtypes.Namespace("default")),
								Name:      gwtypes.ObjectName("another"),
							},
						},
					},
				},
			},
			expectedResult: false,
		},
		{
			name: "single parent ref to specified gateway",
			objects: []client.Object{
				anotherGW,
				anotherGWClass,
			},
			gatewayNN: controllers.NewOptionalNamespacedName(mo.Some(
				k8stypes.NamespacedName{
					Namespace: "default",
					Name:      "another",
				},
			)),
			route: &gwtypes.HTTPRoute{
				Name:      "kong-httproute",
				Namespace: "default",
				Spec: gwtypes.HTTPRouteSpec{
					CommonRouteSpec: gwtypes.CommonRouteSpec{
						ParentRefs: []gwtypes.ParentReference{
							{
								Group: new(gwtypes.V1Group),
								Kind:  new(gwtypes.Kind("Gateway")),
								Name:  gwtypes.ObjectName("another"),
							},
						},
					},
				},
			},
			expectedResult: true,
		},
		{
			name: "parent ref with an empty group is the core group, not the specified Gateway",
			objects: []client.Object{
				anotherGW,
				anotherGWClass,
			},
			gatewayNN: controllers.NewOptionalNamespacedName(mo.Some(
				k8stypes.NamespacedName{
					Namespace: "default",
					Name:      "another",
				},
			)),
			route: &gwtypes.HTTPRoute{
				Name:      "kong-httproute",
				Namespace: "default",
				Spec: gwtypes.HTTPRouteSpec{
					CommonRouteSpec: gwtypes.CommonRouteSpec{
						ParentRefs: []gwtypes.ParentReference{
							{
								Group: new(gwtypes.Group("")),
								Kind:  new(gwtypes.Kind("Gateway")),
								Name:  gwtypes.ObjectName("another"),
							},
						},
					},
				},
			},
			expectedResult: false,
		},
		{
			name: "multiple parent refs with one pointing to reconciled gateway",
			objects: []client.Object{
				kongGW,
				kongGWClass,
			},
			route: &gwtypes.HTTPRoute{
				Name:      "kong-httproute",
				Namespace: "default",
				Spec: gwtypes.HTTPRouteSpec{
					CommonRouteSpec: gwtypes.CommonRouteSpec{
						ParentRefs: []gwtypes.ParentReference{
							{
								Kind: new(gwtypes.Kind("Service")),
								Name: gwtypes.ObjectName("kuma"),
							},
							{
								Group: new(gwtypes.V1Group),
								Kind:  new(gwtypes.Kind("Gateway")),
								Name:  gwtypes.ObjectName("kong"),
							},
						},
					},
				},
			},
			expectedResult: true,
		},
		{
			name: "parent ref pointing to non-exist gateway",
			route: &gwtypes.HTTPRoute{
				Name:      "kong-httproute",
				Namespace: "default",
				Spec: gwtypes.HTTPRouteSpec{
					CommonRouteSpec: gwtypes.CommonRouteSpec{
						ParentRefs: []gwtypes.ParentReference{
							{
								Group: new(gwtypes.V1Group),
								Kind:  new(gwtypes.Kind("Gateway")),
								Name:  gwtypes.ObjectName("non-exist"),
							},
						},
					},
				},
			},
			expectedResult: true,
		},
		{
			name:    "Gateway parent ref in an unwatched namespace is not attached",
			objects: []client.Object{kongGW, kongGWClass},
			route: &gwtypes.HTTPRoute{
				Name:      "kong-httproute",
				Namespace: "default",
				Spec: gwtypes.HTTPRouteSpec{
					CommonRouteSpec: gwtypes.CommonRouteSpec{
						ParentRefs: []gwtypes.ParentReference{
							{
								Group: new(gwtypes.V1Group),
								Kind:  new(gwtypes.Kind("Gateway")),
								Name:  gwtypes.ObjectName("kong"),
							},
						},
					},
				},
			},
			watched:        sets.New("other"),
			expectedResult: false,
		},
		{
			name:               "ListenerSet whose Gateway namespace is unwatched is not attached",
			objects:            []client.Object{newListenerSet("shared")},
			route:              listenerSetRoute,
			listenerSetEnabled: true,
			watched:            sets.New("team-a"),
			expectedResult:     false,
		},
	}

	for _, tc := range httpRouteTestCases {
		cl := fakeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(tc.objects...).Build()
		t.Run(tc.name, func(t *testing.T) {
			logger := logr.Discard()
			result := IsRouteAttachedToReconciledGateway[*gwtypes.HTTPRoute](cl, logger, tc.gatewayNN, tc.listenerSetEnabled, tc.watched, tc.route)
			require.Equal(t, tc.expectedResult, result)
		},
		)
	}
}

func TestRouteHasKongParentStatus(t *testing.T) {
	gwNamespace := gwtypes.Namespace("default")
	otherNamespace := gwtypes.Namespace("other-ns")

	testCases := []struct {
		name      string
		route     *gwtypes.HTTPRoute
		gatewayNN controllers.OptionalNamespacedName
		expected  bool
	}{
		{
			name: "no gatewayNN set, route has our controller status - returns true",
			route: &gwtypes.HTTPRoute{
				Name:      "test-route",
				Namespace: "default",
				Status: gwtypes.HTTPRouteStatus{
					RouteStatus: gwtypes.RouteStatus{
						Parents: []gwtypes.RouteParentStatus{
							{
								ControllerName: GetControllerName(),
								ParentRef: gwtypes.ParentReference{
									Name:      "gateway-a",
									Namespace: &gwNamespace,
								},
							},
						},
					},
				},
			},
			expected: true,
		},
		{
			name: "no gatewayNN set, route has another controller status - returns false",
			route: &gwtypes.HTTPRoute{
				Name:      "test-route",
				Namespace: "default",
				Status: gwtypes.HTTPRouteStatus{
					RouteStatus: gwtypes.RouteStatus{
						Parents: []gwtypes.RouteParentStatus{
							{
								ControllerName: "another-controller",
								ParentRef: gwtypes.ParentReference{
									Name:      "gateway-a",
									Namespace: &gwNamespace,
								},
							},
						},
					},
				},
			},
			expected: false,
		},
		{
			name: "gatewayNN set, route has matching gateway status - returns true",
			route: &gwtypes.HTTPRoute{
				Name:      "test-route",
				Namespace: "default",
				Status: gwtypes.HTTPRouteStatus{
					RouteStatus: gwtypes.RouteStatus{
						Parents: []gwtypes.RouteParentStatus{
							{
								ControllerName: GetControllerName(),
								ParentRef: gwtypes.ParentReference{
									Name:      "gateway-a",
									Namespace: &gwNamespace,
								},
							},
						},
					},
				},
			},
			gatewayNN: controllers.NewOptionalNamespacedName(mo.Some(k8stypes.NamespacedName{
				Namespace: "default",
				Name:      "gateway-a",
			})),
			expected: true,
		},
		{
			name: "gatewayNN set, route has status for different gateway - returns false",
			route: &gwtypes.HTTPRoute{
				Name:      "test-route",
				Namespace: "default",
				Status: gwtypes.HTTPRouteStatus{
					RouteStatus: gwtypes.RouteStatus{
						Parents: []gwtypes.RouteParentStatus{
							{
								ControllerName: GetControllerName(),
								ParentRef: gwtypes.ParentReference{
									Name:      "gateway-b",
									Namespace: &otherNamespace,
								},
							},
						},
					},
				},
			},
			gatewayNN: controllers.NewOptionalNamespacedName(mo.Some(k8stypes.NamespacedName{
				Namespace: "default",
				Name:      "gateway-a",
			})),
			expected: false,
		},
		{
			name: "gatewayNN set, route has status for matching and non-matching gateways - returns true",
			route: &gwtypes.HTTPRoute{
				Name:      "test-route",
				Namespace: "default",
				Status: gwtypes.HTTPRouteStatus{
					RouteStatus: gwtypes.RouteStatus{
						Parents: []gwtypes.RouteParentStatus{
							{
								ControllerName: GetControllerName(),
								ParentRef: gwtypes.ParentReference{
									Name:      "gateway-other",
									Namespace: &gwNamespace,
								},
							},
							{
								ControllerName: GetControllerName(),
								ParentRef: gwtypes.ParentReference{
									Name:      "gateway-a",
									Namespace: &gwNamespace,
								},
							},
						},
					},
				},
			},
			gatewayNN: controllers.NewOptionalNamespacedName(mo.Some(k8stypes.NamespacedName{
				Namespace: "default",
				Name:      "gateway-a",
			})),
			expected: true,
		},
		{
			name: "gatewayNN set, parentRef namespace nil defaults to route namespace - returns true",
			route: &gwtypes.HTTPRoute{
				Name:      "test-route",
				Namespace: "default",
				Status: gwtypes.HTTPRouteStatus{
					RouteStatus: gwtypes.RouteStatus{
						Parents: []gwtypes.RouteParentStatus{
							{
								ControllerName: GetControllerName(),
								ParentRef: gwtypes.ParentReference{
									Name: "gateway-a",
									// Namespace is nil, defaults to route's namespace
								},
							},
						},
					},
				},
			},
			gatewayNN: controllers.NewOptionalNamespacedName(mo.Some(k8stypes.NamespacedName{
				Namespace: "default",
				Name:      "gateway-a",
			})),
			expected: true,
		},
		{
			name: "gatewayNN set, our ListenerSet status - returns true",
			route: &gwtypes.HTTPRoute{
				Name:      "test-route",
				Namespace: "default",
				Status: gwtypes.HTTPRouteStatus{
					RouteStatus: gwtypes.RouteStatus{
						Parents: []gwtypes.RouteParentStatus{
							{
								ControllerName: GetControllerName(),
								ParentRef: gwtypes.ParentReference{
									Kind: new(gwtypes.KindListenerSet),
									Name: "ls",
								},
							},
						},
					},
				},
			},
			gatewayNN: controllers.NewOptionalNamespacedName(mo.Some(k8stypes.NamespacedName{
				Namespace: "default",
				Name:      "gateway-a",
			})),
			expected: true,
		},
		{
			name: "gatewayNN set, foreign ListenerSet status - returns false",
			route: &gwtypes.HTTPRoute{
				Name:      "test-route",
				Namespace: "default",
				Status: gwtypes.HTTPRouteStatus{
					RouteStatus: gwtypes.RouteStatus{
						Parents: []gwtypes.RouteParentStatus{
							{
								ControllerName: "example.com/other-controller",
								ParentRef: gwtypes.ParentReference{
									Kind: new(gwtypes.KindListenerSet),
									Name: "ls",
								},
							},
						},
					},
				},
			},
			gatewayNN: controllers.NewOptionalNamespacedName(mo.Some(k8stypes.NamespacedName{
				Namespace: "default",
				Name:      "gateway-a",
			})),
			expected: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := routeHasKongParentStatus[*gwtypes.HTTPRoute](tc.route, tc.gatewayNN)
			assert.Equal(t, tc.expected, result)
		})
	}
}
