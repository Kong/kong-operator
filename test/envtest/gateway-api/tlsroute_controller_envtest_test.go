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
	tlsRouteWaitDuration = 5 * time.Second
	tlsRouteTickDuration = 100 * time.Millisecond
)

func TestTLSRouteReconcilerTranslatesAndUpdatesProgrammedCondition(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	scheme := envtest.Scheme(t, envtest.WithGatewayAPI, envtest.WithKong)
	cfg, _ := envtest.Setup(t, ctx, scheme, envtest.WithInstallGatewayCRDs(true))
	client := envtest.NewControllerClient(t, scheme, cfg)

	ns := envtest.CreateNamespace(ctx, t, client)

	svc := corev1.Service{
		Namespace: ns.Name,
		Name:      "backend-tls",
		Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{
				{
					Name:       "tls",
					Protocol:   corev1.ProtocolTCP,
					Port:       443,
					TargetPort: intstr.FromInt(8443),
				},
			},
		},
	}
	require.NoError(t, client.Create(ctx, &svc))

	dataplane := mocks.Dataplane{KubernetesObjectReportsEnabled: true}
	dataplane.SetObjectStatus(ns.Name, "tlsroute-1", "Succeeded")

	reconciler := &gateway.TLSRouteReconciler{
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

	mode := gwtypes.TLSModePassthrough
	gw := gwtypes.Gateway{
		Namespace: ns.Name,
		Name:      "gateway-tls",
		Spec: gwtypes.GatewaySpec{
			GatewayClassName: gwtypes.ObjectName(gwc.Name),
			Listeners: []gwtypes.Listener{
				{
					Name:     gwtypes.SectionName("tls"),
					Port:     gwtypes.PortNumber(443),
					Protocol: gwtypes.TLSProtocolType,
					TLS: &gwtypes.GatewayTLSConfig{
						Mode: &mode,
					},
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
				Name: gwtypes.SectionName("tls"),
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
						Kind:  gwtypes.Kind("TLSRoute"),
					},
				},
			},
		},
	}
	require.NoError(t, client.Status().Patch(ctx, &gw, ctrlclient.MergeFrom(gwOld)))

	route := gwtypes.TLSRoute{
		APIVersion: gatewayv1.GroupVersion.String(),
		Kind:       "TLSRoute",
		Namespace:  ns.Name,
		Name:       "tlsroute-1",
		Spec: gwtypes.TLSRouteSpec{
			Hostnames: []gwtypes.Hostname{"app.example.com"},
			CommonRouteSpec: gwtypes.CommonRouteSpec{
				ParentRefs: []gwtypes.ParentReference{
					{
						Name:      gwtypes.ObjectName(gw.Name),
						Namespace: new(gwtypes.Namespace(ns.Name)),
					},
				},
			},
			Rules: []gwtypes.TLSRouteRule{
				{
					BackendRefs: []gwtypes.BackendRef{
						{
							Kind: new(gwtypes.Kind("Service")),
							Name: gwtypes.ObjectName(svc.Name),
							Port: new(gwtypes.PortNumber(443)),
						},
					},
				},
			},
		},
	}
	require.NoError(t, client.Create(ctx, &route))

	nn := k8stypes.NamespacedName{Namespace: route.Namespace, Name: route.Name}
	containsAcceptedAndProgrammed := helpers.TLSRouteEventuallyContainsConditions(ctx, t, client, nn,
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

	if !assert.Eventually(t, containsAcceptedAndProgrammed, tlsRouteWaitDuration, tlsRouteTickDuration) {
		t.Fatal(printTLSRouteConditions(ctx, client, nn))
	}

	assert.True(t, dataplane.KubernetesObjectIsConfigured(&route))
}

func printTLSRouteConditions(ctx context.Context, client ctrlclient.Client, nn k8stypes.NamespacedName) string {
	route := &gwtypes.TLSRoute{}
	if err := client.Get(ctx, nn, route); err != nil {
		return fmt.Sprintf("failed to get TLSRoute %s: %v", nn.String(), err)
	}

	conditions := make([]string, 0, len(route.Status.Parents)*2)
	for _, parent := range route.Status.Parents {
		for _, cond := range parent.Conditions {
			conditions = append(conditions, fmt.Sprintf("parent=%s type=%s status=%s reason=%s", parent.ParentRef.Name, cond.Type, cond.Status, cond.Reason))
		}
	}

	if len(conditions) == 0 {
		return "TLSRoute has no parent conditions"
	}

	return fmt.Sprintf("TLSRoute conditions: %v", conditions)
}
