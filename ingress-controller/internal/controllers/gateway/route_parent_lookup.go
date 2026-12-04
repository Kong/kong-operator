package gateway

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/gatewayapi"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// newClientParentLookup returns a gatewayapi.ParentLookup backed by the client.
// Objects that do not exist, and kinds that the API server does not serve, are
// returned as (nil, nil).
func newClientParentLookup(ctx context.Context, cl client.Reader) gatewayapi.ParentLookup {
	return clientParentLookup{ctx: ctx, cl: cl}
}

type clientParentLookup struct {
	ctx context.Context //nolint:containedctx // The lookup is short-lived and scoped to one reconciliation.
	cl  client.Reader
}

func (l clientParentLookup) Gateway(namespace, name string) (*gwtypes.Gateway, error) {
	return getOrNil(l.ctx, l.cl, k8stypes.NamespacedName{Namespace: namespace, Name: name}, &gwtypes.Gateway{})
}

func (l clientParentLookup) ListenerSet(namespace, name string) (*gwtypes.ListenerSet, error) {
	return getOrNil(l.ctx, l.cl, k8stypes.NamespacedName{Namespace: namespace, Name: name}, &gwtypes.ListenerSet{})
}

func (l clientParentLookup) Namespace(name string) (*corev1.Namespace, error) {
	return getOrNil(l.ctx, l.cl, k8stypes.NamespacedName{Name: name}, &corev1.Namespace{})
}

func getOrNil[T client.Object](ctx context.Context, cl client.Reader, nn k8stypes.NamespacedName, obj T) (T, error) {
	var zero T
	if err := cl.Get(ctx, nn, obj); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return zero, nil
		}
		return zero, err
	}
	return obj, nil
}
