package store

import (
	"errors"

	corev1 "k8s.io/api/core/v1"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/gatewayapi"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// NewParentLookup returns a gatewayapi.ParentLookup backed by the store.
// Objects missing from the store are returned as (nil, nil).
func NewParentLookup(s Storer) gatewayapi.ParentLookup {
	return storeParentLookup{store: s}
}

type storeParentLookup struct {
	store Storer
}

func (l storeParentLookup) Gateway(namespace, name string) (*gwtypes.Gateway, error) {
	return nilIfNotFound(l.store.GetGateway(namespace, name))
}

func (l storeParentLookup) ListenerSet(namespace, name string) (*gwtypes.ListenerSet, error) {
	return nilIfNotFound(l.store.GetListenerSet(namespace, name))
}

func (l storeParentLookup) Namespace(name string) (*corev1.Namespace, error) {
	return nilIfNotFound(l.store.GetNamespace(name))
}

// WatchesNamespace always reports true: the store only holds objects of
// watched namespaces.
func (l storeParentLookup) WatchesNamespace(string) bool { return true }

func nilIfNotFound[T any](obj *T, err error) (*T, error) {
	if errors.As(err, &NotFoundError{}) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return obj, nil
}
