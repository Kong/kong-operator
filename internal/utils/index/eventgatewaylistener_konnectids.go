package index

import (
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
)

const (
	// IndexFieldEventGatewayListenerOnKonnectGatewayID is the index field for
	// EventGatewayListener -> the Konnect ID of its gateway.
	IndexFieldEventGatewayListenerOnKonnectGatewayID = "eventGatewayListenerOnKonnectGatewayID"
)

// OptionsForEventGatewayListenerKonnectIDs returns the index options of the
// listeners by the Konnect ID of their gateway, as their status records it:
// the listeners of a Konnect gateway are found whichever way they reference
// it.
func OptionsForEventGatewayListenerKonnectIDs() []Option {
	return []Option{
		{
			Object:         &configurationv1alpha1.EventGatewayListener{},
			Field:          IndexFieldEventGatewayListenerOnKonnectGatewayID,
			ExtractValueFn: eventGatewayListenerOnKonnectGatewayID,
		},
	}
}

func eventGatewayListenerOnKonnectGatewayID(object client.Object) []string {
	l, ok := object.(*configurationv1alpha1.EventGatewayListener)
	if !ok || l.GetGatewayID() == "" {
		return nil
	}
	return []string{l.GetGatewayID()}
}
