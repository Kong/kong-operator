package dataplane

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestStuckContainer(t *testing.T) {
	deployment := &appsv1.Deployment{
		Name:      "dp",
		Namespace: testNamespace,
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "dp"}},
		},
	}
	now := time.Now()
	pod := func(name string, age time.Duration, initStatuses, statuses []corev1.ContainerStatus) *corev1.Pod {
		return &corev1.Pod{
			Name:              name,
			Namespace:         testNamespace,
			Labels:            map[string]string{"app": "dp"},
			CreationTimestamp: metav1.NewTime(now.Add(-age)),
			Status: corev1.PodStatus{
				InitContainerStatuses: initStatuses,
				ContainerStatuses:     statuses,
			},
		}
	}
	waiting := func(container, reason, message string) []corev1.ContainerStatus {
		return []corev1.ContainerStatus{{
			Name:  container,
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: message}},
		}}
	}
	pullFailure := waiting("proxy", "ImagePullBackOff", `Back-off pulling image "ghcr.io/acme/auth:1.2": ErrImagePull: 401 Unauthorized`)

	terminating := pod("dp-old", time.Minute, nil, pullFailure)
	terminating.DeletionTimestamp = new(metav1.NewTime(now))
	terminating.Finalizers = []string{"test"}

	otherWorkload := pod("other", time.Minute, nil, pullFailure)
	otherWorkload.Labels = map[string]string{"app": "other"}

	testCases := []struct {
		name     string
		pods     []client.Object
		expected string
	}{
		{
			name: "no pods",
		},
		{
			name: "starting containers aren't stuck",
			pods: []client.Object{
				pod("dp-a", time.Minute, waiting("init", "PodInitializing", ""), waiting("proxy", "ContainerCreating", "")),
			},
		},
		{
			name: "a stuck container is reported verbatim",
			pods: []client.Object{
				pod("dp-a", time.Minute, nil, pullFailure),
			},
			expected: `pod dp-a: container proxy: ImagePullBackOff: Back-off pulling image "ghcr.io/acme/auth:1.2": ErrImagePull: 401 Unauthorized`,
		},
		{
			name: "a reason without a message",
			pods: []client.Object{
				pod("dp-a", time.Minute, nil, waiting("proxy", "CrashLoopBackOff", "")),
			},
			expected: "pod dp-a: container proxy: CrashLoopBackOff",
		},
		{
			name: "init containers come first",
			pods: []client.Object{
				pod("dp-a", time.Minute, waiting("setup", "CreateContainerConfigError", `secret "missing" not found`), pullFailure),
			},
			expected: `pod dp-a: container setup: CreateContainerConfigError: secret "missing" not found`,
		},
		{
			name: "the newest pod comes first",
			pods: []client.Object{
				pod("dp-old", time.Hour, nil, waiting("proxy", "CrashLoopBackOff", "back-off 5m0s")),
				pod("dp-new", time.Minute, nil, pullFailure),
			},
			expected: `pod dp-new: container proxy: ImagePullBackOff: Back-off pulling image "ghcr.io/acme/auth:1.2": ErrImagePull: 401 Unauthorized`,
		},
		{
			name: "terminating pods and other workloads are skipped",
			pods: []client.Object{terminating, otherWorkload},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, stuckContainer(t.Context(), logr.Discard(), testClient(tc.pods...), deployment))
		})
	}

	t.Run("a Deployment without a selector doesn't match every pod", func(t *testing.T) {
		noSelector := deployment.DeepCopy()
		noSelector.Spec.Selector = nil
		cl := testClient(pod("dp-a", time.Minute, nil, pullFailure))
		assert.Empty(t, stuckContainer(t.Context(), logr.Discard(), cl, noSelector))
	})

	t.Run("pods that can't be read add nothing", func(t *testing.T) {
		assert.Empty(t, stuckContainer(t.Context(), logr.Discard(), failingReader{}, deployment))
	})
}

// failingReader fails every read.
type failingReader struct {
	client.Reader
}

func (failingReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errors.New("the API server is down")
}
