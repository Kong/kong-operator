package generator

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

func skipUnchangedTestGenerator(parentEntityType string) *Generator {
	return NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1",
		APIGroupPackageAlias: "aiconfigurationv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"AIGatewayConsumer": {
				IsRoot:           new(false),
				ParentEntityType: parentEntityType,
			},
		},
	})
}

func skipUnchangedEventGatewayTestGenerator() *Generator {
	return NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/configuration/v1alpha1",
		APIGroupPackageAlias: "configurationv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"EventGatewayListener": {
				IsRoot: new(false),
				ParentEntityGVK: &config.EntityGVKConfig{
					Kind: "KonnectEventGateway",
				},
			},
		},
	})
}

// skipUnchangedTestSchema returns the schema of an AI Gateway consumer:
// PUT and GET /v1/ai-gateways/{gatewayId}/consumers/{consumerIdOrName}.
func skipUnchangedTestSchema() *parser.Schema {
	return &parser.Schema{
		OperationID:        "create-ai-gateway-consumer",
		Tags:               []string{"AI Gateway Consumers"},
		SuccessResponseRef: "AIGatewayConsumer",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "Gateway"},
		},
		UpdateOperationID:        "update-ai-gateway-consumer",
		UpdateTags:               []string{"AI Gateway Consumers"},
		UpdatePathParams:         []string{"gatewayId", "consumerIdOrName"},
		UpdateSuccessResponseRef: "AIGatewayConsumer",
		GetOperationID:           "get-ai-gateway-consumer",
		GetTags:                  []string{"AI Gateway Consumers"},
		GetPathParams:            []string{"gatewayId", "consumerIdOrName"},
		GetSuccessResponseRef:    "AIGatewayConsumer",
	}
}

func skipUnchangedTestOpsConfig() *config.EntityOpsConfig {
	return &config.EntityOpsConfig{
		RequireClient:        true,
		SkipUnchangedUpdates: true,
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayConsumerRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayConsumerRequest"},
		},
	}
}

func TestGenerateOpsUpdate_SkipUnchanged(t *testing.T) {
	g := skipUnchangedTestGenerator("KonnectAIGateway")

	file, info, err := g.generateOpsUpdate("AIGatewayConsumer", skipUnchangedTestSchema(), skipUnchangedTestOpsConfig())
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.True(t, info.SkipUnchanged)
	assert.Equal(t, "GetGatewayID", info.ParentIDGetter)

	assert.Contains(t, file.Content, "g *syncGuard,")
	assert.Contains(t, file.Content, `sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"`)
	assert.Contains(t, file.Content, "payload := req")
	assert.Contains(t, file.Content, "err = upsertUnlessInSync(ctx, g, id, payload,")
	assert.Contains(t, file.Content, "func(ctx context.Context) (*sdkkonnectcomp.AIGatewayConsumer, error) {")
	assert.Contains(t, file.Content, "resp, err := sdk.GetAiGatewayConsumer(ctx, parentID, id)")
	assert.Contains(t, file.Content, "resp, err := sdk.UpdateAiGatewayConsumer(ctx, sdkkonnectops.UpdateAiGatewayConsumerRequest{")
	assert.Contains(t, file.Content, "return resp.AIGatewayConsumer, nil")
	assert.NotContains(t, file.Content, "_, err = sdk.UpdateAiGatewayConsumer(", "the unguarded call must not be emitted")
}

func TestGenerateOpsUpdate_SkipUnchangedEventGateway(t *testing.T) {
	g := skipUnchangedEventGatewayTestGenerator()
	schema := &parser.Schema{
		OperationID:        "create-event-gateway-listener",
		Tags:               []string{"Event Gateway Listeners"},
		SuccessResponseRef: "EventGatewayListener",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "Gateway"},
		},
		UpdateOperationID:        "update-event-gateway-listener",
		UpdateTags:               []string{"Event Gateway Listeners"},
		UpdatePathParams:         []string{"gatewayId", "eventGatewayListenerId"},
		UpdateSuccessResponseRef: "EventGatewayListener",
		GetOperationID:           "get-event-gateway-listener",
		GetTags:                  []string{"Event Gateway Listeners"},
		GetPathParams:            []string{"gatewayId", "eventGatewayListenerId"},
		GetSuccessResponseRef:    "EventGatewayListener",
	}
	opsConfig := &config.EntityOpsConfig{
		SkipUnchangedUpdates: true,
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateEventGatewayListenerRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateEventGatewayListenerRequest"},
		},
	}

	file, info, err := g.generateOpsUpdate("EventGatewayListener", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.True(t, info.SkipUnchanged)
	assert.Equal(t, "GetGatewayID", info.ParentIDGetter)
	assert.Equal(t, "KonnectEventGateway", info.SkipUnchangedParent)

	assert.Contains(t, file.Content, "g *syncGuard,")
	assert.Contains(t, file.Content, "err = upsertUnlessInSync(ctx, g, id, payload,")
	assert.Contains(t, file.Content, "resp, err := sdk.GetEventGatewayListener(ctx, parentID, id)")
	assert.Contains(t, file.Content, "resp, err := sdk.UpdateEventGatewayListener(ctx, sdkkonnectops.UpdateEventGatewayListenerRequest{")
	assert.NotContains(t, file.Content, "_, err = sdk.UpdateEventGatewayListener(", "the unguarded call must not be emitted")
}

func TestGenerateOpsUpdate_SkipUnchangedEventGatewayFullyWrapped(t *testing.T) {
	g := skipUnchangedEventGatewayTestGenerator()
	g.config.ReconcilerConfig["EventGatewayTLSTrustBundle"] = &config.ReconcilerConfig{
		IsRoot: new(false),
		ParentEntityGVK: &config.EntityGVKConfig{
			Kind: "KonnectEventGateway",
		},
	}
	schema := &parser.Schema{
		OperationID:        "create-event-gateway-tls-trust-bundle",
		Tags:               []string{"Event Gateway TLS Trust Bundles"},
		SuccessResponseRef: "TLSTrustBundle",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "Gateway"},
		},
		UpdateOperationID:        "update-event-gateway-tls-trust-bundle",
		UpdateTags:               []string{"Event Gateway TLS Trust Bundles"},
		UpdatePathParams:         []string{"gatewayId", "tlsTrustBundleId"},
		UpdateSuccessResponseRef: "TLSTrustBundle",
		GetOperationID:           "get-event-gateway-tls-trust-bundle",
		GetTags:                  []string{"Event Gateway TLS Trust Bundles"},
		GetPathParams:            []string{"gatewayId", "tlsTrustBundleId"},
		GetSuccessResponseRef:    "TLSTrustBundle",
	}
	opsConfig := &config.EntityOpsConfig{
		SkipUnchangedUpdates: true,
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateTLSTrustBundleRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/operations.UpdateEventGatewayTLSTrustBundleRequest"},
		},
	}

	file, info, err := g.generateOpsUpdate("EventGatewayTLSTrustBundle", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.True(t, info.SkipUnchanged)
	assert.Equal(t, "KonnectEventGateway", info.SkipUnchangedParent)
	assert.Contains(t, file.Content, "req.GatewayID = parentID")
	assert.Contains(t, file.Content, "req.TLSTrustBundleID = id")
	assert.Contains(t, file.Content, "payload := *req")
	assert.Contains(t, file.Content, "resp, err := sdk.UpdateEventGatewayTLSTrustBundle(ctx, *req)")
}

// skipUnchangedSingletonTestSchema returns the schema of the AI Gateway
// settings, a singleton without an ID: GET and PUT
// /v1/ai-gateways/{gatewayId}/settings.
func skipUnchangedSingletonTestSchema() *parser.Schema {
	return &parser.Schema{
		OperationID:        "update-ai-gateway-settings",
		Tags:               []string{"AI Gateway Settings"},
		SuccessResponseRef: "AIGatewaySettings",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "Gateway"},
		},
		UpdateOperationID:        "update-ai-gateway-settings",
		UpdateTags:               []string{"AI Gateway Settings"},
		UpdatePathParams:         []string{"gatewayId"},
		UpdateSuccessResponseRef: "AIGatewaySettings",
		ListOperationID:          "get-ai-gateway-settings",
		ListTags:                 []string{"AI Gateway Settings"},
		ListSuccessResponseRef:   "AIGatewaySettings",
	}
}

func skipUnchangedSingletonTestGenerator() *Generator {
	return NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1",
		APIGroupPackageAlias: "aiconfigurationv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"AIGatewaySetting": {
				IsRoot: new(false),
				ParentEntityGVK: &config.EntityGVKConfig{
					Kind: "KonnectAIGateway",
				},
			},
		},
	})
}

func skipUnchangedSingletonTestOpsConfig() *config.EntityOpsConfig {
	return &config.EntityOpsConfig{
		SkipUnchangedUpdates: true,
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewaySettingsRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewaySettingsRequest"},
		},
	}
}

func TestGenerateOpsUpdate_SkipUnchangedSingleton(t *testing.T) {
	g := skipUnchangedSingletonTestGenerator()

	file, info, err := g.generateOpsUpdate("AIGatewaySetting", skipUnchangedSingletonTestSchema(), skipUnchangedSingletonTestOpsConfig())
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.True(t, info.SkipUnchanged)
	assert.Equal(t, "GetGatewayID", info.ParentIDGetter)
	assert.Equal(t, "KonnectAIGateway", info.SkipUnchangedParent)

	assert.Contains(t, file.Content, "g *syncGuard,")
	assert.NotContains(t, file.Content, "id := obj.GetKonnectStatus().GetKonnectID()", "a singleton has no Konnect ID")
	assert.Contains(t, file.Content, `err = upsertUnlessInSync(ctx, g, "", payload,`)
	// The optional view parameter of the GET is passed as nil.
	assert.Contains(t, file.Content, "resp, err := sdk.GetAiGatewaySettings(ctx, parentID, nil)")
	assert.Contains(t, file.Content, "resp, err := sdk.UpdateAiGatewaySettings(ctx, parentID, *req)")
	assert.Contains(t, file.Content, "return resp.AIGatewaySettings, nil")
	assert.NotContains(t, file.Content, "_, err = sdk.UpdateAiGatewaySettings(", "the unguarded call must not be emitted")
}

func TestGenerateOpsDelete_RequireMatchingUID(t *testing.T) {
	g := skipUnchangedSingletonTestGenerator()
	schema := skipUnchangedSingletonTestSchema()
	opsConfig := skipUnchangedSingletonTestOpsConfig()
	opsConfig.Ops["delete"] = &config.OpConfig{AsPUT: true, RequireMatchingUID: true}

	file, _, err := g.generateOpsDelete("AIGatewaySetting", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	assert.Contains(t, file.Content, "sdk.GetAiGatewaySettings(ctx, parentID, nil)")
	assert.Contains(t, file.Content, "resp.AIGatewaySettings.Labels[KubernetesUIDLabelKey] != uid")

	schema.ListOperationID = ""
	_, err = g.generateOpsDeleteFuncBody("AIGatewaySetting", schema, opsConfig)
	require.ErrorContains(t, err, "ops.delete.requireMatchingUID requires a GET operation")
}

func TestGenerateOpsUpdate_SkipUnchangedSingletonValidation(t *testing.T) {
	testCases := []struct {
		name          string
		mutateSchema  func(*parser.Schema)
		mutateConfig  func(*config.EntityOpsConfig)
		expectedError string
	}{
		{
			name: "no GET operation",
			mutateSchema: func(s *parser.Schema) {
				s.ListOperationID = ""
				s.ListSuccessResponseRef = ""
			},
			expectedError: "requires a GET operation on its path",
		},
		{
			name: "GET and update return different schemas",
			mutateSchema: func(s *parser.Schema) {
				s.ListSuccessResponseRef = "AIGatewayEffectiveSettings"
			},
			expectedError: "requires the GET and update operations to return the same schema",
		},
		{
			name: "response status fields",
			mutateConfig: func(c *config.EntityOpsConfig) {
				c.ResponseStatusFields = []config.ResponseStatusFieldConfig{{StatusField: "Endpoint", RespPath: "Endpoint"}}
			},
			expectedError: "does not support ops.responseStatusFields",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			schema := skipUnchangedSingletonTestSchema()
			if tc.mutateSchema != nil {
				tc.mutateSchema(schema)
			}
			opsConfig := skipUnchangedSingletonTestOpsConfig()
			if tc.mutateConfig != nil {
				tc.mutateConfig(opsConfig)
			}
			_, _, err := skipUnchangedSingletonTestGenerator().generateOpsUpdate("AIGatewaySetting", schema, opsConfig)
			require.ErrorContains(t, err, tc.expectedError)
		})
	}
}

func TestSDKInterfaceMethodOptionalParams(t *testing.T) {
	testCases := []struct {
		name          string
		iface         string
		method        string
		fixed         int
		expected      int
		expectedError string
	}{
		{
			name:     "optional pointer parameter after the parent ID",
			iface:    "AIGatewaySettingsSDK",
			method:   "GetAiGatewaySettings",
			fixed:    1,
			expected: 1,
		},
		{
			name:     "no optional parameter",
			iface:    "AIGatewayConsumersSDK",
			method:   "GetAiGatewayConsumer",
			fixed:    2,
			expected: 0,
		},
		{
			name:          "non-pointer parameter",
			iface:         "AIGatewaySettingsSDK",
			method:        "UpdateAiGatewaySettings",
			fixed:         1,
			expectedError: "is not a pointer",
		},
		{
			name:          "unknown method",
			iface:         "AIGatewaySettingsSDK",
			method:        "DeleteAiGatewaySettings",
			fixed:         1,
			expectedError: "method DeleteAiGatewaySettings not found",
		},
		{
			name:          "unknown interface",
			iface:         "NoSuchSDK",
			method:        "GetAiGatewaySettings",
			fixed:         1,
			expectedError: `type "NoSuchSDK" not found`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			n, err := sdkInterfaceMethodOptionalParams(tc.iface, tc.method, tc.fixed)
			if tc.expectedError != "" {
				require.ErrorContains(t, err, tc.expectedError)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, n)
		})
	}
}

func TestGenerateOpsUpdate_WithoutSkipUnchanged(t *testing.T) {
	g := skipUnchangedTestGenerator("KonnectAIGateway")
	opsConfig := skipUnchangedTestOpsConfig()
	opsConfig.SkipUnchangedUpdates = false

	file, info, err := g.generateOpsUpdate("AIGatewayConsumer", skipUnchangedTestSchema(), opsConfig)
	require.NoError(t, err)
	assert.False(t, info.SkipUnchanged)
	assert.NotContains(t, file.Content, "syncGuard")
	assert.NotContains(t, file.Content, "upsertUnlessInSync")
	assert.Contains(t, file.Content, "_, err = sdk.UpdateAiGatewayConsumer(")
}

func TestGenerateOpsUpdate_SkipUnchangedValidation(t *testing.T) {
	testCases := []struct {
		name          string
		parent        string
		mutateSchema  func(*parser.Schema)
		mutateConfig  func(*config.EntityOpsConfig)
		expectedError string
	}{
		{
			name:          "parent without an expected config version",
			parent:        "KonnectConfigStore",
			expectedError: "requires a single KonnectAIGateway or KonnectEventGateway parent",
		},
		{
			name:   "no GET operation",
			parent: "KonnectAIGateway",
			mutateSchema: func(s *parser.Schema) {
				s.GetOperationID = ""
				s.GetPathParams = nil
			},
			expectedError: "requires a GET operation keyed by parent and entity ID",
		},
		{
			name:   "GET and update return different schemas",
			parent: "KonnectAIGateway",
			mutateSchema: func(s *parser.Schema) {
				s.GetSuccessResponseRef = "AIGatewayConsumerWithSecrets"
			},
			expectedError: "requires the GET and update operations to return the same schema",
		},
		{
			name:   "response status fields",
			parent: "KonnectAIGateway",
			mutateConfig: func(c *config.EntityOpsConfig) {
				c.ResponseStatusFields = []config.ResponseStatusFieldConfig{{StatusField: "Endpoint", RespPath: "Endpoint"}}
			},
			expectedError: "does not support ops.responseStatusFields",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			schema := skipUnchangedTestSchema()
			if tc.mutateSchema != nil {
				tc.mutateSchema(schema)
			}
			opsConfig := skipUnchangedTestOpsConfig()
			if tc.mutateConfig != nil {
				tc.mutateConfig(opsConfig)
			}
			_, _, err := skipUnchangedTestGenerator(tc.parent).generateOpsUpdate("AIGatewayConsumer", schema, opsConfig)
			require.ErrorContains(t, err, tc.expectedError)
		})
	}
}

func TestGenerateOpsUpdateDispatcher_SkipUnchanged(t *testing.T) {
	infos := []*OpsUpdateFileInfo{
		{
			Entity:              "AIGatewayConsumer",
			APIAlias:            "aiconfigurationv1alpha1",
			APIPackagePath:      "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1",
			SDKGetter:           "GetAIGatewayConsumersSDK",
			NeedsClient:         true,
			SkipUnchanged:       true,
			ParentIDGetter:      "GetGatewayID",
			SkipUnchangedParent: "KonnectAIGateway",
		},
		{
			Entity:         "Portal",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			SDKGetter:      "GetPortalsSDK",
		},
		{
			Entity:              "EventGatewayListener",
			APIAlias:            "configurationv1alpha1",
			APIPackagePath:      "github.com/kong/kong-operator/v2/api/configuration/v1alpha1",
			SDKGetter:           "GetEventGatewayListenersSDK",
			SkipUnchanged:       true,
			ParentIDGetter:      "GetGatewayID",
			SkipUnchangedParent: "KonnectEventGateway",
		},
	}

	file, err := GenerateOpsUpdateDispatcher(infos)
	require.NoError(t, err)

	assert.Contains(t, file.Content, "g *syncGuard,")
	assert.Contains(t, file.Content, "return updateAIGatewayConsumer(ctx, cl, sdk.GetAIGatewayConsumersSDK(), g, ent)")
	assert.Contains(t, file.Content, "return updatePortal(ctx, sdk.GetPortalsSDK(), ent)")
	assert.Contains(t, file.Content, "func generatedAIGatewaySyncScope(e any) (string, bool) {")
	assert.Contains(t, file.Content, "return e.(*aiconfigurationv1alpha1.AIGatewayConsumer).GetGatewayID(), true")
	assert.Contains(t, file.Content, "func generatedEventGatewaySyncScope(e any) (string, bool) {")
	assert.Contains(t, file.Content, "return e.(*configurationv1alpha1.EventGatewayListener).GetGatewayID(), true")
	assert.NotContains(t, file.Content, "e.(*konnectv1alpha1.Portal)", "only guarded entities have a sync scope")
}
