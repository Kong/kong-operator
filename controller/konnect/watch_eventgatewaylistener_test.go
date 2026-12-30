package konnect

import (
	"cmp"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/konnect/ops"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
)

func TestEnqueueOtherEventGatewayListeners(t *testing.T) {
	listener := func(name, gateway string) *configurationv1alpha1.EventGatewayListener {
		l := &configurationv1alpha1.EventGatewayListener{}
		require.NoError(t, yaml.UnmarshalStrict([]byte(`
metadata: {name: `+name+`, namespace: default, uid: uid-`+name+`}
spec:
  parentRef: {group: konnect.konghq.com, kind: KonnectEventGateway, name: `+gateway+`}
  apiSpec: {name: `+name+`, addresses: ["0.0.0.0"], ports: [19092]}
`), l))
		return l
	}
	a, b, other := listener("a", "gw"), listener("b", "gw"), listener("c", "other-gw")
	// d references its gateway by Konnect ID, the one a was created in.
	a.SetGatewayID("gateway-id")
	d := &configurationv1alpha1.EventGatewayListener{}
	d.Name, d.Namespace, d.UID = "d", "default", types.UID("uid-d")
	d.Spec.GatewayRef = commonv1alpha1.ObjectRef{Type: commonv1alpha1.ObjectRefTypeKonnectID, KonnectID: new("gateway-id")}
	d.SetGatewayID("gateway-id")
	builder := newFakeClientBuilder(scheme.Get()).WithObjects(a, b, other, d)
	for _, opt := range slices.Concat(index.OptionsForEventGatewayListener(), index.OptionsForEventGatewayListenerKonnectIDs()) {
		builder = builder.WithIndex(opt.Object, opt.Field, opt.ExtractValueFn)
	}
	cl := builder.Build()

	got := enqueueOtherEventGatewayListeners(cl)(t.Context(), a)
	slices.SortFunc(got, compareRequests)
	assert.Equal(t, []reconcile.Request{
		{Namespace: "default", Name: "b"},
		{Namespace: "default", Name: "d"},
	}, got)
}

func TestEnqueueOtherEventGatewayListenerPolicies(t *testing.T) {
	policy := func(name, listener string) *configurationv1alpha1.EventGatewayListenerPolicy {
		p := &configurationv1alpha1.EventGatewayListenerPolicy{}
		require.NoError(t, yaml.UnmarshalStrict([]byte(`
metadata: {name: `+name+`, namespace: default, uid: uid-`+name+`}
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: `+listener+`}}
  apiSpec:
    type: forwardToVirtualCluster
    forwardToVirtualCluster:
      name: `+name+`
      config: {type: portMapping, portMapping: {advertisedHost: localhost, destination: {name: vc}}}
`), p))
		return p
	}
	a, b, other := policy("a", "l"), policy("b", "l"), policy("c", "l2")
	builder := newFakeClientBuilder(scheme.Get()).WithObjects(a, b, other)
	for _, opt := range slices.Concat(index.OptionsForEventGatewayListenerPolicy(), index.OptionsForEventGatewayListenerKonnectIDs()) {
		builder = builder.WithIndex(opt.Object, opt.Field, opt.ExtractValueFn)
	}
	cl := builder.Build()

	assert.Equal(t, []reconcile.Request{{Namespace: "default", Name: "b"}},
		enqueueOtherEventGatewayListenerPolicies(cl)(t.Context(), a))
}

func compareRequests(x, y reconcile.Request) int {
	return cmp.Or(cmp.Compare(x.Namespace, y.Namespace), cmp.Compare(x.Name, y.Name))
}

// TestNotSentRetriedAtSync checks a listener or a listener policy that can't
// be created is checked again at each sync, should a change of the other
// listeners or policies be missed.
func TestNotSentRetriedAtSync(t *testing.T) {
	r := NewKonnectEntityReconciler[configurationv1alpha1.EventGatewayListener](nil, logging.DevelopmentMode, nil,
		WithKonnectEntitySyncPeriod[configurationv1alpha1.EventGatewayListener](42*time.Second))

	res, ok := r.notSent(ops.EventGatewayListenerNotSentError{Message: "clash"})
	require.True(t, ok)
	assert.Equal(t, reconcile.Result{RequeueAfter: 42 * time.Second}, res)

	_, ok = r.notSent(errors.New("konnect is unavailable"))
	assert.False(t, ok)
}
