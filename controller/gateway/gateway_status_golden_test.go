package gateway

import (
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	controllerruntimeclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	kcfgdataplane "github.com/kong/kong-operator/v2/api/gateway-operator/dataplane"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	gatewayutils "github.com/kong/kong-operator/v2/pkg/utils/gateway"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	"github.com/kong/kong-operator/v2/pkg/vars"
)

// TestGatewayStatusGolden pins the whole Gateway.status for a Gateway without
// ListenerSets, with the ListenerSet CRD present and absent. It must pass on
// the branch as it is, before any status refactor.
func TestGatewayStatusGolden(t *testing.T) {
	for _, installed := range []bool{true, false} {
		t.Run(fmt.Sprintf("listenerSetInstalled=%t", installed), func(t *testing.T) {
			ctx := t.Context()

			gw := &gwtypes.Gateway{
				APIVersion: gatewayv1.GroupVersion.String(),
				Kind:       "Gateway",
				Name:       "test-gateway",
				Namespace:  "test-namespace",
				UID:        types.UID("test-gateway-uid"),
				Generation: 1,
				Spec: gatewayv1.GatewaySpec{
					GatewayClassName: "test-gatewayclass",
					Listeners: []gatewayv1.Listener{
						{
							Name:     "http",
							Protocol: gatewayv1.HTTPProtocolType,
							Port:     80,
							AllowedRoutes: &gatewayv1.AllowedRoutes{
								Namespaces: &gatewayv1.RouteNamespaces{From: new(gatewayv1.NamespacesFromSame)},
							},
						},
					},
				},
			}
			gwc := &gatewayv1.GatewayClass{
				Name: "test-gatewayclass",
				Spec: gatewayv1.GatewayClassSpec{
					ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
				},
				Status: gatewayv1.GatewayClassStatus{
					Conditions: []metav1.Condition{{
						Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
						Status:             metav1.ConditionTrue,
						Reason:             string(gatewayv1.GatewayClassReasonAccepted),
						Message:            "the gatewayclass has been accepted by the controller",
						LastTransitionTime: metav1.Now(),
					}},
				},
			}
			dp := &operatorv1beta1.DataPlane{
				Name:      "test-dataplane",
				Namespace: "test-namespace",
				Status: operatorv1beta1.DataPlaneStatus{
					Conditions: []metav1.Condition{
						k8sutils.NewCondition(kcfgdataplane.ReadyType, metav1.ConditionTrue, kcfgdataplane.ResourceReadyReason, ""),
					},
				},
			}
			cp := &gwtypes.ControlPlane{
				Name:      "test-controlplane",
				Namespace: "test-namespace",
				Spec: gwtypes.ControlPlaneSpec{
					DataPlane: gwtypes.ControlPlaneDataPlaneTarget{
						Type: gwtypes.ControlPlaneDataPlaneTargetRefType,
						Ref:  &gwtypes.ControlPlaneDataPlaneTargetRef{Name: "test-dataplane"},
					},
				},
				Status: gwtypes.ControlPlaneStatus{
					Conditions: []metav1.Condition{
						k8sutils.NewCondition(kcfgdataplane.ReadyType, metav1.ConditionTrue, kcfgdataplane.ResourceReadyReason, ""),
					},
				},
			}
			netpol := &networkingv1.NetworkPolicy{
				Name:      "test-networkpolicy",
				Namespace: "test-namespace",
			}
			adminSvc := &corev1.Service{
				Name:      "test-admin-service",
				Namespace: "test-namespace",
				Labels: map[string]string{
					consts.DataPlaneServiceTypeLabel:     string(consts.DataPlaneAdminServiceLabelValue),
					consts.GatewayOperatorManagedByLabel: string(consts.DataPlaneManagedLabelValue),
				},
				Spec: corev1.ServiceSpec{
					ClusterIP: corev1.ClusterIPNone,
				},
			}
			ingressSvc := &corev1.Service{
				Name:      "test-ingress-service",
				Namespace: "test-namespace",
				Labels: map[string]string{
					consts.DataPlaneServiceTypeLabel:     string(consts.DataPlaneIngressServiceLabelValue),
					consts.GatewayOperatorManagedByLabel: string(consts.DataPlaneManagedLabelValue),
				},
				Spec: corev1.ServiceSpec{
					ClusterIP: "10.96.1.50",
				},
			}

			for _, o := range []controllerruntimeclient.Object{dp, cp, netpol} {
				k8sutils.SetOwnerForObject(o, gw)
				gatewayutils.LabelObjectAsGatewayManaged(o, gw.Name)
			}
			for _, o := range []controllerruntimeclient.Object{adminSvc, ingressSvc} {
				k8sutils.SetOwnerForObject(o, dp)
			}

			objs := []controllerruntimeclient.Object{gw, gwc, dp, cp, netpol, adminSvc, ingressSvc}
			cl := fakectrlruntimeclient.NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(objs...).
				WithStatusSubresource(objs...).
				Build()
			r := Reconciler{
				Client:               cl,
				listenerSetInstalled: installed,
				DataPlaneIPFamily:    ipfamily.Dual,
			}

			key := types.NamespacedName{Namespace: "test-namespace", Name: "test-gateway"}
			for range 8 {
				var current gwtypes.Gateway
				require.NoError(t, r.Get(ctx, key, &current))
				_, err := r.Reconcile(ctx, &current)
				require.NoError(t, err)
			}

			var got gwtypes.Gateway
			require.NoError(t, r.Get(ctx, key, &got))

			group := gatewayv1.Group(gatewayv1.GroupVersion.Group)
			routeKind := func(kind gatewayv1.Kind) gatewayv1.RouteGroupKind {
				return gatewayv1.RouteGroupKind{Group: &group, Kind: kind}
			}
			want := gatewayv1.GatewayStatus{
				Addresses: []gatewayv1.GatewayStatusAddress{{
					Type:  new(gatewayv1.IPAddressType),
					Value: "10.96.1.50",
				}},
				Conditions: []metav1.Condition{
					{
						Type:               string(gatewayv1.GatewayConditionAccepted),
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
						Reason:             string(gatewayv1.GatewayReasonAccepted),
						Message:            "All listeners are accepted.",
					},
					{
						Type:               string(gatewayv1.GatewayConditionProgrammed),
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
						Reason:             string(gatewayv1.GatewayReasonProgrammed),
					},
					{
						Type:               "DataPlaneReady",
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
						Reason:             "Ready",
					},
					{
						Type:               "ControlPlaneReady",
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
						Reason:             "Ready",
					},
					{
						Type:               "GatewayService",
						Status:             metav1.ConditionTrue,
						ObservedGeneration: 1,
						Reason:             "Ready",
					},
				},
				Listeners: []gatewayv1.ListenerStatus{{
					Name: "http",
					SupportedKinds: []gatewayv1.RouteGroupKind{
						routeKind("GRPCRoute"),
						routeKind("HTTPRoute"),
					},
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionFalse,
							ObservedGeneration: 1,
							Reason:             string(gatewayv1.ListenerReasonNoConflicts),
						},
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionTrue,
							ObservedGeneration: 1,
							Reason:             string(gatewayv1.ListenerReasonAccepted),
						},
						{
							Type:               string(gatewayv1.ListenerConditionProgrammed),
							Status:             metav1.ConditionTrue,
							ObservedGeneration: 1,
							Reason:             string(gatewayv1.ListenerReasonProgrammed),
						},
						{
							Type:               string(gatewayv1.ListenerConditionResolvedRefs),
							Status:             metav1.ConditionTrue,
							ObservedGeneration: 1,
							Reason:             string(gatewayv1.ListenerReasonResolvedRefs),
							Message:            "Listeners' references are accepted.",
						},
					},
				}},
			}
			if installed {
				want.AttachedListenerSets = new(int32(0))
			}
			if diff := cmp.Diff(want, got.Status, cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime")); diff != "" {
				t.Errorf("Gateway.status mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
