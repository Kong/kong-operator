package gatewayclass

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	controllerruntimeclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	"github.com/kong/kong-operator/v2/internal/utils/gatewayclass"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/vars"
)

func init() {
	if err := gatewayv1.Install(scheme.Scheme); err != nil {
		fmt.Println("error while adding gatewayv1 scheme")
		os.Exit(1)
	}
	if err := operatorv1alpha1.AddToScheme(scheme.Scheme); err != nil {
		fmt.Println("error while adding operatorv1alpha1 scheme")
		os.Exit(1)
	}
	if err := operatorv1beta1.AddToScheme(scheme.Scheme); err != nil {
		fmt.Println("error while adding operatorv1beta1 scheme")
		os.Exit(1)
	}
	if err := operatorv2beta1.AddToScheme(scheme.Scheme); err != nil {
		fmt.Println("error while adding operatorv2beta1 scheme")
		os.Exit(1)
	}
}

func TestGatewayClassReconciler_Reconcile(t *testing.T) {
	testCases := []struct {
		name            string
		gatewayClassReq reconcile.Request
		gatewayClass    *gatewayv1.GatewayClass
		testBody        func(t *testing.T, reconciler Reconciler, gatewayClassReq reconcile.Request, gatewayClass *gatewayv1.GatewayClass)
	}{
		{
			name: "gatewayclass not accepted",
			gatewayClassReq: reconcile.Request{
				NamespacedName: types.NamespacedName{
					Name: "test-gatewayclass",
				},
			},
			gatewayClass: &gatewayv1.GatewayClass{
				Name: "test-gatewayclass",
				Spec: gatewayv1.GatewayClassSpec{
					ControllerName: gatewayv1.GatewayController("mismatch-controller-name"),
				},
			},
			testBody: func(t *testing.T, reconciler Reconciler, gatewayClassReq reconcile.Request, gatewayClass *gatewayv1.GatewayClass) {
				ctx := t.Context()
				_, err := reconciler.Reconcile(ctx, gatewayClass)
				require.NoError(t, err)
				gwc := gatewayclass.NewDecorator()
				err = reconciler.Get(ctx, gatewayClassReq.NamespacedName, gwc.GatewayClass)
				require.NoError(t, err)
				require.False(t, gwc.IsAccepted())
			},
		},
		{
			name: "gatewayclass accepted",
			gatewayClassReq: reconcile.Request{
				NamespacedName: types.NamespacedName{
					Name: "test-gatewayclass",
				},
			},
			gatewayClass: &gatewayv1.GatewayClass{
				Name: "test-gatewayclass",
				Spec: gatewayv1.GatewayClassSpec{
					ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
				},
			},
			testBody: func(t *testing.T, reconciler Reconciler, gatewayClassReq reconcile.Request, gatewayClass *gatewayv1.GatewayClass) {
				ctx := t.Context()
				_, err := reconciler.Reconcile(ctx, gatewayClass)
				require.NoError(t, err)
				gwc := gatewayclass.NewDecorator()
				err = reconciler.Get(ctx, gatewayClassReq.NamespacedName, gwc.GatewayClass)
				require.NoError(t, err)
				require.True(t, gwc.IsAccepted())
				require.NotEmpty(t, gwc.Status.SupportedFeatures)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ObjectsToAdd := []controllerruntimeclient.Object{
				tc.gatewayClass,
			}

			fakeClient := fakectrlruntimeclient.
				NewClientBuilder().
				WithScheme(scheme.Scheme).
				WithObjects(ObjectsToAdd...).
				WithStatusSubresource(tc.gatewayClass).
				Build()

			reconciler := Reconciler{
				Client: fakeClient,
			}

			tc.testBody(t, reconciler, tc.gatewayClassReq, tc.gatewayClass)
		})
	}
}

func TestGatewayClassReconciler_ReconcileUnsupportedRouterFlavor(t *testing.T) {
	ctx := t.Context()
	gwc := &gatewayv1.GatewayClass{
		ObjectMeta: metav1.ObjectMeta{Name: "test-gatewayclass"},
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
			ParametersRef: &gatewayv1.ParametersReference{
				Group:     gatewayv1.Group("gateway-operator.konghq.com"),
				Kind:      "GatewayConfiguration",
				Namespace: new(gatewayv1.Namespace("default")),
				Name:      "test-gatewayconfig",
			},
		},
	}
	gwcConfig := &operatorv2beta1.GatewayConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: "test-gatewayconfig", Namespace: "default"},
		Spec: operatorv2beta1.GatewayConfigurationSpec{
			DataPlaneOptions: &operatorv2beta1.GatewayConfigDataPlaneOptions{
				Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv2beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{{
									Name: consts.DataPlaneProxyContainerName,
									Env: []corev1.EnvVar{{
										Name:  consts.RouterFlavorEnvKey,
										Value: "unsupported-flavor",
									}},
								}},
							},
						},
					},
				},
			},
		},
	}
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Scheme).
		WithObjects(gwc, gwcConfig).
		WithStatusSubresource(gwc).
		Build()
	r := Reconciler{Client: cl}
	_, err := r.Reconcile(ctx, gwc)
	require.NoError(t, err)
	res := gatewayclass.NewDecorator()
	require.NoError(t, cl.Get(ctx, types.NamespacedName{Name: gwc.Name}, res.GatewayClass))
	require.True(t, res.IsAccepted())
}
