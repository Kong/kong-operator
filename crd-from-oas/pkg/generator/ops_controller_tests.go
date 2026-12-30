package generator

import (
	"fmt"
	"strings"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

type opsControllerTestField struct {
	FieldName string
	TestValue string
}

type opsControllerRootUnionFixture struct {
	UnionTypeName   string
	TypeConstName   string
	VariantField    string
	VariantTypeName string
	VariantValue    string
	// ExtraSeedObjects are Go expressions (each yielding a client.Object) for
	// objects the fixture's fake client must have pre-seeded — e.g. a
	// "programmed" CR that VariantValue holds a resolvable reference to.
	ExtraSeedObjects []string
	// ExpectedPayloadCheck, when set, is a Go block emitted into the generated
	// create test that asserts the converted request against a hand-written
	// Konnect payload. The mock expectation the test otherwise uses is built by
	// calling the very conversion function under test, so on its own it cannot
	// catch a payload defect — only a conversion error. Set this for variants
	// whose payload shape is easy to get wrong (nested discriminated unions,
	// bool enums, snake_cased member keys) and would otherwise pass unchecked.
	// The block may use the local `expectedRequest` and must import encoding/json.
	ExpectedPayloadCheck string
}

// opsControllerInjectIntoCheck describes an additive (InjectInto) reference
// whose resolution the generated create test asserts: the seeded referenced
// object's Konnect name must be sent under TargetKey, and the reference's own
// key must not reach Konnect.
type opsControllerInjectIntoCheck struct {
	// Kind is the referenced kind.
	Kind string
	// RefName is the name of the seeded referenced object.
	RefName string
	// TargetKey is the SDK payload key the resolved value is injected into.
	TargetKey string
	// KonnectGetter returns the referenced object's value the reference
	// resolves to: "GetKonnectName" or "GetKonnectID" (see resolvesTo).
	KonnectGetter string
}

type opsControllerCreateTestData struct {
	*opsCreateFuncData

	MockConstructorName string
	ResponseType        string
}

type opsControllerUpdateTestData struct {
	*opsUpdateFuncData

	MockConstructorName string
	ResponseType        string
}

type opsControllerDeleteTestData struct {
	*opsDeleteFuncData

	MockConstructorName string
	ResponseType        string
}

type opsControllerTestFileData struct {
	Entity                string
	FixtureName           string
	APIAlias              string
	APIPackagePath        string
	FixtureFields         []opsControllerTestField
	RootUnion             *opsControllerRootUnionFixture
	Create                *opsControllerCreateTestData
	Update                *opsControllerUpdateTestData
	Delete                *opsControllerDeleteTestData
	NeedsFakeClient       bool
	NeedsComponentsImport bool
	// SupportsMirror is true when the entity opted into Origin+Mirror. The
	// generated Spec.APISpec field is then a pointer, so the fixture literal
	// must take its address instead of embedding a value.
	SupportsMirror bool
	// ExtraSeedObjects mirrors RootUnion.ExtraSeedObjects, hoisted to the
	// top level for template convenience.
	ExtraSeedObjects []string
	// InjectIntoChecks lists the additive references whose injection the
	// create test asserts.
	InjectIntoChecks []opsControllerInjectIntoCheck
	// AssertsInjectInto is true when the create test asserts InjectIntoChecks:
	// there is a create op resolving references through the client.
	AssertsInjectInto bool
	// NeedsJSON is true when the generated file needs encoding/json, either for
	// the InjectInto assertions or for the root union's ExpectedPayloadCheck.
	NeedsJSON bool
}

func (g *Generator) generateEntityOpsTestFile(
	entityName string,
	schema *parser.Schema,
	opsConfig *config.EntityOpsConfig,
) (*GeneratedFile, error) {
	createData, err := g.generateOpsCreateFuncBody(entityName, schema, opsConfig)
	if err != nil {
		return nil, fmt.Errorf("failed create test data for %s: %w", entityName, err)
	}
	updateData, err := g.generateOpsUpdateFuncBody(entityName, schema, opsConfig)
	if err != nil {
		return nil, fmt.Errorf("failed update test data for %s: %w", entityName, err)
	}
	deleteData, err := g.generateOpsDeleteFuncBody(entityName, schema, opsConfig)
	if err != nil {
		return nil, fmt.Errorf("failed delete test data for %s: %w", entityName, err)
	}

	if createData == nil && updateData == nil && deleteData == nil {
		return nil, nil
	}

	fixtureFields, refSeedObjects, injectIntoChecks := g.buildOpsControllerTestFields(entityName, schema.Properties)
	rootUnion := buildOpsControllerRootUnionFixture(entityName, schema, g.config.APIGroupPackageAlias)

	extraSeedObjects := refSeedObjects
	if rootUnion != nil {
		extraSeedObjects = append(extraSeedObjects, rootUnion.ExtraSeedObjects...)
	}
	data := opsControllerTestFileData{
		Entity:           entityName,
		FixtureName:      EntityFilePrefix(entityName),
		APIAlias:         g.config.APIGroupPackageAlias,
		APIPackagePath:   g.config.APIGroupPackagePath,
		FixtureFields:    fixtureFields,
		RootUnion:        rootUnion,
		SupportsMirror:   g.entitySupportsMirror(entityName),
		ExtraSeedObjects: extraSeedObjects,
		InjectIntoChecks: injectIntoChecks,
	}

	if createData != nil {
		data.Create = &opsControllerCreateTestData{
			opsCreateFuncData:   createData,
			MockConstructorName: mockSDKConstructorName(createData.SDKInterface),
			ResponseType:        createData.SDKMethod + "Response",
		}
		data.NeedsFakeClient = data.NeedsFakeClient || createData.NeedsClient
		data.NeedsComponentsImport = true
		data.AssertsInjectInto = createData.NeedsClient && len(injectIntoChecks) > 0
		data.NeedsJSON = data.AssertsInjectInto || (rootUnion != nil && rootUnion.ExpectedPayloadCheck != "")
	}
	if updateData != nil {
		data.Update = &opsControllerUpdateTestData{
			opsUpdateFuncData:   updateData,
			MockConstructorName: mockSDKConstructorName(updateData.UpdateSDKInterface),
			ResponseType:        updateData.UpdateSDKMethod + "Response",
		}
		data.NeedsFakeClient = data.NeedsFakeClient || updateData.NeedsClient
	}
	if deleteData != nil {
		data.Delete = &opsControllerDeleteTestData{
			opsDeleteFuncData:   deleteData,
			MockConstructorName: mockSDKConstructorName(deleteData.DeleteSDKInterface),
			ResponseType:        deleteData.DeleteSDKMethod + "Response",
		}
		if strings.HasPrefix(deleteData.DeletePutReqQualifiedType, "sdkkonnectcomp.") {
			data.NeedsComponentsImport = true
		}
	}

	tmpl := parseWithLabelsUnionInject("ops-controller-tests", opsControllerTestTemplate)
	var buf strings.Builder
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, err
	}

	return &GeneratedFile{
		Name:        "zz_generated_ops_" + EntityFilePrefix(entityName) + "_test.go",
		Content:     buf.String(),
		RelativeDir: "controller/konnect/ops",
	}, nil
}

func (g *Generator) buildOpsControllerTestFields(entityName string, props []*parser.Property) ([]opsControllerTestField, []string, []opsControllerInjectIntoCheck) {
	testFields := make([]opsControllerTestField, 0, len(props))
	var (
		seedObjects      []string
		injectIntoChecks []opsControllerInjectIntoCheck
	)
	for _, prop := range props {
		if skipProperty(prop) || prop.IsReference {
			continue
		}
		if ref := g.referenceForField(entityName, jsonName(prop.Name)); ref != nil && ref.InjectInto != "" && g.hasRootUnionEntity(entityName) {
			// Optional root-union references are covered by the API's
			// reference tests; keep the standalone variant fixture.
			continue
		}
		// The target of an additive (InjectInto) reference is mutually
		// exclusive with it; the fixture sets the reference below instead.
		if g.isInjectIntoTarget(entityName, jsonName(prop.Name)) {
			continue
		}
		// Configured inter-CR reference fields are typed ref slices; skip them
		// here because generated reference-specific tests cover the ref path.
		// A direct scalar reference (e.g. AIGatewaySNI's single "certificate"
		// field) can't be left unset the way an empty slice can — it's always
		// exactly one attempted resolution — so it needs a real fixture value
		// and a matching, "programmed" seed object for that resolution to
		// succeed against the test's fake client.
		if ref := g.referenceForField(entityName, jsonName(prop.Name)); ref != nil {
			if prop.Type != "array" && len(ref.Kinds) > 0 {
				alias := g.config.APIGroupPackageAlias
				refName := "test-" + jsonName(prop.Name)
				testFields = append(testFields, opsControllerTestField{
					FieldName: goFieldName(prop.Name),
					TestValue: fmt.Sprintf("%s.%s{Name: %q}", alias, ref.TypeName(), refName),
				})
				// An additive (InjectInto) reference is resolved to the
				// referenced object's Konnect ID (seeded below) or Konnect name,
				// which root-union kinds keep in their spec: seed the spec from
				// the referenced kind's fixture, so the create test can assert
				// the injected value.
				spec := ""
				if ref.InjectInto != "" {
					check := opsControllerInjectIntoCheck{
						Kind:          ref.Kinds[0],
						RefName:       refName,
						TargetKey:     g.injectIntoTargetSDKKey(entityName, ref.InjectInto),
						KonnectGetter: "GetKonnectID",
					}
					fx := buildOpsControllerRootUnionFixture(ref.Kinds[0], findEntitySchema(g.parsed, ref.Kinds[0]), alias)
					if fx != nil {
						spec = fmt.Sprintf(
							", Spec: %[1]s.%[2]sSpec{APISpec: %[1]s.%[2]sAPISpec{%[3]s: &%[1]s.%[3]s{Type: %[1]s.%[4]s, %[5]s: %[6]s}}}",
							alias, ref.Kinds[0], fx.UnionTypeName, fx.TypeConstName, fx.VariantField, fx.VariantValue,
						)
					}
					switch {
					case ref.ResolvesTo == "name" && fx != nil:
						check.KonnectGetter = "GetKonnectName"
						injectIntoChecks = append(injectIntoChecks, check)
					case ref.ResolvesTo != "name":
						injectIntoChecks = append(injectIntoChecks, check)
					}
				}
				seedObjects = append(seedObjects, fmt.Sprintf(
					`func() *%[1]s.%[2]s {
		r := &%[1]s.%[2]s{ObjectMeta: metav1.ObjectMeta{Name: %[3]q, Namespace: "default"}%[4]s}
		r.SetKonnectID(%[3]q + "-kid")
		return r
	}()`,
					alias, ref.Kinds[0], refName, spec,
				))
			}
			continue
		}
		if leafType, ok := g.entityAPISpecFieldSensitiveType(entityName, jsonName(prop.Name)); ok {
			typeName, inlineConst := sensitiveDataSourceTypeName, "SensitiveDataSourceTypeInline"
			innerValue := `"test-value"`
			if leafType.ConfigMap {
				typeName, inlineConst = configMapDataSourceTypeName, "ConfigMapDataSourceTypeInline"
			} else if leafType.DedicatedTypeName != "" {
				typeName = leafType.DedicatedTypeName
				innerValue = controllerOpsTestValueForProperty(prop, leafType.ValueGoType, g.config.APIGroupPackageAlias)
				if innerValue == "" {
					// No simple literal representation for this value type (e.g. a
					// free-form JSON object) — skip, matching how a non-sensitive
					// field of the same complex type is already skipped below.
					continue
				}
			}
			testFields = append(testFields, opsControllerTestField{
				FieldName: goFieldName(prop.Name),
				TestValue: fmt.Sprintf(
					`%s.%s{Type: %s.%s, Value: new(%s)}`,
					g.config.APIGroupPackageAlias,
					typeName,
					g.config.APIGroupPackageAlias,
					inlineConst,
					innerValue,
				),
			})
			continue
		}
		goType := allowZeroGoType(g.testFieldGoType(prop), g.getAPISpecCursor(entityName).Sub(jsonTagForProperty(prop)))
		testValue := controllerOpsTestValueForProperty(prop, goType, g.config.APIGroupPackageAlias)
		if testValue == "" {
			continue
		}
		testFields = append(testFields, opsControllerTestField{
			FieldName: goFieldName(prop.Name),
			TestValue: testValue,
		})
	}
	return testFields, seedObjects, injectIntoChecks
}

func buildOpsControllerRootUnionFixture(entityName string, schema *parser.Schema, apiAlias string) *opsControllerRootUnionFixture {
	if schema == nil || !hasRootOneOf(schema) {
		return nil
	}

	switch entityName {
	case "EventGatewayListenerPolicy":
		// The certificate and the key are template expressions: the request
		// is checked, and they would have to be PEM otherwise.
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "EventGatewayListenerPolicyConfig",
			TypeConstName:   "EventGatewayListenerPolicyConfigTypeEventGatewayTLSListen",
			VariantField:    "EventGatewayTLSListen",
			VariantTypeName: "EventGatewayTLSListenerPolicy",
			VariantValue: fmt.Sprintf(
				`&%[1]s.EventGatewayTLSListenerPolicy{Config: %[1]s.EventGatewayTLSListenerPolicyConfig{Certificates: []%[1]s.TLSCertificate{{Certificate: %[1]s.SensitiveDataSource{Type: %[1]s.SensitiveDataSourceTypeInline, Value: new("${vault.env['CERT']}")}, Key: %[1]s.SensitiveDataSource{Type: %[1]s.SensitiveDataSourceTypeInline, Value: new("${vault.env['KEY']}")}}}}}`,
				apiAlias,
			),
		}
	case "EventGatewayVirtualClusterPolicy":
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "EventGatewayVirtualClusterPolicyConfig",
			TypeConstName:   "EventGatewayVirtualClusterPolicyConfigTypeACLs",
			VariantField:    "ACLs",
			VariantTypeName: "EventGatewayACLsPolicy",
			VariantValue: fmt.Sprintf(
				`&%[1]s.EventGatewayACLsPolicy{Config: %[1]s.EventGatewayACLPolicyConfig{Rules: []%[1]s.EventGatewayACLRule{{Action: "allow", ResourceType: "topic", Operations: []%[1]s.EventGatewayACLOperation{{Name: "read"}}, ResourceNames: &%[1]s.EventGatewayACLRuleResourceNames{Type: %[1]s.EventGatewayACLRuleResourceNamesTypeStat, Stat: &%[1]s.EventGatewayACLRuleResourceNamesStaticArray{{Match: "orders.*"}}}}}}}`,
				apiAlias,
			),
		}
	case "EventGatewayVirtualClusterConsumePolicy":
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "EventGatewayVirtualClusterConsumePolicyConfig",
			TypeConstName:   "EventGatewayVirtualClusterConsumePolicyConfigTypeModifyHeadersPolicyCreate",
			VariantField:    "ModifyHeadersPolicyCreate",
			VariantTypeName: "EventGatewayModifyHeadersPolicyCreate",
			VariantValue: fmt.Sprintf(
				`&%[1]s.EventGatewayModifyHeadersPolicyCreate{Config: %[1]s.EventGatewayModifyHeadersPolicyCreateConfig{Actions: []%[1]s.EventGatewayModifyHeaderAction{{Op: %[1]s.EventGatewayModifyHeaderActionTypeSet, Set: &%[1]s.EventGatewayModifyHeaderSetAction{Key: "x-added-header", Value: "added-value"}}}}}`,
				apiAlias,
			),
		}
	case "EventGatewayVirtualClusterProducePolicy":
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "EventGatewayVirtualClusterProducePolicyConfig",
			TypeConstName:   "EventGatewayVirtualClusterProducePolicyConfigTypeModifyHeadersPolicyCreate",
			VariantField:    "ModifyHeadersPolicyCreate",
			VariantTypeName: "EventGatewayModifyHeadersPolicyCreate",
			VariantValue: fmt.Sprintf(
				`&%[1]s.EventGatewayModifyHeadersPolicyCreate{Config: %[1]s.EventGatewayModifyHeadersPolicyCreateConfig{Actions: []%[1]s.EventGatewayModifyHeaderAction{{Op: %[1]s.EventGatewayModifyHeaderActionTypeSet, Set: &%[1]s.EventGatewayModifyHeaderSetAction{Key: "x-added-header", Value: "added-value"}}}}}`,
				apiAlias,
			),
		}
	case "AIGatewayModel":
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "AIGatewayModelConfig",
			TypeConstName:   "AIGatewayModelConfigTypeAPI",
			VariantField:    "API",
			VariantTypeName: "AIGatewayModelAPI",
			// targets is required (minItems: 1) by the SDK request schema, and
			// its Provider ref must resolve against a real, "programmed" (i.e.
			// Konnect-ID'd) AIGatewayModelProvider — see ExtraSeedObjects,
			// which the fixture's fake client seeds accordingly.
			VariantValue: fmt.Sprintf(
				`&%[1]s.AIGatewayModelAPI{DisplayName: "test-display-name", Name: "test-model", Capabilities: []string{"llm/v1/chat"}, Formats: []%[1]s.AIGatewayModelFormat{{Type: "openai"}}, Config: %[1]s.AIGatewayModelAPIConfig{Route: %[1]s.AIGatewayModelRouteConfig{Paths: []string{"/chat"}}}, Targets: []%[1]s.AIGatewayTarget{{Name: "target-model", Provider: %[1]s.AIGatewayModelProviderRef{Name: "provider-1"}, Config: &%[1]s.AIGatewayTargetConfig{Type: %[1]s.AIGatewayTargetConfigTypeAnthropic, Anthropic: &%[1]s.AIGatewayTargetAnthropicConfig{}}}}}`,
				apiAlias,
			),
			ExtraSeedObjects: []string{
				fmt.Sprintf(
					`func() *%[1]s.AIGatewayModelProvider {
		p := &%[1]s.AIGatewayModelProvider{ObjectMeta: metav1.ObjectMeta{Name: "provider-1", Namespace: "default"}}
		p.SetKonnectID("provider-1-kid")
		return p
	}()`,
					apiAlias,
				),
			},
		}
	case "AIGatewayIdentityProvider":
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "AIGatewayIdentityProviderConfig",
			TypeConstName:   "AIGatewayIdentityProviderConfigTypeKeyAuth",
			VariantField:    "KeyAuth",
			VariantTypeName: "AIGatewayIdentityProviderKeyAuth",
			VariantValue: fmt.Sprintf(
				`&%[1]s.AIGatewayIdentityProviderKeyAuth{DisplayName: "test-display-name", Name: "test-identity-provider"}`,
				apiAlias,
			),
		}
	case "AIGatewayAuthStrategy":
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "AIGatewayAuthStrategyConfig",
			TypeConstName:   "AIGatewayAuthStrategyConfigTypeKeyAuth",
			VariantField:    "KeyAuth",
			VariantTypeName: "AIGatewayAuthStrategyKeyAuth",
			VariantValue: fmt.Sprintf(
				`&%[1]s.AIGatewayAuthStrategyKeyAuth{DisplayName: "test-display-name", Name: "test-auth-strategy"}`,
				apiAlias,
			),
		}
	case "AIGatewayCustomPolicy":
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "AIGatewayCustomPolicyConfig",
			TypeConstName:   "AIGatewayCustomPolicyConfigTypeInstalled",
			VariantField:    "Installed",
			VariantTypeName: "CreateAIGatewayCustomPolicyInstalledRequest",
			VariantValue: fmt.Sprintf(
				`&%[1]s.CreateAIGatewayCustomPolicyInstalledRequest{DisplayName: "test-display-name", Name: "test-custom-policy", Schema: %[1]s.ConfigMapDataSource{Type: %[1]s.ConfigMapDataSourceTypeInline, Value: new("return {}")}}`,
				apiAlias,
			),
		}
	case "AIGatewayModelProvider":
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "AIGatewayModelProviderConfig",
			TypeConstName:   "AIGatewayModelProviderConfigTypeAnthropic",
			VariantField:    "Anthropic",
			VariantTypeName: "AIGatewayModelProviderAnthropic",
			VariantValue: fmt.Sprintf(
				`&%[1]s.AIGatewayModelProviderAnthropic{DisplayName: "test-display-name", Name: "test-provider", Config: %[1]s.AIGatewayModelProviderAnthropicConfig{Auth: %[1]s.AIGatewayModelProviderConfigAuthBasic{Headers: []%[1]s.AIGatewayModelProviderConfigAuthBasicHeaders{{Name: "x-api-key", Value: %[1]s.SensitiveDataSource{Type: %[1]s.SensitiveDataSourceTypeInline, Value: new("test-value")}}}}}}`,
				apiAlias,
			),
		}
	case "EventGatewaySchemaRegistry":
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "EventGatewaySchemaRegistryConfig",
			TypeConstName:   "EventGatewaySchemaRegistryConfigTypeSchemaRegistryConfluent",
			VariantField:    "SchemaRegistryConfluent",
			VariantTypeName: "SchemaRegistryConfluent",
			VariantValue: fmt.Sprintf(
				`&%[1]s.SchemaRegistryConfluent{Name: "test-schema-registry", Config: %[1]s.SchemaRegistryConfluentConfig{SchemaType: "avro", Endpoint: "https://schema-registry.example.com"}}`,
				apiAlias,
			),
		}
	case "AIGatewayMCPServer":
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "AIGatewayMCPServerConfig",
			TypeConstName:   "AIGatewayMCPServerConfigTypeConversionOnly",
			VariantField:    "ConversionOnly",
			VariantTypeName: "AIGatewayMCPServerConversionOnly",
			VariantValue: fmt.Sprintf(
				`&%[1]s.AIGatewayMCPServerConversionOnly{DisplayName: "test-display-name", Name: "test-mcp-server", Config: %[1]s.AIGatewayMCPServerWithUpstreamNoProxyConfigNoServerConfig{URL: "https://example.com/mcp"}, Tools: []%[1]s.AIGatewayMCPConversionTool{{Name: "test-tool", Description: "test-tool-description", Method: "GET"}}}`,
				apiAlias,
			),
		}
	case "AIGatewayVault":
		// The fallback fixture (first variant, empty) cannot be used here: the
		// konnect variant's SDK type requires name and config, so unmarshalling
		// the empty payload into the request union fails. The hcv variant is
		// populated instead, because it is the only vault that nests a second
		// discriminated union (config.authMethod) inside its own payload: the
		// nested union's discriminator value and member key have to be
		// snake_cased to match each other (awsIam/aws_iam), and its
		// Enabled/Disabled fields have to be sent as bools. Its access key also
		// exercises a SensitiveDataSource nested inside the variant.
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "AIGatewayVaultConfig",
			TypeConstName:   "AIGatewayVaultConfigTypeHashiCorp",
			VariantField:    "HashiCorp",
			VariantTypeName: "HashiCorpVault",
			VariantValue: fmt.Sprintf(
				`&%[1]s.HashiCorpVault{Name: "test-vault", Config: &%[1]s.HashiCorpVaultConfig{AuthMethod: %[1]s.HashiCorpVaultConfigTypeAwsIAM, AwsIAM: &%[1]s.HashiCorpVaultAwsIAMConfig{Host: "vault.example.com", Port: 8200, Role: "test-role", Region: "us-east-1", Base64Decode: "Enabled", SSLVerify: "Disabled", AccessKeyID: %[1]s.SensitiveDataSource{Type: %[1]s.SensitiveDataSourceTypeInline, Value: new("test-access-key")}}}}`,
				apiAlias,
			),
			ExpectedPayloadCheck: `
	{
		// Check the conversion against a hand-written Konnect payload: the mock
		// expectation below is built by calling the same conversion function, so
		// it cannot catch a wrong payload by itself.
		data, err := json.Marshal(expectedRequest)
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, json.Unmarshal(data, &body))
		require.Subset(t, body, map[string]any{
			"name": "test-vault",
			"type": "hcv",
		})
		config, ok := body["config"].(map[string]any)
		require.True(t, ok)
		require.Subset(t, config, map[string]any{
			"auth_method":   "aws_iam",
			"base64_decode": true,
			"ssl_verify":    false,
			"access_key_id": "test-access-key",
			"host":          "vault.example.com",
		})
	}`,
		}
	case "AIGatewayDatastore":
		// The fallback fixture (first variant, empty) cannot be used here: the
		// redis-ce variant's SDK type requires name, displayName and config.host,
		// so unmarshalling the empty payload into the request union fails. The
		// password also exercises a SensitiveDataSource nested inside the variant.
		return &opsControllerRootUnionFixture{
			UnionTypeName:   "AIGatewayDatastoreConfig",
			TypeConstName:   "AIGatewayDatastoreConfigTypeRedisCE",
			VariantField:    "RedisCE",
			VariantTypeName: "RedisCEDatastore",
			VariantValue: fmt.Sprintf(
				`&%[1]s.RedisCEDatastore{Name: "test-datastore", DisplayName: "test-display-name", Config: %[1]s.RedisCEDatastoreConfig{Host: "redis.example.com", Port: 6379, Password: %[1]s.SensitiveDataSource{Type: %[1]s.SensitiveDataSourceTypeInline, Value: new("test-password")}}}`,
				apiAlias,
			),
			ExpectedPayloadCheck: `
	{
		// Check the conversion against a hand-written Konnect payload: the mock
		// expectation below is built by calling the same conversion function, so
		// it cannot catch a wrong payload by itself.
		data, err := json.Marshal(expectedRequest)
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, json.Unmarshal(data, &body))
		require.Subset(t, body, map[string]any{
			"name":        "test-datastore",
			"display_name": "test-display-name",
			"type":        "redis-ce",
		})
		config, ok := body["config"].(map[string]any)
		require.True(t, ok)
		require.Subset(t, config, map[string]any{
			"host":     "redis.example.com",
			"port":     float64(6379),
			"password": "test-password",
		})
	}`,
		}
	}

	rootUnionTypeName := goFieldName(entityName + "Config")
	rawVariantNames := make([]string, 0, len(schema.OneOf))
	for _, variant := range schema.OneOf {
		variantName := variant.Name
		if variant.RefName != "" {
			variantName = variant.RefName
		}
		rawVariantNames = append(rawVariantNames, variantName)
	}
	variantNames := extractVariantNames(rawVariantNames)
	firstVariant := schema.OneOf[0]
	variantRefName := firstVariant.Name
	if firstVariant.RefName != "" {
		variantRefName = firstVariant.RefName
	}
	fieldName := fixInitialisms(variantNames[0])

	return &opsControllerRootUnionFixture{
		UnionTypeName:   rootUnionTypeName,
		TypeConstName:   fmt.Sprintf("%sType%s", rootUnionTypeName, fieldName),
		VariantField:    fieldName,
		VariantTypeName: fixInitialisms(variantRefName),
		VariantValue:    fmt.Sprintf(`&%s.%s{}`, apiAlias, fixInitialisms(variantRefName)),
	}
}

func controllerOpsTestValueForProperty(prop *parser.Property, goType, apiAlias string) string {
	if prop.Type == "boolean" {
		return `"Enabled"`
	}

	// Enum-typed string fields must use a valid enum value; some SDK enum types
	// reject unknown values during unmarshalling.
	if len(prop.Enum) > 0 {
		quoted := fmt.Sprintf("%q", fmt.Sprintf("%v", prop.Enum[0]))
		switch {
		case goType == "string":
			return quoted
		case goType == "*string":
			return fmt.Sprintf("new(%s)", quoted)
		case prop.RefName != "" && prop.Type == "string" && !strings.HasPrefix(goType, "*"):
			return quoted
		}
	}

	switch goType {
	case "string":
		return `"test-value"`
	case "*string":
		return `new("test-value")`
	case "bool":
		return "true"
	case "*bool":
		return `new(true)`
	case "int", "int32", "int64":
		return "1"
	case "float32", "float64":
		return "1.0"
	case "[]string":
		return `[]string{"test-value"}`
	}

	if prop.RefName != "" {
		switch prop.Type {
		case "string":
			if elementType, ok := strings.CutPrefix(goType, "*"); ok {
				return fmt.Sprintf("new(%s.%s(\"test-value\"))", apiAlias, elementType)
			}
			return `"test-value"`
		case "object":
			if prop.AdditionalProperties != nil && prop.AdditionalProperties.Type == "string" {
				return fmt.Sprintf(`%s.%s{"test-key": "test-value"}`, apiAlias, goType)
			}
		}
	}

	return ""
}
