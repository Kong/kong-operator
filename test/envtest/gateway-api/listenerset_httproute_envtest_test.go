package gatewayapi

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kong/kong-operator/v2/ingress-controller/test/controllers/gateway"
	"github.com/kong/kong-operator/v2/ingress-controller/test/mocks"
	"github.com/kong/kong-operator/v2/ingress-controller/test/util/builder"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/consts"
)

func TestHTTPRouteReconciler_ListenerSetParent(t *testing.T) {
	t.Parallel()

	// We use a deferred cancel to stop the manager and not wait for its timeout.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scheme := envtest.Scheme(t, envtest.WithGatewayAPI, envtest.WithKong)
	cfg, _ := envtest.Setup(t, ctx, scheme, envtest.WithInstallGatewayCRDs(true))
	client := envtest.NewControllerClient(t, scheme, cfg)

	reconciler := &gateway.HTTPRouteReconciler{
		Client:                client,
		DataplaneClient:       mocks.Dataplane{},
		ReferenceGrantVersion: envtest.ReferenceGrantVersion,
		ListenerSetEnabled:    true,
	}

	ns := envtest.CreateNamespace(ctx, t, client)

	svc := corev1.Service{
		Namespace: ns.Name,
		Name:      "backend-1",
		Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{{
				Name:       "http",
				Protocol:   corev1.ProtocolTCP,
				Port:       80,
				TargetPort: intstr.FromInt(80),
			}},
		},
	}
	require.NoError(t, client.Create(ctx, &svc))
	envtest.StartReconciler(ctx, t, client.Scheme(), cfg, reconciler)

	gwc := gwtypes.GatewayClass{
		Spec: gwtypes.GatewayClassSpec{
			ControllerName: gateway.GetControllerName(),
		},
		GenerateName: "gwc-",
		Annotations: map[string]string{
			"konghq.com/gatewayclass-unmanaged": "placeholder",
		},
	}
	require.NoError(t, client.Create(ctx, &gwc))
	t.Cleanup(func() { _ = client.Delete(ctx, &gwc) })

	gw := gwtypes.Gateway{
		Namespace:    ns.Name,
		GenerateName: "gw-",
		Spec: gwtypes.GatewaySpec{
			GatewayClassName: gwtypes.ObjectName(gwc.Name),
			Listeners: []gwtypes.Listener{{
				Name:          "gw-http",
				Port:          80,
				Protocol:      gwtypes.HTTPProtocolType,
				Hostname:      new(gwtypes.Hostname("gw.com")),
				AllowedRoutes: builder.NewAllowedRoutesFromAllNamespaces(),
			}},
			AllowedListeners: &gwtypes.AllowedListeners{
				Namespaces: &gwtypes.ListenerNamespaces{
					From: new(gwtypes.NamespacesFromAll),
				},
			},
		},
	}
	require.NoError(t, client.Create(ctx, &gw))
	gwOld := gw.DeepCopy()
	gw.Status = gwtypes.GatewayStatus{
		Addresses: []gwtypes.GatewayStatusAddress{{
			Type:  new(gwtypes.IPAddressType),
			Value: "10.0.0.1",
		}},
		Conditions: []metav1.Condition{
			programmedCondition(gw.Generation),
			acceptedCondition(gw.Generation),
		},
		Listeners: []gwtypes.ListenerStatus{{
			Name:           "gw-http",
			SupportedKinds: httpRouteSupportedKinds(),
			Conditions:     []metav1.Condition{acceptedCondition(gw.Generation), programmedCondition(gw.Generation)},
		}},
	}
	require.NoError(t, client.Status().Patch(ctx, &gw, ctrlclient.MergeFrom(gwOld)))

	ls := gwtypes.ListenerSet{
		Namespace:    ns.Name,
		GenerateName: "ls-",
		Spec: gwtypes.ListenerSetSpec{
			ParentRef: gwtypes.ParentGatewayReference{
				Name: gwtypes.ObjectName(gw.Name),
			},
			Listeners: []gwtypes.ListenerEntry{{
				Name:          "ls-http",
				Port:          80,
				Protocol:      gwtypes.HTTPProtocolType,
				Hostname:      new(gwtypes.Hostname("ls.com")),
				AllowedRoutes: builder.NewAllowedRoutesFromAllNamespaces(),
			}},
		},
	}
	require.NoError(t, client.Create(ctx, &ls))
	// Simulate the operator, which writes the ListenerSet status.
	lsOld := ls.DeepCopy()
	ls.Status = gwtypes.ListenerSetStatus{
		Conditions: []metav1.Condition{
			acceptedCondition(ls.Generation),
			programmedCondition(ls.Generation),
		},
		Listeners: []gwtypes.ListenerEntryStatus{{
			Name:           "ls-http",
			SupportedKinds: httpRouteSupportedKinds(),
			Conditions:     []metav1.Condition{acceptedCondition(ls.Generation), programmedCondition(ls.Generation)},
		}},
	}
	require.NoError(t, client.Status().Patch(ctx, &ls, ctrlclient.MergeFrom(lsOld)))

	route := gwtypes.HTTPRoute{
		Namespace:    ns.Name,
		GenerateName: "httproute-",
		Spec: gwtypes.HTTPRouteSpec{
			CommonRouteSpec: gwtypes.CommonRouteSpec{
				ParentRefs: []gwtypes.ParentReference{
					{
						Name: gwtypes.ObjectName(gw.Name),
					},
					{
						Kind:        new(gwtypes.KindListenerSet),
						Name:        gwtypes.ObjectName(ls.Name),
						SectionName: new(gwtypes.SectionName("gw-http")),
					},
				},
			},
			Rules: []gwtypes.HTTPRouteRule{{
				BackendRefs: builder.NewHTTPBackendRef(svc.Name).ToSlice(),
			}},
		},
	}
	require.NoError(t, client.Create(ctx, &route))

	t.Log("verifying that the ListenerSet parentRef to a listener of the Gateway gets NoMatchingParent")
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		gatewayStatus, setStatus := httpRouteParentStatuses(ctx, c, client, &route)
		assertParentAccepted(c, gatewayStatus, metav1.ConditionTrue, string(gwtypes.RouteReasonAccepted))
		assertParentAccepted(c, setStatus, metav1.ConditionFalse, string(gwtypes.RouteReasonNoMatchingParent))
	}, consts.WaitTime, consts.TickTime)

	t.Log("verifying that the ListenerSet parentRef to a listener of the set gets accepted")
	routeOld := route.DeepCopy()
	route.Spec.ParentRefs[1].SectionName = new(gwtypes.SectionName("ls-http"))
	require.NoError(t, client.Patch(ctx, &route, ctrlclient.MergeFrom(routeOld)))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		gatewayStatus, setStatus := httpRouteParentStatuses(ctx, c, client, &route)
		assertParentAccepted(c, gatewayStatus, metav1.ConditionTrue, string(gwtypes.RouteReasonAccepted))
		assertParentAccepted(c, setStatus, metav1.ConditionTrue, string(gwtypes.RouteReasonAccepted))
	}, consts.WaitTime, consts.TickTime)

	t.Log("verifying that the ListenerSet status entry is removed when the set is deleted")
	require.NoError(t, client.Delete(ctx, &ls))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		gatewayStatus, setStatus := httpRouteParentStatuses(ctx, c, client, &route)
		assert.Nil(c, setStatus, "the ListenerSet status entry should be removed")
		assertParentAccepted(c, gatewayStatus, metav1.ConditionTrue, string(gwtypes.RouteReasonAccepted))
	}, consts.WaitTime, consts.TickTime)
}

// httpRouteParentStatuses returns the route status entries for its Gateway
// and ListenerSet parentRefs, nil when the entry is missing.
func httpRouteParentStatuses(
	ctx context.Context, c *assert.CollectT, client ctrlclient.Client, route *gwtypes.HTTPRoute,
) (gatewayStatus, setStatus *gwtypes.RouteParentStatus) {
	var current gwtypes.HTTPRoute
	if !assert.NoError(c, client.Get(ctx, ctrlclient.ObjectKeyFromObject(route), &current)) {
		return nil, nil
	}
	for i := range current.Status.Parents {
		parent := &current.Status.Parents[i]
		if parent.ControllerName != gateway.GetControllerName() {
			continue
		}
		if parent.ParentRef.Kind != nil && *parent.ParentRef.Kind == gwtypes.KindListenerSet {
			setStatus = parent
		} else {
			gatewayStatus = parent
		}
	}
	return gatewayStatus, setStatus
}

func assertParentAccepted(c *assert.CollectT, parent *gwtypes.RouteParentStatus, status metav1.ConditionStatus, reason string) {
	if !assert.NotNil(c, parent, "missing route parent status") {
		return
	}
	cond := meta.FindStatusCondition(parent.Conditions, string(gwtypes.RouteConditionAccepted))
	if !assert.NotNil(c, cond, "missing Accepted condition for parent %s", parent.ParentRef.Name) {
		return
	}
	assert.Equal(c, status, cond.Status, "Accepted status for parent %s", parent.ParentRef.Name)
	assert.Equal(c, reason, cond.Reason, "Accepted reason for parent %s", parent.ParentRef.Name)
}

func acceptedCondition(generation int64) metav1.Condition {
	return metav1.Condition{
		Type:               "Accepted",
		Status:             metav1.ConditionTrue,
		Reason:             "Accepted",
		LastTransitionTime: metav1.Now(),
		ObservedGeneration: generation,
	}
}

func programmedCondition(generation int64) metav1.Condition {
	return metav1.Condition{
		Type:               "Programmed",
		Status:             metav1.ConditionTrue,
		Reason:             "Programmed",
		LastTransitionTime: metav1.Now(),
		ObservedGeneration: generation,
	}
}

func httpRouteSupportedKinds() []gwtypes.RouteGroupKind {
	return []gwtypes.RouteGroupKind{{
		Group: new(gwtypes.Group(gatewayv1.GroupVersion.Group)),
		Kind:  "HTTPRoute",
	}}
}
