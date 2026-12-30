package store

import (
	"fmt"
	"strconv"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"

	configurationv1beta1 "github.com/kong/kong-operator/v2/api/configuration/v1beta1"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/annotations"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

func TestCacheStoresGet(t *testing.T) {
	t.Log("configuring some yaml objects to store in the cache")
	svcYAML := []byte(`---
apiVersion: v1
kind: Service
metadata:
  name: httpbin-deployment
  namespace: default
  labels:
    app: httpbin
spec:
  ports:
  - port: 80
    protocol: TCP
    targetPort: 80
  selector:
    app: httpbin
  type: ClusterIP
`)
	ingYAML := []byte(`---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: httpbin-ingress
  namespace: default
spec:
  ingressClassName: kong
  rules:
  - http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: httpbin-deployment
            port:
              number: 80
`)

	t.Log("creating a new cache store from object yaml files")
	cs, err := NewCacheStoresFromObjYAML(svcYAML, ingYAML)
	require.NoError(t, err)

	t.Log("verifying that the cache store doesnt try to retrieve unsupported object types")
	_, exists, err := cs.Get(new(appsv1.Deployment))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "Deployment is not a supported cache object type")
	assert.False(t, exists)

	t.Log("verifying the integrity of the cache store")
	assert.Len(t, cs.IngressV1.List(), 1)
	assert.Len(t, cs.Service.List(), 1)
	_, exists, err = cs.Get(&corev1.Service{Namespace: "doesntexist", Name: "doesntexist"})
	assert.NoError(t, err)
	assert.False(t, exists)

	var got any
	t.Log("ensuring that we can Get() the objects back out of the cache store")
	svc := &corev1.Service{Namespace: "default", Name: "httpbin-deployment"}
	ing := &netv1.Ingress{Namespace: "default", Name: "httpbin-ingress"}
	got, exists, err = cs.Get(svc)
	assert.NoError(t, err)
	assert.True(t, exists)
	gotSvc, ok := got.(*corev1.Service)
	require.True(t, ok)
	require.NotEmpty(t, gotSvc.Kind)
	got, exists, err = cs.Get(ing)
	assert.NoError(t, err)
	assert.True(t, exists)
	gotIng, ok := got.(*netv1.Ingress)
	require.True(t, ok)
	require.NotEmpty(t, gotIng.Kind)
}

func TestGetIngressClassHandling(t *testing.T) {
	tests := []struct {
		name string
		objs FakeObjects
		want annotations.ClassMatching
	}{
		{
			name: "does not exist",
			objs: FakeObjects{},
			want: annotations.ExactClassMatch,
		},
		{
			name: "not default",
			objs: FakeObjects{
				IngressClassesV1: []*netv1.IngressClass{
					{
						Name: annotations.DefaultIngressClass,
						Spec: netv1.IngressClassSpec{
							Controller: IngressClassKongController,
						},
					},
				},
			},
			want: annotations.ExactClassMatch,
		},
		{
			name: "default",
			objs: FakeObjects{
				IngressClassesV1: []*netv1.IngressClass{
					{
						Name: annotations.DefaultIngressClass,
						Annotations: map[string]string{
							"ingressclass.kubernetes.io/is-default-class": "true",
						},
						Spec: netv1.IngressClassSpec{
							Controller: IngressClassKongController,
						},
					},
				},
			},
			want: annotations.ExactOrEmptyClassMatch,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := NewFakeStore(tt.objs)
			require.NoError(t, err)
			if got := s.(*Store).getIngressClassHandling(); got != tt.want {
				t.Errorf("s.getIngressClassHandling() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStore_Getters(t *testing.T) {
	t.Run("GetKongUpstreamPolicy", func(t *testing.T) {
		cacheStores := NewCacheStores()
		s := New(cacheStores, annotations.DefaultIngressClass, logr.Discard())

		_, err := s.GetKongUpstreamPolicy("default", "kong-upstream-policy")
		require.ErrorAs(t, err, &NotFoundError{})

		upstreamPolicy := &configurationv1beta1.KongUpstreamPolicy{
			Name:      "kong-upstream-policy",
			Namespace: "default",
			Spec: configurationv1beta1.KongUpstreamPolicySpec{
				Algorithm: new("least-connections"),
			},
		}
		err = cacheStores.Add(upstreamPolicy)
		require.NoError(t, err)

		storedObj, err := s.GetKongUpstreamPolicy("default", "kong-upstream-policy")
		require.NoError(t, err)
		require.Equal(t, upstreamPolicy, storedObj)
	})

	t.Run("GetListenerSet and ListListenerSets", func(t *testing.T) {
		cacheStores := NewCacheStores()
		s := New(cacheStores, annotations.DefaultIngressClass, logr.Discard())

		_, err := s.GetListenerSet("team-a", "a")
		require.ErrorAs(t, err, &NotFoundError{})
		listed, err := s.ListListenerSets()
		require.NoError(t, err)
		require.Empty(t, listed)

		listenerSet := &gwtypes.ListenerSet{
			Name:      "a",
			Namespace: "team-a",
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{Name: "gw"},
			},
		}
		require.NoError(t, cacheStores.Add(listenerSet))

		storedObj, err := s.GetListenerSet("team-a", "a")
		require.NoError(t, err)
		require.Equal(t, listenerSet, storedObj)

		listed, err = s.ListListenerSets()
		require.NoError(t, err)
		require.Equal(t, []*gwtypes.ListenerSet{listenerSet}, listed)

		typedStore, err := GetTypedStore[*gwtypes.ListenerSet](cacheStores)
		require.NoError(t, err)
		require.Same(t, cacheStores.ListenerSet, typedStore)
	})
}

func TestCacheStoresFromObjYAML_ListenerSet(t *testing.T) {
	listenerSetYAML := []byte(`---
apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: a
  namespace: team-a
spec:
  parentRef:
    name: gw
  listeners:
  - name: http
    port: 8080
    protocol: HTTP
`)

	cs, err := NewCacheStoresFromObjYAML(listenerSetYAML)
	require.NoError(t, err)
	require.Len(t, cs.ListenerSet.List(), 1)

	got, exists, err := cs.Get(&gwtypes.ListenerSet{Namespace: "team-a", Name: "a"})
	require.NoError(t, err)
	require.True(t, exists)
	listenerSet, ok := got.(*gwtypes.ListenerSet)
	require.True(t, ok)
	require.Equal(t, gwtypes.ObjectName("gw"), listenerSet.Spec.ParentRef.Name)
}

func benchmarkListHTTPRoutes(b *testing.B, count int) {
	// Create a new cache store
	cs := NewCacheStores()
	c := New(cs, "kong", logr.Discard())

	// Add some HTTPRoutes to the cache store
	for i := range count {
		route := &gwtypes.HTTPRoute{
			Name:      fmt.Sprintf("route-%d", i),
			Namespace: "default",
			Spec: gwtypes.HTTPRouteSpec{
				Rules: []gwtypes.HTTPRouteRule{
					{
						Matches: []gwtypes.HTTPRouteMatch{
							{
								Path: &gwtypes.HTTPPathMatch{
									Type:  new(gwtypes.PathMatchExact),
									Value: new("/test1"),
								},
								Method: new(gwtypes.HTTPMethodGet),
							},
							{
								Path: &gwtypes.HTTPPathMatch{
									Type:  new(gwtypes.PathMatchExact),
									Value: new("/test2"),
								},
								Method: new(gwtypes.HTTPMethodGet),
							},
						},
					},
				},
				CommonRouteSpec: gwtypes.CommonRouteSpec{},
			},
		}

		require.NoError(b, cs.HTTPRoute.Add(route))
	}

	for b.Loop() {
		_, err := c.ListHTTPRoutes()
		require.NoError(b, err)
	}
}

func BenchmarkListHTTPRoutes(b *testing.B) {
	counts := []int{1000, 10000, 100000, 1000000}
	for _, count := range counts {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			b.ResetTimer()
			benchmarkListHTTPRoutes(b, count)
			b.ReportAllocs()
		})
	}
}
