package gatewayapi

import (
	"errors"
	"fmt"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"

	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// Sentinel errors returned by ListenerSupportsRouteInStatus and ListenerProgrammed.
var (
	ErrUnsupportedRouteKind          = errors.New("unsupported route kind")
	ErrUnmatchedListenerName         = errors.New("unmatched listener name")
	ErrListenerNoProgrammedCondition = errors.New("no Programmed condition found for listener")
	ErrListenerNotProgrammedYet      = errors.New("listener not programmed yet")
)

// routeGVK returns the GroupVersionKind for the concrete route type T.
// Typed route objects fetched from an informer cache/lister normally don't
// carry a populated TypeMeta/GVK (see
// https://github.com/kubernetes/kubernetes/issues/3030), so it's filled in
// manually here for comparison against a listener's AllowedRoutes/SupportedKinds.
func routeGVK[T gwtypes.RouteT](route T) schema.GroupVersionKind {
	switch any(route).(type) {
	case *gwtypes.HTTPRoute:
		return schema.GroupVersionKind{Group: gwtypes.GroupVersion.Group, Kind: "HTTPRoute"}
	case *gwtypes.TLSRoute:
		return schema.GroupVersionKind{Group: gwtypes.GroupVersion.Group, Kind: "TLSRoute"}
	case *gwtypes.GRPCRoute:
		return schema.GroupVersionKind{Group: gwtypes.GroupVersion.Group, Kind: "GRPCRoute"}
	case *gwtypes.UDPRoute:
		return schema.GroupVersionKind{Group: gwtypes.GroupVersion.Group, Kind: "UDPRoute"}
	case *gwtypes.TCPRoute:
		return schema.GroupVersionKind{Group: gwtypes.GroupVersion.Group, Kind: "TCPRoute"}
	default:
		return route.GetObjectKind().GroupVersionKind()
	}
}

// ListenerAcceptsRouteKind reports whether listener's AllowedRoutes.Kinds
// permits route's kind. An unset Kinds list allows every kind.
func ListenerAcceptsRouteKind[T gwtypes.RouteT](listener gwtypes.Listener, route T) bool {
	if listener.AllowedRoutes == nil || len(listener.AllowedRoutes.Kinds) == 0 {
		return true
	}
	gvk := routeGVK(route)
	_, ok := lo.Find(listener.AllowedRoutes.Kinds, func(rgk gwtypes.RouteGroupKind) bool {
		return rgk.Group != nil && string(*rgk.Group) == gvk.Group && string(rgk.Kind) == gvk.Kind
	})
	return ok
}

// NamespaceGetter resolves a Namespace object by name. Implemented by both
// the KIC controller (backed by a cached client.Reader) and the translator
// (backed by store.Storer), so ListenerAllowsNamespace can evaluate
// AllowedRoutes.Namespaces.From: Selector identically in both places.
type NamespaceGetter func(name string) (*corev1.Namespace, error)

// ListenerAllowsNamespace evaluates listener's AllowedRoutes.Namespaces
// against route, covering the All, Same and Selector cases. getNamespace is
// only invoked (and only needs to resolve route's namespace) for the
// Selector case.
func ListenerAllowsNamespace[T gwtypes.RouteT](
	listener gwtypes.Listener, route T, gatewayNamespace string, parentRefNamespace *gwtypes.Namespace, getNamespace NamespaceGetter,
) (bool, error) {
	if listener.AllowedRoutes == nil || listener.AllowedRoutes.Namespaces == nil || listener.AllowedRoutes.Namespaces.From == nil {
		return true, nil
	}

	switch *listener.AllowedRoutes.Namespaces.From {
	case gwtypes.NamespacesFromAll:
		return true, nil

	case gwtypes.NamespacesFromSame:
		// If parentRef didn't specify the namespace then we check if
		// the gateway is from the same namespace as the route
		if parentRefNamespace == nil {
			return gatewayNamespace == route.GetNamespace(), nil
		}
		// Otherwise compare routes namespace with parentRef's one.
		return route.GetNamespace() == string(*parentRefNamespace), nil

	case gwtypes.NamespacesFromSelector:
		namespace, err := getNamespace(route.GetNamespace())
		if err != nil {
			return false, fmt.Errorf("failed to get namespace %s: %w", route.GetNamespace(), err)
		}

		s, err := metav1.LabelSelectorAsSelector(listener.AllowedRoutes.Namespaces.Selector)
		if err != nil {
			return false, fmt.Errorf(
				"failed to convert AllowedRoutes LabelSelector %s to Selector for listener %s: %w",
				listener.AllowedRoutes.Namespaces.Selector, listener.Name, err,
			)
		}

		return s.Matches(labels.Set(namespace.Labels)), nil

	default:
		// The From field is CRD-enum-constrained (All/Same/Selector), should not happen.
		return false, fmt.Errorf(
			"unknown listener.AllowedRoutes.Namespaces.From value: %s for listener %s",
			*listener.AllowedRoutes.Namespaces.From, listener.Name,
		)
	}
}

// GatewayClassControlledBy reports whether gatewayClass is managed by controllerName.
func GatewayClassControlledBy(gatewayClass *gwtypes.GatewayClass, controllerName gwtypes.GatewayController) bool {
	return gatewayClass.Spec.ControllerName == controllerName
}

// ListenerSupportsRouteInStatus checks if:
// - A listener status exists with the given name.
// - The route's kind is within the supported kinds recorded in that listener's status.
func ListenerSupportsRouteInStatus[T gwtypes.RouteT](route T, listenerName gwtypes.SectionName, lss []gwtypes.ListenerStatus) error {
	listenerFound := false

	_, ok := lo.Find(lss, func(ls gwtypes.ListenerStatus) bool {
		if ls.Name != listenerName {
			return false
		}
		listenerFound = true

		gvk := routeGVK(route)
		_, ok := lo.Find(ls.SupportedKinds, func(rgk gwtypes.RouteGroupKind) bool {
			return rgk.Group != nil && string(*rgk.Group) == gvk.Group && string(rgk.Kind) == gvk.Kind
		})
		return ok
	})

	if !ok && !listenerFound {
		return ErrUnmatchedListenerName // Matching Listener's not found.
	}

	if !ok && listenerFound {
		return ErrUnsupportedRouteKind // Listener(s) found but none with matching supported kinds.
	}

	return nil
}

// ListenerResolvedRefsFalse reports whether listenerName's ResolvedRefs condition
// in lss is explicitly False as of generation (the Gateway's current generation).
func ListenerResolvedRefsFalse(listenerName gwtypes.SectionName, generation int64, lss []gwtypes.ListenerStatus) bool {
	listenerStatus, ok := lo.Find(lss, func(ls gwtypes.ListenerStatus) bool {
		return ls.Name == listenerName
	})
	if !ok {
		return false
	}

	resolvedRefs, ok := lo.Find(listenerStatus.Conditions, func(condition metav1.Condition) bool {
		return condition.Type == string(gwtypes.ListenerConditionResolvedRefs)
	})
	if !ok {
		return false
	}

	return resolvedRefs.Status == metav1.ConditionFalse && resolvedRefs.ObservedGeneration == generation
}

// ListenerProgrammedFalseForSettledReason reports whether listenerName's
// Programmed condition in lss is False with reason "Invalid", as of generation
// (the Gateway's current generation). The Gateway API defines "Invalid" as the
// only reason for a listener that stays not Programmed until its spec changes.
// Other reasons are transient, so that a route on such a listener is kept.
func ListenerProgrammedFalseForSettledReason(listenerName gwtypes.SectionName, generation int64, lss []gwtypes.ListenerStatus) bool {
	listenerStatus, ok := lo.Find(lss, func(ls gwtypes.ListenerStatus) bool {
		return ls.Name == listenerName
	})
	if !ok {
		return false
	}

	programmed, ok := lo.Find(listenerStatus.Conditions, func(condition metav1.Condition) bool {
		return condition.Type == string(gwtypes.ListenerConditionProgrammed)
	})
	if !ok {
		return false
	}

	return programmed.Status == metav1.ConditionFalse &&
		programmed.ObservedGeneration == generation &&
		programmed.Reason == string(gwtypes.ListenerReasonInvalid)
}

// ListenerProgrammed reports whether listenerName's Programmed condition in
// lss is True.
func ListenerProgrammed(listenerName gwtypes.SectionName, lss []gwtypes.ListenerStatus) error {
	listenerStatus, ok := lo.Find(lss, func(ls gwtypes.ListenerStatus) bool {
		return ls.Name == listenerName
	})
	if !ok {
		return ErrUnmatchedListenerName // Matching Listener's not found.
	}

	programmedStatus, ok := lo.Find(listenerStatus.Conditions, func(condition metav1.Condition) bool {
		return condition.Type == string(gwtypes.ListenerConditionProgrammed)
	})
	if !ok {
		return ErrListenerNoProgrammedCondition // "Programmed" condition not found in conditions of listener's conditions.
	}

	if programmedStatus.Status != metav1.ConditionTrue {
		return ErrListenerNotProgrammedYet // "Programmed" condition is not true.
	}

	return nil
}
