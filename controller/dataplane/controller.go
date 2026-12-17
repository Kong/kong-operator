package dataplane

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	"github.com/google/uuid"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	kcfgkonnect "github.com/kong/kong-operator/v2/api/konnect"
	ctrlconsts "github.com/kong/kong-operator/v2/controller/consts"
	"github.com/kong/kong-operator/v2/controller/pkg/extensions"
	extensionserrors "github.com/kong/kong-operator/v2/controller/pkg/extensions/errors"
	extensionskonnect "github.com/kong/kong-operator/v2/controller/pkg/extensions/konnect"
	"github.com/kong/kong-operator/v2/controller/pkg/hpa"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/controller/pkg/op"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
)

// -----------------------------------------------------------------------------
// DataPlaneReconciler
// -----------------------------------------------------------------------------

// Reconciler reconciles a DataPlane object.
type Reconciler struct {
	client.Client

	ControllerOptions controller.Options

	// apiReader reads Pods straight from the API server. The controller doesn't watch Pods,
	// and a cached read would start a cluster-wide Pod informer.
	apiReader client.Reader

	eventRecorder            events.EventRecorder
	ClusterCASecretName      string
	ClusterCASecretNamespace string
	SecretLabelSelector      string
	// ConfigMapLabelSelector is the label selector configured at the oprator level.
	// When not empty, it is used as the config map label selector of all reconcilers.
	ConfigMapLabelSelector string
	DefaultImage           string
	KonnectEnabled         bool
	EnforceConfig          bool
	LoggingMode            logging.Mode
	ValidateDataPlaneImage bool
	CertTTL                time.Duration
	// KongPluginInstallationEnabled is true when the KongPluginInstallation controller runs.
	// It adds the watch on KongPluginInstallations that use ImageVolume delivery.
	KongPluginInstallationEnabled bool
	// DataPlaneIPFamily controls which IP family (or families) DataPlanes'
	// Kong listens bind to.
	DataPlaneIPFamily ipfamily.IPFamily
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	r.eventRecorder = mgr.GetEventRecorder("dataplane")
	r.apiReader = mgr.GetAPIReader()

	return DataPlaneWatchBuilder(mgr, r.KonnectEnabled, r.KongPluginInstallationEnabled).
		WithOptions(r.ControllerOptions).
		Complete(reconcile.AsReconciler[*operatorv1beta1.DataPlane](r.Client, r))
}

// -----------------------------------------------------------------------------
// DataPlaneReconciler - Reconciliation
// -----------------------------------------------------------------------------

// Reconcile moves the current state of an object to the intended state.
func (r *Reconciler) Reconcile(ctx context.Context, dataplane *operatorv1beta1.DataPlane) (ctrl.Result, error) {
	logger := log.GetLogger(ctx, "dataplane", r.LoggingMode)

	log.Trace(logger, "reconciling DataPlane resource")

	warnOperatorManagedEnvVars(ctx, logger, dataplane, r.Client)

	if k8sutils.InitReady(dataplane) {
		if patched, err := patchDataPlaneStatus(ctx, r.Client, logger, dataplane); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed initializing DataPlane Ready condition: %w", err)
		} else if patched {
			return ctrl.Result{}, nil
		}
	}

	if err := r.initSelectorInStatus(ctx, logger, dataplane); err != nil {
		if apierrors.IsNotFound(err) {
			log.Debug(logger, "DataPlane resource not found during status selector initialization, it might have been deleted")
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed updating DataPlane with selector in Status: %w", err)
	}

	log.Trace(logger, "applying extensions")
	konnectProcessor := &extensionskonnect.DataPlaneKonnectExtensionProcessor{}
	stop, result, err := extensions.ApplyExtensions(ctx, r.Client, dataplane, r.KonnectEnabled, konnectProcessor)
	if err != nil {
		if extensionserrors.IsKonnectExtensionError(err) {
			log.Debug(logger, "failed to apply extensions", "err", err)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	if stop || !result.IsZero() {
		return result, nil
	}
	// Konnect hybrid DataPlanes don't expose the Admin API.
	adminAPIDisabled := konnectProcessor.AdminAPIDisabled()

	var dataplaneAdminService *corev1.Service
	if adminAPIDisabled {
		log.Trace(logger, "Admin API disabled, deleting DataPlane admin service")
		deleted, err := deleteAdminServicesForDataPlane(ctx, r.Client, dataplane,
			client.MatchingLabels{
				consts.DataPlaneServiceStateLabel: consts.DataPlaneStateLabelValueLive,
			},
		)
		if err != nil {
			return ctrl.Result{}, err
		}
		if deleted {
			log.Debug(logger, "DataPlane admin service deleted")
			return ctrl.Result{}, nil // dataplane admin service deletion will trigger reconciliation
		}
	} else {
		log.Trace(logger, "exposing DataPlane deployment admin API via headless service")
		var res op.Result
		var err error
		res, dataplaneAdminService, err = ensureAdminServiceForDataPlane(ctx, r.Client, dataplane,
			client.MatchingLabels{
				consts.DataPlaneServiceStateLabel: consts.DataPlaneStateLabelValueLive,
			},
			k8sresources.LabelSelectorFromDataPlaneStatusSelectorServiceOpt(dataplane),
		)
		if err != nil {
			if apierrors.IsConflict(err) {
				return ctrl.Result{RequeueAfter: ctrlconsts.RequeueWithoutBackoff}, nil
			}
			return ctrl.Result{}, err
		}
		switch res {
		case op.Created, op.Updated:
			log.Debug(logger, "DataPlane admin service modified", "service", dataplaneAdminService.Name, "reason", res)
			return ctrl.Result{}, nil // dataplane admin service creation/update will trigger reconciliation
		case op.Noop:
		case op.Deleted: // This should not happen.
		}
	}

	log.Trace(logger, "exposing DataPlane deployment via service")
	additionalServiceLabels := map[string]string{
		consts.DataPlaneServiceStateLabel: consts.DataPlaneStateLabelValueLive,
	}
	serviceRes, dataplaneIngressService, err := ensureIngressServiceForDataPlane(
		ctx,
		log.GetLogger(ctx, "dataplane_ingress_service", r.LoggingMode),
		r.Client,
		dataplane,
		additionalServiceLabels,
		k8sresources.LabelSelectorFromDataPlaneStatusSelectorServiceOpt(dataplane),
		k8sresources.ServicePortsFromDataPlaneIngressOpt(dataplane),
		k8sresources.IPFamilyPolicyServiceOpt(r.DataPlaneIPFamily),
	)
	if err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: ctrlconsts.RequeueWithoutBackoff}, nil
		}
		return ctrl.Result{}, err
	}
	if serviceRes == op.Created || serviceRes == op.Updated {
		log.Debug(logger, "DataPlane ingress service created/updated", "service", dataplaneIngressService.Name)
		return ctrl.Result{}, nil
	}

	dataplaneServiceChanged, err := r.ensureDataPlaneServiceStatus(ctx, logger, dataplane, dataplaneIngressService.Name)
	if err != nil {
		return ctrl.Result{}, err
	}
	if dataplaneServiceChanged {
		log.Debug(logger, "ingress service updated in the dataplane status")
		return ctrl.Result{}, nil // dataplane status update will trigger reconciliation
	}

	var certSecretName string
	if !adminAPIDisabled {
		log.Trace(logger, "ensuring mTLS certificate")
		res, certSecret, err := ensureDataPlaneCertificate(
			ctx,
			r.Client,
			dataplane,
			types.NamespacedName{
				Namespace: r.ClusterCASecretNamespace,
				Name:      r.ClusterCASecretName,
			},
			types.NamespacedName{
				Namespace: dataplaneAdminService.Namespace,
				Name:      dataplaneAdminService.Name,
			},
			r.SecretLabelSelector,
			r.CertTTL,
		)
		if err != nil {
			if apierrors.IsConflict(err) {
				return ctrl.Result{RequeueAfter: ctrlconsts.RequeueWithoutBackoff}, nil
			}
			return ctrl.Result{}, err
		}
		if res != op.Noop {
			log.Debug(logger, "mTLS certificate created/updated")
			return ctrl.Result{}, nil // requeue will be triggered by the creation or update of the owned object
		}
		certSecretName = certSecret.Name
	}

	log.Trace(logger, "checking readiness of DataPlane service", "service", dataplaneIngressService.Name)
	if dataplaneIngressService.Spec.ClusterIP == "" {
		return ctrl.Result{}, nil // no need to requeue, the update will trigger.
	}

	log.Trace(logger, "ensuring DataPlane has service addresses in status", "service", dataplaneIngressService.Name)
	if updated, err := r.ensureDataPlaneAddressesStatus(ctx, logger, dataplane, dataplaneIngressService); err != nil {
		return ctrl.Result{}, err
	} else if updated {
		log.Debug(logger, "dataplane status.Addresses updated")
		return ctrl.Result{}, nil // no need to requeue, the update will trigger.
	}

	deploymentLabels := client.MatchingLabels{
		consts.DataPlaneDeploymentStateLabel: consts.DataPlaneStateLabelValueLive,
	}
	deploymentOpts := []k8sresources.DeploymentOpt{
		labelSelectorFromDataPlaneStatusSelectorDeploymentOpt(dataplane),
	}

	// if the dataplane is configured with Konnect, the status/ready endpoint should be set as the readiness probe.
	if k8sutils.HasConditionTrue(kcfgkonnect.KonnectExtensionAppliedType, dataplane) {
		deploymentOpts = append(deploymentOpts, statusReadyEndpointDeploymentOpt(dataplane))
	}

	log.Trace(logger, "ensuring generation of deployment configuration for KongPluginInstallations configured for DataPlane")
	plugins, unusedConfigMaps, requeue, err := ensureCustomPluginsForDataPlane(ctx, logger, r.Client, dataplane, r.ConfigMapLabelSelector)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("cannot ensure KongPluginInstallation for DataPlane: %w", err)
	}
	if requeue {
		return ctrl.Result{Requeue: true}, nil
	}
	deploymentOpts = append(deploymentOpts, withCustomPlugins(plugins...))

	deploymentBuilder := NewDeploymentBuilder(logger.WithName("deployment_builder"), r.Client).
		WithClusterCertificate(certSecretName).
		WithAdminAPIDisabled(adminAPIDisabled).
		WithOpts(deploymentOpts...).
		WithDefaultImage(r.DefaultImage).
		WithAdditionalLabels(deploymentLabels).
		WithSecretLabelSelector(r.SecretLabelSelector).
		WithIPFamily(r.DataPlaneIPFamily)

	deployment, res, err := deploymentBuilder.BuildAndDeploy(ctx, dataplane, r.EnforceConfig, r.ValidateDataPlaneImage)
	if err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{RequeueAfter: ctrlconsts.RequeueWithoutBackoff}, nil
		}
		return ctrl.Result{}, fmt.Errorf("could not build Deployment for DataPlane %s: %w", client.ObjectKeyFromObject(dataplane), err)
	}
	if res != op.Noop {
		return ctrl.Result{}, nil
	}

	// Runs every reconcile so the copies converge once the rollout no longer needs them.
	if err := deleteUnusedConfigMaps(ctx, logger, r.Client, dataplane, unusedConfigMaps); err != nil {
		return ctrl.Result{}, err
	}

	if adminAPIDisabled {
		// Runs every reconcile so leftovers converge once no Deployment mounts them.
		if err := deleteUnreferencedAdminCertSecrets(ctx, r.Client, dataplane); err != nil {
			return ctrl.Result{}, err
		}
	}

	res, err = hpa.Ensure(ctx, r.Client, logger, dataplane, deployment.Name)
	if err != nil {
		return ctrl.Result{}, err
	}
	if res != op.Noop {
		return ctrl.Result{}, nil
	}

	res, _, err = ensurePodDisruptionBudgetForDataPlane(ctx, r.Client, logger, dataplane)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("could not ensure PodDisruptionBudget for DataPlane %s: %w", client.ObjectKeyFromObject(dataplane), err)
	}
	if res != op.Noop {
		log.Debug(logger, "PodDisruptionBudget created/updated")
		return ctrl.Result{}, nil
	}

	if res, err := ensureDataPlaneReadyStatus(ctx, r.Client, r.apiReader, logger, dataplane, dataplane.Generation); err != nil {
		return ctrl.Result{}, err
	} else if !res.IsZero() {
		return res, nil
	}

	// Pods aren't watched: while some aren't available, check again so the Ready
	// message keeps up with them.
	if deployment.Status.AvailableReplicas < deployment.Status.Replicas {
		return ctrl.Result{RequeueAfter: notReadyRecheckInterval}, nil
	}

	log.Debug(logger, "reconciliation complete for DataPlane resource")
	return ctrl.Result{}, nil
}

func (r *Reconciler) initSelectorInStatus(ctx context.Context, logger logr.Logger, dataplane *operatorv1beta1.DataPlane) error {
	if dataplane.Status.Selector != "" {
		return nil
	}

	dataplane.Status.Selector = uuid.New().String()
	_, err := patchDataPlaneStatus(ctx, r.Client, logger, dataplane)
	return err
}

// labelSelectorFromDataPlaneStatusSelectorDeploymentOpt returns a DeploymentOpt
// function which will set Deployment's selector and spec template labels, based
// on provided DataPlane's Status selector field.
func labelSelectorFromDataPlaneStatusSelectorDeploymentOpt(dataplane *operatorv1beta1.DataPlane) func(s *appsv1.Deployment) {
	return func(d *appsv1.Deployment) {
		if dataplane.Status.Selector != "" {
			d.Labels[consts.OperatorLabelSelector] = dataplane.Status.Selector
			d.Spec.Selector.MatchLabels[consts.OperatorLabelSelector] = dataplane.Status.Selector
			d.Spec.Template.Labels[consts.OperatorLabelSelector] = dataplane.Status.Selector
		}
	}
}

func statusReadyEndpointDeploymentOpt(_ *operatorv1beta1.DataPlane) func(s *appsv1.Deployment) {
	return func(d *appsv1.Deployment) {
		if container := k8sutils.GetPodContainerByName(&d.Spec.Template.Spec, consts.DataPlaneProxyContainerName); container != nil {
			container.ReadinessProbe = k8sresources.GenerateDataPlaneReadinessProbe(consts.DataPlaneStatusReadyEndpoint)
		}
	}
}
