package index

import (
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
)

const (
	// IndexFieldEventGatewayBackendClusterOnKonnectGatewayID is the index field for
	// EventGatewayBackendCluster -> the Konnect ID of its gateway.
	IndexFieldEventGatewayBackendClusterOnKonnectGatewayID = "eventGatewayBackendClusterOnKonnectGatewayID"
	// IndexFieldEventGatewayTLSTrustBundleOnKonnectGatewayID is the index field for
	// EventGatewayTLSTrustBundle -> the Konnect ID of its gateway.
	IndexFieldEventGatewayTLSTrustBundleOnKonnectGatewayID = "eventGatewayTLSTrustBundleOnKonnectGatewayID"
	// IndexFieldEventGatewayStaticKeyOnKonnectGatewayID is the index field for
	// EventGatewayStaticKey -> the Konnect ID of its gateway.
	IndexFieldEventGatewayStaticKeyOnKonnectGatewayID = "eventGatewayStaticKeyOnKonnectGatewayID"
	// IndexFieldEventGatewaySchemaRegistryOnKonnectGatewayID is the index field for
	// EventGatewaySchemaRegistry -> the Konnect ID of its gateway.
	IndexFieldEventGatewaySchemaRegistryOnKonnectGatewayID = "eventGatewaySchemaRegistryOnKonnectGatewayID"
	// IndexFieldEventGatewayVirtualClusterOnKonnectGatewayID is the index field
	// for EventGatewayVirtualCluster -> the Konnect ID of its gateway.
	IndexFieldEventGatewayVirtualClusterOnKonnectGatewayID = "eventGatewayVirtualClusterOnKonnectGatewayID"
	// IndexFieldEventGatewayVirtualClusterPolicyOnKonnectGatewayID is the index
	// field for EventGatewayVirtualClusterPolicy -> the Konnect ID of its
	// gateway.
	IndexFieldEventGatewayVirtualClusterPolicyOnKonnectGatewayID = "eventGatewayVirtualClusterPolicyOnKonnectGatewayID"
	// IndexFieldEventGatewayVirtualClusterProducePolicyOnKonnectGatewayID is
	// the index field for EventGatewayVirtualClusterProducePolicy -> the
	// Konnect ID of its gateway.
	IndexFieldEventGatewayVirtualClusterProducePolicyOnKonnectGatewayID = "eventGatewayVirtualClusterProducePolicyOnKonnectGatewayID"
	// IndexFieldEventGatewayVirtualClusterConsumePolicyOnKonnectGatewayID is
	// the index field for EventGatewayVirtualClusterConsumePolicy -> the
	// Konnect ID of its gateway.
	IndexFieldEventGatewayVirtualClusterConsumePolicyOnKonnectGatewayID = "eventGatewayVirtualClusterConsumePolicyOnKonnectGatewayID"
	// IndexFieldEventGatewayListenerPolicyOnKonnectGatewayID is the index field
	// for EventGatewayListenerPolicy -> the Konnect ID of its gateway.
	IndexFieldEventGatewayListenerPolicyOnKonnectGatewayID = "eventGatewayListenerPolicyOnKonnectGatewayID"
)

// OptionsForEventGatewayKonnectGatewayIDs returns the index options of the
// entities of a gateway by the Konnect ID of their gateway, as their status
// records it: Konnect wants the name of an entity unique among those of its
// kind of its gateway, the DNS label of a virtual cluster among those of its
// gateway, and the name of a policy among every policy of its gateway,
// whatever their kind. The listeners have theirs (see
// OptionsForEventGatewayListenerKonnectIDs).
func OptionsForEventGatewayKonnectGatewayIDs() []Option {
	return []Option{
		{
			Object:         &configurationv1alpha1.EventGatewayBackendCluster{},
			Field:          IndexFieldEventGatewayBackendClusterOnKonnectGatewayID,
			ExtractValueFn: konnectGatewayID[*configurationv1alpha1.EventGatewayBackendCluster],
		},
		{
			Object:         &configurationv1alpha1.EventGatewayTLSTrustBundle{},
			Field:          IndexFieldEventGatewayTLSTrustBundleOnKonnectGatewayID,
			ExtractValueFn: konnectGatewayID[*configurationv1alpha1.EventGatewayTLSTrustBundle],
		},
		{
			Object:         &configurationv1alpha1.EventGatewayStaticKey{},
			Field:          IndexFieldEventGatewayStaticKeyOnKonnectGatewayID,
			ExtractValueFn: konnectGatewayID[*configurationv1alpha1.EventGatewayStaticKey],
		},
		{
			Object:         &configurationv1alpha1.EventGatewaySchemaRegistry{},
			Field:          IndexFieldEventGatewaySchemaRegistryOnKonnectGatewayID,
			ExtractValueFn: konnectGatewayID[*configurationv1alpha1.EventGatewaySchemaRegistry],
		},
		{
			Object:         &configurationv1alpha1.EventGatewayVirtualCluster{},
			Field:          IndexFieldEventGatewayVirtualClusterOnKonnectGatewayID,
			ExtractValueFn: konnectGatewayID[*configurationv1alpha1.EventGatewayVirtualCluster],
		},
		{
			Object:         &configurationv1alpha1.EventGatewayVirtualClusterPolicy{},
			Field:          IndexFieldEventGatewayVirtualClusterPolicyOnKonnectGatewayID,
			ExtractValueFn: konnectGatewayID[*configurationv1alpha1.EventGatewayVirtualClusterPolicy],
		},
		{
			Object:         &configurationv1alpha1.EventGatewayVirtualClusterProducePolicy{},
			Field:          IndexFieldEventGatewayVirtualClusterProducePolicyOnKonnectGatewayID,
			ExtractValueFn: konnectGatewayID[*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy],
		},
		{
			Object:         &configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy{},
			Field:          IndexFieldEventGatewayVirtualClusterConsumePolicyOnKonnectGatewayID,
			ExtractValueFn: konnectGatewayID[*configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy],
		},
		{
			Object:         &configurationv1alpha1.EventGatewayListenerPolicy{},
			Field:          IndexFieldEventGatewayListenerPolicyOnKonnectGatewayID,
			ExtractValueFn: konnectGatewayID[*configurationv1alpha1.EventGatewayListenerPolicy],
		},
	}
}

// konnectGatewayID returns the Konnect ID of the gateway of the object, as its
// status records it.
func konnectGatewayID[T interface {
	client.Object
	GetGatewayID() string
}](object client.Object) []string {
	obj, ok := object.(T)
	if !ok || obj.GetGatewayID() == "" {
		return nil
	}
	return []string{obj.GetGatewayID()}
}
