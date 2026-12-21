package marketplace

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func init() {
	// Keep the retry loop fast in tests.
	detectAttempts = 2
	detectRetryDelay = time.Millisecond
}

func TestDetectGCP(t *testing.T) {
	newNode := func(providerID string) *corev1.Node {
		return &corev1.Node{
			Name: "node-1",
			Spec: corev1.NodeSpec{ProviderID: providerID},
		}
	}

	testCases := []struct {
		name          string
		nodes         []*corev1.Node
		expectedState State
	}{
		{
			name:          "GKE node detected via gce providerID",
			nodes:         []*corev1.Node{newNode("gce://my-project/us-central1-a/node-1")},
			expectedState: StateGKE,
		},
		{
			name:          "AWS node not detected",
			nodes:         []*corev1.Node{newNode("aws:///eu-west-1a/i-1234")},
			expectedState: StateNotGKE,
		},
		{
			name:          "no nodes not detected",
			expectedState: StateNotGKE,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			objects := make([]runtime.Object, 0, len(tc.nodes))
			for _, node := range tc.nodes {
				objects = append(objects, node)
			}
			fakeClient := fake.NewSimpleClientset(objects...)

			labeler := DetectGCP(context.Background(), fakeClient, logr.Discard())
			require.Equal(t, tc.expectedState, labeler.State())
		})
	}
}

func TestDetectGCPAPIErrorReturnsUnknown(t *testing.T) {
	fakeClient := fake.NewSimpleClientset()
	fakeClient.PrependReactor("list", "nodes", func(_ clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("fake error")
	})
	labeler := DetectGCP(context.Background(), fakeClient, logr.Discard())
	require.Equal(t, StateUnknown, labeler.State())
	require.False(t, labeler.Enabled())
}

func TestSetLabelOnUnstructuredPodTemplate(t *testing.T) {
	newUnstructured := func(labels map[string]any) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetAPIVersion("apps/v1")
		u.SetKind("Deployment")
		u.SetName("dp")
		u.SetNamespace("ns")
		if labels != nil {
			require.NoError(t, unstructured.SetNestedMap(u.Object, labels, "spec", "template", "metadata", "labels"))
		}
		return u
	}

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

	t.Run("GKE sets the software value", func(t *testing.T) {
		u := newUnstructured(nil)
		require.NoError(t, SetLabelOnUnstructuredPodTemplate(
			context.Background(), nil, client.ObjectKey{}, u, NewLabeler(true), false))
		v, _, err := unstructured.NestedString(u.Object, "spec", "template", "metadata", "labels", LabelKey)
		require.NoError(t, err)
		require.Equal(t, ValueKongSoftware, v)
	})

	t.Run("GKE with Konnect sets the hybrid value", func(t *testing.T) {
		u := newUnstructured(nil)
		require.NoError(t, SetLabelOnUnstructuredPodTemplate(
			context.Background(), nil, client.ObjectKey{}, u, NewLabeler(true), true))
		v, _, err := unstructured.NestedString(u.Object, "spec", "template", "metadata", "labels", LabelKey)
		require.NoError(t, err)
		require.Equal(t, ValueKonnectHybrid, v)
	})

	t.Run("unknown preserves the label from the existing Deployment", func(t *testing.T) {
		u := newUnstructured(nil)
		cl := fakectrlruntimeclient.NewClientBuilder().WithRuntimeObjects(newDeployment(map[string]string{LabelKey: ValueKongSoftware})).Build()
		require.NoError(t, SetLabelOnUnstructuredPodTemplate(
			context.Background(), cl, client.ObjectKey{Name: "dp", Namespace: "ns"}, u, Labeler{}, false))
		v, _, err := unstructured.NestedString(u.Object, "spec", "template", "metadata", "labels", LabelKey)
		require.NoError(t, err)
		require.Equal(t, ValueKongSoftware, v)
	})

	t.Run("unknown without an existing Deployment sets nothing and does not fail", func(t *testing.T) {
		u := newUnstructured(nil)
		cl := fakectrlruntimeclient.NewClientBuilder().Build()
		require.NoError(t, SetLabelOnUnstructuredPodTemplate(
			context.Background(), cl, client.ObjectKey{Name: "dp", Namespace: "ns"}, u, Labeler{}, false))
		_, found, err := unstructured.NestedString(u.Object, "spec", "template", "metadata", "labels", LabelKey)
		require.NoError(t, err)
		require.False(t, found)
	})

	t.Run("not GKE sets nothing", func(t *testing.T) {
		u := newUnstructured(nil)
		require.NoError(t, SetLabelOnUnstructuredPodTemplate(
			context.Background(), nil, client.ObjectKey{}, u, NewLabeler(false), false))
		_, found, err := unstructured.NestedString(u.Object, "spec", "template", "metadata", "labels", LabelKey)
		require.NoError(t, err)
		require.False(t, found)
	})
}
