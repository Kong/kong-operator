package gateway

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/gatewayapi"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// newClientParentLookup returns a gatewayapi.ParentLookup backed by the client.
// Objects that do not exist, that live in a namespace the cache does not
// watch, and kinds that the API server does not serve, are returned as
// (nil, nil). A nil watched set means every namespace is watched.
func newClientParentLookup(ctx context.Context, cl client.Reader, watched sets.Set[string]) gatewayapi.ParentLookup {
	return clientParentLookup{ctx: ctx, cl: cl, watched: watched}
}

type clientParentLookup struct {
	ctx     context.Context //nolint:containedctx // The lookup is short-lived and scoped to one reconciliation.
	cl      client.Reader
	watched sets.Set[string] // nil means every namespace is watched.
}

// watchesNamespace reports whether the namespace-scoped cache holds namespace.
// A nil set means the cache watches every namespace.
func watchesNamespace(watched sets.Set[string], namespace string) bool {
	return watched == nil || watched.Has(namespace)
}

func (l clientParentLookup) WatchesNamespace(namespace string) bool {
	return watchesNamespace(l.watched, namespace)
}

func (l clientParentLookup) Gateway(namespace, name string) (*gwtypes.Gateway, error) {
	if !l.WatchesNamespace(namespace) {
		return nil, nil
	}
	return getOrNil(l.ctx, l.cl, k8stypes.NamespacedName{Namespace: namespace, Name: name}, &gwtypes.Gateway{})
}

func (l clientParentLookup) ListenerSet(namespace, name string) (*gwtypes.ListenerSet, error) {
	if !l.WatchesNamespace(namespace) {
		return nil, nil
	}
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
