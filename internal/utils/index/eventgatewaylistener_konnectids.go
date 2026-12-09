package index

import (
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
)

const (
	// IndexFieldEventGatewayListenerOnKonnectGatewayID is the index field for
	// EventGatewayListener -> the Konnect ID of its gateway.
	IndexFieldEventGatewayListenerOnKonnectGatewayID = "eventGatewayListenerOnKonnectGatewayID"
	// IndexFieldEventGatewayListenerPolicyOnKonnectListenerID is the index field
	// for EventGatewayListenerPolicy -> the Konnect ID of its listener.
	IndexFieldEventGatewayListenerPolicyOnKonnectListenerID = "eventGatewayListenerPolicyOnKonnectListenerID"
)

// OptionsForEventGatewayListenerKonnectIDs returns the index options of the
// listeners by the Konnect ID of their gateway, and of the listener policies
// by the Konnect ID of their listener, as their status records them: the
// listeners of a Konnect gateway, or the policies of a Konnect listener, are
// found whichever way they reference it.
func OptionsForEventGatewayListenerKonnectIDs() []Option {
	return []Option{
		{
			Object:         &configurationv1alpha1.EventGatewayListener{},
			Field:          IndexFieldEventGatewayListenerOnKonnectGatewayID,
			ExtractValueFn: eventGatewayListenerOnKonnectGatewayID,
		},
		{
			Object:         &configurationv1alpha1.EventGatewayListenerPolicy{},
			Field:          IndexFieldEventGatewayListenerPolicyOnKonnectListenerID,
			ExtractValueFn: eventGatewayListenerPolicyOnKonnectListenerID,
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

func eventGatewayListenerPolicyOnKonnectListenerID(object client.Object) []string {
	p, ok := object.(*configurationv1alpha1.EventGatewayListenerPolicy)
	if !ok || p.GetEventGatewayListenerID() == "" {
		return nil
	}
	return []string{p.GetEventGatewayListenerID()}
}
