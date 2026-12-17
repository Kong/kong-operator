package v1alpha1

import (
	"testing"

	"github.com/stretchr/testify/require"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
)

func TestEventGatewayObjectRefConversion(t *testing.T) {
	t.Parallel()

	nsRef := &commonv1alpha1.NamespacedRef{Name: "parent", Namespace: new("other")}
	for _, tc := range []struct {
		name string
		ref  EventGatewayObjectRef
		want commonv1alpha1.ObjectRef
	}{
		{
			name: "namespacedRef",
			ref:  EventGatewayObjectRef{Type: EventGatewayObjectRefTypeNamespacedRef, NamespacedRef: nsRef},
			want: commonv1alpha1.ObjectRef{Type: commonv1alpha1.ObjectRefTypeNamespacedRef, NamespacedRef: nsRef},
		},
		{
			name: "unset type defaults to namespacedRef",
			ref:  EventGatewayObjectRef{NamespacedRef: nsRef},
			want: commonv1alpha1.ObjectRef{Type: commonv1alpha1.ObjectRefTypeNamespacedRef, NamespacedRef: nsRef},
		},
		{
			name: "stored konnectID keeps its type",
			ref:  EventGatewayObjectRef{Type: "konnectID"},
			want: commonv1alpha1.ObjectRef{Type: commonv1alpha1.ObjectRefTypeKonnectID},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, tc.ref.ToObjectRef())
		})
	}

	t.Run("from ObjectRef", func(t *testing.T) {
		t.Parallel()
		require.Equal(t,
			EventGatewayObjectRef{Type: EventGatewayObjectRefTypeNamespacedRef, NamespacedRef: nsRef},
			EventGatewayObjectRefFromObjectRef(commonv1alpha1.ObjectRef{Type: commonv1alpha1.ObjectRefTypeNamespacedRef, NamespacedRef: nsRef}),
		)
		require.Equal(t,
			EventGatewayObjectRef{Type: "konnectID"},
			EventGatewayObjectRefFromObjectRef(commonv1alpha1.ObjectRef{Type: commonv1alpha1.ObjectRefTypeKonnectID, KonnectID: new("id")}),
		)
	})
}
