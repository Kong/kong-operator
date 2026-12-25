package dataplane

import (
	"context"

	"github.com/samber/lo"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/pkg/consts"
)

// DataPlaneWatchBuilder creates a controller builder pre-configured with
// the necessary watches for DataPlane resources that are managed by
// the operator.
func DataPlaneWatchBuilder(mgr ctrl.Manager, konnectEnabled, kongPluginInstallationEnabled bool) *builder.Builder {
	controller := ctrl.NewControllerManagedBy(mgr).
		// Watch DataPlane objects.
		For(&operatorv1beta1.DataPlane{}).
		// Watch for changes in Secrets created by the dataplane controller.
		Owns(&corev1.Secret{}).
		// Watch for changes in Services created by the dataplane controller.
		Owns(&corev1.Service{}).
		// Watch for changes in Deployments created by the dataplane controller.
		Owns(&appsv1.Deployment{}).
		// Watch for changes in HPA created by the dataplane controller.
		Owns(&autoscalingv2.HorizontalPodAutoscaler{}).
		// Watch for changes in PodDisruptionBudgets created by the dataplane controller.
		Owns(&policyv1.PodDisruptionBudget{}).
		// Watch for changes in ConfigMaps created by the dataplane controller.
		Owns(&corev1.ConfigMap{}).
		// Watch for changes in ConfigMaps that are mapped to KongPluginInstallation objects.
		// They may trigger reconciliation of DataPlane resources.
		WatchesRawSource(
			source.Kind(
				mgr.GetCache(),
				&corev1.ConfigMap{},
				handler.TypedEnqueueRequestsFromMapFunc(listDataPlanesReferencingKongPluginInstallation(mgr.GetClient())),
			),
		)

	if kongPluginInstallationEnabled {
		// ImageVolume plugins have no ConfigMap, so the DataPlane has to learn about them from the
		// KongPluginInstallation object itself.
		controller.WatchesRawSource(
			source.Kind(
				mgr.GetCache(),
				&operatorv1alpha1.KongPluginInstallation{},
				handler.TypedEnqueueRequestsFromMapFunc(listDataPlanesReferencingImageVolumePlugin(mgr.GetClient())),
				imageVolumePluginPredicate(),
			),
		)
	}

	if konnectEnabled {
		// Watch for changes in KonnectExtension objects that are referenced by DataPlane objects.
		// They may trigger reconciliation of DataPlane resources.
		controller.WatchesRawSource(
			source.Kind(
				mgr.GetCache(),
				&konnectv1alpha2.KonnectExtension{},
				handler.TypedEnqueueRequestsFromMapFunc(index.ListObjectsReferencingKonnectExtension(mgr.GetClient(), &operatorv1beta1.DataPlaneList{})),
			),
		)
	}
	return controller
}

// imageVolumePluginPredicate keeps the KongPluginInstallation events that a DataPlane can't learn
// about from a ConfigMap: ImageVolume installations, and installations switching to or from that
// delivery. ConfigMap installations reach DataPlanes through their ConfigMaps, which a failed fetch
// leaves untouched, so DataPlanes only see that failure when something else reconciles them.
func imageVolumePluginPredicate() predicate.TypedPredicate[*operatorv1alpha1.KongPluginInstallation] {
	isImageVolume := func(kpi *operatorv1alpha1.KongPluginInstallation) bool {
		return kpi.Spec.Delivery == operatorv1alpha1.KongPluginInstallationDeliveryImageVolume
	}
	return predicate.TypedFuncs[*operatorv1alpha1.KongPluginInstallation]{
		CreateFunc: func(e event.TypedCreateEvent[*operatorv1alpha1.KongPluginInstallation]) bool {
			return isImageVolume(e.Object)
		},
		DeleteFunc: func(e event.TypedDeleteEvent[*operatorv1alpha1.KongPluginInstallation]) bool {
			return isImageVolume(e.Object)
		},
		UpdateFunc: func(e event.TypedUpdateEvent[*operatorv1alpha1.KongPluginInstallation]) bool {
			if !isImageVolume(e.ObjectOld) && !isImageVolume(e.ObjectNew) {
				return false
			}
			return e.ObjectOld.Generation != e.ObjectNew.Generation ||
				!acceptedConditionEqual(e.ObjectOld, e.ObjectNew)
		},
		GenericFunc: func(event.TypedGenericEvent[*operatorv1alpha1.KongPluginInstallation]) bool {
			return false
		},
	}
}

func listDataPlanesReferencingKongPluginInstallation(
	c client.Client,
) handler.TypedMapFunc[*corev1.ConfigMap, reconcile.Request] {
	return func(ctx context.Context, kpiCM *corev1.ConfigMap) []reconcile.Request {
		// Find the DataPlanes referencing the KongPluginInstallation that maps to this ConfigMap.
		kpiToFind := kpiCM.Annotations[consts.AnnotationMappedToKongPluginInstallation]
		if kpiToFind == "" {
			return nil
		}
		return dataPlanesReferencingKongPluginInstallation(ctx, c, kpiToFind)
	}
}

func listDataPlanesReferencingImageVolumePlugin(
	c client.Client,
) handler.TypedMapFunc[*operatorv1alpha1.KongPluginInstallation, reconcile.Request] {
	return func(ctx context.Context, kpi *operatorv1alpha1.KongPluginInstallation) []reconcile.Request {
		return dataPlanesReferencingKongPluginInstallation(ctx, c, client.ObjectKeyFromObject(kpi).String())
	}
}

// dataPlanesReferencingKongPluginInstallation returns the DataPlanes that list the given
// KongPluginInstallation, in "namespace/name" form, in spec.pluginsToInstall.
func dataPlanesReferencingKongPluginInstallation(ctx context.Context, c client.Client, kpiKey string) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	var dataPlaneList operatorv1beta1.DataPlaneList
	if err := c.List(ctx, &dataPlaneList, client.MatchingFields{
		index.KongPluginInstallationsIndex: kpiKey,
	}); err != nil {
		logger.Error(err, "Failed to list DataPlanes in watch", "KongPluginInstallation", kpiKey)
		return nil
	}
	return lo.Map(dataPlaneList.Items, func(dp operatorv1beta1.DataPlane, _ int) reconcile.Request {
		return reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(&dp),
		}
	})
}

// acceptedConditionEqual reports whether both installations have the same Accepted condition,
// including the generation it was observed at.
func acceptedConditionEqual(a, b *operatorv1alpha1.KongPluginInstallation) bool {
	acceptedA, foundA := acceptedCondition(a)
	acceptedB, foundB := acceptedCondition(b)
	if !foundA || !foundB {
		return foundA == foundB
	}
	return acceptedA.Status == acceptedB.Status &&
		acceptedA.Reason == acceptedB.Reason &&
		acceptedA.Message == acceptedB.Message &&
		acceptedA.ObservedGeneration == acceptedB.ObservedGeneration
}

func acceptedCondition(kpi *operatorv1alpha1.KongPluginInstallation) (metav1.Condition, bool) {
	return lo.Find(kpi.Status.Conditions, func(c metav1.Condition) bool {
		return c.Type == string(operatorv1alpha1.KongPluginInstallationConditionStatusAccepted)
	})
}
