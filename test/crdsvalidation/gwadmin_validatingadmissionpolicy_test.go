package crdsvalidation

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	operatorv1alpha1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/crdsvalidation/common"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/helpers/helm"
	"github.com/kong/kong-operator/v2/test/helpers/kcfg"
)

// ValidationPolicyGWAdmin contains GWAdmin validation policies path relative to the kong-operator chart.
const ValidationPolicyGWAdmin = "templates/validation-policy-gwadmin.yaml"

func pdbReplicasGWAdmin(ns string, c pdbReplicasCase) *operatorv1alpha1.GWAdmin {
	gw := &operatorv1alpha1.GWAdmin{
		ObjectMeta: common.CommonObjectMeta(ns),
		Spec: operatorv1alpha1.GWAdminSpec{
			License: operatorv1alpha1.GWAdminLicense{
				SecretRef: operatorv1alpha1.GWAdminLicenseSecretRef{Name: "license", Key: "license"},
			},
		},
	}
	if c.replicas != nil || c.hpa {
		gw.Spec.Deployment = &operatorv1alpha1.GWAdminDeploymentOptions{Replicas: c.replicas}
		if hs := c.horizontalScaling(); hs != nil {
			gw.Spec.Deployment.Scaling = &operatorv1alpha1.GWAdminScaling{HorizontalScaling: hs}
		}
	}
	if c.withPDB {
		gw.Spec.Resources = &operatorv1alpha1.GWAdminResources{
			PodDisruptionBudget: &operatorv1alpha1.GWAdminPodDisruptionBudget{
				Spec: operatorv1alpha1.GWAdminPodDisruptionBudgetSpec{MinAvailable: new(intstr.FromInt32(1))},
			},
		}
	}
	return gw
}

func TestGWAdminPDBReplicasValidatingAdmissionPolicy(t *testing.T) {
	t.Parallel()

	var (
		ctx     = t.Context()
		scheme  = scheme.Get()
		cfg, ns = envtest.Setup(t, ctx, scheme)
	)

	helm.ApplyTemplate(ctx, t, cfg, kcfg.ChartPath(), []string{ValidationPolicyGWAdmin})

	nonCompliant := pdbReplicasGWAdmin(ns.Name, pdbReplicasCase{replicas: new(int32(1)), withPDB: true})
	waitForPDBReplicasPolicy(ctx, t, cfg, scheme, nonCompliant)

	runPDBReplicasCases(ctx, t, cfg, scheme, func(c pdbReplicasCase) client.Object {
		return pdbReplicasGWAdmin(ns.Name, c)
	})

	t.Run("metadata-only update is not validated", func(t *testing.T) {
		assertPDBReplicasRatchet(ctx, t, cfg, scheme, nonCompliant)
	})
}

func TestGWAdminPDBReplicasValidatingAdmissionPolicyDeny(t *testing.T) {
	t.Parallel()

	var (
		ctx     = t.Context()
		scheme  = scheme.Get()
		cfg, ns = envtest.Setup(t, ctx, scheme)
	)

	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	nonCompliant := pdbReplicasGWAdmin(ns.Name, pdbReplicasCase{replicas: new(int32(1)), withPDB: true})
	// Created before the policy exists, so it's stored despite being non-compliant.
	existing := nonCompliant.DeepCopy()
	require.NoError(t, cl.Create(ctx, existing))

	helm.ApplyTemplate(ctx, t, cfg, kcfg.ChartPath(), []string{ValidationPolicyGWAdmin},
		"--set", "global.validatingPolicies.podDisruptionBudgetReplicas.validationActions={Deny}",
	)
	waitForPDBReplicasPolicy(ctx, t, cfg, scheme, nonCompliant)

	t.Run("non-compliant create is denied", func(t *testing.T) {
		err := cl.Create(ctx, nonCompliant.DeepCopy())
		require.ErrorContains(t, err, "replica floor is 1")
	})

	t.Run("compliant create is allowed", func(t *testing.T) {
		require.NoError(t, cl.Create(ctx, pdbReplicasGWAdmin(ns.Name, pdbReplicasCase{replicas: new(int32(2)), withPDB: true})))
	})

	// The subtests below share and mutate `existing`: order-dependent, must run sequentially.
	t.Run("metadata-only update of existing non-compliant object is allowed", func(t *testing.T) {
		require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(existing), existing))
		existing.Labels = map[string]string{"ratchet": "true"}
		require.NoError(t, cl.Update(ctx, existing))
	})

	t.Run("spec update of existing non-compliant object is denied", func(t *testing.T) {
		require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(existing), existing))
		existing.Spec.License.SecretRef.Key = "other"
		require.ErrorContains(t, cl.Update(ctx, existing), "replica floor is 1")
	})

	t.Run("spec update making it compliant is allowed", func(t *testing.T) {
		require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(existing), existing))
		existing.Spec.Deployment.Replicas = new(int32(2))
		require.NoError(t, cl.Update(ctx, existing))
	})
}
