package mcpserver

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/managedfields"
	clientgoapplyconfigurations "k8s.io/client-go/applyconfigurations"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	mcpv1alpha1 "github.com/kong/kong-operator/v2/api/mcp/v1alpha1"
	konnectcontroller "github.com/kong/kong-operator/v2/controller/konnect"
	"github.com/kong/kong-operator/v2/internal/marketplace"
	managerscheme "github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
)

const (
	testMCPServerNamespace = "test-ns"
	testMCPServerName      = "my-mcp-server"
)

func minimalMCPServerDataPlane() *mcpv1alpha1.MCPServerDataPlane {
	return &mcpv1alpha1.MCPServerDataPlane{
		Namespace: testMCPServerNamespace, Name: testMCPServerName,
	}
}

func minimalAPIAuth() *konnectv1alpha1.KonnectAPIAuthConfiguration {
	return &konnectv1alpha1.KonnectAPIAuthConfiguration{
		Namespace: testMCPServerNamespace, Name: "api-auth",
		Spec: konnectv1alpha1.KonnectAPIAuthConfigurationSpec{
			Type:      konnectv1alpha1.KonnectAPIAuthTypeToken,
			Token:     "test-token",
			ServerURL: "https://us.api.konghq.com",
		},
	}
}

func mcpServerMetadataWithContainers() mcpServerMetadata {
	return mcpServerMetadata{
		ContainerImage:     "mcp-image:latest",
		InitContainerImage: "init-image:latest",
		Version:            "v1",
		ControlPlaneID:     "cp-id",
		MCPServerID:        "mcp-server-id",
	}
}

// tokenSecret returns a bare Secret with the name/namespace ensureTokenSecret
// would generate. Callers that only need patEnvVarFromAuth/generateDeployment
// to resolve a Secret name don't need its content, so this doesn't replicate
// ensureTokenSecret's body (see Test_ensureTokenSecret for that).
func tokenSecret(mcpDataPlane *mcpv1alpha1.MCPServerDataPlane) *corev1.Secret {
	nn := generateWorkloadNN(mcpDataPlane)
	return &corev1.Secret{Name: nn.Name, Namespace: nn.Namespace}
}

func Test_ensureDeployment(t *testing.T) {
	scheme := managerscheme.Get()
	tc := managedfields.NewDeducedTypeConverter()
	mcpDataPlane := minimalMCPServerDataPlane()
	apiAuth := minimalAPIAuth()

	tests := []struct {
		name            string
		metadata        mcpServerMetadata
		buildClient     func(base client.WithWatch) client.Client
		prepareRecorder func(t *testing.T, r *MCPServerDataPlaneReconciler, rec *events.FakeRecorder)
		wantErr         bool
		wantEvent       string
	}{
		{
			name:        "missing init container info returns error",
			metadata:    mcpServerMetadata{ContainerImage: "mcp-image:latest"},
			buildClient: func(base client.WithWatch) client.Client { return base },
			wantErr:     true,
		},
		{
			name:        "missing container info returns error",
			metadata:    mcpServerMetadata{InitContainerImage: "init-image:latest"},
			buildClient: func(base client.WithWatch) client.Client { return base },
			wantErr:     true,
		},
		{
			name:        "first call creates deployment and records DeploymentCreated event",
			metadata:    mcpServerMetadataWithContainers(),
			buildClient: func(base client.WithWatch) client.Client { return base },
			wantEvent:   "DeploymentCreated",
		},
		{
			name:        "second call after content change records DeploymentUpdated event",
			metadata:    mcpServerMetadataWithContainers(),
			buildClient: func(base client.WithWatch) client.Client { return base },
			prepareRecorder: func(t *testing.T, r *MCPServerDataPlaneReconciler, rec *events.FakeRecorder) {
				ts := tokenSecret(mcpDataPlane)
				_, _ = r.ensureDeployment(t.Context(), logr.Discard(), mcpDataPlane, mcpServerMetadataWithContainers(), apiAuth.Spec.ServerURL, ts)
				<-rec.Events
			},
			wantEvent: "DeploymentUpdated",
		},
		{
			name:     "apply error is propagated and DeploymentFailed event is recorded",
			metadata: mcpServerMetadataWithContainers(),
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

	for _, testcase := range tests {
		t.Run(testcase.name, func(t *testing.T) {
			recorder := events.NewFakeRecorder(10)
			base := fake.NewClientBuilder().WithScheme(scheme).Build()
			r := &MCPServerDataPlaneReconciler{
				Client:        testcase.buildClient(base),
				TypeConverter: tc,
				eventRecorder: recorder,
			}

			if testcase.prepareRecorder != nil {
				testcase.prepareRecorder(t, r, recorder)
			}

			tokenSecret := tokenSecret(mcpDataPlane)
			deploy, err := r.ensureDeployment(t.Context(), logr.Discard(), mcpDataPlane, testcase.metadata, apiAuth.Spec.ServerURL, tokenSecret)

			if testcase.wantErr {
				require.Error(t, err)
				assert.Nil(t, deploy)
			} else {
				require.NoError(t, err)
				require.NotNil(t, deploy)
			}

			if testcase.wantEvent != "" {
				select {
				case event := <-recorder.Events:
					assert.Contains(t, event, testcase.wantEvent)
				default:
					t.Errorf("expected event containing %q but channel was empty", testcase.wantEvent)
				}
			} else {
				assert.Empty(t, recorder.Events, "expected no events but got %d", len(recorder.Events))
			}
		})
	}
}

func Test_ensureDeployment_PreservesHPAReplicas(t *testing.T) {
	const (
		minReplicas    = int32(2)
		scaledReplicas = int32(4)
	)

	mcpDataPlane := minimalMCPServerDataPlane()
	mcpDataPlane.Spec.Deployment = &mcpv1alpha1.DeploymentOptions{
		Scaling: &mcpv1alpha1.Scaling{
			HorizontalScaling: &mcpv1alpha1.HorizontalScaling{
				MinReplicas: new(minReplicas),
				MaxReplicas: 5,
			},
		},
	}
	apiAuth := minimalAPIAuth()
	ts := tokenSecret(mcpDataPlane)

	cl := fake.NewClientBuilder().WithScheme(managerscheme.Get()).Build()
	r := &MCPServerDataPlaneReconciler{
		Client:        cl,
		TypeConverter: managedfields.NewDeducedTypeConverter(),
		eventRecorder: events.NewFakeRecorder(10),
	}

	deploy, err := r.ensureDeployment(t.Context(), logr.Discard(), mcpDataPlane, mcpServerMetadataWithContainers(), apiAuth.Spec.ServerURL, ts)
	require.NoError(t, err)
	require.NotNil(t, deploy)

	// Act as the HPA controller: scale the Deployment above minReplicas
	// under the HPA's field manager.
	var current appsv1.Deployment
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(deploy), &current))
	current.Spec.Replicas = new(scaledReplicas)
	require.NoError(t, cl.Update(t.Context(), &current, client.FieldOwner("horizontal-pod-autoscaler")))

	// The next reconcile must leave the HPA-managed replica count alone.
	_, err = r.ensureDeployment(t.Context(), logr.Discard(), mcpDataPlane, mcpServerMetadataWithContainers(), apiAuth.Spec.ServerURL, ts)
	require.NoError(t, err)

	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(deploy), &current))
	require.NotNil(t, current.Spec.Replicas)
	assert.Equal(t, scaledReplicas, *current.Spec.Replicas, "operator reverted the Deployment replicas set by the HPA")
}

func Test_ensureTokenSecret(t *testing.T) {
	scheme := managerscheme.Get()
	// A real, built-in-type TypeConverter (not managedfields.NewDeducedTypeConverter,
	// used by the other Test_ensure* functions in this file) is required here: the
	// no-op case below relies on the fake client's SSA emulation correctly detecting
	// "no changes" on a second identical apply, which only works when field sets are
	// computed from a schema, not deduced per-call from each object's own JSON shape.
	tc := clientgoapplyconfigurations.NewTypeConverter(clientgoscheme.Scheme)
	mcpDataPlane := minimalMCPServerDataPlane()

	tests := []struct {
		name                string
		secretLabelSelector string
		apiAuth             *konnectv1alpha1.KonnectAPIAuthConfiguration
		buildClient         func(base client.WithWatch) client.Client
		seed                []client.Object
		prepareRecorder     func(t *testing.T, r *MCPServerDataPlaneReconciler, rec *events.FakeRecorder)
		wantErr             bool
		wantEvent           string
		check               func(t *testing.T, secret *corev1.Secret, c client.Client)
	}{
		{
			name:    "token type creates a Secret with Data (not StringData) and no empty label",
			apiAuth: minimalAPIAuth(),
			check: func(t *testing.T, secret *corev1.Secret, c client.Client) {
				assert.Equal(t, []byte("test-token"), secret.Data[konnectcontroller.SecretTokenKey])
				assert.Nil(t, secret.StringData)
				assert.NotContains(t, secret.Labels, "")
				assert.Equal(t, consts.MCPServerManagedByLabelValue, secret.Labels[consts.GatewayOperatorManagedByLabel])
				require.Len(t, secret.OwnerReferences, 1)
				assert.Equal(t, mcpDataPlane.Name, secret.OwnerReferences[0].Name)
			},
			wantEvent: "TokenSecretCreated",
		},
		{
			name:                "token type with a SecretLabelSelector sets the label",
			secretLabelSelector: "konghq.com/some-selector",
			apiAuth:             minimalAPIAuth(),
			check: func(t *testing.T, secret *corev1.Secret, c client.Client) {
				assert.Equal(t, "true", secret.Labels["konghq.com/some-selector"])
			},
			wantEvent: "TokenSecretCreated",
		},
		{
			name: "secretRef type in the same namespace returns the referenced name and deletes a stale generated Secret",
			apiAuth: &konnectv1alpha1.KonnectAPIAuthConfiguration{
				Namespace: testMCPServerNamespace, Name: "api-auth",
				Spec: konnectv1alpha1.KonnectAPIAuthConfigurationSpec{
					Type:      konnectv1alpha1.KonnectAPIAuthTypeSecretRef,
					SecretRef: &corev1.SecretReference{Name: "user-provided-secret"},
				},
			},
			seed: []client.Object{tokenSecret(mcpDataPlane)},
			check: func(t *testing.T, secret *corev1.Secret, c client.Client) {
				assert.Equal(t, "user-provided-secret", secret.Name)
				assert.Equal(t, testMCPServerNamespace, secret.Namespace)

				stale := tokenSecret(mcpDataPlane)
				err := c.Get(t.Context(), client.ObjectKeyFromObject(stale), stale)
				assert.True(t, apierrors.IsNotFound(err), "stale generated Token Secret should have been deleted, got err: %v", err)
			},
		},
		{
			name: "secretRef type in a different namespace is rejected",
			apiAuth: &konnectv1alpha1.KonnectAPIAuthConfiguration{
				Namespace: testMCPServerNamespace, Name: "api-auth",
				Spec: konnectv1alpha1.KonnectAPIAuthConfigurationSpec{
					Type:      konnectv1alpha1.KonnectAPIAuthTypeSecretRef,
					SecretRef: &corev1.SecretReference{Name: "other-ns-secret", Namespace: "other-ns"},
				},
			},
			wantErr: true,
		},
		{
			name: "unsupported auth type returns an error",
			apiAuth: &konnectv1alpha1.KonnectAPIAuthConfiguration{
				Namespace: testMCPServerNamespace, Name: "api-auth",
				Spec: konnectv1alpha1.KonnectAPIAuthConfigurationSpec{Type: "bogus"},
			},
			wantErr: true,
		},
		{
			name:    "second identical call is a no-op and records no event",
			apiAuth: minimalAPIAuth(),
			prepareRecorder: func(t *testing.T, r *MCPServerDataPlaneReconciler, rec *events.FakeRecorder) {
				_, err := r.ensureTokenSecret(t.Context(), logr.Discard(), mcpDataPlane, minimalAPIAuth())
				require.NoError(t, err)
				<-rec.Events // drain TokenSecretCreated
			},
		},
		{
			name:    "apply error is propagated and TokenSecretFailed event is recorded",
			apiAuth: minimalAPIAuth(),
			buildClient: func(base client.WithWatch) client.Client {
				return interceptor.NewClient(base, interceptor.Funcs{
					Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
						return assert.AnError
					},
				})
			},
			wantErr:   true,
			wantEvent: "TokenSecretFailed",
		},
	}

	for _, testcase := range tests {
		t.Run(testcase.name, func(t *testing.T) {
			recorder := events.NewFakeRecorder(10)
			builder := fake.NewClientBuilder().WithScheme(scheme).WithReturnManagedFields()
			if len(testcase.seed) > 0 {
				builder = builder.WithObjects(testcase.seed...)
			}
			base := builder.Build()
			buildClient := testcase.buildClient
			if buildClient == nil {
				buildClient = func(base client.WithWatch) client.Client { return base }
			}
			r := &MCPServerDataPlaneReconciler{
				Client:              buildClient(base),
				TypeConverter:       tc,
				eventRecorder:       recorder,
				SecretLabelSelector: testcase.secretLabelSelector,
			}

			if testcase.prepareRecorder != nil {
				testcase.prepareRecorder(t, r, recorder)
			}

			secret, err := r.ensureTokenSecret(t.Context(), logr.Discard(), mcpDataPlane, testcase.apiAuth)

			if testcase.wantErr {
				require.Error(t, err)
				assert.Nil(t, secret)
			} else {
				require.NoError(t, err)
				require.NotNil(t, secret)
			}

			if testcase.check != nil {
				testcase.check(t, secret, r.Client)
			}

			if testcase.wantEvent != "" {
				select {
				case event := <-recorder.Events:
					assert.Contains(t, event, testcase.wantEvent)
				default:
					t.Errorf("expected event containing %q but channel was empty", testcase.wantEvent)
				}
			} else {
				assert.Empty(t, recorder.Events, "expected no events but got %d", len(recorder.Events))
			}
		})
	}
}

func Test_ensureService(t *testing.T) {
	scheme := managerscheme.Get()
	tc := managedfields.NewDeducedTypeConverter()
	mcpDataPlane := minimalMCPServerDataPlane()

	tests := []struct {
		name            string
		buildClient     func(base client.WithWatch) client.Client
		prepareRecorder func(t *testing.T, r *MCPServerDataPlaneReconciler, rec *events.FakeRecorder)
		wantErr         bool
		wantEvent       string
	}{
		{
			name:        "first call creates service and records ServiceCreated event",
			buildClient: func(base client.WithWatch) client.Client { return base },
			wantEvent:   "ServiceCreated",
		},
		{
			name:        "second call after content change records ServiceUpdated event",
			buildClient: func(base client.WithWatch) client.Client { return base },
			prepareRecorder: func(t *testing.T, r *MCPServerDataPlaneReconciler, rec *events.FakeRecorder) {
				_ = r.ensureService(t.Context(), logr.Discard(), mcpDataPlane)
				<-rec.Events
			},
			wantEvent: "ServiceUpdated",
		},
		{
			name: "apply error is propagated and ServiceFailed event is recorded",
			buildClient: func(base client.WithWatch) client.Client {
				return interceptor.NewClient(base, interceptor.Funcs{
					Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
						return assert.AnError
					},
				})
			},
			wantErr:   true,
			wantEvent: "ServiceFailed",
		},
	}

	for _, testcase := range tests {
		t.Run(testcase.name, func(t *testing.T) {
			recorder := events.NewFakeRecorder(10)
			base := fake.NewClientBuilder().WithScheme(scheme).Build()
			r := &MCPServerDataPlaneReconciler{
				Client:        testcase.buildClient(base),
				TypeConverter: tc,
				eventRecorder: recorder,
			}

			if testcase.prepareRecorder != nil {
				testcase.prepareRecorder(t, r, recorder)
			}

			err := r.ensureService(t.Context(), logr.Discard(), mcpDataPlane)

			if testcase.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			if testcase.wantEvent != "" {
				select {
				case event := <-recorder.Events:
					assert.Contains(t, event, testcase.wantEvent)
				default:
					t.Errorf("expected event containing %q but channel was empty", testcase.wantEvent)
				}
			} else {
				assert.Empty(t, recorder.Events, "expected no events but got %d", len(recorder.Events))
			}
		})
	}
}

func Test_generateDeployment(t *testing.T) {
	mcpDataPlane := minimalMCPServerDataPlane()
	apiAuth := minimalAPIAuth()
	metadata := mcpServerMetadataWithContainers()

	tokenSecret := tokenSecret(mcpDataPlane)
	deploy := generateDeployment(logr.Discard(), mcpDataPlane, metadata, tokenSecret, apiAuth.Spec.ServerURL)

	nn := generateWorkloadNN(mcpDataPlane)
	assert.Equal(t, nn.Name, deploy.Name)
	assert.Equal(t, nn.Namespace, deploy.Namespace)
	require.Len(t, deploy.Spec.Template.Spec.InitContainers, 1)
	assert.Equal(t, "init-image:latest", deploy.Spec.Template.Spec.InitContainers[0].Image)
	assert.Contains(t, deploy.Spec.Template.Spec.InitContainers[0].Args, "-cp-id")
	assert.Contains(t, deploy.Spec.Template.Spec.InitContainers[0].Args, metadata.ControlPlaneID)
	assert.Contains(t, deploy.Spec.Template.Spec.InitContainers[0].Args, "-mcp-server-id")
	assert.Contains(t, deploy.Spec.Template.Spec.InitContainers[0].Args, metadata.MCPServerID)
	require.Len(t, deploy.Spec.Template.Spec.Containers, 1)
	assert.Equal(t, "mcp-image:latest", deploy.Spec.Template.Spec.Containers[0].Image)
	require.Len(t, deploy.OwnerReferences, 1)
	assert.Equal(t, mcpDataPlane.Name, deploy.OwnerReferences[0].Name)
}

func Test_generateDeployment_SecurityContext(t *testing.T) {
	mcpDataPlane := minimalMCPServerDataPlane()
	apiAuth := minimalAPIAuth()
	metadata := mcpServerMetadataWithContainers()

	tokenSecret := tokenSecret(mcpDataPlane)
	deploy := generateDeployment(logr.Discard(), mcpDataPlane, metadata, tokenSecret, apiAuth.Spec.ServerURL)

	expectedSecurityContext := &corev1.SecurityContext{
		AllowPrivilegeEscalation: new(false),
		ReadOnlyRootFilesystem:   new(true),
		RunAsNonRoot:             new(true),
		RunAsUser:                new(int64(65532)),
		RunAsGroup:               new(int64(65532)),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{"ALL"},
		},
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}

	require.Len(t, deploy.Spec.Template.Spec.InitContainers, 1)
	initContainer := deploy.Spec.Template.Spec.InitContainers[0]
	assert.Equal(t, expectedSecurityContext, initContainer.SecurityContext)

	require.Len(t, deploy.Spec.Template.Spec.Containers, 1)
	mainContainer := deploy.Spec.Template.Spec.Containers[0]
	assert.Equal(t, expectedSecurityContext, mainContainer.SecurityContext)

	// Hardening the MCP Server containers must not add any volume mounts, env
	// vars nor Pod volumes on top of the ones the operator sets itself: the
	// containers don't run Kong Gateway, so they need neither /tmp nor
	// /var/kong (and thus no KONG_PREFIX).
	assert.Equal(t, []corev1.VolumeMount{
		{Name: "mcp-server-code", MountPath: "/mcp-server"},
	}, initContainer.VolumeMounts)
	assert.Equal(t, []corev1.EnvVar{patEnvVarFromAuth(tokenSecret)}, initContainer.Env)

	assert.Equal(t, []corev1.VolumeMount{
		{Name: "mcp-server-code", MountPath: "/mcp-server"},
	}, mainContainer.VolumeMounts)
	assert.Empty(t, mainContainer.Env)

	assert.Equal(t, []corev1.Volume{
		{Name: "mcp-server-code", EmptyDir: &corev1.EmptyDirVolumeSource{}},
	}, deploy.Spec.Template.Spec.Volumes)
}

func Test_generateDeployment_LabelsAndAnnotations(t *testing.T) {
	mcpDataPlane := minimalMCPServerDataPlane()
	mcpDataPlane.Spec.Deployment = &mcpv1alpha1.DeploymentOptions{
		Labels: map[string]string{
			"team":                               "platform",
			consts.GatewayOperatorManagedByLabel: "should-not-override-base-label",
		},
		Annotations: map[string]string{
			"team-contact":                "platform@konghq.com",
			mcpServerVersionAnnotationKey: "should-not-override-version-annotation",
		},
	}
	apiAuth := minimalAPIAuth()
	metadata := mcpServerMetadataWithContainers()

	tokenSecret := tokenSecret(mcpDataPlane)
	deploy := generateDeployment(logr.Discard(), mcpDataPlane, metadata, tokenSecret, apiAuth.Spec.ServerURL)

	assert.Equal(t, "platform", deploy.Labels["team"])
	assert.Equal(t, consts.MCPServerManagedByLabelValue, deploy.Labels[consts.GatewayOperatorManagedByLabel],
		"reserved label key must remain operator-managed")
	assert.Equal(t, "platform@konghq.com", deploy.Annotations["team-contact"])
	assert.Equal(t, metadata.Version, deploy.Annotations[mcpServerVersionAnnotationKey],
		"reserved annotation key must remain operator-managed")

	// The Pod template must be unaffected by Deployment-level labels/annotations.
	assert.NotContains(t, deploy.Spec.Template.Labels, "team")
	assert.NotContains(t, deploy.Spec.Template.Annotations, "team-contact")
}

func Test_generateDeployment_ContainerResources(t *testing.T) {
	mcpDataPlane := minimalMCPServerDataPlane()
	mcpDataPlane.Spec.Deployment = &mcpv1alpha1.DeploymentOptions{
		PodTemplateSpec: mcpv1alpha1.MCPServerDataPlanePodTemplateSpec{
			Spec: mcpv1alpha1.MCPServerDataPlanePodSpec{
				Containers: []mcpv1alpha1.MCPServerDataPlaneContainer{
					{
						Name: consts.MCPServerDataPlaneContainerName,
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("250m"),
								corev1.ResourceMemory: resource.MustParse("256Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("2"),
								corev1.ResourceMemory: resource.MustParse("1Gi"),
							},
						},
					},
					{
						Name: consts.MCPServerDataPlaneInitContainerName,
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU: resource.MustParse("50m"),
							},
						},
					},
					{
						// A name that doesn't match any container the operator manages must be ignored.
						Name: "does-not-exist",
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU: resource.MustParse("1"),
							},
						},
					},
				},
			},
		},
	}
	apiAuth := minimalAPIAuth()
	metadata := mcpServerMetadataWithContainers()

	tokenSecret := tokenSecret(mcpDataPlane)
	deploy := generateDeployment(logr.Discard(), mcpDataPlane, metadata, tokenSecret, apiAuth.Spec.ServerURL)

	require.Len(t, deploy.Spec.Template.Spec.Containers, 1)
	mainContainer := deploy.Spec.Template.Spec.Containers[0]
	assert.Equal(t, resource.MustParse("250m"), mainContainer.Resources.Requests[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("256Mi"), mainContainer.Resources.Requests[corev1.ResourceMemory])
	assert.Equal(t, resource.MustParse("2"), mainContainer.Resources.Limits[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("1Gi"), mainContainer.Resources.Limits[corev1.ResourceMemory])

	require.Len(t, deploy.Spec.Template.Spec.InitContainers, 1)
	initContainer := deploy.Spec.Template.Spec.InitContainers[0]
	assert.Equal(t, resource.MustParse("50m"), initContainer.Resources.Requests[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("500m"), initContainer.Resources.Limits[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("256Mi"), initContainer.Resources.Limits[corev1.ResourceMemory])
}

func Test_generateDeployment_PodTemplateLabelsAndAnnotations(t *testing.T) {
	mcpDataPlane := minimalMCPServerDataPlane()
	mcpDataPlane.Spec.Deployment = &mcpv1alpha1.DeploymentOptions{
		PodTemplateSpec: mcpv1alpha1.MCPServerDataPlanePodTemplateSpec{
			Metadata: mcpv1alpha1.MCPServerDataPlanePodTemplateSpecMetadata{
				Labels: map[string]string{
					"team": "platform",
					"app":  "should-not-override-selector-label",
				},
				Annotations: map[string]string{
					"team-contact":                "platform@konghq.com",
					mcpServerVersionAnnotationKey: "should-not-override-version-annotation",
				},
			},
		},
	}
	apiAuth := minimalAPIAuth()
	metadata := mcpServerMetadataWithContainers()

	tokenSecret := tokenSecret(mcpDataPlane)
	deploy := generateDeployment(logr.Discard(), mcpDataPlane, metadata, tokenSecret, apiAuth.Spec.ServerURL)

	assert.Equal(t, "platform", deploy.Spec.Template.Labels["team"])
	assert.Equal(t, generateWorkloadNN(mcpDataPlane).Name, deploy.Spec.Template.Labels["app"],
		"reserved pod label key must remain operator-managed")
	assert.Equal(t, "platform@konghq.com", deploy.Spec.Template.Annotations["team-contact"])
	assert.Equal(t, metadata.Version, deploy.Spec.Template.Annotations[mcpServerVersionAnnotationKey],
		"reserved pod annotation key must remain operator-managed")

	// The selector must stay untouched by pod template labels.
	assert.Equal(t, map[string]string{"app": generateWorkloadNN(mcpDataPlane).Name}, deploy.Spec.Selector.MatchLabels)

	// The Deployment's own metadata must be unaffected by Pod template labels/annotations.
	assert.NotContains(t, deploy.Labels, "team")
	assert.NotContains(t, deploy.Annotations, "team-contact")
}

func Test_generateDeployment_SignalAnnotations(t *testing.T) {
	mcpDataPlane := minimalMCPServerDataPlane()
	apiAuth := minimalAPIAuth()
	tokenSecret := tokenSecret(mcpDataPlane)

	t.Run("no signal seen yet: no signal annotations on Deployment or pod template", func(t *testing.T) {
		metadata := mcpServerMetadataWithContainers()
		deploy := generateDeployment(logr.Discard(), mcpDataPlane, metadata, tokenSecret, apiAuth.Spec.ServerURL)

		assert.NotContains(t, deploy.Annotations, mcpSignalOffsetAnnotationKey)
		assert.NotContains(t, deploy.Annotations, mcpSignalVersionAnnotationKey)
		assert.NotContains(t, deploy.Spec.Template.Annotations, mcpSignalOffsetAnnotationKey)
		assert.NotContains(t, deploy.Spec.Template.Annotations, mcpSignalVersionAnnotationKey)
	})

	t.Run("signal is stamped on Deployment and pod template", func(t *testing.T) {
		metadata := mcpServerMetadataWithContainers()
		metadata.SignalOffset = "off-1"
		metadata.SignalVersion = "sig-v1"
		deploy := generateDeployment(logr.Discard(), mcpDataPlane, metadata, tokenSecret, apiAuth.Spec.ServerURL)

		assert.Equal(t, "off-1", deploy.Annotations[mcpSignalOffsetAnnotationKey])
		assert.Equal(t, "sig-v1", deploy.Annotations[mcpSignalVersionAnnotationKey])
		assert.Equal(t, "off-1", deploy.Spec.Template.Annotations[mcpSignalOffsetAnnotationKey])
		assert.Equal(t, "sig-v1", deploy.Spec.Template.Annotations[mcpSignalVersionAnnotationKey])
	})

	t.Run("a changed signal changes the pod template, triggering a rollout", func(t *testing.T) {
		before := mcpServerMetadataWithContainers()
		before.SignalOffset, before.SignalVersion = "off-1", "sig-v1"
		after := mcpServerMetadataWithContainers()
		after.SignalOffset, after.SignalVersion = "off-2", "sig-v1"

		deployBefore := generateDeployment(logr.Discard(), mcpDataPlane, before, tokenSecret, apiAuth.Spec.ServerURL)
		deployAfter := generateDeployment(logr.Discard(), mcpDataPlane, after, tokenSecret, apiAuth.Spec.ServerURL)

		assert.NotEqual(t, deployBefore.Spec.Template.Annotations, deployAfter.Spec.Template.Annotations)
	})

	t.Run("user cannot override signal annotations via spec.deployment or podTemplateSpec", func(t *testing.T) {
		metadata := mcpServerMetadataWithContainers()
		metadata.SignalOffset, metadata.SignalVersion = "off-1", "sig-v1"

		dp := minimalMCPServerDataPlane()
		dp.Spec.Deployment = &mcpv1alpha1.DeploymentOptions{
			Annotations: map[string]string{
				mcpSignalOffsetAnnotationKey:  "user-supplied",
				mcpSignalVersionAnnotationKey: "user-supplied",
			},
			PodTemplateSpec: mcpv1alpha1.MCPServerDataPlanePodTemplateSpec{
				Metadata: mcpv1alpha1.MCPServerDataPlanePodTemplateSpecMetadata{
					Annotations: map[string]string{
						mcpSignalOffsetAnnotationKey:  "user-supplied",
						mcpSignalVersionAnnotationKey: "user-supplied",
					},
				},
			},
		}
		deploy := generateDeployment(logr.Discard(), dp, metadata, tokenSecret, apiAuth.Spec.ServerURL)

		assert.Equal(t, "off-1", deploy.Annotations[mcpSignalOffsetAnnotationKey])
		assert.Equal(t, "sig-v1", deploy.Annotations[mcpSignalVersionAnnotationKey])
		assert.Equal(t, "off-1", deploy.Spec.Template.Annotations[mcpSignalOffsetAnnotationKey])
		assert.Equal(t, "sig-v1", deploy.Spec.Template.Annotations[mcpSignalVersionAnnotationKey])
	})
}

// infoCountSink is a minimal logr.LogSink that counts Info() calls.
type infoCountSink struct{ count *int }

func (s infoCountSink) Init(logr.RuntimeInfo)             {}
func (s infoCountSink) Enabled(int) bool                  { return true }
func (s infoCountSink) Info(_ int, _ string, _ ...any)    { *s.count++ }
func (s infoCountSink) Error(_ error, _ string, _ ...any) {}
func (s infoCountSink) WithValues(_ ...any) logr.LogSink  { return s }
func (s infoCountSink) WithName(_ string) logr.LogSink    { return s }

func Test_addAnnotationsForMCPServerDataPlaneDeployment(t *testing.T) {
	testCases := []struct {
		name                string
		existingAnnotations map[string]string
		specAnnotations     map[string]string
		expectedAnnotations map[string]string
		expectedInfoCount   int
	}{
		{
			name:                "no-op when MCPServerDataPlane has no deployment annotations",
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
				mcpServerVersionAnnotationKey:    "should-not-be-settable-by-user",
			},
			expectedAnnotations: map[string]string{"safe": "val"},
			expectedInfoCount:   2,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mcpDataPlane := &mcpv1alpha1.MCPServerDataPlane{
				Spec: mcpv1alpha1.MCPServerDataPlaneSpec{
					Deployment: &mcpv1alpha1.DeploymentOptions{Annotations: tc.specAnnotations},
				},
			}
			deployment := &appsv1.Deployment{Annotations: tc.existingAnnotations}
			var infoCount int
			addAnnotationsForMCPServerDataPlaneDeployment(logr.New(infoCountSink{count: &infoCount}), deployment, mcpDataPlane)
			require.Equal(t, tc.expectedAnnotations, deployment.Annotations)
			assert.Equal(t, tc.expectedInfoCount, infoCount)
		})
	}
}

func Test_addLabelsForMCPServerDataPlaneDeployment(t *testing.T) {
	testCases := []struct {
		name              string
		existingLabels    map[string]string
		specLabels        map[string]string
		expectedLabels    map[string]string
		expectedInfoCount int
	}{
		{
			name:           "no-op when MCPServerDataPlane has no deployment labels",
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
			specLabels:        map[string]string{"safe": "val", "app": "should-not-override-selector-label"},
			expectedLabels:    map[string]string{"safe": "val"},
			expectedInfoCount: 1,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mcpDataPlane := &mcpv1alpha1.MCPServerDataPlane{
				Spec: mcpv1alpha1.MCPServerDataPlaneSpec{
					Deployment: &mcpv1alpha1.DeploymentOptions{Labels: tc.specLabels},
				},
			}
			deployment := &appsv1.Deployment{Labels: tc.existingLabels}
			var infoCount int
			addLabelsForMCPServerDataPlaneDeployment(logr.New(infoCountSink{count: &infoCount}), deployment, mcpDataPlane)
			require.Equal(t, tc.expectedLabels, deployment.Labels)
			assert.Equal(t, tc.expectedInfoCount, infoCount)
		})
	}
}

func Test_addPodTemplateMetadataForMCPServerDataPlane(t *testing.T) {
	testCases := []struct {
		name                string
		deployment          *mcpv1alpha1.DeploymentOptions
		existingLabels      map[string]string
		existingAnnotations map[string]string
		expectedLabels      map[string]string
		expectedAnnotations map[string]string
		expectedInfoCount   int
	}{
		{
			name:                "no-op when MCPServerDataPlane has no deployment options",
			deployment:          nil,
			existingLabels:      map[string]string{"existing": "val"},
			existingAnnotations: map[string]string{"existing": "val"},
			expectedLabels:      map[string]string{"existing": "val"},
			expectedAnnotations: map[string]string{"existing": "val"},
		},
		{
			name:                "no-op when podTemplateSpec metadata is empty",
			deployment:          &mcpv1alpha1.DeploymentOptions{},
			existingLabels:      map[string]string{"existing": "val"},
			existingAnnotations: map[string]string{"existing": "val"},
			expectedLabels:      map[string]string{"existing": "val"},
			expectedAnnotations: map[string]string{"existing": "val"},
		},
		{
			name: "new keys merged, conflicting keys overridden",
			deployment: &mcpv1alpha1.DeploymentOptions{
				PodTemplateSpec: mcpv1alpha1.MCPServerDataPlanePodTemplateSpec{
					Metadata: mcpv1alpha1.MCPServerDataPlanePodTemplateSpecMetadata{
						Labels:      map[string]string{"new": "val", "conflict": "new"},
						Annotations: map[string]string{"new": "val", "conflict": "new"},
					},
				},
			},
			existingLabels:      map[string]string{"existing": "val", "conflict": "old"},
			existingAnnotations: map[string]string{"existing": "val", "conflict": "old"},
			expectedLabels:      map[string]string{"existing": "val", "new": "val", "conflict": "new"},
			expectedAnnotations: map[string]string{"existing": "val", "new": "val", "conflict": "new"},
		},
		{
			name: "nil existing labels and annotations initialized correctly",
			deployment: &mcpv1alpha1.DeploymentOptions{
				PodTemplateSpec: mcpv1alpha1.MCPServerDataPlanePodTemplateSpec{
					Metadata: mcpv1alpha1.MCPServerDataPlanePodTemplateSpecMetadata{
						Labels:      map[string]string{"k": "v"},
						Annotations: map[string]string{"k": "v"},
					},
				},
			},
			expectedLabels:      map[string]string{"k": "v"},
			expectedAnnotations: map[string]string{"k": "v"},
		},
		{
			name: "reserved keys are dropped and a warning is logged",
			deployment: &mcpv1alpha1.DeploymentOptions{
				PodTemplateSpec: mcpv1alpha1.MCPServerDataPlanePodTemplateSpec{
					Metadata: mcpv1alpha1.MCPServerDataPlanePodTemplateSpecMetadata{
						Labels: map[string]string{
							"safe": "val",
							"app":  "should-not-override-selector-label",
						},
						Annotations: map[string]string{
							"safe":                           "val",
							consts.OperatorLabelPrefix + "x": "val",
							mcpServerVersionAnnotationKey:    "should-not-be-settable-by-user",
						},
					},
				},
			},
			expectedLabels:      map[string]string{"safe": "val"},
			expectedAnnotations: map[string]string{"safe": "val"},
			expectedInfoCount:   3,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mcpDataPlane := &mcpv1alpha1.MCPServerDataPlane{
				Spec: mcpv1alpha1.MCPServerDataPlaneSpec{Deployment: tc.deployment},
			}
			deployment := &appsv1.Deployment{
				Spec: appsv1.DeploymentSpec{
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Labels:      tc.existingLabels,
							Annotations: tc.existingAnnotations,
						},
					},
				},
			}
			var infoCount int
			addPodTemplateMetadataForMCPServerDataPlane(logr.New(infoCountSink{count: &infoCount}), deployment, mcpDataPlane)
			require.Equal(t, tc.expectedLabels, deployment.Spec.Template.Labels)
			require.Equal(t, tc.expectedAnnotations, deployment.Spec.Template.Annotations)
			assert.Equal(t, tc.expectedInfoCount, infoCount)
		})
	}
}

func Test_generateDeployment_Replicas(t *testing.T) {
	apiAuth := minimalAPIAuth()
	metadata := mcpServerMetadataWithContainers()

	tests := []struct {
		name       string
		deployment *mcpv1alpha1.DeploymentOptions
		want       int32
	}{
		{
			name:       "no deployment options defaults to 1 replica",
			deployment: nil,
			want:       1,
		},
		{
			name: "explicit replicas",
			deployment: &mcpv1alpha1.DeploymentOptions{
				Replicas: new(int32(3)),
			},
			want: 3,
		},
		{
			name:       "nil replicas defaults to 1",
			deployment: &mcpv1alpha1.DeploymentOptions{},
			want:       1,
		},
		{
			name: "HPA active without minReplicas seeds HPA default of 1",
			deployment: &mcpv1alpha1.DeploymentOptions{
				Replicas: new(int32(3)),
				Scaling: &mcpv1alpha1.Scaling{
					HorizontalScaling: &mcpv1alpha1.HorizontalScaling{MaxReplicas: 5},
				},
			},
			want: 1,
		},
		{
			name: "HPA active with minReplicas seeds replicas from it",
			deployment: &mcpv1alpha1.DeploymentOptions{
				Scaling: &mcpv1alpha1.Scaling{
					HorizontalScaling: &mcpv1alpha1.HorizontalScaling{MaxReplicas: 5, MinReplicas: new(int32(2))},
				},
			},
			want: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mcpDataPlane := minimalMCPServerDataPlane()
			mcpDataPlane.Spec.Deployment = tc.deployment

			tokenSecret := tokenSecret(mcpDataPlane)
			deploy := generateDeployment(logr.Discard(), mcpDataPlane, metadata, tokenSecret, apiAuth.Spec.ServerURL)

			require.NotNil(t, deploy.Spec.Replicas)
			assert.Equal(t, tc.want, *deploy.Spec.Replicas)
		})
	}
}

func Test_generateService(t *testing.T) {
	mcpDataPlane := minimalMCPServerDataPlane()
	svc := generateService(mcpDataPlane)

	nn := generateWorkloadNN(mcpDataPlane)
	assert.Equal(t, nn.Name, svc.Name)
	assert.Equal(t, nn.Namespace, svc.Namespace)
	require.Len(t, svc.Spec.Ports, 1)
	require.Len(t, svc.OwnerReferences, 1)
	assert.Equal(t, mcpDataPlane.Name, svc.OwnerReferences[0].Name)
}

func Test_patEnvVarFromAuth(t *testing.T) {
	secret := tokenSecret(minimalMCPServerDataPlane())
	env := patEnvVarFromAuth(secret)
	assert.Equal(t, "PAT", env.Name)
	require.NotNil(t, env.ValueFrom)
	require.NotNil(t, env.ValueFrom.SecretKeyRef)
	assert.Equal(t, secret.Name, env.ValueFrom.SecretKeyRef.Name)
	assert.Equal(t, konnectcontroller.SecretTokenKey, env.ValueFrom.SecretKeyRef.Key)
}

func Test_ensureDeployment_MarketplaceLabel(t *testing.T) {
	scheme := managerscheme.Get()
	tc := managedfields.NewDeducedTypeConverter()
	mcpDataPlane := minimalMCPServerDataPlane()
	apiAuth := minimalAPIAuth()

	testCases := []struct {
		name          string
		marketplace   marketplace.Labeler
		expectPresent bool
	}{
		{
			name:          "labeler disabled: no label set",
			marketplace:   marketplace.NewLabeler(false),
			expectPresent: false,
		},
		{
			name:          "labeler enabled: hybrid value set (MCPServer data planes consume Konnect)",
			marketplace:   marketplace.NewLabeler(true),
			expectPresent: true,
		},
	}

	for _, tC := range testCases {
		t.Run(tC.name, func(t *testing.T) {
			r := &MCPServerDataPlaneReconciler{
				Client:        fake.NewClientBuilder().WithScheme(scheme).Build(),
				TypeConverter: tc,
				eventRecorder: events.NewFakeRecorder(10),
				Marketplace:   tC.marketplace,
			}

			ts := tokenSecret(mcpDataPlane)
			deploy, err := r.ensureDeployment(t.Context(), logr.Discard(), mcpDataPlane, mcpServerMetadataWithContainers(), apiAuth.Spec.ServerURL, ts)
			require.NoError(t, err)
			require.NotNil(t, deploy)

			if tC.expectPresent {
				require.Equal(t, marketplace.ValueKonnectHybrid, deploy.Spec.Template.Labels[marketplace.LabelKey])
			} else {
				require.NotContains(t, deploy.Spec.Template.Labels, marketplace.LabelKey)
			}
		})
	}
}
