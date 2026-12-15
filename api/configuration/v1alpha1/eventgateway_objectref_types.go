package v1alpha1

import (
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
)

// EventGatewayObjectRefType is the type of the reference held by an
// EventGatewayObjectRef.
//
// +kubebuilder:validation:Enum=namespacedRef
type EventGatewayObjectRefType string

const (
	// EventGatewayObjectRefTypeNamespacedRef references an entity by its
	// namespaced name.
	EventGatewayObjectRefTypeNamespacedRef EventGatewayObjectRefType = "namespacedRef"
)

// EventGatewayObjectRef is the reference to the parent Event Gateway entity
// (an EventGatewayListener, EventGatewayVirtualCluster or
// EventGatewayBackendCluster) of an Event Gateway configuration entity.
// The parent is referenced by its namespaced name only.
//
// +kong:channels=kong-operator
type EventGatewayObjectRef struct {
	// Type is the type of the reference. Only namespacedRef is supported.
	//
	// +optional
	// +kubebuilder:default=namespacedRef
	Type EventGatewayObjectRefType `json:"type,omitempty"`

	// NamespacedRef references the parent entity by namespaced name. When
	// Namespace is unset, the namespace of the referencing entity is used.
	//
	// +required
	NamespacedRef *commonv1alpha1.NamespacedRef `json:"namespacedRef,omitempty"`
}

// ToObjectRef converts the EventGatewayObjectRef to a commonv1alpha1.ObjectRef.
// An unset Type converts to namespacedRef, its default. Any other Type is
// carried over as is: an object stored while the field still accepted a
// konnectID reference keeps that type, so it is still refused as an
// unsupported reference type rather than read as a namespaced reference.
func (r EventGatewayObjectRef) ToObjectRef() commonv1alpha1.ObjectRef {
	refType := commonv1alpha1.ObjectRefType(r.Type)
	if refType == "" {
		refType = commonv1alpha1.ObjectRefTypeNamespacedRef
	}
	return commonv1alpha1.ObjectRef{
		Type:          refType,
		NamespacedRef: r.NamespacedRef,
	}
}

// EventGatewayObjectRefFromObjectRef converts a commonv1alpha1.ObjectRef to an
// EventGatewayObjectRef. The type and the namespaced reference are carried
// over: a konnectID reference has no EventGatewayObjectRef representation and
// yields an EventGatewayObjectRef of that type with a nil NamespacedRef, which
// the CRD schema refuses.
func EventGatewayObjectRefFromObjectRef(ref commonv1alpha1.ObjectRef) EventGatewayObjectRef {
	return EventGatewayObjectRef{
		Type:          EventGatewayObjectRefType(ref.Type),
		NamespacedRef: ref.NamespacedRef,
	}
}
