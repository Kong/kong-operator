package generator

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

func TestObjectRefTypeName(t *testing.T) {
	tests := []struct {
		name        string
		commonTypes *config.CommonTypesConfig
		want        string
	}{
		{
			name:        "nil commonTypes returns ObjectRef",
			commonTypes: nil,
			want:        "ObjectRef",
		},
		{
			name: "generate true returns ObjectRef",
			commonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Generate: new(true),
				},
			},
			want: "ObjectRef",
		},
		{
			name: "import with alias returns qualified name",
			commonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
						Alias: "commonv1alpha1",
					},
				},
			},
			want: "commonv1alpha1.ObjectRef",
		},
		{
			name: "import without alias uses last path segment",
			commonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path: "github.com/kong/kong-operator/v2/api/common/v1alpha1",
					},
				},
			},
			want: "v1alpha1.ObjectRef",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGenerator(Config{
				CommonTypes: tc.commonTypes,
			})
			assert.Equal(t, tc.want, g.objectRefTypeName())
		})
	}
}

func TestGoType_ObjectRef(t *testing.T) {
	t.Run("without import uses ObjectRef", func(t *testing.T) {
		g := NewGenerator(Config{})
		prop := &parser.Property{IsReference: true}
		assert.Equal(t, "*ObjectRef", g.goType(prop))
	})

	t.Run("with import uses qualified ObjectRef", func(t *testing.T) {
		g := NewGenerator(Config{
			CommonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
						Alias: "commonv1alpha1",
					},
				},
			},
		})
		prop := &parser.Property{IsReference: true}
		assert.Equal(t, "*commonv1alpha1.ObjectRef", g.goType(prop))
	})
}

func TestGenerateWatch_UsesStableAPIAuthImportAndNamespacedLookup(t *testing.T) {
	t.Run("reuses generated package import for konnect v1alpha1 entities", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			APIGroupPackageAlias: "konnectv1alpha1",
		})

		content, err := g.generateWatch(reconcilerEntityMetadata{
			EntityName:           "Portal",
			EntityNameLowerCamel: "portal",
			APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			APIGroupPackageAlias: "konnectv1alpha1",
		}, &config.ReconcilerConfig{IsRoot: new(true)})
		require.NoError(t, err)

		assert.Contains(t, content, `konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"`)
		assert.NotContains(t, content, `konnectapiauthv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"`)
		assert.Contains(t, content, `&konnectv1alpha1.KonnectAPIAuthConfiguration{}`)
	})

	t.Run("uses separate auth import and namespaced lookup for other api groups", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/x-konnect/v1alpha1",
			APIGroupPackageAlias: "xkonnectv1alpha1",
		})

		content, err := g.generateWatch(reconcilerEntityMetadata{
			EntityName:           "Portal",
			EntityNameLowerCamel: "portal",
			APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/x-konnect/v1alpha1",
			APIGroupPackageAlias: "xkonnectv1alpha1",
		}, &config.ReconcilerConfig{IsRoot: new(true)})
		require.NoError(t, err)

		assert.Contains(t, content, `konnectapiauthv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"`)
		assert.Contains(t, content, `&konnectapiauthv1alpha1.KonnectAPIAuthConfiguration{}`)
		assert.Contains(t, content, `&configurationv1alpha1.KongReferenceGrant{}`)
		assert.Contains(t, content, `enqueueObjectsForKongReferenceGrant[xkonnectv1alpha1.PortalList](cl)`)
		assert.Contains(t, content, `index.IndexFieldPortalOnAPIAuthConfiguration: auth.Namespace + "/" + auth.Name,`)
		assert.NotContains(t, content, `client.InNamespace(auth.GetNamespace())`)
	})
}

func TestGenerateIndex_UsesNamespacedAPIAuthKey(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/x-konnect/v1alpha1",
		APIGroupPackageAlias: "xkonnectv1alpha1",
	})

	content, err := g.generateIndex(reconcilerEntityMetadata{
		EntityName:           "Portal",
		EntityNameLowerCamel: "portal",
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/x-konnect/v1alpha1",
		APIGroupPackageAlias: "xkonnectv1alpha1",
	}, &config.ReconcilerConfig{IsRoot: new(true)})
	require.NoError(t, err)

	assert.Contains(t, content, `if ent.Spec.KonnectConfiguration.APIAuthConfigurationRef.Name == "" {`)
	assert.Contains(t, content, `namespace := ent.GetNamespace()`)
	assert.Contains(t, content, `namespace = *ent.Spec.KonnectConfiguration.APIAuthConfigurationRef.Namespace`)
	assert.Contains(t, content, `return []string{namespace + "/" + ent.Spec.KonnectConfiguration.APIAuthConfigurationRef.Name}`)
}

func TestGenerateWatchAndIndex_ForChildEntity(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/configuration/v1alpha1",
		APIGroupPackageAlias: "configurationv1alpha1",
	})

	metadata := reconcilerEntityMetadata{
		EntityName:                 "EventGatewayBackendCluster",
		EntityNameLowerCamel:       "eventGatewayBackendCluster",
		ParentEntityName:           "KonnectEventGateway",
		ParentRefFieldName:         "GatewayRef",
		APIGroupPackagePath:        "github.com/kong/kong-operator/v2/api/configuration/v1alpha1",
		APIGroupPackageAlias:       "configurationv1alpha1",
		ParentAPIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		ParentAPIGroupPackageAlias: "konnectv1alpha1",
	}

	t.Run("watches parent entity", func(t *testing.T) {
		content, err := g.generateWatch(metadata, &config.ReconcilerConfig{
			IsRoot:           new(false),
			ParentEntityType: "KonnectEventGateway",
		})
		require.NoError(t, err)

		assert.Contains(t, content, `configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"`)
		assert.Contains(t, content, `&konnectv1alpha1.KonnectEventGateway{}`)
		assert.Contains(t, content, `enqueueEventGatewayBackendClusterForKonnectEventGateway(cl)`)
		assert.Contains(t, content, `index.IndexFieldEventGatewayBackendClusterOnKonnectEventGatewayRef: client.ObjectKeyFromObject(parent).String(),`)
		assert.Contains(t, content, `&configurationv1alpha1.KongReferenceGrant{}`)
		assert.Contains(t, content, `enqueueObjectsForKongReferenceGrant[configurationv1alpha1.EventGatewayBackendClusterList](cl)`)
	})

	t.Run("watches cross-group parent entity", func(t *testing.T) {
		crossGroupMetadata := reconcilerEntityMetadata{
			EntityName:                 "EventGatewayListener",
			EntityNameLowerCamel:       "eventGatewayListener",
			ParentEntityName:           "KonnectEventGateway",
			ParentRefFieldName:         "GatewayRef",
			APIGroupPackagePath:        "github.com/kong/kong-operator/v2/api/configuration/v1alpha1",
			APIGroupPackageAlias:       "configurationv1alpha1",
			ParentAPIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			ParentAPIGroupPackageAlias: "konnectv1alpha1",
		}

		content, err := g.generateWatch(crossGroupMetadata, &config.ReconcilerConfig{
			IsRoot: new(false),
			ParentEntityGVK: &config.EntityGVKConfig{
				Kind:  "KonnectEventGateway",
				Group: "konnect.konghq.com",
			},
		})
		require.NoError(t, err)

		assert.Contains(t, content, `configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"`)
		assert.Contains(t, content, `konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"`)
		assert.Contains(t, content, `return b.For(&configurationv1alpha1.EventGatewayListener{})`)
		assert.Contains(t, content, `&konnectv1alpha1.KonnectEventGateway{}`)
		assert.Contains(t, content, `parent, ok := obj.(*konnectv1alpha1.KonnectEventGateway)`)
		assert.Contains(t, content, `var l configurationv1alpha1.EventGatewayListenerList`)
	})

	t.Run("indexes by dependency namespaced ref", func(t *testing.T) {
		content, err := g.generateIndex(metadata, &config.ReconcilerConfig{
			IsRoot:           new(false),
			ParentEntityType: "KonnectEventGateway",
		})
		require.NoError(t, err)

		assert.Contains(t, content, `IndexFieldEventGatewayBackendClusterOnKonnectEventGatewayRef`)
		assert.Contains(t, content, `if ent.Spec.GatewayRef.NamespacedRef == nil {`)
		assert.Contains(t, content, `refNamespace := ent.GetNamespace()`)
		assert.Contains(t, content, `if ent.Spec.GatewayRef.NamespacedRef.Namespace != nil && *ent.Spec.GatewayRef.NamespacedRef.Namespace != "" {`)
		assert.Contains(t, content, `return []string{refNamespace + "/" + ent.Spec.GatewayRef.NamespacedRef.Name}`)
	})

	t.Run("watches and indexes cross-referenced kinds", func(t *testing.T) {
		gWithRefs := NewGenerator(Config{
			APIVersion:           "v1alpha1",
			APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			APIGroupPackageAlias: "konnectv1alpha1",
			References: map[string][]config.ReferenceConfig{
				"AIGatewayAgent": {
					{Path: "spec.apiSpec.policies", Kinds: []string{"AIGatewayPolicy"}, ResolvesTo: "id"},
				},
			},
		})

		agentMetadata := reconcilerEntityMetadata{
			EntityName:                 "AIGatewayAgent",
			EntityNameLowerCamel:       "aiGatewayAgent",
			ParentEntityName:           "AIGatewayControlPlane",
			ParentRefFieldName:         "AIGatewayRef",
			APIGroupPackagePath:        "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			APIGroupPackageAlias:       "konnectv1alpha1",
			ParentAPIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			ParentAPIGroupPackageAlias: "konnectv1alpha1",
		}

		watchOut, err := gWithRefs.generateWatch(agentMetadata, &config.ReconcilerConfig{
			IsRoot:           new(false),
			ParentEntityType: "AIGatewayControlPlane",
		})
		require.NoError(t, err)
		require.Contains(t, watchOut, "enqueueAIGatewayAgentForAIGatewayPolicy")
		require.Contains(t, watchOut, "&konnectv1alpha1.AIGatewayPolicy{}")

		indexOut, err := gWithRefs.generateIndex(agentMetadata, &config.ReconcilerConfig{
			IsRoot:           new(false),
			ParentEntityType: "AIGatewayControlPlane",
		})
		require.NoError(t, err)
		require.Contains(t, indexOut, "IndexFieldAIGatewayAgentOnAIGatewayPolicyRef")
		require.Contains(t, indexOut, "for _, ref := range ent.Spec.APISpec.Policies {")
	})
}

// TestGenerateWatchAndIndex_DedupSharedKind verifies that two reference fields
// pointing at the same ACL kind (allow and deny, each referencing
// AIGatewayConsumerGroup) collapse to exactly one watch, index field and
// extractor, unioning both accessors.
func TestGenerateWatchAndIndex_DedupSharedKind(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion:           "v1alpha1",
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		References: map[string][]config.ReferenceConfig{
			"AIGatewayAgent": {
				{
					Path:        "spec.apiSpec.access.acls.allow.allow",
					Kinds:       []string{"AIGatewayConsumerGroup"},
					RefTypeName: "AIGatewayACLRef",
					ResolvesTo:  "name",
				},
				{
					Path:        "spec.apiSpec.access.acls.deny.deny",
					Kinds:       []string{"AIGatewayConsumerGroup"},
					RefTypeName: "AIGatewayACLRef",
					ResolvesTo:  "name",
				},
			},
		},
	})

	metadata := reconcilerEntityMetadata{
		EntityName:                 "AIGatewayAgent",
		EntityNameLowerCamel:       "aiGatewayAgent",
		ParentEntityName:           "AIGatewayControlPlane",
		ParentRefFieldName:         "AIGatewayRef",
		APIGroupPackagePath:        "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias:       "konnectv1alpha1",
		ParentAPIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		ParentAPIGroupPackageAlias: "konnectv1alpha1",
	}
	rc := &config.ReconcilerConfig{IsRoot: new(false), ParentEntityType: "AIGatewayControlPlane"}

	watchOut, err := g.generateWatch(metadata, rc)
	require.NoError(t, err)
	_, err = format.Source([]byte(watchOut))
	require.NoError(t, err, "generated watch must be valid Go source")

	// Exactly one enqueue func and one Watches registration for the shared kind.
	assert.Equal(t, 1, strings.Count(watchOut, "func enqueueAIGatewayAgentForAIGatewayConsumerGroup("))
	assert.Equal(t, 1, strings.Count(watchOut, "&konnectv1alpha1.AIGatewayConsumerGroup{}"))

	indexOut, err := g.generateIndex(metadata, rc)
	require.NoError(t, err)
	_, err = format.Source([]byte(indexOut))
	require.NoError(t, err, "generated index must be valid Go source")

	// Exactly one index field const and one extractor func for the shared kind.
	assert.Equal(t, 1, strings.Count(indexOut, "IndexFieldAIGatewayAgentOnAIGatewayConsumerGroupRef ="))
	assert.Equal(t, 1, strings.Count(indexOut, "func aiGatewayAgentOnAIGatewayConsumerGroupRef("))

	// Each extractor unions the allow and deny accessors from the API package.
	assert.Contains(t, indexOut, "konnectv1alpha1.RefsAtAIGatewayAgentAccessAclsAllowAllow(ent)")
	assert.Contains(t, indexOut, "konnectv1alpha1.RefsAtAIGatewayAgentAccessAclsDenyDeny(ent)")
	// Single-kind references accept the defaulted/empty kind.
	assert.Contains(t, indexOut, `if ref.Kind != "" && ref.Kind != "AIGatewayConsumerGroup" {`)
}

func TestGenerateReconcilerConditions(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Portal":                           {IsRoot: new(true)},
			"PortalTeam":                       {IsRoot: new(false)},
			"KonnectEventGateway":              {IsRoot: new(true)},
			"KonnectEventDataPlaneCertificate": {IsRoot: new(false), ParentEntityType: "KonnectEventGateway"},
			"EventGatewayListenerPolicy":       {IsRoot: new(false), ParentEntityType: "EventGatewayListener"},
		},
	})

	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreatePortal": {
				Name: "CreatePortal",
			},
			"CreatePortalTeam": {
				Name: "CreatePortalTeam",
				Dependencies: []*parser.Dependency{{
					EntityName:         "Portal",
					AccessorEntityName: "Portal",
					FieldName:          "PortalRef",
					JSONName:           "portal_ref",
				}},
			},
			"CreateKonnectEventGateway": {
				Name: "CreateKonnectEventGateway",
			},
			"CreateKonnectEventDataPlaneCertificate": {
				Name: "CreateKonnectEventDataPlaneCertificate",
				Dependencies: []*parser.Dependency{{
					EntityName:         "Gateway",
					AccessorEntityName: "EventGateway",
					FieldName:          "GatewayRef",
					JSONName:           "gateway_ref",
				}},
			},
			"CreateEventGatewayListenerPolicy": {
				Name: "CreateEventGatewayListenerPolicy",
				Dependencies: []*parser.Dependency{{
					EntityName:         "EventGatewayListener",
					AccessorEntityName: "Listener",
					FieldName:          "EventGatewayListenerRef",
					JSONName:           "event_gateway_listener_ref",
				}},
			},
		},
	}

	file, err := g.generateReconcilerConditions(parsed)
	require.NoError(t, err)
	require.NotNil(t, file)
	assert.Equal(t, "zz_generated_reconciler_conditions.go", file.Name)
	assert.Contains(t, file.Content, `package v1alpha1`)
	assert.Contains(t, file.Content, `EventGatewayRefValidConditionType = "EventGatewayRefValid"`)
	assert.Contains(t, file.Content, `EventGatewayRefReasonNotProgrammed = "NotProgrammed"`)
	assert.Contains(t, file.Content, `EventGatewayListenerRefValidConditionType = "EventGatewayListenerRefValid"`)
	assert.Contains(t, file.Content, `PortalRefValidConditionType = "PortalRefValid"`)
	assert.NotContains(t, file.Content, `KonnectEventGatewayRefValidConditionType`)
	assert.NotContains(t, file.Content, "\n\tListenerRefValidConditionType = \"ListenerRefValid\"")

	_, err = format.Source([]byte(file.Content))
	require.NoError(t, err, "generated file must be valid gofmt'd Go source")
}

func TestGenerate_EmitsReconcilerConditionsFile(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Portal":     {IsRoot: new(true)},
			"PortalTeam": {IsRoot: new(false)},
		},
	})

	files, err := g.Generate(&parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreatePortal": {
				Name: "CreatePortal",
			},
			"CreatePortalTeam": {
				Name: "CreatePortalTeam",
				Dependencies: []*parser.Dependency{{
					EntityName:         "Portal",
					AccessorEntityName: "Portal",
					FieldName:          "PortalRef",
					JSONName:           "portal_ref",
				}},
			},
		},
		Schemas: map[string]*parser.Schema{},
	})
	require.NoError(t, err)

	var fileNames []string
	for _, file := range files {
		fileNames = append(fileNames, file.Name)
	}

	assert.Contains(t, fileNames, "zz_generated_reconciler_conditions.go")
}

func TestGenerateCommonTypes(t *testing.T) {
	t.Run("without import includes union ObjectRef types", func(t *testing.T) {
		g := NewGenerator(Config{APIVersion: "v1alpha1"})
		content, err := g.generateCommonTypes(nil)
		require.NoError(t, err)
		assert.Contains(t, content, "type ObjectRefType string")
		assert.Contains(t, content, "type ObjectRef struct")
		assert.Contains(t, content, "Type ObjectRefType")
		assert.NotContains(t, content, "KonnectID")
		assert.Contains(t, content, "NamespacedRef *NamespacedRef")
		assert.Contains(t, content, "type NamespacedRef struct")
		assert.NotContains(t, content, "Namespace *string")
		assert.Contains(t, content, `konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"`)
		assert.Contains(t, content, "type KonnectEntityStatus = konnectv1alpha2.KonnectEntityStatus")
		assert.Contains(t, content, "Code generated by CRD generation pipeline. DO NOT EDIT.")
	})

	t.Run("without import with namespaced includes Namespace field", func(t *testing.T) {
		g := NewGenerator(Config{
			APIVersion: "v1alpha1",
			CommonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Namespaced: true,
				},
			},
		})
		content, err := g.generateCommonTypes(nil)
		require.NoError(t, err)
		assert.Contains(t, content, "type NamespacedRef struct")
		assert.Contains(t, content, "Namespace *string")
	})

	t.Run("with import excludes ObjectRef types", func(t *testing.T) {
		g := NewGenerator(Config{
			APIVersion: "v1alpha1",
			CommonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
						Alias: "commonv1alpha1",
					},
				},
			},
		})
		content, err := g.generateCommonTypes(nil)
		require.NoError(t, err)
		assert.NotContains(t, content, "type ObjectRef struct")
		assert.NotContains(t, content, "type ObjectRefType string")
		assert.NotContains(t, content, "type NamespacedRef struct")
		// Other common types should still be present
		assert.Contains(t, content, "type SecretKeyRef struct")
		assert.Contains(t, content, "type KonnectEntityStatus = konnectv1alpha2.KonnectEntityStatus")
		assert.Contains(t, content, "type KonnectEntityRef struct")
		assert.Contains(t, content, "Code generated by CRD generation pipeline. DO NOT EDIT.")
	})

	t.Run("with secret refs adds hardcoded SensitiveDataSource value max length marker", func(t *testing.T) {
		g := NewGenerator(Config{
			APIVersion: "v1alpha1",
			DataSources: map[string][]config.DataSourceConfig{
				"Entity": {{Path: "spec.apiSpec.certificate", Type: "Secret"}},
			},
		})
		content, err := g.generateCommonTypes(nil)
		require.NoError(t, err)
		assert.Contains(t, content, "type SensitiveDataSource struct")
		assert.Contains(t, content, fmt.Sprintf("// +kubebuilder:validation:MaxLength=%d", sensitiveDataSourceValueMaxLength))
		assert.Contains(t, content, "Value *string `json:\"value,omitempty\"`")
	})

}

func TestGenerateCRDType_ObjectRefImport(t *testing.T) {
	schema := &parser.Schema{
		Name: "CreatePortal",
		Dependencies: []*parser.Dependency{
			{
				ParamName:  "portalId",
				EntityName: "Portal",
				FieldName:  "PortalRef",
				JSONName:   "portal_ref",
			},
		},
	}

	t.Run("without import uses unqualified ObjectRef", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
		})
		content, err := g.generateCRDType("CreatePortal", schema)
		require.NoError(t, err)
		assert.Contains(t, content, "PortalRef ObjectRef")
		assert.NotContains(t, content, "commonv1alpha1")
	})

	t.Run("with import uses qualified ObjectRef and adds import", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			CommonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
						Alias: "commonv1alpha1",
					},
				},
			},
		})
		content, err := g.generateCRDType("CreatePortal", schema)
		require.NoError(t, err)
		assert.Contains(t, content, "PortalRef commonv1alpha1.ObjectRef")
		assert.Contains(t, content, `commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"`)
	})

	t.Run("with import qualifies ref property types", func(t *testing.T) {
		schemaWithRef := &parser.Schema{
			Name: "CreateTeam",
			Properties: []*parser.Property{
				{
					Name:        "portal_id",
					Type:        "string",
					Format:      "uuid",
					IsReference: true,
				},
			},
		}
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			CommonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
						Alias: "commonv1alpha1",
					},
				},
			},
		})
		content, err := g.generateCRDType("CreateTeam", schemaWithRef)
		require.NoError(t, err)
		assert.Contains(t, content, "*commonv1alpha1.ObjectRef")
	})
}

func TestGenerateCRDType_ReferenceFieldTypeSwap(t *testing.T) {
	maxLen := int64(100)
	maxItems := int64(50)
	schema := &parser.Schema{
		Name: "CreateAIGatewayAgent",
		Properties: []*parser.Property{
			{
				Name:     "policies",
				Type:     "array",
				MaxItems: &maxItems,
				Items: &parser.Property{
					Name:      "policy",
					Type:      "string",
					MaxLength: &maxLen,
				},
			},
		},
	}

	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		References: map[string][]config.ReferenceConfig{
			"AIGatewayAgent": {{
				Path:       "spec.apiSpec.policies",
				Kinds:      []string{"AIGatewayPolicy"},
				ResolvesTo: "id",
			}},
		},
	})
	content, err := g.generateCRDType("CreateAIGatewayAgent", schema)
	require.NoError(t, err)
	// The field name and JSON tag are preserved; only the item type changes to
	// the generated ref struct type.
	require.Contains(t, content, "Policies []AIGatewayPolicyRef `json:\"policies,omitempty\"`")
	require.NotContains(t, content, "Policies []string")
	// Item-level string markers must NOT be emitted for ref fields — the
	// generated ref struct carries its own item validation.
	require.NotContains(t, content, "MaxLength")
	// Array-level bounds MUST be preserved so the Kubernetes CEL cost estimator
	// stays bounded over the ref struct's own item validations.
	require.Contains(t, content, "+kubebuilder:validation:MaxItems=50")
}

func TestGenerateCRDType_RequiredOrderedReferenceArray(t *testing.T) {
	t.Parallel()

	schema := &parser.Schema{
		Name: "CreateEventGatewayVirtualClusterPolicyChain",
		Properties: []*parser.Property{{
			Name:     "policies",
			Type:     "array",
			Required: true,
			Items:    &parser.Property{Type: "string", Format: "uuid"},
		}},
	}
	g := NewGenerator(Config{
		APIGroup:   "configuration.konghq.com",
		APIVersion: "v1alpha1",
		References: map[string][]config.ReferenceConfig{
			"EventGatewayVirtualClusterPolicyChain": {{
				Path:       "spec.apiSpec.policies",
				Kinds:      []string{"EventGatewayVirtualClusterPolicy"},
				ResolvesTo: "id",
			}},
		},
		FieldConfig: &config.Config{
			Entities: map[string]*config.EntityConfig{
				"EventGatewayVirtualClusterPolicyChain": {
					Fields: map[string]*config.FieldConfig{
						"spec": {Fields: map[string]*config.FieldConfig{
							"apiSpec": {Fields: map[string]*config.FieldConfig{
								"policies": {Validations: []string{"+listType=atomic"}},
							}},
						}},
					},
				},
			},
		},
	})
	content, err := g.generateCRDType(schema.Name, schema)
	require.NoError(t, err)
	require.Contains(t, content, "// +required\n\t// +listType=atomic\n\tPolicies []EventGatewayVirtualClusterPolicyRef `json:\"policies,omitzero\"`")
}

func TestGenerateCRDType_ContainerRequiredness(t *testing.T) {
	t.Parallel()

	for _, required := range []bool{false, true} {
		t.Run(fmt.Sprintf("required=%t", required), func(t *testing.T) {
			t.Parallel()

			g := NewGenerator(Config{APIVersion: "v1alpha1"})
			marker := "+optional"
			if required {
				marker = "+required"
				g.config.FieldConfig = &config.Config{
					Entities: map[string]*config.EntityConfig{
						"EventGatewayVirtualClusterPolicyChain": {
							Fields: map[string]*config.FieldConfig{
								"spec": {
									Validations: []string{marker},
									Fields: map[string]*config.FieldConfig{
										"apiSpec": {Validations: []string{marker}},
									},
								},
							},
						},
					},
				}
			}
			content, err := g.generateCRDType("CreateEventGatewayVirtualClusterPolicyChain", &parser.Schema{})
			require.NoError(t, err)
			require.Contains(t, content, "// "+marker+"\n\tSpec EventGatewayVirtualClusterPolicyChainSpec")
			require.Contains(t, content, "// "+marker+"\n\tAPISpec EventGatewayVirtualClusterPolicyChainAPISpec")
			require.NotContains(t, content, "// +optional\n\t// +required")
		})
	}
}

func TestGenerateCRDType_Association(t *testing.T) {
	schema := &parser.Schema{
		Name:       "CreateAIGatewayConsumer",
		Properties: []*parser.Property{},
	}

	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		Associations: map[string][]config.AssociationConfig{
			"AIGatewayConsumer": {{
				Name:  "consumerGroups",
				Kinds: []string{"AIGatewayConsumerGroup"},
			}},
		},
	})
	content, err := g.generateCRDType("CreateAIGatewayConsumer", schema)
	require.NoError(t, err)

	// The top-level spec field is emitted (sibling of apiSpec) as a ref-struct list.
	require.Contains(t, content, "ConsumerGroups []AIGatewayConsumerGroupRef `json:\"consumerGroups,omitempty\"`")
	// The single-kind ref struct is emitted with only a Name field (no Kind).
	require.Contains(t, content, "type AIGatewayConsumerGroupRef struct {")
	require.Contains(t, content, "Name string `json:\"name\"`")
	require.NotContains(t, content, "Kind string")
}

func TestGenerateCRDType_NoAssociationsByDefault(t *testing.T) {
	schema := &parser.Schema{Name: "CreatePortal", Properties: []*parser.Property{}}
	g := NewGenerator(Config{APIGroup: "konnect.konghq.com", APIVersion: "v1alpha1"})
	content, err := g.generateCRDType("CreatePortal", schema)
	require.NoError(t, err)
	// Entities without an association opt-in must not gain any association field.
	require.NotContains(t, content, "consumerGroups")
}

func TestGenerateCRDType_SkipUnchangedSyncStatus(t *testing.T) {
	t.Parallel()

	schema := &parser.Schema{Name: "CreateAIGatewayAuthStrategy", Properties: []*parser.Property{}}

	t.Run("emits status.sync in another API group", func(t *testing.T) {
		t.Parallel()
		g := NewGenerator(Config{
			APIGroup:            "aiconfiguration.konghq.com",
			APIVersion:          "v1alpha1",
			APIGroupPackagePath: "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1",
			OpsConfig: map[string]*config.EntityOpsConfig{
				"AIGatewayAuthStrategy": {SkipUnchangedUpdates: true},
			},
		})
		content, err := g.generateCRDType("CreateAIGatewayAuthStrategy", schema)
		require.NoError(t, err)
		assert.Contains(t, content, `Sync *configurationv1alpha1.SyncStatus `+"`"+`json:"sync,omitempty"`+"`")
		assert.Contains(t, content, `configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"`)
	})

	t.Run("uses the unqualified type in the configuration API group", func(t *testing.T) {
		t.Parallel()
		g := NewGenerator(Config{
			APIGroup:            "configuration.konghq.com",
			APIVersion:          "v1alpha1",
			APIGroupPackagePath: "github.com/kong/kong-operator/v2/api/configuration/v1alpha1",
			OpsConfig: map[string]*config.EntityOpsConfig{
				"AIGatewayAuthStrategy": {SkipUnchangedUpdates: true},
			},
		})
		content, err := g.generateCRDType("CreateAIGatewayAuthStrategy", schema)
		require.NoError(t, err)
		assert.Contains(t, content, `Sync *SyncStatus `+"`"+`json:"sync,omitempty"`+"`")
		assert.NotContains(t, content, `configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"`)
	})

	t.Run("omits status.sync without opt-in", func(t *testing.T) {
		t.Parallel()
		g := NewGenerator(Config{
			APIGroup:            "aiconfiguration.konghq.com",
			APIVersion:          "v1alpha1",
			APIGroupPackagePath: "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1",
		})
		content, err := g.generateCRDType("CreateAIGatewayAuthStrategy", schema)
		require.NoError(t, err)
		assert.NotContains(t, content, "Sync *")
		assert.NotContains(t, content, "configurationv1alpha1")
	})
}

func TestGenerateCRDFuncs_SkipUnchangedSyncStatusMethods(t *testing.T) {
	t.Parallel()

	schema := &parser.Schema{Name: "CreateAIGatewayAuthStrategy"}
	g := NewGenerator(Config{
		APIGroup:            "aiconfiguration.konghq.com",
		APIVersion:          "v1alpha1",
		APIGroupPackagePath: "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1",
		OpsConfig: map[string]*config.EntityOpsConfig{
			"AIGatewayAuthStrategy": {SkipUnchangedUpdates: true},
		},
		DataSources: map[string][]config.DataSourceConfig{
			"AIGatewayAuthStrategy": {{Path: "spec.apiSpec.openid-connect.config.clientSecret", Type: "Secret"}},
		},
	})
	content, err := g.generateCRDFuncs("CreateAIGatewayAuthStrategy", schema)
	require.NoError(t, err)
	assert.Contains(t, content, "func (obj *AIGatewayAuthStrategy) GetSyncStatus() *configurationv1alpha1.SyncStatus")
	assert.Contains(t, content, "func (obj *AIGatewayAuthStrategy) SetSyncStatus(s *configurationv1alpha1.SyncStatus)")
	assert.Contains(t, content, "func (obj *AIGatewayAuthStrategy) IsKonnectSyncPayloadSecretBearing() bool {\n\treturn true\n}")
}

func TestGenerateCRDFuncs_SkipUnchangedNotSecretBearing(t *testing.T) {
	t.Parallel()

	g := NewGenerator(Config{
		APIGroup:            "aiconfiguration.konghq.com",
		APIVersion:          "v1alpha1",
		APIGroupPackagePath: "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1",
		OpsConfig: map[string]*config.EntityOpsConfig{
			"AIGatewayConsumer": {SkipUnchangedUpdates: true},
		},
	})
	content, err := g.generateCRDFuncs("CreateAIGatewayConsumer", &parser.Schema{Name: "CreateAIGatewayConsumer"})
	require.NoError(t, err)
	assert.Contains(t, content, "func (obj *AIGatewayConsumer) IsKonnectSyncPayloadSecretBearing() bool {\n\treturn false\n}")
}

func TestGenerate_ReferencePathMustBeArrayOrDirectString(t *testing.T) {
	parsedWith := func(propType string) *parser.ParsedSpec {
		return &parser.ParsedSpec{
			RequestBodies: map[string]*parser.Schema{
				"CreateAIGatewayAgent": {
					Name: "CreateAIGatewayAgent",
					Properties: []*parser.Property{
						{Name: "policies", Type: propType},
					},
				},
			},
			Schemas: map[string]*parser.Schema{},
		}
	}

	t.Run("direct scalar string property succeeds as a single reference", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			References: map[string][]config.ReferenceConfig{
				"AIGatewayAgent": {{
					Path:       "spec.apiSpec.policies",
					Kinds:      []string{"AIGatewayPolicy"},
					ResolvesTo: "id",
				}},
			},
			OpsConfig: map[string]*config.EntityOpsConfig{
				"AIGatewayAgent": {
					Ops: map[string]*config.OpConfig{
						"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayAgentRequest"},
						"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayAgentRequest"},
					},
				},
			},
		})
		generated, err := g.Generate(parsedWith("string"))
		require.NoError(t, err)
		var content string
		for _, file := range generated {
			content += file.Content
		}
		// Pins the DirectScalarRef codegen shape so a silent revert to the
		// array-only resolver plumbing would fail this test.
		require.Contains(t, content, "refs := []AIGatewayPolicyRef{obj.Spec.APISpec.Policies}")
		require.Contains(t, content, `payload["policies"] = resolvedPolicies[0]`)
	})

	t.Run("non-array, non-string property errors", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			References: map[string][]config.ReferenceConfig{
				"AIGatewayAgent": {{
					Path:       "spec.apiSpec.policies",
					Kinds:      []string{"AIGatewayPolicy"},
					ResolvesTo: "id",
				}},
			},
		})
		_, err := g.Generate(parsedWith("object"))
		require.Error(t, err)
		require.Contains(t, err.Error(), "must be an array property")
	})

	t.Run("missing property errors", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			References: map[string][]config.ReferenceConfig{
				"AIGatewayAgent": {{
					Path:       "spec.apiSpec.doesnotexist",
					Kinds:      []string{"AIGatewayPolicy"},
					ResolvesTo: "id",
				}},
			},
		})
		_, err := g.Generate(parsedWith("string"))
		require.Error(t, err)
		require.Contains(t, err.Error(), "spec.apiSpec.doesnotexist")
		require.Contains(t, err.Error(), "does not match any field")
	})
}

func TestGenerateCRDType_NoObjectRefImportWhenUnneeded(t *testing.T) {
	schema := &parser.Schema{
		Name: "CreatePortal",
		Properties: []*parser.Property{
			{
				Name: "name",
				Type: "string",
			},
		},
	}

	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		CommonTypes: &config.CommonTypesConfig{
			ObjectRef: &config.ObjectRefConfig{
				Import: &config.ImportConfig{
					Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
					Alias: "commonv1alpha1",
				},
			},
		},
	})
	content, err := g.generateCRDType("CreatePortal", schema)
	require.NoError(t, err)
	// When there are no dependencies or ref properties, the import should
	// not be included to avoid unused import errors.
	assert.NotContains(t, content, "commonv1alpha1")
}

func TestGenerateCRDType_DoesNotGenerateHelperMethods(t *testing.T) {
	schema := &parser.Schema{
		Name: "CreatePortal",
		Properties: []*parser.Property{
			{
				Name: "labels",
				Type: "object",
				AdditionalProperties: &parser.Property{
					Name: "value",
					Type: "string",
				},
			},
		},
	}

	g := NewGenerator(Config{
		APIGroup:   "x-konnect.konghq.com",
		APIVersion: "v1alpha1",
	})

	content, err := g.generateCRDType("CreatePortal", schema)
	require.NoError(t, err)
	assert.NotContains(t, content, "GetKonnectLabels")
	assert.NotContains(t, content, "SetKonnectLabels")
	assert.NotContains(t, content, "GetKonnectStatus")
	assert.NotContains(t, content, "SetKonnectID")
	assert.NotContains(t, content, "konnectv1alpha2")
}

func TestGenerateCRDType_ParentRefWithoutReplacementReusesImmediateParentStatusField(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		CommonTypes: &config.CommonTypesConfig{
			ObjectRef: &config.ObjectRefConfig{
				Import: &config.ImportConfig{
					Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
					Alias: "commonv1alpha1",
				},
			},
		},
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"EventGatewayVirtualClusterConsumePolicy": {
				ParentEntityType: "EventGatewayVirtualCluster",
				ParentRef: &config.ParentRefConfig{
					FieldName: "eventGatewayVirtualClusterRef",
				},
			},
		},
	})

	schema := &parser.Schema{
		Name: "CreateEventGatewayVirtualClusterConsumePolicy",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "Gateway", AccessorEntityName: "EventGateway", FieldName: "GatewayRef", JSONName: "gateway_ref"},
			{ParamName: "virtualClusterId", EntityName: "VirtualCluster", AccessorEntityName: "EventGatewayVirtualCluster", FieldName: "VirtualClusterRef", JSONName: "virtual_cluster_ref"},
		},
	}

	content, err := g.generateCRDType("CreateEventGatewayVirtualClusterConsumePolicy", schema)
	require.NoError(t, err)
	assert.Contains(t, content, "EventGatewayVirtualClusterRef commonv1alpha1.ObjectRef")
	assert.Contains(t, content, "GatewayID *KonnectEntityRef")
	assert.Contains(t, content, "VirtualClusterID *KonnectEntityRef")
	assert.Contains(t, content, "VirtualClusterID *KonnectEntityRef `json:\"virtualClusterID,omitempty\"`")
	assert.NotContains(t, content, "EventGatewayVirtualCluster *KonnectEntityRef")
}

func TestGenerateCRDType_ParentRefIsImmutableOnceProgrammed(t *testing.T) {
	newGenerator := func(reconcilers map[string]*config.ReconcilerConfig) *Generator {
		return NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			CommonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
						Alias: "commonv1alpha1",
					},
				},
			},
			ReconcilerConfig: reconcilers,
		})
	}

	const rulePrefix = `// +kubebuilder:validation:XValidation:rule="!has(self.spec.`

	t.Run("configured parentRef", func(t *testing.T) {
		g := newGenerator(map[string]*config.ReconcilerConfig{
			"EventGatewayVirtualClusterConsumePolicy": {
				ParentEntityType: "EventGatewayVirtualCluster",
				ParentRef: &config.ParentRefConfig{
					FieldName: "eventGatewayVirtualClusterRef",
				},
			},
		})

		content, err := g.generateCRDType("CreateEventGatewayVirtualClusterConsumePolicy", &parser.Schema{
			Name: "CreateEventGatewayVirtualClusterConsumePolicy",
			Dependencies: []*parser.Dependency{
				{ParamName: "virtualClusterId", EntityName: "VirtualCluster", AccessorEntityName: "EventGatewayVirtualCluster", FieldName: "VirtualClusterRef", JSONName: "virtualClusterRef"},
			},
		})
		require.NoError(t, err)
		assert.Contains(t, content, rulePrefix+"eventGatewayVirtualClusterRef)")
		assert.Contains(t, content, `message="spec.eventGatewayVirtualClusterRef is immutable when an entity is already Programmed"`)
		// The suppressed OpenAPI-derived field must not get a rule of its own.
		assert.NotContains(t, content, rulePrefix+"virtualClusterRef)")
	})

	// Entities whose parent comes from an OpenAPI path parameter rather than a
	// parentRef override (e.g. KonnectConfigStore under
	// /v2/control-planes/{controlPlaneId}/config-stores) need the same rule: the
	// Konnect ID in status belongs to the old parent.
	t.Run("OpenAPI-derived parent dependency", func(t *testing.T) {
		g := newGenerator(nil)

		content, err := g.generateCRDType("CreateConfigStore", &parser.Schema{
			Name: "CreateConfigStore",
			Dependencies: []*parser.Dependency{
				{ParamName: "controlPlaneId", EntityName: "ControlPlane", FieldName: "ControlPlaneRef", JSONName: "controlPlaneRef"},
			},
		})
		require.NoError(t, err)
		assert.Contains(t, content, "ControlPlaneRef commonv1alpha1.ObjectRef")
		assert.Contains(t, content, rulePrefix+"controlPlaneRef)")
		assert.Contains(t, content, `message="spec.controlPlaneRef is immutable when an entity is already Programmed"`)
		// An object updated before any status is written has no self.status,
		// and self.status.conditions would fail with "no such key".
		assert.Contains(t, content, `rule="!has(self.spec.controlPlaneRef) || !has(self.status) || !has(self.status.conditions) ||`)
	})

	t.Run("root entity without a parent", func(t *testing.T) {
		g := newGenerator(nil)

		content, err := g.generateCRDType("CreatePortal", &parser.Schema{Name: "CreatePortal"})
		require.NoError(t, err)
		assert.NotContains(t, content, "is immutable when an entity is already Programmed")
	})
}

func TestGenerateConfigStoreCustomControlPlaneRef(t *testing.T) {
	t.Parallel()

	rc := &config.ReconcilerConfig{
		ParentEntityGVK: &config.EntityGVKConfig{
			Kind:    "KonnectGatewayControlPlane",
			Group:   "konnect.konghq.com",
			Version: "v1alpha2",
		},
		ParentRef: &config.ParentRefConfig{
			FieldName: "controlPlaneRef",
			TypeName:  "ConfigStoreControlPlaneRef",
		},
	}
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		CommonTypes: &config.CommonTypesConfig{
			ObjectRef: &config.ObjectRefConfig{
				Import: &config.ImportConfig{
					Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
					Alias: "commonv1alpha1",
				},
			},
		},
		ReconcilerConfig: map[string]*config.ReconcilerConfig{"KonnectConfigStore": rc},
	})
	schema := &parser.Schema{
		Name: "CreateKonnectConfigStore",
		Dependencies: []*parser.Dependency{{
			ParamName:  "controlPlaneId",
			EntityName: "ControlPlane",
			FieldName:  "ControlPlaneRef",
			JSONName:   "controlPlaneRef",
		}},
	}
	content, err := g.generateCRDType(schema.Name, schema)
	require.NoError(t, err)
	require.Contains(t, content, "ControlPlaneRef ConfigStoreControlPlaneRef")
	require.Contains(t, content, "ControlPlaneID *KonnectEntityRef")

	funcs, err := g.generateCRDFuncs(schema.Name, schema)
	require.NoError(t, err)
	require.Contains(t, funcs, "return obj.GetConfigStoreControlPlaneRef().ToObjectRef()")
	require.Contains(t, funcs, "ConfigStoreControlPlaneRefFromObjectRef(ref)")
	require.Contains(t, funcs, `Kind:    "KonnectGatewayControlPlane"`)
	require.Contains(t, funcs, "return ControlPlaneRefValidConditionType")
	require.NotContains(t, funcs, "OnPremAIGateway")
	require.NotContains(t, funcs, "SkipKonnectReconciliation")

	metadata := reconcilerEntityMetadata{
		EntityName:                 "KonnectConfigStore",
		EntityNameLowerCamel:       "konnectConfigStore",
		ParentEntityName:           "KonnectGatewayControlPlane",
		ParentRefFieldName:         "ControlPlaneRef",
		APIGroupPackagePath:        "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias:       "konnectv1alpha1",
		ParentAPIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha2",
		ParentAPIGroupPackageAlias: "konnectv1alpha2",
	}
	index, err := g.generateIndex(metadata, rc)
	require.NoError(t, err)
	require.Contains(t, index, "ref := ent.GetParentRef()")
	require.NotContains(t, index, "OnPremAIGateway")

	watch, err := g.generateWatch(metadata, rc)
	require.NoError(t, err)
	require.NotContains(t, watch, "SkipKonnectReconciliation")
	require.False(t, g.kindsSkippingKonnectReconciliation([]string{"KonnectConfigStore"})["KonnectConfigStore"])
}

func TestGenerateCRDType_FieldDescriptionOverride(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		FieldConfig: &config.Config{Entities: map[string]*config.EntityConfig{
			"Portal": {Fields: map[string]*config.FieldConfig{
				"spec": {Fields: map[string]*config.FieldConfig{
					"apiSpec": {Fields: map[string]*config.FieldConfig{
						"name": {Description: "Overridden description."},
					}},
				}},
			}},
		}},
	})

	content, err := g.generateCRDType("CreatePortal", &parser.Schema{
		Name: "CreatePortal",
		Properties: []*parser.Property{
			{Name: "name", Type: "string", Description: "OpenAPI description."},
			{Name: "title", Type: "string", Description: "Kept description."},
		},
	})
	require.NoError(t, err)
	assert.Contains(t, content, "// Overridden description.")
	assert.NotContains(t, content, "OpenAPI description.")
	assert.Contains(t, content, "// Kept description.")
}

func TestGenerateCRDType_FieldDescriptionOverrideRejectedForRootUnion(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		FieldConfig: &config.Config{Entities: map[string]*config.EntityConfig{
			"Portal": {Fields: map[string]*config.FieldConfig{
				"spec": {Fields: map[string]*config.FieldConfig{
					"apiSpec": {Fields: map[string]*config.FieldConfig{
						"name": {Description: "Overridden description."},
					}},
				}},
			}},
		}},
	})

	_, err := g.generateCRDType("CreatePortal", &parser.Schema{
		Name:          "CreatePortal",
		OneOf:         []*parser.Property{{RefName: "PortalA"}},
		Discriminator: "type",
	})
	require.ErrorContains(t, err, "_description on spec.apiSpec.name isn't supported for entities whose schema is a root union")
}

func TestGenerateCRDType_EmitsInlineAPISpecTypes(t *testing.T) {
	schema := &parser.Schema{
		Name: "CreatePortalCustomization",
		Properties: []*parser.Property{
			{
				Name: "menu",
				Type: "object",
				Properties: []*parser.Property{
					{
						Name: "title",
						Type: "string",
					},
				},
			},
		},
	}

	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
	})

	content, err := g.generateCRDType("CreatePortalCustomization", schema)
	require.NoError(t, err)
	assert.Contains(t, content, "Menu Menu `json:\"menu,omitzero\"`") //nolint:dupword
	assert.Contains(t, content, "type Menu struct {")
	assert.Contains(t, content, "Title string `json:\"title,omitzero\"`")
}

func TestGenerateCRDType_ImportsForUnionInInlineObject(t *testing.T) {
	inlineConfig := func(nested *parser.Property) *parser.Schema {
		return &parser.Schema{
			Name: "CreateAIGatewayAgentRequest",
			Properties: []*parser.Property{
				{
					Name:       "config",
					Type:       "object",
					Properties: []*parser.Property{{Name: "url", Type: "string"}, nested},
				},
			},
		}
	}

	g := NewGenerator(Config{
		APIGroup:   "aiconfiguration.konghq.com",
		APIVersion: "v1alpha1",
	})

	t.Run("union in inline object", func(t *testing.T) {
		content, err := g.generateCRDType("CreateAIGatewayAgentRequest", inlineConfig(&parser.Property{
			Name: "balancer",
			OneOf: []*parser.Property{
				{RefName: "AIGatewayUpstreamBalancerRoundRobinConfig"},
				{RefName: "AIGatewayUpstreamBalancerLeastConnectionsConfig"},
			},
			Discriminator: "algorithm",
			DiscriminatorMapping: map[string]string{
				"round-robin":       "AIGatewayUpstreamBalancerRoundRobinConfig",
				"least-connections": "AIGatewayUpstreamBalancerLeastConnectionsConfig",
			},
		}))
		require.NoError(t, err)
		assert.Contains(t, content, "func (u ConfigBalancer) MarshalJSON() ([]byte, error) {")
		assert.Contains(t, content, "\t\"encoding/json\"\n\t\"fmt\"\n")
		_, err = format.Source([]byte(content))
		require.NoError(t, err)
	})

	t.Run("inline object without union", func(t *testing.T) {
		content, err := g.generateCRDType("CreateAIGatewayAgentRequest", inlineConfig(&parser.Property{Name: "path", Type: "string"}))
		require.NoError(t, err)
		assert.NotContains(t, content, "\"encoding/json\"")
		assert.NotContains(t, content, "\"fmt\"")
	})
}

func TestGenerateCRDFuncs_GeneratesKonnectLabelAccessors(t *testing.T) {
	t.Run("referenced labels map type", func(t *testing.T) {
		schema := &parser.Schema{
			Name: "CreatePortal",
			Properties: []*parser.Property{
				{
					Name:    "labels",
					Type:    "object",
					RefName: "LabelsUpdate",
					AdditionalProperties: &parser.Property{
						Name: "value",
						Type: "string",
					},
				},
			},
		}

		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
		})

		content, err := g.generateCRDFuncs("CreatePortal", schema)
		require.NoError(t, err)
		assert.Contains(t, content, "func (obj *Portal) GetKonnectLabels() map[string]string {")
		assert.Contains(t, content, "if obj.Spec.APISpec.Labels == nil {")
		assert.Contains(t, content, "labels[key] = string(value)")
		assert.Contains(t, content, "converted := make(LabelsUpdate, len(labels))")
		assert.Contains(t, content, "converted[key] = LabelsUpdateValue(value)")
		assert.Contains(t, content, "obj.Spec.APISpec.Labels = converted")
	})

	t.Run("inline labels map type", func(t *testing.T) {
		schema := &parser.Schema{
			Name: "CreatePortal",
			Properties: []*parser.Property{
				{
					Name: "labels",
					Type: "object",
					AdditionalProperties: &parser.Property{
						Name: "value",
						Type: "string",
					},
				},
			},
		}

		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
		})

		content, err := g.generateCRDFuncs("CreatePortal", schema)
		require.NoError(t, err)
		assert.Contains(t, content, "converted := make(map[string]string, len(labels))")
		assert.Contains(t, content, "converted[key] = string(value)")
	})

	t.Run("labels on the variants of a root union", func(t *testing.T) {
		labels := &parser.Property{Name: "labels", Type: "object", RefName: "Labels", AdditionalProperties: &parser.Property{Name: "value", Type: "string"}}
		withLabels := &parser.Schema{Name: "DecryptPolicy", Properties: []*parser.Property{{Name: "name", Type: "string"}, labels}}
		withoutLabels := &parser.Schema{Name: "SkipPolicy", Properties: []*parser.Property{{Name: "name", Type: "string"}}}
		schema := &parser.Schema{
			Name: "CreateConsumePolicy",
			OneOf: []*parser.Property{
				{RefName: "DecryptPolicy"},
				{RefName: "SkipPolicy"},
			},
			DiscriminatorMapping: map[string]string{"decrypt": "DecryptPolicy", "skip": "SkipPolicy"},
		}

		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
		})
		g.parsed = &parser.ParsedSpec{Schemas: map[string]*parser.Schema{"DecryptPolicy": withLabels, "SkipPolicy": withoutLabels}}

		content, err := g.generateCRDFuncs("CreateConsumePolicy", schema)
		require.NoError(t, err)
		_, err = format.Source([]byte(content))
		require.NoError(t, err)
		assert.Contains(t, content, "func (obj *ConsumePolicy) GetKonnectLabels() map[string]string {")
		assert.Contains(t, content, "if variant := obj.Spec.APISpec.ConsumePolicyConfig.Decrypt; variant != nil {\n\t\t\treturn konnectLabelsOf(variant.Labels)")
		assert.NotContains(t, content, "ConsumePolicyConfig.Skip; variant", "a variant without labels isn't read")
		assert.NotContains(t, content, "SetKonnectLabels")
	})

	t.Run("without labels field", func(t *testing.T) {
		schema := &parser.Schema{
			Name: "CreatePortal",
			Properties: []*parser.Property{
				{
					Name: "name",
					Type: "string",
				},
			},
		}

		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
		})

		content, err := g.generateCRDFuncs("CreatePortal", schema)
		require.NoError(t, err)
		assert.NotContains(t, content, "GetKonnectLabels")
		assert.NotContains(t, content, "SetKonnectLabels")
	})
}

func TestGenerateCommonTypes_KonnectLabelsOfOnlyForUnionLabels(t *testing.T) {
	labels := &parser.Property{Name: "labels", Type: "object", RefName: "Labels", AdditionalProperties: &parser.Property{Name: "value", Type: "string"}}
	union := func(variant *parser.Schema) *parser.ParsedSpec {
		return &parser.ParsedSpec{
			Schemas: map[string]*parser.Schema{"DecryptPolicy": variant},
			RequestBodies: map[string]*parser.Schema{"CreateConsumePolicy": {
				Name:                 "CreateConsumePolicy",
				OneOf:                []*parser.Property{{RefName: "DecryptPolicy"}},
				DiscriminatorMapping: map[string]string{"decrypt": "DecryptPolicy"},
			}},
		}
	}
	for _, tc := range []struct {
		name   string
		parsed *parser.ParsedSpec
		want   bool
	}{
		{name: "a union variant has labels", parsed: union(&parser.Schema{Properties: []*parser.Property{{Name: "name", Type: "string"}, labels}}), want: true},
		{name: "no union variant has labels", parsed: union(&parser.Schema{Properties: []*parser.Property{{Name: "name", Type: "string"}}})},
		{name: "labels outside a union", parsed: &parser.ParsedSpec{RequestBodies: map[string]*parser.Schema{
			"CreatePortal": {Name: "CreatePortal", Properties: []*parser.Property{labels}},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGenerator(Config{APIGroup: "x-konnect.konghq.com", APIVersion: "v1alpha1"})
			g.parsed = tc.parsed
			content, err := g.generateCommonTypes(nil)
			require.NoError(t, err)
			_, err = format.Source([]byte(content))
			require.NoError(t, err)
			assert.Equal(t, tc.want, strings.Contains(content, "func konnectLabelsOf["))
		})
	}
}

func TestGenerateCRDFuncs_GeneratesKonnectFuncs(t *testing.T) {
	schema := &parser.Schema{
		Name: "CreatePortal",
		Properties: []*parser.Property{{
			Name: "name",
			Type: "string",
		}},
	}

	t.Run("default Konnect status return type", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
		})

		content, err := g.generateCRDFuncs("CreatePortal", schema)
		require.NoError(t, err)
		assert.Contains(t, content, `metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"`)
		assert.Contains(t, content, `konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"`)
		assert.Contains(t, content, "func (obj *Portal) GetKonnectStatus() *konnectv1alpha2.KonnectEntityStatus {")
		assert.Contains(t, content, "return &obj.Status.KonnectEntityStatus")
		assert.Contains(t, content, "func (obj *Portal) SetKonnectID(id string) {")
		assert.Contains(t, content, "obj.Status.ID = id")
		assert.Contains(t, content, `func (obj *Portal) GetKonnectID() string {`)
		assert.Contains(t, content, `func (obj Portal) GetTypeName() string {`)
		assert.Contains(t, content, `func (obj PortalList) GetItems() []Portal {`)
		assert.Contains(t, content, `func (obj *Portal) GetConditions() []metav1.Condition {`)
		assert.Contains(t, content, `func (obj *Portal) SetConditions(conditions []metav1.Condition) {`)
		assert.NotContains(t, content, `SetParentID(id string)`)
	})

	t.Run("reconciler entities include lifecycle helpers in the same file", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
			ReconcilerConfig: map[string]*config.ReconcilerConfig{
				"Portal": {
					IsRoot: new(true),
				},
			},
		})

		content, err := g.generateCRDFuncs("CreatePortal", schema)
		require.NoError(t, err)
		assert.Contains(t, content, `metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"`)
		assert.Contains(t, content, `func (obj *Portal) GetKonnectID() string {`)
		assert.Contains(t, content, `func (obj Portal) GetTypeName() string {`)
		assert.Contains(t, content, `func (obj PortalList) GetItems() []Portal {`)
		assert.Contains(t, content, `func (obj *Portal) GetConditions() []metav1.Condition {`)
		assert.Contains(t, content, `func (obj *Portal) SetConditions(conditions []metav1.Condition) {`)
		assert.Contains(t, content, `func (obj *Portal) GetKonnectAPIAuthConfigurationRef() konnectv1alpha2.ControlPlaneKonnectAPIAuthConfigurationRef {`)
		assert.Contains(t, content, `Namespace: obj.Spec.KonnectConfiguration.APIAuthConfigurationRef.Namespace,`)
	})

	t.Run("non-root reconciler entities omit auth accessors", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
			ReconcilerConfig: map[string]*config.ReconcilerConfig{
				"PortalTeam": {},
			},
		})

		content, err := g.generateCRDFuncs("CreatePortalTeam", schema)
		require.NoError(t, err)
		assert.Contains(t, content, `func (obj *PortalTeam) GetKonnectID() string {`)
		assert.Contains(t, content, `func (obj PortalTeam) GetTypeName() string {`)
		assert.Contains(t, content, `func (obj PortalTeamList) GetItems() []PortalTeam {`)
		assert.Contains(t, content, `func (obj *PortalTeam) GetConditions() []metav1.Condition {`)
		assert.Contains(t, content, `func (obj *PortalTeam) SetConditions(conditions []metav1.Condition) {`)
		assert.NotContains(t, content, `GetKonnectAPIAuthConfigurationRef`)
	})

	t.Run("dependency-backed child entities get parent ID accessors", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
			ReconcilerConfig: map[string]*config.ReconcilerConfig{
				"PortalTeam": {},
			},
		})

		schemaWithDependency := &parser.Schema{
			Name: "CreatePortalTeam",
			Dependencies: []*parser.Dependency{{
				EntityName: "Portal",
				FieldName:  "PortalRef",
				JSONName:   "portalRef",
			}},
		}

		content, err := g.generateCRDFuncs("CreatePortalTeam", schemaWithDependency)
		require.NoError(t, err)
		assert.Contains(t, content, `func (obj *PortalTeam) GetPortalID() string {`)
		assert.Contains(t, content, `func (obj *PortalTeam) SetPortalID(id string) {`)
		assert.Contains(t, content, `func (obj *PortalTeam) SetParentID(id string) {`)
		assert.Contains(t, content, `obj.SetPortalID(id)`)
	})

	t.Run("shared persistence file emits singleton no-ID override", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
			ReconcilerConfig: map[string]*config.ReconcilerConfig{
				"Portal":             {},
				"PortalCustomDomain": {},
			},
		})

		parsed := &parser.ParsedSpec{
			RequestBodies: map[string]*parser.Schema{
				"CreatePortal": {
					Name:      "CreatePortal",
					RespHasID: true,
				},
				"CreatePortalCustomDomain": {
					Name: "CreatePortalCustomDomain",
					Dependencies: []*parser.Dependency{{
						EntityName: "Portal",
						ParamName:  "portalId",
					}},
					DeletePathParams: []string{"portalId"},
					UpdatePathParams: []string{"portalId"},
					RespHasID:        false,
				},
			},
		}

		file, err := g.generateKonnectEntityPersistenceFile(parsed)
		require.NoError(t, err)
		require.NotNil(t, file)
		assert.Equal(t, "zz_generated_konnect_entity_persistence.go", file.Name)
		assert.Contains(t, file.Content, "func (*Portal) PersistsKonnectID() bool {\n\treturn true\n}")
		assert.Contains(t, file.Content, "func (*PortalCustomDomain) PersistsKonnectID() bool {\n\treturn false\n}")
	})

	t.Run("dependency-backed child entities get root ref accessor", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			CommonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
						Alias: "commonv1alpha1",
					},
				},
			},
		})

		schemaWithDependency := &parser.Schema{
			Name: "CreatePortalTeam",
			Dependencies: []*parser.Dependency{{
				EntityName: "Portal",
				FieldName:  "PortalRef",
				JSONName:   "portal_ref",
			}},
		}

		content, err := g.generateCRDFuncs("CreatePortalTeam", schemaWithDependency)
		require.NoError(t, err)
		assert.Contains(t, content, `commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"`)
		assert.Contains(t, content, `func (obj *PortalTeam) GetPortalRef() commonv1alpha1.ObjectRef {`)
		assert.Contains(t, content, `return obj.Spec.PortalRef`)
		assert.Contains(t, content, `func (obj *PortalTeam) GetParentRef() commonv1alpha1.ObjectRef {`)
		assert.Contains(t, content, `return obj.GetPortalRef()`)
		assert.Contains(t, content, `func (obj *PortalTeam) SetParentID(id string) {`)
		assert.Contains(t, content, `obj.SetPortalID(id)`)
		assert.Contains(t, content, `func (obj *PortalTeam) GetStatusConditionTypeParentRefValid() string {`)
		assert.Contains(t, content, `return PortalRefValidConditionType`)
		assert.Contains(t, content, `func (obj *PortalTeam) GetStatusConditionReasonParentRefValid() string {`)
		assert.Contains(t, content, `return PortalRefReasonValid`)
		assert.Contains(t, content, `func (obj *PortalTeam) GetStatusConditionReasonParentRefInvalid() string {`)
		assert.Contains(t, content, `return PortalRefReasonInvalid`)
		assert.Contains(t, content, `func (obj *PortalTeam) GetStatusConditionReasonParentRefNotProgrammed() string {`)
		assert.Contains(t, content, `return PortalRefReasonNotProgrammed`)
	})

	t.Run("event gateway child entities get event gateway ref accessor alias", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			CommonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
						Alias: "commonv1alpha1",
					},
				},
			},
		})

		schemaWithDependency := &parser.Schema{
			Name: "CreateEventGatewayDataPlaneCertificate",
			Dependencies: []*parser.Dependency{{
				EntityName:         "Gateway",
				AccessorEntityName: "EventGateway",
				FieldName:          "GatewayRef",
				JSONName:           "gateway_ref",
			}},
		}

		content, err := g.generateCRDFuncs("CreateEventGatewayDataPlaneCertificate", schemaWithDependency)
		require.NoError(t, err)
		assert.Contains(t, content, `func (obj *EventGatewayDataPlaneCertificate) GetGatewayRef() commonv1alpha1.ObjectRef {`)
		assert.Contains(t, content, `func (obj *EventGatewayDataPlaneCertificate) GetEventGatewayRef() commonv1alpha1.ObjectRef {`)
		assert.Contains(t, content, `return obj.Spec.GatewayRef`)
		assert.Contains(t, content, `func (obj *EventGatewayDataPlaneCertificate) GetParentRef() commonv1alpha1.ObjectRef {`)
		assert.Contains(t, content, `return obj.GetEventGatewayRef()`)
		assert.Contains(t, content, `func (obj *EventGatewayDataPlaneCertificate) SetParentID(id string) {`)
		assert.Contains(t, content, `obj.SetGatewayID(id)`)
		assert.Contains(t, content, `func (obj *EventGatewayDataPlaneCertificate) GetStatusConditionTypeParentRefValid() string {`)
		assert.Contains(t, content, `return EventGatewayRefValidConditionType`)
		assert.Contains(t, content, `func (obj *EventGatewayDataPlaneCertificate) GetStatusConditionReasonParentRefValid() string {`)
		assert.Contains(t, content, `return EventGatewayRefReasonValid`)
		assert.Contains(t, content, `func (obj *EventGatewayDataPlaneCertificate) GetStatusConditionReasonParentRefInvalid() string {`)
		assert.Contains(t, content, `return EventGatewayRefReasonInvalid`)
		assert.Contains(t, content, `func (obj *EventGatewayDataPlaneCertificate) GetStatusConditionReasonParentRefNotProgrammed() string {`)
		assert.Contains(t, content, `return EventGatewayRefReasonNotProgrammed`)
	})

	t.Run("parent ref without replacement reuses immediate parent status field", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			CommonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
						Alias: "commonv1alpha1",
					},
				},
			},
			ReconcilerConfig: map[string]*config.ReconcilerConfig{
				"EventGatewayVirtualClusterConsumePolicy": {
					ParentEntityType: "EventGatewayVirtualCluster",
					ParentRef: &config.ParentRefConfig{
						FieldName: "eventGatewayVirtualClusterRef",
					},
				},
			},
		})

		schemaWithDependencies := &parser.Schema{
			Name: "CreateEventGatewayVirtualClusterConsumePolicy",
			Dependencies: []*parser.Dependency{
				{EntityName: "Gateway", AccessorEntityName: "EventGateway", FieldName: "GatewayRef", JSONName: "gateway_ref"},
				{EntityName: "VirtualCluster", AccessorEntityName: "EventGatewayVirtualCluster", FieldName: "VirtualClusterRef", JSONName: "virtual_cluster_ref"},
			},
		}

		content, err := g.generateCRDFuncs("CreateEventGatewayVirtualClusterConsumePolicy", schemaWithDependencies)
		require.NoError(t, err)
		assert.Contains(t, content, `func (obj *EventGatewayVirtualClusterConsumePolicy) GetEventGatewayVirtualClusterRef() commonv1alpha1.ObjectRef {`)
		assert.Contains(t, content, `return obj.Spec.EventGatewayVirtualClusterRef`)
		assert.Contains(t, content, `func (obj *EventGatewayVirtualClusterConsumePolicy) GetParentRef() commonv1alpha1.ObjectRef {`)
		assert.Contains(t, content, `return obj.GetEventGatewayVirtualClusterRef()`)
		assert.Contains(t, content, `func (obj *EventGatewayVirtualClusterConsumePolicy) SetParentID(id string) {`)
		assert.Contains(t, content, `obj.SetVirtualClusterID(id)`)
		assert.Contains(t, content, `return EventGatewayVirtualClusterRefValidConditionType`)
		assert.NotContains(t, content, `func (obj *EventGatewayVirtualClusterConsumePolicy) GetEventGatewayVirtualClusterID() string {`)
		assert.NotContains(t, content, `func (obj *EventGatewayVirtualClusterConsumePolicy) SetEventGatewayVirtualClusterID(id string) {`)
	})

	t.Run("multi-parent child without parent ref still gets ancestor setter", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			CommonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{
						Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
						Alias: "commonv1alpha1",
					},
				},
			},
			ReconcilerConfig: map[string]*config.ReconcilerConfig{
				"EventGatewayListenerPolicy": {
					ParentEntityType:    "EventGatewayListener",
					AncestorEntityTypes: []string{"KonnectEventGateway"},
				},
			},
		})

		schemaWithDependencies := &parser.Schema{
			Name: "CreateEventGatewayListenerPolicy",
			Dependencies: []*parser.Dependency{
				{EntityName: "Gateway", AccessorEntityName: "EventGateway", FieldName: "GatewayRef", JSONName: "gateway_ref"},
				{EntityName: "EventGatewayListener", AccessorEntityName: "EventGatewayListener", FieldName: "EventGatewayListenerRef", JSONName: "event_gateway_listener_ref"},
			},
		}

		content, err := g.generateCRDFuncs("CreateEventGatewayListenerPolicy", schemaWithDependencies)
		require.NoError(t, err)
		assert.Contains(t, content, `func (obj *EventGatewayListenerPolicy) GetAncestorIDs() map[string]string {`)
		assert.Contains(t, content, `m["KonnectEventGateway"] = obj.Status.GatewayID.ID`)
		assert.Contains(t, content, `func (obj *EventGatewayListenerPolicy) SetAncestorID(kind, id string) {`)
		assert.Contains(t, content, `case "KonnectEventGateway":`)
		assert.Contains(t, content, `obj.SetGatewayID(id)`)
	})

	t.Run("cross-group parent gvk uses configured group", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "configuration.konghq.com",
			APIVersion: "v1alpha1",
			ReconcilerConfig: map[string]*config.ReconcilerConfig{
				"EventGatewayListener": {
					ParentEntityGVK: &config.EntityGVKConfig{
						Kind:  "KonnectEventGateway",
						Group: "konnect.konghq.com",
					},
				},
			},
		})

		schemaWithDependencies := &parser.Schema{
			Name: "CreateEventGatewayListener",
			Dependencies: []*parser.Dependency{
				{EntityName: "Gateway", AccessorEntityName: "EventGateway", FieldName: "GatewayRef", JSONName: "gateway_ref"},
			},
		}

		content, err := g.generateCRDFuncs("CreateEventGatewayListener", schemaWithDependencies)
		require.NoError(t, err)
		assert.Contains(t, content, `return schema.GroupVersionKind{`)
		assert.Contains(t, content, `Group:   "konnect.konghq.com",`)
		assert.Contains(t, content, `Version: GroupVersion.Version,`)
		assert.Contains(t, content, `Kind:    "KonnectEventGateway",`)
	})

	t.Run("root ref accessor uses last (immediate) dependency", func(t *testing.T) {
		// For multi-parent entities, only the immediate (last) parent is exposed
		// in Spec as a Ref field. Transitive parents (earlier in URL order) have
		// their IDs cached in Status and are NOT exposed as Ref accessors.
		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
		})

		schemaWithDependencies := &parser.Schema{
			Name: "CreatePortalTeamDeveloper",
			Dependencies: []*parser.Dependency{
				{
					EntityName: "Portal",
					FieldName:  "PortalRef",
					JSONName:   "portal_ref",
				},
				{
					EntityName: "Team",
					FieldName:  "TeamRef",
					JSONName:   "team_ref",
				},
			},
		}

		content, err := g.generateCRDFuncs("CreatePortalTeamDeveloper", schemaWithDependencies)
		require.NoError(t, err)
		// Team is the immediate (last) parent → its Ref accessor is generated.
		assert.Contains(t, content, `func (obj *PortalTeamDeveloper) GetTeamRef() ObjectRef {`)
		// Portal is a transitive parent → no GetPortalRef accessor.
		assert.NotContains(t, content, `func (obj *PortalTeamDeveloper) GetPortalRef() ObjectRef {`)
		assert.Contains(t, content, `func (obj *PortalTeamDeveloper) GetParentRef() ObjectRef {`)
		assert.Contains(t, content, `return obj.GetTeamRef()`)
		// SetParentID delegates to the immediate (last) parent only.
		assert.Contains(t, content, `func (obj *PortalTeamDeveloper) SetParentID(id string) {`)
		assert.Contains(t, content, `obj.SetTeamID(id)`)
		assert.NotContains(t, content, `obj.SetPortalID(id)`)
		// Condition methods use the immediate parent prefix (Team, not Portal).
		assert.Contains(t, content, `return TeamRefValidConditionType`)
		assert.Contains(t, content, `return TeamRefReasonValid`)
		assert.Contains(t, content, `return TeamRefReasonInvalid`)
		assert.Contains(t, content, `return TeamRefReasonNotProgrammed`)
		assert.NotContains(t, content, `return PortalRefValidConditionType`)
	})

	t.Run("root entity without parent gets no status condition methods", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
		})

		rootSchema := &parser.Schema{
			Name:         "CreatePortal",
			Dependencies: []*parser.Dependency{},
		}

		content, err := g.generateCRDFuncs("CreatePortal", rootSchema)
		require.NoError(t, err)
		assert.NotContains(t, content, `GetStatusConditionTypeParentRefValid`)
		assert.NotContains(t, content, `GetStatusConditionReasonParentRefValid`)
		assert.NotContains(t, content, `GetStatusConditionReasonParentRefInvalid`)
		assert.NotContains(t, content, `GetStatusConditionReasonParentRefNotProgrammed`)
	})
}

func TestGenerate_GeneratesFuncsFile(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "x-konnect.konghq.com",
		APIVersion: "v1alpha1",
	})

	files, err := g.Generate(&parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreatePortal": {
				Name: "CreatePortal",
				Properties: []*parser.Property{{
					Name: "name",
					Type: "string",
				}},
			},
		},
	})
	require.NoError(t, err)

	var fileNames []string
	for _, file := range files {
		fileNames = append(fileNames, file.Name)
	}

	assert.Contains(t, fileNames, "zz_generated_portal_types.go")
	assert.Contains(t, fileNames, "zz_generated_portal_funcs.go")
}

func TestGenerateCRDType_WithRootUnionGeneratesSafeUnmarshal(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
	})

	schema := &parser.Schema{
		Name:          "CreateEventGatewayListenerPolicy",
		Discriminator: "type",
		OneOf: []*parser.Property{
			{RefName: "EventGatewayTLSListenerPolicy"},
			{RefName: "ForwardToVirtualClusterPolicy"},
		},
		DiscriminatorMapping: map[string]string{
			"EventGatewayTLSListen": "EventGatewayTLSListenerPolicy",
			"ForwardToVirtualClust": "ForwardToVirtualClusterPolicy",
		},
	}

	content, err := g.generateCRDType("CreateEventGatewayListenerPolicy", schema)
	require.NoError(t, err)

	assert.Contains(t, content, "func (u *EventGatewayListenerPolicyConfig) UnmarshalJSON(data []byte) error {")
	assert.Contains(t, content, `return fmt.Errorf("unmarshaling EventGatewayListenerPolicyConfig: nil receiver")`)
	assert.Contains(t, content, "func (s *EventGatewayListenerPolicyAPISpec) MarshalJSON() ([]byte, error) {")
	assert.Contains(t, content, `return []byte("{}"), nil`)
	assert.Contains(t, content, `return nil, fmt.Errorf("marshaling EventGatewayListenerPolicyAPISpec: %w", err)`)
	assert.Contains(t, content, "func (s *EventGatewayListenerPolicyAPISpec) UnmarshalJSON(data []byte) error {")
	assert.Contains(t, content, "aux.EventGatewayListenerPolicyConfig = &EventGatewayListenerPolicyConfig{}")
	assert.Contains(t, content, "aux.EventGatewayListenerPolicyConfig = nil")
	assert.Contains(t, content, `return fmt.Errorf("unmarshaling EventGatewayListenerPolicyAPISpec: %w", err)`)

	_, err = format.Source([]byte(content))
	require.NoError(t, err)
}

func TestGenerateCRDType_DoesNotImportAPIExtensionsForReferencedJSONOnly(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
	})

	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"ReferencedJSONSchema": {
				Name: "ReferencedJSONSchema",
				Properties: []*parser.Property{
					{
						Name: "payload",
						Type: "object",
						AdditionalProperties: &parser.Property{
							Type:                 "object",
							AdditionalProperties: &parser.Property{Type: "string"},
						},
					},
				},
			},
		},
	}
	g.parsed = parsed

	schema := &parser.Schema{
		Name: "CreateExample",
		Properties: []*parser.Property{
			{Name: "config", RefName: "ReferencedJSONSchema"},
		},
	}

	content, err := g.generateCRDType("CreateExample", schema)
	require.NoError(t, err)

	assert.NotContains(t, content, `apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"`)
}

func TestGenerateEntityFiles_GeneratesUnionTypeTests(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
	})

	schema := &parser.Schema{
		Name:          "CreateEventGatewayListenerPolicy",
		Discriminator: "type",
		OneOf: []*parser.Property{
			{RefName: "EventGatewayTLSListenerPolicy"},
			{RefName: "ForwardToVirtualClusterPolicy"},
		},
		DiscriminatorMapping: map[string]string{
			"EventGatewayTLSListen": "EventGatewayTLSListenerPolicy",
			"ForwardToVirtualClust": "ForwardToVirtualClusterPolicy",
		},
	}

	files, err := g.generateEntityFiles("CreateEventGatewayListenerPolicy", "EventGatewayListenerPolicy", schema)
	require.NoError(t, err)

	var testFile GeneratedFile
	for _, file := range files {
		if file.Name == "zz_generated_eventgatewaylistenerpolicy_types_test.go" {
			testFile = file
			break
		}
	}
	require.NotEmpty(t, testFile.Name)
	assert.Contains(t, testFile.Content, "func TestEventGatewayListenerPolicyConfigUnmarshalJSON_NilReceiver")
	assert.Contains(t, testFile.Content, "func TestEventGatewayListenerPolicyAPISpecMarshalJSON_NilInlineUnion")
	assert.Contains(t, testFile.Content, "func TestEventGatewayListenerPolicyAPISpecUnmarshalJSON_DecodesUnionFields")
	assert.Contains(t, testFile.Content, "json.Unmarshal(tt.payload, &target)")
	assert.Contains(t, testFile.Content, "payload, err := json.Marshal(target)")

	_, err = format.Source([]byte(testFile.Content))
	require.NoError(t, err)
}

func TestGenerateSharedFiles_GeneratesSchemaUnionTests(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
	})

	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"ForwardToVirtualClusterPolicy": {
				Name: "ForwardToVirtualClusterPolicy",
				Properties: []*parser.Property{
					{
						Name: "config",
						OneOf: []*parser.Property{
							{RefName: "ForwardToClusterByPortMappingConfig"},
							{RefName: "ForwardToClusterBySNIConfig"},
						},
						Discriminator: "type",
						DiscriminatorMapping: map[string]string{
							"port_mapping": "ForwardToClusterByPortMappingConfig",
							"sni":          "ForwardToClusterBySNIConfig",
						},
					},
				},
			},
		},
	}

	files, err := g.generateSharedFiles(parsed, map[string]bool{"ForwardToVirtualClusterPolicy": true}, nil)
	require.NoError(t, err)

	var schemaFile GeneratedFile
	var schemaTestFile GeneratedFile
	for _, file := range files {
		switch file.Name {
		case "zz_generated_schema_types.go":
			schemaFile = file
		case "zz_generated_schema_types_test.go":
			schemaTestFile = file
		}
	}

	require.NotEmpty(t, schemaFile.Name)
	require.NotEmpty(t, schemaTestFile.Name)
	assert.Contains(t, schemaFile.Content, "func (s *ForwardToVirtualClusterPolicy) UnmarshalJSON(data []byte) error {")
	assert.Contains(t, schemaFile.Content, "aux.Config = &ForwardToVirtualClusterPolicyConfig{}")
	assert.Contains(t, schemaTestFile.Content, "func TestForwardToVirtualClusterPolicyConfigUnmarshalJSON_NilReceiver")
	assert.Contains(t, schemaTestFile.Content, "func TestForwardToVirtualClusterPolicyUnmarshalJSON_DecodesUnionFields")

	_, err = format.Source([]byte(schemaFile.Content))
	require.NoError(t, err)

	_, err = format.Source([]byte(schemaTestFile.Content))
	require.NoError(t, err)
}

func TestGenerateSchemaTypesTests_UsesMatchingJSONShapesForAnonymousUnionVariants(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
	})

	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EventGatewayParsedRecordDecryptionSelector": {
				Name: "EventGatewayParsedRecordDecryptionSelector",
				Properties: []*parser.Property{
					{
						Name: "paths",
						OneOf: []*parser.Property{
							{Name: "Variant", Type: "array", Items: &parser.Property{Type: "object"}},
							{Name: "Variant", Type: "string"},
						},
					},
				},
			},
		},
	}

	content := g.generateSchemaTypesTests(map[string]bool{"EventGatewayParsedRecordDecryptionSelector": true}, parsed)

	assert.Contains(t, content, `payload: []byte("{\"paths\":{\"type\":\"variant1\",\"variant1\":[]}}")`)
	assert.Contains(t, content, `payload: []byte("{\"paths\":{\"type\":\"variant2\",\"variant2\":\"\"}}")`)

	_, err := format.Source([]byte(content))
	require.NoError(t, err)
}

func TestGenerateSchemaTypes_OmitsDiscriminatorFieldOnUnionMembersOnly(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
	})

	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreateRootUnion": {
				Name:          "CreateRootUnion",
				Discriminator: "type",
				OneOf: []*parser.Property{
					{RefName: "RootVariantAlpha"},
					{RefName: "RootVariantBeta"},
				},
				DiscriminatorMapping: map[string]string{
					"alpha": "RootVariantAlpha",
					"beta":  "RootVariantBeta",
				},
			},
			"CreatePropertyUnion": {
				Name: "CreatePropertyUnion",
				Properties: []*parser.Property{
					{
						Name:          "config",
						Discriminator: "type",
						OneOf: []*parser.Property{
							{RefName: "PropertyVariantAlpha"},
							{RefName: "PropertyVariantBeta"},
						},
						DiscriminatorMapping: map[string]string{
							"alpha": "PropertyVariantAlpha",
							"beta":  "PropertyVariantBeta",
						},
					},
				},
			},
		},
		Schemas: map[string]*parser.Schema{
			"RootVariantAlpha": {
				Name: "RootVariantAlpha",
				Properties: []*parser.Property{
					{Name: "name", Type: "string"},
					{Name: "type", Type: "string"},
				},
			},
			"RootVariantBeta": {
				Name: "RootVariantBeta",
				Properties: []*parser.Property{
					{Name: "count", Type: "integer"},
					{Name: "type", Type: "string"},
				},
			},
			"PropertyVariantAlpha": {
				Name: "PropertyVariantAlpha",
				Properties: []*parser.Property{
					{Name: "enabled", Type: "boolean"},
					{Name: "type", Type: "string"},
				},
			},
			"PropertyVariantBeta": {
				Name: "PropertyVariantBeta",
				Properties: []*parser.Property{
					{Name: "labels", Type: "string"},
					{Name: "type", Type: "string"},
				},
			},
			"StandaloneTypeCarrier": {
				Name: "StandaloneTypeCarrier",
				Properties: []*parser.Property{
					{Name: "label", Type: "string"},
					{Name: "type", Type: "string"},
				},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{
		"RootVariantAlpha":      true,
		"RootVariantBeta":       true,
		"PropertyVariantAlpha":  true,
		"PropertyVariantBeta":   true,
		"StandaloneTypeCarrier": true,
	}, parsed, nil)

	assert.NotContains(t, generatedStructBlock(t, content, "RootVariantAlpha"), "Type string")
	assert.NotContains(t, generatedStructBlock(t, content, "RootVariantBeta"), "Type string")
	assert.NotContains(t, generatedStructBlock(t, content, "PropertyVariantAlpha"), "Type string")
	assert.NotContains(t, generatedStructBlock(t, content, "PropertyVariantBeta"), "Type string")
	assert.Contains(t, generatedStructBlock(t, content, "StandaloneTypeCarrier"), "Type string `json:\"type,omitzero\"`")

	_, err := format.Source([]byte(content))
	require.NoError(t, err)
}

func generatedStructBlock(t *testing.T, content, typeName string) string {
	t.Helper()

	start := strings.Index(content, "type "+typeName+" struct {")
	require.NotEqual(t, -1, start, "type %s struct not found", typeName)

	end := strings.Index(content[start:], "\n}\n")
	require.NotEqual(t, -1, end, "type %s struct end not found", typeName)

	return content[start : start+end+3]
}

func TestTagOmitSuffix(t *testing.T) {
	tests := []struct {
		goType        string
		forceOmitZero bool
		want          string
	}{
		{"string", false, ",omitzero"},
		{"int64", false, ",omitzero"},
		{"float64", false, ",omitzero"},
		{"VirtualClusterNamespace", false, ",omitzero"},
		{"VirtualClusterName", false, ",omitzero"},
		{"apiextensionsv1.JSON", false, ",omitzero"},
		{"*string", false, ",omitempty"},
		{"*KonnectEntityRef", false, ",omitempty"},
		{"[]VirtualClusterTopicAlias", false, ",omitempty"},
		{"[]metav1.Condition", false, ",omitempty"},
		{"map[string]Labels", false, ",omitempty"},
		{"map[string]string", false, ",omitempty"},
		{"[]VirtualClusterTopicAlias", true, ",omitzero"},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprintf("%s/force=%t", tc.goType, tc.forceOmitZero), func(t *testing.T) {
			assert.Equal(t, tc.want, tagOmitSuffix(tc.goType, tc.forceOmitZero))
		})
	}
}

func TestGenerateSchemaTypes_EmitsOmitzeroForStructFields(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"VirtualClusterNamespace": {
				Name: "VirtualClusterNamespace",
				Properties: []*parser.Property{
					{Name: "prefix", Type: "string"},
					{Name: "mode", Type: "string"},
				},
			},
			"ParentSchema": {
				Name: "ParentSchema",
				Properties: []*parser.Property{
					{Name: "namespace", RefName: "VirtualClusterNamespace"},
				},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{
		"VirtualClusterNamespace": true,
		"ParentSchema":            true,
	}, parsed, nil)

	assert.Contains(t, content, "Namespace VirtualClusterNamespace `json:\"namespace,omitzero\"`")
	assert.NotContains(t, content, "Namespace VirtualClusterNamespace `json:\"namespace,omitempty\"`")
	_, err := format.Source([]byte(content))
	require.NoError(t, err)
}

func TestGenerateSchemaTypes_FieldConfigOmitZero(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"KeyAuthConfig": {
				Name: "KeyAuthConfig",
				Properties: []*parser.Property{
					{Name: "identity_realms", Type: "array", Items: &parser.Property{Type: "string"}},
					{Name: "key_names", Type: "array", Items: &parser.Property{Type: "string"}},
				},
			},
		},
	}
	schemaCursors := map[string]*config.FieldConfig{
		"KeyAuthConfig": {
			Fields: map[string]*config.FieldConfig{
				"identityRealms": {OmitZero: true},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"KeyAuthConfig": true}, parsed, schemaCursors)

	assert.Contains(t, content, "IdentityRealms []string `json:\"identityRealms,omitzero\"`")
	assert.Contains(t, content, "KeyNames []string `json:\"keyNames,omitempty\"`")
	_, err := format.Source([]byte(content))
	require.NoError(t, err)
}

func TestGenerateSchemaTypes_FieldConfigOmitZeroThroughRootUnion(t *testing.T) {
	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreateAIGatewayAuthStrategy": {
				Name:                 "CreateAIGatewayAuthStrategy",
				Discriminator:        "type",
				DiscriminatorMapping: map[string]string{"key-auth": "AIGatewayAuthStrategyKeyAuth"},
				OneOf: []*parser.Property{
					{Name: "AIGatewayAuthStrategyKeyAuth", RefName: "AIGatewayAuthStrategyKeyAuth"},
				},
			},
		},
		Schemas: map[string]*parser.Schema{
			"AIGatewayAuthStrategyKeyAuth": {
				Name:       "AIGatewayAuthStrategyKeyAuth",
				Properties: []*parser.Property{{Name: "config", RefName: "AIGWKeyAuthGeneratedConfig"}},
			},
			"AIGWKeyAuthGeneratedConfig": {
				Name: "AIGWKeyAuthGeneratedConfig",
				Properties: []*parser.Property{
					{Name: "identity_realms", Type: "array", Items: &parser.Property{Type: "string"}},
				},
			},
		},
	}
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		FieldConfig: &config.Config{
			Entities: map[string]*config.EntityConfig{
				"AIGatewayAuthStrategy": {
					Fields: map[string]*config.FieldConfig{
						"spec": {Fields: map[string]*config.FieldConfig{
							"apiSpec": {Fields: map[string]*config.FieldConfig{
								"key-auth": {Fields: map[string]*config.FieldConfig{
									"config": {Fields: map[string]*config.FieldConfig{
										"identityRealms": {OmitZero: true},
									}},
								}},
							}},
						}},
					},
				},
			},
		},
	})

	cursors, err := g.buildSchemaCursors(parsed)
	require.NoError(t, err)
	content := g.generateSchemaTypes(map[string]bool{"AIGWKeyAuthGeneratedConfig": true}, parsed, cursors)

	assert.Contains(t, content, "IdentityRealms []string `json:\"identityRealms,omitzero\"`")
}

func TestAllowZeroGoType(t *testing.T) {
	testCases := []struct {
		goType string
		fc     *config.FieldConfig
		want   string
	}{
		{goType: "int", fc: nil, want: "int"},
		{goType: "int", fc: &config.FieldConfig{}, want: "int"},
		{goType: "int", fc: &config.FieldConfig{AllowZero: true}, want: "*int"},
		{goType: "float64", fc: &config.FieldConfig{AllowZero: true}, want: "*float64"},
		{goType: "SomeEnum", fc: &config.FieldConfig{AllowZero: true}, want: "*SomeEnum"},
		{goType: "*int", fc: &config.FieldConfig{AllowZero: true}, want: "*int"},
	}
	for _, tc := range testCases {
		t.Run(fmt.Sprintf("%s/%v", tc.goType, tc.fc), func(t *testing.T) {
			assert.Equal(t, tc.want, allowZeroGoType(tc.goType, tc.fc))
		})
	}
}

func TestGenerateSchemaTypes_FieldConfigAllowZero(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"ListenerConfig": {
				Name: "ListenerConfig",
				Properties: []*parser.Property{
					{Name: "max_request_body_size", Type: "integer", Minimum: new(float64(0))},
					{Name: "ttl", Type: "integer", Format: "int64"},
					{Name: "ratio", Type: "number"},
					{Name: "prefix", Type: "string"},
					{Name: "timeout", Type: "integer"},
				},
			},
		},
	}
	schemaCursors := map[string]*config.FieldConfig{
		"ListenerConfig": {
			Fields: map[string]*config.FieldConfig{
				"maxRequestBodySize": {AllowZero: true},
				"ttl":                {AllowZero: true},
				"ratio":              {AllowZero: true},
				"prefix":             {AllowZero: true},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"ListenerConfig": true}, parsed, schemaCursors)

	assert.Contains(t, content, "MaxRequestBodySize *int `json:\"maxRequestBodySize,omitempty\"`")
	assert.Contains(t, content, "+kubebuilder:validation:Minimum=0")
	assert.Contains(t, content, "Ttl *int64 `json:\"ttl,omitempty\"`")
	assert.Contains(t, content, "Ratio *float64 `json:\"ratio,omitempty\"`")
	assert.Contains(t, content, "Prefix *string `json:\"prefix,omitempty\"`")
	// Fields without _allowZero keep the default omitzero behavior.
	assert.Contains(t, content, "Timeout int `json:\"timeout,omitzero\"`")
	_, err := format.Source([]byte(content))
	require.NoError(t, err)
}

// allowZeroRootUnionSpec returns a root-union request body whose "listener"
// variant has a config schema with fields of several types, so cursors can be
// built (and validated) the same way buildSchemaCursors walks real entities.
func allowZeroRootUnionSpec() *parser.ParsedSpec {
	return &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreateAIGatewayMCPServer": {
				Name:                 "CreateAIGatewayMCPServer",
				Discriminator:        "type",
				DiscriminatorMapping: map[string]string{"listener": "AIGatewayMCPServerListener"},
				OneOf: []*parser.Property{
					{Name: "AIGatewayMCPServerListener", RefName: "AIGatewayMCPServerListener"},
				},
			},
		},
		Schemas: map[string]*parser.Schema{
			"AIGatewayMCPServerListener": {
				Name:       "AIGatewayMCPServerListener",
				Properties: []*parser.Property{{Name: "config", RefName: "AIGatewayMCPServerListenerConfig"}},
			},
			"AIGatewayMCPServerListenerConfig": {
				Name: "AIGatewayMCPServerListenerConfig",
				Properties: []*parser.Property{
					{Name: "max_request_body_size", Type: "integer"},
					{Name: "url", Type: "string", Required: true},
					{Name: "hosts", Type: "array", Items: &parser.Property{Type: "string"}},
					{Name: "enabled", Type: "boolean"},
					{Name: "logging", Type: "object", Properties: []*parser.Property{{Name: "level", Type: "string"}}},
				},
			},
		},
	}
}

func allowZeroGenerator(field string, fc *config.FieldConfig) *Generator {
	return NewGenerator(Config{
		APIVersion: "v1alpha1",
		FieldConfig: &config.Config{
			Entities: map[string]*config.EntityConfig{
				"AIGatewayMCPServer": {
					Fields: map[string]*config.FieldConfig{
						"spec": {Fields: map[string]*config.FieldConfig{
							"apiSpec": {Fields: map[string]*config.FieldConfig{
								"listener": {Fields: map[string]*config.FieldConfig{
									"config": {Fields: map[string]*config.FieldConfig{
										field: fc,
									}},
								}},
							}},
						}},
					},
				},
			},
		},
	})
}

func TestGenerateSchemaTypes_FieldConfigAllowZeroThroughRootUnion(t *testing.T) {
	parsed := allowZeroRootUnionSpec()
	g := allowZeroGenerator("maxRequestBodySize", &config.FieldConfig{AllowZero: true})

	cursors, err := g.buildSchemaCursors(parsed)
	require.NoError(t, err)
	content := g.generateSchemaTypes(map[string]bool{"AIGatewayMCPServerListenerConfig": true}, parsed, cursors)

	assert.Contains(t, content, "MaxRequestBodySize *int `json:\"maxRequestBodySize,omitempty\"`")
}

func TestBuildSchemaCursors_AllowZeroValidation(t *testing.T) {
	testCases := []struct {
		name    string
		field   string
		fc      *config.FieldConfig
		wantErr string
	}{
		{name: "optional integer", field: "maxRequestBodySize", fc: &config.FieldConfig{AllowZero: true}},
		{name: "required field", field: "url", fc: &config.FieldConfig{AllowZero: true}, wantErr: "only supported on optional fields"},
		{name: "array field", field: "hosts", fc: &config.FieldConfig{AllowZero: true}, wantErr: `got "array"`},
		{name: "object field", field: "logging", fc: &config.FieldConfig{AllowZero: true}, wantErr: `got "object"`},
		{name: "boolean field", field: "enabled", fc: &config.FieldConfig{AllowZero: true}, wantErr: `got "boolean"`},
		{name: "combined with omitZero", field: "maxRequestBodySize", fc: &config.FieldConfig{AllowZero: true, OmitZero: true}, wantErr: "mutually exclusive"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			g := allowZeroGenerator(tc.field, tc.fc)
			_, err := g.buildSchemaCursors(allowZeroRootUnionSpec())
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
			require.ErrorContains(t, err, "spec.apiSpec.listener.config."+tc.field)
		})
	}
}

func TestEntityFilePrefix(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "non-Konnect entity",
			input:    "Portal",
			expected: "portal",
		},
		{
			name:     "Konnect-prefixed entity",
			input:    "KonnectEventGateway",
			expected: "konnect_eventgateway",
		},
		{
			name:     "Konnect alone stays unchanged",
			input:    "Konnect",
			expected: "konnect",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, EntityFilePrefix(tc.input))
		})
	}
}

func TestGenerate_GroupVersionInfo(t *testing.T) {
	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreatePortal": {
				Name: "CreatePortal",
				Properties: []*parser.Property{{
					Name: "name",
					Type: "string",
				}},
			},
		},
	}

	t.Run("enabled generates groupversion_info.go and zz_generated_groupversion_info.go", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:                 "x-konnect.konghq.com",
			APIVersion:               "v1alpha1",
			GenerateGroupVersionInfo: true,
		})

		files, err := g.Generate(parsed)
		require.NoError(t, err)

		var fileNames []string
		var gviContent, gviGeneratedContent string
		for _, file := range files {
			fileNames = append(fileNames, file.Name)
			if file.Name == "groupversion_info.go" {
				gviContent = file.Content
			}
			if file.Name == "zz_generated_groupversion_info.go" {
				gviGeneratedContent = file.Content
			}
		}

		assert.Contains(t, fileNames, "groupversion_info.go")
		assert.Contains(t, fileNames, "zz_generated_groupversion_info.go")
		assert.NotContains(t, fileNames, "register.go")

		// Full file: group/version vars, scheme wiring, delegation to generated func.
		assert.Contains(t, gviContent, `GroupVersion = schema.GroupVersion{Group: GroupName, Version: "v1alpha1"}`)
		assert.Contains(t, gviContent, `GroupName = "x-konnect.konghq.com"`)
		assert.Contains(t, gviContent, "SchemeGroupVersion = GroupVersion")
		assert.Contains(t, gviContent, "SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)")
		assert.Contains(t, gviContent, "func Resource(resource string) schema.GroupResource {")
		assert.Contains(t, gviContent, "func addKnownTypes(scheme *runtime.Scheme) error {")
		assert.Contains(t, gviContent, "return addKnownTypesGenerated(scheme)")
		assert.NotContains(t, gviContent, "&Portal{}")
		assert.Contains(t, gviContent, "Code generated by CRD generation pipeline. DO NOT EDIT.")

		// Additive file: entity list in addKnownTypesGenerated only.
		assert.Contains(t, gviGeneratedContent, "func addKnownTypesGenerated(scheme *runtime.Scheme) error {")
		assert.Contains(t, gviGeneratedContent, "&Portal{}")
		assert.Contains(t, gviGeneratedContent, "&PortalList{}")
		assert.Contains(t, gviGeneratedContent, "Code generated by CRD generation pipeline. DO NOT EDIT.")
	})

	t.Run("disabled skips groupversion_info.go but still emits zz_generated_groupversion_info.go", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:                 "konnect.konghq.com",
			APIVersion:               "v1alpha1",
			GenerateGroupVersionInfo: false,
		})

		files, err := g.Generate(parsed)
		require.NoError(t, err)

		var fileNames []string
		var gviGeneratedContent string
		for _, file := range files {
			fileNames = append(fileNames, file.Name)
			if file.Name == "zz_generated_groupversion_info.go" {
				gviGeneratedContent = file.Content
			}
		}

		assert.NotContains(t, fileNames, "groupversion_info.go")
		assert.NotContains(t, fileNames, "register.go")
		assert.Contains(t, fileNames, "zz_generated_groupversion_info.go")
		assert.Contains(t, gviGeneratedContent, "func addKnownTypesGenerated(scheme *runtime.Scheme) error {")
		assert.Contains(t, gviGeneratedContent, "&Portal{}")
		assert.Contains(t, gviGeneratedContent, "&PortalList{}")
	})
}

func TestGenerate_OmitsUnusedArrayRefAliases(t *testing.T) {
	// EntityScopes is a $ref whose schema is type:array. goType inlines it as
	// []string so the alias is never referenced — it must not be emitted.
	// EntityConfig is a $ref whose schema is type:object — it IS referenced by
	// name and must be emitted, along with any named refs it transitively uses.
	g := NewGenerator(Config{APIVersion: "v1alpha1"})

	files, err := g.Generate(&parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreateEntity": {
				Name: "CreateEntity",
				Properties: []*parser.Property{
					{
						Name:    "config",
						RefName: "EntityConfig",
						Type:    "object",
					},
					{
						Name:    "scopes",
						RefName: "EntityScopes",
						Type:    "array",
						Items:   &parser.Property{Type: "string"},
					},
				},
			},
		},
		Schemas: map[string]*parser.Schema{
			"EntityConfig": {
				Name: "EntityConfig",
				Properties: []*parser.Property{
					{Name: "name", Type: "string"},
				},
			},
			"EntityScopes": {
				Name:  "EntityScopes",
				Type:  "array",
				Items: &parser.Property{Type: "string"},
			},
		},
	})
	require.NoError(t, err)

	var schemaContent string
	for _, f := range files {
		if f.Name == "zz_generated_schema_types.go" {
			schemaContent = f.Content
			break
		}
	}
	require.NotEmpty(t, schemaContent, "schema_types.go should be generated")
	assert.Contains(t, schemaContent, "type EntityConfig struct")
	assert.NotContains(t, schemaContent, "EntityScopes", "array-typed $ref alias must not be emitted")
}

func TestGenerateSchemaTypes_AddsKubebuilderTags(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"CreateDcrProviderRequestOkta": {
				Name: "CreateDcrProviderRequestOkta",
				Properties: []*parser.Property{
					{
						Name: "provider_type",
						Type: "string",
					},
				},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"CreateDcrProviderRequestOkta": true}, parsed, nil)

	assert.Contains(t, content, "// +optional")
	assert.Contains(t, content, fmt.Sprintf("// +kubebuilder:validation:MaxLength=%d", defaultMaxLength))
	assert.Contains(t, content, "ProviderType string `json:\"providerType,omitzero\"`")
}

func TestGenerateSchemaTypes_QualifiesAmbiguousInlineTypesAndEmitsNestedUnionTypes(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EventGatewayConsumeSchemaValidationPolicy": {
				Name: "EventGatewayConsumeSchemaValidationPolicy",
				Properties: []*parser.Property{
					{
						Name: "config",
						Type: "object",
						Properties: []*parser.Property{
							{
								Name: "schema_registry",
								OneOf: []*parser.Property{
									{RefName: "SchemaRegistryReferenceByID"},
									{RefName: "SchemaRegistryReferenceByName"},
								},
							},
						},
					},
				},
			},
			"EventGatewayModifyHeadersPolicyCreate": {
				Name: "EventGatewayModifyHeadersPolicyCreate",
				Properties: []*parser.Property{
					{
						Name: "config",
						Type: "object",
						Properties: []*parser.Property{
							{Name: "headers", Type: "array", Items: &parser.Property{Type: "string"}},
						},
					},
				},
			},
			"SchemaRegistryReferenceByID": {
				Name:       "SchemaRegistryReferenceByID",
				Properties: []*parser.Property{{Name: "id", Type: "string"}},
			},
			"SchemaRegistryReferenceByName": {
				Name:       "SchemaRegistryReferenceByName",
				Properties: []*parser.Property{{Name: "name", Type: "string"}},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{
		"EventGatewayConsumeSchemaValidationPolicy": true,
		"EventGatewayModifyHeadersPolicyCreate":     true,
		"SchemaRegistryReferenceByID":               true,
		"SchemaRegistryReferenceByName":             true,
	}, parsed, nil)

	assert.Contains(t, content, "Config EventGatewayConsumeSchemaValidationPolicyConfig `json:\"config,omitzero\"`")
	assert.Contains(t, content, "Config EventGatewayModifyHeadersPolicyCreateConfig `json:\"config,omitzero\"`")
	assert.Contains(t, content, "type EventGatewayConsumeSchemaValidationPolicyConfig struct {")
	assert.Contains(t, content, "type EventGatewayModifyHeadersPolicyCreateConfig struct {")
	assert.Contains(t, content, "SchemaRegistry *EventGatewayConsumeSchemaValidationPolicyConfigSchemaRegistry `json:\"schemaRegistry,omitempty\"`")
	assert.Contains(t, content, "type EventGatewayConsumeSchemaValidationPolicyConfigSchemaRegistry struct {")
}

func TestGenerateSchemaTypes_OmitsConfiguredSchemaFields(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		CommonTypes: &config.CommonTypesConfig{
			ObjectRef: &config.ObjectRefConfig{
				Import: &config.ImportConfig{
					Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
					Alias: "commonv1alpha1",
				},
			},
		},
		SchemaFieldOmissions: map[string]map[string]bool{
			"EventGatewayModifyHeadersPolicyCreate": {
				"parentPolicyID": true,
			},
		},
	})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EventGatewayModifyHeadersPolicyCreate": {
				Name: "EventGatewayModifyHeadersPolicyCreate",
				Properties: []*parser.Property{
					{
						Name:        "parentPolicyID",
						Description: "The unique identifier of the parent schema validation policy, if any.",
						IsReference: true,
					},
					{
						Name:        "name",
						Description: "A unique user-defined name of the policy.",
						Type:        "string",
					},
				},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"EventGatewayModifyHeadersPolicyCreate": true}, parsed, nil)

	assert.Contains(t, content, "type EventGatewayModifyHeadersPolicyCreate struct {")
	assert.Contains(t, content, "Name string `json:\"name,omitzero\"`")
	assert.NotContains(t, content, "ParentPolicyID")
	assert.NotContains(t, content, "commonv1alpha1")
}

func TestGenerateSchemaTypes_EmitsAnonymousInlineUnionVariantTypes(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EventGatewayParsedRecordDecryptionSelector": {
				Name: "EventGatewayParsedRecordDecryptionSelector",
				Properties: []*parser.Property{
					{
						Name: "paths",
						OneOf: []*parser.Property{
							{
								Name:       "Variant",
								Type:       "object",
								Properties: []*parser.Property{{Name: "first_path", Type: "string"}},
							},
							{
								Name:       "Variant",
								Type:       "object",
								Properties: []*parser.Property{{Name: "second_path", Type: "string"}},
							},
						},
					},
				},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"EventGatewayParsedRecordDecryptionSelector": true}, parsed, nil)

	assert.Contains(t, content, "Paths *EventGatewayParsedRecordDecryptionSelectorPaths `json:\"paths,omitempty\"`")
	assert.Contains(t, content, "Variant1 *EventGatewayParsedRecordDecryptionSelectorPathsVariant1 `json:\"variant1,omitempty\"`")
	assert.Contains(t, content, "Variant2 *EventGatewayParsedRecordDecryptionSelectorPathsVariant2 `json:\"variant2,omitempty\"`")
	assert.Contains(t, content, "type EventGatewayParsedRecordDecryptionSelectorPathsVariant1 struct {")
	assert.Contains(t, content, "FirstPath string `json:\"firstPath,omitzero\"`")
	assert.Contains(t, content, "type EventGatewayParsedRecordDecryptionSelectorPathsVariant2 struct {")
	assert.Contains(t, content, "SecondPath string `json:\"secondPath,omitzero\"`")
	assert.NotContains(t, content, "Variant *Variant `json:\"variant,omitempty\"`")
}

func TestGenerateSchemaTypes_EmitsAnonymousArrayUnionVariantTypes(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EventGatewayParsedRecordEncryptionSelector": {
				Name: "EventGatewayParsedRecordEncryptionSelector",
				Properties: []*parser.Property{
					{
						Name: "paths",
						OneOf: []*parser.Property{
							{Name: "Variant", Type: "array", Items: &parser.Property{Type: "string"}},
							{Name: "Variant", Type: "array", Items: &parser.Property{Type: "integer"}},
						},
					},
				},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"EventGatewayParsedRecordEncryptionSelector": true}, parsed, nil)

	assert.Contains(t, content, "Variant1 *EventGatewayParsedRecordEncryptionSelectorPathsVariant1 `json:\"variant1,omitempty\"`")
	assert.Contains(t, content, "Variant2 *EventGatewayParsedRecordEncryptionSelectorPathsVariant2 `json:\"variant2,omitempty\"`")
	assert.Contains(t, content, "type EventGatewayParsedRecordEncryptionSelectorPathsVariant1 []string")
	assert.Contains(t, content, "type EventGatewayParsedRecordEncryptionSelectorPathsVariant2 []int")
}

func TestGenerateSchemaTypes_UsesAPIExtensionsJSONForAnonymousArrayObjectUnionVariants(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EventGatewayParsedRecordDecryptionSelector": {
				Name: "EventGatewayParsedRecordDecryptionSelector",
				Properties: []*parser.Property{
					{
						Name: "paths",
						OneOf: []*parser.Property{
							{Name: "Variant", Type: "array", Items: &parser.Property{Type: "object"}},
							{Name: "Variant", Type: "string"},
						},
					},
				},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"EventGatewayParsedRecordDecryptionSelector": true}, parsed, nil)

	assert.Contains(t, content, `apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"`)
	assert.Contains(t, content, "type EventGatewayParsedRecordDecryptionSelectorPathsVariant1 []apiextensionsv1.JSON")
}

func TestGenerateSchemaTypes_UsesActualDiscriminatorFieldName(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EventGatewayModifyHeaderAction": {
				Name:          "EventGatewayModifyHeaderAction",
				Discriminator: "op",
				OneOf: []*parser.Property{
					{RefName: "EventGatewayModifyHeaderRemoveAction"},
					{RefName: "EventGatewayModifyHeaderSetAction"},
				},
				DiscriminatorMapping: map[string]string{
					"remove": "EventGatewayModifyHeaderRemoveAction",
					"set":    "EventGatewayModifyHeaderSetAction",
				},
			},
			"EventGatewayModifyHeaderRemoveAction": {
				Name:       "EventGatewayModifyHeaderRemoveAction",
				Properties: []*parser.Property{{Name: "key", Type: "string"}},
			},
			"EventGatewayModifyHeaderSetAction": {
				Name:       "EventGatewayModifyHeaderSetAction",
				Properties: []*parser.Property{{Name: "key", Type: "string"}, {Name: "value", Type: "string"}},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{
		"EventGatewayModifyHeaderAction":       true,
		"EventGatewayModifyHeaderRemoveAction": true,
		"EventGatewayModifyHeaderSetAction":    true,
	}, parsed, nil)

	assert.Contains(t, content, `"encoding/json"`)
	assert.Contains(t, content, `"fmt"`)
	assert.Contains(t, content, "Op EventGatewayModifyHeaderActionType `json:\"op,omitempty\"`")
	assert.Contains(t, content, "Op string `json:\"op\"`")
	assert.NotContains(t, content, "Type EventGatewayModifyHeaderActionType `json:\"type,omitempty\"`")
	assert.NotContains(t, content, `// +kubebuilder:validation:XValidation:rule="self.op == 'remove' ? has(self.remove) : !has(self.remove)",message="remove must be set only when op is remove"`)
	assert.NotContains(t, content, `// +kubebuilder:validation:XValidation:rule="self.op == 'set' ? has(self.set) : !has(self.set)",message="set must be set only when op is set"`)
}

func TestGenerateSchemaTypes_EmitsTypeMatchCELForSelectedUnions(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EncryptionKey": {
				Name:          "EncryptionKey",
				Discriminator: "type",
				OneOf: []*parser.Property{
					{RefName: "EncryptionKeyAWS"},
					{RefName: "EncryptionKeyStatic"},
				},
				DiscriminatorMapping: map[string]string{
					"aws":    "EncryptionKeyAWS",
					"static": "EncryptionKeyStatic",
				},
			},
			"EncryptionKeyAWS": {
				Name:       "EncryptionKeyAWS",
				Properties: []*parser.Property{{Name: "arn", Type: "string"}},
			},
			"EncryptionKeyStatic": {
				Name:       "EncryptionKeyStatic",
				Properties: []*parser.Property{{Name: "key", Type: "string"}},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{
		"EncryptionKey":       true,
		"EncryptionKeyAWS":    true,
		"EncryptionKeyStatic": true,
	}, parsed, nil)

	assert.Contains(t, content, `// +kubebuilder:validation:XValidation:rule="self.type == 'aws' ? has(self.aws) : !has(self.aws)",message="aws must be set only when type is aws"`)
	assert.Contains(t, content, `// +kubebuilder:validation:XValidation:rule="self.type == 'static' ? has(self.static) : !has(self.static)",message="static must be set only when type is static"`)

	// MCP server ACLs: the arms flatten onto the union wrapper, and a member of
	// the wrong type (or no member) must still be rejected.
	aclsParsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"AIGatewayMCPServerListenerConsumer": {
				Name: "AIGatewayMCPServerListenerConsumer",
				Properties: []*parser.Property{{
					Name:          "acls",
					Discriminator: "type",
					OneOf: []*parser.Property{
						{RefName: "AIGatewayMCPAllowACL"},
						{RefName: "AIGatewayMCPDenyACL"},
					},
					DiscriminatorMapping: map[string]string{
						"allow": "AIGatewayMCPAllowACL",
						"deny":  "AIGatewayMCPDenyACL",
					},
				}},
			},
			"AIGatewayMCPAllowACL": {
				Name:       "AIGatewayMCPAllowACL",
				Properties: []*parser.Property{{Name: "allow", Type: "array", Items: &parser.Property{Type: "string"}}},
			},
			"AIGatewayMCPDenyACL": {
				Name:       "AIGatewayMCPDenyACL",
				Properties: []*parser.Property{{Name: "deny", Type: "array", Items: &parser.Property{Type: "string"}}},
			},
		},
	}

	aclsContent := g.generateSchemaTypes(map[string]bool{
		"AIGatewayMCPServerListenerConsumer": true,
	}, aclsParsed, nil)

	assert.Contains(t, aclsContent, `// +kubebuilder:validation:XValidation:rule="!has(self.type) || (self.type == 'allow' ? has(self.allow) : !has(self.allow))",message="allow must be set only when type is allow"`)
	assert.Contains(t, aclsContent, `// +kubebuilder:validation:XValidation:rule="!has(self.type) || (self.type == 'deny' ? has(self.deny) : !has(self.deny))",message="deny must be set only when type is deny"`)
	// The discriminator stays optional so a pre-union CR keeps its ACLs.
	assert.Contains(t, aclsContent, "\t// +optional\n\t// +kubebuilder:validation:Enum=allow;deny\n\tType AIGatewayMCPServerListenerConsumerAclsType `json:\"type,omitempty\"`")
}

func TestBuildSchemaCursors_NestedInlineObject(t *testing.T) {
	// Cursor for an inline-object property nested inside a $ref schema.
	// Config path uses JSON tags: spec.apiSpec.tls.clientIdentity.certificate
	certProp := &parser.Property{Name: "certificate", Type: "string", Required: true}
	ciProp := &parser.Property{
		Name: "client_identity", Type: "object",
		Properties: []*parser.Property{certProp},
	}
	tlsProp := &parser.Property{Name: "tls", Type: "object", RefName: "BackendClusterTLS"}
	entitySchema := &parser.Schema{
		Name:       "CreateEventGatewayBackendCluster",
		Properties: []*parser.Property{tlsProp},
	}
	bctSchema := &parser.Schema{
		Name:       "BackendClusterTLS",
		Properties: []*parser.Property{ciProp},
	}

	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreateEventGatewayBackendCluster": entitySchema,
		},
		Schemas: map[string]*parser.Schema{
			"BackendClusterTLS": bctSchema,
		},
	}

	fieldCfg := &config.Config{
		Entities: map[string]*config.EntityConfig{
			"EventGatewayBackendCluster": {
				Fields: map[string]*config.FieldConfig{
					"spec": {
						Fields: map[string]*config.FieldConfig{
							"apiSpec": {
								Fields: map[string]*config.FieldConfig{
									"tls": {
										Fields: map[string]*config.FieldConfig{
											"clientIdentity": {
												Fields: map[string]*config.FieldConfig{
													"certificate": {
														Validations: []string{"+kubebuilder:validation:MaxLength=1024"},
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

	gen := NewGenerator(Config{APIVersion: "v1alpha1", FieldConfig: fieldCfg})
	cursors, err := gen.buildSchemaCursors(parsed)
	require.NoError(t, err)
	require.NotNil(t, cursors)

	ciCursor := cursors["ClientIdentity"]
	require.NotNil(t, ciCursor, "cursor for ClientIdentity must be present")
	certCursor := ciCursor.Fields["certificate"]
	require.NotNil(t, certCursor, "cursor for certificate must be present under ClientIdentity")
	assert.Equal(t, []string{"+kubebuilder:validation:MaxLength=1024"}, certCursor.Validations)
}

func TestBuildSchemaCursors_RootOneOfVariant(t *testing.T) {
	// Root-level oneOf: variant tags come from jsonName(discValue) directly under apiSpec.
	// For a single-variant oneOf with refName "TLSChannelPolicy", discValue = "TLSChannelPolicy"
	// and variantTag = jsonName("TLSChannelPolicy") = "tlsChannelPolicy".
	certProp := &parser.Property{Name: "certificate", Type: "string", Required: true}
	variantSchema := &parser.Schema{
		Name:       "TLSChannelPolicy",
		Properties: []*parser.Property{certProp},
	}
	entitySchema := &parser.Schema{
		Name: "CreateChannelPolicy",
		OneOf: []*parser.Property{
			{Name: "TLSChannelPolicy", RefName: "TLSChannelPolicy"},
		},
	}

	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{"CreateChannelPolicy": entitySchema},
		Schemas:       map[string]*parser.Schema{"TLSChannelPolicy": variantSchema},
	}

	// jsonName("TLSChannelPolicy") = "tlsChannelPolicy" (a leading initialism is
	// lowercased, no underscore conversion for PascalCase without underscores).
	fieldCfg := &config.Config{
		Entities: map[string]*config.EntityConfig{
			"ChannelPolicy": {
				Fields: map[string]*config.FieldConfig{
					"spec": {
						Fields: map[string]*config.FieldConfig{
							"apiSpec": {
								Fields: map[string]*config.FieldConfig{
									"tlsChannelPolicy": {
										Fields: map[string]*config.FieldConfig{
											"certificate": {
												Validations: []string{"+kubebuilder:validation:MaxLength=4096"},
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

	gen := NewGenerator(Config{APIVersion: "v1alpha1", FieldConfig: fieldCfg})
	cursors, err := gen.buildSchemaCursors(parsed)
	require.NoError(t, err)
	require.NotNil(t, cursors)

	variantCursor := cursors["TLSChannelPolicy"]
	require.NotNil(t, variantCursor, "cursor for TLSChannelPolicy must be present")
	certCursor := variantCursor.Fields["certificate"]
	require.NotNil(t, certCursor, "cursor for certificate must be present under TLSChannelPolicy")
	assert.Equal(t, []string{"+kubebuilder:validation:MaxLength=4096"}, certCursor.Validations)
}

func TestBuildSchemaCursors_ArrayOfRefItems(t *testing.T) {
	// Array-of-$ref: cursor is transparent through the array; item schema gets the
	// array property's cursor (spec.apiSpec.certificates.*).
	certProp := &parser.Property{Name: "certificate", Type: "string", Required: true}
	itemSchema := &parser.Schema{
		Name:       "TLSCertificate",
		Properties: []*parser.Property{certProp},
	}
	certsProp := &parser.Property{
		Name: "certificates", Type: "array",
		Items: &parser.Property{RefName: "TLSCertificate"},
	}
	entitySchema := &parser.Schema{
		Name:       "CreateTLSEntity",
		Properties: []*parser.Property{certsProp},
	}

	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{"CreateTLSEntity": entitySchema},
		Schemas:       map[string]*parser.Schema{"TLSCertificate": itemSchema},
	}

	fieldCfg := &config.Config{
		Entities: map[string]*config.EntityConfig{
			"TLSEntity": {
				Fields: map[string]*config.FieldConfig{
					"spec": {
						Fields: map[string]*config.FieldConfig{
							"apiSpec": {
								Fields: map[string]*config.FieldConfig{
									"certificates": {
										Fields: map[string]*config.FieldConfig{
											"certificate": {
												Validations: []string{"+kubebuilder:validation:MaxLength=4096"},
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

	gen := NewGenerator(Config{APIVersion: "v1alpha1", FieldConfig: fieldCfg})
	cursors, err := gen.buildSchemaCursors(parsed)
	require.NoError(t, err)
	require.NotNil(t, cursors)

	itemCursor := cursors["TLSCertificate"]
	require.NotNil(t, itemCursor, "cursor for TLSCertificate must be present")
	certCursor := itemCursor.Fields["certificate"]
	require.NotNil(t, certCursor, "cursor for certificate must be present under TLSCertificate")
	assert.Equal(t, []string{"+kubebuilder:validation:MaxLength=4096"}, certCursor.Validations)
}

func TestBuildSchemaCursors_RejectsWrongSnakeCasePath(t *testing.T) {
	// Passing a snake_case segment ("client_identity") instead of the JSON tag
	// ("clientIdentity") must produce an error so misconfigured config.yaml is caught.
	certProp := &parser.Property{Name: "certificate", Type: "string", Required: true}
	ciProp := &parser.Property{
		Name: "client_identity", Type: "object",
		Properties: []*parser.Property{certProp},
	}
	entitySchema := &parser.Schema{
		Name:       "CreateMyEntity",
		Properties: []*parser.Property{{Name: "tls", Type: "object", RefName: "BackendClusterTLS"}},
	}
	bctSchema := &parser.Schema{
		Name:       "BackendClusterTLS",
		Properties: []*parser.Property{ciProp},
	}

	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{"CreateMyEntity": entitySchema},
		Schemas:       map[string]*parser.Schema{"BackendClusterTLS": bctSchema},
	}

	fieldCfg := &config.Config{
		Entities: map[string]*config.EntityConfig{
			"MyEntity": {
				Fields: map[string]*config.FieldConfig{
					"spec": {Fields: map[string]*config.FieldConfig{
						"apiSpec": {Fields: map[string]*config.FieldConfig{
							"tls": {Fields: map[string]*config.FieldConfig{
								"client_identity": {Fields: map[string]*config.FieldConfig{ // wrong: snake_case
									"certificate": {Validations: []string{"+kubebuilder:validation:MaxLength=4096"}},
								}},
							}},
						}},
					}},
				},
			},
		},
	}

	gen := NewGenerator(Config{APIVersion: "v1alpha1", FieldConfig: fieldCfg})
	_, err := gen.buildSchemaCursors(parsed)
	require.Error(t, err, "expected error for snake_case segment where JSON tag is camelCase")
	assert.Contains(t, err.Error(), "client_identity")
}

func TestBuildSchemaCursors_DuplicateSharedSchemaSameCursorAllowed(t *testing.T) {
	sharedSchema := &parser.Schema{
		Name:       "SharedSchema",
		Properties: []*parser.Property{{Name: "name", Type: "string", Required: true}},
	}
	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreateFirstEntity": {
				Name:       "CreateFirstEntity",
				Properties: []*parser.Property{{Name: "shared", Type: "object", RefName: "SharedSchema"}},
			},
			"CreateSecondEntity": {
				Name:       "CreateSecondEntity",
				Properties: []*parser.Property{{Name: "shared", Type: "object", RefName: "SharedSchema"}},
			},
		},
		Schemas: map[string]*parser.Schema{
			"SharedSchema": sharedSchema,
		},
	}

	sharedFieldConfig := map[string]*config.FieldConfig{
		"spec": {Fields: map[string]*config.FieldConfig{
			"apiSpec": {Fields: map[string]*config.FieldConfig{
				"shared": {Fields: map[string]*config.FieldConfig{
					"name": {Validations: []string{"+kubebuilder:validation:MaxLength=1024"}},
				}},
			}},
		}},
	}
	fieldCfg := &config.Config{
		Entities: map[string]*config.EntityConfig{
			"FirstEntity":  {Fields: sharedFieldConfig},
			"SecondEntity": {Fields: sharedFieldConfig},
		},
	}

	gen := NewGenerator(Config{APIVersion: "v1alpha1", FieldConfig: fieldCfg})
	cursors, err := gen.buildSchemaCursors(parsed)
	require.NoError(t, err)
	require.NotNil(t, cursors)

	sharedCursor := cursors["SharedSchema"]
	require.NotNil(t, sharedCursor)
	require.Contains(t, sharedCursor.Fields, "name")
	assert.Equal(t, []string{"+kubebuilder:validation:MaxLength=1024"}, sharedCursor.Fields["name"].Validations)
}

func TestBuildSchemaCursors_DuplicateSharedSchemaConflictReturnsError(t *testing.T) {
	sharedSchema := &parser.Schema{
		Name:       "SharedSchema",
		Properties: []*parser.Property{{Name: "name", Type: "string", Required: true}},
	}
	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreateFirstEntity": {
				Name:       "CreateFirstEntity",
				Properties: []*parser.Property{{Name: "shared", Type: "object", RefName: "SharedSchema"}},
			},
			"CreateSecondEntity": {
				Name:       "CreateSecondEntity",
				Properties: []*parser.Property{{Name: "shared", Type: "object", RefName: "SharedSchema"}},
			},
		},
		Schemas: map[string]*parser.Schema{
			"SharedSchema": sharedSchema,
		},
	}

	fieldCfg := &config.Config{
		Entities: map[string]*config.EntityConfig{
			"FirstEntity": {Fields: map[string]*config.FieldConfig{
				"spec": {Fields: map[string]*config.FieldConfig{
					"apiSpec": {Fields: map[string]*config.FieldConfig{
						"shared": {Fields: map[string]*config.FieldConfig{
							"name": {Validations: []string{"+kubebuilder:validation:MaxLength=1024"}},
						}},
					}},
				}},
			}},
			"SecondEntity": {Fields: map[string]*config.FieldConfig{
				"spec": {Fields: map[string]*config.FieldConfig{
					"apiSpec": {Fields: map[string]*config.FieldConfig{
						"shared": {Fields: map[string]*config.FieldConfig{
							"name": {Validations: []string{"+kubebuilder:validation:MaxLength=2048"}},
						}},
					}},
				}},
			}},
		},
	}

	gen := NewGenerator(Config{APIVersion: "v1alpha1", FieldConfig: fieldCfg})
	_, err := gen.buildSchemaCursors(parsed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "schema cursor conflict for \"SharedSchema\"")
	assert.Contains(t, err.Error(), "entity \"FirstEntity\" path \"spec.apiSpec.shared\"")
	assert.Contains(t, err.Error(), "entity \"SecondEntity\" path \"spec.apiSpec.shared\"")
}

func TestBuildSchemaCursors_SecretReferenceDoesNotRecordOriginalLeafTypeCursor(t *testing.T) {
	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreateListenerPolicy": {
				Name: "CreateListenerPolicy",
				Properties: []*parser.Property{{
					Name:    "certificate",
					Type:    "string",
					RefName: "GatewaySecretReferenceOrLiteral",
				}},
			},
			"CreateBackendCluster": {
				Name: "CreateBackendCluster",
				Properties: []*parser.Property{{
					Name:    "certificate",
					Type:    "string",
					RefName: "GatewaySecretReferenceOrLiteral",
				}},
			},
		},
		Schemas: map[string]*parser.Schema{
			"GatewaySecretReferenceOrLiteral": {
				Name: "GatewaySecretReferenceOrLiteral",
				Type: "string",
			},
		},
	}

	fieldCfg := &config.Config{
		Entities: map[string]*config.EntityConfig{
			"ListenerPolicy": {Fields: map[string]*config.FieldConfig{
				"spec": {Fields: map[string]*config.FieldConfig{
					"apiSpec": {Fields: map[string]*config.FieldConfig{
						"certificate": {Validations: []string{"+kubebuilder:validation:MaxLength=4096"}},
					}},
				}},
			}},
		},
	}

	gen := NewGenerator(Config{
		APIVersion:  "v1alpha1",
		FieldConfig: fieldCfg,
		DataSources: map[string][]config.DataSourceConfig{
			"BackendCluster": {{Path: "spec.apiSpec.certificate", Type: "Secret"}},
		},
	})
	require.NoError(t, gen.buildSensitiveLeaves(parsed))

	cursors, err := gen.buildSchemaCursors(parsed)
	require.NoError(t, err)
	assert.NotContains(t, cursors, "GatewaySecretReferenceOrLiteral")
}

func TestRecordSchemaCursor_ConflictDoesNotOverwriteExisting(t *testing.T) {
	gen := NewGenerator(Config{APIVersion: "v1alpha1"})
	existing := &config.FieldConfig{
		Fields: map[string]*config.FieldConfig{
			"name": {Validations: []string{"+kubebuilder:validation:MaxLength=1024"}},
		},
	}
	replacement := &config.FieldConfig{
		Fields: map[string]*config.FieldConfig{
			"name": {Validations: []string{"+kubebuilder:validation:MaxLength=2048"}},
		},
	}
	out := map[string]*config.FieldConfig{"SharedSchema": existing}
	origins := map[string]string{"SharedSchema": "entity \"FirstEntity\" path \"spec.apiSpec.shared\""}

	err := gen.recordSchemaCursor("SharedSchema", "SecondEntity", "spec.apiSpec.shared", replacement, out, origins)
	require.Error(t, err)
	assert.Same(t, existing, out["SharedSchema"])
	assert.Equal(t, "entity \"FirstEntity\" path \"spec.apiSpec.shared\"", origins["SharedSchema"])
}

func TestGenerateSchemaTypes_NestedInlineOverride(t *testing.T) {
	// Cursor map built manually: cursor for "ClientIdentity" has the certificate override.
	certProp := &parser.Property{Name: "certificate", Type: "string", Required: true}
	ciProp := &parser.Property{
		Name: "client_identity", Type: "object",
		Properties: []*parser.Property{certProp},
	}
	bctSchema := &parser.Schema{
		Name:       "BackendClusterTLS",
		Properties: []*parser.Property{ciProp},
	}

	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{},
		Schemas:       map[string]*parser.Schema{"BackendClusterTLS": bctSchema},
	}

	// Cursor is keyed by the schema's Go name. generateSchemaTypes advances it into
	// nested inline types via writeNestedInlineTypes, so the cursor for BackendClusterTLS
	// must contain the clientIdentity sub-cursor (not a separate "ClientIdentity" entry).
	schemaCursors := map[string]*config.FieldConfig{
		"BackendClusterTLS": {
			Fields: map[string]*config.FieldConfig{
				"clientIdentity": {
					Fields: map[string]*config.FieldConfig{
						"certificate": {
							Validations: []string{"+kubebuilder:validation:MaxLength=1024"},
						},
					},
				},
			},
		},
	}

	gen := NewGenerator(Config{APIVersion: "v1alpha1"})
	content := gen.generateSchemaTypes(
		map[string]bool{"BackendClusterTLS": true},
		parsed,
		schemaCursors,
	)
	assert.Contains(t, content, "// +kubebuilder:validation:MaxLength=1024",
		"user-provided MaxLength should appear in generated type")
	assert.NotContains(t, content, "// +kubebuilder:validation:MaxLength=253",
		"default MaxLength should be replaced by user-provided override")
}

func TestObjectRefNamespaced(t *testing.T) {
	tests := []struct {
		name        string
		commonTypes *config.CommonTypesConfig
		want        bool
	}{
		{
			name: "nil commonTypes",
			want: false,
		},
		{
			name:        "nil objectRef",
			commonTypes: &config.CommonTypesConfig{},
			want:        false,
		},
		{
			name: "namespaced false",
			commonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{Namespaced: false},
			},
			want: false,
		},
		{
			name: "namespaced true",
			commonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{Namespaced: true},
			},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGenerator(Config{CommonTypes: tc.commonTypes})
			assert.Equal(t, tc.want, g.objectRefNamespaced())
		})
	}
}

func TestObjectRefImported(t *testing.T) {
	tests := []struct {
		name        string
		commonTypes *config.CommonTypesConfig
		want        bool
	}{
		{
			name: "nil commonTypes",
			want: false,
		},
		{
			name:        "nil objectRef",
			commonTypes: &config.CommonTypesConfig{},
			want:        false,
		},
		{
			name: "generate true, no import",
			commonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{Generate: new(true)},
			},
			want: false,
		},
		{
			name: "import set",
			commonTypes: &config.CommonTypesConfig{
				ObjectRef: &config.ObjectRefConfig{
					Import: &config.ImportConfig{Path: "some/path"},
				},
			},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGenerator(Config{CommonTypes: tc.commonTypes})
			assert.Equal(t, tc.want, g.objectRefImported())
		})
	}
}

func TestExtractVariantNames(t *testing.T) {
	tests := []struct {
		name     string
		input    []string
		expected []string
	}{
		{
			name:     "empty input",
			input:    []string{},
			expected: nil,
		},
		{
			name:     "single variant - removes common prefixes/suffixes",
			input:    []string{"CreateDcrProviderRequestAuth0"},
			expected: []string{"DcrProviderRequestAuth0"}, // Request not removed since it's not at the end
		},
		{
			name:     "identity provider variants - OIDC and SAML",
			input:    []string{"ConfigureOIDCIdentityProviderConfig", "SAMLIdentityProviderConfig"},
			expected: []string{"OIDC", "SAML"},
		},
		{
			name:     "dcr provider variants - multiple providers",
			input:    []string{"CreateDcrProviderRequestAuth0", "CreateDcrProviderRequestAzureAd", "CreateDcrProviderRequestCurity", "CreateDcrProviderRequestOkta", "CreateDcrProviderRequestHttp"},
			expected: []string{"Auth0", "AzureAd", "Curity", "Okta", "Http"},
		},
		{
			name:     "common prefix only",
			input:    []string{"ConfigTypeA", "ConfigTypeB"},
			expected: []string{"A", "B"},
		},
		{
			name:     "common suffix only",
			input:    []string{"AConfig", "BConfig"},
			expected: []string{"A", "B"},
		},
		{
			name:     "no common prefix or suffix - common suffix 'a' is too short",
			input:    []string{"Alpha", "Beta"},
			expected: []string{"Alph", "Bet"}, // common suffix is "a" so it gets trimmed
		},
		{
			name:     "variants with Configure prefix",
			input:    []string{"ConfigureAuth", "ConfigureSAML"},
			expected: []string{"Auth", "SAML"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := extractVariantNames(tc.input)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestCommonPrefix(t *testing.T) {
	tests := []struct {
		name     string
		a        string
		b        string
		expected string
	}{
		{
			name:     "identical strings",
			a:        "hello",
			b:        "hello",
			expected: "hello",
		},
		{
			name:     "common prefix",
			a:        "CreateDcrProviderRequestAuth0",
			b:        "CreateDcrProviderRequestAzureAd",
			expected: "CreateDcrProviderRequestA",
		},
		{
			name:     "no common prefix",
			a:        "alpha",
			b:        "beta",
			expected: "",
		},
		{
			name:     "empty strings",
			a:        "",
			b:        "",
			expected: "",
		},
		{
			name:     "one empty string",
			a:        "hello",
			b:        "",
			expected: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := commonPrefix(tc.a, tc.b)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestCommonSuffix(t *testing.T) {
	tests := []struct {
		name     string
		a        string
		b        string
		expected string
	}{
		{
			name:     "identical strings",
			a:        "hello",
			b:        "hello",
			expected: "hello",
		},
		{
			name:     "common suffix",
			a:        "ConfigureOIDCIdentityProviderConfig",
			b:        "SAMLIdentityProviderConfig",
			expected: "IdentityProviderConfig",
		},
		{
			name:     "no common suffix",
			a:        "alpha",
			b:        "beta",
			expected: "a",
		},
		{
			name:     "empty strings",
			a:        "",
			b:        "",
			expected: "",
		},
		{
			name:     "one empty string",
			a:        "hello",
			b:        "",
			expected: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := commonSuffix(tc.a, tc.b)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestCleanSingleVariantName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "removes Config suffix",
			input:    "SomethingConfig",
			expected: "Something",
		},
		{
			name:     "removes Configuration suffix",
			input:    "SomethingConfiguration",
			expected: "Something",
		},
		{
			name:     "removes Provider suffix",
			input:    "SomethingProvider",
			expected: "Something",
		},
		{
			name:     "removes Request suffix",
			input:    "SomethingRequest",
			expected: "Something",
		},
		{
			name:     "removes Configure prefix",
			input:    "ConfigureSomething",
			expected: "Something",
		},
		{
			name:     "removes Create prefix",
			input:    "CreateSomething",
			expected: "Something",
		},
		{
			name:     "removes Update prefix",
			input:    "UpdateSomething",
			expected: "Something",
		},
		{
			name:     "removes multiple prefixes/suffixes",
			input:    "CreateSomethingRequest",
			expected: "Something",
		},
		{
			name:     "no prefixes or suffixes to remove",
			input:    "Something",
			expected: "Something",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := cleanSingleVariantName(tc.input)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestFixInitialisms(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "Http becomes HTTP",
			input:    "CreateDcrConfigHttpInRequest",
			expected: "CreateDcrConfigHTTPInRequest",
		},
		{
			name:     "trailing Http becomes HTTP",
			input:    "CreateDcrProviderRequestHttp",
			expected: "CreateDcrProviderRequestHTTP",
		},
		{
			name:     "Url becomes URL",
			input:    "DcrBaseUrl",
			expected: "DcrBaseURL",
		},
		{
			name:     "Api becomes API",
			input:    "DcrConfigPropertyApiKey",
			expected: "DcrConfigPropertyAPIKey",
		},
		{
			name:     "trailing Id becomes ID",
			input:    "DcrConfigPropertyInitialClientId",
			expected: "DcrConfigPropertyInitialClientID",
		},
		{
			name:     "already correct initialisms unchanged",
			input:    "DcrBaseURL",
			expected: "DcrBaseURL",
		},
		{
			name:     "multiple initialisms fixed",
			input:    "HttpApiUrl",
			expected: "HTTPAPIURL",
		},
		{
			name:     "no initialisms unchanged",
			input:    "CreatePortal",
			expected: "CreatePortal",
		},
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := fixInitialisms(tc.input)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestSplitPascalCase(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []string
	}{
		{
			name:     "simple PascalCase",
			input:    "CreatePortal",
			expected: []string{"Create", "Portal"},
		},
		{
			name:     "multiple words",
			input:    "CreateDcrConfigHttpInRequest",
			expected: []string{"Create", "Dcr", "Config", "Http", "In", "Request"},
		},
		{
			name:     "single word",
			input:    "Portal",
			expected: []string{"Portal"},
		},
		{
			name:     "existing acronym sequence",
			input:    "DcrBaseURL",
			expected: []string{"Dcr", "Base", "U", "R", "L"},
		},
		{
			name:     "empty string",
			input:    "",
			expected: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := splitPascalCase(tc.input)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestFormatSchemaComment(t *testing.T) {
	tests := []struct {
		name     string
		typeName string
		desc     string
		expected string
	}{
		{
			name:     "empty description",
			typeName: "Labels",
			desc:     "",
			expected: "// Labels is a type alias.\n",
		},
		{
			name:     "description does not start with type name",
			typeName: "Labels",
			desc:     "Store metadata of an entity.",
			expected: "// Labels Store metadata of an entity.\n",
		},
		{
			name:     "description starts with type name - no stutter",
			typeName: "Labels",
			desc:     "Labels store metadata of an entity.",
			expected: "// Labels store metadata of an entity.\n",
		},
		{
			name:     "description starts with type name followed by dot",
			typeName: "Labels",
			desc:     "Labels.",
			expected: "// Labels.\n",
		},
		{
			name:     "description equals type name exactly",
			typeName: "Labels",
			desc:     "Labels",
			expected: "// Labels\n",
		},
		{
			name:     "trailing empty lines are stripped",
			typeName: "Labels",
			desc:     "Labels store metadata.\n\n",
			expected: "// Labels store metadata.\n",
		},
		{
			name:     "multiline with trailing empty lines stripped",
			typeName: "Labels",
			desc:     "Labels store metadata.\n\nKeys must be 1-63 chars.\n\n",
			expected: "// Labels store metadata.\n//\n// Keys must be 1-63 chars.\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := formatSchemaComment(tc.typeName, tc.desc)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestCollectSDKOpsBoolFields(t *testing.T) {
	g := NewGenerator(Config{})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name: "enabled",
				Type: "boolean",
			},
			{
				Name: "settings",
				Type: "object",
				Properties: []*parser.Property{
					{
						Name: "nested_enabled",
						Type: "boolean",
					},
				},
			},
			{
				Name: "items",
				Type: "array",
				Items: &parser.Property{
					Type: "object",
					Properties: []*parser.Property{
						{
							Name: "item_enabled",
							Type: "boolean",
						},
					},
				},
			},
			{
				Name: "flags",
				Type: "object",
				AdditionalProperties: &parser.Property{
					Type: "boolean",
				},
			},
		},
	}

	assert.Equal(t, []sdkOpsBoolField{
		{Label: "enabled", Path: []string{"enabled"}},
		{Label: "flags.{}", Path: []string{"flags", "{}"}},
		{Label: "items.[].item_enabled", Path: []string{"items", "[]", "item_enabled"}},
		{Label: "settings.nested_enabled", Path: []string{"settings", "nested_enabled"}},
	}, g.collectSDKOpsBoolFields(schema))
}

func TestCollectSDKOpsConstFields_DescendsUnionMembers(t *testing.T) {
	g := NewGenerator(Config{})
	g.parsed = &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"UpstreamAuth": {
				Name:                 "UpstreamAuth",
				OneOf:                []*parser.Property{{RefName: "UpstreamAuthAWS"}},
				Discriminator:        "type",
				DiscriminatorMapping: map[string]string{"aws": "UpstreamAuthAWS"},
			},
			"UpstreamAuthAWS": {
				Name: "UpstreamAuthAWS",
				Properties: []*parser.Property{
					{Name: "type", Type: "string", Enum: []any{"aws"}},
					{Name: "region", Type: "string"},
				},
			},
			"WorkloadIdentityFederation": {
				Name:                 "WorkloadIdentityFederation",
				OneOf:                []*parser.Property{{RefName: "WorkloadIdentityFederationAwsIam"}},
				Discriminator:        "source",
				DiscriminatorMapping: map[string]string{"aws_iam": "WorkloadIdentityFederationAwsIam"},
			},
			"WorkloadIdentityFederationAwsIam": {
				Name: "WorkloadIdentityFederationAwsIam",
				Properties: []*parser.Property{
					{Name: "source", Type: "string", Enum: []any{"aws_iam"}},
					{Name: "aws", RefName: "UpstreamAuthAWS"},
				},
			},
			"AuthGCP": {
				Name: "AuthGCP",
				Properties: []*parser.Property{
					{Name: "workload_identity_federation", RefName: "WorkloadIdentityFederation"},
				},
			},
		},
	}
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name:                 "auth",
				OneOf:                []*parser.Property{{RefName: "AuthGCP"}},
				Discriminator:        "type",
				DiscriminatorMapping: map[string]string{"gcp": "AuthGCP"},
			},
		},
	}

	assert.Equal(t, []sdkOpsConstField{
		{
			Label: "auth.gcp.workload_identity_federation.aws_iam.aws.type",
			Path:  []string{"auth", "gcp", "workload_identity_federation", "aws_iam", "aws"},
			Key:   "type",
			Value: "aws",
		},
	}, g.collectSDKOpsConstFields(schema))
}

func TestGenerateSDKOps_NormalizesBooleanFields(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name: "name",
				Type: "string",
			},
			{
				Name: "rbac_enabled",
				Type: "boolean",
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortal",
			},
		},
	}

	content, err := g.generateSDKOps("Portal", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, "var PortalSDKOpsBoolFields = []PortalSDKOpsBoolField")
	assert.Contains(t, content, "func (s *PortalAPISpec) marshalSDKOpsPayload() ([]byte, error)")
	assert.Contains(t, content, "data, err := s.marshalSDKOpsPayload()")
	assert.Contains(t, content, "Label: \"rbac_enabled\"")
	assert.Contains(t, content, "failed to normalize PortalAPISpec SDK payload")
	assert.Contains(t, content, "case \"Enabled\":")
	assert.Contains(t, content, "return true, nil")
	assert.NotContains(t, content, "error) {\n\n\tdata")
	assert.NotContains(t, content, "err)\n\n\tvar target")
	assert.NotContains(t, content, "}var target")
	assert.NotContains(t, content, "}\n\n\n// ToCreate")
	assert.Contains(t, content, "}\n\tvar target")
	assert.Contains(t, content, "}\n\n// ToCreate")
	assert.NotContains(t, content, "flattenSDKUnions(", "no union: nothing to flatten")
	assert.Contains(t, content, "if pm, ok := payload.(map[string]any); ok {")
	assert.Contains(t, content, "if err := normalizePortalSDKOpsBoolFields(pm); err != nil {")
}

func TestGenerateSDKOps_FlattensOnlyUnionPaths(t *testing.T) {
	// flattenSDKUnions rewrites only the generated unions: free-form (data-keyed)
	// subtrees and plain objects hold user data, such as
	// {"provider": "headroom", "headroom": {...}}, which Konnect would reject
	// with "unknown field" errors once hoisted.
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name: "name",
				Type: "string",
			},
			{
				Name: "config",
				Type: "object",
				AdditionalProperties: &parser.Property{
					Type: "object",
				},
			},
			{
				Name:          "auth",
				Type:          "object",
				Discriminator: "auth_method",
				OneOf: []*parser.Property{
					{Name: "Variant", Type: "object", Properties: []*parser.Property{{Name: "token", Type: "string"}}},
				},
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortal",
			},
		},
	}

	content, err := g.generateSDKOps("Portal", schema, opsConfig)
	require.NoError(t, err)
	_, err = format.Source([]byte(content))
	require.NoError(t, err)

	assert.Contains(t, content, "var PortalSDKOpsFreeformKeyFields = []sdkOpsFreeformKeyField")
	assert.Contains(t, content, "var PortalSDKOpsUnionFlattenFields = []sdkOpsUnionFlattenField{\n\t{\n\t\tPath: []string{\n\t\t\t\"auth\",\n\t\t},\n\t\tDiscriminator: \"authMethod\",\n\t},\n}")
	assert.Contains(t, content, "payload = flattenSDKUnions(payload, PortalSDKOpsUnionFlattenFields)")
}

func TestGenerateSDKOps_SensitiveFreeformLeaf(t *testing.T) {
	// A free-form leaf that is itself a dataSource target (like
	// AIGatewayPolicy spec.apiSpec.config) must be emitted with Sensitive: true
	// so flattenSensitiveDataExcept unwraps its own DataSource wrapper while
	// leaving the user data below it verbatim. Non-sensitive free-form leaves
	// (labels) must stay unmarked, so user data that merely looks like a
	// DataSource wrapper is not collapsed.
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		DataSources: map[string][]config.DataSourceConfig{
			"Portal": {{Path: "spec.apiSpec.config", Type: "Secret"}},
		},
	})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name: "name",
				Type: "string",
			},
			{
				Name: "config",
				Type: "object",
			},
			{
				Name: "labels",
				Type: "object",
				AdditionalProperties: &parser.Property{
					Type: "object",
				},
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortal",
			},
		},
	}

	content, err := g.generateSDKOps("Portal", schema, opsConfig)
	require.NoError(t, err)
	_, err = format.Source([]byte(content))
	require.NoError(t, err)

	assert.Contains(t, content, "payload = flattenSensitiveDataExcept(payload, PortalSDKOpsFreeformKeyFields)")
	assert.NotContains(t, content, "payload = flattenSensitiveData(payload)")
	// Only the sensitive free-form leaf (config) is marked.
	assert.Equal(t, 1, strings.Count(content, "Sensitive: true,"))
}

func TestGenerateSDKOps_OmitsDoubleBlankLineBeforeMarshalPayload(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name: "name",
				Type: "string",
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreateEventGatewayListenerRequest",
			},
		},
	}

	content, err := g.generateSDKOps("EventGatewayListener", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, ")\n\nfunc (s *EventGatewayListenerAPISpec) marshalSDKOpsPayload() ([]byte, error) {")
	assert.NotContains(t, content, ")\n\n\nfunc (s *EventGatewayListenerAPISpec) marshalSDKOpsPayload() ([]byte, error) {")
}

func TestGenerateSDKOps_DuplicateRequestTypeUsesOpSpecificMethods(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name: "title",
				Type: "string",
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.PortalCustomization",
			},
			"update": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.PortalCustomization",
			},
		},
	}

	content, err := g.generateSDKOps("PortalCustomization", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, "func (s *PortalCustomizationAPISpec) ToCreatePortalCustomization()")
	assert.Contains(t, content, "func (s *PortalCustomizationAPISpec) ToUpdatePortalCustomization()")
	assert.NotContains(t, content, "func (s *PortalCustomizationAPISpec) ToPortalCustomization()")
}

func TestGenerateSDKOps_RootUnionUsesSelectedVariantPayload(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{
				Name:    "CreateDcrProviderRequestAuth0",
				RefName: "CreateDcrProviderRequestAuth0",
				Properties: []*parser.Property{
					{
						Name:     "provider_config",
						RefName:  "CreateDcrConfigAuth0InRequest",
						Required: true,
					},
				},
			},
			{
				Name:    "CreateDcrProviderRequestHttp",
				RefName: "CreateDcrProviderRequestHttp",
				Properties: []*parser.Property{
					{
						Name:     "provider_config",
						RefName:  "CreateDcrConfigHTTPInRequest",
						Required: true,
					},
				},
			},
		},
		Properties: []*parser.Property{
			{
				Name: "auth0",
				Type: "object",
				Properties: []*parser.Property{
					{
						Name: "provider_config",
						Type: "object",
						Properties: []*parser.Property{
							{
								Name: "use_developer_managed_scopes",
								Type: "boolean",
							},
						},
					},
				},
			},
			{
				Name: "http",
				Type: "object",
				Properties: []*parser.Property{
					{
						Name: "provider_config",
						Type: "object",
						Properties: []*parser.Property{
							{
								Name: "allow_multiple_credentials",
								Type: "boolean",
							},
						},
					},
				},
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreateDcrProviderRequest",
			},
			"update": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateDcrProviderRequest",
			},
		},
	}

	content, err := g.generateSDKOps("DcrProvider", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, "func (s *DcrProviderAPISpec) selectedSDKOpsPayload(payload map[string]any) ([]byte, string, error)")
	assert.Contains(t, content, `selected = payload["auth0"]`)
	assert.Contains(t, content, `selected = payload["http"]`)
	assert.Contains(t, content, "DcrProvider config is required")
	assert.Contains(t, content, "CreateCreateDcrProviderRequestAuth0")
	assert.Contains(t, content, "CreateCreateDcrProviderRequestHTTP")
	assert.Contains(t, content, `configPayload, ok := selected["provider_config"]`)
	assert.Contains(t, content, "CreateProviderConfigUpdateDcrConfigAuth0InRequest")
	assert.Contains(t, content, "target.ProviderConfig = &unionValue")
	assert.Contains(t, content, "failed to normalize DcrProviderAPISpec SDK payload")
	assert.NotContains(t, content, "}\n\n\n// ToCreate")
	assert.Contains(t, content, "}\n\n// ToCreate")
	assert.NotContains(t, content, `selected["dcr_config"]`)
	assert.NotContains(t, content, "target.DcrConfig = &unionValue")
}

func TestGenerateSDKOps_RootUnionUsesDirectUpdateConstructorForUnionRequests(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{
				Name:    "AIGatewayModelAPI",
				RefName: "AIGatewayModelAPI",
				Properties: []*parser.Property{
					{Name: "formats", RefName: "AIGatewayModelFormat", Required: true},
					{Name: "config", RefName: "AIGatewayModelAPIConfig", Required: true},
					{Name: "capabilities", RefName: "Capabilities", Required: true},
				},
			},
			{
				Name:    "AIGatewayModelModel",
				RefName: "AIGatewayModelModel",
				Properties: []*parser.Property{
					{Name: "formats", RefName: "AIGatewayModelFormat", Required: true},
					{Name: "config", RefName: "AIGatewayModelModelConfig", Required: true},
					{Name: "capabilities", RefName: "AIGatewayModelModelCapabilities", Required: true},
				},
			},
		},
		Properties: []*parser.Property{
			{Name: "api", Type: "object"},
			{Name: "model", Type: "object"},
		},
		DiscriminatorMapping: map[string]string{
			"api":   "AIGatewayModelAPI",
			"model": "AIGatewayModelModel",
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayModelRequest",
			},
			"update": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayModelRequest",
			},
		},
	}

	content, err := g.generateSDKOps("AIGatewayModel", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, "CreateCreateAIGatewayModelRequestAPI")
	assert.Contains(t, content, "CreateCreateAIGatewayModelRequestModel")
	assert.Contains(t, content, "CreateUpdateAIGatewayModelRequestAPI")
	assert.Contains(t, content, "CreateUpdateAIGatewayModelRequestModel")
	assert.NotContains(t, content, `configPayload, ok := selected["config"]`)
	assert.NotContains(t, content, "target.Config = &unionValue")
}

// TestGenerateSDKOps_RootUnionConstructorSuffixUsesDiscriminatorNotTypeName
// guards against regressing https://github.com/Kong/kong-operator: the SDK's
// constructor suffix is derived from the discriminator value ("openid-connect"
// -> "OpenidConnect"), not from the variant's schema type name
// (AIGatewayIdentityProviderOpenIDConnect). The two diverge whenever the type
// name carries an initialism ("OpenID") the discriminator spelling doesn't
// ("openid"); using the type name produces a constructor call
// (...OpenIDConnect) that doesn't exist in the SDK.
func TestGenerateSDKOps_RootUnionConstructorSuffixUsesDiscriminatorNotTypeName(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{
				Name:    "AIGatewayIdentityProviderKeyAuth",
				RefName: "AIGatewayIdentityProviderKeyAuth",
			},
			{
				Name:    "AIGatewayIdentityProviderOpenIDConnect",
				RefName: "AIGatewayIdentityProviderOpenIDConnect",
			},
		},
		Properties: []*parser.Property{
			{Name: "key-auth", Type: "object"},
			{Name: "openid-connect", Type: "object"},
		},
		DiscriminatorMapping: map[string]string{
			"key-auth":       "AIGatewayIdentityProviderKeyAuth",
			"openid-connect": "AIGatewayIdentityProviderOpenIDConnect",
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayIdentityProviderRequest",
			},
			"update": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayIdentityProviderRequest",
			},
		},
	}

	content, err := g.generateSDKOps("AIGatewayIdentityProvider", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, "CreateCreateAIGatewayIdentityProviderRequestKeyAuth")
	assert.Contains(t, content, "CreateCreateAIGatewayIdentityProviderRequestOpenidConnect")
	assert.Contains(t, content, "CreateUpdateAIGatewayIdentityProviderRequestKeyAuth")
	assert.Contains(t, content, "CreateUpdateAIGatewayIdentityProviderRequestOpenidConnect")
	assert.NotContains(t, content, "CreateCreateAIGatewayIdentityProviderRequestOpenIDConnect")
	assert.NotContains(t, content, "CreateUpdateAIGatewayIdentityProviderRequestOpenIDConnect")
	// The member struct type name is unaffected — it's a real SDK type spelled with "OpenID".
	assert.Contains(t, content, "AIGatewayIdentityProviderOpenIDConnect")
}

func TestGenerateSDKOps_RootUnionUsesWrappedOperationsBodyMetadata(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{
				Name:    "EventGatewayConsumeSchemaValidationPolicy",
				RefName: "EventGatewayConsumeSchemaValidationPolicy",
			},
			{
				Name:    "EventGatewayModifyHeadersPolicyCreate",
				RefName: "EventGatewayModifyHeadersPolicyCreate",
			},
			{
				Name:    "EventGatewayDecryptPolicy",
				RefName: "EventGatewayDecryptPolicy",
			},
			{
				Name:    "EventGatewaySkipRecordPolicyCreate",
				RefName: "EventGatewaySkipRecordPolicyCreate",
			},
		},
		Properties: []*parser.Property{
			{Name: "schema_validation", Type: "object"},
			{Name: "modify_headers", Type: "object"},
			{Name: "decrypt", Type: "object"},
			{Name: "skip_record", Type: "object"},
		},
		DiscriminatorMapping: map[string]string{
			"schema_validation": "EventGatewayConsumeSchemaValidationPolicy",
			"modify_headers":    "EventGatewayModifyHeadersPolicyCreate",
			"decrypt":           "EventGatewayDecryptPolicy",
			"skip_record":       "EventGatewaySkipRecordPolicyCreate",
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/operations.CreateEventGatewayVirtualClusterConsumePolicyRequest",
			},
			"update": {
				Path: "github.com/Kong/sdk-konnect-go/models/operations.UpdateEventGatewayVirtualClusterConsumePolicyRequest",
			},
		},
	}

	content, err := g.generateSDKOps("EventGatewayVirtualClusterConsumePolicy", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, "body := sdkkonnectcomp.CreateEventGatewayConsumePolicyCreateSchemaValidation(member)")
	assert.Contains(t, content, "EventGatewayConsumePolicyCreate: &body")
	assert.Contains(t, content, "var body sdkkonnectcomp.EventGatewayConsumePolicyUpdate")
	assert.Contains(t, content, "EventGatewayConsumePolicyUpdate: &body")
	assert.NotContains(t, content, "CreateEventGatewayVirtualClusterConsumePolicyCreateSchemaValidation")
	assert.NotContains(t, content, "EventGatewayVirtualClusterConsumePolicyCreate:")
	assert.NotContains(t, content, "EventGatewayVirtualClusterConsumePolicyUpdate:")
}

func TestGenerateSDKOps_RootUnionOmitsDoubleBlankLineBeforeMarshalPayload(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{
				Name:    "CreateDcrProviderRequestAuth0",
				RefName: "CreateDcrProviderRequestAuth0",
				Properties: []*parser.Property{
					{
						Name:     "provider_config",
						RefName:  "CreateDcrConfigAuth0InRequest",
						Required: true,
					},
				},
			},
			{
				Name:    "CreateDcrProviderRequestHttp",
				RefName: "CreateDcrProviderRequestHttp",
				Properties: []*parser.Property{
					{
						Name:     "provider_config",
						RefName:  "CreateDcrConfigHTTPInRequest",
						Required: true,
					},
				},
			},
		},
		Properties: []*parser.Property{
			{
				Name: "auth0",
				Type: "object",
				Properties: []*parser.Property{
					{
						Name: "provider_config",
						Type: "object",
						Properties: []*parser.Property{
							{
								Name: "issuer",
								Type: "string",
							},
						},
					},
				},
			},
			{
				Name: "http",
				Type: "object",
				Properties: []*parser.Property{
					{
						Name: "provider_config",
						Type: "object",
						Properties: []*parser.Property{
							{
								Name: "endpoint",
								Type: "string",
							},
						},
					},
				},
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreateDcrProviderRequest",
			},
			"update": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateDcrProviderRequest",
			},
		},
	}

	content, err := g.generateSDKOps("DcrProvider", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, ")\n\nfunc (s *DcrProviderAPISpec) marshalSDKOpsPayload() (map[string]any, error) {")
	assert.NotContains(t, content, ")\n\n\nfunc (s *DcrProviderAPISpec) marshalSDKOpsPayload() (map[string]any, error) {")
}

func TestGenerateSDKOps_NestedUnionFlattensSelectedPayload(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name:    "config",
				RefName: "Config",
				OneOf: []*parser.Property{
					{
						Name:    "OIDCIdentityProviderConfig",
						RefName: "OIDCIdentityProviderConfig",
					},
					{
						Name:    "SAMLIdentityProviderConfig",
						RefName: "SAMLIdentityProviderConfig",
					},
				},
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreateIdentityProvider",
			},
			"update": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateIdentityProvider",
			},
		},
	}

	content, err := g.generateSDKOps("IdentityProviderRequest", schema, opsConfig)
	require.NoError(t, err)
	// The generic walker flattens the listed unions — no per-field codegen.
	assert.Contains(t, content, "payload = flattenSDKUnions(payload, IdentityProviderRequestSDKOpsUnionFlattenFields)")
	assert.Contains(t, content, "Path: []string{\n\t\t\t\"config\",\n\t\t},\n\t\tDiscriminator: \"type\",")
	assert.NotContains(t, content, `rawConfig, ok := payload["config"]`)
	assert.NotContains(t, content, `objectConfig["type"]`)
	assert.NotContains(t, content, `selectedConfig = objectConfig["oidc"]`)
}

func TestFindRootUnionUpdatePayloadProperty(t *testing.T) {
	t.Run("prefers single required ref property", func(t *testing.T) {
		prop, err := findRootUnionUpdatePayloadProperty([]*parser.Property{
			{Name: "display_name"},
			{Name: "provider_config", RefName: "CreatePayload", Required: true},
			{Name: "labels"},
		})
		require.NoError(t, err)
		require.NotNil(t, prop)
		assert.Equal(t, "provider_config", prop.Name)
	})

	t.Run("falls back to single ref property", func(t *testing.T) {
		prop, err := findRootUnionUpdatePayloadProperty([]*parser.Property{
			{Name: "provider_config", RefName: "CreatePayload"},
			{Name: "labels"},
		})
		require.NoError(t, err)
		require.NotNil(t, prop)
		assert.Equal(t, "provider_config", prop.Name)
	})

	t.Run("errors on multiple required ref properties", func(t *testing.T) {
		prop, err := findRootUnionUpdatePayloadProperty([]*parser.Property{
			{Name: "provider_config", RefName: "CreatePayload", Required: true},
			{Name: "client_config", RefName: "CreateClientPayload", Required: true},
		})
		require.Error(t, err)
		assert.Nil(t, prop)
		assert.Contains(t, err.Error(), "multiple required ref payload properties")
	})

	t.Run("errors on ambiguous ref properties", func(t *testing.T) {
		prop, err := findRootUnionUpdatePayloadProperty([]*parser.Property{
			{Name: "provider_config", RefName: "CreatePayload"},
			{Name: "client_config", RefName: "CreateClientPayload"},
		})
		require.Error(t, err)
		assert.Nil(t, prop)
		assert.Contains(t, err.Error(), "multiple ref payload properties")
	})

	t.Run("returns nil when no ref properties", func(t *testing.T) {
		prop, err := findRootUnionUpdatePayloadProperty([]*parser.Property{
			{Name: "display_name"},
		})
		require.NoError(t, err)
		assert.Nil(t, prop)
	})
}

func TestGenerateSDKOpsTest_AssertsNormalizedPayload(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name: "name",
				Type: "string",
			},
			{
				Name: "rbac_enabled",
				Type: "boolean",
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortal",
			},
		},
	}

	content, err := g.generateSDKOpsTest("Portal", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, `RBACEnabled: "Enabled"`)
	assert.Contains(t, content, `require.Equal(t, true, payload["rbac_enabled"])`)
	assert.Contains(t, content, `require.Equal(t, "test-value", payload["name"])`)
}

func TestGenerateSDKOpsTest_UsesRawConfiguredSensitiveFields(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		DataSources: map[string][]config.DataSourceConfig{
			"EventGatewayBackendCluster": {
				{
					Path: "spec.apiSpec.key",
					Type: "Secret",
				},
			},
		},
	})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name: "key",
				Type: "string",
			},
		},
	}
	parsed := &parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreateEventGatewayBackendClusterRequest": schema,
		},
		Schemas: map[string]*parser.Schema{},
	}
	require.NoError(t, g.buildSensitiveLeaves(parsed))
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreateBackendClusterRequest",
			},
		},
	}

	content, err := g.generateSDKOpsTest("EventGatewayBackendCluster", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, `Key: SensitiveDataSource{Type: SensitiveDataSourceTypeInline, Value: new("test-value")}`)
	assert.Contains(t, content, `require.Equal(t, "test-value", payload["key"])`)
}

func TestGenerateSDKOpsTest_SupportsPointerAndNamedFields(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name:     "description",
				Type:     "string",
				Nullable: true,
			},
			{
				Name:    "labels",
				Type:    "object",
				RefName: "Labels",
				AdditionalProperties: &parser.Property{
					Name:    "value",
					Type:    "string",
					RefName: "LabelsValue",
				},
			},
			{
				Name:    "min_runtime_version",
				Type:    "string",
				RefName: "MinRuntimeVersion",
			},
			{
				Name:    "name",
				Type:    "string",
				RefName: "GatewayName",
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreateGatewayRequest",
			},
		},
	}

	content, err := g.generateSDKOpsTest("KonnectEventGateway", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, `Description: new("test-value")`)
	assert.Contains(t, content, `Labels: Labels{"test-key": "test-value"}`)
	assert.Contains(t, content, `MinRuntimeVersion: MinRuntimeVersion("test-value")`)
	assert.Contains(t, content, `Name: GatewayName("test-value")`)
	assert.Contains(t, content, `require.Equal(t, map[string]any{"test-key": "test-value"}, payload["labels"])`)
	assert.Contains(t, content, `require.Equal(t, "test-value", payload["min_runtime_version"])`)
	assert.Contains(t, content, `require.Equal(t, "test-value", payload["name"])`)
}

func TestGenerateSDKOpsTest_SkipsTypeAssertionsForUpdateMethods(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name: "enabled",
				Type: "boolean",
			},
			{
				Name: "type",
				Type: "string",
				Enum: []any{"oidc", "saml"},
			},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreateIdentityProvider",
			},
			"update": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateIdentityProvider",
			},
		},
	}

	content, err := g.generateSDKOpsTest("IdentityProviderRequest", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, `func TestIdentityProviderRequestAPISpec_ToCreateIdentityProvider`)
	// Enum-typed fields use a valid enum value (the first) rather than a placeholder.
	assert.Contains(t, content, `Type: "oidc"`)
	assert.Contains(t, content, `require.Equal(t, "oidc", payload["type"])`)
	assert.Contains(t, content, `func TestIdentityProviderRequestAPISpec_ToUpdateIdentityProvider`)
	// type assertions are skipped for update methods, so it appears exactly once.
	assert.Equal(t, 1, strings.Count(content, `Type: "oidc"`))
}

func TestGenerateSDKOpsTest_NegativeCaseAssertsMissingConfigError(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{RefName: "AIGatewayCustomPolicyInstalledRequest"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayCustomPolicyRequest",
			},
			"update": {
				Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayCustomPolicyRequest",
			},
		},
	}

	content, err := g.generateSDKOpsTest("AIGatewayCustomPolicy", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, `require.ErrorContains(t, err, "AIGatewayCustomPolicy config is required")`)
	assert.NotContains(t, content, `require.Error(t, err)`)
}

func TestParseSDKTypePath(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantImport string
		wantType   string
		wantErr    bool
	}{
		{
			name:       "valid SDK type path",
			input:      "github.com/Kong/sdk-konnect-go/models/components.CreatePortal",
			wantImport: "github.com/Kong/sdk-konnect-go/models/components",
			wantType:   "CreatePortal",
		},
		{
			name:       "valid path with nested packages",
			input:      "github.com/Kong/sdk-konnect-go/models/operations.ListPortals",
			wantImport: "github.com/Kong/sdk-konnect-go/models/operations",
			wantType:   "ListPortals",
		},
		{
			name:    "no dot separator",
			input:   "noDotAtAll",
			wantErr: true,
		},
		{
			name:    "leading dot",
			input:   ".CreatePortal",
			wantErr: true,
		},
		{
			name:    "trailing dot",
			input:   "github.com/Kong/sdk-konnect-go/models/components.",
			wantErr: true,
		},
		{
			name:    "empty string",
			input:   "",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			importPath, typeName, err := ParseSDKTypePath(tc.input)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantImport, importPath)
			assert.Equal(t, tc.wantType, typeName)
		})
	}
}

func TestParseSDKRequestBodyInfo(t *testing.T) {
	tests := []struct {
		name       string
		importPath string
		typeName   string
		wantField  string
		wantType   string
		wantPtr    bool
	}{
		{
			name:       "create consume policy request",
			importPath: "github.com/Kong/sdk-konnect-go/models/operations",
			typeName:   "CreateEventGatewayVirtualClusterConsumePolicyRequest",
			wantField:  "EventGatewayConsumePolicyCreate",
			wantType:   "EventGatewayConsumePolicyCreate",
			wantPtr:    true,
		},
		{
			name:       "update consume policy request",
			importPath: "github.com/Kong/sdk-konnect-go/models/operations",
			typeName:   "UpdateEventGatewayVirtualClusterConsumePolicyRequest",
			wantField:  "EventGatewayConsumePolicyUpdate",
			wantType:   "EventGatewayConsumePolicyUpdate",
			wantPtr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info, err := ParseSDKRequestBodyInfo(tc.importPath, tc.typeName)
			require.NoError(t, err)
			assert.Equal(t, tc.wantField, info.FieldName)
			assert.Equal(t, tc.wantType, info.TypeName)
			assert.Equal(t, tc.wantPtr, info.Pointer)
		})
	}
}

func TestGenerateKonnectControllerSetupDispatcher(t *testing.T) {
	infos := []*WatchFileInfo{
		{
			Entity:         "Portal",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		},
		{
			Entity:         "PortalIdentityProviderRequest",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		},
		{
			Entity:         "EventGatewayDataPlaneCertificate",
			APIAlias:       "configurationv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/configuration/v1alpha1",
		},
	}

	file, err := GenerateKonnectControllerSetupDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Equal(t, "zz_generated_konnect_controller_setup.go", file.Name)
	assert.Equal(t, "modules/manager", file.RelativeDir)
	assert.Contains(t, file.Content, "package manager")
	assert.Contains(t, file.Content, "func generatedControllersForKonnectEntities(")
	assert.Contains(t, file.Content, "newKonnectEntityController[konnectv1alpha1.PortalIdentityProviderRequest](controllerFactory)")
	assert.Contains(t, file.Content, "newKonnectEntityController[configurationv1alpha1.EventGatewayDataPlaneCertificate](controllerFactory)")
	assert.Contains(t, file.Content, "newKonnectEntityController[konnectv1alpha1.Portal](controllerFactory)")

	idxIdentity := strings.Index(file.Content, "PortalIdentityProviderRequest")
	idxEventCert := strings.Index(file.Content, "EventGatewayDataPlaneCertificate")
	idxPortal := strings.Index(file.Content, "newKonnectEntityController[konnectv1alpha1.Portal](controllerFactory)")
	assert.Less(t, idxEventCert, idxPortal)
	assert.Less(t, idxPortal, idxIdentity)

	formatted, err := format.Source([]byte(file.Content))
	require.NoError(t, err)
	assert.Equal(t, string(formatted), file.Content)
}

func TestGenerateKonnectIndexOptionsDispatcher(t *testing.T) {
	infos := []*WatchFileInfo{
		{
			Entity:         "Portal",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		},
		{
			Entity:         "PortalIdentityProviderRequest",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		},
		{
			Entity:         "KonnectEventDataPlaneCertificate",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		},
	}

	file, err := GenerateKonnectIndexOptionsDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Equal(t, "zz_generated_konnect_index_options.go", file.Name)
	assert.Equal(t, "modules/manager", file.RelativeDir)
	assert.Contains(t, file.Content, "package manager")
	assert.Contains(t, file.Content, "func generatedIndexOptionsForKonnectEntities(")
	assert.Contains(t, file.Content, "index.OptionsForPortalIdentityProviderRequest()")
	assert.Contains(t, file.Content, "index.OptionsForKonnectEventDataPlaneCertificate()")
	assert.Contains(t, file.Content, "index.OptionsForPortal()")

	idxIdentity := strings.Index(file.Content, "OptionsForPortalIdentityProviderRequest")
	idxEventCert := strings.Index(file.Content, "OptionsForKonnectEventDataPlaneCertificate")
	idxPortal := strings.Index(file.Content, "index.OptionsForPortal()")
	assert.Less(t, idxEventCert, idxPortal)
	assert.Less(t, idxPortal, idxIdentity)

	formatted, err := format.Source([]byte(file.Content))
	require.NoError(t, err)
	assert.Equal(t, string(formatted), file.Content)
}

func TestGenerateAIGatewayIndexOptionsDispatcher(t *testing.T) {
	infos := []*WatchFileInfo{
		{
			Entity: "AIGatewayVault",
			Group:  "aiconfiguration.konghq.com",
		},
		{
			Entity: "AIGatewayModel",
			Group:  "aiconfiguration.konghq.com",
		},
		{
			Entity: "Portal",
			Group:  "konnect.konghq.com",
		},
	}

	file, err := GenerateAIGatewayIndexOptionsDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Equal(t, "zz_generated_aigateway_index_options.go", file.Name)
	assert.Equal(t, "internal/utils/index", file.RelativeDir)
	assert.Contains(t, file.Content, "package index")
	assert.Contains(t, file.Content, "func OptionsForAIGatewayEntities() []Option {")
	assert.Contains(t, file.Content, "OptionsForAIGatewayModel()")
	assert.Contains(t, file.Content, "OptionsForAIGatewayVault()")
	assert.NotContains(t, file.Content, "OptionsForPortal()")

	idxModel := strings.Index(file.Content, "OptionsForAIGatewayModel()")
	idxVault := strings.Index(file.Content, "OptionsForAIGatewayVault()")
	assert.Less(t, idxModel, idxVault)

	formatted, err := format.Source([]byte(file.Content))
	require.NoError(t, err)
	assert.Equal(t, string(formatted), file.Content)

	empty, err := GenerateAIGatewayIndexOptionsDispatcher(nil)
	require.NoError(t, err)
	assert.Nil(t, empty)
}

func TestGenerateOnPremEventGatewayEntitiesDispatcher(t *testing.T) {
	const (
		group = "configuration.konghq.com"
		alias = "configurationv1alpha1"
		path  = "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	)
	onPrem := []config.EntityGVKConfig{{Group: "eventgateway.konghq.com", Version: "v1alpha1", Kind: "OnPremEventGateway"}}
	entity := func(name, parentKind string, gatewayKinds []config.EntityGVKConfig) *WatchFileInfo {
		info := &WatchFileInfo{
			Entity:         name,
			APIAlias:       alias,
			APIPackagePath: path,
			Group:          group,
			GatewayKinds:   gatewayKinds,
		}
		if parentKind != "" {
			info.ParentKind = parentKind
			info.ParentGroup = group
		}
		return info
	}

	t.Run("roots accepting the gateway and their descendants", func(t *testing.T) {
		infos := []*WatchFileInfo{
			// Listed before its parent: the descendants are found whatever the order.
			entity("EventGatewayVirtualClusterProducePolicy", "EventGatewayVirtualCluster", nil),
			entity("EventGatewayVirtualCluster", "EventGatewayBackendCluster", nil),
			entity("EventGatewayBackendCluster", "KonnectEventGateway", onPrem),
			entity("EventGatewayListenerPolicy", "EventGatewayListener", nil),
			entity("EventGatewayListener", "KonnectEventGateway", onPrem),
			// A root that only accepts a KonnectEventGateway, and its child.
			entity("KonnectOnlyRoot", "KonnectEventGateway", nil),
			entity("KonnectOnlyChild", "KonnectOnlyRoot", nil),
			// A root accepting another gateway kind.
			entity("AIGatewayPolicy", "KonnectAIGateway", []config.EntityGVKConfig{
				{Group: "aigateway.konghq.com", Version: "v1alpha1", Kind: "OnPremAIGateway"},
			}),
			// A child of a same-named kind in another group.
			{
				Entity: "OtherGroupChild", APIAlias: "otherv1alpha1", APIPackagePath: "example.com/other",
				Group: "other.konghq.com", ParentKind: "EventGatewayListener", ParentGroup: "other.konghq.com",
			},
		}

		file, err := GenerateOnPremEventGatewayEntitiesDispatcher(infos)
		require.NoError(t, err)
		require.NotNil(t, file)

		assert.Equal(t, "zz_generated_entities.go", file.Name)
		assert.Equal(t, "controller/eventgateway/onprem", file.RelativeDir)
		assert.Contains(t, file.Content, "package onprem")
		for _, kind := range []string{
			"EventGatewayBackendCluster", "EventGatewayListener", "EventGatewayListenerPolicy",
			"EventGatewayVirtualCluster", "EventGatewayVirtualClusterProducePolicy",
		} {
			assert.Contains(t, file.Content, "&configurationv1alpha1."+kind+"{},")
			assert.Contains(t, file.Content, `{Group: "configuration.konghq.com", Kind: "`+kind+`"}:`)
		}
		for _, kind := range []string{"KonnectOnlyRoot", "KonnectOnlyChild", "AIGatewayPolicy", "OtherGroupChild"} {
			assert.NotContains(t, file.Content, kind)
		}
		assert.NotContains(t, file.Content, "example.com/other")
		assert.Contains(t, file.Content,
			`// +kubebuilder:rbac:groups=configuration.konghq.com,resources=eventgatewaybackendclusters;eventgatewaylistenerpolicies;eventgatewaylisteners;eventgatewayvirtualclusterproducepolicies;eventgatewayvirtualclusters,verbs=get;list;watch`)
		assert.Contains(t, file.Content, `configurationv1alpha1.GroupVersion.WithResource("eventgatewaylistenerpolicies"),`)
		assert.Contains(t, file.Content, "index.OptionsForEventGatewayListenerPolicy(),")
		assert.NotContains(t, file.Content, "index.OptionsForKonnectOnlyRoot()")
		assert.Contains(t, file.Content, `configurationv1alpha1.GroupVersion.WithResource("eventgatewayvirtualclusterproducepolicies"),`)
		assert.Contains(t, file.Content, "index.OptionsForEventGatewayBackendCluster(),")
		assert.Contains(t, file.Content, "index.OptionsForEventGatewayVirtualClusterProducePolicy(),")

		formatted, err := format.Source([]byte(file.Content))
		require.NoError(t, err)
		assert.Equal(t, string(formatted), file.Content)
	})

	t.Run("parent entities", func(t *testing.T) {
		infos := []*WatchFileInfo{
			entity("EventGatewaySchemaRegistry", "KonnectEventGateway", onPrem),
			entity("EventGatewayBackendCluster", "KonnectEventGateway", onPrem),
			entity("EventGatewayVirtualCluster", "EventGatewayBackendCluster", nil),
			entity("EventGatewayVirtualClusterConsumePolicy", "EventGatewayVirtualCluster", nil),
		}

		file, err := GenerateOnPremEventGatewayEntitiesDispatcher(infos)
		require.NoError(t, err)
		require.NotNil(t, file)

		assert.Contains(t, file.Content, `	reflect.TypeFor[*configurationv1alpha1.EventGatewayVirtualCluster](): {
		{&configurationv1alpha1.EventGatewayBackendCluster{}, func() client.ObjectList { return &configurationv1alpha1.EventGatewayVirtualClusterList{} },
			index.IndexFieldEventGatewayVirtualClusterOnEventGatewayBackendClusterRef},
	},`)
		assert.Contains(t, file.Content, `	reflect.TypeFor[*configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy](): {
		{&configurationv1alpha1.EventGatewayVirtualCluster{}, func() client.ObjectList { return &configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyList{} },
			index.IndexFieldEventGatewayVirtualClusterConsumePolicyOnEventGatewayVirtualClusterRef},
	},`)
		assert.NotContains(t, file.Content, "reflect.TypeFor[*configurationv1alpha1.EventGatewayBackendCluster]()",
			"a root's gateway is no parent entity")

		formatted, err := format.Source([]byte(file.Content))
		require.NoError(t, err)
		assert.Equal(t, string(formatted), file.Content)
	})

	t.Run("no parent entities", func(t *testing.T) {
		file, err := GenerateOnPremEventGatewayEntitiesDispatcher([]*WatchFileInfo{
			entity("EventGatewayListener", "KonnectEventGateway", onPrem),
		})
		require.NoError(t, err)
		require.NotNil(t, file)

		assert.Contains(t, file.Content, "var parentEntities = map[reflect.Type][]parentEntity{}")
	})

	t.Run("no entity accepts the gateway", func(t *testing.T) {
		file, err := GenerateOnPremEventGatewayEntitiesDispatcher([]*WatchFileInfo{
			entity("KonnectOnlyRoot", "KonnectEventGateway", nil),
		})
		require.NoError(t, err)
		assert.Nil(t, file)
	})

	t.Run("explicit opt out excludes roots and descendants but keeps siblings", func(t *testing.T) {
		skippedRoot := entity("SkippedRoot", "KonnectEventGateway", onPrem)
		skippedRoot.SkipOnPremEventGateway = true
		skippedChild := entity("SkippedChild", "EventGatewayBackendCluster", nil)
		skippedChild.SkipOnPremEventGateway = true
		file, err := GenerateOnPremEventGatewayEntitiesDispatcher([]*WatchFileInfo{
			skippedRoot,
			entity("ChildOfSkippedRoot", "SkippedRoot", nil),
			skippedChild,
			entity("ChildOfSkippedChild", "SkippedChild", nil),
			entity("EventGatewayBackendCluster", "KonnectEventGateway", onPrem),
			entity("EventGatewayVirtualCluster", "EventGatewayBackendCluster", nil),
		})
		require.NoError(t, err)
		require.NotNil(t, file)
		for _, kind := range []string{"SkippedRoot", "ChildOfSkippedRoot", "SkippedChild", "ChildOfSkippedChild"} {
			assert.NotContains(t, file.Content, kind)
			assert.NotContains(t, file.Content, strings.ToLower(kind))
		}
		assert.Contains(t, file.Content, "&configurationv1alpha1.EventGatewayBackendCluster{},")
		assert.Contains(t, file.Content, "&configurationv1alpha1.EventGatewayVirtualCluster{},")
		assert.Contains(t, file.Content, "index.OptionsForEventGatewayBackendCluster(),")
		assert.Contains(t, file.Content, "index.OptionsForEventGatewayVirtualCluster(),")

		file, err = GenerateOnPremEventGatewayEntitiesDispatcher([]*WatchFileInfo{skippedRoot})
		require.NoError(t, err)
		assert.Nil(t, file)
	})
}

func TestGenerateKonnectConstraintsDispatcher(t *testing.T) {
	infos := []*WatchFileInfo{
		{
			Entity:         "Portal",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		},
		{
			Entity:         "PortalIdentityProviderRequest",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		},
	}

	file, err := GenerateKonnectConstraintsDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Equal(t, "zz_generated_supported_types.go", file.Name)
	assert.Equal(t, "controller/konnect/constraints", file.RelativeDir)
	assert.Contains(t, file.Content, "package constraints")
	assert.Contains(t, file.Content, "type SupportedGeneratedKonnectEntityType interface")
	assert.Contains(t, file.Content, "konnectv1alpha1.PortalIdentityProviderRequest")
	assert.Contains(t, file.Content, "konnectv1alpha1.Portal")

	formatted, err := format.Source([]byte(file.Content))
	require.NoError(t, err)
	assert.Equal(t, string(formatted), file.Content)
}

func TestGenerateKonnectAPIAuthWatchDispatcher(t *testing.T) {
	infos := []*WatchFileInfo{
		{
			Entity:         "Portal",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			IsRoot:         true,
		},
		{
			Entity:         "PortalIdentityProviderRequest",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		},
		{
			Entity:         "KonnectEventGateway",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			IsRoot:         true,
		},
	}

	file, err := GenerateKonnectAPIAuthWatchDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Equal(t, "zz_generated_konnectapiauth_watch.go", file.Name)
	assert.Equal(t, "controller/konnect", file.RelativeDir)
	assert.Contains(t, file.Content, "generatedKonnectAPIAuthReferencingTypes")
	assert.Contains(t, file.Content, "&konnectv1alpha1.KonnectEventGateway{}")
	assert.Contains(t, file.Content, "&konnectv1alpha1.Portal{}")
	assert.NotContains(t, file.Content, "IdentityProviderRequest")

	formatted, err := format.Source([]byte(file.Content))
	require.NoError(t, err)
	assert.Equal(t, string(formatted), file.Content)
}

func TestGenerateSDKFactoryDispatcher(t *testing.T) {
	infos := []*SDKFactoryFileInfo{
		{
			Entity:                 "Portal",
			SDKInterfaceImportPath: "github.com/Kong/sdk-konnect-go",
			SDKInterfaceTypeName:   "PortalsSDK",
			SDKFieldName:           "Portals",
		},
		{
			Entity:                 "IdentityProviderRequest",
			SDKInterfaceImportPath: "github.com/Kong/sdk-konnect-go",
			SDKInterfaceTypeName:   "PortalAuthSettingsSDK",
			SDKFieldName:           "PortalAuthSettings",
		},
		{
			Entity:                 "KonnectEventDataPlaneCertificate",
			SDKInterfaceImportPath: "github.com/Kong/sdk-konnect-go",
			SDKInterfaceTypeName:   "EventGatewayDataPlaneCertificatesSDK",
			SDKFieldName:           "EventGatewayDataPlaneCertificates",
		},
	}

	file, err := GenerateSDKFactoryDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Equal(t, "zz_generated_sdkfactory.go", file.Name)
	assert.Equal(t, "controller/konnect/ops/sdk", file.RelativeDir)
	assert.Contains(t, file.Content, "type GeneratedSDK interface {")
	assert.Contains(t, file.Content, "GetPortalAuthSettingsSDK() sdkkonnectgo.PortalAuthSettingsSDK")
	assert.Contains(t, file.Content, "GetEventGatewayDataPlaneCertificatesSDK() sdkkonnectgo.EventGatewayDataPlaneCertificatesSDK")
	assert.Contains(t, file.Content, "return w.sdk.PortalAuthSettings")
	assert.Contains(t, file.Content, "return w.sdk.EventGatewayDataPlaneCertificates")

	idxIdentity := strings.Index(file.Content, "GetPortalAuthSettingsSDK()")
	idxEventCert := strings.Index(file.Content, "GetEventGatewayDataPlaneCertificatesSDK()")
	idxPortal := strings.Index(file.Content, "GetPortalsSDK()")
	assert.Less(t, idxIdentity, idxEventCert)
	assert.Less(t, idxEventCert, idxPortal)
}

func TestGenerateMockSDKFactoryDispatcher(t *testing.T) {
	infos := []*SDKFactoryFileInfo{
		{
			Entity:                 "Portal",
			SDKInterfaceImportPath: "github.com/Kong/sdk-konnect-go",
			SDKInterfaceTypeName:   "PortalsSDK",
			SDKFieldName:           "Portals",
		},
		{
			Entity:                 "IdentityProviderRequest",
			SDKInterfaceImportPath: "github.com/Kong/sdk-konnect-go",
			SDKInterfaceTypeName:   "PortalAuthSettingsSDK",
			SDKFieldName:           "PortalAuthSettings",
		},
		{
			Entity:                 "KonnectEventDataPlaneCertificate",
			SDKInterfaceImportPath: "github.com/Kong/sdk-konnect-go",
			SDKInterfaceTypeName:   "EventGatewayDataPlaneCertificatesSDK",
			SDKFieldName:           "EventGatewayDataPlaneCertificates",
		},
		{
			Entity:                 "KonnectEventGateway",
			SDKInterfaceImportPath: "github.com/Kong/sdk-konnect-go",
			SDKInterfaceTypeName:   "EventGatewaysSDK",
			SDKFieldName:           "EventGateways",
		},
	}

	file, err := GenerateMockSDKFactoryDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Equal(t, "zz_generated_sdkfactory_mock.go", file.Name)
	assert.Equal(t, "test/mocks/sdkmocks", file.RelativeDir)
	assert.Contains(t, file.Content, "package sdkmocks")
	assert.Contains(t, file.Content, "type generatedMockSDKWrapper struct {")
	assert.Contains(t, file.Content, "*mocks.MockEventGatewaysSDK")
	assert.Contains(t, file.Content, "*mocks.MockEventGatewayDataPlaneCertificatesSDK")
	assert.Contains(t, file.Content, "*mocks.MockPortalsSDK")
	assert.Contains(t, file.Content, "*mocks.MockPortalAuthSettingsSDK")
	assert.Contains(t, file.Content, "func newGeneratedMockSDKWrapper(t *testing.T) generatedMockSDKWrapper {")
	assert.Contains(t, file.Content, "mocks.NewMockEventGatewaysSDK(t)")
	assert.Contains(t, file.Content, "mocks.NewMockEventGatewayDataPlaneCertificatesSDK(t)")
	assert.Contains(t, file.Content, "func (m generatedMockSDKWrapper) GetPortalsSDK() sdkkonnectgo.PortalsSDK {")
	assert.Contains(t, file.Content, "return m.PortalAuthSettingsSDK")
	formatted, err := format.Source([]byte(file.Content))
	require.NoError(t, err)
	assert.Equal(t, string(formatted), file.Content)

	idxIdentity := strings.Index(file.Content, "*mocks.MockPortalAuthSettingsSDK")
	idxEvent := strings.Index(file.Content, "*mocks.MockEventGatewaysSDK")
	idxEventCert := strings.Index(file.Content, "*mocks.MockEventGatewayDataPlaneCertificatesSDK")
	idxPortal := strings.Index(file.Content, "*mocks.MockPortalsSDK")
	assert.Less(t, idxIdentity, idxEvent)
	assert.Less(t, idxEventCert, idxEvent)
	assert.Less(t, idxEventCert, idxPortal)
}

func TestGenerateSDKFactoryDispatcher_SharedInterface(t *testing.T) {
	// AIGatewayConsumer and AIGatewayConsumerCredential both use the
	// AIGatewayConsumersSDK interface. The factory must emit the getter and
	// interface entry exactly once to avoid duplicate declarations.
	infos := []*SDKFactoryFileInfo{
		{
			Entity:                 "AIGatewayConsumer",
			SDKInterfaceImportPath: "github.com/Kong/sdk-konnect-go",
			SDKInterfaceTypeName:   "AIGatewayConsumersSDK",
			SDKFieldName:           "AIGatewayConsumers",
		},
		{
			Entity:                 "AIGatewayConsumerCredential",
			SDKInterfaceImportPath: "github.com/Kong/sdk-konnect-go",
			SDKInterfaceTypeName:   "AIGatewayConsumersSDK",
			SDKFieldName:           "AIGatewayConsumers",
		},
	}

	file, err := GenerateSDKFactoryDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	// One entry in the GeneratedSDK interface and one getter func => 2 total.
	assert.Equal(t, 2, strings.Count(file.Content, "GetAIGatewayConsumersSDK()"),
		"shared SDK interface must not produce duplicate getter declarations")
	formatted, err := format.Source([]byte(file.Content))
	require.NoError(t, err)
	assert.Equal(t, string(formatted), file.Content)

	// The mock factory must likewise deduplicate fields, constructors and methods.
	mockFile, err := GenerateMockSDKFactoryDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, mockFile)
	assert.Equal(t, 1, strings.Count(mockFile.Content, "*mocks.MockAIGatewayConsumersSDK"),
		"shared SDK interface must not produce duplicate mock fields")
	assert.Equal(t, 1, strings.Count(mockFile.Content, "mocks.NewMockAIGatewayConsumersSDK(t)"),
		"shared SDK interface must not produce duplicate mock constructors")
	mockFormatted, err := format.Source([]byte(mockFile.Content))
	require.NoError(t, err)
	assert.Equal(t, string(mockFormatted), mockFile.Content)
}

func TestGenerateSchemaTypes_MapWithValueTypes(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
	})

	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"Labels": {
				Name:          "Labels",
				Description:   "Labels store metadata.",
				Type:          "object",
				MaxProperties: func() *int64 { v := int64(50); return &v }(),
				AdditionalProperties: &parser.Property{
					Type:      "string",
					MinLength: func() *int64 { v := int64(1); return &v }(),
					MaxLength: func() *int64 { v := int64(63); return &v }(),
					Pattern:   `^[a-z0-9A-Z]+$`,
				},
			},
			"LabelsUpdate": {
				Name:        "LabelsUpdate",
				Description: "LabelsUpdate store metadata.",
				Type:        "object",
				AdditionalProperties: &parser.Property{
					Type:      "string",
					MinLength: func() *int64 { v := int64(1); return &v }(),
					MaxLength: func() *int64 { v := int64(63); return &v }(),
					Pattern:   `^[a-z0-9A-Z]+$`,
				},
			},
		},
	}

	refs := map[string]bool{
		"Labels":       true,
		"LabelsUpdate": true,
	}

	content := g.generateSchemaTypes(refs, parsed, nil)

	// Labels should generate a value type with native markers, then a map type using it
	assert.Contains(t, content, "type LabelsValue string")
	assert.Contains(t, content, "type Labels map[string]LabelsValue")
	assert.Contains(t, content, "+kubebuilder:validation:MinLength=1")
	assert.Contains(t, content, "+kubebuilder:validation:MaxLength=63")
	assert.Contains(t, content, "+kubebuilder:validation:Pattern=`^[a-z0-9A-Z]+$`")

	// LabelsUpdate should also generate a value type
	assert.Contains(t, content, "type LabelsUpdateValue string")
	assert.Contains(t, content, "type LabelsUpdate map[string]LabelsUpdateValue")

	// MaxProperties goes on the map type declaration: field-level markers on
	// named map types are rejected by controller-gen (the field schema has no
	// `type:` when field markers are applied) and silently dropped. Only
	// Labels declares maxProperties, so only its declaration carries it.
	assert.Contains(t, content, "// +kubebuilder:validation:MaxProperties=50\ntype Labels map[string]LabelsValue")
	assert.NotContains(t, content, "MaxProperties=50\ntype LabelsUpdate")
	assert.NotContains(t, content, "XValidation")
}

func TestGenerateSchemaTypes_NoValueTypeForNonMapTypes(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
	})

	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"GatewayName": {
				Name:        "GatewayName",
				Description: "The name of the Gateway.",
				Type:        "string",
			},
		},
	}

	refs := map[string]bool{
		"GatewayName": true,
	}

	content := g.generateSchemaTypes(refs, parsed, nil)

	assert.Contains(t, content, "type GatewayName string")
	assert.NotContains(t, content, "Value")
	assert.NotContains(t, content, "XValidation")
	assert.NotContains(t, content, "MaxProperties")
}

func TestGenerateRBAC(t *testing.T) {
	t.Run("gateway kinds use gateways plural", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
		})

		assert.Equal(t, "gateways", g.resourceNameForKind("Gateway"))
		assert.Equal(t, "konnecteventgateways", g.resourceNameForKind("KonnectEventGateway"))
	})

	t.Run("plurals match the CRDs generated by controller-gen", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "configuration.konghq.com",
			APIVersion: "v1alpha1",
		})

		// A vowel before a final "y" keeps it: "keys", not "keies".
		assert.Equal(t, "eventgatewaystatickeys", g.resourceNameForKind("EventGatewayStaticKey"))
		assert.Equal(t, "eventgatewaylistenerpolicies", g.resourceNameForKind("EventGatewayListenerPolicy"))
		assert.Equal(t, "eventgatewaytlstrustbundles", g.resourceNameForKind("EventGatewayTLSTrustBundle"))
		assert.Equal(t, "eventgatewayschemaregistries", g.resourceNameForKind("EventGatewaySchemaRegistry"))
	})

	t.Run("single entity", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "x-konnect.konghq.com",
			APIVersion: "v1alpha1",
		})

		content, err := g.generateRBAC([]string{"Portal"})
		require.NoError(t, err)
		assert.Contains(t, content, "Code generated by CRD generation pipeline. DO NOT EDIT.")
		assert.Contains(t, content, "package konnect")
		assert.Contains(t, content, "//+kubebuilder:rbac:groups=x-konnect.konghq.com,resources=portals,verbs=get;list;watch;update;patch")
		assert.Contains(t, content, "//+kubebuilder:rbac:groups=x-konnect.konghq.com,resources=portals/status,verbs=update;patch")
		assert.Contains(t, content, "//+kubebuilder:rbac:groups=x-konnect.konghq.com,resources=portals/finalizers,verbs=update;patch")
	})

	t.Run("multiple entities sorted", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
		})

		content, err := g.generateRBAC([]string{"KonnectEventGateway", "SomeOtherEntity"})
		require.NoError(t, err)
		assert.Contains(t, content, "resources=konnecteventgateways,")
		assert.Contains(t, content, "resources=someotherentities,")
	})
}

func TestGenerate_NoRBACWithoutReconcilerConfig(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:             "x-konnect.konghq.com",
		APIVersion:           "v1alpha1",
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/x-konnect/v1alpha1",
		APIGroupPackageAlias: "xkonnectv1alpha1",
		// No ReconcilerConfig set — entity has no reconciler entry.
	})

	files, err := g.Generate(&parser.ParsedSpec{
		RequestBodies: map[string]*parser.Schema{
			"CreatePortal": {Name: "CreatePortal"},
		},
		Schemas: map[string]*parser.Schema{},
	})
	require.NoError(t, err)

	for _, f := range files {
		assert.NotContains(t, f.Name, "zz_generated_reconciler_generic_rbac_",
			"expected no RBAC file when entity has no reconciler config, got %q", f.Name)
	}
}

func TestGenerateReconcilerFiles_IncludesRBAC(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:             "x-konnect.konghq.com",
		APIVersion:           "v1alpha1",
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/x-konnect/v1alpha1",
		APIGroupPackageAlias: "xkonnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Portal": {IsRoot: new(true)},
		},
	})

	files, err := g.generateReconcilerFiles(
		[]string{"Portal"},
		map[string]*parser.Schema{
			"Portal": {Name: "CreatePortal"},
		},
	)
	require.NoError(t, err)

	var rbacFile *GeneratedFile
	for i, f := range files {
		if f.Name == "zz_generated_reconciler_generic_rbac_xkonnectv1alpha1.go" {
			rbacFile = &files[i]
			break
		}
	}
	require.NotNil(t, rbacFile, "expected RBAC file in generated files")
	assert.Equal(t, "controller/konnect", rbacFile.RelativeDir)
	assert.Contains(t, rbacFile.Content, "//+kubebuilder:rbac:groups=x-konnect.konghq.com,resources=portals,verbs=get;list;watch;update;patch")
}

func TestGenerateReconcilerFiles_SkipOnPremEventGateway(t *testing.T) {
	for _, skip := range []bool{false, true} {
		t.Run(fmt.Sprintf("skip=%t", skip), func(t *testing.T) {
			g := NewGenerator(Config{
				APIGroup:             "konnect.konghq.com",
				APIVersion:           "v1alpha1",
				APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
				APIGroupPackageAlias: "konnectv1alpha1",
				ReconcilerConfig: map[string]*config.ReconcilerConfig{
					"Portal": {IsRoot: new(true), SkipOnPremEventGateway: skip},
				},
			})
			_, err := g.generateReconcilerFiles(
				[]string{"Portal"}, map[string]*parser.Schema{"Portal": {Name: "CreatePortal"}},
			)
			require.NoError(t, err)
			require.Len(t, g.watchInfos, 1)
			assert.Equal(t, skip, g.watchInfos[0].SkipOnPremEventGateway)

			controllers, err := GenerateKonnectControllerSetupDispatcher(g.watchInfos)
			require.NoError(t, err)
			assert.Contains(t, controllers.Content, "newKonnectEntityController[konnectv1alpha1.Portal]")
			indexes, err := GenerateKonnectIndexOptionsDispatcher(g.watchInfos)
			require.NoError(t, err)
			assert.Contains(t, indexes.Content, "index.OptionsForPortal()")
			watches, err := GenerateWatchDispatcher(g.watchInfos)
			require.NoError(t, err)
			assert.Contains(t, watches.Content, "PortalReconciliationWatchOptions")
		})
	}
}

func TestGenerateOpsCreate_RootEntity(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Portal": {IsRoot: new(true)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal",
		Tags:               []string{"Portals"},
		SuccessResponseRef: "PortalResponse",
		RespIDIsPointer:    false,
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortal"},
		},
	}

	file, info, err := g.generateOpsCreate("Portal", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.Equal(t, "zz_generated_ops_portal.go", file.Name)
	assert.Equal(t, "GetPortalsSDK", info.SDKGetter)

	// Root entity: no parent ID guard, direct SDK call.
	assert.NotContains(t, file.Content, "parentID")
	assert.NotContains(t, file.Content, "CantPerformOperationWithoutParentIDError")
	assert.Contains(t, file.Content, "sdk.CreatePortal(ctx, *req)")

	// Non-pointer ID: no pointer dereference.
	assert.Contains(t, file.Content, `resp.PortalResponse.ID == ""`)
	assert.Contains(t, file.Content, "obj.SetKonnectID(resp.PortalResponse.ID)")
	assert.NotContains(t, file.Content, "*resp.PortalResponse.ID")
}

func TestGenerateOpsCreate_NonRootEntity(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"IdentityProviderRequest": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal-identity-provider",
		Tags:               []string{"Portal Auth Settings"},
		SuccessResponseRef: "IdentityProvider",
		RespIDIsPointer:    true,
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal", FieldName: "PortalRef"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateIdentityProvider"},
		},
	}

	file, info, err := g.generateOpsCreate("IdentityProviderRequest", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.Equal(t, "zz_generated_ops_identityproviderrequest.go", file.Name)
	assert.Equal(t, "GetPortalAuthSettingsSDK", info.SDKGetter)

	// Non-root: parentID guard present.
	assert.Contains(t, file.Content, "parentID := obj.GetPortalID()")
	assert.Contains(t, file.Content, `CantPerformOperationWithoutParentIDError{Entity: obj, Parent: "Portal", Op: CreateOp}`)

	// Scoped SDK call passes parentID.
	assert.Contains(t, file.Content, "sdk.CreatePortalIdentityProvider(ctx, parentID, *req)")
	assert.NotContains(t, file.Content, "sdk.CreatePortalIdentityProvider(ctx, *req)")

	// Pointer ID: dereference in nil check and SetKonnectID.
	assert.Contains(t, file.Content, "resp.IdentityProvider.ID == nil")
	assert.Contains(t, file.Content, "*resp.IdentityProvider.ID")
	assert.Contains(t, file.Content, "obj.SetKonnectID(*resp.IdentityProvider.ID)")
}

func TestGenerateOpsCreate_RootUnionResponseExtractsVariantID(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
	})

	schema := &parser.Schema{
		OperationID:        "create-ai-gateway-model",
		Tags:               []string{"AI Gateway Models"},
		SuccessResponseRef: "AIGatewayModel",
		OneOf: []*parser.Property{
			{RefName: "AIGatewayModelAPI"},
			{RefName: "AIGatewayModelModel"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayModelRequest"},
		},
	}

	file, info, err := g.generateOpsCreate("AIGatewayModel", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.Contains(t, file.Content, "if resp == nil || resp.AIGatewayModel == nil {")
	// The ID is read from the set variant's top-level ID field first: every
	// response variant carries it, and marshaling the whole union fails when
	// a partially populated response (e.g. a test mock) holds a zero nested
	// non-pointer union, whose MarshalJSON requires one member to be set.
	// The JSON round-trip stays as the fallback for unions nested more than
	// one level deep, where MarshalJSON flattens every level down to the real
	// API JSON shape.
	assert.Contains(t, file.Content, "resp.AIGatewayModel.AIGatewayModelAIGatewayModelAPI.ID")
	assert.Contains(t, file.Content, `ID string `+"`json:\"id\"`")
	assert.Contains(t, file.Content, "json.Marshal(resp.AIGatewayModel)")
	assert.Contains(t, file.Content, "obj.SetKonnectID(respID)")
	assert.NotContains(t, file.Content, "resp.AIGatewayModel.ID")
}

func TestGenerateOpsCreate_NonRootEntityWithParentTypeOverride(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectEventDataPlaneCertificate": {
				IsRoot:           new(false),
				ParentEntityType: "KonnectEventGateway",
			},
		},
	})

	schema := &parser.Schema{
		OperationID:          "create-event-gateway-data-plane-certificate",
		Tags:                 []string{"Event Gateway Data Plane Certificates"},
		SuccessResponseRef:   "EventGatewayDataPlaneCertificate",
		RespIDIsPointer:      false,
		CreateReqBodyPointer: true,
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "Gateway", FieldName: "GatewayRef"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		RequireClient: true,
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateEventGatewayDataPlaneCertificateRequest"},
		},
	}

	file, info, err := g.generateOpsCreate("KonnectEventDataPlaneCertificate", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	// parentIDGetter must use dep.EntityName ("Gateway") not ParentEntityType ("KonnectEventGateway"),
	// because crdFuncsTemplate emits GetGatewayID() based on the OAS path param.
	assert.Contains(t, file.Content, "parentID := obj.GetGatewayID()")

	// ParentEntityName uses ParentEntityType override in the error message.
	assert.Contains(t, file.Content, `Parent: "KonnectEventGateway"`)
	assert.True(t, info.NeedsClient)
	assert.Contains(t, file.Content, `"sigs.k8s.io/controller-runtime/pkg/client"`)
	assert.Contains(t, file.Content, "cl client.Client")
	assert.Contains(t, file.Content, "obj.ToCreateEventGatewayDataPlaneCertificateRequest(ctx, cl)")
	assert.Contains(t, file.Content, "sdk.CreateEventGatewayDataPlaneCertificate(ctx, parentID, req)")
}

func TestGenerateOpsCreate_NonRootEntityMissingDependency_ReturnsError(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Orphan": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-orphan",
		Tags:               []string{"Orphans"},
		SuccessResponseRef: "Orphan",
		Dependencies:       nil, // No deps despite IsRoot=false.
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateOrphan"},
		},
	}

	_, _, err := g.generateOpsCreate("Orphan", schema, opsConfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no parent dependency")
}

func TestGenerateOpsCreateDispatcher(t *testing.T) {
	infos := []*OpsCreateFileInfo{
		{
			Entity:         "Portal",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			SDKGetter:      "GetPortalsSDK",
		},
		{
			Entity:         "KonnectEventDataPlaneCertificate",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			SDKGetter:      "GetEventGatewayDataPlaneCertificatesSDK",
			NeedsClient:    true,
		},
	}

	file, err := GenerateOpsCreateDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Equal(t, "zz_generated_ops_create.go", file.Name)
	assert.Contains(t, file.Content, "func CreateGeneratedOps[")
	assert.Contains(t, file.Content, `"sigs.k8s.io/controller-runtime/pkg/client"`)
	assert.Contains(t, file.Content, "cl client.Client")
	assert.Contains(t, file.Content, "return createPortal(ctx, sdk.GetPortalsSDK(), ent)")
	assert.Contains(t, file.Content, "return createKonnectEventDataPlaneCertificate(ctx, cl, sdk.GetEventGatewayDataPlaneCertificatesSDK(), ent)")
	assert.NotContains(t, file.Content, "updatePortal")
	assert.NotContains(t, file.Content, "deletePortal")
}

func TestGenerateEntityOpsFile_UsesConfiguredSDKInterface(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalPage": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal-page",
		Tags:               []string{"Pages"},
		SuccessResponseRef: "PortalPageResponse",
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		UpdateOperationID: "update-portal-page",
		UpdateTags:        []string{"Pages"},
		UpdatePathParams:  []string{"portalId", "pageId"},
		DeleteOperationID: "delete-portal-page",
		DeleteTags:        []string{"Pages"},
		DeletePathParams:  []string{"portalId", "pageId"},
		ListOperationID:   "list-portal-pages",
		ListTags:          []string{"Pages"},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortalPageRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdatePortalPageRequest"},
			"delete": {},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.PortalPagesSDK",
			FieldName: "PortalPages",
		},
	}

	res, err := g.generateEntityOpsFile("PortalPage", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)
	require.NotNil(t, res.TestFile)
	require.NotNil(t, res.CreateInfo)
	require.NotNil(t, res.UpdateInfo)
	require.NotNil(t, res.DeleteInfo)
	require.NotNil(t, res.GetForUIDInfo)

	assert.Contains(t, res.File.Content, "sdk sdkkonnectgo.PortalPagesSDK")
	assert.NotContains(t, res.File.Content, "sdk sdkkonnectgo.PagesSDK")
	assert.Equal(t, "GetPortalPagesSDK", res.CreateInfo.SDKGetter)
	assert.Equal(t, "GetPortalPagesSDK", res.UpdateInfo.SDKGetter)
	assert.Equal(t, "GetPortalPagesSDK", res.DeleteInfo.SDKGetter)
	assert.Equal(t, "GetPortalPagesSDK", res.GetForUIDInfo.SDKGetter)
	assert.NotNil(t, res.SDKFactoryInfo)
	assert.Equal(t, "PortalPagesSDK", res.SDKFactoryInfo.SDKInterfaceTypeName)
	assert.Equal(t, "PortalPages", res.SDKFactoryInfo.SDKFieldName)
	assert.Equal(t, "zz_generated_ops_portalpage_test.go", res.TestFile.Name)
	assert.Contains(t, res.TestFile.Content, "mocks.NewMockPortalPagesSDK(t)")
	assert.Contains(t, res.TestFile.Content, "obj.SetPortalID(parentID)")
}

func TestBuildOpsControllerRootUnionFixture_AIGatewayModelUsesValidFixture(t *testing.T) {
	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{RefName: "AIGatewayModelAPI"},
			{RefName: "AIGatewayModelModel"},
		},
	}

	fixture := buildOpsControllerRootUnionFixture("AIGatewayModel", schema, "konnectv1alpha1")
	require.NotNil(t, fixture)
	assert.Equal(t, "AIGatewayModelConfigTypeAPI", fixture.TypeConstName)
	assert.Equal(t, "API", fixture.VariantField)
	assert.Contains(t, fixture.VariantValue, "AIGatewayModelAPI{DisplayName:")
	assert.Contains(t, fixture.VariantValue, "Capabilities: []string{\"llm/v1/chat\"}")
}

func TestGenerateEntityOpsFile_ControllerOpsTestsUseSafeNamedRefLiterals(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalIdentityProviderRequest": {IsRoot: new(false), ParentEntityType: "Portal"},
		},
	})

	schema := &parser.Schema{
		Properties: []*parser.Property{
			{
				Name: "enabled",
				Type: "boolean",
			},
			{
				Name:    "type",
				Type:    "string",
				RefName: "PortalIdentityProviderType",
			},
		},
		OperationID:        "create-portal-identity-provider",
		Tags:               []string{"PortalAuthSettings"},
		SuccessResponseRef: "PortalIdentityProvider",
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		UpdateOperationID: "update-portal-identity-provider",
		UpdateTags:        []string{"PortalAuthSettings"},
		UpdatePathParams:  []string{"portalId", "id"},
		DeleteOperationID: "delete-portal-identity-provider",
		DeleteTags:        []string{"PortalAuthSettings"},
		DeletePathParams:  []string{"portalId", "id"},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.PortalCreateIdentityProvider"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.PortalUpdateIdentityProvider"},
			"delete": {},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.PortalAuthSettingsSDK",
			FieldName: "PortalAuthSettings",
		},
		SkipGetForUID: true,
	}

	res, err := g.generateEntityOpsFile("PortalIdentityProviderRequest", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)
	require.NotNil(t, res.TestFile)

	assert.Contains(t, res.File.Content, "ToPortalCreateIdentityProvider")
	assert.Contains(t, res.File.Content, "PortalUpdateIdentityProvider:")
	assert.Contains(t, res.TestFile.Content, `Type: "test-value"`)
	assert.NotContains(t, res.TestFile.Content, "PortalIdentityProviderType(")
	assert.Contains(t, res.TestFile.Content, "PortalUpdateIdentityProvider:")
}

func TestGenerateEntityOpsFile_GetForUIDUsesUIDTagFilter(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalPage": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		ListOperationID: "list-portal-pages",
		ListTags:        []string{"Pages"},
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		UseUIDTagFilter: true,
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.PortalPagesSDK",
			FieldName: "PortalPages",
		},
	}

	res, err := g.generateEntityOpsFile("PortalPage", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)
	require.NotNil(t, res.GetForUIDInfo)

	assert.Contains(t, res.File.Content, "Tags: new(UIDLabelForObject(obj))")
	assert.Contains(t, res.File.Content, "PortalID: parentID")
	assert.Contains(t, res.File.Content, "switch id := any(entry.GetID()).(type)")
	assert.NotContains(t, res.File.Content, "entry.GetLabels()[KubernetesUIDLabelKey]")
}

func TestGenerateEntityOpsFile_GetForUIDUsesUIDTagFilter_Golden(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/configuration/v1alpha1",
		APIGroupPackageAlias: "configurationv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KongService": {IsRoot: new(false), ParentEntityType: "KonnectGatewayControlPlane"},
		},
	})

	schema := &parser.Schema{
		ListOperationID: "list-service",
		ListTags:        []string{"Services"},
		Dependencies: []*parser.Dependency{
			{ParamName: "controlPlaneId", EntityName: "ControlPlane"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		UseUIDTagFilter: true,
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.ServicesSDK",
			FieldName: "Services",
		},
	}

	res, err := g.generateEntityOpsFile("KongService", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)

	got, err := format.Source([]byte(res.File.Content))
	require.NoError(t, err)

	want, err := os.ReadFile(filepath.Join("testdata", "zz_generated_ops_kongservice_getforuid_uid_tag_filter.golden.go"))
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

func TestGenerateEntityOpsFile_GetForUIDUsesConfiguredMatchFields(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectEventDataPlaneCertificate": {IsRoot: new(false), ParentEntityType: "KonnectEventGateway"},
		},
	})

	schema := &parser.Schema{
		ListOperationID:        "list-event-gateway-data-plane-certificates",
		ListTags:               []string{"EventGatewayDataPlaneCertificates"},
		ListSuccessResponseRef: "ListEventGatewayDataPlaneCertificatesResponse",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "KonnectEventGateway"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		GetForUID: &config.GetForUIDConfig{
			MatchFields: []config.GetForUIDMatchField{
				{
					ObjectField:   "Spec.APISpec.Certificate",
					ResponseField: "Certificate",
				},
				{
					ObjectField:   "Spec.APISpec.Name",
					ResponseField: "Name",
				},
				{
					ObjectField:   "Spec.APISpec.Description",
					ResponseField: "Description",
					SkipWhenUnset: true,
				},
			},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.EventGatewayDataPlaneCertificatesSDK",
			FieldName: "EventGatewayDataPlaneCertificates",
		},
	}

	res, err := g.generateEntityOpsFile("KonnectEventDataPlaneCertificate", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)
	require.NotNil(t, res.GetForUIDInfo)

	assert.Contains(t, res.File.Content, "if !matchStringField(obj.Spec.APISpec.Certificate, entry.Certificate)")
	assert.Contains(t, res.File.Content, "if !matchStringField(obj.Spec.APISpec.Name, entry.Name)")
	assert.Contains(t, res.File.Content, "if !matchOptionalStringField(obj.Spec.APISpec.Description, entry.Description)")
	// Mandatory match fields remain, so no degenerate-match guard is emitted.
	assert.NotContains(t, res.File.Content, "stringValueGeneric(obj.Spec.APISpec.Description)")
	assert.Contains(t, res.File.Content, "switch id := any(entry.GetID()).(type)")
	assert.NotContains(t, res.File.Content, "entry.GetLabels()[KubernetesUIDLabelKey]")
	assert.NotContains(t, res.File.Content, "entry.GetName()")
}

func TestGenerateEntityOpsFile_GetForUIDAllOptionalFlatMatchFieldsEmitGuard(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectEventDataPlaneCertificate": {IsRoot: new(false), ParentEntityType: "KonnectEventGateway"},
		},
	})

	schema := &parser.Schema{
		ListOperationID:        "list-event-gateway-data-plane-certificates",
		ListTags:               []string{"EventGatewayDataPlaneCertificates"},
		ListSuccessResponseRef: "ListEventGatewayDataPlaneCertificatesResponse",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "KonnectEventGateway"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		GetForUID: &config.GetForUIDConfig{
			MatchFields: []config.GetForUIDMatchField{
				{ObjectField: "Spec.APISpec.Name", ResponseField: "Name", SkipWhenUnset: true},
				{ObjectField: "Spec.APISpec.Description", ResponseField: "Description", SkipWhenUnset: true},
			},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.EventGatewayDataPlaneCertificatesSDK",
			FieldName: "EventGatewayDataPlaneCertificates",
		},
	}

	res, err := g.generateEntityOpsFile("KonnectEventDataPlaneCertificate", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)

	_, err = format.Source([]byte(res.File.Content))
	require.NoError(t, err)

	assert.Contains(t, res.File.Content,
		`if stringValueGeneric(obj.Spec.APISpec.Name) == "" && stringValueGeneric(obj.Spec.APISpec.Description) == "" {`)
}

func TestGenerateEntityOpsFile_GetForUIDSkipWhenUnsetRejectsNonStringFields(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectEventDataPlaneCertificate": {IsRoot: new(false), ParentEntityType: "KonnectEventGateway"},
		},
	})

	schema := &parser.Schema{
		ListOperationID:        "list-event-gateway-data-plane-certificates",
		ListTags:               []string{"EventGatewayDataPlaneCertificates"},
		ListSuccessResponseRef: "ListEventGatewayDataPlaneCertificatesResponse",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "KonnectEventGateway"},
		},
		Properties: []*parser.Property{
			{Name: "allowed_ips", Type: "array"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		GetForUID: &config.GetForUIDConfig{
			MatchFields: []config.GetForUIDMatchField{
				{
					ObjectField:   "Spec.APISpec.AllowedIps",
					ResponseField: "AllowedIps",
					SkipWhenUnset: true,
				},
			},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.EventGatewayDataPlaneCertificatesSDK",
			FieldName: "EventGatewayDataPlaneCertificates",
		},
	}

	_, err := g.generateEntityOpsFile("KonnectEventDataPlaneCertificate", schema, opsConfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "skipWhenUnset")
}

// TestGenerateEntityOpsFile_GetForUIDRejectsSecretSourcedMatchFields checks a
// getForUID match field sourced from a Secret is rejected: the generated
// lookup has no client to resolve the Secret, so it could not compare the
// field and would match an entity with any value.
func TestGenerateEntityOpsFile_GetForUIDRejectsSecretSourcedMatchFields(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectEventDataPlaneCertificate": {IsRoot: new(false), ParentEntityType: "KonnectEventGateway"},
		},
	})
	// As recorded while generating the types for a Secret data source on
	// spec.apiSpec.certificate.
	g.entityDirectLeafValueTypes = map[string]map[string]sensitiveLeafType{
		"KonnectEventDataPlaneCertificate": {"certificate": {ValueGoType: "string"}},
	}

	schema := &parser.Schema{
		ListOperationID:        "list-event-gateway-data-plane-certificates",
		ListTags:               []string{"EventGatewayDataPlaneCertificates"},
		ListSuccessResponseRef: "ListEventGatewayDataPlaneCertificatesResponse",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "KonnectEventGateway"},
		},
		Properties: []*parser.Property{
			{Name: "certificate", Type: "string"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		GetForUID: &config.GetForUIDConfig{
			MatchFields: []config.GetForUIDMatchField{
				{ObjectField: "Spec.APISpec.Certificate", ResponseField: "Certificate"},
			},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.EventGatewayDataPlaneCertificatesSDK",
			FieldName: "EventGatewayDataPlaneCertificates",
		},
	}

	_, err := g.generateEntityOpsFile("KonnectEventDataPlaneCertificate", schema, opsConfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sourced from a Secret")
}

func TestGenerateEntityOpsFile_GetForUIDUsesRootUnionCases(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"EventGatewayListenerPolicy": {IsRoot: new(false), ParentEntityType: "EventGatewayListener"},
		},
	})

	schema := &parser.Schema{
		ListOperationID:        "list-event-gateway-listener-policies",
		ListTags:               []string{"EventGatewayListenerPolicies"},
		ListSuccessResponseRef: "ListEventGatewayListenerPoliciesResponse",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "KonnectEventGateway"},
			{ParamName: "eventGatewayListenerId", EntityName: "EventGatewayListener"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		GetForUID: &config.GetForUIDConfig{
			ListItemsSource: config.GetForUIDListItemsSourceSlice,
			RootUnion: &config.GetForUIDRootUnionConfig{
				UnionField: "Spec.APISpec.EventGatewayListenerPolicyConfig",
				Cases: []config.GetForUIDRootUnionCase{
					{
						TypeValue:         "tlsServer",
						VariantField:      "EventGatewayTLSListen",
						ResponseTypeValue: "tls_server",
						MatchFields: []config.GetForUIDMatchField{
							{
								ObjectField:   "Name",
								ResponseField: "GetName()",
							},
						},
					},
					{
						TypeValue:         "forwardToVirtualCluster",
						VariantField:      "ForwardToVirtualClust",
						ResponseTypeValue: "forward_to_virtual_cluster",
						MatchFields: []config.GetForUIDMatchField{
							{
								ObjectField:   "Name",
								ResponseField: "GetName()",
							},
						},
					},
				},
			},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.EventGatewayListenerPoliciesSDK",
			FieldName: "EventGatewayListenerPolicies",
		},
	}

	res, err := g.generateEntityOpsFile("EventGatewayListenerPolicy", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)
	require.NotNil(t, res.GetForUIDInfo)

	content := res.File.Content
	assert.Contains(t, content, "for _, entry := range resp.ListEventGatewayListenerPoliciesResponse {")
	assert.NotContains(t, content, "resp.ListEventGatewayListenerPoliciesResponse.Data")
	assert.Contains(t, content, "unionField := obj.Spec.APISpec.EventGatewayListenerPolicyConfig")
	assert.Contains(t, content, `case "tlsServer":`)
	assert.Contains(t, content, `if entry.GetType() != "tls_server" {`)
	assert.Contains(t, content, "if !matchStringField(selected.Name, entry.GetName()) {")
	assert.Contains(t, content, `case "forwardToVirtualCluster":`)
	assert.Contains(t, content, `if entry.GetType() != "forward_to_virtual_cluster" {`)
}

func TestGenerateEntityOpsFile_GetForUIDPositionalWithParentAndResponseVariant(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalIdentityProviderRequest": {IsRoot: new(false), ParentEntityType: "Portal"},
		},
	})

	schema := &parser.Schema{
		ListOperationID:        "get-portal-identity-providers",
		ListTags:               []string{"Portal Auth Settings"},
		ListSuccessResponseRef: "PortalIdentityProviders",
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		ListCallStylePositional: true,
		GetForUID: &config.GetForUIDConfig{
			ListItemsSource: config.GetForUIDListItemsSourceSlice,
			RootUnion: &config.GetForUIDRootUnionConfig{
				UnionField:               "Spec.APISpec.Config",
				ResponseTypePointer:      true,
				ResponseVariantContainer: "GetConfig()",
				Cases: []config.GetForUIDRootUnionCase{
					{
						TypeValue:            "oidc",
						VariantField:         "OIDC",
						ResponseTypeValue:    "oidc",
						ResponseVariantField: "OIDCIdentityProviderConfigOutput",
						MatchFields: []config.GetForUIDMatchField{
							{ObjectField: "IssuerURL", ResponseField: "GetIssuerURL()"},
							{ObjectField: "ClientID", ResponseField: "GetClientID()"},
						},
					},
					{
						TypeValue:            "portalSAML",
						VariantField:         "PortalSAML",
						ResponseTypeValue:    "saml",
						ResponseVariantField: "PortalSAMLIdentityProviderConfig",
						MatchFields: []config.GetForUIDMatchField{
							{ObjectField: "IdpMetadataURL", ResponseField: "GetIdpMetadataURL()"},
							{ObjectField: "IdpMetadataXML", ResponseField: "GetIdpMetadataXML()", SkipWhenUnset: true},
						},
					},
				},
			},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.PortalAuthSettingsSDK",
			FieldName: "PortalAuthSettings",
		},
	}

	res, err := g.generateEntityOpsFile("PortalIdentityProviderRequest", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)
	require.NotNil(t, res.GetForUIDInfo)

	content := res.File.Content
	_, err = format.Source([]byte(content))
	require.NoError(t, err)

	// Positional list call passes the single parent ID instead of a request
	// struct or bare pagination args.
	assert.Contains(t, content, "sdk.GetPortalIdentityProviders(ctx, parentID, nil)")
	assert.NotContains(t, content, "sdkkonnectops.GetPortalIdentityProvidersRequest")
	// Slice list-items source iterates the response field directly.
	assert.Contains(t, content, "for _, entry := range resp.PortalIdentityProviders {")
	assert.Contains(t, content, `case "oidc":`)
	assert.Contains(t, content, `case "portalSAML":`)
	// Pointer-typed SDK discriminator is nil-checked and dereferenced.
	assert.Contains(t, content, `if responseType := entry.GetType(); responseType == nil || string(*responseType) != "oidc" {`)
	assert.Contains(t, content, `if responseType := entry.GetType(); responseType == nil || string(*responseType) != "saml" {`)
	// Response union variant is navigated nil-safely before matching.
	assert.Contains(t, content, "entryContainer := entry.GetConfig()")
	assert.Contains(t, content, "entryVariant := entryContainer.OIDCIdentityProviderConfigOutput")
	assert.Contains(t, content, "entryVariant := entryContainer.PortalSAMLIdentityProviderConfig")
	assert.Contains(t, content, "if !matchStringField(selected.IssuerURL, entryVariant.GetIssuerURL()) {")
	assert.Contains(t, content, "if !matchStringField(selected.IdpMetadataURL, entryVariant.GetIdpMetadataURL()) {")
	// skipWhenUnset match fields fall back to the tolerant helper so an unset
	// optional spec field does not block the match.
	assert.Contains(t, content, "if !matchOptionalStringField(selected.IdpMetadataXML, entryVariant.GetIdpMetadataXML()) {")
	// The SAML case still has one mandatory match field, so no degenerate-match
	// guard is needed.
	assert.NotContains(t, content, "stringValueGeneric(selected.IdpMetadataURL)")
}

func TestGenerateEntityOpsFile_GetForUIDAllOptionalMatchFieldsEmitGuard(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalIdentityProviderRequest": {IsRoot: new(false), ParentEntityType: "Portal"},
		},
	})

	schema := &parser.Schema{
		ListOperationID:        "get-portal-identity-providers",
		ListTags:               []string{"Portal Auth Settings"},
		ListSuccessResponseRef: "PortalIdentityProviders",
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		ListCallStylePositional: true,
		GetForUID: &config.GetForUIDConfig{
			ListItemsSource: config.GetForUIDListItemsSourceSlice,
			RootUnion: &config.GetForUIDRootUnionConfig{
				UnionField:               "Spec.APISpec.Config",
				ResponseTypePointer:      true,
				ResponseVariantContainer: "GetConfig()",
				Cases: []config.GetForUIDRootUnionCase{
					{
						TypeValue:            "portalSAML",
						VariantField:         "PortalSAML",
						ResponseTypeValue:    "saml",
						ResponseVariantField: "PortalSAMLIdentityProviderConfig",
						MatchFields: []config.GetForUIDMatchField{
							{ObjectField: "IdpMetadataURL", ResponseField: "GetIdpMetadataURL()", SkipWhenUnset: true},
							{ObjectField: "IdpMetadataXML", ResponseField: "GetIdpMetadataXML()", SkipWhenUnset: true},
						},
					},
				},
			},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.PortalAuthSettingsSDK",
			FieldName: "PortalAuthSettings",
		},
	}

	res, err := g.generateEntityOpsFile("PortalIdentityProviderRequest", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)

	content := res.File.Content
	_, err = format.Source([]byte(content))
	require.NoError(t, err)

	// With every match field optional, an object that sets none of them must
	// report not-found instead of adopting an arbitrary list entry.
	assert.Contains(t, content,
		`if stringValueGeneric(selected.IdpMetadataURL) == "" && stringValueGeneric(selected.IdpMetadataXML) == "" {`)
}

func TestGenerateEntityOpsFile_ManualGetForUIDStillEmitsDispatcherInfo(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectEventDataPlaneCertificate": {IsRoot: new(false), ParentEntityType: "KonnectEventGateway"},
		},
		ManualGetForUIDEntities: map[string]bool{
			"KonnectEventDataPlaneCertificate": true,
		},
	})

	schema := &parser.Schema{
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "KonnectEventGateway"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		SkipGetForUID: true,
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.EventGatewayDataPlaneCertificatesSDK",
			FieldName: "EventGatewayDataPlaneCertificates",
		},
	}

	res, err := g.generateEntityOpsFile("KonnectEventDataPlaneCertificate", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.GetForUIDInfo)
	assert.Equal(t, "GetEventGatewayDataPlaneCertificatesSDK", res.GetForUIDInfo.SDKGetter)
}

// TestGenerateEntityOpsFile_GetForUIDWithNoMatchStrategy verifies that
// sdkkonnectops is NOT imported when the getForUID function falls into the
// fallback else-branch (no labels, no name, no match fields, no UID tag
// filter). The else-branch emits no SDK list call and therefore does not
// reference the operations package.
func TestGenerateEntityOpsFile_GetForUIDWithNoMatchStrategy(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalEmailConfig": {IsRoot: new(false)},
		},
	})

	// Schema has a list operation but no labels/name/matchFields on the response,
	// so the generator falls into the else-branch of opsGetForUIDFuncTemplate.
	// No update or delete ops are configured so the only source of an sdkkonnectops
	// import would be the getForUID list call — which is absent in the else-branch.
	schema := &parser.Schema{
		OperationID:        "create-portal-email-config",
		Tags:               []string{"Portal Email Config"},
		SuccessResponseRef: "PortalEmailConfig",
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		ListOperationID: "list-portal-email-configs",
		ListTags:        []string{"Portal Email Config"},
		// No Properties with labels or name → HasLabels=false, HasName=false.
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortalEmailConfig"},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.PortalEmailsSDK",
			FieldName: "PortalEmails",
		},
	}

	res, err := g.generateEntityOpsFile("PortalEmailConfig", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)
	require.NotNil(t, res.GetForUIDInfo)

	// The else-branch emits a TODO comment and early return — no SDK list call.
	assert.Contains(t, res.File.Content, "EntityWithMatchingUIDNotFoundError{Entity: obj}")
	assert.NotContains(t, res.File.Content, "sdk.ListPortalEmailConfigs")

	// sdkkonnectops must NOT be imported: getForUID's else-branch emits no SDK
	// list call and therefore never references the operations package.
	assert.NotContains(t, res.File.Content, `sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"`)
}

func TestGenerateEntityOpsFile_GetForUIDSingletonNoIDWithoutMatchStrategy(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalCustomization": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal-customization",
		Tags:               []string{"Portal Customization"},
		SuccessResponseRef: "PortalCustomization",
		RespHasID:          false,
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		UpdateOperationID:      "replace-portal-customization",
		UpdateTags:             []string{"Portal Customization"},
		UpdatePathParams:       []string{"portalId"},
		ListOperationID:        "get-portal-customization",
		ListTags:               []string{"Portal Customization"},
		ListSuccessResponseRef: "PortalCustomization",
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.PortalCustomization"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.PortalCustomization"},
			"delete": {AsPUT: true},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.PortalCustomizationSDK",
			FieldName: "PortalCustomization",
		},
	}

	res, err := g.generateEntityOpsFile("PortalCustomization", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)
	require.NotNil(t, res.TestFile)
	require.NotNil(t, res.GetForUIDInfo)

	assert.Contains(t, res.File.Content, "singleton sub-resource without a persistent Konnect")
	assert.Contains(t, res.File.Content, `return "", EntityWithMatchingUIDNotFoundError{Entity: obj}`)
	assert.NotContains(t, res.File.Content, "sdk.GetPortalCustomization(ctx, parentID)")
	assert.Contains(t, res.TestFile.Content, "expectedRequest := &sdkkonnectcomp.PortalCustomization{}")
	assert.Contains(t, res.TestFile.Content, "DeletePortalCustomization")
}

// TestGenerateEntityOpsFile_ParentScopedSingleton verifies correct code
// generation for resources like PortalEmailConfig whose PATCH and DELETE paths
// contain only the parent ID (no entity-specific ID). The generated update call
// must use the parent ID, and the generated delete call must omit the entity ID.
func TestGenerateEntityOpsFile_ParentScopedSingleton(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalEmailConfig": {IsRoot: new(false)},
		},
	})

	// PATCH /portals/{portalId}/email-config — only parent ID, no entity ID.
	// DELETE /portals/{portalId}/email-config — only parent ID, no entity ID.
	schema := &parser.Schema{
		OperationID:        "create-portal-email-config",
		Tags:               []string{"Portal Email Config"},
		SuccessResponseRef: "PortalEmailConfig",
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		UpdateOperationID: "update-portal-email-config",
		UpdateTags:        []string{"Portal Email Config"},
		UpdatePathParams:  []string{"portalId"}, // singleton: only parent ID
		DeleteOperationID: "delete-portal-email-config",
		DeleteTags:        []string{"Portal Email Config"},
		DeletePathParams:  []string{"portalId"}, // singleton: only parent ID
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.PostPortalEmailConfig"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.PatchPortalEmailConfig"},
			"delete": {},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.PortalEmailsSDK",
			FieldName: "PortalEmails",
		},
	}

	res, err := g.generateEntityOpsFile("PortalEmailConfig", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)

	content := res.File.Content

	// Update: parent ID passed, no entity ID local variable or argument.
	assert.Contains(t, content, "sdk.UpdatePortalEmailConfig(ctx, parentID,")
	assert.NotContains(t, content, "sdk.UpdatePortalEmailConfig(ctx, id,")

	// Delete: parent ID only, no entity ID.
	assert.Contains(t, content, "sdk.DeletePortalEmailConfig(ctx, parentID)")
	assert.NotContains(t, content, "sdk.DeletePortalEmailConfig(ctx, parentID, id)")

	// No entity ID variable in the generated delete or update functions.
	// (id would be declared but unused, causing a compile error.)
	assert.NotContains(t, content, "id := obj.GetKonnectStatus().GetKonnectID()")
}

func TestGenerateEntityOpsFile_ParentScopedSingletonWithIDGetForUID(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalEmailConfig": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal-email-config",
		Tags:               []string{"Portal Email Config"},
		SuccessResponseRef: "PortalEmailConfig",
		RespHasID:          true,
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		UpdateOperationID:      "update-portal-email-config",
		UpdateTags:             []string{"Portal Email Config"},
		UpdatePathParams:       []string{"portalId"},
		DeleteOperationID:      "delete-portal-email-config",
		DeleteTags:             []string{"Portal Email Config"},
		DeletePathParams:       []string{"portalId"},
		ListOperationID:        "get-email-config",
		ListTags:               []string{"Portal Email Config"},
		ListSuccessResponseRef: "PortalEmailConfig",
	}
	opsConfig := &config.EntityOpsConfig{
		GetForUID: &config.GetForUIDConfig{
			MatchFields: []config.GetForUIDMatchField{
				{
					ObjectField:   "Spec.APISpec.DomainName",
					ResponseField: "GetDomainName()",
				},
				{
					ObjectField:   "Spec.APISpec.FromEmail",
					ResponseField: "GetFromEmail()",
				},
			},
		},
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.PostPortalEmailConfig"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.PatchPortalEmailConfig"},
			"delete": {},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.PortalEmailsSDK",
			FieldName: "PortalEmails",
		},
	}

	res, err := g.generateEntityOpsFile("PortalEmailConfig", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)

	content := res.File.Content
	assert.Contains(t, content, "sdk.GetEmailConfig(ctx, parentID)")
	assert.Contains(t, content, "entry := resp.PortalEmailConfig")
	assert.Contains(t, content, "switch id := any(entry.GetID()).(type)")
	assert.NotContains(t, content, "resp.PortalEmailConfig.Data")
}

// TestGenerateEntityOpsFile_SingletonNoID verifies correct code generation for
// singleton sub-resources whose Konnect response has no "id" field (e.g.
// PortalCustomDomain). Create must not call SetKonnectID. getForUID must call
// the singular GET and match via configured matchFields.
func TestGenerateEntityOpsFile_SingletonNoID(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalCustomDomain": {IsRoot: new(false)},
		},
	})

	// DELETE /portals/{portalId}/custom-domain and PATCH /portals/{portalId}/custom-domain
	// both have only the parent ID — no per-resource ID segment.
	// RespHasID=false because the response component has no "id" field.
	schema := &parser.Schema{
		OperationID:        "create-portal-custom-domain",
		Tags:               []string{"Portal Custom Domains"},
		SuccessResponseRef: "PortalCustomDomain",
		RespHasID:          false,
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		UpdateOperationID:      "update-portal-custom-domain",
		UpdateTags:             []string{"Portal Custom Domains"},
		UpdatePathParams:       []string{"portalId"},
		DeleteOperationID:      "delete-portal-custom-domain",
		DeleteTags:             []string{"Portal Custom Domains"},
		DeletePathParams:       []string{"portalId"},
		ListOperationID:        "get-portal-custom-domain",
		ListTags:               []string{"Portal Custom Domains"},
		ListSuccessResponseRef: "PortalCustomDomain",
	}
	opsConfig := &config.EntityOpsConfig{
		GetForUID: &config.GetForUIDConfig{
			MatchFields: []config.GetForUIDMatchField{
				{
					ObjectField:   "Spec.APISpec.Hostname",
					ResponseField: "Hostname",
				},
			},
		},
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortalCustomDomainRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdatePortalCustomDomainRequest"},
			"delete": {},
		},
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.PortalCustomDomainsSDK",
			FieldName: "PortalCustomDomains",
		},
	}

	res, err := g.generateEntityOpsFile("PortalCustomDomain", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, res.File)

	content := res.File.Content

	// Create: nil-response guard present but no SetKonnectID.
	assert.Contains(t, content, "resp.PortalCustomDomain == nil")
	assert.NotContains(t, content, "SetKonnectID")

	// getForUID: calls singular GET not a list, matches hostname, returns hostname.
	assert.Contains(t, content, "sdk.GetPortalCustomDomain(ctx, parentID)")
	assert.Contains(t, content, "matchStringField(obj.Spec.APISpec.Hostname, entry.Hostname)")
	assert.Contains(t, content, "return entry.Hostname, nil")

	// No list-style collection iteration.
	assert.NotContains(t, content, "for _, entry := range")
	assert.NotContains(t, content, "entry.GetID()")

	// No sdkkonnectops import (singleton GET uses positional args, not a request struct).
	assert.NotContains(t, content, `sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"`)

	// No unreachable fallback after early return.
	assert.NotContains(t, content, "return entry.Hostname, nil\n\n\treturn \"\", EntityWithMatchingUIDNotFoundError")
}

func TestGenerateOpsUpdate_RootEntity(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Portal": {IsRoot: new(true)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal",
		Tags:               []string{"Portals"},
		SuccessResponseRef: "PortalResponse",
		// PATCH /v3/portals/{portalId} — 1 path param → positional call.
		UpdateOperationID: "update-portal",
		UpdateTags:        []string{"Portals"},
		UpdatePathParams:  []string{"portalId"},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortal"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdatePortal"},
		},
	}

	file, info, err := g.generateOpsUpdate("Portal", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.Equal(t, "zz_generated_ops_portal.go", file.Name)
	assert.Equal(t, "GetPortalsSDK", info.SDKGetter)

	// Contains both create and update functions.
	assert.Contains(t, file.Content, "func createPortal(")
	assert.Contains(t, file.Content, "func updatePortal(")

	// Root: no parent guard.
	assert.NotContains(t, file.Content, "CantPerformOperationWithoutParentIDError")

	// Positional call: sdk.UpdatePortal(ctx, id, *req).
	assert.Contains(t, file.Content, "sdk.UpdatePortal(ctx, id, *req)")

	// Uses GetKonnectID for the entity ID.
	assert.Contains(t, file.Content, "obj.GetKonnectStatus().GetKonnectID()")

	// UpdateOp constant in error wrapping.
	assert.Contains(t, file.Content, "wrapErrIfKonnectOpFailed(err, UpdateOp, obj)")
}

func TestGenerateOpsUpdate_NonRootEntity(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"IdentityProviderRequest": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal-identity-provider",
		Tags:               []string{"Portal Auth Settings"},
		SuccessResponseRef: "IdentityProvider",
		RespIDIsPointer:    true,
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		// PATCH /v3/portals/{portalId}/identity-providers/{id} — 2 params → wrapped struct.
		UpdateOperationID: "update-portal-identity-provider",
		UpdateTags:        []string{"Portal Auth Settings"},
		UpdatePathParams:  []string{"portalId", "id"},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateIdentityProvider"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateIdentityProvider"},
		},
	}

	file, info, err := g.generateOpsUpdate("IdentityProviderRequest", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.Equal(t, "GetPortalAuthSettingsSDK", info.SDKGetter)

	// Non-root: parent guard with UpdateOp.
	assert.Contains(t, file.Content, "parentID := obj.GetPortalID()")
	assert.Contains(t, file.Content, `CantPerformOperationWithoutParentIDError{Entity: obj, Parent: "Portal", Op: UpdateOp}`)

	// Wrapped-struct call.
	assert.Contains(t, file.Content, "sdkkonnectops.UpdatePortalIdentityProviderRequest{")
	assert.Contains(t, file.Content, "PortalID: parentID,")
	assert.Contains(t, file.Content, "ID: id,")
	assert.Contains(t, file.Content, "UpdateIdentityProvider: *req,")

	// sdkkonnectops import present.
	assert.Contains(t, file.Content, `sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"`)
}

func TestGenerateOpsUpdate_NonRootEntityWithParentTypeOverride(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectEventDataPlaneCertificate": {
				IsRoot:           new(false),
				ParentEntityType: "KonnectEventGateway",
			},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-event-gateway-data-plane-certificate",
		Tags:               []string{"Event Gateway Data Plane Certificates"},
		SuccessResponseRef: "EventGatewayDataPlaneCertificate",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "Gateway"},
		},
		// PATCH /v1/event-gateways/{gatewayId}/data-plane-certificates/{certificateId}.
		UpdateOperationID:    "update-event-gateway-data-plane-certificate",
		UpdateTags:           []string{"Event Gateway Data Plane Certificates"},
		UpdatePathParams:     []string{"gatewayId", "certificateId"},
		UpdateReqBodyPointer: true,
	}
	opsConfig := &config.EntityOpsConfig{
		RequireClient: true,
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateEventGatewayDataPlaneCertificateRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateEventGatewayDataPlaneCertificateRequest"},
		},
	}

	file, _, err := g.generateOpsUpdate("KonnectEventDataPlaneCertificate", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)

	// parentIDGetter uses dep.EntityName ("Gateway"), not ParentEntityType override.
	assert.Contains(t, file.Content, "parentID := obj.GetGatewayID()")

	// Error label uses ParentEntityType override.
	assert.Contains(t, file.Content, `Parent: "KonnectEventGateway"`)

	// Struct fields derived from path params: gatewayId → GatewayID, certificateId → CertificateID.
	assert.Contains(t, file.Content, "GatewayID: parentID,")
	assert.Contains(t, file.Content, "CertificateID: id,")
	assert.Contains(t, file.Content, "cl client.Client")
	assert.Contains(t, file.Content, "obj.ToUpdateEventGatewayDataPlaneCertificateRequest(ctx, cl)")
	assert.Contains(t, file.Content, "UpdateEventGatewayDataPlaneCertificateRequest: req,")
}

func TestGenerateSDKOps_ClientRequestMethodsResolveSecretRef(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		DataSources: map[string][]config.DataSourceConfig{
			"KonnectEventDataPlaneCertificate": {
				{Path: "spec.apiSpec.certificate", Type: "Secret"},
				{Path: "spec.apiSpec.key", Type: "Secret"},
			},
		},
	})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{Name: "certificate", Type: "string"},
			{Name: "key", Type: "string"},
			{Name: "description", Type: "string"},
			{Name: "name", Type: "string"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		RequireClient: true,
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateEventGatewayDataPlaneCertificateRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateEventGatewayDataPlaneCertificateRequest"},
		},
	}

	content, err := g.generateSDKOps("KonnectEventDataPlaneCertificate", schema, opsConfig)
	require.NoError(t, err)
	assert.Contains(t, content, `"context"`)
	assert.NotContains(t, content, `"encoding/base64"`)
	assert.Contains(t, content, `corev1 "k8s.io/api/core/v1"`)
	assert.Contains(t, content, `"sigs.k8s.io/controller-runtime/pkg/client"`)
	assert.NotContains(t, content, "SDKOpsBase64Field")
	assert.Contains(t, content, "func (obj *KonnectEventDataPlaneCertificate) sdkOpsAPISpec(ctx context.Context, cl client.Client)")
	assert.Contains(t, content, "src := apiSpec.Certificate")
	assert.Contains(t, content, "src := apiSpec.Key")
	assert.Contains(t, content, "if src.Type == SensitiveDataSourceTypeSecretRef {")
	assert.Contains(t, content, `secretBytes, ok := secret.Data[src.SecretRef.Key]`)
	assert.Contains(t, content, "apiSpec.Certificate.Value = &resolved")
	assert.Contains(t, content, "apiSpec.Key.Value = &resolved")
	assert.Contains(t, content, "payload = flattenSensitiveData(payload)")
	assert.NotContains(t, content, "encodeKonnectEventDataPlaneCertificateSDKOpsBase64Fields")
	assert.NotContains(t, content, "failed to base64 encode KonnectEventDataPlaneCertificateAPISpec SDK payload")
	assert.Contains(t, content, "func (obj *KonnectEventDataPlaneCertificate) ToCreateEventGatewayDataPlaneCertificateRequest(ctx context.Context, cl client.Client)")
	assert.Contains(t, content, "return spec.ToCreateEventGatewayDataPlaneCertificateRequest()")
	assert.Contains(t, content, "func (obj *KonnectEventDataPlaneCertificate) ToUpdateEventGatewayDataPlaneCertificateRequest(ctx context.Context, cl client.Client)")
	assert.Contains(t, content, "return spec.ToUpdateEventGatewayDataPlaneCertificateRequest()")
}

func TestGenerateSDKOps_ClientRequestMethodsResolveReferences(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		References: map[string][]config.ReferenceConfig{
			"AIGatewayAgent": {
				{Path: "spec.apiSpec.policies", Kinds: []string{"AIGatewayPolicy"}, ResolvesTo: "id"},
			},
		},
	})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{Name: "policies", Type: "array"},
			{Name: "name", Type: "string"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayAgentRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayAgentRequest"},
		},
	}

	content, err := g.generateSDKOps("AIGatewayAgent", schema, opsConfig)
	require.NoError(t, err)

	// References imply the entity needs a client even without secret refs.
	require.Contains(t, content, `"context"`)
	require.Contains(t, content, `apierrors "k8s.io/apimachinery/pkg/api/errors"`)
	require.Contains(t, content, `"sigs.k8s.io/controller-runtime/pkg/client"`)
	// No secret-ref plumbing when only references are configured.
	require.NotContains(t, content, "corev1")
	require.NotContains(t, content, "func (obj *AIGatewayAgent) sdkOpsAPISpec")

	// Resolver function.
	require.Contains(t, content, "func resolveAIGatewayAgentPolicies(ctx context.Context, cl client.Client, obj *AIGatewayAgent) ([]string, error)")
	require.Contains(t, content, "resolved := make([]string, 0, len(obj.Spec.APISpec.Policies))")
	require.Contains(t, content, "var errs []error")
	require.Contains(t, content, "for _, ref := range obj.Spec.APISpec.Policies {")
	require.Contains(t, content, `if ns != obj.GetNamespace() {`)
	require.Contains(t, content, `errs = append(errs, ReferenceCrossNamespaceError{Kind: kind, Namespace: ns, Name: ref.Name, ReferrerNamespace: obj.GetNamespace()})`)
	require.Contains(t, content, `continue`)
	// Top-level references resolve via direct field access, not a generated
	// accessor; nested reference accessors are only needed for deeper paths.
	require.NotContains(t, content, "func RefsAt")
	require.Contains(t, content, "var referenced AIGatewayPolicy")
	require.Contains(t, content, `if apierrors.IsNotFound(err) {`)
	require.Contains(t, content, `errs = append(errs, ReferenceNotFoundError{Kind: "AIGatewayPolicy", Namespace: ns, Name: ref.Name, Err: err})`)
	require.Contains(t, content, `errs = append(errs, fmt.Errorf("failed to get referenced AIGatewayPolicy %s/%s: %w", ns, ref.Name, err))`)
	// AIGatewayPolicy has no reconciler config here, so it can't opt out of the
	// Konnect reconciler: no check for it (see
	// TestGenerateSDKOps_ReferenceToKindNotManagedByKonnect).
	require.NotContains(t, content, "SkipKonnectReconciliation")
	require.NotContains(t, content, "ReferenceNotKonnectManagedError{")
	require.Contains(t, content, `errs = append(errs, ReferenceDifferentGatewayError{Kind: "AIGatewayPolicy", Namespace: ns, Name: ref.Name, ReferrerGatewayID: obj.GetGatewayID(), ReferencedGatewayID: referenced.GetGatewayID()})`)
	require.Contains(t, content, `errs = append(errs, ReferenceNotProgrammedError{Kind: "AIGatewayPolicy", Namespace: ns, Name: ref.Name})`)
	require.Contains(t, content, "if err := errors.Join(errs...); err != nil {")

	// Client-needing builders with payload injection.
	require.Contains(t, content, "func (obj *AIGatewayAgent) ToCreateAIGatewayAgentRequest(ctx context.Context, cl client.Client)")
	require.Contains(t, content, "func (obj *AIGatewayAgent) ToUpdateAIGatewayAgentRequest(ctx context.Context, cl client.Client)")
	require.NotContains(t, content, "func (s *AIGatewayAgentAPISpec) ToCreateAIGatewayAgentRequest()")
	require.NotContains(t, content, "func (s *AIGatewayAgentAPISpec) ToUpdateAIGatewayAgentRequest()")
	require.Contains(t, content, "resolvedPolicies, err := resolveAIGatewayAgentPolicies(ctx, cl, obj)")
	require.Contains(t, content, "// Always include the resolved list, including an explicit empty list.")
	require.Contains(t, content, `payload["policies"] = resolvedPolicies`)
}

func TestGenerateSDKOps_EmitsResolveKonnectReferences(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		References: map[string][]config.ReferenceConfig{
			"AIGatewayAgent": {
				{Path: "spec.apiSpec.policies", Kinds: []string{"AIGatewayPolicy"}, ResolvesTo: "id"},
			},
		},
	})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{Name: "policies", Type: "array"},
			{Name: "name", Type: "string"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayAgentRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayAgentRequest"},
		},
	}

	content, err := g.generateSDKOps("AIGatewayAgent", schema, opsConfig)
	require.NoError(t, err)

	require.Contains(t, content, `"errors"`)
	require.Contains(t, content, "func (obj *AIGatewayAgent) ResolveKonnectReferences(ctx context.Context, cl client.Client) error {")
	require.Contains(t, content, "if _, err := resolveAIGatewayAgentPolicies(ctx, cl, obj); err != nil {")
	require.Contains(t, content, "return errors.Join(errs...)")
}

func TestGenerateSDKOps_CustomReferenceResolver(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(fmt.Sprintf("mixed=%t", mixed), func(t *testing.T) {
			refs := []config.ReferenceConfig{{
				Path: "spec.apiSpec.policies", Kinds: []string{"AIGatewayPolicy"},
				ResolvesTo: "id", ResolverMethod: "ResolveValidatedPolicyIDs",
			}}
			if mixed {
				refs = append(refs, config.ReferenceConfig{
					Path: "spec.apiSpec.consumerGroups", Kinds: []string{"AIGatewayConsumerGroup"}, ResolvesTo: "id",
				})
			}
			g := NewGenerator(Config{
				APIVersion: "v1alpha1",
				References: map[string][]config.ReferenceConfig{"AIGatewayAgent": refs},
			})
			schema := &parser.Schema{Properties: []*parser.Property{
				{Name: "policies", Type: "array"}, {Name: "consumerGroups", Type: "array"},
			}}
			content, err := g.generateSDKOps("AIGatewayAgent", schema, &config.EntityOpsConfig{
				Ops: map[string]*config.OpConfig{
					"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayAgentRequest"},
					"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayAgentRequest"},
				},
			})
			require.NoError(t, err)
			_, err = format.Source([]byte(content))
			require.NoError(t, err)
			require.Contains(t, content, "return obj.ResolveValidatedPolicyIDs(ctx, cl)")
			require.NotContains(t, content, "var referenced AIGatewayPolicy")
			require.NotContains(t, content, "for _, ref := range obj.Spec.APISpec.Policies")
			require.Equal(t, 3, strings.Count(content, "resolveAIGatewayAgentPolicies(ctx, cl, obj)"),
				"both converters and ResolveKonnectReferences must use the same helper")
			require.Contains(t, content, "// Always include the resolved list, including an explicit empty list.")
			if mixed {
				require.Contains(t, content, `apierrors "k8s.io/apimachinery/pkg/api/errors"`)
				require.Contains(t, content, "var referenced AIGatewayConsumerGroup")
			} else {
				require.NotContains(t, content, `"k8s.io/apimachinery/pkg/api/errors"`)
				require.NotContains(t, content, "cl.Get(")
			}
		})
	}
}

func TestGenerateSDKOps_CrossNamespaceSiblingReferences(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		References: map[string][]config.ReferenceConfig{
			"AIGatewayAgent": {
				{Path: "spec.apiSpec.policies", Kinds: []string{"AIGatewayPolicy"}, ResolvesTo: "id", SupportCrossNamespaceReference: true},
				{Path: "spec.apiSpec.consumerGroups", Kinds: []string{"AIGatewayConsumerGroup"}, ResolvesTo: "id"},
			},
		},
	})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{Name: "policies", Type: "array"},
			{Name: "consumerGroups", Type: "array"},
			{Name: "name", Type: "string"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayAgentRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayAgentRequest"},
		},
	}

	content, err := g.generateSDKOps("AIGatewayAgent", schema, opsConfig)
	require.NoError(t, err)

	// The opted-in field's resolver no longer rejects cross-namespace refs.
	idxPolicies := strings.Index(content, "func resolveAIGatewayAgentPolicies(ctx context.Context, cl client.Client, obj *AIGatewayAgent) ([]string, error) {")
	idxConsumerGroups := strings.Index(content, "func resolveAIGatewayAgentConsumerGroups(ctx context.Context, cl client.Client, obj *AIGatewayAgent) ([]string, error) {")
	idxResolveKonnectReferences := strings.Index(content, "func (obj *AIGatewayAgent) ResolveKonnectReferences(")
	idxCrossNamespaceSiblingReferences := strings.Index(content, "func (obj *AIGatewayAgent) CrossNamespaceSiblingReferences() []CrossNamespaceReferenceCheck {")
	require.GreaterOrEqual(t, idxPolicies, 0)
	require.GreaterOrEqual(t, idxConsumerGroups, 0)
	require.GreaterOrEqual(t, idxResolveKonnectReferences, 0)
	require.GreaterOrEqual(t, idxCrossNamespaceSiblingReferences, 0)

	policiesResolver := content[idxPolicies:idxConsumerGroups]
	require.NotContains(t, policiesResolver, "ReferenceCrossNamespaceError{")

	// The non-opted-in field's resolver still rejects cross-namespace refs.
	consumerGroupsResolver := content[idxConsumerGroups:idxResolveKonnectReferences]
	require.Contains(t, consumerGroupsResolver, "ReferenceCrossNamespaceError{Kind: kind, Namespace: ns, Name: ref.Name, ReferrerNamespace: obj.GetNamespace()}")

	// CrossNamespaceSiblingReferences only collects checks for the opted-in field.
	crossNamespaceMethod := content[idxCrossNamespaceSiblingReferences:]
	require.Contains(t, crossNamespaceMethod, "for _, ref := range obj.Spec.APISpec.Policies {")
	require.NotContains(t, crossNamespaceMethod, "obj.Spec.APISpec.ConsumerGroups")
	require.Contains(t, crossNamespaceMethod, `FromGVK:       metav1.GroupVersionKind{Group: GroupVersion.Group, Version: GroupVersion.Version, Kind: "AIGatewayAgent"},`)
	require.Contains(t, crossNamespaceMethod, "ToGVK:         metav1.GroupVersionKind{Group: GroupVersion.Group, Version: GroupVersion.Version, Kind: kind},")

	// metav1 import is pulled in because at least one reference needs it.
	require.Contains(t, content, `metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"`)
}

func TestGenerateSDKOps_NoCrossNamespaceReferences_OmitsMetav1Import(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		References: map[string][]config.ReferenceConfig{
			"AIGatewayAgent": {
				{Path: "spec.apiSpec.policies", Kinds: []string{"AIGatewayPolicy"}, ResolvesTo: "id"},
			},
		},
	})
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{Name: "policies", Type: "array"},
			{Name: "name", Type: "string"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayAgentRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateAIGatewayAgentRequest"},
		},
	}

	content, err := g.generateSDKOps("AIGatewayAgent", schema, opsConfig)
	require.NoError(t, err)

	require.NotContains(t, content, "k8s.io/apimachinery/pkg/apis/meta/v1")
	require.Contains(t, content, "func (obj *AIGatewayAgent) CrossNamespaceSiblingReferences() []CrossNamespaceReferenceCheck {\n\tvar checks []CrossNamespaceReferenceCheck\n\treturn checks\n}")
}

func TestGenerateOpsUpdate_PointerBody(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Foo": {IsRoot: new(true)},
		},
	})

	schema := &parser.Schema{
		OperationID:          "create-foo",
		Tags:                 []string{"Foos"},
		SuccessResponseRef:   "Foo",
		UpdateOperationID:    "update-foo",
		UpdateTags:           []string{"Foos"},
		UpdatePathParams:     []string{"fooId"},
		UpdateReqBodyPointer: true,
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateFoo"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateFoo"},
		},
	}

	file, _, err := g.generateOpsUpdate("Foo", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)

	// Pointer body: pass req (pointer) not *req.
	assert.Contains(t, file.Content, "sdk.UpdateFoo(ctx, id, req)")
	assert.NotContains(t, file.Content, "sdk.UpdateFoo(ctx, id, *req)")
}

func TestGenerateOpsUpdate_NoUpdateOp_Skipped(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Portal": {IsRoot: new(true)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal",
		Tags:               []string{"Portals"},
		SuccessResponseRef: "PortalResponse",
		// No UpdateOperationID — no PATCH found.
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortal"},
			// No "update" key.
		},
	}

	file, info, err := g.generateOpsUpdate("Portal", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)          // Update info present -> emits nil case in dispatcher
	require.True(t, info.SkipUpdate) // No update stanza -> no-op dispatcher case.

	// File contains create but no update function.
	assert.Contains(t, file.Content, "func createPortal(")
	assert.NotContains(t, file.Content, "func updatePortal(")
}

func TestGenerateOpsUpdateDispatcher(t *testing.T) {
	infos := []*OpsUpdateFileInfo{
		{
			Entity:         "Portal",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			SDKGetter:      "GetPortalsSDK",
		},
		{
			Entity:         "IdentityProviderRequest",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			SDKGetter:      "GetPortalAuthSettingsSDK",
		},
		{
			Entity:         "KonnectEventDataPlaneCertificate",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			SDKGetter:      "GetEventGatewayDataPlaneCertificatesSDK",
			NeedsClient:    true,
		},
	}

	file, err := GenerateOpsUpdateDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Equal(t, "zz_generated_ops_update.go", file.Name)
	assert.Contains(t, file.Content, "func UpdateGeneratedOps[")
	assert.Contains(t, file.Content, `"sigs.k8s.io/controller-runtime/pkg/client"`)
	assert.Contains(t, file.Content, "cl client.Client")

	// Alphabetical ordering of case labels.
	idxIdentity := strings.Index(file.Content, "case *konnectv1alpha1.PortalIdentityProviderRequest:")
	idxKonnectEvent := strings.Index(file.Content, "case *configurationv1alpha1.EventGatewayDataPlaneCertificate:")
	idxPortal := strings.Index(file.Content, "case *konnectv1alpha1.Portal:")
	assert.Less(t, idxIdentity, idxPortal, "cases should be alphabetically sorted")
	assert.Less(t, idxKonnectEvent, idxPortal, "cases should be alphabetically sorted")

	// Dispatcher calls updateX not createX.
	assert.Contains(t, file.Content, "return updatePortal(ctx, sdk.GetPortalsSDK(), ent)")
	assert.Contains(t, file.Content, "return updateIdentityProviderRequest(ctx, sdk.GetPortalAuthSettingsSDK(), ent)")
	assert.Contains(t, file.Content, "return updateKonnectEventDataPlaneCertificate(ctx, cl, sdk.GetEventGatewayDataPlaneCertificatesSDK(), ent)")
	assert.NotContains(t, file.Content, "createPortal")
}

func TestGenerateOpsDelete_RootEntity(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Portal": {IsRoot: new(true)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal",
		Tags:               []string{"Portals"},
		SuccessResponseRef: "PortalResponse",
		UpdateOperationID:  "update-portal",
		UpdateTags:         []string{"Portals"},
		UpdatePathParams:   []string{"portalId"},
		// DELETE /v3/portals/{portalId} — 1 path param, 1 query param (force).
		DeleteOperationID:     "delete-portal",
		DeleteTags:            []string{"Portals"},
		DeletePathParams:      []string{"portalId"},
		DeleteQueryParamCount: 1,
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortal"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdatePortal"},
			"delete": {},
		},
	}

	file, info, err := g.generateOpsDelete("Portal", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.Equal(t, "zz_generated_ops_portal.go", file.Name)
	assert.Equal(t, "GetPortalsSDK", info.SDKGetter)

	// File contains create, update, and delete functions.
	assert.Contains(t, file.Content, "func createPortal(")
	assert.Contains(t, file.Content, "func updatePortal(")
	assert.Contains(t, file.Content, "func deletePortal(")

	// Root: no parent guard.
	assert.NotContains(t, file.Content, "CantPerformOperationWithoutParentIDError")

	// Positional call with nil for the force query param.
	assert.Contains(t, file.Content, "sdk.DeletePortal(ctx, id, nil)")

	// Uses GetKonnectID for the entity ID.
	assert.Contains(t, file.Content, "obj.GetKonnectStatus().GetKonnectID()")

	// DeleteOp constant in error wrapping.
	assert.Contains(t, file.Content, "wrapErrIfKonnectOpFailed(err, DeleteOp, obj)")
}

func TestGenerateOpsDelete_NonRootEntity(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"IdentityProviderRequest": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal-identity-provider",
		Tags:               []string{"Portal Auth Settings"},
		SuccessResponseRef: "IdentityProvider",
		RespIDIsPointer:    true,
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		UpdateOperationID: "update-portal-identity-provider",
		UpdateTags:        []string{"Portal Auth Settings"},
		UpdatePathParams:  []string{"portalId", "id"},
		// DELETE /v3/portals/{portalId}/identity-providers/{id} — 2 path params, 0 query params.
		DeleteOperationID: "delete-portal-identity-provider",
		DeleteTags:        []string{"Portal Auth Settings"},
		DeletePathParams:  []string{"portalId", "id"},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateIdentityProvider"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateIdentityProvider"},
			"delete": {},
		},
	}

	file, info, err := g.generateOpsDelete("IdentityProviderRequest", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.Equal(t, "GetPortalAuthSettingsSDK", info.SDKGetter)

	// Non-root: parent guard with DeleteOp.
	assert.Contains(t, file.Content, "parentID := obj.GetPortalID()")
	assert.Contains(t, file.Content, `CantPerformOperationWithoutParentIDError{Entity: obj, Parent: "Portal", Op: DeleteOp}`)

	// Positional call: sdk.DeletePortalIdentityProvider(ctx, parentID, id).
	assert.Contains(t, file.Content, "sdk.DeletePortalIdentityProvider(ctx, parentID, id)")

	// Delete does not reference sdkkonnectops directly (no wrapped struct for delete).
	assert.NotContains(t, file.Content, "sdkkonnectops.Delete")
}

func TestGenerateOpsDelete_PositionalArgsFollowOASDeclarationOrder(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalTeam": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal-team",
		Tags:               []string{"Portal Teams"},
		SuccessResponseRef: "PortalTeamResponse",
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		// DELETE /v3/portals/{portalId}/teams/{teamId} declares teamId before
		// portalId, so the SDK signature is DeletePortalTeam(ctx, teamID, portalID).
		DeleteOperationID:    "delete-portal-team",
		DeleteTags:           []string{"Portal Teams"},
		DeletePathParams:     []string{"portalId", "teamId"},
		DeletePathParamOrder: []string{"teamId", "portalId"},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortalTeamRequest"},
			"delete": {},
		},
	}

	file, _, err := g.generateOpsDelete("PortalTeam", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Contains(t, file.Content, "sdk.DeletePortalTeam(ctx, id, parentID)")
}

func TestGenerateOpsDelete_PositionalArgsRejectUnmappedDeclarationOrder(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalTeam": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal-team",
		Tags:               []string{"Portal Teams"},
		SuccessResponseRef: "PortalTeamResponse",
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		DeleteOperationID:    "delete-portal-team",
		DeleteTags:           []string{"Portal Teams"},
		DeletePathParams:     []string{"portalId", "teamId"},
		DeletePathParamOrder: []string{"teamId", "portalId", "unknownId"},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortalTeamRequest"},
			"delete": {},
		},
	}

	_, _, err := g.generateOpsDelete("PortalTeam", schema, opsConfig)
	require.ErrorContains(t, err, `"unknownId"`)
}

// newConfigStoreDeleteFixture returns the generator, schema and ops config for a
// single-parent entity whose SDK delete method takes a wrapped request struct.
func newConfigStoreDeleteFixture(deleteOp *config.OpConfig) (*Generator, *parser.Schema, *config.EntityOpsConfig) {
	g := NewGenerator(Config{
		APIGroup:             "konnect.konghq.com",
		APIVersion:           "v1alpha1",
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectConfigStore": {
				IsRoot: new(false),
				ParentEntityGVK: &config.EntityGVKConfig{
					Kind:    "KonnectGatewayControlPlane",
					Group:   "konnect.konghq.com",
					Version: "v1alpha2",
				},
			},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-config-store",
		Tags:               []string{"Config Stores"},
		SuccessResponseRef: "ConfigStoreResponse",
		Dependencies: []*parser.Dependency{
			{ParamName: "controlPlaneId", EntityName: "ControlPlane"},
		},
		// DELETE /v2/control-planes/{controlPlaneId}/config-stores/{configStoreId}
		// — 2 path params, 1 optional query param (force).
		DeleteOperationID:     "delete-config-store",
		DeleteTags:            []string{"Config Stores"},
		DeletePathParams:      []string{"controlPlaneId", "configStoreId"},
		DeleteQueryParamCount: 1,
	}
	opsConfig := &config.EntityOpsConfig{
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.ConfigStoresSDK",
			FieldName: "ConfigStores",
		},
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateConfigStore"},
			"delete": deleteOp,
		},
	}
	return g, schema, opsConfig
}

func TestGenerateOpsDelete_SingleParentWrappedRequestFromConfiguredPath(t *testing.T) {
	g, schema, opsConfig := newConfigStoreDeleteFixture(&config.OpConfig{
		Path: "github.com/Kong/sdk-konnect-go/models/operations.DeleteConfigStoreRequest",
		RequestFields: []config.RequestFieldConfig{
			{Name: "Force", Value: "sdkkonnectops.ForceTrue.ToPointer()"},
		},
	})

	file, info, err := g.generateOpsDelete("KonnectConfigStore", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.Equal(t, "GetConfigStoresSDK", info.SDKGetter)

	// A single parent still gets the wrapped call shape because ops.delete.path
	// names a type in the SDK operations package. The configured type name is
	// used verbatim rather than the "<Method>Request" convention.
	assert.Contains(t, file.Content, "sdk.DeleteConfigStore(ctx, sdkkonnectops.DeleteConfigStoreRequest{")
	assert.Contains(t, file.Content, "ControlPlaneID: parentID,")
	assert.Contains(t, file.Content, "ConfigStoreID: id,")

	// Configured request fields are emitted verbatim, so the optional force query
	// param is set instead of being left nil.
	assert.Contains(t, file.Content, "Force: sdkkonnectops.ForceTrue.ToPointer(),")

	// The positional call shape (and its nil query param) is not emitted.
	assert.NotContains(t, file.Content, "sdk.DeleteConfigStore(ctx, parentID, id")
}

func TestGenerateOpsDelete_ConfiguredPathMustBeOperationsType(t *testing.T) {
	g, schema, opsConfig := newConfigStoreDeleteFixture(&config.OpConfig{
		Path: "github.com/Kong/sdk-konnect-go/models/components.DeleteConfigStore",
	})

	_, _, err := g.generateOpsDelete("KonnectConfigStore", schema, opsConfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ops.delete.path must reference a type in the SDK operations package")
}

func TestGenerateOpsDelete_RequestFieldsRequireWrappedCallShape(t *testing.T) {
	g, schema, opsConfig := newConfigStoreDeleteFixture(&config.OpConfig{
		RequestFields: []config.RequestFieldConfig{
			{Name: "Force", Value: "sdkkonnectops.ForceTrue.ToPointer()"},
		},
	})

	_, _, err := g.generateOpsDelete("KonnectConfigStore", schema, opsConfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ops.delete.requestFields requires the wrapped call shape")
}

func TestGenerateOpsDelete_NonRootEntityWithParentTypeOverride(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectEventDataPlaneCertificate": {
				IsRoot:           new(false),
				ParentEntityType: "KonnectEventGateway",
			},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-event-gateway-data-plane-certificate",
		Tags:               []string{"Event Gateway Data Plane Certificates"},
		SuccessResponseRef: "EventGatewayDataPlaneCertificate",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "Gateway"},
		},
		UpdateOperationID: "update-event-gateway-data-plane-certificate",
		UpdateTags:        []string{"Event Gateway Data Plane Certificates"},
		UpdatePathParams:  []string{"gatewayId", "certificateId"},
		// DELETE /v1/event-gateways/{gatewayId}/data-plane-certificates/{certificateId}.
		DeleteOperationID: "delete-event-gateway-data-plane-certificate",
		DeleteTags:        []string{"Event Gateway Data Plane Certificates"},
		DeletePathParams:  []string{"gatewayId", "certificateId"},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateEventGatewayDataPlaneCertificateRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateEventGatewayDataPlaneCertificateRequest"},
			"delete": {},
		},
	}

	file, _, err := g.generateOpsDelete("KonnectEventDataPlaneCertificate", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)

	// parentIDGetter uses dep.EntityName ("Gateway"), not ParentEntityType override.
	assert.Contains(t, file.Content, "parentID := obj.GetGatewayID()")

	// Error label uses ParentEntityType override.
	assert.Contains(t, file.Content, `Parent: "KonnectEventGateway"`)

	// Positional call: sdk.DeleteEventGatewayDataPlaneCertificate(ctx, parentID, id).
	assert.Contains(t, file.Content, "sdk.DeleteEventGatewayDataPlaneCertificate(ctx, parentID, id)")
}

func TestGenerateOpsDelete_AsPUTUsesUpdateMethod(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"PortalCustomization": {IsRoot: new(false)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal-customization",
		Tags:               []string{"Portal Customization"},
		SuccessResponseRef: "PortalCustomization",
		RespHasID:          false,
		Dependencies: []*parser.Dependency{
			{ParamName: "portalId", EntityName: "Portal"},
		},
		UpdateOperationID:    "replace-portal-customization",
		UpdateTags:           []string{"Portal Customization"},
		UpdatePathParams:     []string{"portalId"},
		UpdateReqBodyPointer: false,
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.PortalCustomization"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.PortalCustomization"},
			"delete": {AsPUT: true},
		},
	}

	file, info, err := g.generateOpsDelete("PortalCustomization", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file)
	require.NotNil(t, info)

	assert.Equal(t, "zz_generated_ops_portalcustomization.go", file.Name)
	assert.Equal(t, "GetPortalCustomizationSDK", info.SDKGetter)
	assert.Contains(t, file.Content, `sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"`)
	assert.Contains(t, file.Content, "obj.Spec.APISpec.ToCreatePortalCustomization()")
	assert.Contains(t, file.Content, "obj.Spec.APISpec.ToUpdatePortalCustomization()")
	assert.Contains(t, file.Content, "func deletePortalCustomization(")
	assert.Contains(t, file.Content, "parentID := obj.GetPortalID()")
	assert.Contains(t, file.Content, `CantPerformOperationWithoutParentIDError{Entity: obj, Parent: "Portal", Op: DeleteOp}`)
	assert.Contains(t, file.Content, "req := &sdkkonnectcomp.PortalCustomization{}")
	assert.Contains(t, file.Content, "sdk.ReplacePortalCustomization(ctx, parentID, *req)")
	assert.NotContains(t, file.Content, "SetKonnectID")
	assert.NotContains(t, file.Content, "obj.GetKonnectStatus().GetKonnectID()")
	assert.Contains(t, file.Content, "wrapErrIfKonnectOpFailed(err, DeleteOp, obj)")
}

func TestGenerateOpsDelete_NoDeleteOp_Skipped(t *testing.T) {
	g := NewGenerator(Config{
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Portal": {IsRoot: new(true)},
		},
	})

	schema := &parser.Schema{
		OperationID:        "create-portal",
		Tags:               []string{"Portals"},
		SuccessResponseRef: "PortalResponse",
		UpdateOperationID:  "update-portal",
		UpdateTags:         []string{"Portals"},
		UpdatePathParams:   []string{"portalId"},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreatePortal"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdatePortal"},
			// No "delete" key.
		},
	}

	file, info, err := g.generateOpsDelete("Portal", schema, opsConfig)
	require.NoError(t, err)
	require.NotNil(t, file) // file emitted for create+update
	require.Nil(t, info)    // no delete info → not in dispatcher

	// File contains create and update but no delete.
	assert.Contains(t, file.Content, "func createPortal(")
	assert.Contains(t, file.Content, "func updatePortal(")
	assert.NotContains(t, file.Content, "func deletePortal(")
}

func TestGenerateOpsDeleteDispatcher(t *testing.T) {
	infos := []*OpsDeleteFileInfo{
		{
			Entity:         "Portal",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			SDKGetter:      "GetPortalsSDK",
		},
		{
			Entity:         "IdentityProviderRequest",
			APIAlias:       "konnectv1alpha1",
			APIPackagePath: "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
			SDKGetter:      "GetPortalAuthSettingsSDK",
		},
	}

	file, err := GenerateOpsDeleteDispatcher(infos)
	require.NoError(t, err)
	require.NotNil(t, file)

	assert.Equal(t, "zz_generated_ops_delete.go", file.Name)
	assert.Contains(t, file.Content, "func DeleteGeneratedOps[")

	// Alphabetical ordering: IdentityProviderRequest before Portal.
	idxIdentity := strings.Index(file.Content, "IdentityProviderRequest")
	idxPortal := strings.Index(file.Content, "Portal")
	assert.Less(t, idxIdentity, idxPortal, "cases should be alphabetically sorted")

	// Dispatcher calls deleteX not createX or updateX.
	assert.Contains(t, file.Content, "return deletePortal(ctx, sdk.GetPortalsSDK(), ent)")
	assert.Contains(t, file.Content, "return deleteIdentityProviderRequest(ctx, sdk.GetPortalAuthSettingsSDK(), ent)")
	assert.NotContains(t, file.Content, "createPortal")
	assert.NotContains(t, file.Content, "updatePortal")
}

func TestPathParamToFieldName(t *testing.T) {
	tests := []struct {
		param string
		want  string
	}{
		{"portalId", "PortalID"},
		{"id", "ID"},
		{"gatewayId", "GatewayID"},
		{"certificateId", "CertificateID"},
		{"modelIdOrName", "ModelIDOrName"},
		{"fooId", "FooID"},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.want, pathParamToFieldName(tc.param), "param=%q", tc.param)
	}
}

func TestGoFieldName_FixesCamelCaseInitialisms(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"aiGatewayRef", "AIGatewayRef"},
		{"modelIdOrName", "ModelIDOrName"},
		{"apiSpec", "APISpec"},
		// OAS property names are not always valid Go identifiers: the JWK
		// "x5t#S256" property (sdk-konnect-go 0.73) must not leak '#' into
		// the generated field name.
		{"x5t#S256", "X5tS256"},
	}

	for _, tc := range tests {
		assert.Equal(t, tc.want, goFieldName(tc.name), "name=%q", tc.name)
	}
}

func TestGenerateSchemaTypes_ScalarOneOfEmitsIntOrString(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EventGatewayListenerPort": {
				Name:        "EventGatewayListenerPort",
				Description: "A port or a range of ports.",
				OneOf: []*parser.Property{
					{Name: "variant0", Type: "string"},
					{Name: "variant1", Type: "integer"},
				},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"EventGatewayListenerPort": true}, parsed, nil)

	assert.Contains(t, content, `type EventGatewayListenerPort = intstr.IntOrString`)
	assert.Contains(t, content, `+kubebuilder:validation:XIntOrString`)
	assert.Contains(t, content, `intstr "k8s.io/apimachinery/pkg/util/intstr"`)
	assert.NotContains(t, content, `map[string]string`)
}

func TestGenerateSchemaTypes_ScalarOneOfViaRefsEmitsIntOrString(t *testing.T) {
	// Regression test for sdk-konnect-go 0.39: the EventGatewayListenerPort oneOf
	// changed from inline scalars to $ref variants pointing to scalar schemas.
	// isScalarStringIntOneOf must resolve the refs and still emit intstr.IntOrString.
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EventGatewayListenerPort": {
				Name:        "EventGatewayListenerPort",
				Description: "A port or a range of ports.",
				OneOf: []*parser.Property{
					{Name: "variant0", RefName: "EventGatewayListenerPortString"},
					{Name: "variant1", RefName: "EventGatewayListenerPortInteger"},
				},
			},
			"EventGatewayListenerPortString": {
				Name: "EventGatewayListenerPortString",
				Type: "string",
			},
			"EventGatewayListenerPortInteger": {
				Name: "EventGatewayListenerPortInteger",
				Type: "integer",
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"EventGatewayListenerPort": true}, parsed, nil)

	assert.Contains(t, content, `type EventGatewayListenerPort = intstr.IntOrString`)
	assert.Contains(t, content, `+kubebuilder:validation:XIntOrString`)
	assert.Contains(t, content, `intstr "k8s.io/apimachinery/pkg/util/intstr"`)
	assert.NotContains(t, content, `map[string]string`)
}

func TestGenerateSchemaTypes_ArrayItemsRefEmitsTypedSlice(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"EventGatewayListenerPorts": {
				Name:        "EventGatewayListenerPorts",
				Description: "Which port or ports to listen on.",
				Type:        "array",
				Items:       &parser.Property{RefName: "EventGatewayListenerPort"},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"EventGatewayListenerPorts": true}, parsed, nil)

	assert.Contains(t, content, `type EventGatewayListenerPorts []EventGatewayListenerPort`)
	assert.NotContains(t, content, `[]any`)
}

func TestGenerateSchemaTypes_NonScalarOneOfFallsBack(t *testing.T) {
	// A oneOf where ref variants point to non-scalar (object) schemas must NOT be
	// consumed by the scalar intstr arm; it falls through to default handling.
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"AuthMethod": {
				Name: "AuthMethod",
				OneOf: []*parser.Property{
					{Name: "OIDCConfig", RefName: "OIDCConfig"},
					{Name: "SAMLConfig", RefName: "SAMLConfig"},
				},
			},
		},
	}

	content := g.generateSchemaTypes(map[string]bool{"AuthMethod": true}, parsed, nil)

	assert.NotContains(t, content, `"encoding/json"`)
	assert.NotContains(t, content, `"fmt"`)
	assert.NotContains(t, content, `intstr.IntOrString`)
	assert.NotContains(t, content, `XIntOrString`)
}

func TestJSONName(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		// Single segment stays lowercase.
		{"enabled", "enabled"},
		{"id", "id"},
		// First segment always lowercase, even if an acronym.
		{"rbac_enabled", "rbacEnabled"},
		{"id_token", "idToken"},
		{"dns_label", "dnsLabel"},
		{"tls_server", "tlsServer"},
		// Subsequent segments: acronym caps applied.
		{"organization_id", "organizationID"},
		{"default_api_visibility", "defaultAPIVisibility"},
		{"parent_page_id_ref", "parentPageIDRef"},
		{"default_application_auth_strategy_id_ref", "defaultApplicationAuthStrategyIDRef"},
		{"event_gateway_listener_ref", "eventGatewayListenerRef"},
		// Multi-word plain fields.
		{"display_name", "displayName"},
		{"bootstrap_servers", "bootstrapServers"},
		{"min_runtime_version", "minRuntimeVersion"},
		// Discriminator values.
		{"sasl_plain", "saslPlain"},
		{"sasl_scram", "saslScram"},
		{"forward_to_virtual_cluster", "forwardToVirtualCluster"},
		// Already-camelCase input is idempotent (no underscores).
		{"displayName", "displayName"},
		// Leading initialisms are lowercased.
		{"OIDC", "oidc"},
		{"SAML", "saml"},
		{"OIDCConfig", "oidcConfig"},
		{"TLSChannelPolicy", "tlsChannelPolicy"},
		{"Variant1", "variant1"},
		{"Auth0", "auth0"},
		// An initialism ended by a digit is fully lowercased (dedup suffixes too).
		{"OIDC2", "oidc2"},
		{"OIDC2Config", "oidc2Config"},
		// Empty string.
		{"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := jsonName(tt.input)
			if got != tt.want {
				t.Errorf("jsonName(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestGenerateCRDType_Categories(t *testing.T) {
	schema := &parser.Schema{Name: "CreatePortal"}

	t.Run("type with categories emits categories marker", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			Categories: []string{"konnect", "kong"},
		})
		content, err := g.generateCRDType("CreatePortal", schema)
		require.NoError(t, err)
		assert.Contains(t, content, "+kubebuilder:resource:scope=Namespaced,categories=konnect;kong")
	})

	t.Run("non-root type also receives categories marker", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
			ReconcilerConfig: map[string]*config.ReconcilerConfig{
				"Portal": {IsRoot: new(false)},
			},
			Categories: []string{"konnect", "kong"},
		})
		content, err := g.generateCRDType("CreatePortal", schema)
		require.NoError(t, err)
		assert.Contains(t, content, "+kubebuilder:resource:scope=Namespaced,categories=konnect;kong")
	})

	t.Run("empty categories omits categories from marker", func(t *testing.T) {
		g := NewGenerator(Config{
			APIGroup:   "konnect.konghq.com",
			APIVersion: "v1alpha1",
		})
		content, err := g.generateCRDType("CreatePortal", schema)
		require.NoError(t, err)
		assert.Contains(t, content, "+kubebuilder:resource:scope=Namespaced\n")
		assert.NotContains(t, content, "categories=")
	})
}

func TestGenerateReferencesFile(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		References: map[string][]config.ReferenceConfig{
			"AIGatewayAgent": {{
				Path:       "spec.apiSpec.policies",
				Kinds:      []string{"AIGatewayPolicy"},
				ResolvesTo: "id",
			}},
			"AIGatewayConsumer": {{
				Path:       "spec.apiSpec.policies",
				Kinds:      []string{"AIGatewayPolicy"},
				ResolvesTo: "id",
			}},
		},
	})
	out, err := g.GenerateReferencesFile()
	require.NoError(t, err)
	// Deduplicated: two entities share AIGatewayPolicyRef, emitted once.
	require.Equal(t, 1, strings.Count(out, "type AIGatewayPolicyRef struct"))
	require.Contains(t, out, "+kubebuilder:validation:Enum=AIGatewayPolicy")
	require.Contains(t, out, "+kubebuilder:default=AIGatewayPolicy")
	require.Contains(t, out, `Kind string `+"`"+`json:"kind,omitempty"`+"`")
	require.Contains(t, out, `Name string `+"`"+`json:"name"`+"`")
	require.Contains(t, out, `Namespace string `+"`"+`json:"namespace,omitempty"`+"`")
	require.Contains(t, out, "Namespace defaults to the referrer's namespace. If set, it must be")
	require.NotContains(t, out, "reserved for future cross-namespace support")
	require.Contains(t, out, "KonnectReferencesResolvedConditionType")
	require.Contains(t, out, "KonnectReferencesResolvedReasonInvalid")
	require.Contains(t, out, "KonnectReferencesResolvedReasonResolutionFailed")
	// The sentinel error types are defined once in the shared commonv1alpha1
	// package, this file only re-exports them as aliases.
	require.Contains(t, out, `commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"`)
	require.Contains(t, out, "type ReferenceNotFoundError = commonv1alpha1.ReferenceNotFoundError")
	require.Contains(t, out, "type ReferenceNotProgrammedError = commonv1alpha1.ReferenceNotProgrammedError")
	require.Contains(t, out, "type ReferenceCrossNamespaceError = commonv1alpha1.ReferenceCrossNamespaceError")
	require.Contains(t, out, "type ReferenceDifferentGatewayError = commonv1alpha1.ReferenceDifferentGatewayError")
	require.Contains(t, out, "type ReferenceNotKonnectManagedError = commonv1alpha1.ReferenceNotKonnectManagedError")
}

func TestGenerateReferencesFile_MultiKind(t *testing.T) {
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		References: map[string][]config.ReferenceConfig{
			"AIGatewayAgent": {{
				Path:        "spec.apiSpec.allow",
				Kinds:       []string{"AIGatewayConsumer", "AIGatewayConsumerGroup"},
				ResolvesTo:  "id",
				RefTypeName: "AIGatewayACLRef",
			}},
		},
	})
	out, err := g.GenerateReferencesFile()
	require.NoError(t, err)
	require.Contains(t, out, "type AIGatewayACLRef struct")
	require.Contains(t, out, "+kubebuilder:validation:Enum=AIGatewayConsumer;AIGatewayConsumerGroup")
	// Multi-kind: kind is required, no default.
	require.Contains(t, out, `Kind string `+"`"+`json:"kind"`+"`")
	require.NotContains(t, out, "+kubebuilder:default=AIGatewayConsumer")
}

func TestGenerateReferencesFile_Empty(t *testing.T) {
	g := NewGenerator(Config{APIVersion: "v1alpha1"})
	out, err := g.GenerateReferencesFile()
	require.NoError(t, err)
	require.Empty(t, out)
}

func TestEntitySupportsMirror(t *testing.T) {
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		SourceConfig: map[string]*config.SourceConfig{
			"KonnectEventGateway": {SupportsMirror: true},
			"Portal":              {SupportsMirror: false},
		},
	})
	require.True(t, g.entitySupportsMirror("KonnectEventGateway"))
	require.False(t, g.entitySupportsMirror("Portal"))
	require.False(t, g.entitySupportsMirror("Unknown"))
}

func TestGenerateCRDType_RootValidations(t *testing.T) {
	marker := `+kubebuilder:validation:XValidation:rule="self == oldSelf",message="resource is immutable"`
	g := NewGenerator(Config{
		APIVersion: "v1alpha1",
		FieldConfig: &config.Config{
			Entities: map[string]*config.EntityConfig{
				"Portal": {Validations: []string{marker}},
			},
		},
	})
	content, err := g.generateCRDType("CreatePortal", &parser.Schema{
		Name:       "CreatePortal",
		Properties: []*parser.Property{{Name: "name", Type: "string"}},
	})
	require.NoError(t, err)
	require.Contains(t, content, "// "+marker+"\ntype Portal struct {")
	require.Equal(t, 1, strings.Count(content, marker))
}

func TestGenerateCRDType_MirrorSpecFields(t *testing.T) {
	schema := &parser.Schema{
		Name: "CreateKonnectEventGateway",
		Properties: []*parser.Property{
			{Name: "name", Type: "string"},
		},
	}
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectEventGateway": {IsRoot: new(true)},
		},
		SourceConfig: map[string]*config.SourceConfig{
			"KonnectEventGateway": {SupportsMirror: true},
		},
	})
	content, err := g.generateCRDType("CreateKonnectEventGateway", schema)
	require.NoError(t, err)

	// Source + Mirror fields present, reusing shared types.
	require.Contains(t, content, "Source *commonv1alpha1.EntitySource `json:\"source,omitempty\"`")
	require.Contains(t, content, "Mirror *konnectv1alpha2.MirrorSpec `json:\"mirror,omitempty\"`")
	// APISpec becomes an optional pointer.
	require.Contains(t, content, "APISpec *KonnectEventGatewayAPISpec `json:\"apiSpec,omitempty\"`")
	// Spec-level CEL.
	require.Contains(t, content, "spec.source is immutable")
	require.Contains(t, content, "mirror field must be set for type Mirror")
	require.Contains(t, content, "mirror field cannot be set for type Origin")
	require.Contains(t, content, "apiSpec must be set for type Origin")
	require.Contains(t, content, "apiSpec cannot be set for type Mirror")
	// commonv1alpha1 import present.
	require.Contains(t, content, "commonv1alpha1 \"github.com/kong/kong-operator/v2/api/common/v1alpha1\"")
}

func TestGenerateCRDType_NoMirrorByDefault(t *testing.T) {
	schema := &parser.Schema{
		Name:       "CreatePortal",
		Properties: []*parser.Property{{Name: "name", Type: "string"}},
	}
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"Portal": {IsRoot: new(true)},
		},
	})
	content, err := g.generateCRDType("CreatePortal", schema)
	require.NoError(t, err)
	require.NotContains(t, content, "Mirror *konnectv1alpha2.MirrorSpec")
	require.NotContains(t, content, "spec.source is immutable")
	// APISpec stays a value struct.
	require.Contains(t, content, "APISpec PortalAPISpec `json:\"apiSpec,omitzero\"`")
}

func TestGenerateCRDType_MirrorImportsKonnectV1Alpha2WithoutRootReconciler(t *testing.T) {
	schema := &parser.Schema{
		Name:       "CreateKonnectEventGateway",
		Properties: []*parser.Property{{Name: "name", Type: "string"}},
	}
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		SourceConfig: map[string]*config.SourceConfig{
			"KonnectEventGateway": {SupportsMirror: true},
		},
	})
	content, err := g.generateCRDType("CreateKonnectEventGateway", schema)
	require.NoError(t, err)
	require.Contains(t, content, "konnectv1alpha2 \"github.com/kong/kong-operator/v2/api/konnect/v1alpha2\"")
	require.Contains(t, content, "Mirror *konnectv1alpha2.MirrorSpec")
}

func TestGenerateCRDFuncs_MirrorAccessors(t *testing.T) {
	schema := &parser.Schema{
		Name: "CreateKonnectEventGateway",
		Properties: []*parser.Property{
			{
				Name: "labels",
				Type: "object",
				AdditionalProperties: &parser.Property{
					Name: "value",
					Type: "string",
				},
			},
		},
	}
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		ReconcilerConfig: map[string]*config.ReconcilerConfig{
			"KonnectEventGateway": {IsRoot: new(true)},
		},
		SourceConfig: map[string]*config.SourceConfig{
			"KonnectEventGateway": {SupportsMirror: true},
		},
	})
	content, err := g.generateCRDFuncs("CreateKonnectEventGateway", schema)
	require.NoError(t, err)

	require.Contains(t, content, "func (obj *KonnectEventGateway) GetSource() *commonv1alpha1.EntitySource {")
	require.Contains(t, content, "return obj.Spec.Source")
	require.Contains(t, content, "func (obj *KonnectEventGateway) GetMirror() *konnectv1alpha2.MirrorSpec {")
	require.Contains(t, content, "return obj.Spec.Mirror")
	// Label accessor nil-guards the pointer APISpec.
	require.Contains(t, content, "if obj.Spec.APISpec == nil {")
	require.Contains(t, content, "commonv1alpha1 \"github.com/kong/kong-operator/v2/api/common/v1alpha1\"")
}

func TestOpsCreateFuncBody_MirrorData(t *testing.T) {
	schema := &parser.Schema{
		Name:               "CreateKonnectEventGateway",
		OperationID:        "create-event-gateway",
		Tags:               []string{"event-gateways"},
		SuccessResponseRef: "EventGatewayInfo",
		Properties:         []*parser.Property{{Name: "name", Type: "string"}},
	}
	g := NewGenerator(Config{
		APIGroup:   "konnect.konghq.com",
		APIVersion: "v1alpha1",
		SourceConfig: map[string]*config.SourceConfig{
			"KonnectEventGateway": {SupportsMirror: true},
		},
	})
	opsCfg := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateGatewayRequest"},
		},
	}
	data, err := g.generateOpsCreateFuncBody("KonnectEventGateway", schema, opsCfg)
	require.NoError(t, err)
	require.NotNil(t, data)
	require.True(t, data.SupportsMirror)
	require.Equal(t, "GetEventGateway", data.GetSDKMethod)
	require.Equal(t, "CreateEventGateway", data.SDKMethod)
}

func TestGenerateEntityOpsFile_MirrorBranch(t *testing.T) {
	schema := &parser.Schema{
		Name:               "CreateKonnectEventGateway",
		OperationID:        "create-event-gateway",
		Tags:               []string{"event-gateways"},
		SuccessResponseRef: "EventGatewayInfo",
		Properties:         []*parser.Property{{Name: "name", Type: "string"}},
	}
	g := NewGenerator(Config{
		APIGroup:             "konnect.konghq.com",
		APIVersion:           "v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		SourceConfig: map[string]*config.SourceConfig{
			"KonnectEventGateway": {SupportsMirror: true},
		},
	})
	opsCfg := &config.EntityOpsConfig{
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.EventGatewaysSDK",
			FieldName: "EventGateways",
		},
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateGatewayRequest"},
		},
	}
	res, err := g.generateEntityOpsFile("KonnectEventGateway", schema, opsCfg)
	require.NoError(t, err)
	require.NotNil(t, res.File)
	content := res.File.Content
	require.Contains(t, content, "*obj.Spec.Source == commonv1alpha1.EntitySourceMirror")
	require.Contains(t, content, "sdk.GetEventGateway(ctx, id)")
	require.Contains(t, content, "commonv1alpha1 \"github.com/kong/kong-operator/v2/api/common/v1alpha1\"")
}

func TestGenerateEntityOpsFile_MirrorUpdateDeleteGuard(t *testing.T) {
	schema := &parser.Schema{
		Name:               "CreateKonnectEventGateway",
		OperationID:        "create-event-gateway",
		Tags:               []string{"event-gateways"},
		SuccessResponseRef: "EventGatewayInfo",
		UpdateOperationID:  "update-event-gateway",
		UpdateTags:         []string{"event-gateways"},
		DeleteOperationID:  "delete-event-gateway",
		DeleteTags:         []string{"event-gateways"},
		Properties:         []*parser.Property{{Name: "name", Type: "string"}},
	}
	g := NewGenerator(Config{
		APIGroup:             "konnect.konghq.com",
		APIVersion:           "v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		SourceConfig: map[string]*config.SourceConfig{
			"KonnectEventGateway": {SupportsMirror: true},
		},
	})
	opsCfg := &config.EntityOpsConfig{
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.EventGatewaysSDK",
			FieldName: "EventGateways",
		},
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateGatewayRequest"},
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateGatewayRequest"},
			"delete": {},
		},
	}
	res, err := g.generateEntityOpsFile("KonnectEventGateway", schema, opsCfg)
	require.NoError(t, err)
	content := res.File.Content
	// Both update and delete must early-return for a mirror entity.
	require.Equal(t, 2, strings.Count(content,
		"if obj.Spec.Source != nil && *obj.Spec.Source == commonv1alpha1.EntitySourceMirror {\n\t\treturn nil\n\t}"))
}

func TestGenerateEntityOpsFile_MirrorImportWithoutCreateOp(t *testing.T) {
	schema := &parser.Schema{
		Name:               "CreateKonnectEventGateway",
		OperationID:        "create-event-gateway",
		Tags:               []string{"event-gateways"},
		SuccessResponseRef: "EventGatewayInfo",
		UpdateOperationID:  "update-event-gateway",
		UpdateTags:         []string{"event-gateways"},
		DeleteOperationID:  "delete-event-gateway",
		DeleteTags:         []string{"event-gateways"},
		Properties:         []*parser.Property{{Name: "name", Type: "string"}},
	}
	g := NewGenerator(Config{
		APIGroup:             "konnect.konghq.com",
		APIVersion:           "v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		SourceConfig: map[string]*config.SourceConfig{
			"KonnectEventGateway": {SupportsMirror: true},
		},
	})
	opsCfg := &config.EntityOpsConfig{
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.EventGatewaysSDK",
			FieldName: "EventGateways",
		},
		Ops: map[string]*config.OpConfig{
			"update": {Path: "github.com/Kong/sdk-konnect-go/models/components.UpdateGatewayRequest"},
			"delete": {},
		},
	}
	res, err := g.generateEntityOpsFile("KonnectEventGateway", schema, opsCfg)
	require.NoError(t, err)
	content := res.File.Content
	require.Contains(t, content, "commonv1alpha1 \"github.com/kong/kong-operator/v2/api/common/v1alpha1\"")
	require.Contains(t, content, "*obj.Spec.Source == commonv1alpha1.EntitySourceMirror")
}

func TestGenerateEntityOpsTestFile_MirrorAPISpecIsPointer(t *testing.T) {
	schema := &parser.Schema{
		Name:               "CreateKonnectEventGateway",
		OperationID:        "create-event-gateway",
		Tags:               []string{"event-gateways"},
		SuccessResponseRef: "EventGatewayInfo",
		Properties:         []*parser.Property{{Name: "name", Type: "string"}},
	}
	g := NewGenerator(Config{
		APIGroup:             "konnect.konghq.com",
		APIVersion:           "v1alpha1",
		APIGroupPackageAlias: "konnectv1alpha1",
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/konnect/v1alpha1",
		SourceConfig: map[string]*config.SourceConfig{
			"KonnectEventGateway": {SupportsMirror: true},
		},
	})
	opsCfg := &config.EntityOpsConfig{
		SDK: &config.OpSDKConfig{
			Interface: "github.com/Kong/sdk-konnect-go.EventGatewaysSDK",
			FieldName: "EventGateways",
		},
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateGatewayRequest"},
		},
	}
	res, err := g.generateEntityOpsFile("KonnectEventGateway", schema, opsCfg)
	require.NoError(t, err)
	require.NotNil(t, res.TestFile)
	content := res.TestFile.Content
	// A mirror entity's APISpec field is *KonnectEventGatewayAPISpec, so the
	// fixture must take its address rather than embedding a value literal.
	require.Contains(t, content, "APISpec: &konnectv1alpha1.KonnectEventGatewayAPISpec{")
	require.NotContains(t, content, "APISpec: konnectv1alpha1.KonnectEventGatewayAPISpec{")
}

func TestGenerateSchemaTypes_AllOfCompositeEmitsPlainStruct(t *testing.T) {
	// A named schema the parser flattened from a composite allOf (merged
	// properties, e.g. AIGatewayMCPServerRouteWithMatcher) must emit a plain
	// struct, not the map[string]string fallback.
	g := NewGenerator(Config{APIVersion: "v1alpha1"})

	content := g.generateSchemaTypes(map[string]bool{
		"RouteWithMatcher": true,
		"Config":           true,
	}, &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"RouteWithMatcher": {
				Name: "RouteWithMatcher",
				Type: "object",
				Properties: []*parser.Property{
					{
						Name: "headers",
						Type: "object",
						AdditionalProperties: &parser.Property{
							Type: "object",
						},
					},
					{Name: "hosts", Type: "array", Items: &parser.Property{Type: "string"}},
					{Name: "paths", Type: "array", Items: &parser.Property{Type: "string"}},
					{Name: "strip_path", Type: "boolean"},
				},
			},
			"Config": {
				Name: "Config",
				Properties: []*parser.Property{
					{Name: "route", RefName: "RouteWithMatcher"},
				},
			},
		},
	}, nil)

	assert.Contains(t, content, "type RouteWithMatcher struct")
	assert.Contains(t, content, "Paths []string")
	assert.Contains(t, content, "Headers map[string]apiextensionsv1.JSON")
	assert.Contains(t, content, "StripPath string")
	assert.Contains(t, content, "// +kubebuilder:validation:Enum=Enabled;Disabled")
	assert.NotContains(t, content, "type RouteWithMatcher map[string]string")

	_, err := format.Source([]byte(content))
	require.NoError(t, err)
}

func TestGenerateSchemaTypes_FreeformObjectEmitsJSONAlias(t *testing.T) {
	// A named free-form object schema (additionalProperties: true, no declared
	// properties) must alias apiextensionsv1.JSON: a defined type does not
	// inherit its Marshal/UnmarshalJSON and would marshal as {}.
	// Fields referencing it need an explicit object type, because the alias
	// alone yields only x-kubernetes-preserve-unknown-fields, which accepts any
	// JSON value. A _description override on such a field must be applied.
	g := NewGenerator(Config{APIVersion: "v1alpha1"})

	content := g.generateSchemaTypes(
		map[string]bool{"Freeform": true, "Parent": true},
		&parser.ParsedSpec{
			Schemas: map[string]*parser.Schema{
				"Freeform": {Name: "Freeform", Type: "object"},
				"Parent": {Name: "Parent", Type: "object", Properties: []*parser.Property{
					{Name: "body", RefName: "Freeform"},
				}},
			},
		},
		map[string]*config.FieldConfig{
			"Parent": {Fields: map[string]*config.FieldConfig{
				"body": {Description: "Object form example."},
			}},
		},
	)

	assert.Contains(t, content, "type Freeform = apiextensionsv1.JSON")
	assert.Contains(t, content, "// Object form example.")
	assert.Contains(t, content, "// +kubebuilder:validation:Type=object\n\tBody Freeform")

	_, err := format.Source([]byte(content))
	require.NoError(t, err)
}

func TestGenerateSDKOps_AllOfCompositeRefCollectsBoolAndFreeformFields(t *testing.T) {
	// Bools and free-form maps nested behind $ref chains (here: listener
	// variant -> config -> route, where route was flattened from a composite
	// allOf) must be collected: bools for Enabled/Disabled normalization,
	// headers as a free-form (data-keyed) subtree, and no bare free-form entry
	// for route itself (its own keys are field names that need renaming).
	g := NewGenerator(Config{APIVersion: "v1alpha1"})

	routeProps := []*parser.Property{
		{Name: "paths", Type: "array", Items: &parser.Property{Type: "string"}},
		{Name: "preserve_host", Type: "boolean"},
		{Name: "strip_path", Type: "boolean"},
		{
			Name: "headers",
			Type: "object",
			AdditionalProperties: &parser.Property{
				Type: "object",
			},
		},
	}
	parsed := &parser.ParsedSpec{
		Schemas: map[string]*parser.Schema{
			"RouteWithMatcher": {
				Name:       "RouteWithMatcher",
				Type:       "object",
				Properties: routeProps,
			},
		},
	}
	g.parsed = parsed

	schema := &parser.Schema{
		OneOf: []*parser.Property{
			{
				RefName: "ListenerPolicy",
				Properties: []*parser.Property{
					{
						Name: "config",
						Type: "object",
						Properties: []*parser.Property{
							// Mirror ParseProperty: a $ref prop inlines the
							// target schema's properties.
							{Name: "route", RefName: "RouteWithMatcher", Type: "object", Properties: routeProps},
						},
					},
				},
			},
		},
		DiscriminatorMapping: map[string]string{
			"listener": "ListenerPolicy",
		},
	}

	content, err := g.generateSDKOps("MCPServer", schema, &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {
				Path: "github.com/Kong/sdk-konnect-go/models/operations.CreateEventGatewayListenerPolicyRequest",
			},
		},
	})
	require.NoError(t, err)

	assert.Contains(t, content, `Label: "listener.config.route.preserve_host"`)
	assert.Contains(t, content, `Label: "listener.config.route.strip_path"`)
	// headers is data-keyed: its subtree must be exempt from key renaming...
	assert.Contains(t, content, "\"listener\",\n\t\t\t\"config\",\n\t\t\t\"route\",\n\t\t\t\"headers\",")
	// ...and route itself must NOT be listed as free-form (its keys are field
	// names that need camelCase -> snake_case renaming).
	assert.NotContains(t, content, "\"listener\",\n\t\t\t\"config\",\n\t\t\t\"route\",\n\t\t},")
}

func TestParentRefAllowedKindsXValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		allowedKinds []string
		want         string
	}{
		{
			name:         "single kind",
			allowedKinds: []string{"KonnectAIGateway"},
			want:         `+kubebuilder:validation:XValidation:rule="!has(self.spec.aiGatewayRef) || !has(self.spec.aiGatewayRef.kind) || self.spec.aiGatewayRef.kind in ['KonnectAIGateway']", message="spec.aiGatewayRef.kind must be one of: KonnectAIGateway"`,
		},
		{
			name:         "multiple kinds",
			allowedKinds: []string{"KonnectAIGateway", "OnPremAIGateway"},
			want:         `+kubebuilder:validation:XValidation:rule="!has(self.spec.aiGatewayRef) || !has(self.spec.aiGatewayRef.kind) || self.spec.aiGatewayRef.kind in ['KonnectAIGateway', 'OnPremAIGateway']", message="spec.aiGatewayRef.kind must be one of: KonnectAIGateway, OnPremAIGateway"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := parentRefAllowedKindsXValidation(&config.ParentRefConfig{
				FieldName:    "aiGatewayRef",
				TypeName:     "AIGatewayRef",
				AllowedKinds: tt.allowedKinds,
			})
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestGenerateSDKOps_ReferenceToKindNotManagedByKonnect verifies that a
// reference to a kind whose objects can opt out of the Konnect reconciler
// rejects such an object instead of waiting for a Konnect ID it never gets,
// and that references to other kinds don't get that check.
func TestGenerateSDKOps_ReferenceToKindNotManagedByKonnect(t *testing.T) {
	schema := &parser.Schema{
		Properties: []*parser.Property{
			{Name: "policies", Type: "array"},
			{Name: "name", Type: "string"},
		},
	}
	opsConfig := &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateAIGatewayAgentRequest"},
		},
	}
	references := map[string][]config.ReferenceConfig{
		"AIGatewayAgent": {
			{Path: "spec.apiSpec.policies", Kinds: []string{"AIGatewayPolicy"}, ResolvesTo: "id"},
		},
	}
	const check = "if referenced.SkipKonnectReconciliation() {\n\t\t\terrs = append(errs, ReferenceNotKonnectManagedError{Kind: \"AIGatewayPolicy\", Namespace: ns, Name: ref.Name})\n\t\t\tcontinue\n\t\t}"

	for _, tc := range []struct {
		name       string
		reconciler *config.ReconcilerConfig
		want       bool
	}{
		{
			name: "typed parent ref with on-prem support, e.g. AIGatewayRef",
			reconciler: &config.ReconcilerConfig{ParentRef: &config.ParentRefConfig{
				FieldName:               "aiGatewayRef",
				TypeName:                "AIGatewayRef",
				SupportsOnPremAIGateway: true,
			}},
			want: true,
		},
		{
			name:       "typed parent ref without on-prem support",
			reconciler: &config.ReconcilerConfig{ParentRef: &config.ParentRefConfig{FieldName: "aiGatewayRef", TypeName: "AIGatewayRef"}},
		},
		{
			name: "gatewayRef with additional kinds",
			reconciler: &config.ReconcilerConfig{GatewayRef: &config.GatewayRefConfig{
				FieldName:       "parentRef",
				AdditionalKinds: []config.EntityGVKConfig{{Group: "eventgateway.konghq.com", Version: "v1alpha1", Kind: "OnPremEventGateway"}},
			}},
			want: true,
		},
		{
			name:       "gatewayRef without additional kinds",
			reconciler: &config.ReconcilerConfig{GatewayRef: &config.GatewayRefConfig{FieldName: "parentRef"}},
		},
		{
			name: "no reconciler config",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{APIVersion: "v1alpha1", References: references}
			if tc.reconciler != nil {
				cfg.ReconcilerConfig = map[string]*config.ReconcilerConfig{"AIGatewayPolicy": tc.reconciler}
			}
			content, err := NewGenerator(cfg).generateSDKOps("AIGatewayAgent", schema, opsConfig)
			require.NoError(t, err)
			if tc.want {
				require.Contains(t, content, check)
			} else {
				require.NotContains(t, content, "SkipKonnectReconciliation")
			}
		})
	}
}

// TestGenerateIndex_SecretRefIndex verifies that the entities reading Secrets
// through their sensitive data sources get an index of those Secrets, and
// the others don't.
func TestGenerateIndex_SecretRefIndex(t *testing.T) {
	metadata := reconcilerEntityMetadata{
		EntityName:           "EventGatewayBackendCluster",
		EntityNameLowerCamel: "eventGatewayBackendCluster",
		ParentEntityName:     "KonnectEventGateway",
		ParentRefFieldName:   "GatewayRef",
		APIGroupPackagePath:  "github.com/kong/kong-operator/v2/api/configuration/v1alpha1",
		APIGroupPackageAlias: "configurationv1alpha1",
	}
	generate := func(t *testing.T, dataSources map[string][]config.DataSourceConfig, rc *config.ReconcilerConfig) string {
		t.Helper()
		g := NewGenerator(Config{
			APIGroupPackagePath:  metadata.APIGroupPackagePath,
			APIGroupPackageAlias: metadata.APIGroupPackageAlias,
			DataSources:          dataSources,
		})
		content, err := g.generateIndex(metadata, rc)
		require.NoError(t, err)
		_, err = format.Source([]byte(content))
		require.NoError(t, err, "generated code must be valid Go")
		return content
	}
	secretSources := map[string][]config.DataSourceConfig{
		"EventGatewayBackendCluster": {{Path: "spec.apiSpec.tls.clientIdentity.key", Type: "Secret"}},
	}

	for name, rc := range map[string]*config.ReconcilerConfig{"child": {}, "root": {IsRoot: new(true)}} {
		t.Run(name+" with Secret sources", func(t *testing.T) {
			content := generate(t, secretSources, rc)
			assert.Contains(t, content, `IndexFieldEventGatewayBackendClusterOnSecretRef = "eventGatewayBackendClusterOnSecretRef"`)
			assert.Contains(t, content, "Field:          IndexFieldEventGatewayBackendClusterOnSecretRef,")
			assert.Contains(t, content, "refs := ent.GetSensitiveDataSecretRefs()")
			assert.Contains(t, content, `out = append(out, ns+"/"+ref.Name)`)
		})
		t.Run(name+" without Secret sources", func(t *testing.T) {
			configMapSources := map[string][]config.DataSourceConfig{
				"EventGatewayBackendCluster": {{Path: "spec.apiSpec.tls.caBundle", Type: "ConfigMap"}},
			}
			assert.NotContains(t, generate(t, configMapSources, rc), "OnSecretRef")
			assert.NotContains(t, generate(t, nil, rc), "OnSecretRef")
		})
	}
}
