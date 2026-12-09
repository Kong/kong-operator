package onprem

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/internal/utils/policychain"
)

// listenerOn is a listener named name, on the addresses and ports, as YAML
// flow sequences.
func (f uniqueFixture) listenerOn(name, addresses, ports string, minutes int) *configurationv1alpha1.EventGatewayListener {
	return fromYAML[configurationv1alpha1.EventGatewayListener](f.t, f.at(minutes), `
metadata: {name: `+name+`}
spec:
  parentRef: {group: eventgateway.konghq.com, kind: OnPremEventGateway, name: gateway}
  apiSpec: {name: `+name+`, addresses: `+addresses+`, ports: `+ports+`}
`)
}

// forwardBy is a policy of the listener forwarding to vc, by port mapping or
// by SNI.
func (f uniqueFixture) forwardBy(name, listener string, sni bool, minutes int) *configurationv1alpha1.EventGatewayListenerPolicy {
	config := "{type: portMapping, portMapping: {advertisedHost: localhost, destination: {name: vc}}}"
	if sni {
		config = "{type: sni, sni: {advertisedPort: 19092, sniSuffix: .example.com, brokerHostFormat: {type: shared_suffix}}}"
	}
	return fromYAML[configurationv1alpha1.EventGatewayListenerPolicy](f.t, f.at(minutes), `
metadata: {name: `+name+`}
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: `+listener+`}}
  apiSpec:
    type: forwardToVirtualCluster
    forwardToVirtualCluster:
      name: `+name+`
      config: `+config+`
`)
}

// sentTogether returns the listeners of the configurations sent as one, those
// with the same id merged with their policies: what gw-admin has when two that
// clash were both sent.
func sentTogether(sets ...*gwadminapi.GatewayEntitySet) *gwadminapi.GatewayEntitySet {
	out := sets[0]
	for _, set := range sets[1:] {
		for _, l := range set.Listeners {
			i := slices.IndexFunc(out.Listeners, func(o gwadminapi.EventGatewayListenerOnPrem) bool { return o.Id == l.Id })
			if i < 0 {
				out.Listeners = append(out.Listeners, l)
				continue
			}
			out.Listeners[i].Policies = append(out.Listeners[i].Policies, l.Policies...)
		}
	}
	return out
}

// TestListenerPortRange checks a listener with a range of ports that starts
// after it ends is never sent: keg refuses the whole configuration on it.
func TestListenerPortRange(t *testing.T) {
	f := newUniqueFixture(t)
	cfg := f.build(nil, f.listenerOn("a", `["0.0.0.0"]`, `["19095-19092"]`, 1))
	assert.Equal(t, map[string]string{"EventGatewayListener a": `port range "19095-19092" starts after it ends`}, excludedMessages(cfg))
	assert.Equal(t, map[string]bool{"EventGatewayListener a": true}, excludedBlocking(cfg))
	assert.Empty(t, cfg.entities.Listeners)
}

// TestListenerPortLeadingZero checks a listener stored before the CRD refused
// ports with leading zeros is sent: keg reads "09092" as 9092, and so does the
// check of its clashes.
func TestListenerPortLeadingZero(t *testing.T) {
	f := newUniqueFixture(t)

	t.Run("never sent", func(t *testing.T) {
		cfg := f.build(nil, f.listenerOn("a", `["0.0.0.0"]`, `["09092", "09093-09095"]`, 1))
		assert.Empty(t, excludedMessages(cfg))
		require.NoError(t, cfg.blocked())
		require.Len(t, cfg.entities.Listeners, 1)
	})

	t.Run("sent, it keeps its port", func(t *testing.T) {
		older := f.listenerOn("b", `["0.0.0.0"]`, `[9092]`, 1)
		a := f.listenerOn("a", `["0.0.0.0"]`, `["09092"]`, 2)
		cfg := f.build(f.sent(a), older, a)
		assert.Equal(t, map[string]string{
			"EventGatewayListener b": `its port "9092 on every address" is already the one of EventGatewayListener ` + ns + "/a",
		}, excludedMessages(cfg))
		assert.Equal(t, map[string]bool{"EventGatewayListener b": false}, excludedBlocking(cfg))
		require.NoError(t, cfg.blocked())
		require.Len(t, cfg.entities.Listeners, 1)
	})
}

// TestListenerPortClashes checks two listeners of a gateway on a port, on
// overlapping addresses, as unique values: keg serves only the first.
func TestListenerPortClashes(t *testing.T) {
	f := newUniqueFixture(t)
	clash := func(value, owner string) string {
		return `its port "` + value + `" is already the one of EventGatewayListener ` + ns + "/" + owner
	}
	tests := []struct {
		name      string
		listeners []client.Object
		// excluded are the listeners left out, with why.
		excluded map[string]string
	}{
		{
			name:      "both on every address",
			listeners: []client.Object{f.listenerOn("a", `["0.0.0.0"]`, `[19092]`, 1), f.listenerOn("b", `["::"]`, `["19092"]`, 2)},
			excluded:  map[string]string{"EventGatewayListener b": clash("19092 on every address", "a")},
		},
		{
			name:      "every address and one address",
			listeners: []client.Object{f.listenerOn("a", `["127.0.0.1"]`, `[19092]`, 1), f.listenerOn("b", `["0.0.0.0"]`, `["19090-19095"]`, 2)},
			excluded:  map[string]string{"EventGatewayListener b": clash("19092 on 127.0.0.1", "a")},
		},
		{
			name:      "overlapping ranges on one address",
			listeners: []client.Object{f.listenerOn("a", `["10.0.0.1", "10.0.0.2"]`, `["19092-19095"]`, 1), f.listenerOn("b", `["10.0.0.2"]`, `["19094-19099"]`, 2)},
			excluded:  map[string]string{"EventGatewayListener b": clash("19094 on 10.0.0.2", "a")},
		},
		{
			name:      "localhost and the IPv4 loopback address",
			listeners: []client.Object{f.listenerOn("a", `["127.0.0.1"]`, `[19092]`, 1), f.listenerOn("b", `["localhost"]`, `[19092]`, 2)},
			excluded:  map[string]string{"EventGatewayListener b": clash("19092 on 127.0.0.1", "a")},
		},
		{
			name:      "one port on two addresses",
			listeners: []client.Object{f.listenerOn("a", `["10.0.0.1"]`, `[19092]`, 1), f.listenerOn("b", `["10.0.0.2"]`, `[19092]`, 2)},
		},
		{
			name:      "two ports on every address",
			listeners: []client.Object{f.listenerOn("a", `["0.0.0.0"]`, `[19092]`, 1), f.listenerOn("b", `["0.0.0.0"]`, `["19093-19099"]`, 2)},
		},
		{
			// b is out, and claims nothing: c, clashing only with b, is in.
			name: "one left out doesn't keep another out",
			listeners: []client.Object{
				f.listenerOn("a", `["0.0.0.0"]`, `[19092]`, 1),
				f.listenerOn("b", `["10.0.0.1"]`, `["19092-19093"]`, 2),
				f.listenerOn("c", `["10.0.0.1"]`, `[19093]`, 3),
			},
			excluded: map[string]string{"EventGatewayListener b": clash("19092 on 10.0.0.1", "a")},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := f.build(nil, tc.listeners...)
			excluded := tc.excluded
			if excluded == nil {
				excluded = map[string]string{}
			}
			assert.Equal(t, excluded, excludedMessages(cfg))
			for name, blocking := range excludedBlocking(cfg) {
				assert.False(t, blocking, "%s, never sent, is only left out", name)
			}
			require.NoError(t, cfg.blocked())
			assert.Len(t, cfg.entities.Listeners, len(tc.listeners)-len(tc.excluded))
		})
	}

	t.Run("the listener sent with the port keeps it, the older one, never sent, is only left out", func(t *testing.T) {
		a := f.listenerOn("a", `["0.0.0.0"]`, `[19092]`, 1)
		b := f.listenerOn("b", `["0.0.0.0"]`, `[19092]`, 2)
		cfg := f.build(f.sent(b), a, b)
		assert.Equal(t, map[string]string{"EventGatewayListener a": clash("19092 on every address", "b")}, excludedMessages(cfg))
		assert.Equal(t, map[string]bool{"EventGatewayListener a": false}, excludedBlocking(cfg))
		require.NoError(t, cfg.blocked())
	})

	t.Run("listeners both sent on one port are both kept, a new one is only left out", func(t *testing.T) {
		a := f.listenerOn("a", `["0.0.0.0"]`, `[19092]`, 1)
		b := f.listenerOn("b", `["0.0.0.0"]`, `[19092]`, 2)
		c := f.listenerOn("c", `["0.0.0.0"]`, `[19092]`, 3)
		cfg := f.build(sentTogether(f.sent(a), f.sent(b)), a, b, c)
		// c clashes with both: the message names either.
		messages := excludedMessages(cfg)
		require.Len(t, messages, 1)
		assert.Contains(t, []string{clash("19092 on every address", "a"), clash("19092 on every address", "b")}, messages["EventGatewayListener c"])
		assert.Equal(t, map[string]bool{"EventGatewayListener c": false}, excludedBlocking(cfg))
		require.NoError(t, cfg.blocked())
		assert.Len(t, cfg.entities.Listeners, 2)
	})

	t.Run("a listener sent moved onto the port of another one sent stops the push", func(t *testing.T) {
		a := f.listenerOn("a", `["0.0.0.0"]`, `[19092]`, 1)
		b := f.listenerOn("b", `["0.0.0.0"]`, `[19093]`, 2)
		sent := f.sent(a, b)
		// a, older, moves onto the port b runs with: left out, it would be
		// dropped from keg.
		moved := a.DeepCopy()
		moved.Spec.APISpec.Ports = b.Spec.APISpec.Ports
		cfg := f.build(sent, moved, b)
		assert.Equal(t, map[string]string{"EventGatewayListener a": clash("19093 on every address", "b")}, excludedMessages(cfg))
		assert.Equal(t, map[string]bool{"EventGatewayListener a": true}, excludedBlocking(cfg))
	})

	// The listener sent keeps the port when where the clash is moves: b,
	// older and never sent, is only left out.
	for _, move := range []struct {
		name                       string
		addresses, ports, newPorts string
		at                         string
	}{
		{name: "it takes every address", addresses: `["0.0.0.0"]`, ports: `[19092]`, newPorts: `[19092]`, at: "19092 on every address"},
		{name: "it takes a lower port b has", addresses: `["10.0.0.1"]`, ports: `[19093]`, newPorts: `[19092, 19093]`, at: "19092 on 10.0.0.1"},
	} {
		t.Run("a listener sent keeps the port when "+move.name, func(t *testing.T) {
			b := f.listenerOn("b", `["0.0.0.0"]`, `["19092-19093"]`, 1)
			a := f.listenerOn("a", `["10.0.0.1"]`, move.ports, 2)
			sent := f.sent(a)
			moved := f.listenerOn("a", move.addresses, move.newPorts, 2)
			moved.UID = a.UID
			cfg := f.build(sent, b, moved)
			assert.Equal(t, map[string]string{"EventGatewayListener b": clash(move.at, "a")}, excludedMessages(cfg))
			assert.Equal(t, map[string]bool{"EventGatewayListener b": false}, excludedBlocking(cfg))
			require.NoError(t, cfg.blocked())
		})
	}

	t.Run("when what was sent isn't known, the newer stops the push", func(t *testing.T) {
		f := f
		f.gateway = f.gateway.DeepCopy()
		f.gateway.Status.ConfigRevision = 3
		cfg := f.build(nil, f.listenerOn("a", `["0.0.0.0"]`, `[19092]`, 1), f.listenerOn("b", `["0.0.0.0"]`, `[19092]`, 2))
		assert.Equal(t, map[string]bool{"EventGatewayListener b": true}, excludedBlocking(cfg))
		assert.Equal(t, eventgatewayv1alpha1.OnPremEventGatewayInvalidEntitiesReason, failureReason(cfg.blocked()))
	})
}

// TestListenerPortMapping checks a listener has one policy forwarding by port
// mapping, as a unique value: keg ignores another one.
func TestListenerPortMapping(t *testing.T) {
	f := newUniqueFixture(t)
	message := func(listener, owner string) string {
		return `its port mapping forwarding on the EventGatewayListener "` + ns + "/" + listener + `" is already the one of EventGatewayListenerPolicy ` + ns + "/" + owner
	}
	l1 := f.listenerOn("l1", `["0.0.0.0"]`, `[19092]`, 0)
	l2 := f.listenerOn("l2", `["0.0.0.0"]`, `[19093]`, 0)

	t.Run("never sent, the newer is only left out", func(t *testing.T) {
		cfg := f.build(nil, l1, f.forwardBy("a", "l1", false, 1), f.forwardBy("b", "l1", false, 2))
		assert.Equal(t, map[string]string{"EventGatewayListenerPolicy b": message("l1", "a")}, excludedMessages(cfg))
		assert.Equal(t, map[string]bool{"EventGatewayListenerPolicy b": false}, excludedBlocking(cfg))
		require.NoError(t, cfg.blocked())
	})

	// keg runs the first one, even disabled.
	t.Run("never sent, the newer is only left out, the older disabled", func(t *testing.T) {
		a := f.forwardBy("a", "l1", false, 1)
		a.Spec.APISpec.ForwardToVirtualClust.Enabled = "Disabled"
		cfg := f.build(nil, l1, a, f.forwardBy("b", "l1", false, 2))
		assert.Equal(t, map[string]string{"EventGatewayListenerPolicy b": message("l1", "a")}, excludedMessages(cfg))
		require.NoError(t, cfg.blocked())
	})

	t.Run("never sent, the newer disabled is only left out", func(t *testing.T) {
		b := f.forwardBy("b", "l1", false, 2)
		b.Spec.APISpec.ForwardToVirtualClust.Enabled = "Disabled"
		cfg := f.build(nil, l1, f.forwardBy("a", "l1", false, 1), b)
		assert.Equal(t, map[string]string{"EventGatewayListenerPolicy b": message("l1", "a")}, excludedMessages(cfg))
		require.NoError(t, cfg.blocked())
	})

	t.Run("the policy sent keeps it", func(t *testing.T) {
		a, b := f.forwardBy("a", "l1", false, 1), f.forwardBy("b", "l1", false, 2)
		cfg := f.build(f.sent(l1, b), l1, a, b)
		assert.Equal(t, map[string]string{"EventGatewayListenerPolicy a": message("l1", "b")}, excludedMessages(cfg))
		require.NoError(t, cfg.blocked())
	})

	t.Run("policies both sent are both kept, a new one is only left out", func(t *testing.T) {
		a, b, c := f.forwardBy("a", "l1", false, 1), f.forwardBy("b", "l1", false, 2), f.forwardBy("c", "l1", false, 3)
		cfg := f.build(sentTogether(f.sent(l1, a), f.sent(l1, b)), l1, a, b, c)
		assert.Equal(t, map[string]string{"EventGatewayListenerPolicy c": message("l1", "a")}, excludedMessages(cfg))
		assert.Equal(t, map[string]bool{"EventGatewayListenerPolicy c": false}, excludedBlocking(cfg))
		require.NoError(t, cfg.blocked())
		require.Len(t, cfg.entities.Listeners, 1)
		assert.Len(t, cfg.entities.Listeners[0].Policies, 2)
	})

	t.Run("a policy sent moved onto the listener of another one sent stops the push", func(t *testing.T) {
		// a, older, forwards on l1, and b on l2; a moves to l2: b keeps the
		// port mapping it runs with, and a, left out, would be dropped.
		a, b := f.forwardBy("a", "l1", false, 1), f.forwardBy("b", "l2", false, 2)
		sent := f.sent(l1, l2, a, b)
		moved := a.DeepCopy()
		moved.Spec.EventGatewayListenerRef.NamespacedRef.Name = "l2"
		cfg := f.build(sent, l1, l2, moved, b)
		assert.Equal(t, map[string]string{"EventGatewayListenerPolicy a": message("l2", "b")}, excludedMessages(cfg))
		assert.Equal(t, map[string]bool{"EventGatewayListenerPolicy a": true}, excludedBlocking(cfg))
	})

	t.Run("one on each listener, and SNI next to it", func(t *testing.T) {
		cfg := f.build(nil, l1, l2,
			f.forwardBy("a", "l1", false, 1), f.forwardBy("b", "l2", false, 2), f.forwardBy("c", "l1", true, 3))
		assert.Empty(t, excludedMessages(cfg))
		require.NoError(t, cfg.blocked())
	})
}

// TestListenerClashChainLeftOut checks the policy chain of a listener never
// sent, left out as its port is another one's, is only left out with it: it
// never applied, so it doesn't stop the push.
func TestListenerClashChainLeftOut(t *testing.T) {
	f := newUniqueFixture(t)
	chain := fromYAML[configurationv1alpha1.EventGatewayListenerPolicyChain](t, f.at(3), `
metadata: {name: chain}
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: b}}
  apiSpec:
    policies:
    - {name: p}
`)
	// b, which the chain claims.
	b := func() *configurationv1alpha1.EventGatewayListener {
		l := f.listenerOn("b", `["0.0.0.0"]`, `[19092]`, 2)
		l.Annotations = map[string]string{policychain.ListenerOwnerAnnotation: policychain.ClaimValue(chain)}
		return l
	}
	a := f.listenerOn("a", `["0.0.0.0"]`, `[19092]`, 1)
	leftOut := "its EventGatewayListener " + ns + "/b isn't in the configuration"

	cfg := f.build(nil, a, b(), f.forwardBy("p", "b", true, 3), chain)
	require.NoError(t, cfg.blockedPush())
	assert.Equal(t, map[string]string{
		"EventGatewayListener b":                `its port "19092 on every address" is already the one of EventGatewayListener ` + ns + "/a",
		"EventGatewayListenerPolicy p":          leftOut,
		"EventGatewayListenerPolicyChain chain": leftOut,
	}, excludedMessages(cfg))

}

// TestListenerPortMappingChain checks a policy never sent, left out as its
// listener already has one forwarding by port mapping, is only left out from
// the policy chain of its listener too, listed there or not: the chain is
// applied without it, and doesn't stop the push.
func TestListenerPortMappingChain(t *testing.T) {
	f := newUniqueFixture(t)
	for _, tc := range []struct {
		name     string
		policies string
	}{
		{name: "listed", policies: "[{name: a}, {name: c}, {name: b}]"},
		{name: "not listed", policies: "[{name: a}, {name: c}]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chain := fromYAML[configurationv1alpha1.EventGatewayListenerPolicyChain](t, f.at(4), `
metadata: {name: chain}
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: l}}
  apiSpec: {policies: `+tc.policies+`}
`)
			l := f.listenerOn("l", `["0.0.0.0"]`, `[19092]`, 0)
			l.Annotations = map[string]string{policychain.ListenerOwnerAnnotation: policychain.ClaimValue(chain)}
			a, b, c := f.forwardBy("a", "l", false, 1), f.forwardBy("b", "l", false, 2), f.forwardBy("c", "l", true, 3)
			cfg := f.build(nil, l, a, b, c, chain)
			require.NoError(t, cfg.blockedPush())
			assert.Empty(t, cfg.invalidChains)
			assert.Equal(t, map[string]string{
				"EventGatewayListenerPolicy b": `its port mapping forwarding on the EventGatewayListener "` + ns + `/l" is already the one of EventGatewayListenerPolicy ` + ns + "/a",
			}, excludedMessages(cfg))
			require.Len(t, cfg.entities.Listeners, 1)
			var ids []string
			for _, p := range cfg.entities.Listeners[0].Policies {
				ids = append(ids, p.Id.String())
			}
			assert.Equal(t, []string{string(a.UID), string(c.UID)}, ids)
		})
	}
}
