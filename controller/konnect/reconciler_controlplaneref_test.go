package konnect

import (
	"testing"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	"github.com/samber/lo"
	"github.com/samber/mo"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/controller/konnect/constraints"
	"github.com/kong/kong-operator/v2/controller/pkg/controlplane"
	"github.com/kong/kong-operator/v2/internal/utils/crossnamespace"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
)

type handleControlPlaneRefTestCase[T constraints.SupportedKonnectEntityType, TEnt constraints.EntityType[T]] struct {
	name                string
	ent                 TEnt
	objects             []client.Object
	expectResult        ctrl.Result
	expectError         bool
	expectErrorContains string
	// Returns true if the updated entity satisfy the assertion.
	// Returns false and error message if entity fails to satisfy it.
	updatedEntAssertions []func(TEnt) (ok bool, message string)
}

func TestHandleControlPlaneRef(t *testing.T) {
	var (
		cpOK = &konnectv1alpha2.KonnectGatewayControlPlane{
			Namespace: "default",
			Name:      "cp-ok",
			Status: konnectv1alpha2.KonnectGatewayControlPlaneStatus{
				KonnectEntityStatus: konnectv1alpha2.KonnectEntityStatus{
					ID: "cp-12345",
				},
				Conditions: []metav1.Condition{
					{
						Type:   konnectv1alpha1.KonnectEntityProgrammedConditionType,
						Status: metav1.ConditionTrue,
					},
				},
			},
		}

		cpGroup = &konnectv1alpha2.KonnectGatewayControlPlane{
			Namespace: "default",
			Name:      "cp-group",
			Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
				CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
					ClusterType: new(sdkkonnectcomp.CreateControlPlaneRequestClusterTypeClusterTypeControlPlaneGroup),
				},
			},
			Status: konnectv1alpha2.KonnectGatewayControlPlaneStatus{
				KonnectEntityStatus: konnectv1alpha2.KonnectEntityStatus{
					ID: "cp-group-12345",
				},
				Conditions: []metav1.Condition{
					{
						Type:   konnectv1alpha1.KonnectEntityProgrammedConditionType,
						Status: metav1.ConditionTrue,
					},
				},
			},
		}

		cpMirroredGroup = &konnectv1alpha2.KonnectGatewayControlPlane{
			Namespace: "default",
			Name:      "cp-mirrored-group",
			Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
				Source: new(commonv1alpha1.EntitySourceMirror),
			},
			Status: konnectv1alpha2.KonnectGatewayControlPlaneStatus{
				KonnectEntityStatus: konnectv1alpha2.KonnectEntityStatus{
					ID: "cp-mirrored-group-12345",
				},
				ClusterType: sdkkonnectcomp.ControlPlaneClusterTypeClusterTypeControlPlaneGroup,
				Conditions: []metav1.Condition{
					{
						Type:   konnectv1alpha1.KonnectEntityProgrammedConditionType,
						Status: metav1.ConditionTrue,
					},
				},
			},
		}

		cpNotProgrammed = &konnectv1alpha2.KonnectGatewayControlPlane{
			Namespace: "default",
			Name:      "cp-not-programmed",
			Status: konnectv1alpha2.KonnectGatewayControlPlaneStatus{
				KonnectEntityStatus: konnectv1alpha2.KonnectEntityStatus{
					ID: "cp-12345",
				},
				Conditions: []metav1.Condition{
					{
						Type:   konnectv1alpha1.KonnectEntityProgrammedConditionType,
						Status: metav1.ConditionFalse,
					},
				},
			},
		}

		svcNoCPRef = &configurationv1alpha1.KongService{
			Namespace: "default",
			Name:      "svc-no-cp-ref",
		}

		svcCPRefOK = &configurationv1alpha1.KongService{
			Namespace: "default",
			Name:      "svc-cp-ok",
			Spec: configurationv1alpha1.KongServiceSpec{
				ControlPlaneRef: &commonv1alpha1.ControlPlaneRef{
					Type: configurationv1alpha1.ControlPlaneRefKonnectNamespacedRef,
					KonnectNamespacedRef: &configurationv1alpha1.KonnectNamespacedRef{
						Name: "cp-ok",
					},
				},
			},
		}

		svcCPRefNotFound = &configurationv1alpha1.KongService{
			Namespace: "default",
			Name:      "svc-cp-not-found",
			Spec: configurationv1alpha1.KongServiceSpec{
				ControlPlaneRef: &commonv1alpha1.ControlPlaneRef{
					Type: configurationv1alpha1.ControlPlaneRefKonnectNamespacedRef,
					KonnectNamespacedRef: &configurationv1alpha1.KonnectNamespacedRef{
						Name: "cp-not-found",
					},
				},
			},
		}

		svcCPRefIncompatibleType = &configurationv1alpha1.KongService{
			Namespace: "default",
			Name:      "svc-cp-incompatible",
			Spec: configurationv1alpha1.KongServiceSpec{
				ControlPlaneRef: &commonv1alpha1.ControlPlaneRef{
					Type: configurationv1alpha1.ControlPlaneRefKonnectNamespacedRef,
					KonnectNamespacedRef: &configurationv1alpha1.KonnectNamespacedRef{
						Name: "cp-group",
					},
				},
			},
		}

		svcCPRefMirroredGroup = &configurationv1alpha1.KongService{
			Namespace: "default",
			Name:      "svc-cp-mirrored-group",
			Spec: configurationv1alpha1.KongServiceSpec{
				ControlPlaneRef: &commonv1alpha1.ControlPlaneRef{
					Type: configurationv1alpha1.ControlPlaneRefKonnectNamespacedRef,
					KonnectNamespacedRef: &configurationv1alpha1.KonnectNamespacedRef{
						Name: "cp-mirrored-group",
					},
				},
			},
		}

		svcCPRefNotProgrammed = &configurationv1alpha1.KongService{
			Namespace: "default",
			Name:      "svc-cp-not-programmed",
			Spec: configurationv1alpha1.KongServiceSpec{
				ControlPlaneRef: &commonv1alpha1.ControlPlaneRef{
					Type: configurationv1alpha1.ControlPlaneRefKonnectNamespacedRef,
					KonnectNamespacedRef: &configurationv1alpha1.KonnectNamespacedRef{
						Name: "cp-not-programmed",
					},
				},
			},
		}
	)
	testCasesService := []handleControlPlaneRefTestCase[configurationv1alpha1.KongService, *configurationv1alpha1.KongService]{
		{
			name:         "no control plane ref",
			ent:          svcNoCPRef,
			expectResult: ctrl.Result{},
			expectError:  false,
		},
		{
			name: "control plane OK",
			ent:  svcCPRefOK,
			objects: []client.Object{
				cpOK,
			},
			expectResult: ctrl.Result{},
			expectError:  false,
			updatedEntAssertions: []func(svc *configurationv1alpha1.KongService) (ok bool, message string){
				func(svc *configurationv1alpha1.KongService) (bool, string) {
					return svc.GetControlPlaneID() == "cp-12345" && lo.ContainsBy(svc.Status.Conditions, func(c metav1.Condition) bool {
						return c.Type == konnectv1alpha1.ControlPlaneRefValidConditionType
					}), "service should get control plane ID"
				},
				func(svc *configurationv1alpha1.KongService) (bool, string) {
					return len(svc.OwnerReferences) == 0,
						"service should have 0 owner references"
				},
				func(svc *configurationv1alpha1.KongService) (bool, string) {
					return lo.ContainsBy(svc.Status.Conditions, func(c metav1.Condition) bool {
						return c.Type == konnectv1alpha1.ControlPlaneRefValidConditionType && c.Status == metav1.ConditionTrue
					}), "service should have ControlPlaneRefValid set to true"
				},
			},
		},
		{
			name:                "control plane not found",
			ent:                 svcCPRefNotFound,
			expectResult:        ctrl.Result{},
			expectError:         true,
			expectErrorContains: `referenced Control Plane "<konnectNamespacedRef:cp-not-found>" does not exist`,
			updatedEntAssertions: []func(svc *configurationv1alpha1.KongService) (ok bool, message string){
				func(svc *configurationv1alpha1.KongService) (bool, string) {
					return lo.ContainsBy(svc.Status.Conditions, func(c metav1.Condition) bool {
						return c.Type == konnectv1alpha1.ControlPlaneRefValidConditionType && c.Status == metav1.ConditionFalse
					}), "service should have ControlPlaneRefValid set to False"
				},
			},
		},
		{
			name: "control plane with incompatible cluster type (ControlPlane Group)",
			ent:  svcCPRefIncompatibleType,
			objects: []client.Object{
				cpGroup,
			},
			expectResult: ctrl.Result{},
			expectError:  false,
			updatedEntAssertions: []func(svc *configurationv1alpha1.KongService) (ok bool, message string){
				func(svc *configurationv1alpha1.KongService) (bool, string) {
					return lo.ContainsBy(svc.Status.Conditions, func(c metav1.Condition) bool {
						return c.Type == konnectv1alpha1.ControlPlaneRefValidConditionType && c.Status == metav1.ConditionFalse
					}), "service should have ControlPlaneRefValid set to False"
				},
			},
		},
		{
			name: "control plane with incompatible cluster type (mirrored ControlPlane Group)",
			ent:  svcCPRefMirroredGroup,
			objects: []client.Object{
				cpMirroredGroup,
			},
			expectResult: ctrl.Result{},
			expectError:  false,
			updatedEntAssertions: []func(svc *configurationv1alpha1.KongService) (ok bool, message string){
				func(svc *configurationv1alpha1.KongService) (bool, string) {
					return lo.ContainsBy(svc.Status.Conditions, func(c metav1.Condition) bool {
						return c.Type == konnectv1alpha1.ControlPlaneRefValidConditionType &&
							c.Status == metav1.ConditionFalse &&
							c.Reason == konnectv1alpha1.ControlPlaneRefReasonInvalid
					}), "service should have ControlPlaneRefValid set to False with Invalid reason"
				},
			},
		},
		{
			name: "control plane not programmed",
			ent:  svcCPRefNotProgrammed,
			objects: []client.Object{
				cpNotProgrammed,
			},
			expectResult: ctrl.Result{},
			expectError:  false,
			updatedEntAssertions: []func(svc *configurationv1alpha1.KongService) (ok bool, message string){
				func(svc *configurationv1alpha1.KongService) (bool, string) {
					return lo.ContainsBy(svc.Status.Conditions, func(c metav1.Condition) bool {
						return c.Type == konnectv1alpha1.ControlPlaneRefValidConditionType &&
							c.Status == metav1.ConditionFalse &&
							c.Reason == konnectv1alpha1.ControlPlaneRefReasonNotProgrammed
					}), "service should have ControlPlaneRefValid set to False with NotProgrammed reason"
				},
			},
		},
	}

	testHandleControlPlaenRef(t, testCasesService)
}

func testHandleControlPlaenRef[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](
	t *testing.T, testCases []handleControlPlaneRefTestCase[T, TEnt],
) {
	t.Helper()

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			s := scheme.Get()
			require.NoError(t, configurationv1alpha1.AddToScheme(s))
			require.NoError(t, konnectv1alpha1.AddToScheme(s))

			fakeClient := newFakeClientBuilder(s).
				WithObjects(tc.ent).
				WithObjects(tc.objects...).
				// WithStatusSubresource is required for updating status of handled entity.
				WithStatusSubresource(tc.ent).
				Build()
			require.NoError(t, fakeClient.SubResource("status").Update(t.Context(), tc.ent))

			res, err := handleControlPlaneRef(t.Context(), fakeClient, tc.ent)

			updatedEnt := tc.ent.DeepCopyObject().(TEnt)
			require.NoError(t, fakeClient.Get(t.Context(), client.ObjectKeyFromObject(tc.ent), updatedEnt))
			for _, assertion := range tc.updatedEntAssertions {
				ok, msg := assertion(updatedEnt)
				require.True(t, ok, msg)
			}

			if tc.expectError {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.expectErrorContains)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.expectResult, res)
		})
	}
}

func TestGetControlPlaneRef(t *testing.T) {
	testCases := []func(t *testing.T){
		testGetControlPlaneRef(
			"no control plane ref for KongService",
			&configurationv1alpha1.KongService{
				Namespace: "default",
				Name:      "svc-no-cp-ref",
			},
			mo.None[commonv1alpha1.ControlPlaneRef](),
		),
		testGetControlPlaneRef(
			"control plane ref for KongService",
			&configurationv1alpha1.KongService{
				Namespace: "default",
				Name:      "svc-cp-ok",
				Spec: configurationv1alpha1.KongServiceSpec{
					ControlPlaneRef: &commonv1alpha1.ControlPlaneRef{
						Type: configurationv1alpha1.ControlPlaneRefKonnectNamespacedRef,
						KonnectNamespacedRef: &configurationv1alpha1.KonnectNamespacedRef{
							Name: "cp-ok",
						},
					},
				},
			},
			mo.Some(commonv1alpha1.ControlPlaneRef{
				Type: configurationv1alpha1.ControlPlaneRefKonnectNamespacedRef,
				KonnectNamespacedRef: &configurationv1alpha1.KonnectNamespacedRef{
					Name: "cp-ok",
				},
			}),
		),
		testGetControlPlaneRef(
			"no control plane ref for KonnectCloudGatewayDataPlaneGroupConfiguration",
			&konnectv1alpha1.KonnectCloudGatewayDataPlaneGroupConfiguration{
				Namespace: "default",
				Name:      "dp-group-config",
				Spec:      konnectv1alpha1.KonnectCloudGatewayDataPlaneGroupConfigurationSpec{},
			},
			mo.Some(commonv1alpha1.ControlPlaneRef{}),
		),
		testGetControlPlaneRef(
			"control plane ref for KonnectCloudGatewayDataPlaneGroupConfiguration",
			&konnectv1alpha1.KonnectCloudGatewayDataPlaneGroupConfiguration{
				Namespace: "default",
				Name:      "dp-group-config",
				Spec: konnectv1alpha1.KonnectCloudGatewayDataPlaneGroupConfigurationSpec{
					ControlPlaneRef: commonv1alpha1.ControlPlaneRef{
						Type: commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
						KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
							Name: "cp-ok",
						},
					},
				},
			},
			mo.Some(commonv1alpha1.ControlPlaneRef{
				Type: commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
				KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
					Name: "cp-ok",
				},
			}),
		),
	}

	for _, tc := range testCases {
		tc(t)
	}
}

func testGetControlPlaneRef[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](
	name string, obj TEnt, expected mo.Option[commonv1alpha1.ControlPlaneRef],
) func(t *testing.T) {
	return func(t *testing.T) {
		t.Run(name, func(t *testing.T) {
			result := controlplane.GetControlPlaneRef(obj)
			require.Equal(t, expected, result)
		})
	}
}

func TestKongReferenceGrantAllowsCPRef(t *testing.T) {
	testCases := []struct {
		name     string
		krgs     []configurationv1alpha1.KongReferenceGrant
		obj      client.Object
		cpRef    commonv1alpha1.KonnectNamespacedRef
		expected bool
	}{
		{
			name:     "empty KongReferenceGrant list",
			krgs:     []configurationv1alpha1.KongReferenceGrant{},
			obj:      &configurationv1alpha1.KongService{},
			cpRef:    commonv1alpha1.KonnectNamespacedRef{},
			expected: false,
		},
		{
			name: "KongReferenceGrant allows access - matching from and to",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "target-ns",
					Name:      "krg-1",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group),
								Kind:      "KongService",
								Namespace: "source-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha2.SchemeGroupVersion.Group),
								Kind:  "KonnectGatewayControlPlane",
							},
						},
					},
				},
			},
			obj: &configurationv1alpha1.KongService{
				Namespace: "source-ns",
				Name:      "svc-1",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "target-ns",
				Name:      "cp-1",
			},
			expected: true,
		},
		{
			name: "KongReferenceGrant does not allow - from namespace mismatch",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "target-ns",
					Name:      "krg-1",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group),
								Kind:      "KongService",
								Namespace: "wrong-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha2.SchemeGroupVersion.Group),
								Kind:  "KonnectGatewayControlPlane",
							},
						},
					},
				},
			},
			obj: &configurationv1alpha1.KongService{
				Namespace: "source-ns",
				Name:      "svc-1",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "target-ns",
				Name:      "cp-1",
			},
			expected: false,
		},
		{
			name: "KongReferenceGrant does not allow - from kind mismatch",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "target-ns",
					Name:      "krg-1",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group),
								Kind:      "KongRoute",
								Namespace: "source-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha2.SchemeGroupVersion.Group),
								Kind:  "KonnectGatewayControlPlane",
							},
						},
					},
				},
			},
			obj: &configurationv1alpha1.KongService{
				Namespace: "source-ns",
				Name:      "svc-1",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "target-ns",
				Name:      "cp-1",
			},
			expected: false,
		},
		{
			name: "KongReferenceGrant does not allow - from group mismatch",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "target-ns",
					Name:      "krg-1",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     "wrong.group",
								Kind:      "KongService",
								Namespace: "source-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha2.SchemeGroupVersion.Group),
								Kind:  "KonnectGatewayControlPlane",
							},
						},
					},
				},
			},
			obj: &configurationv1alpha1.KongService{
				Namespace: "source-ns",
				Name:      "svc-1",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "target-ns",
				Name:      "cp-1",
			},
			expected: false,
		},
		{
			name: "KongReferenceGrant does not allow - to kind mismatch",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "target-ns",
					Name:      "krg-1",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group),
								Kind:      "KongService",
								Namespace: "source-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha2.SchemeGroupVersion.Group),
								Kind:  "WrongKind",
							},
						},
					},
				},
			},
			obj: &configurationv1alpha1.KongService{
				Namespace: "source-ns",
				Name:      "svc-1",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "target-ns",
				Name:      "cp-1",
			},
			expected: false,
		},
		{
			name: "KongReferenceGrant does not allow - to group mismatch",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "target-ns",
					Name:      "krg-1",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group),
								Kind:      "KongService",
								Namespace: "source-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: "wrong.group",
								Kind:  "KonnectGatewayControlPlane",
							},
						},
					},
				},
			},
			obj: &configurationv1alpha1.KongService{
				Namespace: "source-ns",
				Name:      "svc-1",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "target-ns",
				Name:      "cp-1",
			},
			expected: false,
		},
		{
			name: "KongReferenceGrant with specific name - matching",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "target-ns",
					Name:      "krg-1",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group),
								Kind:      "KongService",
								Namespace: "source-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha2.SchemeGroupVersion.Group),
								Kind:  "KonnectGatewayControlPlane",
								Name:  new(configurationv1alpha1.ObjectName("different-name")),
							},
						},
					},
				},
			},
			obj: &configurationv1alpha1.KongService{
				Namespace: "source-ns",
				Name:      "svc-1",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "target-ns",
				Name:      "different-name",
			},
			expected: true,
		},
		{
			name: "multiple KongReferenceGrants - one allows",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "target-ns",
					Name:      "krg-1",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group),
								Kind:      "KongRoute",
								Namespace: "source-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha2.SchemeGroupVersion.Group),
								Kind:  "KonnectGatewayControlPlane",
							},
						},
					},
				},
				{
					Namespace: "target-ns",
					Name:      "krg-2",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     configurationv1alpha1.Group(configurationv1alpha1.GroupVersion.Group),
								Kind:      "KongService",
								Namespace: "source-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha2.SchemeGroupVersion.Group),
								Kind:  "KonnectGatewayControlPlane",
							},
						},
					},
				},
			},
			obj: &configurationv1alpha1.KongService{
				Namespace: "source-ns",
				Name:      "svc-1",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "target-ns",
				Name:      "cp-1",
			},
			expected: true,
		},
		{
			name: "KonnectGatewayControlPlane -> KonnectAPIAuthConfiguration - allowed",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "auth-ns",
					Name:      "allow-cp-to-auth",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     configurationv1alpha1.Group(konnectv1alpha2.SchemeGroupVersion.Group),
								Kind:      "KonnectGatewayControlPlane",
								Namespace: "cp-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha1.SchemeGroupVersion.Group),
								Kind:  "KonnectAPIAuthConfiguration",
							},
						},
					},
				},
			},
			obj: &konnectv1alpha2.KonnectGatewayControlPlane{
				Namespace: "cp-ns",
				Name:      "my-cp",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "auth-ns",
				Name:      "my-auth",
			},
			expected: true,
		},
		{
			name: "KonnectGatewayControlPlane -> KonnectAPIAuthConfiguration - from group mismatch",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "auth-ns",
					Name:      "allow-cp-to-auth",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     "wrong.group",
								Kind:      "KonnectGatewayControlPlane",
								Namespace: "cp-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha1.SchemeGroupVersion.Group),
								Kind:  "KonnectAPIAuthConfiguration",
							},
						},
					},
				},
			},
			obj: &konnectv1alpha2.KonnectGatewayControlPlane{
				Namespace: "cp-ns",
				Name:      "my-cp",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "auth-ns",
				Name:      "my-auth",
			},
			expected: false,
		},
		{
			name: "KonnectGatewayControlPlane -> KonnectAPIAuthConfiguration - from kind mismatch",
			krgs: []configurationv1alpha1.KongReferenceGrant{
				{
					Namespace: "auth-ns",
					Name:      "allow-cp-to-auth",
					Spec: configurationv1alpha1.KongReferenceGrantSpec{
						From: []configurationv1alpha1.ReferenceGrantFrom{
							{
								Group:     configurationv1alpha1.Group(konnectv1alpha2.SchemeGroupVersion.Group),
								Kind:      "KonnectExtension",
								Namespace: "cp-ns",
							},
						},
						To: []configurationv1alpha1.ReferenceGrantTo{
							{
								Group: configurationv1alpha1.Group(konnectv1alpha1.SchemeGroupVersion.Group),
								Kind:  "KonnectAPIAuthConfiguration",
							},
						},
					},
				},
			},
			obj: &konnectv1alpha2.KonnectGatewayControlPlane{
				Namespace: "cp-ns",
				Name:      "my-cp",
			},
			cpRef: commonv1alpha1.KonnectNamespacedRef{
				Namespace: "auth-ns",
				Name:      "my-auth",
			},
			expected: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Set GVK based on object type
			switch obj := tc.obj.(type) {
			case *configurationv1alpha1.KongService:
				obj.GetObjectKind().SetGroupVersionKind(configurationv1alpha1.GroupVersion.WithKind("KongService"))
			case *konnectv1alpha2.KonnectGatewayControlPlane:
				obj.GetObjectKind().SetGroupVersionKind(konnectv1alpha2.SchemeGroupVersion.WithKind("KonnectGatewayControlPlane"))
			}

			// Determine target GVK
			var toGVK metav1.GroupVersionKind
			switch tc.obj.(type) {
			case *konnectv1alpha2.KonnectGatewayControlPlane:
				toGVK = metav1.GroupVersionKind(konnectv1alpha1.SchemeGroupVersion.WithKind("KonnectAPIAuthConfiguration"))
			default:
				toGVK = metav1.GroupVersionKind(konnectv1alpha2.SchemeGroupVersion.WithKind("KonnectGatewayControlPlane"))
			}

			result := crossnamespace.ReferenceGrantsAllow(
				tc.krgs,
				tc.obj.GetNamespace(),
				tc.cpRef.Name,
				metav1.GroupVersionKind(tc.obj.GetObjectKind().GroupVersionKind()),
				toGVK)

			require.Equal(t, tc.expected, result)
		})
	}
}

func TestEntityHasCrossNamespaceRefs(t *testing.T) {
	const entNamespace = "default"

	kongCert := func(spec configurationv1alpha1.KongCertificateSpec) func() bool {
		return func() bool {
			return entityHasCrossNamespaceRefs(&configurationv1alpha1.KongCertificate{
				Namespace: entNamespace,
				Spec:      spec,
			})
		}
	}
	kongSvc := func(apiSpec configurationv1alpha1.KongServiceAPISpec) func() bool {
		return func() bool {
			return entityHasCrossNamespaceRefs(&configurationv1alpha1.KongService{
				Namespace: entNamespace,
				Spec:      configurationv1alpha1.KongServiceSpec{KongServiceAPISpec: apiSpec},
			})
		}
	}

	tests := []struct {
		name     string
		run      func() bool
		expected bool
	}{
		{
			name:     "KongCertificate without secret refs",
			run:      kongCert(configurationv1alpha1.KongCertificateSpec{}),
			expected: false,
		},
		{
			name: "KongCertificate with same-namespace SecretRef (nil namespace)",
			run: kongCert(configurationv1alpha1.KongCertificateSpec{
				SecretRef: &commonv1alpha1.NamespacedRef{Name: "s"},
			}),
			expected: false,
		},
		{
			name: "KongCertificate with same-namespace SecretRef (explicit namespace)",
			run: kongCert(configurationv1alpha1.KongCertificateSpec{
				SecretRef: &commonv1alpha1.NamespacedRef{Name: "s", Namespace: new(entNamespace)},
			}),
			expected: false,
		},
		{
			name: "KongCertificate with cross-namespace SecretRef",
			run: kongCert(configurationv1alpha1.KongCertificateSpec{
				SecretRef: &commonv1alpha1.NamespacedRef{Name: "s", Namespace: new("other")},
			}),
			expected: true,
		},
		{
			name: "KongCertificate with cross-namespace SecretRefAlt",
			run: kongCert(configurationv1alpha1.KongCertificateSpec{
				SecretRef:    &commonv1alpha1.NamespacedRef{Name: "s"},
				SecretRefAlt: &commonv1alpha1.NamespacedRef{Name: "s-alt", Namespace: new("other")},
			}),
			expected: true,
		},
		{
			name: "KongService with cross-namespace CACertificateRef",
			run: kongSvc(configurationv1alpha1.KongServiceAPISpec{
				CACertificateRefs: []commonv1alpha1.NamespacedRef{
					{Name: "ca", Namespace: new("other")},
				},
			}),
			expected: true,
		},
		{
			name: "KongService with cross-namespace ClientCertificateRef",
			run: kongSvc(configurationv1alpha1.KongServiceAPISpec{
				ClientCertificateRef: &commonv1alpha1.NamespacedRef{Name: "cc", Namespace: new("other")},
			}),
			expected: true,
		},
		{
			name: "KongService with only same-namespace refs",
			run: kongSvc(configurationv1alpha1.KongServiceAPISpec{
				CACertificateRefs:    []commonv1alpha1.NamespacedRef{{Name: "ca"}},
				ClientCertificateRef: &commonv1alpha1.NamespacedRef{Name: "cc", Namespace: new(entNamespace)},
			}),
			expected: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, tc.run())
		})
	}
}
