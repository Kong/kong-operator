package gatewayapi

import (
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	kogateway "github.com/kong/kong-operator/v2/controller/gateway"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	managerscheme "github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	gatewayutils "github.com/kong/kong-operator/v2/pkg/utils/gateway"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
	testutils "github.com/kong/kong-operator/v2/pkg/utils/test"
	"github.com/kong/kong-operator/v2/pkg/vars"
	"github.com/kong/kong-operator/v2/test/envtest"
)

// TestGatewayListenerSetPorts attaches ListenerSets to a Gateway and deletes them, and
// checks the ports of the DataPlane the Gateway generates: the ingress Service ports,
// KONG_PORT_MAPS and KONG_STREAM_LISTEN. It also checks that a Kong port held by a
// ListenerSet listener stays with it when a Gateway listener asks for it, and that a
// Gateway without spec.allowedListeners ignores the ListenerSets targeting it, and that
// moving a ListenerSet to another Gateway leaves the first one at its pre-attach state.
//
// The Gateway watches ListenerSets, so the test never touches the Gateway to trigger a
// reconciliation: every port change must come from the watch.
//
// The return of the ingress Service to its previous ports is proven only through the
// DataPlane spec: the Service is created once, further down.
func TestGatewayListenerSetPorts(t *testing.T) {
	t.Parallel()

	const (
		waitTime = 30 * time.Second
		tickTime = 500 * time.Millisecond
	)

	ctx := t.Context()
	scheme := managerscheme.Get()

	cfg, ns := envtest.Setup(t, ctx, scheme, envtest.WithInstallGatewayCRDs(true))
	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme)

	r := &kogateway.Reconciler{
		DataPlaneIPFamily:     ipfamily.IPv4,
		Client:                mgr.GetClient(),
		Scheme:                scheme,
		Namespace:             ns.Name,
		DefaultDataPlaneImage: "kong:latest",
		ReferenceGrantVersion: envtest.ReferenceGrantVersion,
	}
	envtest.StartReconcilers(ctx, t, mgr, logs, r)

	c := mgr.GetClient()

	gc := &gatewayv1.GatewayClass{
		Name: "gc-listenerset-ports",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
		},
	}
	require.NoError(t, c.Create(ctx, gc))
	require.Eventually(t, testutils.GatewayClassAcceptedStatusUpdate(t, ctx, gc.Name, c), waitTime, tickTime)

	// getDataPlane returns the only DataPlane of the Gateway.
	getDataPlane := func(ct assert.TestingT, gw *gwtypes.Gateway) *operatorv1beta1.DataPlane {
		dataplanes, err := gatewayutils.ListDataPlanesForGateway(ctx, c, gw)
		if !assert.NoError(ct, err) || !assert.Len(ct, dataplanes, 1) {
			return nil
		}
		return &dataplanes[0]
	}
	ingressPorts := func(dp *operatorv1beta1.DataPlane) []operatorv1beta1.DataPlaneServicePort {
		if dp.Spec.Network.Services == nil || dp.Spec.Network.Services.Ingress == nil {
			return nil
		}
		return dp.Spec.Network.Services.Ingress.Ports
	}
	proxyEnv := func(dp *operatorv1beta1.DataPlane, name string) string {
		if dp.Spec.Deployment.PodTemplateSpec == nil {
			return ""
		}
		container := k8sutils.GetPodContainerByName(&dp.Spec.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
		if container == nil {
			return ""
		}
		return k8sutils.EnvValueByName(container.Env, name)
	}
	tcpPort := func(name string, port int32, targetPort int) operatorv1beta1.DataPlaneServicePort {
		return operatorv1beta1.DataPlaneServicePort{
			Name:       name,
			Protocol:   corev1.ProtocolTCP,
			Port:       port,
			TargetPort: intstr.FromInt(targetPort),
		}
	}
	type dataPlanePorts struct {
		ingress      []operatorv1beta1.DataPlaneServicePort
		portMaps     string
		streamListen string
	}
	assertDataPlanePorts := func(ct assert.TestingT, gw *gwtypes.Gateway, want dataPlanePorts) {
		dp := getDataPlane(ct, gw)
		if dp == nil {
			return
		}
		assert.Equal(ct, want.ingress, ingressPorts(dp), "ingress Service ports")
		assert.Equal(ct, want.portMaps, proxyEnv(dp, "KONG_PORT_MAPS"), "KONG_PORT_MAPS")
		assert.Equal(ct, want.streamListen, proxyEnv(dp, "KONG_STREAM_LISTEN"), "KONG_STREAM_LISTEN")
	}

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

	// Ports of the DataPlane before any ListenerSet is attached: the test comes back to
	// them once the last set is deleted or re-parented.
	beforeAttach := dataPlanePorts{
		ingress:      []operatorv1beta1.DataPlaneServicePort{tcpPort("http", 80, 8000)},
		portMaps:     "80:8000",
		streamListen: "",
	}
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assertDataPlanePorts(ct, gw, beforeAttach)
	}, waitTime, tickTime, "DataPlane ports before any ListenerSet is attached")

	// The ListenerSets live in another namespace than the Gateway: allowedListeners
	// from All admits them.
	setsNS := envtest.CreateNamespace(ctx, t, c)
	parentRef := gatewayv1.ParentGatewayReference{
		Name:      gatewayv1.ObjectName(gw.Name),
		Namespace: new(gatewayv1.Namespace(gw.Namespace)),
	}

	t.Log("attaching ListenerSets team-a and team-b to the Gateway")
	teamA := &gatewayv1.ListenerSet{
		Namespace: setsNS.Name,
		Name:      "team-a",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef,
			Listeners: []gatewayv1.ListenerEntry{
				{Name: "tcp", Protocol: gatewayv1.TCPProtocolType, Port: 389},
				{Name: "tcp-6514", Protocol: gatewayv1.TCPProtocolType, Port: 6514},
			},
		},
	}
	require.NoError(t, c.Create(ctx, teamA))
	// creationTimestamp has a resolution of one second: waiting one second makes team-b
	// strictly newer than team-a, so precedence does not fall back to the name order.
	time.Sleep(time.Second)
	teamB := &gatewayv1.ListenerSet{
		Namespace: setsNS.Name,
		Name:      "team-b",
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: parentRef,
			Listeners: []gatewayv1.ListenerEntry{
				{Name: "tcp", Protocol: gatewayv1.TCPProtocolType, Port: 636},
			},
		},
	}
	require.NoError(t, c.Create(ctx, teamB))
	require.True(t, teamB.CreationTimestamp.After(teamA.CreationTimestamp.Time),
		"team-b (%s) must be created after team-a (%s)", teamB.CreationTimestamp, teamA.CreationTimestamp)

	withBothSets := dataPlanePorts{
		ingress: []operatorv1beta1.DataPlaneServicePort{
			tcpPort("http", 80, 8000),
			tcpPort("team-a-tcp", 389, 16773),
			tcpPort("team-a-tcp-6514", 6514, 6514),
			tcpPort("team-b-tcp", 636, 17020),
		},
		portMaps:     "6514:6514,80:8000,389:16773,636:17020",
		streamListen: "0.0.0.0:6514 reuseport,0.0.0.0:16773 reuseport,0.0.0.0:17020 reuseport",
	}
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assertDataPlanePorts(ct, gw, withBothSets)
	}, waitTime, tickTime, "DataPlane ports with team-a and team-b attached")

	t.Log("creating the ingress Service of the DataPlane: the API server validates its port names")
	var dp *operatorv1beta1.DataPlane
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		dp = getDataPlane(ct, gw)
	}, waitTime, tickTime)
	svc, err := k8sresources.GenerateNewIngressServiceForDataPlane(dp, k8sresources.ServicePortsFromDataPlaneIngressOpt(dp))
	require.NoError(t, err)
	require.NoError(t, c.Create(ctx, svc))
	require.Equal(t,
		[]string{"http", "team-a-tcp", "team-a-tcp-6514", "team-b-tcp"},
		lo.Map(svc.Spec.Ports, func(p corev1.ServicePort, _ int) string { return p.Name }),
	)

	t.Log("adding Gateway listeners tcp-16773, whose Kong port team-a/tcp holds, and tcp-7000")
	var current gwtypes.Gateway
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(gw), &current))
	old := current.DeepCopy()
	current.Spec.Listeners = append(current.Spec.Listeners,
		gatewayv1.Listener{Name: "tcp-16773", Protocol: gatewayv1.TCPProtocolType, Port: 16773},
		gatewayv1.Listener{Name: "tcp-7000", Protocol: gatewayv1.TCPProtocolType, Port: 7000},
	)
	require.NoError(t, c.Patch(ctx, &current, client.MergeFrom(old)))

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		var got gwtypes.Gateway
		if !assert.NoError(ct, c.Get(ctx, client.ObjectKeyFromObject(gw), &got)) {
			return
		}
		status, ok := lo.Find(got.Status.Listeners, func(s gatewayv1.ListenerStatus) bool {
			return s.Name == "tcp-16773"
		})
		if !assert.True(ct, ok, "status of listener tcp-16773") {
			return
		}
		accepted := apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerConditionAccepted))
		if !assert.NotNil(ct, accepted, "Accepted condition of listener tcp-16773") {
			return
		}
		assert.Equal(ct, metav1.ConditionFalse, accepted.Status)
		assert.Equal(ct, string(gatewayv1.ListenerReasonPortUnavailable), accepted.Reason)
		assert.Contains(ct, accepted.Message, "16773")
		assert.Contains(ct, accepted.Message, "389")
	}, waitTime, tickTime, "listener tcp-16773 refused with PortUnavailable")

	// Port 7000 proves provisioning ran. team-a/tcp keeps 389:16773 and the
	// refused listener contributes no ingress port or mapping for 16773.
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assertDataPlanePorts(ct, gw, dataPlanePorts{
			ingress: []operatorv1beta1.DataPlaneServicePort{
				tcpPort("http", 80, 8000),
				tcpPort("tcp-7000", 7000, 7000),
				tcpPort("team-a-tcp", 389, 16773),
				tcpPort("team-a-tcp-6514", 6514, 6514),
				tcpPort("team-b-tcp", 636, 17020),
			},
			portMaps:     "6514:6514,7000:7000,80:8000,389:16773,636:17020",
			streamListen: "0.0.0.0:6514 reuseport,0.0.0.0:7000 reuseport,0.0.0.0:16773 reuseport,0.0.0.0:17020 reuseport",
		})
	}, waitTime, tickTime, "DataPlane ports with tcp-7000 present and tcp-16773 refused")

	t.Log("removing Gateway listeners tcp-16773 and tcp-7000")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(gw), &current))
	old = current.DeepCopy()
	current.Spec.Listeners = lo.Filter(current.Spec.Listeners, func(l gatewayv1.Listener, _ int) bool {
		return l.Name != "tcp-16773" && l.Name != "tcp-7000"
	})
	require.NoError(t, c.Patch(ctx, &current, client.MergeFrom(old)))

	t.Log("deleting ListenerSet team-a")
	require.NoError(t, c.Delete(ctx, teamA))

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assertDataPlanePorts(ct, gw, dataPlanePorts{
			ingress: []operatorv1beta1.DataPlaneServicePort{
				tcpPort("http", 80, 8000),
				tcpPort("team-b-tcp", 636, 17020),
			},
			portMaps:     "80:8000,636:17020",
			streamListen: "0.0.0.0:17020 reuseport",
		})
	}, waitTime, tickTime, "DataPlane ports after team-a is deleted")

	t.Log("moving ListenerSet team-b from gw to gw-b")
	gwB := &gwtypes.Gateway{
		Namespace: ns.Name,
		Name:      "gw-b",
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
	require.NoError(t, c.Create(ctx, gwB))
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assertDataPlanePorts(ct, gwB, beforeAttach)
	}, waitTime, tickTime, "DataPlane ports of gw-b before team-b moves onto it")

	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(teamB), teamB))
	oldSet := teamB.DeepCopy()
	teamB.Spec.ParentRef.Name = gatewayv1.ObjectName(gwB.Name)
	require.NoError(t, c.Patch(ctx, teamB, client.MergeFrom(oldSet)))

	// The Gateway the set left returns to its pre-attach ports, the new parent takes them.
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assertDataPlanePorts(ct, gw, beforeAttach)
	}, waitTime, tickTime, "DataPlane ports of gw after team-b moved away")
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assertDataPlanePorts(ct, gwB, dataPlanePorts{
			ingress: []operatorv1beta1.DataPlaneServicePort{
				tcpPort("http", 80, 8000),
				tcpPort("team-b-tcp", 636, 17020),
			},
			portMaps:     "80:8000,636:17020",
			streamListen: "0.0.0.0:17020 reuseport",
		})
	}, waitTime, tickTime, "DataPlane ports of gw-b after team-b moved onto it")

	t.Run("not allowed", func(t *testing.T) {
		gwNone := &gwtypes.Gateway{
			Namespace: ns.Name,
			Name:      "gw-none",
			Spec: gatewayv1.GatewaySpec{
				GatewayClassName: gatewayv1.ObjectName(gc.Name),
				Listeners: []gatewayv1.Listener{{
					Name:     "http",
					Protocol: gatewayv1.HTTPProtocolType,
					Port:     80,
				}},
			},
		}
		// The ListenerSet exists before the Gateway, in the Gateway's namespace: without
		// spec.allowedListeners the Gateway allows ListenerSets from no namespace.
		set := &gatewayv1.ListenerSet{
			Namespace: ns.Name,
			Name:      "team-none",
			Spec: gatewayv1.ListenerSetSpec{
				ParentRef: gatewayv1.ParentGatewayReference{Name: gatewayv1.ObjectName(gwNone.Name)},
				Listeners: []gatewayv1.ListenerEntry{
					{Name: "tcp", Protocol: gatewayv1.TCPProtocolType, Port: 389},
				},
			},
		}
		require.NoError(t, c.Create(ctx, set))
		require.NoError(t, c.Create(ctx, gwNone))

		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			dp := getDataPlane(ct, gwNone)
			if dp == nil {
				return
			}
			assert.Equal(ct,
				[]operatorv1beta1.DataPlaneServicePort{tcpPort("http", 80, 8000)},
				ingressPorts(dp), "ingress Service ports")
		}, waitTime, tickTime, "DataPlane of gw-none has only the Gateway's ports")
	})
}
