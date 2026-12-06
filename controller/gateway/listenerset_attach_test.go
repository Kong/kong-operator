package gateway

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	controllerruntimeclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	managerscheme "github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
	gatewayutils "github.com/kong/kong-operator/v2/pkg/utils/gateway"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// attachTestListenerSet returns a ListenerSet whose parentRef points to the Gateway infra/<gwName>.
func attachTestListenerSet(namespace, name, gwName string) *gatewayv1.ListenerSet {
	return &gatewayv1.ListenerSet{
		Namespace: namespace,
		Name:      name,
		Spec: gatewayv1.ListenerSetSpec{
			ParentRef: gatewayv1.ParentGatewayReference{
				Name:      gatewayv1.ObjectName(gwName),
				Namespace: new(gatewayv1.Namespace("infra")),
			},
			Listeners: []gatewayv1.ListenerEntry{
				{Name: "http", Port: 8080, Protocol: gatewayv1.HTTPProtocolType},
			},
		},
	}
}

func attachTestNamespace(name string, labels map[string]string) *corev1.Namespace {
	return &corev1.Namespace{Name: name, Labels: labels}
}

func listenerSetNames(sets []gatewayv1.ListenerSet) []string {
	names := make([]string, 0, len(sets))
	for _, ls := range sets {
		names = append(names, ls.Name)
	}
	return names
}

func TestListAttachedListenerSets(t *testing.T) {
	allowed := func(from gatewayv1.FromNamespaces, selector *metav1.LabelSelector) *gatewayv1.AllowedListeners {
		return &gatewayv1.AllowedListeners{
			Namespaces: &gatewayv1.ListenerNamespaces{From: new(from), Selector: selector},
		}
	}

	testCases := []struct {
		name    string
		allowed *gatewayv1.AllowedListeners
		extra   []controllerruntimeclient.Object
		want    []string
	}{
		{name: "no allowedListeners", allowed: nil, want: []string{}},
		{name: "None", allowed: allowed(gatewayv1.NamespacesFromNone, nil), want: []string{}},
		{
			name:    "Same",
			allowed: allowed(gatewayv1.NamespacesFromSame, nil),
			extra:   []controllerruntimeclient.Object{attachTestListenerSet("infra", "s", "gw")},
			want:    []string{"s"},
		},
		{name: "All", allowed: allowed(gatewayv1.NamespacesFromAll, nil), want: []string{"a", "b"}},
		{
			name:    "Selector",
			allowed: allowed(gatewayv1.NamespacesFromSelector, &metav1.LabelSelector{MatchLabels: map[string]string{"tenant": "yes"}}),
			want:    []string{"b"},
		},
		{
			name: "malformed selector",
			allowed: allowed(gatewayv1.NamespacesFromSelector, &metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "x", Operator: "Bogus"}},
			}),
			want: []string{},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gw := &gwtypes.Gateway{
				Namespace: "infra",
				Name:      "gw",
				Spec:      gatewayv1.GatewaySpec{AllowedListeners: tc.allowed},
			}
			objs := []controllerruntimeclient.Object{
				attachTestNamespace("infra", nil),
				attachTestNamespace("team-a", nil),
				attachTestNamespace("team-b", map[string]string{"tenant": "yes"}),
				attachTestNamespace("team-c", nil),
				attachTestListenerSet("team-a", "a", "gw"),
				attachTestListenerSet("team-b", "b", "gw"),
				attachTestListenerSet("team-c", "c", "other"),
			}
			objs = append(objs, tc.extra...)
			r := &Reconciler{
				Client: fakectrlruntimeclient.NewClientBuilder().
					WithScheme(managerscheme.Get()).
					WithObjects(objs...).
					Build(),
				listenerSetInstalled: true,
			}

			got, err := r.listAttachedListenerSets(t.Context(), gw)
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.want, listenerSetNames(got))
		})
	}
}

func TestListAttachedListenerSets_TerminatingSetIsSkipped(t *testing.T) {
	dying := attachTestListenerSet("infra", "dying", "gw")
	dying.DeletionTimestamp = new(metav1.NewTime(time.Now()))
	dying.Finalizers = []string{"test/finalizer"}

	gw := &gwtypes.Gateway{
		Namespace: "infra",
		Name:      "gw",
		Spec: gatewayv1.GatewaySpec{
			AllowedListeners: &gatewayv1.AllowedListeners{
				Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromSame)},
			},
		},
	}
	r := &Reconciler{
		Client: fakectrlruntimeclient.NewClientBuilder().
			WithScheme(managerscheme.Get()).
			WithObjects([]controllerruntimeclient.Object{
				attachTestNamespace("infra", nil),
				attachTestListenerSet("infra", "live", "gw"),
				dying,
			}...).
			Build(),
		listenerSetInstalled: true,
	}

	got, err := r.listAttachedListenerSets(t.Context(), gw)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"live"}, listenerSetNames(got))
}

func TestListAttachedListenerSets_NamespaceNotFound(t *testing.T) {
	gw := &gwtypes.Gateway{
		Namespace: "infra",
		Name:      "gw",
		Spec: gatewayv1.GatewaySpec{
			AllowedListeners: &gatewayv1.AllowedListeners{
				Namespaces: &gatewayv1.ListenerNamespaces{
					From:     new(gatewayv1.NamespacesFromSelector),
					Selector: &metav1.LabelSelector{},
				},
			},
		},
	}
	// The ListenerSet exists but its Namespace object does not: it is not attached.
	r := &Reconciler{
		Client: fakectrlruntimeclient.NewClientBuilder().
			WithScheme(managerscheme.Get()).
			WithObjects(attachTestListenerSet("team-a", "a", "gw")).
			Build(),
		listenerSetInstalled: true,
	}

	got, err := r.listAttachedListenerSets(t.Context(), gw)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestListAttachedListenerSets_CRDNotInstalled(t *testing.T) {
	// The scheme does not know ListenerSet: a List call would fail.
	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	gw := &gwtypes.Gateway{
		Namespace: "infra",
		Name:      "gw",
		Spec: gatewayv1.GatewaySpec{
			AllowedListeners: &gatewayv1.AllowedListeners{
				Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromAll)},
			},
		},
	}
	c := fakectrlruntimeclient.NewClientBuilder().WithScheme(s).Build()
	require.Error(t, c.List(t.Context(), &gatewayv1.ListenerSetList{}), "a List call must fail with this client")
	r := &Reconciler{
		Client:               c,
		listenerSetInstalled: false,
	}

	got, err := r.listAttachedListenerSets(t.Context(), gw)
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestListAttachedListenerSets_SkipsListWhenNone(t *testing.T) {
	// The scheme does not know ListenerSet: a List call would fail.
	c := fakectrlruntimeclient.NewClientBuilder().WithScheme(runtime.NewScheme()).Build()
	require.Error(t, c.List(t.Context(), &gatewayv1.ListenerSetList{}))
	r := &Reconciler{Client: c, listenerSetInstalled: true}

	got, err := r.listAttachedListenerSets(t.Context(), &gwtypes.Gateway{})
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestParseKongPortMaps(t *testing.T) {
	testCases := []struct {
		name  string
		value string
		want  map[int]int
	}{
		{name: "two entries with spaces", value: "80:8000, 443:8443", want: map[int]int{80: 8000, 443: 8443}},
		{name: "malformed entries are skipped", value: "x,80:8000,:1,2:", want: map[int]int{80: 8000}},
		{name: "empty", value: "", want: map[int]int{}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, parseKongPortMaps(tc.value))
		})
	}
}

func TestKongPortsInUse(t *testing.T) {
	gw := &gwtypes.Gateway{
		Namespace: "infra",
		Name:      "gw",
		UID:       types.UID("gw-uid"),
	}
	dataPlane := func(name string, podTemplate *corev1.PodTemplateSpec) *operatorv1beta1.DataPlane {
		dp := &operatorv1beta1.DataPlane{
			Namespace: "infra",
			Name:      name,
			Spec: operatorv1beta1.DataPlaneSpec{
				DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
					Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
						DeploymentOptions: operatorv1beta1.DeploymentOptions{
							PodTemplateSpec: podTemplate,
						},
					},
				},
			},
		}
		k8sutils.SetOwnerForObject(dp, gw)
		gatewayutils.LabelObjectAsGatewayManaged(dp, gw.Name)
		return dp
	}
	proxyWithPortMaps := func(value string) *corev1.PodTemplateSpec {
		return &corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name: consts.DataPlaneProxyContainerName,
						Env:  []corev1.EnvVar{{Name: "KONG_PORT_MAPS", Value: value}},
					},
				},
			},
		}
	}

	testCases := []struct {
		name string
		objs []controllerruntimeclient.Object
		want map[int]int
	}{
		{name: "no DataPlane", want: map[int]int{}},
		{
			name: "one owned DataPlane",
			objs: []controllerruntimeclient.Object{dataPlane("dp", proxyWithPortMaps("389:16773"))},
			want: map[int]int{389: 16773},
		},
		{
			name: "two DataPlanes",
			objs: []controllerruntimeclient.Object{
				dataPlane("dp-1", proxyWithPortMaps("389:16773")),
				dataPlane("dp-2", proxyWithPortMaps("636:17020")),
			},
			want: map[int]int{},
		},
		{
			name: "DataPlane without a pod template",
			objs: []controllerruntimeclient.Object{dataPlane("dp", nil)},
			want: map[int]int{},
		},
		{
			name: "DataPlane without the proxy container",
			objs: []controllerruntimeclient.Object{dataPlane("dp", &corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sidecar"}}},
			})},
			want: map[int]int{},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			r := &Reconciler{
				Client: fakectrlruntimeclient.NewClientBuilder().
					WithScheme(managerscheme.Get()).
					WithObjects(tc.objs...).
					Build(),
			}

			got, err := r.kongPortsInUse(t.Context(), gw)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
