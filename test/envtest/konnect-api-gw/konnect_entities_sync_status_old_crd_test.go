package konnectapigw

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/konnect"
	"github.com/kong/kong-operator/v2/controller/konnect/ops"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/consts"
	"github.com/kong/kong-operator/v2/test/helpers/asserts"
	"github.com/kong/kong-operator/v2/test/helpers/deploy"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

// TestKongServiceSyncStatusWithoutCRDField verifies the operator against a
// KongService CRD that predates status.sync, as after an operator upgrade
// without a CRD upgrade. The API server prunes status.sync, so:
//   - the operator keeps the sync state in its in-memory tracker and skips
//     unchanged periodic updates without a PUT;
//   - it does not retry the pruned status write on every reconcile;
//   - after a restart, it sends the entity to Konnect once, because no
//     persisted state can be verified, and then skips it again.
func TestKongServiceSyncStatusWithoutCRDField(t *testing.T) {
	t.Parallel()
	ctx, cancel := envtest.Context(t, t.Context())
	defer cancel()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))

	clusterClient := envtest.NewControllerClient(t, scheme.Get(), cfg)
	seed := client.NewNamespacedClient(clusterClient, ns.Name)

	removeStatusSyncFromCRD(t, ctx, clusterClient, "kongservices.configuration.konghq.com")

	const (
		serviceID = "service-sync-status-old-crd"
		host      = "example.com"
		// syncPeriod is short so that the observation windows below span
		// many periodic reconciles.
		syncPeriod = 500 * time.Millisecond
		// versionTTL makes every periodic reconcile read the expected config
		// version, so the number of version reads shows that the guard ran.
		versionTTL = 100 * time.Millisecond
		// observeFor is how long the tests check that nothing is written.
		observeFor = 5 * time.Second
	)

	apiAuth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, seed)
	cp := deploy.KonnectGatewayControlPlaneWithID(t, ctx, seed, apiAuth)
	svc := deploy.KongService(t, ctx, seed,
		deploy.WithKonnectNamespacedRefControlPlaneRef(cp),
		func(obj client.Object) {
			obj.(*configurationv1alpha1.KongService).Spec.Host = host
		},
	)
	envtest.UpdateKongServiceStatusWithProgrammed(t, ctx, seed, svc, serviceID, cp.GetKonnectID())
	svcKey := k8stypes.NamespacedName{Name: svc.Name, Namespace: ns.Name}

	// The API server swaps the schema asynchronously: wait until it prunes
	// status.sync before the operator starts.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var probe configurationv1alpha1.KongService
		if !assert.NoError(c, seed.Get(ctx, svcKey, &probe)) {
			return
		}
		probe.Status.Sync = &configurationv1alpha1.SyncStatus{HashVersion: ops.SyncHashVersion}
		if !assert.NoError(c, seed.Status().Update(ctx, &probe, client.DryRunAll)) {
			return
		}
		assert.Nil(c, probe.Status.Sync, "the API server must prune status.sync")
	}, consts.WaitTime, consts.TickTime)

	// Count the status writes of the operator for this KongService, and how
	// many there were when the entity was last sent to Konnect.
	var statusWrites, statusWritesAtUpsert atomic.Int64

	factory := sdkmocks.NewMockSDKFactory(t)
	connector := &fakeKonnectServiceConnector{
		onUpsert: func() { statusWritesAtUpsert.Store(statusWrites.Load()) },
	}
	connector.expect(t, factory.SDK)
	var versionReads atomic.Int64
	factory.SDK.DPNodesSDK.EXPECT().
		GetExpectedConfigVersion(mock.Anything, cp.GetKonnectID()).
		RunAndReturn(func(context.Context, string, ...sdkkonnectops.Option) (*sdkkonnectops.GetExpectedConfigVersionResponse, error) {
			versionReads.Add(1)
			return &sdkkonnectops.GetExpectedConfigVersionResponse{
				GetExpectedConfigVersionResponse: &sdkkonnectcomp.GetExpectedConfigVersionResponse{
					ExpectedConfigVersion: "1",
				},
			}, nil
		}).
		Maybe()

	statusPath := "/apis/" + configurationv1alpha1.GroupVersion.String() +
		"/namespaces/" + ns.Name + "/kongservices/" + svc.Name + "/status"
	mgrCfg := rest.CopyConfig(cfg)
	mgrCfg.Wrap(func(rt http.RoundTripper) http.RoundTripper {
		return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			if (req.Method == http.MethodPatch || req.Method == http.MethodPut) && req.URL.Path == statusPath {
				statusWrites.Add(1)
			}
			return rt.RoundTrip(req)
		})
	})

	startManager := func(t *testing.T) {
		t.Helper()
		mgrCtx, mgrCancel := context.WithCancel(ctx)
		mgr, logs := envtest.NewManager(t, mgrCtx, mgrCfg, scheme.Get())
		envtest.StartReconcilers(mgrCtx, t, mgr, logs,
			konnect.NewKonnectEntityReconciler(
				factory, logging.DevelopmentMode, mgr.GetClient(),
				konnect.WithKonnectEntitySyncPeriod[configurationv1alpha1.KongService](syncPeriod),
				konnect.WithMetricRecorder[configurationv1alpha1.KongService](&metricsmocks.MockRecorder{}),
				konnect.WithConfigVersionTracker[configurationv1alpha1.KongService](
					ops.NewConfigVersionTracker(versionTTL, consts.KonnectInfiniteSyncTime),
				),
			),
		)
		// Registered after StartReconcilers so it runs first and lets the
		// manager's cleanup wait for a clean shutdown.
		t.Cleanup(mgrCancel)
	}

	// waitForSentOnce waits until the operator sent the entity to Konnect once
	// more than upsertsBefore and wrote the status that follows the PUT. The
	// operator may write the status before the PUT too, e.g. its conditions:
	// only a write after the PUT counts.
	waitForSentOnce := func(t *testing.T, upsertsBefore int) {
		t.Helper()
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			_, upserts := connector.calls()
			assert.Equal(c, upsertsBefore+1, upserts, "the entity must be sent to Konnect once")
			assert.Greater(c, statusWrites.Load(), statusWritesAtUpsert.Load(), "the status that follows the PUT must be written")
		}, consts.WaitTime, consts.TickTime)

		var got configurationv1alpha1.KongService
		require.NoError(t, seed.Get(ctx, svcKey, &got))
		require.Nil(t, got.GetSyncStatus(), "the API server must prune status.sync written after the PUT")
	}

	// assertSkipsWithoutWrites checks that periodic reconciles keep running
	// without a PUT, a GET, or a status write.
	assertSkipsWithoutWrites := func(t *testing.T) {
		t.Helper()
		getsBefore, upsertsBefore := connector.calls()
		statusWritesBefore := statusWrites.Load()
		versionReadsBefore := versionReads.Load()

		asserts.Never(t, func(context.Context) bool {
			gets, upserts := connector.calls()
			return gets != getsBefore || upserts != upsertsBefore || statusWrites.Load() != statusWritesBefore
		}, observeFor, consts.TickTime, "an unchanged entity must not be sent, verified, or have its status written")

		// The guard reads the expected config version on each periodic reconcile
		// after versionTTL. Several reads show that the reconciles skipped the
		// entity, rather than not running at all.
		assert.GreaterOrEqual(t, versionReads.Load()-versionReadsBefore, int64(3),
			"periodic reconciles must keep reading the expected config version")
	}

	t.Run("first reconcile sends the entity once and keeps the sync state in memory", func(t *testing.T) {
		startManager(t)
		waitForSentOnce(t, 0)
		assertSkipsWithoutWrites(t)
	})

	t.Run("restart sends the entity once more, then skips it again", func(t *testing.T) {
		_, upsertsBefore := connector.calls()

		startManager(t)
		waitForSentOnce(t, upsertsBefore)
		assertSkipsWithoutWrites(t)
	})
}

// removeStatusSyncFromCRD removes status.sync from every version of the
// schema of the named CRD, as in a CRD that predates the field.
func removeStatusSyncFromCRD(t *testing.T, ctx context.Context, cl client.Client, name string) {
	t.Helper()

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var crd apiextensionsv1.CustomResourceDefinition
		if !assert.NoError(c, cl.Get(ctx, client.ObjectKey{Name: name}, &crd)) {
			return
		}
		removed := 0
		for i := range crd.Spec.Versions {
			v := &crd.Spec.Versions[i]
			if v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
				continue
			}
			status, ok := v.Schema.OpenAPIV3Schema.Properties["status"]
			if !ok {
				continue
			}
			if _, ok := status.Properties["sync"]; !ok {
				continue
			}
			delete(status.Properties, "sync")
			v.Schema.OpenAPIV3Schema.Properties["status"] = status
			removed++
		}
		if !assert.Positive(c, removed, "CRD %s must define status.sync", name) {
			return
		}
		assert.NoError(c, cl.Update(ctx, &crd))
	}, consts.WaitTime, consts.TickTime)
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
