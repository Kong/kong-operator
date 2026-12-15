package watch

import (
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// IgnoreConditionTimestampOnlyUpdates returns a predicate that drops update events
// in which only the lastTransitionTime of conditions changed.
//
// The Konnect controllers refresh Programmed.lastTransitionTime on each successful
// sync. Without this predicate, each sync period enqueues every route that owns
// the synced entities, and EndpointSlice events wait behind that backlog.
// Route reconciles do not read lastTransitionTime, so these events carry no change.
func IgnoreConditionTimestampOnlyUpdates() predicate.Funcs {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			return !isConditionTimestampOnlyUpdate(e.ObjectOld, e.ObjectNew)
		},
	}
}

// isConditionTimestampOnlyUpdate reports whether oldObj and newObj differ only in
// resourceVersion, managedFields, and the lastTransitionTime of their conditions.
func isConditionTimestampOnlyUpdate(oldObj, newObj client.Object) bool {
	if oldObj == nil || newObj == nil {
		return false
	}
	// An unchanged resourceVersion is an informer resync. Keep it as before.
	if oldObj.GetResourceVersion() == newObj.GetResourceVersion() {
		return false
	}

	oldCopy, ok := normalizeForTimestampComparison(oldObj)
	if !ok {
		return false
	}
	newCopy, ok := normalizeForTimestampComparison(newObj)
	if !ok {
		return false
	}
	return equality.Semantic.DeepEqual(oldCopy, newCopy)
}

func normalizeForTimestampComparison(obj client.Object) (client.Object, bool) {
	cp, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return nil, false
	}
	ca, ok := cp.(k8sutils.ConditionsAware)
	if !ok {
		return nil, false
	}
	cp.SetResourceVersion("")
	cp.SetManagedFields(nil)
	conditions := ca.GetConditions()
	for i := range conditions {
		conditions[i].LastTransitionTime = metav1.Time{}
	}
	ca.SetConditions(conditions)
	return cp, true
}
