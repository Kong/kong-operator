package ops

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	sdkkonnecterrs "github.com/Kong/sdk-konnect-go/models/sdkerrors"
	"github.com/Kong/sdk-konnect-go/test/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	configurationv1 "github.com/kong/kong-operator/v2/api/configuration/v1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	configurationv1beta1 "github.com/kong/kong-operator/v2/api/configuration/v1beta1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

const (
	testCPID             = "cp-1"
	testDriftCheckPeriod = time.Hour
)

// testSyncOptions returns the options of plans whose drift window is one hour long.
func testSyncOptions() *SyncOptions {
	return &SyncOptions{DriftCheckPeriod: testDriftCheckPeriod}
}

// verifiedAgo returns a verification time the given duration ago.
func verifiedAgo(d time.Duration) *metav1.Time {
	return &metav1.Time{Time: time.Now().Add(-d)}
}

// rateLimitedError returns a Konnect 429 error carrying the given Retry-After.
func rateLimitedError(retryAfter time.Duration) error {
	return &sdkkonnecterrs.SDKError{
		StatusCode: http.StatusTooManyRequests,
		Message:    "rate limited",
		RawResponse: &http.Response{
			Header: http.Header{
				"Retry-After": []string{strconv.FormatInt(int64(retryAfter/time.Second), 10)},
			},
		},
	}
}

// fakeKonnectServices stores the service last upserted and returns it on get, with an updated_at
// timestamp that changes on every upsert.
type fakeKonnectServices struct {
	sdk       *mocks.MockServicesSDK
	stored    *sdkkonnectcomp.Service
	getErr    error
	upsertErr error
	updatedAt int64
	gets      int
	upserts   int
}

func newFakeKonnectServices(t *testing.T) *fakeKonnectServices {
	f := &fakeKonnectServices{sdk: mocks.NewMockServicesSDK(t)}
	f.sdk.EXPECT().UpsertService(mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, req sdkkonnectops.UpsertServiceRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpsertServiceResponse, error) {
			f.upserts++
			if f.upsertErr != nil {
				return nil, f.upsertErr
			}
			f.updatedAt++
			f.stored = &sdkkonnectcomp.Service{
				ID:        new(req.ServiceID),
				Name:      req.ServiceRequest.ServiceWithHost.Name,
				Host:      req.ServiceRequest.ServiceWithHost.Host,
				UpdatedAt: new(f.updatedAt),
			}
			return &sdkkonnectops.UpsertServiceResponse{Service: new(*f.stored)}, nil
		},
	).Maybe()
	f.sdk.EXPECT().GetService(mock.Anything, mock.Anything).RunAndReturn(
		func(context.Context, sdkkonnectops.GetServiceRequest, ...sdkkonnectops.Option) (*sdkkonnectops.GetServiceResponse, error) {
			f.gets++
			if f.getErr != nil {
				return nil, f.getErr
			}
			if f.stored == nil {
				return nil, &sdkkonnecterrs.NotFoundError{Status: http.StatusNotFound}
			}
			return &sdkkonnectops.GetServiceResponse{Service: new(*f.stored)}, nil
		},
	).Maybe()
	return f
}

// syncCalls counts the GET and PUT requests of the updates since the last call.
type syncCalls struct {
	gets    int
	upserts int
}

func (f *fakeKonnectServices) calls() syncCalls {
	calls := syncCalls{gets: f.gets, upserts: f.upserts}
	f.gets, f.upserts = 0, 0
	return calls
}

func newTestKongService() *configurationv1alpha1.KongService {
	svc := &configurationv1alpha1.KongService{
		Name:      "svc",
		Namespace: "default",
		UID:       k8stypes.UID("svc-uid"),
		Spec: configurationv1alpha1.KongServiceSpec{
			KongServiceAPISpec: configurationv1alpha1.KongServiceAPISpec{
				Name: new("svc"),
				Host: "example.com",
			},
		},
		Status: configurationv1alpha1.KongServiceStatus{
			Konnect: &konnectv1alpha2.KonnectEntityStatusWithControlPlaneAndCertificateAndCACertificatesRefs{
				ControlPlaneID: testCPID,
			},
		},
	}
	svc.SetKonnectID("svc-konnect-id")
	return svc
}

// serviceSync runs updates of a KongService and, like the reconciler, writes the
// sync state an update produced to the service status.
type serviceSync struct {
	t        *testing.T
	opts     *SyncOptions
	services *fakeKonnectServices
	svc      *configurationv1alpha1.KongService
}

func newServiceSync(t *testing.T) *serviceSync {
	return &serviceSync{
		t:        t,
		opts:     testSyncOptions(),
		services: newFakeKonnectServices(t),
		svc:      newTestKongService(),
	}
}

// update runs an update and returns its plan and the calls it made.
func (s *serviceSync) update(periodic bool) (*syncPlan, syncCalls) {
	s.t.Helper()
	g := newSyncPlan(s.opts, s.svc.GetUID(), testCPID, periodic, s.svc.GetSyncStatus(), false)
	err := updateService(s.t.Context(), s.services.sdk, g, s.svc)
	if err == nil && g.pendingStatusWrite() {
		s.svc.SetSyncStatus(g.pendingStatus())
	}
	require.NoError(s.t, err)
	return g, s.services.calls()
}

// sent returns a service that was sent once, so its status holds a sync state.
func newSentServiceSync(t *testing.T) *serviceSync {
	t.Helper()
	s := newServiceSync(t)
	g, calls := s.update(true)
	require.Equal(t, syncOutcomeSent, g.outcome)
	require.Equal(t, 1, calls.upserts)
	return s
}

// driftWindow returns the drift window of the service: the drift check period
// plus the offset that spreads the verifications of the control plane.
func (s *serviceSync) driftWindow() time.Duration {
	return testDriftCheckPeriod + driftJitter(s.svc.GetUID(), testDriftCheckPeriod)
}

func TestSyncPlanUpdateService(t *testing.T) {
	t.Run("first update sends and records the sync state in status", func(t *testing.T) {
		s := newServiceSync(t)

		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, 0, calls.gets)
		assert.Equal(t, 1, calls.upserts)

		sync := s.svc.GetSyncStatus()
		require.NotNil(t, sync, "a real PUT must write the sync state to status")
		assert.Equal(t, SyncHashVersion, sync.HashVersion)
		assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, sync.PayloadHash)
		assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, sync.RepresentationHash)
		assert.NotNil(t, sync.LastVerifiedAt)
		assert.WithinDuration(t, time.Now(), sync.LastVerifiedAt.Time, time.Minute)
	})

	t.Run("unchanged periodic update is skipped inside the drift window", func(t *testing.T) {
		s := newSentServiceSync(t)

		for range 3 {
			g, calls := s.update(true)
			assert.Equal(t, syncOutcomeSkipped, g.outcome)
			assert.Equal(t, 0, calls.gets)
			assert.Equal(t, 0, calls.upserts)
		}
	})

	t.Run("unchanged periodic update does not change the status", func(t *testing.T) {
		s := newSentServiceSync(t)
		before := *s.svc.GetSyncStatus()

		s.update(true)
		assert.Equal(t, before, *s.svc.GetSyncStatus(), "a skipped update must not change status")
	})

	t.Run("unchanged periodic update is verified with a GET at the drift window", func(t *testing.T) {
		s := newSentServiceSync(t)
		s.svc.GetSyncStatus().LastVerifiedAt = verifiedAgo(s.driftWindow() - time.Second)
		s.update(true)
		calls := s.services.calls()
		assert.Equal(t, 0, calls.gets, "the entity is not verified before the drift window")

		lastVerifiedAt := s.svc.GetSyncStatus().LastVerifiedAt.Time
		s.svc.GetSyncStatus().LastVerifiedAt = verifiedAgo(s.driftWindow() + time.Second)
		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeVerified, g.outcome)
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 0, calls.upserts)
		assert.True(t, s.svc.GetSyncStatus().LastVerifiedAt.After(lastVerifiedAt),
			"a verification must record its time")

		// The verification moved the entity inside its drift window again.
		g, calls = s.update(true)
		assert.Equal(t, syncOutcomeSkipped, g.outcome)
		assert.Equal(t, 0, calls.gets)
	})

	t.Run("a missing last verification time verifies the entity on every periodic update", func(t *testing.T) {
		// A CRD schema that predates the field prunes lastVerifiedAt from the status.
		s := newSentServiceSync(t)
		s.svc.GetSyncStatus().LastVerifiedAt = nil

		for range 2 {
			g, calls := s.update(true)
			assert.Equal(t, syncOutcomeVerified, g.outcome)
			assert.Equal(t, 1, calls.gets)
			assert.Equal(t, 0, calls.upserts)
			s.svc.GetSyncStatus().LastVerifiedAt = nil
		}
	})

	t.Run("external change of the entity is sent at the drift check", func(t *testing.T) {
		s := newSentServiceSync(t)

		s.services.stored.Host = "changed.example.com"
		s.svc.GetSyncStatus().LastVerifiedAt = verifiedAgo(s.driftWindow() + time.Second)
		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 1, calls.upserts)
		assert.Equal(t, "example.com", s.services.stored.Host)
	})

	t.Run("external change of only updated_at is sent", func(t *testing.T) {
		s := newSentServiceSync(t)

		// updated_at is part of the representation hash so that a write-only
		// field, which Konnect does not return on GET, is still detected.
		s.services.stored.UpdatedAt = new(*s.services.stored.UpdatedAt + 1)
		s.svc.GetSyncStatus().LastVerifiedAt = verifiedAgo(s.driftWindow() + time.Second)
		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 1, calls.upserts)
	})

	t.Run("external deletion is not found before the drift check", func(t *testing.T) {
		// A change made outside the operator produces no event, so the deletion
		// is found by the drift verification only.
		s := newSentServiceSync(t)
		s.services.stored = nil

		g, _ := s.update(true)
		assert.Equal(t, syncOutcomeSkipped, g.outcome)

		s.svc.GetSyncStatus().LastVerifiedAt = verifiedAgo(s.driftWindow() + time.Second)
		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 1, calls.upserts)
	})

	t.Run("payload change sends without a GET", func(t *testing.T) {
		s := newSentServiceSync(t)

		s.svc.Spec.Name = new("renamed")
		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, 0, calls.gets)
		assert.Equal(t, 1, calls.upserts)

		g, calls = s.update(true)
		assert.Equal(t, syncOutcomeSkipped, g.outcome)
		assert.Equal(t, 0, calls.upserts)
	})

	t.Run("non periodic update always sends without a GET", func(t *testing.T) {
		s := newSentServiceSync(t)

		g, calls := s.update(false)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, 0, calls.gets)
		assert.Equal(t, 1, calls.upserts)
	})

	t.Run("get 404 sends the entity", func(t *testing.T) {
		s := newSentServiceSync(t)
		s.services.getErr = &sdkkonnecterrs.NotFoundError{Status: http.StatusNotFound}
		s.svc.GetSyncStatus().LastVerifiedAt = verifiedAgo(s.driftWindow() + time.Second)

		g, calls := s.update(true)
		assert.Equal(t, syncOutcomeSent, g.outcome)
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 1, calls.upserts)
	})

	t.Run("rate limited get requeues with retry-after and does not send", func(t *testing.T) {
		s := newSentServiceSync(t)
		s.services.getErr = rateLimitedError(9 * time.Second)
		s.svc.GetSyncStatus().LastVerifiedAt = verifiedAgo(s.driftWindow() + time.Second)
		before := *s.svc.GetSyncStatus()

		g := newSyncPlan(s.opts, s.svc.GetUID(), testCPID, true, s.svc.GetSyncStatus(), false)
		err := updateService(t.Context(), s.services.sdk, g, s.svc)
		rateLimitErr, ok := errors.AsType[RateLimitError](err)
		require.True(t, ok, "expected a RateLimitError, got %v", err)
		assert.Equal(t, 9*time.Second, rateLimitErr.RetryAfter)
		calls := s.services.calls()
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 0, calls.upserts)
		assert.Equal(t, before, *s.svc.GetSyncStatus(), "a requeued verification must not change status")
	})

	t.Run("get error other than 404 requeues and does not send", func(t *testing.T) {
		s := newSentServiceSync(t)
		s.services.getErr = &sdkkonnecterrs.SDKError{
			StatusCode: http.StatusInternalServerError,
			Message:    "unavailable",
		}
		s.svc.GetSyncStatus().LastVerifiedAt = verifiedAgo(s.driftWindow() + time.Second)

		g := newSyncPlan(s.opts, s.svc.GetUID(), testCPID, true, s.svc.GetSyncStatus(), false)
		err := updateService(t.Context(), s.services.sdk, g, s.svc)
		require.Error(t, err)
		calls := s.services.calls()
		assert.Equal(t, 1, calls.gets)
		assert.Equal(t, 0, calls.upserts)
	})

	t.Run("failed upsert writes no sync state", func(t *testing.T) {
		s := newServiceSync(t)
		s.services.upserts = -1
		s.services.sdk = mocks.NewMockServicesSDK(t)
		s.services.sdk.EXPECT().UpsertService(mock.Anything, mock.Anything).Return(nil, errors.New("boom")).Once()

		g := newSyncPlan(s.opts, s.svc.GetUID(), testCPID, true, nil, false)
		require.Error(t, updateService(t.Context(), s.services.sdk, g, s.svc))
		assert.False(t, g.pendingStatusWrite())
		assert.Equal(t, syncOutcomeSent, g.outcome)
	})
}

func TestSyncPlanUnusableSyncStatusSends(t *testing.T) {
	testCases := []struct {
		name   string
		mutate func(*configurationv1alpha1.SyncStatus)
	}{
		{
			name: "missing status",
			mutate: func(s *configurationv1alpha1.SyncStatus) {
				s.HashVersion = ""
				s.PayloadHash = ""
				s.RepresentationHash = ""
				s.KeyID = ""
			},
		},
		{
			name: "payload hash mismatch",
			mutate: func(s *configurationv1alpha1.SyncStatus) {
				h, err := entityPayloadHash(syncHasher{}, testCPID, "entity-id", "other")
				require.NoError(t, err)
				s.PayloadHash = h.String()
			},
		},
		{
			name: "hash version mismatch",
			mutate: func(s *configurationv1alpha1.SyncStatus) {
				s.HashVersion = "v0"
			},
		},
		{
			name: "missing representation hash",
			mutate: func(s *configurationv1alpha1.SyncStatus) {
				s.RepresentationHash = ""
			},
		},
		{
			name: "unknown key",
			mutate: func(s *configurationv1alpha1.SyncStatus) {
				s.KeyID = "0123456789abcdef"
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			s := newSentServiceSync(t)

			// Record the real hashes first, then corrupt exactly the field under test.
			tc.mutate(s.svc.GetSyncStatus())

			g, calls := s.update(true)
			assert.Equal(t, syncOutcomeSent, g.outcome)
			assert.Equal(t, 0, calls.gets, "unusable hashes are not compared with Konnect")
			assert.Equal(t, 1, calls.upserts)
			assert.Equal(t, SyncHashVersion, s.svc.GetSyncStatus().HashVersion, "the status is written again")
		})
	}
}

func TestSyncPlanNilAlwaysSends(t *testing.T) {
	services := newFakeKonnectServices(t)
	svc := newTestKongService()

	var opts *SyncOptions
	for _, g := range []*syncPlan{
		nil,
		newSyncPlan(opts, svc.GetUID(), testCPID, true, nil, false),
		newSyncPlan(testSyncOptions(), "", testCPID, true, nil, false),
		newSyncPlan(testSyncOptions(), svc.GetUID(), "", true, nil, false),
	} {
		require.Nil(t, g)
		require.NoError(t, updateService(t.Context(), services.sdk, g, svc))
	}
	upserts := services.calls().upserts
	assert.Equal(t, 4, upserts)
}

func TestSyncPlanDriftJitter(t *testing.T) {
	maxJitter := testDriftCheckPeriod / 10

	first := driftJitter("svc-uid", testDriftCheckPeriod)
	assert.Equal(t, first, driftJitter("svc-uid", testDriftCheckPeriod), "the jitter must be deterministic")
	assert.GreaterOrEqual(t, first, time.Duration(0))
	assert.Less(t, first, maxJitter)
	assert.Equal(t, time.Duration(0), driftJitter("svc-uid", 0), "a disabled drift check has no jitter")
}

func TestSyncPlanConsumerGroupGetIsWrapped(t *testing.T) {
	newGroup := func() *configurationv1beta1.KongConsumerGroup {
		group := &configurationv1beta1.KongConsumerGroup{
			Name:      "group",
			Namespace: "default",
			UID:       k8stypes.UID("group-uid"),
			Spec: configurationv1beta1.KongConsumerGroupSpec{
				Name: "group",
			},
			Status: configurationv1beta1.KongConsumerGroupStatus{
				Konnect: &konnectv1alpha2.KonnectEntityStatusWithControlPlaneRef{
					ControlPlaneID: testCPID,
				},
			},
		}
		group.SetKonnectID("group-konnect-id")
		return group
	}
	konnectGroup := func(updatedAt int64) *sdkkonnectcomp.ConsumerGroup {
		return &sdkkonnectcomp.ConsumerGroup{
			ID:        new("group-konnect-id"),
			Name:      "group",
			UpdatedAt: new(updatedAt),
		}
	}

	testCases := []struct {
		name            string
		getResponse     *sdkkonnectops.GetConsumerGroupResponse
		expectedOutcome syncOutcome
	}{
		{
			name: "wrapped consumer group matching the upsert response is in sync",
			getResponse: &sdkkonnectops.GetConsumerGroupResponse{
				ConsumerGroupInsideWrapper: &sdkkonnectcomp.ConsumerGroupInsideWrapper{ConsumerGroup: konnectGroup(1)},
			},
			expectedOutcome: syncOutcomeVerified,
		},
		{
			name: "wrapped consumer group differing only in updated_at is sent",
			getResponse: &sdkkonnectops.GetConsumerGroupResponse{
				ConsumerGroupInsideWrapper: &sdkkonnectcomp.ConsumerGroupInsideWrapper{ConsumerGroup: konnectGroup(2)},
			},
			expectedOutcome: syncOutcomeSent,
		},
		{
			name: "missing wrapped consumer group is sent",
			getResponse: &sdkkonnectops.GetConsumerGroupResponse{
				ConsumerGroupInsideWrapper: &sdkkonnectcomp.ConsumerGroupInsideWrapper{},
			},
			expectedOutcome: syncOutcomeSent,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sdk := mocks.NewMockConsumerGroupsSDK(t)
			group := newGroup()
			opts := testSyncOptions()
			plan := func() *syncPlan {
				return newSyncPlan(opts, group.GetUID(), testCPID, true, group.GetSyncStatus(), false)
			}

			sdk.EXPECT().UpsertConsumerGroup(mock.Anything, mock.Anything).
				Return(&sdkkonnectops.UpsertConsumerGroupResponse{ConsumerGroup: konnectGroup(1)}, nil).Once()
			g := plan()
			require.NoError(t, updateConsumerGroup(t.Context(), sdk, g, group))
			group.SetSyncStatus(g.pendingStatus())

			// The drift verification reads the wrapped representation.
			group.GetSyncStatus().LastVerifiedAt = verifiedAgo(testDriftCheckPeriod + testDriftCheckPeriod/10)
			sdk.EXPECT().GetConsumerGroup(mock.Anything, sdkkonnectops.GetConsumerGroupRequest{
				ControlPlaneID:  testCPID,
				ConsumerGroupID: "group-konnect-id",
			}).Return(tc.getResponse, nil).Once()
			if tc.expectedOutcome == syncOutcomeSent {
				sdk.EXPECT().UpsertConsumerGroup(mock.Anything, mock.Anything).
					Return(&sdkkonnectops.UpsertConsumerGroupResponse{ConsumerGroup: konnectGroup(3)}, nil).Once()
			}

			g = plan()
			require.NoError(t, updateConsumerGroup(t.Context(), sdk, g, group))
			assert.Equal(t, tc.expectedOutcome, g.outcome)
		})
	}
}

func TestSyncPlanConsumerGroupAssignments(t *testing.T) {
	sdk := mocks.NewMockConsumersSDK(t)
	cgSDK := mocks.NewMockConsumerGroupsSDK(t)
	cl := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).Build()
	consumer := &configurationv1.KongConsumer{
		Name:      "consumer",
		Namespace: "default",
		UID:       k8stypes.UID("consumer-uid"),
		Username:  "consumer",
		Status: configurationv1.KongConsumerStatus{
			Konnect: &konnectv1alpha2.KonnectEntityStatusWithControlPlaneRef{
				ControlPlaneID: testCPID,
			},
		},
	}
	consumer.SetKonnectID("consumer-konnect-id")
	konnectConsumer := &sdkkonnectcomp.Consumer{ID: new("consumer-konnect-id"), Username: new("consumer")}

	expectAssignmentsReconciled := func() {
		sdk.EXPECT().ListConsumerGroupsForConsumer(mock.Anything, sdkkonnectops.ListConsumerGroupsForConsumerRequest{
			ControlPlaneID: testCPID,
			ConsumerID:     "consumer-konnect-id",
		}).Return(&sdkkonnectops.ListConsumerGroupsForConsumerResponse{
			Object: &sdkkonnectops.ListConsumerGroupsForConsumerResponseBody{},
		}, nil).Once()
	}
	opts := testSyncOptions()
	update := func() syncOutcome {
		g := newSyncPlan(opts, consumer.GetUID(), testCPID, true, consumer.GetSyncStatus(), false)
		require.NoError(t, updateConsumer(t.Context(), sdk, cgSDK, cl, g, consumer))
		if g.pendingStatusWrite() {
			consumer.SetSyncStatus(g.pendingStatus())
		}
		return g.outcome
	}

	sdk.EXPECT().UpsertConsumer(mock.Anything, mock.Anything).
		Return(&sdkkonnectops.UpsertConsumerResponse{Consumer: konnectConsumer}, nil).Once()
	expectAssignmentsReconciled()
	require.Equal(t, syncOutcomeSent, update())

	require.Equal(t, syncOutcomeSkipped, update(), "skipped update must not reconcile consumer group assignments")

	// A drift verification reconciles the assignments without sending the consumer.
	consumer.GetSyncStatus().LastVerifiedAt = verifiedAgo(testDriftCheckPeriod + testDriftCheckPeriod/10)
	sdk.EXPECT().GetConsumer(mock.Anything, mock.Anything).
		Return(&sdkkonnectops.GetConsumerResponse{Consumer: konnectConsumer}, nil).Once()
	expectAssignmentsReconciled()
	require.Equal(t, syncOutcomeVerified, update(), "verified update must reconcile consumer group assignments")
}

func TestRepresentationHash(t *testing.T) {
	a, err := representationHash(syncHasher{}, &sdkkonnectcomp.Service{
		ID: new("id"), Host: "example.com", CreatedAt: new(int64(1)), UpdatedAt: new(int64(1)),
	})
	require.NoError(t, err)
	b, err := representationHash(syncHasher{}, &sdkkonnectcomp.Service{
		ID: new("id"), Host: "example.com", CreatedAt: new(int64(2)), UpdatedAt: new(int64(1)),
	})
	require.NoError(t, err)
	assert.Equal(t, a, b, "created_at must be ignored")

	c, err := representationHash(syncHasher{}, &sdkkonnectcomp.Service{
		ID: new("id"), Host: "example.com", CreatedAt: new(int64(1)), UpdatedAt: new(int64(2)),
	})
	require.NoError(t, err)
	assert.NotEqual(t, a, c, "updated_at must be hashed")

	d, err := representationHash(syncHasher{}, &sdkkonnectcomp.Service{ID: new("id"), Host: "other.example.com"})
	require.NoError(t, err)
	assert.NotEqual(t, a, d)

	e, err := representationHash(syncHasher{}, map[string]any{"b": 1, "a": map[string]any{"y": 1, "x": 2}})
	require.NoError(t, err)
	f, err := representationHash(syncHasher{}, map[string]any{"a": map[string]any{"x": 2, "y": 1}, "b": 1})
	require.NoError(t, err)
	assert.Equal(t, e, f, "key order must be ignored")

	g, err := representationHash(syncHasher{}, map[string]any{
		"a": map[string]any{"created_at": 1, "updated_at": 2, "value": "x"},
	})
	require.NoError(t, err)
	h, err := representationHash(syncHasher{}, map[string]any{
		"a": map[string]any{"value": "x"},
	})
	require.NoError(t, err)
	assert.NotEqual(t, g, h, "nested fields named like volatile fields are user data and must be kept")
}

func TestSyncHashEncoding(t *testing.T) {
	h, err := entityPayloadHash(syncHasher{}, testCPID, "entity-id", "payload")
	require.NoError(t, err)
	assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, h.String())

	parsed, keyed, ok := parseHash(h.String())
	require.True(t, ok)
	assert.False(t, keyed)
	assert.Equal(t, h, parsed)

	assert.Regexp(t, `^hmac-sha256:[0-9a-f]{64}$`, h.format(true))
	parsed, keyed, ok = parseHash(h.format(true))
	require.True(t, ok)
	assert.True(t, keyed)
	assert.Equal(t, h, parsed)

	for _, invalid := range []string{"", "sha256:", "sha256:zz", "md5:abcd", "hmac-sha256:", "hmac-sha256:zz", "HMAC-SHA256:" + h.String()[7:]} {
		_, _, ok := parseHash(invalid)
		assert.False(t, ok, "hash %q must be rejected", invalid)
	}
}

func TestUpdatePersistsSyncStatus(t *testing.T) {
	sdk := sdkmocks.NewMockSDKWrapperWithT(t)
	services := newFakeKonnectServices(t)
	sdk.ServicesSDK = services.sdk
	cl := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).Build()
	svc := newTestKongService()

	_, err := Update(t.Context(), sdk, time.Minute, cl, &metricsmocks.MockRecorder{}, svc, testSyncOptions())
	require.NoError(t, err)

	require.NotNil(t, svc.GetSyncStatus(), "a real PUT must persist the sync state in status")
	sync := svc.GetSyncStatus()
	assert.Equal(t, SyncHashVersion, sync.HashVersion)
	assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, sync.PayloadHash)
	assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, sync.RepresentationHash)
	assert.NotNil(t, sync.LastVerifiedAt)
}

func TestUpdateSkipsPeriodicUpdateOfInSyncEntity(t *testing.T) {
	sdk := sdkmocks.NewMockSDKWrapperWithT(t)
	services := newFakeKonnectServices(t)
	sdk.ServicesSDK = services.sdk
	cl := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).Build()
	svc := newTestKongService()
	svc.Generation = 1
	syncPeriod := time.Minute

	_, err := Update(t.Context(), sdk, syncPeriod, cl, &metricsmocks.MockRecorder{}, svc, testSyncOptions())
	require.NoError(t, err)
	assert.Equal(t, 1, services.calls().upserts)

	lastUpdate := metav1.NewTime(time.Now().Add(-2 * syncPeriod).Truncate(time.Second))
	svc.Status.Conditions[0].LastTransitionTime = lastUpdate

	res, err := Update(t.Context(), sdk, syncPeriod, cl, &metricsmocks.MockRecorder{}, svc, testSyncOptions())
	require.NoError(t, err)
	assert.Equal(t, syncPeriod, res.RequeueAfter)
	assert.Equal(t, syncCalls{}, services.calls())
	require.Len(t, svc.Status.Conditions, 1)
	assert.Equal(t, konnectv1alpha1.KonnectEntityProgrammedConditionType, svc.Status.Conditions[0].Type)
	assert.Equal(t, lastUpdate, svc.Status.Conditions[0].LastTransitionTime, "a skipped update must not touch the status")

	svc.Generation = 2
	_, err = Update(t.Context(), sdk, syncPeriod, cl, &metricsmocks.MockRecorder{}, svc, testSyncOptions())
	require.NoError(t, err)
	assert.Equal(t, 1, services.calls().upserts, "a generation change must be sent")
}

// TestUpdateSkipsAfterSyncOptionsReloaded checks that no in-memory state is
// needed: new options that know nothing but the status skip the same way.
func TestUpdateSkipsWithSyncOptionsLoadedAgain(t *testing.T) {
	sdk := sdkmocks.NewMockSDKWrapperWithT(t)
	services := newFakeKonnectServices(t)
	sdk.ServicesSDK = services.sdk
	cl := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).Build()
	svc := newTestKongService()

	_, err := Update(t.Context(), sdk, time.Minute, cl, &metricsmocks.MockRecorder{}, svc, testSyncOptions())
	require.NoError(t, err)
	services.calls()
	lastUpdate := metav1.NewTime(time.Now().Add(-2 * time.Minute))
	svc.Status.Conditions[0].LastTransitionTime = lastUpdate

	// A new operator process holds no state besides the entity status.
	_, err = Update(t.Context(), sdk, time.Minute, cl, &metricsmocks.MockRecorder{}, svc, testSyncOptions())
	require.NoError(t, err)
	assert.Equal(t, syncCalls{}, services.calls())
}
