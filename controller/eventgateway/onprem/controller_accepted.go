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
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	log "github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	mgrconfig "github.com/kong/kong-operator/v2/modules/manager/config"
)

// The last configuration of a gateway gw-admin accepted is stored in a Secret
// of the operator namespace, one per gateway, written once a gw-admin pod
// holds the entities of a revision and none refuses them: a configuration a
// gw-admin pod refuses is never stored, so that every pod can be given the
// one stored. It is what the gateway keeps running while its configuration can't
// be pushed, as an entity of it can't be sent or gw-admin refuses it: a
// gw-admin pod that lost it, e.g. restarted, gets it again, whatever else
// restarted, the operator included. The gw-admin pods keep nothing across a
// restart, so nothing else holds it then.
//
// It is in the operator namespace as the entities carry what they read from
// Secrets of any namespace, e.g. the value of a static key. It is deleted with
// the gateway.
//
// The operator may stop once a pod accepted a revision and before it is
// stored: the Secret then holds the revision accepted before. When the
// configuration still builds, it is the revision the pods hold, and is stored
// then. Otherwise it is read back from a pod holding it, and stored, unless
// another pod holds another revision, and so may have refused it (see
// Reconciler.recoverAccepted). So is the newest revision a pod holds when
// nothing is stored. The pods holding the newer revision keep it
// either way, and a pod holding nothing is given the one stored (see
// podsRead).

const (
	// acceptedConfigKey is the key of the Secret holding the last
	// configuration accepted, gzipped.
	acceptedConfigKey = "config.json.gz"
	// acceptedConfigGatewayAnnotation names the gateway on the Secret.
	acceptedConfigGatewayAnnotation = "eventgateway.konghq.com/onpremeventgateway"
	// acceptedConfigLabel marks the Secrets holding a configuration accepted.
	acceptedConfigLabel = "eventgateway.konghq.com/accepted-configuration"
)

// maxAcceptedConfigSize is the most a Secret may hold of the configuration
// accepted: the limit of a Secret is 1MiB, the rest of the object included.
var maxAcceptedConfigSize = 1000 << 10

// maxDecodedAcceptedConfigSize is the most a configuration accepted is read
// as, once uncompressed: far more than one a Secret holds takes, and a bound
// on what a Secret that isn't one takes of memory.
const maxDecodedAcceptedConfigSize = 64 << 20

// acceptedConfig is the last configuration of a gateway gw-admin accepted.
type acceptedConfig struct {
	// Revision is the revision it was recorded with (see recordRevision).
	Revision int64 `json:"revision"`
	// Hash is its hash (see gatewayConfig.hash).
	Hash string `json:"hash"`
	// Gateway registers the gateway.
	Gateway gwadminapi.UpsertGatewayRequestOnPrem `json:"gateway"`
	// Entities are its entities.
	Entities gwadminapi.GatewayEntitySet `json:"entities"`
	// OrderedPolicies are the virtual clusters and listeners whose policies
	// it orders explicitly (see configuration.orderedPolicies): what gw-admin
	// holds is compared with it in that order, which the current configuration
	// may no longer have.
	OrderedPolicies []uuid.UUID `json:"orderedPolicies,omitempty"`
	// OrderedProducePolicies are the virtual clusters whose produce policies
	// it orders explicitly (see configuration.orderedProducePolicies).
	OrderedProducePolicies []uuid.UUID `json:"orderedProducePolicies,omitempty"`
	// OrderedConsumePolicies are those whose consume policies it orders.
	OrderedConsumePolicies []uuid.UUID `json:"orderedConsumePolicies,omitempty"`

	// stored is the fingerprint of what the Secret holds of it, as this
	// process wrote or read it, or empty for one too large to be stored,
	// which is only remembered.
	stored string
}

// storedSum returns the fingerprint of what a Secret holds of a configuration
// accepted.
func storedSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// acceptedConfigSecretKey returns the key of the Secret holding the last
// configuration accepted of the gateway with the UID.
func (r *Reconciler) acceptedConfigSecretKey(uid types.UID) client.ObjectKey {
	return client.ObjectKey{Namespace: r.GWAdminSync.OperatorNamespace, Name: acceptedConfigSecretPrefix + string(uid)}
}

// encode returns the configuration as the Secret holds it.
func (a *acceptedConfig) encode() ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if err := json.NewEncoder(zw).Encode(a); err != nil {
		return nil, fmt.Errorf("failed to encode the configuration accepted: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("failed to compress the configuration accepted: %w", err)
	}
	return buf.Bytes(), nil
}

// decodeAcceptedConfig returns the configuration a Secret holds.
func decodeAcceptedConfig(data []byte) (*acceptedConfig, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(zr, maxDecodedAcceptedConfigSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxDecodedAcceptedConfigSize {
		return nil, fmt.Errorf("more than %d bytes uncompressed", maxDecodedAcceptedConfigSize)
	}
	accepted := &acceptedConfig{}
	if err := json.Unmarshal(raw, accepted); err != nil {
		return nil, err
	}
	return accepted, nil
}

// acceptedConfigOf returns the last configuration of the gateway gw-admin
// accepted, or nil when it accepted none. It is read from its Secret, e.g.
// after a restart of the operator. A Secret that can't be decoded holds none:
// the next configuration accepted replaces it.
//
// The one this process stored or read is remembered: it is what gw-admin
// accepted, whatever the Secret holds since. A Secret that isn't the one
// remembered, deleted or changed by someone else, is written again, so that
// it is there once the operator restarts. So is one the cache doesn't show
// yet, right after it was written, with nothing changing. One that can't be
// written again is returned with the error: the gateway is pushed all the
// same, and the write tried again.
func (r *Reconciler) acceptedConfigOf(ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway) (*acceptedConfig, error) {
	secret := &corev1.Secret{}
	err := r.Get(ctx, r.acceptedConfigSecretKey(gateway.UID), secret)
	found := err == nil
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("failed to read the last configuration accepted: %w", err)
	}
	if v, ok := r.accepted.Load(gateway.UID); ok {
		accepted := v.(*acceptedConfig)
		if accepted.stored == "" || (found && secret.Labels[acceptedConfigLabel] == "true" && storedSum(secret.Data[acceptedConfigKey]) == accepted.stored) {
			return accepted, nil
		}
		return accepted, r.store(ctx, gateway, accepted)
	}
	if !found {
		return nil, nil
	}
	accepted, err := decodeAcceptedConfig(secret.Data[acceptedConfigKey])
	if err != nil {
		log.GetLogger(ctx, ControllerName, r.LoggingMode).Error(err, "the Secret of the last configuration accepted can't be decoded, taking it as none", "secret", client.ObjectKeyFromObject(secret))
		return nil, nil
	}
	accepted.stored = storedSum(secret.Data[acceptedConfigKey])
	r.accepted.Store(gateway.UID, accepted)
	return accepted, nil
}

// acceptedConfigTooLargeError tells the configuration gw-admin accepted is
// too large for a Secret. Trying again doesn't change it.
type acceptedConfigTooLargeError struct {
	size int
}

func (e acceptedConfigTooLargeError) Error() string {
	return fmt.Sprintf("the configuration of the gateway is too large to be stored, %d bytes compressed, more than %d: "+
		"once Kong Operator restarts, it is read back from a gw-admin pod holding it, "+
		"and a gw-admin pod restarted while a later configuration can't be pushed only gets it while one does", e.size, maxAcceptedConfigSize)
}

// storeAccepted stores the configuration of the gateway, recorded with its
// current revision and built as cfg, as the last one gw-admin accepted.
func (r *Reconciler) storeAccepted(
	ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway, config gatewayConfig, cfg configuration,
) error {
	return r.store(ctx, gateway, &acceptedConfig{
		Revision: gateway.Status.ConfigRevision, Hash: gateway.Status.ConfigHash,
		Gateway: config.Gateway, Entities: config.Entities,
		OrderedPolicies: slices.Clone(cfg.orderedPolicies), OrderedProducePolicies: slices.Clone(cfg.orderedProducePolicies),
		OrderedConsumePolicies: slices.Clone(cfg.orderedConsumePolicies),
	})
}

// store stores the configuration as the last one gw-admin accepted of the
// gateway.
func (r *Reconciler) store(ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway, accepted *acceptedConfig) error {
	data, err := accepted.encode()
	if err != nil {
		return err
	}
	key := r.acceptedConfigSecretKey(gateway.UID)
	if len(data) > maxAcceptedConfigSize {
		// The one stored before is no longer the last one accepted: it is
		// deleted, not to be given to a pod in place of this one, which is
		// only remembered until the operator stops.
		stale := &corev1.Secret{Namespace: key.Namespace, Name: key.Name}
		if err := r.Delete(ctx, stale); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to delete the configuration gw-admin accepted before: %w", err)
		}
		accepted.stored = ""
		r.accepted.Store(gateway.UID, accepted)
		return acceptedConfigTooLargeError{size: len(data)}
	}
	secret := &corev1.Secret{
		Namespace: key.Namespace, Name: key.Name,
		Labels:      map[string]string{acceptedConfigLabel: "true"},
		Annotations: map[string]string{acceptedConfigGatewayAnnotation: client.ObjectKeyFromObject(gateway).String()},
		Type:        corev1.SecretTypeOpaque,
		Data:        map[string][]byte{acceptedConfigKey: data},
	}
	// Not a Secret of the user: it is cached, and not validated.
	if selector := r.GWAdminSync.SecretLabelSelector; selector != "" {
		secret.Labels[selector] = mgrconfig.LabelValueForSelectorInternal
	}
	// Written whatever the Secret holds: it is the one of this gateway only,
	// and a gateway is reconciled by one reconcile at a time. It is otherwise
	// only deleted, once its gateway doesn't exist (see collectAcceptedConfig).
	err = r.Create(ctx, secret)
	if apierrors.IsAlreadyExists(err) {
		err = r.Update(ctx, secret)
	}
	if err != nil {
		return fmt.Errorf("failed to store the configuration gw-admin accepted: %w", err)
	}
	accepted.stored = storedSum(data)
	r.accepted.Store(gateway.UID, accepted)
	return nil
}

// deleteAccepted deletes the Secret of the last configuration accepted of
// the gateway, which is deleted.
func (r *Reconciler) deleteAccepted(ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway) error {
	key := r.acceptedConfigSecretKey(gateway.UID)
	secret := &corev1.Secret{Namespace: key.Namespace, Name: key.Name}
	if err := r.Delete(ctx, secret); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to delete the last configuration accepted: %w", err)
	}
	r.accepted.Delete(gateway.UID)
	return nil
}

// The Secret of the last configuration accepted can't be owned by its
// gateway, of another namespace, so that Kubernetes doesn't collect it. The
// cleanup of the gateway deletes it, but one may outlive its gateway: the
// finalizer of the gateway removed by hand, also while the operator doesn't
// run, or a reconcile storing it once the gateway is gone. It holds the values
// of the Secrets the entities read, so a small controller reconciles the
// Secrets themselves: each one existing when the operator starts, each one
// written, and the one of each gateway deleted. One whose gateway doesn't
// exist is deleted. A change to the Secret of a gateway that exists, or its
// deletion, triggers the gateway, which writes it again (see
// acceptedConfigOf).

// acceptedConfigSecretPrefix starts the name of the Secrets holding a
// configuration accepted, followed by the UID of the gateway.
const acceptedConfigSecretPrefix = "onpremeventgateway-config-"

// isAcceptedConfigSecret lets through the Secrets named as those holding a
// configuration accepted. One whose labels were removed is let through too:
// it is written again, or deleted once its gateway doesn't exist (see
// collectAcceptedConfig).
func (r *Reconciler) isAcceptedConfigSecret() predicate.Predicate {
	namespace := r.GWAdminSync.OperatorNamespace
	return predicate.NewPredicateFuncs(func(obj client.Object) bool {
		return obj.GetNamespace() == namespace && strings.HasPrefix(obj.GetName(), acceptedConfigSecretPrefix)
	})
}

// gatewayOfAcceptedConfig returns the gateway whose configuration accepted the
// Secret named holds, the one with the UID of its name, or nil when it doesn't
// exist.
func gatewayOfAcceptedConfig(ctx context.Context, cl client.Client, secretName string) (*eventgatewayv1alpha1.OnPremEventGateway, error) {
	uid, ok := strings.CutPrefix(secretName, acceptedConfigSecretPrefix)
	if !ok {
		return nil, nil
	}
	var gateways eventgatewayv1alpha1.OnPremEventGatewayList
	if err := cl.List(ctx, &gateways); err != nil {
		return nil, fmt.Errorf("failed to list the gateways for a configuration accepted: %w", err)
	}
	for i := range gateways.Items {
		if string(gateways.Items[i].UID) == uid {
			return &gateways.Items[i], nil
		}
	}
	return nil, nil
}

// mapAcceptedConfigToGateway maps the Secret of a configuration accepted to
// its gateway.
func mapAcceptedConfigToGateway(cl client.Client) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		gateway, err := gatewayOfAcceptedConfig(ctx, cl, obj.GetName())
		if err != nil {
			ctrl.LoggerFrom(ctx).Error(err, "failed to find the gateway of a configuration accepted", "secret", client.ObjectKeyFromObject(obj))
			return nil
		}
		if gateway == nil {
			return nil
		}
		return []reconcile.Request{{NamespacedName: client.ObjectKeyFromObject(gateway)}}
	}
}

// setupAcceptedConfigs sets up the controller deleting the last configuration
// accepted stored for a gateway that doesn't exist.
func (r *Reconciler) setupAcceptedConfigs(mgr ctrl.Manager) error {
	err := ctrl.NewControllerManagedBy(mgr).
		Named(acceptedConfigControllerName).
		For(&corev1.Secret{}, builder.WithPredicates(r.isAcceptedConfigSecret())).
		Watches(&eventgatewayv1alpha1.OnPremEventGateway{},
			handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
				return []reconcile.Request{{NamespacedName: r.acceptedConfigSecretKey(obj.GetUID())}}
			}),
			builder.WithPredicates(onlyDeletions())).
		Complete(reconcile.Func(r.collectAcceptedConfig))
	if err != nil {
		return fmt.Errorf("failed to set up the %s controller: %w", acceptedConfigControllerName, err)
	}
	return nil
}

// collectAcceptedConfig deletes the Secret of a configuration accepted whose
// gateway, the one with the UID of its name, doesn't exist.
func (r *Reconciler) collectAcceptedConfig(ctx context.Context, req reconcile.Request) (ctrl.Result, error) {
	secret := &corev1.Secret{}
	if err := r.Get(ctx, req.NamespacedName, secret); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	// The name tells the Secret holds a configuration accepted, whatever its
	// labels, which may have been removed.
	uid, ok := strings.CutPrefix(secret.Name, acceptedConfigSecretPrefix)
	isUID := uuid.Validate(uid) == nil
	if !ok || !isUID || !secret.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	gateway, err := gatewayOfAcceptedConfig(ctx, r.Client, secret.Name)
	if err != nil || gateway != nil {
		return ctrl.Result{}, err
	}
	// Only the Secret read: one written since belongs to a gateway that
	// exists, or triggers this again.
	err = r.Delete(ctx, secret, client.Preconditions{UID: &secret.UID, ResourceVersion: &secret.ResourceVersion})
	if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
		return ctrl.Result{}, fmt.Errorf("failed to delete the configuration accepted of a gateway that doesn't exist: %w", err)
	}
	r.accepted.Delete(types.UID(uid))
	log.Info(log.GetLogger(ctx, acceptedConfigControllerName, r.LoggingMode),
		"deleted the last configuration accepted of an OnPremEventGateway that doesn't exist", "secret", req.NamespacedName)
	return ctrl.Result{}, nil
}

// is tells the configuration accepted is the one the gateway records.
func (a *acceptedConfig) is(gateway *eventgatewayv1alpha1.OnPremEventGateway) bool {
	return a != nil && a.Revision == gateway.Status.ConfigRevision && a.Hash == gateway.Status.ConfigHash
}

// config returns the configuration accepted as it is pushed, at its own
// revision.
func (a *acceptedConfig) config() gatewayConfig {
	return gatewayConfig{
		Gateway: a.Gateway, Entities: a.Entities,
		Version: configVersion(a.Revision),
	}
}

// pushedAs returns the configuration accepted as it is pushed (see config),
// and the configuration pushing it: the current one, for its data plane
// certificates, which a stopped push still makes current, e.g. to stop
// trusting a certificate deleted, with the key of the entities accepted, and
// the policies chains order compared in the order they were pushed in.
func (a *acceptedConfig) pushedAs(cfg configuration) (gatewayConfig, configuration, error) {
	key, err := comparisonKeyFor(withGWAdminDefaults(a.Entities), a.orderedPolicyLists())
	if err != nil {
		return gatewayConfig{}, configuration{}, fmt.Errorf("failed to encode the entities accepted of the gateway: %w", err)
	}
	pushing := cfg
	pushing.pushedKey = key
	pushing.orderedPolicies = a.OrderedPolicies
	pushing.orderedProducePolicies = a.OrderedProducePolicies
	pushing.orderedConsumePolicies = a.OrderedConsumePolicies
	// The paths gw-admin reports name the entities accepted, not those of the
	// current objects.
	pushing.objects = map[string]string{}
	return a.config(), pushing, nil
}

// orderedPolicyLists returns the parents whose policy lists the configuration
// orders (see configuration.orderedPolicyLists).
func (a *acceptedConfig) orderedPolicyLists() orderedPolicyLists {
	return orderedPolicyLists{clusterAndListener: a.OrderedPolicies, produce: a.OrderedProducePolicies, consume: a.OrderedConsumePolicies}
}

// mergeEntitiesInUse returns the entities either uses, with the policies of
// both using each.
func mergeEntitiesInUse(current, last map[reportedEntity][]reportedEntity) map[reportedEntity][]reportedEntity {
	merged := make(map[reportedEntity][]reportedEntity, len(current)+len(last))
	for _, m := range []map[reportedEntity][]reportedEntity{current, last} {
		for entity, policies := range m {
			for _, p := range policies {
				if !slices.Contains(merged[entity], p) {
					merged[entity] = append(merged[entity], p)
				}
			}
		}
	}
	return merged
}

// entitiesInUseBySent returns, as entitiesInUse does, the entities the
// policies of the entities sent reference, among the objects of cfg, which
// FinalizerInUse can hold, with the policies referencing each, and the backend
// cluster of each virtual cluster in use. A policy whose object is gone is
// named after its entity, without a namespace: it may have been of any.
func entitiesInUseBySent(sent gwadminapi.GatewayEntitySet, cfg configuration) map[reportedEntity][]reportedEntity {
	held := map[string]reportedEntity{}
	objects := map[string]reportedEntity{}
	for _, obj := range cfg.allObjects() {
		e := reportedEntity{typ: reflect.TypeOf(obj), key: client.ObjectKeyFromObject(obj)}
		// The entities sent are under the id of their entity (see
		// entityIDOf), whether the object is in the configuration or not.
		id := entityIDKey(obj)
		objects[id] = e
		if isHeldKind(e.typ) {
			held[id] = e
		}
	}
	inUse := map[reportedEntity][]reportedEntity{}
	use := func(t reflect.Type, id gwadminapi.UUIDv4, policy any) {
		self, ok := objects[id.String()]
		if !ok {
			name := id.String()
			if names := policyName(policy); len(names) > 0 {
				name = names[0].value
			}
			self = reportedEntity{typ: t, key: client.ObjectKey{Name: name}}
		}
		for _, ref := range sentReferences(policy, held, self) {
			if !slices.Contains(inUse[ref], self) {
				inUse[ref] = append(inUse[ref], self)
			}
		}
	}
	for _, vc := range sent.VirtualClusters {
		for _, p := range vc.ClusterPolicies {
			use(virtualClusterPolicyType, p.Id, p)
		}
		for _, p := range vc.ConsumePolicies {
			use(consumePolicyType, p.Id, p)
		}
		for _, p := range vc.ProducePolicies {
			use(producePolicyType, p.Id, p)
		}
	}
	for _, l := range sent.Listeners {
		for _, p := range l.Policies {
			use(listenerPolicyType, p.Id, p)
		}
	}
	// A virtual cluster in use holds its backend cluster, its destination.
	for _, vc := range sent.VirtualClusters {
		e, ok := held[vc.Id.String()]
		if !ok || len(inUse[e]) == 0 {
			continue
		}
		for _, backendCluster := range sentReferences(vc.Destination, held, e) {
			for _, policy := range inUse[e] {
				if !slices.Contains(inUse[backendCluster], policy) {
					inUse[backendCluster] = append(inUse[backendCluster], policy)
				}
			}
		}
	}
	return inUse
}

// recoverAccepted reads the last configuration gw-admin accepted from a
// gw-admin pod, when it isn't the one stored, and stores it: the operator
// stopped once a pod accepted it and before it was stored, it is too large to
// be stored and was only remembered, or nothing is stored, e.g. as a version
// that stored none pushed the gateway. A pod is only ever pushed a revision
// once it is recorded, with the configuration recorded with it, and only
// holds one gw-admin accepted: the newest revision a pod holds, newer than
// the one stored, is the last one accepted. What the pod returns can't be
// compared with the hash recorded: gw-admin returns its defaults along with
// what it was sent.
//
// The revision the gateway records isn't read back while its configuration
// still builds as recorded: its push stores it, or tells a pod refuses it. An
// older one a pod holds is: it is what the gateway keeps if that push is
// refused. Nor is a revision taken in place of one stored while another pod
// holds another one: that pod may have refused it, and the one stored is one
// every pod can be given.
//
// Only a previous process may have left one to recover: the pods of a gateway
// are read once after a start, until each could be read, and again once a
// configuration accepted couldn't be stored. It returns the configuration
// recovered, or nil, along with why it couldn't be stored.
func (r *Reconciler) recoverAccepted(
	ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway, cfg configuration, accepted *acceptedConfig, pods func() *podsRead,
) (*acceptedConfig, error) {
	if _, done := r.acceptedRecovered.Load(gateway.UID); done {
		return nil, nil
	}
	recorded := gateway.Status.ConfigRevision
	if recorded == 0 || gateway.Status.ConfigHash == "" || accepted.is(gateway) {
		r.acceptedRecovered.Store(gateway.UID, struct{}{})
		return nil, nil
	}
	upTo := recorded
	current := deriveConfig(gateway, cfg)
	if hash, err := current.hash(); err == nil && hash == gateway.Status.ConfigHash && cfg.blockedPush() == nil {
		upTo = recorded - 1
	}
	read := pods()
	if read == nil {
		return nil, nil
	}
	var stored int64
	if accepted != nil {
		stored = accepted.Revision
	}
	found, revision := read.newestUpTo(upTo)
	switch {
	case read.unread && revision != recorded:
		// The pod that couldn't be read may hold a newer one.
		return nil, nil
	case found == nil || revision <= stored:
		// No pod holds one newer than the one stored.
		r.acceptedRecovered.Store(gateway.UID, struct{}{})
		return nil, nil
	case accepted != nil && !read.unread && read.holdingOther(revision):
		// Another pod holds another revision: it may have refused this one,
		// which is then not one every pod can be given.
		r.acceptedRecovered.Store(gateway.UID, struct{}{})
		return nil, nil
	}
	// The hash of an older revision than the one recorded isn't known: it
	// compares as another configuration than any built.
	hash := ""
	if revision == recorded {
		hash = gateway.Status.ConfigHash
	}
	// What gw-admin returns isn't what it takes: a pod holding nothing is
	// given the entities as they were sent (see asSent).
	entities := asSent(found.Entities)
	recovered := &acceptedConfig{
		Revision: revision, Hash: hash,
		Gateway: current.Gateway, Entities: entities,
		// The entities are as the pod returns them: whatever the virtual
		// clusters and listeners taken as ordered, a pod holding them
		// compares the same.
		OrderedPolicies: slices.Clone(cfg.orderedPolicies), OrderedProducePolicies: slices.Clone(cfg.orderedProducePolicies),
	}
	// The current objects may no longer tell the order of the consume
	// policies: the lists recovered are compared in the order they have.
	for _, vc := range entities.VirtualClusters {
		recovered.OrderedConsumePolicies = append(recovered.OrderedConsumePolicies, vc.Id)
	}
	// One too large to be stored is remembered. One that can't be stored for
	// another reason is the last one accepted all the same: it is returned
	// with the error, and the pods are read again for it until it is stored.
	if err := r.store(ctx, gateway, recovered); err != nil {
		if _, tooLarge := errors.AsType[acceptedConfigTooLargeError](err); !tooLarge {
			return recovered, err
		}
	}
	r.acceptedRecovered.Store(gateway.UID, struct{}{})
	return recovered, nil
}

// jumpRevision sets the revision of the gateway above held, the newest
// revision a gw-admin pod holds, e.g. as the status of the gateway was
// restored from a backup: a revision only ever grows, and the pod is then
// pushed the configuration at the new one.
func (r *Reconciler) jumpRevision(ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway, held int64) error {
	if err := r.setRevision(ctx, gateway, held+1, gateway.Status.ConfigHash); err != nil {
		return fmt.Errorf("failed to set the revision of the configuration above the one gw-admin holds, %d: %w", held, err)
	}
	return nil
}

// refusal is what gw-admin refused of a revision of a gateway.
type refusal struct {
	revision int64
	// objects holds what it refuses of each object it names (see ownerOf).
	objects map[string][]string
	// serving is the revision of the last configuration accepted the gateway
	// keeps, or 0 when there is none.
	serving int64
	// partial tells another pod accepted the revision, and keeps it: the
	// pods refusing it keep the last configuration accepted.
	partial bool
}

// refusedError tells gw-admin refuses the configuration of the gateway: it
// keeps the last one gw-admin accepted, if any.
type refusedError struct {
	refusal

	err error
}

func (e refusedError) Error() string {
	keeps := "gw-admin accepted none before: its pods keep what they hold, and one holding nothing doesn't serve the gateway"
	if e.serving != 0 {
		keeps = fmt.Sprintf("the gateway keeps revision %d, the last gw-admin accepted", e.serving)
	}
	if e.partial {
		keeps = "no pod refused one before: it keeps what it holds, and one holding nothing doesn't serve the gateway"
		if e.serving != 0 {
			keeps = fmt.Sprintf("it keeps revision %d, the last no pod refused", e.serving)
		}
		return fmt.Sprintf("a gw-admin pod refuses the configuration, revision %d, which another one accepted, "+
			"until it is fixed or the pod replaced: %s: %v", e.revision, keeps, e.err)
	}
	return fmt.Sprintf("gw-admin refuses the configuration, revision %d, which isn't pushed until it is fixed: %s: %v", e.revision, keeps, e.err)
}

func (e refusedError) Unwrap() error { return e.err }

// withRefusal returns the error of the push, telling what the gateway keeps
// when gw-admin refused its configuration, and remembers what it refused, or
// forgets it once the push has another outcome.
func (r *Reconciler) withRefusal(
	gateway *eventgatewayv1alpha1.OnPremEventGateway, accepted *acceptedConfig, result pushResult, pushErr error,
) error {
	revision := gateway.Status.ConfigRevision
	if pushErr == nil || (result.accepted && len(result.refused) == 0) {
		r.refusals.Delete(gateway.UID)
		return pushErr
	}
	if len(result.refused) == 0 {
		// No pod answered the revision, e.g. while the push waits for its
		// backoff, or as the pods refusing it timed out: what its last push
		// was refused stands.
		if v, ok := r.refusals.Load(gateway.UID); ok && v.(refusal).revision == revision {
			return refusedError{err: pushErr, refusal: v.(refusal)}
		}
		return pushErr
	}
	// A pod that accepted the revision keeps it, and the pods refusing it
	// keep the last configuration accepted.
	refused := refusal{revision: revision, objects: result.refusedObjects, partial: result.accepted}
	if accepted != nil && !accepted.is(gateway) {
		refused.serving = accepted.Revision
	}
	r.refusals.Store(gateway.UID, refused)
	return refusedError{err: pushErr, refusal: refused}
}
