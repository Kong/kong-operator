package gateway

import (
	"context"
	"errors"
	"testing"

	"github.com/go-logr/logr"
	"github.com/samber/mo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers"
	ctrlref "github.com/kong/kong-operator/v2/ingress-controller/internal/controllers/reference"
	"github.com/kong/kong-operator/v2/ingress-controller/pkg/manager/scheme"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// recordingDataPlane is a controllers.DataPlane that records the objects
// passed to UpdateObject and DeleteObject.
type recordingDataPlane struct {
	controllers.DataPlane

	updated []client.Object
	deleted []client.Object
}

func (d *recordingDataPlane) UpdateObject(obj client.Object) error {
	d.updated = append(d.updated, obj)
	return nil
}

func (d *recordingDataPlane) DeleteObject(obj client.Object) error {
	d.deleted = append(d.deleted, obj)
	return nil
}

func objectKeys(objs []client.Object) []string {
	keys := make([]string, 0, len(objs))
	for _, obj := range objs {
		keys = append(keys, objectKindKey(obj))
	}
	return keys
}

func objectKindKey(obj client.Object) string {
	var kind string
	switch obj.(type) {
	case *gwtypes.ListenerSet:
		kind = "ListenerSet"
	case *corev1.Secret:
		kind = "Secret"
	default:
		kind = "Unknown"
	}
	return kind + ":" + obj.GetNamespace() + "/" + obj.GetName()
}

func TestListenerSetReconciler_Reconcile(t *testing.T) {
	gwc := &gwtypes.GatewayClass{
		Name: "kong",
		Spec: gwtypes.GatewayClassSpec{ControllerName: GetControllerName()},
	}
	sharedGW := &gwtypes.Gateway{
		Name:      "shared",
		Namespace: "infra",
		Spec:      gwtypes.GatewaySpec{GatewayClassName: "kong"},
	}
	otherGW := &gwtypes.Gateway{
		Name:      "other",
		Namespace: "infra",
		Spec:      gwtypes.GatewaySpec{GatewayClassName: "kong"},
	}
	cert := &corev1.Secret{Name: "a-cert", Namespace: "team-a"}
	newListenerSet := func(gatewayName string) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			Name:      "ls",
			Namespace: "team-a",
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{
					Name:      gwtypes.ObjectName(gatewayName),
					Namespace: new(gwtypes.Namespace("infra")),
				},
				Listeners: []gwtypes.ListenerEntry{{
					Name:     "https",
					Port:     443,
					Protocol: gwtypes.HTTPSProtocolType,
					TLS: &gwtypes.GatewayTLSConfig{
						CertificateRefs: []gwtypes.SecretObjectReference{{Name: "a-cert"}},
					},
				}},
			},
		}
	}
	gatewayNN := controllers.NewOptionalNamespacedName(mo.Some(k8stypes.NamespacedName{Namespace: "infra", Name: "shared"}))
	req := ctrl.Request{Namespace: "team-a", Name: "ls"}
	certKey := "Secret:team-a/a-cert"
	setKey := "ListenerSet:team-a/ls"

	newReconciler := func(objs ...client.Object) (*ListenerSetReconciler, *recordingDataPlane) {
		dp := &recordingDataPlane{}
		return &ListenerSetReconciler{
			Client:            fakeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(objs...).Build(),
			Log:               logr.Discard(),
			Scheme:            scheme.Get(),
			DataplaneClient:   dp,
			ReferenceIndexers: ctrlref.NewCacheIndexers(logr.Discard()),
			GatewayNN:         gatewayNN,
		}, dp
	}

	t.Run("attached set is stored with its certificate Secret", func(t *testing.T) {
		ls := newListenerSet("shared")
		r, dp := newReconciler(gwc, sharedGW, ls, cert)

		_, err := r.Reconcile(t.Context(), req)
		require.NoError(t, err)

		assert.ElementsMatch(t, []string{setKey, certKey}, objectKeys(dp.updated))
		assert.Empty(t, dp.deleted)
		referred, err := r.ReferenceIndexers.ListReferredObjects(ls)
		require.NoError(t, err)
		assert.Equal(t, []string{certKey}, objectKeys(referred))
	})

	t.Run("set targeting another Gateway is deleted", func(t *testing.T) {
		r, dp := newReconciler(gwc, sharedGW, otherGW, newListenerSet("other"), cert)

		_, err := r.Reconcile(t.Context(), req)
		require.NoError(t, err)

		assert.Empty(t, dp.updated)
		assert.Equal(t, []string{setKey}, objectKeys(dp.deleted))
	})

	t.Run("set of a Gateway with a foreign class is deleted", func(t *testing.T) {
		foreignGWC := &gwtypes.GatewayClass{
			Name: "foreign",
			Spec: gwtypes.GatewayClassSpec{ControllerName: "example.com/other"},
		}
		foreignGW := sharedGW.DeepCopy()
		foreignGW.Spec.GatewayClassName = "foreign"
		r, dp := newReconciler(foreignGWC, foreignGW, newListenerSet("shared"), cert)

		_, err := r.Reconcile(t.Context(), req)
		require.NoError(t, err)

		assert.Empty(t, dp.updated)
		assert.Equal(t, []string{setKey}, objectKeys(dp.deleted))
	})

	t.Run("set whose Gateway namespace is unwatched is deleted without reading it", func(t *testing.T) {
		dp := &recordingDataPlane{}
		cl := fakeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(newListenerSet("shared"), cert).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*gwtypes.Gateway); ok {
						return errors.New("unknown namespace for the cache")
					}
					return c.Get(ctx, key, obj, opts...)
				},
			}).Build()
		r := &ListenerSetReconciler{
			Client:            cl,
			Log:               logr.Discard(),
			Scheme:            scheme.Get(),
			DataplaneClient:   dp,
			ReferenceIndexers: ctrlref.NewCacheIndexers(logr.Discard()),
			GatewayNN:         gatewayNN,
			WatchedNamespaces: sets.New("team-a"),
		}

		_, err := r.Reconcile(t.Context(), req)
		require.NoError(t, err)

		assert.Empty(t, dp.updated)
		assert.Equal(t, []string{setKey}, objectKeys(dp.deleted))
	})

	t.Run("set whose parentRef has an explicit empty group is refused with an error", func(t *testing.T) {
		ls := newListenerSet("shared")
		ls.Spec.ParentRef.Group = new(gwtypes.Group(""))
		r, dp := newReconciler(gwc, sharedGW, ls, cert)

		require.True(t, r.isListenerSetOfReconciledGateway(ls), "the predicate must queue the set so the refusal is reported")

		_, err := r.Reconcile(t.Context(), req)
		require.ErrorContains(t, err, "is the core API group")

		assert.Empty(t, dp.updated)
		assert.Equal(t, []string{setKey}, objectKeys(dp.deleted))
	})

	t.Run("set whose parentRef names another group is skipped quietly", func(t *testing.T) {
		ls := newListenerSet("shared")
		ls.Spec.ParentRef.Group = new(gwtypes.Group("example.com"))
		r, dp := newReconciler(gwc, sharedGW, ls, cert)

		_, err := r.Reconcile(t.Context(), req)
		require.NoError(t, err)

		assert.Empty(t, dp.updated)
		assert.Equal(t, []string{setKey}, objectKeys(dp.deleted))
	})

	t.Run("deleted set is removed with its references", func(t *testing.T) {
		ls := newListenerSet("shared")
		r, dp := newReconciler(gwc, sharedGW, ls, cert)
		_, err := r.Reconcile(t.Context(), req)
		require.NoError(t, err)
		require.NoError(t, r.Delete(t.Context(), ls))
		dp.updated, dp.deleted = nil, nil

		_, err = r.Reconcile(t.Context(), req)
		require.NoError(t, err)

		assert.Equal(t, []string{setKey}, objectKeys(dp.deleted))
		referred, err := r.ReferenceIndexers.ListReferredObjects(&gwtypes.ListenerSet{Name: "ls", Namespace: "team-a"})
		require.NoError(t, err)
		assert.Empty(t, referred)
	})
}

func TestListGatewaysForSecret_IgnoresListenerSetReferrers(t *testing.T) {
	indexers := ctrlref.NewCacheIndexers(logr.Discard())
	secret := &corev1.Secret{
		APIVersion: "v1",
		Kind:       "Secret",
		Name:       "cert",
		Namespace:  "default",
	}
	gw := &gwtypes.Gateway{Name: "gw", Namespace: "default"}
	ls := &gwtypes.ListenerSet{Name: "ls", Namespace: "default"}
	require.NoError(t, indexers.SetObjectReference(gw, secret))
	require.NoError(t, indexers.SetObjectReference(ls, secret))

	r := &GatewayReconciler{Log: logr.Discard(), ReferenceIndexers: indexers}
	recs := r.listGatewaysForSecret(t.Context(), secret)

	require.Len(t, recs, 1)
	assert.Equal(t, k8stypes.NamespacedName{Namespace: "default", Name: "gw"}, recs[0].NamespacedName)
}

func TestListenerSetReconciler_listListenerSetsForGatewayClass(t *testing.T) {
	gatewayClass := &gwtypes.GatewayClass{
		Name: "kong",
		Spec: gwtypes.GatewayClassSpec{ControllerName: GetControllerName()},
	}
	gateway := func(name, class string) *gwtypes.Gateway {
		return &gwtypes.Gateway{
			Name:      name,
			Namespace: "infra",
			Spec:      gwtypes.GatewaySpec{GatewayClassName: gwtypes.ObjectName(class)},
		}
	}
	set := func(name, parent string) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			Name:      name,
			Namespace: "app",
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{
					Namespace: new(gwtypes.Namespace("infra")),
					Name:      gwtypes.ObjectName(parent),
				},
			},
		}
	}

	testCases := []struct {
		name      string
		gatewayNN *k8stypes.NamespacedName
		expected  []k8stypes.NamespacedName
	}{{
		name:     "all Gateways using the class",
		expected: []k8stypes.NamespacedName{{Namespace: "app", Name: "set-of-shared"}, {Namespace: "app", Name: "set-of-other"}},
	}, {
		name:      "only the Gateway named by GatewayNN",
		gatewayNN: &k8stypes.NamespacedName{Namespace: "infra", Name: "other"},
		expected:  []k8stypes.NamespacedName{{Namespace: "app", Name: "set-of-other"}},
	}}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gatewayNN := controllers.NewOptionalNamespacedName(mo.None[k8stypes.NamespacedName]())
			if tc.gatewayNN != nil {
				gatewayNN = controllers.NewOptionalNamespacedName(mo.Some(*tc.gatewayNN))
			}
			cl := fakeclient.NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(
					gateway("shared", "kong"), gateway("other", "kong"), gateway("elsewhere", "other"),
					set("set-of-shared", "shared"), set("set-of-other", "other"), set("set-of-elsewhere", "elsewhere"),
				).
				Build()
			r := &ListenerSetReconciler{Client: cl, Log: logr.Discard(), GatewayNN: gatewayNN}

			recs := r.listListenerSetsForGatewayClass(t.Context(), gatewayClass)

			var got []k8stypes.NamespacedName
			for _, rec := range recs {
				got = append(got, rec.NamespacedName)
			}
			assert.ElementsMatch(t, tc.expected, got)
		})
	}
}
