package ops

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	kcfgkonnect "github.com/kong/kong-operator/v2/api/konnect"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/utils/index"
)

// labeled is the virtual cluster name, of the gateway gw-id, with the DNS
// label, created at the minute, in Konnect as name-id when inKonnect.
func labeled(t *testing.T, name, label string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayVirtualCluster {
	vc := fromYAML[configurationv1alpha1.EventGatewayVirtualCluster](t, `
metadata: {name: `+name+`, namespace: default}
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: bc}}
  apiSpec: {name: `+name+`, aclMode: enforce_on_gateway, authentication: [{type: anonymous}], dnsLabel: `+label+`}
`)
	vc.SetUID(types.UID(name))
	vc.SetCreationTimestamp(metav1.NewTime(time.Date(2026, 1, 1, 0, minute, 0, 0, time.UTC)))
	vc.SetEventGatewayBackendClusterID("bc-id")
	vc.SetGatewayID("gw-id")
	if inKonnect {
		vc.SetKonnectID(name + "-id")
		held(vc)
	}
	return vc
}

// notProgrammed makes the object not Programmed for its generation, for the
// reason, with the message.
func notProgrammed[T interface {
	client.Object
	SetConditions([]metav1.Condition)
}](obj T, reason, message string) T {
	obj.SetConditions([]metav1.Condition{{
		Type: konnectv1alpha1.KonnectEntityProgrammedConditionType, Status: metav1.ConditionFalse,
		Reason: reason, Message: message, ObservedGeneration: obj.GetGeneration(),
	}})
	return obj
}

// invalid makes the object Invalid for its generation, for another reason
// than a clash.
func invalid[T interface {
	client.Object
	SetConditions([]metav1.Condition)
}](obj T) T {
	return notProgrammed(obj, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, "its certificate is not PEM")
}

// holdsLabels returns a reader holding the virtual clusters by Konnect ID,
// with their DNS labels.
func holdsLabels(labels map[string]string) *fakeReader {
	r := &fakeReader{vcs: map[string]*sdkkonnectcomp.VirtualCluster{}}
	for id, label := range labels {
		r.vcs[id] = &sdkkonnectcomp.VirtualCluster{DNSLabel: label}
	}
	return r
}

// TestCheckEventGatewayVirtualClusterDNSLabel checks the DNS label goes to the
// virtual cluster Konnect holds with it, or else to the oldest claiming it,
// reading Konnect only for those claiming it not Programmed for their
// generation.
func TestCheckEventGatewayVirtualClusterDNSLabel(t *testing.T) {
	t.Parallel()
	message := func(owner string) string {
		return `its spec.apiSpec.dnsLabel "orders" is already the one of ` + owner
	}
	otherGateway := labeled(t, "elsewhere", "orders", 0, true)
	otherGateway.SetGatewayID("other-gw-id")
	otherNamespace := labeled(t, "other", "orders", 0, true)
	otherNamespace.SetNamespace("team-b")
	deleting := labeled(t, "old", "orders", 0, false)
	deleting.SetDeletionTimestamp(&metav1.Time{Time: time.Now()})
	deleting.SetFinalizers([]string{"test"})
	for _, tc := range []struct {
		name    string
		vc      *configurationv1alpha1.EventGatewayVirtualCluster
		others  []client.Object
		holds   *fakeReader
		message string
		reads   int
	}{
		{name: "alone", vc: labeled(t, "vc", "orders", 5, false)},
		{name: "another label", vc: labeled(t, "vc", "orders", 5, false), others: []client.Object{labeled(t, "old", "payments", 0, true)}},
		{name: "held by another one", vc: labeled(t, "vc", "orders", 0, false),
			others: []client.Object{labeled(t, "new", "orders", 5, true)}, message: message("EventGatewayVirtualCluster default/new")},
		{name: "claimed first by another one not in Konnect", vc: labeled(t, "vc", "orders", 5, false),
			others: []client.Object{labeled(t, "old", "orders", 0, false)}, message: message("EventGatewayVirtualCluster default/old")},
		{name: "claimed later by another one not in Konnect", vc: labeled(t, "vc", "orders", 0, false),
			others: []client.Object{labeled(t, "new", "orders", 5, false)}},
		{name: "claimed first by another one Invalid", vc: labeled(t, "vc", "orders", 5, false),
			others: []client.Object{invalid(labeled(t, "old", "orders", 0, false))}},
		// Both wait for the label, held by a third one gone since: the
		// oldest gets it, whichever is checked first.
		{name: "claimed first by another one left out for the label", vc: labeled(t, "vc", "orders", 5, false),
			others: []client.Object{notProgrammed(labeled(t, "old", "orders", 0, false), konnectv1alpha1.KonnectEntityProgrammedReasonInvalid,
				message("EventGatewayVirtualCluster default/gone"))},
			message: message("EventGatewayVirtualCluster default/old")},
		{name: "claimed first by another one left out for another label", vc: labeled(t, "vc", "orders", 5, false),
			others: []client.Object{notProgrammed(labeled(t, "old", "orders", 0, false), konnectv1alpha1.KonnectEntityProgrammedReasonInvalid,
				`its spec.apiSpec.dnsLabel "payments" is already the one of EventGatewayVirtualCluster default/gone`)}},
		{name: "claimed first by another one Konnect refused", vc: labeled(t, "vc", "orders", 5, false),
			others: []client.Object{notProgrammed(labeled(t, "old", "orders", 0, false), string(kcfgkonnect.KonnectEntitiesFailedToCreateReason),
				"failed to create: 400 Bad Request")}},
		{name: "claimed first by another one refused for an older generation", vc: labeled(t, "vc", "orders", 5, false),
			others: []client.Object{changed(notProgrammed(labeled(t, "old", "orders", 0, false), string(kcfgkonnect.KonnectEntitiesFailedToCreateReason),
				"failed to create: 400 Bad Request"))},
			message: message("EventGatewayVirtualCluster default/old")},
		{name: "claimed first by another one being deleted, never sent", vc: labeled(t, "vc", "orders", 5, false),
			others: []client.Object{deleting}},
		{name: "of another gateway", vc: labeled(t, "vc", "orders", 5, false), others: []client.Object{otherGateway}},
		{name: "held by one of another namespace", vc: labeled(t, "vc", "orders", 5, false),
			others: []client.Object{otherNamespace}, message: message("an EventGatewayVirtualCluster of another namespace")},
		{name: "held as it is", vc: labeled(t, "vc", "orders", 5, true), others: []client.Object{labeled(t, "old", "orders", 0, false)}},
		// Konnect holds the virtual cluster with the label, and its edit
		// isn't sent yet: the older one renamed to the label is the one left
		// out.
		{name: "edited, held with the label", vc: changed(labeled(t, "vc", "orders", 5, true)),
			others: []client.Object{changed(labeled(t, "old", "orders", 0, true))},
			holds:  holdsLabels(map[string]string{"vc-id": "orders", "old-id": "payments"}), reads: 1},
		{name: "renamed to the label another one is held with, edited", vc: changed(labeled(t, "vc", "orders", 0, true)),
			others: []client.Object{changed(labeled(t, "new", "orders", 5, true))},
			holds:  holdsLabels(map[string]string{"vc-id": "payments", "new-id": "orders"}), reads: 2,
			message: message("EventGatewayVirtualCluster default/new")},
		{name: "both renamed to the label, held with neither", vc: changed(labeled(t, "vc", "orders", 5, true)),
			others: []client.Object{changed(labeled(t, "old", "orders", 0, true))},
			holds:  holdsLabels(map[string]string{"vc-id": "payments", "old-id": "invoices"}), reads: 2,
			message: message("EventGatewayVirtualCluster default/old")},
		{name: "renamed, the other one held by none", vc: changed(labeled(t, "vc", "orders", 5, true)),
			others: []client.Object{changed(labeled(t, "old", "orders", 0, true))},
			holds:  holdsLabels(map[string]string{"vc-id": "payments"}), reads: 2,
			message: message("EventGatewayVirtualCluster default/old")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := tc.holds
			if r == nil {
				r = &fakeReader{}
			}
			err := checkEventGatewayVirtualClusterDNSLabel(t.Context(), newCheckClient(t, append(tc.others, tc.vc)...), r, tc.vc)
			assert.Len(t, r.reads, tc.reads, "the reads of Konnect")
			if tc.message == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorAs(t, err, new(EventGatewayNotSentError))
			assert.EqualError(t, err, tc.message)
		})
	}

	t.Run("a read that fails sends nothing, and is no reason not to send", func(t *testing.T) {
		t.Parallel()
		vc := changed(labeled(t, "vc", "orders", 5, true))
		r := &fakeReader{err: errors.New("konnect unavailable")}
		err := checkEventGatewayVirtualClusterDNSLabel(t.Context(),
			newCheckClient(t, vc, changed(labeled(t, "old", "orders", 0, true))), r, vc)
		require.EqualError(t, err, "konnect unavailable")
		assert.False(t, IsNotSent(err))
	})
}

// named returns the policy, of the gateway gw-id, with the name, created at
// the minute, in Konnect as its name with -id when inKonnect.
func named[T any, PT interface {
	*T
	uniqueObject
	SetConditions([]metav1.Condition)
	SetKonnectID(string)
	SetGatewayID(string)
}](t *testing.T, doc, objName string, minute int, inKonnect bool) PT {
	p := PT(fromYAML[T](t, doc))
	p.SetName(objName)
	p.SetNamespace("default")
	p.SetUID(types.UID(objName))
	p.SetCreationTimestamp(metav1.NewTime(time.Date(2026, 1, 1, 0, minute, 0, 0, time.UTC)))
	p.SetGatewayID("gw-id")
	if inKonnect {
		p.SetKonnectID(objName + "-id")
		held(p)
	}
	return p
}

func producePolicy(t *testing.T, objName, name string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy {
	return named[configurationv1alpha1.EventGatewayVirtualClusterProducePolicy](t, `
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: vc}}
  apiSpec: {type: modifyHeaders, modifyHeaders: {name: `+name+`, config: {actions: [{op: remove, remove: {key: x}}]}}}
`, objName, minute, inKonnect)
}

func consumePolicy(t *testing.T, objName, name string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy {
	return named[configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy](t, `
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: vc}}
  apiSpec: {type: modifyHeaders, modifyHeaders: {name: `+name+`, config: {actions: [{op: remove, remove: {key: x}}]}}}
`, objName, minute, inKonnect)
}

func listenerPolicy(t *testing.T, objName, name string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayListenerPolicy {
	return named[configurationv1alpha1.EventGatewayListenerPolicy](t, `
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: listener}}
  apiSpec: {type: forwardToVirtualCluster, forwardToVirtualCluster: {name: `+name+`, config: {type: sni, sni: {}}}}
`, objName, minute, inKonnect)
}

func clusterPolicy(t *testing.T, objName, name string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayVirtualClusterPolicy {
	return named[configurationv1alpha1.EventGatewayVirtualClusterPolicy](t, `
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: vc}}
  apiSpec: {type: acls, acls: {name: `+name+`, config: {rules: []}}}
`, objName, minute, inKonnect)
}

// TestCheckEventGatewayPolicyName checks the name of a policy goes to the
// policy of its gateway Konnect holds with it, or else to the oldest
// claiming it, whatever their kinds.
func TestCheckEventGatewayPolicyName(t *testing.T) {
	t.Parallel()
	message := func(owner string) string {
		return `its policy name "headers" is already the one of ` + owner
	}

	t.Run("held by a policy of another kind", func(t *testing.T) {
		t.Parallel()
		p := producePolicy(t, "produce", "headers", 0, false)
		err := checkEventGatewayPolicyName(t.Context(), newCheckClient(t, p, listenerPolicy(t, "forward", "headers", 5, true)), &fakeReader{}, p)
		require.ErrorAs(t, err, new(EventGatewayNotSentError))
		assert.EqualError(t, err, message("EventGatewayListenerPolicy default/forward"))
	})

	t.Run("claimed first by a policy of another kind, of another virtual cluster", func(t *testing.T) {
		t.Parallel()
		p := consumePolicy(t, "consume", "headers", 5, false)
		other := clusterPolicy(t, "acls", "headers", 0, false)
		other.SetVirtualClusterID("other-vc-id")
		err := checkEventGatewayPolicyName(t.Context(), newCheckClient(t, p, other), &fakeReader{}, p)
		require.ErrorAs(t, err, new(EventGatewayNotSentError))
		assert.EqualError(t, err, message("EventGatewayVirtualClusterPolicy default/acls"))
	})

	t.Run("claimed later by a policy of the same kind", func(t *testing.T) {
		t.Parallel()
		p := producePolicy(t, "produce", "headers", 0, false)
		require.NoError(t, checkEventGatewayPolicyName(t.Context(), newCheckClient(t, p, producePolicy(t, "new", "headers", 5, false)), &fakeReader{}, p))
	})

	t.Run("another name", func(t *testing.T) {
		t.Parallel()
		p := producePolicy(t, "produce", "other", 5, false)
		require.NoError(t, checkEventGatewayPolicyName(t.Context(), newCheckClient(t, p, consumePolicy(t, "consume", "headers", 0, true)), &fakeReader{}, p))
	})

	t.Run("edited, held with the name, while the older one renamed to it", func(t *testing.T) {
		t.Parallel()
		p := changed(producePolicy(t, "produce", "headers", 5, true))
		r := &fakeReader{names: map[string]string{"produce-id": "headers", "old-id": "other"}}
		err := checkEventGatewayPolicyName(t.Context(), newCheckClient(t, p, changed(consumePolicy(t, "old", "headers", 0, true))), r, p)
		require.NoError(t, err)
		assert.Equal(t, []string{"produce"}, r.reads, "only the policy itself is read")
	})

	t.Run("renamed to the name another one is held with, edited", func(t *testing.T) {
		t.Parallel()
		p := changed(producePolicy(t, "produce", "headers", 0, true))
		r := &fakeReader{names: map[string]string{"produce-id": "other", "new-id": "headers"}}
		err := checkEventGatewayPolicyName(t.Context(), newCheckClient(t, p, changed(listenerPolicy(t, "new", "headers", 5, true))), r, p)
		require.ErrorAs(t, err, new(EventGatewayNotSentError))
		assert.EqualError(t, err, message("EventGatewayListenerPolicy default/new"))
		assert.Equal(t, []string{"produce", "new"}, r.reads)
	})
}

func staticKey(t *testing.T, objName, name string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewayStaticKey {
	return named[configurationv1alpha1.EventGatewayStaticKey](t, `
spec:
  gatewayRef: {type: namespacedRef, namespacedRef: {name: gw}}
  apiSpec: {name: `+name+`, value: {type: inline, value: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=}}
`, objName, minute, inKonnect)
}

func schemaRegistry(t *testing.T, objName, name string, minute int, inKonnect bool) *configurationv1alpha1.EventGatewaySchemaRegistry {
	return named[configurationv1alpha1.EventGatewaySchemaRegistry](t, `
spec:
  gatewayRef: {type: namespacedRef, namespacedRef: {name: gw}}
  apiSpec: {type: confluent, confluent: {name: `+name+`, config: {schemaType: avro, endpoint: "http://registry:8081"}}}
`, objName, minute, inKonnect)
}

// TestCheckEventGatewayName checks the name of an entity goes to the entity
// of its kind of its gateway Konnect holds with it, or else to the oldest
// claiming it: one of another kind doesn't claim it.
func TestCheckEventGatewayName(t *testing.T) {
	t.Parallel()

	t.Run("held by another static key", func(t *testing.T) {
		t.Parallel()
		k := staticKey(t, "key", "orders", 0, false)
		err := checkEventGatewayName(t.Context(), newCheckClient(t, k, staticKey(t, "other", "orders", 5, true)), &fakeReader{}, k)
		require.ErrorAs(t, err, new(EventGatewayNotSentError))
		assert.EqualError(t, err, `its spec.apiSpec.name "orders" is already the one of EventGatewayStaticKey default/other`)
	})

	t.Run("claimed first by another schema registry", func(t *testing.T) {
		t.Parallel()
		sr := schemaRegistry(t, "registry", "orders", 5, false)
		err := checkEventGatewayName(t.Context(), newCheckClient(t, sr, schemaRegistry(t, "old", "orders", 0, false)), &fakeReader{}, sr)
		require.ErrorAs(t, err, new(EventGatewayNotSentError))
		assert.EqualError(t, err, `its spec.apiSpec.name "orders" is already the one of EventGatewaySchemaRegistry default/old`)
	})

	// Both were left out for the name of a third one, gone since: the
	// oldest gets it, whichever is checked first.
	t.Run("two left out for a name now free", func(t *testing.T) {
		t.Parallel()
		taken := `its spec.apiSpec.name "orders" is already the one of EventGatewayStaticKey default/gone`
		older := notProgrammed(staticKey(t, "older", "orders", 0, false), konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, taken)
		newer := notProgrammed(staticKey(t, "newer", "orders", 5, false), konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, taken)
		cl := newCheckClient(t, older, newer)
		require.NoError(t, checkEventGatewayName(t.Context(), cl, &fakeReader{}, older))
		err := checkEventGatewayName(t.Context(), cl, &fakeReader{}, newer)
		require.ErrorAs(t, err, new(EventGatewayNotSentError))
		assert.EqualError(t, err, `its spec.apiSpec.name "orders" is already the one of EventGatewayStaticKey default/older`)
	})

	t.Run("another schema registry with another name", func(t *testing.T) {
		t.Parallel()
		sr := schemaRegistry(t, "registry", "orders", 5, false)
		require.NoError(t, checkEventGatewayName(t.Context(), newCheckClient(t, sr, schemaRegistry(t, "other", "payments", 0, true)), &fakeReader{}, sr))
	})

	t.Run("another static key with another name", func(t *testing.T) {
		t.Parallel()
		k := staticKey(t, "key", "orders", 5, false)
		require.NoError(t, checkEventGatewayName(t.Context(), newCheckClient(t, k, staticKey(t, "other", "payments", 0, true)), &fakeReader{}, k))
	})

	t.Run("an entity of another kind with the name", func(t *testing.T) {
		t.Parallel()
		k := staticKey(t, "key", "orders", 5, false)
		require.NoError(t, checkEventGatewayName(t.Context(), newCheckClient(t, k, schemaRegistry(t, "registry", "orders", 0, true)), &fakeReader{}, k))
	})

	t.Run("renamed to the name another one is held with, edited", func(t *testing.T) {
		t.Parallel()
		vc := changed(labeled(t, "vc", "payments", 0, true))
		vc.Spec.APISpec.Name = "new"
		r := &fakeReader{names: map[string]string{"vc-id": "vc", "new-id": "new"}}
		err := checkEventGatewayName(t.Context(), newCheckClient(t, vc, changed(labeled(t, "new", "orders", 5, true))), r, vc)
		require.ErrorAs(t, err, new(EventGatewayNotSentError))
		assert.EqualError(t, err, `its spec.apiSpec.name "new" is already the one of EventGatewayVirtualCluster default/new`)
		assert.Equal(t, []string{"vc", "new"}, r.reads)
	})
}

// TestUniqueKindsAreIndexed checks each kind with a unique name is indexed by
// the Konnect ID of its gateway, with the index field it is listed by.
func TestUniqueKindsAreIndexed(t *testing.T) {
	t.Parallel()
	indexed := map[string]bool{}
	for _, opt := range slices.Concat(index.OptionsForEventGatewayKonnectGatewayIDs(), index.OptionsForEventGatewayListenerKonnectIDs()) {
		indexed[reflect.TypeOf(opt.Object).String()+"/"+opt.Field] = true
	}
	for _, k := range slices.Concat(namedKinds, policyKinds) {
		assert.True(t, indexed[reflect.TypeOf(k.obj).String()+"/"+k.field], "%s by %s", k.kind, k.field)
	}
}

// TestEventGatewayUniquePeers checks the kinds a name is compared with: its
// own kind, or every policy kind for a policy.
func TestEventGatewayUniquePeers(t *testing.T) {
	t.Parallel()
	kinds := func(objs []client.Object) []string {
		out := make([]string, 0, len(objs))
		for _, obj := range objs {
			out = append(out, reflect.TypeOf(obj).Elem().Name())
		}
		return out
	}

	peers, list, field := EventGatewayUniquePeers(&configurationv1alpha1.EventGatewayStaticKey{})
	assert.Equal(t, []string{"EventGatewayStaticKey"}, kinds(peers))
	assert.IsType(t, &configurationv1alpha1.EventGatewayStaticKeyList{}, list)
	assert.Equal(t, index.IndexFieldEventGatewayStaticKeyOnKonnectGatewayID, field)

	peers, list, field = EventGatewayUniquePeers(&configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy{})
	assert.Equal(t, []string{
		"EventGatewayVirtualClusterPolicy", "EventGatewayVirtualClusterProducePolicy",
		"EventGatewayVirtualClusterConsumePolicy", "EventGatewayListenerPolicy",
	}, kinds(peers))
	assert.IsType(t, &configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyList{}, list)
	assert.Equal(t, index.IndexFieldEventGatewayVirtualClusterConsumePolicyOnKonnectGatewayID, field)

	peers, list, field = EventGatewayUniquePeers(&configurationv1alpha1.KongService{})
	assert.Empty(t, peers)
	assert.Nil(t, list)
	assert.Empty(t, field)
}
