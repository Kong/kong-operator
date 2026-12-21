package marketplace

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
)

// State is the outcome of the GKE detection.
type State int

const (
	// StateUnknown means detection failed: the operator must neither add nor
	// remove the label, as the cluster may still be GKE.
	StateUnknown State = iota
	// StateGKE means the cluster is GKE and the label must be applied.
	StateGKE
	// StateNotGKE means the cluster is not GKE and no label is applied.
	StateNotGKE
)

// Labeler decides whether and with which value the Google Cloud Marketplace
// consumption tracking label should be applied to pods managed by the operator.
type Labeler struct {
	state State
}

// NewLabeler returns a Labeler for a cluster whose provider has been detected.
func NewLabeler(onGKE bool) Labeler {
	if onGKE {
		return Labeler{state: StateGKE}
	}
	return Labeler{state: StateNotGKE}
}

// State returns the detection outcome.
func (l Labeler) State() State {
	return l.state
}

// Enabled reports whether the operator runs on GKE, where the
// goog-partner-solution label must be applied.
func (l Labeler) Enabled() bool {
	return l.state == StateGKE
}

// Value returns the label value for the given workload. It returns an empty
// string when the Labeler is not enabled, in which case no label should be set.
func (l Labeler) Value(konnectConnected bool) string {
	if !l.Enabled() {
		return ""
	}
	if konnectConnected {
		return ValueKonnectHybrid
	}
	return ValueKongSoftware
}

// ApplyToDeploymentTemplate sets the goog-partner-solution label on the pod
// template of the desired Deployment.
//
// On GKE the listing value is set, overwriting any user-provided value: the
// label is required by Google Cloud Marketplace and must not be droppable.
// When detection is unknown (e.g. it failed at startup), a label previously
// set on the existing Deployment is carried over, so that a detection failure
// never causes the label to be removed from running workloads. When the
// cluster is confirmed not to be GKE, nothing is set.
func ApplyToDeploymentTemplate(desired, existing *appsv1.Deployment, l Labeler, konnectConnected bool) {
	if desired == nil {
		return
	}
	switch l.State() {
	case StateGKE:
		setPodTemplateLabel(&desired.Spec.Template, l.Value(konnectConnected))
	case StateUnknown:
		if existing != nil {
			if v, ok := existing.Spec.Template.Labels[LabelKey]; ok {
				setPodTemplateLabel(&desired.Spec.Template, v)
			}
		}
	case StateNotGKE:
	}
}

func setPodTemplateLabel(pts *corev1.PodTemplateSpec, value string) {
	if pts == nil {
		return
	}
	if pts.Labels == nil {
		pts.Labels = make(map[string]string, 1)
	}
	pts.Labels[LabelKey] = value
}

// HasKonnectExtensionRef reports whether any of the provided extension
// references points to a KonnectExtension.
func HasKonnectExtensionRef(refs []commonv1alpha1.ExtensionRef) bool {
	for _, ref := range refs {
		if ref.Group == konnectv1alpha1.GroupName && ref.Kind == konnectv1alpha2.KonnectExtensionKind {
			return true
		}
	}
	return false
}
