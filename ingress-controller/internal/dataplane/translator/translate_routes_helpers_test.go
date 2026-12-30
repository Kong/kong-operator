package translator

import (
	"testing"

	"github.com/kong/go-kong/kong"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/kongstate"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/store"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/util"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

func TestGenerateKongRoutesFromRouteRule_TCP(t *testing.T) {
	testCases := []struct {
		name      string
		route     *gwtypes.TCPRoute
		gwPorts   []gwtypes.PortNumber
		routeRule gwtypes.TCPRouteRule
		expected  []kongstate.Route
	}{
		{
			name: "TCPRoute gets translated correctly to kong.Route",
			route: &gwtypes.TCPRoute{
				Name:      "mytcproute-name",
				Namespace: "mynamespace",
			},
			gwPorts: []gwtypes.PortNumber{8080},
			routeRule: gwtypes.TCPRouteRule{
				BackendRefs: []gwtypes.BackendRef{
					{
						Port: new(gwtypes.PortNumber(1234)),
					},
				},
			},
			expected: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:      "mytcproute-name",
						Namespace: "mynamespace",
					},
					Name: new("tcproute.mynamespace.mytcproute-name.0.0"),
					Destinations: []*kong.CIDRPort{
						{
							Port: new(8080),
						},
					},
					Protocols: []*string{
						new("tcp"),
					},
					Tags: []*string{
						new("k8s-name:mytcproute-name"),
						new("k8s-namespace:mynamespace"),
					},
				},
			},
		},
		{
			name: "TCPRoute with multiple backends and different Gateway port get translated correctly to kong.Route",
			route: &gwtypes.TCPRoute{
				Name:      "mytcproute-name",
				Namespace: "mynamespace",
			},
			routeRule: gwtypes.TCPRouteRule{
				BackendRefs: []gwtypes.BackendRef{
					{
						Port: new(gwtypes.PortNumber(1234)),
					},
					{
						Port: new(gwtypes.PortNumber(5678)),
					},
				},
			},
			gwPorts: []gwtypes.PortNumber{8080, 8888},
			expected: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:      "mytcproute-name",
						Namespace: "mynamespace",
					},
					Name: new("tcproute.mynamespace.mytcproute-name.0.0"),
					Destinations: []*kong.CIDRPort{
						{
							Port: new(8080),
						},
						{
							Port: new(8888),
						},
					},
					Protocols: []*string{
						new("tcp"),
					},
					Tags: []*string{
						new("k8s-name:mytcproute-name"),
						new("k8s-namespace:mynamespace"),
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			kongRoutes, err := generateKongRoutesFromRouteRule(tc.route, tc.gwPorts, 0, tc.routeRule)
			require.NoError(t, err)
			require.NotNil(t, kongRoutes)
			require.Equal(t, tc.expected, kongRoutes)
		})
	}
}

func TestGenerateKongRoutesFromRouteRule_UDP(t *testing.T) {
	testCases := []struct {
		name      string
		route     *gwtypes.UDPRoute
		gwPorts   []gwtypes.PortNumber
		routeRule gwtypes.UDPRouteRule
		expected  []kongstate.Route
	}{
		{
			name: "UDPRoute gets translated correctly to kong.Route",
			route: &gwtypes.UDPRoute{
				Name:      "myudproute-name",
				Namespace: "mynamespace",
			},
			routeRule: gwtypes.UDPRouteRule{
				BackendRefs: []gwtypes.BackendRef{
					{
						Port: new(gwtypes.PortNumber(1234)),
					},
				},
			},
			gwPorts: []gwtypes.PortNumber{8080},
			expected: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:      "myudproute-name",
						Namespace: "mynamespace",
					},
					Name: new("udproute.mynamespace.myudproute-name.0.0"),
					Destinations: []*kong.CIDRPort{
						{
							Port: new(8080),
						},
					},
					Protocols: []*string{
						new("udp"),
					},
					Tags: []*string{
						new("k8s-name:myudproute-name"),
						new("k8s-namespace:mynamespace"),
					},
				},
			},
		},
		{
			name: "UDPRoute with multiple backends and multiple Gateway ports gets translated correctly to kong.Route",
			route: &gwtypes.UDPRoute{
				Name:      "myudproute-name",
				Namespace: "mynamespace",
			},
			routeRule: gwtypes.UDPRouteRule{
				BackendRefs: []gwtypes.BackendRef{
					{
						Port: new(gwtypes.PortNumber(1234)),
					},
					{
						Port: new(gwtypes.PortNumber(5678)),
					},
				},
			},
			gwPorts: []gwtypes.PortNumber{8080, 8888},
			expected: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:      "myudproute-name",
						Namespace: "mynamespace",
					},
					Name: new("udproute.mynamespace.myudproute-name.0.0"),
					Destinations: []*kong.CIDRPort{
						{
							Port: new(8080),
						},
						{
							Port: new(8888),
						},
					},
					Protocols: []*string{
						new("udp"),
					},
					Tags: []*string{
						new("k8s-name:myudproute-name"),
						new("k8s-namespace:mynamespace"),
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			kongRoutes, err := generateKongRoutesFromRouteRule(tc.route, tc.gwPorts, 0, tc.routeRule)
			require.NoError(t, err)
			require.NotNil(t, kongRoutes)
			require.Equal(t, tc.expected, kongRoutes)
		})
	}
}

func TestGenerateKongRoutesFromRouteRule_TLS(t *testing.T) {
	testcases := []struct {
		name      string
		route     *gwtypes.TLSRoute
		routeRule gwtypes.TLSRouteRule
		expected  []kongstate.Route
	}{
		{
			name: "TLSRoute gets translated correctly to kong.Route",
			route: &gwtypes.TLSRoute{
				Name:      "mytlsroute-name",
				Namespace: "mynamespace",
				Spec: gwtypes.TLSRouteSpec{
					Hostnames: []gwtypes.Hostname{
						"hostname.com",
						"hostname2.com",
					},
				},
			},
			routeRule: gwtypes.TLSRouteRule{},
			expected: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:      "mytlsroute-name",
						Namespace: "mynamespace",
					},
					Name: new("tlsroute.mynamespace.mytlsroute-name.0.0"),
					SNIs: []*string{
						new("hostname.com"),
						new("hostname2.com"),
					},
					Protocols: []*string{
						new("tls"),
					},
					Tags: []*string{
						new("k8s-name:mytlsroute-name"),
						new("k8s-namespace:mynamespace"),
					},
				},
			},
		},
		{
			name: "TLSRoute without hostnames gets translated correctly to kong.Route without SNIs",
			route: &gwtypes.TLSRoute{
				Name:      "mytlsroute-name",
				Namespace: "mynamespace",
				Spec:      gwtypes.TLSRouteSpec{},
			},
			routeRule: gwtypes.TLSRouteRule{},
			expected: []kongstate.Route{
				{
					Ingress: util.K8sObjectInfo{
						Name:      "mytlsroute-name",
						Namespace: "mynamespace",
					},
					Name: new("tlsroute.mynamespace.mytlsroute-name.0.0"),
					SNIs: []*string{},
					Protocols: []*string{
						new("tls"),
					},
					Tags: []*string{
						new("k8s-name:mytlsroute-name"),
						new("k8s-namespace:mynamespace"),
					},
				},
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			// TLSRoute matches based on hostname with Gateway listener thus passing gwPorts is pointless.
			kongRoutes, err := generateKongRoutesFromRouteRule(tc.route, nil, 0, tc.routeRule)
			require.NoError(t, err)
			require.NotNil(t, kongRoutes)
			require.Equal(t, tc.expected, kongRoutes)
		})
	}
}

func TestGetGatewayListeningPorts_ListenerSet(t *testing.T) {
	gw := &gwtypes.Gateway{
		TypeMeta:  gwtypes.V1GatewayTypeMeta,
		Namespace: "infra", Name: "shared",
		Spec: gwtypes.GatewaySpec{
			AllowedListeners: &gwtypes.AllowedListeners{
				Namespaces: &gwtypes.ListenerNamespaces{From: new(gwtypes.NamespacesFromAll)},
			},
			Listeners: []gwtypes.Listener{{Name: "gw-tcp", Port: 9000, Protocol: gwtypes.TCPProtocolType}},
		},
	}
	newSet := func(acceptedGeneration, generation int64) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			TypeMeta:   gwtypes.ListenerSetTypeMeta,
			Namespace:  "team-a",
			Name:       "ls",
			Generation: generation,
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{
					Name:      "shared",
					Namespace: new(gwtypes.Namespace("infra")),
				},
				Listeners: []gwtypes.ListenerEntry{{Name: "tcp-6514", Port: 6514, Protocol: gwtypes.TCPProtocolType}},
			},
			Status: gwtypes.ListenerSetStatus{
				Conditions: []metav1.Condition{{
					Type:               string(gwtypes.ListenerSetConditionAccepted),
					Status:             metav1.ConditionTrue,
					ObservedGeneration: acceptedGeneration,
				}},
			},
		}
	}
	newTranslator := func(t *testing.T, sets ...*gwtypes.ListenerSet) *Translator {
		t.Helper()
		storer, err := store.NewFakeStore(store.FakeObjects{Gateways: []*gwtypes.Gateway{gw}, ListenerSets: sets})
		require.NoError(t, err)
		return mustNewTranslator(t, storer)
	}
	setRef := gwtypes.ParentReference{Kind: new(gwtypes.KindListenerSet), Name: "ls"}
	gatewayRef := gwtypes.ParentReference{Name: "shared", Namespace: new(gwtypes.Namespace("infra"))}

	t.Run("a set parent contributes its listener ports", func(t *testing.T) {
		tr := newTranslator(t, newSet(1, 1))
		require.Equal(t, []gwtypes.PortNumber{6514},
			tr.getGatewayListeningPorts("team-a", gwtypes.TCPProtocolType, []gwtypes.ParentReference{setRef}))
	})

	t.Run("a Gateway parent contributes only the Gateway's ports", func(t *testing.T) {
		tr := newTranslator(t, newSet(1, 1))
		require.Equal(t, []gwtypes.PortNumber{9000},
			tr.getGatewayListeningPorts("team-a", gwtypes.TCPProtocolType, []gwtypes.ParentReference{gatewayRef}))
	})

	t.Run("a Pending set contributes no port", func(t *testing.T) {
		tr := newTranslator(t, newSet(1, 2))
		require.Empty(t, tr.getGatewayListeningPorts("team-a", gwtypes.TCPProtocolType, []gwtypes.ParentReference{setRef}))
	})
}
