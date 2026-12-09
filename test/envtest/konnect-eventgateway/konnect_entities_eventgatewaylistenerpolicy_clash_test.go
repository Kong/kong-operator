package konnecteventgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/consts"
	"github.com/kong/kong-operator/v2/test/helpers/deploy"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

// TestEventGatewayListenerPolicyClash checks a second policy forwarding by
// port mapping on a listener isn't created in Konnect, that one forwarding by
// SNI is, but isn't updated to port mapping, and that of the two left out the
// oldest is sent once the other one goes.
func TestEventGatewayListenerPolicyClash(t *testing.T) {
	t.Parallel()
	ctx, cancel := envtest.Context(t, t.Context())
	defer cancel()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))

	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get())
	factory := sdkmocks.NewMockSDKFactory(t)
	envtest.StartReconcilers(ctx, t, mgr, logs,
		newKonnectEntityReconciler[configurationv1alpha1.EventGatewayListenerPolicy](factory, mgr),
	)
	cl := mgr.GetClient()
	nsClient := client.NewNamespacedClient(cl, ns.Name)
	apiAuth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, nsClient)
	gateway := deploy.KonnectEventGateway(t, ctx, nsClient, apiAuth)
	const (
		gatewayID  = "gateway-id"
		listenerID = "listener-id"
	)
	envtest.UpdateKonnectEventGatewayStatusWithProgrammed(t, ctx, nsClient, gateway, gatewayID)

	// The listener and the virtual cluster the policies forward to, in
	// Konnect: their reconcilers aren't started.
	listener := objectFromYAML[configurationv1alpha1.EventGatewayListener](t, ns.Name, `
metadata: {name: listener}
spec:
  parentRef: {group: konnect.konghq.com, kind: KonnectEventGateway, name: `+gateway.Name+`}
  apiSpec: {name: listener, addresses: ["0.0.0.0"], ports: [19092]}
`)
	require.NoError(t, cl.Create(ctx, listener))
	vc := virtualCluster(t, ns.Name, "vc", "{name: backend}")
	require.NoError(t, cl.Create(ctx, vc))
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(listener), listener)) {
			return
		}
		listener.SetKonnectID(listenerID)
		listener.SetGatewayID(gatewayID)
		listener.Status.Conditions = []metav1.Condition{envtest.ProgrammedCondition(listener.GetGeneration())}
		assert.NoError(ct, cl.Status().Update(ctx, listener))
	}, consts.WaitTime, consts.TickTime)
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(vc), vc)) {
			return
		}
		vc.SetKonnectID("vc-id")
		vc.SetGatewayID(gatewayID)
		vc.Status.Conditions = []metav1.Condition{envtest.ProgrammedCondition(vc.GetGeneration())}
		assert.NoError(ct, cl.Status().Update(ctx, vc))
	}, consts.WaitTime, consts.TickTime)

	// The policies Konnect holds, by ID, as Konnect returns them.
	var mu sync.Mutex
	inKonnect := map[string]map[string]any{}
	sdk := factory.SDK.EventGatewayListenerPoliciesSDK
	sdk.EXPECT().CreateEventGatewayListenerPolicy(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, req sdkkonnectops.CreateEventGatewayListenerPolicyRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.CreateEventGatewayListenerPolicyResponse, error) {
			assert.Equal(t, listenerID, req.ListenerID)
			body, err := json.Marshal(req.EventGatewayListenerPolicyCreate)
			if err != nil {
				return nil, err
			}
			var entry map[string]any
			if err := json.Unmarshal(body, &entry); err != nil {
				return nil, err
			}
			name, _ := entry["name"].(string)
			entry["id"] = "id-" + name
			mu.Lock()
			defer mu.Unlock()
			inKonnect["id-"+name] = entry
			return &sdkkonnectops.CreateEventGatewayListenerPolicyResponse{
				EventGatewayListenerPolicy: &sdkkonnectcomp.EventGatewayListenerPolicy{ID: "id-" + name, Name: &name},
			}, nil
		}).Maybe()
	sdk.EXPECT().UpdateEventGatewayListenerPolicy(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, req sdkkonnectops.UpdateEventGatewayListenerPolicyRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpdateEventGatewayListenerPolicyResponse, error) {
			body, err := json.Marshal(req.EventGatewayListenerPolicyUpdate)
			if err != nil {
				return nil, err
			}
			var entry map[string]any
			if err := json.Unmarshal(body, &entry); err != nil {
				return nil, err
			}
			entry["id"] = req.PolicyID
			mu.Lock()
			defer mu.Unlock()
			inKonnect[req.PolicyID] = entry
			return &sdkkonnectops.UpdateEventGatewayListenerPolicyResponse{}, nil
		}).Maybe()
	sdk.EXPECT().DeleteEventGatewayListenerPolicy(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, req sdkkonnectops.DeleteEventGatewayListenerPolicyRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.DeleteEventGatewayListenerPolicyResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			delete(inKonnect, req.PolicyID)
			return &sdkkonnectops.DeleteEventGatewayListenerPolicyResponse{}, nil
		}).Maybe()
	// The lookup by UID before a create.
	sdk.EXPECT().ListEventGatewayListenerPolicies(mock.Anything, mock.Anything).
		RunAndReturn(func(context.Context, sdkkonnectops.ListEventGatewayListenerPoliciesRequest, ...sdkkonnectops.Option) (*sdkkonnectops.ListEventGatewayListenerPoliciesResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			body, err := json.Marshal(slices.Collect(maps.Values(inKonnect)))
			if err != nil {
				return nil, err
			}
			return &sdkkonnectops.ListEventGatewayListenerPoliciesResponse{
				RawResponse: &http.Response{Body: io.NopCloser(bytes.NewReader(body))},
			}, nil
		}).Maybe()
	// forwardsBy returns how the policy forwards in Konnect.
	forwardsBy := func(name string) string {
		mu.Lock()
		defer mu.Unlock()
		config, _ := inKonnect["id-"+name]["config"].(map[string]any)
		configType, _ := config["type"].(string)
		return configType
	}
	wasCreated := func(name string) bool {
		mu.Lock()
		defer mu.Unlock()
		_, ok := inKonnect["id-"+name]
		return ok
	}

	spec := func(t *testing.T, name string, sni bool) *configurationv1alpha1.EventGatewayListenerPolicy {
		t.Helper()
		config := "{type: portMapping, portMapping: {bootstrapPort: at_start, advertisedHost: localhost, destination: {name: vc}}}"
		if sni {
			config = "{type: sni, sni: {advertisedPort: 19092, sniSuffix: .example.com, brokerHostFormat: {type: shared_suffix}}}"
		}
		return objectFromYAML[configurationv1alpha1.EventGatewayListenerPolicy](t, ns.Name, `
metadata: {name: `+name+`}
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: listener}}
  apiSpec:
    type: forwardToVirtualCluster
    forwardToVirtualCluster: {name: `+name+`, config: `+config+`}
`)
	}
	policy := func(t *testing.T, name string, sni bool) *configurationv1alpha1.EventGatewayListenerPolicy {
		t.Helper()
		p := spec(t, name, sni)
		require.NoError(t, cl.Create(ctx, p))
		return p
	}
	programmedWithin := func(t *testing.T, p *configurationv1alpha1.EventGatewayListenerPolicy, status metav1.ConditionStatus, message string, wait time.Duration) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			var got configurationv1alpha1.EventGatewayListenerPolicy
			if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(p), &got)) {
				return
			}
			c := meta.FindStatusCondition(got.Status.Conditions, konnectv1alpha1.KonnectEntityProgrammedConditionType)
			if assert.NotNil(ct, c) {
				assert.Equal(ct, status, c.Status, c.Message)
				assert.Equal(ct, got.Generation, c.ObservedGeneration)
				assert.Contains(ct, c.Message, message)
				if status == metav1.ConditionFalse {
					assert.Equal(ct, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, c.Reason)
				}
			}
		}, wait, consts.TickTime)
	}

	first := policy(t, "first", false)
	programmedWithin(t, first, metav1.ConditionTrue, "", consts.WaitTime)
	second := policy(t, "second", false)
	programmedWithin(t, second, metav1.ConditionFalse,
		`its port mapping forwarding on the EventGatewayListener "`+ns.Name+`/listener" is already the one of EventGatewayListenerPolicy `+ns.Name+"/first",
		consts.WaitTime)
	require.False(t, wasCreated("second"))
	sni := policy(t, "sni", true)
	programmedWithin(t, sni, metav1.ConditionTrue, "", consts.WaitTime)

	// Changing it to port mapping is refused by the API server: it would be
	// a second one forwarding by port mapping in Konnect.
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(sni), sni))
	sni.Spec = spec(t, "sni", false).Spec
	require.ErrorContains(t, cl.Update(ctx, sni), "spec.apiSpec.forwardToVirtualCluster.config.type is immutable once the policy has been created in Konnect")
	require.Equal(t, "sni", forwardsBy("sni"))

	require.NoError(t, cl.Delete(ctx, first))
	// Not retried on its own: the deletion of first brings it back.
	programmedWithin(t, second, metav1.ConditionTrue, "", 5*time.Second)
	require.Equal(t, "port_mapping", forwardsBy("second"))
	programmedWithin(t, sni, metav1.ConditionTrue, "", consts.WaitTime)
	require.Equal(t, "sni", forwardsBy("sni"))
}
