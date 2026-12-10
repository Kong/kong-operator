package reduce

import (
	"context"
	"fmt"

	"github.com/samber/lo"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	operatorv2beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v2beta1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/controller/konnect/constraints"
	"github.com/kong/kong-operator/v2/pkg/clientops"
)

// PreDeleteHook is a function that can be executed before deleting an object.
type PreDeleteHook func(ctx context.Context, cl client.Client, obj client.Object) error

func deleteObjectWithPreDeleteHooks(ctx context.Context, k8sClient client.Client, obj client.Object, preDeleteHooks ...PreDeleteHook) error {
	for _, hook := range preDeleteHooks {
		if err := hook(ctx, k8sClient, obj); err != nil {
			return fmt.Errorf("failed to execute pre delete hook: %w", err)
		}
	}
	// Delete with a UID precondition so that a stale cache entry cannot delete an object
	// that was deleted and re-created with the same name.
	var opts []client.DeleteOption
	if uid := obj.GetUID(); uid != "" {
		opts = append(opts, client.Preconditions{UID: &uid})
	}
	if err := k8sClient.Delete(ctx, obj, opts...); client.IgnoreNotFound(err) != nil {
		return err
	}
	return nil
}

// +kubebuilder:rbac:groups=core,resources=secrets,verbs=delete

// ReduceSecrets detects the best secret in the set and deletes all the others.
// It accepts optional preDeleteHooks which are executed before every Secret delete operation.
func ReduceSecrets(ctx context.Context, k8sClient client.Client, secrets []corev1.Secret, preDeleteHooks ...PreDeleteHook) error {
	filteredSecrets := filterSecrets(secrets)
	for _, secret := range filteredSecrets {
		if err := deleteObjectWithPreDeleteHooks(ctx, k8sClient, &secret, preDeleteHooks...); err != nil {
			return err
		}
	}
	return nil
}

// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=delete

// ReduceDeployments detects the best Deployment in the set and deletes all the others.
// It accepts optional preDeleteHooks which are executed before every Deployment delete operation.
func ReduceDeployments(ctx context.Context, k8sClient client.Client, deployments []appsv1.Deployment, preDeleteHooks ...PreDeleteHook) error {
	filteredDeployments := filterDeployments(deployments)
	for _, deployment := range filteredDeployments {
		if err := deleteObjectWithPreDeleteHooks(ctx, k8sClient, &deployment, preDeleteHooks...); err != nil {
			return err
		}
	}
	return nil
}

// +kubebuilder:rbac:groups="discovery.k8s.io",resources=endpointslices,verbs=list;watch
// +kubebuilder:rbac:groups=core,resources=services,verbs=delete

// ReduceServices detects the best Service in the set and deletes all the others.
// It accepts optional preDeleteHooks which are executed before every Service delete operation.
func ReduceServices(ctx context.Context, k8sClient client.Client, services []corev1.Service, preDeleteHooks ...PreDeleteHook) error {
	mappedEndpointSlices := make(map[string][]discoveryv1.EndpointSlice)
	for _, service := range services {
		endpointSliceList := &discoveryv1.EndpointSliceList{}
		err := k8sClient.List(ctx, endpointSliceList,
			client.InNamespace(service.Namespace),
			client.MatchingLabels{
				discoveryv1.LabelServiceName: service.Name,
			})
		if err != nil {
			return err
		}
		mappedEndpointSlices[service.Name] = endpointSliceList.Items
	}
	filteredServices := filterServices(services, mappedEndpointSlices)
	for _, service := range filteredServices {
		if err := deleteObjectWithPreDeleteHooks(ctx, k8sClient, &service, preDeleteHooks...); err != nil {
			return err
		}
	}
	return nil
}

// ReduceServicesByName deletes all service in the list except the one with specified name (if exists).
// It accepts optional preDeleteHooks which are executed before every Service delete operation.
func ReduceServicesByName(ctx context.Context, k8sClient client.Client, services []corev1.Service, name string, preDeleteHooks ...PreDeleteHook) error {
	filteredServices := lo.Filter(services, func(svc corev1.Service, _ int) bool {
		return svc.Name != name
	})
	for _, service := range filteredServices {
		if err := deleteObjectWithPreDeleteHooks(ctx, k8sClient, &service, preDeleteHooks...); err != nil {
			return err
		}
	}
	return nil
}

// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=delete

// ReduceNetworkPolicies detects the best NetworkPolicy in the set and deletes all the others.
func ReduceNetworkPolicies(ctx context.Context, k8sClient client.Client, networkPolicies []networkingv1.NetworkPolicy) error {
	filteredNetworkPolicies := filterNetworkPolicies(networkPolicies)
	return clientops.DeleteAll(ctx, k8sClient, filteredNetworkPolicies)
}

// +kubebuilder:rbac:groups=autoscaling,resources=horizontalpodautoscalers,verbs=delete

// HPAFilterFunc filters a list of HorizontalPodAutoscalers and returns the ones that should be deleted.
type HPAFilterFunc func([]autoscalingv2.HorizontalPodAutoscaler) []autoscalingv2.HorizontalPodAutoscaler

// ReduceHPAs detects the best HorizontalPodAutoscaler in the set and deletes all the others.
func ReduceHPAs(ctx context.Context, k8sClient client.Client, hpas []autoscalingv2.HorizontalPodAutoscaler, filter HPAFilterFunc) error {
	filtered := filter(hpas)
	return clientops.DeleteAll(ctx, k8sClient, filtered)
}

// +kubebuilder:rbac:groups=policy,resources=poddisruptionbudgets,verbs=delete

// PDBFilterFunc filters a list of PodDisruptionBudgets and returns the ones that should be deleted.
type PDBFilterFunc func([]policyv1.PodDisruptionBudget) []policyv1.PodDisruptionBudget

// ReducePodDisruptionBudgets detects the best PodDisruptionBudget in the set and deletes all the others.
func ReducePodDisruptionBudgets(ctx context.Context, k8sClient client.Client, pdbs []policyv1.PodDisruptionBudget, filter PDBFilterFunc) error {
	return clientops.DeleteAll(ctx, k8sClient, pdbs)
}

// +kubebuilder:rbac:groups=gateway-operator.konghq.com,resources=dataplanes,verbs=delete

// ReduceDataPlanes detects the best DataPlane in the set and deletes all the others.
func ReduceDataPlanes(ctx context.Context, k8sClient client.Client, dataplanes []operatorv1beta1.DataPlane) error {
	filteredDataPlanes := filterDataPlanes(dataplanes)
	return clientops.DeleteAll(ctx, k8sClient, filteredDataPlanes)
}

// +kubebuilder:rbac:groups=gateway-operator.konghq.com,resources=controlplanes,verbs=delete

// ReduceControlPlanes detects the best ControlPlane in the set and deletes all the others.
func ReduceControlPlanes(ctx context.Context, k8sClient client.Client, controlplanes []operatorv2beta1.ControlPlane) error {
	filteredControlPlanes := filterControlPlanes(controlplanes)
	return clientops.DeleteAll(ctx, k8sClient, filteredControlPlanes)
}

// +kubebuilder:rbac:groups=configuration.konghq.com,resources=kongpluginbindings,verbs=delete

// ReduceKongPluginBindings detects the best KongPluginBinding in the set and deletes all the others.
func ReduceKongPluginBindings(ctx context.Context, k8sClient client.Client, kpbs []configurationv1alpha1.KongPluginBinding) error {
	filteredKongPluginBindings := filterKongPluginBindings(kpbs)
	return clientops.DeleteAll(ctx, k8sClient, filteredKongPluginBindings)
}

// ReduceKongCredentials detects the best KongCredential in the set and deletes all the others.
func ReduceKongCredentials[
	T constraints.SupportedCredentialType,
	TPtr constraints.KongCredential[T],
](ctx context.Context, k8sClient client.Client, kongCredentials []T) error {
	filtered := filterKongCredentials[T, TPtr](kongCredentials)
	return clientops.DeleteAll[T, TPtr](ctx, k8sClient, filtered)
}

// +kubebuilder:rbac:groups=konnect.konghq.com,resources=konnectgatewaycontrolplanes,verbs=delete

// ReduceKonnectGatewayControlPlane detects the best KonnectGatewayControlPlane in the set and deletes all the others.
func ReduceKonnectGatewayControlPlane(ctx context.Context, k8sClient client.Client, cps []konnectv1alpha2.KonnectGatewayControlPlane) error {
	filteredCPs := filterKonnectGatewayControlPlanes(cps)
	return clientops.DeleteAll(ctx, k8sClient, filteredCPs)
}

// +kubebuilder:rbac:groups=konnect.konghq.com,resources=konnectextensions,verbs=delete

// ReduceKonnectExtension detects the best KonnectExtension in the set and deletes all the others.
func ReduceKonnectExtension(ctx context.Context, k8sClient client.Client, exts []konnectv1alpha2.KonnectExtension) error {
	filteredExts := filterKonnectExtensions(exts)
	return clientops.DeleteAll(ctx, k8sClient, filteredExts)
}
