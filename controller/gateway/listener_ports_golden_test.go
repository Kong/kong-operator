package gateway

import (
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
)

// newProxyOnlyDataPlaneOptions returns DataPlaneOptions whose PodTemplateSpec holds
// only the DataPlane proxy container, with no env set.
func newProxyOnlyDataPlaneOptions() *operatorv1beta1.DataPlaneOptions {
	return &operatorv1beta1.DataPlaneOptions{
		Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
			DeploymentOptions: operatorv1beta1.DeploymentOptions{
				PodTemplateSpec: &corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{Name: consts.DataPlaneProxyContainerName},
						},
					},
				},
			},
		},
	}
}

// TestSetDataPlaneOptionsForListeners_UnchangedForGatewayListeners pins the listen
// ports, port maps and ingress Service ports generated today for Gateway listeners.
func TestSetDataPlaneOptionsForListeners_UnchangedForGatewayListeners(t *testing.T) {
	// render is the only call into the code under test.
	render := func(
		opts *operatorv1beta1.DataPlaneOptions,
		ls []gatewayv1.Listener,
		listenersOpts []operatorv2beta1.GatewayConfigurationListenerOptions,
	) error {
		return setDataPlaneOptionsForListeners(opts, gatewayListenersAsEffective(ls...), listenersOpts, ipfamily.Dual)
	}

	testCases := []struct {
		name               string
		listeners          []gatewayv1.Listener
		listenersOpts      []operatorv2beta1.GatewayConfigurationListenerOptions
		expectedPortMaps   string
		expectedStreamEnv  *string
		expectedIngressSvc []operatorv1beta1.DataPlaneServicePort
	}{
		{
			name: "http-https",
			listeners: []gatewayv1.Listener{
				{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80},
				{Name: "https", Protocol: gatewayv1.HTTPSProtocolType, Port: 443},
			},
			expectedPortMaps: "80:8000,443:8443",
			expectedIngressSvc: []operatorv1beta1.DataPlaneServicePort{
				{Name: "http", Port: 80, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(8000)},
				{Name: "https", Port: 443, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(8443)},
			},
		},
		{
			name: "all-protocols",
			listeners: []gatewayv1.Listener{
				{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80},
				{Name: "https", Protocol: gatewayv1.HTTPSProtocolType, Port: 443},
				{Name: "tls", Protocol: gatewayv1.TLSProtocolType, Port: 8899},
				{Name: "tcp", Protocol: gatewayv1.TCPProtocolType, Port: 9000},
				{Name: "udp", Protocol: gatewayv1.UDPProtocolType, Port: 9999},
			},
			listenersOpts: []operatorv2beta1.GatewayConfigurationListenerOptions{
				{Name: "http", NodePort: 30080},
			},
			expectedPortMaps: "80:8000,443:8443,8899:8899,9000:9000,9999:9999",
			expectedStreamEnv: new("0.0.0.0:8899 ssl reuseport,[::]:8899 ssl reuseport," +
				"0.0.0.0:9000 reuseport,[::]:9000 reuseport," +
				"0.0.0.0:9999 udp reuseport,[::]:9999 udp reuseport"),
			expectedIngressSvc: []operatorv1beta1.DataPlaneServicePort{
				{Name: "http", Port: 80, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(8000), NodePort: 30080},
				{Name: "https", Port: 443, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(8443)},
				{Name: "tls", Port: 8899, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(8899)},
				{Name: "tcp", Port: 9000, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(9000)},
				{Name: "udp", Port: 9999, Protocol: corev1.ProtocolUDP, TargetPort: intstr.FromInt(9999)},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			opts := newProxyOnlyDataPlaneOptions()
			require.NoError(t, render(opts, tc.listeners, tc.listenersOpts))

			container := k8sutils.GetPodContainerByName(&opts.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
			require.NotNil(t, container)

			portMaps, ok := lo.Find(container.Env, func(e corev1.EnvVar) bool { return e.Name == "KONG_PORT_MAPS" })
			require.True(t, ok, "KONG_PORT_MAPS should be set")
			assert.Equal(t, tc.expectedPortMaps, portMaps.Value)

			streamListen, ok := lo.Find(container.Env, func(e corev1.EnvVar) bool { return e.Name == "KONG_STREAM_LISTEN" })
			if tc.expectedStreamEnv == nil {
				assert.False(t, ok, "KONG_STREAM_LISTEN should not be set, got %q", streamListen.Value)
			} else {
				require.True(t, ok, "KONG_STREAM_LISTEN should be set")
				assert.Equal(t, *tc.expectedStreamEnv, streamListen.Value)
			}

			require.NotNil(t, opts.Network.Services)
			require.NotNil(t, opts.Network.Services.Ingress)
			assert.Equal(t, tc.expectedIngressSvc, opts.Network.Services.Ingress.Ports)

			// The Service generated from a DataPlane built from these options carries the same ports.
			dataPlane := &operatorv1beta1.DataPlane{
				Spec: operatorv1beta1.DataPlaneSpec{DataPlaneOptions: *opts},
			}
			svc := &corev1.Service{}
			k8sresources.ServicePortsFromDataPlaneIngressOpt(dataPlane)(svc)
			expectedServicePorts := lo.Map(tc.expectedIngressSvc, func(p operatorv1beta1.DataPlaneServicePort, _ int) corev1.ServicePort {
				return corev1.ServicePort{
					Name:       p.Name,
					Protocol:   p.Protocol,
					Port:       p.Port,
					TargetPort: p.TargetPort,
					NodePort:   p.NodePort,
				}
			})
			assert.Equal(t, expectedServicePorts, svc.Spec.Ports)
		})
	}
}
