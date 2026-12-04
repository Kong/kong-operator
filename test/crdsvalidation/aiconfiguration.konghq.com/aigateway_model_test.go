package crdsvalidation_test

import (
	"fmt"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/crdsvalidation/common"
	"github.com/kong/kong-operator/v2/test/envtest"
)

func validAIGatewayModel(ns string) *aiconfigurationv1alpha1.AIGatewayModel {
	return &aiconfigurationv1alpha1.AIGatewayModel{
		Kind:       "AIGatewayModel",
		APIVersion: aiconfigurationv1alpha1.GroupVersion.String(),
		ObjectMeta: common.CommonObjectMeta(ns),
		Spec: aiconfigurationv1alpha1.AIGatewayModelSpec{
			AIGatewayRef: aiconfigurationv1alpha1.AIGatewayRef{
				NamespacedRef: &commonv1alpha1.NamespacedRef{
					Name: "aigateway-1",
				},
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
							Route: aiconfigurationv1alpha1.AIGatewayModelRouteConfig{
								Paths: []string{"/v1/chat/completions"},
							},
						},
						Targets: []aiconfigurationv1alpha1.AIGatewayTarget{
							{
								Name:     "target1",
								Provider: aiconfigurationv1alpha1.AIGatewayModelProviderRef{Name: "modelprovider-1"},
								Config: &aiconfigurationv1alpha1.AIGatewayTargetConfig{
									Type:   aiconfigurationv1alpha1.AIGatewayTargetConfigTypeOpenai,
									Openai: &aiconfigurationv1alpha1.AIGatewayTargetOpenaiConfig{},
								},
							},
						},
					},
				},
			},
		},
	}
}

func TestAIGatewayModel(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := scheme.Get()
	cfg, ns := envtest.Setup(t, ctx, scheme)

	t.Run("AI Gateway ref", func(t *testing.T) {
		common.NewCRDValidationTestCasesGroupParentRefChange(t, cfg, validAIGatewayModel(ns.Name))
	})

	t.Run("apiSpec.config.route.model.pathParam validation", func(t *testing.T) {
		// The path_param value is the plain name of the regex capture group
		// defined in the route path (Konnect used to require a "~" prefix,
		// dropped in the Konnect API revert shipped in sdk-konnect-go v0.73.1).
		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayModel]{
			{
				Name: "pathParam with plain capture group name is valid",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayModel {
					obj := validAIGatewayModel(ns.Name)
					obj.Spec.APISpec.AIGatewayModelConfig.Model.Config.Route.Model = aiconfigurationv1alpha1.AIGatewayModelSelectorConfig{
						PathParam: "model_name",
						Values:    []string{"my-alias"},
					}
					return obj
				}(),
				Assert: func(t *testing.T, obj *aiconfigurationv1alpha1.AIGatewayModel) {
					if obj.Spec.APISpec.AIGatewayModelConfig.Model.Config.Route.Model.PathParam != "model_name" {
						t.Errorf("expected pathParam model_name, got %q", obj.Spec.APISpec.AIGatewayModelConfig.Model.Config.Route.Model.PathParam)
					}
				},
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("apiSpec.config.balancer.semantic validation", func(t *testing.T) {
		// The semantic balancer's vector database is a `type`-discriminated
		// union whose selected member's settings are nested under it, and the
		// embeddings model is flat. ai-deck-converter's document format differs
		// on both counts (see lowerSemanticBalancer), so this pins the CRD side
		// of the mapping that must survive every CRD regeneration.
		semanticBalancer := func() *aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfig {
			return &aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfig{
				Slots: 10000,
				Embeddings: aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigEmbeddings{
					AllowAuthOverride: "Enabled",
					Name:              "text-embedding-3-small",
					Provider:          "modelprovider-1",
					Config: &aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigEmbeddingsConfig{
						Type: aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigEmbeddingsConfigTypeOpenai,
					},
				},
				Vectordb: &aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigVectordb{
					Type: aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigVectordbTypePgVector,
					PgVector: &aiconfigurationv1alpha1.AIGatewayModelVectorDBConfigPgVector{
						Database:       "kong-pgvector",
						Dimensions:     1536,
						DistanceMetric: "cosine",
						Host:           "pgvector.example.com",
						Password: aiconfigurationv1alpha1.SensitiveDataSource{
							Type:  aiconfigurationv1alpha1.SensitiveDataSourceTypeInline,
							Value: new("pgvector-password"),
						},
						Port:      5432,
						Threshold: 0.7,
						SSL:       aiconfigurationv1alpha1.AIGatewayModelVectorDBConfigPgVectorSSL{Enabled: "Enabled"},
					},
				},
			}
		}

		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayModel]{
			{
				Name: "pgvector vectordb and embeddings are valid",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayModel {
					obj := validAIGatewayModel(ns.Name)
					obj.Spec.APISpec.AIGatewayModelConfig.Model.Config.Balancer = &aiconfigurationv1alpha1.AIGatewayModelModelConfigBalancer{
						Algorithm: aiconfigurationv1alpha1.AIGatewayModelModelConfigBalancerTypeSemantic,
						Semantic:  semanticBalancer(),
					}
					return obj
				}(),
				Assert: func(t *testing.T, obj *aiconfigurationv1alpha1.AIGatewayModel) {
					semantic := obj.Spec.APISpec.AIGatewayModelConfig.Model.Config.Balancer.Semantic
					if semantic == nil || semantic.Vectordb == nil || semantic.Vectordb.PgVector == nil {
						t.Fatal("the vectordb block did not survive the round trip to the API server")
					}
					if semantic.Vectordb.PgVector.Dimensions != 1536 {
						t.Errorf("expected dimensions 1536, got %d", semantic.Vectordb.PgVector.Dimensions)
					}
					if semantic.Embeddings.Name != "text-embedding-3-small" {
						t.Errorf("expected the flat embeddings name, got %q", semantic.Embeddings.Name)
					}
				},
			},
			{
				Name: "semantic balancer without embeddings is invalid",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayModel {
					obj := validAIGatewayModel(ns.Name)
					semantic := semanticBalancer()
					semantic.Embeddings = aiconfigurationv1alpha1.AIGatewayModelBalancerSemanticConfigEmbeddings{}
					obj.Spec.APISpec.AIGatewayModelConfig.Model.Config.Balancer = &aiconfigurationv1alpha1.AIGatewayModelModelConfigBalancer{
						Algorithm: aiconfigurationv1alpha1.AIGatewayModelModelConfigBalancerTypeSemantic,
						Semantic:  semantic,
					}
					return obj
				}(),
				ExpectedErrorMessage: new("spec.apiSpec.model.config.balancer.semantic.embeddings: Required value"),
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("apiSpec.model.formats validation", func(t *testing.T) {
		withFormats := func(types ...string) *aiconfigurationv1alpha1.AIGatewayModel {
			obj := validAIGatewayModel(ns.Name)
			obj.Spec.APISpec.Model.Formats = lo.Map(types, func(typ string, _ int) aiconfigurationv1alpha1.AIGatewayModelFormat {
				return aiconfigurationv1alpha1.AIGatewayModelFormat{Type: typ}
			})
			return obj
		}
		assertFormats := func(want ...string) func(*testing.T, *aiconfigurationv1alpha1.AIGatewayModel) {
			return func(t *testing.T, obj *aiconfigurationv1alpha1.AIGatewayModel) {
				got := lo.Map(obj.Spec.APISpec.Model.Formats, func(f aiconfigurationv1alpha1.AIGatewayModelFormat, _ int) string {
					return f.Type
				})
				assert.Equal(t, want, got)
			}
		}

		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayModel]{
			{
				Name:       "bedrock format is valid",
				TestObject: withFormats("bedrock"),
				Assert:     assertFormats("bedrock"),
			},
			{
				Name:       "bedrock together with other formats is valid",
				TestObject: withFormats("bedrock", "openai"),
				Assert:     assertFormats("bedrock", "openai"),
			},
			{
				Name:       "every documented format is valid",
				TestObject: withFormats("*", "anthropic", "bedrock", "cohere", "gemini", "huggingface", "openai", "passthrough", "typesafe"),
				Assert: assertFormats(
					"*", "anthropic", "bedrock", "cohere", "gemini", "huggingface", "openai", "passthrough", "typesafe",
				),
			},
			{
				Name:                 "unknown format is invalid",
				TestObject:           withFormats("not-a-format"),
				ExpectedErrorMessage: new("spec.apiSpec.model.formats[0].type: Unsupported value: \"not-a-format\""),
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("target config bounds validation", func(t *testing.T) {
		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayModel]{
			{
				Name: "target config values at bounds are valid",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayModel {
					obj := validAIGatewayModel(ns.Name)
					cfg := obj.Spec.APISpec.AIGatewayModelConfig.Model.Targets[0].Config.Openai
					cfg.Temperature = 5
					cfg.TopK = 500
					cfg.TopP = 1
					cfg.InputCost = 0
					return obj
				}(),
			},
			{
				Name: "target config topK above 500 is invalid",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayModel {
					obj := validAIGatewayModel(ns.Name)
					obj.Spec.APISpec.AIGatewayModelConfig.Model.Targets[0].Config.Openai.TopK = 501
					return obj
				}(),
				ExpectedErrorMessage: new("spec.apiSpec.model.targets[0].config.openai.topK in body should be less than or equal to 500"),
			},
			{
				Name: "target config temperature above 5 is invalid",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayModel {
					obj := validAIGatewayModel(ns.Name)
					obj.Spec.APISpec.AIGatewayModelConfig.Model.Targets[0].Config.Openai.Temperature = 5.1
					return obj
				}(),
				ExpectedErrorMessage: new("spec.apiSpec.model.targets[0].config.openai.temperature in body should be less than or equal to 5"),
			},
			{
				Name: "target config topP above 1 is invalid",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayModel {
					obj := validAIGatewayModel(ns.Name)
					obj.Spec.APISpec.AIGatewayModelConfig.Model.Targets[0].Config.Openai.TopP = 1.1
					return obj
				}(),
				ExpectedErrorMessage: new("spec.apiSpec.model.targets[0].config.openai.topP in body should be less than or equal to 1"),
			},
			{
				Name: "target config negative cost is invalid",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayModel {
					obj := validAIGatewayModel(ns.Name)
					obj.Spec.APISpec.AIGatewayModelConfig.Model.Targets[0].Config.Openai.InputCost = -1
					return obj
				}(),
				ExpectedErrorMessage: new("spec.apiSpec.model.targets[0].config.openai.inputCost in body should be greater than or equal to 0"),
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("target config upstreamURL and upstreamBaseURL are mutually exclusive", func(t *testing.T) {
		withOpenaiUpstream := func(upstreamURL, upstreamBaseURL string) *aiconfigurationv1alpha1.AIGatewayModel {
			obj := validAIGatewayModel(ns.Name)
			cfg := obj.Spec.APISpec.Model.Targets[0].Config.Openai
			cfg.UpstreamURL = upstreamURL
			cfg.UpstreamBaseURL = upstreamBaseURL
			return obj
		}
		withTargetConfig := func(targetConfig *aiconfigurationv1alpha1.AIGatewayTargetConfig) *aiconfigurationv1alpha1.AIGatewayModel {
			obj := validAIGatewayModel(ns.Name)
			obj.Spec.APISpec.AIGatewayModelConfig.Model.Targets[0].Config = targetConfig
			return obj
		}

		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayModel]{
			{
				Name:       "only upstreamURL is valid",
				TestObject: withOpenaiUpstream("https://llm.example.com/v1/chat/completions", ""),
			},
			{
				Name:       "only upstreamBaseURL is valid",
				TestObject: withOpenaiUpstream("", "https://llm.example.com"),
			},
			{
				Name:                 "both upstreamURL and upstreamBaseURL is invalid",
				TestObject:           withOpenaiUpstream("https://llm.example.com/v1/chat/completions", "https://llm.example.com"),
				ExpectedErrorMessage: new("at most one of the fields in [upstreamURL upstreamBaseURL] may be set"),
			},
			{
				Name: "both upstreamURL and upstreamBaseURL is invalid for anthropic",
				TestObject: withTargetConfig(&aiconfigurationv1alpha1.AIGatewayTargetConfig{
					Type: aiconfigurationv1alpha1.AIGatewayTargetConfigTypeAnthropic,
					Anthropic: &aiconfigurationv1alpha1.AIGatewayTargetAnthropicConfig{
						UpstreamURL:     "https://llm.example.com/v1/messages",
						UpstreamBaseURL: "https://llm.example.com",
					},
				}),
				ExpectedErrorMessage: new("at most one of the fields in [upstreamURL upstreamBaseURL] may be set"),
			},
			{
				// Previously vllm allowed both upstreamURL and upstreamBaseURL to be set, but now it is invalid.
				Name: "both upstreamURL and upstreamBaseURL is invalid for vllm",
				TestObject: withTargetConfig(&aiconfigurationv1alpha1.AIGatewayTargetConfig{
					Type: aiconfigurationv1alpha1.AIGatewayTargetConfigTypeVllm,
					Vllm: &aiconfigurationv1alpha1.AIGatewayTargetVllmConfig{
						UpstreamURL:     "https://llm.example.com/v1/chat/completions",
						UpstreamBaseURL: "https://llm.example.com",
					},
				}),
				ExpectedErrorMessage: new("at most one of the fields in [upstreamURL upstreamBaseURL] may be set"),
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("targets maxItems validation", func(t *testing.T) {
		// targets is capped to keep the CEL cost of the per-target rules
		// within the Kubernetes per-CRD budget.
		withTargets := func(n int) *aiconfigurationv1alpha1.AIGatewayModel {
			obj := validAIGatewayModel(ns.Name)
			model := obj.Spec.APISpec.Model
			target := model.Targets[0]
			model.Targets = make([]aiconfigurationv1alpha1.AIGatewayTarget, n)
			for i := range model.Targets {
				model.Targets[i] = *target.DeepCopy()
				model.Targets[i].Name = fmt.Sprintf("target%d", i)
			}
			return obj
		}

		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayModel]{
			{
				Name:       "64 targets is valid",
				TestObject: withTargets(64),
			},
			{
				Name:                 "65 targets is invalid",
				TestObject:           withTargets(65),
				ExpectedErrorMessage: new("spec.apiSpec.model.targets: Too many: 65: must have at most 64 items"),
				Assert: func(t *testing.T, obj *aiconfigurationv1alpha1.AIGatewayModel) {
					ref := obj.Spec.APISpec.Model.Datastores[0]
					assert.Equal(t, "AIGatewayDatastore", ref.Kind)
					assert.Empty(t, ref.Purpose)
				},
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("datastore references", func(t *testing.T) {
		withDatastores := func(refs ...aiconfigurationv1alpha1.AIGatewayModelDatastoreNamespacedRef) *aiconfigurationv1alpha1.AIGatewayModel {
			obj := validAIGatewayModel(ns.Name)
			obj.Spec.APISpec.Model.Datastores = refs
			return obj
		}

		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayModel]{
			{
				Name: "every documented purpose is valid",
				TestObject: withDatastores(
					aiconfigurationv1alpha1.AIGatewayModelDatastoreNamespacedRef{Name: "vector-store", Purpose: "semantic-balancer"},
					aiconfigurationv1alpha1.AIGatewayModelDatastoreNamespacedRef{Name: "redis", Purpose: "session-affinity"},
				),
				Assert: func(t *testing.T, obj *aiconfigurationv1alpha1.AIGatewayModel) {
					refs := obj.Spec.APISpec.Model.Datastores
					assert.Equal(t, "semantic-balancer", refs[0].Purpose)
					assert.Equal(t, "session-affinity", refs[1].Purpose)
				},
			},
			{
				Name:                 "an unknown purpose is invalid",
				TestObject:           withDatastores(aiconfigurationv1alpha1.AIGatewayModelDatastoreNamespacedRef{Name: "redis", Purpose: "not-a-purpose"}),
				ExpectedErrorMessage: new(`spec.apiSpec.model.datastores[0].purpose: Unsupported value: "not-a-purpose"`),
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("datastore references", func(t *testing.T) {
		withDatastores := func(refs ...aiconfigurationv1alpha1.AIGatewayModelDatastoreNamespacedRef) *aiconfigurationv1alpha1.AIGatewayModel {
			obj := validAIGatewayModel(ns.Name)
			obj.Spec.APISpec.Model.Datastores = refs
			return obj
		}

		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayModel]{
			{
				Name: "every documented purpose is valid",
				TestObject: withDatastores(
					aiconfigurationv1alpha1.AIGatewayModelDatastoreNamespacedRef{Name: "vector-store", Purpose: "semantic-balancer"},
					aiconfigurationv1alpha1.AIGatewayModelDatastoreNamespacedRef{Name: "redis", Purpose: "session-affinity"},
				),
				Assert: func(t *testing.T, obj *aiconfigurationv1alpha1.AIGatewayModel) {
					refs := obj.Spec.APISpec.Model.Datastores
					assert.Equal(t, "semantic-balancer", refs[0].Purpose)
					assert.Equal(t, "session-affinity", refs[1].Purpose)
				},
			},
			{
				Name:                 "an unknown purpose is invalid",
				TestObject:           withDatastores(aiconfigurationv1alpha1.AIGatewayModelDatastoreNamespacedRef{Name: "redis", Purpose: "not-a-purpose"}),
				ExpectedErrorMessage: new(`spec.apiSpec.model.datastores[0].purpose: Unsupported value: "not-a-purpose"`),
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("apiSpec.config.balancer sessionAffinity redis storage", func(t *testing.T) {
		withRedisStorage := func(redis aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedis) *aiconfigurationv1alpha1.AIGatewayModel {
			obj := validAIGatewayModel(ns.Name)
			obj.Spec.APISpec.Model.Config.Balancer = &aiconfigurationv1alpha1.AIGatewayModelModelConfigBalancer{
				Algorithm: aiconfigurationv1alpha1.AIGatewayModelModelConfigBalancerTypeRoundRobin,
				RoundRobin: &aiconfigurationv1alpha1.AIGatewayModelBalancerRoundRobinConfig{
					SessionAffinity: aiconfigurationv1alpha1.AIGatewayModelBalancerSessionAffinity{
						Storage: &aiconfigurationv1alpha1.AIGatewayModelBalancerSessionAffinityStorage{
							Type:  aiconfigurationv1alpha1.AIGatewayModelBalancerSessionAffinityStorageTypeRedis,
							Redis: &redis,
						},
					},
				},
			}
			return obj
		}
		redisOf := func(obj *aiconfigurationv1alpha1.AIGatewayModel) *aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedis {
			return obj.Spec.APISpec.Model.Config.Balancer.RoundRobin.SessionAffinity.Storage.Redis
		}

		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayModel]{
			{
				Name: "inline passwords are valid",
				TestObject: withRedisStorage(aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedis{
					Host: "redis.example.com",
					Password: aiconfigurationv1alpha1.SensitiveDataSource{
						Type:  aiconfigurationv1alpha1.SensitiveDataSourceTypeInline,
						Value: new("redis-password"),
					},
					Sentinel: aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedisSentinel{
						Password: aiconfigurationv1alpha1.SensitiveDataSource{
							Type:  aiconfigurationv1alpha1.SensitiveDataSourceTypeInline,
							Value: new("sentinel-password"),
						},
					},
				}),
				Assert: func(t *testing.T, obj *aiconfigurationv1alpha1.AIGatewayModel) {
					redis := redisOf(obj)
					assert.Equal(t, "redis-password", redis.Password.GetValue())
					assert.Equal(t, "sentinel-password", redis.Sentinel.Password.GetValue())
				},
			},
			{
				Name: "secretRef passwords are valid",
				TestObject: withRedisStorage(aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedis{
					Host: "redis.example.com",
					Password: aiconfigurationv1alpha1.SensitiveDataSource{
						Type:      aiconfigurationv1alpha1.SensitiveDataSourceTypeSecretRef,
						SecretRef: &aiconfigurationv1alpha1.SensitiveDataSecretRef{Name: "redis-credentials", Key: "password"},
					},
					Sentinel: aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedisSentinel{
						Password: aiconfigurationv1alpha1.SensitiveDataSource{
							Type:      aiconfigurationv1alpha1.SensitiveDataSourceTypeSecretRef,
							SecretRef: &aiconfigurationv1alpha1.SensitiveDataSecretRef{Name: "redis-credentials", Key: "sentinel-password"},
						},
					},
				}),
				Assert: func(t *testing.T, obj *aiconfigurationv1alpha1.AIGatewayModel) {
					redis := redisOf(obj)
					assert.Equal(t, "password", redis.Password.SecretRef.Key)
					assert.Equal(t, "sentinel-password", redis.Sentinel.Password.SecretRef.Key)
				},
			},
			{
				Name: "secretRef password without secretRef is invalid",
				TestObject: withRedisStorage(aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedis{
					Host: "redis.example.com",
					Password: aiconfigurationv1alpha1.SensitiveDataSource{
						Type: aiconfigurationv1alpha1.SensitiveDataSourceTypeSecretRef,
					},
				}),
				ExpectedErrorMessage: new("value required when type=inline; secretRef required when type=secretRef"),
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("apiSpec.config.balancer sessionAffinity redis storage", func(t *testing.T) {
		withRedisStorage := func(redis aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedis) *aiconfigurationv1alpha1.AIGatewayModel {
			obj := validAIGatewayModel(ns.Name)
			obj.Spec.APISpec.Model.Config.Balancer = &aiconfigurationv1alpha1.AIGatewayModelModelConfigBalancer{
				Algorithm: aiconfigurationv1alpha1.AIGatewayModelModelConfigBalancerTypeRoundRobin,
				RoundRobin: &aiconfigurationv1alpha1.AIGatewayModelBalancerRoundRobinConfig{
					SessionAffinity: aiconfigurationv1alpha1.AIGatewayModelBalancerSessionAffinity{
						Storage: &aiconfigurationv1alpha1.AIGatewayModelBalancerSessionAffinityStorage{
							Type:  aiconfigurationv1alpha1.AIGatewayModelBalancerSessionAffinityStorageTypeRedis,
							Redis: &redis,
						},
					},
				},
			}
			return obj
		}
		redisOf := func(obj *aiconfigurationv1alpha1.AIGatewayModel) *aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedis {
			return obj.Spec.APISpec.Model.Config.Balancer.RoundRobin.SessionAffinity.Storage.Redis
		}

		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayModel]{
			{
				Name: "inline passwords are valid",
				TestObject: withRedisStorage(aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedis{
					Host: "redis.example.com",
					Password: aiconfigurationv1alpha1.SensitiveDataSource{
						Type:  aiconfigurationv1alpha1.SensitiveDataSourceTypeInline,
						Value: new("redis-password"),
					},
					Sentinel: aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedisSentinel{
						Password: aiconfigurationv1alpha1.SensitiveDataSource{
							Type:  aiconfigurationv1alpha1.SensitiveDataSourceTypeInline,
							Value: new("sentinel-password"),
						},
					},
				}),
				Assert: func(t *testing.T, obj *aiconfigurationv1alpha1.AIGatewayModel) {
					redis := redisOf(obj)
					assert.Equal(t, "redis-password", redis.Password.GetValue())
					assert.Equal(t, "sentinel-password", redis.Sentinel.Password.GetValue())
				},
			},
			{
				Name: "secretRef passwords are valid",
				TestObject: withRedisStorage(aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedis{
					Host: "redis.example.com",
					Password: aiconfigurationv1alpha1.SensitiveDataSource{
						Type:      aiconfigurationv1alpha1.SensitiveDataSourceTypeSecretRef,
						SecretRef: &aiconfigurationv1alpha1.SensitiveDataSecretRef{Name: "redis-credentials", Key: "password"},
					},
					Sentinel: aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedisSentinel{
						Password: aiconfigurationv1alpha1.SensitiveDataSource{
							Type:      aiconfigurationv1alpha1.SensitiveDataSourceTypeSecretRef,
							SecretRef: &aiconfigurationv1alpha1.SensitiveDataSecretRef{Name: "redis-credentials", Key: "sentinel-password"},
						},
					},
				}),
				Assert: func(t *testing.T, obj *aiconfigurationv1alpha1.AIGatewayModel) {
					redis := redisOf(obj)
					assert.Equal(t, "password", redis.Password.SecretRef.Key)
					assert.Equal(t, "sentinel-password", redis.Sentinel.Password.SecretRef.Key)
				},
			},
			{
				Name: "secretRef password without secretRef is invalid",
				TestObject: withRedisStorage(aiconfigurationv1alpha1.AIGatewaySessionAffinityStorageRedis{
					Host: "redis.example.com",
					Password: aiconfigurationv1alpha1.SensitiveDataSource{
						Type: aiconfigurationv1alpha1.SensitiveDataSourceTypeSecretRef,
					},
				}),
				ExpectedErrorMessage: new("value required when type=inline; secretRef required when type=secretRef"),
			},
		}.RunWithConfig(t, cfg, scheme)
	})
}
