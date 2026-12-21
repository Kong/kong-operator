/*
Copyright 2026 Kong, Inc.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package dataplane

import (
	"context"
	"fmt"
	"os"
	"slices"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/managedfields"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kong/kong-operator/v2/controller/pkg/hpa"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/controller/pkg/op"
	"github.com/kong/kong-operator/v2/controller/pkg/reservedkeys"
	controllerpkgssa "github.com/kong/kong-operator/v2/controller/pkg/ssa"
	"github.com/kong/kong-operator/v2/internal/marketplace"
	"github.com/kong/kong-operator/v2/pkg/consts"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// ensureDeployment reconciles the DataPlane Deployment for the given DataPlane.
func (r *Reconciler[T, Cert]) ensureDeployment(
	ctx context.Context,
	logger logr.Logger,
	dp T,
	cp ResolvedControlPlane,
	certSecretName string,
	adminCertSecretName string,
	certChecksum string,
) error {
	image := ResolveImage(dp, r.Config.Deployment)
	if r.Config.Deployment.IgnoredSettings != nil {
		for _, ignored := range r.Config.Deployment.IgnoredSettings(dp, image) {
			r.EventRecorder.Eventf(dp, nil, corev1.EventTypeWarning, "SettingIgnored", "BuildDeployment", "%s", ignored)
		}
	}
	desired, err := BuildDeployment(logger, r.TypeConverter, dp, cp, image, certSecretName, adminCertSecretName, certChecksum, r.Config.Deployment, r.Config.Certificate.ChecksumAnnotation)
	if err != nil {
		return fmt.Errorf("failed to build Deployment for %s %s/%s: %w",
			r.Config.Kind, dp.GetNamespace(), dp.GetName(), err)
	}

	// Set after the user's Pod template overlay, so that it cannot drop the
	// Google Cloud Marketplace consumption tracking label.
	if err := marketplace.SetLabelOnUnstructuredPodTemplate(ctx, r.Client,
		client.ObjectKey{Namespace: dp.GetNamespace(), Name: dp.GetName()},
		desired, r.Marketplace, cp.IsKonnect); err != nil {
		return fmt.Errorf("failed to set GCP Marketplace label on Deployment for %s %s/%s: %w",
			r.Config.Kind, dp.GetNamespace(), dp.GetName(), err)
	}

	// With horizontal scaling the HPA owns the replica count: keep the current
	// value instead of applying minReplicas, which would revert every scale-up,
	// and once the HPA has scaled the Deployment, do not apply it at all.
	desiredReplicas, err := hpa.DesiredDeploymentReplicas(ctx, r.Client, dp, client.ObjectKeyFromObject(desired))
	if err != nil {
		return fmt.Errorf("failed to resolve Deployment replicas for %s %s/%s: %w",
			r.Config.Kind, dp.GetNamespace(), dp.GetName(), err)
	}
	if desiredReplicas == nil {
		unstructured.RemoveNestedField(desired.Object, "spec", "replicas")
	} else if err := unstructured.SetNestedField(desired.Object, int64(*desiredReplicas), "spec", "replicas"); err != nil {
		return fmt.Errorf("failed to set Deployment replicas for %s %s/%s: %w",
			r.Config.Kind, dp.GetNamespace(), dp.GetName(), err)
	}

	result, err := controllerpkgssa.ApplyIfChanged(ctx, logger, r.Client, r.TypeConverter, desired, controllerpkgssa.FieldManager)
	if err != nil {
		r.EventRecorder.Eventf(dp, nil, corev1.EventTypeWarning, "DeploymentFailed", "ApplyDeployment",
			"Failed to apply Deployment: %v", err)
		return fmt.Errorf("failed to apply Deployment for %s %s/%s: %w",
			r.Config.Kind, dp.GetNamespace(), dp.GetName(), err)
	}
	switch result {
	case op.Created:
		log.Debug(logger, "Deployment created", "name", desired.GetName())
		r.EventRecorder.Eventf(dp, nil, corev1.EventTypeNormal, "DeploymentCreated", "CreateDeployment",
			"Deployment %s created", desired.GetName())
	case op.Updated:
		log.Debug(logger, "Deployment updated", "name", desired.GetName())
		r.EventRecorder.Eventf(dp, nil, corev1.EventTypeNormal, "DeploymentUpdated", "UpdateDeployment",
			"Deployment %s updated", desired.GetName())
	case op.Noop, op.Deleted:
	}
	return nil
}

// rolloutOntoCertificateComplete reports whether the DataPlane Deployment
// finished rolling out the given certificate checksum: every replica runs the
// current Pod template and the template carries the current checksum
// annotation. Pods still terminating run a previous certificate, as far as
// status.terminatingReplicas reports them: without the
// DeploymentReplicaSetTerminatingReplicas feature, a rollout can look complete
// while they drain. A Deployment scaled to zero has no pod left running a
// previous certificate once its pods are gone. A missing Deployment reports
// not-complete; the caller retries on the next reconcile. When no checksum
// annotation is configured the gate reduces to the plain rollout-complete check.
func (r *Reconciler[T, Cert]) rolloutOntoCertificateComplete(
	ctx context.Context,
	dp T,
	certChecksum string,
) (bool, error) {
	deployment := &appsv1.Deployment{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: dp.GetNamespace(), Name: dp.GetName()}, deployment); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if !DeploymentRolledOut(deployment) {
		return false, nil
	}
	if r.Config.Certificate.ChecksumAnnotation == "" {
		return true, nil
	}
	return deployment.Spec.Template.Annotations[r.Config.Certificate.ChecksumAnnotation] == certChecksum, nil
}

// DeploymentRolledOut reports whether no pod of the Deployment runs anything but
// its current Pod template: the rollout completed, or it is scaled to zero, and no
// pod is left terminating, as far as status.terminatingReplicas reports them.
func DeploymentRolledOut(deployment *appsv1.Deployment) bool {
	if terminating := deployment.Status.TerminatingReplicas; terminating != nil && *terminating > 0 {
		return false
	}
	return k8sutils.DeploymentRolloutComplete(deployment) || scaledToZero(deployment)
}

// scaledToZero reports whether the Deployment is scaled to zero, and its
// controller observed it and removed its pods.
func scaledToZero(deployment *appsv1.Deployment) bool {
	status := deployment.Status
	return deployment.Spec.Replicas != nil && *deployment.Spec.Replicas == 0 &&
		status.ObservedGeneration >= deployment.Generation &&
		status.Replicas == 0
}

// ResolveImage determines the DataPlane container image using the following priority:
//  1. User-specified image in the pod template overlay (the DataPlane container)
//  2. The related-image environment variable
//  3. The configured default image
func ResolveImage[T Object](dp T, cfg DeploymentConfig[T]) string {
	if pts := cfg.PodTemplateSpec(dp); pts != nil {
		if c := k8sutils.GetPodContainerByName(&pts.Spec, cfg.ContainerName); c != nil && c.Image != "" {
			return c.Image
		}
	}
	if relatedImage := os.Getenv(cfg.RelatedImageEnvVar); relatedImage != "" {
		return relatedImage
	}
	return cfg.DefaultImage
}

// BuildDeployment constructs the desired DataPlane Deployment as
// *unstructured.Unstructured. If the user has provided a PodTemplateSpec
// overlay, it is merged with the operator base via SMD. The result always has
// spec.strategy removed so that SSA does not claim ownership of it, leaving
// the API server (or admission webhooks) free to apply their own default.
func BuildDeployment[T Object](
	logger logr.Logger,
	tc managedfields.TypeConverter,
	dp T,
	cp ResolvedControlPlane,
	image string,
	certSecretName string,
	adminCertSecretName string,
	certChecksum string,
	cfg DeploymentConfig[T],
	checksumAnnotation string,
) (*unstructured.Unstructured, error) {
	base, err := GenerateBaseDeployment(logger, dp, cp, image, certSecretName, adminCertSecretName, certChecksum, cfg, checksumAnnotation)
	if err != nil {
		return nil, err
	}

	var u *unstructured.Unstructured
	if pts := cfg.PodTemplateSpec(dp); pts == nil {
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(base)
		if err != nil {
			return nil, fmt.Errorf("failed to convert Deployment to unstructured: %w", err)
		}
		u = &unstructured.Unstructured{Object: raw}
	} else {
		// The overlay is trimmed below: work on a copy of the user's.
		pts = pts.DeepCopy()
		// Wrap the user PodTemplateSpec overlay into a Deployment skeleton.
		userDeployment := &appsv1.Deployment{
			APIVersion: "apps/v1",
			Kind:       "Deployment",
			Name:       dp.GetName(),
			Namespace:  dp.GetNamespace(),
			Spec: appsv1.DeploymentSpec{
				Selector: &metav1.LabelSelector{
					MatchLabels: SelectorLabels(dp, cfg.ManagedByLabelValue),
				},
				Template: *pts,
			},
		}

		// The user overlay wins on env conflicts in MergeObjects, so drop the
		// overlay's copies of the env vars the operator actually injected into
		// the base container (names listed in ReassertEnvVars): the operator
		// value must survive the merge. Vars the operator did not inject (e.g.
		// KONG_LICENSE_DATA with no enabled KongLicense or with a Konnect
		// control plane) are left untouched so the user's overlay value is not
		// silently deleted.
		if len(cfg.ReassertEnvVars) > 0 {
			injected := map[string]bool{}
			if bc := k8sutils.GetPodContainerByName(&base.Spec.Template.Spec, cfg.ContainerName); bc != nil {
				for _, e := range bc.Env {
					if slices.Contains(cfg.ReassertEnvVars, e.Name) {
						injected[e.Name] = true
					}
				}
			}
			if c := k8sutils.GetPodContainerByName(&userDeployment.Spec.Template.Spec, cfg.ContainerName); c != nil {
				c.Env = slices.DeleteFunc(c.Env, func(e corev1.EnvVar) bool {
					return injected[e.Name]
				})
			}
		}

		dropReassertedVolumes(&base.Spec.Template.Spec, &userDeployment.Spec.Template.Spec, cfg)

		u, err = controllerpkgssa.MergeObjects(tc, base, userDeployment)
		if err != nil {
			return nil, err
		}

		// The user overlay wins on annotation conflicts, so a user-supplied
		// value for the checksum key would otherwise silently pin the checksum
		// and stop rollouts from being triggered on certificate rotation.
		if certChecksum != "" && checksumAnnotation != "" {
			if err := unstructured.SetNestedField(u.Object, certChecksum,
				"spec", "template", "metadata", "annotations",
				checksumAnnotation); err != nil {
				return nil, fmt.Errorf("failed to re-assert certificate checksum annotation: %w", err)
			}
		}
	}

	// Remove spec.strategy so we don't claim SSA ownership of it.
	// The zero-value DeploymentStrategy{} serializes to "strategy: {}" which
	// diverges from the server-defaulted rolling-update value every reconcile.
	unstructured.RemoveNestedField(u.Object, "spec", "strategy")
	return u, nil
}

// dropReassertedVolumes drops from the overlay the volumes of base listed in
// cfg.ReassertVolumes, the mounts of them, and the mounts at their mount paths
// in the DataPlane container: merged by name, an overlay volume would add its
// source to the operator's, and another volume mounted at the same path would
// make the pod invalid.
func dropReassertedVolumes[T Object](base, overlay *corev1.PodSpec, cfg DeploymentConfig[T]) {
	if len(cfg.ReassertVolumes) == 0 {
		return
	}
	reasserted := map[string]bool{}
	for _, v := range base.Volumes {
		if slices.Contains(cfg.ReassertVolumes, v.Name) {
			reasserted[v.Name] = true
		}
	}
	paths := map[string]bool{}
	if c := k8sutils.GetPodContainerByName(base, cfg.ContainerName); c != nil {
		for _, m := range c.VolumeMounts {
			if reasserted[m.Name] {
				paths[m.MountPath] = true
			}
		}
	}
	overlay.Volumes = slices.DeleteFunc(overlay.Volumes, func(v corev1.Volume) bool { return reasserted[v.Name] })
	if c := k8sutils.GetPodContainerByName(overlay, cfg.ContainerName); c != nil {
		c.VolumeMounts = slices.DeleteFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool {
			return reasserted[m.Name] || paths[m.MountPath]
		})
	}
}

// SelectorLabels returns the labels uniquely identifying the pods of the
// given DataPlane.
func SelectorLabels[T Object](dp T, managedByLabelValue string) map[string]string {
	return map[string]string{
		consts.GatewayOperatorManagedByLabel:          managedByLabelValue,
		consts.GatewayOperatorManagedByNameLabel:      dp.GetName(),
		consts.GatewayOperatorManagedByNamespaceLabel: dp.GetNamespace(),
	}
}

// GenerateBaseDeployment creates the operator-managed DataPlane Deployment
// without user overlays.
func GenerateBaseDeployment[T Object](
	logger logr.Logger,
	dp T,
	cp ResolvedControlPlane,
	image string,
	certSecretName string,
	adminCertSecretName string,
	certChecksum string,
	cfg DeploymentConfig[T],
	checksumAnnotation string,
) (*appsv1.Deployment, error) {
	labels := SelectorLabels(dp, cfg.ManagedByLabelValue)
	labels["app.kubernetes.io/name"] = cfg.ContainerName

	selector := SelectorLabels(dp, cfg.ManagedByLabelValue)

	container, volumes, err := cfg.BuildContainer(dp, cp, image, certSecretName, adminCertSecretName)
	if err != nil {
		return nil, err
	}

	// No cert Secret was provisioned: omit the volume too, a Pod can't mount
	// a volume that doesn't exist.
	if certSecretName != "" {
		volumes = append(
			volumes,
			corev1.Volume{
				Name: KonnectCertVolumeName,
				Secret: &corev1.SecretVolumeSource{
					SecretName: certSecretName,
				},
			})
	}
	// Likewise for the Admin API certificate Secret.
	if adminCertSecretName != "" {
		volumes = append(
			volumes,
			corev1.Volume{
				Name: AdminCertVolumeName,
				Secret: &corev1.SecretVolumeSource{
					SecretName: adminCertSecretName,
				},
			})
	}

	d := &appsv1.Deployment{
		APIVersion: "apps/v1",
		Kind:       "Deployment",
		Name:       dp.GetName(),
		Namespace:  dp.GetNamespace(),
		Labels:     labels,
		Spec: appsv1.DeploymentSpec{
			Replicas: hpa.DeploymentReplicas(dp, nil),
			Selector: &metav1.LabelSelector{
				MatchLabels: selector,
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      labels,
					Annotations: certChecksumAnnotation(certChecksum, checksumAnnotation),
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{container},
					Volumes:    volumes,
				},
			},
		},
	}

	if cfg.TerminationGracePeriodSeconds != nil {
		d.Spec.Template.Spec.TerminationGracePeriodSeconds = cfg.TerminationGracePeriodSeconds(dp)
	}

	k8sutils.SetOwnerForObject(d, dp)
	if cfg.LabelManaged != nil {
		cfg.LabelManaged(d)
		cfg.LabelManaged(&d.Spec.Template)
	}

	addAnnotationsForDataPlaneDeployment(logger, d, cfg.DeploymentAnnotations(dp))
	addLabelsForDataPlaneDeployment(logger, d, cfg.DeploymentLabels(dp))

	if cfg.Customize != nil {
		cfg.Customize(dp, cp, d)
	}

	return d, nil
}

// dataPlaneDeploymentReservedKeys reports whether a label/annotation key is
// reserved for internal operator or Kubernetes use and must be dropped from
// any user-provided Deployment labels/annotations.
var dataPlaneDeploymentReservedKeys = reservedkeys.NewChecker("app.kubernetes.io/name", "deployment.kubernetes.io/revision")

// addAnnotationsForDataPlaneDeployment merges the user-provided Deployment
// annotations (with reserved keys filtered out) into the Deployment's own
// metadata. It does not mutate the base annotations map so it is safe to call
// even when the Deployment shares maps with other objects (e.g. the Pod
// template).
func addAnnotationsForDataPlaneDeployment(logger logr.Logger, deployment *appsv1.Deployment, annotations map[string]string) {
	if len(annotations) == 0 {
		return
	}
	specAnnotations := reservedkeys.Filter(logger, reservedkeys.MetadataTypeAnnotation, annotations, dataPlaneDeploymentReservedKeys)
	deployment.Annotations = reservedkeys.Merge(deployment.Annotations, specAnnotations)
}

// addLabelsForDataPlaneDeployment merges the user-provided Deployment labels
// (with reserved keys filtered out) into the Deployment's own metadata. It
// does not mutate the base labels map, which is shared with the Pod template,
// so the Pod template's labels are unaffected.
func addLabelsForDataPlaneDeployment(logger logr.Logger, deployment *appsv1.Deployment, labels map[string]string) {
	if len(labels) == 0 {
		return
	}
	specLabels := reservedkeys.Filter(logger, reservedkeys.MetadataTypeLabel, labels, dataPlaneDeploymentReservedKeys)
	deployment.Labels = reservedkeys.Merge(deployment.Labels, specLabels)
}

// certChecksumAnnotation returns the pod-template annotation carrying the
// certificate content checksum, or nil when checksum tracking is not
// configured. Changing the checksum changes the Pod template, which rolls
// the Deployment when the certificate Secret is rotated in place.
func certChecksumAnnotation(checksum, key string) map[string]string {
	if checksum == "" || key == "" {
		return nil
	}
	return map[string]string{key: checksum}
}
