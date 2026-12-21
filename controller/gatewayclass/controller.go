package gatewayclass

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	ctrlconsts "github.com/kong/kong-operator/v2/controller/consts"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/internal/utils/gatewayclass"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// -----------------------------------------------------------------------------
// GatewayClassReconciler
// -----------------------------------------------------------------------------

// Reconciler reconciles a GatewayClass object.
type Reconciler struct {
	client.Client

	ControllerOptions controller.Options
	LoggingMode       logging.Mode

	// listenerSetInstalled is true when the cluster serves the ListenerSet CRD at startup.
	listenerSetInstalled bool
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	var err error
	r.listenerSetInstalled, err = k8sutils.CRDExists(mgr.GetRESTMapper(), schema.GroupVersionResource{
		Group:    gatewayv1.GroupVersion.Group,
		Version:  "v1",
		Resource: "listenersets",
	})
	if err != nil {
		return fmt.Errorf("failed to check if ListenerSet CRD exists: %w", err)
	}
	return ctrl.NewControllerManagedBy(mgr).
		WithOptions(r.ControllerOptions).
		For(&gatewayv1.GatewayClass{},
			builder.WithPredicates(predicate.NewPredicateFuncs(r.gatewayClassMatches))).
		// watch for updates to GatewayConfigurations, if any configuration is
		// referenced by a GatewayClass that matches our controller name then enqueue it.
		Watches(
			&operatorv2beta1.GatewayConfiguration{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewayClassesForGatewayConfig)).
		Complete(reconcile.AsReconciler[*gatewayv1.GatewayClass](r.Client, r))
}

// Reconcile moves the current state of an object to the intended state.
func (r *Reconciler) Reconcile(ctx context.Context, gatewayClass *gatewayv1.GatewayClass) (ctrl.Result, error) {
	logger := log.GetLogger(ctx, "gatewayclass", r.LoggingMode)

	log.Trace(logger, "reconciling gatewayclass resource")

	gwc := gatewayclass.DecorateGatewayClass(gatewayClass)
	log.Debug(logger, "processing gatewayclass")

	if !gwc.IsControlled() {
		return ctrl.Result{}, nil
	}

	oldGwc := gwc.DeepCopy()
	condition, err := getAcceptedCondition(ctx, r.Client, gwc.GatewayClass)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to get accepted condition: %w", err)
	}
	k8sutils.SetCondition(*condition, gwc)

	if condition.Status == metav1.ConditionTrue {
		gatewayConfig, err := getGatewayConfiguration(ctx, r.Client, gwc.GatewayClass)
		// The error here should never be NotFound, as the GatewayClass is accepted (which means the parametersRef has been properly resolved).
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to get GatewayConfiguration: %w", err)
		}
		if err = setSupportedFeatures(ctx, r.Client, gwc.GatewayClass, gatewayConfig, r.listenerSetInstalled); err != nil {
			log.Error(logger, err, "failed to set supported features")
		}
	}

	if err := r.Client.Status().Patch(ctx, gwc.GatewayClass, client.MergeFrom(oldGwc)); err != nil {
		if apierrors.IsConflict(err) {
			log.Debug(logger, "conflict found when updating GatewayClass, retrying")
			return ctrl.Result{
				Requeue:      true,
				RequeueAfter: ctrlconsts.RequeueWithoutBackoff,
			}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed patching GatewayClass: %w", err)
	}

	return ctrl.Result{}, nil
}
