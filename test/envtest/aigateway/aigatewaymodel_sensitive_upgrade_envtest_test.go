package aigateway

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlenvtest "sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/helpers/kcfg"
)

// legacySecretAccessKeyPath is the path, below spec, of a Redis cloud-auth
// secret that releases up to v2.4.0 stored as a plain string and that is now a
// SensitiveDataSource object.
var legacySecretAccessKeyPath = []string{
	"apiSpec", "model", "config", "balancer", "semantic", "vectordb", "redis",
	"cloudAuthentication", "aws", "secretAccessKey",
}

// TestAIGatewayModel_PlainStringSecretAfterCRDUpgrade pins what happens to an
// AIGatewayModel stored while a Redis cloud-auth secret was a plain string, once
// the CRD is upgraded to the SensitiveDataSource object shape:
//   - the typed client still decodes it, as an inline value, so the operator
//     sends the same value to Konnect and on-prem AI Gateways;
//   - every write that keeps the string is rejected, including metadata-only
//     patches and status updates: SensitiveDataSource's CEL rules fail on a
//     string ("invalid data") and, unlike the schema type check, are not
//     ratcheted. Server-side apply of the legacy manifest fails to build the
//     typed patch;
//   - a typed Update rewrites the field to the object shape with the same value,
//     after which every write works again.
func TestAIGatewayModel_PlainStringSecretAfterCRDUpgrade(t *testing.T) {
	ctx := t.Context()

	scheme := envtest.Scheme(t)
	require.NoError(t, aiconfigurationv1alpha1.AddToScheme(scheme))
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))

	cfg, ns := envtest.Setup(t, ctx, scheme, envtest.WithInstallKongCRDs(false))
	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	newCRD := readAIGatewayModelCRD(t)
	legacyCRD := newCRD.DeepCopy()
	for i := range legacyCRD.Spec.Versions {
		setSchemaProperty(t, &legacyCRD.Spec.Versions[i].Schema.OpenAPIV3Schema.Properties, append([]string{"spec"}, legacySecretAccessKeyPath...),
			apiextensionsv1.JSONSchemaProps{Type: "string", MaxLength: new(int64(253))})
	}

	t.Log("installing the AIGatewayModel CRD with the legacy plain-string secret")
	_, err = ctrlenvtest.InstallCRDs(cfg, ctrlenvtest.CRDInstallOptions{
		CRDs: []*apiextensionsv1.CustomResourceDefinition{legacyCRD},
	})
	require.NoError(t, err)

	existing := legacyModel(t, ns.Name, "existing", "old-secret")
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.NoError(c, cl.Create(ctx, existing.DeepCopy()))
	}, 30*time.Second, 200*time.Millisecond, "creating the object with the legacy string shape")
	key := client.ObjectKey{Namespace: ns.Name, Name: "existing"}

	t.Log("upgrading the CRD to the SensitiveDataSource object shape")
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var crd apiextensionsv1.CustomResourceDefinition
		if !assert.NoError(c, cl.Get(ctx, client.ObjectKey{Name: newCRD.Name}, &crd)) {
			return
		}
		crd.Spec = newCRD.Spec
		assert.NoError(c, cl.Update(ctx, &crd))
	}, 30*time.Second, 200*time.Millisecond)

	// The API server swaps the validator asynchronously: wait until a new object
	// with the string shape is rejected.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		err := cl.Create(ctx, legacyModel(t, ns.Name, "new", "new-secret"), client.DryRunAll)
		assert.True(c, apierrors.IsInvalid(err), "expected an Invalid error, got %v", err)
	}, 30*time.Second, 200*time.Millisecond, "creating an object with the string shape must be rejected after the upgrade")

	storedSecret := func(t *testing.T) any {
		t.Helper()
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(aiconfigurationv1alpha1.GroupVersion.WithKind("AIGatewayModel"))
		require.NoError(t, cl.Get(ctx, key, u))
		v, found, err := unstructured.NestedFieldNoCopy(u.Object, append([]string{"spec"}, legacySecretAccessKeyPath...)...)
		require.NoError(t, err)
		require.True(t, found)
		return v
	}

	t.Run("typed client decodes the stored string as an inline value", func(t *testing.T) {
		require.Equal(t, "old-secret", storedSecret(t))

		var obj aiconfigurationv1alpha1.AIGatewayModel
		require.NoError(t, cl.Get(ctx, key, &obj))
		got := obj.Spec.APISpec.Model.Config.Balancer.Semantic.Vectordb.Redis.CloudAuthentication.AWS.SecretAccessKey
		require.Equal(t, aiconfigurationv1alpha1.SensitiveDataSourceTypeInline, got.Type)
		require.Equal(t, "old-secret", got.GetValue())
	})

	mergePatchLabel := func(value string) error {
		obj := &aiconfigurationv1alpha1.AIGatewayModel{Namespace: ns.Name, Name: "existing"}
		return cl.Patch(ctx, obj, client.RawPatch(types.MergePatchType,
			[]byte(`{"metadata":{"labels":{"touched":"`+value+`"}}}`)))
	}
	updateStatus := func() error {
		var obj aiconfigurationv1alpha1.AIGatewayModel
		if err := cl.Get(ctx, key, &obj); err != nil {
			return err
		}
		meta.SetStatusCondition(&obj.Status.Conditions, metav1.Condition{
			Type: "Programmed", Status: metav1.ConditionTrue, Reason: "Programmed", ObservedGeneration: obj.Generation,
		})
		return cl.Status().Update(ctx, &obj)
	}
	const secretCELError = "invalid data, expected a map for the provided schema with type=object"

	t.Run("a metadata-only patch is rejected while the string is stored", func(t *testing.T) {
		err := mergePatchLabel("before")
		require.True(t, apierrors.IsInvalid(err), "expected an Invalid error, got %v", err)
		require.ErrorContains(t, err, secretCELError)
		require.Equal(t, "old-secret", storedSecret(t))
	})

	t.Run("a status update is rejected while the string is stored", func(t *testing.T) {
		err := updateStatus()
		require.True(t, apierrors.IsInvalid(err), "expected an Invalid error, got %v", err)
		require.ErrorContains(t, err, secretCELError)
		require.Equal(t, "old-secret", storedSecret(t))
	})

	t.Run("changing the value with the string shape is rejected", func(t *testing.T) {
		obj := &aiconfigurationv1alpha1.AIGatewayModel{Namespace: ns.Name, Name: "existing"}
		err := cl.Patch(ctx, obj, client.RawPatch(types.MergePatchType,
			[]byte(`{"spec":{"apiSpec":{"model":{"config":{"balancer":{"semantic":{"vectordb":{"redis":{"cloudAuthentication":{"aws":{"secretAccessKey":"changed"}}}}}}}}}}}`)))
		require.True(t, apierrors.IsInvalid(err), "expected an Invalid error, got %v", err)
		require.Equal(t, "old-secret", storedSecret(t))
	})

	t.Run("server-side apply of the unchanged legacy manifest is rejected", func(t *testing.T) {
		manifest := legacyModel(t, ns.Name, "existing", "old-secret")
		err := cl.Apply(ctx, client.ApplyConfigurationFromUnstructured(manifest), client.FieldOwner("gitops"), client.ForceOwnership)
		require.ErrorContains(t, err, "expected map")
		require.Equal(t, "old-secret", storedSecret(t))
	})

	t.Run("a typed update rewrites the stored string to the object shape", func(t *testing.T) {
		var obj aiconfigurationv1alpha1.AIGatewayModel
		require.NoError(t, cl.Get(ctx, key, &obj))
		obj.Labels["updated"] = "true"
		require.NoError(t, cl.Update(ctx, &obj))
		require.Equal(t, map[string]any{"type": "inline", "value": "old-secret"}, storedSecret(t))
	})

	t.Run("after the rewrite, metadata patches and status updates work again", func(t *testing.T) {
		require.NoError(t, mergePatchLabel("after"))
		require.NoError(t, updateStatus())
	})
}

func readAIGatewayModelCRD(t *testing.T) *apiextensionsv1.CustomResourceDefinition {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(kcfg.KongOperatorCRDsPath(), "aiconfiguration.konghq.com_aigatewaymodels.yaml"))
	require.NoError(t, err)
	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(data, &crd))
	return &crd
}

// setSchemaProperty replaces the schema of the property at path. JSONSchemaProps
// maps hold values, so each level is copied, modified and written back.
func setSchemaProperty(t *testing.T, props *map[string]apiextensionsv1.JSONSchemaProps, path []string, leaf apiextensionsv1.JSONSchemaProps) {
	t.Helper()
	child, ok := (*props)[path[0]]
	require.True(t, ok, "schema property %q not found", path[0])
	if len(path) == 1 {
		leaf.Description = child.Description
		(*props)[path[0]] = leaf
		return
	}
	setSchemaProperty(t, &child.Properties, path[1:], leaf)
	(*props)[path[0]] = child
}

// legacyModel returns an AIGatewayModel manifest whose vectordb Redis AWS
// secretAccessKey is a plain string, as releases up to v2.4.0 stored it.
func legacyModel(t *testing.T, namespace, name, secret string) *unstructured.Unstructured {
	t.Helper()
	obj := &aiconfigurationv1alpha1.AIGatewayModel{
		Kind:       "AIGatewayModel",
		APIVersion: aiconfigurationv1alpha1.GroupVersion.String(),
		Namespace:  namespace,
		Name:       name,
		Labels:     map[string]string{"app": "upgrade-test"},
		Spec: aiconfigurationv1alpha1.AIGatewayModelSpec{
			AIGatewayRef: aiconfigurationv1alpha1.AIGatewayRef{
				NamespacedRef: &commonv1alpha1.NamespacedRef{Name: "aigateway-1"},
			},
			APISpec: aiconfigurationv1alpha1.AIGatewayModelAPISpec{
				AIGatewayModelConfig: &aiconfigurationv1alpha1.AIGatewayModelConfig{
					Type: aiconfigurationv1alpha1.AIGatewayModelConfigTypeModel,
					Model: &aiconfigurationv1alpha1.AIGatewayModelModel{
						Name:         "model1",
						DisplayName:  "Test Model",
						Capabilities: []string{"generate"},
						Formats:      []aiconfigurationv1alpha1.AIGatewayModelFormat{{Type: "openai"}},
						Config: aiconfigurationv1alpha1.AIGatewayModelModelConfig{
							Route: aiconfigurationv1alpha1.AIGatewayModelRouteConfig{Paths: []string{"/v1/chat/completions"}},
							Balancer: &aiconfigurationv1alpha1.AIGatewayModelModelConfigBalancer{
								Algorithm: aiconfigurationv1alpha1.AIGatewayModelModelConfigBalancerTypeSemantic,
								Semantic: &aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfig{
									Embeddings: aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigEmbeddings{
										Name:     "text-embedding-3-small",
										Provider: "modelprovider-1",
										Config: &aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigEmbeddingsConfig{
											Type: aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigEmbeddingsConfigTypeOpenai,
										},
									},
									Vectordb: &aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigVectordb{
										Type: aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigVectordbTypeRedis,
										Redis: &aiconfigurationv1alpha1.AIGatewayModelVectorDBConfigRedis{
											Host:           "redis.example.com",
											Dimensions:     1536,
											DistanceMetric: "cosine",
											CloudAuthentication: &aiconfigurationv1alpha1.AIGatewayModelVectorDBConfigRedisCloudAuthentication{
												Type: aiconfigurationv1alpha1.AIGatewayModelVectorDBConfigRedisCloudAuthenticationTypeAWS,
												AWS: &aiconfigurationv1alpha1.AIGatewayRedisAWSAuthentication{
													AccessKeyID: "AKIAEXAMPLE",
												},
											},
										},
									},
								},
							},
						},
						Targets: []aiconfigurationv1alpha1.AIGatewayTarget{{
							Name:     "target1",
							Provider: aiconfigurationv1alpha1.AIGatewayModelProviderRef{Name: "modelprovider-1"},
							Config: &aiconfigurationv1alpha1.AIGatewayTargetConfig{
								Type:   aiconfigurationv1alpha1.AIGatewayTargetConfigTypeOpenai,
								Openai: &aiconfigurationv1alpha1.AIGatewayTargetOpenaiConfig{},
							},
						}},
					},
				},
			},
		},
	}
	content, err := k8sruntime.DefaultUnstructuredConverter.ToUnstructured(obj)
	require.NoError(t, err)
	u := &unstructured.Unstructured{Object: content}
	require.NoError(t, unstructured.SetNestedField(u.Object, secret, append([]string{"spec"}, legacySecretAccessKeyPath...)...))
	return u
}
