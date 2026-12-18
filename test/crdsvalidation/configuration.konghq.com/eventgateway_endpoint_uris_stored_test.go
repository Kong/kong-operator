package configuration_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
)

// TestEventGatewayStoredNonURLEndpoint covers a schema registry stored with
// an endpoint that isn't an http or https URL, before the CRD required one:
// it can still be updated, e.g. its finalizer removed, as long as it keeps
// that endpoint.
//
// The API server can't store such an object with the installed CRD, so the
// test installs a copy of the EventGatewaySchemaRegistry CRD in a group of its
// own, first without the format and pattern of the endpoint, creates the
// object, then adds them back. The copy doesn't change the CRD the other
// tests use.
func TestEventGatewayStoredNonURLEndpoint(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get())

	const (
		group    = "endpoint-ratcheting.test.konghq.com"
		endpoint = "schema-registry:8081"
		// The format refuses some values first, the pattern the others.
		refused = `spec.apiSpec.confluent.config.endpoint in body (should match|must be of type uri)`
	)
	endpointPath := []string{"spec", "apiSpec", "confluent", "config", "endpoint"}

	crd := installCRDCopyWithout(t, cfg, "configuration.konghq.com_eventgatewayschemaregistries.yaml", group,
		endpointPath,
		func(schema *apiextensionsv1.JSONSchemaProps) bool {
			removed := schema.Pattern != "" || schema.Format != ""
			schema.Pattern, schema.Format = "", ""
			return removed
		})
	cl := crd.Client

	registry := func(endpoint string) *unstructured.Unstructured {
		obj := &unstructured.Unstructured{}
		require.NoError(t, yaml.Unmarshal([]byte(eventGatewayNameBases["schemaRegistry"]), &obj.Object))
		obj.SetAPIVersion(crd.APIVersion)
		obj.SetKind(crd.Kind)
		obj.SetNamespace(ns.Name)
		obj.SetGenerateName("stored-endpoint-")
		require.NoError(t, unstructured.SetNestedField(obj.Object, endpoint, endpointPath...))
		return obj
	}

	// The CRD may take a moment to be served once established.
	stored := registry(endpoint)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.NoError(c, cl.Create(ctx, stored))
	}, time.Minute, 100*time.Millisecond)

	// Add the format and pattern back, and wait for the API server to enforce
	// them.
	crd.AddRules(t)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		probe := registry(endpoint)
		err := cl.Create(ctx, probe)
		if err == nil {
			assert.NoError(c, cl.Delete(ctx, probe))
			assert.Fail(c, "an endpoint that isn't a URL is still accepted")
			return
		}
		assert.True(c, apierrors.IsInvalid(err), "expected an admission validation error, got %v", err)
		assert.Regexp(c, refused, err.Error())
	}, time.Minute, 100*time.Millisecond)

	// update applies change to the latest stored object.
	update := func(change func(*unstructured.Unstructured)) error {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(stored.GroupVersionKind())
		if err := cl.Get(ctx, client.ObjectKeyFromObject(stored), obj); err != nil {
			return err
		}
		change(obj)
		return cl.Update(ctx, obj)
	}

	t.Run("a label and a finalizer can be added and removed", func(t *testing.T) {
		require.NoError(t, update(func(obj *unstructured.Unstructured) {
			obj.SetLabels(map[string]string{"team": "a"})
			obj.SetFinalizers([]string{"test.konghq.com/finalizer"})
		}))
		require.NoError(t, update(func(obj *unstructured.Unstructured) {
			obj.SetLabels(nil)
			obj.SetFinalizers(nil)
		}))
	})
	t.Run("the rest of the spec can change", func(t *testing.T) {
		require.NoError(t, update(func(obj *unstructured.Unstructured) {
			require.NoError(t, unstructured.SetNestedField(obj.Object, "renamed", "spec", "apiSpec", "confluent", "name"))
		}))
	})
	t.Run("the endpoint can't change to another value that isn't a URL", func(t *testing.T) {
		err := update(func(obj *unstructured.Unstructured) {
			require.NoError(t, unstructured.SetNestedField(obj.Object, "other-registry:8081", endpointPath...))
		})
		require.True(t, apierrors.IsInvalid(err), "expected an admission validation error, got %v", err)
		assert.Regexp(t, refused, err.Error())
	})
	t.Run("the endpoint can change to a URL", func(t *testing.T) {
		require.NoError(t, update(func(obj *unstructured.Unstructured) {
			require.NoError(t, unstructured.SetNestedField(obj.Object, "http://schema-registry:8081", endpointPath...))
		}))
	})
}
