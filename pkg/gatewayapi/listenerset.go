package gatewayapi

import (
	"cmp"
	"slices"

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
