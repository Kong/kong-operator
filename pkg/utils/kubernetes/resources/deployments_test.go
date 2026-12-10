package resources

import (
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	"github.com/kong/kong-operator/v2/pkg/consts"
)

func TestGenerateNewDeploymentForDataPlane(t *testing.T) {
	const (
		dataplaneImage = "kong:3.0"
	)

	tests := []struct {
		name      string
		dataplane *operatorv1beta1.DataPlane
		testFunc  func(t *testing.T, deploymentSpec *appsv1.DeploymentSpec)
	}{
		{
			name: "without resources specified we get the defaults",
			dataplane: &operatorv1beta1.DataPlane{
				APIVersion: "gateway-operator.konghq.com/v1beta1",
				Kind:       "DataPlane",
				Name:       "1",
				Namespace:  "test-namespace",
			},
			testFunc: func(t *testing.T, deploymentSpec *appsv1.DeploymentSpec) {
				require.Len(t, deploymentSpec.Template.Spec.Containers, 1)
				container := deploymentSpec.Template.Spec.Containers[0]
				require.Equal(t, []corev1.ContainerPort{
					{Name: "proxy", ContainerPort: 8000, Protocol: corev1.ProtocolTCP},
					{Name: "proxy-ssl", ContainerPort: 8443, Protocol: corev1.ProtocolTCP},
					{Name: "metrics", ContainerPort: 8100, Protocol: corev1.ProtocolTCP},
					{Name: "admin-ssl", ContainerPort: 8444, Protocol: corev1.ProtocolTCP},
				}, container.Ports)
				expectedResources := *DefaultDataPlaneResources()
				if !ResourceRequirementsEqual(expectedResources, container.Resources) {
					require.Equal(t, expectedResources, container.Resources)
				}

				require.Nil(t, container.SecurityContext)
			},
		},
		{
			name: "with hardening opted in, security context is applied",
			dataplane: &operatorv1beta1.DataPlane{
				APIVersion: "gateway-operator.konghq.com/v1beta1",
				Kind:       "DataPlane",
				Name:       "1",
				Namespace:  "test-namespace",
				Spec: operatorv1beta1.DataPlaneSpec{
					DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
						Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
							Hardened: commonv1alpha1.HardeningStateEnabled,
						},
					},
				},
			},
			testFunc: func(t *testing.T, deploymentSpec *appsv1.DeploymentSpec) {
				require.Len(t, deploymentSpec.Template.Spec.Containers, 1)
				container := deploymentSpec.Template.Spec.Containers[0]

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
			},
		},
		{
			name: "with CPU resources specified we get merged resources",
			dataplane: &operatorv1beta1.DataPlane{
				APIVersion: "gateway-operator.konghq.com/v1beta1",
				Kind:       "DataPlane",
				Name:       "1",
				Namespace:  "test-namespace",
				Spec: operatorv1beta1.DataPlaneSpec{
					DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
						Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv1beta1.DeploymentOptions{
								PodTemplateSpec: &corev1.PodTemplateSpec{
									Spec: corev1.PodSpec{
										Containers: []corev1.Container{{
											Name: consts.DataPlaneProxyContainerName,
											Resources: corev1.ResourceRequirements{
												Requests: corev1.ResourceList{
													corev1.ResourceCPU: resource.MustParse("100m"),
												},
												Limits: corev1.ResourceList{
													corev1.ResourceCPU: resource.MustParse("1000m"),
												},
											},
										}},
									},
								},
							},
						},
					},
				},
			},
			testFunc: func(t *testing.T, deploymentSpec *appsv1.DeploymentSpec) {
				require.Len(t, deploymentSpec.Template.Spec.Containers, 1)
				container := deploymentSpec.Template.Spec.Containers[0]
				expectedResources := *DefaultDataPlaneResources()

				// templated data gets merged on top of the defaults, verify that
				expectedResources.Requests["cpu"] = resource.MustParse("100m")
				expectedResources.Limits["cpu"] = resource.MustParse("1000m")

				if !ResourceRequirementsEqual(expectedResources, container.Resources) {
					require.Equal(t, expectedResources, container.Resources)
				}
			},
		},
		{
			name: "with Memory resources specified",
			dataplane: &operatorv1beta1.DataPlane{
				APIVersion: "gateway-operator.konghq.com/v1beta1",
				Kind:       "DataPlane",
				Name:       "1",
				Namespace:  "test-namespace",
				Spec: operatorv1beta1.DataPlaneSpec{
					DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
						Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv1beta1.DeploymentOptions{
								PodTemplateSpec: &corev1.PodTemplateSpec{
									Spec: corev1.PodSpec{
										Containers: []corev1.Container{{
											Name: consts.DataPlaneProxyContainerName,
											Resources: corev1.ResourceRequirements{
												Requests: corev1.ResourceList{
													corev1.ResourceMemory: resource.MustParse("2Gi"),
												},
												Limits: corev1.ResourceList{
													corev1.ResourceMemory: resource.MustParse("4Gi"),
												},
											},
										}},
									},
								},
							},
						},
					},
				},
			},
			testFunc: func(t *testing.T, deploymentSpec *appsv1.DeploymentSpec) {
				require.Len(t, deploymentSpec.Template.Spec.Containers, 1)
				container := deploymentSpec.Template.Spec.Containers[0]
				expectedResources := *DefaultDataPlaneResources()

				// templated data gets merged on top of the defaults, verify that
				expectedResources.Requests["memory"] = resource.MustParse("2Gi")
				expectedResources.Limits["memory"] = resource.MustParse("4Gi")

				if !ResourceRequirementsEqual(expectedResources, container.Resources) {
					require.Equal(t, expectedResources, container.Resources)
				}
			},
		},
		// NOTE: Currently, the generation code doesn't code doesn't apply any
		// patches. This is now handled in &StrategicMergePatchPodTemplateSpec()
		// hence the tests here are mostly unnecessary. Leaving one as a sanity check.
		{
			name: "with Pod labels specified",
			dataplane: &operatorv1beta1.DataPlane{
				APIVersion: "gateway-operator.konghq.com/v1beta1",
				Kind:       "DataPlane",
				Name:       "dataplane-name",
				Namespace:  "test-namespace",
				Spec: operatorv1beta1.DataPlaneSpec{
					DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
						Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv1beta1.DeploymentOptions{
								PodTemplateSpec: &corev1.PodTemplateSpec{
									Labels: map[string]string{
										"label-a": "value-a",
									},
									Spec: corev1.PodSpec{
										Containers: []corev1.Container{{
											Resources: corev1.ResourceRequirements{
												Requests: corev1.ResourceList{
													corev1.ResourceMemory: resource.MustParse("256Mi"),
												},
												Limits: corev1.ResourceList{
													corev1.ResourceMemory: resource.MustParse("1024Mi"),
												},
											},
										}},
									},
								},
							},
						},
					},
				},
			},
			testFunc: func(t *testing.T, deploymentSpec *appsv1.DeploymentSpec) {
				require.Equal(t,
					map[string]string{
						"app":     "dataplane-name",
						"label-a": "value-a",
					},
					deploymentSpec.Template.Labels,
				)
			},
		},
		{
			name: "with Affinity specified",
			dataplane: &operatorv1beta1.DataPlane{
				APIVersion: "gateway-operator.konghq.com/v1beta1",
				Kind:       "DataPlane",
				Name:       "dataplane-name",
				Namespace:  "test-namespace",
				Spec: operatorv1beta1.DataPlaneSpec{
					DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
						Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv1beta1.DeploymentOptions{
								PodTemplateSpec: &corev1.PodTemplateSpec{
									Spec: corev1.PodSpec{
										Affinity: &corev1.Affinity{
											NodeAffinity: &corev1.NodeAffinity{
												RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
													NodeSelectorTerms: []corev1.NodeSelectorTerm{
														{
															MatchFields: []corev1.NodeSelectorRequirement{
																{
																	Key:      "topology.kubernetes.io/zone",
																	Operator: corev1.NodeSelectorOpIn,
																	Values: []string{
																		"europe-west-1",
																	},
																},
															},
														},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			testFunc: func(t *testing.T, deploymentSpec *appsv1.DeploymentSpec) {
				expected := &corev1.Affinity{
					NodeAffinity: &corev1.NodeAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
							NodeSelectorTerms: []corev1.NodeSelectorTerm{
								{
									MatchFields: []corev1.NodeSelectorRequirement{
										{
											Key:      "topology.kubernetes.io/zone",
											Operator: corev1.NodeSelectorOpIn,
											Values: []string{
												"europe-west-1",
											},
										},
									},
								},
							},
						},
					},
				}
				actual := deploymentSpec.Template.Spec.Affinity
				require.Equal(t, expected, actual)
			},
		},
		{
			name: "with volumes and volume mounts specified",
			dataplane: &operatorv1beta1.DataPlane{
				APIVersion: "gateway-operator.konghq.com/v1beta1",
				Kind:       "DataPlane",
				Name:       "dataplane-name",
				Namespace:  "test-namespace",
				Spec: operatorv1beta1.DataPlaneSpec{
					DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
						Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
							Hardened: commonv1alpha1.HardeningStateEnabled,
							DeploymentOptions: operatorv1beta1.DeploymentOptions{
								PodTemplateSpec: &corev1.PodTemplateSpec{
									Spec: corev1.PodSpec{
										Volumes: []corev1.Volume{
											{
												Name:     "test-volume",
												EmptyDir: &corev1.EmptyDirVolumeSource{},
											},
										},
										Containers: []corev1.Container{
											{
												Name: consts.DataPlaneProxyContainerName,
												VolumeMounts: []corev1.VolumeMount{
													{
														Name:      "test-volume",
														MountPath: "/test/path",
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			testFunc: func(t *testing.T, deploymentSpec *appsv1.DeploymentSpec) {
				expectedVolumes := []corev1.Volume{
					{
						Name:     "test-volume",
						EmptyDir: &corev1.EmptyDirVolumeSource{},
					},
					{
						Name: "tmp",
						EmptyDir: &corev1.EmptyDirVolumeSource{
							SizeLimit: new(resource.MustParse("1Gi")),
						},
					},
					{
						Name:     "var-kong",
						EmptyDir: &corev1.EmptyDirVolumeSource{},
					},
				}
				actualVolumes := deploymentSpec.Template.Spec.Volumes
				require.Equal(t, expectedVolumes, actualVolumes)

				expectedVolumesMounts := []corev1.VolumeMount{
					{
						Name:      "test-volume",
						MountPath: "/test/path",
					},
					{
						Name:      "tmp",
						MountPath: "/tmp",
					},
					{
						Name:      "var-kong",
						MountPath: "/var/kong",
					},
				}
				require.Len(t, deploymentSpec.Template.Spec.Containers, 1)
				require.Equal(t, expectedVolumesMounts, deploymentSpec.Template.Spec.Containers[0].VolumeMounts)
			},
		},
		{
			name: "with volumes and volume mounts specified but hardening not opted in, no extra volumes and security context are added",
			dataplane: &operatorv1beta1.DataPlane{
				APIVersion: "gateway-operator.konghq.com/v1beta1",
				Kind:       "DataPlane",
				Name:       "dataplane-name",
				Namespace:  "test-namespace",
				Spec: operatorv1beta1.DataPlaneSpec{
					DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
						Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
							DeploymentOptions: operatorv1beta1.DeploymentOptions{
								PodTemplateSpec: &corev1.PodTemplateSpec{
									Spec: corev1.PodSpec{
										Volumes: []corev1.Volume{
											{
												Name:     "test-volume",
												EmptyDir: &corev1.EmptyDirVolumeSource{},
											},
										},
										Containers: []corev1.Container{
											{
												Name: consts.DataPlaneProxyContainerName,
												VolumeMounts: []corev1.VolumeMount{
													{
														Name:      "test-volume",
														MountPath: "/test/path",
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
			testFunc: func(t *testing.T, deploymentSpec *appsv1.DeploymentSpec) {
				expectedVolumes := []corev1.Volume{
					{
						Name:     "test-volume",
						EmptyDir: &corev1.EmptyDirVolumeSource{},
					},
				}
				actualVolumes := deploymentSpec.Template.Spec.Volumes
				require.Equal(t, expectedVolumes, actualVolumes)

				expectedVolumesMounts := []corev1.VolumeMount{
					{
						Name:      "test-volume",
						MountPath: "/test/path",
					},
				}
				require.Len(t, deploymentSpec.Template.Spec.Containers, 1)
				require.Equal(t, expectedVolumesMounts, deploymentSpec.Template.Spec.Containers[0].VolumeMounts)

				require.Nil(t, deploymentSpec.Template.Spec.Containers[0].SecurityContext)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			partial, err := GenerateNewDeploymentForDataPlane(tt.dataplane, dataplaneImage)
			require.NoError(t, err)

			deployment, err := ApplyDeploymentUserPatches(partial, tt.dataplane.Spec.Deployment.PodTemplateSpec)
			require.NoError(t, err)
			tt.testFunc(t, &deployment.Spec)
		})
	}
}

func TestHardenContainerWithSecurityContext(t *testing.T) {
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

	tests := []struct {
		name                    string
		dpType                  DataPlaneType
		expectedAddCapabilities []corev1.Capability
		expectedVolumeMounts    []corev1.VolumeMount
		expectedVolumes         []corev1.Volume
		expectedEnvAppended     []corev1.EnvVar
	}{
		{
			name:                    "non-KEG dataplane container gets tmp and var-kong volumes plus KONG_PREFIX",
			dpType:                  DataPlaneTypeGateway,
			expectedAddCapabilities: []corev1.Capability{"NET_BIND_SERVICE"},
			expectedVolumeMounts: []corev1.VolumeMount{
				{Name: "existing", MountPath: "/existing"},
				{Name: "tmp", MountPath: "/tmp"},
				{Name: "var-kong", MountPath: "/var/kong"},
			},
			expectedVolumes: []corev1.Volume{
				{
					Name: "tmp",
					EmptyDir: &corev1.EmptyDirVolumeSource{
						SizeLimit: new(resource.MustParse("1Gi")),
					},
				},
				{
					Name:     "var-kong",
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
			},
			expectedEnvAppended: []corev1.EnvVar{
				{Name: "KONG_PREFIX", Value: "/var/kong"},
			},
		},
		{
			name:                    "KEG container only gets tmp volume, no var-kong and no KONG_PREFIX",
			dpType:                  DataPlaneTypeKeg,
			expectedAddCapabilities: []corev1.Capability{"NET_BIND_SERVICE"},
			expectedVolumeMounts: []corev1.VolumeMount{
				{Name: "existing", MountPath: "/existing"},
				{Name: "tmp", MountPath: "/tmp"},
			},
			expectedVolumes: []corev1.Volume{
				{
					Name: "tmp",
					EmptyDir: &corev1.EmptyDirVolumeSource{
						SizeLimit: new(resource.MustParse("1Gi")),
					},
				},
			},
			expectedEnvAppended: nil,
		},
		{
			name:   "MCP Server container gets no additional volumes, volume mounts nor env vars",
			dpType: DataPlaneTypeMcpServer,
			expectedVolumeMounts: []corev1.VolumeMount{
				{Name: "existing", MountPath: "/existing"},
			},
			expectedVolumes:     nil,
			expectedEnvAppended: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := corev1.Container{
				Name: "test-container",
				Env: []corev1.EnvVar{
					{Name: "EXISTING_ENV", Value: "value"},
				},
				VolumeMounts: []corev1.VolumeMount{
					{Name: "existing", MountPath: "/existing"},
				},
			}

			container, volumes := HardenContainerWithSecurityContext(input, tt.dpType)

			exsc := expectedSecurityContext.DeepCopy()
			exsc.Capabilities.Add = tt.expectedAddCapabilities
			require.Equal(t, exsc, container.SecurityContext)
			require.Equal(t, tt.expectedVolumeMounts, container.VolumeMounts)
			require.Equal(t, tt.expectedVolumes, volumes)

			expectedEnv := append(
				[]corev1.EnvVar{{Name: "EXISTING_ENV", Value: "value"}},
				tt.expectedEnvAppended...,
			)
			require.Equal(t, expectedEnv, container.Env)
		})
	}
}

func TestHardenContainerWithSecurityContext_UserIDAssignedByPlatform(t *testing.T) {
	SetUserIDAssignedByPlatform(true)
	t.Cleanup(func() { SetUserIDAssignedByPlatform(false) })

	for _, dpType := range []DataPlaneType{
		DataPlaneTypeGateway, DataPlaneTypeAIGateway, DataPlaneTypeKeg, DataPlaneTypeMcpServer, DataPlaneTypeGWAdmin,
	} {
		container, _ := HardenContainerWithSecurityContext(corev1.Container{Name: "test-container"}, dpType)

		sc := container.SecurityContext
		require.NotNil(t, sc)
		require.Nil(t, sc.RunAsUser, "the SCC assigns the user (type %d)", dpType)
		require.Nil(t, sc.RunAsGroup, "the SCC assigns the group (type %d)", dpType)
		require.Equal(t, new(true), sc.RunAsNonRoot)
		require.Equal(t, &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}, sc.SeccompProfile)
	}
}

func TestDeployment_WithoutContainerPort(t *testing.T) {
	ports := func(names ...string) []corev1.ContainerPort {
		out := make([]corev1.ContainerPort, 0, len(names))
		for _, n := range names {
			out = append(out, corev1.ContainerPort{Name: n})
		}
		return out
	}
	deploymentWith := func(containers ...corev1.Container) *Deployment {
		return &Deployment{
			Spec: appsv1.DeploymentSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{Containers: containers},
				},
			},
		}
	}

	testCases := []struct {
		name          string
		deployment    *Deployment
		portName      string
		containerName string
		expected      []corev1.Container
	}{
		{
			name: "removes the named port from the container",
			deployment: deploymentWith(
				corev1.Container{Name: "proxy", Ports: ports("proxy", "admin-ssl", "metrics")},
				corev1.Container{Name: "other", Ports: ports("admin-ssl")},
			),
			portName:      "admin-ssl",
			containerName: "proxy",
			expected: []corev1.Container{
				{Name: "proxy", Ports: ports("proxy", "metrics")},
				{Name: "other", Ports: ports("admin-ssl")},
			},
		},
		{
			name: "no-op when port does not exist",
			deployment: deploymentWith(
				corev1.Container{Name: "proxy", Ports: ports("proxy")},
			),
			portName:      "admin-ssl",
			containerName: "proxy",
			expected: []corev1.Container{
				{Name: "proxy", Ports: ports("proxy")},
			},
		},
		{
			name: "no-op when container does not exist",
			deployment: deploymentWith(
				corev1.Container{Name: "proxy", Ports: ports("admin-ssl")},
			),
			portName:      "admin-ssl",
			containerName: "missing",
			expected: []corev1.Container{
				{Name: "proxy", Ports: ports("admin-ssl")},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.deployment.WithoutContainerPort(tc.portName, tc.containerName)
			require.Same(t, tc.deployment, got)
			require.Equal(t, tc.expected, got.Spec.Template.Spec.Containers)
		})
	}
}
