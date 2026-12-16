package eventgateway

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/helpers/asserts"
)

// acceptedConfigurationLabel marks the Secrets holding the last configuration
// gw-admin accepted of a gateway.
const acceptedConfigurationLabel = "eventgateway.konghq.com/accepted-configuration"

// TestOnPremEventGatewayAcceptedConfiguration verifies that the last
// configuration gw-admin accepted of a gateway is stored, and that a gateway
// whose configuration can't be pushed, as an object of it is invalid or as
// gw-admin refuses it, stays on it across a restart of the operator and of
// the gw-admin pod together; that the revision of a gateway is set above a
// newer one a pod holds; and that what is stored goes with the gateway.
func TestOnPremEventGatewayAcceptedConfiguration(t *testing.T) {
	t.Parallel()

	cfg, ns := envtest.Setup(t, t.Context(), scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	cl, err := client.New(cfg, client.Options{Scheme: scheme.Get()})
	require.NoError(t, err)
	ctx := t.Context()
	admin := newTestGWAdmin(t, cl, ns.Name)
	pod := admin.provision(ctx)

	gateway := objectFromYAML[eventgatewayv1alpha1.OnPremEventGateway](t, ns.Name, `
metadata: {name: gateway}
spec:
  gwAdminRef: {name: `+testGWAdminName+`}
`)
	backend := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, backendClusterYAML("backend", "backend", "gateway"))
	require.NoError(t, cl.Create(ctx, gateway))
	require.NoError(t, cl.Create(ctx, backend))
	withDataPlaneCertificate(t, ctx, cl, gateway)
	id := gatewayID(t, gateway)

	// restart stops the operator, replaces the gw-admin pod by one holding
	// nothing, and starts an operator again.
	restarts := 0
	stop := startOnPremController(t, cfg, admin)
	restart := func(reject func(gwadminapi.GatewayEntitySet) string) {
		t.Helper()
		stop()
		restarts++
		admin.stopPod(ctx, "10.0.0.1")
		pod = admin.startPod(ctx, fmt.Sprintf("gw-admin-restarted-%d", restarts), "10.0.0.1")
		pod.setReject(reject)
		stop = startOnPremController(t, cfg, admin)
	}
	pushed := func(ct *assert.CollectT) *metav1.Condition {
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(gateway), gateway)) {
			return nil
		}
		cond := apimeta.FindStatusCondition(gateway.Status.Conditions, "ConfigurationPushed")
		assert.NotNil(ct, cond)
		return cond
	}
	// expectHeld waits for the pod to hold these backend clusters of the
	// gateway, at that revision, and to be told to wait for it.
	expectHeld := func(t *testing.T, revision int64, names ...string) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			held, ok, expected := pod.state(id)
			if !assert.True(ct, ok, "the pod holds the gateway") {
				return
			}
			assert.ElementsMatch(ct, names, backendClusterNames(ct, pod, gateway))
			assert.Equal(ct, int(revision), held.version.DataVersion)
			assert.NotEmpty(ct, held.certificates, "with its data plane certificate")
			assert.Equal(ct, []uuid.UUID{id}, expected)
		}, waitTime, tickTime)
	}
	expectPushed := func(t *testing.T, names ...string) int64 {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := pushed(ct); cond != nil {
				assert.Equal(ct, metav1.ConditionTrue, cond.Status, cond.Message)
			}
			assert.ElementsMatch(ct, names, backendClusterNames(ct, pod, gateway))
		}, waitTime, tickTime)
		return gateway.Status.ConfigRevision
	}
	stored := func(ct *assert.CollectT) []corev1.Secret {
		var secrets corev1.SecretList
		assert.NoError(ct, cl.List(ctx, &secrets, client.InNamespace(ns.Name), client.MatchingLabels{acceptedConfigurationLabel: "true"}))
		return secrets.Items
	}

	accepted := expectPushed(t, "backend")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assert.Len(ct, stored(ct), 1, "the configuration accepted is stored in the operator namespace")
	}, waitTime, tickTime)

	t.Run("an invalid object holds the gateway on the configuration accepted, across a restart of the operator and of the pod", func(t *testing.T) {
		invalid := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, `
metadata: {name: invalid}
spec:`+onPremEventGatewayParentRef(gateway.Name)+`
  apiSpec:
    name: invalid
    bootstrapServers: ["kafka:9092"]
    authentication: {type: anonymous, anonymous: {}}
    tls:
      enabled: Enabled
      clientIdentity:
        certificate: {type: secretRef, secretRef: {name: missing, key: tls.crt}}
        key: {type: secretRef, secretRef: {name: missing, key: tls.key}}
`)
		require.NoError(t, cl.Create(ctx, invalid))
		expectBlocked := func(t *testing.T) {
			t.Helper()
			require.EventuallyWithT(t, func(ct *assert.CollectT) {
				if cond := pushed(ct); cond != nil {
					assert.Equal(ct, metav1.ConditionFalse, cond.Status, cond.Message)
					assert.Equal(ct, "InvalidEntities", cond.Reason, cond.Message)
					assert.Contains(ct, cond.Message, fmt.Sprintf("gw-admin pods are pushed revision %d, the last gw-admin accepted", accepted))
				}
			}, waitTime, tickTime)
		}
		expectBlocked(t)
		expectHeld(t, accepted, "backend")

		restart(nil)
		expectHeld(t, accepted, "backend")
		expectBlocked(t)

		require.NoError(t, cl.Delete(ctx, invalid))
		accepted = expectPushed(t, "backend")
	})

	t.Run("a configuration gw-admin refuses holds the gateway alike, and the object gw-admin names tells so", func(t *testing.T) {
		reject := func(e gwadminapi.GatewayEntitySet) string {
			if i := slices.IndexFunc(e.BackendClusters, func(bc gwadminapi.EventGatewayBackendClusterOnPrem) bool { return bc.Name == "refused" }); i >= 0 {
				return fmt.Sprintf("backend_clusters.%d.bootstrap_servers", i)
			}
			return ""
		}
		pod.setReject(reject)
		refused := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, backendClusterYAML("refused", "refused", "gateway"))
		require.NoError(t, cl.Create(ctx, refused))
		expectRefused := func(t *testing.T) {
			t.Helper()
			require.EventuallyWithT(t, func(ct *assert.CollectT) {
				if cond := pushed(ct); cond != nil {
					assert.Equal(ct, metav1.ConditionFalse, cond.Status, cond.Message)
					assert.Contains(ct, cond.Message, "gw-admin refuses the configuration")
					assert.Contains(ct, cond.Message, fmt.Sprintf("the gateway keeps revision %d, the last gw-admin accepted", accepted))
				}
				if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(refused), refused)) {
					return
				}
				if programmed := apimeta.FindStatusCondition(refused.Status.Conditions, "Programmed"); assert.NotNil(ct, programmed) {
					assert.Equal(ct, metav1.ConditionFalse, programmed.Status, programmed.Message)
					assert.Equal(ct, "Invalid", programmed.Reason, programmed.Message)
					assert.Contains(ct, programmed.Message, "gw-admin refuses it")
				}
			}, waitTime, tickTime)
		}
		expectRefused(t)
		expectHeld(t, accepted, "backend")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			assert.Len(ct, stored(ct), 1)
		}, waitTime, tickTime)

		restart(reject)
		expectHeld(t, accepted, "backend")
		expectRefused(t)

		require.NoError(t, cl.Delete(ctx, refused))
		accepted = expectPushed(t, "backend")
	})

	t.Run("the revision is set above a newer one the pod holds", func(t *testing.T) {
		pod.setDataVersion(id, int(accepted)+5)
		other := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, backendClusterYAML("other", "other", "gateway"))
		require.NoError(t, cl.Create(ctx, other))
		// A reconcile under way may raise the revision before it sees the
		// new backend cluster, which then takes the next one: the pod ends on
		// the revision the gateway records then, whichever it is.
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			cond := pushed(ct)
			if cond == nil {
				return
			}
			assert.Equal(ct, metav1.ConditionTrue, cond.Status, cond.Message)
			assert.Greater(ct, gateway.Status.ConfigRevision, accepted+5)
			held, ok, _ := pod.state(id)
			if assert.True(ct, ok, "the pod holds the gateway") {
				assert.Equal(ct, int(gateway.Status.ConfigRevision), held.version.DataVersion)
			}
			assert.ElementsMatch(ct, []string{"backend", "other"}, backendClusterNames(ct, pod, gateway))
		}, waitTime, tickTime)
	})

	t.Run("what is stored goes with the gateway", func(t *testing.T) {
		require.NoError(t, cl.Delete(ctx, gateway))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			assert.Empty(ct, stored(ct))
		}, waitTime, tickTime)
	})
}

// TestOnPremEventGatewayNotServableAcrossRestart verifies that a gw-admin pod
// started along with the operator isn't told to wait for a gateway that
// can't be given to it whole, as it has no data plane certificate: its
// status tells so.
func TestOnPremEventGatewayNotServableAcrossRestart(t *testing.T) {
	t.Parallel()

	cfg, ns := envtest.Setup(t, t.Context(), scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	cl, err := client.New(cfg, client.Options{Scheme: scheme.Get()})
	require.NoError(t, err)
	ctx := t.Context()
	admin := newTestGWAdmin(t, cl, ns.Name)
	pod := admin.provision(ctx)

	newGateway := func(name string) *eventgatewayv1alpha1.OnPremEventGateway {
		gateway := objectFromYAML[eventgatewayv1alpha1.OnPremEventGateway](t, ns.Name, `
metadata: {name: `+name+`}
spec:
  gwAdminRef: {name: `+testGWAdminName+`}
`)
		require.NoError(t, cl.Create(ctx, gateway))
		return gateway
	}
	served, withoutCertificate := newGateway("served"), newGateway("without-certificate")
	withDataPlaneCertificate(t, ctx, cl, served)
	servedID := gatewayID(t, served)

	expect := func(t *testing.T) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(withoutCertificate), withoutCertificate)) {
				if cond := apimeta.FindStatusCondition(withoutCertificate.Status.Conditions, "Servable"); assert.NotNil(ct, cond) {
					assert.Equal(ct, metav1.ConditionFalse, cond.Status, cond.Message)
					assert.Equal(ct, "NotServable", cond.Reason)
				}
			}
			if assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(served), served)) {
				assert.True(ct, apimeta.IsStatusConditionTrue(served.Status.Conditions, "Servable"))
			}
			_, ok, expected := pod.state(servedID)
			assert.True(ct, ok)
			assert.Equal(ct, []uuid.UUID{servedID}, expected, "the pod waits for the gateway it can serve only")
		}, waitTime, tickTime)
	}
	stop := startOnPremController(t, cfg, admin)
	expect(t)

	stop()
	admin.stopPod(ctx, "10.0.0.1")
	pod = admin.startPod(ctx, "gw-admin-restarted", "10.0.0.1")
	startOnPremController(t, cfg, admin)
	expect(t)
	// The conditions were there before the restart: what tells the operator
	// started again read them is what it told the new pod, at any time.
	withoutCertificateID := gatewayID(t, withoutCertificate)
	asserts.Never(t, func(context.Context) bool { return pod.wasExpected(withoutCertificateID) }, 2*time.Second, tickTime,
		"the new pod is never told to wait for the gateway it can't be given")
}

// TestOnPremEventGatewayAcceptedConfigurationCollected verifies that the
// last configuration accepted stored for a gateway doesn't outlive it when
// its cleanup didn't run: the gateway deleted with its finalizers removed
// while the operator runs, and while it doesn't. While its gateway exists, it
// is written again when someone else deletes it.
func TestOnPremEventGatewayAcceptedConfigurationCollected(t *testing.T) {
	t.Parallel()

	cfg, ns := envtest.Setup(t, t.Context(), scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	cl, err := client.New(cfg, client.Options{Scheme: scheme.Get()})
	require.NoError(t, err)
	ctx := t.Context()
	admin := newTestGWAdmin(t, cl, ns.Name)
	admin.provision(ctx)

	stored := func(ct *assert.CollectT) []corev1.Secret {
		var secrets corev1.SecretList
		assert.NoError(ct, cl.List(ctx, &secrets, client.InNamespace(ns.Name), client.MatchingLabels{acceptedConfigurationLabel: "true"}))
		return secrets.Items
	}
	// create creates a gateway and waits for its configuration accepted to
	// be stored.
	create := func(t *testing.T, name string) *eventgatewayv1alpha1.OnPremEventGateway {
		t.Helper()
		gateway := objectFromYAML[eventgatewayv1alpha1.OnPremEventGateway](t, ns.Name, `
metadata: {name: `+name+`}
spec:
  gwAdminRef: {name: `+testGWAdminName+`}
`)
		require.NoError(t, cl.Create(ctx, gateway))
		withDataPlaneCertificate(t, ctx, cl, gateway)
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			assert.Len(ct, stored(ct), 1)
		}, waitTime, tickTime)
		return gateway
	}
	// deleteWithoutCleanup deletes the gateway with its finalizers removed.
	deleteWithoutCleanup := func(t *testing.T, gateway *eventgatewayv1alpha1.OnPremEventGateway) {
		t.Helper()
		require.NoError(t, cl.Delete(ctx, gateway))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			current := &eventgatewayv1alpha1.OnPremEventGateway{}
			err := cl.Get(ctx, client.ObjectKeyFromObject(gateway), current)
			if apierrors.IsNotFound(err) {
				return
			}
			if !assert.NoError(ct, err) {
				return
			}
			current.Finalizers = nil
			assert.NoError(ct, cl.Update(ctx, current))
			assert.Fail(ct, "the gateway still exists")
		}, waitTime, tickTime)
	}
	collected := func(t *testing.T) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			assert.Empty(ct, stored(ct))
		}, waitTime, tickTime)
	}

	stop := startOnPremController(t, cfg, admin)
	running := create(t, "running")
	// Deleted by someone else, it is written again: its deletion triggers
	// its gateway.
	first := stored(&assert.CollectT{})[0]
	require.NoError(t, cl.Delete(ctx, &first))
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if secrets := stored(ct); assert.Len(ct, secrets, 1) {
			assert.NotEqual(ct, first.UID, secrets[0].UID)
		}
	}, waitTime, tickTime)
	deleteWithoutCleanup(t, running)
	collected(t)

	gateway := create(t, "stopped")
	stop()
	deleteWithoutCleanup(t, gateway)
	require.Len(t, stored(&assert.CollectT{}), 1, "nothing deletes it while the operator doesn't run")
	startOnPremController(t, cfg, admin)
	collected(t)
}
