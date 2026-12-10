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
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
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
		Name:      "test-kpi",
		Namespace: "default",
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

func TestSetStatusConditionForKongPluginInstallation(t *testing.T) {
	kpi := testKPI()
	cl := testClient(t, kpi)

	require.NoError(t, setStatusConditionForKongPluginInstallation(
		t.Context(), cl, kpi, metav1.ConditionTrue, operatorv1alpha1.KongPluginInstallationReasonReady, "ready",
	))

	stored := getKPI(t, cl, kpi)
	require.Len(t, stored.Status.Conditions, 1)
	require.Equal(t, int64(1), stored.Status.Conditions[0].ObservedGeneration)

	// Same condition on a new generation: only the observed generation changes, and it still has
	// to be written. Otherwise a DataPlane waiting for the current generation waits forever.
	stored.Generation = 2
	require.NoError(t, setStatusConditionForKongPluginInstallation(
		t.Context(), cl, &stored, metav1.ConditionTrue, operatorv1alpha1.KongPluginInstallationReasonReady, "ready",
	))

	stored = getKPI(t, cl, kpi)
	require.Equal(t, int64(2), stored.Status.Conditions[0].ObservedGeneration)
}

func TestDeletePluginConfigMaps(t *testing.T) {
	kpi := testKPI()
	owned := testConfigMap("owned")
	k8sutils.SetOwnerForObject(owned, kpi)
	notOwned := testConfigMap("not-owned")

	cl := testClient(t, kpi, owned, notOwned)
	r := &Reconciler{Client: cl}

	require.NoError(t, r.deletePluginConfigMaps(t.Context(), kpi))

	require.Error(t, cl.Get(t.Context(), client.ObjectKeyFromObject(owned), &corev1.ConfigMap{}))
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(notOwned), &corev1.ConfigMap{}))
}

// TestReconcileAcceptsImageVolumeDelivery runs Reconcile on an ImageVolume KongPluginInstallation
// that previously had ConfigMap delivery: a leftover owned ConfigMap and a stale status.underlyingConfigMapName
// both have to go, and the condition has to read Ready.
func TestReconcileAcceptsImageVolumeDelivery(t *testing.T) {
	kpi := testKPI()
	cl := testClient(t, kpi)

	stale := getKPI(t, cl, kpi)
	stale.Status.UnderlyingConfigMapName = "left-behind"
	require.NoError(t, cl.Status().Update(t.Context(), &stale))

	leftBehind := testConfigMap("left-behind")
	k8sutils.SetOwnerForObject(leftBehind, kpi)
	require.NoError(t, cl.Create(t.Context(), leftBehind))

	stored := getKPI(t, cl, kpi)
	_, err := (&Reconciler{Client: cl}).Reconcile(t.Context(), &stored)
	require.NoError(t, err)

	require.Error(t, cl.Get(t.Context(), client.ObjectKeyFromObject(leftBehind), &corev1.ConfigMap{}))
	stored = getKPI(t, cl, kpi)
	require.Empty(t, stored.Status.UnderlyingConfigMapName)
	require.Len(t, stored.Status.Conditions, 1)
	require.Equal(t, metav1.ConditionTrue, stored.Status.Conditions[0].Status)
	require.Equal(t, string(operatorv1alpha1.KongPluginInstallationReasonReady), stored.Status.Conditions[0].Reason)
}

func testKPI() *operatorv1alpha1.KongPluginInstallation {
	return &operatorv1alpha1.KongPluginInstallation{
		Name:       "plugin",
		Namespace:  "test",
		UID:        types.UID("plugin-uid"),
		Generation: 1,
		Spec: operatorv1alpha1.KongPluginInstallationSpec{
			Image:    "registry.example.com/plugin:1",
			Delivery: operatorv1alpha1.KongPluginInstallationDeliveryImageVolume,
		},
	}
}

func testConfigMap(name string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		Name:      name,
		Namespace: "test",
	}
}

func testClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()

	s := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(s))
	require.NoError(t, operatorv1alpha1.AddToScheme(s))

	return fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&operatorv1alpha1.KongPluginInstallation{}).
		WithObjects(objects...).
		Build()
}

func getKPI(t *testing.T, cl client.Client, kpi *operatorv1alpha1.KongPluginInstallation) operatorv1alpha1.KongPluginInstallation {
	t.Helper()

	var stored operatorv1alpha1.KongPluginInstallation
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(kpi), &stored))
	return stored
}
