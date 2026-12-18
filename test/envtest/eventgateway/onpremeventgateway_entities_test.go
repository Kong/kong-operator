package eventgateway

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	eventgatewayv1alpha1 "github.com/kong/kong-operator/v2/api/eventgateway/v1alpha1"
	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	egonprem "github.com/kong/kong-operator/v2/controller/eventgateway/onprem"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminapi"
	"github.com/kong/kong-operator/v2/internal/gwadmin/gwadminsync/gwadminsynctest"
	"github.com/kong/kong-operator/v2/internal/utils/gwadminref"
	kgomanager "github.com/kong/kong-operator/v2/modules/manager"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/helpers/asserts"
	"github.com/kong/kong-operator/v2/test/helpers/certificate"
)

// The entities of an OnPremEventGateway pushed to its gw-admin pods: see
// onpremeventgateway_push_test.go for the push of the gateway itself and the
// fake gw-admin pods.

// provision makes the GWAdmin ready to be pushed to, with one pod.
func (g *testGWAdmin) provision(ctx context.Context) *fakeGWAdmin {
	g.t.Helper()
	g.createGWAdmin(ctx)
	g.publishAPI(ctx)
	g.issueOperatorClientCertificate(ctx)
	return g.startPod(ctx, "gw-admin-0", "10.0.0.1")
}

// backendClusterYAML returns the manifest of a backend cluster of the gateway.
func backendClusterYAML(name, apiName, gateway string) string {
	return `
metadata: {name: ` + name + `}
spec:` + onPremEventGatewayParentRef(gateway) + `
  apiSpec:
    name: ` + apiName + `
    bootstrapServers: ["kafka:9092"]
    insecureAllowAnonymousVirtualClusterAuth: Enabled
    authentication: {type: anonymous, anonymous: {}}
    tls: {enabled: Disabled}
`
}

// programmedOf reads the object again and returns its Programmed condition,
// or nil when it can't be read or has none.
func programmedOf(ctx context.Context, ct *assert.CollectT, cl client.Client, obj interface {
	client.Object
	GetConditions() []metav1.Condition
},
) *metav1.Condition {
	if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)) {
		return nil
	}
	cond := apimeta.FindStatusCondition(obj.GetConditions(), "Programmed")
	assert.NotNil(ct, cond, "%T %s", obj, obj.GetName())
	return cond
}

// backendClusterNames returns the names of the backend clusters the pod
// holds for the gateway.
func backendClusterNames(ct *assert.CollectT, pod *fakeGWAdmin, gateway *eventgatewayv1alpha1.OnPremEventGateway) []string {
	g, ok, _ := pod.state(gatewayID(ct, gateway))
	if !assert.True(ct, ok, "the gw-admin pod doesn't know the gateway") {
		return nil
	}
	names := make([]string, 0, len(g.entities.BackendClusters))
	for _, bc := range g.entities.BackendClusters {
		names = append(names, bc.Name)
	}
	return names
}

// TestOnPremEventGatewayEntities verifies that the backend clusters of an
// OnPremEventGateway are pushed to every gw-admin pod of its GWAdmin, pushed
// again when they change, and left out when they can't be sent.
func TestOnPremEventGatewayEntities(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	mgr, logs := newManagerWithoutResync(t, ctx, cfg)
	cl := mgr.GetClient()
	gwAdmin := newTestGWAdmin(t, cl, ns.Name)
	envtest.StartReconcilersWithConfig(ctx, t, mgr, logs, onPremControllerConfig, gwAdmin.reconciler(ctx, mgr))

	pod0 := gwAdmin.provision(ctx)
	pod1 := gwAdmin.startPod(ctx, "gw-admin-1", "10.0.0.2")
	gateway := objectFromYAML[eventgatewayv1alpha1.OnPremEventGateway](t, ns.Name, `
metadata: {name: gateway}
spec:
  gwAdminRef: {name: `+testGWAdminName+`}
`)
	require.NoError(t, cl.Create(ctx, gateway))

	pushedCondition := func(ct *assert.CollectT) *metav1.Condition {
		g := &eventgatewayv1alpha1.OnPremEventGateway{}
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(gateway), g)) {
			return nil
		}
		cond := apimeta.FindStatusCondition(g.Status.Conditions, "ConfigurationPushed")
		assert.NotNil(ct, cond)
		return cond
	}
	revision := func(t *testing.T) int64 {
		t.Helper()
		g := &eventgatewayv1alpha1.OnPremEventGateway{}
		require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(gateway), g))
		return g.Status.ConfigRevision
	}
	expectBackendClusters := func(t *testing.T, names ...string) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := pushedCondition(ct); cond != nil {
				assert.Equal(ct, metav1.ConditionTrue, cond.Status, cond.Message)
			}
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				// Ordered by creation time, to the second, then by name.
				assert.ElementsMatch(ct, names, backendClusterNames(ct, pod, gateway))
			}
		}, waitTime, tickTime)
	}

	// expectBlocked waits for the push of the gateway to be stopped by an
	// entity that can't be sent, naming it, the gw-admin pods keeping the
	// backend clusters they have.
	expectBlocked := func(t *testing.T, entity string, names ...string) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := pushedCondition(ct); cond != nil {
				assert.Equal(ct, metav1.ConditionFalse, cond.Status, cond.Message)
				assert.Equal(ct, "InvalidEntities", cond.Reason, cond.Message)
				assert.Contains(ct, cond.Message, "EventGatewayBackendCluster "+ns.Name+"/"+entity+": ")
			}
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				assert.ElementsMatch(ct, names, backendClusterNames(ct, pod, gateway))
			}
		}, waitTime, tickTime)
	}

	// expectCondition waits for the condition of the backend cluster to have
	// that status and reason.
	expectCondition := func(t *testing.T, name, conditionType string, status metav1.ConditionStatus, reason string) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			bc := &configurationv1alpha1.EventGatewayBackendCluster{}
			if !assert.NoError(ct, cl.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: name}, bc)) {
				return
			}
			cond := apimeta.FindStatusCondition(bc.Status.Conditions, conditionType)
			if assert.NotNil(ct, cond) {
				assert.Equal(ct, status, cond.Status, cond.Message)
				assert.Equal(ct, reason, cond.Reason, cond.Message)
				assert.Equal(ct, bc.Generation, cond.ObservedGeneration)
			}
		}, waitTime, tickTime)
	}
	expectProgrammed := func(t *testing.T, name string, status metav1.ConditionStatus, reason string) {
		t.Helper()
		expectCondition(t, name, "Programmed", status, reason)
	}
	// expectEntityProgrammed waits for the Programmed condition of an entity
	// of any kind.
	expectEntityProgrammed := func(t *testing.T, obj interface {
		client.Object
		GetConditions() []metav1.Condition
	}, status metav1.ConditionStatus, reason string,
	) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := programmedOf(ctx, ct, cl, obj); cond != nil {
				assert.Equal(ct, status, cond.Status, cond.Message)
				assert.Equal(ct, reason, cond.Reason, cond.Message)
			}
		}, waitTime, tickTime)
	}

	backendCluster := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name,
		backendClusterYAML("backend-cluster", "backend-cluster", gateway.Name))

	t.Run("a backend cluster is pushed to every gw-admin pod, with a new revision", func(t *testing.T) {
		expectBackendClusters(t)
		before := revision(t)
		require.NoError(t, cl.Create(ctx, backendCluster))
		expectBackendClusters(t, "backend-cluster")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			g, _, _ := pod0.state(gatewayID(ct, gateway))
			if assert.Len(ct, g.entities.BackendClusters, 1) {
				assert.Equal(ct, string(backendCluster.UID), g.entities.BackendClusters[0].Id.String())
				assert.Equal(ct, []string{"kafka:9092"}, g.entities.BackendClusters[0].BootstrapServers)
			}
		}, waitTime, tickTime)
		require.Greater(t, revision(t), before)
		expectProgrammed(t, "backend-cluster", metav1.ConditionTrue, "Programmed")
	})

	t.Run("a change to a backend cluster is pushed", func(t *testing.T) {
		require.NoError(t, retry.RetryOnConflict(retry.DefaultRetry, func() error {
			if err := cl.Get(ctx, client.ObjectKeyFromObject(backendCluster), backendCluster); err != nil {
				return err
			}
			backendCluster.Spec.APISpec.BootstrapServers = []string{"kafka-2:9092"}
			return cl.Update(ctx, backendCluster)
		}))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				g, _, _ := pod.state(gatewayID(ct, gateway))
				if assert.Len(ct, g.entities.BackendClusters, 1) {
					assert.Equal(ct, []string{"kafka-2:9092"}, g.entities.BackendClusters[0].BootstrapServers)
				}
			}
		}, waitTime, tickTime)
	})

	t.Run("a backend cluster never sent with a name taken is left out, and the push goes on", func(t *testing.T) {
		duplicate := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name,
			backendClusterYAML("duplicate", "backend-cluster", gateway.Name))
		require.NoError(t, cl.Create(ctx, duplicate))
		other := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name,
			backendClusterYAML("other", "other", gateway.Name))
		require.NoError(t, cl.Create(ctx, other))
		// The backend cluster running with the name keeps it: the duplicate
		// changes nothing on the gateway.
		expectBackendClusters(t, "backend-cluster", "other")
		expectProgrammed(t, "duplicate", metav1.ConditionFalse, "Invalid")
		expectProgrammed(t, "other", metav1.ConditionTrue, "Programmed")

		require.NoError(t, cl.Delete(ctx, duplicate))
		expectBackendClusters(t, "backend-cluster", "other")
	})

	t.Run("a backend cluster reads a Secret of another namespace once a KongReferenceGrant allows it", func(t *testing.T) {
		secretsNS := &corev1.Namespace{GenerateName: "secrets-"}
		require.NoError(t, cl.Create(ctx, secretsNS))
		t.Cleanup(func() { _ = cl.Delete(context.Background(), secretsNS) })
		require.NoError(t, cl.Create(ctx, &corev1.Secret{
			Name: "tls", Namespace: secretsNS.Name,
			Data: map[string][]byte{"tls.crt": []byte(testCertificate), "tls.key": []byte(testKey)},
		}))
		crossNamespace := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, `
metadata: {name: cross-namespace}
spec:`+onPremEventGatewayParentRef(gateway.Name)+`
  apiSpec:
    name: cross-namespace
    bootstrapServers: ["kafka:9092"]
    insecureAllowAnonymousVirtualClusterAuth: Enabled
    authentication: {type: anonymous, anonymous: {}}
    tls:
      enabled: Enabled
      clientIdentity:
        certificate: {type: secretRef, secretRef: {name: tls, namespace: `+secretsNS.Name+`, key: tls.crt}}
        key: {type: secretRef, secretRef: {name: tls, namespace: `+secretsNS.Name+`, key: tls.key}}
`)
		require.NoError(t, cl.Create(ctx, crossNamespace))
		expectProgrammed(t, "cross-namespace", metav1.ConditionFalse, "RefNotPermitted")
		expectBlocked(t, "cross-namespace", "backend-cluster", "other")

		require.NoError(t, cl.Create(ctx, &configurationv1alpha1.KongReferenceGrant{
			Name: "backend-cluster-secrets", Namespace: secretsNS.Name,
			Spec: configurationv1alpha1.KongReferenceGrantSpec{
				From: []configurationv1alpha1.ReferenceGrantFrom{{Group: "configuration.konghq.com", Kind: "EventGatewayBackendCluster", Namespace: configurationv1alpha1.Namespace(ns.Name)}},
				To:   []configurationv1alpha1.ReferenceGrantTo{{Group: "core", Kind: "Secret"}},
			},
		}))
		expectBackendClusters(t, "backend-cluster", "other", "cross-namespace")
		expectProgrammed(t, "cross-namespace", metav1.ConditionTrue, "Programmed")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			g, _, _ := pod0.state(gatewayID(ct, gateway))
			i := slices.IndexFunc(g.entities.BackendClusters, func(bc gwadminapi.EventGatewayBackendClusterOnPrem) bool { return bc.Name == "cross-namespace" })
			if assert.GreaterOrEqual(ct, i, 0) && assert.NotNil(ct, g.entities.BackendClusters[i].Tls.ClientIdentity) {
				assert.Equal(ct, testCertificate, g.entities.BackendClusters[i].Tls.ClientIdentity.Certificate)
			}
		}, waitTime, tickTime)

		require.NoError(t, cl.Delete(ctx, crossNamespace))
		expectBackendClusters(t, "backend-cluster", "other")
	})

	t.Run("a backend cluster is pushed once its Secret exists, and again when the Secret changes", func(t *testing.T) {
		withSecret := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, `
metadata: {name: with-secret}
spec:`+onPremEventGatewayParentRef(gateway.Name)+`
  apiSpec:
    name: with-secret
    bootstrapServers: ["kafka:9092"]
    insecureAllowAnonymousVirtualClusterAuth: Enabled
    authentication: {type: anonymous, anonymous: {}}
    tls:
      enabled: Enabled
      clientIdentity:
        certificate: {type: secretRef, secretRef: {name: with-secret-tls, key: tls.crt}}
        key: {type: secretRef, secretRef: {name: with-secret-tls, key: tls.key}}
`)
		require.NoError(t, cl.Create(ctx, withSecret))
		expectProgrammed(t, "with-secret", metav1.ConditionFalse, "Invalid")
		expectBlocked(t, "with-secret", "backend-cluster", "other")

		secret := &corev1.Secret{
			Name: "with-secret-tls", Namespace: ns.Name,
			Data: map[string][]byte{"tls.crt": []byte(testCertificate), "tls.key": []byte(testKey)},
		}
		require.NoError(t, cl.Create(ctx, secret))
		expectBackendClusters(t, "backend-cluster", "other", "with-secret")
		expectProgrammed(t, "with-secret", metav1.ConditionTrue, "Programmed")

		clientCertificate := func(ct *assert.CollectT, pod *fakeGWAdmin) string {
			g, _, _ := pod.state(gatewayID(ct, gateway))
			i := slices.IndexFunc(g.entities.BackendClusters, func(bc gwadminapi.EventGatewayBackendClusterOnPrem) bool { return bc.Name == "with-secret" })
			if !assert.GreaterOrEqual(ct, i, 0) || !assert.NotNil(ct, g.entities.BackendClusters[i].Tls.ClientIdentity) {
				return ""
			}
			return g.entities.BackendClusters[i].Tls.ClientIdentity.Certificate
		}
		rotated, _ := certificate.MustGenerateCertPEMFormat()
		secret.Data["tls.crt"] = rotated
		require.NoError(t, cl.Update(ctx, secret))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				assert.Equal(ct, string(rotated), clientCertificate(ct, pod))
			}
		}, waitTime, tickTime)
		expectCondition(t, "with-secret", "SecretRefValid", metav1.ConditionTrue, "Valid")

		// A Secret gone stops the push: the backend cluster isn't sent as it
		// was, and the gateway keeps, whole, the last configuration gw-admin
		// accepted.
		require.NoError(t, cl.Delete(ctx, secret))
		expectCondition(t, "with-secret", "SecretRefValid", metav1.ConditionFalse, "Invalid")
		expectProgrammed(t, "with-secret", metav1.ConditionFalse, "Invalid")
		expectBlocked(t, "with-secret", "backend-cluster", "other", "with-secret")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				assert.Equal(ct, string(rotated), clientCertificate(ct, pod))
			}
		}, waitTime, tickTime)

		require.NoError(t, cl.Delete(ctx, withSecret))
		expectBackendClusters(t, "backend-cluster", "other")
	})

	t.Run("a configuration a gw-admin pod rejects is reported with the object at fault, then recovered", func(t *testing.T) {
		pod1.setReject(func(e gwadminapi.GatewayEntitySet) string {
			if i := slices.IndexFunc(e.BackendClusters, func(bc gwadminapi.EventGatewayBackendClusterOnPrem) bool { return bc.Name == "other" }); i >= 0 {
				return fmt.Sprintf("backend_clusters.%d.bootstrap_servers", i)
			}
			return ""
		})
		t.Cleanup(func() { pod1.setReject(nil) })
		// The controller writes the status of the backend cluster too: an
		// update can conflict with it.
		setBootstrapServers := func(servers ...string) {
			require.NoError(t, retry.RetryOnConflict(retry.DefaultRetry, func() error {
				other := &configurationv1alpha1.EventGatewayBackendCluster{}
				if err := cl.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "other"}, other); err != nil {
					return err
				}
				other.Spec.APISpec.BootstrapServers = servers
				return cl.Update(ctx, other)
			}))
		}
		setBootstrapServers("kafka-3:9092")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := pushedCondition(ct); cond != nil {
				assert.Equal(ct, metav1.ConditionFalse, cond.Status)
				assert.Equal(ct, "ConfigurationPushFailed", cond.Reason)
				assert.Contains(ct, cond.Message, "gw-admin pod gw-admin-1")
				assert.Contains(ct, cond.Message, "EventGatewayBackendCluster "+ns.Name+"/other (entities.backend_clusters.1.bootstrap_servers): rejected by the test")
			}
		}, waitTime, tickTime)
		// The other pod accepted it: the object gw-admin names tells a pod
		// refuses it.
		expectProgrammed(t, "other", metav1.ConditionFalse, "Invalid")

		pod1.setReject(nil)
		setBootstrapServers("kafka-4:9092")
		expectBackendClusters(t, "backend-cluster", "other")
	})

	t.Run("a deleted backend cluster is removed from gw-admin", func(t *testing.T) {
		require.NoError(t, cl.Delete(ctx, backendCluster))
		// The duplicate name is sent once the oldest backend cluster of that
		// name is gone.
		expectBackendClusters(t, "backend-cluster", "other")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			g, _, _ := pod0.state(gatewayID(ct, gateway))
			ids := make([]string, 0, len(g.entities.BackendClusters))
			for _, bc := range g.entities.BackendClusters {
				ids = append(ids, bc.Id.String())
			}
			assert.NotContains(ct, ids, string(backendCluster.UID))
		}, waitTime, tickTime)
	})

	t.Run("its TLS trust bundles, schema registries and static keys are pushed and programmed", func(t *testing.T) {
		require.NoError(t, cl.Create(ctx, &corev1.Secret{
			Name: "key-secret", Namespace: ns.Name,
			Data: map[string][]byte{"key": []byte("c2VjcmV0LWtleS0xMjM0NTY3ODkwMTIzNDU2Nzg5MDE=")},
		}))
		bundle := objectFromYAML[configurationv1alpha1.EventGatewayTLSTrustBundle](t, ns.Name, `
metadata: {name: bundle}
spec:`+onPremEventGatewayParentRef(gateway.Name)+`
  apiSpec:
    name: bundle
    config: {trustedCa: {type: inline, value: `+strconv.Quote(testCA)+`}}
`)
		registry := objectFromYAML[configurationv1alpha1.EventGatewaySchemaRegistry](t, ns.Name, `
metadata: {name: registry}
spec:`+onPremEventGatewayParentRef(gateway.Name)+`
  apiSpec:
    type: confluent
    confluent:
      name: registry
      config: {endpoint: "https://registry.example.com", schemaType: json}
`)
		key := objectFromYAML[configurationv1alpha1.EventGatewayStaticKey](t, ns.Name, `
metadata: {name: key}
spec:`+onPremEventGatewayParentRef(gateway.Name)+`
  apiSpec:
    name: key
    value: {type: secretRef, secretRef: {name: key-secret, key: key}}
`)
		for _, obj := range []client.Object{bundle, registry, key} {
			require.NoError(t, cl.Create(ctx, obj))
		}
		// staticKeyIDs returns the ids of the static keys each pod holds.
		staticKeyIDs := func(ct *assert.CollectT) []string {
			var ids []string
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				if g, ok, _ := pod.state(gatewayID(ct, gateway)); assert.True(ct, ok) && assert.Len(ct, g.entities.StaticKeys, 1) {
					ids = append(ids, g.entities.StaticKeys[0].Id.String())
				}
			}
			return ids
		}
		var keyID string
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				g, ok, _ := pod.state(gatewayID(ct, gateway))
				if !assert.True(ct, ok) {
					continue
				}
				if assert.Len(ct, g.entities.TlsTrustBundles, 1) {
					assert.Equal(ct, string(bundle.UID), g.entities.TlsTrustBundles[0].Id.String())
				}
				assert.Len(ct, g.entities.SchemaRegistries, 1)
			}
			ids := staticKeyIDs(ct)
			if assert.Len(ct, ids, 2) && assert.Equal(ct, ids[0], ids[1]) {
				keyID = ids[0]
				// A static key isn't under the UID of its object: its id
				// is hashed from its group, kind, namespace and name.
				assert.NotEqual(ct, string(key.UID), keyID)
			}
		}, waitTime, tickTime)
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			for _, obj := range []interface {
				client.Object
				GetConditions() []metav1.Condition
			}{bundle, registry, key} {
				if assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(obj), obj)) {
					assert.True(ct, apimeta.IsStatusConditionTrue(obj.GetConditions(), "Programmed"), "%T %s", obj, obj.GetName())
				}
			}
		}, waitTime, tickTime)

		// Recreated, e.g. by a GitOps tool, the static key gets another UID
		// but keeps its id, which the records it encrypted name.
		oldUID := key.UID
		require.NoError(t, cl.Delete(ctx, key))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			err := cl.Get(ctx, client.ObjectKeyFromObject(key), &configurationv1alpha1.EventGatewayStaticKey{})
			assert.True(ct, apierrors.IsNotFound(err), "the static key must be gone: %v", err)
		}, waitTime, tickTime)
		key = key.DeepCopy()
		key.ResourceVersion, key.UID, key.Finalizers, key.Status = "", "", nil, configurationv1alpha1.EventGatewayStaticKeyStatus{}
		require.NoError(t, cl.Create(ctx, key))
		require.NotEqual(t, oldUID, key.UID)
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(key), key)) {
				assert.True(ct, apimeta.IsStatusConditionTrue(key.GetConditions(), "Programmed"))
			}
			assert.Equal(ct, []string{keyID, keyID}, staticKeyIDs(ct))
		}, waitTime, tickTime)
	})

	t.Run("a static key whose value changed since it was pushed stops the push until it is put back", func(t *testing.T) {
		key := &configurationv1alpha1.EventGatewayStaticKey{}
		getKey := func(ct *assert.CollectT) bool {
			return assert.NoError(ct, cl.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "key"}, key))
		}
		inputsApplied := func() *metav1.Condition {
			return apimeta.FindStatusCondition(key.GetConditions(), konnectv1alpha1.CreateInputsAppliedConditionType)
		}
		// pushedValues returns the value of the static key each pod holds.
		pushedValues := func(ct *assert.CollectT) []string {
			var values []string
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				if g, ok, _ := pod.state(gatewayID(ct, gateway)); assert.True(ct, ok) && assert.Len(ct, g.entities.StaticKeys, 1) {
					data, err := json.Marshal(g.entities.StaticKeys[0].Value)
					if assert.NoError(ct, err) {
						values = append(values, string(data))
					}
				}
			}
			return values
		}
		setValue := func(value string) {
			t.Helper()
			var secret corev1.Secret
			require.NoError(t, cl.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "key-secret"}, &secret))
			secret.Data = map[string][]byte{"key": []byte(value)}
			require.NoError(t, cl.Update(ctx, &secret))
		}

		var hash string
		var pushed []string
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if getKey(ct) && assert.NotEmpty(ct, key.Status.CreateInputsHash, "the push records the fingerprint of the key") {
				hash = key.Status.CreateInputsHash
				if cond := inputsApplied(); assert.NotNil(ct, cond) {
					assert.Equal(ct, metav1.ConditionTrue, cond.Status)
				}
			}
			pushed = pushedValues(ct)
			assert.Len(ct, pushed, 2)
		}, waitTime, tickTime)

		// Its description isn't part of the fingerprint: changed, it is pushed.
		require.NoError(t, cl.Patch(ctx, key, client.RawPatch(types.MergePatchType, []byte(`{"spec":{"apiSpec":{"description":"rotated yearly"}}}`))))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				if g, ok, _ := pod.state(gatewayID(ct, gateway)); assert.True(ct, ok) && assert.Len(ct, g.entities.StaticKeys, 1) {
					if assert.NotNil(ct, g.entities.StaticKeys[0].Description) {
						assert.Equal(ct, "rotated yearly", *g.entities.StaticKeys[0].Description)
					}
				}
			}
			if getKey(ct) {
				assert.True(ct, apimeta.IsStatusConditionTrue(key.GetConditions(), "Programmed"))
				assert.Equal(ct, hash, key.Status.CreateInputsHash)
			}
		}, waitTime, tickTime)

		setValue("b3RoZXItc2VjcmV0LWtleS0xMjM0NTY3ODkwMTIzNDU=")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if !getKey(ct) {
				return
			}
			if cond := apimeta.FindStatusCondition(key.GetConditions(), "Programmed"); assert.NotNil(ct, cond) {
				assert.Equal(ct, metav1.ConditionFalse, cond.Status)
				assert.Contains(ct, cond.Message, "its value changed since it was pushed")
			}
			if cond := inputsApplied(); assert.NotNil(ct, cond) {
				assert.Equal(ct, konnectv1alpha1.CreateInputsReasonValueChanged, cond.Reason)
			}
			assert.Equal(ct, hash, key.Status.CreateInputsHash, "the fingerprint of the value pushed is kept")
			var g eventgatewayv1alpha1.OnPremEventGateway
			if assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(gateway), &g)) {
				cond := apimeta.FindStatusCondition(g.Status.Conditions, "Programmed")
				if assert.NotNil(ct, cond) {
					assert.Equal(ct, string(eventgatewayv1alpha1.OnPremEventGatewayInvalidEntitiesReason), cond.Reason)
				}
			}
		}, waitTime, tickTime)
		// gw-admin keeps the value pushed, while the key reports the change.
		asserts.Never(t, func(context.Context) bool {
			values := pushedValues(&assert.CollectT{})
			return len(values) == len(pushed) && !slices.Equal(values, pushed)
		}, 3*time.Second, tickTime, "gw-admin keeps the value pushed")

		setValue("c2VjcmV0LWtleS0xMjM0NTY3ODkwMTIzNDU2Nzg5MDE=")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if !getKey(ct) {
				return
			}
			assert.True(ct, apimeta.IsStatusConditionTrue(key.GetConditions(), "Programmed"))
			if cond := inputsApplied(); assert.NotNil(ct, cond) {
				assert.Equal(ct, konnectv1alpha1.CreateInputsReasonUnchanged, cond.Reason)
			}
			assert.Equal(ct, hash, key.Status.CreateInputsHash)
		}, waitTime, tickTime)

		// A key pushed to one gw-admin pod may be served from it: its
		// fingerprint is recorded, though the push to the other failed.
		pod1.setReject(func(e gwadminapi.GatewayEntitySet) string {
			if len(e.StaticKeys) > 1 {
				return "static_keys.1.value"
			}
			return ""
		})
		defer pod1.setReject(nil)
		second := objectFromYAML[configurationv1alpha1.EventGatewayStaticKey](t, ns.Name, `
metadata: {name: second-key}
spec:`+onPremEventGatewayParentRef(gateway.Name)+`
  apiSpec:
    name: second-key
    value: {type: secretRef, secretRef: {name: key-secret, key: key}}
`)
		require.NoError(t, cl.Create(ctx, second))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if g, ok, _ := pod0.state(gatewayID(ct, gateway)); assert.True(ct, ok) {
				assert.Len(ct, g.entities.StaticKeys, 2)
			}
			if assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(second), second)) {
				assert.False(ct, apimeta.IsStatusConditionTrue(second.GetConditions(), "Programmed"), "the push to gw-admin-1 failed")
				assert.NotEmpty(ct, second.Status.CreateInputsHash)
			}
		}, waitTime, tickTime)
		require.NoError(t, cl.Delete(ctx, second))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			err := cl.Get(ctx, client.ObjectKeyFromObject(second), &configurationv1alpha1.EventGatewayStaticKey{})
			assert.True(ct, apierrors.IsNotFound(err), "the second key must be gone: %v", err)
		}, waitTime, tickTime)
	})

	t.Run("its virtual clusters are pushed with their policies, a child policy after its parent", func(t *testing.T) {
		virtualCluster := objectFromYAML[configurationv1alpha1.EventGatewayVirtualCluster](t, ns.Name, `
metadata: {name: virtual-cluster}
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: other}}
  apiSpec:
    name: virtual-cluster
    aclMode: passthrough
    authentication: [{type: anonymous}]
    dnsLabel: virtual-cluster
`)
		consumePolicy := func(name, manifest string) *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy {
			return objectFromYAML[configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy](t, ns.Name, `
metadata: {name: `+name+`}
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: virtual-cluster}}
  apiSpec:
`+manifest)
		}
		parent := consumePolicy("parent", `
    type: schemaValidation
    schemaValidation:
      name: parent
      config: {type: confluentSchemaRegistry, confluentSchemaRegistry: {schemaRegistry: {name: registry}, valueValidationAction: mark}}
`)
		child := consumePolicy("child", `
    type: modifyHeaders
    parentPolicyRef: {name: parent}
    modifyHeaders:
      name: child
      config:
        actions: [{op: remove, remove: {key: x-header}}]
`)
		// Created first: added once its parent is.
		for _, obj := range []client.Object{child, virtualCluster, parent} {
			require.NoError(t, cl.Create(ctx, obj))
		}
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				g, ok, _ := pod.state(gatewayID(ct, gateway))
				if !assert.True(ct, ok) || !assert.Len(ct, g.entities.VirtualClusters, 1) {
					continue
				}
				vc := g.entities.VirtualClusters[0]
				assert.Equal(ct, string(virtualCluster.UID), vc.Id.String())
				if assert.Len(ct, vc.ConsumePolicies, 2) {
					assert.Equal(ct, string(parent.UID), vc.ConsumePolicies[0].Id.String())
					assert.Equal(ct, string(child.UID), vc.ConsumePolicies[1].Id.String())
				}
			}
		}, waitTime, tickTime)
		expectEntityProgrammed(t, virtualCluster, metav1.ConditionTrue, "Programmed")
		expectEntityProgrammed(t, parent, metav1.ConditionTrue, "Programmed")
		expectEntityProgrammed(t, child, metav1.ConditionTrue, "Programmed")
	})

	t.Run("a virtual cluster whose backend cluster is deleted is detached", func(t *testing.T) {
		bc := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name,
			backendClusterYAML("detached-backend-cluster", "detached-backend-cluster", gateway.Name))
		vc := objectFromYAML[configurationv1alpha1.EventGatewayVirtualCluster](t, ns.Name, `
metadata: {name: detached}
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: detached-backend-cluster}}
  apiSpec:
    name: detached
    aclMode: passthrough
    authentication: [{type: anonymous}]
    dnsLabel: detached
`)
		require.NoError(t, cl.Create(ctx, bc))
		require.NoError(t, cl.Create(ctx, vc))
		expectEntityProgrammed(t, vc, metav1.ConditionTrue, "Programmed")

		require.NoError(t, cl.Delete(ctx, bc))
		expectEntityProgrammed(t, vc, metav1.ConditionFalse, "Detached")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			g, _, _ := pod0.state(gatewayID(ct, gateway))
			for _, pushed := range g.entities.VirtualClusters {
				assert.NotEqual(ct, string(vc.UID), pushed.Id.String(), "the virtual cluster is removed from gw-admin")
			}
		}, waitTime, tickTime)
	})

	t.Run("its listeners are pushed with their policies, forwarding to a virtual cluster by its id", func(t *testing.T) {
		listener := objectFromYAML[configurationv1alpha1.EventGatewayListener](t, ns.Name, `
metadata: {name: listener}
spec:`+onPremEventGatewayParentRef(gateway.Name)+`
  apiSpec:
    name: listener
    addresses: ["0.0.0.0"]
    ports: [19092]
`)
		forward := objectFromYAML[configurationv1alpha1.EventGatewayListenerPolicy](t, ns.Name, `
metadata: {name: forward}
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: listener}}
  apiSpec:
    type: forwardToVirtualCluster
    forwardToVirtualCluster:
      name: forward
      config:
        type: portMapping
        portMapping: {advertisedHost: localhost, destination: {name: virtual-cluster}}
`)
		var virtualCluster configurationv1alpha1.EventGatewayVirtualCluster
		require.NoError(t, cl.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "virtual-cluster"}, &virtualCluster))
		require.NoError(t, cl.Create(ctx, listener))
		require.NoError(t, cl.Create(ctx, forward))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			for _, pod := range []*fakeGWAdmin{pod0, pod1} {
				g, ok, _ := pod.state(gatewayID(ct, gateway))
				if !assert.True(ct, ok) || !assert.Len(ct, g.entities.Listeners, 1) {
					continue
				}
				l := g.entities.Listeners[0]
				assert.Equal(ct, string(listener.UID), l.Id.String())
				if assert.Len(ct, l.Policies, 1) {
					assert.Equal(ct, string(forward.UID), l.Policies[0].Id.String())
					policy, err := json.Marshal(l.Policies[0])
					if assert.NoError(ct, err) {
						var fields struct {
							Config struct {
								Destination map[string]any `json:"destination"`
							} `json:"config"`
						}
						assert.NoError(ct, json.Unmarshal(policy, &fields))
						// Sent by id: gw-admin keeps its name along.
						assert.Equal(ct, string(virtualCluster.UID), fields.Config.Destination["id"])
					}
				}
			}
		}, waitTime, tickTime)
		expectEntityProgrammed(t, listener, metav1.ConditionTrue, "Programmed")
		expectEntityProgrammed(t, forward, metav1.ConditionTrue, "Programmed")
	})

	t.Run("the entities of a deleted gateway report it once it is gone", func(t *testing.T) {
		require.NoError(t, cl.Delete(ctx, gateway))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			err := cl.Get(ctx, client.ObjectKeyFromObject(gateway), &eventgatewayv1alpha1.OnPremEventGateway{})
			assert.True(ct, apierrors.IsNotFound(err), "the gateway must be gone: %v", err)
		}, waitTime, tickTime)
		expectProgrammed(t, "other", metav1.ConditionFalse, "GatewayNotFound")
		expectEntityProgrammed(t, &configurationv1alpha1.EventGatewayVirtualCluster{Name: "virtual-cluster", Namespace: ns.Name},
			metav1.ConditionFalse, "GatewayNotFound")
		for _, name := range []string{"parent", "child"} {
			expectEntityProgrammed(t, &configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy{Name: name, Namespace: ns.Name},
				metav1.ConditionFalse, "GatewayNotFound")
		}
		expectEntityProgrammed(t, &configurationv1alpha1.EventGatewayListener{Name: "listener", Namespace: ns.Name},
			metav1.ConditionFalse, "GatewayNotFound")
		expectEntityProgrammed(t, &configurationv1alpha1.EventGatewayListenerPolicy{Name: "forward", Namespace: ns.Name},
			metav1.ConditionFalse, "GatewayNotFound")
		// No gateway holds the value of the static key anymore: it loses its
		// fingerprint, and can be attached to another gateway.
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			var key configurationv1alpha1.EventGatewayStaticKey
			if assert.NoError(ct, cl.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "key"}, &key)) {
				assert.Empty(ct, key.Status.CreateInputsHash)
				assert.Nil(ct, apimeta.FindStatusCondition(key.GetConditions(), konnectv1alpha1.CreateInputsAppliedConditionType))
				if cond := apimeta.FindStatusCondition(key.GetConditions(), "Programmed"); assert.NotNil(ct, cond) {
					assert.Equal(ct, "GatewayNotFound", cond.Reason)
				}
			}
		}, waitTime, tickTime)
		require.NoError(t, cl.Patch(ctx, &configurationv1alpha1.EventGatewayStaticKey{Name: "key", Namespace: ns.Name},
			client.RawPatch(types.MergePatchType, []byte(`{"spec":{"parentRef":{"name":"another-gateway"}}}`))),
			"without its fingerprint, the static key can be attached to another gateway")
	})
}

// TestOnPremEventGatewayPushWithoutKonnectControllers verifies that the
// OnPremEventGateway controller finds the entities of a gateway when the
// Konnect controllers, which also register their indexes, are disabled.
func TestOnPremEventGatewayPushWithoutKonnectControllers(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	mgr, logs := newManagerWithoutResync(t, ctx, cfg)
	require.NoError(t, kgomanager.SetupCacheIndexes(ctx, mgr, kgomanager.Config{OnPremEventGatewayControllerEnabled: true}))

	cl := mgr.GetClient()
	gwAdmin := newTestGWAdmin(t, cl, ns.Name)
	require.NoError(t, gwAdmin.reconciler(ctx, mgr).SetupWithManager(ctx, mgr))
	var wg sync.WaitGroup
	wg.Go(func() { assert.NoError(t, mgr.Start(ctx)) })
	t.Cleanup(func() {
		wg.Wait()
		envtest.DumpLogsIfTestFailed(t, logs)
	})
	require.True(t, mgr.GetCache().WaitForCacheSync(ctx))

	pod := gwAdmin.provision(ctx)
	gateway := objectFromYAML[eventgatewayv1alpha1.OnPremEventGateway](t, ns.Name, `
metadata: {name: gateway}
spec:
  gwAdminRef: {name: `+testGWAdminName+`}
`)
	require.NoError(t, cl.Create(ctx, gateway))
	backendCluster := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name,
		backendClusterYAML("backend-cluster", "backend-cluster", gateway.Name))
	require.NoError(t, cl.Create(ctx, backendCluster))

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assert.Equal(ct, []string{"backend-cluster"}, backendClusterNames(ct, pod, gateway))
	}, waitTime, tickTime)
}

// testGWAdminCPBundle is the cp server CA bundle Secret of the GWAdmin of the
// tests.
const testGWAdminCPBundle = "gw-admin-cp-server-ca-bundle" //nolint:gosec // the name of a Secret

// publishCP publishes the cp server CA bundle of the GWAdmin in its status,
// as the data planes need it.
func (g *testGWAdmin) publishCP(ctx context.Context) {
	g.t.Helper()
	require.NoError(g.t, g.cl.Create(ctx, &corev1.Secret{
		Name: testGWAdminCPBundle, Namespace: g.namespace,
		Data: map[string][]byte{"ca.crt": gwadminsynctest.NewCA(g.t, "cp-server-ca").PEM},
	}))
	g.updateStatus(ctx, func(status *operatorv1alpha1.GWAdminStatus) {
		status.TLS.CPServerCABundleSecretName = testGWAdminCPBundle
	})
}

// publishClientCA publishes a new cp client CA of the GWAdmin in the operator
// namespace, as the GWAdmin controller does once the gw-admin pods trust it,
// and returns its certificate in PEM.
func (g *testGWAdmin) publishClientCA(ctx context.Context) []byte {
	g.t.Helper()
	cert, key := certificate.MustGenerateCertPEMFormat(
		certificate.WithCommonName("gw-admin cp client CA"),
		certificate.WithCATrue(),
	)
	secret := &corev1.Secret{
		Name: gwadminref.CPClientCASecretName(g.gwAdmin), Namespace: g.namespace,
		Labels: map[string]string{
			consts.GWAdminUIDLabel:                        string(g.gwAdmin.UID),
			consts.GatewayOperatorManagedByNameLabel:      g.gwAdmin.Name,
			consts.GatewayOperatorManagedByNamespaceLabel: g.gwAdmin.Namespace,
		},
		Type: corev1.SecretTypeTLS,
	}
	_, err := controllerutil.CreateOrUpdate(ctx, g.cl, secret, func() error {
		secret.Data = map[string][]byte{"tls.crt": cert, "tls.key": key}
		return nil
	})
	require.NoError(g.t, err)
	return cert
}

// selfSignedCertificatePEM returns a self-signed certificate in PEM.
func selfSignedCertificatePEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "event-gateway-dp"},
		NotBefore:    time.Now(),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// TestOnPremEventGatewayEntityKinds verifies that the entities of every kind
// of an OnPremEventGateway are pushed to every gw-admin pod of its GWAdmin,
// with the data plane certificates, left out and reported when they can't
// be sent, and pushed again when a Secret they read changes.
func TestOnPremEventGatewayEntityKinds(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	// A resync would push again to a new gw-admin pod: only the watches must.
	mgr, logs := newManagerWithoutResync(t, ctx, cfg)
	cl := mgr.GetClient()
	gwAdmin := newTestGWAdmin(t, cl, ns.Name)
	envtest.StartReconcilersWithConfig(ctx, t, mgr, logs, onPremControllerConfig, gwAdmin.reconciler(ctx, mgr))

	newGateway := func(name string) *eventgatewayv1alpha1.OnPremEventGateway {
		return objectFromYAML[eventgatewayv1alpha1.OnPremEventGateway](t, ns.Name, `
metadata: {name: `+name+`}
spec:
  gwAdminRef: {name: `+testGWAdminName+`}
`)
	}
	getGateway := func(ct *assert.CollectT, gateway *eventgatewayv1alpha1.OnPremEventGateway) *eventgatewayv1alpha1.OnPremEventGateway {
		g := &eventgatewayv1alpha1.OnPremEventGateway{}
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(gateway), g)) {
			return nil
		}
		return g
	}
	conditionOf := func(ct *assert.CollectT, gateway *eventgatewayv1alpha1.OnPremEventGateway, conditionType string) *metav1.Condition {
		g := getGateway(ct, gateway)
		if g == nil {
			return nil
		}
		cond := apimeta.FindStatusCondition(g.Status.Conditions, conditionType)
		assert.NotNil(ct, cond, "condition %s", conditionType)
		if cond != nil {
			assert.Equal(ct, g.Generation, cond.ObservedGeneration)
		}
		return cond
	}
	expectNotPushed := func(t *testing.T, gateway *eventgatewayv1alpha1.OnPremEventGateway, reason, message string) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			for _, conditionType := range []string{"Programmed", "ConfigurationPushed"} {
				if cond := conditionOf(ct, gateway, conditionType); cond != nil {
					assert.Equal(ct, metav1.ConditionFalse, cond.Status)
					assert.Equal(ct, reason, cond.Reason)
					assert.Contains(ct, cond.Message, message)
				}
			}
		}, waitTime, tickTime)
	}
	// expectPushed waits for the gateway to be Programmed, and for every pod
	// to hold what check expects.
	expectPushed := func(t *testing.T, gateway *eventgatewayv1alpha1.OnPremEventGateway, pods []*fakeGWAdmin, check func(ct *assert.CollectT, g fakeGateway, expected []uuid.UUID)) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if programmed := conditionOf(ct, gateway, "Programmed"); programmed != nil {
				assert.Equal(ct, metav1.ConditionTrue, programmed.Status, programmed.Message)
				assert.Equal(ct, "Programmed", programmed.Reason)
			}
			if pushed := conditionOf(ct, gateway, "ConfigurationPushed"); pushed != nil {
				assert.Equal(ct, metav1.ConditionTrue, pushed.Status, pushed.Message)
			}
			for i, pod := range pods {
				g, ok, expected := pod.state(gatewayID(ct, gateway))
				if assert.True(ct, ok, "gw-admin pod %d doesn't know the gateway", i) {
					assert.Equal(ct, gateway.Name, g.name)
					check(ct, g, expected)
				}
			}
		}, waitTime, tickTime)
	}

	gatewayA := newGateway("gateway-a")
	require.NoError(t, cl.Create(ctx, gatewayA))

	gwAdmin.createGWAdmin(ctx)
	gwAdmin.publishAPI(ctx)
	gwAdmin.issueOperatorClientCertificate(ctx)
	pod0 := gwAdmin.startPod(ctx, "gw-admin-0", "10.0.0.1")
	pod1 := gwAdmin.startPod(ctx, "gw-admin-1", "10.0.0.2")

	t.Run("a gateway is pushed to every gw-admin pod over mutual TLS", func(t *testing.T) {
		expectPushed(t, gatewayA, []*fakeGWAdmin{pod0, pod1}, func(ct *assert.CollectT, g fakeGateway, expected []uuid.UUID) {
			// With no data plane certificate yet, the pods don't wait for
			// the gateway to turn ready: they couldn't.
			assert.Empty(ct, expected)
			assert.Empty(ct, g.entities.BackendClusters)
		})
		require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(gatewayA), gatewayA))
		require.Contains(t, gatewayA.Finalizers, egonprem.FinalizerGWAdminCleanup)
		require.Equal(t, gwadminsynctest.ServerURL(ns.Name), gatewayA.Status.ServerURL)
	})

	backendCluster := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, `
metadata: {name: backend-cluster}
spec:`+onPremEventGatewayParentRef(gatewayA.Name)+`
  apiSpec:
    name: backend-cluster
    bootstrapServers: ["kafka:9092"]
    insecureAllowAnonymousVirtualClusterAuth: Enabled
    authentication: {type: anonymous, anonymous: {}}
    tls: {enabled: Disabled}
`)
	certPEM := selfSignedCertificatePEM(t)
	certificate := objectFromYAML[configurationv1alpha1.EventGatewayDataPlaneCertificate](t, ns.Name, `
metadata: {name: dp-certificate}
spec:`+onPremEventGatewayParentRef(gatewayA.Name)+`
  apiSpec:
    certificate: {type: secretRef, secretRef: {name: dp-tls, key: tls.crt}}
`)

	t.Run("its backend clusters and data plane certificates are pushed", func(t *testing.T) {
		require.NoError(t, cl.Create(ctx, &corev1.Secret{
			Name: "dp-tls", Namespace: ns.Name,
			Data: map[string][]byte{"tls.crt": []byte(certPEM)},
		}))
		require.NoError(t, cl.Create(ctx, backendCluster))
		require.NoError(t, cl.Create(ctx, certificate))
		expectPushed(t, gatewayA, []*fakeGWAdmin{pod0, pod1}, func(ct *assert.CollectT, g fakeGateway, _ []uuid.UUID) {
			if assert.Len(ct, g.entities.BackendClusters, 1) {
				bc := g.entities.BackendClusters[0]
				assert.Equal(ct, string(backendCluster.UID), bc.Id.String())
				assert.Equal(ct, "backend-cluster", bc.Name)
				assert.Equal(ct, []string{"kafka:9092"}, bc.BootstrapServers)
				assert.Equal(ct, backendCluster.CreationTimestamp.UTC(), bc.CreatedAt)
			}
			if assert.Len(ct, g.certificates, 1) {
				cert, ok := g.certificates[uuid.MustParse(string(certificate.UID))]
				if assert.True(ct, ok) {
					assert.Equal(ct, certPEM, cert.Certificate)
				}
			}
		})
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := conditionOf(ct, gatewayA, "ConfigurationPushed"); cond != nil {
				assert.Equal(ct, metav1.ConditionTrue, cond.Status, cond.Message)
			}
		}, waitTime, tickTime)
	})

	t.Run("a change to a Secret an entity reads is pushed", func(t *testing.T) {
		renewedPEM := selfSignedCertificatePEM(t)
		secret := &corev1.Secret{}
		require.NoError(t, cl.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "dp-tls"}, secret))
		secret.Data["tls.crt"] = []byte(renewedPEM)
		require.NoError(t, cl.Update(ctx, secret))
		expectPushed(t, gatewayA, []*fakeGWAdmin{pod0, pod1}, func(ct *assert.CollectT, g fakeGateway, _ []uuid.UUID) {
			cert, ok := g.certificates[uuid.MustParse(string(certificate.UID))]
			if assert.True(ct, ok) {
				assert.Equal(ct, renewedPEM, cert.Certificate)
			}
		})
	})

	t.Run("a data plane certificate that can't be sent anymore is no longer trusted", func(t *testing.T) {
		certID := uuid.MustParse(string(certificate.UID))
		setKey := func(key string) {
			require.NoError(t, retry.RetryOnConflict(retry.DefaultRetry, func() error {
				if err := cl.Get(ctx, client.ObjectKeyFromObject(certificate), certificate); err != nil {
					return err
				}
				certificate.Spec.APISpec.Certificate.SecretRef.Key = key
				return cl.Update(ctx, certificate)
			}))
		}
		setKey("missing")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			for i, pod := range []*fakeGWAdmin{pod0, pod1} {
				g, ok, _ := pod.state(gatewayID(ct, gatewayA))
				if assert.True(ct, ok) {
					assert.NotContains(ct, g.certificates, certID, "gw-admin pod %d still trusts the certificate", i)
				}
			}
		}, waitTime, tickTime)

		setKey("tls.crt")
		expectPushed(t, gatewayA, []*fakeGWAdmin{pod0, pod1}, func(ct *assert.CollectT, g fakeGateway, _ []uuid.UUID) {
			assert.Contains(ct, g.certificates, certID)
		})
	})

	t.Run("its virtual clusters and listeners are pushed, with their policies", func(t *testing.T) {
		virtualCluster := objectFromYAML[configurationv1alpha1.EventGatewayVirtualCluster](t, ns.Name, `
metadata: {name: virtual-cluster}
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: backend-cluster}}
  apiSpec:
    name: virtual-cluster
    aclMode: passthrough
    authentication: [{type: anonymous}]
    dnsLabel: virtual-cluster
`)
		listener := objectFromYAML[configurationv1alpha1.EventGatewayListener](t, ns.Name, `
metadata: {name: listener}
spec:`+onPremEventGatewayParentRef(gatewayA.Name)+`
  apiSpec:
    name: listener
    addresses: ["0.0.0.0"]
    ports: [19092]
`)
		forward := objectFromYAML[configurationv1alpha1.EventGatewayListenerPolicy](t, ns.Name, `
metadata: {name: forward}
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: listener}}
  apiSpec:
    type: forwardToVirtualCluster
    forwardToVirtualCluster:
      name: forward
      config:
        type: portMapping
        portMapping: {advertisedHost: localhost, destination: {name: virtual-cluster}}
`)
		for _, obj := range []client.Object{virtualCluster, listener, forward} {
			require.NoError(t, cl.Create(ctx, obj))
		}
		expectPushed(t, gatewayA, []*fakeGWAdmin{pod0, pod1}, func(ct *assert.CollectT, g fakeGateway, _ []uuid.UUID) {
			if assert.Len(ct, g.entities.VirtualClusters, 1) {
				vc := g.entities.VirtualClusters[0]
				assert.Equal(ct, string(virtualCluster.UID), vc.Id.String())
				dest, err := vc.Destination.AsBackendClusterReferenceById()
				if assert.NoError(ct, err) {
					assert.Equal(ct, string(backendCluster.UID), dest.Id.String())
				}
			}
			if assert.Len(ct, g.entities.Listeners, 1) {
				l := g.entities.Listeners[0]
				assert.Equal(ct, string(listener.UID), l.Id.String())
				if assert.Len(ct, l.Policies, 1) {
					assert.Equal(ct, string(forward.UID), l.Policies[0].Id.String())
				}
			}
		})
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := conditionOf(ct, gatewayA, "ConfigurationPushed"); cond != nil {
				assert.Equal(ct, metav1.ConditionTrue, cond.Status, cond.Message)
			}
		}, waitTime, tickTime)
	})

	t.Run("an entity that can't be sent stops the push and is reported", func(t *testing.T) {
		duplicate := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, `
metadata: {name: duplicate-name}
spec:`+onPremEventGatewayParentRef(gatewayA.Name)+`
  apiSpec:
    name: backend-cluster
    bootstrapServers: ["kafka:9092"]
    insecureAllowAnonymousVirtualClusterAuth: Enabled
    authentication: {type: anonymous, anonymous: {}}
    tls: {enabled: Disabled}
`)
		taken := `its spec.apiSpec.name "backend-cluster" is already the one of EventGatewayBackendCluster ` + ns.Name + "/backend-cluster"
		programmed := func(ct *assert.CollectT, obj *configurationv1alpha1.EventGatewayBackendCluster) *metav1.Condition {
			return programmedOf(ctx, ct, cl, obj.DeepCopy())
		}
		renameDuplicate := func(t *testing.T, name string) {
			t.Helper()
			require.NoError(t, cl.Patch(ctx, duplicate, client.RawPatch("application/merge-patch+json",
				[]byte(`{"spec":{"apiSpec":{"name":"`+name+`"}}}`))))
		}

		// Never sent, it is only left out: the push goes on.
		require.NoError(t, cl.Create(ctx, duplicate))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := programmed(ct, duplicate); cond != nil {
				assert.Equal(ct, metav1.ConditionFalse, cond.Status)
				assert.Equal(ct, "Invalid", cond.Reason)
				assert.Contains(ct, cond.Message, taken)
			}
			if cond := programmed(ct, backendCluster); cond != nil {
				assert.Equal(ct, metav1.ConditionTrue, cond.Status, cond.Message)
			}
			if cond := conditionOf(ct, gatewayA, "ConfigurationPushed"); cond != nil {
				assert.Equal(ct, metav1.ConditionTrue, cond.Status, cond.Message)
			}
		}, waitTime, tickTime)

		// Under a name of its own, it is sent.
		renameDuplicate(t, "backend-cluster-2")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := programmed(ct, duplicate); cond != nil {
				assert.Equal(ct, metav1.ConditionTrue, cond.Status, cond.Message)
			}
			g, _, _ := pod0.state(gatewayID(t, gatewayA))
			assert.Len(ct, g.entities.BackendClusters, 2)
		}, waitTime, tickTime)

		// Sent, and renamed into the name the other runs with, it stops the
		// push: left out, it would be taken off the gateway.
		renameDuplicate(t, "backend-cluster")
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := conditionOf(ct, gatewayA, "ConfigurationPushed"); cond != nil {
				// The gateway names it, and so does the entity on its own status.
				assert.Equal(ct, metav1.ConditionFalse, cond.Status)
				assert.Equal(ct, "InvalidEntities", cond.Reason)
				assert.Contains(ct, cond.Message, "EventGatewayBackendCluster "+ns.Name+"/duplicate-name: ")
			}
			if cond := programmed(ct, duplicate); cond != nil {
				assert.Equal(ct, metav1.ConditionFalse, cond.Status)
				assert.Equal(ct, "Invalid", cond.Reason)
				assert.Contains(ct, cond.Message, taken)
			}
			if cond := programmed(ct, backendCluster); cond != nil {
				assert.Equal(ct, metav1.ConditionFalse, cond.Status, "the configuration isn't pushed")
				assert.Equal(ct, "GatewayNotProgrammed", cond.Reason)
			}
		}, waitTime, tickTime)
		// gw-admin keeps what it has.
		g, _, _ := pod0.state(gatewayID(t, gatewayA))
		require.Len(t, g.entities.BackendClusters, 2)

		require.NoError(t, cl.Delete(ctx, duplicate))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := conditionOf(ct, gatewayA, "ConfigurationPushed"); cond != nil {
				assert.Equal(ct, metav1.ConditionTrue, cond.Status, cond.Message)
			}
			g, _, _ := pod0.state(gatewayID(t, gatewayA))
			assert.Len(ct, g.entities.BackendClusters, 1)
		}, waitTime, tickTime)
	})

	t.Run("a configuration a gw-admin pod rejects is reported with the pod and the object at fault, then recovered", func(t *testing.T) {
		pod1.setReject(func(doc gwadminapi.GatewayEntitySet) string {
			for i, bc := range doc.BackendClusters {
				if slices.Contains(bc.BootstrapServers, "rejected:9092") {
					return fmt.Sprintf("backend_clusters.%d.bootstrap_servers", i)
				}
			}
			return ""
		})
		t.Cleanup(func() { pod1.setReject(nil) })
		require.NoError(t, cl.Patch(ctx, backendCluster, client.RawPatch("application/merge-patch+json",
			[]byte(`{"spec":{"apiSpec":{"bootstrapServers":["rejected:9092"]}}}`))))
		expectNotPushed(t, gatewayA, "ConfigurationPushFailed",
			"gw-admin pod gw-admin-1: failed to push the entities of the gateway: gw-admin returned 400 Bad Request: EventGatewayBackendCluster "+ns.Name+"/backend-cluster (entities.backend_clusters.0.bootstrap_servers): rejected by the test")
		// The pod keeps the previous entities, the other one got the new ones.
		g, _, _ := pod1.state(gatewayID(t, gatewayA))
		require.Equal(t, []string{"kafka:9092"}, g.entities.BackendClusters[0].BootstrapServers)
		g, _, _ = pod0.state(gatewayID(t, gatewayA))
		require.Equal(t, []string{"rejected:9092"}, g.entities.BackendClusters[0].BootstrapServers)

		require.NoError(t, cl.Patch(ctx, backendCluster, client.RawPatch("application/merge-patch+json",
			[]byte(`{"spec":{"apiSpec":{"bootstrapServers":["kafka-2:9092"]}}}`))))
		expectPushed(t, gatewayA, []*fakeGWAdmin{pod0, pod1}, func(ct *assert.CollectT, g fakeGateway, _ []uuid.UUID) {
			if assert.Len(ct, g.entities.BackendClusters, 1) {
				assert.Equal(ct, []string{"kafka-2:9092"}, g.entities.BackendClusters[0].BootstrapServers)
			}
		})
	})

}

// TestOnPremEventGatewayEntityStatus verifies the status of an entity
// through the life of its OnPremEventGateway: the gateway doesn't exist yet,
// it exists but can't be pushed to, it is pushed, and it is deleted.
func TestOnPremEventGatewayEntityStatus(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	mgr, logs := newManagerWithoutResync(t, ctx, cfg)
	cl := mgr.GetClient()
	gwAdmin := newTestGWAdmin(t, cl, ns.Name)
	envtest.StartReconcilersWithConfig(ctx, t, mgr, logs, onPremControllerConfig, gwAdmin.reconciler(ctx, mgr))

	listener := objectFromYAML[configurationv1alpha1.EventGatewayListener](t, ns.Name, `
metadata: {name: listener}
spec:`+onPremEventGatewayParentRef("gateway")+`
  apiSpec:
    name: listener
    addresses: ["0.0.0.0"]
    ports: [19092]
`)
	require.NoError(t, cl.Create(ctx, listener))
	expectStatusOf := func(t *testing.T, obj k8sutils.ConditionsAwareObject, status metav1.ConditionStatus, reason, message string) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if cond := programmedOf(ctx, ct, cl, obj); cond != nil {
				assert.Equal(ct, status, cond.Status)
				assert.Equal(ct, reason, cond.Reason)
				assert.Contains(ct, cond.Message, message)
				assert.Equal(ct, obj.GetGeneration(), cond.ObservedGeneration)
			}
		}, waitTime, tickTime)
	}
	expectStatus := func(t *testing.T, status metav1.ConditionStatus, reason, message string) {
		t.Helper()
		expectStatusOf(t, &configurationv1alpha1.EventGatewayListener{Namespace: ns.Name, Name: listener.Name}, status, reason, message)
	}

	t.Run("an entity of a gateway that doesn't exist reports it", func(t *testing.T) {
		expectStatus(t, metav1.ConditionFalse, "GatewayNotFound", "The OnPremEventGateway "+ns.Name+"/gateway does not exist")
	})

	gateway := objectFromYAML[eventgatewayv1alpha1.OnPremEventGateway](t, ns.Name, `
metadata: {name: gateway}
spec:
  gwAdminRef: {name: `+testGWAdminName+`}
`)
	t.Run("once the gateway exists, the entity reports why it can't be pushed", func(t *testing.T) {
		require.NoError(t, cl.Create(ctx, gateway))
		expectStatus(t, metav1.ConditionFalse, "GatewayNotProgrammed", "which is not programmed")
	})

	t.Run("once pushed, the entity is Programmed", func(t *testing.T) {
		gwAdmin.provision(ctx)
		expectStatus(t, metav1.ConditionTrue, "Programmed", "In the configuration of the OnPremEventGateway")
	})

	t.Run("the policy of a deleted listener reports it", func(t *testing.T) {
		other := objectFromYAML[configurationv1alpha1.EventGatewayListener](t, ns.Name, `
metadata: {name: other-listener}
spec:`+onPremEventGatewayParentRef("gateway")+`
  apiSpec:
    name: other-listener
    addresses: ["0.0.0.0"]
    ports: [19093]
`)
		policy := objectFromYAML[configurationv1alpha1.EventGatewayListenerPolicy](t, ns.Name, `
metadata: {name: forward}
spec:
  eventGatewayListenerRef: {type: namespacedRef, namespacedRef: {name: other-listener}}
  apiSpec:
    type: forwardToVirtualCluster
    forwardToVirtualCluster:
      name: forward
      config:
        type: portMapping
        portMapping: {advertisedHost: localhost, destination: {name: missing}}
`)
		require.NoError(t, cl.Create(ctx, other))
		require.NoError(t, cl.Create(ctx, policy))
		expectStatusOf(t, policy, metav1.ConditionFalse, "Invalid", `EventGatewayVirtualCluster `+ns.Name+`/missing`)
		require.NoError(t, cl.Delete(ctx, other))
		expectStatusOf(t, policy, metav1.ConditionFalse, "Detached", "its EventGatewayListener "+ns.Name+"/other-listener does not exist")
	})

	t.Run("the policy of a virtual cluster whose backend cluster is deleted reports it", func(t *testing.T) {
		backendCluster := objectFromYAML[configurationv1alpha1.EventGatewayBackendCluster](t, ns.Name, `
metadata: {name: backend-cluster}
spec:`+onPremEventGatewayParentRef("gateway")+`
  apiSpec:
    name: backend-cluster
    bootstrapServers: ["kafka:9092"]
    insecureAllowAnonymousVirtualClusterAuth: Enabled
    authentication: {type: anonymous, anonymous: {}}
    tls: {enabled: Disabled}
`)
		virtualCluster := objectFromYAML[configurationv1alpha1.EventGatewayVirtualCluster](t, ns.Name, `
metadata: {name: virtual-cluster}
spec:
  eventGatewayBackendClusterRef: {type: namespacedRef, namespacedRef: {name: backend-cluster}}
  apiSpec:
    name: virtual-cluster
    aclMode: enforce_on_gateway
    authentication: [{type: anonymous}]
    dnsLabel: virtual-cluster
`)
		policy := objectFromYAML[configurationv1alpha1.EventGatewayVirtualClusterPolicy](t, ns.Name, `
metadata: {name: acls}
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: virtual-cluster}}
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
		for _, obj := range []client.Object{backendCluster, virtualCluster, policy} {
			require.NoError(t, cl.Create(ctx, obj))
		}
		expectStatusOf(t, policy, metav1.ConditionTrue, "Programmed", "In the configuration of the OnPremEventGateway")
		// Neither the policy nor its virtual cluster change: only the
		// deletion of the backend cluster tells.
		require.NoError(t, cl.Delete(ctx, backendCluster))
		missing := "EventGatewayBackendCluster " + ns.Name + "/backend-cluster"
		expectStatusOf(t, virtualCluster, metav1.ConditionFalse, "Detached", "its "+missing+" does not exist")
		expectStatusOf(t, policy, metav1.ConditionFalse, "Detached", "the "+missing+" it descends from does not exist")
	})

	t.Run("the entities of a gateway whose GWAdmin is gone report it", func(t *testing.T) {
		require.NoError(t, cl.Delete(ctx, gwAdmin.gwAdmin))
		gwAdmin.updateEndpoints(ctx, func([]discoveryv1.Endpoint) []discoveryv1.Endpoint { return nil })
		expectStatus(t, metav1.ConditionFalse, "GatewayNotProgrammed", "which is not programmed")
	})

	t.Run("the entities of a deleted gateway report it once it is gone", func(t *testing.T) {
		require.NoError(t, cl.Delete(ctx, gateway))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			err := cl.Get(ctx, client.ObjectKeyFromObject(gateway), &eventgatewayv1alpha1.OnPremEventGateway{})
			assert.True(ct, apierrors.IsNotFound(err), "the gateway must be gone: %v", err)
		}, waitTime, tickTime)
		// The entity doesn't change: the deletion of the gateway triggers it.
		expectStatus(t, metav1.ConditionFalse, "GatewayNotFound", "The OnPremEventGateway "+ns.Name+"/gateway does not exist")
	})
}
