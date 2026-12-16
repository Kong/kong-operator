package envtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	kogateway "github.com/kong/kong-operator/v2/controller/gateway"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	managerscheme "github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	gatewayutils "github.com/kong/kong-operator/v2/pkg/utils/gateway"
	testutils "github.com/kong/kong-operator/v2/pkg/utils/test"
	"github.com/kong/kong-operator/v2/pkg/vars"
	"github.com/kong/kong-operator/v2/test/helpers/asserts"
)

// TestGatewayListenerSetWatchNamespaces pins ListenerSet isolation to the
// watched namespaces: a set in an unwatched namespace is never cached, so it
// does not attach, get a status or contribute a port to the DataPlane.
func TestGatewayListenerSetWatchNamespaces(t *testing.T) {
	t.Parallel()

	const (
		waitTime = 30 * time.Second
		tickTime = 500 * time.Millisecond
	)

	ctx := t.Context()
	scheme := managerscheme.Get()
	cfg, ns := Setup(t, ctx, scheme, WithInstallGatewayCRDs(true))

	seedClient := NewControllerClient(t, scheme, cfg)
	otherNS := CreateNamespace(ctx, t, seedClient)
	require.NoError(t, seedClient.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "other-secret", Namespace: otherNS.Name},
		Type:       corev1.SecretTypeTLS,
		Data:       map[string][]byte{"tls.crt": []byte("dummy"), "tls.key": []byte("dummy")},
	}))

	mgr, logs := NewManager(t, ctx, cfg, scheme, WithManagerOptions(WithWatchNamespace(ns.Name)))
	r := &kogateway.Reconciler{
		DataPlaneIPFamily:     ipfamily.IPv4,
		Client:                mgr.GetClient(),
		Scheme:                scheme,
		Namespace:             ns.Name,
		DefaultDataPlaneImage: "kong:latest",
		ReferenceGrantVersion: ReferenceGrantVersion,
		WatchNamespaces:       []string{ns.Name},
	}
	StartReconcilers(ctx, t, mgr, logs, r)
	c := mgr.GetClient()

	gc := &gatewayv1.GatewayClass{
		Name: "gc-listenerset-watch-namespaces",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
		},
	}
	require.NoError(t, c.Create(ctx, gc))
	require.Eventually(t, testutils.GatewayClassAcceptedStatusUpdate(t, ctx, gc.Name, c), waitTime, tickTime)

	gw := &gwtypes.Gateway{
		Namespace: ns.Name,
		Name:      "gw",
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: gatewayv1.ObjectName(gc.Name),
			AllowedListeners: &gatewayv1.AllowedListeners{
				Namespaces: &gatewayv1.ListenerNamespaces{
					From: new(gatewayv1.NamespacesFromAll),
				},
			},
			Listeners: []gatewayv1.Listener{{
				Name:     "http",
				Protocol: gatewayv1.HTTPProtocolType,
				Port:     80,
			}},
		},
	}
	require.NoError(t, c.Create(ctx, gw))

	parentRef := gatewayv1.ParentGatewayReference{
		Name:      gatewayv1.ObjectName(gw.Name),
		Namespace: new(gatewayv1.Namespace(gw.Namespace)),
	}
	unwatchedSet := &gatewayv1.ListenerSet{
		Namespace: otherNS.Name,
		Name:      "s",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef,
			Listeners: []gatewayv1.ListenerEntry{{
				Name:     "leak",
				Protocol: gatewayv1.TCPProtocolType,
				Port:     9000,
			}},
		},
	}
	require.NoError(t, seedClient.Create(ctx, unwatchedSet))
	var createdUnwatched gatewayv1.ListenerSet
	require.NoError(t, seedClient.Get(ctx, client.ObjectKeyFromObject(unwatchedSet), &createdUnwatched))
	initialUnwatchedStatus := *createdUnwatched.Status.DeepCopy()

	watchedSet := &gatewayv1.ListenerSet{
		Namespace: ns.Name,
		Name:      "s2",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef,
			Listeners: []gatewayv1.ListenerEntry{
				{
					Name:     "extra",
					Protocol: gatewayv1.TCPProtocolType,
					Port:     7000,
				},
				{
					Name:     "out-of-scope-cert",
					Protocol: gatewayv1.HTTPSProtocolType,
					Port:     9443,
					TLS: &gatewayv1.ListenerTLSConfig{
						Mode: new(gatewayv1.TLSModeTerminate),
						CertificateRefs: []gatewayv1.SecretObjectReference{{
							Name:      "other-secret",
							Namespace: new(gatewayv1.Namespace(otherNS.Name)),
						}},
					},
				},
			},
		},
	}
	require.NoError(t, c.Create(ctx, watchedSet))

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		var got gatewayv1.ListenerSet
		if !assert.NoError(ct, c.Get(ctx, client.ObjectKeyFromObject(watchedSet), &got)) {
			return
		}
		cond := apimeta.FindStatusCondition(got.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
		if !assert.NotNil(ct, cond) {
			return
		}
		assert.Equal(ct, metav1.ConditionTrue, cond.Status)
		if !assert.Len(ct, got.Status.Listeners, 2) {
			return
		}
		var certListener *gatewayv1.ListenerEntryStatus
		for i := range got.Status.Listeners {
			switch got.Status.Listeners[i].Name {
			case "extra":
			case "out-of-scope-cert":
				certListener = &got.Status.Listeners[i]
			default:
				assert.Failf(ct, "unexpected listener", "%s", got.Status.Listeners[i].Name)
			}
		}
		if assert.NotNil(ct, certListener) {
			refs := apimeta.FindStatusCondition(certListener.Conditions, string(gatewayv1.ListenerConditionResolvedRefs))
			if assert.NotNil(ct, refs) {
				assert.Equal(ct, metav1.ConditionFalse, refs.Status)
				assert.Equal(ct, string(gatewayv1.ListenerReasonRefNotPermitted), refs.Reason)
				assert.Contains(ct, refs.Message, "outside the operator's watch namespaces")
			}
		}
	}, waitTime, tickTime, "the set in a watched namespace attaches and gets a status")

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		dataplanes, err := gatewayutils.ListDataPlanesForGateway(ctx, c, gw)
		if !assert.NoError(ct, err) || !assert.Len(ct, dataplanes, 1) {
			return
		}
		services := dataplanes[0].Spec.Network.Services
		if !assert.NotNil(ct, services) || !assert.NotNil(ct, services.Ingress) {
			return
		}
		var hasWatched, hasUnwatched bool
		for _, port := range services.Ingress.Ports {
			switch port.Port {
			case 7000:
				hasWatched = true
			case 9000:
				hasUnwatched = true
			}
		}
		assert.True(ct, hasWatched, "the watched set's port must be provisioned")
		assert.False(ct, hasUnwatched, "the unwatched set must contribute no port")
	}, waitTime, tickTime, "DataPlane ports only include the watched set")

	asserts.Never(t, func(checkCtx context.Context) bool {
		var got gatewayv1.ListenerSet
		if err := seedClient.Get(checkCtx, client.ObjectKeyFromObject(unwatchedSet), &got); err != nil {
			return false
		}
		return !apiequality.Semantic.DeepEqual(initialUnwatchedStatus, got.Status)
	}, 2*time.Second, 200*time.Millisecond, "the set in an unwatched namespace must not get a status")
}
