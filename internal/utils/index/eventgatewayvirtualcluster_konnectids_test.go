package index

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
)

func TestEventGatewayVirtualClusterKonnectIDs(t *testing.T) {
	extract := map[string]client.IndexerFunc{}
	for _, opt := range OptionsForEventGatewayVirtualClusterKonnectIDs() {
		extract[opt.Field] = opt.ExtractValueFn
	}
	byID := func(field string) client.IndexerFunc { return extract[field] }

	bc := &configurationv1alpha1.EventGatewayBackendCluster{}
	assert.Nil(t, byID(IndexFieldEventGatewayBackendClusterOnKonnectID)(bc))
	bc.SetKonnectID("backend-cluster-id")
	assert.Equal(t, []string{"backend-cluster-id"}, byID(IndexFieldEventGatewayBackendClusterOnKonnectID)(bc))

	vc := &configurationv1alpha1.EventGatewayVirtualCluster{}
	assert.Nil(t, byID(IndexFieldEventGatewayVirtualClusterOnKonnectID)(vc))
	assert.Nil(t, byID(IndexFieldEventGatewayVirtualClusterOnKonnectBackendClusterID)(vc))
	vc.SetKonnectID("virtual-cluster-id")
	vc.SetEventGatewayBackendClusterID("backend-cluster-id")
	assert.Equal(t, []string{"virtual-cluster-id"}, byID(IndexFieldEventGatewayVirtualClusterOnKonnectID)(vc))
	assert.Equal(t, []string{"backend-cluster-id"}, byID(IndexFieldEventGatewayVirtualClusterOnKonnectBackendClusterID)(vc))
	assert.Nil(t, byID(IndexFieldEventGatewayVirtualClusterOnKonnectBackendClusterID)(bc))

	p := &configurationv1alpha1.EventGatewayVirtualClusterPolicy{}
	assert.Nil(t, byID(IndexFieldEventGatewayVirtualClusterPolicyOnKonnectVirtualClusterID)(p))
	p.SetVirtualClusterID("virtual-cluster-id")
	assert.Equal(t, []string{"virtual-cluster-id"}, byID(IndexFieldEventGatewayVirtualClusterPolicyOnKonnectVirtualClusterID)(p))
	assert.Nil(t, byID(IndexFieldEventGatewayVirtualClusterPolicyOnKonnectVirtualClusterID)(vc))
}
