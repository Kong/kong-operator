package gateway

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
)

// gatewayWithListeners returns a Gateway with the given listeners and the listener
// status that the reconciler writes before it builds the effective listener list.
func gatewayWithListeners(ls ...gatewayv1.Listener) *gwtypes.Gateway {
	gw := &gwtypes.Gateway{
		Namespace: "default", Name: "gw",
		Spec: gatewayv1.GatewaySpec{Listeners: ls},
	}
	aware := gatewayConditionsAndListenersAware(gw)
	aware.initListenersStatus()
	aware.setConflicted()
	return gw
}

func listenerSet(ns, name string, created time.Time, ls ...gatewayv1.ListenerEntry) gatewayv1.ListenerSet {
	return gatewayv1.ListenerSet{
		Namespace:         ns,
		Name:              name,
		CreationTimestamp: metav1.NewTime(created),
		Spec:              gatewayv1.ListenerSetSpec{Listeners: ls},
	}
}

func gwListener(name string, protocol gatewayv1.ProtocolType, port gatewayv1.PortNumber, hostname ...string) gatewayv1.Listener {
	l := gatewayv1.Listener{Name: gatewayv1.SectionName(name), Protocol: protocol, Port: port}
	if len(hostname) > 0 {
		l.Hostname = new(gatewayv1.Hostname(hostname[0]))
	}
	return l
}

func setEntry(name string, protocol gatewayv1.ProtocolType, port gatewayv1.PortNumber, hostname ...string) gatewayv1.ListenerEntry {
	return gatewayv1.ListenerEntry(gwListener(name, protocol, port, hostname...))
}

func setOrigin(ns, name string) listenerOrigin {
	return listenerOrigin{ListenerSet: types.NamespacedName{Namespace: ns, Name: name}}
}

// findEffectiveListener returns the entry with the given origin and listener name.
func findEffectiveListener(t *testing.T, ls []effectiveListener, origin listenerOrigin, name string) effectiveListener {
	t.Helper()
	for _, l := range ls {
		if l.Origin == origin && l.Listener.Name == gatewayv1.SectionName(name) {
			return l
		}
	}
	require.Failf(t, "effective listener not found", "origin %v, listener %q", origin, name)
	return effectiveListener{}
}

var effectiveListenersT0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func TestBuildEffectiveListeners_Order(t *testing.T) {
	gw := gatewayWithListeners(gwListener("http", gatewayv1.HTTPProtocolType, 80))
	sets := []gatewayv1.ListenerSet{
		listenerSet("b", "x", effectiveListenersT0, setEntry("l", gatewayv1.TCPProtocolType, 9001)),
		listenerSet("a", "y", effectiveListenersT0, setEntry("l", gatewayv1.TCPProtocolType, 9002)),
		listenerSet("z", "old", effectiveListenersT0.Add(-time.Hour), setEntry("l", gatewayv1.TCPProtocolType, 9003)),
	}
	want := []listenerOrigin{{}, setOrigin("z", "old"), setOrigin("a", "y"), setOrigin("b", "x")}

	origins := func(ls []effectiveListener) []listenerOrigin {
		out := make([]listenerOrigin, 0, len(ls))
		for _, l := range ls {
			out = append(out, l.Origin)
		}
		return out
	}

	got := buildEffectiveListeners(gw, sets, nil)
	assert.Equal(t, want, origins(got))
	assert.True(t, got[0].Origin.IsGateway())
	assert.False(t, got[1].Origin.IsGateway())

	reversed := []gatewayv1.ListenerSet{sets[2], sets[1], sets[0]}
	assert.Equal(t, got, buildEffectiveListeners(gw, reversed, nil))
}

func TestBuildEffectiveListeners_GatewayListenerStatusDecides(t *testing.T) {
	gw := gatewayWithListeners(
		gwListener("https", gatewayv1.HTTPSProtocolType, 443),
		gwListener("tcp-443", gatewayv1.TCPProtocolType, 443),
		gwListener("sctp", "SCTP", 9999),
	)
	got := buildEffectiveListeners(gw, nil, nil)
	require.Len(t, got, 3)

	for _, name := range []string{"https", "tcp-443"} {
		l := findEffectiveListener(t, got, listenerOrigin{}, name)
		assert.False(t, l.Accepted, name)
		assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, l.Reason, name)
		assert.True(t, l.rendersPorts(), name)
	}
	sctp := findEffectiveListener(t, got, listenerOrigin{}, "sctp")
	assert.False(t, sctp.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonUnsupportedProtocol, sctp.Reason)
	assert.False(t, sctp.rendersPorts())
}

func TestBuildEffectiveListeners_ConflictedGatewayListenerWithUnsupportedProtocol(t *testing.T) {
	gw := gatewayWithListeners(
		gwListener("sctp", "SCTP", 9999),
		gwListener("http", gatewayv1.HTTPProtocolType, 9999),
	)
	got := buildEffectiveListeners(gw, nil, nil)

	sctp := findEffectiveListener(t, got, listenerOrigin{}, "sctp")
	assert.False(t, sctp.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, sctp.Reason)
	assert.False(t, sctp.rendersPorts())

	http := findEffectiveListener(t, got, listenerOrigin{}, "http")
	assert.False(t, http.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, http.Reason)
	assert.True(t, http.rendersPorts())
}

func TestBuildEffectiveListeners_GatewayWithoutListenerStatus(t *testing.T) {
	gw := &gwtypes.Gateway{
		Spec: gatewayv1.GatewaySpec{Listeners: []gatewayv1.Listener{
			gwListener("https", gatewayv1.HTTPSProtocolType, 443),
			gwListener("tcp-443", gatewayv1.TCPProtocolType, 443),
		}},
	}
	require.Empty(t, gw.Status.Listeners)

	var got []effectiveListener
	require.NotPanics(t, func() { got = buildEffectiveListeners(gw, nil, nil) })
	require.Len(t, got, 2)
	for _, l := range got {
		assert.True(t, l.Accepted, l.Listener.Name)
		assert.Empty(t, l.Reason, l.Listener.Name)
	}
}

func TestBuildEffectiveListeners_SetConflicts(t *testing.T) {
	gw := gatewayWithListeners()
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "a", effectiveListenersT0.Add(-time.Hour), setEntry("https", gatewayv1.HTTPSProtocolType, 443, "x.example.com")),
		listenerSet("ns", "b", effectiveListenersT0, setEntry("https", gatewayv1.HTTPSProtocolType, 443, "x.example.com")),
		listenerSet("ns", "c", effectiveListenersT0,
			setEntry("tls", gatewayv1.TLSProtocolType, 9443),
			setEntry("tcp", gatewayv1.TCPProtocolType, 9443),
		),
		listenerSet("ns", "d", effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 9000)),
		listenerSet("ns", "e", effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 9000)),
	}
	got := buildEffectiveListeners(gw, sets, nil)

	a := findEffectiveListener(t, got, setOrigin("ns", "a"), "https")
	assert.True(t, a.Accepted)
	b := findEffectiveListener(t, got, setOrigin("ns", "b"), "https")
	assert.False(t, b.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonHostnameConflict, b.Reason)

	tls := findEffectiveListener(t, got, setOrigin("ns", "c"), "tls")
	assert.True(t, tls.Accepted)
	assert.True(t, tls.rendersPorts())
	tcp := findEffectiveListener(t, got, setOrigin("ns", "c"), "tcp")
	assert.False(t, tcp.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, tcp.Reason)
	assert.False(t, tcp.rendersPorts())

	d := findEffectiveListener(t, got, setOrigin("ns", "d"), "tcp")
	assert.True(t, d.Accepted)
	e := findEffectiveListener(t, got, setOrigin("ns", "e"), "tcp")
	assert.False(t, e.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonHostnameConflict, e.Reason)
}

func TestBuildEffectiveListeners_SetConflictIgnoresListenerRefusedByGateway(t *testing.T) {
	gw := gatewayWithListeners(gwListener("http", gatewayv1.HTTPProtocolType, 80, "a.example.com"))
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "s", effectiveListenersT0,
			setEntry("tcp", gatewayv1.TCPProtocolType, 80),
			setEntry("http", gatewayv1.HTTPProtocolType, 80, "b.example.com"),
		),
	}
	got := buildEffectiveListeners(gw, sets, nil)

	tcp := findEffectiveListener(t, got, setOrigin("ns", "s"), "tcp")
	assert.False(t, tcp.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, tcp.Reason)

	http := findEffectiveListener(t, got, setOrigin("ns", "s"), "http")
	assert.True(t, http.Accepted)
	assert.Empty(t, http.Reason)
}

func TestBuildEffectiveListeners_SetConflictIgnoresListenerRefusedByEarlierSet(t *testing.T) {
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "a", effectiveListenersT0, setEntry("http", gatewayv1.HTTPProtocolType, 80, "a.example.com")),
		listenerSet("ns", "b", effectiveListenersT0.Add(time.Minute),
			setEntry("tcp", gatewayv1.TCPProtocolType, 80),
			setEntry("http", gatewayv1.HTTPProtocolType, 80, "b.example.com"),
		),
	}
	got := buildEffectiveListeners(gatewayWithListeners(), sets, nil)

	tcp := findEffectiveListener(t, got, setOrigin("ns", "b"), "tcp")
	assert.False(t, tcp.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, tcp.Reason)

	http := findEffectiveListener(t, got, setOrigin("ns", "b"), "http")
	assert.True(t, http.Accepted)
	assert.Empty(t, http.Reason)
}

func TestBuildEffectiveListeners_SetConflictWithPortUnavailable(t *testing.T) {
	gw := gatewayWithListeners(gwListener("tcp", gatewayv1.TCPProtocolType, 16464))
	set := listenerSet("ns", "s", effectiveListenersT0,
		setEntry("tcp", gatewayv1.TCPProtocolType, 80),
		setEntry("tls", gatewayv1.TLSProtocolType, 80),
	)
	got := buildEffectiveListeners(gw, []gatewayv1.ListenerSet{set}, nil)

	tcp := findEffectiveListener(t, got, setOrigin("ns", "s"), "tcp")
	assert.False(t, tcp.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonPortUnavailable, tcp.Reason)

	tls := findEffectiveListener(t, got, setOrigin("ns", "s"), "tls")
	assert.False(t, tls.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, tls.Reason)

	var entries []effectiveListener
	for _, e := range got {
		if e.Origin == setOrigin("ns", "s") {
			entries = append(entries, e)
		}
	}
	status := buildListenerSetStatus(set, entries, listenerProgrammedSignal{
		Status: metav1.ConditionTrue,
		Reason: gatewayv1.ListenerReasonProgrammed,
	})
	for i, want := range []struct {
		name       gatewayv1.SectionName
		conflicted metav1.ConditionStatus
		reason     gatewayv1.ListenerConditionReason
	}{
		{name: "tcp", conflicted: metav1.ConditionFalse, reason: gatewayv1.ListenerReasonNoConflicts},
		{name: "tls", conflicted: metav1.ConditionTrue, reason: gatewayv1.ListenerReasonProtocolConflict},
	} {
		cond := apimeta.FindStatusCondition(status.Listeners[i].Conditions, string(gatewayv1.ListenerConditionConflicted))
		require.NotNil(t, cond)
		assert.Equal(t, want.name, status.Listeners[i].Name)
		assert.Equal(t, want.conflicted, cond.Status)
		assert.Equal(t, string(want.reason), cond.Reason)
	}
}

func TestBuildEffectiveListeners_SetListenerWithUnsupportedProtocol(t *testing.T) {
	gw := gatewayWithListeners()
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "s", effectiveListenersT0, setEntry("sctp", "SCTP", 9999)),
	}
	got := buildEffectiveListeners(gw, sets, nil)
	l := findEffectiveListener(t, got, setOrigin("ns", "s"), "sctp")
	assert.False(t, l.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonUnsupportedProtocol, l.Reason)
	assert.False(t, l.rendersPorts())
}

func TestBuildEffectiveListeners_UnsupportedProtocolGatewayListenerDoesNotBlockSets(t *testing.T) {
	gw := gatewayWithListeners(gwListener("sctp", "SCTP", 9999))
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "s", effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 9999)),
	}
	got := buildEffectiveListeners(gw, sets, nil)

	g := findEffectiveListener(t, got, listenerOrigin{}, "sctp")
	assert.False(t, g.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonUnsupportedProtocol, g.Reason)
	assert.False(t, g.rendersPorts())

	s := findEffectiveListener(t, got, setOrigin("ns", "s"), "tcp")
	assert.True(t, s.Accepted)
	assert.True(t, s.rendersPorts())
}

func TestBuildEffectiveListeners_ConflictedGatewayListenerBlocksSets(t *testing.T) {
	gw := gatewayWithListeners(
		gwListener("https", gatewayv1.HTTPSProtocolType, 443, "x.example.com"),
		gwListener("tcp-443", gatewayv1.TCPProtocolType, 443),
	)
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "s", effectiveListenersT0, setEntry("https", gatewayv1.HTTPSProtocolType, 443, "x.example.com")),
	}
	got := buildEffectiveListeners(gw, sets, nil)

	for _, name := range []string{"https", "tcp-443"} {
		l := findEffectiveListener(t, got, listenerOrigin{}, name)
		assert.False(t, l.Accepted, name)
		assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, l.Reason, name)
		// A Gateway listener refused only by conflicts keeps its port, so it blocks the sets on it.
		assert.True(t, l.rendersPorts(), name)
	}
	s := findEffectiveListener(t, got, setOrigin("ns", "s"), "https")
	assert.False(t, s.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonHostnameConflict, s.Reason)
	assert.False(t, s.rendersPorts())
}

func TestBuildEffectiveListeners_KongPortReservation(t *testing.T) {
	gwTCP80 := func() *gwtypes.Gateway {
		return gatewayWithListeners(gwListener("tcp-80", gatewayv1.TCPProtocolType, 80))
	}
	setTCP16464 := func() []gatewayv1.ListenerSet {
		return []gatewayv1.ListenerSet{
			listenerSet("ns", "s", effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 16464)),
		}
	}

	t.Run("(a) the Gateway listener holds the Kong port in use", func(t *testing.T) {
		got := buildEffectiveListeners(gwTCP80(), setTCP16464(), map[int]int{80: 16464})

		s := findEffectiveListener(t, got, setOrigin("ns", "s"), "tcp")
		assert.False(t, s.Accepted)
		assert.Equal(t, gatewayv1.ListenerReasonPortUnavailable, s.Reason)
		assert.Equal(t,
			"Port 16464 maps to Kong port 16464, which the listener on port 80 already uses. Ports 16385-17411 are reserved for listener ports below 1024 and for ports 8000, 8100, 8443 and 8444: choose another port.",
			s.Message,
		)
		assert.False(t, s.rendersPorts())

		g := findEffectiveListener(t, got, listenerOrigin{}, "tcp-80")
		assert.True(t, g.Accepted)
		assert.Empty(t, g.Message)
	})

	t.Run("(b) the set listener holds the Kong port in use", func(t *testing.T) {
		got := buildEffectiveListeners(gwTCP80(), setTCP16464(), map[int]int{16464: 16464})

		g := findEffectiveListener(t, got, listenerOrigin{}, "tcp-80")
		assert.False(t, g.Accepted)
		assert.Equal(t, gatewayv1.ListenerReasonPortUnavailable, g.Reason)
		assert.Contains(t, g.Message, "Port 80 maps to Kong port 16464, which the listener on port 16464")
		assert.False(t, g.rendersPorts())

		s := findEffectiveListener(t, got, setOrigin("ns", "s"), "tcp")
		assert.True(t, s.Accepted)
	})

	t.Run("(c) without ports in use the first listener in order holds the Kong port", func(t *testing.T) {
		got := buildEffectiveListeners(gwTCP80(), setTCP16464(), nil)

		g := findEffectiveListener(t, got, listenerOrigin{}, "tcp-80")
		assert.True(t, g.Accepted)
		s := findEffectiveListener(t, got, setOrigin("ns", "s"), "tcp")
		assert.False(t, s.Accepted)
		assert.Equal(t, gatewayv1.ListenerReasonPortUnavailable, s.Reason)
	})

	t.Run("(d) a single contender is accepted", func(t *testing.T) {
		got := buildEffectiveListeners(gatewayWithListeners(), setTCP16464(), map[int]int{80: 16464})

		s := findEffectiveListener(t, got, setOrigin("ns", "s"), "tcp")
		assert.True(t, s.Accepted)
	})

	t.Run("(e) a Kong port from the old allocator does not matter", func(t *testing.T) {
		got := buildEffectiveListeners(gwTCP80(), nil, map[int]int{80: 16384})

		g := findEffectiveListener(t, got, listenerOrigin{}, "tcp-80")
		assert.True(t, g.Accepted)
		assert.Equal(t, 16464, g.kongPort())
	})
}

func TestBuildEffectiveListeners_ConflictedGatewayListenersContendForKongPorts(t *testing.T) {
	gw := gatewayWithListeners(
		gwListener("tls", gatewayv1.TLSProtocolType, 80),
		gwListener("tcp", gatewayv1.TCPProtocolType, 80),
	)
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "s", effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 16464)),
	}
	got := buildEffectiveListeners(gw, sets, nil)

	for _, name := range []string{"tls", "tcp"} {
		l := findEffectiveListener(t, got, listenerOrigin{}, name)
		assert.False(t, l.Accepted, name)
		assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, l.Reason, name)
		assert.True(t, l.rendersPorts(), name)
	}
	s := findEffectiveListener(t, got, setOrigin("ns", "s"), "tcp")
	assert.False(t, s.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonPortUnavailable, s.Reason)

	opts := newProxyOnlyDataPlaneOptions()
	require.NoError(t, setDataPlaneOptionsForListeners(opts, got, nil, ipfamily.IPv4))
	portMaps, ok := proxyEnv(t, opts, "KONG_PORT_MAPS")
	require.True(t, ok)
	assert.NotContains(t, portMapKeys(portMaps), "16464", portMaps)
	// TCP and TLS share one socket type: the first entry (TLS) gives the only listen.
	streamListen, ok := proxyEnv(t, opts, "KONG_STREAM_LISTEN")
	require.True(t, ok)
	assert.Equal(t, "0.0.0.0:16464 ssl reuseport", streamListen)
}

func TestBuildEffectiveListeners_OnlyWinningStreamMappingsReserveKongPorts(t *testing.T) {
	gw := gatewayWithListeners(
		gwListener("http", gatewayv1.HTTPProtocolType, 80),
		gwListener("tcp", gatewayv1.TCPProtocolType, 80),
	)
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "s", effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 16464)),
	}
	got := buildEffectiveListeners(gw, sets, nil)

	for _, name := range []string{"http", "tcp"} {
		l := findEffectiveListener(t, got, listenerOrigin{}, name)
		assert.False(t, l.Accepted, name)
		assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, l.Reason, name)
		assert.True(t, l.rendersPorts(), name)
	}
	s := findEffectiveListener(t, got, setOrigin("ns", "s"), "tcp")
	assert.True(t, s.Accepted)
	assert.Empty(t, s.Reason)

	opts := newProxyOnlyDataPlaneOptions()
	require.NoError(t, setDataPlaneOptionsForListeners(opts, got, nil, ipfamily.IPv4))
	portMaps, _ := proxyEnv(t, opts, "KONG_PORT_MAPS")
	assert.Equal(t, "80:8000,16464:16464", portMaps)
}

func TestBuildEffectiveListeners_SetListenerOnConflictedGatewayPortIsRefused(t *testing.T) {
	gw := gatewayWithListeners(
		gwListener("http", gatewayv1.HTTPProtocolType, 80),
		gwListener("tcp", gatewayv1.TCPProtocolType, 80),
	)
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "s", effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 80)),
	}
	got := buildEffectiveListeners(gw, sets, nil)

	// The refused Gateway listeners keep port 80, so the set listener cannot render it.
	s := findEffectiveListener(t, got, setOrigin("ns", "s"), "tcp")
	assert.False(t, s.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonProtocolConflict, s.Reason)
	assert.False(t, s.rendersPorts())

	opts := newProxyOnlyDataPlaneOptions()
	require.NoError(t, setDataPlaneOptionsForListeners(opts, got, nil, ipfamily.IPv4))
	portMaps, _ := proxyEnv(t, opts, "KONG_PORT_MAPS")
	assert.Equal(t, "80:8000", portMaps)
	_, ok := proxyEnv(t, opts, "KONG_STREAM_LISTEN")
	assert.False(t, ok)
}

func TestBuildEffectiveListeners_PortUnavailableDoesNotBlockLaterSets(t *testing.T) {
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "a", effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 389)),
		listenerSet("ns", "b", effectiveListenersT0.Add(time.Minute), setEntry("tcp", gatewayv1.TCPProtocolType, 16773)),
		listenerSet("ns", "c", effectiveListenersT0.Add(2*time.Minute), setEntry("http", gatewayv1.HTTPProtocolType, 16773)),
	}
	got := buildEffectiveListeners(gatewayWithListeners(), sets, nil)

	a := findEffectiveListener(t, got, setOrigin("ns", "a"), "tcp")
	assert.True(t, a.Accepted)
	b := findEffectiveListener(t, got, setOrigin("ns", "b"), "tcp")
	assert.False(t, b.Accepted)
	assert.Equal(t, gatewayv1.ListenerReasonPortUnavailable, b.Reason)
	c := findEffectiveListener(t, got, setOrigin("ns", "c"), "http")
	assert.True(t, c.Accepted)
	assert.Empty(t, c.Reason)

	opts := newProxyOnlyDataPlaneOptions()
	require.NoError(t, setDataPlaneOptionsForListeners(opts, got, nil, ipfamily.IPv4))
	portMaps, _ := proxyEnv(t, opts, "KONG_PORT_MAPS")
	assert.Equal(t, "16773:8000,389:16773", portMaps)
}

func TestEffectiveListenerKongPort(t *testing.T) {
	for _, tc := range []struct {
		protocol gatewayv1.ProtocolType
		port     gatewayv1.PortNumber
		want     int
	}{
		{gatewayv1.HTTPProtocolType, 80, 8000},
		{gatewayv1.HTTPSProtocolType, 443, 8443},
		{gatewayv1.TCPProtocolType, 80, 16464},
		{gatewayv1.TLSProtocolType, 8443, 17410},
		{gatewayv1.UDPProtocolType, 9000, 9000},
	} {
		l := effectiveListener{Listener: gwListener("l", tc.protocol, tc.port)}
		assert.Equal(t, tc.want, l.kongPort(), "%s %d", tc.protocol, tc.port)
	}
}

func TestPortUnavailableGatewayListeners(t *testing.T) {
	gw := gatewayWithListeners(gwListener("tcp-80", gatewayv1.TCPProtocolType, 80))
	sets := []gatewayv1.ListenerSet{
		listenerSet("ns", "s", effectiveListenersT0, setEntry("tcp", gatewayv1.TCPProtocolType, 16464)),
	}

	t.Run("a refused Gateway listener is reported", func(t *testing.T) {
		ls := buildEffectiveListeners(gw, sets, map[int]int{16464: 16464})
		g := findEffectiveListener(t, ls, listenerOrigin{}, "tcp-80")
		require.NotEmpty(t, g.Message)
		assert.Equal(t, map[gatewayv1.SectionName]string{"tcp-80": g.Message}, portUnavailableGatewayListeners(ls))
	})

	t.Run("set entries are never included", func(t *testing.T) {
		ls := buildEffectiveListeners(gw, sets, map[int]int{80: 16464})
		s := findEffectiveListener(t, ls, setOrigin("ns", "s"), "tcp")
		require.Equal(t, gatewayv1.ListenerReasonPortUnavailable, s.Reason)
		assert.Empty(t, portUnavailableGatewayListeners(ls))
	})
}
