package generator

import (
	"cmp"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"text/template"
	"time"
	"unicode"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

// Config holds generator configuration.
type Config struct {
	// API group for CRDs.
	APIGroup string
	// API version.
	APIVersion string
	// Whether to generate status subresource
	GenerateStatus bool
	// FieldConfig holds additional field configurations from YAML
	FieldConfig *config.Config
	// OpsConfig maps entity names to SDK operation configurations.
	// When set, conversion methods are generated on the entity's APISpec type.
	OpsConfig map[string]*config.EntityOpsConfig
	// CommonTypes holds configuration for shared types like ObjectRef.
	// When ObjectRef has an Import config, it will be imported from an external
	// package instead of being generated locally.
	CommonTypes *config.CommonTypesConfig
	// SchemaFieldOmissions maps generated schema type names to JSON field names
	// that should be omitted when emitting schema_types.go.
	SchemaFieldOmissions map[string]map[string]bool
	// DataSources maps entity names to their per-path data source configurations.
	// When set, the designated OAS-derived fields are replaced with
	// SensitiveDataSource/ConfigMapDataSource (or dedicated) structs and
	// per-entity resolvers are generated in the sdkops file.
	DataSources map[string][]config.DataSourceConfig
	// ReconcilerConfig maps entity names to reconciler generation configurations.
	// When set, reconciler wiring files are generated for the entity.
	ReconcilerConfig map[string]*config.ReconcilerConfig
	// GenerateGroupVersionInfo controls whether to generate groupversion_info.go
	// (with SchemeGroupVersion and Resource helper) instead of register.go.
	// Defaults to true.
	GenerateGroupVersionInfo bool
	// APIGroupPackagePath is the full Go import path for the generated API types package
	// (e.g. "github.com/kong/kong-operator/v2/api/konnect/v1alpha1").
	APIGroupPackagePath string
	// APIGroupPackageAlias is the import alias for the generated API types package
	// (e.g. "xkonnectv1alpha1").
	APIGroupPackageAlias string
	// Categories are kubebuilder resource categories applied to root CRD
	// types via +kubebuilder:resource:categories=...
	Categories []string
	// Validation selects OAS validations emitted on top of the default ones.
	Validation config.ValidationConfig
	// MutuallyExclusiveFields emits +kubebuilder:validation:AtMostOneOf on the
	// matched generated schema struct types.
	MutuallyExclusiveFields []config.MutuallyExclusiveFieldsConfig
	// SkipGetForUIDEntities is the set of entity names for which getForUID
	// generation should be skipped (e.g. because a hand-written implementation
	// already exists in an ops_<entity>_manual.go file).
	SkipGetForUIDEntities map[string]bool
	// ManualGetForUIDEntities is the set of entity names for which a manual
	// getForUID function already exists and should still be included in the
	// generated cross-entity dispatcher.
	ManualGetForUIDEntities map[string]bool
	// References maps entity names to their inter-CR reference configurations.
	// When set, the matching spec field is replaced with *commonv1alpha1.ObjectRef
	// and a resolved-ID status field is emitted.
	References map[string][]config.ReferenceConfig
	// Associations maps entity names to their top-level spec association fields.
	// When set, a spec-level ref-list field and its ref struct(s) are emitted and
	// the generated create/update ops call a hand-written enforcement helper.
	Associations map[string][]config.AssociationConfig
	// SourceConfig maps entity names to their Origin/Mirror source configuration.
	// When an entry has SupportsMirror true, the generator emits Source/Mirror spec
	// fields, spec-level CEL, an optional-pointer APISpec, GetSource/GetMirror
	// accessors, and a Mirror short-circuit in the generated ops.
	SourceConfig map[string]*config.SourceConfig
	// OneOfVariantNamesFromTitle is the set of generated union wrapper type
	// names for which anonymous oneOf variants (no $ref) are named after their
	// OAS `title` instead of the generic Variant1/Variant2/... fallback.
	// A titled variant whose schema has exactly one nested property is also
	// flattened onto the wrapper field directly (see buildUnionVariants),
	// avoiding a doubled JSON key like route.model.pathAliases.pathAliases.
	OneOfVariantNamesFromTitle map[string]bool
}

// Generator generates Go CRD types from parsed OpenAPI schemas.
type Generator struct {
	config            Config
	parsed            *parser.ParsedSpec
	opsCreateInfos    []*OpsCreateFileInfo
	opsUpdateInfos    []*OpsUpdateFileInfo
	opsDeleteInfos    []*OpsDeleteFileInfo
	opsGetForUIDInfos []*OpsGetForUIDFileInfo
	sdkFactoryInfos   []*SDKFactoryFileInfo
	watchInfos        []*WatchFileInfo
	// anyOfSchemaNames holds schema names whose Go type is an anyOf union struct.
	// Fields referencing these schemas must be pointers so omitempty omits zero values.
	anyOfSchemaNames map[string]bool
	// sensitiveSchemaLeaves maps schema Go type name → JSON field name → data source config
	// for leaf fields inside $ref'd schema types that become SensitiveDataSource.
	sensitiveSchemaLeaves map[string]map[string]config.DataSourceConfig
	// entityDirectSensitiveLeaves maps entity name → JSON field name → data source config
	// for leaf fields that are direct children of the entity's apiSpec (depth 1 paths).
	entityDirectSensitiveLeaves map[string]map[string]config.DataSourceConfig
	// schemaLeafValueTypes mirrors sensitiveSchemaLeaves, additionally recording
	// each leaf's resolved value type so field emission can choose between the
	// shared SensitiveDataSource type and a dedicated per-field type.
	schemaLeafValueTypes map[string]map[string]sensitiveLeafType
	// entityDirectLeafValueTypes mirrors entityDirectSensitiveLeaves, additionally
	// recording each direct apiSpec-level leaf's resolved value type.
	entityDirectLeafValueTypes map[string]map[string]sensitiveLeafType
	// sensitiveObjectFieldParents maps entity name → object field path prefix
	// (e.g. Spec.APISpec.TLS.ClientIdentity) → generated Go type name for the
	// parent struct that contains the sensitive leaf.
	sensitiveObjectFieldParents map[string]map[string]string
	// sensitiveLeafSelectors maps entity name → config path → pre-computed
	// DataSourceForTemplate data (including slice/union-aware Go selectors).
	// A path maps to more than one entry when it fans out across a "*" wildcard
	// union (one entry per matching variant).
	sensitiveLeafSelectors map[string]map[string][]DataSourceForTemplate
	// ambiguousInlineTypeNames holds inline object type base names that would
	// collide with another generated package type and therefore need a parent
	// prefix when emitted.
	ambiguousInlineTypeNames map[string]bool
	// schemaTypeRefFieldsCache memoizes schemaTypeRefFields: schema Go type name →
	// leaf JSON field name → generated ref struct type name. Built once from every
	// entity's configured references via refFieldTarget.
	schemaTypeRefFieldsCache map[string]map[string]string
}

const sensitiveDataSourceTypeName = "SensitiveDataSource"

// configMapDataSourceTypeName is the shared type emitted for string leaves
// configured with a "ConfigMap" reference type.
const configMapDataSourceTypeName = "ConfigMapDataSource"

// sensitiveLeafType records the resolved value type for a single secret
// reference leaf. ValueGoType "string" means the leaf keeps using the shared
// SensitiveDataSource type; any other value means DedicatedTypeName is the
// generated per-field union type name to use instead.
type sensitiveLeafType struct {
	ValueGoType       string
	DedicatedTypeName string
	// ConfigMap is true when the leaf is sourced from a ConfigMap and uses the
	// shared ConfigMapDataSource type.
	ConfigMap bool
}

// NewGenerator creates a new generator.
func NewGenerator(config Config) *Generator {
	return &Generator{config: config}
}

// OpsCreateInfos returns metadata for every create op file emitted by the most
// recent Generate call. Callers (e.g. the Runner) use it to assemble a single
// cross-group ops dispatcher after all group-versions have been generated.
func (g *Generator) OpsCreateInfos() []*OpsCreateFileInfo {
	return g.opsCreateInfos
}

// OpsUpdateInfos returns metadata for every update op file emitted by the most
// recent Generate call. Callers (e.g. the Runner) use it to assemble the
// cross-group update dispatcher after all group-versions have been generated.
func (g *Generator) OpsUpdateInfos() []*OpsUpdateFileInfo {
	return g.opsUpdateInfos
}

// OpsDeleteInfos returns metadata for every delete op file emitted by the most
// recent Generate call. Callers (e.g. the Runner) use it to assemble the
// cross-group delete dispatcher after all group-versions have been generated.
func (g *Generator) OpsDeleteInfos() []*OpsDeleteFileInfo {
	return g.opsDeleteInfos
}

// OpsGetForUIDInfos returns metadata for every getForUID op file emitted by
// the most recent Generate call. Callers (e.g. the Runner) use it to assemble
// the cross-group getForUID dispatcher after all group-versions have been
// generated.
func (g *Generator) OpsGetForUIDInfos() []*OpsGetForUIDFileInfo {
	return g.opsGetForUIDInfos
}

// SDKFactoryInfos returns metadata for every entity emitted by the most recent
// Generate call that has SDK factory config. Callers (e.g. the Runner) use it
// to assemble the cross-group SDK factory file after all group-versions have
// been generated.
func (g *Generator) SDKFactoryInfos() []*SDKFactoryFileInfo {
	return g.sdkFactoryInfos
}

// WatchInfos returns metadata for every reconciler entity emitted by the most
// recent Generate call. Callers (e.g. the Runner) use it to assemble the
// cross-group watch dispatcher after all group-versions have been generated.
func (g *Generator) WatchInfos() []*WatchFileInfo {
	return g.watchInfos
}

// GeneratedFile represents a generated Go file.
type GeneratedFile struct {
	Name    string
	Content string
	// RelativeDir, when set, specifies the output directory relative to the
	// project root instead of the default API types directory.
	RelativeDir string
}

type konnectLabelsField struct {
	FieldName string
	FieldType string
	ValueType string
}

const (
	defaultKonnectStatusPackage = "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	defaultKonnectStatusAlias   = "konnectv1alpha2"
	defaultKonnectStatusType    = "KonnectEntityStatus"

	// defaultSyncStatusPackage holds configurationv1alpha1.SyncStatus, the
	// status field that persists the Konnect sync state of an entity whose
	// generated update opts into ops.skipUnchangedUpdates.
	defaultSyncStatusPackage = "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	defaultSyncStatusAlias   = "configurationv1alpha1"
	defaultSyncStatusType    = "SyncStatus"
)

// syncStatusImport returns the import of the package that holds SyncStatus,
// or nil when the generated API package is that package itself.
func (g *Generator) syncStatusImport() *config.ImportConfig {
	if g.config.APIGroupPackagePath == defaultSyncStatusPackage {
		return nil
	}
	return &config.ImportConfig{
		Path:  defaultSyncStatusPackage,
		Alias: defaultSyncStatusAlias,
	}
}

// syncStatusTypeName returns the qualified name of SyncStatus in the generated
// API package.
func (g *Generator) syncStatusTypeName() string {
	if g.config.APIGroupPackagePath == defaultSyncStatusPackage {
		return defaultSyncStatusType
	}
	return defaultSyncStatusAlias + "." + defaultSyncStatusType
}

// hasSecretRefs returns true if the entity has at least one configured
// data source of type Secret.
func (g *Generator) hasSecretRefs(entityName string) bool {
	return hasReferenceOfType(g.config.DataSources[entityName], false)
}

// hasConfigMapRefs returns true if the entity has at least one configured
// data source of type ConfigMap.
func (g *Generator) hasConfigMapRefs(entityName string) bool {
	return hasReferenceOfType(g.config.DataSources[entityName], true)
}

// hasAnySecretRefs returns true if any entity in the config has
// data sources of type Secret.
func (g *Generator) hasAnySecretRefs() bool {
	for entityName := range g.config.DataSources {
		if g.hasSecretRefs(entityName) {
			return true
		}
	}
	return false
}

// hasAnyConfigMapRefs returns true if any entity in the config has
// data sources of type ConfigMap.
func (g *Generator) hasAnyConfigMapRefs() bool {
	for entityName := range g.config.DataSources {
		if g.hasConfigMapRefs(entityName) {
			return true
		}
	}
	return false
}

func hasReferenceOfType(refs []config.DataSourceConfig, configMap bool) bool {
	for _, ref := range refs {
		if ref.IsConfigMap() == configMap {
			return true
		}
	}
	return false
}

// entitySupportsMirror reports whether the entity opted into Origin+Mirror via
// source.supportsMirror in the config.
func (g *Generator) entitySupportsMirror(entityName string) bool {
	sc, ok := g.config.SourceConfig[entityName]
	return ok && sc != nil && sc.SupportsMirror
}

// entitySkipsUnchangedUpdates reports whether the entity opted into
// ops.skipUnchangedUpdates, so its sync state is persisted in status.sync.
func (g *Generator) entitySkipsUnchangedUpdates(entityName string) bool {
	oc := g.config.OpsConfig[entityName]
	return oc != nil && oc.SkipUnchangedUpdates
}

// entitySyncPayloadSecretBearing reports whether the payload sent to Konnect
// for the entity can carry data read from a Kubernetes Secret. The generator
// classifies the entity from its dataSources entries.
func (g *Generator) entitySyncPayloadSecretBearing(entityName string) bool {
	return g.hasSecretRefs(entityName)
}

// buildSensitiveLeaves pre-computes per-schema and per-entity maps of sensitive
// leaf fields so writeSchemaTypeField and generateCRDType can substitute the
// correct SensitiveDataSource type for the right fields.
func (g *Generator) buildSensitiveLeaves(parsed *parser.ParsedSpec) error {
	g.ensureInlineTypeNames(parsed)
	g.sensitiveSchemaLeaves = make(map[string]map[string]config.DataSourceConfig)
	g.entityDirectSensitiveLeaves = make(map[string]map[string]config.DataSourceConfig)
	g.sensitiveObjectFieldParents = make(map[string]map[string]string)
	g.sensitiveLeafSelectors = make(map[string]map[string][]DataSourceForTemplate)
	g.schemaLeafValueTypes = make(map[string]map[string]sensitiveLeafType)
	g.entityDirectLeafValueTypes = make(map[string]map[string]sensitiveLeafType)

	for entityName, refs := range g.config.DataSources {
		for _, ref := range refs {
			remainder := strings.TrimPrefix(ref.Path, "spec.apiSpec.")
			segments := strings.Split(remainder, ".")

			if len(segments) == 1 {
				// Direct apiSpec field (e.g. "certificate")
				if g.entityDirectSensitiveLeaves[entityName] == nil {
					g.entityDirectSensitiveLeaves[entityName] = make(map[string]config.DataSourceConfig)
				}
				g.entityDirectSensitiveLeaves[entityName][segments[0]] = ref

				// Best-effort: resolve the field's value type when the entity
				// schema is available. When it isn't (e.g. a test fixture that
				// doesn't register a RequestBodies entry matching entityName),
				// fall back to "string" — the pre-existing behavior — rather
				// than failing generation.
				valueGoType := "string"
				var targetProp *parser.Property
				if entitySchema := findEntitySchema(parsed, entityName); entitySchema != nil {
					targetProp = findPropertyByJSONName(entitySchema.Properties, segments[0])
				}
				if targetProp != nil {
					var err error
					valueGoType, err = g.sensitiveLeafValueType(targetProp, ref.Path, parsed.Schemas)
					if err != nil {
						return err
					}
				}
				leafGoField := goFieldName(segments[0])
				if targetProp != nil {
					leafGoField = goFieldName(targetProp.Name)
				}
				if err := validateConfigMapLeaf(ref, valueGoType, false); err != nil {
					return err
				}
				leafType := g.recordSensitiveLeafSelector(entityName, ref, selectorAccumulator{}, leafGoField, valueGoType)
				if g.entityDirectLeafValueTypes[entityName] == nil {
					g.entityDirectLeafValueTypes[entityName] = make(map[string]sensitiveLeafType)
				}
				g.entityDirectLeafValueTypes[entityName][segments[0]] = leafType
				continue
			}

			// Nested field — walk entity schema to find the containing schema type
			entitySchema := findEntitySchema(parsed, entityName)
			if entitySchema == nil {
				return fmt.Errorf("entity %q: schema not found for dataSources path %q", entityName, ref.Path)
			}
			if err := g.walkSensitiveLeafPath(entityName, entityName+"APISpec", "Spec.APISpec", entitySchema, segments, ref, parsed.Schemas, selectorAccumulator{}); err != nil {
				return fmt.Errorf("entity %q path %q: %w", entityName, ref.Path, err)
			}
		}
	}
	return nil
}

// walkSensitiveLeafPath walks the OAS schema tree to find the schema type that
// contains the leaf field, then records it in g.sensitiveSchemaLeaves.
// schemaGoTypeName is the Go type name of the current schema level.
// acc accumulates the Go selector parts encountered during descent.
func (g *Generator) walkSensitiveLeafPath(
	entityName string,
	schemaGoTypeName string,
	objectFieldPath string,
	schema *parser.Schema,
	segments []string,
	ref config.DataSourceConfig,
	schemas map[string]*parser.Schema,
	acc selectorAccumulator,
) error {
	targetJSON := segments[0]

	// Handle root-level oneOf: entity schema is a discriminated union with no direct
	// properties — variants are listed in OneOf with a discriminator mapping.
	if len(schema.Properties) == 0 && len(schema.OneOf) > 0 {
		containerGoName := entityName + "Config"
		containerObjectFieldPath := objectFieldPath + "." + containerGoName
		containerAcc := acc.withUnionContainer(containerGoName)
		if objectFieldPath != "Spec.APISpec" {
			// A union reached through a nested $ref (e.g. the portal identity
			// provider's config field): the walked field already holds the
			// union wrapper, so the variant selectors hang off it directly —
			// the walked field only gains a nil guard.
			containerObjectFieldPath = objectFieldPath
			if len(acc.parts) > 0 {
				parts := make([]selectorPart, len(acc.parts))
				copy(parts, acc.parts)
				parts[len(parts)-1].isUnionContainer = true
				containerAcc = selectorAccumulator{parts: parts}
			} else {
				containerAcc = acc
			}
		}

		// "*" fans out across every variant instead of selecting one by name — used
		// when a secret leaf lives at the same relative path in multiple (but not
		// necessarily all) variants, e.g. AIGatewayModelProvider's per-provider auth config.
		// Variants where the remaining path doesn't resolve are skipped rather than
		// failing generation, since a single wildcard path is expected to match only
		// a subset of variants.
		if targetJSON == "*" {
			matched := 0
			// Map iteration order is randomized; sort variant refs so the fan-out
			// (and therefore the generated code) is stable across runs.
			variantRefs := make([]string, 0, len(schema.DiscriminatorMapping))
			for _, variantRef := range schema.DiscriminatorMapping {
				variantRefs = append(variantRefs, variantRef)
			}
			sort.Strings(variantRefs)
			for _, variantRef := range variantRefs {
				if err := g.walkOneOfVariant(entityName, containerObjectFieldPath, schema.OneOf, variantRef, segments, ref, schemas, containerAcc); err == nil {
					matched++
				}
			}
			if matched == 0 {
				return fmt.Errorf("wildcard path %q matched no variant of schema %q", ref.Path, schemaGoTypeName)
			}
			return nil
		}
		// Discriminator mapping keys are OAS snake_case; path segments are camelCase.
		// Match by converting each key via jsonName().
		variantRef := ""
		for k, v := range schema.DiscriminatorMapping {
			if jsonName(k) == targetJSON || k == targetJSON {
				variantRef = v
				break
			}
		}
		// Unions without an OAS discriminator derive their variant values from
		// the member names (uniqueUnionDiscriminatorValues, e.g.
		// CreateOIDCIdentityProviderConfig → oidc); match the segment against
		// those so a dataSources path can reach into such a union.
		if variantRef == "" && len(schema.OneOf) > 0 {
			rawNames := make([]string, 0, len(schema.OneOf))
			for _, v := range schema.OneOf {
				name := v.Name
				if v.RefName != "" {
					name = v.RefName
				}
				rawNames = append(rawNames, name)
			}
			for i, dv := range uniqueUnionDiscriminatorValues(rawNames) {
				if jsonName(dv) == targetJSON || dv == targetJSON {
					if v := schema.OneOf[i]; v.RefName != "" {
						variantRef = v.RefName
						break
					}
				}
			}
		}
		if variantRef == "" {
			return fmt.Errorf("variant %q not found in discriminator mapping of schema %q", targetJSON, schemaGoTypeName)
		}
		return g.walkOneOfVariant(entityName, containerObjectFieldPath, schema.OneOf, variantRef, segments, ref, schemas, containerAcc)
	}

	// Strip optional array marker from the segment name.
	lookupJSON := targetJSON
	isArraySegment := strings.HasSuffix(targetJSON, "[]")
	if isArraySegment {
		lookupJSON = targetJSON[:len(targetJSON)-2]
	}

	// Find the property matching the first segment.
	var targetProp *parser.Property
	for i, prop := range schema.Properties {
		if jsonName(prop.Name) == lookupJSON || prop.Name == lookupJSON {
			targetProp = schema.Properties[i]
			break
		}
	}
	if targetProp == nil {
		return fmt.Errorf("field %q not found in schema %q", lookupJSON, schemaGoTypeName)
	}

	// Array descent: step into array items before the remaining path segments.
	if isArraySegment {
		if targetProp.Type != "array" || targetProp.Items == nil {
			return fmt.Errorf("field %q in schema %q is not an array type", lookupJSON, schemaGoTypeName)
		}
		if len(segments) == 1 {
			return fmt.Errorf("array field %q cannot be a data source leaf", lookupJSON)
		}
		nextObjectFieldPath := objectFieldPath + "." + goFieldName(targetProp.Name)
		newAcc := acc.withSlice(goFieldName(targetProp.Name))
		if targetProp.Items.RefName != "" {
			itemSchema := schemas[targetProp.Items.RefName]
			if itemSchema == nil {
				return fmt.Errorf("schema %q not found for array items of %q", targetProp.Items.RefName, lookupJSON)
			}
			return g.walkSensitiveLeafPath(entityName, fixInitialisms(targetProp.Items.RefName), nextObjectFieldPath, itemSchema, segments[1:], ref, schemas, newAcc)
		}
		if len(targetProp.Items.Properties) > 0 {
			inlineSchema := &parser.Schema{Properties: targetProp.Items.Properties}
			inlineTypeName := g.inlineTypeName(entityName, schemaGoTypeName, targetProp.Name)
			return g.walkSensitiveLeafPath(entityName, inlineTypeName, nextObjectFieldPath, inlineSchema, segments[1:], ref, schemas, newAcc)
		}
		return fmt.Errorf("cannot navigate through array items of %q in schema %q", lookupJSON, schemaGoTypeName)
	}

	// Mid-path discriminated union on this property (e.g. a provider's "auth"
	// field with basic|aws|azure|gcp variants). The next path segment selects
	// the variant by discriminator value.
	if len(targetProp.OneOf) > 0 && len(targetProp.DiscriminatorMapping) > 0 {
		if len(segments) < 2 {
			return fmt.Errorf("field %q in schema %q is a union and cannot be a data source leaf directly", lookupJSON, schemaGoTypeName)
		}
		variantSegment := segments[1]
		variantRef, ok := targetProp.DiscriminatorMapping[variantSegment]
		if !ok {
			return fmt.Errorf("variant %q not found in discriminator mapping of field %q in schema %q", variantSegment, lookupJSON, schemaGoTypeName)
		}
		unionFieldGoName := goFieldName(targetProp.Name)
		unionObjectFieldPath := objectFieldPath + "." + unionFieldGoName
		unionAcc := acc.withUnionContainer(unionFieldGoName)
		return g.walkOneOfVariant(entityName, unionObjectFieldPath, targetProp.OneOf, variantRef, segments[1:], ref, schemas, unionAcc)
	}

	if len(segments) == 1 {
		// Leaf — record against the containing schema.
		if g.sensitiveSchemaLeaves[schemaGoTypeName] == nil {
			g.sensitiveSchemaLeaves[schemaGoTypeName] = make(map[string]config.DataSourceConfig)
		}
		g.sensitiveSchemaLeaves[schemaGoTypeName][lookupJSON] = ref
		if objectFieldPath != "Spec.APISpec" {
			if g.sensitiveObjectFieldParents[entityName] == nil {
				g.sensitiveObjectFieldParents[entityName] = make(map[string]string)
			}
			g.sensitiveObjectFieldParents[entityName][objectFieldPath] = schemaGoTypeName
		}
		valueGoType, err := g.sensitiveLeafValueType(targetProp, ref.Path, schemas)
		if err != nil {
			return err
		}
		// Record the structured selector for template generation.
		leafGoField := goFieldName(targetProp.Name)
		effectiveAcc, effectiveLeafGoField, effectiveValueGoType := acc, leafGoField, valueGoType
		if err := validateConfigMapLeaf(ref, valueGoType, isScalarArraySensitiveLeaf(targetProp)); err != nil {
			return err
		}
		if isScalarArraySensitiveLeaf(targetProp) {
			// The leaf itself is an array of secrets (e.g. "clientSecret: []string"):
			// each element IS the SensitiveDataSource, so there's no per-element
			// leaf field to select — record the array field itself as the slice.
			// Array-of-secrets is only supported for the shared (string) type;
			// dedicated non-string per-field types don't extend to this shape.
			effectiveAcc, effectiveLeafGoField, effectiveValueGoType = acc.withSlice(leafGoField), "", "string"
		}
		leafType := g.recordSensitiveLeafSelector(entityName, ref, effectiveAcc, effectiveLeafGoField, effectiveValueGoType)
		if g.schemaLeafValueTypes[schemaGoTypeName] == nil {
			g.schemaLeafValueTypes[schemaGoTypeName] = make(map[string]sensitiveLeafType)
		}
		g.schemaLeafValueTypes[schemaGoTypeName][lookupJSON] = leafType
		return nil
	}

	nextObjectFieldPath := objectFieldPath + "." + goFieldName(targetProp.Name)
	newAcc := acc.withField(goFieldName(targetProp.Name))

	// Navigate deeper.
	if targetProp.RefName != "" && !targetProp.IsReference {
		refSchema := schemas[targetProp.RefName]
		if refSchema == nil {
			return fmt.Errorf("schema %q not found", targetProp.RefName)
		}
		return g.walkSensitiveLeafPath(entityName, fixInitialisms(targetProp.RefName), nextObjectFieldPath, refSchema, segments[1:], ref, schemas, newAcc)
	}

	if len(targetProp.Properties) > 0 {
		// Inline object — type name follows the generated inline type naming rule.
		inlineSchema := &parser.Schema{Properties: targetProp.Properties}
		inlineTypeName := g.inlineTypeName(entityName, schemaGoTypeName, targetProp.Name)
		return g.walkSensitiveLeafPath(entityName, inlineTypeName, nextObjectFieldPath, inlineSchema, segments[1:], ref, schemas, newAcc)
	}

	return fmt.Errorf("cannot navigate through non-ref, non-inline field %q", lookupJSON)
}

// walkOneOfVariant resolves one variant of a discriminated union (root-level or
// mid-path) identified by variantRef: it derives the variant's Go field name
// from its sibling ref names, then continues walking the remaining path
// (segments[1:]) into the variant's schema. objectFieldPath and acc must
// already include the union container's own selector/guard (the field holding
// the union itself); this only appends the variant's selector/guard.
func (g *Generator) walkOneOfVariant(
	entityName string,
	objectFieldPath string,
	variants []*parser.Property,
	variantRef string,
	segments []string,
	ref config.DataSourceConfig,
	schemas map[string]*parser.Schema,
	acc selectorAccumulator,
) error {
	variantSchema := schemas[variantRef]
	if variantSchema == nil {
		return fmt.Errorf("schema %q not found for variant %q", variantRef, variantRef)
	}
	rawRefNames := make([]string, 0, len(variants))
	for _, v := range variants {
		if v.RefName != "" {
			rawRefNames = append(rawRefNames, v.RefName)
		}
	}
	cleanFieldNames := extractVariantNames(rawRefNames)
	variantGoField := ""
	for i, refName := range rawRefNames {
		if refName == variantRef {
			variantGoField = fixInitialisms(cleanFieldNames[i])
			break
		}
	}
	if variantGoField == "" {
		return fmt.Errorf("Go field name not found for variant %q", variantRef)
	}
	nextObjectFieldPath := objectFieldPath + "." + variantGoField
	newAcc := acc.withUnionVariant(variantGoField)
	return g.walkSensitiveLeafPath(entityName, fixInitialisms(variantRef), nextObjectFieldPath, variantSchema, segments[1:], ref, schemas, newAcc)
}

// recordSensitiveLeafSelector appends a selector for the given config path. A
// single path can resolve to multiple selectors when it fans out across a "*"
// wildcard union (one selector per matching variant).
//
// valueGoType is the Go type the leaf resolves to (as computed by
// sensitiveLeafValueType). When it isn't "string", buildTemplate derives a
// dedicated per-field union type name from the entity name and the leaf's Go
// selector; string leaves keep using the shared SensitiveDataSource type as
// before. The returned sensitiveLeafType is recorded by the caller into
// schemaLeafValueTypes/entityDirectLeafValueTypes, which is what
// writeDedicatedSensitiveTypesForSchema/Entity later read to emit the
// dedicated struct definitions.
func (g *Generator) recordSensitiveLeafSelector(entityName string, ref config.DataSourceConfig, acc selectorAccumulator, leafGoField, valueGoType string) sensitiveLeafType {
	path := ref.Path
	if g.sensitiveLeafSelectors == nil {
		g.sensitiveLeafSelectors = make(map[string]map[string][]DataSourceForTemplate)
	}
	if g.sensitiveLeafSelectors[entityName] == nil {
		g.sensitiveLeafSelectors[entityName] = make(map[string][]DataSourceForTemplate)
	}
	tmpl := acc.buildTemplate(entityName, path, leafGoField, valueGoType)
	tmpl.IsConfigMap = ref.IsConfigMap()
	g.sensitiveLeafSelectors[entityName][path] = append(g.sensitiveLeafSelectors[entityName][path], tmpl)
	return sensitiveLeafType{ValueGoType: tmpl.ValueGoType, DedicatedTypeName: tmpl.DedicatedTypeName, ConfigMap: tmpl.IsConfigMap}
}

// validateConfigMapLeaf rejects "ConfigMap" references on leaves that the
// shared ConfigMapDataSource (a single string value) cannot represent.
func validateConfigMapLeaf(ref config.DataSourceConfig, valueGoType string, scalarArray bool) error {
	if !ref.IsConfigMap() {
		return nil
	}
	if scalarArray {
		return fmt.Errorf("dataSources path %q: array leaves are not supported for type %q", ref.Path, config.DataSourceTypeConfigMap)
	}
	if valueGoType != "string" {
		return fmt.Errorf("dataSources path %q: only string leaves are supported for type %q, got %q", ref.Path, config.DataSourceTypeConfigMap, valueGoType)
	}
	return nil
}

// sensitiveLeafValueType resolves the Go type that should back a secret
// reference leaf's inline Value. It returns an error when the leaf has no
// single-value shape (a oneOf union, or an object with nested properties,
// inline or via $ref) since those can't unambiguously round-trip through an
// inline-vs-secretRef wrapper.
func (g *Generator) sensitiveLeafValueType(prop *parser.Property, path string, schemas map[string]*parser.Schema) (string, error) {
	if len(prop.OneOf) > 0 {
		return "", fmt.Errorf("dataSources path %q: field is a union and cannot be a data source leaf", path)
	}
	if len(prop.Properties) > 0 {
		return "", fmt.Errorf("dataSources path %q: field is an object with nested properties and cannot be a data source leaf", path)
	}
	if prop.RefName != "" && !prop.IsReference {
		refSchema := schemas[prop.RefName]
		if refSchema == nil {
			return "", fmt.Errorf("dataSources path %q: schema %q not found", path, prop.RefName)
		}
		if len(refSchema.Properties) > 0 || len(refSchema.OneOf) > 0 {
			return "", fmt.Errorf("dataSources path %q: field references schema %q which is a struct/union and cannot be a data source leaf", path, prop.RefName)
		}
		// The $ref points at a plain scalar-aliased schema (e.g. a named string
		// type). Resolve through to its underlying Go type instead of using
		// g.goType(prop), which would otherwise return the alias's own type
		// name (e.g. "GatewaySecret") — indistinguishable from a genuine struct.
		return schemaToGoType(refSchema), nil
	}
	return strings.TrimPrefix(g.goType(prop), "*"), nil
}

// findPropertyByJSONName returns the property among props whose JSON name
// (or raw name) matches jsonFieldName, or nil if none matches.
func findPropertyByJSONName(props []*parser.Property, jsonFieldName string) *parser.Property {
	for _, prop := range props {
		if jsonName(prop.Name) == jsonFieldName || prop.Name == jsonFieldName {
			return prop
		}
	}
	return nil
}

// findEntitySchema finds the request body schema for the given entity name.
func findEntitySchema(parsed *parser.ParsedSpec, entityName string) *parser.Schema {
	if parsed == nil {
		return nil
	}
	for name, schema := range parsed.RequestBodies {
		if parser.GetEntityNameFromType(name) == entityName {
			return schema
		}
	}
	return nil
}

// findAPISpecProperty returns entityName's direct top-level apiSpec property
// named jsonFieldName, or nil if there's no such property. Only meaningful
// for non-root-union entities, since a root-union entity's own top-level
// properties are never referenced directly (see templateReferences).
func findAPISpecProperty(parsed *parser.ParsedSpec, entityName, jsonFieldName string) *parser.Property {
	schema := findEntitySchema(parsed, entityName)
	if schema == nil {
		return nil
	}
	for _, p := range schema.Properties {
		if jsonName(p.Name) == jsonFieldName {
			return p
		}
	}
	return nil
}

// isSchemaFieldSensitiveLeaf returns true if the given JSON field name within
// the given schema Go type name is a configured sensitive leaf.
func (g *Generator) isSchemaFieldSensitiveLeaf(schemaGoTypeName, jsonFieldName string) bool {
	leaves, ok := g.sensitiveSchemaLeaves[schemaGoTypeName]
	if !ok {
		return false
	}
	_, found := leaves[jsonFieldName]
	return found
}

// isEntityAPISpecFieldSensitiveLeaf returns true if the given JSON field name
// is a direct apiSpec-level sensitive leaf for the given entity.
func (g *Generator) isEntityAPISpecFieldSensitiveLeaf(entityName, jsonFieldName string) bool {
	return g.entityAPISpecSensitiveLeaf(entityName, jsonFieldName)
}

// isScalarArraySensitiveLeaf returns true if prop is an array whose items are
// scalars (not objects or $refs) — the OAS shape of a field like
// "clientSecret: []string" where each element is itself a sensitive value.
// This is distinct from the mid-path "field[]" array-of-objects case, which
// steps into a per-element leaf instead of treating the element itself as
// the secret.
func isScalarArraySensitiveLeaf(prop *parser.Property) bool {
	return prop.Type == "array" && prop.Items != nil &&
		prop.Items.RefName == "" && len(prop.Items.Properties) == 0
}

// schemaFieldSensitiveType returns the resolved value type for a sensitive
// leaf field within the given schema Go type name, and whether one was found.
func (g *Generator) schemaFieldSensitiveType(schemaGoTypeName, jsonFieldName string) (sensitiveLeafType, bool) {
	leaves, ok := g.schemaLeafValueTypes[schemaGoTypeName]
	if !ok {
		return sensitiveLeafType{}, false
	}
	lt, found := leaves[jsonFieldName]
	return lt, found
}

// entityAPISpecFieldSensitiveType returns the resolved value type for a
// direct apiSpec-level sensitive leaf field, and whether one was found.
func (g *Generator) entityAPISpecFieldSensitiveType(entityName, jsonFieldName string) (sensitiveLeafType, bool) {
	leaves, ok := g.entityDirectLeafValueTypes[entityName]
	if !ok {
		return sensitiveLeafType{}, false
	}
	lt, found := leaves[jsonFieldName]
	return lt, found
}

// sensitiveGoTypeName returns the Go type name to emit for a sensitive leaf:
// the shared ConfigMapDataSource for ConfigMap-sourced leaves, the shared
// SensitiveDataSource for string-valued leaves, or the dedicated per-field
// type name otherwise.
func (lt sensitiveLeafType) sensitiveGoTypeName() string {
	if lt.ConfigMap {
		return configMapDataSourceTypeName
	}
	if lt.DedicatedTypeName != "" {
		return lt.DedicatedTypeName
	}
	return sensitiveDataSourceTypeName
}

// isSensitiveMatchField returns true if the given getForUID objectField path
// (e.g. "Spec.APISpec.Certificate") resolves to a SensitiveDataSource leaf
// for the given entity: the generated lookup cannot resolve such a field, so
// it is rejected as a match field.
func (g *Generator) isSensitiveMatchField(entityName, objectField string) bool {
	_, ok := g.sensitiveMatchFieldValueType(entityName, objectField)
	return ok
}

// sensitiveMatchFieldValueType returns the resolved value type for a getForUID
// objectField path (e.g. "Spec.APISpec.Certificate") when it resolves to a
// secret reference leaf, and whether one was found.
func (g *Generator) sensitiveMatchFieldValueType(entityName, objectField string) (string, bool) {
	// Strip "Spec.APISpec." prefix and convert last segment to JSON name.
	const prefix = "Spec.APISpec."
	if !strings.HasPrefix(objectField, prefix) {
		return "", false
	}
	remainder := strings.TrimPrefix(objectField, prefix)
	segments := strings.Split(remainder, ".")
	if len(segments) == 1 {
		lt, ok := g.entityAPISpecFieldSensitiveType(entityName, jsonName(segments[0]))
		return lt.ValueGoType, ok
	}
	// Nested: last segment is the leaf field; parent is a schema type.
	// Prefer the parent type recorded while walking secret-reference paths so
	// qualified inline type names resolve correctly.
	parentPath := prefix + strings.Join(segments[:len(segments)-1], ".")
	parentGoType := ""
	if parents, ok := g.sensitiveObjectFieldParents[entityName]; ok {
		parentGoType = parents[parentPath]
	}
	if parentGoType == "" {
		parentGoType = goFieldName(segments[len(segments)-2])
	}
	leafJSON := jsonName(segments[len(segments)-1])
	lt, ok := g.schemaFieldSensitiveType(parentGoType, leafJSON)
	return lt.ValueGoType, ok
}

func (g *Generator) ensureInlineTypeNames(parsed *parser.ParsedSpec) {
	if g.ambiguousInlineTypeNames != nil {
		return
	}

	counts := make(map[string]int)
	record := func(name string) {
		if name == "" {
			return
		}
		counts[name]++
	}

	for name := range parsed.RequestBodies {
		record(parser.GetEntityNameFromType(name))
	}
	for name := range parsed.Schemas {
		record(fixInitialisms(name))
	}

	var visitProperty func(*parser.Property)
	visitProperty = func(prop *parser.Property) {
		if prop == nil {
			return
		}

		if isInlineObjectWithProperties(prop) {
			record(goFieldName(prop.Name))
			for _, nested := range prop.Properties {
				visitProperty(nested)
			}
		} else {
			for _, nested := range prop.Properties {
				visitProperty(nested)
			}
		}

		if prop.Type == "array" && prop.Items != nil {
			if isInlineObjectWithProperties(prop.Items) {
				record(goFieldName(prop.Name))
				for _, nested := range prop.Items.Properties {
					visitProperty(nested)
				}
			} else {
				visitProperty(prop.Items)
			}
		}

		visitProperty(prop.AdditionalProperties)
		for _, variant := range prop.OneOf {
			visitProperty(variant)
		}
		for _, variant := range prop.AnyOf {
			visitProperty(variant)
		}
	}

	visitSchema := func(schema *parser.Schema) {
		if schema == nil {
			return
		}
		for _, prop := range schema.Properties {
			visitProperty(prop)
		}
		visitProperty(schema.Items)
		visitProperty(schema.AdditionalProperties)
		for _, variant := range schema.OneOf {
			visitProperty(variant)
		}
		for _, variant := range schema.AnyOf {
			visitProperty(variant)
		}
	}

	for _, schema := range parsed.RequestBodies {
		visitSchema(schema)
	}
	for _, schema := range parsed.Schemas {
		visitSchema(schema)
	}

	g.ambiguousInlineTypeNames = make(map[string]bool)
	for name, count := range counts {
		if count > 1 {
			g.ambiguousInlineTypeNames[name] = true
		}
	}
}

func inlineTypeParentName(entityName, schemaGoTypeName string) string {
	if entityName != "" && schemaGoTypeName == entityName+"APISpec" {
		return entityName
	}
	return schemaGoTypeName
}

func (g *Generator) inlineTypeName(entityName, schemaGoTypeName, propName string) string {
	baseName := goFieldName(propName)
	if g.ambiguousInlineTypeNames == nil || !g.ambiguousInlineTypeNames[baseName] {
		return baseName
	}
	return inlineTypeParentName(entityName, schemaGoTypeName) + baseName
}

// pathToGoSelector converts a dataSource path (e.g. "spec.apiSpec.tls.clientIdentity.certificate")
// into a Go field selector string (e.g. "TLS.ClientIdentity.Certificate") by stripping the
// "spec.apiSpec." prefix and applying goFieldName to each remaining segment.
func pathToGoSelector(path string) string {
	remainder := strings.TrimPrefix(path, "spec.apiSpec.")
	segments := strings.Split(remainder, ".")
	for i, seg := range segments {
		segments[i] = goFieldName(seg)
	}
	return strings.Join(segments, ".")
}

// DataSourceForTemplate holds per-path data source data rendered inside
// the sdkOpsTemplate and sdkOpsRootUnionTemplate.
type DataSourceForTemplate struct {
	// GoFieldSelector is the Go selector string relative to obj.Spec.APISpec,
	// e.g. "TLS.ClientIdentity.Certificate". Empty when IsSlice is true.
	GoFieldSelector string
	// Path is the original dot-separated config path, e.g. "spec.apiSpec.tls.clientIdentity.certificate".
	Path string
	// IsSlice is true when the secret leaf lives inside a slice field and the
	// generated code must use a for-range loop to resolve each element.
	IsSlice bool
	// PointerGuards is the list of Go selectors (relative to obj.Spec.APISpec)
	// that must be nil-checked before accessing the leaf: pointer-typed union
	// container/variant fields encountered while walking to it (e.g. an embedded
	// union field, or a discriminated variant field). Populated for both slice
	// and non-slice leaves; empty when the path passes through no such fields.
	PointerGuards []string
	// SliceParentSelector is the Go selector of the slice field relative to obj.Spec.APISpec.
	// Used only when IsSlice is true.
	SliceParentSelector string
	// SliceLeafField is the Go field name of the sensitive leaf inside each slice element.
	// Used only when IsSlice is true.
	SliceLeafField string
	// ValueGoType is the Go type of the leaf's inline value, as derived from its
	// OAS type (e.g. "string", "int", "apiextensionsv1.JSON"). "string" means the
	// leaf keeps using the shared SensitiveDataSource type.
	ValueGoType string
	// DedicatedTypeName is the generated per-field union type name to use for
	// this leaf instead of the shared SensitiveDataSource, e.g.
	// "AIGatewayPolicyConfigDataSource". Empty when ValueGoType is "string".
	DedicatedTypeName string
	// IsConfigMap is true when the leaf is a ConfigMapDataSource resolved from
	// a ConfigMap rather than a SensitiveDataSource resolved from a Secret.
	IsConfigMap bool
}

// selectorPart records one step in a Go field selector during sensitive-leaf path walking.
type selectorPart struct {
	goName           string
	isUnionContainer bool // embedded union type pointer — needs nil guard
	isUnionVariant   bool // union variant pointer field — needs nil guard
	isSlice          bool // slice/array field — needs for-range loop
}

// selectorAccumulator accumulates selectorPart entries as walkSensitiveLeafPath descends.
type selectorAccumulator struct {
	parts []selectorPart
}

func (acc selectorAccumulator) with(p selectorPart) selectorAccumulator {
	parts := make([]selectorPart, len(acc.parts)+1)
	copy(parts, acc.parts)
	parts[len(acc.parts)] = p
	return selectorAccumulator{parts: parts}
}

func (acc selectorAccumulator) withField(goName string) selectorAccumulator {
	return acc.with(selectorPart{goName: goName})
}

func (acc selectorAccumulator) withUnionContainer(goName string) selectorAccumulator {
	return acc.with(selectorPart{goName: goName, isUnionContainer: true})
}

func (acc selectorAccumulator) withUnionVariant(goName string) selectorAccumulator {
	return acc.with(selectorPart{goName: goName, isUnionVariant: true})
}

func (acc selectorAccumulator) withSlice(goName string) selectorAccumulator {
	return acc.with(selectorPart{goName: goName, isSlice: true})
}

// dedicatedSensitiveTypeName derives the generated per-field union type name
// for a non-string secret reference leaf from the entity name and its Go
// selector (dots stripped), e.g. entityName "AIGatewayPolicy" and selector
// "Config" -> "AIGatewayPolicyConfigDataSource".
func dedicatedSensitiveTypeName(entityName, selector string) string {
	return entityName + strings.ReplaceAll(selector, ".", "") + "DataSource"
}

// buildTemplate constructs a DataSourceForTemplate from the accumulated
// path parts. valueGoType is the leaf's resolved Go type ("string" reuses the
// shared SensitiveDataSource type; anything else gets a dedicated type name
// derived from entityName and the leaf's Go selector).
func (acc selectorAccumulator) buildTemplate(entityName, path, leafGoField, valueGoType string) DataSourceForTemplate {
	sliceIdx := -1
	for i, p := range acc.parts {
		if p.isSlice {
			sliceIdx = i
			break
		}
	}

	if sliceIdx < 0 {
		names := make([]string, 0, len(acc.parts)+1)
		var pointerGuards []string
		var runningPath []string
		for _, p := range acc.parts {
			names = append(names, p.goName)
			runningPath = append(runningPath, p.goName)
			if p.isUnionContainer || p.isUnionVariant {
				pointerGuards = append(pointerGuards, strings.Join(runningPath, "."))
			}
		}
		names = append(names, leafGoField)
		selector := strings.Join(names, ".")
		dedicatedTypeName := ""
		if valueGoType != "string" {
			dedicatedTypeName = dedicatedSensitiveTypeName(entityName, selector)
		}
		return DataSourceForTemplate{
			GoFieldSelector:   selector,
			Path:              path,
			PointerGuards:     pointerGuards,
			ValueGoType:       valueGoType,
			DedicatedTypeName: dedicatedTypeName,
		}
	}

	var pointerGuards []string
	var runningPath []string
	for i := range sliceIdx {
		p := acc.parts[i]
		runningPath = append(runningPath, p.goName)
		if p.isUnionContainer || p.isUnionVariant {
			pointerGuards = append(pointerGuards, strings.Join(runningPath, "."))
		}
	}

	parentParts := make([]string, sliceIdx+1)
	for i := 0; i <= sliceIdx; i++ {
		parentParts[i] = acc.parts[i].goName
	}
	sliceParentSelector := strings.Join(parentParts, ".")
	dedicatedTypeName := ""
	if valueGoType != "string" {
		dedicatedTypeName = dedicatedSensitiveTypeName(entityName, sliceParentSelector+"."+leafGoField)
	}

	return DataSourceForTemplate{
		Path:                path,
		IsSlice:             true,
		PointerGuards:       pointerGuards,
		SliceParentSelector: sliceParentSelector,
		SliceLeafField:      leafGoField,
		ValueGoType:         valueGoType,
		DedicatedTypeName:   dedicatedTypeName,
	}
}

// templateDataSources returns the list of DataSourceForTemplate for the
// given entity, ready for use inside Go text/templates. A single configured
// path can expand to more than one entry when it fans out across a "*"
// wildcard union (one entry per matching variant).
func (g *Generator) templateDataSources(entityName string) []DataSourceForTemplate {
	refs := g.config.DataSources[entityName]
	var result []DataSourceForTemplate
	for _, ref := range refs {
		if selectors, ok := g.sensitiveLeafSelectors[entityName]; ok {
			if tmpls, ok := selectors[ref.Path]; ok && len(tmpls) > 0 {
				result = append(result, tmpls...)
				continue
			}
		}
		// Defensive fallback: every configured path is expected to be recorded by
		// buildSensitiveLeaves above. Default to "string" (the pre-existing
		// behavior) so an unexpected miss here doesn't wrongly route through the
		// dedicated-type/manual-resolver path.
		result = append(result, DataSourceForTemplate{
			GoFieldSelector: pathToGoSelector(ref.Path),
			Path:            ref.Path,
			ValueGoType:     "string",
			IsConfigMap:     ref.IsConfigMap(),
		})
	}
	return result
}

// templateReferencesHaveSource reports whether refs contain at least one
// ConfigMap-sourced (configMap true) or Secret-sourced (configMap false) leaf.
func templateReferencesHaveSource(refs []DataSourceForTemplate, configMap bool) bool {
	for _, ref := range refs {
		if ref.IsConfigMap == configMap {
			return true
		}
	}
	return false
}

// dataSourcesNeedCoreV1Import reports whether any of the given data sources
// resolves to a string value — only those render the inline
// Secret/ConfigMap-fetch code path in sdkOpsAPISpec that references corev1.
// Non-string leaves resolve via a hand-written valueFromSecretRef method
// instead, which doesn't need this import in the generated file.
func dataSourcesNeedCoreV1Import(refs []DataSourceForTemplate) bool {
	for _, ref := range refs {
		if ref.ValueGoType == "" || ref.ValueGoType == "string" {
			return true
		}
	}
	return false
}

func (g *Generator) entityAPISpecSensitiveLeaf(entityName, jsonFieldName string) bool {
	leaves, ok := g.entityDirectSensitiveLeaves[entityName]
	if !ok {
		return false
	}
	_, found := leaves[jsonFieldName]
	return found
}

// Generate generates Go CRD types from parsed schemas.
func (g *Generator) Generate(parsed *parser.ParsedSpec) ([]GeneratedFile, error) {
	var files []GeneratedFile
	referencedSchemas := make(map[string]bool)
	var reconcilerEntities []string
	g.parsed = parsed
	g.ensureInlineTypeNames(parsed)

	// Add the fields of additive (InjectInto) references before anything
	// inspects the entity schemas, so they flow through the regular reference
	// machinery like any OAS-derived field.
	if err := g.addInjectIntoReferenceProperties(parsed); err != nil {
		return nil, err
	}

	// Pre-compute the set of schema names whose Go type is an anyOf union struct.
	// These need pointer treatment at field sites so omitempty omits zero values.
	g.anyOfSchemaNames = make(map[string]bool)
	for name, schema := range parsed.Schemas {
		if len(schema.AnyOf) > 0 {
			g.anyOfSchemaNames[name] = true
		}
	}

	// Pre-compute sensitive leaf maps so field emission can substitute types.
	if err := g.buildSensitiveLeaves(parsed); err != nil {
		return nil, fmt.Errorf("failed to build sensitive leaf maps: %w", err)
	}

	// Validate that every configured inter-CR reference path maps to an array
	// property in the entity's OAS schema; the field is emitted as a typed ref
	// slice, so a missing or non-array property is a config error.
	if err := g.validateReferences(parsed); err != nil {
		return nil, err
	}

	// Generate types for each request body (these are the main CRD types).
	for name, schema := range parsed.RequestBodies {
		entityName := parser.GetEntityNameFromType(name)

		entityFiles, err := g.generateEntityFiles(name, entityName, schema)
		if err != nil {
			return nil, err
		}
		files = append(files, entityFiles...)

		if g.config.ReconcilerConfig != nil {
			if _, ok := g.config.ReconcilerConfig[entityName]; ok {
				reconcilerEntities = append(reconcilerEntities, entityName)
			}
		}

		g.collectEmittedRefs(schema, referencedSchemas, entityName, entityName+"APISpec")
	}

	// Fixed-point expansion: schemas chosen for emission may themselves reference
	// further named schemas via their own properties / oneOf variants.
	worklist := make([]string, 0, len(referencedSchemas))
	for name := range referencedSchemas {
		worklist = append(worklist, name)
	}
	for len(worklist) > 0 {
		name := worklist[len(worklist)-1]
		worklist = worklist[:len(worklist)-1]
		schema, ok := parsed.Schemas[name]
		if !ok {
			continue
		}
		before := len(referencedSchemas)
		g.collectEmittedRefs(schema, referencedSchemas, "", fixInitialisms(name))
		if len(referencedSchemas) > before {
			for n := range referencedSchemas {
				worklist = append(worklist, n)
			}
		}
	}

	// These named oneOf components only host the arms of an "acls" union. The
	// arms are flattened onto the union wrapper, so no generated field uses the
	// component and it would emit as an unused map[string]string type. The
	// flattened MCP arms go too: the wrapper carries their slices directly, so
	// they would emit as structs nothing references.
	delete(referencedSchemas, "AIGatewayACLS")
	delete(referencedSchemas, "AIGatewayMCPServerACLs")
	delete(referencedSchemas, "AIGatewayMCPAllowACL")
	delete(referencedSchemas, "AIGatewayMCPDenyACL")
	delete(referencedSchemas, "AIGatewayMCPAllowWhenACL")
	delete(referencedSchemas, "AIGatewayMCPDenyWhenACL")

	reconcilerFiles, err := g.generateReconcilerEntityFiles(reconcilerEntities, parsed)
	if err != nil {
		return nil, err
	}
	files = append(files, reconcilerFiles...)

	// Build per-type cursors by walking each entity's CEL config against the
	// parsed schema tree using JSON-tag paths, so shared generated types can
	// apply user-provided markers to their nested fields.
	schemaCursors, err := g.buildSchemaCursors(parsed)
	if err != nil {
		return nil, err
	}

	sharedFiles, err := g.generateSharedFiles(parsed, referencedSchemas, schemaCursors)
	if err != nil {
		return nil, err
	}
	files = append(files, sharedFiles...)

	return files, nil
}

func (g *Generator) getSpecCursor(entityName string) *config.FieldConfig {
	if g.config.FieldConfig == nil {
		return nil
	}
	entityCfg := g.config.FieldConfig.Entities[entityName]
	if entityCfg == nil {
		return nil
	}
	root := &config.FieldConfig{Fields: entityCfg.Fields}
	return root.Sub("spec")
}

// getAPISpecCursor returns the field configuration at spec.apiSpec, if any.
func (g *Generator) getAPISpecCursor(entityName string) *config.FieldConfig {
	return g.getSpecCursor(entityName).Sub("apiSpec")
}

// buildSchemaCursors walks each entity's CEL config from the spec.apiSpec cursor
// downward through the parsed OAS schema tree, building a map from each referenced
// schema's Go type name to the *config.FieldConfig cursor at that schema level.
// The cursor is later passed to writeSchemaTypeField so KubebuilderTags can look
// up per-field custom validations. Returns an error for any CEL path that does
// not correspond to a valid JSON-tag field at the resolved schema level.
func (g *Generator) buildSchemaCursors(parsed *parser.ParsedSpec) (map[string]*config.FieldConfig, error) {
	g.ensureInlineTypeNames(parsed)
	if g.config.FieldConfig == nil {
		return nil, nil
	}
	cursors := make(map[string]*config.FieldConfig)
	origins := make(map[string]string)
	for name, schema := range parsed.RequestBodies {
		entityName := parser.GetEntityNameFromType(name)
		cursor := g.getAPISpecCursor(entityName)
		if cursor == nil {
			continue
		}
		if err := g.collectSchemaCursors(entityName, entityName+"APISpec", "spec.apiSpec", schema, cursor, parsed.Schemas, cursors, origins); err != nil {
			return nil, fmt.Errorf("entity %q: %w", entityName, err)
		}
	}
	return cursors, nil
}

// recordSchemaCursor stores the cursor for a generated shared type name and
// rejects conflicting duplicate writes from different entity/path traversals.
// Identical cursor trees are allowed so shared generated types can be reused
// safely.
func (g *Generator) recordSchemaCursor(
	typeName string,
	entityName string,
	path string,
	cursor *config.FieldConfig,
	out map[string]*config.FieldConfig,
	origins map[string]string,
) error {
	source := fmt.Sprintf("entity %q path %q", entityName, path)
	existing, ok := out[typeName]
	if !ok {
		out[typeName] = cursor
		origins[typeName] = source
		return nil
	}
	if fieldConfigsEqual(existing, cursor) {
		return nil
	}
	return fmt.Errorf(
		"schema cursor conflict for %q: %s conflicts with %s",
		typeName,
		origins[typeName],
		source,
	)
}

// fieldConfigsEqual reports whether two field-config trees are semantically
// equivalent, treating nil and recursively-empty configs as the same value.
func fieldConfigsEqual(a, b *config.FieldConfig) bool {
	if isEmptyFieldConfig(a) && isEmptyFieldConfig(b) {
		return true
	}
	return reflect.DeepEqual(a, b)
}

// isEmptyFieldConfig reports whether a field config carries no validations,
// no description, no omitZero/allowZero override and no non-empty descendants, which
// makes it equivalent to an absent cursor.
func isEmptyFieldConfig(fc *config.FieldConfig) bool {
	if fc == nil {
		return true
	}
	if len(fc.Validations) > 0 || fc.Description != "" || fc.OmitZero || fc.AllowZero {
		return false
	}
	for _, child := range fc.Fields {
		if !isEmptyFieldConfig(child) {
			return false
		}
	}
	return true
}

func optionalFieldValidations(cursor *config.FieldConfig) []string {
	return applyValidationOverrides([]string{markerOptional()}, cursor)
}

// childFieldConfig returns a deep copy of fc containing only descendant field
// configuration. Direct validations on the current field are intentionally
// dropped because they are applied at the field site, not on the nested shared
// type reached through that field.
func childFieldConfig(fc *config.FieldConfig) *config.FieldConfig {
	if fc == nil || len(fc.Fields) == 0 {
		return nil
	}

	fields := cloneFieldConfigMap(fc.Fields)
	if len(fields) == 0 {
		return nil
	}

	return &config.FieldConfig{Fields: fields}
}

func cloneFieldConfigMap(fields map[string]*config.FieldConfig) map[string]*config.FieldConfig {
	if len(fields) == 0 {
		return nil
	}

	cloned := make(map[string]*config.FieldConfig, len(fields))
	for name, fc := range fields {
		fcClone := cloneFieldConfig(fc)
		if fcClone == nil {
			continue
		}
		cloned[name] = fcClone
	}
	if len(cloned) == 0 {
		return nil
	}
	return cloned
}

func cloneFieldConfig(fc *config.FieldConfig) *config.FieldConfig {
	if fc == nil {
		return nil
	}

	clone := &config.FieldConfig{}
	if len(fc.Validations) > 0 {
		clone.Validations = append([]string(nil), fc.Validations...)
	}
	clone.Description = fc.Description
	clone.OmitZero = fc.OmitZero
	clone.AllowZero = fc.AllowZero
	if len(fc.Fields) > 0 {
		clone.Fields = cloneFieldConfigMap(fc.Fields)
	}
	if isEmptyFieldConfig(clone) {
		return nil
	}
	return clone
}

func sensitiveDataSourceSchema() *parser.Schema {
	return &parser.Schema{
		Properties: []*parser.Property{
			{Name: "type", Type: "string"},
			{Name: "value", Type: "string"},
			{Name: "secret_ref", Type: "object"},
		},
	}
}

// configMapDataSourceSchema mirrors sensitiveDataSourceSchema for the
// ConfigMapDataSource type, so CEL config cursors can address its fields.
func configMapDataSourceSchema() *parser.Schema {
	return &parser.Schema{
		Properties: []*parser.Property{
			{Name: "type", Type: "string"},
			{Name: "value", Type: "string"},
			{Name: "config_map_ref", Type: "object"},
		},
	}
}

// isConfigMapLeafAtLevel reports whether the sensitive leaf at the given
// level is sourced from a ConfigMap.
func (g *Generator) isConfigMapLeafAtLevel(entityName, schemaGoTypeName, jsonFieldName string) bool {
	var ref config.DataSourceConfig
	if schemaGoTypeName == entityName+"APISpec" {
		ref = g.entityDirectSensitiveLeaves[entityName][jsonFieldName]
	} else {
		ref = g.sensitiveSchemaLeaves[schemaGoTypeName][jsonFieldName]
	}
	return ref.IsConfigMap()
}

func (g *Generator) isSensitiveLeafAtLevel(entityName, schemaGoTypeName, jsonFieldName string) bool {
	if schemaGoTypeName == entityName+"APISpec" {
		return g.isEntityAPISpecFieldSensitiveLeaf(entityName, jsonFieldName)
	}
	return g.isSchemaFieldSensitiveLeaf(schemaGoTypeName, jsonFieldName)
}

// collectSchemaCursors recursively walks schema properties and union variants,
// recording the cursor for each referenced or inline schema type. It also
// validates that all config keys at each level correspond to real JSON-tag fields.
func (g *Generator) collectSchemaCursors(
	entityName string, //nolint:unparam
	schemaGoTypeName string,
	path string,
	schema *parser.Schema,
	cursor *config.FieldConfig,
	schemas map[string]*parser.Schema,
	out map[string]*config.FieldConfig,
	origins map[string]string,
) error {
	if err := g.validateCursorAtLevel(path, cursor, schema); err != nil {
		return err
	}

	// Walk regular properties.
	for _, prop := range schema.Properties {
		if skipProperty(prop) {
			continue
		}
		jsonTag := jsonTagForProperty(prop)
		propCursor := cursor.Sub(jsonTag)
		propPath := path + "." + jsonTag

		if g.isSensitiveLeafAtLevel(entityName, schemaGoTypeName, jsonTag) {
			if propCursor != nil && propCursor.AllowZero {
				return fmt.Errorf("CEL config path %q: _allowZero is not supported on sensitive data source fields", propPath)
			}
			sensitiveCursor := childFieldConfig(propCursor)
			if sensitiveCursor == nil {
				continue
			}
			dataSourceTypeName, dataSourceSchema := sensitiveDataSourceTypeName, sensitiveDataSourceSchema()
			if g.isConfigMapLeafAtLevel(entityName, schemaGoTypeName, jsonTag) {
				dataSourceTypeName, dataSourceSchema = configMapDataSourceTypeName, configMapDataSourceSchema()
			}
			if err := g.recordSchemaCursor(dataSourceTypeName, entityName, propPath, sensitiveCursor, out, origins); err != nil {
				return err
			}
			if err := g.collectSchemaCursors(entityName, dataSourceTypeName, propPath, dataSourceSchema, sensitiveCursor, schemas, out, origins); err != nil {
				return err
			}
			continue
		}

		switch {
		case prop.RefName != "" && !prop.IsReference:
			refSchema := schemas[prop.RefName]
			if refSchema == nil {
				continue
			}
			refCursor := childFieldConfig(propCursor)
			if refCursor == nil {
				continue
			}
			refTypeName := fixInitialisms(prop.RefName)
			if err := g.recordSchemaCursor(refTypeName, entityName, propPath, refCursor, out, origins); err != nil {
				return err
			}
			if err := g.collectSchemaCursors(entityName, refTypeName, propPath, refSchema, refCursor, schemas, out, origins); err != nil {
				return err
			}

		case isInlineObjectWithProperties(prop):
			inlineTypeName := g.inlineTypeName(entityName, schemaGoTypeName, prop.Name)
			inlineCursor := childFieldConfig(propCursor)
			if inlineCursor == nil {
				continue
			}
			if err := g.recordSchemaCursor(inlineTypeName, entityName, propPath, inlineCursor, out, origins); err != nil {
				return err
			}
			inlineSchema := &parser.Schema{Properties: prop.Properties}
			if err := g.collectSchemaCursors(entityName, inlineTypeName, propPath, inlineSchema, inlineCursor, schemas, out, origins); err != nil {
				return err
			}

		case prop.Type == "array" && prop.Items != nil && isInlineObjectWithProperties(prop.Items):
			itemCursor := childFieldConfig(propCursor)
			if itemCursor == nil {
				continue
			}
			itemTypeName := g.inlineTypeName(entityName, schemaGoTypeName, prop.Name)
			if err := g.recordSchemaCursor(itemTypeName, entityName, propPath, itemCursor, out, origins); err != nil {
				return err
			}
			itemSchema := &parser.Schema{Properties: prop.Items.Properties}
			if err := g.collectSchemaCursors(entityName, itemTypeName, propPath, itemSchema, itemCursor, schemas, out, origins); err != nil {
				return err
			}

		case prop.Type == "array" && prop.Items != nil && prop.Items.RefName != "":
			// Array is transparent to the cursor: validations address the item's fields.
			refSchema := schemas[prop.Items.RefName]
			if refSchema == nil {
				continue
			}
			itemCursor := childFieldConfig(propCursor)
			if itemCursor == nil {
				continue
			}
			itemTypeName := fixInitialisms(prop.Items.RefName)
			if err := g.recordSchemaCursor(itemTypeName, entityName, propPath, itemCursor, out, origins); err != nil {
				return err
			}
			if err := g.collectSchemaCursors(entityName, itemTypeName, propPath, refSchema, itemCursor, schemas, out, origins); err != nil {
				return err
			}

		case len(prop.OneOf) > 0:
			// Property-level discriminated union: variants are accessed via their
			// discriminator-value JSON tag under the property's own JSON tag.
			for _, variant := range g.buildUnionVariants(prop, generatedUnionTypeName(prop, entityName)) {
				variantTag := jsonName(variant.discValue)
				variantCursor := propCursor.Sub(variantTag)
				variantPath := propPath + "." + variantTag
				variantCursor = childFieldConfig(variantCursor)
				if variantCursor == nil {
					continue
				}
				variantTypeName := variant.goTypeName
				variantSchema := (*parser.Schema)(nil)
				if variant.source != nil && variant.source.RefName == "" && isInlineObjectWithProperties(variant.source) {
					variantSchema = &parser.Schema{Name: variantTypeName, Properties: variant.source.Properties}
				} else {
					for _, oneOfVariant := range prop.OneOf {
						if oneOfVariant.RefName == "" || fixInitialisms(oneOfVariant.RefName) != variantTypeName {
							continue
						}
						variantSchema = schemas[oneOfVariant.RefName]
						break
					}
				}
				if variantSchema == nil {
					continue
				}
				if err := g.recordSchemaCursor(variantTypeName, entityName, variantPath, variantCursor, out, origins); err != nil {
					return err
				}
				if err := g.collectSchemaCursors(entityName, variantTypeName, variantPath, variantSchema, variantCursor, schemas, out, origins); err != nil {
					return err
				}
			}
		}
	}

	// Handle root-level oneOf (entity is a discriminated union with inline embedding).
	// Variant fields are flattened directly under apiSpec (no intermediate key).
	if len(schema.OneOf) > 0 {
		rootProp := buildRootUnionProperty(schema)
		for _, variant := range g.buildUnionVariants(rootProp, generatedUnionTypeName(rootProp, "")) {
			variantTag := jsonName(variant.discValue)
			variantCursor := cursor.Sub(variantTag)
			variantPath := path + "." + variantTag
			variantCursor = childFieldConfig(variantCursor)
			if variantCursor == nil {
				continue
			}
			variantTypeName := variant.goTypeName
			variantSchema := (*parser.Schema)(nil)
			if variant.source != nil && variant.source.RefName == "" && isInlineObjectWithProperties(variant.source) {
				variantSchema = &parser.Schema{Name: variantTypeName, Properties: variant.source.Properties}
			} else {
				for _, oneOfVariant := range schema.OneOf {
					if oneOfVariant.RefName == "" || fixInitialisms(oneOfVariant.RefName) != variantTypeName {
						continue
					}
					variantSchema = schemas[oneOfVariant.RefName]
					break
				}
			}
			if variantSchema == nil {
				continue
			}
			if err := g.recordSchemaCursor(variantTypeName, entityName, variantPath, variantCursor, out, origins); err != nil {
				return err
			}
			if err := g.collectSchemaCursors(entityName, variantTypeName, variantPath, variantSchema, variantCursor, schemas, out, origins); err != nil {
				return err
			}
		}
	}

	return nil
}

// validateCursorAtLevel checks that every key in cursor.Fields corresponds to a
// valid JSON-tag field at the current schema level (properties or union variants).
// Returns an error naming the offending path segment so the user can fix config.yaml.
func (g *Generator) validateCursorAtLevel(path string, cursor *config.FieldConfig, schema *parser.Schema) error {
	if cursor == nil || len(cursor.Fields) == 0 {
		return nil
	}

	validTags := make(map[string]bool)
	for _, prop := range schema.Properties {
		if !skipProperty(prop) {
			validTags[jsonTagForProperty(prop)] = true
			// Property-level oneOf: variant tags are valid under the property's tag.
			// Validation at the variant level happens during the next recursion.
		}
	}
	// Root-level oneOf: variant tags are valid directly at this level.
	if len(schema.OneOf) > 0 {
		rootProp := buildRootUnionProperty(schema)
		for _, variant := range g.buildUnionVariants(rootProp, generatedUnionTypeName(rootProp, "")) {
			validTags[jsonName(variant.discValue)] = true
		}
	}

	for tag := range cursor.Fields {
		if !validTags[tag] {
			return fmt.Errorf("CEL config path %q: segment %q does not match any field", path, tag)
		}
	}
	for _, prop := range schema.Properties {
		if skipProperty(prop) {
			continue
		}
		tag := jsonTagForProperty(prop)
		if err := validateAllowZero(path+"."+tag, prop, cursor.Sub(tag)); err != nil {
			return err
		}
	}
	return nil
}

// validateAllowZero rejects _allowZero on fields where a pointer wouldn't
// express "explicit zero": required fields (the zero value is already sent),
// non-scalar fields (collections and structs have their own emptiness rules),
// references, unions and booleans (emitted as an Enabled/Disabled string enum).
func validateAllowZero(path string, prop *parser.Property, fc *config.FieldConfig) error {
	if fc == nil || !fc.AllowZero {
		return nil
	}
	if fc.OmitZero {
		return fmt.Errorf("CEL config path %q: _allowZero and _omitZero are mutually exclusive", path)
	}
	if prop.Required {
		return fmt.Errorf("CEL config path %q: _allowZero is only supported on optional fields", path)
	}
	if prop.IsReference || len(prop.OneOf) > 0 || len(prop.AnyOf) > 0 {
		return fmt.Errorf("CEL config path %q: _allowZero is only supported on string, integer and number fields", path)
	}
	switch prop.Type {
	case "string", "integer", "number":
		return nil
	default:
		return fmt.Errorf("CEL config path %q: _allowZero is only supported on string, integer and number fields, got %q", path, prop.Type)
	}
}

// generateEntityFiles produces all generated files for a single CRD entity:
// types, funcs, SDK ops, and ops create.
func (g *Generator) generateEntityFiles(name, entityName string, schema *parser.Schema) ([]GeneratedFile, error) {
	var files []GeneratedFile

	content, err := g.generateCRDType(name, schema)
	if err != nil {
		return nil, fmt.Errorf("failed to generate type for %s: %w", name, err)
	}
	files = append(files, GeneratedFile{
		Name:    commonGeneratedFilePrefix + EntityFilePrefix(entityName) + "_types.go",
		Content: content,
	})

	if testsContent := g.generateCRDTypeTests(entityName, schema); testsContent != "" {
		files = append(files, GeneratedFile{
			Name:    commonGeneratedFilePrefix + EntityFilePrefix(entityName) + "_types_test.go",
			Content: testsContent,
		})
	}

	funcsContent, err := g.generateCRDFuncs(name, schema)
	if err != nil {
		return nil, fmt.Errorf("failed to generate funcs for %s: %w", name, err)
	}
	files = append(files, GeneratedFile{
		Name:    generatedFuncsFileName(entityName),
		Content: funcsContent,
	})

	sdkOpsFiles, err := g.generateEntitySDKOpsFiles(entityName, schema)
	if err != nil {
		return nil, err
	}
	files = append(files, sdkOpsFiles...)

	opsFile, opsTestFile, err := g.generateEntityOpsFileForEntity(entityName, schema)
	if err != nil {
		return nil, err
	}
	if opsFile != nil {
		files = append(files, *opsFile)
	}
	if opsTestFile != nil {
		files = append(files, *opsTestFile)
	}

	return files, nil
}

// generateEntitySDKOpsFiles generates SDK ops conversion files for an entity
// when ops are configured.
func (g *Generator) generateEntitySDKOpsFiles(entityName string, schema *parser.Schema) ([]GeneratedFile, error) {
	if g.config.OpsConfig == nil {
		return nil, nil
	}
	opsConfig, ok := g.config.OpsConfig[entityName]
	if !ok || opsConfig == nil || len(opsConfig.Ops) == 0 {
		return nil, nil
	}

	opsContent, err := g.generateSDKOps(entityName, schema, opsConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to generate SDK ops for %s: %w", entityName, err)
	}

	opsTestContent, err := g.generateSDKOpsTest(entityName, schema, opsConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to generate SDK ops test for %s: %w", entityName, err)
	}

	prefix := commonGeneratedFilePrefix + EntityFilePrefix(entityName)
	files := []GeneratedFile{{Name: prefix + "_sdkops.go", Content: opsContent}}
	if opsTestContent != "" {
		files = append(files, GeneratedFile{Name: prefix + "_sdkops_test.go", Content: opsTestContent})
	}
	return files, nil
}

// generateEntityOpsFile generates the per-entity Konnect ops file and matching
// controller ops tests. The cross-group dispatchers are emitted separately by
// the Runner after all group-versions finish.
func (g *Generator) generateEntityOpsFileForEntity(entityName string, schema *parser.Schema) (*GeneratedFile, *GeneratedFile, error) {
	if g.config.ReconcilerConfig == nil || g.config.OpsConfig == nil {
		return nil, nil, nil
	}
	if _, hasReconciler := g.config.ReconcilerConfig[entityName]; !hasReconciler {
		return nil, nil, nil
	}
	opsConfig, ok := g.config.OpsConfig[entityName]
	if !ok || opsConfig == nil {
		return nil, nil, nil
	}

	opsResult, err := g.generateEntityOpsFile(entityName, schema, opsConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to generate ops file for %s: %w", entityName, err)
	}
	if opsResult.CreateInfo != nil {
		g.opsCreateInfos = append(g.opsCreateInfos, opsResult.CreateInfo)
	}
	if opsResult.UpdateInfo != nil {
		g.opsUpdateInfos = append(g.opsUpdateInfos, opsResult.UpdateInfo)
	}
	if opsResult.DeleteInfo != nil {
		g.opsDeleteInfos = append(g.opsDeleteInfos, opsResult.DeleteInfo)
	}
	if opsResult.GetForUIDInfo != nil {
		g.opsGetForUIDInfos = append(g.opsGetForUIDInfos, opsResult.GetForUIDInfo)
	}
	if opsResult.SDKFactoryInfo != nil {
		g.sdkFactoryInfos = append(g.sdkFactoryInfos, opsResult.SDKFactoryInfo)
	}
	return opsResult.File, opsResult.TestFile, nil
}

// generateReconcilerEntityFiles generates reconciler wiring files for all
// entities that have reconciler config.
func (g *Generator) generateReconcilerEntityFiles(reconcilerEntities []string, parsed *parser.ParsedSpec) ([]GeneratedFile, error) {
	if len(reconcilerEntities) == 0 {
		return nil, nil
	}
	sort.Strings(reconcilerEntities)
	entitySchemas := make(map[string]*parser.Schema, len(parsed.RequestBodies))
	for name, schema := range parsed.RequestBodies {
		entitySchemas[parser.GetEntityNameFromType(name)] = schema
	}
	return g.generateReconcilerFiles(reconcilerEntities, entitySchemas)
}

// generateSharedFiles generates files shared across all entities:
// groupversion_info.go, doc.go, common_types.go, reconciler condition constants,
// konnect entity persistence helpers, and schema_types.go.
func (g *Generator) generateSharedFiles(parsed *parser.ParsedSpec, referencedSchemas map[string]bool, schemaCursors map[string]*config.FieldConfig) ([]GeneratedFile, error) {
	var files []GeneratedFile

	gviGeneratedContent, err := g.generateGroupVersionInfoGenerated(parsed)
	if err != nil {
		return nil, fmt.Errorf("failed to generate zz_generated_groupversion_info file: %w", err)
	}
	files = append(files, GeneratedFile{
		Name:    "zz_generated_groupversion_info.go",
		Content: gviGeneratedContent,
	})

	if g.config.GenerateGroupVersionInfo {
		gviContent, err := g.generateGroupVersionInfo()
		if err != nil {
			return nil, fmt.Errorf("failed to generate groupversion_info file: %w", err)
		}
		files = append(files, GeneratedFile{
			Name:    "groupversion_info.go",
			Content: gviContent,
		})

		files = append(files, GeneratedFile{
			Name:    "doc.go",
			Content: g.generateDoc(),
		})
	}

	commonContent, err := g.generateCommonTypes(schemaCursors)
	if err != nil {
		return nil, fmt.Errorf("failed to generate common types: %w", err)
	}
	files = append(files, GeneratedFile{
		Name:    "zz_generated_common_types.go",
		Content: commonContent,
	})

	reconcilerConditionsFile, err := g.generateReconcilerConditions(parsed)
	if err != nil {
		return nil, fmt.Errorf("failed to generate reconciler condition constants: %w", err)
	}
	if reconcilerConditionsFile != nil {
		files = append(files, *reconcilerConditionsFile)
	}

	konnectEntityPersistenceFile, err := g.generateKonnectEntityPersistenceFile(parsed)
	if err != nil {
		return nil, fmt.Errorf("failed to generate Konnect entity persistence file: %w", err)
	}
	if konnectEntityPersistenceFile != nil {
		files = append(files, *konnectEntityPersistenceFile)
	}

	referencesContent, err := g.GenerateReferencesFile()
	if err != nil {
		return nil, fmt.Errorf("failed to generate references file: %w", err)
	}
	if referencesContent != "" {
		files = append(files, GeneratedFile{
			Name:    "zz_generated_references.go",
			Content: referencesContent,
		})
	}

	if err := g.validateMutuallyExclusiveFields(referencedSchemas, parsed); err != nil {
		return nil, err
	}

	if len(referencedSchemas) > 0 {
		files = append(files, GeneratedFile{
			Name:    "zz_generated_schema_types.go",
			Content: g.generateSchemaTypes(referencedSchemas, parsed, schemaCursors),
		})

		if testsContent := g.generateSchemaTypesTests(referencedSchemas, parsed); testsContent != "" {
			files = append(files, GeneratedFile{
				Name:    "zz_generated_schema_types_test.go",
				Content: testsContent,
			})
		}
	}

	return files, nil
}

// refTypeTemplateData is the per-ref-struct data for referencesFileTemplate.
type refTypeTemplateData struct {
	TypeName                       string
	Kinds                          []string
	SingleKind                     bool
	DefaultKind                    string
	KindsEnum                      string // "A;B"
	KindsSentence                  string // "an AIGatewayPolicy" / "an AIGatewayConsumer or AIGatewayConsumerGroup"
	ResolvesTo                     string
	SupportCrossNamespaceReference bool
	// ExtraFields is the rendered Go source of the fields carrying the
	// referenced item's other properties (see GoPathSegment.ItemExtraProps),
	// each preceded by a blank line. Empty for most ref structs.
	ExtraFields string
}

// GenerateReferencesFile emits the shared zz_generated_references.go content,
// or "" when no entity declares references.
func (g *Generator) GenerateReferencesFile() (string, error) {
	// ObjectRefField references resolve a single *commonv1alpha1.ObjectRef
	// field directly and need no generated <RefType> struct, so a ref struct
	// is skipped only when every reference producing its TypeName is an
	// ObjectRefField reference. (Config validation does not distinguish
	// shapes: an array-shaped reference and an ObjectRefField reference may
	// share a TypeName, and the array-shaped one still needs the struct.)
	// The file is still emitted whenever any references exist: the shared
	// error aliases and constants it carries are used by the generated
	// sdkops resolvers.
	objectRefFieldOnlyRefs := map[string]bool{}
	// extraFields holds each ref struct's rendered item extra fields, and
	// extraFieldsPath the reference path they were first rendered for: every
	// reference sharing a ref struct must carry the same item properties.
	extraFields, extraFieldsPath := map[string]string{}, map[string]string{}
	if g.parsed != nil {
		for _, entityName := range slices.Sorted(maps.Keys(g.config.References)) {
			if len(g.config.References[entityName]) == 0 {
				continue
			}
			for _, ref := range g.templateReferences(entityName) {
				name := ref.TypeName()
				if _, seen := objectRefFieldOnlyRefs[name]; !seen {
					objectRefFieldOnlyRefs[name] = true
				}
				if !ref.ObjectRefField {
					objectRefFieldOnlyRefs[name] = false
				}
				rendered := g.renderRefItemExtraFields(entityName, ref.ReferenceConfig)
				if firstPath, seen := extraFieldsPath[name]; seen {
					if extraFields[name] != rendered {
						return "", fmt.Errorf(
							"ref struct %s is shared by references %q and %q whose items carry different properties: give one of them a distinct refTypeName",
							name, firstPath, ref.Path,
						)
					}
					continue
				}
				extraFields[name], extraFieldsPath[name] = rendered, ref.Path
			}
		}
	}
	byName := map[string]refTypeTemplateData{}
	names := []string{}
	hasReferences := false
	for _, refs := range g.config.References {
		if len(refs) > 0 {
			hasReferences = true
		}
		for _, ref := range refs {
			name := ref.TypeName()
			if objectRefFieldOnlyRefs[name] {
				continue
			}
			if _, seen := byName[name]; seen {
				continue // dedup; config validation guarantees identical declarations
			}
			names = append(names, name)
			byName[name] = refTypeTemplateData{
				TypeName:                       name,
				Kinds:                          ref.Kinds,
				SingleKind:                     len(ref.Kinds) == 1,
				DefaultKind:                    ref.Kinds[0],
				KindsEnum:                      strings.Join(ref.Kinds, ";"),
				KindsSentence:                  kindsSentence(ref.Kinds),
				ResolvesTo:                     ref.ResolvesTo,
				SupportCrossNamespaceReference: ref.SupportCrossNamespaceReference,
				ExtraFields:                    extraFields[name],
			}
		}
	}
	if !hasReferences {
		return "", nil
	}
	sort.Strings(names) // deterministic output
	data := struct {
		PackageName string
		RefTypes    []refTypeTemplateData
	}{PackageName: g.config.APIVersion, RefTypes: make([]refTypeTemplateData, 0, len(names))}
	for _, n := range names {
		data.RefTypes = append(data.RefTypes, byName[n])
	}

	tmpl := template.Must(template.New("references").Parse(referencesFileTemplate))
	var buf strings.Builder
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// renderRefItemExtraFields renders the ref struct fields carrying the item
// extra properties of an entity's reference leaf (see
// GoPathSegment.ItemExtraProps), with the markers and doc comments of the
// matching schema type fields.
func (g *Generator) renderRefItemExtraFields(entityName string, ref config.ReferenceConfig) string {
	// Walk failures are reported by validateReferences.
	_, _, goPath, err := g.refFieldTarget(entityName, ref)
	if err != nil || len(goPath) == 0 {
		return ""
	}
	leaf := goPath[len(goPath)-1]
	var buf strings.Builder
	for _, p := range leaf.ItemExtraProps {
		buf.WriteString("\n")
		g.writeSchemaTypeField(&buf, p, fixInitialisms(leaf.ItemSchemaName), nil)
	}
	return buf.String()
}

// kindsSentence renders a human-readable enumeration of referenced kinds for
// use in generated doc comments.
func kindsSentence(kinds []string) string {
	switch len(kinds) {
	case 1:
		return "an " + kinds[0]
	default:
		return "an " + strings.Join(kinds[:len(kinds)-1], ", ") + " or " + kinds[len(kinds)-1]
	}
}

func (g *Generator) generateKonnectEntityPersistenceFile(parsed *parser.ParsedSpec) (*GeneratedFile, error) {
	if g.config.ReconcilerConfig == nil {
		return nil, nil
	}

	entityNames := make([]string, 0, len(g.config.ReconcilerConfig))
	singletonNoID := make(map[string]bool, len(g.config.ReconcilerConfig))
	for requestBodyName, schema := range parsed.RequestBodies {
		entityName := parser.GetEntityNameFromType(requestBodyName)
		if _, ok := g.config.ReconcilerConfig[entityName]; !ok {
			continue
		}
		entityNames = append(entityNames, entityName)
		singletonNoID[entityName] = isSingletonNoID(schema)
	}
	if len(entityNames) == 0 {
		return nil, nil
	}
	sort.Strings(entityNames)

	var buf strings.Builder
	fmt.Fprintf(&buf, "%s\n\npackage %s\n\n", sharedGeneratedFilePreamble, g.config.APIVersion)
	for _, entityName := range entityNames {
		fmt.Fprintf(
			&buf,
			"// PersistsKonnectID reports whether %s persists a Konnect ID in status.\n", entityName,
		)
		fmt.Fprintf(&buf, "func (*%s) PersistsKonnectID() bool {\n", entityName)
		if singletonNoID[entityName] {
			buf.WriteString("\treturn false\n")
		} else {
			buf.WriteString("\treturn true\n")
		}
		buf.WriteString("}\n\n")
	}

	formatted, err := format.Source([]byte(buf.String()))
	if err != nil {
		return nil, fmt.Errorf("failed to format generated zz_generated_konnect_entity_persistence.go: %w", err)
	}

	return &GeneratedFile{
		Name:    "zz_generated_konnect_entity_persistence.go",
		Content: string(formatted),
	}, nil
}

// collectNamedReferencedSchemas collects refs whose names will appear in
// generated Go code, skipping array-typed $ref properties that goType inlines
// as []<element> (leaving the alias unused).
func (g *Generator) collectNamedReferencedSchemas(schema *parser.Schema, refs map[string]bool) {
	for _, prop := range schema.Properties {
		g.collectNamedRefsFromProperty(prop, refs)
	}
	for _, variant := range schema.OneOf {
		g.collectNamedRefsFromProperty(variant, refs)
	}
	for _, variant := range schema.AnyOf {
		g.collectNamedRefsFromProperty(variant, refs)
	}
}

// collectNamedRefsFromProperty mirrors goType's naming decisions: array-typed
// $ref properties are inlined as []<element> so the array ref itself is not
// recorded — only its item ref (via recursion) is.
func (g *Generator) collectNamedRefsFromProperty(prop *parser.Property, refs map[string]bool) {
	g.collectRefsFromProperty(prop, refs, nil)
}

// refFieldOwner is the generated Go type a property is a field of, for
// collectRefsFromProperty to recognize the fields schemaTypeRefFields
// ref-ifies.
type refFieldOwner struct {
	// entityName is the entity whose request body is walked ("" for a
	// component schema), naming the inline types of its APISpec.
	entityName string
	// typeName is the Go type holding the property ("" when unknown).
	typeName string
	// inlineName names the property's inline object type: its own name, or
	// the array's for an array's items.
	inlineName string
}

// collectEmittedRefs collects the named schemas the generated schema types
// use: like collectNamedReferencedSchemas, except that a field
// schemaTypeRefFields ref-ifies is emitted as the ref struct, and neither a
// schemaFieldOmissions field nor the APISpec field a parentRef replaces is
// emitted, so their OAS schemas (e.g. SchemaRegistryReference and its
// by-id/by-name arms) are not walked.
// entityName is the request body's entity, "" for the component schema
// typeName.
func (g *Generator) collectEmittedRefs(schema *parser.Schema, refs map[string]bool, entityName, typeName string) {
	for _, prop := range schema.Properties {
		g.collectRefsFromProperty(prop, refs, &refFieldOwner{entityName: entityName, typeName: typeName, inlineName: prop.Name})
	}
	for _, variant := range schema.OneOf {
		g.collectRefsFromProperty(variant, refs, &refFieldOwner{entityName: entityName, inlineName: variant.Name})
	}
	for _, variant := range schema.AnyOf {
		g.collectRefsFromProperty(variant, refs, &refFieldOwner{entityName: entityName, inlineName: variant.Name})
	}
}

// collectRefsFromProperty is collectNamedRefsFromProperty, skipping the fields
// of owner, when it is set, that are not emitted from their OAS schema:
// ref-ified, omitted (schemaFieldOmissions) or replaced by a parentRef.
func (g *Generator) collectRefsFromProperty(prop *parser.Property, refs map[string]bool, owner *refFieldOwner) {
	if skipProperty(prop) {
		return
	}
	// field returns the owner of a field of prop: nil when not tracking, the
	// named schema or inline object type prop emits as otherwise.
	field := func(nested *parser.Property) *refFieldOwner {
		if owner == nil {
			return nil
		}
		c := &refFieldOwner{entityName: owner.entityName, inlineName: nested.Name}
		switch {
		case prop.RefName != "" && !prop.IsReference:
			c.entityName = ""
			c.typeName = fixInitialisms(prop.RefName)
		case isInlineObjectWithProperties(prop) && owner.typeName != "":
			c.typeName = g.inlineTypeName(owner.entityName, owner.typeName, owner.inlineName)
		}
		return c
	}
	// unknown returns the owner of a variant or value of prop, whose
	// generated owner type is not tracked.
	unknown := func(p *parser.Property) *refFieldOwner {
		if owner == nil {
			return nil
		}
		return &refFieldOwner{entityName: owner.entityName, inlineName: p.Name}
	}
	if owner != nil && owner.typeName != "" {
		if _, ok := g.schemaTypeRefFields()[owner.typeName][jsonName(prop.Name)]; ok {
			return
		}
		if g.shouldSkipSchemaProperty(owner.typeName, prop) {
			return
		}
		// The APISpec field a parentRef replaces is not emitted either.
		if rc := g.config.ReconcilerConfig[owner.entityName]; rc != nil && rc.ParentRef != nil &&
			owner.typeName == owner.entityName+"APISpec" && prop.Name == rc.ParentRef.ReplacesAPISpecField {
			return
		}
	}
	if prop.RefName != "" && !prop.IsReference {
		// goType inlines array-typed $refs as []<element>; the alias is never used.
		if prop.Type != "array" || prop.Items == nil {
			refs[prop.RefName] = true
		}
	}
	if prop.Items != nil {
		// The items are no field of prop's owner: their inline type is named
		// after the array, which owns it.
		var itemsOwner *refFieldOwner
		if owner != nil {
			itemsOwner = &refFieldOwner{entityName: owner.entityName, inlineName: owner.inlineName}
			if prop.RefName == "" && isInlineObjectWithProperties(prop.Items) {
				itemsOwner.typeName = owner.typeName
			}
		}
		g.collectRefsFromProperty(prop.Items, refs, itemsOwner)
	}
	for _, nested := range prop.Properties {
		g.collectRefsFromProperty(nested, refs, field(nested))
	}
	if prop.AdditionalProperties != nil {
		g.collectRefsFromProperty(prop.AdditionalProperties, refs, unknown(prop.AdditionalProperties))
	}
	for _, variant := range prop.OneOf {
		if variant.RefName != "" {
			refs[variant.RefName] = true
		}
		g.collectRefsFromProperty(variant, refs, unknown(variant))
	}
	for _, variant := range prop.AnyOf {
		if variant.RefName != "" {
			refs[variant.RefName] = true
		}
		g.collectRefsFromProperty(variant, refs, unknown(variant))
	}
}

func collectUnionMemberDiscriminators(parsed *parser.ParsedSpec) map[string]map[string]struct{} {
	unionMemberDiscriminators := make(map[string]map[string]struct{})
	if parsed == nil || parsed.RequestBodies == nil && parsed.Schemas == nil {
		return unionMemberDiscriminators
	}

	for _, schema := range parsed.RequestBodies {
		collectSchemaUnionMemberDiscriminators(schema, unionMemberDiscriminators)
	}
	for _, schema := range parsed.Schemas {
		collectSchemaUnionMemberDiscriminators(schema, unionMemberDiscriminators)
	}

	return unionMemberDiscriminators
}

func collectSchemaUnionMemberDiscriminators(schema *parser.Schema, unionMemberDiscriminators map[string]map[string]struct{}) {
	if schema == nil {
		return
	}

	addUnionMemberDiscriminators(schema.Discriminator, schema.OneOf, unionMemberDiscriminators)
	addUnionMemberDiscriminators(schema.Discriminator, schema.AnyOf, unionMemberDiscriminators)

	for _, prop := range schema.Properties {
		collectPropertyUnionMemberDiscriminators(prop, unionMemberDiscriminators)
	}
	collectPropertyUnionMemberDiscriminators(schema.Items, unionMemberDiscriminators)
	collectPropertyUnionMemberDiscriminators(schema.AdditionalProperties, unionMemberDiscriminators)
}

func collectPropertyUnionMemberDiscriminators(prop *parser.Property, unionMemberDiscriminators map[string]map[string]struct{}) {
	if prop == nil {
		return
	}

	addUnionMemberDiscriminators(prop.Discriminator, prop.OneOf, unionMemberDiscriminators)
	addUnionMemberDiscriminators(prop.Discriminator, prop.AnyOf, unionMemberDiscriminators)

	for _, nested := range prop.Properties {
		collectPropertyUnionMemberDiscriminators(nested, unionMemberDiscriminators)
	}
	collectPropertyUnionMemberDiscriminators(prop.Items, unionMemberDiscriminators)
	collectPropertyUnionMemberDiscriminators(prop.AdditionalProperties, unionMemberDiscriminators)
	for _, variant := range prop.OneOf {
		collectPropertyUnionMemberDiscriminators(variant, unionMemberDiscriminators)
	}
	for _, variant := range prop.AnyOf {
		collectPropertyUnionMemberDiscriminators(variant, unionMemberDiscriminators)
	}
}

func addUnionMemberDiscriminators(discriminator string, variants []*parser.Property, unionMemberDiscriminators map[string]map[string]struct{}) {
	if discriminator == "" {
		return
	}

	for _, variant := range variants {
		if variant == nil || variant.RefName == "" {
			continue
		}
		if _, ok := unionMemberDiscriminators[variant.RefName]; !ok {
			unionMemberDiscriminators[variant.RefName] = make(map[string]struct{})
		}
		unionMemberDiscriminators[variant.RefName][discriminator] = struct{}{}
	}
}

func shouldSkipUnionMemberDiscriminator(refName string, prop *parser.Property, unionMemberDiscriminators map[string]map[string]struct{}) bool {
	if prop == nil || prop.Name == "" {
		return false
	}

	discriminators, ok := unionMemberDiscriminators[refName]
	if !ok {
		return false
	}

	_, ok = discriminators[prop.Name]
	return ok
}

// generateSchemaTypes generates Go type definitions for referenced schemas.
// schemaCursors maps each schema's Go type name to the *config.FieldConfig cursor
// at that schema's level, used to apply custom kubebuilder validation markers.
func (g *Generator) generateSchemaTypes(refs map[string]bool, parsed *parser.ParsedSpec, schemaCursors map[string]*config.FieldConfig) string {
	g.parsed = parsed
	g.ensureInlineTypeNames(parsed)
	unionMemberDiscriminators := collectUnionMemberDiscriminators(parsed)

	// Sort keys to ensure deterministic output order
	refNames := make([]string, 0, len(refs))
	for refName := range refs {
		refNames = append(refNames, refName)
	}
	sort.Strings(refNames)

	var body strings.Builder

	// emittedNested tracks inline-object type names already emitted, so a field
	// shape reused across multiple parent schemas only produces one definition.
	emittedNested := make(map[string]bool)
	for _, refName := range refNames {
		emittedNested[fixInitialisms(refName)] = true
	}

	for _, refName := range refNames {
		if schema, ok := parsed.Schemas[refName]; ok {
			goName := fixInitialisms(refName)

			// Look up the cursor for this schema (may be nil if no CEL config).
			var schemaCursor *config.FieldConfig
			if schemaCursors != nil {
				schemaCursor = schemaCursors[goName]
			}

			// Format the description as a proper comment
			comment := formatSchemaComment(goName, schema.Description)

			// Generate based on schema type
			switch {
			case len(schema.Properties) > 0:
				// It's an object type - generate a struct
				body.WriteString(comment)
				if markers := g.mutuallyExclusiveFieldsMarkers(goName, refName, schema, unionMemberDiscriminators); len(markers) > 0 {
					body.WriteString("//\n")
					for _, marker := range markers {
						fmt.Fprintf(&body, "// %s\n", marker)
					}
				}
				fmt.Fprintf(&body, "type %s struct {\n", goName)
				for _, prop := range schema.Properties {
					if g.shouldSkipSchemaProperty(goName, prop) || shouldSkipUnionMemberDiscriminator(refName, prop, unionMemberDiscriminators) {
						continue
					}
					g.writeSchemaTypeField(&body, prop, goName, schemaCursor)
				}
				body.WriteString("}\n\n")
				g.writeNestedInlineTypes(&body, schema.Properties, emittedNested, "", goName, schemaCursor)
				g.writeDedicatedSensitiveTypesForSchema(&body, goName)
				// Emit union type definitions for any property-level oneOf, except
				// fields ref-ified by schemaTypeRefFields: writeSchemaTypeField
				// already swapped those to the generated ref struct type (e.g.
				// *EventGatewaySchemaRegistryRef), so no oneOf sub-type or its
				// UnmarshalJSON override should be emitted for them.
				refFieldsForType := g.schemaTypeRefFields()[goName]
				unionProps := make([]*parser.Property, 0, len(schema.Properties))
				for _, prop := range schema.Properties {
					if refFieldsForType[jsonName(prop.Name)] != "" {
						continue
					}
					unionProps = append(unionProps, prop)
					if g.shouldSkipSchemaProperty(goName, prop) || len(prop.OneOf) == 0 {
						continue
					}
					var propCursor *config.FieldConfig
					if schemaCursor != nil {
						propCursor = schemaCursor.Sub(jsonTagForProperty(prop))
					}
					g.writeUnionTypeDefinition(&body, prop, goName, emittedNested, "", propCursor)
				}
				if wrapper := emitUnionWrapperUnmarshalJSON(goName, g.buildUnionFieldSpecs(unionProps, goName)); wrapper != "" {
					body.WriteString(wrapper)
				}
			case schema.Type == "boolean":
				// Per K8s API convention (nobools), boolean schemas become string
				// types with Enabled/Disabled enum constants.
				body.WriteString(comment)
				body.WriteString("//\n// +kubebuilder:validation:Enum=Enabled;Disabled\n")
				fmt.Fprintf(&body, "type %s string\n\n", goName)
				fmt.Fprintf(&body, "const (\n")
				fmt.Fprintf(&body, "\t// %sEnabled sets %s as enabled.\n", goName, goName)
				fmt.Fprintf(&body, "\t%sEnabled  %s = \"Enabled\"\n", goName, goName)
				fmt.Fprintf(&body, "\t// %sDisabled sets %s as disabled.\n", goName, goName)
				fmt.Fprintf(&body, "\t%sDisabled %s = \"Disabled\"\n", goName, goName)
				fmt.Fprintf(&body, ")\n\n")

			case isScalarStringIntOneOf(schema.OneOf, parsed.Schemas):
				// Root-level oneOf of exactly {string, integer} — emit a Go type alias for
				// intstr.IntOrString. Alias (not named type) ensures controller-gen recognises
				// it as IntOrString and emits anyOf:[integer,string] in the CRD schema.
				body.WriteString(comment)
				body.WriteString("//\n// +kubebuilder:validation:XIntOrString\n")
				fmt.Fprintf(&body, "type %s = intstr.IntOrString\n\n", goName)

			case hasRefVariants(schema.OneOf) && schema.Discriminator != "":
				// Root-level oneOf + OAS discriminator: emit a flat discriminated union
				// wrapper struct with custom MarshalJSON/UnmarshalJSON so the wire JSON
				// matches the SDK's expected flat shape.
				body.WriteString(g.emitDiscriminatedUnionType(goName, schema))

			case hasRefVariants(schema.AnyOf):
				// Root-level anyOf without discriminator: emit a wrapper struct with one
				// optional pointer per variant, with MinProperties=1 / MaxProperties=1.
				// Keep rendersAsAnyOfUnion in sync with the cases above.
				body.WriteString(g.emitAnyOfUnionType(goName, schema))

			case schema.AdditionalProperties != nil:
				// Map type with value constraints: generate a dedicated value type
				// with native kubebuilder markers, then define the map using it.
				valueTypeName := refName + "Value"
				valueBaseType := propertyToGoBaseType(schema.AdditionalProperties)

				fmt.Fprintf(&body, "// %s is the value type for %s.\n", valueTypeName, refName)
				if markers := valueTypeMarkers(schema.AdditionalProperties); len(markers) > 0 {
					body.WriteString("//\n")
					for _, marker := range markers {
						fmt.Fprintf(&body, "// %s\n", marker)
					}
				}
				fmt.Fprintf(&body, "type %s %s\n\n", valueTypeName, valueBaseType)

				body.WriteString(comment)
				// Map size constraints must live on the named map type, not on the
				// fields using it: controller-gen applies field markers before the
				// named type's schema is collapsed into the field (field schema still
				// has no `type:` at that point), so MaxProperties/MinProperties on the
				// field are rejected ("must apply maxproperties to an object") and
				// silently dropped.
				if schema.MaxProperties != nil {
					fmt.Fprintf(&body, "//\n// %s\n", markerValidationMaxProperties(int(*schema.MaxProperties)))
				}
				fmt.Fprintf(&body, "type %s map[string]%s\n\n", refName, valueTypeName)

			case schema.Type == "array" && schema.Items != nil && isInlineObjectWithProperties(schema.Items):
				// Referenced array schema whose items are an inline object (not a $ref).
				// Emit a named element struct + a slice type alias so controller-gen
				// produces compilable, faithful deepcopy. Without this the type degrades
				// to []any, whose generated deepcopy has an unused range variable (for
				// i := range *in {}) and fails to compile.
				elemTypeName := goName + "Item"
				if !emittedNested[elemTypeName] {
					emittedNested[elemTypeName] = true
					body.WriteString(formatSchemaComment(elemTypeName, schema.Items.Description))
					fmt.Fprintf(&body, "type %s struct {\n", elemTypeName)
					for _, nested := range schema.Items.Properties {
						if g.shouldSkipSchemaProperty(elemTypeName, nested) {
							continue
						}
						g.writeSchemaTypeField(&body, nested, elemTypeName, schemaCursor)
					}
					body.WriteString("}\n\n")
					g.writeNestedInlineTypes(&body, schema.Items.Properties, emittedNested, "", elemTypeName, schemaCursor)
					g.writeDedicatedSensitiveTypesForSchema(&body, elemTypeName)
				}
				body.WriteString(comment)
				g.writeNamedTypeConstraintMarkers(&body, schema)
				fmt.Fprintf(&body, "type %s []%s\n\n", goName, elemTypeName)

			default:
				// Generate based on the schema's actual type
				body.WriteString(comment)
				g.writeNamedTypeConstraintMarkers(&body, schema)
				goType := schemaToGoType(schema)
				if goType == "apiextensionsv1.JSON" {
					// Alias, not a named type: a defined type does not inherit
					// apiextensionsv1.JSON's Marshal/UnmarshalJSON and would silently
					// serialize as an empty object.
					fmt.Fprintf(&body, "type %s = %s\n\n", goName, goType)
				} else {
					fmt.Fprintf(&body, "type %s %s\n\n", goName, goType)
				}
			}
		} else {
			panic("Schema not found for reference: " + refName)
		}
	}

	bodyString := strings.TrimRight(body.String(), "\n")
	needsAPIExtJSON, needsIntStr, objectRefImport := g.schemaTypesImports(refNames, parsed)
	// encoding/json and fmt are only needed when the emitted schema body contains
	// generated JSON helper methods.
	needsEncodingJSON := strings.Contains(bodyString, "json.") || strings.Contains(bodyString, "fmt.")
	if !needsAPIExtJSON && strings.Contains(bodyString, "apiextensionsv1.") {
		needsAPIExtJSON = true
	}

	var buf strings.Builder
	fmt.Fprintf(&buf, "%s\n\npackage %s\n\n", sharedGeneratedFilePreamble, g.config.APIVersion)
	if needsAPIExtJSON || needsIntStr || needsEncodingJSON || objectRefImport != nil {
		buf.WriteString("import (\n")
		if needsEncodingJSON {
			buf.WriteString("\t\"encoding/json\"\n")
			buf.WriteString("\t\"fmt\"\n")
		}
		if needsAPIExtJSON {
			buf.WriteString("\tapiextensionsv1 \"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1\"\n")
		}
		if needsIntStr {
			buf.WriteString("\tintstr \"k8s.io/apimachinery/pkg/util/intstr\"\n")
		}
		if objectRefImport != nil {
			if objectRefImport.Alias != "" {
				fmt.Fprintf(&buf, "\t%s %q\n", objectRefImport.Alias, objectRefImport.Path)
			} else {
				fmt.Fprintf(&buf, "\t%q\n", objectRefImport.Path)
			}
		}
		buf.WriteString(")\n\n")
	}
	if bodyString != "" {
		buf.WriteString(bodyString)
		buf.WriteByte('\n')
	}

	return strings.TrimRight(buf.String(), "\n") + "\n"
}

func (g *Generator) schemaTypesImports(refNames []string, parsed *parser.ParsedSpec) (needsAPIExtJSON, needsIntStr bool, objectRefImport *config.ImportConfig) {
	for _, refName := range refNames {
		schema, ok := parsed.Schemas[refName]
		if !ok {
			continue
		}
		goName := fixInitialisms(refName)

		if !needsAPIExtJSON && schemaUsesJSON(g, schema, parsed) {
			needsAPIExtJSON = true
		}
		if !needsIntStr && isScalarStringIntOneOf(schema.OneOf, parsed.Schemas) {
			needsIntStr = true
		}
		if objectRefImport == nil {
			objectRefImport = g.schemaTypeObjectRefImportIfNeeded(goName, schema)
		}

		if needsAPIExtJSON && needsIntStr && objectRefImport != nil {
			break
		}
	}
	return
}

func (g *Generator) writeSchemaTypeField(buf *strings.Builder, prop *parser.Property, typeName string, fieldCursor *config.FieldConfig) {
	jsonFieldName := jsonName(prop.Name)
	isSensitive := g.isSchemaFieldSensitiveLeaf(typeName, jsonFieldName)
	// Ref-ified shared schema-type field: emitted as a slice of the generated ref
	// struct, which carries its own item-level validation. Mirror generateCRDType:
	// suppress OAS-derived item string markers, keep required/optional, the
	// array-level MaxItems bound (unbounded slices of CEL-validated structs can blow
	// the per-CRD cost budget) and, with arrayConstraints on, the MinItems bound,
	// and swap the element type for the ref struct.
	refTypeName := g.schemaTypeRefFields()[typeName][jsonFieldName]

	description := prop.Description
	if c := fieldCursor.Sub(jsonTagForProperty(prop)); c != nil && c.Description != "" {
		description = c.Description
	}
	buf.WriteString(formatComment(description))
	buf.WriteString("\n")
	buf.WriteString("\t//\n")
	switch {
	case refTypeName != "":
		if prop.Required && !prop.Nullable {
			fmt.Fprintf(buf, "\t// %s\n", markerRequired())
		} else {
			fmt.Fprintf(buf, "\t// %s\n", markerOptional())
		}
		if prop.Type == "array" && prop.MaxItems != nil {
			fmt.Fprintf(buf, "\t// %s\n", markerValidationMaxItems(int(*prop.MaxItems)))
		}
		if prop.Type == "array" && prop.MinItems != nil && g.config.Validation.ArrayConstraints {
			fmt.Fprintf(buf, "\t// %s\n", markerValidationMinItems(int(*prop.MinItems)))
		}
	case isSensitive:
		// Sensitive leaf: emit only required/optional; SensitiveDataSource carries
		// the shared validation for its inline value representation.
		requiredness := markerOptional()
		if prop.Required && !prop.Nullable {
			requiredness = markerRequired()
		}
		tags := append([]string{requiredness}, inlineSensitiveValueTags(prop, g.config.Validation)...)
		for _, tag := range applyValidationOverrides(tags, fieldCursor.Sub(jsonTagForProperty(prop))) {
			fmt.Fprintf(buf, "\t// %s\n", tag)
		}
	default:
		tags := kubebuilderTagsWith(prop, fieldCursor, g.config.Validation)
		if freeformObjectRef(g.parsed, prop) {
			tags = append(tags, markerValidationTypeObject())
		}
		for _, tag := range tags {
			fmt.Fprintf(buf, "\t// %s\n", tag)
		}
	}
	goType := g.goType(prop)
	switch {
	case isSensitive && isScalarArraySensitiveLeaf(prop):
		goType = "[]SensitiveDataSource"
	case refTypeName != "" && prop.Type == "array":
		goType = "[]" + refTypeName
	case refTypeName != "" && (!prop.Required || prop.Nullable):
		// Scalar leaf ref-ified inside a non-leaf array (see refFieldTarget):
		// the "many" cardinality already comes from the enclosing array, so
		// this leaf is one ref per element, not a slice.
		goType = "*" + refTypeName
	case refTypeName != "":
		goType = refTypeName
	case isSensitive:
		leafType, _ := g.schemaFieldSensitiveType(typeName, jsonFieldName)
		goType = leafType.sensitiveGoTypeName()
	case prop.RefName != "" && g.anyOfSchemaNames[prop.RefName]:
		goType = "*" + fixInitialisms(prop.RefName)
	case len(prop.OneOf) > 0:
		// For schema types, oneOf properties use entity-prefixed type names to avoid
		// package-scoped collisions (e.g. bare "Config" would clash across entities).
		goType = "*" + generatedUnionTypeName(prop, typeName)
	case prop.Type == "array" && prop.Items != nil && isInlineObjectWithProperties(prop.Items):
		goType = "[]" + g.inlineTypeName("", typeName, prop.Name)
	case isInlineObjectWithProperties(prop):
		goType = g.inlineTypeName("", typeName, prop.Name)
	}
	fieldCfg := fieldCursor.Sub(jsonTagForProperty(prop))
	goType = allowZeroGoType(goType, fieldCfg)
	fmt.Fprintf(buf, "\t%s %s `json:\"%s\"`\n", goFieldName(prop.Name), goType, jsonTag(prop, goType, fieldCfg != nil && fieldCfg.OmitZero))
}

// freeformObjectRef reports whether prop references a free-form object schema,
// i.e. one generateSchemaTypes emits as an apiextensionsv1.JSON alias. Such a
// field needs an explicit Type=object marker: the alias alone yields only
// x-kubernetes-preserve-unknown-fields, which accepts any JSON value (a
// string, an array) instead of an object.
func freeformObjectRef(parsed *parser.ParsedSpec, prop *parser.Property) bool {
	if parsed == nil || prop.RefName == "" {
		return false
	}
	schema, ok := parsed.Schemas[prop.RefName]
	if !ok {
		return false
	}
	// Only a plain object without declared properties or a map value type is
	// emitted as an apiextensionsv1.JSON alias (see generateSchemaTypes).
	return schema.Type == "object" && len(schema.Properties) == 0 && schema.AdditionalProperties == nil
}

// writeDedicatedSensitiveTypesForSchema appends dedicated union type
// definitions for every non-string secret reference leaf recorded against the
// given schema Go type name (deterministically sorted by type name).
func (g *Generator) writeDedicatedSensitiveTypesForSchema(buf *strings.Builder, schemaGoTypeName string) {
	g.writeDedicatedSensitiveTypesFromLeaves(buf, g.schemaLeafValueTypes[schemaGoTypeName])
}

// writeDedicatedSensitiveTypesForEntity appends dedicated union type
// definitions for every non-string secret reference leaf that's a direct
// apiSpec-level field of the given entity (deterministically sorted by type name).
func (g *Generator) writeDedicatedSensitiveTypesForEntity(buf *strings.Builder, entityName string) {
	g.writeDedicatedSensitiveTypesFromLeaves(buf, g.entityDirectLeafValueTypes[entityName])
}

// writeDedicatedSensitiveTypesFromLeaves appends one dedicatedSensitiveDataSourceStructType
// definition per distinct non-string leaf found in leaves.
func (g *Generator) writeDedicatedSensitiveTypesFromLeaves(buf *strings.Builder, leaves map[string]sensitiveLeafType) {
	if len(leaves) == 0 {
		return
	}
	valueGoTypeByName := make(map[string]string, len(leaves))
	for _, lt := range leaves {
		if lt.DedicatedTypeName == "" {
			continue
		}
		valueGoTypeByName[lt.DedicatedTypeName] = lt.ValueGoType
	}
	names := make([]string, 0, len(valueGoTypeByName))
	for name := range valueGoTypeByName {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		valueGoType := valueGoTypeByName[name]
		fmt.Fprintf(buf, dedicatedSensitiveDataSourceStructType, name, valueGoType, sensitiveValueTypeMarker(valueGoType))
		buf.WriteString("\n\n")
	}
}

// sensitiveValueTypeMarker returns the extra kubebuilder marker needed on a
// dedicated SensitiveDataSource-like type's Value field for CEL's has() to
// type-check it. apiextensionsv1.JSON has no inherent schema type (only
// x-kubernetes-preserve-unknown-fields), which breaks the type's
// "has(self.value)" XValidation rule; forcing type: object (accurate, since
// goType() only produces apiextensionsv1.JSON for OAS type: object fields)
// fixes it. Every other ValueGoType already carries its own concrete schema
// type and needs nothing extra.
func sensitiveValueTypeMarker(valueGoType string) string {
	if valueGoType == "apiextensionsv1.JSON" {
		return "\t// +kubebuilder:validation:Type=object\n"
	}
	return ""
}

// writeNestedInlineTypes emits Go type definitions for any property that is an
// inline object (Type=="object" with sub-Properties and no $ref). This covers
// schemas like BackendClusterTLS.client_identity, where the OpenAPI spec
// declares the nested object inline rather than via $ref. Without this,
// generateSchemaTypes would reference the type by name (e.g. ClientIdentity)
// without ever defining it, producing uncompilable Go.
//
// emitted is a shared set used to dedupe across all parent schemas: a type
// name is generated at most once even when referenced repeatedly, while
// arbitrarily deep inline shapes are handled.
func (g *Generator) writeNestedInlineTypes(buf *strings.Builder, props []*parser.Property, emitted map[string]bool, entityName, parentTypeName string, parentCursor *config.FieldConfig) {
	for _, prop := range props {
		if g.shouldSkipSchemaProperty(parentTypeName, prop) {
			continue
		}
		propCursor := parentCursor.Sub(jsonTagForProperty(prop))

		if prop.Type == "array" && prop.Items != nil && isInlineObjectWithProperties(prop.Items) {
			typeName := g.inlineTypeName(entityName, parentTypeName, prop.Name)
			if emitted[typeName] {
				g.writeNestedInlineTypes(buf, prop.Items.Properties, emitted, entityName, typeName, propCursor)
				continue
			}
			emitted[typeName] = true

			buf.WriteString(formatSchemaComment(typeName, prop.Description))
			fmt.Fprintf(buf, "type %s struct {\n", typeName)
			for _, nested := range prop.Items.Properties {
				if g.shouldSkipSchemaProperty(typeName, nested) {
					continue
				}
				g.writeSchemaTypeField(buf, nested, typeName, propCursor)
			}
			buf.WriteString("}\n\n")

			g.writeNestedInlineTypes(buf, prop.Items.Properties, emitted, entityName, typeName, propCursor)
			for _, nested := range prop.Items.Properties {
				if g.shouldSkipSchemaProperty(typeName, nested) || len(nested.OneOf) == 0 {
					continue
				}
				g.writeUnionTypeDefinition(buf, nested, typeName, emitted, entityName, propCursor.Sub(jsonTagForProperty(nested)))
			}
			if wrapper := emitUnionWrapperUnmarshalJSON(typeName, g.buildUnionFieldSpecs(prop.Items.Properties, typeName)); wrapper != "" {
				buf.WriteString(wrapper)
			}
			continue
		}

		if prop.Items != nil {
			g.writeNestedInlineTypes(buf, []*parser.Property{prop.Items}, emitted, entityName, parentTypeName, propCursor)
		}
		if !isInlineObjectWithProperties(prop) {
			continue
		}
		typeName := g.inlineTypeName(entityName, parentTypeName, prop.Name)
		// Advance cursor to the inline struct level.
		inlineCursor := propCursor
		if emitted[typeName] {
			g.writeNestedInlineTypes(buf, prop.Properties, emitted, entityName, typeName, inlineCursor)
			continue
		}
		emitted[typeName] = true

		buf.WriteString(formatSchemaComment(typeName, prop.Description))
		fmt.Fprintf(buf, "type %s struct {\n", typeName)
		for _, nested := range prop.Properties {
			if g.shouldSkipSchemaProperty(typeName, nested) {
				continue
			}
			g.writeSchemaTypeField(buf, nested, typeName, inlineCursor)
		}
		buf.WriteString("}\n\n")

		g.writeNestedInlineTypes(buf, prop.Properties, emitted, entityName, typeName, inlineCursor)
		for _, nested := range prop.Properties {
			if g.shouldSkipSchemaProperty(typeName, nested) || len(nested.OneOf) == 0 {
				continue
			}
			g.writeUnionTypeDefinition(buf, nested, typeName, emitted, entityName, inlineCursor.Sub(jsonTagForProperty(nested)))
		}
		if wrapper := emitUnionWrapperUnmarshalJSON(typeName, g.buildUnionFieldSpecs(prop.Properties, typeName)); wrapper != "" {
			buf.WriteString(wrapper)
		}
	}
}

// nestedInlineTypesHaveUnion reports whether writeNestedInlineTypes emits a
// union type for props. It walks the same inline types with the same skip
// rules, because an import that the file does not use also fails to compile.
func (g *Generator) nestedInlineTypesHaveUnion(props []*parser.Property, entityName, parentTypeName string) bool {
	inlineTypeHasUnion := func(nested []*parser.Property, typeName string) bool {
		for _, p := range nested {
			if !g.shouldSkipSchemaProperty(typeName, p) && len(p.OneOf) > 0 {
				return true
			}
		}
		return g.nestedInlineTypesHaveUnion(nested, entityName, typeName)
	}

	for _, prop := range props {
		if g.shouldSkipSchemaProperty(parentTypeName, prop) {
			continue
		}
		if prop.Type == "array" && prop.Items != nil && isInlineObjectWithProperties(prop.Items) {
			if inlineTypeHasUnion(prop.Items.Properties, g.inlineTypeName(entityName, parentTypeName, prop.Name)) {
				return true
			}
			continue
		}
		if prop.Items != nil && g.nestedInlineTypesHaveUnion([]*parser.Property{prop.Items}, entityName, parentTypeName) {
			return true
		}
		if isInlineObjectWithProperties(prop) &&
			inlineTypeHasUnion(prop.Properties, g.inlineTypeName(entityName, parentTypeName, prop.Name)) {
			return true
		}
	}
	return false
}

// isInlineObjectWithProperties returns true for object-typed properties whose
// shape is declared inline (sub-properties present) rather than via a $ref or
// a oneOf union. These need a generated Go struct definition because goType
// returns the field name as the type name.
func isInlineObjectWithProperties(prop *parser.Property) bool {
	if prop.Type != "object" {
		return false
	}
	if prop.RefName != "" {
		return false
	}
	if len(prop.OneOf) > 0 {
		return false
	}
	if prop.AdditionalProperties != nil {
		return false
	}
	return len(prop.Properties) > 0
}

// schemaToGoType converts a parsed Schema's type info to the appropriate Go type string.
// This is used for referenced schemas that are simple types (not objects with properties).
func schemaToGoType(schema *parser.Schema) string {
	switch schema.Type {
	case "string":
		return "string"
	case "boolean":
		return "string"
	case "integer":
		return "int"
	case "number":
		return "float64"
	case "array":
		if schema.Items != nil {
			if schema.Items.RefName != "" {
				return "[]" + fixInitialisms(schema.Items.RefName)
			}
			switch schema.Items.Type {
			case "string":
				return "[]string"
			case "integer":
				return "[]int"
			case "boolean":
				return "[]bool"
			default:
				return "[]any"
			}
		}
		return "[]any"
	case "object":
		// A free-form object (additionalProperties: true, no declared properties) must
		// accept arbitrary JSON, matching goType's fallback for such properties.
		return "apiextensionsv1.JSON"
	default:
		return "map[string]string"
	}
}

// hasRefVariants reports whether the variant list contains at least one $ref variant.
// This distinguishes ref-bearing union types (which need a wrapper struct) from
// scalar unions (e.g. string|integer).
func hasRefVariants(variants []*parser.Property) bool {
	for _, v := range variants {
		if v.RefName != "" {
			return true
		}
	}
	return false
}

// isScalarStringIntOneOf reports whether variants form the narrow {string, integer}
// scalar union for which intstr.IntOrString is the idiomatic K8s representation.
// Returns true only when there are exactly two variants whose effective types are
// exactly "string" and "integer" (in either order). Variants may be inline scalars
// or $ref pointers to scalar component schemas; schemas is used to resolve $refs.
// Variants with sub-properties, nested unions, or unresolvable refs are rejected.
func isScalarStringIntOneOf(variants []*parser.Property, schemas map[string]*parser.Schema) bool {
	if len(variants) != 2 {
		return false
	}
	types := make(map[string]bool, 2)
	for _, v := range variants {
		switch {
		case v.RefName != "":
			// Resolve a $ref variant to its referenced scalar schema. Reject
			// non-scalar targets (objects, nested unions, unresolvable refs).
			ref, ok := schemas[v.RefName]
			if !ok || len(ref.Properties) > 0 || len(ref.OneOf) > 0 || len(ref.AnyOf) > 0 {
				return false
			}
			types[ref.Type] = true
		case len(v.Properties) > 0:
			return false
		default:
			types[v.Type] = true
		}
	}
	return types["string"] && types["integer"]
}

// commonV1Alpha1ImportPath is the Go import path of the shared common/v1alpha1
// package. It defines EntitySource, which backs the generated spec.source field
// on mirror-capable entities.
const commonV1Alpha1ImportPath = "github.com/kong/kong-operator/v2/api/common/v1alpha1"

// needsCommonV1Alpha1Import reports whether a generated types file must add an
// explicit commonv1alpha1 import for the mirror spec.source field.
//
// It is needed only for mirror-capable entities (spec.source is emitted only for
// them). Even then it is skipped when the ObjectRef import already brings in the
// same package — that import points at commonV1Alpha1ImportPath too, so re-adding
// it would produce a duplicate import in the generated file.
func (g *Generator) needsCommonV1Alpha1Import(entityName string, objectRefImport *config.ImportConfig) bool {
	if !g.entitySupportsMirror(entityName) {
		return false
	}
	return objectRefImport == nil || objectRefImport.Path != commonV1Alpha1ImportPath
}

func (g *Generator) generateCRDType(name string, schema *parser.Schema) (string, error) {
	entityName := parser.GetEntityNameFromType(name)

	// apiSpecCursor is the FieldConfig cursor pre-advanced to the spec.apiSpec level
	// for this entity. KubebuilderTags advances it further by each property's JSON tag.
	apiSpecCursor := g.getAPISpecCursor(entityName)
	// Root union entities embed their union instead of emitting apiSpec's
	// fields, so a _description override would be silently ignored.
	if apiSpecCursor != nil && hasRootOneOf(schema) {
		for name, fc := range apiSpecCursor.Fields {
			if fc != nil && fc.Description != "" {
				return "", fmt.Errorf("%s: _description on spec.apiSpec.%s isn't supported for entities whose schema is a root union", entityName, name)
			}
		}
	}

	// Create a closure that passes the apiSpec-level cursor to KubebuilderTags.
	// For sensitive leaf fields the OAS string markers are suppressed since the
	// SensitiveDataSource struct carries its own validation.
	kubebuilderTagsWithConfig := func(prop *parser.Property) []string {
		// Configured inter-CR reference fields are emitted as slices of the
		// generated ref struct, which carries its own item-level validation
		// markers. The OAS-derived item-level string markers (item MaxLength,
		// MinLength, Pattern, etc.) must not be emitted for them. Array-level
		// bounds (MaxItems) ARE preserved: an unbounded slice of struct items
		// lets the Kubernetes CEL cost estimator assume near-worst-case
		// cardinality over the ref struct's own x-kubernetes-validations rules,
		// which can blow the per-CRD cost budget (see tags.go MaxItems note).
		if g.referenceForField(entityName, jsonName(prop.Name)) != nil {
			var tags []string
			if prop.Required && !prop.Nullable {
				tags = append(tags, markerRequired())
			} else {
				tags = append(tags, markerOptional())
			}
			if prop.Type == "array" && prop.MaxItems != nil {
				tags = append(tags, markerValidationMaxItems(int(*prop.MaxItems)))
			}
			if prop.Type == "array" && prop.MinItems != nil && g.config.Validation.ArrayConstraints {
				tags = append(tags, markerValidationMinItems(int(*prop.MinItems)))
			}
			return applyValidationOverrides(tags, apiSpecCursor.Sub(jsonName(prop.Name)))
		}
		if g.isEntityAPISpecFieldSensitiveLeaf(entityName, jsonName(prop.Name)) {
			requiredness := markerOptional()
			if prop.Required && !prop.Nullable {
				requiredness = markerRequired()
			}
			tags := append([]string{requiredness}, inlineSensitiveValueTags(prop, g.config.Validation)...)
			return applyValidationOverrides(tags, apiSpecCursor.Sub(jsonName(prop.Name)))
		}
		return kubebuilderTagsWith(prop, apiSpecCursor, g.config.Validation)
	}

	// In the CRD APISpec, property-level oneOf types are rendered as a pointer
	// to a generated union type. The union type is emitted in the same package,
	// so its name must be prefixed with the entity name to avoid package-scoped
	// collisions (e.g. a bare "Config" type would clash across entities).
	// anyOf union refs also need pointer treatment so omitempty omits zero values.
	// Sensitive leaf fields are emitted as SensitiveDataSource (string leaves) or
	// a dedicated per-field union type (non-string leaves) regardless of their
	// original OAS type.
	goTypeInCRD := func(prop *parser.Property) string {
		// Configured inter-CR reference fields become slices of the generated
		// ref struct (e.g. []AIGatewayPolicyRef) — unless the underlying field
		// is itself a plain scalar (e.g. AIGatewaySNI's single "certificate"
		// field), which becomes a single ref struct, not a one-element slice.
		// Checked first so non-template consumers (buildSDKOpsTestFields etc.)
		// observe the ref type too.
		if ref := g.referenceForField(entityName, jsonName(prop.Name)); ref != nil {
			if prop.Type == "array" {
				return "[]" + ref.TypeName()
			}
			return ref.TypeName()
		}

		// NOTE: direct apiSpec-level (single-segment path) secret leaves are
		// always treated as a single scalar value here, matching
		// entityDirectSensitiveLeaves' selector, which buildSensitiveLeaves never
		// walks against the schema (see the len(segments)==1 branch there). A
		// direct array-of-secrets leaf isn't supported yet — add self-slice
		// recording there first (see isScalarArraySensitiveLeaf's use in
		// walkSensitiveLeafPath for the nested-path equivalent).
		if leafType, ok := g.entityAPISpecFieldSensitiveType(entityName, jsonName(prop.Name)); ok {
			return leafType.sensitiveGoTypeName()
		}
		if len(prop.OneOf) > 0 {
			return "*" + entityName + goFieldName(prop.Name)
		}
		if prop.RefName != "" && g.anyOfSchemaNames[prop.RefName] {
			return "*" + fixInitialisms(prop.RefName)
		}
		if prop.Type == "array" && prop.Items != nil && isInlineObjectWithProperties(prop.Items) {
			return "[]" + g.inlineTypeName(entityName, entityName+"APISpec", prop.Name)
		}
		if isInlineObjectWithProperties(prop) {
			return g.inlineTypeName(entityName, entityName+"APISpec", prop.Name)
		}
		return allowZeroGoType(g.goType(prop), apiSpecCursor.Sub(jsonTagForProperty(prop)))
	}

	rc := g.config.ReconcilerConfig[entityName]
	rootParentDep := rootRefDependency(schema)

	var (
		parentRef                *config.ParentRefConfig
		parentRefGoFieldName     string
		parentRefJSONName        string
		parentRefCustomTypeName  string
		setParentIDEntityName    string
		parentStatusEntityName   string
		emitParentRefStatusField bool
	)
	if rc != nil && rc.ParentRef != nil {
		parentRef = rc.ParentRef
		parentRefGoFieldName = goFieldName(rc.ParentRef.FieldName)
		parentRefJSONName = rc.ParentRef.FieldName
		parentRefCustomTypeName = rc.ParentRef.TypeName
		setParentIDEntityName = rc.ParentEntityKind()
		parentStatusEntityName = parentRefStatusEntityName(rootParentDep, rc)
		emitParentRefStatusField = shouldEmitParentRefStatusField(rootParentDep, rc)
	}

	isParentRefReplacedField := func(propName string) bool {
		return parentRef != nil && propName == parentRef.ReplacesAPISpecField
	}

	funcMap := template.FuncMap{
		"goType":      goTypeInCRD,
		"goFieldName": goFieldName,
		"jsonTag": func(p *parser.Property, goType string) string {
			fieldCfg := apiSpecCursor.Sub(jsonTagForProperty(p))
			return jsonTag(p, goType, fieldCfg != nil && fieldCfg.OmitZero)
		},
		"jsonPropName":    func(p *parser.Property) string { return jsonName(p.Name) },
		"refJSONTag":      func(p *parser.Property) string { return jsonName(p.Name) + "Ref" },
		"kubebuilderTags": kubebuilderTagsWithConfig,
		"propDescription": func(prop *parser.Property) string {
			if c := apiSpecCursor.Sub(jsonTagForProperty(prop)); c != nil && c.Description != "" {
				return c.Description
			}
			return prop.Description
		},
		"isRefProperty":    isRefProperty,
		"isRefConfigField": func(prop *parser.Property) bool { return g.referenceForField(entityName, jsonName(prop.Name)) != nil },
		"refTypeNameForField": func(prop *parser.Property) string {
			ref := g.referenceForField(entityName, jsonName(prop.Name))
			if ref == nil {
				return ""
			}
			return ref.TypeName()
		},
		"isParentRefReplacedField": func(propName string) bool { return isParentRefReplacedField(propName) },
		"refEntityName":            parser.GetRefEntityName,
		"skipProperty":             skipProperty,
		"lower":                    strings.ToLower,
		"lowerCamel":               lowerCamelCase,
		"statusIDJSONName":         func(entityName string) string { return toLowerCamel(entityName) + "ID" },
		"formatComment":            formatComment,
		"hasRootOneOf":             hasRootOneOf,
		"objectRefTypeName":        func() string { return g.objectRefTypeName() },
		"namespacedRefTypeName":    func() string { return g.namespacedRefTypeName() },
		"join":                     strings.Join,
	}

	tmpl := template.Must(template.New("crd").Funcs(funcMap).Parse(crdTypeTemplate))

	// Determine whether we need the ObjectRef import: either for dependencies/refs,
	// sensitive data source SecretRef type, configured inter-CR references, or
	// a parentRef override field. Entities whose parent ref field uses a custom
	// (hand-written) type don't reference commonv1alpha1 from the CRD type file
	// through the parent ref, so the parentRef-driven import is skipped there.
	// The same applies to the OAS-derived parent dependency import: its field
	// emission is suppressed in favour of the custom-typed parent ref field.
	// Raw OAS reference properties (unrelated to the parent) still emit
	// commonv1alpha1.ObjectRef fields, so the import must be kept for those.
	customParentRefType := parentRef != nil && parentRef.TypeName != ""
	objectRefImport := g.objectRefImportIfNeeded(schema)
	if customParentRefType && !schemaHasReferenceProperties(schema) {
		objectRefImport = nil
	}
	if objectRefImport == nil && !customParentRefType && g.hasSecretRefs(entityName) && g.objectRefImported() {
		objectRefImport = g.config.CommonTypes.ObjectRef.Import
	}
	if objectRefImport == nil && !customParentRefType && g.entityHasReferences(entityName) && g.objectRefImported() {
		objectRefImport = g.config.CommonTypes.ObjectRef.Import
	}
	if objectRefImport == nil && parentRef != nil && !customParentRefType && g.objectRefImported() {
		objectRefImport = g.config.CommonTypes.ObjectRef.Import
	}

	hasRootReconciler := false
	if rc != nil {
		hasRootReconciler = rc.GetIsRoot()
	}

	categories := g.config.Categories

	// Detect whether the entity schema has property-level oneOf unions (which
	// produce MarshalJSON/UnmarshalJSON methods that need encoding/json + fmt).
	hasUnionTypes := len(schema.OneOf) > 0
	if !hasUnionTypes {
		for _, prop := range schema.Properties {
			if len(prop.OneOf) > 0 {
				hasUnionTypes = true
				break
			}
		}
	}
	if !hasUnionTypes {
		// writeNestedInlineTypes also emits unions found inside inline objects
		// (e.g. AIGatewayAgent config.balancer) into this file.
		hasUnionTypes = g.nestedInlineTypesHaveUnion(schema.Properties, entityName, entityName+"APISpec")
	}

	// When ParentRef is configured, suppress the OpenAPI-derived spec ref field
	// (e.g. GatewayRef) so only the configured field (e.g. EventGatewayBackendClusterRef)
	// is emitted.
	immediateParentDep := rootParentDep
	if parentRef != nil {
		immediateParentDep = nil
	}

	var responseStatusFields []config.ResponseStatusFieldConfig
	var trackCreateInputs bool
	if oc := g.config.OpsConfig[entityName]; oc != nil {
		responseStatusFields = oc.ResponseStatusFields
		trackCreateInputs = oc.TrackCreateInputs
	}

	// The parent reference must not change once the entity has been programmed in
	// Konnect: the Konnect ID kept in status belongs to the old parent, so
	// repointing the reference would orphan the remote entity. This holds both for
	// the config-driven parentRef override and for the OpenAPI-derived parent
	// dependency (e.g. KonnectConfigStore's controlPlaneRef), which are mutually
	// exclusive and emit the same spec field.
	var typeXValidations []string
	gatewayRef := g.gatewayRefData(rc, rootParentDep)
	if gatewayRef != nil {
		// The GatewayRef field and the legacy parent ref field are validated
		// together.
		typeXValidations = gatewayRef.TypeXValidations()
	} else if fn := parentRefImmutableFieldName(parentRef, immediateParentDep); fn != "" {
		// The rule tolerates a missing self.status: an object is updated before
		// any status is written, e.g. by a typed client whose omitzero drops
		// the status key entirely, and self.status.conditions would fail with
		// "no such key" then.
		typeXValidations = []string{
			fmt.Sprintf(
				`+kubebuilder:validation:XValidation:rule="!has(self.spec.%s) || !has(self.status) || !has(self.status.conditions) || !self.status.conditions.exists(c, c.type == 'Programmed' && c.status == 'True') || oldSelf.spec.%s == self.spec.%s", message="spec.%s is immutable when an entity is already Programmed"`,
				fn, fn, fn, fn,
			)}
	}
	if parentRef != nil && len(parentRef.AllowedKinds) > 0 {
		typeXValidations = append(typeXValidations, parentRefAllowedKindsXValidation(parentRef))
	}
	if !hasRootOneOf(schema) {
		typeXValidations = append(typeXValidations, injectIntoReferenceXValidations(g.config.References[entityName])...)
	}
	if g.config.FieldConfig != nil {
		if entityConfig := g.config.FieldConfig.Entities[entityName]; entityConfig != nil {
			typeXValidations = append(typeXValidations, entityConfig.Validations...)
		}
	}
	// A same-type ObjectRefField reference (e.g. PortalPage's parentPageIDRef)
	// must not point at the object itself: the reference can never resolve
	// (the object is not programmed until the reference resolves). The CEL
	// rule below covers the namespacedRef arm at admission time; the
	// konnectID arm cannot be checked at admission (the object's own Konnect
	// ID is only known after it is programmed), so the generated resolver
	// rejects it instead (see SameTypeRef).
	for _, ref := range g.templateReferences(entityName) {
		if ref.SameTypeRef && !ref.ObjectRefField {
			p := "self.spec.apiSpec." + ref.JSONFieldName
			typeXValidations = append(typeXValidations, fmt.Sprintf(
				`+kubebuilder:validation:XValidation:rule="!has(self.spec.apiSpec) || !has(%s) || %s.name != self.metadata.name", message="%s must not reference the %s itself"`,
				p, p, ref.JSONFieldName, entityName,
			))
		}
		if !ref.ObjectRefField || len(ref.Kinds) != 1 || ref.Kinds[0] != entityName {
			continue
		}
		p := "self.spec.apiSpec." + ref.JSONFieldName
		typeXValidations = append(typeXValidations, fmt.Sprintf(
			`+kubebuilder:validation:XValidation:rule="!has(%s) || !has(%s.namespacedRef) || %s.namespacedRef.name != self.metadata.name", message="%s must not reference the %s itself"`,
			p, p, p, ref.JSONFieldName, entityName,
		))
	}

	var buf strings.Builder
	data := struct {
		EntityName                string
		Schema                    *parser.Schema
		APIGroup                  string
		APIVersion                string
		NeedsJSONImport           bool
		HasUnionTypes             bool
		ObjectRefImport           *config.ImportConfig
		HasRootReconciler         bool
		ImmediateParentDependency *parser.Dependency
		Categories                []string
		SingletonNoID             bool
		References                []TemplateReferenceConfig
		Associations              []TemplateAssociationConfig
		ParentRef                 *config.ParentRefConfig
		ParentRefGoFieldName      string
		ParentRefJSONFieldName    string
		ParentRefCustomTypeName   string
		GatewayRef                *gatewayRefTemplateData
		SetParentIDEntityName     string
		ParentStatusEntityName    string
		EmitParentRefStatusField  bool
		ResponseStatusFields      []config.ResponseStatusFieldConfig
		TrackCreateInputs         bool
		TypeXValidations          []string
		SpecValidations           []string
		// APISpecValidations are the markers configured directly on
		// spec.apiSpec (cel.spec.apiSpec._validations), emitted on the APISpec
		// field, e.g. transition rules spanning a root union's discriminator.
		APISpecValidations        []string
		SupportsMirror            bool
		NeedsCommonV1Alpha1Import bool
		SkipUnchanged             bool
		SyncStatusImport          *config.ImportConfig
		SyncStatusType            string
	}{
		EntityName:                entityName,
		Schema:                    schema,
		APIGroup:                  g.config.APIGroup,
		APIVersion:                g.config.APIVersion,
		NeedsJSONImport:           schemaUsesJSONInCRDTypeFile(g, schema),
		HasUnionTypes:             hasUnionTypes,
		ObjectRefImport:           objectRefImport,
		HasRootReconciler:         hasRootReconciler,
		ImmediateParentDependency: immediateParentDep,
		Categories:                categories,
		SingletonNoID:             isSingletonNoID(schema),
		References:                g.templateReferences(entityName),
		Associations:              g.templateAssociations(entityName),
		ParentRef:                 parentRef,
		ParentRefGoFieldName:      parentRefGoFieldName,
		ParentRefJSONFieldName:    parentRefJSONName,
		ParentRefCustomTypeName:   parentRefCustomTypeName,
		GatewayRef:                gatewayRef,
		SetParentIDEntityName:     setParentIDEntityName,
		ParentStatusEntityName:    parentStatusEntityName,
		EmitParentRefStatusField:  emitParentRefStatusField,
		ResponseStatusFields:      responseStatusFields,
		TrackCreateInputs:         trackCreateInputs,
		TypeXValidations:          typeXValidations,
		SpecValidations:           optionalFieldValidations(g.getSpecCursor(entityName)),
		APISpecValidations:        optionalFieldValidations(apiSpecCursor),
		SupportsMirror:            g.entitySupportsMirror(entityName),
		NeedsCommonV1Alpha1Import: g.needsCommonV1Alpha1Import(entityName, objectRefImport),
		SkipUnchanged:             g.entitySkipsUnchangedUpdates(entityName),
		SyncStatusImport:          g.syncStatusImport(),
		SyncStatusType:            g.syncStatusTypeName(),
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}

	emittedInlineAndUnionTypes := make(map[string]bool)

	var nestedInlineTypes strings.Builder
	g.writeNestedInlineTypes(&nestedInlineTypes, schema.Properties, emittedInlineAndUnionTypes, entityName, entityName+"APISpec", apiSpecCursor)
	g.writeDedicatedSensitiveTypesForEntity(&nestedInlineTypes, entityName)
	if nestedInlineTypes.Len() > 0 {
		buf.WriteString("\n")
		buf.WriteString(nestedInlineTypes.String())
	}

	// Generate union types for any oneOf properties
	unionTypes := g.generateUnionTypes(schema, entityName, emittedInlineAndUnionTypes, apiSpecCursor)
	if unionTypes != "" {
		buf.WriteString("\n")
		buf.WriteString(unionTypes)
	}

	apiSpecUnionFields := g.buildCRDAPISpecUnionFieldSpecs(schema)
	for _, ref := range g.templateReferences(entityName) {
		if hasRootOneOf(schema) && ref.OptionalRef {
			// The root-union reference marshaler handles both the union and
			// its sibling fields; the union-only wrapper would drop them.
			apiSpecUnionFields = nil
			break
		}
	}
	if wrapper := emitInlineUnionWrapperMarshalJSON(entityName+"APISpec", apiSpecUnionFields); wrapper != "" {
		buf.WriteString("\n")
		buf.WriteString(wrapper)
	}

	if wrapper := emitUnionWrapperUnmarshalJSON(entityName+"APISpec", apiSpecUnionFields); wrapper != "" {
		buf.WriteString("\n")
		buf.WriteString(wrapper)
	}

	// Post-process to remove trailing empty lines before closing braces in structs
	result := fixTrailingEmptyLines(buf.String())

	return result, nil
}

func (g *Generator) generateCRDTypeTests(entityName string, schema *parser.Schema) string {
	unionSpecs := g.buildCRDAPISpecUnionFieldSpecs(schema)
	var wrapperSpecs []unionWrapperTestSpec
	if len(unionSpecs) > 0 {
		wrapperSpecs = []unionWrapperTestSpec{{
			StructTypeName: entityName + "APISpec",
			Fields:         unionSpecs,
		}}
	}
	return emitUnionTests(g.config.APIVersion, unionSpecs, wrapperSpecs, []string{entityName + "APISpec"})
}

func (g *Generator) generateSchemaTypesTests(refs map[string]bool, parsed *parser.ParsedSpec) string {
	refNames := make([]string, 0, len(refs))
	for refName := range refs {
		refNames = append(refNames, refName)
	}
	sort.Strings(refNames)

	unionSpecs := make([]unionFieldSpec, 0)
	seenUnionTypes := make(map[string]struct{})
	wrapperSpecs := make([]unionWrapperTestSpec, 0)
	var marshalTestTypes []string

	for _, refName := range refNames {
		schema, ok := parsed.Schemas[refName]
		if !ok {
			continue
		}

		goName := fixInitialisms(refName)

		if len(schema.Properties) > 0 {
			marshalTestTypes = append(marshalTestTypes, goName)
		}

		// A schema with both root-level oneOf and its own properties is flattened
		// into a plain struct by generateSchemaTypes (its "len(schema.Properties) > 0"
		// case takes priority over the discriminated-union case), so it gets no
		// MarshalJSON/UnmarshalJSON. Only emit root-union tests when the type
		// generator actually produced a union wrapper, i.e. when there are no
		// properties alongside the oneOf.
		if len(schema.Properties) == 0 && hasRefVariants(schema.OneOf) && schema.Discriminator != "" {
			rootSpec := g.buildUnionFieldSpec(goName, goName, refName, &parser.Property{
				Name:                 goName,
				OneOf:                schema.OneOf,
				Discriminator:        schema.Discriminator,
				DiscriminatorMapping: schema.DiscriminatorMapping,
			})
			unionSpecs = appendUniqueUnionFieldSpec(unionSpecs, seenUnionTypes, rootSpec)
		}

		// Exclude fields ref-ified by schemaTypeRefFields: writeSchemaTypeField
		// already swapped those to the generated ref struct type (e.g.
		// *EventGatewaySchemaRegistryRef), so no oneOf sub-type or its
		// MarshalJSON/UnmarshalJSON test should be generated for them (mirrors
		// the same exclusion in generateSchemaTypes).
		refFieldsForType := g.schemaTypeRefFields()[goName]
		unionTestProps := make([]*parser.Property, 0, len(schema.Properties))
		for _, prop := range schema.Properties {
			if refFieldsForType[jsonName(prop.Name)] != "" {
				continue
			}
			unionTestProps = append(unionTestProps, prop)
		}
		fields := g.buildUnionFieldSpecs(unionTestProps, goName)
		if len(fields) == 0 {
			continue
		}
		for _, field := range fields {
			unionSpecs = appendUniqueUnionFieldSpec(unionSpecs, seenUnionTypes, field)
		}
		wrapperSpecs = append(wrapperSpecs, unionWrapperTestSpec{
			StructTypeName: goName,
			Fields:         fields,
		})
	}

	return emitUnionTests(g.config.APIVersion, unionSpecs, wrapperSpecs, marshalTestTypes)
}

func (g *Generator) generateCRDFuncs(name string, schema *parser.Schema) (string, error) {
	entityName := parser.GetEntityNameFromType(name)
	rc := g.config.ReconcilerConfig[entityName]
	isReconcilerRoot := false
	if rc != nil {
		isReconcilerRoot = rc.GetIsRoot()
	}
	rootRefDependency := rootRefDependency(schema)

	var (
		funcsParentRef               *config.ParentRefConfig
		funcsParentRefGoFieldName    string
		funcsParentRefCustomTypeName string
		funcsSetParentIDEntityName   string
		funcsParentStatusEntityName  string
		emitParentRefStatusField     bool
	)
	if rc != nil && rc.ParentRef != nil {
		funcsParentRef = rc.ParentRef
		funcsParentRefGoFieldName = goFieldName(rc.ParentRef.FieldName)
		funcsParentRefCustomTypeName = rc.ParentRef.TypeName
		funcsSetParentIDEntityName = rc.ParentEntityKind()
		funcsParentStatusEntityName = parentRefStatusEntityName(rootRefDependency, rc)
		emitParentRefStatusField = shouldEmitParentRefStatusField(rootRefDependency, rc)
	}

	imports := make([]*config.ImportConfig, 0, 3)
	imports = appendUniqueImportConfig(imports, defaultKonnectStatusImport())
	imports = appendUniqueImportConfig(imports, &config.ImportConfig{
		Alias: "metav1",
		Path:  "k8s.io/apimachinery/pkg/apis/meta/v1",
	})
	if (rootRefDependency != nil || funcsParentRef != nil) && g.objectRefImported() {
		imports = appendUniqueImportConfig(imports, g.config.CommonTypes.ObjectRef.Import)
	}
	if rootRefDependency != nil {
		imports = appendUniqueImportConfig(imports, &config.ImportConfig{
			Path: "k8s.io/apimachinery/pkg/runtime/schema",
		})
	}
	if isReconcilerRoot {
		imports = appendUniqueImportConfig(imports, &config.ImportConfig{
			Alias: defaultKonnectStatusAlias,
			Path:  defaultKonnectStatusPackage,
		})
	}
	if g.entityHasReferences(entityName) && g.objectRefImported() {
		imports = appendUniqueImportConfig(imports, g.config.CommonTypes.ObjectRef.Import)
	}
	supportsMirror := g.entitySupportsMirror(entityName)
	if supportsMirror {
		imports = appendUniqueImportConfig(imports, &config.ImportConfig{
			Alias: "commonv1alpha1",
			Path:  "github.com/kong/kong-operator/v2/api/common/v1alpha1",
		})
		imports = appendUniqueImportConfig(imports, &config.ImportConfig{
			Alias: defaultKonnectStatusAlias,
			Path:  defaultKonnectStatusPackage,
		})
	}
	skipUnchanged := g.entitySkipsUnchangedUpdates(entityName)
	if skipUnchanged {
		imports = appendUniqueImportConfig(imports, g.syncStatusImport())
	}

	funcsFuncMap := template.FuncMap{
		"lowerCamel":  lowerCamelCase,
		"goFieldName": goFieldName,
	}
	tmpl := template.Must(template.New("crdFuncs").Funcs(funcsFuncMap).Parse(crdFuncsTemplate))

	// Compute ancestor-chain data for GetAncestorIDs / SetAncestorID.
	// AncestorEntityTypes maps each OpenAPI-derived dependency (in URL order)
	// to its GVK Kind string. For single-dep entities without a parentRef override,
	// this defaults to [ParentKind]. For entities with a parentRef override, the
	// caller must supply AncestorEntityTypes in the reconciler config.
	parentKindForFuncs := func() string {
		if rootRefDependency == nil {
			return ""
		}
		if rc != nil && rc.ParentEntityKind() != "" {
			return rc.ParentEntityKind()
		}
		return refConditionEntityName(rootRefDependency)
	}()
	parentGroupForFuncs := func() string {
		if rootRefDependency == nil {
			return ""
		}
		if rc == nil {
			return g.config.APIGroup
		}
		return rc.ParentEntityGroup(g.config.APIGroup)
	}()
	ancestorEntityTypes := func() []string {
		if len(schema.Dependencies) == 0 {
			return nil
		}
		if rc != nil && len(rc.AncestorEntityKinds()) > 0 {
			return rc.AncestorEntityKinds()
		}
		if len(schema.Dependencies) == 1 {
			return []string{parentKindForFuncs}
		}
		return nil
	}()
	var ancestorDependencies []*parser.Dependency
	if len(ancestorEntityTypes) > 0 && len(ancestorEntityTypes) <= len(schema.Dependencies) {
		ancestorDependencies = schema.Dependencies[:len(ancestorEntityTypes)]
	}

	var buf strings.Builder
	data := struct {
		EntityName                         string
		APIVersion                         string
		Imports                            []*config.ImportConfig
		KonnectStatusType                  string
		KonnectLabelsField                 *konnectLabelsField
		Dependencies                       []*parser.Dependency
		RootRefDependency                  *parser.Dependency
		RootRefAccessorEntityName          string
		RootRefTypeName                    string
		RefConditionPrefix                 string
		IsReconcilerRoot                   bool
		KonnectAPIAuthConfigurationRefType string
		ParentKind                         string
		ParentGroup                        string
		ParentEntityVersion                string
		References                         []TemplateReferenceConfig
		ObjectRefTypeName                  string
		ParentRef                          *config.ParentRefConfig
		ParentRefGoFieldName               string
		ParentRefCustomTypeName            string
		GatewayRef                         *gatewayRefTemplateData
		SetParentIDEntityName              string
		ParentStatusEntityName             string
		EmitParentRefStatusField           bool
		AncestorDependencies               []*parser.Dependency
		AncestorEntityTypes                []string
		SingletonNoID                      bool
		SupportsMirror                     bool
		NameAccessor                       *TemplateNameAccessor
		SkipUnchanged                      bool
		SyncStatusType                     string
		SyncPayloadSecretBearing           bool
	}{
		EntityName:                entityName,
		APIVersion:                g.config.APIVersion,
		Imports:                   imports,
		KonnectStatusType:         defaultKonnectStatusQualifiedTypeName(),
		KonnectLabelsField:        g.konnectLabelsField(schema),
		Dependencies:              schema.Dependencies,
		RootRefDependency:         rootRefDependency,
		RootRefAccessorEntityName: rootRefAccessorEntityName(rootRefDependency),
		RootRefTypeName:           g.objectRefTypeName(),
		RefConditionPrefix: func() string {
			if rootRefDependency == nil {
				return ""
			}
			if prefix := refConditionEntityName(rootRefDependency); prefix == "ControlPlane" {
				return prefix
			}
			if funcsParentRef != nil && rc != nil && rc.ParentEntityKind() != "" {
				return rc.ParentEntityKind()
			}
			return refConditionEntityName(rootRefDependency)
		}(),
		IsReconcilerRoot:                   isReconcilerRoot,
		KonnectAPIAuthConfigurationRefType: defaultKonnectStatusAlias + ".ControlPlaneKonnectAPIAuthConfigurationRef",
		ParentKind:                         parentKindForFuncs,
		ParentGroup:                        parentGroupForFuncs,
		ParentEntityVersion: func() string {
			if rc == nil || rc.ParentEntityGVK == nil || rc.ParentEntityGVK.Version == "" {
				return ""
			}
			return rc.ParentEntityGVK.Version
		}(),
		References:               g.templateReferences(entityName),
		ObjectRefTypeName:        g.objectRefTypeName(),
		ParentRef:                funcsParentRef,
		ParentRefGoFieldName:     funcsParentRefGoFieldName,
		ParentRefCustomTypeName:  funcsParentRefCustomTypeName,
		GatewayRef:               g.gatewayRefData(rc, rootRefDependency),
		SetParentIDEntityName:    funcsSetParentIDEntityName,
		ParentStatusEntityName:   funcsParentStatusEntityName,
		EmitParentRefStatusField: emitParentRefStatusField,
		AncestorDependencies:     ancestorDependencies,
		AncestorEntityTypes:      ancestorEntityTypes,
		SingletonNoID:            isSingletonNoID(schema),
		SupportsMirror:           supportsMirror,
		NameAccessor:             g.entityNameAccessor(schema),
		SkipUnchanged:            skipUnchanged,
		SyncStatusType:           g.syncStatusTypeName(),
		SyncPayloadSecretBearing: g.entitySyncPayloadSecretBearing(entityName),
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}

	return fixTrailingEmptyLines(buf.String()), nil
}

// rootRefDependency returns the immediate (last) parent dependency — the one
// that drives Spec.<X>Ref, the GetXxxRef accessor, and the auth-ref lookup.
// For single-parent entities this is the only dependency. For multi-parent
// entities (e.g. EventGatewayListenerPolicy) this is the innermost parent
// (e.g. EventGatewayListener), NOT the outermost.
func rootRefDependency(schema *parser.Schema) *parser.Dependency {
	if len(schema.Dependencies) == 0 {
		return nil
	}
	return schema.Dependencies[len(schema.Dependencies)-1]
}

// parentRefImmutableFieldName returns the JSON name of the spec field holding
// the parent reference, which the generated type marks immutable once the
// entity is Programmed. It mirrors the template's choice between the
// config-driven parentRef override and the OpenAPI-derived parent dependency,
// and returns "" for root entities that have no parent reference at all.
func parentRefImmutableFieldName(parentRef *config.ParentRefConfig, immediateParentDep *parser.Dependency) string {
	if parentRef != nil {
		return parentRef.FieldName
	}
	if immediateParentDep != nil {
		return immediateParentDep.JSONName
	}
	return ""
}

// gatewayRefTemplateData describes the GatewayRef typed parent reference
// field an entity carries next to its OpenAPI-derived (legacy) parent ref
// field, see config.GatewayRefConfig.
type gatewayRefTemplateData struct {
	// GoFieldName and JSONFieldName name the GatewayRef field, e.g.
	// "ParentRef" and "parentRef".
	GoFieldName   string
	JSONFieldName string
	// LegacyGoFieldName and LegacyJSONFieldName name the OpenAPI-derived
	// ObjectRef field, e.g. "GatewayRef" and "gatewayRef".
	LegacyGoFieldName   string
	LegacyJSONFieldName string
	// TypeName is the qualified Go type of the field, e.g.
	// "commonv1alpha1.GatewayRef".
	TypeName string
	// KonnectGroup and KonnectKind identify the Konnect gateway, the only
	// one the legacy field can reference.
	KonnectGroup string
	KonnectKind  string
	// AdditionalKinds are the other gateways the field can reference.
	AdditionalKinds []config.EntityGVKConfig
}

// gatewayRefData returns the gatewayRefTemplateData for an entity, or nil when
// the entity has no gatewayRef configured.
func (g *Generator) gatewayRefData(rc *config.ReconcilerConfig, dep *parser.Dependency) *gatewayRefTemplateData {
	if rc == nil || rc.GatewayRef == nil || dep == nil {
		return nil
	}
	typeName := "GatewayRef"
	if g.objectRefImported() {
		typeName = g.importedTypePrefix() + typeName
	}
	return &gatewayRefTemplateData{
		GoFieldName:         goFieldName(rc.GatewayRef.FieldName),
		JSONFieldName:       rc.GatewayRef.FieldName,
		LegacyGoFieldName:   dep.FieldName,
		LegacyJSONFieldName: dep.JSONName,
		TypeName:            typeName,
		KonnectGroup:        rc.ParentEntityGVK.Group,
		KonnectKind:         rc.ParentEntityGVK.Kind,
		AdditionalKinds:     rc.GatewayRef.AdditionalKinds,
	}
}

// FieldXValidation returns the CEL marker, emitted on the GatewayRef field,
// that restricts it to the group and kind pairs the entity supports.
func (d *gatewayRefTemplateData) FieldXValidation() string {
	pairs := []string{fmt.Sprintf("(self.group == '%s' && self.kind == '%s')", d.KonnectGroup, d.KonnectKind)}
	names := []string{d.KonnectGroup + "/" + d.KonnectKind}
	for _, gvk := range d.AdditionalKinds {
		pairs = append(pairs, fmt.Sprintf("(self.group == '%s' && self.kind == '%s')", gvk.Group, gvk.Kind))
		names = append(names, gvk.Group+"/"+gvk.Kind)
	}
	return fmt.Sprintf(
		`+kubebuilder:validation:XValidation:rule="%s", message="%s must reference one of: %s"`,
		strings.Join(pairs, " || "), d.JSONFieldName, strings.Join(names, ", "),
	)
}

// TypeXValidations returns the type-level CEL markers tying the GatewayRef
// field and the legacy parent ref field together:
//
//   - exactly one of the two is set,
//   - the kind of the referenced gateway never changes (the legacy field
//     always references the Konnect kind), when there is more than one kind,
//   - the GatewayRef field is never replaced by the legacy field,
//   - once the entity is Programmed neither field changes, except for replacing
//     the legacy field with a GatewayRef to the same gateway, which is how
//     objects migrate off the legacy field.
func (d *gatewayRefTemplateData) TypeXValidations() []string {
	const notProgrammed = `!has(self.status) || !has(self.status.conditions) || !self.status.conditions.exists(c, c.type == 'Programmed' && c.status == 'True')`
	legacy, field := d.LegacyJSONFieldName, d.JSONFieldName

	kindOf := func(obj string) string {
		return fmt.Sprintf("(has(%[1]s.spec.%[2]s) ? %[1]s.spec.%[2]s.kind : '%[3]s')", obj, field, d.KonnectKind)
	}
	immutable := func(fn string) string {
		return fmt.Sprintf(
			`+kubebuilder:validation:XValidation:rule="!has(self.spec.%[1]s) || !has(oldSelf.spec.%[1]s) || %[2]s || oldSelf.spec.%[1]s == self.spec.%[1]s", message="spec.%[1]s is immutable when an entity is already Programmed"`,
			fn, notProgrammed,
		)
	}
	// sameGateway compares the GatewayRef of fieldObj with the legacy ref of
	// legacyObj. An empty namespace counts as unset, and an unset namespace
	// only matches an unset or empty one: the object's own namespace is not
	// available to CEL. "namespace" is a reserved word in CEL, hence the
	// __namespace__ escaping. The empty namespace is checked with size()
	// because an empty string literal does not survive the marker quoting.
	sameGateway := func(fieldObj, legacyObj string) string {
		f := fieldObj + ".spec." + field
		l := legacyObj + ".spec." + legacy
		return fmt.Sprintf(
			"(has(%[2]s) && has(%[2]s.namespacedRef) && %[1]s.name == %[2]s.namespacedRef.name && (has(%[1]s.__namespace__) ? (has(%[2]s.namespacedRef.__namespace__) && %[1]s.__namespace__ == %[2]s.namespacedRef.__namespace__) : (!has(%[2]s.namespacedRef.__namespace__) || size(%[2]s.namespacedRef.__namespace__) == 0)))",
			f, l,
		)
	}

	rules := []string{
		fmt.Sprintf(
			`+kubebuilder:validation:XValidation:rule="has(self.spec.%[1]s) != has(self.spec.%[2]s)", message="exactly one of spec.%[1]s and spec.%[2]s must be set"`,
			legacy, field,
		),
	}
	if len(d.AdditionalKinds) > 0 {
		rules = append(rules, fmt.Sprintf(
			`+kubebuilder:validation:XValidation:rule="%s == %s", message="the kind of the referenced gateway is immutable"`,
			kindOf("self"), kindOf("oldSelf"),
		))
	}
	return append(rules,
		fmt.Sprintf(
			`+kubebuilder:validation:XValidation:rule="!has(oldSelf.spec.%[1]s) || has(self.spec.%[1]s)", message="spec.%[1]s cannot be replaced by the deprecated spec.%[2]s"`,
			field, legacy,
		),
		immutable(legacy),
		immutable(field),
		fmt.Sprintf(
			`+kubebuilder:validation:XValidation:rule="%[1]s || !has(self.spec.%[2]s) || has(oldSelf.spec.%[2]s) || %[3]s", message="spec.%[4]s can only be replaced by a spec.%[2]s referencing the same gateway, with the same name and namespace as spec.%[4]s, once an entity is already Programmed"`,
			notProgrammed, field, sameGateway("self", "oldSelf"), legacy,
		),
	)
}

// parentRefAllowedKindsXValidation returns the type-level CEL marker that
// restricts the config-driven parent ref field's "kind" to
// parentRef.AllowedKinds.
func parentRefAllowedKindsXValidation(parentRef *config.ParentRefConfig) string {
	quoted := make([]string, 0, len(parentRef.AllowedKinds))
	for _, kind := range parentRef.AllowedKinds {
		quoted = append(quoted, "'"+kind+"'")
	}
	fn := parentRef.FieldName
	return fmt.Sprintf(
		`+kubebuilder:validation:XValidation:rule="!has(self.spec.%s) || !has(self.spec.%s.kind) || self.spec.%s.kind in [%s]", message="spec.%s.kind must be one of: %s"`,
		fn, fn, fn, strings.Join(quoted, ", "), fn, strings.Join(parentRef.AllowedKinds, ", "),
	)
}

func rootRefAccessorEntityName(dep *parser.Dependency) string {
	if dep == nil {
		return ""
	}
	if dep.AccessorEntityName != "" {
		return dep.AccessorEntityName
	}
	return dep.EntityName
}

// refConditionEntityName picks the prefix used for generated ref-condition
// constants from a parent dependency. It prefers the accessor alias (e.g.
// "EventGateway" instead of the raw spec entity "Gateway"), but falls back to
// the entity name when the entity already embeds the accessor as a prefix or
// suffix (e.g. EntityName "EventGatewayListener" with accessor "Listener" stays
// as "EventGatewayListener").
func refConditionEntityName(dep *parser.Dependency) string {
	if dep.AccessorEntityName == "" || dep.AccessorEntityName == dep.EntityName {
		return dep.EntityName
	}
	if strings.HasSuffix(dep.EntityName, dep.AccessorEntityName) || strings.HasPrefix(dep.EntityName, dep.AccessorEntityName) {
		return dep.EntityName
	}
	return dep.AccessorEntityName
}

func parentRefStatusEntityName(dep *parser.Dependency, rc *config.ReconcilerConfig) string {
	if rc == nil || rc.ParentRef == nil {
		return ""
	}
	if rc.ParentRef.ReplacesAPISpecField != "" && rc.ParentEntityKind() != "" {
		return rc.ParentEntityKind()
	}
	if dep != nil {
		return dep.EntityName
	}
	return rc.ParentEntityKind()
}

func shouldEmitParentRefStatusField(dep *parser.Dependency, rc *config.ReconcilerConfig) bool {
	fieldName := parentRefStatusEntityName(dep, rc)
	return fieldName != "" && (dep == nil || fieldName != dep.EntityName)
}

// EntityFilePrefix converts a PascalCase entity name to a lowercase file name
// prefix, inserting an underscore after a leading "Konnect" prefix.
// e.g. "KonnectEventGateway" → "konnect_eventcontrolplane",
//
//	"Portal" → "portal".
func EntityFilePrefix(entityName string) string {
	lower := strings.ToLower(entityName)
	if after, ok := strings.CutPrefix(lower, "konnect"); ok && after != "" {
		return "konnect_" + after
	}
	return lower
}

func generatedFuncsFileName(entityName string) string {
	return "zz_generated_" + EntityFilePrefix(entityName) + "_funcs.go"
}

func appendUniqueImportConfig(imports []*config.ImportConfig, imp *config.ImportConfig) []*config.ImportConfig {
	if imp == nil {
		return imports
	}
	for _, existing := range imports {
		if existing.Path == imp.Path && existing.Alias == imp.Alias {
			return imports
		}
	}
	return append(imports, &config.ImportConfig{
		Alias: imp.Alias,
		Path:  imp.Path,
	})
}

func (g *Generator) konnectLabelsField(schema *parser.Schema) *konnectLabelsField {
	if schema == nil {
		return nil
	}

	for _, prop := range schema.Properties {
		if skipProperty(prop) || prop.Name != "labels" {
			continue
		}

		valueType, ok := g.konnectLabelsValueType(prop)
		if !ok {
			continue
		}

		return &konnectLabelsField{
			FieldName: goFieldName(prop.Name),
			FieldType: g.goType(prop),
			ValueType: valueType,
		}
	}

	return nil
}

func (g *Generator) konnectLabelsValueType(prop *parser.Property) (string, bool) {
	if prop == nil {
		return "", false
	}

	if prop.RefName != "" {
		return fixInitialisms(prop.RefName + "Value"), true
	}

	if prop.AdditionalProperties == nil {
		return "", false
	}

	return g.goType(prop.AdditionalProperties), true
}

// generateUnionTypes generates Go union type structs for properties with oneOf.
// Property-level union type names are prefixed with entityName to avoid
// package-scoped collisions between entities that share a property name
// (e.g. "config").
func (g *Generator) generateUnionTypes(schema *parser.Schema, entityName string, emitted map[string]bool, parentCursor *config.FieldConfig) string {
	var buf strings.Builder

	// Handle root-level oneOf (the schema itself is a union type)
	if len(schema.OneOf) > 0 {
		g.writeUnionTypeDefinition(&buf, buildRootUnionProperty(schema), "", emitted, entityName, parentCursor)
	}

	// Handle property-level oneOf
	for _, prop := range schema.Properties {
		if skipProperty(prop) {
			continue
		}
		if len(prop.OneOf) > 0 {
			g.writeUnionTypeDefinition(&buf, prop, entityName, emitted, entityName, parentCursor.Sub(jsonTagForProperty(prop)))
		}
	}

	return buf.String()
}

// unionVariant holds the generated names for one union variant.
type unionVariant struct {
	discValue string // OAS discriminator value, e.g. "sasl_plain" — used for JSON tag and enum const.
	// requiresMember tells the member must be set when its type is: its
	// schema has required fields, or the arm is flattened onto a value.
	requiresMember bool
	fieldName      string           // Go field name used by the wrapper.
	goTypeName     string           // Go type name used by the wrapper field.
	source         *parser.Property // Original property schema, used for anonymous inline members.
	// flattened is true when this anonymous variant's single nested property is
	// used directly as the wrapper field's type instead of a synthetic
	// single-field wrapper struct (avoids e.g. route.model.pathAliases.pathAliases).
	flattened bool
	// flattenedNilable is true when the flattened type is already nil-able
	// (slice/map) so the wrapper field is declared without a pointer, per
	// Kubernetes API conventions against pointers to slices/maps.
	flattenedNilable bool
	// flattenedInner is the single field flattened onto the wrapper. It is the
	// only field of the flattened arm.
	flattenedInner *parser.Property
}

// buildUnionVariants builds the ordered list of variants for a property-level oneOf
// union. Uses the OAS discriminator mapping when present (for correct snake_case
// values); falls back to extractVariantNames when no discriminator is available.
//
// When unionTypeName is opted into g.config.OneOfVariantNamesFromTitle, an
// anonymous variant (no $ref) with a non-empty OAS title is named from that
// title exactly like a $ref variant is named from its ref name — reusing the
// same dedup/cleanup pipeline (extractVariantNames et al.) — instead of the
// generic Variant1/Variant2/... fallback. Such a variant whose schema has
// exactly one nested property is additionally flattened (see unionVariant.flattened).

// unionVariantFlattenExceptions lists OAS union schemas whose arms stay nested
// ({type: X, x: {x: ...}}) instead of being flattened onto the union wrapper.
// Flattening is the default: an arm that is only {key: value}, where key is the
// arm's own name, becomes the wrapper field directly (e.g. {type: allow,
// allow: [...]}), so new unions get the compact shape. Existing unions listed
// here keep their shipped shape until they can be migrated.
var unionVariantFlattenExceptions = map[string]bool{
	// AIGatewayACLS backs AIGatewayAgent/AIGatewayModel access.acls. Existing
	// CRs and Chainsaw manifests still use the nested shape
	// {type: allow, allow: {allow: [...]}}.
	"AIGatewayACLS": true,
}

// legacyOptionalDiscriminatorUnions lists unions whose CRs may already exist in
// the pre-union shape, i.e. an object holding the former plain struct's fields
// with no discriminator (AIGatewayMCPServer access.acls used to be a plain
// {allow, deny, allowWhen, denyWhen} object). Their discriminator is optional so
// those CRs stay writable, and their generated code round-trips the shape.
//
// shortcut: a legacy object with several members keeps them all through the
// on-prem path, but the Konnect SDK union carries one member, so only the first
// one reaches Konnect. Split such a CR before moving it to Konnect.
var legacyOptionalDiscriminatorUnions = map[string]bool{
	"AIGatewayMCPServerListenerConsumerAcls": true,
	"AIGatewayMCPServerListenerOauthAcls":    true,
}

// flattenableUnionVariantField returns a $ref union arm's only non-skipped
// field when that field's JSON name is the arm's own name, i.e. the arm adds
// no structure beyond {key: value}. Such an arm is flattened onto the union
// wrapper instead of generating a nested single-field struct. unionRefName is
// the union schema the arm belongs to, used for the keep-nested exceptions.
func (g *Generator) flattenableUnionVariantField(unionRefName, variantRefName, discValue, discriminator string) *parser.Property {
	// Only unions reached through a named $ref are eligible: inline unions
	// (including the synthetic root-union wrapper) keep their existing shape.
	if unionRefName == "" || variantRefName == "" || g.parsed == nil || unionVariantFlattenExceptions[unionRefName] {
		return nil
	}
	schema := g.parsed.Schemas[variantRefName]
	if schema == nil {
		return nil
	}
	var inner *parser.Property
	for _, p := range schema.Properties {
		if g.shouldSkipSchemaProperty(variantRefName, p) {
			continue
		}
		if inner != nil {
			return nil
		}
		inner = p
	}
	if inner == nil || inner.Name == discriminator || jsonName(inner.Name) != jsonName(discValue) {
		return nil
	}
	return inner
}

// allRefUnionVariantsFlattenable reports whether every arm of prop is a $ref
// that flattenableUnionVariantField accepts. Flattening is all-or-nothing so a
// union never mixes flattened and nested arms.
func (g *Generator) allRefUnionVariantsFlattenable(prop *parser.Property) bool {
	if len(prop.OneOf) == 0 {
		return false
	}
	rawNames := make([]string, 0, len(prop.OneOf))
	for _, v := range prop.OneOf {
		name := v.Name
		if v.RefName != "" {
			name = v.RefName
		}
		rawNames = append(rawNames, name)
	}
	discValues := uniqueUnionDiscriminatorValues(rawNames)
	for i, v := range prop.OneOf {
		if g.flattenableUnionVariantField(prop.RefName, v.RefName, discValues[i], prop.Discriminator) == nil {
			return false
		}
	}
	return true
}

func (g *Generator) buildUnionVariants(prop *parser.Property, unionTypeName string) []unionVariant {
	titleNames := g.config.OneOfVariantNamesFromTitle[unionTypeName]

	if len(prop.DiscriminatorMapping) > 0 {
		values := make([]string, 0, len(prop.DiscriminatorMapping))
		for v := range prop.DiscriminatorMapping {
			values = append(values, v)
		}
		sort.Strings(values)
		rawRefNames := make([]string, 0, len(values))
		for _, v := range values {
			rawRefNames = append(rawRefNames, prop.DiscriminatorMapping[v])
		}
		fieldNames := uniqueUnionFieldNames(rawRefNames)
		variants := make([]unionVariant, 0, len(values))
		for i, v := range values {
			refName := prop.DiscriminatorMapping[v]
			variants = append(variants, unionVariant{
				discValue:      v,
				fieldName:      fixInitialisms(goFieldName(fieldNames[i])),
				goTypeName:     fixInitialisms(refName),
				requiresMember: g.unionMemberHasRequiredFields(refName, nil, prop.Discriminator),
			})
		}
		return variants
	}

	rawNames := make([]string, 0, len(prop.OneOf))
	for _, v := range prop.OneOf {
		name := v.Name
		switch {
		case v.RefName != "":
			name = v.RefName
		case titleNames && v.Title != "":
			name = v.Title
		}
		rawNames = append(rawNames, name)
	}
	discValues := uniqueUnionDiscriminatorValues(rawNames)
	fieldNames := uniqueUnionFieldNames(rawNames)
	flattenRefArms := g.allRefUnionVariantsFlattenable(prop)
	variants := make([]unionVariant, 0, len(prop.OneOf))
	for i, v := range prop.OneOf {
		fieldName := fixInitialisms(goFieldName(fieldNames[i]))
		goTypeName := anonymousUnionVariantTypeName(unionTypeName, fieldName)
		switch {
		case v.RefName != "":
			goTypeName = fixInitialisms(v.RefName)
		case titleNames && v.Title != "":
			goTypeName = fixInitialisms(goFieldName(v.Title))
		}

		// A titled anonymous variant whose OAS schema has exactly one nested
		// property (the common "match by a single field" shape, e.g.
		// AIGatewayModelRouteConfigPathAliases{path_aliases}) is flattened:
		// the wrapper field uses that property's own Go type directly instead
		// of a synthetic single-field wrapper struct, avoiding a doubled JSON
		// key like route.model.pathAliases.pathAliases.
		var flattened, flattenedNilable bool
		var flattenedInner *parser.Property
		if v.RefName == "" && titleNames && v.Title != "" && len(v.Properties) == 1 {
			flattenedInner = v.Properties[0]
		} else if flattenRefArms {
			flattenedInner = g.flattenableUnionVariantField(prop.RefName, v.RefName, discValues[i], prop.Discriminator)
		}
		if flattenedInner != nil {
			goTypeName = g.goType(flattenedInner)
			flattened = true
			flattenedNilable = flattenedInner.Type == "array" ||
				(flattenedInner.Type == "object" && flattenedInner.AdditionalProperties != nil)
		}

		variants = append(variants, unionVariant{
			discValue:        discValues[i],
			fieldName:        fieldName,
			goTypeName:       goTypeName,
			source:           v,
			flattened:        flattened,
			flattenedNilable: flattenedNilable,
			flattenedInner:   flattenedInner,
			requiresMember:   flattened || g.unionMemberHasRequiredFields(v.RefName, v, prop.Discriminator),
		})
	}
	return variants
}

// generateUnionType generates a single union type struct for a property-level oneOf.
// typeNamePrefix is prepended to the generated Go type name to avoid
// package-scoped collisions for common property names like "config".
func (g *Generator) generateUnionType(prop *parser.Property, typeNamePrefix string) string {
	typeName := generatedUnionTypeName(prop, typeNamePrefix)
	variants := g.buildUnionVariants(prop, typeName)
	g.applyFlattenedVariantRefTypes(typeName, variants)
	return emitDiscriminatedUnionCode(typeName, prop.Name, unionDiscriminatorJSONName(prop), variants, g.config.Validation)
}

// applyFlattenedVariantRefTypes swaps a flattened variant's OAS-derived type
// (typically []string) for the generated CR reference slice, mirroring
// writeSchemaTypeField's ref handling.
func (g *Generator) applyFlattenedVariantRefTypes(unionTypeName string, variants []unionVariant) {
	var refFields map[string]string
	for i := range variants {
		v := &variants[i]
		if !v.flattened || v.flattenedInner == nil {
			continue
		}
		inner := v.flattenedInner
		if refFields == nil {
			refFields = g.schemaTypeRefFields()[unionTypeName]
		}
		refType := refFields[jsonName(inner.Name)]
		if refType == "" {
			continue
		}
		if inner.Type == "array" {
			v.goTypeName = "[]" + refType
		} else {
			v.goTypeName = refType
		}
	}
}

func (g *Generator) writeUnionTypeDefinition(buf *strings.Builder, prop *parser.Property, typeNamePrefix string, emitted map[string]bool, entityName string, parentCursor *config.FieldConfig) {
	if prop == nil || len(prop.OneOf) == 0 {
		return
	}

	unionTypeName := generatedUnionTypeName(prop, typeNamePrefix)
	g.writeAnonymousUnionVariantTypes(buf, prop, unionTypeName, emitted, entityName, parentCursor)

	if emitted[unionTypeName] {
		return
	}
	emitted[unionTypeName] = true
	buf.WriteString(g.generateUnionType(prop, typeNamePrefix))
}

func (g *Generator) writeAnonymousUnionVariantTypes(buf *strings.Builder, prop *parser.Property, unionTypeName string, emitted map[string]bool, entityName string, parentCursor *config.FieldConfig) {
	for _, variant := range g.buildUnionVariants(prop, unionTypeName) {
		if variant.source == nil || variant.source.RefName != "" {
			continue
		}
		g.writeAnonymousUnionVariantType(buf, variant, emitted, entityName, parentCursor.Sub(jsonName(variant.discValue)), prop.Discriminator)
	}
}

func (g *Generator) writeAnonymousUnionVariantType(buf *strings.Builder, variant unionVariant, emitted map[string]bool, entityName string, parentCursor *config.FieldConfig, parentDiscriminator string) {
	if variant.source == nil {
		return
	}
	if variant.flattened {
		// The wrapper field already uses the single nested property's own
		// (possibly built-in) Go type directly — no standalone type to define.
		return
	}
	if emitted[variant.goTypeName] {
		return
	}
	emitted[variant.goTypeName] = true

	if !isInlineObjectWithProperties(variant.source) {
		buf.WriteString(formatSchemaComment(variant.goTypeName, variant.source.Description))
		fmt.Fprintf(buf, "type %s %s\n\n", variant.goTypeName, anonymousUnionVariantGoType(variant.source))
		return
	}

	buf.WriteString(formatSchemaComment(variant.goTypeName, variant.source.Description))
	fmt.Fprintf(buf, "type %s struct {\n", variant.goTypeName)
	for _, nested := range variant.source.Properties {
		if g.shouldSkipSchemaProperty(variant.goTypeName, nested) || (parentDiscriminator != "" && nested.Name == parentDiscriminator) {
			continue
		}
		g.writeSchemaTypeField(buf, nested, variant.goTypeName, parentCursor)
	}
	buf.WriteString("}\n\n")

	g.writeNestedInlineTypes(buf, variant.source.Properties, emitted, entityName, variant.goTypeName, parentCursor)
	for _, nested := range variant.source.Properties {
		if g.shouldSkipSchemaProperty(variant.goTypeName, nested) || len(nested.OneOf) == 0 {
			continue
		}
		g.writeUnionTypeDefinition(buf, nested, variant.goTypeName, emitted, entityName, parentCursor.Sub(jsonTagForProperty(nested)))
	}
	if wrapper := emitUnionWrapperUnmarshalJSON(variant.goTypeName, g.buildUnionFieldSpecs(variant.source.Properties, variant.goTypeName)); wrapper != "" {
		buf.WriteString(wrapper)
	}
}

func anonymousUnionVariantGoType(prop *parser.Property) string {
	if prop == nil {
		return "any"
	}

	switch prop.Type {
	case "string":
		return "string"
	case "integer":
		switch prop.Format {
		case "int32":
			return "int32"
		case "int64":
			return "int64"
		default:
			return "int"
		}
	case "number":
		switch prop.Format {
		case "float":
			return "float32"
		case "double":
			return "float64"
		default:
			return "float64"
		}
	case "boolean":
		return "string"
	case "array":
		if prop.Items == nil {
			return "[]any"
		}
		return "[]" + anonymousUnionVariantGoType(prop.Items)
	case "object":
		if prop.AdditionalProperties != nil {
			return "map[string]" + anonymousUnionVariantGoType(prop.AdditionalProperties)
		}
		return "apiextensionsv1.JSON"
	default:
		return "any"
	}
}

type unionFieldVariant struct {
	DiscValue   string
	FieldName   string
	TypeConst   string
	TestPayload string
}

type unionFieldSpec struct {
	FieldName              string
	JSONName               string
	Inline                 bool
	TypeName               string
	DiscriminatorJSONName  string
	DiscriminatorFieldName string
	Variants               []unionFieldVariant
}

type unionWrapperTestSpec struct {
	StructTypeName string
	Fields         []unionFieldSpec
}

func (s unionWrapperTestSpec) inlineField() (unionFieldSpec, bool) {
	for _, field := range s.Fields {
		if field.Inline {
			return field, true
		}
	}
	return unionFieldSpec{}, false
}

func buildRootUnionProperty(schema *parser.Schema) *parser.Property {
	entityName := parser.GetEntityNameFromType(schema.Name)
	return &parser.Property{
		Name:                 entityName + "Config",
		OneOf:                schema.OneOf,
		Discriminator:        schema.Discriminator,
		DiscriminatorMapping: schema.DiscriminatorMapping,
	}
}

func generatedUnionTypeName(prop *parser.Property, typeNamePrefix string) string {
	return typeNamePrefix + goFieldName(prop.Name)
}

func buildUnionFieldVariants(variants []unionVariant, typeName string) []unionFieldVariant {
	result := make([]unionFieldVariant, 0, len(variants))
	for _, v := range variants {
		result = append(result, unionFieldVariant{
			DiscValue:   v.discValue,
			FieldName:   v.fieldName,
			TypeConst:   typeName + "Type" + v.fieldName,
			TestPayload: unionVariantTestPayload(v),
		})
	}

	return result
}

// unionVariantTestPayload returns a JSON literal that round-trips into
// v's wrapper field. For a flattened variant (see unionVariant.flattened) the
// payload must match the shape of the inner property's own type (e.g. "[]"
// for a flattened array), not the discarded wrapper struct's shape.
func unionVariantTestPayload(v unionVariant) string {
	prop := v.source
	if v.flattened && v.flattenedInner != nil {
		prop = v.flattenedInner
	}
	if prop == nil || isInlineObjectWithProperties(prop) {
		return "{}"
	}

	switch prop.Type {
	case "array":
		return "[]"
	case "string", "boolean":
		return `""`
	case "integer", "number":
		return "0"
	case "object":
		return "{}"
	default:
		return "{}"
	}
}

func (g *Generator) buildUnionFieldSpec(fieldName, typeName, jsonName string, prop *parser.Property) unionFieldSpec {
	discriminatorJSONName := unionDiscriminatorJSONName(prop)
	return unionFieldSpec{
		FieldName:              fieldName,
		JSONName:               jsonName,
		Inline:                 jsonName == "",
		TypeName:               typeName,
		DiscriminatorJSONName:  discriminatorJSONName,
		DiscriminatorFieldName: fixInitialisms(goFieldName(discriminatorJSONName)),
		Variants:               buildUnionFieldVariants(g.buildUnionVariants(prop, typeName), typeName),
	}
}

func unionDiscriminatorJSONName(prop *parser.Property) string {
	if prop != nil && prop.Discriminator != "" {
		return jsonName(prop.Discriminator)
	}
	return "type"
}

func (g *Generator) buildUnionFieldSpecs(props []*parser.Property, typeNamePrefix string) []unionFieldSpec {
	fields := make([]unionFieldSpec, 0)
	for _, prop := range props {
		// A field omitted from the type (see SchemaFieldOmissions) has no
		// union to decode.
		if g.shouldSkipSchemaProperty(typeNamePrefix, prop) || len(prop.OneOf) == 0 {
			continue
		}
		fields = append(fields, g.buildUnionFieldSpec(
			goFieldName(prop.Name),
			generatedUnionTypeName(prop, typeNamePrefix),
			prop.Name,
			prop,
		))
	}
	return fields
}

func (g *Generator) buildCRDAPISpecUnionFieldSpecs(schema *parser.Schema) []unionFieldSpec {
	fields := make([]unionFieldSpec, 0, len(schema.Properties)+1)
	if len(schema.OneOf) > 0 {
		rootProp := buildRootUnionProperty(schema)
		typeName := generatedUnionTypeName(rootProp, "")
		fields = append(fields, g.buildUnionFieldSpec(typeName, typeName, "", rootProp))
	}
	fields = append(fields, g.buildUnionFieldSpecs(schema.Properties, parser.GetEntityNameFromType(schema.Name))...)
	return fields
}

func appendUniqueUnionFieldSpec(dst []unionFieldSpec, seen map[string]struct{}, spec unionFieldSpec) []unionFieldSpec {
	if _, ok := seen[spec.TypeName]; ok {
		return dst
	}
	seen[spec.TypeName] = struct{}{}
	return append(dst, spec)
}

func emitInlineUnionWrapperMarshalJSON(structTypeName string, fields []unionFieldSpec) string {
	var inlineField *unionFieldSpec
	for i := range fields {
		if fields[i].Inline {
			inlineField = &fields[i]
			break
		}
	}
	if inlineField == nil {
		return ""
	}

	var buf strings.Builder
	buf.WriteString("// MarshalJSON implements json.Marshaler.\n")
	fmt.Fprintf(&buf, "func (s *%s) MarshalJSON() ([]byte, error) {\n", structTypeName)
	buf.WriteString("\tif s == nil {\n")
	buf.WriteString("\t\treturn []byte(\"null\"), nil\n")
	buf.WriteString("\t}\n")
	fmt.Fprintf(&buf, "\tif s.%s == nil {\n", inlineField.FieldName)
	buf.WriteString("\t\treturn []byte(\"{}\"), nil\n")
	buf.WriteString("\t}\n")
	fmt.Fprintf(&buf, "\tdata, err := json.Marshal(s.%s)\n", inlineField.FieldName)
	buf.WriteString("\tif err != nil {\n")
	fmt.Fprintf(&buf, "\t\treturn nil, fmt.Errorf(\"marshaling %s: %%w\", err)\n", structTypeName)
	buf.WriteString("\t}\n")
	buf.WriteString("\treturn data, nil\n")
	buf.WriteString("}\n\n")

	return buf.String()
}

func emitUnionWrapperUnmarshalJSON(structTypeName string, fields []unionFieldSpec) string {
	if len(fields) == 0 {
		return ""
	}

	var buf strings.Builder
	fmt.Fprintf(&buf, "// UnmarshalJSON implements json.Unmarshaler.\n")
	fmt.Fprintf(&buf, "func (s *%s) UnmarshalJSON(data []byte) error {\n", structTypeName)
	fmt.Fprintf(&buf, "\tif s == nil {\n")
	fmt.Fprintf(&buf, "\t\treturn fmt.Errorf(\"unmarshaling %s: nil receiver\")\n", structTypeName)
	buf.WriteString("\t}\n")
	fmt.Fprintf(&buf, "\ttype alias %s\n", structTypeName)
	buf.WriteString("\taux := alias{}\n")
	for _, field := range fields {
		fmt.Fprintf(&buf, "\taux.%s = &%s{}\n", field.FieldName, field.TypeName)
	}
	fmt.Fprintf(&buf, "\tif err := json.Unmarshal(data, &aux); err != nil {\n")
	fmt.Fprintf(&buf, "\t\treturn fmt.Errorf(\"unmarshaling %s: %%w\", err)\n", structTypeName)
	buf.WriteString("\t}\n")
	for _, field := range fields {
		fmt.Fprintf(&buf, "\tif aux.%s != nil && aux.%s.%s == \"\"", field.FieldName, field.FieldName, field.DiscriminatorFieldName)
		for _, variant := range field.Variants {
			fmt.Fprintf(&buf, " && aux.%s.%s == nil", field.FieldName, variant.FieldName)
		}
		buf.WriteString(" {\n")
		fmt.Fprintf(&buf, "\t\taux.%s = nil\n", field.FieldName)
		buf.WriteString("\t}\n")
	}
	fmt.Fprintf(&buf, "\t*s = %s(aux)\n", structTypeName)
	buf.WriteString("\treturn nil\n")
	buf.WriteString("}\n\n")

	return buf.String()
}

func emitUnionTests(pkgName string, unionSpecs []unionFieldSpec, wrapperSpecs []unionWrapperTestSpec, marshalTestTypes []string) string {
	if len(unionSpecs) == 0 && len(wrapperSpecs) == 0 && len(marshalTestTypes) == 0 {
		return ""
	}

	var buf strings.Builder
	fmt.Fprintf(&buf, "%s\n\npackage %s\n\n", sharedGeneratedFilePreamble, pkgName)
	buf.WriteString("import (\n")
	if len(wrapperSpecs) > 0 || len(marshalTestTypes) > 0 {
		buf.WriteString("\t\"encoding/json\"\n")
	}
	buf.WriteString("\t\"testing\"\n")
	buf.WriteString(")\n\n")

	for _, typeName := range marshalTestTypes {
		fmt.Fprintf(&buf, "func Test%s_MarshalEmpty(t *testing.T) {\n", typeName)
		buf.WriteString("\tt.Parallel()\n\n")
		fmt.Fprintf(&buf, "\tvar spec %s\n", typeName)
		buf.WriteString("\tout, err := json.Marshal(spec)\n")
		buf.WriteString("\tif err != nil {\n")
		buf.WriteString("\t\tt.Fatalf(\"json.Marshal() error = %v\", err)\n")
		buf.WriteString("\t}\n")
		buf.WriteString("\tif got, want := string(out), \"{}\"; got != want {\n")
		buf.WriteString("\t\tt.Fatalf(\"empty spec must marshal to {}: got %q, want %q\", got, want)\n")
		buf.WriteString("\t}\n")
		buf.WriteString("}\n\n")
	}

	for _, unionSpec := range unionSpecs {
		fmt.Fprintf(&buf, "func Test%sUnmarshalJSON_NilReceiver(t *testing.T) {\n", unionSpec.TypeName)
		buf.WriteString("\tt.Parallel()\n\n")
		buf.WriteString("\ttests := []struct {\n")
		buf.WriteString("\t\tname    string\n")
		buf.WriteString("\t\tpayload []byte\n")
		buf.WriteString("\t}{\n")
		for _, variant := range unionSpec.Variants {
			camelDiscValue := jsonName(variant.DiscValue)
			payload := fmt.Sprintf(`{%q:%q,%q:%s}`, unionSpec.DiscriminatorJSONName, camelDiscValue, camelDiscValue, variant.TestPayload)
			fmt.Fprintf(&buf, "\t\t{name: %q, payload: []byte(%q)},\n", variant.DiscValue, payload)
		}
		buf.WriteString("\t}\n\n")
		buf.WriteString("\tfor _, tt := range tests {\n")
		buf.WriteString("\t\ttt := tt\n")
		buf.WriteString("\t\tt.Run(tt.name, func(t *testing.T) {\n")
		buf.WriteString("\t\t\tt.Parallel()\n\n")
		fmt.Fprintf(&buf, "\t\t\tvar target *%s\n", unionSpec.TypeName)
		buf.WriteString("\t\t\terr := target.UnmarshalJSON(tt.payload)\n")
		buf.WriteString("\t\t\tif err == nil {\n")
		buf.WriteString("\t\t\t\tt.Fatal(\"expected error for nil receiver\")\n")
		buf.WriteString("\t\t\t}\n")
		fmt.Fprintf(&buf, "\t\t\tif got, want := err.Error(), %q; got != want {\n", "unmarshaling "+unionSpec.TypeName+": nil receiver")
		buf.WriteString("\t\t\t\tt.Fatalf(\"unexpected error: got %q want %q\", got, want)\n")
		buf.WriteString("\t\t\t}\n")
		buf.WriteString("\t\t})\n")
		buf.WriteString("\t}\n")
		buf.WriteString("}\n\n")
	}

	for _, wrapperSpec := range wrapperSpecs {
		if inlineField, ok := wrapperSpec.inlineField(); ok {
			fmt.Fprintf(&buf, "func Test%sMarshalJSON_NilInlineUnion(t *testing.T) {\n", wrapperSpec.StructTypeName)
			buf.WriteString("\tt.Parallel()\n\n")
			fmt.Fprintf(&buf, "\ttarget := &%s{}\n", wrapperSpec.StructTypeName)
			buf.WriteString("\tpayload, err := json.Marshal(target)\n")
			buf.WriteString("\tif err != nil {\n")
			buf.WriteString("\t\tt.Fatalf(\"json.Marshal() error = %v\", err)\n")
			buf.WriteString("\t}\n")
			buf.WriteString("\tif got, want := string(payload), \"{}\"; got != want {\n")
			buf.WriteString("\t\tt.Fatalf(\"unexpected payload: got %q want %q\", got, want)\n")
			buf.WriteString("\t}\n")
			fmt.Fprintf(&buf, "\tif target.%s != nil {\n", inlineField.FieldName)
			fmt.Fprintf(&buf, "\t\tt.Fatalf(%q)\n", inlineField.FieldName+" should remain nil")
			buf.WriteString("\t}\n")
			buf.WriteString("}\n\n")
		}

		fmt.Fprintf(&buf, "func Test%sUnmarshalJSON_DecodesUnionFields(t *testing.T) {\n", wrapperSpec.StructTypeName)
		buf.WriteString("\tt.Parallel()\n\n")
		buf.WriteString("\ttests := []struct {\n")
		buf.WriteString("\t\tname   string\n")
		buf.WriteString("\t\tpayload []byte\n")
		fmt.Fprintf(&buf, "\t\tassert func(*testing.T, %s)\n", wrapperSpec.StructTypeName)
		buf.WriteString("\t}{\n")
		for _, field := range wrapperSpec.Fields {
			for _, variant := range field.Variants {
				camelDiscValue := jsonName(variant.DiscValue)
				variantPayload := fmt.Sprintf(`{%q:%q,%q:%s}`, field.DiscriminatorJSONName, camelDiscValue, camelDiscValue, variant.TestPayload)
				payload := variantPayload
				if !field.Inline {
					payload = fmt.Sprintf(`{%q:%s}`, jsonName(field.JSONName), variantPayload)
				}
				fmt.Fprintf(&buf, "\t\t{\n")
				fmt.Fprintf(&buf, "\t\t\tname: %q,\n", field.FieldName+"/"+variant.DiscValue)
				fmt.Fprintf(&buf, "\t\t\tpayload: []byte(%q),\n", payload)
				fmt.Fprintf(&buf, "\t\t\tassert: func(t *testing.T, target %s) {\n", wrapperSpec.StructTypeName)
				buf.WriteString("\t\t\t\tt.Helper()\n")
				fmt.Fprintf(&buf, "\t\t\t\tif target.%s == nil {\n", field.FieldName)
				fmt.Fprintf(&buf, "\t\t\t\t\tt.Fatalf(%q)\n", field.FieldName+" should be allocated")
				buf.WriteString("\t\t\t\t}\n")
				fmt.Fprintf(&buf, "\t\t\t\tif got, want := target.%s.%s, %s; got != want {\n", field.FieldName, field.DiscriminatorFieldName, variant.TypeConst)
				buf.WriteString("\t\t\t\t\tt.Fatalf(\"unexpected type: got %q want %q\", got, want)\n")
				buf.WriteString("\t\t\t\t}\n")
				fmt.Fprintf(&buf, "\t\t\t\tif target.%s.%s == nil {\n", field.FieldName, variant.FieldName)
				fmt.Fprintf(&buf, "\t\t\t\t\tt.Fatalf(%q)\n", field.FieldName+"."+variant.FieldName+" should be allocated")
				buf.WriteString("\t\t\t\t}\n")
				buf.WriteString("\t\t\t},\n")
				buf.WriteString("\t\t},\n")
			}
		}
		buf.WriteString("\t}\n\n")
		buf.WriteString("\tfor _, tt := range tests {\n")
		buf.WriteString("\t\ttt := tt\n")
		buf.WriteString("\t\tt.Run(tt.name, func(t *testing.T) {\n")
		buf.WriteString("\t\t\tt.Parallel()\n\n")
		fmt.Fprintf(&buf, "\t\t\tvar target %s\n", wrapperSpec.StructTypeName)
		buf.WriteString("\t\t\tif err := json.Unmarshal(tt.payload, &target); err != nil {\n")
		buf.WriteString("\t\t\t\tt.Fatalf(\"json.Unmarshal() error = %v\", err)\n")
		buf.WriteString("\t\t\t}\n")
		buf.WriteString("\t\t\ttt.assert(t, target)\n")
		buf.WriteString("\t\t})\n")
		buf.WriteString("\t}\n")
		buf.WriteString("}\n\n")
	}

	return strings.TrimRight(buf.String(), "\n") + "\n"
}

// emitDiscriminatedUnionCode emits the Go source for a discriminated union wrapper:
//   - A struct with a discriminator field and one optional pointer per variant.
//   - A string type alias for the discriminator + constants.
//   - Custom MarshalJSON/UnmarshalJSON that produce/consume a nested JSON object
//     {"<discriminator>":"<disc>","<disc>":{...variant fields...}} matching the CRD schema and
//     K8s/etcd wire format.
func emitDiscriminatedUnionCode(typeName, propName, discriminatorJSONName string, variants []unionVariant, validation config.ValidationConfig) string {
	discriminatorFieldName := fixInitialisms(goFieldName(discriminatorJSONName))

	discValues := make([]string, 0, len(variants))
	for _, v := range variants {
		discValues = append(discValues, jsonName(v.discValue))
	}

	// legacyOptional widens the union to accept the pre-union shape: no
	// discriminator, members holding the former plain struct's values.
	legacyOptional := legacyOptionalDiscriminatorUnions[typeName]

	var buf strings.Builder
	fmt.Fprintf(&buf, "// %s represents a union type for %s.\n", typeName, propName)
	fmt.Fprintf(&buf, "// Only one of the fields should be set based on the %s.\n", discriminatorFieldName)
	buf.WriteString("//\n")
	if typeMatchCEL := shouldEmitTypeMatchCEL(typeName); typeMatchCEL || validation.UnionMemberRules {
		for _, v := range variants {
			camelDiscValue := jsonName(v.discValue)
			rule := fmt.Sprintf("self.%s == '%s' ? has(self.%s) : !has(self.%s)", discriminatorJSONName, camelDiscValue, camelDiscValue, camelDiscValue)
			message := fmt.Sprintf("%s must be set only when %s is %s", camelDiscValue, discriminatorJSONName, camelDiscValue)
			switch {
			case !typeMatchCEL && !v.requiresMember:
				// A member without required fields may be left out.
				rule = fmt.Sprintf("!has(self.%s) || self.%s == '%s'", camelDiscValue, discriminatorJSONName, camelDiscValue)
			case !typeMatchCEL:
				message = fmt.Sprintf("%s must be set when %s is %s, and only then", camelDiscValue, discriminatorJSONName, camelDiscValue)
			}
			if legacyOptional {
				rule = fmt.Sprintf("!has(self.%s) || (%s)", discriminatorJSONName, rule)
			}
			fmt.Fprintf(&buf, "// +kubebuilder:validation:XValidation:rule=%q,message=%q\n", rule, message)
		}
	}
	fmt.Fprintf(&buf, "type %s struct {\n", typeName)

	fmt.Fprintf(&buf, "\t// %s designates the type of configuration.\n", discriminatorFieldName)
	buf.WriteString("\t//\n")
	if legacyOptional {
		buf.WriteString("\t// +optional\n")
	} else {
		buf.WriteString("\t// +required\n")
		buf.WriteString("\t// +kubebuilder:validation:MinLength=1\n")
	}
	fmt.Fprintf(&buf, "\t// +kubebuilder:validation:Enum=%s\n", strings.Join(discValues, ";"))
	fmt.Fprintf(&buf, "\t%s %sType `json:\"%s,omitempty\"`\n\n", discriminatorFieldName, typeName, discriminatorJSONName)

	for _, v := range variants {
		if v.flattened && v.flattenedInner != nil {
			// Flattened variant: reuse the same comment/marker machinery normal
			// fields use (KubebuilderTags), rather than the generic "+optional"
			// below, so validation like MaxItems/MaxProperties carries over.
			// The field is optional even when the OAS variant requires it: only
			// the variant selected by Type is present.
			inner := *v.flattenedInner
			inner.Required = false
			buf.WriteString(formatComment(inner.Description))
			buf.WriteString("\n\t//\n")
			for _, tag := range kubebuilderTagsWith(&inner, nil, validation) {
				fmt.Fprintf(&buf, "\t// %s\n", tag)
			}
			ptr := "*"
			if v.flattenedNilable {
				ptr = ""
			}
			fmt.Fprintf(&buf, "\t%s %s%s `json:\"%s,omitempty\"`\n", v.fieldName, ptr, v.goTypeName, jsonName(v.discValue))
			continue
		}
		fmt.Fprintf(&buf, "\t// %s configuration.\n", v.fieldName)
		buf.WriteString("\t//\n")
		buf.WriteString("\t// +optional\n")
		fmt.Fprintf(&buf, "\t%s *%s `json:\"%s,omitempty\"`\n", v.fieldName, v.goTypeName, jsonName(v.discValue))
	}
	buf.WriteString("}\n\n")

	fmt.Fprintf(&buf, "// %sType represents the type of %s.\n", typeName, propName)
	fmt.Fprintf(&buf, "type %sType string\n\n", typeName)

	fmt.Fprintf(&buf, "// %sType values.\n", typeName)
	buf.WriteString("const (\n")
	for _, v := range variants {
		fmt.Fprintf(&buf, "\t%sType%s %sType = \"%s\"\n", typeName, v.fieldName, typeName, jsonName(v.discValue))
	}
	buf.WriteString(")\n\n")

	// MarshalJSON: produce the nested shape that matches the CRD schema and
	// K8s/etcd wire format: {"<discriminator>":"<disc>","<disc>":{...variant fields...}}.
	fmt.Fprintf(&buf, "// MarshalJSON implements json.Marshaler.\n")
	fmt.Fprintf(&buf, "func (u %s) MarshalJSON() ([]byte, error) {\n", typeName)
	buf.WriteString("\tm := map[string]json.RawMessage{}\n")
	if legacyOptional {
		// A pre-union CR has no discriminator, so every member set carries data.
		for _, v := range variants {
			fmt.Fprintf(&buf, "\tif u.%s != nil {\n", v.fieldName)
			fmt.Fprintf(&buf, "\t\traw, err := json.Marshal(u.%s)\n", v.fieldName)
			buf.WriteString("\t\tif err != nil {\n")
			fmt.Fprintf(&buf, "\t\t\treturn nil, fmt.Errorf(\"marshaling %s %s: %%w\", err)\n", typeName, v.discValue)
			buf.WriteString("\t\t}\n")
			fmt.Fprintf(&buf, "\t\tm[\"%s\"] = raw\n", jsonName(v.discValue))
			buf.WriteString("\t}\n")
		}
	} else {
		fmt.Fprintf(&buf, "\tswitch u.%s {\n", discriminatorFieldName)
		for _, v := range variants {
			camelDiscValue := jsonName(v.discValue)
			fmt.Fprintf(&buf, "\tcase %sType%s:\n", typeName, v.fieldName)
			fmt.Fprintf(&buf, "\t\tif u.%s != nil {\n", v.fieldName)
			fmt.Fprintf(&buf, "\t\t\traw, err := json.Marshal(u.%s)\n", v.fieldName)
			buf.WriteString("\t\t\tif err != nil {\n")
			fmt.Fprintf(&buf, "\t\t\t\treturn nil, fmt.Errorf(\"marshaling %s %s: %%w\", err)\n", typeName, v.discValue)
			buf.WriteString("\t\t\t}\n")
			fmt.Fprintf(&buf, "\t\t\tm[\"%s\"] = raw\n", camelDiscValue)
			buf.WriteString("\t\t}\n")
		}
		buf.WriteString("\t}\n")
	}
	// A zero-value union carries no discriminator; emitting "type": "" would
	// instead reach the SDK payload builder, which finds no member for it.
	fmt.Fprintf(&buf, "\tif u.%s != \"\" {\n", discriminatorFieldName)
	fmt.Fprintf(&buf, "\t\ttypeBytes, err := json.Marshal(string(u.%s))\n", discriminatorFieldName)
	buf.WriteString("\t\tif err != nil {\n")
	fmt.Fprintf(&buf, "\t\t\treturn nil, fmt.Errorf(\"marshaling %s %s: %%w\", err)\n", typeName, discriminatorJSONName)
	buf.WriteString("\t\t}\n")
	fmt.Fprintf(&buf, "\t\tm[%q] = typeBytes\n", discriminatorJSONName)
	buf.WriteString("\t}\n")
	buf.WriteString("\treturn json.Marshal(m)\n")
	buf.WriteString("}\n\n")

	// UnmarshalJSON: read the discriminator, then decode the variant
	// payload from raw["<discValue>"] to match the nested K8s wire shape.
	fmt.Fprintf(&buf, "// UnmarshalJSON implements json.Unmarshaler.\n")
	fmt.Fprintf(&buf, "func (u *%s) UnmarshalJSON(data []byte) error {\n", typeName)
	fmt.Fprintf(&buf, "\tif u == nil {\n")
	fmt.Fprintf(&buf, "\t\treturn fmt.Errorf(\"unmarshaling %s: nil receiver\")\n", typeName)
	buf.WriteString("\t}\n")
	buf.WriteString("\tvar probe struct {\n")
	fmt.Fprintf(&buf, "\t\t%s string `json:\"%s\"`\n", discriminatorFieldName, discriminatorJSONName)
	buf.WriteString("\t}\n")
	buf.WriteString("\tif err := json.Unmarshal(data, &probe); err != nil {\n")
	buf.WriteString("\t\treturn err\n")
	buf.WriteString("\t}\n")
	buf.WriteString("\tvar raw map[string]json.RawMessage\n")
	buf.WriteString("\tif err := json.Unmarshal(data, &raw); err != nil {\n")
	buf.WriteString("\t\treturn err\n")
	buf.WriteString("\t}\n")
	fmt.Fprintf(&buf, "\tu.%s = %sType(probe.%s)\n", discriminatorFieldName, typeName, discriminatorFieldName)
	fmt.Fprintf(&buf, "\tswitch probe.%s {\n", discriminatorFieldName)
	for _, v := range variants {
		camelDiscValue := jsonName(v.discValue)
		fmt.Fprintf(&buf, "\tcase \"%s\":\n", camelDiscValue)
		fmt.Fprintf(&buf, "\t\tpayload, ok := raw[\"%s\"]\n", camelDiscValue)
		buf.WriteString("\t\tif !ok || len(payload) == 0 {\n")
		buf.WriteString("\t\t\treturn nil\n")
		buf.WriteString("\t\t}\n")
		fmt.Fprintf(&buf, "\t\tvar val %s\n", v.goTypeName)
		buf.WriteString("\t\tif err := json.Unmarshal(payload, &val); err != nil {\n")
		fmt.Fprintf(&buf, "\t\t\treturn fmt.Errorf(\"unmarshaling %s %s: %%w\", err)\n", typeName, v.discValue)
		buf.WriteString("\t\t}\n")
		if v.flattenedNilable {
			fmt.Fprintf(&buf, "\t\tu.%s = val\n", v.fieldName)
		} else {
			fmt.Fprintf(&buf, "\t\tu.%s = &val\n", v.fieldName)
		}
	}
	buf.WriteString("\t}\n")
	if legacyOptional {
		// Pre-union CRs carry no discriminator; decode every member they set
		// and take the type from the member when exactly one is present.
		fmt.Fprintf(&buf, "\tif probe.%s == \"\" {\n", discriminatorFieldName)
		buf.WriteString("\t\tmembers := 0\n")
		for _, v := range variants {
			fmt.Fprintf(&buf, "\t\tif payload, ok := raw[%q]; ok && len(payload) > 0 {\n", jsonName(v.discValue))
			fmt.Fprintf(&buf, "\t\t\tif err := json.Unmarshal(payload, &u.%s); err != nil {\n", v.fieldName)
			fmt.Fprintf(&buf, "\t\t\t\treturn fmt.Errorf(\"unmarshaling %s %s: %%w\", err)\n", typeName, v.discValue)
			buf.WriteString("\t\t\t}\n")
			buf.WriteString("\t\t\tmembers++\n")
			fmt.Fprintf(&buf, "\t\t\tif members == 1 {\n\t\t\t\tu.%s = %sType%s\n\t\t\t}\n", discriminatorFieldName, typeName, v.fieldName)
			buf.WriteString("\t\t}\n")
		}
		fmt.Fprintf(&buf, "\t\tif members > 1 {\n\t\t\t// Several members have no union equivalent; keep the legacy shape.\n\t\t\tu.%s = \"\"\n\t\t}\n", discriminatorFieldName)
		buf.WriteString("\t}\n")
	}
	buf.WriteString("\treturn nil\n")
	buf.WriteString("}\n")

	return buf.String()
}

// unionMemberHasRequiredFields tells the schema of a union member, named by
// refName or inline in source, is a plain value (the member is the value
// itself) or has a required field other than the discriminator.
func (g *Generator) unionMemberHasRequiredFields(refName string, source *parser.Property, discriminator string) bool {
	if discriminator == "" {
		discriminator = "type"
	}
	var props []*parser.Property
	var required []string
	var schemaType string
	if refName != "" && g.parsed != nil {
		if schema, ok := g.parsed.Schemas[refName]; ok {
			props, required, schemaType = schema.Properties, schema.Required, schema.Type
		}
	} else if source != nil {
		props, schemaType = source.Properties, source.Type
	}
	switch schemaType {
	case "array", "string", "integer", "number", "boolean":
		return true
	}
	for _, name := range required {
		if name != discriminator {
			return true
		}
	}
	for _, p := range props {
		if p.Required && p.Name != discriminator {
			return true
		}
	}
	return false
}

// sensitiveDataSourceValueMaxLength returns the maxLength of inline sensitive
// values, or 0 for none.
func (g *Generator) sensitiveDataSourceValueMaxLength() int {
	if g.config.Validation.OASMaxLengthOnly {
		return 0
	}
	return sensitiveDataSourceValueMaxLength
}

func shouldEmitTypeMatchCEL(typeName string) bool {
	switch typeName {
	case "EncryptionKey", "EventGatewayEncryptConfigEncryptionKey",
		// MCP server ACLs: a member of the wrong type, or no member at all,
		// would otherwise be dropped silently when the SDK payload is built.
		"AIGatewayMCPServerListenerConsumerAcls", "AIGatewayMCPServerListenerOauthAcls":
		return true
	default:
		return false
	}
}

// extractVariantNames extracts clean field names from a list of variant names
// by finding the common prefix and suffix, then extracting the unique middle part.
// e.g., ["ConfigureOIDCIdentityProviderConfig", "SAMLIdentityProviderConfig"] -> ["OIDC", "SAML"]
// e.g., ["CreateDcrProviderRequestAuth0", "CreateDcrProviderRequestAzureAd"] -> ["Auth0", "AzureAd"].
func extractVariantNames(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	if len(names) == 1 {
		// Single variant - just clean up common prefixes/suffixes
		return []string{cleanSingleVariantName(names[0])}
	}

	// Find common prefix
	prefix := names[0]
	for _, name := range names[1:] {
		prefix = commonPrefix(prefix, name)
	}

	// Find common suffix
	suffix := names[0]
	for _, name := range names[1:] {
		suffix = commonSuffix(suffix, name)
	}

	// Extract the unique middle part from each name
	result := make([]string, len(names))
	for i, name := range names {
		middle := name
		if len(prefix) > 0 {
			middle = strings.TrimPrefix(middle, prefix)
		}
		if len(suffix) > 0 {
			middle = strings.TrimSuffix(middle, suffix)
		}
		// If nothing was extracted, fall back to cleaning the whole name
		if middle == "" {
			middle = cleanSingleVariantName(name)
		} else {
			// Also clean up common prefixes from the extracted name
			middle = cleanSingleVariantName(middle)
		}
		result[i] = middle
	}

	return result
}

// commonPrefix finds the longest common prefix of two strings.
func commonPrefix(a, b string) string {
	minLen := min(len(b), len(a))
	i := 0
	for i < minLen && a[i] == b[i] {
		i++
	}
	return a[:i]
}

// commonSuffix finds the longest common suffix of two strings.
func commonSuffix(a, b string) string {
	minLen := min(len(b), len(a))
	i := 0
	for i < minLen && a[len(a)-1-i] == b[len(b)-1-i] {
		i++
	}
	return a[len(a)-i:]
}

// cleanSingleVariantName cleans a single variant name by removing common prefixes/suffixes.
func cleanSingleVariantName(name string) string {
	result := name
	for _, suffix := range []string{"Config", "Configuration", "Provider", "Request", "IdentityProvider"} {
		result = strings.TrimSuffix(result, suffix)
	}
	for _, prefix := range []string{"Configure", "Create", "Update", "Portal"} {
		result = strings.TrimPrefix(result, prefix)
	}
	return result
}

func uniqueUnionDiscriminatorValues(names []string) []string {
	return uniquifyUnionMemberNames(extractVariantNames(names), "Variant", jsonName)
}

func uniqueUnionFieldNames(names []string) []string {
	return uniquifyUnionMemberNames(extractVariantNames(names), "Variant", func(name string) string {
		return fixInitialisms(goFieldName(name))
	})
}

func uniquifyUnionMemberNames(names []string, fallback string, key func(string) string) []string {
	if len(names) == 0 {
		return nil
	}

	result := make([]string, len(names))
	counts := make(map[string]int, len(names))
	for i, name := range names {
		normalized := normalizeUnionMemberName(name, fallback)
		result[i] = normalized
		counts[key(normalized)]++
	}

	seen := make(map[string]int, len(counts))
	for i, name := range result {
		normalizedKey := key(name)
		if counts[normalizedKey] == 1 {
			continue
		}
		seen[normalizedKey]++
		result[i] = fmt.Sprintf("%s%d", name, seen[normalizedKey])
	}

	return result
}

func normalizeUnionMemberName(name, fallback string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || !startsWithLetter(trimmed) {
		return fallback
	}
	return trimmed
}

func startsWithLetter(name string) bool {
	for _, r := range name {
		return unicode.IsLetter(r)
	}
	return false
}

func anonymousUnionVariantTypeName(unionTypeName, fieldName string) string {
	return unionTypeName + fieldName
}

// emitDiscriminatedUnionType emits Go source for a ROOT-LEVEL oneOf schema that has
// an OAS discriminator.  It delegates to emitDiscriminatedUnionCode after building
// the variant list from the schema's DiscriminatorMapping.
func (g *Generator) emitDiscriminatedUnionType(goName string, schema *parser.Schema) string {
	variants := g.buildUnionVariants(buildRootUnionProperty(schema), goName)
	return emitDiscriminatedUnionCode(goName, goName, unionDiscriminatorJSONName(buildRootUnionProperty(schema)), variants, g.config.Validation)
}

// emitAnyOfUnionType emits Go source for a ROOT-LEVEL anyOf schema without a
// discriminator (e.g. BackendClusterReferenceModify which is anyOf id / name).
// When each variant contains exactly one property it inlines those properties
// directly on the wrapper struct instead of nesting pointer-to-variant types,
// so the wire JSON is flat:  {"id":"..."}  or  {"name":"..."}.
func (g *Generator) emitAnyOfUnionType(goName string, schema *parser.Schema) string {
	var buf strings.Builder

	fmt.Fprintf(&buf, "// %s is a type alias.\n", goName)
	buf.WriteString("//\n")
	buf.WriteString("// +kubebuilder:validation:MinProperties=1\n")
	buf.WriteString("// +kubebuilder:validation:MaxProperties=1\n")
	fmt.Fprintf(&buf, "type %s struct {\n", goName)

	for _, variant := range schema.AnyOf {
		refName := variant.RefName
		if refName == "" {
			continue
		}
		// Prefer inlining single-property variants directly.
		if len(variant.Properties) == 1 {
			p := variant.Properties[0]
			fieldGoName := goFieldName(p.Name)
			fieldGoType := g.goType(p)
			fieldGoType = "*" + fieldGoType
			fmt.Fprintf(&buf, "\t// +optional\n")
			fmt.Fprintf(&buf, "\t%s %s `json:\"%s,omitempty\"`\n", fieldGoName, fieldGoType, jsonName(p.Name))
		} else {
			// Multi-property variant: embed as a pointer.
			fieldGoName := fixInitialisms(cleanSingleVariantName(refName))
			refTypeName := fixInitialisms(refName)
			fmt.Fprintf(&buf, "\t// +optional\n")
			fmt.Fprintf(&buf, "\t%s *%s `json:\"%s,omitempty\"`\n", fieldGoName, refTypeName, lowerCamelCase(fieldGoName))
		}
	}
	buf.WriteString("}\n")
	return buf.String()
}

// fixTrailingEmptyLines removes empty lines that appear right before a closing brace.
func fixTrailingEmptyLines(s string) string {
	lines := strings.Split(s, "\n")
	var result []string
	for i := range lines {
		// Skip empty lines that are followed by a line containing only "}"
		if strings.TrimSpace(lines[i]) == "" && i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == "}" {
			continue
		}
		result = append(result, lines[i])
	}
	return strings.Join(result, "\n")
}

func (g *Generator) collectEntityNames(parsed *parser.ParsedSpec) []string {
	var entityNames []string
	for name := range parsed.RequestBodies {
		entityNames = append(entityNames, parser.GetEntityNameFromType(name))
	}
	sort.Strings(entityNames)
	return entityNames
}

func (g *Generator) generateGroupVersionInfo() (string, error) {
	tmpl := template.Must(template.New("groupVersionInfo").Parse(groupVersionInfoTemplate))

	var buf strings.Builder
	data := struct {
		APIGroup   string
		APIVersion string
	}{
		APIGroup:   g.config.APIGroup,
		APIVersion: g.config.APIVersion,
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}

	return buf.String(), nil
}

func (g *Generator) generateGroupVersionInfoGenerated(parsed *parser.ParsedSpec) (string, error) {
	tmpl := template.Must(template.New("groupVersionInfoGenerated").Parse(groupVersionInfoGeneratedTemplate))

	var buf strings.Builder
	data := struct {
		APIVersion  string
		EntityNames []string
	}{
		APIVersion:  g.config.APIVersion,
		EntityNames: g.collectEntityNames(parsed),
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}

	return buf.String(), nil
}

func (g *Generator) generateDoc() string {
	year := time.Now().Year()
	return fmt.Sprintf(`%s

/*
Copyright %d Kong, Inc.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package %s contains API Schema definitions for the %s %s API group.
// +kubebuilder:object:generate=true
// +groupName=%s
// +apireference:kgo:include-all-types
package %s
`, sharedGeneratedFilePreamble, year, g.config.APIVersion, g.config.APIGroup, g.config.APIVersion, g.config.APIGroup, g.config.APIVersion)
}

func (g *Generator) generateCommonTypes(typeCursors map[string]*config.FieldConfig) (string, error) {
	tmpl := template.Must(template.New("commonTypes").Parse(commonTypesTemplate))

	var buf strings.Builder
	hasSecretRefs := g.hasAnySecretRefs()
	var objectRefImport *config.ImportConfig
	if g.objectRefImported() && g.config.CommonTypes != nil && g.config.CommonTypes.ObjectRef != nil {
		objectRefImport = g.config.CommonTypes.ObjectRef.Import
	}
	var sensitiveCursor, configMapCursor *config.FieldConfig
	if typeCursors != nil {
		sensitiveCursor = typeCursors[sensitiveDataSourceTypeName]
		configMapCursor = typeCursors[configMapDataSourceTypeName]
	}
	fieldValidations := func(fc *config.FieldConfig, fieldName string) []string {
		if fc == nil {
			return nil
		}
		child := fc.Sub(fieldName)
		if child == nil || len(child.Validations) == 0 {
			return nil
		}
		return append([]string(nil), child.Validations...)
	}
	data := struct {
		APIVersion                              string
		KonnectStatusImport                     *config.ImportConfig
		KonnectStatusType                       string
		ObjectRefImported                       bool
		ObjectRefImport                         *config.ImportConfig
		Namespaced                              bool
		HasSecretRefEntities                    bool
		SensitiveDataSourceValueMaxLength       int
		SensitiveDataSourceTypeValidations      []string
		SensitiveDataSourceSecretRefValidations []string

		HasConfigMapRefEntities                    bool
		ConfigMapDataSourceValueMaxLength          int
		ConfigMapDataSourceTypeValidations         []string
		ConfigMapDataSourceConfigMapRefValidations []string
	}{
		APIVersion:                              g.config.APIVersion,
		KonnectStatusImport:                     defaultKonnectStatusImport(),
		KonnectStatusType:                       defaultKonnectStatusQualifiedTypeName(),
		ObjectRefImported:                       g.objectRefImported(),
		ObjectRefImport:                         objectRefImport,
		Namespaced:                              g.objectRefNamespaced(),
		HasSecretRefEntities:                    hasSecretRefs,
		SensitiveDataSourceValueMaxLength:       g.sensitiveDataSourceValueMaxLength(),
		SensitiveDataSourceTypeValidations:      fieldValidations(sensitiveCursor, "type"),
		SensitiveDataSourceSecretRefValidations: fieldValidations(sensitiveCursor, "secretRef"),

		HasConfigMapRefEntities:                    g.hasAnyConfigMapRefs(),
		ConfigMapDataSourceValueMaxLength:          configMapDataSourceValueMaxLength,
		ConfigMapDataSourceTypeValidations:         fieldValidations(configMapCursor, "type"),
		ConfigMapDataSourceConfigMapRefValidations: fieldValidations(configMapCursor, "configMapRef"),
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func defaultKonnectStatusImport() *config.ImportConfig {
	return &config.ImportConfig{
		Path:  defaultKonnectStatusPackage,
		Alias: defaultKonnectStatusAlias,
	}
}

func defaultKonnectStatusQualifiedTypeName() string {
	return defaultKonnectStatusAlias + "." + defaultKonnectStatusType
}

// objectRefNamespaced returns true if the generated ObjectRef's NamespacedRef
// should include a Namespace field.
func (g *Generator) objectRefNamespaced() bool {
	return g.config.CommonTypes != nil &&
		g.config.CommonTypes.ObjectRef != nil &&
		g.config.CommonTypes.ObjectRef.Namespaced
}

// objectRefImported returns true if ObjectRef should be imported from an
// external package rather than generated locally.
func (g *Generator) objectRefImported() bool {
	return g.config.CommonTypes != nil &&
		g.config.CommonTypes.ObjectRef != nil &&
		g.config.CommonTypes.ObjectRef.Import != nil
}

// objectRefImportIfNeeded returns the ImportConfig for ObjectRef only when the
// schema actually uses ObjectRef (has dependencies or reference properties) and
// ObjectRef is configured as an external import. Returns nil otherwise.
func (g *Generator) objectRefImportIfNeeded(schema *parser.Schema) *config.ImportConfig {
	if !g.objectRefImported() {
		return nil
	}
	if schemaUsesObjectRef(schema) {
		return g.config.CommonTypes.ObjectRef.Import
	}
	return nil
}

func (g *Generator) schemaTypeObjectRefImportIfNeeded(typeName string, schema *parser.Schema) *config.ImportConfig {
	if !g.objectRefImported() {
		return nil
	}
	if g.schemaTypeUsesObjectRef(typeName, schema) {
		return g.config.CommonTypes.ObjectRef.Import
	}
	return nil
}

// GoPathSegment is one property hop in the Go field-access chain for a
// reference path, e.g. "spec.apiSpec.access.acls.allow.allow" walks the
// segments Access (value), Acls (pointer), Allow (pointer), Allow (leaf,
// value). Pointer is true when the generated Go field for this hop is itself
// a pointer (a union wrapper field, or the discriminated variant field
// selected when descending into a oneOf) and must be nil-guarded before the
// chain continues.
type GoPathSegment struct {
	Name    string
	Pointer bool
	// JSONKey is the CRD wire-format JSON key of this hop, which (after
	// snake_case conversion via sdkJSONKey) is also its key in the SDK payload
	// map. It is empty for synthetic hops with no JSON key of their own, i.e.
	// the inline-embedded <Entity>Config wrapper of a root-union entity.
	JSONKey string
	// UnionWrapper is true when this hop is a discriminated-union wrapper field
	// (a property-level oneOf/anyOf, or the synthesized root-union config).
	UnionWrapper bool
	// Discriminated is true when a UnionWrapper hop's union declares a
	// discriminator. Only discriminated unions are provably flattened by the
	// generated flattenSDKUnions helper, so SDK payload injections may pass
	// through them but not through non-discriminated anyOf wrappers.
	Discriminated bool
	// UnionTypeName is the generated Go type name for this discriminated-union
	// wrapper. It is set when UnionWrapper is true.
	UnionTypeName string
	// UnionDiscriminatorGoName is the Go field name of the discriminator of
	// this union wrapper, e.g. Type or OutputFormat. Empty means Type.
	UnionDiscriminatorGoName string
	// UnionVariant is true when this hop is the variant member field selected
	// while descending through a discriminated union.
	UnionVariant bool
	// VariantProperties is the number of properties on the variant member's
	// schema; only set when UnionVariant is true. SDK payload injection uses it
	// to refuse rebuilding a union value whose member has sibling fields.
	VariantProperties int
	// Array is true when this hop is a non-leaf array-of-objects the walk
	// descended through (e.g. "targets" in "api.targets.provider"). The final
	// segment's cardinality then comes from this array rather than the leaf
	// itself, so the leaf is ref-ified as a scalar, not a slice.
	Array bool
	// ObjectRefLeaf is true when this is the final segment and it resolves to
	// a single object-typed field (a oneOf, or a $ref to a oneOf schema) rather
	// than an array — e.g.
	// "schemaValidation.config.confluentSchemaRegistry.schemaRegistry", whose
	// OAS leaf is a $ref to a oneOf-by-id/by-name reference object. Such a leaf
	// is ref-ified as a single <RefType> (a pointer when optional), not a
	// slice.
	ObjectRefLeaf bool
	// ObjectRefItems is true when this is the final segment, it is an array,
	// and its items are object-typed references (a oneOf/anyOf, or a $ref to
	// one) — e.g. "tlsServer.config.clientAuthentication.tlsTrustBundles",
	// whose OAS items are TLSTrustBundleReference by-id/by-name objects. Each
	// resolved value is then wrapped back into such an object on injection.
	ObjectRefItems bool
	// LeafArray is true when the final segment's OAS type is itself an array,
	// i.e. the ref list lives inside each element of an enclosing non-leaf
	// array (e.g. "tools.access.acls.allow": each tool carries its own allow
	// list) rather than being one scalar ref per element.
	LeafArray bool
	// ObjectRefField is true when this is the final segment and it resolves to
	// an OAS reference property (e.g. "parent_page_id", a string uuid marked
	// IsReference by the parser) whose CRD field is a single
	// *commonv1alpha1.ObjectRef ("parentPageIDRef") rather than a generated
	// []<RefType> slice. The path's last segment names the CRD field
	// ("parentPageIDRef"), not the OAS property.
	ObjectRefField bool
	// ItemObjectKey is set when this is the final segment, it is an array, and
	// its items are a plain object holding a property equal to the reference's
	// resolvesTo (e.g. "datastores: [{name}]"). Konnect expects the item shape
	// to stay, so each resolved value is wrapped back under this key on
	// injection instead of being sent as a bare string.
	ItemObjectKey string
	// ItemExtraProps are the item object's properties other than the
	// ItemObjectKey one (e.g. the "purpose" of "datastores: [{name, purpose}]").
	// They become fields of the generated ref struct, and each reference's
	// values are copied back into its item on injection. Only scalar
	// properties are supported (see validateRefItemExtraProp).
	ItemExtraProps []*parser.Property
	// ItemSchemaName is the OAS schema name of the item object when
	// ItemExtraProps is set and the items are a $ref (e.g.
	// "AIGatewayModelDatastoreRef"), empty for inline items.
	ItemSchemaName string
}

// TemplateRefItemExtraField is one ItemExtraProps property, as the injection
// templates copy it from a reference into its SDK payload item.
type TemplateRefItemExtraField struct {
	// GoName is the ref struct field name, e.g. "Purpose".
	GoName string
	// PayloadKey is the SDK payload key of the item property, e.g. "purpose":
	// the raw OAS property name, which is the SDK json tag. It is not derived
	// through sdkJSONKey like the other payload keys: those match keys already
	// renamed camelCase->snake_case by the generated renameKeysToSDKExcept,
	// while the injected item map is built after that rename and decoded into
	// the SDK request as is, so a non-snake_case OAS name (e.g. "maxTokens")
	// must be kept verbatim.
	PayloadKey string
	// Pointer is true when the ref struct field is a pointer: it is copied
	// when non-nil, dereferenced.
	Pointer bool
	// Zero is the Go zero value literal of a non-pointer field: the field is
	// copied only when it differs, so an unset field leaves the item key
	// absent and Konnect applies its default.
	Zero string
}

// refItemExtraFieldNamesReserved are the ref struct's own field names, which
// an item property must not collide with.
var refItemExtraFieldNamesReserved = map[string]bool{"Kind": true, "Name": true, "Namespace": true}

// validateRefItemExtraProp reports whether an item property besides the
// resolvesTo one can be carried over onto a ref struct: a plain string or
// numeric property (inline enums included). Booleans are rejected because the
// CRD renders them as Enabled/Disabled strings needing a payload conversion
// the injection does not do.
func validateRefItemExtraProp(p *parser.Property) error {
	if refItemExtraFieldNamesReserved[goFieldName(p.Name)] {
		return fmt.Errorf("collides with the ref struct's own %s field", goFieldName(p.Name))
	}
	if p.RefName != "" || p.IsReference || len(p.OneOf) > 0 || len(p.AnyOf) > 0 {
		return errors.New("only inline scalar properties are supported")
	}
	switch p.Type {
	case "string", "integer", "number":
		return nil
	default:
		return fmt.Errorf("type %q is not supported, only string, integer and number are", p.Type)
	}
}

// refItemExtraFields converts the ItemExtraProps of a reference leaf to the
// injection template data.
func (g *Generator) refItemExtraFields(props []*parser.Property) []TemplateRefItemExtraField {
	if len(props) == 0 {
		return nil
	}
	fields := make([]TemplateRefItemExtraField, 0, len(props))
	for _, p := range props {
		goType := g.goType(p)
		zero := `""`
		if p.Type != "string" {
			zero = "0"
		}
		fields = append(fields, TemplateRefItemExtraField{
			GoName:     goFieldName(p.Name),
			PayloadKey: p.Name,
			Pointer:    strings.HasPrefix(goType, "*"),
			Zero:       zero,
		})
	}
	return fields
}

// TemplateAssociationConfig is the per-association data used by crdTypeTemplate
// to emit a top-level spec field and its ref struct.
type TemplateAssociationConfig struct {
	// GoFieldName is the Go struct field name, e.g. "ConsumerGroups".
	GoFieldName string
	// JSONName is the CRD wire-format JSON key, e.g. "consumerGroups".
	JSONName string
	// RefTypeName is the generated ref struct name, e.g. "AIGatewayConsumerGroupRef".
	RefTypeName string
	// RefKinds is a human-readable enumeration of referenced kinds for generated
	// doc comments, e.g. "AIGatewayConsumerGroup".
	RefKinds string
}

// templateAssociations returns the associations for an entity with computed
// Go field names and ref type names, or nil when none are configured.
func (g *Generator) templateAssociations(entityName string) []TemplateAssociationConfig {
	assocs := g.config.Associations[entityName]
	if len(assocs) == 0 {
		return nil
	}
	result := make([]TemplateAssociationConfig, len(assocs))
	for i, a := range assocs {
		result[i] = TemplateAssociationConfig{
			GoFieldName: goFieldName(a.Name),
			JSONName:    a.Name,
			RefTypeName: a.RefTypeName(),
			RefKinds:    strings.Join(a.Kinds, "/"),
		}
	}
	return result
}

// TemplateReferenceConfig extends ReferenceConfig with Go-code computed fields
// suitable for use in templates.
type TemplateReferenceConfig struct {
	config.ReferenceConfig

	// GoFieldName is the Go struct field name derived from the last path segment,
	// e.g. "spec.apiSpec.destination" → "Destination".
	GoFieldName string
	// JSONFieldName is the CRD wire-format JSON key, e.g. "destination".
	// Derived from the last segment of Path.
	JSONFieldName string
	// SDKJSONFieldName is the JSON key used in the SDK payload after
	// renameKeysToSDK (camelCase → snake_case), e.g. "someField" → "some_field".
	// This is the key the reference resolver must overwrite in the payload map,
	// because the payload has already been passed through renameKeysToSDK.
	SDKJSONFieldName string
	// DefaultKind is the single referenced kind (Kinds[0]). For single-kind
	// references the API server defaults the ref's kind field to this value, so
	// the resolver targets this concrete type directly.
	DefaultKind string
	// GoResolverName is the resolver-name suffix: the Go path segments after
	// "spec.apiSpec." joined without separators, e.g. "spec.apiSpec.policies" →
	// "Policies", "spec.apiSpec.access.acls.allow.allow" → "AccessAclsAllowAllow".
	// The generated resolver is named resolve<Entity><GoResolverName>.
	GoResolverName string
	// NestedRef is true when the reference path descends below the top-level
	// apiSpec (more than one segment after "spec.apiSpec."). Nested references
	// source their slice from the RefsAt<Entity><GoResolverName> accessor rather
	// than a direct spec field.
	NestedRef bool
	// RefsExpr is the Go expression yielding the []<RefType> slice to resolve.
	// Top-level: obj.Spec.APISpec.<GoFieldName>. Nested and optional:
	// RefsAt<Entity><GoResolverName>(obj).
	RefsExpr string
	// OptionalRef is true for an additive (InjectInto) reference: its field is
	// optional, so it sources its slice from a RefsAt<Entity><GoResolverName>
	// accessor that yields no reference while the field is unset.
	OptionalRef bool
	// ReverseWatchRefsExprs is set on the first reverseWatch reference to a
	// kind only: the RefsExpr of every reverseWatch reference of the entity to
	// that kind, which the generated <Entity>RefsTo<Kind> accessor combines.
	ReverseWatchRefsExprs []string
	// ReverseWatchPaths are the paths of the references in
	// ReverseWatchRefsExprs, in the same order.
	ReverseWatchPaths []string
	// InjectIntoSDKJSONFieldName is the SDK payload key the resolved value of
	// an additive (InjectInto) reference is written to, e.g. "type".
	InjectIntoSDKJSONFieldName string
	// InjectIntoGoFieldName is the Go field name of an additive (InjectInto)
	// reference's target on the APISpec, e.g. "Type".
	InjectIntoGoFieldName string
	// GoPathSegments is the Go field-access chain for nested reference paths,
	// computed by refFieldTarget's walk. Empty for top-level paths (which use
	// RefsExpr's direct field access without an accessor). Nested references
	// use this to emit a nil-guarded RefsAt<Entity><GoResolverName> accessor.
	GoPathSegments []GoPathSegment
	// MultiKind is true when the reference may point at more than one kind, so the
	// resolver dispatches on the ref's Kind field.
	MultiKind bool
	// ResolvesToName is true when references resolve to the referenced CR's Konnect
	// name rather than its Konnect ID.
	ResolvesToName bool
	// ItemObjectKey is set when the reference leaf is an array of objects
	// holding the resolvesTo property (e.g. "datastores: [{name}]"): each
	// resolved Konnect value is wrapped back under this key instead of being
	// sent as a bare string.
	ItemObjectKey string
	// ItemExtraFields are the item object's other properties (e.g. the
	// "purpose" of "datastores: [{name, purpose}]"), carried on the ref struct
	// and copied from each reference into its item on injection.
	ItemExtraFields []TemplateRefItemExtraField
	// NestedArrayScalar is true when the reference path resolves to a scalar
	// leaf inside a single non-leaf array of objects (e.g. "api.targets.provider").
	// Such references need a ranging RefsAt accessor instead of the linear one
	// (see ArrayGuardExprs/ArrayPath/ArrayLeafPath/ArrayLeafPointer below).
	NestedArrayScalar bool
	// NestedArrayList is true when NestedArrayScalar is and the leaf's OAS
	// type is itself an array, i.e. each element carries its own list of
	// references (e.g. "tools.access.acls.allow"). The RefsAt accessor then
	// returns one []<RefType> per element and the resolver one []string per
	// element, and the injection writes each element's resolved list wholesale.
	NestedArrayList bool
	// ArrayGuardExprs are the Go expressions to nil-guard, in order, before
	// ranging ArrayPath (one per pointer segment preceding and including the
	// array). Only set when NestedArrayScalar is true.
	ArrayGuardExprs []string
	// ArrayPath is the Go expression for the enclosing array itself, e.g.
	// "obj.Spec.APISpec.AIGatewayModelConfig.API.Targets". Only set when
	// NestedArrayScalar is true.
	ArrayPath string
	// ElementGuardExprs are the element-relative Go expressions to nil-guard
	// (with a `continue`) inside the ArrayPath range loop, one per pointer
	// hop between the array and the leaf, e.g. ["Access", "Access.Acls"] for
	// "tools.access.acls.allow". Empty when the leaf sits directly on the
	// element. Only set when NestedArrayScalar is true.
	ElementGuardExprs []string
	// ArrayLeafPath is the dot-joined Go field path of the scalar leaf
	// relative to the array's element, e.g. "Provider" or "Access.Acls.Allow".
	// Only set when NestedArrayScalar is true.
	ArrayLeafPath string
	// ArrayLeafPointer is true when the leaf field on the element type is a
	// pointer (the leaf is optional). Only set when NestedArrayScalar is true.
	ArrayLeafPointer bool
	// SingleValueObjectRef is true when the reference path resolves to a single
	// object-typed leaf (e.g.
	// "schemaValidation.config.confluentSchemaRegistry.schemaRegistry", whose
	// OAS leaf is a $ref to a oneOf-by-id/by-name reference object) rather than
	// an array. The RefsAt accessor wraps the single <RefType> leaf (see
	// LeafPointer) in a one-element slice so the existing []string resolver plumbing
	// is reused unchanged; injection then wraps the resolved value back into
	// an {"<ObjectWrapKey>": value} object (see ObjectWrap on TemplateRefInjection).
	SingleValueObjectRef bool
	// LeafPointer is true when the reference's leaf field is a pointer. A
	// single object-typed reference replacing a required field holds the ref
	// struct itself.
	LeafPointer bool
	// ObjectWrapKey is the SDK payload key the resolved value is wrapped
	// under for a SingleValueObjectRef, or each resolved value for an array
	// of reference objects (e.g. "name" or "id", from ResolvesTo). Only set in
	// those two cases.
	ObjectWrapKey string
	// ArmChecks are Go conditions (rooted at obj) true when a union on the
	// path to a reference replacing a by-id/by-name reference object selects
	// another arm: the reference is then ignored, like its value is absent
	// from the SDK payload. For a reference inside a non-leaf array, they
	// cover the path to the array.
	ArmChecks []string
	// ElementArmChecks are the same conditions for the union hops inside the
	// elements of the array (relative to an element): elements selecting
	// another arm are skipped.
	ElementArmChecks []string
	// DirectScalarRef is true when this is a direct (non-nested) reference
	// whose apiSpec field is itself a plain scalar rather than an array (e.g.
	// AIGatewaySNI's single "certificate" field). RefsExpr wraps it in a
	// one-element slice literal so it flows through the same []<RefType>
	// resolver plumbing as an array-typed direct reference, and the SDK
	// payload write unwraps the single resolved value back out of that slice.
	DirectScalarRef bool
	// ObjectRefField is true when the reference path targets an OAS reference
	// property (a string uuid marked IsReference by the parser) whose CRD
	// field is a single *commonv1alpha1.ObjectRef (e.g. "parentPageIDRef")
	// rather than a generated []<RefType> slice. Such references resolve the
	// single ObjectRef (konnectID passthrough or namespacedRef lookup) and
	// inject the resolved value as a plain string into the SDK payload under
	// the OAS property's snake_case key (e.g. "parent_page_id").
	ObjectRefField bool
	// SameTypeRef is true when an ObjectRefField reference's only kind is
	// the entity itself (e.g. PortalPage's parentPageIDRef). The resolver
	// rejects such references when they point at the referencing object
	// itself, which can never resolve to a usable ID.
	SameTypeRef bool
	// SkipsKonnectReconciliation reports, for each referenced kind, whether
	// objects of that kind can opt out of the Konnect reconciler (they get a
	// SkipKonnectReconciliation method). Only references to such kinds get
	// the check rejecting a referenced object the Konnect reconciler does not
	// manage.
	SkipsKonnectReconciliation map[string]bool
	// AncestorSkipsKonnectReconciliation reports, for each referenced kind,
	// whether objects of that kind can sit under an ancestor that opts out of
	// the Konnect reconciler, while they have no SkipKonnectReconciliation
	// method themselves (e.g. EventGatewayVirtualCluster under an
	// EventGatewayBackendCluster). References to such kinds get the check
	// rejecting, through the hand-written ancestorSkipsKonnectReconciliation
	// of the API package, an object without a Konnect ID under such an
	// ancestor.
	AncestorSkipsKonnectReconciliation map[string]bool
	// SameParentRefField is the Go name of the spec field holding the
	// entity's parent reference (e.g. "PortalRef"). It is set only for
	// same-type ObjectRefField references (e.g. PortalPage's
	// parentPageIDRef), where the resolver must reject references to objects
	// whose parent differs from the referrer's because Konnect scopes child
	// entities under their parent.
	SameParentRefField string
	// SameParentRefKind is the parent kind (e.g. "Portal") used in the
	// ReferenceDifferentParentError message. Set together with
	// SameParentRefField.
	SameParentRefKind string
	// SameParentIDGetter compares resolved parent IDs for optional same-kind
	// references, including when the parent references use different types.
	SameParentIDGetter string
}

// templateReferences returns the references for an entity with computed Go field names.
func (g *Generator) templateReferences(entityName string) []TemplateReferenceConfig {
	refs := g.config.References[entityName]
	if len(refs) == 0 {
		return nil
	}
	result := make([]TemplateReferenceConfig, len(refs))
	for i, ref := range refs {
		tail := ref.Path
		if idx := strings.LastIndex(tail, "."); idx >= 0 {
			tail = tail[idx+1:]
		}
		var defaultKind string
		if len(ref.Kinds) > 0 {
			defaultKind = ref.Kinds[0]
		}
		goFieldNameStr := goFieldName(tail)
		segments := strings.Split(strings.TrimPrefix(ref.Path, "spec.apiSpec."), ".")
		goSegments := make([]string, len(segments))
		for j, seg := range segments {
			goSegments[j] = goFieldName(seg)
		}
		goResolverName := strings.Join(goSegments, "")
		nested := len(segments) > 1
		refsExpr := "obj.Spec.APISpec." + goFieldNameStr
		var goPathSegments []GoPathSegment
		// The walk requires the parsed schema; failures here are validated
		// against earlier by validateReferences, so any error at this point
		// leaves GoPathSegments empty rather than aborting generation.
		_, fieldJSONName, walkedPath, walkErr := g.refFieldTarget(entityName, ref)
		// An array of objects holding the resolvesTo property (e.g.
		// "datastores: [{name}]") keeps its item shape in the SDK payload: the
		// resolved values are wrapped back under the leaf's ItemObjectKey, next
		// to the item's other properties copied from each reference.
		var itemObjectKey string
		var itemExtraFields []TemplateRefItemExtraField
		if walkErr == nil && len(walkedPath) > 0 {
			itemObjectKey = walkedPath[len(walkedPath)-1].ItemObjectKey
			itemExtraFields = g.refItemExtraFields(walkedPath[len(walkedPath)-1].ItemExtraProps)
		}
		if nested {
			refsExpr = "RefsAt" + entityName + goResolverName + "(obj)"
			if walkErr == nil {
				goPathSegments = walkedPath
			}
		}
		// An ObjectRefField reference targets an OAS reference property whose
		// CRD field is a single *commonv1alpha1.ObjectRef (e.g.
		// "parentPageIDRef"). Its SDK payload key is the OAS property's
		// snake_case name ("parent_page_id"), not the Ref-suffixed CRD key.
		objectRefField := walkErr == nil && len(walkedPath) > 0 && walkedPath[len(walkedPath)-1].ObjectRefField
		sdkJSONFieldName := sdkJSONKey(tail)
		if objectRefField {
			sdkJSONFieldName = sdkJSONKey(fieldJSONName)
			// Derive the Go/JSON field names from the walked leaf (computed
			// from the OAS property) rather than the path tail, so both the
			// Ref-suffixed ("parentPageIDRef") and the plain OAS name
			// ("parentPageID") path spellings generate correct code.
			leaf := walkedPath[len(walkedPath)-1]
			goFieldNameStr = leaf.Name
			tail = leaf.JSONKey
			refsExpr = "obj.Spec.APISpec." + goFieldNameStr
		}
		// A direct (non-nested) reference whose apiSpec field is itself a plain
		// scalar (not the usual array-shaped body field, e.g. AIGatewaySNI's
		// single "certificate" field) resolves to exactly one reference. Wrap
		// it in a one-element slice literal so it flows through the same
		// []<RefType> resolver plumbing as an array-typed direct reference.
		// ObjectRefField references are scalar-shaped too but resolve through
		// their own plumbing, so they're excluded here.
		var directScalarRef bool
		if !nested && !objectRefField {
			if prop := findAPISpecProperty(g.parsed, entityName, tail); prop != nil && prop.Type != "array" {
				directScalarRef = true
				refsExpr = "[]" + ref.TypeName() + "{obj.Spec.APISpec." + goFieldNameStr + "}"
			}
		}
		// An additive (InjectInto) reference is a top-level scalar reference
		// whose field is optional: resolve it through a RefsAt accessor that
		// yields nothing while the field is unset.
		optionalRef := ref.InjectInto != "" && directScalarRef
		if optionalRef {
			refsExpr = "RefsAt" + entityName + goResolverName + "(obj)"
		}
		nestedArrayScalar := isNestedArrayScalar(goPathSegments)
		var nestedArrayList bool
		var arrayGuardExprs, elementGuardExprs []string
		// armChecks / elementArmChecks: for a reference replacing a
		// by-id/by-name reference object, conditions true when a union on the
		// path selects another arm than the one leading to the reference,
		// whose value is then not in the payload.
		var armChecks, elementArmChecks []string
		n := len(goPathSegments)
		checksArms := n > 0 && (goPathSegments[n-1].ObjectRefLeaf || goPathSegments[n-1].ObjectRefItems)
		var arrayPath, arrayLeafPath string
		var arrayLeafPointer bool
		if nestedArrayScalar {
			arrayIdx := arraySegmentIndex(goPathSegments)
			var pathBuilder strings.Builder
			pathBuilder.WriteString("obj.Spec.APISpec")
			for _, seg := range goPathSegments[:arrayIdx+1] {
				pathBuilder.WriteByte('.')
				pathBuilder.WriteString(seg.Name)
				if seg.Pointer {
					arrayGuardExprs = append(arrayGuardExprs, pathBuilder.String())
				}
			}
			arrayPath = pathBuilder.String()
			leafSegs := goPathSegments[arrayIdx+1:]
			var leafBuilder strings.Builder
			for j, seg := range leafSegs {
				if j > 0 {
					leafBuilder.WriteByte('.')
				}
				leafBuilder.WriteString(seg.Name)
				if seg.Pointer && j < len(leafSegs)-1 {
					elementGuardExprs = append(elementGuardExprs, leafBuilder.String())
				}
			}
			arrayLeafPath = leafBuilder.String()
			arrayLeafPointer = leafSegs[len(leafSegs)-1].Pointer
			nestedArrayList = leafSegs[len(leafSegs)-1].LeafArray
			if checksArms {
				armChecks = unionArmChecks("obj.Spec.APISpec.", goPathSegments[:arrayIdx+1])
				elementArmChecks = unionArmChecks("", leafSegs)
			}
		} else if checksArms {
			armChecks = unionArmChecks("obj.Spec.APISpec.", goPathSegments)
		}
		var singleValueObjectRef, leafPointer bool
		var objectWrapKey string
		if len(goPathSegments) > 0 {
			leaf := goPathSegments[len(goPathSegments)-1]
			singleValueObjectRef = leaf.ObjectRefLeaf
			leafPointer = leaf.Pointer
			if leaf.ObjectRefLeaf || leaf.ObjectRefItems {
				objectWrapKey = ref.ResolvesTo
			}
		}
		// Same-type ObjectRefField references (e.g. PortalPage's
		// parentPageIDRef) resolve to an ID embedded in a request scoped to
		// the referrer's parent, so the resolver guards against referencing
		// the object itself or an object under a different parent.
		sameTypeRef := (objectRefField || optionalRef) && len(ref.Kinds) == 1 && ref.Kinds[0] == entityName
		var sameParentRefField, sameParentRefKind string
		var sameParentIDGetter string
		if sameTypeRef {
			if rc := g.config.ReconcilerConfig[entityName]; rc != nil && rc.ParentRef != nil {
				sameParentRefField = goFieldName(rc.ParentRef.FieldName)
				sameParentRefKind = rc.ParentEntityKind()
			} else if schema := findEntitySchema(g.parsed, entityName); schema != nil {
				if dep := rootRefDependency(schema); dep != nil {
					sameParentRefField = dep.FieldName
					sameParentRefKind = dep.EntityName
				}
			}
			if optionalRef {
				if schema := findEntitySchema(g.parsed, entityName); schema != nil {
					if dep := rootRefDependency(schema); dep != nil {
						sameParentIDGetter = "Get" + dep.EntityName + "ID"
					}
				}
			}
		}
		result[i] = TemplateReferenceConfig{
			ReferenceConfig:                    ref,
			GoFieldName:                        goFieldNameStr,
			JSONFieldName:                      tail,
			SDKJSONFieldName:                   sdkJSONFieldName,
			DefaultKind:                        defaultKind,
			GoResolverName:                     goResolverName,
			NestedRef:                          nested,
			RefsExpr:                           refsExpr,
			GoPathSegments:                     goPathSegments,
			MultiKind:                          len(ref.Kinds) > 1,
			ResolvesToName:                     ref.ResolvesTo == "name",
			NestedArrayScalar:                  nestedArrayScalar,
			NestedArrayList:                    nestedArrayList,
			ArrayGuardExprs:                    arrayGuardExprs,
			ArrayPath:                          arrayPath,
			ElementGuardExprs:                  elementGuardExprs,
			ArrayLeafPath:                      arrayLeafPath,
			ArrayLeafPointer:                   arrayLeafPointer,
			SingleValueObjectRef:               singleValueObjectRef,
			LeafPointer:                        leafPointer,
			ObjectWrapKey:                      objectWrapKey,
			ItemObjectKey:                      itemObjectKey,
			ItemExtraFields:                    itemExtraFields,
			ArmChecks:                          armChecks,
			ElementArmChecks:                   elementArmChecks,
			DirectScalarRef:                    directScalarRef,
			ObjectRefField:                     objectRefField,
			SameTypeRef:                        sameTypeRef,
			SkipsKonnectReconciliation:         g.kindsSkippingKonnectReconciliation(ref.Kinds),
			AncestorSkipsKonnectReconciliation: g.kindsUnderAncestorSkippingKonnectReconciliation(ref.Kinds),
			SameParentRefField:                 sameParentRefField,
			SameParentRefKind:                  sameParentRefKind,
			SameParentIDGetter:                 sameParentIDGetter,
			OptionalRef:                        optionalRef,
		}
		if optionalRef {
			result[i].InjectIntoSDKJSONFieldName = g.injectIntoTargetSDKKey(entityName, ref.InjectInto)
			result[i].InjectIntoGoFieldName = goFieldName(result[i].InjectIntoSDKJSONFieldName)
		}
	}
	// One <Entity>RefsTo<Kind> accessor per referenced kind, combining every
	// reverseWatch reference to it (e.g. the two static key references of a
	// produce policy).
	firstByKind := map[string]int{}
	for i := range result {
		if !result[i].ReverseWatch {
			continue
		}
		first, ok := firstByKind[result[i].DefaultKind]
		if !ok {
			first = i
			firstByKind[result[i].DefaultKind] = i
		}
		result[first].ReverseWatchRefsExprs = append(result[first].ReverseWatchRefsExprs, result[i].RefsExpr)
		result[first].ReverseWatchPaths = append(result[first].ReverseWatchPaths, result[i].Path)
	}
	return result
}

// referencesNeedCrossNamespaceCheck reports whether any reference opts into
// cross-namespace resolution, which requires the metav1 import in the
// generated sdkops file for the CrossNamespaceSiblingReferences method.
func referencesNeedCrossNamespaceCheck(refs []TemplateReferenceConfig) bool {
	for _, r := range refs {
		if r.SupportCrossNamespaceReference {
			return true
		}
	}
	return false
}

func referencesNeedLookup(refs []TemplateReferenceConfig) bool {
	return slices.ContainsFunc(refs, func(ref TemplateReferenceConfig) bool {
		return ref.ResolverMethod == ""
	})
}

// TemplateRefParentNav is one sibling-preserving navigation hop from the SDK
// payload root down to the map holding the value being written.
type TemplateRefParentNav struct {
	// Var is the local variable holding the map at this hop.
	Var string
	// Key is the hop's key in its parent map (SDK snake_case form).
	Key string
	// Parent is the variable holding the parent map ("payload" at the root).
	Parent string
	// Optional is true for the hops of an injection replacing a by-id/by-name
	// reference object: it only rewrites reference objects already in the
	// payload, so a missing hop
	// skips the injection instead of being created (a created object would
	// also lack its sibling, possibly required, fields). Only used by
	// ParentNavs.
	Optional bool
}

// TemplateRefVariant is one arm written at a TemplateRefInjection's own SDK
// payload key. A direct injection (UnionVar empty) has exactly one variant;
// an AIGatewayACLRef injection (UnionVar set) has one variant per configured
// allow/deny reference sharing that union, each selected by its member field.
type TemplateRefVariant struct {
	// GoMemberField is the variant member field on the CRD union struct for
	// an ACL injection, or the leaf field itself for a direct injection. It
	// selects the arm to write and detects duplicate references sharing one
	// TemplateRefInjection.
	GoMemberField string
	// LeafSDKKey is the SDK payload key this variant writes: the ACL variant
	// member's key (e.g. "allow") for an ACL injection, or the leaf array's
	// own key for a direct injection.
	LeafSDKKey string
	// ResolverName is the resolver-name suffix (TemplateReferenceConfig.GoResolverName).
	ResolverName string
	// RefPath is the full configured reference path, used in error messages.
	RefPath string
}

// TemplateRefInjection describes one SDK payload injection block for a
// nested reference. Every nested reference reduces to the same shape:
// nil-guard down to a "write" Go path segment, navigate the matching JSON
// keys from "payload" while preserving every sibling key, then overwrite
// that segment's own key.
//
// For AIGatewayACLRef (UnionVar set), the write segment is the
// "access.acls" union wrapper: Konnect expects exactly one of
// {"allow": [...]} or {"deny": [...]}, so the write switches on the CRD
// union's Type to rebuild that value from the matching entry in Variants.
//
// For every other nested reference (UnionVar empty, e.g. a "policies" field
// sitting directly on a root-union variant), the write segment is the leaf
// itself: the write is a direct overwrite with Variants' single entry's
// resolved value, no discriminator needed.
//
// Either way, a nil ancestor pointer along the chain means that part of the
// config wasn't set, so the payload is left untouched.
type TemplateRefInjection struct {
	// Path is the CRD path used in the generated comment: the ACL union
	// wrapper's path (the configured reference path minus its variant and
	// leaf segments) for an ACL injection, or the full reference path for a
	// direct injection.
	Path string
	// Cond guards the whole block: nil checks for every pointer hop up to and
	// including the write segment, joined with &&.
	Cond string
	// UnionVar is the local variable bound to the CRD union pointer at the
	// write segment. Set only for AIGatewayACLRef injections.
	UnionVar string
	// UnionExpr is the Go expression yielding the CRD union pointer. Set only
	// for AIGatewayACLRef injections.
	UnionExpr string
	// SDKUnionKey is the write segment's own key in its parent payload map.
	// Set only for AIGatewayACLRef injections.
	SDKUnionKey string
	// TargetVar is the variable holding the parent payload map of the write
	// segment's own key (the last ParentNavs var, or "payload" when the write
	// segment is a direct child of spec.apiSpec).
	TargetVar string
	// ParentNavs are the sibling-preserving navigation hops from "payload"
	// down to TargetVar, in descent order.
	ParentNavs []TemplateRefParentNav
	// ParentNavsReversed are the same hops in write-back (innermost-first) order.
	ParentNavsReversed []TemplateRefParentNav
	// Variants are the arms written at the write segment's key: one per
	// configured AIGatewayACLRef allow/deny reference sharing that union, or
	// exactly one for a direct injection.
	Variants []TemplateRefVariant
	// ArrayKey is TargetVar's own key holding the enclosing array, set only
	// when a scalar leaf is ref-ified inside a non-leaf array of objects
	// (e.g. "api.targets.provider"). The write ranges TargetVar[ArrayKey] and
	// overwrites each element's own LeafSDKKey in place, rather than
	// overwriting TargetVar's own key wholesale.
	ArrayKey string
	// ElementNavs are the navigation hops applied to each array element
	// (after ranging ArrayKey) down to the parent map of the leaf key, for
	// leaves reached through plain-object hops after the array (e.g.
	// "tools.access.acls.allow": elements navigate "access" then "acls").
	// Empty when the leaf sits directly on the element. Unlike ParentNavs,
	// a missing key skips the element (no map is created), because a tool
	// without its own ACL config must not be populated.
	ElementNavs []TemplateRefParentNav
	// ObjectWrap is true when the reference resolves to a single object-typed
	// leaf (e.g. "schemaValidation.config.confluentSchemaRegistry.schemaRegistry"). The write
	// wraps the single resolved value as {"<ObjectWrapKey>": value} instead of
	// writing the resolved slice/string directly.
	ObjectWrap bool
	// SkipEmpty leaves the payload untouched when no reference resolved, for
	// an array of reference objects replaced by the ref struct: an empty CR
	// field sends no array at all, as before the reference.
	SkipEmpty bool
	// OptionalAncestor is true when the injection only rewrites a reference
	// object already in the payload. Every parent hop is then nil-guarded, so
	// a missing ancestor leaves the payload untouched.
	OptionalAncestor bool
	// ElementObjectWrap is true for a reference replacing a by-id/by-name
	// reference object in each element of the ArrayKey array: each element
	// setting the reference gets it replaced with {"<ObjectWrapKey>": value}.
	ElementObjectWrap bool
	// ObjectWrapKey is the key the resolved value is wrapped under (e.g. "name"
	// or "id"). Only set when ObjectWrap or ElementObjectWrap is true.
	ObjectWrapKey string
	// ItemObjectKey is set when the reference leaf is an array of objects
	// holding the resolvesTo property (e.g. "datastores: [{name}]"): the write
	// replaces the leaf array with one object per resolved value, each wrapping
	// it under this key.
	ItemObjectKey string
	// ItemExtraFields are copied from each reference into its item, next to
	// the ItemObjectKey value (see TemplateReferenceConfig.ItemExtraFields).
	ItemExtraFields []TemplateRefItemExtraField
	// RefsExpr is the reference's RefsExpr, ranged together with the resolved
	// values to copy ItemExtraFields. Only set with ItemExtraFields.
	RefsExpr string
}

// refInjections computes the SDK payload injection plan for every nested
// reference (len(GoPathSegments) > 1): both AIGatewayACLRef references,
// which reconstruct the discriminated "access.acls" sub-value, and every
// other nested reference (e.g. a "policies" leaf sitting directly on a
// root-union variant member), which just overwrites its own key. See
// TemplateRefInjection for how both shapes share one nil-guard/navigation
// computation and differ only in what gets written.
//
// AIGatewayACLRef references are grouped and rendered before every other
// nested reference, each category picking local variable names from its own
// pool — so, e.g., an "api.policies" reference and an "api.access.acls..."
// reference reaching through the same "api" segment each get a plain "api"
// local rather than one of them being bumped to "api2".
func refInjections(refs []TemplateReferenceConfig) ([]TemplateRefInjection, error) {
	var aclGroups, directGroups []TemplateRefInjection
	aclUsedVars, aclGroupIndex := newRefInjectionUsedVars(), map[string]int{}
	directUsedVars, directGroupIndex := newRefInjectionUsedVars(), map[string]int{}
	for _, ref := range refs {
		if !ref.NestedRef {
			continue
		}
		var err error
		if hasACLUnion(ref.GoPathSegments) {
			aclGroups, err = appendRefInjection(ref, aclUsedVars, aclGroupIndex, aclGroups)
		} else {
			directGroups, err = appendRefInjection(ref, directUsedVars, directGroupIndex, directGroups)
		}
		if err != nil {
			return nil, err
		}
	}
	return append(aclGroups, directGroups...), nil
}

func newRefInjectionUsedVars() map[string]bool {
	return map[string]bool{
		"payload": true, "data": true, "err": true,
		"obj": true, "ctx": true, "cl": true, "spec": true,
		// Locals emitted by the array-element injection template itself.
		"arr": true, "e": true, "el": true, "ri": true, "ok": true,
		"i": true, "v": true, "leaf": true, "has": true, "item": true,
	}
}

// appendRefInjection computes the injection plan for one nested reference and
// either merges it into an existing group in groups (an AIGatewayACLRef
// sharing a prior reference's "access.acls" union) or appends a new group,
// returning the updated slice.
func appendRefInjection(ref TemplateReferenceConfig, usedVars map[string]bool, groupIndex map[string]int, groups []TemplateRefInjection) ([]TemplateRefInjection, error) {
	segs := ref.GoPathSegments
	if len(segs) < 2 {
		return nil, fmt.Errorf("reference path %q: nested reference could not be resolved to a Go field-access chain", ref.Path)
	}
	isACL := hasACLUnion(segs)
	// isArrayElement is true for a scalar leaf ref-ified inside a non-leaf
	// array of objects (e.g. "api.targets.provider"): the write target is the
	// enclosing array, whose elements get their own leaf key overwritten in
	// place, rather than a single key holding the whole resolved value.
	isArrayElement := !isACL && isNestedArrayScalar(segs)
	// isObjectRefLeaf is true when the leaf itself is a single object-typed
	// reference (see GoPathSegment.ObjectRefLeaf), e.g.
	// "schemaValidation.config.confluentSchemaRegistry.schemaRegistry". Passing through a
	// property-level union en route to it is safe: Cond already nil-guards
	// every union-variant pointer hop up to and including the leaf, so the
	// injection only runs when that variant (and the leaf) is actually set,
	// and the write overwrites the leaf's own key in place rather than
	// reconstructing the union itself (unlike AIGatewayACLRef).
	isObjectRefLeaf := !isACL && !isArrayElement && segs[len(segs)-1].ObjectRefLeaf

	// writeIdx is the segment whose own JSON key gets overwritten (or, for
	// isArrayElement, whose key holds the array ranged in place): the
	// innermost "acls" union wrapper for a union ACL, the enclosing array for
	// isArrayElement, or the leaf itself for everything else.
	var writeIdx int
	switch {
	case isACL:
		writeIdx = -1
		for i, seg := range segs {
			if seg.UnionWrapper && seg.JSONKey == "acls" {
				writeIdx = i
			}
		}
	case isArrayElement:
		writeIdx = arraySegmentIndex(segs)
	default:
		writeIdx = len(segs) - 1
	}
	if !isACL && !isObjectRefLeaf {
		// A non-discriminated property-level union (a JSON key of its own)
		// is not unwrapped by flattenSDKUnions, so a non-ACL reference
		// passing through one would leave its CRD-side "type" wrapper and
		// variant-key nesting untouched. Discriminated property-level unions
		// (e.g. the MCP server access union) are safe: injections run on the
		// pre-flatten payload where the union wrapper and variant keys still
		// exist, and flattenSDKUnions collapses the union afterward.
		for _, seg := range segs[:writeIdx] {
			if seg.UnionWrapper && seg.JSONKey != "" && !seg.Discriminated {
				return nil, fmt.Errorf("reference path %q: nested references through a non-discriminated property-level union are not supported", ref.Path)
			}
		}
	}

	var variant TemplateRefVariant
	arrayKey := ""
	switch {
	case isACL:
		if writeIdx < 0 || writeIdx+1 >= len(segs) || !segs[writeIdx+1].UnionVariant {
			return nil, fmt.Errorf("reference path %q: ACL union reference must end at the selected variant's array field", ref.Path)
		}
		if segs[writeIdx].UnionTypeName == "" {
			return nil, fmt.Errorf("reference path %q: ACL union reference requires union type metadata", ref.Path)
		}
		if segs[writeIdx].JSONKey != "acls" {
			return nil, fmt.Errorf("reference path %q: ACL union reference requires the union field to be acls", ref.Path)
		}
		variantSeg := segs[writeIdx+1]
		if variantSeg.VariantProperties != 1 {
			return nil, fmt.Errorf("reference path %q: ACL union variant member %q has sibling fields that a rebuilt SDK payload value would drop", ref.Path, variantSeg.Name)
		}
		// A flattened variant ({type: allow, allow: [...]}) is the leaf itself;
		// a nested one ({type: allow, allow: {allow: [...]}}) has the leaf next.
		var leafKey string
		switch {
		case len(segs) == writeIdx+2 && variantSeg.LeafArray:
			leafKey = variantSeg.JSONKey
		case len(segs) == writeIdx+3 && !variantSeg.LeafArray:
			leafKey = segs[writeIdx+2].JSONKey
		default:
			return nil, fmt.Errorf("reference path %q: ACL union reference must end at the selected variant's array field", ref.Path)
		}
		variant = TemplateRefVariant{
			GoMemberField: variantSeg.Name,
			LeafSDKKey:    sdkJSONKey(leafKey),
			ResolverName:  ref.GoResolverName,
			RefPath:       ref.Path,
		}
	case isArrayElement:
		leaf := segs[len(segs)-1]
		variant = TemplateRefVariant{
			GoMemberField: leaf.Name,
			LeafSDKKey:    sdkJSONKey(leaf.JSONKey),
			ResolverName:  ref.GoResolverName,
			RefPath:       ref.Path,
		}
		arrayKey = sdkJSONKey(segs[writeIdx].JSONKey)
	default:
		variant = TemplateRefVariant{
			GoMemberField: segs[writeIdx].Name,
			LeafSDKKey:    ref.SDKJSONFieldName,
			ResolverName:  ref.GoResolverName,
			RefPath:       ref.Path,
		}
	}

	// groupKey identifies the write segment itself (inclusive), so
	// AIGatewayACLRef references sharing the same "access.acls" union
	// collapse into one group's Variants; a direct reference's groupKey
	// is unique to its own leaf and never collides.
	names := make([]string, 0, writeIdx+1)
	var conds []string
	for j := 0; j <= writeIdx; j++ {
		names = append(names, segs[j].Name)
		if segs[j].Pointer {
			conds = append(conds, "obj.Spec.APISpec."+strings.Join(names, ".")+" != nil")
		}
	}
	// A skipWhenEmpty reference must leave the payload untouched when the CR
	// declares none: navigating to its parent would otherwise create the
	// owning object, and an empty list still counts as the property being set.
	if ref.SkipWhenEmpty {
		conds = append(conds, "len("+ref.RefsExpr+") > 0")
	}
	groupKey := strings.Join(names, ".")
	if idx, ok := groupIndex[groupKey]; ok {
		for _, existing := range groups[idx].Variants {
			if existing.GoMemberField == variant.GoMemberField {
				return nil, fmt.Errorf("reference path %q: duplicate reference for union variant %q", ref.Path, variant.GoMemberField)
			}
		}
		groups[idx].Variants = append(groups[idx].Variants, variant)
		return groups, nil
	}

	// A reference replacing a by-id/by-name reference object only rewrites
	// a reference already in the payload.
	leafSeg := segs[len(segs)-1]
	replacedRef := leafSeg.ObjectRefLeaf || leafSeg.ObjectRefItems
	parent := "payload"
	var navs []TemplateRefParentNav
	for _, seg := range segs[:writeIdx] {
		if seg.JSONKey == "" {
			// Inline hop (root-union config wrapper): no payload key.
			continue
		}
		navVar := uniqueLocalVar(goLocalVarFromKey(seg.JSONKey), usedVars)
		navs = append(navs, TemplateRefParentNav{
			Var:    navVar,
			Key:    sdkJSONKey(seg.JSONKey),
			Parent: parent,
			// The injection only rewrites reference objects already in the
			// payload, so a missing ancestor has nothing to rewrite.
			Optional: replacedRef,
		})
		parent = navVar
	}
	reversed := make([]TemplateRefParentNav, 0, len(navs))
	for _, v := range slices.Backward(navs) {
		reversed = append(reversed, v)
	}

	// Element navs for array-element references whose leaf sits behind
	// plain-object hops on the element (e.g. tools[].access.acls.allow
	// navigates "access" then "acls" within each element).
	var elementNavs []TemplateRefParentNav
	if isArrayElement && writeIdx < len(segs)-2 {
		elParent := "el"
		for _, seg := range segs[writeIdx+1 : len(segs)-1] {
			navVar := uniqueLocalVar(goLocalVarFromKey(seg.JSONKey), usedVars)
			elementNavs = append(elementNavs, TemplateRefParentNav{
				Var:    navVar,
				Key:    sdkJSONKey(seg.JSONKey),
				Parent: elParent,
			})
			elParent = navVar
		}
	}

	injection := TemplateRefInjection{
		Path:               ref.Path,
		Cond:               strings.Join(conds, " && "),
		TargetVar:          parent,
		ParentNavs:         navs,
		ParentNavsReversed: reversed,
		Variants:           []TemplateRefVariant{variant},
		ArrayKey:           arrayKey,
		ElementNavs:        elementNavs,
		ItemObjectKey:      ref.ItemObjectKey,
		ItemExtraFields:    ref.ItemExtraFields,
		SkipEmpty:          replacedRef && ref.ItemObjectKey != "",
		OptionalAncestor:   replacedRef,
	}
	if len(ref.ItemExtraFields) > 0 {
		injection.RefsExpr = ref.RefsExpr
	}
	if isACL {
		pathParts := strings.Split(ref.Path, ".")
		injection.Path = strings.Join(pathParts[:len(pathParts)-2], ".")
		injection.UnionVar = uniqueLocalVar(goLocalVarFromKey(segs[writeIdx].JSONKey), usedVars)
		injection.UnionExpr = "obj.Spec.APISpec." + groupKey
		injection.SDKUnionKey = sdkJSONKey(segs[writeIdx].JSONKey)
	}
	switch {
	case isObjectRefLeaf:
		injection.ObjectWrap = true
		injection.ObjectWrapKey = ref.ObjectWrapKey
	case isArrayElement && segs[len(segs)-1].ObjectRefLeaf:
		injection.ElementObjectWrap = true
		injection.ObjectWrapKey = ref.ObjectWrapKey
	}

	groupIndex[groupKey] = len(groups)
	return append(groups, injection), nil
}

// hasACLUnion reports whether the reference path passes through an "acls"
// property-level union. Such a reference rebuilds the union value instead of
// overwriting a leaf key. The path shape is validated structurally in
// appendRefInjection.
func hasACLUnion(segs []GoPathSegment) bool {
	for _, seg := range segs {
		if seg.UnionWrapper && seg.JSONKey == "acls" {
			return true
		}
	}
	return false
}

// isNestedArrayScalar reports whether goPath resolves a scalar leaf sitting
// inside exactly one non-leaf array of objects (e.g. "api.targets.provider":
// ..., Array(targets), leaf(provider)), either directly on the element or
// through plain-object hops after it (e.g. "tools.access.acls.allow": ...,
// Array(tools), access, acls, leaf(allow)). Any prefix of object/union hops
// before the array is fine — they are already handled generically by the
// pointer nil-guards in the generated accessor. validateReferences rejects
// union hops between the array and the leaf.
func isNestedArrayScalar(goPath []GoPathSegment) bool {
	arrayIdx := arraySegmentIndex(goPath)
	return arrayIdx >= 0 && arrayIdx < len(goPath)-1
}

// arraySegmentIndex returns the index of the single descended non-leaf array
// segment in goPath, or -1 if there is none or more than one.
func arraySegmentIndex(goPath []GoPathSegment) int {
	arrayIdx := -1
	for i, seg := range goPath {
		if seg.Array {
			if arrayIdx >= 0 {
				return -1
			}
			arrayIdx = i
		}
	}
	return arrayIdx
}

// goLocalVarFromKey derives a Go local-variable name from a payload key, e.g.
// "access" → "access", "api" → "api", "some_field" → "someField".
func goLocalVarFromKey(key string) string {
	name := []rune(goFieldName(key))
	upper := 0
	for upper < len(name) && unicode.IsUpper(name[upper]) {
		upper++
	}
	// Keep the last uppercase of a leading acronym run when it starts the next
	// word (e.g. "APIKey" → "apiKey").
	if upper > 1 && upper < len(name) {
		upper--
	}
	for i := range upper {
		name[i] = unicode.ToLower(name[i])
	}
	v := string(name)
	if token.IsKeyword(v) {
		v += "Value"
	}
	return v
}

// uniqueLocalVar returns base if unused (marking it used), otherwise base with
// the smallest numeric suffix that is unused.
func uniqueLocalVar(base string, used map[string]bool) string {
	v := base
	for i := 2; used[v]; i++ {
		v = fmt.Sprintf("%s%d", base, i)
	}
	used[v] = true
	return v
}

// sdkJSONKey converts a CRD camelCase wire-format JSON key to the snake_case key
// used by the Konnect SDK payload. It mirrors the camelToSnakeCase helper emitted
// into generated code (see renameKeysToSDKHelper) so that reference injection into
// the already-renamed payload map targets the correct key.
func sdkJSONKey(s string) string {
	var buf []byte
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if i > 0 && (s[i-1] >= 'a' && s[i-1] <= 'z' ||
				(i+1 < len(s) && s[i+1] >= 'a' && s[i+1] <= 'z')) {
				buf = append(buf, '_')
			}
			buf = append(buf, c+('a'-'A'))
		} else {
			buf = append(buf, c)
		}
	}
	return string(buf)
}

// addInjectIntoReferenceProperties prepares the entity request-body schemas
// for additive references (config.ReferenceConfig.InjectInto): it adds each
// reference's field as an optional string property, which the top-level
// scalar-reference machinery then emits as the ref struct, resolves and
// watches, and it makes the InjectInto target field optional, since either it
// or the reference supplies the value (see injectIntoReferenceXValidations).
func (g *Generator) addInjectIntoReferenceProperties(parsed *parser.ParsedSpec) error {
	entityNames := make([]string, 0, len(g.config.References))
	for entityName := range g.config.References {
		entityNames = append(entityNames, entityName)
	}
	slices.Sort(entityNames)

	for _, entityName := range entityNames {
		// A target filled by two references would get contradictory
		// exactly-one rules and conflicting values.
		injectedTargets := make(map[string]string)
		for _, ref := range g.config.References[entityName] {
			if ref.InjectInto == "" {
				continue
			}
			if other, ok := injectedTargets[ref.InjectInto]; ok {
				return fmt.Errorf("entity %q: references %q and %q: both inject into %q", entityName, other, ref.Path, ref.InjectInto)
			}
			injectedTargets[ref.InjectInto] = ref.Path
			// Generated code reads the target as obj.Spec.APISpec.<Field>,
			// which Origin/Mirror entities (pointer APISpec) do not support.
			if g.entitySupportsMirror(entityName) {
				return fmt.Errorf("entity %q: reference %q: injectInto is not supported for entities supporting mirror", entityName, ref.Path)
			}
			field := strings.TrimPrefix(ref.Path, "spec.apiSpec.")
			found := false
			for name, schema := range parsed.RequestBodies {
				if parser.GetEntityNameFromType(name) != entityName {
					continue
				}
				found = true
				if len(schema.OneOf) > 0 {
					// Root-union variants share schema types across entities.
					// Keep the typed reference on apiSpec and replace the omitted
					// SDK field of the selected variant instead.
					targetFound := false
					for _, variant := range schema.OneOf {
						targetSchema := parsed.Schemas[variant.RefName]
						if targetSchema == nil {
							continue
						}
						for _, p := range targetSchema.Properties {
							if jsonName(p.Name) != ref.InjectInto {
								continue
							}
							targetFound = true
							if !g.shouldSkipSchemaProperty(variant.RefName, p) {
								return fmt.Errorf("entity %q: reference %q: root-union injectInto target %q must be omitted from schema %q", entityName, ref.Path, ref.InjectInto, variant.RefName)
							}
						}
					}
					if !targetFound {
						return fmt.Errorf("entity %q: reference %q: injectInto target %q not found in root-union variants", entityName, ref.Path, ref.InjectInto)
					}
					schema.Properties = append(schema.Properties, &parser.Property{
						Name: sdkJSONKey(field), Type: "string", Description: ref.Description,
					})
					continue
				}
				var target *parser.Property
				for _, p := range schema.Properties {
					switch jsonName(p.Name) {
					case field:
						return fmt.Errorf("entity %q: reference %q: injectInto field %q already exists in the OAS schema", entityName, ref.Path, field)
					case ref.InjectInto:
						target = p
					}
				}
				if target == nil {
					return fmt.Errorf("entity %q: reference %q: injectInto target %q not found in the OAS schema", entityName, ref.Path, ref.InjectInto)
				}
				// Generated code compares and concatenates the target with plain
				// strings: a named ($ref) or nullable (*string) type would not
				// compile there.
				if target.Type != "string" || target.RefName != "" || target.Nullable {
					return fmt.Errorf("entity %q: reference %q: injectInto target %q must be a plain, non-nullable string field", entityName, ref.Path, ref.InjectInto)
				}
				target.Required = false
				// Required strings get an implicit MinLength of 1 (see
				// KubebuilderTags); keep (at least) it now that the target is
				// optional, so an empty value can't satisfy the exactly-one rule.
				if target.MinLength == nil || *target.MinLength < 1 {
					target.MinLength = new(int64(1))
				}
				schema.Required = slices.DeleteFunc(slices.Clone(schema.Required), func(n string) bool {
					return jsonName(n) == ref.InjectInto
				})
				schema.Properties = append(schema.Properties, &parser.Property{
					Name:        sdkJSONKey(field),
					Type:        "string",
					Description: ref.Description,
				})
			}
			if !found {
				return fmt.Errorf("entity %q: reference %q: no request body schema found", entityName, ref.Path)
			}
		}
	}
	return nil
}

// injectIntoTargetSDKKey returns the SDK payload key of an InjectInto target
// (given by its CRD JSON name): its OAS property name, under which the SDK
// request unmarshals it. Deriving it back from the CRD JSON name does not
// round-trip for every name (a camelCase OAS name like "policyType" would
// become "policy_type"), so that is only a fallback.
func (g *Generator) injectIntoTargetSDKKey(entityName, injectInto string) string {
	if target := findAPISpecProperty(g.parsed, entityName, injectInto); target != nil {
		return target.Name
	}
	return sdkJSONKey(injectInto)
}

// validateReverseWatchReferences rejects reverseWatch on reference shapes the
// generated <Referrer>RefsTo<Kind> accessor does not support: per-element ref
// lists (a [][]<RefType>) and single ObjectRef fields.
func validateReverseWatchReferences(entityName string, refs []TemplateReferenceConfig) error {
	for _, ref := range refs {
		if !ref.ReverseWatch {
			continue
		}
		if ref.NestedArrayList || ref.ObjectRefField {
			return fmt.Errorf("entity %q: reference %q: reverseWatch is not supported for this reference shape", entityName, ref.Path)
		}
	}
	return nil
}

// reverseWatchReferrer describes a referring entity with a reverseWatch
// reference to an entity, whose controller watches it.
type reverseWatchReferrer struct {
	// Referrer is the referring entity kind, e.g. "AIGatewayPolicy".
	Referrer string
	// LiteralGoField is the Go field of the reference's InjectInto target on
	// the referrer's APISpec (e.g. "Type"), set only for an InjectInto
	// reference: referrers may then set it literally to the referenced
	// object's Konnect key instead of using the reference.
	LiteralGoField string
	// KonnectKeySuffix names the referenced entity's index on its Konnect key
	// (IndexField<Entity>On<KonnectKeySuffix>): "KonnectName" or "KonnectID",
	// following the reference's resolvesTo. Set together with LiteralGoField.
	KonnectKeySuffix string
}

// konnectKeyIndexSuffix returns the name suffix of the index on a referenced
// entity's Konnect key for a reference resolving to resolvesTo.
func konnectKeyIndexSuffix(resolvesTo string) string {
	if resolvesTo == "id" {
		return "KonnectID"
	}
	return "KonnectName"
}

// reverseWatchReferrers returns the referring entities (sorted) with a
// reverseWatch reference to entityName, whose controller must watch them.
func (g *Generator) reverseWatchReferrers(entityName string) []reverseWatchReferrer {
	var referrers []reverseWatchReferrer
	for referrer, refs := range g.config.References {
		for _, ref := range refs {
			if !ref.ReverseWatch || len(ref.Kinds) != 1 || ref.Kinds[0] != entityName {
				continue
			}
			rw := reverseWatchReferrer{Referrer: referrer}
			if ref.InjectInto != "" && !g.hasRootUnionEntity(referrer) {
				rw.LiteralGoField = goFieldName(g.injectIntoTargetSDKKey(referrer, ref.InjectInto))
				rw.KonnectKeySuffix = konnectKeyIndexSuffix(ref.ResolvesTo)
			}
			referrers = append(referrers, rw)
			break
		}
	}
	slices.SortFunc(referrers, func(a, b reverseWatchReferrer) int { return strings.Compare(a.Referrer, b.Referrer) })
	return referrers
}

// konnectKeyIndex describes an index on an entity's "<gatewayID>/<Konnect
// key>", used to find the objects referrers name literally.
type konnectKeyIndex struct {
	// Suffix is the index name suffix: "KonnectName" or "KonnectID".
	Suffix string
	// Getter is the method returning the Konnect key, e.g. "GetKonnectName".
	Getter string
}

// konnectKeyIndexes returns the Konnect-key indexes entityName needs because
// reverseWatch InjectInto references target it.
func (g *Generator) konnectKeyIndexes(entityName string) []konnectKeyIndex {
	seen := make(map[string]bool)
	var indexes []konnectKeyIndex
	for _, rw := range g.reverseWatchReferrers(entityName) {
		if rw.KonnectKeySuffix == "" || seen[rw.KonnectKeySuffix] {
			continue
		}
		seen[rw.KonnectKeySuffix] = true
		indexes = append(indexes, konnectKeyIndex{Suffix: rw.KonnectKeySuffix, Getter: "Get" + rw.KonnectKeySuffix})
	}
	slices.SortFunc(indexes, func(a, b konnectKeyIndex) int { return strings.Compare(a.Suffix, b.Suffix) })
	return indexes
}

// literalTargetIndexes returns the Go fields of entityName's APISpec that its
// InjectInto references target, indexed on "<gatewayID>/<value>" so that the
// entities naming a referenced object literally (rather than through the
// reference) can be found: by the entity's own watch on the referenced kind,
// and by the referenced kind's reverse watch.
func (g *Generator) literalTargetIndexes(entityName string) []string {
	if g.hasRootUnionEntity(entityName) {
		return nil
	}
	var fields []string
	for _, ref := range g.config.References[entityName] {
		if ref.InjectInto == "" {
			continue
		}

		field := goFieldName(g.injectIntoTargetSDKKey(entityName, ref.InjectInto))
		if !slices.Contains(fields, field) {
			fields = append(fields, field)
		}
	}
	slices.Sort(fields)
	return fields
}

func (g *Generator) hasRootUnionEntity(entityName string) bool {
	schema := findEntitySchema(g.parsed, entityName)
	return schema != nil && hasRootOneOf(schema)
}

// isInjectIntoTarget reports whether jsonFieldName is the InjectInto target of
// one of entityName's additive references.
func (g *Generator) isInjectIntoTarget(entityName, jsonFieldName string) bool {
	for _, ref := range g.config.References[entityName] {
		if ref.InjectInto == jsonFieldName {
			return true
		}
	}
	return false
}

// injectIntoReferenceXValidations returns the type-level CEL markers requiring
// exactly one of each additive reference and its InjectInto target to be set.
func injectIntoReferenceXValidations(refs []config.ReferenceConfig) []string {
	var markers []string
	for _, ref := range refs {
		if ref.InjectInto == "" {
			continue
		}
		field := strings.TrimPrefix(ref.Path, "spec.apiSpec.")
		markers = append(markers, fmt.Sprintf(
			`+kubebuilder:validation:XValidation:rule="!has(self.spec) || !has(self.spec.apiSpec) || has(self.spec.apiSpec.%s) != has(self.spec.apiSpec.%s)", message="exactly one of spec.apiSpec.%s and spec.apiSpec.%s must be set"`,
			ref.InjectInto, field, ref.InjectInto, field,
		))
	}
	return markers
}

// referenceForField returns the ReferenceConfig for the given entity+field if
// that field is configured as an inter-CR reference, or nil otherwise.
// propName is the top-level JSON/OpenAPI property name directly under
// spec.apiSpec (e.g. "policies"). Nested references are handled by
// schemaTypeRefFields instead and must not match here just because their leaf
// field has the same name as a top-level APISpec property.
func (g *Generator) referenceForField(entityName, propName string) *config.ReferenceConfig {
	for i, ref := range g.config.References[entityName] {
		const prefix = "spec.apiSpec."
		remainder := strings.TrimPrefix(ref.Path, prefix)
		if remainder == ref.Path || strings.Contains(remainder, ".") {
			continue
		}
		if remainder == propName {
			return &g.config.References[entityName][i]
		}
	}
	return nil
}

// validateReferences verifies that every configured inter-CR reference path
// resolves to an array-typed property in the entity's OAS request-body schema
// and that shared schema fields are ref-typed consistently by every embedding
// entity.
func (g *Generator) validateReferences(parsed *parser.ParsedSpec) error {
	// refTarget uniquely identifies a (possibly shared) schema type field that a
	// reference points at.
	type refTarget struct {
		schemaType string
		field      string
	}
	// refUsage records how a single entity ref-ifies a target.
	type refUsage struct {
		entity      string
		refTypeName string
		resolvesTo  string
		kindsKey    string
	}
	usages := make(map[refTarget][]refUsage)

	// Resolve every configured reference to its owning schema type + leaf field.
	// Iterate entities in a stable order so error messages are deterministic.
	entityNames := make([]string, 0, len(g.config.References))
	for entityName, refs := range g.config.References {
		if len(refs) == 0 {
			continue
		}
		entityNames = append(entityNames, entityName)
	}
	sort.Strings(entityNames)
	for _, entityName := range entityNames {
		for _, ref := range g.config.References[entityName] {
			// The ref struct is emitted into the same package as the generated
			// OAS schema types, so its name must not shadow one of them.
			if refTypeName := ref.TypeName(); refTypeName != "" {
				for schemaName := range parsed.Schemas {
					if fixInitialisms(schemaName) == refTypeName {
						return fmt.Errorf("reference path %q: refTypeName %q collides with the generated OAS schema type %s; set an explicit refTypeName", ref.Path, refTypeName, schemaName)
					}
				}
			}
			schemaType, field, goPath, err := g.refFieldTarget(entityName, ref)
			if err != nil {
				return err
			}
			if len(goPath) > 0 && goPath[len(goPath)-1].ObjectRefField {
				// An ObjectRefField reference targets a single
				// *commonv1alpha1.ObjectRef field. ObjectRef carries no Kind
				// discriminator, so multi-kind references cannot be expressed;
				// and the resolution/injection machinery only supports the
				// top-level apiSpec shape.
				if len(goPath) > 1 {
					return fmt.Errorf("reference path %q: ObjectRef reference fields are only supported at the top level of spec.apiSpec", ref.Path)
				}
				if len(ref.Kinds) != 1 {
					return fmt.Errorf("reference path %q: ObjectRef reference fields support exactly one kind, got %d", ref.Path, len(ref.Kinds))
				}
			}
			// The element-level injection of a nested array reference only
			// rewrites a single reference object per element: an array of
			// by-id/by-name reference objects in each element is not rewritten.
			if len(goPath) > 0 && goPath[len(goPath)-1].ObjectRefItems && isNestedArrayScalar(goPath) {
				return fmt.Errorf("reference path %q: an array of by-id/by-name reference objects inside an array of objects is not supported", ref.Path)
			}
			if len(goPath) > 0 && goPath[len(goPath)-1].ItemObjectKey != "" && isNestedArrayScalar(goPath) {
				return fmt.Errorf("reference path %q: an array of reference item objects inside an array of objects is not supported", ref.Path)
			}
			if len(goPath) > 1 {
				// A reference that passes through the "acls" union rebuilds that
				// union value instead of overwriting a single key, so it is
				// handled by the ACL injection template. Every other nested
				// reference (e.g. a "policies" leaf sitting directly on a
				// root-union variant member) is handled generically by
				// nestedRefInjections, which only needs a resolvable Go
				// field-access chain ending in an array leaf — already
				// guaranteed by refFieldTarget — as long as it doesn't pass
				// through a non-discriminated property-level union, whose
				// CRD-side "type" wrapper and variant-key nesting the generic
				// write does not unwrap.
				// An ObjectRefLeaf is exempt from this restriction: it overwrites its
				// own key in place with a plain object value, and flattenSDKUnions
				// (see zz_generated_common_types.go) already collapses every ancestor
				// union wrapper at its generated path (sdkOpsUnionFlattenField), so no
				// reconstruction is needed regardless of how many unions the path
				// passes through.
				// A DISCRIMINATED property-level union (e.g. the MCP server access
				// union's consumer/oauthAccessToken arms) is exempt for the same
				// reason: reference injections run on the pre-flatten payload where
				// the union wrapper and variant keys still exist, and flattenSDKUnions
				// collapses the union afterward. Non-discriminated anyOf wrappers are
				// not flattened by that helper, so they stay rejected.
				if !hasACLUnion(goPath) && !goPath[len(goPath)-1].ObjectRefLeaf {
					for _, seg := range goPath[:len(goPath)-1] {
						if seg.UnionWrapper && seg.JSONKey != "" && !seg.Discriminated {
							return fmt.Errorf("reference path %q: nested references through a non-discriminated property-level union are not supported", ref.Path)
						}
					}
				}
				// A nested array-scalar reference (scalar leaf reached through a
				// non-leaf array of objects) only supports plain-object hops
				// between the array and the leaf: a union hop inside the array
				// elements is not navigable in the SDK payload for a reference
				// replacing the leaf's value. A reference replacing a
				// by-id/by-name reference object only rewrites the reference
				// objects found in each element, so it can also go through
				// discriminated unions, whose variant keys are
				// still in the payload when references are injected (unions are
				// flattened afterwards): elements whose selected arm doesn't
				// lead to the leaf are skipped. That only holds for entities
				// whose schema is a root union (flattened after injection, see
				// selectedSDKOpsPayload): other entities flatten unions before
				// references are injected, where the variant keys are gone.
				if isNestedArrayScalar(goPath) {
					arrayIdx := arraySegmentIndex(goPath)
					entitySchema := findEntitySchema(parsed, entityName)
					rootUnion := entitySchema != nil && hasRootOneOf(entitySchema)
					rewritesObjects := goPath[len(goPath)-1].ObjectRefLeaf
					for _, seg := range goPath[arrayIdx+1 : len(goPath)-1] {
						if rewritesObjects && rootUnion && (seg.UnionVariant || (seg.UnionWrapper && seg.Discriminated)) {
							continue
						}
						if seg.UnionWrapper || seg.UnionVariant {
							return fmt.Errorf("reference path %q: nested array references only support plain-object hops between the array and the leaf", ref.Path)
						}
					}
				}
			}
			usage := refUsage{
				entity:      entityName,
				refTypeName: ref.TypeName(),
				resolvesTo:  ref.ResolvesTo,
				kindsKey:    kindsKey(ref.Kinds),
			}
			target := refTarget{schemaType: schemaType, field: field}
			usages[target] = append(usages[target], usage)
		}
	}

	// Embedder consistency: if a shared schema-type field is ref-ified by one
	// entity, every OTHER entity whose schema reaches that same schema type must
	// declare a matching reference (same TypeName / ResolvesTo / Kinds). Entity
	// APISpec targets are never shared, so they trivially pass.
	reach := g.entityReachableSchemaTypes(parsed)
	targets := make([]refTarget, 0, len(usages))
	for target := range usages {
		targets = append(targets, target)
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].schemaType != targets[j].schemaType {
			return targets[i].schemaType < targets[j].schemaType
		}
		return targets[i].field < targets[j].field
	})
	for _, target := range targets {
		us := usages[target]
		declaredBy := make(map[string]refUsage, len(us))
		for _, u := range us {
			declaredBy[u.entity] = u
		}
		expected := us[0]
		embedders := make([]string, 0, len(reach))
		for entity := range reach {
			embedders = append(embedders, entity)
		}
		sort.Strings(embedders)
		for _, entity := range embedders {
			if !reach[entity][target.schemaType] {
				continue
			}
			u, ok := declaredBy[entity]
			if !ok {
				return fmt.Errorf("schema type %s field %q is referenced-typed via entity %s but entity %s embeds the same type without a matching references entry", target.schemaType, target.field, expected.entity, entity)
			}
			if u != (refUsage{entity: entity, refTypeName: expected.refTypeName, resolvesTo: expected.resolvesTo, kindsKey: expected.kindsKey}) {
				return fmt.Errorf("schema type %s field %q is referenced-typed inconsistently: entity %s and entity %s declare mismatching references entries", target.schemaType, target.field, expected.entity, entity)
			}
		}
	}

	return nil
}

// kindsKey returns an order-insensitive key for a list of reference kinds so two
// references can be compared for kind equality.
func kindsKey(kinds []string) string {
	sorted := append([]string(nil), kinds...)
	sort.Strings(sorted)
	return strings.Join(sorted, "\x00")
}

// entityReachableSchemaTypes maps each request-body entity name to the set of
// generated Go type names of the named component schemas its schema transitively
// reaches. It mirrors the referenced-schema traversal Generate performs so the
// embedder-consistency check sees the same reachability.
func (g *Generator) entityReachableSchemaTypes(parsed *parser.ParsedSpec) map[string]map[string]bool {
	result := make(map[string]map[string]bool)
	for name, schema := range parsed.RequestBodies {
		entityName := parser.GetEntityNameFromType(name)
		refs := make(map[string]bool)
		g.collectNamedReferencedSchemas(schema, refs)
		g.expandReferencedSchemas(parsed, refs)
		goTypes := make(map[string]bool, len(refs))
		for raw := range refs {
			goTypes[fixInitialisms(raw)] = true
		}
		result[entityName] = goTypes
	}
	return result
}

// expandReferencedSchemas grows refs to a fixed point: schemas chosen for
// emission may themselves reference further named schemas via their properties
// or oneOf/anyOf variants.
func (g *Generator) expandReferencedSchemas(parsed *parser.ParsedSpec, refs map[string]bool) {
	worklist := make([]string, 0, len(refs))
	for name := range refs {
		worklist = append(worklist, name)
	}
	for len(worklist) > 0 {
		name := worklist[len(worklist)-1]
		worklist = worklist[:len(worklist)-1]
		schema, ok := parsed.Schemas[name]
		if !ok {
			continue
		}
		before := len(refs)
		g.collectNamedReferencedSchemas(schema, refs)
		if len(refs) > before {
			for n := range refs {
				worklist = append(worklist, n)
			}
		}
	}
}

// refFieldTarget resolves a reference path (e.g. "spec.apiSpec.access.acls.allow.allow")
// through the entity's parsed schema to the generated Go type name of the schema
// that owns the leaf field, and the leaf field's JSON name. Top-level paths
// (e.g. "spec.apiSpec.policies") resolve to the entity's <Entity>APISpec type.
// The final property must be an array. Errors name the full offending path.
//
// goPath is the Go field-access chain for the path: one GoPathSegment per
// path segment, recording the generated Go field name and whether that field
// is a pointer (union wrapper fields, and the discriminated variant field
// selected when descending into a oneOf, are always pointers). It is used to
// emit nil-guarded accessors for nested reference paths.
func (g *Generator) refFieldTarget(entityName string, ref config.ReferenceConfig) (schemaTypeName string, fieldJSONName string, goPath []GoPathSegment, err error) {
	parts := strings.Split(ref.Path, ".")
	if len(parts) < 3 || parts[0] != "spec" || parts[1] != "apiSpec" {
		return "", "", nil, fmt.Errorf("reference path %q must start with \"spec.apiSpec.\"", ref.Path)
	}
	segments := parts[2:]

	entitySchema := findEntitySchema(g.parsed, entityName)
	if entitySchema == nil {
		return "", "", nil, fmt.Errorf("entity %q: schema not found for reference path %q", entityName, ref.Path)
	}

	typeName := entityName + "APISpec"
	schema := entitySchema
	var union *parser.Property
	var unionPrefix string
	// unionTypeName is the generated Go type name of the union wrapper
	// currently being walked (needed when a flattened variant is itself the
	// leaf: the leaf field lives on the wrapper, not on a variant struct).
	var unionTypeName string
	var goPathSegments []GoPathSegment
	// sawArray tracks whether the walk has descended through a non-leaf array
	// of objects (see the Array segments below), which allows the final
	// segment to be a scalar rather than an array (its "many" cardinality
	// comes from the enclosing array instead).
	var sawArray bool

	// Root-level oneOf: the entity schema is itself a discriminated union. The
	// generated APISpec embeds a *<Entity>Config union wrapper (inline in JSON,
	// so the hop has no JSON key of its own) whose variant fields the first
	// path segment selects.
	if hasRootOneOf(entitySchema) && ref.InjectInto == "" {
		union = &parser.Property{
			Name:                 entityName + "Config",
			OneOf:                entitySchema.OneOf,
			Discriminator:        entitySchema.Discriminator,
			DiscriminatorMapping: entitySchema.DiscriminatorMapping,
		}
		unionTypeName = generatedUnionTypeName(union, "")
		goPathSegments = append(goPathSegments, GoPathSegment{
			Name:                     goFieldName(entityName + "Config"),
			Pointer:                  true,
			UnionWrapper:             true,
			UnionTypeName:            unionTypeName,
			UnionDiscriminatorGoName: unionDiscriminatorGoName(union),
		})
	}

	for i, seg := range segments {
		final := i == len(segments)-1

		if union != nil {
			// Descend into the union variant whose JSON name matches the segment.
			var matched *unionVariant
			for _, v := range g.buildUnionVariants(union, generatedUnionTypeName(union, unionPrefix)) {
				if jsonName(v.discValue) == seg {
					vc := v
					matched = &vc
					break
				}
			}
			if matched == nil {
				return "", "", nil, fmt.Errorf("reference path %q: segment %q does not match any union variant", ref.Path, seg)
			}
			if final {
				// A flattened variant IS the leaf field on the union wrapper
				// (e.g. {type: allow, allow: [...]}); a nested one is a struct
				// and cannot end the path.
				inner := matched.flattenedInner
				if inner == nil {
					return "", "", nil, fmt.Errorf("reference path %q: final segment %q resolves to a union variant, not an array field", ref.Path, seg)
				}
				goPathSegments = append(goPathSegments, GoPathSegment{
					Name:              matched.fieldName,
					Pointer:           !matched.flattenedNilable,
					JSONKey:           seg,
					UnionVariant:      true,
					LeafArray:         inner.Type == "array",
					VariantProperties: 1,
				})
				return unionTypeName, jsonName(inner.Name), goPathSegments, nil
			}
			// The variant field on the union wrapper struct is always a pointer.
			goPathSegments = append(goPathSegments, GoPathSegment{Name: matched.fieldName, Pointer: true, JSONKey: seg, UnionVariant: true})
			variantSchema, variantType, verr := g.unionVariantSchema(union, *matched)
			if verr != nil {
				return "", "", nil, fmt.Errorf("reference path %q: %w", ref.Path, verr)
			}
			goPathSegments[len(goPathSegments)-1].VariantProperties = len(variantSchema.Properties)
			schema = variantSchema
			typeName = variantType
			union = nil
			continue
		}

		var prop *parser.Property
		for _, p := range schema.Properties {
			// Reference properties (IsReference) are rendered as a
			// *commonv1alpha1.ObjectRef field whose JSON tag carries a "Ref"
			// suffix (see jsonTagForProperty), so a path segment naming the CRD
			// field (e.g. "parentPageIDRef") matches them too.
			if jsonName(p.Name) == seg || p.Name == seg || (p.IsReference && jsonTagForProperty(p) == seg) {
				prop = p
				break
			}
		}
		if prop == nil {
			return "", "", nil, fmt.Errorf("reference path %q: segment %q does not match any field", ref.Path, seg)
		}

		if final {
			// An object-ref leaf is a single object field (an inline oneOf, or a
			// $ref to a oneOf or anyOf schema, e.g. SchemaRegistryReference's
			// by-id/by-name variants or VirtualClusterReference) standing in for one
			// reference, rather than an array of them.
			objectRefLeaf := prop.Type != "array" && isObjectRefUnion(g.parsed, prop)
			// Likewise, an array whose items are such reference objects holds
			// one reference per item.
			objectRefItems := prop.Type == "array" && prop.Items != nil && isObjectRefUnion(g.parsed, prop.Items)
			// A plain string field sitting directly on apiSpec (the reference
			// path is a single segment, so there's no enclosing array or
			// oneOf/anyOf wrapper to borrow cardinality from) is also a valid
			// single-reference target: its cardinality is exactly one, same as
			// an objectRefLeaf, it just has nothing to unwrap. Restricted to
			// "string" (not just "not array") so a direct object-typed field
			// (e.g. a nested config object with no reference semantics of its
			// own) still isn't mistaken for a reference target.
			directScalarLeaf := len(segments) == 1 && prop.Type == "string" && !objectRefLeaf
			// An OAS reference property (string uuid marked IsReference) is a
			// valid scalar leaf: its CRD field is a single *ObjectRef.
			objectRefField := prop.IsReference && prop.Type != "array"
			// An array whose items are a plain object holding a property
			// equal to resolvesTo (e.g. "datastores" holding {name}) keeps
			// that OAS item shape in the SDK payload: each resolved Konnect
			// value is wrapped back under the key on injection.
			var itemObjectKey, itemSchemaName string
			var itemExtraProps []*parser.Property
			// An array of by-id/by-name reference objects replaced by the ref
			// struct sends one {<resolvesTo>: value} object per reference, the
			// by-id or by-name variant of the OAS item.
			if objectRefItems && ref.ResolvesTo != "" {
				itemObjectKey = ref.ResolvesTo
			}
			if prop.Type == "array" && prop.Items != nil && ref.ResolvesTo != "" && !objectRefItems {
				var itemProps []*parser.Property
				var itemOneOf, itemAnyOf bool
				if prop.Items.RefName != "" {
					if s := g.parsed.Schemas[prop.Items.RefName]; s != nil {
						itemProps = s.Properties
						itemOneOf, itemAnyOf = len(s.OneOf) > 0, len(s.AnyOf) > 0
					}
				} else {
					itemProps = prop.Items.Properties
					itemOneOf, itemAnyOf = len(prop.Items.OneOf) > 0, len(prop.Items.AnyOf) > 0
				}
				// The item keeps its shape when it is not a union and the
				// resolvesTo property is present. Every other property of the
				// item (e.g. the AIGatewayModelDatastoreRef purpose) is carried
				// over onto the ref struct and copied back into each item on
				// injection (see ItemExtraProps).
				hasResolvesTo := false
				var extras []*parser.Property
				for _, p := range itemProps {
					if jsonName(p.Name) == ref.ResolvesTo && p.Default == nil {
						hasResolvesTo = true
						continue
					}
					extras = append(extras, p)
				}
				if !itemOneOf && !itemAnyOf && hasResolvesTo {
					itemObjectKey = ref.ResolvesTo
					if len(extras) > 0 {
						for _, p := range extras {
							if err := validateRefItemExtraProp(p); err != nil {
								return "", "", nil, fmt.Errorf("reference path %q: item property %q: %w", ref.Path, p.Name, err)
							}
						}
						itemExtraProps = extras
						itemSchemaName = prop.Items.RefName
					}
				}
			}
			if prop.Type != "array" && !sawArray && !objectRefLeaf && !objectRefField && !directScalarLeaf {
				return "", "", nil, fmt.Errorf("reference path %q must be an array property, got %q", ref.Path, prop.Type)
			}
			// A scalar leaf inside a non-leaf array (sawArray), or a single
			// object-ref leaf, is a pointer when the leaf field itself is
			// optional (an array-typed leaf is never a pointer). An ObjectRef
			// field is always rendered as a pointer.
			// A $ref to an anyOf-registered schema is rendered as a pointer even
			// when required (see goTypeInCRD), e.g. a static key reference.
			// A by-id/by-name reference object replaced by the ref struct holds
			// the ref struct itself: a pointer only when the field is optional,
			// whatever the reference object it replaces.
			leafPointer := objectRefField || (prop.Type != "array" && (!prop.Required || prop.Nullable ||
				(!objectRefLeaf && prop.RefName != "" && g.anyOfSchemaNames[prop.RefName])))
			leafName, leafJSONKey := goFieldName(prop.Name), jsonName(prop.Name)
			if objectRefField {
				leafName += "Ref"
				leafJSONKey += "Ref"
			}
			goPathSegments = append(goPathSegments, GoPathSegment{Name: leafName, Pointer: leafPointer, JSONKey: leafJSONKey, ObjectRefLeaf: objectRefLeaf, ObjectRefItems: objectRefItems, LeafArray: prop.Type == "array", ObjectRefField: objectRefField, ItemObjectKey: itemObjectKey, ItemExtraProps: itemExtraProps, ItemSchemaName: itemSchemaName})
			return typeName, jsonName(prop.Name), goPathSegments, nil
		}

		switch {
		case len(prop.OneOf) > 0 || len(prop.AnyOf) > 0:
			// oneOf/anyOf properties are rendered as a pointer to the generated
			// union type (see goTypeInCRD/goType).
			unionTypeName = generatedUnionTypeName(prop, typeName)
			goPathSegments = append(goPathSegments, GoPathSegment{
				Name:                     goFieldName(prop.Name),
				Pointer:                  true,
				JSONKey:                  jsonName(prop.Name),
				UnionWrapper:             true,
				Discriminated:            prop.Discriminator != "",
				UnionTypeName:            unionTypeName,
				UnionDiscriminatorGoName: unionDiscriminatorGoName(prop),
			})
			union = prop
			unionPrefix = typeName
		case prop.RefName != "" && !prop.IsReference && refTargetHasRootOneOf(g.parsed, prop.RefName):
			// $ref to a discriminated-union schema (e.g. a "config" property
			// whose value is itself a oneOf component schema): descend as a
			// union, mirroring the entity root-oneOf handling above, rather
			// than as a plain object.
			refSchema := g.parsed.Schemas[prop.RefName]
			u := &parser.Property{
				Name:                 fixInitialisms(prop.RefName),
				OneOf:                refSchema.OneOf,
				Discriminator:        refSchema.Discriminator,
				DiscriminatorMapping: refSchema.DiscriminatorMapping,
			}
			unionTypeName = u.Name
			goPathSegments = append(goPathSegments, GoPathSegment{
				Name:                     goFieldName(prop.Name),
				Pointer:                  true,
				JSONKey:                  jsonName(prop.Name),
				UnionWrapper:             true,
				Discriminated:            u.Discriminator != "",
				UnionTypeName:            unionTypeName,
				UnionDiscriminatorGoName: unionDiscriminatorGoName(u),
			})
			union = u
			unionPrefix = ""
		case prop.RefName != "" && !prop.IsReference:
			// $ref properties whose target schema is anyOf-registered are
			// rendered as a pointer (see goTypeInCRD/writeSchemaField's
			// `g.anyOfSchemaNames[prop.RefName]` check); mirror that here so
			// the accessor emits a nil guard for this segment too.
			refSchema := g.parsed.Schemas[prop.RefName]
			if refSchema == nil {
				return "", "", nil, fmt.Errorf("reference path %q: schema %q not found", ref.Path, prop.RefName)
			}
			goPathSegments = append(goPathSegments, GoPathSegment{Name: goFieldName(prop.Name), Pointer: g.anyOfSchemaNames[prop.RefName], JSONKey: jsonName(prop.Name)})
			schema = refSchema
			typeName = fixInitialisms(prop.RefName)
		case len(prop.Properties) > 0:
			goPathSegments = append(goPathSegments, GoPathSegment{Name: goFieldName(prop.Name), JSONKey: jsonName(prop.Name)})
			typeName = g.inlineTypeName(entityName, typeName, prop.Name)
			schema = &parser.Schema{Properties: prop.Properties}
		case prop.Type == "array" && prop.Items != nil && prop.Items.RefName != "":
			goPathSegments = append(goPathSegments, GoPathSegment{Name: goFieldName(prop.Name), JSONKey: jsonName(prop.Name), Array: true})
			sawArray = true
			itemSchema := g.parsed.Schemas[prop.Items.RefName]
			if itemSchema == nil {
				return "", "", nil, fmt.Errorf("reference path %q: schema %q not found", ref.Path, prop.Items.RefName)
			}
			schema = itemSchema
			typeName = fixInitialisms(prop.Items.RefName)
		case prop.Type == "array" && prop.Items != nil && len(prop.Items.Properties) > 0:
			goPathSegments = append(goPathSegments, GoPathSegment{Name: goFieldName(prop.Name), JSONKey: jsonName(prop.Name), Array: true})
			sawArray = true
			typeName = g.inlineTypeName(entityName, typeName, prop.Name)
			schema = &parser.Schema{Properties: prop.Items.Properties}
		default:
			return "", "", nil, fmt.Errorf("reference path %q: cannot descend through segment %q", ref.Path, seg)
		}
	}

	return "", "", nil, fmt.Errorf("reference path %q: resolved to no field", ref.Path)
}

// schemaTypeRefFields returns a map keyed by shared schema Go type name whose
// value maps a leaf JSON field name to the generated ref struct type name that
// should replace the field's OAS-derived element type. It is built once from
// every entity's configured references via refFieldTarget and memoized. Targets
// that resolve to an entity's <Entity>APISpec (top-level references) are handled
// separately by generateCRDType/referenceForField and are irrelevant here since
// APISpec types are not emitted by generateSchemaTypes.
func (g *Generator) schemaTypeRefFields() map[string]map[string]string {
	if g.schemaTypeRefFieldsCache != nil {
		return g.schemaTypeRefFieldsCache
	}
	m := map[string]map[string]string{}
	entityNames := make([]string, 0, len(g.config.References))
	for entityName := range g.config.References {
		entityNames = append(entityNames, entityName)
	}
	sort.Strings(entityNames)
	for _, entityName := range entityNames {
		for _, ref := range g.config.References[entityName] {
			schemaType, field, _, err := g.refFieldTarget(entityName, ref)
			if err != nil {
				// Reference paths are validated by validateReferences before code
				// generation; skip anything that fails to resolve here.
				continue
			}
			if schemaType == entityName+"APISpec" {
				continue
			}
			if m[schemaType] == nil {
				m[schemaType] = map[string]string{}
			}
			m[schemaType][field] = ref.TypeName()
		}
	}
	g.schemaTypeRefFieldsCache = m
	return m
}

// unionVariantSchema resolves the schema and generated Go type name for a
// selected union variant. buildUnionVariants leaves source nil when the union is
// driven by a discriminator mapping, so fall back to the mapping's ref name.
func (g *Generator) unionVariantSchema(union *parser.Property, variant unionVariant) (*parser.Schema, string, error) {
	if variant.source != nil {
		if variant.source.RefName != "" {
			s := g.parsed.Schemas[variant.source.RefName]
			if s == nil {
				return nil, "", fmt.Errorf("schema %q not found for union variant %q", variant.source.RefName, variant.discValue)
			}
			return s, variant.goTypeName, nil
		}
		if len(variant.source.Properties) > 0 {
			return &parser.Schema{Properties: variant.source.Properties}, variant.goTypeName, nil
		}
	}
	if refName := union.DiscriminatorMapping[variant.discValue]; refName != "" {
		s := g.parsed.Schemas[refName]
		if s == nil {
			return nil, "", fmt.Errorf("schema %q not found for union variant %q", refName, variant.discValue)
		}
		return s, fixInitialisms(refName), nil
	}
	return nil, "", fmt.Errorf("cannot descend into union variant %q", variant.discValue)
}

// TemplateNameAccessor describes how the generated GetKonnectName() method
// reads an entity's "name" property. Ordinary entities have it as a
// top-level field; root-oneOf entities (e.g. AIGatewayModelProvider, whose
// request schema is a discriminated union of provider types) carry "name" on
// each variant instead, so GetKonnectName() switches on the union's type.
type TemplateNameAccessor struct {
	// IsUnion is true when "name" must be read from a root-level discriminated
	// union's selected variant rather than a shared top-level field.
	IsUnion bool
	// WrapperFieldName is the Go (embedded) field name of the root-union
	// wrapper, e.g. "AIGatewayModelProviderConfig". Only set when IsUnion.
	WrapperFieldName string
	// Variants are the union arms that have their own "name" property. Arms
	// without one are skipped: GetKonnectName() falls through to "" for them.
	// Only set when IsUnion.
	Variants []TemplateNameAccessorVariant
}

// TemplateNameAccessorVariant is one union arm with its own "name" property.
type TemplateNameAccessorVariant struct {
	// TypeConst is the discriminator constant selecting this variant.
	TypeConst string
	// FieldName is the variant's Go field name on the union wrapper.
	FieldName string
}

// entityNameAccessor determines how to read entityName's "name" property for
// the generated GetKonnectName() method (see crdFuncsTemplate), accounting
// for root-oneOf entities whose "name" lives on each variant. Returns nil
// when no "name" property is reachable, in which case no GetKonnectName() is
// emitted.
func (g *Generator) entityNameAccessor(schema *parser.Schema) *TemplateNameAccessor {
	if !hasRootOneOf(schema) {
		for _, p := range schema.Properties {
			if jsonName(p.Name) == "name" {
				return &TemplateNameAccessor{}
			}
		}
		return nil
	}
	if g.parsed == nil {
		// unionVariantSchema needs the parsed spec to resolve each variant's
		// schema; without it there's no way to tell which variants carry
		// "name", so skip generating GetKonnectName() rather than guess.
		return nil
	}

	union := buildRootUnionProperty(schema)
	typeName := generatedUnionTypeName(union, "")
	variants := g.buildUnionVariants(union, typeName)
	fieldVariants := buildUnionFieldVariants(variants, typeName)
	result := &TemplateNameAccessor{IsUnion: true, WrapperFieldName: typeName}
	for i, v := range variants {
		variantSchema, _, err := g.unionVariantSchema(union, v)
		if err != nil {
			continue
		}
		hasName := false
		for _, p := range variantSchema.Properties {
			if jsonName(p.Name) == "name" {
				hasName = true
				break
			}
		}
		if !hasName {
			continue
		}
		result.Variants = append(result.Variants, TemplateNameAccessorVariant{
			TypeConst: fieldVariants[i].TypeConst,
			FieldName: fieldVariants[i].FieldName,
		})
	}
	if len(result.Variants) == 0 {
		return nil
	}
	return result
}

// entityHasReferences returns true if the entity has at least one configured reference.
func (g *Generator) entityHasReferences(entityName string) bool {
	return len(g.config.References[entityName]) > 0
}

// entityAssociations returns the association configs for the entity, if any.
func (g *Generator) entityAssociations(entityName string) []config.AssociationConfig {
	return g.config.Associations[entityName]
}

// entityHasParentRefReplacement returns true when the entity is configured with
// a ParentRef that replaces an API spec field. In that case the SDK request body
// builder must inject the replaced field from the resolved parent status ID.
func (g *Generator) entityHasParentRefReplacement(entityName string) bool {
	if g.config.ReconcilerConfig == nil {
		return false
	}
	rc, ok := g.config.ReconcilerConfig[entityName]
	if !ok || rc == nil || rc.ParentRef == nil {
		return false
	}
	return rc.ParentRef.ReplacesAPISpecField != ""
}

// schemaUsesObjectRef returns true if the schema has dependencies or reference
// properties that will generate ObjectRef fields.
func schemaUsesObjectRef(schema *parser.Schema) bool {
	if len(schema.Dependencies) > 0 {
		return true
	}
	for _, prop := range schema.Properties {
		if !skipProperty(prop) && prop.IsReference {
			return true
		}
	}
	return false
}

// schemaHasReferenceProperties returns true if the schema has reference
// properties (as opposed to dependencies) that generate ObjectRef fields even
// when the parent ref field uses a custom type.
func schemaHasReferenceProperties(schema *parser.Schema) bool {
	for _, prop := range schema.Properties {
		if !skipProperty(prop) && prop.IsReference {
			return true
		}
	}
	return false
}

func (g *Generator) schemaTypeUsesObjectRef(typeName string, schema *parser.Schema) bool {
	if len(schema.Dependencies) > 0 {
		return true
	}
	for _, prop := range schema.Properties {
		if g.shouldSkipSchemaProperty(typeName, prop) {
			continue
		}
		if prop.IsReference {
			return true
		}
	}
	return false
}

func (g *Generator) shouldSkipSchemaProperty(typeName string, prop *parser.Property) bool {
	if prop == nil {
		return true
	}
	if skipProperty(prop) {
		return true
	}
	if len(g.config.SchemaFieldOmissions) == 0 {
		return false
	}
	fields := g.config.SchemaFieldOmissions[typeName]
	if len(fields) == 0 {
		return false
	}
	return fields[jsonName(prop.Name)]
}

// objectRefTypeName returns the Go type name for ObjectRef, qualified with the
// import alias when ObjectRef is imported from an external package.
func (g *Generator) objectRefTypeName() string {
	if g.objectRefImported() {
		return g.importedTypePrefix() + "ObjectRef"
	}
	return "ObjectRef"
}

// namespacedRefTypeName returns the Go type name for NamespacedRef, qualified
// with the import alias when ObjectRef (and therefore NamespacedRef) is
// imported from an external package.
func (g *Generator) namespacedRefTypeName() string {
	if g.objectRefImported() {
		return g.importedTypePrefix() + "NamespacedRef"
	}
	return "NamespacedRef"
}

// importedTypePrefix returns the package qualifier prefix for types imported
// from the ObjectRef external package (e.g. "commonv1alpha1.").
func (g *Generator) importedTypePrefix() string {
	imp := g.config.CommonTypes.ObjectRef.Import
	return importQualifier(imp)
}

func importQualifier(imp *config.ImportConfig) string {
	if imp == nil {
		return ""
	}
	if imp.Alias != "" {
		return imp.Alias + "."
	}
	parts := strings.Split(imp.Path, "/")
	return parts[len(parts)-1] + "."
}

// sdkOpsImport represents a single import needed for SDK ops generation.
type sdkOpsImport struct {
	Alias string
	Path  string
}

// sdkOpsMethod represents a single SDK conversion method to generate.
type sdkOpsMethod struct {
	MethodName  string
	TypeName    string
	ImportAlias string
	ImportPath  string

	// OpName is the config op name ("create", "update", ...) this method was
	// built from. Used to tell create and update methods apart reliably;
	// MethodName can't be pattern-matched for this because the SDK request
	// type name doesn't always start with "Create" (e.g. "SchemaRegistryCreate").
	OpName string

	NestedUnionFields []sdkOpsNestedUnionField

	// IsOperationsWrapped is true when the method's SDK type is in the operations
	// package (a fully-wrapped request struct combining path params and the JSON
	// body). In that case the conversion must unmarshal the payload into the body
	// component type and wrap it in the operations request struct, because the body
	// lives under a named (non-embedded) field that JSON payload keys don't match.
	IsOperationsWrapped   bool
	ComponentsImportAlias string
	BodyTypeName          string // e.g. "CreateAIGatewayConsumerCredentialRequest"
	BodyFieldName         string // field name on the operations request struct
	BodyFieldPointer      bool
}

type sdkOpsRootUnionMethod struct {
	sdkOpsMethod

	IsCreate bool
	// FromPayloadMethodName is the unexported companion builder that converts an
	// already-computed SDK payload map into the SDK request. Only emitted (and
	// called) when the entity has configured references, so that the resolved
	// values can be injected into the payload between computation and conversion.
	FromPayloadMethodName string
}

type sdkOpsTestMethod struct {
	sdkOpsMethod

	ExpectError           bool
	ExpectedErrorContains string
	TestFields            []sdkOpsTestField
}

// sdkOpsBoolField represents a boolean field path that needs normalization
// from the CRD's Enabled/Disabled enum strings back to JSON booleans.
type sdkOpsBoolField struct {
	Label string
	Path  []string
}

// sdkOpsConstField represents a const discriminator that was stripped from the
// CRD struct but is required by the SDK request type, to be re-injected at the
// given payload path (e.g. Path=[anthropic config auth], Key="type", Value="basic").
type sdkOpsConstField struct {
	Label string
	Path  []string
	Key   string
	Value string
}

// sdkOpsTestField represents a field to populate in the generated test.
type sdkOpsTestField struct {
	FieldName     string
	JSONName      string
	TestValue     string
	ExpectedValue string
}

type sdkOpsNestedUnionField struct {
	FieldName       string
	JSONName        string
	TargetFieldName string
	Variants        []sdkOpsNestedUnionVariant
}

type sdkOpsNestedUnionVariant struct {
	FieldName       string
	JSONName        string
	TypeValue       string
	MemberTypeName  string
	ConstructorName string
}

type sdkOpsRootUnionVariant struct {
	FieldName             string
	JSONName              string
	TypeConstName         string
	CreateVariantTypeName string
	CreateConstructorName string
	UpdatePayloadJSONName string
	UpdateTargetFieldName string
	UpdateVariantTypeName string
	UpdateConstructorName string
	UpdateDirectUnion     bool

	// For operations-wrapped requests: constructors live in components, not operations.
	// WrappedCreateConstructorName and WrappedUpdateConstructorName use the
	// components package and the body-union-type-specific constructor naming pattern:
	// "Create" + bodyTypeName + discValuePascal.
	WrappedCreateConstructorName string
	WrappedUpdateConstructorName string
}

// rootUnionUpdateVariantTypeName returns the SDK type of the update-union
// member matching a create-union variant. Some SDK update unions reuse the
// create variant types (e.g. AIGatewayAuthStrategyKeyAuth in both), while
// others declare dedicated update variants (e.g.
// CreateAIGatewayCustomPolicyInstalledRequest vs.
// UpdateAIGatewayCustomPolicyInstalledRequest). Prefer the create variant
// when the update union declares it, then its Create->Update counterpart,
// and fall back to the create variant otherwise.
func rootUnionUpdateVariantTypeName(createVariantTypeName string, updateMemberTypes map[string]struct{}) string {
	if _, ok := updateMemberTypes[createVariantTypeName]; ok {
		return createVariantTypeName
	}
	if after, ok := strings.CutPrefix(createVariantTypeName, "Create"); ok {
		candidate := "Update" + after
		if _, ok := updateMemberTypes[candidate]; ok {
			return candidate
		}
	}
	return createVariantTypeName
}

// generateSDKOps generates a file with conversion methods from {Entity}APISpec
// to SDK request types using JSON marshal/unmarshal.
func (g *Generator) generateSDKOps(entityName string, schema *parser.Schema, opsConfig *config.EntityOpsConfig) (string, error) {
	imports, methods, err := g.buildSDKOpsMethods(opsConfig)
	if err != nil {
		return "", err
	}
	boolFields := g.collectSDKOpsBoolFields(schema)
	constFields := g.collectSDKOpsConstFields(schema)
	unionUnwrapFields := g.collectSDKOpsUnionUnwrapFields(schema)
	unionFlattenFields := g.collectSDKOpsUnionFlattenFields(schema)
	freeformKeyFields := g.collectSDKOpsFreeformKeyFields(entityName, schema)

	if hasRootOneOf(schema) {
		return g.generateRootUnionSDKOps(entityName, schema, opsConfig, imports, methods, boolFields, constFields, unionUnwrapFields, unionFlattenFields, freeformKeyFields)
	}

	componentsPath := "github.com/Kong/sdk-konnect-go/models/components"
	componentsImportAlias := sdkImportAlias(componentsPath)
	needComponentsImport := false
	standardMethods := make([]sdkOpsMethod, 0, len(methods))
	for _, method := range methods {
		method.NestedUnionFields = g.buildSDKOpsNestedUnionFields(schema, method)
		// When the SDK request type lives in the operations package it is a
		// fully-wrapped request struct (path params + a named body field). The
		// conversion must unmarshal into the body component type and wrap it,
		// because JSON payload keys don't match the wrapper's Go field names.
		if strings.Contains(method.ImportAlias, "sdkkonnectoper") {
			bodyInfo, err := ParseSDKRequestBodyInfo(method.ImportPath, method.TypeName)
			if err != nil {
				return "", fmt.Errorf("failed to inspect SDK request body for %s %s: %w", entityName, method.TypeName, err)
			}
			method.IsOperationsWrapped = true
			method.ComponentsImportAlias = componentsImportAlias
			method.BodyTypeName = bodyInfo.TypeName
			method.BodyFieldName = bodyInfo.FieldName
			method.BodyFieldPointer = bodyInfo.Pointer
			needComponentsImport = true
		}
		standardMethods = append(standardMethods, method)
	}
	if needComponentsImport {
		found := false
		for _, imp := range imports {
			if imp.Path == componentsPath {
				found = true
				break
			}
		}
		if !found {
			imports = append(imports, &sdkOpsImport{Alias: componentsImportAlias, Path: componentsPath})
			sort.Slice(imports, func(i, j int) bool { return imports[i].Path < imports[j].Path })
		}
	}

	tmpl := template.Must(template.New("sdkops").Parse(sdkOpsTemplate))
	var buf strings.Builder
	rc := g.config.ReconcilerConfig[entityName]
	hasParentRefReplacement := rc != nil && rc.ParentRef != nil && rc.ParentRef.ReplacesAPISpecField != ""
	var parentRefReplacesField, parentStatusEntityName string
	if hasParentRefReplacement {
		parentRefReplacesField = rc.ParentRef.ReplacesAPISpecField
		parentStatusEntityName = parentRefStatusEntityName(rootRefDependency(schema), rc)
	}

	references := g.templateReferences(entityName)
	if err := validateReverseWatchReferences(entityName, references); err != nil {
		return "", err
	}
	injections, err := refInjections(references)
	if err != nil {
		return "", fmt.Errorf("entity %s: %w", entityName, err)
	}
	imports, objectRefTypePrefix := g.addObjectRefImportIfNeeded(imports, references)

	dataSources := g.templateDataSources(entityName)
	data := struct {
		APIVersion               string
		EntityName               string
		Imports                  []*sdkOpsImport
		BoolFields               []sdkOpsBoolField
		ConstFields              []sdkOpsConstField
		UnionFlattenFields       []sdkOpsUnionFlattenField
		FreeformKeyFields        []sdkOpsFreeformKeyField
		Methods                  []sdkOpsMethod
		TrackCreateInputs        bool
		NeedsClient              bool
		DataSources              []DataSourceForTemplate
		HasSecretSourceRefs      bool
		HasConfigMapSourceRefs   bool
		NeedsSecretFetchImport   bool
		HasReferences            bool
		References               []TemplateReferenceConfig
		NeedsCrossNamespaceCheck bool
		NeedsReferenceLookup     bool
		RefInjections            []TemplateRefInjection
		HasParentRefReplacement  bool
		ParentRefReplacesField   string
		ParentStatusEntityName   string
		ObjectRefTypePrefix      string
	}{
		APIVersion:               g.config.APIVersion,
		EntityName:               entityName,
		Imports:                  imports,
		BoolFields:               boolFields,
		ConstFields:              constFields,
		UnionFlattenFields:       unionFlattenFields,
		FreeformKeyFields:        freeformKeyFields,
		Methods:                  standardMethods,
		TrackCreateInputs:        opsConfig.TrackCreateInputs,
		NeedsClient:              opsConfig.RequireClient || g.entityHasReferences(entityName),
		DataSources:              dataSources,
		HasSecretSourceRefs:      templateReferencesHaveSource(dataSources, false),
		HasConfigMapSourceRefs:   templateReferencesHaveSource(dataSources, true),
		NeedsSecretFetchImport:   dataSourcesNeedCoreV1Import(dataSources),
		HasReferences:            g.entityHasReferences(entityName),
		References:               references,
		NeedsCrossNamespaceCheck: referencesNeedCrossNamespaceCheck(references),
		NeedsReferenceLookup:     referencesNeedLookup(references),
		RefInjections:            injections,
		HasParentRefReplacement:  hasParentRefReplacement,
		ParentRefReplacesField:   parentRefReplacesField,
		ParentStatusEntityName:   parentStatusEntityName,
		ObjectRefTypePrefix:      objectRefTypePrefix,
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (g *Generator) buildSDKOpsNestedUnionFields(
	schema *parser.Schema,
	method sdkOpsMethod,
) []sdkOpsNestedUnionField {
	fields := make([]sdkOpsNestedUnionField, 0)
	for _, prop := range schema.Properties {
		if skipProperty(prop) || len(prop.OneOf) == 0 {
			continue
		}

		rawVariantNames := make([]string, 0, len(prop.OneOf))
		for _, variant := range prop.OneOf {
			variantName := variant.Name
			if variant.RefName != "" {
				variantName = variant.RefName
			}
			rawVariantNames = append(rawVariantNames, variantName)
		}
		variantNames := extractVariantNames(rawVariantNames)

		variants := make([]sdkOpsNestedUnionVariant, 0, len(prop.OneOf))
		for i, variant := range prop.OneOf {
			variantRefName := variant.Name
			if variant.RefName != "" {
				variantRefName = variant.RefName
			}
			variants = append(variants, sdkOpsNestedUnionVariant{
				FieldName:       fixInitialisms(variantNames[i]),
				JSONName:        strings.ToLower(variantNames[i]),
				TypeValue:       variantNames[i],
				MemberTypeName:  fixInitialisms(variantRefName),
				ConstructorName: "Create" + method.TypeName + goFieldName(prop.Name) + fixInitialisms(variantRefName),
			})
		}

		fields = append(fields, sdkOpsNestedUnionField{
			FieldName:       goFieldName(prop.Name),
			JSONName:        prop.Name,
			TargetFieldName: goFieldName(prop.Name),
			Variants:        variants,
		})
	}

	return fields
}

func (g *Generator) generateRootUnionSDKOps(
	entityName string,
	schema *parser.Schema,
	opsConfig *config.EntityOpsConfig,
	imports []*sdkOpsImport,
	methods []sdkOpsMethod,
	boolFields []sdkOpsBoolField,
	constFields []sdkOpsConstField,
	unionUnwrapFields []sdkOpsUnionUnwrapField,
	unionFlattenFields []sdkOpsUnionFlattenField,
	freeformKeyFields []sdkOpsFreeformKeyField,
) (string, error) {
	rootUnionTypeName := goFieldName(entityName + "Config")

	// Detect if any method uses an operations-wrapped request (import from /operations).
	// In that case, variant member types and constructors are in the components package.
	isOperationsWrapped := false
	for _, method := range methods {
		if strings.Contains(method.ImportAlias, "sdkkonnectoper") {
			isOperationsWrapped = true
			break
		}
	}

	// Build disc-value → refName inversion from the schema's discriminator mapping,
	// so we can compute the correct constructor names for operations-wrapped requests.
	discValueForRef := make(map[string]string, len(schema.DiscriminatorMapping))
	for discValue, refName := range schema.DiscriminatorMapping {
		discValueForRef[refName] = discValue
	}

	componentsImportAlias := ""
	if isOperationsWrapped {
		componentsPath := "github.com/Kong/sdk-konnect-go/models/components"
		componentsImportAlias = sdkImportAlias(componentsPath)
		// Add the components import if not already present.
		found := false
		for _, imp := range imports {
			if imp.Path == componentsPath {
				found = true
				break
			}
		}
		if !found {
			imports = append(imports, &sdkOpsImport{Alias: componentsImportAlias, Path: componentsPath})
			sort.Slice(imports, func(i, j int) bool { return imports[i].Path < imports[j].Path })
		}
	}

	rootUnionMethods := make([]sdkOpsRootUnionMethod, 0, len(methods))
	hasUpdateMethod := false
	updateIsOperationsWrapped := false
	for _, method := range methods {
		isCreate := method.OpName == "create"
		if !isCreate {
			hasUpdateMethod = true
		}
		m := sdkOpsRootUnionMethod{
			sdkOpsMethod:          method,
			IsCreate:              isCreate,
			FromPayloadMethodName: strings.ToLower(method.MethodName[:1]) + method.MethodName[1:] + "FromPayload",
		}
		// Operations-wrapping is per-method: create and update can target
		// different SDK type shapes (e.g. EventGatewaySchemaRegistry's create
		// is a bare components union while its update is operations-wrapped).
		methodIsOperationsWrapped := strings.Contains(method.ImportAlias, "sdkkonnectoper")
		m.IsOperationsWrapped = methodIsOperationsWrapped
		m.ComponentsImportAlias = componentsImportAlias
		if methodIsOperationsWrapped {
			bodyInfo, err := ParseSDKRequestBodyInfo(method.ImportPath, method.TypeName)
			if err != nil {
				return "", fmt.Errorf("failed to inspect SDK request body for %s %s: %w", entityName, method.TypeName, err)
			}
			m.BodyTypeName = bodyInfo.TypeName
			m.BodyFieldName = bodyInfo.FieldName
			m.BodyFieldPointer = bodyInfo.Pointer
			if !isCreate {
				updateIsOperationsWrapped = true
			}
		}
		rootUnionMethods = append(rootUnionMethods, m)
	}

	wrappedCreateBodyTypeName := ""
	createMethodTypeName := ""
	updateMethodTypeName := ""
	updateMethodImportPath := ""
	for _, method := range rootUnionMethods {
		if method.IsCreate && method.IsOperationsWrapped {
			wrappedCreateBodyTypeName = method.BodyTypeName
			continue
		}
		if method.IsCreate && createMethodTypeName == "" {
			createMethodTypeName = method.TypeName
			continue
		}
		if !method.IsCreate && updateMethodTypeName == "" {
			updateMethodTypeName = method.TypeName
			updateMethodImportPath = method.ImportPath
		}
	}

	// Determine whether the SDK update request type is itself a discriminated
	// union (like the create request) rather than a struct wrapping a nested
	// payload field. Introspecting the SDK type is authoritative; guessing from
	// the OAS shape misclassifies variants whose only required $ref property is a
	// scalar (e.g. a named string), which the SDK collapses to a plain type.
	updateSDKTypeIsUnion := false
	updateSDKUnionMemberTypes := map[string]struct{}{}
	if hasUpdateMethod && !updateIsOperationsWrapped && updateMethodTypeName != "" {
		memberTypes, err := ParseSDKUnionMemberTypeNames(updateMethodImportPath, updateMethodTypeName)
		if err != nil {
			return "", fmt.Errorf("failed to inspect SDK update type %s for %s: %w", updateMethodTypeName, entityName, err)
		}
		updateSDKTypeIsUnion = len(memberTypes) > 0
		for _, memberType := range memberTypes {
			updateSDKUnionMemberTypes[memberType] = struct{}{}
		}
	}

	var rawVariantNames []string
	for _, variant := range schema.OneOf {
		variantName := variant.Name
		if variant.RefName != "" {
			variantName = variant.RefName
		}
		rawVariantNames = append(rawVariantNames, variantName)
	}
	variantNames := extractVariantNames(rawVariantNames)

	variants := make([]sdkOpsRootUnionVariant, 0, len(schema.OneOf))
	for i, variant := range schema.OneOf {
		variantRefName := variant.Name
		if variant.RefName != "" {
			variantRefName = variant.RefName
		}
		discValue := discValueForRef[variantRefName]
		if discValue == "" {
			discValue = strings.ToLower(variantNames[i])
		}
		updatePayloadJSONName := ""
		updateTargetFieldName := ""
		updateVariantTypeName := ""
		updateConstructorName := ""
		updateDirectUnion := false
		fieldName := fixInitialisms(variantNames[i])
		// The SDK's own constructor suffix is derived from the discriminator
		// value (e.g. "openid-connect" -> "OpenidConnect"), not from the
		// variant's schema type name. The two usually agree, but diverge when
		// the type name carries an initialism the discriminator doesn't
		// (e.g. type AIGatewayIdentityProviderOpenIDConnect vs. discriminator
		// "openid-connect"). Use the discriminator-derived spelling so
		// generated constructor calls match the SDK exactly.
		ctorSuffix := pascalFromKebab(discValue)
		if hasUpdateMethod && !updateIsOperationsWrapped && updateSDKTypeIsUnion {
			// The SDK update request is a discriminated union (same shape as
			// create); rebuild the selected variant directly via its update
			// constructor instead of targeting a nested payload field.
			updateVariantTypeName = rootUnionUpdateVariantTypeName(
				fixInitialisms(variantRefName), updateSDKUnionMemberTypes,
			)
			updateConstructorName = "Create" + updateMethodTypeName + ctorSuffix
			updateDirectUnion = true
		} else if hasUpdateMethod && !updateIsOperationsWrapped {
			updatePayloadProp, err := findRootUnionUpdatePayloadProperty(variant.Properties)
			if err != nil {
				// Heuristic: when a root-union update variant exposes multiple required
				// $ref payload members, the SDK update request is typically the union
				// itself rather than a wrapper around a nested payload field. In that
				// shape there is no single payload property to target, so we rebuild the
				// selected variant directly via the update constructor.
				if updateMethodTypeName == "" {
					return "", fmt.Errorf("failed to infer update payload property for %s variant %q: %w", entityName, variantRefName, err)
				}
				updateVariantTypeName = fixInitialisms(variantRefName)
				updateConstructorName = "Create" + updateMethodTypeName + ctorSuffix
				updateDirectUnion = true
			} else {
				if updatePayloadProp == nil {
					return "", fmt.Errorf("failed to infer update payload property for %s variant %q: no ref payload property found", entityName, variantRefName)
				}
				updatePayloadJSONName = updatePayloadProp.Name
				updateTargetFieldName = goFieldName(updatePayloadProp.Name)
				updateVariantTypeName = fixInitialisms(strings.Replace(updatePayloadProp.RefName, "Create", "Update", 1))
				updateConstructorName = "Create" + goFieldName(updatePayloadProp.Name) + updateVariantTypeName
			}
		}

		// For operations-wrapped: compute wrapped constructor names using disc value.
		wrappedCreateConstructorName := ""
		if wrappedCreateBodyTypeName != "" {
			discPascal := fixInitialisms(pascalFromKebab(discValue))
			wrappedCreateConstructorName = "Create" + wrappedCreateBodyTypeName + discPascal
		}
		createConstructorName := "Create" + fixInitialisms(variantRefName)
		if createMethodTypeName != "" {
			createConstructorName = "Create" + createMethodTypeName + ctorSuffix
		}
		variants = append(variants, sdkOpsRootUnionVariant{
			FieldName:                    fieldName,
			JSONName:                     discValue,
			TypeConstName:                fmt.Sprintf("%sType%s", rootUnionTypeName, fieldName),
			CreateVariantTypeName:        fixInitialisms(variantRefName),
			CreateConstructorName:        createConstructorName,
			UpdatePayloadJSONName:        updatePayloadJSONName,
			UpdateTargetFieldName:        updateTargetFieldName,
			UpdateVariantTypeName:        updateVariantTypeName,
			UpdateConstructorName:        updateConstructorName,
			UpdateDirectUnion:            updateDirectUnion,
			WrappedCreateConstructorName: wrappedCreateConstructorName,
		})
	}

	references := g.templateReferences(entityName)
	if err := validateReverseWatchReferences(entityName, references); err != nil {
		return "", err
	}
	injections, err := refInjections(references)
	if err != nil {
		return "", fmt.Errorf("entity %s: %w", entityName, err)
	}
	imports, objectRefTypePrefix := g.addObjectRefImportIfNeeded(imports, references)

	tmpl := template.Must(template.New("sdkops-root-union").Parse(sdkOpsRootUnionTemplate))
	var buf strings.Builder
	dataSources := g.templateDataSources(entityName)
	data := struct {
		APIVersion               string
		EntityName               string
		UnionTypeName            string
		Imports                  []*sdkOpsImport
		BoolFields               []sdkOpsBoolField
		ConstFields              []sdkOpsConstField
		UnionUnwrapFields        []sdkOpsUnionUnwrapField
		UnionFlattenFields       []sdkOpsUnionFlattenField
		FreeformKeyFields        []sdkOpsFreeformKeyField
		Methods                  []sdkOpsRootUnionMethod
		Variants                 []sdkOpsRootUnionVariant
		NeedsClient              bool
		DataSources              []DataSourceForTemplate
		HasSecretSourceRefs      bool
		HasConfigMapSourceRefs   bool
		NeedsSecretFetchImport   bool
		References               []TemplateReferenceConfig
		NeedsCrossNamespaceCheck bool
		NeedsReferenceLookup     bool
		RefInjections            []TemplateRefInjection
		ObjectRefTypePrefix      string
		// UpdateUsesPayloadTarget is true when at least one variant rebuilds the
		// update request from a nested payload field of the selected config
		// rather than from the variant itself. Only those variants read the
		// shared `selected` / `target` pair; when every variant is direct,
		// emitting the pair adds two unmarshals of the same payload that no
		// branch ever reads.
		UpdateUsesPayloadTarget bool
	}{
		APIVersion:               g.config.APIVersion,
		EntityName:               entityName,
		UnionTypeName:            rootUnionTypeName,
		Imports:                  imports,
		BoolFields:               boolFields,
		ConstFields:              constFields,
		UnionUnwrapFields:        unionUnwrapFields,
		UnionFlattenFields:       unionFlattenFields,
		FreeformKeyFields:        freeformKeyFields,
		Methods:                  rootUnionMethods,
		Variants:                 variants,
		UpdateUsesPayloadTarget:  slices.ContainsFunc(variants, func(v sdkOpsRootUnionVariant) bool { return !v.UpdateDirectUnion }),
		NeedsClient:              opsConfig.RequireClient || g.entityHasReferences(entityName),
		DataSources:              dataSources,
		HasSecretSourceRefs:      templateReferencesHaveSource(dataSources, false),
		HasConfigMapSourceRefs:   templateReferencesHaveSource(dataSources, true),
		NeedsSecretFetchImport:   dataSourcesNeedCoreV1Import(dataSources),
		References:               references,
		NeedsCrossNamespaceCheck: referencesNeedCrossNamespaceCheck(references),
		NeedsReferenceLookup:     referencesNeedLookup(references),
		RefInjections:            injections,
		ObjectRefTypePrefix:      objectRefTypePrefix,
	}
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// addObjectRefImportIfNeeded appends the configured common ObjectRef import to
// the sdkops import list when any reference is an ObjectRefField (whose
// resolver switches on commonv1alpha1.ObjectRefType* constants), and returns
// the qualifier prefix (e.g. "commonv1alpha1.") for those constants. When the
// ObjectRef type is not imported (generated into the same package), the prefix
// is empty and no import is added.
func (g *Generator) addObjectRefImportIfNeeded(imports []*sdkOpsImport, references []TemplateReferenceConfig) ([]*sdkOpsImport, string) {
	hasObjectRefField := false
	for _, ref := range references {
		if ref.ObjectRefField || ref.SameParentRefField != "" {
			hasObjectRefField = true
			break
		}
	}
	if !hasObjectRefField || !g.objectRefImported() {
		return imports, ""
	}
	imp := g.config.CommonTypes.ObjectRef.Import
	found := false
	for _, existing := range imports {
		if existing.Path == imp.Path {
			found = true
			break
		}
	}
	if !found {
		imports = append(imports, &sdkOpsImport{Alias: imp.Alias, Path: imp.Path})
		sort.Slice(imports, func(i, j int) bool { return imports[i].Path < imports[j].Path })
	}
	return imports, g.importedTypePrefix()
}

// generateSDKOpsTest generates a test file for the SDK ops conversion methods.
func (g *Generator) generateSDKOpsTest(entityName string, schema *parser.Schema, opsConfig *config.EntityOpsConfig) (string, error) {
	if g.entityHasReferences(entityName) {
		return "", nil
	}

	_, methods, err := g.buildSDKOpsMethods(opsConfig)
	if err != nil {
		return "", err
	}

	testMethods := make([]sdkOpsTestMethod, 0, len(methods))
	for _, method := range methods {
		testFields := g.buildSDKOpsTestFields(entityName, schema.Properties, method)
		expectError := len(testFields) == 0
		expectedErrorContains := ""
		if expectError {
			if !hasRootOneOf(schema) {
				return "", fmt.Errorf("cannot generate SDK ops test for %s: no testable fields and no stable expected error", entityName)
			}
			expectedErrorContains = fmt.Sprintf("%s config is required", entityName)
		}
		testMethods = append(testMethods, sdkOpsTestMethod{
			sdkOpsMethod:          method,
			ExpectError:           expectError,
			ExpectedErrorContains: expectedErrorContains,
			TestFields:            testFields,
		})
	}

	needsJSON := false
	for _, m := range testMethods {
		if !m.ExpectError {
			needsJSON = true
			break
		}
	}

	tmpl := template.Must(template.New("sdkopstest").Parse(sdkOpsTestTemplate))
	var buf strings.Builder
	data := struct {
		APIVersion string
		EntityName string
		Methods    []sdkOpsTestMethod
		NeedsJSON  bool
	}{
		APIVersion: g.config.APIVersion,
		EntityName: entityName,
		Methods:    testMethods,
		NeedsJSON:  needsJSON,
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (g *Generator) buildSDKOpsTestFields(entityName string, props []*parser.Property, method sdkOpsMethod) []sdkOpsTestField {
	testFields := make([]sdkOpsTestField, 0, len(props))
	for _, prop := range props {
		if skipProperty(prop) || prop.IsReference || shouldSkipSDKOpsTestField(prop, method) {
			continue
		}
		// Configured inter-CR reference fields are typed ref slices; their
		// resolution is exercised by generated reference-specific tests, not
		// the generic SDK ops payload tests.
		if g.referenceForField(entityName, jsonName(prop.Name)) != nil {
			continue
		}
		if leafType, ok := g.entityAPISpecFieldSensitiveType(entityName, jsonName(prop.Name)); ok {
			// Sensitive field: emit an inline value; after flattenSensitiveData
			// the JSON payload contains just the plain (unwrapped) value.
			typeName := "SensitiveDataSource"
			innerValue, expectedValue := `"test-value"`, fmt.Sprintf("%q", "test-value")
			if leafType.DedicatedTypeName != "" {
				typeName = leafType.DedicatedTypeName
				innerValue, expectedValue = testValuesForProperty(prop, leafType.ValueGoType)
				if innerValue == "" || expectedValue == "" {
					// No simple literal representation for this value type (e.g. a
					// free-form JSON object) — skip, matching how a non-sensitive
					// field of the same complex type is already skipped below.
					continue
				}
			}
			testFields = append(testFields, sdkOpsTestField{
				FieldName: goFieldName(prop.Name),
				// JSONName is the SDK payload key used in the generated
				// payload["..."] check; prop.Name is already the OAS snake_case name.
				JSONName:      prop.Name,
				TestValue:     fmt.Sprintf("%s{Type: SensitiveDataSourceTypeInline, Value: new(%s)}", typeName, innerValue),
				ExpectedValue: expectedValue,
			})
			continue
		}
		goType := allowZeroGoType(g.testFieldGoType(prop), g.getAPISpecCursor(entityName).Sub(jsonTagForProperty(prop)))
		testValue, expectedValue := testValuesForProperty(prop, goType)
		if testValue == "" || expectedValue == "" {
			continue
		}
		testFields = append(testFields, sdkOpsTestField{
			FieldName:     goFieldName(prop.Name),
			JSONName:      prop.Name,
			TestValue:     testValue,
			ExpectedValue: expectedValue,
		})
	}
	return testFields
}

func shouldSkipSDKOpsTestField(prop *parser.Property, method sdkOpsMethod) bool {
	return strings.HasPrefix(method.MethodName, "ToUpdate") && prop.Name == "type"
}

func buildSDKOpsMethodNames(opsConfig *config.EntityOpsConfig) (map[string]string, error) {
	methodNames := make(map[string]string)
	if opsConfig == nil {
		return methodNames, nil
	}

	opPaths := make(map[string]string)
	pathCounts := make(map[string]int)
	opNames := make([]string, 0, len(opsConfig.Ops))
	for opName := range opsConfig.Ops {
		if opName == "delete" {
			continue
		}
		opNames = append(opNames, opName)
	}
	sort.Strings(opNames)

	for _, opName := range opNames {
		opCfg := opsConfig.Ops[opName]
		if opCfg == nil {
			continue
		}
		if _, _, err := ParseSDKTypePath(opCfg.Path); err != nil {
			return nil, fmt.Errorf("operation %q: %w", opName, err)
		}
		opPaths[opName] = opCfg.Path
		pathCounts[opCfg.Path]++
	}

	for _, opName := range opNames {
		path, ok := opPaths[opName]
		if !ok {
			continue
		}
		_, typeName, err := ParseSDKTypePath(path)
		if err != nil {
			return nil, fmt.Errorf("operation %q: %w", opName, err)
		}
		methodName := "To" + typeName
		if pathCounts[path] > 1 {
			methodName = "To" + pascalFromKebab(opName) + typeName
		}
		methodNames[opName] = methodName
	}

	return methodNames, nil
}

func sdkOpsMethodNameForOp(opsConfig *config.EntityOpsConfig, opName string) (string, error) {
	methodNames, err := buildSDKOpsMethodNames(opsConfig)
	if err != nil {
		return "", err
	}
	methodName, ok := methodNames[opName]
	if !ok {
		return "", fmt.Errorf("operation %q has no SDK conversion method", opName)
	}
	return methodName, nil
}

// buildSDKOpsMethods parses the ops config and returns sorted imports and methods.
func (g *Generator) buildSDKOpsMethods(opsConfig *config.EntityOpsConfig) ([]*sdkOpsImport, []sdkOpsMethod, error) {
	imports := make(map[string]*sdkOpsImport)
	var methods []sdkOpsMethod
	methodNames, err := buildSDKOpsMethodNames(opsConfig)
	if err != nil {
		return nil, nil, err
	}

	opNames := make([]string, 0, len(opsConfig.Ops))
	for opName := range opsConfig.Ops {
		opNames = append(opNames, opName)
	}
	sort.Strings(opNames)

	for _, opName := range opNames {
		// Delete ops have no request body type — skip SDK method generation.
		if opName == "delete" {
			continue
		}
		opCfg := opsConfig.Ops[opName]
		if opCfg == nil {
			continue
		}
		importPath, typeName, err := ParseSDKTypePath(opCfg.Path)
		if err != nil {
			return nil, nil, fmt.Errorf("operation %q: %w", opName, err)
		}

		alias := sdkImportAlias(importPath)
		imports[importPath] = &sdkOpsImport{
			Alias: alias,
			Path:  importPath,
		}

		methods = append(methods, sdkOpsMethod{
			MethodName:  methodNames[opName],
			TypeName:    typeName,
			ImportAlias: alias,
			ImportPath:  importPath,
			OpName:      opName,
		})
	}

	importPaths := make([]string, 0, len(imports))
	for p := range imports {
		importPaths = append(importPaths, p)
	}
	sort.Strings(importPaths)
	sortedImports := make([]*sdkOpsImport, 0, len(importPaths))
	for _, p := range importPaths {
		sortedImports = append(sortedImports, imports[p])
	}

	return sortedImports, methods, nil
}

func (g *Generator) collectSDKOpsBoolFields(schema *parser.Schema) []sdkOpsBoolField {
	if schema == nil {
		return nil
	}

	var fields []sdkOpsBoolField
	for _, prop := range schema.Properties {
		g.collectSDKOpsBoolFieldsFromProperty(prop, []string{prop.Name}, &fields)
	}
	if len(schema.OneOf) > 0 {
		rawVariantNames := make([]string, 0, len(schema.OneOf))
		for _, variant := range schema.OneOf {
			variantName := variant.Name
			if variant.RefName != "" {
				variantName = variant.RefName
			}
			rawVariantNames = append(rawVariantNames, variantName)
		}
		variantNames := extractVariantNames(rawVariantNames)
		discValueForRef := make(map[string]string, len(schema.DiscriminatorMapping))
		for discValue, refName := range schema.DiscriminatorMapping {
			discValueForRef[refName] = discValue
		}
		for i, variant := range schema.OneOf {
			variantRefName := variant.Name
			if variant.RefName != "" {
				variantRefName = variant.RefName
			}
			variantJSONName := discValueForRef[variantRefName]
			if variantJSONName == "" {
				variantJSONName = strings.ToLower(variantNames[i])
			}
			for _, nestedProp := range variant.Properties {
				g.collectSDKOpsBoolFieldsFromProperty(nestedProp, []string{variantJSONName, nestedProp.Name}, &fields)
			}
		}
	}

	sort.Slice(fields, func(i, j int) bool {
		return fields[i].Label < fields[j].Label
	})

	return fields
}

func (g *Generator) collectSDKOpsBoolFieldsFromProperty(prop *parser.Property, path []string, fields *[]sdkOpsBoolField) {
	if prop == nil || skipProperty(prop) || prop.IsReference {
		return
	}

	if prop.Type == "boolean" {
		*fields = append(*fields, sdkOpsBoolField{
			Label: sdkOpsBoolFieldLabel(path),
			Path:  append([]string(nil), path...),
		})
	}

	if prop.Items != nil {
		g.collectSDKOpsBoolFieldsFromProperty(prop.Items, append(path, "[]"), fields)
	}
	for _, nestedProp := range prop.Properties {
		g.collectSDKOpsBoolFieldsFromProperty(nestedProp, append(path, nestedProp.Name), fields)
	}
	if prop.AdditionalProperties != nil {
		g.collectSDKOpsBoolFieldsFromProperty(prop.AdditionalProperties, append(path, "{}"), fields)
	}
	// A discriminated union nested inside an object (e.g. HashiCorpVault's
	// config.auth_method union) keeps the CRD's {"<disc>": "X", "X": {...}}
	// shape on the wire at the point where bool normalization runs. Each
	// variant's own fields are addressed under its discriminator mapping key,
	// verbatim and snake_case, mirroring how a dataSource path selects a
	// nested union variant (see walkSensitiveLeafPath).
	if len(prop.OneOf) > 0 && len(prop.DiscriminatorMapping) > 0 {
		discValueForRef := make(map[string]string, len(prop.DiscriminatorMapping))
		for discValue, refName := range prop.DiscriminatorMapping {
			discValueForRef[refName] = discValue
		}
		for _, variant := range prop.OneOf {
			memberKey := discValueForRef[variant.RefName]
			if memberKey == "" {
				continue
			}
			for _, nestedProp := range variant.Properties {
				g.collectSDKOpsBoolFieldsFromProperty(nestedProp, append(path, memberKey, nestedProp.Name), fields)
			}
		}
	}
}

func sdkOpsBoolFieldLabel(path []string) string {
	return strings.Join(path, ".")
}

// sdkOpsUnionUnwrapField records the path to a property-level oneOf that has
// no OAS discriminator, so its Konnect SDK type expects the non-discriminated
// wire shape {"<member>": <value>} rather than the CRD's synthesized
// {"type": "<member>", "<member>": <value>}. See unwrapSDKOpsUnionFieldsHelper.
type sdkOpsUnionUnwrapField struct {
	Path []string
}

// collectSDKOpsUnionUnwrapFields finds property-level oneOf fields that lack
// an OAS discriminator, mirroring collectSDKOpsBoolFields' walk (including the
// root-oneOf variant traversal) so it reaches unions nested inside a root
// union's own variants (e.g. AIGatewayModel's api.config.route.model).
func (g *Generator) collectSDKOpsUnionUnwrapFields(schema *parser.Schema) []sdkOpsUnionUnwrapField {
	if schema == nil {
		return nil
	}

	var fields []sdkOpsUnionUnwrapField
	for _, prop := range schema.Properties {
		g.collectSDKOpsUnionUnwrapFieldsFromProperty(prop, []string{prop.Name}, &fields)
	}
	if len(schema.OneOf) > 0 {
		rawVariantNames := make([]string, 0, len(schema.OneOf))
		for _, variant := range schema.OneOf {
			variantName := variant.Name
			if variant.RefName != "" {
				variantName = variant.RefName
			}
			rawVariantNames = append(rawVariantNames, variantName)
		}
		variantNames := extractVariantNames(rawVariantNames)
		discValueForRef := make(map[string]string, len(schema.DiscriminatorMapping))
		for discValue, refName := range schema.DiscriminatorMapping {
			discValueForRef[refName] = discValue
		}
		for i, variant := range schema.OneOf {
			variantRefName := variant.Name
			if variant.RefName != "" {
				variantRefName = variant.RefName
			}
			variantJSONName := discValueForRef[variantRefName]
			if variantJSONName == "" {
				variantJSONName = strings.ToLower(variantNames[i])
			}
			for _, nestedProp := range variant.Properties {
				g.collectSDKOpsUnionUnwrapFieldsFromProperty(nestedProp, []string{variantJSONName, nestedProp.Name}, &fields)
			}
		}
	}

	sort.Slice(fields, func(i, j int) bool {
		return strings.Join(fields[i].Path, ".") < strings.Join(fields[j].Path, ".")
	})

	return fields
}

func (g *Generator) collectSDKOpsUnionUnwrapFieldsFromProperty(prop *parser.Property, path []string, fields *[]sdkOpsUnionUnwrapField) {
	if prop == nil || skipProperty(prop) || prop.IsReference {
		return
	}

	if len(prop.OneOf) > 0 {
		if prop.Discriminator == "" && g.allUnionVariantsFlattened(prop) {
			*fields = append(*fields, sdkOpsUnionUnwrapField{Path: append([]string(nil), path...)})
			// The whole sub-map unwraps atomically as one unit; no need to recurse
			// into the variants themselves for this purpose.
			return
		}
		// Descend into the union arms to find nested unions (e.g. the MCP
		// server's access union contains the flattened acls union).
		rawNames := make([]string, 0, len(prop.OneOf))
		for _, v := range prop.OneOf {
			name := v.Name
			if v.RefName != "" {
				name = v.RefName
			}
			rawNames = append(rawNames, name)
		}
		discValues := uniqueUnionDiscriminatorValues(rawNames)
		discValueForRef := make(map[string]string, len(prop.DiscriminatorMapping))
		for discValue, refName := range prop.DiscriminatorMapping {
			discValueForRef[refName] = discValue
		}
		for i, v := range prop.OneOf {
			variantJSON := discValueForRef[v.RefName]
			if variantJSON == "" {
				variantJSON = sdkJSONKey(jsonName(discValues[i]))
			}
			for _, nestedProp := range v.Properties {
				g.collectSDKOpsUnionUnwrapFieldsFromProperty(nestedProp, append(path, variantJSON, nestedProp.Name), fields)
			}
		}
		return
	}

	if prop.Items != nil {
		g.collectSDKOpsUnionUnwrapFieldsFromProperty(prop.Items, append(path, "[]"), fields)
	}
	for _, nestedProp := range prop.Properties {
		g.collectSDKOpsUnionUnwrapFieldsFromProperty(nestedProp, append(path, nestedProp.Name), fields)
	}
	if prop.AdditionalProperties != nil {
		g.collectSDKOpsUnionUnwrapFieldsFromProperty(prop.AdditionalProperties, append(path, "{}"), fields)
	}
}

// allUnionVariantsFlattened reports whether every arm of a non-discriminated
// union is handled by unwrapSDKOpsUnionFields: an anonymous single-property arm
// (always listed, flattened or not) or a $ref arm flattened by
// buildUnionVariants.
func (g *Generator) allUnionVariantsFlattened(prop *parser.Property) bool {
	if len(prop.OneOf) == 0 {
		return false
	}
	allAnonymous, allRefs := true, true
	for _, v := range prop.OneOf {
		if v.RefName == "" {
			allRefs = false
		} else {
			allAnonymous = false
		}
	}
	switch {
	case allAnonymous:
		for _, v := range prop.OneOf {
			if len(v.Properties) != 1 {
				return false
			}
		}
		return true
	case allRefs:
		return g.allRefUnionVariantsFlattenable(prop)
	default:
		return false
	}
}

// sdkOpsUnionFlattenField records the path to a discriminated union whose CRD
// value has the nested wrapper shape emitted by emitDiscriminatedUnionCode,
// {"<Discriminator>": "X", "X": <member>}, which flattenSDKUnions rewrites
// into the Konnect SDK's flat shape. Only these paths are rewritten: a plain
// object whose string value happens to name a sibling field is user data.
//
// Path segments are OAS property names ("[]" descends into every array
// element, "{}" matches any map key, including a union's member key).
// Discriminator is the discriminator's CRD JSON name, e.g. "type".
type sdkOpsUnionFlattenField struct {
	Path          []string
	Discriminator string
}

// collectSDKOpsUnionFlattenFields finds every property-level oneOf, which the
// generator emits as a discriminated union wrapper (see generateUnionType),
// mirroring collectSDKOpsUnionUnwrapFields' walk (including the root-oneOf
// variant traversal). A root union itself is not listed: the root-union
// SDK-ops pipeline selects its variant explicitly (selectedSDKOpsPayload).
func (g *Generator) collectSDKOpsUnionFlattenFields(schema *parser.Schema) []sdkOpsUnionFlattenField {
	if schema == nil {
		return nil
	}

	var fields []sdkOpsUnionFlattenField
	for _, prop := range schema.Properties {
		g.collectSDKOpsUnionFlattenFieldsFromProperty(prop, []string{prop.Name}, &fields)
	}
	if len(schema.OneOf) > 0 {
		rawVariantNames := make([]string, 0, len(schema.OneOf))
		for _, variant := range schema.OneOf {
			variantName := variant.Name
			if variant.RefName != "" {
				variantName = variant.RefName
			}
			rawVariantNames = append(rawVariantNames, variantName)
		}
		variantNames := extractVariantNames(rawVariantNames)
		discValueForRef := make(map[string]string, len(schema.DiscriminatorMapping))
		for discValue, refName := range schema.DiscriminatorMapping {
			discValueForRef[refName] = discValue
		}
		for i, variant := range schema.OneOf {
			variantRefName := variant.Name
			if variant.RefName != "" {
				variantRefName = variant.RefName
			}
			variantJSONName := discValueForRef[variantRefName]
			if variantJSONName == "" {
				variantJSONName = strings.ToLower(variantNames[i])
			}
			for _, nestedProp := range variant.Properties {
				g.collectSDKOpsUnionFlattenFieldsFromProperty(nestedProp, []string{variantJSONName, nestedProp.Name}, &fields)
			}
		}
	}

	seen := make(map[string]struct{}, len(fields))
	unique := fields[:0]
	for _, f := range fields {
		key := strings.Join(f.Path, ".") + "=" + f.Discriminator
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, f)
	}
	fields = unique
	sort.Slice(fields, func(i, j int) bool {
		pi, pj := strings.Join(fields[i].Path, "."), strings.Join(fields[j].Path, ".")
		if pi != pj {
			return pi < pj
		}
		return fields[i].Discriminator < fields[j].Discriminator
	})

	return fields
}

func (g *Generator) collectSDKOpsUnionFlattenFieldsFromProperty(prop *parser.Property, path []string, fields *[]sdkOpsUnionFlattenField) {
	if prop == nil || skipProperty(prop) || prop.IsReference || g.isFreeformKeyProperty(prop) {
		return
	}

	if len(prop.OneOf) > 0 {
		*fields = append(*fields, sdkOpsUnionFlattenField{
			Path:          slices.Clone(path),
			Discriminator: unionDiscriminatorJSONName(prop),
		})
		// The member key is the discriminator value, so "{}" reaches the
		// selected member whatever its name.
		member := append(slices.Clone(path), "{}")
		for _, variant := range prop.OneOf {
			// The member value is the variant object...
			g.collectSDKOpsUnionFlattenFieldsFromNode(variant, member, fields)
			// ...unless the arm is flattened onto the wrapper (see
			// unionVariant.flattened), where it is the value of the arm's only
			// property. Listing both is harmless: a path that doesn't reach a
			// union of the right shape is a no-op.
			if inner := singleUnionVariantProperty(variant); inner != nil {
				g.collectSDKOpsUnionFlattenFieldsFromProperty(inner, member, fields)
			}
		}
		return
	}

	g.collectSDKOpsUnionFlattenFieldsFromNode(prop, path, fields)
}

// collectSDKOpsUnionFlattenFieldsFromNode walks the children of the value at
// path: array items, object properties, map values and anyOf members.
func (g *Generator) collectSDKOpsUnionFlattenFieldsFromNode(prop *parser.Property, path []string, fields *[]sdkOpsUnionFlattenField) {
	if prop == nil {
		return
	}
	if len(prop.OneOf) > 0 {
		// A union member that is itself a union.
		g.collectSDKOpsUnionFlattenFieldsFromProperty(prop, path, fields)
		return
	}
	if prop.Items != nil {
		g.collectSDKOpsUnionFlattenFieldsFromProperty(prop.Items, append(slices.Clone(path), "[]"), fields)
	}
	for _, nestedProp := range prop.Properties {
		g.collectSDKOpsUnionFlattenFieldsFromProperty(nestedProp, append(slices.Clone(path), nestedProp.Name), fields)
	}
	if prop.AdditionalProperties != nil {
		g.collectSDKOpsUnionFlattenFieldsFromProperty(prop.AdditionalProperties, append(slices.Clone(path), "{}"), fields)
	}
	// An anyOf (see emitAnyOfUnionType) inlines a single-property member's
	// property and nests any other member under its own key.
	for _, variant := range prop.AnyOf {
		if inner := singleUnionVariantProperty(variant); inner != nil {
			g.collectSDKOpsUnionFlattenFieldsFromProperty(inner, append(slices.Clone(path), inner.Name), fields)
			continue
		}
		g.collectSDKOpsUnionFlattenFieldsFromNode(variant, append(slices.Clone(path), "{}"), fields)
	}
}

// singleUnionVariantProperty returns the only property of a union arm, or nil.
func singleUnionVariantProperty(variant *parser.Property) *parser.Property {
	if variant == nil || len(variant.Properties) != 1 {
		return nil
	}
	return variant.Properties[0]
}

// sdkOpsFreeformKeyField records the path to a free-form/data-keyed subtree
// (an apiextensionsv1.JSON field, or an additionalProperties map whose values
// aren't themselves renameable structs) whose keys are user data — e.g. an
// HTTP header name — and must survive renameKeysToSDK's camelCase→snake_case
// pass verbatim. See renameKeysToSDKExcept.
//
// The list also protects union look-alike fields (see
// collectSDKOpsUnionLookalikeFields): the payload walks leave the object that
// holds such a field alone.
type sdkOpsFreeformKeyField struct {
	Path []string
	// Sensitive marks a free-form leaf that is itself a dataSource
	// target: the generator wraps it in a SensitiveDataSource, so
	// flattenSensitiveDataExcept collapses that wrapper at the leaf while
	// leaving everything below it (user data) verbatim.
	Sensitive bool
}

// collectSDKOpsFreeformKeyFields finds free-form/map-data fields, mirroring
// collectSDKOpsUnionUnwrapFields' walk (including the root-oneOf variant
// traversal) so it reaches free-form fields nested inside a root union's own
// variants (e.g. AIGatewayModel's api.config.route.headers).
func (g *Generator) collectSDKOpsFreeformKeyFields(entityName string, schema *parser.Schema) []sdkOpsFreeformKeyField {
	if schema == nil {
		return nil
	}

	var fields []sdkOpsFreeformKeyField
	for _, prop := range schema.Properties {
		g.collectSDKOpsFreeformKeyFieldsFromProperty(prop, []string{prop.Name}, &fields)
	}
	if len(schema.OneOf) > 0 {
		rawVariantNames := make([]string, 0, len(schema.OneOf))
		for _, variant := range schema.OneOf {
			variantName := variant.Name
			if variant.RefName != "" {
				variantName = variant.RefName
			}
			rawVariantNames = append(rawVariantNames, variantName)
		}
		variantNames := extractVariantNames(rawVariantNames)
		discValueForRef := make(map[string]string, len(schema.DiscriminatorMapping))
		for discValue, refName := range schema.DiscriminatorMapping {
			discValueForRef[refName] = discValue
		}
		for i, variant := range schema.OneOf {
			variantRefName := variant.Name
			if variant.RefName != "" {
				variantRefName = variant.RefName
			}
			variantJSONName := discValueForRef[variantRefName]
			if variantJSONName == "" {
				variantJSONName = strings.ToLower(variantNames[i])
			}
			for _, nestedProp := range variant.Properties {
				g.collectSDKOpsFreeformKeyFieldsFromProperty(nestedProp, []string{variantJSONName, nestedProp.Name}, &fields)
			}
		}
	}

	sort.Slice(fields, func(i, j int) bool {
		return strings.Join(fields[i].Path, ".") < strings.Join(fields[j].Path, ".")
	})

	refs := g.config.DataSources[entityName]
	for i := range fields {
		fields[i].Sensitive = sensitiveFreeformLeaf(refs, fields[i].Path)
	}

	return fields
}

// sensitiveFreeformLeaf reports whether the free-form leaf at path is the
// target of one of the entity's configured DataSources, i.e. the
// generator wraps that leaf in a SensitiveDataSource. Path segments use the
// payload JSON convention ("[]" descends into every array element); spec
// paths use "."-separated JSON names where "*" matches any single segment
// (a union variant) and "headers[]" is expanded to "headers","[]". A
// dataSource leaf can never be an object with nested properties, so an
// exact-length match is complete: a sensitive leaf never contains a free-form
// subtree beneath it.
func sensitiveFreeformLeaf(refs []config.DataSourceConfig, path []string) bool {
	for _, ref := range refs {
		segs := strings.Split(strings.TrimPrefix(ref.Path, "spec.apiSpec."), ".")
		normalized := make([]string, 0, len(segs)+1)
		for _, s := range segs {
			if base, hasSlice := strings.CutSuffix(s, "[]"); hasSlice {
				normalized = append(normalized, base, "[]")
			} else {
				normalized = append(normalized, s)
			}
		}
		if len(normalized) != len(path) {
			continue
		}
		matched := true
		for i := range normalized {
			if normalized[i] != "*" && normalized[i] != path[i] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func (g *Generator) collectSDKOpsFreeformKeyFieldsFromProperty(prop *parser.Property, path []string, fields *[]sdkOpsFreeformKeyField) {
	if prop == nil || skipProperty(prop) {
		return
	}

	if g.isFreeformKeyProperty(prop) {
		*fields = append(*fields, sdkOpsFreeformKeyField{Path: append([]string(nil), path...)})
		// The whole subtree's keys are data; don't recurse into it.
		return
	}

	g.collectSDKOpsUnionLookalikeFields(prop, path, fields)

	if prop.Items != nil {
		g.collectSDKOpsFreeformKeyFieldsFromProperty(prop.Items, append(path, "[]"), fields)
	}
	for _, nestedProp := range prop.Properties {
		g.collectSDKOpsFreeformKeyFieldsFromProperty(nestedProp, append(path, nestedProp.Name), fields)
	}
	if prop.AdditionalProperties != nil {
		g.collectSDKOpsFreeformKeyFieldsFromProperty(prop.AdditionalProperties, append(path, "{}"), fields)
	}
	// A property-level oneOf's variants are flattened directly onto the
	// wrapper field on the wire (see allUnionVariantsFlattened), so a
	// free-form variant member (e.g. AIGatewayModelRouteConfigModel's Body/
	// Headers) is reached at the same path depth as prop itself, keyed by the
	// variant's own property name.
	//
	// This path only matches in the root-union SDK-ops pipeline,
	// where renameKeysToSDKExcept runs before flattenSDKUnions so the CRD's
	// nested {"type":..., "<member>": {...}} shape is still intact. The
	// standard (non-root-union) pipeline flattens before renaming, hoisting
	// the free-form keys up to prop's own level — a path collected here
	// wouldn't match there. No non-root-union entity has a free-form member
	// under a property-level oneOf today; fix the standard pipeline's
	// ordering too if one is ever added.
	for _, variant := range prop.OneOf {
		for _, nestedProp := range variant.Properties {
			g.collectSDKOpsFreeformKeyFieldsFromProperty(nestedProp, append(path, nestedProp.Name), fields)
		}
	}
}

// defaultSDKUnionDiscriminatorKeys are the keys the generated union flattening
// reads as discriminators when the API group doesn't list its own (see
// nestedSDKUnionMember).
var defaultSDKUnionDiscriminatorKeys = []string{"type", "op", "kind", "mode"}

// collectSDKOpsUnionLookalikeFields records the properties of a plain (non-union)
// object that the generated union flattening would mistake for a union member.
//
// flattenSDKUnionsWalk rewrites every object {"<disc>": "X", "X": <member>} as a
// discriminated-union wrapper, and when <member> isn't an object and the object
// has exactly two keys, it replaces the whole object with <member>. A plain
// object whose discriminator-like property (e.g. type) has an enum value equal to
// the name of one of its own sibling properties looks exactly like that, e.g.
// {"type": "claim", "claim": ["a", "b"]}, and would be collapsed to ["a", "b"].
//
// The sibling's path is recorded like a free-form leaf: the walks never rewrite
// the map holding such a leaf, and never descend into the leaf.
//
// TODO: Fix the guessing of unions on value of a field equal to a sibling property name.
// https://github.com/Kong/kong-operator/issues/7087
func (g *Generator) collectSDKOpsUnionLookalikeFields(prop *parser.Property, path []string, fields *[]sdkOpsFreeformKeyField) {
	if prop == nil || len(prop.Properties) < 2 || len(prop.OneOf) > 0 || len(prop.AnyOf) > 0 {
		return
	}
	discriminators := defaultSDKUnionDiscriminatorKeys
	if len(g.config.SDKUnionDiscriminators) > 0 {
		discriminators = g.config.SDKUnionDiscriminators
	}
	for _, disc := range prop.Properties {
		if len(disc.Enum) == 0 || !slices.ContainsFunc(discriminators, func(d string) bool {
			return camelToSnakeCase(d) == camelToSnakeCase(disc.Name)
		}) {
			continue
		}
		for _, member := range prop.Properties {
			if member == disc || skipProperty(member) {
				continue
			}
			for _, value := range disc.Enum {
				name, ok := value.(string)
				if !ok || camelToSnakeCase(name) != camelToSnakeCase(member.Name) {
					continue
				}
				memberPath := append(append([]string(nil), path...), member.Name)
				if !slices.ContainsFunc(*fields, func(f sdkOpsFreeformKeyField) bool { return slices.Equal(f.Path, memberPath) }) {
					*fields = append(*fields, sdkOpsFreeformKeyField{Path: memberPath})
				}
				break
			}
		}
	}
}

// isFreeformKeyProperty reports whether prop's JSON object keys are user data
// rather than CRD field names: either an apiextensionsv1.JSON field (an
// object with no declared properties) or an additionalProperties map whose
// value type has no renameable field names of its own (scalar, or itself
// free-form). A map of structs (map[string]<struct>) is deliberately
// excluded — its values still need their own field names renamed.
func (g *Generator) isFreeformKeyProperty(prop *parser.Property) bool {
	if prop == nil || prop.IsReference || len(prop.OneOf) > 0 || len(prop.AnyOf) > 0 {
		return false
	}
	if prop.RefName != "" {
		if g == nil || g.parsed == nil {
			return false
		}
		refSchema := g.parsed.Schemas[prop.RefName]
		if refSchema == nil {
			return false
		}
		if refSchema.AdditionalProperties != nil {
			return isFreeformOrScalarValue(refSchema.AdditionalProperties)
		}
		return refSchema.Type == "object" && len(refSchema.Properties) == 0
	}
	if prop.Type != "object" {
		return false
	}
	if prop.AdditionalProperties != nil {
		return isFreeformOrScalarValue(prop.AdditionalProperties)
	}
	return len(prop.Properties) == 0
}

// isFreeformOrScalarValue reports whether a map's value type carries no
// renameable field names of its own: a scalar, or itself a free-form object.
func isFreeformOrScalarValue(value *parser.Property) bool {
	return value != nil && value.RefName == "" && len(value.Properties) == 0 && len(value.OneOf) == 0
}

// collectSDKOpsConstFields finds discriminator fields that were stripped from
// the generated CRD structs (because the referenced schema is also used as a
// discriminated-union member) but are still required by the SDK request types.
// For a plain $ref (non-union) to such a schema, the single-value-enum
// discriminator (e.g. auth type="basic") has no CRD source and must be
// re-injected into the SDK payload at marshal time. Paths use OAS property
// names, which match the snake_case payload produced by renameKeysToSDK.
func (g *Generator) collectSDKOpsConstFields(schema *parser.Schema) []sdkOpsConstField {
	if schema == nil {
		return nil
	}

	discs := collectUnionMemberDiscriminators(g.parsed)
	var fields []sdkOpsConstField
	seen := make(map[string]struct{})

	for _, prop := range schema.Properties {
		g.collectSDKOpsConstFieldsFromProperty(prop, []string{prop.Name}, discs, map[string]struct{}{}, seen, &fields)
	}
	if len(schema.OneOf) > 0 {
		rawVariantNames := make([]string, 0, len(schema.OneOf))
		for _, variant := range schema.OneOf {
			variantName := variant.Name
			if variant.RefName != "" {
				variantName = variant.RefName
			}
			rawVariantNames = append(rawVariantNames, variantName)
		}
		variantNames := extractVariantNames(rawVariantNames)
		discValueForRef := make(map[string]string, len(schema.DiscriminatorMapping))
		for discValue, refName := range schema.DiscriminatorMapping {
			discValueForRef[refName] = discValue
		}
		for i, variant := range schema.OneOf {
			variantRefName := variant.Name
			if variant.RefName != "" {
				variantRefName = variant.RefName
			}
			variantJSONName := discValueForRef[variantRefName]
			if variantJSONName == "" {
				variantJSONName = strings.ToLower(variantNames[i])
			}
			for _, nestedProp := range variant.Properties {
				g.collectSDKOpsConstFieldsFromProperty(nestedProp, []string{variantJSONName, nestedProp.Name}, discs, map[string]struct{}{}, seen, &fields)
			}
		}
	}

	sort.Slice(fields, func(i, j int) bool {
		return fields[i].Label < fields[j].Label
	})

	return fields
}

func (g *Generator) collectSDKOpsConstFieldsFromProperty(
	prop *parser.Property,
	path []string,
	discs map[string]map[string]struct{},
	visited, seen map[string]struct{},
	fields *[]sdkOpsConstField,
) {
	if g == nil || g.parsed == nil || prop == nil || skipProperty(prop) {
		return
	}

	// A plain $ref (not a union at this position) to a schema whose discriminator
	// was stripped: re-inject the stripped single-value-enum discriminator here.
	if prop.RefName != "" && len(prop.OneOf) == 0 && len(prop.AnyOf) == 0 {
		if refSchema := g.parsed.Schemas[prop.RefName]; refSchema != nil {
			if stripped, ok := discs[prop.RefName]; ok {
				for _, refProp := range refSchema.Properties {
					if _, isStripped := stripped[refProp.Name]; !isStripped {
						continue
					}
					if len(refProp.Enum) != 1 {
						continue
					}
					label := strings.Join(path, ".") + "." + refProp.Name
					if _, dup := seen[label]; dup {
						continue
					}
					seen[label] = struct{}{}
					*fields = append(*fields, sdkOpsConstField{
						Label: label,
						Path:  append([]string(nil), path...),
						Key:   refProp.Name,
						Value: fmt.Sprintf("%v", refProp.Enum[0]),
					})
				}
			}
			// Recurse into the ref schema's own properties for deeper nested refs.
			if _, done := visited[prop.RefName]; !done {
				visited[prop.RefName] = struct{}{}
				for _, refProp := range refSchema.Properties {
					g.collectSDKOpsConstFieldsFromProperty(refProp, append(append([]string(nil), path...), refProp.Name), discs, visited, seen, fields)
				}
			}
		}
	}

	if prop.Items != nil {
		g.collectSDKOpsConstFieldsFromProperty(prop.Items, append(append([]string(nil), path...), "[]"), discs, visited, seen, fields)
	}
	for _, nestedProp := range prop.Properties {
		g.collectSDKOpsConstFieldsFromProperty(nestedProp, append(append([]string(nil), path...), nestedProp.Name), discs, visited, seen, fields)
	}
	if prop.AdditionalProperties != nil {
		g.collectSDKOpsConstFieldsFromProperty(prop.AdditionalProperties, append(append([]string(nil), path...), "{}"), discs, visited, seen, fields)
	}
	// The map-returning marshalSDKOpsPayload injects const fields before union
	// flattening, so a union member's fields sit under its discriminator
	// mapping key (see collectSDKOpsBoolFieldsFromProperty). The union is
	// either inline or a $ref to a oneOf schema. The byte-returning
	// marshalSDKOpsPayload flattens first, so these paths do not match there.
	oneOf, mapping := prop.OneOf, prop.DiscriminatorMapping
	if len(oneOf) == 0 && prop.RefName != "" {
		if refSchema := g.parsed.Schemas[prop.RefName]; refSchema != nil {
			oneOf, mapping = refSchema.OneOf, refSchema.DiscriminatorMapping
		}
	}
	if len(oneOf) == 0 {
		return
	}
	for memberKey, refName := range mapping {
		memberSchema := g.parsed.Schemas[refName]
		if memberSchema == nil {
			continue
		}
		if _, done := visited[refName]; done {
			continue
		}
		visited[refName] = struct{}{}
		for _, memberProp := range memberSchema.Properties {
			g.collectSDKOpsConstFieldsFromProperty(memberProp, append(append([]string(nil), path...), memberKey, memberProp.Name), discs, visited, seen, fields)
		}
	}
}

func findRootUnionUpdatePayloadProperty(properties []*parser.Property) (*parser.Property, error) {
	requiredRefProps := make([]*parser.Property, 0, len(properties))
	refProps := make([]*parser.Property, 0, len(properties))

	for _, prop := range properties {
		if prop.RefName == "" {
			continue
		}
		refProps = append(refProps, prop)
		if prop.Required {
			requiredRefProps = append(requiredRefProps, prop)
		}
	}

	switch len(requiredRefProps) {
	case 1:
		return requiredRefProps[0], nil
	case 0:
	default:
		return nil, fmt.Errorf("multiple required ref payload properties found")
	}

	switch len(refProps) {
	case 1:
		return refProps[0], nil
	case 0:
		return nil, nil
	default:
		return nil, fmt.Errorf("multiple ref payload properties found")
	}
}

// sdkImportAlias generates a deterministic import alias from an SDK import path.
// For "github.com/Kong/sdk-konnect-go/models/components" it produces "sdkkonnectcomp".
func sdkImportAlias(importPath string) string {
	parts := strings.Split(importPath, "/")
	lastSegment := parts[len(parts)-1]

	short := lastSegment
	if len(short) > 4 {
		short = short[:4]
	}

	return "sdkkonnect" + short
}

// testValuesForProperty returns Go literals suitable for populating a generated
// test struct field and asserting the marshaled SDK payload value.
func testValuesForProperty(prop *parser.Property, goType string) (string, string) {
	if prop.Type == "boolean" {
		return `"Enabled"`, "true"
	}

	// Enum-typed string fields must use a valid enum value: some SDK enum types
	// reject unknown values during unmarshalling (unless x-speakeasy-unknown-values
	// is set), so a generic placeholder would fail the round-trip conversion.
	if len(prop.Enum) > 0 {
		enumVal := fmt.Sprintf("%v", prop.Enum[0])
		quoted := fmt.Sprintf("%q", enumVal)
		switch {
		case goType == "string":
			return quoted, quoted
		case goType == "*string":
			return fmt.Sprintf("new(%s)", quoted), quoted
		case prop.RefName != "" && prop.Type == "string":
			if elementType, ok := strings.CutPrefix(goType, "*"); ok {
				return fmt.Sprintf("new(%s(%s))", elementType, quoted), quoted
			}
			return fmt.Sprintf("%s(%s)", goType, quoted), quoted
		}
	}

	switch goType {
	case "string":
		return `"test-value"`, `"test-value"`
	case "*string":
		return `new("test-value")`, `"test-value"`
	case "bool":
		return "true", "true"
	case "*bool":
		return `new(true)`, "true"
	case "int", "int32", "int64":
		return "1", "float64(1)"
	case "float32", "float64":
		return "1.0", "1.0"
	case "[]string":
		return `[]string{"test-value"}`, `[]any{"test-value"}`
	}

	if prop.RefName != "" {
		switch prop.Type {
		case "string":
			if elementType, ok := strings.CutPrefix(goType, "*"); ok {
				return fmt.Sprintf(`new(%s("test-value"))`, elementType), `"test-value"`
			}
			return fmt.Sprintf(`%s("test-value")`, goType), `"test-value"`
		case "object":
			if prop.AdditionalProperties != nil && prop.AdditionalProperties.Type == "string" {
				return fmt.Sprintf(`%s{"test-key": "test-value"}`, goType), `map[string]any{"test-key": "test-value"}`
			}
		}
	}
	// Skip complex types (maps, slices, structs, etc.) in generated tests
	return "", ""
}

// goType converts OpenAPI type to Go type.
func (g *Generator) goType(prop *parser.Property) string {
	// Handle references to other entities - convert to ObjectRef
	if prop.IsReference {
		return "*" + g.objectRefTypeName()
	}

	// Handle $ref
	if prop.RefName != "" {
		// For array-typed refs, inline the slice so fields use []ElementType directly.
		if prop.Type == "array" && prop.Items != nil {
			return "[]" + g.goType(prop.Items)
		}
		return fixInitialisms(prop.RefName)
	}

	// Handle oneOf - this becomes a union type
	if len(prop.OneOf) > 0 {
		// Generate a union type name based on the property name
		return "*" + goFieldName(prop.Name)
	}

	var baseType string
	switch prop.Type {
	case "string":
		baseType = "string"
	case "integer":
		switch prop.Format {
		case "int32":
			baseType = "int32"
		case "int64":
			baseType = "int64"
		default:
			baseType = "int"
		}
	case "number":
		switch prop.Format {
		case "float":
			baseType = "float32"
		case "double":
			baseType = "float64"
		default:
			baseType = "float64"
		}
	case "boolean":
		baseType = "string"
	case "array":
		if prop.Items != nil {
			itemType := g.goType(prop.Items)
			return "[]" + itemType
		}
		return "[]any"
	case "object":
		// Check for oneOf inside object type
		if len(prop.OneOf) > 0 {
			return "*" + goFieldName(prop.Name)
		}
		if prop.AdditionalProperties != nil {
			valueType := g.goType(prop.AdditionalProperties)
			return "map[string]" + valueType
		}
		if len(prop.Properties) > 0 {
			// This will be handled by generating an inline struct
			return goFieldName(prop.Name)
		}
		// Use apiextensionsv1.JSON for arbitrary JSON objects - controller-gen can handle this
		return "apiextensionsv1.JSON"
	default:
		return "any"
	}

	// Handle nullable types with pointers
	if prop.Nullable && !prop.Required {
		return "*" + baseType
	}

	return baseType
}

// testFieldGoType returns the Go type to use when generating a test fixture
// value for prop, mirroring writeSchemaTypeField's pointer promotion for
// anyOf-derived scalar wrapper types: goType() alone always returns such a
// RefName type unpointered, but the actual generated struct field is a
// pointer (see the g.anyOfSchemaNames[prop.RefName] case there).
func (g *Generator) testFieldGoType(prop *parser.Property) string {
	if prop.RefName != "" && g.anyOfSchemaNames[prop.RefName] {
		return "*" + fixInitialisms(prop.RefName)
	}
	return g.goType(prop)
}

// formatComment formats a description string for use as a Go comment
// It handles multiline descriptions by prefixing each line with //
// and wraps lines longer than 80 characters.
func formatComment(desc string) string {
	if desc == "" {
		return "\t//"
	}
	lines := strings.Split(desc, "\n")
	var result []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			result = append(result, "\t//")
		} else {
			// Wrap lines longer than 80 characters (accounting for "\t// " prefix = 4 chars)
			wrapped := WrapLine(trimmed, 76)
			for _, wrappedLine := range wrapped {
				result = append(result, "\t// "+wrappedLine)
			}
		}
	}
	return strings.Join(result, "\n")
}

// formatSchemaComment formats a description for a top-level schema type
// and wraps lines longer than 80 characters.
func formatSchemaComment(name, desc string) string {
	if desc == "" {
		return fmt.Sprintf("// %s is a type alias.\n", name)
	}
	lines := strings.Split(desc, "\n")
	var result []string
	// First line includes the type name
	firstLine := strings.TrimSpace(lines[0])
	if firstLine != "" {
		// Avoid stuttering: if the description already starts with the type
		// name, don't prepend it again.
		var firstLineWithName string
		if strings.HasPrefix(firstLine, name+" ") || strings.HasPrefix(firstLine, name+".") || firstLine == name {
			firstLineWithName = firstLine
		} else {
			firstLineWithName = fmt.Sprintf("%s %s", name, firstLine)
		}
		// Wrap if needed (accounting for "// " prefix = 3 chars)
		wrapped := WrapLine(firstLineWithName, 77)
		for _, wrappedLine := range wrapped {
			result = append(result, "// "+wrappedLine)
		}
	} else {
		result = append(result, fmt.Sprintf("// %s", name))
	}
	// Remaining lines
	for _, line := range lines[1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			result = append(result, "//")
		} else {
			// Wrap lines longer than 80 characters
			wrapped := WrapLine(trimmed, 77)
			for _, wrappedLine := range wrapped {
				result = append(result, "// "+wrappedLine)
			}
		}
	}
	// Remove trailing empty comment lines
	for len(result) > 0 && result[len(result)-1] == "//" {
		result = result[:len(result)-1]
	}
	return strings.Join(result, "\n") + "\n"
}

// goFieldName converts property name to Go field name (PascalCase). Any rune
// that is not a letter or digit is treated as a word separator: "_" because
// most OAS property names use snake_case, "-" because discriminator values
// (e.g. "conversion-listener") use kebab-case, and characters like '#' because
// OAS property names are not always valid Go identifiers (e.g. "x5t#S256").
func goFieldName(name string) string {
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for i, part := range parts {
		if len(part) > 0 {
			// Handle common acronyms
			upper := strings.ToUpper(part)
			if isCommonAcronym(upper) {
				parts[i] = upper
			} else {
				parts[i] = strings.ToUpper(part[:1]) + part[1:]
			}
		}
	}
	return fixGoFieldInitialisms(strings.Join(parts, ""))
}

// fixInitialisms corrects common initialisms in PascalCase type names to follow
// Go naming conventions (e.g., "Http" → "HTTP", "Url" → "URL", "Id" → "ID").
func fixInitialisms(name string) string {
	words := splitPascalCase(name)
	for i, word := range words {
		upper := strings.ToUpper(word)
		if isCommonAcronym(upper) {
			words[i] = upper
		}
	}
	return strings.Join(words, "")
}

// fixGoFieldInitialisms is narrower than fixInitialisms: it also normalizes AI
// for generated Kubernetes field names, but intentionally does not add AI to
// isCommonAcronym because that helper is also used for SDK type/constructor
// naming where the upstream SDK still uses "Ai" in some identifiers.
func fixGoFieldInitialisms(name string) string {
	words := splitPascalCase(name)
	for i, word := range words {
		upper := strings.ToUpper(word)
		if upper == "AI" || isCommonAcronym(upper) {
			words[i] = upper
		}
	}
	return strings.Join(words, "")
}

// splitPascalCase splits a PascalCase string into individual words.
// e.g., "CreateDcrConfigHttpInRequest" → ["Create", "Dcr", "Config", "Http", "In", "Request"].
func splitPascalCase(s string) []string {
	var words []string
	start := 0
	for i := 1; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			words = append(words, s[start:i])
			start = i
		}
	}
	if start < len(s) {
		words = append(words, s[start:])
	}
	return words
}

func isCommonAcronym(s string) bool {
	acronyms := map[string]bool{
		"ID":    true,
		"URL":   true,
		"URI":   true,
		"API":   true,
		"HTTP":  true,
		"HTTPS": true,
		"JSON":  true,
		"XML":   true,
		"UUID":  true,
		"RBAC":  true,
		"DNS":   true,
		"TLS":   true,
		"SSL":   true,
		"IP":    true,
	}
	return acronyms[s]
}

// jsonName converts an OAS snake_case property name to camelCase for K8s JSON wire format.
// Rule: first segment always lowercase; subsequent segments use the acronym table
// (ID, URL, API, DNS, TLS, etc.) or PascalCase.
// Examples: "gateway_ref" → "gatewayRef", "default_api_visibility" → "defaultAPIVisibility",
// "organization_id" → "organizationID", "dns_label" → "dnsLabel".
func jsonName(s string) string {
	if s == "" {
		return s
	}
	// No underscores: already camelCase or a PascalCase variant name. Lowercase
	// a leading initialism so "OIDC" becomes "oidc" instead of "oIDC".
	if !strings.Contains(s, "_") {
		return lowerLeadingInitialism(s)
	}
	parts := strings.Split(s, "_")
	result := make([]string, len(parts))
	// First segment always lowercase (no acronym caps for first position).
	result[0] = strings.ToLower(parts[0])
	// Subsequent segments: acronym caps if in table, else PascalCase first letter.
	for i, part := range parts[1:] {
		if len(part) == 0 {
			continue
		}
		upper := strings.ToUpper(part)
		if isCommonAcronym(upper) {
			result[i+1] = upper
		} else {
			result[i+1] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(result, "")
}

// lowerLeadingInitialism lowercases an initialism at the start of an
// underscore-free name. An all-caps name is fully lowercased ("OIDC" → "oidc").
// An initialism followed by a word keeps that word's capital ("OIDCConfig" →
// "oidcConfig"). An initialism ended by a digit is fully lowercased ("OIDC2" →
// "oidc2"). A name with a single leading capital is unchanged ("Variant1").
func lowerLeadingInitialism(s string) string {
	end := 0
	for end < len(s) && s[end] >= 'A' && s[end] <= 'Z' {
		end++
	}
	switch {
	case end == len(s):
		return strings.ToLower(s)
	case end <= 1:
		return strings.ToLower(s[:1]) + s[1:]
	case s[end] >= 'a' && s[end] <= 'z':
		return strings.ToLower(s[:end-1]) + s[end-1:]
	case s[end] >= '0' && s[end] <= '9':
		return strings.ToLower(s[:end]) + s[end:]
	default:
		return strings.ToLower(s[:1]) + s[1:]
	}
}

// lowerCamelCase converts a PascalCase or ALL_CAPS string to lowerCamelCase.
// ALL-caps strings (acronyms like "OIDC", "SAML") become fully lowercase.
// Mixed-case strings get only their first letter lowercased.
func lowerCamelCase(s string) string {
	if s == "" {
		return s
	}
	if strings.ToUpper(s) == s {
		return strings.ToLower(s)
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// tagOmitSuffix returns the JSON tag omit suffix appropriate for a resolved Go type.
// Pointer, slice, and map types use omitempty (zero value is nil/empty, omitempty works).
// All other types (named structs, primitives, type aliases) use omitzero — omitempty
// has no effect on struct types, producing {"namespace":{}} for zero-valued struct fields.
// forceOmitZero overrides the type default so an allocated empty collection survives.
func tagOmitSuffix(resolvedGoType string, forceOmitZero bool) string {
	if forceOmitZero {
		return ",omitzero"
	}
	if strings.HasPrefix(resolvedGoType, "*") ||
		strings.HasPrefix(resolvedGoType, "[]") ||
		strings.HasPrefix(resolvedGoType, "map[") {
		return ",omitempty"
	}
	return ",omitzero"
}

// jsonTag generates the json struct tag using camelCase for K8s wire format.
// resolvedGoType is the Go type string as it appears in the emitted field declaration
// (e.g. "string", "*KonnectEntityRef", "[]Foo", "VirtualClusterNamespace").
// forceOmitZero selects omitzero even for a pointer, slice or map type.
func jsonTag(prop *parser.Property, resolvedGoType string, forceOmitZero bool) string {
	return jsonName(prop.Name) + tagOmitSuffix(resolvedGoType, forceOmitZero)
}

// allowZeroGoType returns goType as a pointer when fc sets _allowZero, so an
// explicit zero value survives serialization (nil means unset). Validation in
// validateCursorAtLevel restricts _allowZero to optional scalar fields.
func allowZeroGoType(goType string, fc *config.FieldConfig) string {
	if fc == nil || !fc.AllowZero || strings.HasPrefix(goType, "*") {
		return goType
	}
	return "*" + goType
}

// isRefProperty checks if a property is a reference.
func isRefProperty(prop *parser.Property) bool {
	return prop.IsReference
}

// hasRootOneOf returns true if the schema has root-level oneOf (i.e., the schema itself is a union type).
func hasRootOneOf(schema *parser.Schema) bool {
	return len(schema.OneOf) > 0
}

// unionArmChecks returns, for each union variant hop in segs reached through
// its union wrapper, a Go condition (with prefix prepended) true when the
// union selects another variant, e.g.
// "obj.Spec.APISpec.Config.Type != ConfigTypeStatic".
func unionArmChecks(prefix string, segs []GoPathSegment) []string {
	var (
		checks []string
		prev   GoPathSegment
	)
	path := make([]string, 0, len(segs))
	for _, seg := range segs {
		if seg.UnionVariant && prev.UnionWrapper && prev.UnionTypeName != "" {
			checks = append(checks, fmt.Sprintf("%s%s.%s != %sType%s",
				prefix, strings.Join(path, "."), cmp.Or(prev.UnionDiscriminatorGoName, "Type"), prev.UnionTypeName, seg.Name))
		}
		path = append(path, seg.Name)
		prev = seg
	}
	return checks
}

// unionDiscriminatorGoName returns the Go field name emitDiscriminatedUnionCode
// gives the discriminator of the union generated for prop, or "" for the
// default Type.
func unionDiscriminatorGoName(prop *parser.Property) string {
	if name := fixInitialisms(goFieldName(unionDiscriminatorJSONName(prop))); name != "Type" {
		return name
	}
	return ""
}

// isObjectRefUnion reports whether prop is an object-typed reference: an
// inline oneOf/anyOf, or a $ref to a schema with a root-level oneOf/anyOf
// (e.g. SchemaRegistryReference's or TLSTrustBundleReference's by-id/by-name
// variants).
func isObjectRefUnion(parsed *parser.ParsedSpec, prop *parser.Property) bool {
	if len(prop.OneOf) > 0 || len(prop.AnyOf) > 0 {
		return true
	}
	if prop.RefName == "" {
		return false
	}
	schema := parsed.Schemas[prop.RefName]
	return schema != nil && (len(schema.OneOf) > 0 || len(schema.AnyOf) > 0)
}

// refTargetHasRootOneOf reports whether refName names a schema with root-level
// oneOf, tolerating an unresolved refName (returns false rather than panicking).
func refTargetHasRootOneOf(parsed *parser.ParsedSpec, refName string) bool {
	schema := parsed.Schemas[refName]
	return schema != nil && hasRootOneOf(schema)
}

// skipProperty returns true if the property should be skipped in CRD generation.
func skipProperty(prop *parser.Property) bool {
	// Skip read-only properties (they're typically server-managed like id, created_at, updated_at).
	if prop.ReadOnly {
		return true
	}
	// Skip id field as it's managed by Kubernetes.
	if prop.Name == "id" {
		return true
	}
	// Skip timestamp fields.
	if prop.Name == "created_at" || prop.Name == "updated_at" {
		return true
	}
	return false
}

// schemaUsesJSON checks if any property in the schema, including nested $refs,
// will be generated as apiextensionsv1.JSON.
func schemaUsesJSON(g *Generator, schema *parser.Schema, parsed *parser.ParsedSpec) bool {
	return schemaUsesJSONRecursive(g, schema, parsed, make(map[string]bool))
}

func schemaUsesJSONInCRDTypeFile(g *Generator, schema *parser.Schema) bool {
	if schema == nil {
		return false
	}
	for _, prop := range schema.Properties {
		if propertyUsesJSONDirect(g, prop) {
			return true
		}
	}
	return false
}

func schemaUsesJSONRecursive(g *Generator, schema *parser.Schema, parsed *parser.ParsedSpec, seenRefs map[string]bool) bool {
	for _, prop := range schema.Properties {
		if propertyUsesJSON(g, prop, parsed, seenRefs) {
			return true
		}
	}
	for _, variant := range schema.OneOf {
		if propertyUsesJSON(g, variant, parsed, seenRefs) {
			return true
		}
	}
	for _, variant := range schema.AnyOf {
		if propertyUsesJSON(g, variant, parsed, seenRefs) {
			return true
		}
	}
	return false
}

func propertyUsesJSONDirect(g *Generator, prop *parser.Property) bool {
	if prop == nil || skipProperty(prop) {
		return false
	}
	if strings.Contains(g.goType(prop), "apiextensionsv1.JSON") {
		return true
	}
	if prop.RefName != "" {
		return false
	}
	for _, variant := range prop.OneOf {
		if propertyUsesJSONDirect(g, variant) {
			return true
		}
	}
	for _, variant := range prop.AnyOf {
		if propertyUsesJSONDirect(g, variant) {
			return true
		}
	}
	if propertyUsesJSONDirect(g, prop.Items) {
		return true
	}
	if propertyUsesJSONDirect(g, prop.AdditionalProperties) {
		return true
	}
	for _, nested := range prop.Properties {
		if propertyUsesJSONDirect(g, nested) {
			return true
		}
	}
	return false
}

func propertyUsesJSON(g *Generator, prop *parser.Property, parsed *parser.ParsedSpec, seenRefs map[string]bool) bool {
	if prop == nil || skipProperty(prop) {
		return false
	}
	if prop.RefName != "" && parsed != nil && !seenRefs[prop.RefName] {
		if refSchema, ok := parsed.Schemas[prop.RefName]; ok {
			seenRefs[prop.RefName] = true
			if schemaUsesJSONRecursive(g, refSchema, parsed, seenRefs) {
				return true
			}
		}
	}
	if strings.Contains(g.goType(prop), "apiextensionsv1.JSON") {
		return true
	}
	for _, variant := range prop.OneOf {
		if propertyUsesJSON(g, variant, parsed, seenRefs) {
			return true
		}
	}
	for _, variant := range prop.AnyOf {
		if propertyUsesJSON(g, variant, parsed, seenRefs) {
			return true
		}
	}
	if propertyUsesJSON(g, prop.Items, parsed, seenRefs) {
		return true
	}
	if propertyUsesJSON(g, prop.AdditionalProperties, parsed, seenRefs) {
		return true
	}
	for _, nested := range prop.Properties {
		if propertyUsesJSON(g, nested, parsed, seenRefs) {
			return true
		}
	}
	return false
}

// kindsUnderAncestorSkippingKonnectReconciliation returns, for each of the
// given kinds without a SkipKonnectReconciliation method, whether one of its
// ancestors, following the configured parent entity kinds, has one.
func (g *Generator) kindsUnderAncestorSkippingKonnectReconciliation(kinds []string) map[string]bool {
	result := make(map[string]bool, len(kinds))
	for _, kind := range kinds {
		if g.kindsSkippingKonnectReconciliation([]string{kind})[kind] {
			continue
		}
		seen := map[string]bool{kind: true}
		for parent := g.config.ReconcilerConfig[kind].ParentEntityKind(); parent != "" && !seen[parent]; parent = g.config.ReconcilerConfig[parent].ParentEntityKind() {
			seen[parent] = true
			if g.kindsSkippingKonnectReconciliation([]string{parent})[parent] {
				result[kind] = true
				break
			}
		}
	}
	return result
}

// kindsSkippingKonnectReconciliation returns, for each of the given kinds,
// whether its objects can opt out of the Konnect reconciler: entities with a
// parent ref type that supports an OnPremAIGateway, and entities whose
// gatewayRef accepts additional, non-Konnect kinds. Both get a generated
// SkipKonnectReconciliation method.
func (g *Generator) kindsSkippingKonnectReconciliation(kinds []string) map[string]bool {
	result := make(map[string]bool, len(kinds))
	for _, kind := range kinds {
		rc := g.config.ReconcilerConfig[kind]
		result[kind] = rc != nil &&
			((rc.ParentRef != nil && rc.ParentRef.SupportsOnPremAIGateway) ||
				(rc.GatewayRef != nil && len(rc.GatewayRef.AdditionalKinds) > 0))
	}
	return result
}
