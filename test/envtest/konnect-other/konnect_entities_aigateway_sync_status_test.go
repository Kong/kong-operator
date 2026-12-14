package konnectother

import (
	"context"
	"sync"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/controller/konnect"
	"github.com/kong/kong-operator/v2/controller/konnect/ops"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/consts"
	"github.com/kong/kong-operator/v2/test/helpers/asserts"
	"github.com/kong/kong-operator/v2/test/helpers/deploy"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

// fakeKonnectAIGatewayConsumerGroupConnector emulates the Konnect AI Gateway
// consumer group API for the sync state test.
type fakeKonnectAIGatewayConsumerGroupConnector struct {
	mu      sync.Mutex
	stored  sdkkonnectcomp.AIGatewayConsumerGroup
	gets    int
	updates int
}

func (f *fakeKonnectAIGatewayConsumerGroupConnector) expect(t *testing.T, sdk *sdkmocks.MockSDKWrapper) {
	t.Helper()

	sdk.AIGatewayConsumerGroupsSDK.EXPECT().UpdateAiGatewayConsumerGroup(mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, req sdkkonnectops.UpdateAiGatewayConsumerGroupRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpdateAiGatewayConsumerGroupResponse, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.updates++
			f.stored = sdkkonnectcomp.AIGatewayConsumerGroup{
				ID:          req.ConsumerGroupIDOrName,
				Name:        req.UpdateAIGatewayConsumerGroupRequest.Name,
				DisplayName: req.UpdateAIGatewayConsumerGroupRequest.DisplayName,
				Labels:      req.UpdateAIGatewayConsumerGroupRequest.Labels,
				UpdatedAt:   time.Unix(int64(f.updates), 0),
			}
			return &sdkkonnectops.UpdateAiGatewayConsumerGroupResponse{AIGatewayConsumerGroup: new(f.stored)}, nil
		},
	).Maybe()

	sdk.AIGatewayConsumerGroupsSDK.EXPECT().GetAiGatewayConsumerGroup(mock.Anything, mock.Anything, mock.Anything).RunAndReturn(
		func(context.Context, string, string, ...sdkkonnectops.Option) (*sdkkonnectops.GetAiGatewayConsumerGroupResponse, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.gets++
			stored := f.stored
			return &sdkkonnectops.GetAiGatewayConsumerGroupResponse{AIGatewayConsumerGroup: new(stored)}, nil
		},
	).Maybe()
}

func (f *fakeKonnectAIGatewayConsumerGroupConnector) calls() (gets, updates int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gets, f.updates
}

func (f *fakeKonnectAIGatewayConsumerGroupConnector) setDisplayName(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stored.DisplayName = name
}

// TestAIGatewayConsumerGroupSyncStatusPersistsAcrossRestart verifies that a new
// tracker (as after a restart or leader change) uses the persisted status.sync
// to verify an unchanged AI Gateway entity with a GET instead of sending a PUT.
func TestAIGatewayConsumerGroupSyncStatusPersistsAcrossRestart(t *testing.T) {
	t.Parallel()
	ctx, cancel := envtest.Context(t, t.Context())
	defer cancel()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))

	seed := client.NewNamespacedClient(envtest.NewControllerClient(t, scheme.Get(), cfg), ns.Name)

	const (
		gatewayID     = "ai-gateway-sync-status"
		consumerGroup = "consumer-group-sync-status"
		consumerID    = "consumer-group-sync-status-id"
	)

	apiAuth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, seed)
	gateway := deploy.KonnectAIGateway(t, ctx, seed, apiAuth)
	updateKonnectAIGatewayStatusWithProgrammed(t, ctx, seed, gateway, gatewayID)

	entity := &aiconfigurationv1alpha1.AIGatewayConsumerGroup{
		Name:      consumerGroup,
		Namespace: ns.Name,
		Spec: aiconfigurationv1alpha1.AIGatewayConsumerGroupSpec{
			AIGatewayRef: aiconfigurationv1alpha1.AIGatewayRef{
				NamespacedRef: &commonv1alpha1.NamespacedRef{Name: gateway.Name},
			},
			APISpec: aiconfigurationv1alpha1.AIGatewayConsumerGroupAPISpec{
				Name:        aiconfigurationv1alpha1.AIGatewayEntityIdentifier(consumerGroup),
				DisplayName: "Consumer group",
			},
		},
	}
	require.NoError(t, seed.Create(ctx, entity))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		if !assert.NoError(c, seed.Get(ctx, client.ObjectKeyFromObject(entity), entity)) {
			return
		}
		entity.Status.KonnectEntityStatus = konnectv1alpha2.KonnectEntityStatus{
			ID:        consumerID,
			ServerURL: sdkmocks.SDKServerURL,
			OrgID:     "org-id",
		}
		entity.Status.GatewayID = &aiconfigurationv1alpha1.KonnectEntityRef{ID: gatewayID}
		entity.Status.Conditions = []metav1.Condition{
			envtest.ProgrammedCondition(entity.GetGeneration()),
		}
		assert.NoError(c, seed.Status().Update(ctx, entity))
	}, consts.WaitTime, consts.TickTime)

	factory := sdkmocks.NewMockSDKFactory(t)
	connector := &fakeKonnectAIGatewayConsumerGroupConnector{}
	connector.expect(t, factory.SDK)
	factory.SDK.AIGatewayNodesSDK.EXPECT().
		GetAiGatewayExpectedConfigVersion(mock.Anything, gatewayID).
		Return(&sdkkonnectops.GetAiGatewayExpectedConfigVersionResponse{
			AIGatewayExpectedConfigVersion: &sdkkonnectcomp.AIGatewayExpectedConfigVersion{
				ExpectedConfigVersion: "1",
			},
		}, nil).
		Maybe()

	startManager := func(t *testing.T, tracker *ops.ConfigVersionTracker) {
		t.Helper()
		mgrCtx, mgrCancel := context.WithCancel(ctx)
		mgr, logs := envtest.NewManager(t, mgrCtx, cfg, scheme.Get())
		envtest.StartReconcilers(mgrCtx, t, mgr, logs,
			konnect.NewKonnectEntityReconciler(
				factory, logging.DevelopmentMode, mgr.GetClient(),
				konnect.WithKonnectEntitySyncPeriod[aiconfigurationv1alpha1.AIGatewayConsumerGroup](0),
				konnect.WithMetricRecorder[aiconfigurationv1alpha1.AIGatewayConsumerGroup](&metricsmocks.MockRecorder{}),
				konnect.WithConfigVersionTracker[aiconfigurationv1alpha1.AIGatewayConsumerGroup](tracker),
			),
		)
		t.Cleanup(mgrCancel)
	}

	waitForSyncStatus := func(t *testing.T) *aiconfigurationv1alpha1.AIGatewayConsumerGroup {
		t.Helper()
		var got aiconfigurationv1alpha1.AIGatewayConsumerGroup
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			if !assert.NoError(c, seed.Get(ctx, k8stypes.NamespacedName{Name: entity.Name, Namespace: ns.Name}, &got)) {
				return
			}
			assert.NotNil(c, got.GetSyncStatus(), "sync status must be persisted after a PUT")
		}, consts.WaitTime, consts.TickTime)
		return &got
	}

	t.Run("first reconcile sends and persists the sync state", func(t *testing.T) {
		startManager(t, ops.NewConfigVersionTracker(consts.KonnectInfiniteSyncTime, 0))

		waitForSyncStatus(t)
		_, updates := connector.calls()
		assert.GreaterOrEqual(t, updates, 1)
	})

	t.Run("restart with matching representation verifies without a PUT", func(t *testing.T) {
		getsBefore, updatesBefore := connector.calls()
		before := *waitForSyncStatus(t).GetSyncStatus()

		startManager(t, ops.NewConfigVersionTracker(consts.KonnectInfiniteSyncTime, 0))

		require.EventuallyWithT(t, func(c *assert.CollectT) {
			gets, _ := connector.calls()
			assert.Greater(c, gets, getsBefore, "the restarted tracker must GET-verify the entity")
		}, consts.WaitTime, consts.TickTime)
		// The GET alone is not enough: wait long enough for a would-be PUT to
		// follow it, so a regression cannot pass between the GET and the check.
		asserts.Never(t, func(context.Context) bool {
			_, updates := connector.calls()
			return updates != updatesBefore
		}, 2*time.Second, 100*time.Millisecond, "no PUT must be sent when the representation matches")

		after := waitForSyncStatus(t).GetSyncStatus()
		require.NotNil(t, after)
		assert.Equal(t, before, *after, "a GET verification must not rewrite status.sync")
	})

	t.Run("restart with a drifted representation sends a PUT", func(t *testing.T) {
		getsBefore, updatesBefore := connector.calls()
		connector.setDisplayName("changed in Konnect")

		startManager(t, ops.NewConfigVersionTracker(consts.KonnectInfiniteSyncTime, 0))

		require.EventuallyWithT(t, func(c *assert.CollectT) {
			gets, updates := connector.calls()
			assert.Greater(c, gets, getsBefore, "the restarted tracker must GET-verify the entity")
			assert.Greater(c, updates, updatesBefore, "a drifted representation must be sent")
		}, consts.WaitTime, consts.TickTime)
	})
}
