package gatewayapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/sets"

	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// fakeParentLookup is a map-backed ParentLookup keyed by "namespace/name"
// (by name for namespaces).
type fakeParentLookup struct {
	gateways     map[string]*gwtypes.Gateway
	listenerSets map[string]*gwtypes.ListenerSet
	namespaces   map[string]*corev1.Namespace
	watched      sets.Set[string] // nil means every namespace is watched.
}

func (f fakeParentLookup) WatchesNamespace(namespace string) bool {
	return f.watched == nil || f.watched.Has(namespace)
}

func (f fakeParentLookup) Gateway(namespace, name string) (*gwtypes.Gateway, error) {
	return f.gateways[namespace+"/"+name], nil
}

func (f fakeParentLookup) ListenerSet(namespace, name string) (*gwtypes.ListenerSet, error) {
	return f.listenerSets[namespace+"/"+name], nil
}

func (f fakeParentLookup) Namespace(name string) (*corev1.Namespace, error) {
	return f.namespaces[name], nil
}

func newFakeParentLookup(objs ...any) fakeParentLookup {
	l := fakeParentLookup{
		gateways:     map[string]*gwtypes.Gateway{},
		listenerSets: map[string]*gwtypes.ListenerSet{},
		namespaces:   map[string]*corev1.Namespace{},
	}
	for _, obj := range objs {
		switch o := obj.(type) {
		case *gwtypes.Gateway:
			l.gateways[o.Namespace+"/"+o.Name] = o
		case *gwtypes.ListenerSet:
			l.listenerSets[o.Namespace+"/"+o.Name] = o
		case *corev1.Namespace:
			l.namespaces[o.Name] = o
		}
	}
	return l
}

func TestResolveRouteParent(t *testing.T) {
	kindListenerSet := gwtypes.KindListenerSet
	fromSame := gwtypes.NamespacesFromSame
	fromSelector := gwtypes.NamespacesFromSelector

	gwListeners := []gwtypes.Listener{{Name: "gw-http", Port: 80, Protocol: gwtypes.HTTPProtocolType}}
	gwListenerStatuses := []gwtypes.ListenerStatus{{Name: "gw-http", AttachedRoutes: 1}}

	newGateway := func(namespace, name string, allowed *gwtypes.AllowedListeners) *gwtypes.Gateway {
		return &gwtypes.Gateway{
			Namespace: namespace, Name: name, Generation: 3,
			Spec: gwtypes.GatewaySpec{
				Listeners:        gwListeners,
				AllowedListeners: allowed,
			},
			Status: gwtypes.GatewayStatus{Listeners: gwListenerStatuses},
		}
	}
	allowSame := &gwtypes.AllowedListeners{Namespaces: &gwtypes.ListenerNamespaces{From: &fromSame}}
	allowSelector := &gwtypes.AllowedListeners{Namespaces: &gwtypes.ListenerNamespaces{
		From:     &fromSelector,
		Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"team": "a"}},
	}}

	newListenerSet := func(namespace, name, gatewayName string, accepted metav1.ConditionStatus, observedGeneration int64) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			Namespace: namespace, Name: name, Generation: 2,
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{Name: gwtypes.ObjectName(gatewayName)},
				Listeners: []gwtypes.ListenerEntry{{Name: "set-http", Port: 8080, Protocol: gwtypes.HTTPProtocolType}},
			},
			Status: gwtypes.ListenerSetStatus{
				Conditions: []metav1.Condition{{
					Type:               string(gwtypes.ListenerSetConditionAccepted),
					Status:             accepted,
					ObservedGeneration: observedGeneration,
				}},
				Listeners: []gwtypes.ListenerEntryStatus{{Name: "set-http", AttachedRoutes: 2}},
			},
		}
	}
	setRef := gwtypes.ParentReference{Kind: &kindListenerSet, Name: "a"}

	t.Run("Gateway ref with nil Kind resolves to the Gateway", func(t *testing.T) {
		gw := newGateway("ns-r", "gw", nil)
		parent, ok, err := ResolveRouteParent(newFakeParentLookup(gw), "ns-r", gwtypes.ParentReference{Name: "gw"}, true)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, gwtypes.KindGateway, parent.Kind)
		assert.Same(t, gw, parent.Gateway)
		assert.Nil(t, parent.ListenerSet)
		assert.Equal(t, gw.Spec.Listeners, parent.Listeners)
		assert.Equal(t, gw.Status.Listeners, parent.ListenerStatuses)
		assert.Equal(t, ParentAttachmentAccepted, parent.Attachment)
		assert.Equal(t, "ns-r", parent.Namespace())
		assert.Equal(t, "gw", parent.Name())
		assert.Equal(t, int64(3), parent.Generation())
	})

	t.Run("absent Gateway is not resolved", func(t *testing.T) {
		_, ok, err := ResolveRouteParent(newFakeParentLookup(), "ns-r", gwtypes.ParentReference{Name: "gw"}, true)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("unsupported parentRef kind is not resolved", func(t *testing.T) {
		kindService := gwtypes.Kind("Service")
		gw := newGateway("ns-r", "gw", nil)
		_, ok, err := ResolveRouteParent(newFakeParentLookup(gw), "ns-r", gwtypes.ParentReference{Kind: &kindService, Name: "gw"}, true)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("ListenerSet ref with ListenerSet support disabled is not resolved", func(t *testing.T) {
		gw := newGateway("ns-r", "shared", allowSame)
		ls := newListenerSet("ns-r", "a", "shared", metav1.ConditionTrue, 2)
		_, ok, err := ResolveRouteParent(newFakeParentLookup(gw, ls), "ns-r", setRef, false)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("accepted ListenerSet allowed by its Gateway is Accepted", func(t *testing.T) {
		gw := newGateway("ns-r", "shared", allowSame)
		ls := newListenerSet("ns-r", "a", "shared", metav1.ConditionTrue, 2)
		parent, ok, err := ResolveRouteParent(newFakeParentLookup(gw, ls), "ns-r", setRef, true)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, gwtypes.KindListenerSet, parent.Kind)
		assert.Same(t, gw, parent.Gateway)
		assert.Same(t, ls, parent.ListenerSet)
		assert.Equal(t, []gwtypes.Listener{{Name: "set-http", Port: 8080, Protocol: gwtypes.HTTPProtocolType}}, parent.Listeners)
		assert.Equal(t, []gwtypes.ListenerStatus{{Name: "set-http", AttachedRoutes: 2}}, parent.ListenerStatuses)
		assert.Equal(t, ParentAttachmentAccepted, parent.Attachment)
		assert.Equal(t, "ns-r", parent.Namespace())
		assert.Equal(t, "a", parent.Name())
		assert.Equal(t, int64(2), parent.Generation())
	})

	t.Run("ListenerSet whose Gateway has no allowedListeners is Rejected", func(t *testing.T) {
		gw := newGateway("ns-r", "shared", nil)
		ls := newListenerSet("ns-r", "a", "shared", metav1.ConditionTrue, 2)
		parent, ok, err := ResolveRouteParent(newFakeParentLookup(gw, ls), "ns-r", setRef, true)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, ParentAttachmentRejected, parent.Attachment)
		assert.Nil(t, parent.Listeners)
		assert.Nil(t, parent.ListenerStatuses)
	})

	t.Run("allowed ListenerSet with Accepted=False is Rejected", func(t *testing.T) {
		gw := newGateway("ns-r", "shared", allowSame)
		ls := newListenerSet("ns-r", "a", "shared", metav1.ConditionFalse, 2)
		parent, ok, err := ResolveRouteParent(newFakeParentLookup(gw, ls), "ns-r", setRef, true)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, ParentAttachmentRejected, parent.Attachment)
		assert.Nil(t, parent.Listeners)
	})

	t.Run("allowed ListenerSet with Accepted Unknown is Pending", func(t *testing.T) {
		gw := newGateway("ns-r", "shared", allowSame)
		ls := newListenerSet("ns-r", "a", "shared", metav1.ConditionUnknown, 2)
		parent, ok, err := ResolveRouteParent(newFakeParentLookup(gw, ls), "ns-r", setRef, true)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, ParentAttachmentPending, parent.Attachment)
		assert.Nil(t, parent.Listeners)
		assert.Nil(t, parent.ListenerStatuses)
	})

	t.Run("allowed ListenerSet with stale Accepted=True is Pending", func(t *testing.T) {
		gw := newGateway("ns-r", "shared", allowSame)
		ls := newListenerSet("ns-r", "a", "shared", metav1.ConditionTrue, 1)
		parent, ok, err := ResolveRouteParent(newFakeParentLookup(gw, ls), "ns-r", setRef, true)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, ParentAttachmentPending, parent.Attachment)
		assert.Nil(t, parent.Listeners)
	})

	t.Run("ListenerSet ref without namespace resolves in the route namespace", func(t *testing.T) {
		gw := newGateway("team-a", "shared", allowSame)
		ls := newListenerSet("team-a", "a", "shared", metav1.ConditionTrue, 2)
		_, ok, err := ResolveRouteParent(newFakeParentLookup(gw, ls), "ns-r", setRef, true)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("ListenerSet parentRef without namespace resolves the Gateway in the set namespace", func(t *testing.T) {
		gwSetNamespace := newGateway("team-a", "shared", allowSame)
		gwRouteNamespace := newGateway("ns-r", "shared", allowSame)
		ls := newListenerSet("team-a", "a", "shared", metav1.ConditionTrue, 2)
		ref := setRef
		ref.Namespace = new(gwtypes.Namespace("team-a"))
		parent, ok, err := ResolveRouteParent(newFakeParentLookup(gwSetNamespace, gwRouteNamespace, ls), "ns-r", ref, true)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Same(t, gwSetNamespace, parent.Gateway)
		assert.Equal(t, ParentAttachmentAccepted, parent.Attachment)
	})

	t.Run("ListenerSet whose parentRef is not a Gateway is not resolved", func(t *testing.T) {
		gw := newGateway("ns-r", "shared", allowSame)
		ls := newListenerSet("ns-r", "a", "shared", metav1.ConditionTrue, 2)
		ls.Spec.ParentRef.Kind = new(gwtypes.Kind("Service"))
		_, ok, err := ResolveRouteParent(newFakeParentLookup(gw, ls), "ns-r", setRef, true)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("ListenerSet whose Gateway is absent is not resolved", func(t *testing.T) {
		ls := newListenerSet("ns-r", "a", "shared", metav1.ConditionTrue, 2)
		_, ok, err := ResolveRouteParent(newFakeParentLookup(ls), "ns-r", setRef, true)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("Selector allowedListeners use the labels of the set namespace", func(t *testing.T) {
		gw := newGateway("infra", "shared", allowSelector)
		ls := newListenerSet("team-a", "a", "shared", metav1.ConditionTrue, 2)
		ls.Spec.ParentRef.Namespace = new(gwtypes.Namespace("infra"))
		ns := &corev1.Namespace{Name: "team-a", Labels: map[string]string{"team": "a"}}
		ref := setRef
		ref.Namespace = new(gwtypes.Namespace("team-a"))

		parent, ok, err := ResolveRouteParent(newFakeParentLookup(gw, ls, ns), "ns-r", ref, true)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, ParentAttachmentAccepted, parent.Attachment)

		parent, ok, err = ResolveRouteParent(newFakeParentLookup(gw, ls), "ns-r", ref, true)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, ParentAttachmentRejected, parent.Attachment, "a missing namespace has no labels")
	})

	t.Run("a set whose Gateway namespace is not watched is absent", func(t *testing.T) {
		gw := newGateway("infra", "shared", allowSame)
		ls := newListenerSet("team-a", "a", "shared", metav1.ConditionTrue, 2)
		ls.Spec.ParentRef.Namespace = new(gwtypes.Namespace("infra"))
		ref := setRef
		ref.Namespace = new(gwtypes.Namespace("team-a"))
		lookup := newFakeParentLookup(gw, ls)
		lookup.watched = sets.New("team-a")

		parent, ok, err := ResolveRouteParent(lookup, "ns-r", ref, true)
		require.NoError(t, err)
		assert.False(t, ok, "the set Gateway is not readable, so the parent is absent")
		assert.Equal(t, RouteParent{}, parent)
	})
}
