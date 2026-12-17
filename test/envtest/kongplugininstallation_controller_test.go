package envtest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/kongplugininstallation"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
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
		Name:      secretName,
		Namespace: ns.Name,
		Type:      corev1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{
			corev1.DockerConfigJsonKey: []byte(`{"auths":{"registry.example.com":{"auth":"not-base64!"}}}`),
		},
	}
	require.NoError(t, cl.Create(ctx, secret))

	t.Log("creating a KPI referencing the pull Secret and an invalid image")
	kpi := &operatorv1alpha1.KongPluginInstallation{
		Name:      "test-kpi",
		Namespace: ns.Name,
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
