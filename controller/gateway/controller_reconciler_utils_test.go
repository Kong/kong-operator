package gateway

import (
	"errors"
	"maps"
	"net/http"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayv1beta1 "sigs.k8s.io/gateway-api/apis/v1beta1"

	kcfgconsts "github.com/kong/kong-operator/v2/api/common/consts"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	kcfgdataplane "github.com/kong/kong-operator/v2/api/gateway-operator/dataplane"
	kcfggateway "github.com/kong/kong-operator/v2/api/gateway-operator/gateway"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	"github.com/kong/kong-operator/v2/pkg/metadata"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	"github.com/kong/kong-operator/v2/test/helpers"
	referencegranthelpers "github.com/kong/kong-operator/v2/test/helpers/referencegrant"
)

func TestParseKongProxyListenEnv(t *testing.T) {
	testcases := []struct {
		Name            string
		KongProxyListen string
		Expected        kongListenConfig
	}{
		{
			Name:            "basic http",
			KongProxyListen: "0.0.0.0:8001 reuseport backlog=16384",
			Expected: kongListenConfig{
				Endpoints: []*proxyListenEndpoint{
					{
						Address: "0.0.0.0",
						Port:    8001,
						Options: []string{"reuseport", "backlog=16384"},
					},
				},
			},
		},
		{
			Name:            "basic https",
			KongProxyListen: "0.0.0.0:8443 http2 ssl reuseport backlog=16384",
			Expected: kongListenConfig{
				SSLEndpoints: []*proxyListenEndpoint{
					{
						Address: "0.0.0.0",
						Port:    8443,
						Options: []string{"http2", "reuseport", "backlog=16384"},
					},
				},
			},
		},
		{
			Name:            "basic http + https",
			KongProxyListen: "0.0.0.0:8001 reuseport backlog=16384, 0.0.0.0:8443 http2 ssl reuseport backlog=16384",
			Expected: kongListenConfig{
				Endpoints: []*proxyListenEndpoint{
					{
						Address: "0.0.0.0",
						Port:    8001,
						Options: []string{"reuseport", "backlog=16384"},
					},
				},
				SSLEndpoints: []*proxyListenEndpoint{
					{
						Address: "0.0.0.0",
						Port:    8443,
						Options: []string{"http2", "reuseport", "backlog=16384"},
					},
				},
			},
		},
		{
			Name:            "multiple https ports",
			KongProxyListen: "0.0.0.0:6443 http2 ssl, 0.0.0.0:8443 http2 ssl reuseport backlog=16384",
			Expected: kongListenConfig{
				SSLEndpoints: []*proxyListenEndpoint{
					{
						Address: "0.0.0.0",
						Port:    6443,
						Options: []string{"http2"},
					},
					{
						Address: "0.0.0.0",
						Port:    8443,
						Options: []string{"http2", "reuseport", "backlog=16384"},
					},
				},
			},
		},
		{
			Name:            "ipv6 stream ssl no options",
			KongProxyListen: "[::]:16384 ssl",
			Expected: kongListenConfig{
				SSLEndpoints: []*proxyListenEndpoint{
					{
						Address: "::",
						Port:    16384,
					},
				},
			},
		},
	}

	for _, tc := range testcases {
		t.Run(tc.Name, func(t *testing.T) {
			actual, err := parseKongListenEnv(tc.KongProxyListen)
			require.NoError(t, err)
			require.Equal(t, tc.Expected, actual)
		})
	}
}

func TestGatewayAddressesFromService(t *testing.T) {
	testCases := []struct {
		name      string
		svc       corev1.Service
		addresses []gwtypes.GatewayStatusAddress
		wantErr   bool
	}{
		{
			name: "ClusterIP Service",
			svc: corev1.Service{
				Spec: corev1.ServiceSpec{
					Type:      "ClusterIP",
					ClusterIP: "198.51.100.1",
				},
			},
			addresses: []gwtypes.GatewayStatusAddress{
				{
					Value: "198.51.100.1",
					Type:  new(gatewayv1.IPAddressType),
				},
			},
			wantErr: false,
		},
		{
			name: "ClusterIP Service without ClusterIP",
			svc: corev1.Service{
				Spec: corev1.ServiceSpec{
					Type: "ClusterIP",
				},
			},
			addresses: []gwtypes.GatewayStatusAddress{},
			wantErr:   true,
		},
		{
			name: "LoadBalancer with IP addresses",
			svc: corev1.Service{
				Spec: corev1.ServiceSpec{
					Type:      "LoadBalancer",
					ClusterIP: "198.51.100.1",
				},
				Status: corev1.ServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{
						Ingress: []corev1.LoadBalancerIngress{
							{
								IP: "203.0.113.1",
							},
							{
								IP: "203.0.113.2",
							},
						},
					},
				},
			},
			addresses: []gwtypes.GatewayStatusAddress{
				{
					Value: "203.0.113.1",
					Type:  new(gatewayv1.IPAddressType),
				},
				{
					Value: "203.0.113.2",
					Type:  new(gatewayv1.IPAddressType),
				},
			},
			wantErr: false,
		},
		{
			name: "LoadBalancer with hostnames",
			svc: corev1.Service{
				Spec: corev1.ServiceSpec{
					Type:      "LoadBalancer",
					ClusterIP: "198.51.100.1",
				},
				Status: corev1.ServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{
						Ingress: []corev1.LoadBalancerIngress{
							{
								Hostname: "one.example.net",
							},
							{
								Hostname: "two.example.net",
							},
						},
					},
				},
			},
			addresses: []gwtypes.GatewayStatusAddress{
				{
					Value: "one.example.net",
					Type:  new(gatewayv1.HostnameAddressType),
				},
				{
					Value: "two.example.net",
					Type:  new(gatewayv1.HostnameAddressType),
				},
			},
			wantErr: false,
		},
		{
			name: "LoadBalancer with both IP and hostname in one status entry",
			svc: corev1.Service{
				Spec: corev1.ServiceSpec{
					Type:      "LoadBalancer",
					ClusterIP: "198.51.100.1",
				},
				Status: corev1.ServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{
						Ingress: []corev1.LoadBalancerIngress{
							{
								IP:       "203.0.113.1",
								Hostname: "one.example.net",
							},
							{
								Hostname: "two.example.net",
							},
						},
					},
				},
			},
			addresses: []gwtypes.GatewayStatusAddress{
				{
					Value: "one.example.net",
					Type:  new(gatewayv1.HostnameAddressType),
				},
				{
					Value: "two.example.net",
					Type:  new(gatewayv1.HostnameAddressType),
				},
				{
					Value: "203.0.113.1",
					Type:  new(gatewayv1.IPAddressType),
				},
			},
			wantErr: false,
		},
		{
			name: "LoadBalancer with unsorted hostnames and IPs",
			svc: corev1.Service{
				Spec: corev1.ServiceSpec{
					Type:      "LoadBalancer",
					ClusterIP: "198.51.100.1",
				},
				Status: corev1.ServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{
						Ingress: []corev1.LoadBalancerIngress{
							{
								IP: "203.0.113.3",
							},
							{
								Hostname: "b.example.net",
							},
							{
								IP:       "203.0.113.2",
								Hostname: "a.example.net",
							},
						},
					},
				},
			},
			addresses: []gwtypes.GatewayStatusAddress{
				{
					Value: "a.example.net",
					Type:  new(gatewayv1.HostnameAddressType),
				},
				{
					Value: "b.example.net",
					Type:  new(gatewayv1.HostnameAddressType),
				},
				{
					Value: "203.0.113.2",
					Type:  new(gatewayv1.IPAddressType),
				},
				{
					Value: "203.0.113.3",
					Type:  new(gatewayv1.IPAddressType),
				},
			},
			wantErr: false,
		},
		{
			name: "LoadBalancer has status entries with neither hostname nor IP",
			svc: corev1.Service{
				Spec: corev1.ServiceSpec{
					Type:      "LoadBalancer",
					ClusterIP: "198.51.100.1",
				},
				Status: corev1.ServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{
						Ingress: []corev1.LoadBalancerIngress{
							{},
						},
					},
				},
			},
			addresses: []gwtypes.GatewayStatusAddress{},
			wantErr:   false,
		},
		{
			name: "LoadBalancer has no status entries",
			svc: corev1.Service{
				Spec: corev1.ServiceSpec{
					Type:      "LoadBalancer",
					ClusterIP: "198.51.100.1",
				},
				Status: corev1.ServiceStatus{
					LoadBalancer: corev1.LoadBalancerStatus{},
				},
			},
			addresses: []gwtypes.GatewayStatusAddress{},
			wantErr:   false,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			addresses, err := gatewayAddressesFromService(tc.svc)
			assert.Equal(t, tc.wantErr, err != nil)
			require.Equal(t, addresses, tc.addresses)
		})
	}
}

func TestSetAcceptedOnGateway(t *testing.T) {
	testCases := []struct {
		name                      string
		listeners                 []gatewayv1.ListenerStatus
		expectedAcceptedCondition metav1.Condition
	}{
		{
			name: "single listener accepted",
			listeners: []gatewayv1.ListenerStatus{
				{
					Name: "accepted",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonAccepted),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonNoConflicts),
							ObservedGeneration: 1,
						},
					},
				},
			},
			expectedAcceptedCondition: metav1.Condition{
				Type:               string(gatewayv1.GatewayConditionAccepted),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.GatewayReasonAccepted),
				ObservedGeneration: 1,
				Message:            "All listeners are accepted.",
			},
		},
		{
			name: "multiple listeners accepted",
			listeners: []gatewayv1.ListenerStatus{
				{
					Name: "accepted",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonAccepted),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonNoConflicts),
							ObservedGeneration: 1,
						},
					},
				},
				{
					Name: "accepted",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonAccepted),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonNoConflicts),
							ObservedGeneration: 1,
						},
					},
				},
			},
			expectedAcceptedCondition: metav1.Condition{
				Type:               string(gatewayv1.GatewayConditionAccepted),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.GatewayReasonAccepted),
				ObservedGeneration: 1,
				Message:            "All listeners are accepted.",
			},
		},
		{
			name: "single listener, not accepted for unsupported protocol",
			listeners: []gatewayv1.ListenerStatus{
				{
					Name: "not accepted, unsupported protocol",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonUnsupportedProtocol),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonNoConflicts),
							ObservedGeneration: 1,
						},
					},
				},
			},
			expectedAcceptedCondition: metav1.Condition{
				Type:               string(gatewayv1.GatewayConditionAccepted),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.GatewayReasonListenersNotValid),
				Message:            "Listener 0 is not accepted.",
				ObservedGeneration: 1,
			},
		},
		{
			name: "single listener, hostname conflict",
			listeners: []gatewayv1.ListenerStatus{
				{
					Name: "conflict, unsupported protocol",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonAccepted),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonHostnameConflict),
							ObservedGeneration: 1,
						},
					},
				},
			},
			expectedAcceptedCondition: metav1.Condition{
				Type:               string(gatewayv1.GatewayConditionAccepted),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.GatewayReasonListenersNotValid),
				Message:            "Listener 0 is conflicted.",
				ObservedGeneration: 1,
			},
		},
		{
			name: "single listener, protocol conflict",
			listeners: []gatewayv1.ListenerStatus{
				{
					Name: "protocol conflict",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonAccepted),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonProtocolConflict),
							ObservedGeneration: 1,
						},
					},
				},
			},
			expectedAcceptedCondition: metav1.Condition{
				Type:               string(gatewayv1.GatewayConditionAccepted),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.GatewayReasonListenersNotValid),
				Message:            "Listener 0 is conflicted.",
				ObservedGeneration: 1,
			},
		},
		{
			name: "multiple listeners, accepted, not accepted and conflicted",
			listeners: []gatewayv1.ListenerStatus{
				{
					Name: "accepted",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonAccepted),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonNoConflicts),
							ObservedGeneration: 1,
						},
					},
				},
				{
					Name: "conflict, unsupported protocol",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonUnsupportedProtocol),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonNoConflicts),
							ObservedGeneration: 1,
						},
					},
				},
				{
					Name: "protocol conflict",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonAccepted),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonProtocolConflict),
							ObservedGeneration: 1,
						},
					},
				},
			},
			expectedAcceptedCondition: metav1.Condition{
				Type:               string(gatewayv1.GatewayConditionAccepted),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.GatewayReasonListenersNotValid),
				ObservedGeneration: 1,
				Message:            "Listener 1 is not accepted. Listener 2 is conflicted.",
			},
		},
		{
			name: "one accepted and one unsupported protocol listener - gateway accepted with ListenersNotValid",
			listeners: []gatewayv1.ListenerStatus{
				{
					Name: "http",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonAccepted),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonNoConflicts),
							ObservedGeneration: 1,
						},
					},
				},
				{
					Name: "invalid",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonUnsupportedProtocol),
							ObservedGeneration: 1,
						},
						{
							Type:               string(gatewayv1.ListenerConditionConflicted),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonNoConflicts),
							ObservedGeneration: 1,
						},
					},
				},
			},
			expectedAcceptedCondition: metav1.Condition{
				Type:               string(gatewayv1.GatewayConditionAccepted),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.GatewayReasonListenersNotValid),
				ObservedGeneration: 1,
				Message:            "Listener 1 is not accepted.",
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(subt *testing.T) {
			gateway := gatewayConditionsAndListenersAwareT{
				Gateway: &gatewayv1.Gateway{
					Name:       "test",
					Namespace:  "default",
					Generation: 1,
					Status: gatewayv1.GatewayStatus{
						Listeners: tc.listeners,
					},
				},
			}

			k8sutils.SetAcceptedConditionOnGateway(gateway)
			acceptedCondition, found := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.GatewayConditionAccepted), gateway)
			require.True(t, found)
			// force the lastTransitionTime to be equal to properly compare the two conditions
			tc.expectedAcceptedCondition.LastTransitionTime = acceptedCondition.LastTransitionTime
			require.Equal(subt, tc.expectedAcceptedCondition, acceptedCondition)
		})
	}
}

func TestSetDataPlaneDeploymentListenPorts(t *testing.T) {
	testCases := []struct {
		name            string
		listeners       []gwtypes.Listener
		existingEnv     []corev1.EnvVar
		expectedEnvs    []corev1.EnvVar
		expectedPortMap map[int]int
		expectedError   error
	}{
		{
			name: "Only HTTP and HTTPS listener",
			listeners: []gwtypes.Listener{
				{
					Name:     "http",
					Protocol: gatewayv1.HTTPProtocolType,
					Port:     gatewayv1.PortNumber(80),
				},
				{
					Name:     "https",
					Protocol: gatewayv1.HTTPSProtocolType,
					Port:     gatewayv1.PortNumber(443),
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "80:8000,443:8443",
				},
			},
			expectedPortMap: map[int]int{
				80:  8000,
				443: 8443,
			},
		},
		{
			name: "HTTP and multiple TLS listeners",
			listeners: []gwtypes.Listener{
				{
					Name:     "http",
					Protocol: gatewayv1.HTTPProtocolType,
					Port:     gatewayv1.PortNumber(80),
				},
				{
					Name:     "tls-1",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(8899),
				},
				{
					Name:     "tls-2",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(9999),
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "80:8000,8899:8899,9999:9999",
				},
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8899 ssl reuseport,[::]:8899 ssl reuseport,0.0.0.0:9999 ssl reuseport,[::]:9999 ssl reuseport",
				},
			},
			expectedPortMap: map[int]int{
				80:   8000,
				8899: 8899,
				9999: 9999,
			},
		},
		{
			name: "TLS listener uses occupied port on Kong DP",
			listeners: []gwtypes.Listener{
				{
					Name:     "http",
					Protocol: gatewayv1.HTTPProtocolType,
					Port:     gatewayv1.PortNumber(80),
				},
				{
					Name:     "tls-1",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(7443),
				},
				{
					Name:     "tls-2",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(8443),
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "7443:7443,80:8000,8443:17410",
				},
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:7443 ssl reuseport,[::]:7443 ssl reuseport,0.0.0.0:17410 ssl reuseport,[::]:17410 ssl reuseport",
				},
			},
			expectedPortMap: map[int]int{
				80:   8000,
				7443: 7443,
				8443: 17410,
			},
		},
		{
			name: "TLS listener uses known port",
			listeners: []gwtypes.Listener{
				{
					Name:     "http",
					Protocol: gatewayv1.HTTPProtocolType,
					Port:     gatewayv1.PortNumber(80),
				},
				{
					Name:     "tls",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(445),
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "80:8000,445:16829",
				},
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:16829 ssl reuseport,[::]:16829 ssl reuseport",
				},
			},
			expectedPortMap: map[int]int{
				80:  8000,
				445: 16829,
			},
		},
		{
			name: "user-configured IPv6 stream listen address is preserved",
			listeners: []gwtypes.Listener{
				{
					Name:     "tls",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(445),
				},
			},
			existingEnv: []corev1.EnvVar{
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "[::]:16829 ssl reuseport",
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "445:16829",
				},
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "[::]:16829 ssl reuseport",
				},
			},
			expectedPortMap: map[int]int{
				445: 16829,
			},
		},
		{
			name: "user-configured IPv4 stream listen address is preserved",
			listeners: []gwtypes.Listener{
				{
					Name:     "tls",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(8899),
				},
			},
			existingEnv: []corev1.EnvVar{
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "127.0.0.1:8899 ssl reuseport",
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "8899:8899",
				},
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "127.0.0.1:8899 ssl reuseport",
				},
			},
			expectedPortMap: map[int]int{
				8899: 8899,
			},
		},
		{
			name: "user drops reuseport from stream listen",
			listeners: []gwtypes.Listener{
				{
					Name:     "tls",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(8899),
				},
			},
			existingEnv: []corev1.EnvVar{
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "[::]:8899 ssl",
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "8899:8899",
				},
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "[::]:8899 ssl",
				},
			},
			expectedPortMap: map[int]int{
				8899: 8899,
			},
		},
		{
			name: "user-configured extra stream listen options are preserved",
			listeners: []gwtypes.Listener{
				{
					Name:     "tls",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(8899),
				},
			},
			existingEnv: []corev1.EnvVar{
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8899 ssl reuseport backlog=16384",
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "8899:8899",
				},
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8899 ssl reuseport backlog=16384",
				},
			},
			expectedPortMap: map[int]int{
				8899: 8899,
			},
		},
		{
			name: "user-configured dual-stack stream listen is preserved",
			listeners: []gwtypes.Listener{
				{
					Name:     "tls",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(8899),
				},
			},
			existingEnv: []corev1.EnvVar{
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8899 ssl reuseport, [::]:8899 ssl reuseport",
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "8899:8899",
				},
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8899 ssl reuseport,[::]:8899 ssl reuseport",
				},
			},
			expectedPortMap: map[int]int{
				8899: 8899,
			},
		},
		{
			name: "dual-stack stream listen applies to every port in order",
			listeners: []gwtypes.Listener{
				{
					Name:     "tls-1",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(8899),
				},
				{
					Name:     "tls-2",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(9999),
				},
			},
			existingEnv: []corev1.EnvVar{
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8899 ssl reuseport, [::]:8899 ssl",
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "8899:8899,9999:9999",
				},
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8899 ssl reuseport,[::]:8899 ssl,0.0.0.0:9999 ssl reuseport,[::]:9999 ssl",
				},
			},
			expectedPortMap: map[int]int{
				8899: 8899,
				9999: 9999,
			},
		},
		{
			name: "unsupported protocol TCP in listeners",
			listeners: []gwtypes.Listener{
				{
					Name:     "http",
					Protocol: gatewayv1.HTTPProtocolType,
					Port:     gatewayv1.PortNumber(80),
				},
				{
					Name:     "https",
					Protocol: gatewayv1.HTTPSProtocolType,
					Port:     gatewayv1.PortNumber(443),
				},
				{
					Name:     "tcp",
					Protocol: gatewayv1.TCPProtocolType,
					Port:     gatewayv1.PortNumber(8888),
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "80:8000,443:8443,8888:8888",
				},
				{
					// TCP listener: stream entry without `ssl`.
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8888 reuseport,[::]:8888 reuseport",
				},
			},
			expectedPortMap: map[int]int{
				80:   8000,
				443:  8443,
				8888: 8888,
			},
		},
		{
			name: "TCP listener uses known port (reassigned)",
			listeners: []gwtypes.Listener{
				{
					Name:     "tcp",
					Protocol: gatewayv1.TCPProtocolType,
					Port:     gatewayv1.PortNumber(80),
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "80:16464",
				},
				{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:16464 reuseport,[::]:16464 reuseport",
				},
			},
			expectedPortMap: map[int]int{
				80: 16464,
			},
		},
		{
			name: "TCP and TLS listeners co-exist on stream proxy",
			listeners: []gwtypes.Listener{
				{
					Name:     "tcp",
					Protocol: gatewayv1.TCPProtocolType,
					Port:     gatewayv1.PortNumber(9000),
				},
				{
					Name:     "tls",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(9443),
				},
			},
			expectedEnvs: []corev1.EnvVar{
				{
					Name:  "KONG_PORT_MAPS",
					Value: "9000:9000,9443:9443",
				},
				{
					// TCP entries first (sorted), then TLS entries with `ssl`.
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:9000 reuseport,[::]:9000 reuseport,0.0.0.0:9443 ssl reuseport,[::]:9443 ssl reuseport",
				},
			},
			expectedPortMap: map[int]int{
				9000: 9000,
				9443: 9443,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			opts := operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name: consts.DataPlaneProxyContainerName,
										Env:  tc.existingEnv,
									},
								},
							},
						},
					},
				},
			}
			portMap, err := setDataPlaneDeploymentListenPorts(&opts, gatewayListenersAsEffective(tc.listeners...), ipfamily.Dual)
			if tc.expectedError != nil {
				require.EqualError(t, tc.expectedError, err.Error())
				return
			}
			require.NoError(t, err)

			container := k8sutils.GetPodContainerByName(&opts.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
			require.NotNil(t, container, "Should find proxy container")
			for _, env := range tc.expectedEnvs {
				require.Containsf(
					t, container.Env, env,
					"Should contain env %s with value %s",
					env.Name, env.Value,
				)
			}

			require.Truef(t, maps.Equal(tc.expectedPortMap, portMap),
				"listener port maps should equal: expected %v, actual %v",
				tc.expectedPortMap, portMap,
			)
		})
	}
}

func TestSetDataPlaneDeploymentListenPorts_IPFamily(t *testing.T) {
	listeners := []gwtypes.Listener{
		{
			Name:     "tls",
			Protocol: gatewayv1.TLSProtocolType,
			Port:     gatewayv1.PortNumber(8899),
		},
	}

	newOpts := func(userStreamListen string) operatorv1beta1.DataPlaneOptions {
		opts := operatorv1beta1.DataPlaneOptions{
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
		if userStreamListen != "" {
			opts.Deployment.PodTemplateSpec.Spec.Containers[0].Env = []corev1.EnvVar{
				{Name: "KONG_STREAM_LISTEN", Value: userStreamListen},
			}
		}
		return opts
	}

	for _, tt := range []struct {
		family   ipfamily.IPFamily
		expected string
	}{
		{family: ipfamily.IPv4, expected: "0.0.0.0:8899 ssl reuseport"},
		{family: ipfamily.IPv6, expected: "[::]:8899 ssl reuseport"},
		{family: ipfamily.Dual, expected: "0.0.0.0:8899 ssl reuseport,[::]:8899 ssl reuseport"},
	} {
		t.Run(tt.family.String(), func(t *testing.T) {
			opts := newOpts("")

			_, err := setDataPlaneDeploymentListenPorts(&opts, gatewayListenersAsEffective(listeners...), tt.family)
			require.NoError(t, err)

			container := k8sutils.GetPodContainerByName(&opts.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
			require.NotNil(t, container)
			assert.Equal(t, tt.expected, k8sutils.EnvValueByName(container.Env, "KONG_STREAM_LISTEN"))
		})
	}

	t.Run("unresolved IP family returns an error", func(t *testing.T) {
		for _, family := range []ipfamily.IPFamily{ipfamily.Auto, "unknown"} {
			opts := newOpts("")

			_, err := setDataPlaneDeploymentListenPorts(&opts, gatewayListenersAsEffective(listeners...), family)
			require.Error(t, err, "family %q should not silently fall back to IPv4", family)
		}
	})

	t.Run("user-configured KONG_STREAM_LISTEN with empty host resolves the wildcard per IP family", func(t *testing.T) {
		for _, tt := range []struct {
			family   ipfamily.IPFamily
			expected string
		}{
			{family: ipfamily.IPv4, expected: "0.0.0.0:8899 ssl"},
			{family: ipfamily.IPv6, expected: "[::]:8899 ssl"},
			{family: ipfamily.Dual, expected: "0.0.0.0:8899 ssl,[::]:8899 ssl"},
		} {
			t.Run(tt.family.String(), func(t *testing.T) {
				opts := newOpts(":8899 ssl")

				_, err := setDataPlaneDeploymentListenPorts(&opts, gatewayListenersAsEffective(listeners...), tt.family)
				require.NoError(t, err)

				container := k8sutils.GetPodContainerByName(&opts.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
				require.NotNil(t, container)
				assert.Equal(t, tt.expected, k8sutils.EnvValueByName(container.Env, "KONG_STREAM_LISTEN"))
			})
		}
	})
}

func TestSetDataPlaneIngressServicePorts(t *testing.T) {
	testCases := []struct {
		name             string
		listeners        []gwtypes.Listener
		listenersOptions []operatorv2beta1.GatewayConfigurationListenerOptions
		portMap          map[int]int
		expectedPorts    []operatorv1beta1.DataPlaneServicePort
		expectedError    error
	}{
		{
			name: "only valid listeners",
			listeners: []gwtypes.Listener{
				{
					Name:     "http",
					Protocol: gwtypes.HTTPProtocolType,
					Port:     gatewayv1.PortNumber(80),
				},
				{
					Name:     "https",
					Protocol: gatewayv1.HTTPSProtocolType,
					Port:     gatewayv1.PortNumber(443),
				},
				{
					Name:     "tls",
					Protocol: gatewayv1.TLSProtocolType,
					Port:     gatewayv1.PortNumber(9443),
				},
			},
			portMap: map[int]int{9443: 9443},
			expectedPorts: []operatorv1beta1.DataPlaneServicePort{
				{
					Name:       "http",
					Port:       80,
					Protocol:   corev1.ProtocolTCP,
					TargetPort: intstr.FromInt(consts.DataPlaneProxyPort),
				},
				{
					Name:       "https",
					Port:       443,
					Protocol:   corev1.ProtocolTCP,
					TargetPort: intstr.FromInt(consts.DataPlaneProxySSLPort),
				},
				{
					Name:       "tls",
					Port:       9443,
					Protocol:   corev1.ProtocolTCP,
					TargetPort: intstr.FromInt(9443),
				},
			},
		},
		{
			name: "UDP listener supported",
			listeners: []gwtypes.Listener{
				{
					Name:     "http",
					Protocol: gwtypes.HTTPProtocolType,
					Port:     gatewayv1.PortNumber(80),
				},
				{
					Name:     "udp",
					Protocol: gatewayv1.UDPProtocolType,
					Port:     gatewayv1.PortNumber(8899),
				},
			},
			portMap: map[int]int{8899: 8899},
			expectedPorts: []operatorv1beta1.DataPlaneServicePort{
				{
					Name:       "http",
					Port:       80,
					Protocol:   corev1.ProtocolTCP,
					TargetPort: intstr.FromInt(consts.DataPlaneProxyPort),
				},
				{
					Name:       "udp",
					Port:       8899,
					TargetPort: intstr.FromInt(8899),
					Protocol:   corev1.ProtocolUDP,
				},
			},
		},
		{
			name: "listener options sets nodeport",
			listeners: []gwtypes.Listener{
				{
					Name:     "http",
					Protocol: gwtypes.HTTPProtocolType,
					Port:     gatewayv1.PortNumber(80),
				},
				{
					Name:     "https",
					Protocol: gatewayv1.HTTPSProtocolType,
					Port:     gatewayv1.PortNumber(443),
				},
			},
			listenersOptions: []operatorv2beta1.GatewayConfigurationListenerOptions{
				{
					Name:     "http",
					NodePort: int32(30080),
				},
			},
			expectedPorts: []operatorv1beta1.DataPlaneServicePort{
				{
					Name:       "http",
					Port:       80,
					Protocol:   corev1.ProtocolTCP,
					TargetPort: intstr.FromInt(consts.DataPlaneProxyPort),
					NodePort:   int32(30080),
				},
				{
					Name:       "https",
					Port:       443,
					Protocol:   corev1.ProtocolTCP,
					TargetPort: intstr.FromInt(consts.DataPlaneProxySSLPort),
				},
			},
		},
		{
			name: "listener options' name does not match listener",
			listeners: []gwtypes.Listener{
				{
					Name:     "http",
					Protocol: gwtypes.HTTPProtocolType,
					Port:     gatewayv1.PortNumber(80),
				},
				{
					Name:     "https",
					Protocol: gatewayv1.HTTPSProtocolType,
					Port:     gatewayv1.PortNumber(443),
				},
			},
			listenersOptions: []operatorv2beta1.GatewayConfigurationListenerOptions{
				{
					Name:     "http-1",
					NodePort: int32(30080),
				},
			},
			expectedPorts: nil,
			expectedError: errors.New("GatewayConfiguration.spec.listenersOptions[0]: name 'http-1' not in gateway's listeners"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			opts := &operatorv1beta1.DataPlaneOptions{}
			err := setDataPlaneIngressServicePorts(opts, gatewayListenersAsEffective(tc.listeners...), tc.listenersOptions, tc.portMap)
			if tc.expectedError != nil {
				require.EqualError(t, err, tc.expectedError.Error())
				return
			}
			require.NoError(t, err)
			if tc.expectedPorts == nil {
				require.Nil(t, opts.Network.Services, "no ingress Service options expected")
				return
			}
			require.NotNil(t, opts.Network.Services)
			require.NotNil(t, opts.Network.Services.Ingress)
			require.Equal(t, tc.expectedPorts, opts.Network.Services.Ingress.Ports)
		})
	}
}

func TestGatewayStatusNeedsUpdate(t *testing.T) {
	customizeGateway := func(gateway gatewayv1.Gateway, opts ...func(*gatewayv1.Gateway)) *gatewayv1.Gateway {
		newGateway := gateway.DeepCopy()
		for _, opt := range opts {
			opt(newGateway)
		}
		return newGateway
	}

	listenerStatus := gatewayv1.ListenerStatus{
		SupportedKinds: []gwtypes.RouteGroupKind{
			{
				Kind: "HTTPRoute",
			},
		},
		Conditions: []metav1.Condition{
			{
				Type:   string(gatewayv1.GatewayConditionAccepted),
				Status: metav1.ConditionTrue,
				Reason: string(gatewayv1.GatewayReasonAccepted),
			},
			{
				Type:   string(gatewayv1.GatewayConditionProgrammed),
				Status: metav1.ConditionTrue,
				Reason: string(gatewayv1.GatewayReasonProgrammed),
			},
			{
				Type:   string(gatewayv1.ListenerConditionResolvedRefs),
				Status: metav1.ConditionTrue,
				Reason: string(gatewayv1.ListenerReasonResolvedRefs),
			},
		},
	}
	gateway := gatewayv1.Gateway{
		Status: gatewayv1.GatewayStatus{
			Conditions: []metav1.Condition{
				{
					Type:   string(gatewayv1.GatewayConditionAccepted),
					Status: metav1.ConditionTrue,
					Reason: string(gatewayv1.GatewayReasonAccepted),
				},
				{
					Type:   string(gatewayv1.GatewayConditionProgrammed),
					Status: metav1.ConditionTrue,
					Reason: string(gatewayv1.GatewayReasonProgrammed),
				},
			},
			Listeners: []gatewayv1.ListenerStatus{
				listenerStatus,
			},
		},
	}

	testCases := []struct {
		name        string
		needsUpdate bool
		oldGateway  gatewayConditionsAndListenersAwareT
		newGateway  gatewayConditionsAndListenersAwareT
	}{
		{
			name:        "no update needed",
			needsUpdate: false,
			oldGateway:  gatewayConditionsAndListenersAware(&gateway),
			newGateway:  gatewayConditionsAndListenersAware(&gateway),
		},
		{
			name:        "update needed, old is not accepted",
			needsUpdate: true,
			oldGateway: gatewayConditionsAndListenersAware(customizeGateway(gateway, func(g *gatewayv1.Gateway) {
				g.Status.Conditions[0].Status = metav1.ConditionFalse
				g.Status.Conditions[0].Reason = string(gatewayv1.GatewayReasonInvalid)
			})),
			newGateway: gatewayConditionsAndListenersAware(&gateway),
		},
		{
			name:        "update needed, different amount of listeners",
			needsUpdate: true,
			oldGateway:  gatewayConditionsAndListenersAware(&gateway),
			newGateway: gatewayConditionsAndListenersAware(customizeGateway(gateway, func(g *gatewayv1.Gateway) {
				g.Status.Listeners = append(g.Status.Listeners, listenerStatus)
			})),
		},
		{
			name:        "update needed, different amount of listeners' condition",
			needsUpdate: true,
			oldGateway:  gatewayConditionsAndListenersAware(&gateway),
			newGateway: gatewayConditionsAndListenersAware(customizeGateway(gateway, func(g *gatewayv1.Gateway) {
				g.Status.Listeners[0].Conditions = append(g.Status.Listeners[0].Conditions,
					metav1.Condition{
						Type:   string(gatewayv1.ListenerConditionConflicted),
						Status: metav1.ConditionFalse,
						Reason: string(gatewayv1.ListenerReasonHostnameConflict),
					},
				)
			})),
		},
		{
			name:        "update needed, different supportedkinds",
			needsUpdate: true,
			oldGateway: gatewayConditionsAndListenersAware(customizeGateway(gateway, func(g *gatewayv1.Gateway) {
				g.Status.Listeners[0].SupportedKinds = []gwtypes.RouteGroupKind{}
			})),
			newGateway: gatewayConditionsAndListenersAware(&gateway),
		},
		{
			name:        "update needed, different listener conditions",
			needsUpdate: true,
			oldGateway: gatewayConditionsAndListenersAware(customizeGateway(gateway, func(g *gatewayv1.Gateway) {
				g.Status.Listeners[0].Conditions[0].Status = metav1.ConditionFalse
				g.Status.Listeners[0].Conditions[0].Reason = string(gatewayv1.ListenerReasonInvalid)
			})),
			newGateway: gatewayConditionsAndListenersAware(&gateway),
		},
		{
			name:        "update needed, unsorted listener conditions",
			needsUpdate: true,
			oldGateway: gatewayConditionsAndListenersAware(customizeGateway(gateway, func(g *gatewayv1.Gateway) {
				g.Status.Listeners[0].Conditions = []metav1.Condition{
					{
						Type:   string(gatewayv1.GatewayConditionAccepted),
						Status: metav1.ConditionTrue,
						Reason: string(gatewayv1.GatewayReasonAccepted),
					},
					{
						Type:   string(gatewayv1.ListenerConditionResolvedRefs),
						Status: metav1.ConditionTrue,
						Reason: string(gatewayv1.ListenerReasonResolvedRefs),
					},
					{
						Type:   string(gatewayv1.GatewayConditionProgrammed),
						Status: metav1.ConditionTrue,
						Reason: string(gatewayv1.GatewayReasonProgrammed),
					},
				}
			})),
			newGateway: gatewayConditionsAndListenersAware(&gateway),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.needsUpdate, gatewayStatusNeedsUpdate(tc.oldGateway, tc.newGateway))
		})
	}
}

type getSupportedKindsWithResolvedRefsConditionTestCase struct {
	name                          string
	gatewayNamespace              string
	listener                      gwtypes.Listener
	referenceGrants               []client.Object
	secrets                       []client.Object
	expectedSupportedKinds        []gwtypes.RouteGroupKind
	expectedResolvedRefsCondition metav1.Condition
}

func TestGetSupportedKindsWithResolvedRefsCondition(t *testing.T) {
	var generation int64 = 1
	ca := helpers.CreateCA(t)

	testCases := []getSupportedKindsWithResolvedRefsConditionTestCase{
		{
			name: "no tls, HTTP protocol, no allowed routes",
			listener: gwtypes.Listener{
				Protocol: gwtypes.HTTPProtocolType,
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "GRPCRoute",
				},
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.ListenerReasonResolvedRefs),
				Message:            "Listeners' references are accepted.",
				ObservedGeneration: generation,
			},
		},
		{
			name: "no tls, UDP protocol, no allowed routes",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.UDPProtocolType,
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "UDPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.ListenerReasonResolvedRefs),
				Message:            "Listeners' references are accepted.",
				ObservedGeneration: generation,
			},
		},
		{
			name: "no tls, TCP protocol, no allowed routes",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.TCPProtocolType,
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "TCPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.ListenerReasonResolvedRefs),
				Message:            "Listeners' references are accepted.",
				ObservedGeneration: generation,
			},
		},
		{
			name: "no tls, HTTP protocol, HTTP and UDP routes",
			listener: gwtypes.Listener{
				Protocol: gwtypes.HTTPProtocolType,
				AllowedRoutes: &gwtypes.AllowedRoutes{
					Kinds: []gwtypes.RouteGroupKind{
						{
							Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
							Kind:  "HTTPRoute",
						},
						{
							Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
							Kind:  "UDPRoute",
						},
					},
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerReasonInvalidRouteKinds),
				Message:            "Route UDPRoute not supported.",
				ObservedGeneration: generation,
			},
		},
		{
			name: "no tls, HTTPS protocol, HTTP and GRPC routes",
			listener: gwtypes.Listener{
				Protocol: gwtypes.HTTPSProtocolType,
				AllowedRoutes: &gwtypes.AllowedRoutes{
					Kinds: []gwtypes.RouteGroupKind{
						{
							Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
							Kind:  "HTTPRoute",
						},
						{
							Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
							Kind:  "GRPCRoute",
						},
					},
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "GRPCRoute",
				},
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.ListenerReasonResolvedRefs),
				Message:            "Listeners' references are accepted.",
				ObservedGeneration: generation,
			},
		},
		{
			name:             "tls well-formed, no cross-namespace reference",
			gatewayNamespace: "default",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.HTTPSProtocolType,
				TLS: &gatewayv1.ListenerTLSConfig{
					Mode: new(gatewayv1.TLSModeTerminate),
					CertificateRefs: []gatewayv1.SecretObjectReference{
						{
							Name: "test-secret",
						},
					},
				},
			},
			secrets: []client.Object{
				&corev1.Secret{
					Name:      "test-secret",
					Namespace: "default",
					Data: map[string][]byte{
						"tls.crt": ca.CertPEM.Bytes(),
						"tls.key": ca.KeyPEM.Bytes(),
					},
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "GRPCRoute",
				},
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.ListenerReasonResolvedRefs),
				Message:            "Listeners' references are accepted.",
				ObservedGeneration: generation,
			},
		},
		{
			name:             "tls with passthrough, HTTPS protocol, no allowed routes",
			gatewayNamespace: "default",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.HTTPSProtocolType,
				TLS: &gatewayv1.ListenerTLSConfig{
					Mode: new(gatewayv1.TLSModePassthrough),
					CertificateRefs: []gatewayv1.SecretObjectReference{
						{
							Name: "test-secret",
						},
					},
				},
			},
			secrets: []client.Object{
				&corev1.Secret{
					Name:      "test-secret",
					Namespace: "default",
					Data: map[string][]byte{
						"tls.crt": ca.CertPEM.Bytes(),
						"tls.key": ca.KeyPEM.Bytes(),
					},
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "GRPCRoute",
				},
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerReasonInvalidCertificateRef),
				Message:            "Only Terminate mode is supported.",
				ObservedGeneration: generation,
			},
		},
		{
			name:             "tls bad-formed, multiple TLS secrets no cross-namespace reference",
			gatewayNamespace: "default",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.HTTPSProtocolType,
				TLS: &gatewayv1.ListenerTLSConfig{
					Mode: new(gatewayv1.TLSModeTerminate),
					CertificateRefs: []gatewayv1.SecretObjectReference{
						{
							Name: "test-secret",
						},
						{
							Name: "test-secret-2",
						},
					},
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "GRPCRoute",
				},
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				Reason:             string(kcfggateway.ListenerReasonTooManyTLSSecrets),
				Message:            "Only one certificate per listener is supported.",
				ObservedGeneration: generation,
			},
		},
		{
			name:             "tls passthrough, TLS protocol, no certificate refs",
			gatewayNamespace: "default",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.TLSProtocolType,
				TLS: &gatewayv1.ListenerTLSConfig{
					Mode: new(gatewayv1.TLSModePassthrough),
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "TLSRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.ListenerReasonResolvedRefs),
				Message:            "Listeners' references are accepted.",
				ObservedGeneration: generation,
			},
		},
		{
			name:             "tls bad-formed, no tls secret, no cross-namespace reference",
			gatewayNamespace: "default",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.HTTPSProtocolType,
				TLS: &gatewayv1.ListenerTLSConfig{
					Mode: new(gatewayv1.TLSModeTerminate),
					CertificateRefs: []gatewayv1.SecretObjectReference{
						{
							Name: "test-secret",
						},
					},
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "GRPCRoute",
				},
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerReasonInvalidCertificateRef),
				Message:            "Referenced secret default/test-secret does not exist.",
				ObservedGeneration: generation,
			},
		},
		{
			name:             "tls bad-formed, bad group and kind of tls secret, no cross-namespace reference",
			gatewayNamespace: "default",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.HTTPSProtocolType,
				TLS: &gatewayv1.ListenerTLSConfig{
					Mode: new(gatewayv1.TLSModeTerminate),
					CertificateRefs: []gatewayv1.SecretObjectReference{
						{
							Name:  "test-secret",
							Group: (*gwtypes.Group)(new("bad-group")),
							Kind:  (*gwtypes.Kind)(new("bad-kind")),
						},
					},
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "GRPCRoute",
				},
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerReasonInvalidCertificateRef),
				Message:            "Group bad-group not supported in CertificateRef. Kind bad-kind not supported in CertificateRef.",
				ObservedGeneration: generation,
			},
		},
		{
			name:             "tls bad-formed, invalid cert and key",
			gatewayNamespace: "default",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.HTTPSProtocolType,
				TLS: &gatewayv1.ListenerTLSConfig{
					Mode: new(gatewayv1.TLSModeTerminate),
					CertificateRefs: []gatewayv1.SecretObjectReference{
						{
							Name: "test-secret",
						},
					},
				},
			},
			secrets: []client.Object{
				&corev1.Secret{
					Name:      "test-secret",
					Namespace: "default",
					Data: map[string][]byte{
						"tls.crt": []byte("invalid-cert"),
						"tls.key": []byte("invalid-key"),
					},
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "GRPCRoute",
				},
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerReasonInvalidCertificateRef),
				Message:            "Referenced secret does not contain a valid TLS certificate.",
				ObservedGeneration: generation,
			},
		},
		{
			name:             "tls well-formed, with allowed cross-namespace reference",
			gatewayNamespace: "default",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.HTTPSProtocolType,
				TLS: &gatewayv1.ListenerTLSConfig{
					Mode: new(gatewayv1.TLSModeTerminate),
					CertificateRefs: []gatewayv1.SecretObjectReference{
						{
							Name:      "test-secret",
							Namespace: (*gatewayv1.Namespace)(new("other-namespace")),
						},
					},
				},
			},
			secrets: []client.Object{
				&corev1.Secret{
					Name:      "test-secret",
					Namespace: "other-namespace",
					Data: map[string][]byte{
						"tls.crt": ca.CertPEM.Bytes(),
						"tls.key": ca.KeyPEM.Bytes(),
					},
				},
			},
			referenceGrants: []client.Object{
				&gwtypes.ReferenceGrant{
					Namespace: "other-namespace",
					Spec: gwtypes.ReferenceGrantSpec{
						From: []gwtypes.ReferenceGrantFrom{
							{
								Group:     gatewayv1.GroupName,
								Kind:      "Gateway",
								Namespace: "default",
							},
						},
						To: []gwtypes.ReferenceGrantTo{
							{
								Group: "",
								Kind:  "Secret",
								Name:  (new(gwtypes.ObjectName("test-secret"))),
							},
						},
					},
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "GRPCRoute",
				},
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.ListenerReasonResolvedRefs),
				Message:            "Listeners' references are accepted.",
				ObservedGeneration: generation,
			},
		},
		{
			name:             "tls well-formed, with not allowed cross-namespace reference",
			gatewayNamespace: "default",
			listener: gwtypes.Listener{
				Protocol: gatewayv1.HTTPSProtocolType,
				TLS: &gatewayv1.ListenerTLSConfig{
					Mode: new(gatewayv1.TLSModeTerminate),
					CertificateRefs: []gatewayv1.SecretObjectReference{
						{
							Name:      "test-secret",
							Namespace: (*gatewayv1.Namespace)(new("other-namespace")),
						},
					},
				},
			},
			secrets: []client.Object{
				&corev1.Secret{
					Name:      "test-secret",
					Namespace: "other-namespace",
					Data: map[string][]byte{
						"tls.crt": ca.CertPEM.Bytes(),
						"tls.key": ca.KeyPEM.Bytes(),
					},
				},
			},
			expectedSupportedKinds: []gwtypes.RouteGroupKind{
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "GRPCRoute",
				},
				{
					Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
					Kind:  "HTTPRoute",
				},
			},
			expectedResolvedRefsCondition: metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionResolvedRefs),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerReasonRefNotPermitted),
				Message:            "Secret other-namespace/test-secret reference not allowed by any ReferenceGrant.",
				ObservedGeneration: generation,
			},
		},
	}

	// The same expectations must hold whichever ReferenceGrant version the
	// cluster serves.
	for _, gv := range []schema.GroupVersion{
		schema.GroupVersion(gatewayv1.GroupVersion),
		schema.GroupVersion(gatewayv1beta1.GroupVersion),
	} {
		t.Run(gv.Version, func(t *testing.T) {
			runGetSupportedKindsWithResolvedRefsConditionCases(t, gv, testCases, generation)
		})
	}
}

// runGetSupportedKindsWithResolvedRefsConditionCases runs the table against one
// served ReferenceGrant version, re-typing the grant fixtures to match it.
func runGetSupportedKindsWithResolvedRefsConditionCases(
	t *testing.T,
	gv schema.GroupVersion,
	testCases []getSupportedKindsWithResolvedRefsConditionTestCase,
	generation int64,
) {
	for _, tc := range testCases {

		ctx := t.Context()
		client := fakectrlruntimeclient.
			NewClientBuilder().
			WithScheme(scheme.Get()).
			WithObjects(referencegranthelpers.AsVersion(gv, tc.referenceGrants)...).
			WithObjects(tc.secrets...).
			Build()

		t.Run(tc.name, func(t *testing.T) {
			gateway := &gwtypes.Gateway{
				APIVersion: gatewayv1.GroupVersion.String(),
				Kind:       "Gateway",
				Namespace:  tc.gatewayNamespace,
			}
			supportedKinds, resolvedRefsCondition, _, err := getSupportedKindsWithResolvedRefsCondition(
				ctx,
				client,
				gv,
				gateway,
				gateway,
				generation,
				tc.listener,
				nil,
				nil,
			)

			require.NoError(t, err)
			assert.Equal(t, tc.expectedSupportedKinds, supportedKinds)
			// force the transitionTimes to be equal to properly assert the conditions are equal
			resolvedRefsCondition.LastTransitionTime = tc.expectedResolvedRefsCondition.LastTransitionTime
			assert.Equal(t, tc.expectedResolvedRefsCondition, resolvedRefsCondition)
		})
	}
}

func TestGatewayConfigDataPlaneOptionsToDataPlaneOptions(t *testing.T) {
	testCases := []struct {
		name                  string
		gatewayConfigNS       string
		opts                  GatewayConfigDataPlaneOptions
		expectedDataPlaneOpts *operatorv1beta1.DataPlaneOptions
	}{
		{
			name:            "empty options",
			gatewayConfigNS: "default",
			opts:            GatewayConfigDataPlaneOptions{},
			expectedDataPlaneOpts: &operatorv1beta1.DataPlaneOptions{
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Type: corev1.ServiceTypeLoadBalancer,
						},
					},
				},
			},
		},
		{
			name:            "deployment options",
			gatewayConfigNS: "default",
			opts: GatewayConfigDataPlaneOptions{
				Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv2beta1.DeploymentOptions{
						Annotations: map[string]string{
							"deployment-annotation": "value",
						},
						Labels: map[string]string{
							"deployment-label": "value",
						},
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name: "test-container",
									},
								},
							},
						},
					},
				},
			},
			expectedDataPlaneOpts: &operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						Annotations: map[string]string{
							"deployment-annotation": "value",
						},
						Labels: map[string]string{
							"deployment-label": "value",
						},
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name: "test-container",
									},
								},
							},
						},
					},
				},
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Type: corev1.ServiceTypeLoadBalancer,
						},
					},
				},
			},
		},
		{
			name:            "plugins to install (same namespace)",
			gatewayConfigNS: "default",
			opts: GatewayConfigDataPlaneOptions{
				PluginsToInstall: []operatorv2beta1.NamespacedName{
					{
						Name: "plugin1",
					},
					{
						Name:      "plugin2",
						Namespace: "default",
					},
				},
			},
			expectedDataPlaneOpts: &operatorv1beta1.DataPlaneOptions{
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Type: corev1.ServiceTypeLoadBalancer,
						},
					},
				},
				PluginsToInstall: []operatorv1beta1.NamespacedName{
					{
						Name:      "plugin1",
						Namespace: "default",
					},
					{
						Name:      "plugin2",
						Namespace: "default",
					},
				},
			},
		},
		{
			name:            "plugins to install (different namespace)",
			gatewayConfigNS: "default",
			opts: GatewayConfigDataPlaneOptions{
				PluginsToInstall: []operatorv2beta1.NamespacedName{
					{
						Name: "plugin1",
					},
					{
						Name:      "plugin2",
						Namespace: "other",
					},
				},
			},
			expectedDataPlaneOpts: &operatorv1beta1.DataPlaneOptions{
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Type: corev1.ServiceTypeLoadBalancer,
						},
					},
				},
				PluginsToInstall: []operatorv1beta1.NamespacedName{
					{
						Name:      "plugin1",
						Namespace: "default",
					},
					{
						Name:      "plugin2",
						Namespace: "other",
					},
				},
			},
		},
		{
			name:            "network services options with ingress",
			gatewayConfigNS: "default",
			opts: GatewayConfigDataPlaneOptions{
				Network: operatorv2beta1.GatewayConfigDataPlaneNetworkOptions{
					Services: &operatorv2beta1.GatewayConfigDataPlaneServices{
						Ingress: &operatorv2beta1.GatewayConfigServiceOptions{
							Name: new("custom-ingress"),
							Annotations: map[string]string{
								"service.beta.kubernetes.io/aws-load-balancer-type": "nlb",
							},
						},
					},
				},
			},
			expectedDataPlaneOpts: &operatorv1beta1.DataPlaneOptions{
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Name: new("custom-ingress"),
							Annotations: map[string]string{
								"service.beta.kubernetes.io/aws-load-balancer-type": "nlb",
							},
						},
					},
				},
			},
		},
		{
			name:            "PodDisruptionBudget",
			gatewayConfigNS: "default",
			opts: GatewayConfigDataPlaneOptions{
				Resources: &operatorv2beta1.GatewayConfigDataPlaneResources{
					PodDisruptionBudget: &operatorv2beta1.PodDisruptionBudget{
						Spec: operatorv2beta1.PodDisruptionBudgetSpec{
							MinAvailable: new(intstr.FromInt(1)),
						},
					},
				},
			},
			expectedDataPlaneOpts: &operatorv1beta1.DataPlaneOptions{
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Type: corev1.ServiceTypeLoadBalancer,
						},
					},
				},
				Resources: operatorv1beta1.DataPlaneResources{
					PodDisruptionBudget: &operatorv1beta1.PodDisruptionBudget{
						Spec: operatorv1beta1.PodDisruptionBudgetSpec{
							MinAvailable: new(intstr.FromInt(1)),
						},
					},
				},
			},
		},
		{
			name:            "service labels",
			gatewayConfigNS: "default",
			opts: GatewayConfigDataPlaneOptions{
				Network: operatorv2beta1.GatewayConfigDataPlaneNetworkOptions{
					Services: &operatorv2beta1.GatewayConfigDataPlaneServices{
						Ingress: &operatorv2beta1.GatewayConfigServiceOptions{
							Labels: map[operatorv2beta1.LabelName]operatorv2beta1.LabelValue{
								"my-label": "my-value",
							},
						},
					},
				},
			},
			expectedDataPlaneOpts: &operatorv1beta1.DataPlaneOptions{
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Labels: map[operatorv1beta1.LabelName]operatorv1beta1.LabelValue{
								"my-label": "my-value",
							},
						},
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := gatewayConfigDataPlaneOptionsToDataPlaneOptions(tc.gatewayConfigNS, tc.opts)
			assert.Equal(t, tc.expectedDataPlaneOpts, result)
		})
	}
}

func TestCountAttachedRoutesForGatewayListener(t *testing.T) {
	testCases := []struct {
		Name           string
		Gateway        gwtypes.Gateway
		Objects        []client.Object
		ExpectedRoutes []int32
		ExpectedError  []error
	}{
		{
			Name: "no routes",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{0},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 HTTPRoute in the same namespace as the Gateway",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.HTTPRoute{
					Name:      "route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 HTTPRoute in a different namespace than the Gateway",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.HTTPRoute{
					Name:      "route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{0},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 HTTPRoute in a different namespace than the Gateway but allowed through 'All' namespace selector",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromAll),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.HTTPRoute{
					Name:      "route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "2 HTTPRoutes, 1 matching the Gateway's namespace and 1 not",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.HTTPRoute{
					Name:      "route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
				&gwtypes.HTTPRoute{
					Name:      "route-2",
					Namespace: "test-namespace",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "2 HTTPRoutes, both matching due to 'All' selector used",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromAll),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.HTTPRoute{
					Name:      "route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
				&gwtypes.HTTPRoute{
					Name:      "route-2",
					Namespace: "test-namespace",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{2},
			ExpectedError:  []error{nil},
		},
		{
			Name: "2 HTTPRoutes, only one matching listener hostname intersection",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							Hostname: new(gatewayv1.Hostname("*.example.com")),
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.HTTPRoute{
					Name:      "route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
						Hostnames: []gatewayv1.Hostname{gatewayv1.Hostname("api.example.com")},
					},
				},
				&gwtypes.HTTPRoute{
					Name:      "route-2",
					Namespace: "test-namespace",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
						Hostnames: []gatewayv1.Hostname{gatewayv1.Hostname("api.example.net")},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 HTTPRoute, not matching due to namespace label selector not matching",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSelector),
									Selector: &metav1.LabelSelector{
										MatchLabels: map[string]string{
											"kubernetes.io/metadata.name": "test-namespace-non-existing",
										},
									},
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.HTTPRoute{
					Name:      "route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{0},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 HTTPRoute, matching thanks to namespace label selector matching",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSelector),
									Selector: &metav1.LabelSelector{
										MatchLabels: map[string]string{
											"kubernetes.io/metadata.name": "test-namespace-2",
										},
									},
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&corev1.Namespace{
					Name: "test-namespace-2",
					Labels: map[string]string{
						"kubernetes.io/metadata.name": "test-namespace-2",
					},
				},
				&gwtypes.HTTPRoute{
					Name:      "route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "HTTPRoutes in multiple namespaces matched by the namespace selector",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSelector),
									Selector: &metav1.LabelSelector{
										MatchLabels: map[string]string{"team": "blue"},
									},
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&corev1.Namespace{
					Name:   "ns-a",
					Labels: map[string]string{"team": "blue"},
				},
				&corev1.Namespace{
					Name:   "ns-b",
					Labels: map[string]string{"team": "blue"},
				},
				&corev1.Namespace{
					Name:   "ns-c",
					Labels: map[string]string{"team": "red"},
				},
				&gwtypes.HTTPRoute{
					Name:      "route-a",
					Namespace: "ns-a",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
				&gwtypes.HTTPRoute{
					Name:      "route-b",
					Namespace: "ns-b",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
				&gwtypes.HTTPRoute{
					Name:      "route-c",
					Namespace: "ns-c",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{2},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 TLSRoute in the same namespace as the Gateway",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("tls"),
							Protocol: gwtypes.TLSProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.TLSRoute{
					Name:      "tls-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.TLSRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 TLSRoute in a different namespace than the Gateway",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("tls"),
							Protocol: gwtypes.TLSProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.TLSRoute{
					Name:      "tls-route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.TLSRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{0},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 TLSRoute in a different namespace but allowed through 'All' namespace selector",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("tls"),
							Protocol: gwtypes.TLSProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromAll),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.TLSRoute{
					Name:      "tls-route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.TLSRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "2 TLSRoutes, only one matching listener hostname intersection",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("tls"),
							Protocol: gwtypes.TLSProtocolType,
							Hostname: new(gatewayv1.Hostname("*.example.com")),
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.TLSRoute{
					Name:      "tls-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.TLSRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
						Hostnames: []gatewayv1.Hostname{"tls.example.com"},
					},
				},
				&gwtypes.TLSRoute{
					Name:      "tls-route-2",
					Namespace: "test-namespace",
					Spec: gwtypes.TLSRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
						Hostnames: []gatewayv1.Hostname{"tls.example.net"},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 TLSRoute matching via sectionName",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("tls"),
							Protocol: gwtypes.TLSProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.TLSRoute{
					Name:      "tls-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.TLSRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:        gwtypes.ObjectName("test-gw"),
									Group:       (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:        new(gwtypes.Kind("Gateway")),
									SectionName: new(gatewayv1.SectionName("tls")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 TLSRoute not matching due to wrong sectionName",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("tls"),
							Protocol: gwtypes.TLSProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.TLSRoute{
					Name:      "tls-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.TLSRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:        gwtypes.ObjectName("test-gw"),
									Group:       (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:        new(gwtypes.Kind("Gateway")),
									SectionName: new(gatewayv1.SectionName("other-listener")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{0},
			ExpectedError:  []error{nil},
		},
		{
			Name: "TLS listener with explicit TLSRoute kind in AllowedRoutes",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("tls"),
							Protocol: gwtypes.TLSProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
								Kinds: []gwtypes.RouteGroupKind{
									{
										Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
										Kind:  "TLSRoute",
									},
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.TLSRoute{
					Name:      "tls-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.TLSRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "TLS listener with duplicate TLSRoute kind in AllowedRoutes does not double-count",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("tls"),
							Protocol: gwtypes.TLSProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
								Kinds: []gwtypes.RouteGroupKind{
									{
										Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
										Kind:  "TLSRoute",
									},
									{
										Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
										Kind:  "TLSRoute",
									},
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.TLSRoute{
					Name:      "tls-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.TLSRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "TLS listener with namespace label selector matching TLSRoute",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("tls"),
							Protocol: gwtypes.TLSProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSelector),
									Selector: &metav1.LabelSelector{
										MatchLabels: map[string]string{
											"kubernetes.io/metadata.name": "test-namespace-2",
										},
									},
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&corev1.Namespace{
					Name: "test-namespace-2",
					Labels: map[string]string{
						"kubernetes.io/metadata.name": "test-namespace-2",
					},
				},
				&gwtypes.TLSRoute{
					Name:      "tls-route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.TLSRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 GRPCRoute in the same namespace as the Gateway",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.GRPCRoute{
					Name:      "grpc-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.GRPCRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 GRPCRoute in a different namespace than the Gateway",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.GRPCRoute{
					Name:      "grpc-route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.GRPCRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{0},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 GRPCRoute in a different namespace but allowed through 'All' namespace selector",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromAll),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.GRPCRoute{
					Name:      "grpc-route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.GRPCRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "2 GRPCRoutes, only one matching listener hostname intersection",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							Hostname: new(gatewayv1.Hostname("*.example.com")),
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.GRPCRoute{
					Name:      "grpc-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.GRPCRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
						Hostnames: []gatewayv1.Hostname{gatewayv1.Hostname("grpc.example.com")},
					},
				},
				&gwtypes.GRPCRoute{
					Name:      "grpc-route-2",
					Namespace: "test-namespace",
					Spec: gwtypes.GRPCRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
						Hostnames: []gatewayv1.Hostname{gatewayv1.Hostname("grpc.example.net")},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 GRPCRoute matching via sectionName",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.GRPCRoute{
					Name:      "grpc-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.GRPCRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:        gwtypes.ObjectName("test-gw"),
									Group:       (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:        new(gwtypes.Kind("Gateway")),
									SectionName: new(gatewayv1.SectionName("http")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 GRPCRoute not matching due to wrong sectionName",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.GRPCRoute{
					Name:      "grpc-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.GRPCRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:        gwtypes.ObjectName("test-gw"),
									Group:       (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:        new(gwtypes.Kind("Gateway")),
									SectionName: new(gatewayv1.SectionName("other-listener")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{0},
			ExpectedError:  []error{nil},
		},
		{
			Name: "HTTP listener with explicit GRPCRoute kind in AllowedRoutes",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
								Kinds: []gwtypes.RouteGroupKind{
									{
										Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
										Kind:  "GRPCRoute",
									},
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.GRPCRoute{
					Name:      "grpc-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.GRPCRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "HTTP listener with duplicate GRPCRoute kind in AllowedRoutes does not double-count",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
								Kinds: []gwtypes.RouteGroupKind{
									{
										Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
										Kind:  "GRPCRoute",
									},
									{
										Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
										Kind:  "GRPCRoute",
									},
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.GRPCRoute{
					Name:      "grpc-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.GRPCRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "HTTP listener with namespace label selector matching GRPCRoute",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSelector),
									Selector: &metav1.LabelSelector{
										MatchLabels: map[string]string{
											"kubernetes.io/metadata.name": "test-namespace-2",
										},
									},
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&corev1.Namespace{
					Name: "test-namespace-2",
					Labels: map[string]string{
						"kubernetes.io/metadata.name": "test-namespace-2",
					},
				},
				&gwtypes.GRPCRoute{
					Name:      "grpc-route-1",
					Namespace: "test-namespace-2",
					Spec: gwtypes.GRPCRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:      gwtypes.ObjectName("test-gw"),
									Namespace: (*gwtypes.Namespace)(new("test-namespace")),
									Group:     (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:      new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "Multiple ParentRefs: parentRef pointing to a different Gateway with same listener sectionName should not be counted",
			// Gateway A — the one we reconcile.
			// Has two HTTP listeners: "l1" and "l2".
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "gw-a",
					Namespace: "default",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("l1"),
							Protocol: gwtypes.HTTPProtocolType,
							Port:     80,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
						{
							Name:     gatewayv1.SectionName("l2"),
							Protocol: gwtypes.HTTPProtocolType,
							Port:     81,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.Gateway{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
					Name:       "gw-b",
					Namespace:  "default",
					Spec: gwtypes.GatewaySpec{
						Listeners: []gwtypes.Listener{
							{
								Name:     gatewayv1.SectionName("l2"),
								Protocol: gwtypes.HTTPProtocolType,
								Port:     82,
							},
						},
					},
				},

				// Multi-parent HTTPRoute:
				//   - parentRef[0] → gw-a, sectionName=l1
				//   - parentRef[1] → gw-b, sectionName=l2  (NOT gw-a)
				// So this route should contribute exactly 1 to gw-a.l1 and 0 to gw-a.l2.
				&gwtypes.HTTPRoute{
					Name:      "multi-parent-route",
					Namespace: "default",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Group:       (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:        new(gwtypes.Kind("Gateway")),
									Name:        gatewayv1.ObjectName("gw-a"),
									SectionName: new(gatewayv1.SectionName("l1")),
								},
								{
									Group:       (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:        new(gwtypes.Kind("Gateway")),
									Name:        gatewayv1.ObjectName("gw-b"),
									SectionName: new(gatewayv1.SectionName("l2")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1, 0},
			ExpectedError:  []error{nil, nil},
		},
		{
			Name: "Multiple ParentRefs: parentRef pointing to a different Gateway with same name but different namespace should not be counted",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "gw-1",
					Namespace: "ns-a",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("http"),
							Protocol: gwtypes.HTTPProtocolType,
							Port:     80,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromAll),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				// gw-1 in namespace "ns-b" — a *different* Gateway that happens to share the name.
				&gwtypes.Gateway{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
					Name:       "gw-1",
					Namespace:  "ns-b",
					Spec: gwtypes.GatewaySpec{
						Listeners: []gwtypes.Listener{
							{
								Name:     gatewayv1.SectionName("http-1"),
								Protocol: gwtypes.HTTPProtocolType,
								Port:     80,
							},
						},
					},
				},

				// Route lives in ns-b, parentRef has no explicit Namespace, so per Gateway API
				// spec it defaults to the Route's namespace (ns-b). It targets ns-b/gw-1, NOT ns-a/gw-1.
				&gwtypes.HTTPRoute{
					Name:      "route-targeting-ns-b-gw",
					Namespace: "ns-b",
					Spec: gwtypes.HTTPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
									Name:  gatewayv1.ObjectName("gw-1"),
									// Namespace intentionally omitted — defaults to "ns-b".
								},
								{
									Group:       (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:        new(gwtypes.Kind("Gateway")),
									Name:        gatewayv1.ObjectName("gw-1"),
									Namespace:   (*gwtypes.Namespace)(new("ns-a")),
									SectionName: new(gatewayv1.SectionName("http-1")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{0, 0},
			ExpectedError:  []error{nil, nil},
		},
		{
			Name: "1 UDPRoute in the same namespace as the Gateway",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("udp"),
							Protocol: gwtypes.UDPProtocolType,
							Port:     53,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.UDPRoute{
					Name:      "udp-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.UDPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 UDPRoute not matching due to wrong sectionName",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("udp"),
							Protocol: gwtypes.UDPProtocolType,
							Port:     53,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.UDPRoute{
					Name:      "udp-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.UDPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:        gwtypes.ObjectName("test-gw"),
									Group:       (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:        new(gwtypes.Kind("Gateway")),
									SectionName: new(gatewayv1.SectionName("other-listener")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{0},
			ExpectedError:  []error{nil},
		},
		{
			Name: "1 UDPRoute not matching due to wrong port",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("udp"),
							Protocol: gwtypes.UDPProtocolType,
							Port:     53,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.UDPRoute{
					Name:      "udp-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.UDPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
									Port:  new(gatewayv1.PortNumber(8080)),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{0},
			ExpectedError:  []error{nil},
		},
		{
			Name: "UDP listener with explicit UDPRoute kind in AllowedRoutes",
			Gateway: gwtypes.Gateway{
				TypeMeta: metav1.TypeMeta{
					APIVersion: gatewayv1.GroupVersion.String(),
					Kind:       "Gateway",
				},
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-gw",
					Namespace: "test-namespace",
				},
				Spec: gwtypes.GatewaySpec{
					Listeners: []gwtypes.Listener{
						{
							Name:     gatewayv1.SectionName("udp"),
							Protocol: gwtypes.UDPProtocolType,
							Port:     53,
							AllowedRoutes: &gwtypes.AllowedRoutes{
								Namespaces: &gwtypes.RouteNamespaces{
									From: new(gwtypes.NamespacesFromSame),
								},
								Kinds: []gwtypes.RouteGroupKind{
									{
										Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
										Kind:  "UDPRoute",
									},
								},
							},
						},
					},
				},
			},
			Objects: []client.Object{
				&gwtypes.UDPRoute{
					Name:      "udp-route-1",
					Namespace: "test-namespace",
					Spec: gwtypes.UDPRouteSpec{
						CommonRouteSpec: gwtypes.CommonRouteSpec{
							ParentRefs: []gwtypes.ParentReference{
								{
									Name:  gwtypes.ObjectName("test-gw"),
									Group: (*gwtypes.Group)(&gatewayv1.GroupVersion.Group),
									Kind:  new(gwtypes.Kind("Gateway")),
								},
							},
						},
					},
				},
			},
			ExpectedRoutes: []int32{1},
			ExpectedError:  []error{nil},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			client := fakectrlruntimeclient.
				NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(&tc.Gateway).
				WithObjects(tc.Objects...).
				Build()

			ctx := t.Context()
			for i, listener := range tc.Gateway.Spec.Listeners {
				routes, err := countAttachedRoutesForGatewayListener(ctx, &tc.Gateway, listener, client, nil)
				assert.Equal(t, tc.ExpectedRoutes[i], routes, "#%d", i)
				assert.Equal(t, tc.ExpectedError[i], err, "#%d", i)
			}
		})
	}
}

// test mergeGatewayConfigurations function.
func TestMergeGatewayConfigurations(t *testing.T) {
	type testCase struct {
		name           string
		gatewayConfig1 *operatorv2beta1.GatewayConfiguration
		gatewayConfig2 *operatorv2beta1.GatewayConfiguration
		expectedConfig *operatorv2beta1.GatewayConfiguration
	}

	tests := []testCase{
		{
			name: "merge with non-overlapping fields",
			gatewayConfig1: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-1",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								Replicas: new(int32(3)),
							},
						},
					},
				},
			},
			gatewayConfig2: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-2",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &GatewayConfigDataPlaneOptions{
						Network: operatorv2beta1.GatewayConfigDataPlaneNetworkOptions{
							Services: &operatorv2beta1.GatewayConfigDataPlaneServices{
								Ingress: &operatorv2beta1.GatewayConfigServiceOptions{
									Type: corev1.ServiceTypeNodePort,
								},
							},
						},
					},
				},
			},
			expectedConfig: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-2",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								Replicas: new(int32(3)),
							},
						},
						Network: operatorv2beta1.GatewayConfigDataPlaneNetworkOptions{
							Services: &operatorv2beta1.GatewayConfigDataPlaneServices{
								Ingress: &operatorv2beta1.GatewayConfigServiceOptions{
									Type: corev1.ServiceTypeNodePort,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "merge with overlapping fields (gatewayConfig2 overrides gatewayConfig1)",
			gatewayConfig1: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-1",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								Replicas: new(int32(3)),
							},
						},
						Network: operatorv2beta1.GatewayConfigDataPlaneNetworkOptions{
							Services: &operatorv2beta1.GatewayConfigDataPlaneServices{
								Ingress: &operatorv2beta1.GatewayConfigServiceOptions{
									Type: corev1.ServiceTypeNodePort,
								},
							},
						},
					},
				},
			},
			gatewayConfig2: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-2",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								Replicas: new(int32(2)),
							},
						},
						Network: operatorv2beta1.GatewayConfigDataPlaneNetworkOptions{
							Services: &operatorv2beta1.GatewayConfigDataPlaneServices{
								Ingress: &operatorv2beta1.GatewayConfigServiceOptions{
									Type: corev1.ServiceTypeLoadBalancer,
								},
							},
						},
					},
				},
			},
			expectedConfig: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-2",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								Replicas: new(int32(2)),
							},
						},
						Network: operatorv2beta1.GatewayConfigDataPlaneNetworkOptions{
							Services: &operatorv2beta1.GatewayConfigDataPlaneServices{
								Ingress: &operatorv2beta1.GatewayConfigServiceOptions{
									Type: corev1.ServiceTypeLoadBalancer,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "merge when one config has nil DataPlaneOptions",
			gatewayConfig1: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-1",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: nil,
				},
			},
			gatewayConfig2: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-2",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &GatewayConfigDataPlaneOptions{
						Network: operatorv2beta1.GatewayConfigDataPlaneNetworkOptions{
							Services: &operatorv2beta1.GatewayConfigDataPlaneServices{
								Ingress: &operatorv2beta1.GatewayConfigServiceOptions{
									Type: corev1.ServiceTypeNodePort,
								},
							},
						},
					},
				},
			},
			expectedConfig: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-2",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: &GatewayConfigDataPlaneOptions{
						Network: operatorv2beta1.GatewayConfigDataPlaneNetworkOptions{
							Services: &operatorv2beta1.GatewayConfigDataPlaneServices{
								Ingress: &operatorv2beta1.GatewayConfigServiceOptions{
									Type: corev1.ServiceTypeNodePort,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "merge when both configs have nil DataPlaneOptions",
			gatewayConfig1: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-1",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: nil,
				},
			},
			gatewayConfig2: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-2",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: nil,
				},
			},
			expectedConfig: &operatorv2beta1.GatewayConfiguration{
				Name:      "gateway-config-2",
				Namespace: "default",
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					DataPlaneOptions: nil,
				},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mergedConfig, err := mergeGatewayConfigurations(tc.gatewayConfig1, tc.gatewayConfig2)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedConfig, mergedConfig)
		})
	}
}

// test getOrCreateGatewayConfiguration function.
func TestGetOrCreateGatewayConfiguration(t *testing.T) {
	type testCase struct {
		name                  string
		gatewayClass          gwtypes.GatewayClass
		gateway               *gwtypes.Gateway
		existingGatewayConfig []*operatorv2beta1.GatewayConfiguration
		expectedGatewayConfig *operatorv2beta1.GatewayConfiguration
		expectedError         error
	}

	existingGatewayConfig := &operatorv2beta1.GatewayConfiguration{
		Name:            "existing-gateway-config",
		Namespace:       "default",
		ResourceVersion: "123",
		Spec: GatewayConfigurationSpec{
			Konnect: &operatorv2beta1.KonnectOptions{
				Source: new(commonv1alpha1.EntitySourceOrigin),
			},
			DataPlaneOptions: &GatewayConfigDataPlaneOptions{
				Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv2beta1.DeploymentOptions{
						Replicas: new(int32(3)),
					},
				},
			},
		},
	}

	tests := []testCase{
		{
			name: "create new gateway configuration when none exists",
			gatewayClass: gwtypes.GatewayClass{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-gateway-class",
				},
				Spec: gwtypes.GatewayClassSpec{},
			},
			gateway: &gwtypes.Gateway{
				Name:      "test-gateway",
				Namespace: "default",
			},
			existingGatewayConfig: nil,
			expectedGatewayConfig: new(GatewayConfiguration),
			expectedError:         nil,
		},
		{
			name: "retrieve existing gateway configuration",
			gatewayClass: gwtypes.GatewayClass{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-gateway-class",
				},
				Spec: gwtypes.GatewayClassSpec{
					ParametersRef: &gwtypes.ParametersReference{
						Group:     "gateway-operator.konghq.com",
						Kind:      gwtypes.Kind("GatewayConfiguration"),
						Name:      "existing-gateway-config",
						Namespace: new(gwtypes.Namespace("default")),
					},
				},
			},
			gateway: &gwtypes.Gateway{
				Name:      "test-gateway",
				Namespace: "default",
			},
			existingGatewayConfig: []*operatorv2beta1.GatewayConfiguration{
				existingGatewayConfig,
			},
			expectedGatewayConfig: existingGatewayConfig,
			expectedError:         nil,
		},
		{
			name: "error when referenced gateway configuration does not exist",
			gatewayClass: gwtypes.GatewayClass{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-gateway-class",
				},
				Spec: gwtypes.GatewayClassSpec{
					ParametersRef: &gwtypes.ParametersReference{
						Group:     "gateway-operator.konghq.com",
						Kind:      gwtypes.Kind("GatewayConfiguration"),
						Name:      "non-existing-gateway-config",
						Namespace: new(gwtypes.Namespace("default")),
					},
				},
			},
			gateway: &gwtypes.Gateway{
				Name:      "test-gateway",
				Namespace: "default",
			},
			existingGatewayConfig: nil,
			expectedGatewayConfig: nil,
			expectedError: &apierrors.StatusError{
				ErrStatus: metav1.Status{
					Status:  metav1.StatusFailure,
					Code:    http.StatusNotFound,
					Reason:  metav1.StatusReasonNotFound,
					Message: "GatewayClass (test-gateway-class): gatewayconfigurations.gateway-operator.konghq.com \"non-existing-gateway-config\" not found",
				},
			},
		},
		{
			name: "no override existing GatewayClass ParametersRef with empty Gateway Infrastructure.ParametersRef",
			gatewayClass: gwtypes.GatewayClass{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-gateway-class",
				},
				Spec: gwtypes.GatewayClassSpec{
					ParametersRef: &gwtypes.ParametersReference{
						Group:     "gateway-operator.konghq.com",
						Kind:      gwtypes.Kind("GatewayConfiguration"),
						Name:      "existing-gateway-config",
						Namespace: new(gwtypes.Namespace("default")),
					},
				},
			},
			gateway: &gwtypes.Gateway{
				Name:      "test-gateway",
				Namespace: "default",
				Spec: gwtypes.GatewaySpec{
					GatewayClassName: "test-gateway-class",
					Infrastructure:   &gatewayv1.GatewayInfrastructure{},
				},
			},
			existingGatewayConfig: []*operatorv2beta1.GatewayConfiguration{
				existingGatewayConfig,
			},
			expectedGatewayConfig: existingGatewayConfig,
			expectedError:         nil,
		},
		{
			name: "override empty GatewayClass ParametersRef with Gateway Infrastructure.ParametersRef",
			gatewayClass: gwtypes.GatewayClass{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-gateway-class",
				},
				Spec: gwtypes.GatewayClassSpec{},
			},
			gateway: &gwtypes.Gateway{
				Name:      "test-gateway",
				Namespace: "default",
				Spec: gwtypes.GatewaySpec{
					GatewayClassName: "test-gateway-class",
					Infrastructure: &gatewayv1.GatewayInfrastructure{
						ParametersRef: &gatewayv1.LocalParametersReference{
							Group: "gateway-operator.konghq.com",
							Kind:  gwtypes.Kind("GatewayConfiguration"),
							Name:  "existing-gateway-config",
						},
					},
				},
			},
			existingGatewayConfig: []*operatorv2beta1.GatewayConfiguration{
				existingGatewayConfig,
			},
			expectedGatewayConfig: existingGatewayConfig,
			expectedError:         nil,
		},
		{
			name: "override existing GatewayClass ParametersRef with Gateway Infrastructure.ParametersRef",
			gatewayClass: gwtypes.GatewayClass{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-gateway-class",
				},
				Spec: gwtypes.GatewayClassSpec{
					ParametersRef: &gwtypes.ParametersReference{
						Group:     "gateway-operator.konghq.com",
						Kind:      gwtypes.Kind("GatewayConfiguration"),
						Name:      "existing-gateway-config",
						Namespace: new(gwtypes.Namespace("default")),
					},
				},
			},
			gateway: &gwtypes.Gateway{
				Name:      "test-gateway",
				Namespace: "default",
				Spec: gwtypes.GatewaySpec{
					GatewayClassName: "test-gateway-class",
					Infrastructure: &gatewayv1.GatewayInfrastructure{
						ParametersRef: &gatewayv1.LocalParametersReference{
							Group: "gateway-operator.konghq.com",
							Kind:  gwtypes.Kind("GatewayConfiguration"),
							Name:  "gw-gateway-config",
						},
					},
				},
			},
			existingGatewayConfig: []*operatorv2beta1.GatewayConfiguration{
				existingGatewayConfig,
				{
					Name:            "gw-gateway-config",
					Namespace:       "default",
					ResourceVersion: "123",
					Spec: GatewayConfigurationSpec{
						DataPlaneOptions: &GatewayConfigDataPlaneOptions{
							Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
								DeploymentOptions: operatorv2beta1.DeploymentOptions{
									Replicas: new(int32(2)),
								},
							},
						},
					},
				},
			},
			expectedGatewayConfig: &operatorv2beta1.GatewayConfiguration{
				Name:            "gw-gateway-config",
				Namespace:       "default",
				ResourceVersion: "123",
				Spec: GatewayConfigurationSpec{
					Konnect: &operatorv2beta1.KonnectOptions{
						Source: new(commonv1alpha1.EntitySourceOrigin),
					},
					DataPlaneOptions: &GatewayConfigDataPlaneOptions{
						Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv2beta1.DeploymentOptions{
								Replicas: new(int32(2)),
							},
						},
					},
				},
			},
			expectedError: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clientBuilder := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get())
			if tc.existingGatewayConfig != nil {
				for _, gc := range tc.existingGatewayConfig {
					clientBuilder = clientBuilder.WithObjects(gc)
				}
			}

			client := clientBuilder.Build()
			reconciler := &Reconciler{
				Client: client,
			}

			ctx := t.Context()
			gatewayConfig, err := reconciler.getOrCreateGatewayConfiguration(ctx, &tc.gatewayClass, tc.gateway)

			// Check error matching
			if tc.expectedError != nil {
				assert.Error(t, err)
				assert.Equal(t, tc.expectedError.Error(), err.Error())
			} else {
				assert.NoError(t, err)
			}

			// Check returned gateway config
			assert.Equal(t, tc.expectedGatewayConfig, gatewayConfig)
		})
	}
}

func TestMergeInfrastructureIntoDataPlane(t *testing.T) {
	testCases := []struct {
		name     string
		initial  operatorv1beta1.DataPlaneOptions
		infra    *gatewayv1.GatewayInfrastructure
		expected operatorv1beta1.DataPlaneOptions
	}{
		{
			name:     "nil infrastructure is a no-op",
			initial:  operatorv1beta1.DataPlaneOptions{},
			infra:    nil,
			expected: operatorv1beta1.DataPlaneOptions{},
		},
		{
			name:    "service labels merged from infrastructure",
			initial: operatorv1beta1.DataPlaneOptions{},
			infra: &gatewayv1.GatewayInfrastructure{
				Labels: map[gatewayv1.LabelKey]gatewayv1.LabelValue{
					"infra-label": "infra-value",
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Labels: map[string]string{
								"infra-label": "infra-value",
							},
						},
					},
				},
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Labels: map[operatorv1beta1.LabelName]operatorv1beta1.LabelValue{
								"infra-label": "infra-value",
							},
						},
					},
				},
			},
		},
		{
			name: "service annotations merged from infrastructure",
			initial: operatorv1beta1.DataPlaneOptions{
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Annotations: map[string]string{
								"existing": "value",
							},
						},
					},
				},
			},
			infra: &gatewayv1.GatewayInfrastructure{
				Annotations: map[gatewayv1.AnnotationKey]gatewayv1.AnnotationValue{
					"infra-ann": "infra-ann-value",
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Annotations: map[string]string{
								"infra-ann": "infra-ann-value",
							},
						},
					},
				},
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Annotations: map[string]string{
								"existing":  "value",
								"infra-ann": "infra-ann-value",
							},
						},
					},
				},
			},
		},
		{
			name: "infrastructure labels win over gatewayconfig labels on conflict",
			initial: operatorv1beta1.DataPlaneOptions{
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Labels: map[operatorv1beta1.LabelName]operatorv1beta1.LabelValue{
								"conflict-key": "gatewayconfig-value",
								"other-key":    "other-value",
							},
						},
					},
				},
			},
			infra: &gatewayv1.GatewayInfrastructure{
				Labels: map[gatewayv1.LabelKey]gatewayv1.LabelValue{
					"conflict-key": "infra-wins",
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Labels: map[string]string{
								"conflict-key": "infra-wins",
							},
						},
					},
				},
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Labels: map[operatorv1beta1.LabelName]operatorv1beta1.LabelValue{
								"conflict-key": "infra-wins",
								"other-key":    "other-value",
							},
						},
					},
				},
			},
		},
		{
			name: "pod template labels merged from infrastructure",
			initial: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Labels: map[string]string{"existing-pod-label": "v"},
						},
					},
				},
			},
			infra: &gatewayv1.GatewayInfrastructure{
				Labels: map[gatewayv1.LabelKey]gatewayv1.LabelValue{
					"infra-pod-label": "pod-val",
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Labels: map[string]string{
								"existing-pod-label": "v",
								"infra-pod-label":    "pod-val",
							},
						},
					},
				},
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Labels: map[operatorv1beta1.LabelName]operatorv1beta1.LabelValue{
								"infra-pod-label": "pod-val",
							},
						},
					},
				},
			},
		},
		{
			name: "pod template annotations merged from infrastructure",
			initial: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{},
					},
				},
			},
			infra: &gatewayv1.GatewayInfrastructure{
				Annotations: map[gatewayv1.AnnotationKey]gatewayv1.AnnotationValue{
					"infra-pod-ann": "ann-val",
				},
			},
			expected: operatorv1beta1.DataPlaneOptions{
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Annotations: map[string]string{
								"infra-pod-ann": "ann-val",
							},
						},
					},
				},
				Network: operatorv1beta1.DataPlaneNetworkOptions{
					Services: &operatorv1beta1.DataPlaneServices{
						Ingress: &operatorv1beta1.DataPlaneServiceOptions{
							Annotations: map[string]string{
								"infra-pod-ann": "ann-val",
							},
						},
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := tc.initial.DeepCopy()
			mergeInfrastructureIntoDataPlane(result, tc.infra)
			require.Equal(t, tc.expected, *result)
		})
	}
}

func TestSetGatewayNameLabelInDataPlane(t *testing.T) {
	const gatewayName = "my-gateway"

	t.Run("empty DataPlaneOptions gets gateway-name label on pod template and service", func(t *testing.T) {
		spec := &operatorv1beta1.DataPlaneOptions{}
		setGatewayNameLabelInDataPlane(spec, gatewayName)

		require.NotNil(t, spec.Deployment.PodTemplateSpec)
		require.Equal(t, gatewayName, spec.Deployment.PodTemplateSpec.Labels[consts.GatewayNameLabel])

		require.NotNil(t, spec.Network.Services)
		require.NotNil(t, spec.Network.Services.Ingress)
		require.Equal(t,
			operatorv1beta1.LabelValue(gatewayName),
			spec.Network.Services.Ingress.Labels[operatorv1beta1.LabelName(consts.GatewayNameLabel)],
		)
	})

	t.Run("pre-existing labels are preserved", func(t *testing.T) {
		spec := &operatorv1beta1.DataPlaneOptions{
			Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
				DeploymentOptions: operatorv1beta1.DeploymentOptions{
					PodTemplateSpec: &corev1.PodTemplateSpec{
						Labels: map[string]string{"existing": "pod-label"},
					},
				},
			},
			Network: operatorv1beta1.DataPlaneNetworkOptions{
				Services: &operatorv1beta1.DataPlaneServices{
					Ingress: &operatorv1beta1.DataPlaneServiceOptions{
						Labels: map[operatorv1beta1.LabelName]operatorv1beta1.LabelValue{
							"existing": "svc-label",
						},
					},
				},
			},
		}
		setGatewayNameLabelInDataPlane(spec, gatewayName)

		require.Equal(t, "pod-label", spec.Deployment.PodTemplateSpec.Labels["existing"])
		require.Equal(t, gatewayName, spec.Deployment.PodTemplateSpec.Labels[consts.GatewayNameLabel])

		require.Equal(t, operatorv1beta1.LabelValue("svc-label"), spec.Network.Services.Ingress.Labels["existing"])
		require.Equal(t,
			operatorv1beta1.LabelValue(gatewayName),
			spec.Network.Services.Ingress.Labels[operatorv1beta1.LabelName(consts.GatewayNameLabel)],
		)
	})

	t.Run("gateway-name label is set after mergeInfrastructureIntoDataPlane", func(t *testing.T) {
		spec := &operatorv1beta1.DataPlaneOptions{}
		infra := &gatewayv1.GatewayInfrastructure{
			Labels: map[gatewayv1.LabelKey]gatewayv1.LabelValue{
				"infra-label": "infra-value",
			},
		}
		mergeInfrastructureIntoDataPlane(spec, infra)
		setGatewayNameLabelInDataPlane(spec, gatewayName)

		// Both infra label and gateway-name label are present on pod template.
		require.Equal(t, "infra-value", spec.Deployment.PodTemplateSpec.Labels["infra-label"])
		require.Equal(t, gatewayName, spec.Deployment.PodTemplateSpec.Labels[consts.GatewayNameLabel])

		// Both infra label and gateway-name label are present on service.
		require.Equal(t, operatorv1beta1.LabelValue("infra-value"), spec.Network.Services.Ingress.Labels["infra-label"])
		require.Equal(t,
			operatorv1beta1.LabelValue(gatewayName),
			spec.Network.Services.Ingress.Labels[operatorv1beta1.LabelName(consts.GatewayNameLabel)],
		)
	})
}

// TestGatewayManagedLabelOnCreatedResources verifies that every resource object
// created by the gateway controller carries the GEP-1762
// gateway.networking.k8s.io/gateway-name label set to the owning Gateway name.
func TestGatewayManagedLabelOnCreatedResources(t *testing.T) {
	const (
		gwName      = "my-gateway"
		gwNamespace = "default"
	)

	gateway := &gwtypes.Gateway{
		Namespace: gwNamespace,
		Name:      gwName,
		Spec: gwtypes.GatewaySpec{
			GatewayClassName: "kong",
			Listeners: []gatewayv1.Listener{
				{
					Name:     "http",
					Protocol: gatewayv1.HTTPProtocolType,
					Port:     80,
				},
			},
		},
	}

	fakeClient := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).Build()
	reconciler := &Reconciler{
		Client:                fakeClient,
		DefaultDataPlaneImage: consts.DefaultDataPlaneImage,
	}
	ctx := t.Context()
	emptyGatewayConfig := &GatewayConfiguration{}

	t.Run("DataPlane carries gateway-name label", func(t *testing.T) {
		dp, err := reconciler.createDataPlane(ctx, gateway, emptyGatewayConfig, nil, buildEffectiveListeners(gateway, nil, nil))
		require.NoError(t, err)
		require.Equal(t, gwName, dp.Labels[consts.GatewayNameLabel],
			"DataPlane object must carry the GEP-1762 gateway-name label")
	})

	t.Run("ControlPlane carries gateway-name label", func(t *testing.T) {
		err := reconciler.createControlPlane(ctx, gateway, emptyGatewayConfig)
		require.NoError(t, err)

		var cpList gwtypes.ControlPlaneList
		require.NoError(t, fakeClient.List(ctx, &cpList, client.InNamespace(gwNamespace)))
		require.Len(t, cpList.Items, 1, "expected exactly one ControlPlane to be created")
		require.Equal(t, gwName, cpList.Items[0].Labels[consts.GatewayNameLabel],
			"ControlPlane object must carry the GEP-1762 gateway-name label")
	})

	t.Run("KonnectGatewayControlPlane carries gateway-name label", func(t *testing.T) {
		gatewayConfigWithKonnect := &GatewayConfiguration{
			Spec: operatorv2beta1.GatewayConfigurationSpec{
				Konnect: &operatorv2beta1.KonnectOptions{},
			},
		}
		kgcp, err := reconciler.createKonnectGatewayControlPlane(ctx, gateway, nil, gatewayConfigWithKonnect)
		require.NoError(t, err)
		require.Equal(t, gwName, kgcp.Labels[consts.GatewayNameLabel],
			"KonnectGatewayControlPlane object must carry the GEP-1762 gateway-name label")
	})

	t.Run("KonnectExtension carries gateway-name label", func(t *testing.T) {
		fakeKonnectCP := &konnectv1alpha2.KonnectGatewayControlPlane{
			Namespace: gwNamespace,
			Name:      "fake-konnect-cp",
		}
		konnectExt, err := reconciler.createKonnectExtension(ctx, gateway, nil, fakeKonnectCP)
		require.NoError(t, err)
		require.Equal(t, gwName, konnectExt.Labels[consts.GatewayNameLabel],
			"KonnectExtension object must carry the GEP-1762 gateway-name label")
	})
}

func TestGenerateDataPlaneNetworkPolicy(t *testing.T) {
	const (
		testNamespace     = "test-network-policy"
		testDataPlaneName = "test-dp"
	)
	var (
		protocolTCP = corev1.ProtocolTCP
		podLabels   = map[string]string{
			"app": "test",
		}
		defaultDataPlane = &operatorv1beta1.DataPlane{
			Namespace: testNamespace,
			Name:      testDataPlaneName,
			Spec: operatorv1beta1.DataPlaneSpec{
				DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
					Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
						DeploymentOptions: operatorv1beta1.DeploymentOptions{
							PodTemplateSpec: &corev1.PodTemplateSpec{
								Spec: corev1.PodSpec{
									Containers: []corev1.Container{
										{
											Name:  consts.DataPlaneProxyContainerName,
											Image: consts.DefaultDataPlaneImage,
										},
									},
								},
							},
						},
					},
				},
			},
		}
		defaultIngressRuleAdminAPI = networkingv1.NetworkPolicyIngressRule{
			Ports: []networkingv1.NetworkPolicyPort{
				{
					Protocol: &protocolTCP,
					Port:     new(intstr.FromInt(consts.DataPlaneAdminAPIPort)),
				},
			},
			From: []networkingv1.NetworkPolicyPeer{
				{
					PodSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"app": "test",
						},
					},
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"kubernetes.io/metadata.name": testNamespace,
						},
					},
				},
			},
		}
		defaultIngressRuleProxy = networkingv1.NetworkPolicyIngressRule{
			Ports: []networkingv1.NetworkPolicyPort{
				{
					Protocol: &protocolTCP,
					Port:     new(intstr.FromInt(consts.DataPlaneProxyPort)),
				},
				{
					Protocol: &protocolTCP,
					Port:     new(intstr.FromInt(consts.DataPlaneProxySSLPort)),
				},
			},
		}
		defaultIngressRuleMetrics = networkingv1.NetworkPolicyIngressRule{
			Ports: []networkingv1.NetworkPolicyPort{
				{
					Protocol: &protocolTCP,
					Port:     new(intstr.FromInt(consts.DataPlaneMetricsPort)),
				},
			},
		}
	)

	testCases := []struct {
		name                  string
		proxyContainerOptions func(c *corev1.Container)
		adminAPIDisabled      bool
		expectedIngressRules  []networkingv1.NetworkPolicyIngressRule
	}{
		{
			name: "default DataPlane",
			expectedIngressRules: []networkingv1.NetworkPolicyIngressRule{
				defaultIngressRuleAdminAPI,
				defaultIngressRuleProxy,
				defaultIngressRuleMetrics,
			},
		},
		{
			name: "dataplane with stream listen",
			proxyContainerOptions: func(c *corev1.Container) {
				c.Env = append(c.Env, corev1.EnvVar{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8899 ssl reuseport",
				})
			},
			expectedIngressRules: []networkingv1.NetworkPolicyIngressRule{
				defaultIngressRuleAdminAPI,
				defaultIngressRuleProxy,
				defaultIngressRuleMetrics,
				{
					Ports: []networkingv1.NetworkPolicyPort{
						{
							Protocol: &protocolTCP,
							Port:     new(intstr.FromInt(8899)),
						},
					},
				},
			},
		},
		{
			// Regression test for the on-prem TCPRoute path: a KONG_STREAM_LISTEN
			// entry without the `ssl` flag must be reflected in the DP NetworkPolicy
			// too, otherwise metallb-routed TCP traffic to the DP pod is dropped and
			// EchoResponds times out (see CI failure ktf-diag-440076529).
			name: "dataplane with plain-TCP stream listen",
			proxyContainerOptions: func(c *corev1.Container) {
				c.Env = append(c.Env, corev1.EnvVar{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8888 reuseport",
				})
			},
			expectedIngressRules: []networkingv1.NetworkPolicyIngressRule{
				defaultIngressRuleAdminAPI,
				defaultIngressRuleProxy,
				defaultIngressRuleMetrics,
				{
					Ports: []networkingv1.NetworkPolicyPort{
						{
							Protocol: &protocolTCP,
							Port:     new(intstr.FromInt(8888)),
						},
					},
				},
			},
		},
		{
			name: "dataplane with mixed TCP and TLS stream listeners",
			proxyContainerOptions: func(c *corev1.Container) {
				c.Env = append(c.Env, corev1.EnvVar{
					Name:  "KONG_STREAM_LISTEN",
					Value: "0.0.0.0:8888 reuseport,0.0.0.0:9443 ssl reuseport",
				})
			},
			// Plain-TCP endpoints come first, then SSL — matches the order in
			// generateDataPlaneNetworkPolicy.
			expectedIngressRules: []networkingv1.NetworkPolicyIngressRule{
				defaultIngressRuleAdminAPI,
				defaultIngressRuleProxy,
				defaultIngressRuleMetrics,
				{
					Ports: []networkingv1.NetworkPolicyPort{
						{
							Protocol: &protocolTCP,
							Port:     new(intstr.FromInt(8888)),
						},
						{
							Protocol: &protocolTCP,
							Port:     new(intstr.FromInt(9443)),
						},
					},
				},
			},
		},
		{
			name:             "admin API disabled (Konnect hybrid)",
			adminAPIDisabled: true,
			expectedIngressRules: []networkingv1.NetworkPolicyIngressRule{
				defaultIngressRuleProxy,
				defaultIngressRuleMetrics,
			},
		},
		{
			name: "KONG_ADMIN_LISTEN=off",
			proxyContainerOptions: func(c *corev1.Container) {
				c.Env = append(c.Env, corev1.EnvVar{
					Name:  "KONG_ADMIN_LISTEN",
					Value: " off ",
				})
			},
			expectedIngressRules: []networkingv1.NetworkPolicyIngressRule{
				defaultIngressRuleProxy,
				defaultIngressRuleMetrics,
			},
		},
		{
			// No SSL admin endpoints must not produce an allow-all-ports rule.
			name: "KONG_ADMIN_LISTEN without ssl endpoints",
			proxyContainerOptions: func(c *corev1.Container) {
				c.Env = append(c.Env, corev1.EnvVar{
					Name:  "KONG_ADMIN_LISTEN",
					Value: "0.0.0.0:8001",
				})
			},
			expectedIngressRules: []networkingv1.NetworkPolicyIngressRule{
				defaultIngressRuleProxy,
				defaultIngressRuleMetrics,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dp := defaultDataPlane.DeepCopy()
			container := k8sutils.GetPodContainerByName(&dp.Spec.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
			if tc.proxyContainerOptions != nil {
				tc.proxyContainerOptions(container)
			}

			policy, err := generateDataPlaneNetworkPolicy(testNamespace, dp, podLabels, !tc.adminAPIDisabled)
			require.NoError(t, err)
			// compare expected NetworkPolicy and the generated one.
			require.Equal(t, testNamespace, policy.Namespace)
			require.Equal(t, "test-dp-limit-admin-api-", policy.GenerateName)
			// compare pod selector.
			require.Equal(t, map[string]string{"app": "test-dp"}, policy.Spec.PodSelector.MatchLabels)
			// compare ingress policies.
			require.Len(t, policy.Spec.Ingress, len(tc.expectedIngressRules))
			for i, ingressRule := range tc.expectedIngressRules {
				require.Equal(t, ingressRule, policy.Spec.Ingress[i])
			}
		})
	}
}

// TestSetAcceptedAndAttachedRoutes verifies the per-listener Accepted condition
// computed by setAcceptedAndAttachedRoutes, including the spec-mandated rule
// that conflicting listeners must not be accepted (Gateway API v1.5,
// "Handling indistinct Listeners").
func TestSetAcceptedAndAttachedRoutes(t *testing.T) {
	type expectedCond struct {
		acceptedStatus   metav1.ConditionStatus
		acceptedReason   gatewayv1.ListenerConditionReason
		acceptedMessage  string
		conflictedStatus metav1.ConditionStatus
		conflictedReason gatewayv1.ListenerConditionReason
	}

	allowedRoutesFromSame := &gwtypes.AllowedRoutes{
		Namespaces: &gwtypes.RouteNamespaces{
			From: new(gwtypes.NamespacesFromSame),
		},
	}

	testCases := []struct {
		name            string
		listeners       []gwtypes.Listener
		portUnavailable map[gatewayv1.SectionName]string
		expected        []expectedCond
	}{
		{
			name: "single listener with supported protocol is accepted",
			listeners: []gwtypes.Listener{
				{
					Name:          "http",
					Protocol:      gatewayv1.HTTPProtocolType,
					Port:          80,
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionTrue,
					acceptedReason:   gatewayv1.ListenerReasonAccepted,
					conflictedStatus: metav1.ConditionFalse,
					conflictedReason: gatewayv1.ListenerReasonNoConflicts,
				},
			},
		},
		{
			name: "single listener with unsupported protocol is not accepted",
			listeners: []gwtypes.Listener{
				{
					Name:          "unsupported",
					Protocol:      gatewayv1.ProtocolType("UnsupportedProtocol"),
					Port:          80,
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonUnsupportedProtocol,
					conflictedStatus: metav1.ConditionFalse,
					conflictedReason: gatewayv1.ListenerReasonNoConflicts,
				},
			},
		},
		{
			name: "two listeners sharing a port with different protocols are conflicted and not accepted",
			listeners: []gwtypes.Listener{
				{
					Name:          "http",
					Protocol:      gatewayv1.HTTPProtocolType,
					Port:          80,
					AllowedRoutes: allowedRoutesFromSame,
				},
				{
					Name:          "https",
					Protocol:      gatewayv1.HTTPSProtocolType,
					Port:          80,
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonProtocolConflict,
					conflictedStatus: metav1.ConditionTrue,
					conflictedReason: gatewayv1.ListenerReasonProtocolConflict,
				},
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonProtocolConflict,
					conflictedStatus: metav1.ConditionTrue,
					conflictedReason: gatewayv1.ListenerReasonProtocolConflict,
				},
			},
		},
		{
			name: "two TLS listeners sharing a port are conflicted and not accepted",
			listeners: []gwtypes.Listener{
				{
					Name:          "tls-a",
					Protocol:      gatewayv1.TLSProtocolType,
					Port:          443,
					Hostname:      new(gatewayv1.Hostname("a.example.com")),
					AllowedRoutes: allowedRoutesFromSame,
				},
				{
					Name:          "tls-b",
					Protocol:      gatewayv1.TLSProtocolType,
					Port:          443,
					Hostname:      new(gatewayv1.Hostname("b.example.com")),
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonProtocolConflict,
					conflictedStatus: metav1.ConditionTrue,
					conflictedReason: gatewayv1.ListenerReasonProtocolConflict,
				},
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonProtocolConflict,
					conflictedStatus: metav1.ConditionTrue,
					conflictedReason: gatewayv1.ListenerReasonProtocolConflict,
				},
			},
		},
		{
			name: "two listeners sharing a port and a hostname are conflicted and not accepted",
			listeners: []gwtypes.Listener{
				{
					Name:          "http-a",
					Protocol:      gatewayv1.HTTPProtocolType,
					Port:          80,
					Hostname:      new(gatewayv1.Hostname("example.com")),
					AllowedRoutes: allowedRoutesFromSame,
				},
				{
					Name:          "http-b",
					Protocol:      gatewayv1.HTTPProtocolType,
					Port:          80,
					Hostname:      new(gatewayv1.Hostname("example.com")),
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonHostnameConflict,
					conflictedStatus: metav1.ConditionTrue,
					conflictedReason: gatewayv1.ListenerReasonHostnameConflict,
				},
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonHostnameConflict,
					conflictedStatus: metav1.ConditionTrue,
					conflictedReason: gatewayv1.ListenerReasonHostnameConflict,
				},
			},
		},
		{
			name: "HTTP and HTTPS listeners sharing a hostname on different ports are both accepted",
			listeners: []gwtypes.Listener{
				{
					Name:          "http",
					Protocol:      gatewayv1.HTTPProtocolType,
					Port:          80,
					Hostname:      new(gatewayv1.Hostname("example.com")),
					AllowedRoutes: allowedRoutesFromSame,
				},
				{
					Name:          "https",
					Protocol:      gatewayv1.HTTPSProtocolType,
					Port:          443,
					Hostname:      new(gatewayv1.Hostname("example.com")),
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionTrue,
					acceptedReason:   gatewayv1.ListenerReasonAccepted,
					conflictedStatus: metav1.ConditionFalse,
					conflictedReason: gatewayv1.ListenerReasonNoConflicts,
				},
				{
					acceptedStatus:   metav1.ConditionTrue,
					acceptedReason:   gatewayv1.ListenerReasonAccepted,
					conflictedStatus: metav1.ConditionFalse,
					conflictedReason: gatewayv1.ListenerReasonNoConflicts,
				},
			},
		},
		{
			// Same protocol on purpose: a check keyed on protocol instead of port
			// would still pass the HTTP/HTTPS case above, but not this one.
			name: "two HTTPS listeners sharing a hostname on different ports are both accepted",
			listeners: []gwtypes.Listener{
				{
					Name:          "https",
					Protocol:      gatewayv1.HTTPSProtocolType,
					Port:          443,
					Hostname:      new(gatewayv1.Hostname("example.com")),
					AllowedRoutes: allowedRoutesFromSame,
				},
				{
					Name:          "https-alt",
					Protocol:      gatewayv1.HTTPSProtocolType,
					Port:          8443,
					Hostname:      new(gatewayv1.Hostname("example.com")),
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionTrue,
					acceptedReason:   gatewayv1.ListenerReasonAccepted,
					conflictedStatus: metav1.ConditionFalse,
					conflictedReason: gatewayv1.ListenerReasonNoConflicts,
				},
				{
					acceptedStatus:   metav1.ConditionTrue,
					acceptedReason:   gatewayv1.ListenerReasonAccepted,
					conflictedStatus: metav1.ConditionFalse,
					conflictedReason: gatewayv1.ListenerReasonNoConflicts,
				},
			},
		},
		{
			// Conflicted today by the blanket #3511 rule (any TLS listener sharing a port).
			// Kept as a guard: once SNI sharing lands, this case must stay conflicted.
			name: "two TLS listeners on one port with overlapping hostnames and different modes are conflicted",
			listeners: []gwtypes.Listener{
				{
					Name:          "tls-terminate",
					Protocol:      gatewayv1.TLSProtocolType,
					Port:          443,
					Hostname:      new(gatewayv1.Hostname("*.example.com")),
					TLS:           &gatewayv1.ListenerTLSConfig{Mode: new(gatewayv1.TLSModeTerminate)},
					AllowedRoutes: allowedRoutesFromSame,
				},
				{
					Name:          "tls-passthrough",
					Protocol:      gatewayv1.TLSProtocolType,
					Port:          443,
					Hostname:      new(gatewayv1.Hostname("a.example.com")),
					TLS:           &gatewayv1.ListenerTLSConfig{Mode: new(gatewayv1.TLSModePassthrough)},
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonProtocolConflict,
					conflictedStatus: metav1.ConditionTrue,
					conflictedReason: gatewayv1.ListenerReasonProtocolConflict,
				},
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonProtocolConflict,
					conflictedStatus: metav1.ConditionTrue,
					conflictedReason: gatewayv1.ListenerReasonProtocolConflict,
				},
			},
		},
		{
			// Conflicted today by the blanket #3511 rule (any TLS listener sharing a port).
			// Kept as a guard: once SNI sharing lands, a listener without hostname overlaps
			// every name, so this case must stay conflicted.
			name: "a TLS listener without hostname next to one of the other mode on the same port are conflicted",
			listeners: []gwtypes.Listener{
				{
					Name:          "tls-terminate",
					Protocol:      gatewayv1.TLSProtocolType,
					Port:          443,
					TLS:           &gatewayv1.ListenerTLSConfig{Mode: new(gatewayv1.TLSModeTerminate)},
					AllowedRoutes: allowedRoutesFromSame,
				},
				{
					Name:          "tls-passthrough",
					Protocol:      gatewayv1.TLSProtocolType,
					Port:          443,
					Hostname:      new(gatewayv1.Hostname("a.example.com")),
					TLS:           &gatewayv1.ListenerTLSConfig{Mode: new(gatewayv1.TLSModePassthrough)},
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonProtocolConflict,
					conflictedStatus: metav1.ConditionTrue,
					conflictedReason: gatewayv1.ListenerReasonProtocolConflict,
				},
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonProtocolConflict,
					conflictedStatus: metav1.ConditionTrue,
					conflictedReason: gatewayv1.ListenerReasonProtocolConflict,
				},
			},
		},
		{
			name: "listener refused by the Kong port reservation",
			listeners: []gwtypes.Listener{
				{
					Name:          "tcp-80",
					Protocol:      gatewayv1.TCPProtocolType,
					Port:          80,
					AllowedRoutes: allowedRoutesFromSame,
				},
				{
					Name:          "tcp-16464",
					Protocol:      gatewayv1.TCPProtocolType,
					Port:          16464,
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			portUnavailable: map[gatewayv1.SectionName]string{"tcp-16464": "m"},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionTrue,
					acceptedReason:   gatewayv1.ListenerReasonAccepted,
					conflictedStatus: metav1.ConditionFalse,
					conflictedReason: gatewayv1.ListenerReasonNoConflicts,
				},
				{
					acceptedStatus:   metav1.ConditionFalse,
					acceptedReason:   gatewayv1.ListenerReasonPortUnavailable,
					acceptedMessage:  "m",
					conflictedStatus: metav1.ConditionFalse,
					conflictedReason: gatewayv1.ListenerReasonNoConflicts,
				},
			},
		},
		{
			name: "two distinct listeners are both accepted and not conflicted",
			listeners: []gwtypes.Listener{
				{
					Name:          "http",
					Protocol:      gatewayv1.HTTPProtocolType,
					Port:          80,
					Hostname:      new(gatewayv1.Hostname("a.example.com")),
					AllowedRoutes: allowedRoutesFromSame,
				},
				{
					Name:          "https",
					Protocol:      gatewayv1.HTTPSProtocolType,
					Port:          443,
					Hostname:      new(gatewayv1.Hostname("b.example.com")),
					AllowedRoutes: allowedRoutesFromSame,
				},
			},
			expected: []expectedCond{
				{
					acceptedStatus:   metav1.ConditionTrue,
					acceptedReason:   gatewayv1.ListenerReasonAccepted,
					conflictedStatus: metav1.ConditionFalse,
					conflictedReason: gatewayv1.ListenerReasonNoConflicts,
				},
				{
					acceptedStatus:   metav1.ConditionTrue,
					acceptedReason:   gatewayv1.ListenerReasonAccepted,
					conflictedStatus: metav1.ConditionFalse,
					conflictedReason: gatewayv1.ListenerReasonNoConflicts,
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gw := &gwtypes.Gateway{
				APIVersion: gatewayv1.GroupVersion.String(),
				Kind:       "Gateway",
				Name:       "test-gw",
				Namespace:  "test-namespace",
				Generation: 1,
				Spec: gwtypes.GatewaySpec{
					Listeners: tc.listeners,
				},
			}
			gwAware := gatewayConditionsAndListenersAware(gw)

			cl := fakectrlruntimeclient.
				NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(gw).
				Build()

			// Mirror the reconcile order in controller.go.
			gwAware.initListenersStatus()
			gwAware.setConflicted()
			require.NoError(t, gwAware.setAcceptedAndAttachedRoutes(t.Context(), cl, nil, tc.portUnavailable))

			require.Len(t, gw.Status.Listeners, len(tc.expected))
			for i, want := range tc.expected {
				ls := listenerConditionsAware(&gw.Status.Listeners[i])

				accepted, ok := k8sutils.GetCondition(
					kcfgconsts.ConditionType(gatewayv1.ListenerConditionAccepted), ls,
				)
				require.True(t, ok, "listener %d: Accepted condition missing", i)
				assert.Equal(t, want.acceptedStatus, accepted.Status,
					"listener %d (%s): Accepted status", i, gw.Status.Listeners[i].Name)
				assert.Equal(t, string(want.acceptedReason), accepted.Reason,
					"listener %d (%s): Accepted reason", i, gw.Status.Listeners[i].Name)
				assert.Equal(t, want.acceptedMessage, accepted.Message,
					"listener %d (%s): Accepted message", i, gw.Status.Listeners[i].Name)

				conflicted, ok := k8sutils.GetCondition(
					kcfgconsts.ConditionType(gatewayv1.ListenerConditionConflicted), ls,
				)
				require.True(t, ok, "listener %d: Conflicted condition missing", i)
				assert.Equal(t, want.conflictedStatus, conflicted.Status,
					"listener %d (%s): Conflicted status", i, gw.Status.Listeners[i].Name)
				assert.Equal(t, string(want.conflictedReason), conflicted.Reason,
					"listener %d (%s): Conflicted reason", i, gw.Status.Listeners[i].Name)
			}
		})
	}
}

func TestInitListenersStatusPreservesExistingStatuses(t *testing.T) {
	storedLTT := metav1.NewTime(time.Now().Add(-time.Hour))

	gw := &gwtypes.Gateway{
		APIVersion: gatewayv1.GroupVersion.String(),
		Kind:       "Gateway",
		Name:       "test-gw",
		Namespace:  "test-namespace",
		Generation: 1,
		Spec: gwtypes.GatewaySpec{
			Listeners: []gwtypes.Listener{
				{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80},
				{Name: "https", Protocol: gatewayv1.HTTPSProtocolType, Port: 443},
			},
		},
		Status: gatewayv1.GatewayStatus{
			Listeners: []gatewayv1.ListenerStatus{
				{
					Name: "http",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionAccepted),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonAccepted),
							LastTransitionTime: storedLTT,
						},
					},
				},
				// A listener that no longer exists in the spec: its status
				// entry must be dropped.
				{Name: "removed"},
			},
		},
	}

	gwAware := gatewayConditionsAndListenersAware(gw)
	gwAware.initListenersStatus()

	require.Len(t, gw.Status.Listeners, 2)
	http := gw.Status.Listeners[0]
	assert.Equal(t, gatewayv1.SectionName("http"), http.Name)
	require.Len(t, http.Conditions, 1, "preserved listener must keep its conditions")
	assert.Equal(t, storedLTT, http.Conditions[0].LastTransitionTime,
		"preserved listener must keep its LastTransitionTime")

	https := gw.Status.Listeners[1]
	assert.Equal(t, gatewayv1.SectionName("https"), https.Name)
	assert.Empty(t, https.Conditions, "new listener must start with no conditions")

	// A status list whose order differs from the spec keeps each entry's own
	// conditions and ends up in spec order.
	reordered := &gwtypes.Gateway{
		APIVersion: gatewayv1.GroupVersion.String(),
		Kind:       "Gateway",
		Name:       "test-gw",
		Namespace:  "test-namespace",
		Generation: 1,
		Spec: gwtypes.GatewaySpec{
			Listeners: []gwtypes.Listener{
				{Name: "a", Protocol: gatewayv1.HTTPProtocolType, Port: 80},
				{Name: "b", Protocol: gatewayv1.HTTPProtocolType, Port: 8080},
			},
		},
		Status: gatewayv1.GatewayStatus{
			Listeners: []gatewayv1.ListenerStatus{
				{
					Name: "b",
					Conditions: []metav1.Condition{{
						Type:               string(gatewayv1.ListenerConditionAccepted),
						Status:             metav1.ConditionTrue,
						Reason:             string(gatewayv1.ListenerReasonAccepted),
						LastTransitionTime: storedLTT,
					}},
				},
				{
					Name: "a",
					Conditions: []metav1.Condition{{
						Type:               string(gatewayv1.ListenerConditionAccepted),
						Status:             metav1.ConditionTrue,
						Reason:             string(gatewayv1.ListenerReasonAccepted),
						LastTransitionTime: storedLTT,
					}},
				},
			},
		},
	}
	reorderedAware := gatewayConditionsAndListenersAware(reordered)
	reorderedAware.initListenersStatus()
	require.Len(t, reordered.Status.Listeners, 2)
	assert.Equal(t, gatewayv1.SectionName("a"), reordered.Status.Listeners[0].Name)
	assert.Equal(t, gatewayv1.SectionName("b"), reordered.Status.Listeners[1].Name)
	require.Len(t, reordered.Status.Listeners[0].Conditions, 1)
	require.Len(t, reordered.Status.Listeners[1].Conditions, 1)
	assert.Equal(t, storedLTT, reordered.Status.Listeners[0].Conditions[0].LastTransitionTime)
	assert.Equal(t, storedLTT, reordered.Status.Listeners[1].Conditions[0].LastTransitionTime)
}

func TestSetListenersStatus_PortUnavailable(t *testing.T) {
	for _, tc := range []struct {
		reason         gatewayv1.ListenerConditionReason
		wantProgrammed metav1.ConditionStatus
		wantReason     gatewayv1.ListenerConditionReason
		wantMessage    string
	}{
		{gatewayv1.ListenerReasonPortUnavailable, metav1.ConditionFalse, gatewayv1.ListenerReasonInvalid, "Listener is not accepted: its port is unavailable."},
		{gatewayv1.ListenerReasonProtocolConflict, metav1.ConditionTrue, gatewayv1.ListenerReasonProgrammed, ""},
		{gatewayv1.ListenerReasonUnsupportedProtocol, metav1.ConditionTrue, gatewayv1.ListenerReasonProgrammed, ""},
	} {
		t.Run(string(tc.reason), func(t *testing.T) {
			gw := &gwtypes.Gateway{
				Status: gatewayv1.GatewayStatus{
					Listeners: []gatewayv1.ListenerStatus{{
						Name: "tcp",
						Conditions: []metav1.Condition{
							{Type: string(gatewayv1.ListenerConditionAccepted), Status: metav1.ConditionFalse, Reason: string(tc.reason)},
							{Type: string(gatewayv1.ListenerConditionResolvedRefs), Status: metav1.ConditionTrue, Reason: string(gatewayv1.ListenerReasonResolvedRefs)},
						},
					}},
				},
			}

			gwAware := gatewayConditionsAndListenersAware(gw)
			gwAware.setListenersStatus(metav1.ConditionTrue)

			programmed, ok := k8sutils.GetCondition(
				kcfgconsts.ConditionType(gatewayv1.ListenerConditionProgrammed),
				listenerConditionsAware(&gw.Status.Listeners[0]),
			)
			require.True(t, ok)
			assert.Equal(t, tc.wantProgrammed, programmed.Status)
			assert.Equal(t, string(tc.wantReason), programmed.Reason)
			assert.Equal(t, tc.wantMessage, programmed.Message)
		})
	}
}

func TestSetListenersProgrammedPending(t *testing.T) {
	storedLTT := metav1.NewTime(time.Now().Add(-time.Hour))
	generation := int64(1)

	gw := &gwtypes.Gateway{
		APIVersion: gatewayv1.GroupVersion.String(),
		Kind:       "Gateway",
		Name:       "test-gw",
		Namespace:  "test-namespace",
		Generation: generation,
		Status: gatewayv1.GatewayStatus{
			Listeners: []gatewayv1.ListenerStatus{
				{
					Name: "http",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionProgrammed),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonProgrammed),
							ObservedGeneration: generation,
							LastTransitionTime: storedLTT,
						},
					},
				},
				{
					Name: "https",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionProgrammed),
							Status:             metav1.ConditionFalse,
							Reason:             string(gatewayv1.ListenerReasonPending),
							ObservedGeneration: generation,
							LastTransitionTime: storedLTT,
						},
					},
				},
			},
		},
	}

	gwAware := gatewayConditionsAndListenersAware(gw)
	gwAware.setListenersProgrammedPending()

	httpProgrammed, ok := k8sutils.GetCondition(
		kcfgconsts.ConditionType(gatewayv1.ListenerConditionProgrammed),
		listenerConditionsAware(&gw.Status.Listeners[0]),
	)
	require.True(t, ok)
	assert.Equal(t, metav1.ConditionFalse, httpProgrammed.Status, "programmed listener must be reset to False")
	assert.Equal(t, string(gatewayv1.ListenerReasonPending), httpProgrammed.Reason)
	assert.NotEqual(t, storedLTT, httpProgrammed.LastTransitionTime,
		"transition True->False must update LastTransitionTime")

	httpsProgrammed, ok := k8sutils.GetCondition(
		kcfgconsts.ConditionType(gatewayv1.ListenerConditionProgrammed),
		listenerConditionsAware(&gw.Status.Listeners[1]),
	)
	require.True(t, ok)
	assert.Equal(t, storedLTT, httpsProgrammed.LastTransitionTime,
		"already pending listener must keep its LastTransitionTime")
}

func TestSetResolvedRefsAndSupportedKindsDemotesProgrammed(t *testing.T) {
	storedLTT := metav1.NewTime(time.Now().Add(-time.Hour))
	generation := int64(1)

	// The listener references a Secret that is absent from the client. This is
	// what a Secret deletion looks like to a reconcile triggered by the Secret
	// watch: ResolvedRefs flips to False with no generation bump, so the
	// carried-over listener status must not keep Programmed=True.
	gw := &gwtypes.Gateway{
		APIVersion: gatewayv1.GroupVersion.String(),
		Kind:       "Gateway",
		Name:       "test-gw",
		Namespace:  "test-namespace",
		Generation: generation,
		Spec: gwtypes.GatewaySpec{
			Listeners: []gwtypes.Listener{
				{
					Name:     "https",
					Protocol: gatewayv1.HTTPSProtocolType,
					Port:     443,
					TLS: &gatewayv1.ListenerTLSConfig{
						Mode: new(gatewayv1.TLSModeTerminate),
						CertificateRefs: []gatewayv1.SecretObjectReference{
							{Name: "missing-secret"},
						},
					},
				},
			},
		},
		Status: gatewayv1.GatewayStatus{
			Listeners: []gatewayv1.ListenerStatus{
				{
					Name: "https",
					Conditions: []metav1.Condition{
						{
							Type:               string(gatewayv1.ListenerConditionProgrammed),
							Status:             metav1.ConditionTrue,
							Reason:             string(gatewayv1.ListenerReasonProgrammed),
							ObservedGeneration: generation,
							LastTransitionTime: storedLTT,
						},
					},
				},
			},
		},
	}

	fakeClient := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		Build()

	gwAware := gatewayConditionsAndListenersAware(gw)
	require.NoError(t, gwAware.setResolvedRefsAndSupportedKinds(
		t.Context(), fakeClient, schema.GroupVersion{Group: "policy.networking.k8s.io", Version: "v1"}, nil, nil,
	))

	programmed, ok := k8sutils.GetCondition(
		kcfgconsts.ConditionType(gatewayv1.ListenerConditionProgrammed),
		listenerConditionsAware(&gw.Status.Listeners[0]),
	)
	require.True(t, ok)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status,
		"carried-over Programmed=True must not outlive unresolved references")
	assert.Equal(t, string(gatewayv1.ListenerReasonPending), programmed.Reason)
	assert.Equal(t, "Listener references are not resolved yet.", programmed.Message)

	resolvedRefs, ok := k8sutils.GetCondition(
		kcfgconsts.ConditionType(gatewayv1.ListenerConditionResolvedRefs),
		listenerConditionsAware(&gw.Status.Listeners[0]),
	)
	require.True(t, ok)
	assert.Equal(t, metav1.ConditionFalse, resolvedRefs.Status)
}

func TestEnforceKonnectGatewayControlPlaneSpec(t *testing.T) {
	ns := func(s string) *string { return &s }

	// The unqualified name a Control Plane created before the fix in
	// https://github.com/Kong/kong-operator/issues/4079 carries. Every case seeds it and
	// asserts it survives: renaming it here would rename every Control Plane already created
	// in Konnect, on the first reconcile after an upgrade.
	const legacyKonnectName = "test-kgcp"

	authRef := konnectv1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef{
		Name:      "my-auth",
		Namespace: ns("my-ns"),
	}
	otherAuthRef := konnectv1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef{
		Name:      "other-auth",
		Namespace: ns("other-ns"),
	}

	makeKGCP := func(
		currentAuthRef konnectv1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef, programmed bool,
	) *konnectv1alpha2.KonnectGatewayControlPlane {
		kgcp := &konnectv1alpha2.KonnectGatewayControlPlane{
			Namespace: "default",
			Name:      "test-kgcp",
		}
		kgcp.Spec.CreateControlPlaneRequest = &sdkkonnectcomp.CreateControlPlaneRequest{
			Name: legacyKonnectName,
		}
		kgcp.Spec.KonnectConfiguration.APIAuthConfigurationRef = currentAuthRef
		if programmed {
			kgcp.SetConditions([]metav1.Condition{
				{
					Type:               string(gatewayv1.GatewayConditionProgrammed),
					Status:             metav1.ConditionTrue,
					Reason:             string(gatewayv1.GatewayReasonProgrammed),
					LastTransitionTime: metav1.Now(),
				},
			})
		}
		return kgcp
	}

	withAPIAuthValid := func(
		kgcp *konnectv1alpha2.KonnectGatewayControlPlane,
		status metav1.ConditionStatus,
	) *konnectv1alpha2.KonnectGatewayControlPlane {
		kgcp.Status.Conditions = append(kgcp.Status.Conditions, metav1.Condition{
			Type:               konnectv1alpha1.KonnectEntityAPIAuthConfigurationValidConditionType,
			Status:             status,
			Reason:             "Valid",
			LastTransitionTime: metav1.Now(),
		})
		return kgcp
	}

	tests := []struct {
		name          string
		gatewayConfig *GatewayConfiguration
		kgcp          *konnectv1alpha2.KonnectGatewayControlPlane
		wantPatched   bool
		wantAuthRef   konnectv1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef
	}{
		{
			name:          "no konnect config - no patch",
			gatewayConfig: &GatewayConfiguration{},
			kgcp:          makeKGCP(authRef, false),
			wantPatched:   false,
			wantAuthRef:   authRef,
		},
		{
			name: "auth ref matches - no patch",
			gatewayConfig: &GatewayConfiguration{
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					Konnect: &operatorv2beta1.KonnectOptions{
						APIAuthConfigurationRef: &authRef,
					},
				},
			},
			kgcp:        makeKGCP(authRef, false),
			wantPatched: false,
			wantAuthRef: authRef,
		},
		{
			name: "auth ref differs, APIAuthValid=False, not programmed - patch applied",
			gatewayConfig: &GatewayConfiguration{
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					Konnect: &operatorv2beta1.KonnectOptions{
						APIAuthConfigurationRef: &authRef,
					},
				},
			},
			kgcp:        withAPIAuthValid(makeKGCP(otherAuthRef, false), metav1.ConditionFalse),
			wantPatched: true,
			wantAuthRef: authRef,
		},
		{
			name: "auth ref differs, APIAuthValid absent, not programmed - patch",
			gatewayConfig: &GatewayConfiguration{
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					Konnect: &operatorv2beta1.KonnectOptions{
						APIAuthConfigurationRef: &authRef,
					},
				},
			},
			kgcp:        makeKGCP(otherAuthRef, false),
			wantPatched: true,
			wantAuthRef: authRef,
		},
		{
			name: "auth ref differs, APIAuthValid=True, already programmed - no patch",
			gatewayConfig: &GatewayConfiguration{
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					Konnect: &operatorv2beta1.KonnectOptions{
						APIAuthConfigurationRef: &authRef,
					},
				},
			},
			kgcp:        withAPIAuthValid(makeKGCP(otherAuthRef, true), metav1.ConditionTrue),
			wantPatched: false,
			wantAuthRef: otherAuthRef,
		},
		{
			name: "no auth ref in config - no patch even when kgcp has one",
			gatewayConfig: &GatewayConfiguration{
				Spec: operatorv2beta1.GatewayConfigurationSpec{
					Konnect: &operatorv2beta1.KonnectOptions{},
				},
			},
			kgcp:        makeKGCP(otherAuthRef, false),
			wantPatched: false,
			wantAuthRef: otherAuthRef,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeClient := fakectrlruntimeclient.NewClientBuilder().
				WithScheme(scheme.Get()).
				WithObjects(tt.kgcp).
				Build()
			reconciler := &Reconciler{Client: fakeClient}
			ctx := t.Context()

			patched, err := reconciler.enforceKonnectGatewayControlPlaneSpec(ctx, &gwtypes.Gateway{}, nil, tt.kgcp, tt.gatewayConfig)
			require.NoError(t, err)
			require.Equal(t, tt.wantPatched, patched)

			// Fetch from fake store to confirm persisted state.
			var got konnectv1alpha2.KonnectGatewayControlPlane
			require.NoError(t, fakeClient.Get(ctx, client.ObjectKeyFromObject(tt.kgcp), &got))
			assert.Equal(t, tt.wantAuthRef, got.Spec.KonnectConfiguration.APIAuthConfigurationRef)

			// The Konnect-side name is write-once at creation, patched authRef or not.
			require.NotNil(t, got.Spec.CreateControlPlaneRequest)
			assert.Equal(t, legacyKonnectName, got.Spec.CreateControlPlaneRequest.Name,
				"spec.createControlPlaneRequest.name must not be modified on an existing KonnectGatewayControlPlane")
		})
	}
}

func TestHasStaticNaming(t *testing.T) {
	testCases := []struct {
		name        string
		annotations map[string]string
		expected    bool
	}{
		{
			name:        "annotation set to true",
			annotations: map[string]string{consts.GatewayStaticNamingAnnotation: "true"},
			expected:    true,
		},
		{
			name:        "annotation set to false",
			annotations: map[string]string{consts.GatewayStaticNamingAnnotation: "false"},
			expected:    false,
		},
		{
			name:        "annotation absent",
			annotations: map[string]string{"some-other": "annotation"},
			expected:    false,
		},
		{
			name:        "annotations map is nil",
			annotations: nil,
			expected:    false,
		},
		{
			name:        "annotation set to True is not opting in",
			annotations: map[string]string{consts.GatewayStaticNamingAnnotation: "True"},
			expected:    false,
		},
		{
			name:        "annotation set to 1 is not opting in",
			annotations: map[string]string{consts.GatewayStaticNamingAnnotation: "1"},
			expected:    false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gateway := &gwtypes.Gateway{
				Namespace:   "staging",
				Name:        "edge-gw",
				Annotations: tc.annotations,
			}
			assert.Equal(t, tc.expected, hasStaticNaming(gateway))
		})
	}
}

// TestKonnectControlPlaneName covers the derivation of the Konnect-side Control Plane name:
// namespace-qualified under static naming (https://github.com/Kong/kong-operator/issues/4079),
// identical to the Kubernetes name on the dynamic path
// (https://github.com/Kong/kong-operator/issues/3357).
func TestKonnectControlPlaneName(t *testing.T) {
	testCases := []struct {
		name        string
		annotations map[string]string
		// When false, the Konnect name must equal the generated Kubernetes name, which
		// carries a random suffix and cannot be asserted as a literal.
		staticNaming        bool
		expectedKonnectName string
	}{
		{
			name:                "static naming qualifies the Konnect name with the namespace",
			annotations:         map[string]string{consts.GatewayStaticNamingAnnotation: "true"},
			staticNaming:        true,
			expectedKonnectName: "staging_edge-gw",
		},
		{
			name:         "annotation set to false leaves the dynamic name untouched",
			annotations:  map[string]string{consts.GatewayStaticNamingAnnotation: "false"},
			staticNaming: false,
		},
		{
			name:         "annotation absent leaves the dynamic name untouched",
			annotations:  map[string]string{"some-other": "annotation"},
			staticNaming: false,
		},
		{
			name:         "nil annotations map leaves the dynamic name untouched",
			annotations:  nil,
			staticNaming: false,
		},
		{
			name:         "annotation set to True is not opting in",
			annotations:  map[string]string{consts.GatewayStaticNamingAnnotation: "True"},
			staticNaming: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gateway := &gwtypes.Gateway{
				Namespace:   "staging",
				Name:        "edge-gw",
				Annotations: tc.annotations,
			}

			// Derived exactly as createKonnectGatewayControlPlane does it.
			kgcp := &konnectv1alpha2.KonnectGatewayControlPlane{}
			kgcpName := setObjectNamespaceName(gateway, kgcp)
			konnectName := konnectControlPlaneName(gateway, kgcpName)

			assert.Equal(t, gateway.Namespace, kgcp.Namespace)

			if tc.staticNaming {
				// Unqualified Kubernetes name: the point of the annotation.
				assert.Equal(t, gateway.Name, kgcp.Name)
				assert.Equal(t, tc.expectedKonnectName, konnectName)
				assert.NotEqual(t, kgcpName, konnectName,
					"under static naming the Konnect name must differ from the Kubernetes name")
				return
			}

			// Random suffix: assert the relationship between the names, not a literal.
			assert.Equal(t, kgcpName, konnectName,
				"under dynamic naming the Konnect name must equal the Kubernetes name "+
					"(https://github.com/Kong/kong-operator/issues/3357)")
			assert.NotEqual(t, gateway.Name, kgcpName,
				"the dynamic Kubernetes name must carry a random suffix")
			assert.NotEqual(t, gateway.Namespace+"-"+gateway.Name, konnectName,
				"the dynamic Konnect name must not be qualified with the namespace")
		})
	}
}

func TestEnforceKonnectGatewayControlPlaneSpec_Labels(t *testing.T) {
	const (
		gwName      = "my-gateway"
		gwNamespace = "default"
	)

	makeGateway := func(annotations map[string]string) *gwtypes.Gateway {
		return &gwtypes.Gateway{
			Namespace:   gwNamespace,
			Name:        gwName,
			Annotations: annotations,
		}
	}

	makeKGCP := func(currentLabels map[string]string) *konnectv1alpha2.KonnectGatewayControlPlane {
		return &konnectv1alpha2.KonnectGatewayControlPlane{
			Namespace: gwNamespace,
			Name:      "test-kgcp",
			Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
				CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
					Name:   "test-kgcp",
					Labels: currentLabels,
				},
			},
		}
	}

	makeMirrorKGCP := func() *konnectv1alpha2.KonnectGatewayControlPlane {
		return &konnectv1alpha2.KonnectGatewayControlPlane{
			Namespace: gwNamespace,
			Name:      "test-kgcp-mirror",
			Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
				Mirror: &konnectv1alpha2.MirrorSpec{
					Konnect: konnectv1alpha2.MirrorKonnect{ID: "mirror-id"},
				},
			},
		}
	}

	gatewayConfig := &GatewayConfiguration{
		Spec: operatorv2beta1.GatewayConfigurationSpec{
			Konnect: &operatorv2beta1.KonnectOptions{},
		},
	}

	t.Run("labels patched when annotation differs from current", func(t *testing.T) {
		gateway := makeGateway(map[string]string{metadata.AnnotationKeyKonnectCPLabels: "team=payments"})
		kgcp := makeKGCP(map[string]string{"team": "platform"})
		fakeClient := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(kgcp).Build()
		reconciler := &Reconciler{Client: fakeClient}
		ctx := t.Context()

		patched, err := reconciler.enforceKonnectGatewayControlPlaneSpec(ctx, gateway, nil, kgcp, gatewayConfig)
		require.NoError(t, err)
		assert.True(t, patched)

		var got konnectv1alpha2.KonnectGatewayControlPlane
		require.NoError(t, fakeClient.Get(ctx, client.ObjectKeyFromObject(kgcp), &got))
		assert.Equal(t, map[string]string{"team": "payments"}, got.Spec.CreateControlPlaneRequest.Labels)
	})

	t.Run("no patch when labels already match", func(t *testing.T) {
		gateway := makeGateway(map[string]string{metadata.AnnotationKeyKonnectCPLabels: "team=payments"})
		kgcp := makeKGCP(map[string]string{"team": "payments"})
		fakeClient := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(kgcp).Build()
		reconciler := &Reconciler{Client: fakeClient}
		ctx := t.Context()

		patched, err := reconciler.enforceKonnectGatewayControlPlaneSpec(ctx, gateway, nil, kgcp, gatewayConfig)
		require.NoError(t, err)
		assert.False(t, patched)
	})

	t.Run("mirror-mode KGCP is never touched", func(t *testing.T) {
		gateway := makeGateway(map[string]string{metadata.AnnotationKeyKonnectCPLabels: "team=payments"})
		kgcp := makeMirrorKGCP()
		fakeClient := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(kgcp).Build()
		reconciler := &Reconciler{Client: fakeClient}
		ctx := t.Context()

		patched, err := reconciler.enforceKonnectGatewayControlPlaneSpec(ctx, gateway, nil, kgcp, gatewayConfig)
		require.NoError(t, err)
		assert.False(t, patched)
	})

	t.Run("invalid annotation returns error without mutating the object", func(t *testing.T) {
		gateway := makeGateway(map[string]string{metadata.AnnotationKeyKonnectCPLabels: "not-a-valid-label"})
		kgcp := makeKGCP(map[string]string{"team": "platform"})
		fakeClient := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(kgcp).Build()
		reconciler := &Reconciler{Client: fakeClient}
		ctx := t.Context()

		patched, err := reconciler.enforceKonnectGatewayControlPlaneSpec(ctx, gateway, nil, kgcp, gatewayConfig)
		require.Error(t, err)
		assert.False(t, patched)

		var got konnectv1alpha2.KonnectGatewayControlPlane
		require.NoError(t, fakeClient.Get(ctx, client.ObjectKeyFromObject(kgcp), &got))
		assert.Equal(t, map[string]string{"team": "platform"}, got.Spec.CreateControlPlaneRequest.Labels)
	})
}

func TestEnforceKonnectExtensionSpec(t *testing.T) {
	const (
		gwName      = "my-gateway"
		gwNamespace = "default"
	)

	makeGateway := func(annotations map[string]string) *gwtypes.Gateway {
		return &gwtypes.Gateway{
			Namespace:   gwNamespace,
			Name:        gwName,
			Annotations: annotations,
		}
	}

	makeKonnectExtension := func(currentLabels map[string]konnectv1alpha2.DataPlaneLabelValue) *konnectv1alpha2.KonnectExtension {
		konnectExt := &konnectv1alpha2.KonnectExtension{
			Namespace: gwNamespace,
			Name:      "test-konnect-ext",
			Spec: konnectv1alpha2.KonnectExtensionSpec{
				Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
					ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
						Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
							Type: commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
							KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
								Name:      "test-kgcp",
								Namespace: gwNamespace,
							},
						},
					},
				},
			},
		}
		if len(currentLabels) > 0 {
			konnectExt.Spec.Konnect.DataPlane = &konnectv1alpha2.KonnectExtensionDataPlane{Labels: currentLabels}
		}
		return konnectExt
	}

	t.Run("labels patched when annotation differs from current", func(t *testing.T) {
		gateway := makeGateway(map[string]string{metadata.AnnotationKeyKonnectDPLabels: "team=payments"})
		konnectExt := makeKonnectExtension(map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "platform"})
		fakeClient := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(konnectExt).Build()
		reconciler := &Reconciler{Client: fakeClient}
		ctx := t.Context()

		patched, err := reconciler.enforceKonnectExtensionSpec(ctx, gateway, nil, konnectExt)
		require.NoError(t, err)
		assert.True(t, patched)

		var got konnectv1alpha2.KonnectExtension
		require.NoError(t, fakeClient.Get(ctx, client.ObjectKeyFromObject(konnectExt), &got))
		require.NotNil(t, got.Spec.Konnect.DataPlane)
		assert.Equal(t, map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "payments"}, got.Spec.Konnect.DataPlane.Labels)
	})

	t.Run("no patch when labels already match", func(t *testing.T) {
		gateway := makeGateway(map[string]string{metadata.AnnotationKeyKonnectDPLabels: "team=payments"})
		konnectExt := makeKonnectExtension(map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "payments"})
		fakeClient := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(konnectExt).Build()
		reconciler := &Reconciler{Client: fakeClient}
		ctx := t.Context()

		patched, err := reconciler.enforceKonnectExtensionSpec(ctx, gateway, nil, konnectExt)
		require.NoError(t, err)
		assert.False(t, patched)
	})

	t.Run("labels cleared when annotation is removed", func(t *testing.T) {
		gateway := makeGateway(nil)
		konnectExt := makeKonnectExtension(map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "payments"})
		fakeClient := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(konnectExt).Build()
		reconciler := &Reconciler{Client: fakeClient}
		ctx := t.Context()

		patched, err := reconciler.enforceKonnectExtensionSpec(ctx, gateway, nil, konnectExt)
		require.NoError(t, err)
		assert.True(t, patched)

		var got konnectv1alpha2.KonnectExtension
		require.NoError(t, fakeClient.Get(ctx, client.ObjectKeyFromObject(konnectExt), &got))
		assert.Nil(t, got.Spec.Konnect.DataPlane)
	})

	t.Run("invalid annotation returns error without mutating the object", func(t *testing.T) {
		gateway := makeGateway(map[string]string{metadata.AnnotationKeyKonnectDPLabels: "not-a-valid-label"})
		konnectExt := makeKonnectExtension(map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "platform"})
		fakeClient := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(konnectExt).Build()
		reconciler := &Reconciler{Client: fakeClient}
		ctx := t.Context()

		patched, err := reconciler.enforceKonnectExtensionSpec(ctx, gateway, nil, konnectExt)
		require.Error(t, err)
		assert.False(t, patched)

		var got konnectv1alpha2.KonnectExtension
		require.NoError(t, fakeClient.Get(ctx, client.ObjectKeyFromObject(konnectExt), &got))
		require.NotNil(t, got.Spec.Konnect.DataPlane)
		assert.Equal(t, map[string]konnectv1alpha2.DataPlaneLabelValue{"team": "platform"}, got.Spec.Konnect.DataPlane.Labels)
	})
}

func TestFindListenerStatus(t *testing.T) {
	statuses := []gatewayv1.ListenerStatus{
		{Name: "https"},
		{Name: "http"},
	}

	found := findListenerStatus(statuses, "http")
	require.NotNil(t, found)
	assert.Equal(t, gatewayv1.SectionName("http"), found.Name)
	assert.Nil(t, findListenerStatus(statuses, "missing"))
}

// Listener status setters must address entries by name, not by position: the
// status list may be in a different order than the spec and a set has fewer
// listeners than the merged list.
func TestListenerStatusSetters_FindByName(t *testing.T) {
	newGateway := func() (*gwtypes.Gateway, gatewayConditionsAndListenersAwareT) {
		gw := &gwtypes.Gateway{
			Name: "gw", Namespace: "ns", Generation: 1,
			Spec: gwtypes.GatewaySpec{
				Listeners: []gwtypes.Listener{
					{
						Name:     "http",
						Protocol: gatewayv1.HTTPProtocolType,
						Port:     80,
						AllowedRoutes: &gwtypes.AllowedRoutes{
							Namespaces: &gwtypes.RouteNamespaces{From: new(gatewayv1.NamespacesFromNone)},
						},
					},
					{
						Name:     "tcp",
						Protocol: gatewayv1.TCPProtocolType,
						Port:     9000,
						AllowedRoutes: &gwtypes.AllowedRoutes{
							Namespaces: &gwtypes.RouteNamespaces{From: new(gatewayv1.NamespacesFromNone)},
						},
					},
				},
			},
			Status: gatewayv1.GatewayStatus{
				Listeners: []gatewayv1.ListenerStatus{
					{Name: "tcp", Conditions: []metav1.Condition{}, SupportedKinds: []gatewayv1.RouteGroupKind{}},
					{Name: "http", Conditions: []metav1.Condition{}, SupportedKinds: []gatewayv1.RouteGroupKind{}},
				},
			},
		}
		return gw, gatewayConditionsAndListenersAware(gw)
	}

	t.Run("setConflicted", func(t *testing.T) {
		gw, aware := newGateway()
		aware.setConflicted()
		for _, name := range []gatewayv1.SectionName{"http", "tcp"} {
			entry := findListenerStatus(gw.Status.Listeners, name)
			require.NotNil(t, entry)
			cond, ok := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.ListenerConditionConflicted), listenerConditionsAware(entry))
			require.True(t, ok, "listener %s", name)
			assert.Equal(t, metav1.ConditionFalse, cond.Status)
		}
	})

	t.Run("initProgrammedAndListenersStatus", func(t *testing.T) {
		gw, aware := newGateway()
		aware.initProgrammedAndListenersStatus()
		for _, name := range []gatewayv1.SectionName{"http", "tcp"} {
			entry := findListenerStatus(gw.Status.Listeners, name)
			require.NotNil(t, entry)
			cond, ok := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.ListenerConditionProgrammed), listenerConditionsAware(entry))
			require.True(t, ok, "listener %s", name)
			assert.Equal(t, metav1.ConditionFalse, cond.Status)
			assert.Equal(t, string(gatewayv1.ListenerReasonPending), cond.Reason)
		}
	})

	t.Run("setAcceptedAndAttachedRoutes", func(t *testing.T) {
		gw, aware := newGateway()
		cl := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).Build()
		require.NoError(t, aware.setAcceptedAndAttachedRoutes(t.Context(), cl, nil, nil))
		for _, name := range []gatewayv1.SectionName{"http", "tcp"} {
			entry := findListenerStatus(gw.Status.Listeners, name)
			require.NotNil(t, entry)
			cond, ok := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.ListenerConditionAccepted), listenerConditionsAware(entry))
			require.True(t, ok, "listener %s", name)
			assert.Equal(t, metav1.ConditionTrue, cond.Status)
			assert.Equal(t, int32(0), entry.AttachedRoutes)
		}
	})

	t.Run("setResolvedRefsAndSupportedKinds", func(t *testing.T) {
		gw, aware := newGateway()
		// SupportedKinds is only reported for accepted listeners.
		for _, name := range []gatewayv1.SectionName{"http", "tcp"} {
			entry := findListenerStatus(gw.Status.Listeners, name)
			require.NotNil(t, entry)
			k8sutils.SetCondition(metav1.Condition{
				Type:   string(gatewayv1.ListenerConditionAccepted),
				Status: metav1.ConditionTrue,
				Reason: string(gatewayv1.ListenerReasonAccepted),
			}, listenerConditionsAware(entry))
		}
		cl := fakectrlruntimeclient.NewClientBuilder().WithScheme(scheme.Get()).Build()
		require.NoError(t, aware.setResolvedRefsAndSupportedKinds(t.Context(), cl, schema.GroupVersion{}, nil, nil))

		group := gatewayv1.Group(gatewayv1.GroupVersion.Group)
		httpEntry := findListenerStatus(gw.Status.Listeners, "http")
		require.NotNil(t, httpEntry)
		assert.Equal(t, []gatewayv1.RouteGroupKind{
			{Group: &group, Kind: "GRPCRoute"},
			{Group: &group, Kind: "HTTPRoute"},
		}, httpEntry.SupportedKinds)
		tcpEntry := findListenerStatus(gw.Status.Listeners, "tcp")
		require.NotNil(t, tcpEntry)
		assert.Equal(t, []gatewayv1.RouteGroupKind{
			{Group: &group, Kind: "TCPRoute"},
		}, tcpEntry.SupportedKinds)
	})

	t.Run("missing status entry is appended", func(t *testing.T) {
		gw, aware := newGateway()
		gw.Status.Listeners = gw.Status.Listeners[:0]
		aware.setConflicted()
		require.Len(t, gw.Status.Listeners, 2)
		assert.Equal(t, gatewayv1.SectionName("http"), gw.Status.Listeners[0].Name)
		assert.Equal(t, gatewayv1.SectionName("tcp"), gw.Status.Listeners[1].Name)
	})
}

func TestKeepProgrammedWhileControlPlaneStarts(t *testing.T) {
	const generation = int64(2)

	programmed := func(status metav1.ConditionStatus, observedGeneration int64) metav1.Condition {
		return metav1.Condition{
			Type:               string(gatewayv1.GatewayConditionProgrammed),
			Status:             status,
			Reason:             string(gatewayv1.GatewayReasonProgrammed),
			ObservedGeneration: observedGeneration,
		}
	}
	dataPlaneReady := func(status metav1.ConditionStatus) metav1.Condition {
		return metav1.Condition{
			Type:               string(kcfggateway.DataPlaneReadyType),
			Status:             status,
			Reason:             string(kcfgdataplane.ResourceReadyReason),
			ObservedGeneration: generation,
		}
	}
	controlPlaneReady := func(status metav1.ConditionStatus, reason string) metav1.Condition {
		return metav1.Condition{
			Type:               string(kcfggateway.ControlPlaneReadyType),
			Status:             status,
			Reason:             reason,
			ObservedGeneration: generation,
		}
	}
	gatewayWith := func(conditions ...metav1.Condition) gatewayConditionsAndListenersAwareT {
		return gatewayConditionsAndListenersAware(&gwtypes.Gateway{
			Name:       "gw",
			Namespace:  "ns",
			Generation: generation,
			Status:     gatewayv1.GatewayStatus{Conditions: conditions},
		})
	}
	waiting := string(kcfgdataplane.WaitingToBecomeReadyReason)

	testCases := []struct {
		name     string
		old      gatewayConditionsAndListenersAwareT
		current  gatewayConditionsAndListenersAwareT
		expected bool
	}{
		{
			name: "programmed for current generation, dataplane ready, controlplane waiting: keep",
			old:  gatewayWith(programmed(metav1.ConditionTrue, generation)),
			current: gatewayWith(
				dataPlaneReady(metav1.ConditionTrue),
				controlPlaneReady(metav1.ConditionFalse, waiting),
			),
			expected: true,
		},
		{
			name: "programmed for previous generation: do not keep",
			old:  gatewayWith(programmed(metav1.ConditionTrue, generation-1)),
			current: gatewayWith(
				dataPlaneReady(metav1.ConditionTrue),
				controlPlaneReady(metav1.ConditionFalse, waiting),
			),
			expected: false,
		},
		{
			name: "not programmed: do not keep",
			old:  gatewayWith(programmed(metav1.ConditionFalse, generation)),
			current: gatewayWith(
				dataPlaneReady(metav1.ConditionTrue),
				controlPlaneReady(metav1.ConditionFalse, waiting),
			),
			expected: false,
		},
		{
			name: "no programmed condition: do not keep",
			old:  gatewayWith(),
			current: gatewayWith(
				dataPlaneReady(metav1.ConditionTrue),
				controlPlaneReady(metav1.ConditionFalse, waiting),
			),
			expected: false,
		},
		{
			name: "dataplane not ready: do not keep",
			old:  gatewayWith(programmed(metav1.ConditionTrue, generation)),
			current: gatewayWith(
				dataPlaneReady(metav1.ConditionFalse),
				controlPlaneReady(metav1.ConditionFalse, waiting),
			),
			expected: false,
		},
		{
			name: "controlplane unable to provision: do not keep",
			old:  gatewayWith(programmed(metav1.ConditionTrue, generation)),
			current: gatewayWith(
				dataPlaneReady(metav1.ConditionTrue),
				controlPlaneReady(metav1.ConditionFalse, string(kcfgdataplane.UnableToProvisionReason)),
			),
			expected: false,
		},
		{
			name:     "no controlplane ready condition: do not keep",
			old:      gatewayWith(programmed(metav1.ConditionTrue, generation)),
			current:  gatewayWith(dataPlaneReady(metav1.ConditionTrue)),
			expected: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, keepProgrammedWhileControlPlaneStarts(tc.old, tc.current))
		})
	}
}

func TestSetListenersStatus_NotProgrammedIsPending(t *testing.T) {
	gw := &gwtypes.Gateway{
		Status: gatewayv1.GatewayStatus{
			Listeners: []gatewayv1.ListenerStatus{{
				Name: "http",
				Conditions: []metav1.Condition{
					{Type: string(gatewayv1.ListenerConditionAccepted), Status: metav1.ConditionTrue, Reason: string(gatewayv1.ListenerReasonAccepted)},
					{Type: string(gatewayv1.ListenerConditionResolvedRefs), Status: metav1.ConditionTrue, Reason: string(gatewayv1.ListenerReasonResolvedRefs)},
				},
			}},
		},
	}

	gwAware := gatewayConditionsAndListenersAware(gw)
	gwAware.setListenersStatus(metav1.ConditionFalse)

	programmed, ok := k8sutils.GetCondition(
		kcfgconsts.ConditionType(gatewayv1.ListenerConditionProgrammed),
		listenerConditionsAware(&gw.Status.Listeners[0]),
	)
	require.True(t, ok)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonPending), programmed.Reason)
}

func TestSetProgrammedWhileControlPlaneNotReady(t *testing.T) {
	const generation = int64(2)

	newGateway := func(programmedGeneration int64) *gwtypes.Gateway {
		return &gwtypes.Gateway{
			Name:       "gw",
			Namespace:  "ns",
			Generation: generation,
			Status: gatewayv1.GatewayStatus{
				Conditions: []metav1.Condition{
					{
						Type:               string(gatewayv1.GatewayConditionProgrammed),
						Status:             metav1.ConditionTrue,
						Reason:             string(gatewayv1.GatewayReasonProgrammed),
						ObservedGeneration: programmedGeneration,
					},
					{
						Type:               string(kcfggateway.DataPlaneReadyType),
						Status:             metav1.ConditionTrue,
						Reason:             string(kcfgdataplane.ResourceReadyReason),
						ObservedGeneration: generation,
					},
					{
						Type:               string(kcfggateway.ControlPlaneReadyType),
						Status:             metav1.ConditionFalse,
						Reason:             string(kcfgdataplane.WaitingToBecomeReadyReason),
						ObservedGeneration: generation,
					},
				},
				Listeners: []gatewayv1.ListenerStatus{{
					Name: "http",
					Conditions: []metav1.Condition{{
						Type:               string(gatewayv1.ListenerConditionProgrammed),
						Status:             metav1.ConditionTrue,
						Reason:             string(gatewayv1.ListenerReasonProgrammed),
						ObservedGeneration: generation,
					}},
				}},
			},
		}
	}

	testCases := []struct {
		name                 string
		programmedGeneration int64
		expectKept           bool
		expectProgrammed     metav1.ConditionStatus
	}{
		{
			name:                 "programmed for the current generation: gateway stays programmed",
			programmedGeneration: generation,
			expectKept:           true,
			expectProgrammed:     metav1.ConditionTrue,
		},
		{
			name:                 "programmed for a previous generation: gateway is not programmed",
			programmedGeneration: generation - 1,
			expectKept:           false,
			expectProgrammed:     metav1.ConditionFalse,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gw := newGateway(tc.programmedGeneration)
			old := gatewayConditionsAndListenersAware(gw.DeepCopy())

			kept := setProgrammedWhileControlPlaneNotReady(old, gatewayConditionsAndListenersAware(gw))

			assert.Equal(t, tc.expectKept, kept)
			programmed, ok := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.GatewayConditionProgrammed), gatewayConditionsAndListenersAware(gw))
			require.True(t, ok)
			assert.Equal(t, tc.expectProgrammed, programmed.Status)

			listenerProgrammed, ok := k8sutils.GetCondition(
				kcfgconsts.ConditionType(gatewayv1.ListenerConditionProgrammed),
				listenerConditionsAware(&gw.Status.Listeners[0]),
			)
			require.True(t, ok)
			assert.Equal(t, metav1.ConditionTrue, listenerProgrammed.Status, "listener status must not change")
			assert.Equal(t, string(gatewayv1.ListenerReasonProgrammed), listenerProgrammed.Reason)
		})
	}
}
