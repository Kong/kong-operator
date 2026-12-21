package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	controllerruntimeclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	kcfgdataplane "github.com/kong/kong-operator/v2/api/gateway-operator/dataplane"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	gatewayutils "github.com/kong/kong-operator/v2/pkg/utils/gateway"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	"github.com/kong/kong-operator/v2/pkg/vars"
)

func testListenerSet(generation int64, listeners ...gatewayv1.ListenerEntry) gatewayv1.ListenerSet {
	return gatewayv1.ListenerSet{
		Namespace: "team-a", Name: "s", Generation: generation,
		Spec: gatewayv1.ListenerSetSpec{
			Listeners: listeners,
		},
	}
}

func setEffectiveEntry(
	set gatewayv1.ListenerSet,
	listener gatewayv1.Listener,
	accepted bool,
	reason gatewayv1.ListenerConditionReason,
	message string,
) effectiveListener {
	return effectiveListener{
		Origin:   listenerOrigin{ListenerSet: types.NamespacedName{Namespace: set.Namespace, Name: set.Name}},
		Listener: listener,
		Accepted: accepted,
		Reason:   reason,
		Message:  message,
	}
}

func TestBuildListenerSetStatus_Attached(t *testing.T) {
	set := testListenerSet(3,
		gatewayv1.ListenerEntry{Name: "https", Protocol: gatewayv1.HTTPSProtocolType, Port: 443},
		gatewayv1.ListenerEntry{Name: "tcp", Protocol: gatewayv1.TCPProtocolType, Port: 9000},
	)
	entries := []effectiveListener{
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[0]), true, "", ""),
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[1]), true, "", ""),
	}

	status := buildListenerSetStatus(set, entries, listenerProgrammedSignal{
		Status: metav1.ConditionTrue,
		Reason: gatewayv1.ListenerReasonProgrammed,
	})

	accepted := apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, accepted)
	assert.Equal(t, metav1.ConditionTrue, accepted.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonAccepted), accepted.Reason)
	assert.Equal(t, int64(3), accepted.ObservedGeneration)

	programmed := apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionProgrammed))
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionTrue, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonProgrammed), programmed.Reason)
	assert.Equal(t, int64(3), programmed.ObservedGeneration)

	require.Len(t, status.Listeners, 2)
	for i, name := range []gatewayv1.SectionName{"https", "tcp"} {
		entry := status.Listeners[i]
		assert.Equal(t, name, entry.Name)

		acc := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionAccepted))
		require.NotNil(t, acc, "listener %s", name)
		assert.Equal(t, metav1.ConditionTrue, acc.Status)
		assert.Equal(t, string(gatewayv1.ListenerReasonAccepted), acc.Reason)
		assert.Equal(t, int64(3), acc.ObservedGeneration)

		conf := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionConflicted))
		require.NotNil(t, conf, "listener %s", name)
		assert.Equal(t, metav1.ConditionFalse, conf.Status)
		assert.Equal(t, string(gatewayv1.ListenerReasonNoConflicts), conf.Reason)
	}
}

func TestBuildListenerSetStatus_PartialInvalid(t *testing.T) {
	set := testListenerSet(1,
		gatewayv1.ListenerEntry{Name: "ok", Protocol: gatewayv1.HTTPProtocolType, Port: 80},
		gatewayv1.ListenerEntry{Name: "bad", Protocol: gatewayv1.ProtocolType("Bogus"), Port: 81},
	)
	entries := []effectiveListener{
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[0]), true, "", ""),
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[1]), false, gatewayv1.ListenerReasonUnsupportedProtocol, ""),
	}

	status := buildListenerSetStatus(set, entries, listenerProgrammedSignal{
		Status: metav1.ConditionFalse,
		Reason: gatewayv1.ListenerReasonPending,
	})
	accepted := apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, accepted)
	assert.Equal(t, metav1.ConditionTrue, accepted.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonListenersNotValid), accepted.Reason)
	assert.NotContains(t, accepted.Message, "Listener 0")
	assert.NotContains(t, accepted.Message, "Listener 1")
	programmed := apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionProgrammed))
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonPending), programmed.Reason)

	entries[0].Accepted = false
	entries[0].Reason = gatewayv1.ListenerReasonUnsupportedProtocol
	status = buildListenerSetStatus(set, entries, listenerProgrammedSignal{
		Status: metav1.ConditionTrue,
		Reason: gatewayv1.ListenerReasonProgrammed,
	})
	accepted = apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, accepted)
	assert.Equal(t, metav1.ConditionFalse, accepted.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonListenersNotValid), accepted.Reason)
	programmed = apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionProgrammed))
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonListenersNotValid), programmed.Reason)

	entries[0].Accepted = true
	entries[0].Reason = ""
	status = buildListenerSetStatus(set, entries, listenerProgrammedSignal{
		Status: metav1.ConditionTrue,
		Reason: gatewayv1.ListenerReasonProgrammed,
	})
	accepted = apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, accepted)
	assert.Equal(t, metav1.ConditionTrue, accepted.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonListenersNotValid), accepted.Reason)
	programmed = apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionProgrammed))
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionTrue, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonProgrammed), programmed.Reason)
}

func TestBuildListenerSetStatus_NoUsableListeners(t *testing.T) {
	set := testListenerSet(2,
		gatewayv1.ListenerEntry{Name: "bad", Protocol: gatewayv1.ProtocolType("Bogus"), Port: 81},
	)
	entries := []effectiveListener{
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[0]), false, gatewayv1.ListenerReasonUnsupportedProtocol, ""),
	}

	testCases := []struct {
		name    string
		entries []effectiveListener
	}{
		{name: "all invalid", entries: entries},
		{name: "zero listeners", entries: nil},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			status := buildListenerSetStatus(set, tc.entries, listenerProgrammedSignal{
				Status: metav1.ConditionTrue,
				Reason: gatewayv1.ListenerReasonProgrammed,
			})

			accepted := apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
			require.NotNil(t, accepted)
			assert.Equal(t, metav1.ConditionFalse, accepted.Status)
			assert.Equal(t, string(gatewayv1.ListenerSetReasonListenersNotValid), accepted.Reason)

			programmed := apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionProgrammed))
			require.NotNil(t, programmed)
			assert.Equal(t, metav1.ConditionFalse, programmed.Status)
			assert.Equal(t, string(gatewayv1.ListenerSetReasonListenersNotValid), programmed.Reason)
			assert.Equal(t, int64(2), programmed.ObservedGeneration)
			assert.False(t, programmed.LastTransitionTime.IsZero())
		})
	}
}

func TestBuildListenerSetStatus_CrossObjectConflict(t *testing.T) {
	set := testListenerSet(1, gatewayv1.ListenerEntry{
		Name: "https", Protocol: gatewayv1.HTTPSProtocolType, Port: 443,
		Hostname: new(gatewayv1.Hostname("x.example.com")),
	})
	entries := []effectiveListener{
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[0]), false, gatewayv1.ListenerReasonHostnameConflict, ""),
	}

	status := buildListenerSetStatus(set, entries, listenerProgrammedSignal{
		Status: metav1.ConditionTrue,
		Reason: gatewayv1.ListenerReasonProgrammed,
	})

	entry := status.Listeners[0]
	conf := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionConflicted))
	require.NotNil(t, conf)
	assert.Equal(t, metav1.ConditionTrue, conf.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonHostnameConflict), conf.Reason)
	assert.Equal(t, "conflicts with another listener on the same hostname and port", conf.Message)
	assert.NotContains(t, conf.Message, "winner")
	assert.NotContains(t, conf.Message, "infra")

	acc := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionAccepted))
	require.NotNil(t, acc)
	assert.Equal(t, metav1.ConditionFalse, acc.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonHostnameConflict), acc.Reason)

	programmed := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionProgrammed))
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonHostnameConflict), programmed.Reason)
}

func TestBuildListenerSetStatus_ProtocolConflictMessage(t *testing.T) {
	set := testListenerSet(1, gatewayv1.ListenerEntry{
		Name: "https", Protocol: gatewayv1.HTTPSProtocolType, Port: 443,
	})
	entries := []effectiveListener{
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[0]), false, gatewayv1.ListenerReasonProtocolConflict, ""),
	}

	status := buildListenerSetStatus(set, entries, listenerProgrammedSignal{
		Status: metav1.ConditionTrue,
		Reason: gatewayv1.ListenerReasonProgrammed,
	})
	conf := apimeta.FindStatusCondition(status.Listeners[0].Conditions, string(gatewayv1.ListenerConditionConflicted))
	require.NotNil(t, conf)
	assert.Equal(t, metav1.ConditionTrue, conf.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonProtocolConflict), conf.Reason)
	assert.Equal(t, "conflicts with another listener on the same port with a different protocol", conf.Message)

	programmed := apimeta.FindStatusCondition(status.Listeners[0].Conditions, string(gatewayv1.ListenerConditionProgrammed))
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonProtocolConflict), programmed.Reason)
}

func TestBuildListenerSetStatus_SameObjectConflictNoWinner(t *testing.T) {
	set := testListenerSet(1,
		gatewayv1.ListenerEntry{Name: "a", Protocol: gatewayv1.HTTPSProtocolType, Port: 9443},
		gatewayv1.ListenerEntry{Name: "b", Protocol: gatewayv1.HTTPSProtocolType, Port: 9443},
	)
	entries := []effectiveListener{
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[0]), false, gatewayv1.ListenerReasonHostnameConflict, ""),
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[1]), false, gatewayv1.ListenerReasonHostnameConflict, ""),
	}

	status := buildListenerSetStatus(set, entries, listenerProgrammedSignal{
		Status: metav1.ConditionTrue,
		Reason: gatewayv1.ListenerReasonProgrammed,
	})

	for i, name := range []gatewayv1.SectionName{"a", "b"} {
		entry := status.Listeners[i]
		conf := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionConflicted))
		require.NotNil(t, conf, "listener %s", name)
		assert.Equal(t, metav1.ConditionTrue, conf.Status)
		assert.Equal(t, string(gatewayv1.ListenerReasonHostnameConflict), conf.Reason)
		acc := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionAccepted))
		require.NotNil(t, acc, "listener %s", name)
		assert.Equal(t, metav1.ConditionFalse, acc.Status)
		programmed := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionProgrammed))
		require.NotNil(t, programmed, "listener %s", name)
		assert.Equal(t, metav1.ConditionFalse, programmed.Status)
		assert.Equal(t, string(gatewayv1.ListenerReasonHostnameConflict), programmed.Reason)
	}
}

func TestBuildListenerSetStatus_PortUnavailableNoPortLeak(t *testing.T) {
	set := testListenerSet(1, gatewayv1.ListenerEntry{
		Name: "tcp", Protocol: gatewayv1.TCPProtocolType, Port: 9000,
	})
	entries := []effectiveListener{
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[0]), false, gatewayv1.ListenerReasonPortUnavailable,
			"Port 9000 maps to Kong port 9000, which the listener on port 9001 already uses. "),
	}

	status := buildListenerSetStatus(set, entries, listenerProgrammedSignal{
		Status: metav1.ConditionTrue,
		Reason: gatewayv1.ListenerReasonProgrammed,
	})

	entry := status.Listeners[0]
	acc := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionAccepted))
	require.NotNil(t, acc)
	assert.Equal(t, metav1.ConditionFalse, acc.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonPortUnavailable), acc.Reason)
	assert.NotContains(t, acc.Message, "9001")

	conf := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionConflicted))
	require.NotNil(t, conf)
	assert.Equal(t, metav1.ConditionFalse, conf.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonNoConflicts), conf.Reason)

	programmed := apimeta.FindStatusCondition(entry.Conditions, string(gatewayv1.ListenerConditionProgrammed))
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonInvalid), programmed.Reason)
}

func TestBuildListenerSetStatus_SetProgrammedCondition(t *testing.T) {
	set := testListenerSet(1, gatewayv1.ListenerEntry{
		Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80,
	})
	entries := []effectiveListener{
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[0]), true, "", ""),
	}

	testCases := []struct {
		name       string
		signal     listenerProgrammedSignal
		wantStatus metav1.ConditionStatus
		wantReason gatewayv1.ListenerSetConditionReason
	}{
		{
			name:       "pending",
			signal:     listenerProgrammedSignal{Status: metav1.ConditionFalse, Reason: gatewayv1.ListenerReasonPending},
			wantStatus: metav1.ConditionFalse,
			wantReason: gatewayv1.ListenerSetReasonPending,
		},
		{
			name:       "programmed",
			signal:     listenerProgrammedSignal{Status: metav1.ConditionTrue, Reason: gatewayv1.ListenerReasonProgrammed},
			wantStatus: metav1.ConditionTrue,
			wantReason: gatewayv1.ListenerSetReasonProgrammed,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			status := buildListenerSetStatus(set, entries, tc.signal)
			cond := apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionProgrammed))
			require.NotNil(t, cond)
			assert.Equal(t, tc.wantStatus, cond.Status)
			assert.Equal(t, string(tc.wantReason), cond.Reason)
		})
	}
}

func TestApplyListenerSetStatusPatch_NoWriteWhenEqual(t *testing.T) {
	set := testListenerSet(1, gatewayv1.ListenerEntry{
		Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80,
	})
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(&set).
		WithStatusSubresource(&set).
		Build()
	r := &Reconciler{Client: cl}

	old := set.DeepCopy()
	newSet := set.DeepCopy()
	require.NoError(t, r.applyListenerSetStatusPatch(t.Context(), old, newSet))
}

func TestApplyListenerSetStatusPatch_ConflictRequeues(t *testing.T) {
	set := testListenerSet(1, gatewayv1.ListenerEntry{
		Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80,
	})
	set.ResourceVersion = "1"
	old := set.DeepCopy()
	newSet := set.DeepCopy()
	newSet.Status.Conditions = append(newSet.Status.Conditions, metav1.Condition{
		Type:   string(gatewayv1.ListenerSetConditionAccepted),
		Status: metav1.ConditionTrue,
		Reason: string(gatewayv1.ListenerSetReasonAccepted),
	})

	// Simulate the API server: the stored object moved on after the read, so a
	// patch with the stale resourceVersion fails with a conflict.
	stored := set.DeepCopy()
	stored.ResourceVersion = "2"
	storedRV := stored.ResourceVersion
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(stored).
		WithStatusSubresource(stored).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(
				ctx context.Context,
				cl controllerruntimeclient.Client,
				_ string,
				obj controllerruntimeclient.Object,
				p controllerruntimeclient.Patch,
				opts ...controllerruntimeclient.SubResourcePatchOption,
			) error {
				data, err := p.Data(obj)
				if err != nil {
					return err
				}
				var patchData struct {
					Metadata struct {
						ResourceVersion string `json:"resourceVersion"`
					} `json:"metadata"`
				}
				if err := json.Unmarshal(data, &patchData); err != nil {
					return err
				}
				if patchData.Metadata.ResourceVersion != storedRV {
					return apierrors.NewConflict(
						schema.GroupResource{Group: gatewayv1.GroupName, Resource: "listenersets"},
						obj.GetName(),
						errors.New("the object has been modified"),
					)
				}
				return cl.Status().Patch(ctx, obj, p, opts...)
			},
		}).
		Build()
	r := &Reconciler{Client: cl}

	err := r.applyListenerSetStatusPatch(t.Context(), old, newSet)
	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err))
	res, err := requeueOnConflict(err)
	require.NoError(t, err)
	assert.True(t, res.Requeue)
}

func testAttachedListenerSet() *gatewayv1.ListenerSet {
	set := attachTestListenerSet("team-a", "s", "test-gateway")
	set.Namespace = "team-a"
	set.Spec.ParentRef.Namespace = new(gatewayv1.Namespace("test-namespace"))
	set.Spec.Listeners = []gatewayv1.ListenerEntry{{
		Name:     "https",
		Protocol: gatewayv1.HTTPSProtocolType,
		Port:     443,
		AllowedRoutes: &gatewayv1.AllowedRoutes{
			Namespaces: &gatewayv1.RouteNamespaces{From: new(gatewayv1.NamespacesFromSame)},
		},
	}}
	return set
}

// newListenerSetStatusReconciler builds a Gateway-only world that reaches
// DataPlane-ready, plus the given ListenerSets.
func newListenerSetStatusReconciler(
	t *testing.T,
	listenerSetInstalled bool,
	extra ...controllerruntimeclient.Object,
) (*Reconciler, controllerruntimeclient.Client, types.NamespacedName) {
	t.Helper()

	gw := &gwtypes.Gateway{
		Name: "test-gateway", Namespace: "test-namespace",
		UID: types.UID("test-gateway-uid"), Generation: 1,
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: "test-gatewayclass",
			AllowedListeners: &gatewayv1.AllowedListeners{
				Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromAll)},
			},
			Listeners: []gatewayv1.Listener{{
				Name:     "http",
				Protocol: gatewayv1.HTTPProtocolType,
				Port:     80,
				AllowedRoutes: &gatewayv1.AllowedRoutes{
					Namespaces: &gatewayv1.RouteNamespaces{From: new(gatewayv1.NamespacesFromSame)},
				},
			}},
		},
	}
	gwc := &gatewayv1.GatewayClass{
		Name: "test-gatewayclass",
		Spec: gatewayv1.GatewayClassSpec{
			ControllerName: gatewayv1.GatewayController(vars.ControllerName()),
		},
		Status: gatewayv1.GatewayClassStatus{
			Conditions: []metav1.Condition{{
				Type:               string(gatewayv1.GatewayClassConditionStatusAccepted),
				Status:             metav1.ConditionTrue,
				Reason:             string(gatewayv1.GatewayClassReasonAccepted),
				Message:            "the gatewayclass has been accepted by the controller",
				LastTransitionTime: metav1.Now(),
			}},
		},
	}
	dp := &operatorv1beta1.DataPlane{
		Name: "test-dataplane", Namespace: "test-namespace",
		Status: operatorv1beta1.DataPlaneStatus{
			Conditions: []metav1.Condition{
				k8sutils.NewCondition(kcfgdataplane.ReadyType, metav1.ConditionTrue, kcfgdataplane.ResourceReadyReason, ""),
			},
		},
	}
	cp := &gwtypes.ControlPlane{
		Name: "test-controlplane", Namespace: "test-namespace",
		Spec: gwtypes.ControlPlaneSpec{
			DataPlane: gwtypes.ControlPlaneDataPlaneTarget{
				Type: gwtypes.ControlPlaneDataPlaneTargetRefType,
				Ref:  &gwtypes.ControlPlaneDataPlaneTargetRef{Name: "test-dataplane"},
			},
		},
		Status: gwtypes.ControlPlaneStatus{
			Conditions: []metav1.Condition{
				k8sutils.NewCondition(kcfgdataplane.ReadyType, metav1.ConditionTrue, kcfgdataplane.ResourceReadyReason, ""),
			},
		},
	}
	netpol := &networkingv1.NetworkPolicy{
		Name: "test-networkpolicy", Namespace: "test-namespace",
	}
	adminSvc := &corev1.Service{
		Name: "test-admin-service", Namespace: "test-namespace",
		Labels: map[string]string{
			consts.DataPlaneServiceTypeLabel:     string(consts.DataPlaneAdminServiceLabelValue),
			consts.GatewayOperatorManagedByLabel: string(consts.DataPlaneManagedLabelValue),
		},
		Spec: corev1.ServiceSpec{ClusterIP: corev1.ClusterIPNone},
	}
	ingressSvc := &corev1.Service{
		Name: "test-ingress-service", Namespace: "test-namespace",
		Labels: map[string]string{
			consts.DataPlaneServiceTypeLabel:     string(consts.DataPlaneIngressServiceLabelValue),
			consts.GatewayOperatorManagedByLabel: string(consts.DataPlaneManagedLabelValue),
		},
		Spec: corev1.ServiceSpec{ClusterIP: "10.96.1.50"},
	}

	for _, o := range []controllerruntimeclient.Object{dp, cp, netpol} {
		k8sutils.SetOwnerForObject(o, gw)
		gatewayutils.LabelObjectAsGatewayManaged(o, gw.Name)
	}
	for _, o := range []controllerruntimeclient.Object{adminSvc, ingressSvc} {
		k8sutils.SetOwnerForObject(o, dp)
	}

	objs := append([]controllerruntimeclient.Object{gw, gwc, dp, cp, netpol, adminSvc, ingressSvc}, extra...)
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(objs...).
		WithStatusSubresource(objs...).
		Build()
	r := &Reconciler{
		Client:               cl,
		listenerSetInstalled: listenerSetInstalled,
		DataPlaneIPFamily:    ipfamily.Dual,
	}
	return r, cl, types.NamespacedName{Namespace: "test-namespace", Name: "test-gateway"}
}

func reconcileGatewaySettled(t *testing.T, r *Reconciler, cl controllerruntimeclient.Client, key types.NamespacedName) {
	t.Helper()
	ctx := t.Context()
	for range 10 {
		var gw gwtypes.Gateway
		require.NoError(t, cl.Get(ctx, key, &gw))
		_, err := r.Reconcile(ctx, &gw)
		require.NoError(t, err)
	}
}

func TestGatewayAttachedListenerSets(t *testing.T) {
	t.Run("CRD absent leaves the field nil", func(t *testing.T) {
		r, cl, key := newListenerSetStatusReconciler(t, false)
		reconcileGatewaySettled(t, r, cl, key)

		var gw gwtypes.Gateway
		require.NoError(t, cl.Get(t.Context(), key, &gw))
		assert.Nil(t, gw.Status.AttachedListenerSets)
	})

	t.Run("CRD present with no set writes zero", func(t *testing.T) {
		r, cl, key := newListenerSetStatusReconciler(t, true)
		reconcileGatewaySettled(t, r, cl, key)

		var gw gwtypes.Gateway
		require.NoError(t, cl.Get(t.Context(), key, &gw))
		require.NotNil(t, gw.Status.AttachedListenerSets)
		assert.Equal(t, int32(0), *gw.Status.AttachedListenerSets)
	})

	t.Run("unresolved certificate set is not counted", func(t *testing.T) {
		valid := testAttachedListenerSet()
		unresolved := testAttachedListenerSetWithCert("")
		unresolved.Name = "unresolved"
		unresolved.Spec.Listeners[0].Port = 8443
		r, cl, key := newListenerSetStatusReconciler(t, true, valid, unresolved)
		reconcileGatewaySettled(t, r, cl, key)

		var gw gwtypes.Gateway
		require.NoError(t, cl.Get(t.Context(), key, &gw))
		require.NotNil(t, gw.Status.AttachedListenerSets)
		assert.Equal(t, int32(1), *gw.Status.AttachedListenerSets)

		var gotSet gatewayv1.ListenerSet
		require.NoError(t, cl.Get(t.Context(), types.NamespacedName{Namespace: unresolved.Namespace, Name: unresolved.Name}, &gotSet))
		acc := apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
		require.NotNil(t, acc)
		assert.Equal(t, metav1.ConditionFalse, acc.Status)
		assert.Equal(t, string(gatewayv1.ListenerSetReasonListenersNotValid), acc.Reason)
	})

	t.Run("accepted set counted and recomputed on delete", func(t *testing.T) {
		set := testAttachedListenerSet()
		r, cl, key := newListenerSetStatusReconciler(t, true, set)
		reconcileGatewaySettled(t, r, cl, key)

		var gw gwtypes.Gateway
		require.NoError(t, cl.Get(t.Context(), key, &gw))
		require.NotNil(t, gw.Status.AttachedListenerSets)
		assert.Equal(t, int32(1), *gw.Status.AttachedListenerSets)

		var gotSet gatewayv1.ListenerSet
		require.NoError(t, cl.Get(t.Context(), types.NamespacedName{Namespace: set.Namespace, Name: set.Name}, &gotSet))
		acc := apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
		require.NotNil(t, acc)
		assert.Equal(t, metav1.ConditionTrue, acc.Status)

		require.NoError(t, cl.Delete(t.Context(), &gotSet))
		reconcileGatewaySettled(t, r, cl, key)

		require.NoError(t, cl.Get(t.Context(), key, &gw))
		require.NotNil(t, gw.Status.AttachedListenerSets)
		assert.Equal(t, int32(0), *gw.Status.AttachedListenerSets)
	})
}

func TestGatewayStatusListenersNotOverwrittenBySet(t *testing.T) {
	set := testAttachedListenerSet()
	set.Spec.Listeners = []gatewayv1.ListenerEntry{{
		Name:     "http",
		Protocol: gatewayv1.TCPProtocolType,
		Port:     9000,
		AllowedRoutes: &gatewayv1.AllowedRoutes{
			Namespaces: &gatewayv1.RouteNamespaces{From: new(gatewayv1.NamespacesFromSame)},
		},
	}}
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	reconcileGatewaySettled(t, r, cl, key)

	var gw gwtypes.Gateway
	require.NoError(t, cl.Get(t.Context(), key, &gw))
	require.Len(t, gw.Status.Listeners, 1)
	assert.Equal(t, gatewayv1.SectionName("http"), gw.Status.Listeners[0].Name)
	acc := apimeta.FindStatusCondition(gw.Status.Listeners[0].Conditions, string(gatewayv1.ListenerConditionAccepted))
	require.NotNil(t, acc)
	assert.Equal(t, metav1.ConditionTrue, acc.Status)

	var gotSet gatewayv1.ListenerSet
	require.NoError(t, cl.Get(t.Context(), types.NamespacedName{Namespace: set.Namespace, Name: set.Name}, &gotSet))
	require.Len(t, gotSet.Status.Listeners, 1)
	assert.Equal(t, gatewayv1.SectionName("http"), gotSet.Status.Listeners[0].Name)
	setAcc := apimeta.FindStatusCondition(gotSet.Status.Listeners[0].Conditions, string(gatewayv1.ListenerConditionAccepted))
	require.NotNil(t, setAcc)
	assert.Equal(t, metav1.ConditionTrue, setAcc.Status)
}

func TestListenerSetsTargetingGateway_Refused(t *testing.T) {
	gw := &gwtypes.Gateway{Namespace: "infra", Name: "gw"}
	refusedSet := attachTestListenerSet("team-a", "a", "gw")
	r := &Reconciler{
		Client: fakectrlruntimeclient.NewClientBuilder().
			WithScheme(scheme.Get()).
			WithObjects(refusedSet).
			Build(),
		listenerSetInstalled: true,
	}

	attached, refused, err := r.listenerSetsTargetingGateway(t.Context(), gw)
	require.NoError(t, err)
	assert.Empty(t, attached)
	assert.ElementsMatch(t, []string{"a"}, listenerSetNames(refused))
}

func TestListenerSetStatus_NotAllowed(t *testing.T) {
	set := testAttachedListenerSet()
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	ctx := t.Context()

	var gw gwtypes.Gateway
	require.NoError(t, cl.Get(ctx, key, &gw))
	gw.Spec.AllowedListeners = nil
	require.NoError(t, cl.Update(ctx, &gw))

	reconcileGatewaySettled(t, r, cl, key)

	var gotSet gatewayv1.ListenerSet
	require.NoError(t, cl.Get(ctx, types.NamespacedName{Namespace: set.Namespace, Name: set.Name}, &gotSet))
	acc := apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, acc)
	assert.Equal(t, metav1.ConditionFalse, acc.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonNotAllowed), acc.Reason)
	assert.NotContains(t, acc.Message, "allowedListeners")
	programmed := apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionProgrammed))
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonNotAllowed), programmed.Reason)
	assert.NotContains(t, acc.Message, key.Name)
	assert.Empty(t, gotSet.Status.Listeners)

	require.NoError(t, cl.Get(ctx, key, &gw))
	require.NotNil(t, gw.Status.AttachedListenerSets)
	assert.Equal(t, int32(0), *gw.Status.AttachedListenerSets)
}

func TestListenerSetStatus_TerminatingClears(t *testing.T) {
	set := testAttachedListenerSet()
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	ctx := t.Context()
	reconcileGatewaySettled(t, r, cl, key)

	setKey := types.NamespacedName{Namespace: set.Namespace, Name: set.Name}
	var gotSet gatewayv1.ListenerSet
	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	require.Len(t, gotSet.Status.Listeners, 1)

	gotSet.Finalizers = []string{"test/finalizer"}
	require.NoError(t, cl.Update(ctx, &gotSet))
	require.NoError(t, cl.Delete(ctx, &gotSet))

	reconcileGatewaySettled(t, r, cl, key)

	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	assert.Empty(t, gotSet.Status.Listeners)
}

func TestListenerSetStatus_ClearedWhenLeavesNotAllowed(t *testing.T) {
	set := testAttachedListenerSet()
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	ctx := t.Context()

	var gw gwtypes.Gateway
	require.NoError(t, cl.Get(ctx, key, &gw))
	gw.Spec.AllowedListeners = nil
	require.NoError(t, cl.Update(ctx, &gw))
	reconcileGatewaySettled(t, r, cl, key)

	setKey := types.NamespacedName{Namespace: set.Namespace, Name: set.Name}
	var gotSet gatewayv1.ListenerSet
	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	acc := apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, acc)
	require.Equal(t, string(gatewayv1.ListenerSetReasonNotAllowed), acc.Reason)

	require.NoError(t, cl.Get(ctx, key, &gw))
	gw.Spec.AllowedListeners = &gatewayv1.AllowedListeners{
		Namespaces: &gatewayv1.ListenerNamespaces{From: new(gatewayv1.NamespacesFromAll)},
	}
	require.NoError(t, cl.Update(ctx, &gw))
	reconcileGatewaySettled(t, r, cl, key)

	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	acc = apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, acc)
	assert.Equal(t, metav1.ConditionTrue, acc.Status)
	require.Len(t, gotSet.Status.Listeners, 1)
}

func TestGatewayDelete_ClearsListenerSetStatus(t *testing.T) {
	set := testAttachedListenerSet()
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	ctx := t.Context()
	reconcileGatewaySettled(t, r, cl, key)

	setKey := types.NamespacedName{Namespace: set.Namespace, Name: set.Name}
	var gotSet gatewayv1.ListenerSet
	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	require.Len(t, gotSet.Status.Listeners, 1)

	var gw gwtypes.Gateway
	require.NoError(t, cl.Get(ctx, key, &gw))
	require.NotEmpty(t, gw.Finalizers)
	require.NoError(t, cl.Delete(ctx, &gw))

	for range 5 {
		var current gwtypes.Gateway
		if err := cl.Get(ctx, key, &current); apierrors.IsNotFound(err) {
			break
		} else {
			require.NoError(t, err)
		}
		_, err := r.Reconcile(ctx, &current)
		require.NoError(t, err)
	}

	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	acc := apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, acc)
	assert.Equal(t, metav1.ConditionFalse, acc.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonParentNotAccepted), acc.Reason)
	assert.Empty(t, gotSet.Status.Listeners)
}

func testListenerSetWithTwoHTTPListeners() *gatewayv1.ListenerSet {
	set := attachTestListenerSet("team-a", "s", "gw")
	set.Spec.Listeners = []gatewayv1.ListenerEntry{
		{
			Name:     "https",
			Protocol: gatewayv1.HTTPSProtocolType,
			Port:     443,
			AllowedRoutes: &gatewayv1.AllowedRoutes{
				Namespaces: &gatewayv1.RouteNamespaces{From: new(gatewayv1.NamespacesFromSame)},
			},
		},
		{
			Name:     "plain",
			Protocol: gatewayv1.HTTPProtocolType,
			Port:     80,
			AllowedRoutes: &gatewayv1.AllowedRoutes{
				Namespaces: &gatewayv1.RouteNamespaces{From: new(gatewayv1.NamespacesFromSame)},
			},
		},
	}
	return set
}

func testHTTPRouteTargetingSet(name, setName string, sectionName *gatewayv1.SectionName) *gwtypes.HTTPRoute {
	return &gwtypes.HTTPRoute{
		Namespace: "team-a", Name: name,
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: gatewayv1.CommonRouteSpec{
				ParentRefs: []gatewayv1.ParentReference{{
					Name:        gatewayv1.ObjectName(setName),
					Namespace:   new(gatewayv1.Namespace("team-a")),
					Kind:        new(gwtypes.KindListenerSet),
					SectionName: sectionName,
				}},
			},
		},
	}
}

func TestListenerSetRoutesEnabledForGateway(t *testing.T) {
	withController := func(state operatorv2beta1.ControllerState) *GatewayConfiguration {
		cfg := &GatewayConfiguration{}
		cfg.Spec.ControlPlaneOptions = &operatorv2beta1.GatewayConfigControlPlaneOptions{
			Controllers: []operatorv2beta1.ControlPlaneController{{
				Name:  "GWAPI_LISTENERSET",
				State: state,
			}},
		}
		return cfg
	}
	hybrid := &GatewayConfiguration{}
	hybrid.Spec.Konnect = &operatorv2beta1.KonnectOptions{
		APIAuthConfigurationRef: &konnectv1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef{Name: "auth"},
	}

	for _, tc := range []struct {
		name   string
		config *GatewayConfiguration
		want   bool
	}{
		{name: "nil config", config: nil, want: true},
		{name: "default config", config: &GatewayConfiguration{}, want: true},
		{name: "explicitly enabled", config: withController(operatorv2beta1.ControllerStateEnabled), want: true},
		{name: "explicitly disabled", config: withController(operatorv2beta1.ControllerStateDisabled), want: false},
		{name: "hybrid", config: hybrid, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, listenerSetRoutesEnabledForGateway(tc.config))
		})
	}
}

func TestCountAttachedRoutesForListenerSetListener_SectionName(t *testing.T) {
	set := testListenerSetWithTwoHTTPListeners()
	section := gatewayv1.SectionName("https")
	route := testHTTPRouteTargetingSet("r", "s", &section)
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(route).
		Build()
	r := &Reconciler{Client: cl, listenerSetInstalled: true}
	kinds := routeKindSet{"HTTPRoute": {}}

	ctx := t.Context()
	count, err := r.countAttachedRoutesForListenerSetListener(ctx, set, gatewayv1.Listener(set.Spec.Listeners[0]), kinds, true)
	require.NoError(t, err)
	assert.Equal(t, int32(1), count)

	count, err = r.countAttachedRoutesForListenerSetListener(ctx, set, gatewayv1.Listener(set.Spec.Listeners[1]), kinds, true)
	require.NoError(t, err)
	assert.Equal(t, int32(0), count)
}

func TestCountAttachedRoutesForListenerSetListener_OtherSetIgnored(t *testing.T) {
	set := testListenerSetWithTwoHTTPListeners()
	route := testHTTPRouteTargetingSet("r", "s2", nil)
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(route).
		Build()
	r := &Reconciler{Client: cl, listenerSetInstalled: true}

	count, err := r.countAttachedRoutesForListenerSetListener(
		t.Context(), set, gatewayv1.Listener(set.Spec.Listeners[0]), routeKindSet{"HTTPRoute": {}}, true,
	)
	require.NoError(t, err)
	assert.Equal(t, int32(0), count)
}

func TestCountAttachedRoutesForListenerSetListener_GateOff(t *testing.T) {
	set := testListenerSetWithTwoHTTPListeners()
	route := testHTTPRouteTargetingSet("r", "s", nil)
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(route).
		Build()
	r := &Reconciler{Client: cl, listenerSetInstalled: true}

	count, err := r.countAttachedRoutesForListenerSetListener(
		t.Context(), set, gatewayv1.Listener(set.Spec.Listeners[0]), routeKindSet{"HTTPRoute": {}}, false,
	)
	require.NoError(t, err)
	assert.Equal(t, int32(0), count)
}

func TestCountAttachedRoutesForListenerSetListener_NoListenerSetCRD(t *testing.T) {
	set := testListenerSetWithTwoHTTPListeners()
	route := testHTTPRouteTargetingSet("r", "s", nil)
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(route).
		Build()
	r := &Reconciler{Client: cl, listenerSetInstalled: false}

	count, err := r.countAttachedRoutesForListenerSetListener(
		t.Context(), set, gatewayv1.Listener(set.Spec.Listeners[0]), routeKindSet{"HTTPRoute": {}}, true,
	)
	require.NoError(t, err)
	assert.Equal(t, int32(0), count)
}

func TestListGatewaysForListenerSetRoute_ParentRef(t *testing.T) {
	set := attachTestListenerSet("team-a", "s", "gw")
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(set).
		Build()
	r := &Reconciler{Client: cl, listenerSetInstalled: true}

	toSet := testHTTPRouteTargetingSet("r1", "s", nil)
	require.Equal(t, []reconcile.Request{{Namespace: "infra", Name: "gw"}},
		r.listGatewaysForListenerSetRoute(t.Context(), toSet))

	toGateway := &gwtypes.HTTPRoute{
		Namespace: "team-a", Name: "r2",
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: gatewayv1.CommonRouteSpec{
				ParentRefs: []gatewayv1.ParentReference{{
					Name: gatewayv1.ObjectName("gw"),
					Kind: new(gatewayv1.Kind("Gateway")),
				}},
			},
		},
	}
	assert.Empty(t, r.listGatewaysForListenerSetRoute(t.Context(), toGateway))
}

func setTestDataPlaneConditions(t *testing.T, cl controllerruntimeclient.Client, conditions []metav1.Condition) {
	t.Helper()
	var dp operatorv1beta1.DataPlane
	key := types.NamespacedName{Namespace: "test-namespace", Name: "test-dataplane"}
	require.NoError(t, cl.Get(t.Context(), key, &dp))
	dp.Status.Conditions = conditions
	require.NoError(t, cl.Status().Update(t.Context(), &dp))
}

func assertListenerSetProgrammed(t *testing.T, cl controllerruntimeclient.Client, setKey types.NamespacedName, want metav1.ConditionStatus, wantReason string) {
	t.Helper()
	var got gatewayv1.ListenerSet
	require.NoError(t, cl.Get(t.Context(), setKey, &got))

	cond := apimeta.FindStatusCondition(got.Status.Conditions, string(gatewayv1.ListenerSetConditionProgrammed))
	require.NotNil(t, cond)
	assert.Equal(t, want, cond.Status)
	assert.Equal(t, wantReason, cond.Reason)

	require.Len(t, got.Status.Listeners, 1)
	lcond := apimeta.FindStatusCondition(got.Status.Listeners[0].Conditions, string(gatewayv1.ListenerConditionProgrammed))
	require.NotNil(t, lcond)
	assert.Equal(t, want, lcond.Status)
	assert.Equal(t, wantReason, lcond.Reason)
}

func TestListenerSetStatus_ProgrammedPendingWhenDataPlaneNotReady(t *testing.T) {
	set := testAttachedListenerSet()
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	setTestDataPlaneConditions(t, cl, []metav1.Condition{
		k8sutils.NewCondition(kcfgdataplane.ReadyType, metav1.ConditionFalse, kcfgdataplane.WaitingToBecomeReadyReason, ""),
	})
	reconcileGatewaySettled(t, r, cl, key)

	assertListenerSetProgrammed(t, cl,
		types.NamespacedName{Namespace: set.Namespace, Name: set.Name},
		metav1.ConditionFalse, string(gatewayv1.ListenerSetReasonPending),
	)
}

func TestListenerSetStatus_ProgrammedTrueWhenDataPlaneReady(t *testing.T) {
	set := testAttachedListenerSet()
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	reconcileGatewaySettled(t, r, cl, key)

	assertListenerSetProgrammed(t, cl,
		types.NamespacedName{Namespace: set.Namespace, Name: set.Name},
		metav1.ConditionTrue, string(gatewayv1.ListenerSetReasonProgrammed),
	)
}

func TestListenerSetProgrammedSignal(t *testing.T) {
	testCases := []struct {
		name   string
		ready  bool
		hybrid bool
		want   listenerProgrammedSignal
	}{
		{
			name:  "self-hosted ready",
			ready: true,
			want:  listenerProgrammedSignal{Status: metav1.ConditionTrue, Reason: gatewayv1.ListenerReasonProgrammed},
		},
		{
			name: "self-hosted not ready",
			want: listenerProgrammedSignal{Status: metav1.ConditionFalse, Reason: gatewayv1.ListenerReasonPending},
		},
		{
			name:   "hybrid ready stays pending",
			ready:  true,
			hybrid: true,
			want:   listenerProgrammedSignal{Status: metav1.ConditionFalse, Reason: gatewayv1.ListenerReasonPending},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, listenerSetProgrammedSignal(tc.ready, tc.hybrid))
		})
	}
}

func TestListenerSetStatus_GatewayInvalidParametersRefStillReported(t *testing.T) {
	set := testAttachedListenerSet()
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	ctx := t.Context()

	var gw gwtypes.Gateway
	require.NoError(t, cl.Get(ctx, key, &gw))
	gw.Spec.Infrastructure = &gatewayv1.GatewayInfrastructure{
		ParametersRef: &gatewayv1.LocalParametersReference{
			Group: "invalid.io",
			Kind:  "InvalidParameters",
			Name:  "params",
		},
	}
	require.NoError(t, cl.Update(ctx, &gw))

	reconcileGatewaySettled(t, r, cl, key)

	require.NoError(t, cl.Get(ctx, key, &gw))
	accepted := apimeta.FindStatusCondition(gw.Status.Conditions, string(gatewayv1.GatewayConditionAccepted))
	require.NotNil(t, accepted)
	assert.Equal(t, metav1.ConditionFalse, accepted.Status)
	assert.Equal(t, string(gatewayv1.GatewayReasonInvalidParameters), accepted.Reason)
}

func TestListenerSetStatus_GatewayNotAcceptedLeavesSetsToOrphanController(t *testing.T) {
	set := testAttachedListenerSet()
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	ctx := t.Context()

	var gw gwtypes.Gateway
	require.NoError(t, cl.Get(ctx, key, &gw))
	gw.Spec.Listeners = []gatewayv1.Listener{{
		Name:     "sctp",
		Protocol: gatewayv1.ProtocolType("SCTP"),
		Port:     9000,
		AllowedRoutes: &gatewayv1.AllowedRoutes{
			Namespaces: &gatewayv1.RouteNamespaces{From: new(gatewayv1.NamespacesFromSame)},
		},
	}}
	require.NoError(t, cl.Update(ctx, &gw))

	reconcileGatewaySettled(t, r, cl, key)

	require.NoError(t, cl.Get(ctx, key, &gw))
	accepted := apimeta.FindStatusCondition(gw.Status.Conditions, string(gatewayv1.GatewayConditionAccepted))
	require.NotNil(t, accepted)
	assert.Equal(t, metav1.ConditionFalse, accepted.Status)
	require.NotNil(t, gw.Status.AttachedListenerSets)
	assert.Equal(t, int32(0), *gw.Status.AttachedListenerSets)

	setKey := types.NamespacedName{Namespace: set.Namespace, Name: set.Name}
	var gotSet gatewayv1.ListenerSet
	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	setAccepted := apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	if setAccepted != nil {
		assert.Equal(t, string(gatewayv1.ListenerSetReasonParentNotAccepted), setAccepted.Reason)
	}

	require.NoError(t, r.reconcileOrphanListenerSetStatus(ctx, &gotSet))
	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	setAccepted = apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, setAccepted)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonParentNotAccepted), setAccepted.Reason)

	// The Gateway reconciler must not overwrite ParentNotAccepted.
	reconcileGatewaySettled(t, r, cl, key)
	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	setAccepted = apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, setAccepted)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonParentNotAccepted), setAccepted.Reason)
}

func TestApplyListenerProgrammedSignal_KeepsUnresolvedRefsFalse(t *testing.T) {
	set := testListenerSet(1, gatewayv1.ListenerEntry{
		Name: "https", Protocol: gatewayv1.HTTPSProtocolType, Port: 443,
	})
	entry := setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[0]), true, "", "")
	status := buildListenerSetStatus(set, []effectiveListener{entry}, listenerProgrammedSignal{
		Status: metav1.ConditionFalse, Reason: gatewayv1.ListenerReasonPending,
	})
	applyResolvedRefsAndSupportedKinds(listenerEntryStatusAware(&status.Listeners[0]), set.Generation,
		nil, metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionResolvedRefs),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.ListenerReasonInvalidCertificateRef),
			ObservedGeneration: set.Generation,
			LastTransitionTime: metav1.Now(),
		})

	applyListenerProgrammedSignal(&status, listenerProgrammedSignal{
		Status: metav1.ConditionTrue, Reason: gatewayv1.ListenerReasonProgrammed,
	})

	programmed := apimeta.FindStatusCondition(status.Listeners[0].Conditions, string(gatewayv1.ListenerConditionProgrammed))
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonPending), programmed.Reason)
}

func TestApplyListenerProgrammedSignal_KeepsNotAcceptedListenersFalse(t *testing.T) {
	set := testListenerSet(1,
		gatewayv1.ListenerEntry{Name: "conflict", Protocol: gatewayv1.HTTPProtocolType, Port: 80},
		gatewayv1.ListenerEntry{Name: "unsupported", Protocol: gatewayv1.ProtocolType("Bogus"), Port: 81},
	)
	entries := []effectiveListener{
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[0]), false, gatewayv1.ListenerReasonHostnameConflict, ""),
		setEffectiveEntry(set, gatewayv1.Listener(set.Spec.Listeners[1]), false, gatewayv1.ListenerReasonUnsupportedProtocol, ""),
	}
	status := buildListenerSetStatus(set, entries, listenerProgrammedSignal{
		Status: metav1.ConditionFalse, Reason: gatewayv1.ListenerReasonPending,
	})

	applyListenerProgrammedSignal(&status, listenerProgrammedSignal{
		Status: metav1.ConditionTrue, Reason: gatewayv1.ListenerReasonProgrammed,
	})

	conflicted := apimeta.FindStatusCondition(status.Listeners[0].Conditions, string(gatewayv1.ListenerConditionProgrammed))
	require.NotNil(t, conflicted)
	assert.Equal(t, metav1.ConditionFalse, conflicted.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonHostnameConflict), conflicted.Reason)

	unsupported := apimeta.FindStatusCondition(status.Listeners[1].Conditions, string(gatewayv1.ListenerConditionProgrammed))
	require.NotNil(t, unsupported)
	assert.Equal(t, metav1.ConditionFalse, unsupported.Status)
	assert.Equal(t, string(gatewayv1.ListenerReasonInvalid), unsupported.Reason)
}

func TestApplyListenerProgrammedSignal_KeepsNoUsableListenersFalse(t *testing.T) {
	set := testListenerSet(1, gatewayv1.ListenerEntry{
		Name: "bad", Protocol: gatewayv1.ProtocolType("Bogus"), Port: 81,
	})
	status := buildListenerSetStatus(set, nil, listenerProgrammedSignal{
		Status: metav1.ConditionFalse, Reason: gatewayv1.ListenerReasonPending,
	})

	applyListenerProgrammedSignal(&status, listenerProgrammedSignal{
		Status: metav1.ConditionTrue, Reason: gatewayv1.ListenerReasonProgrammed,
	})

	programmed := apimeta.FindStatusCondition(status.Conditions, string(gatewayv1.ListenerSetConditionProgrammed))
	require.NotNil(t, programmed)
	assert.Equal(t, metav1.ConditionFalse, programmed.Status)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonListenersNotValid), programmed.Reason)
}

func TestGatewayDelete_ClearKeepsTransitionTime(t *testing.T) {
	set := testAttachedListenerSet()
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	ctx := t.Context()

	var gw gwtypes.Gateway
	require.NoError(t, cl.Get(ctx, key, &gw))
	require.NoError(t, r.clearListenerSetStatusOnGatewayDelete(ctx, &gw))

	setKey := types.NamespacedName{Namespace: set.Namespace, Name: set.Name}
	var gotSet gatewayv1.ListenerSet
	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	accepted := apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, accepted)
	assert.Equal(t, string(gatewayv1.ListenerSetReasonParentNotAccepted), accepted.Reason)
	firstTransition := accepted.LastTransitionTime

	require.NoError(t, r.clearListenerSetStatusOnGatewayDelete(ctx, &gw))
	require.NoError(t, cl.Get(ctx, setKey, &gotSet))
	accepted = apimeta.FindStatusCondition(gotSet.Status.Conditions, string(gatewayv1.ListenerSetConditionAccepted))
	require.NotNil(t, accepted)
	assert.Equal(t, firstTransition, accepted.LastTransitionTime)
}

func TestListenerSetCertificateWatchMappers(t *testing.T) {
	gw := &gwtypes.Gateway{Namespace: "infra", Name: "gw"}
	set := attachTestListenerSet("team-a", "s", "gw")
	set.Spec.Listeners = []gatewayv1.ListenerEntry{{
		Name:     "https",
		Protocol: gatewayv1.HTTPSProtocolType,
		Port:     443,
		TLS: &gatewayv1.ListenerTLSConfig{
			Mode: new(gatewayv1.TLSModeTerminate),
			CertificateRefs: []gatewayv1.SecretObjectReference{{
				Name: "tls-secret",
			}},
		},
	}}
	cl := fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(gw, set).
		WithIndex(&gwtypes.Gateway{}, index.TLSCertificateSecretsOnGatewayIndex, index.TLSCertificateSecretsOnGateway).
		WithIndex(&gwtypes.Gateway{}, index.TLSKongCertificatesOnGatewayIndex, index.TLSKongCertificatesOnGateway).
		Build()
	r := &Reconciler{Client: cl, listenerSetInstalled: true}
	ctx := t.Context()
	parent := []reconcile.Request{{Namespace: "infra", Name: "gw"}}

	secret := &corev1.Secret{Namespace: "team-a", Name: "tls-secret"}
	assert.Equal(t, parent, r.listGatewayReconcileRequestsForSecret(ctx, secret))
	otherSecret := &corev1.Secret{Namespace: "team-a", Name: "other"}
	assert.Empty(t, r.listGatewayReconcileRequestsForSecret(ctx, otherSecret))

	certSet := attachTestListenerSet("team-a", "s-cert", "gw")
	certSet.Spec.Listeners[0].TLS = &gatewayv1.ListenerTLSConfig{
		Mode: new(gatewayv1.TLSModeTerminate),
		CertificateRefs: []gatewayv1.SecretObjectReference{{
			Group:     new(gatewayv1.Group(configurationv1alpha1.GroupVersion.Group)),
			Kind:      new(gatewayv1.Kind("KongCertificate")),
			Name:      "cert",
			Namespace: new(gatewayv1.Namespace("team-b")),
		}},
	}
	cl = fakectrlruntimeclient.NewClientBuilder().
		WithScheme(scheme.Get()).
		WithObjects(gw, certSet).
		WithIndex(&gwtypes.Gateway{}, index.TLSCertificateSecretsOnGatewayIndex, index.TLSCertificateSecretsOnGateway).
		WithIndex(&gwtypes.Gateway{}, index.TLSKongCertificatesOnGatewayIndex, index.TLSKongCertificatesOnGateway).
		Build()
	r = &Reconciler{Client: cl, listenerSetInstalled: true}

	cert := &configurationv1alpha1.KongCertificate{Namespace: "team-b", Name: "cert"}
	assert.Equal(t, parent, r.listGatewaysForKongCertificate(ctx, cert))

	grant := &configurationv1alpha1.KongReferenceGrant{
		Namespace: "team-b", Name: "grant",
		Spec: configurationv1alpha1.KongReferenceGrantSpec{
			From: []configurationv1alpha1.ReferenceGrantFrom{{
				Group:     configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group),
				Kind:      "KongSNI",
				Namespace: "team-a",
			}},
			To: []configurationv1alpha1.ReferenceGrantTo{{
				Group: configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group),
				Kind:  "KongCertificate",
			}},
		},
	}
	assert.ElementsMatch(t, parent, r.listGatewaysForKongReferenceGrant(ctx, grant))
}

func TestListenerSetStatus_NeverProgrammedWithNoReadyPod(t *testing.T) {
	set := testAttachedListenerSet()
	r, cl, key := newListenerSetStatusReconciler(t, true, set)
	// No ready Pod means the DataPlane reports no Ready condition.
	setTestDataPlaneConditions(t, cl, nil)
	reconcileGatewaySettled(t, r, cl, key)

	var pods corev1.PodList
	require.NoError(t, cl.List(t.Context(), &pods))
	assert.Empty(t, pods.Items)

	assertListenerSetProgrammed(t, cl,
		types.NamespacedName{Namespace: set.Namespace, Name: set.Name},
		metav1.ConditionFalse, string(gatewayv1.ListenerSetReasonPending),
	)
}
