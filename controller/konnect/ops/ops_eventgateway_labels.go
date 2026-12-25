package ops

import (
	"fmt"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
)

// eventGatewayMaxLabels is the most labels Konnect takes on an Event Gateway
// entity, those the operator adds included (see WithKubernetesMetadataLabels).
const eventGatewayMaxLabels = 50

// labeledObject is an object whose spec sets the labels of its Konnect
// entity.
type labeledObject interface {
	ObjectWithMetadata
	GetKonnectLabels() map[string]string
}

// The kinds sent through sendChecked: checkLabelCount would let one that
// isn't a labeledObject through unchecked.
var (
	_ labeledObject = (*konnectv1alpha1.KonnectEventGateway)(nil)
	_ labeledObject = (*configurationv1alpha1.EventGatewayBackendCluster)(nil)
	_ labeledObject = (*configurationv1alpha1.EventGatewayListener)(nil)
	_ labeledObject = (*configurationv1alpha1.EventGatewayListenerPolicy)(nil)
	_ labeledObject = (*configurationv1alpha1.EventGatewaySchemaRegistry)(nil)
	_ labeledObject = (*configurationv1alpha1.EventGatewayStaticKey)(nil)
	_ labeledObject = (*configurationv1alpha1.EventGatewayTLSTrustBundle)(nil)
	_ labeledObject = (*configurationv1alpha1.EventGatewayVirtualCluster)(nil)
	_ labeledObject = (*configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy)(nil)
	_ labeledObject = (*configurationv1alpha1.EventGatewayVirtualClusterPolicy)(nil)
	_ labeledObject = (*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy)(nil)
)

// checkLabelCount returns why the object can't be sent when its labels and
// those the operator adds are more than Konnect takes. A label of the spec
// with the key of one the operator adds is replaced by it, and counts once.
func checkLabelCount(obj any) error {
	labeled, ok := obj.(labeledObject)
	if !ok {
		return nil
	}
	sent := len(WithKubernetesMetadataLabels(labeled, labeled.GetKonnectLabels()))
	if sent <= eventGatewayMaxLabels {
		return nil
	}
	added := len(kubernetesMetadataLabels(labeled))
	return EventGatewayNotSentError{Message: fmt.Sprintf(
		"it has %d labels, with the %d the operator adds, and Konnect takes %d at most: remove %d of its other labels",
		sent, added, eventGatewayMaxLabels, sent-eventGatewayMaxLabels,
	)}
}
