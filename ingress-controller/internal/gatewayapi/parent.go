package gatewayapi

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
)

// ParentLookup fetches the objects that a route parentRef can resolve to.
// ParentLookup returns (nil, nil) when the object does not exist.
type ParentLookup interface {
	Gateway(namespace, name string) (*gwtypes.Gateway, error)
	ListenerSet(namespace, name string) (*gwtypes.ListenerSet, error)
	Namespace(name string) (*corev1.Namespace, error)
	// WatchesNamespace reports whether the lookup can see objects in namespace.
	// A lookup backed by a cache that watches every namespace returns true.
	WatchesNamespace(namespace string) bool
}

// ParentAttachment tells whether routes can attach to a resolved route parent.
type ParentAttachment string

const (
	// ParentAttachmentAccepted is a Gateway, or a ListenerSet that its Gateway
	// allows and that is Accepted=True for its current generation.
	ParentAttachmentAccepted ParentAttachment = "Accepted"
	// ParentAttachmentPending is a ListenerSet that its Gateway allows, with an
	// Accepted condition that is Unknown, missing or stale.
	ParentAttachmentPending ParentAttachment = "Pending"
	// ParentAttachmentRejected is a ListenerSet that its Gateway does not
	// allow, or that is Accepted=False.
	ParentAttachmentRejected ParentAttachment = "Rejected"
)

// RouteParent is the object that a route parentRef resolves to.
type RouteParent struct {
	// Kind is the kind of the direct parent: Gateway or ListenerSet.
	Kind gwtypes.Kind
	// Gateway owns the listeners: the parent itself, or the ListenerSet's Gateway.
	Gateway *gwtypes.Gateway
	// ListenerSet is the direct parent, nil for a Gateway parent.
	ListenerSet *gwtypes.ListenerSet
	// Listeners are the direct parent's own listeners. They are nil unless
	// Attachment is Accepted.
	Listeners []gwtypes.Listener
	// ListenerStatuses are the direct parent's own listener statuses. They are
	// nil unless Attachment is Accepted.
	ListenerStatuses []gwtypes.ListenerStatus
	// Attachment tells whether routes can attach to the parent.
	Attachment ParentAttachment
}

// Namespace returns the namespace of the direct parent.
func (p RouteParent) Namespace() string {
	return p.directParent().GetNamespace()
}

// Name returns the name of the direct parent.
func (p RouteParent) Name() string {
	return p.directParent().GetName()
}

// Generation returns the generation of the direct parent.
func (p RouteParent) Generation() int64 {
	return p.directParent().GetGeneration()
}

func (p RouteParent) directParent() metav1.Object {
	switch {
	case p.Kind == gwtypes.KindListenerSet && p.ListenerSet != nil:
		return p.ListenerSet
	case p.Kind != gwtypes.KindListenerSet && p.Gateway != nil:
		return p.Gateway
	default:
		return &metav1.ObjectMeta{}
	}
}

// ResolveRouteParent resolves the parentRef of a route in routeNamespace to a
// Gateway or a ListenerSet. listenerSetEnabled tells whether ListenerSet
// parents are supported.
//
// It returns false when the parentRef points to neither a Gateway nor a
// ListenerSet, when it points to a ListenerSet and listenerSetEnabled is false,
// when the object does not exist, and, for a ListenerSet, when the set's
// parentRef is not a Gateway or that Gateway does not exist. It does not check
// the GatewayClass.
func ResolveRouteParent(
	l ParentLookup, routeNamespace string, ref gwtypes.ParentReference, listenerSetEnabled bool,
) (RouteParent, bool, error) {
	kind, ok := gatewayapipkg.ParentRefKind(ref)
	if !ok {
		return RouteParent{}, false, nil
	}
	namespace := routeNamespace
	if ref.Namespace != nil {
		namespace = string(*ref.Namespace)
	}
	name := string(ref.Name)

	if kind == gwtypes.KindGateway {
		gw, err := l.Gateway(namespace, name)
		if err != nil {
			return RouteParent{}, false, fmt.Errorf("failed to get Gateway %s/%s: %w", namespace, name, err)
		}
		if gw == nil {
			return RouteParent{}, false, nil
		}
		return RouteParent{
			Kind:             gwtypes.KindGateway,
			Gateway:          gw,
			Listeners:        gw.Spec.Listeners,
			ListenerStatuses: gw.Status.Listeners,
			Attachment:       ParentAttachmentAccepted,
		}, true, nil
	}

	if !listenerSetEnabled {
		return RouteParent{}, false, nil
	}
	ls, err := l.ListenerSet(namespace, name)
	if err != nil {
		return RouteParent{}, false, fmt.Errorf("failed to get ListenerSet %s/%s: %w", namespace, name, err)
	}
	if ls == nil {
		return RouteParent{}, false, nil
	}
	gwNN, ok := gatewayapipkg.ListenerSetParentNN(ls)
	if !ok {
		return RouteParent{}, false, nil
	}
	// A set may reference a Gateway in a namespace the cache does not watch:
	// reading it would fail instead of reporting it as absent.
	if !l.WatchesNamespace(gwNN.Namespace) {
		return RouteParent{}, false, nil
	}
	gw, err := l.Gateway(gwNN.Namespace, gwNN.Name)
	if err != nil {
		return RouteParent{}, false, fmt.Errorf("failed to get Gateway %s: %w", gwNN, err)
	}
	if gw == nil {
		return RouteParent{}, false, nil
	}
	setNamespace, err := l.Namespace(ls.Namespace)
	if err != nil {
		return RouteParent{}, false, fmt.Errorf("failed to get Namespace %s: %w", ls.Namespace, err)
	}
	var setNamespaceLabels map[string]string
	if setNamespace != nil {
		setNamespaceLabels = setNamespace.Labels
	}

	parent := RouteParent{
		Kind:        gwtypes.KindListenerSet,
		Gateway:     gw,
		ListenerSet: ls,
	}
	acceptance := gatewayapipkg.ListenerSetAcceptance(ls)
	switch {
	case !gatewayapipkg.ListenerSetAllowedByGateway(gw, ls, setNamespaceLabels), acceptance == metav1.ConditionFalse:
		parent.Attachment = ParentAttachmentRejected
	case acceptance != metav1.ConditionTrue:
		parent.Attachment = ParentAttachmentPending
	default:
		parent.Attachment = ParentAttachmentAccepted
		parent.Listeners = gatewayapipkg.ListenerSetListeners(ls)
		parent.ListenerStatuses = gatewayapipkg.ListenerSetListenerStatuses(ls)
	}
	return parent, true, nil
}
