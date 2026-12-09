package dataplane

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	kcfgdataplane "github.com/kong/kong-operator/v2/api/gateway-operator/dataplane"
	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	"github.com/kong/kong-operator/v2/pkg/consts"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

const testNamespace = "test"

func TestEnsureCustomPluginsForDataPlane(t *testing.T) {
	logger := logr.Discard()

	dataPlane := testDataPlane(
		operatorv1beta1.NamespacedName{Name: "plugin-a"},
		operatorv1beta1.NamespacedName{Name: "plugin-b"},
	)
	pluginA := testKPI("plugin-a", operatorv1alpha1.KongPluginInstallationDeliveryConfigMap, "registry.example.com/plugin-a:1", readyCondition())
	pluginB := testKPI("plugin-b", operatorv1alpha1.KongPluginInstallationDeliveryImageVolume, "registry.example.com/plugin-b:1", readyCondition())

	t.Run("resolves plugins in spec order", func(t *testing.T) {
		cl := testClient(dataPlane, pluginA, pluginB, testConfigMap("plugin-a-plugin"))

		plugins, unusedConfigMaps, requeue, err := ensureCustomPluginsForDataPlane(t.Context(), logger, cl, dataPlane, "konghq.com/plugin")
		require.NoError(t, err)
		require.False(t, requeue)
		require.Empty(t, unusedConfigMaps)
		require.Len(t, plugins, 2)

		require.Equal(t, "plugin-a", plugins[0].Name)
		require.Equal(t, operatorv1alpha1.KongPluginInstallationDeliveryConfigMap, plugins[0].Delivery)
		require.NotEmpty(t, plugins[0].ConfigMapNN.Name, "the plugin copy should have been created")

		require.Equal(t, "plugin-b", plugins[1].Name)
		require.Equal(t, operatorv1alpha1.KongPluginInstallationDeliveryImageVolume, plugins[1].Delivery)
		require.Equal(t, "registry.example.com/plugin-b:1", plugins[1].Reference)

		var copyOfPluginA corev1.ConfigMap
		require.NoError(t, cl.Get(t.Context(), plugins[0].ConfigMapNN, &copyOfPluginA))
	})

	t.Run("installation that isn't reconciled yet stops the resolution", func(t *testing.T) {
		stalePlugin := testKPI("plugin-a", operatorv1alpha1.KongPluginInstallationDeliveryConfigMap, "registry.example.com/plugin-a:1", metav1.Condition{
			Status:             metav1.ConditionTrue,
			Reason:             string(operatorv1alpha1.KongPluginInstallationReasonReady),
			ObservedGeneration: 0,
		})
		cl := testClient(dataPlane, stalePlugin, pluginB, testConfigMap("plugin-a-plugin"))

		plugins, _, requeue, err := ensureCustomPluginsForDataPlane(t.Context(), logger, cl, dataPlane, "konghq.com/plugin")
		require.NoError(t, err)
		require.True(t, requeue)
		require.Empty(t, plugins)

		notReady := dataPlaneReadyMessage(t, cl, dataPlane)
		require.Contains(t, notReady, "plugin-a")
		require.Contains(t, notReady, "has not been fully reconciled yet")
	})

	t.Run("failed installation stops the resolution", func(t *testing.T) {
		failedPlugin := testKPI("plugin-a", operatorv1alpha1.KongPluginInstallationDeliveryConfigMap, "registry.example.com/plugin-a:1", metav1.Condition{
			Status:             metav1.ConditionFalse,
			Reason:             string(operatorv1alpha1.KongPluginInstallationReasonFailed),
			ObservedGeneration: 99,
		})
		cl := testClient(dataPlane, failedPlugin, pluginB, testConfigMap("plugin-a-plugin"))

		_, _, requeue, err := ensureCustomPluginsForDataPlane(t.Context(), logger, cl, dataPlane, "konghq.com/plugin")
		require.NoError(t, err)
		require.True(t, requeue)
		require.Contains(t, dataPlaneReadyMessage(t, cl, dataPlane), "something wrong with referenced KongPluginInstallation")
	})

	t.Run("unknown delivery is an error", func(t *testing.T) {
		unknownPlugin := testKPI("plugin-a", "Unknown", "registry.example.com/plugin-a:1", readyCondition())
		cl := testClient(dataPlane, unknownPlugin, pluginB, testConfigMap("plugin-a-plugin"))

		_, _, _, err := ensureCustomPluginsForDataPlane(t.Context(), logger, cl, dataPlane, "konghq.com/plugin")
		require.ErrorContains(t, err, `unsupported delivery: "Unknown"`)
	})

	t.Run("empty delivery is ConfigMap", func(t *testing.T) {
		// A CRD that predates the delivery field leaves it empty.
		legacyPlugin := testKPI("plugin-a", "", "registry.example.com/plugin-a:1", readyCondition())
		legacyPlugin.Status.UnderlyingConfigMapName = "plugin-a-plugin"
		cl := testClient(dataPlane, legacyPlugin, pluginB, testConfigMap("plugin-a-plugin"))

		plugins, _, requeue, err := ensureCustomPluginsForDataPlane(t.Context(), logger, cl, dataPlane, "konghq.com/plugin")
		require.NoError(t, err)
		require.False(t, requeue)
		require.Len(t, plugins, 2)
		require.Equal(t, operatorv1alpha1.KongPluginInstallationDeliveryConfigMap, plugins[0].Delivery)
		require.NotEmpty(t, plugins[0].ConfigMapNN.Name, "the plugin copy should have been created")
	})

	t.Run("copies that are no longer used are reported", func(t *testing.T) {
		outdatedCopy := testConfigMap("dp-outdated")
		outdatedCopy.Annotations = map[string]string{
			consts.AnnotationMappedToKongPluginInstallation: testNamespace + "/removed-plugin",
		}
		k8sutils.SetOwnerForObject(outdatedCopy, dataPlane)
		cl := testClient(dataPlane, pluginA, pluginB, testConfigMap("plugin-a-plugin"), outdatedCopy)

		plugins, unusedConfigMaps, requeue, err := ensureCustomPluginsForDataPlane(t.Context(), logger, cl, dataPlane, "konghq.com/plugin")
		require.NoError(t, err)
		require.False(t, requeue)
		require.Len(t, plugins, 2)
		require.Len(t, unusedConfigMaps, 1)
		require.Equal(t, "dp-outdated", unusedConfigMaps[0].Name)

		// Deleting them is the caller's job, once no Deployment mounts them.
		var stillThere corev1.ConfigMap
		require.NoError(t, cl.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: "dp-outdated"}, &stillThere))
	})
}

func TestDeleteUnusedConfigMaps(t *testing.T) {
	logger := logr.Discard()
	dataPlane := testDataPlane()

	// newDeployment returns a one replica Deployment of the DataPlane at the given generation,
	// whose pod template mounts the given ConfigMaps.
	newDeployment := func(generation int64, status appsv1.DeploymentStatus, mountedConfigMaps ...string) *appsv1.Deployment {
		deployment := &appsv1.Deployment{
			Name:       "dp",
			Namespace:  testNamespace,
			Generation: generation,
			Spec: appsv1.DeploymentSpec{
				Replicas: new(int32(1)),
			},
			Status: status,
		}
		for _, name := range mountedConfigMaps {
			deployment.Spec.Template.Spec.Volumes = append(deployment.Spec.Template.Spec.Volumes, corev1.Volume{
				Name:      name,
				ConfigMap: &corev1.ConfigMapVolumeSource{Name: name},
			})
		}
		k8sutils.SetOwnerForObject(deployment, dataPlane)
		return deployment
	}
	rolledOut := appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}

	testCases := []struct {
		name               string
		deployment         *appsv1.Deployment
		configMapIsDeleted bool
	}{
		{
			name:               "pods of the previous ReplicaSet keep the copy",
			deployment:         newDeployment(1, appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 2, UpdatedReplicas: 1, AvailableReplicas: 1}),
			configMapIsDeleted: false,
		},
		{
			// Right after the pod template changes, the status still describes the previous rollout.
			name:               "status of the previous generation keeps the copy",
			deployment:         newDeployment(2, rolledOut),
			configMapIsDeleted: false,
		},
		{
			// With --enforce-config=false, the Deployment isn't updated until the DataPlane spec changes.
			name:               "copy that the Deployment still mounts is kept",
			deployment:         newDeployment(1, rolledOut, "dp-unused"),
			configMapIsDeleted: false,
		},
		{
			name:               "completed rollout deletes the copy",
			deployment:         newDeployment(1, rolledOut),
			configMapIsDeleted: true,
		},
		{
			name:               "no Deployment deletes the copy",
			configMapIsDeleted: true,
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			unusedConfigMap := testConfigMap("dp-unused")
			objects := []client.Object{dataPlane, unusedConfigMap}
			if tt.deployment != nil {
				objects = append(objects, tt.deployment)
			}
			cl := testClient(objects...)

			require.NoError(t, deleteUnusedConfigMaps(t.Context(), logger, cl, dataPlane, []corev1.ConfigMap{*unusedConfigMap}))

			err := cl.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: "dp-unused"}, &corev1.ConfigMap{})
			if tt.configMapIsDeleted {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestImageVolumePluginPredicate(t *testing.T) {
	configMapPlugin := testKPI("plugin", operatorv1alpha1.KongPluginInstallationDeliveryConfigMap, "image", readyCondition())
	imageVolumePlugin := testKPI("plugin", operatorv1alpha1.KongPluginInstallationDeliveryImageVolume, "image", readyCondition())

	newGeneration := imageVolumePlugin.DeepCopy()
	newGeneration.Generation++

	newStatus := imageVolumePlugin.DeepCopy()
	ready := newStatus.Status.Conditions[0]
	ready.ObservedGeneration++
	newStatus.Status.Conditions[0] = ready

	configMapPluginWithLabelChange := configMapPlugin.DeepCopy()
	configMapPluginWithLabelChange.Labels = map[string]string{"changed": "true"}

	predicate := imageVolumePluginPredicate()

	require.False(t, predicate.Create(event.TypedCreateEvent[*operatorv1alpha1.KongPluginInstallation]{Object: configMapPlugin}))
	require.True(t, predicate.Create(event.TypedCreateEvent[*operatorv1alpha1.KongPluginInstallation]{Object: imageVolumePlugin}))

	require.False(t, predicate.Update(event.TypedUpdateEvent[*operatorv1alpha1.KongPluginInstallation]{ObjectOld: configMapPlugin, ObjectNew: configMapPluginWithLabelChange}))
	require.True(t, predicate.Update(event.TypedUpdateEvent[*operatorv1alpha1.KongPluginInstallation]{ObjectOld: imageVolumePlugin, ObjectNew: newGeneration}))
	require.True(t, predicate.Update(event.TypedUpdateEvent[*operatorv1alpha1.KongPluginInstallation]{ObjectOld: imageVolumePlugin, ObjectNew: newStatus}))

	require.False(t, predicate.Delete(event.TypedDeleteEvent[*operatorv1alpha1.KongPluginInstallation]{Object: configMapPlugin}))
	require.True(t, predicate.Delete(event.TypedDeleteEvent[*operatorv1alpha1.KongPluginInstallation]{Object: imageVolumePlugin}))
}

func testDataPlane(plugins ...operatorv1beta1.NamespacedName) *operatorv1beta1.DataPlane {
	return &operatorv1beta1.DataPlane{
		Name:      "dp",
		Namespace: testNamespace,
		UID:       types.UID("dp-uid"),
		Spec: operatorv1beta1.DataPlaneSpec{
			DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
				PluginsToInstall: plugins,
			},
		},
	}
}

// testKPI returns a KongPluginInstallation whose Accepted condition is the one provided.
// A condition observed at a generation below 2 is stale, whichever generation the client stores.
func testKPI(
	name string,
	delivery operatorv1alpha1.KongPluginInstallationDelivery,
	image string,
	condition metav1.Condition,
) *operatorv1alpha1.KongPluginInstallation {
	kpi := &operatorv1alpha1.KongPluginInstallation{
		Name:       name,
		Namespace:  testNamespace,
		Generation: 2,
		Spec: operatorv1alpha1.KongPluginInstallationSpec{
			Image:    image,
			Delivery: delivery,
		},
	}
	if delivery == operatorv1alpha1.KongPluginInstallationDeliveryConfigMap {
		kpi.Status.UnderlyingConfigMapName = name + "-plugin"
	}
	condition.Type = string(operatorv1alpha1.KongPluginInstallationConditionStatusAccepted)
	condition.LastTransitionTime = metav1.Now()
	kpi.Status.Conditions = []metav1.Condition{condition}
	return kpi
}

// readyCondition is ready at a generation high enough to be current for any test object.
func readyCondition() metav1.Condition {
	return metav1.Condition{
		Status:             metav1.ConditionTrue,
		Reason:             string(operatorv1alpha1.KongPluginInstallationReasonReady),
		ObservedGeneration: 99,
	}
}

func testConfigMap(name string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		Name:      name,
		Namespace: testNamespace,
		Data:      map[string]string{"handler.lua": "--"},
	}
}

func testClient(objects ...client.Object) client.Client {
	return fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Scheme).
		WithStatusSubresource(&operatorv1beta1.DataPlane{}).
		WithObjects(objects...).
		Build()
}

// dataPlaneReadyMessage returns the message of the Ready condition stored for the DataPlane.
func dataPlaneReadyMessage(t *testing.T, cl client.Client, dataPlane *operatorv1beta1.DataPlane) string {
	var current operatorv1beta1.DataPlane
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(dataPlane), &current))

	ready, found := k8sutils.GetCondition(kcfgdataplane.ReadyType, &current)
	require.True(t, found, "the DataPlane should have a Ready condition")
	return ready.Message
}
