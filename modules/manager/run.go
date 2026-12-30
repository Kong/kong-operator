/*
Copyright 2022 Kong Inc.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package manager

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/kong/kong-operator/v2/controller/konnect/ops"
	konnectserver "github.com/kong/kong-operator/v2/controller/konnect/server"
	"github.com/kong/kong-operator/v2/controller/pkg/secrets"
	controllerpkgssa "github.com/kong/kong-operator/v2/controller/pkg/ssa"
	"github.com/kong/kong-operator/v2/ingress-controller/pkg/manager/multiinstance"
	"github.com/kong/kong-operator/v2/ingress-controller/pkg/validation"
	validationconsts "github.com/kong/kong-operator/v2/ingress-controller/pkg/validation/consts"
	"github.com/kong/kong-operator/v2/internal/telemetry"
	"github.com/kong/kong-operator/v2/internal/utils/pki"
	"github.com/kong/kong-operator/v2/internal/webhook/conversion"
	"github.com/kong/kong-operator/v2/modules/diagnostics"
	mgrconfig "github.com/kong/kong-operator/v2/modules/manager/config"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/metadata"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	"github.com/kong/kong-operator/v2/pkg/platform"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
	"github.com/kong/kong-operator/v2/pkg/vars"
)

// Config represents the configuration for the manager.
type Config struct {
	MetricsAddr                 string
	MetricsAccessFilter         MetricsAccessFilter
	ProbeAddr                   string
	LeaderElection              bool
	LeaderElectionNamespace     string
	LeaderElectionLeaseDuration time.Duration
	LeaderElectionRenewDeadline time.Duration
	LeaderElectionRetryPeriod   time.Duration

	AnonymousReports bool
	LoggingMode      logging.Mode
	ValidateImages   bool

	Out                      *os.File
	ControllerName           string
	ControllerNamespace      string
	APIServerHost            string
	APIServerQPS             int
	APIServerBurst           int
	KubeconfigPath           string
	CacheSyncPeriod          time.Duration
	CacheSyncTimeout         time.Duration
	ClusterCASecretName      string
	ClusterCASecretNamespace string
	LoggerOpts               *zap.Options
	EnforceConfig            bool
	ClusterDomain            string
	FQDNModeEnabled          bool
	// HybridEndpointSlicePriorityEnabled gives a higher queue priority to
	// Hybrid Gateway routes enqueued by EndpointSlice events.
	HybridEndpointSlicePriorityEnabled bool
	EmitKubernetesEvents               bool

	// ReadYourOwnWritesConsistencyEnabled makes reads through the cached client
	// wait for the cache to observe the operator's own preceding writes.
	ReadYourOwnWritesConsistencyEnabled bool

	// IPFamily is the cluster's IP family, used to decide which IP family
	// (or families) DataPlanes' Kong listens bind to. Defaults to
	// ipfamily.Auto, in which case Run resolves it to a concrete family by
	// detecting the cluster's IP family before controllers are set up.
	// Resolution of ipfamily.Auto is fatal if detection fails: the operator
	// exits with an error instead of assuming a concrete family.
	IPFamily ipfamily.IPFamily
	// Platform is the k8s platform flavor the operator runs on. When
	// admission assigns the container user and group (OpenShift
	// SecurityContextConstraints), the operator leaves them unset on hardened
	// containers instead of pinning them. platform.Auto resolves the flavor
	// by probing the apiserver. Resolution of platform.Auto is fatal if the
	// probe fails: the operator exits with an error instead of assuming a
	// concrete flavor.
	Platform platform.Platform
	// SecretLabelSelector specifies the label which will be used to limit the ingestion of secrets. Only those that have this label set to "true" will be ingested.
	SecretLabelSelector string
	// ConfigMapLabelSelector specifies the label which will be used to limit the ingestion of configmaps. Only those that have this label set to "true" will be ingested.
	ConfigMapLabelSelector string
	// WatchNamespaces is a list of namespaces to watch. If empty (default), all namespaces are watched.
	WatchNamespaces []string

	// ServiceAccountToImpersonate is the name of the service account to impersonate,
	// by the controller manager, when making requests to the API server.
	// Use for testing purposes only.
	ServiceAccountToImpersonate string

	// controllers for standard APIs and features
	GatewayControllerEnabled            bool
	ControlPlaneControllerEnabled       bool
	DataPlaneControllerEnabled          bool
	DataPlaneBlueGreenControllerEnabled bool

	// Options for controlling features related to ControlPlanes.
	ControlPlaneConfigurationDumpEnabled bool
	ControlPlaneConfigurationDumpAddr    string

	// Controllers for specialty APIs and experimental features.
	AIGatewayControllerEnabled              bool
	KongPluginInstallationControllerEnabled bool
	KonnectSyncPeriod                       time.Duration
	// KonnectSyncHashKeySecretName is the name of the Secret, in
	// ControllerNamespace, holding the key used to compute keyed HMAC-SHA256
	// sync hashes of secret-bearing Konnect entities.
	KonnectSyncHashKeySecretName string
	// KonnectSyncHashKeys are the keys read from the KonnectSyncHashKeySecretName
	// Secret at startup. They are not configured by a flag. When nil, the sync
	// state of secret-bearing Konnect entities is tracked in memory only.
	KonnectSyncHashKeys   *ops.SyncHashKeys
	KonnectRequestTimeout time.Duration
	// KonnectListPageSize is the page size requested when listing Konnect
	// entities page by page, e.g. to find an entity by its Kubernetes UID.
	// 0 means consts.DefaultKonnectListPageSize.
	KonnectListPageSize int64
	// KonnectServerURLDomains are the domains a KonnectAPIAuthConfiguration
	// serverURL host must belong to. A host outside the list is refused before
	// any request is made. Defaults to konnectserver.DefaultDomains.
	KonnectServerURLDomains konnectserver.Domains
	// TODO: remove this a couple of versions after 2.1 release
	// TODO: https://github.com/Kong/kong-operator/issues/2768
	KonnectControllerMaxConcurrentReconciles uint
	MaxConcurrentReconcilesKonnect           uint
	MaxConcurrentReconcilesDataPlane         uint
	MaxConcurrentReconcilesControlPlane      uint
	MaxConcurrentReconcilesGateway           uint
	MaxConcurrentReconcilesHybridRoute       uint
	GatewayAPIExperimentalEnabled            bool
	ControlPlaneExtensionsControllerEnabled  bool

	// Controllers for Konnect APIs.
	KonnectControllersEnabled bool

	// Controllers for Event Gateway APIs.
	KEGDataPlaneControllerEnabled       bool
	OnPremEventGatewayControllerEnabled bool

	// OnPremEventGatewayKindAvailable tells whether the cluster serves the
	// resources of the OnPremEventGateway control plane kind of the
	// KegDataPlane controller. It isn't a flag: it is decided once at
	// startup, so that the indexes and the watches of the kind agree.
	OnPremEventGatewayKindAvailable bool

	// Controller for gw-admin, the on-prem control plane of the data planes
	// that do not use Konnect.
	GWAdminControllerEnabled bool
	// GWAdminCATTL is the validity of the certificate authorities created
	// for a GWAdmin.
	GWAdminCATTL time.Duration
	// GWAdminCertTTL is the validity of the certificates issued for a
	// GWAdmin.
	GWAdminCertTTL time.Duration

	// Controllers for AI Gateway APIs.
	AIGatewayDataPlaneControllerEnabled bool
	OnPremAIGatewayControllerEnabled    bool

	// FeatureGates holds the set of feature gates enabled via the --feature-gates flag.
	FeatureGates FeatureGates

	// Webhook options.
	ConversionWebhookEnabled bool
	ValidatingWebhookEnabled bool
	// ValidatingWebhookCertDir is the directory that holds the validating
	// webhook's TLS certificate (tls.crt) and key (tls.key).
	ValidatingWebhookCertDir string

	// CertTTL is the time-to-live for certificates issued by the operator.
	CertTTL time.Duration
	// CertExpirationMargin is the duration before certificate expiration at which
	// the secret_cert controller will trigger certificate renewal.
	CertExpirationMargin time.Duration
}

const (
	// DefaultMetricsAddr is the default bind address for the metrics server.
	DefaultMetricsAddr = ":8080"
	// DefaultProbeAddr is the default bind address for the health probe server.
	DefaultProbeAddr = ":8081"
	// DefaultControlPlaneConfigurationDumpAddr is the default bind address for the server to dump ControlPlane configuration.
	DefaultControlPlaneConfigurationDumpAddr = ":10256"
)

// DefaultConfig returns a default configuration for the manager.
func DefaultConfig() Config {
	const (
		defaultNamespace               = "kong-system"
		defaultLeaderElectionNamespace = defaultNamespace
	)

	return Config{
		MetricsAddr:                         ":8080",
		MetricsAccessFilter:                 MetricsAccessFilterOff,
		ProbeAddr:                           ":8081",
		LeaderElection:                      true,
		LeaderElectionNamespace:             defaultLeaderElectionNamespace,
		LeaderElectionLeaseDuration:         mgrconfig.DefaultLeaderElectionLeaseDuration,
		LeaderElectionRenewDeadline:         mgrconfig.DefaultLeaderElectionRenewDeadline,
		LeaderElectionRetryPeriod:           mgrconfig.DefaultLeaderElectionRetryPeriod,
		ClusterCASecretName:                 "kong-operator-ca",
		ClusterCASecretNamespace:            defaultNamespace,
		ControllerNamespace:                 defaultNamespace,
		SecretLabelSelector:                 mgrconfig.DefaultSecretLabelSelector,
		ConfigMapLabelSelector:              mgrconfig.DefaultConfigMapLabelSelector,
		LoggerOpts:                          &zap.Options{},
		IPFamily:                            ipfamily.Auto,
		Platform:                            platform.Auto,
		GatewayControllerEnabled:            true,
		ControlPlaneControllerEnabled:       true,
		DataPlaneControllerEnabled:          true,
		ConversionWebhookEnabled:            true,
		ValidatingWebhookEnabled:            true,
		ValidatingWebhookCertDir:            validationconsts.DefaultAdmissionWebhookCertDir,
		KonnectSyncPeriod:                   consts.DefaultKonnectSyncPeriod,
		KonnectSyncHashKeySecretName:        consts.DefaultKonnectSyncHashKeySecretName,
		KonnectRequestTimeout:               consts.DefaultKonnectRequestTimeout,
		KonnectListPageSize:                 consts.DefaultKonnectListPageSize,
		KonnectServerURLDomains:             konnectserver.DefaultDomains,
		CertTTL:                             consts.DefaultCertTTL,
		CertExpirationMargin:                consts.DefaultCertExpirationMargin,
		GWAdminCATTL:                        consts.GWAdminCATTL,
		GWAdminCertTTL:                      consts.GWAdminLeafTTL,
		ReadYourOwnWritesConsistencyEnabled: true,
		HybridEndpointSlicePriorityEnabled:  true,
	}
}

// SetupControllersFunc represents function to setup controllers, which is called
// in Run function. ssaProvider is non-nil only when at least one SSA-using
// controller is active (KEGDataPlane or MCPServer); it is nil otherwise.
type SetupControllersFunc func(manager.Manager, *Config, *multiinstance.Manager, *controllerpkgssa.TypeConverterProvider) ([]ControllerDef, error)

//+kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete

// Run runs the manager. Parameter cfg represents the configuration for the manager
// that for normal operation is derived from command-line flags. The function
// setupControllers is expected to return a list of configured ControllerDef
// that will be added to the manager. The function admissionRequestHandler is
// used to construct the admission webhook handler for the validating webhook
// that is added to the manager too. Argument startedChan can be used as a signal
// to notify the caller when the manager has been started. Specifically, this channel
// gets closed once the manager's caches are synced and its controllers are started.
// Pass nil if you don't need this signal.
func Run(
	cfg Config,
	scheme *runtime.Scheme,
	setupControllers SetupControllersFunc,
	startedChan chan<- struct{},
	metadata metadata.Info,
) error {
	setupLog := ctrl.Log.WithName("setup")

	setupLog.Info("starting controller manager",
		"release", metadata.Release,
		"repo", metadata.Repo,
		"commit", metadata.Commit,
	)

	warnIfLegacyDevelopmentModeEnabled(setupLog)

	if cfg.ControllerName != "" {
		setupLog.Info(fmt.Sprintf("custom controller name provided: %s", cfg.ControllerName))
		vars.SetControllerName(cfg.ControllerName)
	}

	if cfg.KonnectListPageSize != 0 {
		if err := ops.SetListPageSize(cfg.KonnectListPageSize); err != nil {
			return err
		}
	}

	if cfg.LeaderElection {
		setupLog.Info("leader election enabled", "namespace", cfg.LeaderElectionNamespace)
	} else {
		setupLog.Info("leader election disabled")
	}

	restCfg, err := getRestConfig(cfg, metadata)
	if err != nil {
		return err
	}

	cacheOptions, err := createCacheOptions(setupLog, cfg)
	if err != nil {
		return fmt.Errorf("failed to create cache options: %w", err)
	}

	managerOpts := ctrl.Options{
		Controller: config.Controller{
			// This is needed because controller-runtime since v0.19.0 keeps a global list of controller
			// names and panics if there are duplicates. This is a workaround for that in tests.
			// Ref: https://github.com/kubernetes-sigs/controller-runtime/pull/2902#issuecomment-2284194683
			SkipNameValidation: new(true),
		},
		Scheme: scheme,
		Metrics: server.Options{
			BindAddress: cfg.MetricsAddr,
			FilterProvider: func() func(c *rest.Config, httpClient *http.Client) (server.Filter, error) {
				switch cfg.MetricsAccessFilter {
				case MetricsAccessFilterRBAC:
					return filters.WithAuthenticationAndAuthorization
				case MetricsAccessFilterOff:
					return nil
				default:
					// This is checked in flags validation so this should never happen.
					panic("unsupported metrics filter")
				}
			}(),
		},
		HealthProbeBindAddress: cfg.ProbeAddr,
		LeaderElection:         cfg.LeaderElection,
		LeaderElectionLabels: func() map[string]string {
			m := map[string]string{
				"app": "kong-operator",
			}
			if name := os.Getenv("POD_NAME"); name != "" {
				m["pod_name"] = name
			}
			if ns := os.Getenv("POD_NAMESPACE"); ns != "" {
				m["pod_namespace"] = ns
			}
			return m
		}(),
		LeaderElectionNamespace: cfg.LeaderElectionNamespace,
		LeaderElectionID:        "a7feedc84.konghq.com",
		LeaseDuration:           &cfg.LeaderElectionLeaseDuration,
		RenewDeadline:           &cfg.LeaderElectionRenewDeadline,
		RetryPeriod:             &cfg.LeaderElectionRetryPeriod,
		Cache:                   cacheOptions,
		// Reads through mgr.GetClient() are served by the informer cache, so by default a
		// read that follows one of our own writes can still observe the pre-write object.
		// Read-your-own-writes consistency makes such a read wait until the cache has
		// observed the write, which removes the "reconcile ran immediately after a status
		// patch and still saw an empty Konnect ID" class of duplicate creates.
		//
		// This only holds while every object we write can actually be observed by the
		// cache: Secret/ConfigMap writers have to stamp the --secret-label-selector /
		// --config-map-label-selector label, and --watch-namespaces has to cover every
		// namespace we write into. See docs/internal/read-your-own-writes-consistency.md.
		Client: client.Options{
			Cache: &client.CacheOptions{
				EnableReadYourWritesConsistency: &cfg.ReadYourOwnWritesConsistencyEnabled,
			},
		},
	}

	mgr, err := ctrl.NewManager(restCfg, managerOpts)
	if err != nil {
		return err
	}

	ctx := context.Background()

	if cfg.OnPremEventGatewayKindAvailable, err = onPremEventGatewayKindAvailable(mgr, cfg); err != nil {
		return err
	}

	if err := SetupCacheIndexes(ctx, mgr, cfg); err != nil {
		return err
	}

	cpInstancesMgr := multiinstance.NewManager(mgr.GetLogger())
	if err := mgr.Add(cpInstancesMgr); err != nil {
		return fmt.Errorf("unable to add CP instances manager: %w", err)
	}

	if cfg.ControlPlaneControllerEnabled && cfg.ControlPlaneConfigurationDumpEnabled {
		diagLogger := ctrl.Log.WithName("cp_diagnostics_server")
		exposer := diagnostics.NewControlPlaneDiagnosticsExposer(diagLogger.WithName("exposer"))
		multiinstance.WithDiagnosticsExposer(exposer)(cpInstancesMgr)

		diagServer := &diagnostics.Server{
			Addr: cfg.ControlPlaneConfigurationDumpAddr,
			Handler: diagnostics.NewHTTPHandler(
				mgr.GetClient(),
				diagLogger.WithName("http_handler"),
				exposer,
			),

			Logger: diagLogger,
		}
		if err = mgr.Add(diagServer); err != nil {
			return fmt.Errorf("failed to run diagnostics server: %w", err)
		}
	}

	// Build the shared SSA TypeConverterProvider when any SSA-using controller is
	// active.  Built on every replica (not leader-gated) so the converter is
	// ready before reconcile loops start.
	var ssaProvider *controllerpkgssa.TypeConverterProvider
	if IsSSAProviderNeeded(cfg) {
		var err error
		ssaProvider, err = buildSSAProvider(ctx, setupLog.WithName("ssa-crd-schema"), mgr)
		if err != nil {
			return err
		}
		if err := mgr.AddReadyzCheck("ssa-type-converter", ssaProvider.Ready); err != nil {
			return fmt.Errorf("unable to add SSA TypeConverter readyz check: %w", err)
		}
	}

	ipFamily, err := ipfamily.Resolve(ctx, cfg.IPFamily, mgr.GetAPIReader(), setupLog.WithName("ipfamily"))
	if err != nil {
		return fmt.Errorf("unable to resolve the cluster IP family: %w", err)
	}
	cfg.IPFamily = ipFamily

	userIDAssignedByPlatform, err := resolveUserIDAssignedByPlatform(setupLog, cfg.Platform, mgr.GetRESTMapper())
	if err != nil {
		return err
	}
	k8sresources.SetUserIDAssignedByPlatform(userIDAssignedByPlatform)

	if cfg.KonnectControllersEnabled {
		cfg.KonnectSyncHashKeys = loadKonnectSyncHashKeys(ctx, setupLog, mgr, cfg)
	}

	controllers, err := setupControllers(mgr, &cfg, cpInstancesMgr, ssaProvider)
	if err != nil {
		setupLog.Error(err, "failed setting up controllers")
		return err
	}
	for _, c := range controllers {
		if err := c.MaybeSetupWithManager(ctx, mgr); err != nil {
			return fmt.Errorf("unable to create controller %q: %w", c.Name(), err)
		}
	}

	if cfg.ConversionWebhookEnabled {
		if err := conversion.SetupWebhooksWithManager(mgr); err != nil {
			return fmt.Errorf("unable to set up conversion webhook: %w", err)
		}
	}

	if cfg.ValidatingWebhookEnabled {
		admissionReqHandler, err := validation.SetupAdmissionServer(ctx, mgr, cfg.ValidatingWebhookCertDir)
		if err != nil {
			return fmt.Errorf("unable to set up admission server: %w", err)
		}
		multiinstance.WithValidator(admissionReqHandler)(cpInstancesMgr)
	}

	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return fmt.Errorf("unable to set up ready check: %w", err)
	}

	// +kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return fmt.Errorf("unable to set up health check: %w", err)
	}

	// Enable anonymous reporting when configured.
	if cfg.AnonymousReports {
		stopAnonymousReports, err := setupAnonymousReports(ctx, restCfg, setupLog, metadata, cfg)
		if err != nil {
			setupLog.Error(err, "failed setting up anonymous reports")
		} else {
			defer stopAnonymousReports()
		}
	}

	// If started channel is set, close it once caches are synced and controllers are started.
	if startedChan != nil {
		if err := mgr.Add(manager.RunnableFunc(func(ctx context.Context) error {
			select {
			case <-mgr.Elected():
			case <-ctx.Done():
				return nil
			}
			if mgr.GetCache().WaitForCacheSync(ctx) {
				close(startedChan)
			}
			return nil
		})); err != nil {
			return fmt.Errorf("unable to add manager started notifier: %w", err)
		}
	}

	// Helm and cert-manager create the cluster CA Secret before the operator
	// starts. OLM cannot, so the operator bootstraps it. Do this before the
	// manager starts: certificate issuance and metrics scraping need the CA,
	// and the manager's client cannot be used before Start because of the
	// read-your-own-writes cache semantics.
	caClient, err := client.New(mgr.GetConfig(), client.Options{
		Scheme: mgr.GetScheme(),
		Mapper: mgr.GetRESTMapper(),
	})
	if err != nil {
		return fmt.Errorf("failed creating client for cluster CA Secret bootstrap: %w", err)
	}
	if err := EnsureClusterCASecret(
		ctx,
		setupLog,
		caClient,
		client.ObjectKey{
			Namespace: cfg.ClusterCASecretNamespace,
			Name:      cfg.ClusterCASecretName,
		},
		cfg.SecretLabelSelector,
	); err != nil {
		return fmt.Errorf("failed ensuring cluster CA certificate: %w", err)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		return fmt.Errorf("problem running manager: %w", err)
	}

	return nil
}

// resolveUserIDAssignedByPlatform decides whether admission assigns the
// container user and group, which makes pinning them in the pod spec invalid.
// platform.Openshift and platform.Kubernetes answer directly; platform.Auto
// probes the apiserver for the OpenShift-only securitycontextconstraints
// resource. Like the ipfamily.Auto resolution, a failed probe is fatal: the
// operator exits instead of assuming a concrete flavor, because the wrong
// assumption would be silent and hard to diagnose.
func resolveUserIDAssignedByPlatform(
	log logr.Logger, p platform.Platform, mapper apimeta.RESTMapper,
) (bool, error) {
	switch p {
	case platform.Openshift:
		log.Info("OpenShift platform configured: operands get their user and group from the SecurityContextConstraints")
		return true, nil
	case platform.Kubernetes:
		return false, nil
	default: // platform.Auto
		// securitycontextconstraints is served only by OpenShift clusters.
		onOpenShift, err := k8sutils.CRDExists(mapper, schema.GroupVersionResource{
			Group:    "security.openshift.io",
			Version:  "v1",
			Resource: "securitycontextconstraints",
		})
		if err != nil {
			return false, fmt.Errorf(
				"unable to detect whether the cluster is OpenShift "+
					"(set --platform=openshift or --platform=kubernetes to skip the detection): %w", err)
		}
		if onOpenShift {
			log.Info("OpenShift detected: operands get their user and group from the SecurityContextConstraints")
		}
		return onOpenShift, nil
	}
}

// warnIfLegacyDevelopmentModeEnabled logs a warning if any of the legacy development mode environment variables are set
// and suggests the new environment variables to use instead.
// This can be removed after a few releases.
func warnIfLegacyDevelopmentModeEnabled(log logr.Logger) {
	legacyEnvVars := []string{
		"GATEWAY_OPERATOR_DEVELOPMENT_MODE",
		"CONTROLLER_DEVELOPMENT_MODE",
	}

	replacingEnvVars := []string{
		"KONG_OPERATOR_ANONYMOUS_REPORTS",
		"KONG_OPERATOR_LOGGING_MODE",
		"KONG_OPERATOR_VALIDATE_IMAGES",
	}

	for _, envVar := range legacyEnvVars {
		if os.Getenv(envVar) != "" {
			log.Info(fmt.Sprintf(
				"WARNING: %s is ineffective. Depending on your needs, use one of: %s",
				envVar,
				strings.Join(replacingEnvVars, ", "),
			))
		}
	}
}

// loadKonnectSyncHashKeys reads, or creates, the keys used to compute keyed
// HMAC-SHA256 hashes of secret-bearing Konnect entities persisted in their
// status. It runs before the controllers start, so that the first reconcile
// after a restart can verify persisted hashes instead of sending every entity.
//
// A failure does not prevent the operator from starting: the sync state of
// secret-bearing entities is then tracked in memory only, so they are sent to
// Konnect once after every restart.
func loadKonnectSyncHashKeys(ctx context.Context, log logr.Logger, mgr manager.Manager, cfg Config) *ops.SyncHashKeys {
	// The manager's client cannot be used before Start because of the
	// read-your-own-writes cache semantics.
	cl, err := client.New(mgr.GetConfig(), client.Options{
		Scheme: mgr.GetScheme(),
		Mapper: mgr.GetRESTMapper(),
	})
	if err == nil {
		var keys ops.SyncHashKeys
		keys, err = EnsureKonnectSyncHashKeys(ctx, log, cl, client.ObjectKey{
			Namespace: cfg.ControllerNamespace,
			Name:      cfg.KonnectSyncHashKeySecretName,
		}, cfg.SecretLabelSelector)
		if err == nil {
			return &keys
		}
	}
	log.Error(err, "Konnect sync hash key unavailable: the sync state of secret-bearing Konnect entities "+
		"is not persisted in their status, so they are sent to Konnect once after every restart",
		"namespace", cfg.ControllerNamespace, "name", cfg.KonnectSyncHashKeySecretName,
	)
	return nil
}

// clusterCACommonName is the common name of the cluster CA certificate. It
// matches the one Helm's genCA and the cert-manager Certificate use.
const clusterCACommonName = "Kong Operator CA"

// EnsureClusterCASecret ensures that a valid cluster CA Secret exists at key.
//
// Helm and cert-manager create the Secret before the operator starts. OLM does
// not, so the operator creates it on first start. An existing Secret is never
// overwritten: rotating the CA would invalidate every certificate already
// issued from it. The created Secret carries secretLabelSelector so the
// operator's Secret cache, which filters on that label, can see it; an empty
// selector leaves the Secret unlabelled, as the cache then has no filter.
func EnsureClusterCASecret(
	ctx context.Context,
	log logr.Logger,
	c client.Client,
	key client.ObjectKey,
	secretLabelSelector string,
) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second*30)
	defer cancel()

	var ca corev1.Secret
	if err := c.Get(ctx, key, &ca); err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed getting cluster CA certificate Secret %s: %w", key, err)
		}

		certPEM, keyPEM, err := pki.GenerateCA(clusterCACommonName, time.Now(), consts.DefaultCertTTL)
		if err != nil {
			return fmt.Errorf("failed generating cluster CA certificate: %w", err)
		}
		var labels map[string]string
		if secretLabelSelector != "" {
			labels = map[string]string{
				secretLabelSelector: mgrconfig.LabelValueForSelectorInternal,
			}
		}
		ca = corev1.Secret{
			Name:      key.Name,
			Namespace: key.Namespace,
			Labels:    labels,
			Type:      corev1.SecretTypeTLS,
			Data: map[string][]byte{
				corev1.TLSCertKey:       certPEM,
				corev1.TLSPrivateKeyKey: keyPEM,
			},
		}
		if err := c.Create(ctx, &ca); err != nil {
			if !apierrors.IsAlreadyExists(err) {
				return fmt.Errorf("failed creating cluster CA certificate Secret %s: %w", key, err)
			}
			// Another replica created the Secret between our Get and Create.
			// Read it back and validate it instead of overwriting it.
			if err := c.Get(ctx, key, &ca); err != nil {
				return fmt.Errorf("failed getting concurrently created cluster CA certificate Secret %s: %w", key, err)
			}
			return validateClusterCASecret(log, key, &ca)
		}

		log.Info("created cluster CA certificate", "namespace", key.Namespace, "name", key.Name)
		return nil
	}

	return validateClusterCASecret(log, key, &ca)
}

func validateClusterCASecret(log logr.Logger, key client.ObjectKey, ca *corev1.Secret) error {
	if !secrets.IsTLSSecretValid(ca) {
		return fmt.Errorf("cluster CA certificate in %s is invalid", key)
	}

	log.Info("found cluster CA certificate", "namespace", key.Namespace, "name", key.Name)
	return nil
}

// setupAnonymousReports sets up and starts the anonymous reporting and returns
// a cleanup function and an error.
// The caller is responsible to call the returned function - when the returned
// error is not nil - to stop the reports sending.
func setupAnonymousReports(
	ctx context.Context,
	restCfg *rest.Config,
	logger logr.Logger,
	metadata metadata.Info,
	cfg Config,
) (func(), error) {
	logger.Info("starting anonymous reports")

	// NOTE: this is needed to break the import cycle between telemetry and manager packages.
	tCfg := telemetry.Config{
		DataPlaneControllerEnabled:          cfg.DataPlaneControllerEnabled,
		DataPlaneBlueGreenControllerEnabled: cfg.DataPlaneBlueGreenControllerEnabled,
		ControlPlaneControllerEnabled:       cfg.ControlPlaneControllerEnabled,
		GatewayControllerEnabled:            cfg.GatewayControllerEnabled,
		KonnectControllerEnabled:            cfg.KonnectControllersEnabled,
		AIGatewayControllerEnabled:          cfg.AIGatewayControllerEnabled,
	}

	tMgr, err := telemetry.CreateManager(telemetry.SignalPing, restCfg, logger, metadata, tCfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create anonymous reports manager: %w", err)
	}

	if err := tMgr.Start(); err != nil {
		return nil, fmt.Errorf("anonymous reports failed to start: %w", err)
	}

	if err := tMgr.TriggerExecute(ctx, telemetry.SignalStart); err != nil {
		// We failed to send initial start signal with telemetry data.
		// Don't abort and return an error, just log an error and continue.
		logger.WithValues("error", err).
			Info("failed to send an initial telemetry start signal")
	}

	return tMgr.Stop, nil
}

// SecretCacheByObject returns the cache options the manager uses to only cache
// the Secrets whose selector label is set to "true" or "internal". It lets
// tests run a manager whose Secret cache is filtered as in production.
func SecretCacheByObject(selector string) (map[client.Object]cache.ByObject, error) {
	byObject := map[client.Object]cache.ByObject{}
	if err := setByObjectFor[corev1.Secret](selector, byObject); err != nil {
		return nil, err
	}
	return byObject, nil
}

func setByObjectFor[
	T corev1.Secret | corev1.ConfigMap,
	TPtr interface {
		*T
		client.Object
	},
](
	selector string,
	byObject map[client.Object]cache.ByObject,
) error {
	req, err := labels.NewRequirement(selector, selection.In, []string{mgrconfig.LabelValueForSelectorTrue, mgrconfig.LabelValueForSelectorInternal})
	if err != nil {
		return fmt.Errorf("failed to make label requirement for secrets: %w", err)
	}
	var t T
	var obj TPtr = &t
	byObject[obj] = cache.ByObject{
		Label: labels.NewSelector().Add(*req),
	}
	return nil
}

func getRestConfig(cfg Config, metadata metadata.Info) (*rest.Config, error) {
	var (
		restCfg *rest.Config
		err     error
	)
	if cfg.KubeconfigPath != "" {
		restCfg, err = clientcmd.BuildConfigFromFlags("", cfg.KubeconfigPath)
		if err != nil {
			return nil, fmt.Errorf("failed to build REST config from kubeconfig: %w", err)
		}
	} else {
		restCfg, err = ctrl.GetConfig()
		if err != nil {
			return nil, fmt.Errorf("failed to get REST config: %w", err)
		}
	}

	// Configure K8s client rate-limiting.
	restCfg.QPS = float32(cfg.APIServerQPS)
	restCfg.Burst = cfg.APIServerBurst
	restCfg.UserAgent = metadata.UserAgent()
	restCfg.Impersonate = rest.ImpersonationConfig{
		UserName: cfg.ServiceAccountToImpersonate,
	}
	return restCfg, nil
}
