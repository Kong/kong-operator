package onprem

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
)

// acrossFixture builds the configuration of a gateway from the objects given
// only.
type acrossFixture struct {
	schemaRegistryFixture
}

func newAcrossFixture(t *testing.T) acrossFixture {
	return acrossFixture{newSchemaRegistryFixture(t)}
}

// build builds the configuration of the objects after sent, or with nothing
// known to have been sent when sent is nil.
func (f acrossFixture) build(sent *gwadminapi.GatewayEntitySet, objs ...client.Object) configuration {
	f.t.Helper()
	cfg, err := buildConfigurationAfter(f.t.Context(), newFakeClient(f.t, objs...), f.gateway, "", sent)
	require.NoError(f.t, err)
	return cfg
}

// sent returns the entities of the configuration of the objects, which must
// be pushable, as the last configuration gw-admin accepted.
func (f acrossFixture) sent(objs ...client.Object) *gwadminapi.GatewayEntitySet {
	f.t.Helper()
	cfg := f.build(nil, objs...)
	require.NoError(f.t, cfg.blocked(), "the configuration sent can be pushed")
	return &cfg.entities
}

// backendCluster is the backend cluster bc, allowing anonymous virtual
// clusters or not.
func (f acrossFixture) backendCluster(allowAnonymous bool) *configurationv1alpha1.EventGatewayBackendCluster {
	allow := "Disabled"
	if allowAnonymous {
		allow = "Enabled"
	}
	return fromYAML[configurationv1alpha1.EventGatewayBackendCluster](f.t, f.at(0), `
metadata: {name: bc}
spec:
  parentRef: {group: eventgateway.konghq.com, kind: OnPremEventGateway, name: gateway}
  apiSpec:
    name: bc
    authentication: {type: anonymous, anonymous: {}}
    bootstrapServers: ["kafka:9092"]
    insecureAllowAnonymousVirtualClusterAuth: `+allow+`
    tls: {enabled: Disabled}
`)
}

// virtualCluster is the virtual cluster vc of bc, letting clients in
// anonymously, and enforcing ACLs.
func (f acrossFixture) virtualCluster() *configurationv1alpha1.EventGatewayVirtualCluster {
	return fromYAML[configurationv1alpha1.EventGatewayVirtualCluster](f.t, f.at(1), `
metadata: {name: vc}
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: bc}}
  apiSpec: {name: vc, aclMode: enforce_on_gateway, authentication: [{type: anonymous}], dnsLabel: vc}
`)
}

// acls is the ACL policy acls of vc.
func (f acrossFixture) acls() *configurationv1alpha1.EventGatewayVirtualClusterPolicy {
	return fromYAML[configurationv1alpha1.EventGatewayVirtualClusterPolicy](f.t, f.at(2), `
metadata: {name: acls}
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
}

// TestAnonymousVirtualCluster checks a virtual cluster letting clients in
// anonymously isn't sent on a backend cluster that doesn't allow it, as keg
// refuses the whole configuration, and that of the two the one that changed
// since it was sent reports it.
func TestAnonymousVirtualCluster(t *testing.T) {
	f := newAcrossFixture(t)
	vcMessage := `it lets clients in anonymously, which its backend cluster, EventGatewayBackendCluster ` + ns + `/bc, ` +
		`doesn't allow (spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth)`

	t.Run("never sent, the virtual cluster is only left out", func(t *testing.T) {
		cfg := f.build(nil, f.backendCluster(false), f.virtualCluster())
		assert.Equal(t, map[string]string{"EventGatewayVirtualCluster vc": vcMessage}, excludedMessages(cfg))
		assert.Equal(t, map[string]bool{"EventGatewayVirtualCluster vc": false}, excludedBlocking(cfg))
		require.NoError(t, cfg.blocked())
		assert.Len(t, cfg.entities.BackendClusters, 1)
	})

	// disallowing returns the backend cluster no longer allowing anonymous
	// virtual clusters.
	disallowing := func(bc *configurationv1alpha1.EventGatewayBackendCluster) *configurationv1alpha1.EventGatewayBackendCluster {
		changed := bc.DeepCopy()
		changed.Spec.APISpec.InsecureAllowAnonymousVirtualClusterAuth = "Disabled"
		return changed
	}

	t.Run("the backend cluster that no longer allows it stops the push", func(t *testing.T) {
		bc, vc := f.backendCluster(true), f.virtualCluster()
		sent := f.sent(bc, vc)
		cfg := f.build(sent, disallowing(bc), vc)
		assert.Equal(t, "it doesn't allow virtual clusters letting clients in anonymously "+
			"(spec.apiSpec.insecureAllowAnonymousVirtualClusterAuth), and EventGatewayVirtualCluster "+ns+"/vc does",
			excludedMessages(cfg)["EventGatewayBackendCluster bc"])
		assert.True(t, excludedBlocking(cfg)["EventGatewayBackendCluster bc"])
		require.Error(t, cfg.blocked())
	})

	t.Run("of the virtual clusters it no longer allows, it names the first", func(t *testing.T) {
		bc, vc := f.backendCluster(true), f.virtualCluster()
		other := vc.DeepCopy()
		other.Name, other.UID = "a-first", types.UID(uuid.NewString())
		other.Spec.APISpec.Name, other.Spec.APISpec.DNSLabel = "a-first", "a-first"
		sent := f.sent(bc, vc, other)
		cfg := f.build(sent, disallowing(bc), vc, other)
		assert.Contains(t, excludedMessages(cfg)["EventGatewayBackendCluster bc"], "EventGatewayVirtualCluster "+ns+"/a-first does")
	})

	t.Run("both sent so, the virtual cluster stops the push", func(t *testing.T) {
		bc, vc := f.backendCluster(true), f.virtualCluster()
		sent := f.sent(bc, vc)
		sent.BackendClusters[0].InsecureAllowAnonymousVirtualClusterAuth = new(false)
		cfg := f.build(sent, disallowing(bc), vc)
		assert.Equal(t, map[string]string{"EventGatewayVirtualCluster vc": vcMessage}, excludedMessages(cfg))
		assert.Equal(t, map[string]bool{"EventGatewayVirtualCluster vc": true}, excludedBlocking(cfg))
	})

	t.Run("left out, it keeps no DNS label from a newer virtual cluster", func(t *testing.T) {
		allowing := f.backendCluster(true)
		allowing.Name, allowing.Spec.APISpec.Name = "allowing", "allowing"
		newer := fromYAML[configurationv1alpha1.EventGatewayVirtualCluster](t, f.at(5), `
metadata: {name: newer}
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: allowing}}
  apiSpec: {name: newer, aclMode: enforce_on_gateway, authentication: [{type: anonymous}], dnsLabel: vc}
`)
		cfg := f.build(nil, f.backendCluster(false), f.virtualCluster(), allowing, newer)
		assert.Equal(t, map[string]string{"EventGatewayVirtualCluster vc": vcMessage}, excludedMessages(cfg))
		require.Len(t, cfg.entities.VirtualClusters, 1)
		assert.Equal(t, "newer", cfg.entities.VirtualClusters[0].Name)
	})

	t.Run("allowed, it is sent", func(t *testing.T) {
		cfg := f.build(nil, f.backendCluster(true), f.virtualCluster())
		assert.Empty(t, excludedMessages(cfg))
	})
}

// TestACLPolicyOnPassthrough checks an ACL policy isn't sent on a virtual
// cluster with aclMode passthrough, as Konnect refuses it, that of the two the
// one that changed since it was sent reports it, and that the two sent so stay
// as they are, as keg enforces the policy.
// A virtual cluster the cache shows only once the checks across objects
// listed the virtual clusters isn't sent unchecked: it is built again.
func TestAnonymousVirtualClusterCreatedDuringTheBuild(t *testing.T) {
	f := newAcrossFixture(t)
	lists := 0
	cl := newFakeClientWithInterceptor(t, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if err := c.List(ctx, list, opts...); err != nil {
				return err
			}
			if vcs, ok := list.(*configurationv1alpha1.EventGatewayVirtualClusterList); ok {
				lists++
				if lists == 1 {
					vcs.Items = nil
				}
			}
			return nil
		},
	}, f.backendCluster(false), f.virtualCluster())
	cfg, err := buildConfiguration(t.Context(), cl, f.gateway, "")
	require.NoError(t, err)
	require.True(t, apierrors.IsConflict(cfg.unchecked(f.gateway)), "got %v", cfg.unchecked(f.gateway))

	cfg, err = buildConfiguration(t.Context(), cl, f.gateway, "")
	require.NoError(t, err)
	require.NoError(t, cfg.unchecked(f.gateway))
	assert.Empty(t, cfg.entities.VirtualClusters)
	assert.Equal(t, map[string]bool{"EventGatewayVirtualCluster vc": false}, excludedBlocking(cfg))
}

// An ACL policy the cache shows only once the checks across objects listed
// the policies isn't sent unchecked either.
func TestACLPolicyCreatedDuringTheBuild(t *testing.T) {
	f := newAcrossFixture(t)
	passthrough := f.virtualCluster()
	passthrough.Spec.APISpec.AclMode = "passthrough"
	lists := 0
	cl := newFakeClientWithInterceptor(t, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if err := c.List(ctx, list, opts...); err != nil {
				return err
			}
			if policies, ok := list.(*configurationv1alpha1.EventGatewayVirtualClusterPolicyList); ok {
				lists++
				if lists == 1 {
					policies.Items = nil
				}
			}
			return nil
		},
	}, f.backendCluster(true), passthrough, f.acls())
	cfg, err := buildConfiguration(t.Context(), cl, f.gateway, "")
	require.NoError(t, err)
	require.True(t, apierrors.IsConflict(cfg.unchecked(f.gateway)), "got %v", cfg.unchecked(f.gateway))

	cfg, err = buildConfiguration(t.Context(), cl, f.gateway, "")
	require.NoError(t, err)
	require.NoError(t, cfg.unchecked(f.gateway))
	require.Len(t, cfg.entities.VirtualClusters, 1)
	assert.Empty(t, cfg.entities.VirtualClusters[0].ClusterPolicies)
}

func TestACLPolicyOnPassthrough(t *testing.T) {
	f := newAcrossFixture(t)
	bc, enforcing, acls := f.backendCluster(true), f.virtualCluster(), f.acls()
	passthrough := enforcing.DeepCopy()
	passthrough.Spec.APISpec.AclMode = "passthrough"

	t.Run("never sent, the policy is only left out", func(t *testing.T) {
		cfg := f.build(nil, bc, passthrough, acls)
		assert.Equal(t, map[string]string{
			"EventGatewayVirtualClusterPolicy acls": "it is an ACL policy, and its virtual cluster, EventGatewayVirtualCluster " + ns +
				"/vc, has spec.apiSpec.aclMode passthrough",
		}, excludedMessages(cfg))
		assert.Equal(t, map[string]bool{"EventGatewayVirtualClusterPolicy acls": false}, excludedBlocking(cfg))
		require.NoError(t, cfg.blocked())
		require.Len(t, cfg.entities.VirtualClusters, 1)
		assert.Empty(t, cfg.entities.VirtualClusters[0].ClusterPolicies)
	})

	t.Run("the virtual cluster switched to passthrough stops the push", func(t *testing.T) {
		sent := f.sent(bc, enforcing, acls)
		cfg := f.build(sent, bc, passthrough, acls)
		assert.Equal(t, "its spec.apiSpec.aclMode is passthrough, and EventGatewayVirtualClusterPolicy "+ns+"/acls is an ACL policy of it",
			excludedMessages(cfg)["EventGatewayVirtualCluster vc"])
		assert.True(t, excludedBlocking(cfg)["EventGatewayVirtualCluster vc"])
	})

	t.Run("both sent so, they stay as they are", func(t *testing.T) {
		sent := f.sent(bc, enforcing, acls)
		sent.VirtualClusters[0].AclMode = gwadminapi.VirtualClusterACLMode("passthrough")
		cfg := f.build(sent, bc, passthrough, acls)
		assert.Empty(t, excludedMessages(cfg))
		require.Len(t, cfg.entities.VirtualClusters, 1)
		assert.Len(t, cfg.entities.VirtualClusters[0].ClusterPolicies, 1)
	})
}

// TestCertificatesNotPEM checks a certificate, a key or a CA that isn't PEM
// isn't sent, inline or from a Secret, and stops the push, as for a static
// key keg can't take; a template expression keg resolves is sent.
func TestCertificatesNotPEM(t *testing.T) {
	f := newAcrossFixture(t)
	bundle := func(ca string) *configurationv1alpha1.EventGatewayTLSTrustBundle {
		return fromYAML[configurationv1alpha1.EventGatewayTLSTrustBundle](t, f.at(0), `
metadata: {name: bundle}
spec:
  parentRef: {group: eventgateway.konghq.com, kind: OnPremEventGateway, name: gateway}
  apiSpec:
    name: bundle
    config: {trustedCa: {type: inline, value: `+quoted(ca)+`}}
`)
	}

	t.Run("a trust bundle CA", func(t *testing.T) {
		cfg := f.build(nil, bundle("not a certificate"))
		assert.Equal(t, map[string]string{
			"EventGatewayTLSTrustBundle bundle": "spec.apiSpec.config.trustedCa isn't PEM: it holds no PEM certificate",
		}, excludedMessages(cfg))
		assert.True(t, excludedBlocking(cfg)["EventGatewayTLSTrustBundle bundle"])
	})

	t.Run("a trust bundle CA holding a key", func(t *testing.T) {
		cfg := f.build(nil, bundle(pemKey))
		assert.Equal(t, "spec.apiSpec.config.trustedCa isn't PEM: it holds no PEM certificate",
			excludedMessages(cfg)["EventGatewayTLSTrustBundle bundle"])
	})

	t.Run("a template expression", func(t *testing.T) {
		cfg := f.build(nil, bundle(`${vault.env["CA"]}`))
		assert.Empty(t, excludedMessages(cfg))
	})

	t.Run("a backend cluster CA bundle", func(t *testing.T) {
		bc := f.backendCluster(true)
		bc.Spec.APISpec.TLS.Enabled = "Enabled"
		bc.Spec.APISpec.TLS.CaBundle = "not a certificate"
		cfg := f.build(nil, bc)
		assert.Equal(t, map[string]string{
			"EventGatewayBackendCluster bc": "spec.apiSpec.tls.caBundle isn't PEM: it holds no PEM certificate",
		}, excludedMessages(cfg))

		// keg ignores it with TLS disabled.
		bc.Spec.APISpec.TLS.Enabled = "Disabled"
		assert.Empty(t, excludedMessages(f.build(nil, bc)))
	})

	t.Run("a listener certificate from a Secret", func(t *testing.T) {
		listener := fromYAML[configurationv1alpha1.EventGatewayListener](t, f.at(0), `
metadata: {name: listener}
spec:
  parentRef: {group: eventgateway.konghq.com, kind: OnPremEventGateway, name: gateway}
  apiSpec: {name: listener, addresses: ["0.0.0.0"], ports: [19092]}
`)
		policy := fromYAML[configurationv1alpha1.EventGatewayListenerPolicy](t, f.at(1), `
metadata: {name: tls}
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: listener}}
  apiSpec:
    type: tlsServer
    tlsServer:
      name: tls
      config:
        certificates:
          - certificate: {type: secretRef, secretRef: {name: tls, key: tls.crt}}
            key: {type: secretRef, secretRef: {name: tls, key: tls.key}}
`)
		secret := func(key string) *corev1.Secret {
			return &corev1.Secret{Name: "tls", Namespace: ns, Data: map[string][]byte{"tls.crt": []byte(pemCertificate), "tls.key": []byte(key)}}
		}
		cfg := f.build(nil, listener, policy, secret("not a key"))
		assert.Equal(t, map[string]string{
			"EventGatewayListenerPolicy tls": "spec.apiSpec.tlsServer.config.certificates[0].key isn't PEM: it holds no PEM private key",
		}, excludedMessages(cfg))
		assert.True(t, excludedBlocking(cfg)["EventGatewayListenerPolicy tls"])

		cfg = f.build(nil, listener, policy, secret(pemKey))
		assert.Empty(t, excludedMessages(cfg))
	})
}
