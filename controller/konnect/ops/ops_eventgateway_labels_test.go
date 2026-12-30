package ops

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	sdkwrappermocks "github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

// labelsJSON is n labels, user-0 to user-n-1, and the extra ones, as a JSON
// object, which the YAML of the objects embeds as a map.
func labelsJSON(t *testing.T, n int, extra ...string) string {
	t.Helper()
	labels := map[string]string{}
	for i := range n {
		labels[fmt.Sprintf("user-%d", i)] = "v"
	}
	for _, k := range extra {
		labels[k] = "v"
	}
	out, err := json.Marshal(labels)
	require.NoError(t, err)
	return string(out)
}

// withMetadata sets the metadata of the object the operator makes labels of.
func withMetadata[T client.Object](obj T) T {
	obj.SetName("obj")
	obj.SetNamespace("default")
	obj.SetUID(types.UID("obj-uid"))
	obj.SetCreationTimestamp(metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	return obj
}

func labeledBackendCluster(t *testing.T, labels string) *configurationv1alpha1.EventGatewayBackendCluster {
	bc := withMetadata(fromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, `
spec:
  parentRef: {group: konnect.konghq.com, kind: KonnectEventGateway, name: gw}
  apiSpec: {name: orders, authentication: {type: anonymous, anonymous: {}}, bootstrapServers: ["kafka:9092"], tls: {enabled: Disabled}, labels: `+labels+`}
`))
	bc.SetGatewayID("gw-id")
	return bc
}

func labeledConsumePolicy(t *testing.T, labels string) *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy {
	p := withMetadata(fromYAML[configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy](t, `
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: vc}}
  apiSpec: {type: modifyHeaders, modifyHeaders: {name: headers, config: {actions: [{op: remove, remove: {key: x}}]}, labels: `+labels+`}}
`))
	p.SetGatewayID("gw-id")
	return p
}

func labeledGateway(t *testing.T, labels string) *konnectv1alpha1.KonnectEventGateway {
	return withMetadata(fromYAML[konnectv1alpha1.KonnectEventGateway](t, `
spec:
  apiSpec: {name: gw, labels: `+labels+`}
`))
}

// TestCheckLabelCount checks an object is refused when its labels and the 8
// the operator adds are more than the 50 Konnect takes.
func TestCheckLabelCount(t *testing.T) {
	t.Parallel()
	const tooMany = "it has 51 labels, with the 8 the operator adds, and Konnect takes 50 at most: remove 1 of its other labels"
	for _, tc := range []struct {
		name string
		obj  func(t *testing.T) any
		want string
	}{
		{name: "42 labels", obj: func(t *testing.T) any { return labeledBackendCluster(t, labelsJSON(t, 42)) }},
		{name: "43 labels", obj: func(t *testing.T) any { return labeledBackendCluster(t, labelsJSON(t, 43)) }, want: tooMany},
		{
			name: "43 labels, one of them a key the operator sets",
			obj:  func(t *testing.T) any { return labeledBackendCluster(t, labelsJSON(t, 42, KubernetesNameLabelKey)) },
		},
		{name: "43 labels on a policy variant", obj: func(t *testing.T) any { return labeledConsumePolicy(t, labelsJSON(t, 43)) }, want: tooMany},
		{name: "42 labels on a policy variant", obj: func(t *testing.T) any { return labeledConsumePolicy(t, labelsJSON(t, 42)) }},
		{name: "43 labels on a KonnectEventGateway", obj: func(t *testing.T) any { return labeledGateway(t, labelsJSON(t, 43)) }, want: tooMany},
		{name: "no labels", obj: func(t *testing.T) any { return labeledBackendCluster(t, "{}") }},
		{name: "a kind without labels", obj: func(*testing.T) any { return &configurationv1alpha1.KongService{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkLabelCount(tc.obj(t))
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.True(t, IsNotSent(err), "%v", err)
			assert.Equal(t, tc.want, err.Error())
		})
	}
}

// TestEventGatewayLabelCountNotSent checks Create and Update send nothing to
// Konnect for an object with too many labels, and report it Invalid.
func TestEventGatewayLabelCountNotSent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		obj  func(t *testing.T) client.Object
	}{
		{name: "EventGatewayBackendCluster", obj: func(t *testing.T) client.Object { return labeledBackendCluster(t, labelsJSON(t, 43)) }},
		{name: "KonnectEventGateway", obj: func(t *testing.T) client.Object { return labeledGateway(t, labelsJSON(t, 43)) }},
	} {
		refused := func(t *testing.T, obj client.Object, err error, recorder *countingRecorder) {
			t.Helper()
			require.True(t, IsNotSent(err), "%v", err)
			c, ok := k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, obj.(k8sutils.ConditionsAware))
			require.True(t, ok)
			assert.Equal(t, metav1.ConditionFalse, c.Status)
			assert.Equal(t, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, c.Reason)
			assert.Contains(t, c.Message, "Konnect takes 50 at most")
			assert.Zero(t, recorder.operations)
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			t.Run("create", func(t *testing.T) {
				t.Parallel()
				recorder := &countingRecorder{}
				// The mock fails the test on any call: nothing is read or sent.
				switch obj := tc.obj(t).(type) {
				case *configurationv1alpha1.EventGatewayBackendCluster:
					_, err := Create(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), newCheckClient(t, obj), recorder, obj)
					refused(t, obj, err, recorder)
				case *konnectv1alpha1.KonnectEventGateway:
					_, err := Create(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), newCheckClient(t, obj), recorder, obj)
					refused(t, obj, err, recorder)
				}
			})
			t.Run("update", func(t *testing.T) {
				t.Parallel()
				recorder := &countingRecorder{}
				switch obj := tc.obj(t).(type) {
				case *configurationv1alpha1.EventGatewayBackendCluster:
					obj.SetKonnectID("obj-id")
					_, _, err := Update(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), time.Minute, newCheckClient(t, obj), recorder, obj, nil)
					refused(t, obj, err, recorder)
				case *konnectv1alpha1.KonnectEventGateway:
					obj.SetKonnectID("obj-id")
					_, _, err := Update(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), time.Minute, newCheckClient(t, obj), recorder, obj, nil)
					refused(t, obj, err, recorder)
				}
			})
		})
	}
}
