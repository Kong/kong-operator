package konnect

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
)

func TestGetAPIAuthRef(t *testing.T) {
	const (
		namespace          = "default"
		apiAuthNamespace   = "konnect"
		apiAuthName        = "api-auth"
		portalName         = "portal"
		eventGatewayName   = "event-gateway"
		backendClusterName = "backend-cluster"
		virtualClusterName = "virtual-cluster"
		listenerName       = "listener"
		aiGatewayName      = "ai-gateway"
		consumerName       = "ai-gateway-consumer"
	)

	wantAPIAuth := types.NamespacedName{
		Namespace: namespace,
		Name:      apiAuthName,
	}

	tests := []struct {
		name             string
		objects          []client.Object
		resolve          func(context.Context, client.Client) (types.NamespacedName, error)
		wantNN           types.NamespacedName
		wantErrorContain string
	}{
		{
			name: "portal child resolves API auth via portal parent",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestPortal(namespace, portalName, apiAuthName),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &konnectv1alpha1.PortalPage{
					Name:      "portal-page",
					Namespace: namespace,
					Spec: konnectv1alpha1.PortalPageSpec{
						PortalRef: testNamespacedObjectRef(portalName),
					},
				})
			},
			wantNN: wantAPIAuth,
		},
		{
			name: "event gateway child resolves API auth via event gateway parent referenced with parentRef",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestEventGateway(namespace, eventGatewayName, apiAuthName),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &configurationv1alpha1.EventGatewayBackendCluster{
					Name:      backendClusterName,
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayBackendClusterSpec{
						ParentRef: &commonv1alpha1.GatewayRef{
							Group: konnectv1alpha1.GroupVersion.Group,
							Kind:  "KonnectEventGateway",
							Name:  eventGatewayName,
						},
					},
				})
			},
			wantNN: wantAPIAuth,
		},
		{
			name: "event gateway grandchild resolves API auth via a parent referencing its gateway with parentRef",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestEventGateway(namespace, eventGatewayName, apiAuthName),
				&configurationv1alpha1.EventGatewayListener{
					Name:      listenerName,
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayListenerSpec{
						ParentRef: &commonv1alpha1.GatewayRef{
							Group: konnectv1alpha1.GroupVersion.Group,
							Kind:  "KonnectEventGateway",
							Name:  eventGatewayName,
						},
					},
				},
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &configurationv1alpha1.EventGatewayListenerPolicy{
					Name:      "listener-policy",
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayListenerPolicySpec{
						EventGatewayListenerRef: testEventGatewayObjectRef(listenerName),
					},
				})
			},
			wantNN: wantAPIAuth,
		},
		{
			name: "event gateway child resolves cross-namespace API auth via event gateway parent with grant",
			objects: []client.Object{
				newTestAPIAuthConfiguration(apiAuthNamespace, apiAuthName),
				newTestEventGatewayWithAPIAuthNamespace(namespace, eventGatewayName, apiAuthName, apiAuthNamespace),
				newTestAPIAuthReferenceGrant(namespace, apiAuthNamespace, "KonnectEventGateway"),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &configurationv1alpha1.EventGatewayBackendCluster{
					Name:      backendClusterName,
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayBackendClusterSpec{
						GatewayRef: testNamespacedObjectRef(eventGatewayName),
					},
				})
			},
			wantNN: types.NamespacedName{
				Namespace: apiAuthNamespace,
				Name:      apiAuthName,
			},
		},
		{
			name: "event gateway child resolves API auth via event gateway parent",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestEventGateway(namespace, eventGatewayName, apiAuthName),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &configurationv1alpha1.EventGatewayBackendCluster{
					Name:      backendClusterName,
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayBackendClusterSpec{
						GatewayRef: testNamespacedObjectRef(eventGatewayName),
					},
				})
			},
			wantNN: wantAPIAuth,
		},
		{
			name: "backend cluster child resolves API auth via backend cluster parent",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestEventGateway(namespace, eventGatewayName, apiAuthName),
				newTestEventGatewayBackendCluster(namespace, backendClusterName, eventGatewayName),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &configurationv1alpha1.EventGatewayVirtualCluster{
					Name:      virtualClusterName,
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayVirtualClusterSpec{
						EventGatewayBackendClusterRef: testEventGatewayObjectRef(backendClusterName),
					},
				})
			},
			wantNN: wantAPIAuth,
		},
		{
			name: "virtual cluster child resolves API auth via virtual cluster parent",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestEventGateway(namespace, eventGatewayName, apiAuthName),
				newTestEventGatewayBackendCluster(namespace, backendClusterName, eventGatewayName),
				newTestEventGatewayVirtualCluster(namespace, virtualClusterName, backendClusterName),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy{
					Name:      "consume-policy",
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayVirtualClusterConsumePolicySpec{
						EventGatewayVirtualClusterRef: testEventGatewayObjectRef(virtualClusterName),
					},
				})
			},
			wantNN: wantAPIAuth,
		},
		{
			name: "listener child resolves API auth via event gateway listener parent",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestEventGateway(namespace, eventGatewayName, apiAuthName),
				newTestEventGatewayListener(namespace, listenerName, eventGatewayName),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &configurationv1alpha1.EventGatewayListenerPolicy{
					Name:      "listener-policy",
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayListenerPolicySpec{
						EventGatewayListenerRef: testEventGatewayObjectRef(listenerName),
					},
				})
			},
			wantNN: wantAPIAuth,
		},
		{
			name: "AI gateway consumer credential resolves API auth via AI gateway consumer parent",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestKonnectAIGateway(namespace, aiGatewayName, apiAuthName),
				newTestAIGatewayConsumer(namespace, consumerName, aiGatewayName),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &aiconfigurationv1alpha1.AIGatewayConsumerCredential{
					Name:      "ai-gateway-consumer-credential",
					Namespace: namespace,
					Spec: aiconfigurationv1alpha1.AIGatewayConsumerCredentialSpec{
						AIGatewayConsumerRef: testNamespacedObjectRef(consumerName),
					},
				})
			},
			wantNN: wantAPIAuth,
		},
		{
			name: "listener child rejects unsupported ref type",
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &configurationv1alpha1.EventGatewayListenerPolicy{
					Name:      "listener-policy",
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayListenerPolicySpec{
						// Stored before konnectID was dropped from the field.
						EventGatewayListenerRef: configurationv1alpha1.EventGatewayObjectRef{Type: "konnectID"},
					},
				})
			},
			wantErrorContain: "unsupported ref type",
		},
		{
			name: "root entity is unsupported",
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRef(ctx, cl, &konnectv1alpha1.KonnectEventGateway{
					Name:      eventGatewayName,
					Namespace: namespace,
				})
			},
			wantErrorContain: "unsupported entity type",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := scheme.Get()
			cl := newFakeClientBuilder(s).
				WithObjects(tc.objects...).
				WithInterceptorFuncs(populateGVKOnGet(s)).
				Build()

			nn, err := tc.resolve(t.Context(), cl)
			if tc.wantErrorContain != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tc.wantErrorContain)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.wantNN, nn)
		})
	}
}

func TestGetAPIAuthRefViaParent(t *testing.T) {
	const (
		namespace        = "default"
		apiAuthName      = "api-auth"
		eventGatewayName = "event-gateway"
		listenerName     = "listener"
		backendName      = "backend-cluster"
	)

	wantAPIAuth := types.NamespacedName{
		Namespace: namespace,
		Name:      apiAuthName,
	}

	tests := []struct {
		name             string
		objects          []client.Object
		resolve          func(context.Context, client.Client) (types.NamespacedName, error)
		wantNN           types.NamespacedName
		wantErrorContain string
	}{
		{
			name: "listener parent resolves API auth",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestEventGateway(namespace, eventGatewayName, apiAuthName),
				newTestEventGatewayListener(namespace, listenerName, eventGatewayName),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRefViaParent[
					configurationv1alpha1.EventGatewayListener,
					konnectv1alpha1.KonnectEventGateway,
				](ctx, cl, &configurationv1alpha1.EventGatewayListenerPolicy{
					Name:      "listener-policy",
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayListenerPolicySpec{
						EventGatewayListenerRef: testEventGatewayObjectRef(listenerName),
					},
				})
			},
			wantNN: wantAPIAuth,
		},
		{
			name: "backend cluster parent resolves API auth",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestEventGateway(namespace, eventGatewayName, apiAuthName),
				newTestEventGatewayBackendCluster(namespace, backendName, eventGatewayName),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRefViaParent[
					configurationv1alpha1.EventGatewayBackendCluster,
					konnectv1alpha1.KonnectEventGateway,
				](ctx, cl, &configurationv1alpha1.EventGatewayVirtualCluster{
					Name:      "virtual-cluster",
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayVirtualClusterSpec{
						EventGatewayBackendClusterRef: testEventGatewayObjectRef(backendName),
					},
				})
			},
			wantNN: wantAPIAuth,
		},
		{
			name: "listener parent rejects unsupported ref type",
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRefViaParent[
					configurationv1alpha1.EventGatewayListener,
					konnectv1alpha1.KonnectEventGateway,
				](ctx, cl, &configurationv1alpha1.EventGatewayListenerPolicy{
					Name:      "listener-policy",
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayListenerPolicySpec{
						// Stored before konnectID was dropped from the field.
						EventGatewayListenerRef: configurationv1alpha1.EventGatewayObjectRef{Type: "konnectID"},
					},
				})
			},
			wantErrorContain: "unsupported ref type",
		},
		{
			name: "backend cluster parent returns get error when parent is missing",
			objects: []client.Object{
				newTestAPIAuthConfiguration(namespace, apiAuthName),
				newTestEventGateway(namespace, eventGatewayName, apiAuthName),
			},
			resolve: func(ctx context.Context, cl client.Client) (types.NamespacedName, error) {
				return getAPIAuthRefViaParent[
					configurationv1alpha1.EventGatewayBackendCluster,
					konnectv1alpha1.KonnectEventGateway,
				](ctx, cl, &configurationv1alpha1.EventGatewayVirtualCluster{
					Name:      "virtual-cluster",
					Namespace: namespace,
					Spec: configurationv1alpha1.EventGatewayVirtualClusterSpec{
						EventGatewayBackendClusterRef: testEventGatewayObjectRef(backendName),
					},
				})
			},
			wantErrorContain: "failed to get EventGatewayBackendCluster",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cl := newFakeClientBuilder(scheme.Get()).
				WithObjects(tc.objects...).
				Build()

			nn, err := tc.resolve(t.Context(), cl)
			if tc.wantErrorContain != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tc.wantErrorContain)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.wantNN, nn)
		})
	}
}

func newTestAPIAuthConfiguration(namespace, name string) *konnectv1alpha1.KonnectAPIAuthConfiguration { //nolint:unparam
	return &konnectv1alpha1.KonnectAPIAuthConfiguration{
		Name:      name,
		Namespace: namespace,
	}
}

func newTestPortal(namespace, name, apiAuthName string) *konnectv1alpha1.Portal {
	return &konnectv1alpha1.Portal{
		Name:      name,
		Namespace: namespace,
		Spec: konnectv1alpha1.PortalSpec{
			KonnectConfiguration: konnectv1alpha2.KonnectConfiguration{
				APIAuthConfigurationRef: konnectv1alpha2.KonnectAPIAuthConfigurationRef{
					Name: apiAuthName,
				},
			},
		},
	}
}

func newTestEventGateway(namespace, name, apiAuthName string) *konnectv1alpha1.KonnectEventGateway { //nolint:unparam
	return newTestEventGatewayWithAPIAuthNamespace(namespace, name, apiAuthName, "")
}

func newTestEventGatewayWithAPIAuthNamespace(namespace, name, apiAuthName, apiAuthNamespace string) *konnectv1alpha1.KonnectEventGateway {
	var authNamespace *string
	if apiAuthNamespace != "" {
		authNamespace = &apiAuthNamespace
	}

	return &konnectv1alpha1.KonnectEventGateway{
		Name:      name,
		Namespace: namespace,
		Spec: konnectv1alpha1.KonnectEventGatewaySpec{
			KonnectConfiguration: konnectv1alpha2.KonnectConfiguration{
				APIAuthConfigurationRef: konnectv1alpha2.KonnectAPIAuthConfigurationRef{
					Name:      apiAuthName,
					Namespace: authNamespace,
				},
			},
		},
	}
}

func newTestEventGatewayBackendCluster(namespace, name, gatewayName string) *configurationv1alpha1.EventGatewayBackendCluster {
	return &configurationv1alpha1.EventGatewayBackendCluster{
		Name:      name,
		Namespace: namespace,
		Spec: configurationv1alpha1.EventGatewayBackendClusterSpec{
			GatewayRef: testNamespacedObjectRef(gatewayName),
		},
	}
}

func newTestEventGatewayVirtualCluster(namespace, name, backendClusterName string) *configurationv1alpha1.EventGatewayVirtualCluster {
	return &configurationv1alpha1.EventGatewayVirtualCluster{
		Name:      name,
		Namespace: namespace,
		Spec: configurationv1alpha1.EventGatewayVirtualClusterSpec{
			EventGatewayBackendClusterRef: testEventGatewayObjectRef(backendClusterName),
		},
	}
}

func newTestEventGatewayListener(namespace, name, gatewayName string) *configurationv1alpha1.EventGatewayListener {
	return &configurationv1alpha1.EventGatewayListener{
		Name:      name,
		Namespace: namespace,
		Spec: configurationv1alpha1.EventGatewayListenerSpec{
			GatewayRef: testNamespacedObjectRef(gatewayName),
		},
	}
}

func newTestKonnectAIGateway(namespace, name, apiAuthName string) *konnectv1alpha1.KonnectAIGateway {
	return &konnectv1alpha1.KonnectAIGateway{
		Name:      name,
		Namespace: namespace,
		Spec: konnectv1alpha1.KonnectAIGatewaySpec{
			KonnectConfiguration: konnectv1alpha2.KonnectConfiguration{
				APIAuthConfigurationRef: konnectv1alpha2.KonnectAPIAuthConfigurationRef{
					Name: apiAuthName,
				},
			},
		},
	}
}

func newTestAIGatewayConsumer(namespace, name, gatewayName string) *aiconfigurationv1alpha1.AIGatewayConsumer {
	return &aiconfigurationv1alpha1.AIGatewayConsumer{
		Name:      name,
		Namespace: namespace,
		Spec: aiconfigurationv1alpha1.AIGatewayConsumerSpec{
			AIGatewayRef: aiconfigurationv1alpha1.AIGatewayRef{
				NamespacedRef: &commonv1alpha1.NamespacedRef{
					Name: gatewayName,
				},
			},
		},
	}
}

func testEventGatewayObjectRef(name string) configurationv1alpha1.EventGatewayObjectRef {
	return configurationv1alpha1.EventGatewayObjectRef{
		Type:          configurationv1alpha1.EventGatewayObjectRefTypeNamespacedRef,
		NamespacedRef: &commonv1alpha1.NamespacedRef{Name: name},
	}
}

func testNamespacedObjectRef(name string) commonv1alpha1.ObjectRef {
	return commonv1alpha1.ObjectRef{
		Type: commonv1alpha1.ObjectRefTypeNamespacedRef,
		NamespacedRef: &commonv1alpha1.NamespacedRef{
			Name: name,
		},
	}
}

func newTestAPIAuthReferenceGrant(fromNamespace, toNamespace, fromKind string) *configurationv1alpha1.KongReferenceGrant {
	return &configurationv1alpha1.KongReferenceGrant{
		Name:      "allow-api-auth",
		Namespace: toNamespace,
		Spec: configurationv1alpha1.KongReferenceGrantSpec{
			From: []configurationv1alpha1.ReferenceGrantFrom{
				{
					Group:     configurationv1alpha1.Group(konnectv1alpha1.GroupVersion.Group),
					Kind:      configurationv1alpha1.Kind(fromKind),
					Namespace: configurationv1alpha1.Namespace(fromNamespace),
				},
			},
			To: []configurationv1alpha1.ReferenceGrantTo{
				{
					Group: configurationv1alpha1.Group(konnectv1alpha1.GroupVersion.Group),
					Kind:  "KonnectAPIAuthConfiguration",
				},
			},
		},
	}
}
