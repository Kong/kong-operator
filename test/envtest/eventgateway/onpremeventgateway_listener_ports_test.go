package eventgateway

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
)

// TestOnPremEventGatewayListenerPortLeadingZero checks a listener stored
// before the CRD refused ports written with leading zeros is pushed, as keg
// reads "09092" as 9092, and keeps that port from a newer listener.
func TestOnPremEventGatewayListenerPortLeadingZero(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	mgr, logs := newManagerWithoutResync(t, ctx, cfg)
	cl := mgr.GetClient()
	// The manager isn't started yet: the CRD is changed and the listener
	// stored without its cache.
	direct, err := client.New(cfg, client.Options{Scheme: scheme.Get()})
	require.NoError(t, err)

	listener := func(name, ports string) *configurationv1alpha1.EventGatewayListener {
		return objectFromYAML[configurationv1alpha1.EventGatewayListener](t, ns.Name, `
metadata: {name: `+name+`}
spec:
  parentRef: {group: eventgateway.konghq.com, kind: OnPremEventGateway, name: gateway}
  apiSpec:
    name: `+name+`
    addresses: ["0.0.0.0"]
    ports: `+ports+`
`)
	}

	// Store the listener as the CRD before the pattern on its ports let it.
	setPortsPattern := func(pattern string) {
		t.Helper()
		require.NoError(t, retry.RetryOnConflict(retry.DefaultBackoff, func() error {
			var crd apiextensionsv1.CustomResourceDefinition
			if err := direct.Get(ctx, client.ObjectKey{Name: "eventgatewaylisteners.configuration.konghq.com"}, &crd); err != nil {
				return err
			}
			for i := range crd.Spec.Versions {
				spec := crd.Spec.Versions[i].Schema.OpenAPIV3Schema.Properties["spec"]
				apiSpec := spec.Properties["apiSpec"]
				ports := apiSpec.Properties["ports"]
				ports.Items.Schema.Pattern = pattern
				apiSpec.Properties["ports"] = ports
				spec.Properties["apiSpec"] = apiSpec
				crd.Spec.Versions[i].Schema.OpenAPIV3Schema.Properties["spec"] = spec
			}
			return direct.Update(ctx, &crd)
		}))
	}
	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, direct.Get(ctx, client.ObjectKey{Name: "eventgatewaylisteners.configuration.konghq.com"}, &crd))
	pattern := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["apiSpec"].Properties["ports"].Items.Schema.Pattern
	require.NotEmpty(t, pattern)
	setPortsPattern("")
	stored := listener("stored", `["09092"]`)
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assert.NoError(ct, direct.Create(ctx, stored.DeepCopy()))
	}, waitTime, tickTime)
	require.NoError(t, direct.Get(ctx, client.ObjectKeyFromObject(stored), stored))
	setPortsPattern(pattern)
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		err := direct.Create(ctx, listener("refused", `["09093"]`), client.DryRunAll)
		assert.ErrorContains(ct, err, "should match")
	}, waitTime, tickTime)

	gwAdmin := newTestGWAdmin(t, cl, ns.Name)
	envtest.StartReconcilersWithConfig(ctx, t, mgr, logs, onPremControllerConfig, gwAdmin.reconciler(ctx, mgr))
	pod := gwAdmin.provision(ctx)
	gateway := objectFromYAML[eventgatewayv1alpha1.OnPremEventGateway](t, ns.Name, `
metadata: {name: gateway}
spec:
  gwAdminRef: {name: `+testGWAdminName+`}
`)
	backend := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, backendClusterYAML("backend", "backend", gateway.Name))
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
	newer := listener("newer", `[9092]`)
	for _, obj := range []client.Object{gateway, backend, vc, newer} {
		require.NoError(t, cl.Create(ctx, obj))
	}

	expectProgrammed := func(l *configurationv1alpha1.EventGatewayListener, status metav1.ConditionStatus, reason, message string) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(l), l)) {
				return
			}
			cond := apimeta.FindStatusCondition(l.Status.Conditions, "Programmed")
			if assert.NotNil(ct, cond) {
				assert.Equal(ct, status, cond.Status, cond.Message)
				assert.Equal(ct, reason, cond.Reason, cond.Message)
				if message != "" {
					assert.Contains(ct, cond.Message, message)
				}
			}
		}, waitTime, tickTime)
	}
	expectProgrammed(stored, metav1.ConditionTrue, "Programmed", "")
	expectProgrammed(newer, metav1.ConditionFalse, "Invalid",
		`its port "9092 on every address" is already the one of EventGatewayListener `+ns.Name+`/stored`)
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		g, ok, _ := pod.state(gatewayID(ct, gateway))
		if !assert.True(ct, ok) || !assert.Len(ct, g.entities.Listeners, 1) {
			return
		}
		sent := g.entities.Listeners[0]
		assert.Equal(ct, "stored", sent.Name)
		ports, err := json.Marshal(sent.Ports)
		if assert.NoError(ct, err) {
			assert.JSONEq(ct, `["09092"]`, string(ports))
		}
	}, waitTime, tickTime)
}
