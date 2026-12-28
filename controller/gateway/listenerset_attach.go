package gateway

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kong/kong-operator/v2/controller/pkg/log"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/pkg/consts"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
	gatewayutils "github.com/kong/kong-operator/v2/pkg/utils/gateway"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// listenerSetsTargetingGateway lists the ListenerSets whose parentRef points to the
// Gateway and splits them: attached are the non-terminating sets the Gateway allows;
// refused are the targeting sets that are not attached (not allowed, or terminating)
// so the caller can clear or report their status.
func (r *Reconciler) listenerSetsTargetingGateway(
	ctx context.Context, gw *gwtypes.Gateway,
) (attached, refused []gatewayv1.ListenerSet, err error) {
	if !r.listenerSetInstalled {
		return nil, nil, nil
	}

	var list gatewayv1.ListenerSetList
	if err := r.List(ctx, &list); err != nil {
		return nil, nil, fmt.Errorf("failed to list ListenerSets: %w", err)
	}

	allowsFrom := gatewayapipkg.ListenerSetNamespacesFrom(gw) != gatewayv1.NamespacesFromNone
	attached = make([]gatewayv1.ListenerSet, 0, len(list.Items))
	refused = make([]gatewayv1.ListenerSet, 0, len(list.Items))
	for i := range list.Items {
		ls := &list.Items[i]
		if !gatewayapipkg.ListenerSetTargetsGateway(ls, gw) {
			// A set with an explicit empty group is refused, not dropped silently.
			gatewayNN, names := gatewayapipkg.ListenerSetParentGatewayNN(ls)
			if ref := ls.Spec.ParentRef; names && ref.Group != nil && *ref.Group == "" &&
				gatewayNN.Namespace == gw.Namespace && gatewayNN.Name == gw.Name {
				log.Error(log.GetLogger(ctx, "gateway", r.LoggingMode),
					fmt.Errorf("ListenerSet %s/%s spec.parentRef.group %q is the core API group", ls.Namespace, ls.Name, *ref.Group),
					fmt.Sprintf("the set is not attached to Gateway %s/%s: omit the group or set it to %s",
						gw.Namespace, gw.Name, gatewayv1.GroupName))
			}
			continue
		}
		// A terminating set keeps its listeners in the list but no longer renders ports.
		if !ls.DeletionTimestamp.IsZero() {
			refused = append(refused, *ls)
			continue
		}
		if !allowsFrom {
			refused = append(refused, *ls)
			continue
		}
		allowed, err := r.listenerSetAllowed(ctx, gw, ls.Namespace)
		if err != nil {
			return nil, nil, err
		}
		if allowed {
			attached = append(attached, *ls)
		} else {
			refused = append(refused, *ls)
		}
	}
	return attached, refused, nil
}

// listenerSetAllowed returns true when spec.allowedListeners of the Gateway allows
// ListenerSets from the namespace. The Namespace is read only for the Selector policy.
// A malformed selector or a missing Namespace allows nothing and is not an error.
func (r *Reconciler) listenerSetAllowed(ctx context.Context, gw *gwtypes.Gateway, namespace string) (bool, error) {
	var nsLabels map[string]string
	if gatewayapipkg.ListenerSetNamespacesFrom(gw) == gatewayv1.NamespacesFromSelector {
		var ns corev1.Namespace
		if err := r.Get(ctx, types.NamespacedName{Name: namespace}, &ns); err != nil {
			if apierrors.IsNotFound(err) {
				return false, nil
			}
			return false, fmt.Errorf("failed to get Namespace %s: %w", namespace, err)
		}
		nsLabels = ns.Labels
	}

	allowed, err := gatewayapipkg.ListenerSetNamespaceAllowed(gw, namespace, nsLabels)
	if err != nil {
		log.Debug(log.GetLogger(ctx, "gateway", r.LoggingMode),
			"ListenerSets not allowed: invalid allowedListeners namespace selector",
			"namespace", namespace, "error", err.Error())
		return false, nil
	}
	return allowed, nil
}

// kongPortsInUse returns the listener port to Kong port mapping that the current
// DataPlane of the Gateway uses, read from KONG_PORT_MAPS of its proxy container. It
// returns an empty map unless the Gateway owns exactly one DataPlane.
func (r *Reconciler) kongPortsInUse(ctx context.Context, gw *gwtypes.Gateway) (map[int]int, error) {
	dataplanes, err := gatewayutils.ListDataPlanesForGateway(ctx, r.Client, gw)
	if err != nil {
		return nil, fmt.Errorf("failed to list DataPlanes for Gateway %s/%s: %w", gw.Namespace, gw.Name, err)
	}
	if len(dataplanes) != 1 {
		return map[int]int{}, nil
	}

	podTemplate := dataplanes[0].Spec.Deployment.PodTemplateSpec
	if podTemplate == nil {
		return map[int]int{}, nil
	}
	container := k8sutils.GetPodContainerByName(&podTemplate.Spec, consts.DataPlaneProxyContainerName)
	if container == nil {
		return map[int]int{}, nil
	}
	return parseKongPortMaps(k8sutils.EnvValueByName(container.Env, "KONG_PORT_MAPS")), nil
}

// parseKongPortMaps parses a KONG_PORT_MAPS value ("80:8000, 443:8443") into a map from
// listener port to Kong port. Spaces around items are trimmed and malformed items are
// skipped.
func parseKongPortMaps(value string) map[int]int {
	ports := map[int]int{}
	for item := range strings.SplitSeq(value, ",") {
		listenerPort, kongPort, ok := strings.Cut(strings.TrimSpace(item), ":")
		if !ok {
			continue
		}
		lp, err := strconv.Atoi(strings.TrimSpace(listenerPort))
		if err != nil {
			continue
		}
		kp, err := strconv.Atoi(strings.TrimSpace(kongPort))
		if err != nil {
			continue
		}
		ports[lp] = kp
	}
	return ports
}
