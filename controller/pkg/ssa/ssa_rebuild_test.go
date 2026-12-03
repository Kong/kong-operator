/*
Copyright 2026 Kong, Inc.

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

package ssa

import (
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/managedfields"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/structured-merge-diff/v6/typed"

	"github.com/kong/kong-operator/v2/controller/pkg/op"
	managerscheme "github.com/kong/kong-operator/v2/modules/manager/scheme"
)

// rebuildOnConvert is the converter of a TypeConverterProvider that is rebuilt
// as soon as it converts an object, as when a CRD event makes the CRD schema
// controller rebuild the provider between the two conversions of a comparison.
// The rebuilt converter has a schema object of its own, and structured-merge-diff
// refuses to compare or merge values built from different schema objects.
type rebuildOnConvert struct {
	managedfields.TypeConverter

	provider *TypeConverterProvider
	rebuilt  managedfields.TypeConverter
}

func (c *rebuildOnConvert) ObjectToTyped(obj runtime.Object, opts ...typed.ValidationOptions) (*typed.TypedValue, error) {
	c.provider.current.Store(&c.rebuilt)
	return c.TypeConverter.ObjectToTyped(obj, opts...)
}

// newProviderRebuiltOnConvert returns a TypeConverterProvider whose converter
// is rebuilt after its first conversion.
func newProviderRebuiltOnConvert() *TypeConverterProvider {
	p := &TypeConverterProvider{}
	var tc managedfields.TypeConverter = &rebuildOnConvert{
		TypeConverter: newRealSchemaTypeConverter(),
		provider:      p,
		rebuilt:       buildRealSchemaTypeConverter(),
	}
	p.current.Store(&tc)
	return p
}

func TestRebuildDuringComparison(t *testing.T) {
	scheme := managerscheme.Get()

	t.Run("ApplyIfChanged", func(t *testing.T) {
		cl := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(kongServiceWithHost("old.example.com")).
			Build()

		res, err := ApplyIfChanged(t.Context(), logr.Discard(), cl, newProviderRebuiltOnConvert(), kongServiceWithHost("new.example.com"), testFieldManager)
		require.NoError(t, err)
		assert.Equal(t, op.Updated, res)
	})

	t.Run("ApplyStatusIfChanged", func(t *testing.T) {
		existing := kongServiceWithCondition(metav1.ConditionFalse)
		cl := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(existing).
			WithStatusSubresource(existing).
			Build()

		res, err := ApplyStatusIfChanged(t.Context(), logr.Discard(), cl, newProviderRebuiltOnConvert(), kongServiceWithCondition(metav1.ConditionTrue), testFieldManager)
		require.NoError(t, err)
		assert.Equal(t, op.Updated, res)
	})

	t.Run("MergeObjects", func(t *testing.T) {
		merged, err := MergeObjects(newProviderRebuiltOnConvert(), kongServiceWithHost("old.example.com"), kongServiceWithHost("new.example.com"))
		require.NoError(t, err)

		host, found, err := unstructured.NestedString(merged.Object, "spec", "host")
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, "new.example.com", host)
	})
}
