package manager

import (
	"context"
	"fmt"
	"reflect"

	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers/configuration"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers/crds"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers/gateway"
	ctrlref "github.com/kong/kong-operator/v2/ingress-controller/internal/controllers/reference"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/util/kubernetes/object/status"
	managercfg "github.com/kong/kong-operator/v2/ingress-controller/pkg/manager/config"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// -----------------------------------------------------------------------------
// Controller Manager - Controller Definition Interfaces
// -----------------------------------------------------------------------------

// Controller is a Kubernetes controller that can be plugged into Manager.
type Controller interface {
	SetupWithManager(ctrl.Manager) error
}

// ControllerDef is a specification of a Controller that can be conditionally registered with Manager.
type ControllerDef struct {
	Enabled    bool
	Controller Controller
}

// Name returns a human-readable name of the controller.
func (c *ControllerDef) Name() string {
	return reflect.TypeOf(c.Controller).String()
}

// MaybeSetupWithManager runs SetupWithManager on the controller if it is enabled.
func (c *ControllerDef) MaybeSetupWithManager(mgr ctrl.Manager) error {
	if !c.Enabled {
		return nil
	}

	return c.Controller.SetupWithManager(mgr)
}

// -----------------------------------------------------------------------------
// Controller Manager - Controller Setup Functions
// -----------------------------------------------------------------------------

func setupControllers(
	ctx context.Context,
	mgr manager.Manager,
	dataplaneClient controllers.DataPlane,
	referenceIndexers ctrlref.CacheIndexers,
	dataplaneAddressFinder *dataplane.AddressFinder,
	kubernetesStatusQueue *status.Queue,
	c managercfg.Config,
	featureGates managercfg.FeatureGates,
	kongAdminAPIEndpointsNotifier configuration.EndpointsNotifier,
	adminAPIsDiscoverer configuration.AdminAPIsDiscoverer,
) ([]ControllerDef, error) {
	// HTTPRoute presence is resolved once here: the KongUpstreamPolicy controller
	// watches HTTPRoutes to set ancestor status, and cannot pick that up later at
	// runtime.
	httpRouteExists, err := k8sutils.CRDExists(mgr.GetRESTMapper(), schema.GroupVersionResource{
		Group:    gatewayv1.GroupVersion.Group,
		Version:  gatewayv1.GroupVersion.Version,
		Resource: "httproutes",
	})
	if err != nil {
		return nil, fmt.Errorf("failed to check whether the HTTPRoute CRD is installed: %w", err)
	}

	// ListenerSet presence is resolved once here: the route controllers watch
	// ListenerSets only when the CRD is installed, and cannot pick it up later
	// at runtime.
	listenerSetExists, err := k8sutils.CRDExists(mgr.GetRESTMapper(), listenerSetGVR())
	if err != nil {
		return nil, fmt.Errorf("failed to check whether the ListenerSet CRD is installed: %w", err)
	}
	listenerSetEnabled := c.GatewayAPIListenerSetController && listenerSetExists

	// The ListenerSet watches query the route and ListenerSet indexes. A route
	// index exists only for the CRDs installed now: a route controller started
	// later, when its CRD appears, falls back to a full list.
	if err := gateway.SetupListenerSetRouteIndices(mgr, listenerSetEnabled, func(gvr schema.GroupVersionResource) (bool, error) {
		return k8sutils.CRDExists(mgr.GetRESTMapper(), gvr)
	}); err != nil {
		return nil, fmt.Errorf("failed to set up the ListenerSet route indexes: %w", err)
	}

	controllers := []ControllerDef{
		// ---------------------------------------------------------------------------
		// Kong Gateway Admin API Service discovery
		// ---------------------------------------------------------------------------
		{
			Enabled: c.KongAdminSvc.IsPresent(),
			Controller: &configuration.KongAdminAPIServiceReconciler{
				Client:              mgr.GetClient(),
				ServiceNN:           c.KongAdminSvc.OrEmpty(),
				Log:                 ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongAdminAPIService"),
				CacheSyncTimeout:    c.CacheSyncTimeout,
				EndpointsNotifier:   kongAdminAPIEndpointsNotifier,
				AdminAPIsDiscoverer: adminAPIsDiscoverer,
			},
		},
		// ---------------------------------------------------------------------------
		// Core API Controllers
		// ---------------------------------------------------------------------------
		{
			Enabled: c.IngressClassNetV1Enabled,
			Controller: &configuration.NetV1IngressClassReconciler{
				Client:           mgr.GetClient(),
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("IngressClass").WithName("netv1"),
				DataplaneClient:  dataplaneClient,
				Scheme:           mgr.GetScheme(),
				CacheSyncTimeout: c.CacheSyncTimeout,
			},
		},
		{
			Enabled: c.IngressNetV1Enabled,
			Controller: &configuration.NetV1IngressReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Ingress").WithName("netv1"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
				DataplaneAddressFinder:     dataplaneAddressFinder,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				ReferenceIndexers:          referenceIndexers,
			},
		},
		{
			Enabled: c.ServiceEnabled,
			Controller: &configuration.CoreV1ServiceReconciler{
				Client:            mgr.GetClient(),
				Log:               ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Service"),
				Scheme:            mgr.GetScheme(),
				DataplaneClient:   dataplaneClient,
				CacheSyncTimeout:  c.CacheSyncTimeout,
				ReferenceIndexers: referenceIndexers,
			},
		},
		{
			Enabled: c.ServiceEnabled,
			Controller: &configuration.DiscoveryV1EndpointSliceReconciler{
				Client:           mgr.GetClient(),
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("EndpointSlice"),
				Scheme:           mgr.GetScheme(),
				DataplaneClient:  dataplaneClient,
				CacheSyncTimeout: c.CacheSyncTimeout,
			},
		},
		{
			Enabled: true,
			Controller: &configuration.CoreV1SecretReconciler{
				Client:            mgr.GetClient(),
				Log:               ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Secrets"),
				Scheme:            mgr.GetScheme(),
				DataplaneClient:   dataplaneClient,
				CacheSyncTimeout:  c.CacheSyncTimeout,
				ReferenceIndexers: referenceIndexers,
			},
		},
		{
			Enabled: true,
			Controller: &configuration.CoreV1ConfigMapReconciler{
				Client:            mgr.GetClient(),
				Log:               ctrl.LoggerFrom(ctx).WithName("controllers").WithName("configmaps"),
				Scheme:            mgr.GetScheme(),
				DataplaneClient:   dataplaneClient,
				CacheSyncTimeout:  c.CacheSyncTimeout,
				ReferenceIndexers: referenceIndexers,
			},
		},
		{
			Enabled: c.GatewayAPIGatewayController && (c.GatewayAPITCPRouteController || c.GatewayAPIUDPRouteController),
			Controller: &configuration.CoreV1NamespaceReconciler{
				Client:           mgr.GetClient(),
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Namespace"),
				Scheme:           mgr.GetScheme(),
				DataplaneClient:  dataplaneClient,
				CacheSyncTimeout: c.CacheSyncTimeout,
			},
		},
		// ---------------------------------------------------------------------------
		// Kong API Controllers
		// ---------------------------------------------------------------------------

		{
			Enabled: c.IngressClassParametersEnabled,
			Controller: &configuration.KongV1Alpha1IngressClassParametersReconciler{
				Client:           mgr.GetClient(),
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("IngressClassParameters"),
				Scheme:           mgr.GetScheme(),
				DataplaneClient:  dataplaneClient,
				CacheSyncTimeout: c.CacheSyncTimeout,
			},
		},
		{
			Enabled: c.KongPluginEnabled,
			Controller: &configuration.KongV1KongPluginReconciler{
				Client:            mgr.GetClient(),
				Log:               ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongPlugin"),
				Scheme:            mgr.GetScheme(),
				DataplaneClient:   dataplaneClient,
				CacheSyncTimeout:  c.CacheSyncTimeout,
				ReferenceIndexers: referenceIndexers,
				// TODO https://github.com/Kong/kubernetes-ingress-controller/issues/4578
				// StatusQueue:       kubernetesStatusQueue,
			},
		},
		{
			Enabled: c.KongConsumerEnabled,
			Controller: &configuration.KongV1KongConsumerReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongConsumer"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				ReferenceIndexers:          referenceIndexers,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: c.KongConsumerEnabled,
			Controller: &configuration.KongV1Beta1KongConsumerGroupReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongConsumerGroup"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				ReferenceIndexers:          referenceIndexers,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: c.KongClusterPluginEnabled,
			Controller: &configuration.KongV1KongClusterPluginReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongClusterPlugin"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				ReferenceIndexers:          referenceIndexers,
				// TODO https://github.com/Kong/kubernetes-ingress-controller/issues/4578
				// StatusQueue:       kubernetesStatusQueue,
			},
		},
		// KongUpstreamPolicy controller.
		// When HTTPRoute exists, the controller is enabled to watch HTTPRoutes to set ancestor status of KongUpstreamPolicies.
		{
			Enabled: c.KongUpstreamPolicyEnabled,
			Controller: &configuration.KongUpstreamPolicyReconciler{
				WatchedNamespaces:          c.WatchedNamespaces(),
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongUpstreamPolicy"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				KongServiceFacadeEnabled:   featureGates.Enabled(managercfg.KongServiceFacadeFeature) && c.KongServiceFacadeEnabled,
				StatusQueue:                kubernetesStatusQueue,
				HTTPRouteEnabled:           httpRouteExists,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
			},
		},
		{
			Enabled: featureGates.Enabled(managercfg.KongServiceFacadeFeature) && c.KongServiceFacadeEnabled,
			Controller: &configuration.IncubatorV1Alpha1KongServiceFacadeReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongServiceFacade"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: c.KongVaultEnabled,
			Controller: &configuration.KongV1Alpha1KongVaultReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongVault"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: featureGates.Enabled(managercfg.KongCustomEntityFeature) && c.KongCustomEntityEnabled,
			Controller: &configuration.KongV1Alpha1KongCustomEntityReconciler{
				Client:           mgr.GetClient(),
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongCustomEntity"),
				DataplaneClient:  dataplaneClient,
				CacheSyncTimeout: c.CacheSyncTimeout,
				IngressClassName: c.IngressClassName,
				// KongCustomEntities do not accept entities without `kubernetes.io/ingress.class` annotation
				// even the controlled ingress class is the default to avoid putting resources not managed in,.
				DisableIngressClassLookups: true,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		// v1alpha1 Kong Gateway entity controllers (KIC standalone mode).
		{
			Enabled: featureGates.Enabled(managercfg.KongServiceV1Alpha1Feature),
			Controller: &configuration.KongV1Alpha1KongServiceReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongServiceV1Alpha1"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: featureGates.Enabled(managercfg.KongServiceV1Alpha1Feature),
			Controller: &configuration.KongV1Alpha1KongRouteReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongRouteV1Alpha1"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: featureGates.Enabled(managercfg.KongServiceV1Alpha1Feature),
			Controller: &configuration.KongV1Alpha1KongUpstreamReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongUpstreamV1Alpha1"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: featureGates.Enabled(managercfg.KongServiceV1Alpha1Feature),
			Controller: &configuration.KongV1Alpha1KongTargetReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongTargetV1Alpha1"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: featureGates.Enabled(managercfg.KongServiceV1Alpha1Feature),
			Controller: &configuration.KongV1Alpha1KongCertificateReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongCertificateV1Alpha1"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: featureGates.Enabled(managercfg.KongServiceV1Alpha1Feature),
			Controller: &configuration.KongV1Alpha1KongCACertificateReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongCACertificateV1Alpha1"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: featureGates.Enabled(managercfg.KongServiceV1Alpha1Feature),
			Controller: &configuration.KongV1Alpha1KongSNIReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongSNIV1Alpha1"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		{
			Enabled: featureGates.Enabled(managercfg.KongServiceV1Alpha1Feature),
			Controller: &configuration.KongV1Alpha1KongPluginBindingReconciler{
				Client:                     mgr.GetClient(),
				Log:                        ctrl.LoggerFrom(ctx).WithName("controllers").WithName("KongPluginBindingV1Alpha1"),
				Scheme:                     mgr.GetScheme(),
				DataplaneClient:            dataplaneClient,
				CacheSyncTimeout:           c.CacheSyncTimeout,
				IngressClassName:           c.IngressClassName,
				DisableIngressClassLookups: !c.IngressClassNetV1Enabled,
				StatusQueue:                kubernetesStatusQueue,
			},
		},
		// ---------------------------------------------------------------------------
		// Gateway API Controllers
		// ---------------------------------------------------------------------------
		{
			Enabled: c.GatewayAPIGatewayController,
			Controller: &crds.DynamicCRDController{
				Manager:          mgr,
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Dynamic/Gateway"),
				CacheSyncTimeout: c.CacheSyncTimeout,
				RequiredCRDs:     append(baseGatewayCRDs(), referenceGrantGVR(c)),
				Controller: &gateway.GatewayReconciler{
					Client:                mgr.GetClient(),
					Log:                   ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Gateway"),
					Scheme:                mgr.GetScheme(),
					DataplaneClient:       dataplaneClient,
					PublishServiceRef:     c.PublishService.OrEmpty(),
					PublishServiceUDPRef:  c.PublishServiceUDP,
					AddressOverrides:      c.PublishStatusAddress,
					AddressOverridesUDP:   c.PublishStatusAddressUDP,
					CacheSyncTimeout:      c.CacheSyncTimeout,
					ReferenceIndexers:     referenceIndexers,
					GatewayNN:             controllers.NewOptionalNamespacedName(c.GatewayToReconcile),
					ReferenceGrantVersion: c.ReferenceGrantVersion,
				},
			},
		},
		{
			Enabled: listenerSetEnabled && c.GatewayAPIGatewayController,
			Controller: &crds.DynamicCRDController{
				Manager:          mgr,
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Dynamic/ListenerSet"),
				CacheSyncTimeout: c.CacheSyncTimeout,
				RequiredCRDs:     append(baseGatewayCRDs(), listenerSetGVR()),
				Controller: &gateway.ListenerSetReconciler{
					Client:            mgr.GetClient(),
					Log:               ctrl.LoggerFrom(ctx).WithName("controllers").WithName("ListenerSet"),
					WatchedNamespaces: c.WatchedNamespaces(),
					Scheme:            mgr.GetScheme(),
					DataplaneClient:   dataplaneClient,
					CacheSyncTimeout:  c.CacheSyncTimeout,
					ReferenceIndexers: referenceIndexers,
					GatewayNN:         controllers.NewOptionalNamespacedName(c.GatewayToReconcile),
				},
			},
		},
		{
			Enabled: c.GatewayAPIHTTPRouteController,
			Controller: &crds.DynamicCRDController{
				Manager:          mgr,
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Dynamic/HTTPRoute"),
				CacheSyncTimeout: c.CacheSyncTimeout,
				RequiredCRDs: append(baseGatewayCRDs(),
					schema.GroupVersionResource{
						Group:    gatewayv1.GroupVersion.Group,
						Version:  gatewayv1.GroupVersion.Version,
						Resource: "httproutes",
					},
					referenceGrantGVR(c),
				),
				Controller: &gateway.HTTPRouteReconciler{
					Client:                mgr.GetClient(),
					Log:                   ctrl.LoggerFrom(ctx).WithName("controllers").WithName("HTTPRoute"),
					WatchedNamespaces:     c.WatchedNamespaces(),
					Scheme:                mgr.GetScheme(),
					DataplaneClient:       dataplaneClient,
					CacheSyncTimeout:      c.CacheSyncTimeout,
					StatusQueue:           kubernetesStatusQueue,
					GatewayNN:             controllers.NewOptionalNamespacedName(c.GatewayToReconcile),
					ReferenceGrantVersion: c.ReferenceGrantVersion,
					ListenerSetEnabled:    listenerSetEnabled,
				},
			},
		},
		{
			Enabled: c.GatewayAPIReferenceGrantController,
			Controller: &crds.DynamicCRDController{
				Manager:          mgr,
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Dynamic/ReferenceGrant"),
				CacheSyncTimeout: c.CacheSyncTimeout,
				RequiredCRDs:     append(baseGatewayCRDs(), referenceGrantGVR(c)),
				Controller: &gateway.ReferenceGrantReconciler{
					Client:                mgr.GetClient(),
					Log:                   ctrl.LoggerFrom(ctx).WithName("controllers").WithName("ReferenceGrant"),
					Scheme:                mgr.GetScheme(),
					DataplaneClient:       dataplaneClient,
					CacheSyncTimeout:      c.CacheSyncTimeout,
					ReferenceGrantVersion: c.ReferenceGrantVersion,
				},
			},
		},
		{
			Enabled: c.GatewayAPITLSRouteController,
			Controller: &crds.DynamicCRDController{
				Manager:          mgr,
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Dynamic/TLSRoute"),
				CacheSyncTimeout: c.CacheSyncTimeout,
				RequiredCRDs: append(baseGatewayCRDs(),
					schema.GroupVersionResource{
						Group:    gatewayv1.GroupVersion.Group,
						Version:  gatewayv1.GroupVersion.Version,
						Resource: "tlsroutes",
					},
					referenceGrantGVR(c),
				),
				Controller: &gateway.TLSRouteReconciler{
					Client:                mgr.GetClient(),
					Log:                   ctrl.LoggerFrom(ctx).WithName("controllers").WithName("TLSRoute"),
					WatchedNamespaces:     c.WatchedNamespaces(),
					Scheme:                mgr.GetScheme(),
					DataplaneClient:       dataplaneClient,
					CacheSyncTimeout:      c.CacheSyncTimeout,
					StatusQueue:           kubernetesStatusQueue,
					GatewayNN:             controllers.NewOptionalNamespacedName(c.GatewayToReconcile),
					ReferenceGrantVersion: c.ReferenceGrantVersion,
					ListenerSetEnabled:    listenerSetEnabled,
				},
			},
		},
		{
			Enabled: c.GatewayAPIGRPCRouteController,
			Controller: &crds.DynamicCRDController{
				Manager:          mgr,
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Dynamic/GRPCRoute"),
				CacheSyncTimeout: c.CacheSyncTimeout,
				RequiredCRDs: append(baseGatewayCRDs(), schema.GroupVersionResource{
					Group:    gatewayv1.GroupVersion.Group,
					Version:  gatewayv1.GroupVersion.Version,
					Resource: "grpcroutes",
				}),
				Controller: &gateway.GRPCRouteReconciler{
					Client:             mgr.GetClient(),
					Log:                ctrl.LoggerFrom(ctx).WithName("controllers").WithName("GRPCRoute"),
					WatchedNamespaces:  c.WatchedNamespaces(),
					Scheme:             mgr.GetScheme(),
					DataplaneClient:    dataplaneClient,
					CacheSyncTimeout:   c.CacheSyncTimeout,
					StatusQueue:        kubernetesStatusQueue,
					GatewayNN:          controllers.NewOptionalNamespacedName(c.GatewayToReconcile),
					ListenerSetEnabled: listenerSetEnabled,
				},
			},
		},
		{
			Enabled: c.GatewayAPIUDPRouteController,
			Controller: &crds.DynamicCRDController{
				Manager:          mgr,
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Dynamic/UDPRoute"),
				CacheSyncTimeout: c.CacheSyncTimeout,
				RequiredCRDs: append(baseGatewayCRDs(),
					schema.GroupVersionResource{
						Group:    gatewayv1.GroupVersion.Group,
						Version:  gatewayv1.GroupVersion.Version,
						Resource: "udproutes",
					},
					referenceGrantGVR(c),
				),
				Controller: &gateway.UDPRouteReconciler{
					Client:                mgr.GetClient(),
					Log:                   ctrl.LoggerFrom(ctx).WithName("controllers").WithName("UDPRoute"),
					WatchedNamespaces:     c.WatchedNamespaces(),
					Scheme:                mgr.GetScheme(),
					DataplaneClient:       dataplaneClient,
					CacheSyncTimeout:      c.CacheSyncTimeout,
					StatusQueue:           kubernetesStatusQueue,
					GatewayNN:             controllers.NewOptionalNamespacedName(c.GatewayToReconcile),
					ReferenceGrantVersion: c.ReferenceGrantVersion,
					ListenerSetEnabled:    listenerSetEnabled,
				},
			},
		},
		{
			Enabled: c.GatewayAPITCPRouteController,
			Controller: &crds.DynamicCRDController{
				Manager:          mgr,
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Dynamic/TCPRoute"),
				CacheSyncTimeout: c.CacheSyncTimeout,
				RequiredCRDs: append(baseGatewayCRDs(),
					schema.GroupVersionResource{
						Group:    gatewayv1.GroupVersion.Group,
						Version:  gatewayv1.GroupVersion.Version,
						Resource: "tcproutes",
					},
					referenceGrantGVR(c),
				),
				Controller: &gateway.TCPRouteReconciler{
					Client:                mgr.GetClient(),
					Log:                   ctrl.LoggerFrom(ctx).WithName("controllers").WithName("TCPRoute"),
					WatchedNamespaces:     c.WatchedNamespaces(),
					Scheme:                mgr.GetScheme(),
					DataplaneClient:       dataplaneClient,
					CacheSyncTimeout:      c.CacheSyncTimeout,
					StatusQueue:           kubernetesStatusQueue,
					GatewayNN:             controllers.NewOptionalNamespacedName(c.GatewayToReconcile),
					ReferenceGrantVersion: c.ReferenceGrantVersion,
					ListenerSetEnabled:    listenerSetEnabled,
				},
			},
		},
		{
			Enabled: c.GatewayAPIBackendTLSRouteController &&
				c.GatewayAPIGatewayController &&
				c.GatewayAPIHTTPRouteController,
			Controller: &crds.DynamicCRDController{
				Manager:          mgr,
				Log:              ctrl.LoggerFrom(ctx).WithName("controllers").WithName("Dynamic/BackendTLSPolicy"),
				CacheSyncTimeout: c.CacheSyncTimeout,
				RequiredCRDs: append(
					baseGatewayCRDs(),
					schema.GroupVersionResource{
						Group:    gatewayv1.GroupVersion.Group,
						Version:  gatewayv1.GroupVersion.Version,
						Resource: "httproutes",
					},
					schema.GroupVersionResource{
						Group:    gatewayv1.GroupVersion.Group,
						Version:  gatewayv1.GroupVersion.Version,
						Resource: "backendtlspolicies",
					}),
				Controller: &gateway.BackendTLSPolicyReconciler{
					Client:            mgr.GetClient(),
					Log:               ctrl.LoggerFrom(ctx).WithName("controllers").WithName("BackendTLSPolicy"),
					DataplaneClient:   dataplaneClient,
					ReferenceIndexers: referenceIndexers,
					CacheSyncTimeout:  c.CacheSyncTimeout,
					GatewayNN:         controllers.NewOptionalNamespacedName(c.GatewayToReconcile),
				},
			},
		},
	}

	return controllers, nil
}

// referenceGrantGVR returns the ReferenceGrant resource at whichever API version the
// cluster serves, as resolved once at operator startup.
//
// Every reconciler that evaluates cross-namespace references must list this in its
// RequiredCRDs. The ReferenceGrant CRD is a hard requirement of those reconcilers:
// started without it, their ReferenceGrant informer never syncs and every
// cross-namespace reference is denied with no indication of why. Declaring the
// dependency instead keeps the reconciler parked on the DynamicCRDController's CRD
// watch, which logs that it is waiting and starts it as soon as the CRD appears.
func referenceGrantGVR(c managercfg.Config) schema.GroupVersionResource {
	gv := c.ReferenceGrantVersion
	if gv.Empty() {
		gv = schema.GroupVersion(gatewayv1.GroupVersion)
	}
	return gv.WithResource("referencegrants")
}

// listenerSetGVR returns the Gateway API ListenerSet resource.
func listenerSetGVR() schema.GroupVersionResource {
	return schema.GroupVersionResource{
		Group:    gatewayv1.GroupVersion.Group,
		Version:  gatewayv1.GroupVersion.Version,
		Resource: "listenersets",
	}
}

// baseGatewayCRDs returns a slice of base CRDs required for running all the Gateway API controllers.
func baseGatewayCRDs() []schema.GroupVersionResource {
	return []schema.GroupVersionResource{
		{
			Group:    gatewayv1.GroupVersion.Group,
			Version:  gatewayv1.GroupVersion.Version,
			Resource: "gateways",
		},
		{
			Group:    gatewayv1.GroupVersion.Group,
			Version:  gatewayv1.GroupVersion.Version,
			Resource: "gatewayclasses",
		},
	}
}
