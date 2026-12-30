package cli

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/stretchr/testify/require"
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

func TestSetFlagFromEnvVar(t *testing.T) {
	testCases := []struct {
		name     string
		flagName string

		flagVal           int
		expectedVal       int
		envVars           map[string]string
		shouldFail        bool
		skipCheckingValue bool
		expectedOutput    string
	}{
		{
			name:     "set val from env var",
			flagName: "test-env-var",
			flagVal:  100,
			envVars: map[string]string{
				"KONG_OPERATOR_TEST_ENV_VAR": "200",
			},
			expectedVal: 200,
		},
		{
			name:     "set val from deprecated env var",
			flagName: "test-depenv-var",
			flagVal:  100,
			envVars: map[string]string{
				"GATEWAY_OPERATOR_TEST_DEPENV_VAR": "200",
			},
			expectedVal: 200,
		},
		{
			name:     "ignore val from deprecated env var when newer one exists",
			flagName: "test-depenv-var-ignore",
			flagVal:  100,
			envVars: map[string]string{
				"GATEWAY_OPERATOR_TEST_DEPENV_VAR_IGNORE": "200",
				"KONG_OPERATOR_TEST_DEPENV_VAR_IGNORE":    "300",
			},
			expectedVal: 300,
		},
		{
			name:     "panic on set with wrong val",
			flagName: "test-panic-on-set",
			envVars: map[string]string{
				"KONG_OPERATOR_TEST_PANIC_ON_SET": "fail",
			},
			shouldFail: true,
		},
		{
			name:     "panic on set with wrong val in deprecated env var",
			flagName: "test-panic-on-set-deprecated-var",
			envVars: map[string]string{
				"GATEWAY_OPERATOR_TEST_PANIC_ON_SET_DEPRECATED_VAR": "panic",
			},
			shouldFail: true,
		},
		{
			name:        "no env var set keeps default value",
			flagName:    "test-flag",
			flagVal:     100,
			expectedVal: 100,
		},
		{
			name:              "deprecated CLUSTER_CA_KEY_SIZE with current prefix",
			flagName:          "cluster-ca-key-size",
			expectedOutput:    "WARN: DEPRECATED (it has no effect): environment variable KONG_OPERATOR_CLUSTER_CA_KEY_SIZE",
			skipCheckingValue: true,
			envVars: map[string]string{
				"KONG_OPERATOR_CLUSTER_CA_KEY_SIZE": "2048",
			},
		},
		{
			name:              "deprecated CLUSTER_CA_KEY_SIZE with deprecated prefix",
			flagName:          "cluster-ca-key-size",
			expectedOutput:    "WARN: DEPRECATED (it has no effect): environment variable GATEWAY_OPERATOR_CLUSTER_CA_KEY_SIZE",
			skipCheckingValue: true,
			envVars: map[string]string{
				"GATEWAY_OPERATOR_CLUSTER_CA_KEY_SIZE": "4096",
			},
		},
	}

	for _, tC := range testCases {
		t.Run(tC.name, func(t *testing.T) {
			for k, v := range tC.envVars {
				t.Setenv(k, v)
			}
			defer func() {
				if r := recover(); r != nil {
					if !tC.shouldFail {
						require.FailNow(t, fmt.Sprintf("test case failed but it shouldn't: %v", r))
					}
				}
			}()
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			val := fs.Int(tC.flagName, tC.flagVal, "")

			oldStdout := os.Stdout
			r, w, _ := os.Pipe()
			os.Stdout = w
			var panicErr any
			func() {
				defer func() {
					panicErr = recover()
				}()
				setFlagFromEnvVar(fs.Lookup(tC.flagName))
			}()
			w.Close()
			os.Stdout = oldStdout
			var buf bytes.Buffer
			_, err := io.Copy(&buf, r)
			require.NoError(t, err)
			output := buf.String()

			if tC.shouldFail {
				require.NotNil(t, panicErr, "test case should have panicked but didn't")
			} else {
				require.Nil(t, panicErr, "test case should not have panicked: %v", panicErr)
			}

			require.Equal(t, tC.expectedOutput, output)

			if !tC.shouldFail && !tC.skipCheckingValue {
				require.Equal(t, tC.expectedVal, *val)
			}
		})
	}
}

func TestValidateGWAdminTTLs(t *testing.T) {
	require.NoError(t, validateGWAdminTTLs(consts.GWAdminCATTL, consts.GWAdminLeafTTL))
	require.NoError(t, validateGWAdminTTLs(time.Hour, 10*time.Minute))
	require.EqualError(t, validateGWAdminTTLs(59*time.Minute, 10*time.Minute), "--gwadmin-ca-ttl (59m0s) must be at least 1h0m0s")
	require.EqualError(t, validateGWAdminTTLs(time.Hour, 5*time.Minute), "--gwadmin-cert-ttl (5m0s) must be at least 10m0s")
	require.EqualError(t, validateGWAdminTTLs(time.Hour, 2*time.Hour), "--gwadmin-cert-ttl (2h0m0s) must not exceed --gwadmin-ca-ttl (1h0m0s)")
}

func TestValidateKonnectSyncPeriod(t *testing.T) {
	require.NoError(t, validateKonnectSyncPeriod(30*time.Second))

	for _, value := range []time.Duration{0, -time.Second} {
		t.Run(value.String(), func(t *testing.T) {
			require.EqualError(t, validateKonnectSyncPeriod(value), "must be greater than 0")
		})
	}
}

func TestValidateKonnectListPageSize(t *testing.T) {
	for _, value := range []int64{1, 50, consts.MaxKonnectListPageSize} {
		require.NoError(t, validateKonnectListPageSize(value), "size %d", value)
	}
	for _, value := range []int64{0, -1, consts.MaxKonnectListPageSize + 1} {
		require.EqualError(t, validateKonnectListPageSize(value), "must be between 1 and 100", "size %d", value)
	}
}

func TestParse(t *testing.T) {
	testCases := []struct {
		name        string
		args        []string
		expectedCfg func() manager.Config
		envVars     map[string]string
	}{
		{
			name:        "no command line arguments, no environment variables",
			args:        []string{},
			expectedCfg: expectedDefaultCfg,
		},
		{
			name: "many command line arguments, one environment variable",
			args: []string{"--no-leader-election"},
			envVars: map[string]string{
				"WEBHOOK_CERT_DIR": "/tmp/foo",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.LeaderElection = false
				return cfg
			},
		},
		{
			name: "no command line arguments, logging mode is set to development, anonymous reports off",
			args: []string{},
			envVars: map[string]string{
				"POD_NAMESPACE":                   "test",
				"KONG_OPERATOR_LOGGING_MODE":      "development",
				"KONG_OPERATOR_ANONYMOUS_REPORTS": "false",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.LeaderElectionNamespace = "test"
				cfg.ClusterCASecretNamespace = "test"
				cfg.ControllerNamespace = "test"
				// All the below config changes are the result of KONG_OPERATOR_LOGGING_MODE=development.
				cfg.LoggingMode = logging.DevelopmentMode
				loggerOpts := manager.DefaultConfig().LoggerOpts
				loggerOpts.Development = true
				cfg.LoggerOpts = logging.SetupLogEncoder(logging.DevelopmentMode, loggerOpts)
				cfg.AnonymousReports = false
				cfg.EmitKubernetesEvents = true
				return cfg
			},
		},
		{
			name: "command line arguments takes precedence over environment variables",
			args: []string{
				"--metrics-bind-address=:18080",
			},
			envVars: map[string]string{
				"KONG_OPERATOR_METRICS_BIND_ADDRESS":      ":28080",
				"KONG_OPERATOR_HEALTH_PROBE_BIND_ADDRESS": ":28081",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.MetricsAddr = ":18080" // values from cli args takes precedence
				cfg.ProbeAddr = ":28081"   // env var is present but no cli args is given, use the value from env var
				return cfg
			},
		},
		{
			name: "metrics access filter argument is set",
			args: []string{
				"--metrics-access-filter=rbac",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.MetricsAccessFilter = "rbac"
				return cfg
			},
		},
		{
			name: "validating webhook cert dir: cli argument takes precedence over environment variable",
			args: []string{
				"--validating-webhook-cert-dir=/tmp/arg-dir",
			},
			envVars: map[string]string{
				"KONG_OPERATOR_VALIDATING_WEBHOOK_CERT_DIR": "/tmp/env-dir",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.ValidatingWebhookCertDir = "/tmp/arg-dir"
				return cfg
			},
		},
		{
			name: "konnect sync hash key secret: set via environment variable",
			args: []string{},
			envVars: map[string]string{
				"KONG_OPERATOR_KONNECT_SYNC_HASH_KEY_SECRET": "custom-sync-hash-key",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.KonnectSyncHashKeySecretName = "custom-sync-hash-key"
				return cfg
			},
		},
		{
			name: "konnect sync hash key secret: empty environment variable falls back to the default",
			args: []string{},
			envVars: map[string]string{
				"KONG_OPERATOR_KONNECT_SYNC_HASH_KEY_SECRET": "",
			},
			expectedCfg: expectedDefaultCfg,
		},
		{
			name: "validating webhook cert dir: empty environment variable falls back to the default",
			args: []string{},
			envVars: map[string]string{
				"KONG_OPERATOR_VALIDATING_WEBHOOK_CERT_DIR": "",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				return cfg
			},
		},
		{
			name: "platform argument is set to openshift",
			args: []string{
				"--platform=openshift",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.Platform = platform.Openshift
				return cfg
			},
		},
		{
			name: "cluster domain argument is set",
			args: []string{
				"--cluster-domain=foo.bar",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.ClusterDomain = "foo.bar"
				return cfg
			},
		},
		{
			name: "--emit-kubernetes-events argument is set to false",
			args: []string{
				"--emit-kubernetes-events=false",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.EmitKubernetesEvents = false
				return cfg
			},
		},
		{
			name: "--enable-read-your-own-writes-consistency argument is set to false",
			args: []string{
				"--enable-read-your-own-writes-consistency=false",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.ReadYourOwnWritesConsistencyEnabled = false
				return cfg
			},
		},
		{
			name: "deprecated env vars are honored",
			envVars: map[string]string{
				"GATEWAY_OPERATOR_ANONYMOUS_REPORTS":         "false",
				"GATEWAY_OPERATOR_HEALTH_PROBE_BIND_ADDRESS": ":8090",
				"GATEWAY_OPERATOR_APISERVER_BURST":           "500",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.AnonymousReports = false
				cfg.ProbeAddr = ":8090"
				cfg.APIServerBurst = 500
				return cfg
			},
		},
		{
			name: "newer env vars take precedence over deprecated ones",
			envVars: map[string]string{
				"KONG_OPERATOR_APISERVER_BURST":    "200",
				"GATEWAY_OPERATOR_APISERVER_BURST": "100",
				"GATEWAY_OPERATOR_APISERVER_QPS":   "80",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.APIServerBurst = 200
				cfg.APIServerQPS = 80
				return cfg
			},
		},
		{
			name: "max concurrent reconciles env vars are set",
			envVars: map[string]string{
				"KONG_OPERATOR_MAX_CONCURRENT_RECONCILES_DATAPLANE_CONTROLLER":    "8",
				"KONG_OPERATOR_MAX_CONCURRENT_RECONCILES_CONTROLPLANE_CONTROLLER": "10",
				"KONG_OPERATOR_MAX_CONCURRENT_RECONCILES_GATEWAY_CONTROLLER":      "12",
				"KONG_OPERATOR_KONNECT_CONTROLLER_MAX_CONCURRENT_RECONCILES":      "16",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.MaxConcurrentReconcilesDataPlane = 8
				cfg.MaxConcurrentReconcilesControlPlane = 10
				cfg.MaxConcurrentReconcilesGateway = 12
				cfg.MaxConcurrentReconcilesKonnect = 16
				cfg.KonnectControllerMaxConcurrentReconciles = 16
				return cfg
			},
		},
		{
			name: "max concurrent reconciles env vars are set using new flag",
			envVars: map[string]string{
				"KONG_OPERATOR_MAX_CONCURRENT_RECONCILES_DATAPLANE_CONTROLLER":    "8",
				"KONG_OPERATOR_MAX_CONCURRENT_RECONCILES_CONTROLPLANE_CONTROLLER": "10",
				"KONG_OPERATOR_MAX_CONCURRENT_RECONCILES_GATEWAY_CONTROLLER":      "12",
				"KONG_OPERATOR_MAX_CONCURRENT_RECONCILES_KONNECT_CONTROLLER":      "16",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.MaxConcurrentReconcilesDataPlane = 8
				cfg.MaxConcurrentReconcilesControlPlane = 10
				cfg.MaxConcurrentReconcilesGateway = 12
				cfg.MaxConcurrentReconcilesKonnect = 16
				cfg.KonnectControllerMaxConcurrentReconciles = 8 // default
				return cfg
			},
		},
		{
			name: "max concurrent reconciles env var for hybrid route controllers is set",
			envVars: map[string]string{
				"KONG_OPERATOR_MAX_CONCURRENT_RECONCILES_HYBRID_ROUTE_CONTROLLER": "4",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.MaxConcurrentReconcilesHybridRoute = 4
				return cfg
			},
		},
		{
			name: "leader election env vars are set",
			envVars: map[string]string{
				"KONG_OPERATOR_LEADER_ELECTION_LEASE_DURATION": "20s",
				"KONG_OPERATOR_LEADER_ELECTION_RENEW_DEADLINE": "15s",
				"KONG_OPERATOR_LEADER_ELECTION_RETRY_PERIOD":   "5s",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.LeaderElectionLeaseDuration = 20 * time.Second
				cfg.LeaderElectionRenewDeadline = 15 * time.Second
				cfg.LeaderElectionRetryPeriod = 5 * time.Second
				return cfg
			},
		},
		{
			name: "konnect api request timeout env vars are set",
			envVars: map[string]string{
				"KONG_OPERATOR_KONNECT_REQUEST_TIMEOUT": "20s",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.KonnectRequestTimeout = 20 * time.Second
				return cfg
			},
		},
		{
			name: "konnect list page size env var is set",
			envVars: map[string]string{
				"KONG_OPERATOR_KONNECT_LIST_PAGE_SIZE": "50",
			},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.KonnectListPageSize = 50
				return cfg
			},
		},
		{
			name: "konnect list page size flag is set",
			args: []string{"--konnect-list-page-size=20"},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.KonnectListPageSize = 20
				return cfg
			},
		},
		{
			name: "server URL domains from the flag",
			args: []string{"--konnect-server-url-domains=konghq.com,example.com"},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.KonnectServerURLDomains = konnectserver.Domains{"konghq.com", "example.com"}
				return cfg
			},
		},
		{
			name: "server URL domains use the default list",
			args: []string{},
			expectedCfg: func() manager.Config {
				cfg := expectedDefaultCfg()
				cfg.KonnectServerURLDomains = konnectserver.DefaultDomains
				return cfg
			},
		},
	}

	for _, tC := range testCases {
		t.Run(tC.name, func(t *testing.T) {
			for k, v := range tC.envVars {
				t.Setenv(k, v)
			}
			cli := New(metadata.Metadata())

			cfg := cli.Parse(tC.args)
			require.Empty(t, cmp.Diff(
				tC.expectedCfg(), cfg,
				// Those fields contain functions that are not comparable in Go.
				cmpopts.IgnoreFields(manager.Config{}, "LoggerOpts.EncoderConfigOptions", "LoggerOpts.TimeEncoder")),
			)
		})
	}
}

func expectedDefaultCfg() manager.Config {
	return manager.Config{
		MetricsAddr:                              ":8080",
		MetricsAccessFilter:                      "off",
		ProbeAddr:                                ":8081",
		LeaderElection:                           true,
		LeaderElectionNamespace:                  "kong-system",
		LeaderElectionLeaseDuration:              mgrconfig.DefaultLeaderElectionLeaseDuration,
		LeaderElectionRenewDeadline:              mgrconfig.DefaultLeaderElectionRenewDeadline,
		LeaderElectionRetryPeriod:                mgrconfig.DefaultLeaderElectionRetryPeriod,
		LoggingMode:                              logging.ProductionMode,
		ValidateImages:                           true,
		EnforceConfig:                            true,
		ControllerName:                           "",
		ControllerNamespace:                      "kong-system",
		AnonymousReports:                         true,
		APIServerHost:                            "",
		APIServerQPS:                             100,
		APIServerBurst:                           300,
		KubeconfigPath:                           "",
		SecretLabelSelector:                      mgrconfig.DefaultSecretLabelSelector,
		ConfigMapLabelSelector:                   mgrconfig.DefaultConfigMapLabelSelector,
		ClusterCASecretName:                      "kong-operator-ca",
		ClusterCASecretNamespace:                 "kong-system",
		GatewayControllerEnabled:                 true,
		ControlPlaneControllerEnabled:            true,
		DataPlaneControllerEnabled:               true,
		DataPlaneBlueGreenControllerEnabled:      true,
		ControlPlaneConfigurationDumpEnabled:     false,
		ControlPlaneConfigurationDumpAddr:        ":10256",
		ControlPlaneExtensionsControllerEnabled:  true,
		KonnectControllersEnabled:                false,
		KEGDataPlaneControllerEnabled:            false,
		OnPremEventGatewayControllerEnabled:      false,
		FeatureGates:                             manager.FeatureGates{},
		KonnectSyncPeriod:                        consts.DefaultKonnectSyncPeriod,
		KonnectSyncHashKeySecretName:             consts.DefaultKonnectSyncHashKeySecretName,
		KonnectRequestTimeout:                    consts.DefaultKonnectRequestTimeout,
		KonnectListPageSize:                      consts.DefaultKonnectListPageSize,
		KonnectServerURLDomains:                  konnectserver.DefaultDomains,
		KongPluginInstallationControllerEnabled:  false,
		LoggerOpts:                               &zap.Options{},
		MaxConcurrentReconcilesKonnect:           consts.DefaultMaxConcurrentReconcilesKonnect,
		KonnectControllerMaxConcurrentReconciles: consts.DefaultMaxConcurrentReconcilesKonnect,
		MaxConcurrentReconcilesDataPlane:         consts.DefaultMaxConcurrentReconcilesDataPlane,
		MaxConcurrentReconcilesControlPlane:      consts.DefaultMaxConcurrentReconcilesControlPlane,
		MaxConcurrentReconcilesGateway:           consts.DefaultMaxConcurrentReconcilesGateway,
		MaxConcurrentReconcilesHybridRoute:       consts.DefaultMaxConcurrentReconcilesHybridRoute,
		ClusterDomain:                            ingressmgrconfig.DefaultClusterDomain,
		EmitKubernetesEvents:                     true,
		IPFamily:                                 ipfamily.Auto,
		ConversionWebhookEnabled:                 true,
		ValidatingWebhookEnabled:                 true,
		ValidatingWebhookCertDir:                 validationconsts.DefaultAdmissionWebhookCertDir,
		Platform:                                 platform.Auto,
		FQDNModeEnabled:                          false,
		CertTTL:                                  consts.DefaultCertTTL,
		CertExpirationMargin:                     consts.DefaultCertExpirationMargin,
		GWAdminCATTL:                             consts.GWAdminCATTL,
		GWAdminCertTTL:                           consts.GWAdminLeafTTL,
		ReadYourOwnWritesConsistencyEnabled:      true,
		HybridEndpointSlicePriorityEnabled:       true,
	}
}
