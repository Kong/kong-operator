package ops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/utils/crossnamespace"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/internal/utils/listenerports"
)

// Konnect stores listener configurations keg can't run: a port range that
// starts after it ends, which keg refuses the whole configuration on, two
// listeners of a gateway on a port on overlapping addresses, of which keg
// serves only the first, and two policies forwarding by port mapping on a
// listener, of which keg ignores the second. The operator doesn't create a
// listener or a policy that would add one. The ports and addresses of a
// listener, and how a policy forwards, are immutable once it is in Konnect
// (see the CRDs), so only a create can add a clash, and one in Konnect is
// sent as it is: of two that clash, the one in Konnect comes first, or, when
// neither is, the oldest. The other one isn't created until the clash goes
// away. An object in another namespace than its parent without a
// KongReferenceGrant is never sent, and claims nothing; one in Konnect whose
// KongReferenceGrant is revoked stays there, and keeps its claim.

// EventGatewayListenerNotSentError tells why a listener or a listener policy
// isn't sent to Konnect.
type EventGatewayListenerNotSentError struct {
	Message string
}

func (e EventGatewayListenerNotSentError) Error() string {
	return e.Message
}

// IsNotSent tells whether the error is the one of a listener or a listener
// policy not sent to Konnect.
func IsNotSent(err error) bool {
	_, ok := errors.AsType[EventGatewayListenerNotSentError](err)
	return ok
}

// createChecked creates the listener or the listener policy with create, if
// check finds it can be.
func createChecked[T *configurationv1alpha1.EventGatewayListener | *configurationv1alpha1.EventGatewayListenerPolicy](
	ctx context.Context, cl client.Client, obj T, check func(context.Context, client.Client, T) error, create func() error,
) error {
	err := check(ctx, cl, obj)
	switch {
	case err == nil:
		return create()
	case IsNotSent(err):
		return err
	default:
		return eventGatewayListenerCheckError{err: err}
	}
}

// eventGatewayListenerCheckError tells the check of a listener or a listener
// policy failed, reading the cluster: nothing was sent to Konnect, and it is
// checked again.
type eventGatewayListenerCheckError struct {
	err error
}

func (e eventGatewayListenerCheckError) Error() string {
	return "failed to check whether it can be created: " + e.err.Error()
}

func (e eventGatewayListenerCheckError) Unwrap() error {
	return e.err
}

// isCheckFailed tells whether the error is the one of a failed check of a
// listener or a listener policy.
func isCheckFailed(err error) bool {
	_, ok := errors.AsType[eventGatewayListenerCheckError](err)
	return ok
}

// checkEventGatewayListener returns why the listener, not in Konnect, can't be
// created: its ports aren't ports keg reads, or it has a port on an
// overlapping address of another listener of its gateway that comes first.
func checkEventGatewayListener(ctx context.Context, cl client.Client, l *configurationv1alpha1.EventGatewayListener) error {
	if l.GetKonnectID() != "" {
		return nil
	}
	if _, err := listenerports.Parse(l.Spec.APISpec.Ports); err != nil {
		return EventGatewayListenerNotSentError{Message: err.Error()}
	}
	listeners, err := EventGatewayListenersOfGateway(ctx, cl, l)
	if err != nil {
		return err
	}
	ordered, err := inOrder(ctx, cl, l, listeners, func(*configurationv1alpha1.EventGatewayListener) bool { return true })
	if err != nil {
		return err
	}
	type claim struct {
		owner    string
		listener listenerports.Listener
	}
	var claims []claim
	for _, obj := range ordered {
		parse := listenerports.Parse
		if obj.GetKonnectID() != "" {
			// Its ports may have been sent before the CRD refused leading
			// zeros: it claims them as keg reads them.
			parse = listenerports.ParseHeld
		}
		ports, err := parse(obj.Spec.APISpec.Ports)
		if err != nil {
			// Its ports aren't ports keg reads: never sent, it never will
			// be; in Konnect, keg refuses the configuration holding it, and
			// serves none of its ports.
			continue
		}
		next := listenerports.Listener{Addresses: obj.Spec.APISpec.Addresses, Ports: ports}
		clash, owner, found := "", "", false
		for _, c := range claims {
			if at, ok := listenerports.Clash(next, c.listener); ok {
				clash, owner, found = at, c.owner, true
				break
			}
		}
		if obj.GetUID() == l.GetUID() {
			if !found {
				return nil
			}
			return EventGatewayListenerNotSentError{Message: fmt.Sprintf("its port %q is already the one of %s", clash, owner)}
		}
		if !found {
			claims = append(claims, claim{owner: nameOf(l, "EventGatewayListener", obj), listener: next})
		}
	}
	return nil
}

// checkEventGatewayListenerPolicy returns why the policy, not in Konnect,
// can't be created: it forwards by port mapping, and another policy of its
// listener doing so comes first.
func checkEventGatewayListenerPolicy(ctx context.Context, cl client.Client, p *configurationv1alpha1.EventGatewayListenerPolicy) error {
	if p.GetKonnectID() != "" || !forwardsByPortMapping(p) {
		return nil
	}
	policies, err := EventGatewayListenerPoliciesOfListener(ctx, cl, p)
	if err != nil {
		return err
	}
	ordered, err := inOrder(ctx, cl, p, policies, forwardsByPortMapping)
	if err != nil {
		return err
	}
	if len(ordered) == 0 || ordered[0].GetUID() == p.GetUID() {
		return nil
	}
	return EventGatewayListenerNotSentError{Message: fmt.Sprintf("its port mapping forwarding on the EventGatewayListener %q is already the one of %s",
		policyListenerName(p), nameOf(p, "EventGatewayListenerPolicy", ordered[0]))}
}

// policyListenerName names the listener of the policy: by namespace and name,
// as the index of the policies by listener keys it, or by its Konnect ID.
func policyListenerName(p *configurationv1alpha1.EventGatewayListenerPolicy) string {
	if keys := indexKeys(index.OptionsForEventGatewayListenerPolicy(), index.IndexFieldEventGatewayListenerPolicyOnEventGatewayListenerRef, p); len(keys) > 0 {
		return keys[0]
	}
	return p.GetEventGatewayListenerID()
}

// indexKeys returns the keys the index field of the options has for obj.
func indexKeys(opts []index.Option, field string, obj client.Object) []string {
	for _, opt := range opts {
		if opt.Field == field {
			return opt.ExtractValueFn(obj)
		}
	}
	return nil
}

// listIndexed lists into list the objects whose index field has one of the
// keys, calling add with each list.
func listIndexed[L client.ObjectList](ctx context.Context, cl client.Client, newList func() L, field string, keys []string, add func(L)) error {
	for _, key := range keys {
		list := newList()
		if err := cl.List(ctx, list, client.MatchingFields{field: key}); err != nil {
			return fmt.Errorf("failed to list by %s: %w", field, err)
		}
		add(list)
	}
	return nil
}

// forwardsByPortMapping tells whether the policy forwards to a virtual
// cluster by port mapping.
func forwardsByPortMapping(p *configurationv1alpha1.EventGatewayListenerPolicy) bool {
	config := p.Spec.APISpec.EventGatewayListenerPolicyConfig
	return config != nil && config.ForwardToVirtualClust != nil && config.ForwardToVirtualClust.Config != nil &&
		config.ForwardToVirtualClust.Config.Type == configurationv1alpha1.ForwardToVirtualClusterPolicyConfigTypePortMapping
}

// EventGatewayListenersOfGateway returns the listeners of the gateway of the
// listener, itself as given: those referencing the same KonnectEventGateway,
// and those created in the same Konnect gateway, whichever way they reference
// it, e.g. by its Konnect ID or through a mirror KonnectEventGateway.
func EventGatewayListenersOfGateway(ctx context.Context, cl client.Client, l *configurationv1alpha1.EventGatewayListener) ([]*configurationv1alpha1.EventGatewayListener, error) {
	out := []*configurationv1alpha1.EventGatewayListener{l}
	seen := map[types.UID]bool{l.GetUID(): true}
	add := func(list *configurationv1alpha1.EventGatewayListenerList) {
		for i := range list.Items {
			other := &list.Items[i]
			if !seen[other.GetUID()] && !other.SkipKonnectReconciliation() {
				seen[other.GetUID()] = true
				out = append(out, other)
			}
		}
	}
	newList := func() *configurationv1alpha1.EventGatewayListenerList {
		return &configurationv1alpha1.EventGatewayListenerList{}
	}
	byGateway := indexKeys(index.OptionsForEventGatewayListener(), index.IndexFieldEventGatewayListenerOnKonnectEventGatewayRef, l)
	if err := listIndexed(ctx, cl, newList, index.IndexFieldEventGatewayListenerOnKonnectEventGatewayRef, byGateway, add); err != nil {
		return nil, err
	}
	byGatewayID := indexKeys(index.OptionsForEventGatewayListenerKonnectIDs(), index.IndexFieldEventGatewayListenerOnKonnectGatewayID, l)
	if err := listIndexed(ctx, cl, newList, index.IndexFieldEventGatewayListenerOnKonnectGatewayID, byGatewayID, add); err != nil {
		return nil, err
	}
	return out, nil
}

// EventGatewayListenerPoliciesOfListener returns the policies of the listener
// of the policy, itself as given: those referencing the same listener, or
// created on the same Konnect listener.
func EventGatewayListenerPoliciesOfListener(ctx context.Context, cl client.Client, p *configurationv1alpha1.EventGatewayListenerPolicy) ([]*configurationv1alpha1.EventGatewayListenerPolicy, error) {
	out := []*configurationv1alpha1.EventGatewayListenerPolicy{p}
	seen := map[types.UID]bool{p.GetUID(): true}
	add := func(list *configurationv1alpha1.EventGatewayListenerPolicyList) {
		for i := range list.Items {
			other := &list.Items[i]
			if !seen[other.GetUID()] {
				seen[other.GetUID()] = true
				out = append(out, other)
			}
		}
	}
	newList := func() *configurationv1alpha1.EventGatewayListenerPolicyList {
		return &configurationv1alpha1.EventGatewayListenerPolicyList{}
	}
	byListener := indexKeys(index.OptionsForEventGatewayListenerPolicy(), index.IndexFieldEventGatewayListenerPolicyOnEventGatewayListenerRef, p)
	if err := listIndexed(ctx, cl, newList, index.IndexFieldEventGatewayListenerPolicyOnEventGatewayListenerRef, byListener, add); err != nil {
		return nil, err
	}
	byListenerID := indexKeys(index.OptionsForEventGatewayListenerKonnectIDs(), index.IndexFieldEventGatewayListenerPolicyOnKonnectListenerID, p)
	if err := listIndexed(ctx, cl, newList, index.IndexFieldEventGatewayListenerPolicyOnKonnectListenerID, byListenerID, add); err != nil {
		return nil, err
	}
	return out, nil
}

// withParent is a listener or a listener policy, with the reference to its
// parent.
type withParent interface {
	client.Object
	GetParentRef() commonv1alpha1.ObjectRef
	GetParentGVK() schema.GroupVersionKind
}

// inOrder returns obj and the other objects kept by keep that may be sent,
// in the order they come in: those in Konnect first, then the oldest. Those
// never sent that are being deleted, or in another namespace than their
// parent without a KongReferenceGrant, are left out, as they are never sent.
func inOrder[T interface {
	withParent
	GetKonnectID() string
}](ctx context.Context, cl client.Client, obj T, objs []T, keep func(T) bool) ([]T, error) {
	var out []T
	for _, other := range objs {
		if other.GetUID() != obj.GetUID() {
			if !keep(other) {
				continue
			}
			if other.GetKonnectID() != "" {
				// In Konnect, it keeps what it holds there until it is
				// deleted there, even once its KongReferenceGrant is revoked.
				out = append(out, other)
				continue
			}
			if !other.GetDeletionTimestamp().IsZero() {
				// Never sent, it never will be.
				continue
			}
			granted, err := parentGranted(ctx, cl, other)
			if err != nil {
				return nil, err
			}
			if !granted {
				continue
			}
		}
		out = append(out, other)
	}
	notInKonnect := func(o T) int {
		if o.GetKonnectID() == "" {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(out, func(a, b T) int {
		return cmp.Or(
			cmp.Compare(notInKonnect(a), notInKonnect(b)),
			a.GetCreationTimestamp().Compare(b.GetCreationTimestamp().Time),
			cmp.Compare(a.GetNamespace(), b.GetNamespace()),
			cmp.Compare(a.GetName(), b.GetName()),
		)
	})
	return out, nil
}

// parentGranted tells whether the object may reference its parent: in its
// namespace, or in another one a KongReferenceGrant lets it in.
func parentGranted(ctx context.Context, cl client.Client, obj withParent) (bool, error) {
	ref := obj.GetParentRef()
	if ref.Type != commonv1alpha1.ObjectRefTypeNamespacedRef || ref.NamespacedRef == nil ||
		ref.NamespacedRef.Namespace == nil || *ref.NamespacedRef.Namespace == "" || *ref.NamespacedRef.Namespace == obj.GetNamespace() {
		return true, nil
	}
	gvk := obj.GetObjectKind().GroupVersionKind()
	if gvk.Kind == "" {
		gvks, _, err := cl.Scheme().ObjectKinds(obj)
		if err != nil || len(gvks) == 0 {
			return false, fmt.Errorf("failed to find the kind of %s: %w", client.ObjectKeyFromObject(obj), err)
		}
		gvk = gvks[0]
	}
	err := crossnamespace.CheckKongReferenceGrantForResource(
		ctx, cl, obj.GetNamespace(), *ref.NamespacedRef.Namespace, ref.NamespacedRef.Name,
		metav1.GroupVersionKind(gvk), metav1.GroupVersionKind(obj.GetParentGVK()),
	)
	switch {
	case err == nil:
		return true, nil
	case crossnamespace.IsReferenceNotGranted(err):
		return false, nil
	default:
		return false, err
	}
}

// nameOf names the other object for a message on obj: by namespace and name
// when it is in the namespace of obj, not to disclose those of other
// namespaces.
func nameOf(obj client.Object, kind string, other client.Object) string {
	if other.GetNamespace() == obj.GetNamespace() {
		return kind + " " + client.ObjectKeyFromObject(other).String()
	}
	return "an " + kind + " of another namespace"
}
