package generator

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

func freeformPaths(fields []sdkOpsFreeformKeyField) [][]string {
	paths := make([][]string, 0, len(fields))
	for _, f := range fields {
		paths = append(paths, f.Path)
	}
	return paths
}

// TestCollectSDKOpsFreeformKeyFields_UnionLookalike pins the protection of plain
// objects that look like a discriminated-union wrapper to the generated union
// flattening: {"type": "claim", "claim": [...]} must not be collapsed to the
// bare claim array.
func TestCollectSDKOpsFreeformKeyFields_UnionLookalike(t *testing.T) {
	t.Parallel()

	sources := func(extra ...*parser.Property) *parser.Property {
		return &parser.Property{
			Name: "sources",
			Type: "array",
			Items: &parser.Property{
				Type: "object",
				Properties: append([]*parser.Property{
					{Name: "type", Type: "string", Enum: []any{"act_chain", "claim", "client_id"}},
					{Name: "claim", Type: "array", Items: &parser.Property{Type: "string"}},
					{Name: "max_depth", Type: "integer"},
				}, extra...),
			},
		}
	}

	tests := []struct {
		name   string
		cfg    Config
		schema *parser.Schema
		want   [][]string
	}{
		{
			name: "sibling named by a discriminator enum value is protected",
			schema: &parser.Schema{Properties: []*parser.Property{
				{Name: "actors", Type: "object", Properties: []*parser.Property{sources()}},
			}},
			want: [][]string{{"actors", "sources", "[]", "claim"}},
		},
		{
			name: "protected with an explicit discriminator list that names the key",
			cfg:  Config{SDKUnionDiscriminators: []string{"type", "op"}},
			schema: &parser.Schema{Properties: []*parser.Property{
				{Name: "actors", Type: "object", Properties: []*parser.Property{sources()}},
			}},
			want: [][]string{{"actors", "sources", "[]", "claim"}},
		},
		{
			name: "not protected when the discriminator key isn't one the group lists",
			cfg:  Config{SDKUnionDiscriminators: []string{"op"}},
			schema: &parser.Schema{Properties: []*parser.Property{
				{Name: "actors", Type: "object", Properties: []*parser.Property{sources()}},
			}},
		},
		{
			name: "no sibling named by an enum value",
			schema: &parser.Schema{Properties: []*parser.Property{
				{Name: "source", Type: "object", Properties: []*parser.Property{
					{Name: "type", Type: "string", Enum: []any{"a", "b"}},
					{Name: "claim", Type: "array", Items: &parser.Property{Type: "string"}},
				}},
			}},
		},
		{
			name: "a discriminator without an enum is not a lookalike",
			schema: &parser.Schema{Properties: []*parser.Property{
				{Name: "source", Type: "object", Properties: []*parser.Property{
					{Name: "type", Type: "string"},
					{Name: "claim", Type: "array", Items: &parser.Property{Type: "string"}},
				}},
			}},
		},
		{
			name: "a oneOf union is left to the flattening",
			schema: &parser.Schema{Properties: []*parser.Property{
				{
					Name: "source",
					Type: "object",
					Properties: []*parser.Property{
						{Name: "type", Type: "string", Enum: []any{"claim"}},
						{Name: "claim", Type: "array", Items: &parser.Property{Type: "string"}},
					},
					OneOf: []*parser.Property{{RefName: "A"}, {RefName: "B"}},
				},
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := tt.cfg
			cfg.APIVersion = "v1alpha1"
			g := NewGenerator(cfg)
			got := freeformPaths(g.collectSDKOpsFreeformKeyFields("Entity", tt.schema))
			if tt.want == nil {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, tt.want, got)
		})
	}
}
