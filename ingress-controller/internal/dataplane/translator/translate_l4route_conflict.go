package translator

import (
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/gatewayapi"
	mgrconsts "github.com/kong/kong-operator/v2/ingress-controller/internal/manager/consts"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/store"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
)

// L4Route constrains layer-4 Gateway API route types whose listener
// arbitration follows GEP-2645 (single winner per listener; no SNI
// multiplexing). Embedding gwtypes.RouteT lets this type parameter be
// passed directly to the shared listener-attachment predicates in the
// gatewayapi package.
type L4Route interface {
	gwtypes.RouteT
	*gwtypes.UDPRoute | *gwtypes.TCPRoute
}

// pickWinningL4Route returns the route that wins GEP-2645 arbitration for a
// listener: the route with the oldest CreationTimestamp; ties broken by
// namespace/name (alphabetical ascending). Returns the zero value when the
// input is empty.
//
// Caller must have already filtered the input to routes whose ParentRef
// matches the same (Gateway, Listener) tuple.
func pickWinningL4Route[T L4Route](routes []T) T {
	var winner T
	if len(routes) == 0 {
		return winner
	}
	winner = routes[0]
	for _, r := range routes[1:] {
		if l4RouteLess(r, winner) {
			winner = r
		}
	}
	return winner
}

// l4RouteLess returns true if a should sort before b per GEP-2645:
// older creationTimestamp first, then namespace/name ascending.
func l4RouteLess[T L4Route](a, b T) bool {
	aTS, bTS := a.GetCreationTimestamp(), b.GetCreationTimestamp()
	if !aTS.Equal(&bTS) {
		return aTS.Before(&bTS)
	}
	return a.GetNamespace()+"/"+a.GetName() < b.GetNamespace()+"/"+b.GetName()
}

// l4Parent identifies a route parent: its kind and its own namespace and name.
// The kind tells a Gateway from a ListenerSet with the same namespace and name.
type l4Parent struct {
	kind gwtypes.Kind
	nn   types.NamespacedName
}

// l4Listener pairs a parent listener with its parent's listener statuses, so
// that per-route attachment predicates (AllowedRoutes, SupportedKinds,
// Programmed) can be evaluated later, once a candidate route is known.
type l4Listener struct {
	listener gatewayv1.Listener
	parent   l4Parent
	statuses []gatewayv1.ListenerStatus
}

// l4ListenerKey identifies a single parent listener: parent + listener name +
// port. Used as a map key to group routes by listener.
type l4ListenerKey struct {
	parent       l4Parent
	listenerName string
	port         gatewayv1.PortNumber
}

// l4RouteParentRefs returns the ParentRefs of a layer-4 route. Type-switches
// over the concrete route type since UDPRouteSpec and TCPRouteSpec are
// distinct types that share the same CommonRouteSpec shape.
func l4RouteParentRefs[T L4Route](r T) []gatewayv1.ParentReference {
	switch rr := any(r).(type) {
	case *gwtypes.UDPRoute:
		return rr.Spec.ParentRefs
	case *gwtypes.TCPRoute:
		return rr.Spec.ParentRefs
	}
	return nil
}

// l4ParentOf returns the identity of a resolved route parent.
func l4ParentOf(parent gatewayapi.RouteParent) l4Parent {
	return l4Parent{
		kind: parent.Kind,
		nn:   types.NamespacedName{Namespace: parent.Namespace(), Name: parent.Name()},
	}
}

// collectL4ListenersByGateway resolves every parent referenced by any
// ParentRef across the given routes and returns a map keyed by parent of its
// listeners matching the given protocol. Parents that cannot be resolved, or
// whose Gateway is not controlled by this controller, are omitted.
func collectL4ListenersByGateway[T L4Route](
	storer store.Storer,
	routes []T,
	protocol gatewayv1.ProtocolType,
) map[l4Parent][]l4Listener {
	out := make(map[l4Parent][]l4Listener)
	seen := make(map[l4Parent]struct{})
	lookup := store.NewParentLookup(storer)
	for _, r := range routes {
		for _, pr := range l4RouteParentRefs(r) {
			parent, ok, err := gatewayapi.ResolveRouteParent(lookup, r.GetNamespace(), pr, true)
			if err != nil || !ok || parent.Attachment != gatewayapi.ParentAttachmentAccepted {
				continue
			}
			key := l4ParentOf(parent)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}

			gwc, err := storer.GetGatewayClass(string(parent.Gateway.Spec.GatewayClassName))
			if err != nil || !gatewayapi.GatewayClassControlledBy(gwc, mgrconsts.GetControllerName()) {
				continue
			}

			var ls []l4Listener
			for _, l := range parent.Listeners {
				if l.Protocol != protocol {
					continue
				}
				ls = append(ls, l4Listener{
					listener: l,
					parent:   key,
					statuses: parent.ListenerStatuses,
				})
			}
			if len(ls) > 0 {
				out[key] = ls
			}
		}
	}
	return out
}

// l4RouteListenerAttachments expands a route's ParentRefs against the supplied
// per-Gateway listener index and returns the listener tuples the route
// actually attaches to, applying the same attachment predicates
// getSupportedGatewayForRoute uses (AllowedRoutes Kind/Namespace, listener
// SupportedKinds, listener Programmed) so that the arbitration candidate pool
// matches what the status layer would accept.
func l4RouteListenerAttachments[T L4Route](
	route T,
	logger logr.Logger,
	storer store.Storer,
	listenersByParent map[l4Parent][]l4Listener,
) []l4ListenerKey {
	getNamespace := func(name string) (*corev1.Namespace, error) {
		return storer.GetNamespace(name)
	}
	var out []l4ListenerKey
	for _, pr := range l4RouteParentRefs(route) {
		kind, ok := gatewayapipkg.ParentRefKind(pr)
		if !ok {
			continue
		}
		namespace := route.GetNamespace()
		if pr.Namespace != nil {
			namespace = string(*pr.Namespace)
		}
		key := l4Parent{kind: kind, nn: types.NamespacedName{Namespace: namespace, Name: string(pr.Name)}}
		listeners, ok := listenersByParent[key]
		if !ok {
			continue
		}
		for _, l := range listeners {
			if pr.SectionName != nil && string(*pr.SectionName) != string(l.listener.Name) {
				continue
			}
			if pr.Port != nil && *pr.Port != l.listener.Port {
				continue
			}
			if !gatewayapi.ListenerAcceptsRouteKind(l.listener, route) {
				continue
			}
			if ok, err := gatewayapi.ListenerAllowsNamespace(l.listener, route, key.nn.Namespace, pr.Namespace, getNamespace); err != nil {
				logger.V(1).Info(
					"skipping L4 arbitration candidate: failed to evaluate listener AllowedRoutes namespaces",
					"parent", key.nn, "listener", l.listener.Name,
					"route", route.GetNamespace()+"/"+route.GetName(), "err", err.Error(),
				)
				continue
			} else if !ok {
				continue
			}
			if err := gatewayapi.ListenerSupportsRouteInStatus(route, l.listener.Name, l.statuses); err != nil {
				continue
			}
			if err := gatewayapi.ListenerProgrammed(l.listener.Name, l.statuses); err != nil {
				continue
			}
			out = append(out, l4ListenerKey{
				parent:       key,
				listenerName: string(l.listener.Name),
				port:         l.listener.Port,
			})
		}
	}
	return out
}
