package v1alpha1

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestSDKOpsAPISpec_SecretInSliceDoesNotMutateObject guards the deep copy in
// the generated sdkOpsAPISpec: a Secret-sourced leaf inside a slice under a
// union variant shares its backing array with the object, so resolving into
// a shallow copy would leak the Secret value into the object (and the cache).
func TestSDKOpsAPISpec_SecretInSliceDoesNotMutateObject(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Secret{
		Name: "openai-creds", Namespace: "default",
		Data: map[string][]byte{"authorization": []byte("Bearer sk-secret")},
	}).Build()

	obj := &AIGatewayModelProvider{
		Name: "provider", Namespace: "default",
		Spec: AIGatewayModelProviderSpec{
			APISpec: AIGatewayModelProviderAPISpec{
				AIGatewayModelProviderConfig: &AIGatewayModelProviderConfig{
					Type: AIGatewayModelProviderConfigTypeOpenai,
					Openai: &AIGatewayModelProviderOpenai{
						Name:        "openai-provider",
						DisplayName: "OpenAI",
						Config: AIGatewayModelProviderOpenaiConfig{
							Auth: AIGatewayModelProviderConfigAuthBasic{
								Headers: []AIGatewayModelProviderConfigAuthBasicHeaders{{
									Name: "Authorization",
									Value: SensitiveDataSource{
										Type:      SensitiveDataSourceTypeSecretRef,
										SecretRef: &SensitiveDataSecretRef{Name: "openai-creds", Key: "authorization"},
									},
								}},
							},
						},
					},
				},
			},
		},
	}

	resolved, err := obj.sdkOpsAPISpec(t.Context(), cl)
	require.NoError(t, err)
	assert.Equal(t, "Bearer sk-secret", resolved.Openai.Config.Auth.Headers[0].Value.GetValue())
	assert.Nil(t, obj.Spec.APISpec.Openai.Config.Auth.Headers[0].Value.Value, "resolved Secret value leaked into the object")
}

// TestSDKOpsAPISpec_ResolvesTokenVaultRedisPassword covers the Redis password of
// the token-vault cache, a shared AIGatewayRedisCloudConfiguration used by both
// AIGatewayModelProvider and AIGatewayMCPServer.
func TestSDKOpsAPISpec_ResolvesTokenVaultRedisPassword(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Secret{
		Name: "redis-cache", Namespace: "default",
		Data: map[string][]byte{"password": []byte("redis-pass")},
	}).Build()

	obj := &AIGatewayModelProvider{
		Name: "provider", Namespace: "default",
		Spec: AIGatewayModelProviderSpec{
			APISpec: AIGatewayModelProviderAPISpec{
				AIGatewayModelProviderConfig: &AIGatewayModelProviderConfig{
					Type: AIGatewayModelProviderConfigTypeOpenai,
					Openai: &AIGatewayModelProviderOpenai{
						Name: "openai-provider",
						TokenVault: AIGatewayTokenVault{
							Cache: AIGatewayTokenVaultCache{
								Redis: AIGatewayRedisCloudConfiguration{
									Password: redisPasswordRef("redis-cache", "password"),
								},
							},
						},
					},
				},
			},
		},
	}

	resolved, err := obj.sdkOpsAPISpec(t.Context(), cl)
	require.NoError(t, err)
	require.Equal(t, "redis-pass", resolved.Openai.TokenVault.Cache.Redis.Password.GetValue())
	assert.Nil(t, obj.Spec.APISpec.Openai.TokenVault.Cache.Redis.Password.Value, "resolved Secret value leaked into the object")
}

// TestSDKOpsAPISpec_ResolvesSessionAffinityRedisPasswords pins that the session
// affinity Redis password and Sentinel password are resolved from their Secrets.
// The storage sits under every balancer algorithm but consistent-hashing, in
// both union variants, and each path is resolved separately: the cases cover
// one algorithm in each variant.
func TestSDKOpsAPISpec_ResolvesSessionAffinityRedisPasswords(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Secret{
		Name: "session-affinity-redis", Namespace: "default",
		Data: map[string][]byte{
			"password":          []byte("redis-pass"),
			"sentinel-password": []byte("sentinel-pass"),
		},
	}).Build()

	sessionAffinity := func() AIGatewayModelBalancerSessionAffinity {
		return AIGatewayModelBalancerSessionAffinity{
			Enabled: "Enabled",
			Storage: &AIGatewayModelBalancerSessionAffinityStorage{
				Type: AIGatewayModelBalancerSessionAffinityStorageTypeRedis,
				Redis: &AIGatewaySessionAffinityStorageRedis{
					Host:     "redis.example.com",
					Password: redisPasswordRef("session-affinity-redis", "password"),
					Sentinel: AIGatewaySessionAffinityStorageRedisSentinel{
						Password: redisPasswordRef("session-affinity-redis", "sentinel-password"),
					},
				},
			},
		}
	}

	testCases := []struct {
		name  string
		obj   func() *AIGatewayModel
		redis func(*AIGatewayModelAPISpec) *AIGatewaySessionAffinityStorageRedis
	}{
		{
			name: "api variant, round-robin balancer",
			obj: func() *AIGatewayModel {
				return &AIGatewayModel{
					Name: "model", Namespace: "default",
					Spec: AIGatewayModelSpec{APISpec: AIGatewayModelAPISpec{
						AIGatewayModelConfig: &AIGatewayModelConfig{
							Type: AIGatewayModelConfigTypeAPI,
							API: &AIGatewayModelAPI{Config: AIGatewayModelAPIConfig{
								Balancer: &AIGatewayModelAPIConfigBalancer{
									Algorithm:  AIGatewayModelAPIConfigBalancerTypeRoundRobin,
									RoundRobin: &AIGatewayModelBalancerRoundRobinConfig{SessionAffinity: sessionAffinity()},
								},
							}},
						},
					}},
				}
			},
			redis: func(s *AIGatewayModelAPISpec) *AIGatewaySessionAffinityStorageRedis {
				return s.API.Config.Balancer.RoundRobin.SessionAffinity.Storage.Redis
			},
		},
		{
			name: "model variant, least-connections balancer",
			obj: func() *AIGatewayModel {
				return &AIGatewayModel{
					Name: "model", Namespace: "default",
					Spec: AIGatewayModelSpec{APISpec: AIGatewayModelAPISpec{
						AIGatewayModelConfig: &AIGatewayModelConfig{
							Type: AIGatewayModelConfigTypeModel,
							Model: &AIGatewayModelModel{Config: AIGatewayModelModelConfig{
								Balancer: &AIGatewayModelModelConfigBalancer{
									Algorithm:        AIGatewayModelModelConfigBalancerTypeLeastConnections,
									LeastConnections: &AIGatewayModelBalancerLeastConnectionsConfig{SessionAffinity: sessionAffinity()},
								},
							}},
						},
					}},
				}
			},
			redis: func(s *AIGatewayModelAPISpec) *AIGatewaySessionAffinityStorageRedis {
				return s.Model.Config.Balancer.LeastConnections.SessionAffinity.Storage.Redis
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			obj := tc.obj()
			resolved, err := obj.sdkOpsAPISpec(t.Context(), cl)
			require.NoError(t, err)

			redis := tc.redis(resolved)
			require.Equal(t, "redis-pass", redis.Password.GetValue())
			require.Equal(t, "sentinel-pass", redis.Sentinel.Password.GetValue())

			orig := tc.redis(&obj.Spec.APISpec)
			assert.Nil(t, orig.Password.Value, "resolved Secret value leaked into the object")
			assert.Nil(t, orig.Sentinel.Password.Value, "resolved Secret value leaked into the object")
		})
	}
}

// TestSDKOpsAPISpec_ResolvesRedisCloudAuthenticationSecrets pins that the Redis
// cloud-authentication secrets (AWS secretAccessKey, Azure clientSecret, GCP
// serviceAccountJSON) are resolved from their Secrets. The auth types are shared
// by every Redis config, so the cases cover one owner of each config: session
// affinity and vectordb (AIGatewayModel), and AIGatewayRedisCloudConfiguration
// in the token-vault cache (AIGatewayModelProvider) and the MCP session store
// (AIGatewayMCPServer).
func TestSDKOpsAPISpec_ResolvesRedisCloudAuthenticationSecrets(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&corev1.Secret{
		Name: "redis-cloud-auth", Namespace: "default",
		Data: map[string][]byte{
			"aws-secret-access-key":    []byte("aws-secret"),
			"azure-client-secret":      []byte("azure-secret"),
			"gcp-service-account-json": []byte(`{"type":"service_account"}`),
		},
	}).Build()

	t.Run("AIGatewayModel session affinity, aws", func(t *testing.T) {
		obj := &AIGatewayModel{
			Name: "model", Namespace: "default",
			Spec: AIGatewayModelSpec{APISpec: AIGatewayModelAPISpec{
				AIGatewayModelConfig: &AIGatewayModelConfig{
					Type: AIGatewayModelConfigTypeAPI,
					API: &AIGatewayModelAPI{Config: AIGatewayModelAPIConfig{
						Balancer: &AIGatewayModelAPIConfigBalancer{
							Algorithm: AIGatewayModelAPIConfigBalancerTypePriority,
							Priority: &AIGatewayModelBalancerPriorityConfig{
								SessionAffinity: AIGatewayModelBalancerSessionAffinity{
									Storage: &AIGatewayModelBalancerSessionAffinityStorage{
										Type: AIGatewayModelBalancerSessionAffinityStorageTypeRedis,
										Redis: &AIGatewaySessionAffinityStorageRedis{
											CloudAuthentication: &AIGatewaySessionAffinityStorageRedisCloudAuthentication{
												Type: AIGatewaySessionAffinityStorageRedisCloudAuthenticationTypeAWS,
												AWS: &AIGatewayRedisAWSAuthentication{
													AccessKeyID:     "AKIAEXAMPLE",
													SecretAccessKey: redisPasswordRef("redis-cloud-auth", "aws-secret-access-key"),
												},
											},
										},
									},
								},
							},
						},
					}},
				},
			}},
		}

		resolved, err := obj.sdkOpsAPISpec(t.Context(), cl)
		require.NoError(t, err)
		got := resolved.API.Config.Balancer.Priority.SessionAffinity.Storage.Redis.CloudAuthentication.AWS
		require.Equal(t, "aws-secret", got.SecretAccessKey.GetValue())
		require.Equal(t, "AKIAEXAMPLE", got.AccessKeyID)
		assert.Nil(t, obj.Spec.APISpec.API.Config.Balancer.Priority.SessionAffinity.Storage.Redis.CloudAuthentication.AWS.SecretAccessKey.Value,
			"resolved Secret value leaked into the object")
	})

	t.Run("AIGatewayModel vectordb redis, azure", func(t *testing.T) {
		obj := &AIGatewayModel{
			Name: "model", Namespace: "default",
			Spec: AIGatewayModelSpec{APISpec: AIGatewayModelAPISpec{
				AIGatewayModelConfig: &AIGatewayModelConfig{
					Type: AIGatewayModelConfigTypeModel,
					Model: &AIGatewayModelModel{Config: AIGatewayModelModelConfig{
						Balancer: &AIGatewayModelModelConfigBalancer{
							Algorithm: AIGatewayModelModelConfigBalancerTypeSemantic,
							Semantic: &AIGatewayModelBalancerSemanticConfig{
								Vectordb: &AIGatewayModelBalancerSemanticConfigVectordb{
									Type: AIGatewayModelBalancerSemanticConfigVectordbTypeRedis,
									Redis: &AIGatewayModelVectorDBConfigRedis{
										CloudAuthentication: &AIGatewayModelVectorDBConfigRedisCloudAuthentication{
											Type: AIGatewayModelVectorDBConfigRedisCloudAuthenticationTypeAzure,
											Azure: &AIGatewayRedisAzureAuthentication{
												ClientID:     "client-id",
												ClientSecret: redisPasswordRef("redis-cloud-auth", "azure-client-secret"),
											},
										},
									},
								},
							},
						},
					}},
				},
			}},
		}

		resolved, err := obj.sdkOpsAPISpec(t.Context(), cl)
		require.NoError(t, err)
		got := resolved.Model.Config.Balancer.Semantic.Vectordb.Redis.CloudAuthentication.Azure
		require.Equal(t, "azure-secret", got.ClientSecret.GetValue())
		assert.Nil(t, obj.Spec.APISpec.Model.Config.Balancer.Semantic.Vectordb.Redis.CloudAuthentication.Azure.ClientSecret.Value,
			"resolved Secret value leaked into the object")
	})

	t.Run("AIGatewayModelProvider token-vault cache, gcp", func(t *testing.T) {
		obj := &AIGatewayModelProvider{
			Name: "provider", Namespace: "default",
			Spec: AIGatewayModelProviderSpec{APISpec: AIGatewayModelProviderAPISpec{
				AIGatewayModelProviderConfig: &AIGatewayModelProviderConfig{
					Type: AIGatewayModelProviderConfigTypeOpenai,
					Openai: &AIGatewayModelProviderOpenai{
						Name: "openai-provider",
						TokenVault: AIGatewayTokenVault{Cache: AIGatewayTokenVaultCache{Redis: AIGatewayRedisCloudConfiguration{
							CloudAuthentication: &AIGatewayRedisCloudConfigurationCloudAuthentication{
								Type: AIGatewayRedisCloudConfigurationCloudAuthenticationTypeGCP,
								GCP: &AIGatewayRedisGCPAuthentication{
									ServiceAccountJSON: redisPasswordRef("redis-cloud-auth", "gcp-service-account-json"),
								},
							},
						}}},
					},
				},
			}},
		}

		resolved, err := obj.sdkOpsAPISpec(t.Context(), cl)
		require.NoError(t, err)
		require.JSONEq(t, `{"type":"service_account"}`,
			resolved.Openai.TokenVault.Cache.Redis.CloudAuthentication.GCP.ServiceAccountJSON.GetValue())
		assert.Nil(t, obj.Spec.APISpec.Openai.TokenVault.Cache.Redis.CloudAuthentication.GCP.ServiceAccountJSON.Value,
			"resolved Secret value leaked into the object")
	})

	t.Run("AIGatewayMCPServer session redis, aws", func(t *testing.T) {
		obj := &AIGatewayMCPServer{
			Name: "mcp", Namespace: "default",
			Spec: AIGatewayMCPServerSpec{APISpec: AIGatewayMCPServerAPISpec{
				AIGatewayMCPServerConfig: &AIGatewayMCPServerConfig{
					Type: AIGatewayMCPServerConfigTypePassthroughListener,
					PassthroughListener: &AIGatewayMCPServerPassthroughListener{
						Name: "mcp",
						Config: AIGatewayMCPServerWithUpstreamConfig{
							URL: "https://mcp.example.com",
							Server: AIGatewayMCPServerWithUpstreamConfigServer{
								Session: AIGatewayMCPServerWithUpstreamConfigServerSession{
									Redis: AIGatewayRedisCloudConfiguration{
										CloudAuthentication: &AIGatewayRedisCloudConfigurationCloudAuthentication{
											Type: AIGatewayRedisCloudConfigurationCloudAuthenticationTypeAWS,
											AWS: &AIGatewayRedisAWSAuthentication{
												SecretAccessKey: redisPasswordRef("redis-cloud-auth", "aws-secret-access-key"),
											},
										},
									},
								},
							},
						},
					},
				},
			}},
		}

		resolved, err := obj.sdkOpsAPISpec(t.Context(), cl)
		require.NoError(t, err)
		require.Equal(t, "aws-secret",
			resolved.PassthroughListener.Config.Server.Session.Redis.CloudAuthentication.AWS.SecretAccessKey.GetValue())
		assert.Nil(t, obj.Spec.APISpec.PassthroughListener.Config.Server.Session.Redis.CloudAuthentication.AWS.SecretAccessKey.Value,
			"resolved Secret value leaked into the object")
	})
}

// TestAIGatewayModel_BareStringCloudAuthenticationSecretKeepsPayload pins the
// upgrade path for the Redis cloud-authentication secrets, which releases up to
// v2.4.0 stored as plain strings: a stored bare string decodes as an inline
// value and produces the same Konnect (and on-prem) payload as the object shape,
// so upgrading does not change what is sent.
func TestAIGatewayModel_BareStringCloudAuthenticationSecretKeepsPayload(t *testing.T) {
	const specFmt = `{"type":"model","model":{"name":"m","config":{"balancer":{"algorithm":"semantic","semantic":{` +
		`"vectordb":{"type":"redis","redis":{"host":"redis.example.com","cloudAuthentication":{"type":"aws","aws":{` +
		`"accessKeyID":"AKIAEXAMPLE","secretAccessKey":%s}}}}}}}}}`

	decode := func(t *testing.T, secretJSON string) *AIGatewayModelAPISpec {
		t.Helper()
		var spec AIGatewayModelAPISpec
		require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(specFmt, secretJSON)), &spec))
		return &spec
	}

	legacy := decode(t, `"old-secret"`)
	current := decode(t, `{"type":"inline","value":"old-secret"}`)

	got := legacy.Model.Config.Balancer.Semantic.Vectordb.Redis.CloudAuthentication.AWS.SecretAccessKey
	require.Equal(t, SensitiveDataSourceTypeInline, got.Type)
	require.Equal(t, "old-secret", got.GetValue())

	legacyPayload, err := legacy.marshalSDKOpsPayload()
	require.NoError(t, err)
	currentPayload, err := current.marshalSDKOpsPayload()
	require.NoError(t, err)
	require.Equal(t, currentPayload, legacyPayload)

	data, err := json.Marshal(legacyPayload)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"old-secret"`)
	assert.NotContains(t, string(data), `"inline"`, "the SensitiveDataSource wrapper leaked into the payload")
}
