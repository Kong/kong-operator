package gatewayapi

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func testListenerSet(namespace, name string, created time.Time) gatewayv1.ListenerSet {
	return gatewayv1.ListenerSet{
		Namespace:         namespace,
		Name:              name,
		CreationTimestamp: metav1.NewTime(created),
	}
}

func listenerSetKeys(sets []gatewayv1.ListenerSet) []string {
	keys := make([]string, 0, len(sets))
	for _, ls := range sets {
		keys = append(keys, ls.Namespace+"/"+ls.Name)
	}
	return keys
}

func TestSortListenerSetsByPrecedence(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	t.Run("creation timestamp, then namespace, then name", func(t *testing.T) {
		in := []gatewayv1.ListenerSet{
			testListenerSet("b", "x", t0),
			testListenerSet("a", "z", t0),
			testListenerSet("a", "y", t0),
			testListenerSet("z", "old", t0.Add(-time.Hour)),
			testListenerSet("a", "new", t0.Add(time.Hour)),
		}
		got := SortListenerSetsByPrecedence(in)
		assert.Equal(t, []string{"z/old", "a/y", "a/z", "b/x", "a/new"}, listenerSetKeys(got))
	})

	t.Run("does not mutate the input", func(t *testing.T) {
		in := []gatewayv1.ListenerSet{
			testListenerSet("b", "x", t0),
			testListenerSet("a", "y", t0),
		}
		got := SortListenerSetsByPrecedence(in)
		assert.Equal(t, []string{"a/y", "b/x"}, listenerSetKeys(got))
		assert.Equal(t, []string{"b/x", "a/y"}, listenerSetKeys(in))
	})

	t.Run("the input order does not matter", func(t *testing.T) {
		a := testListenerSet("a", "y", t0)
		b := testListenerSet("b", "x", t0)
		assert.Equal(t,
			listenerSetKeys(SortListenerSetsByPrecedence([]gatewayv1.ListenerSet{a, b})),
			listenerSetKeys(SortListenerSetsByPrecedence([]gatewayv1.ListenerSet{b, a})),
		)
	})

	t.Run("empty input", func(t *testing.T) {
		assert.Empty(t, SortListenerSetsByPrecedence(nil))
	})
}

func TestListenerSetTargetsGateway(t *testing.T) {
	gw := func(namespace, name string) *gatewayv1.Gateway {
		return &gatewayv1.Gateway{Namespace: namespace, Name: name}
	}
	ls := func(namespace string, ref gatewayv1.ParentGatewayReference) *gatewayv1.ListenerSet {
		return &gatewayv1.ListenerSet{
			Namespace: namespace,
			Name:      "ls",
			Spec:      gatewayv1.ListenerSetSpec{ParentRef: ref},
		}
	}

	t.Run("namespace defaults to the namespace of the ListenerSet", func(t *testing.T) {
		set := ls("infra", gatewayv1.ParentGatewayReference{Name: "gw"})
		assert.True(t, ListenerSetTargetsGateway(set, gw("infra", "gw")))
		assert.False(t, ListenerSetTargetsGateway(set, gw("other", "gw")))
	})

	t.Run("explicit namespace", func(t *testing.T) {
		set := ls("team-a", gatewayv1.ParentGatewayReference{
			Name:      "gw",
			Namespace: new(gatewayv1.Namespace("infra")),
		})
		assert.True(t, ListenerSetTargetsGateway(set, gw("infra", "gw")))
		assert.False(t, ListenerSetTargetsGateway(set, gw("team-a", "gw")))
	})

	t.Run("different name", func(t *testing.T) {
		set := ls("infra", gatewayv1.ParentGatewayReference{Name: "other"})
		assert.False(t, ListenerSetTargetsGateway(set, gw("infra", "gw")))
	})

	t.Run("explicit Gateway group and kind", func(t *testing.T) {
		set := ls("infra", gatewayv1.ParentGatewayReference{
			Group: new(gatewayv1.Group(gatewayv1.GroupName)),
			Kind:  new(gatewayv1.Kind("Gateway")),
			Name:  "gw",
		})
		assert.True(t, ListenerSetTargetsGateway(set, gw("infra", "gw")))
	})

	t.Run("kind other than Gateway", func(t *testing.T) {
		set := ls("infra", gatewayv1.ParentGatewayReference{
			Kind: new(gatewayv1.Kind("ListenerSet")),
			Name: "gw",
		})
		assert.False(t, ListenerSetTargetsGateway(set, gw("infra", "gw")))
	})

	t.Run("group other than gateway.networking.k8s.io", func(t *testing.T) {
		set := ls("infra", gatewayv1.ParentGatewayReference{
			Group: new(gatewayv1.Group("example.com")),
			Name:  "gw",
		})
		assert.False(t, ListenerSetTargetsGateway(set, gw("infra", "gw")))
	})
}

func gatewayWithAllowedListeners(namespace string, allowed *gatewayv1.AllowedListeners) *gatewayv1.Gateway {
	return &gatewayv1.Gateway{
		Namespace: namespace,
		Name:      "gw",
		Spec:      gatewayv1.GatewaySpec{AllowedListeners: allowed},
	}
}

func allowedListenersFrom(from gatewayv1.FromNamespaces, selector *metav1.LabelSelector) *gatewayv1.AllowedListeners {
	return &gatewayv1.AllowedListeners{
		Namespaces: &gatewayv1.ListenerNamespaces{From: new(from), Selector: selector},
	}
}

func TestListenerSetNamespacesFrom(t *testing.T) {
	testCases := []struct {
		name    string
		allowed *gatewayv1.AllowedListeners
		want    gatewayv1.FromNamespaces
	}{
		{name: "no allowedListeners", allowed: nil, want: gatewayv1.NamespacesFromNone},
		{name: "no namespaces", allowed: &gatewayv1.AllowedListeners{}, want: gatewayv1.NamespacesFromNone},
		{
			name:    "no from",
			allowed: &gatewayv1.AllowedListeners{Namespaces: &gatewayv1.ListenerNamespaces{}},
			want:    gatewayv1.NamespacesFromNone,
		},
		{name: "None", allowed: allowedListenersFrom(gatewayv1.NamespacesFromNone, nil), want: gatewayv1.NamespacesFromNone},
		{name: "Same", allowed: allowedListenersFrom(gatewayv1.NamespacesFromSame, nil), want: gatewayv1.NamespacesFromSame},
		{name: "All", allowed: allowedListenersFrom(gatewayv1.NamespacesFromAll, nil), want: gatewayv1.NamespacesFromAll},
		{
			name:    "Selector",
			allowed: allowedListenersFrom(gatewayv1.NamespacesFromSelector, &metav1.LabelSelector{}),
			want:    gatewayv1.NamespacesFromSelector,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ListenerSetNamespacesFrom(gatewayWithAllowedListeners("infra", tc.allowed)))
		})
	}
}

func TestListenerSetNamespaceAllowed(t *testing.T) {
	tenant := map[string]string{"tenant": "yes"}
	tenantSelector := &metav1.LabelSelector{MatchLabels: map[string]string{"tenant": "yes"}}

	testCases := []struct {
		name      string
		allowed   *gatewayv1.AllowedListeners
		namespace string
		nsLabels  map[string]string
		want      bool
		wantErr   bool
	}{
		{name: "no allowedListeners", allowed: nil, namespace: "infra", want: false},
		{name: "None, same namespace", allowed: allowedListenersFrom(gatewayv1.NamespacesFromNone, nil), namespace: "infra", want: false},
		{name: "Same, same namespace", allowed: allowedListenersFrom(gatewayv1.NamespacesFromSame, nil), namespace: "infra", want: true},
		{name: "Same, other namespace", allowed: allowedListenersFrom(gatewayv1.NamespacesFromSame, nil), namespace: "team-a", want: false},
		{name: "All", allowed: allowedListenersFrom(gatewayv1.NamespacesFromAll, nil), namespace: "team-a", want: true},
		{
			name:      "Selector, matching labels",
			allowed:   allowedListenersFrom(gatewayv1.NamespacesFromSelector, tenantSelector),
			namespace: "team-b",
			nsLabels:  tenant,
			want:      true,
		},
		{
			name:      "Selector, labels not matching",
			allowed:   allowedListenersFrom(gatewayv1.NamespacesFromSelector, tenantSelector),
			namespace: "team-a",
			nsLabels:  map[string]string{"tenant": "no"},
			want:      false,
		},
		{
			name:      "Selector, no labels",
			allowed:   allowedListenersFrom(gatewayv1.NamespacesFromSelector, tenantSelector),
			namespace: "team-a",
			want:      false,
		},
		{
			name:      "Selector without a selector",
			allowed:   allowedListenersFrom(gatewayv1.NamespacesFromSelector, nil),
			namespace: "team-b",
			nsLabels:  tenant,
			want:      false,
		},
		{
			name: "malformed selector",
			allowed: allowedListenersFrom(gatewayv1.NamespacesFromSelector, &metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "x", Operator: "Bogus"}},
			}),
			namespace: "team-b",
			nsLabels:  tenant,
			want:      false,
			wantErr:   true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ListenerSetNamespaceAllowed(gatewayWithAllowedListeners("infra", tc.allowed), tc.namespace, tc.nsLabels)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}
