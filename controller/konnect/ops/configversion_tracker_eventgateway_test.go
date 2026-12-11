package ops

import (
	"context"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/Kong/sdk-konnect-go/test/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	k8stypes "k8s.io/apimachinery/pkg/types"

	sdkops "github.com/kong/kong-operator/v2/controller/konnect/ops/sdk"
)

const testEventGatewayID = "eg-1"

// fakeEventGatewayVersion serves the version of an Event Gateway.
type fakeEventGatewayVersion struct {
	sdk     *mocks.MockEventGatewaysSDK
	version string
	err     error
	calls   int
}

func newFakeEventGatewayVersion(t *testing.T) *fakeEventGatewayVersion {
	f := &fakeEventGatewayVersion{
		sdk:     mocks.NewMockEventGatewaysSDK(t),
		version: "v1.4.0+builder.0.3",
	}
	f.sdk.EXPECT().GetEventGateway(mock.Anything, testEventGatewayID).RunAndReturn(
		func(context.Context, string, ...sdkkonnectops.Option) (*sdkkonnectops.GetEventGatewayResponse, error) {
			f.calls++
			if f.err != nil {
				return nil, f.err
			}
			return &sdkkonnectops.GetEventGatewayResponse{
				EventGatewayInfo: &sdkkonnectcomp.EventGatewayInfo{
					Version: f.version,
				},
			}, nil
		},
	).Maybe()
	return f
}

// fakeEventGatewayListeners stores the listener like Konnect does and counts
// the requests.
type fakeEventGatewayListeners struct {
	sdk       *mocks.MockEventGatewayListenersSDK
	stored    *sdkkonnectcomp.EventGatewayListener
	updatedAt time.Time
	gets      int
	updates   int
}

func newFakeEventGatewayListeners(t *testing.T) *fakeEventGatewayListeners {
	f := &fakeEventGatewayListeners{
		sdk:       mocks.NewMockEventGatewayListenersSDK(t),
		updatedAt: time.Unix(1_700_000_000, 0),
	}
	f.sdk.EXPECT().UpdateEventGatewayListener(mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, req sdkkonnectops.UpdateEventGatewayListenerRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpdateEventGatewayListenerResponse, error) {
			f.updates++
			// updated_at changes on every write and is part of the
			// representation hash, like Konnect returns it.
			f.updatedAt = f.updatedAt.Add(time.Second)
			body := req.UpdateEventGatewayListenerRequest
			f.stored = &sdkkonnectcomp.EventGatewayListener{
				ID:          req.EventGatewayListenerID,
				Name:        body.Name,
				Description: body.Description,
				Addresses:   body.Addresses,
				Ports:       body.Ports,
				Labels:      body.Labels,
				UpdatedAt:   f.updatedAt,
			}
			return &sdkkonnectops.UpdateEventGatewayListenerResponse{EventGatewayListener: f.stored}, nil
		},
	).Maybe()
	f.sdk.EXPECT().GetEventGatewayListener(mock.Anything, testEventGatewayID, mock.Anything).RunAndReturn(
		func(context.Context, string, string, ...sdkkonnectops.Option) (*sdkkonnectops.GetEventGatewayListenerResponse, error) {
			f.gets++
			return &sdkkonnectops.GetEventGatewayListenerResponse{EventGatewayListener: f.stored}, nil
		},
	).Maybe()
	return f
}

func (f *fakeEventGatewayListeners) calls() (gets, updates int) {
	gets, updates = f.gets, f.updates
	f.gets, f.updates = 0, 0
	return gets, updates
}

func TestEventGatewayVersionSource(t *testing.T) {
	t.Run("reads the version of the gateway", func(t *testing.T) {
		f := newFakeEventGatewayVersion(t)
		source := newEventGatewayVersionSource(f.sdk, testEventGatewayID)
		require.NotNil(t, source)

		version, err := source.expectedConfigVersion(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "v1.4.0+builder.0.3", version)
		assert.Equal(t, 1, f.calls)
	})

	t.Run("nil SDK has no version source", func(t *testing.T) {
		assert.Nil(t, newEventGatewayVersionSource(nil, testEventGatewayID))
	})

	t.Run("missing gateway info is an error", func(t *testing.T) {
		f := newFakeEventGatewayVersion(t)
		f.sdk = mocks.NewMockEventGatewaysSDK(t)
		f.sdk.EXPECT().GetEventGateway(mock.Anything, testEventGatewayID).Return(
			&sdkkonnectops.GetEventGatewayResponse{}, nil,
		).Once()

		_, err := newEventGatewayVersionSource(f.sdk, testEventGatewayID).expectedConfigVersion(t.Context())
		require.ErrorIs(t, err, ErrNilResponse)
	})

	t.Run("empty version is rejected", func(t *testing.T) {
		f := newFakeEventGatewayVersion(t)
		f.version = ""
		source := newEventGatewayVersionSource(f.sdk, testEventGatewayID)

		_, err := fetchExpectedConfigVersion(t.Context(), source)
		require.ErrorContains(t, err, "empty expected config version")
	})
}

func TestConfigVersionTrackerEventGatewayScope(t *testing.T) {
	t.Run("reads the gateway version at most once per TTL", func(t *testing.T) {
		tracker, clock := newTestConfigVersionTracker()
		f := newFakeEventGatewayVersion(t)
		source := newEventGatewayVersionSource(f.sdk, testEventGatewayID)
		scope := sdkops.EventGatewayWriteScope(testEventGatewayID)

		changedAt, ok, err := tracker.lastExternalChange(t.Context(), source, scope)
		require.NoError(t, err)
		require.True(t, ok)
		assert.True(t, changedAt.IsZero())
		assert.Equal(t, 1, f.calls)

		_, ok, err = tracker.lastExternalChange(t.Context(), source, scope)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, 1, f.calls, "the version is not read again within the TTL")

		clock.Advance(testVersionTTL)
		f.version = "v1.5.0+builder.0.1"
		changedAt, ok, err = tracker.lastExternalChange(t.Context(), source, scope)
		require.NoError(t, err)
		require.True(t, ok)
		assert.False(t, changedAt.IsZero(), "a version change is an external change")
		assert.Equal(t, 2, f.calls)
	})

	t.Run("operator writes to the Event Gateway are not external changes", func(t *testing.T) {
		tracker, clock := newTestConfigVersionTracker()
		f := newFakeEventGatewayVersion(t)
		source := newEventGatewayVersionSource(f.sdk, testEventGatewayID)
		scope := sdkops.EventGatewayWriteScope(testEventGatewayID)

		_, ok, err := tracker.lastExternalChange(t.Context(), source, scope)
		require.NoError(t, err)
		require.True(t, ok)

		tracker.BeforeWrite(t.Context(), scope)
		f.version = "v1.5.0+builder.0.1"
		tracker.AfterWrite(t.Context(), scope)
		tracker.waitForRebaseline()
		clock.Advance(testVersionTTL)

		changedAt, ok, err := tracker.lastExternalChange(t.Context(), source, scope)
		require.NoError(t, err)
		require.True(t, ok)
		assert.True(t, changedAt.IsZero(), "the operator write must not be reported as external")
	})

	t.Run("an Event Gateway and a control plane with the same ID are separate scopes", func(t *testing.T) {
		tracker, clock := newTestConfigVersionTracker()
		eg := newFakeEventGatewayVersion(t)
		egSource := newEventGatewayVersionSource(eg.sdk, testEventGatewayID)
		egScope := sdkops.EventGatewayWriteScope(testEventGatewayID)

		_, ok, err := tracker.lastExternalChange(t.Context(), egSource, egScope)
		require.NoError(t, err)
		require.True(t, ok)

		cpVersion := "1"
		cpSDK := mocks.NewMockDPNodesSDK(t)
		cpSDK.EXPECT().GetExpectedConfigVersion(mock.Anything, testEventGatewayID).RunAndReturn(
			func(context.Context, string, ...sdkkonnectops.Option) (*sdkkonnectops.GetExpectedConfigVersionResponse, error) {
				return &sdkkonnectops.GetExpectedConfigVersionResponse{
					GetExpectedConfigVersionResponse: &sdkkonnectcomp.GetExpectedConfigVersionResponse{
						ExpectedConfigVersion: cpVersion,
					},
				}, nil
			},
		).Maybe()
		cpSource := newDPNodesVersionSource(cpSDK, testEventGatewayID)
		_, ok, err = tracker.lastExternalChange(t.Context(), cpSource, testEventGatewayID)
		require.NoError(t, err)
		require.True(t, ok)
		cpVersion = "2"
		clock.Advance(testVersionTTL)
		changedAt, ok, err := tracker.lastExternalChange(t.Context(), cpSource, testEventGatewayID)
		require.NoError(t, err)
		require.True(t, ok)
		require.False(t, changedAt.IsZero(), "the control plane scope records its own change")

		clock.Advance(testVersionTTL)
		changedAt, ok, err = tracker.lastExternalChange(t.Context(), egSource, egScope)
		require.NoError(t, err)
		require.True(t, ok)
		assert.True(t, changedAt.IsZero(), "the Event Gateway scope is unaffected")
	})

	t.Run("guard uses the Event Gateway scope and persists status", func(t *testing.T) {
		tracker, _ := newTestConfigVersionTracker()
		f := newFakeEventGatewayVersion(t)
		uid := k8stypes.UID("eg-entity-uid")

		g := tracker.eventGatewayGuard(f.sdk, uid, testEventGatewayID, true, nil)
		require.NotNil(t, g)
		assert.Equal(t, sdkops.EventGatewayWriteScope(testEventGatewayID), g.scope)
		assert.True(t, g.persistable)
		source, ok := g.source.(eventGatewayVersionSource)
		require.True(t, ok)
		assert.Equal(t, testEventGatewayID, source.gatewayID)

		assert.Nil(t, tracker.eventGatewayGuard(nil, uid, testEventGatewayID, true, nil))
		assert.Nil(t, tracker.eventGatewayGuard(f.sdk, uid, "", true, nil))
		assert.Nil(t, tracker.eventGatewayGuard(f.sdk, "", testEventGatewayID, true, nil))
		var nilTracker *ConfigVersionTracker
		assert.Nil(t, nilTracker.eventGatewayGuard(f.sdk, uid, testEventGatewayID, true, nil))
	})
}

func TestEventGatewayListenerGuardedUpdate(t *testing.T) {
	tracker, clock := newTestConfigVersionTracker()
	version := newFakeEventGatewayVersion(t)
	listeners := newFakeEventGatewayListeners(t)
	listener := testGeneratedEventGatewayListenerForSDKOps()
	listener.SetGatewayID(testEventGatewayID)
	listener.SetKonnectID("listener-id")

	update := func() *syncGuard {
		t.Helper()
		g := tracker.eventGatewayGuard(version.sdk, listener.GetUID(), testEventGatewayID, true, nil)
		require.NoError(t, updateEventGatewayListener(t.Context(), listeners.sdk, g, listener))
		if rec, ok := g.pendingRecord(); ok {
			tracker.store(listener.GetUID(), rec)
		}
		return g
	}

	g := update()
	assert.Equal(t, syncOutcomeSent, g.outcome)
	gets, updates := listeners.calls()
	assert.Equal(t, 1, updates)
	assert.Zero(t, gets)
	assert.Equal(t, 1, version.calls)

	g = update()
	assert.Equal(t, syncOutcomeSkipped, g.outcome)
	gets, updates = listeners.calls()
	assert.Zero(t, updates)
	assert.Zero(t, gets)
	assert.Equal(t, 1, version.calls, "the version is not read again within the TTL")

	clock.Advance(testVersionTTL)
	g = update()
	assert.Equal(t, syncOutcomeSkipped, g.outcome)
	gets, updates = listeners.calls()
	assert.Zero(t, updates)
	assert.Zero(t, gets)
	assert.Equal(t, 2, version.calls, "the version is read once per TTL")

	listeners.stored.Description = new("changed in Konnect")
	version.version = "v1.5.0+builder.0.1"
	clock.Advance(testVersionTTL)
	g = update()
	assert.Equal(t, syncOutcomeSent, g.outcome)
	gets, updates = listeners.calls()
	assert.Equal(t, 1, gets)
	assert.Equal(t, 1, updates, "drift is reverted")
}

// TestEventGatewayListenerSyncStatusPersistsAcrossRestart verifies that a new
// tracker (as after a restart or leader change) uses the persisted status.sync
// to verify an unchanged Event Gateway entity with a GET instead of a PUT.
func TestEventGatewayListenerSyncStatusPersistsAcrossRestart(t *testing.T) {
	tracker, _ := newTestConfigVersionTracker()
	version := newFakeEventGatewayVersion(t)
	listeners := newFakeEventGatewayListeners(t)
	listener := testGeneratedEventGatewayListenerForSDKOps()
	listener.SetGatewayID(testEventGatewayID)
	listener.SetKonnectID("listener-id")

	g := tracker.eventGatewayGuard(version.sdk, listener.GetUID(), testEventGatewayID, true, nil)
	require.NoError(t, updateEventGatewayListener(t.Context(), listeners.sdk, g, listener))
	require.Equal(t, syncOutcomeSent, g.outcome)
	persisted := g.pendingStatus()
	require.NotNil(t, persisted, "the first update must persist status.sync")
	require.Equal(t, SyncHashVersion, persisted.HashVersion)

	getsBefore, updatesBefore := listeners.gets, listeners.updates

	// A new tracker starts with the sync state that the reconciler persisted.
	restartedTracker, _ := newTestConfigVersionTracker()
	restarted := restartedTracker.eventGatewayGuard(
		version.sdk, listener.GetUID(), testEventGatewayID, true, persisted,
	)
	require.NoError(t, updateEventGatewayListener(t.Context(), listeners.sdk, restarted, listener))

	assert.Equal(t, syncOutcomeVerified, restarted.outcome, "an unchanged entity must be verified with a GET")
	assert.Greater(t, listeners.gets, getsBefore, "the restarted tracker must GET-verify the entity")
	assert.Equal(t, updatesBefore, listeners.updates, "no PUT must be sent when the representation matches")
}
