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
)

const testEventGatewayID = "eg-1"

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

func TestSyncPlanEventGatewayListener(t *testing.T) {
	listeners := newFakeEventGatewayListeners(t)
	listener := testGeneratedEventGatewayListenerForSDKOps()
	listener.UID = k8stypes.UID("listener-uid")
	listener.SetGatewayID(testEventGatewayID)
	listener.SetKonnectID("listener-id")
	opts := testSyncOptions()

	// update runs an update and, like the reconciler, writes the sync state it
	// produced to the status.
	update := func(periodic bool) *syncPlan {
		t.Helper()
		g := newSyncPlan(
			opts, listener.GetUID(), EventGatewayWriteScope(testEventGatewayID), periodic, listener.GetSyncStatus(), false,
		)
		require.NoError(t, updateEventGatewayListener(t.Context(), listeners.sdk, g, listener))
		if g.pendingStatusWrite() {
			listener.SetSyncStatus(g.pendingStatus())
		}
		return g
	}

	g := update(true)
	assert.Equal(t, syncOutcomeSent, g.outcome)
	gets, updates := listeners.calls()
	assert.Equal(t, 1, updates)
	assert.Zero(t, gets)
	sync := listener.GetSyncStatus()
	require.NotNil(t, sync, "the sync state of an Event Gateway entity is persisted in status")
	assert.Equal(t, SyncHashVersion, sync.HashVersion)
	assert.NotNil(t, sync.LastVerifiedAt)

	g = update(true)
	assert.Equal(t, syncOutcomeSkipped, g.outcome)
	gets, updates = listeners.calls()
	assert.Zero(t, updates)
	assert.Zero(t, gets)

	// A change made outside the operator is found by the drift verification only.
	listeners.stored.Description = new("changed in Konnect")
	g = update(true)
	assert.Equal(t, syncOutcomeSkipped, g.outcome, "the change is not found before the drift window")

	listener.GetSyncStatus().LastVerifiedAt = verifiedAgo(testDriftCheckPeriod + testDriftCheckPeriod/10)
	g = update(true)
	assert.Equal(t, syncOutcomeSent, g.outcome)
	gets, updates = listeners.calls()
	assert.Equal(t, 1, gets)
	assert.Equal(t, 1, updates, "drift is reverted")
}
