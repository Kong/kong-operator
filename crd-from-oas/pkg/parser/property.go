package parser

import (
	"slices"
	"sort"

	"github.com/getkin/kin-openapi/openapi3"
)

// ParseProperty parses an OpenAPI schema reference into a Property struct.
// It handles nested objects, arrays, maps, and tracks visited schemas to prevent cycles.
// The depth parameter limits recursion to prevent infinite loops.
func ParseProperty(name string, schemaRef *openapi3.SchemaRef, depth int, visited map[string]bool) *Property {
	prop := &Property{
		Name: name,
	}

	// Prevent infinite recursion with a depth limit
	if depth > 10 {
		return prop
	}

	// Handle $ref - check for cycles
	if schemaRef.Ref != "" {
		refName := extractRefName(schemaRef.Ref)
		prop.RefName = refName

		// Don't recurse into already visited schemas
		if visited[refName] {
			return prop
		}
	}

	schemaValue := schemaRef.Value
	if schemaValue == nil {
		return prop
	}

	// Basic type info
	prop.Type = getSchemaType(schemaValue)
	prop.Format = schemaValue.Format
	prop.Title = schemaValue.Title
	prop.Description = schemaValue.Description
	prop.Nullable = schemaValue.Nullable
	prop.ReadOnly = schemaValue.ReadOnly

	// Check if this is a reference to another entity (ends with _id and has uuid format).
	prop.IsReference = isReferenceProperty(name, schemaValue)

	// Validations
	if schemaValue.MinLength > 0 {
		minLen := int64(schemaValue.MinLength)
		prop.MinLength = &minLen
	}
	if schemaValue.MaxLength != nil {
		maxLen := int64(*schemaValue.MaxLength)
		prop.MaxLength = &maxLen
	}
	if schemaValue.Min != nil {
		prop.Minimum = schemaValue.Min
	}
	if schemaValue.Max != nil {
		prop.Maximum = schemaValue.Max
	}
	if schemaValue.Pattern != "" {
		prop.Pattern = schemaValue.Pattern
	}
	if p, ok := schemaValue.Extensions["x-unicode-pattern"].(string); ok {
		prop.UnicodePattern = p
	}
	if len(schemaValue.Enum) > 0 {
		prop.Enum = schemaValue.Enum
	} else if schemaValue.Const != nil {
		// OAS 3.1 const: treat as a single-element enum for kubebuilder validation.
		prop.Enum = []any{schemaValue.Const}
	}
	if schemaValue.Default != nil {
		prop.Default = schemaValue.Default
	}

	// Handle array types.
	if prop.Type == "array" {
		prop.MinItems = minItems(schemaValue)
		prop.MaxItems = maxItems(schemaValue)
		if schemaValue.Items != nil {
			prop.Items = ParseProperty("items", schemaValue.Items, depth+1, visited)
		}
	}

	// Handle nested object types.
	if prop.Type == "object" && len(schemaValue.Properties) > 0 {
		for nestedName, nestedRef := range schemaValue.Properties {
			nestedProp := ParseProperty(nestedName, nestedRef, depth+1, visited)
			nestedProp.Required = slices.Contains(schemaValue.Required, nestedName)
			prop.Properties = append(prop.Properties, nestedProp)
		}
		sort.Slice(prop.Properties, func(i, j int) bool {
			return prop.Properties[i].Name < prop.Properties[j].Name
		})
	} else if prop.Type == "object" && len(schemaValue.AllOf) > 1 {
		// Composite allOf (e.g. a base schema $ref combined with an anyOf of
		// matcher variants): flatten the members' properties so the schema
		// generates a plain struct instead of degrading to map[string]string.
		prop.Properties = flattenAllOfProperties(schemaValue, depth+1, visited)
	}

	// Handle an object property composed from allOf instead of its own
	// properties (Kong's `x-flatten-allOf: true` convention: merge several
	// object schemas, typically a $ref plus inline additions, into one flat
	// object instead of nesting them). Also covers a type-less wrapper (no
	// `type: object` of its own, e.g. a bare `allOf` composing a base $ref
	// with a validation-only sibling): getSchemaType can't infer "object"
	// from allOf members, so without this the wrapper stays type-less and
	// falls through to the single-ref-plus-override handling below, which
	// only copies the ref's scalar constraints, not its properties. First
	// entry wins on name collisions, matching the schema-level merge in
	// parseSchema. Without this, the property has no properties and no
	// $ref, so it falls back to an untyped blob.
	if (prop.Type == "object" || prop.Type == "") && len(prop.Properties) == 0 && len(schemaValue.AllOf) > 0 {
		merged := make(map[string]*Property)
		var order []string
		for _, entry := range schemaValue.AllOf {
			v := entry.Value
			if v == nil {
				continue
			}
			if prop.Description == "" && entry.Ref != "" {
				prop.Description = v.Description
			}
			if len(v.Properties) == 0 {
				continue
			}
			for nestedName, nestedRef := range v.Properties {
				if _, exists := merged[nestedName]; exists {
					continue
				}
				order = append(order, nestedName)
				nestedProp := ParseProperty(nestedName, nestedRef, depth+1, visited)
				nestedProp.Required = slices.Contains(v.Required, nestedName) || slices.Contains(schemaValue.Required, nestedName)
				merged[nestedName] = nestedProp
			}
		}
		if len(order) > 0 {
			for _, nestedName := range order {
				prop.Properties = append(prop.Properties, merged[nestedName])
			}
			sort.Slice(prop.Properties, func(i, j int) bool {
				return prop.Properties[i].Name < prop.Properties[j].Name
			})
			prop.Type = "object"
		}
	}

	// Handle maxProperties (map size constraint)
	if schemaValue.MaxProps != nil {
		maxProps := int64(*schemaValue.MaxProps)
		prop.MaxProperties = &maxProps
	}

	// Handle additionalProperties (map types)
	if schemaValue.AdditionalProperties.Schema != nil {
		prop.AdditionalProperties = ParseProperty("value", schemaValue.AdditionalProperties.Schema, depth+1, visited)
	}

	// Handle allOf with a single $ref — the OAS "typed alias" pattern, where
	// a property wraps a named schema in allOf to attach extra constraints.
	// Treat it as a direct $ref so the generator emits the named type rather than
	// falling back to `any`.
	// unionSource supplies oneOf/anyOf/discriminator for the union handling
	// below: a direct $ref is resolved into schemaValue, but an allOf-wrapped
	// $ref is not, so a oneOf target would otherwise generate as a plain type.
	unionSource := schemaValue
	if len(schemaValue.AllOf) == 1 && prop.RefName == "" {
		if entry := schemaValue.AllOf[0]; entry.Ref != "" {
			prop.RefName = extractRefName(entry.Ref)
			if v := entry.Value; v != nil {
				if len(schemaValue.OneOf) == 0 && len(schemaValue.AnyOf) == 0 {
					unionSource = v
				}
				if prop.Type == "" {
					prop.Type = getSchemaType(v)
				}
				if prop.MinLength == nil && v.MinLength > 0 {
					minLen := int64(v.MinLength)
					prop.MinLength = &minLen
				}
				if prop.MaxLength == nil && v.MaxLength != nil {
					maxLen := int64(*v.MaxLength)
					prop.MaxLength = &maxLen
				}
				if prop.Pattern == "" && v.Pattern != "" {
					prop.Pattern = v.Pattern
				}
			}
		}
	}

	// Handle allOf combining a single $ref with sibling override-only
	// fragments (e.g. `allOf: [{$ref: X}, {default: Y}]`, used to attach a
	// default to a shared enum without redeclaring it). Unlike the
	// single-entry case above, inline the referenced schema's type/enum/
	// constraints directly onto this property instead of pointing at the
	// named type: the sibling fragment only tweaks this one usage, it
	// doesn't turn every use of the shape into a shared type. Without this,
	// the property resolves to neither a type nor a $ref and falls back to
	// `any`.
	if len(schemaValue.AllOf) > 1 && prop.RefName == "" && prop.Type == "" {
		var refEntry *openapi3.SchemaRef
		refCount := 0
		for _, entry := range schemaValue.AllOf {
			if entry.Ref != "" {
				refCount++
				refEntry = entry
			}
		}
		if refCount == 1 && refEntry != nil && refEntry.Value != nil {
			v := refEntry.Value
			prop.Type = getSchemaType(v)
			if prop.Description == "" {
				prop.Description = v.Description
			}
			if len(prop.Enum) == 0 && len(v.Enum) > 0 {
				prop.Enum = v.Enum
			}
			if prop.MinLength == nil && v.MinLength > 0 {
				minLen := int64(v.MinLength)
				prop.MinLength = &minLen
			}
			if prop.MaxLength == nil && v.MaxLength != nil {
				maxLen := int64(*v.MaxLength)
				prop.MaxLength = &maxLen
			}
			if prop.Pattern == "" && v.Pattern != "" {
				prop.Pattern = v.Pattern
			}
			if prop.Minimum == nil && v.Min != nil {
				prop.Minimum = v.Min
			}
			if prop.Maximum == nil && v.Max != nil {
				prop.Maximum = v.Max
			}
			if prop.Format == "" && v.Format != "" {
				prop.Format = v.Format
			}
			if prop.Default == nil {
				for _, entry := range schemaValue.AllOf {
					if entry.Ref != "" || entry.Value == nil {
						continue
					}
					if entry.Value.Default != nil {
						prop.Default = entry.Value.Default
						break
					}
				}
			}
		}
	}

	// Handle oneOf (union types).
	if len(unionSource.OneOf) > 0 {
		for _, oneOfRef := range unionSource.OneOf {
			// Extract the name from the $ref if available.
			variantName := "Variant"
			if oneOfRef.Ref != "" {
				variantName = extractRefName(oneOfRef.Ref)
			}
			variantProp := ParseProperty(variantName, oneOfRef, depth+1, visited)
			prop.OneOf = append(prop.OneOf, variantProp)
		}
		// A oneOf with exactly one $ref arm and no discriminator is
		// semantically a plain $ref to that arm: the JSON shape is the member
		// object itself (the Konnect SDK models it the same way, as an inline
		// union). Collapse it so the property generates as the referenced
		// type instead of a single-variant tagged union that would inject a
		// `type` discriminator the API does not accept.
		if len(prop.OneOf) == 1 && prop.OneOf[0].RefName != "" && unionSource.Discriminator == nil {
			variant := prop.OneOf[0]
			if variant.Description == "" {
				variant.Description = prop.Description
			}
			variant.Name = prop.Name
			*prop = *variant
			return prop
		}
	}

	// Handle anyOf (union types without discriminator).
	if len(unionSource.AnyOf) > 0 {
		for _, anyOfRef := range unionSource.AnyOf {
			variantName := "Variant"
			if anyOfRef.Ref != "" {
				variantName = extractRefName(anyOfRef.Ref)
			}
			variantProp := ParseProperty(variantName, anyOfRef, depth+1, visited)
			prop.AnyOf = append(prop.AnyOf, variantProp)
		}
	}

	// Capture discriminator info.
	if unionSource.Discriminator != nil {
		prop.Discriminator = unionSource.Discriminator.PropertyName
		if len(unionSource.Discriminator.Mapping) > 0 {
			prop.DiscriminatorMapping = make(map[string]string, len(unionSource.Discriminator.Mapping))
			for value, mappingRef := range unionSource.Discriminator.Mapping {
				prop.DiscriminatorMapping[value] = extractRefName(mappingRef.Ref)
			}
		}
	}

	return prop
}

// flattenAllOfProperties flattens a composite allOf schema (e.g. a base schema
// $ref combined with an anyOf of matcher variants) into a single property list,
// so composite schemas generate plain structs instead of degrading to
// map[string]string.
//
// Members are processed in declaration order and properties dedupe by name with
// the first declaration winning (base members carry the full descriptions).
// A property is required only if it is required in every allOf member that
// declares it; within an anyOf/oneOf member it must additionally be declared
// and required in every variant.
func flattenAllOfProperties(schemaValue *openapi3.Schema, depth int, visited map[string]bool) []*Property {
	if depth > 10 {
		return nil
	}

	var (
		props []*Property
		seen  = map[string]int{} // property name -> index into props
	)
	// addProp keeps the first declaration of a property and narrows
	// required-ness on later declarations.
	addProp := func(prop *Property, required bool) {
		if prop == nil {
			return
		}
		if idx, ok := seen[prop.Name]; ok {
			if !required {
				props[idx].Required = false
			}
			return
		}
		prop.Required = required
		seen[prop.Name] = len(props)
		props = append(props, prop)
	}

	for _, member := range schemaValue.AllOf {
		memberValue := member.Value
		if memberValue == nil {
			continue
		}
		switch {
		case len(memberValue.Properties) > 0:
			for name, nestedRef := range memberValue.Properties {
				// OAS allows `required` beside `allOf`, applying to the
				// flattened object, not just each member's own required list.
				addProp(ParseProperty(name, nestedRef, depth+1, visited),
					slices.Contains(memberValue.Required, name) || slices.Contains(schemaValue.Required, name))
			}
		case len(memberValue.AllOf) > 0:
			for _, nested := range flattenAllOfProperties(memberValue, depth+1, visited) {
				addProp(nested, nested.Required)
			}
		case len(memberValue.AnyOf) > 0 || len(memberValue.OneOf) > 0:
			variants := memberValue.AnyOf
			if len(variants) == 0 {
				variants = memberValue.OneOf
			}
			parsed := make([][]*Property, 0, len(variants))
			for _, variantRef := range variants {
				if variantRef.Value == nil {
					continue
				}
				variant := ParseProperty("variant", variantRef, depth+1, visited)
				if len(variant.Properties) == 0 && len(variantRef.Value.AllOf) > 0 {
					variant.Properties = flattenAllOfProperties(variantRef.Value, depth+1, visited)
				}
				parsed = append(parsed, variant.Properties)
			}
			// A property is required only if declared and required in every
			// variant.
			declCount := map[string]int{}
			reqCount := map[string]int{}
			for _, variantProps := range parsed {
				for _, vp := range variantProps {
					declCount[vp.Name]++
					if vp.Required {
						reqCount[vp.Name]++
					}
				}
			}
			requiredByName := map[string]bool{}
			for name, count := range declCount {
				requiredByName[name] = count == len(parsed) && reqCount[name] == len(parsed)
			}
			for _, variantProps := range parsed {
				for _, vp := range variantProps {
					addProp(vp, requiredByName[vp.Name])
				}
			}
		}
	}

	sort.Slice(props, func(i, j int) bool {
		return props[i].Name < props[j].Name
	})
	return props
}

// minItems returns the minItems of a schema, or nil when it is 0.
func minItems(s *openapi3.Schema) *int64 {
	if s.MinItems == 0 {
		return nil
	}
	v := int64(s.MinItems)
	return &v
}

// maxItems returns the maxItems of a schema, or nil.
func maxItems(s *openapi3.Schema) *int64 {
	if s.MaxItems == nil {
		return nil
	}
	v := int64(*s.MaxItems)
	return &v
}
