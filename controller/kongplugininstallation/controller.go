package kongplugininstallation

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	orascreds "oras.land/oras-go/v2/registry/remote/credentials"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/kongplugininstallation/image"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/controller/pkg/secrets/ref"
	mgrconfig "github.com/kong/kong-operator/v2/modules/manager/config"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/pkg/consts"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
)

const (
	kindKongPluginInstallation = gatewayv1.Kind("KongPluginInstallation")
	controllerName             = "kongplugininstallation"

	// imageVolumesUnsupportedMessage is the message of the Accepted condition of an ImageVolume
	// installation, when the API server drops image volumes.
	imageVolumesUnsupportedMessage = "the API server drops image volumes from Deployments: " +
		"they need Kubernetes 1.35 or later, or the ImageVolume feature gate"

	// imageVolumesCheckFailedMessage is the message of the Accepted condition of an ImageVolume
	// installation, when checking whether the API server keeps image volumes fails.
	imageVolumesCheckFailedMessage = "could not check whether the API server keeps image volumes"

	// imageVolumesRecheckInterval is how often an ImageVolume installation checks again whether the
	// API server keeps image volumes, after it found that it drops them.
	imageVolumesRecheckInterval = time.Minute
)

// Reconciler reconciles a KongPluginInstallation object.
type Reconciler struct {
	client.Client

	ControllerOptions controller.Options
	Scheme            *runtime.Scheme
	LoggingMode       logging.Mode
	// ConfigMapLabelSelector is the label selector configured at the oprator level.
	// When not empty, it is used as the config map label selector of all reconcilers.
	ConfigMapLabelSelector string

	// ReferenceGrantVersion is the ReferenceGrant API GroupVersion (v1 or v1beta1)
	// served by the cluster. It's done this way to be able to support GWAPI < v1.5.
	ReferenceGrantVersion schema.GroupVersion

	// eventRecorder records Kubernetes events on KongPluginInstallation objects.
	eventRecorder events.EventRecorder
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	r.eventRecorder = mgr.GetEventRecorder(controllerName)
	// Each reconcile pulls the plugin image again, so the predicates below drop
	// informer resyncs: they replay unchanged objects as updates.
	return ctrl.NewControllerManagedBy(mgr).
		WithOptions(r.ControllerOptions).
		For(&operatorv1alpha1.KongPluginInstallation{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&corev1.ConfigMap{}, builder.WithPredicates(
			predicate.Funcs{
				DeleteFunc: func(e event.DeleteEvent) bool {
					return true
				},
				CreateFunc: func(e event.CreateEvent) bool {
					return false
				},
				// Only an edit to the plugin files needs a reconcile, which pulls the
				// image again and overwrites them. Resyncs and label or annotation
				// changes leave Data alone and are dropped.
				UpdateFunc: func(e event.UpdateEvent) bool {
					oldCM, okOld := e.ObjectOld.(*corev1.ConfigMap)
					newCM, okNew := e.ObjectNew.(*corev1.ConfigMap)
					return okOld && okNew && !maps.Equal(oldCM.Data, newCM.Data)
				},
			},
		)).
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.listKongPluginInstallationsForSecret),
			builder.WithPredicates(
				predicate.ResourceVersionChangedPredicate{},
				predicate.NewPredicateFuncs(func(obj client.Object) bool {
					secret, ok := obj.(*corev1.Secret)
					if !ok {
						return false
					}
					return secret.Type == corev1.SecretTypeDockerConfigJson
				}),
			),
		).
		Watches(
			k8sutils.NewReferenceGrant(r.ReferenceGrantVersion),
			handler.EnqueueRequestsFromMapFunc(r.listReferenceGrantsForKongPluginInstallation),
			builder.WithPredicates(
				predicate.GenerationChangedPredicate{},
				ref.ReferenceGrantForSecretFrom(
					gatewayv1.Group(operatorv1alpha1.SchemeGroupVersion.Group), kindKongPluginInstallation,
				),
			),
		).
		Complete(reconcile.AsReconciler(r.Client, r))
}

// Reconcile moves the current state of an object to the intended state.
func (r *Reconciler) Reconcile(ctx context.Context, kpi *operatorv1alpha1.KongPluginInstallation) (ctrl.Result, error) {
	logger := log.GetLogger(ctx, controllerName, r.LoggingMode)

	// ImageVolume delivery doesn't fetch the plugin. The kubelet pulls the image when the
	// DataPlane's pods start.
	if kpi.Spec.Delivery == operatorv1alpha1.KongPluginInstallationDeliveryImageVolume {
		if err := r.deletePluginConfigMaps(ctx, kpi); err != nil {
			return ctrl.Result{}, err
		}
		if kpi.Status.UnderlyingConfigMapName != "" {
			kpi.Status.UnderlyingConfigMapName = ""
			if err := r.Status().Update(ctx, kpi); err != nil {
				return ctrl.Result{}, err
			}
		}
		supported, checkErr := r.imageVolumesSupported(ctx, logger, kpi)
		if !supported {
			msg := imageVolumesUnsupportedMessage
			if checkErr != nil {
				msg = fmt.Sprintf("%s: %s", imageVolumesCheckFailedMessage, checkErr)
			}
			// DataPlanes leave their Deployments alone while the installation isn't accepted. Check again
			// later: the cluster may get image volumes, or the check may succeed.
			if err := setStatusConditionFailedForKongPluginInstallation(ctx, r.Client, kpi, msg); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: imageVolumesRecheckInterval}, nil
		}
		return ctrl.Result{}, setStatusConditionForKongPluginInstallation(
			ctx, r.Client, kpi, metav1.ConditionTrue, operatorv1alpha1.KongPluginInstallationReasonReady,
			"plugin image will be pulled by the kubelet when the DataPlane's pods start",
		)
	}

	log.Trace(logger, "reconciling KongPluginInstallation resource")
	if err := setStatusConditionForKongPluginInstallation(
		ctx, r.Client, kpi, metav1.ConditionFalse, operatorv1alpha1.KongPluginInstallationReasonPending, "fetching plugin is in progress",
	); err != nil {
		return ctrl.Result{}, err
	}

	log.Trace(logger, "managing KongPluginInstallation resource, with delivery ConfigMap")
	var credentialsStore orascreds.Store
	if kpi.Spec.ImagePullSecretRef != nil {
		log.Trace(logger, "getting secret for KongPluginInstallation resource")
		kpiNamespace := gatewayv1.Namespace(kpi.Namespace)
		imagePullSecretRef := kpi.Spec.ImagePullSecretRef
		ref.EnsureNamespaceInSecretRef(imagePullSecretRef, kpiNamespace)
		if err := ref.DoesFieldReferenceCoreV1Secret(*imagePullSecretRef, "imagePullSecretRef"); err != nil {
			return ctrl.Result{}, setStatusConditionFailedForKongPluginInstallation(ctx, r.Client, kpi, err.Error())
		}
		whyNotGrantedMsg, isReferenceGranted, refErr := ref.CheckReferenceGrantForSecret(
			ctx, r.Client, r.ReferenceGrantVersion, kpi, *imagePullSecretRef,
		)
		if refErr != nil {
			return ctrl.Result{}, fmt.Errorf("failed to resolve reference: %w", refErr)
		}
		if !isReferenceGranted {
			return ctrl.Result{}, setStatusConditionFailedForKongPluginInstallation(ctx, r.Client, kpi, whyNotGrantedMsg)
		}

		secretNN := client.ObjectKey{
			Namespace: string(*imagePullSecretRef.Namespace),
			Name:      string(imagePullSecretRef.Name),
		}
		var secret corev1.Secret
		if err := r.Get(
			ctx,
			secretNN,
			&secret,
		); err != nil {
			if apierrors.IsNotFound(err) {
				return ctrl.Result{}, setStatusConditionFailedForKongPluginInstallation(ctx, r.Client, kpi, fmt.Sprintf("referenced Secret %q not found", secretNN))
			}
			return ctrl.Result{}, fmt.Errorf("something unexpected during fetching secret %s: %w", secretNN, err)
		}

		const requiredKey = ".dockerconfigjson"
		secretData, ok := secret.Data[requiredKey]
		if !ok {
			return ctrl.Result{}, setStatusConditionFailedForKongPluginInstallation(
				ctx, r.Client, kpi, fmt.Sprintf("can't parse secret %q - unexpected type, it should follow 'kubernetes.io/dockerconfigjson'", secretNN),
			)
		}
		var err error
		credentialsStore, err = orascreds.NewMemoryStoreFromDockerConfig(secretData)
		if err != nil {
			return ctrl.Result{}, setStatusConditionFailedForKongPluginInstallation(ctx, r.Client, kpi, fmt.Sprintf("can't parse secret: %q data: %s", secretNN, err))
		}
	}

	log.Trace(logger, "fetch plugin for KongPluginInstallation resource")
	plugin, err := image.FetchPlugin(ctx, kpi.Spec.Image, credentialsStore)
	if err != nil {
		msg := fmt.Sprintf("problem with the image: %q error: %s", kpi.Spec.Image, err)
		r.eventRecorder.Eventf(kpi, nil, corev1.EventTypeWarning, "PluginFetchFailed", "FetchPlugin", "%s", msg)
		if statusErr := setStatusConditionFailedForKongPluginInstallation(ctx, r.Client, kpi, msg); statusErr != nil {
			return ctrl.Result{}, errors.Join(err, statusErr)
		}
		// Returning the error makes controller-runtime log it and requeue the request with backoff.
		return ctrl.Result{}, fmt.Errorf("failed to fetch plugin from image %q: %w", kpi.Spec.Image, err)
	}

	cms, err := k8sutils.ListConfigMapsForOwner(ctx, r.Client, kpi.GetUID(), client.InNamespace(kpi.Namespace))
	if err != nil {
		return ctrl.Result{}, err
	}
	var cm corev1.ConfigMap
	switch len(cms) {
	case 0:
		if cmName := kpi.Status.UnderlyingConfigMapName; cmName != "" {
			cm.Name = cmName
		} else {
			cm.GenerateName = kpi.Name + "-"
		}
		k8sresources.SetLabel(&cm, r.ConfigMapLabelSelector, mgrconfig.LabelValueForSelectorInternal)
		k8sresources.LabelObjectAsKongPluginInstallationManaged(&cm)
		k8sresources.AnnotateConfigMapWithKongPluginInstallation(&cm, *kpi)
		cm.Namespace = kpi.Namespace
		cm.Data = plugin
		if err := ctrl.SetControllerReference(kpi, &cm, r.Scheme); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.Create(ctx, &cm); err != nil {
			return ctrl.Result{}, err
		}
		kpi.Status.UnderlyingConfigMapName = cm.Name
	case 1:
		cm = cms[0]
		cm.Data = plugin
		if err := r.Update(ctx, &cm); err != nil {
			return ctrl.Result{}, err
		}
	default:
		// It should never happen.
		return ctrl.Result{}, errors.New("unexpected error happened - more than one ConfigMap found")
	}

	return ctrl.Result{}, setStatusConditionForKongPluginInstallation(
		ctx, r.Client, kpi, metav1.ConditionTrue, operatorv1alpha1.KongPluginInstallationReasonReady, "plugin successfully saved in cluster as ConfigMap",
	)
}

func (r *Reconciler) listKongPluginInstallationsForSecret(ctx context.Context, obj client.Object) []reconcile.Request {
	name, namespace := obj.GetName(), obj.GetNamespace()

	var kpiList operatorv1alpha1.KongPluginInstallationList
	if err := r.List(ctx, &kpiList); err != nil {
		ctrllog.FromContext(ctx).Error(
			err,
			"failed to run map funcs for secrets",
		)
		return nil
	}

	var recs []reconcile.Request
	for _, kpi := range kpiList.Items {
		if kpi.Spec.ImagePullSecretRef == nil {
			continue
		}
		ref.EnsureNamespaceInSecretRef(kpi.Spec.ImagePullSecretRef, gatewayv1.Namespace(kpi.Namespace))
		if err := ref.DoesFieldReferenceCoreV1Secret(*kpi.Spec.ImagePullSecretRef, "imagePullSecretRef"); err != nil {
			continue
		}
		if string(*kpi.Spec.ImagePullSecretRef.Namespace) == namespace && string(kpi.Spec.ImagePullSecretRef.Name) == name {
			recs = append(recs, reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(&kpi),
			})
		}
	}
	return recs
}

func (r *Reconciler) listReferenceGrantsForKongPluginInstallation(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := ctrllog.FromContext(ctx)

	grant, ok := k8sutils.AsReferenceGrant(obj)
	if !ok {
		logger.Error(
			fmt.Errorf("unexpected object type"),
			"ReferenceGrant watch predicate received unexpected object type",
			"expected", "*gatewayapi.ReferenceGrant", "found", reflect.TypeOf(obj),
		)
		return nil
	}
	var kpiList operatorv1alpha1.KongPluginInstallationList
	if err := r.List(ctx, &kpiList); err != nil {
		logger.Error(err, "Failed to list KongPluginInstallations in watch", "referencegrant", grant.Name)
		return nil
	}
	var recs []reconcile.Request
	for _, kpi := range kpiList.Items {
		if ref.IsReferenceGrantForObj(grant, &kpi) {
			recs = append(recs, reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(&kpi),
			})
		}
	}
	return recs
}

func setStatusConditionFailedForKongPluginInstallation(
	ctx context.Context, client client.Client, kpi *operatorv1alpha1.KongPluginInstallation, msg string,
) error {
	return setStatusConditionForKongPluginInstallation(ctx, client, kpi, metav1.ConditionFalse, operatorv1alpha1.KongPluginInstallationReasonFailed, msg)
}

func setStatusConditionForKongPluginInstallation(
	ctx context.Context, client client.Client, kpi *operatorv1alpha1.KongPluginInstallation, conditionStatus metav1.ConditionStatus, reason operatorv1alpha1.KongPluginInstallationConditionReason, msg string,
) error {
	changed := meta.SetStatusCondition(&kpi.Status.Conditions, metav1.Condition{
		Type:               string(operatorv1alpha1.KongPluginInstallationConditionStatusAccepted),
		Status:             conditionStatus,
		ObservedGeneration: kpi.Generation,
		Reason:             string(reason),
		Message:            msg,
	})
	if !changed {
		return nil
	}
	return client.Status().Update(ctx, kpi)
}

// deletePluginConfigMaps removes the ConfigMaps this installation created. An installation that
// switches to ImageVolume doesn't use them any more.
func (r *Reconciler) deletePluginConfigMaps(ctx context.Context, kpi *operatorv1alpha1.KongPluginInstallation) error {
	cms, err := k8sutils.ListConfigMapsForOwner(ctx, r.Client, kpi.GetUID(), client.InNamespace(kpi.Namespace))
	if err != nil {
		return err
	}
	for i := range cms {
		if err := r.Delete(ctx, &cms[i]); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

// imageVolumesSupported reports whether the API server keeps image volumes, which ImageVolume delivery
// needs. An error means the check itself failed, for example because a webhook rejected the dry run, not
// that the API server drops image volumes.
func (r *Reconciler) imageVolumesSupported(ctx context.Context, logger logr.Logger, kpi *operatorv1alpha1.KongPluginInstallation) (bool, error) {
	supported, err := k8sutils.ImageVolumesSupported(ctx, r.Client, kpi.Namespace, consts.DefaultDataPlaneImage)
	if err != nil {
		log.Info(logger, "Could not check whether the API server keeps image volumes", "error", err.Error())
		return false, err
	}
	return supported, nil
}
