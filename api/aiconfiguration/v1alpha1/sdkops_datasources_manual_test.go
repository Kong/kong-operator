package v1alpha1

import (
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
