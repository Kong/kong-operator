package gatewayclass

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	"sigs.k8s.io/gateway-api/pkg/features"

	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/pkg/consts"
)

func TestGetAcceptedCondition(t *testing.T) {
	scheme := runtime.NewScheme()
	assert.NoError(t, gatewayv1.Install(scheme))
	assert.NoError(t, operatorv2beta1.AddToScheme(scheme))

	tests := []struct {
		name           string
		gwc            *gatewayv1.GatewayClass
		existingObjs   []runtime.Object
		expectedStatus metav1.ConditionStatus
		expectedReason string
		expectedMsg    string
	}{
		{
			name: "ParametersRef is nil",
			gwc: &gatewayv1.GatewayClass{
				Spec: gatewayv1.GatewayClassSpec{
					ParametersRef: nil,
				},
			},
			expectedStatus: metav1.ConditionTrue,
			expectedReason: string(gatewayv1.GatewayClassReasonAccepted),
			expectedMsg:    "GatewayClass is accepted",
		},
		{
			name: "Invalid ParametersRef Group and kind",
			gwc: &gatewayv1.GatewayClass{
				Spec: gatewayv1.GatewayClassSpec{
					ParametersRef: &gatewayv1.ParametersReference{
						Group:     "invalid.group",
						Kind:      "InvalidKind",
						Namespace: new(gatewayv1.Namespace("default")),
						Name:      "invalid",
					},
				},
			},
			expectedStatus: metav1.ConditionFalse,
			expectedReason: string(gatewayv1.GatewayClassReasonInvalidParameters),
			expectedMsg:    "ParametersRef must reference a gateway-operator.konghq.com/GatewayConfiguration",
		},
		{
			name: "ParametersRef Namespace is nil",
			gwc: &gatewayv1.GatewayClass{
				Spec: gatewayv1.GatewayClassSpec{
					ParametersRef: &gatewayv1.ParametersReference{
						Group: gatewayv1.Group(operatorv1beta1.SchemeGroupVersion.Group),
						Kind:  "GatewayConfiguration",
						Name:  "no-namespace",
					},
				},
			},
			expectedStatus: metav1.ConditionFalse,
			expectedReason: string(gatewayv1.GatewayClassReasonInvalidParameters),
			expectedMsg:    "ParametersRef must reference a namespaced resource",
		},
		{
			name: "GatewayConfiguration does not exist",
			gwc: &gatewayv1.GatewayClass{
				Spec: gatewayv1.GatewayClassSpec{
					ParametersRef: &gatewayv1.ParametersReference{
						Group:     gatewayv1.Group(operatorv1beta1.SchemeGroupVersion.Group),
						Kind:      "GatewayConfiguration",
						Name:      "nonexistent",
						Namespace: new(gatewayv1.Namespace("default")),
					},
				},
			},
			expectedStatus: metav1.ConditionFalse,
			expectedReason: string(gatewayv1.GatewayClassReasonInvalidParameters),
			expectedMsg:    "The referenced GatewayConfiguration does not exist",
		},
		{
			name: "Valid ParametersRef",
			gwc: &gatewayv1.GatewayClass{
				Spec: gatewayv1.GatewayClassSpec{
					ParametersRef: &gatewayv1.ParametersReference{
						Group:     gatewayv1.Group(operatorv1beta1.SchemeGroupVersion.Group),
						Kind:      "GatewayConfiguration",
						Name:      "valid-config",
						Namespace: new(gatewayv1.Namespace("default")),
					},
				},
			},
			existingObjs: []runtime.Object{
				&operatorv2beta1.GatewayConfiguration{
					Name:      "valid-config",
					Namespace: "default",
				},
			},
			expectedStatus: metav1.ConditionTrue,
			expectedReason: string(gatewayv1.GatewayClassReasonAccepted),
			expectedMsg:    "GatewayClass is accepted",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			cl := fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tt.existingObjs...).
				Build()

			condition, err := getAcceptedCondition(ctx, cl, tt.gwc)
			require.NoError(t, err)
			assert.NotNil(t, condition)
			assert.Equal(t, tt.expectedStatus, condition.Status)
			assert.Equal(t, tt.expectedReason, condition.Reason)
			assert.Equal(t, tt.expectedMsg, condition.Message)
		})
	}
}

func TestSetSupportedFeaturesMethodMatching(t *testing.T) {
	for _, tc := range []struct {
		name          string
		nilConfig     bool
		isHybrid      bool
		routerFlavor  consts.RouterFlavor
		methodSupport bool
	}{
		{
			name:      "no configuration uses standard defaults",
			nilConfig: true,
		},
		{
			name: "standard Gateway with default router",
		},
		{
			name:          "hybrid Gateway with default router",
			isHybrid:      true,
			methodSupport: true,
		},
		{
			name:         "standard traditional-compatible Gateway",
			routerFlavor: consts.RouterFlavorTraditionalCompatible,
		},
		{
			name:          "hybrid traditional-compatible Gateway",
			isHybrid:      true,
			routerFlavor:  consts.RouterFlavorTraditionalCompatible,
			methodSupport: true,
		},
		{
			name:          "standard expressions Gateway",
			routerFlavor:  consts.RouterFlavorExpressions,
			methodSupport: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := &operatorv2beta1.GatewayConfiguration{}
			if tc.nilConfig {
				config = nil
			} else {
				if tc.isHybrid {
					config.Spec.Konnect = &operatorv2beta1.KonnectOptions{
						APIAuthConfigurationRef: &konnectv1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef{Name: "test-auth"},
					}
				}
				if tc.routerFlavor != "" {
					config.Spec.DataPlaneOptions = &operatorv2beta1.GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								PodTemplateSpec: &corev1.PodTemplateSpec{
									Spec: corev1.PodSpec{Containers: []corev1.Container{{
										Name: consts.DataPlaneProxyContainerName,
										Env:  []corev1.EnvVar{{Name: consts.RouterFlavorEnvKey, Value: string(tc.routerFlavor)}},
									}}},
								},
							},
						},
					}
				}
			}
			methodFeature := gatewayv1.SupportedFeature{Name: gatewayv1.FeatureName(features.SupportHTTPRouteMethodMatching)}
			gwc := &gatewayv1.GatewayClass{
				Status: gatewayv1.GatewayClassStatus{SupportedFeatures: []gatewayv1.SupportedFeature{methodFeature}},
			}
			cl := fake.NewClientBuilder().Build()

			require.NoError(t, setSupportedFeatures(t.Context(), cl, gwc, config, true))

			if tc.methodSupport {
				require.Contains(t, gwc.Status.SupportedFeatures, methodFeature)
			} else {
				require.NotContains(t, gwc.Status.SupportedFeatures, methodFeature)
			}
		})
	}
}

func TestSetSupportedFeaturesListenerSet(t *testing.T) {
	listenerSetFeature := gatewayv1.SupportedFeature{Name: gatewayv1.FeatureName(features.SupportListenerSet)}
	for _, tc := range []struct {
		name                 string
		config               *operatorv2beta1.GatewayConfiguration
		listenerSetInstalled bool
		want                 bool
	}{
		{
			name:                 "CRD served and switch absent",
			config:               &operatorv2beta1.GatewayConfiguration{},
			listenerSetInstalled: true,
			want:                 true,
		},
		{
			name:                 "CRD served and nil config",
			config:               nil,
			listenerSetInstalled: true,
			want:                 true,
		},
		{
			name:                 "CRD served and switch disabled",
			listenerSetInstalled: true,
			config: &operatorv2beta1.GatewayConfiguration{
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					ControlPlaneOptions: &operatorv2beta1.GatewayConfigControlPlaneOptions{
						Controllers: []operatorv2beta1.ControlPlaneController{{
							Name:  "GWAPI_LISTENERSET",
							State: operatorv2beta1.ControllerStateDisabled,
						}},
					},
				},
			},
			want: false,
		},
		{
			name:                 "CRD not served",
			config:               &operatorv2beta1.GatewayConfiguration{},
			listenerSetInstalled: false,
			want:                 false,
		},
		{
			name:                 "hybrid Gateway",
			listenerSetInstalled: true,
			config: &operatorv2beta1.GatewayConfiguration{
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					Konnect: &operatorv2beta1.KonnectOptions{
						APIAuthConfigurationRef: &konnectv1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef{Name: "test-auth"},
					},
				},
			},
			want: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gwc := &gatewayv1.GatewayClass{}
			cl := fake.NewClientBuilder().Build()

			require.NoError(t, setSupportedFeatures(t.Context(), cl, gwc, tc.config, tc.listenerSetInstalled))

			if tc.want {
				require.Contains(t, gwc.Status.SupportedFeatures, listenerSetFeature)
			} else {
				require.NotContains(t, gwc.Status.SupportedFeatures, listenerSetFeature)
			}
		})
	}
}

func TestGetRouterFlavor(t *testing.T) {
	scheme := runtime.NewScheme()
	assert.NoError(t, gatewayv1.Install(scheme))
	assert.NoError(t, operatorv1beta1.AddToScheme(scheme))

	tests := []struct {
		name           string
		gatewayConfig  *operatorv2beta1.GatewayConfiguration
		existingObjs   []runtime.Object
		expectedFlavor consts.RouterFlavor
	}{
		{
			name:           "GatewayConfiguration is nil",
			gatewayConfig:  nil,
			expectedFlavor: consts.RouterFlavorTraditionalCompatible,
		},
		{
			name: "DataPlaneOptions is nil",
			gatewayConfig: &operatorv2beta1.GatewayConfiguration{
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: nil,
				},
			},
			expectedFlavor: consts.RouterFlavorTraditionalCompatible,
		},
		{
			name: "PodTemplateSpec is nil",
			gatewayConfig: &operatorv2beta1.GatewayConfiguration{
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &operatorv2beta1.GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								PodTemplateSpec: nil,
							},
						},
					},
				},
			},
			expectedFlavor: consts.RouterFlavorTraditionalCompatible,
		},
		{
			name: "Container not found",
			gatewayConfig: &operatorv2beta1.GatewayConfiguration{
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &operatorv2beta1.GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								PodTemplateSpec: &corev1.PodTemplateSpec{
									Spec: corev1.PodSpec{
										Containers: []corev1.Container{},
									},
								},
							},
						},
					},
				},
			},
			expectedFlavor: consts.RouterFlavorTraditionalCompatible,
		},
		{
			name: "KONG_ROUTER_FLAVOR not found",
			gatewayConfig: &operatorv2beta1.GatewayConfiguration{
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &operatorv2beta1.GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								PodTemplateSpec: &corev1.PodTemplateSpec{
									Spec: corev1.PodSpec{
										Containers: []corev1.Container{
											{
												Name: consts.DataPlaneProxyContainerName,
											},
										},
									},
								},
							},
						},
					},
				},
			},
			expectedFlavor: consts.RouterFlavorTraditionalCompatible,
		},
		{
			name: "KONG_ROUTER_FLAVOR found",
			gatewayConfig: &operatorv2beta1.GatewayConfiguration{
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &operatorv2beta1.GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								PodTemplateSpec: &corev1.PodTemplateSpec{
									Spec: corev1.PodSpec{
										Containers: []corev1.Container{
											{
												Name: consts.DataPlaneProxyContainerName,
												Env: []corev1.EnvVar{
													{
														Name:  consts.RouterFlavorEnvKey,
														Value: string(consts.RouterFlavorTraditionalCompatible),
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
			},
			expectedFlavor: consts.RouterFlavorTraditionalCompatible,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			cl := fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tt.existingObjs...).
				Build()

			flavor, err := getRouterFlavor(ctx, cl, tt.gatewayConfig)
			require.NoError(t, err)
			assert.Equal(t, tt.expectedFlavor, flavor)
		})
	}
}
