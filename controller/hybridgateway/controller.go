package hybridgateway

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8smanagedfields "k8s.io/apimachinery/pkg/util/managedfields"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	ctrlconsts "github.com/kong/kong-operator/v2/controller/consts"
	eventconst "github.com/kong/kong-operator/v2/controller/hybridgateway/const/events"
	finalizerconst "github.com/kong/kong-operator/v2/controller/hybridgateway/const/finalizers"
	"github.com/kong/kong-operator/v2/controller/hybridgateway/converter"
	hybridgatewayerrors "github.com/kong/kong-operator/v2/controller/hybridgateway/errors"
	"github.com/kong/kong-operator/v2/controller/hybridgateway/events"
	"github.com/kong/kong-operator/v2/controller/hybridgateway/metadata"
	"github.com/kong/kong-operator/v2/controller/hybridgateway/watch"
	"github.com/kong/kong-operator/v2/controller/pkg/finalizer"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
)

const (
	// ControllerName is the name used for logging and event recording in the hybrid gateway controller.
	ControllerName = "hybridgateway"
	// requeueWhileWaiting is a short safety requeue used when we intentionally
	// wait for prerequisites (e.g., Programmed dependencies) before proceeding.
	requeueWhileWaiting = time.Second
	// deletionRequeuePriority keeps ordered deletion continuations ahead of normal work.
	// Lower positive values remain available for future intermediate priorities.
	deletionRequeuePriority = 1000
)

// orderedCleanupRequeue continues a multi-GVK cleanup pass on the next step.
// RequeueAfter keeps the rate limiter from growing the delay for each step.
func orderedCleanupRequeue() ctrl.Result {
	priority := deletionRequeuePriority
	return ctrl.Result{
		RequeueAfter: ctrlconsts.RequeueWithoutBackoff,
		Priority:     &priority,
	}
}

//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=get;list;watch;patch
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes/status,verbs=get;update
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=grpcroutes,verbs=get;list;watch;patch
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=grpcroutes/status,verbs=get;update
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=tlsroutes,verbs=get;list;watch;patch
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=tlsroutes/status,verbs=get;update
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=tcproutes,verbs=get;list;watch;patch
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=tcproutes/status,verbs=get;update
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=udproutes,verbs=get;list;watch;patch
//+kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=udproutes/status,verbs=get;update

//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongroutes,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongroutes/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongservices,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=core,resources=events,verbs=create;patch
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongservices/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongupstreams,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongupstreams/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongupstreampolicies,verbs=get;list;watch
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongtargets,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongtargets/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongplugins,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongplugins/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongpluginbindings,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongpluginbindings/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongcertificates,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongcertificates/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongreferencegrants,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongsnis,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=configuration.konghq.com,resources=kongsnis/status,verbs=get;update;patch

// HybridGatewayReconciler is a generic reconciler for handling Gateway API resources
// in a hybrid environment. It operates on objects implementing the RootObject and
// RootObjectPtr interfaces, allowing flexible reconciliation logic for different resource types.
type HybridGatewayReconciler[t converter.RootObject, tPtr converter.RootObjectPtr[t]] struct {
	client.Client

	// EventRecorder is used to record Kubernetes events with type-specific reasons.
	eventRecorder *events.TypedEventRecorder
	// FQDNMode indicates whether to use FQDN endpoints for service discovery.
	fqdnMode bool
	// ClusterDomain is the cluster domain to use for FQDN (empty uses service.namespace.svc format).
	clusterDomain string
	// typeConverter is the shared, live-rebuilding managedfields.TypeConverter used for
	// server-side apply structured-merge-diff comparisons/extractions in enforceState.
	typeConverter k8smanagedfields.TypeConverter
	// ReferenceGrantVersion is the ReferenceGrant API GroupVersion (v1 or v1beta1)
	// served by the cluster. It's done this way to be able to support GWAPI < v1.5.
	referenceGrantVersion schema.GroupVersion
	// endpointSlicePriority gives a higher queue priority to routes enqueued by EndpointSlice events.
	endpointSlicePriority bool
	// maxConcurrentReconciles is the number of workers. 0 keeps the controller-runtime default.
	maxConcurrentReconciles uint
}

// NewHybridGatewayReconciler creates a new instance of GatewayAPIHybridReconciler for the specified
// generic types t and tPtr. It initializes the reconciler with the client from the provided manager.
func NewHybridGatewayReconciler[t converter.RootObject, tPtr converter.RootObjectPtr[t]](
	mgr ctrl.Manager,
	fqdnMode bool,
	clusterDomain string,
	typeConverter k8smanagedfields.TypeConverter,
	referenceGrantVersion schema.GroupVersion,
	endpointSlicePriority bool,
	maxConcurrentReconciles uint,
) *HybridGatewayReconciler[t, tPtr] {
	return &HybridGatewayReconciler[t, tPtr]{
		Client:                  mgr.GetClient(),
		eventRecorder:           events.NewTypedEventRecorder(mgr.GetEventRecorder(ControllerName)),
		fqdnMode:                fqdnMode,
		clusterDomain:           clusterDomain,
		typeConverter:           typeConverter,
		referenceGrantVersion:   referenceGrantVersion,
		endpointSlicePriority:   endpointSlicePriority,
		maxConcurrentReconciles: maxConcurrentReconciles,
	}
}

// SetupWithManager sets up the controller with the provided manager.
// It registers the reconciler to watch and manage resources of type 'u'.
func (r *HybridGatewayReconciler[t, tPtr]) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	obj := any(new(t)).(tPtr)

	// Register the hybrid-routes annotation field index for all child resource
	// types, so orphan cleanup and status listing can query the cached client
	// for the children of a single root object instead of listing every child
	// carrying the broad managed-by label. Registration is idempotent, as this
	// method runs once per root-object controller sharing the same manager.
	if err := metadata.RegisterHybridRouteOwnerIndexes(ctx, mgr.GetFieldIndexer()); err != nil {
		return err
	}

	b := ctrl.NewControllerManagedBy(mgr).For(obj)
	if r.maxConcurrentReconciles > 0 {
		b = b.WithOptions(controller.Options{MaxConcurrentReconciles: int(r.maxConcurrentReconciles)})
	}

	// Add filtering predicates if applicable.
	if predicateFuncs, err := watch.FilterBy(ctx, r.Client, obj); err != nil {
		return err
	} else if predicateFuncs != nil {
		b = b.WithEventFilter(*predicateFuncs)
	}

	ignoreConditionTimestampOnly := builder.WithPredicates(watch.IgnoreConditionTimestampOnlyUpdates())

	// Add watches for owned resources.
	for _, o := range watch.Owns(obj) {
		b = b.Owns(o, ignoreConditionTimestampOnly)
	}

	// Add watches for other resources. Generated entities that are not owned,
	// such as client-certificate KongCertificates, are only watched here.
	for _, w := range watch.Watches(obj, r.Client, r.referenceGrantVersion) {
		b = b.Watches(w.Object, w.Handler(r.endpointSlicePriority), ignoreConditionTimestampOnly)
	}

	return b.Complete(reconcile.AsReconciler[tPtr](r.Client, r))
}

// Reconcile reconciles the state of a custom resource by fetching the object,
// converting it to the expected type, translating it, and enforcing its desired state.
func (r *HybridGatewayReconciler[t, tPtr]) Reconcile(ctx context.Context, obj tPtr) (ctrl.Result, error) {
	logger := ctrllog.FromContext(ctx).WithName(ControllerName)

	rootObj, ok := any(*obj).(t)
	if !ok {
		return ctrl.Result{}, fmt.Errorf("failed to convert object of type %T to route object type %T", obj, rootObj)
	}

	gvk := obj.GetObjectKind().GroupVersionKind()
	log.Debug(logger, "Reconciling object", "Group", gvk.Group, "Kind", gvk.Kind)

	// Determine if we should process this object.
	if !shouldProcessObject[t](ctx, r.Client, obj, logger) {
		return ctrl.Result{}, nil
	}

	// Handle deletion and finalizer cleanup
	if obj.GetDeletionTimestamp() != nil {
		return r.handleDeletion(ctx, logger, obj, rootObj)
	}

	// Ensure finalizer is present
	finalizerName := finalizerconst.GetFinalizerForType(rootObj)
	if !controllerutil.ContainsFinalizer(obj, finalizerName) {
		log.Debug(logger, "Adding finalizer", "finalizer", finalizerName)
		old := obj.DeepCopyObject().(tPtr)
		controllerutil.AddFinalizer(obj, finalizerName)
		// Optimistic lock ensures a patch computed from a stale cached copy fails with
		// a conflict instead of re-adding finalizers removed by other controllers.
		if err := r.Patch(ctx, obj, client.MergeFromWithOptions(old, client.MergeFromWithOptimisticLock{})); err != nil {
			if result, ok := requeueOnConflict(err, logger, "Adding finalizer conflicted, requeueing"); ok {
				return result, nil
			}
			log.Error(logger, err, "Failed to add finalizer", "finalizer", finalizerName)
			return finalizer.HandlePatchOrUpdateError(err, logger)
		}
		return ctrl.Result{Requeue: true}, nil
	}

	conv, err := converter.NewConverter(rootObj, r.Client, r.fqdnMode, r.clusterDomain, r.referenceGrantVersion)
	if err != nil {
		return ctrl.Result{}, err
	}

	// Phase 1: Status Update.
	statusChanged, stop, err := enforceStatus(ctx, logger, conv)
	if err != nil && !apierrors.IsConflict(err) {
		// Record status update failure event.
		r.eventRecorder.Eventf(
			obj,
			corev1.EventTypeWarning,
			eventconst.EventReasonStatusUpdateFailed,
			fmt.Sprintf("Status update failed: %v", err),
		)
		return ctrl.Result{}, err
	} else if apierrors.IsConflict(err) {
		return ctrl.Result{RequeueAfter: ctrlconsts.RequeueWithoutBackoff}, nil
	}
	if stop {
		log.Debug(logger, "Stopping further reconciliation as the resource is not ready for processing")
		return ctrl.Result{}, nil
	}

	// Only emit success event if status was actually changed.
	if statusChanged {
		r.eventRecorder.Eventf(
			obj,
			corev1.EventTypeNormal,
			eventconst.EventReasonStatusUpdateSucceeded,
			"Status successfully updated",
		)
		log.Trace(logger, "Status updated, requeueing")
		// RequeueAfter bypasses the rate limiter. A rate-limited requeue here would
		// add to a delay that grows with every Programmed transition.
		return ctrl.Result{RequeueAfter: ctrlconsts.RequeueWithoutBackoff}, nil
	}

	// Phase 2: Translation.
	resourceCount, err := translate(conv, ctx, logger)
	invalidClientCertificate := hybridgatewayerrors.OnlyClientCertificateRefErrors(err)
	if err != nil {
		// Record translation failure event.
		r.eventRecorder.Eventf(
			obj,
			corev1.EventTypeWarning,
			eventconst.EventReasonTranslationFailed,
			fmt.Sprintf("Translation failed: %v", err),
		)
		if !invalidClientCertificate {
			return ctrl.Result{}, err
		}
		log.Info(logger, "Removing bindings for invalid upstream client certificate references", "error", err)
	}

	// Record translation success event.
	if err == nil {
		r.eventRecorder.Eventf(
			obj,
			corev1.EventTypeNormal,
			eventconst.EventReasonTranslationSucceeded,
			fmt.Sprintf("Successfully translated to %d Kong resources", resourceCount),
		)
	}

	// Phase 3: Status Update (Accepted/ResolvedRefs/Programmed)
	// If the converter supports status updates for the root object (e.g., HTTPRoute),
	// build and persist status conditions before enforcing state. This ensures that
	// conformance tests expecting immediate status (e.g., NoMatchingParent) observe
	// the conditions even when no resources are applied.
	if su, ok := any(conv).(interface {
		UpdateRootObjectStatus(context.Context, logr.Logger) (bool, bool, error)
	}); ok {
		updated, stop, err := su.UpdateRootObjectStatus(ctx, logger)
		if err != nil {
			// Record status update failure event and exit.
			r.eventRecorder.Eventf(
				obj,
				corev1.EventTypeWarning,
				eventconst.EventReasonStatusUpdateFailed,
				fmt.Sprintf("Status update failed: %v", err),
			)
			return ctrl.Result{}, err
		}
		if updated {
			// Safe to continue: this only updates the HTTPRoute status subresource.
			// controller-runtime will enqueue a follow-up reconcile, but same-key
			// reconciles are serialized, and state enforcement uses the already-computed
			// desired state, not fresh root status.
			log.Trace(logger, "Root object status updated")
		}
		if stop {
			// Accepted or ResolvedRefs is False; do not proceed with applying resources.
			log.Debug(logger, "Halting reconciliation after status update (invalid or unresolved references)")
			return ctrl.Result{}, nil
		}
	}

	// Revocation must not wait for unrelated desired rules to become ready.
	// Invalid rules are absent from desired state; remove their old bindings first.
	if invalidClientCertificate {
		deleted, err := cleanOrphanedResources[t, tPtr](ctx, r.Client, logger, conv, orphanCleanupOptions{waitForDeletes: true})
		if err != nil {
			if result, ok := requeueOnConflict(err, logger, "Client certificate revocation cleanup conflicted, requeueing"); ok {
				return result, nil
			}
			return ctrl.Result{}, fmt.Errorf("failed to clean up invalid client certificate bindings: %w", err)
		}
		if deleted {
			return orderedCleanupRequeue(), nil
		}
	}

	// Phase 4: State Enforcement.
	applied, waiting, err := enforceState(ctx, r.Client, r.typeConverter, logger, conv)
	if err != nil {
		// Record state enforcement failure event.
		r.eventRecorder.Eventf(
			obj,
			corev1.EventTypeWarning,
			eventconst.EventReasonStateEnforcementFailed,
			fmt.Sprintf("State enforcement failed: %v", err),
		)
		return ctrl.Result{}, err
	}

	// Only emit success event if state was actually changed.
	if applied {
		r.eventRecorder.Eventf(
			obj,
			corev1.EventTypeNormal,
			eventconst.EventReasonStateEnforcementSucceeded,
			fmt.Sprintf("Kong resources successfully enforced: %d total", resourceCount),
		)
		log.Trace(logger, "State changed, requeueing")
		// RequeueAfter bypasses the rate limiter so the next Kong resource is
		// applied without an accumulating delay (see the status update above).
		return ctrl.Result{RequeueAfter: ctrlconsts.RequeueWithoutBackoff}, nil
	}

	// If we are intentionally waiting for prerequisites (e.g., Programmed deps),
	// schedule a short requeue as a safety net in case watch events are delayed.
	if waiting {
		return ctrl.Result{RequeueAfter: requeueWhileWaiting}, nil
	}

	// Phase 4.5: Readiness gate before orphan cleanup.
	// Keep an obsolete Secret-backed certificate until its KongService has actually
	// switched client authentication in Konnect, not just changed its Kubernetes spec.
	if ready, err := desiredClientCertificateBindingsReady(ctx, r.Client, logger, conv); err != nil {
		return ctrl.Result{}, err
	} else if !ready {
		return ctrl.Result{RequeueAfter: requeueWhileWaiting}, nil
	}

	// For converters that opt in (currently HTTPRoute), defer deleting orphaned resources
	// until all desired resources are Programmed. This prevents removing stale resources
	// before their replacements are live in the data plane, which would otherwise open a
	// traffic gap when a spec change rotates the desired resource names.
	if checker, ok := any(conv).(converter.DesiredStateReadinessChecker); ok {
		ready, err := checker.DesiredResourcesReady(ctx, logger)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !ready {
			log.Debug(logger, "Desired resources not ready yet, deferring orphan cleanup")
			return ctrl.Result{RequeueAfter: requeueWhileWaiting}, nil
		}
	}

	// Phase 5: Orphan Cleanup.
	orphansDeleted, err := cleanOrphanedResources[t, tPtr](ctx, r.Client, logger, conv, orphanCleanupOptions{waitForDeletes: true})
	if err != nil {
		if result, ok := requeueOnConflict(err, logger, "Orphan cleanup conflicted, requeueing"); ok {
			return result, nil
		}
		// Record orphan cleanup failure event.
		r.eventRecorder.Eventf(
			obj,
			corev1.EventTypeWarning,
			eventconst.EventReasonOrphanCleanupFailed,
			fmt.Sprintf("Orphan cleanup failed: %v", err),
		)
		return ctrl.Result{}, err
	}

	// If we need to requeue to continue the multi-step deletion process, do it now.
	// This is critical for security: we process one resource type at a time, waiting for each
	// type to be fully deleted before moving to the next type (e.g., delete KongRoute before
	// KongPluginBinding to prevent routes from being active without security plugins).
	if orphansDeleted {
		log.Debug(logger, "Orphan cleanup in progress, requeueing to continue multi-step deletion")
		r.eventRecorder.Eventf(
			obj,
			corev1.EventTypeNormal,
			eventconst.EventReasonOrphanCleanupSucceeded,
			"Orphan cleanup in progress",
		)
		return orderedCleanupRequeue(), nil
	}

	// Remove finalizer if it is no longer needed.
	// This is done after all processing to ensure that if the object is still
	// being managed by us, the finalizer remains.
	removed, err := removeFinalizerIfNotManaged[t](ctx, r.Client, obj, logger)
	if err != nil {
		if result, ok := requeueOnConflict(err, logger, "Finalizer removal conflicted, requeueing"); ok {
			return result, nil
		}
		return ctrl.Result{}, err
	}

	if removed {
		log.Debug(logger, "Finalizer removed, from object no longer managed by us")
	}

	log.Debug(logger, "Object reconciliation completed", "Group", gvk.Group, "Kind", gvk.Kind)

	return ctrl.Result{}, nil
}

// handleDeletion handles the deletion of a resource object by cleaning up generated resources
// and removing the finalizer. This ensures that all Kong resources generated from the resource
// are properly cleaned up before the resource is deleted from the cluster.
func (r *HybridGatewayReconciler[t, tPtr]) handleDeletion(ctx context.Context, logger logr.Logger, obj tPtr, rootObj t) (ctrl.Result, error) {
	log.Debug(logger, "Handling resource deletion")

	// Create converter to get the cleanup logic
	conv, err := converter.NewConverter(rootObj, r.Client, r.fqdnMode, r.clusterDomain, r.referenceGrantVersion)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to create converter for cleanup: %w", err)
	}

	// Clean up all generated resources by calling the same cleanup logic as orphan cleanup
	// but with no desired resources (simulating what cleanOrphanedResources does when desiredObjects is empty)
	orphansDeleted, err := r.cleanupGeneratedResources(ctx, logger, conv)
	if err != nil {
		if result, ok := requeueOnConflict(err, logger, "Deletion cleanup conflicted, requeueing"); ok {
			return result, nil
		}
		// Record cleanup failure event
		r.eventRecorder.Eventf(
			obj,
			corev1.EventTypeWarning,
			eventconst.EventReasonOrphanCleanupFailed,
			fmt.Sprintf("Deletion cleanup failed: %v", err),
		)
		return ctrl.Result{}, fmt.Errorf("failed to cleanup generated resources: %w", err)
	}

	// If resources are still being deleted, requeue to continue the multi-step deletion process.
	// We must wait for all resources to be fully deleted before removing the finalizer.
	if orphansDeleted {
		log.Debug(logger, "Resource deletion cleanup in progress, requeueing to continue")
		r.eventRecorder.Eventf(
			obj,
			corev1.EventTypeNormal,
			eventconst.EventReasonOrphanCleanupSucceeded,
			"Deletion cleanup in progress",
		)
		// Deletion continuations must run before ordinary Gateway-fanout work.
		// RequeueAfter also avoids the rate limiter's increasing retry delay.
		return orderedCleanupRequeue(), nil
	}

	// All resources have been deleted, now we can remove the finalizer.
	log.Debug(logger, "All generated resources deleted, removing finalizer")

	// Remove finalizer using patch for safer concurrent updates.
	finalizerName := finalizerconst.GetFinalizerForType(rootObj)
	old := obj.DeepCopyObject().(tPtr)
	if controllerutil.RemoveFinalizer(obj, finalizerName) {
		log.Debug(logger, "Removing finalizer", "finalizer", finalizerName)
		// Optimistic lock ensures a patch computed from a stale cached copy fails with
		// a conflict instead of re-adding finalizers removed by other controllers.
		if err := r.Patch(ctx, obj, client.MergeFromWithOptions(old, client.MergeFromWithOptimisticLock{})); err != nil {
			return finalizer.HandlePatchOrUpdateError(err, logger)
		}
	}

	log.Debug(logger, "Resource deletion completed successfully")
	return ctrl.Result{}, nil
}

func requeueOnConflict(err error, logger logr.Logger, message string) (ctrl.Result, bool) {
	if !apierrors.IsConflict(err) {
		return ctrl.Result{}, false
	}
	log.Debug(logger, message)
	return ctrl.Result{RequeueAfter: ctrlconsts.RequeueWithoutBackoff}, true
}

// cleanupGeneratedResources deletes all resources generated by the converter.
// This is similar to cleanOrphanedResources but treats all owned resources as orphans
// since we want to delete everything when the Route is being deleted.
// Returns:
//   - bool: true if any resources were deleted and a requeue is needed
//   - error: any error that occurred during cleanup
func (r *HybridGatewayReconciler[t, tPtr]) cleanupGeneratedResources(
	ctx context.Context,
	logger logr.Logger,
	conv converter.APIConverter[t],
) (bool, error) {
	// On the deletion path we create a fresh converter but do not run Translate(),
	// so cleanOrphanedResources() sees no desired output objects. That makes all
	// owned generated resources orphan candidates, and we wait for their deletion
	// before releasing the root finalizer. Unlike steady-state cleanup, child
	// listings here are served live: releasing the finalizer removes the object,
	// so a child missed through a stale cache is never retried.
	return cleanOrphanedResources[t, tPtr](ctx, r.Client, logger, conv, orphanCleanupOptions{
		waitForDeletes: true,
		listLive:       true,
	})
}
