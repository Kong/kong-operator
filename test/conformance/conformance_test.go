package conformance

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayv1beta1 "sigs.k8s.io/gateway-api/apis/v1beta1"
	"sigs.k8s.io/gateway-api/conformance"
	conformancev1 "sigs.k8s.io/gateway-api/conformance/apis/v1"
	conformanceconfig "sigs.k8s.io/gateway-api/conformance/utils/config"
	"sigs.k8s.io/gateway-api/conformance/utils/suite"
	"sigs.k8s.io/gateway-api/pkg/features"

	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/modules/manager/metadata"
	"github.com/kong/kong-operator/v2/pkg/consts"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
	testutils "github.com/kong/kong-operator/v2/pkg/utils/test"
	"github.com/kong/kong-operator/v2/pkg/vars"
	"github.com/kong/kong-operator/v2/test"
	"github.com/kong/kong-operator/v2/test/helpers"
	"github.com/kong/kong-operator/v2/test/helpers/kcfg"
)

func TestGatewayConformance(t *testing.T) {
	t.Parallel()

	cleanupResources := !test.SkipCleanup()
	if cleanupResources {
		t.Cleanup(func() {
			// NOTE: t.Context() is canceled before cleanup functions run (Go 1.24+),
			// so we use context.Background() here instead.
			ns := &corev1.Namespace{Name: conformanceInfraNamespace}
			err := clients.MgrClient.Delete(context.Background(), ns)
			if err != nil && !apierrors.IsNotFound(err) {
				require.NoError(t, err)
			}
		})
	}

	// Conformance tests are run for both available router flavours:
	// traditional_compatible and expressions.
	kongRouterFlavor := KongRouterFlavor(t)
	switch kongRouterFlavor {
	case consts.RouterFlavorTraditionalCompatible, consts.RouterFlavorExpressions:
	default:
		t.Fatalf("unsupported KongRouterFlavor: %s", kongRouterFlavor)
	}

	gwType := gatewayType(test.ConformanceGatewayType())
	switch gwType {
	case standardGateway, hybridGateway:
	default:
		t.Fatalf("unsupported KONG_TEST_CONFORMANCE_GATEWAY_TYPE: %s", gwType)
	}

	supportedFeatures, err := gatewayapipkg.GetSupportedFeatures(kongRouterFlavor, gwType == hybridGateway)
	require.NoError(t, err)

	// hybrid gateway does not support expressions router flavor since we do not support expression routes in KongRoute:
	// https://github.com/Kong/kong-operator/issues/2673
	if gwType == hybridGateway && kongRouterFlavor == consts.RouterFlavorExpressions {
		t.Skipf("hybrid gateway does not support expressions router flavor yet, skipping: https://github.com/Kong/kong-operator/issues/2673")
	}

	if gwType == hybridGateway && test.KonnectAccessToken() == "" {
		t.Fatal("hybrid gateway type requires KONG_TEST_KONNECT_ACCESS_TOKEN to be set")
	}

	shard, err := test.ConformanceShardFromEnv()
	require.NoError(t, err)

	skippedTests := skippedTestsForConfig(kongRouterFlavor, gwType, supportedFeatures, shard)
	runConformance(t, gwType, kongRouterFlavor, supportedFeatures, cleanupResources, skippedTests, shard)
}

const conformanceLooserTimeout = 180 * time.Second

func runConformance(
	t *testing.T,
	gwType gatewayType,
	kongRouterFlavor consts.RouterFlavor,
	supportedFeatures []features.FeatureName,
	cleanupResources bool,
	skipped []string,
	shard test.ConformanceShard,
) {
	t.Helper()
	ensureConformanceNamespace(ctx, t)
	helpers.CreateKongLicenseForTest(t, ctx, clients.MgrClient, "ko-conformance-license-")

	if cleanupResources {
		t.Cleanup(func() {
			require.NoError(t, waitForConformanceGatewaysToCleanup(ctx, clients.GatewayClient.GatewayV1(), t.Logf))
			if gwType == hybridGateway {
				require.NoError(t, waitForConformanceKonnectGatewayControlPlanesToCleanup(ctx, t.Logf))
			}
		})
	}

	t.Logf("using the following Kong router flavor for the conformance tests: %s", kongRouterFlavor)
	t.Log("creating GatewayConfiguration and GatewayClass for gateway conformance tests")

	gwconf := createGatewayConfiguration(ctx, t, kongRouterFlavor, gwType)
	gwc := createGatewayClass(ctx, t, gwconf)

	// There are no explicit conformance tests for GatewayClass, but we can
	// still run the conformance test suite setup to ensure that the
	// GatewayClass gets accepted.
	t.Logf("configuring the Gateway API (%s) conformance test suite", gwType)
	// mode encodes both the router flavor and the gateway deployment topology
	// (standard vs hybrid) so that reports for different topologies don't
	// collide on the same mode value in the gateway-api conformance table.
	mode := fmt.Sprintf("%s-%s", kongRouterFlavor, gwType)
	if shard.Enabled() {
		// Sharded runs only execute a subset of the suite, so give their
		// reports a distinct mode (and file name) instead of letting them
		// collide with the full-suite report for the same topology.
		mode = fmt.Sprintf("%s-shard-%d-of-%d", mode, shard.Index, shard.Total)
		t.Logf("running conformance test shard %s", shard)
	}
	md := metadata.Metadata()
	reportFileName := fmt.Sprintf("experimental-%s-%s-report.yaml", md.Release, mode)

	// Set looser timeouts to avoid flakiness.
	timeoutConfig := conformanceconfig.DefaultTimeoutConfig()
	timeoutConfig.GatewayStatusMustHaveListeners = conformanceLooserTimeout
	timeoutConfig.GatewayListenersMustHaveConditions = conformanceLooserTimeout
	timeoutConfig.HTTPRouteMustHaveCondition = conformanceLooserTimeout
	// Parallel tests create Gateways in the shared namespace, so a Gateway can
	// wait for other tests' Gateways to become Programmed within this deadline.
	timeoutConfig.LatestObservedGenerationSet = conformanceLooserTimeout
	// Since gateway-api v1.7.0 the suite deletes test resources with a bounded
	// wait (deleteAndWait). Gateways and the conformance namespaces themselves
	// terminate only after the operator drains their finalizers (DataPlane/
	// ControlPlane teardown, and in hybrid mode Konnect entity deletion), which
	// can exceed the 30s default under load.
	timeoutConfig.DeleteTimeout = conformanceLooserTimeout
	if gwType == hybridGateway {
		timeoutConfig.MaxTimeToConsistency = conformanceLooserTimeout
		// Allow stale Konnect configuration to drain from the data plane between tests.
		timeoutConfig.TestIsolation = 30 * time.Second
	}

	opts := conformance.DefaultOptions(t)
	// It takes default conformance suite configuration manifests from provided location.
	opts.ManifestFS = kcfg.GatewayAPIConformanceTestsFilesystemsWithManifests()
	opts.ReportOutputPath = "../../" + reportFileName
	opts.Implementation = conformancev1.Implementation{
		Organization: md.Organization,
		Project:      md.ProjectName,
		URL:          md.RepoURL,
		Version:      md.Release,
		Contact: []string{
			md.RepoURL + "/issues/new/choose",
		},
	}
	opts.Mode = mode
	opts.ConformanceProfiles = conformanceProfiles(gwType)
	opts.SupportedFeatures = supportedFeatures
	opts.SkipTests = skipped
	opts.CleanupBaseResources = cleanupResources
	opts.GatewayClassName = gwc.Name
	opts.Client = clients.MgrClient
	opts.TimeoutConfig = timeoutConfig
	opts.RestConfig.QPS = -1
	// The gateway-api helpers report a transient API error with t.Error, which
	// marks the whole test as failed even when every later poll succeeds. Retry
	// those errors instead of letting them reach the test.
	opts.RestConfig.WrapTransport = testutils.WithTransientConnectionRetries

	// Several tests reuse the same resource names, for example the
	// "reference-grant" HTTPRoute is created by both HTTPRouteInvalidReferenceGrant
	// and HTTPRouteReferenceGrant. A deleted resource can still be terminating
	// when a later same-named test applies its manifests, then vanish mid-test.
	// It returns immediately when nothing is terminating, so it costs effectively
	// nothing in the common case.
	opts.Hook = func(t *testing.T, _ suite.ConformanceTest, _ *suite.ConformanceTestSuite) {
		if t.Failed() {
			// The failure was reported when it happened, which can be long before
			// this hook runs and far above the final "--- FAIL" line. Say so, so
			// the reader does not search the cleanup logs for a cause.
			t.Log("test already marked failed before cleanup, see the earlier output of this test")
		}
		waitForConformanceResourcesCleanup(ctx, clients.MgrClient, t.Logf)
	}

	t.Log("running the Gateway API conformance test suite")
	conformance.RunConformanceWithOptions(t, opts)
}

func conformanceProfiles(_ gatewayType) []suite.ConformanceProfileName {
	return []suite.ConformanceProfileName{
		suite.GatewayHTTPConformanceProfileName,
		suite.GatewayGRPCConformanceProfileName,
		suite.GatewayTLSConformanceProfileName,
		suite.GatewayTCPConformanceProfileName,
		suite.GatewayUDPConformanceProfileName,
	}
}

// conformanceCleanupTimeout bounds how long the post-test Hook waits for
// terminating resources to disappear before giving up and letting the next test
// proceed anyway (so a stuck finalizer can't hang the whole suite).
const conformanceCleanupTimeout = 90 * time.Second

// waitForConformanceResourcesCleanup blocks until no HTTPRoute, GRPCRoute, TLSRoute,
// TCPRoute, UDPRoute, ReferenceGrant, Gateway, ListenerSet or DataPlane in any
// conformance namespace still has a deletion timestamp, i.e. the previous test's
// resources have been fully finalized and removed. Tests run concurrently and
// several reuse the same names, so letting resources fully drain prevents a
// later test from racing a still-finalizing object. Gateways, ListenerSets and
// DataPlanes are the expensive teardown case: hitting the cleanup timeout can
// leave their DataPlane/ControlPlane pods running into the next test. In the
// common case nothing is terminating and this returns right away. On timeout it
// logs and returns without failing.
func waitForConformanceResourcesCleanup(ctx context.Context, cl client.Client, logf func(string, ...any)) {
	waitCtx, cancel := context.WithTimeout(ctx, conformanceCleanupTimeout)
	defer cancel()

	isConformanceNS := func(ns string) bool { return strings.HasPrefix(ns, conformanceNamespacePrefix) }

	err := wait.PollUntilContextCancel(waitCtx, 200*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		var httpRoutes gatewayv1.HTTPRouteList
		if err := cl.List(ctx, &httpRoutes); err != nil {
			// Treat transient list errors as "not ready yet" and keep polling
			// until the context deadline.
			return false, nil //nolint:nilerr
		}
		for i := range httpRoutes.Items {
			if r := &httpRoutes.Items[i]; isConformanceNS(r.Namespace) && r.DeletionTimestamp != nil {
				logf("waiting for HTTPRoute %s/%s to finish terminating before next test", r.Namespace, r.Name)
				return false, nil
			}
		}

		var grpcRoutes gatewayv1.GRPCRouteList
		if err := cl.List(ctx, &grpcRoutes); err != nil {
			return false, nil //nolint:nilerr
		}
		for i := range grpcRoutes.Items {
			if r := &grpcRoutes.Items[i]; isConformanceNS(r.Namespace) && r.DeletionTimestamp != nil {
				logf("waiting for GRPCRoute %s/%s to finish terminating before next test", r.Namespace, r.Name)
				return false, nil
			}
		}

		var tlsRoutes gatewayv1.TLSRouteList
		if err := cl.List(ctx, &tlsRoutes); err != nil {
			return false, nil //nolint:nilerr
		}
		for i := range tlsRoutes.Items {
			if r := &tlsRoutes.Items[i]; isConformanceNS(r.Namespace) && r.DeletionTimestamp != nil {
				logf("waiting for TLSRoute %s/%s to finish terminating before next test", r.Namespace, r.Name)
				return false, nil
			}
		}

		var tcpRoutes gatewayv1.TCPRouteList
		if err := cl.List(ctx, &tcpRoutes); err != nil {
			return false, nil //nolint:nilerr
		}
		for i := range tcpRoutes.Items {
			if r := &tcpRoutes.Items[i]; isConformanceNS(r.Namespace) && r.DeletionTimestamp != nil {
				logf("waiting for TCPRoute %s/%s to finish terminating before next test", r.Namespace, r.Name)
				return false, nil
			}
		}

		var udpRoutes gatewayv1.UDPRouteList
		if err := cl.List(ctx, &udpRoutes); err != nil {
			return false, nil //nolint:nilerr
		}
		for i := range udpRoutes.Items {
			if r := &udpRoutes.Items[i]; isConformanceNS(r.Namespace) && r.DeletionTimestamp != nil {
				logf("waiting for UDPRoute %s/%s to finish terminating before next test", r.Namespace, r.Name)
				return false, nil
			}
		}

		var grants gatewayv1beta1.ReferenceGrantList
		if err := cl.List(ctx, &grants); err != nil {
			return false, nil //nolint:nilerr
		}
		for i := range grants.Items {
			if g := &grants.Items[i]; isConformanceNS(g.Namespace) && g.DeletionTimestamp != nil {
				logf("waiting for ReferenceGrant %s/%s to finish terminating before next test", g.Namespace, g.Name)
				return false, nil
			}
		}

		var gateways gatewayv1.GatewayList
		if err := cl.List(ctx, &gateways); err != nil {
			return false, nil //nolint:nilerr
		}
		for i := range gateways.Items {
			if g := &gateways.Items[i]; isConformanceNS(g.Namespace) && g.DeletionTimestamp != nil {
				logf("waiting for Gateway %s/%s to finish terminating before next test", g.Namespace, g.Name)
				return false, nil
			}
		}

		var listenerSets gatewayv1.ListenerSetList
		if err := cl.List(ctx, &listenerSets); err != nil {
			if !apimeta.IsNoMatchError(err) {
				return false, nil //nolint:nilerr
			}
		} else {
			for i := range listenerSets.Items {
				if s := &listenerSets.Items[i]; isConformanceNS(s.Namespace) && s.DeletionTimestamp != nil {
					logf("waiting for ListenerSet %s/%s to finish terminating before next test", s.Namespace, s.Name)
					return false, nil
				}
			}
		}

		var dataPlanes operatorv1beta1.DataPlaneList
		if err := cl.List(ctx, &dataPlanes); err != nil {
			return false, nil //nolint:nilerr
		}
		for i := range dataPlanes.Items {
			if d := &dataPlanes.Items[i]; isConformanceNS(d.Namespace) && d.DeletionTimestamp != nil {
				logf("waiting for DataPlane %s/%s to finish terminating before next test", d.Namespace, d.Name)
				return false, nil
			}
		}
		return true, nil
	})
	if err != nil {
		logf("timed out after %s waiting for conformance routes, ReferenceGrants, Gateways, ListenerSets and DataPlanes (including GRPCRoutes) to be cleaned up; proceeding anyway", conformanceCleanupTimeout)
	}
}

type gatewayType string

const (
	standardGateway gatewayType = "standard"
	hybridGateway   gatewayType = "hybrid"
)

func ensureConformanceNamespace(ctx context.Context, t *testing.T) {
	t.Helper()

	nsKey := types.NamespacedName{Name: conformanceInfraNamespace}
	ns := &corev1.Namespace{}
	err := clients.MgrClient.Get(ctx, nsKey, ns)
	if err != nil && !apierrors.IsNotFound(err) {
		require.NoError(t, err)
	}
	if apierrors.IsNotFound(err) {
		testNamespace := corev1.Namespace{
			Name: conformanceInfraNamespace,
		}
		err := clients.MgrClient.Create(ctx, &testNamespace)
		if err != nil && !apierrors.IsAlreadyExists(err) {
			require.NoError(t, err)
		}
		return
	}

	if ns.DeletionTimestamp != nil {
		t.Logf("namespace %s is terminating, waiting for deletion", conformanceInfraNamespace)
		err = wait.PollUntilContextTimeout(ctx, 2*time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
			err := clients.MgrClient.Get(ctx, nsKey, &corev1.Namespace{})
			if apierrors.IsNotFound(err) {
				return true, nil
			}
			if err != nil {
				return false, err
			}
			return false, nil
		})
		require.NoError(t, err)

		testNamespace := corev1.Namespace{
			Name: conformanceInfraNamespace,
		}
		err = clients.MgrClient.Create(ctx, &testNamespace)
		if err != nil && !apierrors.IsAlreadyExists(err) {
			require.NoError(t, err)
		}
	}
}

func createGatewayConfiguration(
	ctx context.Context, t *testing.T, kongRouterFlavor consts.RouterFlavor, gatewayType gatewayType,
) *operatorv2beta1.GatewayConfiguration {
	gwconf := operatorv2beta1.GatewayConfiguration{
		GenerateName: "ko-gwconf-conformance-",
		Namespace:    conformanceInfraNamespace,
		Spec: operatorv2beta1.GatewayConfigurationSpec{
			DataPlaneOptions: &operatorv2beta1.GatewayConfigDataPlaneOptions{
				Deployment: operatorv2beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv2beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:  consts.DataPlaneProxyContainerName,
										Image: test.DataPlaneImage(),
										ReadinessProbe: &corev1.Probe{
											InitialDelaySeconds: 1,
											PeriodSeconds:       1,
										},
										Resources: corev1.ResourceRequirements{
											Requests: corev1.ResourceList{
												corev1.ResourceCPU:    resource.MustParse("10m"),
												corev1.ResourceMemory: resource.MustParse("128Mi"),
											},
											Limits: corev1.ResourceList{
												corev1.ResourceCPU:    resource.MustParse("2000m"),
												corev1.ResourceMemory: resource.MustParse("2048Mi"),
											},
										},
										Env: []corev1.EnvVar{
											{
												Name:  "KONG_ROUTER_FLAVOR",
												Value: string(kongRouterFlavor),
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	if gatewayType == hybridGateway {
		t.Log("configuring GatewayConfiguration with Konnect access token - Hybrid Gateway")

		// Konnect applies hybrid data plane configuration asynchronously, and
		// Kong Gateway nginx workers can briefly disagree about the router
		// state while a new config version is rolled out: one worker already
		// serves a newly added route while another still serves the previous
		// config without it. HTTPRouteWeight sends 500 concurrent requests with
		// a fixed retry budget (10 rounds) right after the route converges on
		// some workers, so the split shows up as a mix of 200s and 404s and
		// exhausts the budget. Run the conformance data plane with a single
		// worker so that once the response gate succeeds every request uses
		// the same router.
		// See https://github.com/Kong/kong-operator/issues/5859 and
		// https://github.com/kubernetes-sigs/gateway-api/issues/5451.
		//
		// TODO: remove this override and restore the default worker count once
		// the gateway-api fix for the HTTP/gRPC weight checks
		// (https://github.com/kubernetes-sigs/gateway-api/pull/5456) is merged
		// and backported to the v1.7.x line, and the gateway-api dependency
		// used by this repository is upgraded to a release that includes it.
		proxyContainer := &gwconf.Spec.DataPlaneOptions.Deployment.PodTemplateSpec.Spec.Containers[0]
		proxyContainer.Env = append(proxyContainer.Env, corev1.EnvVar{
			Name:  "KONG_NGINX_WORKER_PROCESSES",
			Value: "1",
		})

		kapi := konnectv1alpha1.KonnectAPIAuthConfiguration{
			GenerateName: "api-auth-config-",
			Namespace:    conformanceInfraNamespace,
			Spec: konnectv1alpha1.KonnectAPIAuthConfigurationSpec{
				Type:      konnectv1alpha1.KonnectAPIAuthTypeToken,
				Token:     test.KonnectAccessToken(),
				ServerURL: test.KonnectServerURL(),
			},
		}
		require.NoError(t, clients.MgrClient.Create(ctx, &kapi))
		t.Cleanup(func() {
			require.NoError(t, deleteIgnoringNotFound(ctx, clients.MgrClient, &kapi))
		})

		gwconf.Spec.Konnect = &operatorv2beta1.KonnectOptions{
			APIAuthConfigurationRef: &v1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef{
				Name: kapi.Name,
			},
		}
	} else {
		t.Log("deploying GatewayConfiguration as a standard (non-hybrid) Gateway")
	}

	require.NoError(t, clients.MgrClient.Create(ctx, &gwconf))
	t.Cleanup(func() {
		require.NoError(t, deleteIgnoringNotFound(ctx, clients.MgrClient, &gwconf))
	})
	return &gwconf
}

// deleteIgnoringNotFound deletes obj and treats "not found" as success. Since
// gateway-api v1.7.0 the conformance suite teardown deletes (and waits for) the
// base manifests' gateway-conformance-infra Namespace, which takes every
// namespaced resource with it before these cleanups run.
func deleteIgnoringNotFound(ctx context.Context, cl client.Client, obj client.Object) error {
	if err := cl.Delete(ctx, obj); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

func createGatewayClass(ctx context.Context, t *testing.T, gwconf *operatorv2beta1.GatewayConfiguration) *gatewayv1.GatewayClass {
	gwc := &gatewayv1.GatewayClass{
		GenerateName: "ko-gwclass-conformance-",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
			ParametersRef: &gatewayv1.ParametersReference{
				Group:     "gateway-operator.konghq.com",
				Kind:      "GatewayConfiguration",
				Name:      gwconf.Name,
				Namespace: new(gwtypes.Namespace(gwconf.Namespace)),
			},
		},
	}
	require.NoError(t, clients.MgrClient.Create(ctx, gwc))
	t.Cleanup(func() {
		require.NoError(t, clients.MgrClient.Delete(ctx, gwc))
	})

	return gwc
}
