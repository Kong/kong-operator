package gateway

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers"
	ctrlref "github.com/kong/kong-operator/v2/ingress-controller/internal/controllers/reference"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
)

// -----------------------------------------------------------------------------
// ListenerSet Controller - ListenerSetReconciler
// -----------------------------------------------------------------------------

// ListenerSetReconciler stores the ListenerSets attached to a reconciled
// Gateway, and the Secrets that their listeners reference, in the dataplane
// cache. It does not write the ListenerSet status.
type ListenerSetReconciler struct {
	client.Client

	Log               logr.Logger
	Scheme            *runtime.Scheme
	DataplaneClient   controllers.DataPlane
	CacheSyncTimeout  time.Duration
	ReferenceIndexers ctrlref.CacheIndexers

	// If GatewayNN is set,
	// only ListenerSets attached to the specified Gateway are reconciled.
	GatewayNN controllers.OptionalNamespacedName

	// WatchedNamespaces is the set of namespaces the cache watches. Nil means
	// every namespace is watched.
	WatchedNamespaces sets.Set[string]
}

// SetupWithManager sets up the controller with the Manager.
func (r *ListenerSetReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("listenerset-controller").
		WithOptions(controller.Options{
			LogConstructor: func(_ *reconcile.Request) logr.Logger {
				return r.Log
			},
			CacheSyncTimeout: r.CacheSyncTimeout,
		}).
		For(&gwtypes.ListenerSet{},
			builder.WithPredicates(predicate.Funcs{
				GenericFunc: func(_ event.GenericEvent) bool { return false },
				CreateFunc: func(e event.CreateEvent) bool {
					return r.isListenerSetOfReconciledGateway(e.Object)
				},
				UpdateFunc: func(e event.UpdateEvent) bool {
					return r.isListenerSetOfReconciledGateway(e.ObjectOld) || r.isListenerSetOfReconciledGateway(e.ObjectNew)
				},
				DeleteFunc: func(e event.DeleteEvent) bool {
					return r.isListenerSetOfReconciledGateway(e.Object)
				},
			}),
		).
		// The Gateway and its GatewayClass decide whether the ListenerSets
		// attached to the Gateway are stored.
		Watches(&gwtypes.Gateway{},
			handler.EnqueueRequestsFromMapFunc(r.listListenerSetsForGateway),
		).
		Watches(&gwtypes.GatewayClass{},
			handler.EnqueueRequestsFromMapFunc(r.listListenerSetsForGatewayClass),
			builder.WithPredicates(predicate.NewPredicateFuncs(r.gatewayClassMatchesController)),
		).
		Complete(r)
}

// isListenerSetOfReconciledGateway reports whether the ListenerSet is attached
// to a Gateway that this controller reconciles. It returns true when a lookup
// fails, so that the reconciler handles the error.
func (r *ListenerSetReconciler) isListenerSetOfReconciledGateway(obj client.Object) bool {
	ls, ok := obj.(*gwtypes.ListenerSet)
	if !ok {
		r.Log.Error(errInvalidType, "Found invalid type in ListenerSet predicate", "expected", "ListenerSet", "found", reflect.TypeOf(obj))
		return false
	}
	gatewayNN, ok := gatewayapipkg.ListenerSetParentNN(ls)
	if !ok {
		// A refused set is still queued when it names a reconciled Gateway, so
		// that Reconcile reports why it is refused instead of dropping it silently.
		var names bool
		if gatewayNN, names = gatewayapipkg.ListenerSetParentGatewayNN(ls); !names {
			return false
		}
	}
	if r.GatewayNN.IsPresent() {
		return r.GatewayNN.MatchesNN(gatewayNN)
	}
	return isGatewayReconciled(r.Client, r.Log, r.WatchedNamespaces, gatewayNN)
}

// listListenerSetsForGateway enqueues the ListenerSets whose parentRef points
// to the Gateway.
func (r *ListenerSetReconciler) listListenerSetsForGateway(ctx context.Context, obj client.Object) []reconcile.Request {
	gw, ok := obj.(*gwtypes.Gateway)
	if !ok {
		r.Log.Error(errInvalidType, "Found invalid type in event handlers", "expected", "Gateway", "found", reflect.TypeOf(obj))
		return nil
	}
	if !r.GatewayNN.Matches(gw) {
		return nil
	}
	sets := listListenerSetsForGateway(ctx, r.Client, r.Log, gw, true)
	recs := make([]reconcile.Request, 0, len(sets))
	for _, set := range sets {
		recs = append(recs, reconcile.Request{NamespacedName: set})
	}
	return recs
}

// listListenerSetsForGatewayClass enqueues the ListenerSets of the Gateways using
// the GatewayClass: a class created or deleted changes whether they are stored.
func (r *ListenerSetReconciler) listListenerSetsForGatewayClass(ctx context.Context, obj client.Object) []reconcile.Request {
	gatewayClass, ok := obj.(*gwtypes.GatewayClass)
	if !ok {
		r.Log.Error(errInvalidType, "Found invalid type in event handlers", "expected", "GatewayClass", "found", reflect.TypeOf(obj))
		return nil
	}
	gateways := &gwtypes.GatewayList{}
	if gatewayNN, ok := r.GatewayNN.Get(); ok {
		gateway := &gwtypes.Gateway{}
		if err := r.Get(ctx, gatewayNN, gateway); err != nil {
			r.Log.Error(err, "Failed to get the Gateway in watch", "gatewayclass", gatewayClass.Name)
			return nil
		}
		gateways.Items = []gwtypes.Gateway{*gateway}
	} else if err := r.List(ctx, gateways); err != nil {
		r.Log.Error(err, "Failed to list gateways in watch", "gatewayclass", gatewayClass.Name)
		return nil
	}
	var recs []reconcile.Request
	for i := range gateways.Items {
		if gateway := &gateways.Items[i]; string(gateway.Spec.GatewayClassName) == gatewayClass.Name {
			recs = append(recs, r.listListenerSetsForGateway(ctx, gateway)...)
		}
	}
	return recs
}

// gatewayClassMatchesController reports whether the GatewayClass is controlled
// by this controller.
func (r *ListenerSetReconciler) gatewayClassMatchesController(obj client.Object) bool {
	gatewayClass, ok := obj.(*gwtypes.GatewayClass)
	if !ok {
		r.Log.Error(errInvalidType, "Found invalid type in GatewayClass predicate", "expected", "GatewayClass", "found", reflect.TypeOf(obj))
		return false
	}
	return isGatewayClassControlled(gatewayClass)
}

// SetLogger sets the logger.
func (r *ListenerSetReconciler) SetLogger(l logr.Logger) {
	r.Log = l
}

// -----------------------------------------------------------------------------
// ListenerSet Controller - Reconciliation
// -----------------------------------------------------------------------------

// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=listenersets,verbs=get;list;watch

// Reconcile stores the ListenerSet, whatever its acceptance, and the Secrets
// that its listeners reference in the dataplane cache when the set is attached
// to a Gateway that this controller reconciles. Otherwise it removes them.
func (r *ListenerSetReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := r.Log.WithValues("GatewayV1ListenerSet", req.NamespacedName)

	ls := new(gwtypes.ListenerSet)
	if err := r.Get(ctx, req.NamespacedName, ls); err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		debug(log, ls, "Object does not exist, ensuring it is not present in the proxy cache")
		ls.Namespace = req.Namespace
		ls.Name = req.Name
		return ctrl.Result{}, r.removeListenerSet(ls)
	}

	reconciled, err := r.isAttachedToReconciledGateway(ctx, ls)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !reconciled {
		debug(log, ls, "ListenerSet is not attached to a reconciled Gateway, ensuring it is not present in the proxy cache")
		return ctrl.Result{}, r.removeListenerSet(ls)
	}

	if err := r.DataplaneClient.UpdateObject(ls); err != nil {
		debug(log, ls, "Failed to update object in data-plane, requeueing")
		return ctrl.Result{}, err
	}

	referredSecretNames := listSecretNamesReferredByListeners(ls.Namespace, gatewayapipkg.ListenerSetListeners(ls))
	if err := ctrlref.UpdateReferencesToSecretOrConfigMap(
		ctx,
		r.Client,
		r.ReferenceIndexers,
		r.DataplaneClient,
		ls,
		referredSecretNames,
		&corev1.Secret{},
	); err != nil {
		if apierrors.IsNotFound(err) {
			// A referenced Secret does not exist yet: the Secret controller
			// stores it once it is created, as the reference is recorded.
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to update references of ListenerSet %s: %w", req.NamespacedName, err)
	}
	return ctrl.Result{}, nil
}

// isAttachedToReconciledGateway reports whether the ListenerSet's parentRef
// points to an existing Gateway that matches GatewayNN, when set, and whose
// GatewayClass is controlled by this controller. A parentRef with an explicit
// empty group is refused with an error instead of being dropped, once it is
// known to name a Gateway of this controller.
func (r *ListenerSetReconciler) isAttachedToReconciledGateway(ctx context.Context, ls *gwtypes.ListenerSet) (bool, error) {
	gatewayNN, accepted := gatewayapipkg.ListenerSetParentNN(ls)
	if !accepted {
		var names bool
		if gatewayNN, names = gatewayapipkg.ListenerSetParentGatewayNN(ls); !names || *ls.Spec.ParentRef.Group != "" {
			return false, nil
		}
	}
	if !r.GatewayNN.MatchesNN(gatewayNN) {
		return false, nil
	}
	// The set may reference a Gateway in a namespace the cache does not watch:
	// reading it would fail instead of reporting it as absent.
	if !watchesNamespace(r.WatchedNamespaces, gatewayNN.Namespace) {
		return false, nil
	}
	gateway, err := getOrNil(ctx, r.Client, gatewayNN, &gwtypes.Gateway{})
	if err != nil || gateway == nil {
		return false, err
	}
	gatewayClass, err := getOrNil(ctx, r.Client, k8stypes.NamespacedName{Name: string(gateway.Spec.GatewayClassName)}, &gwtypes.GatewayClass{})
	if err != nil || gatewayClass == nil {
		return false, err
	}
	controlled := isGatewayClassControlled(gatewayClass)
	if accepted {
		return controlled, nil
	}
	if !controlled {
		return false, nil
	}
	// Drop a set that its Gateway served before the group became invalid, then
	// stop retrying: only a spec edit can make the reference valid again.
	if err := r.removeListenerSet(ls); err != nil {
		return false, err
	}
	return false, reconcile.TerminalError(fmt.Errorf(
		"ListenerSet %s/%s: spec.parentRef.group %q is the core API group, not %s, so the set is not attached to Gateway %s; omit the group or set it to %s",
		ls.Namespace, ls.Name, *ls.Spec.ParentRef.Group, gwtypes.V1Group, gatewayNN, gwtypes.V1Group,
	))
}

// removeListenerSet removes the ListenerSet and its references to Secrets from
// the dataplane cache, and the Secrets that nothing else references.
func (r *ListenerSetReconciler) removeListenerSet(ls *gwtypes.ListenerSet) error {
	if err := ctrlref.DeleteReferencesByReferrer(r.ReferenceIndexers, r.DataplaneClient, ls); err != nil {
		return err
	}
	return r.DataplaneClient.DeleteObject(ls)
}
