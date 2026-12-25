package ops

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/metrics"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	sdkwrappermocks "github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

func newListenerClient(objs ...client.Object) client.Client {
	builder := fake.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(objs...)
	for _, opt := range slices.Concat(index.OptionsForEventGatewayListener(), index.OptionsForEventGatewayListenerPolicy(), index.OptionsForEventGatewayListenerKonnectIDs()) {
		builder = builder.WithIndex(opt.Object, opt.Field, opt.ExtractValueFn)
	}
	return builder.Build()
}

var listenerTestCreated = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

const listenerTestGatewayID = "gateway-id"

// listenerObject is a listener of the KonnectEventGateway gw, created minutes
// after listenerTestCreated.
func listenerObject(t *testing.T, name, addresses, ports string, minutes int) *configurationv1alpha1.EventGatewayListener {
	t.Helper()
	l := &configurationv1alpha1.EventGatewayListener{}
	require.NoError(t, yaml.Unmarshal([]byte(`
metadata: {name: `+name+`, namespace: default}
spec:
  parentRef: {group: konnect.konghq.com, kind: KonnectEventGateway, name: gw}
  apiSpec: {name: `+name+`, addresses: `+addresses+`, ports: `+ports+`}
`), l))
	setTestObjectMeta(l, name, minutes)
	l.SetGatewayID(listenerTestGatewayID)
	return l
}

// forwardObject is a policy of the listener forwarding to vc, by port mapping
// or by SNI.
func forwardObject(t *testing.T, name, listener string, sni bool, minutes int) *configurationv1alpha1.EventGatewayListenerPolicy {
	t.Helper()
	config := "{type: portMapping, portMapping: {advertisedHost: localhost, destination: {name: vc}}}"
	if sni {
		config = "{type: sni, sni: {advertisedPort: 19092, sniSuffix: .example.com, brokerHostFormat: {type: shared_suffix}}}"
	}
	p := &configurationv1alpha1.EventGatewayListenerPolicy{}
	require.NoError(t, yaml.Unmarshal([]byte(`
metadata: {name: `+name+`, namespace: default}
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: `+listener+`}}
  apiSpec:
    type: forwardToVirtualCluster
    forwardToVirtualCluster: {name: `+name+`, config: `+config+`}
`), p))
	setTestObjectMeta(p, name, minutes)
	p.SetGatewayID(listenerTestGatewayID)
	p.SetEventGatewayListenerID("id-" + listener)
	return p
}

// byGatewayID makes the listener reference its gateway by the Konnect ID it
// has in its status.
func byGatewayID(l *configurationv1alpha1.EventGatewayListener) *configurationv1alpha1.EventGatewayListener {
	l.Spec.ParentRef = nil
	l.Spec.GatewayRef = commonv1alpha1.ObjectRef{
		Type: commonv1alpha1.ObjectRefTypeKonnectID, KonnectID: new(l.GetGatewayID()),
	}
	return l
}

// byListenerID makes the policy reference its listener by the Konnect ID
// it has in its status.
func byListenerID(p *configurationv1alpha1.EventGatewayListenerPolicy) *configurationv1alpha1.EventGatewayListenerPolicy {
	p.Spec.EventGatewayListenerRef = commonv1alpha1.ObjectRef{
		Type: commonv1alpha1.ObjectRefTypeKonnectID, KonnectID: new(p.GetEventGatewayListenerID()),
	}
	return p
}

// otherNamespaceListener is the listener a of the namespace other, of the
// KonnectEventGateway default/gw.
func otherNamespaceListener(t *testing.T, ports string, minutes int) *configurationv1alpha1.EventGatewayListener {
	t.Helper()
	l := listenerObject(t, "a", `["0.0.0.0"]`, ports, minutes)
	l.Namespace = "other"
	l.Spec.ParentRef.Namespace = new("default")
	return l
}

// grantFrom lets the objects of kind of the namespace other reference those
// of toKind of the namespace default.
func grantFrom(kind, toKind, toGroup string) *configurationv1alpha1.KongReferenceGrant {
	return &configurationv1alpha1.KongReferenceGrant{
		Name: "grant", Namespace: "default",
		Spec: configurationv1alpha1.KongReferenceGrantSpec{
			From: []configurationv1alpha1.ReferenceGrantFrom{{
				Group: configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group), Kind: configurationv1alpha1.Kind(kind), Namespace: "other",
			}},
			To: []configurationv1alpha1.ReferenceGrantTo{{Group: configurationv1alpha1.Group(toGroup), Kind: configurationv1alpha1.Kind(toKind)}},
		},
	}
}

func setTestObjectMeta(obj client.Object, name string, minutes int) {
	obj.SetUID(types.UID("uid-" + name))
	obj.SetCreationTimestamp(metav1.NewTime(listenerTestCreated.Add(time.Duration(minutes) * time.Minute)))
	obj.SetGeneration(1)
}

// sent marks the object as created in Konnect.
func sent[T interface {
	client.Object
	SetKonnectID(string)
}](obj T) T {
	obj.SetKonnectID("id-" + obj.GetName())
	return obj
}

// disabled disables the forwarding policy.
func disabled(p *configurationv1alpha1.EventGatewayListenerPolicy) *configurationv1alpha1.EventGatewayListenerPolicy {
	p.Spec.APISpec.ForwardToVirtualClust.Enabled = "Disabled"
	return p
}

// deleting marks the object as being deleted, its finalizer holding it.
func deleting[T client.Object](obj T) T {
	obj.SetDeletionTimestamp(new(metav1.NewTime(listenerTestCreated.Add(time.Hour))))
	obj.SetFinalizers([]string{"test/finalizer"})
	return obj
}

func TestCheckEventGatewayListener(t *testing.T) {
	t.Parallel()
	clash := func(value, owner string) string {
		return `its port "` + value + `" is already the one of ` + owner
	}
	tests := []struct {
		name   string
		check  *configurationv1alpha1.EventGatewayListener
		others []client.Object
		want   string
	}{
		{
			name:  "a reversed range",
			check: listenerObject(t, "a", `["0.0.0.0"]`, `["19095-19092"]`, 1),
			want:  `port range "19095-19092" starts after it ends`,
		},
		{
			name:   "the newer on the port of an older one",
			check:  listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2),
			others: []client.Object{listenerObject(t, "a", `["127.0.0.1"]`, `["19090-19095"]`, 1)},
			want:   clash("19092 on 127.0.0.1", "EventGatewayListener default/a"),
		},
		{
			name:   "the older one keeps its port",
			check:  listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1),
			others: []client.Object{listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2)},
		},
		{
			name:   "the older on the port of a newer one in Konnect",
			check:  listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1),
			others: []client.Object{sent(listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2))},
			want:   clash("19092 on every address", "EventGatewayListener default/b"),
		},
		{
			name:   "the one in Konnect keeps its port",
			check:  sent(listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2)),
			others: []client.Object{listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1)},
		},
		{
			// Konnect holds it as its spec, which can't change: a clash
			// Konnect holds stays as it is.
			name:   "the newer of two in Konnect on one port isn't checked",
			check:  sent(listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2)),
			others: []client.Object{sent(listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1))},
		},
		{
			name:  "one in Konnect with a reversed range isn't checked",
			check: sent(listenerObject(t, "a", `["0.0.0.0"]`, `["19095-19092"]`, 1)),
		},
		{
			name:   "addresses written another way",
			check:  listenerObject(t, "b", `["::ffff:10.0.0.1", "localhost"]`, `["19092", 19093]`, 2),
			others: []client.Object{listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1)},
			want:   clash("19092 on 10.0.0.1", "EventGatewayListener default/a"),
		},
		{
			// Created within the same second: by name.
			name:   "the first by name of two created at once",
			check:  listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1),
			others: []client.Object{listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 1)},
		},
		{
			name:   "the second by name of two created at once",
			check:  listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 1),
			others: []client.Object{listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1)},
			want:   clash("19092 on every address", "EventGatewayListener default/a"),
		},
		{
			// Created within the same second, with the same name: by
			// namespace (see eventgatewaycheck.ByCreation).
			name:  "the first by namespace of two created at once",
			check: listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1),
			others: []client.Object{
				func() client.Object {
					l := otherNamespaceListener(t, `[19092]`, 1)
					l.SetUID("uid-other-a")
					return l
				}(),
				grantFrom("EventGatewayListener", "KonnectEventGateway", konnectv1alpha1.GroupVersion.Group),
			},
		},
		{
			name:   "one port on two addresses",
			check:  listenerObject(t, "b", `["10.0.0.2"]`, `[19092]`, 2),
			others: []client.Object{listenerObject(t, "a", `["10.0.0.1"]`, `[19092]`, 1)},
		},
		{
			// b loses to a, and claims nothing: c, clashing only with b, is sent.
			name:  "one left out doesn't keep another out",
			check: listenerObject(t, "c", `["10.0.0.1"]`, `[19093]`, 3),
			others: []client.Object{
				listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1),
				listenerObject(t, "b", `["10.0.0.1"]`, `["19092-19093"]`, 2),
			},
		},
		{
			// Never sent, it claims no port.
			name:   "next to one with a range keg can't read",
			check:  listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2),
			others: []client.Object{listenerObject(t, "a", `["0.0.0.0"]`, `["19095-19092"]`, 1)},
		},
		{
			name:   "one referencing the gateway by its Konnect ID",
			check:  byGatewayID(listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2)),
			others: []client.Object{listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1)},
			want:   clash("19092 on every address", "EventGatewayListener default/a"),
		},
		{
			name:   "next to one referencing the gateway by its Konnect ID",
			check:  listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2),
			others: []client.Object{byGatewayID(listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1))},
			want:   clash("19092 on every address", "EventGatewayListener default/a"),
		},
		{
			name:  "next to one referencing another gateway by its Konnect ID",
			check: listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2),
			others: []client.Object{func() client.Object {
				l := byGatewayID(listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1))
				l.SetGatewayID("other-gateway-id")
				return l
			}()},
		},
		{
			name:  "one referencing the gateway through another KonnectEventGateway",
			check: listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2),
			others: []client.Object{func() client.Object {
				l := listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1)
				l.Spec.ParentRef.Name = "mirror"
				return l
			}()},
			want: clash("19092 on every address", "EventGatewayListener default/a"),
		},
		{
			name:  "a listener of another gateway",
			check: listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2),
			others: []client.Object{func() client.Object {
				l := listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1)
				l.Spec.ParentRef.Name = "other"
				l.SetGatewayID("other-gateway-id")
				return l
			}()},
		},
		{
			name:  "a listener of another namespace isn't named",
			check: listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2),
			others: []client.Object{
				otherNamespaceListener(t, `[19092]`, 1),
				grantFrom("EventGatewayListener", "KonnectEventGateway", konnectv1alpha1.GroupVersion.Group),
			},
			want: clash("19092 on every address", "an EventGatewayListener of another namespace"),
		},
		{
			// It is never sent: it claims no port.
			name:   "a listener of another namespace no KongReferenceGrant lets in",
			check:  listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2),
			others: []client.Object{otherNamespaceListener(t, `["1-65535"]`, 1)},
		},
		{
			// Its port was sent before the CRD refused leading zeros.
			name:   "next to one in Konnect on a port with a leading zero",
			check:  listenerObject(t, "b", `["0.0.0.0"]`, `[9092]`, 1),
			others: []client.Object{sent(listenerObject(t, "a", `["0.0.0.0"]`, `["09092"]`, 2))},
			want:   clash("9092 on every address", "EventGatewayListener default/a"),
		},
		{
			// Stored before the CRD refused leading zeros, never sent: keg
			// reads its port as 9092.
			name:  "a port with a leading zero",
			check: listenerObject(t, "a", `["0.0.0.0"]`, `["09092"]`, 1),
		},
		{
			name:   "a port with a leading zero next to an older one on that port",
			check:  listenerObject(t, "b", `["0.0.0.0"]`, `["09092"]`, 2),
			others: []client.Object{listenerObject(t, "a", `["0.0.0.0"]`, `[9092]`, 1)},
			want:   clash("9092 on every address", "EventGatewayListener default/a"),
		},
		{
			// It will never be created.
			name:   "next to an older one never sent, being deleted",
			check:  listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2),
			others: []client.Object{deleting(listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1))},
		},
		{
			// It is in Konnect until its deletion there.
			name:   "next to one in Konnect being deleted",
			check:  listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 1),
			others: []client.Object{deleting(sent(listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 2)))},
			want:   clash("19092 on every address", "EventGatewayListener default/a"),
		},
		{
			// Its KongReferenceGrant was revoked: it stays in Konnect, and keeps
			// its port.
			name:   "a listener of another namespace in Konnect no KongReferenceGrant lets in any more",
			check:  listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 1),
			others: []client.Object{sent(otherNamespaceListener(t, `[19092]`, 2))},
			want:   clash("19092 on every address", "an EventGatewayListener of another namespace"),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cl := newListenerClient(append(tc.others, tc.check)...)
			err := checkEventGatewayListener(t.Context(), cl, tc.check)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())
			assert.ErrorAs(t, err, new(EventGatewayNotSentError))
		})
	}
}

func TestCheckEventGatewayListenerPolicy(t *testing.T) {
	t.Parallel()
	const second = `its port mapping forwarding on the EventGatewayListener "default/l" is already the one of EventGatewayListenerPolicy default/a`
	tests := []struct {
		name   string
		check  *configurationv1alpha1.EventGatewayListenerPolicy
		others []client.Object
		want   string
	}{
		{
			name:   "a second one by port mapping",
			check:  forwardObject(t, "b", "l", false, 2),
			others: []client.Object{forwardObject(t, "a", "l", false, 1)},
			want:   second,
		},
		{
			name:   "the older one keeps it",
			check:  forwardObject(t, "a", "l", false, 1),
			others: []client.Object{forwardObject(t, "b", "l", false, 2)},
		},
		{
			name:   "the older one, after a newer one in Konnect",
			check:  forwardObject(t, "b", "l", false, 2),
			others: []client.Object{sent(forwardObject(t, "a", "l", false, 3))},
			want:   second,
		},
		{
			name:   "the one in Konnect keeps it",
			check:  sent(forwardObject(t, "a", "l", false, 3)),
			others: []client.Object{forwardObject(t, "b", "l", false, 2)},
		},
		{
			name:   "the newer of two by port mapping in Konnect isn't checked",
			check:  sent(forwardObject(t, "b", "l", false, 2)),
			others: []client.Object{sent(forwardObject(t, "a", "l", false, 1))},
		},
		{
			name:   "one referencing the listener by its Konnect ID",
			check:  byListenerID(forwardObject(t, "b", "l", false, 2)),
			others: []client.Object{forwardObject(t, "a", "l", false, 1)},
			want:   `its port mapping forwarding on the EventGatewayListener "id-l" is already the one of EventGatewayListenerPolicy default/a`,
		},
		{
			name:   "next to one referencing the listener by its Konnect ID",
			check:  forwardObject(t, "b", "l", false, 2),
			others: []client.Object{byListenerID(forwardObject(t, "a", "l", false, 1))},
			want:   second,
		},
		{
			name:   "next to one referencing another listener by its Konnect ID",
			check:  forwardObject(t, "b", "l", false, 2),
			others: []client.Object{byListenerID(forwardObject(t, "a", "l2", false, 1))},
		},
		{
			// keg runs the first one, even disabled.
			name:   "next to an older one disabled",
			check:  forwardObject(t, "b", "l", false, 2),
			others: []client.Object{disabled(forwardObject(t, "a", "l", false, 1))},
			want:   second,
		},
		{
			name:   "disabled, next to an older one",
			check:  disabled(forwardObject(t, "b", "l", false, 2)),
			others: []client.Object{forwardObject(t, "a", "l", false, 1)},
			want:   second,
		},
		{
			name:   "SNI next to it",
			check:  forwardObject(t, "b", "l", true, 2),
			others: []client.Object{forwardObject(t, "a", "l", false, 1)},
		},
		{
			name:   "next to an older one by SNI",
			check:  forwardObject(t, "b", "l", false, 2),
			others: []client.Object{sent(forwardObject(t, "a", "l", true, 1))},
		},
		{
			name:  "one of another namespace no KongReferenceGrant lets in",
			check: forwardObject(t, "b", "l", false, 2),
			others: []client.Object{func() client.Object {
				p := forwardObject(t, "a", "l", false, 1)
				p.Namespace = "other"
				p.Spec.EventGatewayListenerRef.NamespacedRef.Namespace = new("default")
				return p
			}()},
		},
		{
			name:   "next to an older one never sent, being deleted",
			check:  forwardObject(t, "b", "l", false, 2),
			others: []client.Object{deleting(forwardObject(t, "a", "l", false, 1))},
		},
		{
			name:   "next to one in Konnect being deleted",
			check:  forwardObject(t, "b", "l", false, 1),
			others: []client.Object{deleting(sent(forwardObject(t, "a", "l", false, 2)))},
			want:   second,
		},
		{
			// Its KongReferenceGrant was revoked: it stays in Konnect, and keeps
			// the port mapping.
			name:  "one of another namespace in Konnect no KongReferenceGrant lets in any more",
			check: forwardObject(t, "b", "l", false, 1),
			others: []client.Object{func() client.Object {
				p := sent(forwardObject(t, "a", "l", false, 2))
				p.Namespace = "other"
				p.Spec.EventGatewayListenerRef.NamespacedRef.Namespace = new("default")
				return p
			}()},
			want: `its port mapping forwarding on the EventGatewayListener "default/l" is already the one of an EventGatewayListenerPolicy of another namespace`,
		},
		{
			name:  "one of another namespace a KongReferenceGrant lets in",
			check: forwardObject(t, "b", "l", false, 2),
			others: []client.Object{
				func() client.Object {
					p := forwardObject(t, "a", "l", false, 1)
					p.Namespace = "other"
					p.Spec.EventGatewayListenerRef.NamespacedRef.Namespace = new("default")
					return p
				}(),
				grantFrom("EventGatewayListenerPolicy", "EventGatewayListener", configurationv1alpha1.GroupVersion.Group),
			},
			want: `its port mapping forwarding on the EventGatewayListener "default/l" is already the one of an EventGatewayListenerPolicy of another namespace`,
		},
		{
			name:   "one on another listener",
			check:  forwardObject(t, "b", "l2", false, 2),
			others: []client.Object{forwardObject(t, "a", "l", false, 1)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cl := newListenerClient(append(tc.others, tc.check)...)
			err := checkEventGatewayListenerPolicy(t.Context(), cl, tc.check)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())
		})
	}
}

// countingRecorder counts the Konnect operations recorded.
type countingRecorder struct {
	operations int
}

func (r *countingRecorder) RecordKonnectEntityOperationSuccess(string, metrics.KonnectEntityOperation, string, time.Duration) {
	r.operations++
}

func (r *countingRecorder) RecordKonnectEntityOperationFailure(string, metrics.KonnectEntityOperation, string, time.Duration, int) {
	r.operations++
}

// TestEventGatewayListenerNotSent checks a listener not sent is Invalid, and
// records no Konnect operation, as none took place.
func TestEventGatewayListenerNotSent(t *testing.T) {
	t.Parallel()
	const reversed = `port range "19095-19092" starts after it ends`
	programmed := func(t *testing.T, l *configurationv1alpha1.EventGatewayListener) metav1.Condition {
		t.Helper()
		c, ok := k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, l)
		require.True(t, ok)
		return c
	}

	t.Run("create", func(t *testing.T) {
		t.Parallel()
		l := listenerObject(t, "a", `["0.0.0.0"]`, `["19095-19092"]`, 1)
		recorder := &countingRecorder{}
		_, err := Create(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), newListenerClient(l), recorder, l)
		require.ErrorAs(t, err, new(EventGatewayNotSentError))
		c := programmed(t, l)
		assert.Equal(t, metav1.ConditionFalse, c.Status)
		assert.Equal(t, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, c.Reason)
		assert.Equal(t, reversed, c.Message)
		assert.Zero(t, recorder.operations)
	})

	// An update isn't checked: Konnect holds the listener as its spec, which
	// can't change, so a clash Konnect holds stays as it is, and one deleted in
	// Konnect is created again as it was.
	t.Run("update of the newer of two in Konnect on one port", func(t *testing.T) {
		t.Parallel()
		a := sent(listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1))
		b := sent(listenerObject(t, "b", `["0.0.0.0"]`, `[19092]`, 2))
		sdk := sdkwrappermocks.NewMockSDKWrapperWithT(t)
		sdk.EventGatewayListenersSDK.EXPECT().UpdateEventGatewayListener(mock.Anything, mock.Anything).
			Return(&sdkkonnectops.UpdateEventGatewayListenerResponse{}, nil).Once()
		_, _, err := Update(t.Context(), sdk, time.Minute, newListenerClient(a, b), &countingRecorder{}, b, nil)
		require.NoError(t, err)
	})
}

// TestEventGatewayListenerCheckFailed checks a listener whose check fails,
// reading the cluster, returns the error, and records no Konnect create.
func TestEventGatewayListenerCheckFailed(t *testing.T) {
	t.Parallel()
	l := listenerObject(t, "a", `["0.0.0.0"]`, `[19092]`, 1)
	builder := fake.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(l).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
				return errors.New("the cache is unavailable")
			},
		})
	for _, opt := range slices.Concat(index.OptionsForEventGatewayListener(), index.OptionsForEventGatewayListenerKonnectIDs()) {
		builder = builder.WithIndex(opt.Object, opt.Field, opt.ExtractValueFn)
	}
	recorder := &countingRecorder{}
	_, err := Create(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), builder.Build(), recorder, l)
	require.ErrorContains(t, err, "failed to check whether it can be sent")
	require.ErrorContains(t, err, "the cache is unavailable")
	assert.False(t, IsNotSent(err))
	assert.Zero(t, recorder.operations)
	c, ok := k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, l)
	require.True(t, ok)
	assert.Equal(t, metav1.ConditionFalse, c.Status)
	assert.Contains(t, c.Message, "the cache is unavailable")
}
