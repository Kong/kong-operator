package ops

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	sdkops "github.com/kong/kong-operator/v2/controller/konnect/ops/sdk"
	"github.com/kong/kong-operator/v2/internal/utils/eventgatewaycheck"
	"github.com/kong/kong-operator/v2/internal/utils/index"
)

// Konnect refuses an entity with the name of another entity of its kind of its
// gateway, a virtual cluster with the DNS label of another virtual cluster of
// its gateway, and a policy with the name of another policy of its gateway,
// whatever their kind. The operator doesn't send it, and tells why
// with the reason Invalid, as on an OnPremEventGateway (see
// eventgatewaycheck.AlreadyTaken). The value goes to the object Konnect holds
// with it, or else to the oldest claiming it: an object taking a value later,
// e.g. created after or renamed, is the one not sent, not the entity running
// with it. What Konnect holds is decided as for the rules across two objects:
// the spec of an object Programmed for its generation, read from Konnect
// otherwise, only for an object claiming the value. An object not in Konnect
// that can't be sent as it is claims nothing: one being deleted, in another
// namespace than its parent without a KongReferenceGrant, or that failed to
// be sent for its generation, e.g. Invalid, or refused by Konnect, but for
// this very value: of two waiting for a value, the oldest gets it once it is
// free. One that gives the value up, renamed or deleted, has the
// others of its gateway not Programmed checked again (see the watches of the
// Konnect reconcilers). Konnect may still hold a value an object's spec no
// longer has, until its edit is sent: Konnect refuses the other object then,
// and it is sent again once the edit is.

// uniqueObject is an Event Gateway entity with a value Konnect wants unique
// among some entities of its gateway.
type uniqueObject interface {
	withParent
	GetKonnectID() string
	GetGatewayID() string
	GetConditions() []metav1.Condition
}

// uniqueClaim is an object, with the value its spec has.
type uniqueClaim struct {
	obj   uniqueObject
	kind  string
	value string
}

// heldValue returns the value Konnect holds of the object, or false when it
// holds none of it.
type heldValue func(ctx context.Context, obj uniqueObject) (string, bool, error)

// checkUnique returns why self can't be sent: another of the claims Konnect
// holds with the value of self, or claiming it first.
func checkUnique(
	ctx context.Context, cl client.Client, self uniqueClaim, claims []uniqueClaim, scope string, held heldValue,
) error {
	if self.value == "" || (self.obj.GetKonnectID() != "" && ProgrammedForGeneration(self.obj)) {
		return nil
	}
	holds := func(c uniqueClaim) (bool, error) {
		switch {
		case c.obj.GetKonnectID() == "":
			return false, nil
		case ProgrammedForGeneration(c.obj):
			return c.value == self.value, nil
		}
		value, ok, err := held(ctx, c.obj)
		return ok && value == self.value, err
	}
	var contenders []uniqueClaim
	for _, c := range claims {
		if c.obj.GetUID() == self.obj.GetUID() || c.value != self.value {
			continue
		}
		if c.obj.GetKonnectID() == "" {
			if !c.obj.GetDeletionTimestamp().IsZero() || failedForGeneration(c.obj, scope, self.value) {
				continue
			}
			granted, err := parentGranted(ctx, cl, c.obj)
			if err != nil {
				return err
			}
			if !granted {
				continue
			}
		}
		contenders = append(contenders, c)
	}
	if len(contenders) == 0 {
		return nil
	}
	if ok, err := holds(self); err != nil || ok {
		return err
	}
	slices.SortStableFunc(contenders, olderFirst)
	for _, c := range contenders {
		ok, err := holds(c)
		if err != nil {
			return err
		}
		if ok {
			return EventGatewayNotSentError{Message: eventgatewaycheck.AlreadyTaken(scope, self.value, nameOf(self.obj, c.kind, c.obj))}
		}
	}
	if first := contenders[0]; olderFirst(first, self) < 0 {
		return EventGatewayNotSentError{Message: eventgatewaycheck.AlreadyTaken(scope, self.value, nameOf(self.obj, first.kind, first.obj))}
	}
	return nil
}

// olderFirst orders the claims as on an OnPremEventGateway (see
// eventgatewaycheck.OlderFirst).
func olderFirst(a, b uniqueClaim) int {
	return eventgatewaycheck.OlderFirst(a.obj, a.kind, b.obj, b.kind)
}

// ProgrammedCondition returns the Programmed condition of the object, or nil
// when it has none.
func ProgrammedCondition(obj any) *metav1.Condition {
	withConditions, ok := obj.(interface{ GetConditions() []metav1.Condition })
	if !ok {
		return nil
	}
	return meta.FindStatusCondition(withConditions.GetConditions(), konnectv1alpha1.KonnectEntityProgrammedConditionType)
}

// ProgrammedForGeneration tells whether the object is Programmed for its
// generation: Konnect holds its spec.
func ProgrammedForGeneration(obj client.Object) bool {
	cond := ProgrammedCondition(obj)
	return cond != nil && cond.Status == metav1.ConditionTrue &&
		cond.Reason == konnectv1alpha1.KonnectEntityProgrammedReasonProgrammed && cond.ObservedGeneration == obj.GetGeneration()
}

// failedForGeneration tells whether the object, not in Konnect, failed to be
// sent as it is: Programmed is False for its generation, e.g. Invalid, or
// refused by Konnect. One left out only for the value of the scope, by this
// rule, hasn't failed: it is sent once the value is free.
func failedForGeneration(obj uniqueObject, scope, value string) bool {
	cond := ProgrammedCondition(obj)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.ObservedGeneration != obj.GetGeneration() {
		return false
	}
	return cond.Reason != konnectv1alpha1.KonnectEntityProgrammedReasonInvalid || !eventgatewaycheck.TakenFor(cond.Message, scope, value)
}

// checkEventGatewayVirtualClusterDNSLabel returns why the virtual cluster
// can't be sent: another virtual cluster of its gateway has its DNS label.
func checkEventGatewayVirtualClusterDNSLabel(
	ctx context.Context, cl client.Client, r eventGatewayReader, vc *configurationv1alpha1.EventGatewayVirtualCluster,
) error {
	if vc.GetGatewayID() == "" || vc.Spec.APISpec.DNSLabel == "" {
		return nil
	}
	var list configurationv1alpha1.EventGatewayVirtualClusterList
	if err := cl.List(ctx, &list, client.MatchingFields{index.IndexFieldEventGatewayVirtualClusterOnKonnectGatewayID: vc.GetGatewayID()}); err != nil {
		return err
	}
	claims := make([]uniqueClaim, 0, len(list.Items))
	for i := range list.Items {
		other := &list.Items[i]
		claims = append(claims, uniqueClaim{obj: other, kind: "EventGatewayVirtualCluster", value: string(other.Spec.APISpec.DNSLabel)})
	}
	self := uniqueClaim{obj: vc, kind: "EventGatewayVirtualCluster", value: string(vc.Spec.APISpec.DNSLabel)}
	return checkUnique(ctx, cl, self, claims, eventgatewaycheck.DNSLabelScope,
		func(ctx context.Context, obj uniqueObject) (string, bool, error) {
			held, err := r.VirtualCluster(ctx, obj.(*configurationv1alpha1.EventGatewayVirtualCluster))
			if err != nil || held == nil {
				return "", false, err
			}
			return held.DNSLabel, true, nil
		})
}

// checkEventGatewayName returns why the entity can't be sent: another entity
// of its kind of its gateway has its name.
func checkEventGatewayName[T uniqueObject](ctx context.Context, cl client.Client, r eventGatewayReader, obj T) error {
	k, ok := kindOf(namedKinds, obj)
	if !ok {
		return nil
	}
	return checkUniqueIn(ctx, cl, r, obj, k, eventgatewaycheck.NameScope, k)
}

// checkEventGatewayPolicyName returns why the policy can't be sent: another
// policy of its gateway, of any kind, has its name.
func checkEventGatewayPolicyName[T uniqueObject](ctx context.Context, cl client.Client, r eventGatewayReader, p T) error {
	k, ok := kindOf(policyKinds, p)
	if !ok {
		return nil
	}
	return checkUniqueIn(ctx, cl, r, p, k, eventgatewaycheck.PolicyNameScope, policyKinds...)
}

// checkUniqueIn returns why the object, of the kind, can't be sent: another
// object of its gateway, of the kinds, has its name.
func checkUniqueIn(
	ctx context.Context, cl client.Client, r eventGatewayReader, obj uniqueObject, k uniqueKind, scope string, kinds ...uniqueKind,
) error {
	self := k.claim(obj)
	if obj.GetGatewayID() == "" || self.value == "" {
		return nil
	}
	var claims []uniqueClaim
	for _, kind := range kinds {
		list := kind.list.DeepCopyObject().(client.ObjectList)
		if err := cl.List(ctx, list, client.MatchingFields{kind.field: obj.GetGatewayID()}); err != nil {
			return err
		}
		items, err := meta.ExtractList(list)
		if err != nil {
			return err
		}
		for _, item := range items {
			if other, ok := item.(uniqueObject); ok {
				claims = append(claims, kind.claim(other))
			}
		}
	}
	return checkUnique(ctx, cl, self, claims, scope, r.Name)
}

// uniqueKind is a kind of Event Gateway entity with a name Konnect wants
// unique among some entities of its gateway.
type uniqueKind struct {
	kind string
	// obj and list are an object and a list of the kind.
	obj  client.Object
	list client.ObjectList
	// field is the index field listing those of a Konnect gateway.
	field string
	// name returns the name of an object of the kind.
	name func(uniqueObject) string
	// held returns the name Konnect holds of an object of the kind, or false
	// when it holds none of it.
	held func(context.Context, sdkops.SDKWrapper, uniqueObject) (string, bool, error)
}

// uniqueKindOf returns the kind of T: list is a list of it, field the index
// field listing those of a Konnect gateway, name returns the name of one, and
// get what Konnect holds of it.
func uniqueKindOf[T uniqueObject, E any](
	list client.ObjectList, field string, name func(T) string, get func(context.Context, sdkops.SDKWrapper, T) (*E, error),
) uniqueKind {
	t := reflect.TypeFor[T]().Elem()
	return uniqueKind{
		kind:  t.Name(),
		obj:   reflect.New(t).Interface().(client.Object),
		list:  list,
		field: field,
		name:  func(obj uniqueObject) string { return name(obj.(T)) },
		held: func(ctx context.Context, sdk sdkops.SDKWrapper, obj uniqueObject) (string, bool, error) {
			return heldName(get(ctx, sdk, obj.(T)))
		},
	}
}

// claim returns the claim of the object, of the kind, on its name.
func (k uniqueKind) claim(obj uniqueObject) uniqueClaim {
	return uniqueClaim{obj: obj, kind: k.kind, value: k.name(obj)}
}

// kindOf returns the kind of the object among the kinds.
func kindOf(kinds []uniqueKind, obj client.Object) (uniqueKind, bool) {
	for _, k := range kinds {
		if reflect.TypeOf(k.obj) == reflect.TypeOf(obj) {
			return k, true
		}
	}
	return uniqueKind{}, false
}

// namedKinds are the kinds whose name Konnect wants unique among those of
// their kind of their gateway.
var namedKinds = []uniqueKind{
	uniqueKindOf(&configurationv1alpha1.EventGatewayBackendClusterList{}, index.IndexFieldEventGatewayBackendClusterOnKonnectGatewayID,
		func(o *configurationv1alpha1.EventGatewayBackendCluster) string { return string(o.Spec.APISpec.Name) },
		func(ctx context.Context, sdk sdkops.SDKWrapper, o *configurationv1alpha1.EventGatewayBackendCluster) (*sdkkonnectcomp.BackendCluster, error) {
			return getEventGatewayBackendCluster(ctx, sdk.GetEventGatewayBackendClustersSDK(), o)
		}),
	uniqueKindOf(&configurationv1alpha1.EventGatewayVirtualClusterList{}, index.IndexFieldEventGatewayVirtualClusterOnKonnectGatewayID,
		func(o *configurationv1alpha1.EventGatewayVirtualCluster) string { return string(o.Spec.APISpec.Name) },
		func(ctx context.Context, sdk sdkops.SDKWrapper, o *configurationv1alpha1.EventGatewayVirtualCluster) (*sdkkonnectcomp.VirtualCluster, error) {
			return getEventGatewayVirtualCluster(ctx, sdk.GetEventGatewayVirtualClustersSDK(), o)
		}),
	uniqueKindOf(&configurationv1alpha1.EventGatewayListenerList{}, index.IndexFieldEventGatewayListenerOnKonnectGatewayID,
		func(o *configurationv1alpha1.EventGatewayListener) string { return o.Spec.APISpec.Name },
		func(ctx context.Context, sdk sdkops.SDKWrapper, o *configurationv1alpha1.EventGatewayListener) (*sdkkonnectcomp.EventGatewayListener, error) {
			return getEventGatewayListener(ctx, sdk.GetEventGatewayListenersSDK(), o)
		}),
	uniqueKindOf(&configurationv1alpha1.EventGatewayStaticKeyList{}, index.IndexFieldEventGatewayStaticKeyOnKonnectGatewayID,
		func(o *configurationv1alpha1.EventGatewayStaticKey) string { return o.Spec.APISpec.Name },
		func(ctx context.Context, sdk sdkops.SDKWrapper, o *configurationv1alpha1.EventGatewayStaticKey) (*sdkkonnectcomp.EventGatewayStaticKey, error) {
			return getEventGatewayStaticKey(ctx, sdk.GetEventGatewayStaticKeysSDK(), o)
		}),
	uniqueKindOf(&configurationv1alpha1.EventGatewayTLSTrustBundleList{}, index.IndexFieldEventGatewayTLSTrustBundleOnKonnectGatewayID,
		func(o *configurationv1alpha1.EventGatewayTLSTrustBundle) string { return string(o.Spec.APISpec.Name) },
		func(ctx context.Context, sdk sdkops.SDKWrapper, o *configurationv1alpha1.EventGatewayTLSTrustBundle) (*sdkkonnectcomp.TLSTrustBundle, error) {
			return getEventGatewayTLSTrustBundle(ctx, sdk.GetEventGatewayTLSTrustBundlesSDK(), o)
		}),
	uniqueKindOf(&configurationv1alpha1.EventGatewaySchemaRegistryList{}, index.IndexFieldEventGatewaySchemaRegistryOnKonnectGatewayID,
		func(o *configurationv1alpha1.EventGatewaySchemaRegistry) string {
			return eventgatewaycheck.UnionName(o.Spec.APISpec)
		},
		func(ctx context.Context, sdk sdkops.SDKWrapper, o *configurationv1alpha1.EventGatewaySchemaRegistry) (*sdkkonnectcomp.SchemaRegistry, error) {
			return getEventGatewaySchemaRegistry(ctx, sdk.GetEventGatewaySchemaRegistriesSDK(), o)
		}),
}

// policyKinds are the kinds of policies, whose name Konnect wants unique
// among every policy of their gateway.
var policyKinds = []uniqueKind{
	uniqueKindOf(&configurationv1alpha1.EventGatewayVirtualClusterPolicyList{}, index.IndexFieldEventGatewayVirtualClusterPolicyOnKonnectGatewayID,
		func(o *configurationv1alpha1.EventGatewayVirtualClusterPolicy) string {
			return eventgatewaycheck.UnionName(o.Spec.APISpec)
		},
		func(ctx context.Context, sdk sdkops.SDKWrapper, o *configurationv1alpha1.EventGatewayVirtualClusterPolicy) (*sdkkonnectcomp.EventGatewayPolicy, error) {
			return getEventGatewayVirtualClusterPolicy(ctx, sdk.GetEventGatewayVirtualClusterPoliciesSDK(), o)
		}),
	uniqueKindOf(&configurationv1alpha1.EventGatewayVirtualClusterProducePolicyList{}, index.IndexFieldEventGatewayVirtualClusterProducePolicyOnKonnectGatewayID,
		func(o *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy) string {
			return eventgatewaycheck.UnionName(o.Spec.APISpec)
		},
		func(ctx context.Context, sdk sdkops.SDKWrapper, o *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy) (*sdkkonnectcomp.EventGatewayPolicy, error) {
			return getEventGatewayVirtualClusterProducePolicy(ctx, sdk.GetEventGatewayVirtualClusterProducePoliciesSDK(), o)
		}),
	uniqueKindOf(&configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyList{}, index.IndexFieldEventGatewayVirtualClusterConsumePolicyOnKonnectGatewayID,
		func(o *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy) string {
			return eventgatewaycheck.UnionName(o.Spec.APISpec)
		},
		func(ctx context.Context, sdk sdkops.SDKWrapper, o *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy) (*sdkkonnectcomp.EventGatewayPolicy, error) {
			return getEventGatewayVirtualClusterConsumePolicy(ctx, sdk.GetEventGatewayVirtualClusterConsumePoliciesSDK(), o)
		}),
	uniqueKindOf(&configurationv1alpha1.EventGatewayListenerPolicyList{}, index.IndexFieldEventGatewayListenerPolicyOnKonnectGatewayID,
		func(o *configurationv1alpha1.EventGatewayListenerPolicy) string {
			return eventgatewaycheck.UnionName(o.Spec.APISpec)
		},
		func(ctx context.Context, sdk sdkops.SDKWrapper, o *configurationv1alpha1.EventGatewayListenerPolicy) (*sdkkonnectcomp.EventGatewayListenerPolicy, error) {
			return getEventGatewayListenerPolicy(ctx, sdk.GetEventGatewayListenerPoliciesSDK(), o)
		}),
}

// EventGatewayUniquePeers returns, for an Event Gateway kind with a name
// Konnect wants unique among some entities of its gateway, an object of each
// kind whose name it is compared with, and a list of its kind with the index
// field listing those of a Konnect gateway; nil for another kind.
func EventGatewayUniquePeers(obj client.Object) (peers []client.Object, list client.ObjectList, field string) {
	k, ok := kindOf(namedKinds, obj)
	peerKinds := []uniqueKind{k}
	if !ok {
		if k, ok = kindOf(policyKinds, obj); !ok {
			return nil, nil, ""
		}
		peerKinds = policyKinds
	}
	for _, p := range peerKinds {
		peers = append(peers, p.obj.DeepCopyObject().(client.Object))
	}
	return peers, k.list.DeepCopyObject().(client.ObjectList), k.field
}

// Name returns the name Konnect holds of the entity, or false when it holds
// none of it.
func (r sdkReader) Name(ctx context.Context, obj uniqueObject) (string, bool, error) {
	k, ok := kindOf(slices.Concat(namedKinds, policyKinds), obj)
	if !ok {
		return "", false, fmt.Errorf("%T has no unique name", obj)
	}
	return k.held(ctx, r.sdk, obj)
}

// heldName returns the name of the entity Konnect holds, or false when it
// holds none of it.
func heldName[E any](held *E, err error) (string, bool, error) {
	if err != nil || held == nil {
		return "", false, err
	}
	switch held := any(held).(type) {
	case interface{ GetName() string }:
		return held.GetName(), true, nil
	case interface{ GetName() *string }:
		return ptr.Deref(held.GetName(), ""), true, nil
	default:
		return "", true, fmt.Errorf("the name of %T is unknown", held)
	}
}
