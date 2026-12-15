package configuration_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
)

// TestEventGatewayStoredKonnectIDParentRef covers an object stored with a
// konnectID parent reference while the field still accepted one: it can still
// be updated, e.g. its finalizer removed, as long as it keeps that reference.
// The API server ratchets the validation of the unchanged reference. It covers
// every kind whose parent reference accepted a stored konnectID: the policy
// chains never did.
//
// The API server can't store such an object with the installed CRD, so the
// test installs a copy of each CRD in a group of its own, first with the
// parent reference schema that accepted konnectID, creates the object, then
// installs the current schema. The copies don't change the CRDs the other
// tests use.
func TestEventGatewayStoredKonnectIDParentRef(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get())

	for _, tc := range []struct {
		kind string
		file string
		// object is a valid object of the kind, its parent reference replaced.
		object client.Object
		// refField is the JSON name of the parent reference in the spec.
		refField string
		// renamePath is a string field of the spec the update can change.
		renamePath []string
	}{
		{
			kind:       "EventGatewayVirtualCluster",
			file:       "configuration.konghq.com_eventgatewayvirtualclusters.yaml",
			object:     fromYAML[configurationv1alpha1.EventGatewayVirtualCluster](t, ns.Name, virtualClusterYAML),
			refField:   "eventGatewayBackendClusterRef",
			renamePath: []string{"spec", "apiSpec", "name"},
		},
		{
			kind:       "EventGatewayListenerPolicy",
			file:       "configuration.konghq.com_eventgatewaylistenerpolicies.yaml",
			object:     validListenerPolicy(ns.Name),
			refField:   "eventGatewayListenerRef",
			renamePath: []string{"spec", "apiSpec", "tlsServer", "name"},
		},
		{
			kind:       "EventGatewayVirtualClusterProducePolicy",
			file:       "configuration.konghq.com_eventgatewayvirtualclusterproducepolicies.yaml",
			object:     fromYAML[configurationv1alpha1.EventGatewayVirtualClusterProducePolicy](t, ns.Name, modifyHeadersPolicyYAML),
			refField:   "eventGatewayVirtualClusterRef",
			renamePath: []string{"spec", "apiSpec", "modifyHeaders", "name"},
		},
		{
			kind:       "EventGatewayVirtualClusterConsumePolicy",
			file:       "configuration.konghq.com_eventgatewayvirtualclusterconsumepolicies.yaml",
			object:     fromYAML[configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy](t, ns.Name, modifyHeadersPolicyYAML),
			refField:   "eventGatewayVirtualClusterRef",
			renamePath: []string{"spec", "apiSpec", "modifyHeaders", "name"},
		},
		{
			kind:       "EventGatewayVirtualClusterPolicy",
			file:       "configuration.konghq.com_eventgatewayvirtualclusterpolicies.yaml",
			object:     fromYAML[configurationv1alpha1.EventGatewayVirtualClusterPolicy](t, ns.Name, virtualClusterACLsPolicyYAML),
			refField:   "eventGatewayVirtualClusterRef",
			renamePath: []string{"spec", "apiSpec", "acls", "name"},
		},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			runStoredKonnectIDParentRef(t, cfg, ns.Name, tc.file, strings.ToLower(tc.kind), tc.object, tc.refField, tc.renamePath)
		})
	}
}

// runStoredKonnectIDParentRef runs TestEventGatewayStoredKonnectIDParentRef
// for one kind, on a copy of its CRD in an API group named after id.
func runStoredKonnectIDParentRef(
	t *testing.T,
	cfg *rest.Config,
	namespace, file, id string,
	valid client.Object,
	refField string,
	renamePath []string,
) {
	ctx := t.Context()
	const konnectID = "8ae65120-cdec-4310-84c1-4b19caf67967"
	unsupportedKonnectID := "spec." + refField + `.type: Unsupported value: "konnectID"`

	crd := installCRDCopyWithOlderSchema(t, cfg, file, id+".konnectid-ratcheting.test.konghq.com",
		acceptKonnectIDParentRef(refField))
	cl := crd.Client

	// The spec of valid, through JSON so the API types' own marshaling applies.
	raw, err := json.Marshal(valid)
	require.NoError(t, err)
	var validObj map[string]any
	require.NoError(t, json.Unmarshal(raw, &validObj))
	spec, ok := validObj["spec"].(map[string]any)
	require.True(t, ok, "the object has no spec")

	konnectIDRef := func(id string) map[string]any {
		return map[string]any{"type": "konnectID", "konnectID": id}
	}
	object := func(parentRef map[string]any) *unstructured.Unstructured {
		obj := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": crd.APIVersion,
			"kind":       crd.Kind,
			"metadata": map[string]any{
				"namespace":    namespace,
				"generateName": "stored-konnectid-",
			},
			"spec": runtime.DeepCopyJSON(spec),
		}}
		require.NoError(t, unstructured.SetNestedMap(obj.Object, parentRef, "spec", refField))
		return obj
	}

	// The CRD may take a moment to be served once established.
	stored := object(konnectIDRef(konnectID))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.NoError(c, cl.Create(ctx, stored))
	}, time.Minute, 100*time.Millisecond)
	// The object is stored without a status: the rule keeping the parent
	// reference of a Programmed entity must still evaluate on its updates.
	_, hasStatus, err := unstructured.NestedMap(stored.Object, "status")
	require.NoError(t, err)
	require.False(t, hasStatus)

	// Install the current schema, and wait for the API server to enforce it.
	crd.AddRules(t)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		probe := object(konnectIDRef(konnectID))
		err := cl.Create(ctx, probe)
		if err == nil {
			assert.NoError(c, cl.Delete(ctx, probe))
			assert.Fail(c, "a konnectID parent reference is still accepted")
			return
		}
		assert.True(c, apierrors.IsInvalid(err), "expected an admission validation error, got %v", err)
		assert.ErrorContains(c, err, unsupportedKonnectID)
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

	// The steps depend on each other, so they run in order.
	require.True(t, t.Run("a finalizer can be added and removed", func(t *testing.T) {
		require.NoError(t, update(func(obj *unstructured.Unstructured) {
			obj.SetFinalizers([]string{"test.konghq.com/finalizer"})
		}))
		require.NoError(t, update(func(obj *unstructured.Unstructured) {
			obj.SetFinalizers(nil)
		}))
	}))
	require.True(t, t.Run("the rest of the spec can change", func(t *testing.T) {
		require.NoError(t, update(func(obj *unstructured.Unstructured) {
			require.NoError(t, unstructured.SetNestedField(obj.Object, "renamed", renamePath...))
		}))
	}))
	require.True(t, t.Run("the reference can be moved to namespacedRef", func(t *testing.T) {
		require.NoError(t, update(func(obj *unstructured.Unstructured) {
			require.NoError(t, unstructured.SetNestedMap(obj.Object, map[string]any{
				"type":          "namespacedRef",
				"namespacedRef": map[string]any{"name": "parent"},
			}, "spec", refField))
		}))
	}))
	t.Run("once moved, it can't go back to a konnectID", func(t *testing.T) {
		err := update(func(obj *unstructured.Unstructured) {
			require.NoError(t, unstructured.SetNestedMap(obj.Object, konnectIDRef(konnectID), "spec", refField))
		})
		require.True(t, apierrors.IsInvalid(err), "expected an admission validation error, got %v", err)
		require.ErrorContains(t, err, unsupportedKonnectID)
	})
}

// acceptKonnectIDParentRef returns the change of a CRD schema that gives the
// parent reference field of the spec the schema it had while it accepted a
// konnectID reference: the type enum and the konnectID field of
// commonv1alpha1.ObjectRef, and an optional namespacedRef.
func acceptKonnectIDParentRef(field string) func(*testing.T, *apiextensionsv1.JSONSchemaProps) {
	return func(t *testing.T, schema *apiextensionsv1.JSONSchemaProps) {
		t.Helper()
		spec, ok := schema.Properties["spec"]
		require.True(t, ok, "the schema has no spec")
		ref, ok := spec.Properties[field]
		require.True(t, ok, "the spec has no %s", field)
		refType, ok := ref.Properties["type"]
		require.True(t, ok, "%s has no type", field)
		refType.Enum = append(refType.Enum, apiextensionsv1.JSON{Raw: []byte(`"konnectID"`)})
		ref.Properties["type"] = refType
		ref.Properties["konnectID"] = apiextensionsv1.JSONSchemaProps{Type: "string", MaxLength: new(int64(36))}
		ref.Required = slices.DeleteFunc(ref.Required, func(name string) bool { return name == "namespacedRef" })
		spec.Properties[field] = ref
		schema.Properties["spec"] = spec
	}
}
