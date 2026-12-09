package ops

import (
	"context"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

type periodicPolicyChain interface {
	policyChainObject
	entityType
}

type periodicPolicyChainCase struct {
	newChain  func() periodicPolicyChain
	expectGet func(*sdkmocks.MockSDKWrapper, []string)
	expectPut func(*sdkmocks.MockSDKWrapper, []string)
	update    func(context.Context, *sdkmocks.MockSDKWrapper, client.Client, time.Duration) (ctrl.Result, error)
}

func listenerPeriodicCase() periodicPolicyChainCase {
	var chain *configurationv1alpha1.EventGatewayListenerPolicyChain
	return periodicPolicyChainCase{
		newChain: func() periodicPolicyChain {
			chain = &configurationv1alpha1.EventGatewayListenerPolicyChain{
				Name: "chain", Namespace: "default", UID: "uid", Generation: 1,
			}
			chain.SetGatewayID("gateway-id")
			chain.SetEventGatewayListenerID("listener-id")
			return chain
		},
		expectGet: func(sdk *sdkmocks.MockSDKWrapper, policies []string) {
			sdk.EventGatewayListenerPoliciesSDK.EXPECT().
				GetEventGatewayListenerPolicyChain(mock.Anything, "gateway-id", "listener-id").
				Return(&sdkkonnectops.GetEventGatewayListenerPolicyChainResponse{
					EventGatewayPolicyChainResponse: &sdkkonnectcomp.EventGatewayPolicyChainResponse{Policies: policies},
				}, nil).Once()
		},
		expectPut: func(sdk *sdkmocks.MockSDKWrapper, policies []string) {
			sdk.EventGatewayListenerPoliciesSDK.EXPECT().
				UpdateEventGatewayListenerPolicyChain(mock.Anything, mock.Anything).
				Return(&sdkkonnectops.UpdateEventGatewayListenerPolicyChainResponse{
					EventGatewayPolicyChainResponse: &sdkkonnectcomp.EventGatewayPolicyChainResponse{Policies: policies},
				}, nil).Once()
		},
		update: func(ctx context.Context, sdk *sdkmocks.MockSDKWrapper, cl client.Client, period time.Duration) (ctrl.Result, error) {
			res, _, err := Update(ctx, sdk, period, cl, &metricsmocks.MockRecorder{}, chain, nil)
			return res, err
		},
	}
}

func clusterPeriodicCase() periodicPolicyChainCase {
	var chain *configurationv1alpha1.EventGatewayVirtualClusterPolicyChain
	return periodicPolicyChainCase{
		newChain: func() periodicPolicyChain {
			chain = &configurationv1alpha1.EventGatewayVirtualClusterPolicyChain{
				Name: "chain", Namespace: "default", UID: "uid", Generation: 1,
			}
			chain.SetGatewayID("gateway-id")
			chain.SetVirtualClusterID("vc-id")
			return chain
		},
		expectGet: func(sdk *sdkmocks.MockSDKWrapper, policies []string) {
			sdk.EventGatewayVirtualClusterPoliciesSDK.EXPECT().
				GetEventGatewayVirtualClusterClusterLevelPolicyChain(mock.Anything, "gateway-id", "vc-id").
				Return(&sdkkonnectops.GetEventGatewayVirtualClusterClusterLevelPolicyChainResponse{
					EventGatewayPolicyChainResponse: &sdkkonnectcomp.EventGatewayPolicyChainResponse{Policies: policies},
				}, nil).Once()
		},
		expectPut: func(sdk *sdkmocks.MockSDKWrapper, policies []string) {
			sdk.EventGatewayVirtualClusterPoliciesSDK.EXPECT().
				UpdateEventGatewayVirtualClusterClusterLevelPolicyChain(mock.Anything, mock.Anything).
				Return(&sdkkonnectops.UpdateEventGatewayVirtualClusterClusterLevelPolicyChainResponse{
					EventGatewayPolicyChainResponse: &sdkkonnectcomp.EventGatewayPolicyChainResponse{Policies: policies},
				}, nil).Once()
		},
		update: func(ctx context.Context, sdk *sdkmocks.MockSDKWrapper, cl client.Client, period time.Duration) (ctrl.Result, error) {
			res, _, err := Update(ctx, sdk, period, cl, &metricsmocks.MockRecorder{}, chain, nil)
			return res, err
		},
	}
}

func producePeriodicCase() periodicPolicyChainCase {
	var chain *configurationv1alpha1.EventGatewayVirtualClusterProducePolicyChain
	return periodicPolicyChainCase{
		newChain: func() periodicPolicyChain {
			chain = &configurationv1alpha1.EventGatewayVirtualClusterProducePolicyChain{
				Name: "chain", Namespace: "default", UID: "uid", Generation: 1,
			}
			chain.SetGatewayID("gateway-id")
			chain.SetVirtualClusterID("vc-id")
			return chain
		},
		expectGet: func(sdk *sdkmocks.MockSDKWrapper, policies []string) {
			sdk.EventGatewayVirtualClusterProducePoliciesSDK.EXPECT().
				GetEventGatewayVirtualClusterProducePolicyChain(mock.Anything, "gateway-id", "vc-id").
				Return(&sdkkonnectops.GetEventGatewayVirtualClusterProducePolicyChainResponse{
					EventGatewayPolicyChainResponse: &sdkkonnectcomp.EventGatewayPolicyChainResponse{Policies: policies},
				}, nil).Once()
		},
		expectPut: func(sdk *sdkmocks.MockSDKWrapper, policies []string) {
			sdk.EventGatewayVirtualClusterProducePoliciesSDK.EXPECT().
				UpdateEventGatewayVirtualClusterProducePolicyChain(mock.Anything, mock.Anything).
				Return(&sdkkonnectops.UpdateEventGatewayVirtualClusterProducePolicyChainResponse{
					EventGatewayPolicyChainResponse: &sdkkonnectcomp.EventGatewayPolicyChainResponse{Policies: policies},
				}, nil).Once()
		},
		update: func(ctx context.Context, sdk *sdkmocks.MockSDKWrapper, cl client.Client, period time.Duration) (ctrl.Result, error) {
			res, _, err := Update(ctx, sdk, period, cl, &metricsmocks.MockRecorder{}, chain, nil)
			return res, err
		},
	}
}

func consumePeriodicCase() periodicPolicyChainCase {
	var chain *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChain
	return periodicPolicyChainCase{
		newChain: func() periodicPolicyChain {
			chain = &configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChain{
				Name: "chain", Namespace: "default", UID: "uid", Generation: 1,
			}
			chain.SetGatewayID("gateway-id")
			chain.SetVirtualClusterID("vc-id")
			return chain
		},
		expectGet: func(sdk *sdkmocks.MockSDKWrapper, policies []string) {
			sdk.EventGatewayVirtualClusterConsumePoliciesSDK.EXPECT().
				GetEventGatewayVirtualClusterConsumePolicyChain(mock.Anything, "gateway-id", "vc-id").
				Return(&sdkkonnectops.GetEventGatewayVirtualClusterConsumePolicyChainResponse{
					EventGatewayPolicyChainResponse: &sdkkonnectcomp.EventGatewayPolicyChainResponse{Policies: policies},
				}, nil).Once()
		},
		expectPut: func(sdk *sdkmocks.MockSDKWrapper, policies []string) {
			sdk.EventGatewayVirtualClusterConsumePoliciesSDK.EXPECT().
				UpdateEventGatewayVirtualClusterConsumePolicyChain(mock.Anything, mock.Anything).
				Return(&sdkkonnectops.UpdateEventGatewayVirtualClusterConsumePolicyChainResponse{
					EventGatewayPolicyChainResponse: &sdkkonnectcomp.EventGatewayPolicyChainResponse{Policies: policies},
				}, nil).Once()
		},
		update: func(ctx context.Context, sdk *sdkmocks.MockSDKWrapper, cl client.Client, period time.Duration) (ctrl.Result, error) {
			res, _, err := Update(ctx, sdk, period, cl, &metricsmocks.MockRecorder{}, chain, nil)
			return res, err
		},
	}
}

// TestPolicyChainsSkipUnchangedPeriodicWrites verifies that a policy chain whose
// complete remote order already matches the desired one only sends a GET after
// the sync period, keeps Programmed without a status write, and requeues for the
// next period. A remote drift is still sent.
func TestPolicyChainsSkipUnchangedPeriodicWrites(t *testing.T) {
	t.Parallel()
	desired := []string{"first", "second"}
	for name, newCase := range map[string]func() periodicPolicyChainCase{
		"listener": listenerPeriodicCase,
		"cluster":  clusterPeriodicCase,
		"produce":  producePeriodicCase,
		"consume":  consumePeriodicCase,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			t.Run("unchanged after sync period", func(t *testing.T) {
				t.Parallel()
				tc := newCase()
				chain := tc.newChain()
				SetKonnectEntityProgrammedConditionTrue(chain)
				programmed := apimeta.FindStatusCondition(chain.GetConditions(), "Programmed")
				require.NotNil(t, programmed)
				old := metav1.NewTime(time.Now().Add(-2 * time.Hour))
				programmed.LastTransitionTime = old

				sdk := sdkmocks.NewMockSDKWrapperWithT(t)
				tc.expectGet(sdk, desired)
				cl := fake.NewClientBuilder().WithScheme(scheme.Get()).Build()
				res, err := tc.update(WithResolvedPolicyChainIDs(t.Context(), chain, desired), sdk, cl, time.Hour)

				require.NoError(t, err)
				require.Equal(t, time.Hour, res.RequeueAfter)
				require.Equal(t, old, apimeta.FindStatusCondition(chain.GetConditions(), "Programmed").LastTransitionTime,
					"an unchanged GET-only check must not refresh Programmed")
			})
			t.Run("drift after sync period", func(t *testing.T) {
				t.Parallel()
				tc := newCase()
				chain := tc.newChain()
				SetKonnectEntityProgrammedConditionTrue(chain)
				programmed := apimeta.FindStatusCondition(chain.GetConditions(), "Programmed")
				require.NotNil(t, programmed)
				old := metav1.NewTime(time.Now().Add(-2 * time.Hour))
				programmed.LastTransitionTime = old

				sdk := sdkmocks.NewMockSDKWrapperWithT(t)
				tc.expectGet(sdk, []string{"second", "first"})
				tc.expectPut(sdk, desired)
				cl := fake.NewClientBuilder().WithScheme(scheme.Get()).Build()
				res, err := tc.update(WithResolvedPolicyChainIDs(t.Context(), chain, desired), sdk, cl, time.Hour)

				require.NoError(t, err)
				require.True(t, res.IsZero())
				require.True(t, apimeta.FindStatusCondition(chain.GetConditions(), "Programmed").
					LastTransitionTime.After(old.Time), "a real write must refresh Programmed")
			})
		})
	}
}
