package gatewayapi

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/kong/kong-operator/v2/ingress-controller/test/controllers/gateway"
	"github.com/kong/kong-operator/v2/ingress-controller/test/helpers"
	"github.com/kong/kong-operator/v2/ingress-controller/test/mocks"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/test/envtest"
)

const (
	udpRouteWaitDuration = 5 * time.Second
	udpRouteTickDuration = 100 * time.Millisecond
)

func TestUDPRouteReconcilerTranslatesAndUpdatesProgrammedCondition(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	scheme := envtest.Scheme(t, envtest.WithGatewayAPI, envtest.WithKong)
	cfg, _ := envtest.Setup(t, ctx, scheme, envtest.WithInstallGatewayCRDs(true))
	client := envtest.NewControllerClient(t, scheme, cfg)

	ns := envtest.CreateNamespace(ctx, t, client)

	svc := corev1.Service{
		Namespace: ns.Name,
		Name:      "backend-udp",
		Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{
				{
					Name:       "udp",
					Protocol:   corev1.ProtocolUDP,
					Port:       53,
					TargetPort: intstr.FromInt(5353),
				},
			},
		},
	}
	require.NoError(t, client.Create(ctx, &svc))

	dataplane := mocks.Dataplane{KubernetesObjectReportsEnabled: true}
	// Two routes attached to the same listener — under GEP-2645 only the
	// winner is rendered into the dataplane, but BOTH routes are registered
	// as successfully translated, so the reconciler must propagate
	// Programmed=True to both.
	dataplane.SetObjectStatus(ns.Name, "udproute-1", "Succeeded")
	dataplane.SetObjectStatus(ns.Name, "udproute-2", "Succeeded")

	reconciler := &gateway.UDPRouteReconciler{
		Client:                client,
		DataplaneClient:       dataplane,
		ReferenceGrantVersion: envtest.ReferenceGrantVersion,
	}
	envtest.StartReconciler(ctx, t, client.Scheme(), cfg, reconciler)

	gwc := gwtypes.GatewayClass{
		Spec: gwtypes.GatewayClassSpec{
			ControllerName: gateway.GetControllerName(),
		},
		Name: uuid.NewString(),
		Annotations: map[string]string{
			"konghq.com/gatewayclass-unmanaged": "placeholder",
		},
	}
	require.NoError(t, client.Create(ctx, &gwc))
	t.Cleanup(func() { _ = client.Delete(ctx, &gwc) })

	gw := gwtypes.Gateway{
		Namespace: ns.Name,
		Name:      "gateway-udp",
		Spec: gwtypes.GatewaySpec{
			GatewayClassName: gwtypes.ObjectName(gwc.Name),
			Listeners: []gwtypes.Listener{
				{
					Name:     gwtypes.SectionName("udp"),
					Port:     gwtypes.PortNumber(53),
					Protocol: gwtypes.UDPProtocolType,
				},
			},
		},
	}
	require.NoError(t, client.Create(ctx, &gw))

	gwOld := gw.DeepCopy()
	gw.Status = gwtypes.GatewayStatus{
		Conditions: []metav1.Condition{
			{
				Type:               string(gwtypes.GatewayConditionProgrammed),
				Status:             metav1.ConditionTrue,
				Reason:             string(gwtypes.GatewayReasonProgrammed),
				LastTransitionTime: metav1.Now(),
				ObservedGeneration: gw.Generation,
			},
			{
				Type:               string(gwtypes.GatewayConditionAccepted),
				Status:             metav1.ConditionTrue,
				Reason:             "Accepted",
				LastTransitionTime: metav1.Now(),
				ObservedGeneration: gw.Generation,
			},
		},
		Listeners: []gwtypes.ListenerStatus{
			{
				Name: gwtypes.SectionName("udp"),
				Conditions: []metav1.Condition{
					{
						Type:               "Accepted",
						Status:             metav1.ConditionTrue,
						Reason:             "Accepted",
						LastTransitionTime: metav1.Now(),
					},
					{
						Type:               string(gwtypes.ListenerConditionProgrammed),
						Status:             metav1.ConditionTrue,
						Reason:             string(gwtypes.ListenerReasonProgrammed),
						LastTransitionTime: metav1.Now(),
					},
				},
				SupportedKinds: []gwtypes.RouteGroupKind{
					{
						Group: new(gwtypes.Group(gatewayv1.GroupVersion.Group)),
						Kind:  gwtypes.Kind("UDPRoute"),
					},
				},
			},
		},
	}
	require.NoError(t, client.Status().Patch(ctx, &gw, ctrlclient.MergeFrom(gwOld)))

	mkRoute := func(name string) gwtypes.UDPRoute {
		return gwtypes.UDPRoute{
			APIVersion: "gateway.networking.k8s.io/v1",
			Kind:       "UDPRoute",
			Namespace:  ns.Name,
			Name:       name,
			Spec: gwtypes.UDPRouteSpec{
				CommonRouteSpec: gwtypes.CommonRouteSpec{
					ParentRefs: []gwtypes.ParentReference{
						{
							Name:      gwtypes.ObjectName(gw.Name),
							Namespace: new(gwtypes.Namespace(ns.Name)),
						},
					},
				},
				Rules: []gwtypes.UDPRouteRule{
					{
						BackendRefs: []gwtypes.BackendRef{
							{
								Kind: new(gwtypes.Kind("Service")),
								Name: gwtypes.ObjectName(svc.Name),
								Port: new(gwtypes.PortNumber(53)),
							},
						},
					},
				},
			},
		}
	}

	// Create two UDPRoutes attached to the same listener so the test also
	// covers GEP-2645: the reconciler must mark BOTH routes as
	// Accepted=True/Programmed=True, even though only the winner is rendered
	// to the dataplane.
	route1 := mkRoute("udproute-1")
	require.NoError(t, client.Create(ctx, &route1))
	// Ensure a strictly newer CreationTimestamp on the second route so winner
	// arbitration is deterministic if a later assertion ever depends on it.
	time.Sleep(time.Second)
	route2 := mkRoute("udproute-2")
	require.NoError(t, client.Create(ctx, &route2))

	expectAcceptedAndProgrammed := func(nn k8stypes.NamespacedName) {
		t.Helper()
		fn := helpers.UDPRouteEventuallyContainsConditions(ctx, t, client, nn,
			metav1.Condition{
				Type:   string(gwtypes.RouteConditionAccepted),
				Status: metav1.ConditionTrue,
				Reason: "Accepted",
			},
			metav1.Condition{
				Type:   "Programmed",
				Status: metav1.ConditionTrue,
				Reason: "ConfiguredInGateway",
			},
		)
		if !assert.Eventually(t, fn, udpRouteWaitDuration, udpRouteTickDuration) {
			t.Fatal(printUDPRouteConditions(ctx, client, nn))
		}
	}

	expectAcceptedAndProgrammed(k8stypes.NamespacedName{Namespace: route1.Namespace, Name: route1.Name})
	expectAcceptedAndProgrammed(k8stypes.NamespacedName{Namespace: route2.Namespace, Name: route2.Name})

	assert.True(t, dataplane.KubernetesObjectIsConfigured(&route1), "winner should be reported as configured")
	assert.True(t, dataplane.KubernetesObjectIsConfigured(&route2), "loser should also be reported as configured (translator registers both)")
}

func printUDPRouteConditions(ctx context.Context, client ctrlclient.Client, nn k8stypes.NamespacedName) string {
	route := &gwtypes.UDPRoute{}
	if err := client.Get(ctx, nn, route); err != nil {
		return fmt.Sprintf("failed to get UDPRoute %s: %v", nn.String(), err)
	}

	conditions := make([]string, 0, len(route.Status.Parents)*2)
	for _, parent := range route.Status.Parents {
		for _, cond := range parent.Conditions {
			conditions = append(conditions, fmt.Sprintf("parent=%s type=%s status=%s reason=%s", parent.ParentRef.Name, cond.Type, cond.Status, cond.Reason))
		}
	}

	if len(conditions) == 0 {
		return "UDPRoute has no parent conditions"
	}

	return fmt.Sprintf("UDPRoute conditions: %v", conditions)
}
