package manager

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayv1beta1 "sigs.k8s.io/gateway-api/apis/v1beta1"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	aigatewayv1alpha1 "github.com/kong/kong-operator/v2/api/aigateway/v1alpha1"
	configurationv1 "github.com/kong/kong-operator/v2/api/configuration/v1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	configurationv1beta1 "github.com/kong/kong-operator/v2/api/configuration/v1beta1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	mcpv1alpha1 "github.com/kong/kong-operator/v2/api/mcp/v1alpha1"
	aigwdataplane "github.com/kong/kong-operator/v2/controller/aigateway/dataplane"
	aigwonprem "github.com/kong/kong-operator/v2/controller/aigateway/onprem"
	"github.com/kong/kong-operator/v2/controller/controlplane"
	"github.com/kong/kong-operator/v2/controller/cpextensions"
	"github.com/kong/kong-operator/v2/controller/cpextensions/metricsscraper"
	"github.com/kong/kong-operator/v2/controller/crdschema"
	"github.com/kong/kong-operator/v2/controller/dataplane"
	egdataplane "github.com/kong/kong-operator/v2/controller/eventgateway/dataplane"
	egonprem "github.com/kong/kong-operator/v2/controller/eventgateway/onprem"
	"github.com/kong/kong-operator/v2/controller/gateway"
	"github.com/kong/kong-operator/v2/controller/gatewayclass"
	"github.com/kong/kong-operator/v2/controller/gwadmin"
	hybridgateway "github.com/kong/kong-operator/v2/controller/hybridgateway"
	"github.com/kong/kong-operator/v2/controller/hybridgateway/converter"
	"github.com/kong/kong-operator/v2/controller/kongplugininstallation"
	"github.com/kong/kong-operator/v2/controller/konnect"
	"github.com/kong/kong-operator/v2/controller/konnect/constraints"
	"github.com/kong/kong-operator/v2/controller/konnect/ops"
	sdkops "github.com/kong/kong-operator/v2/controller/konnect/ops/sdk"
	"github.com/kong/kong-operator/v2/controller/mcpserver"
	shareddataplane "github.com/kong/kong-operator/v2/controller/pkg/dataplane"
	controllerpkgssa "github.com/kong/kong-operator/v2/controller/pkg/ssa"
	secretcert "github.com/kong/kong-operator/v2/controller/secret_cert"
	"github.com/kong/kong-operator/v2/controller/specialized"
	kiccontrollers "github.com/kong/kong-operator/v2/ingress-controller/pkg/controllers"
	"github.com/kong/kong-operator/v2/ingress-controller/pkg/manager/multiinstance"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminsync"
	"github.com/kong/kong-operator/v2/internal/metrics"
	"github.com/kong/kong-operator/v2/internal/platform"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/internal/utils/gwadminref"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/pkg/consts"
	multiinstanceai "github.com/kong/kong-operator/v2/pkg/multiinstance/aigateway"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// -----------------------------------------------------------------------------
// Controller Manager - Controller Definition Interfaces
// -----------------------------------------------------------------------------

// Controller is a Kubernetes controller that can be plugged into Manager.
type Controller interface {
	SetupWithManager(context.Context, ctrl.Manager) error
}

// AutoHandler decides whether the specific controller shall be enabled (true) or disabled (false).
type AutoHandler func(client.Client) (bool, error)

// ControllerDef is a specification of a Controller that can be conditionally registered with Manager.
type ControllerDef struct {
	Enabled    bool
	Controller Controller
}

// Name returns a human-readable name of the controller.
func (c *ControllerDef) Name() string {
	return reflect.TypeOf(c.Controller).String()
}

// MaybeSetupWithManager runs SetupWithManager on the controller if it is enabled
// and its AutoHandler (if any) indicates that it can load.
func (c *ControllerDef) MaybeSetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	if !c.Enabled {
		return nil
	}

	return c.Controller.SetupWithManager(ctx, mgr)
}

// onPremEventGatewayKindAvailable tells whether the KegDataPlane controller
// enables its OnPremEventGateway control plane kind: when it is enabled and
// the cluster serves the resources of the kind.
func onPremEventGatewayKindAvailable(mgr manager.Manager, cfg Config) (bool, error) {
	if !cfg.KEGDataPlaneControllerEnabled {
		return false, nil
	}
	return egdataplane.OnPremAvailable(func(gvr schema.GroupVersionResource) (bool, error) {
		return k8sutils.CRDExists(mgr.GetRESTMapper(), gvr)
	})
}

// SetupCacheIndexes sets up all the cache indexes required by the controllers.
func SetupCacheIndexes(ctx context.Context, mgr manager.Manager, cfg Config) error {
	var indexOptions []index.Option

	crdChecker := func(gvr schema.GroupVersionResource) (bool, error) {
		return k8sutils.CRDExists(mgr.GetClient().RESTMapper(), gvr)
	}

	tlsRouteGVR := schema.GroupVersionResource{
		Group:    gatewayv1.GroupVersion.Group,
		Version:  gatewayv1.GroupVersion.Version,
		Resource: "tlsroutes",
	}
	tcpRouteGVR := schema.GroupVersionResource{
		Group:    gatewayv1.GroupVersion.Group,
		Version:  gatewayv1.GroupVersion.Version,
		Resource: "tcproutes",
	}
	udpRouteGVR := schema.GroupVersionResource{
		Group:    gatewayv1.GroupVersion.Group,
		Version:  gatewayv1.GroupVersion.Version,
		Resource: "udproutes",
	}
	grpcRouteGVR := schema.GroupVersionResource{
		Group:    gatewayv1.GroupVersion.Group,
		Version:  gatewayv1.GroupVersion.Version,
		Resource: "grpcroutes",
	}

	if cfg.ControlPlaneControllerEnabled || cfg.GatewayControllerEnabled {
		indexOptions = slices.Concat(indexOptions,
			index.OptionsForControlPlane(cfg.KonnectControllersEnabled),
		)
	}

	// The DataPlane indexes are used by the DataPlane controllers, whatever enables them.
	if cfg.ControlPlaneControllerEnabled || cfg.GatewayControllerEnabled ||
		cfg.DataPlaneControllerEnabled || cfg.DataPlaneBlueGreenControllerEnabled {
		indexOptions = slices.Concat(indexOptions,
			index.OptionsForDataPlane(index.DataPlaneFlags{
				KongPluginInstallationControllerEnabled: cfg.KongPluginInstallationControllerEnabled,
				KonnectControllersEnabled:               cfg.KonnectControllersEnabled,
				GatewayAPIGatewayControllerEnabled:      cfg.GatewayControllerEnabled,
			}),
		)
	}

	// The hybrid gateway controllers need the same indexes but are gated on the Konnect flag.
	if cfg.GatewayControllerEnabled || cfg.KonnectControllersEnabled {
		indexOptions = slices.Concat(indexOptions,
			index.OptionsForGatewayClass(),
			index.OptionsForGateway(),
			index.OptionsForHTTPRoute(),
		)
		hasTLSRoute, err := crdChecker(tlsRouteGVR)
		if err != nil {
			return fmt.Errorf("failed to check existence of CRD %s: %w", tlsRouteGVR.String(), err)
		}
		if hasTLSRoute {
			indexOptions = slices.Concat(indexOptions, index.OptionsForTLSRoute())
		}
		hasTCPRoute, err := crdChecker(tcpRouteGVR)
		if err != nil {
			return fmt.Errorf("failed to check existence of CRD %s: %w", tcpRouteGVR.String(), err)
		}
		if hasTCPRoute {
			indexOptions = slices.Concat(indexOptions, index.OptionsForTCPRoute())
		}
		hasUDPRoute, err := crdChecker(udpRouteGVR)
		if err != nil {
			return fmt.Errorf("failed to check existence of CRD %s: %w", udpRouteGVR.String(), err)
		}
		if hasUDPRoute {
			indexOptions = slices.Concat(indexOptions, index.OptionsForUDPRoute())
		}
		hasGRPCRoute, err := crdChecker(grpcRouteGVR)
		if err != nil {
			return fmt.Errorf("failed to check existence of CRD %s: %w", grpcRouteGVR.String(), err)
		}
		if hasGRPCRoute {
			indexOptions = slices.Concat(indexOptions, index.OptionsForGRPCRoute())
		}
	}

	if cfg.KonnectControllersEnabled {
		cl := mgr.GetClient()
		indexOptions = slices.Concat(indexOptions,
			index.OptionsForGatewayConfiguration(),
			index.OptionsForKongPluginBinding(),
			index.OptionsForCredentialsBasicAuth(),
			index.OptionsForCredentialsACL(),
			index.OptionsForCredentialsJWT(),
			index.OptionsForCredentialsAPIKey(),
			index.OptionsForCredentialsHMAC(),
			index.OptionsForKongConsumer(cl),
			index.OptionsForKongConsumerGroup(cl),
			index.OptionsForKongService(cl),
			index.OptionsForBackendService(),
			index.OptionsForKongRoute(cl),
			index.OptionsForKongUpstream(cl),
			index.OptionsForKongTarget(),
			index.OptionsForKongSNI(),
			index.OptionsForKongKey(cl),
			index.OptionsForKongKeySet(cl),
			index.OptionsForKongDataPlaneCertificate(cl),
			index.OptionsForKongVault(cl),
			index.OptionsForKongCertificate(cl),
			index.OptionsForKongCACertificate(cl),
			index.OptionsForKonnectGatewayControlPlane(),
			index.OptionsForKonnectAPIAuthConfiguration(),
			index.OptionsForKonnectCloudGatewayNetwork(),
			index.OptionsForKonnectExtension(),
			index.OptionsForKonnectCloudGatewayDataPlaneGroupConfiguration(cl),
			index.OptionsForKonnectConfigStoreSync(),
			index.OptionsForEventGatewayListenerKonnectIDs(),
		)

		indexOptions = append(indexOptions, generatedIndexOptionsForKonnectEntities(cl)...)
	}

	// The OnPremEventGateway controller looks the entities of a gateway up by
	// the same indexes as the Konnect controllers: they are registered once.
	if cfg.OnPremEventGatewayControllerEnabled && !cfg.KonnectControllersEnabled {
		indexOptions = slices.Concat(indexOptions, egonprem.IndexOptions())
	}
	// The OnPremEventGateway and KegDataPlane controllers both look the
	// gateways of a GWAdmin up. The KegDataPlane controller only does when
	// its OnPremEventGateway control plane kind is enabled, i.e. when the
	// cluster serves its resources.
	if cfg.OnPremEventGatewayControllerEnabled || (cfg.KEGDataPlaneControllerEnabled && cfg.OnPremEventGatewayKindAvailable) {
		indexOptions = slices.Concat(indexOptions, gwadminref.IndexOptions())
	}

	if cfg.KEGDataPlaneControllerEnabled {
		indexOptions = slices.Concat(indexOptions,
			index.OptionsForKegDataPlane(),
		)
	}

	if cfg.AIGatewayDataPlaneControllerEnabled {
		indexOptions = slices.Concat(indexOptions,
			index.OptionsForAIGatewayDataPlane(),
		)
	}

	if cfg.GWAdminControllerEnabled {
		indexOptions = slices.Concat(indexOptions,
			gwadmin.IndexOptions(),
		)
	}

	if cfg.FeatureGates.Enabled(FeatureGateMCPServer) {
		cl := mgr.GetClient()
		indexOptions = slices.Concat(indexOptions,
			index.OptionsForMCPServer(cl),
			index.OptionsForMCPServerDataPlane(),
		)
	}

	// The crdschema controller (which rebuilds the shared SSA TypeConverter)
	// is enabled under the same condition as the shared TypeConverterProvider
	// itself; see modules/manager/run.go.
	if IsSSAProviderNeeded(cfg) {
		indexOptions = slices.Concat(indexOptions,
			index.OptionsForCRDSchema(),
		)
	}

	for _, e := range indexOptions {
		ctrllog.FromContext(ctx).Info("Setting up index", "index", e.String())
		if err := mgr.GetCache().IndexField(ctx, e.Object, e.Field, e.ExtractValueFn); err != nil {
			return fmt.Errorf("failed to set up index %q: %w", e, err)
		}
	}
	return nil
}

type requiredCRDCheck struct {
	condition bool
	// gvrs must all exist (AND semantics).
	gvrs []schema.GroupVersionResource
	// anyOfGVRs: for each inner slice, at least one GVR must exist (OR semantics),
	// e.g. to accept either the v1 or v1beta1 version of a resource.
	anyOfGVRs [][]schema.GroupVersionResource
}

// referenceGrantAnyOfGVRs accepts either the v1 (GA since gateway-api v1.5.0)
// or v1beta1 version of the ReferenceGrant CRD - older clusters may only
// serve v1beta1.
var referenceGrantAnyOfGVRs = []schema.GroupVersionResource{
	{
		Group:    gatewayv1.GroupVersion.Group,
		Version:  gatewayv1.GroupVersion.Version,
		Resource: "referencegrants",
	},
	{
		Group:    gatewayv1beta1.GroupVersion.Group,
		Version:  gatewayv1beta1.GroupVersion.Version,
		Resource: "referencegrants",
	},
}

// requiredCRDChecks prevents controller-runtime spamming in logs about failing
// to get informer from cache.
// This way we only ever check the CRD once and issue clear log entry about
// particular CRD missing.
// Also this makes it possible to specify more complex boolean conditions
// whether to check for particular CRD or not, and also makes it possible to
// specify several CRDs to be checked for existence, which are required
// for specific controller to work.
func requiredCRDChecks(c *Config) []requiredCRDCheck {
	return []requiredCRDCheck{
		{
			condition: c.GatewayControllerEnabled || c.DataPlaneBlueGreenControllerEnabled || c.DataPlaneControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				operatorv1beta1.DataPlaneGVR(),
				operatorv1alpha1.KongPluginInstallationGVR(),
			},
		},
		{
			condition: c.GatewayControllerEnabled || c.ControlPlaneControllerEnabled || c.ControlPlaneExtensionsControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				gwtypes.ControlPlaneGVR(),
			},
		},
		{
			condition: c.ControlPlaneControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				{
					Group:    operatorv1alpha1.SchemeGroupVersion.Group,
					Version:  operatorv1alpha1.SchemeGroupVersion.Version,
					Resource: "watchnamespacegrants",
				},
			},
		},
		{
			condition: c.GatewayControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				{
					Group:    gatewayv1.GroupVersion.Group,
					Version:  gatewayv1.GroupVersion.Version,
					Resource: "gatewayclasses",
				},
				{
					Group:    gatewayv1.GroupVersion.Group,
					Version:  gatewayv1.GroupVersion.Version,
					Resource: "gateways",
				},
				{
					Group:    gatewayv1beta1.GroupVersion.Group,
					Version:  gatewayv1beta1.GroupVersion.Version,
					Resource: "httproutes",
				},
				gwtypes.GatewayConfigurationGVR(),
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongreferencegrants",
				},
			},
			anyOfGVRs: [][]schema.GroupVersionResource{referenceGrantAnyOfGVRs},
		},
		{
			condition: c.AIGatewayControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				operatorv1alpha1.AIGatewayGVR(),
			},
			anyOfGVRs: [][]schema.GroupVersionResource{referenceGrantAnyOfGVRs},
		},
		{
			condition: c.FeatureGates.Enabled(FeatureGateMCPServer),
			gvrs: []schema.GroupVersionResource{
				{
					Group:    konnectv1alpha1.SchemeGroupVersion.Group,
					Version:  konnectv1alpha1.SchemeGroupVersion.Version,
					Resource: "mcpservers",
				},
				{
					Group:    mcpv1alpha1.SchemeGroupVersion.Group,
					Version:  mcpv1alpha1.SchemeGroupVersion.Version,
					Resource: "mcpserverdataplanes",
				},
			},
		},
		{
			condition: c.KongPluginInstallationControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				operatorv1alpha1.KongPluginInstallationGVR(),
			},
			anyOfGVRs: [][]schema.GroupVersionResource{referenceGrantAnyOfGVRs},
		},
		{
			condition: c.ControlPlaneExtensionsControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				operatorv1beta1.DataPlaneGVR(),
				{
					Group:    operatorv1alpha1.SchemeGroupVersion.Group,
					Version:  operatorv1alpha1.SchemeGroupVersion.Version,
					Resource: "dataplanemetricsextensions",
				},
				{
					Group:    configurationv1.SchemeGroupVersion.Group,
					Version:  configurationv1.SchemeGroupVersion.Version,
					Resource: "kongplugins",
				},
			},
		},
		{
			condition: c.KEGDataPlaneControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				{
					Group:    eventgatewayv1alpha1.SchemeGroupVersion.Group,
					Version:  eventgatewayv1alpha1.SchemeGroupVersion.Version,
					Resource: "kegdataplanes",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "eventgatewaydataplanecertificates",
				},
				{
					Group:    konnectv1alpha1.SchemeGroupVersion.Group,
					Version:  konnectv1alpha1.SchemeGroupVersion.Version,
					Resource: "konnecteventgateways",
				},
				// The resources of the on-prem control planes a KegDataPlane can
				// reference (egdataplane.OnPremGroupVersionResources) are
				// optional: without them, the controller disables that kind.
			},
		},
		{
			// The OnPremEventGateway controller watches the gateways, the
			// GWAdmins serving them, the grants allowing a gateway to use one
			// in another namespace, and every Event Gateway entity that can
			// belong to a gateway.
			condition: c.OnPremEventGatewayControllerEnabled,
			gvrs: slices.Concat(
				gwadminref.GroupVersionResources(),
				egonprem.EntityGroupVersionResources(),
			),
		},
		{
			condition: c.GWAdminControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				operatorv1alpha1.GWAdminGVR(),
				// The grants allowing data planes in other namespaces.
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongreferencegrants",
				},
			},
		},
		{
			condition: c.AIGatewayDataPlaneControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				{
					Group:    aigatewayv1alpha1.SchemeGroupVersion.Group,
					Version:  aigatewayv1alpha1.SchemeGroupVersion.Version,
					Resource: "aigatewaydataplanes",
				},
				{
					Group:    aiconfigurationv1alpha1.SchemeGroupVersion.Group,
					Version:  aiconfigurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "aigatewaydataplanecertificates",
				},
				{
					Group:    konnectv1alpha1.SchemeGroupVersion.Group,
					Version:  konnectv1alpha1.SchemeGroupVersion.Version,
					Resource: "konnectaigateways",
				},
			},
		},
		{
			condition: c.OnPremAIGatewayControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				{
					Group:    aigatewayv1alpha1.SchemeGroupVersion.Group,
					Version:  aigatewayv1alpha1.SchemeGroupVersion.Version,
					Resource: "onpremaigateways",
				},
				{
					// Watched by the OnPremAIGateway controller to validate and watch
					// spec.watchNamespaces grants.
					Group:    operatorv1alpha1.SchemeGroupVersion.Group,
					Version:  operatorv1alpha1.SchemeGroupVersion.Version,
					Resource: "watchnamespacegrants",
				},
				{
					// Watched by the configuration-entity controllers that each instance's
					// own manager registers; without it they would crash-loop per instance.
					Group:    aiconfigurationv1alpha1.SchemeGroupVersion.Group,
					Version:  aiconfigurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "aigatewaymodels",
				},
				{
					// Listed by the instance's translator to check the cross-namespace
					// references to the gateway, and watched by its grant reconciler.
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongreferencegrants",
				},
			},
		},
		{
			// The AIGateway controllers watch KongLicense (the license is
			// propagated to AIGatewayDataPlane Deployments as the
			// KONG_LICENSE_DATA env var). The KongLicense controller itself is
			// additionally protected by the DynamicCRDController wrapper, but
			// the AIGatewayDataPlane controller's watch is not.
			condition: c.OnPremAIGatewayControllerEnabled || c.AIGatewayDataPlaneControllerEnabled,
			gvrs: []schema.GroupVersionResource{
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "konglicenses",
				},
			},
		},
		{
			condition: c.KonnectControllersEnabled,
			gvrs: []schema.GroupVersionResource{
				gwtypes.GatewayConfigurationGVR(),
				{
					Group:    konnectv1alpha2.SchemeGroupVersion.Group,
					Version:  konnectv1alpha2.SchemeGroupVersion.Version,
					Resource: "konnectextensions",
				},
				{
					Group:    konnectv1alpha2.SchemeGroupVersion.Group,
					Version:  konnectv1alpha2.SchemeGroupVersion.Version,
					Resource: "konnectgatewaycontrolplanes",
				},
				{
					Group:    konnectv1alpha1.SchemeGroupVersion.Group,
					Version:  konnectv1alpha1.SchemeGroupVersion.Version,
					Resource: "konnectapiauthconfigurations",
				},
				{
					Group:    konnectv1alpha1.SchemeGroupVersion.Group,
					Version:  konnectv1alpha1.SchemeGroupVersion.Version,
					Resource: "konnectcloudgatewaynetworks",
				},
				{
					Group:    konnectv1alpha1.SchemeGroupVersion.Group,
					Version:  konnectv1alpha1.SchemeGroupVersion.Version,
					Resource: "konnectcloudgatewaydataplanegroupconfigurations",
				},
				{
					Group:    konnectv1alpha1.SchemeGroupVersion.Group,
					Version:  konnectv1alpha1.SchemeGroupVersion.Version,
					Resource: "konnectcloudgatewaytransitgateways",
				},
				{
					Group:    konnectv1alpha1.GroupVersion.Group,
					Version:  konnectv1alpha1.GroupVersion.Version,
					Resource: "konnecteventgateways",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongreferencegrants",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongcacertificates",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongcertificates",
				},
				{
					Group:    configurationv1beta1.SchemeGroupVersion.Group,
					Version:  configurationv1beta1.SchemeGroupVersion.Version,
					Resource: "kongconsumergroups",
				},
				{
					Group:    configurationv1.SchemeGroupVersion.Group,
					Version:  configurationv1.SchemeGroupVersion.Version,
					Resource: "kongconsumers",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongcredentialacls",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongcredentialapikeys",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongcredentialbasicauths",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongcredentialhmacs",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongcredentialjwts",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongdataplaneclientcertificates",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongkeys",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongkeysets",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongpluginbindings",
				},
				{
					Group:    configurationv1.SchemeGroupVersion.Group,
					Version:  configurationv1.SchemeGroupVersion.Version,
					Resource: "kongplugins",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongroutes",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongservices",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongsnis",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongtargets",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongupstreams",
				},
				{
					Group:    configurationv1alpha1.SchemeGroupVersion.Group,
					Version:  configurationv1alpha1.SchemeGroupVersion.Version,
					Resource: "kongvaults",
				},
			},
			anyOfGVRs: [][]schema.GroupVersionResource{referenceGrantAnyOfGVRs},
		},
	}
}

// crdExistenceChecker reports whether a resource is served by the apiserver. It
// is a parameter of ensureRequiredCRDs so that tests can substitute a fixed set
// of installed CRDs for real discovery.
type crdExistenceChecker func(schema.GroupVersionResource) (bool, error)

func ensureRequiredCRDs(c *Config, checker crdExistenceChecker) error {
	for _, check := range requiredCRDChecks(c) {
		if !check.condition {
			continue
		}

		for _, gvr := range check.gvrs {
			if ok, err := checker(gvr); err != nil {
				return err
			} else if !ok {
				return fmt.Errorf("missing a required CRD: %v", gvr)
			}
		}

		for _, gvrGroup := range check.anyOfGVRs {
			found := false
			for _, gvr := range gvrGroup {
				ok, err := checker(gvr)
				if err != nil {
					return err
				}
				if ok {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("missing a required CRD: one of %v", gvrGroup)
			}
		}
	}

	return nil
}

// SetupControllers returns a list of ControllerDefs based on config.
func SetupControllers(mgr manager.Manager, c *Config, cpsMgr *multiinstance.Manager, ssaProvider *controllerpkgssa.TypeConverterProvider) ([]ControllerDef, error) {
	// metricRecorder is the recorder used to record custom metrics in the controller manager's metrics server.
	metricRecorder := metrics.NewGlobalCtrlRuntimeMetricsRecorder()

	crdExists := func(gvr schema.GroupVersionResource) (bool, error) {
		return k8sutils.CRDExists(mgr.GetClient().RESTMapper(), gvr)
	}
	if err := ensureRequiredCRDs(c, crdExists); err != nil {
		return nil, err
	}

	// Resolve which ReferenceGrant API version (v1 or v1beta1) the cluster serves
	// once, here, and inject it into every reconciler that evaluates cross-namespace
	// references. Resolving it per reconciler would repeat the same lookup, and
	// resolving it per reconcile would hit the RESTMapper - and, for a version the
	// cluster does not serve, live discovery - on every call.
	//
	// The CRD being absent is not fatal here: the operator may run with every
	// controller that needs ReferenceGrants disabled. Controllers that do need it
	// are already guarded by the referenceGrantAnyOfGVRs checks in
	// ensureRequiredCRDs above, which report a clearer error naming the missing
	// CRD. Default to v1 (the GA version) so the value is always one the
	// constructors accept.
	referenceGrantVersion, err := k8sutils.DetectReferenceGrantVersion(mgr.GetClient().RESTMapper())
	if err != nil {
		if !errors.Is(err, k8sutils.ErrReferenceGrantCRDNotFound) {
			return nil, err
		}
		referenceGrantVersion = schema.GroupVersion(gatewayv1.GroupVersion)
	}

	// Detect once, here, the platform the operator runs on and hand the
	// resulting Labeler to the controllers, which annotate the workloads they
	// manage based on it. Detection failures disable the labeling instead of
	// blocking startup, and Detect bounds itself to keep the delay of
	// controller registration, and with it of the health server startup,
	// within the liveness probe budget.
	platformLabeler := platform.Labeler{}
	if clientset, err := kubernetes.NewForConfig(mgr.GetConfig()); err != nil {
		mgr.GetLogger().Error(err, "failed to create clientset for platform detection, labeling disabled")
	} else {
		platformLabeler = platform.Detect(context.Background(), clientset, mgr.GetLogger())
	}

	const (
		// NOTE: This will be parametrized.
		metricsScrapeInterval = 10 * time.Second
	)
	scrapersMgr := metricsscraper.NewManager(
		mgr.GetLogger(),
		metricsScrapeInterval,
		c.CertTTL,
		c.CertExpirationMargin,
		mgr.GetClient(),
		k8stypes.NamespacedName{
			Name:      c.ClusterCASecretName,
			Namespace: c.ClusterCASecretNamespace,
		},
	)
	if err := mgr.Add(scrapersMgr); err != nil {
		return nil, fmt.Errorf("failed to add scrapers manager to controller-runtime manager: %w", err)
	}
	podLabels, err := k8sutils.GetSelfPodLabels()
	if err != nil {
		if k8sutils.RunningOnKubernetes() {
			return nil, fmt.Errorf("failed to get pod labels: %w", err)
		}
		podLabels = map[string]string{}
	}

	// aiGatewayInstancesMgr runs the in-process on-prem AI Gateway control plane instances, one per
	// OnPremAIGateway resource. Each instance runs its own controller-runtime manager hosting the
	// configuration-entity controllers (AIGatewayModel, ...) and its own ChangeNotifier.
	// NOTE: no diagnostics exposer is configured yet. When the AI Gateway control plane grows a config
	// dump, add one mirroring diagnostics.NewControlPlaneDiagnosticsExposer (see run.go, where it's passed
	// to the ControlPlane's multi-instance manager) and pass it here via instances.WithDiagnosticsExposer.
	// TODO: https://github.com/Kong/kong-operator/issues/5630
	var aiGatewayInstancesMgr *multiinstanceai.Manager
	if c.OnPremAIGatewayControllerEnabled {
		aiGatewayInstancesMgr = multiinstanceai.NewManager(mgr.GetLogger())
		if err := mgr.Add(aiGatewayInstancesMgr); err != nil {
			return nil, fmt.Errorf("failed to add AI Gateway instances manager to controller-runtime manager: %w", err)
		}
	}

	// aigwLicenseGetter provides the effective Kong license to the AIGateway
	// controllers. It picks the newest enabled KongLicense straight from the
	// manager's shared informer cache, so a reconcile triggered by a
	// KongLicense add/update/delete can never observe a stale license: the
	// cache is updated before watch events are dispatched, unlike the
	// KongLicense reconciler's own cache (updated in a separate workqueue).
	// The KongLicense reconciler is still set up below for its KongLicense
	// status reporting.
	var aigwLicenseGetter shareddataplane.LicenseGetter
	if c.OnPremAIGatewayControllerEnabled || c.AIGatewayDataPlaneControllerEnabled {
		aigwLicenseGetter = shareddataplane.NewKongLicenseCacheGetter(mgr.GetClient())
		if err := kiccontrollers.SetupKongLicense(
			context.Background(),
			mgr,
			c.CacheSyncTimeout,
			mgr.GetLogger().WithName("controllers").WithName("KongLicense"),
		); err != nil {
			return nil, err
		}
	}

	ctrlOpts := controller.Options{
		CacheSyncTimeout: c.CacheSyncTimeout,
	}

	controllers := []ControllerDef{
		// GatewayClass controller
		{
			Enabled: c.GatewayControllerEnabled,
			Controller: &gatewayclass.Reconciler{
				ControllerOptions: ctrlOpts,
				Client:            mgr.GetClient(),
				LoggingMode:       c.LoggingMode,
			},
		},
		// Gateway controller
		{
			Enabled: c.GatewayControllerEnabled,
			Controller: &gateway.Reconciler{
				ControllerOptions:       controllerOptions(ctrlOpts, withMaxConcurrentReconciles(int(c.MaxConcurrentReconcilesGateway))),
				Client:                  mgr.GetClient(),
				Scheme:                  mgr.GetScheme(),
				Namespace:               c.ControllerNamespace,
				PodLabels:               podLabels,
				DefaultDataPlaneImage:   consts.DefaultDataPlaneImage,
				KonnectEnabled:          c.KonnectControllersEnabled,
				AnonymousReportsEnabled: c.AnonymousReports,
				LoggingMode:             c.LoggingMode,
				WatchNamespaces:         c.WatchNamespaces,
				DataPlaneIPFamily:       c.IPFamily,
				ReferenceGrantVersion:   referenceGrantVersion,
			},
		},
		// ControlPlane controller
		{
			Enabled: c.GatewayControllerEnabled || c.ControlPlaneControllerEnabled,
			Controller: &controlplane.Reconciler{
				ControllerOptions:        controllerOptions(ctrlOpts, withMaxConcurrentReconciles(int(c.MaxConcurrentReconcilesControlPlane))),
				AnonymousReportsEnabled:  c.AnonymousReports,
				LoggingMode:              c.LoggingMode,
				Client:                   mgr.GetClient(),
				ClusterCASecretName:      c.ClusterCASecretName,
				ClusterCASecretNamespace: c.ClusterCASecretNamespace,
				SecretLabelSelector:      c.SecretLabelSelector,
				ConfigMapLabelSelector:   c.ConfigMapLabelSelector,
				KonnectEnabled:           c.KonnectControllersEnabled,
				EnforceConfig:            c.EnforceConfig,
				KubeConfigPath:           c.KubeconfigPath,
				RestConfig:               mgr.GetConfig(),
				InstancesManager:         cpsMgr,
				ClusterDomain:            c.ClusterDomain,
				EmitKubernetesEvents:     c.EmitKubernetesEvents,
				WatchNamespaces:          c.WatchNamespaces,
				CertTTL:                  c.CertTTL,
				ReferenceGrantVersion:    referenceGrantVersion,
			},
		},
		// DataPlane controller
		{
			Enabled: (c.DataPlaneControllerEnabled || c.GatewayControllerEnabled) && !c.DataPlaneBlueGreenControllerEnabled,
			Controller: &dataplane.Reconciler{
				ControllerOptions:             controllerOptions(ctrlOpts, withMaxConcurrentReconciles(int(c.MaxConcurrentReconcilesDataPlane))),
				Client:                        mgr.GetClient(),
				ClusterCASecretName:           c.ClusterCASecretName,
				ClusterCASecretNamespace:      c.ClusterCASecretNamespace,
				SecretLabelSelector:           c.SecretLabelSelector,
				ConfigMapLabelSelector:        c.ConfigMapLabelSelector,
				DefaultImage:                  consts.DefaultDataPlaneImage,
				KonnectEnabled:                c.KonnectControllersEnabled,
				EnforceConfig:                 c.EnforceConfig,
				LoggingMode:                   c.LoggingMode,
				ValidateDataPlaneImage:        c.ValidateImages,
				CertTTL:                       c.CertTTL,
				DataPlaneIPFamily:             c.IPFamily,
				Platform:                      platformLabeler,
				KongPluginInstallationEnabled: c.KongPluginInstallationControllerEnabled,
			},
		},
		// DataPlaneBlueGreen controller
		{
			Enabled: c.DataPlaneBlueGreenControllerEnabled,
			Controller: &dataplane.BlueGreenReconciler{
				ControllerOptions:        controllerOptions(ctrlOpts, withMaxConcurrentReconciles(int(c.MaxConcurrentReconcilesDataPlane))),
				CacheSyncTimeout:         c.CacheSyncTimeout,
				Client:                   mgr.GetClient(),
				ClusterCASecretName:      c.ClusterCASecretName,
				ClusterCASecretNamespace: c.ClusterCASecretNamespace,
				SecretLabelSelector:      c.SecretLabelSelector,
				DataPlaneController: &dataplane.Reconciler{
					ControllerOptions:             controllerOptions(ctrlOpts, withMaxConcurrentReconciles(int(c.MaxConcurrentReconcilesDataPlane))),
					Client:                        mgr.GetClient(),
					ClusterCASecretName:           c.ClusterCASecretName,
					ClusterCASecretNamespace:      c.ClusterCASecretNamespace,
					SecretLabelSelector:           c.SecretLabelSelector,
					ConfigMapLabelSelector:        c.ConfigMapLabelSelector,
					DefaultImage:                  consts.DefaultDataPlaneImage,
					KonnectEnabled:                c.KonnectControllersEnabled,
					EnforceConfig:                 c.EnforceConfig,
					ValidateDataPlaneImage:        c.ValidateImages,
					LoggingMode:                   c.LoggingMode,
					CertTTL:                       c.CertTTL,
					DataPlaneIPFamily:             c.IPFamily,
					Platform:                      platformLabeler,
					KongPluginInstallationEnabled: c.KongPluginInstallationControllerEnabled,
				},
				DefaultImage:           consts.DefaultDataPlaneImage,
				KonnectEnabled:         c.KonnectControllersEnabled,
				EnforceConfig:          c.EnforceConfig,
				ValidateDataPlaneImage: c.ValidateImages,
				LoggingMode:            c.LoggingMode,
				CertTTL:                c.CertTTL,
				DataPlaneIPFamily:      c.IPFamily,
				Platform:               platformLabeler,
			},
		},
		// DataPlaneOwnedServiceFinalizer controller
		{
			Enabled: c.DataPlaneControllerEnabled || c.DataPlaneBlueGreenControllerEnabled,
			Controller: dataplane.NewDataPlaneOwnedResourceFinalizerReconciler[corev1.Service](
				mgr.GetClient(),
				c.LoggingMode,
				ctrlOpts,
			),
		},
		// DataPlaneOwnedSecretFinalizer controller
		{
			Enabled: c.DataPlaneControllerEnabled || c.DataPlaneBlueGreenControllerEnabled,
			Controller: dataplane.NewDataPlaneOwnedResourceFinalizerReconciler[corev1.Secret](
				mgr.GetClient(),
				c.LoggingMode,
				ctrlOpts,
			),
		},
		// DataPlaneOwnedDeploymentFinalizer controller
		{
			Enabled: c.DataPlaneControllerEnabled || c.DataPlaneBlueGreenControllerEnabled,
			Controller: dataplane.NewDataPlaneOwnedResourceFinalizerReconciler[appsv1.Deployment](
				mgr.GetClient(),
				c.LoggingMode,
				ctrlOpts,
			),
		},
		// SecretCert controller
		{
			Enabled: c.DataPlaneControllerEnabled || c.DataPlaneBlueGreenControllerEnabled || c.ControlPlaneControllerEnabled,
			Controller: &secretcert.Reconciler{
				ControllerOptions:    ctrlOpts,
				Client:               mgr.GetClient(),
				LoggingMode:          c.LoggingMode,
				CertExpirationMargin: c.CertExpirationMargin,
			},
		},
		// KongPluginInstallation controller
		{
			Enabled: c.KongPluginInstallationControllerEnabled,
			Controller: &kongplugininstallation.Reconciler{
				ControllerOptions:      ctrlOpts,
				Client:                 mgr.GetClient(),
				Scheme:                 mgr.GetScheme(),
				LoggingMode:            c.LoggingMode,
				ConfigMapLabelSelector: c.ConfigMapLabelSelector,
				ReferenceGrantVersion:  referenceGrantVersion,
			},
		},
		// ControlPlaneExtensions controller
		{
			Enabled: c.ControlPlaneExtensionsControllerEnabled,
			Controller: &cpextensions.Reconciler{
				ControllerOptions:               ctrlOpts,
				Client:                          mgr.GetClient(),
				LoggingMode:                     c.LoggingMode,
				DataPlaneScraperManagerNotifier: scrapersMgr,
			},
		},
		// EventGateway DataPlane controller
		{
			Enabled: c.KEGDataPlaneControllerEnabled,
			Controller: &egdataplane.Reconciler{
				Client:                   mgr.GetClient(),
				LoggingMode:              c.LoggingMode,
				ClusterCASecretName:      c.ClusterCASecretName,
				ClusterCASecretNamespace: c.ClusterCASecretNamespace,
				SecretLabelSelector:      c.SecretLabelSelector,
				CertTTL:                  c.CertTTL,
				OperatorNamespace:        c.ControllerNamespace,
				GWAdminCertTTL:           c.GWAdminCertTTL,
				TypeConverter:            ssaProvider,
				OnPremUnavailable:        !c.OnPremEventGatewayKindAvailable,
				Platform:                 platformLabeler,
			},
		},
		// On-prem EventGateway controller
		{
			Enabled: c.OnPremEventGatewayControllerEnabled,
			Controller: &egonprem.Reconciler{
				Client:      mgr.GetClient(),
				LoggingMode: c.LoggingMode,
				GWAdminSync: &gwadminsync.Syncer{
					Client: mgr.GetClient(),
					// Where the GWAdmin controller keeps the operator client
					// certificates.
					OperatorNamespace:   c.ControllerNamespace,
					SecretLabelSelector: c.SecretLabelSelector,
				},
				TypeConverter: ssaProvider,
			},
		},
		// GWAdmin controller
		{
			Enabled: c.GWAdminControllerEnabled,
			Controller: &gwadmin.Reconciler{
				Client:              mgr.GetClient(),
				LoggingMode:         c.LoggingMode,
				ClusterDomain:       c.ClusterDomain,
				SecretLabelSelector: c.SecretLabelSelector,
				OperatorNamespace:   c.ControllerNamespace,
				CATTL:               c.GWAdminCATTL,
				CertTTL:             c.GWAdminCertTTL,
				TypeConverter:       ssaProvider,
				Platform:            platformLabeler,
			},
		},
		// AIGateway DataPlane controller
		{
			Enabled: c.AIGatewayDataPlaneControllerEnabled,
			Controller: &aigwdataplane.Reconciler{
				Client:                   mgr.GetClient(),
				LoggingMode:              c.LoggingMode,
				ClusterCASecretName:      c.ClusterCASecretName,
				ClusterCASecretNamespace: c.ClusterCASecretNamespace,
				SecretLabelSelector:      c.SecretLabelSelector,
				CertTTL:                  c.CertTTL,
				TypeConverter:            ssaProvider,
				LicenseGetter:            aigwLicenseGetter,
				Platform:                 platformLabeler,
			},
		},
		// On-prem AIGateway (control plane) controller. It schedules one in-process instance
		// per OnPremAIGateway resource; the configuration-entity controllers (AIGatewayModel, ...)
		// are spawned on the instance's own manager, together with the instance.
		{
			Enabled: c.OnPremAIGatewayControllerEnabled,
			Controller: &aigwonprem.Reconciler{
				Client:           mgr.GetClient(),
				LoggingMode:      c.LoggingMode,
				TypeConverter:    ssaProvider,
				InstancesManager: aiGatewayInstancesMgr,
				RestConfig:       mgr.GetConfig(),
				Scheme:           mgr.GetScheme(),
				CacheSyncTimeout: c.CacheSyncTimeout,
				// Used to provision the mTLS client certificate the instances present
				// to their data planes' Admin API when pushing configuration.
				ClusterCASecretName:      c.ClusterCASecretName,
				ClusterCASecretNamespace: c.ClusterCASecretNamespace,
				SecretLabelSelector:      c.SecretLabelSelector,
				CertTTL:                  c.CertTTL,
				LicenseGetter:            aigwLicenseGetter,
				// The operator's own watch scope: an OnPremAIGateway's
				// spec.watchNamespaces cannot exceed it.
				WatchNamespaces: c.WatchNamespaces,
			},
		},
		// CRD schema reconciler: rebuilds the shared SSA TypeConverter when
		// relevant CRDs change. Enabled whenever at least one SSA-using
		// controller is active.
		{
			Enabled: ssaProvider != nil,
			Controller: &crdschema.Reconciler{
				Client:      mgr.GetClient(),
				LoggingMode: c.LoggingMode,
				Provider:    ssaProvider,
			},
		},
	}

	// AIGateway v1 Controller (deprecated, but still supported for backward compatibility)
	if c.AIGatewayControllerEnabled {
		mgr.GetLogger().Info("AIGateway controller for AI gateway v1 is deprecated and will be removed in a future release. Please migrate to the AIGatewayDataPlane controller for Konnect AI gateway.")
		controllers = append(controllers, ControllerDef{
			Enabled: c.AIGatewayControllerEnabled,
			Controller: &specialized.AIGatewayReconciler{
				ControllerOptions:     ctrlOpts,
				Client:                mgr.GetClient(),
				LoggingMode:           c.LoggingMode,
				ReferenceGrantVersion: referenceGrantVersion,
			},
		})
	}

	konnectConfigVersionTracker := ops.NewConfigVersionTracker(
		c.KonnectSyncPeriod,
		consts.DefaultKonnectDriftCheckPeriod,
	)
	if c.KonnectSyncHashKeys != nil {
		konnectConfigVersionTracker.SetSyncHashKeys(*c.KonnectSyncHashKeys)
	}

	// MCPServer controllers
	if c.FeatureGates.Enabled(FeatureGateMCPServer) {
		controllers = append(controllers,
			newMCPServerControllers(mgr, c, ctrlOpts, ssaProvider, metricRecorder, konnectConfigVersionTracker, platformLabeler)...,
		)
	}

	// Konnect controllers
	if c.KonnectControllersEnabled {
		sdkFactory := sdkops.NewSDKFactory(
			sdkops.WithHTTPClient(httpClientForKonnect(c, konnectConfigVersionTracker)),
			sdkops.WithAllowedServerURLDomains(c.KonnectServerURLDomains),
		)
		ctrlOpts := controllerOptions(ctrlOpts, withMaxConcurrentReconciles(int(c.MaxConcurrentReconcilesKonnect)))

		controllerFactory := konnectControllerFactory{
			configVersionTracker: konnectConfigVersionTracker,
			sdkFactory:           sdkFactory,
			loggingMode:          c.LoggingMode,
			client:               mgr.GetClient(),
			syncPeriod:           c.KonnectSyncPeriod,
			controllerOptions:    ctrlOpts,
			metricRecorder:       metricRecorder,
		}

		// Add additional Konnect controllers
		controllers = append(
			controllers,
			// KonnectAPIAuthConfiguration controller
			ControllerDef{
				Enabled: c.KonnectControllersEnabled,
				Controller: konnect.NewKonnectAPIAuthConfigurationReconciler(
					ctrlOpts,
					sdkFactory,
					c.LoggingMode,
					mgr.GetClient(),
				),
			},
			// KongPlugin controller
			ControllerDef{
				Enabled: c.KonnectControllersEnabled,
				Controller: konnect.NewKongPluginReconciler(
					ctrlOpts,
					c.LoggingMode,
					mgr.GetClient(),
				),
			},
			// KongCredentialSecret controller
			ControllerDef{
				Enabled: c.KonnectControllersEnabled,
				Controller: konnect.NewKongCredentialSecretReconciler(
					ctrlOpts,
					c.LoggingMode,
					mgr.GetClient(),
					mgr.GetScheme(),
				),
			},
			// KonnectSecretReference controller
			ControllerDef{
				Enabled: c.KonnectControllersEnabled,
				Controller: konnect.NewKonnectSecretReferenceController(
					mgr.GetClient(),
					ctrlOpts,
					c.LoggingMode,
				),
			},
			// KonnectExtension controller
			ControllerDef{
				Enabled: (c.DataPlaneControllerEnabled || c.DataPlaneBlueGreenControllerEnabled) && c.KonnectControllersEnabled,
				Controller: &konnect.KonnectExtensionReconciler{
					ControllerOptions:        ctrlOpts,
					LoggingMode:              c.LoggingMode,
					Client:                   mgr.GetClient(),
					SyncPeriod:               c.KonnectSyncPeriod,
					ClusterCASecretName:      c.ClusterCASecretName,
					ClusterCASecretNamespace: c.ClusterCASecretNamespace,
					SecretLabelSelector:      c.SecretLabelSelector,
					CertTTL:                  c.CertTTL,
					CertExpirationMargin:     c.CertExpirationMargin,
				},
			},
			// KonnectConfigStoreSync controller
			ControllerDef{
				Enabled: c.KonnectControllersEnabled,
				Controller: &konnect.KonnectConfigStoreSyncReconciler{
					ControllerOptions: ctrlOpts,
					LoggingMode:       c.LoggingMode,
					Client:            mgr.GetClient(),
					SDKFactory:        sdkFactory,
					SyncPeriod:        c.KonnectSyncPeriod,
				},
			},
		)

		// Add controllers responsible for cleaning up KongPluginBinding cleanup finalizers
		controllers = append(
			controllers,
			newKonnectPluginController[configurationv1alpha1.KongService](controllerFactory),
			newKonnectPluginController[configurationv1alpha1.KongRoute](controllerFactory),
			newKonnectPluginController[configurationv1.KongConsumer](controllerFactory),
			newKonnectPluginController[configurationv1beta1.KongConsumerGroup](controllerFactory),
		)

		// Add controllers responsible for creating, updating and deleting Konnect entities
		controllers = append(
			controllers,
			newKonnectEntityController[konnectv1alpha2.KonnectGatewayControlPlane](controllerFactory),
			newKonnectEntityController[konnectv1alpha1.KonnectCloudGatewayNetwork](controllerFactory),
			newKonnectEntityController[konnectv1alpha1.KonnectCloudGatewayDataPlaneGroupConfiguration](controllerFactory),
			newKonnectEntityController[konnectv1alpha1.KonnectCloudGatewayTransitGateway](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongService](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongRoute](controllerFactory),
			newKonnectEntityController[configurationv1.KongConsumer](controllerFactory),
			newKonnectEntityController[configurationv1beta1.KongConsumerGroup](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongUpstream](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongCACertificate](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongCertificate](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongTarget](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongPluginBinding](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongCredentialBasicAuth](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongCredentialAPIKey](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongCredentialACL](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongCredentialHMAC](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongCredentialJWT](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongKey](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongKeySet](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongDataPlaneClientCertificate](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongVault](controllerFactory),
			newKonnectEntityController[configurationv1alpha1.KongSNI](controllerFactory),
		)

		controllers = append(
			controllers,
			generatedControllersForKonnectEntities(controllerFactory)...,
		)

		controllers = append(controllers,
			// The route worker count does not apply to the Gateway controller. 0 keeps the default.
			newGatewayAPIHybridController[gwtypes.Gateway](mgr, c.FQDNModeEnabled, c.ClusterDomain, ssaProvider, referenceGrantVersion, c.HybridEndpointSlicePriorityEnabled, 0),
			newGatewayAPIHybridController[gwtypes.HTTPRoute](mgr, c.FQDNModeEnabled, c.ClusterDomain, ssaProvider, referenceGrantVersion, c.HybridEndpointSlicePriorityEnabled, c.MaxConcurrentReconcilesHybridRoute),
		)
		tlsRouteGVR := schema.GroupVersionResource{
			Group:    gatewayv1.GroupVersion.Group,
			Version:  gatewayv1.GroupVersion.Version,
			Resource: "tlsroutes",
		}
		tcpRouteGVR := schema.GroupVersionResource{
			Group:    gatewayv1.GroupVersion.Group,
			Version:  gatewayv1.GroupVersion.Version,
			Resource: "tcproutes",
		}
		udpRouteGVR := schema.GroupVersionResource{
			Group:    gatewayv1.GroupVersion.Group,
			Version:  gatewayv1.GroupVersion.Version,
			Resource: "udproutes",
		}
		grpcRouteGVR := schema.GroupVersionResource{
			Group:    gatewayv1.GroupVersion.Group,
			Version:  gatewayv1.GroupVersion.Version,
			Resource: "grpcroutes",
		}
		hasTLSRoute, err := crdExists(tlsRouteGVR)
		if err != nil {
			return nil, fmt.Errorf("failed to check existence of CRD %s: %w", tlsRouteGVR.String(), err)
		}
		if hasTLSRoute {
			controllers = append(controllers, newGatewayAPIHybridController[gwtypes.TLSRoute](mgr, c.FQDNModeEnabled, c.ClusterDomain, ssaProvider, referenceGrantVersion, c.HybridEndpointSlicePriorityEnabled, c.MaxConcurrentReconcilesHybridRoute))
		}
		hasTCPRoute, err := crdExists(tcpRouteGVR)
		if err != nil {
			return nil, fmt.Errorf("failed to check existence of CRD %s: %w", tcpRouteGVR.String(), err)
		}
		if hasTCPRoute {
			controllers = append(controllers, newGatewayAPIHybridController[gwtypes.TCPRoute](mgr, c.FQDNModeEnabled, c.ClusterDomain, ssaProvider, referenceGrantVersion, c.HybridEndpointSlicePriorityEnabled, c.MaxConcurrentReconcilesHybridRoute))
		}
		hasGRPCRoute, err := crdExists(grpcRouteGVR)
		if err != nil {
			return nil, fmt.Errorf("failed to check existence of CRD %s: %w", grpcRouteGVR.String(), err)
		}
		if hasGRPCRoute {
			controllers = append(controllers, newGatewayAPIHybridController[gwtypes.GRPCRoute](mgr, c.FQDNModeEnabled, c.ClusterDomain, ssaProvider, referenceGrantVersion, c.HybridEndpointSlicePriorityEnabled, c.MaxConcurrentReconcilesHybridRoute))
		}
		hasUDPRoute, err := crdExists(udpRouteGVR)
		if err != nil {
			return nil, fmt.Errorf("failed to check existence of CRD %s: %w", udpRouteGVR.String(), err)
		}
		if hasUDPRoute {
			controllers = append(controllers, newGatewayAPIHybridController[gwtypes.UDPRoute](mgr, c.FQDNModeEnabled, c.ClusterDomain, ssaProvider, referenceGrantVersion, c.HybridEndpointSlicePriorityEnabled, c.MaxConcurrentReconcilesHybridRoute))
		}
	}

	return controllers, nil
}

type konnectControllerFactory struct {
	sdkFactory           sdkops.SDKFactory
	loggingMode          logging.Mode
	client               client.Client
	syncPeriod           time.Duration
	metricRecorder       metrics.Recorder
	controllerOptions    controller.Options
	configVersionTracker *ops.ConfigVersionTracker
}

func newKonnectEntityController[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](f konnectControllerFactory) ControllerDef {
	return ControllerDef{
		Enabled: true,
		Controller: konnect.NewKonnectEntityReconciler(
			f.sdkFactory,
			f.loggingMode,
			f.client,
			konnect.WithKonnectEntitySyncPeriod[T, TEnt](f.syncPeriod),
			konnect.WithMetricRecorder[T, TEnt](f.metricRecorder),
			konnect.WithControllerOptions[T, TEnt](f.controllerOptions),
			konnect.WithConfigVersionTracker[T, TEnt](f.configVersionTracker),
		),
	}
}

func newKonnectPluginController[
	T constraints.SupportedKonnectEntityPluginReferenceableType,
	TEnt constraints.EntityType[T],
](f konnectControllerFactory) ControllerDef {
	return ControllerDef{
		Enabled: true,
		Controller: konnect.NewKonnectEntityPluginReconciler[T, TEnt](
			f.controllerOptions,
			f.loggingMode,
			f.client,
		),
	}
}

func newGatewayAPIHybridController[t converter.RootObject, tPtr converter.RootObjectPtr[t]](
	mgr ctrl.Manager,
	fqdnMode bool,
	clusterDomain string,
	ssaProvider *controllerpkgssa.TypeConverterProvider,
	referenceGrantVersion schema.GroupVersion,
	endpointSlicePriority bool,
	maxConcurrentReconciles uint,
) ControllerDef {
	return ControllerDef{
		Enabled:    true,
		Controller: hybridgateway.NewHybridGatewayReconciler[t, tPtr](mgr, fqdnMode, clusterDomain, ssaProvider, referenceGrantVersion, endpointSlicePriority, maxConcurrentReconciles),
	}
}

func newMCPServerControllers(
	mgr manager.Manager,
	c *Config,
	ctrlOpts controller.Options,
	ssaProvider *controllerpkgssa.TypeConverterProvider,
	metricsRecorder metrics.Recorder,
	configVersionTracker *ops.ConfigVersionTracker,
	platform platform.Labeler,
) []ControllerDef {
	var (
		reconcileEventCh     = make(chan event.GenericEvent, mcpserver.TriggerChannelBufSize)
		sm                   = mcpserver.NewSignalManager(c.LoggingMode, mgr.GetClient(), mgr.GetScheme(), reconcileEventCh)
		sdkFactory           = sdkops.NewSDKFactory(sdkops.WithHTTPClient(httpClientForKonnect(c, configVersionTracker)), sdkops.WithAllowedServerURLDomains(c.KonnectServerURLDomains))
		sdkFactoryForPolling = sdkops.NewSDKFactory(sdkops.WithHTTPClient(httpClientForKonnectLongPolling()), sdkops.WithAllowedServerURLDomains(c.KonnectServerURLDomains))
		controllerFactory    = konnectControllerFactory{
			sdkFactory:           sdkFactory,
			metricRecorder:       metricsRecorder,
			loggingMode:          c.LoggingMode,
			client:               mgr.GetClient(),
			syncPeriod:           c.KonnectSyncPeriod,
			controllerOptions:    ctrlOpts,
			configVersionTracker: configVersionTracker,
		}
	)
	return []ControllerDef{
		{
			Enabled: true,
			Controller: &mcpserver.MCPServerDataPlaneReconciler{
				Client:              mgr.GetClient(),
				Scheme:              mgr.GetScheme(),
				ControllerOptions:   ctrlOpts,
				LoggingMode:         c.LoggingMode,
				SignalManager:       sm,
				SdkFactory:          sdkFactory,
				ClusterDomain:       c.ClusterDomain,
				ReconcileEventCh:    reconcileEventCh,
				TypeConverter:       ssaProvider,
				SecretLabelSelector: c.SecretLabelSelector,
				Platform:            platform,
			},
		},
		{
			Enabled: true,
			Controller: &mcpserver.MCPServerCPReconciler{
				ControllerOptions:    ctrlOpts,
				Client:               mgr.GetClient(),
				LoggingMode:          c.LoggingMode,
				SignalManager:        sm,
				SdkFactory:           sdkFactory,
				SdkFactoryForPolling: sdkFactoryForPolling,
			},
		},
		{
			Enabled: true,
			Controller: &mcpserver.MCPServerSignalReconciler{
				Client:            mgr.GetClient(),
				ControllerOptions: ctrlOpts,
				LoggingMode:       c.LoggingMode,
				SignalManager:     sm,
			},
		},
		// Generic KonnectEntityReconciler for MCPServer: resolves ControlPlaneRef,
		// verifies the entity exists in Konnect, and sets Programmed/Mirrored conditions.
		newKonnectEntityController[konnectv1alpha1.MCPServer](controllerFactory),
	}
}

func controllerOptions(base controller.Options, opts ...func(*controller.Options)) controller.Options {
	ret := base
	for _, o := range opts {
		o(&ret)
	}
	return ret
}

func withMaxConcurrentReconciles(n int) func(*controller.Options) {
	return func(o *controller.Options) {
		o.MaxConcurrentReconciles = n
	}
}
