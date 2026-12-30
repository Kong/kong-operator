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
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/managedfields"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	ctrlconsts "github.com/kong/kong-operator/v2/controller/consts"
	log "github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/controller/pkg/patch"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminsync"
	"github.com/kong/kong-operator/v2/internal/utils/gwadminref"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// Reconciler reconciles an OnPremEventGateway object. One reconcile serves
// one gateway: a change to the gateway, to any Event Gateway entity that
// belongs to it, directly or through its parent entities, to its GWAdmin, the
// Secrets of the GWAdmin or its gw-admin pods, or to a KongReferenceGrant
// allowing it to use a GWAdmin in another namespace, or its entities to read
// Secrets of another namespace, or to a Secret its entities read, triggers
// it.
type Reconciler struct {
	client.Client

	// LoggingMode controls the format of log output.
	LoggingMode logging.Mode

	// GWAdminSync reaches the gw-admin pods of the GWAdmins. It is the
	// reconciler's own, shared by its two controllers, of the gateways and of
	// the GWAdmins without gateways: what it keeps, e.g. what was written to
	// each pod, is of the gateways only.
	GWAdminSync *gwadminsync.Syncer

	// TypeConverter converts the gateways for the Server-Side Apply of their
	// status.
	TypeConverter managedfields.TypeConverter

	// eventRecorder records the events of the gateways. SetupWithManager sets
	// it; when nil, no event is recorded.
	eventRecorder events.EventRecorder

	// backoff delays the pushes and the removals that failed.
	backoff gwadminsync.Backoff
	// terminatingTimeout overrides terminatingPodTimeout, in tests.
	terminatingTimeout time.Duration
	// pending spaces the requeues of a gateway whose gw-admin pods are still
	// pending (see gwadminsync.Syncer.ForEachPod), e.g. one crash looping is
	// pending for long: a reconcile triggered otherwise pushes to them right
	// away.
	pending     *gwadminsync.Backoff
	pendingOnce sync.Once
	// removedFromGWAdmin holds the UIDs of the gateways that may not use
	// their GWAdmin and that every gw-admin pod was told to stop serving:
	// they aren't told again on every change of the GWAdmin.
	removedFromGWAdmin sync.Map
	// accepted holds, by gateway UID, the last configuration of the gateway
	// gw-admin accepted, as this process stored or read it (see
	// acceptedConfig): its Secret is what survives a restart.
	accepted sync.Map
	// refusals holds, by gateway UID, what gw-admin refused of the revision
	// of the gateway (see refusal), until the revision changes or a push is
	// accepted: a push waiting for its backoff reports it again. After a
	// restart of the operator, the first push tells again.
	refusals sync.Map
	// inputsHashes holds, by the key of their static key, the fingerprints
	// the controller recorded in the status of static keys, with the UID of
	// the key, until the cache shows them: a reconcile reading a key from the
	// cache before that would otherwise check nothing, and record the
	// fingerprint of a value changed meanwhile in place of the one pushed.
	// After a restart, the cache is read from the API server, and shows them
	// all. It holds at most one entry by static key: one created again
	// replaces it, and one deleted removes it (see reportUnreachable).
	inputsHashes sync.Map
	// keysRecovered holds, by gateway UID, the gateways whose gw-admin pods
	// were read for the static keys they hold with no fingerprint recorded
	// (see recoverKeyHashes): once is enough after a start, as every push of
	// this process records the fingerprints of the values it may give a pod.
	keysRecovered sync.Map
	// servedInUse holds, by gateway UID, the entities used by what the
	// gw-admin pods serve that isn't the configuration they were last pushed,
	// e.g. by a pod refusing it, as the last push read them (see
	// podsRead.inUse): they stay held until a push reads the pods again.
	servedInUse sync.Map
	// acceptedRecovered holds, by gateway UID, the gateways whose gw-admin
	// pods were read since the operator started for a configuration accepted
	// that isn't stored (see recoverAccepted).
	acceptedRecovered sync.Map
	// reported holds, by gateway UID, the objects whose status was last
	// reported for the gateway (see reportDetached). Kept in memory too.
	reported sync.Map
}

// pendingRetries returns the backoff of the pushes to the gw-admin pods still
// pending.
func (r *Reconciler) pendingRetries() *gwadminsync.Backoff {
	r.pendingOnce.Do(func() { r.pending = &gwadminsync.Backoff{Base: pendingRetryBase, Max: pendingRetryMax} })
	return r.pending
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(_ context.Context, mgr ctrl.Manager) error {
	r.eventRecorder = mgr.GetEventRecorder(ControllerName)

	b := ctrl.NewControllerManagedBy(mgr).
		// Every change to the gateway triggers it, its status too, so a
		// status changed by someone else is set back. A push only writes to
		// gw-admin what changed, and a push that failed waits for its backoff,
		// so the status writes of the reconcile cost two reads per gw-admin pod,
		// its entities and its data plane certificates, one per terminating
		// pod, and no write.
		For(&eventgatewayv1alpha1.OnPremEventGateway{}, builder.WithPredicates(r.forgetDeleted())).
		WithOptions(controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles})

	// An update is mapped for both the old and the new object, so an entity
	// whose parent reference changes, which the CRDs only allow while it is not
	// Programmed, triggers both gateways. A delete is mapped for the deleted
	// object. Every change triggers the gateway, as for the gateway itself:
	// its finalizers, e.g. one the gateway couldn't hold or release as it
	// changed since it was read, its status, e.g. one someone else set, which
	// the reconcile sets back, and the parent policy-chain ownership of a
	// virtual cluster or of a listener. The status the reconcile writes on its
	// entities triggers it once more, writing nothing.
	mapToGateway := handler.EnqueueRequestsFromMapFunc(mapEntityToOnPremEventGateway(mgr.GetClient()))
	for _, entity := range entityTypes() {
		b = b.Watches(entity, mapToGateway)
	}
	for _, policy := range []client.Object{
		&configurationv1alpha1.EventGatewayVirtualClusterPolicy{},
		&configurationv1alpha1.EventGatewayVirtualClusterProducePolicy{},
		&configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy{},
		&configurationv1alpha1.EventGatewayListenerPolicy{},
	} {
		b = b.Watches(policy,
			handler.EnqueueRequestsFromMapFunc(mapPolicyToChainGateways(mgr.GetClient())),
			builder.WithPredicates(entityChanged()))
	}

	// A change to the GWAdmin of a gateway, to its Secrets or to its gw-admin
	// pods triggers it, and so does a change to a KongReferenceGrant allowing
	// the gateways of a namespace to use a GWAdmin of another, or their
	// entities to read the Secrets of another.
	requests := func(ctx context.Context, gwAdmin types.NamespacedName) []reconcile.Request {
		return requestsForGWAdmin(ctx, mgr.GetClient(), gwAdmin)
	}
	b = r.GWAdminSync.Watch(b, requests)
	b = b.Watches(&configurationv1alpha1.KongReferenceGrant{}, handler.EnqueueRequestsFromMapFunc(mapKongReferenceGrantToOnPremEventGateways(mgr.GetClient())))
	// A change to a Secret an entity reads triggers its gateway.
	b = b.Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(mapSecretToOnPremEventGateways(mgr.GetClient())))
	// So does a change to the Secret of its last configuration accepted, or
	// its deletion: the gateway writes it again.
	b = b.Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(mapAcceptedConfigToGateway(mgr.GetClient())),
		builder.WithPredicates(r.isAcceptedConfigSecret()))

	// The deletion of a gateway triggers the other gateways of its GWAdmin:
	// they set the gateways gw-admin serves again, without it, e.g. when it
	// is deleted before its first reconcile, which has nothing to clean up.
	// So does a gateway that starts or stops being Servable: they leave it
	// out of the gateways the pods wait for, or let it in again.
	b = b.Watches(&eventgatewayv1alpha1.OnPremEventGateway{},
		handler.EnqueueRequestsFromMapFunc(mapGatewayToGatewaysOfItsGWAdmin(mgr.GetClient())),
		builder.WithPredicates(predicate.Or(onlyDeletions(), servableChanged())))

	if err := b.Complete(reconcile.AsReconciler(r.Client, r)); err != nil {
		return err
	}
	if err := r.setupGWAdminsWithoutGateways(mgr); err != nil {
		return err
	}
	if err := r.setupAcceptedConfigs(mgr); err != nil {
		return err
	}
	return r.setupUnreachable(mgr)
}

// Reconcile pushes the configuration of an OnPremEventGateway to its
// gw-admin, and makes gw-admin stop serving it when it is deleted.
func (r *Reconciler) Reconcile(ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway) (ctrl.Result, error) {
	logger := log.GetLogger(ctx, ControllerName, r.LoggingMode)

	log.Trace(logger, "reconciling OnPremEventGateway resource")

	gatewayID, ok := uidV4(gateway)
	if !ok {
		return requeueOnConflict(logger, ctrl.Result{}, r.reportInvalidUID(ctx, logger, gateway))
	}

	// A push sets the whole set of the gateways gw-admin serves
	// (SetExpectedEventGateways), computed from the gateways of the GWAdmin
	// in the cache: two gateways of a GWAdmin reconciled at once could each
	// set a set missing the other, e.g. one just created, and gw-admin would
	// stop serving it. One reconcile at a time per GWAdmin makes the last
	// set the one computed last, from a cache holding every gateway reconciled
	// before. A reconcile that doesn't get the lock tries again later: it
	// doesn't hold a worker the gateways of other GWAdmins wait for.
	unlock, locked := r.GWAdminSync.TryLock(gateway.GWAdminKey(), client.ObjectKeyFromObject(gateway))
	if !locked {
		// The unlock wakes it: the requeue is in case that is lost.
		log.Trace(logger, "another OnPremEventGateway of the GWAdmin is being reconciled, waiting for it")
		return ctrl.Result{RequeueAfter: lockRetryInterval}, nil
	}
	defer unlock()

	if !gateway.DeletionTimestamp.IsZero() {
		res, err := r.cleanup(ctx, logger, gateway, gatewayID)
		if err == nil && res.IsZero() {
			log.Debug(logger, "OnPremEventGateway cleanup completed")
		}
		return requeueOnConflict(logger, res, err)
	}

	if _, res, err := patch.WithFinalizer(ctx, r.Client, gateway, FinalizerGWAdminCleanup); err != nil || !res.IsZero() {
		return res, err
	}

	secretHint := gwadminref.SecretHint(r.GWAdminSync.SecretLabelSelector)
	// The last configuration gw-admin accepted is what the gateway keeps
	// running while its configuration can't be pushed. An entity of it keeps
	// its unique values (see reserve).
	accepted, storedErr := r.acceptedConfigOf(ctx, gateway)
	if storedErr != nil {
		if accepted == nil {
			return requeueOnConflict(logger, ctrl.Result{}, storedErr)
		}
		// The Secret, deleted or changed, couldn't be written again: the
		// gateway is pushed all the same, as when a configuration accepted
		// can't be stored, and the error returned after the push.
		r.event(gateway, corev1.EventTypeWarning, eventReasonStoreFailed, eventActionPushConfiguration, storedErr.Error())
	}
	var sent *gwadminapi.GatewayEntitySet
	if accepted != nil {
		sent = &accepted.Entities
	}
	// The configuration is built again once what a previous process left on
	// the gw-admin pods is recovered: it is built from it.
	var cfg configuration
	build := func() (err error) {
		cfg, err = buildConfigurationWith(ctx, r.Client, gateway, secretHint, sent, &r.inputsHashes)
		if err != nil {
			return err
		}
		return cfg.unchecked(gateway)
	}
	err := build()
	if err != nil {
		return requeueOnConflict(logger, ctrl.Result{}, err)
	}
	// The GWAdmin is resolved once, here, for what is read from its pods, the
	// holds and the push to tell the same.
	target, resolveErr := r.resolveGWAdmin(ctx, gateway, true)
	notReady, isNotReady := errors.AsType[gwAdminNotReadyError](resolveErr)
	if resolveErr != nil && !isNotReady {
		return requeueOnConflict(logger, ctrl.Result{}, resolveErr)
	}
	// What the gw-admin pods hold of the gateway is read once, when first
	// needed, before any pod is written (see podsRead).
	var read *podsRead
	pods := func() *podsRead {
		if read == nil && target != nil {
			read = r.readPods(ctx, target, gatewayID)
		}
		return read
	}
	// A static key a gw-admin pod holds with no fingerprint recorded, e.g. as
	// the operator stopped before writing it, keeps the value the pod holds.
	if r.recoverKeyHashes(gateway, cfg, pods) {
		if err = build(); err != nil {
			return requeueOnConflict(logger, ctrl.Result{}, err)
		}
	}
	// The configuration the gateway records, which a gw-admin pod holds and
	// the operator stopped before storing, is the last one accepted.
	recovered, recoverErr := r.recoverAccepted(ctx, gateway, cfg, accepted, pods)
	if recoverErr != nil {
		// As a Secret that can't be written again: the gateway is pushed all
		// the same, and the error returned after the push.
		r.event(gateway, corev1.EventTypeWarning, eventReasonStoreFailed, eventActionPushConfiguration, recoverErr.Error())
		storedErr = errors.Join(storedErr, recoverErr)
	}
	if recovered != nil {
		accepted, sent = recovered, &recovered.Entities
		if err = build(); err != nil {
			return requeueOnConflict(logger, ctrl.Result{}, err)
		}
	}
	// A configuration with an entity that can't be sent, or an invalid policy
	// chain, isn't pushed, nor recorded: the gateway keeps, whole, the last
	// configuration gw-admin accepted.
	blocked := cfg.blockedPush()
	config := deriveConfig(gateway, cfg)
	// What the last configuration accepted uses stays held along with what
	// the current one uses, until the current one is accepted: gw-admin still
	// serves it, e.g. when it refuses the current one, and a policy fixed back
	// needs it.
	// So does what a gw-admin pod serves that is neither, e.g. a pod that
	// can't be pushed to, which keeps the one it holds: the last push read
	// it, or, the first time since the operator started, the pods are read
	// for it.
	// Not while no gw-admin pod serves the gateway: nothing runs any of it
	// then.
	inUse := cfg.entitiesInUse
	notServed := isNotReady && r.notServed(gateway, notReady)
	withAccepted := false
	if hash, err := config.hash(); accepted != nil && (blocked != nil || err != nil || hash != accepted.Hash) {
		withAccepted = true
	}
	if _, known := r.servedInUse.Load(gateway.UID); !known && !notServed {
		if read := pods(); read != nil {
			r.servedInUse.Store(gateway.UID, read.inUse(cfg, nil))
		}
	}
	holds := func() map[reportedEntity][]reportedEntity {
		if notServed {
			return inUse
		}
		held := inUse
		if withAccepted {
			held = mergeEntitiesInUse(held, entitiesInUseBySent(accepted.Entities, cfg))
		}
		if served, ok := r.servedInUse.Load(gateway.UID); ok {
			held = mergeEntitiesInUse(held, served.(map[reportedEntity][]reportedEntity))
		}
		return held
	}
	cfg.entitiesInUse = holds()
	// An entity that can't be held or released doesn't hold back the
	// configuration, nor what the status tells of it: one that changed since it
	// was read triggers the gateway again, and an error is returned after the
	// push. Not pushing wouldn't protect it either: the configuration pushed
	// last uses it all the same. Until it is held, though, deleting it takes
	// the policies using it out of the configuration, e.g. an encryptFields
	// policy: a Warning event tells.
	held, _, holdErr := r.holdEntities(ctx, gateway, cfg.entitiesInUse)
	if holdErr != nil {
		r.event(gateway, corev1.EventTypeWarning, eventReasonHoldFailed, eventActionHold,
			fmt.Sprintf("Entities its policies use may not be protected from deletion: %v", holdErr))
	}
	cfg.refreshResourceVersions(held)
	pushing := cfg
	// fallback is the configuration accepted a pod refusing the current one
	// is given, when it holds nothing of the gateway.
	var fallback *acceptedConfig
	switch {
	case blocked == nil:
		// The revision of the configuration is recorded before it is pushed.
		if err := r.recordRevision(ctx, gateway, config); err != nil {
			return requeueOnConflict(logger, ctrl.Result{}, err)
		}
		config.Version = configVersion(gateway.Status.ConfigRevision)
		if !accepted.is(gateway) {
			fallback = accepted
		}
	case accepted == nil:
		// Nothing was accepted before: the pods are only pushed the gateway
		// and its data plane certificates, so that one deleted stops being
		// trusted, and keep the entities they hold. A gw-admin pod holding
		// nothing of the gateway is kept off it, and left out of those it
		// waits for (see push), so that it turns ready for the other gateways
		// it serves.
		log.Debug(logger, "the OnPremEventGateway can't be pushed, and gw-admin accepted no configuration of it before")
	default:
		// The pods are pushed the last configuration accepted: those that
		// hold it see nothing change, and one that lost it, e.g. restarted,
		// gets it again.
		if config, pushing, err = accepted.pushedAs(cfg); err != nil {
			return requeueOnConflict(logger, ctrl.Result{}, err)
		}
		blocked = withServing(blocked, accepted.Revision)
	}

	// A static key records the fingerprint of the value the pods get, which
	// may not be the one it reads now: the last configuration accepted, pushed
	// in place of one that can't be, has the value it had.
	if cfg.pushedKeyHashes, err = keyHashes(config.Entities.StaticKeys); err != nil {
		return requeueOnConflict(logger, ctrl.Result{}, err)
	}
	var result pushResult
	var pushErr error
	if isNotReady {
		result, pushErr, err = r.handleUnavailableGWAdmin(ctx, gateway, gatewayID, notReady)
	} else {
		result, pushErr, err = r.pushTo(ctx, target, gateway, gatewayID, config, pushing, blocked, fallback, pods)
	}
	if !result.done {
		// The push has no outcome yet, e.g. the gateways of the GWAdmin
		// couldn't be listed: it is retried, and the status is left as it is.
		return requeueOnConflict(logger, ctrl.Result{}, err)
	}
	switch {
	case result.stoppedServing:
		// The gw-admin pods just stopped serving the gateway, which may not
		// use its GWAdmin anymore: only what the current objects use stays
		// held, as nothing runs the rest.
		notServed = true
		r.servedInUse.Delete(gateway.UID)
	case result.servedInUse != nil:
		// What the pods that don't hold the configuration pushed serve.
		r.servedInUse.Store(gateway.UID, result.servedInUse)
	}
	if result.target == nil {
		// Nothing is pushed with no GWAdmin to push to.
		blocked = withServing(blocked, 0)
	}
	if result.onlyAccepted {
		// The pods were given the last configuration accepted, with the
		// values its static keys had: none holds the ones gw-admin refused.
		if cfg.pushedKeyHashes, err = keyHashes(result.served.StaticKeys); err != nil {
			return requeueOnConflict(logger, ctrl.Result{}, err)
		}
	}
	switch {
	case blocked != nil:
		// The push is stopped, whatever the pods were pushed. What gw-admin
		// refused of the revision recorded stands: it wasn't pushed again.
		pushErr = errors.Join(blocked, pushErr)
	case result.target == nil:
		// There is no GWAdmin to push to.
	case result.newest != 0:
		// A pod holds a newer revision than the gateway records: its revision
		// is set above it, and pushed then.
		if jumpErr := r.jumpRevision(ctx, gateway, result.newest); jumpErr != nil {
			return requeueOnConflict(logger, ctrl.Result{}, jumpErr)
		}
		log.Info(logger, "a gw-admin pod held a newer revision than the OnPremEventGateway recorded, its revision is set above it",
			"held", result.newest, "revision", gateway.Status.ConfigRevision)
		r.event(gateway, corev1.EventTypeNormal, eventReasonRevisionRaised, eventActionPushConfiguration,
			fmt.Sprintf("A gw-admin pod held revision %d of the configuration, newer than the one recorded: the revision is now %d",
				result.newest, gateway.Status.ConfigRevision))
		return ctrl.Result{RequeueAfter: ctrlconsts.RequeueWithoutBackoff}, nil
	default:
		// The configuration is stored once a pod holds it and none refuses
		// it: it is the one the gateway keeps while a later one can't be
		// pushed, and so one every pod can be given. One a pod refuses
		// leaves the one stored as it is: the pods left once the one that
		// accepted it is gone may all refuse it.
		if result.accepted && len(result.refused) == 0 && !accepted.is(gateway) {
			storeErr := r.storeAccepted(ctx, gateway, config, cfg)
			// One too large is remembered, not stored: it stays so until the
			// configuration changes, and isn't tried again.
			_, tooLarge := errors.AsType[acceptedConfigTooLargeError](storeErr)
			if storeErr != nil {
				r.event(gateway, corev1.EventTypeWarning, eventReasonStoreFailed, eventActionPushConfiguration, storeErr.Error())
				if !tooLarge {
					err = errors.Join(err, storeErr)
					// A pod holds it: it is read back from it when the next
					// configuration can't be pushed.
					r.acceptedRecovered.Delete(gateway.UID)
				}
			}
			if storeErr == nil || tooLarge {
				// What only the configuration accepted before used is
				// released, unless a pod still serves it.
				withAccepted = false
			}
		}
		pushErr = r.withRefusal(gateway, accepted, result, pushErr)
	}
	// What is held follows what the push told: what no pod serves anymore is
	// released, and what one still serves is held.
	if next := holds(); !sameInUse(next, cfg.entitiesInUse) {
		cfg.entitiesInUse = next
		changed, _, changeErr := r.holdEntities(ctx, gateway, next)
		cfg.refreshResourceVersions(changed)
		holdErr = errors.Join(holdErr, changeErr)
	}
	result.stopped = blocked != nil
	if statusErr := r.reportPush(ctx, logger, gateway, result, pushErr); statusErr != nil {
		err = errors.Join(err, statusErr)
	}
	if statusErr := r.reportEntities(ctx, gateway, cfg, result); statusErr != nil {
		err = errors.Join(err, statusErr)
	}
	err = errors.Join(err, holdErr, storedErr)
	switch {
	case err != nil:
	case result.retryAfter > 0:
		// A push, or a removal, that failed is tried again after its backoff,
		// not right away: it isn't returned as an error. One that failed
		// recently waits for it, the status reporting that failure again. The
		// pods still pending are tried again later: no change of their
		// endpoint tells once they listen, as they only turn Ready once
		// provisioned.
		switch {
		case result.failed:
			log.Error(logger, pushErr, "failed to push the OnPremEventGateway to gw-admin, trying again later", "retryAfter", result.retryAfter.String())
		case len(result.pending) > 0:
			log.Debug(logger, "gw-admin pods are not serving yet, pushing to them later", "pods", len(result.pending), "retryAfter", result.retryAfter.String())
		case result.terminatingFailed:
			log.Debug(logger, "terminating gw-admin pods couldn't be reached, trying again later", "retryAfter", result.retryAfter.String())
		default:
			log.Debug(logger, "the push of the OnPremEventGateway failed recently, waiting before trying again", "retryAfter", result.retryAfter.String())
		}
		return ctrl.Result{RequeueAfter: result.retryAfter}, nil
	default:
		// A GWAdmin that isn't ready is not retried: a change to it, to its
		// Secrets or to its pods triggers the gateway again.
		log.Debug(logger, "reconciliation complete for OnPremEventGateway resource")
	}
	return requeueOnConflict(logger, ctrl.Result{}, err)
}

// invalidUIDError tells the UID of a gateway is not a version 4 UUID, which
// gw-admin requires as the id of a gateway. The API server generates version
// 4 UUIDs: such a UID was set by other means, and retrying doesn't change it.
type invalidUIDError struct {
	uid types.UID
}

func (e invalidUIDError) Error() string {
	return fmt.Sprintf("the UID %q of the OnPremEventGateway is not a version 4 UUID, which gw-admin requires as the id of a gateway", e.uid)
}

// reportInvalidUID reports on the gateway, and on its entities, that it can't
// be pushed because of its UID. It is not retried. A gateway being deleted
// has nothing to clean up: it never got its finalizer.
func (r *Reconciler) reportInvalidUID(ctx context.Context, logger logr.Logger, gateway *eventgatewayv1alpha1.OnPremEventGateway) error {
	if !gateway.DeletionTimestamp.IsZero() {
		return nil
	}
	invalid := invalidUIDError{uid: gateway.GetUID()}
	return errors.Join(
		r.reportPush(ctx, logger, gateway, pushResult{done: true}, invalid),
		r.reportEntitiesNotProgrammed(ctx, gateway, invalid.Error()),
	)
}

// reportPush sets the status of the gateway from the outcome of the push, and
// records a Warning event when its configuration stops being pushed.
func (r *Reconciler) reportPush(
	ctx context.Context, logger logr.Logger, gateway *eventgatewayv1alpha1.OnPremEventGateway, result pushResult, pushErr error,
) error {
	pushedType := string(eventgatewayv1alpha1.OnPremEventGatewayConfigurationPushedType)
	wasPushed := apimeta.IsStatusConditionTrue(gateway.Status.Conditions, pushedType)
	if err := r.applyStatus(ctx, logger, gateway, result, pushErr); err != nil {
		return err
	}
	// Only when a pushed gateway stops being pushed, e.g. a pod failed, or
	// every pod is pending: a failure retried with backoff would record an
	// event on every attempt, each with its own message, and a new gateway
	// waiting for its GWAdmin, e.g. one created along with it, is not worth a
	// Warning.
	if pushed := apimeta.FindStatusCondition(gateway.Status.Conditions, pushedType); wasPushed && pushed != nil && pushed.Status != metav1.ConditionTrue {
		r.event(gateway, corev1.EventTypeWarning, pushed.Reason, eventActionPushConfiguration,
			"The configuration can't be pushed to gw-admin: "+pushed.Message)
	}
	return nil
}

// event records an event on the gateway.
func (r *Reconciler) event(gateway *eventgatewayv1alpha1.OnPremEventGateway, eventType, reason, action, note string) {
	if r.eventRecorder != nil {
		r.eventRecorder.Eventf(gateway, nil, eventType, reason, action, "%s", k8sutils.TruncateMessage(note, maxEventNoteLength))
	}
}

// requeueOnConflict requeues right away when the reconcile failed on a
// conflict, e.g. an optimistic lock on an object changed since it was read:
// the next reconcile reads it again.
func requeueOnConflict(logger logr.Logger, res ctrl.Result, err error) (ctrl.Result, error) {
	if err != nil && apierrors.IsConflict(err) {
		log.Debug(logger, "conflict while reconciling, requeueing", "reason", err.Error())
		// The other errors joined with the conflict aren't returned: they are
		// logged, as the reconcile that comes next may not meet them again.
		for _, other := range joinedErrors(err) {
			if !apierrors.IsConflict(other) {
				log.Error(logger, other, "failed while reconciling, requeueing on a conflict")
			}
		}
		return ctrl.Result{RequeueAfter: ctrlconsts.RequeueWithoutBackoff}, nil
	}
	return res, err
}

// joinedErrors returns the errors joined in err, at any depth, or err.
func joinedErrors(err error) []error {
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return []error{err}
	}
	var errs []error
	for _, e := range joined.Unwrap() {
		errs = append(errs, joinedErrors(e)...)
	}
	return errs
}

// pushResult is what a push of the configuration of a gateway got to.
type pushResult struct {
	// done tells the push has an outcome the status of the gateway reports:
	// the configuration was pushed, a gw-admin pod failed, or the GWAdmin
	// can't be pushed to. It is false when the push didn't get that far, e.g.
	// the gateways of the GWAdmin couldn't be listed.
	done bool
	// target is the gw-admin of the gateway, when it could be resolved.
	target *gwadminsync.Target
	// pending are the gw-admin pods not pushed to because they are still
	// pending, e.g. starting: they are pushed to later.
	pending []gwadminsync.Pod
	// retryAfter, when set, tells when to try again: after a push, or a
	// removal, that failed, either now (failed) or recently, its error then
	// being the one of the last that failed, or when pods are pending, or
	// terminating pods couldn't be reached.
	retryAfter time.Duration
	// terminatingFailed tells a terminating gw-admin pod couldn't be told to
	// stop trusting the data plane certificates the configuration no longer
	// holds: it is tried again like a pod pending.
	terminatingFailed bool
	// failed tells the push, or the removal, failed now.
	failed bool
	// stoppedServing tells no gw-admin pod serves the gateway anymore: it may
	// not use its GWAdmin and was removed from its pods, or its GWAdmin
	// doesn't exist.
	stoppedServing bool
	// outcome tells, once pushed, which gw-admin pods hold each data
	// plane certificate of the configuration, and which rejected it. It is
	// nil when nothing was pushed, e.g. while the push waits for its backoff.
	outcome *pushOutcome
	// accepted tells a gw-admin pod holds the entities of the revision
	// pushed.
	accepted bool
	// refused are the pods that refused the entities pushed, and
	// refusedObjects what gw-admin refuses of each object it names (see
	// ownerOf).
	refused        []gwadminsync.Pod
	refusedObjects map[string][]string
	// newest is the newest revision a pod holds beyond the one pushed, which
	// it wasn't pushed then, or 0.
	newest int64
	// servedInUse are the entities used by what the pods that don't hold the
	// configuration pushed serve (see podsRead.inUse), or nil when the pods
	// weren't pushed.
	servedInUse map[reportedEntity][]reportedEntity
	// servable tells whether a gw-admin pod holding nothing of the gateway
	// can be given it whole, or is nil when the push doesn't tell: the
	// Servable condition of the gateway is then left as it is. notServable
	// tells why it can't.
	servable    *bool
	notServable string
	// served are the entities a gw-admin pod holds once pushed: those of the
	// configuration pushed, or those of the last one accepted, given to the
	// pods refusing it. It is nil when the push doesn't tell, e.g. as it
	// reached no pod or waits for its backoff.
	served *gwadminapi.GatewayEntitySet
	// stopped tells the configuration can't be pushed, as an entity of it
	// can't be sent or a policy chain is invalid.
	stopped bool
	// onlyAccepted tells the pods were only given the last configuration
	// accepted: none may hold the entities of the one they refused.
	onlyAccepted bool
}

// reachedAPod tells the entities pushed may have reached at least one gw-admin
// pod, which may then serve them to data planes, even when the push to it
// failed, or the push to other pods failed: those of the configuration, or,
// when it is blocked, by invalid entities or invalid policy chains, those of
// the last one gw-admin accepted.
func (r pushResult) reachedAPod() bool {
	if r.outcome == nil || r.target == nil {
		return false
	}
	return slices.ContainsFunc(r.target.Pods, r.outcome.mayHoldEntities)
}

// notServed tells no gw-admin pod serves the gateway, whose GWAdmin can't be
// pushed to: its GWAdmin doesn't exist, with no pod of it left, or it may not
// use it and its pods were told to stop serving it, in this process or, as
// its Servable condition tells, before.
func (r *Reconciler) notServed(gateway *eventgatewayv1alpha1.OnPremEventGateway, notReady gwAdminNotReadyError) bool {
	if !notReady.notAllowed {
		return notReady.gone()
	}
	if _, removed := r.removedFromGWAdmin.Load(gateway.UID); removed {
		return true
	}
	servable := apimeta.FindStatusCondition(gateway.Status.Conditions, string(eventgatewayv1alpha1.OnPremEventGatewayServableType))
	return servable != nil && servable.Reason == string(eventgatewayv1alpha1.OnPremEventGatewayNotServedReason)
}

// pushTo pushes the configuration of the gateway to every gw-admin pod of
// the target. It returns what it got to, even when the push failed, and the
// error of the push, which the status of the gateway reports. Only the
// outcome of the calls to gw-admin is an error of the push: any other error,
// e.g. listing the gateways of the GWAdmin, is returned apart, and only
// retried. A configuration blocked, with entities that can't be sent or
// invalid policy chains, isn't pushed: blocked is the error of the push, so
// that the status still tells of it.
func (r *Reconciler) pushTo(
	ctx context.Context, target *gwadminsync.Target, gateway *eventgatewayv1alpha1.OnPremEventGateway, gatewayID uuid.UUID,
	config gatewayConfig, cfg configuration, blocked error, fallback *acceptedConfig, pods func() *podsRead,
) (result pushResult, pushErr error, err error) {
	expected, err := r.expectedFor(ctx, gateway, gatewayID, len(cfg.certificates) > 0)
	if err != nil {
		return result, nil, err
	}
	// The gateway may use its GWAdmin again: if it may not anymore later,
	// gw-admin is told to stop serving it.
	r.removedFromGWAdmin.Delete(gateway.UID)
	// A stopped push with no configuration to push leaves the entities the
	// pods hold as they are.
	serving, isBlocked := servingOf(blocked)
	withEntities := !isBlocked || serving != 0

	certificatesKey, err := certificatesHash(cfg.certificates)
	if err != nil {
		return result, nil, err
	}
	// A push stopped isn't the push of the revision: what that one failed
	// with isn't its error.
	inputs := pushInputs(target, gateway, expected, certificatesKey)
	if isBlocked {
		inputs += fmt.Sprintf(" stopped=%d", serving)
	}
	if wait, lastErr := r.backoff.Wait(gateway.UID, inputs, time.Now()); wait > 0 {
		return pushResult{done: true, target: target, retryAfter: wait}, lastErr, nil
	}
	// What is pushed is decided from what every pod holds, read before any is
	// written (see podsRead).
	read := pods()
	newest := read.newest()
	if !isBlocked && newest > gateway.Status.ConfigRevision {
		// A pod holds a newer revision than the gateway records: nothing is
		// pushed, and the revision is set above it.
		return pushResult{done: true, target: target, newest: newest}, nil, nil
	}
	// The terminating pods aren't pushed to, but may still serve data planes:
	// they stop trusting the data plane certificates the configuration no
	// longer holds as they are, as far as they can be reached within
	// terminatingPodTimeout, not to hold the lock of the GWAdmin. One that
	// can't be is tried again like a pod pending.
	outcome := newPushOutcome()
	var terminatingFailed atomic.Bool
	pending, pushErr := r.GWAdminSync.ForEachPod(ctx, target, slices.Concat(target.Pods, target.Terminating),
		func(ctx context.Context, pod gwadminsync.Pod, gwAdmin gwadminapi.ClientInterface) error {
			if slices.Contains(target.Terminating, pod) {
				ctx, cancel := context.WithTimeout(ctx, cmp.Or(r.terminatingTimeout, terminatingPodTimeout))
				defer cancel()
				if err := removeUnconfigured(ctx, gwAdmin, gatewayID, cfg); err != nil {
					terminatingFailed.Store(true)
					log.Debug(log.GetLogger(ctx, ControllerName, r.LoggingMode),
						"a terminating gw-admin pod can't be told to stop trusting data plane certificates", "pod", pod.Name, "reason", err.Error())
				}
				return nil
			}
			err := r.push(ctx, target, pod, gwAdmin, config, cfg, gatewayID, expected, outcome, read, withEntities, isBlocked)
			if err != nil {
				outcome.fail(pod)
			}
			return err
		})
	// A pod refusing the configuration is given the last one gw-admin
	// accepted, when it holds an older one or nothing of the gateway, e.g. one
	// restarted: the gateway keeps it whole. Also when another pod accepted
	// the configuration, or may hold it: that pod keeps it, and the last one
	// accepted stays the one stored until no pod refuses the configuration.
	refused, refusedObjects := outcome.refused()
	held := outcome.anyAccepted()
	accepted := !isBlocked && held
	onlyRefused := outcome.failed() == len(refused)
	mayHoldRefused := slices.ContainsFunc(target.Pods, outcome.mayHoldEntities)
	var served *gwadminapi.GatewayEntitySet
	if withEntities && held {
		served = &config.Entities
	}
	givenAccepted := false
	if fallback != nil && len(refused) > 0 {
		fallbackConfig, pushing, err := fallback.pushedAs(cfg)
		if err != nil {
			return result, nil, err
		}
		_, fallbackErr := r.GWAdminSync.ForEachPod(ctx, target, refused,
			func(ctx context.Context, pod gwadminsync.Pod, gwAdmin gwadminapi.ClientInterface) error {
				return r.push(ctx, target, pod, gwAdmin, fallbackConfig, pushing, gatewayID, expected, outcome, read, true, true)
			})
		pushErr = errors.Join(pushErr, fallbackErr)
		givenAccepted = fallbackErr == nil
		if !held && outcome.acceptedBy(refused) {
			served = &fallbackConfig.Entities
		}
	}
	result = pushResult{
		done: true, target: target, pending: pending, outcome: outcome, terminatingFailed: terminatingFailed.Load(),
		accepted: accepted, refused: refused, refusedObjects: refusedObjects,
		servedInUse: read.inUse(cfg, outcome.holdsPushed),
		served:      served, onlyAccepted: served != nil && !held && !mayHoldRefused,
	}
	// A pod restarted can't be given the gateway whole, for a reason only a
	// change of the gateway or its entities lifts: no data plane certificate,
	// gw-admin rejecting them all or refusing the configuration, or none to
	// push. The gateway tells in its Servable condition, and the pushes of
	// the other gateways then leave it out of those the pods serve (see
	// expectedFor). A pod that holds the gateway whole tells it can be given:
	// a push failing on another one, e.g. on a timeout, or a pod pending,
	// tells nothing against it. A push no pod of which holds it tells
	// nothing new: the gateway stays as it was, waited for unless known
	// otherwise.
	switch {
	case len(cfg.certificates) == 0:
		result.servable = new(false)
		result.notServable = "It has no data plane certificate"
	case outcome.anyIncomplete():
		result.servable = new(false)
		result.notServable = "A gw-admin pod can't be given its entities and a data plane certificate"
	case !withEntities:
		result.servable = new(false)
		result.notServable = "Its configuration can't be pushed, and gw-admin accepted none of it a pod can be given"
	case held || (givenAccepted && onlyRefused):
		// A pod holds the gateway whole, with the configuration pushed or,
		// refusing it, the last one accepted. One refusing it that holds
		// nothing is told above.
		result.servable = new(true)
	}
	if pushErr != nil {
		result.retryAfter, result.failed = r.backoff.Failed(gateway.UID, inputs, pushErr, time.Now()), true
		return result, pushErr, nil
	}
	r.backoff.Forget(gateway.UID)
	if len(pending) == 0 && !result.terminatingFailed {
		r.pendingRetries().Forget(gateway.UID)
		return result, nil, nil
	}
	result.retryAfter = r.pendingRetries().Failed(gateway.UID, inputs, nil, time.Now())
	return result, nil, nil
}

// pushInputs tells what a push of the gateway is made of: its gw-admin pods,
// whether each is serving, the TLS material they are reached with, the
// revision of its configuration, its data plane certificates and the expected
// gateways. A push that failed is tried again right away once they change, e.g.
// once a pod starts or stops serving, or the configuration changes; a change
// that leaves them as they are, e.g. of the status of the gateway, waits for
// the backoff.
func pushInputs(target *gwadminsync.Target, gateway *eventgatewayv1alpha1.OnPremEventGateway, expected []uuid.UUID, certificatesKey string) string {
	return strings.Join([]string{targetInputs(target.Pods, target), strconv.FormatInt(gateway.Status.ConfigRevision, 10), certificatesKey, idsKey(expected)}, " ")
}

// targetInputs tells what the pods of the target are: which, where, whether
// each is serving, and the TLS material they are reached with.
func targetInputs(pods []gwadminsync.Pod, target *gwadminsync.Target) string {
	keys := make([]string, 0, len(pods))
	for _, pod := range pods {
		keys = append(keys, pod.Key()+"="+pod.Address+"/"+strconv.FormatBool(pod.Serving))
	}
	return target.TLSFingerprint + " " + strings.Join(keys, ",")
}

// handleUnavailableGWAdmin makes gw-admin stop serving the gateway when it may
// not use its GWAdmin anymore. It returns what the push got to, its error,
// and apart any other error, which is only retried.
func (r *Reconciler) handleUnavailableGWAdmin(
	ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway, gatewayID uuid.UUID, notReady gwAdminNotReadyError,
) (result pushResult, pushErr error, err error) {
	result = pushResult{done: true}
	if !notReady.notAllowed {
		result.stoppedServing = notReady.gone()
		return result, notReady, nil
	}
	// The gateway may not use the GWAdmin, e.g. its KongReferenceGrant was
	// removed: the gw-admin pods stop serving it, once. A new pod doesn't
	// serve it either: gw-admin keeps nothing across a restart, and the
	// gateways of the GWAdmin no longer push it.
	if _, removed := r.removedFromGWAdmin.Load(gateway.UID); removed {
		result.stoppedServing = true
		return result, notReady, nil
	}
	target, err := r.removalTarget(ctx, gateway)
	if removeNotReady, ok := errors.AsType[gwAdminNotReadyError](err); ok {
		// Not retried: a change to the GWAdmin, e.g. once its TLS material
		// is back, triggers the gateway again.
		return result, errors.Join(notReady, fmt.Errorf("gw-admin can't be told to stop serving the gateway yet: %w", removeNotReady)), nil
	}
	if err != nil {
		return result, notReady, err
	}
	if target != nil {
		// Its inputs are those of the pods it tells: once they change, e.g. a
		// pod failing is replaced, a removal that failed is tried again.
		inputs := "removal " + targetInputs(slices.Concat(target.Pods, target.Terminating), target)
		if wait, lastErr := r.backoff.Wait(gateway.UID, inputs, time.Now()); wait > 0 {
			result.retryAfter = wait
			return result, errors.Join(notReady, lastErr), nil
		}
		if err := r.removeFrom(ctx, target, gateway, gatewayID); err != nil {
			if _, podsFailed := errors.AsType[gwadminsync.PodsError](err); !podsFailed {
				return result, notReady, err
			}
			removeErr := fmt.Errorf("failed to make gw-admin stop serving the gateway: %w", err)
			result.retryAfter, result.failed = r.backoff.Failed(gateway.UID, inputs, removeErr, time.Now()), true
			return result, errors.Join(notReady, removeErr), nil
		}
	}
	r.backoff.Forget(gateway.UID)
	r.removedFromGWAdmin.Store(gateway.UID, struct{}{})
	result.stoppedServing = true
	return result, notReady, nil
}

// cleanup makes every gw-admin pod stop serving the gateway, then removes the
// finalizer. When no gw-admin pod can be told, e.g. the GWAdmin doesn't exist
// (anymore), has no pod, or never published its API (see
// gwadminsync.NotReadyError.NothingToRemove), there is nothing to clean up.
// When its pods can't be told yet, e.g. one fails or its TLS material is
// missing, the deletion waits for them up to cleanupGracePeriod from the first
// attempt, which the gateway records, so that a restart of the operator
// doesn't start it over, trying again every cleanupRetryInterval at most.
func (r *Reconciler) cleanup(ctx context.Context, logger logr.Logger, gateway *eventgatewayv1alpha1.OnPremEventGateway, gatewayID uuid.UUID) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(gateway, FinalizerGWAdminCleanup) {
		return ctrl.Result{}, nil
	}
	// The deletion of the gateway goes on when the status of its entities
	// can't be set: it would be held by them otherwise.
	if err := r.reportEntitiesNotProgrammed(ctx, gateway, fmt.Sprintf("The OnPremEventGateway %s is being deleted", client.ObjectKeyFromObject(gateway))); err != nil {
		log.Error(logger, err, "failed to report the deletion of the OnPremEventGateway on its entities")
	}
	// The entities of the gateway are released: no reconcile of the gateway
	// would release them once it is gone. One that changed since it was read
	// triggers the gateway again, which releases it then, but an error doesn't
	// hold the deletion of the gateway: an entity left held is released once
	// it is deleted (see releaseOrphan).
	_, stale, err := r.holdEntities(ctx, gateway, nil)
	if err != nil {
		log.Error(logger, err, "failed to release the entities of the deleted OnPremEventGateway")
	}
	if stale {
		return ctrl.Result{}, nil
	}
	started, err := r.cleanupStarted(ctx, gateway)
	if err != nil {
		return ctrl.Result{}, err
	}
	target, removeErr := r.removalTarget(ctx, gateway)
	if removeErr == nil && target != nil {
		removeErr = r.removeFrom(ctx, target, gateway, gatewayID)
	}
	if removeErr != nil {
		if remaining := cleanupGracePeriod - time.Since(started); remaining > 0 {
			log.Debug(logger, "gw-admin can't be told to stop serving the deleted gateway yet, retrying",
				"remainingGracePeriod", remaining.String(), "reason", removeErr.Error())
			return ctrl.Result{RequeueAfter: max(min(remaining, cleanupRetryInterval), minCleanupRetryInterval)}, nil
		}
	}
	if err := r.deleteAccepted(ctx, gateway); err != nil {
		return ctrl.Result{}, err
	}
	_, res, err := patch.WithoutFinalizer(ctx, r.Client, gateway, FinalizerGWAdminCleanup)
	if apierrors.IsNotFound(err) {
		// Deleted already, e.g. by a reconcile of a stale gateway.
		return ctrl.Result{}, nil
	}
	if err != nil || !res.IsZero() {
		return res, err
	}
	if removeErr != nil {
		// Reported once the finalizer is removed: a finalizer patch that
		// conflicts is tried again without reporting it twice.
		log.Info(logger, "gw-admin can't be told to stop serving the deleted gateway, deleted it anyway",
			"gracePeriod", cleanupGracePeriod.String(), "reason", removeErr.Error())
		r.event(gateway, corev1.EventTypeWarning, eventReasonCleanupTimedOut, eventActionDelete,
			fmt.Sprintf("Deleted although some gw-admin pod may still serve it: none could be told to stop within %s: %v", cleanupGracePeriod, removeErr))
	}
	return res, nil
}

// cleanupStarted returns when the cleanup of the deleted gateway started,
// which it records on its first attempt.
func (r *Reconciler) cleanupStarted(ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway) (time.Time, error) {
	if started, err := time.Parse(time.RFC3339, gateway.GetAnnotations()[annotationCleanupStarted]); err == nil {
		return started, nil
	}
	now := time.Now()
	old := gateway.DeepCopy()
	if gateway.Annotations == nil {
		gateway.Annotations = map[string]string{}
	}
	gateway.Annotations[annotationCleanupStarted] = now.UTC().Format(time.RFC3339)
	if err := r.Patch(ctx, gateway, client.MergeFromWithOptions(old, client.MergeFromWithOptimisticLock{})); err != nil {
		return time.Time{}, fmt.Errorf("failed to record the start of the cleanup: %w", err)
	}
	return now, nil
}

// removalTarget returns the gw-admin to tell to stop serving the gateway, e.g.
// because the gateway is deleted or may not use the GWAdmin anymore, or nil
// when there is nothing to remove (see gwAdminNotReadyError.nothingToRemove).
// It returns a gwAdminNotReadyError when its pods can't be told yet.
func (r *Reconciler) removalTarget(ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway) (*gwadminsync.Target, error) {
	target, err := r.resolveGWAdmin(ctx, gateway, false)
	if notReady, ok := errors.AsType[gwAdminNotReadyError](err); ok && notReady.nothingToRemove {
		return nil, nil
	}
	return target, err
}

// removeFrom makes every gw-admin pod of the target stop serving the gateway.
// A pod still pending serves nothing: gw-admin keeps nothing across a
// restart. It returns a gwadminsync.PodsError when a gw-admin pod failed.
func (r *Reconciler) removeFrom(ctx context.Context, target *gwadminsync.Target, gateway *eventgatewayv1alpha1.OnPremEventGateway, gatewayID uuid.UUID) error {
	// The gateways the pods go on serving: those a pod can't be given whole
	// stay left out, as in the pushes (see expectedFor).
	expected, err := r.expectedFor(ctx, gateway, gatewayID, false)
	if err != nil {
		return err
	}
	_, err = r.GWAdminSync.ForEachPod(ctx, target, slices.Concat(target.Pods, target.Terminating),
		func(ctx context.Context, pod gwadminsync.Pod, gwAdmin gwadminapi.ClientInterface) error {
			return r.removeGateway(ctx, target, pod, gwAdmin, gatewayID, expected)
		})
	return err
}

// forgetDeleted lets through every change to a gateway, and forgets what the
// reconciles remember of a deleted one.
func (r *Reconciler) forgetDeleted() predicate.Funcs {
	return predicate.Funcs{
		DeleteFunc: func(e event.DeleteEvent) bool {
			r.forget(e.Object.GetUID())
			return true
		},
	}
}

// forget drops what the reconciles remember of a deleted gateway.
func (r *Reconciler) forget(uid types.UID) {
	r.removedFromGWAdmin.Delete(uid)
	r.accepted.Delete(uid)
	r.refusals.Delete(uid)
	r.reported.Delete(uid)
	r.keysRecovered.Delete(uid)
	r.acceptedRecovered.Delete(uid)
	r.servedInUse.Delete(uid)
	r.backoff.Forget(uid)
	r.pendingRetries().Forget(uid)
}

// servableChanged lets through the updates of a gateway that starts or stops
// telling a gw-admin pod can't be given it whole: the other gateways of its
// GWAdmin then wait for it, or no longer do (see expectedFor).
func servableChanged() predicate.Funcs {
	servable := func(obj client.Object) bool {
		gateway, ok := obj.(*eventgatewayv1alpha1.OnPremEventGateway)
		return !ok || !notServable(gateway)
	}
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc:  func(e event.UpdateEvent) bool { return servable(e.ObjectOld) != servable(e.ObjectNew) },
	}
}

// onlyDeletions lets through the deletions only.
func onlyDeletions() predicate.Funcs {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		UpdateFunc:  func(event.UpdateEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
}
