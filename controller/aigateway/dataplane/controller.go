/*
Copyright 2026 Kong, Inc.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package dataplane

import (
	"context"
	"time"

	"k8s.io/apimachinery/pkg/util/managedfields"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	aigatewayv1alpha1 "github.com/kong/kong-operator/v2/api/aigateway/v1alpha1"
	shareddataplane "github.com/kong/kong-operator/v2/controller/pkg/dataplane"
	"github.com/kong/kong-operator/v2/internal/marketplace"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
)

// Reconciler reconciles an AIGatewayDataPlane object.
type Reconciler struct {
	client.Client

	// LoggingMode controls the format of log output.
	LoggingMode logging.Mode

	ClusterCASecretName      string
	ClusterCASecretNamespace string
	SecretLabelSelector      string
	CertTTL                  time.Duration

	// TypeConverter is injected via the TypeConverterProvider at controller
	// registration time.  It is used for both diff-before-apply and
	// structured-merge-diff based PodTemplateSpec merging.
	TypeConverter managedfields.TypeConverter

	// LicenseGetter, when non-nil, provides the effective Kong license
	// (from the KongLicense resource): it is propagated to the gateway
	// Deployment as the KONG_LICENSE_DATA env var and reported in the
	// LicenseValid status condition.
	LicenseGetter shareddataplane.LicenseGetter

	// Marketplace, when enabled (operator running on GKE), makes the
	// reconciler set the Google Cloud Marketplace consumption tracking label
	// on the pod template of the Deployments it creates.
	Marketplace marketplace.Labeler

	// eventRecorder records Kubernetes events on AIGatewayDataPlane objects.
	eventRecorder events.EventRecorder
}

type sharedReconciler = shareddataplane.Reconciler[
	*aigatewayv1alpha1.AIGatewayDataPlane,
	*aiconfigurationv1alpha1.AIGatewayDataPlaneCertificate,
]

// base returns the shared generic reconciler wired with the AIGatewayDataPlane
// configuration.
func (r *Reconciler) base() *sharedReconciler {
	// The package-level config stays immutable; the license wiring is applied
	// on the per-instance copy.
	cfg := config
	if r.LicenseGetter != nil {
		cfg.Deployment.BuildContainer = withLicenseEnvVar(config.Deployment.BuildContainer, r.LicenseGetter)
		cfg.ExtraWatches = withKongLicenseWatch(config.ExtraWatches)
	}
	return &sharedReconciler{
		Client:                   r.Client,
		LoggingMode:              r.LoggingMode,
		ClusterCASecretName:      r.ClusterCASecretName,
		ClusterCASecretNamespace: r.ClusterCASecretNamespace,
		SecretLabelSelector:      r.SecretLabelSelector,
		CertTTL:                  r.CertTTL,
		TypeConverter:            r.TypeConverter,
		EventRecorder:            r.eventRecorder,
		LicenseGetter:            r.LicenseGetter,
		Config:                   cfg,
		Marketplace:              r.Marketplace,
	}
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	r.eventRecorder = mgr.GetEventRecorder(ControllerName)
	return r.base().SetupWithManager(ctx, mgr)
}
