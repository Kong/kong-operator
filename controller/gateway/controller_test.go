package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	"github.com/go-logr/logr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	controllerruntimeclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	kcfgconsts "github.com/kong/kong-operator/v2/api/common/consts"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1 "github.com/kong/kong-operator/v2/api/configuration/v1"
	kcfgdataplane "github.com/kong/kong-operator/v2/api/gateway-operator/dataplane"
	kcfggateway "github.com/kong/kong-operator/v2/api/gateway-operator/gateway"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/metadata"
	gatewayutils "github.com/kong/kong-operator/v2/pkg/utils/gateway"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
	"github.com/kong/kong-operator/v2/pkg/vars"
)

func TestGatewayReconciler_Reconcile(t *testing.T) {
	testCases := []struct {
		name                     string
		gatewayReq               reconcile.Request
		gatewayClass             *gatewayv1.GatewayClass
		gateway                  *gwtypes.Gateway
		gatewaySubResources      []controllerruntimeclient.Object
		dataplaneSubResources    []controllerruntimeclient.Object
		controlplaneSubResources []controllerruntimeclient.Object
		testBody                 func(t *testing.T, reconciler Reconciler, gatewayReq reconcile.Request)
	}{
		{
			name: "gateway class not found - reconciliation should fail",
			gatewayReq: reconcile.Request{
				NamespacedName: types.NamespacedName{
					Namespace: "test-namespace",
					Name:      "test-gateway",
				},
			},
			gateway: &gwtypes.Gateway{
				APIVersion: "gateway.networking.k8s.io/v1beta1",
				Kind:       "Gateway",
				Name:       "test-gateway",
				Namespace:  "test-namespace",
				UID:        types.UID(uuid.NewString()),
				Spec: gatewayv1.GatewaySpec{
					GatewayClassName: "not-existing-gatewayclass",
				},
			},
			testBody: func(t *testing.T, r Reconciler, gatewayReq reconcile.Request) {
				ctx := t.Context()
				gateway := new(gwtypes.Gateway)
				require.NoError(t, r.Get(ctx, gatewayReq.NamespacedName, gateway))
				_, err := r.Reconcile(ctx, gateway)
				require.Error(t, err)
			},
		},
		{
			name: "gateway class found, but controller name is not matching - gateway is ignored",
			gatewayReq: reconcile.Request{
				NamespacedName: types.NamespacedName{
					Namespace: "test-namespace",
					Name:      "test-gateway",
				},
			},
			gateway: &gwtypes.Gateway{
				APIVersion: "gateway.networking.k8s.io/v1beta1",
				Kind:       "Gateway",
				Name:       "test-gateway",
				Namespace:  "test-namespace",
				UID:        types.UID(uuid.NewString()),
				Spec: gatewayv1.GatewaySpec{
					GatewayClassName: "test-gatewayclass",
				},
			},
			gatewayClass: &gatewayv1.GatewayClass{
				Name: "test-gatewayclass",
				Spec: gatewayv1.GatewayClassSpec{
					ControllerName: gatewayv1.GatewayController("not-existing-controller"),
				},
				Status: gatewayv1.GatewayClassStatus{
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
							Status:             metav1.ConditionTrue,
							ObservedGeneration: 0,
							LastTransitionTime: metav1.Now(),
							Reason:             string(gatewayv1.GatewayClassReasonAccepted),
							Message:            "the gatewayclass has been accepted by the controller",
						},
					},
				},
			},
			testBody: func(t *testing.T, r Reconciler, gatewayReq reconcile.Request) {
				ctx := t.Context()
				gateway := new(gwtypes.Gateway)
				require.NoError(t, r.Get(ctx, gatewayReq.NamespacedName, gateway))
				res, err := r.Reconcile(ctx, gateway)
				require.NoError(t, err, "reconciliation should not return an error")
				require.Equal(t, reconcile.Result{}, res, "reconciliation should not return a requeue")

				var gw gwtypes.Gateway
				require.NoError(t, r.Get(ctx, gatewayReq.NamespacedName, &gw))

				require.Empty(t, gw.GetFinalizers(), "gateway should not have any finalizers as it's ignored")
			},
		},
		{
			name: "service connectivity",
			gatewayReq: reconcile.Request{
				NamespacedName: types.NamespacedName{
					Namespace: "test-namespace",
					Name:      "test-gateway",
				},
			},
			gatewayClass: &gatewayv1.GatewayClass{
				Name: "test-gatewayclass",
				Spec: gatewayv1.GatewayClassSpec{
					ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
				},
				Status: gatewayv1.GatewayClassStatus{
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
							Status:             metav1.ConditionTrue,
							ObservedGeneration: 0,
							LastTransitionTime: metav1.Now(),
							Reason:             string(gatewayv1.GatewayClassReasonAccepted),
							Message:            "the gatewayclass has been accepted by the controller",
						},
					},
				},
			},
			gateway: &gwtypes.Gateway{
				APIVersion: "gateway.networking.k8s.io/v1beta1",
				Kind:       "Gateway",
				Name:       "test-gateway",
				Namespace:  "test-namespace",
				UID:        types.UID(uuid.NewString()),
				Spec: gatewayv1.GatewaySpec{
					GatewayClassName: "test-gatewayclass",
				},
			},
			gatewaySubResources: []controllerruntimeclient.Object{
				&operatorv1beta1.DataPlane{
					Name:      "test-dataplane",
					Namespace: "test-namespace",
					UID:       types.UID(uuid.NewString()),
					Status: operatorv1beta1.DataPlaneStatus{
						Conditions: []metav1.Condition{
							k8sutils.NewCondition(kcfgdataplane.ReadyType, metav1.ConditionTrue, kcfgdataplane.ResourceReadyReason, ""),
						},
					},
				},
				&gwtypes.ControlPlane{
					Name:      "test-controlplane",
					Namespace: "test-namespace",
					UID:       types.UID(uuid.NewString()),
					Spec: gwtypes.ControlPlaneSpec{
						DataPlane: gwtypes.ControlPlaneDataPlaneTarget{
							Type: gwtypes.ControlPlaneDataPlaneTargetRefType,
							Ref: &gwtypes.ControlPlaneDataPlaneTargetRef{
								Name: "test-dataplane",
							},
						},
					},
					Status: gwtypes.ControlPlaneStatus{
						Conditions: []metav1.Condition{
							k8sutils.NewCondition(kcfgdataplane.ReadyType, metav1.ConditionTrue, kcfgdataplane.ResourceReadyReason, ""),
						},
					},
				},
				&networkingv1.NetworkPolicy{
					Namespace: "test-namespace",
					Name:      "test-networkpolicy",
				},
			},
			dataplaneSubResources: []controllerruntimeclient.Object{
				&corev1.Service{
					Name:      "test-admin-service",
					Namespace: "test-namespace",
					Labels: map[string]string{
						consts.DataPlaneServiceTypeLabel:     string(consts.DataPlaneAdminServiceLabelValue),
						consts.GatewayOperatorManagedByLabel: string(consts.DataPlaneManagedLabelValue),
					},
					Spec: corev1.ServiceSpec{
						ClusterIP: corev1.ClusterIPNone,
					},
				},
				&corev1.Service{
					Name:      "test-ingress-service",
					Namespace: "test-namespace",
					Labels: map[string]string{
						consts.DataPlaneServiceTypeLabel:     string(consts.DataPlaneIngressServiceLabelValue),
						consts.GatewayOperatorManagedByLabel: string(consts.DataPlaneManagedLabelValue),
					},
				},
			},
			testBody: func(t *testing.T, reconciler Reconciler, gatewayReq reconcile.Request) {
				ctx := t.Context()
				reconcileGateway := func(req reconcile.Request) error {
					gateway := new(gwtypes.Gateway)
					require.NoError(t, reconciler.Get(ctx, req.NamespacedName, gateway))
					_, err := reconciler.Reconcile(ctx, gateway)
					return err
				}

				// These addresses are just placeholders, their value doesn't matter. No check is performed in the Gateway-controller,
				// apart from the existence of an address.
				clusterIP := "10.96.1.50"
				loadBalancerIP := "172.18.1.18"
				otherBalancerIP := "172.18.1.19"
				exampleHostname := "host.example.com"

				t.Log("first reconciliation, the dataplane has no IP assigned")
				// the dataplane service starts with no IP assigned, the gateway must be not ready
				err := reconcileGateway(gatewayReq)
				require.NoError(t, err, "reconciliation returned an error")

				t.Log("verifying the gateway gets finalizers assigned")
				var gateway gwtypes.Gateway
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &gateway))
				require.ElementsMatch(t, gateway.GetFinalizers(), []string{
					string(GatewayFinalizerCleanupControlPlanes),
					string(GatewayFinalizerCleanupDataPlanes),
					string(GatewayFinalizerCleanupNetworkPolicies),
				})

				// need to trigger the Reconcile again because the first one only updated the finalizers
				err = reconcileGateway(gatewayReq)
				require.NoError(t, err, "reconciliation returned an error")
				// need to trigger the Reconcile again because the previous updated the Gateway Status
				err = reconcileGateway(gatewayReq)
				require.NoError(t, err, "reconciliation returned an error")
				// need to trigger the Reconcile again because the previous updated the NetworkPolicy
				err = reconcileGateway(gatewayReq)
				require.NoError(t, err, "reconciliation returned an error")

				var currentGateway gwtypes.Gateway
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &currentGateway))
				require.False(t, k8sutils.IsProgrammed(gatewayConditionsAndListenersAware(&currentGateway)))
				condition, found := k8sutils.GetCondition(kcfggateway.GatewayServiceType, gatewayConditionsAndListenersAware(&currentGateway))
				require.True(t, found)
				require.Equal(t, metav1.ConditionFalse, condition.Status)
				require.Equal(t, kcfggateway.GatewayReasonServiceError, kcfgconsts.ConditionReason(condition.Reason))
				require.Empty(t, currentGateway.Status.Addresses)

				t.Log("adding a ClusterIP to the dataplane service")
				dataplaneService := &corev1.Service{}
				require.NoError(t, reconciler.Get(ctx, types.NamespacedName{Namespace: "test-namespace", Name: "test-ingress-service"}, dataplaneService))
				dataplaneService.Spec = corev1.ServiceSpec{
					ClusterIP: clusterIP,
					Type:      corev1.ServiceTypeClusterIP,
				}
				require.NoError(t, reconciler.Update(ctx, dataplaneService))
				err = reconcileGateway(gatewayReq)
				require.NoError(t, err, "reconciliation returned an error")
				// the dataplane service now has a clusterIP assigned, the gateway must be ready
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &currentGateway))
				require.True(t, k8sutils.IsProgrammed(gatewayConditionsAndListenersAware(&currentGateway)))
				condition, found = k8sutils.GetCondition(kcfggateway.GatewayServiceType, gatewayConditionsAndListenersAware(&currentGateway))
				require.True(t, found)
				require.Equal(t, metav1.ConditionTrue, condition.Status)
				require.Equal(t, kcfgdataplane.ResourceReadyReason, kcfgconsts.ConditionReason(condition.Reason))
				require.Equal(t,
					[]gwtypes.GatewayStatusAddress{
						{
							Type:  new(gatewayv1.IPAddressType),
							Value: clusterIP,
						},
					},
					currentGateway.Status.Addresses,
				)

				t.Log("adding a LoadBalancer IP to the dataplane service")
				dataplaneService.Spec.Type = corev1.ServiceTypeLoadBalancer
				loadBalancerStatus := corev1.ServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{
						Ingress: []corev1.LoadBalancerIngress{
							{
								IP: loadBalancerIP,
							},
							{
								IP: otherBalancerIP,
							},
						},
					},
				}
				loadBalancerAddresses := []gwtypes.GatewayStatusAddress{
					{
						Type:  new(gatewayv1.IPAddressType),
						Value: loadBalancerIP,
					},
					{
						Type:  new(gatewayv1.IPAddressType),
						Value: otherBalancerIP,
					},
				}
				require.NoError(t, reconciler.Update(ctx, dataplaneService))
				dataplaneService.Status = loadBalancerStatus
				require.NoError(t, reconciler.Client.Status().Update(ctx, dataplaneService))
				err = reconcileGateway(gatewayReq)
				require.NoError(t, err, "reconciliation returned an error")
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &currentGateway))
				require.True(t, k8sutils.IsProgrammed(gatewayConditionsAndListenersAware(&currentGateway)))
				condition, found = k8sutils.GetCondition(kcfggateway.GatewayServiceType, gatewayConditionsAndListenersAware(&currentGateway))
				require.True(t, found)
				require.Equal(t, metav1.ConditionTrue, condition.Status)
				require.Equal(t, kcfgdataplane.ResourceReadyReason, kcfgconsts.ConditionReason(condition.Reason))
				require.Equal(t, loadBalancerAddresses, currentGateway.Status.Addresses)

				t.Log("dataplane becomes not ready, its service keeps the LoadBalancer addresses")
				dataplane := new(operatorv1beta1.DataPlane)
				require.NoError(t, reconciler.Get(ctx, types.NamespacedName{Namespace: "test-namespace", Name: "test-dataplane"}, dataplane))
				k8sutils.SetCondition(
					k8sutils.NewConditionWithGeneration(
						kcfgdataplane.ReadyType,
						metav1.ConditionFalse,
						kcfgdataplane.WaitingToBecomeReadyReason,
						kcfgdataplane.WaitingToBecomeReadyMessage,
						dataplane.Generation,
					),
					dataplane,
				)
				require.NoError(t, reconciler.Status().Update(ctx, dataplane))
				// The first reconciliation records the condition transition, the next one reaches the addresses.
				require.NoError(t, reconcileGateway(gatewayReq))
				require.NoError(t, reconcileGateway(gatewayReq))
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &currentGateway))
				require.Equal(t, loadBalancerAddresses, currentGateway.Status.Addresses)

				t.Log("dataplane not ready, its service has no address: the stale addresses are removed")
				dataplaneService.Status = corev1.ServiceStatus{}
				require.NoError(t, reconciler.Client.Status().Update(ctx, dataplaneService))
				require.NoError(t, reconcileGateway(gatewayReq))
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &currentGateway))
				require.Empty(t, currentGateway.Status.Addresses)

				t.Log("dataplane ready again with the LoadBalancer addresses")
				dataplaneService.Status = loadBalancerStatus
				require.NoError(t, reconciler.Client.Status().Update(ctx, dataplaneService))
				require.NoError(t, reconciler.Get(ctx, types.NamespacedName{Namespace: "test-namespace", Name: "test-dataplane"}, dataplane))
				k8sutils.SetReadyWithGeneration(dataplane, dataplane.Generation)
				require.NoError(t, reconciler.Status().Update(ctx, dataplane))
				require.NoError(t, reconcileGateway(gatewayReq))
				require.NoError(t, reconcileGateway(gatewayReq))
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &currentGateway))
				require.Equal(t, loadBalancerAddresses, currentGateway.Status.Addresses)
				require.True(t, k8sutils.IsProgrammed(gatewayConditionsAndListenersAware(&currentGateway)))

				t.Log("controlplane waits to become ready: the gateway stays programmed")
				controlplane := new(gwtypes.ControlPlane)
				require.NoError(t, reconciler.Get(ctx, types.NamespacedName{Namespace: "test-namespace", Name: "test-controlplane"}, controlplane))
				k8sutils.SetCondition(
					k8sutils.NewCondition(
						kcfgdataplane.ReadyType,
						metav1.ConditionFalse,
						kcfgdataplane.WaitingToBecomeReadyReason,
						kcfgdataplane.WaitingToBecomeReadyMessage,
					),
					controlplane,
				)
				require.NoError(t, reconciler.Status().Update(ctx, controlplane))
				require.NoError(t, reconcileGateway(gatewayReq))
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &currentGateway))
				require.True(t, k8sutils.IsProgrammed(gatewayConditionsAndListenersAware(&currentGateway)))
				condition, found = k8sutils.GetCondition(kcfggateway.ControlPlaneReadyType, gatewayConditionsAndListenersAware(&currentGateway))
				require.True(t, found)
				require.Equal(t, metav1.ConditionFalse, condition.Status)
				require.Equal(t, string(kcfgdataplane.WaitingToBecomeReadyReason), condition.Reason)

				t.Log("controlplane ready again: the gateway stays programmed")
				require.NoError(t, reconciler.Get(ctx, types.NamespacedName{Namespace: "test-namespace", Name: "test-controlplane"}, controlplane))
				k8sutils.SetReady(controlplane)
				require.NoError(t, reconciler.Status().Update(ctx, controlplane))
				require.NoError(t, reconcileGateway(gatewayReq))
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &currentGateway))
				require.True(t, k8sutils.IsProgrammed(gatewayConditionsAndListenersAware(&currentGateway)))
				require.True(t, k8sutils.HasConditionTrue(kcfggateway.ControlPlaneReadyType, gatewayConditionsAndListenersAware(&currentGateway)))

				t.Log("replacing LoadBalancer IP with hostname")
				dataplaneService.Status = corev1.ServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{
						Ingress: []corev1.LoadBalancerIngress{
							{
								Hostname: exampleHostname,
							},
						},
					},
				}
				require.NoError(t, reconciler.Client.Status().Update(ctx, dataplaneService))
				err = reconcileGateway(gatewayReq)
				require.NoError(t, err, "reconciliation returned an error")
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &currentGateway))
				require.True(t, k8sutils.IsProgrammed(gatewayConditionsAndListenersAware(&currentGateway)))
				condition, found = k8sutils.GetCondition(kcfggateway.GatewayServiceType, gatewayConditionsAndListenersAware(&currentGateway))
				require.True(t, found)
				require.Equal(t, metav1.ConditionTrue, condition.Status)
				require.Equal(t, kcfgdataplane.ResourceReadyReason, kcfgconsts.ConditionReason(condition.Reason))
				require.Equal(t, []gwtypes.GatewayStatusAddress{
					{
						Type:  new(gatewayv1.HostnameAddressType),
						Value: exampleHostname,
					},
				}, currentGateway.Status.Addresses)

				t.Log("removing the ClusterIP from the dataplane service")
				dataplaneService.Spec = corev1.ServiceSpec{
					ClusterIP: "",
				}
				require.NoError(t, reconciler.Update(ctx, dataplaneService))
				err = reconcileGateway(gatewayReq)
				require.NoError(t, err, "reconciliation returned an error")
				require.NoError(t, reconciler.Get(ctx, gatewayReq.NamespacedName, &currentGateway))
				// the dataplane service has no clusterIP assigned, the gateway must be not ready
				// and no addresses must be assigned
				require.False(t, k8sutils.IsProgrammed(gatewayConditionsAndListenersAware(&currentGateway)))
				condition, found = k8sutils.GetCondition(kcfggateway.GatewayServiceType, gatewayConditionsAndListenersAware(&currentGateway))
				require.True(t, found)
				require.Equal(t, metav1.ConditionFalse, condition.Status)
				require.Equal(t, kcfggateway.GatewayReasonServiceError, kcfgconsts.ConditionReason(condition.Reason))
				require.Empty(t, currentGateway.Status.Addresses)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			objectsToAdd := []controllerruntimeclient.Object{
				tc.gateway,
			}
			if tc.gatewayClass != nil {
				objectsToAdd = append(objectsToAdd, tc.gatewayClass)
			}
			for _, gatewaySubResource := range tc.gatewaySubResources {
				k8sutils.SetOwnerForObject(gatewaySubResource, tc.gateway)
				gatewayutils.LabelObjectAsGatewayManaged(gatewaySubResource, tc.gateway.Name)
				if gatewaySubResource.GetName() == "test-dataplane" {
					for _, dataplaneSubresource := range tc.dataplaneSubResources {
						k8sutils.SetOwnerForObject(dataplaneSubresource, gatewaySubResource)
						objectsToAdd = append(objectsToAdd, dataplaneSubresource)
					}
				}
				if gatewaySubResource.GetName() == "test-controlplane" {
					for _, controlplaneSubResource := range tc.controlplaneSubResources {
						k8sutils.SetOwnerForObject(controlplaneSubResource, gatewaySubResource)
						objectsToAdd = append(objectsToAdd, controlplaneSubResource)
					}
				}
				objectsToAdd = append(objectsToAdd, gatewaySubResource)
			}

			fakeClient := fakectrlruntimeclient.
				NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(objectsToAdd...).
				WithStatusSubresource(objectsToAdd...).
				Build()

			reconciler := Reconciler{
				Client: fakeClient,
			}

			tc.testBody(t, reconciler, tc.gatewayReq)
		})
	}
}

func TestProvisionControlPlane_UpdatesExtensionsWhenOnlyExtensionsDiffer(t *testing.T) {
	ctx := t.Context()

	gateway := &gwtypes.Gateway{
		Name:      "test-gateway",
		Namespace: "test-namespace",
		UID:       types.UID(uuid.NewString()),
	}

	controlPlane := &gwtypes.ControlPlane{
		Name:      "test-controlplane",
		Namespace: "test-namespace",
		Spec: gwtypes.ControlPlaneSpec{
			ControlPlaneOptions: gwtypes.ControlPlaneOptions{},
			Extensions: []commonv1alpha1.ExtensionRef{
				{
					Group: "sample.group",
					Kind:  "SampleExtension",
					Name:  "old-extension",
				},
			},
		},
	}
	k8sutils.SetOwnerForObject(controlPlane, gateway)
	gatewayutils.LabelObjectAsGatewayManaged(controlPlane, gateway.Name)

	fakeClient := fakectrlruntimeclient.
		NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(controlPlane).
		Build()

	reconciler := Reconciler{
		Client: fakeClient,
	}

	gatewayConfig := &GatewayConfiguration{
		Spec: GatewayConfigurationSpec{
			Extensions: []commonv1alpha1.ExtensionRef{
				{
					Group: "sample.group",
					Kind:  "SampleExtension",
					Name:  "new-extension",
				},
			},
		},
	}

	reconciler.provisionControlPlane(ctx, logr.Discard(), gateway, gatewayConfig)

	var updatedControlPlane gwtypes.ControlPlane
	require.NoError(t, fakeClient.Get(ctx, types.NamespacedName{
		Name:      controlPlane.Name,
		Namespace: controlPlane.Namespace,
	}, &updatedControlPlane))
	require.Equal(t, gatewayConfig.Spec.Extensions, updatedControlPlane.Spec.Extensions)
}

// TestProvisionControlPlane_ReducesDuplicatedControlPlanes is a regression test for
// the Gateway getting stuck with multiple ControlPlanes: when two ControlPlanes are
// created for the same Gateway (e.g. two reconciliations racing against a stale
// cache), provisionControlPlane must delete all but one of them instead of
// requeueing forever.
func TestProvisionControlPlane_ReducesDuplicatedControlPlanes(t *testing.T) {
	ctx := t.Context()

	gateway := &gwtypes.Gateway{
		Name:      "test-gateway",
		Namespace: "test-namespace",
		UID:       types.UID(uuid.NewString()),
	}

	// Both ControlPlanes share the same creation timestamp (1 second granularity),
	// as it happens when they're created by two racing reconciliations.
	creationTimestamp := metav1.Now()
	newControlPlane := func(name string) *gwtypes.ControlPlane {
		cp := &gwtypes.ControlPlane{
			Name:              name,
			Namespace:         gateway.Namespace,
			CreationTimestamp: creationTimestamp,
		}
		k8sutils.SetOwnerForObject(cp, gateway)
		gatewayutils.LabelObjectAsGatewayManaged(cp, gateway.Name)
		return cp
	}

	fakeClient := fakectrlruntimeclient.
		NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(newControlPlane("test-controlplane-b"), newControlPlane("test-controlplane-a")).
		Build()

	reconciler := Reconciler{
		Client: fakeClient,
	}

	require.Nil(t, reconciler.provisionControlPlane(ctx, logr.Discard(), gateway, &GatewayConfiguration{}))

	condition, found := k8sutils.GetCondition(kcfggateway.ControlPlaneReadyType, gatewayConditionsAndListenersAware(gateway))
	require.True(t, found)
	assert.Equal(t, metav1.ConditionFalse, condition.Status)
	assert.Equal(t, string(kcfgdataplane.UnableToProvisionReason), condition.Reason)

	controlPlanes, err := gatewayutils.ListControlPlanesForGateway(ctx, fakeClient, gateway)
	require.NoError(t, err)
	require.Len(t, controlPlanes, 1)
	assert.Equal(t, "test-controlplane-a", controlPlanes[0].Name)

	// The next provisioning finds the single remaining ControlPlane and doesn't create a new one.
	reconciler.provisionControlPlane(ctx, logr.Discard(), gateway, &GatewayConfiguration{})
	controlPlanes, err = gatewayutils.ListControlPlanesForGateway(ctx, fakeClient, gateway)
	require.NoError(t, err)
	require.Len(t, controlPlanes, 1)
	assert.Equal(t, "test-controlplane-a", controlPlanes[0].Name)
	condition, found = k8sutils.GetCondition(kcfggateway.ControlPlaneReadyType, gatewayConditionsAndListenersAware(gateway))
	require.True(t, found)
	assert.Equal(t, string(kcfgdataplane.WaitingToBecomeReadyReason), condition.Reason)
}

// Test_deploymentOptionsDeepEqual_Scaling is a regression test for the DataPlane's
// spec.deployment.scaling never being updated by provisionDataPlane: the comparator
// used to gate whether the owned DataPlane needs a patch only compared Replicas and
// PodTemplateSpec, silently ignoring Scaling, so a scaling-only change from the
// GatewayConfiguration was never detected and the patch was skipped forever.
func Test_deploymentOptionsDeepEqual_Scaling(t *testing.T) {
	original := &operatorv1beta1.DataPlaneDeploymentOptions{
		Scaling: &operatorv1beta1.Scaling{
			HorizontalScaling: &operatorv1beta1.HorizontalScaling{
				MinReplicas: new(int32(2)),
				MaxReplicas: 3,
			},
		},
	}
	changed := original.DeepCopy()
	changed.Scaling.HorizontalScaling.MinReplicas = new(int32(1))
	changed.Scaling.HorizontalScaling.MaxReplicas = 2

	assert.True(t, deploymentOptionsDeepEqual(original, original.DeepCopy()),
		"identical DeploymentOptions must be reported as equal")
	assert.False(t, deploymentOptionsDeepEqual(original, changed),
		"a scaling-only change must not be reported as equal, or the DataPlane's "+
			"scaling never gets patched by provisionDataPlane")
}

func Test_deploymentOptionsDeepEqual_Hardened(t *testing.T) {
	original := &operatorv1beta1.DataPlaneDeploymentOptions{
		Hardened: commonv1alpha1.HardeningStateDisabled,
	}
	changed := original.DeepCopy()
	changed.Hardened = commonv1alpha1.HardeningStateEnabled

	assert.True(t, deploymentOptionsDeepEqual(original, original.DeepCopy()),
		"identical DeploymentOptions must be reported as equal")
	assert.False(t, deploymentOptionsDeepEqual(original, changed),
		"a hardened-only change must not be reported as equal, or the DataPlane's "+
			"hardened setting never gets patched by provisionDataPlane")
}

// Test_deploymentOptionsDeepEqual_LabelsAndAnnotations is a regression test for the
// DataPlane's spec.deployment.labels/annotations never being updated by
// provisionDataPlane: the comparator used to gate whether the owned DataPlane needs
// a patch didn't compare Labels/Annotations, so a labels/annotations-only change
// from the GatewayConfiguration would never be detected and the patch would be
// skipped forever.
func Test_deploymentOptionsDeepEqual_LabelsAndAnnotations(t *testing.T) {
	t.Run("labels", func(t *testing.T) {
		original := &operatorv1beta1.DataPlaneDeploymentOptions{
			Labels: map[string]string{"foo": "bar", "animal": "cat"},
		}
		changed := original.DeepCopy()
		changed.Labels = map[string]string{"animal": "dog", "foo": "baz"}

		assert.True(t, deploymentOptionsDeepEqual(original, original.DeepCopy()),
			"identical DeploymentOptions must be reported as equal")
		assert.False(t, deploymentOptionsDeepEqual(original, changed),
			"a labels-only change must not be reported as equal, or the DataPlane's "+
				"labels never get patched by provisionDataPlane")
	})

	t.Run("annotations", func(t *testing.T) {
		original := &operatorv1beta1.DataPlaneDeploymentOptions{
			Annotations: map[string]string{"foo": "bar", "animal": "cat"},
		}
		changed := original.DeepCopy()
		changed.Annotations = map[string]string{"animal": "dog", "foo": "baz"}

		assert.True(t, deploymentOptionsDeepEqual(original, original.DeepCopy()),
			"identical DeploymentOptions must be reported as equal")
		assert.False(t, deploymentOptionsDeepEqual(original, changed),
			"an annotations-only change must not be reported as equal, or the "+
				"DataPlane's annotations never get patched by provisionDataPlane")
	})

	t.Run("nil and empty map are treated as equal", func(t *testing.T) {
		nilLabels := &operatorv1beta1.DataPlaneDeploymentOptions{}
		emptyLabels := &operatorv1beta1.DataPlaneDeploymentOptions{
			Labels:      map[string]string{},
			Annotations: map[string]string{},
		}

		assert.True(t, deploymentOptionsDeepEqual(nilLabels, emptyLabels),
			"nil and empty Labels/Annotations must be reported as equal to avoid "+
				"an infinite reconciliation loop")
	})
}

func Test_setDataPlaneOptionsDefaults(t *testing.T) {
	testcases := []struct {
		name     string
		input    operatorv1beta1.DataPlaneOptions
		expected operatorv1beta1.DataPlaneOptions
	}{
		{
			name:  "no providing any options",
			input: operatorv1beta1.DataPlaneOptions{},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(1)),
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:           consts.DataPlaneProxyContainerName,
										Image:          consts.DefaultDataPlaneImage,
										ReadinessProbe: k8sresources.GenerateDataPlaneReadinessProbe(consts.DataPlaneStatusReadyEndpoint),
									},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "providing only replicas",
			input: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(10)),
					},
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(10)),
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:           consts.DataPlaneProxyContainerName,
										Image:          consts.DefaultDataPlaneImage,
										ReadinessProbe: k8sresources.GenerateDataPlaneReadinessProbe(consts.DataPlaneStatusReadyEndpoint),
									},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "providing only replicas that are equal to default",
			input: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(1)),
					},
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(1)),
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:           consts.DataPlaneProxyContainerName,
										Image:          consts.DefaultDataPlaneImage,
										ReadinessProbe: k8sresources.GenerateDataPlaneReadinessProbe(consts.DataPlaneStatusReadyEndpoint),
									},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "providing more options",
			input: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(10)),
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:  consts.DataPlaneProxyContainerName,
										Image: "image:v1",
									},
								},
							},
						},
					},
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(10)),
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:           consts.DataPlaneProxyContainerName,
										Image:          "image:v1",
										ReadinessProbe: k8sresources.GenerateDataPlaneReadinessProbe(consts.DataPlaneStatusReadyEndpoint),
									},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "providing more options",
			input: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(10)),
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:  consts.DataPlaneProxyContainerName,
										Image: "image:v1",
										ReadinessProbe: &corev1.Probe{
											InitialDelaySeconds: 1,
											TimeoutSeconds:      1,
										},
									},
								},
							},
						},
					},
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(10)),
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:  consts.DataPlaneProxyContainerName,
										Image: "image:v1",
										ReadinessProbe: &corev1.Probe{
											InitialDelaySeconds: 1,
											TimeoutSeconds:      1,
											HTTPGet: &corev1.HTTPGetAction{
												Path:   consts.DataPlaneStatusReadyEndpoint,
												Port:   intstr.FromInt(consts.DataPlaneMetricsPort),
												Scheme: corev1.URISchemeHTTP,
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "defining scaling strategy should not set default replicas",
			input: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Scaling: &operatorv1beta1.Scaling{
							HorizontalScaling: &operatorv1beta1.HorizontalScaling{
								MaxReplicas: 10,
							},
						},
					},
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Scaling: &operatorv1beta1.Scaling{
							HorizontalScaling: &operatorv1beta1.HorizontalScaling{
								MaxReplicas: 10,
							},
						},
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:           consts.DataPlaneProxyContainerName,
										Image:          consts.DefaultDataPlaneImage,
										ReadinessProbe: k8sresources.GenerateDataPlaneReadinessProbe(consts.DataPlaneStatusReadyEndpoint),
									},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "not providing the readiness probe sets it to default",
			input: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(1)),
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:           consts.DataPlaneProxyContainerName,
										Image:          consts.DefaultDataPlaneImage,
										ReadinessProbe: k8sresources.GenerateDataPlaneReadinessProbe(consts.DataPlaneStatusReadyEndpoint),
									},
								},
							},
						},
					},
				},
			},
		},
		{
			name: "providing the readiness probe sets it as expected",
			input: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:  consts.DataPlaneProxyContainerName,
										Image: consts.DefaultDataPlaneImage,
										ReadinessProbe: &corev1.Probe{
											FailureThreshold:    6,
											InitialDelaySeconds: 7,
											PeriodSeconds:       8,
											SuccessThreshold:    8,
											TimeoutSeconds:      9,
											HTTPGet: &corev1.HTTPGetAction{
												Path:   "/endpoint",
												Port:   intstr.FromInt(4567),
												Scheme: corev1.URISchemeHTTP,
											},
										},
									},
								},
							},
						},
					},
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Replicas: new(int32(1)),
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:  consts.DataPlaneProxyContainerName,
										Image: consts.DefaultDataPlaneImage,
										ReadinessProbe: &corev1.Probe{
											FailureThreshold:    6,
											InitialDelaySeconds: 7,
											PeriodSeconds:       8,
											SuccessThreshold:    8,
											TimeoutSeconds:      9,
											HTTPGet: &corev1.HTTPGetAction{
												Path:   "/endpoint",
												Port:   intstr.FromInt(4567),
												Scheme: corev1.URISchemeHTTP,
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			setDataPlaneOptionsDefaults(&tc.input, consts.DefaultDataPlaneImage, false)
			require.Equal(t, tc.expected, tc.input)
		})
	}
}

func TestSetDataPlaneOptionsDefaultsRouteMatchCalculation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		isHybrid    bool
		env         []corev1.EnvVar
		expectedEnv []corev1.EnvVar
	}{
		{
			name: "standard Gateway retains Kong defaults",
		},
		{
			name:        "hybrid Gateway uses corrected route priorities",
			isHybrid:    true,
			expectedEnv: []corev1.EnvVar{{Name: "KONG_ROUTE_MATCH_CALCULATION", Value: "strict"}},
		},
		{
			name:     "hybrid Gateway preserves other container settings",
			isHybrid: true,
			env:      []corev1.EnvVar{{Name: "KONG_LOG_LEVEL", Value: "debug"}},
			expectedEnv: []corev1.EnvVar{
				{Name: "KONG_LOG_LEVEL", Value: "debug"},
				{Name: "KONG_ROUTE_MATCH_CALCULATION", Value: "strict"},
			},
		},
		{
			name:        "hybrid Gateway preserves explicit legacy calculation",
			isHybrid:    true,
			env:         []corev1.EnvVar{{Name: "KONG_ROUTE_MATCH_CALCULATION", Value: "original"}},
			expectedEnv: []corev1.EnvVar{{Name: "KONG_ROUTE_MATCH_CALCULATION", Value: "original"}},
		},
		{
			name:     "hybrid Gateway preserves calculation from a configuration reference",
			isHybrid: true,
			env: []corev1.EnvVar{{
				Name: "KONG_ROUTE_MATCH_CALCULATION",
				ValueFrom: &corev1.EnvVarSource{
					ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
						Name: "kong-config",
						Key:  "route-match-calculation",
					},
				},
			}},
			expectedEnv: []corev1.EnvVar{{
				Name: "KONG_ROUTE_MATCH_CALCULATION",
				ValueFrom: &corev1.EnvVarSource{
					ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
						Name: "kong-config",
						Key:  "route-match-calculation",
					},
				},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := operatorv1beta1.DataPlaneOptions{}
			if tc.env != nil {
				opts.Deployment.PodTemplateSpec = &corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{Containers: []corev1.Container{{
						Name: consts.DataPlaneProxyContainerName,
						Env:  tc.env,
					}}},
				}
			}

			for range 2 {
				setDataPlaneOptionsDefaults(&opts, consts.DefaultDataPlaneImage, tc.isHybrid)
				container := k8sutils.GetPodContainerByName(&opts.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
				require.NotNil(t, container)
				assert.Equal(t, tc.expectedEnv, container.Env)
			}
		})
	}
}

func BenchmarkGatewayReconciler_Reconcile(b *testing.B) {
	gatewayClass := &gatewayv1.GatewayClass{
		Name: "test-gatewayclass",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
		},
		Status: gatewayv1.GatewayClassStatus{
			Conditions: []metav1.Condition{
				{
					Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
					Status:             metav1.ConditionTrue,
					ObservedGeneration: 0,
					LastTransitionTime: metav1.Now(),
					Reason:             string(gatewayv1.GatewayClassReasonAccepted),
					Message:            "the gatewayclass has been accepted by the controller",
				},
			},
		},
	}
	gateway := &gwtypes.Gateway{
		APIVersion: "gateway.networking.k8s.io/v1beta1",
		Kind:       "Gateway",
		Name:       "test-gateway",
		Namespace:  "test-namespace",
		UID:        types.UID(uuid.NewString()),
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: "test-gatewayclass",
		},
	}

	fakeClient := fakectrlruntimeclient.
		NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(gateway, gatewayClass).
		Build()

	reconciler := Reconciler{
		Client: fakeClient,
	}

	gatewayReq := reconcile.Request{
		Namespace: "test-namespace",
		Name:      "test-gateway",
	}

	b.ResetTimer()

	for b.Loop() {
		_, err := reconcile.AsReconciler(reconciler.Client, &reconciler).Reconcile(b.Context(), gatewayReq)
		if err != nil {
			b.Error(err)
		}
	}
}

func TestProvisionKonnectExtension_ControlPlaneRefNotValid(t *testing.T) {
	const (
		testNamespace = "test-ns"
		gatewayName   = "test-gateway"
		cpName        = "test-cp"
		extName       = "test-konnect-ext"
		dpName        = "test-dataplane"
	)

	gateway := &gwtypes.Gateway{
		Name:      gatewayName,
		Namespace: testNamespace,
		UID:       types.UID(uuid.NewString()),
	}

	konnectControlPlane := &konnectv1alpha2.KonnectGatewayControlPlane{
		Name:      cpName,
		Namespace: testNamespace,
	}

	testCases := []struct {
		name string
		// konnectExtension is the KonnectExtension to provision.
		konnectExtension *konnectv1alpha2.KonnectExtension
		// dataPlane is the DataPlane associated with the Gateway.
		dataPlane *operatorv1beta1.DataPlane
		// expectDataPlaneExists indicates whether the DataPlane should still exist after provisioning.
		expectDataPlaneExists bool
		// expectExtensionExists indicates whether the KonnectExtension should still exist after provisioning.
		expectExtensionExists bool
		// expectReturnNil indicates whether provisionKonnectExtension should return nil.
		expectReturnNil bool
	}{
		{
			name: "transient failure - CP ref matches current CP, DataPlane and extension preserved",
			konnectExtension: &konnectv1alpha2.KonnectExtension{
				Name:      extName,
				Namespace: testNamespace,
				UID:       types.UID(uuid.NewString()),
				Labels: map[string]string{
					consts.GatewayOperatorManagedByLabel: consts.GatewayManagedLabelValue,
				},
				Spec: konnectv1alpha2.KonnectExtensionSpec{
					Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
						ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
							Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
								KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
									Name: cpName, // same as konnectControlPlane
								},
							},
						},
					},
				},
				Status: konnectv1alpha2.KonnectExtensionStatus{
					Conditions: []metav1.Condition{
						{
							Type:   konnectv1alpha1.ControlPlaneRefValidConditionType,
							Status: metav1.ConditionFalse,
							Reason: konnectv1alpha1.ControlPlaneRefReasonNotProgrammed,
						},
					},
				},
			},
			dataPlane: &operatorv1beta1.DataPlane{
				Name:      dpName,
				Namespace: testNamespace,
				UID:       types.UID(uuid.NewString()),
				Labels: map[string]string{
					consts.GatewayOperatorManagedByLabel: consts.GatewayManagedLabelValue,
				},
			},
			expectDataPlaneExists: true,
			expectExtensionExists: true,
			expectReturnNil:       true,
		},
		{
			name: "stale extension - CP ref differs from current CP, DataPlane preserved, extension deleted",
			konnectExtension: &konnectv1alpha2.KonnectExtension{
				Name:      extName,
				Namespace: testNamespace,
				UID:       types.UID(uuid.NewString()),
				Labels: map[string]string{
					consts.GatewayOperatorManagedByLabel: consts.GatewayManagedLabelValue,
				},
				Spec: konnectv1alpha2.KonnectExtensionSpec{
					Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
						ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
							Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
								KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
									Name: "old-cp-name", // different from konnectControlPlane
								},
							},
						},
					},
				},
				Status: konnectv1alpha2.KonnectExtensionStatus{
					Conditions: []metav1.Condition{
						{
							Type:   konnectv1alpha1.ControlPlaneRefValidConditionType,
							Status: metav1.ConditionFalse,
							Reason: konnectv1alpha1.ControlPlaneRefReasonInvalid,
						},
					},
				},
			},
			dataPlane: &operatorv1beta1.DataPlane{
				Name:      dpName,
				Namespace: testNamespace,
				UID:       types.UID(uuid.NewString()),
				Labels: map[string]string{
					consts.GatewayOperatorManagedByLabel: consts.GatewayManagedLabelValue,
				},
			},
			expectDataPlaneExists: true,
			expectExtensionExists: false,
			expectReturnNil:       true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			logger := logr.Discard()

			// Set owner references so list functions can find the objects.
			k8sutils.SetOwnerForObject(tc.konnectExtension, gateway)
			k8sutils.SetOwnerForObject(tc.dataPlane, gateway)

			objects := []controllerruntimeclient.Object{
				gateway, konnectControlPlane.DeepCopy(),
				tc.konnectExtension, tc.dataPlane,
			}

			fakeClient := fakectrlruntimeclient.
				NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(objects...).
				WithStatusSubresource(objects...).
				Build()

			reconciler := Reconciler{
				Client: fakeClient,
			}

			result := reconciler.provisionKonnectExtension(ctx, logger, gateway, nil, konnectControlPlane)

			if tc.expectReturnNil {
				assert.Nil(t, result, "provisionKonnectExtension should return nil")
			} else {
				assert.NotNil(t, result, "provisionKonnectExtension should return non-nil")
			}

			// Verify DataPlane existence.
			dpList := &operatorv1beta1.DataPlaneList{}
			require.NoError(t, fakeClient.List(ctx, dpList, controllerruntimeclient.InNamespace(testNamespace)))
			if tc.expectDataPlaneExists {
				assert.Len(t, dpList.Items, 1, "DataPlane should still exist")
			} else {
				assert.Empty(t, dpList.Items, "DataPlane should be deleted")
			}

			// Verify KonnectExtension existence.
			extList := &konnectv1alpha2.KonnectExtensionList{}
			require.NoError(t, fakeClient.List(ctx, extList, controllerruntimeclient.InNamespace(testNamespace)))
			if tc.expectExtensionExists {
				assert.Len(t, extList.Items, 1, "KonnectExtension should still exist")
			} else {
				assert.Empty(t, extList.Items, "KonnectExtension should be deleted")
			}
		})
	}
}

func TestReconciler_dataPlaneAdminAPIDisabled(t *testing.T) {
	const ns = "test-namespace"

	ext := func(ct konnectv1alpha2.KonnectExtensionClusterType) *konnectv1alpha2.KonnectExtension {
		return &konnectv1alpha2.KonnectExtension{
			Name: "ext", Namespace: ns,
			Status: konnectv1alpha2.KonnectExtensionStatus{
				Konnect: &konnectv1alpha2.KonnectExtensionControlPlaneStatus{ClusterType: ct},
				Conditions: []metav1.Condition{
					{Type: konnectv1alpha2.KonnectExtensionReadyConditionType, Status: metav1.ConditionTrue},
				},
			},
		}
	}
	dataPlane := func(withExt bool, env ...corev1.EnvVar) *operatorv1beta1.DataPlane {
		dp := &operatorv1beta1.DataPlane{Name: "dp", Namespace: ns}
		dp.Spec.Deployment.PodTemplateSpec = &corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: consts.DataPlaneProxyContainerName, Env: env}}},
		}
		if withExt {
			dp.Spec.Extensions = []commonv1alpha1.ExtensionRef{{
				Group: konnectv1alpha1.SchemeGroupVersion.Group,
				Kind:  konnectv1alpha2.KonnectExtensionKind,
				Name:  "ext",
			}}
		}
		return dp
	}

	tests := []struct {
		name           string
		konnectEnabled bool
		dp             *operatorv1beta1.DataPlane
		ext            *konnectv1alpha2.KonnectExtension
		want           bool
	}{
		{name: "no extension", konnectEnabled: true, dp: dataPlane(false), want: false},
		{name: "hybrid ControlPlane extension", konnectEnabled: true, dp: dataPlane(true), ext: ext(konnectv1alpha2.ClusterTypeControlPlane), want: true},
		{name: "K8sIngressController extension", konnectEnabled: true, dp: dataPlane(true), ext: ext(konnectv1alpha2.ClusterTypeK8sIngressController), want: false},
		{
			name:           "hybrid with user KONG_ADMIN_LISTEN",
			konnectEnabled: true,
			dp:             dataPlane(true, corev1.EnvVar{Name: "KONG_ADMIN_LISTEN", Value: "0.0.0.0:8444 ssl"}),
			ext:            ext(konnectv1alpha2.ClusterTypeControlPlane),
			want:           false,
		},
		{name: "Konnect disabled", konnectEnabled: false, dp: dataPlane(true), ext: ext(konnectv1alpha2.ClusterTypeControlPlane), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get())
			if tt.ext != nil {
				b = b.WithObjects(tt.ext)
			}
			r := &Reconciler{Client: b.Build(), KonnectEnabled: tt.konnectEnabled}
			got, err := r.dataPlaneAdminAPIDisabled(t.Context(), tt.dp)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestProvisionKonnectResources_InvalidKonnectLabels(t *testing.T) {
	const testNamespace = "test-ns"

	newGateway := func(annotations map[string]string) *gwtypes.Gateway {
		return &gwtypes.Gateway{
			Name:        "test-gateway",
			Namespace:   testNamespace,
			UID:         types.UID(uuid.NewString()),
			Annotations: annotations,
		}
	}
	newClient := func(objects ...controllerruntimeclient.Object) controllerruntimeclient.Client {
		return fakectrlruntimeclient.NewClientBuilder().
			WithScheme(scheme.Get()).
			WithObjects(objects...).
			Build()
	}
	gatewayConfig := &GatewayConfiguration{
		Spec: operatorv2beta1.GatewayConfigurationSpec{
			Konnect: &operatorv2beta1.KonnectOptions{},
		},
	}
	requireCondition := func(t *testing.T, gateway *gwtypes.Gateway, conditionType kcfgconsts.ConditionType, reason kcfgconsts.ConditionReason) {
		t.Helper()
		condition, found := k8sutils.GetCondition(conditionType, gatewayConditionsAndListenersAware(gateway))
		require.True(t, found, "condition %s not found", conditionType)
		assert.Equal(t, metav1.ConditionFalse, condition.Status)
		assert.Equal(t, string(reason), condition.Reason)
	}

	t.Run("KonnectGatewayControlPlane creation with invalid labels", func(t *testing.T) {
		gateway := newGateway(map[string]string{metadata.AnnotationKeyKonnectCPLabels: "bad"})
		c := newClient(gateway)
		r := Reconciler{Client: c}

		cp, ready := r.provisionKonnectGatewayControlPlane(t.Context(), logr.Discard(), gateway, nil, gatewayConfig)
		assert.Nil(t, cp)
		assert.False(t, ready)
		requireCondition(t, gateway, kcfggateway.KonnectGatewayControlPlaneProgrammedType, kcfggateway.InvalidKonnectLabelsReason)

		var kgcps konnectv1alpha2.KonnectGatewayControlPlaneList
		require.NoError(t, c.List(t.Context(), &kgcps, controllerruntimeclient.InNamespace(testNamespace)))
		assert.Empty(t, kgcps.Items)
	})

	t.Run("KonnectGatewayControlPlane creation with other errors is reported on the KonnectGatewayControlPlaneProgrammed condition", func(t *testing.T) {
		gateway := newGateway(nil)
		r := Reconciler{Client: newClient(gateway)}

		cp, ready := r.provisionKonnectGatewayControlPlane(t.Context(), logr.Discard(), gateway, nil, &GatewayConfiguration{})
		assert.Nil(t, cp)
		assert.False(t, ready)
		requireCondition(t, gateway, kcfggateway.KonnectGatewayControlPlaneProgrammedType, kcfgdataplane.UnableToProvisionReason)
	})

	t.Run("KonnectGatewayControlPlane update with invalid labels", func(t *testing.T) {
		gateway := newGateway(map[string]string{metadata.AnnotationKeyKonnectCPLabels: "a=1,b=2,c=3,d=4,e=5,f=6"})
		kgcp := &konnectv1alpha2.KonnectGatewayControlPlane{
			Name:      "test-kgcp",
			Namespace: testNamespace,
			Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
				CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
					Name:   "test-kgcp",
					Labels: map[string]string{"team": "platform"},
				},
			},
		}
		k8sutils.SetOwnerForObject(kgcp, gateway)
		gatewayutils.LabelObjectAsGatewayManaged(kgcp, gateway.Name)
		c := newClient(gateway, kgcp)
		r := Reconciler{Client: c}

		cp, ready := r.provisionKonnectGatewayControlPlane(t.Context(), logr.Discard(), gateway, nil, gatewayConfig)
		assert.NotNil(t, cp)
		assert.False(t, ready)
		requireCondition(t, gateway, kcfggateway.KonnectGatewayControlPlaneProgrammedType, kcfggateway.InvalidKonnectLabelsReason)

		var got konnectv1alpha2.KonnectGatewayControlPlane
		require.NoError(t, c.Get(t.Context(), controllerruntimeclient.ObjectKeyFromObject(kgcp), &got))
		assert.Equal(t, map[string]string{"team": "platform"}, got.Spec.CreateControlPlaneRequest.Labels)
	})

	t.Run("KonnectGatewayControlPlane recovers once the labels annotation is fixed", func(t *testing.T) {
		gateway := newGateway(nil)
		c := newClient(gateway)
		r := Reconciler{Client: c}
		provision := func(cpLabels string) *konnectv1alpha2.KonnectGatewayControlPlane {
			gateway.Annotations = map[string]string{metadata.AnnotationKeyKonnectCPLabels: cpLabels}
			cp, ready := r.provisionKonnectGatewayControlPlane(t.Context(), logr.Discard(), gateway, nil, gatewayConfig)
			assert.False(t, ready)
			return cp
		}
		getKGCPs := func() []konnectv1alpha2.KonnectGatewayControlPlane {
			var kgcps konnectv1alpha2.KonnectGatewayControlPlaneList
			require.NoError(t, c.List(t.Context(), &kgcps, controllerruntimeclient.InNamespace(testNamespace)))
			return kgcps.Items
		}

		t.Log("invalid annotation: the KonnectGatewayControlPlane is not created")
		assert.Nil(t, provision("bad"))
		requireCondition(t, gateway, kcfggateway.KonnectGatewayControlPlaneProgrammedType, kcfggateway.InvalidKonnectLabelsReason)
		assert.Empty(t, getKGCPs())

		t.Log("fixed annotation: the KonnectGatewayControlPlane is created with the labels")
		assert.Nil(t, provision("team=payments"))
		requireCondition(t, gateway, kcfggateway.KonnectGatewayControlPlaneProgrammedType, kcfgdataplane.ResourceCreatedOrUpdatedReason)
		kgcps := getKGCPs()
		require.Len(t, kgcps, 1)
		assert.Equal(t, map[string]string{"team": "payments"}, kgcps[0].Spec.CreateControlPlaneRequest.Labels)

		t.Log("invalid annotation again: the labels of the KonnectGatewayControlPlane are left untouched")
		assert.NotNil(t, provision("a=1,b=2,c=3,d=4,e=5,f=6"))
		requireCondition(t, gateway, kcfggateway.KonnectGatewayControlPlaneProgrammedType, kcfggateway.InvalidKonnectLabelsReason)
		kgcps = getKGCPs()
		require.Len(t, kgcps, 1)
		assert.Equal(t, map[string]string{"team": "payments"}, kgcps[0].Spec.CreateControlPlaneRequest.Labels)

		t.Log("fixed annotation again: the labels of the KonnectGatewayControlPlane are updated")
		assert.NotNil(t, provision("team=checkout"))
		requireCondition(t, gateway, kcfggateway.KonnectGatewayControlPlaneProgrammedType, kcfgconsts.ConditionReason(configurationv1.ReasonPending))
		kgcps = getKGCPs()
		require.Len(t, kgcps, 1)
		assert.Equal(t, map[string]string{"team": "checkout"}, kgcps[0].Spec.CreateControlPlaneRequest.Labels)
	})

	konnectControlPlane := &konnectv1alpha2.KonnectGatewayControlPlane{
		Name:      "test-kgcp",
		Namespace: testNamespace,
	}

	t.Run("KonnectExtension creation with invalid labels", func(t *testing.T) {
		gateway := newGateway(map[string]string{metadata.AnnotationKeyKonnectDPLabels: "team=pay ments"})
		c := newClient(gateway)
		r := Reconciler{Client: c}

		ext := r.provisionKonnectExtension(t.Context(), logr.Discard(), gateway, nil, konnectControlPlane)
		assert.Nil(t, ext)
		requireCondition(t, gateway, kcfggateway.KonnectExtensionReadyType, kcfggateway.InvalidKonnectLabelsReason)

		var exts konnectv1alpha2.KonnectExtensionList
		require.NoError(t, c.List(t.Context(), &exts, controllerruntimeclient.InNamespace(testNamespace)))
		assert.Empty(t, exts.Items)
	})

	t.Run("KonnectExtension update with invalid labels", func(t *testing.T) {
		gateway := newGateway(map[string]string{metadata.AnnotationKeyKonnectDPLabels: "kong-team=payments"})
		ext := &konnectv1alpha2.KonnectExtension{
			Name:      "test-ext",
			Namespace: testNamespace,
			Spec: konnectv1alpha2.KonnectExtensionSpec{
				Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
					DataPlane: &konnectv1alpha2.KonnectExtensionDataPlane{
						Labels: map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "platform"},
					},
				},
			},
		}
		k8sutils.SetOwnerForObject(ext, gateway)
		gatewayutils.LabelObjectAsGatewayManaged(ext, gateway.Name)
		c := newClient(gateway, ext)
		r := Reconciler{Client: c}

		got := r.provisionKonnectExtension(t.Context(), logr.Discard(), gateway, nil, konnectControlPlane)
		assert.NotNil(t, got)
		requireCondition(t, gateway, kcfggateway.KonnectExtensionReadyType, kcfggateway.InvalidKonnectLabelsReason)

		var stored konnectv1alpha2.KonnectExtension
		require.NoError(t, c.Get(t.Context(), controllerruntimeclient.ObjectKeyFromObject(ext), &stored))
		assert.Equal(t, map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "platform"}, stored.Spec.Konnect.DataPlane.Labels)
	})

	t.Run("KonnectExtension recovers once the labels annotation is fixed", func(t *testing.T) {
		gateway := newGateway(nil)
		c := newClient(gateway)
		r := Reconciler{Client: c}
		provision := func(dpLabels string) *konnectv1alpha2.KonnectExtension {
			gateway.Annotations = map[string]string{metadata.AnnotationKeyKonnectDPLabels: dpLabels}
			return r.provisionKonnectExtension(t.Context(), logr.Discard(), gateway, nil, konnectControlPlane)
		}
		getExtensions := func() []konnectv1alpha2.KonnectExtension {
			var exts konnectv1alpha2.KonnectExtensionList
			require.NoError(t, c.List(t.Context(), &exts, controllerruntimeclient.InNamespace(testNamespace)))
			return exts.Items
		}

		t.Log("invalid annotation: the KonnectExtension is not created")
		assert.Nil(t, provision("bad"))
		requireCondition(t, gateway, kcfggateway.KonnectExtensionReadyType, kcfggateway.InvalidKonnectLabelsReason)
		assert.Empty(t, getExtensions())

		t.Log("fixed annotation: the KonnectExtension is created with the labels")
		assert.Nil(t, provision("team=payments"))
		requireCondition(t, gateway, kcfggateway.KonnectExtensionReadyType, kcfgdataplane.ResourceCreatedOrUpdatedReason)
		exts := getExtensions()
		require.Len(t, exts, 1)
		require.NotNil(t, exts[0].Spec.Konnect.DataPlane)
		assert.Equal(t, map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "payments"}, exts[0].Spec.Konnect.DataPlane.Labels)

		t.Log("invalid annotation again: the labels of the KonnectExtension are left untouched")
		assert.NotNil(t, provision("kong-team=payments"))
		requireCondition(t, gateway, kcfggateway.KonnectExtensionReadyType, kcfggateway.InvalidKonnectLabelsReason)
		exts = getExtensions()
		require.Len(t, exts, 1)
		require.NotNil(t, exts[0].Spec.Konnect.DataPlane)
		assert.Equal(t, map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "payments"}, exts[0].Spec.Konnect.DataPlane.Labels)

		t.Log("fixed annotation again: the labels of the KonnectExtension are updated")
		assert.Nil(t, provision("team=checkout"), "the KonnectExtension is not Ready yet")
		requireCondition(t, gateway, kcfggateway.KonnectExtensionReadyType, kcfgdataplane.WaitingToBecomeReadyReason)
		exts = getExtensions()
		require.Len(t, exts, 1)
		require.NotNil(t, exts[0].Spec.Konnect.DataPlane)
		assert.Equal(t, map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "checkout"}, exts[0].Spec.Konnect.DataPlane.Labels)
	})
}

// TestProvisionKonnectGatewayControlPlane_ConditionType verifies that every
// branch of provisionKonnectGatewayControlPlane reports on the
// KonnectGatewayControlPlaneProgrammed condition, which is the only one the
// hybrid Gateway reconciliation inspects to decide whether to requeue.
func TestProvisionKonnectGatewayControlPlane_ConditionType(t *testing.T) {
	const testNamespace = "test-ns"

	gatewayConfig := &GatewayConfiguration{
		Spec: operatorv2beta1.GatewayConfigurationSpec{
			Konnect: &operatorv2beta1.KonnectOptions{},
		},
	}

	testCases := []struct {
		name string
		// kgcpCount is the number of KonnectGatewayControlPlanes owned by the Gateway before provisioning.
		kgcpCount int
		// failList makes listing KonnectGatewayControlPlanes fail.
		failList       bool
		expectedReason kcfgconsts.ConditionReason
	}{
		{
			name:           "listing KonnectGatewayControlPlanes fails",
			failList:       true,
			expectedReason: kcfgdataplane.UnableToProvisionReason,
		},
		{
			name:           "KonnectGatewayControlPlane created",
			expectedReason: kcfgdataplane.ResourceCreatedOrUpdatedReason,
		},
		{
			name:           "more than one KonnectGatewayControlPlane found",
			kgcpCount:      2,
			expectedReason: kcfgdataplane.UnableToProvisionReason,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gateway := &gwtypes.Gateway{
				Name:      "test-gateway",
				Namespace: testNamespace,
				UID:       types.UID(uuid.NewString()),
			}
			objects := []controllerruntimeclient.Object{gateway}
			for i := range tc.kgcpCount {
				kgcp := &konnectv1alpha2.KonnectGatewayControlPlane{
					Name:      fmt.Sprintf("test-kgcp-%d", i),
					Namespace: testNamespace,
				}
				k8sutils.SetOwnerForObject(kgcp, gateway)
				gatewayutils.LabelObjectAsGatewayManaged(kgcp, gateway.Name)
				objects = append(objects, kgcp)
			}

			builder := fakectrlruntimeclient.NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(objects...)
			if tc.failList {
				builder = builder.WithInterceptorFuncs(interceptor.Funcs{
					List: func(ctx context.Context, c controllerruntimeclient.WithWatch, list controllerruntimeclient.ObjectList, opts ...controllerruntimeclient.ListOption) error {
						if _, ok := list.(*konnectv1alpha2.KonnectGatewayControlPlaneList); ok {
							return errors.New("list failed")
						}
						return c.List(ctx, list, opts...)
					},
				})
			}
			r := Reconciler{Client: builder.Build()}

			cp, ready := r.provisionKonnectGatewayControlPlane(t.Context(), logr.Discard(), gateway, nil, gatewayConfig)
			assert.Nil(t, cp)
			assert.False(t, ready)

			condition, found := k8sutils.GetCondition(kcfggateway.KonnectGatewayControlPlaneProgrammedType, gatewayConditionsAndListenersAware(gateway))
			require.True(t, found, "KonnectGatewayControlPlaneProgrammed condition not found")
			assert.Equal(t, metav1.ConditionFalse, condition.Status)
			assert.Equal(t, string(tc.expectedReason), condition.Reason)

			_, found = k8sutils.GetCondition(kcfggateway.ControlPlaneReadyType, gatewayConditionsAndListenersAware(gateway))
			assert.False(t, found, "ControlPlaneReady condition must not be set for hybrid Gateways")
		})
	}
}

// TestGatewayReconciler_Reconcile_InvalidKonnectLabels verifies that an invalid
// Konnect labels annotation is reported in the Gateway status and that the
// Gateway is not requeued, so that it waits for the annotation to be fixed.
func TestGatewayReconciler_Reconcile_InvalidKonnectLabels(t *testing.T) {
	const (
		testNamespace = "test-namespace"
		gwcName       = "test-gatewayclass"
		gwConfigName  = "test-gatewayconfig"
	)

	testCases := []struct {
		name string
		// annotations set on the Gateway.
		annotations map[string]string
		// existingKGCP indicates whether a Programmed KonnectGatewayControlPlane
		// owned by the Gateway exists before reconciling.
		existingKGCP bool
		// expectedConditionType is the Gateway condition expected to carry the
		// InvalidKonnectLabels reason.
		expectedConditionType kcfgconsts.ConditionType
	}{
		{
			name:                  "invalid control plane labels",
			annotations:           map[string]string{metadata.AnnotationKeyKonnectCPLabels: "a=1,b=2,c=3,d=4,e=5,f=6"},
			expectedConditionType: kcfggateway.KonnectGatewayControlPlaneProgrammedType,
		},
		{
			name:                  "invalid DataPlane labels",
			annotations:           map[string]string{metadata.AnnotationKeyKonnectDPLabels: "bad"},
			existingKGCP:          true,
			expectedConditionType: kcfggateway.KonnectExtensionReadyType,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()

			gatewayClass := &gatewayv1.GatewayClass{
				Name: gwcName,
				Spec: gatewayv1.GatewayClassSpec{
					ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
					ParametersRef: &gatewayv1.ParametersReference{
						Group:     gatewayv1.Group(operatorv2beta1.SchemeGroupVersion.Group),
						Kind:      "GatewayConfiguration",
						Name:      gwConfigName,
						Namespace: new(gatewayv1.Namespace(testNamespace)),
					},
				},
				Status: gatewayv1.GatewayClassStatus{
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
							Status:             metav1.ConditionTrue,
							LastTransitionTime: metav1.Now(),
							Reason:             string(gatewayv1.GatewayClassReasonAccepted),
						},
					},
				},
			}
			gatewayConfig := &operatorv2beta1.GatewayConfiguration{
				Name:      gwConfigName,
				Namespace: testNamespace,
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					Konnect: &operatorv2beta1.KonnectOptions{
						APIAuthConfigurationRef: &konnectv1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef{
							Name: "test-auth",
						},
					},
				},
			}
			gateway := &gwtypes.Gateway{
				Name:        "test-gateway",
				Namespace:   testNamespace,
				UID:         types.UID(uuid.NewString()),
				Annotations: tc.annotations,
				Spec: gatewayv1.GatewaySpec{
					GatewayClassName: gwcName,
					Listeners: []gatewayv1.Listener{
						{
							Name:     "http",
							Protocol: gatewayv1.HTTPProtocolType,
							Port:     gatewayv1.PortNumber(80),
							AllowedRoutes: &gatewayv1.AllowedRoutes{
								Namespaces: &gatewayv1.RouteNamespaces{
									From: new(gatewayv1.NamespacesFromSame),
								},
							},
						},
					},
				},
			}
			objects := []controllerruntimeclient.Object{gatewayClass, gatewayConfig, gateway}
			if tc.existingKGCP {
				kgcp := &konnectv1alpha2.KonnectGatewayControlPlane{
					Name:       "test-kgcp",
					Namespace:  testNamespace,
					Finalizers: []string{KonnectGatewayControlPlaneFinalizer},
					Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
						CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
							Name: "test-kgcp",
						},
						KonnectConfiguration: konnectv1alpha2.ControlPlaneKonnectConfiguration{
							APIAuthConfigurationRef: *gatewayConfig.Spec.Konnect.APIAuthConfigurationRef,
						},
					},
					Status: konnectv1alpha2.KonnectGatewayControlPlaneStatus{
						Conditions: []metav1.Condition{
							{
								Type:               konnectv1alpha1.KonnectEntityProgrammedConditionType,
								Status:             metav1.ConditionTrue,
								Reason:             konnectv1alpha1.KonnectEntityProgrammedReasonProgrammed,
								LastTransitionTime: metav1.Now(),
							},
						},
					},
				}
				k8sutils.SetOwnerForObject(kgcp, gateway)
				gatewayutils.LabelObjectAsGatewayManaged(kgcp, gateway.Name)
				objects = append(objects, kgcp)
			}

			statusPatches := 0
			fakeClient := fakectrlruntimeclient.NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(objects...).
				WithStatusSubresource(objects...).
				WithInterceptorFuncs(interceptor.Funcs{
					SubResourcePatch: func(
						ctx context.Context,
						cl controllerruntimeclient.Client,
						subResourceName string,
						obj controllerruntimeclient.Object,
						p controllerruntimeclient.Patch,
						opts ...controllerruntimeclient.SubResourcePatchOption,
					) error {
						statusPatches++
						return cl.SubResource(subResourceName).Patch(ctx, obj, p, opts...)
					},
				}).
				Build()
			r := Reconciler{Client: fakeClient}
			nn := controllerruntimeclient.ObjectKeyFromObject(gateway)

			reconcileOnce := func() (reconcile.Result, error) {
				var gw gwtypes.Gateway
				require.NoError(t, fakeClient.Get(ctx, nn, &gw))
				return r.Reconcile(ctx, &gw)
			}
			invalidLabelsConditionStored := func() bool {
				var gw gwtypes.Gateway
				require.NoError(t, fakeClient.Get(ctx, nn, &gw))
				c, ok := k8sutils.GetCondition(tc.expectedConditionType, gatewayConditionsAndListenersAware(&gw))
				return ok && c.Reason == string(kcfggateway.InvalidKonnectLabelsReason)
			}

			// The first reconciliations set finalizers and the Accepted condition.
			// Each of them returns early, so reconcile until the invalid labels
			// condition is persisted in the Gateway status.
			for i := 0; !invalidLabelsConditionStored(); i++ {
				require.Less(t, i, 10, "InvalidKonnectLabels condition was never persisted")
				_, err := reconcileOnce()
				require.NoError(t, err)
			}

			var gw gwtypes.Gateway
			require.NoError(t, fakeClient.Get(ctx, nn, &gw))
			assert.False(t, k8sutils.IsProgrammed(gatewayConditionsAndListenersAware(&gw)))
			statusBefore := gw.Status.DeepCopy()
			patchesBefore := statusPatches

			// Reconciling again must not requeue nor return an error, and must
			// write nothing: an unchanged status patch would bump the
			// resourceVersion and re-enqueue the Gateway on every reconcile.
			res, err := reconcileOnce()
			require.NoError(t, err)
			assert.Equal(t, reconcile.Result{}, res)
			assert.Equal(t, patchesBefore, statusPatches, "an unchanged status must not be written")

			require.NoError(t, fakeClient.Get(ctx, nn, &gw))
			assert.Equal(t, *statusBefore, gw.Status)
		})
	}
}

func TestPatchStatus_UsesOptimisticLock(t *testing.T) {
	gw := &gwtypes.Gateway{
		Name:            "test-gateway",
		Namespace:       "test-namespace",
		ResourceVersion: "42",
		Generation:      1,
	}

	var patchBody []byte
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(gw).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(
				_ context.Context,
				_ controllerruntimeclient.Client,
				_ string,
				obj controllerruntimeclient.Object,
				p controllerruntimeclient.Patch,
				_ ...controllerruntimeclient.SubResourcePatchOption,
			) error {
				var err error
				patchBody, err = p.Data(obj)
				return err
			},
		}).
		Build()

	updated := gw.DeepCopy()
	updated.Status.Conditions = append(updated.Status.Conditions, metav1.Condition{
		Type:   string(gatewayv1.GatewayConditionProgrammed),
		Status: metav1.ConditionTrue,
		Reason: string(gatewayv1.GatewayReasonProgrammed),
	})
	require.NoError(t,
		(&Reconciler{Client: cl}).patchStatus(t.Context(), updated, gw),
	)

	// The resourceVersion makes the API server reject the patch when another
	// actor changed the Gateway after this reconcile read it. Without it the
	// merge patch replaces status.conditions wholesale and deletes conditions
	// the operator does not own.
	require.Contains(t, string(patchBody), `"resourceVersion":"42"`)
}

func TestRequeueOnConflict(t *testing.T) {
	conflict := apierrors.NewConflict(
		schema.GroupResource{
			Group:    gatewayv1.GroupName,
			Resource: "gateways",
		},
		"test-gateway",
		errors.New("the object has been modified"),
	)
	res, err := requeueOnConflict(conflict)
	require.NoError(t, err)
	assert.False(t, res.IsZero())

	_, err = requeueOnConflict(errors.New("boom"))
	require.EqualError(t, err, "boom")
}

// TestPatchStatus_SecondWriteInSameReconcileDoesNotConflict checks that a
// reconcile that writes Gateway status more than once does not conflict with
// itself: the patch base follows the resourceVersion of its own last write.
func TestPatchStatus_SecondWriteInSameReconcileDoesNotConflict(t *testing.T) {
	gw := &gwtypes.Gateway{
		Name:            "test-gateway",
		Namespace:       "test-namespace",
		ResourceVersion: "1",
		Generation:      1,
	}

	// Simulate the API server: reject a patch whose resourceVersion does not
	// match the stored object, and bump the resourceVersion on every write.
	storedRV := "1"
	writes := 0
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(gw).
		WithStatusSubresource(gw).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(
				ctx context.Context,
				cl controllerruntimeclient.Client,
				_ string,
				obj controllerruntimeclient.Object,
				p controllerruntimeclient.Patch,
				opts ...controllerruntimeclient.SubResourcePatchOption,
			) error {
				data, err := p.Data(obj)
				if err != nil {
					return err
				}
				var patchData struct {
					Metadata struct {
						ResourceVersion string `json:"resourceVersion"`
					} `json:"metadata"`
				}
				if err := json.Unmarshal(data, &patchData); err != nil {
					return err
				}
				if patchData.Metadata.ResourceVersion != storedRV {
					return apierrors.NewConflict(
						schema.GroupResource{Group: gatewayv1.GroupName, Resource: "gateways"},
						obj.GetName(),
						errors.New("the object has been modified"),
					)
				}
				if err := cl.Status().Patch(ctx, obj, p, opts...); err != nil {
					return err
				}
				writes++
				storedRV = fmt.Sprintf("%d", writes+1)
				obj.SetResourceVersion(storedRV)
				return nil
			},
		}).
		Build()

	r := &Reconciler{Client: cl}
	old := gw.DeepCopy()

	first := gw.DeepCopy()
	first.Status.Conditions = []metav1.Condition{
		{
			Type:   string(gatewayv1.GatewayConditionAccepted),
			Status: metav1.ConditionTrue,
			Reason: string(gatewayv1.GatewayReasonAccepted),
		},
	}
	require.NoError(t, r.patchStatus(t.Context(), first, old))

	second := first.DeepCopy()
	second.Status.Conditions = append(second.Status.Conditions, metav1.Condition{
		Type:   string(gatewayv1.GatewayConditionProgrammed),
		Status: metav1.ConditionFalse,
		Reason: "Pending",
	})
	require.NoError(t,
		r.patchStatus(t.Context(), second, old),
		"the second status write in the same reconcile must not conflict with the first",
	)
}
