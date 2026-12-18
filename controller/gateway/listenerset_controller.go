package gateway

import (
	"context"
	"errors"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	kcfgconsts "github.com/kong/kong-operator/v2/api/common/consts"
	operatorerrors "github.com/kong/kong-operator/v2/internal/errors"
	"github.com/kong/kong-operator/v2/internal/utils/gatewayclass"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// listenerSetReconciler reconciles the ListenerSets whose status cannot be
// written by the Gateway reconciler because the parent Gateway cannot accept them.
type listenerSetReconciler struct {
	*Reconciler
}

// Reconcile reports ParentNotAccepted on ListenerSets whose parent Gateway is not usable.
func (r *listenerSetReconciler) Reconcile(ctx context.Context, set *gatewayv1.ListenerSet) (ctrl.Result, error) {
	if err := r.reconcileOrphanListenerSetStatus(ctx, set); err != nil {
		return requeueOnConflict(err)
	}
	return ctrl.Result{}, nil
}

func (r *Reconciler) setupListenerSetController(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("listenerset").
		WithOptions(r.ControllerOptions).
		For(&gatewayv1.ListenerSet{}).
		Watches(
			&gatewayv1.Gateway{},
			handler.EnqueueRequestsFromMapFunc(r.listListenerSetsForGateway),
		).
		Watches(
			&gatewayv1.GatewayClass{},
			handler.EnqueueRequestsFromMapFunc(r.listListenerSetsForGatewayClass),
		).
		Complete(reconcile.AsReconciler(r.Client, &listenerSetReconciler{Reconciler: r}))
}

// reconcileOrphanListenerSetStatus writes ParentNotAccepted on a ListenerSet whose
// parent Gateway cannot accept it (missing, non-accepted Kong class, Gateway not
// Accepted, or explicit empty parentRef.group). Foreign-class sets are left alone.
func (r *Reconciler) reconcileOrphanListenerSetStatus(ctx context.Context, set *gatewayv1.ListenerSet) error {
	var current gatewayv1.ListenerSet
	if err := r.Get(ctx, client.ObjectKeyFromObject(set), &current); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if !current.DeletionTimestamp.IsZero() {
		return nil
	}

	parentNamespace := current.Namespace
	if current.Spec.ParentRef.Namespace != nil {
		parentNamespace = string(*current.Spec.ParentRef.Namespace)
	}
	// The cache returns a generic error (not NotFound) for an unwatched namespace,
	// which would requeue forever.
	if len(r.WatchNamespaces) > 0 && !slices.Contains(r.WatchNamespaces, parentNamespace) {
		return nil
	}

	var gw gatewayv1.Gateway
	if err := r.Get(ctx, client.ObjectKey{Namespace: parentNamespace, Name: string(current.Spec.ParentRef.Name)}, &gw); err != nil {
		if apierrors.IsNotFound(err) {
			return r.writeListenerSetParentNotAccepted(ctx, &current)
		}
		return err
	}

	if _, err := gatewayclass.Get(ctx, r.Client, string(gw.Spec.GatewayClassName)); err != nil {
		if _, isUnsupported := errors.AsType[operatorerrors.UnsupportedGatewayClassError](err); isUnsupported {
			// A foreign-class Gateway is not managed by Kong: never touch its sets.
			// shortcut: a set moved to a foreign-class Gateway keeps its old Kong status; upgrade when Kong may reset foreign-class sets.
			return nil
		}
		if _, isNotAccepted := errors.AsType[operatorerrors.NotAcceptedGatewayClassError](err); isNotAccepted {
			return r.writeListenerSetParentNotAccepted(ctx, &current)
		}
		return err
	}

	emptyGroup := current.Spec.ParentRef.Group != nil && *current.Spec.ParentRef.Group == ""
	if emptyGroup || !k8sutils.HasConditionTrue(kcfgconsts.ConditionType(gatewayv1.GatewayConditionAccepted), gatewayConditionsAndListenersAware(&gw)) {
		return r.writeListenerSetParentNotAccepted(ctx, &current)
	}
	return nil
}

func (r *Reconciler) writeListenerSetParentNotAccepted(ctx context.Context, set *gatewayv1.ListenerSet) error {
	old := set.DeepCopy()
	set.Status = buildListenerSetParentNotAcceptedStatus(*set)
	carryListenerSetTransitionTimes(&set.Status, old.Status)
	return r.applyListenerSetStatusPatch(ctx, old, set)
}
