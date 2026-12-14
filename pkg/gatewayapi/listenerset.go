package gatewayapi

import (
	"cmp"
	"fmt"
	"slices"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	k8stypes "k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// listenerSetPrecedence orders two ListenerSets by Gateway API listener
// precedence: oldest creationTimestamp first, then namespace, then name.
func listenerSetPrecedence(a, b gatewayv1.ListenerSet) int {
	return cmp.Or(
		a.CreationTimestamp.Compare(b.CreationTimestamp.Time),
		cmp.Compare(a.Namespace, b.Namespace),
		cmp.Compare(a.Name, b.Name),
	)
}

// SortListenerSetsByPrecedence returns a sorted copy of the ListenerSets in the order
// that Gateway API uses for listener precedence: oldest creationTimestamp first, then
// namespace, then name. The input slice is not modified.
func SortListenerSetsByPrecedence(sets []gatewayv1.ListenerSet) []gatewayv1.ListenerSet {
	sorted := slices.Clone(sets)
	slices.SortStableFunc(sorted, listenerSetPrecedence)
	return sorted
}

// SortListenerSets sorts the ListenerSets in place, in the same order as
// SortListenerSetsByPrecedence.
func SortListenerSets(sets []*gatewayv1.ListenerSet) {
	slices.SortStableFunc(sets, func(a, b *gatewayv1.ListenerSet) int {
		return listenerSetPrecedence(*a, *b)
	})
}

// ListenerSetParentNN returns the namespaced name of the Gateway that the
// ListenerSet's parentRef points to. The group defaults to
// gateway.networking.k8s.io, the kind to Gateway and the namespace to the
// ListenerSet's own namespace. It returns false when the parentRef does not
// point to a Gateway: an explicit empty group is the core API group, which the
// Gateway API neither defaults nor treats as a Gateway.
func ListenerSetParentNN(ls *gwtypes.ListenerSet) (k8stypes.NamespacedName, bool) {
	nn, ok := ListenerSetParentGatewayNN(ls)
	if !ok {
		return k8stypes.NamespacedName{}, false
	}
	if ref := ls.Spec.ParentRef; ref.Group != nil && *ref.Group != gwtypes.V1Group {
		return k8stypes.NamespacedName{}, false
	}
	return nn, true
}

// ListenerSetParentGatewayNN returns the namespaced name the ListenerSet's
// parentRef names, whatever its group, so that a reference ListenerSetParentNN
// refuses can still be reported against the Gateway it names. It returns false
// when the kind is not Gateway.
func ListenerSetParentGatewayNN(ls *gwtypes.ListenerSet) (k8stypes.NamespacedName, bool) {
	ref := ls.Spec.ParentRef
	if ref.Kind != nil && *ref.Kind != "" && *ref.Kind != gwtypes.KindGateway {
		return k8stypes.NamespacedName{}, false
	}
	namespace := ls.Namespace
	if ref.Namespace != nil {
		namespace = string(*ref.Namespace)
	}
	return k8stypes.NamespacedName{Namespace: namespace, Name: string(ref.Name)}, true
}

// ListenerSetTargetsGateway returns true when the parentRef of the ListenerSet points to
// the Gateway. The group of the parentRef defaults to gateway.networking.k8s.io, its kind
// to Gateway and its namespace to the namespace of the ListenerSet. An explicit empty
// group is the core API group, so it does not point to a Gateway.
func ListenerSetTargetsGateway(ls *gatewayv1.ListenerSet, gw *gatewayv1.Gateway) bool {
	ref := ls.Spec.ParentRef
	group := gatewayv1.Group(gatewayv1.GroupName)
	if ref.Group != nil {
		group = *ref.Group
	}
	kind := gatewayv1.Kind("Gateway")
	if ref.Kind != nil {
		kind = *ref.Kind
	}
	namespace := ls.Namespace
	if ref.Namespace != nil {
		namespace = string(*ref.Namespace)
	}
	return group == gatewayv1.GroupName &&
		kind == "Gateway" &&
		string(ref.Name) == gw.Name &&
		namespace == gw.Namespace
}

// ListenerSetNamespacesFrom returns spec.allowedListeners.namespaces.from of the Gateway.
// It defaults to None, which allows no ListenerSet.
func ListenerSetNamespacesFrom(gw *gatewayv1.Gateway) gatewayv1.FromNamespaces {
	allowed := gw.Spec.AllowedListeners
	if allowed == nil || allowed.Namespaces == nil || allowed.Namespaces.From == nil {
		return gatewayv1.NamespacesFromNone
	}
	return *allowed.Namespaces.From
}

// ListenerSetNamespaceAllowed returns true when spec.allowedListeners of the Gateway allows
// ListenerSets from the namespace:
//   - None: no namespace;
//   - Same: the namespace of the Gateway;
//   - All: every namespace;
//   - Selector: the namespaces whose labels (nsLabels) match the selector. A missing selector
//     matches no namespace, and a malformed selector returns an error.
//
// nsLabels is only read for Selector.
func ListenerSetNamespaceAllowed(gw *gatewayv1.Gateway, namespace string, nsLabels map[string]string) (bool, error) {
	switch ListenerSetNamespacesFrom(gw) {
	case gatewayv1.NamespacesFromSame:
		return namespace == gw.Namespace, nil
	case gatewayv1.NamespacesFromAll:
		return true, nil
	case gatewayv1.NamespacesFromSelector:
		selector, err := metav1.LabelSelectorAsSelector(gw.Spec.AllowedListeners.Namespaces.Selector)
		if err != nil {
			return false, fmt.Errorf("invalid allowedListeners namespace selector of Gateway %s/%s: %w", gw.Namespace, gw.Name, err)
		}
		return selector.Matches(labels.Set(nsLabels)), nil
	default:
		return false, nil
	}
}

// ListenerSetAllowedByGateway reports whether the Gateway's allowedListeners
// permit the ListenerSet to attach. setNamespaceLabels are the labels of the
// ListenerSet's namespace, used by the Selector mode. A malformed selector
// allows no ListenerSets either.
func ListenerSetAllowedByGateway(gw *gwtypes.Gateway, ls *gwtypes.ListenerSet, setNamespaceLabels map[string]string) bool {
	allowed, err := ListenerSetNamespaceAllowed(gw, ls.Namespace, setNamespaceLabels)
	return err == nil && allowed
}

// ListenerSetAcceptance returns the status of the ListenerSet's Accepted
// condition. It returns Unknown when the condition is missing or was observed
// for an older generation of the ListenerSet.
func ListenerSetAcceptance(ls *gwtypes.ListenerSet) metav1.ConditionStatus {
	cond := meta.FindStatusCondition(ls.Status.Conditions, string(gwtypes.ListenerSetConditionAccepted))
	if cond == nil || cond.ObservedGeneration != ls.Generation {
		return metav1.ConditionUnknown
	}
	return cond.Status
}

// ListenerSetListeners returns the ListenerSet's listener entries converted to
// Gateway listeners.
func ListenerSetListeners(ls *gwtypes.ListenerSet) []gwtypes.Listener {
	if ls.Spec.Listeners == nil {
		return nil
	}
	listeners := make([]gwtypes.Listener, 0, len(ls.Spec.Listeners))
	for _, entry := range ls.Spec.Listeners {
		listeners = append(listeners, gwtypes.Listener(entry))
	}
	return listeners
}

// ListenerSetListenerStatuses returns the ListenerSet's listener entry
// statuses converted to Gateway listener statuses.
func ListenerSetListenerStatuses(ls *gwtypes.ListenerSet) []gwtypes.ListenerStatus {
	if ls.Status.Listeners == nil {
		return nil
	}
	statuses := make([]gwtypes.ListenerStatus, 0, len(ls.Status.Listeners))
	for _, status := range ls.Status.Listeners {
		statuses = append(statuses, gwtypes.ListenerStatus(status))
	}
	return statuses
}

// ParentRefGroup returns the group of a route parentRef, defaulting a missing
// or empty group to gateway.networking.k8s.io. Every reader of a route parentRef
// group goes through here so that a route is never accepted by one component
// and ignored by another.
func ParentRefGroup(ref gwtypes.ParentReference) gwtypes.Group {
	if ref.Group == nil || *ref.Group == "" {
		return gwtypes.V1Group
	}
	return *ref.Group
}

// ParentRefKind returns the kind of the route parentRef, with the group
// defaulted to gateway.networking.k8s.io when it is missing or empty and the
// kind to Gateway when it is missing or empty. It returns false unless the
// parentRef points to a Gateway or a ListenerSet in the gateway.networking.k8s.io
// group.
func ParentRefKind(ref gwtypes.ParentReference) (gwtypes.Kind, bool) {
	group := ParentRefGroup(ref)
	kind := gwtypes.KindGateway
	if ref.Kind != nil && *ref.Kind != "" {
		kind = *ref.Kind
	}
	if group != gwtypes.V1Group {
		return kind, false
	}
	return kind, kind == gwtypes.KindGateway || kind == gwtypes.KindListenerSet
}

// ParentRefSelects reports whether the route parentRef selects the object of
// the given kind, namespace and name. routeNamespace is the namespace of the
// route that declares the parentRef; it is the default for the parentRef's
// namespace. The parentRef's sectionName and port are not considered.
func ParentRefSelects(routeNamespace string, ref gwtypes.ParentReference, kind gwtypes.Kind, namespace, name string) bool {
	refKind, ok := ParentRefKind(ref)
	if !ok || refKind != kind {
		return false
	}
	refNamespace := routeNamespace
	if ref.Namespace != nil {
		refNamespace = string(*ref.Namespace)
	}
	return refNamespace == namespace && string(ref.Name) == name
}
