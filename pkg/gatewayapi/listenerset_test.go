package gatewayapi

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

func TestListenerSetAllowedByGateway(t *testing.T) {
	gatewayWith := func(allowed *gwtypes.AllowedListeners) *gwtypes.Gateway {
		return &gwtypes.Gateway{
			Namespace: "infra", Name: "shared",
			Spec: gwtypes.GatewaySpec{AllowedListeners: allowed},
		}
	}
	fromNamespaces := func(from gatewayv1.FromNamespaces, selector *metav1.LabelSelector) *gwtypes.AllowedListeners {
		return &gwtypes.AllowedListeners{
			Namespaces: &gwtypes.ListenerNamespaces{From: new(from), Selector: selector},
		}
	}
	setIn := func(namespace string) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{Namespace: namespace, Name: "set"}
	}
	matchShared := &metav1.LabelSelector{MatchLabels: map[string]string{"belongs-to": "shared"}}

	testCases := []struct {
		name          string
		gateway       *gwtypes.Gateway
		set           *gwtypes.ListenerSet
		setNSLabels   map[string]string
		expectAllowed bool
	}{
		{
			name:          "nil AllowedListeners",
			gateway:       gatewayWith(nil),
			set:           setIn("infra"),
			expectAllowed: false,
		},
		{
			name:          "nil Namespaces",
			gateway:       gatewayWith(&gwtypes.AllowedListeners{}),
			set:           setIn("infra"),
			expectAllowed: false,
		},
		{
			name:          "nil From",
			gateway:       gatewayWith(&gwtypes.AllowedListeners{Namespaces: &gwtypes.ListenerNamespaces{}}),
			set:           setIn("infra"),
			expectAllowed: false,
		},
		{
			name:          "None",
			gateway:       gatewayWith(fromNamespaces(gwtypes.NamespacesFromNone, nil)),
			set:           setIn("infra"),
			expectAllowed: false,
		},
		{
			name:          "Same, same namespace",
			gateway:       gatewayWith(fromNamespaces(gwtypes.NamespacesFromSame, nil)),
			set:           setIn("infra"),
			expectAllowed: true,
		},
		{
			name:          "Same, other namespace",
			gateway:       gatewayWith(fromNamespaces(gwtypes.NamespacesFromSame, nil)),
			set:           setIn("team-a"),
			expectAllowed: false,
		},
		{
			name:          "All",
			gateway:       gatewayWith(fromNamespaces(gwtypes.NamespacesFromAll, nil)),
			set:           setIn("team-a"),
			expectAllowed: true,
		},
		{
			name:          "Selector, labels match",
			gateway:       gatewayWith(fromNamespaces(gwtypes.NamespacesFromSelector, matchShared)),
			set:           setIn("team-a"),
			setNSLabels:   map[string]string{"belongs-to": "shared"},
			expectAllowed: true,
		},
		{
			name:          "Selector, labels do not match",
			gateway:       gatewayWith(fromNamespaces(gwtypes.NamespacesFromSelector, matchShared)),
			set:           setIn("team-a"),
			setNSLabels:   map[string]string{},
			expectAllowed: false,
		},
		{
			name: "Selector, malformed selector",
			gateway: gatewayWith(fromNamespaces(gwtypes.NamespacesFromSelector, &metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{
					{Key: "a", Operator: metav1.LabelSelectorOpIn},
				},
			})),
			set:           setIn("team-a"),
			setNSLabels:   map[string]string{"a": "b"},
			expectAllowed: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expectAllowed, ListenerSetAllowedByGateway(tc.gateway, tc.set, tc.setNSLabels))
		})
	}
}

func TestListenerSetParentNN(t *testing.T) {
	testCases := []struct {
		name       string
		parentRef  gwtypes.ParentGatewayReference
		expectedNN k8stypes.NamespacedName
		expectedOK bool
	}{
		{
			name:       "name only defaults to the set namespace",
			parentRef:  gwtypes.ParentGatewayReference{Name: "shared"},
			expectedNN: k8stypes.NamespacedName{Namespace: "team-a", Name: "shared"},
			expectedOK: true,
		},
		{
			name:       "explicit namespace",
			parentRef:  gwtypes.ParentGatewayReference{Name: "shared", Namespace: new(gwtypes.Namespace("infra"))},
			expectedNN: k8stypes.NamespacedName{Namespace: "infra", Name: "shared"},
			expectedOK: true,
		},
		{
			name: "explicit Gateway group and kind",
			parentRef: gwtypes.ParentGatewayReference{
				Group: new(gwtypes.V1Group),
				Kind:  new(gwtypes.KindGateway),
				Name:  "shared",
			},
			expectedNN: k8stypes.NamespacedName{Namespace: "team-a", Name: "shared"},
			expectedOK: true,
		},
		{
			name:       "kind Service",
			parentRef:  gwtypes.ParentGatewayReference{Name: "shared", Kind: new(gwtypes.Kind("Service"))},
			expectedOK: false,
		},
		{
			name:       "core group",
			parentRef:  gwtypes.ParentGatewayReference{Name: "shared", Group: new(gwtypes.Group(""))},
			expectedOK: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ls := &gwtypes.ListenerSet{
				Namespace: "team-a", Name: "set",
				Spec: gwtypes.ListenerSetSpec{ParentRef: tc.parentRef},
			}
			nn, ok := ListenerSetParentNN(ls)
			require.Equal(t, tc.expectedOK, ok)
			require.Equal(t, tc.expectedNN, nn)
		})
	}
}

func TestListenerSetAcceptance(t *testing.T) {
	setWith := func(generation int64, conditions ...metav1.Condition) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			Namespace: "team-a", Name: "set", Generation: generation,
			Status: gwtypes.ListenerSetStatus{Conditions: conditions},
		}
	}
	accepted := func(status metav1.ConditionStatus, reason string, observedGeneration int64) metav1.Condition {
		return metav1.Condition{
			Type:               string(gwtypes.ListenerSetConditionAccepted),
			Status:             status,
			Reason:             reason,
			ObservedGeneration: observedGeneration,
		}
	}

	testCases := []struct {
		name     string
		set      *gwtypes.ListenerSet
		expected metav1.ConditionStatus
	}{
		{
			name:     "Accepted True at current generation",
			set:      setWith(2, accepted(metav1.ConditionTrue, "Accepted", 2)),
			expected: metav1.ConditionTrue,
		},
		{
			name:     "Accepted True at stale generation",
			set:      setWith(3, accepted(metav1.ConditionTrue, "Accepted", 2)),
			expected: metav1.ConditionUnknown,
		},
		{
			name:     "Accepted False at current generation",
			set:      setWith(4, accepted(metav1.ConditionFalse, "NotAllowed", 4)),
			expected: metav1.ConditionFalse,
		},
		{
			name:     "CRD default Unknown/Pending",
			set:      setWith(1, accepted(metav1.ConditionUnknown, "Pending", 0)),
			expected: metav1.ConditionUnknown,
		},
		{
			name:     "no conditions",
			set:      setWith(1),
			expected: metav1.ConditionUnknown,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, ListenerSetAcceptance(tc.set))
		})
	}
}

func TestSortListenerSets(t *testing.T) {
	t0 := metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	t1 := metav1.NewTime(t0.Add(time.Minute))
	set := func(namespace, name string, created metav1.Time) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			Namespace: namespace, Name: name, CreationTimestamp: created,
		}
	}

	sets := []*gwtypes.ListenerSet{
		set("b", "z", t1),
		set("a", "y", t0),
		set("a", "x", t1),
	}
	SortListenerSets(sets)

	got := make([]string, 0, len(sets))
	for _, ls := range sets {
		got = append(got, ls.Namespace+"/"+ls.Name)
	}
	require.Equal(t, []string{"a/y", "a/x", "b/z"}, got)
}

func TestListenerSetListeners(t *testing.T) {
	ls := &gwtypes.ListenerSet{
		Spec: gwtypes.ListenerSetSpec{
			Listeners: []gwtypes.ListenerEntry{
				{Name: "http", Port: 80, Protocol: gwtypes.HTTPProtocolType, Hostname: new(gwtypes.Hostname("a.example.com"))},
				{Name: "https", Port: 443, Protocol: gwtypes.HTTPSProtocolType},
			},
		},
		Status: gwtypes.ListenerSetStatus{
			Listeners: []gwtypes.ListenerEntryStatus{
				{Name: "http", AttachedRoutes: 2, Conditions: []metav1.Condition{{Type: "Programmed", Status: metav1.ConditionTrue}}},
			},
		},
	}

	require.Equal(t, []gwtypes.Listener{
		{Name: "http", Port: 80, Protocol: gwtypes.HTTPProtocolType, Hostname: new(gwtypes.Hostname("a.example.com"))},
		{Name: "https", Port: 443, Protocol: gwtypes.HTTPSProtocolType},
	}, ListenerSetListeners(ls))
	require.Equal(t, []gwtypes.ListenerStatus{
		{Name: "http", AttachedRoutes: 2, Conditions: []metav1.Condition{{Type: "Programmed", Status: metav1.ConditionTrue}}},
	}, ListenerSetListenerStatuses(ls))
}

func TestParentRefKind(t *testing.T) {
	testCases := []struct {
		name         string
		ref          gwtypes.ParentReference
		expectedKind gwtypes.Kind
		expectedOK   bool
	}{
		{
			name:         "defaults to Gateway",
			ref:          gwtypes.ParentReference{Name: "shared"},
			expectedKind: gwtypes.KindGateway,
			expectedOK:   true,
		},
		{
			name:         "ListenerSet",
			ref:          gwtypes.ParentReference{Name: "shared", Kind: new(gwtypes.KindListenerSet)},
			expectedKind: gwtypes.KindListenerSet,
			expectedOK:   true,
		},
		{
			name:         "unsupported kind",
			ref:          gwtypes.ParentReference{Name: "shared", Kind: new(gwtypes.Kind("Service"))},
			expectedKind: "Service",
			expectedOK:   false,
		},
		{
			name:         "core group",
			ref:          gwtypes.ParentReference{Name: "shared", Group: new(gwtypes.Group("")), Kind: new(gwtypes.KindGateway)},
			expectedKind: gwtypes.KindGateway,
			expectedOK:   false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			kind, ok := ParentRefKind(tc.ref)
			require.Equal(t, tc.expectedOK, ok)
			require.Equal(t, tc.expectedKind, kind)
		})
	}
}

func TestParentRefSelects(t *testing.T) {
	testCases := []struct {
		name      string
		ref       gwtypes.ParentReference
		kind      gwtypes.Kind
		namespace string
		objName   string
		expected  bool
	}{
		{
			name:      "nil Kind selects a Gateway",
			ref:       gwtypes.ParentReference{Name: "shared"},
			kind:      gwtypes.KindGateway,
			namespace: "team-a",
			objName:   "shared",
			expected:  true,
		},
		{
			name:      "nil Kind does not select a ListenerSet",
			ref:       gwtypes.ParentReference{Name: "shared"},
			kind:      gwtypes.KindListenerSet,
			namespace: "team-a",
			objName:   "shared",
			expected:  false,
		},
		{
			name:      "ListenerSet ref does not select a Gateway with the same name",
			ref:       gwtypes.ParentReference{Name: "shared", Kind: new(gwtypes.KindListenerSet)},
			kind:      gwtypes.KindGateway,
			namespace: "team-a",
			objName:   "shared",
			expected:  false,
		},
		{
			name:      "ListenerSet ref selects the ListenerSet",
			ref:       gwtypes.ParentReference{Name: "shared", Kind: new(gwtypes.KindListenerSet)},
			kind:      gwtypes.KindListenerSet,
			namespace: "team-a",
			objName:   "shared",
			expected:  true,
		},
		{
			name:      "nil namespace uses the route namespace",
			ref:       gwtypes.ParentReference{Name: "shared"},
			kind:      gwtypes.KindGateway,
			namespace: "infra",
			objName:   "shared",
			expected:  false,
		},
		{
			name:      "explicit namespace",
			ref:       gwtypes.ParentReference{Name: "shared", Namespace: new(gwtypes.Namespace("infra"))},
			kind:      gwtypes.KindGateway,
			namespace: "infra",
			objName:   "shared",
			expected:  true,
		},
		{
			name:      "different name",
			ref:       gwtypes.ParentReference{Name: "other"},
			kind:      gwtypes.KindGateway,
			namespace: "team-a",
			objName:   "shared",
			expected:  false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, ParentRefSelects("team-a", tc.ref, tc.kind, tc.namespace, tc.objName))
		})
	}
}
