package gateway

import (
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// listenersConflictReason reports whether two listeners of the same object conflict,
// and with which reason. The check is symmetric: swapping a and b gives the same result.
func listenersConflictReason(a, b gatewayv1.Listener) (gatewayv1.ListenerConditionReason, bool) {
	if a.Port != b.Port {
		return "", false
	}
	// If two listeners specify the same port and different protocols, they have a protocol conflict.
	if a.Protocol != b.Protocol {
		return gatewayv1.ListenerReasonProtocolConflict, true
	}
	// TODO: support multiple TLS listeners sharing the same port (e.g. via SNI).
	// Tracked in https://github.com/Kong/kong-operator/issues/3511.
	// Until then, a TLS listener that shares its port with any other listener is conflicted.
	// The protocols are equal here, so either listener being TLS means both are.
	if a.Protocol == gatewayv1.TLSProtocolType || b.Protocol == gatewayv1.TLSProtocolType {
		return gatewayv1.ListenerReasonProtocolConflict, true
	}
	// If two listeners specify the same port and the same hostname, they have a hostname
	// conflict. The protocol is equal here, since a different protocol on the same port is
	// a protocol conflict above. Equal hostnames on different ports are distinct listeners.
	if a.Hostname != nil && b.Hostname != nil && *a.Hostname == *b.Hostname {
		return gatewayv1.ListenerReasonHostnameConflict, true
	}
	return "", false
}

// crossObjectConflictReason reports whether two listeners from different objects (for
// example a Gateway and a ListenerSet) conflict, and with which reason. It applies the
// rules of listenersConflictReason and also treats two listeners with the same port and
// protocol and no hostname (nil or empty) as a hostname conflict. Inside one object CEL
// validation already forbids that case, so it only matters across objects.
func crossObjectConflictReason(a, b gatewayv1.Listener) (gatewayv1.ListenerConditionReason, bool) {
	if reason, ok := listenersConflictReason(a, b); ok {
		return reason, true
	}
	if a.Port == b.Port && a.Protocol == b.Protocol && hostnameIsEmpty(a.Hostname) && hostnameIsEmpty(b.Hostname) {
		return gatewayv1.ListenerReasonHostnameConflict, true
	}
	return "", false
}

// hostnameIsEmpty returns true when the hostname is nil or points to an empty string.
func hostnameIsEmpty(h *gatewayv1.Hostname) bool {
	return h == nil || *h == ""
}
