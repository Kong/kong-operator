package kubernetes

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestImageVolumesSupported(t *testing.T) {
	testCases := []struct {
		name              string
		create            func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error
		expectedSupported bool
		expectedErr       string
	}{
		{
			name:              "API server keeps the image volume",
			expectedSupported: true,
		},
		{
			name: "API server drops the image volume",
			create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				dropImageVolumes(obj)
				return c.Create(ctx, obj, opts...)
			},
			expectedSupported: false,
		},
		{
			name: "API server rejects the Deployment",
			create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
				return apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, "", errors.New("denied"))
			},
			expectedErr: "failed to create a Deployment with an image volume as a dry run",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cl := fakectrlruntimeclient.NewClientBuilder().
				WithScheme(clientgoscheme.Scheme).
				WithInterceptorFuncs(interceptor.Funcs{Create: tc.create}).
				Build()

			supported, err := ImageVolumesSupported(t.Context(), cl, "test", "kong:3.9")
			if tc.expectedErr != "" {
				require.ErrorContains(t, err, tc.expectedErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.expectedSupported, supported)

			// The check is a dry run: it leaves nothing behind.
			var deployments appsv1.DeploymentList
			require.NoError(t, cl.List(t.Context(), &deployments))
			require.Empty(t, deployments.Items)
		})
	}
}

// dropImageVolumes does what the API server does to a Deployment when the ImageVolume feature gate is off.
func dropImageVolumes(obj client.Object) {
	deployment, ok := obj.(*appsv1.Deployment)
	if !ok {
		return
	}
	spec := &deployment.Spec.Template.Spec
	var dropped []string
	spec.Volumes = slices.DeleteFunc(spec.Volumes, func(v corev1.Volume) bool {
		if v.Image != nil {
			dropped = append(dropped, v.Name)
			return true
		}
		return false
	})
	for i := range spec.Containers {
		spec.Containers[i].VolumeMounts = slices.DeleteFunc(spec.Containers[i].VolumeMounts, func(m corev1.VolumeMount) bool {
			return slices.Contains(dropped, m.Name)
		})
	}
}
