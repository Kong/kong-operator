package gateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func conflictTestListener(protocol gatewayv1.ProtocolType, port gatewayv1.PortNumber, hostname *gatewayv1.Hostname) gatewayv1.Listener {
	return gatewayv1.Listener{
		Name:     "listener",
		Protocol: protocol,
		Port:     port,
		Hostname: hostname,
	}
}

type conflictTestCase struct {
	name           string
	a, b           gatewayv1.Listener
	expectedReason gatewayv1.ListenerConditionReason
	expectedFound  bool
}

func TestListenersConflictReason(t *testing.T) {
	testCases := []conflictTestCase{
		{
			name:          "same hostname on different ports and protocols does not conflict",
			a:             conflictTestListener(gatewayv1.HTTPProtocolType, 80, new(gatewayv1.Hostname("example.com"))),
			b:             conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("example.com"))),
			expectedFound: false,
		},
		{
			name:           "same port with different protocols is a protocol conflict",
			a:              conflictTestListener(gatewayv1.HTTPProtocolType, 80, nil),
			b:              conflictTestListener(gatewayv1.TCPProtocolType, 80, nil),
			expectedReason: gatewayv1.ListenerReasonProtocolConflict,
			expectedFound:  true,
		},
		{
			name:           "two TLS listeners on the same port are a protocol conflict",
			a:              conflictTestListener(gatewayv1.TLSProtocolType, 9443, new(gatewayv1.Hostname("a"))),
			b:              conflictTestListener(gatewayv1.TLSProtocolType, 9443, new(gatewayv1.Hostname("b"))),
			expectedReason: gatewayv1.ListenerReasonProtocolConflict,
			expectedFound:  true,
		},
		{
			name:           "same port, protocol and hostname is a hostname conflict",
			a:              conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("a"))),
			b:              conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("a"))),
			expectedReason: gatewayv1.ListenerReasonHostnameConflict,
			expectedFound:  true,
		},
		{
			name:          "same port and protocol with different hostnames does not conflict",
			a:             conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("a"))),
			b:             conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("b"))),
			expectedFound: false,
		},
		{
			name:          "same port and protocol without hostnames does not conflict inside one object",
			a:             conflictTestListener(gatewayv1.TCPProtocolType, 9000, nil),
			b:             conflictTestListener(gatewayv1.TCPProtocolType, 9000, nil),
			expectedFound: false,
		},
	}

	runConflictTestCases(t, testCases, listenersConflictReason)
}

func TestCrossObjectConflictReason(t *testing.T) {
	testCases := []conflictTestCase{
		{
			name:          "same hostname on different ports and protocols does not conflict",
			a:             conflictTestListener(gatewayv1.HTTPProtocolType, 80, new(gatewayv1.Hostname("example.com"))),
			b:             conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("example.com"))),
			expectedFound: false,
		},
		{
			name:           "same port with different protocols is a protocol conflict",
			a:              conflictTestListener(gatewayv1.HTTPProtocolType, 80, nil),
			b:              conflictTestListener(gatewayv1.TCPProtocolType, 80, nil),
			expectedReason: gatewayv1.ListenerReasonProtocolConflict,
			expectedFound:  true,
		},
		{
			name:           "two TLS listeners on the same port are a protocol conflict",
			a:              conflictTestListener(gatewayv1.TLSProtocolType, 9443, new(gatewayv1.Hostname("a"))),
			b:              conflictTestListener(gatewayv1.TLSProtocolType, 9443, new(gatewayv1.Hostname("b"))),
			expectedReason: gatewayv1.ListenerReasonProtocolConflict,
			expectedFound:  true,
		},
		{
			name:           "same port, protocol and hostname is a hostname conflict",
			a:              conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("a"))),
			b:              conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("a"))),
			expectedReason: gatewayv1.ListenerReasonHostnameConflict,
			expectedFound:  true,
		},
		{
			name:          "same port and protocol with different hostnames does not conflict",
			a:             conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("a"))),
			b:             conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("b"))),
			expectedFound: false,
		},
		{
			name:           "same port and protocol without hostnames is a hostname conflict across objects",
			a:              conflictTestListener(gatewayv1.TCPProtocolType, 9000, nil),
			b:              conflictTestListener(gatewayv1.TCPProtocolType, 9000, nil),
			expectedReason: gatewayv1.ListenerReasonHostnameConflict,
			expectedFound:  true,
		},
		{
			name:           "HTTPS listeners without hostnames on the same port are a hostname conflict across objects",
			a:              conflictTestListener(gatewayv1.HTTPSProtocolType, 443, nil),
			b:              conflictTestListener(gatewayv1.HTTPSProtocolType, 443, nil),
			expectedReason: gatewayv1.ListenerReasonHostnameConflict,
			expectedFound:  true,
		},
		{
			name:           "an empty hostname counts as no hostname",
			a:              conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname(""))),
			b:              conflictTestListener(gatewayv1.HTTPSProtocolType, 443, nil),
			expectedReason: gatewayv1.ListenerReasonHostnameConflict,
			expectedFound:  true,
		},
		{
			name:          "a listener without hostname and one with a hostname on the same port do not conflict",
			a:             conflictTestListener(gatewayv1.HTTPSProtocolType, 443, nil),
			b:             conflictTestListener(gatewayv1.HTTPSProtocolType, 443, new(gatewayv1.Hostname("a"))),
			expectedFound: false,
		},
	}

	runConflictTestCases(t, testCases, crossObjectConflictReason)
}

func runConflictTestCases(
	t *testing.T,
	testCases []conflictTestCase,
	predicate func(a, b gatewayv1.Listener) (gatewayv1.ListenerConditionReason, bool),
) {
	t.Helper()
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// The predicates are symmetric, so check both orders.
			reason, found := predicate(tc.a, tc.b)
			assert.Equal(t, tc.expectedFound, found)
			assert.Equal(t, tc.expectedReason, reason)

			reason, found = predicate(tc.b, tc.a)
			assert.Equal(t, tc.expectedFound, found, "reversed order")
			assert.Equal(t, tc.expectedReason, reason, "reversed order")
		})
	}
}
