package gateway

import (
	"context"
	"fmt"
	"reflect"

	"github.com/go-logr/logr"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/gatewayapi"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
)

// IsRouteAttachedToReconciledGatewayPredicate returns a predicate that passes
// events for routes attached to a Gateway reconciled by this controller, or to
// a ListenerSet of such a Gateway when listenerSetEnabled is true.
func IsRouteAttachedToReconciledGatewayPredicate[routeT gwtypes.RouteT](
	cl client.Reader,
	logger logr.Logger,
	gatewayNN controllers.OptionalNamespacedName,
	listenerSetEnabled bool,
	watched sets.Set[string],
) predicate.Predicate {
	return predicate.Funcs{
		GenericFunc: func(_ event.GenericEvent) bool {
			return false // we don't need to enqueue from generic
		},
		CreateFunc: func(e event.CreateEvent) bool {
			return IsRouteAttachedToReconciledGateway[routeT](cl, logger, gatewayNN, listenerSetEnabled, watched, e.Object)
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			return isOrWasRouteAttachedToReconciledGateway[routeT](cl, logger, gatewayNN, listenerSetEnabled, watched, e)
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return IsRouteAttachedToReconciledGateway[routeT](cl, logger, gatewayNN, listenerSetEnabled, watched, e.Object)
		},
	}
}

// IsRouteAttachedToReconciledGateway reports whether the route has a parentRef
// to a Gateway reconciled by this controller or, when listenerSetEnabled is
// true, to a ListenerSet of such a Gateway. A Gateway is reconciled when it is
// the specified gatewayNN or, when gatewayNN is not set, when its GatewayClass
// is controlled by this controller. It returns true when a lookup fails, so
// that the reconciler handles the error.
func IsRouteAttachedToReconciledGateway[routeT gwtypes.RouteT](
	cl client.Reader, log logr.Logger, gatewayNN controllers.OptionalNamespacedName, listenerSetEnabled bool,
	watched sets.Set[string], obj client.Object,
) bool {
	route, ok := obj.(routeT)
	if !ok {
		kind := obj.GetObjectKind().GroupVersionKind().Kind
		log.Error(
			fmt.Errorf("unexpected object type"),
			"Route watch predicate received unexpected object type",
			"expected", kind, "found", reflect.TypeOf(obj),
		)
		return false
	}

	parentRefs := getRouteParentRefs(route)
	lookup := newClientParentLookup(context.Background(), cl, watched)

	// If the reconciler has a GatewayNN set, only routes attached to that Gateway are reconciled.
	if gNN, ok := gatewayNN.Get(); ok {
		for _, parentRef := range parentRefs {
			if kind, ok := gatewayapipkg.ParentRefKind(parentRef); ok && kind == gwtypes.KindListenerSet {
				setGatewayNN, found, err := listenerSetGatewayNN(lookup, route.GetNamespace(), parentRef, listenerSetEnabled)
				if err != nil {
					log.Error(err, "Failed to get ListenerSet in route watch")
					// Return true to trigger reconciliation on lookup failure; the reconciler will handle the error.
					return true
				}
				if found && setGatewayNN == gNN {
					return true
				}
				continue
			}
			if parentRef.Namespace != nil && string(*parentRef.Namespace) != gNN.Namespace {
				continue
			}
			if string(parentRef.Name) != gNN.Name {
				continue
			}
			if parentRef.Kind != nil && *parentRef.Kind != "Gateway" {
				continue
			}
			if parentRef.Group != nil && *parentRef.Group != gwtypes.Group(gwtypes.GroupVersion.Group) {
				continue
			}
			return true
		}
		return false
	}

	// If the GatewayNN is not set, all routes are reconciled.
	// Hence we need to check if the route is attached to a Gateway that is managed by this controller.
	for _, parentRef := range parentRefs {
		kind, ok := gatewayapipkg.ParentRefKind(parentRef)
		if !ok {
			continue
		}
		namespace := route.GetNamespace()
		if parentRef.Namespace != nil {
			namespace = string(*parentRef.Namespace)
		}
		gatewayRef := k8stypes.NamespacedName{Namespace: namespace, Name: string(parentRef.Name)}

		// A ListenerSet parentRef is attached when the set's Gateway is reconciled.
		if kind == gwtypes.KindListenerSet {
			setGatewayNN, found, err := listenerSetGatewayNN(lookup, route.GetNamespace(), parentRef, listenerSetEnabled)
			if err != nil {
				log.Error(err, "Failed to get ListenerSet in route watch")
				// Return true to trigger reconciliation on lookup failure; the reconciler will handle the error.
				return true
			}
			if !found {
				continue
			}
			gatewayRef = setGatewayNN
		}

		if isGatewayReconciled(cl, log, watched, gatewayRef) {
			return true
		}
	}

	return false
}

// isGatewayReconciled reports whether the Gateway's GatewayClass is controlled
// by this controller. A Gateway in a namespace the cache does not watch is
// reported as not reconciled. It returns true when a lookup fails, so that the
// reconciler handles the error: returning false would silently skip the route.
func isGatewayReconciled(cl client.Reader, log logr.Logger, watched sets.Set[string], gatewayRef k8stypes.NamespacedName) bool {
	if !watchesNamespace(watched, gatewayRef.Namespace) {
		return false
	}
	var gateway gwtypes.Gateway
	if err := cl.Get(context.Background(), gatewayRef, &gateway); err != nil {
		log.Error(err, "Failed to get Gateway in route watch")
		return true
	}

	var gatewayClass gwtypes.GatewayClass
	if err := cl.Get(context.Background(), k8stypes.NamespacedName{Name: string(gateway.Spec.GatewayClassName)}, &gatewayClass); err != nil {
		log.Error(err, "Failed to get GatewayClass in route watch")
		return true
	}

	return isGatewayClassControlled(&gatewayClass)
}

// listenerSetGatewayNN returns the namespaced name of the Gateway that the
// ListenerSet selected by the parentRef of a route in routeNamespace is attached
// to. It returns false when listenerSetEnabled is false, when the set does not
// exist, or when its parentRef does not point to a Gateway.
func listenerSetGatewayNN(
	lookup gatewayapi.ParentLookup, routeNamespace string, parentRef gwtypes.ParentReference, listenerSetEnabled bool,
) (k8stypes.NamespacedName, bool, error) {
	if !listenerSetEnabled {
		return k8stypes.NamespacedName{}, false, nil
	}
	namespace := routeNamespace
	if parentRef.Namespace != nil {
		namespace = string(*parentRef.Namespace)
	}
	ls, err := lookup.ListenerSet(namespace, string(parentRef.Name))
	if err != nil {
		return k8stypes.NamespacedName{}, false, err
	}
	if ls == nil {
		return k8stypes.NamespacedName{}, false, nil
	}
	gatewayNN, ok := gatewayapipkg.ListenerSetParentNN(ls)
	if !ok || !lookup.WatchesNamespace(gatewayNN.Namespace) {
		return k8stypes.NamespacedName{}, false, nil
	}
	return gatewayNN, true, nil
}

func isOrWasRouteAttachedToReconciledGateway[routeT gwtypes.RouteT](
	cl client.Reader, log logr.Logger, gatewayNN controllers.OptionalNamespacedName, listenerSetEnabled bool,
	watched sets.Set[string], e event.UpdateEvent,
) bool {
	oldObj, newObj := e.ObjectOld, e.ObjectNew
	if IsRouteAttachedToReconciledGateway[routeT](cl, log, gatewayNN, listenerSetEnabled, watched, oldObj) ||
		IsRouteAttachedToReconciledGateway[routeT](cl, log, gatewayNN, listenerSetEnabled, watched, newObj) {
		return true
	}
	return routeHasKongParentStatus[routeT](oldObj, gatewayNN) || routeHasKongParentStatus[routeT](newObj, gatewayNN)
}

// routeHasKongParentStatus checks if a route has a parent status set by our controller
// (identified by our ControllerName). This is a fallback for cases where attachment changes
// due to external object modifications (e.g., GatewayClass controller name changes) that cause
// both old and new parentRef-based checks to return false. It ensures we still reconcile routes
// we previously managed so we can clean up stale parent status and dataplane state.
// When gatewayNN is set, only statuses whose parentRef matches the specified Gateway,
// and statuses for ListenerSets, are considered, preventing cross-instance interference
// when multiple KIC instances share the same controller name. A ListenerSet status
// cannot be matched to its Gateway without a lookup, so it always counts: the
// reconciliation then removes it only if the set is gone or attached to the Gateway.
func routeHasKongParentStatus[routeT gwtypes.RouteT](obj client.Object, gatewayNN controllers.OptionalNamespacedName) bool {
	route, ok := obj.(routeT)
	if !ok {
		return false
	}
	for _, parentStatus := range getRouteStatusParents(route) {
		if parentStatus.ControllerName != GetControllerName() {
			continue
		}
		if gNN, ok := gatewayNN.Get(); ok {
			kind, ok := gatewayapipkg.ParentRefKind(parentStatus.ParentRef)
			isListenerSet := ok && kind == gwtypes.KindListenerSet
			if !isListenerSet && !parentRefMatchesGatewayNN(parentStatus.ParentRef, obj.GetNamespace(), gNN) {
				continue
			}
		}
		return true
	}
	return false
}
