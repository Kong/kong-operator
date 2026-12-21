package gateway

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/samber/mo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers"
	"github.com/kong/kong-operator/v2/ingress-controller/pkg/manager/scheme"
	"github.com/kong/kong-operator/v2/ingress-controller/test/mocks"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// routeRecordingDataPlane is a mocks.Dataplane that records the objects
// passed to UpdateObject and DeleteObject.
type routeRecordingDataPlane struct {
	mocks.Dataplane

	updated []client.Object
	deleted []client.Object
}

func (d *routeRecordingDataPlane) UpdateObject(obj client.Object) error {
	d.updated = append(d.updated, obj)
	return nil
}

func (d *routeRecordingDataPlane) DeleteObject(obj client.Object) error {
	d.deleted = append(d.deleted, obj)
	return nil
}

func TestHTTPRouteReconciler_GatewayStatusDecidesStoreOperation(t *testing.T) {
	const (
		namespace  = "default"
		gwName     = "gw"
		routeName  = "route"
		generation = int64(2)
	)
	condition := func(conditionType string, status metav1.ConditionStatus, reason string) metav1.Condition {
		return metav1.Condition{
			Type:               conditionType,
			Status:             status,
			Reason:             reason,
			ObservedGeneration: generation,
			LastTransitionTime: metav1.Now(),
		}
	}
	gatewayAccepted := condition(string(gwtypes.GatewayConditionAccepted), metav1.ConditionTrue, string(gwtypes.GatewayReasonAccepted))
	gatewayAcceptedListenersNotValid := condition(string(gwtypes.GatewayConditionAccepted), metav1.ConditionTrue, string(gwtypes.GatewayReasonListenersNotValid))
	gatewayNotAccepted := condition(string(gwtypes.GatewayConditionAccepted), metav1.ConditionFalse, "InvalidParameters")
	gatewayProgrammed := condition(string(gwtypes.GatewayConditionProgrammed), metav1.ConditionTrue, string(gwtypes.GatewayReasonProgrammed))
	gatewayNotProgrammed := condition(string(gwtypes.GatewayConditionProgrammed), metav1.ConditionFalse, "DependenciesNotReady")
	controlPlaneNotReady := condition("ControlPlaneReady", metav1.ConditionFalse, "WaitingToBecomeReady")

	listenerProgrammed := func(status metav1.ConditionStatus, reason gwtypes.ListenerConditionReason) gwtypes.ListenerStatus {
		return gwtypes.ListenerStatus{
			Name:           "http",
			SupportedKinds: []gwtypes.RouteGroupKind{{Group: new(gwtypes.V1Group), Kind: "HTTPRoute"}},
			Conditions: []metav1.Condition{
				condition(string(gwtypes.ListenerConditionAccepted), metav1.ConditionTrue, string(gwtypes.ListenerReasonAccepted)),
				condition(string(gwtypes.ListenerConditionProgrammed), status, string(reason)),
			},
		}
	}

	gatewayNN := controllers.NewOptionalNamespacedName(mo.Some(k8stypes.NamespacedName{Namespace: namespace, Name: gwName}))
	noGatewayNN := controllers.NewOptionalNamespacedName(mo.None[k8stypes.NamespacedName]())

	testCases := []struct {
		name              string
		gatewayNN         controllers.OptionalNamespacedName
		gatewayConditions []metav1.Condition
		listenerStatus    gwtypes.ListenerStatus
		expectUpdated     bool
		expectDeleted     bool
		expectRequeue     bool
	}{
		{
			name:              "operator-managed, gateway programmed, controlplane not ready: route is stored",
			gatewayNN:         gatewayNN,
			gatewayConditions: []metav1.Condition{gatewayAccepted, gatewayProgrammed, controlPlaneNotReady},
			listenerStatus:    listenerProgrammed(metav1.ConditionTrue, gwtypes.ListenerReasonProgrammed),
			expectUpdated:     true,
		},
		{
			name:              "operator-managed, gateway not programmed, listener programmed: route is stored",
			gatewayNN:         gatewayNN,
			gatewayConditions: []metav1.Condition{gatewayAccepted, gatewayNotProgrammed, controlPlaneNotReady},
			listenerStatus:    listenerProgrammed(metav1.ConditionTrue, gwtypes.ListenerReasonProgrammed),
			expectUpdated:     true,
		},
		{
			name:              "operator-managed, gateway accepted with reason ListenersNotValid, listener programmed: route is stored",
			gatewayNN:         gatewayNN,
			gatewayConditions: []metav1.Condition{gatewayAcceptedListenersNotValid, gatewayNotProgrammed, controlPlaneNotReady},
			listenerStatus:    listenerProgrammed(metav1.ConditionTrue, gwtypes.ListenerReasonProgrammed),
			expectUpdated:     true,
		},
		{
			name:              "operator-managed, gateway not programmed, listener not programmed with reason Programmed: route is not removed",
			gatewayNN:         gatewayNN,
			gatewayConditions: []metav1.Condition{gatewayAccepted, gatewayNotProgrammed, controlPlaneNotReady},
			listenerStatus:    listenerProgrammed(metav1.ConditionFalse, gwtypes.ListenerReasonProgrammed),
			expectRequeue:     true,
		},
		{
			name:              "operator-managed, gateway not programmed, listener not programmed with reason Pending: route is not removed",
			gatewayNN:         gatewayNN,
			gatewayConditions: []metav1.Condition{gatewayAccepted, gatewayNotProgrammed, controlPlaneNotReady},
			listenerStatus:    listenerProgrammed(metav1.ConditionFalse, gwtypes.ListenerReasonPending),
			expectRequeue:     true,
		},
		{
			name:              "operator-managed, listener not programmed with reason Invalid: route is removed",
			gatewayNN:         gatewayNN,
			gatewayConditions: []metav1.Condition{gatewayAccepted, gatewayNotProgrammed},
			listenerStatus:    listenerProgrammed(metav1.ConditionFalse, gwtypes.ListenerReasonInvalid),
			expectDeleted:     true,
		},
		{
			name:              "operator-managed, gateway not accepted: route is not stored",
			gatewayNN:         gatewayNN,
			gatewayConditions: []metav1.Condition{gatewayNotAccepted, gatewayNotProgrammed},
			listenerStatus:    listenerProgrammed(metav1.ConditionTrue, gwtypes.ListenerReasonProgrammed),
			expectRequeue:     true,
		},
		{
			name:              "unmanaged, gateway not programmed, listener programmed: route is not stored",
			gatewayNN:         noGatewayNN,
			gatewayConditions: []metav1.Condition{gatewayAccepted, gatewayNotProgrammed},
			listenerStatus:    listenerProgrammed(metav1.ConditionTrue, gwtypes.ListenerReasonProgrammed),
			expectRequeue:     true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gwc := &gwtypes.GatewayClass{
				Name: "kong",
				Spec: gwtypes.GatewayClassSpec{ControllerName: GetControllerName()},
			}
			gw := &gwtypes.Gateway{
				Name:       gwName,
				Namespace:  namespace,
				Generation: generation,
				Spec: gwtypes.GatewaySpec{
					GatewayClassName: "kong",
					Listeners: []gwtypes.Listener{{
						Name:     "http",
						Port:     80,
						Protocol: gwtypes.HTTPProtocolType,
					}},
				},
				Status: gwtypes.GatewayStatus{
					Conditions: tc.gatewayConditions,
					Listeners:  []gwtypes.ListenerStatus{tc.listenerStatus},
				},
			}
			svc := &corev1.Service{
				Name:      "backend",
				Namespace: namespace,
				Spec: corev1.ServiceSpec{
					Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt(80)}},
				},
			}
			route := &gwtypes.HTTPRoute{
				Name:      routeName,
				Namespace: namespace,
				Spec: gwtypes.HTTPRouteSpec{
					CommonRouteSpec: gwtypes.CommonRouteSpec{
						// The API server sets these defaults; the fake client does not.
						ParentRefs: []gwtypes.ParentReference{{
							Group: new(gwtypes.Group(gwtypes.GroupName)),
							Kind:  new(gwtypes.Kind("Gateway")),
							Name:  gwName,
						}},
					},
					Rules: []gwtypes.HTTPRouteRule{{
						BackendRefs: []gwtypes.HTTPBackendRef{{
							Group: new(gwtypes.Group("")),
							Kind:  new(gwtypes.Kind("Service")),
							Name:  "backend",
							Port:  new(gwtypes.PortNumber(80)),
						}},
					}},
				},
			}
			dp := &routeRecordingDataPlane{}
			r := &HTTPRouteReconciler{
				Client: fakeclient.NewClientBuilder().
					WithScheme(scheme.Get()).
					WithObjects(gwc, gw, svc, route).
					WithStatusSubresource(gw, route).
					Build(),
				Log:             logr.Discard(),
				Scheme:          scheme.Get(),
				DataplaneClient: dp,
				GatewayNN:       tc.gatewayNN,
			}

			res, err := r.Reconcile(t.Context(), ctrl.Request{Namespace: namespace, Name: routeName})
			require.NoError(t, err)

			if tc.expectUpdated {
				require.Len(t, dp.updated, 1)
				assert.Equal(t, routeName, dp.updated[0].GetName())
			} else {
				assert.Empty(t, dp.updated)
			}
			if tc.expectDeleted {
				require.Len(t, dp.deleted, 1)
				assert.Equal(t, routeName, dp.deleted[0].GetName())
			} else {
				assert.Empty(t, dp.deleted)
			}
			assert.Equal(t, tc.expectRequeue, res.Requeue) //nolint:staticcheck // Requeue is what the reconciler returns.
		})
	}
}
