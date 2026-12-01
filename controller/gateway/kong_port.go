package gateway

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kong/kong-operator/v2/pkg/consts"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
)

const (
	privilegedPortLimit   = 1024
	kongOwnPortRemapStart = consts.DataPlanePrivilegedPortOffset + privilegedPortLimit
)

var kongStreamPortReservationMessage = func() string {
	defaults := k8sresources.DefaultDataPlanePorts()
	maxPort := kongOwnPortRemapStart - 1
	ports := make([]int, 0, len(defaults))
	for _, port := range defaults {
		maxPort = max(maxPort, kongOwnPortRemapStart+port.StreamPortOffset)
		ports = append(ports, port.Port)
	}
	slices.Sort(ports)

	message := fmt.Sprintf("Ports %d-%d are reserved for listener ports below %d",
		consts.DataPlaneReservedKongPortMin, maxPort, privilegedPortLimit)
	if len(ports) > 0 {
		labels := make([]string, 0, len(ports))
		for _, port := range ports {
			labels = append(labels, strconv.Itoa(port))
		}
		if last := len(labels) - 1; last > 0 {
			labels[last-1] += " and " + labels[last]
			labels = labels[:last]
		}
		message += " and for ports " + strings.Join(labels, ", ")
	}
	return message + ": choose another port."
}()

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
