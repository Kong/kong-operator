package gateway

import (
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	kcfgconsts "github.com/kong/kong-operator/v2/api/common/consts"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/pkg/consts"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// listenerOrigin is the object that defines a listener. The zero value is the Gateway.
type listenerOrigin struct {
	// ListenerSet is the ListenerSet that defines the listener. It is empty for a
	// listener of the Gateway.
	ListenerSet types.NamespacedName
}

// IsGateway returns true when the listener is defined by the Gateway itself.
func (o listenerOrigin) IsGateway() bool {
	return o.ListenerSet == types.NamespacedName{}
}

type listenerSetListenerKey struct {
	set   types.NamespacedName
	index int
}

type listenerRefsResolution struct {
	supportedKinds          []gatewayv1.RouteGroupKind
	resolvedRefs            metav1.Condition
	certificateRefsResolved bool
}

// effectiveListener is an entry of the effective listener list: the listeners of the
// Gateway followed by the listeners of its attached ListenerSets in precedence order.
type effectiveListener struct {
	// Origin is the object that defines the listener.
	Origin listenerOrigin
	// Listener is the listener. A ListenerSet entry is converted to a Gateway listener.
	Listener gatewayv1.Listener
	// Accepted is true when the listener is accepted and contributes ports.
	Accepted bool
	// Reason is the reason why the listener is not accepted. It is empty when Accepted is true.
	Reason gatewayv1.ListenerConditionReason
	// Message explains the reason. It is set for PortUnavailable.
	Message string
	// refs holds the resolved ListenerSet listener references, reused by the status plan.
	refs *listenerRefsResolution
}

// kongPort returns the port that Kong listens on for the listener: 8000 for HTTP,
// 8443 for HTTPS, and the port from kongStreamPort for any other protocol.
func (l effectiveListener) kongPort() int {
	switch l.Listener.Protocol {
	case gatewayv1.HTTPProtocolType:
		return consts.DataPlaneProxyPort
	case gatewayv1.HTTPSProtocolType:
		return consts.DataPlaneProxySSLPort
	default:
		return kongStreamPort(int(l.Listener.Port))
	}
}

// rendersPorts reports whether the listener contributes DataPlane ports: unsupported
// protocols never do, a Gateway listener does unless the Kong port reservation refused
// it, and a set listener only when accepted.
func (l effectiveListener) rendersPorts() bool {
	switch l.Listener.Protocol {
	case gatewayv1.HTTPProtocolType, gatewayv1.HTTPSProtocolType,
		gatewayv1.TLSProtocolType, gatewayv1.TCPProtocolType, gatewayv1.UDPProtocolType:
	default:
		return false
	}
	return l.Accepted || (l.Origin.IsGateway() && l.Reason != gatewayv1.ListenerReasonPortUnavailable)
}

// buildEffectiveListeners returns the effective listener list of the Gateway: its own
// listeners in spec order, followed by the listeners of the given ListenerSets in
// precedence order (see gatewayapipkg.SortListenerSetsByPrecedence). It decides for each
// entry whether it is accepted:
//   - a Gateway listener is accepted when its protocol is supported and its Conflicted
//     condition in gw.Status.Listeners is not True. A listener without a status entry is
//     treated as not conflicted;
//   - a ListenerSet listener is initially accepted when its protocol is supported and
//     its references are resolved;
//   - stream listeners that win their listener-port mapping contend for the same
//     Kong port, and listeners on non-holder ports are refused with PortUnavailable
//     (see reserveKongPorts);
//   - ListenerSet listeners that conflict with a listener of an earlier object that
//     still renders ports are refused (see crossObjectConflictReason). A conflicted
//     Gateway listener keeps its port unless the Kong port reservation refused it, so
//     it blocks the sets that collide with it;
//   - within a set, listeners that survive cross-object arbitration conflict in spec
//     order, first winning;
//
// kongPortsInUse maps listener ports to the Kong ports that the current DataPlane uses.
// The function is pure and deterministic: the result does not depend on the order of sets.
func buildEffectiveListeners(
	gw *gwtypes.Gateway, sets []gatewayv1.ListenerSet, kongPortsInUse map[int]int,
) []effectiveListener {
	return buildEffectiveListenersWithRefs(gw, sets, kongPortsInUse, nil)
}

func buildEffectiveListenersWithRefs(
	gw *gwtypes.Gateway,
	sets []gatewayv1.ListenerSet,
	kongPortsInUse map[int]int,
	refsByListener map[listenerSetListenerKey]listenerRefsResolution,
) []effectiveListener {
	supported := supportedRoutesByProtocol()
	isSupported := func(p gatewayv1.ProtocolType) bool {
		_, ok := supported[p]
		return ok
	}

	out := make([]effectiveListener, 0, len(gw.Spec.Listeners))
	for _, l := range gw.Spec.Listeners {
		e := effectiveListener{Listener: l, Accepted: true}
		// Same precedence as the Gateway listener Accepted condition: a conflict
		// reason replaces UnsupportedProtocol.
		if !isSupported(l.Protocol) {
			e.Accepted = false
			e.Reason = gatewayv1.ListenerReasonUnsupportedProtocol
		}
		if reason, conflicted := gatewayListenerConflictedReason(gw, l.Name); conflicted {
			e.Accepted = false
			e.Reason = reason
		}
		out = append(out, e)
	}

	for _, ls := range gatewayapipkg.SortListenerSetsByPrecedence(sets) {
		setKey := types.NamespacedName{Namespace: ls.Namespace, Name: ls.Name}
		origin := listenerOrigin{ListenerSet: setKey}
		entries := make([]effectiveListener, 0, len(ls.Spec.Listeners))
		for j, entry := range ls.Spec.Listeners {
			e := effectiveListener{Origin: origin, Listener: gatewayv1.Listener(entry), Accepted: true}
			if refs, ok := refsByListener[listenerSetListenerKey{set: setKey, index: j}]; ok {
				e.refs = &refs
			}
			if !isSupported(e.Listener.Protocol) {
				e.Accepted = false
				e.Reason = gatewayv1.ListenerReasonUnsupportedProtocol
			}
			entries = append(entries, e)
		}
		// An unresolved certificateRef refuses the listener before conflicts and
		// port reservation, so it cannot block other listeners.
		for i := range entries {
			if !entries[i].Accepted || entries[i].refs == nil || entries[i].refs.certificateRefsResolved {
				continue
			}
			entries[i].Accepted = false
			entries[i].Reason = gatewayv1.ListenerConditionReason(entries[i].refs.resolvedRefs.Reason)
			entries[i].Message = entries[i].refs.resolvedRefs.Message
		}
		out = append(out, entries...)
	}

	// Reserve first so refused listeners cannot block later objects. A cross-object
	// conflict already has an earlier listener that renders ports on the same port,
	// so it cannot change the holder chosen by the reservation. A conflicted Gateway
	// listener still renders them unless the reservation refused its port, so it
	// blocks the sets that collide with it.
	reserveKongPorts(out, kongPortsInUse)

	// Resolve conflicts in precedence order: cross-object first, then same-set
	// conflicts only among the listeners that survived cross-object arbitration.
	for start := len(gw.Spec.Listeners); start < len(out); {
		end := start + 1
		for end < len(out) && out[end].Origin == out[start].Origin {
			end++
		}
		for i := start; i < end; i++ {
			entry := &out[i]
			if !entry.Accepted {
				continue
			}
			for j := range start {
				prev := &out[j]
				if !prev.rendersPorts() {
					continue
				}
				if reason, ok := crossObjectConflictReason(entry.Listener, prev.Listener); ok {
					entry.Accepted = false
					entry.Reason = reason
					break
				}
			}
		}
		for i := start; i < end; i++ {
			entry := &out[i]
			if !entry.Accepted && entry.Reason != gatewayv1.ListenerReasonPortUnavailable {
				continue
			}
			for j := start; j < i; j++ {
				prev := &out[j]
				if !prev.Accepted && prev.Reason != gatewayv1.ListenerReasonPortUnavailable {
					continue
				}
				if reason, ok := listenersConflictReason(entry.Listener, prev.Listener); ok {
					entry.Accepted = false
					entry.Reason = reason
					entry.Message = ""
					break
				}
			}
		}
		start = end
	}
	return out
}

// gatewayListenerConflictedReason returns the reason of the Conflicted condition of the
// Gateway listener with the given name when that condition is True. A listener without
// a status entry, or without a Conflicted condition, is not conflicted.
func gatewayListenerConflictedReason(gw *gwtypes.Gateway, name gatewayv1.SectionName) (gatewayv1.ListenerConditionReason, bool) {
	for i := range gw.Status.Listeners {
		if gw.Status.Listeners[i].Name != name {
			continue
		}
		cond, ok := k8sutils.GetCondition(
			kcfgconsts.ConditionType(gatewayv1.ListenerConditionConflicted),
			listenerConditionsAware(&gw.Status.Listeners[i]),
		)
		if ok && cond.Status == metav1.ConditionTrue {
			return gatewayv1.ListenerConditionReason(cond.Reason), true
		}
		return "", false
	}
	return "", false
}

// reserveKongPorts refuses the stream listeners that contend for a Kong port held by a
// listener on another listener port. The contenders are the TCP, TLS and UDP entries
// that render ports and win their listener-port mapping. For each Kong port with
// contenders on more than one listener port, the holder is the first contender
// (in list order) whose listener port kongPortsInUse already maps to that Kong port,
// or else the first contender. Every contender on another listener port is refused
// with PortUnavailable.
func reserveKongPorts(ls []effectiveListener, kongPortsInUse map[int]int) {
	// Contenders are decided before any entry is refused.
	var kongPorts []int
	contenders := map[int][]int{} // Kong port -> indexes into ls, in list order
	portMap := map[gatewayv1.PortNumber]int{}
	for i, l := range ls {
		if !l.rendersPorts() {
			continue
		}
		// As in KONG_PORT_MAPS, the first rendering entry decides the mapping.
		port := l.Listener.Port
		kp := l.kongPort()
		if _, ok := portMap[port]; !ok {
			portMap[port] = kp
		}
		if portMap[port] != kp || !isStreamProtocol(l.Listener.Protocol) {
			continue
		}
		if _, ok := contenders[kp]; !ok {
			kongPorts = append(kongPorts, kp)
		}
		contenders[kp] = append(contenders[kp], i)
	}

	for _, kp := range kongPorts {
		group := contenders[kp]
		holder := group[0]
		for _, i := range group {
			if kongPortsInUse[int(ls[i].Listener.Port)] == kp {
				holder = i
				break
			}
		}
		holderPort := ls[holder].Listener.Port
		for _, i := range group {
			port := ls[i].Listener.Port
			if port == holderPort {
				continue
			}
			ls[i].Accepted = false
			ls[i].Reason = gatewayv1.ListenerReasonPortUnavailable
			ls[i].Message = fmt.Sprintf(
				"Port %d maps to Kong port %d, which the listener on port %d already uses. %s",
				port, kp, holderPort, kongStreamPortReservationMessage,
			)
		}
	}
}

// isStreamProtocol returns true for the protocols that Kong serves with a stream listener.
func isStreamProtocol(p gatewayv1.ProtocolType) bool {
	switch p {
	case gatewayv1.TCPProtocolType, gatewayv1.TLSProtocolType, gatewayv1.UDPProtocolType:
		return true
	default:
		return false
	}
}

// portUnavailableGatewayListeners returns the PortUnavailable message of each Gateway
// listener that the Kong port reservation refused, keyed by listener name.
func portUnavailableGatewayListeners(ls []effectiveListener) map[gatewayv1.SectionName]string {
	out := map[gatewayv1.SectionName]string{}
	for _, l := range ls {
		if l.Origin.IsGateway() && l.Reason == gatewayv1.ListenerReasonPortUnavailable {
			out[l.Listener.Name] = l.Message
		}
	}
	return out
}
