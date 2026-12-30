package ops

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	sdkkonnecterrs "github.com/Kong/sdk-konnect-go/models/sdkerrors"
	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fakectrlruntimeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	kcfgkonnect "github.com/kong/kong-operator/v2/api/konnect"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/controller/konnect/constraints"
	"github.com/kong/kong-operator/v2/internal/utils/index"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

type createTestCase[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
] struct {
	name                  string
	entity                TEnt
	sdkFunc               func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper
	expectedErrorContains string
	assertions            func(t *testing.T, ent TEnt)
}

func TestCreate(t *testing.T) {
	testCasesForKonnectGatewayControlPlane := []createTestCase[
		konnectv1alpha2.KonnectGatewayControlPlane,
		*konnectv1alpha2.KonnectGatewayControlPlane,
	]{
		{
			name: "BadRequest error is not propagated to the caller but object's status condition is updated",
			entity: &konnectv1alpha2.KonnectGatewayControlPlane{
				Name:      "test-cp",
				Namespace: "test-ns",
				Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
					CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
						Name: "test-cp",
						Labels: map[string]string{
							"label": "very-long-label-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
						},
					},
					Source: new(commonv1alpha1.EntitySourceOrigin),
				},
			},
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				sdk.ControlPlaneSDK.
					EXPECT().
					CreateControlPlane(
						mock.Anything,
						mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
							if req.Name != "test-cp" ||
								req.Labels == nil {
								return false
							}
							// NOTE: do not check the value as we're truncating the label values to
							// prevent them from being rejected by Konnect.
							_, ok := req.Labels["label"]
							return ok
						}),
					).
					Return(
						nil,
						&sdkkonnecterrs.BadRequestError{
							Status: 400,
							Title:  "Invalid Request",
							Detail: "Invalid Parameters",
							InvalidParameters: []sdkkonnectcomp.InvalidParameters{
								{
									InvalidParameterStandard: &sdkkonnectcomp.InvalidParameterStandard{
										Field:  "labels",
										Rule:   sdkkonnectcomp.InvalidRulesIsLabel.ToPointer(),
										Reason: "Label value exceeds maximum of 63 characters",
									},
								},
							},
						},
					).
					Once()
				return sdk
			},
			// No error returned, only object's status condition updated to prevent endless reconciliation
			// that operator cannot recover from (object's manifest needs to be changed).
			assertions: func(t *testing.T, ent *konnectv1alpha2.KonnectGatewayControlPlane) {
				require.Len(t, ent.Status.Conditions, 1)
				assert.Equal(t, metav1.ConditionFalse, ent.Status.Conditions[0].Status)
				assert.EqualValues(t, kcfgkonnect.KonnectEntitiesFailedToCreateReason, ent.Status.Conditions[0].Reason)
				const prefix = "failed to create KonnectGatewayControlPlane test-ns/test-cp: "
				require.True(t, strings.HasPrefix(ent.Status.Conditions[0].Message, prefix),
					"message must keep the operation context: %s", ent.Status.Conditions[0].Message)
				assert.JSONEq(t,
					`{"status":400,"title":"Invalid Request","instance":"","detail":"Invalid Parameters","invalid_parameters":[{"field":"labels","rule":"is_label","reason":"Label value exceeds maximum of 63 characters"}]}`,
					strings.TrimPrefix(ent.Status.Conditions[0].Message, prefix))
			},
		},
		{
			name: "SDKError (data constraint error) is not propagated to the caller but object's status condition is updated",
			entity: &konnectv1alpha2.KonnectGatewayControlPlane{
				Name:      "test-cp",
				Namespace: "test-ns",
				Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
					CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
						Name: "test-cp",
					},
					Source: new(commonv1alpha1.EntitySourceOrigin),
				},
			},
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				sdk.ControlPlaneSDK.
					EXPECT().
					CreateControlPlane(
						mock.Anything,
						mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
							return req.Name == "test-cp"
						}),
					).
					Return(
						nil,
						&sdkkonnecterrs.SDKError{
							Message:    "data constraint error",
							StatusCode: http.StatusBadRequest,
							Body: `{` +
								`"code": 3,` +
								`"message": "validation error",` +
								`"details": [` +
								`  {` +
								`      "@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",` +
								`      "type": "ERROR_TYPE_FIELD",` +
								`      "field": "tags[0]",` +
								`      "messages": [` +
								`        "length must be <= 128, but got 138"` +
								`      ]` +
								`  }` +
								`]` +
								`}`,
						},
					).
					Once()
				return sdk
			},
			// No error returned, only object's status condition updated to prevent endless reconciliation
			// that operator cannot recover from (object's manifest needs to be changed).
			assertions: func(t *testing.T, ent *konnectv1alpha2.KonnectGatewayControlPlane) {
				require.Len(t, ent.Status.Conditions, 1,
					"Expected one condition (Programmed) to be set",
				)
				assert.Equal(t, metav1.ConditionFalse, ent.Status.Conditions[0].Status,
					"Expected Programmed condition to be set to false",
				)
				assert.EqualValues(t, kcfgkonnect.KonnectEntitiesFailedToCreateReason, ent.Status.Conditions[0].Reason,
					"Expected Programmed condition's reason to be set to FailedToCreate",
				)
				assert.Equal(t,
					"data constraint error: Status 400\n"+
						`{"code": 3,"message": "validation error","details": [  {      "@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",      "type": "ERROR_TYPE_FIELD",      "field": "tags[0]",      "messages": [        "length must be <= 128, but got 138"      ]  }]}`,
					ent.Status.Conditions[0].Message,
					"Expected Programmed condition's message to be set to error message returned by Konnect API",
				)
			},
		},
		{
			name: "other types of errors are propagated to the caller and object's status condition is updated",
			entity: &konnectv1alpha2.KonnectGatewayControlPlane{
				Name:      "test-cp",
				Namespace: "test-ns",
				Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
					CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
						Name: "test-cp",
					},
					Source: new(commonv1alpha1.EntitySourceOrigin),
				},
			},
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				sdk.ControlPlaneSDK.
					EXPECT().
					CreateControlPlane(
						mock.Anything,
						mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
							return req.Name == "test-cp"
						}),
					).
					Return(
						nil,
						io.ErrUnexpectedEOF,
					).
					Once()
				return sdk
			},
			expectedErrorContains: "unexpected EOF",
			assertions: func(t *testing.T, ent *konnectv1alpha2.KonnectGatewayControlPlane) {
				require.Len(t, ent.Status.Conditions, 1,
					"Expected one condition (Programmed) to be set",
				)
				assert.Equal(t, metav1.ConditionFalse, ent.Status.Conditions[0].Status,
					"Expected Programmed condition to be set to false",
				)
				assert.EqualValues(t, kcfgkonnect.KonnectEntitiesFailedToCreateReason, ent.Status.Conditions[0].Reason,
					"Expected Programmed condition's reason to be set to FailedToCreate",
				)
				assert.Equal(t,
					"failed to create KonnectGatewayControlPlane test-ns/test-cp: unexpected EOF",
					ent.Status.Conditions[0].Message,
					"Expected Programmed condition's message to be set to error message returned by Konnect API",
				)
			},
		},
	}

	testCreate(t, testCasesForKonnectGatewayControlPlane)

	// Event Gateway policy APIs report a name conflict as a 400 Bad Request
	// ("name: must be unique") instead of a 409 Conflict. It must be handled
	// like a 409: the entity is looked up by the Kubernetes UID label.
	nameMustBeUniqueErr := &sdkkonnecterrs.BadRequestError{
		Status: 400,
		Title:  "Bad Request",
		Detail: "Bad Request: name: must be unique",
		InvalidParameters: []sdkkonnectcomp.InvalidParameters{
			{
				InvalidParameterStandard: &sdkkonnectcomp.InvalidParameterStandard{
					Field:  "name",
					Reason: "must be unique",
				},
			},
		},
	}
	listProducePolicies := func(sdk *sdkmocks.MockSDKWrapper, policies ...sdkkonnectcomp.EventGatewayPolicy) {
		sdk.EventGatewayVirtualClusterProducePoliciesSDK.
			EXPECT().
			ListEventGatewayVirtualClusterProducePolicies(mock.Anything, sdkkonnectops.ListEventGatewayVirtualClusterProducePoliciesRequest{
				GatewayID:        "gateway-1",
				VirtualClusterID: "virtual-cluster-1",
			}).
			Return(&sdkkonnectops.ListEventGatewayVirtualClusterProducePoliciesResponse{
				ListProducePoliciesResponse: policies,
			}, nil).
			Once()
	}
	testCasesForEventGatewayVirtualClusterProducePolicy := []createTestCase[
		configurationv1alpha1.EventGatewayVirtualClusterProducePolicy,
		*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy,
	]{
		{
			name:   "name conflict (400) recovers the object's own policy by the Kubernetes UID label",
			entity: testEventGatewayVirtualClusterProducePolicy(),
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				sdk.EventGatewayVirtualClusterProducePoliciesSDK.
					EXPECT().
					CreateEventGatewayVirtualClusterProducePolicy(mock.Anything, mock.Anything).
					Return(nil, nameMustBeUniqueErr).
					Once()
				listProducePolicies(sdk, sdkkonnectcomp.EventGatewayPolicy{
					ID:     "produce-policy-1",
					Name:   new("add-header-1"),
					Labels: map[string]string{KubernetesUIDLabelKey: "produce-policy-uid"},
				})
				return sdk
			},
			assertions: func(t *testing.T, ent *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy) {
				assert.Equal(t, "produce-policy-1", ent.GetKonnectID())
				require.Len(t, ent.Status.Conditions, 1)
				assert.Equal(t, metav1.ConditionTrue, ent.Status.Conditions[0].Status)
			},
		},
		{
			name:   "name conflict (400) does not take over a same-named policy owned by another object",
			entity: testEventGatewayVirtualClusterProducePolicy(),
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				sdk.EventGatewayVirtualClusterProducePoliciesSDK.
					EXPECT().
					CreateEventGatewayVirtualClusterProducePolicy(mock.Anything, mock.Anything).
					Return(nil, nameMustBeUniqueErr).
					Once()
				listProducePolicies(sdk, sdkkonnectcomp.EventGatewayPolicy{
					ID:     "owned-by-other-object",
					Name:   new("add-header-1"),
					Labels: map[string]string{KubernetesUIDLabelKey: "other-uid"},
				})
				return sdk
			},
			// As with any 4xx, the error is reported in the status condition only.
			assertions: func(t *testing.T, ent *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy) {
				assert.Empty(t, ent.GetKonnectID())
				require.Len(t, ent.Status.Conditions, 1)
				assert.Equal(t, metav1.ConditionFalse, ent.Status.Conditions[0].Status)
				assert.EqualValues(t, kcfgkonnect.KonnectEntitiesFailedToCreateReason, ent.Status.Conditions[0].Reason)
				assert.Contains(t, ent.Status.Conditions[0].Message, "must be unique")
			},
		},
	}

	testCreate(t, testCasesForEventGatewayVirtualClusterProducePolicy)
}

func TestUpdateAIGatewayConsumerCredential_NoopsBecauseImmutable(t *testing.T) {
	t.Parallel()

	credential := &aiconfigurationv1alpha1.AIGatewayConsumerCredential{
		Name:       "test-credential",
		Namespace:  "test-ns",
		Generation: 2,
		Status: aiconfigurationv1alpha1.AIGatewayConsumerCredentialStatus{
			KonnectEntityStatus: konnectv1alpha2.KonnectEntityStatus{
				ID: "credential-id",
			},
		},
	}

	fakeClient := fakectrlruntimeclient.
		NewClientBuilder().
		WithScheme(scheme.Get()).
		Build()
	sdk := sdkmocks.NewMockSDKWrapperWithT(t)

	_, _, err := Update(t.Context(), sdk, 0, fakeClient, &metricsmocks.MockRecorder{}, credential, nil)
	require.NoError(t, err)

	require.Len(t, credential.Status.Conditions, 1)
	assert.Equal(t, konnectv1alpha1.KonnectEntityProgrammedConditionType, credential.Status.Conditions[0].Type)
	assert.Equal(t, metav1.ConditionTrue, credential.Status.Conditions[0].Status)
	assert.Equal(t, credential.Generation, credential.Status.Conditions[0].ObservedGeneration)
}

func testCreate[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](t *testing.T, testcases []createTestCase[T, TEnt],
) {
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			fakeClient := withEventGatewayIndexes(fakectrlruntimeclient.
				NewClientBuilder().
				WithScheme(scheme.Get())).
				Build()

			sdk := sdkmocks.NewMockSDKWrapperWithT(t)
			if tc.sdkFunc != nil {
				sdk = tc.sdkFunc(t, sdk)
			}

			_, err := Create(t.Context(), sdk, fakeClient, &metricsmocks.MockRecorder{}, tc.entity)
			if tc.expectedErrorContains != "" {
				require.ErrorContains(t, err, tc.expectedErrorContains)
			} else {
				require.NoError(t, err)
			}

			if tc.assertions != nil {
				tc.assertions(t, tc.entity)
			}
		})
	}
}

type deleteTestCase[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
] struct {
	name          string
	entity        TEnt
	sdkFunc       func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper
	expectedError string
}

func TestDelete(t *testing.T) {
	testCasesForKonnectGatewayControlPlane := []deleteTestCase[
		konnectv1alpha2.KonnectGatewayControlPlane,
		*konnectv1alpha2.KonnectGatewayControlPlane,
	]{
		{
			name: "no Konnect ID and entity not found in Konnect - delete is not called",
			entity: &konnectv1alpha2.KonnectGatewayControlPlane{
				Name:      "test-cp",
				Namespace: "test-ns",
			},
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				// With no Konnect ID in the status, Delete probes Konnect by UID to
				// recover a possibly-orphaned entity. There's no matching entity, so
				// nothing is deleted (DeleteControlPlane is never expected).
				sdk.ControlPlaneSDK.EXPECT().
					ListControlPlanes(mock.Anything, mock.Anything).
					Return(&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{},
						},
					}, nil)
				return sdk
			},
		},
		{
			name: "no Konnect ID and Programmed=False status condition - delete is not called",
			entity: &konnectv1alpha2.KonnectGatewayControlPlane{
				Name:      "test-cp",
				Namespace: "test-ns",
				Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
					CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
						Name: "test-cp",
					},
					Source: new(commonv1alpha1.EntitySourceOrigin),
				},
				Status: konnectv1alpha2.KonnectGatewayControlPlaneStatus{
					Conditions: []metav1.Condition{
						{
							Type:   konnectv1alpha1.KonnectEntityProgrammedConditionType,
							Status: metav1.ConditionFalse,
						},
					},
				},
			},
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				// Same as above: the probe finds no matching Konnect entity.
				sdk.ControlPlaneSDK.EXPECT().
					ListControlPlanes(mock.Anything, mock.Anything).
					Return(&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{},
						},
					}, nil)
				return sdk
			},
		},
		{
			name: "no Konnect ID but entity found in Konnect by UID - delete recovers ID and deletes it",
			entity: &konnectv1alpha2.KonnectGatewayControlPlane{
				Name:      "test-cp",
				Namespace: "test-ns",
				Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
					CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
						Name: "test-cp",
					},
					Source: new(commonv1alpha1.EntitySourceOrigin),
				},
			},
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				// The Konnect ID was never persisted to the status (e.g. status update
				// failed after creation). Delete probes Konnect by UID, recovers the ID
				// and deletes the entity so it is not orphaned.
				sdk.ControlPlaneSDK.EXPECT().
					ListControlPlanes(mock.Anything, mock.Anything).
					Return(&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "recovered-12345",
								},
							},
						},
					}, nil)
				sdk.ControlPlaneSDK.EXPECT().
					DeleteControlPlane(mock.Anything, "recovered-12345").
					Return(&sdkkonnectops.DeleteControlPlaneResponse{}, nil).
					Once()
				return sdk
			},
		},
		{
			name: "no Konnect ID in status, UID probe returns the ID wrapped in a group-membership error but delete proceeds with that ID",
			entity: &konnectv1alpha2.KonnectGatewayControlPlane{
				Name:      "test-cp-group",
				Namespace: "test-ns",
				Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
					CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
						Name:        "test-cp-group",
						ClusterType: sdkkonnectcomp.CreateControlPlaneRequestClusterTypeClusterTypeControlPlaneGroup.ToPointer(),
					},
					// The group references a member that does not exist in the cluster,
					// so resolving group membership during the UID lookup fails.
					Members: []corev1.LocalObjectReference{{Name: "missing-member"}},
					Source:  new(commonv1alpha1.EntitySourceOrigin),
				},
			},
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				// The probe finds the control plane by UID and returns its ID, but
				// setting group membership fails (the member is missing). Deletion must
				// still proceed using the recovered ID rather than getting stuck.
				sdk.ControlPlaneSDK.EXPECT().
					ListControlPlanes(mock.Anything, mock.Anything).
					Return(&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "recovered-group-12345",
								},
							},
						},
					}, nil)
				sdk.ControlPlaneSDK.EXPECT().
					DeleteControlPlane(mock.Anything, "recovered-group-12345").
					Return(&sdkkonnectops.DeleteControlPlaneResponse{}, nil).
					Once()
				return sdk
			},
		},
		{
			name: "Konnect ID and Programmed=True status condition",
			entity: &konnectv1alpha2.KonnectGatewayControlPlane{
				Name:      "test-cp",
				Namespace: "test-ns",
				Spec: konnectv1alpha2.KonnectGatewayControlPlaneSpec{
					CreateControlPlaneRequest: &sdkkonnectcomp.CreateControlPlaneRequest{
						Name: "test-cp",
					},
					Source: new(commonv1alpha1.EntitySourceOrigin),
				},
				Status: konnectv1alpha2.KonnectGatewayControlPlaneStatus{
					Conditions: []metav1.Condition{
						{
							Type:   konnectv1alpha1.KonnectEntityProgrammedConditionType,
							Status: metav1.ConditionTrue,
						},
					},
					KonnectEntityStatus: konnectv1alpha2.KonnectEntityStatus{
						ID: "12345",
					},
				},
			},
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				sdk.ControlPlaneSDK.
					EXPECT().
					DeleteControlPlane(mock.Anything, "12345").
					Return(
						&sdkkonnectops.DeleteControlPlaneResponse{},
						nil,
					).
					Once()
				return sdk
			},
		},
	}

	testDelete(t, testCasesForKonnectGatewayControlPlane)

	testCasesForKongService := []deleteTestCase[
		configurationv1alpha1.KongService,
		*configurationv1alpha1.KongService,
	]{
		{
			// For example a KongService whose controlPlaneRef points at a Control
			// Plane Group: the ref is rejected, so the ControlPlane ID is never set
			// and the entity can't exist in Konnect.
			name: "no Konnect ID, no ControlPlane ID and rejected ControlPlaneRef - Konnect is not called",
			entity: &configurationv1alpha1.KongService{
				Name:      "test-svc",
				Namespace: "test-ns",
				Status: configurationv1alpha1.KongServiceStatus{
					Conditions: []metav1.Condition{
						{
							Type:   konnectv1alpha1.ControlPlaneRefValidConditionType,
							Status: metav1.ConditionFalse,
							Reason: konnectv1alpha1.ControlPlaneRefReasonInvalid,
						},
					},
				},
			},
		},
		{
			// A KongService whose referenced ControlPlane was never programmed (for
			// example its creation in Konnect keeps failing): the ControlPlane ID is
			// never set, so the entity can't exist in Konnect either.
			name: "no Konnect ID, no ControlPlane ID and ControlPlaneRef not programmed - Konnect is not called",
			entity: &configurationv1alpha1.KongService{
				Name:      "test-svc",
				Namespace: "test-ns",
				Status: configurationv1alpha1.KongServiceStatus{
					Conditions: []metav1.Condition{
						{
							Type:   konnectv1alpha1.ControlPlaneRefValidConditionType,
							Status: metav1.ConditionFalse,
							Reason: konnectv1alpha1.ControlPlaneRefReasonNotProgrammed,
						},
					},
				},
			},
		},
		{
			// An empty ControlPlane ID alone proves nothing (a KongRoute gets its
			// ControlPlane ID from its KongService after the last status patch), so
			// without a rejected ControlPlaneRef the UID probe still runs.
			name: "no Konnect ID and no ControlPlane ID but ControlPlaneRef not rejected - Konnect is probed by UID",
			entity: &configurationv1alpha1.KongService{
				Name:      "test-svc",
				Namespace: "test-ns",
			},
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				sdk.ServicesSDK.EXPECT().
					ListService(mock.Anything, mock.Anything).
					Return(&sdkkonnectops.ListServiceResponse{
						Object: &sdkkonnectops.ListServiceResponseBody{
							Data: []sdkkonnectcomp.Service{},
						},
					}, nil)
				return sdk
			},
		},
		{
			name: "no Konnect ID but ControlPlane ID set - Konnect is probed by UID",
			entity: &configurationv1alpha1.KongService{
				Name:      "test-svc",
				Namespace: "test-ns",
				Status: configurationv1alpha1.KongServiceStatus{
					Konnect: &konnectv1alpha2.KonnectEntityStatusWithControlPlaneAndCertificateAndCACertificatesRefs{
						ControlPlaneID: "cp-id",
					},
				},
			},
			sdkFunc: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper) *sdkmocks.MockSDKWrapper {
				sdk.ServicesSDK.EXPECT().
					ListService(mock.Anything, mock.Anything).
					Return(&sdkkonnectops.ListServiceResponse{
						Object: &sdkkonnectops.ListServiceResponseBody{
							Data: []sdkkonnectcomp.Service{},
						},
					}, nil)
				return sdk
			},
		},
	}

	testDelete(t, testCasesForKongService)
}

func testDelete[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](t *testing.T, testcases []deleteTestCase[T, TEnt],
) {
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			fakeClient := withEventGatewayIndexes(fakectrlruntimeclient.
				NewClientBuilder().
				WithScheme(scheme.Get())).
				Build()

			sdk := sdkmocks.NewMockSDKWrapperWithT(t)
			if tc.sdkFunc != nil {
				sdk = tc.sdkFunc(t, sdk)
			}

			err := Delete(t.Context(), sdk, fakeClient, &metricsmocks.MockRecorder{}, tc.entity)
			if tc.expectedError != "" {
				require.ErrorContains(t, err, tc.expectedError)
				return
			}

			require.NoError(t, err)
		})
	}
}

func TestClearInstanceFromError(t *testing.T) {
	t.Parallel()

	const trace = "kong:trace:1234"

	testCases := []struct {
		name  string
		err   error
		check func(t *testing.T, cleared error)
	}{
		{
			name: "BadRequestError",
			err:  &sdkkonnecterrs.BadRequestError{Status: 400, Instance: trace},
			check: func(t *testing.T, cleared error) {
				e, ok := errors.AsType[*sdkkonnecterrs.BadRequestError](cleared)
				require.True(t, ok)
				assert.Empty(t, e.Instance)
			},
		},
		{
			name: "InternalError (500)",
			err:  &sdkkonnecterrs.InternalError{Status: 500, Instance: trace},
			check: func(t *testing.T, cleared error) {
				e, ok := errors.AsType[*sdkkonnecterrs.InternalError](cleared)
				require.True(t, ok)
				assert.Empty(t, e.Instance)
			},
		},
		{
			name: "InternalServerError",
			err:  &sdkkonnecterrs.InternalServerError{Status: 500, Instance: trace},
			check: func(t *testing.T, cleared error) {
				e, ok := errors.AsType[*sdkkonnecterrs.InternalServerError](cleared)
				require.True(t, ok)
				assert.Empty(t, e.Instance)
			},
		},
		{
			name: "ServiceUnavailable",
			err:  &sdkkonnecterrs.ServiceUnavailable{Status: 503, Instance: trace},
			check: func(t *testing.T, cleared error) {
				e, ok := errors.AsType[*sdkkonnecterrs.ServiceUnavailable](cleared)
				require.True(t, ok)
				assert.Empty(t, e.Instance)
			},
		},
		{
			name: "NotAvailableError",
			err:  &sdkkonnecterrs.NotAvailableError{Status: 503, Instance: trace},
			check: func(t *testing.T, cleared error) {
				e, ok := errors.AsType[*sdkkonnecterrs.NotAvailableError](cleared)
				require.True(t, ok)
				assert.Empty(t, e.Instance)
			},
		},
		{
			name: "wrapped InternalError",
			err:  fmt.Errorf("update failed: %w", &sdkkonnecterrs.InternalError{Status: 500, Instance: trace}),
			check: func(t *testing.T, cleared error) {
				e, ok := errors.AsType[*sdkkonnecterrs.InternalError](cleared)
				require.True(t, ok)
				assert.Empty(t, e.Instance)
				assert.NotContains(t, cleared.Error(), trace)
				assert.Contains(t, cleared.Error(), "update failed: ")
			},
		},
		{
			name: "unrelated error is returned as is",
			err:  assert.AnError,
			check: func(t *testing.T, cleared error) {
				assert.Equal(t, assert.AnError, cleared)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cleared := ClearInstanceFromError(tc.err)
			assert.NotContains(t, cleared.Error(), trace)
			tc.check(t, cleared)
		})
	}
}

func TestClearInstanceFromErrorKeepsOriginal5xx(t *testing.T) {
	t.Parallel()

	const trace = "kong:trace:1234"

	original := &sdkkonnecterrs.InternalError{Status: 500, Instance: trace}
	wrapped := fmt.Errorf("update failed: %w", original)

	cleared := ClearInstanceFromError(wrapped)
	assert.NotContains(t, cleared.Error(), trace)
	assert.Equal(t, trace, original.Instance, "original error must keep the trace ID for logs")
	assert.Contains(t, wrapped.Error(), trace)
}

// The log line of a failed operation has the trace ID of the response in its error,
// so a user can give it to support. The error that the function gets does not change.
func TestLogOpCompleteHasTheTraceIDInTheError(t *testing.T) {
	t.Parallel()

	header := http.Header{"X-Trace-Id": []string{"0123abcd"}}
	tests := []struct {
		name string
		err  error
		// text is in the error itself, so the log line has it as well.
		text string
	}{
		{
			name: "trace ID only in the response header",
			err: &sdkkonnecterrs.SDKError{
				Message: "API error occurred", StatusCode: http.StatusForbidden, Body: `{"message":"no access"}`,
				RawResponse: &http.Response{Header: header},
			},
			text: "no access",
		},
		{
			name: "trace ID in the response header and in the instance of the error",
			err: &sdkkonnecterrs.ResponseValidationError{
				Message:     "response did not match the declared error schema",
				RawResponse: &http.Response{Header: header},
				Cause: &sdkkonnecterrs.ForbiddenError{
					Title: "Forbidden", Instance: "kong:trace:1234567890", Detail: "no access",
				},
			},
			text: "kong:trace:1234567890",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			before := tc.err.Error()

			var out strings.Builder
			logger := funcr.New(func(_, args string) { out.WriteString(args) }, funcr.Options{})
			ctx := ctrllog.IntoContext(t.Context(), logger)

			logOpComplete(ctx, time.Now(), CreateOp, &configurationv1alpha1.KongService{}, tc.err)

			assert.Contains(t, out.String(), "operation in Konnect API failed")
			assert.Contains(t, out.String(), tc.text)
			assert.Contains(t, out.String(), "(trace ID: 0123abcd)")
			// The suffix is only in the log. The error that the function got keeps its text,
			// as the operator returns it and writes it to the condition.
			assert.Equal(t, before, tc.err.Error())
			assert.NotContains(t, tc.err.Error(), "(trace ID:")
		})
	}
}

// A rate limit error must give the same message on every attempt. A status update that
// changes the message starts a new reconcile, so the operator retries without waiting
// for Retry-After.
func TestClearInstanceFromErrorRateLimit(t *testing.T) {
	t.Parallel()

	retryAfterHeader := func(seconds string) http.Header {
		return http.Header{"Retry-After": []string{seconds}}
	}

	tests := []struct {
		name           string
		first          error
		second         error
		wantRetryAfter time.Duration
	}{
		{
			name: "generic 429 with a body that changes",
			first: &sdkkonnecterrs.SDKError{
				Message: "API error occurred", StatusCode: http.StatusTooManyRequests, RawResponse: &http.Response{Header: retryAfterHeader("12")},
				Body: `{"code":8,"message":"rate limit exceeded","details":[{"retry_delay":"11.788193s"}]}`,
			},
			second: &sdkkonnecterrs.SDKError{
				Message: "API error occurred", StatusCode: http.StatusTooManyRequests, RawResponse: &http.Response{Header: retryAfterHeader("12")},
				Body: `{"code":8,"message":"rate limit exceeded","details":[{"retry_delay":"2.988296s"}]}`,
			},
		},
		{
			name: "generic 429 with a trace ID in the body",
			first: &sdkkonnecterrs.SDKError{
				Message: "API error occurred", StatusCode: http.StatusTooManyRequests, RawResponse: &http.Response{Header: retryAfterHeader("12")},
				Body: `{"status":429,"instance":"kong:trace:aaa","detail":"Slow down [org-1]"}`,
			},
			second: &sdkkonnecterrs.SDKError{
				Message: "API error occurred", StatusCode: http.StatusTooManyRequests, RawResponse: &http.Response{Header: retryAfterHeader("12")},
				Body: `{"status":429,"instance":"kong:trace:bbb","detail":"Slow down [org-2]"}`,
			},
		},
		{
			name: "generic 429 with a body that is not JSON",
			first: &sdkkonnecterrs.SDKError{
				Message: "API error occurred", StatusCode: http.StatusTooManyRequests, RawResponse: &http.Response{Header: retryAfterHeader("12")},
				Body: "retry in 11 s",
			},
			second: &sdkkonnecterrs.SDKError{
				Message: "API error occurred", StatusCode: http.StatusTooManyRequests, RawResponse: &http.Response{Header: retryAfterHeader("12")},
				Body: "retry in 2 s",
			},
		},
		{
			name: "RateLimited",
			first: &sdkkonnecterrs.RateLimited{
				Status: new(int64(429)), Title: new("Too Many Requests"),
				Instance: new("kong:trace:aaa"), Detail: new("Slow down [org-1]"),
			},
			second: &sdkkonnecterrs.RateLimited{
				Status: new(int64(429)), Title: new("Too Many Requests"),
				Instance: new("kong:trace:bbb"), Detail: new("Slow down [org-2]"),
			},
			wantRetryAfter: DefaultRateLimitRetryAfter,
		},
		{
			name: "TooManyRequestsError",
			first: &sdkkonnecterrs.TooManyRequestsError{
				Status: 429, Title: "Too Many Requests",
				Instance: "kong:trace:aaa", Detail: "Slow down [org-1]",
			},
			second: &sdkkonnecterrs.TooManyRequestsError{
				Status: 429, Title: "Too Many Requests",
				Instance: "kong:trace:bbb", Detail: "Slow down [org-2]",
			},
			wantRetryAfter: DefaultRateLimitRetryAfter,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			original := tc.first.Error()

			cleared := ClearInstanceFromError(fmt.Errorf("create failed: %w", tc.first))
			assert.Equal(t, cleared.Error(), ClearInstanceFromError(fmt.Errorf("create failed: %w", tc.second)).Error())
			assert.Contains(t, cleared.Error(), "create failed: ")
			assert.Contains(t, cleared.Error(), "429")
			assert.NotContains(t, cleared.Error(), "kong:trace")
			assert.Equal(t, original, tc.first.Error(), "the original error must keep its values for the logs")

			// The cleared error is still a rate limit error, with its Retry-After wait.
			// The delete path returns it to the reconciler.
			assert.True(t, ErrorIsRateLimited(cleared))
			retryAfter, ok := GetRetryAfterFromRateLimitError(cleared)
			assert.True(t, ok)
			if tc.wantRetryAfter == 0 {
				assert.Equal(t, 12*time.Second, retryAfter)
			} else {
				assert.Equal(t, tc.wantRetryAfter, retryAfter)
			}
		})
	}
}

// Every typed SDK error that carries a trace ID must give the same message on each attempt.
// A message that changes starts a new reconcile at once.
func TestClearInstanceFromErrorTypedErrorsWithTraceID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		new  func(instance string) error
	}{
		{"UnauthorizedError", func(i string) error {
			return &sdkkonnecterrs.UnauthorizedError{Title: "Unauthorized", Instance: i, Detail: "Invalid token"}
		}},
		{"ForbiddenError", func(i string) error {
			return &sdkkonnecterrs.ForbiddenError{Title: "Forbidden", Instance: i, Detail: "No access"}
		}},
		{"GoneError", func(i string) error {
			return &sdkkonnecterrs.GoneError{Title: "Gone", Instance: i, Detail: "Removed"}
		}},
		{"PreconditionFailed", func(i string) error {
			title, detail := "Precondition Failed", "Etag differs"
			return &sdkkonnecterrs.PreconditionFailed{Title: &title, Instance: &i, Detail: &detail}
		}},
		{"UnsupportedMediaTypeError", func(i string) error {
			return &sdkkonnecterrs.UnsupportedMediaTypeError{Title: "Unsupported Media Type", Instance: i, Detail: "Not JSON"}
		}},
		{"NotImplementedError", func(i string) error {
			return &sdkkonnecterrs.NotImplementedError{Title: "Not Implemented", Instance: i, Detail: "Not yet"}
		}},
		{"APISlugConflict", func(i string) error {
			return &sdkkonnecterrs.APISlugConflict{Title: "Conflict", Instance: i}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			original := tc.new("kong:trace:aaa")
			originalMessage := original.Error()

			cleared := ClearInstanceFromError(fmt.Errorf("update failed: %w", original))
			assert.Contains(t, cleared.Error(), "update failed: ")
			assert.NotContains(t, cleared.Error(), "kong:trace")
			assert.Equal(t, cleared.Error(), ClearInstanceFromError(fmt.Errorf("update failed: %w", tc.new("kong:trace:bbb"))).Error())
			assert.Equal(t, originalMessage, original.Error(), "the original error must keep the trace ID for the logs")
		})
	}
}

func TestClearInstanceFromErrorSDKError(t *testing.T) {
	t.Parallel()

	const body = `{"message":"An unexpected error occurred","request_id":"abc123"}`

	t.Run("5xx body is dropped from a copy", func(t *testing.T) {
		t.Parallel()
		original := &sdkkonnecterrs.SDKError{Message: "unknown content-type received", StatusCode: 502, Body: body}

		cleared := ClearInstanceFromError(original)
		assert.NotContains(t, cleared.Error(), "abc123")
		assert.Contains(t, cleared.Error(), "Status 502")
		assert.JSONEq(t, body, original.Body, "original error must keep the body for logs")
	})

	t.Run("4xx body keeps details without per-request IDs", func(t *testing.T) {
		t.Parallel()
		const problem = `{"status":404,"title":"Not Found","instance":"konnect:trace:eff7b05399903925fcf0608cc4e57bb8","detail":"gateway not found"}`
		original := &sdkkonnecterrs.SDKError{Message: "API error occurred", StatusCode: 404, Body: problem}

		cleared := ClearInstanceFromError(fmt.Errorf("create failed: %w", original))
		assert.Contains(t, cleared.Error(), "create failed: ")
		assert.NotContains(t, cleared.Error(), "eff7b05399903925fcf0608cc4e57bb8")
		assert.Contains(t, cleared.Error(), "Status 404")
		assert.Contains(t, cleared.Error(), "gateway not found")
		assert.JSONEq(t, problem, original.Body, "original error must keep the body for logs")
	})

	t.Run("4xx with different per-request IDs gives the same message", func(t *testing.T) {
		t.Parallel()
		first := &sdkkonnecterrs.SDKError{Message: "bad", StatusCode: 422, Body: body}
		second := &sdkkonnecterrs.SDKError{Message: "bad", StatusCode: 422, Body: `{"message":"An unexpected error occurred","request_id":"def456"}`}

		assert.Equal(t, ClearInstanceFromError(first).Error(), ClearInstanceFromError(second).Error())
	})

	t.Run("4xx body that is not JSON is kept", func(t *testing.T) {
		t.Parallel()
		original := &sdkkonnecterrs.SDKError{Message: "bad", StatusCode: 400, Body: "plain text"}

		assert.Equal(t, original.Error(), ClearInstanceFromError(original).Error())
	})

	t.Run("4xx body keeps HTML characters", func(t *testing.T) {
		t.Parallel()
		original := &sdkkonnecterrs.SDKError{
			Message:    "bad",
			StatusCode: 400,
			Body:       `{"detail":"invalid character '<' in a & b > c","instance":"konnect:trace:abc"}`,
		}

		cleared := ClearInstanceFromError(original)
		assert.Contains(t, cleared.Error(), `invalid character '<' in a & b > c`)
		assert.NotContains(t, cleared.Error(), "konnect:trace:abc")
	})

	t.Run("multi-error wrapper drops wrapper text", func(t *testing.T) {
		t.Parallel()
		conflict := &sdkkonnecterrs.SDKError{Message: "conflict", StatusCode: 409}
		other := &sdkkonnecterrs.SDKError{Message: "forbidden", StatusCode: 403, Body: `{"instance":"konnect:trace:abc"}`}
		err := fmt.Errorf("failed: %w, %w", conflict, other)

		cleared := ClearInstanceFromError(err)
		assert.NotContains(t, cleared.Error(), "failed: ")
		assert.NotContains(t, cleared.Error(), "konnect:trace:abc")
	})
}

// withEventGatewayIndexes registers the indexes the checks of the Event
// Gateway entities list by.
func withEventGatewayIndexes(b *fakectrlruntimeclient.ClientBuilder) *fakectrlruntimeclient.ClientBuilder {
	for _, opt := range slices.Concat(index.OptionsForEventGatewayVirtualClusterKonnectIDs(), index.OptionsForEventGatewayKonnectGatewayIDs(), index.OptionsForEventGatewayListenerKonnectIDs(),
		index.OptionsForEventGatewayListener()) {
		b = b.WithIndex(opt.Object, opt.Field, opt.ExtractValueFn)
	}
	return b
}
