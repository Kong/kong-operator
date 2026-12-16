package ops

import (
	"context"
	"slices"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/Kong/sdk-konnect-go/test/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

const testAIGatewayID = "aigw-1"

// fakeAIGatewayConsumers stores the consumer and its consumer group membership
// like Konnect does, and counts the requests.
type fakeAIGatewayConsumers struct {
	sdk        *mocks.MockAIGatewayConsumersSDK
	stored     *sdkkonnectcomp.AIGatewayConsumer
	groups     []string
	updatedAt  time.Time
	gets       int
	updates    int
	groupLists int
	groupPuts  int
}

func newFakeAIGatewayConsumers(t *testing.T) *fakeAIGatewayConsumers {
	f := &fakeAIGatewayConsumers{sdk: mocks.NewMockAIGatewayConsumersSDK(t), updatedAt: time.Unix(1_700_000_000, 0)}
	f.sdk.EXPECT().UpdateAiGatewayConsumer(mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, req sdkkonnectops.UpdateAiGatewayConsumerRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpdateAiGatewayConsumerResponse, error) {
			f.updates++
			// updated_at changes on every write and is part of the representation
			// hash, like Konnect returns it on the update response and on GET.
			f.updatedAt = f.updatedAt.Add(time.Second)
			body := req.UpdateAIGatewayConsumerRequest
			f.stored = &sdkkonnectcomp.AIGatewayConsumer{
				ID:          req.ConsumerIDOrName,
				Name:        body.Name,
				DisplayName: body.DisplayName,
				Type:        sdkkonnectcomp.AIGatewayConsumerType(body.Type),
				CustomID:    body.CustomID,
				Labels:      body.Labels,
				UpdatedAt:   f.updatedAt,
			}
			return &sdkkonnectops.UpdateAiGatewayConsumerResponse{AIGatewayConsumer: new(*f.stored)}, nil
		},
	).Maybe()
	f.sdk.EXPECT().GetAiGatewayConsumer(mock.Anything, testAIGatewayID, mock.Anything).RunAndReturn(
		func(context.Context, string, string, ...sdkkonnectops.Option) (*sdkkonnectops.GetAiGatewayConsumerResponse, error) {
			f.gets++
			return &sdkkonnectops.GetAiGatewayConsumerResponse{AIGatewayConsumer: new(*f.stored)}, nil
		},
	).Maybe()
	f.sdk.EXPECT().UpdateAiGatewayConsumerGroupsForConsumer(mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, req sdkkonnectops.UpdateAiGatewayConsumerGroupsForConsumerRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpdateAiGatewayConsumerGroupsForConsumerResponse, error) {
			f.groupPuts++
			f.groups = slices.Clone(req.RequestBody.ConsumerGroups)
			return &sdkkonnectops.UpdateAiGatewayConsumerGroupsForConsumerResponse{}, nil
		},
	).Maybe()
	f.sdk.EXPECT().ListAiGatewayConsumerGroupsForConsumer(mock.Anything, mock.Anything).RunAndReturn(
		func(context.Context, sdkkonnectops.ListAiGatewayConsumerGroupsForConsumerRequest, ...sdkkonnectops.Option) (*sdkkonnectops.ListAiGatewayConsumerGroupsForConsumerResponse, error) {
			f.groupLists++
			data := make([]sdkkonnectcomp.AIGatewayConsumerGroup, 0, len(f.groups))
			for _, name := range f.groups {
				data = append(data, sdkkonnectcomp.AIGatewayConsumerGroup{Name: name})
			}
			return &sdkkonnectops.ListAiGatewayConsumerGroupsForConsumerResponse{
				ListAIGatewayConsumerGroupsResponse: &sdkkonnectcomp.ListAIGatewayConsumerGroupsResponse{Data: data},
			}, nil
		},
	).Maybe()
	return f
}

type aiGatewayConsumerCalls struct {
	gets, updates, groupLists, groupPuts int
}

func (f *fakeAIGatewayConsumers) calls() aiGatewayConsumerCalls {
	c := aiGatewayConsumerCalls{gets: f.gets, updates: f.updates, groupLists: f.groupLists, groupPuts: f.groupPuts}
	f.gets, f.updates, f.groupLists, f.groupPuts = 0, 0, 0, 0
	return c
}

func newTestAIGatewayConsumerGroup(name, konnectName string) *aiconfigurationv1alpha1.AIGatewayConsumerGroup {
	group := &aiconfigurationv1alpha1.AIGatewayConsumerGroup{
		Name:      name,
		Namespace: "default",
	}
	group.Spec.APISpec.Name = aiconfigurationv1alpha1.AIGatewayEntityIdentifier(konnectName)
	group.SetKonnectID(name + "-konnect-id")
	return group
}

// aiGatewayConsumerSync runs updates of an AIGatewayConsumer and, like the
// reconciler, writes the sync state an update produced to the consumer status.
type aiGatewayConsumerSync struct {
	t         *testing.T
	opts      *SyncOptions
	consumers *fakeAIGatewayConsumers
	cl        client.Client
	consumer  *aiconfigurationv1alpha1.AIGatewayConsumer
}

func newAIGatewayConsumerSync(t *testing.T) *aiGatewayConsumerSync {
	consumer := testGeneratedAIGatewayConsumerForSDKOps()
	consumer.UID = k8stypes.UID("consumer-uid")
	consumer.SetGatewayID(testAIGatewayID)
	consumer.SetKonnectID("consumer-konnect-id")
	consumer.Spec.ConsumerGroups = []aiconfigurationv1alpha1.AIGatewayConsumerGroupRef{{Name: "group-b"}, {Name: "group-a"}}
	cl := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(
		newTestAIGatewayConsumerGroup("group-a", "konnect-group-a"),
		newTestAIGatewayConsumerGroup("group-b", "konnect-group-b"),
	).Build()
	return &aiGatewayConsumerSync{
		t:         t,
		opts:      testSyncOptions(),
		consumers: newFakeAIGatewayConsumers(t),
		cl:        cl,
		consumer:  consumer,
	}
}

func (s *aiGatewayConsumerSync) plan(periodic bool) *syncPlan {
	return newSyncPlan(
		s.opts, s.consumer.GetUID(), AIGatewayWriteScope(testAIGatewayID), periodic, s.consumer.GetSyncStatus(), false,
	)
}

// update runs an update, writes the sync state it produced to the status, and
// returns the plan and the requests it made.
func (s *aiGatewayConsumerSync) update(periodic bool) (*syncPlan, aiGatewayConsumerCalls) {
	s.t.Helper()
	g := s.plan(periodic)
	require.NoError(s.t, updateAIGatewayConsumer(s.t.Context(), s.cl, s.consumers.sdk, g, s.consumer))
	if g.pendingStatusWrite() {
		s.consumer.SetSyncStatus(g.pendingStatus())
	}
	return g, s.consumers.calls()
}

// makeDueForDriftCheck moves the last verification of the consumer out of its drift window.
func (s *aiGatewayConsumerSync) makeDueForDriftCheck() {
	sync := s.consumer.GetSyncStatus()
	require.NotNil(s.t, sync, "the consumer must have been sent before")
	sync.LastVerifiedAt = verifiedAgo(testDriftCheckPeriod + testDriftCheckPeriod/10)
}

func TestSyncPlanAIGatewayConsumer(t *testing.T) {
	t.Run("first update sends the consumer, its membership, and persists the sync state", func(t *testing.T) {
		s := newAIGatewayConsumerSync(t)
		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, aiGatewayConsumerCalls{updates: 1, groupPuts: 1}, calls)
		assert.Equal(t, []string{"konnect-group-b", "konnect-group-a"}, s.consumers.groups)
		sync := s.consumer.GetSyncStatus()
		require.NotNil(t, sync, "the sync state of an AI Gateway entity is persisted in status")
		assert.Equal(t, SyncHashVersion, sync.HashVersion)
		assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, sync.PayloadHash)
		assert.NotNil(t, sync.LastVerifiedAt)
	})

	t.Run("unchanged periodic update is skipped without any request", func(t *testing.T) {
		s := newAIGatewayConsumerSync(t)
		s.update(true)

		for range 2 {
			g, calls := s.update(true)
			assert.Equal(t, syncOutcomeSkipped, g.outcome)
			assert.Equal(t, aiGatewayConsumerCalls{}, calls)
		}
	})

	t.Run("non periodic update always sends", func(t *testing.T) {
		s := newAIGatewayConsumerSync(t)
		s.update(true)
		g, calls := s.update(false)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, aiGatewayConsumerCalls{updates: 1, groupPuts: 1}, calls)
	})

	t.Run("drift check of an unchanged consumer makes no write", func(t *testing.T) {
		s := newAIGatewayConsumerSync(t)
		s.update(true)
		s.makeDueForDriftCheck()

		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeVerified, g.outcome)
		assert.Equal(t, aiGatewayConsumerCalls{gets: 1, groupLists: 1}, calls)
	})

	t.Run("external change of the consumer sends it again", func(t *testing.T) {
		s := newAIGatewayConsumerSync(t)
		s.update(true)
		s.consumers.stored.DisplayName = "changed in Konnect"
		s.makeDueForDriftCheck()

		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, aiGatewayConsumerCalls{gets: 1, updates: 1, groupPuts: 1}, calls)
		assert.Equal(t, "test-value", s.consumers.stored.DisplayName)
	})

	t.Run("external change of only updated_at sends it again", func(t *testing.T) {
		s := newAIGatewayConsumerSync(t)
		s.update(true)
		// A write-only secret field changes in Konnect but is not returned by the
		// GET. The changed updated_at is what makes the change visible.
		s.consumers.stored.UpdatedAt = s.consumers.updatedAt.Add(time.Second)
		s.makeDueForDriftCheck()

		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, aiGatewayConsumerCalls{gets: 1, updates: 1, groupPuts: 1}, calls)
	})

	t.Run("external change of the membership is reverted without sending the consumer", func(t *testing.T) {
		s := newAIGatewayConsumerSync(t)
		s.update(true)
		s.consumers.groups = []string{"konnect-group-a"}
		s.makeDueForDriftCheck()

		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeVerified, g.outcome)
		assert.Equal(t, aiGatewayConsumerCalls{gets: 1, groupLists: 1, groupPuts: 1}, calls)
		assert.ElementsMatch(t, []string{"konnect-group-a", "konnect-group-b"}, s.consumers.groups)
	})

	t.Run("a group referenced twice is not rewritten at every verification", func(t *testing.T) {
		s := newAIGatewayConsumerSync(t)
		s.consumer.Spec.ConsumerGroups = append(s.consumer.Spec.ConsumerGroups, aiconfigurationv1alpha1.AIGatewayConsumerGroupRef{Name: "group-a"})
		s.update(true)
		s.makeDueForDriftCheck()

		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeVerified, g.outcome)
		assert.Equal(t, aiGatewayConsumerCalls{gets: 1, groupLists: 1}, calls, "the membership is already in sync")
	})

	t.Run("a referenced group becoming available sends the consumer again", func(t *testing.T) {
		s := newAIGatewayConsumerSync(t)
		s.consumer.Spec.ConsumerGroups = append(s.consumer.Spec.ConsumerGroups, aiconfigurationv1alpha1.AIGatewayConsumerGroupRef{Name: "group-c"})
		g := s.plan(true)
		err := updateAIGatewayConsumer(t.Context(), s.cl, s.consumers.sdk, g, s.consumer)
		require.Error(t, err, "an invalid reference is reported")
		assert.Nil(t, s.consumer.GetSyncStatus(), "a failed membership must not be recorded")
		s.consumers.calls()

		require.NoError(t, s.cl.Create(t.Context(), newTestAIGatewayConsumerGroup("group-c", "konnect-group-c")))
		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, aiGatewayConsumerCalls{updates: 1, groupPuts: 1}, calls)
		assert.Contains(t, s.consumers.groups, "konnect-group-c")
	})
}

func TestSyncPlanAIGatewayScope(t *testing.T) {
	assert.Equal(t, "ai-gateways/aigw-1", AIGatewayWriteScope("aigw-1"))
	assert.Equal(t, "event-gateways/eg-1", EventGatewayWriteScope("eg-1"))

	// An AI Gateway and a control plane with the same ID are separate config
	// scopes, so the scope is part of the payload hash.
	uid := k8stypes.UID("uid")
	payload := "payload"
	aiHash, err := entityPayloadHash(syncHasher{}, AIGatewayWriteScope(testAIGatewayID), "id", payload)
	require.NoError(t, err)
	cpHash, err := entityPayloadHash(syncHasher{}, testAIGatewayID, "id", payload)
	require.NoError(t, err)
	assert.NotEqual(t, aiHash, cpHash)

	assert.Nil(t, newSyncPlan(testSyncOptions(), uid, "", true, nil, false), "an entity without a scope is always sent")
	assert.Nil(t, newSyncPlan(testSyncOptions(), "", AIGatewayWriteScope(testAIGatewayID), true, nil, false),
		"an entity without a UID is always sent")
}

func TestUpdateSkipsPeriodicUpdateOfUnchangedAIGatewayEntity(t *testing.T) {
	sdk := sdkmocks.NewMockSDKWrapperWithT(t)
	s := newAIGatewayConsumerSync(t)
	sdk.AIGatewayConsumersSDK = s.consumers.sdk
	consumer := s.consumer
	syncPeriod := time.Minute

	_, err := Update(t.Context(), sdk, syncPeriod, s.cl, &metricsmocks.MockRecorder{}, consumer, s.opts)
	require.NoError(t, err)
	assert.Equal(t, aiGatewayConsumerCalls{updates: 1, groupPuts: 1}, s.consumers.calls())
	require.NotNil(t, consumer.GetSyncStatus(), "the sync state must be persisted in status")

	programmed, ok := findCondition(consumer.Status.Conditions, konnectv1alpha1.KonnectEntityProgrammedConditionType)
	require.True(t, ok)
	lastUpdate := metav1.NewTime(time.Now().Add(-2 * syncPeriod).Truncate(time.Second))
	setConditionTime(consumer, konnectv1alpha1.KonnectEntityProgrammedConditionType, lastUpdate)
	programmed.LastTransitionTime = lastUpdate

	res, err := Update(t.Context(), sdk, syncPeriod, s.cl, &metricsmocks.MockRecorder{}, consumer, s.opts)
	require.NoError(t, err)
	assert.Equal(t, syncPeriod, res.RequeueAfter)
	assert.Equal(t, aiGatewayConsumerCalls{}, s.consumers.calls())
	after, ok := findCondition(consumer.Status.Conditions, konnectv1alpha1.KonnectEntityProgrammedConditionType)
	require.True(t, ok)
	assert.Equal(t, programmed, after, "a skipped update must not touch the Programmed condition")

	consumer.Generation++
	_, err = Update(t.Context(), sdk, syncPeriod, s.cl, &metricsmocks.MockRecorder{}, consumer, s.opts)
	require.NoError(t, err)
	assert.Equal(t, aiGatewayConsumerCalls{updates: 1, groupPuts: 1}, s.consumers.calls(), "a generation change is sent")
}

// TestSecretBearingSyncEntities checks which entities are hashed with a key
// before their hashes are persisted in status.
func TestSecretBearingSyncEntities(t *testing.T) {
	for _, tc := range []struct {
		entity        any
		hasSecretData bool
	}{
		{&aiconfigurationv1alpha1.AIGatewayAgent{}, true},
		{&aiconfigurationv1alpha1.AIGatewayAuthStrategy{}, true},
		{&aiconfigurationv1alpha1.AIGatewayVault{}, true},
		{&aiconfigurationv1alpha1.AIGatewayDatastore{}, true},
		{&aiconfigurationv1alpha1.AIGatewayModelProvider{}, true},
		{&aiconfigurationv1alpha1.AIGatewayConsumer{}, false},
		{&aiconfigurationv1alpha1.AIGatewayConsumerGroup{}, false},
		{&aiconfigurationv1alpha1.AIGatewaySNI{}, false},
		{&configurationv1alpha1.EventGatewaySchemaRegistry{}, true},
		{&configurationv1alpha1.EventGatewayListener{}, false},
		{&configurationv1alpha1.EventGatewayVirtualCluster{}, false},
		{&configurationv1alpha1.KongService{}, false},
	} {
		assert.Equal(t, tc.hasSecretData, isSecretBearingSyncEntity(tc.entity), "%T", tc.entity)
	}
}

func findCondition(conditions []metav1.Condition, conditionType string) (metav1.Condition, bool) {
	for _, c := range conditions {
		if c.Type == conditionType {
			return c, true
		}
	}
	return metav1.Condition{}, false
}

func setConditionTime(obj *aiconfigurationv1alpha1.AIGatewayConsumer, conditionType string, at metav1.Time) {
	for i := range obj.Status.Conditions {
		if obj.Status.Conditions[i].Type == conditionType {
			obj.Status.Conditions[i].LastTransitionTime = at
		}
	}
}
