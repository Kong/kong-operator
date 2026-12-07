package v1alpha1

import (
	"bytes"
	"testing"

	"github.com/Kong/ai-deck-converter/aigw"
	"github.com/stretchr/testify/require"
	yaml "gopkg.in/yaml.v3"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// aigwFixtureReferences are the referenced entities shared by both test cases below, shaped
// after config/samples/konnect_aigatewaymodel.yaml. Deliberately no SetKonnectID call anywhere:
// that is the assertion that ToAIGWModel's ref resolution does not require Konnect programming,
// unlike the generated resolve* helpers (contrast aigatewaymodel_manual_test.go:66, which has
// to set one).
func aigwFixtureReferences() []client.Object {
	return []client.Object{
		&AIGatewayModelProvider{
			Name: "ai-gw-provider-openai", Namespace: "default",
			Spec: AIGatewayModelProviderSpec{
				APISpec: AIGatewayModelProviderAPISpec{
					AIGatewayModelProviderConfig: &AIGatewayModelProviderConfig{
						Type: AIGatewayModelProviderConfigTypeOpenai,
						Openai: &AIGatewayModelProviderOpenai{
							Name:        "openai-provider",
							DisplayName: "OpenAI",
						},
					},
				},
			},
		},
		&AIGatewayAuthStrategy{
			Name: "ai-gw-model-auth-strategy", Namespace: "default",
			Spec: AIGatewayAuthStrategySpec{
				APISpec: AIGatewayAuthStrategyAPISpec{
					AIGatewayAuthStrategyConfig: &AIGatewayAuthStrategyConfig{
						Type: AIGatewayAuthStrategyConfigTypeKeyAuth,
						KeyAuth: &AIGatewayAuthStrategyKeyAuth{
							Name:        "model-key-auth-provider",
							DisplayName: "Model Key Auth",
						},
					},
				},
			},
		},
		&AIGatewayConsumerGroup{
			Name: "ai-gw-model-consumer-group", Namespace: "default",
			Spec: AIGatewayConsumerGroupSpec{
				AIGatewayRef: onPremGatewayRef("gw"),
				APISpec: AIGatewayConsumerGroupAPISpec{
					Name:        "model-dev-users",
					DisplayName: "Dev Users Group",
				},
			},
		},
		&AIGatewayPolicy{
			Name: "ai-gw-policy-prompt-decorator", Namespace: "default",
			Spec: AIGatewayPolicySpec{
				APISpec: AIGatewayPolicyAPISpec{
					Name:        "aigw-policy-prompt-decorator",
					DisplayName: "AIGateway Policy Prompt Decorator",
				},
			},
		},
	}
}

// TestAIGatewayModel_ToAIGWModel covers both union variants (type: api, type: model), each with
// the full reference set (policy, target provider, auth strategy, ACL), resolved without any of
// the referenced objects carrying a Konnect ID.
func TestAIGatewayModel_ToAIGWModel(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))

	// aigw/doc.go doesn't alias ModelAccess or ModelPathSelectorConfig, so the two fields of
	// those types are filled in by assignment below rather than in the composite literal.
	wantAPI := &aigw.Model{
		Type:         "api",
		Name:         "gpt-4o-mini",
		DisplayName:  "GPT-4o Mini",
		Enabled:      new(true),
		Formats:      []aigw.Format{{Type: "openai"}},
		Capabilities: []string{"files"},
		Labels:       aigw.Labels{"app": "test1", "env": "test"},
		Policies:     []string{"aigw-policy-prompt-decorator"},
		Config: aigw.ModelConfig{
			Route: aigw.ModelRouteConfig{
				Paths: []string{"/v1/chat/completions"},
				Model: aigw.ModelAliasConfig{Values: []string{"gpt-4o-mini"}},
			},
		},
		TargetModels: []aigw.TargetModel{
			{
				Name:     "gpt-4o-mini",
				Provider: "openai-provider",
				Config: aigw.TargetModelConfig{
					Type:    "openai",
					Options: map[string]any{"upstream_url": "https://api.openai.com/v1/chat/completions"},
				},
			},
		},
	}
	wantAPI.Access.AuthStrategies = []string{"model-key-auth-provider"}
	wantAPI.Access.ACLs = aigw.ACLs{Allow: []string{"model-dev-users"}}
	// The CRD's flat pathParam maps 1:1 into the aigw document's nested
	// path selector (see renestModelSelector).
	wantAPI.Config.Route.Model.Path.PathParam = "model"

	wantModel := &aigw.Model{
		Type:         "model",
		Name:         "gpt-4o-mini-model",
		DisplayName:  "GPT-4o Mini",
		Enabled:      new(true),
		Formats:      []aigw.Format{{Type: "openai"}},
		Capabilities: []string{"generate"},
		Policies:     []string{"aigw-policy-prompt-decorator"},
		Config: aigw.ModelConfig{
			Route: aigw.ModelRouteConfig{
				Paths: []string{"/v1/chat/completions"},
			},
		},
		TargetModels: []aigw.TargetModel{
			{
				Name:     "gpt-4o-mini-model",
				Provider: "openai-provider",
				Config: aigw.TargetModelConfig{
					Type:    "openai",
					Options: map[string]any{"upstream_url": "https://api.openai.com/v1/chat/completions"},
				},
			},
		},
	}
	wantModel.Access.AuthStrategies = []string{"model-key-auth-provider"}
	wantModel.Access.ACLs = aigw.ACLs{Deny: []string{"model-dev-users"}}

	tests := []struct {
		name    string
		obj     *AIGatewayModel
		want    *aigw.Model
		wantErr string
	}{
		{
			name: "type api, full references, model selector re-nested",
			obj: &AIGatewayModel{
				Name: "sample-ai-gw-model-api", Namespace: "default",
				Spec: AIGatewayModelSpec{
					AIGatewayRef: onPremGatewayRef("gw"),
					APISpec: AIGatewayModelAPISpec{
						AIGatewayModelConfig: &AIGatewayModelConfig{
							Type: AIGatewayModelConfigTypeAPI,
							API: &AIGatewayModelAPI{
								Name:         "gpt-4o-mini",
								DisplayName:  "GPT-4o Mini",
								Enabled:      "Enabled",
								Formats:      []AIGatewayModelFormat{{Type: "openai"}},
								Capabilities: []string{"files"},
								Labels:       PublicLabels{"app": "test1", "env": "test"},
								Access: AIGatewayModelAccess{
									AuthStrategies: []AIGatewayAuthStrategyRef{{Name: "ai-gw-model-auth-strategy"}},
									Acls: &AIGatewayModelAccessAcls{
										Type: AIGatewayModelAccessAclsTypeAllow,
										Allow: &AIGatewayAllowACL{
											Allow: []AIGatewayACLRef{{Name: "ai-gw-model-consumer-group"}},
										},
									},
								},
								Config: AIGatewayModelAPIConfig{
									Route: AIGatewayModelRouteConfig{
										Paths: []string{"/v1/chat/completions"},
										Model: AIGatewayModelSelectorConfig{
											PathParam: "model",
											Values:    []string{"gpt-4o-mini"},
										},
									},
								},
								Policies: []AIGatewayPolicyRef{{Name: "ai-gw-policy-prompt-decorator"}},
								Targets: []AIGatewayTarget{
									{
										Name:     "gpt-4o-mini",
										Provider: AIGatewayModelProviderRef{Name: "ai-gw-provider-openai"},
										Config: &AIGatewayTargetConfig{
											Type:   AIGatewayTargetConfigTypeOpenai,
											Openai: &AIGatewayTargetOpenaiConfig{UpstreamURL: "https://api.openai.com/v1/chat/completions"},
										},
									},
								},
							},
						},
					},
				},
			},
			want: wantAPI,
		},
		{
			name: "type model, full references incl. deny ACL",
			obj: &AIGatewayModel{
				Name: "sample-ai-gw-model", Namespace: "default",
				Spec: AIGatewayModelSpec{
					AIGatewayRef: onPremGatewayRef("gw"),
					APISpec: AIGatewayModelAPISpec{
						AIGatewayModelConfig: &AIGatewayModelConfig{
							Type: AIGatewayModelConfigTypeModel,
							Model: &AIGatewayModelModel{
								Name:         "gpt-4o-mini-model",
								DisplayName:  "GPT-4o Mini",
								Enabled:      "Enabled",
								Formats:      []AIGatewayModelFormat{{Type: "openai"}},
								Capabilities: []string{"generate"},
								Access: AIGatewayModelAccess{
									AuthStrategies: []AIGatewayAuthStrategyRef{{Name: "ai-gw-model-auth-strategy"}},
									// The "model" variant's ACLs have no generated resolver
									// (only the "api" variant does) - this pins that the
									// hand-written resolver covers both.
									Acls: &AIGatewayModelAccessAcls{
										Type: AIGatewayModelAccessAclsTypeDeny,
										Deny: &AIGatewayDenyACL{
											Deny: []AIGatewayACLRef{{Name: "ai-gw-model-consumer-group"}},
										},
									},
								},
								Config: AIGatewayModelModelConfig{
									Route: AIGatewayModelRouteConfig{
										Paths: []string{"/v1/chat/completions"},
									},
								},
								Policies: []AIGatewayPolicyRef{{Name: "ai-gw-policy-prompt-decorator"}},
								Targets: []AIGatewayTarget{
									{
										Name:     "gpt-4o-mini-model",
										Provider: AIGatewayModelProviderRef{Name: "ai-gw-provider-openai"},
										Config: &AIGatewayTargetConfig{
											Type:   AIGatewayTargetConfigTypeOpenai,
											Openai: &AIGatewayTargetOpenaiConfig{UpstreamURL: "https://api.openai.com/v1/chat/completions"},
										},
									},
								},
							},
						},
					},
				},
			},
			want: wantModel,
		},
		{
			name: "missing referenced provider",
			obj: &AIGatewayModel{
				Name: "missing-provider", Namespace: "default",
				Spec: AIGatewayModelSpec{
					APISpec: AIGatewayModelAPISpec{
						AIGatewayModelConfig: &AIGatewayModelConfig{
							Type: AIGatewayModelConfigTypeModel,
							Model: &AIGatewayModelModel{
								Name:        "orphan-model",
								DisplayName: "Orphan",
								Formats:     []AIGatewayModelFormat{{Type: "openai"}},
								Config: AIGatewayModelModelConfig{
									Route: AIGatewayModelRouteConfig{Paths: []string{"/v1/x"}},
								},
								Targets: []AIGatewayTarget{
									{
										Name:     "orphan-target",
										Provider: AIGatewayModelProviderRef{Name: "does-not-exist"},
										Config:   &AIGatewayTargetConfig{Type: AIGatewayTargetConfigTypeOpenai},
									},
								},
							},
						},
					},
				},
			},
			wantErr: "targets[0].provider",
		},
		{
			name: "nil config",
			obj: &AIGatewayModel{
				Name: "no-config", Namespace: "default",
			},
			wantErr: "spec.apiSpec is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(aigwFixtureReferences()...).Build()
			got, err := tt.obj.ToAIGWModel(t.Context(), cl)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

// TestAIGatewayModel_ToAIGWModel_SemanticBalancer pins the shape of a Model's semantic balancer
// as it reaches ai-deck-converter, which is not config.route.model's shape (there the CRD is
// flat and the document nests): here the CRD nests and the document is flat, so the two fixes
// pull in opposite directions. Without them the converter passes the CRD's keys through into
// the ai-proxy-advanced plugin config and the data plane rejects the whole pushed configuration
// (https://github.com/Kong/kong-operator/issues/6231).
func TestAIGatewayModel_ToAIGWModel_SemanticBalancer(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))

	pgVectorPassword := "{vault://env/lcl-pgvector-password}"
	obj := &AIGatewayModel{
		Name: "sample-ai-gw-semantic-model", Namespace: "default",
		Spec: AIGatewayModelSpec{
			APISpec: AIGatewayModelAPISpec{
				AIGatewayModelConfig: &AIGatewayModelConfig{
					Type: AIGatewayModelConfigTypeModel,
					Model: &AIGatewayModelModel{
						Name:         "semantic-model",
						DisplayName:  "Semantic Model",
						Formats:      []AIGatewayModelFormat{{Type: "openai"}},
						Capabilities: []string{"generate"},
						Config: AIGatewayModelModelConfig{
							Route: AIGatewayModelRouteConfig{Paths: []string{"/lcl/assistant"}},
							Balancer: &AIGatewayModelModelConfigBalancer{
								Algorithm: AIGatewayModelModelConfigBalancerTypeSemantic,
								Semantic: &AIGatewayModelBalancerSemanticConfig{
									Slots: 10000,
									Embeddings: AIGatewayModelBalancerSemanticConfigEmbeddings{
										AllowAuthOverride: "Enabled",
										Name:              "text-embedding-3-small",
										Provider:          "ai-gw-provider-openai",
										Config: &AIGatewayModelBalancerSemanticConfigEmbeddingsConfig{
											Type: AIGatewayModelBalancerSemanticConfigEmbeddingsConfigTypeOpenai,
										},
									},
									Vectordb: &AIGatewayModelBalancerSemanticConfigVectordb{
										Type: AIGatewayModelBalancerSemanticConfigVectordbTypePgVector,
										PgVector: &AIGatewayModelVectorDBConfigPgVector{
											Database:       "semantic",
											Dimensions:     1536,
											DistanceMetric: "cosine",
											Host:           "pgvector.aigw-backends.svc.cluster.local",
											Password: SensitiveDataSource{
												Type:  SensitiveDataSourceTypeInline,
												Value: &pgVectorPassword,
											},
											Port:      5432,
											Threshold: 0.7,
											SSL:       AIGatewayModelVectorDBConfigPgVectorSSL{Enabled: "Enabled"},
										},
									},
								},
							},
						},
						Targets: []AIGatewayTarget{
							{
								Name:     "gpt-4o",
								Provider: AIGatewayModelProviderRef{Name: "ai-gw-provider-openai"},
								Config: &AIGatewayTargetConfig{
									Type:   AIGatewayTargetConfigTypeOpenai,
									Openai: &AIGatewayTargetOpenaiConfig{UpstreamURL: "https://api.openai.com/v1/chat/completions"},
								},
							},
						},
					},
				},
			},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(aigwFixtureReferences()...).Build()
	got, err := obj.ToAIGWModel(t.Context(), cl)
	require.NoError(t, err)

	require.NotNil(t, got.Config.Balancer)
	require.Equal(t, "semantic", got.Config.Balancer.Algorithm)
	balancer := got.Config.Balancer.Fields

	// The CRD's vectordb discriminator `type` is the document's `strategy`; the
	// selected pgvector member's settings are already flat next to it.
	require.Equal(t, map[string]any{
		"strategy":        "pgvector",
		"database":        "semantic",
		"dimensions":      1536,
		"distance_metric": "cosine",
		"host":            "pgvector.aigw-backends.svc.cluster.local",
		"password":        "{vault://env/lcl-pgvector-password}",
		"port":            5432,
		"threshold":       0.7,
		"ssl":             map[string]any{"enabled": true},
	}, balancer["vectordb"])

	// The embeddings model nests under `model`, `provider` stays at the embeddings
	// level (the converter resolves the provider's auth from it) as its entity name,
	// and the CRD's embeddings-level allow_auth_override becomes the plugin's
	// auth.allow_override.
	require.Equal(t, map[string]any{
		"provider": "openai-provider",
		"model": map[string]any{
			"name":   "text-embedding-3-small",
			"config": map[string]any{"type": "openai"},
		},
		"auth": map[string]any{"allow_override": true},
	}, balancer["embeddings"])
}

// TestAIGatewayModel_ToAIGWModel_ResolvesVectorDBPassword pins that the pgvector
// password comes from its Secret when it uses the SensitiveDataSource secretRef
// shape.
func TestAIGatewayModel_ToAIGWModel_ResolvesVectorDBPassword(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	obj := &AIGatewayModel{
		Name: "semantic-model", Namespace: "default",
		Spec: AIGatewayModelSpec{
			APISpec: AIGatewayModelAPISpec{
				AIGatewayModelConfig: &AIGatewayModelConfig{
					Type: AIGatewayModelConfigTypeModel,
					Model: &AIGatewayModelModel{
						Config: AIGatewayModelModelConfig{
							Balancer: &AIGatewayModelModelConfigBalancer{
								Algorithm: AIGatewayModelModelConfigBalancerTypeSemantic,
								Semantic: &AIGatewayModelBalancerSemanticConfig{
									Embeddings: AIGatewayModelBalancerSemanticConfigEmbeddings{
										Name:     "text-embedding-3-small",
										Provider: "ai-gw-provider-openai",
										Config: &AIGatewayModelBalancerSemanticConfigEmbeddingsConfig{
											Type: AIGatewayModelBalancerSemanticConfigEmbeddingsConfigTypeOpenai,
										},
									},
									Vectordb: &AIGatewayModelBalancerSemanticConfigVectordb{
										Type: AIGatewayModelBalancerSemanticConfigVectordbTypePgVector,
										PgVector: &AIGatewayModelVectorDBConfigPgVector{
											Database: "semantic",
											Password: redisPasswordRef("pg-credentials", "password"),
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	objects := append(aigwFixtureReferences(), &corev1.Secret{
		Name: "pg-credentials", Namespace: "default",
		Data: map[string][]byte{"password": []byte("pg-pass")},
	})
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()

	got, err := obj.ToAIGWModel(t.Context(), cl)
	require.NoError(t, err)
	require.NotNil(t, got.Config.Balancer)
	vectordb, ok := got.Config.Balancer.Fields["vectordb"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "pg-pass", vectordb["password"])
}

// TestAIGatewayModel_ToAIGWModel_ResolvesSessionAffinityRedisCredentials pins that
// the session affinity Redis password, Sentinel password and cloud-authentication
// secret come from their Secrets when they use the SensitiveDataSource secretRef
// shape.
func TestAIGatewayModel_ToAIGWModel_ResolvesSessionAffinityRedisCredentials(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	obj := &AIGatewayModel{
		Name: "session-affinity-model", Namespace: "default",
		Spec: AIGatewayModelSpec{
			APISpec: AIGatewayModelAPISpec{
				AIGatewayModelConfig: &AIGatewayModelConfig{
					Type: AIGatewayModelConfigTypeModel,
					Model: &AIGatewayModelModel{
						Config: AIGatewayModelModelConfig{
							Balancer: &AIGatewayModelModelConfigBalancer{
								Algorithm: AIGatewayModelModelConfigBalancerTypeRoundRobin,
								RoundRobin: &AIGatewayModelBalancerRoundRobinConfig{
									SessionAffinity: AIGatewayModelBalancerSessionAffinity{
										Storage: &AIGatewayModelBalancerSessionAffinityStorage{
											Type: AIGatewayModelBalancerSessionAffinityStorageTypeRedis,
											Redis: &AIGatewaySessionAffinityStorageRedis{
												Host:     "redis.example.com",
												Password: redisPasswordRef("redis-credentials", "password"),
												Sentinel: AIGatewaySessionAffinityStorageRedisSentinel{
													Password: redisPasswordRef("redis-credentials", "sentinel-password"),
												},
												CloudAuthentication: &AIGatewaySessionAffinityStorageRedisCloudAuthentication{
													Type: AIGatewaySessionAffinityStorageRedisCloudAuthenticationTypeAWS,
													AWS: &AIGatewayRedisAWSAuthentication{
														AccessKeyID:     "AKIAEXAMPLE",
														SecretAccessKey: redisPasswordRef("redis-credentials", "aws-secret-access-key"),
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	objects := append(aigwFixtureReferences(), &corev1.Secret{
		Name: "redis-credentials", Namespace: "default",
		Data: map[string][]byte{
			"password":              []byte("redis-pass"),
			"sentinel-password":     []byte("sentinel-pass"),
			"aws-secret-access-key": []byte("aws-secret"),
		},
	})
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()

	got, err := obj.ToAIGWModel(t.Context(), cl)
	require.NoError(t, err)
	require.NotNil(t, got.Config.Balancer)
	sessionAffinity, ok := got.Config.Balancer.Fields["session_affinity"].(map[string]any)
	require.True(t, ok, "balancer.session_affinity is not a map: %#v", got.Config.Balancer.Fields)
	storage, ok := sessionAffinity["storage"].(map[string]any)
	require.True(t, ok, "session_affinity.storage is not a map: %#v", sessionAffinity)
	require.Equal(t, "redis", storage["type"])
	require.Equal(t, "redis-pass", storage["password"])
	sentinel, ok := storage["sentinel"].(map[string]any)
	require.True(t, ok, "storage.sentinel is not a map: %#v", storage)
	require.Equal(t, "sentinel-pass", sentinel["password"])
	cloudAuth, ok := storage["cloud_authentication"].(map[string]any)
	require.True(t, ok, "storage.cloud_authentication is not a map: %#v", storage)
	require.Equal(t, "aws", cloudAuth["type"])
	require.Equal(t, "AKIAEXAMPLE", cloudAuth["access_key_id"])
	require.Equal(t, "aws-secret", cloudAuth["secret_access_key"])
}

// TestAIGatewayModel_ToAIGWModel_SemanticBalancerProviderNamedLikeASibling pins the collision
// the stripping in lowerSemanticBalancer prevents: the payload's union flattening reads a string
// naming a sibling map as a discriminator, so an embeddings provider CR named "model" (or "auth")
// would make it delete and hoist that sibling, which the gateway rejects.
func TestAIGatewayModel_ToAIGWModel_SemanticBalancerProviderNamedLikeASibling(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))

	provider := &AIGatewayModelProvider{
		Name: "model", Namespace: "default",
		Spec: AIGatewayModelProviderSpec{
			APISpec: AIGatewayModelProviderAPISpec{
				AIGatewayModelProviderConfig: &AIGatewayModelProviderConfig{
					Type: AIGatewayModelProviderConfigTypeOpenai,
					Openai: &AIGatewayModelProviderOpenai{
						Name:        "collision-provider",
						DisplayName: "OpenAI",
					},
				},
			},
		},
	}
	obj := &AIGatewayModel{
		Name: "semantic-collision-model", Namespace: "default",
		Spec: AIGatewayModelSpec{
			APISpec: AIGatewayModelAPISpec{
				AIGatewayModelConfig: &AIGatewayModelConfig{
					Type: AIGatewayModelConfigTypeModel,
					Model: &AIGatewayModelModel{
						Config: AIGatewayModelModelConfig{
							Balancer: &AIGatewayModelModelConfigBalancer{
								Algorithm: AIGatewayModelModelConfigBalancerTypeSemantic,
								Semantic: &AIGatewayModelBalancerSemanticConfig{
									Embeddings: AIGatewayModelBalancerSemanticConfigEmbeddings{
										AllowAuthOverride: "Enabled",
										Name:              "text-embedding-3-small",
										Provider:          "model",
										Config: &AIGatewayModelBalancerSemanticConfigEmbeddingsConfig{
											Type: AIGatewayModelBalancerSemanticConfigEmbeddingsConfigTypeOpenai,
										},
									},
									Vectordb: &AIGatewayModelBalancerSemanticConfigVectordb{
										Type:     AIGatewayModelBalancerSemanticConfigVectordbTypePgVector,
										PgVector: &AIGatewayModelVectorDBConfigPgVector{Dimensions: 1536},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(provider).Build()
	got, err := obj.ToAIGWModel(t.Context(), cl)
	require.NoError(t, err)

	require.Equal(t, map[string]any{
		"provider": "collision-provider",
		"model": map[string]any{
			"name":   "text-embedding-3-small",
			"config": map[string]any{"type": "openai"},
		},
		"auth": map[string]any{"allow_override": true},
	}, got.Config.Balancer.Fields["embeddings"])
}

// TestAIGatewayModel_ToAIGWModel_StrictRoundTrip guards against a dropped or renamed field: it
// decodes marshalAIGWPayload's output with yaml.v3's KnownFields(true), which errors on any key
// aigw.Model (and its non-custom-unmarshaled sub-types) doesn't recognize. It's this check that
// catches a regression of the config.route.model re-nesting (see renestModelSelector) - without
// the fix-up, that key round-trips as extra unknown fields instead of silently vanishing, only
// because a strict decoder is watching.
//
// KnownFields(true) is intentionally not used in production code: a CRD field ai-deck-converter
// doesn't know about yet would otherwise hard-fail every conversion at runtime instead of just
// this test.
func TestAIGatewayModel_ToAIGWModel_StrictRoundTrip(t *testing.T) {
	t.Parallel()

	spec := &AIGatewayModelAPISpec{
		AIGatewayModelConfig: &AIGatewayModelConfig{
			Type: AIGatewayModelConfigTypeAPI,
			API: &AIGatewayModelAPI{
				Name:        "gpt-4o-mini",
				DisplayName: "GPT-4o Mini",
				Formats:     []AIGatewayModelFormat{{Type: "openai"}},
				// Access.acls/authStrategies are stripped by the payload builder (they
				// are re-attached resolved by ToAIGWModel), so the strict decode must
				// not see them.
				Access: AIGatewayModelAccess{
					AuthStrategies: []AIGatewayAuthStrategyRef{{Name: "ai-gw-model-auth-strategy"}},
				},
				Config: AIGatewayModelAPIConfig{
					Route: AIGatewayModelRouteConfig{
						Paths: []string{"/v1/chat/completions"},
						Model: AIGatewayModelSelectorConfig{
							PathParam: "model",
							Values:    []string{"gpt-4o-mini"},
						},
					},
				},
				Targets: []AIGatewayTarget{
					{
						Name:     "gpt-4o-mini",
						Provider: AIGatewayModelProviderRef{Name: "ai-gw-provider-openai"},
						Config: &AIGatewayTargetConfig{
							Type:   AIGatewayTargetConfigTypeOpenai,
							Openai: &AIGatewayTargetOpenaiConfig{UpstreamURL: "https://api.openai.com/v1/chat/completions"},
						},
					},
				},
			},
		},
	}

	data, err := spec.marshalAIGWPayload()
	require.NoError(t, err)

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var model aigw.Model
	require.NoError(t, dec.Decode(&model))

	// Pin the fix itself, not just its absence of error.
	require.Equal(t, []string{"gpt-4o-mini"}, model.Config.Route.Model.Values)
	// The "~" prefix is Konnect-only; the aigw document carries the bare
	// capture-group name.
	require.Equal(t, "model", model.Config.Route.Model.Path.PathParam)
}

// TestAIGatewayModel_ToAIGWModel_ACLWhen covers the allowWhen and denyWhen ACL variants.
// They carry CEL expressions rather than consumer group references, so they need no
// resolution and reach the aigw document as they are.
func TestAIGatewayModel_ToAIGWModel_ACLWhen(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))

	testCases := []struct {
		name string
		acls *AIGatewayModelAccessAcls
		want aigw.ACLs
	}{
		{
			name: "allowWhen",
			acls: &AIGatewayModelAccessAcls{
				Type:      AIGatewayModelAccessAclsTypeAllowWhen,
				AllowWhen: &AIGatewayAllowWhenACL{AllowWhen: []string{"http.path == '/allowed'"}},
			},
			want: aigw.ACLs{AllowWhen: []string{"http.path == '/allowed'"}},
		},
		{
			name: "denyWhen",
			acls: &AIGatewayModelAccessAcls{
				Type:     AIGatewayModelAccessAclsTypeDenyWhen,
				DenyWhen: &AIGatewayDenyWhenACL{DenyWhen: []string{"http.path == '/blocked'"}},
			},
			want: aigw.ACLs{DenyWhen: []string{"http.path == '/blocked'"}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			obj := &AIGatewayModel{
				Name: "sample-ai-gw-model-when", Namespace: "default",
				Spec: AIGatewayModelSpec{
					APISpec: AIGatewayModelAPISpec{
						AIGatewayModelConfig: &AIGatewayModelConfig{
							Type: AIGatewayModelConfigTypeModel,
							Model: &AIGatewayModelModel{
								Name:   "model-when",
								Access: AIGatewayModelAccess{Acls: tc.acls},
							},
						},
					},
				},
			}

			cl := fake.NewClientBuilder().WithScheme(scheme).Build()
			got, err := obj.ToAIGWModel(t.Context(), cl)
			require.NoError(t, err)
			require.Equal(t, tc.want, got.Access.ACLs)
		})
	}
}

// TestAIGatewayModel_ToAIGWModel_IntelligentBalancer pins that the intelligent
// model router reaches the ai-deck-converter document with its classifier and
// cost/quality tradeoff at the balancer level: unlike the semantic balancer,
// whose member keys are renamed and reshaped, the intelligent block only needs
// its member flattened, so a drop there would silently downgrade the gateway to
// the default algorithm.
func TestAIGatewayModel_ToAIGWModel_IntelligentBalancer(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))

	obj := &AIGatewayModel{
		Name: "sample-ai-gw-intelligent-model", Namespace: "default",
		Spec: AIGatewayModelSpec{
			APISpec: AIGatewayModelAPISpec{
				AIGatewayModelConfig: &AIGatewayModelConfig{
					Type: AIGatewayModelConfigTypeModel,
					Model: &AIGatewayModelModel{
						Name:         "intelligent-model",
						DisplayName:  "Intelligent Model",
						Formats:      []AIGatewayModelFormat{{Type: "openai"}},
						Capabilities: []string{"generate"},
						Config: AIGatewayModelModelConfig{
							Route: AIGatewayModelRouteConfig{Paths: []string{"/lcl/assistant"}},
							Balancer: &AIGatewayModelModelConfigBalancer{
								Algorithm: AIGatewayModelModelConfigBalancerTypeIntelligent,
								Intelligent: &AIGatewayModelBalancerIntelligentConfig{
									CostQualityTradeoff: "quality",
									Classifier: &AIGatewayModelBalancerIntelligentConfigClassifier{
										Type: AIGatewayModelBalancerIntelligentConfigClassifierTypeAIGatewayModelBalancerIntelligentClassifierCustom,
										AIGatewayModelBalancerIntelligentClassifierCustom: &AIGatewayModelBalancerIntelligentClassifierCustom{
											ContextWindow: 8192,
											Name:          "classifier-model",
											URL:           "https://classifier.example.com",
										},
									},
								},
							},
						},
						Targets: []AIGatewayTarget{
							{
								Name:     "gpt-4o",
								Provider: AIGatewayModelProviderRef{Name: "ai-gw-provider-openai"},
								Config: &AIGatewayTargetConfig{
									Type:   AIGatewayTargetConfigTypeOpenai,
									Openai: &AIGatewayTargetOpenaiConfig{UpstreamURL: "https://api.openai.com/v1/chat/completions"},
								},
							},
						},
					},
				},
			},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(aigwFixtureReferences()...).Build()
	got, err := obj.ToAIGWModel(t.Context(), cl)
	require.NoError(t, err)

	require.NotNil(t, got.Config.Balancer)
	require.Equal(t, "intelligent", got.Config.Balancer.Algorithm)

	balancer := got.Config.Balancer.Fields
	require.Equal(t, "quality", balancer["cost_quality_tradeoff"])
	classifier, ok := balancer["classifier"].(map[string]any)
	require.True(t, ok, "balancer.classifier is not a map: %#v", balancer["classifier"])
	require.Equal(t, "custom", classifier["type"])
	require.Equal(t, "classifier-model", classifier["name"])
	require.Equal(t, "https://classifier.example.com", classifier["url"])
}
