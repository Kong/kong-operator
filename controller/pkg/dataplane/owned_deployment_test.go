package dataplane

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	unstructured "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/managedfields"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	aigatewayv1alpha1 "github.com/kong/kong-operator/v2/api/aigateway/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/marketplace"
	managerscheme "github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
)

// -----------------------------------------------------------------
// resolveImage
// -----------------------------------------------------------------

func Test_ResolveImage(t *testing.T) {
	const defaultImg = "kong/aigw:default"

	specAigwdp := func(image string) *aigatewayv1alpha1.AIGatewayDataPlane {
		return &aigatewayv1alpha1.AIGatewayDataPlane{
			Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{
				Deployment: &aigatewayv1alpha1.DeploymentOptions{
					PodTemplateSpec: &corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{Name: consts.AIGatewayDataPlaneContainerName, Image: image},
							},
						},
					},
				},
			},
		}
	}

	tests := []struct {
		name      string
		aigwdp    *aigatewayv1alpha1.AIGatewayDataPlane
		envImage  string
		wantImage string
	}{
		{
			name:      "spec image used when set",
			aigwdp:    specAigwdp("custom/aigw:latest"),
			wantImage: "custom/aigw:latest",
		},
		{
			name:      "spec image takes priority over env var",
			aigwdp:    specAigwdp("spec/aigw:spec"),
			envImage:  "env/aigw:env",
			wantImage: "spec/aigw:spec",
		},
		{
			name:      "env var used when spec image absent",
			aigwdp:    &aigatewayv1alpha1.AIGatewayDataPlane{},
			envImage:  "env/aigw:env",
			wantImage: "env/aigw:env",
		},
		{
			name:      "falls back to default image",
			aigwdp:    &aigatewayv1alpha1.AIGatewayDataPlane{},
			wantImage: defaultImg,
		},
		{
			name:      "default when spec deployment is nil",
			aigwdp:    &aigatewayv1alpha1.AIGatewayDataPlane{Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{Deployment: nil}},
			wantImage: defaultImg,
		},
		{
			name: "default when PodTemplateSpec is nil",
			aigwdp: &aigatewayv1alpha1.AIGatewayDataPlane{
				Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{
					Deployment: &aigatewayv1alpha1.DeploymentOptions{PodTemplateSpec: nil},
				},
			},
			wantImage: defaultImg,
		},
		{
			name:      "default when aigw container image is empty",
			aigwdp:    specAigwdp(""),
			wantImage: defaultImg,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.envImage != "" {
				t.Setenv(consts.RelatedImageAIGatewayDataPlaneEnvVar, tc.envImage)
			}
			assert.Equal(t, tc.wantImage, ResolveImage(tc.aigwdp, deploymentConfigWithDefaultImage(defaultImg)))
		})
	}
}

// infoCountSink is a minimal logr.LogSink that counts Info() calls.

// -----------------------------------------------------------------
// addAnnotationsForAIGatewayDataPlaneDeployment / addLabelsForAIGatewayDataPlaneDeployment
// -----------------------------------------------------------------

func Test_addAnnotationsForDataPlaneDeployment(t *testing.T) {
	testCases := []struct {
		name                string
		existingAnnotations map[string]string
		specAnnotations     map[string]string
		expectedAnnotations map[string]string
		expectedInfoCount   int
	}{
		{
			name:                "no-op when AIGatewayDataPlane has no deployment annotations",
			existingAnnotations: map[string]string{"existing": "val"},
			expectedAnnotations: map[string]string{"existing": "val"},
		},
		{
			name:                "new keys merged, conflicting keys overridden",
			existingAnnotations: map[string]string{"existing": "val", "conflict": "old"},
			specAnnotations:     map[string]string{"new": "val", "conflict": "new"},
			expectedAnnotations: map[string]string{"existing": "val", "new": "val", "conflict": "new"},
		},
		{
			name:                "nil existing annotations initialized correctly",
			specAnnotations:     map[string]string{"k": "v"},
			expectedAnnotations: map[string]string{"k": "v"},
		},
		{
			name: "reserved keys are dropped and a warning is logged",
			specAnnotations: map[string]string{
				"safe":                           "val",
				consts.OperatorLabelPrefix + "x": "val",
			},
			expectedAnnotations: map[string]string{"safe": "val"},
			expectedInfoCount:   1,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			aigwdp := &aigatewayv1alpha1.AIGatewayDataPlane{
				Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{
					Deployment: &aigatewayv1alpha1.DeploymentOptions{Annotations: tc.specAnnotations},
				},
			}
			deployment := &appsv1.Deployment{Annotations: tc.existingAnnotations}
			var infoCount int
			addAnnotationsForDataPlaneDeployment(logr.New(infoCountSink{count: &infoCount}), deployment, testConfig.Deployment.DeploymentAnnotations(aigwdp))
			require.Equal(t, tc.expectedAnnotations, deployment.Annotations)
			assert.Equal(t, tc.expectedInfoCount, infoCount)
		})
	}
}

func Test_addLabelsForDataPlaneDeployment(t *testing.T) {
	testCases := []struct {
		name              string
		existingLabels    map[string]string
		specLabels        map[string]string
		expectedLabels    map[string]string
		expectedInfoCount int
	}{
		{
			name:           "no-op when AIGatewayDataPlane has no deployment labels",
			existingLabels: map[string]string{"existing": "val"},
			expectedLabels: map[string]string{"existing": "val"},
		},
		{
			name:           "new keys merged, conflicting keys overridden",
			existingLabels: map[string]string{"existing": "val", "conflict": "old"},
			specLabels:     map[string]string{"new": "val", "conflict": "new"},
			expectedLabels: map[string]string{"existing": "val", "new": "val", "conflict": "new"},
		},
		{
			name:           "nil existing labels initialized correctly",
			specLabels:     map[string]string{"k": "v"},
			expectedLabels: map[string]string{"k": "v"},
		},
		{
			name:              "reserved keys are dropped and a warning is logged",
			specLabels:        map[string]string{"safe": "val", "app.kubernetes.io/name": "should-not-override-base-label"},
			expectedLabels:    map[string]string{"safe": "val"},
			expectedInfoCount: 1,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			aigwdp := &aigatewayv1alpha1.AIGatewayDataPlane{
				Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{
					Deployment: &aigatewayv1alpha1.DeploymentOptions{Labels: tc.specLabels},
				},
			}
			deployment := &appsv1.Deployment{Labels: tc.existingLabels}
			var infoCount int
			addLabelsForDataPlaneDeployment(logr.New(infoCountSink{count: &infoCount}), deployment, testConfig.Deployment.DeploymentLabels(aigwdp))
			require.Equal(t, tc.expectedLabels, deployment.Labels)
			assert.Equal(t, tc.expectedInfoCount, infoCount)
		})
	}
}

// resolvedTestCP wraps a KonnectAIGateway into the ResolvedControlPlane
// expected by the deployment builders. A nil control plane returns the zero
// ResolvedControlPlane: wrapping a typed nil pointer would produce a non-nil
// Object interface and misrepresent an unconfigured control plane as
// configured.
func resolvedTestCP(cp *konnectv1alpha1.KonnectAIGateway) ResolvedControlPlane {
	if cp == nil {
		return ResolvedControlPlane{}
	}
	return ResolvedControlPlane{
		Kind:      testControlPlaneKind.Kind,
		IsKonnect: true,
		Object:    cp,
	}
}

// -----------------------------------------------------------------
// generateBaseDeployment
// -----------------------------------------------------------------

func Test_GenerateBaseDeployment_hardening(t *testing.T) {
	aigwdp := &aigatewayv1alpha1.AIGatewayDataPlane{
		Name: "my-aigw", Namespace: "test-ns",
	}
	aigwcp := testKonnectAIGateway()

	d, err := GenerateBaseDeployment(logr.Discard(), aigwdp, resolvedTestCP(aigwcp), "kong/aigw:test", "cert-secret", "", "", testConfig.Deployment, testConfig.Certificate.ChecksumAnnotation)
	require.NoError(t, err)
	require.Len(t, d.Spec.Template.Spec.Containers, 1)
	container := d.Spec.Template.Spec.Containers[0]

	require.Equal(t, &corev1.SecurityContext{
		AllowPrivilegeEscalation: new(false),
		ReadOnlyRootFilesystem:   new(true),
		RunAsNonRoot:             new(true),
		RunAsUser:                new(int64(65532)),
		RunAsGroup:               new(int64(65532)),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{"ALL"},
			Add:  []corev1.Capability{"NET_BIND_SERVICE"},
		},
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}, container.SecurityContext)

	assert.Equal(t, []corev1.VolumeMount{
		{Name: KonnectCertVolumeName, MountPath: KonnectCertMountPath, ReadOnly: true},
		{Name: "tmp", MountPath: "/tmp"},
		{Name: "var-kong", MountPath: "/var/kong"},
	}, container.VolumeMounts)

	assert.Equal(t, "/var/kong", mustEnv(t, container.Env, "KONG_PREFIX"))

	volumeNames := make([]string, 0, len(d.Spec.Template.Spec.Volumes))
	for _, v := range d.Spec.Template.Spec.Volumes {
		volumeNames = append(volumeNames, v.Name)
	}
	assert.ElementsMatch(t, []string{"tmp", "var-kong", KonnectCertVolumeName}, volumeNames)
}

// Test_GenerateBaseDeployment_LabelsAndAnnotations verifies that
// spec.deployment.labels/annotations are propagated onto the generated
// Deployment's own metadata, that reserved keys are dropped, and that the
// Pod template's labels (which share the base labels map) are unaffected.
func Test_GenerateBaseDeployment_LabelsAndAnnotations(t *testing.T) {
	aigwdp := &aigatewayv1alpha1.AIGatewayDataPlane{
		Name: "my-aigw", Namespace: "test-ns",
		Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{
			Deployment: &aigatewayv1alpha1.DeploymentOptions{
				Annotations: map[string]string{
					"deployment-annotation":          "value",
					consts.OperatorLabelPrefix + "x": "should-be-dropped",
				},
				Labels: map[string]string{
					"deployment-label":       "value",
					"app.kubernetes.io/name": "should-be-dropped",
				},
			},
		},
	}
	aigwcp := testKonnectAIGateway()

	d, err := GenerateBaseDeployment(logr.Discard(), aigwdp, resolvedTestCP(aigwcp), "kong/aigw:test", "cert-secret", "", "", testConfig.Deployment, testConfig.Certificate.ChecksumAnnotation)
	require.NoError(t, err)

	assert.Equal(t, "value", d.Labels["deployment-label"])
	assert.Equal(t, "value", d.Annotations["deployment-annotation"])
	assert.NotContains(t, d.Annotations, consts.OperatorLabelPrefix+"x")

	// The base "app.kubernetes.io/name" label set by the generator must survive the merge.
	assert.Equal(t, consts.AIGatewayDataPlaneContainerName, d.Labels["app.kubernetes.io/name"])

	// The Pod template shares the base labels map with the Deployment; the
	// custom Deployment-level label must not leak into it.
	assert.NotContains(t, d.Spec.Template.Labels, "deployment-label")
}

// -----------------------------------------------------------------
// buildDeployment
// -----------------------------------------------------------------

func Test_BuildDeployment(t *testing.T) {
	tc := managedfields.NewDeducedTypeConverter()

	validCP := testKonnectAIGateway()
	invalidCP := &konnectv1alpha1.KonnectAIGateway{}

	tests := []struct {
		name           string
		aigwdp         *aigatewayv1alpha1.AIGatewayDataPlane
		aigwcp         *konnectv1alpha1.KonnectAIGateway
		image          string
		certSecretName string
		wantErr        bool
		check          func(t *testing.T, u *unstructured.Unstructured)
	}{
		{
			name:           "spec.strategy absent (no overlay)",
			aigwdp:         &aigatewayv1alpha1.AIGatewayDataPlane{},
			aigwcp:         validCP,
			image:          "kong/aigw:test",
			certSecretName: "my-secret",
			check: func(t *testing.T, u *unstructured.Unstructured) {
				_, hasStrategy, err := unstructured.NestedFieldNoCopy(u.Object, "spec", "strategy")
				require.NoError(t, err)
				assert.False(t, hasStrategy, "spec.strategy must be absent to avoid SSA noise")
			},
		},
		{
			name:           "apiVersion and kind set correctly",
			aigwdp:         &aigatewayv1alpha1.AIGatewayDataPlane{},
			aigwcp:         validCP,
			image:          "kong/aigw:test",
			certSecretName: "cert-secret",
			check: func(t *testing.T, u *unstructured.Unstructured) {
				assert.Equal(t, "apps/v1", u.GetAPIVersion())
				assert.Equal(t, "Deployment", u.GetKind())
			},
		},
		{
			name:           "replicas default to 1 when deployment spec not set",
			aigwdp:         &aigatewayv1alpha1.AIGatewayDataPlane{},
			aigwcp:         validCP,
			image:          "kong/aigw:test",
			certSecretName: "secret",
			check: func(t *testing.T, u *unstructured.Unstructured) {
				replicas, found, _ := unstructured.NestedInt64(u.Object, "spec", "replicas")
				assert.True(t, found)
				assert.Equal(t, int64(1), replicas)
			},
		},
		{
			name: "replicas set from DeploymentOptions",
			aigwdp: &aigatewayv1alpha1.AIGatewayDataPlane{
				Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{
					Deployment: &aigatewayv1alpha1.DeploymentOptions{Replicas: new(int32(3))},
				},
			},
			aigwcp:         validCP,
			image:          "kong/aigw:test",
			certSecretName: "secret",
			check: func(t *testing.T, u *unstructured.Unstructured) {
				replicas, _, _ := unstructured.NestedInt64(u.Object, "spec", "replicas")
				assert.Equal(t, int64(3), replicas)
			},
		},
		{
			name: "spec.strategy absent with PodTemplateSpec overlay",
			aigwdp: &aigatewayv1alpha1.AIGatewayDataPlane{
				Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{
					Deployment: &aigatewayv1alpha1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{Name: consts.AIGatewayDataPlaneContainerName, Image: "custom/aigw:overlay"},
								},
							},
						},
					},
				},
			},
			aigwcp:         validCP,
			image:          "custom/aigw:overlay",
			certSecretName: "secret",
			check: func(t *testing.T, u *unstructured.Unstructured) {
				_, hasStrategy, err := unstructured.NestedFieldNoCopy(u.Object, "spec", "strategy")
				require.NoError(t, err)
				assert.False(t, hasStrategy, "spec.strategy must be absent even with PodTemplateSpec overlay")
			},
		},
		{
			name:           "KonnectAIGateway with no endpoints returns error",
			aigwdp:         &aigatewayv1alpha1.AIGatewayDataPlane{},
			aigwcp:         invalidCP,
			image:          "kong/aigw:test",
			certSecretName: "secret",
			wantErr:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, err := BuildDeployment(logr.Discard(), tc, tt.aigwdp, resolvedTestCP(tt.aigwcp), tt.image, tt.certSecretName, "", "", testConfig.Deployment, testConfig.Certificate.ChecksumAnnotation)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, u)
			if tt.check != nil {
				tt.check(t, u)
			}
		})
	}
}

// Test_BuildDeployment_ReassertEnvVars verifies how a user PodTemplateSpec
// overlay interacts with operator-injected env vars: the overlay's copies of
// the ReassertEnvVars entries the operator actually injected are dropped
// before MergeObjects, while entries the operator did not inject are left
// untouched so the user's value is not silently deleted.
//
// Note: the DeducedTypeConverter used here replaces the env list atomically,
// so whether the base's operator value survives the merge is a property of
// MergeObjects (covered by the ssa tests with a real TypeConverter), not of
// the drop logic under test here.
func Test_BuildDeployment_ReassertEnvVars(t *testing.T) {
	tc := managedfields.NewDeducedTypeConverter()

	overlayAIGwdp := func() *aigatewayv1alpha1.AIGatewayDataPlane {
		return &aigatewayv1alpha1.AIGatewayDataPlane{
			Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{
				Deployment: &aigatewayv1alpha1.DeploymentOptions{
					PodTemplateSpec: &corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{
							Containers: []corev1.Container{
								{
									Name: consts.AIGatewayDataPlaneContainerName,
									Env: []corev1.EnvVar{
										{Name: "KONG_LICENSE_DATA", Value: "overlay-bogus-license"},
										{Name: "KONG_DATABASE", Value: "overlay-value"},
									},
								},
							},
						},
					},
				},
			},
		}
	}

	// buildAndExtractEnv runs BuildDeployment and returns the merged gateway
	// container env as a name->value map.
	buildAndExtractEnv := func(t *testing.T, cfg Config[*aigatewayv1alpha1.AIGatewayDataPlane, *aiconfigurationv1alpha1.AIGatewayDataPlaneCertificate]) map[string]string {
		t.Helper()
		u, err := BuildDeployment(logr.Discard(), tc, overlayAIGwdp(), resolvedTestCP(testKonnectAIGateway()), "kong/aigw:test", "cert-secret", "", "", cfg.Deployment, cfg.Certificate.ChecksumAnnotation)
		require.NoError(t, err)
		require.NotNil(t, u)

		containersRaw, found, err := unstructured.NestedFieldNoCopy(u.Object, "spec", "template", "spec", "containers")
		require.NoError(t, err)
		require.True(t, found)
		containers := containersRaw.([]any)
		require.NotEmpty(t, containers)
		envRaw, found, err := unstructured.NestedFieldNoCopy(containers[0].(map[string]any), "env")
		require.NoError(t, err)
		require.True(t, found)

		env := map[string]string{}
		for _, e := range envRaw.([]any) {
			envVar := e.(map[string]any)
			env[envVar["name"].(string)] = envVar["value"].(string)
		}
		return env
	}

	t.Run("operator injected the env var: overlay copy is dropped", func(t *testing.T) {
		cfg := testConfig
		cfg.Deployment.ReassertEnvVars = []string{"KONG_LICENSE_DATA"}

		// Inject KONG_LICENSE_DATA into the base container, as the real
		// withLicenseEnvVar wrapper does when a license is available.
		base := cfg.Deployment.BuildContainer
		cfg.Deployment.BuildContainer = func(
			dp *aigatewayv1alpha1.AIGatewayDataPlane, cp ResolvedControlPlane, image, certSecretName, adminCertSecretName string,
		) (corev1.Container, []corev1.Volume, error) {
			container, volumes, err := base(dp, cp, image, certSecretName, adminCertSecretName)
			if err != nil {
				return container, volumes, err
			}
			container.Env = append(container.Env, corev1.EnvVar{Name: "KONG_LICENSE_DATA", Value: "operator-license"})
			return container, volumes, nil
		}

		env := buildAndExtractEnv(t, cfg)
		assert.NotContains(t, env, "KONG_LICENSE_DATA",
			"the overlay copy of an injected env var must be dropped before the merge")
		assert.Equal(t, "overlay-value", env["KONG_DATABASE"],
			"an overlay env var not in ReassertEnvVars must survive the merge")
	})

	t.Run("operator did not inject the env var: overlay copy survives", func(t *testing.T) {
		cfg := testConfig
		cfg.Deployment.ReassertEnvVars = []string{"KONG_LICENSE_DATA"}

		env := buildAndExtractEnv(t, cfg)
		assert.Equal(t, "overlay-bogus-license", env["KONG_LICENSE_DATA"],
			"the operator did not inject the var, so the user's overlay value must not be deleted")
		assert.Equal(t, "overlay-value", env["KONG_DATABASE"],
			"an overlay env var not in ReassertEnvVars must survive the merge")
	})
}

func Test_BuildDeployment_TerminationGracePeriodSeconds(t *testing.T) {
	tc := managedfields.NewDeducedTypeConverter()

	gracePeriodOf := func(t *testing.T, aigwdp *aigatewayv1alpha1.AIGatewayDataPlane, grace func(*aigatewayv1alpha1.AIGatewayDataPlane) *int64) any {
		t.Helper()
		cfg := testConfig
		cfg.Deployment.TerminationGracePeriodSeconds = grace
		u, err := BuildDeployment(logr.Discard(), tc, aigwdp, resolvedTestCP(testKonnectAIGateway()), "kong/aigw:test", "cert-secret", "", "", cfg.Deployment, cfg.Certificate.ChecksumAnnotation)
		require.NoError(t, err)
		got, _, err := unstructured.NestedFieldNoCopy(u.Object, "spec", "template", "spec", "terminationGracePeriodSeconds")
		require.NoError(t, err)
		return got
	}
	withOverlay := func(seconds int64) *aigatewayv1alpha1.AIGatewayDataPlane {
		return &aigatewayv1alpha1.AIGatewayDataPlane{
			Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{
				Deployment: &aigatewayv1alpha1.DeploymentOptions{
					PodTemplateSpec: &corev1.PodTemplateSpec{
						Spec: corev1.PodSpec{TerminationGracePeriodSeconds: new(seconds)},
					},
				},
			},
		}
	}
	seconds := func(v int64) func(*aigatewayv1alpha1.AIGatewayDataPlane) *int64 {
		return func(*aigatewayv1alpha1.AIGatewayDataPlane) *int64 { return new(v) }
	}

	t.Run("without the hook, the Kubernetes default is kept", func(t *testing.T) {
		assert.Nil(t, gracePeriodOf(t, &aigatewayv1alpha1.AIGatewayDataPlane{}, nil))
	})

	t.Run("a hook returning nil keeps the Kubernetes default", func(t *testing.T) {
		assert.Nil(t, gracePeriodOf(t, &aigatewayv1alpha1.AIGatewayDataPlane{}, func(*aigatewayv1alpha1.AIGatewayDataPlane) *int64 { return nil }))
	})

	t.Run("the hook sets the grace period of the pods", func(t *testing.T) {
		assert.EqualValues(t, 75, gracePeriodOf(t, &aigatewayv1alpha1.AIGatewayDataPlane{}, seconds(75)))
	})

	t.Run("a grace period the user pod template overlay sets wins", func(t *testing.T) {
		assert.EqualValues(t, 20, gracePeriodOf(t, withOverlay(20), seconds(75)))
		assert.EqualValues(t, 120, gracePeriodOf(t, withOverlay(120), seconds(75)))
	})
}

// -----------------------------------------------------------------
// ensureDeployment
// -----------------------------------------------------------------

func Test_ensureDeployment(t *testing.T) {
	const (
		ns     = "test-ns"
		dpName = "my-dp"
	)

	tc := managedfields.NewDeducedTypeConverter()
	scheme := managerscheme.Get()

	validCP := testKonnectAIGateway()

	aigwdp := &aigatewayv1alpha1.AIGatewayDataPlane{
		Namespace: ns, Name: dpName,
	}

	tests := []struct {
		name string
		// buildClient is called with a fresh fake client; return the client to use.
		buildClient func(base client.WithWatch) client.Client
		// prepareRecorder optionally drains events before the assertion (e.g. after a pre-run).
		prepareRecorder func(r *testReconciler, rec *events.FakeRecorder)
		wantErr         bool
		// substring expected in the first event; "" = no event expected
		wantEvent string
	}{
		{
			name:        "first call creates deployment and records DeploymentCreated event",
			buildClient: func(base client.WithWatch) client.Client { return base },
			wantErr:     false,
			wantEvent:   "DeploymentCreated",
		},
		{
			name:        "second call after content change records DeploymentUpdated event",
			buildClient: func(base client.WithWatch) client.Client { return base },
			// Run once first so the object exists, then drain the creation event.
			prepareRecorder: func(r *testReconciler, rec *events.FakeRecorder) {
				_ = r.ensureDeployment(context.Background(), logr.Discard(), aigwdp, resolvedTestCP(validCP), "cert-secret", "", "")
				<-rec.Events
			},
			wantErr:   false,
			wantEvent: "DeploymentUpdated",
		},
		{
			name: "Apply error is propagated and DeploymentFailed event is recorded",
			buildClient: func(base client.WithWatch) client.Client {
				return interceptor.NewClient(base, interceptor.Funcs{
					Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
						return assert.AnError
					},
				})
			},
			wantErr:   true,
			wantEvent: "DeploymentFailed",
		},
	}

	for _, tc2 := range tests {
		t.Run(tc2.name, func(t *testing.T) {
			recorder := events.NewFakeRecorder(10)
			base := fake.NewClientBuilder().WithScheme(scheme).Build()
			r := &testReconciler{
				Config:        testConfig,
				Client:        tc2.buildClient(base),
				TypeConverter: tc,
				EventRecorder: recorder,
			}

			if tc2.prepareRecorder != nil {
				tc2.prepareRecorder(r, recorder)
			}

			err := r.ensureDeployment(context.Background(), logr.Discard(), aigwdp, resolvedTestCP(validCP), "cert-secret", "", "")

			if tc2.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			if tc2.wantEvent != "" {
				select {
				case event := <-recorder.Events:
					assert.Contains(t, event, tc2.wantEvent)
				default:
					t.Errorf("expected event containing %q but channel was empty", tc2.wantEvent)
				}
			} else {
				assert.Empty(t, recorder.Events, "expected no events but got %d", len(recorder.Events))
			}
		})
	}
}

func Test_ensureDeployment_Replicas(t *testing.T) {
	const (
		ns     = "test-ns"
		dpName = "my-dp"
	)

	tests := []struct {
		name       string
		deployment *aigatewayv1alpha1.DeploymentOptions
		want       *int32
	}{
		{
			name: "no deployment options defaults replicas to 1",
			want: new(int32(1)),
		},
		{
			name:       "explicit replicas",
			deployment: &aigatewayv1alpha1.DeploymentOptions{Replicas: new(int32(3))},
			want:       new(int32(3)),
		},
		{
			name: "HPA without minReplicas seeds HPA default of 1",
			deployment: &aigatewayv1alpha1.DeploymentOptions{
				Replicas: new(int32(3)),
				Scaling: &aigatewayv1alpha1.Scaling{
					HorizontalScaling: &aigatewayv1alpha1.HorizontalScaling{MaxReplicas: 5},
				},
			},
			want: new(int32(1)),
		},
		{
			name: "HPA with minReplicas seeds replicas from it",
			deployment: &aigatewayv1alpha1.DeploymentOptions{
				Scaling: &aigatewayv1alpha1.Scaling{
					HorizontalScaling: &aigatewayv1alpha1.HorizontalScaling{MaxReplicas: 5, MinReplicas: new(int32(2))},
				},
			},
			want: new(int32(2)),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			aigwdp := &aigatewayv1alpha1.AIGatewayDataPlane{
				Namespace: ns, Name: dpName,
				Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{Deployment: tt.deployment},
			}
			cl := fake.NewClientBuilder().WithScheme(managerscheme.Get()).Build()
			r := &testReconciler{
				Config:        testConfig,
				Client:        cl,
				TypeConverter: managedfields.NewDeducedTypeConverter(),
				EventRecorder: events.NewFakeRecorder(10),
			}

			require.NoError(t, r.ensureDeployment(t.Context(), logr.Discard(), aigwdp, resolvedTestCP(testKonnectAIGateway()), "cert-secret", "", ""))

			var deploy appsv1.Deployment
			require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: dpName}, &deploy))
			assert.Equal(t, tt.want, deploy.Spec.Replicas)
		})
	}
}

func TestRolloutOntoCertificateComplete(t *testing.T) {
	const annotation = "test/cert-checksum"
	deployment := func(checksum string, rolledOut bool) *appsv1.Deployment {
		d := &appsv1.Deployment{
			Name: "test-dp", Namespace: "default", Generation: 1,
			Spec: appsv1.DeploymentSpec{
				Replicas: new(int32(1)),
				Template: corev1.PodTemplateSpec{Annotations: map[string]string{annotation: checksum}},
			},
		}
		if rolledOut {
			d.Status = appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}
		}
		return d
	}
	for _, tc := range []struct {
		name               string
		deployment         *appsv1.Deployment
		checksumAnnotation string
		getErr             error
		want               bool
		wantErr            bool
	}{
		{name: "no Deployment", checksumAnnotation: annotation},
		{name: "the Deployment can't be read", checksumAnnotation: annotation, getErr: assert.AnError, wantErr: true},
		{name: "rolling out", deployment: deployment("current", false), checksumAnnotation: annotation},
		{name: "rolled out onto another certificate", deployment: deployment("previous", true), checksumAnnotation: annotation},
		{name: "rolled out onto the certificate", deployment: deployment("current", true), checksumAnnotation: annotation, want: true},
		{name: "rolled out, without checksum tracking", deployment: deployment("previous", true), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builder := fake.NewClientBuilder().WithScheme(managerscheme.Get())
			if tc.deployment != nil {
				builder = builder.WithObjects(tc.deployment).WithStatusSubresource(tc.deployment)
			}
			cl := interceptor.NewClient(builder.Build(), interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if tc.getErr != nil {
						return tc.getErr
					}
					return c.Get(ctx, key, obj, opts...)
				},
			})
			cfg := testConfig
			cfg.Certificate.ChecksumAnnotation = tc.checksumAnnotation
			r := &testReconciler{Client: cl, Config: cfg}
			got, err := r.rolloutOntoCertificateComplete(t.Context(), newTestAIGWDP(), "current")
			if tc.wantErr {
				require.ErrorIs(t, err, tc.getErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func Test_ensureDeployment_ReplicasResetWhenScalingRemoved(t *testing.T) {
	const (
		ns     = "test-ns"
		dpName = "my-dp"
	)

	aigwdp := &aigatewayv1alpha1.AIGatewayDataPlane{
		Namespace: ns, Name: dpName,
		Spec: aigatewayv1alpha1.AIGatewayDataPlaneSpec{
			Deployment: &aigatewayv1alpha1.DeploymentOptions{
				Scaling: &aigatewayv1alpha1.Scaling{
					HorizontalScaling: &aigatewayv1alpha1.HorizontalScaling{MaxReplicas: 10},
				},
			},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(managerscheme.Get()).Build()
	r := &testReconciler{
		Config:        testConfig,
		Client:        cl,
		TypeConverter: managedfields.NewDeducedTypeConverter(),
		EventRecorder: events.NewFakeRecorder(10),
	}
	cp := resolvedTestCP(testKonnectAIGateway())
	key := client.ObjectKey{Namespace: ns, Name: dpName}

	require.NoError(t, r.ensureDeployment(t.Context(), logr.Discard(), aigwdp, cp, "cert-secret", "", ""))

	// Simulate the HPA scaling the Deployment up.
	var deploy appsv1.Deployment
	require.NoError(t, cl.Get(t.Context(), key, &deploy))
	deploy.Spec.Replicas = new(int32(10))
	require.NoError(t, cl.Update(t.Context(), &deploy))

	// Removing horizontal scaling must reset the Deployment to the default.
	aigwdp.Spec.Deployment = nil
	require.NoError(t, r.ensureDeployment(t.Context(), logr.Discard(), aigwdp, cp, "cert-secret", "", ""))

	require.NoError(t, cl.Get(t.Context(), key, &deploy))
	assert.Equal(t, new(int32(1)), deploy.Spec.Replicas)
}

func TestAdminAPIConfig(t *testing.T) {
	enabled := func(*aigatewayv1alpha1.AIGatewayDataPlane, ResolvedControlPlane) bool { return true }
	adminAPI := AdminAPIConfig[*aigatewayv1alpha1.AIGatewayDataPlane]{
		Enabled:             enabled,
		ServiceNameSuffix:   "-admin",
		ServicePort:         8444,
		ServicePortName:     "admin",
		ManagedByLabelValue: "aigwdp-admin",
		CertificateLabelKey: "test/admin-cert",
	}

	svcCfg := adminAPI.serviceConfig()
	assert.Equal(t, "Admin", svcCfg.Description)
	assert.Equal(t, "-admin", svcCfg.NameSuffix)
	assert.Equal(t, "admin", svcCfg.DefaultPortName)
	assert.Equal(t, int32(8444), svcCfg.DefaultPort)
	assert.Equal(t, "aigwdp-admin", svcCfg.ManagedByLabelValue)
	require.NotNil(t, svcCfg.Enabled, "the Service is gated like the certificate")
	assert.True(t, svcCfg.Enabled(newTestAIGWDP(), ResolvedControlPlane{}))
	assert.Nil(t, svcCfg.SetStatusAddresses, "the admin Service doesn't feed the status")

	assert.Equal(t, "test-dp-admin.default.svc", adminAPI.certificateSubject(newTestAIGWDP()))
}

func Test_rolloutOntoCertificateComplete_scaledToZero(t *testing.T) {
	const annotation, checksum = "example.com/certificate-checksum", "current"
	for _, tc := range []struct {
		name   string
		mutate func(*appsv1.Deployment)
		want   bool
	}{
		{name: "no pod runs a previous certificate", want: true},
		{name: "its pods are still there", mutate: func(d *appsv1.Deployment) { d.Status.Replicas = 1 }},
		{name: "its pods are terminating", mutate: func(d *appsv1.Deployment) { d.Status.TerminatingReplicas = new(int32(1)) }},
		{name: "the scale down isn't observed yet", mutate: func(d *appsv1.Deployment) { d.Generation = 2 }},
		{name: "the template has a previous certificate", mutate: func(d *appsv1.Deployment) { d.Spec.Template.Annotations[annotation] = "previous" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deployment := &appsv1.Deployment{
				Namespace: testCASecretNamespace, Name: testDPName, Generation: 1,
				Spec: appsv1.DeploymentSpec{
					Replicas: new(int32(0)),
					Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{annotation: checksum}}},
				},
				Status: appsv1.DeploymentStatus{ObservedGeneration: 1},
			}
			if tc.mutate != nil {
				tc.mutate(deployment)
			}
			dp := &aigatewayv1alpha1.AIGatewayDataPlane{Namespace: testCASecretNamespace, Name: testDPName}
			cl := fake.NewClientBuilder().WithScheme(managerscheme.Get()).WithObjects(deployment).WithStatusSubresource(deployment).Build()
			cfg := testConfig
			cfg.Certificate.ChecksumAnnotation = annotation
			complete, err := (&testReconciler{Client: cl, Config: cfg}).rolloutOntoCertificateComplete(t.Context(), dp, checksum)
			require.NoError(t, err)
			assert.Equal(t, tc.want, complete)
		})
	}
}

func Test_rolloutOntoCertificateComplete_terminatingPods(t *testing.T) {
	const annotation, checksum = "example.com/certificate-checksum", "current"
	for _, tc := range []struct {
		name        string
		terminating *int32
		want        bool
	}{
		{name: "the rollout completed, and no pod is left terminating", terminating: new(int32(0)), want: true},
		{name: "the rollout completed, where terminating pods aren't reported", want: true},
		{name: "old pods still run the previous certificate while they terminate", terminating: new(int32(1))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deployment := &appsv1.Deployment{
				Namespace: testCASecretNamespace, Name: testDPName, Generation: 1,
				Spec: appsv1.DeploymentSpec{
					Replicas: new(int32(1)),
					Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{annotation: checksum}}},
				},
				Status: appsv1.DeploymentStatus{
					ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1, TerminatingReplicas: tc.terminating,
				},
			}
			dp := &aigatewayv1alpha1.AIGatewayDataPlane{Namespace: testCASecretNamespace, Name: testDPName}
			cl := fake.NewClientBuilder().WithScheme(managerscheme.Get()).WithObjects(deployment).WithStatusSubresource(deployment).Build()
			cfg := testConfig
			cfg.Certificate.ChecksumAnnotation = annotation
			complete, err := (&testReconciler{Client: cl, Config: cfg}).rolloutOntoCertificateComplete(t.Context(), dp, checksum)
			require.NoError(t, err)
			assert.Equal(t, tc.want, complete)
		})
	}
}

func TestDeploymentRolledOut(t *testing.T) {
	deployment := func(replicas int32, status appsv1.DeploymentStatus) *appsv1.Deployment {
		return &appsv1.Deployment{Generation: 1, Spec: appsv1.DeploymentSpec{Replicas: &replicas}, Status: status}
	}
	assert.True(t, DeploymentRolledOut(deployment(1, appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1})))
	assert.True(t, DeploymentRolledOut(deployment(0, appsv1.DeploymentStatus{ObservedGeneration: 1})))
	assert.False(t, DeploymentRolledOut(deployment(1, appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1})))
	assert.False(t, DeploymentRolledOut(deployment(0, appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1})))
	assert.False(t, DeploymentRolledOut(deployment(0, appsv1.DeploymentStatus{ObservedGeneration: 1, TerminatingReplicas: new(int32(1))})))
}

func Test_dropReassertedVolumes(t *testing.T) {
	cfg := DeploymentConfig[*aigatewayv1alpha1.AIGatewayDataPlane]{ContainerName: "main", ReassertVolumes: []string{"license", "absent"}}
	base := &corev1.PodSpec{
		Containers: []corev1.Container{{Name: "main", VolumeMounts: []corev1.VolumeMount{{Name: "license", MountPath: "/etc/license"}}}},
		Volumes:    []corev1.Volume{{Name: "license"}},
	}
	overlay := &corev1.PodSpec{
		Containers: []corev1.Container{
			{Name: "main", VolumeMounts: []corev1.VolumeMount{
				{Name: "license", MountPath: "/elsewhere"},
				{Name: "other", MountPath: "/etc/license"},
				{Name: "absent", MountPath: "/absent"},
				{Name: "kept", MountPath: "/kept"},
			}},
			{Name: "sidecar", VolumeMounts: []corev1.VolumeMount{{Name: "other", MountPath: "/etc/license"}}},
		},
		Volumes: []corev1.Volume{{Name: "license"}, {Name: "other"}, {Name: "absent"}, {Name: "kept"}},
	}

	dropReassertedVolumes(base, overlay, cfg)

	assert.Equal(t, []corev1.Volume{{Name: "other"}, {Name: "absent"}, {Name: "kept"}}, overlay.Volumes,
		"only the volume the operator added is dropped")
	assert.Equal(t, []corev1.VolumeMount{{Name: "absent", MountPath: "/absent"}, {Name: "kept", MountPath: "/kept"}},
		overlay.Containers[0].VolumeMounts, "mounts of it, and at its mount path, are dropped from the DataPlane container")
	assert.Equal(t, []corev1.VolumeMount{{Name: "other", MountPath: "/etc/license"}}, overlay.Containers[1].VolumeMounts,
		"other containers are left alone")
}

func Test_ensureDeployment_IgnoredSettings(t *testing.T) {
	aigwdp := &aigatewayv1alpha1.AIGatewayDataPlane{Namespace: "test-ns", Name: "my-dp"}
	cfg := testConfig
	var gotImage string
	cfg.Deployment.IgnoredSettings = func(_ *aigatewayv1alpha1.AIGatewayDataPlane, image string) []string {
		gotImage = image
		return []string{"spec.first is ignored", "spec.second is ignored"}
	}
	recorder := events.NewFakeRecorder(10)
	r := &testReconciler{
		Config:        cfg,
		Client:        fake.NewClientBuilder().WithScheme(managerscheme.Get()).Build(),
		TypeConverter: managedfields.NewDeducedTypeConverter(),
		EventRecorder: recorder,
	}
	require.NoError(t, r.ensureDeployment(t.Context(), logr.Discard(), aigwdp, resolvedTestCP(testKonnectAIGateway()), "cert-secret", "", ""))
	assert.Equal(t, ResolveImage(aigwdp, cfg.Deployment), gotImage, "the settings are checked against the image the Deployment runs")
	for _, want := range []string{"spec.first is ignored", "spec.second is ignored"} {
		event := <-recorder.Events
		assert.Contains(t, event, "Warning SettingIgnored")
		assert.Contains(t, event, want)
	}
	assert.Contains(t, <-recorder.Events, "DeploymentCreated")
}

func Test_ensureDeployment_MarketplaceLabel(t *testing.T) {
	const (
		ns     = "test-ns"
		dpName = "my-dp"
	)

	tc := managedfields.NewDeducedTypeConverter()
	scheme := managerscheme.Get()

	aigwdp := &aigatewayv1alpha1.AIGatewayDataPlane{
		Namespace: ns, Name: dpName,
	}

	testCases := []struct {
		name          string
		marketplace   marketplace.Labeler
		expectPresent bool
		expectedValue string
	}{
		{
			name:          "labeler disabled: no label set",
			marketplace:   marketplace.NewLabeler(false),
			expectPresent: false,
		},
		{
			name:          "labeler enabled with Konnect control plane: hybrid value set",
			marketplace:   marketplace.NewLabeler(true),
			expectPresent: true,
			expectedValue: marketplace.ValueKonnectHybrid,
		},
	}

	for _, tC := range testCases {
		t.Run(tC.name, func(t *testing.T) {
			r := &testReconciler{
				Config:        testConfig,
				Client:        fake.NewClientBuilder().WithScheme(scheme).Build(),
				TypeConverter: tc,
				EventRecorder: events.NewFakeRecorder(10),
				Marketplace:   tC.marketplace,
			}

			require.NoError(t, r.ensureDeployment(t.Context(), logr.Discard(), aigwdp, resolvedTestCP(testKonnectAIGateway()), "cert-secret", "", ""))

			deployment := &appsv1.Deployment{}
			require.NoError(t, r.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: dpName}, deployment))
			if tC.expectPresent {
				require.Equal(t, tC.expectedValue, deployment.Spec.Template.Labels[marketplace.LabelKey])
			} else {
				require.NotContains(t, deployment.Spec.Template.Labels, marketplace.LabelKey)
			}
		})
	}
}
