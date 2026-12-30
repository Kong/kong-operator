package gateway

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/go-logr/logr"
	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	hybridgatewayrefs "github.com/kong/kong-operator/v2/controller/hybridgateway/refs"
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
	recs = append(recs, r.listGatewaysForListenerSetCertificateRef(ctx,
		func(certRef gatewayv1.SecretObjectReference, setNamespace string) bool {
			if ref.DoesFieldReferenceCoreV1Secret(certRef, "CertificateRef") != nil {
				return false
			}
			ns := setNamespace
			if certRef.Namespace != nil && *certRef.Namespace != "" {
				ns = string(*certRef.Namespace)
			}
			return ns == nn.Namespace && string(certRef.Name) == nn.Name
		})...)
	return recs
}

// listGatewaysForListenerSetCertificateRef returns the parent Gateways of the
// ListenerSets with a listener certificateRef matching match.
func (r *Reconciler) listGatewaysForListenerSetCertificateRef(
	ctx context.Context,
	match func(certRef gatewayv1.SecretObjectReference, setNamespace string) bool,
) []reconcile.Request {
	if !r.listenerSetInstalled {
		return nil
	}
	var sets gatewayv1.ListenerSetList
	if err := r.List(ctx, &sets); err != nil {
		ctrllog.FromContext(ctx).Error(err, "failed to list ListenerSets in certificate watch")
		return nil
	}
	recs := make([]reconcile.Request, 0)
	seen := make(map[types.NamespacedName]struct{})
	for i := range sets.Items {
		set := &sets.Items[i]
		if !listenerSetHasCertificateRef(set, func(certRef gatewayv1.SecretObjectReference) bool {
			return match(certRef, set.Namespace)
		}) {
			continue
		}
		nn, ok := gatewayapipkg.ListenerSetParentNN(set)
		if !ok {
			continue
		}
		if len(r.WatchNamespaces) > 0 && !slices.Contains(r.WatchNamespaces, nn.Namespace) {
			continue
		}
		if _, ok := seen[nn]; ok {
			continue
		}
		seen[nn] = struct{}{}
		recs = append(recs, reconcile.Request{NamespacedName: nn})
	}
	return recs
}

func listenerSetHasCertificateRef(set *gatewayv1.ListenerSet, match func(gatewayv1.SecretObjectReference) bool) bool {
	for _, listener := range set.Spec.Listeners {
		if listener.TLS == nil {
			continue
		}
		if slices.ContainsFunc(listener.TLS.CertificateRefs, match) {
			return true
		}
	}
	return false
}

// listGatewaysForKongCertificate maps a KongCertificate to the Gateways and to the
// parent Gateways of the ListenerSets referencing it.
func (r *Reconciler) listGatewaysForKongCertificate(ctx context.Context, obj client.Object) []reconcile.Request {
	recs := hybridgatewaywatch.MapGatewayForKongCertificate(r.Client)(ctx, obj)
	cert, ok := obj.(*configurationv1alpha1.KongCertificate)
	if !ok {
		return recs
	}
	certKey := client.ObjectKeyFromObject(cert)
	return append(recs, r.listGatewaysForListenerSetCertificateRef(ctx,
		func(certRef gatewayv1.SecretObjectReference, setNamespace string) bool {
			if !hybridgatewayrefs.IsKongCertificateRef(certRef) {
				return false
			}
			ns := setNamespace
			if certRef.Namespace != nil && *certRef.Namespace != "" {
				ns = string(*certRef.Namespace)
			}
			return ns == certKey.Namespace && string(certRef.Name) == certKey.Name
		})...)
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
	return recs
}

// listGatewaysForKongReferenceGrant returns reconcile requests for Gateways that might be affected by
// a KongReferenceGrant allowing authentication or generated Listener certificate references.
func (r *Reconciler) listGatewaysForKongReferenceGrant(ctx context.Context, obj client.Object) []reconcile.Request {
	requests := hybridgatewaywatch.MapGatewayForKongReferenceGrant(r.Client)(ctx, obj)
	requests = append(requests, r.listGatewaysForListenerSetKongReferenceGrant(ctx, obj)...)
	return append(requests, r.listGatewaysForKonnectAPIAuthReferenceGrant(ctx, obj)...)
}

// listGatewaysForListenerSetKongReferenceGrant maps a KongReferenceGrant to the parent
// Gateways of the ListenerSets whose KongCertificate references it may grant.
func (r *Reconciler) listGatewaysForListenerSetKongReferenceGrant(ctx context.Context, obj client.Object) []reconcile.Request {
	if !r.listenerSetInstalled {
		return nil
	}
	grant, ok := obj.(*configurationv1alpha1.KongReferenceGrant)
	if !ok {
		return nil
	}
	fromNamespaces := make(map[string]struct{})
	for _, from := range grant.Spec.From {
		if string(from.Group) == configurationv1alpha1.GroupVersion.Group && from.Kind == "KongSNI" {
			fromNamespaces[string(from.Namespace)] = struct{}{}
		}
	}
	if len(fromNamespaces) == 0 {
		return nil
	}
	return r.listGatewaysForListenerSetCertificateRef(ctx,
		func(certRef gatewayv1.SecretObjectReference, setNamespace string) bool {
			if _, ok := fromNamespaces[setNamespace]; !ok {
				return false
			}
			return hybridgatewayrefs.IsKongCertificateRef(certRef) &&
				certRef.Namespace != nil && string(*certRef.Namespace) == grant.Namespace
		})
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

// listManagedGatewaysInNamespace is a watch predicate which returns the Gateways
// to reconcile for an event on the given namespace: the managed ones in it, and
// the parents outside it of its ListenerSets that allow sets from a selector,
// plus any parent whose read failed.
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

	gateways := &gatewayv1.GatewayList{}
	if err := r.List(ctx, gateways, &client.ListOptions{Namespace: ns.Name}); err != nil {
		logger.Error(err, "Failed to list gateways in watch", "namespace", ns.Name)
		return nil
	}
	recs := make([]reconcile.Request, 0, len(gateways.Items))
	for _, gateway := range gateways.Items {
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
	return r.appendSelectorGatewaysForNamespace(ctx, logger, ns.Name, recs)
}

// appendSelectorGatewaysForNamespace adds the Gateways outside ns whose status
// depends on the labels of ns: those taking ListenerSets from it through a
// label selector, and those with a listener whose allowedRoutes uses a selector.
func (r *Reconciler) appendSelectorGatewaysForNamespace(
	ctx context.Context, logger logr.Logger, ns string, recs []reconcile.Request,
) []reconcile.Request {
	seen := make(map[types.NamespacedName]struct{}, len(recs))
	for i := range recs {
		seen[recs[i].NamespacedName] = struct{}{}
	}
	recs = r.appendRouteNamespaceSelectorGateways(ctx, logger, recs, seen)
	if !r.listenerSetInstalled {
		return recs
	}
	sets := &gatewayv1.ListenerSetList{}
	if err := r.List(ctx, sets); err != nil {
		logger.Error(err, "Failed to list ListenerSets in watch")
		return recs
	}
	for i := range sets.Items {
		set := &sets.Items[i]
		if len(r.WatchNamespaces) > 0 && !slices.Contains(r.WatchNamespaces, set.Namespace) {
			continue
		}
		req, gw, ok := r.listenerSetParentRequest(ctx, set)
		if !ok {
			continue
		}
		affected := listenerSetSelectsRouteNamespaces(set) ||
			(gw == nil && set.Namespace == ns) ||
			(gw != nil && gw.Namespace != ns && set.Namespace == ns && r.gatewaySelectsListenerSetNamespaces(gw))
		if !affected {
			continue
		}
		if _, ok := seen[req.NamespacedName]; ok {
			continue
		}
		seen[req.NamespacedName] = struct{}{}
		recs = append(recs, req)
	}
	return recs
}

// appendRouteNamespaceSelectorGateways adds the Gateways with a listener whose
// allowedRoutes selects route namespaces by label.
func (r *Reconciler) appendRouteNamespaceSelectorGateways(
	ctx context.Context, logger logr.Logger, recs []reconcile.Request, seen map[types.NamespacedName]struct{},
) []reconcile.Request {
	var gateways gatewayv1.GatewayList
	if err := r.List(ctx, &gateways); err != nil {
		logger.Error(err, "Failed to list Gateways in watch")
		return recs
	}
	for i := range gateways.Items {
		gw := &gateways.Items[i]
		if len(r.WatchNamespaces) > 0 && !slices.Contains(r.WatchNamespaces, gw.Namespace) {
			continue
		}
		if !gatewayListenerSelectsRouteNamespaces(gw) || !r.gatewayHasMatchingGatewayClass(gw) {
			continue
		}
		key := client.ObjectKeyFromObject(gw)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		recs = append(recs, reconcile.Request{NamespacedName: key})
	}
	return recs
}

func listenerAllowedRoutesSelectsNamespaces(allowed *gatewayv1.AllowedRoutes) bool {
	return allowed != nil && allowed.Namespaces != nil && allowed.Namespaces.From != nil &&
		*allowed.Namespaces.From == gatewayv1.NamespacesFromSelector
}

func gatewayListenerSelectsRouteNamespaces(gw *gatewayv1.Gateway) bool {
	for i := range gw.Spec.Listeners {
		if listenerAllowedRoutesSelectsNamespaces(gw.Spec.Listeners[i].AllowedRoutes) {
			return true
		}
	}
	return false
}

func listenerSetSelectsRouteNamespaces(set *gatewayv1.ListenerSet) bool {
	for i := range set.Spec.Listeners {
		if listenerAllowedRoutesSelectsNamespaces(set.Spec.Listeners[i].AllowedRoutes) {
			return true
		}
	}
	return false
}

// gatewaySelectsListenerSetNamespaces reports whether the Gateway takes ListenerSets
// from the namespaces a label selects. WatchNamespaces is already enforced by the
// parent read, so only the Selector policy matters here.
func (r *Reconciler) gatewaySelectsListenerSetNamespaces(gw *gatewayv1.Gateway) bool {
	return gatewayapipkg.ListenerSetNamespacesFrom(gw) == gatewayv1.NamespacesFromSelector
}

// listenerSetParentRequest returns the Gateway to reconcile for a ListenerSet and
// that Gateway, or a nil Gateway when the read fails with another error than NotFound.
// The group and kind of the parentRef are not read on purpose: the Gateway decides
// whether the set attaches (listenerSetsTargetingGateway) and the empty-group rule is
// being reworked elsewhere, so a set that is not attached costs one empty reconcile.
func (r *Reconciler) listenerSetParentRequest(ctx context.Context, ls *gatewayv1.ListenerSet) (reconcile.Request, *gatewayv1.Gateway, bool) {
	namespace := ls.Namespace
	if ls.Spec.ParentRef.Namespace != nil {
		namespace = string(*ls.Spec.ParentRef.Namespace)
	}
	// Check the parent Gateway's namespace, not the set's: the cache returns a generic
	// error (not NotFound) for an unwatched namespace, which would requeue forever.
	if len(r.WatchNamespaces) > 0 && !slices.Contains(r.WatchNamespaces, namespace) {
		return reconcile.Request{}, nil, false
	}
	req := reconcile.Request{
		Namespace: namespace,
		Name:      string(ls.Spec.ParentRef.Name)}
	var gw gatewayv1.Gateway
	if err := r.Get(ctx, req.NamespacedName, &gw); err != nil {
		if apierrors.IsNotFound(err) {
			return reconcile.Request{}, nil, false
		}
		// The terminating update and the final delete both wake the Gateway: keep the
		// request on a read error, because a lost read would lose either trigger.
		return req, nil, true
	}
	return req, &gw, r.gatewayHasMatchingGatewayClass(&gw)
}

// listListenerSetsForGateway returns the ListenerSets whose parentRef names the
// Gateway, whatever the parentRef group, so a set with a wrong group also sees
// parent changes.
func (r *Reconciler) listListenerSetsForGateway(ctx context.Context, obj client.Object) []reconcile.Request {
	gw, ok := obj.(*gatewayv1.Gateway)
	if !ok {
		return nil
	}
	if len(r.WatchNamespaces) > 0 && !slices.Contains(r.WatchNamespaces, gw.Namespace) {
		return nil
	}
	var list gatewayv1.ListenerSetList
	if err := r.List(ctx, &list); err != nil {
		ctrllog.FromContext(ctx).Error(err, "could not list ListenerSets in map func")
		return nil
	}
	recs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		ls := &list.Items[i]
		if len(r.WatchNamespaces) > 0 && !slices.Contains(r.WatchNamespaces, ls.Namespace) {
			continue
		}
		namespace := ls.Namespace
		if ls.Spec.ParentRef.Namespace != nil {
			namespace = string(*ls.Spec.ParentRef.Namespace)
		}
		if namespace == gw.Namespace && string(ls.Spec.ParentRef.Name) == gw.Name {
			recs = append(recs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(ls)})
		}
	}
	return recs
}

// listListenerSetsForGatewayClass returns the ListenerSets whose parent Gateway
// uses the GatewayClass.
func (r *Reconciler) listListenerSetsForGatewayClass(ctx context.Context, obj client.Object) []reconcile.Request {
	gc, ok := obj.(*gatewayv1.GatewayClass)
	if !ok {
		return nil
	}
	var gateways gatewayv1.GatewayList
	if err := r.List(ctx, &gateways); err != nil {
		ctrllog.FromContext(ctx).Error(err, "could not list gateways in ListenerSet map func")
		return nil
	}
	recs := make([]reconcile.Request, 0)
	for i := range gateways.Items {
		gw := &gateways.Items[i]
		if string(gw.Spec.GatewayClassName) != gc.Name {
			continue
		}
		recs = append(recs, r.listListenerSetsForGateway(ctx, gw)...)
	}
	return recs
}

// listGatewaysForListenerSetReferenceGrant maps a ReferenceGrant whose from is a
// ListenerSet to the parent Gateways of the ListenerSets in the granting namespace.
func (r *Reconciler) listGatewaysForListenerSetReferenceGrant(ctx context.Context, obj client.Object) []reconcile.Request {
	if !r.listenerSetInstalled {
		return nil
	}
	grant, ok := k8sutils.AsReferenceGrant(obj)
	if !ok {
		return nil
	}
	var listenerSets gatewayv1.ListenerSetList
	if err := r.List(ctx, &listenerSets); err != nil {
		ctrllog.FromContext(ctx).Error(err, "failed to list ListenerSets in watch", "referencegrant", grant.Name)
		return nil
	}
	recs := make([]reconcile.Request, 0, len(listenerSets.Items))
	seen := make(map[types.NamespacedName]struct{}, len(listenerSets.Items))
	for i := range listenerSets.Items {
		ls := &listenerSets.Items[i]
		granted := lo.ContainsBy(grant.Spec.From, func(from gatewayv1.ReferenceGrantFrom) bool {
			return from.Group == gatewayv1.GroupName && from.Kind == "ListenerSet" && string(from.Namespace) == ls.Namespace
		})
		if !granted {
			continue
		}
		namespace := ls.Namespace
		if ls.Spec.ParentRef.Namespace != nil {
			namespace = string(*ls.Spec.ParentRef.Namespace)
		}
		nn := types.NamespacedName{Namespace: namespace, Name: string(ls.Spec.ParentRef.Name)}
		if _, ok := seen[nn]; ok {
			continue
		}
		seen[nn] = struct{}{}
		recs = append(recs, reconcile.Request{NamespacedName: nn})
	}
	return recs
}

// listGatewaysForListenerSetRoute maps a route whose parentRef targets a
// ListenerSet to the parent Gateway of that ListenerSet.
func (r *Reconciler) listGatewaysForListenerSetRoute(ctx context.Context, obj client.Object) []reconcile.Request {
	if !r.listenerSetInstalled {
		return nil
	}
	var (
		refs      []gatewayv1.ParentReference
		namespace string
	)
	switch route := obj.(type) {
	case *gwtypes.HTTPRoute:
		refs, namespace = route.Spec.ParentRefs, route.Namespace
	case *gwtypes.TLSRoute:
		refs, namespace = route.Spec.ParentRefs, route.Namespace
	case *gwtypes.GRPCRoute:
		refs, namespace = route.Spec.ParentRefs, route.Namespace
	case *gwtypes.UDPRoute:
		refs, namespace = route.Spec.ParentRefs, route.Namespace
	case *gwtypes.TCPRoute:
		refs, namespace = route.Spec.ParentRefs, route.Namespace
	default:
		return nil
	}
	recs := make([]reconcile.Request, 0, len(refs))
	seen := make(map[types.NamespacedName]struct{}, len(refs))
	for _, ref := range refs {
		kind, ok := gatewayapipkg.ParentRefKind(ref)
		if !ok || kind != gwtypes.KindListenerSet {
			continue
		}
		setNamespace := namespace
		if ref.Namespace != nil {
			setNamespace = string(*ref.Namespace)
		}
		var set gatewayv1.ListenerSet
		if err := r.Get(ctx, client.ObjectKey{Namespace: setNamespace, Name: string(ref.Name)}, &set); err != nil {
			continue
		}
		nn, ok := gatewayapipkg.ListenerSetParentNN(&set)
		if !ok {
			continue
		}
		if len(r.WatchNamespaces) > 0 && !slices.Contains(r.WatchNamespaces, nn.Namespace) {
			continue
		}
		if _, ok := seen[nn]; ok {
			continue
		}
		seen[nn] = struct{}{}
		recs = append(recs, reconcile.Request{NamespacedName: nn})
	}
	return recs
}

// listGatewaysForListenerSet returns the Gateway a ListenerSet is attached to. An
// update maps the old and the new object, so a parentRef move also reaches the Gateway
// the set left.
func (r *Reconciler) listGatewaysForListenerSet(ctx context.Context, obj client.Object) []reconcile.Request {
	ls, ok := obj.(*gatewayv1.ListenerSet)
	if !ok {
		return nil
	}
	req, _, ok := r.listenerSetParentRequest(ctx, ls)
	if !ok {
		return nil
	}
	return []reconcile.Request{req}
}

// listGatewaysAttachedByRoute is the generic method to list gateways attached to the given route with supported type.
func listGatewaysAttachedByRoute[T gwtypes.SupportedRoute, TPtr gwtypes.SupportedRoutePtr[T]](route TPtr) []reconcile.Request {
	recs := make([]reconcile.Request, 0, len(gwtypes.GetSpecParentRefs(*route)))
	seen := make(map[types.NamespacedName]struct{})
	for _, parentRef := range gwtypes.GetSpecParentRefs(*route) {
		if gatewayapipkg.ParentRefGroup(parentRef) != gatewayv1.GroupName {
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
