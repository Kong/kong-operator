package ops

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	sdkkonnecterrs "github.com/Kong/sdk-konnect-go/models/sdkerrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	kcfgkonnect "github.com/kong/kong-operator/v2/api/konnect"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	sdkwrappermocks "github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

func newCheckClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	builder := fake.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(objs...)
	for _, opt := range index.OptionsForEventGatewayVirtualClusterKonnectIDs() {
		builder = builder.WithIndex(opt.Object, opt.Field, opt.ExtractValueFn)
	}
	return builder.Build()
}

func fromYAML[T any](t *testing.T, doc string) *T {
	t.Helper()
	obj := new(T)
	require.NoError(t, yaml.Unmarshal([]byte(doc), obj))
	return obj
}

// backendClusterObject is the backend cluster bc, in Konnect as bc-id,
// allowing anonymous virtual clusters or not.
func backendClusterObject(t *testing.T, allowAnonymous bool) *configurationv1alpha1.EventGatewayBackendCluster {
	allow := "Disabled"
	if allowAnonymous {
		allow = "Enabled"
	}
	bc := fromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, `
metadata: {name: bc, namespace: default}
spec:
  parentRef: {group: konnect.konghq.com, kind: KonnectEventGateway, name: gw}
  apiSpec:
    name: bc
    authentication: {type: anonymous, anonymous: {}}
    bootstrapServers: ["kafka:9092"]
    insecureAllowAnonymousVirtualClusterAuth: `+allow+`
    tls: {enabled: Disabled}
`)
	bc.SetKonnectID("bc-id")
	bc.SetGatewayID("gw-id")
	return held(bc)
}

// virtualClusterObject is the virtual cluster vc of bc, letting clients in
// anonymously, with the ACL mode, and in Konnect as vc-id when inKonnect.
func virtualClusterObject(t *testing.T, aclMode string, inKonnect bool) *configurationv1alpha1.EventGatewayVirtualCluster {
	vc := fromYAML[configurationv1alpha1.EventGatewayVirtualCluster](t, `
metadata: {name: vc, namespace: default}
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: bc}}
  apiSpec: {name: vc, aclMode: `+aclMode+`, authentication: [{type: anonymous}], dnsLabel: vc}
`)
	vc.SetEventGatewayBackendClusterID("bc-id")
	vc.SetGatewayID("gw-id")
	if inKonnect {
		vc.SetKonnectID("vc-id")
		held(vc)
	}
	return vc
}

// notAnonymous makes the virtual cluster let clients in with client
// certificates only.
func notAnonymous(vc *configurationv1alpha1.EventGatewayVirtualCluster) *configurationv1alpha1.EventGatewayVirtualCluster {
	vc.Spec.APISpec.Authentication = []configurationv1alpha1.VirtualClusterAuthenticationScheme{
		{Type: configurationv1alpha1.VirtualClusterAuthenticationSchemeTypeClientCertificate},
	}
	return vc
}

// aclPolicyObject is the ACL policy acls of vc, in Konnect when inKonnect.
func aclPolicyObject(t *testing.T, inKonnect bool) *configurationv1alpha1.EventGatewayVirtualClusterPolicy {
	p := fromYAML[configurationv1alpha1.EventGatewayVirtualClusterPolicy](t, `
metadata: {name: acls, namespace: default}
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: vc}}
  apiSpec:
    type: acls
    acls:
      name: acls
      config:
        rules:
        - action: allow
          resourceType: topic
          operations: [{name: read}]
          resourceNames: {type: stat, stat: [{match: orders}]}
`)
	p.SetVirtualClusterID("vc-id")
	if inKonnect {
		p.SetKonnectID("acls-id")
		held(p)
	}
	return p
}

// held makes the object Programmed for its generation: Konnect holds its
// spec.
func held[T interface {
	client.Object
	SetConditions([]metav1.Condition)
}](obj T) T {
	obj.SetGeneration(1)
	obj.SetConditions([]metav1.Condition{{
		Type: konnectv1alpha1.KonnectEntityProgrammedConditionType, Status: metav1.ConditionTrue,
		Reason: konnectv1alpha1.KonnectEntityProgrammedReasonProgrammed, ObservedGeneration: 1,
	}})
	return obj
}

// changed makes the spec of the object, held, one Konnect doesn't hold yet.
func changed[T client.Object](obj T) T {
	obj.SetGeneration(obj.GetGeneration() + 1)
	return obj
}

// fakeReader is what Konnect holds, by Konnect ID: an ID it has no entry for
// is one it holds none of. It records every read.
type fakeReader struct {
	bcs   map[string]*sdkkonnectcomp.BackendCluster
	vcs   map[string]*sdkkonnectcomp.VirtualCluster
	err   error
	reads []string
}

func (r *fakeReader) BackendCluster(_ context.Context, bc *configurationv1alpha1.EventGatewayBackendCluster) (*sdkkonnectcomp.BackendCluster, error) {
	r.reads = append(r.reads, "bc")
	return r.bcs[bc.GetKonnectID()], r.err
}

func (r *fakeReader) VirtualCluster(_ context.Context, vc *configurationv1alpha1.EventGatewayVirtualCluster) (*sdkkonnectcomp.VirtualCluster, error) {
	r.reads = append(r.reads, "vc")
	return r.vcs[vc.GetKonnectID()], r.err
}

// holds returns a reader holding bc-id allowing anonymous virtual clusters
// or not (nil: none), and vc-id letting clients in anonymously or not, with
// the ACL mode (vcACL empty: none).
func holds(bcAllows *bool, vcAnonymous bool, vcACL string) *fakeReader {
	r := &fakeReader{bcs: map[string]*sdkkonnectcomp.BackendCluster{}, vcs: map[string]*sdkkonnectcomp.VirtualCluster{}}
	if bcAllows != nil {
		r.bcs["bc-id"] = &sdkkonnectcomp.BackendCluster{InsecureAllowAnonymousVirtualClusterAuth: bcAllows}
	}
	if vcACL != "" {
		auth := sdkkonnectcomp.VirtualClusterAuthenticationSensitiveDataAwareScheme{
			VirtualClusterAuthenticationClientCertificate: &sdkkonnectcomp.VirtualClusterAuthenticationClientCertificate{},
		}
		if vcAnonymous {
			auth = sdkkonnectcomp.VirtualClusterAuthenticationSensitiveDataAwareScheme{
				VirtualClusterAuthenticationAnonymous: &sdkkonnectcomp.VirtualClusterAuthenticationAnonymous{},
			}
		}
		r.vcs["vc-id"] = &sdkkonnectcomp.VirtualCluster{
			Authentication: []sdkkonnectcomp.VirtualClusterAuthenticationSensitiveDataAwareScheme{auth},
			ACLMode:        sdkkonnectcomp.VirtualClusterACLMode(vcACL),
		}
	}
	return r
}

var (
	allowing    = new(true)
	disallowing = new(false)
)

// TestCheckEventGatewayVirtualCluster checks a virtual cluster is decided on
// what Konnect holds of it and of its backend cluster, as on an
// OnPremEventGateway on what was sent, reading Konnect only for an object not
// Programmed for its generation, of a pair a rule could apply to.
func TestCheckEventGatewayVirtualCluster(t *testing.T) {
	t.Parallel()
	anonymousMessage := "it lets clients in anonymously, which its backend cluster, EventGatewayBackendCluster default/bc, " +
		"doesn't allow (spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth)"
	aclMessage := "its spec.apiSpec.aclMode is passthrough, and EventGatewayVirtualClusterPolicy default/acls is an ACL policy of it"
	stillHeldMessage := "it lets clients in anonymously, and Konnect still holds its backend cluster, EventGatewayBackendCluster default/bc, " +
		"not allowing it (spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth): it is sent once Konnect holds " +
		"EventGatewayBackendCluster default/bc as it is now"
	for _, tc := range []struct {
		name    string
		vc      *configurationv1alpha1.EventGatewayVirtualCluster
		others  []client.Object
		holds   *fakeReader
		message string
		reads   []string
	}{
		{name: "new, anonymous on a backend cluster held disallowing it", vc: virtualClusterObject(t, "enforce_on_gateway", false),
			others: []client.Object{backendClusterObject(t, false)}, message: anonymousMessage},
		{name: "new, anonymous on a backend cluster held allowing it", vc: virtualClusterObject(t, "enforce_on_gateway", false),
			others: []client.Object{backendClusterObject(t, true)}},
		{name: "held, anonymous on a backend cluster switching to disallow it", vc: virtualClusterObject(t, "enforce_on_gateway", true),
			others: []client.Object{changed(backendClusterObject(t, false))}, holds: holds(allowing, false, ""), reads: []string{"bc"}},
		{name: "held, anonymous on a backend cluster held disallowing it: both held so, the virtual cluster is left out",
			vc: virtualClusterObject(t, "enforce_on_gateway", true), others: []client.Object{backendClusterObject(t, false)}, message: anonymousMessage},
		// One apply switches the backend cluster to disallow it and edits the
		// virtual cluster, held anonymous: the backend cluster changed, as on
		// an OnPremEventGateway.
		{name: "edited, held anonymous, on a backend cluster switching to disallow it", vc: changed(virtualClusterObject(t, "enforce_on_gateway", true)),
			others: []client.Object{changed(backendClusterObject(t, false))}, holds: holds(allowing, true, "enforce_on_gateway"), reads: []string{"vc", "bc"}},
		{name: "switching to anonymous, on a backend cluster switching to disallow it", vc: changed(virtualClusterObject(t, "enforce_on_gateway", true)),
			others: []client.Object{changed(backendClusterObject(t, false))}, holds: holds(allowing, false, "enforce_on_gateway"),
			message: anonymousMessage, reads: []string{"vc"}},
		{name: "switching to anonymous, on a backend cluster held disallowing it", vc: changed(virtualClusterObject(t, "enforce_on_gateway", true)),
			others: []client.Object{backendClusterObject(t, false)}, holds: holds(nil, false, "enforce_on_gateway"),
			message: anonymousMessage, reads: []string{"vc"}},
		{name: "held nowhere, as Konnect holds none of it", vc: changed(virtualClusterObject(t, "enforce_on_gateway", true)),
			others: []client.Object{backendClusterObject(t, false)}, holds: holds(nil, false, ""), message: anonymousMessage, reads: []string{"vc"}},
		// Konnect still holds the backend cluster not allowing it.
		{name: "new, anonymous on a backend cluster switching to allow it", vc: virtualClusterObject(t, "enforce_on_gateway", false),
			others: []client.Object{changed(backendClusterObject(t, true))}, holds: holds(disallowing, false, ""),
			message: stillHeldMessage, reads: []string{"bc"}},
		{name: "edited, anonymous on a backend cluster allowing it, edited", vc: changed(virtualClusterObject(t, "enforce_on_gateway", true)),
			others: []client.Object{changed(backendClusterObject(t, true))}, holds: holds(allowing, true, "enforce_on_gateway"), reads: []string{"bc"}},
		{name: "held, anonymous on a backend cluster switching to allow it", vc: virtualClusterObject(t, "enforce_on_gateway", true),
			others: []client.Object{changed(backendClusterObject(t, true))}},
		{name: "switched to passthrough with an ACL policy held", vc: changed(virtualClusterObject(t, "passthrough", true)),
			others: []client.Object{backendClusterObject(t, true), aclPolicyObject(t, true)}, holds: holds(nil, true, "enforce_on_gateway"),
			message: aclMessage, reads: []string{"vc"}},
		{name: "edited, held passthrough, with an ACL policy held: both held so", vc: changed(virtualClusterObject(t, "passthrough", true)),
			others: []client.Object{backendClusterObject(t, true), aclPolicyObject(t, true)}, holds: holds(nil, true, "passthrough"), reads: []string{"vc"}},
		{name: "held passthrough with an ACL policy held: both held so", vc: virtualClusterObject(t, "passthrough", true),
			others: []client.Object{backendClusterObject(t, true), aclPolicyObject(t, true)}},
		{name: "switched to passthrough with an ACL policy not in Konnect", vc: changed(virtualClusterObject(t, "passthrough", true)),
			others: []client.Object{backendClusterObject(t, true), aclPolicyObject(t, false)}},
		{name: "enforcing with an ACL policy", vc: changed(virtualClusterObject(t, "enforce_on_gateway", true)),
			others: []client.Object{backendClusterObject(t, true), aclPolicyObject(t, true)}},
		{name: "breaking both rules reports the anonymous one", vc: changed(virtualClusterObject(t, "passthrough", true)),
			others: []client.Object{backendClusterObject(t, false), aclPolicyObject(t, true)}, holds: holds(nil, false, "enforce_on_gateway"),
			message: anonymousMessage, reads: []string{"vc"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := tc.holds
			if r == nil {
				r = &fakeReader{}
			}
			err := checkEventGatewayVirtualCluster(t.Context(), newCheckClient(t, tc.others...), r, tc.vc)
			assert.Equal(t, tc.reads, r.reads, "the reads of Konnect")
			if tc.message == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorAs(t, err, new(EventGatewayNotSentError))
			assert.EqualError(t, err, tc.message)
		})
	}

	t.Run("a read that fails sends nothing, and is no reason not to send", func(t *testing.T) {
		t.Parallel()
		r := &fakeReader{err: errors.New("konnect unavailable")}
		err := checkEventGatewayVirtualCluster(t.Context(), newCheckClient(t, backendClusterObject(t, false)), r,
			changed(virtualClusterObject(t, "enforce_on_gateway", true)))
		require.EqualError(t, err, "konnect unavailable")
		assert.False(t, IsNotSent(err))
	})
}

// TestCheckEventGatewayBackendCluster checks a backend cluster is decided on
// what Konnect holds of it and of its virtual clusters, reading Konnect only
// for an object not Programmed for its generation, of a pair the anonymous
// rule could apply to.
func TestCheckEventGatewayBackendCluster(t *testing.T) {
	t.Parallel()
	message := "it doesn't allow virtual clusters letting clients in anonymously " +
		"(spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth), and EventGatewayVirtualCluster default/vc does"
	stillHeldMessage := "it doesn't allow virtual clusters letting clients in anonymously " +
		"(spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth), and Konnect still holds EventGatewayVirtualCluster default/vc " +
		"doing so: it is sent once Konnect holds EventGatewayVirtualCluster default/vc as it is now"
	for _, tc := range []struct {
		name    string
		bc      *configurationv1alpha1.EventGatewayBackendCluster
		vc      *configurationv1alpha1.EventGatewayVirtualCluster
		holds   *fakeReader
		message string
		reads   []string
	}{
		{name: "switching to disallow, an anonymous virtual cluster held",
			bc: changed(backendClusterObject(t, false)), vc: virtualClusterObject(t, "enforce_on_gateway", true),
			holds: holds(allowing, false, ""), message: message, reads: []string{"bc"}},
		{name: "switching to disallow, the anonymous virtual cluster not in Konnect",
			bc: changed(backendClusterObject(t, false)), vc: virtualClusterObject(t, "enforce_on_gateway", false)},
		{name: "held disallowing, an anonymous virtual cluster held: the virtual cluster is left out",
			bc: backendClusterObject(t, false), vc: virtualClusterObject(t, "enforce_on_gateway", true)},
		{name: "allowing", bc: changed(backendClusterObject(t, true)), vc: virtualClusterObject(t, "enforce_on_gateway", true)},
		// One apply switches the backend cluster to disallow it and edits the
		// anonymous virtual cluster: Konnect holds the virtual cluster
		// anonymous, so the backend cluster isn't sent, as on an
		// OnPremEventGateway.
		{name: "switching to disallow, an anonymous virtual cluster edited",
			bc: changed(backendClusterObject(t, false)), vc: changed(virtualClusterObject(t, "enforce_on_gateway", true)),
			holds: holds(allowing, true, "enforce_on_gateway"), message: message, reads: []string{"bc", "vc"}},
		// An edit of a backend cluster held disallowing, while a virtual cluster
		// switching to anonymous isn't sent: Konnect holds the virtual cluster
		// not anonymous, so the backend cluster is sent.
		{name: "edited, held disallowing, a virtual cluster switching to anonymous",
			bc: changed(backendClusterObject(t, false)), vc: changed(virtualClusterObject(t, "enforce_on_gateway", true)),
			holds: holds(disallowing, false, "enforce_on_gateway"), reads: []string{"bc"}},
		// A virtual cluster never anonymous, not Programmed for its generation,
		// e.g. not sent for another rule, doesn't keep it from being sent.
		{name: "edited, held disallowing, a virtual cluster not anonymous, not Programmed for its generation",
			bc: changed(backendClusterObject(t, false)), vc: changed(notAnonymous(virtualClusterObject(t, "enforce_on_gateway", true))),
			holds: holds(disallowing, false, "passthrough"), reads: []string{"bc"}},
		{name: "switching to disallow, a virtual cluster held not anonymous, not Programmed for its generation",
			bc: changed(backendClusterObject(t, false)), vc: changed(notAnonymous(virtualClusterObject(t, "enforce_on_gateway", true))),
			holds: holds(allowing, false, "passthrough"), reads: []string{"bc", "vc"}},
		// Konnect still holds the virtual cluster anonymous.
		{name: "switching to disallow, a virtual cluster switching away from anonymous",
			bc: changed(backendClusterObject(t, false)), vc: changed(notAnonymous(virtualClusterObject(t, "enforce_on_gateway", true))),
			holds: holds(allowing, true, "enforce_on_gateway"), message: stillHeldMessage, reads: []string{"bc", "vc"}},
		{name: "switching to disallow, a virtual cluster held not anonymous",
			bc: changed(backendClusterObject(t, false)), vc: notAnonymous(virtualClusterObject(t, "enforce_on_gateway", true))},
		{name: "switching to disallow, a virtual cluster not anonymous not in Konnect",
			bc: changed(backendClusterObject(t, false)), vc: notAnonymous(virtualClusterObject(t, "enforce_on_gateway", false))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := tc.holds
			if r == nil {
				r = &fakeReader{}
			}
			err := checkEventGatewayBackendCluster(t.Context(), newCheckClient(t, tc.vc), r, tc.bc)
			assert.Equal(t, tc.reads, r.reads, "the reads of Konnect")
			if tc.message == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorAs(t, err, new(EventGatewayNotSentError))
			assert.EqualError(t, err, tc.message)
		})
	}

	t.Run("names a virtual cluster of another namespace without its namespace", func(t *testing.T) {
		t.Parallel()
		vc := virtualClusterObject(t, "enforce_on_gateway", true)
		vc.Namespace = "other"
		err := checkEventGatewayBackendCluster(t.Context(), newCheckClient(t, vc), holds(allowing, false, ""), changed(backendClusterObject(t, false)))
		assert.EqualError(t, err, "it doesn't allow virtual clusters letting clients in anonymously "+
			"(spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth), and an EventGatewayVirtualCluster of another namespace does")
	})

	t.Run("a read that fails sends nothing, and is no reason not to send", func(t *testing.T) {
		t.Parallel()
		r := &fakeReader{err: errors.New("konnect unavailable")}
		err := checkEventGatewayBackendCluster(t.Context(), newCheckClient(t, virtualClusterObject(t, "enforce_on_gateway", true)), r,
			changed(backendClusterObject(t, false)))
		require.EqualError(t, err, "konnect unavailable")
		assert.False(t, IsNotSent(err))
	})
}

// TestEventGatewayCheckStable checks a refused object, checked again with
// nothing changed, is refused with the same message, so that its condition
// doesn't change and triggers no reconcile, and reads Konnect as much each
// time.
func TestEventGatewayCheckStable(t *testing.T) {
	t.Parallel()
	bc := changed(backendClusterObject(t, false))
	vc := changed(notAnonymous(virtualClusterObject(t, "enforce_on_gateway", true)))
	cl := newCheckClient(t, vc)
	r := holds(allowing, true, "enforce_on_gateway")
	first := checkEventGatewayBackendCluster(t.Context(), cl, r, bc)
	require.True(t, IsNotSent(first))
	readsPerCheck := len(r.reads)
	for range 3 {
		again := checkEventGatewayBackendCluster(t.Context(), cl, r, bc)
		assert.Equal(t, first, again)
	}
	assert.Len(t, r.reads, 4*readsPerCheck)
}

// TestCheckEventGatewayVirtualClusterPolicy checks an ACL policy is left out
// only when not in Konnect yet, on a passthrough virtual cluster: one in
// Konnect is held as an ACL policy, unchanged for the rule.
func TestCheckEventGatewayVirtualClusterPolicy(t *testing.T) {
	t.Parallel()

	t.Run("new, on a passthrough virtual cluster", func(t *testing.T) {
		t.Parallel()
		cl := newCheckClient(t, virtualClusterObject(t, "passthrough", true))
		err := checkEventGatewayVirtualClusterPolicy(t.Context(), cl, aclPolicyObject(t, false))
		require.ErrorAs(t, err, new(EventGatewayNotSentError))
		assert.EqualError(t, err, "it is an ACL policy, and its virtual cluster, EventGatewayVirtualCluster default/vc, has spec.apiSpec.aclMode passthrough")
	})

	t.Run("held, on a virtual cluster switched to passthrough", func(t *testing.T) {
		t.Parallel()
		cl := newCheckClient(t, changed(virtualClusterObject(t, "passthrough", true)))
		require.NoError(t, checkEventGatewayVirtualClusterPolicy(t.Context(), cl, aclPolicyObject(t, true)))
	})

	t.Run("edited, on a virtual cluster switched to passthrough", func(t *testing.T) {
		t.Parallel()
		cl := newCheckClient(t, changed(virtualClusterObject(t, "passthrough", true)))
		require.NoError(t, checkEventGatewayVirtualClusterPolicy(t.Context(), cl, changed(aclPolicyObject(t, true))))
	})

	t.Run("new, on an enforcing virtual cluster", func(t *testing.T) {
		t.Parallel()
		cl := newCheckClient(t, virtualClusterObject(t, "enforce_on_gateway", true))
		require.NoError(t, checkEventGatewayVirtualClusterPolicy(t.Context(), cl, aclPolicyObject(t, false)))
	})
}

// TestEventGatewayRequestNotPEM checks a request whose certificate, key or
// CA isn't PEM isn't sent, on a create as on an update: the generated op
// checks the request it built, it is Invalid, and records no Konnect
// operation.
func TestEventGatewayRequestNotPEM(t *testing.T) {
	t.Parallel()
	bundle := func(ca string) *configurationv1alpha1.EventGatewayTLSTrustBundle {
		b := fromYAML[configurationv1alpha1.EventGatewayTLSTrustBundle](t, `
metadata: {name: bundle, namespace: default}
spec:
  gatewayRef: {type: namespacedRef, namespacedRef: {name: gw}}
  apiSpec:
    name: bundle
    config: {trustedCa: {type: inline, value: `+strconv.Quote(ca)+`}}
`)
		b.SetGatewayID("gateway-id")
		return b
	}
	notPEM := func(t *testing.T, err error, message string, obj k8sutils.ConditionsAware, recorder *countingRecorder) {
		t.Helper()
		require.True(t, IsNotSent(err), err)
		assert.EqualError(t, err, message)
		c, ok := k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, obj)
		require.True(t, ok)
		assert.Equal(t, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, c.Reason)
		assert.Zero(t, recorder.operations)
	}

	t.Run("create of a trust bundle", func(t *testing.T) {
		t.Parallel()
		b, recorder := bundle("not a certificate"), &countingRecorder{}
		_, err := Create(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), newCheckClient(t, b), recorder, b)
		notPEM(t, err, "spec.apiSpec.config.trustedCa isn't PEM: it holds no PEM certificate", b, recorder)
	})

	t.Run("update of a trust bundle", func(t *testing.T) {
		t.Parallel()
		b, recorder := bundle("not a certificate"), &countingRecorder{}
		b.SetKonnectID("bundle-id")
		_, _, err := Update(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), time.Minute, newCheckClient(t, b), recorder, b, nil)
		notPEM(t, err, "spec.apiSpec.config.trustedCa isn't PEM: it holds no PEM certificate", b, recorder)
	})

	t.Run("create of a backend cluster", func(t *testing.T) {
		t.Parallel()
		bc, recorder := backendClusterObject(t, true), &countingRecorder{}
		bc.SetKonnectID("")
		bc.SetGatewayID("gateway-id")
		bc.Spec.APISpec.TLS.Enabled = "Enabled"
		bc.Spec.APISpec.TLS.CaBundle = "not a certificate"
		_, err := Create(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), newCheckClient(t, bc), recorder, bc)
		notPEM(t, err, "spec.apiSpec.tls.caBundle isn't PEM: it holds no PEM certificate", bc, recorder)
	})
}

// TestEventGatewayNotSentAcrossObjects checks an object the check refuses
// isn't sent, on a create as on an update: it is Invalid, and records no
// Konnect operation.
func TestEventGatewayNotSentAcrossObjects(t *testing.T) {
	t.Parallel()
	invalid := func(t *testing.T, obj k8sutils.ConditionsAware) {
		t.Helper()
		c, ok := k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, obj)
		require.True(t, ok)
		assert.Equal(t, metav1.ConditionFalse, c.Status)
		assert.Equal(t, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, c.Reason)
	}

	t.Run("create of an ACL policy on a passthrough virtual cluster", func(t *testing.T) {
		t.Parallel()
		p := aclPolicyObject(t, false)
		recorder := &countingRecorder{}
		_, err := Create(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t),
			newCheckClient(t, virtualClusterObject(t, "passthrough", true), p), recorder, p)
		require.True(t, IsNotSent(err))
		invalid(t, p)
		assert.Zero(t, recorder.operations)
	})

	t.Run("update of a virtual cluster to passthrough with an ACL policy in Konnect", func(t *testing.T) {
		t.Parallel()
		vc := changed(virtualClusterObject(t, "passthrough", true))
		recorder := &countingRecorder{}
		sdk := sdkwrappermocks.NewMockSDKWrapperWithT(t)
		// Not Programmed for its generation: what Konnect holds is read.
		sdk.EventGatewayVirtualClustersSDK.EXPECT().GetEventGatewayVirtualCluster(mock.Anything, "gw-id", "vc-id").
			Return(&sdkkonnectops.GetEventGatewayVirtualClusterResponse{
				VirtualCluster: &sdkkonnectcomp.VirtualCluster{ACLMode: sdkkonnectcomp.VirtualClusterACLModeEnforceOnGateway},
			}, nil).Once()
		_, _, err := Update(t.Context(), sdk, time.Minute,
			newCheckClient(t, backendClusterObject(t, true), vc, aclPolicyObject(t, true)), recorder, vc, nil)
		require.True(t, IsNotSent(err))
		invalid(t, vc)
		assert.Zero(t, recorder.operations)
	})
}

// TestEventGatewayCheckFailedOnUpdate checks an update whose check fails,
// reading the cluster or Konnect, returns the error, records no Konnect
// update, and tells it as a failed update would.
func TestEventGatewayCheckFailedOnUpdate(t *testing.T) {
	t.Parallel()
	vc := changed(virtualClusterObject(t, "enforce_on_gateway", true))
	builder := fake.NewClientBuilder().WithScheme(scheme.Get()).WithObjects(vc).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
				return errors.New("the cache is unavailable")
			},
		})
	for _, opt := range index.OptionsForEventGatewayVirtualClusterKonnectIDs() {
		builder = builder.WithIndex(opt.Object, opt.Field, opt.ExtractValueFn)
	}
	recorder := &countingRecorder{}
	_, _, err := Update(t.Context(), sdkwrappermocks.NewMockSDKWrapperWithT(t), time.Minute, builder.Build(), recorder, vc, nil)
	require.ErrorContains(t, err, "failed to check whether it can be sent: the cache is unavailable")
	assert.False(t, IsNotSent(err))
	assert.Zero(t, recorder.operations)
	failedToUpdate(t, vc, "the cache is unavailable")
}

// failedToUpdate checks obj tells, on its Programmed condition, it failed to
// be updated, with a message holding text.
func failedToUpdate(t *testing.T, obj k8sutils.ConditionsAware, text string) {
	t.Helper()
	c, ok := k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, obj)
	require.True(t, ok)
	assert.Equal(t, metav1.ConditionFalse, c.Status)
	assert.Equal(t, string(kcfgkonnect.KonnectEntitiesFailedToUpdateReason), c.Reason)
	assert.Contains(t, c.Message, text)
}

// TestEventGatewayReadFailedOnUpdate checks an update whose read of Konnect
// fails, e.g. with an expired token, isn't sent and tells the Konnect error
// as a failed update would.
func TestEventGatewayReadFailedOnUpdate(t *testing.T) {
	t.Parallel()
	vc := changed(virtualClusterObject(t, "passthrough", true))
	sdk := sdkwrappermocks.NewMockSDKWrapperWithT(t)
	sdk.EventGatewayVirtualClustersSDK.EXPECT().GetEventGatewayVirtualCluster(mock.Anything, "gw-id", "vc-id").
		Return(nil, &sdkkonnecterrs.SDKError{StatusCode: 401, Message: "Unauthorized"}).Once()
	recorder := &countingRecorder{}
	_, _, err := Update(t.Context(), sdk, time.Minute,
		newCheckClient(t, backendClusterObject(t, true), vc, aclPolicyObject(t, true)), recorder, vc, nil)
	require.ErrorContains(t, err, "failed to check whether it can be sent")
	assert.False(t, IsNotSent(err))
	assert.Zero(t, recorder.operations)
	failedToUpdate(t, vc, "Unauthorized")
}

func TestWithAnonymousRuleLock(t *testing.T) {
	t.Parallel()

	t.Run("the checks and sends of one backend cluster run one at a time", func(t *testing.T) {
		t.Parallel()
		held, release, second := make(chan struct{}), make(chan struct{}), make(chan struct{})
		go func() {
			_ = withAnonymousRuleLock("bc-lock-test", func() error {
				close(held)
				<-release
				return nil
			})
		}()
		<-held
		go func() {
			_ = withAnonymousRuleLock("bc-lock-test", func() error {
				close(second)
				return nil
			})
		}()
		select {
		case <-second:
			t.Fatal("the second ran while the first held the lock")
		case <-time.After(200 * time.Millisecond):
		}
		close(release)
		select {
		case <-second:
		case <-time.After(5 * time.Second):
			t.Fatal("the second didn't run once the first released the lock")
		}
	})

	t.Run("with no backend cluster in Konnect, no lock is taken", func(t *testing.T) {
		t.Parallel()
		ran := false
		require.NoError(t, withAnonymousRuleLock("", func() error {
			// Taking no lock, a nested one with no ID can't wait on it.
			return withAnonymousRuleLock("", func() error {
				ran = true
				return nil
			})
		}))
		assert.True(t, ran)
	})
}
