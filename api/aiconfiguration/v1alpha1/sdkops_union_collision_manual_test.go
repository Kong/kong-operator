package v1alpha1

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestFlattenSDKUnions_OnlyListedUnions pins that only the unions at the
// listed paths are flattened: a string field whose value names a sibling field
// is plain data, whatever its key.
func TestFlattenSDKUnions_OnlyListedUnions(t *testing.T) {
	t.Parallel()

	fields := []sdkOpsUnionFlattenField{
		{Path: []string{"auth"}, Discriminator: "type"},
		{Path: []string{"port"}, Discriminator: "type"},
		{Path: []string{"access"}, Discriminator: "aclAttributeType"},
	}

	tests := []struct {
		name string
		in   map[string]any
		want map[string]any
	}{
		{
			name: "array named by a sibling string",
			in:   map[string]any{"description": "tags", "tags": []any{"a"}},
			want: map[string]any{"description": "tags", "tags": []any{"a"}},
		},
		{
			name: "object named by a sibling string",
			in:   map[string]any{"display_name": "config", "config": map[string]any{"issuer": "i"}},
			want: map[string]any{"display_name": "config", "config": map[string]any{"issuer": "i"}},
		},
		{
			name: "object member",
			in:   map[string]any{"auth": map[string]any{"type": "basic", "basic": map[string]any{"username": "u"}}},
			want: map[string]any{"auth": map[string]any{"type": "basic", "username": "u"}},
		},
		{
			name: "scalar member",
			in:   map[string]any{"port": map[string]any{"type": "integer", "integer": float64(6379)}},
			want: map[string]any{"port": float64(6379)},
		},
		{
			name: "snake_case discriminator and member, after the rename to the SDK keys",
			in: map[string]any{"access": map[string]any{
				"acl_attribute_type": "oauth_access_token",
				"oauth_access_token": map[string]any{"claim": "sub"},
			}},
			want: map[string]any{"access": map[string]any{"acl_attribute_type": "oauth_access_token", "claim": "sub"}},
		},
		{
			name: "listed union without its selected member",
			in:   map[string]any{"auth": map[string]any{"type": "basic"}},
			want: map[string]any{"auth": map[string]any{"type": "basic"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, flattenSDKUnions(tt.in, fields))
		})
	}
}

// TestAIGatewayAuthStrategySiblingNamedValuesRequestJSON checks that a name or
// display name equal to the name of a sibling field (here "config") doesn't
// make the union flattening hoist that field's contents.
func TestAIGatewayAuthStrategySiblingNamedValuesRequestJSON(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()

	tests := []struct {
		name        string
		entityName  string
		displayName string
	}{
		{name: "display name", entityName: "oidc", displayName: "config"},
		{name: "name", entityName: "config", displayName: "OIDC"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := &AIGatewayAuthStrategy{
				Spec: AIGatewayAuthStrategySpec{
					APISpec: AIGatewayAuthStrategyAPISpec{
						AIGatewayAuthStrategyConfig: &AIGatewayAuthStrategyConfig{
							Type: AIGatewayAuthStrategyConfigTypeOpenIDConnect,
							OpenIDConnect: &AIGatewayAuthStrategyOpenIDConnect{
								Name:        AIGatewayEntityIdentifier(tt.entityName),
								DisplayName: tt.displayName,
								Config: AIGatewayAuthStrategyOpenIDConnectConfig{
									Issuer:          "https://idp.example.com/.well-known/openid-configuration",
									CacheTokensSalt: "salt",
								},
							},
						},
					},
				},
			}
			req, err := obj.ToCreateAIGatewayAuthStrategyRequest(t.Context(), cl)
			require.NoError(t, err)
			body, err := json.Marshal(req)
			require.NoError(t, err)

			var got map[string]any
			require.NoError(t, json.Unmarshal(body, &got))
			assert.Equal(t, tt.entityName, got["name"], "request body: %s", body)
			assert.Equal(t, tt.displayName, got["display_name"], "request body: %s", body)
			config, ok := got["config"].(map[string]any)
			require.True(t, ok, "request has no config object: %s", body)
			assert.Equal(t, "https://idp.example.com/.well-known/openid-configuration", config["issuer"], "request body: %s", body)
			assert.NotContains(t, got, "issuer", "config fields hoisted to the top level: %s", body)
		})
	}
}

// TestAIGatewayMCPServerClientSessionRequestJSON checks that a client-side
// session keeps its client.secrets in the Konnect request: session is a plain
// object, so its strategy "client" doesn't make the client block a union member.
func TestAIGatewayMCPServerClientSessionRequestJSON(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()

	obj := &AIGatewayMCPServer{
		Name: "mcp", Namespace: "default",
		Spec: AIGatewayMCPServerSpec{
			APISpec: AIGatewayMCPServerAPISpec{
				AIGatewayMCPServerConfig: &AIGatewayMCPServerConfig{
					Type: AIGatewayMCPServerConfigTypeConversionListener,
					ConversionListener: &AIGatewayMCPServerConversionListener{
						Name:        "mcp",
						DisplayName: "MCP",
						Config: AIGatewayMCPServerConversionListenerConfig{
							URL:   "https://example.com/mcp",
							Route: AIGatewayMCPServerRouteWithMatcher{Paths: []string{"/mcp"}},
							Server: AIGatewayMCPServerServerConfigBase{
								Session: AIGatewayMCPServerServerConfigBaseSession{
									Managed:    "Enabled",
									Strategy:   "client",
									SessionTtl: 60,
									Client: AIGatewayMCPServerServerConfigBaseSessionClient{
										Secrets: []string{"s1", "s2"},
									},
								},
							},
						},
						Tools: []AIGatewayMCPConversionTool{
							{Name: "t0", Description: "t0", Method: "GET"},
						},
					},
				},
			},
		},
	}

	req, err := obj.ToCreateAIGatewayMCPServerRequest(t.Context(), cl)
	require.NoError(t, err)
	body, err := json.Marshal(req)
	require.NoError(t, err)

	var got struct {
		Config struct {
			Server struct {
				Session map[string]any `json:"session"`
			} `json:"server"`
		} `json:"config"`
	}
	require.NoError(t, json.Unmarshal(body, &got))
	assert.Equal(t, map[string]any{
		"managed":     true,
		"strategy":    "client",
		"session_ttl": float64(60),
		"client":      map[string]any{"secrets": []any{"s1", "s2"}},
	}, got.Config.Server.Session, "request body: %s", body)
}
