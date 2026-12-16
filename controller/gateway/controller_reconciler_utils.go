package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	kcfgconsts "github.com/kong/kong-operator/v2/api/common/consts"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	kcfgdataplane "github.com/kong/kong-operator/v2/api/gateway-operator/dataplane"
	kcfggateway "github.com/kong/kong-operator/v2/api/gateway-operator/gateway"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	hybridgatewayrefs "github.com/kong/kong-operator/v2/controller/hybridgateway/refs"
	"github.com/kong/kong-operator/v2/controller/pkg/extensions"
	"github.com/kong/kong-operator/v2/controller/pkg/secrets"
	"github.com/kong/kong-operator/v2/controller/pkg/secrets/ref"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	gwconfigutils "github.com/kong/kong-operator/v2/internal/utils/gatewayconfig"
	"github.com/kong/kong-operator/v2/pkg/consts"
	gatewayapipkg "github.com/kong/kong-operator/v2/pkg/gatewayapi"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	gatewayutils "github.com/kong/kong-operator/v2/pkg/utils/gateway"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	k8sreduce "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/reduce"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
)

// -----------------------------------------------------------------------------
// GatewayReconciler - Reconciler Helpers
// -----------------------------------------------------------------------------

func (r *Reconciler) createDataPlane(
	ctx context.Context,
	gateway *gwtypes.Gateway,
	gatewayConfig *GatewayConfiguration,
	konnectExtension *konnectv1alpha2.KonnectExtension,
	listeners []effectiveListener,
) (*operatorv1beta1.DataPlane, error) {
	dataplane := &operatorv1beta1.DataPlane{}
	setObjectNamespaceName(gateway, dataplane)

	if gatewayConfig.Spec.DataPlaneOptions != nil {
		dataplane.Spec.DataPlaneOptions = *gatewayConfigDataPlaneOptionsToDataPlaneOptions(gatewayConfig.Namespace, *gatewayConfig.Spec.DataPlaneOptions)
	}
	// Merge Gateway.spec.infrastructure labels/annotations on top of GatewayConfig options.
	mergeInfrastructureIntoDataPlane(&dataplane.Spec.DataPlaneOptions, gateway.Spec.Infrastructure)
	// Add the GEP-1762 gateway-name label unconditionally (after mergeInfrastructureIntoDataPlane
	// so it cannot be overridden by spec.infrastructure).
	setGatewayNameLabelInDataPlane(&dataplane.Spec.DataPlaneOptions, gateway.Name)
	setDataPlaneOptionsDefaults(&dataplane.Spec.DataPlaneOptions, r.DefaultDataPlaneImage, gwconfigutils.IsGatewayHybrid(gatewayConfig))

	if err := setDataPlaneOptionsForListeners(
		&dataplane.Spec.DataPlaneOptions,
		listeners,
		gatewayConfig.Spec.ListenersOptions,
		r.DataPlaneIPFamily,
	); err != nil {
		return nil, err
	}

	dataplane.Spec.Extensions = extensions.MergeExtensionsForDataPlane(gateway, gatewayConfig.Spec.Extensions, konnectExtension)

	k8sutils.SetOwnerForObject(dataplane, gateway)
	gatewayutils.LabelObjectAsGatewayManaged(dataplane, gateway.Name)
	err := r.Create(ctx, dataplane)
	if err != nil {
		return nil, err
	}
	return dataplane, nil
}

func (r *Reconciler) createControlPlane(
	ctx context.Context,
	gateway *gwtypes.Gateway,
	gatewayConfig *GatewayConfiguration,
) error {
	controlplane := &gwtypes.ControlPlane{
		Spec: gwtypes.ControlPlaneSpec{
			DataPlane: gwtypes.ControlPlaneDataPlaneTarget{
				Type: gwtypes.ControlPlaneDataPlaneTargetManagedByType,
			},
		},
	}
	setObjectNamespaceName(gateway, controlplane)

	if gatewayConfig.Spec.ControlPlaneOptions != nil {
		controlplane.Spec.ControlPlaneOptions = gatewayConfig.Spec.ControlPlaneOptions.ControlPlaneOptions
	}

	controlplane.Spec.Extensions = extensions.MergeExtensions(gatewayConfig.Spec.Extensions, controlplane)

	k8sutils.SetOwnerForObject(controlplane, gateway)
	gatewayutils.LabelObjectAsGatewayManaged(controlplane, gateway.Name)
	return r.Create(ctx, controlplane)
}

func (r *Reconciler) createKonnectGatewayControlPlane(
	ctx context.Context,
	gateway *gwtypes.Gateway,
	gatewayClass *gatewayv1.GatewayClass,
	gatewayConfig *GatewayConfiguration,
) (*konnectv1alpha2.KonnectGatewayControlPlane, error) {
	if gatewayConfig.Spec.Konnect == nil {
		return nil, fmt.Errorf("konnect configuration is required for konnect gateway controlplane")
	}

	kgcp := &konnectv1alpha2.KonnectGatewayControlPlane{}
	kgcpName := setObjectNamespaceName(gateway, kgcp)

	if gatewayConfig.Spec.Konnect.APIAuthConfigurationRef != nil {
		kgcp.Spec.KonnectConfiguration.APIAuthConfigurationRef = *gatewayConfig.Spec.Konnect.APIAuthConfigurationRef
	}

	if gatewayConfig.Spec.Konnect.Source != nil {
		kgcp.Spec.Source = gatewayConfig.Spec.Konnect.Source
	}

	if gatewayConfig.Spec.Konnect.Mirror == nil {
		cpLabels, err := resolveKonnectCPLabels(gateway, gatewayClass)
		if err != nil {
			return nil, err
		}

		kgcp.Spec.CreateControlPlaneRequest = &sdkkonnectcomp.CreateControlPlaneRequest{
			Name:   konnectControlPlaneName(gateway, kgcpName),
			Labels: cpLabels,
		}
	} else {
		kgcp.Spec.Mirror = &konnectv1alpha2.MirrorSpec{
			Konnect: konnectv1alpha2.MirrorKonnect{
				ID: gatewayConfig.Spec.Konnect.Mirror.Konnect.ID,
			},
		}
	}

	k8sutils.SetOwnerForObject(kgcp, gateway)
	gatewayutils.LabelObjectAsGatewayManaged(kgcp, gateway.Name)

	if err := r.Create(ctx, kgcp); err != nil {
		return nil, err
	}

	return kgcp, nil
}

// enforceKonnectGatewayControlPlaneSpec ensures that the spec of the provided
// KonnectGatewayControlPlane matches the desired state derived from the Gateway,
// GatewayClass and GatewayConfiguration. Any manual changes to enforced fields
// are overridden. Returns true if the resource was patched.
//
// Note: spec.konnect.authRef is only enforced when the control plane is not yet
// Programmed, as the field becomes immutable once Programmed is True.
// spec.createControlPlaneRequest.clusterType and .source are immutable on the
// KonnectGatewayControlPlane itself and are never re-enforced here. .labels is
// mutable and is kept in sync with the Gateway/GatewayClass konnect-cp-labels annotation
// on every reconcile.
func (r *Reconciler) enforceKonnectGatewayControlPlaneSpec(
	ctx context.Context,
	gateway *gwtypes.Gateway,
	gatewayClass *gatewayv1.GatewayClass,
	kgcp *konnectv1alpha2.KonnectGatewayControlPlane,
	gatewayConfig *GatewayConfiguration,
) (bool, error) {
	if gatewayConfig.Spec.Konnect == nil {
		return false, nil
	}

	old := kgcp.DeepCopy()
	updated := false

	if gatewayConfig.Spec.Konnect.APIAuthConfigurationRef != nil &&
		!k8sutils.HasConditionTrue(
			konnectv1alpha1.KonnectEntityAPIAuthConfigurationValidConditionType, kgcp,
		) &&
		!k8sutils.IsProgrammed(kgcp) {
		desired := *gatewayConfig.Spec.Konnect.APIAuthConfigurationRef
		if kgcp.Spec.KonnectConfiguration.APIAuthConfigurationRef != desired {
			kgcp.Spec.KonnectConfiguration.APIAuthConfigurationRef = desired
			updated = true
		}
	}

	if kgcp.Spec.CreateControlPlaneRequest != nil {
		cpLabels, err := resolveKonnectCPLabels(gateway, gatewayClass)
		if err != nil {
			return false, err
		}
		if !maps.Equal(kgcp.Spec.CreateControlPlaneRequest.Labels, cpLabels) {
			kgcp.Spec.CreateControlPlaneRequest.Labels = cpLabels
			updated = true
		}
	}

	if !updated {
		return false, nil
	}

	if err := r.Patch(ctx, kgcp, client.MergeFrom(old)); err != nil {
		return false, fmt.Errorf("failed patching KonnectGatewayControlPlane %s spec: %w", kgcp.Name, err)
	}
	return true, nil
}

func (r *Reconciler) createKonnectExtension(
	ctx context.Context,
	gateway *gwtypes.Gateway,
	gatewayClass *gatewayv1.GatewayClass,
	konnectControlPlane *konnectv1alpha2.KonnectGatewayControlPlane,
) (*konnectv1alpha2.KonnectExtension, error) {
	dpLabels, err := resolveKonnectDPLabels(gateway, gatewayClass)
	if err != nil {
		return nil, err
	}

	konnectExt := &konnectv1alpha2.KonnectExtension{
		Namespace:    gateway.Namespace,
		GenerateName: k8sutils.TrimGenerateName(fmt.Sprintf("%s-", gateway.Name)),
		Spec: konnectv1alpha2.KonnectExtensionSpec{
			Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
				ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
					Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
						Type: commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
						KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
							Name:      konnectControlPlane.Name,
							Namespace: konnectControlPlane.Namespace,
						},
					},
				},
			},
		},
	}

	if len(dpLabels) > 0 {
		labels := make(map[string]konnectv1alpha2.DataPlaneLabelValue, len(dpLabels))
		for k, v := range dpLabels {
			labels[k] = konnectv1alpha2.DataPlaneLabelValue(v)
		}
		konnectExt.Spec.Konnect.DataPlane = &konnectv1alpha2.KonnectExtensionDataPlane{
			Labels: labels,
		}
	}

	k8sutils.SetOwnerForObject(konnectExt, gateway)
	gatewayutils.LabelObjectAsGatewayManaged(konnectExt, gateway.Name)

	if err := r.Create(ctx, konnectExt); err != nil {
		return nil, err
	}

	return konnectExt, nil
}

// enforceKonnectExtensionSpec ensures that the provided KonnectExtension's
// spec.konnect.dataPlane.labels matches the desired state derived from the
// Gateway/GatewayClass konnect-dp-labels annotation. Returns true if the resource was
// patched.
func (r *Reconciler) enforceKonnectExtensionSpec(
	ctx context.Context,
	gateway *gwtypes.Gateway,
	gatewayClass *gatewayv1.GatewayClass,
	konnectExt *konnectv1alpha2.KonnectExtension,
) (bool, error) {
	dpLabels, err := resolveKonnectDPLabels(gateway, gatewayClass)
	if err != nil {
		return false, err
	}

	desired := make(map[string]konnectv1alpha2.DataPlaneLabelValue, len(dpLabels))
	for k, v := range dpLabels {
		desired[k] = konnectv1alpha2.DataPlaneLabelValue(v)
	}

	var current map[string]konnectv1alpha2.DataPlaneLabelValue
	if konnectExt.Spec.Konnect.DataPlane != nil {
		current = konnectExt.Spec.Konnect.DataPlane.Labels
	}
	if maps.Equal(current, desired) {
		return false, nil
	}

	old := konnectExt.DeepCopy()
	switch {
	case len(desired) == 0:
		konnectExt.Spec.Konnect.DataPlane = nil
	case konnectExt.Spec.Konnect.DataPlane == nil:
		konnectExt.Spec.Konnect.DataPlane = &konnectv1alpha2.KonnectExtensionDataPlane{Labels: desired}
	default:
		konnectExt.Spec.Konnect.DataPlane.Labels = desired
	}

	if err := r.Patch(ctx, konnectExt, client.MergeFrom(old)); err != nil {
		return false, fmt.Errorf("failed patching KonnectExtension %s spec: %w", konnectExt.Name, err)
	}
	return true, nil
}

func gatewayConfigDataPlaneOptionsToDataPlaneOptions(
	gatewayConfigNamespace string,
	opts GatewayConfigDataPlaneOptions,
) *operatorv1beta1.DataPlaneOptions {
	dataPlaneOptions := &operatorv1beta1.DataPlaneOptions{}

	// NOTICE: Convert v2beta1.DataPlaneDeploymentOptions to v1beta1.DataPlaneDeploymentOptions
	// using JSON marshaling/unmarshaling since the types are structurally identical.
	// This is a hacky way that will be resolved in the future in the following issue:
	// https://github.com/Kong/kong-operator/issues/1728
	if deploymentBytes, err := json.Marshal(opts.Deployment); err == nil {
		var v1beta1Deployment operatorv1beta1.DataPlaneDeploymentOptions
		if err := json.Unmarshal(deploymentBytes, &v1beta1Deployment); err != nil {
			panic(fmt.Sprintf("failed to unmarshal DataPlaneDeploymentOptions should never happen: %v", err))
		}
		dataPlaneOptions.Deployment = v1beta1Deployment
	}

	if len(opts.PluginsToInstall) > 0 {
		dataPlaneOptions.PluginsToInstall = lo.Map(opts.PluginsToInstall,
			func(pluginReference operatorv2beta1.NamespacedName, _ int) operatorv1beta1.NamespacedName {
				nn := operatorv1beta1.NamespacedName{
					Name:      pluginReference.Name,
					Namespace: pluginReference.Namespace,
				}

				// When Namespace is not provided, the GatewayConfiguration's namespace is assumed.
				if nn.Namespace == "" {
					nn.Namespace = gatewayConfigNamespace
				}
				return nn
			},
		)
	}

	if opts.Resources != nil {
		if opts.Resources.PodDisruptionBudget != nil {
			dataPlaneOptions.Resources.PodDisruptionBudget = &operatorv1beta1.PodDisruptionBudget{
				Spec: operatorv1beta1.PodDisruptionBudgetSpec{
					MinAvailable:               opts.Resources.PodDisruptionBudget.Spec.MinAvailable,
					MaxUnavailable:             opts.Resources.PodDisruptionBudget.Spec.MaxUnavailable,
					UnhealthyPodEvictionPolicy: opts.Resources.PodDisruptionBudget.Spec.UnhealthyPodEvictionPolicy,
				},
			}
		}
	}

	if opts.Network.Services != nil && opts.Network.Services.Ingress != nil {
		var ingressLabels map[operatorv1beta1.LabelName]operatorv1beta1.LabelValue
		if len(opts.Network.Services.Ingress.Labels) > 0 {
			ingressLabels = make(map[operatorv1beta1.LabelName]operatorv1beta1.LabelValue, len(opts.Network.Services.Ingress.Labels))
			for k, v := range opts.Network.Services.Ingress.Labels {
				ingressLabels[operatorv1beta1.LabelName(k)] = operatorv1beta1.LabelValue(v)
			}
		}
		dataPlaneOptions.Network = operatorv1beta1.DataPlaneNetworkOptions{
			Services: &operatorv1beta1.DataPlaneServices{
				Ingress: &operatorv1beta1.DataPlaneServiceOptions{
					Type:                  opts.Network.Services.Ingress.Type,
					Annotations:           opts.Network.Services.Ingress.Annotations,
					Labels:                ingressLabels,
					ExternalTrafficPolicy: opts.Network.Services.Ingress.ExternalTrafficPolicy,
					Name:                  opts.Network.Services.Ingress.Name,
					IPFamilies:            opts.Network.Services.Ingress.IPFamilies,
					IPFamilyPolicy:        opts.Network.Services.Ingress.IPFamilyPolicy,
				},
			},
		}
	} else {
		dataPlaneOptions.Network = operatorv1beta1.DataPlaneNetworkOptions{
			Services: &operatorv1beta1.DataPlaneServices{
				Ingress: &operatorv1beta1.DataPlaneServiceOptions{
					Type: corev1.ServiceTypeLoadBalancer,
				},
			},
		}
	}

	return dataPlaneOptions
}

// mergeInfrastructureIntoDataPlane merges labels and annotations from
// Gateway.spec.infrastructure into the DataPlaneOptions spec. It is called
// after GatewayConfiguration options have been applied, so infrastructure
// values take precedence (last-write-wins).
//
// The merge rules are:
//   - infrastructure.labels -> DataPlane ingress Service labels AND pod template labels
//   - infrastructure.annotations -> DataPlane ingress Service annotations AND pod template annotations
func mergeInfrastructureIntoDataPlane(
	spec *operatorv1beta1.DataPlaneOptions,
	infra *gatewayv1.GatewayInfrastructure,
) {
	if infra == nil {
		return
	}

	// Convert GatewayInfrastructure maps to plain string maps.
	infraLabels := make(map[string]string, len(infra.Labels))
	for k, v := range infra.Labels {
		infraLabels[string(k)] = string(v)
	}
	infraAnnotations := make(map[string]string, len(infra.Annotations))
	for k, v := range infra.Annotations {
		infraAnnotations[string(k)] = string(v)
	}

	// --- Service labels and annotations ---
	if len(infraLabels) > 0 || len(infraAnnotations) > 0 {
		if spec.Network.Services == nil {
			spec.Network.Services = &operatorv1beta1.DataPlaneServices{}
		}
		if spec.Network.Services.Ingress == nil {
			spec.Network.Services.Ingress = &operatorv1beta1.DataPlaneServiceOptions{}
		}
		if len(infraLabels) > 0 {
			if spec.Network.Services.Ingress.Labels == nil {
				spec.Network.Services.Ingress.Labels = make(map[operatorv1beta1.LabelName]operatorv1beta1.LabelValue, len(infraLabels))
			}
			for k, v := range infraLabels {
				spec.Network.Services.Ingress.Labels[operatorv1beta1.LabelName(k)] = operatorv1beta1.LabelValue(v)
			}
		}
		if len(infraAnnotations) > 0 {
			if spec.Network.Services.Ingress.Annotations == nil {
				spec.Network.Services.Ingress.Annotations = make(map[string]string)
			}
			maps.Copy(spec.Network.Services.Ingress.Annotations, infraAnnotations)
		}
	}

	// --- Pod template labels and annotations ---
	if len(infraLabels) > 0 || len(infraAnnotations) > 0 {
		if spec.Deployment.PodTemplateSpec == nil {
			spec.Deployment.PodTemplateSpec = &corev1.PodTemplateSpec{}
		}
		if len(infraLabels) > 0 {
			if spec.Deployment.PodTemplateSpec.Labels == nil {
				spec.Deployment.PodTemplateSpec.Labels = make(map[string]string)
			}
			maps.Copy(spec.Deployment.PodTemplateSpec.Labels, infraLabels)
		}
		if len(infraAnnotations) > 0 {
			if spec.Deployment.PodTemplateSpec.Annotations == nil {
				spec.Deployment.PodTemplateSpec.Annotations = make(map[string]string)
			}
			maps.Copy(spec.Deployment.PodTemplateSpec.Annotations, infraAnnotations)
		}
	}
}

// setGatewayNameLabelInDataPlane adds the gateway.networking.k8s.io/gateway-name
// label (GEP-1762) to the DataPlane pod template and ingress Service so that the
// Gateway API conformance test can locate them via label selector.
// This is always called after mergeInfrastructureIntoDataPlane so that the label
// cannot be accidentally overridden by spec.infrastructure.
func setGatewayNameLabelInDataPlane(spec *operatorv1beta1.DataPlaneOptions, gatewayName string) {
	// --- Pod template ---
	if spec.Deployment.PodTemplateSpec == nil {
		spec.Deployment.PodTemplateSpec = &corev1.PodTemplateSpec{}
	}
	if spec.Deployment.PodTemplateSpec.Labels == nil {
		spec.Deployment.PodTemplateSpec.Labels = make(map[string]string)
	}
	spec.Deployment.PodTemplateSpec.Labels[consts.GatewayNameLabel] = gatewayName

	// --- Ingress Service ---
	if spec.Network.Services == nil {
		spec.Network.Services = &operatorv1beta1.DataPlaneServices{}
	}
	if spec.Network.Services.Ingress == nil {
		spec.Network.Services.Ingress = &operatorv1beta1.DataPlaneServiceOptions{}
	}
	if spec.Network.Services.Ingress.Labels == nil {
		spec.Network.Services.Ingress.Labels = make(map[operatorv1beta1.LabelName]operatorv1beta1.LabelValue)
	}
	spec.Network.Services.Ingress.Labels[operatorv1beta1.LabelName(consts.GatewayNameLabel)] = operatorv1beta1.LabelValue(gatewayName)
}

func gatewayAddressesFromService(svc corev1.Service) ([]gwtypes.GatewayStatusAddress, error) {
	addresses := make([]gwtypes.GatewayStatusAddress, 0, len(svc.Status.LoadBalancer.Ingress))

	switch svc.Spec.Type {
	case corev1.ServiceTypeLoadBalancer:
		for _, serviceAddr := range svc.Status.LoadBalancer.Ingress {
			if serviceAddr.IP != "" {
				addresses = append(addresses, gwtypes.GatewayStatusAddress{
					Value: serviceAddr.IP,
					Type:  new(gatewayv1.IPAddressType),
				})
			}
			if serviceAddr.Hostname != "" {
				addresses = append(addresses, gwtypes.GatewayStatusAddress{
					Value: serviceAddr.Hostname,
					Type:  new(gatewayv1.HostnameAddressType),
				})
			}
		}
	default:
		// if the Service is not a LoadBalancer, it will never have any public addresses and its status address list
		// will always be empty, so we use its internal IP instead
		if svc.Spec.ClusterIP == "" {
			return addresses, fmt.Errorf("service %s doesn't have a ClusterIP yet, not ready", svc.Name)
		}
		addresses = append(addresses, gwtypes.GatewayStatusAddress{
			Value: svc.Spec.ClusterIP,
			Type:  new(gatewayv1.IPAddressType),
		})
	}
	sort.SliceStable(addresses, func(i, j int) bool {
		left := addresses[i]
		right := addresses[j]
		leftRank := addressTypeRank(left.Type)
		rightRank := addressTypeRank(right.Type)
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		return left.Value < right.Value
	})

	return addresses, nil
}

func addressTypeRank(addrType *gatewayv1.AddressType) int {
	if addrType == nil {
		return 2
	}
	switch *addrType {
	case gatewayv1.HostnameAddressType:
		return 0
	case gatewayv1.IPAddressType:
		return 1
	default:
		return 2
	}
}

// mergeGatewayConfigurations merges two GatewayConfiguration objects.
func mergeGatewayConfigurations(gatewayConfig *GatewayConfiguration, localGatewayConfig *GatewayConfiguration) (*GatewayConfiguration, error) {
	// If localGatewayConfig is nil, return the original gatewayConfig
	if localGatewayConfig == nil {
		return gatewayConfig, nil
	}

	// Marshal both configurations to JSON
	baseBytes, err := json.Marshal(gatewayConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal JSON for gatewayConfig %s: %w", gatewayConfig.Name, err)
	}

	patchBytes, err := json.Marshal(localGatewayConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal JSON for localGatewayConfig %s: %w", localGatewayConfig.Name, err)
	}

	// Perform the strategic merge patch
	jsonResultBytes, err := strategicpatch.StrategicMergePatch(baseBytes, patchBytes, &GatewayConfiguration{})
	if err != nil {
		return nil, fmt.Errorf("failed to generate merge patch for %s: %w", gatewayConfig.Name, err)
	}

	// Unmarshal the result back to a GatewayConfiguration
	mergedConfig := gatewayConfig.DeepCopy()
	if err := json.Unmarshal(jsonResultBytes, mergedConfig); err != nil {
		return nil, fmt.Errorf("failed to unmarshal merged %s: %w", gatewayConfig.Name, err)
	}

	return mergedConfig, nil
}

func (r *Reconciler) getOrCreateGatewayConfiguration(
	ctx context.Context,
	gatewayClass *gatewayv1.GatewayClass,
	gateway *gatewayv1.Gateway,
) (*GatewayConfiguration, error) {
	gatewayConfig, err := gwconfigutils.GetFromParametersRef(ctx, r, gatewayClass.Spec.ParametersRef)
	if err != nil {
		return nil, fmt.Errorf("GatewayClass (%s): %w", gatewayClass.Name, err)
	}

	// Create a new variable of type *gatewayv1.ParametersReference
	localParametersRef := &gatewayv1.ParametersReference{}

	// Copy fields from gateway.Spec.Infrastructure.ParametersRef
	if gateway.Spec.Infrastructure != nil &&
		gateway.Spec.Infrastructure.ParametersRef != nil {
		localParametersRef.Group = gateway.Spec.Infrastructure.ParametersRef.Group
		localParametersRef.Kind = gateway.Spec.Infrastructure.ParametersRef.Kind
		localParametersRef.Name = gateway.Spec.Infrastructure.ParametersRef.Name

		// Namespace will be set as the gateway's namespace
		namespace := gatewayv1.Namespace(gateway.Namespace)
		localParametersRef.Namespace = &namespace

		localGatewayConfig, err := gwconfigutils.GetFromParametersRef(ctx, r, localParametersRef)
		if err != nil {
			return nil, fmt.Errorf("Gateway (%s): spec.instrastructure %w", gateway.Name, err)
		}

		// Merge localGatewayConfig into gatewayConfig
		mergedConfig, err := mergeGatewayConfigurations(gatewayConfig, localGatewayConfig)
		if err != nil {
			return nil, fmt.Errorf("Gateway (%s): spec.instrastructure %w", gateway.Name, err)
		}

		return mergedConfig, nil
	}

	return gatewayConfig, nil
}

func (r *Reconciler) ensureDataPlaneHasNetworkPolicy(
	ctx context.Context,
	gateway *gwtypes.Gateway,
	dataplane *operatorv1beta1.DataPlane,
	adminAPIEnabled bool,
) (createdOrUpdate bool, err error) {
	networkPolicies, err := gatewayutils.ListNetworkPoliciesForGateway(ctx, r.Client, gateway)
	if err != nil {
		return false, err
	}

	count := len(networkPolicies)
	if count > 1 {
		if err := k8sreduce.ReduceNetworkPolicies(ctx, r.Client, networkPolicies); err != nil {
			return false, err
		}
		return false, errors.New("number of networkPolicies reduced")
	}

	// generate the network policy that allows the KO pod to access the admin APIs of dataplane pods.
	generatedPolicy, err := generateDataPlaneNetworkPolicy(r.Namespace, dataplane, r.PodLabels, adminAPIEnabled)
	if err != nil {
		return false, fmt.Errorf("failed generating network policy for DataPlane %s: %w", dataplane.Name, err)
	}
	k8sutils.SetOwnerForObject(generatedPolicy, gateway)
	gatewayutils.LabelObjectAsGatewayManaged(generatedPolicy, gateway.Name)

	if count == 1 {
		var (
			metaUpdated    bool
			existingPolicy = &networkPolicies[0]
			old            = existingPolicy.DeepCopy()
		)
		metaUpdated, existingPolicy.ObjectMeta = k8sutils.EnsureObjectMetaIsUpdated(existingPolicy.ObjectMeta, generatedPolicy.ObjectMeta)

		if k8sresources.EnsureNetworkPolicyIsUpdated(existingPolicy, generatedPolicy) || metaUpdated {
			if err := r.Patch(ctx, existingPolicy, client.MergeFrom(old)); err != nil {
				return false, fmt.Errorf("failed updating DataPlane's NetworkPolicy %s: %w", existingPolicy.Name, err)
			}
			return true, nil
		}
		return false, nil
	}

	return true, r.Create(ctx, generatedPolicy)
}

// generateDataPlaneNetworkPolicy generates the NetworkPolicy that allows the KO pod to access admin API of dataplane pods.
// the params `namespace` and `podLabels` are namespace and labels of the KO pod itself, and `dataplane` is the target dataplane.
// When `adminAPIEnabled` is false (e.g. Konnect hybrid), no admin API ingress rule is added.
func generateDataPlaneNetworkPolicy(
	namespace string,
	dataplane *operatorv1beta1.DataPlane,
	podLabels map[string]string,
	adminAPIEnabled bool,
) (*networkingv1.NetworkPolicy, error) {
	var (
		protocolTCP          = corev1.ProtocolTCP
		protocolUDP          = corev1.ProtocolUDP
		adminAPISSLPorts     = []intstr.IntOrString{intstr.FromInt(consts.DataPlaneAdminAPIPort)}
		proxyPorts           = []intstr.IntOrString{intstr.FromInt(consts.DataPlaneProxyPort)}
		proxySSLPorts        = []intstr.IntOrString{intstr.FromInt(consts.DataPlaneProxySSLPort)}
		metricsPorts         = []intstr.IntOrString{intstr.FromInt(consts.DataPlaneMetricsPort)}
		streamListenPorts    []intstr.IntOrString
		streamUDPListenPorts []intstr.IntOrString
		// The label keys to match Kong operator pod.
		// To not create new NetworkPolicy on upgrade of , we just keep the keys marking the application
		// and remove the keys related to versions such as `version`,`pod-template-hash`,`helm.sh/chart`.
		podLabelSelectorKeys = []string{
			"app",
			"app.kubernetes.io/component",
			"app.kubernetes.io/instance",
			"app.kubernetes.io/name",
			"control-plane",
		}
	)

	// Check if KONG_PROXY_LISTEN and/or KONG_ADMIN_LISTEN are set in
	// DataPlaneDeploymentOptions and in that's the case then update NetworkPolicy
	// ports accordingly to allow communication on those ports.
	//
	// Note: for now only direct env variable manipulation is allowed (through
	// the .Env field in DataPlaneDeploymentOptions). EnvFrom is not taken into
	// account when updating NetworkPolicy ports.
	dpOpts := dataplane.Spec.DataPlaneOptions
	container := k8sutils.GetPodContainerByName(&dpOpts.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
	if proxyListen := k8sutils.EnvValueByName(container.Env, "KONG_PROXY_LISTEN"); proxyListen != "" {
		kongListenConfig, err := parseKongListenEnv(proxyListen)
		if err != nil {
			return nil, fmt.Errorf("failed parsing KONG_PROXY_LISTEN env: %w", err)
		}

		// Dual-stack listen values name the same port once per address family,
		// so deduplicate to keep the NetworkPolicy ports stable.
		proxyPorts = lo.Uniq(lo.Map(kongListenConfig.Endpoints, func(ep *proxyListenEndpoint, _ int) intstr.IntOrString {
			return intstr.FromInt(ep.Port)
		}))
		proxySSLPorts = lo.Uniq(lo.Map(kongListenConfig.SSLEndpoints, func(ep *proxyListenEndpoint, _ int) intstr.IntOrString {
			return intstr.FromInt(ep.Port)
		}))
	}
	if adminListen := strings.TrimSpace(k8sutils.EnvValueByName(container.Env, "KONG_ADMIN_LISTEN")); adminListen == "off" {
		adminAPISSLPorts = nil
	} else if adminListen != "" {
		kongListenConfig, err := parseKongListenEnv(adminListen)
		if err != nil {
			return nil, fmt.Errorf("failed parsing KONG_ADMIN_LISTEN env: %w", err)
		}
		adminAPISSLPorts = lo.Uniq(lo.Map(kongListenConfig.SSLEndpoints, func(ep *proxyListenEndpoint, _ int) intstr.IntOrString {
			return intstr.FromInt(ep.Port)
		}))
	}
	if streamListen := k8sutils.EnvValueByName(container.Env, "KONG_STREAM_LISTEN"); streamListen != "" {
		kongListenConfig, err := parseKongListenEnv(streamListen)
		if err != nil {
			return nil, fmt.Errorf("failed parsing KONG_STREAM_LISTEN env: %w", err)
		}
		streamUDPListenPorts = lo.Uniq(lo.Map(kongListenConfig.UDPEndpoints, func(ep *proxyListenEndpoint, _ int) intstr.IntOrString {
			return intstr.FromInt(ep.Port)
		}))
		// Include both plain-TCP entries (TCPRoute) and SSL entries (TLSRoute) — the
		// NetworkPolicy must allow ingress on every port Kong is listening on for stream.
		streamListenPorts = lo.Uniq(append(
			lo.Map(kongListenConfig.Endpoints, func(ep *proxyListenEndpoint, _ int) intstr.IntOrString {
				return intstr.FromInt(ep.Port)
			}),
			lo.Map(kongListenConfig.SSLEndpoints, func(ep *proxyListenEndpoint, _ int) intstr.IntOrString {
				return intstr.FromInt(ep.Port)
			})...,
		))
	}

	// Construct the policy to allow the KO pod to access DataPlane admin APIs.
	policyPeerForControllerPod := networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{
			MatchLabels: map[string]string{
				"kubernetes.io/metadata.name": namespace,
			},
		},
	}

	if len(podLabels) > 0 {
		matchPodLabels := map[string]string{}
		for _, key := range podLabelSelectorKeys {
			value, ok := podLabels[key]
			if ok {
				matchPodLabels[key] = value
			}
		}
		policyPeerForControllerPod.PodSelector = &metav1.LabelSelector{
			MatchLabels: matchPodLabels,
		}
	}
	limitAdminAPIIngress := networkingv1.NetworkPolicyIngressRule{
		Ports: lo.Map(adminAPISSLPorts, func(port intstr.IntOrString, _ int) networkingv1.NetworkPolicyPort {
			return networkingv1.NetworkPolicyPort{Protocol: &protocolTCP, Port: &port}
		}),
		From: []networkingv1.NetworkPolicyPeer{
			policyPeerForControllerPod,
		},
	}

	allowProxyIngress := networkingv1.NetworkPolicyIngressRule{
		Ports: append(
			lo.Map(proxyPorts, func(port intstr.IntOrString, _ int) networkingv1.NetworkPolicyPort {
				return networkingv1.NetworkPolicyPort{Protocol: &protocolTCP, Port: &port}
			}),
			lo.Map(proxySSLPorts, func(port intstr.IntOrString, _ int) networkingv1.NetworkPolicyPort {
				return networkingv1.NetworkPolicyPort{Protocol: &protocolTCP, Port: &port}
			})...,
		),
	}

	allowMetricsIngress := networkingv1.NetworkPolicyIngressRule{
		Ports: lo.Map(metricsPorts, func(port intstr.IntOrString, _ int) networkingv1.NetworkPolicyPort {
			return networkingv1.NetworkPolicyPort{Protocol: &protocolTCP, Port: &port}
		}),
	}

	ingressRules := []networkingv1.NetworkPolicyIngressRule{
		allowProxyIngress,
		allowMetricsIngress,
	}
	// An empty ports list would allow all ports, so skip the rule when there are no admin ports.
	if adminAPIEnabled && len(adminAPISSLPorts) > 0 {
		ingressRules = append([]networkingv1.NetworkPolicyIngressRule{limitAdminAPIIngress}, ingressRules...)
	}

	// Add a rule to allow ingress traffics to listened ports for stream proxy on dataplane pods.
	// Only add the rule when there are at least one stream proxy port because a rule with an empty port list allows ingress traffics to ALL ports,
	// then the whole NetworkPolicy allows ALL ingress traffics to the pods.
	if len(streamListenPorts) > 0 {
		allowStreamIngress := networkingv1.NetworkPolicyIngressRule{
			Ports: lo.Map(streamListenPorts, func(port intstr.IntOrString, _ int) networkingv1.NetworkPolicyPort {
				return networkingv1.NetworkPolicyPort{Protocol: &protocolTCP, Port: &port}
			}),
		}
		ingressRules = append(ingressRules, allowStreamIngress)
	}

	if len(streamUDPListenPorts) > 0 {
		allowStreamUDPIngress := networkingv1.NetworkPolicyIngressRule{
			Ports: lo.Map(streamUDPListenPorts, func(port intstr.IntOrString, _ int) networkingv1.NetworkPolicyPort {
				return networkingv1.NetworkPolicyPort{Protocol: &protocolUDP, Port: &port}
			}),
		}
		ingressRules = append(ingressRules, allowStreamUDPIngress)
	}

	return &networkingv1.NetworkPolicy{
		Namespace:    dataplane.Namespace,
		GenerateName: k8sutils.TrimGenerateName(fmt.Sprintf("%s-limit-admin-api-", dataplane.Name)),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": dataplane.Name,
				},
			},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
			},
			Ingress: ingressRules,
		},
	}, nil
}

// -----------------------------------------------------------------------------
// GatewayReconciler - Private type status-related utilities/wrappers
// -----------------------------------------------------------------------------

type gatewayConditionsAndListenersAwareT struct {
	*gatewayv1.Gateway
}

func gatewayConditionsAndListenersAware(gw *gwtypes.Gateway) gatewayConditionsAndListenersAwareT {
	return gatewayConditionsAndListenersAwareT{
		Gateway: gw,
	}
}

// GetConditions returns the status conditions.
func (g gatewayConditionsAndListenersAwareT) GetConditions() []metav1.Condition {
	return g.Status.Conditions
}

// SetConditions sets the status conditions.
func (g gatewayConditionsAndListenersAwareT) SetConditions(conditions []metav1.Condition) {
	g.Status.Conditions = conditions
}

// GetListenersConditions returns the listeners status.
func (g gatewayConditionsAndListenersAwareT) GetListenersConditions() []gatewayv1.ListenerStatus {
	return g.Status.Listeners
}

// SetListenersConditions sets the listeners status.
func (g gatewayConditionsAndListenersAwareT) SetListenersConditions(listeners []gatewayv1.ListenerStatus) {
	g.Status.Listeners = listeners
}

type listenerConditionAwareT struct {
	*gatewayv1.ListenerStatus
}

func listenerConditionsAware(listener *gatewayv1.ListenerStatus) listenerConditionAwareT {
	return listenerConditionAwareT{
		ListenerStatus: listener,
	}
}

// GetConditions returns the status conditions.
func (l listenerConditionAwareT) GetConditions() []metav1.Condition {
	return l.Conditions
}

// SetConditions sets the status conditions.
func (l listenerConditionAwareT) SetConditions(conditions []metav1.Condition) {
	l.Conditions = conditions
}

// GetSupportedKinds returns the supported route kinds.
func (l listenerConditionAwareT) GetSupportedKinds() []gatewayv1.RouteGroupKind {
	return l.SupportedKinds
}

// SetSupportedKinds sets the supported route kinds.
func (l listenerConditionAwareT) SetSupportedKinds(kinds []gatewayv1.RouteGroupKind) {
	l.SupportedKinds = kinds
}

type listenerEntryStatusAwareT struct {
	*gatewayv1.ListenerEntryStatus
}

func listenerEntryStatusAware(entry *gatewayv1.ListenerEntryStatus) listenerEntryStatusAwareT {
	return listenerEntryStatusAwareT{
		ListenerEntryStatus: entry,
	}
}

// GetConditions returns the listener conditions.
func (l listenerEntryStatusAwareT) GetConditions() []metav1.Condition {
	return l.Conditions
}

// SetConditions sets the listener conditions.
func (l listenerEntryStatusAwareT) SetConditions(conditions []metav1.Condition) {
	l.Conditions = conditions
}

// GetSupportedKinds returns the listener supported kinds.
func (l listenerEntryStatusAwareT) GetSupportedKinds() []gatewayv1.RouteGroupKind {
	return l.SupportedKinds
}

// SetSupportedKinds sets the listener supported kinds.
func (l listenerEntryStatusAwareT) SetSupportedKinds(kinds []gatewayv1.RouteGroupKind) {
	l.SupportedKinds = kinds
}

// listenerStatusAccessor gives applyResolvedRefsAndSupportedKinds access to the
// conditions and supportedKinds of a Gateway ListenerStatus or a ListenerSet
// ListenerEntryStatus.
type listenerStatusAccessor interface {
	GetConditions() []metav1.Condition
	SetConditions([]metav1.Condition)
	GetSupportedKinds() []gatewayv1.RouteGroupKind
	SetSupportedKinds([]gatewayv1.RouteGroupKind)
}

// findListenerStatus returns the status entry for name, or nil when absent.
func findListenerStatus(statuses []gatewayv1.ListenerStatus, name gatewayv1.SectionName) *gatewayv1.ListenerStatus {
	for i := range statuses {
		if statuses[i].Name == name {
			return &statuses[i]
		}
	}
	return nil
}

// ensureListenerStatus returns the status entry for name, appending an empty
// entry when the status list has none.
func (g gatewayConditionsAndListenersAwareT) ensureListenerStatus(name gatewayv1.SectionName) *gatewayv1.ListenerStatus {
	if s := findListenerStatus(g.Status.Listeners, name); s != nil {
		return s
	}
	g.Status.Listeners = append(g.Status.Listeners, gatewayv1.ListenerStatus{
		Name:           name,
		Conditions:     []metav1.Condition{},
		SupportedKinds: []gatewayv1.RouteGroupKind{},
	})
	return &g.Status.Listeners[len(g.Status.Listeners)-1]
}

// applyResolvedRefsAndSupportedKinds stores the SupportedKinds (only for accepted
// listeners), the ResolvedRefs condition, and demotes Programmed when references
// are not resolved.
func applyResolvedRefsAndSupportedKinds(
	lStatus listenerStatusAccessor,
	generation int64,
	supportedKinds []gatewayv1.RouteGroupKind,
	resolvedRefsCondition metav1.Condition,
) {
	// Only report SupportedKinds for listeners whose Accepted condition is True.
	//
	// NOTE: the Gateway API conformance helper `gatewayListenersMatch`
	// (sigs.k8s.io/gateway-api conformance/utils/kubernetes), used by tests like
	// TLSRouteListenerMixedTerminationNotSupported, asserts an exact-empty
	// SupportedKinds for listeners the test expects to be rejected, so any
	// non-empty value here fails the test. The Gateway API spec does not define
	// the expected value for an unaccepted listener, so we follow the conformance
	// helper's convention.
	// setAcceptedAndAttachedRoutes() always runs before this function, so the
	// Accepted condition is guaranteed to be present.
	accepted, ok := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.ListenerConditionAccepted), lStatus)
	if ok && accepted.Status == metav1.ConditionTrue {
		lStatus.SetSupportedKinds(supportedKinds)
	} else {
		// Carried-over listener statuses may hold SupportedKinds from when
		// the listener was accepted; clear them to match a fresh status.
		// Keep the slice non-nil: Gateway API CRDs before v1.5 (OpenShift
		// 4.19 to 4.22) require supportedKinds. A nil slice is omitted from
		// JSON, so the field goes missing and the API server rejects the
		// whole status. An empty list satisfies the old CRDs.
		lStatus.SetSupportedKinds([]gatewayv1.RouteGroupKind{})
	}

	k8sutils.SetCondition(resolvedRefsCondition, lStatus)
	if resolvedRefsCondition.Status == metav1.ConditionFalse {
		// Unresolved references keep the listener from serving: a
		// carried-over Programmed=True must not outlive them. This mirrors
		// the guard in setListenersStatus.
		k8sutils.SetCondition(metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionProgrammed),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.ListenerReasonPending),
			Message:            "Listener references are not resolved yet.",
			ObservedGeneration: generation,
			LastTransitionTime: metav1.Now(),
		}, lStatus)
	}
}

// routeKindSet holds the route kinds whose CRDs the cluster serves.
// A nil set means that all kinds are installed, which is the behaviour when CRD detection did not run.
type routeKindSet map[gatewayv1.Kind]struct{}

func (s routeKindSet) has(kind gatewayv1.Kind) bool {
	if s == nil {
		return true
	}
	_, ok := s[kind]
	return ok
}

// detectInstalledRouteKinds returns the route kinds whose CRDs the mapper can
// resolve. HTTPRoute is always included: it is a required CRD, so the Gateway
// controller cannot start without it.
func detectInstalledRouteKinds(mapper apimeta.RESTMapper) (routeKindSet, error) {
	installed := routeKindSet{"HTTPRoute": {}}
	for kind, gvr := range map[gatewayv1.Kind]schema.GroupVersionResource{
		"TLSRoute":  {Group: gatewayv1.GroupVersion.Group, Version: gatewayv1.GroupVersion.Version, Resource: "tlsroutes"},
		"GRPCRoute": {Group: gatewayv1.GroupVersion.Group, Version: gatewayv1.GroupVersion.Version, Resource: "grpcroutes"},
		"UDPRoute":  {Group: gatewayv1.GroupVersion.Group, Version: gatewayv1.GroupVersion.Version, Resource: "udproutes"},
		"TCPRoute":  {Group: gatewayv1.GroupVersion.Group, Version: gatewayv1.GroupVersion.Version, Resource: "tcproutes"},
	} {
		exists, err := k8sutils.CRDExists(mapper, gvr)
		if err != nil {
			return nil, fmt.Errorf("failed to check if %s CRD exists: %w", kind, err)
		}
		if exists {
			installed[kind] = struct{}{}
		}
	}
	return installed, nil
}

// supportedRoutesByProtocol returns a map of maps to relate each protocolType with the
// set of supported Routes.
//
// Note: the inner maps have only one element as for now, but in future they will be improved,
// as each protocolType can be compatible with many different route types.
func supportedRoutesByProtocol() map[gatewayv1.ProtocolType]map[gatewayv1.Kind]struct{} {
	return map[gatewayv1.ProtocolType]map[gatewayv1.Kind]struct{}{
		gatewayv1.HTTPProtocolType:  {"HTTPRoute": {}, "GRPCRoute": {}},
		gatewayv1.HTTPSProtocolType: {"HTTPRoute": {}, "GRPCRoute": {}},
		gatewayv1.TLSProtocolType:   {"TLSRoute": {}},
		gatewayv1.TCPProtocolType:   {"TCPRoute": {}},
		gatewayv1.UDPProtocolType:   {"UDPRoute": {}},
	}
}

// initProgrammedAndListenersStatus initializes the gateway Programmed condition
// by setting the underlying Gateway Programmed status to false.
// It also sets the listeners Programmed condition by setting the underlying
// Listener Programmed status to false.
func (g *gatewayConditionsAndListenersAwareT) initProgrammedAndListenersStatus() {
	programmedCond, ok := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.GatewayConditionProgrammed), g)
	if !ok || programmedCond.ObservedGeneration != g.Generation {
		k8sutils.SetCondition(
			k8sutils.NewConditionWithGeneration(
				kcfgconsts.ConditionType(gatewayv1.GatewayConditionProgrammed),
				metav1.ConditionFalse,
				kcfgconsts.ConditionReason(gatewayv1.GatewayReasonPending),
				kcfgdataplane.DependenciesNotReadyMessage,
				g.Generation,
			),
			g,
		)
	}
	for _, listener := range g.Spec.Listeners {
		lStatus := listenerConditionsAware(g.ensureListenerStatus(listener.Name))
		cond, ok := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.ListenerConditionProgrammed), lStatus)
		if !ok || cond.ObservedGeneration != g.Generation {
			k8sutils.SetCondition(metav1.Condition{
				Type:               string(gatewayv1.ListenerConditionProgrammed),
				Status:             metav1.ConditionFalse,
				Reason:             string(gatewayv1.ListenerReasonPending),
				ObservedGeneration: g.Generation,
				LastTransitionTime: metav1.Now(),
			}, lStatus)
		}
	}
}

func (g *gatewayConditionsAndListenersAwareT) setResolvedRefsAndSupportedKinds(
	ctx context.Context, c client.Client, referenceGrantVersion schema.GroupVersion, installedRouteKinds routeKindSet, watchNamespaces []string,
) error {
	for _, listener := range g.Spec.Listeners {
		supportedKinds, resolvedRefsCondition, _, err := getSupportedKindsWithResolvedRefsCondition(
			ctx, c, referenceGrantVersion, g.Gateway, g.Gateway, g.Generation, listener, installedRouteKinds, watchNamespaces,
		)
		if err != nil {
			return err
		}
		lStatus := listenerConditionsAware(g.ensureListenerStatus(listener.Name))
		applyResolvedRefsAndSupportedKinds(lStatus, g.Generation, supportedKinds, resolvedRefsCondition)
	}
	return nil
}

// initListenersStatus initializes the listener status for a given gateway.
// Existing status entries are carried over by listener name: their conditions
// are then refreshed in place, which keeps LastTransitionTime stable across
// reconciliations when nothing changed.
func (g *gatewayConditionsAndListenersAwareT) initListenersStatus() {
	existing := make(map[gatewayv1.SectionName]gatewayv1.ListenerStatus, len(g.Status.Listeners))
	for _, l := range g.Status.Listeners {
		existing[l.Name] = l
	}
	listenersStatus := make([]gatewayv1.ListenerStatus, len(g.Spec.Listeners))
	for i, listener := range g.Spec.Listeners {
		if prev, ok := existing[listener.Name]; ok {
			listenersStatus[i] = prev
			continue
		}
		listenersStatus[i] = gatewayv1.ListenerStatus{
			Name:       listener.Name,
			Conditions: []metav1.Condition{},
			// Gateway API CRDs before v1.5 (OpenShift 4.19 to 4.22) require supportedKinds.
			// A nil slice is omitted from JSON and the API server rejects the whole status.
			SupportedKinds: []gatewayv1.RouteGroupKind{},
		}
	}
	g.Status.Listeners = listenersStatus
}

// setAcceptedAndAttachedRoutes sets the listeners and gateway Accepted condition according to the Gateway API specification.
// It also sets the AttachedRoutes field in the listener status.
// portUnavailable holds the message of each listener that the Kong port reservation
// refused, keyed by listener name (see portUnavailableGatewayListeners). Those listeners
// get Accepted=False with reason PortUnavailable.
func (g *gatewayConditionsAndListenersAwareT) setAcceptedAndAttachedRoutes(
	ctx context.Context, c client.Client, installedRouteKinds routeKindSet, portUnavailable map[gatewayv1.SectionName]string,
) error {
	for _, listener := range g.Spec.Listeners {
		acceptedCondition := metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionAccepted),
			Status:             metav1.ConditionTrue,
			Reason:             string(gatewayv1.ListenerReasonAccepted),
			LastTransitionTime: metav1.Now(),
			ObservedGeneration: g.Generation,
		}

		if _, protocolSupported := supportedRoutesByProtocol()[listener.Protocol]; !protocolSupported {
			acceptedCondition.Status = metav1.ConditionFalse
			acceptedCondition.Reason = string(gatewayv1.ListenerReasonUnsupportedProtocol)
		}
		lStatus := listenerConditionsAware(g.ensureListenerStatus(listener.Name))
		// Per Gateway API spec, conflicting listeners must not be accepted:
		// "The implementation MUST NOT pick one conflicting Listener as the winner.
		// ALL indistinct Listeners must not be accepted for processing."
		// setConflicted() has already run, so the Conflicted condition is available here.
		if conflicted, ok := k8sutils.GetCondition(
			kcfgconsts.ConditionType(gatewayv1.ListenerConditionConflicted), lStatus,
		); ok && conflicted.Status == metav1.ConditionTrue {
			acceptedCondition.Status = metav1.ConditionFalse
			acceptedCondition.Reason = conflicted.Reason
		}
		// A listener refused by the Kong port reservation is not accepted either.
		// Only the Accepted condition carries PortUnavailable: Conflicted stays as
		// setConflicted() computed it.
		if msg, refused := portUnavailable[listener.Name]; refused {
			acceptedCondition.Status = metav1.ConditionFalse
			acceptedCondition.Reason = string(gatewayv1.ListenerReasonPortUnavailable)
			acceptedCondition.Message = msg
		}
		// SetCondition keeps the stored condition (including LastTransitionTime)
		// when nothing changed, instead of re-timestamping on every reconcile.
		k8sutils.SetCondition(acceptedCondition, lStatus)

		// AttachedRoutes
		count, err := countAttachedRoutesForGatewayListener(ctx, g.Gateway, listener, c, installedRouteKinds)
		if err != nil {
			return fmt.Errorf("failed to count attached routes for Gateway %s: %w", client.ObjectKeyFromObject(g), err)
		}

		lStatus.AttachedRoutes = count
	}

	k8sutils.SetAcceptedConditionOnGateway(g)
	return nil
}

type routeParentMatcher func(
	kind gatewayv1.Kind,
	routeNamespace string,
	ref gatewayv1.ParentReference,
	listener gatewayv1.Listener,
	hostnames []gatewayv1.Hostname,
) bool

type attachedRoutesTarget struct {
	ownerKey           client.ObjectKey
	ownerKind          string
	namespace          string
	requiresNamespaces bool
	match              routeParentMatcher
}

// countAttachedRoutesForListener counts the routes selecting the listener, honoring
// allowedRoutes and the installed route kinds. The owner-specific matching is in target.
func countAttachedRoutesForListener(
	ctx context.Context,
	cl client.Client,
	listener gwtypes.Listener,
	installedRouteKinds routeKindSet,
	target attachedRoutesTarget,
) (int32, error) {
	allowedRoutes := listener.AllowedRoutes
	if allowedRoutes == nil {
		return 0, fmt.Errorf("AllowedRoutes is nil for listener %s in %s %s",
			listener.Name, target.ownerKind, target.ownerKey)
	}
	namespaces := allowedRoutes.Namespaces
	if target.requiresNamespaces && (namespaces == nil || namespaces.From == nil) {
		return 0, fmt.Errorf("AllowedRoutes.Namespaces is nil for listener %s in %s %s",
			listener.Name, target.ownerKind, target.ownerKey)
	}

	var (
		opts     []client.ListOption
		nsFilter map[string]struct{}
	)
	from := gatewayv1.NamespacesFromSame
	if namespaces != nil && namespaces.From != nil {
		from = *namespaces.From
	}
	switch from {
	case gatewayv1.NamespacesFromNone:
		return 0, nil
	case gatewayv1.NamespacesFromAll:
	case gatewayv1.NamespacesFromSame:
		opts = append(opts, client.InNamespace(target.namespace))
	case gatewayv1.NamespacesFromSelector:
		selector, err := metav1.LabelSelectorAsSelector(namespaces.Selector)
		if err != nil {
			return 0, fmt.Errorf("failed to create requirement for namespace selector (for %s %s): %w",
				target.ownerKind, target.ownerKey, err)
		}
		var nsList corev1.NamespaceList
		if err := cl.List(ctx, &nsList, client.MatchingLabelsSelector{Selector: selector}); err != nil {
			if apierrors.IsNotFound(err) {
				return 0, nil
			}
			return 0, fmt.Errorf("failed to list namespaces for %s %s: %w", target.ownerKind, target.ownerKey, err)
		}
		if len(nsList.Items) == 0 {
			return 0, nil
		}
		nsFilter = make(map[string]struct{}, len(nsList.Items))
		for _, ns := range nsList.Items {
			nsFilter[ns.Name] = struct{}{}
		}
	}

	kindsForProtocol, protocolSupported := supportedRoutesByProtocol()[listener.Protocol]
	if !protocolSupported {
		return 0, nil
	}
	var count int32
	for k := range kindsForProtocol {
		if len(allowedRoutes.Kinds) > 0 && lo.NoneBy(allowedRoutes.Kinds, func(gvk gatewayv1.RouteGroupKind) bool {
			return gvk.Kind == k && (gvk.Group == nil || *gvk.Group == gatewayv1.Group(gatewayv1.GroupVersion.Group))
		}) {
			continue
		}
		if !installedRouteKinds.has(k) {
			continue
		}
		n, err := countAttachedRoutesOfKind(ctx, cl, k, opts, nsFilter, listener, target)
		if err != nil {
			if apimeta.IsNoMatchError(err) {
				continue
			}
			return 0, fmt.Errorf("failed to list %s for %s %s when counting AttachedRoutes: %w",
				k, target.ownerKind, target.ownerKey, err)
		}
		count += n
	}
	return count, nil
}

func countAttachedRoutesOfKind(
	ctx context.Context,
	cl client.Client,
	kind gatewayv1.Kind,
	opts []client.ListOption,
	nsFilter map[string]struct{},
	listener gwtypes.Listener,
	target attachedRoutesTarget,
) (int32, error) {
	switch kind {
	case "HTTPRoute":
		var list gwtypes.HTTPRouteList
		if err := cl.List(ctx, &list, opts...); err != nil {
			return 0, err
		}
		return countRoutesMatchingTarget(target, kind, listener, list.Items, nsFilter,
			func(r gwtypes.HTTPRoute) []gatewayv1.ParentReference { return r.Spec.ParentRefs },
			func(r gwtypes.HTTPRoute) []gatewayv1.Hostname { return r.Spec.Hostnames },
			func(r gwtypes.HTTPRoute) string { return r.Namespace }), nil
	case "TLSRoute":
		var list gwtypes.TLSRouteList
		if err := cl.List(ctx, &list, opts...); err != nil {
			return 0, err
		}
		return countRoutesMatchingTarget(target, kind, listener, list.Items, nsFilter,
			func(r gwtypes.TLSRoute) []gatewayv1.ParentReference { return r.Spec.ParentRefs },
			func(r gwtypes.TLSRoute) []gatewayv1.Hostname { return r.Spec.Hostnames },
			func(r gwtypes.TLSRoute) string { return r.Namespace }), nil
	case "GRPCRoute":
		var list gwtypes.GRPCRouteList
		if err := cl.List(ctx, &list, opts...); err != nil {
			return 0, err
		}
		return countRoutesMatchingTarget(target, kind, listener, list.Items, nsFilter,
			func(r gwtypes.GRPCRoute) []gatewayv1.ParentReference { return r.Spec.ParentRefs },
			func(r gwtypes.GRPCRoute) []gatewayv1.Hostname { return r.Spec.Hostnames },
			func(r gwtypes.GRPCRoute) string { return r.Namespace }), nil
	case "UDPRoute":
		var list gwtypes.UDPRouteList
		if err := cl.List(ctx, &list, opts...); err != nil {
			return 0, err
		}
		return countRoutesMatchingTarget(target, kind, listener, list.Items, nsFilter,
			func(r gwtypes.UDPRoute) []gatewayv1.ParentReference { return r.Spec.ParentRefs },
			nil,
			func(r gwtypes.UDPRoute) string { return r.Namespace }), nil
	case "TCPRoute":
		var list gwtypes.TCPRouteList
		if err := cl.List(ctx, &list, opts...); err != nil {
			return 0, err
		}
		return countRoutesMatchingTarget(target, kind, listener, list.Items, nsFilter,
			func(r gwtypes.TCPRoute) []gatewayv1.ParentReference { return r.Spec.ParentRefs },
			nil,
			func(r gwtypes.TCPRoute) string { return r.Namespace }), nil
	default:
		return 0, fmt.Errorf("unsupported route kind: %s", kind)
	}
}

func countRoutesMatchingTarget[T any](
	target attachedRoutesTarget,
	kind gatewayv1.Kind,
	listener gwtypes.Listener,
	routes []T,
	nsFilter map[string]struct{},
	parentRefs func(T) []gatewayv1.ParentReference,
	hostnames func(T) []gatewayv1.Hostname,
	namespace func(T) string,
) int32 {
	filtered := filterRoutesByNamespace(routes, nsFilter, namespace)
	var count int32
	for _, route := range filtered {
		var routeHostnames []gatewayv1.Hostname
		if hostnames != nil {
			routeHostnames = hostnames(route)
		}
		if lo.ContainsBy(parentRefs(route), func(ref gatewayv1.ParentReference) bool {
			return target.match(kind, namespace(route), ref, listener, routeHostnames)
		}) {
			count++
		}
	}
	return count
}

func gatewayListenerRouteMatch(g *gwtypes.Gateway) routeParentMatcher {
	return func(kind gatewayv1.Kind, routeNamespace string, ref gatewayv1.ParentReference, listener gatewayv1.Listener, hostnames []gatewayv1.Hostname) bool {
		if !gatewayapipkg.ParentRefSelects(routeNamespace, ref, gwtypes.KindGateway, g.Namespace, g.Name) {
			return false
		}
		if ref.SectionName != nil && *ref.SectionName != listener.Name {
			return false
		}
		// A SectionName/Port pair whose port does not match the named listener is
		// rejected, even for L7 kinds that do not check the port.
		if ref.SectionName != nil && ref.Port != nil && *ref.Port != listener.Port {
			return false
		}
		switch kind {
		case "UDPRoute", "TCPRoute":
			return ref.Port == nil || *ref.Port == listener.Port
		default:
			return listenerHostnameIntersectsRouteHostnames(listener.Hostname, hostnames)
		}
	}
}

// countAttachedRoutesForGatewayListener counts the number of attached routes for a given listener.
// It takes into account the AllowedRoutes field in the listener spec and route's ParentRefs.
// It returns the number of attached routes and an error.
func countAttachedRoutesForGatewayListener(
	ctx context.Context, g *gwtypes.Gateway, listener gwtypes.Listener, cl client.Client, installedRouteKinds routeKindSet,
) (int32, error) {
	return countAttachedRoutesForListener(ctx, cl, listener, installedRouteKinds, attachedRoutesTarget{
		ownerKey:           client.ObjectKeyFromObject(g),
		ownerKind:          "gateway",
		namespace:          g.Namespace,
		requiresNamespaces: true,
		match:              gatewayListenerRouteMatch(g),
	})
}

func listenerSetRoutesEnabled(gatewayConfig *GatewayConfiguration) bool {
	if gatewayConfig == nil || gatewayConfig.Spec.ControlPlaneOptions == nil {
		return false
	}
	return lo.ContainsBy(gatewayConfig.Spec.ControlPlaneOptions.Controllers, func(c operatorv2beta1.ControlPlaneController) bool {
		return c.Name == "GWAPI_LISTENERSET" && c.State == operatorv2beta1.ControllerStateEnabled
	})
}

// countAttachedRoutesForListenerSetListener counts the routes whose parentRef
// targets the ListenerSet and selects the listener, honoring the listener's
// allowedRoutes. It returns 0 when the ListenerSet CRD is absent or the
// ListenerSet routes controller is disabled.
func (r *Reconciler) countAttachedRoutesForListenerSetListener(
	ctx context.Context,
	set *gatewayv1.ListenerSet,
	listener gatewayv1.Listener,
	installedRouteKinds routeKindSet,
	routesEnabled bool,
) (int32, error) {
	if !r.listenerSetInstalled || !routesEnabled {
		return 0, nil
	}
	return countAttachedRoutesForListener(ctx, r.Client, listener, installedRouteKinds, attachedRoutesTarget{
		ownerKey:  client.ObjectKeyFromObject(set),
		ownerKind: "ListenerSet",
		namespace: set.Namespace,
		match: func(_ gatewayv1.Kind, routeNamespace string, ref gatewayv1.ParentReference, listener gatewayv1.Listener, hostnames []gatewayv1.Hostname) bool {
			return gatewayapipkg.ParentRefSelects(routeNamespace, ref, gwtypes.KindListenerSet, set.Namespace, set.Name) &&
				(ref.SectionName == nil || *ref.SectionName == listener.Name) &&
				(ref.Port == nil || *ref.Port == listener.Port) &&
				(hostnames == nil || listenerHostnameIntersectsRouteHostnames(listener.Hostname, hostnames))
		},
	})
}

// filterRoutesByNamespace keeps only the routes whose namespace is in allowed.
// A nil allowed set means that every namespace is allowed, and the routes are returned unchanged.
func filterRoutesByNamespace[T any](routes []T, allowed map[string]struct{}, namespaceOf func(T) string) []T {
	if allowed == nil {
		return routes
	}
	return lo.Filter(routes, func(r T, _ int) bool {
		_, ok := allowed[namespaceOf(r)]
		return ok
	})
}

func listenerHostnameIntersectsRouteHostnames(
	listenerHostname *gatewayv1.Hostname,
	routeHostnames []gatewayv1.Hostname,
) bool {
	lH := lo.FromPtr(listenerHostname)
	if lH == "" || len(routeHostnames) == 0 {
		return true
	}

	for _, routeHostname := range routeHostnames {
		if hostnamesMatches(lH, routeHostname) || hostnamesMatches(routeHostname, lH) {
			return true
		}
	}

	return false
}

func hostnamesMatches(hostnamePattern, hostnameToTest gatewayv1.Hostname) bool {
	pattern := strings.ToLower(string(hostnamePattern))
	hostname := strings.ToLower(string(hostnameToTest))
	res, err := path.Match(pattern, hostname)
	if err != nil {
		return false
	}
	return res
}

// setConflicted sets the gateway Conflicted condition according to the Gateway API specification.
func (g *gatewayConditionsAndListenersAwareT) setConflicted() {
	for i, l := range g.Spec.Listeners {
		conflictedCondition := metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionConflicted),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.ListenerReasonNoConflicts),
			LastTransitionTime: metav1.Now(),
			ObservedGeneration: g.Generation,
		}
		for j, l2 := range g.Spec.Listeners {
			if i == j {
				continue
			}
			if reason, ok := listenersConflictReason(l, l2); ok {
				conflictedCondition.Status = metav1.ConditionTrue
				conflictedCondition.Reason = string(reason)
				break
			}
		}
		listenerConditions := listenerConditionsAware(g.ensureListenerStatus(l.Name))
		k8sutils.SetCondition(conflictedCondition, listenerConditions)
	}
}

// setProgrammed sets the gateway Programmed condition by setting the underlying
// Gateway Programmed status to true.
// It also sets the listeners Programmed condition by setting the underlying
// Listener Programmed status to true.
func (g *gatewayConditionsAndListenersAwareT) setProgrammed(listenersStatus metav1.ConditionStatus) {
	k8sutils.SetProgrammed(g)
	g.setListenersStatus(listenersStatus)
}

// setProgrammedWhileControlPlaneNotReady sets the Gateway Programmed condition
// while its ControlPlane is not ready, and reports whether Programmed was kept.
// It does not change the listener conditions: they come from the DataPlane
// readiness, and the ControlPlane admits routes based on them.
func setProgrammedWhileControlPlaneNotReady(old, current gatewayConditionsAndListenersAwareT) (kept bool) {
	if keepProgrammedWhileControlPlaneStarts(old, current) {
		return true
	}
	k8sutils.SetProgrammed(&current)
	return false
}

// keepProgrammedWhileControlPlaneStarts reports whether the Gateway keeps
// Programmed=True while its ControlPlane waits to become ready, for example
// after an operator restart. The DataPlanes still serve the last configuration.
// The ControlPlane does not admit routes for a Gateway that is not Programmed,
// so a change to Programmed=False makes it push a configuration without routes.
func keepProgrammedWhileControlPlaneStarts(old, current gatewayConditionsAndListenersAwareT) bool {
	programmed, ok := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.GatewayConditionProgrammed), old)
	if !ok || programmed.Status != metav1.ConditionTrue || programmed.ObservedGeneration != current.Generation {
		return false
	}
	if !k8sutils.HasConditionTrue(kcfggateway.DataPlaneReadyType, current) {
		return false
	}
	cpReady, ok := k8sutils.GetCondition(kcfggateway.ControlPlaneReadyType, current)
	return ok &&
		cpReady.Status != metav1.ConditionTrue &&
		cpReady.Reason == string(kcfgdataplane.WaitingToBecomeReadyReason)
}

// setListenersProgrammedPending resets the listeners Programmed condition to
// False/Pending. initListenersStatus keeps listener statuses, so paths that
// report a degraded DataPlane must reset this condition before they persist status.
func (g *gatewayConditionsAndListenersAwareT) setListenersProgrammedPending() {
	for i := range g.Status.Listeners {
		lStatus := listenerConditionsAware(&g.Status.Listeners[i])
		k8sutils.SetCondition(metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionProgrammed),
			Status:             metav1.ConditionFalse,
			Reason:             string(gatewayv1.ListenerReasonPending),
			ObservedGeneration: g.Generation,
			LastTransitionTime: metav1.Now(),
		}, lStatus)
	}
}

func (g *gatewayConditionsAndListenersAwareT) setListenersStatus(status metav1.ConditionStatus) {
	for i := range g.Status.Listeners {
		listener := &g.Status.Listeners[i]
		reason := gatewayv1.ListenerReasonProgrammed
		if status != metav1.ConditionTrue {
			// The Gateway API defines reason Programmed only for True. A listener that
			// is not Programmed for a transient cause is Pending.
			reason = gatewayv1.ListenerReasonPending
		}
		programmedCondition := metav1.Condition{
			Type:               string(gatewayv1.ListenerConditionProgrammed),
			Status:             status,
			Reason:             string(reason),
			ObservedGeneration: g.GetGeneration(),
			LastTransitionTime: metav1.Now(),
		}
		listenerStatus := listenerConditionsAware(listener)
		accepted, hasAccepted := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.ListenerConditionAccepted), listenerStatus)
		resolved, hasResolved := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.ListenerConditionResolvedRefs), listenerStatus)
		switch {
		case hasAccepted && accepted.Status == metav1.ConditionFalse && accepted.Reason == string(gatewayv1.ListenerReasonPortUnavailable):
			programmedCondition.Status = metav1.ConditionFalse
			programmedCondition.Reason = string(gatewayv1.ListenerReasonInvalid)
			programmedCondition.Message = "Listener is not accepted: its port is unavailable."
		case hasResolved && resolved.Status == metav1.ConditionFalse:
			programmedCondition.Status = metav1.ConditionFalse
			programmedCondition.Reason = string(gatewayv1.ListenerReasonPending)
			programmedCondition.Message = "Listener references are not resolved yet."
		}
		k8sutils.SetCondition(programmedCondition, listenerStatus)
	}
}

// setDataPlaneOptionsForListeners configures DataPlaneOptions in generated DataPlane from the
// effective listener list of the Gateway (see buildEffectiveListeners). It includes
// configuring deployment options and ingress service options. Only the entries that render
// ports are used (see effectiveListener.rendersPorts).
func setDataPlaneOptionsForListeners(
	opts *operatorv1beta1.DataPlaneOptions,
	listeners []effectiveListener,
	listenersOpts []operatorv2beta1.GatewayConfigurationListenerOptions,
	dataPlaneIPFamily ipfamily.IPFamily,
) error {
	listenerPortToKongListenPort, err := setDataPlaneDeploymentListenPorts(opts, listeners, dataPlaneIPFamily)
	if err != nil {
		return err
	}

	return setDataPlaneIngressServicePorts(opts, listeners, listenersOpts, listenerPortToKongListenPort)
}

// setDataPlaneDeploymentListenPorts configures deploymentOptions to set listen ports of the generated DataPlane.
// It returns the map from the listener's port to the Kong port.
//
// Only the entries that render ports are used. The first such entry in list order decides
// the Kong port of its listener port (see effectiveListener.kongPort). KONG_PORT_MAPS lists
// each listener port once, sorted by Kong port and then by listener port.
// KONG_STREAM_LISTEN holds one listen per Kong port and socket type (TCP and TLS share
// the TCP socket, UDP has its own), from the first stream entry in list order, sorted by
// Kong port and then by protocol. Only entries whose listener port maps to their own Kong
// port get a listen. TLS listeners that share a port therefore share one `ssl` listen.
func setDataPlaneDeploymentListenPorts(
	opts *operatorv1beta1.DataPlaneOptions,
	listeners []effectiveListener,
	dataPlaneIPFamily ipfamily.IPFamily,
) (map[int]int, error) {

	if opts.Deployment.PodTemplateSpec == nil {
		return nil, errors.New("podTemplateSpec in DeploymentOptions not initialized")
	}
	container := k8sutils.GetPodContainerByName(&opts.Deployment.PodTemplateSpec.Spec, consts.DataPlaneProxyContainerName)
	if container == nil {
		return nil, errors.New("dataPlane proxy container not initialized")
	}

	listenerPortToKongListenPort := map[int]int{}
	var errs error
	for i, l := range listeners {
		if !l.rendersPorts() {
			continue
		}
		switch l.Listener.Protocol {
		case gatewayv1.HTTPProtocolType, gatewayv1.HTTPSProtocolType,
			gatewayv1.TLSProtocolType, gatewayv1.TCPProtocolType, gatewayv1.UDPProtocolType:
		default:
			errs = errors.Join(errs, fmt.Errorf("listener %d uses unsupported protocol %s", i, l.Listener.Protocol))
			continue
		}
		// The first entry on a listener port wins it.
		if _, ok := listenerPortToKongListenPort[int(l.Listener.Port)]; !ok {
			listenerPortToKongListenPort[int(l.Listener.Port)] = l.kongPort()
		}
	}

	if errs != nil {
		return nil, errs
	}

	// Extract stream (TLS/TCP/UDP) listeners with the Kong port they map to. A stream
	// listener whose listener port is held by an entry with another Kong port gets no
	// listen, since no traffic reaches its Kong port.
	//
	// Kong (nginx) cannot listen twice on the same address and port with the same socket
	// type, so TCP and TLS listeners (both TCP sockets) on one Kong port share a single
	// listen: the first entry in list order decides whether it uses `ssl`. This only
	// happens for conflicted Gateway listeners.
	type streamSocket struct {
		kongPort int
		udp      bool
	}
	var streamPorts []streamListenPort
	seenStreamSockets := map[streamSocket]struct{}{}
	for _, l := range listeners {
		if !l.rendersPorts() || !isStreamProtocol(l.Listener.Protocol) {
			continue
		}
		if listenerPortToKongListenPort[int(l.Listener.Port)] != l.kongPort() {
			continue
		}
		socket := streamSocket{kongPort: l.kongPort(), udp: l.Listener.Protocol == gatewayv1.UDPProtocolType}
		if _, ok := seenStreamSockets[socket]; ok {
			continue
		}
		seenStreamSockets[socket] = struct{}{}
		streamPorts = append(streamPorts, streamListenPort{kongPort: l.kongPort(), protocol: l.Listener.Protocol})
	}

	// Configure env `KONG_STREAM_LISTEN` if there are stream listeners.
	if len(streamPorts) > 0 {
		// The controller enforces only the Kong port (its remapping logic) and the
		// protocol token (e.g. `ssl` for TLS). The bind address and any other listen
		// options (`reuseport`, `backlog=...`, ...) are taken from the user-configured
		// KONG_STREAM_LISTEN when present, otherwise sensible defaults are used. This
		// lets users pick an IPv6 address (`[::]`) or drop `reuseport`, and matches how
		// KONG_PROXY_LISTEN/KONG_ADMIN_LISTEN are user-overridable.
		//
		// One template is derived per user-configured SSL endpoint, so a dual-stack
		// value like "0.0.0.0:X ssl reuseport, [::]:Y ssl reuseport" produces both
		// bind addresses (with their own options) for every generated Kong port.
		templates, err := wildcardStreamTemplates(dataPlaneIPFamily, []string{"reuseport"})
		if err != nil {
			return nil, fmt.Errorf("failed to build default stream listen templates: %w", err)
		}
		if streamListen := k8sutils.EnvValueByName(container.Env, "KONG_STREAM_LISTEN"); streamListen != "" {
			if cfg, err := parseKongListenEnv(streamListen); err == nil && len(cfg.SSLEndpoints) > 0 {
				templates = templates[:0]
				for _, ep := range cfg.SSLEndpoints {
					if ep.Address == "" {
						// An empty host in a user-configured listen value (e.g. ":8443 ssl")
						// is valid Kong syntax meaning "bind to the wildcard": resolve it
						// to the wildcard address(es) of the cluster's IP family.
						wildcards, err := wildcardStreamTemplates(dataPlaneIPFamily, ep.Options)
						if err != nil {
							return nil, fmt.Errorf("failed to resolve the wildcard address in KONG_STREAM_LISTEN endpoint %q: %w", ep.Address+":"+strconv.Itoa(ep.Port), err)
						}
						templates = append(templates, wildcards...)
						continue
					}
					templates = append(templates, streamListenTemplate{address: ep.Address, options: ep.Options})
				}
			}
		}
		// Sort by the Kong port, then by protocol, to keep the env value stable when
		// listeners do not change.
		sort.Slice(streamPorts, func(i, j int) bool {
			if streamPorts[i].kongPort != streamPorts[j].kongPort {
				return streamPorts[i].kongPort < streamPorts[j].kongPort
			}
			return streamPorts[i].protocol < streamPorts[j].protocol
		})
		streamListenEnvs := make([]string, 0, len(streamPorts)*len(templates))
		for _, sp := range streamPorts {
			tokens := streamListenProtocolTokens(sp.protocol)
			for _, tmpl := range templates {
				streamListenEnvs = append(streamListenEnvs,
					renderStreamListenEntry(tmpl, sp.kongPort, tokens))
			}
		}
		k8sutils.SetContainerEnv(container, corev1.EnvVar{
			Name:  "KONG_STREAM_LISTEN",
			Value: strings.Join(streamListenEnvs, ","),
		})
	}

	// Configure env KONG_PORT_MAPS.
	// The ports are sorted by Kong port, then by listener port, to make the env stable.
	listenerPorts := lo.Keys(listenerPortToKongListenPort)
	sort.Slice(listenerPorts, func(i, j int) bool {
		ki, kj := listenerPortToKongListenPort[listenerPorts[i]], listenerPortToKongListenPort[listenerPorts[j]]
		if ki != kj {
			return ki < kj
		}
		return listenerPorts[i] < listenerPorts[j]
	})
	portMapEnvs := make([]string, 0, len(listenerPorts))
	for _, portNumber := range listenerPorts {
		portMapEnvs = append(portMapEnvs, fmt.Sprintf("%d:%d", portNumber, listenerPortToKongListenPort[portNumber]))
	}
	k8sutils.SetContainerEnv(container, corev1.EnvVar{
		Name:  "KONG_PORT_MAPS",
		Value: strings.Join(portMapEnvs, ","),
	})

	return listenerPortToKongListenPort, nil
}

// setDataPlaneIngressServicePorts configures the ports of the ingress Service of the
// generated DataPlane. Only the entries that render ports are used, and only when their
// listener port maps to their own Kong port in servicePortMap. Each (port, protocol)
// gets one Service port, taken from the first such entry in list order and named by
// servicePortName. servicePortMap maps listener ports to Kong ports (see
// setDataPlaneDeploymentListenPorts) and gives the target port of stream listeners.
//
// The names in listenersOpts must match Gateway listeners. A NodePort from listenersOpts
// applies only to a Service port taken from a Gateway listener.
func setDataPlaneIngressServicePorts(
	opts *operatorv1beta1.DataPlaneOptions,
	listeners []effectiveListener,
	listenersOpts []operatorv2beta1.GatewayConfigurationListenerOptions,
	servicePortMap map[int]int,
) error {
	// Check if all the names in GatewayConfiguration's spec.listenersOptions matches a listener in Gateway.
	for i, listenerOpts := range listenersOpts {
		if !lo.ContainsBy(listeners, func(l effectiveListener) bool {
			return l.Origin.IsGateway() && l.Listener.Name == listenerOpts.Name
		}) {
			return fmt.Errorf("GatewayConfiguration.spec.listenersOptions[%d]: name '%s' not in gateway's listeners", i, listenerOpts.Name)
		}
	}

	if opts.Network.Services == nil {
		opts.Network.Services = &operatorv1beta1.DataPlaneServices{}
	}
	if opts.Network.Services.Ingress == nil {
		opts.Network.Services.Ingress = &operatorv1beta1.DataPlaneServiceOptions{
			Ports: []operatorv1beta1.DataPlaneServicePort{},
		}
	}

	if servicePortMap == nil {
		servicePortMap = map[int]int{}
	}

	type servicePortKey struct {
		port     int32
		protocol corev1.Protocol
	}
	seenPorts := map[servicePortKey]struct{}{}
	usedNames := map[string]struct{}{}

	var errs error
	for i, el := range listeners {
		if !el.rendersPorts() {
			continue
		}
		l := el.Listener
		port := operatorv1beta1.DataPlaneServicePort{
			Port:     l.Port,
			Protocol: corev1.ProtocolTCP,
		}
		switch l.Protocol {
		case gatewayv1.HTTPSProtocolType:
			port.TargetPort = intstr.FromInt(consts.DataPlaneProxySSLPort)
		case gatewayv1.HTTPProtocolType:
			port.TargetPort = intstr.FromInt(consts.DataPlaneProxyPort)
		case gatewayv1.TLSProtocolType, gatewayv1.TCPProtocolType:
			targetPort, ok := servicePortMap[int(l.Port)]
			if !ok {
				errs = errors.Join(errs, fmt.Errorf("no target port assigned listener %s on port %d", l.Name, l.Port))
				continue
			}
			port.TargetPort = intstr.FromInt(targetPort)
		case gatewayv1.UDPProtocolType:
			targetPort, ok := servicePortMap[int(l.Port)]
			if !ok {
				errs = errors.Join(errs, fmt.Errorf("no target port assigned listener %s on port %d", l.Name, l.Port))
				continue
			}
			port.TargetPort = intstr.FromInt(targetPort)
			port.Protocol = corev1.ProtocolUDP
		default:
			errs = errors.Join(errs, fmt.Errorf("listener %d uses unsupported protocol %s", i, l.Protocol))
			continue
		}

		// An entry whose listener port is held by an entry with another Kong port gets no
		// Service port: Kong does not serve it there (see setDataPlaneDeploymentListenPorts).
		if kongPort, ok := servicePortMap[int(l.Port)]; ok && kongPort != el.kongPort() {
			continue
		}

		// The first entry on a (port, protocol) wins it.
		key := servicePortKey{port: port.Port, protocol: port.Protocol}
		if _, ok := seenPorts[key]; ok {
			continue
		}
		seenPorts[key] = struct{}{}

		port.Name = servicePortName(el, usedNames)
		usedNames[port.Name] = struct{}{}

		// Update the service port by GatewayConfiguration's spec.listenersOptions if there is a matching item by listener name.
		if el.Origin.IsGateway() {
			if listenerOpt, found := lo.Find(listenersOpts, func(listenerOpts operatorv2beta1.GatewayConfigurationListenerOptions) bool {
				return listenerOpts.Name == l.Name
			}); found {
				port.NodePort = listenerOpt.NodePort
			}
		}

		opts.Network.Services.Ingress.Ports = append(opts.Network.Services.Ingress.Ports, port)
	}
	return errs
}

// servicePortName returns the name of the ingress Service port taken from the listener.
// used holds the names of the Service ports named so far; it is not modified.
//   - A Gateway listener gives its name. A Gateway listener without a name
//     gives its protocol followed by a random suffix.
//   - A ListenerSet listener gives "<listenerset>-<listener>", with "." replaced by "-",
//     truncated to a DNS label of at most 63 characters.
//
// If the name is used, append "-<port>" or fall back to "p-<port>-<protocol>".
// If the fallback is also used, append a numeric suffix starting at "-2".
func servicePortName(l effectiveListener, used map[string]struct{}) string {
	var name string
	if l.Origin.IsGateway() {
		name = string(l.Listener.Name)
		if name == "" {
			name = fmt.Sprintf("%s-%s", l.Listener.Protocol, uuid.NewString()[:6])
		}
	} else {
		name = truncateDNSLabel(
			strings.ReplaceAll(l.Origin.ListenerSet.Name+"-"+string(l.Listener.Name), ".", "-"),
			validation.DNS1123LabelMaxLength,
		)
	}
	if _, ok := used[name]; !ok {
		return name
	}
	suffix := fmt.Sprintf("-%d", l.Listener.Port)
	name = truncateDNSLabel(name, validation.DNS1123LabelMaxLength-len(suffix)) + suffix
	if _, ok := used[name]; !ok {
		return name
	}
	base := fmt.Sprintf("p-%d-%s", l.Listener.Port, strings.ToLower(string(l.Listener.Protocol)))
	name = base
	for i := 2; ; i++ {
		if _, ok := used[name]; !ok {
			return name
		}
		suffix := fmt.Sprintf("-%d", i)
		name = truncateDNSLabel(base, validation.DNS1123LabelMaxLength-len(suffix)) + suffix
	}
}

// truncateDNSLabel truncates s to at most maxLen characters and trims the trailing
// dashes, which a DNS label cannot end with.
func truncateDNSLabel(s string, maxLen int) string {
	if len(s) > maxLen {
		s = s[:maxLen]
	}
	return strings.TrimRight(s, "-")
}

// getSupportedKindsWithResolvedRefsCondition returns all the route kinds supported by the listener, along with the resolvedRefs
// condition, that is based on the presence of errors in such a field.
func getSupportedKindsWithResolvedRefsCondition(
	ctx context.Context,
	c client.Client,
	referenceGrantVersion schema.GroupVersion,
	fromObj client.Object,
	gateway *gwtypes.Gateway,
	generation int64,
	listener gatewayv1.Listener,
	installedRouteKinds routeKindSet,
	watchNamespaces []string,
) (supportedKinds []gatewayv1.RouteGroupKind, resolvedRefsCondition metav1.Condition, certificateRefsResolved bool, err error) {
	supportedKinds = make([]gatewayv1.RouteGroupKind, 0)
	certificateRefsResolved = true
	resolvedRefsCondition = metav1.Condition{
		Type:               string(gatewayv1.ListenerConditionResolvedRefs),
		Status:             metav1.ConditionTrue,
		Reason:             string(gatewayv1.ListenerReasonResolvedRefs),
		Message:            "Listeners' references are accepted.",
		ObservedGeneration: generation,
		LastTransitionTime: metav1.Now(),
	}

	message := ""
	if listener.TLS != nil && !hybridgatewayrefs.IsTLSPassthroughListener(listener) {
		// We only support Terminate for protocols other than TLS.
		tlsMode := gatewayv1.TLSModeTerminate
		if listener.TLS.Mode != nil {
			tlsMode = *listener.TLS.Mode
		}
		if tlsMode != gatewayv1.TLSModeTerminate && listener.Protocol != gatewayv1.TLSProtocolType {
			resolvedRefsCondition.Status = metav1.ConditionFalse
			resolvedRefsCondition.Reason = string(gatewayv1.ListenerReasonInvalidCertificateRef)
			message = conditionMessage(message, "Only Terminate mode is supported")
			certificateRefsResolved = false
		}
		// We currently do not support more that one listener certificates.
		// TODO: https://github.com/Kong/kong-operator/issues/3510
		if len(listener.TLS.CertificateRefs) > 1 {
			resolvedRefsCondition.Reason = string(kcfggateway.ListenerReasonTooManyTLSSecrets)
			message = conditionMessage(message, "Only one certificate per listener is supported")
			certificateRefsResolved = false
		} else if len(listener.TLS.CertificateRefs) == 1 {
			certificateRef := listener.TLS.CertificateRefs[0]
			certNamespace := fromObj.GetNamespace()
			if certificateRef.Namespace != nil && *certificateRef.Namespace != "" {
				certNamespace = string(*certificateRef.Namespace)
			}
			// The cache is scoped to watchNamespaces: reading a resource in another
			// namespace returns a generic error, which must not block the Gateway.
			switch {
			case len(watchNamespaces) > 0 && !slices.Contains(watchNamespaces, certNamespace):
				resolvedRefsCondition.Reason = string(gatewayv1.ListenerReasonRefNotPermitted)
				message = conditionMessage(message, fmt.Sprintf("CertificateRef namespace %s is outside the operator's watch namespaces", certNamespace))
				certificateRefsResolved = false
			case hybridgatewayrefs.IsKongCertificateRef(certificateRef):
				if _, err := hybridgatewayrefs.ResolveListenerKongCertificate(ctx, c, referenceGrantVersion, fromObj, gateway, certificateRef); err != nil {
					if invalid, ok := errors.AsType[*hybridgatewayrefs.ListenerCertificateRefError](err); ok {
						resolvedRefsCondition.Reason = string(invalid.Reason)
						message = conditionMessage(message, invalid.Message)
						certificateRefsResolved = false
					} else {
						return nil, metav1.Condition{}, false, err
					}
				}
			default:
				isValidGroupKind := true
				gatewayNamespace := gatewayv1.Namespace(fromObj.GetNamespace())
				ref.EnsureNamespaceInSecretRef(&certificateRef, gatewayNamespace)

				if err := ref.DoesFieldReferenceCoreV1Secret(certificateRef, "CertificateRef"); err != nil {
					resolvedRefsCondition.Reason = string(gatewayv1.ListenerReasonInvalidCertificateRef)
					message = conditionMessage(message, err.Error())
					isValidGroupKind = false
					certificateRefsResolved = false
				}

				msg, isReferenceGranted, err := ref.CheckReferenceGrantForSecret(ctx, c, referenceGrantVersion, fromObj, certificateRef)
				if err != nil {
					return nil, metav1.Condition{}, false, fmt.Errorf("failed to resolve reference: %w", err)
				}
				if !isReferenceGranted {
					resolvedRefsCondition.Reason = string(gatewayv1.ListenerReasonRefNotPermitted)
					message = conditionMessage(message, msg)
					certificateRefsResolved = false
				}

				var secretExists bool
				certificateSecret := &corev1.Secret{}
				if isValidGroupKind && isReferenceGranted {
					// Get the secret and check it exists.
					err = c.Get(ctx, types.NamespacedName{
						Namespace: string(*certificateRef.Namespace),
						Name:      string(certificateRef.Name),
					}, certificateSecret)
					if err != nil {
						if !apierrors.IsNotFound(err) {
							return nil, metav1.Condition{}, false, fmt.Errorf("failed to get Secret: %w", err)
						}
						resolvedRefsCondition.Reason = string(gatewayv1.ListenerReasonInvalidCertificateRef)
						message = conditionMessage(message, fmt.Sprintf("Referenced secret %s/%s does not exist", *certificateRef.Namespace, certificateRef.Name))
						certificateRefsResolved = false
					} else {
						secretExists = true
					}
				}

				if isReferenceGranted && secretExists {
					// Check if the secret is a valid TLS secret.
					if !secrets.IsTLSSecretValid(certificateSecret) {
						resolvedRefsCondition.Reason = string(gatewayv1.ListenerReasonInvalidCertificateRef)
						message = conditionMessage(message, "Referenced secret does not contain a valid TLS certificate")
						certificateRefsResolved = false
					}
				}
			}
		}
		// For the case of 0 certificate refs:
		// If the listener's TLSMode is Terminate, this cannot happen because it is rejected by gateway API's validation.
		// If the listener's TLSMode is not Terminate, this is valid and means that the listener will be used for passthrough TLS, so no certificate is needed.
	}

	if listener.AllowedRoutes == nil || len(listener.AllowedRoutes.Kinds) == 0 {
		supportedRoutes := supportedRoutesByProtocol()[listener.Protocol]
		var missingKinds []string
		for routeKind := range supportedRoutes {
			if !installedRouteKinds.has(routeKind) {
				missingKinds = append(missingKinds, string(routeKind))
				continue
			}
			supportedKinds = append(supportedKinds, gatewayv1.RouteGroupKind{
				Group: (*gatewayv1.Group)(&gatewayv1.GroupVersion.Group),
				Kind:  routeKind,
			})
		}
		// A listener that no installed route kind can attach to can never serve traffic.
		if len(supportedRoutes) > 0 && len(supportedKinds) == 0 {
			sort.Strings(missingKinds)
			resolvedRefsCondition.Reason = string(gatewayv1.ListenerReasonInvalidRouteKinds)
			message = conditionMessage(message, fmt.Sprintf(
				"No route kind for protocol %s is installed in the cluster (missing CRDs: %s)",
				listener.Protocol, strings.Join(missingKinds, ", "),
			))
		}
	} else {
		for _, routeGK := range listener.AllowedRoutes.Kinds {
			validRoutes := supportedRoutesByProtocol()[listener.Protocol]
			if _, ok := validRoutes[routeGK.Kind]; !ok || routeGK.Group == nil || *routeGK.Group != gatewayv1.Group(gatewayv1.GroupVersion.Group) {
				resolvedRefsCondition.Reason = string(gatewayv1.ListenerReasonInvalidRouteKinds)
				message = conditionMessage(message, fmt.Sprintf("Route %s not supported", string(routeGK.Kind)))
				continue
			}
			if !installedRouteKinds.has(routeGK.Kind) {
				resolvedRefsCondition.Reason = string(gatewayv1.ListenerReasonInvalidRouteKinds)
				message = conditionMessage(message, fmt.Sprintf("Route %s CRD is not installed in the cluster", string(routeGK.Kind)))
				continue
			}

			supportedKinds = append(supportedKinds, gatewayv1.RouteGroupKind{
				Group: routeGK.Group,
				Kind:  routeGK.Kind,
			})
		}
	}

	if resolvedRefsCondition.Reason != string(gatewayv1.ListenerReasonResolvedRefs) {
		resolvedRefsCondition.Status = metav1.ConditionFalse
		resolvedRefsCondition.Message = message
	}

	// sort supportedKinds to avoid unnecessary updates, since it'll be written into status.
	sort.Slice(supportedKinds, func(i, j int) bool {
		return supportedKinds[i].Kind < supportedKinds[j].Kind
	})
	return supportedKinds, resolvedRefsCondition, certificateRefsResolved, nil
}

// conditionMessage updates a condition message string with an additional message, for use when a problem
// condition has multiple concurrent causes. It ensures all messages end with a period. New messages are
// appended to the end of the current message with a leading space separating them.
func conditionMessage(oldStr, newStr string) string {
	if len(newStr) > 0 && !strings.HasSuffix(newStr, ".") {
		newStr += "."
	}
	if oldStr == "" {
		return newStr
	}
	return fmt.Sprintf("%s %s", oldStr, newStr)
}

type proxyListenEndpoint struct {
	Address string
	Port    int
	// Options holds the listen flags following the address (e.g. "reuseport",
	// "backlog=16384"), in their original order, excluding the "ssl"/"udp" tokens
	// which are represented by the endpoint landing in SSLEndpoints/UDPEndpoints.
	Options []string
}

type kongListenConfig struct {
	Endpoints    []*proxyListenEndpoint
	SSLEndpoints []*proxyListenEndpoint
	UDPEndpoints []*proxyListenEndpoint
}

// streamListenPort is a stream (TLS/TCP/UDP) listener's resolved Kong port together
// with the Gateway protocol it serves, used to render KONG_STREAM_LISTEN.
type streamListenPort struct {
	kongPort int
	protocol gatewayv1.ProtocolType
}

// streamListenTemplate holds the user-controlled parts of a KONG_STREAM_LISTEN entry:
// the bind address and the listen options. The controller supplies the port and the
// protocol token itself.
type streamListenTemplate struct {
	address string
	options []string
}

// wildcardStreamTemplates returns one stream listen template per wildcard
// address of the given IP family (one for single-stack families, two for
// ipfamily.Dual), all bound with the given listen options. It returns an
// error for ipfamily.Auto and any unrecognized family: the IP family must be
// resolved to a concrete value (see ipfamily.Resolve) before listen values
// are rendered, because silently assuming a concrete family (e.g. IPv4)
// would render DataPlanes' Kong listens unreachable on clusters of a
// different family.
func wildcardStreamTemplates(family ipfamily.IPFamily, options []string) ([]streamListenTemplate, error) {
	switch family {
	case ipfamily.IPv4:
		return []streamListenTemplate{
			{address: consts.ListenAddressIPv4, options: options},
		}, nil
	case ipfamily.IPv6:
		return []streamListenTemplate{
			{address: consts.ListenAddressIPv6, options: options},
		}, nil
	case ipfamily.Dual:
		return []streamListenTemplate{
			{address: consts.ListenAddressIPv4, options: options},
			{address: consts.ListenAddressIPv6, options: options},
		}, nil
	default:
		return nil, fmt.Errorf("unknown IP family %q: the IP family must be resolved before rendering stream listen values", family)
	}
}

// streamListenProtocolTokens returns the KONG_STREAM_LISTEN tokens the controller
// enforces for a stream listener of the given protocol: TLS -> "ssl"; UDP -> "udp";
// TCP -> none. Rendering is otherwise identical across protocols, so future TCPRoute
// and UDPRoute support only needs to collect their ports (see streamListenPort) —
// no separate render path is required.
func streamListenProtocolTokens(p gatewayv1.ProtocolType) []string {
	switch p {
	case gatewayv1.TLSProtocolType:
		return []string{"ssl"}
	case gatewayv1.UDPProtocolType:
		return []string{"udp"}
	default: // TCP and anything else: no extra token.
		return nil
	}
}

// renderStreamListenEntry builds a single KONG_STREAM_LISTEN entry from the
// controller-owned port and protocol tokens followed by the user-preserved options.
func renderStreamListenEntry(tmpl streamListenTemplate, port int, tokens []string) string {
	parts := make([]string, 0, 1+len(tokens)+len(tmpl.options))
	parts = append(parts, net.JoinHostPort(tmpl.address, strconv.Itoa(port)))
	parts = append(parts, tokens...)
	parts = append(parts, tmpl.options...)
	return strings.Join(parts, " ")
}

// parseKongListenEnv parses the provided kong listen string and returns
// a KongProxyListen which can have the endpoint data filled in, if parsing is
// successful.
//
// One can find more information about the kong listen format at:
// - https://docs.konghq.com/gateway/3.0.x/reference/configuration/#admin_listen
// - https://docs.konghq.com/gateway/3.0.x/reference/configuration/#proxy_listen
func parseKongListenEnv(str string) (kongListenConfig, error) {
	kongListenConfig := kongListenConfig{}

	for s := range strings.SplitSeq(str, ",") {
		s = strings.TrimPrefix(s, " ")
		i := strings.IndexRune(s, ' ')
		var hostPort string
		if i >= 0 {
			hostPort = s[:i]
		} else {
			hostPort = s
		}

		host, port, err := net.SplitHostPort(hostPort)
		if err != nil {
			return kongListenConfig, fmt.Errorf("failed parsing host %s: %w", hostPort, err)
		}
		p, err := strconv.Atoi(port)
		if err != nil {
			return kongListenConfig, fmt.Errorf("failed parsing port %s: %w", port, err)
		}
		// Split the trailing flags: "ssl"/"udp" select the SSL/UDP endpoint bucket,
		// everything else is preserved as options in original order.
		var (
			ssl     bool
			udp     bool
			options []string
		)
		if i >= 0 {
			for f := range strings.FieldsSeq(s[i+1:]) {
				switch f {
				case "ssl":
					ssl = true
				case "udp":
					udp = true
				default:
					options = append(options, f)
				}
			}
		}
		endpoint := &proxyListenEndpoint{
			Address: host,
			Port:    p,
			Options: options,
		}
		switch {
		case ssl:
			kongListenConfig.SSLEndpoints = append(kongListenConfig.SSLEndpoints, endpoint)
		case udp:
			kongListenConfig.UDPEndpoints = append(kongListenConfig.UDPEndpoints, endpoint)
		default:
			kongListenConfig.Endpoints = append(kongListenConfig.Endpoints, endpoint)
		}
	}

	return kongListenConfig, nil
}

func gatewayStatusNeedsUpdate(oldGateway, newGateway gatewayConditionsAndListenersAwareT) bool {
	oldCondAccepted, okOld := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.GatewayConditionAccepted), oldGateway)
	newCondAccepted, _ := k8sutils.GetCondition(kcfgconsts.ConditionType(gatewayv1.GatewayConditionAccepted), newGateway)

	if !okOld || !areConditionsEqual(oldCondAccepted, newCondAccepted) {
		return true
	}

	if len(newGateway.Status.Listeners) != len(oldGateway.Status.Listeners) {
		return true
	}

	if !cmp.Equal(oldGateway.Status.AttachedListenerSets, newGateway.Status.AttachedListenerSets) {
		return true
	}

	for i, newListener := range newGateway.GetListenersConditions() {
		oldListener := oldGateway.Status.Listeners[i]
		if newListener.AttachedRoutes != oldListener.AttachedRoutes {
			return true
		}
		if len(newListener.Conditions) != len(oldListener.Conditions) {
			return true
		}
		if !cmp.Equal(newListener.SupportedKinds, oldListener.SupportedKinds) {
			return true
		}

		for j, newListenerCond := range newListener.Conditions {
			switch newListenerCond.Type {
			case string(gatewayv1.ListenerConditionProgrammed):
				// Do not consider the programmed condition, as it depends on the DataPlane and ControlPlane status.
				if oldListener.Conditions[j].Type != string(gatewayv1.ListenerConditionProgrammed) {
					return true
				}
			default:
				if !areConditionsEqual(oldListener.Conditions[j], newListenerCond) {
					return true
				}
			}
		}
	}
	return false
}

func areConditionsEqual(cond1, cond2 metav1.Condition) bool {
	return cond1.Type == cond2.Type &&
		cond1.Status == cond2.Status &&
		cond1.Reason == cond2.Reason &&
		cond1.Message == cond2.Message &&
		cond1.ObservedGeneration == cond2.ObservedGeneration
}

// setObjectNamespaceName sets the namespace and name/generateName for a Kubernetes object
// based on the Gateway configuration.
//
// The namespace is always set to match the Gateway's namespace.
//
// For the name, there are two behaviors:
//   - If the Gateway has the GatewayStaticNamingAnnotation set to "true", the object's
//     name is set to exactly match the Gateway's name (static naming).
//   - Otherwise, the object's name is set to "<gateway-name>-<suffix>", where the
//     random suffix is generated client side in the same manner as by Kubernetes
//     for the GenerateName field (dynamic naming).
//
// This function is typically used to ensure that objects created for a Gateway follow
// the appropriate naming convention based on the Gateway's annotations.
func setObjectNamespaceName(gateway *gwtypes.Gateway, obj client.Object) (generatedName string) {
	obj.SetNamespace(gateway.Namespace)
	if hasStaticNaming(gateway) {
		obj.SetName(gateway.Name)
	} else {
		obj.SetName(k8sutils.GenerateName(fmt.Sprintf("%s-", gateway.Name)))
	}
	return obj.GetName()
}

// hasStaticNaming reports whether the Gateway opts into static naming of its owned resources.
func hasStaticNaming(gateway *gwtypes.Gateway) bool {
	return gateway.Annotations != nil &&
		gateway.Annotations[consts.GatewayStaticNamingAnnotation] == "true"
}

// konnectControlPlaneName returns the name to use for the Control Plane created in Konnect.
// Konnect names are unique per (org_id, name), so under static naming -- where the Kubernetes
// name is the bare Gateway name -- the namespace is prepended, joined with "_". An underscore
// is valid in neither a namespace nor a Gateway name, so the encoding stays unambiguous,
// unlike "<namespace>-<name>" where both sides may contain "-". The dynamic name already
// carries a random suffix and is used as is
// (https://github.com/Kong/kong-operator/issues/3357).
func konnectControlPlaneName(gateway *gwtypes.Gateway, kgcpName string) string {
	if hasStaticNaming(gateway) {
		return fmt.Sprintf("%s_%s", gateway.Namespace, gateway.Name)
	}
	return kgcpName
}
