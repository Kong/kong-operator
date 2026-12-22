package envtest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	"sigs.k8s.io/gateway-api/pkg/features"

	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	kogateway "github.com/kong/kong-operator/v2/controller/gateway"
	kogatewayclass "github.com/kong/kong-operator/v2/controller/gatewayclass"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	managerscheme "github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	gatewayutils "github.com/kong/kong-operator/v2/pkg/utils/gateway"
	"github.com/kong/kong-operator/v2/pkg/vars"
	"github.com/kong/kong-operator/v2/test/helpers/kcfg"
)

// TestGatewayWithoutListenerSetCRD starts the Gateway reconciler on a cluster that does
// not serve the ListenerSet CRD: the controller must still start and give the Gateway
// its DataPlane.
func TestGatewayWithoutListenerSetCRD(t *testing.T) {
	t.Parallel()

	const (
		waitTime = 30 * time.Second
		tickTime = 500 * time.Millisecond
	)

	ctx := t.Context()
	scheme := managerscheme.Get()

	// Install every Gateway API CRD the Gateway controller watches unconditionally,
	// except the ListenerSet one.
	crdDir := t.TempDir()
	src := kcfg.GatewayAPICRDsPath()
	entries, err := os.ReadDir(src)
	require.NoError(t, err)
	wanted := []string{"gatewayclasses", "gateways", "httproutes", "referencegrants"}
	copied := 0
	for _, entry := range entries {
		if !slices.ContainsFunc(wanted, func(kind string) bool {
			return strings.Contains(entry.Name(), kind)
		}) {
			continue
		}
		content, err := os.ReadFile(filepath.Join(src, entry.Name()))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(crdDir, entry.Name()), content, 0o600))
		copied++
	}
	require.Len(t, wanted, copied, "Gateway API CRDs copied into the temporary directory")

	cfg, ns := Setup(t, ctx, scheme,
		WithInstallGatewayCRDs(false),
		WithAdditionalCRDPaths([]string{crdDir}),
	)
	mgr, logs := NewManager(t, ctx, cfg, scheme)

	r := &kogateway.Reconciler{
		DataPlaneIPFamily:     ipfamily.IPv4,
		Client:                mgr.GetClient(),
		Scheme:                scheme,
		Namespace:             ns.Name,
		DefaultDataPlaneImage: "kong:latest",
		ReferenceGrantVersion: ReferenceGrantVersion,
	}
	gcReconciler := &kogatewayclass.Reconciler{Client: mgr.GetClient()}
	StartReconcilers(ctx, t, mgr, logs, r, gcReconciler)

	c := mgr.GetClient()

	_, err = c.RESTMapper().RESTMapping(schema.GroupKind{
		Group: gatewayv1.GroupVersion.Group,
		Kind:  "ListenerSet",
	})
	require.Error(t, err, "the ListenerSet CRD must not be served by the test cluster")

	gc := &gatewayv1.GatewayClass{
		Name: "gc-missing-listenerset-crd",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
		},
	}
	require.NoError(t, c.Create(ctx, gc))
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		var got gatewayv1.GatewayClass
		if !assert.NoError(ct, c.Get(ctx, client.ObjectKey{Name: gc.Name}, &got)) {
			return
		}
		accepted := apimeta.FindStatusCondition(got.Status.Conditions, string(gatewayv1.GatewayClassConditionStatusAccepted))
		if !assert.NotNil(ct, accepted) {
			return
		}
		assert.Equal(ct, metav1.ConditionTrue, accepted.Status)
		if !assert.NotEmpty(ct, got.Status.SupportedFeatures) {
			return
		}
		for _, f := range got.Status.SupportedFeatures {
			assert.NotEqual(ct, gatewayv1.FeatureName(features.SupportListenerSet), f.Name)
		}
	}, waitTime, tickTime, "GatewayClass is accepted and does not advertise ListenerSet")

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

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		dataplanes, err := gatewayutils.ListDataPlanesForGateway(ctx, c, gw)
		if !assert.NoError(ct, err) || !assert.Len(ct, dataplanes, 1) {
			return
		}
		dp := dataplanes[0]
		if !assert.NotNil(ct, dp.Spec.Network.Services) || !assert.NotNil(ct, dp.Spec.Network.Services.Ingress) {
			return
		}
		assert.Equal(ct,
			[]operatorv1beta1.DataPlaneServicePort{{
				Name:       "http",
				Protocol:   corev1.ProtocolTCP,
				Port:       80,
				TargetPort: intstr.FromInt(8000),
			}},
			dp.Spec.Network.Services.Ingress.Ports,
			"ingress Service ports")
	}, waitTime, tickTime, "Gateway gets its DataPlane without the ListenerSet CRD")
}
