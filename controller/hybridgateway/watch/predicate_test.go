package watch

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
)

func programmedKongTarget() *configurationv1alpha1.KongTarget {
	return &configurationv1alpha1.KongTarget{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "target",
			Namespace:       "default",
			Generation:      1,
			ResourceVersion: "1",
			Annotations:     map[string]string{"example.com/key": "value"},
		},
		Spec: configurationv1alpha1.KongTargetSpec{
			KongTargetAPISpec: configurationv1alpha1.KongTargetAPISpec{
				Target: "10.0.0.1:80",
				Weight: 100,
			},
		},
		Status: configurationv1alpha1.KongTargetStatus{
			Konnect: &konnectv1alpha2.KonnectEntityStatusWithControlPlaneAndUpstreamRefs{
				KonnectEntityStatus: konnectv1alpha1.KonnectEntityStatus{ID: "konnect-id"},
			},
			Conditions: []metav1.Condition{
				{
					Type:               konnectv1alpha1.KonnectEntityProgrammedConditionType,
					Status:             metav1.ConditionTrue,
					Reason:             konnectv1alpha1.KonnectEntityProgrammedReasonProgrammed,
					ObservedGeneration: 1,
					LastTransitionTime: metav1.NewTime(time.Unix(1000, 0)),
				},
			},
		},
	}
}

// nextVersion returns a copy of target with a new resourceVersion and a later
// Programmed lastTransitionTime, then applies mutate to it.
func nextVersion(
	target *configurationv1alpha1.KongTarget,
	mutate func(*configurationv1alpha1.KongTarget),
) *configurationv1alpha1.KongTarget {
	updated := target.DeepCopy()
	updated.ResourceVersion = "2"
	updated.Status.Conditions[0].LastTransitionTime = metav1.NewTime(time.Unix(2000, 0))
	if mutate != nil {
		mutate(updated)
	}
	return updated
}

func TestIgnoreConditionTimestampOnlyUpdates_Update(t *testing.T) {
	old := programmedKongTarget()

	tests := []struct {
		name     string
		oldObj   client.Object
		newObj   client.Object
		expected bool
	}{
		{
			name:     "only Programmed lastTransitionTime changed is dropped",
			oldObj:   old,
			newObj:   nextVersion(old, nil),
			expected: false,
		},
		{
			name:   "lastTransitionTime and managedFields changed is dropped",
			oldObj: old,
			newObj: nextVersion(old, func(kt *configurationv1alpha1.KongTarget) {
				kt.ManagedFields = []metav1.ManagedFieldsEntry{{Manager: "manager"}}
			}),
			expected: false,
		},
		{
			name:     "informer resync with unchanged resourceVersion is kept",
			oldObj:   old,
			newObj:   old.DeepCopy(),
			expected: true,
		},
		{
			name:   "condition status changed is kept",
			oldObj: old,
			newObj: nextVersion(old, func(kt *configurationv1alpha1.KongTarget) {
				kt.Status.Conditions[0].Status = metav1.ConditionFalse
			}),
			expected: true,
		},
		{
			name:   "condition reason changed is kept",
			oldObj: old,
			newObj: nextVersion(old, func(kt *configurationv1alpha1.KongTarget) {
				kt.Status.Conditions[0].Reason = "Other"
			}),
			expected: true,
		},
		{
			name:   "condition observedGeneration changed is kept",
			oldObj: old,
			newObj: nextVersion(old, func(kt *configurationv1alpha1.KongTarget) {
				kt.Status.Conditions[0].ObservedGeneration = 2
			}),
			expected: true,
		},
		{
			name:   "condition added is kept",
			oldObj: old,
			newObj: nextVersion(old, func(kt *configurationv1alpha1.KongTarget) {
				kt.Status.Conditions = append(kt.Status.Conditions, metav1.Condition{
					Type:   "Other",
					Status: metav1.ConditionTrue,
					Reason: "Other",
				})
			}),
			expected: true,
		},
		{
			name:   "generation changed is kept",
			oldObj: old,
			newObj: nextVersion(old, func(kt *configurationv1alpha1.KongTarget) {
				kt.Generation = 2
			}),
			expected: true,
		},
		{
			name:   "spec changed is kept",
			oldObj: old,
			newObj: nextVersion(old, func(kt *configurationv1alpha1.KongTarget) {
				kt.Spec.Weight = 0
			}),
			expected: true,
		},
		{
			name:   "Konnect ID changed is kept",
			oldObj: old,
			newObj: nextVersion(old, func(kt *configurationv1alpha1.KongTarget) {
				kt.Status.Konnect.ID = "other-konnect-id"
			}),
			expected: true,
		},
		{
			name:   "annotation changed is kept",
			oldObj: old,
			newObj: nextVersion(old, func(kt *configurationv1alpha1.KongTarget) {
				kt.Annotations["example.com/key"] = "other"
			}),
			expected: true,
		},
		{
			name:   "deletion timestamp set is kept",
			oldObj: old,
			newObj: nextVersion(old, func(kt *configurationv1alpha1.KongTarget) {
				kt.DeletionTimestamp = new(metav1.NewTime(time.Unix(3000, 0)))
			}),
			expected: true,
		},
		{
			name: "object without conditions is kept",
			oldObj: &discoveryv1.EndpointSlice{
				ObjectMeta: metav1.ObjectMeta{Name: "slice", Namespace: "default", ResourceVersion: "1"},
			},
			newObj: &discoveryv1.EndpointSlice{
				ObjectMeta: metav1.ObjectMeta{Name: "slice", Namespace: "default", ResourceVersion: "2"},
			},
			expected: true,
		},
		{
			name:     "nil old object is kept",
			oldObj:   nil,
			newObj:   old,
			expected: true,
		},
	}

	p := IgnoreConditionTimestampOnlyUpdates()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, p.Update(event.UpdateEvent{ObjectOld: tt.oldObj, ObjectNew: tt.newObj}))
		})
	}
}

func TestIgnoreConditionTimestampOnlyUpdates_OtherEvents(t *testing.T) {
	p := IgnoreConditionTimestampOnlyUpdates()
	obj := programmedKongTarget()

	assert.True(t, p.Create(event.CreateEvent{Object: obj}))
	assert.True(t, p.Delete(event.DeleteEvent{Object: obj}))
	assert.True(t, p.Generic(event.GenericEvent{Object: obj}))
}

func TestIgnoreConditionTimestampOnlyUpdates_DoesNotMutateEventObjects(t *testing.T) {
	old := programmedKongTarget()
	updated := nextVersion(old, nil)
	wantOld := old.DeepCopy()
	wantUpdated := updated.DeepCopy()

	IgnoreConditionTimestampOnlyUpdates().Update(event.UpdateEvent{ObjectOld: old, ObjectNew: updated})

	assert.Equal(t, wantOld, old)
	assert.Equal(t, wantUpdated, updated)
}
