package marketplace

import (
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
)

func TestLabeler(t *testing.T) {
	testCases := []struct {
		name             string
		labeler          Labeler
		konnectConnected bool
		expectedState    State
		expectedValue    string
	}{
		{
			name:          "GKE without Konnect connectivity returns software value",
			labeler:       NewLabeler(true),
			expectedState: StateGKE,
			expectedValue: ValueKongSoftware,
		},
		{
			name:             "GKE with Konnect connectivity returns hybrid value",
			labeler:          NewLabeler(true),
			konnectConnected: true,
			expectedState:    StateGKE,
			expectedValue:    ValueKonnectHybrid,
		},
		{
			name:          "not GKE returns empty value",
			labeler:       NewLabeler(false),
			expectedState: StateNotGKE,
			expectedValue: "",
		},
		{
			name:          "unknown returns empty value",
			labeler:       Labeler{},
			expectedState: StateUnknown,
			expectedValue: "",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expectedState, tc.labeler.State())
			require.Equal(t, tc.expectedState == StateGKE, tc.labeler.Enabled())
			require.Equal(t, tc.expectedValue, tc.labeler.Value(tc.konnectConnected))
		})
	}
}

func TestApplyToDeploymentTemplate(t *testing.T) {
	newDeployment := func(labels map[string]string) *appsv1.Deployment {
		return &appsv1.Deployment{
			Name: "dp", Namespace: "ns",
			Spec: appsv1.DeploymentSpec{
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: labels},
				},
			},
		}
	}

	testCases := []struct {
		name             string
		labeler          Labeler
		konnectConnected bool
		desiredLabels    map[string]string
		existingLabels   map[string]string
		expectedLabels   map[string]string
	}{
		{
			name:             "GKE sets hybrid value",
			labeler:          NewLabeler(true),
			konnectConnected: true,
			expectedLabels:   map[string]string{LabelKey: ValueKonnectHybrid},
		},
		{
			name:           "GKE sets software value and preserves other labels",
			labeler:        NewLabeler(true),
			desiredLabels:  map[string]string{"app.kubernetes.io/name": "proxy"},
			expectedLabels: map[string]string{"app.kubernetes.io/name": "proxy", LabelKey: ValueKongSoftware},
		},
		{
			name:           "GKE overwrites user-provided value",
			labeler:        NewLabeler(true),
			desiredLabels:  map[string]string{LabelKey: "user-value"},
			expectedLabels: map[string]string{LabelKey: ValueKongSoftware},
		},
		{
			name:           "not GKE leaves the template untouched",
			labeler:        NewLabeler(false),
			desiredLabels:  map[string]string{LabelKey: "user-value", "app.kubernetes.io/name": "proxy"},
			expectedLabels: map[string]string{LabelKey: "user-value", "app.kubernetes.io/name": "proxy"},
		},
		{
			name:           "unknown preserves a previously set label",
			labeler:        Labeler{},
			existingLabels: map[string]string{LabelKey: ValueKongSoftware},
			expectedLabels: map[string]string{LabelKey: ValueKongSoftware},
		},
		{
			name:           "unknown preserves the label alongside other labels",
			labeler:        Labeler{},
			desiredLabels:  map[string]string{"app.kubernetes.io/name": "proxy"},
			existingLabels: map[string]string{LabelKey: ValueKonnectHybrid, "app.kubernetes.io/name": "proxy"},
			expectedLabels: map[string]string{"app.kubernetes.io/name": "proxy", LabelKey: ValueKonnectHybrid},
		},
		{
			name:           "unknown without an existing Deployment sets nothing",
			labeler:        Labeler{},
			expectedLabels: nil,
		},
		{
			name:           "unknown with an unlabeled existing Deployment sets nothing",
			labeler:        Labeler{},
			existingLabels: map[string]string{"app.kubernetes.io/name": "proxy"},
			expectedLabels: nil,
		},
		{
			name:           "unknown ignores a user-provided value",
			labeler:        Labeler{},
			desiredLabels:  map[string]string{LabelKey: "user-value"},
			expectedLabels: map[string]string{LabelKey: "user-value"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			desired := newDeployment(tc.desiredLabels)
			var existing *appsv1.Deployment
			if tc.existingLabels != nil {
				existing = newDeployment(tc.existingLabels)
			}

			ApplyToDeploymentTemplate(desired, existing, tc.labeler, tc.konnectConnected)

			require.Equal(t, tc.expectedLabels, desired.Spec.Template.Labels)
		})
	}
}

func TestApplyToDeploymentTemplateNilDesired(t *testing.T) {
	ApplyToDeploymentTemplate(nil, nil, NewLabeler(true), false)
}

func TestHasKonnectExtensionRef(t *testing.T) {
	testCases := []struct {
		name     string
		refs     []commonv1alpha1.ExtensionRef
		expected bool
	}{
		{
			name:     "empty",
			expected: false,
		},
		{
			name: "konnect extension ref",
			refs: []commonv1alpha1.ExtensionRef{
				{Group: "konnect.konghq.com", Kind: "KonnectExtension"},
			},
			expected: true,
		},
		{
			name: "other extension ref",
			refs: []commonv1alpha1.ExtensionRef{
				{Group: "gateway-operator.konghq.com", Kind: "DataPlaneMetricsExtension"},
			},
			expected: false,
		},
		{
			name: "konnect extension ref among others",
			refs: []commonv1alpha1.ExtensionRef{
				{Group: "gateway-operator.konghq.com", Kind: "DataPlaneMetricsExtension"},
				{Group: "konnect.konghq.com", Kind: "KonnectExtension"},
			},
			expected: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, HasKonnectExtensionRef(tc.refs))
		})
	}
}
