package dataplane

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/version"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	kcfgdataplane "github.com/kong/kong-operator/v2/api/gateway-operator/dataplane"
	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	"github.com/kong/kong-operator/v2/controller/dataplane"
	"github.com/kong/kong-operator/v2/controller/kongplugininstallation"
	secretcert "github.com/kong/kong-operator/v2/controller/secret_cert"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/create"
	"github.com/kong/kong-operator/v2/test/envtest/update"
)

func TestDataPlaneImageVolumePlugin(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cl, ns := setupDataPlaneTest(t, ctx, "cluster-ca-image-volume")
	skipWithoutImageVolumes(t, cl, ns.Name)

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

// TestDataPlaneImageVolumePluginImageChange checks that a DataPlane follows a new image of an
// ImageVolume KongPluginInstallation. Such an installation has no ConfigMap whose changes would
// trigger the DataPlane: the KongPluginInstallation watch, on with KongPluginInstallationEnabled, does.
func TestDataPlaneImageVolumePluginImageChange(t *testing.T) {
	t.Parallel()

	t.Run("DataPlane controller", func(t *testing.T) {
		t.Parallel()
		testImageVolumePluginImageChange(t, func(r *dataplane.Reconciler) envtest.Reconciler { return r })
	})

	// The BlueGreen controller runs by default. It delegates the DataPlanes without a BlueGreen
	// rollout to the DataPlane controller, so it needs the same watch.
	t.Run("BlueGreen controller", func(t *testing.T) {
		t.Parallel()
		testImageVolumePluginImageChange(t, func(r *dataplane.Reconciler) envtest.Reconciler {
			return &dataplane.BlueGreenReconciler{
				DataPlaneIPFamily:        r.DataPlaneIPFamily,
				Client:                   r.Client,
				ClusterCASecretName:      r.ClusterCASecretName,
				ClusterCASecretNamespace: r.ClusterCASecretNamespace,
				DefaultImage:             r.DefaultImage,
				CertTTL:                  r.CertTTL,
				ValidateDataPlaneImage:   r.ValidateDataPlaneImage,
				EnforceConfig:            r.EnforceConfig,
				DataPlaneController:      r,
			}
		})
	})
}

// testImageVolumePluginImageChange runs TestDataPlaneImageVolumePluginImageChange with the controller
// that controllerFor builds around the DataPlane controller.
func testImageVolumePluginImageChange(t *testing.T, controllerFor func(*dataplane.Reconciler) envtest.Reconciler) {
	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	skipWithoutImageVolumes(t, envtest.NewControllerClient(t, scheme.Get(), cfg), ns.Name)
	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get(),
		// No resync while the test runs, so only the watch can trigger the DataPlane.
		envtest.WithManagerOptions(func(o *manager.Options) {
			o.Cache.SyncPeriod = new(time.Hour)
		}),
	)
	clusterCA := create.ClusterCASecret(t, ctx, envtest.NewControllerClient(t, scheme.Get(), cfg), ns.Name, "cluster-ca-image-volume-change")
	envtest.StartReconcilers(ctx, t, mgr, logs,
		controllerFor(&dataplane.Reconciler{
			DataPlaneIPFamily:             ipfamily.IPv4,
			Client:                        mgr.GetClient(),
			ClusterCASecretName:           clusterCA.Name,
			ClusterCASecretNamespace:      clusterCA.Namespace,
			DefaultImage:                  consts.DefaultDataPlaneImage,
			CertTTL:                       consts.DefaultCertTTL,
			ValidateDataPlaneImage:        true,
			EnforceConfig:                 true,
			KongPluginInstallationEnabled: true,
		}),
		&kongplugininstallation.Reconciler{
			Client:                mgr.GetClient(),
			Scheme:                mgr.GetScheme(),
			ReferenceGrantVersion: envtest.ReferenceGrantVersion,
		},
		&secretcert.Reconciler{
			Client:               mgr.GetClient(),
			CertExpirationMargin: consts.DefaultCertExpirationMargin,
		},
	)
	cl := mgr.GetClient()

	kpi := &operatorv1alpha1.KongPluginInstallation{
		Name:      "image-volume-plugin",
		Namespace: ns.Name,
		Spec: operatorv1alpha1.KongPluginInstallationSpec{
			Image:    "registry.example.com/plugin:1",
			Delivery: operatorv1alpha1.KongPluginInstallationDeliveryImageVolume,
		},
	}
	require.NoError(t, cl.Create(ctx, kpi))
	dp := dataPlaneWithPlugin(ns.Name, "dp-image-volume-change", kpi.Name)
	require.NoError(t, cl.Create(ctx, dp))

	requirePluginImage := func(image string) {
		t.Helper()
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			deployments, err := k8sutils.ListDeploymentsForOwner(
				ctx, cl, ns.Name, dp.UID,
				client.MatchingLabels{consts.DataPlaneDeploymentStateLabel: consts.DataPlaneStateLabelValueLive},
			)
			if !assert.NoError(c, err) || !assert.Len(c, deployments, 1) {
				return
			}
			volume, found := lo.Find(deployments[0].Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
				return v.Name == kpi.Name
			})
			if assert.True(c, found, "the Deployment should have the plugin volume") && assert.NotNil(c, volume.Image) {
				assert.Equal(c, image, volume.Image.Reference)
			}
		}, waitTime, tickTime)
	}
	requirePluginImage("registry.example.com/plugin:1")

	old := kpi.DeepCopy()
	kpi.Spec.Image = "registry.example.com/plugin:2"
	require.NoError(t, cl.Patch(ctx, kpi, client.MergeFrom(old)))
	requirePluginImage("registry.example.com/plugin:2")
}

// TestDataPlaneImageVolumePluginSwitchDelivery checks that a DataPlane follows a KongPluginInstallation
// that switches its delivery between ImageVolume and ConfigMap.
//
// The KongPluginInstallation controller can't run here: with ConfigMap delivery it fetches the image
// from a registry. Instead the tests do by hand what it does: they keep the underlying ConfigMap only
// with ConfigMap delivery, and set the status to Ready at the current generation.
//
// The DataPlane controller alone runs. TestDataPlaneImageVolumePluginImageChange covers the BlueGreen
// delegation of the KongPluginInstallation watch.
func TestDataPlaneImageVolumePluginSwitchDelivery(t *testing.T) {
	t.Parallel()

	// The plugin volume turns from an image volume into a ConfigMap volume, backed by a DataPlane-owned
	// copy of the underlying ConfigMap.
	t.Run("ImageVolume to ConfigMap", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		cl, ns := setupImageVolumePluginSwitchTest(t, ctx, "cluster-ca-image-volume-to-configmap")

		kpi := kongPluginInstallation(ns.Name, operatorv1alpha1.KongPluginInstallationDeliveryImageVolume)
		require.NoError(t, cl.Create(ctx, kpi))
		setKPIReady(t, ctx, cl, kpi, "")

		dp := dataPlaneWithPlugin(ns.Name, "dp-image-volume-to-configmap", kpi.Name)
		require.NoError(t, cl.Create(ctx, dp))
		requireImageVolumePlugin(t, ctx, cl, dp, kpi)

		// Same order as the KongPluginInstallation controller: spec, then ConfigMap, then status. Until
		// the status is observed at the new generation, the DataPlane waits (see
		// verifyKPIReadinessForDataPlane). The unit tests cover that gate; this test checks where the
		// DataPlane ends up.
		switchDelivery(t, ctx, cl, kpi, operatorv1alpha1.KongPluginInstallationDeliveryConfigMap)
		underlyingCM := createUnderlyingConfigMap(t, ctx, cl, kpi)
		setKPIReady(t, ctx, cl, kpi, underlyingCM.Name)
		requireConfigMapPlugin(t, ctx, cl, dp, kpi, underlyingCM)
	})

	// The plugin volume turns from a ConfigMap volume into an image volume, and the DataPlane deletes
	// its copy of the plugin ConfigMap once the rollout completes.
	t.Run("ConfigMap to ImageVolume", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		cl, ns := setupImageVolumePluginSwitchTest(t, ctx, "cluster-ca-configmap-to-image-volume")

		kpi := kongPluginInstallation(ns.Name, operatorv1alpha1.KongPluginInstallationDeliveryConfigMap)
		require.NoError(t, cl.Create(ctx, kpi))
		underlyingCM := createUnderlyingConfigMap(t, ctx, cl, kpi)
		setKPIReady(t, ctx, cl, kpi, underlyingCM.Name)

		dp := dataPlaneWithPlugin(ns.Name, "dp-configmap-to-image-volume", kpi.Name)
		require.NoError(t, cl.Create(ctx, dp))
		copyCM := requireConfigMapPlugin(t, ctx, cl, dp, kpi, underlyingCM)

		switchDelivery(t, ctx, cl, kpi, operatorv1alpha1.KongPluginInstallationDeliveryImageVolume)
		// With ImageVolume delivery the KongPluginInstallation controller deletes the underlying ConfigMap,
		// so the DataPlane must not need it anymore.
		require.NoError(t, cl.Delete(ctx, underlyingCM))
		setKPIReady(t, ctx, cl, kpi, "")
		deployment := requireImageVolumePlugin(t, ctx, cl, dp, kpi)

		// Pods of the previous ReplicaSet may mount the copy until the rollout completes. Envtest runs
		// no Deployment controller, so the test completes the rollout by hand.
		update.DeploymentRolloutStatus(t, ctx, cl, ns.Name, deployment.Name)
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			err := cl.Get(ctx, client.ObjectKeyFromObject(&copyCM), &corev1.ConfigMap{})
			assert.True(c, apierrors.IsNotFound(err), "the DataPlane should delete its copy of the plugin ConfigMap, got: %v", err)
		}, waitTime, tickTime)
	})
}

// setupImageVolumePluginSwitchTest starts the DataPlane controller with the KongPluginInstallation
// watch, but not the KongPluginInstallation controller.
func setupImageVolumePluginSwitchTest(t *testing.T, ctx context.Context, caSecretName string) (client.Client, *corev1.Namespace) {
	t.Helper()

	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	skipWithoutImageVolumes(t, envtest.NewControllerClient(t, scheme.Get(), cfg), ns.Name)
	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get(),
		// No resync while the test runs, so only watches and requeues can trigger the DataPlane.
		envtest.WithManagerOptions(func(o *manager.Options) {
			o.Cache.SyncPeriod = new(time.Hour)
		}),
	)
	clusterCA := create.ClusterCASecret(t, ctx, envtest.NewControllerClient(t, scheme.Get(), cfg), ns.Name, caSecretName)
	envtest.StartReconcilers(ctx, t, mgr, logs,
		&dataplane.Reconciler{
			DataPlaneIPFamily:             ipfamily.IPv4,
			Client:                        mgr.GetClient(),
			ClusterCASecretName:           clusterCA.Name,
			ClusterCASecretNamespace:      clusterCA.Namespace,
			DefaultImage:                  consts.DefaultDataPlaneImage,
			CertTTL:                       consts.DefaultCertTTL,
			ValidateDataPlaneImage:        true,
			EnforceConfig:                 true,
			KongPluginInstallationEnabled: true,
		},
		&secretcert.Reconciler{
			Client:               mgr.GetClient(),
			CertExpirationMargin: consts.DefaultCertExpirationMargin,
		},
	)
	return mgr.GetClient(), ns
}

func kongPluginInstallation(
	namespace string, delivery operatorv1alpha1.KongPluginInstallationDelivery,
) *operatorv1alpha1.KongPluginInstallation {
	return &operatorv1alpha1.KongPluginInstallation{
		Name:      "custom-plugin",
		Namespace: namespace,
		Spec: operatorv1alpha1.KongPluginInstallationSpec{
			Image:    "registry.example.com/plugin:1",
			Delivery: delivery,
		},
	}
}

// switchDelivery changes the delivery of kpi, which bumps its generation.
func switchDelivery(
	t *testing.T, ctx context.Context, cl client.Client,
	kpi *operatorv1alpha1.KongPluginInstallation, delivery operatorv1alpha1.KongPluginInstallationDelivery,
) {
	t.Helper()
	old := kpi.DeepCopy()
	kpi.Spec.Delivery = delivery
	require.NoError(t, cl.Patch(ctx, kpi, client.MergeFrom(old)))
}

// setKPIReady sets the status the KongPluginInstallation controller leaves once it has reconciled
// the current generation of kpi.
func setKPIReady(
	t *testing.T, ctx context.Context, cl client.Client,
	kpi *operatorv1alpha1.KongPluginInstallation, underlyingConfigMapName string,
) {
	t.Helper()
	old := kpi.DeepCopy()
	kpi.Status.Conditions = []metav1.Condition{{
		Type:               string(operatorv1alpha1.KongPluginInstallationConditionStatusAccepted),
		Status:             metav1.ConditionTrue,
		Reason:             string(operatorv1alpha1.KongPluginInstallationReasonReady),
		ObservedGeneration: kpi.Generation,
		LastTransitionTime: metav1.Now(),
	}}
	kpi.Status.UnderlyingConfigMapName = underlyingConfigMapName
	require.NoError(t, cl.Status().Patch(ctx, kpi, client.MergeFrom(old)))
}

// createUnderlyingConfigMap creates the ConfigMap that the KongPluginInstallation controller fills
// with the plugin it fetches from the image.
func createUnderlyingConfigMap(
	t *testing.T, ctx context.Context, cl client.Client, kpi *operatorv1alpha1.KongPluginInstallation,
) *corev1.ConfigMap {
	t.Helper()
	cm := &corev1.ConfigMap{
		Name:      kpi.Name + "-underlying",
		Namespace: kpi.Namespace,
		Data: map[string]string{
			"handler.lua": "handler-content\n",
			"schema.lua":  "schema-content\n",
		},
	}
	k8sresources.AnnotateConfigMapWithKongPluginInstallation(cm, *kpi)
	require.NoError(t, cl.Create(ctx, cm))
	return cm
}

// requireImageVolumePlugin waits until the DataPlane mounts kpi as an image volume, and returns the
// live Deployment.
func requireImageVolumePlugin(
	t *testing.T, ctx context.Context, cl client.Client,
	dp *operatorv1beta1.DataPlane, kpi *operatorv1alpha1.KongPluginInstallation,
) appsv1.Deployment {
	t.Helper()
	var deployment appsv1.Deployment
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var ok bool
		if deployment, ok = liveDeployment(c, ctx, cl, dp); !ok {
			return
		}
		volume, mount, ok := assertPluginInstalled(c, deployment, kpi, "/opt/?.lua;/opt/?/init.lua;;")
		if !ok {
			return
		}
		if assert.NotNil(c, volume.Image, "the plugin volume should be an image volume") {
			assert.Equal(c, kpi.Spec.Image, volume.Image.Reference)
		}
		assert.True(c, mount.ReadOnly, "image volumes are mounted read-only")
	}, waitTime, tickTime)
	return deployment
}

// requireConfigMapPlugin waits until the DataPlane mounts kpi from its own copy of underlyingCM, and
// returns that copy.
func requireConfigMapPlugin(
	t *testing.T, ctx context.Context, cl client.Client,
	dp *operatorv1beta1.DataPlane, kpi *operatorv1alpha1.KongPluginInstallation, underlyingCM *corev1.ConfigMap,
) corev1.ConfigMap {
	t.Helper()
	var copyCM corev1.ConfigMap
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		deployment, ok := liveDeployment(c, ctx, cl, dp)
		if !ok {
			return
		}
		volume, mount, ok := assertPluginInstalled(c, deployment, kpi, "/opt/?.lua;;")
		if !ok {
			return
		}
		assert.False(c, mount.ReadOnly, "only image volumes are mounted read-only")
		if !assert.NotNil(c, volume.ConfigMap, "the plugin volume should be a ConfigMap volume") {
			return
		}
		assert.NotEqual(c, underlyingCM.Name, volume.ConfigMap.Name,
			"the Deployment should mount a DataPlane-owned copy, not the underlying ConfigMap")
		if !assert.NoError(c, cl.Get(ctx, client.ObjectKey{Namespace: dp.Namespace, Name: volume.ConfigMap.Name}, &copyCM)) {
			return
		}
		assert.Equal(c, underlyingCM.Data, copyCM.Data, "the copy should carry the plugin content")
		assert.Equal(c, client.ObjectKeyFromObject(kpi).String(), copyCM.Annotations[consts.AnnotationMappedToKongPluginInstallation])
	}, waitTime, tickTime)
	return copyCM
}

// assertPluginInstalled checks what the Deployment has for kpi regardless of its delivery: the
// volume, the mount in the proxy container, the Lua package path, and the generation annotation
// that rolls the pods. It returns the volume and the mount, or false when either is missing.
func assertPluginInstalled(
	c *assert.CollectT, deployment appsv1.Deployment, kpi *operatorv1alpha1.KongPluginInstallation, luaPackagePath string,
) (corev1.Volume, corev1.VolumeMount, bool) {
	podSpec := deployment.Spec.Template.Spec
	volume, foundVolume := lo.Find(podSpec.Volumes, func(v corev1.Volume) bool {
		return v.Name == kpi.Name
	})
	mount, foundMount := lo.Find(podSpec.Containers[0].VolumeMounts, func(m corev1.VolumeMount) bool {
		return m.Name == kpi.Name
	})
	if !assert.True(c, foundVolume, "the Deployment should have the plugin volume") ||
		!assert.True(c, foundMount, "the proxy container should mount the plugin") {
		return corev1.Volume{}, corev1.VolumeMount{}, false
	}
	assert.Equal(c, "/opt/kong/plugins/"+kpi.Name, mount.MountPath)

	env, found := lo.Find(podSpec.Containers[0].Env, func(e corev1.EnvVar) bool {
		return e.Name == "KONG_LUA_PACKAGE_PATH"
	})
	if assert.True(c, found, "the proxy container should set the Lua package path") {
		assert.Equal(c, luaPackagePath, env.Value)
	}
	assert.Equal(c,
		fmt.Sprintf("%s:%d", kpi.Name, kpi.Generation),
		deployment.Spec.Template.Annotations[consts.AnnotationKongPluginInstallationGenerationInternal],
	)
	return volume, mount, true
}

// liveDeployment returns the live Deployment of the DataPlane. It reports false while the
// Deployment doesn't exist yet.
func liveDeployment(
	c *assert.CollectT, ctx context.Context, cl client.Client, dp *operatorv1beta1.DataPlane,
) (appsv1.Deployment, bool) {
	deployments, err := k8sutils.ListDeploymentsForOwner(
		ctx, cl, dp.Namespace, dp.UID,
		client.MatchingLabels{consts.DataPlaneDeploymentStateLabel: consts.DataPlaneStateLabelValueLive},
	)
	if !assert.NoError(c, err) || !assert.Len(c, deployments, 1) {
		return appsv1.Deployment{}, false
	}
	return deployments[0], true
}

// TestKongPluginInstallationImageVolumeSupport checks an ImageVolume installation against the answer of a
// real API server to the image volume check. Image volumes are on by default from Kubernetes 1.35, and
// envtest doesn't change feature gates, so the server version says what to expect. CI runs the latest
// version: run it with CLUSTER_VERSION=1.34.1 to cover an API server that drops image volumes.
func TestKongPluginInstallationImageVolumeSupport(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	supported := imageVolumesOnByDefault(t, cfg)
	t.Logf("image volumes on by default: %t", supported)

	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get())
	clusterCA := create.ClusterCASecret(t, ctx, envtest.NewControllerClient(t, scheme.Get(), cfg), ns.Name, "cluster-ca-image-volume-support")
	envtest.StartReconcilers(ctx, t, mgr, logs,
		&dataplane.Reconciler{
			DataPlaneIPFamily:             ipfamily.IPv4,
			Client:                        mgr.GetClient(),
			ClusterCASecretName:           clusterCA.Name,
			ClusterCASecretNamespace:      clusterCA.Namespace,
			DefaultImage:                  consts.DefaultDataPlaneImage,
			CertTTL:                       consts.DefaultCertTTL,
			ValidateDataPlaneImage:        true,
			EnforceConfig:                 true,
			KongPluginInstallationEnabled: true,
		},
		&kongplugininstallation.Reconciler{
			Client:                mgr.GetClient(),
			Scheme:                mgr.GetScheme(),
			ReferenceGrantVersion: envtest.ReferenceGrantVersion,
		},
		&secretcert.Reconciler{
			Client:               mgr.GetClient(),
			CertExpirationMargin: consts.DefaultCertExpirationMargin,
		},
	)
	cl := mgr.GetClient()

	// The check works through the manager's client, which the controller uses too: an error there would
	// make the controller report the installation as Failed.
	checked, err := k8sutils.ImageVolumesSupported(ctx, cl, ns.Name, consts.DefaultDataPlaneImage)
	require.NoError(t, err)
	require.Equal(t, supported, checked)

	kpi := &operatorv1alpha1.KongPluginInstallation{
		Name:      "image-volume-plugin",
		Namespace: ns.Name,
		Spec: operatorv1alpha1.KongPluginInstallationSpec{
			Image:    "registry.example.com/plugin:1",
			Delivery: operatorv1alpha1.KongPluginInstallationDeliveryImageVolume,
		},
	}
	require.NoError(t, cl.Create(ctx, kpi))
	dp := dataPlaneWithPlugin(ns.Name, "dp-image-volume-support", kpi.Name)
	require.NoError(t, cl.Create(ctx, dp))

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var current operatorv1alpha1.KongPluginInstallation
		if !assert.NoError(c, cl.Get(ctx, client.ObjectKeyFromObject(kpi), &current)) {
			return
		}
		accepted := meta.FindStatusCondition(current.Status.Conditions, string(operatorv1alpha1.KongPluginInstallationConditionStatusAccepted))
		if !assert.NotNil(c, accepted) {
			return
		}
		if supported {
			assert.Equal(c, metav1.ConditionTrue, accepted.Status)
			return
		}
		assert.Equal(c, metav1.ConditionFalse, accepted.Status)
		assert.Equal(c, string(operatorv1alpha1.KongPluginInstallationReasonFailed), accepted.Reason)
		assert.Contains(c, accepted.Message, "image volumes")
	}, waitTime, tickTime)

	if supported {
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			deployments, err := k8sutils.ListDeploymentsForOwner(ctx, cl, ns.Name, dp.UID)
			if !assert.NoError(c, err) || !assert.Len(c, deployments, 1) {
				return
			}
			volume, found := lo.Find(deployments[0].Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
				return v.Name == kpi.Name
			})
			assert.True(c, found, "the Deployment should have the plugin volume")
			assert.NotNil(c, volume.Image)
		}, waitTime, tickTime)
		return
	}

	// The DataPlane names the installation it waits for, and doesn't create a Deployment without the plugin.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var current operatorv1beta1.DataPlane
		if !assert.NoError(c, cl.Get(ctx, client.ObjectKeyFromObject(dp), &current)) {
			return
		}
		ready, found := k8sutils.GetCondition(kcfgdataplane.ReadyType, &current)
		if !assert.True(c, found) {
			return
		}
		assert.Equal(c, metav1.ConditionFalse, ready.Status)
		assert.Contains(c, ready.Message, "something wrong with referenced KongPluginInstallation "+client.ObjectKeyFromObject(kpi).String())
	}, waitTime, tickTime)
	deployments, err := k8sutils.ListDeploymentsForOwner(ctx, cl, ns.Name, dp.UID)
	require.NoError(t, err)
	require.Empty(t, deployments)
}

// skipWithoutImageVolumes skips a test that needs image volumes when the API server drops them. They are
// on by default from Kubernetes 1.35. TestKongPluginInstallationImageVolumeSupport covers older versions.
func skipWithoutImageVolumes(t *testing.T, cl client.Client, namespace string) {
	t.Helper()

	supported, err := k8sutils.ImageVolumesSupported(t.Context(), cl, namespace, consts.DefaultDataPlaneImage)
	require.NoError(t, err)
	if !supported {
		t.Skip("the API server drops image volumes")
	}
}

// imageVolumesOnByDefault reports whether the API server has image volumes on by default, which is the
// case from Kubernetes 1.35.
func imageVolumesOnByDefault(t *testing.T, cfg *rest.Config) bool {
	t.Helper()

	discoveryClient, err := discovery.NewDiscoveryClientForConfig(cfg)
	require.NoError(t, err)
	info, err := discoveryClient.ServerVersion()
	require.NoError(t, err)
	serverVersion, err := version.ParseGeneric(info.GitVersion)
	require.NoError(t, err)
	return serverVersion.AtLeast(version.MajorMinor(1, 35))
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
