package configuration_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
)

// TestEventGatewayCELChecks sends raw JSON, as kubectl does.
func TestEventGatewayCELChecks(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get())
	cl, err := client.New(cfg, client.Options{Scheme: scheme.Get()})
	require.NoError(t, err)

	fromBase := func(t *testing.T, base string) *unstructured.Unstructured {
		t.Helper()
		obj := &unstructured.Unstructured{}
		require.NoError(t, yaml.Unmarshal([]byte(base), &obj.Object))
		obj.SetAPIVersion("configuration.konghq.com/v1alpha1")
		obj.SetNamespace(ns.Name)
		obj.SetGenerateName("cel-")
		return obj
	}

	t.Run("static key inline value", func(t *testing.T) {
		const keyMessage = "an inline value must be a 256-bit key"
		b64 := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
		tests := []struct {
			name    string
			value   string
			wantErr bool
		}{
			{name: "base64 of 32 bytes", value: b64},
			{name: "base64 of 32 bytes with + and /", value: base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\xfb\xff", 16)))},
			{name: "base64 of 32 bytes with line breaks", value: b64[:20] + "\r\n" + b64[20:] + "\n"},
			{name: "32 bytes that aren't base64", value: strings.Repeat("!", 32)},
			{name: "31 bytes and a line break that aren't base64", value: strings.Repeat("!", 31) + "\n"},
			{name: "32 bytes of two-byte characters", value: strings.Repeat("é", 16)},
			{name: "base64 of 5 bytes", value: "aGVsbG8=", wantErr: true},
			{name: "base64 of 48 bytes", value: base64.StdEncoding.EncodeToString(make([]byte, 48)), wantErr: true},
			{name: "base64 of 32 bytes, unpadded", value: strings.TrimRight(b64, "="), wantErr: true},
			{name: "base64url of 32 bytes", value: base64.URLEncoding.EncodeToString([]byte(strings.Repeat("\xfb\xff", 16))), wantErr: true},
			{name: "base64 of 32 bytes with a space", value: b64 + " ", wantErr: true},
			{name: "hex of 32 bytes", value: strings.Repeat("ab", 32), wantErr: true},
			{name: "32 characters that are base64 of 24 bytes", value: strings.Repeat("a", 32), wantErr: true},
			{name: "31 bytes that aren't base64", value: strings.Repeat("!", 31), wantErr: true},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				obj := fromBase(t, `
kind: EventGatewayStaticKey
spec:
  parentRef: {group: eventgateway.konghq.com, kind: OnPremEventGateway, name: gw}
  apiSpec:
    name: key
    value: {type: inline}
`)
				require.NoError(t, unstructured.SetNestedField(obj.Object, tc.value, "spec", "apiSpec", "value", "value"))
				err := cl.Create(ctx, obj, client.DryRunAll)
				if !tc.wantErr {
					require.NoError(t, err)
					return
				}
				require.Error(t, err)
				assert.Contains(t, err.Error(), keyMessage)
			})
		}

		t.Run("a value from a Secret is admitted", func(t *testing.T) {
			obj := fromBase(t, `
kind: EventGatewayStaticKey
spec:
  parentRef: {group: eventgateway.konghq.com, kind: OnPremEventGateway, name: gw}
  apiSpec:
    name: key
    value: {type: secretRef, secretRef: {name: key, key: key}}
`)
			require.NoError(t, cl.Create(ctx, obj, client.DryRunAll))
		})
	})

	t.Run("listener addresses", func(t *testing.T) {
		const addressMessage = "0.0.0.0 or :: must be the only address"
		tests := []struct {
			name      string
			addresses []any
			wantErr   bool
		}{
			{name: "0.0.0.0 alone", addresses: []any{"0.0.0.0"}},
			{name: ":: alone", addresses: []any{"::"}},
			{name: "other addresses", addresses: []any{"127.0.0.1", "10.0.0.1", "localhost"}},
			{name: "0.0.0.0 and another address", addresses: []any{"0.0.0.0", "127.0.0.1"}, wantErr: true},
			{name: "another address and ::", addresses: []any{"127.0.0.1", "::"}, wantErr: true},
			{name: "0.0.0.0 and ::", addresses: []any{"0.0.0.0", "::"}, wantErr: true},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				obj := fromBase(t, eventGatewayArrayBases["listener"])
				require.NoError(t, unstructured.SetNestedSlice(obj.Object, tc.addresses, "spec", "apiSpec", "addresses"))
				err := cl.Create(ctx, obj, client.DryRunAll)
				if !tc.wantErr {
					require.NoError(t, err)
					return
				}
				require.Error(t, err)
				assert.Contains(t, err.Error(), addressMessage)
			})
		}
	})

	t.Run("policy type", func(t *testing.T) {
		const typeMessage = "spec.apiSpec.type is immutable once the policy has been created in Konnect"
		modifyHeaders := map[string]any{
			"type": "modifyHeaders",
			"modifyHeaders": map[string]any{
				"name":   "headers",
				"config": map[string]any{"actions": []any{map[string]any{"op": "set", "set": map[string]any{"key": "k", "value": "v"}}}},
			},
		}
		tests := []struct {
			name  string
			base  string
			other map[string]any
		}{
			{name: "listener policy", base: "tlsListenerPolicy", other: map[string]any{
				"type": "forwardToVirtualCluster",
				"forwardToVirtualCluster": map[string]any{
					"name":   "forward",
					"config": map[string]any{"type": "portMapping", "portMapping": map[string]any{"advertisedHost": "localhost", "destination": map[string]any{"name": "vcluster"}}},
				},
			}},
			{name: "virtual cluster policy", base: "aclPolicy", other: map[string]any{
				"type": "requestRuleValidator",
				"requestRuleValidator": map[string]any{
					"name": "rules",
					"config": map[string]any{"requests": []any{map[string]any{
						"type":         "createTopics",
						"createTopics": map[string]any{"rules": []any{map[string]any{"action": "reject", "description": "d", "rule": "{{ true }}"}}},
					}}},
				},
			}},
			{name: "produce policy", base: "encryptPolicy", other: modifyHeaders},
			{name: "consume policy", base: "decryptPolicy", other: modifyHeaders},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				// create creates the policy, with the Konnect id when inKonnect,
				// and returns it with its apiSpec replaced by other.
				create := func(t *testing.T, inKonnect bool) *unstructured.Unstructured {
					t.Helper()
					obj := fromBase(t, eventGatewayArrayBases[tc.base])
					require.NoError(t, cl.Create(ctx, obj))
					t.Cleanup(func() { _ = cl.Delete(ctx, obj) })
					if inKonnect {
						require.NoError(t, unstructured.SetNestedField(obj.Object, "12345678-1234-1234-1234-123456789012", "status", "id"))
						require.NoError(t, cl.Status().Update(ctx, obj))
					}
					require.NoError(t, unstructured.SetNestedField(obj.Object, tc.other, "spec", "apiSpec"))
					return obj
				}

				t.Run("changed before it is created in Konnect", func(t *testing.T) {
					require.NoError(t, cl.Update(ctx, create(t, false)))
				})
				t.Run("changed once it is created in Konnect", func(t *testing.T) {
					err := cl.Update(ctx, create(t, true))
					require.Error(t, err)
					assert.Contains(t, err.Error(), typeMessage)
				})
				t.Run("other changes, the spec included, once it is created in Konnect", func(t *testing.T) {
					obj := fromBase(t, eventGatewayArrayBases[tc.base])
					require.NoError(t, cl.Create(ctx, obj))
					t.Cleanup(func() { _ = cl.Delete(ctx, obj) })
					require.NoError(t, unstructured.SetNestedField(obj.Object, "12345678-1234-1234-1234-123456789012", "status", "id"))
					require.NoError(t, cl.Status().Update(ctx, obj))
					obj.SetLabels(map[string]string{"changed": "true"})
					require.NoError(t, cl.Update(ctx, obj))
					// A change of the spec that keeps the type.
					typ, _, err := unstructured.NestedString(obj.Object, "spec", "apiSpec", "type")
					require.NoError(t, err)
					require.NoError(t, unstructured.SetNestedField(obj.Object, "renamed", "spec", "apiSpec", typ, "name"))
					require.NoError(t, cl.Update(ctx, obj))
				})
			})
		}
	})
}
