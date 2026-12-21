package kongplugininstallation

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
)

func newTestReconciler(t *testing.T, objs ...client.Object) (*Reconciler, *events.FakeRecorder, client.Client) {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, operatorv1alpha1.AddToScheme(scheme))

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&operatorv1alpha1.KongPluginInstallation{}).
		WithObjects(objs...).
		Build()
	recorder := events.NewFakeRecorder(10)

	return &Reconciler{
		Client:        cl,
		Scheme:        scheme,
		eventRecorder: recorder,
	}, recorder, cl
}

func TestReconcileFailedPluginFetchRetriesAndEmitsEvent(t *testing.T) {
	const image = "127.0.0.1:1/plugin:latest"
	kpi := &operatorv1alpha1.KongPluginInstallation{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-kpi",
			Namespace: "default",
		},
		Spec: operatorv1alpha1.KongPluginInstallationSpec{
			Image: image,
		},
	}
	r, recorder, cl := newTestReconciler(t, kpi)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	t.Log("reconciling a KPI whose image cannot be fetched")
	_, err := r.Reconcile(ctx, kpi)
	require.Error(t, err, "a failed fetch must return an error so that controller-runtime retries with backoff")

	t.Log("the fetch failure is reported as an event on the KPI")
	select {
	case e := <-recorder.Events:
		assert.Contains(t, e, corev1.EventTypeWarning)
		assert.Contains(t, e, "PluginFetchFailed")
		assert.Contains(t, e, image)
	case <-ctx.Done():
		t.Fatal("timed out waiting for the PluginFetchFailed event")
	}

	t.Log("the KPI is marked as Failed")
	var got operatorv1alpha1.KongPluginInstallation
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(kpi), &got))
	require.Len(t, got.Status.Conditions, 1)
	cond := got.Status.Conditions[0]
	assert.Equal(t, string(operatorv1alpha1.KongPluginInstallationConditionStatusAccepted), cond.Type)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, string(operatorv1alpha1.KongPluginInstallationReasonFailed), cond.Reason)
	assert.Contains(t, cond.Message, image)

	t.Log("no ConfigMap is created for a failed fetch")
	var cms corev1.ConfigMapList
	require.NoError(t, cl.List(ctx, &cms, client.InNamespace(kpi.Namespace)))
	assert.Empty(t, cms.Items)
}
