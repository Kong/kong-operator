package hybridgateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
	discoveryv1 "k8s.io/api/discovery/v1"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/hybridgateway/watch"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

func TestIsOwnedKind(t *testing.T) {
	owned := watch.Owns(&gwtypes.HTTPRoute{})

	assert.True(t, isOwnedKind(&configurationv1alpha1.KongTarget{}, owned))
	assert.True(t, isOwnedKind(&configurationv1alpha1.KongService{}, owned))
	assert.False(t, isOwnedKind(&discoveryv1.EndpointSlice{}, owned))
	assert.False(t, isOwnedKind(&configurationv1alpha1.KongTarget{}, nil))
}

func TestEndpointSliceEventPriorityIsBelowDeletionPriority(t *testing.T) {
	assert.Positive(t, watch.EndpointSliceEventPriority)
	assert.Less(t, watch.EndpointSliceEventPriority, deletionRequeuePriority)
}
