package konnecteventgateway

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/konnect"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/consts"
	"github.com/kong/kong-operator/v2/test/helpers/asserts"
	"github.com/kong/kong-operator/v2/test/helpers/deploy"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

// TestEventGatewayListenerClash checks a listener on the port of another one
// of its gateway, or with a range of ports keg can't read, isn't created in
// Konnect, that the one left out is created once the other one goes, and that
// a listener Konnect holds keeps its port.
func TestEventGatewayListenerClash(t *testing.T) {
	t.Parallel()
	ctx, cancel := envtest.Context(t, t.Context())
	defer cancel()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))

	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get())
	factory := sdkmocks.NewMockSDKFactory(t)
	sdk := factory.SDK
	envtest.StartReconcilers(ctx, t, mgr, logs,
		konnect.NewKonnectEntityReconciler(factory, logging.DevelopmentMode, mgr.GetClient(),
			konnect.WithKonnectEntitySyncPeriod[configurationv1alpha1.EventGatewayListener](consts.KonnectInfiniteSyncTime),
			konnect.WithMetricRecorder[configurationv1alpha1.EventGatewayListener](&metricsmocks.MockRecorder{}),
		),
	)
	cl := client.NewNamespacedClient(mgr.GetClient(), ns.Name)
	apiAuth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
	gateway := deploy.KonnectEventGateway(t, ctx, cl, apiAuth)
	const gatewayID = "event-gateway-12345"
	envtest.UpdateKonnectEventGatewayStatusWithProgrammed(t, ctx, cl, gateway, gatewayID)

	// The listeners Konnect holds, by ID, and the names of those whose
	// update or deletion Konnect fails.
	var mu sync.Mutex
	inKonnect := map[string]sdkkonnectcomp.EventGatewayListener{}
	failUpdate, failDelete := map[string]bool{}, map[string]bool{}
	failing := func(set map[string]bool, name string, fail bool) {
		mu.Lock()
		defer mu.Unlock()
		set[name] = fail
	}
	sdk.EventGatewayListenersSDK.EXPECT().
		CreateEventGatewayListener(mock.Anything, gatewayID, mock.Anything).
		RunAndReturn(func(_ context.Context, _ string, req *sdkkonnectcomp.CreateEventGatewayListenerRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.CreateEventGatewayListenerResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			l := sdkkonnectcomp.EventGatewayListener{ID: "id-" + req.Name, Name: req.Name, Addresses: req.Addresses, Ports: req.Ports, Labels: req.Labels}
			inKonnect[l.ID] = l
			return &sdkkonnectops.CreateEventGatewayListenerResponse{EventGatewayListener: &l}, nil
		}).
		Maybe()
	sdk.EventGatewayListenersSDK.EXPECT().
		UpdateEventGatewayListener(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, req sdkkonnectops.UpdateEventGatewayListenerRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpdateEventGatewayListenerResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			u := req.UpdateEventGatewayListenerRequest
			if failUpdate[u.Name] {
				return nil, errors.New("konnect is unavailable")
			}
			l := sdkkonnectcomp.EventGatewayListener{ID: req.EventGatewayListenerID, Name: u.Name, Description: u.Description, Addresses: u.Addresses, Ports: u.Ports, Labels: u.Labels}
			inKonnect[l.ID] = l
			return &sdkkonnectops.UpdateEventGatewayListenerResponse{EventGatewayListener: &l}, nil
		}).
		Maybe()
	sdk.EventGatewayListenersSDK.EXPECT().
		DeleteEventGatewayListener(mock.Anything, gatewayID, mock.Anything).
		RunAndReturn(func(_ context.Context, _, id string, _ ...sdkkonnectops.Option) (*sdkkonnectops.DeleteEventGatewayListenerResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			if failDelete[inKonnect[id].Name] {
				return nil, errors.New("konnect is unavailable")
			}
			delete(inKonnect, id)
			return &sdkkonnectops.DeleteEventGatewayListenerResponse{}, nil
		}).
		Maybe()
	// The lookup by UID before a create.
	sdk.EventGatewayListenersSDK.EXPECT().
		ListEventGatewayListeners(mock.Anything, mock.Anything).
		RunAndReturn(func(context.Context, sdkkonnectops.ListEventGatewayListenersRequest, ...sdkkonnectops.Option) (*sdkkonnectops.ListEventGatewayListenersResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			return &sdkkonnectops.ListEventGatewayListenersResponse{
				ListEventGatewayListenersResponse: &sdkkonnectcomp.ListEventGatewayListenersResponse{Data: slices.Collect(maps.Values(inKonnect))},
			}, nil
		}).
		Maybe()
	// konnectPorts returns the ports Konnect holds for the listener named
	// name, or nil when it holds none.
	konnectPorts := func(name string) []sdkkonnectcomp.EventGatewayListenerPort {
		mu.Lock()
		defer mu.Unlock()
		l, ok := inKonnect["id-"+name]
		if !ok {
			return nil
		}
		return l.Ports
	}
	port := sdkkonnectcomp.CreateEventGatewayListenerPortInteger
	wasCreated := func(name string) bool {
		return konnectPorts(name) != nil
	}

	listener := func(t *testing.T, name, ports string) *configurationv1alpha1.EventGatewayListener {
		t.Helper()
		l := objectFromYAML[configurationv1alpha1.EventGatewayListener](t, ns.Name, `
metadata: {name: `+name+`}
spec:
  parentRef: {group: konnect.konghq.com, kind: KonnectEventGateway, name: `+gateway.Name+`}
  apiSpec: {name: `+name+`, addresses: ["0.0.0.0"], ports: `+ports+`}
`)
		require.NoError(t, cl.Create(ctx, l))
		return l
	}
	edit := func(t *testing.T, l *configurationv1alpha1.EventGatewayListener, change func(*configurationv1alpha1.EventGatewayListener)) {
		t.Helper()
		require.NoError(t, retry.RetryOnConflict(retry.DefaultRetry, func() error {
			if err := cl.Get(ctx, client.ObjectKeyFromObject(l), l); err != nil {
				return err
			}
			change(l)
			return cl.Update(ctx, l)
		}))
	}
	// programmed waits for the Programmed condition of the listener, whose
	// message contains message, and programmedWithin for at most wait.
	var programmedWithin func(*testing.T, *configurationv1alpha1.EventGatewayListener, metav1.ConditionStatus, string, time.Duration)
	programmed := func(t *testing.T, l *configurationv1alpha1.EventGatewayListener, status metav1.ConditionStatus, message string) {
		t.Helper()
		programmedWithin(t, l, status, message, consts.WaitTime)
	}
	// failedToUpdate waits for the listener to report its Konnect update
	// failed.
	failedToUpdate := func(t *testing.T, l *configurationv1alpha1.EventGatewayListener) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			var got configurationv1alpha1.EventGatewayListener
			if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(l), &got)) {
				return
			}
			c := meta.FindStatusCondition(got.Status.Conditions, konnectv1alpha1.KonnectEntityProgrammedConditionType)
			if assert.NotNil(ct, c) {
				assert.Equal(ct, metav1.ConditionFalse, c.Status)
				assert.Equal(ct, got.Generation, c.ObservedGeneration)
				assert.Equal(ct, "FailedToUpdate", c.Reason)
			}
		}, consts.WaitTime, consts.TickTime)
	}
	// stillNotSent checks the listener stays not sent for a while.
	stillNotSent := func(t *testing.T, l *configurationv1alpha1.EventGatewayListener) {
		t.Helper()
		asserts.Never(t, func(context.Context) bool { return wasCreated(l.Name) }, 3*time.Second, consts.TickTime)
	}
	programmedWithin = func(t *testing.T, l *configurationv1alpha1.EventGatewayListener, status metav1.ConditionStatus, message string, wait time.Duration) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			var got configurationv1alpha1.EventGatewayListener
			if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(l), &got)) {
				return
			}
			c := meta.FindStatusCondition(got.Status.Conditions, konnectv1alpha1.KonnectEntityProgrammedConditionType)
			if assert.NotNil(ct, c) {
				assert.Equal(ct, status, c.Status, c.Message)
				assert.Equal(ct, got.Generation, c.ObservedGeneration)
				assert.Contains(ct, c.Message, message)
				if status == metav1.ConditionFalse {
					assert.Equal(ct, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, c.Reason)
				}
			}
		}, wait, consts.TickTime)
	}

	t.Run("a range of ports that starts after it ends isn't created until fixed", func(t *testing.T) {
		reversed := listener(t, "reversed", `["19095-19092"]`)
		programmed(t, reversed, metav1.ConditionFalse, `port range "19095-19092" starts after it ends`)
		require.False(t, wasCreated("reversed"))

		// Never sent, its ports can still change.
		edit(t, reversed, func(l *configurationv1alpha1.EventGatewayListener) {
			l.Spec.APISpec.Ports = []intstr.IntOrString{intstr.FromString("19092-19095")}
		})
		programmed(t, reversed, metav1.ConditionTrue, "")
		require.Equal(t, []sdkkonnectcomp.EventGatewayListenerPort{sdkkonnectcomp.CreateEventGatewayListenerPortStr("19092-19095")}, konnectPorts("reversed"))
		require.NoError(t, cl.Delete(ctx, reversed))
		require.Eventually(t, func() bool { return !wasCreated("reversed") }, consts.WaitTime, consts.TickTime)
	})

	t.Run("a listener on the port of another one is created once that one goes", func(t *testing.T) {
		first := listener(t, "first", `[19092]`)
		programmed(t, first, metav1.ConditionTrue, "")
		second := listener(t, "second", `["19090-19094"]`)
		programmed(t, second, metav1.ConditionFalse, `its port "19092 on every address" is already the one of EventGatewayListener `+ns.Name+"/first")
		require.False(t, wasCreated("second"))

		require.NoError(t, cl.Delete(ctx, first))
		// Not retried on its own: the deletion of first brings it back.
		programmedWithin(t, second, metav1.ConditionTrue, "", 5*time.Second)
		require.True(t, wasCreated("second"))
	})

	t.Run("the ports of a listener in Konnect can't change", func(t *testing.T) {
		older := listener(t, "older", `[19095]`)
		programmed(t, older, metav1.ConditionTrue, "")
		newer := listener(t, "newer", `[19096]`)
		programmed(t, newer, metav1.ConditionTrue, "")

		// Moving the older one onto the port of the newer one is refused by
		// the API server: it would clash with it in Konnect.
		require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(older), older))
		older.Spec.APISpec.Ports = []intstr.IntOrString{intstr.FromInt32(19096)}
		require.ErrorContains(t, cl.Update(ctx, older), "spec.apiSpec.ports is immutable once the listener has been created in Konnect")

		// The newer one, edited, keeps its port.
		edit(t, newer, func(l *configurationv1alpha1.EventGatewayListener) {
			l.Spec.APISpec.Description = "edited"
		})
		programmed(t, newer, metav1.ConditionTrue, "")
		require.Equal(t, []sdkkonnectcomp.EventGatewayListenerPort{port(19096)}, konnectPorts("newer"))
		require.Equal(t, []sdkkonnectcomp.EventGatewayListenerPort{port(19095)}, konnectPorts("older"))
		require.NoError(t, cl.Delete(ctx, older))
		require.NoError(t, cl.Delete(ctx, newer))
	})

	t.Run("a listener in Konnect keeps its port when its update fails", func(t *testing.T) {
		running := listener(t, "running", `[19100]`)
		programmed(t, running, metav1.ConditionTrue, "")
		waiting := listener(t, "waiting", `[19100]`)
		programmed(t, waiting, metav1.ConditionFalse, `its port "19100 on every address" is already the one of EventGatewayListener `+ns.Name+"/running")

		failing(failUpdate, "running", true)
		edit(t, running, func(l *configurationv1alpha1.EventGatewayListener) {
			l.Spec.APISpec.Description = "edited"
		})
		failedToUpdate(t, running)
		stillNotSent(t, waiting)

		failing(failUpdate, "running", false)
		programmed(t, running, metav1.ConditionTrue, "")
		require.NoError(t, cl.Delete(ctx, running))
		programmed(t, waiting, metav1.ConditionTrue, "")
		require.NoError(t, cl.Delete(ctx, waiting))
	})

	t.Run("a listener being deleted keeps its port until it is gone from Konnect", func(t *testing.T) {
		going := listener(t, "going", `[19101]`)
		programmed(t, going, metav1.ConditionTrue, "")
		waiting := listener(t, "waiting-deletion", `[19101]`)
		programmed(t, waiting, metav1.ConditionFalse, `its port "19101 on every address" is already the one of EventGatewayListener `+ns.Name+"/going")

		failing(failDelete, "going", true)
		require.NoError(t, cl.Delete(ctx, going))
		stillNotSent(t, waiting)

		failing(failDelete, "going", false)
		programmed(t, waiting, metav1.ConditionTrue, "")
		require.False(t, wasCreated("going"))
		require.NoError(t, cl.Delete(ctx, waiting))
	})

	t.Run("a listener of another namespace no KongReferenceGrant lets in claims no port", func(t *testing.T) {
		other := envtest.CreateNamespace(ctx, t, mgr.GetClient())
		foreign := objectFromYAML[configurationv1alpha1.EventGatewayListener](t, other.Name, `
metadata: {name: foreign}
spec:
  parentRef: {group: konnect.konghq.com, kind: KonnectEventGateway, name: `+gateway.Name+`, namespace: `+ns.Name+`}
  apiSpec: {name: foreign, addresses: ["0.0.0.0"], ports: [19102]}
`)
		require.NoError(t, mgr.GetClient().Create(ctx, foreign))
		// Creation times have a precision of a second: foreign comes first.
		require.Eventually(t, func() bool { return time.Since(foreign.CreationTimestamp.Time) > time.Second }, 3*time.Second, consts.TickTime)
		local := listener(t, "local", `[19102]`)
		programmed(t, local, metav1.ConditionTrue, "")
		require.False(t, wasCreated("foreign"))
	})
}
