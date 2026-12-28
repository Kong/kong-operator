package envtest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	kogateway "github.com/kong/kong-operator/v2/controller/gateway"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	managerscheme "github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	testutils "github.com/kong/kong-operator/v2/pkg/utils/test"
	"github.com/kong/kong-operator/v2/pkg/vars"
	"github.com/kong/kong-operator/v2/test/helpers/asserts"
)

func findListenerSetStatusCondition(set gatewayv1.ListenerSet, condType string) *metav1.Condition {
	return apimeta.FindStatusCondition(set.Status.Conditions, condType)
}

func findListenerStatusCondition(set gatewayv1.ListenerSet, listener gatewayv1.SectionName, condType string) *metav1.Condition {
	for _, entry := range set.Status.Listeners {
		if entry.Name == listener {
			return apimeta.FindStatusCondition(entry.Conditions, condType)
		}
	}
	return nil
}

func getListenerSetForTest(ctx context.Context, c client.Client, namespace, name string) (gatewayv1.ListenerSet, error) {
	var set gatewayv1.ListenerSet
	err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &set)
	return set, err
}

func getGatewayForTest(ctx context.Context, c client.Client, namespace, name string) (gwtypes.Gateway, error) {
	var gw gwtypes.Gateway
	err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &gw)
	return gw, err
}

func TestGatewayListenerSetStatus(t *testing.T) {
	t.Parallel()

	const (
		waitTime = 30 * time.Second
		tickTime = 500 * time.Millisecond
	)

	ctx := t.Context()
	scheme := managerscheme.Get()
	cfg, ns := Setup(t, ctx, scheme, WithInstallGatewayCRDs(true))
	seedClient := NewControllerClient(t, scheme, cfg)

	startManager := func(managerCtx context.Context) (LogsObserver, client.Client) {
		mgr, logs := NewManager(t, managerCtx, cfg, scheme)
		r := &kogateway.Reconciler{
			DataPlaneIPFamily:     ipfamily.IPv4,
			Client:                mgr.GetClient(),
			Scheme:                scheme,
			Namespace:             ns.Name,
			DefaultDataPlaneImage: "kong:latest",
			ReferenceGrantVersion: ReferenceGrantVersion,
		}
		StartReconcilers(managerCtx, t, mgr, logs, r)
		return logs, mgr.GetClient()
	}

	managerCtx, stopManager := context.WithCancel(ctx)
	logs, c := startManager(managerCtx)

	// The GatewayConfiguration enables GWAPI_LISTENERSET so routes attached to
	// the ListenerSets are counted.
	gwConfig := &operatorv2beta1.GatewayConfiguration{
		Namespace: ns.Name, Name: "gwconfig",
		Spec: operatorv2beta1.GatewayConfigurationSpec{
			ControlPlaneOptions: &operatorv2beta1.GatewayConfigControlPlaneOptions{
				Controllers: []operatorv2beta1.ControlPlaneController{{
					Name:  "GWAPI_LISTENERSET",
					State: operatorv2beta1.ControllerStateEnabled,
				}},
			},
		},
	}
	require.NoError(t, c.Create(ctx, gwConfig))

	gc := &gatewayv1.GatewayClass{
		Name: "gc-listenerset-status",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
			ParametersRef: &gatewayv1.ParametersReference{
				Group:     gatewayv1.Group("gateway-operator.konghq.com"),
				Kind:      "GatewayConfiguration",
				Name:      gwConfig.Name,
				Namespace: new(gatewayv1.Namespace(ns.Name)),
			},
		},
	}
	require.NoError(t, c.Create(ctx, gc))
	require.Eventually(t, testutils.GatewayClassAcceptedStatusUpdate(t, ctx, gc.Name, c), waitTime, tickTime)

	allowedAll := &gatewayv1.AllowedListeners{
		Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromAll)},
	}
	gw := &gwtypes.Gateway{
		Namespace: ns.Name, Name: "gw",
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: gatewayv1.ObjectName(gc.Name),
			AllowedListeners: allowedAll,
			Listeners: []gatewayv1.Listener{{
				Name:     "http",
				Protocol: gatewayv1.HTTPProtocolType,
				Port:     80,
			}},
		},
	}
	require.NoError(t, c.Create(ctx, gw))

	// AC1: the Gateway does not allow ListenerSets.
	gwNone := &gwtypes.Gateway{
		Namespace: ns.Name, Name: "gw-none",
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: gatewayv1.ObjectName(gc.Name),
			AllowedListeners: &gatewayv1.AllowedListeners{
				Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromNone)},
			},
			Listeners: []gatewayv1.Listener{{
				Name:     "http",
				Protocol: gatewayv1.HTTPProtocolType,
				Port:     80,
			}},
		},
	}
	require.NoError(t, c.Create(ctx, gwNone))

	// AC2: a Gateway with a foreign GatewayClass is not managed by Kong.
	foreignGC := &gatewayv1.GatewayClass{
		Name: "gc-foreign",
		Spec: gatewayv1.GatewayClassSpec{ControllerName: "example.com/other"},
	}
	require.NoError(t, c.Create(ctx, foreignGC))
	foreignGW := &gwtypes.Gateway{
		Namespace: ns.Name, Name: "gw-foreign",
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: gatewayv1.ObjectName(foreignGC.Name),
			AllowedListeners: allowedAll,
			Listeners: []gatewayv1.Listener{{
				Name:     "http",
				Protocol: gatewayv1.HTTPProtocolType,
				Port:     80,
			}},
		},
	}
	require.NoError(t, c.Create(ctx, foreignGW))

	parentRef := func(name string) gatewayv1.ParentGatewayReference {
		return gatewayv1.ParentGatewayReference{
			Name:      gatewayv1.ObjectName(name),
			Namespace: new(gatewayv1.Namespace(ns.Name)),
		}
	}

	oldSet := &gatewayv1.ListenerSet{
		Namespace: ns.Name, Name: "old",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef(gw.Name),
			Listeners: []gatewayv1.ListenerEntry{{
				Name:     "https",
				Protocol: gatewayv1.HTTPSProtocolType,
				Port:     443,
				Hostname: new(gatewayv1.Hostname("shared.example.com")),
			}},
		},
	}
	require.NoError(t, c.Create(ctx, oldSet))
	// CreationTimestamps have one-second resolution: the newer set must lose.
	time.Sleep(time.Second)
	newSet := &gatewayv1.ListenerSet{
		Namespace: ns.Name, Name: "new",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef(gw.Name),
			Listeners: []gatewayv1.ListenerEntry{{
				Name:     "https",
				Protocol: gatewayv1.HTTPSProtocolType,
				Port:     443,
				Hostname: new(gatewayv1.Hostname("shared.example.com")),
			}},
		},
	}
	require.NoError(t, c.Create(ctx, newSet))

	// AC6: a route targeting the ListenerSet only counts on that set.
	routesSet := &gatewayv1.ListenerSet{
		Namespace: ns.Name, Name: "routes",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef(gw.Name),
			Listeners: []gatewayv1.ListenerEntry{{
				Name:     "web",
				Protocol: gatewayv1.HTTPProtocolType,
				Port:     8080,
			}},
		},
	}
	require.NoError(t, c.Create(ctx, routesSet))

	backend := &corev1.Service{
		Namespace: ns.Name, Name: "backend",
		Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{{Name: "http", Port: 80}},
		},
	}
	require.NoError(t, c.Create(ctx, backend))
	route := &gatewayv1.HTTPRoute{
		Namespace: ns.Name, Name: "route",
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: gatewayv1.CommonRouteSpec{
				ParentRefs: []gatewayv1.ParentReference{{
					Group:       new(gatewayv1.Group(gatewayv1.GroupName)),
					Kind:        new(gatewayv1.Kind("ListenerSet")),
					Name:        gatewayv1.ObjectName(routesSet.Name),
					Namespace:   new(gatewayv1.Namespace(ns.Name)),
					SectionName: new(gatewayv1.SectionName("web")),
				}},
			},
			Rules: []gatewayv1.HTTPRouteRule{{
				BackendRefs: []gatewayv1.HTTPBackendRef{{
					Name: gatewayv1.ObjectName(backend.Name),
					Port: new(gatewayv1.PortNumber(80)),
				}},
			}},
		},
	}
	require.NoError(t, c.Create(ctx, route))

	// AC7: a set listener with the same name as a Gateway listener never
	// overwrites the Gateway listener status.
	collidingSet := &gatewayv1.ListenerSet{
		Namespace: ns.Name, Name: "colliding",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef(gw.Name),
			Listeners: []gatewayv1.ListenerEntry{{
				Name:     "http",
				Protocol: gatewayv1.TCPProtocolType,
				Port:     9000,
			}},
		},
	}
	require.NoError(t, c.Create(ctx, collidingSet))

	noneSet := &gatewayv1.ListenerSet{
		Namespace: ns.Name, Name: "none",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef(gwNone.Name),
			Listeners: []gatewayv1.ListenerEntry{{
				Name:     "http",
				Protocol: gatewayv1.HTTPProtocolType,
				Port:     80,
			}},
		},
	}
	require.NoError(t, c.Create(ctx, noneSet))

	missingSet := &gatewayv1.ListenerSet{
		Namespace: ns.Name, Name: "missing",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef("does-not-exist"),
			Listeners: []gatewayv1.ListenerEntry{{
				Name:     "http",
				Protocol: gatewayv1.HTTPProtocolType,
				Port:     80,
			}},
		},
	}
	require.NoError(t, c.Create(ctx, missingSet))

	foreignSet := &gatewayv1.ListenerSet{
		Namespace: ns.Name, Name: "foreign",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef(foreignGW.Name),
			Listeners: []gatewayv1.ListenerEntry{{
				Name:     "http",
				Protocol: gatewayv1.HTTPProtocolType,
				Port:     80,
			}},
		},
	}
	require.NoError(t, c.Create(ctx, foreignSet))
	createdForeign, err := getListenerSetForTest(ctx, seedClient, ns.Name, foreignSet.Name)
	require.NoError(t, err)
	initialForeignStatus := *createdForeign.Status.DeepCopy()

	t.Log("AC8: checking Programmed=False/Pending while no Pod is ready")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		set, err := getListenerSetForTest(ctx, c, ns.Name, oldSet.Name)
		if !assert.NoError(ct, err) {
			return
		}
		accepted := findListenerSetStatusCondition(set, string(gatewayv1.ListenerSetConditionAccepted))
		if !assert.NotNil(ct, accepted) {
			return
		}
		assert.Equal(ct, metav1.ConditionTrue, accepted.Status)

		programmed := findListenerSetStatusCondition(set, string(gatewayv1.ListenerSetConditionProgrammed))
		if !assert.NotNil(ct, programmed) {
			return
		}
		assert.Equal(ct, metav1.ConditionFalse, programmed.Status)
		assert.Equal(ct, string(gatewayv1.ListenerSetReasonPending), programmed.Reason)

		listenerProgrammed := findListenerStatusCondition(set, "https", string(gatewayv1.ListenerConditionProgrammed))
		if !assert.NotNil(ct, listenerProgrammed) {
			return
		}
		assert.Equal(ct, metav1.ConditionFalse, listenerProgrammed.Status)
		assert.Equal(ct, string(gatewayv1.ListenerReasonPending), listenerProgrammed.Reason)
	}, waitTime, tickTime, "the older set is accepted and stays Pending without a ready Pod")

	t.Log("AC3: checking the conflict on the newer set")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		set, err := getListenerSetForTest(ctx, c, ns.Name, newSet.Name)
		if !assert.NoError(ct, err) {
			return
		}
		accepted := findListenerSetStatusCondition(set, string(gatewayv1.ListenerSetConditionAccepted))
		if !assert.NotNil(ct, accepted) {
			return
		}
		assert.Equal(ct, metav1.ConditionFalse, accepted.Status)
		assert.Equal(ct, string(gatewayv1.ListenerSetReasonListenersNotValid), accepted.Reason)

		conflicted := findListenerStatusCondition(set, "https", string(gatewayv1.ListenerConditionConflicted))
		if !assert.NotNil(ct, conflicted) {
			return
		}
		assert.Equal(ct, metav1.ConditionTrue, conflicted.Status)
		assert.Equal(ct, string(gatewayv1.ListenerReasonHostnameConflict), conflicted.Reason)
		assert.Equal(ct, "conflicts with another listener on the same hostname and port", conflicted.Message)
		assert.NotContains(ct, conflicted.Message, oldSet.Name)
		assert.NotContains(ct, conflicted.Message, oldSet.Namespace)

		listenerAccepted := findListenerStatusCondition(set, "https", string(gatewayv1.ListenerConditionAccepted))
		if !assert.NotNil(ct, listenerAccepted) {
			return
		}
		assert.Equal(ct, metav1.ConditionFalse, listenerAccepted.Status)
		assert.Equal(ct, string(gatewayv1.ListenerReasonHostnameConflict), listenerAccepted.Reason)
		assert.NotContains(ct, listenerAccepted.Message, oldSet.Name)
		assert.NotContains(ct, listenerAccepted.Message, oldSet.Namespace)
	}, waitTime, tickTime, "the newer conflicting set is reported without naming the winner")

	t.Log("AC6: checking attachedRoutes on the targeted set only")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		set, err := getListenerSetForTest(ctx, c, ns.Name, routesSet.Name)
		if !assert.NoError(ct, err) {
			return
		}
		if !assert.Len(ct, set.Status.Listeners, 1) {
			return
		}
		assert.Equal(ct, int32(1), set.Status.Listeners[0].AttachedRoutes)
	}, waitTime, tickTime, "the route targeting the set is counted on its listener")

	t.Log("AC5 and AC7: checking the Gateway listeners are untouched")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		set, err := getListenerSetForTest(ctx, c, ns.Name, collidingSet.Name)
		if !assert.NoError(ct, err) {
			return
		}
		listenerAccepted := findListenerStatusCondition(set, "http", string(gatewayv1.ListenerConditionAccepted))
		if !assert.NotNil(ct, listenerAccepted) {
			return
		}
		assert.Equal(ct, metav1.ConditionTrue, listenerAccepted.Status)

		gotGW, err := getGatewayForTest(ctx, c, ns.Name, gw.Name)
		if !assert.NoError(ct, err) {
			return
		}
		if !assert.Len(ct, gotGW.Status.Listeners, len(gotGW.Spec.Listeners)) {
			return
		}
		for i, listener := range gotGW.Spec.Listeners {
			assert.Equal(ct, listener.Name, gotGW.Status.Listeners[i].Name)
		}
		gatewayListenerAccepted := apimeta.FindStatusCondition(
			gotGW.Status.Listeners[0].Conditions, string(gatewayv1.ListenerConditionAccepted),
		)
		if !assert.NotNil(ct, gatewayListenerAccepted) {
			return
		}
		assert.Equal(ct, metav1.ConditionTrue, gatewayListenerAccepted.Status)
		assert.Equal(ct, int32(0), gotGW.Status.Listeners[0].AttachedRoutes)
	}, waitTime, tickTime, "the set listener never overwrites the Gateway listener status")

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		set, err := getListenerSetForTest(ctx, c, ns.Name, oldSet.Name)
		if !assert.NoError(ct, err) {
			return
		}
		if !assert.Len(ct, set.Status.Listeners, 1) {
			return
		}
		assert.Equal(ct, int32(0), set.Status.Listeners[0].AttachedRoutes)
	}, waitTime, tickTime, "a set not targeted by the route counts no attached routes")

	t.Log("AC1: checking NotAllowed for a Gateway with allowedListeners None")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		set, err := getListenerSetForTest(ctx, c, ns.Name, noneSet.Name)
		if !assert.NoError(ct, err) {
			return
		}
		accepted := findListenerSetStatusCondition(set, string(gatewayv1.ListenerSetConditionAccepted))
		if !assert.NotNil(ct, accepted) {
			return
		}
		assert.Equal(ct, metav1.ConditionFalse, accepted.Status)
		assert.Equal(ct, string(gatewayv1.ListenerSetReasonNotAllowed), accepted.Reason)
		assert.NotContains(ct, accepted.Message, "allowedListeners")
		assert.NotContains(ct, accepted.Message, gwNone.Name)
		assert.Empty(ct, set.Status.Listeners)
	}, waitTime, tickTime, "the set is NotAllowed with no listener status")

	t.Log("AC2: checking ParentNotAccepted for a missing parent Gateway")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		set, err := getListenerSetForTest(ctx, c, ns.Name, missingSet.Name)
		if !assert.NoError(ct, err) {
			return
		}
		accepted := findListenerSetStatusCondition(set, string(gatewayv1.ListenerSetConditionAccepted))
		if !assert.NotNil(ct, accepted) {
			return
		}
		assert.Equal(ct, metav1.ConditionFalse, accepted.Status)
		assert.Equal(ct, string(gatewayv1.ListenerSetReasonParentNotAccepted), accepted.Reason)
		assert.NotContains(ct, accepted.Message, "does-not-exist")
		assert.Empty(ct, set.Status.Listeners)
	}, waitTime, tickTime, "the orphan set is ParentNotAccepted")

	t.Log("AC2: checking a foreign-class set is untouched")
	asserts.Never(t, func(checkCtx context.Context) bool {
		set, err := getListenerSetForTest(checkCtx, seedClient, ns.Name, foreignSet.Name)
		if err != nil {
			return false
		}
		return !apiequality.Semantic.DeepEqual(initialForeignStatus, set.Status)
	}, 2*time.Second, 200*time.Millisecond, "Kong must not write the status of a foreign-class set")

	t.Log("AC4: checking attachedListenerSets counts only accepted sets")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		gotGW, err := getGatewayForTest(ctx, c, ns.Name, gw.Name)
		if !assert.NoError(ct, err) {
			return
		}
		if !assert.NotNil(ct, gotGW.Status.AttachedListenerSets) {
			return
		}
		assert.Equal(ct, int32(3), *gotGW.Status.AttachedListenerSets)

		gotNoneGW, err := getGatewayForTest(ctx, c, ns.Name, gwNone.Name)
		if !assert.NoError(ct, err) {
			return
		}
		if assert.NotNil(ct, gotNoneGW.Status.AttachedListenerSets) {
			assert.Equal(ct, int32(0), *gotNoneGW.Status.AttachedListenerSets)
		}
	}, waitTime, tickTime, "attachedListenerSets counts the accepted sets")

	t.Log("AC4: checking attachedListenerSets is recomputed after a controller restart")
	stopManager()
	require.Eventually(t, func() bool {
		for _, entry := range logs.All() {
			if strings.Contains(entry.Message, "Wait completed, proceeding to shutdown the manager") {
				return true
			}
		}
		return false
	}, waitTime, 100*time.Millisecond, "the first manager must stop before the restart")

	gotGW, err := getGatewayForTest(ctx, seedClient, ns.Name, gw.Name)
	require.NoError(t, err)
	oldGW := gotGW.DeepCopy()
	gotGW.Status.AttachedListenerSets = nil
	require.NoError(t, seedClient.Status().Patch(ctx, &gotGW, client.MergeFrom(oldGW)))

	_, restartedClient := startManager(ctx)

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		current, err := getGatewayForTest(ctx, restartedClient, ns.Name, gw.Name)
		if !assert.NoError(ct, err) {
			return
		}
		if !assert.NotNil(ct, current.Status.AttachedListenerSets) {
			return
		}
		assert.Equal(ct, int32(3), *current.Status.AttachedListenerSets)
	}, waitTime, tickTime, "attachedListenerSets is recomputed after the restart")
}
