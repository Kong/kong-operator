package translator

import (
	"strings"
	"testing"

	"github.com/blang/semver/v4"
	"github.com/go-logr/zapr"
	"github.com/kong/go-kong/kong"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/failures"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/kongstate"
	mgrconsts "github.com/kong/kong-operator/v2/ingress-controller/internal/manager/consts"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/store"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/util/builder"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

func TestIngressRulesFromTLSRoutes(t *testing.T) {
	tlsRouteTypeMeta := gwtypes.TLSRouteTypeMeta
	kongVersionNotSupportingWildcardSNI := semver.MustParse("3.4.3")
	kongVersionSupportingWildcardSNI := semver.MustParse("3.7.0")

	mustCreateResourceFailure := func(message string, causingObjects ...client.Object) failures.ResourceFailure {
		failure, err := failures.NewResourceFailure(message, causingObjects...)
		require.NoError(t, err)
		return failure
	}

	tlsRouteExactHostname := &gwtypes.TLSRoute{
		TypeMeta:  tlsRouteTypeMeta,
		Namespace: "default",
		Name:      "tlsroute-1",
		Spec: gwtypes.TLSRouteSpec{
			Hostnames: []gwtypes.Hostname{
				"foo.com",
				"bar.com",
			},
			Rules: []gwtypes.TLSRouteRule{
				{
					BackendRefs: []gwtypes.BackendRef{
						builder.NewBackendRef("service1").WithPort(80).Build(),
						builder.NewBackendRef("service2").WithPort(443).Build(),
					},
				},
			},
		},
	}

	tlsRouteWildcardHostname := &gwtypes.TLSRoute{
		TypeMeta:  tlsRouteTypeMeta,
		Namespace: "default",
		Name:      "tlsroute-1",
		Spec: gwtypes.TLSRouteSpec{
			Hostnames: []gwtypes.Hostname{
				"*.foo.com",
			},
			Rules: []gwtypes.TLSRouteRule{
				{
					BackendRefs: []gwtypes.BackendRef{
						builder.NewBackendRef("service1").WithPort(80).Build(),
					},
				},
			},
		},
	}

	testCases := []struct {
		name                    string
		kongVersion             semver.Version
		expressionRoutesEnabled bool
		tlsRoutes               []*gwtypes.TLSRoute
		services                []*corev1.Service
		expectedKongServices    []kongstate.Service
		expectedKongRoutes      map[string][]kongstate.Route
		expectedFailures        []failures.ResourceFailure
	}{
		{
			name:                    "tlsroute with single rule and exact hostnames",
			kongVersion:             kongVersionNotSupportingWildcardSNI,
			expressionRoutesEnabled: true,
			tlsRoutes:               []*gwtypes.TLSRoute{tlsRouteExactHostname},
			// After https://github.com/Kong/kubernetes-ingress-controller/pull/5392
			// is merged the backendRef will be checked for existence in the store
			// so we need to add them here.
			services: []*corev1.Service{
				{
					Namespace: "default",
					Name:      "service1",
				},
				{
					Namespace: "default",
					Name:      "service2",
				},
			},
			expectedKongServices: []kongstate.Service{
				{
					Name: new("tlsroute.default.tlsroute-1.0"),
					Backends: []kongstate.ServiceBackend{
						builder.NewKongstateServiceBackend("service1").
							WithNamespace("default").
							WithPortNumber(80).
							MustBuild(), builder.NewKongstateServiceBackend("service2").WithPortNumber(443).MustBuild(),
					},
				},
			},
			expectedKongRoutes: map[string][]kongstate.Route{
				"tlsroute.default.tlsroute-1.0": {
					{
						Name:             new("tlsroute.default.tlsroute-1.0.0"),
						Expression:       new(`(tls.sni == "foo.com") || (tls.sni == "bar.com")`),
						PreserveHost:     new(true),
						Protocols:        kong.StringSlice("tls"),
						ExpressionRoutes: true,
					},
				},
			},
		},
		{
			name:        "tlsroute with wildcard hostname on Kong version not supporting it",
			kongVersion: kongVersionNotSupportingWildcardSNI,
			tlsRoutes:   []*gwtypes.TLSRoute{tlsRouteWildcardHostname},
			services: []*corev1.Service{
				{
					Namespace: "default",
					Name:      "service1",
				},
			},
			expectedFailures: []failures.ResourceFailure{
				mustCreateResourceFailure("wildcard TLS SNIs are not supported in TLSRoute with Kong versions below 3.7.0", tlsRouteWildcardHostname),
			},
		},
		{
			name:                    "tlsroute with wildcard hostname on Kong version supporting it",
			kongVersion:             kongVersionSupportingWildcardSNI,
			expressionRoutesEnabled: true,
			tlsRoutes:               []*gwtypes.TLSRoute{tlsRouteWildcardHostname},
			services: []*corev1.Service{
				{
					Namespace: "default",
					Name:      "service1",
				},
			},
			expectedKongServices: []kongstate.Service{
				{
					Name: new("tlsroute.default.tlsroute-1.0"),
					Backends: []kongstate.ServiceBackend{
						builder.NewKongstateServiceBackend("service1").
							WithNamespace("default").
							WithPortNumber(80).
							MustBuild(),
					},
				},
			},
			expectedKongRoutes: map[string][]kongstate.Route{
				"tlsroute.default.tlsroute-1.0": {
					{
						Name:             new("tlsroute.default.tlsroute-1.0.0"),
						Expression:       new(`tls.sni =^ ".foo.com"`),
						PreserveHost:     new(true),
						Protocols:        kong.StringSlice("tls"),
						ExpressionRoutes: true,
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fakestore, err := store.NewFakeStore(store.FakeObjects{
				TLSRoutes: tc.tlsRoutes,
				Services:  tc.services,
			})
			require.NoError(t, err)
			translator := mustNewTranslator(t, fakestore)
			translator.kongVersion = tc.kongVersion
			translator.featureFlags.ExpressionRoutes = tc.expressionRoutesEnabled

			failureCollector := failures.NewResourceFailuresCollector(zapr.NewLogger(zap.NewNop()))
			translator.failuresCollector = failureCollector

			result := translator.ingressRulesFromTLSRoutes()
			// check services
			require.Len(t, result.ServiceNameToServices, len(tc.expectedKongServices),
				"should have expected number of services")
			for _, expectedKongService := range tc.expectedKongServices {
				kongService, ok := result.ServiceNameToServices[*expectedKongService.Name]
				require.Truef(t, ok, "should find service %s", expectedKongService.Name)
				require.Equal(t, expectedKongService.Backends, kongService.Backends)
				// check routes
				expectedKongRoutes := tc.expectedKongRoutes[*kongService.Name]
				require.Len(t, kongService.Routes, len(expectedKongRoutes))

				kongRouteNameToRoute := lo.SliceToMap(kongService.Routes, func(r kongstate.Route) (string, kongstate.Route) {
					return *r.Name, r
				})
				for _, expectedRoute := range expectedKongRoutes {
					routeName := expectedRoute.Name
					r, ok := kongRouteNameToRoute[*routeName]
					require.Truef(t, ok, "should find route %s", *routeName)
					require.Equal(t, expectedRoute.Expression, r.Expression)
					require.Equal(t, expectedRoute.Protocols, r.Protocols)
				}
			}
			// check translation failures
			translationFailures := failureCollector.PopResourceFailures()
			require.Len(t, translationFailures, len(tc.expectedFailures))
			for _, expectedTranslationFailure := range tc.expectedFailures {
				expectedFailureMessage := expectedTranslationFailure.Message()
				require.True(t, lo.ContainsBy(translationFailures, func(failure failures.ResourceFailure) bool {
					return strings.Contains(failure.Message(), expectedFailureMessage)
				}))
			}
		})
	}
}

func TestIngressRulesFromTLSRoutes_ModeByListenerHostname(t *testing.T) {
	tlsListener := func(name, hostname string, mode gatewayv1.TLSModeType) gwtypes.Listener {
		return builder.NewListener(name).WithPort(443).TLS().WithHostname(hostname).
			WithTLSConfig(&gwtypes.GatewayTLSConfig{Mode: new(mode)}).Build()
	}
	terminateAndPassthrough := []gwtypes.Listener{
		tlsListener("term", "t.example.com", gwtypes.TLSModeTerminate),
		tlsListener("pass", "p.example.com", gwtypes.TLSModePassthrough),
	}
	accepted := []metav1.Condition{{
		Type:   string(gwtypes.RouteConditionAccepted),
		Status: metav1.ConditionTrue,
	}}
	parentStatus := func(kind gwtypes.Kind, sectionName *gwtypes.SectionName) gwtypes.RouteParentStatus {
		return gwtypes.RouteParentStatus{
			ControllerName: mgrconsts.GetControllerName(),
			ParentRef:      gwtypes.ParentReference{Kind: new(kind), Name: "gw", SectionName: sectionName},
			Conditions:     accepted,
		}
	}
	route := func(hostnames []gwtypes.Hostname, parent gwtypes.RouteParentStatus) *gwtypes.TLSRoute {
		return &gwtypes.TLSRoute{
			TypeMeta:  gwtypes.TLSRouteTypeMeta,
			Namespace: "default", Name: "r",
			Spec: gwtypes.TLSRouteSpec{
				Hostnames:       hostnames,
				CommonRouteSpec: gwtypes.CommonRouteSpec{ParentRefs: []gwtypes.ParentReference{parent.ParentRef}},
				Rules: []gwtypes.TLSRouteRule{{
					BackendRefs: []gwtypes.BackendRef{builder.NewBackendRef("service1").WithPort(80).Build()},
				}},
			},
			Status: gwtypes.TLSRouteStatus{RouteStatus: gwtypes.RouteStatus{Parents: []gwtypes.RouteParentStatus{parent}}},
		}
	}
	gateway := func(listeners []gwtypes.Listener) *gwtypes.Gateway {
		return &gwtypes.Gateway{
			TypeMeta:  gwtypes.V1GatewayTypeMeta,
			Namespace: "default", Name: "gw",
			Spec: gwtypes.GatewaySpec{
				AllowedListeners: &gwtypes.AllowedListeners{
					Namespaces: &gwtypes.ListenerNamespaces{From: new(gwtypes.NamespacesFromAll)},
				},
				Listeners: listeners,
			},
		}
	}
	set := func(listeners []gwtypes.Listener) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			TypeMeta:  gwtypes.ListenerSetTypeMeta,
			Namespace: "default", Name: "gw", Generation: 1,
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{Name: "gw"},
				Listeners: lo.Map(listeners, func(l gwtypes.Listener, _ int) gwtypes.ListenerEntry {
					return gwtypes.ListenerEntry(l)
				}),
			},
			Status: gwtypes.ListenerSetStatus{Conditions: []metav1.Condition{{
				Type:               string(gwtypes.ListenerSetConditionAccepted),
				Status:             metav1.ConditionTrue,
				ObservedGeneration: 1,
			}}},
		}
	}
	service := []*corev1.Service{{Namespace: "default", Name: "service1"}}

	run := func(t *testing.T, objects store.FakeObjects) map[string]kongstate.Route {
		t.Helper()
		storer, err := store.NewFakeStore(objects)
		require.NoError(t, err)
		tr := mustNewTranslator(t, storer)
		tr.failuresCollector = failures.NewResourceFailuresCollector(zapr.NewLogger(zap.NewNop()))
		ir := tr.ingressRulesFromTLSRoutes()
		routes := map[string]kongstate.Route{}
		for _, svc := range ir.ServiceNameToServices {
			for _, r := range svc.Routes {
				routes[*r.Name] = r
			}
		}
		return routes
	}

	t.Run("hostnames split by the mode of the listener they reach", func(t *testing.T) {
		got := run(t, store.FakeObjects{
			Gateways:  []*gwtypes.Gateway{gateway(terminateAndPassthrough)},
			TLSRoutes: []*gwtypes.TLSRoute{route([]gwtypes.Hostname{"t.example.com", "p.example.com"}, parentStatus(gwtypes.KindGateway, nil))},
			Services:  service,
		})
		require.Len(t, got, 2)
		require.Equal(t, kong.StringSlice("tls"), got["tlsroute.default.r.0.0"].Protocols)
		require.Equal(t, kong.StringSlice("t.example.com"), got["tlsroute.default.r.0.0"].SNIs)
		require.Equal(t, kong.StringSlice("tls_passthrough"), got["tlsroute.default.r.0.1"].Protocols)
		require.Equal(t, kong.StringSlice("p.example.com"), got["tlsroute.default.r.0.1"].SNIs)
	})

	t.Run("sectionName pins the mode for every hostname", func(t *testing.T) {
		got := run(t, store.FakeObjects{
			Gateways:  []*gwtypes.Gateway{gateway(terminateAndPassthrough)},
			TLSRoutes: []*gwtypes.TLSRoute{route([]gwtypes.Hostname{"t.example.com", "p.example.com"}, parentStatus(gwtypes.KindGateway, new(gwtypes.SectionName("pass"))))},
			Services:  service,
		})
		require.Len(t, got, 1)
		require.Equal(t, kong.StringSlice("tls_passthrough"), got["tlsroute.default.r.0.0"].Protocols)
		require.Equal(t, kong.StringSlice("t.example.com", "p.example.com"), got["tlsroute.default.r.0.0"].SNIs)
	})

	t.Run("a ListenerSet parent splits the hostnames the same way", func(t *testing.T) {
		got := run(t, store.FakeObjects{
			Gateways:     []*gwtypes.Gateway{gateway(terminateAndPassthrough)},
			ListenerSets: []*gwtypes.ListenerSet{set(terminateAndPassthrough)},
			TLSRoutes:    []*gwtypes.TLSRoute{route([]gwtypes.Hostname{"t.example.com", "p.example.com"}, parentStatus(gwtypes.KindListenerSet, nil))},
			Services:     service,
		})
		require.Len(t, got, 2)
		require.Equal(t, kong.StringSlice("tls"), got["tlsroute.default.r.0.0"].Protocols)
		require.Equal(t, kong.StringSlice("tls_passthrough"), got["tlsroute.default.r.0.1"].Protocols)
	})

	t.Run("an exact hostname beats a wildcard listener", func(t *testing.T) {
		got := run(t, store.FakeObjects{
			Gateways: []*gwtypes.Gateway{gateway([]gwtypes.Listener{
				tlsListener("term", "t.example.com", gwtypes.TLSModeTerminate),
				tlsListener("pass", "*.example.com", gwtypes.TLSModePassthrough),
			})},
			TLSRoutes: []*gwtypes.TLSRoute{route([]gwtypes.Hostname{"t.example.com"}, parentStatus(gwtypes.KindGateway, nil))},
			Services:  service,
		})
		require.Len(t, got, 1)
		require.Equal(t, kong.StringSlice("tls"), got["tlsroute.default.r.0.0"].Protocols)
	})

	t.Run("the longer wildcard listener wins", func(t *testing.T) {
		got := run(t, store.FakeObjects{
			Gateways: []*gwtypes.Gateway{gateway([]gwtypes.Listener{
				tlsListener("term", "*.sub.example.com", gwtypes.TLSModeTerminate),
				tlsListener("pass", "*.example.com", gwtypes.TLSModePassthrough),
			})},
			TLSRoutes: []*gwtypes.TLSRoute{route([]gwtypes.Hostname{"a.sub.example.com"}, parentStatus(gwtypes.KindGateway, nil))},
			Services:  service,
		})
		require.Len(t, got, 1)
		require.Equal(t, kong.StringSlice("tls"), got["tlsroute.default.r.0.0"].Protocols)
	})

	t.Run("a Gateway with only a passthrough listener keeps a single route", func(t *testing.T) {
		got := run(t, store.FakeObjects{
			Gateways: []*gwtypes.Gateway{gateway([]gwtypes.Listener{
				tlsListener("pass", "p.example.com", gwtypes.TLSModePassthrough),
			})},
			TLSRoutes: []*gwtypes.TLSRoute{route([]gwtypes.Hostname{"t.example.com", "p.example.com"}, parentStatus(gwtypes.KindGateway, nil))},
			Services:  service,
		})
		require.Len(t, got, 1)
		require.Equal(t, kong.StringSlice("tls_passthrough"), got["tlsroute.default.r.0.0"].Protocols)
		require.Equal(t, kong.StringSlice("t.example.com", "p.example.com"), got["tlsroute.default.r.0.0"].SNIs)
	})
}
