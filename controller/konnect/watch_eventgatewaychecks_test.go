package konnect

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
)

// TestEnqueueOfGateway checks a policy that changed or went has the policies
// of its gateway checked again, of the kind listed, but itself and those
// Konnect holds as they are.
func TestEnqueueOfGateway(t *testing.T) {
	produce := func(name, gatewayID string) *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy {
		p := &configurationv1alpha1.EventGatewayVirtualClusterProducePolicy{}
		require.NoError(t, yaml.UnmarshalStrict([]byte(`
metadata: {name: `+name+`, namespace: default, uid: uid-`+name+`, generation: 2}
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: vc}}
  apiSpec: {type: modifyHeaders, modifyHeaders: {name: headers, config: {actions: [{op: remove, remove: {key: x}}]}}}
`), p))
		p.SetGatewayID(gatewayID)
		return p
	}
	programmed := func(p *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy, generation int64) *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy {
		p.SetConditions([]metav1.Condition{{
			Type: konnectv1alpha1.KonnectEntityProgrammedConditionType, Status: metav1.ConditionTrue,
			Reason: konnectv1alpha1.KonnectEntityProgrammedReasonProgrammed, ObservedGeneration: generation,
		}})
		return p
	}
	changed := produce("changed", "gw-id")
	waiting := produce("waiting", "gw-id")
	edited := programmed(produce("edited", "gw-id"), 1)
	held := programmed(produce("held", "gw-id"), 2)
	elsewhere := produce("elsewhere", "other-gw-id")
	builder := newFakeClientBuilder(scheme.Get()).WithObjects(changed, waiting, edited, held, elsewhere)
	for _, opt := range index.OptionsForEventGatewayKonnectGatewayIDs() {
		builder = builder.WithIndex(opt.Object, opt.Field, opt.ExtractValueFn)
	}
	enqueue := enqueueOfGateway(builder.Build(),
		func() client.ObjectList { return &configurationv1alpha1.EventGatewayVirtualClusterProducePolicyList{} },
		index.IndexFieldEventGatewayVirtualClusterProducePolicyOnKonnectGatewayID)

	got := enqueue(t.Context(), changed)
	slices.SortFunc(got, compareRequests)
	assert.Equal(t, []reconcile.Request{
		{Namespace: "default", Name: "edited"},
		{Namespace: "default", Name: "waiting"},
	}, got)

	// A policy of another kind, of the same gateway.
	listenerPolicy := &configurationv1alpha1.EventGatewayListenerPolicy{}
	listenerPolicy.Name, listenerPolicy.Namespace, listenerPolicy.UID = "forward", "default", "uid-forward"
	listenerPolicy.SetGatewayID("gw-id")
	assert.Len(t, enqueue(t.Context(), listenerPolicy), 3)

	listenerPolicy.SetGatewayID("")
	assert.Empty(t, enqueue(t.Context(), listenerPolicy), "not of a gateway in Konnect yet")
}
