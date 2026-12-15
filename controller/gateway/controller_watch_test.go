package gateway

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/vars"
)

func TestReconciler_listGatewayReconcileRequestsForSecret(t *testing.T) {
	testCases := []struct {
		name             string
		secret           *corev1.Secret
		gatewayClass     *gatewayv1.GatewayClass
		gateways         []*gwtypes.Gateway
		expectedRequests []reconcile.Request
	}{
		{
			name: "secret referenced by single gateway returns one request",
			secret: &corev1.Secret{
				Name:      "test-cert",
				Namespace: "default",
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
							Reason:             string(gatewayv1.GatewayClassReasonAccepted),
							LastTransitionTime: metav1.Now(),
						},
					},
				},
			},
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-1",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "test-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "https",
								Port:     443,
								Protocol: gatewayv1.HTTPSProtocolType,
								TLS: &gatewayv1.ListenerTLSConfig{
									CertificateRefs: []gatewayv1.SecretObjectReference{
										{Name: "test-cert"},
									},
								},
							},
						},
					},
				},
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "default", Name: "gw-1"},
			},
		},
		{
			name: "secret referenced by multiple gateways returns multiple requests",
			secret: &corev1.Secret{
				Name:      "shared-cert",
				Namespace: "default",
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
							Reason:             string(gatewayv1.GatewayClassReasonAccepted),
							LastTransitionTime: metav1.Now(),
						},
					},
				},
			},
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-1",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "test-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "https",
								Port:     443,
								Protocol: gatewayv1.HTTPSProtocolType,
								TLS: &gatewayv1.ListenerTLSConfig{
									CertificateRefs: []gatewayv1.SecretObjectReference{
										{Name: "shared-cert"},
									},
								},
							},
						},
					},
				},
				{
					Name:      "gw-2",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "test-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "https",
								Port:     443,
								Protocol: gatewayv1.HTTPSProtocolType,
								TLS: &gatewayv1.ListenerTLSConfig{
									CertificateRefs: []gatewayv1.SecretObjectReference{
										{Name: "shared-cert"},
									},
								},
							},
						},
					},
				},
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "default", Name: "gw-1"},
				{Namespace: "default", Name: "gw-2"},
			},
		},
		{
			name: "secret not referenced by any gateway returns empty",
			secret: &corev1.Secret{
				Name:      "unused-cert",
				Namespace: "default",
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
							Reason:             string(gatewayv1.GatewayClassReasonAccepted),
							LastTransitionTime: metav1.Now(),
						},
					},
				},
			},
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-1",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "test-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "https",
								Port:     443,
								Protocol: gatewayv1.HTTPSProtocolType,
								TLS: &gatewayv1.ListenerTLSConfig{
									CertificateRefs: []gatewayv1.SecretObjectReference{
										{Name: "other-cert"},
									},
								},
							},
						},
					},
				},
			},
			expectedRequests: nil,
		},
		{
			name: "gateway with non-matching gatewayclass is filtered out",
			secret: &corev1.Secret{
				Name:      "test-cert",
				Namespace: "default",
			},
			gatewayClass: &gatewayv1.GatewayClass{
				Name: "other-gatewayclass",
				Spec: gatewayv1.GatewayClassSpec{
					ControllerName: gatewayv1.GatewayController("other-controller"),
				},
				Status: gatewayv1.GatewayClassStatus{
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.GatewayClassReasonAccepted),
							LastTransitionTime: metav1.Now(),
						},
					},
				},
			},
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-1",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "other-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "https",
								Port:     443,
								Protocol: gatewayv1.HTTPSProtocolType,
								TLS: &gatewayv1.ListenerTLSConfig{
									CertificateRefs: []gatewayv1.SecretObjectReference{
										{Name: "test-cert"},
									},
								},
							},
						},
					},
				},
			},
			expectedRequests: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()

			// Build client with index and objects.
			clientBuilder := fakectrlruntimeclient.NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(tc.secret, tc.gatewayClass)

			for _, gw := range tc.gateways {
				clientBuilder.WithObjects(gw)
			}

			// Register the TLS certificate index.
			for _, opt := range index.OptionsForGateway() {
				clientBuilder.WithIndex(opt.Object, opt.Field, opt.ExtractValueFn)
			}

			fakeClient := clientBuilder.Build()

			reconciler := &Reconciler{
				Client: fakeClient,
			}

			requests := reconciler.listGatewayReconcileRequestsForSecret(ctx, tc.secret)

			require.ElementsMatch(t, tc.expectedRequests, requests)
		})
	}
}

func TestReconciler_listGatewaysAttachedByHTTPRoute(t *testing.T) {
	makeGateway := func() *gwtypes.Gateway {
		return &gwtypes.Gateway{
			Kind:       "Gateway",
			APIVersion: gatewayv1.GroupVersion.String(),
			Name:       "test-gateway",
			Namespace:  "default",
			UID:        types.UID(uuid.NewString()),
		}
	}

	makeRoute := func(parentRef gatewayv1.ParentReference) *gatewayv1.HTTPRoute {
		return &gatewayv1.HTTPRoute{
			Kind:       "HTTPRoute",
			APIVersion: gatewayv1.GroupVersion.String(),
			Name:       "test-route",
			Namespace:  "default",
			Spec: gatewayv1.HTTPRouteSpec{
				CommonRouteSpec: gatewayv1.CommonRouteSpec{
					ParentRefs: []gatewayv1.ParentReference{parentRef},
				},
			},
		}
	}

	testCases := []struct {
		name             string
		parentRef        gatewayv1.ParentReference
		includeGateway   bool
		expectedRequests []reconcile.Request
	}{
		{
			name: "matches gateway when group is omitted even if gateway is not yet in cache",
			parentRef: gatewayv1.ParentReference{
				Name:      "test-gateway",
				Namespace: new(gatewayv1.Namespace("default")),
				Kind:      new(gatewayv1.Kind("Gateway")),
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "default", Name: "test-gateway"},
			},
		},
		{
			name: "matches gateway when namespace is omitted and defaults to route namespace",
			parentRef: gatewayv1.ParentReference{
				Name: "test-gateway",
				Kind: new(gatewayv1.Kind("Gateway")),
			},
			includeGateway: true,
			expectedRequests: []reconcile.Request{
				{Namespace: "default", Name: "test-gateway"},
			},
		},
		{
			name: "matches gateway when group is empty",
			parentRef: gatewayv1.ParentReference{
				Name:  "test-gateway",
				Group: new(gatewayv1.Group("")),
				Kind:  new(gatewayv1.Kind("Gateway")),
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "default", Name: "test-gateway"},
			},
		},
		{
			name: "does not match non-gateway parent refs",
			parentRef: gatewayv1.ParentReference{
				Name:  "test-gateway",
				Group: new(gatewayv1.Group(gatewayv1.GroupName)),
				Kind:  new(gatewayv1.Kind("Service")),
			},
			includeGateway:   true,
			expectedRequests: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			route := makeRoute(tc.parentRef)

			clientBuilder := fakectrlruntimeclient.NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(route)
			if tc.includeGateway {
				clientBuilder.WithObjects(makeGateway())
			}
			fakeClient := clientBuilder.Build()

			reconciler := &Reconciler{
				Client: fakeClient,
			}

			requests := reconciler.listGatewaysAttachedByHTTPRoute(t.Context(), route)
			require.ElementsMatch(t, tc.expectedRequests, requests)
		})
	}
}

func TestReconciler_listGatewaysForKongReferenceGrant(t *testing.T) {
	gatewayClassWithParamsRef := &gatewayv1.GatewayClass{
		Name: "test-gatewayclass",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
			ParametersRef: &gatewayv1.ParametersReference{
				Group:     gatewayv1.Group(operatorv1beta1.SchemeGroupVersion.Group),
				Kind:      "GatewayConfiguration",
				Name:      "test-gwconfig",
				Namespace: new(gatewayv1.Namespace("default")),
			},
		},
	}

	gatewayUsingClass := &gwtypes.Gateway{
		Name:      "test-gateway",
		Namespace: "default",
		UID:       types.UID(uuid.NewString()),
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: "test-gatewayclass",
			Listeners: []gatewayv1.Listener{
				{
					Name:     "http",
					Port:     80,
					Protocol: gatewayv1.HTTPProtocolType,
				},
			},
		},
	}

	gwConfigWithAuthRef := &operatorv2beta1.GatewayConfiguration{
		Name:      "test-gwconfig",
		Namespace: "default",
		Spec: operatorv2beta1.GatewayConfigurationSpec{
			Konnect: &operatorv2beta1.KonnectOptions{
				APIAuthConfigurationRef: &konnectv1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef{
					Name:      "my-auth",
					Namespace: new("auth-ns"),
				},
			},
		},
	}

	testCases := []struct {
		name             string
		obj              client.Object
		objects          []client.Object
		expectedRequests []reconcile.Request
	}{
		{
			name: "kong reference grant with matching gateway configuration returns gateway requests",
			obj: &configurationv1alpha1.KongReferenceGrant{
				Name:      "test-grant",
				Namespace: "auth-ns",
				Spec: configurationv1alpha1.KongReferenceGrantSpec{
					From: []configurationv1alpha1.ReferenceGrantFrom{
						{
							Group:     configurationv1alpha1.Group(operatorv2beta1.SchemeGroupVersion.Group),
							Kind:      "GatewayConfiguration",
							Namespace: "default",
						},
					},
					To: []configurationv1alpha1.ReferenceGrantTo{
						{
							Group: configurationv1alpha1.Group(konnectv1alpha1.GroupVersion.Group),
							Kind:  "KonnectAPIAuthConfiguration",
							Name:  new(configurationv1alpha1.ObjectName("my-auth")),
						},
					},
				},
			},
			objects: []client.Object{
				gwConfigWithAuthRef,
				gatewayClassWithParamsRef,
				gatewayUsingClass,
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "default", Name: "test-gateway"},
			},
		},
		{
			name: "kong reference grant with no matching from group returns empty",
			obj: &configurationv1alpha1.KongReferenceGrant{
				Name:      "test-grant",
				Namespace: "auth-ns",
				Spec: configurationv1alpha1.KongReferenceGrantSpec{
					From: []configurationv1alpha1.ReferenceGrantFrom{
						{
							Group:     "wrong.group.io",
							Kind:      "GatewayConfiguration",
							Namespace: "default",
						},
					},
					To: []configurationv1alpha1.ReferenceGrantTo{
						{
							Group: configurationv1alpha1.Group(konnectv1alpha1.GroupVersion.Group),
							Kind:  "KonnectAPIAuthConfiguration",
							Name:  new(configurationv1alpha1.ObjectName("my-auth")),
						},
					},
				},
			},
			objects: []client.Object{
				gwConfigWithAuthRef,
				gatewayClassWithParamsRef,
				gatewayUsingClass,
			},
			expectedRequests: nil,
		},
		{
			name: "kong reference grant with no matching to kind returns empty",
			obj: &configurationv1alpha1.KongReferenceGrant{
				Name:      "test-grant",
				Namespace: "auth-ns",
				Spec: configurationv1alpha1.KongReferenceGrantSpec{
					From: []configurationv1alpha1.ReferenceGrantFrom{
						{
							Group:     configurationv1alpha1.Group(operatorv2beta1.SchemeGroupVersion.Group),
							Kind:      "GatewayConfiguration",
							Namespace: "default",
						},
					},
					To: []configurationv1alpha1.ReferenceGrantTo{
						{
							Group: configurationv1alpha1.Group(konnectv1alpha1.GroupVersion.Group),
							Kind:  "WrongKind",
							Name:  new(configurationv1alpha1.ObjectName("my-auth")),
						},
					},
				},
			},
			objects: []client.Object{
				gwConfigWithAuthRef,
				gatewayClassWithParamsRef,
				gatewayUsingClass,
			},
			expectedRequests: nil,
		},
		{
			name: "kong reference grant allowing any auth name matches gateway configuration",
			obj: &configurationv1alpha1.KongReferenceGrant{
				Name:      "test-grant",
				Namespace: "auth-ns",
				Spec: configurationv1alpha1.KongReferenceGrantSpec{
					From: []configurationv1alpha1.ReferenceGrantFrom{
						{
							Group:     configurationv1alpha1.Group(operatorv2beta1.SchemeGroupVersion.Group),
							Kind:      "GatewayConfiguration",
							Namespace: "default",
						},
					},
					To: []configurationv1alpha1.ReferenceGrantTo{
						{
							Group: configurationv1alpha1.Group(konnectv1alpha1.GroupVersion.Group),
							Kind:  "KonnectAPIAuthConfiguration",
							Name:  nil,
						},
					},
				},
			},
			objects: []client.Object{
				gwConfigWithAuthRef,
				gatewayClassWithParamsRef,
				gatewayUsingClass,
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "default", Name: "test-gateway"},
			},
		},
		{
			name: "kong reference grant with specific name not matching returns empty",
			obj: &configurationv1alpha1.KongReferenceGrant{
				Name:      "test-grant",
				Namespace: "auth-ns",
				Spec: configurationv1alpha1.KongReferenceGrantSpec{
					From: []configurationv1alpha1.ReferenceGrantFrom{
						{
							Group:     configurationv1alpha1.Group(operatorv2beta1.SchemeGroupVersion.Group),
							Kind:      "GatewayConfiguration",
							Namespace: "default",
						},
					},
					To: []configurationv1alpha1.ReferenceGrantTo{
						{
							Group: configurationv1alpha1.Group(konnectv1alpha1.GroupVersion.Group),
							Kind:  "KonnectAPIAuthConfiguration",
							Name:  new(configurationv1alpha1.ObjectName("other-auth")),
						},
					},
				},
			},
			objects: []client.Object{
				gwConfigWithAuthRef,
				gatewayClassWithParamsRef,
				gatewayUsingClass,
			},
			expectedRequests: nil,
		},
		{
			name: "wrong type passed returns empty",
			obj: &corev1.Namespace{
				Name: "some-namespace",
			},
			objects:          nil,
			expectedRequests: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()

			clientBuilder := fakectrlruntimeclient.NewClientBuilder().
				WithScheme(scheme.Get())

			for _, obj := range tc.objects {
				clientBuilder.WithObjects(obj)
			}

			fakeClient := clientBuilder.Build()

			reconciler := &Reconciler{
				Client: fakeClient,
			}

			requests := reconciler.listGatewaysForKongReferenceGrant(ctx, tc.obj)

			require.ElementsMatch(t, tc.expectedRequests, requests)
		})
	}
}
func TestReconciler_listManagedGatewaysInNamespace(t *testing.T) {
	commonGatewayClass := &gatewayv1.GatewayClass{
		Name: "test-gatewayclass",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
		},
		Status: gatewayv1.GatewayClassStatus{
			Conditions: []metav1.Condition{
				{
					Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
					Status:             metav1.ConditionTrue,
					Reason:             string(gatewayv1.GatewayClassReasonAccepted),
					LastTransitionTime: metav1.Now(),
				},
			},
		},
	}

	selectorGatewayIn := func(ns string) *gwtypes.Gateway {
		return &gwtypes.Gateway{
			Name:      "gw-" + ns,
			Namespace: ns,
			UID:       types.UID(uuid.NewString()),
			Spec: gatewayv1.GatewaySpec{
				GatewayClassName: gatewayv1.ObjectName(commonGatewayClass.Name),
				AllowedListeners: &gatewayv1.AllowedListeners{
					Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromSelector)},
				},
			},
		}
	}
	// setFor returns a ListenerSet of the labelled namespace "default".
	setFor := func(gatewayName, gatewayNamespace string) *gatewayv1.ListenerSet {
		return &gatewayv1.ListenerSet{
			Namespace: "default",
			Name:      "set-of-" + gatewayName,
			Spec: gatewayv1.ListenerSetSpec{
				ParentRef: gatewayv1.ParentGatewayReference{
					Name:      gatewayv1.ObjectName(gatewayName),
					Namespace: new(gatewayv1.Namespace(gatewayNamespace)),
				},
			},
		}
	}

	testCases := []struct {
		name                 string
		obj                  client.Object
		watchNamespaces      []string
		listenerSetInstalled bool
		gatewayClass         *gatewayv1.GatewayClass
		listenerSets         []*gatewayv1.ListenerSet
		gateways             []*gwtypes.Gateway
		expectedRequests     []reconcile.Request
	}{
		{
			name: "namespace with managed gateways returns requests",
			obj: &corev1.Namespace{
				Name: "default",
			},
			watchNamespaces: []string{},
			gatewayClass:    commonGatewayClass,
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-1",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "test-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "default", Name: "gw-1"},
			},
		},
		{
			name: "multiple gateways in namespace returns multiple requests",
			obj: &corev1.Namespace{
				Name: "default",
			},
			watchNamespaces: []string{},
			gatewayClass:    commonGatewayClass,
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-1",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "test-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
				{
					Name:      "gw-2",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "test-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "default", Name: "gw-1"},
				{Namespace: "default", Name: "gw-2"},
			},
		},
		{
			name: "namespace not in watch list returns empty",
			obj: &corev1.Namespace{
				Name: "unwatched-ns",
			},
			watchNamespaces: []string{"watched-ns"},
			gatewayClass:    commonGatewayClass,
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-1",
					Namespace: "unwatched-ns",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: gatewayv1.ObjectName(commonGatewayClass.Name),
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			expectedRequests: nil,
		},
		{
			name: "gateway with unsupported gateway class is filtered out",
			obj: &corev1.Namespace{
				Name: "default",
			},
			watchNamespaces: []string{},
			gatewayClass: &gatewayv1.GatewayClass{
				Name: "unsupported-gatewayclass",
				Spec: gatewayv1.GatewayClassSpec{
					ControllerName: gatewayv1.GatewayController("other-controller"),
				},
				Status: gatewayv1.GatewayClassStatus{
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.GatewayClassReasonAccepted),
							LastTransitionTime: metav1.Now(),
						},
					},
				},
			},
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-1",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "unsupported-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			expectedRequests: nil,
		},
		{
			name: "gateway with not accepted gateway class is filtered out",
			obj: &corev1.Namespace{
				Name: "default",
			},
			watchNamespaces: []string{},
			gatewayClass: &gatewayv1.GatewayClass{
				Name: "not-accepted-gatewayclass",
				Spec: gatewayv1.GatewayClassSpec{
					ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
				},
				Status: gatewayv1.GatewayClassStatus{
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
							Status:             metav1.ConditionFalse,
							Reason:             "InvalidParameters",
							LastTransitionTime: metav1.Now(),
						},
					},
				},
			},
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-1",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "not-accepted-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			expectedRequests: nil,
		},
		{
			name: "wrong object type returns empty",
			obj: &corev1.Secret{
				Name:      "some-secret",
				Namespace: "default",
			},
			watchNamespaces:  []string{},
			gatewayClass:     nil,
			gateways:         nil,
			expectedRequests: nil,
		},
		{
			name: "empty namespace with no gateways returns empty",
			obj: &corev1.Namespace{
				Name: "empty-ns",
			},
			watchNamespaces:  []string{},
			gatewayClass:     nil,
			gateways:         nil,
			expectedRequests: nil,
		},
		{
			name: "mixed gateways with some having unsupported classes returns only supported",
			obj: &corev1.Namespace{
				Name: "default",
			},
			watchNamespaces: []string{},
			gatewayClass:    commonGatewayClass,
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-1",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: gatewayv1.ObjectName(commonGatewayClass.Name),
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
				{
					Name:      "gw-2",
					Namespace: "default",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "unsupported-gatewayclass",
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "default", Name: "gw-1"},
			},
		},
		{
			name:                 "selector gateway in another watched namespace is returned for a set of the labelled namespace",
			obj:                  &corev1.Namespace{Name: "default"},
			watchNamespaces:      []string{"default", "other"},
			listenerSetInstalled: true,
			gatewayClass:         commonGatewayClass,
			gateways:             []*gwtypes.Gateway{selectorGatewayIn("other")},
			listenerSets:         []*gatewayv1.ListenerSet{setFor("gw-other", "other")},
			expectedRequests: []reconcile.Request{
				{Namespace: "other", Name: "gw-other"},
			},
		},
		{
			name:                 "selector gateway in another namespace is skipped without the ListenerSet CRD",
			obj:                  &corev1.Namespace{Name: "default"},
			watchNamespaces:      []string{"default", "other"},
			listenerSetInstalled: false,
			gatewayClass:         commonGatewayClass,
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-other",
					Namespace: "other",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: gatewayv1.ObjectName(commonGatewayClass.Name),
						AllowedListeners: &gatewayv1.AllowedListeners{
							Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromSelector)},
						},
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			listenerSets:     []*gatewayv1.ListenerSet{setFor("gw-other", "other")},
			expectedRequests: nil,
		},
		{
			name:                 "selector gateway in another namespace without a set of the labelled namespace is not returned",
			obj:                  &corev1.Namespace{Name: "default"},
			watchNamespaces:      []string{"default", "other"},
			listenerSetInstalled: true,
			gatewayClass:         commonGatewayClass,
			gateways:             []*gwtypes.Gateway{selectorGatewayIn("other")},
			expectedRequests:     nil,
		},
		{
			name:                 "selector gateway in an unwatched namespace is not returned",
			obj:                  &corev1.Namespace{Name: "default"},
			watchNamespaces:      []string{"default"},
			listenerSetInstalled: true,
			gatewayClass:         commonGatewayClass,
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-unwatched",
					Namespace: "unwatched-ns",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: gatewayv1.ObjectName(commonGatewayClass.Name),
						AllowedListeners: &gatewayv1.AllowedListeners{
							Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromSelector)},
						},
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			listenerSets:     []*gatewayv1.ListenerSet{setFor("gw-unwatched", "unwatched-ns")},
			expectedRequests: nil,
		},
		{
			name:                 "gateway in another namespace without selector is not returned for a set of the labelled namespace",
			obj:                  &corev1.Namespace{Name: "default"},
			watchNamespaces:      []string{"default", "other"},
			listenerSetInstalled: true,
			gatewayClass:         commonGatewayClass,
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-other",
					Namespace: "other",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: gatewayv1.ObjectName(commonGatewayClass.Name),
						AllowedListeners: &gatewayv1.AllowedListeners{
							Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromAll)},
						},
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			listenerSets:     []*gatewayv1.ListenerSet{setFor("gw-other", "other")},
			expectedRequests: nil,
		},
		{
			name:            "gateway with a listener selecting route namespaces by selector is returned for a namespace outside its own",
			obj:             &corev1.Namespace{Name: "default"},
			watchNamespaces: []string{"default", "other"},
			gatewayClass:    commonGatewayClass,
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-other",
					Namespace: "other",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: gatewayv1.ObjectName(commonGatewayClass.Name),
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
								AllowedRoutes: &gatewayv1.AllowedRoutes{
									Namespaces: &gatewayv1.RouteNamespaces{From: new(gatewayv1.NamespacesFromSelector)},
								},
							},
						},
					},
				},
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "other", Name: "gw-other"},
			},
		},
		{
			name:                 "parent gateway of a set with a listener selecting route namespaces by selector is returned",
			obj:                  &corev1.Namespace{Name: "default"},
			watchNamespaces:      []string{"default", "other"},
			listenerSetInstalled: true,
			gatewayClass:         commonGatewayClass,
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-other",
					Namespace: "other",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: gatewayv1.ObjectName(commonGatewayClass.Name),
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			listenerSets: []*gatewayv1.ListenerSet{
				func() *gatewayv1.ListenerSet {
					set := setFor("gw-other", "other")
					set.Namespace = "other"
					set.Spec.Listeners = []gatewayv1.ListenerEntry{{
						Name:     "https",
						Port:     443,
						Protocol: gatewayv1.HTTPSProtocolType,
						AllowedRoutes: &gatewayv1.AllowedRoutes{
							Namespaces: &gatewayv1.RouteNamespaces{From: new(gatewayv1.NamespacesFromSelector)},
						},
					}}
					return set
				}(),
			},
			expectedRequests: []reconcile.Request{
				{Namespace: "other", Name: "gw-other"},
			},
		},
		{
			name:                 "selector gateway in another namespace with a foreign class is filtered out",
			obj:                  &corev1.Namespace{Name: "default"},
			watchNamespaces:      []string{"default", "other"},
			listenerSetInstalled: true,
			gatewayClass: &gatewayv1.GatewayClass{
				Name: "unsupported-gatewayclass",
				Spec: gatewayv1.GatewayClassSpec{
					ControllerName: gatewayv1.GatewayController("other-controller"),
				},
			},
			gateways: []*gwtypes.Gateway{
				{
					Name:      "gw-other",
					Namespace: "other",
					UID:       types.UID(uuid.NewString()),
					Spec: gatewayv1.GatewaySpec{
						GatewayClassName: "unsupported-gatewayclass",
						AllowedListeners: &gatewayv1.AllowedListeners{
							Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromSelector)},
						},
						Listeners: []gatewayv1.Listener{
							{
								Name:     "http",
								Port:     80,
								Protocol: gatewayv1.HTTPProtocolType,
							},
						},
					},
				},
			},
			listenerSets:     []*gatewayv1.ListenerSet{setFor("gw-other", "other")},
			expectedRequests: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()

			clientBuilder := fakectrlruntimeclient.NewClientBuilder().
				WithScheme(scheme.Get())

			if tc.gatewayClass != nil {
				clientBuilder.WithObjects(tc.gatewayClass)
			}

			for _, gw := range tc.gateways {
				clientBuilder.WithObjects(gw)
			}
			for _, ls := range tc.listenerSets {
				clientBuilder.WithObjects(ls)
			}

			fakeClient := clientBuilder.Build()

			reconciler := &Reconciler{
				Client:               fakeClient,
				WatchNamespaces:      tc.watchNamespaces,
				listenerSetInstalled: tc.listenerSetInstalled,
			}

			requests := reconciler.listManagedGatewaysInNamespace(ctx, tc.obj)

			require.ElementsMatch(t, tc.expectedRequests, requests)
		})
	}
}

func TestReconciler_listenerSetParentRequest(t *testing.T) {
	acceptedClass := &gatewayv1.GatewayClass{
		Name: "test-gatewayclass",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
		},
		Status: gatewayv1.GatewayClassStatus{
			Conditions: []metav1.Condition{{
				Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.GatewayClassReasonAccepted),
				LastTransitionTime: metav1.Now(),
			}},
		},
	}
	foreignClass := &gatewayv1.GatewayClass{
		Name: "foreign-gatewayclass",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController("other-controller"),
		},
	}
	gateway := func(namespace, name, class string) *gatewayv1.Gateway {
		return &gatewayv1.Gateway{
			Namespace: namespace,
			Name:      name,
			UID:       types.UID(uuid.NewString()),
			Spec:      gatewayv1.GatewaySpec{GatewayClassName: gatewayv1.ObjectName(class)},
		}
	}
	listenerSet := func(namespace string, parentRef gatewayv1.ParentGatewayReference) *gatewayv1.ListenerSet {
		return &gatewayv1.ListenerSet{
			Namespace: namespace, Name: "set",
			Spec: gatewayv1.ListenerSetSpec{ParentRef: parentRef},
		}
	}

	testCases := []struct {
		name            string
		watchNamespaces []string
		listenerSet     *gatewayv1.ListenerSet
		objects         []client.Object
		expected        *reconcile.Request
	}{
		{
			name:        "namespace defaults to the set's",
			listenerSet: listenerSet("app", gatewayv1.ParentGatewayReference{Name: "gw"}),
			objects:     []client.Object{acceptedClass, gateway("app", "gw", "test-gatewayclass")},
			expected:    &reconcile.Request{Namespace: "app", Name: "gw"},
		},
		{
			name: "parentRef namespace wins",
			listenerSet: listenerSet("app", gatewayv1.ParentGatewayReference{
				Name:      "gw",
				Namespace: new(gatewayv1.Namespace("infra")),
			}),
			objects:  []client.Object{acceptedClass, gateway("infra", "gw", "test-gatewayclass")},
			expected: &reconcile.Request{Namespace: "infra", Name: "gw"},
		},
		{
			name:            "parent in an unwatched namespace is skipped",
			watchNamespaces: []string{"app"},
			listenerSet: listenerSet("app", gatewayv1.ParentGatewayReference{
				Name:      "gw",
				Namespace: new(gatewayv1.Namespace("infra")),
			}),
			objects:  []client.Object{acceptedClass, gateway("infra", "gw", "test-gatewayclass")},
			expected: nil,
		},
		{
			name:        "missing parent gateway is skipped",
			listenerSet: listenerSet("app", gatewayv1.ParentGatewayReference{Name: "gw"}),
			objects:     []client.Object{acceptedClass},
			expected:    nil,
		},
		{
			name: "group and kind are not read",
			listenerSet: listenerSet("app", gatewayv1.ParentGatewayReference{
				Group: new(gatewayv1.Group("")),
				Kind:  new(gatewayv1.Kind("Service")),
				Name:  "gw",
			}),
			objects:  []client.Object{acceptedClass, gateway("app", "gw", "test-gatewayclass")},
			expected: &reconcile.Request{Namespace: "app", Name: "gw"},
		},
		{
			name:        "parent with a foreign gateway class is skipped",
			listenerSet: listenerSet("app", gatewayv1.ParentGatewayReference{Name: "gw"}),
			objects:     []client.Object{foreignClass, gateway("app", "gw", "foreign-gatewayclass")},
			expected:    nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			clientBuilder := fakectrlruntimeclient.NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(tc.objects...)
			reconciler := &Reconciler{
				Client:          clientBuilder.Build(),
				WatchNamespaces: tc.watchNamespaces,
			}

			req, _, ok := reconciler.listenerSetParentRequest(t.Context(), tc.listenerSet)
			if tc.expected == nil {
				require.False(t, ok)
				return
			}
			require.True(t, ok)
			require.Equal(t, *tc.expected, req)
		})
	}
}

func TestReconciler_listGatewaysForListenerSet(t *testing.T) {
	acceptedClass := &gatewayv1.GatewayClass{
		Name: "test-gatewayclass",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
		},
		Status: gatewayv1.GatewayClassStatus{
			Conditions: []metav1.Condition{{
				Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.GatewayClassReasonAccepted),
				LastTransitionTime: metav1.Now(),
			}},
		},
	}
	gw := func(name string) *gatewayv1.Gateway {
		return &gatewayv1.Gateway{
			Namespace: "infra",
			Name:      name,
			UID:       types.UID(uuid.NewString()),
			Spec:      gatewayv1.GatewaySpec{GatewayClassName: "test-gatewayclass"},
		}
	}
	set := &gatewayv1.ListenerSet{
		Namespace: "app", Name: "set",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: gatewayv1.ParentGatewayReference{
				Name:      "gw-a",
				Namespace: new(gatewayv1.Namespace("infra")),
			},
		},
	}

	ctx := t.Context()
	fakeClient := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(acceptedClass, gw("gw-a")).
		Build()
	reconciler := &Reconciler{Client: fakeClient}

	t.Run("a new set returns its parent", func(t *testing.T) {
		require.Equal(t, []reconcile.Request{{Namespace: "infra", Name: "gw-a"}}, reconciler.listGatewaysForListenerSet(ctx, set))
	})

	t.Run("a set being deleted still resolves to its parent", func(t *testing.T) {
		// A terminating set still resolves to its parent, so the terminating update and
		// the final delete both wake the parent Gateway.
		deleting := set.DeepCopy()
		now := metav1.Now()
		deleting.DeletionTimestamp = &now

		require.Equal(t, []reconcile.Request{{Namespace: "infra", Name: "gw-a"}}, reconciler.listGatewaysForListenerSet(ctx, deleting))
	})

	t.Run("a set with a parent that is not a Gateway returns nothing", func(t *testing.T) {
		orphan := set.DeepCopy()
		orphan.Spec.ParentRef.Name = "missing"

		require.Empty(t, reconciler.listGatewaysForListenerSet(ctx, orphan))
	})

	t.Run("an object that is not a ListenerSet returns nothing", func(t *testing.T) {
		require.Empty(t, reconciler.listGatewaysForListenerSet(ctx, gw("gw-a")))
	})
}
