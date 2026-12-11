package gateway

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
)

const (
	// routeListenersetParentIndexKey indexes routes by the ListenerSets their
	// parentRefs select.
	routeListenersetParentIndexKey = "route-listenersetparent"
	// listenerSetParentGatewayIndexKey indexes ListenerSets by their parent
	// Gateway.
	listenerSetParentGatewayIndexKey = "listenerset-parentgateway"
)

// SetupListenerSetRouteIndices registers the indexes the ListenerSet watches
// query, once per kind and field. Registering the same kind and field twice
// fails with an indexer conflict.
//
// These coexist with the BackendTLSPolicy indexes: httpRouteParentRefIndexKey
// indexes the same kind on the parent Gateway under another field name, and is
// registered only by that controller.
func SetupListenerSetRouteIndices(
	mgr ctrl.Manager, listenerSetEnabled bool,
	crdExists func(schema.GroupVersionResource) (bool, error),
) error {
	if !listenerSetEnabled {
		return nil
	}

	routeIndexers := []struct {
		resource string
		object   client.Object
		index    client.IndexerFunc
	}{
		{"httproutes", &gwtypes.HTTPRoute{}, indexRouteOnListenerSetParent[*gwtypes.HTTPRoute]},
		{"grpcroutes", &gwtypes.GRPCRoute{}, indexRouteOnListenerSetParent[*gwtypes.GRPCRoute]},
		{"tcproutes", &gwtypes.TCPRoute{}, indexRouteOnListenerSetParent[*gwtypes.TCPRoute]},
		{"tlsroutes", &gwtypes.TLSRoute{}, indexRouteOnListenerSetParent[*gwtypes.TLSRoute]},
		{"udproutes", &gwtypes.UDPRoute{}, indexRouteOnListenerSetParent[*gwtypes.UDPRoute]},
	}
	for _, routeIndexer := range routeIndexers {
		gvr := schema.GroupVersionResource{
			Group:    gatewayv1.GroupVersion.Group,
			Version:  gatewayv1.GroupVersion.Version,
			Resource: routeIndexer.resource,
		}
		exists, err := crdExists(gvr)
		if err != nil {
			return fmt.Errorf("failed to check whether the %s CRD is installed: %w", routeIndexer.resource, err)
		}
		if !exists {
			continue
		}
		if err := mgr.GetCache().IndexField(
			context.Background(), routeIndexer.object, routeListenersetParentIndexKey, routeIndexer.index,
		); err != nil {
			return fmt.Errorf("failed to index %T on the ListenerSet parent: %w", routeIndexer.object, err)
		}
	}

	if err := mgr.GetCache().IndexField(
		context.Background(),
		&gwtypes.ListenerSet{},
		listenerSetParentGatewayIndexKey,
		indexListenerSetOnParentGateway,
	); err != nil {
		return fmt.Errorf("failed to index ListenerSets on the parent Gateway: %w", err)
	}
	return nil
}

// indexRouteOnListenerSetParent returns the keys of the ListenerSets the route
// selects as parents. A parentRef without a kind, with the core group, or with
// any other kind selects no ListenerSet.
func indexRouteOnListenerSetParent[routeT gwtypes.RouteT](obj client.Object) []string {
	route, ok := obj.(routeT)
	if !ok {
		return nil
	}

	keys := make(map[string]struct{})
	for _, ref := range getRouteParentRefs(route) {
		if kind, ok := gatewayapipkg.ParentRefKind(ref); !ok || kind != gwtypes.KindListenerSet {
			continue
		}
		namespace := route.GetNamespace()
		if ref.Namespace != nil {
			namespace = string(*ref.Namespace)
		}
		keys[namespace+"/"+string(ref.Name)] = struct{}{}
	}
	return slices.Collect(maps.Keys(keys))
}

func indexListenerSetOnParentGateway(obj client.Object) []string {
	set, ok := obj.(*gwtypes.ListenerSet)
	if !ok {
		return nil
	}
	parentNN, ok := gatewayapipkg.ListenerSetParentNN(set)
	if !ok {
		return nil
	}
	return []string{parentNN.String()}
}
