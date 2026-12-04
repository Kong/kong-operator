package gatewayapi

import (
	"cmp"
	"slices"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	k8stypes "k8s.io/apimachinery/pkg/types"

	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// ListenerSetParentNN returns the namespaced name of the Gateway that the
// ListenerSet's parentRef points to. The group defaults to
// gateway.networking.k8s.io, the kind to Gateway and the namespace to the
// ListenerSet's own namespace. It returns false when the parentRef does not
// point to a Gateway.
func ListenerSetParentNN(ls *gwtypes.ListenerSet) (k8stypes.NamespacedName, bool) {
	ref := ls.Spec.ParentRef
	if ref.Group != nil && *ref.Group != gwtypes.V1Group {
		return k8stypes.NamespacedName{}, false
	}
	if ref.Kind != nil && *ref.Kind != "" && *ref.Kind != gwtypes.KindGateway {
		return k8stypes.NamespacedName{}, false
	}
	namespace := ls.Namespace
	if ref.Namespace != nil {
		namespace = string(*ref.Namespace)
	}
	return k8stypes.NamespacedName{Namespace: namespace, Name: string(ref.Name)}, true
}

// ListenerSetAllowedByGateway reports whether the Gateway's allowedListeners
// permit the ListenerSet to attach. setNamespaceLabels are the labels of the
// ListenerSet's namespace, used by the Selector mode. A missing
// allowedListeners, namespaces or from field, and the None mode, allow no
// ListenerSets. A malformed selector allows no ListenerSets either.
func ListenerSetAllowedByGateway(gw *gwtypes.Gateway, ls *gwtypes.ListenerSet, setNamespaceLabels map[string]string) bool {
	allowed := gw.Spec.AllowedListeners
	if allowed == nil || allowed.Namespaces == nil || allowed.Namespaces.From == nil {
		return false
	}
	switch *allowed.Namespaces.From {
	case gwtypes.NamespacesFromAll:
		return true
	case gwtypes.NamespacesFromSame:
		return gw.Namespace == ls.Namespace
	case gwtypes.NamespacesFromSelector:
		selector, err := metav1.LabelSelectorAsSelector(allowed.Namespaces.Selector)
		if err != nil {
			return false
		}
		return selector.Matches(labels.Set(setNamespaceLabels))
	default:
		return false
	}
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

// SortListenerSets sorts ListenerSets in Gateway API listener precedence order:
// the oldest creationTimestamp first, then alphabetically by
// "{namespace}/{name}".
func SortListenerSets(sets []*gwtypes.ListenerSet) {
	slices.SortStableFunc(sets, func(a, b *gwtypes.ListenerSet) int {
		if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
			if a.CreationTimestamp.Before(&b.CreationTimestamp) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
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

// ParentRefKind returns the kind of the route parentRef, with the group
// defaulted to gateway.networking.k8s.io when it is missing and the kind to
// Gateway when it is missing or empty. An empty group is the core group, so it
// is not a Gateway parent. It returns false unless the parentRef points to a
// Gateway or a ListenerSet in the gateway.networking.k8s.io group.
func ParentRefKind(ref gwtypes.ParentReference) (gwtypes.Kind, bool) {
	group := gwtypes.V1Group
	if ref.Group != nil {
		group = *ref.Group
	}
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
