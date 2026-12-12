/*
Copyright 2026 Kong, Inc.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package onprem

import (
	"bytes"
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kcfgconsts "github.com/kong/kong-operator/v2/api/common/consts"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/internal/utils/crossnamespace"
	"github.com/kong/kong-operator/v2/internal/utils/index"
)

// configuration is what gw-admin must have for a gateway, built from the
// entities attached to the gateway: the entities and the data plane
// certificates it receives, and the entities left out, with the reason.
type configuration struct {
	// entities is sent with PUT .../entities.
	entities gwadminapi.GatewayEntitySet
	// certificates are sent one by one: they are not part of entities.
	certificates []dataPlaneCertificate
	// objects names the object each entity of entities comes from, by the
	// path of the entity in the configuration, e.g. backend_clusters.0, so
	// that an error gw-admin reports on a field can be traced back to the
	// object.
	objects map[string]string
	// included are the objects whose entity is in entities.
	included []entityStatus
	// excluded are the objects left out of the configuration, with the
	// reason.
	excluded []excludedEntity
	// pushedKey is entities as they are compared with the entities gw-admin
	// holds (see sameEntities), encoded once for every gw-admin pod.
	pushedKey []byte
	// orderedPolicies are the virtual clusters and listeners whose policies
	// a chain orders: their order must also be compared when checking
	// gw-admin for drift.
	orderedPolicies []uuid.UUID
	// orderedProducePolicies are the virtual clusters whose produce policies
	// a produce chain orders, independently of the cluster-level policies a
	// cluster chain orders on the same virtual cluster.
	orderedProducePolicies []uuid.UUID
	// orderedConsumePolicies orders only the consume list, independently of
	// other chains of the same virtual cluster.
	orderedConsumePolicies []uuid.UUID
	// invalidChains prevent pushing a partial document or falling back to
	// implicit ordering while an owning declaration cannot be fulfilled.
	invalidChains []string
	// previous holds the entities of the last configuration recorded for the
	// gateway, by the UID of their object, and built those of this one: an
	// entity reading a Secret that is gone is sent as it was last.
	previous, built map[types.UID]any
	// keyInputs holds, by the UID of their object, the fingerprints of the
	// static keys of the configuration (see staticKeyRequest).
	keyInputs map[types.UID]keyInputs
	// pushedKeyHashes holds, by id, the fingerprints of the values of the
	// static keys of the entities pushed (see withKeyInputs): those of this
	// configuration, an entity kept included, or, when it is blocked, those of
	// the last one that could be sent.
	pushedKeyHashes map[uuid.UUID]string
	// inputsHashes holds the fingerprints recorded that the cache may not
	// show yet, by the UID of their static key, or is nil (see
	// Reconciler.inputsHashes).
	inputsHashes *sync.Map
	// namespace is the namespace of the gateway. An entity of another
	// namespace belongs to the gateway only when KongReferenceGrants allow
	// its references up to the gateway (see parentNotGranted).
	namespace string
	// secretHint tells how to make a Secret visible to the operator, when
	// its Secret cache is filtered by a label.
	secretHint string
	// entitiesInUse are the entities the policies in the configuration reference
	// by object, with those policies: FinalizerInUse holds them.
	entitiesInUse map[reportedEntity][]reportedEntity
	// conflicts holds, by object (see ownerOf), why an object can't have its
	// unique values (see reserve).
	conflicts map[string]string
	// sent holds, by id, the entities of the last configuration of the
	// gateway that could be sent, the one it records (see lastGoodConfig), or
	// nil when it isn't known.
	sent map[uuid.UUID]any
	// sentListeners holds, by the id of each listener policy in sent, the id
	// of the listener it was sent under.
	sentListeners map[uuid.UUID]uuid.UUID
	// sentUnknown tells the gateway records a configuration whose entities
	// sent doesn't hold, e.g. after a restart of the operator, before it is
	// read back from a gw-admin pod: whether an entity was sent isn't known
	// (see wasSent).
	sentUnknown bool
	// parentsNotGranted holds, by "Kind namespace/name", why each object of
	// another namespace than its parent can't reference it, or "" (see
	// parentNotGranted).
	parentsNotGranted map[string]string
}

// uniqueKey is a value of an entity that no other entity of the gateway may
// have in the same scope: the name of an entity among the entities of its
// kind, as gw-admin requires, or a value across kinds, e.g. the name of a
// policy among every policy, as Konnect requires. Two entities clash when
// they have the same key.
type uniqueKey struct {
	// kind, when set, is the kind of the entities the value is unique among.
	kind string
	// scope names what the value is, e.g. "policy name".
	scope string
	value string
}

// uniqueValue is a unique value of an entity, as its kind returns it: its key,
// and, when set, the text messages show instead of the value of the key.
type uniqueValue struct {
	uniqueKey

	text string
}

// claimant is an object converted into its entity, with the unique values of
// its entity.
type claimant struct {
	// key names the object (see ownerOf).
	key  string
	kind string
	obj  client.Object
	// values are the unique values of its entity, and sent those of its
	// entity in the last configuration that could be sent.
	values, sent []uniqueKey
	// texts are what messages show for its values, by key (see
	// uniqueValue.text).
	texts map[uniqueKey]string
	// requires, when set, names its parent policy (see ownerOf): it is added
	// only along with it.
	requires string
}

// shown returns what messages show for a value of the claimant.
func (c claimant) shown(v uniqueKey) string {
	if text, ok := c.texts[v]; ok {
		return text
	}
	return v.value
}

// keysOf returns the keys of the values, and their texts by key.
func keysOf(values []uniqueValue) ([]uniqueKey, map[uniqueKey]string) {
	var texts map[uniqueKey]string
	out := make([]uniqueKey, 0, len(values))
	for _, v := range values {
		if v.text != "" {
			if texts == nil {
				texts = map[uniqueKey]string{}
			}
			texts[v.uniqueKey] = v.text
		}
		out = append(out, v.uniqueKey)
	}
	return out, texts
}

// ownerOf names an object as messages name it: its kind, namespace and name.
func ownerOf(kind string, obj client.Object) string {
	return kind + " " + client.ObjectKeyFromObject(obj).String()
}

// reserve decides which claimants have their unique values, recording in
// conflicts why each other one can't. A value goes to the claimant sent with
// it, or to each one when held together (see heldTogether), or else to the
// oldest claimant: an object taking a value later, e.g.
// created after, renamed or fixed, is the one left out, not the entity
// running with it. A claimant has all its values or none: one that can't have
// one of them, or whose parent policy is out, is out and claims none, so it
// doesn't keep another object from a value. One with a value of one of its
// parent policies, e.g. their name, is out from the start, whatever their
// age: it can't be in without them, and they can't have the value while it
// has it. Ties go to the claimant whose values all go to claimants having all
// theirs, so that a value is taken from a claimant out anyway rather than
// given to it.
func (c *configuration) reserve(claimants []claimant) {
	if c.conflicts == nil {
		c.conflicts = map[string]string{}
	}
	sorted := slices.Clone(claimants)
	slices.SortFunc(sorted, func(a, b claimant) int {
		return cmp.Or(byCreation(a.obj, b.obj), cmp.Compare(a.kind, b.kind))
	})
	active := make(map[string]bool, len(sorted))
	byKey := make(map[string]claimant, len(sorted))
	for _, cand := range sorted {
		active[cand.key] = true
		byKey[cand.key] = cand
	}
	for _, cand := range sorted {
		if parent, v, ok := sharedWithParent(cand, byKey); ok {
			active[cand.key] = false
			c.conflicts[cand.key] = fmt.Sprintf("its %s %q is the one of its parent policy %s", v.scope, cand.shown(v), parent)
		}
	}
	for {
		owners := map[uniqueKey]string{}
		// held are, by value held together, the claimants sent with it: each
		// keeps it (see heldTogether).
		held := map[uniqueKey]map[string]bool{}
		for _, sentFirst := range []bool{true, false} {
			for _, cand := range sorted {
				if !active[cand.key] {
					continue
				}
				for _, v := range cand.values {
					if sentFirst && heldTogether(v) && slices.Contains(cand.sent, v) {
						if held[v] == nil {
							held[v] = map[string]bool{}
						}
						held[v][cand.key] = true
					}
					if _, owned := owners[v]; owned || (sentFirst && !slices.Contains(cand.sent, v)) {
						continue
					}
					owners[v] = cand.key
				}
			}
		}
		// lost returns the first value of the claimant another one owns.
		lost := func(cand claimant) (uniqueKey, bool) {
			for _, v := range cand.values {
				if owners[v] != cand.key && !held[v][cand.key] {
					return v, true
				}
			}
			return uniqueKey{}, false
		}
		// settled tells the claimant has its values for good: it loses none,
		// and neither do its parent policies.
		var settled func(key string, seen map[string]bool) bool
		settled = func(key string, seen map[string]bool) bool {
			cand, ok := byKey[key]
			if !ok || !active[key] || seen[key] {
				return false
			}
			if _, loses := lost(cand); loses {
				return false
			}
			seen[key] = true
			return cand.requires == "" || settled(cand.requires, seen)
		}
		var out []claimant
		for _, cand := range sorted {
			if active[cand.key] && cand.requires != "" && !active[cand.requires] {
				// Out with its parent policy, which tells why.
				out = append(out, cand)
			}
		}
		if len(out) == 0 {
			// Those losing a value to a claimant that has its values for good
			// are out: whatever else goes, they can't have it.
			var losers []claimant
			for _, cand := range sorted {
				if !active[cand.key] {
					continue
				}
				if v, ok := lost(cand); ok {
					losers = append(losers, cand)
					if settled(owners[v], map[string]bool{}) {
						out = append(out, cand)
					}
				}
			}
			if len(out) == 0 {
				// Each loser loses only to claimants that lose too, e.g. two
				// that swapped their values: none can have its values.
				out = losers
			}
		}
		if len(out) == 0 {
			return
		}
		for _, cand := range out {
			active[cand.key] = false
			if v, ok := lost(cand); ok {
				c.conflicts[cand.key] = fmt.Sprintf("its %s %q is already the one of %s", v.scope, cand.shown(v), owners[v])
			}
		}
	}
}

// sharedWithParent returns a parent policy of the claimant, up its parents,
// that has one of its values, with the value: the claimant can't be in, as it
// needs that parent, which can't have the value while it has it.
func sharedWithParent(cand claimant, byKey map[string]claimant) (string, uniqueKey, bool) {
	seen := map[string]bool{cand.key: true}
	for key := cand.requires; key != "" && !seen[key]; key = byKey[key].requires {
		parent, ok := byKey[key]
		if !ok {
			break
		}
		for _, v := range cand.values {
			if slices.Contains(parent.values, v) {
				return key, v, true
			}
		}
		seen[key] = true
	}
	return "", uniqueKey{}, false
}

// wasSent tells whether the entity of the object was in the last
// configuration of the gateway that could be sent, or whether that isn't
// known (see sentUnknown).
func (c *configuration) wasSent(obj client.Object) bool {
	if c.sent == nil {
		return c.sentUnknown
	}
	_, ok := c.sent[sentID(obj)]
	return ok
}

// sentEntity returns the entity of the object in the last configuration of
// the gateway that could be sent, or nil.
func (c *configuration) sentEntity(obj client.Object) any {
	return c.sent[sentID(obj)]
}

// sentID returns the id of the entity of the object, or the zero id, which no
// entity has.
func sentID(obj client.Object) uuid.UUID {
	id, _ := entityIDOf(obj)
	return id
}

// sentEntities returns the entities of the configuration, by id, or nil when
// there is none.
func sentEntities(set *gwadminapi.GatewayEntitySet) map[uuid.UUID]any {
	if set == nil {
		return nil
	}
	sent := map[uuid.UUID]any{}
	for _, e := range set.BackendClusters {
		sent[e.Id] = e
	}
	for _, e := range set.TlsTrustBundles {
		sent[e.Id] = e
	}
	for _, e := range set.SchemaRegistries {
		sent[e.Id] = e
	}
	for _, e := range set.StaticKeys {
		sent[e.Id] = e
	}
	for _, e := range set.VirtualClusters {
		sent[e.Id] = e
		for _, p := range e.ClusterPolicies {
			sent[p.Id] = p
		}
		for _, p := range e.ConsumePolicies {
			sent[p.Id] = p
		}
		for _, p := range e.ProducePolicies {
			sent[p.Id] = p
		}
	}
	for _, e := range set.Listeners {
		sent[e.Id] = e
		for _, p := range e.Policies {
			sent[p.Id] = p
		}
	}
	return sent
}

// sentListenersOfPolicies returns, by the id of each listener policy of the
// configuration, the id of its listener, or nil when there is none.
func sentListenersOfPolicies(set *gwadminapi.GatewayEntitySet) map[uuid.UUID]uuid.UUID {
	if set == nil {
		return nil
	}
	listeners := map[uuid.UUID]uuid.UUID{}
	for _, l := range set.Listeners {
		for _, p := range l.Policies {
			listeners[p.Id] = l.Id
		}
	}
	return listeners
}

// policyNameScope is the scope of the names of the policies (see uniqueKey).
const policyNameScope = "policy name"

// policyName returns the name of a policy entity, as a unique value: Konnect
// refuses two policies of a gateway with the same name, whatever their kind or
// their virtual cluster or listener.
func policyName[E any](e E) []uniqueValue {
	value, err := jsonValue(e)
	if err != nil {
		return nil
	}
	fields, _ := value.(map[string]any)
	name, _ := fields["name"].(string)
	if name == "" {
		return nil
	}
	return []uniqueValue{{scope: policyNameScope, value: name}}
}

// entityObject is the object of an entity, which reports with its
// conditions whether it is in the configuration of its gateway.
type entityObject interface {
	client.Object
	GetConditions() []metav1.Condition
	SetConditions([]metav1.Condition)
}

// entityStatus is what the status of an object reports of its entity.
type entityStatus struct {
	obj entityObject
	// secretRefValid is the SecretRefValid condition of the object, which
	// tells whether the Secrets it reads resolve, or nil when it reads none.
	secretRefValid *metav1.Condition
	// kept tells the entity is sent as it was last, a Secret it reads being
	// unusable.
	kept       bool
	conditions []metav1.Condition
	// inputsHash and inputsApplied are, for a static key, the fingerprint to
	// record in its status and its CreateInputsApplied condition, or nil (see
	// keyInputsStatus).
	inputsHash    string
	inputsApplied *metav1.Condition
}

// dataPlaneCertificate is a data plane certificate of the gateway.
type dataPlaneCertificate struct {
	id   uuid.UUID
	key  client.ObjectKey
	body gwadminapi.UpsertEventGatewayDataPlaneCertificateRequestOnPrem
	obj  *configurationv1alpha1.EventGatewayDataPlaneCertificate
}

// excludedEntity is an object left out of the configuration of its gateway.
type excludedEntity struct {
	entityStatus

	reason  kcfgconsts.ConditionReason
	message string
	// blocks tells the object stops the configuration from being pushed:
	// left out, it would change what the gateway does, e.g. a policy no
	// longer applied (see configuration.blocked).
	blocks bool
	// conflict tells the object, never sent, is only left out as it, or a
	// parent of it, can't have a unique value (see leaveOutWithParent).
	conflict bool
	// notOfGateway tells the object doesn't belong to the gateway: no
	// KongReferenceGrant lets it reference its parent, it was never sent and
	// its name is taken, or it is under an object that doesn't belong to it
	// (see leaveOutWithParent). What it references isn't needed by the
	// gateway (see referencedHeldEntities).
	notOfGateway bool
}

// buildConfiguration builds the configuration of the gateway from the
// entities attached to it. An entity that can't be sent as it is left out,
// with a reason, and stops the configuration from being pushed unless it
// doesn't belong to it (see exclude, leaveOut and blocked), unless only a
// Secret it reads is gone or lacks the key read: it is then sent as it was in
// previous, the entities of the last configuration recorded for the gateway.
// The same entities, after the same configuration sent (see
// buildConfigurationAfter), always produce the same configuration: each
// entity has the UID and the creation time of its object. An error reading
// the cluster, other than an object that doesn't exist, is returned: leaving
// the entity out would delete it from gw-admin.
func buildConfiguration(
	ctx context.Context, cl client.Client, gateway *eventgatewayv1alpha1.OnPremEventGateway, secretHint string, previous map[types.UID]any,
) (configuration, error) {
	return buildConfigurationAfter(ctx, cl, gateway, secretHint, previous, nil)
}

// buildConfigurationAfter builds the configuration of the gateway, as
// buildConfiguration, after sent, the entities of the last configuration of
// the gateway that could be sent, the one it records, or nil when they aren't
// known: an entity sent keeps its unique values, and one that can't stops the
// push (see reserve and excludeConflict).
func buildConfigurationAfter(
	ctx context.Context, cl client.Client, gateway *eventgatewayv1alpha1.OnPremEventGateway, secretHint string, previous map[types.UID]any,
	sent *gwadminapi.GatewayEntitySet,
) (configuration, error) {
	return buildConfigurationWith(ctx, cl, gateway, secretHint, previous, sent, nil)
}

// buildConfigurationWith builds the configuration of the gateway, as
// buildConfigurationAfter does, with the fingerprints of static keys recorded
// that the cache may not show yet (see Reconciler.inputsHashes).
func buildConfigurationWith(
	ctx context.Context, cl client.Client, gateway *eventgatewayv1alpha1.OnPremEventGateway, secretHint string, previous map[types.UID]any,
	sent *gwadminapi.GatewayEntitySet, inputsHashes *sync.Map,
) (configuration, error) {
	cfg := configuration{
		namespace:     gateway.Namespace,
		secretHint:    secretHint,
		objects:       map[string]string{},
		entities:      noEntities(),
		previous:      previous,
		sent:          sentEntities(sent),
		sentListeners: sentListenersOfPolicies(sent),
		sentUnknown:   sent == nil && gateway.Status.ConfigRevision != 0,
		built:         map[types.UID]any{},
		keyInputs:     map[types.UID]keyInputs{},

		inputsHashes: inputsHashes,
	}
	backendClusters, err := cfg.addGatewayEntities(ctx, cl, gateway)
	if err != nil {
		return configuration{}, err
	}
	resolver := uidResolver{Client: cl, read: map[uuid.UUID]client.ObjectKey{}}
	virtualClusters, err := cfg.addVirtualClusters(ctx, resolver, backendClusters)
	if err != nil {
		return configuration{}, err
	}
	// The policies reference the entities added so far.
	targets := referenceTargetsOf(&cfg, resolver.read)
	vcPolicies, err := cfg.convertVirtualClusterPolicies(ctx, resolver, virtualClusters, targets)
	if err != nil {
		return configuration{}, err
	}
	listeners, listenerPolicies, err := cfg.addListeners(ctx, resolver, gateway, targets)
	if err != nil {
		return configuration{}, err
	}
	// A policy name belongs to one policy of the gateway, whatever its kind:
	// the names are reserved among every policy before any is added.
	cfg.reserve(slices.Concat(vcPolicies.claimants, listenerPolicies.claimants))
	if err := vcPolicies.add(); err != nil {
		return configuration{}, err
	}
	if err := cfg.addClusterPolicyChains(ctx, cl, virtualClusters); err != nil {
		return configuration{}, err
	}
	if err := cfg.addProducePolicyChains(ctx, cl, virtualClusters); err != nil {
		return configuration{}, err
	}
	if err := cfg.addConsumePolicyChains(ctx, cl, virtualClusters); err != nil {
		return configuration{}, err
	}
	if err := listenerPolicies.add(); err != nil {
		return configuration{}, err
	}
	if err := cfg.addListenerPolicyChains(ctx, cl, listeners); err != nil {
		return configuration{}, err
	}
	cfg.entitiesInUse = entitiesInUse(cfg.included, cfg.built)
	cfg.leaveOutDeletedUnreferenced()
	if err := cfg.addCertificates(ctx, cl, gateway); err != nil {
		return configuration{}, err
	}
	key, err := comparisonKeyFor(withGWAdminDefaults(cfg.entities), cfg.orderedPolicyLists())
	if err != nil {
		return configuration{}, fmt.Errorf("failed to encode the entities of the gateway: %w", err)
	}
	cfg.pushedKey = key
	return cfg, nil
}

// orderedPolicyLists returns the parents whose policy lists a chain orders, by
// kind of policy: cluster-level and listener policies together, as their ids
// are those of the parents, and produce and consume policies apart.
func (c *configuration) orderedPolicyLists() orderedPolicyLists {
	return orderedPolicyLists{
		clusterAndListener: c.orderedPolicies,
		produce:            c.orderedProducePolicies,
		consume:            c.orderedConsumePolicies,
	}
}

// entityKind is a kind of entity of the configuration.
type entityKind[PT entityObject, E any] struct {
	// kind is the kind of the objects, e.g. EventGatewayBackendCluster.
	kind string
	// request returns the Konnect SDK request of an object, reading what it
	// references with the client: its entity is converted from it.
	request func(context.Context, client.Client, PT) (any, error)
	// adjust, when set, adjusts the JSON payload of an entity, e.g. to
	// resolve its references. It is also applied to an entity kept from the
	// last configuration, so it must leave a payload it adjusted as it is.
	adjust func(map[string]any) error
	// name, when set, returns the name of an entity, which must be unique
	// among the entities of the kind.
	name func(E) string
	// unique, when set, returns the values of the entity of an object no
	// other entity of the gateway may have, whatever its kind (see
	// uniqueValue).
	unique func(PT, E) []uniqueValue
	// policy, when set, makes the name of the entity a policy name, unique
	// among every policy (see policyName).
	policy bool
	// uniqueSent, when set, returns those of the entity last sent for the
	// object instead of unique, e.g. when they depend on where it was sent.
	uniqueSent func(PT, E) []uniqueValue
	// prepare, when set, is given the objects of the kind converted, with
	// their entities, before their unique values are taken, e.g. for values
	// that depend on the other entities of the kind.
	prepare func([]PT, []E)
	// list returns the path of the list of the configuration the entity of
	// an object is added to, e.g. backend_clusters, and the list.
	list func(PT) (string, *[]E)
}

// in returns the list of an entityKind whose entities all go to the list at
// the path.
func in[PT entityObject, E any](path string, entities *[]E) func(PT) (string, *[]E) {
	return func(PT) (string, *[]E) { return path, entities }
}

// addAttached lists into list, whose items are items, the objects of a kind
// attached to the gateway, by the index field of the kind by gateway, and
// adds their entities. It returns the objects as parents.
func addAttached[T any, PT interface {
	*T
	entityObject
}, E any](
	ctx context.Context, c *configuration, cl client.Client, gateway *eventgatewayv1alpha1.OnPremEventGateway,
	list client.ObjectList, items *[]T, field string, k entityKind[PT, E],
) (parents, error) {
	if err := cl.List(ctx, list, client.MatchingFields{field: client.ObjectKeyFromObject(gateway).String()}); err != nil {
		return parents{}, fmt.Errorf("failed to list the %ss of the gateway: %w", k.kind, err)
	}
	objs := live[T, PT](*items)
	index, err := addEntities(ctx, c, cl, objs, k)
	if err != nil {
		return parents{}, err
	}
	p := parents{kind: k.kind, typ: reflect.TypeFor[PT](), index: index}
	for _, obj := range objs {
		p.keys = append(p.keys, client.ObjectKeyFromObject(obj))
	}
	return p, nil
}

// live returns a pointer to a copy of each item not being deleted: an object
// being deleted is left out of the configuration without a reason, it is
// going away, unless FinalizerInUse holds it while policies use it, which only
// goes for the kinds it can hold.
func live[T any, PT interface {
	*T
	entityObject
}](items []T) []PT {
	objs := make([]PT, 0, len(items))
	for _, item := range items {
		if obj := PT(&item); isLive(obj) {
			objs = append(objs, obj)
		}
	}
	return objs
}

// isLive tells whether the object can be in the configuration: it isn't being
// deleted, or FinalizerInUse holds it (see live).
func isLive(obj client.Object) bool {
	return obj.GetDeletionTimestamp().IsZero() || (isHeldKind(reflect.TypeOf(obj)) && controllerutil.ContainsFinalizer(obj, FinalizerInUse))
}

// uniqueValues returns the unique values of the entity of an object of the
// kind: its name among the entities of the kind, and those unique returns.
func (k entityKind[PT, E]) uniqueValues(obj PT, e E) []uniqueValue {
	var values []uniqueValue
	if k.name != nil {
		values = append(values, uniqueValue{kind: k.kind, scope: "spec.apiSpec.name", value: k.name(e)})
	}
	if k.policy {
		values = append(values, policyName(e)...)
	}
	if k.unique != nil {
		values = append(values, k.unique(obj, e)...)
	}
	return values
}

// pendingEntity is an object converted into its entity, to add once the unique
// values are reserved (see reserve).
type pendingEntity[PT entityObject, E any] struct {
	obj  PT
	conv converted[E]
	// ok tells it converted. Otherwise, excluded tells why it is left out,
	// recorded once it is added: one whose parent policy isn't added goes
	// along with its parent instead (see excludeOrphans).
	ok       bool
	excluded []excludedEntity
}

// convertEntities converts the objects into their entities, from the oldest.
func convertEntities[PT entityObject, E any](ctx context.Context, c *configuration, cl client.Client, objs []PT, k entityKind[PT, E]) ([]pendingEntity[PT, E], error) {
	objs = slices.Clone(objs)
	slices.SortFunc(objs, byCreation[PT])
	pending := make([]pendingEntity[PT, E], 0, len(objs))
	for _, obj := range objs {
		before := len(c.excluded)
		conv, ok, err := convertObject[PT, E](ctx, c, cl, obj, k.kind, k.request, k.adjust)
		if err != nil {
			return nil, err
		}
		pending = append(pending, pendingEntity[PT, E]{obj: obj, conv: conv, ok: ok, excluded: slices.Clone(c.excluded[before:])})
		c.excluded = c.excluded[:before]
	}
	return pending, nil
}

// claimantsOf returns the objects converted as claimants of the unique values
// of their entities. parentOf, when set, returns the parent policy of an
// object, of its own kind.
func claimantsOf[PT entityObject, E any](c *configuration, pending []pendingEntity[PT, E], k entityKind[PT, E], parentOf func(PT) (client.ObjectKey, bool)) []claimant {
	if k.prepare != nil {
		var objs []PT
		var entities []E
		for _, p := range pending {
			if p.ok {
				objs = append(objs, p.obj)
				entities = append(entities, p.conv.entity)
			}
		}
		k.prepare(objs, entities)
	}
	claimants := make([]claimant, 0, len(pending))
	for _, p := range pending {
		if !p.ok {
			continue
		}
		next := claimant{key: ownerOf(k.kind, p.obj), kind: k.kind, obj: p.obj}
		next.values, next.texts = keysOf(k.uniqueValues(p.obj, p.conv.entity))
		if last, ok := c.sentEntity(p.obj).(E); ok {
			sentKind := k
			if k.uniqueSent != nil {
				sentKind.unique = k.uniqueSent
			}
			next.sent, _ = keysOf(sentKind.uniqueValues(p.obj, last))
		}
		if parentOf != nil {
			if parent, ok := parentOf(p.obj); ok {
				next.requires = k.kind + " " + parent.String()
			}
		}
		claimants = append(claimants, next)
	}
	return claimants
}

// addPending adds the entities of the objects converted, but those that can't
// have their unique values (see reserve), and returns the index of the entity
// of each object added in its list.
func addPending[PT entityObject, E any](c *configuration, pending []pendingEntity[PT, E], k entityKind[PT, E]) map[client.ObjectKey]int {
	index := map[client.ObjectKey]int{}
	for _, p := range pending {
		c.excluded = append(c.excluded, p.excluded...)
		if !p.ok {
			continue
		}
		if message := c.conflicts[ownerOf(k.kind, p.obj)]; message != "" {
			c.excludeConflict(p.conv.status, message)
			continue
		}
		path, entities := k.list(p.obj)
		index[client.ObjectKeyFromObject(p.obj)] = len(*entities)
		c.record(fmt.Sprintf("%s.%d", path, len(*entities)), k.kind, p.conv.status, p.conv.entity)
		*entities = append(*entities, p.conv.entity)
	}
	return index
}

// addEntities adds the entities of the objects, from the oldest, and returns
// the index of the entity of each object added in its list. An entity can't
// have a unique value another one has (see reserve and excludeConflict).
func addEntities[PT entityObject, E any](ctx context.Context, c *configuration, cl client.Client, objs []PT, k entityKind[PT, E]) (map[client.ObjectKey]int, error) {
	pending, err := convertEntities(ctx, c, cl, objs, k)
	if err != nil {
		return nil, err
	}
	c.reserve(claimantsOf(c, pending, k, nil))
	return addPending(c, pending, k), nil
}

// parents are the objects of a kind other entities are the children of. A
// child is in the configuration only when its parent is.
type parents struct {
	kind string
	// typ is the type of the parents, e.g. *EventGatewayVirtualCluster.
	typ reflect.Type
	// keys are every parent of the gateway, in the configuration or not.
	keys []client.ObjectKey
	// index is the index of each parent in the configuration in its list.
	index map[client.ObjectKey]int
}

// childrenOf lists into list, whose items are items, the objects whose
// parent, by the index field, is one of the parents. It returns those whose
// parent is in the configuration, with the index of their parent, and the
// keys of every object live returns, whether its parent is in the
// configuration or not.
func childrenOf[T any, PT interface {
	*T
	entityObject
}](
	ctx context.Context, c *configuration, cl client.Client, list client.ObjectList, items *[]T, field string, p parents,
) ([]PT, map[client.ObjectKey]int, []client.ObjectKey, error) {
	var (
		children    []PT
		keys        []client.ObjectKey
		parentIndex = map[client.ObjectKey]int{}
	)
	for _, parent := range p.keys {
		if err := cl.List(ctx, list, client.MatchingFields{field: parent.String()}); err != nil {
			return nil, nil, nil, fmt.Errorf("failed to list %T by %s: %w", list, field, err)
		}
		for _, child := range live[T, PT](*items) {
			key := client.ObjectKeyFromObject(child)
			keys = append(keys, key)
			// An object of another namespace no KongReferenceGrant lets
			// reference its parent doesn't belong to the gateway, whatever it
			// references: it is only left out, before its parent policy, if
			// any, is looked at, so that it can't hold back the configuration
			// of a gateway it may not belong to.
			message, err := c.parentNotGranted(ctx, cl, child, reflect.TypeOf(child).Elem().Name())
			if err != nil {
				return nil, nil, nil, err
			}
			if message != "" {
				c.leaveOutNotPermitted(entityStatus{obj: child}, message)
				continue
			}
			i, ok := p.index[parent]
			if !ok {
				// The parent is left out, and tells why: whether it holds back
				// the configuration is up to it (see leaveOutWithParent).
				c.leaveOutWithParent(child, p.typ, parent, fmt.Sprintf("its %s %s isn't in the configuration", p.kind, parent))
				continue
			}
			parentIndex[key] = i
			children = append(children, child)
		}
	}
	return children, parentIndex, keys, nil
}

// policyGroup are policies converted into their entities, to add once their
// names are reserved among every policy of the gateway (see reserve).
type policyGroup struct {
	claimants []claimant
	adds      []func() error
}

// join adds policies of a kind to the group.
func (g *policyGroup) join(claimants []claimant, add func() error) {
	g.claimants = append(g.claimants, claimants...)
	g.adds = append(g.adds, add)
}

// add adds the policies of the group.
func (g policyGroup) add() error {
	for _, add := range g.adds {
		if err := add(); err != nil {
			return err
		}
	}
	return nil
}

// convertChildren converts the objects of a kind whose parent, by the index
// field, is one of the parents, listed into list, whose items are items, and
// returns them as claimants, with the function adding them. listOf returns the
// path and the list of the entities of the children of the parent at an index
// in its list, e.g. listeners.0.policies. A child of its own kind, of the
// parent parentOf returns when set, is added after its parent.
func convertChildren[T any, PT interface {
	*T
	entityObject
}, E any](
	ctx context.Context, c *configuration, cl client.Client, p parents, list client.ObjectList, items *[]T, field string,
	listOf func(parent int) (string, *[]E), parentOf func(PT) (client.ObjectKey, bool), k entityKind[PT, E],
) ([]claimant, func() error, error) {
	children, parentIndex, _, err := childrenOf[T, PT](ctx, c, cl, list, items, field, p)
	if err != nil {
		return nil, nil, err
	}
	k.list = func(obj PT) (string, *[]E) { return listOf(parentIndex[client.ObjectKeyFromObject(obj)]) }
	pending, err := convertEntities(ctx, c, cl, children, k)
	if err != nil {
		return nil, nil, err
	}
	// A parent policy must be attached to the same entity, e.g. virtual
	// cluster, as its children: Konnect refuses a parent of another one.
	sameParent := func(child, parent client.ObjectKey) bool { return parentIndex[child] == parentIndex[parent] }
	return claimantsOf(c, pending, k, parentOf), func() error {
		return addParentsFirst(ctx, c, cl, pending, parentOf, sameParent, k)
	}, nil
}

// addParentsFirst adds the objects converted, a parent, of their own kind,
// before its children: each object without a parent, then its children, and so
// on, before the next object without a parent. A parent and its children thus
// stay contiguous, as gw-admin requires of a produce policy chain: a root
// inserted between a parent and its children is invalid. One whose parent
// isn't added, or is attached to another entity than it, sameParent telling,
// is left out. parentOf, when set, returns the parent of an object.
func addParentsFirst[PT entityObject, E any](
	ctx context.Context, c *configuration, cl client.Client, pending []pendingEntity[PT, E], parentOf func(PT) (client.ObjectKey, bool),
	sameParent func(child, parent client.ObjectKey) bool, k entityKind[PT, E],
) error {
	added := map[client.ObjectKey]int{}
	// add converts and adds one object.
	add := func(p pendingEntity[PT, E]) {
		maps.Copy(added, addPending(c, []pendingEntity[PT, E]{p}, k))
	}
	// addChildren adds the children of the object of key that are pending, each
	// followed by its own children, in the order of pending.
	var addChildren func(key client.ObjectKey)
	addChildren = func(key client.ObjectKey) {
		for {
			i := slices.IndexFunc(pending, func(p pendingEntity[PT, E]) bool {
				if parentOf == nil {
					return false
				}
				parent, ok := parentOf(p.obj)
				return ok && parent == key && sameParent(client.ObjectKeyFromObject(p.obj), parent)
			})
			if i < 0 {
				return
			}
			p := pending[i]
			pending = slices.Delete(pending, i, i+1)
			add(p)
			if _, ok := added[client.ObjectKeyFromObject(p.obj)]; ok {
				addChildren(client.ObjectKeyFromObject(p.obj))
			}
		}
	}
	for len(pending) > 0 {
		// ready is the first pending object that has no parent or whose parent
		// was added: a root, or a child whose parent precedes it.
		i := slices.IndexFunc(pending, func(p pendingEntity[PT, E]) bool {
			if parentOf == nil {
				return true
			}
			parent, ok := parentOf(p.obj)
			if !ok {
				return true
			}
			_, isAdded := added[parent]
			return isAdded && sameParent(client.ObjectKeyFromObject(p.obj), parent)
		})
		if i < 0 {
			orphans := make([]PT, 0, len(pending))
			for _, p := range pending {
				orphans = append(orphans, p.obj)
			}
			return excludeOrphans(ctx, c, cl, orphans, parentOf, added)
		}
		p := pending[i]
		pending = slices.Delete(pending, i, i+1)
		add(p)
		key := client.ObjectKeyFromObject(p.obj)
		if _, ok := added[key]; ok {
			addChildren(key)
		}
	}
	return nil
}

// excludeOrphans leaves out the objects whose parent, of their own kind, isn't
// in the configuration. One no KongReferenceGrant lets reference its parent, or
// another entity, in another namespace reports it, as when its parent is in
// the configuration, and stops the configuration from being pushed (see
// siblingsNotGranted). One whose parent is left out, directly or through its
// own parent, goes along with it: the parent tells why (see
// leaveOutWithParent). One whose parent doesn't exist, is being deleted, or is
// in a cycle of parents stops the configuration from being pushed: without its
// parent, it isn't applied, e.g. fields are no longer encrypted.
func excludeOrphans[PT entityObject](
	ctx context.Context, c *configuration, cl client.Client, objs []PT, parentOf func(PT) (client.ObjectKey, bool), added map[client.ObjectKey]int,
) error {
	pending := make([]PT, 0, len(objs))
	for _, obj := range objs {
		message, err := siblingsNotGranted(ctx, cl, obj)
		if err != nil {
			return err
		}
		if message != "" {
			c.exclude(entityStatus{obj: obj}, eventgatewayv1alpha1.OnPremEntityReferenceNotPermittedReason, message)
			continue
		}
		pending = append(pending, obj)
	}
	for changed := true; changed; {
		changed = false
		for i := 0; i < len(pending); i++ {
			obj := pending[i]
			parent, _ := parentOf(obj)
			if !c.isExcluded(reflect.TypeOf(obj), parent) {
				continue
			}
			c.leaveOutWithParent(obj, reflect.TypeOf(obj), parent, fmt.Sprintf("its parent policy %s isn't in the configuration", parent))
			pending = slices.Delete(pending, i, i+1)
			i--
			changed = true
		}
	}
	for _, obj := range pending {
		parent, _ := parentOf(obj)
		message := fmt.Sprintf("its parent policy %s doesn't exist, is being deleted, or is in a cycle of parent policies", parent)
		if _, ok := added[parent]; ok {
			message = fmt.Sprintf("its parent policy %s is attached to another virtual cluster", parent)
		}
		c.exclude(entityStatus{obj: obj}, eventgatewayv1alpha1.OnPremEntityInvalidReason, message)
	}
	return nil
}

// converted is an object converted into its entity.
type converted[E any] struct {
	entity E
	status entityStatus
}

// convertObject converts the object into its entity, from its Konnect SDK
// request, whose JSON payload adjust, when set, adjusts, e.g. to resolve its
// references. It leaves the object out, with the reason, when its UID is not a
// version 4 UUID, it references an object or reads a Secret of another
// namespace no KongReferenceGrant allows, or it can't be converted, unless
// only a Secret it reads is gone or lacks the key read: its entity is then the
// one of the last configuration built for the gateway. One being deleted whose
// value can't be sent (see sentAsPushedWhenDeletedError) is sent as it was in
// the last configuration sent. It returns false for an object left out, and an
// error when what it references can't be read, other than an object that
// doesn't exist.
func convertObject[PT entityObject, E any](
	ctx context.Context, c *configuration, cl client.Client, obj PT, kind string,
	request func(context.Context, client.Client, PT) (any, error), adjust func(map[string]any) error,
) (converted[E], bool, error) {
	conv := converted[E]{status: entityStatus{obj: obj}}
	refs := sensitiveDataSecretRefs(obj)
	setSecretRefValid := func(problem string) {
		if len(refs) > 0 {
			conv.status.secretRefValid = secretRefValidCondition(obj, problem)
		}
	}
	// Anyone may name the gateway from another namespace: an object no
	// KongReferenceGrant lets in doesn't belong to it, and is only left out,
	// whatever else is wrong with it.
	message, err := c.parentNotGranted(ctx, cl, obj, kind)
	if err != nil {
		return conv, false, err
	}
	if message != "" {
		c.leaveOutNotPermitted(conv.status, message)
		return conv, false, nil
	}
	id, message := c.entityID(obj)
	if message != "" {
		c.exclude(conv.status, eventgatewayv1alpha1.OnPremEntityInvalidReason, message)
		return conv, false, nil
	}
	message, err = siblingsNotGranted(ctx, cl, obj)
	if err != nil {
		return conv, false, err
	}
	if message != "" {
		if keepBeingDeleted(c, obj, id, adjust, &conv) {
			return conv, true, nil
		}
		c.exclude(conv.status, eventgatewayv1alpha1.OnPremEntityReferenceNotPermittedReason, message)
		return conv, false, nil
	}
	message, err = secretRefsNotGranted(ctx, cl, obj, refs, kind)
	if err != nil {
		return conv, false, err
	}
	if message != "" {
		if keepBeingDeleted(c, obj, id, adjust, &conv) {
			// As for an object left out: its Secrets aren't read.
			setSecretRefValid("The Secrets it reads aren't read: " + message)
			return conv, true, nil
		}
		c.exclude(conv.status, eventgatewayv1alpha1.OnPremEntityRefNotPermittedReason, message)
		return conv, false, nil
	}

	reader := &referenceReader{Client: cl, secrets: map[client.ObjectKey]*corev1.Secret{}}
	req, err := request(ctx, reader, obj)
	if err == nil {
		err = convertEntity(req, obj, id, &conv.entity, adjust)
	}
	if reader.err != nil && !apierrors.IsNotFound(reader.err) {
		return conv, false, fmt.Errorf("failed to read a reference of %s %s: %w", kind, client.ObjectKeyFromObject(obj), reader.err)
	}
	if err == nil {
		// A Secret key holding an empty value converts, but can't be sent.
		if problem := c.secretProblem(obj, refs, reader.secrets); problem != "" {
			err = errors.New(problem)
		}
	}
	if err == nil {
		setSecretRefValid("")
		return conv, true, nil
	}
	secretErr := c.secretProblem(obj, refs, reader.secrets)
	if secretErr == "" {
		if reader.readAll(obj, refs) {
			setSecretRefValid("")
		}
		if _, ok := errors.AsType[sentAsPushedWhenDeletedError](err); ok && keepSentBeingDeleted(c, obj, id, adjust, &conv) {
			return conv, true, nil
		}
		c.exclude(conv.status, eventgatewayv1alpha1.OnPremEntityInvalidReason, err.Error())
		return conv, false, nil
	}
	setSecretRefValid(secretErr)
	last, ok := c.previous[obj.GetUID()].(E)
	if !ok {
		c.exclude(conv.status, eventgatewayv1alpha1.OnPremEntityInvalidReason, secretErr)
		return conv, false, nil
	}
	// What the entity references may have changed since: it is adjusted
	// again, e.g. to check its references are still in the configuration.
	// Left out, it is still the last entity of the object, to be kept once
	// its references are back.
	if err := convertEntity(last, obj, id, &conv.entity, adjust); err != nil {
		c.built[obj.GetUID()] = last
		c.exclude(conv.status, eventgatewayv1alpha1.OnPremEntityInvalidReason, err.Error())
		return conv, false, nil
	}
	conv.status.kept = true
	return conv, true, nil
}

// sentAsPushedWhenDeletedError is the error of an object that can't be sent as it
// reads now, which is sent as it was in the last configuration sent while it
// is being deleted (see keepSentBeingDeleted). Only a static key returns it.
type sentAsPushedWhenDeletedError struct{ error }

// leaveOutDeletedUnreferenced stops an object being deleted that can't be
// sent from stopping the configuration from being pushed, once no object of
// the configuration references it. FinalizerInUse holds it (see isLive) for
// the policies of the last configuration sent: with none left referencing it,
// nothing needs it, and the configuration without it is the one that releases
// it. Stopping the push, it would keep the configuration sent, and so its
// finalizer, for good, e.g. a static key deleted along with the Secret it
// reads and the policies using it, as when their namespace is deleted. While
// an object still references it, it stops the push: what uses it is deleted or
// changed first.
func (c *configuration) leaveOutDeletedUnreferenced() {
	var referenced map[reportedEntity]bool
	for i, e := range c.excluded {
		if !e.blocks || e.obj.GetDeletionTimestamp().IsZero() {
			continue
		}
		if referenced == nil {
			referenced = c.referencedHeldEntities()
		}
		if !referenced[reportedEntityOf(e.obj)] {
			c.excluded[i].blocks = false
		}
	}
}

// referencedHeldEntities returns the entities FinalizerInUse can hold that
// the objects of the configuration, included or not, reference by object: a
// policy left out, e.g. as what it references can't be sent, still needs it. A
// virtual cluster references its backend cluster. An object left out and
// being deleted only needs what it references while an object that stays
// references it, directly or not: e.g. a virtual cluster deleted along with
// its backend cluster and the policies forwarding to it needs nothing, nor do
// objects being deleted that only reference each other. An object that stays
// counts even when it is left out along with its parent, e.g. a policy whose
// virtual cluster is being deleted: it still names what it uses, and is
// deleted or changed first. An object that isn't of the gateway, left out as
// no KongReferenceGrant lets it reference its parent, as its name is taken, or
// along with a parent that isn't of it, needs nothing of it either.
func (c *configuration) referencedHeldEntities() map[reportedEntity]bool {
	leaving, outsiders := map[reportedEntity]bool{}, map[reportedEntity]bool{}
	for _, e := range c.excluded {
		key := reportedEntityOf(e.obj)
		if !e.obj.GetDeletionTimestamp().IsZero() {
			leaving[key] = true
		}
		if e.notOfGateway {
			outsiders[key] = true
		}
	}
	objs := c.allObjects()
	referenced := map[reportedEntity]bool{}
	for grew := true; grew; {
		grew = false
		for _, obj := range objs {
			key := reportedEntityOf(obj)
			// An object leaving counts once one that counts references it.
			if outsiders[key] || (leaving[key] && !referenced[key]) {
				continue
			}
			refs := heldReferencesOf(obj)
			if backendCluster, ok := backendClusterRefOf(obj); ok {
				refs = append(refs, backendCluster)
			}
			for _, ref := range refs {
				// An object needs nothing of itself.
				if ref != key && !referenced[ref] {
					referenced[ref], grew = true, true
				}
			}
		}
	}
	return referenced
}

// keepBeingDeleted sets conv to the entity of an object being deleted, which
// FinalizerInUse holds for the policies of the last configuration sent, as it
// was in that configuration, and tells whether it did. Revoking a grant the
// object needs, e.g. deleting a namespace with its KongReferenceGrants, must
// not hold back its deletion, as against Konnect: excluded, it would stop the
// push that drops the policies using it, which alone releases it. The entity
// sent is the one gw-admin already has, so nothing the grant protects is read.
func keepBeingDeleted[E any](c *configuration, obj entityObject, id uuid.UUID, adjust func(map[string]any) error, conv *converted[E]) bool {
	if obj.GetDeletionTimestamp().IsZero() {
		return false
	}
	last, ok := c.previous[obj.GetUID()].(E)
	return ok && keepAs(last, obj, id, adjust, conv)
}

// keepSentBeingDeleted does as keepBeingDeleted for an object whose value
// can't be sent (see sentAsPushedWhenDeletedError). When no configuration of
// the gateway was built since the operator started, e.g. after a restart, it
// keeps the entity of the last configuration sent instead, as gw-admin returns
// it (see recoverLastConfig): left out, the object would stop the push that
// releases it. A static key gw-admin returns without a value keg takes isn't
// kept.
func keepSentBeingDeleted[E any](c *configuration, obj entityObject, id uuid.UUID, adjust func(map[string]any) error, conv *converted[E]) bool {
	if keepBeingDeleted(c, obj, id, adjust, conv) {
		return true
	}
	if obj.GetDeletionTimestamp().IsZero() {
		return false
	}
	if _, built := c.previous[obj.GetUID()]; built {
		return false
	}
	last, ok := c.sentEntity(obj).(E)
	if !ok {
		return false
	}
	if key, isKey := any(last).(gwadminapi.EventGatewayStaticKeyOnPrem); isKey && !isStaticKeyValue(key.Value) {
		return false
	}
	return keepAs(last, obj, id, adjust, conv)
}

// keepAs sets conv to last, the entity the object was sent as, adjusted
// again, and tells whether it did.
func keepAs[E any](last E, obj entityObject, id uuid.UUID, adjust func(map[string]any) error, conv *converted[E]) bool {
	if err := convertEntity(last, obj, id, &conv.entity, adjust); err != nil {
		return false
	}
	conv.status.kept = true
	return true
}

// allObjects returns the objects of the configuration, included or not.
func (c *configuration) allObjects() []entityObject {
	objs := make([]entityObject, 0, len(c.included)+len(c.excluded))
	for _, e := range c.included {
		objs = append(objs, e.obj)
	}
	for _, e := range c.excluded {
		objs = append(objs, e.obj)
	}
	return objs
}

// refreshResourceVersions sets the resource versions of the objects of the
// configuration patched since they were read, e.g. their finalizers (see
// holdEntities), so that their status is patched from them.
func (c *configuration) refreshResourceVersions(versions map[reportedEntity]string) {
	refresh := func(obj entityObject) {
		if version, ok := versions[reportedEntityOf(obj)]; ok {
			obj.SetResourceVersion(version)
		}
	}
	for _, e := range c.included {
		refresh(e.obj)
	}
	for _, e := range c.excluded {
		refresh(e.obj)
	}
}

// record records the object an entity of the configuration comes from, at
// the path of the entity, and includes the object in the configuration.
func (c *configuration) record(path, kind string, status entityStatus, entity any) {
	c.objects[path] = ownerOf(kind, status.obj)
	c.built[status.obj.GetUID()] = entity
	c.included = append(c.included, status)
}

// exclude leaves the object out of the configuration, with the reason, and
// stops the configuration from being pushed: the object can't be sent as it
// is, and pushing the configuration without it would change what the gateway
// does, e.g. drop a policy encrypting records. An object reading Secrets whose
// SecretRefValid condition isn't known yet reports that its Secrets aren't
// read.
func (c *configuration) exclude(status entityStatus, reason kcfgconsts.ConditionReason, message string) {
	c.addExcluded(status, reason, message, true)
}

// leaveOut leaves the object out of the configuration, with the reason,
// without stopping the configuration from being pushed: the object doesn't
// belong to it, e.g. it is in another namespace no KongReferenceGrant lets in,
// which must not hold back the gateway, it is left out along with its parent,
// which tells why, or it was never sent and conflicts with another (see
// excludeConflict).
func (c *configuration) leaveOut(status entityStatus, message string) {
	c.addExcluded(status, eventgatewayv1alpha1.OnPremEntityInvalidReason, message, false)
}

// excludeConflict leaves out an object with a unique value another object
// owns (see reserve). Only when its entity was sent does it stop the
// configuration from being pushed (see exclude): leaving it out would take it
// off the gateway. Never sent, it is only left out (see leaveOut): the gateway
// keeps running as it does, so anyone able to create an entity of the gateway
// can't hold back its configuration with a name taken already.
func (c *configuration) excludeConflict(status entityStatus, message string) {
	if c.wasSent(status.obj) {
		c.exclude(status, eventgatewayv1alpha1.OnPremEntityInvalidReason, message)
		return
	}
	c.leaveOutConflict(status, message)
}

// leaveOutConflict leaves out, like leaveOut, an object never sent that can't
// have a unique value, or whose parent can't (see excludeConflict).
func (c *configuration) leaveOutConflict(status entityStatus, message string) {
	c.leaveOut(status, message)
	c.excluded[len(c.excluded)-1].conflict = true
	c.excluded[len(c.excluded)-1].notOfGateway = true
}

// leaveOutWithParent leaves out, with the message, an object whose parent, of
// the type, is left out: the parent tells why. When the parent, never sent, is
// only left out as it, or its own parent, can't have a unique value, one that
// was sent stops the configuration from being pushed instead, as
// excludeConflict does: leaving it out would take it off the gateway. One never
// sent goes along with it, as only left out for a unique value. What is under
// an object that doesn't belong to the gateway doesn't belong to it either.
func (c *configuration) leaveOutWithParent(obj entityObject, parentType reflect.Type, parent client.ObjectKey, message string) {
	switch {
	case !c.leftOutConflict(parentType, parent):
		c.leaveOut(entityStatus{obj: obj}, message)
		c.excluded[len(c.excluded)-1].notOfGateway = c.leftOutNotOfGateway(parentType, parent)
	case c.wasSent(obj):
		c.exclude(entityStatus{obj: obj}, eventgatewayv1alpha1.OnPremEntityInvalidReason, message)
	default:
		c.leaveOutConflict(entityStatus{obj: obj}, message)
	}
}

// leftOutConflict tells the object is only left out as it, or a parent of it,
// can't have a unique value (see leaveOutConflict).
func (c *configuration) leftOutConflict(t reflect.Type, key client.ObjectKey) bool {
	return slices.ContainsFunc(c.excluded, func(e excludedEntity) bool {
		return e.conflict && reflect.TypeOf(e.obj) == t && client.ObjectKeyFromObject(e.obj) == key
	})
}

// leaveOutNotPermitted leaves out, like leaveOut, an object of another
// namespace no KongReferenceGrant lets reference its parent: it doesn't belong
// to the gateway.
func (c *configuration) leaveOutNotPermitted(status entityStatus, message string) {
	c.addExcluded(status, eventgatewayv1alpha1.OnPremEntityRefNotPermittedReason, message, false)
	c.excluded[len(c.excluded)-1].notOfGateway = true
}

// leftOutNotOfGateway tells the object is left out of the configuration as it
// doesn't belong to the gateway (see excludedEntity.notOfGateway).
func (c *configuration) leftOutNotOfGateway(t reflect.Type, key client.ObjectKey) bool {
	return slices.ContainsFunc(c.excluded, func(e excludedEntity) bool {
		return e.notOfGateway && reflect.TypeOf(e.obj) == t && client.ObjectKeyFromObject(e.obj) == key
	})
}

func (c *configuration) addExcluded(status entityStatus, reason kcfgconsts.ConditionReason, message string, blocks bool) {
	if status.secretRefValid == nil && len(sensitiveDataSecretRefs(status.obj)) > 0 {
		status.secretRefValid = secretRefValidCondition(status.obj, "The Secrets it reads aren't read: "+message)
	}
	c.excluded = append(c.excluded, excludedEntity{entityStatus: status, reason: reason, message: message, blocks: blocks})
}

// leftOutNotPermitted tells the object is left out of the configuration as it
// doesn't belong to the gateway: no KongReferenceGrant lets it reference its
// parent of another namespace (see leaveOutNotPermitted).
func (c *configuration) leftOutNotPermitted(t reflect.Type, key client.ObjectKey) bool {
	return slices.ContainsFunc(c.excluded, func(e excludedEntity) bool {
		return !e.blocks && e.reason == eventgatewayv1alpha1.OnPremEntityRefNotPermittedReason &&
			reflect.TypeOf(e.obj) == t && client.ObjectKeyFromObject(e.obj) == key
	})
}

// isExcluded tells the object is left out of the configuration.
func (c *configuration) isExcluded(t reflect.Type, key client.ObjectKey) bool {
	return slices.ContainsFunc(c.excluded, func(e excludedEntity) bool {
		return reflect.TypeOf(e.obj) == t && client.ObjectKeyFromObject(e.obj) == key
	})
}

// blocked returns why the configuration can't be pushed: the objects that
// can't be sent and stop it (see exclude), or nil.
func (c *configuration) blocked() error {
	var blocking []excludedEntity
	for _, e := range c.excluded {
		if e.blocks {
			blocking = append(blocking, e)
		}
	}
	if len(blocking) == 0 {
		return nil
	}
	return invalidEntitiesError{entities: blocking}
}

// invalidEntitiesError tells the configuration of a gateway isn't pushed:
// some of its entities can't be sent. gw-admin keeps the configuration it
// has.
type invalidEntitiesError struct {
	entities []excludedEntity
	// serving is the revision of the last configuration that could be sent,
	// pushed instead, or 0 when there is none.
	serving int64
}

func (e invalidEntitiesError) Error() string {
	problems := make([]string, 0, len(e.entities))
	for _, entity := range e.entities {
		problems = append(problems, fmt.Sprintf("%s %s: %s",
			reflect.TypeOf(entity.obj).Elem().Name(), client.ObjectKeyFromObject(entity.obj), entity.message))
	}
	slices.Sort(problems)
	keeps := "gw-admin keeps the one it has"
	if e.serving != 0 {
		keeps = fmt.Sprintf("gw-admin pods are pushed revision %d, the last that could be sent", e.serving)
	}
	return "The configuration isn't pushed, " + keeps + ": these entities can't be sent: " + strings.Join(problems, "; ")
}

// blockedPush returns why the configuration can't be pushed: entities that
// can't be sent (see blocked), or policy chains that can't be applied, or nil.
// Either way, the pods are pushed the gateway, its data plane certificates and
// the last configuration that could be sent, if any, rather than nothing: a
// gw-admin pod that lost them, e.g. restarted, gets them again.
func (c *configuration) blockedPush() error {
	// Both are told, the chains first: they give the reason of the
	// conditions of the gateway (see failureReason).
	var errs []error
	if len(c.invalidChains) > 0 {
		errs = append(errs, invalidPolicyChainsError{problems: c.invalidChains})
	}
	if err := c.blocked(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// servingOf returns the revision of the last configuration that could be
// sent, pushed in place of a configuration blocked, and whether the push is
// blocked at all (see blockedPush).
func servingOf(blocked error) (int64, bool) {
	if e, ok := errors.AsType[invalidEntitiesError](blocked); ok {
		return e.serving, true
	}
	if e, ok := errors.AsType[invalidPolicyChainsError](blocked); ok {
		return e.serving, true
	}
	return 0, false
}

// withServing returns the error of a blocked push, telling the revision of the
// last configuration that could be sent, pushed in its place.
func withServing(blocked error, revision int64) error {
	if joined, ok := blocked.(interface{ Unwrap() []error }); ok {
		errs := slices.Clone(joined.Unwrap())
		for i := range errs {
			errs[i] = withServing(errs[i], revision)
		}
		return errors.Join(errs...)
	}
	if e, ok := errors.AsType[invalidEntitiesError](blocked); ok {
		e.serving = revision
		return e
	}
	if e, ok := errors.AsType[invalidPolicyChainsError](blocked); ok {
		e.serving = revision
		return e
	}
	return blocked
}

// byCreation orders objects from the oldest to the newest, then by name and
// namespace: objects of several namespaces may share a name and a creation
// second, and come from the cache in any order.
func byCreation[PT client.Object](a, b PT) int {
	return cmp.Or(
		a.GetCreationTimestamp().Compare(b.GetCreationTimestamp().Time),
		cmp.Compare(a.GetName(), b.GetName()),
		cmp.Compare(a.GetNamespace(), b.GetNamespace()),
	)
}

// asEntities returns the entities held in lastEntities for a gateway, or nil.
func asEntities(v any) map[types.UID]any {
	entities, _ := v.(map[types.UID]any)
	return entities
}

// entityID returns the id of the entity in gw-admin (see entityIDOf), or why
// the entity is left out: its UID, its id, is not a version 4 UUID.
func (c *configuration) entityID(obj client.Object) (uuid.UUID, string) {
	id, ok := entityIDOf(obj)
	if !ok {
		return uuid.UUID{}, fmt.Sprintf("its UID %q is not a version 4 UUID", obj.GetUID())
	}
	return id, ""
}

// parentNotGranted returns why the object can't reference its parent, in
// another namespace, or "" when a KongReferenceGrant allows it or the parent
// is in its namespace. The grant of each reference, from the entity to its
// parent up to the gateway, is what lets an entity of another namespace into
// the configuration of the gateway: an object without it doesn't belong to the
// gateway, and is only left out, as anyone may name the gateway from another
// namespace, which must not hold back its configuration. It is checked once
// per object for the configuration.
func (c *configuration) parentNotGranted(ctx context.Context, cl client.Client, obj client.Object, kind string) (string, error) {
	entity, ok := obj.(entityWithParent)
	if !ok {
		return "", nil
	}
	ref := entity.GetParentRef()
	if ref.Type != commonv1alpha1.ObjectRefTypeNamespacedRef || ref.NamespacedRef == nil {
		return "", nil
	}
	parent := refKey(obj, ref.NamespacedRef.Namespace, ref.NamespacedRef.Name)
	if parent.Namespace == obj.GetNamespace() {
		return "", nil
	}
	self := ownerOf(kind, obj)
	if message, ok := c.parentsNotGranted[self]; ok {
		return message, nil
	}
	message, err := notGrantedMessage(crossnamespace.CheckKongReferenceGrantForResource(
		ctx, cl, obj.GetNamespace(), parent.Namespace, parent.Name,
		metav1.GroupVersionKind(configurationv1alpha1.GroupVersion.WithKind(kind)), metav1.GroupVersionKind(entity.GetParentGVK()),
	))
	if err != nil {
		return "", err
	}
	if c.parentsNotGranted == nil {
		c.parentsNotGranted = map[string]string{}
	}
	c.parentsNotGranted[self] = message
	return message, nil
}

// siblingsNotGranted returns why the object can't reference another entity
// than its parent, e.g. a schema registry or a parent policy, in another
// namespace, or "" when a KongReferenceGrant allows every such reference. The
// object belongs to the gateway: without the reference it can't be sent.
func siblingsNotGranted(ctx context.Context, cl client.Client, obj client.Object) (string, error) {
	return notGrantedMessage(crossnamespace.CheckSiblingReferences(ctx, cl, obj))
}

// notGrantedMessage returns why a reference isn't allowed, from the error of
// its KongReferenceGrant check, or "" without one. It returns the error when
// it isn't a reference not granted, e.g. the grants couldn't be read.
func notGrantedMessage(err error) (string, error) {
	if err == nil {
		return "", nil
	}
	notGranted, ok := errors.AsType[*crossnamespace.ReferenceNotGrantedError](err)
	if !ok {
		return "", err
	}
	return fmt.Sprintf("no KongReferenceGrant allows it to reference the %s %s/%s", notGranted.ToGVK.Kind, notGranted.ToNamespace, notGranted.ToName), nil
}

// secretRefsNotGranted returns why the object can't read a Secret of refs,
// the Secrets it reads, in another namespace, or "" when a
// KongReferenceGrant allows every such Secret.
func secretRefsNotGranted(
	ctx context.Context, cl client.Client, obj client.Object, refs []configurationv1alpha1.SensitiveDataSecretRef, kind string,
) (string, error) {
	from := metav1.GroupVersionKind(configurationv1alpha1.GroupVersion.WithKind(kind))
	secretGVK := metav1.GroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
	checked := map[client.ObjectKey]struct{}{}
	for _, ref := range refs {
		key := secretKey(obj, ref)
		if _, ok := checked[key]; ok || key.Namespace == obj.GetNamespace() {
			continue
		}
		checked[key] = struct{}{}
		err := crossnamespace.CheckKongReferenceGrantForResource(ctx, cl, obj.GetNamespace(), key.Namespace, key.Name, from, secretGVK)
		if crossnamespace.IsReferenceNotGranted(err) {
			return fmt.Sprintf("no KongReferenceGrant allows it to read the Secret %s", key), nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", nil
}

// secretProblem returns why a Secret of refs, the Secrets the object reads,
// can't be used, from the Secrets read to convert it: it doesn't exist, or
// lacks the key read.
func (c *configuration) secretProblem(obj client.Object, refs []configurationv1alpha1.SensitiveDataSecretRef, secrets map[client.ObjectKey]*corev1.Secret) string {
	for _, ref := range refs {
		key := secretKey(obj, ref)
		secret, read := secrets[key]
		if !read {
			continue
		}
		if secret == nil {
			return fmt.Sprintf("the Secret %s doesn't exist%s", key, c.secretHint)
		}
		value, ok := secret.Data[ref.Key]
		if !ok {
			return fmt.Sprintf("the Secret %s has no key %q", key, ref.Key)
		}
		if len(value) == 0 {
			// gw-admin refuses an empty secret value: it is a problem of the
			// Secret, which may be filled in later, not of the entity.
			return fmt.Sprintf("the key %q of the Secret %s is empty", ref.Key, key)
		}
	}
	return ""
}

// secretKey returns the key of the Secret the reference names.
func secretKey(obj client.Object, ref configurationv1alpha1.SensitiveDataSecretRef) client.ObjectKey {
	return refKey(obj, ref.Namespace, ref.Name)
}

// refKey returns the key of the object a reference of obj names, in the
// namespace of obj unless it names one.
func refKey(obj client.Object, namespace *string, name string) client.ObjectKey {
	key := client.ObjectKey{Namespace: obj.GetNamespace(), Name: name}
	if namespace != nil && *namespace != "" {
		key.Namespace = *namespace
	}
	return key
}

// sensitiveDataSecretRefs returns the Secrets the object reads through its
// sensitive data sources, if any.
func sensitiveDataSecretRefs(obj client.Object) []configurationv1alpha1.SensitiveDataSecretRef {
	withSecrets, ok := obj.(interface {
		GetSensitiveDataSecretRefs() []configurationv1alpha1.SensitiveDataSecretRef
	})
	if !ok {
		return nil
	}
	return withSecrets.GetSensitiveDataSecretRefs()
}

// referenceReader is the client an entity reads the objects it references
// with, e.g. its Secrets, when it is converted. It records the last error
// reading one, and the Secrets read, nil for one that doesn't exist, which
// tell why the conversion failed (see configuration.secretProblem).
type referenceReader struct {
	client.Client

	err     error
	secrets map[client.ObjectKey]*corev1.Secret
}

// Get reads the object, recording the error, or the Secret.
func (r *referenceReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	err := r.Client.Get(ctx, key, obj, opts...)
	if err != nil {
		r.err = err
	}
	if secret, ok := obj.(*corev1.Secret); ok && (err == nil || apierrors.IsNotFound(err)) {
		r.secrets[key] = nil
		if err == nil {
			r.secrets[key] = secret
		}
	}
	return err
}

// readAll tells every Secret of refs, the Secrets the object reads, was read.
func (r *referenceReader) readAll(obj client.Object, refs []configurationv1alpha1.SensitiveDataSecretRef) bool {
	for _, ref := range refs {
		if r.secrets[secretKey(obj, ref)] == nil {
			return false
		}
	}
	return true
}

// describeField names the object a field gw-admin reports comes from, e.g.
// "EventGatewayBackendCluster ns/name (backend_clusters.0.name)", or returns
// the field as it is when it comes from none.
func (c configuration) describeField(field string) string {
	// The entities are sent under entities, along with the version of the
	// configuration.
	for path := strings.TrimPrefix(field, "entities."); path != ""; {
		if object, ok := c.objects[path]; ok {
			return fmt.Sprintf("%s (%s)", object, field)
		}
		i := strings.LastIndex(path, ".")
		if i < 0 {
			break
		}
		path = path[:i]
	}
	return field
}

// convertEntity converts a Konnect SDK request into the gw-admin type of an
// entity, with the id and the creation time of its object. A field set to
// null is left out: it is how the SDK sends an unset optional field, which
// leaving it out means to gw-admin too. A field gw-admin doesn't know is
// refused, naming the field: dropped silently, it would change what the
// entity does, and gw-admin rejects the unknown properties it is sent anyway.
// adjust, when set, adjusts the JSON payload before it is decoded, e.g. to
// resolve its references: its error is the error of the conversion.
func convertEntity(from any, obj client.Object, id uuid.UUID, to any, adjust func(map[string]any) error) error {
	value, err := jsonValue(from)
	if err != nil {
		return fmt.Errorf("failed to convert %T: %w", from, err)
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("failed to convert %T: not a JSON object", from)
	}
	if adjust != nil {
		if err := adjust(fields); err != nil {
			return err
		}
	}
	fields["id"] = id.String()
	fields["created_at"] = createdAt(obj).Format(time.RFC3339)
	withoutNulls(fields)

	data, err := json.Marshal(fields)
	if err != nil {
		return fmt.Errorf("failed to convert %T: %w", from, err)
	}
	if err := json.Unmarshal(data, to); err != nil {
		return fmt.Errorf("failed to convert to %T: %w", to, err)
	}
	decoded, err := jsonValue(to)
	if err != nil {
		return fmt.Errorf("failed to convert to %T: %w", to, err)
	}
	if field := unknownField(fields, decoded, ""); field != "" {
		return fmt.Errorf("it sets the field %s, which gw-admin doesn't support", field)
	}
	return nil
}

// jsonValue returns the JSON representation of v as a generic value, numbers
// kept as they are.
func jsonValue(v any) (any, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var value any
	if err := d.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// unknownField returns the path of the first field of sent, e.g.
// tls.unknown, that decoded, the same JSON once decoded into the gw-admin
// type, doesn't have: a field the type doesn't know, which decoding drops.
// A field set to its zero value is not reported: the type may leave it out
// when empty, and leaving it out means the same. It relies on the gw-admin
// types encoding a field under the name they decode it from, as the
// generated types do.
func unknownField(sent, decoded any, path string) string {
	switch sent := sent.(type) {
	case map[string]any:
		decoded, _ := decoded.(map[string]any)
		for _, key := range slices.Sorted(maps.Keys(sent)) {
			field := key
			if path != "" {
				field = path + "." + key
			}
			child, ok := decoded[key]
			if !ok {
				if !isZero(sent[key]) {
					return field
				}
				continue
			}
			if f := unknownField(sent[key], child, field); f != "" {
				return f
			}
		}
	case []any:
		decoded, _ := decoded.([]any)
		for i := range min(len(sent), len(decoded)) {
			if f := unknownField(sent[i], decoded[i], path+"."+strconv.Itoa(i)); f != "" {
				return f
			}
		}
	}
	return ""
}

// isZero reports whether the JSON value is the zero value of its type.
func isZero(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case bool:
		return !v
	case string:
		return v == ""
	case json.Number:
		f, err := v.Float64()
		return err == nil && f == 0
	case map[string]any:
		return len(v) == 0
	case []any:
		return len(v) == 0
	}
	return false
}

// withoutNulls removes the object fields set to null from the JSON value, at
// any depth.
func withoutNulls(v any) {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			if child == nil {
				delete(v, k)
				continue
			}
			withoutNulls(child)
		}
	case []any:
		for _, child := range v {
			withoutNulls(child)
		}
	}
}

// addCertificates adds the data plane certificates attached to the gateway,
// from the oldest, or leaves them out with a reason. One being deleted is left
// out without a reason, it is going away: as any certificate the
// configuration doesn't hold, the push deletes it from gw-admin (see push).
func (c *configuration) addCertificates(ctx context.Context, cl client.Client, gateway *eventgatewayv1alpha1.OnPremEventGateway) error {
	var list configurationv1alpha1.EventGatewayDataPlaneCertificateList
	if err := cl.List(ctx, &list, client.MatchingFields{
		index.IndexFieldEventGatewayDataPlaneCertificateOnOnPremEventGatewayRef: client.ObjectKeyFromObject(gateway).String(),
	}); err != nil {
		return fmt.Errorf("failed to list the EventGatewayDataPlaneCertificates of the gateway: %w", err)
	}
	certificates := live[configurationv1alpha1.EventGatewayDataPlaneCertificate](list.Items)
	slices.SortFunc(certificates, byCreation)
	for _, cert := range certificates {
		if err := c.addCertificate(ctx, cl, cert); err != nil {
			return err
		}
	}
	return nil
}

// addCertificate adds a data plane certificate attached to the gateway, or
// leaves it out with a reason. One whose Secret is gone is left out, not kept
// as it was, as other entities are: gw-admin stops trusting it. No
// certificate is recorded in built, so previous never holds one.
func (c *configuration) addCertificate(ctx context.Context, cl client.Client, cert *configurationv1alpha1.EventGatewayDataPlaneCertificate) error {
	// A certificate left out doesn't hold back the configuration: gw-admin
	// only stops trusting it, which is how one is revoked, e.g. by deleting
	// its Secret.
	excluded := len(c.excluded)
	defer func() {
		for i := excluded; i < len(c.excluded); i++ {
			c.excluded[i].blocks = false
		}
	}()
	conv, ok, err := convertObject[*configurationv1alpha1.EventGatewayDataPlaneCertificate, certificateEntity](
		ctx, c, cl, cert, "EventGatewayDataPlaneCertificate",
		func(ctx context.Context, cl client.Client, cert *configurationv1alpha1.EventGatewayDataPlaneCertificate) (any, error) {
			return cert.ToCreateEventGatewayDataPlaneCertificateRequest(ctx, cl)
		},
		func(fields map[string]any) error {
			// gw-admin accepts any string as a certificate.
			certificate, _ := fields["certificate"].(string)
			return validateCertificates(certificate)
		})
	if err != nil || !ok {
		return err
	}
	// convertObject checked the UID is a version 4 UUID.
	id, _ := uidV4(cert)
	c.certificates = append(c.certificates, dataPlaneCertificate{
		id: id, key: client.ObjectKeyFromObject(cert), body: conv.entity.UpsertEventGatewayDataPlaneCertificateRequestOnPrem, obj: cert,
	})
	c.included = append(c.included, conv.status)
	return nil
}

// certificateEntity is a data plane certificate converted as an entity: the
// request registering it, and its id, which goes in the path of the request.
type certificateEntity struct {
	gwadminapi.UpsertEventGatewayDataPlaneCertificateRequestOnPrem

	ID string `json:"id"`
}

// validateCertificates checks that data holds at least one PEM certificate,
// and no PEM block of another type: text around the blocks is ignored.
func validateCertificates(data string) error {
	rest := []byte(data)
	var found int
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return fmt.Errorf("the certificate holds a PEM block of type %q", block.Type)
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return fmt.Errorf("the certificate is invalid: %w", err)
		}
		found++
	}
	if found == 0 {
		return errors.New("the certificate is not a PEM certificate")
	}
	return nil
}
