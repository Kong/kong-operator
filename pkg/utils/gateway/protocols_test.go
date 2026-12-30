package gateway

import (
	"testing"

	"github.com/stretchr/testify/require"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestProtocolsFromListenerList(t *testing.T) {
	listeners := []gatewayv1.Listener{
		{Name: "http", Protocol: gatewayv1.HTTPProtocolType},
		{Name: "https", Protocol: gatewayv1.HTTPSProtocolType},
		{Name: "tcp", Protocol: gatewayv1.TCPProtocolType},
		{Name: "extra-https", Protocol: gatewayv1.HTTPSProtocolType},
	}

	require.Equal(t, []string{"http", "https"}, ProtocolsFromListenerList(listeners, nil))

	section := gatewayv1.SectionName("extra-https")
	require.Equal(t, []string{"https"}, ProtocolsFromListenerList(listeners, &section))

	require.Nil(t, ProtocolsFromListenerList(nil, nil), "no listener means no protocol override")
}
