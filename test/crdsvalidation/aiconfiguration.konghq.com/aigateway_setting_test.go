package crdsvalidation_test

import (
	"testing"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/crdsvalidation/common"
	"github.com/kong/kong-operator/v2/test/envtest"
)

func TestAIGatewaySetting(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := scheme.Get()
	cfg, ns := envtest.Setup(t, ctx, scheme)

	settingWithRef := func(ref aiconfigurationv1alpha1.AIGatewayRef) *aiconfigurationv1alpha1.AIGatewaySetting {
		return &aiconfigurationv1alpha1.AIGatewaySetting{
			Kind:       "AIGatewaySetting",
			APIVersion: aiconfigurationv1alpha1.GroupVersion.String(),
			ObjectMeta: common.CommonObjectMeta(ns.Name),
			Spec: aiconfigurationv1alpha1.AIGatewaySettingSpec{
				AIGatewayRef: ref,
				APISpec: aiconfigurationv1alpha1.AIGatewaySettingAPISpec{
					Observability: aiconfigurationv1alpha1.AIGatewaySettingsObservability{
						AccessLogs: aiconfigurationv1alpha1.AIGatewaySettingsObservabilityAccessLogs{
							Enabled: "Enabled",
						},
					},
				},
			},
		}
	}

	t.Run("AI Gateway ref", func(t *testing.T) {
		common.NewCRDValidationTestCasesGroupParentRefChange(t, cfg, settingWithRef(
			aiconfigurationv1alpha1.AIGatewayRef{
				NamespacedRef: &commonv1alpha1.NamespacedRef{Name: "aigateway-1"},
			},
		)).RunWithConfig(t, cfg, scheme)
	})

	// Settings are only supported for KonnectAIGateway parents: the on-prem
	// translation of settings is not implemented yet, so the CRD rejects an
	// OnPremAIGateway parent even though AIGatewayRef itself knows the kind.
	t.Run("parent kind", func(t *testing.T) {
		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewaySetting]{
			{
				Name: "KonnectAIGateway parent is accepted",
				TestObject: settingWithRef(aiconfigurationv1alpha1.AIGatewayRef{
					Kind:          aiconfigurationv1alpha1.AIGatewayRefKindKonnect,
					Group:         aiconfigurationv1alpha1.AIGatewayRefGroupKonnect,
					NamespacedRef: &commonv1alpha1.NamespacedRef{Name: "aigateway-1"},
				}),
			},
			{
				Name: "OnPremAIGateway parent is rejected",
				TestObject: settingWithRef(aiconfigurationv1alpha1.AIGatewayRef{
					Kind:          aiconfigurationv1alpha1.AIGatewayRefKindOnPrem,
					Group:         aiconfigurationv1alpha1.AIGatewayRefGroupOnPrem,
					NamespacedRef: &commonv1alpha1.NamespacedRef{Name: "aigateway-1"},
				}),
				ExpectedErrorMessage: new("spec.aiGatewayRef.kind must be one of: KonnectAIGateway"),
			},
		}.RunWithConfig(t, cfg, scheme)
	})
}
