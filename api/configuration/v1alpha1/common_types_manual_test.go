package v1alpha1

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFlattenSDKUnionsUnder_OnlyListedPaths covers the root-union variant
// prefix, array descent ("[]") and the member wildcard ("{}"): only the
// listed unions are flattened. A tool named "headers" has the shape the old
// union heuristic rewrote (a string value naming a sibling key), but it isn't
// a union, so it is left as is.
func TestFlattenSDKUnionsUnder_OnlyListedPaths(t *testing.T) {
	fields := []sdkOpsUnionFlattenField{
		{Path: []string{"conversion-listener", "tools", "[]", "auth"}, Discriminator: "type"},
		{Path: []string{"conversion-listener", "tools", "[]", "auth", "{}", "port"}, Discriminator: "type"},
		{Path: []string{"listener", "tools", "[]", "headers"}, Discriminator: "type"},
	}
	in := map[string]any{
		"tools": []any{
			map[string]any{
				"name":    "headers",
				"headers": map[string]any{"x-a": "1"},
				"auth": map[string]any{
					"type": "basic",
					"basic": map[string]any{
						"username": "u",
						"port":     map[string]any{"type": "integer", "integer": float64(6379)},
					},
				},
			},
		},
	}

	out, ok := flattenSDKUnionsUnder(in, fields, "conversion-listener").(map[string]any)
	require.True(t, ok)

	assert.Equal(t, map[string]any{
		"tools": []any{
			map[string]any{
				"name":    "headers",
				"headers": map[string]any{"x-a": "1"},
				"auth": map[string]any{
					"type":     "basic",
					"username": "u",
					"port":     float64(6379),
				},
			},
		},
	}, out)
}

// TestFlattenSensitiveDataExcept_FreeformScoping covers the freeform scoping
// of the sensitive-data collapse: a sensitive free-form leaf gets its own
// DataSource wrapper unwrapped, a non-sensitive free-form leaf keeps
// wrapper-shaped user data verbatim, and non-freeform subtrees keep the
// generic collapse.
func TestFlattenSensitiveDataExcept_FreeformScoping(t *testing.T) {
	fields := []sdkOpsFreeformKeyField{
		{Path: []string{"config"}, Sensitive: true},
		{Path: []string{"labels"}},
	}
	in := map[string]any{
		"config": map[string]any{
			"type":  "inline",
			"value": map[string]any{"a": 1},
		},
		"labels": map[string]any{"type": "inline", "value": "foo"},
		// Not a freeform path: the generic collapse still applies.
		"other": map[string]any{"type": "inline", "value": "z"},
		// An unresolved secretRef (no "value" key) stays unchanged.
		"ref": map[string]any{"type": "secretRef", "secretRef": map[string]any{"name": "s"}},
	}

	out, ok := flattenSensitiveDataExcept(in, fields).(map[string]any)
	assert.True(t, ok)

	assert.Equal(t, map[string]any{"a": 1}, out["config"])
	assert.Equal(t, map[string]any{"type": "inline", "value": "foo"}, out["labels"])
	assert.Equal(t, "z", out["other"])
	assert.Equal(t, map[string]any{"type": "secretRef", "secretRef": map[string]any{"name": "s"}}, out["ref"])
}
