package dataplane

import (
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	"github.com/kong/kong-operator/v2/controller/dataplane"
	"github.com/kong/kong-operator/v2/controller/kongplugininstallation"
	secretcert "github.com/kong/kong-operator/v2/controller/secret_cert"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/create"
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
