package ops

import (
	"context"
	"errors"
	"hash/fnv"
	"slices"
	"sync"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	sdkops "github.com/kong/kong-operator/v2/controller/konnect/ops/sdk"
	"github.com/kong/kong-operator/v2/internal/utils/eventgatewaycheck"
	"github.com/kong/kong-operator/v2/internal/utils/index"
)

// Konnect stores some Event Gateway entities that keg can't run, and refuses
// others that gw-admin stores: an Event Gateway entity is checked before it
// is sent, on Konnect as on an OnPremEventGateway (see eventgatewaycheck).
// Its certificates, keys and CAs must be PEM. A virtual cluster letting
// clients in anonymously needs a backend cluster allowing it, and an ACL
// policy a virtual cluster enforcing ACLs. Of the two objects such a rule
// spans, the one that changed since Konnect holds it isn't sent, decided as
// on an OnPremEventGateway (see eventgatewaycheck.AnonymousLoser): each one is
// checked against the other. The object not sent is checked again when the
// other one changes (see the watches of the Konnect reconcilers), and at each
// sync.
//
// Konnect refuses an ACL policy on a virtual cluster with aclMode
// passthrough, and the switch of a virtual cluster to passthrough while it
// holds one: the ACL rule only tells which object isn't sent. Konnect accepts
// an anonymous virtual cluster on a backend cluster disallowing it, which keg
// refuses with the whole configuration: the operator is what keeps Konnect
// from holding the two. Both rules decide on what Konnect holds of the two
// objects, as on an OnPremEventGateway on what was sent: known from the spec
// of an object Programmed for its generation, read from Konnect otherwise,
// only for a pair a rule could apply to. Each object of the anonymous rule is
// checked and sent holding the lock of the backend cluster, so that the two
// aren't both sent, each one checked against the other as it was before.

// EventGatewayNotSentError tells why an Event Gateway entity isn't sent to
// Konnect.
type EventGatewayNotSentError struct {
	Message string
}

func (e EventGatewayNotSentError) Error() string {
	return e.Message
}

// IsNotSent tells whether the error is the one of an Event Gateway entity not
// sent to Konnect.
func IsNotSent(err error) bool {
	_, ok := errors.AsType[EventGatewayNotSentError](err)
	return ok
}

// sendChecked sends the object with send, if it has no more labels than
// Konnect takes (see checkLabelCount) and check finds it can be sent.
func sendChecked[T client.Object](
	ctx context.Context, cl client.Client, obj T, check func(context.Context, client.Client, T) error, send func() error,
) error {
	if err := checkLabelCount(obj); err != nil {
		return err
	}
	err := check(ctx, cl, obj)
	switch {
	case err == nil:
		return send()
	case IsNotSent(err):
		return err
	default:
		return eventGatewayCheckError{err: err}
	}
}

// eventGatewayCheckError tells the check of an Event Gateway entity failed,
// reading the cluster: nothing was sent to Konnect, and it is checked again.
type eventGatewayCheckError struct {
	err error
}

func (e eventGatewayCheckError) Error() string {
	return "failed to check whether it can be sent: " + e.err.Error()
}

func (e eventGatewayCheckError) Unwrap() error {
	return e.err
}

// isCheckFailed tells whether the error is the one of a failed check of an
// Event Gateway entity.
func isCheckFailed(err error) bool {
	_, ok := errors.AsType[eventGatewayCheckError](err)
	return ok
}

// notSent returns err, when set, as the reason an object isn't sent.
func notSent(err error) error {
	if err == nil {
		return nil
	}
	return EventGatewayNotSentError{Message: err.Error()}
}

// The certificates, keys and CAs are checked in the request the generated
// create or update builds and sends, which holds the values of the Secrets the
// object reads (see checkRequest in crd-from-oas/config.yaml).

func checkEventGatewayTLSTrustBundleCreateRequest(req *sdkkonnectcomp.CreateTLSTrustBundleRequest) error {
	return notSent(eventgatewaycheck.TLSTrustBundle(req))
}

func checkEventGatewayTLSTrustBundleUpdateRequest(req *sdkkonnectops.UpdateEventGatewayTLSTrustBundleRequest) error {
	return notSent(eventgatewaycheck.TLSTrustBundle(req.UpdateTLSTrustBundleRequest))
}

func checkEventGatewayBackendClusterCreateRequest(req *sdkkonnectcomp.CreateBackendClusterRequest) error {
	return notSent(eventgatewaycheck.BackendCluster(req))
}

func checkEventGatewayBackendClusterUpdateRequest(req *sdkkonnectcomp.UpdateBackendClusterRequest) error {
	return notSent(eventgatewaycheck.BackendCluster(req))
}

func checkEventGatewayListenerPolicyCreateRequest(req *sdkkonnectops.CreateEventGatewayListenerPolicyRequest) error {
	return notSent(eventgatewaycheck.ListenerPolicy(req.EventGatewayListenerPolicyCreate))
}

func checkEventGatewayListenerPolicyUpdateRequest(req *sdkkonnectops.UpdateEventGatewayListenerPolicyRequest) error {
	return notSent(eventgatewaycheck.ListenerPolicy(req.EventGatewayListenerPolicyUpdate))
}

// What Konnect holds of a backend cluster or a virtual cluster is known
// without reading it when the object is Programmed for its generation: its
// spec. Otherwise, e.g. an edit not sent yet, or one not sent as it breaks a
// rule, it is read from Konnect, only for a pair the anonymous or the ACL
// rule could apply to: never on the path of an object breaking no rule.

// eventGatewayReader reads what Konnect holds of an entity (see the
// generated get functions).
type eventGatewayReader interface {
	BackendCluster(ctx context.Context, bc *configurationv1alpha1.EventGatewayBackendCluster) (*sdkkonnectcomp.BackendCluster, error)
	VirtualCluster(ctx context.Context, vc *configurationv1alpha1.EventGatewayVirtualCluster) (*sdkkonnectcomp.VirtualCluster, error)
	Name(ctx context.Context, obj uniqueObject) (string, bool, error)
}

// withReader returns the check running each of the checks in order, up to the
// first error, reading what Konnect holds through r.
func withReader[T any](
	r eventGatewayReader, checks ...func(context.Context, client.Client, eventGatewayReader, T) error,
) func(context.Context, client.Client, T) error {
	bound := make([]func(context.Context, client.Client, T) error, 0, len(checks))
	for _, check := range checks {
		bound = append(bound, func(ctx context.Context, cl client.Client, obj T) error { return check(ctx, cl, r, obj) })
	}
	return checkAll(bound...)
}

// checkAll returns the check running each of the checks in order, up to the
// first error.
func checkAll[T any](checks ...func(context.Context, client.Client, T) error) func(context.Context, client.Client, T) error {
	return func(ctx context.Context, cl client.Client, obj T) error {
		for _, check := range checks {
			if err := check(ctx, cl, obj); err != nil {
				return err
			}
		}
		return nil
	}
}

// sdkReader reads from Konnect through the SDK.
type sdkReader struct {
	sdk sdkops.SDKWrapper
}

// BackendCluster returns what Konnect holds of the backend cluster, or nil.
func (r sdkReader) BackendCluster(
	ctx context.Context, bc *configurationv1alpha1.EventGatewayBackendCluster,
) (*sdkkonnectcomp.BackendCluster, error) {
	return getEventGatewayBackendCluster(ctx, r.sdk.GetEventGatewayBackendClustersSDK(), bc)
}

// VirtualCluster returns what Konnect holds of the virtual cluster, or nil.
func (r sdkReader) VirtualCluster(
	ctx context.Context, vc *configurationv1alpha1.EventGatewayVirtualCluster,
) (*sdkkonnectcomp.VirtualCluster, error) {
	return getEventGatewayVirtualCluster(ctx, r.sdk.GetEventGatewayVirtualClustersSDK(), vc)
}

// heldDisallowsAnonymous tells whether Konnect holds the backend cluster not
// allowing virtual clusters letting clients in anonymously; false when it
// holds none of it.
func heldDisallowsAnonymous(ctx context.Context, r eventGatewayReader, bc *configurationv1alpha1.EventGatewayBackendCluster) (bool, error) {
	if bc.GetKonnectID() == "" {
		return false, nil
	}
	if isProgrammedForCurrentGeneration(bc) {
		return !eventgatewaycheck.AllowsAnonymous(bc), nil
	}
	held, err := r.BackendCluster(ctx, bc)
	if err != nil || held == nil {
		return false, err
	}
	return !ptr.Deref(held.InsecureAllowAnonymousVirtualClusterAuth, false), nil
}

// heldVirtualCluster returns what Konnect holds of the virtual cluster, read
// only when it isn't Programmed for its generation, through spec otherwise,
// or nil when it holds none of it.
func heldVirtualCluster[V any](
	ctx context.Context, r eventGatewayReader, vc *configurationv1alpha1.EventGatewayVirtualCluster,
	spec func() V, read func(*sdkkonnectcomp.VirtualCluster) V,
) (*V, error) {
	switch {
	case vc.GetKonnectID() == "":
		return nil, nil
	case isProgrammedForCurrentGeneration(vc):
		v := spec()
		return &v, nil
	}
	held, err := r.VirtualCluster(ctx, vc)
	if err != nil || held == nil {
		return nil, err
	}
	v := read(held)
	return &v, nil
}

// heldAnonymous tells whether Konnect holds the virtual cluster letting
// clients in anonymously; false when it holds none of it.
func heldAnonymous(ctx context.Context, r eventGatewayReader, vc *configurationv1alpha1.EventGatewayVirtualCluster) (bool, error) {
	held, err := heldVirtualCluster(ctx, r, vc,
		func() bool { return eventgatewaycheck.AuthenticatesAnonymously(vc) },
		func(held *sdkkonnectcomp.VirtualCluster) bool {
			return slices.ContainsFunc(held.Authentication, func(a sdkkonnectcomp.VirtualClusterAuthenticationSensitiveDataAwareScheme) bool {
				return a.VirtualClusterAuthenticationAnonymous != nil
			})
		})
	return held != nil && *held, err
}

// heldPassthrough tells whether Konnect holds the virtual cluster with
// aclMode passthrough; false when it holds none of it.
func heldPassthrough(ctx context.Context, r eventGatewayReader, vc *configurationv1alpha1.EventGatewayVirtualCluster) (bool, error) {
	held, err := heldVirtualCluster(ctx, r, vc,
		func() bool { return eventgatewaycheck.IsPassthrough(vc) },
		func(held *sdkkonnectcomp.VirtualCluster) bool {
			return held.ACLMode == sdkkonnectcomp.VirtualClusterACLModePassthrough
		})
	return held != nil && *held, err
}

// listBy lists into list, whose items are items, the objects whose index
// field has the key, by namespace and name.
func listBy[T any, PT interface {
	*T
	client.Object
}](ctx context.Context, cl client.Client, list client.ObjectList, items *[]T, field, key string) ([]PT, error) {
	if err := cl.List(ctx, list, client.MatchingFields{field: key}); err != nil {
		return nil, err
	}
	return byName[T, PT](*items), nil
}

// checkEventGatewayBackendCluster returns why the backend cluster can't be
// sent: it switches to disallow virtual clusters letting clients in
// anonymously while Konnect holds one of it doing so. When the virtual
// cluster does so in its spec too, the backend cluster is the one that
// changed (see eventgatewaycheck.AnonymousLoser); otherwise the virtual
// cluster switches away from it, and the backend cluster waits for it to be
// sent. Held disallowing already, it is sent: that changes nothing of the
// rule, and a virtual cluster breaking it is the one not sent.
func checkEventGatewayBackendCluster(
	ctx context.Context, cl client.Client, r eventGatewayReader, bc *configurationv1alpha1.EventGatewayBackendCluster,
) error {
	if eventgatewaycheck.AllowsAnonymous(bc) || bc.GetKonnectID() == "" || isProgrammedForCurrentGeneration(bc) {
		return nil
	}
	var list configurationv1alpha1.EventGatewayVirtualClusterList
	vcs, err := listBy[configurationv1alpha1.EventGatewayVirtualCluster](ctx, cl, &list, &list.Items,
		index.IndexFieldEventGatewayVirtualClusterOnKonnectBackendClusterID, bc.GetKonnectID())
	if err != nil {
		return err
	}
	// Konnect may hold a virtual cluster letting clients in anonymously only
	// when its spec does, or when it isn't Programmed for its generation.
	vcs = slices.DeleteFunc(vcs, func(vc *configurationv1alpha1.EventGatewayVirtualCluster) bool {
		return vc.GetKonnectID() == "" ||
			(isProgrammedForCurrentGeneration(vc) && !eventgatewaycheck.AuthenticatesAnonymously(vc))
	})
	if len(vcs) == 0 {
		return nil
	}
	disallowing, err := heldDisallowsAnonymous(ctx, r, bc)
	if err != nil || disallowing {
		return err
	}
	for _, vc := range vcs {
		anonymous, err := heldAnonymous(ctx, r, vc)
		switch {
		case err != nil:
			return err
		case !anonymous:
		case eventgatewaycheck.AuthenticatesAnonymously(vc):
			return EventGatewayNotSentError{Message: eventgatewaycheck.DisallowsAnonymous(nameOf(bc, "EventGatewayVirtualCluster", vc))}
		default:
			return EventGatewayNotSentError{Message: disallowsAnonymousStillHeld(nameOf(bc, "EventGatewayVirtualCluster", vc))}
		}
	}
	return nil
}

// disallowsAnonymousStillHeld tells why a backend cluster switching to
// disallow anonymous virtual clusters waits for virtualCluster, which
// switches away from letting clients in anonymously, to be sent.
func disallowsAnonymousStillHeld(virtualCluster string) string {
	return "it doesn't allow virtual clusters letting clients in anonymously " +
		"(spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth), and Konnect still holds " + virtualCluster +
		" doing so: it is sent once Konnect holds " + virtualCluster + " as it is now"
}

// allowsAnonymousStillHeld tells why a virtual cluster letting clients in
// anonymously waits for its backend cluster, which switches to allow it, to
// be sent.
func allowsAnonymousStillHeld(backendCluster string) string {
	return "it lets clients in anonymously, and Konnect still holds its backend cluster, " + backendCluster +
		", not allowing it (spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth): it is sent once Konnect holds " +
		backendCluster + " as it is now"
}

// The anonymous rule is checked and sent holding the lock of the backend
// cluster: a backend cluster checked against a virtual cluster, and the
// virtual cluster against the backend cluster, both as they were before the
// other was sent, would both be sent, and Konnect would hold the two. A
// fixed set of locks, one picked by the Konnect ID of the backend cluster,
// keeps them from growing with the backend clusters.
var anonymousRuleLocks [64]sync.Mutex

// withAnonymousRuleLock runs fn holding the lock of the backend cluster in
// Konnect as backendClusterID; with none, Konnect holds no virtual cluster of
// it, and fn runs without a lock.
func withAnonymousRuleLock(backendClusterID string, fn func() error) error {
	if backendClusterID == "" {
		return fn()
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(backendClusterID))
	lock := &anonymousRuleLocks[h.Sum32()%uint32(len(anonymousRuleLocks))]
	lock.Lock()
	defer lock.Unlock()
	return fn()
}

// checkEventGatewayVirtualCluster returns why the virtual cluster can't be
// sent: it lets clients in anonymously, which its backend cluster doesn't
// allow, and is the one that changed (see eventgatewaycheck.AnonymousLoser),
// or which Konnect still holds its backend cluster not allowing while it
// switches to allow it; or it switched to leave ACLs to the backend cluster
// while Konnect holds an ACL policy of it (see eventgatewaycheck.ACLLoser).
func checkEventGatewayVirtualCluster(
	ctx context.Context, cl client.Client, r eventGatewayReader, vc *configurationv1alpha1.EventGatewayVirtualCluster,
) error {
	if eventgatewaycheck.AuthenticatesAnonymously(vc) && vc.GetEventGatewayBackendClusterID() != "" {
		var list configurationv1alpha1.EventGatewayBackendClusterList
		bcs, err := listBy[configurationv1alpha1.EventGatewayBackendCluster](ctx, cl, &list, &list.Items,
			index.IndexFieldEventGatewayBackendClusterOnKonnectID, vc.GetEventGatewayBackendClusterID())
		if err != nil {
			return err
		}
		for _, bc := range bcs {
			if err := checkAnonymousVirtualCluster(ctx, r, vc, bc); err != nil {
				return err
			}
		}
	}
	if !eventgatewaycheck.IsPassthrough(vc) || vc.GetKonnectID() == "" {
		return nil
	}
	var list configurationv1alpha1.EventGatewayVirtualClusterPolicyList
	policies, err := listBy[configurationv1alpha1.EventGatewayVirtualClusterPolicy](ctx, cl, &list, &list.Items,
		index.IndexFieldEventGatewayVirtualClusterPolicyOnKonnectVirtualClusterID, vc.GetKonnectID())
	if err != nil {
		return err
	}
	// The type of a policy can't change once in Konnect: Konnect holds an ACL
	// policy with a Konnect ID as an ACL policy, unchanged for the rule.
	policies = slices.DeleteFunc(policies, func(p *configurationv1alpha1.EventGatewayVirtualClusterPolicy) bool {
		return !eventgatewaycheck.IsACLPolicy(p) || p.GetKonnectID() == ""
	})
	if len(policies) == 0 {
		return nil
	}
	passthrough, err := heldPassthrough(ctx, r, vc)
	if err != nil {
		return err
	}
	if eventgatewaycheck.ACLLoser(!passthrough, false) == eventgatewaycheck.Parent {
		return EventGatewayNotSentError{Message: eventgatewaycheck.PassthroughWithACL(nameOf(vc, "EventGatewayVirtualClusterPolicy", policies[0]))}
	}
	return nil
}

// checkAnonymousVirtualCluster returns why the virtual cluster, letting
// clients in anonymously, can't be sent, of the backend cluster bc.
func checkAnonymousVirtualCluster(
	ctx context.Context, r eventGatewayReader,
	vc *configurationv1alpha1.EventGatewayVirtualCluster, bc *configurationv1alpha1.EventGatewayBackendCluster,
) error {
	if eventgatewaycheck.AllowsAnonymous(bc) {
		// Konnect may still hold it not allowing it, while it switches to.
		// Held as it is, the virtual cluster changes nothing of the rule.
		if isProgrammedForCurrentGeneration(vc) {
			return nil
		}
		disallowing, err := heldDisallowsAnonymous(ctx, r, bc)
		if err != nil {
			return err
		}
		if disallowing {
			return EventGatewayNotSentError{Message: allowsAnonymousStillHeld(nameOf(vc, "EventGatewayBackendCluster", bc))}
		}
		return nil
	}
	anonymous, err := heldAnonymous(ctx, r, vc)
	if err != nil {
		return err
	}
	bcChanged := false
	if anonymous {
		// Only then does it matter whether the backend cluster changed.
		disallowing, err := heldDisallowsAnonymous(ctx, r, bc)
		if err != nil {
			return err
		}
		bcChanged = !disallowing
	}
	if eventgatewaycheck.AnonymousLoser(bcChanged, !anonymous) == eventgatewaycheck.Child {
		return EventGatewayNotSentError{Message: eventgatewaycheck.AnonymousNotAllowed(nameOf(vc, "EventGatewayBackendCluster", bc))}
	}
	return nil
}

// checkEventGatewayVirtualClusterPolicy returns why the policy can't be sent:
// it is an ACL policy not in Konnect yet, and its virtual cluster leaves ACLs
// to the backend cluster. One in Konnect is held as an ACL policy, unchanged
// for the rule: the virtual cluster is the one that changed, or the two are
// held so, and keg enforces the policy (see eventgatewaycheck.ACLLoser).
func checkEventGatewayVirtualClusterPolicy(ctx context.Context, cl client.Client, p *configurationv1alpha1.EventGatewayVirtualClusterPolicy) error {
	if !eventgatewaycheck.IsACLPolicy(p) || p.GetVirtualClusterID() == "" || p.GetKonnectID() != "" {
		return nil
	}
	var list configurationv1alpha1.EventGatewayVirtualClusterList
	vcs, err := listBy[configurationv1alpha1.EventGatewayVirtualCluster](ctx, cl, &list, &list.Items,
		index.IndexFieldEventGatewayVirtualClusterOnKonnectID, p.GetVirtualClusterID())
	if err != nil {
		return err
	}
	for _, vc := range vcs {
		if eventgatewaycheck.IsPassthrough(vc) {
			return EventGatewayNotSentError{Message: eventgatewaycheck.ACLOnPassthrough(nameOf(p, "EventGatewayVirtualCluster", vc))}
		}
	}
	return nil
}

// byName returns a pointer to each item, by namespace and name (see
// eventgatewaycheck.ByKey).
func byName[T any, PT interface {
	*T
	client.Object
}](items []T) []PT {
	out := make([]PT, 0, len(items))
	for i := range items {
		out = append(out, PT(&items[i]))
	}
	return eventgatewaycheck.ByKey(out)
}
