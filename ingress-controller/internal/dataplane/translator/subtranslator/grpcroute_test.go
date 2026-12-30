package subtranslator

import (
	"testing"

	"github.com/kong/go-kong/kong"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/kongstate"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/store"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/util"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

var grpcRouteGVK = schema.GroupVersionKind{
	Group:   "gateway.networking.k8s.io",
	Version: "v1",
	Kind:    "GRPCRoute",
}

var grpcRouteTypeMeta = metav1.TypeMeta{
	Kind:       "GRPCRoute",
	APIVersion: "gateway.networking.k8s.io/v1",
}

func makeTestGRPCRoute(
	name string, namespace string, annotations map[string]string,
	hostnames []string,
	rules []gwtypes.GRPCRouteRule,
	parentRef []gwtypes.ParentReference,
) *gwtypes.GRPCRoute {
	return &gwtypes.GRPCRoute{
		Kind:        "GRPCRoute",
		APIVersion:  "gateway.networking.k8s.io/v1",
		Name:        name,
		Namespace:   namespace,
		Annotations: annotations,
		Spec: gwtypes.GRPCRouteSpec{
			Hostnames: lo.Map(hostnames, func(h string, _ int) gwtypes.Hostname {
				return gwtypes.Hostname(h)
			}),
			Rules: rules,
			CommonRouteSpec: gwtypes.CommonRouteSpec{
				ParentRefs: parentRef,
			},
		},
	}
}

func TestGenerateKongRoutesFromGRPCRouteRule(t *testing.T) {
	testCases := []struct {
		name           string
		objectName     string
		annotations    map[string]string
		hostnames      []string
		rule           gwtypes.GRPCRouteRule
		expectedRoutes []kongstate.Route
		parentRef      []gwtypes.ParentReference
		storer         store.Storer
	}{
		{
			name:        "single match without hostname",
			objectName:  "single-match",
			annotations: map[string]string{},
			rule: gwtypes.GRPCRouteRule{
				Matches: []gwtypes.GRPCRouteMatch{
					{
						Method: &gwtypes.GRPCMethodMatch{
							Service: new("service0"),
							Method:  nil,
						},
						Headers: []gwtypes.GRPCHeaderMatch{
							{
								Name:  gwtypes.GRPCHeaderName("X-Foo"),
								Value: "Bar",
							},
						},
					},
				},
			},
			expectedRoutes: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:             "single-match",
						Namespace:        "default",
						Annotations:      map[string]string{},
						GroupVersionKind: grpcRouteGVK,
					},
					Name:      new("grpcroute.default.single-match.0.0"),
					Protocols: kong.StringSlice("grpc", "grpcs"),
					Paths:     kong.StringSlice("~/service0/"),
					Headers: map[string][]string{
						"X-Foo": {"Bar"},
					},
					Tags: kong.StringSlice(
						"k8s-name:single-match",
						"k8s-namespace:default",
						"k8s-kind:GRPCRoute",
						"k8s-group:gateway.networking.k8s.io",
						"k8s-version:v1",
					),
				},
			},
		},
		{
			name:        "single match with hostname",
			objectName:  "single-match-with-hostname",
			annotations: map[string]string{},
			hostnames:   []string{"foo.com", "*.foo.com"},
			rule: gwtypes.GRPCRouteRule{
				Matches: []gwtypes.GRPCRouteMatch{
					{
						Method: &gwtypes.GRPCMethodMatch{
							Service: new("service0"),
							Method:  new("method0"),
						},
					},
				},
			},
			expectedRoutes: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:             "single-match-with-hostname",
						Namespace:        "default",
						Annotations:      map[string]string{},
						GroupVersionKind: grpcRouteGVK,
					},

					Name:      new("grpcroute.default.single-match-with-hostname.0.0"),
					Protocols: kong.StringSlice("grpc", "grpcs"),
					Paths:     kong.StringSlice("~/service0/method0$"),
					Hosts:     kong.StringSlice("foo.com", "*.foo.com"),
					Headers:   map[string][]string{},
					Tags: kong.StringSlice(
						"k8s-name:single-match-with-hostname",
						"k8s-namespace:default",
						"k8s-kind:GRPCRoute",
						"k8s-group:gateway.networking.k8s.io",
						"k8s-version:v1",
					),
				},
			},
		},
		{
			name:       "multiple matches without hostname",
			objectName: "multiple-matches",
			rule: gwtypes.GRPCRouteRule{
				Matches: []gwtypes.GRPCRouteMatch{
					{
						Method: &gwtypes.GRPCMethodMatch{
							Service: nil,
							Method:  new("method0"),
						},
						Headers: []gwtypes.GRPCHeaderMatch{
							{
								Name:  "Version",
								Value: "2",
							},
							{
								Name:  "Client",
								Value: "kong-test",
							},
						},
					},
					{
						Method: &gwtypes.GRPCMethodMatch{
							Type:    new(gwtypes.GRPCMethodMatchRegularExpression),
							Service: new("v[012]"),
						},
					},
				},
			},
			expectedRoutes: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:             "multiple-matches",
						Namespace:        "default",
						GroupVersionKind: grpcRouteGVK,
					},
					Name:      new("grpcroute.default.multiple-matches.0.0"),
					Protocols: kong.StringSlice("grpc", "grpcs"),
					Paths:     kong.StringSlice("~/.+/method0$"),
					Headers: map[string][]string{
						"Version": {"2"},
						"Client":  {"kong-test"},
					},
					Tags: kong.StringSlice(
						"k8s-name:multiple-matches",
						"k8s-namespace:default",
						"k8s-kind:GRPCRoute",
						"k8s-group:gateway.networking.k8s.io",
						"k8s-version:v1",
					),
				},
				{
					Ingress: util.K8sObjectInfo{
						Name:             "multiple-matches",
						Namespace:        "default",
						GroupVersionKind: grpcRouteGVK,
					},
					Name:      new("grpcroute.default.multiple-matches.0.1"),
					Protocols: kong.StringSlice("grpc", "grpcs"),
					Paths:     kong.StringSlice("~/v[012]/.+"),
					Headers:   map[string][]string{},
					Tags: kong.StringSlice(
						"k8s-name:multiple-matches",
						"k8s-namespace:default",
						"k8s-kind:GRPCRoute",
						"k8s-group:gateway.networking.k8s.io",
						"k8s-version:v1",
					),
				},
			},
		},
		{
			name:       "multiple exact method matches with overlapping method names",
			objectName: "overlapping-exact-methods",
			rule: gwtypes.GRPCRouteRule{
				Matches: []gwtypes.GRPCRouteMatch{
					{
						Method: &gwtypes.GRPCMethodMatch{
							Service: new("gateway_api_conformance.echo_basic.grpcecho.GrpcEcho"),
							Method:  new("Echo"),
						},
					},
					{
						Method: &gwtypes.GRPCMethodMatch{
							Service: new("gateway_api_conformance.echo_basic.grpcecho.GrpcEcho"),
							Method:  new("EchoTwo"),
						},
					},
				},
			},
			expectedRoutes: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:             "overlapping-exact-methods",
						Namespace:        "default",
						GroupVersionKind: grpcRouteGVK,
					},
					Name:      new("grpcroute.default.overlapping-exact-methods.0.0"),
					Protocols: kong.StringSlice("grpc", "grpcs"),
					Paths:     kong.StringSlice("~/gateway_api_conformance\\.echo_basic\\.grpcecho\\.GrpcEcho/Echo$"),
					Headers:   map[string][]string{},
					Tags: kong.StringSlice(
						"k8s-name:overlapping-exact-methods",
						"k8s-namespace:default",
						"k8s-kind:GRPCRoute",
						"k8s-group:gateway.networking.k8s.io",
						"k8s-version:v1",
					),
				},
				{
					Ingress: util.K8sObjectInfo{
						Name:             "overlapping-exact-methods",
						Namespace:        "default",
						GroupVersionKind: grpcRouteGVK,
					},
					Name:      new("grpcroute.default.overlapping-exact-methods.0.1"),
					Protocols: kong.StringSlice("grpc", "grpcs"),
					Paths:     kong.StringSlice("~/gateway_api_conformance\\.echo_basic\\.grpcecho\\.GrpcEcho/EchoTwo$"),
					Headers:   map[string][]string{},
					Tags: kong.StringSlice(
						"k8s-name:overlapping-exact-methods",
						"k8s-namespace:default",
						"k8s-kind:GRPCRoute",
						"k8s-group:gateway.networking.k8s.io",
						"k8s-version:v1",
					),
				},
			},
		},
		{
			name:        "single hostname, no matches",
			objectName:  "hostname-only",
			annotations: map[string]string{},
			hostnames:   []string{"foo.com"},
			rule:        gwtypes.GRPCRouteRule{},
			expectedRoutes: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:             "hostname-only",
						Namespace:        "default",
						Annotations:      map[string]string{},
						GroupVersionKind: grpcRouteGVK,
					},
					Name:      new("grpcroute.default.hostname-only.0.0"),
					Protocols: kong.StringSlice("grpc", "grpcs"),
					Hosts:     kong.StringSlice("foo.com"),
					Tags: kong.StringSlice(
						"k8s-name:hostname-only",
						"k8s-namespace:default",
						"k8s-kind:GRPCRoute",
						"k8s-group:gateway.networking.k8s.io",
						"k8s-version:v1",
					),
				},
			},
		},
		{
			name:        "single no hostnames, no matches",
			objectName:  "catch-all",
			annotations: map[string]string{},
			rule:        gwtypes.GRPCRouteRule{},
			expectedRoutes: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:             "catch-all",
						Namespace:        "default",
						Annotations:      map[string]string{},
						GroupVersionKind: grpcRouteGVK,
					},
					Name:      new("grpcroute.default.catch-all.0.0"),
					Protocols: kong.StringSlice("grpc", "grpcs"),
					Tags: kong.StringSlice(
						"k8s-name:catch-all",
						"k8s-namespace:default",
						"k8s-kind:GRPCRoute",
						"k8s-group:gateway.networking.k8s.io",
						"k8s-version:v1",
					),
					Paths: kong.StringSlice("/"),
				},
			},
		},
		{
			name:        "no match with hostname from gateway",
			objectName:  "hostname-from-gateway",
			annotations: map[string]string{},
			rule:        gwtypes.GRPCRouteRule{},
			expectedRoutes: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:             "hostname-from-gateway",
						Namespace:        "default",
						Annotations:      map[string]string{},
						GroupVersionKind: grpcRouteGVK,
					},
					Name:      new("grpcroute.default.hostname-from-gateway.0.0"),
					Hosts:     kong.StringSlice("bar.com"),
					Protocols: kong.StringSlice("grpc", "grpcs"),
					Tags: kong.StringSlice(
						"k8s-name:hostname-from-gateway",
						"k8s-namespace:default",
						"k8s-kind:GRPCRoute",
						"k8s-group:gateway.networking.k8s.io",
						"k8s-version:v1",
					),
				},
			},
			parentRef: []gwtypes.ParentReference{
				{
					Name:        "gateway",
					Namespace:   new(gwtypes.Namespace("default")),
					SectionName: new(gwtypes.SectionName("listener-1")),
				},
			},
			storer: lo.Must(store.NewFakeStore(store.FakeObjects{
				Gateways: []*gwtypes.Gateway{
					{
						Name:       "gateway",
						Namespace:  "default",
						Kind:       "Gateway",
						APIVersion: "gateway.networking.k8s.io/v1",
						Spec: gwtypes.GatewaySpec{
							Listeners: []gwtypes.Listener{
								{
									Name:     "listener-1",
									Hostname: new(gwtypes.Hostname("bar.com")),
								},
							},
						},
					},
				},
			})),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			grpcroute := makeTestGRPCRoute(tc.objectName, "default", tc.annotations, tc.hostnames, []gwtypes.GRPCRouteRule{tc.rule}, tc.parentRef)
			routes := GenerateKongRoutesFromGRPCRouteRule(grpcroute, 0, tc.storer)
			require.Equal(t, tc.expectedRoutes, routes)
		})
	}
}

func TestGetGRPCRouteHostnamesAsSliceOfStringPointers(t *testing.T) {
	for _, tC := range []struct {
		name      string
		grpcroute *gwtypes.GRPCRoute
		expected  []*string
	}{
		{
			name: "single hostname",
			grpcroute: &gwtypes.GRPCRoute{
				Spec: gwtypes.GRPCRouteSpec{
					Hostnames: []gwtypes.Hostname{"example.com"},
				},
			},
			expected: []*string{
				new("example.com"),
			},
		},
		{
			name: "multiple hostnames",
			grpcroute: &gwtypes.GRPCRoute{
				Spec: gwtypes.GRPCRouteSpec{
					Hostnames: []gwtypes.Hostname{"example.com", "api.example.com"},
				},
			},
			expected: []*string{
				new("example.com"),
				new("api.example.com"),
			},
		},
		{
			name:      "nil hostnames",
			grpcroute: &gwtypes.GRPCRoute{},
			expected:  nil,
		},
	} {
		t.Run(tC.name, func(t *testing.T) {
			storer := lo.Must(store.NewFakeStore(store.FakeObjects{}))
			result := getGRPCRouteHostnamesAsSliceOfStringPointers(tC.grpcroute, storer)
			require.Equal(t, tC.expected, result)
		})
	}
}

func TestGetEffectiveHostnamesForGRPCRoute_ListenerSet(t *testing.T) {
	gw := &gwtypes.Gateway{
		TypeMeta:  gwtypes.V1GatewayTypeMeta,
		Namespace: "infra", Name: "shared",
		Spec: gwtypes.GatewaySpec{
			AllowedListeners: &gwtypes.AllowedListeners{
				Namespaces: &gwtypes.ListenerNamespaces{From: new(gwtypes.NamespacesFromAll)},
			},
			Listeners: []gwtypes.Listener{{Name: "gw-http", Protocol: gwtypes.HTTPProtocolType}},
		},
	}
	set := &gwtypes.ListenerSet{
		TypeMeta:  gwtypes.ListenerSetTypeMeta,
		Namespace: "team-a", Name: "ls", Generation: 1,
		Spec: gwtypes.ListenerSetSpec{
			ParentRef: gwtypes.ParentGatewayReference{Name: "shared", Namespace: new(gwtypes.Namespace("infra"))},
			Listeners: []gwtypes.ListenerEntry{
				{Name: "grpc", Protocol: gwtypes.HTTPSProtocolType, Hostname: new(gwtypes.Hostname("set.example.com"))},
				{Name: "grpc-other", Protocol: gwtypes.HTTPSProtocolType, Hostname: new(gwtypes.Hostname("other.example.com"))},
			},
		},
		Status: gwtypes.ListenerSetStatus{
			Conditions: []metav1.Condition{{
				Type:               string(gwtypes.ListenerSetConditionAccepted),
				Status:             metav1.ConditionTrue,
				ObservedGeneration: 1,
			}},
		},
	}
	storer, err := store.NewFakeStore(store.FakeObjects{
		Gateways:     []*gwtypes.Gateway{gw},
		ListenerSets: []*gwtypes.ListenerSet{set},
	})
	require.NoError(t, err)

	route := &gwtypes.GRPCRoute{
		Namespace: "team-a", Name: "grpc",
		Spec: gwtypes.GRPCRouteSpec{
			CommonRouteSpec: gwtypes.CommonRouteSpec{
				ParentRefs: []gwtypes.ParentReference{{
					Kind:        new(gwtypes.KindListenerSet),
					Name:        "ls",
					SectionName: new(gwtypes.SectionName("grpc")),
				}},
			},
		},
	}

	require.Equal(t, []gwtypes.Hostname{"set.example.com"}, getEffectiveHostnamesForGRPCRoute(route, storer))
}
