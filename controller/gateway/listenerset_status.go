package gateway

import (
	"context"
	"fmt"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/controller/pkg/op"
	"github.com/kong/kong-operator/v2/controller/pkg/patch"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
)

// listenerProgrammedSignal is the Programmed status and reason applied to a
// ListenerSet's listeners and to the set-level Programmed condition.
type listenerProgrammedSignal struct {
	Status metav1.ConditionStatus
	Reason gatewayv1.ListenerConditionReason
}

const (
	hostnameConflictMessage = "conflicts with another listener on the same hostname and port"
	protocolConflictMessage = "conflicts with another listener on the same port with a different protocol"
)

// conflictMessage returns the generic, non-identifying message for a conflict
// reason; it never names the winning listener's object.
func conflictMessage(reason gatewayv1.ListenerConditionReason) string {
	switch reason {
	case gatewayv1.ListenerReasonHostnameConflict:
		return hostnameConflictMessage
	case gatewayv1.ListenerReasonProtocolConflict:
		return protocolConflictMessage
	default:
		return ""
	}
}

// listenerSetPortUnavailableMessage names only the refused listener's own port.
func listenerSetPortUnavailableMessage(port gatewayv1.PortNumber) string {
	return fmt.Sprintf("Port %d maps to a Kong port that another listener already uses.", port)
}

// buildListenerSetStatus builds the status of a ListenerSet from the effective
// listener entries of that set.
func buildListenerSetStatus(
	set gatewayv1.ListenerSet,
	entries []effectiveListener,
	signal listenerProgrammedSignal,
) gatewayv1.ListenerSetStatus {
	listeners := make([]gatewayv1.ListenerEntryStatus, 0, len(entries))
	var acceptedCount int
	hasInvalid := false

	for _, entry := range entries {
		acceptedCond := metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionAccepted),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.ListenerReasonAccepted),
			ObservedGeneration: set.Generation,
			LastTransitionTime: metav1.Now(),
		}
		if entry.Accepted {
			acceptedCount++
		} else {
			hasInvalid = true
			acceptedCond.Status = metav1.ConditionFalse
			acceptedCond.Reason = string(entry.Reason)
			if entry.Reason == gatewayv1.ListenerReasonPortUnavailable {
				acceptedCond.Message = listenerSetPortUnavailableMessage(entry.Listener.Port)
			}
		}

		conflictedCond := metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionConflicted),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.ListenerReasonNoConflicts),
			ObservedGeneration: set.Generation,
			LastTransitionTime: metav1.Now(),
		}
		if msg := conflictMessage(entry.Reason); msg != "" {
			conflictedCond.Status = metav1.ConditionTrue
			conflictedCond.Reason = string(entry.Reason)
			conflictedCond.Message = msg
		}

		programmedCond := metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionProgrammed),
			Status:             signal.Status,
			Reason:             string(signal.Reason),
			ObservedGeneration: set.Generation,
			LastTransitionTime: metav1.Now(),
		}
		if !entry.Accepted && entry.Reason == gatewayv1.ListenerReasonPortUnavailable {
			programmedCond.Status = metav1.ConditionFalse
			programmedCond.Reason = string(gatewayv1.ListenerReasonInvalid)
			programmedCond.Message = "Listener is not accepted: its port is unavailable."
		}

		listeners = append(listeners, gatewayv1.ListenerEntryStatus{
			Name:       entry.Listener.Name,
			Conditions: []metav1.Condition{conflictedCond, acceptedCond, programmedCond},
			// Keep the slice non-nil: Gateway API CRDs before v1.5 require supportedKinds.
			SupportedKinds: []gatewayv1.RouteGroupKind{},
		})
	}

	acceptedCond := metav1.Condition{
		Type:               string(gatewayv1.ListenerSetConditionAccepted),
		Status:             metav1.ConditionTrue,
		Reason:             string(gatewayv1.ListenerSetReasonAccepted),
		Message:            "All listeners are accepted.",
		ObservedGeneration: set.Generation,
		LastTransitionTime: metav1.Now(),
	}
	switch {
	case hasInvalid && acceptedCount == 0:
		acceptedCond.Status = metav1.ConditionFalse
		acceptedCond.Reason = string(gatewayv1.ListenerSetReasonListenersNotValid)
		acceptedCond.Message = "No listeners are accepted."
	case hasInvalid:
		acceptedCond.Reason = string(gatewayv1.ListenerSetReasonListenersNotValid)
		acceptedCond.Message = "Some listeners are not accepted."
	}

	programmedReason := gatewayv1.ListenerSetReasonPending
	if signal.Status == metav1.ConditionTrue {
		programmedReason = gatewayv1.ListenerSetReasonProgrammed
	}
	programmedCond := metav1.Condition{
		Type:               string(gatewayv1.ListenerSetConditionProgrammed),
		Status:             signal.Status,
		Reason:             string(programmedReason),
		ObservedGeneration: set.Generation,
		LastTransitionTime: metav1.Now(),
	}

	return gatewayv1.ListenerSetStatus{
		Conditions: []metav1.Condition{acceptedCond, programmedCond},
		Listeners:  listeners,
	}
}

// applyListenerProgrammedSignal updates the Programmed conditions of a set status
// for the given signal. Listeners refused for PortUnavailable or unresolved
// references keep their Programmed=False and are not overwritten.
func applyListenerProgrammedSignal(status *gatewayv1.ListenerSetStatus, signal listenerProgrammedSignal) {
	for i := range status.Listeners {
		conditions := status.Listeners[i].Conditions
		accepted := apimeta.FindStatusCondition(conditions, string(gatewayv1.ListenerConditionAccepted))
		if accepted != nil && accepted.Status == metav1.ConditionFalse &&
			accepted.Reason == string(gatewayv1.ListenerReasonPortUnavailable) {
			continue
		}
		resolved := apimeta.FindStatusCondition(conditions, string(gatewayv1.ListenerConditionResolvedRefs))
		if resolved != nil && resolved.Status == metav1.ConditionFalse {
			continue
		}
		if cond := apimeta.FindStatusCondition(conditions, string(gatewayv1.ListenerConditionProgrammed)); cond != nil {
			cond.Status = signal.Status
			cond.Reason = string(signal.Reason)
			cond.Message = ""
		}
	}
	for i := range status.Conditions {
		if status.Conditions[i].Type != string(gatewayv1.ListenerSetConditionProgrammed) {
			continue
		}
		status.Conditions[i].Status = signal.Status
		if signal.Status == metav1.ConditionTrue {
			status.Conditions[i].Reason = string(gatewayv1.ListenerSetReasonProgrammed)
		} else {
			status.Conditions[i].Reason = string(gatewayv1.ListenerSetReasonPending)
		}
	}
}

// gatewayListenerProgrammedSignal returns the Programmed signal for the set
// listeners from the Gateway's DataPlane readiness. This is the single seam
// where InPlaceReload will read appliedSockets and ListenersProgrammed instead.
func gatewayListenerProgrammedSignal(ready bool) listenerProgrammedSignal {
	if ready {
		return listenerProgrammedSignal{Status: metav1.ConditionTrue, Reason: gatewayv1.ListenerReasonProgrammed}
	}
	return listenerProgrammedSignal{Status: metav1.ConditionFalse, Reason: gatewayv1.ListenerReasonPending}
}

// buildListenerSetNotAllowedStatus is the status of a set that targets the Gateway
// but that spec.allowedListeners of the Gateway does not allow. The message does not
// echo the parent's allowedListeners or its name.
func buildListenerSetNotAllowedStatus(set gatewayv1.ListenerSet) gatewayv1.ListenerSetStatus {
	return gatewayv1.ListenerSetStatus{
		Conditions: []metav1.Condition{
			{
				Type:               string(gatewayv1.ListenerSetConditionAccepted),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerSetReasonNotAllowed),
				Message:            "The Gateway does not allow ListenerSets from this namespace.",
				ObservedGeneration: set.Generation,
				LastTransitionTime: metav1.Now(),
			},
			{
				Type:               string(gatewayv1.ListenerSetConditionProgrammed),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerSetReasonPending),
				ObservedGeneration: set.Generation,
				LastTransitionTime: metav1.Now(),
			},
		},
		Listeners: []gatewayv1.ListenerEntryStatus{},
	}
}

// buildListenerSetParentNotAcceptedStatus is the status of a set whose parent
// Gateway is gone or not accepted. It carries no listener status and never names
// the parent object.
func buildListenerSetParentNotAcceptedStatus(set gatewayv1.ListenerSet) gatewayv1.ListenerSetStatus {
	return gatewayv1.ListenerSetStatus{
		Conditions: []metav1.Condition{
			{
				Type:               string(gatewayv1.ListenerSetConditionAccepted),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerSetReasonParentNotAccepted),
				Message:            "The parent Gateway is not found or is not accepted.",
				ObservedGeneration: set.Generation,
				LastTransitionTime: metav1.Now(),
			},
			{
				Type:               string(gatewayv1.ListenerSetConditionProgrammed),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerSetReasonPending),
				ObservedGeneration: set.Generation,
				LastTransitionTime: metav1.Now(),
			},
		},
		Listeners: []gatewayv1.ListenerEntryStatus{},
	}
}

// carryListenerSetTransitionTimes keeps the previous LastTransitionTime of
// conditions whose status, reason and message are unchanged, so an unchanged
// status produces no patch.
func carryListenerSetTransitionTimes(newStatus *gatewayv1.ListenerSetStatus, oldStatus gatewayv1.ListenerSetStatus) {
	for i := range newStatus.Conditions {
		carryConditionTransitionTime(&newStatus.Conditions[i], oldStatus.Conditions)
	}
	for i := range newStatus.Listeners {
		oldListener := findListenerEntryStatus(oldStatus.Listeners, newStatus.Listeners[i].Name)
		if oldListener == nil {
			continue
		}
		for j := range newStatus.Listeners[i].Conditions {
			carryConditionTransitionTime(&newStatus.Listeners[i].Conditions[j], oldListener.Conditions)
		}
	}
}

func carryConditionTransitionTime(c *metav1.Condition, old []metav1.Condition) {
	existing := apimeta.FindStatusCondition(old, c.Type)
	if existing != nil && existing.Status == c.Status && existing.Reason == c.Reason && existing.Message == c.Message {
		c.LastTransitionTime = existing.LastTransitionTime
	}
}

func findListenerEntryStatus(listeners []gatewayv1.ListenerEntryStatus, name gatewayv1.SectionName) *gatewayv1.ListenerEntryStatus {
	for i := range listeners {
		if listeners[i].Name == name {
			return &listeners[i]
		}
	}
	return nil
}

// countAcceptedListenerSets counts the attached sets whose Accepted condition is
// True: every listener accepted, or at least one accepted when some are invalid.
func countAcceptedListenerSets(attached []gatewayv1.ListenerSet, effective []effectiveListener) int32 {
	entriesBySet := make(map[types.NamespacedName][]effectiveListener, len(attached))
	for _, e := range effective {
		if e.Origin.IsGateway() {
			continue
		}
		entriesBySet[e.Origin.ListenerSet] = append(entriesBySet[e.Origin.ListenerSet], e)
	}
	var accepted int32
	for i := range attached {
		key := types.NamespacedName{Namespace: attached[i].Namespace, Name: attached[i].Name}
		var acceptedCount int
		hasInvalid := false
		for _, e := range entriesBySet[key] {
			if e.Accepted {
				acceptedCount++
			} else {
				hasInvalid = true
			}
		}
		if !hasInvalid || acceptedCount > 0 {
			accepted++
		}
	}
	return accepted
}

type listenerSetStatusEntry struct {
	set    *gatewayv1.ListenerSet
	status gatewayv1.ListenerSetStatus
}

// listenerSetStatusPlan is the per-set status computed once per Gateway reconcile.
// writeListenerSetStatuses copies it and only changes the Programmed signal.
type listenerSetStatusPlan struct {
	attached []listenerSetStatusEntry
	refused  []listenerSetStatusEntry
}

// buildListenerSetStatusPlan computes the status of each ListenerSet targeting the
// Gateway: attached sets from the effective listener list, refused sets as
// NotAllowed (empty for terminating sets). Listener references and attached routes
// are resolved here, once per reconcile.
func (r *Reconciler) buildListenerSetStatusPlan(
	ctx context.Context,
	gateway *gwtypes.Gateway,
	attached, refused []gatewayv1.ListenerSet,
	effective []effectiveListener,
	routesEnabled bool,
) (*listenerSetStatusPlan, error) {
	if !r.listenerSetInstalled {
		return nil, nil
	}

	entriesByOrigin := make(map[types.NamespacedName][]effectiveListener, len(attached))
	for _, e := range effective {
		if e.Origin.IsGateway() {
			continue
		}
		entriesByOrigin[e.Origin.ListenerSet] = append(entriesByOrigin[e.Origin.ListenerSet], e)
	}

	plan := &listenerSetStatusPlan{
		attached: make([]listenerSetStatusEntry, 0, len(attached)),
		refused:  make([]listenerSetStatusEntry, 0, len(refused)),
	}
	pending := listenerProgrammedSignal{Status: metav1.ConditionFalse, Reason: gatewayv1.ListenerReasonPending}
	for i := range attached {
		set := &attached[i]
		entries := entriesByOrigin[types.NamespacedName{Namespace: set.Namespace, Name: set.Name}]
		status := buildListenerSetStatus(*set, entries, pending)
		fromSet := set.DeepCopy()
		fromSet.TypeMeta = gwtypes.ListenerSetTypeMeta
		for j := range entries {
			supportedKinds, resolvedRefs, err := getSupportedKindsWithResolvedRefsCondition(
				ctx, r.Client, r.ReferenceGrantVersion, fromSet, gateway, set.Generation, entries[j].Listener, r.installedRouteKinds,
			)
			if err != nil {
				return nil, err
			}
			applyResolvedRefsAndSupportedKinds(listenerEntryStatusAware(&status.Listeners[j]), set.Generation, supportedKinds, resolvedRefs)
			count, err := r.countAttachedRoutesForListenerSetListener(
				ctx, set, entries[j].Listener, r.installedRouteKinds, routesEnabled,
			)
			if err != nil {
				return nil, err
			}
			status.Listeners[j].AttachedRoutes = count
		}
		plan.attached = append(plan.attached, listenerSetStatusEntry{set: set, status: status})
	}

	for i := range refused {
		set := &refused[i]
		var status gatewayv1.ListenerSetStatus
		if set.DeletionTimestamp.IsZero() {
			status = buildListenerSetNotAllowedStatus(*set)
		}
		plan.refused = append(plan.refused, listenerSetStatusEntry{set: set, status: status})
	}
	return plan, nil
}

// writeListenerSetStatuses patches each ListenerSet of the plan with the given
// Programmed signal. The plan is nil when the ListenerSet CRD is absent.
func (r *Reconciler) writeListenerSetStatuses(
	ctx context.Context,
	plan *listenerSetStatusPlan,
	signal listenerProgrammedSignal,
) error {
	if plan == nil {
		return nil
	}

	for i := range plan.attached {
		entry := &plan.attached[i]
		set := entry.set
		old := set.DeepCopy()
		status := entry.status.DeepCopy()
		applyListenerProgrammedSignal(status, signal)
		carryListenerSetTransitionTimes(status, set.Status)
		set.Status = *status
		if err := r.applyListenerSetStatusPatch(ctx, old, set); err != nil {
			return err
		}
	}

	for i := range plan.refused {
		entry := &plan.refused[i]
		set := entry.set
		old := set.DeepCopy()
		status := entry.status.DeepCopy()
		carryListenerSetTransitionTimes(status, set.Status)
		set.Status = *status
		if err := r.applyListenerSetStatusPatch(ctx, old, set); err != nil {
			return err
		}
	}
	return nil
}

// clearListenerSetStatusOnGatewayDelete writes ParentNotAccepted on every
// ListenerSet targeting a deleted Gateway (attached and refused).
func (r *Reconciler) clearListenerSetStatusOnGatewayDelete(ctx context.Context, gateway *gwtypes.Gateway) error {
	if !r.listenerSetInstalled {
		return nil
	}

	var list gatewayv1.ListenerSetList
	if err := r.List(ctx, &list); err != nil {
		return fmt.Errorf("failed to list ListenerSets: %w", err)
	}
	for i := range list.Items {
		set := &list.Items[i]
		if !gatewayapipkg.ListenerSetTargetsGateway(set, gateway) {
			continue
		}
		old := set.DeepCopy()
		set.Status = buildListenerSetParentNotAcceptedStatus(*set)
		carryListenerSetTransitionTimes(&set.Status, old.Status)
		if err := r.applyListenerSetStatusPatch(ctx, old, set); err != nil {
			return err
		}
	}
	return nil
}

// applyListenerSetStatusPatch patches the ListenerSet status when it changed,
// with an optimistic lock. A conflict is returned for requeueOnConflict.
func (r *Reconciler) applyListenerSetStatusPatch(ctx context.Context, old, updated *gatewayv1.ListenerSet) error {
	res, err := patch.ApplyStatusPatchIfNotEmpty(
		ctx, r.Client, log.GetLogger(ctx, "gateway", r.LoggingMode), updated, old, client.MergeFromWithOptimisticLock{},
	)
	if err != nil {
		return err
	}
	if res == op.Updated {
		old.ResourceVersion = updated.ResourceVersion
	}
	return nil
}
