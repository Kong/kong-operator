package manager

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// notElectedManager is a controller-runtime manager that is not elected yet.
type notElectedManager struct {
	manager.Manager
}

func (notElectedManager) Elected() <-chan struct{} {
	return make(chan struct{})
}

func TestManagerIsReadyBeforeElected(t *testing.T) {
	testCases := []struct {
		name           string
		leaderElection bool
		expectReady    bool
	}{
		{
			name:           "leader election disabled: not ready",
			leaderElection: false,
			expectReady:    false,
		},
		{
			name:           "leader election enabled: ready",
			leaderElection: true,
			expectReady:    true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{
				m:              notElectedManager{},
				leaderElection: tc.leaderElection,
			}
			err := m.IsReady()
			if tc.expectReady {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
		})
	}
}
