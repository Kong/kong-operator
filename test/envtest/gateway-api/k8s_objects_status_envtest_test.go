package gatewayapi

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	managercfg "github.com/kong/kong-operator/v2/ingress-controller/pkg/manager/config"
	"github.com/kong/kong-operator/v2/ingress-controller/test/util/builder"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/create"
	"github.com/kong/kong-operator/v2/test/helpers/asserts"
)

func TestHTTPRouteReconciliation_DoesNotBlockSyncLoopWhenStatusQueueBufferIsExceeded(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scheme := envtest.Scheme(t, envtest.WithGatewayAPI)
	envcfg, _ := envtest.Setup(t, ctx, scheme, envtest.WithInstallGatewayCRDs(true))
	ctrlClient := envtest.NewControllerClient(t, scheme, envcfg)

	gw, _ := create.Gateway(ctx, t, ctrlClient)
	envtest.RunManager(ctx, t, envcfg,
		envtest.AdminAPIOptFns(),
		envtest.WithPublishService(gw.Namespace),
		envtest.WithGatewayAPIControllers(),
		func(cfg *managercfg.Config) {
			// Enable status updates and change the queue's buffer size to 0 to
			// ensure that the status update notifications do not block the
			// sync loop despite the fact that the status update queue is full.
			// This is a regression test for https://github.com/Kong/kubernetes-ingress-controller/issues/4260.
			// The test will timeout if the sync loop blocks (effectively manager.Run does not return after canceling context).
			cfg.UpdateStatus = true
			cfg.UpdateStatusQueueBufferSize = 0
		})

	backendService := corev1.Service{
		Namespace: gw.Namespace,
		Name:      "backend-svc",
		Spec: corev1.ServiceSpec{
			Ports: builder.NewServicePort().
				WithName("http").
				WithProtocol(corev1.ProtocolTCP).
				WithPort(80).
				IntoSlice(),
		},
	}
	require.NoError(t, ctrlClient.Create(ctx, &backendService))
	t.Cleanup(func() { _ = ctrlClient.Delete(ctx, &backendService) })

	httpRoute := gwtypes.HTTPRoute{
		Namespace:    gw.Namespace,
		GenerateName: "httproute-",
		Spec: gwtypes.HTTPRouteSpec{
			CommonRouteSpec: gwtypes.CommonRouteSpec{
				ParentRefs: []gwtypes.ParentReference{{
					Name: gwtypes.ObjectName(gw.Name),
				}},
			},
			Rules: []gwtypes.HTTPRouteRule{{
				Matches: builder.NewHTTPRouteMatch().
					WithPathPrefix("/path").
					ToSlice(),
				BackendRefs: builder.NewHTTPBackendRef(backendService.Name).
					WithPort(80).
					ToSlice(),
			}},
		},
	}
	require.NoError(t, ctrlClient.Create(ctx, &httpRoute))
	t.Cleanup(func() { _ = ctrlClient.Delete(ctx, &httpRoute) })

	require.Eventually(t, httpRouteGetsProgrammed(ctx, t, ctrlClient, httpRoute),
		time.Second*10, time.Millisecond*50)
}

func httpRouteGetsProgrammed(ctx context.Context, t *testing.T, cl client.Client, httpRoute gwtypes.HTTPRoute) func() bool {
	return func() bool {
		if err := cl.Get(ctx, client.ObjectKeyFromObject(&httpRoute), &httpRoute); err != nil {
			t.Logf("Failed to get httpRoute: %v", err)
			return false
		}
		if len(httpRoute.Status.Parents) == 0 {
			t.Logf("no gateway parent in httpRoute status")
			return false
		}
		programmed, ok := lo.Find(httpRoute.Status.Parents[0].Conditions, func(c metav1.Condition) bool {
			return c.Type == string(gwtypes.GatewayConditionProgrammed)
		})
		if !ok {
			t.Logf("no programmed condition in httpRoute status")
			return false
		}
		if programmed.Status != metav1.ConditionTrue {
			t.Logf("programmed condition is not true")
			return false
		}
		return true
	}
}

func Test_WatchNamespaces(t *testing.T) {
	t.Parallel()

	const (
		waitTime = 10 * time.Second
		tickTime = 100 * time.Millisecond
	)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scheme := envtest.Scheme(t, envtest.WithGatewayAPI)
	envcfg, _ := envtest.Setup(t, ctx, scheme, envtest.WithInstallGatewayCRDs(true))
	ctrlClient := envtest.NewControllerClient(t, scheme, envcfg)
	gw, _ := create.Gateway(ctx, t, ctrlClient)
	hidden := envtest.CreateNamespace(ctx, t, ctrlClient)
	envtest.RunManager(ctx, t, envcfg,
		envtest.AdminAPIOptFns(),
		envtest.WithPublishService(gw.Namespace),
		envtest.WithGatewayAPIControllers(),
		func(cfg *managercfg.Config) {
			// Enable status updates and change the queue's buffer size to 0 to
			// ensure that the status update notifications do not block the
			// sync loop despite the fact that the status update queue is full.
			// This is a regression test for https://github.com/Kong/kubernetes-ingress-controller/issues/4260.
			// The test will timeout if the sync loop blocks (effectively manager.Run does not return after canceling context).
			cfg.UpdateStatus = true
			cfg.UpdateStatusQueueBufferSize = 0
			// hidden is excluded
			cfg.WatchNamespaces = []string{gw.Namespace}
		})

	backendService := &corev1.Service{
		Namespace: gw.Namespace,
		Name:      "backend-svc",
		Spec: corev1.ServiceSpec{
			Ports: builder.NewServicePort().
				WithName("http").
				WithProtocol(corev1.ProtocolTCP).
				WithPort(80).
				IntoSlice(),
		},
	}

	hiddenService := backendService.DeepCopy()
	hiddenService.Namespace = hidden.Name

	require.NoError(t, ctrlClient.Create(ctx, backendService))
	require.NoError(t, ctrlClient.Create(ctx, hiddenService))

	httpRoute := &gwtypes.HTTPRoute{
		Namespace: gw.Namespace,
		Name:      uuid.NewString(),
		Spec: gwtypes.HTTPRouteSpec{
			CommonRouteSpec: gwtypes.CommonRouteSpec{
				ParentRefs: []gwtypes.ParentReference{{
					Name: gwtypes.ObjectName(gw.Name),
				}},
			},
			Rules: []gwtypes.HTTPRouteRule{{
				Matches: builder.NewHTTPRouteMatch().
					WithPathPrefix("/path").
					ToSlice(),
				BackendRefs: builder.NewHTTPBackendRef(backendService.Name).
					WithPort(80).
					ToSlice(),
			}},
		},
	}

	hiddenRoute := httpRoute.DeepCopy()
	hiddenRoute.Namespace = hidden.Name
	hiddenNN := client.ObjectKeyFromObject(hiddenRoute)

	require.NoError(t, ctrlClient.Create(ctx, httpRoute))
	require.NoError(t, ctrlClient.Create(ctx, hiddenRoute))

	require.Eventually(t, httpRouteGetsProgrammed(ctx, t, ctrlClient, *httpRoute),
		waitTime, tickTime)

	asserts.Never(t, func(ctx context.Context) bool {
		if err := ctrlClient.Get(ctx, hiddenNN, hiddenRoute); err != nil {
			t.Logf("failed to get hidden httpRoute: %v", err)
			return false
		}
		if len(hiddenRoute.Status.Parents) != 0 {
			t.Logf("gateway parent assigned to ignored namespace HTTPRoute")
			return true
		}
		return false
	}, waitTime, tickTime)
}
