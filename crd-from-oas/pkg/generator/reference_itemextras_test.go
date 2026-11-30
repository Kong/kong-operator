package generator

import (
	"go/format"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

// modelDatastoreRefParsedSpec builds a fixture matching the AI Gateway OAS:
// the policy's datastores hold {name} items, and the model's (on the shared
// AIGatewayModelAPI schema) hold {name, purpose} items.
func modelDatastoreRefParsedSpec() *parser.ParsedSpec {
	parsed := datastoreRefParsedSpec()
	parsed.Schemas["AIGatewayModelDatastoreRef"] = &parser.Schema{Properties: []*parser.Property{
		{Name: "name", Type: "string", Required: true},
		{
			Name:        "purpose",
			Type:        "string",
			Description: "The model feature that uses the datastore.",
			Enum:        []any{"semantic-balancer", "session-affinity"},
			Default:     "semantic-balancer",
		},
	}}
	parsed.Schemas["AIGatewayModelAPI"] = &parser.Schema{Properties: []*parser.Property{{
		Name:  "datastores",
		Type:  "array",
		Items: &parser.Property{Type: "object", RefName: "AIGatewayModelDatastoreRef"},
	}}}
	return parsed
}

// modelDatastoreReferences configures the model's datastores with their own
// ref struct, since its items carry a purpose the policy's don't.
func modelDatastoreReferences() map[string][]config.ReferenceConfig {
	refs := datastoreReferences()
	refs["AIGatewayModel"][0].RefTypeName = "AIGatewayModelDatastoreNamespacedRef"
	return refs
}

// TestRefFieldTarget_ItemExtraProps verifies an item object's properties other
// than the resolvesTo one are recorded on the leaf, while a {name}-only item
// records none.
func TestRefFieldTarget_ItemExtraProps(t *testing.T) {
	parsed := modelDatastoreRefParsedSpec()
	refs := modelDatastoreReferences()
	g := newTestGeneratorWithParsed(t, parsed, refs)

	_, _, goPath, err := g.refFieldTarget("AIGatewayModel", refs["AIGatewayModel"][0])
	require.NoError(t, err)
	leaf := goPath[len(goPath)-1]
	require.Equal(t, "name", leaf.ItemObjectKey)
	require.Equal(t, "AIGatewayModelDatastoreRef", leaf.ItemSchemaName)
	require.Len(t, leaf.ItemExtraProps, 1)
	require.Equal(t, "purpose", leaf.ItemExtraProps[0].Name)

	_, _, goPath, err = g.refFieldTarget("AIGatewayPolicy", refs["AIGatewayPolicy"][0])
	require.NoError(t, err)
	require.Equal(t, "name", goPath[len(goPath)-1].ItemObjectKey)
	require.Empty(t, goPath[len(goPath)-1].ItemExtraProps)
}

// TestRefFieldTarget_ItemExtraPropsUnsupported verifies item properties the
// injection can't copy are rejected.
func TestRefFieldTarget_ItemExtraPropsUnsupported(t *testing.T) {
	tests := []struct {
		name    string
		prop    *parser.Property
		wantErr string
	}{
		{
			name:    "object",
			prop:    &parser.Property{Name: "options", Type: "object", Properties: []*parser.Property{{Name: "a", Type: "string"}}},
			wantErr: `item property "options": type "object" is not supported`,
		},
		{
			name:    "boolean",
			prop:    &parser.Property{Name: "enabled", Type: "boolean"},
			wantErr: `item property "enabled": type "boolean" is not supported`,
		},
		{
			name:    "schema reference",
			prop:    &parser.Property{Name: "mode", Type: "string", RefName: "Mode"},
			wantErr: `item property "mode": only inline scalar properties are supported`,
		},
		{
			name:    "ref struct field collision",
			prop:    &parser.Property{Name: "namespace", Type: "string"},
			wantErr: `item property "namespace": collides with the ref struct's own Namespace field`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parsed := modelDatastoreRefParsedSpec()
			item := parsed.Schemas["AIGatewayModelDatastoreRef"]
			item.Properties = append(item.Properties, tc.prop)
			refs := modelDatastoreReferences()
			g := newTestGeneratorWithParsed(t, parsed, refs)

			_, _, _, err := g.refFieldTarget("AIGatewayModel", refs["AIGatewayModel"][0])
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestValidateReferences_ItemObjectsInsideArray verifies a reference list of
// item objects inside the elements of an enclosing array is rejected, whose
// injection doesn't keep the item shape nor copy the item's other properties.
func TestValidateReferences_ItemObjectsInsideArray(t *testing.T) {
	parsed := modelDatastoreRefParsedSpec()
	parsed.Schemas["AIGatewayModelAPI"].Properties = []*parser.Property{{
		Name:  "targets",
		Type:  "array",
		Items: &parser.Property{Type: "object", RefName: "AIGatewayTarget"},
	}}
	parsed.Schemas["AIGatewayTarget"] = &parser.Schema{Properties: []*parser.Property{{
		Name:  "datastores",
		Type:  "array",
		Items: &parser.Property{Type: "object", RefName: "AIGatewayModelDatastoreRef"},
	}}}
	ref := config.ReferenceConfig{
		Path:        "spec.apiSpec.api.targets.datastores",
		Kinds:       []string{"AIGatewayDatastore"},
		ResolvesTo:  "name",
		RefTypeName: "AIGatewayModelDatastoreNamespacedRef",
	}
	g := newTestGeneratorWithParsed(t, parsed, map[string][]config.ReferenceConfig{"AIGatewayModel": {ref}})

	require.ErrorContains(t, g.validateReferences(parsed), "an array of reference item objects inside an array of objects is not supported")
}

// TestGenerateReferencesFile_ItemExtraFields verifies the ref struct of a
// reference whose items carry extra properties gets them as fields, with the
// schema field markers, while a ref struct for {name} items is unchanged.
func TestGenerateReferencesFile_ItemExtraFields(t *testing.T) {
	g := newTestGeneratorWithParsed(t, modelDatastoreRefParsedSpec(), modelDatastoreReferences())

	out, err := g.GenerateReferencesFile()
	require.NoError(t, err)
	_, err = format.Source([]byte(out))
	require.NoError(t, err)

	_, modelRef, ok := strings.Cut(out, "type AIGatewayModelDatastoreNamespacedRef struct {")
	require.True(t, ok)
	modelRef, _, _ = strings.Cut(modelRef, "\n}\n")
	require.Contains(t, modelRef, "// The model feature that uses the datastore.")
	require.Contains(t, modelRef, "// +kubebuilder:validation:Enum=semantic-balancer;session-affinity")
	require.Contains(t, modelRef, "Purpose string `json:\"purpose,omitzero\"`")

	_, policyRef, ok := strings.Cut(out, "type AIGatewayDatastoreNamespacedRef struct {")
	require.True(t, ok)
	policyRef, _, _ = strings.Cut(policyRef, "\n}\n")
	require.NotContains(t, policyRef, "Purpose")
}

// TestGenerateReferencesFile_SharedRefTypeItemsDiffer verifies references
// sharing a ref struct must carry the same item properties.
func TestGenerateReferencesFile_SharedRefTypeItemsDiffer(t *testing.T) {
	// Both references share AIGatewayDatastoreNamespacedRef, but only the
	// model's items carry a purpose.
	g := newTestGeneratorWithParsed(t, modelDatastoreRefParsedSpec(), datastoreReferences())

	_, err := g.GenerateReferencesFile()
	require.ErrorContains(t, err, "ref struct AIGatewayDatastoreNamespacedRef is shared by references")
	require.ErrorContains(t, err, "give one of them a distinct refTypeName")
}

// TestGenerateSDKOps_ItemExtraFieldsCopied verifies each reference's item
// extra fields are copied next to its resolved value in the SDK payload, for
// both a top-level and a nested reference, and that a {name}-only reference
// keeps its plain wrapping.
func TestGenerateSDKOps_ItemExtraFieldsCopied(t *testing.T) {
	parsed := modelDatastoreRefParsedSpec()
	// The policy's datastores carry a purpose too, to cover the top-level
	// injection.
	parsed.RequestBodies["AIGatewayPolicy"] = &parser.Schema{Properties: []*parser.Property{
		parsed.Schemas["AIGatewayModelAPI"].Properties[0],
	}}
	refs := modelDatastoreReferences()
	refs["AIGatewayPolicy"][0].RefTypeName = "AIGatewayModelDatastoreNamespacedRef"
	g := newTestGeneratorWithParsed(t, parsed, refs)
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayModelRequest"},
		},
	}

	modelContent, err := g.generateSDKOps("AIGatewayModel", parsed.RequestBodies["AIGatewayModel"], opsConfig)
	require.NoError(t, err)
	_, err = format.Source([]byte(modelContent))
	require.NoError(t, err)
	require.Contains(t, modelContent, "func RefsAtAIGatewayModelAPIDatastores(obj *AIGatewayModel) []AIGatewayModelDatastoreNamespacedRef")
	require.Contains(t, modelContent, "refsAPIDatastores := RefsAtAIGatewayModelAPIDatastores(obj)")
	require.Contains(t, modelContent, `item := map[string]any{"name": v}`)
	require.Contains(t, modelContent, "if refsAPIDatastores[i].Purpose != \"\" {\n\t\t\t\titem[\"purpose\"] = refsAPIDatastores[i].Purpose\n\t\t\t}")
	require.Contains(t, modelContent, `api["datastores"] = wrappedAPIDatastores`)

	policyContent, err := g.generateSDKOps("AIGatewayPolicy", parsed.RequestBodies["AIGatewayPolicy"], opsConfig)
	require.NoError(t, err)
	_, err = format.Source([]byte(policyContent))
	require.NoError(t, err)
	require.Contains(t, policyContent, "refsDatastores := obj.Spec.APISpec.Datastores")
	require.Contains(t, policyContent, "if refsDatastores[i].Purpose != \"\" {\n\t\t\titem[\"purpose\"] = refsDatastores[i].Purpose\n\t\t}")
	require.Contains(t, policyContent, `payload["datastores"] = wrappedDatastores`)

	// A {name}-only reference keeps its plain wrapping.
	parsed = datastoreRefParsedSpec()
	g = newTestGeneratorWithParsed(t, parsed, datastoreReferences())
	modelContent, err = g.generateSDKOps("AIGatewayModel", parsed.RequestBodies["AIGatewayModel"], opsConfig)
	require.NoError(t, err)
	require.Contains(t, modelContent, `wrappedAPIDatastores = append(wrappedAPIDatastores, map[string]string{"name": v})`)
	require.NotContains(t, modelContent, "refsAPIDatastores")
}
