package index

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
)

func TestEventGatewayListenerKonnectIDs(t *testing.T) {
	extract := map[string]client.IndexerFunc{}
	for _, opt := range OptionsForEventGatewayListenerKonnectIDs() {
		extract[opt.Field] = opt.ExtractValueFn
	}
	byGateway := extract[IndexFieldEventGatewayListenerOnKonnectGatewayID]
	byListener := extract[IndexFieldEventGatewayListenerPolicyOnKonnectListenerID]

	l := &configurationv1alpha1.EventGatewayListener{}
	assert.Nil(t, byGateway(l))
	l.SetGatewayID("gateway-id")
	assert.Equal(t, []string{"gateway-id"}, byGateway(l))
	assert.Nil(t, byGateway(&configurationv1alpha1.EventGatewayListenerPolicy{}))

	p := &configurationv1alpha1.EventGatewayListenerPolicy{}
	assert.Nil(t, byListener(p))
	p.SetEventGatewayListenerID("listener-id")
	assert.Equal(t, []string{"listener-id"}, byListener(p))
	assert.Nil(t, byListener(&configurationv1alpha1.EventGatewayListener{}))
}
