package gateway

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
)

// gatewayListenersAsEffective returns the given Gateway listeners as accepted entries
// of the effective listener list.
func gatewayListenersAsEffective(ls ...gatewayv1.Listener) []effectiveListener {
	out := make([]effectiveListener, 0, len(ls))
	for _, l := range ls {
		out = append(out, effectiveListener{Listener: l, Accepted: true})
	}
	return out
}

// renderEffectiveListeners builds the effective listener list of the Gateway and the
// sets, and renders it into new DataPlane options with the IPv4 family.
func renderEffectiveListeners(t *testing.T, gw *gwtypes.Gateway, sets ...gatewayv1.ListenerSet) *operatorv1beta1.DataPlaneOptions {
	t.Helper()
	opts := newProxyOnlyDataPlaneOptions()
	require.NoError(t, setDataPlaneOptionsForListeners(opts, buildEffectiveListeners(gw, sets, nil), nil, ipfamily.IPv4))
	return opts
}

// proxyEnv returns the value of the env var of the DataPlane proxy container, and
// whether it is set.
func proxyEnv(t *testing.T, opts *operatorv1beta1.DataPlaneOptions, name string) (string, bool) {
	t.Helper()
	container := k8sutils.GetPodContainerByName(&opts.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
	require.NotNil(t, container)
	env, ok := lo.Find(container.Env, func(e corev1.EnvVar) bool { return e.Name == name })
	return env.Value, ok
}

// ingressPorts returns the ingress Service ports of the DataPlane options.
func ingressPorts(t *testing.T, opts *operatorv1beta1.DataPlaneOptions) []operatorv1beta1.DataPlaneServicePort {
	t.Helper()
	require.NotNil(t, opts.Network.Services)
	require.NotNil(t, opts.Network.Services.Ingress)
	return opts.Network.Services.Ingress.Ports
}

func ingressPortNames(t *testing.T, opts *operatorv1beta1.DataPlaneOptions) []string {
	t.Helper()
	return lo.Map(ingressPorts(t, opts), func(p operatorv1beta1.DataPlaneServicePort, _ int) string { return p.Name })
}

// portMapKeys returns the listener ports of a KONG_PORT_MAPS value.
func portMapKeys(portMaps string) []string {
	if portMaps == "" {
		return nil
	}
	return lo.Map(strings.Split(portMaps, ","), func(e string, _ int) string {
		return strings.SplitN(e, ":", 2)[0]
	})
}

func tlsPassthrough(l gatewayv1.ListenerEntry) gatewayv1.ListenerEntry {
	l.TLS = &gatewayv1.ListenerTLSConfig{Mode: new(gatewayv1.TLSModePassthrough)}
	return l
}

func TestSetDataPlaneOptionsForListeners_TenHTTPSListenersOn443(t *testing.T) {
	gw := gatewayWithListeners(
		gwListener("https", gatewayv1.HTTPSProtocolType, 443, "gw.example.com"),
		gwListener("tcp-443", gatewayv1.TCPProtocolType, 443),
	)
	sets := make([]gatewayv1.ListenerSet, 0, 8)
	for i := 1; i <= 8; i++ {
		hostname := fmt.Sprintf("team-%d.example.com", i)
		if i == 8 {
			hostname = "team-1.example.com"
		}
		sets = append(sets, listenerSet("ns", fmt.Sprintf("team-%d", i), effectiveListenersT0.Add(time.Duration(i)*time.Minute),
			setEntry("https", gatewayv1.HTTPSProtocolType, 443, hostname),
		))
	}

	opts := renderEffectiveListeners(t, gw, sets...)

	assert.Equal(t, []operatorv1beta1.DataPlaneServicePort{
		{Name: "https", Port: 443, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(8443)},
	}, ingressPorts(t, opts))
	portMaps, ok := proxyEnv(t, opts, "KONG_PORT_MAPS")
	require.True(t, ok)
	assert.Equal(t, "443:8443", portMaps)
	streamListen, ok := proxyEnv(t, opts, "KONG_STREAM_LISTEN")
	assert.False(t, ok, "KONG_STREAM_LISTEN should not be set, got %q", streamListen)
}

func TestSetDataPlaneOptionsForListeners_FreeSetPort(t *testing.T) {
	gw := gatewayWithListeners(gwListener("http", gatewayv1.HTTPProtocolType, 80))
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "team-a", effectiveListenersT0, setEntry("tcp-6514", gatewayv1.TCPProtocolType, 6514)),
	}

	opts := renderEffectiveListeners(t, gw, sets...)

	assert.Equal(t, []operatorv1beta1.DataPlaneServicePort{
		{Name: "http", Port: 80, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(8000)},
		{Name: "team-a-tcp-6514", Port: 6514, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(6514)},
	}, ingressPorts(t, opts))
	portMaps, _ := proxyEnv(t, opts, "KONG_PORT_MAPS")
	assert.Equal(t, "6514:6514,80:8000", portMaps)
	streamListen, _ := proxyEnv(t, opts, "KONG_STREAM_LISTEN")
	assert.Equal(t, "0.0.0.0:6514 reuseport", streamListen)
}

func TestSetDataPlaneOptionsForListeners_ConflictingSetListenerKeepsFirstListenerPort(t *testing.T) {
	gw := gatewayWithListeners(gwListener("http", gatewayv1.HTTPProtocolType, 80))
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "c", effectiveListenersT0,
			setEntry("tls", gatewayv1.TLSProtocolType, 9443),
			setEntry("tcp", gatewayv1.TCPProtocolType, 9443),
		),
	}

	opts := renderEffectiveListeners(t, gw, sets...)

	assert.Equal(t, []operatorv1beta1.DataPlaneServicePort{
		{Name: "http", Port: 80, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(8000)},
		{Name: "c-tls", Port: 9443, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(9443)},
	}, ingressPorts(t, opts))
	portMaps, _ := proxyEnv(t, opts, "KONG_PORT_MAPS")
	assert.Equal(t, "80:8000,9443:9443", portMaps)
	streamListen, ok := proxyEnv(t, opts, "KONG_STREAM_LISTEN")
	require.True(t, ok)
	assert.Equal(t, "0.0.0.0:9443 ssl reuseport", streamListen)
}

func TestSetDataPlaneOptionsForListeners_SameListenerNameInTwoSets(t *testing.T) {
	t.Run("the set name makes the names unique", func(t *testing.T) {
		sets := []gatewayv1.ListenerSet{
			listenerSet("ns", "a", effectiveListenersT0, setEntry("https", gatewayv1.HTTPSProtocolType, 443)),
			listenerSet("ns", "b", effectiveListenersT0, setEntry("https", gatewayv1.HTTPSProtocolType, 8443)),
		}
		opts := renderEffectiveListeners(t, gatewayWithListeners(), sets...)
		names := ingressPortNames(t, opts)
		assert.Equal(t, []string{"a-https", "b-https"}, names)
		for _, n := range names {
			assert.Empty(t, validation.IsDNS1123Label(n), n)
		}
	})

	t.Run("names truncated to the same label get the port appended", func(t *testing.T) {
		long := strings.Repeat("a", 63)
		sets := []gatewayv1.ListenerSet{
			listenerSet("ns1", long, effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 9001)),
			listenerSet("ns2", long, effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 9002)),
		}
		opts := renderEffectiveListeners(t, gatewayWithListeners(), sets...)
		names := ingressPortNames(t, opts)
		assert.Equal(t, []string{long, strings.Repeat("a", 58) + "-9002"}, names)
		for _, n := range names {
			assert.Empty(t, validation.IsDNS1123Label(n), n)
		}
	})
}

func TestSetDataPlaneOptionsForListeners_SetNameCollidesWithGatewayListener(t *testing.T) {
	gw := gatewayWithListeners(gwListener("team-a-https", gatewayv1.HTTPSProtocolType, 8443))
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "team-a", effectiveListenersT0, setEntry("https", gatewayv1.HTTPSProtocolType, 443)),
	}

	opts := renderEffectiveListeners(t, gw, sets...)

	assert.Equal(t, []string{"team-a-https", "team-a-https-443"}, ingressPortNames(t, opts))
}

func TestSetDataPlaneOptionsForListeners_SetNameCollidesWithAllFallbacks(t *testing.T) {
	gw := gatewayWithListeners(
		gwListener("team-a-https", gatewayv1.HTTPSProtocolType, 8443),
		gwListener("team-a-https-443", gatewayv1.HTTPSProtocolType, 9443),
		gwListener("p-443-https", gatewayv1.HTTPSProtocolType, 10443),
		gwListener("p-443-https-2", gatewayv1.HTTPSProtocolType, 11443),
	)
	set := listenerSet("ns", "team-a", effectiveListenersT0, setEntry("https", gatewayv1.HTTPSProtocolType, 443))

	names := ingressPortNames(t, renderEffectiveListeners(t, gw, set))

	assert.Equal(t, []string{"team-a-https", "team-a-https-443", "p-443-https", "p-443-https-2", "p-443-https-3"}, names)
	for _, name := range names {
		assert.Empty(t, validation.IsDNS1123Label(name), name)
	}
}

func TestServicePortName(t *testing.T) {
	setListener := func(set, name string, protocol gatewayv1.ProtocolType, port gatewayv1.PortNumber) effectiveListener {
		return effectiveListener{Origin: setOrigin("ns", set), Listener: gwListener(name, protocol, port), Accepted: true}
	}

	testCases := []struct {
		name     string
		listener effectiveListener
		used     []string
		expected string
	}{
		{
			name:     "Gateway listener keeps its name",
			listener: effectiveListener{Listener: gwListener("http", gatewayv1.HTTPProtocolType, 80), Accepted: true},
			expected: "http",
		},
		{
			name:     "set listener is prefixed with the set name",
			listener: setListener("team-a", "https", gatewayv1.HTTPSProtocolType, 443),
			expected: "team-a-https",
		},
		{
			name:     "dots in the set name are replaced",
			listener: setListener("team.a", "https", gatewayv1.HTTPSProtocolType, 443),
			expected: "team-a-https",
		},
		{
			name:     "a trailing dash after truncation is trimmed",
			listener: setListener(strings.Repeat("a", 62), "tcp", gatewayv1.TCPProtocolType, 9000),
			expected: strings.Repeat("a", 62),
		},
		{
			name:     "a used name gets the port appended",
			listener: setListener("team-a", "https", gatewayv1.HTTPSProtocolType, 443),
			used:     []string{"team-a-https"},
			expected: "team-a-https-443",
		},
		{
			name:     "a name that is still used falls back to the port and protocol",
			listener: setListener("team-a", "https", gatewayv1.HTTPSProtocolType, 443),
			used:     []string{"team-a-https", "team-a-https-443"},
			expected: "p-443-https",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			used := map[string]struct{}{}
			for _, u := range tc.used {
				used[u] = struct{}{}
			}
			got := servicePortName(tc.listener, used)
			assert.Equal(t, tc.expected, got)
			assert.Empty(t, validation.IsDNS1123Label(got), got)
		})
	}
}

func TestSetDataPlaneOptionsForListeners_DeletingASetKeepsOtherKongPorts(t *testing.T) {
	gw := gatewayWithListeners()
	oldSet := listenerSet("ns", "old", effectiveListenersT0, setEntry("ldap", gatewayv1.TCPProtocolType, 389))
	newSet := listenerSet("ns", "new", effectiveListenersT0.Add(time.Minute), setEntry("ldaps", gatewayv1.TCPProtocolType, 636))

	targetPortOf636 := func(opts *operatorv1beta1.DataPlaneOptions) intstr.IntOrString {
		p, ok := lo.Find(ingressPorts(t, opts), func(p operatorv1beta1.DataPlaneServicePort) bool { return p.Port == 636 })
		require.True(t, ok, "port 636 should be an ingress port")
		return p.TargetPort
	}

	both := renderEffectiveListeners(t, gw, oldSet, newSet)
	portMaps, _ := proxyEnv(t, both, "KONG_PORT_MAPS")
	assert.Equal(t, "389:16773,636:17020", portMaps)
	assert.Equal(t, intstr.FromInt(17020), targetPortOf636(both))

	onlyNew := renderEffectiveListeners(t, gw, newSet)
	portMaps, _ = proxyEnv(t, onlyNew, "KONG_PORT_MAPS")
	assert.Equal(t, "636:17020", portMaps)
	assert.Equal(t, intstr.FromInt(17020), targetPortOf636(onlyNew))
}

func TestSetDataPlaneOptionsForListeners_SwappedSetsSameEnv(t *testing.T) {
	gw := gatewayWithListeners()
	x := func(created time.Time) gatewayv1.ListenerSet {
		return listenerSet("ns", "x", created,
			setEntry("tcp", gatewayv1.TCPProtocolType, 389),
			tlsPassthrough(setEntry("tls", gatewayv1.TLSProtocolType, 9443, "a.example.com")),
		)
	}
	y := func(created time.Time) gatewayv1.ListenerSet {
		return listenerSet("ns", "y", created,
			setEntry("tcp", gatewayv1.TCPProtocolType, 6514),
			tlsPassthrough(setEntry("tls", gatewayv1.TLSProtocolType, 9443, "b.example.com")),
		)
	}
	later := effectiveListenersT0.Add(time.Minute)

	first := renderEffectiveListeners(t, gw, x(effectiveListenersT0), y(later))
	second := renderEffectiveListeners(t, gw, x(later), y(effectiveListenersT0))

	for _, name := range []string{"KONG_PORT_MAPS", "KONG_STREAM_LISTEN"} {
		v1, ok := proxyEnv(t, first, name)
		require.True(t, ok, name)
		v2, ok := proxyEnv(t, second, name)
		require.True(t, ok, name)
		assert.Equal(t, v1, v2, name)
	}
	streamListen, _ := proxyEnv(t, first, "KONG_STREAM_LISTEN")
	assert.Equal(t, 1, strings.Count(streamListen, "0.0.0.0:9443 ssl"), streamListen)
}

func TestSetDataPlaneDeploymentListenPorts_TLSListenersShareOneSSLListen(t *testing.T) {
	listeners := gatewayListenersAsEffective(
		gwListener("tls-a", gatewayv1.TLSProtocolType, 9443, "a.example.com"),
		gwListener("tls-b", gatewayv1.TLSProtocolType, 9443, "b.example.com"),
	)
	opts := newProxyOnlyDataPlaneOptions()

	portMap, err := setDataPlaneDeploymentListenPorts(opts, listeners, ipfamily.IPv4)
	require.NoError(t, err)

	assert.Equal(t, map[int]int{9443: 9443}, portMap)
	streamListen, _ := proxyEnv(t, opts, "KONG_STREAM_LISTEN")
	assert.Equal(t, "0.0.0.0:9443 ssl reuseport", streamListen)
	portMaps, _ := proxyEnv(t, opts, "KONG_PORT_MAPS")
	assert.Equal(t, "9443:9443", portMaps)
}

func TestSetDataPlaneOptionsForListeners_NotAcceptedGatewayListenersKeepTheirPorts(t *testing.T) {
	t.Run("conflicted TCP and UDP listeners on one port", func(t *testing.T) {
		gw := gatewayWithListeners(
			gwListener("a", gatewayv1.TCPProtocolType, 9000),
			gwListener("b", gatewayv1.UDPProtocolType, 9000),
		)
		listeners := buildEffectiveListeners(gw, nil, nil)
		for _, l := range listeners {
			require.False(t, l.Accepted, l.Listener.Name)
			require.Equal(t, gatewayv1.ListenerReasonProtocolConflict, l.Reason, l.Listener.Name)
		}

		opts := renderEffectiveListeners(t, gw)

		assert.Equal(t, []operatorv1beta1.DataPlaneServicePort{
			{Name: "a", Port: 9000, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(9000)},
			{Name: "b", Port: 9000, Protocol: corev1.ProtocolUDP, TargetPort: intstr.FromInt(9000)},
		}, ingressPorts(t, opts))
		portMaps, _ := proxyEnv(t, opts, "KONG_PORT_MAPS")
		assert.Equal(t, "9000:9000", portMaps)
		streamListen, _ := proxyEnv(t, opts, "KONG_STREAM_LISTEN")
		assert.Equal(t, "0.0.0.0:9000 reuseport,0.0.0.0:9000 udp reuseport", streamListen)
	})

	t.Run("a listener with an unsupported protocol is skipped", func(t *testing.T) {
		gw := gatewayWithListeners(
			gwListener("http", gatewayv1.HTTPProtocolType, 80),
			gwListener("sctp", "SCTP", 9999),
		)
		opts := newProxyOnlyDataPlaneOptions()
		require.NoError(t, setDataPlaneOptionsForListeners(opts, buildEffectiveListeners(gw, nil, nil), nil, ipfamily.IPv4))

		assert.Equal(t, []operatorv1beta1.DataPlaneServicePort{
			{Name: "http", Port: 80, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(8000)},
		}, ingressPorts(t, opts))
		portMaps, ok := proxyEnv(t, opts, "KONG_PORT_MAPS")
		require.True(t, ok)
		assert.Equal(t, "80:8000", portMaps)
	})
}

func TestSetDataPlaneOptionsForListeners_OnlyUnsupportedProtocol(t *testing.T) {
	gw := gatewayWithListeners(gwListener("sctp", "SCTP", 9999))
	opts := newProxyOnlyDataPlaneOptions()
	require.NoError(t, setDataPlaneOptionsForListeners(opts, buildEffectiveListeners(gw, nil, nil), nil, ipfamily.IPv4))
	assert.Empty(t, ingressPorts(t, opts))

	dp := &operatorv1beta1.DataPlane{Spec: operatorv1beta1.DataPlaneSpec{DataPlaneOptions: *opts}}
	svc, err := k8sresources.GenerateNewIngressServiceForDataPlane(dp, k8sresources.ServicePortsFromDataPlaneIngressOpt(dp))
	require.NoError(t, err)
	assert.Equal(t, k8sresources.DefaultDataPlaneIngressServicePorts, svc.Spec.Ports)
}

func TestSetDataPlaneOptionsForListeners_ConflictedUDPAndHTTPOnOnePort(t *testing.T) {
	udp := gwListener("udp", gatewayv1.UDPProtocolType, 80)
	http := gwListener("http", gatewayv1.HTTPProtocolType, 80)

	testCases := []struct {
		name               string
		listeners          []gatewayv1.Listener
		expectedPortMaps   string
		expectedIngress    []operatorv1beta1.DataPlaneServicePort
		expectedStreamEnv  string
		expectStreamListen bool
	}{
		{
			name:             "UDP first",
			listeners:        []gatewayv1.Listener{udp, http},
			expectedPortMaps: "80:16464",
			expectedIngress: []operatorv1beta1.DataPlaneServicePort{
				{Name: "udp", Port: 80, Protocol: corev1.ProtocolUDP, TargetPort: intstr.FromInt(16464)},
			},
			expectedStreamEnv:  "0.0.0.0:16464 udp reuseport",
			expectStreamListen: true,
		},
		{
			name:             "HTTP first",
			listeners:        []gatewayv1.Listener{http, udp},
			expectedPortMaps: "80:8000",
			expectedIngress: []operatorv1beta1.DataPlaneServicePort{
				{Name: "http", Port: 80, Protocol: corev1.ProtocolTCP, TargetPort: intstr.FromInt(8000)},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gw := gatewayWithListeners(tc.listeners...)
			for _, l := range buildEffectiveListeners(gw, nil, nil) {
				require.Equal(t, gatewayv1.ListenerReasonProtocolConflict, l.Reason, l.Listener.Name)
				require.True(t, l.rendersPorts(), l.Listener.Name)
			}

			opts := renderEffectiveListeners(t, gw)

			portMaps, _ := proxyEnv(t, opts, "KONG_PORT_MAPS")
			assert.Equal(t, tc.expectedPortMaps, portMaps)
			ports := ingressPorts(t, opts)
			assert.Equal(t, tc.expectedIngress, ports)

			// What the DataPlane ports ValidatingAdmissionPolicy checks.
			kongPorts := lo.Map(strings.Split(portMaps, ","), func(e string, _ int) string {
				return strings.SplitN(e, ":", 2)[1]
			})
			for _, p := range ports {
				assert.Contains(t, kongPorts, p.TargetPort.String(), "target port of %+v", p)
				if p.Protocol == corev1.ProtocolUDP {
					assert.NotEqual(t, intstr.FromInt(consts.DataPlaneProxyPort), p.TargetPort, "UDP port %+v aimed at the HTTP proxy", p)
				}
			}

			streamListen, ok := proxyEnv(t, opts, "KONG_STREAM_LISTEN")
			assert.Equal(t, tc.expectStreamListen, ok, streamListen)
			assert.Equal(t, tc.expectedStreamEnv, streamListen)
		})
	}
}
