package gateway

import (
	"github.com/kong/kong-operator/v2/pkg/consts"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
)

const (
	privilegedPortLimit   = 1024
	kongOwnPortRemapStart = consts.DataPlanePrivilegedPortOffset + privilegedPortLimit
)

// kongStreamPort returns the port that Kong listens on for a stream (TCP, TLS or UDP)
// listener with the given listener port:
//   - a privileged port is moved up by consts.DataPlanePrivilegedPortOffset;
//   - a default Kong port is moved to its assigned slot above the privileged port remaps;
//   - any other port is used as it is.
//
// The result depends only on the listener port, so it is stable across reconciles.
func kongStreamPort(listenerPort int) int {
	if listenerPort < privilegedPortLimit {
		return listenerPort + consts.DataPlanePrivilegedPortOffset
	}
	for _, port := range k8sresources.DefaultDataPlanePorts() {
		if listenerPort == port.Port {
			return kongOwnPortRemapStart + port.StreamPortOffset
		}
	}
	return listenerPort
}
