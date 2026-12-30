package generator

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

func TestEmitDiscriminatedUnionCode_UnionMemberRules(t *testing.T) {
	variants := []unionVariant{
		{discValue: "sasl_plain", fieldName: "SaslPlain", goTypeName: "SaslPlain", requiresMember: true},
		{discValue: "anonymous", fieldName: "Anonymous", goTypeName: "Anonymous"},
	}

	on := emitDiscriminatedUnionCode("Auth", "auth", "type", variants, config.ValidationConfig{UnionMemberRules: true})
	assert.Contains(t, on, `+kubebuilder:validation:XValidation:rule="self.type == 'saslPlain' ? has(self.saslPlain) : !has(self.saslPlain)",message="saslPlain must be set when type is saslPlain, and only then"`,
		"a member with required fields must be set")
	assert.Contains(t, on, `+kubebuilder:validation:XValidation:rule="!has(self.anonymous) || self.type == 'anonymous'",message="anonymous must be set only when type is anonymous"`,
		"a member without required fields may be left out")

	off := emitDiscriminatedUnionCode("Auth", "auth", "type", variants, config.ValidationConfig{})
	assert.NotContains(t, off, "XValidation", "not opted in")

	listed := emitDiscriminatedUnionCode("EncryptionKey", "key", "type", variants, config.ValidationConfig{})
	assert.Contains(t, listed, `rule="self.type == 'anonymous' ? has(self.anonymous) : !has(self.anonymous)"`,
		"the types listed in shouldEmitTypeMatchCEL keep their rules")
}

func TestUnionMemberHasRequiredFields(t *testing.T) {
	g := NewGenerator(Config{})
	g.parsed = &parser.ParsedSpec{Schemas: map[string]*parser.Schema{
		"WithRequired":  {Required: []string{"type", "username"}},
		"OnlyType":      {Required: []string{"type"}},
		"RequiredProps": {Properties: []*parser.Property{{Name: "op", Required: true}, {Name: "key", Required: true}}},
		"PathsArray":    {Type: "array"},
		"Expression":    {Type: "string"},
		"EmptyObject":   {Type: "object"},
	}}
	assert.True(t, g.unionMemberHasRequiredFields("PathsArray", nil, "type"), "an array member is the value itself")
	assert.True(t, g.unionMemberHasRequiredFields("Expression", nil, "type"), "a string member is the value itself")
	assert.False(t, g.unionMemberHasRequiredFields("EmptyObject", nil, "type"))
	assert.True(t, g.unionMemberHasRequiredFields("", &parser.Property{Type: "string"}, "type"))
	assert.True(t, g.unionMemberHasRequiredFields("WithRequired", nil, "type"))
	assert.False(t, g.unionMemberHasRequiredFields("OnlyType", nil, "type"), "the discriminator doesn't count")
	assert.True(t, g.unionMemberHasRequiredFields("RequiredProps", nil, "op"))
	assert.False(t, g.unionMemberHasRequiredFields("", &parser.Property{Properties: []*parser.Property{{Name: "type", Required: true}}}, ""),
		"the discriminator defaults to type")
	assert.True(t, g.unionMemberHasRequiredFields("", &parser.Property{Properties: []*parser.Property{{Name: "phrase", Required: true}}}, "type"))
}

func TestCollectSDKOpsUnionFlattenFields(t *testing.T) {
	union := func(name, discriminator string, variants ...*parser.Property) *parser.Property {
		return &parser.Property{Name: name, Type: "object", Discriminator: discriminator, OneOf: variants}
	}
	object := func(name string, props ...*parser.Property) *parser.Property {
		return &parser.Property{Name: name, Type: "object", Properties: props}
	}
	str := func(name string) *parser.Property { return &parser.Property{Name: name, Type: "string"} }
	portUnion := func() *parser.Property {
		return union("port", "", &parser.Property{Name: "Variant", Type: "integer"}, &parser.Property{Name: "Variant", Type: "string"})
	}

	schema := &parser.Schema{
		Properties: []*parser.Property{
			// A union whose member holds a nested union.
			union("auth", "auth_method",
				object("AuthToken", str("token")),
				object("AuthAWS", str("region"), portUnion()),
			),
			// A string whose value may name a sibling: plain data, not listed.
			str("display_name"),
			object("config", str("issuer"), object("session", str("strategy"), object("client", str("secrets")))),
			// Unions in array items and in map values.
			{Name: "rules", Type: "array", Items: object("items", union("resource_names", "", str("stat"), str("dynam")))},
			{Name: "backends", Type: "object", AdditionalProperties: object("value", portUnion())},
			// Free-form and read-only properties are never walked.
			{Name: "headers", Type: "object"},
			{Name: "status", ReadOnly: true, Type: "object", Properties: []*parser.Property{portUnion()}},
			// A flattened arm: the member value is the arm's only property.
			union("acls", "", object("AllowArm", object("allow", portUnion()))),
		},
	}

	got := NewGenerator(Config{}).collectSDKOpsUnionFlattenFields(schema)
	assert.Equal(t, []sdkOpsUnionFlattenField{
		{Path: []string{"acls"}, Discriminator: "type"},
		{Path: []string{"acls", "{}", "allow", "port"}, Discriminator: "type"},
		{Path: []string{"acls", "{}", "port"}, Discriminator: "type"},
		{Path: []string{"auth"}, Discriminator: "authMethod"},
		{Path: []string{"auth", "{}", "port"}, Discriminator: "type"},
		{Path: []string{"backends", "{}", "port"}, Discriminator: "type"},
		{Path: []string{"rules", "[]", "resource_names"}, Discriminator: "type"},
	}, got)

	root := &parser.Schema{
		OneOf: []*parser.Property{
			object("ModelProviderOpenAI", union("auth", "type", object("Key", str("key")))),
		},
		DiscriminatorMapping: map[string]string{"openai": "ModelProviderOpenAI"},
	}
	assert.Equal(t, []sdkOpsUnionFlattenField{
		{Path: []string{"openai", "auth"}, Discriminator: "type"},
	}, NewGenerator(Config{}).collectSDKOpsUnionFlattenFields(root),
		"root-union variant paths are prefixed with the variant's JSON name; the root union isn't listed")
}

func TestGenerateCommonTypes_FlattensOnlyListedUnions(t *testing.T) {
	out, err := NewGenerator(Config{APIVersion: "v1alpha1"}).generateCommonTypes(nil)
	require.NoError(t, err)
	assert.Contains(t, out, "func flattenSDKUnions(v any, fields []sdkOpsUnionFlattenField) any {")
	assert.Contains(t, out, "func flattenSDKUnionsUnder(v any, fields []sdkOpsUnionFlattenField, variant string) any {")
	assert.NotContains(t, out, "for key := range object {", "no union guessing from any key")
}
