package gateway

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/samber/mo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

func TestParentRefSelectsAnyListenerSet(t *testing.T) {
	sets := []k8stypes.NamespacedName{{Namespace: "team-a", Name: "ls"}}

	tests := []struct {
		name     string
		routeNS  string
		ref      gwtypes.ParentReference
		expected bool
	}{
		{
			name:     "ListenerSet in the route namespace",
			routeNS:  "team-a",
			ref:      gwtypes.ParentReference{Kind: new(gwtypes.KindListenerSet), Name: "ls"},
			expected: true,
		},
		{
			name:    "ListenerSet with an explicit namespace",
			routeNS: "team-b",
			ref: gwtypes.ParentReference{
				Kind: new(gwtypes.KindListenerSet), Name: "ls", Namespace: new(gwtypes.Namespace("team-a")),
			},
			expected: true,
		},
		{
			name:     "Gateway with the same name",
			routeNS:  "team-a",
			ref:      gwtypes.ParentReference{Name: "ls"},
			expected: false,
		},
		{
			name:     "ListenerSet in another namespace",
			routeNS:  "team-b",
			ref:      gwtypes.ParentReference{Kind: new(gwtypes.KindListenerSet), Name: "ls"},
			expected: false,
		},
		{
			name:     "ListenerSet under another group",
			routeNS:  "team-a",
			ref:      gwtypes.ParentReference{Group: new(gwtypes.Group("example.com")), Kind: new(gwtypes.KindListenerSet), Name: "ls"},
			expected: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, parentRefSelectsAnyListenerSet(tc.routeNS, tc.ref, sets))
		})
	}
}

func TestListRoutesForListenerSet(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, gatewayv1.Install(scheme))

	selected := &gwtypes.HTTPRoute{
		Namespace: "team-a", Name: "selected",
		Spec: gwtypes.HTTPRouteSpec{CommonRouteSpec: gwtypes.CommonRouteSpec{
			ParentRefs: []gwtypes.ParentReference{{Kind: new(gwtypes.KindListenerSet), Name: "ls"}},
		}},
	}
	gatewayParent := &gwtypes.HTTPRoute{
		Namespace: "team-a", Name: "gateway-parent",
		Spec: gwtypes.HTTPRouteSpec{CommonRouteSpec: gwtypes.CommonRouteSpec{
			ParentRefs: []gwtypes.ParentReference{{Name: "ls"}},
		}},
	}
	otherNamespace := &gwtypes.HTTPRoute{
		Namespace: "team-b", Name: "other",
		Spec: gwtypes.HTTPRouteSpec{CommonRouteSpec: gwtypes.CommonRouteSpec{
			ParentRefs: []gwtypes.ParentReference{{Kind: new(gwtypes.KindListenerSet), Name: "ls"}},
		}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(selected, gatewayParent, otherNamespace).
		WithIndex(&gwtypes.HTTPRoute{}, routeListenersetParentIndexKey, indexRouteOnListenerSetParent[*gwtypes.HTTPRoute]).
		Build()

	mapFunc := listRoutesForListenerSet[*gwtypes.HTTPRoute](
		cl, logr.Discard(), func() client.ObjectList { return &gwtypes.HTTPRouteList{} },
	)
	got := mapFunc(t.Context(), &gwtypes.ListenerSet{Namespace: "team-a", Name: "ls"})

	assert.Equal(t, []reconcile.Request{{Namespace: "team-a", Name: "selected"}}, got)

	t.Run("a client without the index falls back to a full list", func(t *testing.T) {
		plain := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(selected, gatewayParent, otherNamespace).Build()
		fallback := listRoutesForListenerSet[*gwtypes.HTTPRoute](
			plain, logr.Discard(), func() client.ObjectList { return &gwtypes.HTTPRouteList{} },
		)
		assert.Equal(t, []reconcile.Request{{Namespace: "team-a", Name: "selected"}},
			fallback(t.Context(), &gwtypes.ListenerSet{Namespace: "team-a", Name: "ls"}))
	})
}

func TestListRoutesForGateway(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, gatewayv1.Install(scheme))

	gw := &gwtypes.Gateway{Namespace: "infra", Name: "shared"}
	set := &gwtypes.ListenerSet{
		Namespace: "team-a", Name: "ls",
		Spec: gwtypes.ListenerSetSpec{
			ParentRef: gwtypes.ParentGatewayReference{Name: "shared", Namespace: new(gwtypes.Namespace("infra"))},
		},
	}
	gatewayParent := &gwtypes.HTTPRoute{
		Namespace: "infra", Name: "gateway-parent",
		Spec: gwtypes.HTTPRouteSpec{CommonRouteSpec: gwtypes.CommonRouteSpec{
			ParentRefs: []gwtypes.ParentReference{{Name: "shared"}},
		}},
	}
	setParent := &gwtypes.HTTPRoute{
		Namespace: "team-a", Name: "set-parent",
		Spec: gwtypes.HTTPRouteSpec{CommonRouteSpec: gwtypes.CommonRouteSpec{
			ParentRefs: []gwtypes.ParentReference{{Kind: new(gwtypes.KindListenerSet), Name: "ls"}},
		}},
	}
	// The same Gateway and its set: two matching parentRefs, still one request.
	bothParents := &gwtypes.HTTPRoute{
		Namespace: "infra", Name: "both-parents",
		Spec: gwtypes.HTTPRouteSpec{CommonRouteSpec: gwtypes.CommonRouteSpec{
			ParentRefs: []gwtypes.ParentReference{
				{Name: "shared"},
				{Name: "shared", SectionName: new(gwtypes.SectionName("http"))},
			},
		}},
	}
	// A parentRef that names the Gateway by another kind must not select it.
	otherKind := &gwtypes.HTTPRoute{
		Namespace: "infra", Name: "service-parent",
		Spec: gwtypes.HTTPRouteSpec{CommonRouteSpec: gwtypes.CommonRouteSpec{
			ParentRefs: []gwtypes.ParentReference{{
				Group: new(gwtypes.V1Group), Kind: new(gwtypes.Kind("Service")), Name: "shared",
			}},
		}},
	}
	otherGateway := &gwtypes.HTTPRoute{
		Namespace: "infra", Name: "other-gateway",
		Spec: gwtypes.HTTPRouteSpec{CommonRouteSpec: gwtypes.CommonRouteSpec{
			ParentRefs: []gwtypes.ParentReference{{Name: "other"}},
		}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(gw, set, gatewayParent, setParent, bothParents, otherKind, otherGateway).
		WithIndex(&gwtypes.HTTPRoute{}, routeListenersetParentIndexKey, indexRouteOnListenerSetParent[*gwtypes.HTTPRoute]).
		WithIndex(&gwtypes.ListenerSet{}, listenerSetParentGatewayIndexKey, indexListenerSetOnParentGateway).
		Build()

	mapFunc := listRoutesForGateway[*gwtypes.HTTPRoute](
		cl, logr.Discard(), controllers.OptionalNamespacedName{}, true,
		func() client.ObjectList { return &gwtypes.HTTPRouteList{} },
	)
	got := mapFunc(t.Context(), gw)

	assert.ElementsMatch(t, []reconcile.Request{
		{Namespace: "infra", Name: "gateway-parent"},
		{Namespace: "team-a", Name: "set-parent"},
		{Namespace: "infra", Name: "both-parents"},
	}, got)

	t.Run("a different Gateway to reconcile enqueues nothing", func(t *testing.T) {
		other := listRoutesForGateway[*gwtypes.HTTPRoute](
			cl, logr.Discard(),
			controllers.NewOptionalNamespacedName(mo.Some(k8stypes.NamespacedName{Namespace: "infra", Name: "other"})),
			true, func() client.ObjectList { return &gwtypes.HTTPRouteList{} },
		)
		assert.Empty(t, other(t.Context(), gw))
	})

	t.Run("ListenerSets are ignored when the feature is off", func(t *testing.T) {
		withoutSets := listRoutesForGateway[*gwtypes.HTTPRoute](
			cl, logr.Discard(), controllers.OptionalNamespacedName{}, false,
			func() client.ObjectList { return &gwtypes.HTTPRouteList{} },
		)
		assert.ElementsMatch(t, []reconcile.Request{
			{Namespace: "infra", Name: "gateway-parent"},
			{Namespace: "infra", Name: "both-parents"},
		}, withoutSets(t.Context(), gw))
	})
}

func TestIndexRouteOnListenerSetParent(t *testing.T) {
	route := func(refs ...gwtypes.ParentReference) *gwtypes.HTTPRoute {
		return &gwtypes.HTTPRoute{
			Namespace: "team-a", Name: "route",
			Spec: gwtypes.HTTPRouteSpec{CommonRouteSpec: gwtypes.CommonRouteSpec{ParentRefs: refs}},
		}
	}

	tests := []struct {
		name     string
		refs     []gwtypes.ParentReference
		expected []string
	}{
		{
			name:     "a Gateway parent produces no key",
			refs:     []gwtypes.ParentReference{{Name: "shared"}},
			expected: nil,
		},
		{
			name:     "a ListenerSet parent produces the route namespace key",
			refs:     []gwtypes.ParentReference{{Kind: new(gwtypes.KindListenerSet), Name: "ls"}},
			expected: []string{"team-a/ls"},
		},
		{
			name: "an explicit ListenerSet namespace wins",
			refs: []gwtypes.ParentReference{{
				Kind: new(gwtypes.KindListenerSet), Name: "ls", Namespace: new(gwtypes.Namespace("team-b")),
			}},
			expected: []string{"team-b/ls"},
		},
		{
			name: "a ListenerSet in an empty group produces the route namespace key",
			refs: []gwtypes.ParentReference{{
				Group: new(gwtypes.Group("")), Kind: new(gwtypes.KindListenerSet), Name: "ls",
			}},
			expected: []string{"team-a/ls"},
		},
		{
			name: "another kind produces no key",
			refs: []gwtypes.ParentReference{{
				Group: new(gwtypes.V1Group), Kind: new(gwtypes.Kind("Service")), Name: "ls",
			}},
			expected: nil,
		},
		{
			name: "two parentRefs to the same ListenerSet produce one key",
			refs: []gwtypes.ParentReference{
				{Kind: new(gwtypes.KindListenerSet), Name: "ls"},
				{Kind: new(gwtypes.KindListenerSet), Name: "ls", SectionName: new(gwtypes.SectionName("http"))},
			},
			expected: []string{"team-a/ls"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.ElementsMatch(t, tc.expected, indexRouteOnListenerSetParent[*gwtypes.HTTPRoute](route(tc.refs...)))
		})
	}
}

func TestIndexListenerSetOnParentGateway(t *testing.T) {
	set := func(parent gwtypes.ParentGatewayReference) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			Namespace: "team-a", Name: "ls",
			Spec: gwtypes.ListenerSetSpec{ParentRef: parent},
		}
	}

	tests := []struct {
		name     string
		parent   gwtypes.ParentGatewayReference
		expected []string
	}{
		{
			name:     "a Gateway parent produces its namespaced name",
			parent:   gwtypes.ParentGatewayReference{Name: "shared", Namespace: new(gwtypes.Namespace("infra"))},
			expected: []string{"infra/shared"},
		},
		{
			name:     "an empty kind counts as Gateway",
			parent:   gwtypes.ParentGatewayReference{Kind: new(gwtypes.Kind("")), Name: "shared", Namespace: new(gwtypes.Namespace("infra"))},
			expected: []string{"infra/shared"},
		},
		{
			name:     "another kind produces no key",
			parent:   gwtypes.ParentGatewayReference{Group: new(gwtypes.Group("")), Kind: new(gwtypes.Kind("Service")), Name: "shared"},
			expected: nil,
		},
		{
			name:     "another group produces no key",
			parent:   gwtypes.ParentGatewayReference{Group: new(gwtypes.Group("example.com")), Name: "shared"},
			expected: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.ElementsMatch(t, tc.expected, indexListenerSetOnParentGateway(set(tc.parent)))
		})
	}
}
