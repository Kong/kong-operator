package crdsvalidation_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/crdsvalidation/common"
	"github.com/kong/kong-operator/v2/test/envtest"
)

func TestKongPluginInstallationDelivery(t *testing.T) {
	ctx := t.Context()
	scheme := scheme.Get()
	cfg, ns := envtest.Setup(t, ctx, scheme)

	const (
		isImageVolume = operatorv1alpha1.KongPluginInstallationDeliveryImageVolume
		isConfigMap   = operatorv1alpha1.KongPluginInstallationDeliveryConfigMap

		pullSecretNotAllowedMsg = "imagePullSecretRef must not be set when delivery is ImageVolume"
		unsupportedValueMsg     = `Unsupported value: "Unknown"`
	)

	// newKPI returns a KongPluginInstallation with a valid image and the given spec fields.
	// An empty delivery is omitted on the wire, so the CRD default applies.
	newKPI := func(
		delivery operatorv1alpha1.KongPluginInstallationDelivery,
		imagePullSecretRef *gatewayv1.SecretObjectReference,
	) *operatorv1alpha1.KongPluginInstallation {
		return &operatorv1alpha1.KongPluginInstallation{
			ObjectMeta: common.CommonObjectMeta(ns.Name),
			Spec: operatorv1alpha1.KongPluginInstallationSpec{
				Image:              "registry.example.com/oneapi/oneapi-plugin:3.1.0",
				Delivery:           delivery,
				ImagePullSecretRef: imagePullSecretRef,
			},
		}
	}

	t.Run("delivery", func(t *testing.T) {
		common.TestCasesGroup[*operatorv1alpha1.KongPluginInstallation]{
			{
				Name:       "delivery omitted defaults to ConfigMap",
				TestObject: newKPI("", nil),
				Assert: func(t *testing.T, kpi *operatorv1alpha1.KongPluginInstallation) {
					require.Equal(t, isConfigMap, kpi.Spec.Delivery)
				},
			},
			{
				Name:       "delivery ConfigMap",
				TestObject: newKPI(isConfigMap, nil),
			},
			{
				Name: "delivery ConfigMap with imagePullSecretRef",
				TestObject: newKPI(isConfigMap, &gatewayv1.SecretObjectReference{
					Name: "oneapi-registry",
				}),
			},
			{
				Name: "delivery ConfigMap with imagePullSecretRef in another namespace",
				TestObject: newKPI(isConfigMap, &gatewayv1.SecretObjectReference{
					Name:      "oneapi-registry",
					Namespace: new(gatewayv1.Namespace("other-namespace")),
				}),
			},
			{
				Name:                 "unknown delivery",
				TestObject:           newKPI("Unknown", nil),
				ExpectedErrorMessage: new(unsupportedValueMsg),
			},
			{
				Name:       "delivery ImageVolume",
				TestObject: newKPI(isImageVolume, nil),
			},
			{
				Name: "delivery ImageVolume with imagePullSecretRef",
				TestObject: newKPI(isImageVolume, &gatewayv1.SecretObjectReference{
					Name: "oneapi-registry",
				}),
				ExpectedErrorMessage: new(pullSecretNotAllowedMsg),
			},
			{
				Name: "delivery ImageVolume with imagePullSecretRef in another namespace",
				TestObject: newKPI(isImageVolume, &gatewayv1.SecretObjectReference{
					Name:      "oneapi-registry",
					Namespace: new(gatewayv1.Namespace("other-namespace")),
				}),
				ExpectedErrorMessage: new(pullSecretNotAllowedMsg),
			},
			{
				Name: "switching to ImageVolume with imagePullSecretRef still set",
				TestObject: newKPI(isConfigMap, &gatewayv1.SecretObjectReference{
					Name: "oneapi-registry",
				}),
				Update: func(kpi *operatorv1alpha1.KongPluginInstallation) {
					kpi.Spec.Delivery = isImageVolume
				},
				ExpectedUpdateErrorMessage: new(pullSecretNotAllowedMsg),
			},
			{
				Name:       "switching to ConfigMap and setting imagePullSecretRef",
				TestObject: newKPI(isImageVolume, nil),
				Update: func(kpi *operatorv1alpha1.KongPluginInstallation) {
					kpi.Spec.Delivery = isConfigMap
					kpi.Spec.ImagePullSecretRef = &gatewayv1.SecretObjectReference{
						Name: "oneapi-registry",
					}
				},
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("pullPolicy", func(t *testing.T) {
		newKPIWithPullPolicy := func(
			delivery operatorv1alpha1.KongPluginInstallationDelivery,
			pullPolicy operatorv1alpha1.KongPluginInstallationPullPolicy,
		) *operatorv1alpha1.KongPluginInstallation {
			kpi := newKPI(delivery, nil)
			kpi.Spec.PullPolicy = pullPolicy
			return kpi
		}

		common.TestCasesGroup[*operatorv1alpha1.KongPluginInstallation]{
			{
				Name: "pullPolicy omitted defaults to Always",
				TestObject: newKPIWithPullPolicy(
					isConfigMap, "",
				),
				Assert: func(t *testing.T, kpi *operatorv1alpha1.KongPluginInstallation) {
					require.Equal(t, operatorv1alpha1.KongPluginInstallationPullPolicyAlways, kpi.Spec.PullPolicy)
				},
			},
			{
				Name: "pullPolicy Always with delivery ConfigMap",
				TestObject: newKPIWithPullPolicy(
					isConfigMap, operatorv1alpha1.KongPluginInstallationPullPolicyAlways,
				),
			},
			{
				Name: "pullPolicy Always with delivery ImageVolume",
				TestObject: newKPIWithPullPolicy(
					isImageVolume, operatorv1alpha1.KongPluginInstallationPullPolicyAlways,
				),
			},
			{
				Name: "unknown pullPolicy",
				TestObject: newKPIWithPullPolicy(
					isImageVolume, "Unknown",
				),
				ExpectedErrorMessage: new(unsupportedValueMsg),
			},
		}.RunWithConfig(t, cfg, scheme)
	})
}
