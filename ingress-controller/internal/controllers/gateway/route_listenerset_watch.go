package gateway

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/api/meta"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
)

// listListenerSetsForGateway returns the namespaced names of the ListenerSets
// whose parentRef points to the Gateway. It queries the index of the ListenerSet
// parents, and falls back to listing every ListenerSet when the index is
// missing. It returns nil when listenerSetEnabled is false. A list failure is
// logged and also returns nil.
func listListenerSetsForGateway(
	ctx context.Context, cl client.Reader, log logr.Logger, gw *gwtypes.Gateway, listenerSetEnabled bool,
) []k8stypes.NamespacedName {
	if !listenerSetEnabled {
		return nil
	}
	gwNN := client.ObjectKeyFromObject(gw)
	var sets gwtypes.ListenerSetList
	indexed := true
	if err := cl.List(ctx, &sets, client.MatchingFields{listenerSetParentGatewayIndexKey: gwNN.String()}); err != nil {
		// shortcut: a direct client, or a manager started before the ListenerSet
		// CRD, has no index; upgrade if the full list shows up in profiles.
		indexed = false
		log.V(1).Info("Falling back to a full ListenerSet list", "error", err)
		if err := cl.List(ctx, &sets); err != nil {
			log.Error(err, "Failed to list ListenerSet objects from the cached client")
			return nil
		}
	}
	var attached []k8stypes.NamespacedName
	for i := range sets.Items {
		set := &sets.Items[i]
		if !indexed {
			parentNN, ok := gatewayapipkg.ListenerSetParentNN(set)
			if !ok || parentNN != gwNN {
				continue
			}
		}
		attached = append(attached, client.ObjectKeyFromObject(set))
	}
	return attached
}

// parentRefSelectsAnyListenerSet reports whether the parentRef of a route in
// routeNamespace selects one of the ListenerSets.
func parentRefSelectsAnyListenerSet(routeNamespace string, ref gwtypes.ParentReference, sets []k8stypes.NamespacedName) bool {
	return slices.ContainsFunc(sets, func(set k8stypes.NamespacedName) bool {
		return gatewayapipkg.ParentRefSelects(routeNamespace, ref, gwtypes.KindListenerSet, set.Namespace, set.Name)
	})
}

// listRoutesForListenerSet returns a map function that enqueues the routes of
// type routeT whose parentRefs select the ListenerSet. It queries the index of
// the route ListenerSet parents, and falls back to listing every route of the
// kind and filtering it when the index is missing. newList returns an empty list
// of that route type.
func listRoutesForListenerSet[routeT gwtypes.RouteT](
	cl client.Reader, log logr.Logger, newList func() client.ObjectList,
) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		ls, ok := obj.(*gwtypes.ListenerSet)
		if !ok {
			log.Error(errInvalidType, "Found invalid type in event handlers", "expected", "ListenerSet", "found", reflect.TypeOf(obj))
			return nil
		}
		list := newList()
		indexed := true
		setNN := client.ObjectKeyFromObject(ls)
		if err := cl.List(ctx, list, client.MatchingFields{routeListenersetParentIndexKey: setNN.String()}); err != nil {
			// shortcut: a direct client, or a manager started before the route
			// CRD, has no index; upgrade if the full list shows up in profiles.
			indexed = false
			log.V(1).Info("Falling back to a full route list", "listenerset", setNN, "error", err)
			if err := cl.List(ctx, list); err != nil {
				log.Error(err, "Failed to list route objects from the cached client", "listenerset", setNN)
				return nil
			}
		}
		items, err := meta.ExtractList(list)
		if err != nil {
			log.Error(err, "Failed to extract route objects from list", "listenerset", setNN)
			return nil
		}
		var recs []reconcile.Request
		for _, item := range items {
			route, ok := item.(routeT)
			if !ok {
				log.Error(fmt.Errorf("unexpected object type %T", item), "Failed to extract route objects from list")
				return nil
			}
			if !indexed {
				selected := slices.ContainsFunc(getRouteParentRefs(route), func(ref gwtypes.ParentReference) bool {
					return gatewayapipkg.ParentRefSelects(route.GetNamespace(), ref, gwtypes.KindListenerSet, ls.Namespace, ls.Name)
				})
				if !selected {
					continue
				}
			}
			recs = append(recs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(route)})
		}
		return recs
	}
}

// listRoutesForGateway returns a map function that enqueues the routes of type
// routeT that select the Gateway or any of its ListenerSets. The relationship
// between routes and their parents (by way of .Spec.ParentRefs) must be
// discovered by object relation, so this implementation effectively does a map
// reduce to determine inclusion, relying on the cached manager client.
//
// NOTE:
// due to a race condition where a Gateway and a GatewayClass may be updated at
// the same time and could cause a changed Gateway object to look like it wasn't
// in-class while in reality it may still have active data-plane configurations
// because it was recently in-class, we can't reliably filter Gateway objects
// based on class as we can't verify that didn't change since we received the
// object. As such the current implementation enqueues ALL routes of that kind
// for reconciliation every time a Gateway changes. This is not ideal, but after
// communicating with other members of the community this appears to be a
// standard approach across multiple implementations at the moment for
// v1alpha2. As future releases of Gateway come out we'll need to continue
// iterating on this and perhaps advocating for upstream changes to help avoid
// this kind of problem without having to enqueue extra objects.
func listRoutesForGateway[routeT gwtypes.RouteT](
	cl client.Reader, log logr.Logger, gatewayNN controllers.OptionalNamespacedName,
	listenerSetEnabled bool, newList func() client.ObjectList,
) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		gw, ok := obj.(*gwtypes.Gateway)
		if !ok {
			log.Error(errInvalidType, "Found invalid type in event handlers", "expected", "Gateway", "found", reflect.TypeOf(obj))
			return nil
		}

		// If the flag `--gateway-to-reconcile` is set, KIC will only reconcile the specified gateway.
		if !gatewayNN.Matches(gw) {
			return nil
		}

		list := newList()
		if err := cl.List(ctx, list); err != nil {
			log.Error(err, "Failed to list route objects from the cached client")
			return nil
		}
		items, err := meta.ExtractList(list)
		if err != nil {
			log.Error(err, "Failed to extract route objects from list")
			return nil
		}

		// routes attached to a ListenerSet of the Gateway depend on the Gateway too
		listenerSets := listListenerSetsForGateway(ctx, cl, log, gw, listenerSetEnabled)

		var queue []reconcile.Request
		for _, item := range items {
			route, ok := item.(routeT)
			if !ok {
				log.Error(fmt.Errorf("unexpected object type %T", item), "Failed to extract route objects from list")
				return nil
			}
			selected := slices.ContainsFunc(getRouteParentRefs(route), func(ref gwtypes.ParentReference) bool {
				return gatewayapipkg.ParentRefSelects(route.GetNamespace(), ref, gwtypes.KindGateway, gw.Namespace, gw.Name) ||
					parentRefSelectsAnyListenerSet(route.GetNamespace(), ref, listenerSets)
			})
			if selected {
				queue = append(queue, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(route)})
			}
		}
		return queue
	}
}
