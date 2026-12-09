package dataplane

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	"github.com/kong/kong-operator/v2/pkg/consts"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

func TestDataPlaneImageVolumePlugin(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cl, ns := setupDataPlaneTest(t, ctx, "cluster-ca-image-volume")

	kpi := &operatorv1alpha1.KongPluginInstallation{
		Name:      "image-volume-plugin",
		Namespace: ns.Name,
		Spec: operatorv1alpha1.KongPluginInstallationSpec{
			Image:    "registry.example.com/plugin:1",
			Delivery: operatorv1alpha1.KongPluginInstallationDeliveryImageVolume,
		},
	}
	require.NoError(t, cl.Create(ctx, kpi))

	// The KongPluginInstallation controller isn't running here, so the status is set by hand.
	kpi.Status.Conditions = []metav1.Condition{{
		Type:               string(operatorv1alpha1.KongPluginInstallationConditionStatusAccepted),
		Status:             metav1.ConditionTrue,
		Reason:             string(operatorv1alpha1.KongPluginInstallationReasonReady),
		ObservedGeneration: kpi.Generation,
		LastTransitionTime: metav1.Now(),
	}}
	require.NoError(t, cl.Status().Update(ctx, kpi))

	dp := dataPlaneWithPlugin(ns.Name, "dp-image-volume", kpi.Name)
	require.NoError(t, cl.Create(ctx, dp))

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		deployments, err := k8sutils.ListDeploymentsForOwner(
			ctx, cl, ns.Name, dp.UID,
			client.MatchingLabels{consts.DataPlaneDeploymentStateLabel: consts.DataPlaneStateLabelValueLive},
		)
		if !assert.NoError(c, err) || !assert.Len(c, deployments, 1) {
			return
		}

		var pluginVolume *corev1.Volume
		for i := range deployments[0].Spec.Template.Spec.Volumes {
			if deployments[0].Spec.Template.Spec.Volumes[i].Name == kpi.Name {
				pluginVolume = &deployments[0].Spec.Template.Spec.Volumes[i]
			}
		}
		if !assert.NotNil(c, pluginVolume, "the Deployment should have the plugin volume") {
			return
		}
		if !assert.NotNil(c, pluginVolume.Image) {
			return
		}
		assert.Equal(c, kpi.Spec.Image, pluginVolume.Image.Reference)
		assert.Equal(c, corev1.PullAlways, pluginVolume.Image.PullPolicy)

		var pluginMount *corev1.VolumeMount
		mounts := deployments[0].Spec.Template.Spec.Containers[0].VolumeMounts
		for i := range mounts {
			if mounts[i].Name == kpi.Name {
				pluginMount = &mounts[i]
			}
		}
		if !assert.NotNil(c, pluginMount, "the proxy container should mount the plugin") {
			return
		}
		assert.Equal(c, "/opt/kong/plugins/"+kpi.Name, pluginMount.MountPath)
		assert.True(c, pluginMount.ReadOnly)
	}, 10*time.Second, 100*time.Millisecond)
}

// dataPlaneWithPlugin returns a DataPlane that installs the given KongPluginInstallation.
func dataPlaneWithPlugin(namespace, name, kpiName string) *operatorv1beta1.DataPlane {
	return &operatorv1beta1.DataPlane{
		Name:      name,
		Namespace: namespace,
		Spec: operatorv1beta1.DataPlaneSpec{
			DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
				PluginsToInstall: []operatorv1beta1.NamespacedName{{Name: kpiName}},
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{{
									Name:  consts.DataPlaneProxyContainerName,
									Image: consts.DefaultDataPlaneImage,
								}},
							},
						},
					},
				},
			},
		},
	}
}
