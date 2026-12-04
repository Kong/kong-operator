package resources

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/samber/lo"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	pkgapisappsv1 "k8s.io/kubernetes/pkg/apis/apps/v1"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	"github.com/kong/kong-operator/v2/pkg/consts"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// ApplyDeploymentUserPatches applies user PodTemplateSpec patches to a Deployment.
// It returns the existing Deployment if there are no patches.
func ApplyDeploymentUserPatches(
	deployment *Deployment,
	podTemplateSpec *corev1.PodTemplateSpec,
) (*Deployment, error) {
	if podTemplateSpec != nil {
		patchedPodTemplateSpec, err := StrategicMergePatchPodTemplateSpec(
			&deployment.Spec.Template, podTemplateSpec)
		if err != nil {
			return nil, err
		}
		deployment.Spec.Template = *patchedPodTemplateSpec
	}

	return deployment, nil
}

const (
	// DefaultDataPlaneCPURequest is the default DataPlane CPU request.
	DefaultDataPlaneCPURequest = "100m"
	// DefaultDataPlaneCPULimit is the default DataPlane CPU limit.
	DefaultDataPlaneCPULimit = "2000m"

	// DefaultDataPlaneMemoryRequest is the default DataPlane memory request.
	DefaultDataPlaneMemoryRequest = "20Mi"
	// DefaultDataPlaneMemoryLimit is the default DataPlane memory limit.
	DefaultDataPlaneMemoryLimit = "2000Mi"
)

// DeploymentOpt is an option for Deployment generators.
type DeploymentOpt func(*appsv1.Deployment)

// GenerateNewDeploymentForDataPlane generates a new Deployment for the DataPlane.
func GenerateNewDeploymentForDataPlane(
	dataplane *operatorv1beta1.DataPlane,
	dataplaneImage string,
	opts ...DeploymentOpt,
) (*Deployment, error) {
	container := GenerateDataPlaneContainer(dataplaneImage, dataplane.Spec.Deployment.PodTemplateSpec)
	var volumes []corev1.Volume
	if dataplane.Spec.Deployment.Hardened == commonv1alpha1.HardeningStateEnabled {
		container, volumes = HardenContainerWithSecurityContext(container, DataPlaneTypeGateway)
	}

	deployment := &appsv1.Deployment{
		Namespace:    dataplane.Namespace,
		GenerateName: k8sutils.TrimGenerateName(fmt.Sprintf("%s-%s-", consts.DataPlanePrefix, dataplane.Name)),
		Labels: map[string]string{
			"app": dataplane.Name,
		},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": dataplane.Name,
				},
			},
			Strategy: appsv1.DeploymentStrategy{
				Type: appsv1.RollingUpdateDeploymentStrategyType,
				RollingUpdate: &appsv1.RollingUpdateDeployment{
					MaxUnavailable: &intstr.IntOrString{
						Type:   intstr.Int,
						IntVal: 0,
					},
					MaxSurge: &intstr.IntOrString{
						Type:   intstr.Int,
						IntVal: 1,
					},
				},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					CreationTimestamp: metav1.Time{},
					Labels: map[string]string{
						"app": dataplane.Name,
					},
				},
				Spec: corev1.PodSpec{
					SecurityContext:               &corev1.PodSecurityContext{},
					RestartPolicy:                 corev1.RestartPolicyAlways,
					TerminationGracePeriodSeconds: new(int64(corev1.DefaultTerminationGracePeriodSeconds)),
					DNSPolicy:                     corev1.DNSClusterFirst,
					SchedulerName:                 corev1.DefaultSchedulerName,
					// NOTE: The base proxy container is generated without taking PodTemplateSpec
					// into account but the volumes (and volume mounts) are taken from the
					// PodTemplateSpec if they are specified there to prevent clobbering them
					// due to strategic merge patch limitations.
					// This would most likely not be necessary if we implemented patching
					// with SSA and structured marge patch instead of strategic merge patch,
					// see: https://github.com/Kong/kong-operator/issues/1743.
					Volumes: append(
						VolumesFromPodTemplateSpecOrNil(dataplane.Spec.Deployment.PodTemplateSpec),
						volumes...,
					),
					Containers: []corev1.Container{
						container,
					},
				},
			},
		},
	}

	SetDefaultsPodTemplateSpec(&deployment.Spec.Template)
	LabelObjectAsDataPlaneManaged(deployment)

	for _, opt := range opts {
		if opt != nil {
			opt(deployment)
		}
	}

	k8sutils.SetOwnerForObject(deployment, dataplane)
	controllerutil.AddFinalizer(deployment, consts.DataPlaneOwnedWaitForOwnerFinalizer)

	// Set defaults for the deployment so that we don't get a diff when we compare
	// it with what's in the cluster.
	pkgapisappsv1.SetDefaults_Deployment(deployment)

	wrapped := Deployment(*deployment)
	return &wrapped, nil
}

// DataPlaneType represents the type of data plane.
type DataPlaneType byte

const (
	// DataPlaneTypeGateway represents a standard Kong Gateway data plane.
	DataPlaneTypeGateway DataPlaneType = iota
	// DataPlaneTypeAIGateway represents a Kong AI Gateway data plane.
	DataPlaneTypeAIGateway
	// DataPlaneTypeKeg represents a Kong Event Gateway data plane.
	DataPlaneTypeKeg
	// DataPlaneTypeMcpServer represents a Kong MCP Server data plane or its init container.
	DataPlaneTypeMcpServer
	// DataPlaneTypeGWAdmin represents gw-admin, the on-prem control plane of
	// the data planes that do not use Konnect.
	DataPlaneTypeGWAdmin
)

// userIDAssignedByPlatform is true when the platform assigns the container user and group,
// as OpenShift does through SecurityContextConstraints. It is process state, not
// configuration: every code path that starts controllers MUST set it once before
// they generate resources (manager.Run does, via SetUserIDAssignedByPlatform),
// because the resource generators have no client to discover it. A path that
// skips the setter silently keeps the pinned user, which OpenShift admission
// rejects. If a second entry point appears, thread the value instead of
// extending this pattern.
var userIDAssignedByPlatform atomic.Bool

// SetUserIDAssignedByPlatform sets whether the platform assigns the container user and group.
// When true, HardenContainerWithSecurityContext does not set runAsUser and runAsGroup,
// because the OpenShift restricted-v2 SCC rejects a fixed UID outside the namespace range.
func SetUserIDAssignedByPlatform(assigned bool) {
	userIDAssignedByPlatform.Store(assigned)
}

// HardenContainerWithSecurityContext hardens a container with a security context and returns
// necessary volumes that has to be added to the Pod spec (nil slice if not needed).
// It modifies the container in place and returns it with necessary adjustments of
// SecurityContext, Environment variables and VolumeMounts.
func HardenContainerWithSecurityContext(container corev1.Container, dpType DataPlaneType) (
	corev1.Container, []corev1.Volume,
) {
	container.SecurityContext = &corev1.SecurityContext{
		AllowPrivilegeEscalation: new(false),
		ReadOnlyRootFilesystem:   new(true),
		RunAsNonRoot:             new(true),
		RunAsUser:                new(int64(65532)),
		RunAsGroup:               new(int64(65532)),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{"ALL"},
			Add:  []corev1.Capability{"NET_BIND_SERVICE"},
		},
		SeccompProfile: &corev1.SeccompProfile{
			Type: corev1.SeccompProfileTypeRuntimeDefault,
		},
	}
	if userIDAssignedByPlatform.Load() {
		container.SecurityContext.RunAsUser = nil
		container.SecurityContext.RunAsGroup = nil
	}

	// MCP Server containers do not run Kong Gateway, so they need
	// neither NET_BIND_SERVICE, nor /tmp or /var/kong, nor KONG_PREFIX.
	if dpType == DataPlaneTypeMcpServer {
		container.SecurityContext.Capabilities.Add = nil
		return container, nil
	}

	var volumes []corev1.Volume

	const volumeTMP = "tmp"
	container.VolumeMounts = append(
		container.VolumeMounts,
		corev1.VolumeMount{
			Name:      volumeTMP,
			MountPath: "/tmp",
		},
	)
	volumes = append(
		volumes,
		corev1.Volume{
			Name: volumeTMP,
			EmptyDir: &corev1.EmptyDirVolumeSource{
				SizeLimit: new(resource.MustParse("1Gi")),
			},
		},
	)

	// For standard Kong Gateway runtime it is required to have
	// additional writable path.
	if dpType != DataPlaneTypeKeg && dpType != DataPlaneTypeGWAdmin {
		const (
			volumeVarKong          = "var-kong"
			volumeVarKongMountPath = "/var/kong"
		)

		container.VolumeMounts = append(
			container.VolumeMounts,
			corev1.VolumeMount{
				Name:      volumeVarKong,
				MountPath: volumeVarKongMountPath,
			},
		)
		volumes = append(
			volumes,
			corev1.Volume{
				Name:     volumeVarKong,
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		)
		env := corev1.EnvVar{
			Name:  "KONG_PREFIX",
			Value: volumeVarKongMountPath,
		}
		container.Env = append(container.Env, env)
	}

	return container, volumes
}

// VolumesFromPodTemplateSpecOrNil returns volumes from a PodTemplateSpec,
// or nil if the PodTemplateSpec or volumes are not found.
func VolumesFromPodTemplateSpecOrNil(pts *corev1.PodTemplateSpec) []corev1.Volume {
	if pts == nil || pts.Spec.Volumes == nil {
		return nil
	}
	return pts.Spec.Volumes
}

// DataPlaneAdminAPIContainerPortName is the name of the DataPlane proxy container's Admin API port.
const DataPlaneAdminAPIContainerPortName = "admin-ssl"

// DataPlanePortDefault describes a default Kong container port and its stream remap slot.
type DataPlanePortDefault struct {
	Name             string
	Port             int
	StreamPortOffset int
}

// DefaultDataPlanePorts returns the default Kong container ports in deployment order.
// Keep the remap offsets stable so changes to the list do not move stream listeners.
func DefaultDataPlanePorts() []DataPlanePortDefault {
	return []DataPlanePortDefault{
		{Name: "proxy", Port: consts.DataPlaneProxyPort, StreamPortOffset: 0},
		{Name: "proxy-ssl", Port: consts.DataPlaneProxySSLPort, StreamPortOffset: 2},
		{Name: "metrics", Port: consts.DataPlaneMetricsPort, StreamPortOffset: 1},
		{Name: DataPlaneAdminAPIContainerPortName, Port: consts.DataPlaneAdminAPIPort, StreamPortOffset: 3},
	}
}

// GenerateDataPlaneContainer generates a DataPlane container.
func GenerateDataPlaneContainer(image string, pts *corev1.PodTemplateSpec) corev1.Container {
	defaults := DefaultDataPlanePorts()
	ports := make([]corev1.ContainerPort, 0, len(defaults))
	for _, port := range defaults {
		ports = append(ports, corev1.ContainerPort{
			Name:          port.Name,
			ContainerPort: int32(port.Port),
			Protocol:      corev1.ProtocolTCP,
		})
	}

	return corev1.Container{
		Name: consts.DataPlaneProxyContainerName,
		// NOTE: The base proxy container is generated without taking PodTemplateSpec
		// into account but the volumes (and volume mounts) are taken from the
		// PodTemplateSpec if they are specified there to prevent clobbering them
		// due to strategic merge patch limitations.
		// This would most likely not be necessary if we implemented patching
		// with SSA and structured marge patch instead of strategic merge patch,
		// see: https://github.com/Kong/kong-operator/issues/1743.
		VolumeMounts:    VolumeMountsFromPodTemplateSpecContainerOrNil(pts, consts.DataPlaneProxyContainerName),
		Image:           image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Lifecycle: &corev1.Lifecycle{
			PreStop: &corev1.LifecycleHandler{
				Exec: &corev1.ExecAction{
					Command: []string{
						"/bin/sh",
						"-c",
						"kong quit",
					},
				},
			},
		},
		TerminationMessagePath:   corev1.TerminationMessagePathDefault,
		TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		Ports:                    ports,
		ReadinessProbe:           GenerateDataPlaneReadinessProbe(consts.DataPlaneStatusEndpoint),
		Resources:                *DefaultDataPlaneResources(),
	}
}

// VolumeMountsFromPodTemplateSpecContainerOrNil returns volume mounts for a container from a PodTemplateSpec,
// or nil if the PodTemplateSpec or container is not found.
func VolumeMountsFromPodTemplateSpecContainerOrNil(pts *corev1.PodTemplateSpec, containerName string) []corev1.VolumeMount {
	if pts == nil || pts.Spec.Containers == nil {
		return nil
	}
	c, ok := lo.Find(pts.Spec.Containers, func(c corev1.Container) bool {
		return c.Name == containerName
	})
	if !ok {
		return nil
	}
	return c.VolumeMounts
}

// GenerateDataPlaneReadinessProbe generates a dataplane probe that uses the specified endpoint.
func GenerateDataPlaneReadinessProbe(endpoint string) *corev1.Probe {
	return &corev1.Probe{
		FailureThreshold:    3,
		InitialDelaySeconds: 5,
		PeriodSeconds:       10,
		SuccessThreshold:    1,
		TimeoutSeconds:      1,
		HTTPGet: &corev1.HTTPGetAction{
			Path:   endpoint,
			Port:   intstr.FromInt(consts.DataPlaneMetricsPort),
			Scheme: corev1.URISchemeHTTP,
		},
	}
}

// GenerateControlPlaneProbe generates a controlplane probe that uses the specified endpoint.
// This is currently used both for readiness and liveness.
func GenerateControlPlaneProbe(endpoint string, port intstr.IntOrString) *corev1.Probe {
	return &corev1.Probe{
		FailureThreshold:    3,
		InitialDelaySeconds: 5,
		PeriodSeconds:       10,
		SuccessThreshold:    1,
		TimeoutSeconds:      1,
		HTTPGet: &corev1.HTTPGetAction{
			Path:   endpoint,
			Port:   port,
			Scheme: corev1.URISchemeHTTP,
		},
	}
}

var (
	_defaultDataPlaneResourcesOnce sync.Once
	_dataPlaneDefaultResources     corev1.ResourceRequirements
)

// DefaultDataPlaneResources generates a ResourceRequirements with the DataPlane defaults.
func DefaultDataPlaneResources() *corev1.ResourceRequirements {
	_defaultDataPlaneResourcesOnce.Do(func() {
		// Initialize just once, no need to do it more.
		_dataPlaneDefaultResources = corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse(DefaultDataPlaneCPURequest),
				corev1.ResourceMemory: resource.MustParse(DefaultDataPlaneMemoryRequest),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse(DefaultDataPlaneCPULimit),
				corev1.ResourceMemory: resource.MustParse(DefaultDataPlaneMemoryLimit),
			},
		}
	})
	return _dataPlaneDefaultResources.DeepCopy()
}

// ClusterCertificateVolume returns a volume holding a cluster certificate given a Secret holding a certificate.
func ClusterCertificateVolume(certSecretName string) corev1.Volume {
	clusterCertificateVolume := corev1.Volume{
		Secret: &corev1.SecretVolumeSource{}}
	SetDefaultsVolume(&clusterCertificateVolume)
	clusterCertificateVolume.Name = consts.ClusterCertificateVolume
	clusterCertificateVolume.Secret = &corev1.SecretVolumeSource{
		SecretName: certSecretName,
		Items: []corev1.KeyToPath{
			{
				Key:  "tls.crt",
				Path: "tls.crt",
			},
			{
				Key:  "tls.key",
				Path: "tls.key",
			},
			{
				Key:  "ca.crt",
				Path: "ca.crt",
			},
		},
	}
	return clusterCertificateVolume
}

// ClusterCertificateVolumeMount returns a volume mount for the cluster certificate.
func ClusterCertificateVolumeMount() corev1.VolumeMount {
	return corev1.VolumeMount{
		Name:      consts.ClusterCertificateVolume,
		ReadOnly:  true,
		MountPath: consts.ClusterCertificateVolumeMountPath,
	}
}

// Deployment is a wrapper for appsv1.Deployment. It provides additional methods to modify parts of the Deployment,
// such as to add a Volume or set an environment variable. These "With" methods do not return errors to allow chaining,
// and may no-op if target subsection is not available or overwrite existing conflicting configuration. If the presence
// of existing configuration is uncertain, you must check before invoking them.
type Deployment appsv1.Deployment

// Unwrap returns the underlying appsv1.Deployment.
func (d *Deployment) Unwrap() *appsv1.Deployment {
	return (*appsv1.Deployment)(d)
}

// The various ApplyConfig types used in SSA (see
// https://kubernetes.io/blog/2021/08/06/server-side-apply-ga/#using-server-side-apply-in-a-controller(
// seem to roughly provide their own equivalents to these, e.g.
// https://pkg.go.dev/k8s.io/client-go@v0.29.1/applyconfigurations/core/v1#PodSpecApplyConfiguration.WithVolumes
// but they operate on the <Foo>ApplyConfiguration variants of the modified type. These types allow any field to be
// empty, even when the normal variant of the type would require a non-nil value, but doing so would require further
// research into how SSA uses them.

// WithVolume appends a volume to a Deployment. It overwrites any existing Volume with the same name.
func (d *Deployment) WithVolume(v corev1.Volume) *Deployment {
	found := false
	for i, existing := range d.Spec.Template.Spec.Volumes {
		if v.Name == existing.Name {
			d.Spec.Template.Spec.Volumes[i] = v
			found = true
		}
	}
	if !found {
		d.Spec.Template.Spec.Volumes = append(d.Spec.Template.Spec.Volumes, v)
	}
	return d
}

// WithVolumeMount appends a volume mount to a Deployment's container. It overwrites any existing VolumeMount with the
// same path. It takes no action if the container does not exist.
func (d *Deployment) WithVolumeMount(v corev1.VolumeMount, container string) *Deployment {
	found := false
	for i, c := range d.Spec.Template.Spec.Containers {
		if c.Name == container {
			for j, existing := range d.Spec.Template.Spec.Containers[i].VolumeMounts {
				if v.MountPath == existing.MountPath {
					d.Spec.Template.Spec.Containers[i].VolumeMounts[j] = v
					found = true
				}
			}
			if !found {
				d.Spec.Template.Spec.Containers[i].VolumeMounts = append(d.Spec.Template.Spec.Containers[i].VolumeMounts, v)
			}
		}
	}
	return d
}

// WithEnvVar sets an environment variable in a container. It overwrites any existing environment variable with the
// same name. It takes no action if the container does not exist.
func (d *Deployment) WithEnvVar(v corev1.EnvVar, container string) *Deployment {
	for i, c := range d.Spec.Template.Spec.Containers {
		if c.Name == container {
			for j, ev := range c.Env {
				if ev.Name == v.Name {
					d.Spec.Template.Spec.Containers[i].Env[j] = v
					return d
				}
			}
			d.Spec.Template.Spec.Containers[i].Env = append(d.Spec.Template.Spec.Containers[i].Env, v)
			return d
		}
	}
	return d
}

// WithoutContainerPort removes the port with the given name from a container.
// It takes no action if the container or port does not exist.
func (d *Deployment) WithoutContainerPort(portName, containerName string) *Deployment {
	for i, c := range d.Spec.Template.Spec.Containers {
		if c.Name == containerName {
			d.Spec.Template.Spec.Containers[i].Ports = slices.DeleteFunc(
				slices.Clone(c.Ports),
				func(p corev1.ContainerPort) bool { return p.Name == portName },
			)
			return d
		}
	}
	return d
}
