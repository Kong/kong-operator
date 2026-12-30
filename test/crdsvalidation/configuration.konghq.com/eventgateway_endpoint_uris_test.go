package configuration_test

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
)

// TestEventGatewayEndpointURIs sends raw JSON, as kubectl does.
func TestEventGatewayEndpointURIs(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get())
	cl, err := client.New(cfg, client.Options{Scheme: scheme.Get()})
	require.NoError(t, err)

	schemaRegistryEndpoint := []string{"apiSpec", "confluent", "config", "endpoint"}
	jwksAuthentication := func(endpoint string) []any {
		return []any{map[string]any{
			"type":        "oauthBearer",
			"oauthBearer": map[string]any{"mediation": "terminate", "jwks": map[string]any{"endpoint": endpoint}},
		}}
	}
	type testCase struct {
		name  string
		base  string
		path  []string
		value any
		// wantErr is a regexp the error must match.
		wantErr string
	}
	// httpURLPattern is the pattern of the CRDs: an http or https URL with a
	// host, after the user info if any.
	const httpURLPattern = `^[Hh][Tt][Tt][Pp][Ss]?://([^/?#@]+@)?[^/?#@:\s][^/?#@\s]*([/?#].*)?$`
	var tests []testCase
	for _, e := range []struct {
		endpoint string
		valid    bool
	}{
		{endpoint: "http://registry.kafka.svc:8081/apis", valid: true},
		{endpoint: "https://registry.example.com", valid: true},
		{endpoint: "HTTPS://registry.example.com:8443/", valid: true},
		{endpoint: "https://10.0.0.1:8081", valid: true},
		{endpoint: "https://[::1]:8081/jwks", valid: true},
		{endpoint: "https://user:password@registry.example.com:8081/apis", valid: true},
		{endpoint: "https://registry.example.com/apis?version=1#top", valid: true},
		{endpoint: "registry.example.com/apis"},
		{endpoint: "registry.example.com:8081"},
		{endpoint: "localhost:8081"},
		{endpoint: "registry.kafka.svc:8081/apis"},
		{endpoint: "/apis"},
		{endpoint: "http://"},
		{endpoint: "http://:8081/apis"},
		{endpoint: "ftp://registry.example.com"},
		{endpoint: "https://@"},
		{endpoint: "https://user@"},
		{endpoint: "https://user@:8081"},
	} {
		srErr, jwksErr := "", ""
		if !e.valid {
			// A pattern refuses another scheme or a missing host, the uri
			// format the rest.
			refused := ` in body (should match '` + regexp.QuoteMeta(httpURLPattern) + `'|must be of type uri)`
			srErr = `spec\.apiSpec\.confluent\.config\.endpoint` + refused
			jwksErr = `spec\.apiSpec\.authentication\[0\]\.oauthBearer\.jwks\.endpoint` + refused
		}
		tests = append(tests,
			testCase{name: "schema registry endpoint " + e.endpoint, base: "schemaRegistry", path: schemaRegistryEndpoint, value: e.endpoint, wantErr: srErr},
			testCase{name: "JWKS endpoint " + e.endpoint, base: "virtualCluster", path: []string{"apiSpec", "authentication"}, value: jwksAuthentication(e.endpoint), wantErr: jwksErr},
		)
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			manifest, ok := eventGatewayNameBases[tc.base]
			if !ok {
				manifest = eventGatewayArrayBases[tc.base]
			}
			require.NotEmpty(t, manifest, tc.base)
			obj := &unstructured.Unstructured{}
			require.NoError(t, yaml.Unmarshal([]byte(manifest), &obj.Object))
			obj.SetAPIVersion("configuration.konghq.com/v1alpha1")
			obj.SetNamespace(ns.Name)
			obj.SetGenerateName("endpoint-")
			require.NoError(t, unstructured.SetNestedField(obj.Object, tc.value, append([]string{"spec"}, tc.path...)...))
			err := cl.Create(ctx, obj, client.DryRunAll)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Regexp(t, tc.wantErr, err.Error())
		})
	}
}
