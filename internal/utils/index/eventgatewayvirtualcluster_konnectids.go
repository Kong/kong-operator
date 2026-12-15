package index

import (
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
)

const (
	// IndexFieldEventGatewayBackendClusterOnKonnectID is the index field for
	// EventGatewayBackendCluster -> its Konnect ID.
	IndexFieldEventGatewayBackendClusterOnKonnectID = "eventGatewayBackendClusterOnKonnectID"
	// IndexFieldEventGatewayVirtualClusterOnKonnectID is the index field for
	// EventGatewayVirtualCluster -> its Konnect ID.
	IndexFieldEventGatewayVirtualClusterOnKonnectID = "eventGatewayVirtualClusterOnKonnectID"
	// IndexFieldEventGatewayVirtualClusterOnKonnectBackendClusterID is the
	// index field for EventGatewayVirtualCluster -> the Konnect ID of its
	// backend cluster.
	IndexFieldEventGatewayVirtualClusterOnKonnectBackendClusterID = "eventGatewayVirtualClusterOnKonnectBackendClusterID"
	// IndexFieldEventGatewayVirtualClusterPolicyOnKonnectVirtualClusterID is
	// the index field for EventGatewayVirtualClusterPolicy -> the Konnect ID of
	// its virtual cluster.
	IndexFieldEventGatewayVirtualClusterPolicyOnKonnectVirtualClusterID = "eventGatewayVirtualClusterPolicyOnKonnectVirtualClusterID"
)

// OptionsForEventGatewayVirtualClusterKonnectIDs returns the index options of
// the backend clusters and the virtual clusters by their Konnect ID, of the
// virtual clusters by the Konnect ID of their backend cluster, and of the
// virtual cluster policies by the Konnect ID of their virtual cluster, as
// their status records them: an object and the one it references are found
// from each other whichever way it references it.
func OptionsForEventGatewayVirtualClusterKonnectIDs() []Option {
	return []Option{
		{
			Object:         &configurationv1alpha1.EventGatewayBackendCluster{},
			Field:          IndexFieldEventGatewayBackendClusterOnKonnectID,
			ExtractValueFn: konnectIDOf,
		},
		{
			Object:         &configurationv1alpha1.EventGatewayVirtualCluster{},
			Field:          IndexFieldEventGatewayVirtualClusterOnKonnectID,
			ExtractValueFn: konnectIDOf,
		},
		{
			Object:         &configurationv1alpha1.EventGatewayVirtualCluster{},
			Field:          IndexFieldEventGatewayVirtualClusterOnKonnectBackendClusterID,
			ExtractValueFn: eventGatewayVirtualClusterOnKonnectBackendClusterID,
		},
		{
			Object:         &configurationv1alpha1.EventGatewayVirtualClusterPolicy{},
			Field:          IndexFieldEventGatewayVirtualClusterPolicyOnKonnectVirtualClusterID,
			ExtractValueFn: eventGatewayVirtualClusterPolicyOnKonnectVirtualClusterID,
		},
	}
}

func konnectIDOf(object client.Object) []string {
	withID, ok := object.(interface{ GetKonnectID() string })
	if !ok || withID.GetKonnectID() == "" {
		return nil
	}
	return []string{withID.GetKonnectID()}
}

func eventGatewayVirtualClusterOnKonnectBackendClusterID(object client.Object) []string {
	vc, ok := object.(*configurationv1alpha1.EventGatewayVirtualCluster)
	if !ok || vc.GetEventGatewayBackendClusterID() == "" {
		return nil
	}
	return []string{vc.GetEventGatewayBackendClusterID()}
}

func eventGatewayVirtualClusterPolicyOnKonnectVirtualClusterID(object client.Object) []string {
	p, ok := object.(*configurationv1alpha1.EventGatewayVirtualClusterPolicy)
	if !ok || p.GetVirtualClusterID() == "" {
		return nil
	}
	return []string{p.GetVirtualClusterID()}
}
