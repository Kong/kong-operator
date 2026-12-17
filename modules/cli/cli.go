package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	konnectserver "github.com/kong/kong-operator/v2/controller/konnect/server"
	ingressmgrconfig "github.com/kong/kong-operator/v2/ingress-controller/pkg/manager/config"
	validationconsts "github.com/kong/kong-operator/v2/ingress-controller/pkg/validation/consts"
	"github.com/kong/kong-operator/v2/modules/manager"
	mgrconfig "github.com/kong/kong-operator/v2/modules/manager/config"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/metadata"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	"github.com/kong/kong-operator/v2/pkg/platform"
)

const deprecationPrefix = "WARN: DEPRECATED (it has no effect): "

// New returns a new CLI.
func New(m metadata.Info) *CLI {
	flagSet := flag.NewFlagSet("", flag.ExitOnError)

	cfg := manager.Config{
		// set default values for MetricsAccessFilter
		MetricsAccessFilter: manager.MetricsAccessFilterOff,
	}
	var deferCfg flagsForFurtherEvaluation

	flagSet.BoolVar(&cfg.ValidateImages, "validate-images", true, "Validate the images set in ControlPlane and DataPlane specifications.")
	flagSet.Var(newValidatedValue(&cfg.LoggingMode, logging.NewMode, withDefault(logging.ProductionMode)), "logging-mode", "Logging mode to use. Possible values: production, development.")

	flagSet.BoolVar(&cfg.AnonymousReports, "anonymous-reports", true, "Send anonymized usage data to help improve Kong.")
	flagSet.StringVar(&cfg.APIServerHost, "apiserver-host", "", "The Kubernetes API server URL. If not set, the operator will use cluster config discovery.")
	flagSet.IntVar(&cfg.APIServerQPS, "apiserver-qps", 100, "The Kubernetes API RateLimiter maximum queries per second.")
	flagSet.IntVar(&cfg.APIServerBurst, "apiserver-burst", 300, "The Kubernetes API RateLimiter maximum burst queries per second.")
	flagSet.StringVar(&cfg.KubeconfigPath, "kubeconfig", "", "Path to the kubeconfig file.")

	flagSet.StringVar(&cfg.SecretLabelSelector, "secret-label-selector", mgrconfig.DefaultSecretLabelSelector, `Limits the secrets ingested to those having this label set to "true". If empty, all secrets are ingested.`)
	flagSet.StringVar(&cfg.ConfigMapLabelSelector, "config-map-label-selector", mgrconfig.DefaultConfigMapLabelSelector, `Limits the configmaps ingested to those having this label set to "true". If empty, all config maps are ingested.`)

	flagSet.StringVar(&cfg.MetricsAddr, "metrics-bind-address", ":8080", "The address the metric endpoint binds to.")
	flagSet.Var(&cfg.MetricsAccessFilter, "metrics-access-filter", "Specifies the filter access function to be used for accessing the metrics endpoint (possible values: off, rbac). Default is off.")
	flagSet.StringVar(&cfg.ProbeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flagSet.BoolVar(&deferCfg.DisableLeaderElection, "no-leader-election", false,
		"Disable leader election for controller manager. Disabling this will not ensure there is only one active controller manager.")
	flagSet.DurationVar(&cfg.LeaderElectionLeaseDuration, "leader-election-lease-duration", mgrconfig.DefaultLeaderElectionLeaseDuration, "The duration that non-leader candidates will wait to force acquire leadership.")
	flagSet.DurationVar(&cfg.LeaderElectionRenewDeadline, "leader-election-renew-deadline", mgrconfig.DefaultLeaderElectionRenewDeadline, "The duration that the acting leader will retry refreshing leadership before giving up.")
	flagSet.DurationVar(&cfg.LeaderElectionRetryPeriod, "leader-election-retry-period", mgrconfig.DefaultLeaderElectionRetryPeriod, "The duration between retries of leader election actions.")
	flagSet.BoolVar(&cfg.EnforceConfig, "enforce-config", true,
		"Enforce the configuration on the generated cluster resources. If set to false, the operator will only enforce the configuration when the owner resource spec changes.")

	flagSet.StringVar(&cfg.ControllerName, "controller-name", "", "Custom controller name, required only in multi-tenant setups.")
	flagSet.StringVar(&cfg.ClusterCASecretName, "cluster-ca-secret", "kong-operator-ca", "Specifies the Secret name that contains the cluster CA certificate.")
	flagSet.StringVar(&deferCfg.ClusterCASecretNamespace, "cluster-ca-secret-namespace", "", "Specifies the namespace of the Secret that contains the cluster CA certificate.")

	flagSet.DurationVar(&cfg.CacheSyncTimeout, "cache-sync-timeout", 0, "Sets the time limit for syncing controller caches. Defaults to the controller-runtime value if set to `0`.")
	flagSet.StringVar(&cfg.ClusterDomain, "cluster-domain", ingressmgrconfig.DefaultClusterDomain, "The cluster domain. This is used e.g. in generating addresses for upstream services.")
	flagSet.BoolVar(&cfg.FQDNModeEnabled, "enable-fqdn-mode", ingressmgrconfig.DefaultFQDNModeEnabled, "Enable FQDN mode for the operator. FQDNMode indicates whether to use FQDN endpoints for service discovery.")
	flagSet.Var(newValidatedValue(&cfg.IPFamily, ipfamily.New, withDefault(ipfamily.Auto)), "ip-family", "IP family of the cluster, used e.g. to decide which IP family (or families) DataPlanes' Kong listens bind to. Possible values: auto, ipv4, ipv6, dual. When 'auto' (default), the operator detects the cluster's IP family at startup and exits with an error if detection fails.")
	flagSet.Var(newValidatedValue(&cfg.Platform, platform.New, withDefault(platform.Auto)), "platform", "Platform flavor the operator runs on, deciding whether admission assigns the container user and group of hardened containers (as OpenShift does through SecurityContextConstraints, rejecting a pinned user). Possible values: auto, openshift, kubernetes. When 'auto' (default), the operator detects the cluster at startup and exits with an error if detection fails.")
	flagSet.DurationVar(&cfg.CacheSyncPeriod, "cache-sync-period", 0, "Sets the minimum frequency for reconciling watched resources. Defaults to the controller-runtime value if unspecified or set to 0s.")
	flagSet.BoolVar(&cfg.HybridEndpointSlicePriorityEnabled, "enable-hybrid-gateway-endpointslice-priority", true, "Reconcile Hybrid Gateway routes affected by an EndpointSlice change before other queued routes.")
	flagSet.BoolVar(&cfg.ReadYourOwnWritesConsistencyEnabled, "enable-read-your-own-writes-consistency", true, "Make cached reads wait until the cache has observed the operator's own preceding writes. Disable only if the cache does not watch every object the operator writes to.")
	flagSet.BoolVar(&cfg.EmitKubernetesEvents, "emit-kubernetes-events", ingressmgrconfig.DefaultEmitKubernetesEvents, "Emit Kubernetes events for successful configuration applies, translation failures and configuration apply failures on managed objects.")
	flagSet.Var(newValidatedValue(&cfg.WatchNamespaces, manager.NewWatchNamespaces), "watch-namespaces", "Comma-separated list of namespaces to watch. If empty (default), all namespaces are watched.")

	// controllers for standard APIs and features
	flagSet.BoolVar(&cfg.GatewayControllerEnabled, "enable-controller-gateway", true, "Enable the Gateway controller.")
	flagSet.BoolVar(&cfg.ControlPlaneControllerEnabled, "enable-controller-controlplane", true, "Enable the ControlPlane controller.")
	flagSet.BoolVar(&cfg.DataPlaneControllerEnabled, "enable-controller-dataplane", true, "Enable the DataPlane controller.")
	flagSet.BoolVar(&cfg.DataPlaneBlueGreenControllerEnabled, "enable-controller-dataplane-bluegreen", true, "Enable the DataPlane BlueGreen controller. Mutually exclusive with DataPlane controller.")
	flagSet.BoolVar(&cfg.ControlPlaneExtensionsControllerEnabled, "enable-controller-controlplaneextensions", true, "Enable the ControlPlane extensions controller.")

	// controllers for ControlPlane
	flagSet.BoolVar(&cfg.ControlPlaneConfigurationDumpEnabled, "enable-controlplane-config-dump", false, "Enable the server to dump generated Kong configuration from ControlPlanes. Only effective when ControlPlane controller is enabled.")
	flagSet.StringVar(&cfg.ControlPlaneConfigurationDumpAddr, "controlplane-config-dump-bind-address", manager.DefaultControlPlaneConfigurationDumpAddr, "The address where server dumps ControlPlane configuration. Only enabled when 'enable-controlplane-config-dump' is true.")

	// controllers for specialized APIs and features
	flagSet.BoolVar(&cfg.AIGatewayControllerEnabled, "enable-controller-aigateway", false, "Enable the AIGateway (v1) controller. (Deprecated: Use Konnect AI Gateway instead: Set enable-controller-konnect and enable-controller-aigatewaydataplane to true).")
	flagSet.BoolVar(&cfg.KongPluginInstallationControllerEnabled, "enable-controller-kongplugininstallation", false, "Enable the KongPluginInstallation controller.")
	flagSet.BoolVar(&cfg.GatewayAPIExperimentalEnabled, "enable-gateway-api-experimental", false, "Enable the Gateway API experimental features (currently has no effect).")

	// controllers for Konnect APIs
	flagSet.BoolVar(&cfg.KonnectControllersEnabled, "enable-controller-konnect", false, "Enable the Konnect controllers.")

	// controllers for Event Gateway APIs
	flagSet.BoolVar(&cfg.KEGDataPlaneControllerEnabled, "enable-controller-kegdataplane", false, "Enable the KEG (Kong Event Gateway) DataPlane controller.")
	flagSet.BoolVar(&cfg.OnPremEventGatewayControllerEnabled, "enable-controller-onpremeventgateway", false, "Enable the on-prem Event Gateway controller (alpha), pushing the configuration of the OnPremEventGateways to gw-admin. The KEG DataPlanes of an OnPremEventGateway need it.")

	// controller for gw-admin, the on-prem control plane of the data planes that do not use Konnect
	flagSet.BoolVar(&cfg.GWAdminControllerEnabled, "enable-controller-gwadmin", false, "Enable the GWAdmin controller, deploying gw-admin and managing its certificates.")
	flagSet.DurationVar(&cfg.GWAdminCATTL, "gwadmin-ca-ttl", consts.GWAdminCATTL, "Validity of the certificate authorities created for a GWAdmin, renewed once two thirds of it have elapsed (e.g. '87600h'). At least 1h.")
	flagSet.DurationVar(&cfg.GWAdminCertTTL, "gwadmin-cert-ttl", consts.GWAdminLeafTTL, "Validity of the certificates issued for a GWAdmin, renewed once two thirds of it have elapsed, and capped at the expiry of their certificate authority (e.g. '2160h'). At least 10m, and at most gwadmin-ca-ttl.")

	// controllers for AI Gateway APIs
	flagSet.BoolVar(&cfg.AIGatewayDataPlaneControllerEnabled, "enable-controller-aigatewaydataplane", false, "Enable the AI Gateway DataPlane controller.")
	flagSet.BoolVar(&cfg.OnPremAIGatewayControllerEnabled, "enable-controller-onpremaigateway", false, "Enable the on-prem AI Gateway (control plane) controller.")

	// feature gates
	flagSet.Var(newValidatedValue(&cfg.FeatureGates, manager.NewFeatureGates, withDefault(manager.FeatureGates{})), "feature-gates", "Comma-separated list of feature gates to enable. Valid values: mcp-server.")
	flagSet.DurationVar(&cfg.KonnectSyncPeriod, "konnect-sync-period", consts.DefaultKonnectSyncPeriod, "Sync period for Konnect entities. Must be greater than 0. After a successful reconciliation of Konnect entities the controller will wait this duration before enforcing configuration on Konnect once again.")
	flagSet.StringVar(&cfg.KonnectSyncHashKeySecretName, "konnect-sync-hash-key-secret", consts.DefaultKonnectSyncHashKeySecretName, "Name of the Secret, in the operator namespace, holding the key used to compute keyed HMAC-SHA256 hashes of secret-bearing Konnect entities persisted in their status. The operator creates the Secret when it does not exist.")
	flagSet.DurationVar(&cfg.KonnectRequestTimeout, "konnect-request-timeout", consts.DefaultKonnectRequestTimeout, "Timeout for Konnect API requests.")
	flagSet.Int64Var(&cfg.KonnectListPageSize, "konnect-list-page-size", consts.DefaultKonnectListPageSize, fmt.Sprintf("Page size requested when listing Konnect entities to find the Konnect entity of an object, e.g. one whose Konnect ID was lost or that is deleted without one. Must be between 1 and %d. Only lower it if Konnect rejects the default: a lower value means more requests.", consts.MaxKonnectListPageSize))
	flagSet.Var(newValidatedValue(&cfg.KonnectServerURLDomains, konnectserver.NewDomains, withDefault(konnectserver.DefaultDomains)), "konnect-server-url-domains", "Comma-separated list of domains a KonnectAPIAuthConfiguration serverURL host must belong to. A host outside the list is refused and reported with an APIAuthValid=False condition. Must not be empty: a deployment that needs another domain adds it here. Default: konghq.com,konghq.tech.")
	flagSet.UintVar(&cfg.KonnectControllerMaxConcurrentReconciles, "konnect-controller-max-concurrent-reconciles", consts.DefaultMaxConcurrentReconcilesKonnect, "Deprecated: Please use '--max-concurrent-reconciles-konnect-controller' instead.")
	flagSet.UintVar(&cfg.MaxConcurrentReconcilesKonnect, "max-concurrent-reconciles-konnect-controller", consts.DefaultMaxConcurrentReconcilesKonnect, "Maximum number of concurrent reconciles for Konnect controllers.")
	flagSet.UintVar(&cfg.MaxConcurrentReconcilesDataPlane, "max-concurrent-reconciles-dataplane-controller", consts.DefaultMaxConcurrentReconcilesDataPlane, "Maximum number of concurrent reconciles for DataPlane controllers.")
	flagSet.UintVar(&cfg.MaxConcurrentReconcilesControlPlane, "max-concurrent-reconciles-controlplane-controller", consts.DefaultMaxConcurrentReconcilesControlPlane, "Maximum number of concurrent reconciles for ControlPlane controllers.")
	flagSet.UintVar(&cfg.MaxConcurrentReconcilesGateway, "max-concurrent-reconciles-gateway-controller", consts.DefaultMaxConcurrentReconcilesGateway, "Maximum number of concurrent reconciles for Gateway controllers.")
	flagSet.UintVar(&cfg.MaxConcurrentReconcilesHybridRoute, "max-concurrent-reconciles-hybrid-route-controller", consts.DefaultMaxConcurrentReconcilesHybridRoute, "Maximum number of concurrent reconciles for each Hybrid Gateway route controller (HTTPRoute, GRPCRoute, TLSRoute, TCPRoute and UDPRoute). Routes with the same backend share generated Kong entities. Increase this value only after you test it with your routes.")

	flagSet.DurationVar(&cfg.CertTTL, "cert-ttl", consts.DefaultCertTTL, "Time-to-live for certificates issued by the operator (specify it in hours in a format like '87600h').")
	flagSet.DurationVar(&cfg.CertExpirationMargin, "cert-expiration-margin", consts.DefaultCertExpirationMargin, "Duration before certificate expiration at which the operator will trigger certificate renewal (specify it in hours in a format like '168h'). Must be lower than cert-ttl.")

	flagSet.BoolVar(&deferCfg.Version, "version", false, "Print version information.")

	// webhook and validation options
	flagSet.BoolVar(&cfg.ConversionWebhookEnabled, "enable-conversion-webhook", true, "Enable the conversion webhook.")
	flagSet.BoolVar(&cfg.ValidatingWebhookEnabled, "enable-validating-webhook", true, "Enable the validating webhook.")
	flagSet.StringVar(&cfg.ValidatingWebhookCertDir, "validating-webhook-cert-dir", validationconsts.DefaultAdmissionWebhookCertDir, "Directory that holds the validating webhook's TLS certificate (tls.crt) and key (tls.key).")

	// Deprecated flags retained for printing warning messages.
	flagSet.Var(&DiscardFlagValue{}, "cluster-ca-key-type", deprecationPrefix+"Type of the key used for the cluster CA certificate (possible values: ecdsa, rsa). Default: ecdsa.")
	flagSet.IntVar(new(int), "cluster-ca-key-size", mgrconfig.DefaultClusterCAKeySize, deprecationPrefix+"Size (in bits) of the key used for the cluster CA certificate. Only used for RSA keys.")

	loggerOpts := new(*manager.DefaultConfig().LoggerOpts)
	loggerOpts.BindFlags(flagSet)

	return &CLI{
		flagSet:         flagSet,
		cfg:             &cfg,
		loggerOpts:      loggerOpts,
		deferFlagValues: &deferCfg,
		metadata:        m,
	}
}

func validateKonnectListPageSize(size int64) error {
	if size < 1 || size > consts.MaxKonnectListPageSize {
		return fmt.Errorf("must be between 1 and %d", consts.MaxKonnectListPageSize)
	}
	return nil
}

func validateKonnectSyncPeriod(duration time.Duration) error {
	if duration <= 0 {
		return fmt.Errorf("must be greater than 0")
	}
	return nil
}

// validateGWAdminTTLs checks --gwadmin-ca-ttl and --gwadmin-cert-ttl.
func validateGWAdminTTLs(caTTL, certTTL time.Duration) error {
	switch {
	case caTTL < consts.GWAdminMinCATTL:
		return fmt.Errorf("--gwadmin-ca-ttl (%s) must be at least %s", caTTL, consts.GWAdminMinCATTL)
	case certTTL < consts.GWAdminMinCertTTL:
		return fmt.Errorf("--gwadmin-cert-ttl (%s) must be at least %s", certTTL, consts.GWAdminMinCertTTL)
	case certTTL > caTTL:
		return fmt.Errorf("--gwadmin-cert-ttl (%s) must not exceed --gwadmin-ca-ttl (%s)", certTTL, caTTL)
	}
	return nil
}

// DiscardFlagValue is a [flag.Value] implementation that discards any value set to it.
// Use for deprecated flags that are deprecated.
type DiscardFlagValue struct{}

// Set fulfill interface.
func (DiscardFlagValue) Set(_ string) error {
	return nil
}

func (DiscardFlagValue) String() string {
	return ""
}

// CLI represents command line interface for the operator.
type CLI struct {
	flagSet    *flag.FlagSet
	loggerOpts *zap.Options

	// deferFlagValues contains values of flags that require additional
	// logic after parsing flagSet to determine desired configuration.
	deferFlagValues *flagsForFurtherEvaluation
	cfg             *manager.Config

	metadata metadata.Info
}

type flagsForFurtherEvaluation struct {
	DisableLeaderElection    bool
	ClusterCASecretNamespace string
	Version                  bool
}

const (
	envDeprecatedVarFlagPrefix = "GATEWAY_OPERATOR_"
	envVarFlagPrefix           = "KONG_OPERATOR_"
)

// setFlagFromEnvVar looks for the env var name corresponding to `f`: if the env val is found its value is set
// to the flag. In case of error it panics.
func setFlagFromEnvVar(f *flag.Flag) {
	envVarFlagName := strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))

	envKey := envVarFlagPrefix + envVarFlagName
	deprecatedEnvKey := envDeprecatedVarFlagPrefix + envVarFlagName
	for _, k := range []string{deprecatedEnvKey, envKey} {
		if envValue, envSet := os.LookupEnv(k); envSet {
			if envVarFlagName == "CLUSTER_CA_KEY_TYPE" || envVarFlagName == "CLUSTER_CA_KEY_SIZE" {
				fmt.Printf(deprecationPrefix+"environment variable %s", k)
			}
			if strings.HasPrefix(f.Usage, envDeprecatedVarFlagPrefix) {
				fmt.Printf("WARN: %q env variable is deprecated, please use %q instead\n", deprecatedEnvKey, envKey)
			}
			if err := f.Value.Set(envValue); err != nil {
				panic(fmt.Errorf("environment binding failed for variable %s: %w", envKey, err))
			}
		}
	}
}

// bindEnvVarsToFlags, for each flag defined on `cmd` (local or parent persistent), looks up the corresponding environment
// variable and (if the flag is unset) takes that environment variable value as the flag value.
func (c *CLI) bindEnvVarsToFlags() (err error) {
	// setFlagFromEnvVar panics: that way we can recover and extract the variable name that failed.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()

	c.flagSet.VisitAll(setFlagFromEnvVar)

	return err
}

// Metadata returns the metadata for the controller manager.
func (c *CLI) Metadata() metadata.Info {
	return c.metadata
}

// Parse parses flag definitions from the argument list, which should not include the command name.
// Must be called after all additional flags in the FlagSet() are defined and before flags are accessed
// by the program. It returns config for controller manager.
func (c *CLI) Parse(arguments []string) manager.Config {
	// Flags take precedence over environment variables,
	// so we bind env vars first then parse arguments to override the values from flags.
	if err := c.bindEnvVarsToFlags(); err != nil {
		fmt.Println(err.Error())
		os.Exit(1)
	}

	if err := c.flagSet.Parse(arguments); err != nil {
		fmt.Println(err.Error())
		os.Exit(1)
	}
	if err := validateKonnectSyncPeriod(c.cfg.KonnectSyncPeriod); err != nil {
		fmt.Printf("invalid value for --konnect-sync-period: %v\n", err)
		os.Exit(1)
	}
	if err := validateKonnectListPageSize(c.cfg.KonnectListPageSize); err != nil {
		fmt.Printf("invalid value for --konnect-list-page-size: %v\n", err)
		os.Exit(1)
	}

	if c.deferFlagValues.Version {
		type Version struct {
			Release string `json:"release"`
			Repo    string `json:"repo"`
			Commit  string `json:"commit"`
		}
		out, err := json.Marshal(Version{
			Release: c.metadata.Release,
			Repo:    c.metadata.Repo,
			Commit:  c.metadata.Commit,
		})
		if err != nil {
			fmt.Printf("ERROR: failed to print version information: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("%s\n", out)
		os.Exit(0)
	}

	leaderElection := manager.DefaultConfig().LeaderElection
	if c.deferFlagValues.DisableLeaderElection {
		leaderElection = false
	}

	controllerNamespace := os.Getenv("POD_NAMESPACE")
	if controllerNamespace == "" {
		controllerNamespace = manager.DefaultConfig().ControllerNamespace
	}

	clusterCASecretNamespace := c.deferFlagValues.ClusterCASecretNamespace
	if clusterCASecretNamespace == "" {
		if controllerNamespace == "" {
			fmt.Println("WARN: -cluster-ca-secret-namespace unset and POD_NAMESPACE env is empty. Please provide namespace for cluster CA secret")
			os.Exit(1)
		} else {
			// If the flag has not been provided then fall back to POD_NAMESPACE env which
			// is normally provided in k8s environment.
			clusterCASecretNamespace = controllerNamespace
		}
	}

	c.cfg.LeaderElection = leaderElection
	c.cfg.ControllerNamespace = controllerNamespace
	c.cfg.ClusterCASecretNamespace = clusterCASecretNamespace
	// An explicitly empty value (e.g. an empty environment variable) means
	// "unset": fall back to the default instead of failing at startup with an
	// error that would not name the flag.
	if c.cfg.ValidatingWebhookCertDir == "" {
		c.cfg.ValidatingWebhookCertDir = validationconsts.DefaultAdmissionWebhookCertDir
	}
	if c.cfg.KonnectSyncHashKeySecretName == "" {
		c.cfg.KonnectSyncHashKeySecretName = consts.DefaultKonnectSyncHashKeySecretName
	}
	c.cfg.LoggerOpts = logging.SetupLogEncoder(c.cfg.LoggingMode, c.loggerOpts)
	c.cfg.LeaderElectionNamespace = controllerNamespace

	// TODO: https://github.com/Kong/kong-operator/issues/2768
	if c.cfg.KonnectControllerMaxConcurrentReconciles != consts.DefaultMaxConcurrentReconcilesKonnect {
		if c.cfg.MaxConcurrentReconcilesKonnect != consts.DefaultMaxConcurrentReconcilesKonnect {
			fmt.Println("ERROR: both --konnect-controller-max-concurrent-reconciles and --max-concurrent-reconciles-konnect-controller have been set. Please use only --max-concurrent-reconciles-konnect-controller.")
			os.Exit(1)
		}

		fmt.Println("WARN: --konnect-controller-max-concurrent-reconciles is deprecated, please use --max-concurrent-reconciles-konnect-controller instead")
		c.cfg.MaxConcurrentReconcilesKonnect = c.cfg.KonnectControllerMaxConcurrentReconciles
	}

	if c.cfg.CertExpirationMargin >= c.cfg.CertTTL {
		fmt.Printf("ERROR: --cert-expiration-margin (%s) must be lower than --cert-ttl (%s)\n", c.cfg.CertExpirationMargin, c.cfg.CertTTL)
		os.Exit(1)
	}

	if err := validateGWAdminTTLs(c.cfg.GWAdminCATTL, c.cfg.GWAdminCertTTL); err != nil {
		fmt.Printf("ERROR: %s\n", err)
		os.Exit(1)
	}

	return *c.cfg
}

// FlagSet returns bare underlying flagset of the cli. It can be used to generate
// documentation for CLI or to register additional flags. They will be parsed by
// Parse() method. Caller needs to take care of values set by flags added to this
// flagset.
func (c *CLI) FlagSet() *flag.FlagSet {
	return c.flagSet
}
