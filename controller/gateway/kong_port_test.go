package gateway

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"

	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
)

func TestKongStreamPort(t *testing.T) {
	testCases := []struct {
		listenerPort int
		expected     int
	}{
		// Privileged ports are moved above the offset.
		{listenerPort: 1, expected: 16385},
		{listenerPort: 80, expected: 16464},
		{listenerPort: 389, expected: 16773},
		{listenerPort: 443, expected: 16827},
		{listenerPort: 445, expected: 16829},
		{listenerPort: 636, expected: 17020},
		{listenerPort: 1023, expected: 17407},
		// Unprivileged ports are used as they are.
		{listenerPort: 1024, expected: 1024},
		{listenerPort: 6514, expected: 6514},
		// Kong's own ports are remapped.
		{listenerPort: 8000, expected: 17408},
		{listenerPort: 8100, expected: 17409},
		{listenerPort: 8443, expected: 17410},
		{listenerPort: 8444, expected: 17411},
		// Everything else is used as it is, including the reserved range.
		{listenerPort: 8001, expected: 8001},
		{listenerPort: 16384, expected: 16384},
		{listenerPort: 16385, expected: 16385},
		{listenerPort: 17411, expected: 17411},
		{listenerPort: 17412, expected: 17412},
		{listenerPort: 65535, expected: 65535},
	}

	for _, tc := range testCases {
		t.Run(strconv.Itoa(tc.listenerPort), func(t *testing.T) {
			assert.Equal(t, tc.expected, kongStreamPort(tc.listenerPort))
		})
	}

	t.Run("default ports use distinct remap slots above the privileged ports", func(t *testing.T) {
		remappedPorts := make(map[int]int)
		for _, port := range k8sresources.DefaultDataPlanePorts() {
			remap := kongStreamPort(port.Port)
			assert.GreaterOrEqual(t, remap, kongOwnPortRemapStart, "default port %d", port.Port)
			assert.LessOrEqual(t, remap, 65535, "default port %d", port.Port)
			assert.NotContains(t, remappedPorts, remap, "default port %d", port.Port)
			remappedPorts[remap] = port.Port
		}
	})
}
