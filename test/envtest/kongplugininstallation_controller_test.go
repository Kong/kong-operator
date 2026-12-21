package envtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/kongplugininstallation"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/helpers/asserts"
)

// TestKongPluginInstallationSecretUpdateTriggersReconcile verifies that updating
// the pull Secret referenced by a KongPluginInstallation triggers a reconcile,
// even though Secret updates do not bump metadata.generation.
func TestKongPluginInstallationSecretUpdateTriggersReconcile(t *testing.T) {
	ctx := t.Context()
	s := scheme.Get()
	cfg, ns := Setup(t, ctx, s, WithInstallGatewayCRDs(true))
	mgr, logs := NewManager(t, ctx, cfg, s)

	StartReconcilers(ctx, t, mgr, logs, &kongplugininstallation.Reconciler{
		Client:                mgr.GetClient(),
		Scheme:                s,
		LoggingMode:           logging.ProductionMode,
		ReferenceGrantVersion: ReferenceGrantVersion,
	})

	cl := mgr.GetClient()

	t.Log("creating a pull Secret whose auth entry cannot be decoded")
	const secretName = "pull-secret"
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: ns.Name,
		},
		Type: corev1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{
			corev1.DockerConfigJsonKey: []byte(`{"auths":{"registry.example.com":{"auth":"not-base64!"}}}`),
		},
	}
	require.NoError(t, cl.Create(ctx, secret))

	t.Log("creating a KPI referencing the pull Secret and an invalid image")
	kpi := &operatorv1alpha1.KongPluginInstallation{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-kpi",
			Namespace: ns.Name,
		},
		Spec: operatorv1alpha1.KongPluginInstallationSpec{
			Image: "invalid image",
			ImagePullSecretRef: &gatewayv1.SecretObjectReference{
				Name: gatewayv1.ObjectName(secretName),
			},
		},
	}
	require.NoError(t, cl.Create(ctx, kpi))

	t.Log("waiting for the KPI to fail on the Secret contents")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		var got operatorv1alpha1.KongPluginInstallation
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(kpi), &got)) {
			return
		}
		cond := apimeta.FindStatusCondition(got.Status.Conditions, string(operatorv1alpha1.KongPluginInstallationConditionStatusAccepted))
		if !assert.NotNil(ct, cond) {
			return
		}
		assert.Equal(ct, metav1.ConditionFalse, cond.Status)
		assert.Contains(ct, cond.Message, "can't parse secret")
	}, waitTime, tickTime, "the KPI should reach a stable Failed state that does not requeue")

	t.Log("updating the pull Secret to a valid dockerconfigjson payload")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		var got corev1.Secret
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(secret), &got)) {
			return
		}
		got.Data = map[string][]byte{
			corev1.DockerConfigJsonKey: []byte(`{"auths":{"registry.example.com":{"username":"user","password":"pass"}}}`),
		}
		assert.NoError(ct, cl.Update(ctx, &got))
	}, waitTime, tickTime)

	t.Log("waiting for the Secret update to trigger a reconcile")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		var got operatorv1alpha1.KongPluginInstallation
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(kpi), &got)) {
			return
		}
		cond := apimeta.FindStatusCondition(got.Status.Conditions, string(operatorv1alpha1.KongPluginInstallationConditionStatusAccepted))
		if !assert.NotNil(ct, cond) {
			return
		}
		assert.Equal(ct, metav1.ConditionFalse, cond.Status)
		assert.Contains(ct, cond.Message, "problem with the image")
	}, waitTime, tickTime, "the Secret update should trigger a reconcile that fetches the image")
}

// TestKongPluginInstallationIgnoresResyncs verifies that informer resyncs of the
// pull Secret and of the owned ConfigMap don't trigger a reconcile. Each reconcile
// pulls the plugin image again, so letting resyncs through would pull every image
// once per sync period.
func TestKongPluginInstallationIgnoresResyncs(t *testing.T) {
	ctx := t.Context()
	s := scheme.Get()
	cfg, ns := Setup(t, ctx, s, WithInstallGatewayCRDs(true))
	const syncPeriod = time.Second
	mgr, logs := NewManager(t, ctx, cfg, s, WithManagerOptions(func(o *manager.Options) {
		o.Cache.SyncPeriod = new(syncPeriod)
	}))

	StartReconcilers(ctx, t, mgr, logs, &kongplugininstallation.Reconciler{
		Client:                mgr.GetClient(),
		Scheme:                s,
		LoggingMode:           logging.ProductionMode,
		ReferenceGrantVersion: ReferenceGrantVersion,
	})

	cl := mgr.GetClient()

	// The KPI is created before the Secret, so each Create event triggers exactly
	// one reconcile and nothing is left in the queue afterwards.
	t.Log("creating a KPI referencing a pull Secret that does not exist yet")
	const secretName = "pull-secret"
	kpi := &operatorv1alpha1.KongPluginInstallation{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-kpi",
			Namespace: ns.Name,
		},
		Spec: operatorv1alpha1.KongPluginInstallationSpec{
			Image: "invalid image",
			ImagePullSecretRef: &gatewayv1.SecretObjectReference{
				Name: gatewayv1.ObjectName(secretName),
			},
		},
	}
	require.NoError(t, cl.Create(ctx, kpi))
	requireKPIConditionMessage(t, cl, kpi, "not found")

	t.Log("creating the pull Secret with an auth entry that cannot be decoded")
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: ns.Name,
		},
		Type: corev1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{
			corev1.DockerConfigJsonKey: []byte(`{"auths":{"registry.example.com":{"auth":"not-base64!"}}}`),
		},
	}
	require.NoError(t, cl.Create(ctx, secret))
	requireKPIConditionMessage(t, cl, kpi, "can't parse secret")

	t.Log("creating a ConfigMap owned by the KPI")
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(kpi), kpi))
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-kpi-plugin",
			Namespace: ns.Name,
		},
	}
	require.NoError(t, controllerutil.SetControllerReference(kpi, cm, s))
	require.NoError(t, cl.Create(ctx, cm))

	t.Log("checking that resyncs of the Secret and the ConfigMap leave the KPI alone")
	asserts.Never(t, func(ctx context.Context) bool {
		var got operatorv1alpha1.KongPluginInstallation
		if err := cl.Get(ctx, client.ObjectKeyFromObject(kpi), &got); err != nil {
			return false
		}
		return got.ResourceVersion != kpi.ResourceVersion
	}, 5*syncPeriod, tickTime, "a resync must not trigger a reconcile, which would write the KPI status")
}

// TestKongPluginInstallationConfigMapDataEditTriggersReconcile verifies that an
// edit to the plugin files in the owned ConfigMap triggers a reconcile, while a
// label change does not.
func TestKongPluginInstallationConfigMapDataEditTriggersReconcile(t *testing.T) {
	ctx := t.Context()
	s := scheme.Get()
	cfg, ns := Setup(t, ctx, s, WithInstallGatewayCRDs(true))
	mgr, logs := NewManager(t, ctx, cfg, s)

	StartReconcilers(ctx, t, mgr, logs, &kongplugininstallation.Reconciler{
		Client:                mgr.GetClient(),
		Scheme:                s,
		LoggingMode:           logging.ProductionMode,
		ReferenceGrantVersion: ReferenceGrantVersion,
	})

	cl := mgr.GetClient()

	t.Log("creating a KPI referencing a missing pull Secret, which fails without requeueing")
	kpi := &operatorv1alpha1.KongPluginInstallation{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-kpi",
			Namespace: ns.Name,
		},
		Spec: operatorv1alpha1.KongPluginInstallationSpec{
			Image: "invalid image",
			ImagePullSecretRef: &gatewayv1.SecretObjectReference{
				Name: "missing-pull-secret",
			},
		},
	}
	require.NoError(t, cl.Create(ctx, kpi))
	requireKPIConditionMessage(t, cl, kpi, "not found")

	t.Log("creating a ConfigMap owned by the KPI")
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(kpi), kpi))
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-kpi-plugin",
			Namespace: ns.Name,
		},
		Data: map[string]string{"handler.lua": "-- original"},
	}
	require.NoError(t, controllerutil.SetControllerReference(kpi, cm, s))
	require.NoError(t, cl.Create(ctx, cm))

	kpiReconciled := func(ctx context.Context) bool {
		var got operatorv1alpha1.KongPluginInstallation
		if err := cl.Get(ctx, client.ObjectKeyFromObject(kpi), &got); err != nil {
			return false
		}
		return got.ResourceVersion != kpi.ResourceVersion
	}

	t.Log("changing a label of the ConfigMap")
	cm.Labels = map[string]string{"edited": "true"}
	require.NoError(t, cl.Update(ctx, cm))
	asserts.Never(t, kpiReconciled, 3*time.Second, tickTime, "a label change must not trigger a reconcile")

	t.Log("editing the plugin files in the ConfigMap")
	cm.Data = map[string]string{"handler.lua": "-- edited"}
	require.NoError(t, cl.Update(ctx, cm))
	require.Eventually(t, func() bool { return kpiReconciled(ctx) }, waitTime, tickTime,
		"an edit to the plugin files must trigger a reconcile")
}

func requireKPIConditionMessage(
	t *testing.T, cl client.Client, kpi *operatorv1alpha1.KongPluginInstallation, msg string,
) {
	t.Helper()
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		var got operatorv1alpha1.KongPluginInstallation
		if !assert.NoError(ct, cl.Get(t.Context(), client.ObjectKeyFromObject(kpi), &got)) {
			return
		}
		cond := apimeta.FindStatusCondition(got.Status.Conditions, string(operatorv1alpha1.KongPluginInstallationConditionStatusAccepted))
		if !assert.NotNil(ct, cond) {
			return
		}
		assert.Contains(ct, cond.Message, msg)
	}, waitTime, tickTime)
}
