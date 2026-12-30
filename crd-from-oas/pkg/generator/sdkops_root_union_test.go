package generator

import (
	"go/format"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

func TestGenerateSDKOps_RootUnionUsesDiscriminatorJSONNames(t *testing.T) {
	t.Parallel()

	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
	})

	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{
				RefName: "EventGatewayTLSListenerPolicy",
				Properties: []*parser.Property{
					{Name: "enabled", Type: "boolean"},
					{
						Name: "config",
						Type: "object",
						Properties: []*parser.Property{
							{Name: "allow_plaintext", Type: "boolean"},
						},
					},
				},
			},
			{
				RefName: "ForwardToVirtualClusterPolicy",
				Properties: []*parser.Property{
					{Name: "enabled", Type: "boolean"},
				},
			},
		},
		DiscriminatorMapping: map[string]string{
			"tls_server":                 "EventGatewayTLSListenerPolicy",
			"forward_to_virtual_cluster": "ForwardToVirtualClusterPolicy",
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/operations.CreateEventGatewayListenerPolicyRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/operations.UpdateEventGatewayListenerPolicyRequest"},
		},
	}

	content, err := g.generateSDKOps("EventGatewayListenerPolicy", schema, opsConfig)
	require.NoError(t, err)

	_, err = format.Source([]byte(content))
	require.NoError(t, err)

	assert.Contains(t, content, `selected = payload["tls_server"]`)
	assert.Contains(t, content, `selected = payload["forward_to_virtual_cluster"]`)
	assert.Contains(t, content, `"tls_server",`)
	assert.Contains(t, content, `"forward_to_virtual_cluster",`)
	assert.Contains(t, content, `withType["type"] = typeValue`)
	assert.NotContains(t, content, `len(selectedMap)+1`)
	assert.Contains(t, content, `var body sdkkonnectcomp.EventGatewayListenerPolicyUpdate`)
	assert.Contains(t, content, `failed to unmarshal into EventGatewayListenerPolicyUpdate`)
	assert.Contains(t, content, `failed to unmarshal into EventGatewayTLSListenerPolicy`)
	assert.NotContains(t, content, `payload["eventgatewaytlslisten"]`)
	assert.NotContains(t, content, `payload["forwardtovirtualclust"]`)
}

func TestGenerateSDKOps_RootUnionFlattensVariantUnionPaths(t *testing.T) {
	// Root-union entities select the variant payload before flattening, and
	// their union paths are stored with the variant's JSON name as the first
	// segment. The flatten call must therefore strip the variant prefix via
	// flattenSDKUnionsUnder. Free-form subtrees (labels) are not listed.
	g := NewGenerator(Config{APIVersion: "v1alpha1"})

	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{
				RefName: "EventGatewayTLSListenerPolicy",
				Properties: []*parser.Property{
					{Name: "enabled", Type: "boolean"},
					{
						Name: "labels",
						Type: "object",
						AdditionalProperties: &parser.Property{
							Type: "object",
						},
					},
					{
						Name: "auth",
						Type: "object",
						OneOf: []*parser.Property{
							{Name: "Variant", Type: "object", Properties: []*parser.Property{{Name: "token", Type: "string"}}},
						},
					},
				},
			},
			{
				RefName: "ForwardToVirtualClusterPolicy",
				Properties: []*parser.Property{
					{Name: "enabled", Type: "boolean"},
				},
			},
		},
		DiscriminatorMapping: map[string]string{
			"tls_server":                 "EventGatewayTLSListenerPolicy",
			"forward_to_virtual_cluster": "ForwardToVirtualClusterPolicy",
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/operations.CreateEventGatewayListenerPolicyRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/operations.UpdateEventGatewayListenerPolicyRequest"},
		},
	}

	content, err := g.generateSDKOps("EventGatewayListenerPolicy", schema, opsConfig)
	require.NoError(t, err)
	_, err = format.Source([]byte(content))
	require.NoError(t, err)

	assert.Contains(t, content, `selected = flattenSDKUnionsUnder(selected, EventGatewayListenerPolicySDKOpsUnionFlattenFields, variantJSON)`)
	assert.Contains(t, content, `variantJSON = "tls_server"`)
	assert.Contains(t, content, "var EventGatewayListenerPolicySDKOpsUnionFlattenFields = []sdkOpsUnionFlattenField{\n\t{\n\t\tPath: []string{\n\t\t\t\"tls_server\",\n\t\t\t\"auth\",\n\t\t},\n\t\tDiscriminator: \"type\",\n\t},\n}")
}

func TestFlattenSDKUnionsHelper_FlattensNonObjectMembers(t *testing.T) {
	t.Parallel()

	assert.Contains(t, flattenSDKUnionsHelper, `if len(x) == 2 {`)
	assert.Contains(t, flattenSDKUnionsHelper, `return member, true`)
	assert.Contains(t, flattenSDKUnionsHelper, `func flattenSDKUnion(x map[string]any, discriminator string) (any, bool) {`)
	assert.NotContains(t, flattenSDKUnionsHelper, `nestedSDKUnionMember`, "no union guessing from the value shape")
}

func TestRootUnionUpdateVariantTypeName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		createVariantType string
		updateMemberTypes map[string]struct{}
		want              string
	}{
		{
			name:              "update union reuses create variant type",
			createVariantType: "AIGatewayAuthStrategyKeyAuth",
			updateMemberTypes: map[string]struct{}{
				"AIGatewayAuthStrategyKeyAuth":       {},
				"AIGatewayAuthStrategyOpenIDConnect": {},
			},
			want: "AIGatewayAuthStrategyKeyAuth",
		},
		{
			name:              "update union declares dedicated update variant type",
			createVariantType: "CreateAIGatewayCustomPolicyInstalledRequest",
			updateMemberTypes: map[string]struct{}{
				"UpdateAIGatewayCustomPolicyInstalledRequest": {},
				"UpdateAIGatewayCustomPolicyStreamingRequest": {},
			},
			want: "UpdateAIGatewayCustomPolicyInstalledRequest",
		},
		{
			name:              "no matching update member falls back to create variant type",
			createVariantType: "CreateFooBarRequest",
			updateMemberTypes: map[string]struct{}{
				"SomethingElse": {},
			},
			want: "CreateFooBarRequest",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, rootUnionUpdateVariantTypeName(tt.createVariantType, tt.updateMemberTypes))
		})
	}
}

func TestGenerateSDKOps_RootUnionUsesDedicatedUpdateVariantTypes(t *testing.T) {
	t.Parallel()

	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
	})

	variantProps := func(extra ...*parser.Property) []*parser.Property {
		return append([]*parser.Property{
			{Name: "name", Type: "string"},
			{Name: "type", Type: "string"},
			{Name: "display_name", Type: "string"},
			{Name: "schema", Type: "string"},
		}, extra...)
	}
	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{
				RefName:    "CreateAIGatewayCustomPolicyInstalledRequest",
				Properties: variantProps(),
			},
			{
				RefName:    "CreateAIGatewayCustomPolicyStreamingRequest",
				Properties: variantProps(&parser.Property{Name: "handler", Type: "string"}),
			},
		},
		DiscriminatorMapping: map[string]string{
			"installed": "CreateAIGatewayCustomPolicyInstalledRequest",
			"streaming": "CreateAIGatewayCustomPolicyStreamingRequest",
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayCustomPolicyRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayCustomPolicyRequest"},
		},
	}

	content, err := g.generateSDKOps("AIGatewayCustomPolicy", schema, opsConfig)
	require.NoError(t, err)

	_, err = format.Source([]byte(content))
	require.NoError(t, err)

	assert.Contains(t, content, `var member sdkkonnectcomp.CreateAIGatewayCustomPolicyInstalledRequest`)
	assert.Contains(t, content, `target := sdkkonnectcomp.CreateCreateAIGatewayCustomPolicyRequestInstalled(member)`)
	assert.Contains(t, content, `var member sdkkonnectcomp.UpdateAIGatewayCustomPolicyInstalledRequest`)
	assert.Contains(t, content, `var member sdkkonnectcomp.UpdateAIGatewayCustomPolicyStreamingRequest`)
	assert.Contains(t, content, `target := sdkkonnectcomp.CreateUpdateAIGatewayCustomPolicyRequestInstalled(member)`)
	assert.Contains(t, content, `target := sdkkonnectcomp.CreateUpdateAIGatewayCustomPolicyRequestStreaming(member)`)
}
