package ops

import (
	"errors"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/konnect/constraints"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	sdkwrappermocks "github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

// heldAs is the name Konnect holds of the object renamed in the update cases.
const heldAs = "before"

// TestEventGatewayNameClashNotSent checks Create and Update refuse an object
// with the name of an older one of its gateway Konnect holds, for every kind
// with a unique name: it is Invalid, naming the older one, and nothing is sent
// to Konnect. On an update, what Konnect holds of the object, not Programmed
// for its generation, is read through the getter of its kind.
func TestEventGatewayNameClashNotSent(t *testing.T) {
	t.Parallel()
	vc := func(t *testing.T) []client.Object {
		return []client.Object{virtualClusterObject(t, "enforce_on_gateway", true)}
	}
	policyOfVC := func(p interface{ SetVirtualClusterID(string) }) { p.SetVirtualClusterID("vc-id") }

	t.Run("EventGatewayBackendCluster", nameClashCase(
		func(t *testing.T, objName string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayBackendCluster {
			return named[configurationv1alpha1.EventGatewayBackendCluster](t, `
spec:
  parentRef: {group: konnect.konghq.com, kind: KonnectEventGateway, name: gw}
  apiSpec: {name: orders, authentication: {type: anonymous, anonymous: {}}, bootstrapServers: ["kafka:9092"], tls: {enabled: Disabled}}
`, objName, minute, inKonnect)
		}, nil,
		func(sdk *sdkwrappermocks.MockSDKWrapper) {
			sdk.EventGatewayBackendClustersSDK.EXPECT().GetEventGatewayBackendCluster(mock.Anything, "gw-id", "newer-id").
				Return(&sdkkonnectops.GetEventGatewayBackendClusterResponse{BackendCluster: &sdkkonnectcomp.BackendCluster{Name: heldAs}}, nil)
		}, "spec.apiSpec.name"))

	t.Run("EventGatewayVirtualCluster", nameClashCase(
		func(t *testing.T, objName string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayVirtualCluster {
			v := named[configurationv1alpha1.EventGatewayVirtualCluster](t, `
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: bc}}
  apiSpec: {name: orders, aclMode: enforce_on_gateway, authentication: [{type: anonymous}], dnsLabel: `+objName+`}
`, objName, minute, inKonnect)
			v.SetEventGatewayBackendClusterID("bc-id")
			return v
		}, func(t *testing.T) []client.Object { return []client.Object{backendClusterObject(t, true)} },
		func(sdk *sdkwrappermocks.MockSDKWrapper) {
			sdk.EventGatewayVirtualClustersSDK.EXPECT().GetEventGatewayVirtualCluster(mock.Anything, "gw-id", "newer-id").
				Return(&sdkkonnectops.GetEventGatewayVirtualClusterResponse{VirtualCluster: &sdkkonnectcomp.VirtualCluster{
					Name: heldAs, DNSLabel: "newer", ACLMode: sdkkonnectcomp.VirtualClusterACLModeEnforceOnGateway,
				}}, nil)
		}, "spec.apiSpec.name"))

	t.Run("EventGatewayListener", nameClashCase(
		func(t *testing.T, objName string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayListener {
			port := "19092"
			if minute > 0 {
				port = "19093"
			}
			return named[configurationv1alpha1.EventGatewayListener](t, `
spec:
  parentRef: {group: konnect.konghq.com, kind: KonnectEventGateway, name: gw}
  apiSpec: {name: orders, addresses: ["0.0.0.0"], ports: [`+port+`]}
`, objName, minute, inKonnect)
		}, nil,
		func(sdk *sdkwrappermocks.MockSDKWrapper) {
			sdk.EventGatewayListenersSDK.EXPECT().GetEventGatewayListener(mock.Anything, "gw-id", "newer-id").
				Return(&sdkkonnectops.GetEventGatewayListenerResponse{EventGatewayListener: &sdkkonnectcomp.EventGatewayListener{Name: heldAs}}, nil)
		}, "spec.apiSpec.name"))

	t.Run("EventGatewayStaticKey", nameClashCase(
		func(t *testing.T, objName string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayStaticKey {
			return staticKey(t, objName, "orders", minute, inKonnect)
		}, nil,
		func(sdk *sdkwrappermocks.MockSDKWrapper) {
			sdk.EventGatewayStaticKeysSDK.EXPECT().GetEventGatewayStaticKey(mock.Anything, "gw-id", "newer-id").
				Return(&sdkkonnectops.GetEventGatewayStaticKeyResponse{EventGatewayStaticKey: &sdkkonnectcomp.EventGatewayStaticKey{Name: heldAs}}, nil)
		}, "spec.apiSpec.name"))

	t.Run("EventGatewayTLSTrustBundle", nameClashCase(
		func(t *testing.T, objName string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayTLSTrustBundle {
			return named[configurationv1alpha1.EventGatewayTLSTrustBundle](t, `
spec:
  gatewayRef: {type: namespacedRef, namespacedRef: {name: gw}}
  apiSpec: {name: orders, config: {trustedCa: {type: inline, value: ca}}}
`, objName, minute, inKonnect)
		}, nil,
		func(sdk *sdkwrappermocks.MockSDKWrapper) {
			sdk.EventGatewayTLSTrustBundlesSDK.EXPECT().GetEventGatewayTLSTrustBundle(mock.Anything, "gw-id", "newer-id").
				Return(&sdkkonnectops.GetEventGatewayTLSTrustBundleResponse{TLSTrustBundle: &sdkkonnectcomp.TLSTrustBundle{Name: heldAs}}, nil)
		}, "spec.apiSpec.name"))

	t.Run("EventGatewaySchemaRegistry", nameClashCase(
		func(t *testing.T, objName string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewaySchemaRegistry {
			return schemaRegistry(t, objName, "orders", minute, inKonnect)
		}, nil,
		func(sdk *sdkwrappermocks.MockSDKWrapper) {
			sdk.EventGatewaySchemaRegistriesSDK.EXPECT().GetEventGatewaySchemaRegistry(mock.Anything, "gw-id", "newer-id").
				Return(&sdkkonnectops.GetEventGatewaySchemaRegistryResponse{SchemaRegistry: &sdkkonnectcomp.SchemaRegistry{Name: heldAs}}, nil)
		}, "spec.apiSpec.name"))

	t.Run("EventGatewayVirtualClusterPolicy", nameClashCase(
		func(t *testing.T, objName string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayVirtualClusterPolicy {
			p := clusterPolicy(t, objName, "orders", minute, inKonnect)
			policyOfVC(p)
			return p
		}, vc,
		func(sdk *sdkwrappermocks.MockSDKWrapper) {
			sdk.EventGatewayVirtualClusterPoliciesSDK.EXPECT().GetEventGatewayVirtualClusterClusterLevelPolicy(mock.Anything,
				sdkkonnectops.GetEventGatewayVirtualClusterClusterLevelPolicyRequest{GatewayID: "gw-id", VirtualClusterID: "vc-id", PolicyID: "newer-id"}).
				Return(&sdkkonnectops.GetEventGatewayVirtualClusterClusterLevelPolicyResponse{EventGatewayPolicy: &sdkkonnectcomp.EventGatewayPolicy{Name: new(heldAs)}}, nil)
		}, "policy name"))

	t.Run("EventGatewayVirtualClusterProducePolicy", nameClashCase(
		func(t *testing.T, objName string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy {
			p := producePolicy(t, objName, "orders", minute, inKonnect)
			policyOfVC(p)
			return p
		}, vc,
		func(sdk *sdkwrappermocks.MockSDKWrapper) {
			sdk.EventGatewayVirtualClusterProducePoliciesSDK.EXPECT().GetEventGatewayVirtualClusterProducePolicy(mock.Anything,
				sdkkonnectops.GetEventGatewayVirtualClusterProducePolicyRequest{GatewayID: "gw-id", VirtualClusterID: "vc-id", PolicyID: "newer-id"}).
				Return(&sdkkonnectops.GetEventGatewayVirtualClusterProducePolicyResponse{EventGatewayPolicy: &sdkkonnectcomp.EventGatewayPolicy{Name: new(heldAs)}}, nil)
		}, "policy name"))

	t.Run("EventGatewayVirtualClusterConsumePolicy", nameClashCase(
		func(t *testing.T, objName string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy {
			p := consumePolicy(t, objName, "orders", minute, inKonnect)
			policyOfVC(p)
			return p
		}, vc,
		func(sdk *sdkwrappermocks.MockSDKWrapper) {
			sdk.EventGatewayVirtualClusterConsumePoliciesSDK.EXPECT().GetEventGatewayVirtualClusterConsumePolicy(mock.Anything,
				sdkkonnectops.GetEventGatewayVirtualClusterConsumePolicyRequest{GatewayID: "gw-id", VirtualClusterID: "vc-id", PolicyID: "newer-id"}).
				Return(&sdkkonnectops.GetEventGatewayVirtualClusterConsumePolicyResponse{EventGatewayPolicy: &sdkkonnectcomp.EventGatewayPolicy{Name: new(heldAs)}}, nil)
		}, "policy name"))

	t.Run("EventGatewayListenerPolicy", nameClashCase(
		func(t *testing.T, objName string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayListenerPolicy {
			p := listenerPolicy(t, objName, "orders", minute, inKonnect)
			p.SetEventGatewayListenerID("listener-id")
			return p
		}, nil,
		func(sdk *sdkwrappermocks.MockSDKWrapper) {
			sdk.EventGatewayListenerPoliciesSDK.EXPECT().GetEventGatewayListenerPolicy(mock.Anything,
				sdkkonnectops.GetEventGatewayListenerPolicyRequest{GatewayID: "gw-id", ListenerID: "listener-id", PolicyID: "newer-id"}).
				Return(&sdkkonnectops.GetEventGatewayListenerPolicyResponse{EventGatewayListenerPolicy: &sdkkonnectcomp.EventGatewayListenerPolicy{Name: new(heldAs)}}, nil)
		}, "policy name"))
}

// nameClashCase returns the create and update cases of a kind: mk makes an
// object named orders, others are the other objects its checks need, and
// expect has the SDK return heldAs as the name Konnect holds of the object
// newer.
func nameClashCase[T constraints.SupportedKonnectEntityType, TEnt constraints.EntityType[T]](
	mk func(t *testing.T, objName string, minute int, inKonnect bool) TEnt,
	others func(t *testing.T) []client.Object,
	expect func(sdk *sdkwrappermocks.MockSDKWrapper),
	scope string,
) func(t *testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		objs := func(t *testing.T, older, newer TEnt) []client.Object {
			out := []client.Object{older, newer}
			if others != nil {
				out = append(out, others(t)...)
			}
			return out
		}
		refused := func(t *testing.T, obj TEnt, err error, recorder *countingRecorder) {
			t.Helper()
			require.True(t, IsNotSent(err), "%v", err)
			c, ok := k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, obj)
			require.True(t, ok)
			assert.Equal(t, metav1.ConditionFalse, c.Status)
			assert.Equal(t, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, c.Reason)
			assert.Contains(t, c.Message, "its "+scope+` "orders" is already the one of `)
			assert.Contains(t, c.Message, " default/older")
			assert.Zero(t, recorder.operations)
		}

		t.Run("create", func(t *testing.T) {
			t.Parallel()
			older, newer := mk(t, "older", 0, true), mk(t, "newer", 5, false)
			recorder := &countingRecorder{}
			// The mock fails the test on any call: nothing is read or sent.
			_, err := Create(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), newCheckClient(t, objs(t, older, newer)...), recorder, newer)
			refused(t, newer, err, recorder)
		})

		t.Run("update", func(t *testing.T) {
			t.Parallel()
			older, newer := mk(t, "older", 0, true), changed(mk(t, "newer", 5, true))
			sdk := sdkwrappermocks.NewMockSDKWrapperWithT(t)
			expect(sdk)
			recorder := &countingRecorder{}
			_, _, err := Update(t.Context(), sdk, time.Minute, newCheckClient(t, objs(t, older, newer)...), recorder, newer, nil)
			refused(t, newer, err, recorder)
		})
	}
}

// TestHeldName checks the name Konnect holds is read from an entity with a
// string name as from a policy with a *string one.
func TestHeldName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		get     func() (string, bool, error)
		want    string
		held    bool
		wantErr string
	}{
		{name: "string name", want: "orders", held: true, get: func() (string, bool, error) {
			return heldName(&sdkkonnectcomp.BackendCluster{Name: "orders"}, nil)
		}},
		{name: "*string name of a policy", want: "headers", held: true, get: func() (string, bool, error) {
			return heldName(&sdkkonnectcomp.EventGatewayPolicy{Name: new("headers")}, nil)
		}},
		{name: "*string name of a listener policy", want: "forward", held: true, get: func() (string, bool, error) {
			return heldName(&sdkkonnectcomp.EventGatewayListenerPolicy{Name: new("forward")}, nil)
		}},
		{name: "policy without a name", held: true, get: func() (string, bool, error) {
			return heldName(&sdkkonnectcomp.EventGatewayPolicy{}, nil)
		}},
		{name: "none held", get: func() (string, bool, error) {
			return heldName[sdkkonnectcomp.BackendCluster](nil, nil)
		}},
		{name: "read failed", wantErr: "unauthorized", get: func() (string, bool, error) {
			return heldName[sdkkonnectcomp.BackendCluster](nil, errors.New("unauthorized"))
		}},
		{name: "a type without a name", held: true, wantErr: "the name of *struct {} is unknown", get: func() (string, bool, error) {
			return heldName(&struct{}{}, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			name, held, err := tc.get()
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.want, name)
			assert.Equal(t, tc.held, held)
		})
	}
}

// TestSDKReaderNameOfAnotherKind checks a kind without a unique name is told
// apart, not read.
func TestSDKReaderNameOfAnotherKind(t *testing.T) {
	t.Parallel()
	_, _, err := sdkReader{sdkwrappermocks.NewMockSDKWrapperWithT(t)}.Name(t.Context(), &configurationv1alpha1.EventGatewayDataPlaneCertificate{})
	require.EqualError(t, err, "*v1alpha1.EventGatewayDataPlaneCertificate has no unique name")
}
