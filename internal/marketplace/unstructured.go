package marketplace

import (
	"context"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// SetLabelOnUnstructuredPodTemplate sets the goog-partner-solution label on
// the pod template of the desired Deployment expressed as unstructured, the
// same way ApplyToDeploymentTemplate does for typed Deployments: on GKE the
// listing value is set, when detection is unknown a label previously set on
// the existing Deployment (fetched with the given reader) is carried over, and
// when the cluster is not GKE nothing is set.
func SetLabelOnUnstructuredPodTemplate(
	ctx context.Context,
	reader client.Reader,
	key client.ObjectKey,
	desired *unstructured.Unstructured,
	l Labeler,
	konnectConnected bool,
) error {
	switch l.State() {
	case StateGKE:
		return setUnstructuredPodTemplateLabel(desired, l.Value(konnectConnected))
	case StateUnknown:
		existing := &appsv1.Deployment{}
		// Best effort: without the existing Deployment there is nothing to
		// preserve, and the apply must not fail because of the label.
		if err := reader.Get(ctx, key, existing); err == nil {
			if v, ok := existing.Spec.Template.Labels[LabelKey]; ok {
				return setUnstructuredPodTemplateLabel(desired, v)
			}
		}
	case StateNotGKE:
	}
	return nil
}

func setUnstructuredPodTemplateLabel(desired *unstructured.Unstructured, value string) error {
	if err := unstructured.SetNestedField(desired.Object, value,
		"spec", "template", "metadata", "labels", LabelKey); err != nil {
		return err
	}
	return nil
}
