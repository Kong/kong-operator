package gateway

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/vars"
)

func testKongGatewayClass(accepted bool) *gatewayv1.GatewayClass {
	gc := &gatewayv1.GatewayClass{
		Name: "kong",
		Spec: gatewayv1.GatewayClassSpec{ControllerName: gatewayv1.GatewayController(vars.ControllerName())},
	}
	if accepted {
		gc.Status.Conditions = []metav1.Condition{{
			Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.GatewayClassReasonAccepted),
			LastTransitionTime: metav1.Now(),
		}}
	}
	return gc
}

func testForeignGatewayClass(name string) *gatewayv1.GatewayClass {
	return &gatewayv1.GatewayClass{
		Name: name,
		Spec: gatewayv1.GatewayClassSpec{ControllerName: "example.com/other"},
	}
}

func testGatewayWithClass(className string, accepted bool) *gwtypes.Gateway {
	gw := &gwtypes.Gateway{
		Namespace: "infra", Name: "gw", Generation: 2,
		Spec: gatewayv1.GatewaySpec{GatewayClassName: gatewayv1.ObjectName(className)},
	}
	if accepted {
		gw.Status.Conditions = []metav1.Condition{{
			Type:               string(gatewayv1.GatewayConditionAccepted),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.GatewayReasonAccepted),
			ObservedGeneration: 2,
			LastTransitionTime: metav1.Now(),
		}}
	}
	return gw
}

func newListenerSetOrphanReconciler(objs ...client.Object) (*Reconciler, client.Client) {
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(objs...).
		WithStatusSubresource(objs...).
		Build()
	return &Reconciler{Client: cl, listenerSetInstalled: true}, cl
}

func findAcceptedCondition(t *testing.T, set gatewayv1.ListenerSet) *metav1.Condition {
	t.Helper()
	return apimeta.FindStatusCondition(set.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
}

func requireParentNotAccepted(t *testing.T, cl client.Client, key types.NamespacedName) gatewayv1.ListenerSet {
	t.Helper()
	var got gatewayv1.ListenerSet
	require.NoError(t, cl.Get(t.Context(), key, &got))
	acc := findAcceptedCondition(t, got)
	require.NotNil(t, acc)
	assert.Equal(t, metav1.ConditionFalse, acc.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonParentNotAccepted), acc.Reason)
	assert.Empty(t, got.Status.Listeners)
	return got
}

func TestReconcileOrphanListenerSetStatus_ParentOutsideWatchNamespaces(t *testing.T) {
	gw := testGatewayWithClass("kong", false)
	set := attachTestListenerSet("team-a", "s", "gw")
	r, cl := newListenerSetOrphanReconciler(testKongGatewayClass(true), gw, set)
	r.WatchNamespaces = []string{"team-a"}

	require.NoError(t, r.reconcileOrphanListenerSetStatus(t.Context(), set))

	var got gatewayv1.ListenerSet
	require.NoError(t, cl.Get(t.Context(), types.NamespacedName{Namespace: "team-a", Name: "s"}, &got))
	assert.Empty(t, got.Status.Conditions, "a parent outside WatchNamespaces must not be written")
}

func TestReconcileOrphanListenerSetStatus_MissingGateway(t *testing.T) {
	set := attachTestListenerSet("team-a", "s", "gw")
	set.Generation = 4
	r, cl := newListenerSetOrphanReconciler(set)
	ctx := t.Context()

	require.NoError(t, r.reconcileOrphanListenerSetStatus(ctx, set))

	key := types.NamespacedName{Namespace: "team-a", Name: "s"}
	got := requireParentNotAccepted(t, cl, key)
	acc := findAcceptedCondition(t, got)
	assert.Equal(t, int64(4), acc.ObservedGeneration)
	firstTransition := acc.LastTransitionTime

	require.NoError(t, r.reconcileOrphanListenerSetStatus(ctx, &got))
	got = requireParentNotAccepted(t, cl, key)
	acc = findAcceptedCondition(t, got)
	assert.Equal(t, firstTransition, acc.LastTransitionTime, "unchanged status must not rewrite the condition")
}

func TestReconcileOrphanListenerSetStatus_MissingGatewayClass(t *testing.T) {
	gw := testGatewayWithClass("kong", true)
	set := attachTestListenerSet("team-a", "s", "gw")
	r, cl := newListenerSetOrphanReconciler(gw, set)

	require.Error(t, r.reconcileOrphanListenerSetStatus(t.Context(), set))

	var got gatewayv1.ListenerSet
	require.NoError(t, cl.Get(t.Context(), types.NamespacedName{Namespace: "team-a", Name: "s"}, &got))
	assert.Empty(t, got.Status.Conditions)
	assert.Empty(t, got.Status.Listeners)
}

func TestReconcileOrphanListenerSetStatus_KongClassNotAccepted(t *testing.T) {
	class := testKongGatewayClass(false)
	gw := testGatewayWithClass("kong", true)
	set := attachTestListenerSet("team-a", "s", "gw")
	r, cl := newListenerSetOrphanReconciler(class, gw, set)

	require.NoError(t, r.reconcileOrphanListenerSetStatus(t.Context(), set))

	requireParentNotAccepted(t, cl, types.NamespacedName{Namespace: "team-a", Name: "s"})
}

func TestReconcileOrphanListenerSetStatus_GatewayNotAccepted(t *testing.T) {
	class := testKongGatewayClass(true)
	gw := testGatewayWithClass("kong", false)
	gw.Status.Conditions = []metav1.Condition{{
		Type:               string(gatewayv1.GatewayConditionAccepted),
		Status:             metav1.ConditionFalse,
		Reason:             string(gatewayv1.GatewayReasonInvalidParameters),
		ObservedGeneration: 2,
		LastTransitionTime: metav1.Now(),
	}}
	set := attachTestListenerSet("team-a", "s", "gw")
	r, cl := newListenerSetOrphanReconciler(class, gw, set)

	require.NoError(t, r.reconcileOrphanListenerSetStatus(t.Context(), set))

	requireParentNotAccepted(t, cl, types.NamespacedName{Namespace: "team-a", Name: "s"})
}

func TestReconcileOrphanListenerSetStatus_ForeignClassNoWrite(t *testing.T) {
	class := testForeignGatewayClass("foreign")
	gw := testGatewayWithClass("foreign", true)
	set := attachTestListenerSet("team-a", "s", "gw")
	set.Status = gatewayv1.ListenerSetStatus{
		Conditions: []metav1.Condition{{
			Type:               string(gatewayv1.ListenerSetConditionAccepted),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.ListenerSetReasonAccepted),
			ObservedGeneration: set.Generation,
			LastTransitionTime: metav1.Now(),
		}},
		Listeners: []gatewayv1.ListenerEntryStatus{{Name: "http"}},
	}
	r, cl := newListenerSetOrphanReconciler(class, gw, set)
	ctx := t.Context()

	before := set.Status.DeepCopy()
	require.NoError(t, r.reconcileOrphanListenerSetStatus(ctx, set))

	var got gatewayv1.ListenerSet
	require.NoError(t, cl.Get(ctx, types.NamespacedName{Namespace: "team-a", Name: "s"}, &got))
	assert.Empty(t, cmp.Diff(*before, got.Status, cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime")))
}

func TestReconcileOrphanListenerSetStatus_EmptyGroup(t *testing.T) {
	class := testKongGatewayClass(true)
	gw := testGatewayWithClass("kong", true)
	set := attachTestListenerSet("team-a", "s", "gw")
	set.Spec.ParentRef.Group = new(gatewayv1.Group(""))
	r, cl := newListenerSetOrphanReconciler(class, gw, set)

	require.NoError(t, r.reconcileOrphanListenerSetStatus(t.Context(), set))

	requireParentNotAccepted(t, cl, types.NamespacedName{Namespace: "team-a", Name: "s"})
}

func TestReconcileOrphanListenerSetStatus_AcceptedGatewayNoWrite(t *testing.T) {
	class := testKongGatewayClass(true)
	gw := testGatewayWithClass("kong", true)
	set := attachTestListenerSet("team-a", "s", "gw")
	r, cl := newListenerSetOrphanReconciler(class, gw, set)
	ctx := t.Context()

	require.NoError(t, r.reconcileOrphanListenerSetStatus(ctx, set))

	var got gatewayv1.ListenerSet
	require.NoError(t, cl.Get(ctx, types.NamespacedName{Namespace: "team-a", Name: "s"}, &got))
	assert.Empty(t, got.Status.Conditions)
}

func TestListenerSetController_Watches(t *testing.T) {
	class := testKongGatewayClass(true)
	gw := testGatewayWithClass("kong", true)
	sInfra := attachTestListenerSet("infra", "s-infra", "gw")
	sTeam := attachTestListenerSet("team-a", "s-team", "gw")

	client := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(class, gw, sInfra, sTeam).
		Build()
	r := &Reconciler{Client: client, listenerSetInstalled: true}

	wantAll := []reconcile.Request{
		{Namespace: "infra", Name: "s-infra"},
		{Namespace: "team-a", Name: "s-team"},
	}
	assert.ElementsMatch(t, wantAll, r.listListenerSetsForGateway(t.Context(), gw))
	assert.ElementsMatch(t, wantAll, r.listListenerSetsForGatewayClass(t.Context(), class))

	r.WatchNamespaces = []string{"infra"}
	assert.ElementsMatch(t, []reconcile.Request{
		{Namespace: "infra", Name: "s-infra"},
	}, r.listListenerSetsForGateway(t.Context(), gw))
}
