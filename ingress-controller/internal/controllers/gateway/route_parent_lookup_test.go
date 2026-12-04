package gateway

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

func TestClientParentLookup_NotFoundIsNil(t *testing.T) {
	t.Run("absent objects are nil", func(t *testing.T) {
		scheme := runtime.NewScheme()
		require.NoError(t, gatewayv1.Install(scheme))
		require.NoError(t, corev1.AddToScheme(scheme))
		l := newClientParentLookup(t.Context(), fakeclient.NewClientBuilder().WithScheme(scheme).Build())

		gw, err := l.Gateway("ns", "gw")
		require.NoError(t, err)
		assert.Nil(t, gw)

		ls, err := l.ListenerSet("ns", "ls")
		require.NoError(t, err)
		assert.Nil(t, ls)

		ns, err := l.Namespace("ns")
		require.NoError(t, err)
		assert.Nil(t, ns)
	})

	t.Run("present objects are returned", func(t *testing.T) {
		scheme := runtime.NewScheme()
		require.NoError(t, gatewayv1.Install(scheme))
		require.NoError(t, corev1.AddToScheme(scheme))
		cl := fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(
			&gwtypes.Gateway{Namespace: "ns", Name: "gw"},
			&gwtypes.ListenerSet{Namespace: "ns", Name: "ls"},
			&corev1.Namespace{Name: "ns"},
		).Build()
		l := newClientParentLookup(t.Context(), cl)

		gw, err := l.Gateway("ns", "gw")
		require.NoError(t, err)
		require.NotNil(t, gw)
		assert.Equal(t, "gw", gw.Name)

		ls, err := l.ListenerSet("ns", "ls")
		require.NoError(t, err)
		require.NotNil(t, ls)
		assert.Equal(t, "ls", ls.Name)

		ns, err := l.Namespace("ns")
		require.NoError(t, err)
		require.NotNil(t, ns)
		assert.Equal(t, "ns", ns.Name)
	})

	// newClientFailingWith returns a client whose Get fails with err, as when
	// the ListenerSet CRD is not installed (NoKindMatch).
	newClientFailingWith := func(err error) ctrlclient.Reader {
		scheme := runtime.NewScheme()
		require.NoError(t, gatewayv1.Install(scheme))
		return fakeclient.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
			Get: func(context.Context, ctrlclient.WithWatch, ctrlclient.ObjectKey, ctrlclient.Object, ...ctrlclient.GetOption) error {
				return err
			},
		}).Build()
	}

	t.Run("a ListenerSet kind that is not served yields nil", func(t *testing.T) {
		noMatch := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: gatewayv1.GroupName, Kind: "ListenerSet"}}
		l := newClientParentLookup(t.Context(), newClientFailingWith(noMatch))

		ls, err := l.ListenerSet("ns", "ls")
		require.NoError(t, err)
		assert.Nil(t, ls)
	})

	t.Run("other errors are returned", func(t *testing.T) {
		l := newClientParentLookup(t.Context(), newClientFailingWith(errors.New("boom")))

		ls, err := l.ListenerSet("ns", "ls")
		require.ErrorContains(t, err, "boom")
		assert.Nil(t, ls)
	})
}
