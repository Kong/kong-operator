package v1alpha1

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestAIGatewayAuthStrategyIdentityRealmsRequestJSON(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()

	newStrategy := func(realms []AIGatewayAuthStrategyKeyAuthConfigIdentityRealms) *AIGatewayAuthStrategy {
		return &AIGatewayAuthStrategy{
			Spec: AIGatewayAuthStrategySpec{
				APISpec: AIGatewayAuthStrategyAPISpec{
					AIGatewayAuthStrategyConfig: &AIGatewayAuthStrategyConfig{
						Type: AIGatewayAuthStrategyConfigTypeKeyAuth,
						KeyAuth: &AIGatewayAuthStrategyKeyAuth{
							Name:        "api-key",
							DisplayName: "API Key Authentication",
							Config: AIGatewayAuthStrategyKeyAuthConfig{
								KeyNames:       []string{"apikey"},
								IdentityRealms: realms,
								Principals: AIGatewayAuthStrategyKeyAuthConfigPrincipals{
									Enabled: "Enabled",
								},
							},
						},
					},
				},
			},
		}
	}

	verbs := map[string]func(*AIGatewayAuthStrategy) (any, error){
		"create": func(obj *AIGatewayAuthStrategy) (any, error) {
			return obj.ToCreateAIGatewayAuthStrategyRequest(context.Background(), cl)
		},
		"update": func(obj *AIGatewayAuthStrategy) (any, error) {
			return obj.ToUpdateAIGatewayAuthStrategyRequest(context.Background(), cl)
		},
	}

	tests := []struct {
		name    string
		realms  []AIGatewayAuthStrategyKeyAuthConfigIdentityRealms
		present bool
		length  int
	}{
		{name: "omitted"},
		{name: "empty", realms: []AIGatewayAuthStrategyKeyAuthConfigIdentityRealms{}, present: true},
		{
			name:    "populated",
			realms:  []AIGatewayAuthStrategyKeyAuthConfigIdentityRealms{{Scope: "cp"}},
			present: true,
			length:  1,
		},
	}

	for verb, toRequest := range verbs {
		for _, tt := range tests {
			t.Run(verb+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				req, err := toRequest(newStrategy(tt.realms))
				require.NoError(t, err)
				body, err := json.Marshal(req)
				require.NoError(t, err)

				var got map[string]any
				require.NoError(t, json.Unmarshal(body, &got))
				config, ok := got["config"].(map[string]any)
				require.True(t, ok, "request has no config object: %s", body)

				raw, present := config["identity_realms"]
				assert.Equal(t, tt.present, present, "request body: %s", body)
				if present {
					realms, ok := raw.([]any)
					require.True(t, ok, "identity_realms is not an array: %s", body)
					assert.Len(t, realms, tt.length)
				}
				principals, ok := config["principals"].(map[string]any)
				require.True(t, ok, "request has no principals object: %s", body)
				assert.Equal(t, true, principals["enabled"])
			})
		}
	}
}

func TestAIGatewayAuthStrategyOpenIDConnectPrincipalsActorsRequestJSON(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()

	newStrategy := func(actors AIGatewayAuthStrategyOpenIDConnectConfigPrincipalsActors) *AIGatewayAuthStrategy {
		return &AIGatewayAuthStrategy{
			Spec: AIGatewayAuthStrategySpec{
				APISpec: AIGatewayAuthStrategyAPISpec{
					AIGatewayAuthStrategyConfig: &AIGatewayAuthStrategyConfig{
						Type: AIGatewayAuthStrategyConfigTypeOpenIDConnect,
						OpenIDConnect: &AIGatewayAuthStrategyOpenIDConnect{
							Name:        "oidc",
							DisplayName: "OIDC",
							Config: AIGatewayAuthStrategyOpenIDConnectConfig{
								Issuer:          "https://idp.example.com/.well-known/openid-configuration",
								CacheTokensSalt: "salt",
								Principals: AIGatewayAuthStrategyOpenIDConnectConfigPrincipals{
									Enabled: "Enabled",
									Actors:  actors,
								},
							},
						},
					},
				},
			},
		}
	}

	verbs := map[string]func(*AIGatewayAuthStrategy) (any, error){
		"create": func(obj *AIGatewayAuthStrategy) (any, error) {
			return obj.ToCreateAIGatewayAuthStrategyRequest(context.Background(), cl)
		},
		"update": func(obj *AIGatewayAuthStrategy) (any, error) {
			return obj.ToUpdateAIGatewayAuthStrategyRequest(context.Background(), cl)
		},
	}

	tests := []struct {
		name   string
		actors AIGatewayAuthStrategyOpenIDConnectConfigPrincipalsActors
		assert func(t *testing.T, principals map[string]any, body []byte)
	}{
		{
			name: "populated",
			actors: AIGatewayAuthStrategyOpenIDConnectConfigPrincipalsActors{
				Enabled:     "Enabled",
				PrincipalBy: "custom",
				Sources: []AIGatewayAuthStrategyOpenIDConnectConfigPrincipalsActorsSources{
					{Type: "act_chain", MaxDepth: 3},
					{Type: "client_id"},
				},
			},
			assert: func(t *testing.T, principals map[string]any, body []byte) {
				actors, ok := principals["actors"].(map[string]any)
				require.True(t, ok, "request has no principals.actors object: %s", body)
				assert.Equal(t, true, actors["enabled"])
				assert.Equal(t, "custom", actors["principal_by"])
				assert.NotContains(t, actors, "principalBy")

				sources, ok := actors["sources"].([]any)
				require.True(t, ok, "actors.sources is not an array: %s", body)
				require.Len(t, sources, 2)

				first := sources[0].(map[string]any)
				assert.Equal(t, "act_chain", first["type"])
				assert.EqualValues(t, 3, first["max_depth"])
				assert.NotContains(t, first, "maxDepth")

				second := sources[1].(map[string]any)
				assert.Equal(t, "client_id", second["type"])
			},
		},
		{
			// flattenSDKUnionsWalk used to mistake {"type": "claim", "claim": [...]} for
			// a discriminated-union wrapper ("type" names the sibling "claim") and
			// replace the whole source with the bare claim array, which the SDK then
			// failed to decode. The generator now protects such a field.
			name: "claim source",
			actors: AIGatewayAuthStrategyOpenIDConnectConfigPrincipalsActors{
				Enabled: "Enabled",
				Sources: []AIGatewayAuthStrategyOpenIDConnectConfigPrincipalsActorsSources{
					{Type: "claim", Claim: []string{"a", "b"}},
				},
			},
			assert: func(t *testing.T, principals map[string]any, body []byte) {
				actors, ok := principals["actors"].(map[string]any)
				require.True(t, ok, "request has no principals.actors object: %s", body)
				sources, ok := actors["sources"].([]any)
				require.True(t, ok, "actors.sources is not an array: %s", body)
				require.Len(t, sources, 1)
				source := sources[0].(map[string]any)
				assert.Equal(t, "claim", source["type"])
				assert.Equal(t, []any{"a", "b"}, source["claim"])
			},
		},
		{
			name:   "disabled",
			actors: AIGatewayAuthStrategyOpenIDConnectConfigPrincipalsActors{Enabled: "Disabled"},
			assert: func(t *testing.T, principals map[string]any, body []byte) {
				actors, ok := principals["actors"].(map[string]any)
				require.True(t, ok, "request has no principals.actors object: %s", body)
				assert.Equal(t, false, actors["enabled"])
			},
		},
		{
			name:   "omitted",
			actors: AIGatewayAuthStrategyOpenIDConnectConfigPrincipalsActors{},
			assert: func(t *testing.T, principals map[string]any, body []byte) {
				if actors, present := principals["actors"]; present {
					assert.NotContains(t, actors, "enabled", "request body: %s", body)
				}
			},
		},
	}

	for verb, toRequest := range verbs {
		for _, tt := range tests {
			t.Run(verb+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				req, err := toRequest(newStrategy(tt.actors))
				require.NoError(t, err)
				body, err := json.Marshal(req)
				require.NoError(t, err)

				var got map[string]any
				require.NoError(t, json.Unmarshal(body, &got))
				config, ok := got["config"].(map[string]any)
				require.True(t, ok, "request has no config object: %s", body)
				principals, ok := config["principals"].(map[string]any)
				require.True(t, ok, "request has no principals object: %s", body)
				assert.Equal(t, true, principals["enabled"])
				tt.assert(t, principals, body)
			})
		}
	}
}
