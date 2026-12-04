package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	netv1 "k8s.io/api/networking/v1"

	configurationv1 "github.com/kong/kong-operator/v2/api/configuration/v1"
	configurationv1beta1 "github.com/kong/kong-operator/v2/api/configuration/v1beta1"
	incubatorv1alpha1 "github.com/kong/kong-operator/v2/api/incubator/v1alpha1"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/annotations"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

func TestNewFakeStoreEmpty(t *testing.T) {
	require.NotPanics(t, func() {
		s := NewFakeStoreEmpty()
		_, err := s.GetConfigMap("default", "foo")
		require.NotNil(t, s)
		require.ErrorAs(t, err, &NotFoundError{})
	})
}

func TestFakeStoreIngressV1(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	defaultClass := annotations.DefaultIngressClass
	ingresses := []*netv1.Ingress{
		{
			Name:      "foo",
			Namespace: "default",
			Annotations: map[string]string{
				annotations.IngressClassKey: annotations.DefaultIngressClass,
			},
			Spec: netv1.IngressSpec{
				Rules: []netv1.IngressRule{
					{
						Host: "example.com",
						HTTP: &netv1.HTTPIngressRuleValue{
							Paths: []netv1.HTTPIngressPath{
								{
									Path: "/",
									Backend: netv1.IngressBackend{
										Service: &netv1.IngressServiceBackend{
											Name: "foo-svc",
											Port: netv1.ServiceBackendPort{
												Name:   "http",
												Number: 80,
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
			Name:      "bar",
			Namespace: "default",
			Annotations: map[string]string{
				annotations.IngressClassKey: "not-kong",
			},
			Spec: netv1.IngressSpec{
				Rules: []netv1.IngressRule{
					{
						Host: "example.com",
						HTTP: &netv1.HTTPIngressRuleValue{
							Paths: []netv1.HTTPIngressPath{
								{
									Path: "/bar",
									Backend: netv1.IngressBackend{
										Service: &netv1.IngressServiceBackend{
											Name: "bar-svc",
											Port: netv1.ServiceBackendPort{
												Name:   "http",
												Number: 80,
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
			Name:      "bar",
			Namespace: "default",
			Annotations: map[string]string{
				annotations.IngressClassKey: "skip-me-im-not-default",
			},
			Spec: netv1.IngressSpec{
				Rules:            []netv1.IngressRule{},
				IngressClassName: &defaultClass,
			},
		},
		{
			Name:      "bar",
			Namespace: "default",
			Spec: netv1.IngressSpec{
				Rules:            []netv1.IngressRule{},
				IngressClassName: &defaultClass,
			},
		},
	}
	store, err := NewFakeStore(FakeObjects{IngressesV1: ingresses})
	require.NoError(err)
	require.NotNil(store)
	assert.Len(store.ListIngressesV1(), 2)
}

func TestFakeStoreIngressClassV1(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	classes := []*netv1.IngressClass{
		{
			Name: "foo",
			Spec: netv1.IngressClassSpec{
				Controller: IngressClassKongController,
			},
		},
		{
			Name: "bar",
			Spec: netv1.IngressClassSpec{
				Controller: IngressClassKongController,
			},
		},
		{
			Name: "baz",
			Spec: netv1.IngressClassSpec{
				Controller: "some-other-controller.example.com/controller",
			},
		},
	}
	store, err := NewFakeStore(FakeObjects{IngressClassesV1: classes})
	require.NoError(err)
	require.NotNil(store)
	assert.Len(store.ListIngressClassesV1(), 2)
}

func TestFakeStoreService(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	services := []*corev1.Service{
		{
			Name:      "foo",
			Namespace: "default",
		},
	}
	store, err := NewFakeStore(FakeObjects{Services: services})
	require.NoError(err)
	require.NotNil(store)
	service, err := store.GetService("default", "foo")
	assert.NotNil(service)
	assert.NoError(err)

	service, err = store.GetService("default", "does-not-exists")
	assert.Error(err)
	assert.ErrorAs(err, &NotFoundError{})
	assert.Nil(service)
}

func TestFakeStoreEndpointSlice(t *testing.T) {
	t.Parallel()
	endpoints := []*discoveryv1.EndpointSlice{
		{
			Name:      "foo-1",
			Namespace: "default",
			Labels: map[string]string{
				discoveryv1.LabelServiceName: "foo",
			},
		},
		{
			Name:      "foo-1",
			Namespace: "bar",
			Labels: map[string]string{
				discoveryv1.LabelServiceName: "foo",
			},
		},
		{
			Name:      "foo-2",
			Namespace: "bar",
			Labels: map[string]string{
				discoveryv1.LabelServiceName: "foo",
			},
		},
	}

	store, err := NewFakeStore(FakeObjects{EndpointSlices: endpoints})
	require.NoError(t, err)
	require.NotNil(t, store)

	t.Run("Get EndpointSlices for Service with single EndpointSlice", func(t *testing.T) {
		c, err := store.GetEndpointSlicesForService("default", "foo")
		require.NoError(t, err)
		require.Len(t, c, 1)
	})

	t.Run("Get EndpointSlices for Service with multiple EndpointSlices", func(t *testing.T) {
		c, err := store.GetEndpointSlicesForService("bar", "foo")
		require.NoError(t, err)
		require.Len(t, c, 2)
	})

	t.Run("Get EndpointSlices for non-existing Service", func(t *testing.T) {
		c, err := store.GetEndpointSlicesForService("default", "does-not-exist")
		require.ErrorAs(t, err, &NotFoundError{})
		require.Nil(t, c)
	})
}

func TestFakeStoreConsumer(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	consumers := []*configurationv1.KongConsumer{
		{
			Name:      "foo",
			Namespace: "default",
			Annotations: map[string]string{
				annotations.IngressClassKey: annotations.DefaultIngressClass,
			},
		},
	}
	store, err := NewFakeStore(FakeObjects{KongConsumers: consumers})
	require.NoError(err)
	require.NotNil(store)
	assert.Len(store.ListKongConsumers(), 1)
	c, err := store.GetKongConsumer("default", "foo")
	assert.NoError(err)
	assert.NotNil(c)

	c, err = store.GetKongConsumer("default", "does-not-exist")
	assert.Nil(c)
	assert.Error(err)
	assert.ErrorAs(err, &NotFoundError{})
}

func TestFakeStoreConsumerGroup(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	consumerGroups := []*configurationv1beta1.KongConsumerGroup{
		{
			Name:      "foo",
			Namespace: "default",
			Annotations: map[string]string{
				annotations.IngressClassKey: annotations.DefaultIngressClass,
			},
		},
	}
	store, err := NewFakeStore(FakeObjects{KongConsumerGroups: consumerGroups})
	require.NoError(err)
	require.NotNil(store)
	assert.Len(store.ListKongConsumerGroups(), 1)
	c, err := store.GetKongConsumerGroup("default", "foo")
	assert.NoError(err)
	assert.NotNil(c)

	c, err = store.GetKongConsumerGroup("default", "does-not-exist")
	assert.Nil(c)
	assert.Error(err)
	assert.ErrorAs(err, &NotFoundError{})
}

func TestFakeStorePlugins(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	plugins := []*configurationv1.KongPlugin{
		{
			Name:      "foo",
			Namespace: "default",
		},
	}
	store, err := NewFakeStore(FakeObjects{KongPlugins: plugins})
	assert.NoError(err)
	assert.NotNil(store)

	plugins = []*configurationv1.KongPlugin{
		{
			Name:      "baz",
			Namespace: "default",
		},
	}
	store, err = NewFakeStore(FakeObjects{KongPlugins: plugins})
	require.NoError(err)
	require.NotNil(store)
	plugins = store.ListKongPlugins()
	assert.Len(plugins, 1)

	plugin, err := store.GetKongPlugin("default", "does-not-exist")
	require.ErrorAs(err, &NotFoundError{})
	require.Nil(plugin)
}

func TestFakeStoreClusterPlugins(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	plugins := []*configurationv1.KongClusterPlugin{
		{
			Name: "foo",
		},
	}
	store, err := NewFakeStore(FakeObjects{KongClusterPlugins: plugins})
	require.NoError(err)
	require.NotNil(store)
	plugins, err = store.ListGlobalKongClusterPlugins()
	assert.NoError(err)
	assert.Empty(plugins)

	plugins = []*configurationv1.KongClusterPlugin{
		{
			Name: "foo",
			Labels: map[string]string{
				"global": "true",
			},
			Annotations: map[string]string{
				annotations.IngressClassKey: annotations.DefaultIngressClass,
			},
		},
		{
			// invalid due to lack of class, not loaded
			Name: "bar",
			Labels: map[string]string{
				"global": "true",
			},
		},
		{
			Name: "baz",
		},
	}
	store, err = NewFakeStore(FakeObjects{KongClusterPlugins: plugins})
	require.NoError(err)
	require.NotNil(store)
	plugins, err = store.ListGlobalKongClusterPlugins()
	assert.NoError(err)
	assert.Len(plugins, 1)

	plugin, err := store.GetKongClusterPlugin("foo")
	assert.NotNil(plugin)
	assert.NoError(err)

	plugin, err = store.GetKongClusterPlugin("does-not-exist")
	assert.Error(err)
	assert.ErrorAs(err, &NotFoundError{})
	assert.Nil(plugin)
}

func TestFakeStoreSecret(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	secrets := []*corev1.Secret{
		{
			Name:      "foo",
			Namespace: "default",
		},
	}
	store, err := NewFakeStore(FakeObjects{Secrets: secrets})
	require.NoError(err)
	require.NotNil(store)
	secret, err := store.GetSecret("default", "foo")
	assert.NoError(err)
	assert.NotNil(secret)

	secret, err = store.GetSecret("default", "does-not-exist")
	assert.Nil(secret)
	assert.Error(err)
	assert.ErrorAs(err, &NotFoundError{})
}

func TestFakeStore_ListCACerts(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	secrets := []*corev1.Secret{
		{
			Name:      "foo-secret",
			Namespace: "default",
		},
	}
	configMaps := []*corev1.ConfigMap{
		{
			Name:      "foo-configmap",
			Namespace: "default",
		},
	}
	store, err := NewFakeStore(
		FakeObjects{
			Secrets:    secrets,
			ConfigMaps: configMaps,
		},
	)
	require.NoError(err)
	require.NotNil(store)
	secretCerts, configMapCerts, err := store.ListCACerts()
	assert.NoError(err)
	assert.Empty(secretCerts, "expect no secrets as CA certificates")
	assert.Empty(configMapCerts, "expect no configmaps as CA certificates")

	secrets = []*corev1.Secret{
		{
			Name:      "foo",
			Namespace: "default",
			Labels: map[string]string{
				"konghq.com/ca-cert": "true",
			},
			Annotations: map[string]string{
				annotations.IngressClassKey: annotations.DefaultIngressClass,
			},
		},
		{
			Name:      "foo1",
			Namespace: "default",
			Labels: map[string]string{
				"konghq.com/ca-cert": "true",
			},
			Annotations: map[string]string{
				annotations.IngressClassKey: annotations.DefaultIngressClass,
			},
		},
	}
	store, err = NewFakeStore(FakeObjects{Secrets: secrets})
	require.NoError(err)
	require.NotNil(store)
	secretCerts, configMapCerts, err = store.ListCACerts()
	assert.NoError(err)
	assert.Len(secretCerts, 2, "expect two secrets as CA certificates")
	assert.Empty(configMapCerts, "expect 0 configmap as CA certificates")

	secrets = []*corev1.Secret{
		{
			Name:      "foo-secret",
			Namespace: "default",
			Labels: map[string]string{
				"konghq.com/ca-cert": "true",
			},
			Annotations: map[string]string{
				annotations.IngressClassKey: annotations.DefaultIngressClass,
			},
		},
	}
	configMaps = []*corev1.ConfigMap{
		{
			Name:      "foo-configmap",
			Namespace: "default",
			Labels: map[string]string{
				"konghq.com/ca-cert": "true",
			},
			Annotations: map[string]string{
				annotations.IngressClassKey: annotations.DefaultIngressClass,
			},
		},
	}
	store, err = NewFakeStore(
		FakeObjects{
			Secrets:    secrets,
			ConfigMaps: configMaps,
		},
	)
	require.NoError(err)
	require.NotNil(store)
	secretCerts, configMapCerts, err = store.ListCACerts()
	assert.NoError(err)
	assert.Len(secretCerts, 1, "expect 1 secret as CA certificates")
	assert.Len(configMapCerts, 1, "expect 1 configmap as CA certificates")
}

func TestFakeStoreHTTPRoute(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	classes := []*gwtypes.HTTPRoute{
		{
			Name: "foo",
			Spec: gwtypes.HTTPRouteSpec{},
		},
		{
			Name: "bar",
			Spec: gwtypes.HTTPRouteSpec{},
		},
	}
	store, err := NewFakeStore(FakeObjects{HTTPRoutes: classes})
	require.NoError(err)
	require.NotNil(store)
	routes, err := store.ListHTTPRoutes()
	assert.NoError(err)
	assert.Len(routes, 2, "expect two HTTPRoutes")
}

func TestFakeStoreUDPRoute(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	classes := []*gwtypes.UDPRoute{
		{
			Name: "foo",
			Spec: gwtypes.UDPRouteSpec{},
		},
		{
			Name: "bar",
			Spec: gwtypes.UDPRouteSpec{},
		},
	}
	store, err := NewFakeStore(FakeObjects{UDPRoutes: classes})
	require.NoError(err)
	require.NotNil(store)
	routes, err := store.ListUDPRoutes()
	assert.NoError(err)
	assert.Len(routes, 2, "expect two UDPRoutes")
}

func TestFakeStoreTCPRoute(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	classes := []*gwtypes.TCPRoute{
		{
			Name: "foo",
			Spec: gwtypes.TCPRouteSpec{},
		},
		{
			Name: "bar",
			Spec: gwtypes.TCPRouteSpec{},
		},
	}
	store, err := NewFakeStore(FakeObjects{TCPRoutes: classes})
	require.NoError(err)
	require.NotNil(store)
	routes, err := store.ListTCPRoutes()
	assert.NoError(err)
	assert.Len(routes, 2, "expect two TCPRoutes")
}

func TestFakeStoreTLSRoute(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	classes := []*gwtypes.TLSRoute{
		{
			Name: "foo",
			Spec: gwtypes.TLSRouteSpec{},
		},
		{
			Name: "bar",
			Spec: gwtypes.TLSRouteSpec{},
		},
	}
	store, err := NewFakeStore(FakeObjects{TLSRoutes: classes})
	require.NoError(err)
	require.NotNil(store)
	routes, err := store.ListTLSRoutes()
	assert.NoError(err)
	assert.Len(routes, 2, "expect two TLSRoutes")
}

func TestFakeStoreReferenceGrant(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	grants := []*gwtypes.ReferenceGrant{
		{
			Name: "foo",
			Spec: gwtypes.ReferenceGrantSpec{},
		},
		{
			Name: "bar",
			Spec: gwtypes.ReferenceGrantSpec{},
		},
	}
	store, err := NewFakeStore(FakeObjects{ReferenceGrants: grants})
	require.NoError(err)
	require.NotNil(store)
	routes, err := store.ListReferenceGrants()
	assert.NoError(err)
	assert.Len(routes, 2, "expect two ReferenceGrants")
}

func TestFakeStoreGateway(t *testing.T) {
	assert := assert.New(t)
	require := require.New(t)

	grants := []*gwtypes.Gateway{
		{
			Name: "foo",
			Spec: gwtypes.GatewaySpec{},
		},
		{
			Name: "bar",
			Spec: gwtypes.GatewaySpec{},
		},
	}
	store, err := NewFakeStore(FakeObjects{Gateways: grants})
	require.NoError(err)
	require.NotNil(store)
	routes, err := store.ListGateways()
	assert.NoError(err)
	assert.Len(routes, 2, "expect two Gateways")
}

func TestFakeStore_ListenerSets(t *testing.T) {
	listenerSets := []*gwtypes.ListenerSet{
		{
			Name:      "a",
			Namespace: "team-a",
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{Name: "gw"},
			},
		},
		{
			Name:      "b",
			Namespace: "team-b",
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{Name: "gw"},
			},
		},
	}
	store, err := NewFakeStore(FakeObjects{ListenerSets: listenerSets})
	require.NoError(t, err)
	require.NotNil(t, store)

	listed, err := store.ListListenerSets()
	require.NoError(t, err)
	assert.ElementsMatch(t, listenerSets, listed)

	got, err := store.GetListenerSet("team-a", "a")
	require.NoError(t, err)
	require.Equal(t, listenerSets[0], got)

	_, err = store.GetListenerSet("team-a", "missing")
	require.ErrorAs(t, err, &NotFoundError{})
}

func TestFakeStore_KongUpstreamPolicy(t *testing.T) {
	fakeObjects := FakeObjects{
		KongUpstreamPolicies: []*configurationv1beta1.KongUpstreamPolicy{
			{
				Name:      "foo",
				Namespace: "default",
				Spec: configurationv1beta1.KongUpstreamPolicySpec{
					Algorithm: new("least-connections"),
				},
			},
		},
	}
	store, err := NewFakeStore(fakeObjects)
	require.NoError(t, err)

	storedPolicy, err := store.GetKongUpstreamPolicy("default", "foo")
	require.NoError(t, err)
	require.Equal(t, fakeObjects.KongUpstreamPolicies[0], storedPolicy)
}

func TestFakeStore_KongServiceFacade(t *testing.T) {
	fakeObjects := FakeObjects{
		KongServiceFacades: []*incubatorv1alpha1.KongServiceFacade{
			{
				Name:      "foo",
				Namespace: "default",
				Spec: incubatorv1alpha1.KongServiceFacadeSpec{
					Backend: incubatorv1alpha1.KongServiceFacadeBackend{
						Name: "service-name",
						Port: 80,
					},
				},
			},
		},
	}

	store, err := NewFakeStore(fakeObjects)
	require.NoError(t, err)

	storedFacade, err := store.GetKongServiceFacade("default", "foo")
	require.NoError(t, err)
	require.Equal(t, fakeObjects.KongServiceFacades[0], storedFacade)
}
