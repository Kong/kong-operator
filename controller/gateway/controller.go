package gateway

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/go-logr/logr"
	"github.com/google/go-cmp/cmp"
	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayv1beta1 "sigs.k8s.io/gateway-api/apis/v1beta1"

	kcfgconsts "github.com/kong/kong-operator/v2/api/common/consts"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1 "github.com/kong/kong-operator/v2/api/configuration/v1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	kcfgdataplane "github.com/kong/kong-operator/v2/api/gateway-operator/dataplane"
	kcfggateway "github.com/kong/kong-operator/v2/api/gateway-operator/gateway"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/controller/pkg/extensions"
	extensionserrors "github.com/kong/kong-operator/v2/controller/pkg/extensions/errors"
	extensionskonnect "github.com/kong/kong-operator/v2/controller/pkg/extensions/konnect"
	"github.com/kong/kong-operator/v2/controller/pkg/finalizer"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/controller/pkg/op"
	"github.com/kong/kong-operator/v2/controller/pkg/patch"
	"github.com/kong/kong-operator/v2/controller/pkg/secrets/ref"
	"github.com/kong/kong-operator/v2/controller/pkg/watch"
	operatorerrors "github.com/kong/kong-operator/v2/internal/errors"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/internal/utils/gatewayclass"
	gwconfigutils "github.com/kong/kong-operator/v2/internal/utils/gatewayconfig"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	gatewayutils "github.com/kong/kong-operator/v2/pkg/utils/gateway"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	"github.com/kong/kong-operator/v2/pkg/utils/kubernetes/compare"
	k8sreduce "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/reduce"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
	"github.com/kong/kong-operator/v2/pkg/vars"
)

// -----------------------------------------------------------------------------
// GatewayReconciler
// -----------------------------------------------------------------------------

// Reconciler reconciles a Gateway object.
type Reconciler struct {
	client.Client

	ControllerOptions       controller.Options
	Scheme                  *runtime.Scheme
	Namespace               string
	PodLabels               map[string]string
	DefaultDataPlaneImage   string
	KonnectEnabled          bool
	AnonymousReportsEnabled bool
	LoggingMode             logging.Mode
	WatchNamespaces         []string
	// DataPlaneIPFamily controls which IP family (or families) provisioned
	// DataPlanes' Kong listens bind to.
	DataPlaneIPFamily ipfamily.IPFamily

	// ReferenceGrantVersion is the ReferenceGrant API GroupVersion (v1 or v1beta1)
	// served by the cluster. It's done this way to be able to support GWAPI < v1.5.
	ReferenceGrantVersion schema.GroupVersion

	// installedRouteKinds holds the route kinds whose CRDs exist at startup.
	// The watches use the same set, so a CRD installed later needs an operator restart.
	installedRouteKinds routeKindSet

	// listenerSetInstalled is true when the cluster serves the ListenerSet CRD at startup.
	// A CRD installed later needs an operator restart.
	listenerSetInstalled bool
}

// provisionDataPlaneFailRequeueAfter is the time duration after which we retry provisioning
// of managed `DataPlane` when reconciling a `Gateway`.
const provisionDataPlaneFailRetryAfter = 5 * time.Second

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	blder := ctrl.NewControllerManagedBy(mgr).
		WithOptions(r.ControllerOptions).
		// watch Gateway objects, filtering out any Gateways which are not configured with
		// a supported GatewayClass controller name.
		For(&gwtypes.Gateway{},
			builder.WithPredicates(predicate.NewPredicateFuncs(r.gatewayHasMatchingGatewayClass))).
		// watch for changes in dataplanes created by the gateway controller
		Owns(&operatorv1beta1.DataPlane{}).
		// watch for changes in controlplanes created by the gateway controller
		Owns(&gwtypes.ControlPlane{}).
		// watch for changes in networkpolicies created by the gateway controller
		Owns(&networkingv1.NetworkPolicy{}).
		// watch for changes in konnect gateway controlplanes created by the gateway controller
		Owns(&konnectv1alpha2.KonnectGatewayControlPlane{}).
		// watch for changes in konnect extensions created by the gateway controller
		Owns(&konnectv1alpha2.KonnectExtension{}).
		// watch for updates to GatewayConfigurations, if any configuration targets a
		// Gateway that is supported, enqueue that Gateway.
		Watches(
			&operatorv2beta1.GatewayConfiguration{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysForGatewayConfig),
			builder.WithPredicates(predicate.NewPredicateFuncs(r.gatewayConfigurationMatchesController))).
		// watch for updates to GatewayClasses, if any GatewayClasses change, enqueue
		// reconciliation for all supported gateway objects which reference it.
		Watches(
			&gatewayv1.GatewayClass{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysForGatewayClass),
			builder.WithPredicates(predicate.NewPredicateFuncs(watch.GatewayClassMatchesController))).
		// watch for events on ReferenceGrants, if any ReferenceGrant event happen, enqueue
		// reconciliation for all supported gateway objects that are referenced in a "from"
		// instance.
		Watches(
			k8sutils.NewReferenceGrant(r.ReferenceGrantVersion),
			handler.EnqueueRequestsFromMapFunc(r.listReferenceGrantsForGateway),
			builder.WithPredicates(ref.ReferenceGrantForSecretFrom(gatewayv1.GroupName, gatewayv1beta1.Kind("Gateway")))).
		// watch for KongReferenceGrants to keep managed Konnect API auth grants in sync.
		Watches(
			&configurationv1alpha1.KongReferenceGrant{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysForKongReferenceGrant)).
		// watch HTTPRoutes so that Gateway listener status can be updated.
		// Use GenerationChangedPredicate to ignore status-only updates: the embedded
		// KIC writes HTTPRoute parent statuses on every sync; without this predicate
		// each such write would re-enqueue every attached Gateway and amplify the
		// reconciliation rate significantly.
		Watches(
			&gatewayv1.HTTPRoute{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysAttachedByHTTPRoute),
			builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		// watch Namespaces so that managed routes have correct status reflected in Gateway's
		// status in status.listeners.attachedRoutes
		// This is required to properly support Gateway's listeners.allowedRoutes.namespaces.selector.
		Watches(
			&corev1.Namespace{},
			handler.EnqueueRequestsFromMapFunc(r.listManagedGatewaysInNamespace))

	if r.KonnectEnabled {
		blder.Watches(
			&configurationv1alpha1.KongCertificate{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysForKongCertificate),
		).Owns(&configurationv1alpha1.KongSNI{})
		// Watch for changes in KonnectExtension objects that are referenced by GatewayConfigurations used by Gateways objects.
		// They may trigger reconciliation of DataPlane resources.
		blder.WatchesRawSource(
			source.Kind(
				mgr.GetCache(),
				&konnectv1alpha2.KonnectExtension{},
				handler.TypedEnqueueRequestsFromMapFunc(r.listGatewaysForKonnectExtension),
			),
		)
	}

	// Detect the route kinds whose CRDs the cluster serves: they gate the route
	// watches, the AttachedRoutes counting and the supportedKinds status. A watch
	// for a kind the cluster does not serve has no REST mapping, so its informer
	// cannot be created and the manager would fail to start; only served kinds
	// are watched.
	var err error
	r.installedRouteKinds, err = detectInstalledRouteKinds(r.RESTMapper())
	if err != nil {
		return err
	}

	// Detect whether the cluster serves the ListenerSet CRD: the Gateway lists the
	// ListenerSets attached to it, and they are watched, only when it does.
	r.listenerSetInstalled, err = k8sutils.CRDExists(r.RESTMapper(), schema.GroupVersionResource{
		Group:    gatewayv1.GroupVersion.Group,
		Version:  "v1",
		Resource: "listenersets",
	})
	if err != nil {
		return fmt.Errorf("failed to check if ListenerSet CRD exists: %w", err)
	}
	if r.listenerSetInstalled {
		// The Gateway never reads a ListenerSet status: status-only updates do not wake
		// it. A terminating set is skipped when the effective listeners are built, and
		// deletion bumps generation (apiserver), so that update already wakes the Gateway.
		blder.Watches(
			&gatewayv1.ListenerSet{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysForListenerSet),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		)
		if err := r.setupListenerSetController(mgr); err != nil {
			return fmt.Errorf("failed to set up ListenerSet controller: %w", err)
		}
		// Routes targeting a ListenerSet change the attachedRoutes of the set's
		// listeners, which the parent Gateway reconciler writes.
		blder.Watches(
			&gatewayv1.HTTPRoute{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysForListenerSetRoute),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		)
		if r.installedRouteKinds.has("TLSRoute") {
			blder.Watches(
				&gatewayv1.TLSRoute{},
				handler.EnqueueRequestsFromMapFunc(r.listGatewaysForListenerSetRoute),
				builder.WithPredicates(predicate.GenerationChangedPredicate{}),
			)
		}
		if r.installedRouteKinds.has("GRPCRoute") {
			blder.Watches(
				&gatewayv1.GRPCRoute{},
				handler.EnqueueRequestsFromMapFunc(r.listGatewaysForListenerSetRoute),
				builder.WithPredicates(predicate.GenerationChangedPredicate{}),
			)
		}
		if r.installedRouteKinds.has("UDPRoute") {
			blder.Watches(
				&gwtypes.UDPRoute{},
				handler.EnqueueRequestsFromMapFunc(r.listGatewaysForListenerSetRoute),
				builder.WithPredicates(predicate.GenerationChangedPredicate{}),
			)
		}
		if r.installedRouteKinds.has("TCPRoute") {
			blder.Watches(
				&gatewayv1.TCPRoute{},
				handler.EnqueueRequestsFromMapFunc(r.listGatewaysForListenerSetRoute),
				builder.WithPredicates(predicate.GenerationChangedPredicate{}),
			)
		}
		// A ReferenceGrant with from.kind=ListenerSet affects the status of the
		// ListenerSets of the parent Gateway, which the Gateway reconciler writes.
		blder.Watches(
			k8sutils.NewReferenceGrant(r.ReferenceGrantVersion),
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysForListenerSetReferenceGrant),
			builder.WithPredicates(ref.ReferenceGrantForSecretFrom(gatewayv1.GroupName, "ListenerSet")))
	} else {
		log.Info(mgr.GetLogger(), "ListenerSet CRD not found in cluster, ListenerSets are ignored")
	}

	// Add TLSRoute watch only if TLSRoute CRD is present in the cluster.
	if r.installedRouteKinds.has("TLSRoute") {
		blder.Watches(
			&gatewayv1.TLSRoute{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysAttachedByTLSRoute),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		)
	} else {
		log.Info(mgr.GetLogger(), "TLSRoute CRD not found in cluster, skipping watch for TLSRoute resources")
	}

	if r.installedRouteKinds.has("GRPCRoute") {
		blder.Watches(
			&gatewayv1.GRPCRoute{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysAttachedByGRPCRoute),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		)
	} else {
		log.Info(mgr.GetLogger(), "GRPCRoute CRD not found in cluster, skipping watch for GRPCRoute resources")
	}

	if r.installedRouteKinds.has("UDPRoute") {
		blder.Watches(
			&gwtypes.UDPRoute{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysAttachedByUDPRoute),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		)
	} else {
		log.Info(mgr.GetLogger(), "UDPRoute CRD not found in cluster, skipping watch for UDPRoute resources")
	}

	if r.installedRouteKinds.has("TCPRoute") {
		blder.Watches(
			&gatewayv1.TCPRoute{},
			handler.EnqueueRequestsFromMapFunc(r.listGatewaysAttachedByTCPRoute),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		)
	}

	// Watch Secrets to requeue Gateways that reference them via listeners.tls.certificateRefs.
	blder.WatchesRawSource(
		source.Kind(
			mgr.GetCache(),
			&corev1.Secret{},
			handler.TypedEnqueueRequestsFromMapFunc(r.listGatewayReconcileRequestsForSecret),
		),
	)

	return blder.Complete(reconcile.AsReconciler(r.Client, r))
}

// Reconcile moves the current state of an object to the intended state.
func (r *Reconciler) Reconcile(ctx context.Context, gateway *gwtypes.Gateway) (ctrl.Result, error) {
	logger := log.GetLogger(ctx, "gateway", r.LoggingMode)

	log.Trace(logger, "reconciling gateway resource")

	log.Trace(logger, "managing cleanup for gateway resource")
	if shouldReturnEarly, result, err := r.cleanup(ctx, logger, gateway); err != nil || !result.IsZero() {
		return result, err
	} else if shouldReturnEarly {
		return ctrl.Result{}, nil
	}

	log.Trace(logger, "checking gatewayclass")
	gwc, err := gatewayclass.Get(ctx, r.Client, string(gateway.Spec.GatewayClassName))
	if err != nil {
		_, isUnsupported := errors.AsType[operatorerrors.UnsupportedGatewayClassError](err)
		_, isNotAccepted := errors.AsType[operatorerrors.NotAcceptedGatewayClassError](err)
		switch {
		case isUnsupported:
			log.Debug(logger, "resource not supported, ignoring",
				"expectedGatewayClass", vars.ControllerName(),
				"gatewayClass", gateway.Spec.GatewayClassName,
				"reason", err.Error(),
			)
			return ctrl.Result{}, nil
		case isNotAccepted:
			log.Debug(logger, "GatewayClass not accepted, ignoring",
				"gatewayClass", gateway.Spec.GatewayClassName,
				"reason", err.Error(),
			)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	log.Trace(logger, "managing the gateway resource finalizers")
	cpFinalizerSet := controllerutil.AddFinalizer(gateway, string(GatewayFinalizerCleanupControlPlanes))
	dpFinalizerSet := controllerutil.AddFinalizer(gateway, string(GatewayFinalizerCleanupDataPlanes))
	npFinalizerSet := controllerutil.AddFinalizer(gateway, string(GatewayFinalizerCleanupNetworkPolicies))
	if cpFinalizerSet || dpFinalizerSet || npFinalizerSet {
		log.Trace(logger, "Setting finalizers")
		if err := r.Update(ctx, gateway); err != nil {
			return finalizer.HandlePatchOrUpdateError(err, logger)
		}
		return ctrl.Result{}, nil
	}

	if !gwc.IsAccepted() {
		log.Debug(logger, "gatewayclass not accepted , ignoring")
		return ctrl.Result{}, nil
	}

	oldGateway := gateway.DeepCopy()
	gwConditionAware := gatewayConditionsAndListenersAware(gateway)
	oldGwConditionsAware := gatewayConditionsAndListenersAware(oldGateway)

	log.Trace(logger, "resource is supported that it gets marked as accepted")
	gwConditionAware.initListenersStatus()
	gwConditionAware.setConflicted()
	// The effective listener list reads the Conflicted conditions that setConflicted()
	// has just computed. It is built once and also drives DataPlane provisioning below.
	attached, refused, err := r.listenerSetsTargetingGateway(ctx, gateway)
	if err != nil {
		return ctrl.Result{}, err
	}
	sets := attached
	inUse, err := r.kongPortsInUse(ctx, gateway)
	if err != nil {
		return ctrl.Result{}, err
	}
	refsByListener, err := r.resolveListenerSetListenerRefs(ctx, gateway, sets)
	if err != nil {
		return ctrl.Result{}, err
	}
	effective := buildEffectiveListenersWithRefs(gateway, sets, inUse, refsByListener)
	if err = gwConditionAware.setAcceptedAndAttachedRoutes(
		ctx, r.Client, r.installedRouteKinds, portUnavailableGatewayListeners(effective),
	); err != nil {
		return ctrl.Result{}, err
	}

	gwConditionAware.initProgrammedAndListenersStatus()
	if err := gwConditionAware.setResolvedRefsAndSupportedKinds(ctx, r.Client, r.ReferenceGrantVersion, r.installedRouteKinds, r.WatchNamespaces); err != nil {
		return ctrl.Result{}, err
	}
	// Validate the infrastructure.parametersRef early. If it references an
	// unsupported group/kind the Gateway MUST be Accepted=False with
	// reason InvalidParameters per the Gateway API spec.
	if gateway.Spec.Infrastructure != nil && gateway.Spec.Infrastructure.ParametersRef != nil {
		if err := gwconfigutils.ValidateParametersRefGroupKind(gateway.Spec.Infrastructure.ParametersRef); err != nil {
			k8sutils.SetCondition(metav1.Condition{
				Type:               string(gatewayv1.GatewayConditionAccepted),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.GatewayReasonInvalidParameters),
				Message:            err.Error(),
				ObservedGeneration: gateway.Generation,
				LastTransitionTime: metav1.Now(),
			}, gwConditionAware)
		}
	}
	acceptedCondition, _ := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.GatewayConditionAccepted), gwConditionAware)
	if r.listenerSetInstalled {
		if acceptedCondition.Status == metav1.ConditionTrue {
			gateway.Status.AttachedListenerSets = new(countAcceptedListenerSets(sets, effective))
		} else {
			// The per-set controller reports ParentNotAccepted on the sets; the Gateway
			// accepts none of them.
			gateway.Status.AttachedListenerSets = new(int32(0))
		}
	}
	// If the static Gateway API conditions (Accepted, ResolvedRefs, Conflicted) changed, we need to update the Gateway status
	if gatewayStatusNeedsUpdate(oldGwConditionsAware, gwConditionAware) {
		// Requeue will be triggered by the update of the gateway status.
		if err := r.applyStatusPatch(ctx, logger, gateway, oldGateway); err != nil {
			return requeueOnConflict(err)
		}
		if acceptedCondition.Status == metav1.ConditionTrue {
			log.Info(logger, "gateway accepted")
		} else {
			log.Info(logger, "gateway not accepted")
		}
		return ctrl.Result{}, nil
	}
	// If the Gateway is not accepted, do not move on in the reconciliation logic.
	if acceptedCondition.Status == metav1.ConditionFalse {
		// TODO: clean up Dataplane and Controlplane https://github.com/kong/kong-operator/issues/126
		return ctrl.Result{}, nil
	}

	log.Trace(logger, "determining configuration")
	gatewayConfig, err := r.getOrCreateGatewayConfiguration(ctx, gwc.GatewayClass, gateway)
	if err != nil {
		return ctrl.Result{}, err
	}
	isHybridGateway := gwconfigutils.IsGatewayHybrid(gatewayConfig)
	setStatuses, err := r.buildListenerSetStatusPlan(ctx, sets, refused, effective, listenerSetRoutesEnabledForGateway(gatewayConfig))
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.writeListenerSetStatuses(ctx, setStatuses,
		listenerSetProgrammedSignal(k8sutils.HasConditionTrue(kcfggateway.DataPlaneReadyType, gwConditionAware), isHybridGateway)); err != nil {
		return requeueOnConflict(err)
	}
	if err := r.ensureKonnectAPIAuthReferenceGrant(ctx, gateway, gatewayConfig); err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}

	var konnectExtension *konnectv1alpha2.KonnectExtension
	if isHybridGateway {
		log.Trace(logger, "Hybrid Gateway provisioning")
		konnectControlPlane, cpReady := r.provisionKonnectGatewayControlPlane(ctx, logger, gateway, gwc.GatewayClass, gatewayConfig)
		if konnectControlPlane != nil {
			patched, res, err := patch.WithFinalizer(ctx, r.Client, konnectControlPlane, KonnectGatewayControlPlaneFinalizer)
			if patched || err != nil || !res.IsZero() {
				return res, err
			}
		}

		// Set the KonnectGatewayControlPlaneProgrammedType Condition to False. This happens only if:
		// * the new status is false and there was no KonnectGatewayControlPlaneProgrammedType condition in the gateway
		// * the new status is false and the previous status was true
		if condition, found := k8sutils.GetCondition(kcfggateway.KonnectGatewayControlPlaneProgrammedType, gwConditionAware); found && condition.Status != metav1.ConditionTrue {
			if condition.Reason == string(kcfggateway.InvalidKonnectLabelsReason) {
				return r.handleInvalidKonnectLabels(ctx, logger, gateway, oldGateway, condition)
			}
			if condition.Reason == string(kcfgdataplane.UnableToProvisionReason) {
				log.Debug(logger, "unable to provision controlplane, requeueing")
				return ctrl.Result{Requeue: true}, nil
			}

			conditionOld, foundOld := k8sutils.GetCondition(kcfggateway.KonnectGatewayControlPlaneProgrammedType, oldGwConditionsAware)
			if !foundOld || conditionOld.Status == metav1.ConditionTrue {
				gwConditionAware.setProgrammed(metav1.ConditionFalse)
				if err := r.patchStatus(ctx, gateway, oldGateway); err != nil {
					return requeueOnConflict(err)
				}
				log.Debug(logger, "KonnectGatewayControlplane not ready yet")
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, nil // requeue will be triggered by the update of the controlplane status
		}
		if !cpReady {
			return ctrl.Result{}, nil
		}

		// if the controlplane wasn't ready before this reconciliation loop and now is ready, log this event
		if !k8sutils.HasConditionTrue(kcfggateway.KonnectGatewayControlPlaneProgrammedType, oldGwConditionsAware) {
			log.Debug(logger, "KonnectGatewayControlplane is ready")
		}

		konnectExtension = r.provisionKonnectExtension(ctx, logger, gateway, gwc.GatewayClass, konnectControlPlane)
		// Set the KonnectExtensionReadyType Condition to False. This happens only if:
		// * the new status is false and there was no KonnectExtensionReadyType condition in the gateway
		// * the new status is false and the previous status was true
		if condition, found := k8sutils.GetCondition(kcfggateway.KonnectExtensionReadyType, gwConditionAware); found && condition.Status != metav1.ConditionTrue {
			if condition.Reason == string(kcfggateway.InvalidKonnectLabelsReason) {
				return r.handleInvalidKonnectLabels(ctx, logger, gateway, oldGateway, condition)
			}
			if condition.Reason == string(kcfgdataplane.UnableToProvisionReason) {
				log.Debug(logger, "unable to provision KonnectExtension, requeueing")
				return ctrl.Result{Requeue: true}, nil
			}

			conditionOld, foundOld := k8sutils.GetCondition(kcfggateway.KonnectExtensionReadyType, oldGwConditionsAware)
			if !foundOld || conditionOld.Status == metav1.ConditionTrue {
				gwConditionAware.setProgrammed(metav1.ConditionFalse)
				if err := r.patchStatus(ctx, gateway, oldGateway); err != nil {
					return requeueOnConflict(err)
				}
				log.Debug(logger, "KonnectExtension not ready yet")
			}
			return ctrl.Result{}, nil // requeue will be triggered by the update of the controlplane status
		}
		// if the KonnectExtension wasn't ready before this reconciliation loop and now is ready, log this event
		if !k8sutils.HasConditionTrue(kcfggateway.KonnectExtensionReadyType, oldGwConditionsAware) {
			log.Debug(logger, "KonnectExtension is ready")
		}
		// This should never happen as the KonnectExtension at this point is always != nil.
		// Nevertheless, this kind of check makes the Gateway controller bulletproof.
		if konnectExtension == nil {
			return ctrl.Result{}, errors.New("unexpected error, KonnectExtension is nil. Returning to avoid panic")
		}
	}

	// Provision dataplane creates a dataplane and adds the DataPlaneReady=True
	// condition to the Gateway status if the dataplane is ready. If not ready
	// the status DataPlaneReady=False will be set instead.
	dataplane, provisionErr := r.provisionDataPlane(ctx, logger, gateway, gatewayConfig, konnectExtension, effective)
	// Use the same admin API decision as the DataPlane controller.
	var adminAPIDisabled bool
	if provisionErr == nil && dataplane != nil {
		var err error
		adminAPIDisabled, err = r.dataPlaneAdminAPIDisabled(ctx, dataplane)
		if err != nil {
			if extensionserrors.IsKonnectExtensionError(err) {
				log.Debug(logger, "KonnectExtension not ready, requeueing", "err", err)
				return ctrl.Result{RequeueAfter: provisionDataPlaneFailRetryAfter}, nil
			}
			return ctrl.Result{}, err
		}
	}
	if provisionErr == nil && k8sutils.RunningOnKubernetes() {
		// DataPlane NetworkPolicies
		// Only create network policies if KO is running inside k8s.
		// If the code is run outside of k8s (like in envtest or integration test), do not create network policies.
		log.Trace(logger, "ensuring DataPlane's NetworkPolicy exists")
		createdOrUpdated, err := r.ensureDataPlaneHasNetworkPolicy(ctx, gateway, dataplane, !adminAPIDisabled)
		if err != nil {
			return ctrl.Result{}, err
		}
		if createdOrUpdated {
			log.Debug(logger, "networkPolicy updated")
			return ctrl.Result{}, nil // requeue will be triggered by the creation or update of the owned object
		}
	}

	// Set the DataPlaneReady Condition to False. This happens only if:
	// * the new status is false and there was no DataPlaneReady condition in the old gateway, or
	// * the new status is false and the previous status was true
	// * dataplane provisioning has failed
	// We want to continue the reconciliation loop in case the DataPlane is not ready
	// with the WaitingToBecomeReadyReason status condition because when using
	// Kong Gateway's readiness status /status/ready we need to provision the
	// ControlPlane as well to make DataPlane ready.
	if c, ok := k8sutils.GetCondition(kcfggateway.DataPlaneReadyType, gwConditionAware); !ok || c.Status == metav1.ConditionFalse || provisionErr != nil {
		if provisionErr != nil {
			log.Error(logger, provisionErr, "failed to provision dataplane")
		}

		oldCondition, oldFound := k8sutils.GetCondition(kcfggateway.DataPlaneReadyType, oldGwConditionsAware)
		if !oldFound || oldCondition.Status == metav1.ConditionTrue {
			// The DataPlane just stopped being ready: listeners are no longer
			// programmed. Preserved listener statuses would otherwise keep
			// Programmed=True while the DataPlane is down.
			gwConditionAware.setListenersProgrammedPending()
			if err := r.writeListenerSetStatuses(ctx, setStatuses,
				listenerSetProgrammedSignal(false, isHybridGateway)); err != nil {
				return requeueOnConflict(err)
			}
			// requeue will be triggered by the update of the dataplane status
			if err := r.patchStatus(ctx, gateway, oldGateway); err != nil {
				return requeueOnConflict(err)
			}
			log.Debug(logger, "dataplane not ready yet")
			return ctrl.Result{}, nil
		}

		if dataplane == nil {
			// Having the dataplane==nil here is a corner-case that can be happening sometimes,
			// in case the dataplane provisioning has had some errors, the dataplane ReadyCondition
			// has already been patched with the ConditionFalse, and a new reconciliation loop is triggered.
			log.Debug(logger,
				fmt.Sprintf(
					"dataplane is not ready yet, and the dataplane ready condition has already been set in the gateway, requeue after %s",
					provisionDataPlaneFailRetryAfter,
				),
			)
			return ctrl.Result{RequeueAfter: provisionDataPlaneFailRetryAfter}, nil
		}

		// If the dataplane is not ready yet we requeue.
		// We don't requeue when the DataPlane provisioning has succeeded and
		// DataPlane is waiting to become ready because we need to provision the ControlPlane
		// to send the config to /status/ready endpoint.
		if !ok || c.Reason != string(kcfgdataplane.WaitingToBecomeReadyReason) {
			return ctrl.Result{Requeue: true}, nil
		}
	}

	// This should never happen as the dataplane at this point is always != nil.
	// Nevertheless, this kind of check makes the Gateway controller bulletproof.
	if dataplane == nil {
		return ctrl.Result{}, errors.New("unexpected error (dataplane is nil), returning to avoid panic")
	}

	// List ingress Services
	ingressServices, err := k8sutils.ListServicesForOwner(
		ctx,
		r.Client,
		dataplane.Namespace,
		dataplane.UID,
		client.MatchingLabels{
			consts.GatewayOperatorManagedByLabel: consts.DataPlaneManagedLabelValue,
			consts.DataPlaneServiceTypeLabel:     string(consts.DataPlaneIngressServiceLabelValue),
		},
	)
	if err != nil {
		return ctrl.Result{}, err
	}

	count := len(ingressServices)
	// if too many dataplane services are found here, this is a temporary situation.
	// the number of services will be reduced to 1 by the dataplane controller.
	if count > 1 {
		log.Info(logger,
			fmt.Sprintf("found %d ingress services found for dataplane, requeuing...", count),
			"dataplane", client.ObjectKeyFromObject(dataplane),
		)
		return ctrl.Result{Requeue: true}, nil
	}
	if count == 0 {
		log.Info(logger,
			"no ingress services found for dataplane",
			"dataplane", client.ObjectKeyFromObject(dataplane),
		)
		return ctrl.Result{Requeue: true}, nil
	}

	// DataPlanes with the admin API disabled have no admin Service.
	if !adminAPIDisabled {
		// List admin Services
		adminServices, err := k8sutils.ListServicesForOwner(
			ctx,
			r.Client,
			dataplane.Namespace,
			dataplane.UID,
			client.MatchingLabels{
				consts.GatewayOperatorManagedByLabel: consts.DataPlaneManagedLabelValue,
				consts.DataPlaneServiceTypeLabel:     string(consts.DataPlaneAdminServiceLabelValue),
			},
		)
		if err != nil {
			return ctrl.Result{}, err
		}

		count = len(adminServices)
		// If too many dataplane services are found here, this is a temporary situation.
		// The number of services will be reduced to 1 by the dataplane controller.
		if count > 1 {
			log.Info(logger,
				fmt.Sprintf("found %d admin services found for dataplane, requeuing...", count),
				"dataplane", client.ObjectKeyFromObject(dataplane),
			)
			return ctrl.Result{Requeue: true}, nil
		}
		if count == 0 {
			log.Info(logger,
				"no admin services found for dataplane",
				"dataplane", client.ObjectKeyFromObject(dataplane),
			)
			return ctrl.Result{Requeue: true}, nil
		}
	}

	// DataPlane and its Services are ready so we mark Gateway's listeners as Programmed.
	// This allows the ControlPlane to not exclude configuration entities like
	// HTTPRoutes that are attached to these listeners from the configuration sent
	// to DataPlane.
	// This solves the problem of intermittent failures due to incomplete configuration
	// being sent to DataPlane.
	gwConditionAware.setListenersStatus(metav1.ConditionTrue)
	if err := r.writeListenerSetStatuses(ctx, setStatuses,
		listenerSetProgrammedSignal(k8sutils.HasConditionTrue(kcfggateway.DataPlaneReadyType, gwConditionAware), isHybridGateway)); err != nil {
		return requeueOnConflict(err)
	}
	if isHybridGateway {
		if err := gwConditionAware.setKongCertificateListenersStatus(ctx, r.Client); err != nil {
			return ctrl.Result{}, err
		}
	}
	if err := r.applyStatusPatch(ctx, logger, gateway, oldGateway); err != nil {
		return requeueOnConflict(err)
	}
	if !isHybridGateway {
		// Provision controlplane creates a controlplane and adds the ControlPlaneReady condition to the Gateway status
		// if the controlplane is ready, the ControlPlaneReady status is set to true, otherwise false.
		controlplane := r.provisionControlPlane(ctx, logger, gateway, gatewayConfig)
		// Set the ControlPlaneReady Condition to False. This happens only if:
		// * the new status is false and there was no ControlPlaneReady condition in the gateway
		// * the new status is false and the previous status was true
		if condition, found := k8sutils.GetCondition(kcfggateway.ControlPlaneReadyType, gwConditionAware); found && condition.Status != metav1.ConditionTrue {
			if condition.Reason == string(kcfgdataplane.UnableToProvisionReason) {
				log.Debug(logger, "unable to provision controlplane, requeueing")
				return ctrl.Result{Requeue: true}, nil
			}

			conditionOld, foundOld := k8sutils.GetCondition(kcfggateway.ControlPlaneReadyType, oldGwConditionsAware)
			if !foundOld || conditionOld.Status == metav1.ConditionTrue {
				keepProgrammed := keepProgrammedWhileControlPlaneStarts(oldGwConditionsAware, gwConditionAware)
				if !keepProgrammed {
					gwConditionAware.setProgrammed(metav1.ConditionFalse)
				}
				if err := r.patchStatus(ctx, gateway, oldGateway); err != nil {
					return requeueOnConflict(err)
				}
				log.Debug(logger, "controlplane not ready yet", "keepProgrammed", keepProgrammed)
			}
			return ctrl.Result{}, nil // requeue will be triggered by the update of the controlplane status
		}

		// if the controlplane wasn't ready before this reconciliation loop and now is ready, log this event
		if !k8sutils.HasConditionTrue(kcfggateway.ControlPlaneReadyType, oldGwConditionsAware) {
			log.Debug(logger, "controlplane is ready")
		}
		// This should never happen as the controlplane at this point is always != nil.
		// Nevertheless, this kind of check makes the Gateway controller bulletproof.
		if controlplane == nil {
			return ctrl.Result{}, errors.New("unexpected error, controlplane is nil. Returning to avoid panic")
		}
	}
	// Addresses come from the ingress Service, which exists at this point. They are
	// kept while the DataPlane is degraded (e.g. 1/2 replicas) so that DNS records
	// for the Gateway are not deleted. A recreated DataPlane gets a new Service with
	// no address yet, so stale addresses are cleared here as well.
	gateway.Status.Addresses, err = gatewayAddressesFromService(ingressServices[0])
	// If the dataplane has not been marked as ready yet, return to wait for the next reconciliation loop.
	if !k8sutils.HasConditionTrue(kcfggateway.DataPlaneReadyType, gwConditionAware) {
		log.Debug(logger, "dataplane is not ready yet")
		if err := r.applyStatusPatch(ctx, logger, gateway, oldGateway); err != nil {
			return requeueOnConflict(err)
		}
		return ctrl.Result{}, nil
	}

	log.Trace(logger, "ensuring DataPlane connectivity for Gateway")
	if err == nil {
		k8sutils.SetCondition(k8sutils.NewConditionWithGeneration(kcfggateway.GatewayServiceType, metav1.ConditionTrue, kcfgdataplane.ResourceReadyReason, "", gateway.Generation),
			gatewayConditionsAndListenersAware(gateway))
	} else {
		k8sutils.SetCondition(k8sutils.NewConditionWithGeneration(kcfggateway.GatewayServiceType, metav1.ConditionFalse, kcfggateway.GatewayReasonServiceError, err.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway))
	}

	gwConditionAware.setProgrammed(metav1.ConditionTrue)
	if err := r.writeListenerSetStatuses(ctx, setStatuses,
		listenerSetProgrammedSignal(true, isHybridGateway)); err != nil {
		return requeueOnConflict(err)
	}
	if isHybridGateway {
		if err := gwConditionAware.setKongCertificateListenersStatus(ctx, r.Client); err != nil {
			return ctrl.Result{}, err
		}
	}
	if err := r.applyStatusPatch(ctx, logger, gateway, oldGateway); err != nil {
		return requeueOnConflict(err)
	}

	if k8sutils.IsProgrammed(gwConditionAware) && !k8sutils.IsProgrammed(oldGwConditionsAware) {
		log.Debug(logger, "gateway is Programmed")
	}

	log.Debug(logger, "reconciliation complete for Gateway resource")
	return ctrl.Result{}, nil
}

func (r *Reconciler) provisionDataPlane(
	ctx context.Context,
	logger logr.Logger,
	gateway *gwtypes.Gateway,
	gatewayConfig *GatewayConfiguration,
	konnectExtension *konnectv1alpha2.KonnectExtension,
	listeners []effectiveListener,
) (*operatorv1beta1.DataPlane, error) {
	logger = logger.WithName("dataplaneProvisioning")

	r.setDataPlaneGatewayConfigDefaults(gatewayConfig)
	log.Trace(logger, "looking for associated dataplanes")
	dataplanes, err := gatewayutils.ListDataPlanesForGateway(
		ctx,
		r.Client,
		gateway,
	)
	if err != nil {
		errWrap := fmt.Errorf("failed listing associated dataplanes - error: %w", err)
		k8sutils.SetCondition(
			createDataPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, errWrap.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return nil, errWrap
	}
	count := len(dataplanes)
	if count > 1 {
		err = fmt.Errorf("data planes found: %d, expected: 1", count)
		k8sutils.SetCondition(
			createDataPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, err.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		log.Debug(logger, "reducing dataplanes", "count", count)
		rErr := k8sreduce.ReduceDataPlanes(ctx, r.Client, dataplanes)
		if rErr != nil {
			return nil, fmt.Errorf("failed reducing data planes: %w", rErr)
		}
		return nil, err
	}
	if count == 0 {
		dataplane, err := r.createDataPlane(ctx, gateway, gatewayConfig, konnectExtension, listeners)
		if err != nil {
			errWrap := fmt.Errorf("dataplane creation failed - error: %w", err)
			k8sutils.SetCondition(
				createDataPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, errWrap.Error(), gateway.Generation),
				gatewayConditionsAndListenersAware(gateway),
			)
			return nil, err
		}
		log.Debug(logger, "dataplane created")
		k8sutils.SetCondition(
			createDataPlaneCondition(metav1.ConditionFalse, kcfgdataplane.ResourceCreatedOrUpdatedReason, kcfgdataplane.ResourceCreatedMessage, gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return dataplane, nil
	}
	dataplane := dataplanes[0].DeepCopy()

	log.Trace(logger, "ensuring dataplane config is up to date")
	// compare deployment option of dataplane with dataplane deployment option of gatewayconfiguration.
	// if not configured in gatewayconfiguration, compare deployment option of dataplane with an empty one.
	expectedDataPlaneOptions := &operatorv1beta1.DataPlaneOptions{}
	if gatewayConfig.Spec.DataPlaneOptions != nil {
		expectedDataPlaneOptions = gatewayConfigDataPlaneOptionsToDataPlaneOptions(gatewayConfig.Namespace, *gatewayConfig.Spec.DataPlaneOptions)
	}
	// Don't require setting defaults for DataPlane when using Gateway CRD.
	setDataPlaneOptionsDefaults(expectedDataPlaneOptions, r.DefaultDataPlaneImage, gwconfigutils.IsGatewayHybrid(gatewayConfig))
	// Merge Gateway.spec.infrastructure labels/annotations on top of GatewayConfig options.
	mergeInfrastructureIntoDataPlane(expectedDataPlaneOptions, gateway.Spec.Infrastructure)
	// Add the GEP-1762 gateway-name label unconditionally (after mergeInfrastructureIntoDataPlane
	// so it cannot be overridden by spec.infrastructure).
	setGatewayNameLabelInDataPlane(expectedDataPlaneOptions, gateway.Name)

	err = setDataPlaneOptionsForListeners(expectedDataPlaneOptions, listeners, gatewayConfig.Spec.ListenersOptions, r.DataPlaneIPFamily)
	if err != nil {
		errWrap := fmt.Errorf("dataplane creation failed - error: %w", err)
		k8sutils.SetCondition(
			createDataPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, errWrap.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return nil, errWrap
	}

	expectedDataPlaneOptions.Extensions = extensions.MergeExtensionsForDataPlane(gateway, gatewayConfig.Spec.Extensions, konnectExtension)

	if !dataPlaneSpecDeepEqual(
		&dataplane.Spec.DataPlaneOptions, expectedDataPlaneOptions, gwconfigutils.IsGatewayHybrid(gatewayConfig),
	) {
		log.Trace(logger, "dataplane config is out of date")
		oldDataPlane := dataplane.DeepCopy()
		dataplane.Spec.DataPlaneOptions = *expectedDataPlaneOptions

		if err = r.Patch(ctx, dataplane, client.MergeFrom(oldDataPlane)); err != nil {
			k8sutils.SetCondition(
				createDataPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, err.Error(), gateway.Generation),
				gatewayConditionsAndListenersAware(gateway),
			)
			return nil, fmt.Errorf("failed patching the dataplane %s: %w", dataplane.Name, err)
		}
		k8sutils.SetCondition(
			createDataPlaneCondition(metav1.ConditionFalse, kcfgdataplane.ResourceCreatedOrUpdatedReason, kcfgdataplane.ResourceUpdatedMessage, gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		log.Debug(logger, "dataplane config updated")
	}

	log.Trace(logger, "waiting for dataplane readiness")

	if k8sutils.IsReady(dataplane) {
		k8sutils.SetCondition(
			createDataPlaneCondition(metav1.ConditionTrue, kcfgdataplane.ResourceReadyReason, "", gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
	} else {
		k8sutils.SetCondition(
			createDataPlaneCondition(metav1.ConditionFalse, kcfgdataplane.WaitingToBecomeReadyReason, kcfgdataplane.WaitingToBecomeReadyMessage, gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
	}
	return dataplane, nil
}

func (r *Reconciler) provisionControlPlane(
	ctx context.Context,
	logger logr.Logger,
	gateway *gwtypes.Gateway,
	gatewayConfig *GatewayConfiguration,
) *gwtypes.ControlPlane {
	logger = logger.WithName("controlplaneProvisioning")

	log.Trace(logger, "looking for associated controlplanes")
	controlplanes, err := gatewayutils.ListControlPlanesForGateway(ctx, r.Client, gateway)
	if err != nil {
		log.Debug(logger, fmt.Sprintf("failed listing associated controlplanes - error: %v", err))
		k8sutils.SetCondition(
			createControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, err.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return nil
	}

	var controlPlane *gwtypes.ControlPlane

	count := len(controlplanes)
	switch {
	case count == 0:
		err := r.createControlPlane(ctx, gateway, gatewayConfig)
		if err != nil {
			log.Error(logger, err, "controlplane creation failed")
			k8sutils.SetCondition(
				createControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, err.Error(), gateway.Generation),
				gatewayConditionsAndListenersAware(gateway),
			)
		} else {
			log.Debug(logger, "controlplane created")
			k8sutils.SetCondition(
				createControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.ResourceCreatedOrUpdatedReason, kcfgdataplane.ResourceCreatedMessage, gateway.Generation),
				gatewayConditionsAndListenersAware(gateway),
			)
		}
		return nil
	case count > 1:
		err := fmt.Errorf("ControlPlanes found: %d, expected: 1, requeuing", count)
		k8sutils.SetCondition(
			createControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, err.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		log.Info(logger, "multiple controlplanes found for gateway, reducing", "count", count,
			"controlplanes", lo.Map(controlplanes, func(cp gwtypes.ControlPlane, _ int) string { return cp.Name }),
		)
		if rErr := k8sreduce.ReduceControlPlanes(ctx, r.Client, controlplanes); rErr != nil {
			log.Error(logger, rErr, "reducing controlplanes failed")
		}
		return nil
	}

	// If we continue, there is only one controlplane.
	controlPlane = controlplanes[0].DeepCopy()

	log.Trace(logger, "ensuring controlplane config is up to date")
	// compare options of controlplane with controlplane options of gatewayconfiguration.
	// if not configured in gatewayconfiguration, compare options of controlplane with an empty one.
	expectedControlPlaneOptions := gwtypes.ControlPlaneOptions{}
	if gatewayConfig.Spec.ControlPlaneOptions != nil {
		expectedControlPlaneOptions = gatewayConfig.Spec.ControlPlaneOptions.ControlPlaneOptions
	}
	expectedExtensions := []commonv1alpha1.ExtensionRef{}
	if gatewayConfig.Spec.Extensions != nil {
		expectedExtensions = gatewayConfig.Spec.Extensions
	}

	if !controlPlaneSpecDeepEqual(&controlPlane.Spec.ControlPlaneOptions, &expectedControlPlaneOptions) ||
		!reflect.DeepEqual(controlPlane.Spec.Extensions, expectedExtensions) {
		log.Trace(logger, "controlplane config is out of date")
		controlplaneOld := controlPlane.DeepCopy()
		controlPlane.Spec.ControlPlaneOptions = expectedControlPlaneOptions
		controlPlane.Spec.Extensions = expectedExtensions
		if err := r.Patch(ctx, controlPlane, client.MergeFrom(controlplaneOld)); err != nil {
			k8sutils.SetCondition(
				createControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, err.Error(), gateway.Generation),
				gatewayConditionsAndListenersAware(gateway),
			)
			return nil
		}
		k8sutils.SetCondition(
			createControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.ResourceCreatedOrUpdatedReason, kcfgdataplane.ResourceUpdatedMessage, gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
	}

	log.Trace(logger, "waiting for controlplane readiness")
	if !k8sutils.IsReady(controlPlane) {
		k8sutils.SetCondition(
			createControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.WaitingToBecomeReadyReason, kcfgdataplane.WaitingToBecomeReadyMessage, gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return nil
	}

	k8sutils.SetCondition(
		createControlPlaneCondition(metav1.ConditionTrue, kcfgdataplane.ResourceReadyReason, "", gateway.Generation),
		gatewayConditionsAndListenersAware(gateway),
	)
	return controlPlane
}

func (r *Reconciler) provisionKonnectGatewayControlPlane(
	ctx context.Context,
	logger logr.Logger,
	gateway *gwtypes.Gateway,
	gatewayClass *gatewayv1.GatewayClass,
	gatewayConfig *GatewayConfiguration,
) (cp *konnectv1alpha2.KonnectGatewayControlPlane, ready bool) {
	logger = logger.WithName("konnectGatewayControlPlaneProvisioning")

	log.Trace(logger, "Looking for associated KonnectGatewayControlPlanes")
	konnectControlPlanes, err := gatewayutils.ListKonnectGatewayControlPlanesForGateway(ctx, r.Client, gateway)
	if err != nil {
		log.Debug(logger, fmt.Sprintf("failed listing associated konnect gateway controlplanes - error: %v", err))
		k8sutils.SetCondition(
			createKonnectGatewayControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, err.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return nil, false
	}

	switch count := len(konnectControlPlanes); {
	case count == 0:
		_, err := r.createKonnectGatewayControlPlane(ctx, gateway, gatewayClass, gatewayConfig)
		if err != nil {
			log.Debug(logger, fmt.Sprintf("KonnectGatewayControlPlane creation failed - error: %v", err))
			k8sutils.SetCondition(
				createKonnectGatewayControlPlaneCondition(metav1.ConditionFalse, provisionFailureReason(err), err.Error(), gateway.Generation),
				gatewayConditionsAndListenersAware(gateway),
			)
			return nil, false
		} else {
			log.Debug(logger, "KonnectGatewayControlPlane created")
			k8sutils.SetCondition(
				createKonnectGatewayControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.ResourceCreatedOrUpdatedReason, kcfgdataplane.ResourceCreatedMessage, gateway.Generation),
				gatewayConditionsAndListenersAware(gateway),
			)
		}
		return nil, false
	case count > 1:
		err := fmt.Errorf("KonnectGatewayControlPlanes found: %d, expected: 1, requeuing", count)
		k8sutils.SetCondition(
			createKonnectGatewayControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, err.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		log.Debug(logger, "reducing KonnectGatewayControlPlanes", "count", count)
		if rErr := k8sreduce.ReduceKonnectGatewayControlPlane(ctx, r.Client, konnectControlPlanes); rErr != nil {
			log.Error(logger, rErr, "reducing KonnectGatewayControlPlanes failed")
			return nil, false
		}
		return nil, false
	}

	// If we continue, there is only one konnect gateway controlplane.
	konnectControlPlane := konnectControlPlanes[0].DeepCopy()

	log.Trace(logger, "ensuring KonnectGatewayControlPlane spec is up to date")
	patched, err := r.enforceKonnectGatewayControlPlaneSpec(ctx, gateway, gatewayClass, konnectControlPlane, gatewayConfig)
	if err != nil {
		log.Debug(logger, fmt.Sprintf("failed enforcing KonnectGatewayControlPlane spec - error: %v", err))
		k8sutils.SetCondition(
			createKonnectGatewayControlPlaneCondition(metav1.ConditionFalse, provisionFailureReason(err), err.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return konnectControlPlane, false
	}
	if patched {
		log.Debug(logger, "KonnectGatewayControlPlane spec updated")
		k8sutils.SetCondition(
			createKonnectGatewayControlPlaneCondition(metav1.ConditionFalse, kcfgdataplane.ResourceCreatedOrUpdatedReason, kcfgdataplane.ResourceUpdatedMessage, gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
	}

	log.Trace(logger, "Waiting for KonnectGatewayControlPlane readiness")
	if !k8sutils.IsProgrammed(konnectControlPlane) {
		k8sutils.SetCondition(
			createKonnectGatewayControlPlaneCondition(metav1.ConditionFalse, kcfgconsts.ConditionReason(configurationv1.ReasonPending), "Waiting for the resource to become programmed", gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return konnectControlPlane, false
	}

	k8sutils.SetCondition(
		createKonnectGatewayControlPlaneCondition(metav1.ConditionTrue, kcfgconsts.ConditionReason(configurationv1.ReasonProgrammed), "", gateway.Generation),
		gatewayConditionsAndListenersAware(gateway),
	)
	return konnectControlPlane, true
}

func (r *Reconciler) provisionKonnectExtension(
	ctx context.Context,
	logger logr.Logger,
	gateway *gwtypes.Gateway,
	gatewayClass *gatewayv1.GatewayClass,
	konnectControlPlane *konnectv1alpha2.KonnectGatewayControlPlane,
) *konnectv1alpha2.KonnectExtension {
	logger = logger.WithName("KonnectExtensionProvisioning")

	log.Trace(logger, "Looking for associated KonnectExtensions")
	konnectExtensions, err := gatewayutils.ListKonnectExtensionsForGateway(ctx, r.Client, gateway)
	if err != nil {
		log.Debug(logger, fmt.Sprintf("failed listing associated KonnectExtensions - error: %v", err))
		k8sutils.SetCondition(
			k8sutils.NewConditionWithGeneration(kcfggateway.KonnectExtensionReadyType, metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, err.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return nil
	}

	switch count := len(konnectExtensions); {
	case count == 0:
		_, err := r.createKonnectExtension(ctx, gateway, gatewayClass, konnectControlPlane)
		if err != nil {
			log.Debug(logger, fmt.Sprintf("KonnectExtension creation failed - error: %v", err))
			k8sutils.SetCondition(
				k8sutils.NewConditionWithGeneration(kcfggateway.KonnectExtensionReadyType, metav1.ConditionFalse, provisionFailureReason(err), err.Error(), gateway.Generation),
				gatewayConditionsAndListenersAware(gateway),
			)
		} else {
			log.Debug(logger, "KonnectExtension created")
			k8sutils.SetCondition(
				k8sutils.NewConditionWithGeneration(kcfggateway.KonnectExtensionReadyType, metav1.ConditionFalse, kcfgdataplane.ResourceCreatedOrUpdatedReason, kcfgdataplane.ResourceCreatedMessage, gateway.Generation),
				gatewayConditionsAndListenersAware(gateway),
			)
		}
		return nil
	case count > 1:
		err := fmt.Errorf("KonnectExtensions found: %d, expected: 1, requeuing", count)
		k8sutils.SetCondition(
			k8sutils.NewConditionWithGeneration(kcfggateway.KonnectExtensionReadyType, metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason, err.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		log.Debug(logger, "reducing KonnectExtensions", "count", count)
		if rErr := k8sreduce.ReduceKonnectExtension(ctx, r.Client, konnectExtensions); rErr != nil {
			log.Error(logger, rErr, "reducing KonnectExtensions failed")
			return nil
		}
		return nil
	}

	// If we continue, there is only one konnect extension.
	konnectExtension := konnectExtensions[0].DeepCopy()

	// Handle KonnectExtension whose ControlPlaneRef is not valid.
	// Two cases:
	// 1. Transient: CP exists, matches, but not yet programmed (Konnect API temporarily down)
	//    → wait for KonnectExtension controller to re-validate
	// 2. Stale ref: CP ref points to different/old KGCP (e.g., manual deletion+recreation)
	//    → delete only the KonnectExtension for recreation (ref is immutable per CEL rule)
	// DataPlanes are NEVER deleted: they handle missing extensions gracefully
	// (setting KonnectExtensionApplied=False while continuing to serve traffic).
	log.Debug(logger, "ensuring KonnectExtension references valid KonnectGatewayControlPlane")
	if cond, ok := k8sutils.GetCondition(konnectv1alpha1.ControlPlaneRefValidConditionType, konnectExtension); ok && cond.Status != metav1.ConditionTrue {
		k8sutils.SetCondition(
			k8sutils.NewConditionWithGeneration(
				kcfggateway.KonnectExtensionReadyType, metav1.ConditionFalse, kcfgdataplane.UnableToProvisionReason,
				fmt.Sprintf("KonnectExtension %s/%s does not reference a valid KonnectGatewayControlPlane",
					konnectExtension.Namespace, konnectExtension.Name,
				),
				gateway.Generation,
			),
			gatewayConditionsAndListenersAware(gateway),
		)

		// If extension refs the current CP, the condition is transient — wait for reconciliation.
		cpRef := konnectExtension.Spec.Konnect.ControlPlane.Ref.KonnectNamespacedRef
		if cpRef != nil && konnectControlPlane != nil && cpRef.Name == konnectControlPlane.Name {
			log.Debug(logger,
				"KonnectExtension ControlPlaneRef matches current KonnectGatewayControlPlane, waiting for reconciliation",
				"KonnectExtension", client.ObjectKeyFromObject(konnectExtension),
				"KonnectGatewayControlPlane", client.ObjectKeyFromObject(konnectControlPlane),
			)
			return nil
		}

		// Extension refs a different/stale CP — delete extension only for recreation.
		log.Debug(logger,
			"KonnectExtension references stale KonnectGatewayControlPlane, deleting for recreation",
			"KonnectExtension", client.ObjectKeyFromObject(konnectExtension),
		)
		if err := r.Delete(ctx, konnectExtension); err != nil && !apierrors.IsNotFound(err) {
			log.Error(logger, err, "deleting stale KonnectExtension failed",
				"KonnectExtension", client.ObjectKeyFromObject(konnectExtension))
		}
		return nil
	}

	log.Trace(logger, "ensuring KonnectExtension spec is up to date")
	if patched, err := r.enforceKonnectExtensionSpec(ctx, gateway, gatewayClass, konnectExtension); err != nil {
		log.Debug(logger, fmt.Sprintf("failed enforcing KonnectExtension spec - error: %v", err))
		k8sutils.SetCondition(
			k8sutils.NewConditionWithGeneration(kcfggateway.KonnectExtensionReadyType, metav1.ConditionFalse, provisionFailureReason(err), err.Error(), gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return konnectExtension
	} else if patched {
		log.Debug(logger, "KonnectExtension spec updated")
		k8sutils.SetCondition(
			k8sutils.NewConditionWithGeneration(kcfggateway.KonnectExtensionReadyType, metav1.ConditionFalse, kcfgdataplane.ResourceCreatedOrUpdatedReason, kcfgdataplane.ResourceUpdatedMessage, gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
	}

	log.Trace(logger, "waiting for KonnectExtension readiness")
	if !k8sutils.IsReady(konnectExtension) {
		k8sutils.SetCondition(
			k8sutils.NewConditionWithGeneration(kcfggateway.KonnectExtensionReadyType, metav1.ConditionFalse, kcfgdataplane.WaitingToBecomeReadyReason, kcfgdataplane.WaitingToBecomeReadyMessage, gateway.Generation),
			gatewayConditionsAndListenersAware(gateway),
		)
		return nil
	}

	k8sutils.SetCondition(
		k8sutils.NewConditionWithGeneration(kcfggateway.KonnectExtensionReadyType, metav1.ConditionTrue, kcfgdataplane.ResourceReadyReason, "", gateway.Generation),
		gatewayConditionsAndListenersAware(gateway),
	)
	return konnectExtension
}

// setDataPlaneOptionsDefaults sets the default DataPlane options not overriding
// what's been provided only filling in those fields that were unset or empty.
func setDataPlaneOptionsDefaults(opts *operatorv1beta1.DataPlaneOptions, defaultImage string, isHybrid bool) {
	if opts.Deployment.PodTemplateSpec == nil {
		opts.Deployment.PodTemplateSpec = &corev1.PodTemplateSpec{}
	}

	container := k8sutils.GetPodContainerByName(&opts.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
	if container != nil {
		if container.Image == "" {
			container.Image = defaultImage
		}
		probe := k8sresources.GenerateDataPlaneReadinessProbe(consts.DataPlaneStatusReadyEndpoint)
		cProbe := container.ReadinessProbe
		if cProbe == nil {
			// For Gateway we set DataPlane's readiness probe to /status/ready so that
			// it's only marked ready when it receives the configuration from the ControlPlane.
			container.ReadinessProbe = probe
		} else if cProbe.HTTPGet == nil && cProbe.Exec == nil && cProbe.TCPSocket == nil && cProbe.GRPC == nil {
			// If user specified custom readiness probe settings (e.g. initial delay, timeout, etc)
			// but has not specified the actual probe, then we ensure that the default HTTPGet probe is used.
			container.ReadinessProbe.HTTPGet = probe.HTTPGet
		}
	} else {
		// Because we currently require image to be specified for DataPlanes
		// we need to add it here. After #20 gets resolved this won't be needed
		// anymore.
		// Related:
		// - https://github.com/kong/kong-operator/issues/20
		// - https://github.com/kong/kong-operator/issues/754
		opts.Deployment.PodTemplateSpec.Spec.Containers = append(opts.Deployment.PodTemplateSpec.Spec.Containers, corev1.Container{
			Name:           consts.DataPlaneProxyContainerName,
			Image:          defaultImage,
			ReadinessProbe: k8sresources.GenerateDataPlaneReadinessProbe(consts.DataPlaneStatusReadyEndpoint),
		})
		container = &opts.Deployment.PodTemplateSpec.Spec.Containers[len(opts.Deployment.PodTemplateSpec.Spec.Containers)-1]
	}

	const routeMatchCalculationEnvKey = "KONG_ROUTE_MATCH_CALCULATION"
	if isHybrid && !slices.ContainsFunc(container.Env, func(env corev1.EnvVar) bool {
		return env.Name == routeMatchCalculationEnvKey
	}) {
		// The original calculation overlaps regex_priority with native match-field bits.
		container.Env = append(container.Env, corev1.EnvVar{
			Name:  routeMatchCalculationEnvKey,
			Value: "strict",
		})
	}

	// If no replicas are set, set it to default 1, but only if Scaling is not set as well.
	if opts.Deployment.Replicas == nil && opts.Deployment.Scaling == nil {
		opts.Deployment.Replicas = new(int32(1))
	}
}

func createDataPlaneCondition(status metav1.ConditionStatus, reason kcfgconsts.ConditionReason, message string, observedGeneration int64) metav1.Condition {
	return k8sutils.NewConditionWithGeneration(kcfggateway.DataPlaneReadyType, status, reason, message, observedGeneration)
}

func createControlPlaneCondition(status metav1.ConditionStatus, reason kcfgconsts.ConditionReason, message string, observedGeneration int64) metav1.Condition {
	return k8sutils.NewConditionWithGeneration(kcfggateway.ControlPlaneReadyType, status, reason, message, observedGeneration)
}

func createKonnectGatewayControlPlaneCondition(status metav1.ConditionStatus, reason kcfgconsts.ConditionReason, message string, observedGeneration int64) metav1.Condition {
	return k8sutils.NewConditionWithGeneration(kcfggateway.KonnectGatewayControlPlaneProgrammedType, status, reason, message, observedGeneration)
}

// provisionFailureReason returns the condition reason to set on the Gateway
// when provisioning a Konnect resource fails with err: InvalidKonnectLabelsReason
// for invalid Konnect labels annotations (which must not be retried) and
// UnableToProvisionReason otherwise.
func provisionFailureReason(err error) kcfgconsts.ConditionReason {
	if _, ok := errors.AsType[invalidKonnectLabelsError](err); ok {
		return kcfggateway.InvalidKonnectLabelsReason
	}
	return kcfgdataplane.UnableToProvisionReason
}

// handleInvalidKonnectLabels marks the Gateway as not Programmed and persists
// its status when provisioning failed because of an invalid Konnect labels
// annotation. The Gateway is not requeued: fixing the annotation on the
// Gateway or its GatewayClass triggers a new reconciliation.
func (r *Reconciler) handleInvalidKonnectLabels(
	ctx context.Context,
	logger logr.Logger,
	gateway, oldGateway *gwtypes.Gateway,
	condition metav1.Condition,
) (ctrl.Result, error) {
	log.Info(logger, "invalid Konnect labels annotation, waiting for it to be fixed", "message", condition.Message)
	gwConditionAware := gatewayConditionsAndListenersAware(gateway)
	gwConditionAware.setProgrammed(metav1.ConditionFalse)
	// Use the diff-less write so a reconcile that changes nothing writes nothing.
	// This path runs on every reconcile while the annotation stays invalid.
	if err := r.applyStatusPatch(ctx, logger, gateway, oldGateway); err != nil {
		return requeueOnConflict(err)
	}
	return ctrl.Result{}, nil
}

// patchStatus patches the resource status with the Merge strategy.
// The optimistic lock makes a patch computed from a stale cached copy fail with
// a conflict instead of overwriting status written by others: a JSON merge
// patch replaces list fields such as status.conditions wholesale, so a stale
// patch would delete conditions added by other actors.
func (r *Reconciler) patchStatus(ctx context.Context, gateway, oldGateway *gwtypes.Gateway) error {
	if err := r.Client.Status().Patch(ctx, gateway,
		client.MergeFromWithOptions(oldGateway, client.MergeFromWithOptimisticLock{})); err != nil {
		return err
	}
	// A reconcile can write status more than once. Keep the patch base on the
	// version this write produced so the next write does not conflict with it.
	oldGateway.ResourceVersion = gateway.ResourceVersion
	return nil
}

// applyStatusPatch patches the Gateway status if the diff between oldGateway and
// gateway is not empty. It uses the same optimistic lock as patchStatus.
func (r *Reconciler) applyStatusPatch(
	ctx context.Context, logger logr.Logger, gateway, oldGateway *gwtypes.Gateway,
) error {
	res, err := patch.ApplyStatusPatchIfNotEmpty(
		ctx,
		r.Client,
		logger,
		gateway,
		oldGateway,
		client.MergeFromWithOptimisticLock{},
	)
	if err != nil {
		return err
	}
	if res == op.Updated {
		oldGateway.ResourceVersion = gateway.ResourceVersion
	}
	return nil
}

// requeueOnConflict turns a status patch conflict into a requeue instead of an
// error: the next reconcile reads the current object, including the fields
// written by others that caused the conflict.
func requeueOnConflict(err error) (ctrl.Result, error) {
	if apierrors.IsConflict(err) {
		return ctrl.Result{Requeue: true}, nil
	}
	return ctrl.Result{}, err
}

func dataPlaneSpecDeepEqual(specCurrent, specExpected *operatorv1beta1.DataPlaneOptions, isHybrid bool) bool {
	specCurrentExtensions := specCurrent.Extensions
	specExpectedExtensions := specExpected.Extensions
	// For Hybrid gateways ignore KonnectExtension in the comparison,
	// it's managed later (separately) by the Gateway controller.
	if isHybrid {
		filter := func(e commonv1alpha1.ExtensionRef, _ int) bool {
			return e.Group != konnectv1alpha2.SchemeGroupVersion.Group ||
				e.Kind != konnectv1alpha2.KonnectExtensionKind
		}
		specCurrentExtensions = lo.Filter(specCurrentExtensions, filter)
		specExpectedExtensions = lo.Filter(specExpectedExtensions, filter)
	}
	// Consider slices equal if both are empty or nil, or if they are deeply equal.
	// This is to avoid infinite reconciliation loops when one of the specs has nil value
	// and the other has an empty slice.
	extensionsEqual := len(specCurrentExtensions) == 0 && len(specExpectedExtensions) == 0 ||
		reflect.DeepEqual(specCurrentExtensions, specExpectedExtensions)
	pluginsToInstallEqual := len(specCurrent.PluginsToInstall) == 0 && len(specExpected.PluginsToInstall) == 0 ||
		reflect.DeepEqual(specCurrent.PluginsToInstall, specExpected.PluginsToInstall)

	// TODO: Doesn't take .Rollout field into account.
	return deploymentOptionsDeepEqual(&specCurrent.Deployment, &specExpected.Deployment) &&
		compare.NetworkOptionsDeepEqual(&specCurrent.Network, &specExpected.Network) &&
		compare.DataPlaneResourceOptionsDeepEqual(&specCurrent.Resources, &specExpected.Resources) &&
		extensionsEqual &&
		pluginsToInstallEqual
}

func controlPlaneSpecDeepEqual(spec1, spec2 *gwtypes.ControlPlaneOptions) bool {
	return reflect.DeepEqual(spec1, spec2)
}

func deploymentOptionsDeepEqual(o1, o2 *operatorv1beta1.DataPlaneDeploymentOptions, envVarsToIgnore ...string) bool { //nolint:unparam
	if o1 == nil && o2 == nil {
		return true
	}

	if (o1 == nil && o2 != nil) || (o1 != nil && o2 == nil) {
		return false
	}

	if !reflect.DeepEqual(o1.Replicas, o2.Replicas) {
		return false
	}

	if !reflect.DeepEqual(o1.Scaling, o2.Scaling) {
		return false
	}

	if !maps.Equal(o1.Labels, o2.Labels) {
		return false
	}

	if !maps.Equal(o1.Annotations, o2.Annotations) {
		return false
	}

	if o1.Hardened != o2.Hardened {
		return false
	}

	opts := []cmp.Option{
		cmp.Comparer(k8sresources.ResourceRequirementsEqual),
		cmp.Comparer(func(a, b []corev1.EnvVar) bool {
			// Throw out env vars that we ignore.
			a = lo.Filter(a, func(e corev1.EnvVar, _ int) bool {
				return !slices.Contains(envVarsToIgnore, e.Name)
			})
			b = lo.Filter(b, func(e corev1.EnvVar, _ int) bool {
				return !slices.Contains(envVarsToIgnore, e.Name)
			})

			// And compare.
			return reflect.DeepEqual(a, b)
		}),
	}
	return cmp.Equal(&o1.PodTemplateSpec, &o2.PodTemplateSpec, opts...)
}

// dataPlaneAdminAPIDisabled mirrors the DataPlane controller: extensions are
// applied only when Konnect is enabled.
func (r *Reconciler) dataPlaneAdminAPIDisabled(ctx context.Context, dp *operatorv1beta1.DataPlane) (bool, error) {
	if !r.KonnectEnabled {
		return false, nil
	}
	return extensionskonnect.DataPlaneAdminAPIDisabled(ctx, r.Client, dp)
}

func listenerSetRoutesEnabledForGateway(gatewayConfig *GatewayConfiguration) bool {
	if gatewayConfig == nil {
		return true
	}
	return gwconfigutils.ListenerSetRoutesEnabled(gatewayConfig) && !gwconfigutils.IsGatewayHybrid(gatewayConfig)
}
