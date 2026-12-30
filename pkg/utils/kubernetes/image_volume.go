package kubernetes

import (
	"context"
	"fmt"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ImageVolumesSupported reports whether the API server keeps image volumes in the pod template of a
// Deployment. With the ImageVolume feature gate off, the default from Kubernetes 1.31 to 1.34, it drops
// them and their mounts without an error. The version alone can't tell: the gate can be on from 1.31
// and off in 1.35.
//
// It creates a Deployment with an image volume of the given image in the namespace, as a dry run: nothing
// is stored and nothing is pulled. The client needs permission to create Deployments there. It doesn't
// check the container runtime of the nodes, which needs image volume support too.
//
// An error means the check itself failed, for example because a webhook rejected the dry run: callers
// must not read it as support for image volumes.
func ImageVolumesSupported(ctx context.Context, c client.Client, namespace, image string) (bool, error) {
	const name = "image-volume-check"
	labels := map[string]string{"app": name}
	deployment := &appsv1.Deployment{
		GenerateName: name + "-",
		Namespace:    namespace,
		Spec: appsv1.DeploymentSpec{
			Replicas: new(int32(0)),
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:  name,
						Image: image,
						VolumeMounts: []corev1.VolumeMount{{
							Name:      name,
							MountPath: "/" + name,
							ReadOnly:  true,
						}},
					}},
					Volumes: []corev1.Volume{{
						Name:  name,
						Image: &corev1.ImageVolumeSource{Reference: image},
					}},
				},
			},
		},
	}
	// A dry run stores nothing, so there is no write for later reads to wait for. With read-your-own-writes
	// consistency on, the client would otherwise fail on the empty resource version of the answer.
	if err := c.Create(ctx, deployment, client.DryRunAll, client.DisableReadYourWritesConsistency); err != nil {
		return false, fmt.Errorf("failed to create a Deployment with an image volume as a dry run: %w", err)
	}
	return slices.ContainsFunc(deployment.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
		return v.Name == name && v.Image != nil
	}), nil
}
