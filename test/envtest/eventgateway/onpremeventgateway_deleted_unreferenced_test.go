package eventgateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	egonprem "github.com/kong/kong-operator/v2/controller/eventgateway/onprem"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
)

// TestOnPremEventGatewayStaticKeyDeletedWithItsSecret verifies that a static
// key deleted along with the Secret it reads and the policy using it, as when
// their namespace is deleted, is released by an operator started afterwards:
// the key, which can no longer be sent, doesn't stop the push that drops it.
func TestOnPremEventGatewayStaticKeyDeletedWithItsSecret(t *testing.T) {
	t.Parallel()

	cfg, ns := envtest.Setup(t, t.Context(), scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	cl, err := client.New(cfg, client.Options{Scheme: scheme.Get()})
	require.NoError(t, err)
	admin := newTestGWAdmin(t, cl, ns.Name)
	pod := admin.provision(t.Context())

	start := func() func() { return startOnPremController(t, cfg, admin) }

	ctx := t.Context()
	gateway := objectFromYAML[eventgatewayv1alpha1.OnPremEventGateway](t, ns.Name, `
metadata: {name: gateway}
spec:
  gwAdminRef: {name: `+testGWAdminName+`}
`)
	backend := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, backendClusterYAML("backend", "backend", "gateway"))
	vc := objectFromYAML[configurationv1alpha1.EventGatewayVirtualCluster](t, ns.Name, `
metadata: {name: vc}
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: backend}}
  apiSpec:
    name: vc
    aclMode: passthrough
    authentication: [{type: anonymous}]
    dnsLabel: vc
`)
	secret := &corev1.Secret{
		Name: "key-secret", Namespace: ns.Name,
		Data: map[string][]byte{"key": []byte("c2VjcmV0LWtleS0xMjM0NTY3ODkwMTIzNDU2Nzg5MDE=")},
	}
	key := objectFromYAML[configurationv1alpha1.EventGatewayStaticKey](t, ns.Name, `
metadata: {name: key}
spec:`+onPremEventGatewayParentRef("gateway")+`
  apiSpec:
    name: key
    value: {type: secretRef, secretRef: {name: key-secret, key: key}}
`)
	encrypt := objectFromYAML[configurationv1alpha1.EventGatewayVirtualClusterProducePolicy](t, ns.Name, `
metadata: {name: encrypt}
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: vc}}
  apiSpec:
    type: encrypt
    encrypt:
      name: encrypt
      config:
        failureMode: error
        partOfRecord: [value]
        encryptionKey: {type: static, static: {key: {name: key}}}
`)
	for _, obj := range []client.Object{gateway, backend, vc, secret, key, encrypt} {
		require.NoError(t, cl.Create(ctx, obj))
	}
	withDataPlaneCertificate(t, ctx, cl, gateway)

	stop := start()
	id := gatewayID(t, gateway)
	keyName := client.ObjectKeyFromObject(key)
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if assert.NoError(ct, cl.Get(ctx, keyName, key)) {
			assert.True(ct, apimeta.IsStatusConditionTrue(key.GetConditions(), "Programmed"))
			assert.True(ct, controllerutil.ContainsFinalizer(key, egonprem.FinalizerInUse), "the policy using the key holds it")
		}
		held, ok, _ := pod.state(id)
		if assert.True(ct, ok) {
			assert.Len(ct, held.entities.StaticKeys, 1)
		}
	}, waitTime, tickTime)

	// With the operator stopped, the key goes along with its Secret and the
	// policy using it. The operator started afterwards has built nothing
	// before.
	stop()
	require.NoError(t, cl.Delete(ctx, encrypt))
	require.NoError(t, cl.Delete(ctx, secret))
	require.NoError(t, cl.Delete(ctx, key))
	require.NoError(t, cl.Get(ctx, keyName, key))
	require.False(t, key.DeletionTimestamp.IsZero(), "the key is held by its finalizer")
	start()

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		err := cl.Get(ctx, keyName, &configurationv1alpha1.EventGatewayStaticKey{})
		assert.True(ct, apierrors.IsNotFound(err), "the key is released: %v", err)
		held, ok, _ := pod.state(id)
		if assert.True(ct, ok) {
			assert.Empty(ct, held.entities.StaticKeys)
			if assert.Len(ct, held.entities.VirtualClusters, 1) {
				assert.Empty(ct, held.entities.VirtualClusters[0].ProducePolicies)
			}
		}
		if assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(gateway), gateway)) {
			assert.True(ct, apimeta.IsStatusConditionTrue(gateway.Status.Conditions, "ConfigurationPushed"))
		}
	}, waitTime, tickTime)
}
