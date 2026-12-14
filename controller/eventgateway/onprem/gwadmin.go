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
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/samber/lo"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcfgconsts "github.com/kong/kong-operator/v2/api/common/consts"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminsync"
	"github.com/kong/kong-operator/v2/internal/utils/gwadminref"
)

// gwAdminNotReadyError tells the GWAdmin of a gateway can't be pushed to yet.
// It is not retried: a change of the GWAdmin, of a KongReferenceGrant of its
// namespace, of its Secrets or of its pods triggers the gateway again.
// gone tells the GWAdmin doesn't exist, with no pod of it left: no gw-admin
// pod serves the gateway.
func (e gwAdminNotReadyError) gone() bool {
	return !e.notAllowed && e.reason == eventgatewayv1alpha1.OnPremEventGatewayGWAdminNotFoundReason && !e.podsRunning
}

type gwAdminNotReadyError struct {
	msg string
	// reason is the reason of the GWAdminResolved condition of the gateway:
	// NotReady when empty.
	reason kcfgconsts.ConditionReason
	// nothingToRemove is true when no gw-admin pod Kong Operator could tell
	// to stop serving the gateway serves it (see
	// gwadminsync.NotReadyError.NothingToRemove).
	nothingToRemove bool
	// notAllowed is true when the gateway may not use the GWAdmin.
	notAllowed bool
	// gwAdmin is the GWAdmin, when it exists.
	gwAdmin *operatorv1alpha1.GWAdmin
	// podsRunning is true when the GWAdmin doesn't exist and its gw-admin
	// pods may still serve (see gwadminsync.NotReadyError.PodsRunning).
	podsRunning bool
}

func (e gwAdminNotReadyError) Error() string { return e.msg }

// resolvedReason returns the reason of the GWAdminResolved condition of the
// gateway.
func (e gwAdminNotReadyError) resolvedReason() kcfgconsts.ConditionReason {
	return cmp.Or(e.reason, eventgatewayv1alpha1.OnPremEventGatewayGWAdminNotReadyReason)
}

// resolveGWAdmin returns the gw-admin of the gateway. forPush tells the
// configuration is pushed: the gateway must be allowed to use the GWAdmin,
// and the GWAdmin must not be being deleted. Otherwise the pods are only told
// to stop serving the gateway, which a GWAdmin being deleted still does.
func (r *Reconciler) resolveGWAdmin(ctx context.Context, gateway *eventgatewayv1alpha1.OnPremEventGateway, forPush bool) (*gwadminsync.Target, error) {
	mode := gwadminsync.ForRemoval
	if forPush {
		reason, err := gwadminref.NotAllowed(ctx, r.Client, gateway)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			return nil, gwAdminNotReadyError{
				msg:        "The gateway may not use its GWAdmin: " + reason,
				reason:     eventgatewayv1alpha1.OnPremEventGatewayGWAdminRefNotPermittedReason,
				notAllowed: true,
			}
		}
		mode = gwadminsync.ForPush
	}
	target, err := r.GWAdminSync.Resolve(ctx, gateway.GWAdminKey(), mode)
	if notReady, ok := errors.AsType[gwadminsync.NotReadyError](err); ok {
		var reason kcfgconsts.ConditionReason
		if notReady.Cause == gwadminsync.CauseNotFound {
			reason = eventgatewayv1alpha1.OnPremEventGatewayGWAdminNotFoundReason
		}
		return nil, gwAdminNotReadyError{
			msg: notReady.Message, reason: reason, nothingToRemove: notReady.NothingToRemove, gwAdmin: notReady.GWAdmin,
			podsRunning: notReady.PodsRunning,
		}
	}
	return target, err
}

// itemExpected is the item recording the expected gateways set on a gw-admin
// pod (gwadminsync.Syncer.Record), as their idsKey: gw-admin can't be asked
// for them.
const itemExpected = "expected"

// push makes the gw-admin pod serve the configuration of the gateway: the
// gateway, its data plane certificates, its entities, then the gateways
// gw-admin must serve. It first asks the pod for the entities and the
// certificates of the gateway, and only writes what differs from what the pod
// holds: the entities, along with the version of the configuration, and the
// certificates it returns, and the expected gateways recorded of it. The
// certificates it holds that the configuration doesn't, e.g. one deleted,
// left out or moved to another gateway, or one of a gateway deleted earlier
// under the same id, are deleted. A pod that doesn't know the gateway, e.g.
// one restarted, as gw-admin keeps nothing across a restart, gets it all; one that knows it has it registered already, under
// its name and creation time, which don't change. Every call is idempotent.
// What the pod holds of each certificate once pushed is told to outcome.
//
// The certificates come before the entities: on a pod serving the gateway, an
// entity gw-admin rejects doesn't keep them from being trusted, nor reported
// Programmed. The expected
// gateways come last: a gw-admin pod turns ready once each of them is
// registered with its entities and a data plane certificate, and stays ready.
// A gateway the pod can't be given both is left out of them, so that it
// doesn't keep the pod, and the other gateways it serves, from turning ready.
// A certificate gw-admin rejects is trusted by no pod, and only reported on
// it (see pushOutcome): it doesn't fail the push, which the rest of the
// configuration doesn't depend on.
//
// A pod holding nothing of the gateway is given it whole, or not at all: when
// it can't be given the entities, as there are none to push, the pod refuses
// them, or a call fails, the gateway is kept off it (see offPod), rather than
// left registered with no entities. A configuration the pod refused is pushed
// again with the backoff of the push.
//
// Without withEntities, the entities the pod holds are left as they are, e.g.
// while the push is stopped with no configuration to push: the gateway and
// its data plane certificates are still pushed to a pod holding it, so that a
// certificate deleted stops being trusted.
//
// read is what the pod held when the pods were read, before any was written
// (see podsRead). A pod that wasn't read then, e.g. one found since, is read
// now.
//
// keepNewer tells the configuration pushed is the last one gw-admin accepted,
// in place of one that can't be pushed: a pod holding a newer revision keeps
// it. Otherwise such a pod fails the push with a newerRevisionError: what is
// pushed is decided before, from what every pod holds (see pushTo), so that
// only a pod that wasn't read then can.
func (r *Reconciler) push(
	ctx context.Context,
	target *gwadminsync.Target,
	pod gwadminsync.Pod,
	gwAdmin gwadminapi.ClientInterface,
	config gatewayConfig,
	cfg configuration,
	gatewayID uuid.UUID,
	expected []uuid.UUID,
	outcome *pushOutcome,
	read *podsRead,
	withEntities bool,
	keepNewer bool,
) error {
	was, ok := read.of(pod)
	if !ok {
		was.held, was.found, was.err = getEntities(ctx, gwAdmin, gatewayID)
	}
	if was.err != nil {
		return was.err
	}
	held, found := was.held, was.found
	var err error
	// holds tells the pod holds entities of the gateway, posted with the
	// version of their configuration, which always names the operator.
	holds := found && held.ConfigVersion != (gwadminapi.GatewayConfigVersion{})
	if !holds && !withEntities {
		// Nothing to give a pod holding nothing, e.g. one restarted while the
		// push is stopped with no configuration to push: the gateway is kept
		// off it (see offPod), for good while the push is stopped.
		if err := offPod(ctx, gwAdmin, pod, gatewayID, found, outcome, true); err != nil {
			return err
		}
		read.off(pod)
		// Told again only while it may have lost them: a pod serving passed
		// the readiness gate already, and keeps the gateway off on every
		// reconcile of a gateway whose push is stopped.
		return r.setExpectedOn(ctx, target, pod, gwAdmin, without(expected, gatewayID), !found && !pod.Serving)
	}
	// fail returns the error of a push to a pod that held nothing of the
	// gateway: the gateway is taken off it again, rather than left there
	// with no entities. Only gw-admin refusing what it was pushed keeps the
	// gateway from being given to a pod for good: the pod is then told the
	// gateways it serves but this one, so that it can turn ready for them.
	// Any other error, e.g. a timeout, is tried again, and the pod waits for
	// the gateway, as for any other.
	fail := func(err error) error {
		if holds {
			return err
		}
		refused := isRefusal(err)
		if offErr := offPod(ctx, gwAdmin, pod, gatewayID, true, outcome, refused); offErr != nil {
			return errors.Join(err, offErr)
		}
		read.off(pod)
		if !refused {
			return err
		}
		return errors.Join(err, r.setExpectedOn(ctx, target, pod, gwAdmin, without(expected, gatewayID), true))
	}
	if !found {
		if err := gwadminsync.Call("register the gateway", func() (*http.Response, error) {
			return gwAdmin.UpdateEventGateway(ctx, gatewayID, config.Gateway)
		}); err != nil {
			return fail(err)
		}
	}
	// A gateway just registered holds no certificates: gw-admin deletes
	// those of a gateway with it, e.g. one that may not use its GWAdmin
	// anymore, registered again under the same id once it may.
	var certificates map[uuid.UUID]gwadminapi.EventGatewayDataPlaneCertificateOnPrem
	if found {
		if certificates, err = getCertificates(ctx, gwAdmin, gatewayID); err != nil {
			return fail(err)
		}
	}
	if err := pushCertificates(ctx, pod, gwAdmin, gatewayID, cfg, certificates, outcome); err != nil {
		return fail(err)
	}
	same, err := sameEntitiesFor(held.Entities, cfg.pushedKey, cfg.orderedPolicyLists())
	if err != nil {
		return fail(err)
	}
	// A pod is never pushed an older revision than it holds: gw-admin
	// refuses it, and a keg it serves keeps the newer one it runs. A pod
	// holding a newer revision than the last one accepted, pushed in place
	// of a configuration that can't be, keeps it.
	newer := withEntities && holds && held.ConfigVersion.DataVersion > config.Version.DataVersion
	if newer && !keepNewer {
		return newerRevisionError{held: int64(held.ConfigVersion.DataVersion), recorded: int64(config.Version.DataVersion)}
	}
	switch {
	case newer || !withEntities:
	case !found || !same || held.ConfigVersion != config.Version:
		if err := putEntities(ctx, gwAdmin, gatewayID, config, cfg); err != nil {
			// A call gw-admin didn't answer, or answered with a server error,
			// may have been applied: a static key it held may be served.
			if respErr, ok := errors.AsType[gwadminsync.ResponseError](err); !ok || respErr.StatusCode >= http.StatusInternalServerError {
				outcome.sentEntities(pod)
			}
			if isRefusal(err) {
				outcome.refuse(pod, cfg, err)
			}
			return fail(err)
		}
		holds = true
		outcome.accept(pod)
	default:
		// The pod holds the entities of the revision: it accepted them.
		outcome.accept(pod)
	}
	// A pod turns ready once every gateway it is told it serves has its
	// entities and a data plane certificate there, e.g. one gw-admin
	// rejected: one it lacks either is left out, so that it doesn't keep the
	// pod from serving the others.
	served := expected
	if !holds || !outcome.holdsCertificate(pod, cfg.certificates) {
		served = without(expected, gatewayID)
		outcome.incomplete(pod)
	} else {
		outcome.complete(pod)
	}
	// The pod holds the entities now, whether or not what follows fails: a
	// static key pushed may be served to data planes.
	if withEntities {
		outcome.sentEntities(pod)
	}
	// A pod that doesn't know the gateway may have lost the expected gateways
	// too.
	return r.setExpectedOn(ctx, target, pod, gwAdmin, served, !found)
}

// setExpectedOn sets the gateways the gw-admin pod serves, unless they are the
// ones it was last told, and always when the pod may have lost them.
func (r *Reconciler) setExpectedOn(
	ctx context.Context, target *gwadminsync.Target, pod gwadminsync.Pod, gwAdmin gwadminapi.ClientInterface, expected []uuid.UUID, lost bool,
) error {
	if !lost && r.GWAdminSync.Recorded(target, pod, itemExpected) == expectedRecord(expected) {
		return nil
	}
	return r.setExpected(ctx, target, pod, gwAdmin, expected)
}

// putEntities pushes the entities of the configuration to the gw-admin pod.
func putEntities(ctx context.Context, gwAdmin gwadminapi.ClientInterface, gatewayID uuid.UUID, config gatewayConfig, cfg configuration) error {
	return gwadminsync.CallDescribingFields("push the entities of the gateway", cfg.describeField, func() (*http.Response, error) {
		return gwAdmin.UpdateEventGatewayEntities(ctx, gatewayID, gwadminapi.GatewayEntities{ConfigVersion: config.Version, Entities: config.Entities})
	})
}

// offPod keeps the gateway off the gw-admin pod, which holds no entities of it:
// registered there, it would serve it to the data planes as an empty
// configuration, and a keg pulling it would drop every listener and virtual
// cluster it runs. Unknown to the pod, the gateway is refused to them, and keg
// keeps running the configuration it has. registered tells the pod may know
// it, which is then deleted, with the certificates registered with it.
// lasting tells the pod can't be given the gateway until its configuration
// changes, e.g. as gw-admin refused it, rather than until the push is tried
// again (see Reconciler.expectedFor).
func offPod(
	ctx context.Context, gwAdmin gwadminapi.ClientInterface, pod gwadminsync.Pod, gatewayID uuid.UUID, registered bool, outcome *pushOutcome, lasting bool,
) error {
	if lasting {
		outcome.incomplete(pod)
	}
	if !registered {
		return nil
	}
	err := gwadminsync.Call("delete the gateway", func() (*http.Response, error) {
		return gwAdmin.DeleteEventGateway(ctx, gatewayID)
	})
	if err != nil && !gwadminsync.IsNotFound(err) {
		return err
	}
	outcome.drop(pod)
	return nil
}

// isRefusal tells the gw-admin pod refused what it was pushed, e.g. entities
// it doesn't validate, rather than failed to take it.
func isRefusal(err error) bool {
	respErr, ok := errors.AsType[gwadminsync.ResponseError](err)
	return ok && (respErr.StatusCode == http.StatusBadRequest || respErr.StatusCode == http.StatusUnprocessableEntity)
}

// without returns the ids but the one.
func without(ids []uuid.UUID, id uuid.UUID) []uuid.UUID {
	return slices.DeleteFunc(slices.Clone(ids), func(other uuid.UUID) bool { return other == id })
}

// pushCertificates makes the gw-admin pod hold the data plane certificates
// of the configuration, as they are, and only them: those it holds
// otherwise, given, are deleted first, then those it doesn't hold as they
// are registered, telling outcome which it holds once done, and which it
// rejects: such a certificate isn't trusted with what it held before either.
func pushCertificates(
	ctx context.Context, pod gwadminsync.Pod, gwAdmin gwadminapi.ClientInterface, gatewayID uuid.UUID, cfg configuration,
	held map[uuid.UUID]gwadminapi.EventGatewayDataPlaneCertificateOnPrem, outcome *pushOutcome,
) error {
	if err := removeUnheld(ctx, gwAdmin, gatewayID, cfg, held, false); err != nil {
		return err
	}
	for _, cert := range cfg.certificates {
		current, ok := held[cert.id]
		if ok && sameCertificate(current, cert.body) {
			outcome.hold(cert, pod)
			continue
		}
		err := gwadminsync.Call(fmt.Sprintf("register the data plane certificate %s", cert.key), func() (*http.Response, error) {
			return gwAdmin.UpdateEventGatewayDataPlaneCertificate(ctx, gatewayID, cert.id, cert.body)
		})
		switch {
		case err == nil:
			outcome.hold(cert, pod)
		case rejectedByGWAdmin(err):
			if ok {
				if err := removeCertificate(ctx, gwAdmin, gatewayID, cert.id, cert.key.String()); err != nil {
					return err
				}
			}
			outcome.reject(cert, pod, err)
		default:
			return err
		}
	}
	return nil
}

// removeUnconfigured makes the gw-admin pod stop trusting the data plane
// certificates of the gateway the configuration doesn't hold as they are,
// e.g. a terminating one, which isn't pushed to: a certificate replaced in
// its Secret, e.g. a compromised one, is removed, not registered again.
func removeUnconfigured(ctx context.Context, gwAdmin gwadminapi.ClientInterface, gatewayID uuid.UUID, cfg configuration) error {
	held, err := getCertificates(ctx, gwAdmin, gatewayID)
	if err != nil {
		return err
	}
	return removeUnheld(ctx, gwAdmin, gatewayID, cfg, held, true)
}

// removeUnheld deletes those of the data plane certificates the gw-admin pod
// holds, given, that the configuration doesn't, and, when changed is set,
// those it holds otherwise than the configuration does.
func removeUnheld(
	ctx context.Context, gwAdmin gwadminapi.ClientInterface, gatewayID uuid.UUID, cfg configuration,
	held map[uuid.UUID]gwadminapi.EventGatewayDataPlaneCertificateOnPrem, changed bool,
) error {
	configured := make(map[uuid.UUID]dataPlaneCertificate, len(cfg.certificates))
	for _, cert := range cfg.certificates {
		configured[cert.id] = cert
	}
	for _, id := range slices.SortedFunc(maps.Keys(held), func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) }) {
		if cert, ok := configured[id]; ok && (!changed || sameCertificate(held[id], cert.body)) {
			continue
		}
		if err := removeCertificate(ctx, gwAdmin, gatewayID, id, "with id "+id.String()); err != nil {
			return err
		}
	}
	return nil
}

// sameCertificate tells whether the data plane certificate gw-admin holds is
// the one the request registers.
func sameCertificate(held gwadminapi.EventGatewayDataPlaneCertificateOnPrem, body gwadminapi.UpsertEventGatewayDataPlaneCertificateRequestOnPrem) bool {
	return held.Certificate == body.Certificate && held.CreatedAt.Equal(body.CreatedAt) &&
		lo.FromPtr(held.Name) == lo.FromPtr(body.Name) && lo.FromPtr(held.Description) == lo.FromPtr(body.Description)
}

// rejectedByGWAdmin tells gw-admin rejected what the call sent, e.g. a
// created_at it doesn't accept: sending it again gets the same answer.
func rejectedByGWAdmin(err error) bool {
	respErr, ok := errors.AsType[gwadminsync.ResponseError](err)
	return ok && (respErr.StatusCode == http.StatusBadRequest || respErr.StatusCode == http.StatusUnprocessableEntity)
}

// removeCertificate makes the gw-admin pod stop trusting the data plane
// certificate of the gateway, named name in errors. A certificate gw-admin
// doesn't know is removed already.
func removeCertificate(ctx context.Context, gwAdmin gwadminapi.ClientInterface, gatewayID, id uuid.UUID, name string) error {
	err := gwadminsync.Call("remove the data plane certificate "+name, func() (*http.Response, error) {
		return gwAdmin.DeleteEventGatewayDataPlaneCertificate(ctx, gatewayID, id)
	})
	if err != nil && !gwadminsync.IsNotFound(err) {
		return err
	}
	return nil
}

// getCertificates returns the data plane certificates gw-admin holds for the
// gateway, by id: none for a gateway it doesn't know.
func getCertificates(
	ctx context.Context, gwAdmin gwadminapi.ClientInterface, gatewayID uuid.UUID,
) (map[uuid.UUID]gwadminapi.EventGatewayDataPlaneCertificateOnPrem, error) {
	const action = "read the data plane certificates of the gateway"
	resp, err := gwAdmin.ListEventGatewayDataPlaneCertificates(ctx, gatewayID)
	if err != nil {
		return nil, fmt.Errorf("failed to %s: %w", action, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err := gwadminsync.CheckResponse(action, resp, nil)
		switch {
		case gwadminsync.IsNotFound(err):
			return nil, nil
		case err == nil:
			return nil, fmt.Errorf("failed to %s: gw-admin returned %s, not %d", action, resp.Status, http.StatusOK)
		}
		return nil, err
	}
	parsed, err := gwadminapi.ParseListEventGatewayDataPlaneCertificatesResponse(resp)
	if err != nil {
		return nil, fmt.Errorf("failed to %s: %w", action, err)
	}
	if parsed.JSON200 == nil {
		return nil, fmt.Errorf("failed to %s: gw-admin returned %s without a JSON body", action, resp.Status)
	}
	held := make(map[uuid.UUID]gwadminapi.EventGatewayDataPlaneCertificateOnPrem, len(parsed.JSON200.Data))
	for _, cert := range parsed.JSON200.Data {
		held[cert.Id] = cert
	}
	return held, nil
}

// pushOutcome is what a push tells of each gw-admin pod it reaches: which
// hold each data plane certificate of the configuration as it is, and which
// rejected it, with the reason; which hold the entities of the revision
// pushed, and which refused them; which can be given the gateway whole. The
// pods of a push are pushed to at once. A nil one is told nothing, and tells
// nothing.
type pushOutcome struct {
	mu sync.Mutex
	// heldBy holds, by certificate id, the keys of the pods holding it.
	heldBy map[uuid.UUID]map[string]bool
	// rejectedBy holds, by certificate id, the reason of each pod, by name,
	// that rejected it.
	rejectedBy map[uuid.UUID]map[string]string
	// failedOn holds, by key, the pods whose push failed: one that doesn't
	// hold a certificate may have failed before it got to it.
	failedOn map[string]bool
	// entitiesOn holds, by key, the pods that may hold the entities of the
	// configuration, even when their push failed.
	entitiesOn map[string]bool
	// incompleteOn holds, by key, the pods that can't be given the gateway
	// whole, with its entities and a data plane certificate (see push).
	incompleteOn map[string]bool
	// acceptedOn holds, by key, the pods holding the entities of the revision
	// pushed.
	acceptedOn map[string]bool
	// refusedOn holds the pods that refused the entities pushed.
	refusedOn []gwadminsync.Pod
	// refusedObjects holds, by object (see ownerOf), what gw-admin refuses of
	// the entity of each object it names.
	refusedObjects map[string][]string
}

func newPushOutcome() *pushOutcome {
	return &pushOutcome{
		heldBy: map[uuid.UUID]map[string]bool{}, rejectedBy: map[uuid.UUID]map[string]string{},
		failedOn: map[string]bool{}, entitiesOn: map[string]bool{}, incompleteOn: map[string]bool{},
		acceptedOn: map[string]bool{}, refusedObjects: map[string][]string{},
	}
}

// accept tells the pod holds the entities of the revision pushed.
func (o *pushOutcome) accept(pod gwadminsync.Pod) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.acceptedOn[pod.Key()] = true
}

// holdsPushed tells the pod, by key, holds the entities of the revision
// pushed.
func (o *pushOutcome) holdsPushed(pod string) bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.acceptedOn[pod]
}

// anyAccepted tells a pod holds the entities of the revision pushed.
func (o *pushOutcome) anyAccepted() bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.acceptedOn) > 0
}

// refuse tells the pod refused the entities pushed, with the error, and
// records what it refuses of the objects of cfg it names. gw-admin names an
// object by a field of its entity, which it reports apart from its message
// (see configuration.objectOfField), or, for the errors it reports with no
// field, by the id of its entity in the text of its message, e.g. "policy
// <id>: invalid expression": only that second form depends on how gw-admin
// words its message, and an object it stops naming so is no longer marked,
// while the gateway still tells the refusal.
func (o *pushOutcome) refuse(pod gwadminsync.Pod, cfg configuration, err error) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.refusedOn = append(o.refusedOn, pod)
	respErr, ok := errors.AsType[gwadminsync.ResponseError](err)
	if !ok {
		return
	}
	record := func(owner, problem string) {
		if !slices.Contains(o.refusedObjects[owner], problem) {
			o.refusedObjects[owner] = append(o.refusedObjects[owner], problem)
		}
	}
	// What gw-admin tells, each on its own: its invalid fields, or its
	// message when it reports none.
	problems := make([]string, 0, len(respErr.Invalid))
	for _, invalid := range respErr.Invalid {
		problem := fmt.Sprintf("%s: %s", cfg.describeField(invalid.Field), invalid.Reason)
		problems = append(problems, problem)
		if owner, ok := cfg.objectOfField(invalid.Field); ok {
			record(owner, problem)
		}
	}
	if len(problems) == 0 {
		problems = append(problems, respErr.Message)
	}
	for _, e := range cfg.included {
		id, ok := entityIDOf(e.obj)
		if !ok {
			continue
		}
		owner := ownerOf(reflect.TypeOf(e.obj).Elem().Name(), e.obj)
		for _, problem := range problems {
			if strings.Contains(problem, id.String()) {
				record(owner, problem)
			}
		}
	}
}

// refused returns the pods that refused the entities pushed, and what
// gw-admin refuses of each object it names.
func (o *pushOutcome) refused() ([]gwadminsync.Pod, map[string][]string) {
	if o == nil {
		return nil, nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.refusedOn), maps.Clone(o.refusedObjects)
}

// complete tells the pod was given the gateway whole after all.
func (o *pushOutcome) complete(pod gwadminsync.Pod) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.incompleteOn, pod.Key())
}

// drop tells the pod holds no certificate of the gateway anymore, e.g. as the
// gateway was deleted from it.
func (o *pushOutcome) drop(pod gwadminsync.Pod) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, pods := range o.heldBy {
		delete(pods, pod.Key())
	}
}

// incomplete tells the pod can't be given the gateway whole.
func (o *pushOutcome) incomplete(pod gwadminsync.Pod) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.incompleteOn[pod.Key()] = true
}

// anyIncomplete tells a pod can't be given the gateway whole.
func (o *pushOutcome) anyIncomplete() bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.incompleteOn) > 0
}

// holdsCertificate tells the pod holds one of the certificates, when there are
// any: a gateway with none is left out of the expected gateways already (see
// expectedFor).
func (o *pushOutcome) holdsCertificate(pod gwadminsync.Pod, certificates []dataPlaneCertificate) bool {
	if o == nil || len(certificates) == 0 {
		return true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.ContainsFunc(certificates, func(cert dataPlaneCertificate) bool { return o.heldBy[cert.id][pod.Key()] })
}

// acceptedBy tells one of the pods holds the entities it was pushed.
func (o *pushOutcome) acceptedBy(pods []gwadminsync.Pod) bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.ContainsFunc(pods, func(pod gwadminsync.Pod) bool { return o.acceptedOn[pod.Key()] })
}

// failed returns how many pods the push failed on.
func (o *pushOutcome) failed() int {
	if o == nil {
		return 0
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.failedOn)
}

// fail tells the push to the pod failed.
func (o *pushOutcome) fail(pod gwadminsync.Pod) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.failedOn[pod.Key()] = true
}

// sentEntities tells the pod may hold the entities of the configuration.
func (o *pushOutcome) sentEntities(pod gwadminsync.Pod) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.entitiesOn[pod.Key()] = true
}

// mayHoldEntities tells the pod may hold the entities of the configuration.
func (o *pushOutcome) mayHoldEntities(pod gwadminsync.Pod) bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.entitiesOn[pod.Key()]
}

// hold tells the pod holds the certificate, as it is.
func (o *pushOutcome) hold(cert dataPlaneCertificate, pod gwadminsync.Pod) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.heldBy[cert.id] == nil {
		o.heldBy[cert.id] = map[string]bool{}
	}
	o.heldBy[cert.id][pod.Key()] = true
}

// reject tells the pod rejected the certificate, with the error.
func (o *pushOutcome) reject(cert dataPlaneCertificate, pod gwadminsync.Pod, err error) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.rejectedBy[cert.id] == nil {
		o.rejectedBy[cert.id] = map[string]string{}
	}
	o.rejectedBy[cert.id][pod.Name] = err.Error()
}

// held reports whether every gw-admin pod of the target the push didn't find
// pending holds the certificate, and names those that don't, those of them
// whose push failed apart, as they may hold it still, and those that
// rejected it, with the reason. A pod pending, e.g. starting, or on a node
// cut off, serves no data plane: it gets every certificate before it turns
// ready (see push).
func (o *pushOutcome) held(
	target *gwadminsync.Target, pending []gwadminsync.Pod, cert dataPlaneCertificate,
) (held bool, missing, unconfirmed []string, rejected map[string]string) {
	if o == nil {
		return false, nil, nil, nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	reached := 0
	for _, pod := range target.Pods {
		if slices.Contains(pending, pod) {
			continue
		}
		reached++
		switch {
		case o.heldBy[cert.id][pod.Key()]:
		case o.failedOn[pod.Key()]:
			unconfirmed = append(unconfirmed, pod.Name)
		default:
			missing = append(missing, pod.Name)
		}
	}
	return reached > 0 && len(missing) == 0 && len(unconfirmed) == 0, missing, unconfirmed, o.rejectedBy[cert.id]
}

// getEntities returns the entities gw-admin holds for the gateway, with the
// version of the configuration they were sent with, and whether it knows the
// gateway at all.
func getEntities(ctx context.Context, gwAdmin gwadminapi.ClientInterface, gatewayID uuid.UUID) (gwadminapi.GatewayEntities, bool, error) {
	const action = "read the entities of the gateway"
	resp, err := gwAdmin.GetEventGatewayEntities(ctx, gatewayID)
	if err != nil {
		return gwadminapi.GatewayEntities{}, false, fmt.Errorf("failed to %s: %w", action, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err := gwadminsync.CheckResponse(action, resp, nil)
		switch {
		case gwadminsync.IsNotFound(err):
			return gwadminapi.GatewayEntities{}, false, nil
		case err == nil:
			return gwadminapi.GatewayEntities{}, false, fmt.Errorf("failed to %s: gw-admin returned %s, not %d", action, resp.Status, http.StatusOK)
		}
		return gwadminapi.GatewayEntities{}, false, err
	}
	parsed, err := gwadminapi.ParseGetEventGatewayEntitiesResponse(resp)
	if err != nil {
		return gwadminapi.GatewayEntities{}, false, fmt.Errorf("failed to %s: %w", action, err)
	}
	if parsed.JSON200 == nil {
		return gwadminapi.GatewayEntities{}, false, fmt.Errorf("failed to %s: gw-admin returned %s without a JSON body", action, resp.Status)
	}
	return *parsed.JSON200, true, nil
}

// idsKey returns the ids, sorted, as one string, to tell whether the
// expected gateways changed since they were set.
func idsKey(ids []uuid.UUID) string {
	keys := make([]string, 0, len(ids))
	for _, id := range ids {
		keys = append(keys, id.String())
	}
	slices.Sort(keys)
	return strings.Join(keys, ",")
}

// noEntities returns the entities of a gateway that has none: gw-admin
// requires every list.
func noEntities() gwadminapi.GatewayEntitySet {
	return gwadminapi.GatewayEntitySet{
		BackendClusters:  []gwadminapi.EventGatewayBackendClusterOnPrem{},
		Listeners:        []gwadminapi.EventGatewayListenerOnPrem{},
		SchemaRegistries: []gwadminapi.EventGatewaySchemaRegistryOnPrem{},
		StaticKeys:       []gwadminapi.EventGatewayStaticKeyOnPrem{},
		TlsTrustBundles:  []gwadminapi.EventGatewayTLSTrustBundleOnPrem{},
		VirtualClusters:  []gwadminapi.EventGatewayVirtualClusterOnPrem{},
	}
}

// removeGateway makes the gw-admin pod stop serving the gateway: it is left
// out of the gateways gw-admin serves, then deleted with its entities and its
// data plane certificates. It is sent in full every time: it only runs when
// the gateway is deleted or may not use its GWAdmin anymore, once.
func (r *Reconciler) removeGateway(
	ctx context.Context,
	target *gwadminsync.Target,
	pod gwadminsync.Pod,
	gwAdmin gwadminapi.ClientInterface,
	gatewayID uuid.UUID,
	expected []uuid.UUID,
) error {
	if err := r.setExpected(ctx, target, pod, gwAdmin, expected); err != nil {
		return err
	}
	err := gwadminsync.Call("delete the gateway", func() (*http.Response, error) {
		return gwAdmin.DeleteEventGateway(ctx, gatewayID)
	})
	// A gateway gw-admin doesn't know is deleted already.
	if err != nil && !gwadminsync.IsNotFound(err) {
		return err
	}
	return nil
}

// setExpected sets the gateways the gw-admin pod serves, and records them.
// They are unrecorded first: a call that fails may still be applied, and what
// was recorded before isn't what the pod holds anymore.
func (r *Reconciler) setExpected(
	ctx context.Context, target *gwadminsync.Target, pod gwadminsync.Pod, gwAdmin gwadminapi.ClientInterface, expected []uuid.UUID,
) error {
	r.GWAdminSync.Unrecord(target, pod, itemExpected)
	if err := gwadminsync.Call("set the gateways gw-admin serves", func() (*http.Response, error) {
		return gwAdmin.SetExpectedEventGateways(ctx, gwadminapi.ExpectedEventGateways{EventGatewayIds: expected})
	}); err != nil {
		return err
	}
	r.GWAdminSync.Record(target, pod, itemExpected, expectedRecord(expected))
	return nil
}

// expectedRecord returns what is recorded of the expected gateways set on a
// pod: never empty, so that no gateway set isn't taken for nothing recorded,
// e.g. after a restart of the operator.
func expectedRecord(expected []uuid.UUID) string {
	return "set:" + idsKey(expected)
}

// newerRevisionError tells a gw-admin pod holds a newer revision of the
// gateway than the one it records, e.g. as its status was restored from a
// backup.
type newerRevisionError struct {
	held, recorded int64
}

func (e newerRevisionError) Error() string {
	return fmt.Sprintf("the gw-admin pod holds revision %d of the gateway, newer than the one recorded, %d: it isn't pushed an older one",
		e.held, e.recorded)
}

// uidV4 returns the UID of the object as a version 4 UUID, which gw-admin
// requires as an id.
func uidV4(obj client.Object) (uuid.UUID, bool) {
	id, err := uuid.Parse(string(obj.GetUID()))
	return id, err == nil && id.Version() == 4
}

// createdAt returns the creation time of the object, as gw-admin requires it:
// UTC, whole seconds.
func createdAt(obj client.Object) time.Time {
	return obj.GetCreationTimestamp().UTC().Truncate(time.Second)
}
