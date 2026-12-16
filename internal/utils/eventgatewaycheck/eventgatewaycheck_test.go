package eventgatewaycheck

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
)

// testCertificate returns a self-signed certificate of key, as PEM.
func testCertificate(t *testing.T, key *ecdsa.PrivateKey) string {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestCertificatesAndKeys(t *testing.T) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	cert := testCertificate(t, ecKey)
	sec1, err := x509.MarshalECPrivateKey(ecKey)
	require.NoError(t, err)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(ecKey)
	require.NoError(t, err)
	encode := func(typ string, der []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}))
	}

	t.Run("certificates", func(t *testing.T) {
		require.NoError(t, certificates(cert))
		require.NoError(t, certificates(cert+cert), "a bundle of several")
		require.NoError(t, certificates("text around\n"+cert+"is ignored"))
		require.NoError(t, certificates(`${vault.env["CA"]}`), "an expression")
		require.NoError(t, certificates(`${vault.env["a}b"]}`), "an expression with a } in a quoted string")
		require.NoError(t, certificates(`${vault.env['a}b']}`), "an expression with a } in a single-quoted string")
		require.EqualError(t, certificates(` ${vault.env["CA"]} `), "it holds no PEM certificate", "whitespace next to an expression")
		require.EqualError(t, certificates("${vault.env[\"CA\"]}\n"), "it holds no PEM certificate", "a newline after an expression")
		require.EqualError(t, certificates(`${vault.env["CA"]}x}`), "it holds no PEM certificate", "text after an expression")
		require.EqualError(t, certificates(`${vault.env["CA}`), "it holds no PEM certificate", "an expression never closed")
		require.NoError(t, certificates(cert+encode("PUBLIC KEY", []byte("ignored"))), "a block of another type next to it")
		require.EqualError(t, certificates("${a} junk ${b}"), "it holds no PEM certificate", "more than one expression")
		require.EqualError(t, certificates("${a} junk"), "it holds no PEM certificate", "text next to an expression")
		require.EqualError(t, certificates("not a certificate"), "it holds no PEM certificate")
		require.EqualError(t, certificates(""), "it holds no PEM certificate")
		require.EqualError(t, certificates(encode("PRIVATE KEY", pkcs8)), "it holds no PEM certificate")
		require.ErrorContains(t, certificates(encode("CERTIFICATE", []byte("garbage"))), "a certificate of it doesn't parse")
	})

	t.Run("private keys", func(t *testing.T) {
		require.NoError(t, privateKey(encode("EC PRIVATE KEY", sec1)))
		require.NoError(t, privateKey(encode("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsaKey))))
		require.NoError(t, privateKey(encode("PRIVATE KEY", pkcs8)))
		require.NoError(t, privateKey("${vault.env['KEY']}"), "an expression")
		require.EqualError(t, privateKey("not a key"), "it holds no PEM private key")
		require.EqualError(t, privateKey(encode("ENCRYPTED PRIVATE KEY", pkcs8)), `it holds a PEM block of type "ENCRYPTED PRIVATE KEY", not an unencrypted private key`)
		require.EqualError(t, privateKey(cert), `it holds a PEM block of type "CERTIFICATE", not an unencrypted private key`)
		require.EqualError(t, privateKey(encode("EC PARAMETERS", []byte{6, 8})+encode("EC PRIVATE KEY", sec1)),
			`it holds a PEM block of type "EC PARAMETERS", not an unencrypted private key`, "a key after another block")
		require.ErrorContains(t, privateKey(encode("PRIVATE KEY", []byte("garbage"))), "its private key doesn't parse")
	})

	t.Run("listener policy", func(t *testing.T) {
		policy := func(cert, key string) sdkkonnectcomp.EventGatewayListenerPolicyCreate {
			return sdkkonnectcomp.CreateEventGatewayListenerPolicyCreateTLSServer(sdkkonnectcomp.EventGatewayTLSListenerPolicy{
				Config: sdkkonnectcomp.EventGatewayTLSListenerPolicyConfig{
					Certificates: []sdkkonnectcomp.TLSCertificate{{Certificate: cert, Key: key}},
				},
			})
		}
		require.NoError(t, ListenerPolicy(policy(cert, encode("PRIVATE KEY", pkcs8))))
		require.EqualError(t, ListenerPolicy(policy("not a certificate", encode("PRIVATE KEY", pkcs8))),
			"spec.apiSpec.tlsServer.config.certificates[0].certificate isn't PEM: it holds no PEM certificate")
		require.EqualError(t, ListenerPolicy(policy(cert, "not a key")),
			"spec.apiSpec.tlsServer.config.certificates[0].key isn't PEM: it holds no PEM private key")
	})

	t.Run("backend cluster", func(t *testing.T) {
		create := func(tls sdkkonnectcomp.BackendClusterTLS) sdkkonnectcomp.CreateBackendClusterRequest {
			return sdkkonnectcomp.CreateBackendClusterRequest{
				Authentication: sdkkonnectcomp.CreateBackendClusterAuthenticationSchemeAnonymous(sdkkonnectcomp.BackendClusterAuthenticationAnonymous{}),
				TLS:            tls,
			}
		}
		require.NoError(t, BackendCluster(create(sdkkonnectcomp.BackendClusterTLS{})))
		require.NoError(t, BackendCluster(create(sdkkonnectcomp.BackendClusterTLS{
			ClientIdentity: &sdkkonnectcomp.ClientIdentity{Certificate: cert, Key: encode("PRIVATE KEY", pkcs8)},
		})))
		require.EqualError(t, BackendCluster(create(sdkkonnectcomp.BackendClusterTLS{
			ClientIdentity: &sdkkonnectcomp.ClientIdentity{Certificate: cert, Key: "not a key"},
		})), "spec.apiSpec.tls.clientIdentity.key isn't PEM: it holds no PEM private key")
		require.EqualError(t, BackendCluster(create(sdkkonnectcomp.BackendClusterTLS{Enabled: true, CaBundle: new("not a certificate")})),
			"spec.apiSpec.tls.caBundle isn't PEM: it holds no PEM certificate")
		require.NoError(t, BackendCluster(create(sdkkonnectcomp.BackendClusterTLS{CaBundle: new("not a certificate")})),
			"a CA bundle with TLS disabled")
		require.EqualError(t, BackendCluster(create(sdkkonnectcomp.BackendClusterTLS{
			ClientIdentity: &sdkkonnectcomp.ClientIdentity{Certificate: "not a certificate", Key: encode("PRIVATE KEY", pkcs8)},
		})), "spec.apiSpec.tls.clientIdentity.certificate isn't PEM: it holds no PEM certificate", "a client identity with TLS disabled")
		require.EqualError(t, BackendCluster(sdkkonnectcomp.UpdateBackendClusterRequest{
			Authentication: sdkkonnectcomp.CreateBackendClusterAuthenticationSensitiveDataAwareSchemeAnonymous(sdkkonnectcomp.BackendClusterAuthenticationAnonymous{}),
			TLS:            sdkkonnectcomp.BackendClusterTLS{Enabled: true, CaBundle: new("not a certificate")},
		}), "spec.apiSpec.tls.caBundle isn't PEM: it holds no PEM certificate", "an update")
	})

	t.Run("trust bundle", func(t *testing.T) {
		assert.NoError(t, TLSTrustBundle(sdkkonnectcomp.CreateTLSTrustBundleRequest{Config: sdkkonnectcomp.TLSTrustBundleConfig{TrustedCa: cert}}))
		assert.EqualError(t, TLSTrustBundle(sdkkonnectcomp.CreateTLSTrustBundleRequest{Config: sdkkonnectcomp.TLSTrustBundleConfig{TrustedCa: "ca"}}),
			"spec.apiSpec.config.trustedCa isn't PEM: it holds no PEM certificate")
		assert.EqualError(t, TLSTrustBundle(sdkkonnectcomp.UpdateTLSTrustBundleRequest{Config: &sdkkonnectcomp.TLSTrustBundleConfig{TrustedCa: "ca"}}),
			"spec.apiSpec.config.trustedCa isn't PEM: it holds no PEM certificate", "an update")
	})
}

func TestLosers(t *testing.T) {
	for _, tc := range []struct {
		parentChanged, childChanged bool
		anonymous, acl              Side
	}{
		{parentChanged: false, childChanged: false, anonymous: Child, acl: Neither},
		{parentChanged: true, childChanged: false, anonymous: Parent, acl: Parent},
		{parentChanged: false, childChanged: true, anonymous: Child, acl: Child},
		{parentChanged: true, childChanged: true, anonymous: Child, acl: Child},
	} {
		assert.Equal(t, tc.anonymous, AnonymousLoser(tc.parentChanged, tc.childChanged), "anonymous %+v", tc)
		assert.Equal(t, tc.acl, ACLLoser(tc.parentChanged, tc.childChanged), "ACL %+v", tc)
	}
}

func TestUnionName(t *testing.T) {
	var cluster configurationv1alpha1.EventGatewayVirtualClusterPolicyAPISpec
	require.NoError(t, yaml.Unmarshal([]byte(`{type: acls, acls: {name: acls, config: {rules: []}}}`), &cluster))
	var produce configurationv1alpha1.EventGatewayVirtualClusterProducePolicyAPISpec
	require.NoError(t, yaml.Unmarshal([]byte(`{type: modifyHeaders, modifyHeaders: {name: headers}}`), &produce))
	var unnamed configurationv1alpha1.EventGatewayVirtualClusterProducePolicyAPISpec
	require.NoError(t, yaml.Unmarshal([]byte(`{type: modifyHeaders, modifyHeaders: {}}`), &unnamed))
	for name, tc := range map[string]struct {
		apiSpec  any
		expected string
	}{
		"cluster policy": {apiSpec: cluster, expected: "acls"},
		"produce policy": {apiSpec: produce, expected: "headers"},
		"no name":        {apiSpec: unnamed},
		"no type":        {apiSpec: map[string]any{"acls": map[string]any{"name": "acls"}}},
		"not JSON":       {apiSpec: func() {}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.expected, UnionName(tc.apiSpec))
		})
	}
}

// TestOlderFirst checks the order of the objects claiming a value, the same
// on Konnect and on an OnPremEventGateway.
func TestOlderFirst(t *testing.T) {
	t.Parallel()
	at := func(ns, name string, minute int) *configurationv1alpha1.EventGatewayStaticKey {
		k := &configurationv1alpha1.EventGatewayStaticKey{}
		k.SetNamespace(ns)
		k.SetName(name)
		k.SetCreationTimestamp(metav1.NewTime(time.Date(2026, 1, 1, 0, minute, 0, 0, time.UTC)))
		return k
	}
	assert.Negative(t, OlderFirst(at("b", "z", 0), "Kind", at("a", "a", 1), "Kind"), "the oldest first")
	assert.Negative(t, OlderFirst(at("b", "a", 0), "Kind", at("a", "b", 0), "Kind"), "then by name")
	assert.Negative(t, OlderFirst(at("a", "a", 0), "Kind", at("b", "a", 0), "Kind"), "then by namespace")
	assert.Negative(t, OlderFirst(at("a", "a", 0), "A", at("a", "a", 0), "B"), "then by kind")
}

// TestTakenFor checks a message left out for a value is told apart from
// another one.
func TestTakenFor(t *testing.T) {
	t.Parallel()
	msg := AlreadyTaken(NameScope, "orders", "EventGatewayStaticKey default/other")
	assert.True(t, TakenFor(msg, NameScope, "orders"))
	assert.False(t, TakenFor(msg, NameScope, "order"), "another value")
	assert.False(t, TakenFor(msg, DNSLabelScope, "orders"), "another scope")
	assert.False(t, TakenFor("its certificate is not PEM", NameScope, "orders"))
}
