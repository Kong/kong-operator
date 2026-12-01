package gatewayapi

import (
	"cmp"
	"fmt"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// SortListenerSetsByPrecedence returns a sorted copy of the ListenerSets in the order
// that Gateway API uses for listener precedence: oldest creationTimestamp first, then
// namespace, then name. The input slice is not modified.
func SortListenerSetsByPrecedence(sets []gatewayv1.ListenerSet) []gatewayv1.ListenerSet {
	sorted := slices.Clone(sets)
	slices.SortStableFunc(sorted, func(a, b gatewayv1.ListenerSet) int {
		return cmp.Or(
			a.CreationTimestamp.Compare(b.CreationTimestamp.Time),
			cmp.Compare(a.Namespace, b.Namespace),
			cmp.Compare(a.Name, b.Name),
		)
	})
	return sorted
}

// ListenerSetTargetsGateway returns true when the parentRef of the ListenerSet points to
// the Gateway. The group of the parentRef defaults to gateway.networking.k8s.io, its kind
// to Gateway and its namespace to the namespace of the ListenerSet.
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
