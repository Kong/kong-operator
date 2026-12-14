package dataplane

import (
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/utils/config"
	"github.com/kong/kong-operator/v2/pkg/consts"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
)

// customPluginsMountPath is where plugins are mounted in the proxy container.
const customPluginsMountPath = "/opt/kong/plugins/"

type customPlugin struct {
	// Name of the KongPluginInstallation resource, which is also the Kong plugin name.
	Name string
	// Delivery is how the plugin image is delivered to the DataPlane.
	Delivery operatorv1alpha1.KongPluginInstallationDelivery
	// Reference is the ImageVolume reference of the plugin. It only has meaning when Delivery is ImageVolume.
	Reference string
	// PullPolicy is when the plugin image is pulled. It only has meaning when Delivery is ImageVolume.
	PullPolicy operatorv1alpha1.KongPluginInstallationPullPolicy
	// ConfigMapNN is the namespace/name of the ConfigMap that contains the plugin. It only has meaning when Delivery is ConfigMap.
	ConfigMapNN types.NamespacedName
	// Generation is the generation of the KongPluginInstallation that contains the plugin.
	Generation int64
}

func withCustomPlugins(customPlugins ...customPlugin) k8sresources.DeploymentOpt {
	// Noop/cleanup operation that is safe to execute if no plugins are provided.
	if len(customPlugins) == 0 {
		return func(d *appsv1.Deployment) {
			// It's safe to perform a delete operation on a nil map.
			delete(
				d.Spec.Template.Annotations,
				consts.AnnotationKongPluginInstallationGenerationInternal,
			)
		}
	}

	var (
		names          = make([]string, 0, len(customPlugins))
		generations    = make([]string, 0, len(customPlugins))
		volumeMounts   = make([]corev1.VolumeMount, 0, len(customPlugins))
		volumes        = make([]corev1.Volume, 0, len(customPlugins))
		hasImageVolume bool
	)

	for _, plugin := range customPlugins {
		volume, ok := volumeForPlugin(plugin)
		if !ok {
			continue
		}
		names = append(names, plugin.Name)
		generations = append(generations, fmt.Sprintf("%s:%d", plugin.Name, plugin.Generation))
		volumeMounts = append(volumeMounts, volumeMountForPlugin(plugin))
		volumes = append(volumes, volume)
		// Only an image volume can hold a module that is a directory with an init.lua; ConfigMap
		// plugins are handler.lua and schema.lua. See ConfigureKongPluginRelatedEnvVars.
		hasImageVolume = hasImageVolume || plugin.Delivery == operatorv1alpha1.KongPluginInstallationDeliveryImageVolume
	}

	return func(deployment *appsv1.Deployment) {
		if deployment.Spec.Template.Annotations == nil {
			deployment.Spec.Template.Annotations = make(map[string]string)
		}
		deployment.Spec.Template.Annotations[consts.AnnotationKongPluginInstallationGenerationInternal] = strings.Join(generations, ",")
		deployment.Spec.Template.Spec.Containers[0].Env = append(
			deployment.Spec.Template.Spec.Containers[0].Env,
			config.ConfigureKongPluginRelatedEnvVars(names, hasImageVolume)...,
		)
		deployment.Spec.Template.Spec.Containers[0].VolumeMounts = append(
			deployment.Spec.Template.Spec.Containers[0].VolumeMounts,
			volumeMounts...,
		)
		deployment.Spec.Template.Spec.Volumes = append(
			deployment.Spec.Template.Spec.Volumes,
			volumes...,
		)
	}
}

// volumeForPlugin returns the volume that holds the plugin. It reports false for a delivery
// the operator doesn't support, and the caller skips that plugin.
func volumeForPlugin(plugin customPlugin) (corev1.Volume, bool) {
	switch plugin.Delivery {
	case operatorv1alpha1.KongPluginInstallationDeliveryConfigMap:
		return corev1.Volume{
			Name: plugin.Name,
			ConfigMap: &corev1.ConfigMapVolumeSource{
				Name: plugin.ConfigMapNN.Name,
			},
		}, true
	case operatorv1alpha1.KongPluginInstallationDeliveryImageVolume:
		// The API server defaults PullPolicy to Always, so it is only empty when the CRD in the
		// cluster predates the field. Always was the behavior before the field existed.
		pullPolicy := corev1.PullPolicy(plugin.PullPolicy)
		if pullPolicy == "" {
			pullPolicy = corev1.PullAlways
		}
		return corev1.Volume{
			Name: plugin.Name,
			Image: &corev1.ImageVolumeSource{
				Reference:  plugin.Reference,
				PullPolicy: pullPolicy,
			},
		}, true
	}
	return corev1.Volume{}, false
}

// volumeMountForPlugin mounts the plugin volume in the proxy container. Image volumes are
// read-only, which is what Lua plugins need.
func volumeMountForPlugin(plugin customPlugin) corev1.VolumeMount {
	return corev1.VolumeMount{
		Name:      plugin.Name,
		MountPath: customPluginsMountPath + plugin.Name,
		ReadOnly:  plugin.Delivery == operatorv1alpha1.KongPluginInstallationDeliveryImageVolume,
	}
}
