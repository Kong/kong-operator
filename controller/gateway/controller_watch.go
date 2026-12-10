package gateway

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	hybridgatewaywatch "github.com/kong/kong-operator/v2/controller/hybridgateway/watch"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/controller/pkg/secrets/ref"
	operatorerrors "github.com/kong/kong-operator/v2/internal/errors"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/internal/utils/gatewayclass"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	"github.com/kong/kong-operator/v2/pkg/vars"
)

// -----------------------------------------------------------------------------
// GatewayReconciler - Watch Predicates
// -----------------------------------------------------------------------------

func (r *Reconciler) gatewayHasMatchingGatewayClass(obj client.Object) bool {
	gateway, ok := obj.(*gwtypes.Gateway)
	if !ok {
		ctrllog.FromContext(context.Background()).Error(
			operatorerrors.ErrUnexpectedObject,
			"failed to run predicate function",
			"expected", "Gateway", "found", reflect.TypeOf(obj),
		)
		return false
	}

	_, err := gatewayclass.Get(context.Background(), r.Client, string(gateway.Spec.GatewayClassName))
	if err != nil {
		// filtering here is just an optimization, the reconciler will check the
		// class as well. If we fail here it's most likely because of some failure
		// of the Kubernetes API and it's technically better to enqueue the object
		// than to drop it for eventual consistency during cluster outages.
		_, isUnsupported := errors.AsType[operatorerrors.UnsupportedGatewayClassError](err)
		_, isNotAccepted := errors.AsType[operatorerrors.NotAcceptedGatewayClassError](err)
		return !isUnsupported && !isNotAccepted
	}

	return true
}

func (r *Reconciler) gatewayConfigurationMatchesController(obj client.Object) bool {
	ctx := context.Background()

	gatewayClassList := new(gatewayv1.GatewayClassList)
	if err := r.List(ctx, gatewayClassList); err != nil {
		ctrllog.FromContext(ctx).Error(
			operatorerrors.ErrUnexpectedObject,
			"failed to run predicate function",
			"expected", "GatewayClass", "found", reflect.TypeOf(obj),
		)
		// filtering here is just an optimization, the reconciler will check the
		// class as well. If we fail here it's most likely because of some failure
		// of the Kubernetes API and it's technically better to enqueue the object
		// than to drop it for eventual consistency during cluster outages.
		return true
	}

	for _, gatewayClass := range gatewayClassList.Items {
		if string(gatewayClass.Spec.ControllerName) == vars.ControllerName() {
			return true
		}
	}

	return false
}

// -----------------------------------------------------------------------------
// GatewayReconciler - Watch Map Funcs
// -----------------------------------------------------------------------------

func (r *Reconciler) listGatewaysForGatewayClass(ctx context.Context, obj client.Object) (recs []reconcile.Request) {
	gatewayClass, ok := obj.(*gatewayv1.GatewayClass)
	if !ok {
		ctrllog.FromContext(ctx).Error(
			operatorerrors.ErrUnexpectedObject,
			"failed to run map funcs",
			"expected", "GatewayClass", "found", reflect.TypeOf(obj),
		)
		return
	}

	gateways := new(gatewayv1.GatewayList)
	if err := r.List(ctx, gateways); err != nil {
		ctrllog.FromContext(ctx).Error(err, "could not list gateways in map func")
		return
	}

	for _, gateway := range gateways.Items {
		if gateway.Spec.GatewayClassName == gatewayv1.ObjectName(gatewayClass.Name) {
			recs = append(recs, reconcile.Request{
				Namespace: gateway.Namespace,
				Name:      gateway.Name,
			})
		}
	}

	return
}

// listGatewayReconcileRequestsForSecret returns reconcile requests for Gateways
// that reference the given Secret via listeners.tls.certificateRefs.
// It uses a field index to efficiently find matching Gateways.
func (r *Reconciler) listGatewayReconcileRequestsForSecret(ctx context.Context, s *corev1.Secret) []reconcile.Request {
	var gwList gwtypes.GatewayList
	nn := client.ObjectKeyFromObject(s)
	if err := r.List(ctx, &gwList, client.MatchingFields{index.TLSCertificateSecretsOnGatewayIndex: nn.String()}); err != nil {
		ctrllog.FromContext(ctx).Error(err, "failed to list indexed gateways for Secret watch", "secret", nn)
		return nil
	}
	recs := make([]reconcile.Request, 0, len(gwList.Items))
	for i := range gwList.Items {
		gw := gwList.Items[i]
		// Only enqueue Gateways managed by this controller.
		if !r.gatewayHasMatchingGatewayClass(&gw) {
			continue
		}
		recs = append(recs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&gw)})
	}
	return recs
}

// listGatewaysForKonnectExtension is a watch predicate which finds all Gateways
// that use a GatewayConfiguration that references a specific KonnectExtension.
func (r *Reconciler) listGatewaysForKonnectExtension(ctx context.Context, ext *konnectv1alpha2.KonnectExtension) []reconcile.Request {
	gatewayConfigurationsRequests := index.ListObjectsReferencingKonnectExtension(r.Client, &operatorv2beta1.GatewayConfigurationList{})(ctx, ext)
	gatewayConfigurations := lo.Map(gatewayConfigurationsRequests, func(req reconcile.Request, _ int) operatorv2beta1.GatewayConfiguration {
		return operatorv2beta1.GatewayConfiguration{
			Namespace: req.Namespace,
			Name:      req.Name,
		}
	})
	affectedGateways := make([]reconcile.Request, 0)
	for _, gwConf := range gatewayConfigurations {
		affectedGateways = append(affectedGateways, r.listGatewaysForGatewayConfig(ctx, &gwConf)...)
	}
	return affectedGateways
}

// listGatewaysForGatewayConfig is a watch predicate which finds all Gateways
// that use a specific GatewayConfiguration.
func (r *Reconciler) listGatewaysForGatewayConfig(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	gatewayConfig, ok := obj.(*operatorv2beta1.GatewayConfiguration)
	if !ok {
		logger.Error(
			operatorerrors.ErrUnexpectedObject,
			"failed to run map funcs",
			"expected", "GatewayConfiguration", "found", reflect.TypeOf(obj),
		)
		return nil
	}

	gatewayClassList := new(gatewayv1.GatewayClassList)
	if err := r.List(ctx, gatewayClassList); err != nil {
		ctrllog.FromContext(ctx).Error(
			fmt.Errorf("unexpected error occurred while listing GatewayClass resources"),
			"failed to run map funcs",
			"error", err.Error(),
		)
		return nil
	}

	matchingGatewayClasses := make(map[string]struct{})
	for _, gatewayClass := range gatewayClassList.Items {
		if gatewayClass.Spec.ParametersRef != nil &&
			string(gatewayClass.Spec.ParametersRef.Group) == operatorv1beta1.SchemeGroupVersion.Group &&
			string(gatewayClass.Spec.ParametersRef.Kind) == "GatewayConfiguration" &&
			gatewayClass.Spec.ParametersRef.Name == gatewayConfig.Name &&
			string(lo.FromPtrOr(gatewayClass.Spec.ParametersRef.Namespace, "")) == gatewayConfig.Namespace {
			matchingGatewayClasses[gatewayClass.Name] = struct{}{}
		}
	}

	gatewayList := new(gatewayv1.GatewayList)
	if err := r.List(ctx, gatewayList); err != nil {
		ctrllog.FromContext(ctx).Error(
			fmt.Errorf("unexpected error occurred while listing Gateway resources"),
			"failed to run map funcs",
			"error", err.Error(),
		)
		return nil
	}

	var recs []reconcile.Request
	for _, gateway := range gatewayList.Items {
		if _, ok := matchingGatewayClasses[string(gateway.Spec.GatewayClassName)]; ok {
			recs = append(recs, reconcile.Request{
				Namespace: gateway.Namespace,
				Name:      gateway.Name,
			})
		}
	}
	return recs
}

// listReferenceGrantsForGateway is a watch predicate which finds all Gateways mentioned in a From clause for a
// ReferenceGrant.
func (r *Reconciler) listReferenceGrantsForGateway(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	grant, ok := k8sutils.AsReferenceGrant(obj)
	if !ok {
		logger.Error(
			fmt.Errorf("unexpected object type"),
			"Referencegrant watch predicate received unexpected object type",
			"expected", "*gwtypes.ReferenceGrant", "found", reflect.TypeOf(obj),
		)
		return nil
	}
	gateways := &gatewayv1.GatewayList{}
	if err := r.List(ctx, gateways); err != nil {
		logger.Error(err, "Failed to list gateways in watch", "referencegrant", grant.Name)
		return nil
	}
	var recs []reconcile.Request
	for _, gateway := range gateways.Items {
		if ref.IsReferenceGrantForObj(grant, &gateway) {
			recs = append(recs, reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(&gateway),
			})
		}
	}
	// A ListenerSet's certificateRef is permitted by a grant whose from is the set's
	// namespace, so wake the parent Gateways of the sets the grant names.
	if r.listenerSetInstalled {
		seen := make(map[types.NamespacedName]struct{}, len(recs))
		for _, req := range recs {
			seen[req.NamespacedName] = struct{}{}
		}
		for _, from := range grant.Spec.From {
			if string(from.Group) != gatewayv1.GroupName || string(from.Kind) != "ListenerSet" {
				continue
			}
			sets := &gatewayv1.ListenerSetList{}
			if err := r.List(ctx, sets, client.InNamespace(string(from.Namespace))); err != nil {
				logger.Error(err, "Failed to list ListenerSets in watch", "referencegrant", grant.Name)
				continue
			}
			for i := range sets.Items {
				req, ok := r.listenerSetParentRequest(ctx, &sets.Items[i])
				if !ok {
					continue
				}
				if _, ok := seen[req.NamespacedName]; ok {
					continue
				}
				seen[req.NamespacedName] = struct{}{}
				recs = append(recs, req)
			}
		}
	}
	return recs
}

// listGatewaysForKongReferenceGrant returns reconcile requests for Gateways that might be affected by
// a KongReferenceGrant allowing authentication or generated Listener certificate references.
func (r *Reconciler) listGatewaysForKongReferenceGrant(ctx context.Context, obj client.Object) []reconcile.Request {
	requests := hybridgatewaywatch.MapGatewayForKongReferenceGrant(r.Client)(ctx, obj)
	return append(requests, r.listGatewaysForKonnectAPIAuthReferenceGrant(ctx, obj)...)
}

func (r *Reconciler) listGatewaysForKonnectAPIAuthReferenceGrant(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	grant, ok := obj.(*configurationv1alpha1.KongReferenceGrant)
	if !ok {
		logger.Error(
			fmt.Errorf("unexpected object type"),
			"KongReferenceGrant watch predicate received unexpected object type",
			"expected", "*configurationv1alpha1.KongReferenceGrant", "found", reflect.TypeOf(obj),
		)
		return nil
	}

	var fromNamespaces []string
	for _, from := range grant.Spec.From {
		if string(from.Group) == operatorv2beta1.SchemeGroupVersion.Group &&
			string(from.Kind) == "GatewayConfiguration" {
			fromNamespaces = append(fromNamespaces, string(from.Namespace))
		}
	}
	if len(fromNamespaces) == 0 {
		return nil
	}

	var (
		allowAnyAuth bool
		authNames    = map[string]struct{}{}
	)
	for _, to := range grant.Spec.To {
		if string(to.Group) != konnectv1alpha1.GroupVersion.Group ||
			string(to.Kind) != "KonnectAPIAuthConfiguration" {
			continue
		}
		if to.Name == nil {
			allowAnyAuth = true
			break
		}
		authNames[string(*to.Name)] = struct{}{}
	}
	if !allowAnyAuth && len(authNames) == 0 {
		return nil
	}

	recs := make([]reconcile.Request, 0)
	seen := map[types.NamespacedName]struct{}{}
	for _, ns := range fromNamespaces {
		var gatewayConfigList operatorv2beta1.GatewayConfigurationList
		if err := r.List(ctx, &gatewayConfigList, client.InNamespace(ns)); err != nil {
			logger.Error(err, "failed to list GatewayConfigurations for KongReferenceGrant", "namespace", ns)
			continue
		}
		for i := range gatewayConfigList.Items {
			gatewayConfig := &gatewayConfigList.Items[i]
			if gatewayConfig.Spec.Konnect == nil || gatewayConfig.Spec.Konnect.APIAuthConfigurationRef == nil {
				continue
			}
			authRef := gatewayConfig.Spec.Konnect.APIAuthConfigurationRef
			authNamespace := gatewayConfig.Namespace
			if ns := lo.FromPtrOr(authRef.Namespace, ""); ns != "" {
				authNamespace = ns
			}
			if authNamespace != grant.Namespace {
				continue
			}
			if !allowAnyAuth {
				if _, ok := authNames[authRef.Name]; !ok {
					continue
				}
			}

			for _, req := range r.listGatewaysForGatewayConfig(ctx, gatewayConfig) {
				if _, ok := seen[req.NamespacedName]; ok {
					continue
				}
				seen[req.NamespacedName] = struct{}{}
				recs = append(recs, req)
			}
		}
	}

	return recs
}

// listManagedGatewaysInNamespace is a watch predicate which finds all Gateways
// in provided namespace.
func (r *Reconciler) listManagedGatewaysInNamespace(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	ns, ok := obj.(*corev1.Namespace)
	if !ok {
		logger.Error(
			fmt.Errorf("unexpected object type"),
			"Namespace watch predicate received unexpected object type",
			"expected", "*corev1.Namespace", "found", reflect.TypeOf(obj),
		)
		return nil
	}
	if len(r.WatchNamespaces) > 0 && !slices.Contains(r.WatchNamespaces, ns.Name) {
		log.Trace(logger, "namespace is not configured to be watched by controller, skipping", "namespace", ns.Name)
		return nil
	}

	// A Selector Gateway may sit in another namespace than the labelled one: with the
	// ListenerSet CRD served every Gateway is listed so the label change can reach it.
	var listOpts []client.ListOption
	if !r.listenerSetInstalled {
		listOpts = []client.ListOption{&client.ListOptions{Namespace: ns.Name}}
	}
	gateways := &gatewayv1.GatewayList{}
	if err := r.List(ctx, gateways, listOpts...); err != nil {
		logger.Error(err, "Failed to list gateways in watch", "namespace", ns.Name)
		return nil
	}
	recs := make([]reconcile.Request, 0, len(gateways.Items))
	for _, gateway := range gateways.Items {
		if gateway.Namespace != ns.Name && !r.gatewaySelectsListenerSetNamespaces(&gateway) {
			continue
		}
		objKey := client.ObjectKey{Name: string(gateway.Spec.GatewayClassName)}

		if _, err := gatewayclass.Get(ctx, r.Client, string(gateway.Spec.GatewayClassName)); err != nil {
			_, isUnsupported := errors.AsType[operatorerrors.UnsupportedGatewayClassError](err)
			_, isNotAccepted := errors.AsType[operatorerrors.NotAcceptedGatewayClassError](err)
			switch {
			case isUnsupported:
				log.Debug(logger, "gateway class not supported, ignoring")
			case isNotAccepted:
				log.Debug(logger, "gateway class not accepted, ignoring")
			default:
				log.Error(logger, err, "failed to get Gateway's GatewayClass",
					"gatewayClass", objKey.Name,
					"gateway", gateway.Name,
					"namespace", gateway.Namespace,
				)
			}
			continue
		}
		recs = append(recs, reconcile.Request{
			Namespace: gateway.Namespace,
			Name:      gateway.Name,
		})
	}
	return recs
}

// gatewaySelectsListenerSetNamespaces reports whether the Gateway takes ListenerSets from
// the namespaces a label selects and the operator watches the Gateway's namespace.
func (r *Reconciler) gatewaySelectsListenerSetNamespaces(gw *gatewayv1.Gateway) bool {
	if !r.listenerSetInstalled || gatewayapipkg.ListenerSetNamespacesFrom(gw) != gatewayv1.NamespacesFromSelector {
		return false
	}
	return len(r.WatchNamespaces) == 0 || slices.Contains(r.WatchNamespaces, gw.Namespace)
}

// listenerSetParentRequest returns the Gateway to reconcile for a ListenerSet.
// The group and kind of the parentRef are not read on purpose: the Gateway decides
// whether the set attaches (listAttachedListenerSets) and the empty-group rule is
// being reworked elsewhere, so a set that is not attached costs one empty reconcile.
func (r *Reconciler) listenerSetParentRequest(ctx context.Context, ls *gatewayv1.ListenerSet) (reconcile.Request, bool) {
	namespace := ls.Namespace
	if ls.Spec.ParentRef.Namespace != nil {
		namespace = string(*ls.Spec.ParentRef.Namespace)
	}
	if len(r.WatchNamespaces) > 0 && !slices.Contains(r.WatchNamespaces, namespace) {
		return reconcile.Request{}, false
	}
	req := reconcile.Request{
		Namespace: namespace,
		Name:      string(ls.Spec.ParentRef.Name)}
	var gw gatewayv1.Gateway
	if err := r.Get(ctx, req.NamespacedName, &gw); err != nil {
		if apierrors.IsNotFound(err) {
			return reconcile.Request{}, false
		}
		// The final delete is the only trigger of a detach: never drop the event.
		return req, true
	}
	return req, r.gatewayHasMatchingGatewayClass(&gw)
}

// listenerSetEventHandler reconciles the Gateways a ListenerSet changes concern.
// An update reconciles both parents, so a parentRef move also reaches the Gateway
// the set left.
func (r *Reconciler) listenerSetEventHandler() handler.EventHandler {
	enqueue := func(ctx context.Context, obj client.Object, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
		ls, ok := obj.(*gatewayv1.ListenerSet)
		if !ok {
			return
		}
		if req, ok := r.listenerSetParentRequest(ctx, ls); ok {
			q.Add(req)
		}
	}
	return handler.Funcs{
		CreateFunc: func(ctx context.Context, e event.CreateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			enqueue(ctx, e.Object, q)
		},
		UpdateFunc: func(ctx context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			enqueue(ctx, e.ObjectOld, q)
			enqueue(ctx, e.ObjectNew, q)
		},
		DeleteFunc: func(ctx context.Context, e event.DeleteEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			enqueue(ctx, e.Object, q)
		},
		GenericFunc: func(ctx context.Context, e event.GenericEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			enqueue(ctx, e.Object, q)
		},
	}
}

// listGatewaysAttachedByRoute is the generic method to list gateways attached to the given route with supported type.
func listGatewaysAttachedByRoute[T gwtypes.SupportedRoute, TPtr gwtypes.SupportedRoutePtr[T]](route TPtr) []reconcile.Request {
	recs := make([]reconcile.Request, 0, len(gwtypes.GetSpecParentRefs(*route)))
	seen := make(map[types.NamespacedName]struct{})
	for _, parentRef := range gwtypes.GetSpecParentRefs(*route) {
		if parentRef.Group != nil && string(*parentRef.Group) != gatewayv1.GroupName {
			continue
		}
		if parentRef.Kind != nil && string(*parentRef.Kind) != "Gateway" {
			continue
		}

		parentRefNamespace := route.GetNamespace()
		if parentRef.Namespace != nil {
			parentRefNamespace = string(*parentRef.Namespace)
		}

		nn := types.NamespacedName{
			Namespace: parentRefNamespace,
			Name:      string(parentRef.Name),
		}
		if _, ok := seen[nn]; ok {
			continue
		}
		seen[nn] = struct{}{}
		recs = append(recs, reconcile.Request{NamespacedName: nn})
	}
	return recs
}

// listGatewaysAttachedByHTTPRoute is a watch predicate which finds all Gateways mentioned
// in HTTPRoutes' Parents field.
func (r *Reconciler) listGatewaysAttachedByHTTPRoute(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	httpRoute, ok := obj.(*gatewayv1.HTTPRoute)
	if !ok {
		logger.Error(
			fmt.Errorf("unexpected object type"),
			"HTTPRoute watch predicate received unexpected object type",
			"expected", "*gatewayapi.HTTPRoute", "found", reflect.TypeOf(obj),
		)
		return nil
	}
	return listGatewaysAttachedByRoute(httpRoute)
}

func (r *Reconciler) listGatewaysAttachedByTLSRoute(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	tlsRoute, ok := obj.(*gatewayv1.TLSRoute)
	if !ok {
		logger.Error(
			fmt.Errorf("unexpected object type"),
			"TLSRoute watch predicate received unexpected object type",
			"expected", "*gatewayapi.TLSRoute", "found", reflect.TypeOf(obj),
		)
		return nil
	}
	return listGatewaysAttachedByRoute(tlsRoute)
}

func (r *Reconciler) listGatewaysAttachedByGRPCRoute(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	grpcRoute, ok := obj.(*gatewayv1.GRPCRoute)
	if !ok {
		logger.Error(
			fmt.Errorf("unexpected object type"),
			"GRPCRoute watch predicate received unexpected object type",
			"expected", "*gatewayapi.GRPCRoute", "found", reflect.TypeOf(obj),
		)
		return nil
	}
	return listGatewaysAttachedByRoute(grpcRoute)
}

// listGatewaysAttachedByUDPRoute is a watch predicate which finds all Gateways mentioned
// in UDPRoutes' Parents field.
func (r *Reconciler) listGatewaysAttachedByUDPRoute(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	udpRoute, ok := obj.(*gwtypes.UDPRoute)
	if !ok {
		logger.Error(
			fmt.Errorf("unexpected object type"),
			"UDPRoute watch predicate received unexpected object type",
			"expected", "*gatewayapi.UDPRoute", "found", reflect.TypeOf(obj),
		)
		return nil
	}
	return listGatewaysAttachedByRoute(udpRoute)
}

// listGatewaysAttachedByTCPRoute is a watch predicate which finds all Gateways mentioned
// in TCPRoutes' ParentRefs.
func (r *Reconciler) listGatewaysAttachedByTCPRoute(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	tcpRoute, ok := obj.(*gatewayv1.TCPRoute)
	if !ok {
		logger.Error(
			fmt.Errorf("unexpected object type"),
			"TCPRoute watch predicate received unexpected object type",
			"expected", "*gatewayapi.TCPRoute", "found", reflect.TypeOf(obj),
		)
		return nil
	}

	return listGatewaysAttachedByRoute(tcpRoute)
}

// -----------------------------------------------------------------------------
// GatewayReconciler - Config Defaults
// -----------------------------------------------------------------------------

func (r *Reconciler) setDataPlaneGatewayConfigDefaults(gatewayConfig *GatewayConfiguration) {
	if gatewayConfig.Spec.DataPlaneOptions == nil {
		gatewayConfig.Spec.DataPlaneOptions = new(GatewayConfigDataPlaneOptions)
	}
}
