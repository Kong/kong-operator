package main

import (
	"bytes"
	"encoding/json"
	"testing"

	apiext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func allOf(entries ...apiext.JSONSchemaProps) *apiext.JSONSchemaProps {
	return &apiext.JSONSchemaProps{AllOf: entries}
}

func minLengthSchema(i int64) apiext.JSONSchemaProps {
	return apiext.JSONSchemaProps{MinLength: new(i)}
}

func TestSimplifyAllOf(t *testing.T) {
	tests := []struct {
		name     string
		in       *apiext.JSONSchemaProps
		expected *apiext.JSONSchemaProps
	}{
		{
			name: "duplicate allOf entries are removed and the single remaining entry is hoisted",
			in: &apiext.JSONSchemaProps{
				MaxLength: new(int64(253)),
				AllOf: []apiext.JSONSchemaProps{
					minLengthSchema(1),
					minLengthSchema(1),
				},
			},
			expected: &apiext.JSONSchemaProps{
				MaxLength: new(int64(253)),
				MinLength: new(int64(1)),
			},
		},
		{
			name:     "single allOf entry that the parent does not conflict with is hoisted",
			in:       allOf(minLengthSchema(1)),
			expected: &apiext.JSONSchemaProps{MinLength: new(int64(1))},
		},
		{
			name: "conflicting single allOf entry is kept",
			in: &apiext.JSONSchemaProps{
				MinLength: new(int64(2)),
				AllOf:     []apiext.JSONSchemaProps{minLengthSchema(1)},
			},
			expected: &apiext.JSONSchemaProps{
				MinLength: new(int64(2)),
				AllOf:     []apiext.JSONSchemaProps{minLengthSchema(1)},
			},
		},
		{
			name: "multiple distinct allOf entries are kept",
			in: &apiext.JSONSchemaProps{
				AllOf: []apiext.JSONSchemaProps{
					minLengthSchema(1),
					minLengthSchema(3),
				},
			},
			expected: &apiext.JSONSchemaProps{
				AllOf: []apiext.JSONSchemaProps{
					minLengthSchema(1),
					minLengthSchema(3),
				},
			},
		},
		{
			name: "duplicate anyOf entries are removed but not hoisted",
			in: &apiext.JSONSchemaProps{
				AnyOf: []apiext.JSONSchemaProps{
					minLengthSchema(1),
					minLengthSchema(1),
				},
			},
			expected: &apiext.JSONSchemaProps{
				AnyOf: []apiext.JSONSchemaProps{minLengthSchema(1)},
			},
		},
		{
			name: "hoisting recurses into the merged schema's nested properties",
			in: &apiext.JSONSchemaProps{
				Properties: map[string]apiext.JSONSchemaProps{
					"kind": {
						AllOf: []apiext.JSONSchemaProps{
							minLengthSchema(1),
							minLengthSchema(1),
						},
					},
				},
				AllOf: []apiext.JSONSchemaProps{minLengthSchema(3)},
			},
			expected: &apiext.JSONSchemaProps{
				MinLength: new(int64(3)),
				Properties: map[string]apiext.JSONSchemaProps{
					"kind": minLengthSchema(1),
				},
			},
		},
		{
			name: "nested schemas are simplified",
			in: &apiext.JSONSchemaProps{
				Properties: map[string]apiext.JSONSchemaProps{
					"name": {
						AllOf: []apiext.JSONSchemaProps{
							minLengthSchema(1),
							minLengthSchema(1),
						},
					},
				},
			},
			expected: &apiext.JSONSchemaProps{
				Properties: map[string]apiext.JSONSchemaProps{
					"name": minLengthSchema(1),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := simplifyAllOf(tt.in); err != nil {
				t.Fatalf("simplifyAllOf() error = %v", err)
			}

			// The hoisting path round-trips the schema through JSON, which
			// turns nil slices into empty ones (and vice versa). Compare the
			// canonical JSON instead of the structs directly.
			got, err := json.Marshal(tt.in)
			if err != nil {
				t.Fatalf("failed to marshal actual schema: %v", err)
			}

			want, err := json.Marshal(tt.expected)
			if err != nil {
				t.Fatalf("failed to marshal expected schema: %v", err)
			}

			if !bytes.Equal(got, want) {
				t.Fatalf("simplifyAllOf() = %s, want %s", got, want)
			}
		})
	}
}

func TestIntOrStringItemsPattern(t *testing.T) {
	const pattern = "^[1-9][0-9]*$"
	ref := "#/definitions/IntOrString"
	tests := []struct {
		name    string
		schema  apiext.JSONSchemaProps
		wantErr bool
	}{
		{
			name:   "items of integers or strings",
			schema: apiext.JSONSchemaProps{Type: "array", Items: &apiext.JSONSchemaPropsOrArray{Schema: &apiext.JSONSchemaProps{XIntOrString: true}}},
		},
		{
			name:   "items still referencing their type",
			schema: apiext.JSONSchemaProps{Type: "array", Items: &apiext.JSONSchemaPropsOrArray{Schema: &apiext.JSONSchemaProps{Ref: &ref}}},
		},
		{
			name:    "not an array",
			schema:  apiext.JSONSchemaProps{Type: "string"},
			wantErr: true,
		},
		{
			name:    "an array without items",
			schema:  apiext.JSONSchemaProps{Type: "array"},
			wantErr: true,
		},
		{
			name:    "items of strings",
			schema:  apiext.JSONSchemaProps{Type: "array", Items: &apiext.JSONSchemaPropsOrArray{Schema: &apiext.JSONSchemaProps{Type: "string"}}},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			schema := tc.schema
			err := IntOrStringItemsPattern(pattern).ApplyToSchema(nil, &schema)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				if schema.Items != nil && schema.Items.Schema != nil && schema.Items.Schema.Pattern != "" {
					t.Fatalf("pattern set on an error: %q", schema.Items.Schema.Pattern)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
			if got := schema.Items.Schema.Pattern; got != pattern {
				t.Fatalf("pattern = %q, want %q", got, pattern)
			}
		})
	}
}
