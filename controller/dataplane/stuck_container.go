package dataplane

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kong/kong-operator/v2/controller/pkg/log"
)

// notReadyRecheckInterval is how soon a DataPlane whose Deployment isn't ready is
// reconciled again. The controller doesn't watch Pods, and a container that gets stuck
// doesn't change the Deployment status: this is how the status keeps up with the pods.
const notReadyRecheckInterval = 30 * time.Second

// stuckContainer describes the first container of the Deployment's pods that the kubelet
// can't start, as "pod <pod>: container <container>: <reason>: <message>". A container is
// stuck when it waits for any reason other than ContainerCreating or PodInitializing. The
// newest pod comes first, and init containers before the others.
//
// It returns "" when no container is stuck. The description is best effort: when the pods
// can't be read, it logs the error and returns "" as well.
func stuckContainer(ctx context.Context, logger logr.Logger, podReader client.Reader, deployment *appsv1.Deployment) string {
	// The operator builds the selector from labels only. Without labels, the List below
	// would return every pod in the namespace.
	if deployment.Spec.Selector == nil || len(deployment.Spec.Selector.MatchLabels) == 0 {
		return ""
	}
	var pods corev1.PodList
	if err := podReader.List(ctx, &pods,
		client.InNamespace(deployment.Namespace),
		client.MatchingLabels(deployment.Spec.Selector.MatchLabels),
	); err != nil {
		log.Error(logger, err, "failed listing the pods of a Deployment that isn't ready",
			"deployment", client.ObjectKeyFromObject(deployment))
		return ""
	}

	// Newest first: during a rollout, the new pods are the ones worth explaining.
	slices.SortFunc(pods.Items, func(a, b corev1.Pod) int {
		return cmp.Or(
			b.CreationTimestamp.Compare(a.CreationTimestamp.Time),
			cmp.Compare(a.Name, b.Name),
		)
	})
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp != nil {
			continue
		}
		for _, status := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
			waiting := status.State.Waiting
			if waiting == nil || waiting.Reason == "ContainerCreating" || waiting.Reason == "PodInitializing" {
				continue
			}
			description := fmt.Sprintf("pod %s: container %s: %s", pod.Name, status.Name, waiting.Reason)
			if waiting.Message != "" {
				description += ": " + waiting.Message
			}
			return description
		}
	}
	return ""
}
