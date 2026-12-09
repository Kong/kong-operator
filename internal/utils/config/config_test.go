package config

import (
	"maps"
	"sort"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

func mustKongDefaults(t *testing.T) map[string]string {
	t.Helper()
	defaults, err := KongDefaults(ipfamily.IPv4)
	require.NoError(t, err)
	return defaults
}

func TestFillDataPlaneProxyContainerEnvs(t *testing.T) {
	toSortedSlice := func(envVars map[string]string) []corev1.EnvVar {
		ret := lo.MapToSlice(envVars, func(k, v string) corev1.EnvVar {
			return corev1.EnvVar{
				Name:  k,
				Value: v,
			}
		})
		sort.Sort(k8sutils.SortableEnvVars(ret))
		return ret
	}

	t.Run("nil doesn't panic", func(t *testing.T) {
		FillContainerEnvs(nil, nil, consts.DataPlaneProxyContainerName, EnvVarMapToSlice(mustKongDefaults(t)))
	})

	testcases := []struct {
		name            string
		podTemplateSpec *corev1.PodTemplateSpec
		expected        []corev1.EnvVar
		existing        []corev1.EnvVar
	}{
		{
			name: "new env gest added to defaults",
			podTemplateSpec: &corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name: consts.DataPlaneProxyContainerName,
							Env: []corev1.EnvVar{
								{
									Name:  "TEST_1",
									Value: "VALUE_1",
								},
							},
						},
					},
				},
			},
			expected: func() []corev1.EnvVar {
				m := maps.Clone(mustKongDefaults(t))
				m["TEST_1"] = "VALUE_1"
				ret := toSortedSlice(m)
				sort.Sort(k8sutils.SortableEnvVars(ret))
				return ret
			}(),
		},
		{
			name: "override is respected",
			podTemplateSpec: &corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name: consts.DataPlaneProxyContainerName,
							Env: []corev1.EnvVar{
								{
									Name:  "KONG_ADMIN_ACCESS_LOG",
									Value: "/dev/null",
								},
							},
						},
					},
				},
			},
			expected: func() []corev1.EnvVar {
				m := maps.Clone(mustKongDefaults(t))
				m["KONG_ADMIN_ACCESS_LOG"] = "/dev/null"
				ret := toSortedSlice(m)
				sort.Sort(k8sutils.SortableEnvVars(ret))
				return ret
			}(),
		},
		{
			name: "existing with no overrides persist",
			podTemplateSpec: &corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name: consts.DataPlaneProxyContainerName,
							Env:  []corev1.EnvVar{},
						},
					},
				},
			},
			existing: func() []corev1.EnvVar {
				m := maps.Clone(mustKongDefaults(t))
				m["RED"] = "RED"
				m["BLUE"] = "BLUE"
				ret := toSortedSlice(m)
				sort.Sort(k8sutils.SortableEnvVars(ret))
				return ret
			}(),
			expected: func() []corev1.EnvVar {
				m := maps.Clone(mustKongDefaults(t))
				m["RED"] = "RED"
				m["BLUE"] = "BLUE"
				ret := toSortedSlice(m)
				sort.Sort(k8sutils.SortableEnvVars(ret))
				return ret
			}(),
		},
		{
			name: "existing with overrides overidden",
			podTemplateSpec: &corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{
							Name: consts.DataPlaneProxyContainerName,
							Env: []corev1.EnvVar{
								{
									Name:  "BLUE",
									Value: "OVERRIDE",
								},
							},
						},
					},
				},
			},
			existing: func() []corev1.EnvVar {
				m := maps.Clone(mustKongDefaults(t))
				m["RED"] = "RED"
				m["BLUE"] = "BLUE"
				ret := toSortedSlice(m)
				sort.Sort(k8sutils.SortableEnvVars(ret))
				return ret
			}(),
			expected: func() []corev1.EnvVar {
				m := maps.Clone(mustKongDefaults(t))
				m["RED"] = "RED"
				m["BLUE"] = "OVERRIDE"
				ret := toSortedSlice(m)
				sort.Sort(k8sutils.SortableEnvVars(ret))
				return ret
			}(),
		},
	}
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			FillContainerEnvs(tc.existing, tc.podTemplateSpec, consts.DataPlaneProxyContainerName, EnvVarMapToSlice(mustKongDefaults(t)))
			container := k8sutils.GetPodContainerByName(&tc.podTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
			require.Equal(t, tc.expected, container.Env)
		})
	}
}

func TestConfigureKongPluginRelatedEnvVars(t *testing.T) {
	testCases := []struct {
		name            string
		pluginNames     []string
		withInitLua     bool
		expectedEnvVars []corev1.EnvVar
	}{
		{
			name: "no plugins",
		},
		{
			name:        "plugins resolved from /opt/?.lua",
			pluginNames: []string{"plugin1", "plugin2"},
			expectedEnvVars: []corev1.EnvVar{
				{Name: "KONG_PLUGINS", Value: "bundled,plugin1,plugin2"},
				{Name: "KONG_LUA_PACKAGE_PATH", Value: "/opt/?.lua;;"},
			},
		},
		{
			name:        "modules with init.lua are resolved too",
			pluginNames: []string{"plugin1"},
			withInitLua: true,
			expectedEnvVars: []corev1.EnvVar{
				{Name: "KONG_PLUGINS", Value: "bundled,plugin1"},
				{Name: "KONG_LUA_PACKAGE_PATH", Value: "/opt/?.lua;/opt/?/init.lua;;"},
			},
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expectedEnvVars, ConfigureKongPluginRelatedEnvVars(tt.pluginNames, tt.withInitLua))
		})
	}
}
