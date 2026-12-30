package generator

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

// httpURLPattern holds a string of format uri to the http or https scheme,
// followed by a host, after the user info if any. A pattern, unlike a CEL
// rule, has no cost: these strings have no maxLength, and may sit in lists.
const httpURLPattern = `^[Hh][Tt][Tt][Pp][Ss]?://([^/?#@]+@)?[^/?#@:\s][^/?#@\s]*([/?#].*)?$`

// defaultMaxLength is the fallback MaxLength applied to string fields when
// the OpenAPI spec does not declare an explicit maxLength constraint.
const defaultMaxLength = 253

// // defaultMaxItems is the fallback MaxItems applied to array fields when the
// // OpenAPI spec does not declare an explicit maxItems constraint. Unbounded
// // arrays let Kubernetes' CEL cost estimator assume near-worst-case cardinality
// // for any x-kubernetes-validations rule on the array's items, which can blow
// // the per-CRD cost budget (see AIGatewayModelProvider's headers/params auth
// // fields). Bump this (or set an explicit maxItems on the OAS schema / config)
// // if a future Kubernetes release raises the CEL cost budget and a field
// // genuinely needs more room.
// const defaultMaxItems = 32

// jsonTagForProperty returns the JSON tag segment for a property, mirroring
// the logic the CRD type template uses: reference properties get a "Ref" suffix,
// all others use the lowerCamelCase form of the OAS property name.
func jsonTagForProperty(prop *parser.Property) string {
	if prop.IsReference {
		return jsonName(prop.Name) + "Ref"
	}
	return jsonName(prop.Name)
}

// KubebuilderTags generates kubebuilder validation tags for a property.
// fieldCursor is the *config.FieldConfig for the struct that contains prop
// (i.e. the parent-level cursor); the function advances it by the property's
// JSON tag to locate any custom validations for that specific field.
func KubebuilderTags(prop *parser.Property, fieldCursor *config.FieldConfig) []string {
	return kubebuilderTagsWith(prop, fieldCursor, config.ValidationConfig{})
}

// kubebuilderTagsWith is KubebuilderTags with the opted-in validations.
func kubebuilderTagsWith(prop *parser.Property, fieldCursor *config.FieldConfig, validation config.ValidationConfig) []string {
	var tags []string

	// Required validation
	if prop.Required && !prop.Nullable {
		tags = append(tags, markerRequired())
	} else {
		tags = append(tags, markerOptional())
	}

	// String validations (skip for reference properties which become ObjectRef)
	if prop.Type == "string" && !prop.IsReference {
		if prop.MinLength != nil {
			tags = append(tags, markerValidationMinLength(int(*prop.MinLength)))
		} else if prop.Required && !prop.Nullable {
			// Add MinLength=1 for required strings without explicit minLength
			tags = append(tags, markerValidationMinLength(1))
		}
		if prop.MaxLength != nil {
			tags = append(tags, markerValidationMaxLength(int(*prop.MaxLength)))
		} else if !validation.OASMaxLengthOnly || len(prop.Enum) > 0 {
			// Add default MaxLength for strings without explicit maxLength
			tags = append(tags, markerValidationMaxLength(defaultMaxLength))
		}
		if prop.Pattern != "" {
			tags = append(tags, markerValidationPattern(prop.Pattern))
		} else if prop.UnicodePattern != "" && validation.UnicodePatterns {
			tags = append(tags, markerValidationPattern(prop.UnicodePattern))
		}
		if prop.Format == "uri" && validation.HTTPURLs && prop.Pattern == "" {
			tags = append(tags, markerValidationFormat("uri"), markerValidationPattern(httpURLPattern))
		}
	}

	// Numeric validations
	if prop.Minimum != nil {
		tags = append(tags, markerValidationMinimum(*prop.Minimum))
	}
	if prop.Maximum != nil {
		tags = append(tags, markerValidationMaximum(*prop.Maximum))
	}

	// Boolean-to-string enum validation for inline boolean properties (no RefName).
	// Type-aliased booleans get their Enum marker on the type definition instead.
	if prop.Type == "boolean" && prop.RefName == "" {
		tags = append(tags, markerValidationEnum("Enabled;Disabled"))
	}

	// Enum validation
	if len(prop.Enum) > 0 {
		var enumValues []string
		for _, e := range prop.Enum {
			if s, ok := e.(string); ok {
				enumValues = append(enumValues, quoteEnumMarkerValue(s))
			}
		}
		if len(enumValues) > 0 {
			tags = append(tags, markerValidationEnum(strings.Join(enumValues, ";")))
		}
	}

	// Map MaxProperties constraint. Only for inline maps: for properties
	// referencing a named map type the constraint is emitted on the type
	// declaration instead (see the map case in generateSchemaTypes).
	// Field-level markers on named types are dropped by controller-gen — the
	// field schema still has no `type:` when field markers are applied, so
	// MaxProperties is rejected with "must apply maxproperties to an object".
	if prop.MaxProperties != nil && prop.RefName == "" {
		tags = append(tags, markerValidationMaxProperties(int(*prop.MaxProperties)))
	}

	// Array MaxItems constraint. Always emitted — an unbounded array lets the
	// Kubernetes CEL cost estimator assume near-worst-case cardinality for any
	// x-kubernetes-validations rule on its items, which can blow the per-CRD
	// cost budget. Fall back to defaultMaxItems when the OAS spec declares none.
	if prop.Type == "array" {
		if prop.MaxItems != nil {
			tags = append(tags, markerValidationMaxItems(int(*prop.MaxItems)))
		}
		// else {
		// TODO: Don't change just yet.
		// tags = append(tags, markerValidationMaxItems(defaultMaxItems))
		// }
		if validation.ArrayConstraints {
			tags = append(tags, arrayConstraintTags(prop)...)
		}
	}

	return applyValidationOverrides(tags, fieldCursor.Sub(jsonTagForProperty(prop)))
}

// arrayConstraintTags returns minItems and, for inline scalar items, their
// constraints. Named item types carry theirs on the type declaration.
func arrayConstraintTags(prop *parser.Property) []string {
	var tags []string
	if prop.MinItems != nil {
		tags = append(tags, markerValidationMinItems(int(*prop.MinItems)))
	}
	items := prop.Items
	if items == nil {
		return tags
	}
	// Named item types get nothing here: their enum is on the type
	// declaration, and their pattern and length are never emitted. Exclusive
	// bounds aren't parsed.
	if items.RefName != "" {
		return tags
	}
	var itemTags []string
	switch items.Type {
	case "string":
		if items.MinLength != nil {
			itemTags = append(itemTags, markerValidationMinLength(int(*items.MinLength)))
		}
		if items.MaxLength != nil {
			itemTags = append(itemTags, markerValidationMaxLength(int(*items.MaxLength)))
		}
		if items.Pattern != "" {
			itemTags = append(itemTags, markerValidationPattern(items.Pattern))
		}
		if values := enumMarkerValues(items.Enum); values != "" {
			itemTags = append(itemTags, markerValidationEnum(values))
		}
	case "integer", "number":
		if items.Minimum != nil {
			itemTags = append(itemTags, markerValidationMinimum(*items.Minimum))
		}
		if items.Maximum != nil {
			itemTags = append(itemTags, markerValidationMaximum(*items.Maximum))
		}
	}
	for _, t := range itemTags {
		tags = append(tags, itemsMarker(t))
	}
	return tags
}

// inlineSensitiveValueTags returns a rule holding a sensitive value's
// minLength on its inline form: the shared inline-or-Secret type can't.
func inlineSensitiveValueTags(prop *parser.Property, validation config.ValidationConfig) []string {
	if !validation.InlineSensitiveValueLength || prop.MinLength == nil || *prop.MinLength <= 0 {
		return nil
	}
	n := *prop.MinLength
	message := fmt.Sprintf("an inline value must be at least %d characters long", n)
	if n == 1 {
		message = "an inline value must not be empty"
	}
	return []string{markerValidationXValidation(fmt.Sprintf("!has(self.value) || self.value.size() >= %d", n), message)}
}

// enumMarkerValues returns the value of an Enum marker, or "".
func enumMarkerValues(enum []any) string {
	var values []string
	for _, e := range enum {
		if s, ok := e.(string); ok {
			values = append(values, quoteEnumMarkerValue(s))
		}
	}
	return strings.Join(values, ";")
}

// applyValidationOverrides replaces generated markers with field configuration.
func applyValidationOverrides(tags []string, propCursor *config.FieldConfig) []string {
	if propCursor != nil && len(propCursor.Validations) > 0 {
		overrideKeys := make(map[string]struct{}, len(propCursor.Validations))
		for _, v := range propCursor.Validations {
			overrideKeys[markerKey(v)] = struct{}{}
		}
		tags = slices.DeleteFunc(tags, func(t string) bool {
			_, replaced := overrideKeys[markerKey(t)]
			return replaced
		})
		tags = append(tags, propCursor.Validations...)
	}

	return tags
}

// markerKey returns the portion of a kubebuilder marker before the first '=',
// except that mutually exclusive requiredness markers share an override key.
func markerKey(marker string) string {
	key, _, _ := strings.Cut(marker, "=")
	switch key {
	case "+required", "+optional", "+kubebuilder:validation:Required", "+kubebuilder:validation:Optional":
		return "requiredness"
	}
	return key
}

// valueTypeMarkers generates kubebuilder validation markers for a map value type
// based on the additionalProperties constraints from the OpenAPI spec.
func valueTypeMarkers(ap *parser.Property) []string {
	var markers []string
	if ap.Type == "string" {
		if ap.MinLength != nil {
			markers = append(markers, markerValidationMinLength(int(*ap.MinLength)))
		}
		if ap.MaxLength != nil {
			markers = append(markers, markerValidationMaxLength(int(*ap.MaxLength)))
		}
		if ap.Pattern != "" {
			markers = append(markers, markerValidationPattern(ap.Pattern))
		}
	}
	return markers
}

// quoteEnumMarkerValue quotes a string enum value for a
// +kubebuilder:validation:Enum marker when a marker parser could read the bare
// value as something other than a string: empty, a bool literal, anything that
// starts like a number (e.g. the date-like "2025-06-18"), or anything holding a
// marker delimiter or line break (quoting escapes it, keeping the marker on a
// single comment line). Older marker parsers (such as the one bundled with
// crd-ref-docs) fail on e.g. an unquoted date and silently drop the whole
// package from the generated API reference.
func quoteEnumMarkerValue(v string) string {
	if v == "" || v == "true" || v == "false" ||
		strings.ContainsAny(v[:1], "0123456789+-.") ||
		strings.ContainsAny(v, ";,\"'`{}: \t\n\r") {
		return strconv.Quote(v)
	}
	return v
}

// propertyToGoBaseType returns the Go base type for a simple property.
func propertyToGoBaseType(prop *parser.Property) string {
	switch prop.Type {
	case "string":
		return "string"
	case "integer":
		return "int"
	case "boolean":
		return "bool"
	case "number":
		return "float64"
	default:
		return "string"
	}
}

// writeNamedTypeConstraintMarkers writes the enum or item counts of a named
// type on its declaration, which also reaches arrays of it.
func (g *Generator) writeNamedTypeConstraintMarkers(body *strings.Builder, schema *parser.Schema) {
	for _, m := range g.namedTypeConstraintMarkers(schema) {
		fmt.Fprintf(body, "//\n// %s\n", m)
	}
}

func (g *Generator) namedTypeConstraintMarkers(schema *parser.Schema) []string {
	if !g.config.Validation.ArrayConstraints {
		return nil
	}
	var markers []string
	switch schema.Type {
	case "string":
		if values := enumMarkerValues(schema.Enum); values != "" {
			markers = append(markers, markerValidationEnum(values))
		}
	case "array":
		if schema.MinItems != nil {
			markers = append(markers, markerValidationMinItems(int(*schema.MinItems)))
		}
		if schema.MaxItems != nil {
			markers = append(markers, markerValidationMaxItems(int(*schema.MaxItems)))
		}
	}
	return markers
}
