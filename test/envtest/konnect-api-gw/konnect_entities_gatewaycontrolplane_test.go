package konnectapigw

import (
	"context"
	"errors"
	"net/url"
	"testing"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	sdkkonnecterrs "github.com/Kong/sdk-konnect-go/models/sdkerrors"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/controller/konnect"
	"github.com/kong/kong-operator/v2/controller/konnect/ops"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/consts"
	"github.com/kong/kong-operator/v2/test/helpers/deploy"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

var konnectGatewayControlPlaneTestCases = []konnectEntityReconcilerTestCase{
	{
		name:    "should create control plane successfully",
		enabled: true,
		objectOps: func(ctx context.Context, t *testing.T, cl client.Client, ns *corev1.Namespace) {
			auth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
			deploy.KonnectGatewayControlPlane(t, ctx, cl, auth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-1"
					cp.SetKonnectName("cp-1")
					cp.SetKonnectDescription(new("test control plane 1"))
				},
			)
		},
		mockExpectations: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper, cl client.Client, ns *corev1.Namespace) {
			sdk.ControlPlaneSDK.EXPECT().
				CreateControlPlane(
					mock.Anything,
					mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
						return req.Name == "cp-1" &&
							req.Description != nil && *req.Description == "test control plane 1"
					}),
				).
				Return(
					&sdkkonnectops.CreateControlPlaneResponse{
						ControlPlane: &sdkkonnectcomp.ControlPlane{
							ID: "12345",
						},
					},
					nil,
				)

			sdk.ControlPlaneSDK.EXPECT().
				ListControlPlanes(
					mock.Anything,
					mock.MatchedBy(func(r sdkkonnectops.ListControlPlanesRequest) bool {
						return *r.Filter.ID.Eq == "12345"
					}),
				).
				Return(
					&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "12345",
									Config: sdkkonnectcomp.ControlPlaneConfig{
										ControlPlaneEndpoint: "https://control-plane-endpoint",
										TelemetryEndpoint:    "https://telemetry-endpoint",
									},
								},
							},
						},
					},
					nil,
				)
		},
		eventuallyPredicate: func(ctx context.Context, t *assert.CollectT, cl client.Client, ns *corev1.Namespace) {
			cp := &konnectv1alpha2.KonnectGatewayControlPlane{}
			require.NoError(t,
				cl.Get(ctx,
					k8stypes.NamespacedName{
						Namespace: ns.Name,
						Name:      "cp-1",
					},
					cp,
				),
			)

			assert.Equal(t, "12345", cp.Status.ID)
			assert.True(t, envtest.ConditionsContainProgrammedTrue(cp.Status.Conditions),
				"Programmed condition should be set and it status should be true",
			)
			assert.True(t, controllerutil.ContainsFinalizer(cp, konnect.KonnectCleanupFinalizer),
				"Finalizer should be set on control plane group",
			)
			require.NotNil(t, cp.Status.Endpoints)
			assert.Equal(t, "https://control-plane-endpoint", cp.Status.Endpoints.ControlPlaneEndpoint)
			assert.Equal(t, "https://telemetry-endpoint", cp.Status.Endpoints.TelemetryEndpoint)
		},
	},
	{
		name:    "should create control plane group and control plane as member successfully",
		enabled: true,
		objectOps: func(ctx context.Context, t *testing.T, cl client.Client, ns *corev1.Namespace) {
			auth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
			deploy.KonnectGatewayControlPlane(t, ctx, cl, auth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-groupmember-1"
					cp.SetKonnectName("cp-groupmember-1")
				},
			)
			deploy.KonnectGatewayControlPlane(t, ctx, cl, auth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-2"
					cp.SetKonnectName("cp-2")
					cp.SetKonnectClusterType(new(sdkkonnectcomp.CreateControlPlaneRequestClusterTypeClusterTypeControlPlaneGroup))
					cp.Spec.Members = []corev1.LocalObjectReference{
						{
							Name: "cp-groupmember-1",
						},
					}
				},
			)
		},
		mockExpectations: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper, cl client.Client, ns *corev1.Namespace) {
			sdk.ControlPlaneSDK.EXPECT().
				CreateControlPlane(
					mock.Anything,
					mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
						return req.Name == "cp-groupmember-1"
					}),
				).
				Return(
					&sdkkonnectops.CreateControlPlaneResponse{
						ControlPlane: &sdkkonnectcomp.ControlPlane{
							ID: "12345",
						},
					},
					nil)
			sdk.ControlPlaneSDK.EXPECT().
				CreateControlPlane(
					mock.Anything,
					mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
						return req.Name == "cp-2" &&
							req.ClusterType != nil && *req.ClusterType == sdkkonnectcomp.CreateControlPlaneRequestClusterTypeClusterTypeControlPlaneGroup
					}),
				).
				Return(
					&sdkkonnectops.CreateControlPlaneResponse{
						ControlPlane: &sdkkonnectcomp.ControlPlane{
							ID: "12346",
						},
					},
					nil)

			sdk.ControlPlaneSDK.EXPECT().
				ListControlPlanes(
					mock.Anything,
					mock.MatchedBy(func(r sdkkonnectops.ListControlPlanesRequest) bool {
						return *r.Filter.ID.Eq == "12346"
					}),
				).
				Return(
					&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "12346",
									Config: sdkkonnectcomp.ControlPlaneConfig{
										ControlPlaneEndpoint: "https://control-plane-endpoint",
										TelemetryEndpoint:    "https://telemetry-endpoint",
									},
								},
							},
						},
					},
					nil,
				)

			expectListGroupMembers(sdk, "12346")
			sdk.ControlPlaneGroupSDK.EXPECT().
				PutControlPlanesIDGroupMemberships(
					mock.Anything,
					"12346",
					&sdkkonnectcomp.GroupMembership{
						Members: []sdkkonnectcomp.Members{
							{
								ID: "12345",
							},
						},
					},
				).
				Return(
					&sdkkonnectops.PutControlPlanesIDGroupMembershipsResponse{},
					nil,
				)

			sdk.ControlPlaneSDK.EXPECT().
				UpdateControlPlane(
					mock.Anything,
					"12346",
					mock.MatchedBy(func(req sdkkonnectcomp.UpdateControlPlaneRequest) bool {
						return req.Name != nil && *req.Name == "cp-2"
					}),
				).
				Return(
					&sdkkonnectops.UpdateControlPlaneResponse{
						ControlPlane: &sdkkonnectcomp.ControlPlane{
							ID: "12346",
						},
					},
					nil).
				// NOTE: UpdateControlPlane can be called depending on the order
				// of the events in the queue: either the group itself or the member
				// control plane can be created first.
				Maybe()
		},
		eventuallyPredicate: func(ctx context.Context, t *assert.CollectT, cl client.Client, ns *corev1.Namespace) {
			cp := &konnectv1alpha2.KonnectGatewayControlPlane{}
			require.NoError(t,
				cl.Get(ctx,
					k8stypes.NamespacedName{
						Namespace: ns.Name,
						Name:      "cp-groupmember-1",
					},
					cp,
				),
			)

			assert.Equal(t, "12345", cp.Status.ID)
			assert.True(t, envtest.ConditionsContainProgrammedTrue(cp.Status.Conditions),
				"Programmed condition should be set and it status should be true",
			)
			assert.True(t, controllerutil.ContainsFinalizer(cp, konnect.KonnectCleanupFinalizer),
				"Finalizer should be set on control plane",
			)
			require.NotNil(t, cp.Status.Endpoints)
			assert.Equal(t, "https://control-plane-endpoint", cp.Status.Endpoints.ControlPlaneEndpoint)
			assert.Equal(t, "https://telemetry-endpoint", cp.Status.Endpoints.TelemetryEndpoint)

			cpGroup := &konnectv1alpha2.KonnectGatewayControlPlane{}
			require.NoError(t,
				cl.Get(ctx,
					k8stypes.NamespacedName{
						Namespace: ns.Name,
						Name:      "cp-2",
					},
					cpGroup,
				),
			)

			assert.Equal(t, "12346", cpGroup.Status.ID)
			assert.True(t, envtest.ConditionsContainProgrammedTrue(cpGroup.Status.Conditions),
				"Programmed condition should be set and it status should be true",
			)
			assert.True(t, conditionsContainMembersRefResolvedTrue(cpGroup.Status.Conditions),
				"MembersReferenceResolved condition should be set and it status should be true",
			)
			assert.True(t, controllerutil.ContainsFinalizer(cpGroup, konnect.KonnectCleanupFinalizer),
				"Finalizer should be set on control plane group",
			)
			require.NotNil(t, cpGroup.Status.Endpoints)
			assert.Equal(t, "https://control-plane-endpoint", cpGroup.Status.Endpoints.ControlPlaneEndpoint)
			assert.Equal(t, "https://telemetry-endpoint", cpGroup.Status.Endpoints.TelemetryEndpoint)
		},
	},
	{
		name:    "control plane group with members when receiving an error from PutControlPlanesIDGroupMemberships, correctly sets the ID and finalizer on group",
		enabled: true,
		objectOps: func(ctx context.Context, t *testing.T, cl client.Client, ns *corev1.Namespace) {
			auth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
			deploy.KonnectGatewayControlPlane(t, ctx, cl, auth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-groupmember-2"
					cp.SetKonnectName("cp-groupmember-2")
				},
			)
			deploy.KonnectGatewayControlPlane(t, ctx, cl, auth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-3"
					cp.SetKonnectName("cp-3")
					cp.SetKonnectClusterType(new(sdkkonnectcomp.CreateControlPlaneRequestClusterTypeClusterTypeControlPlaneGroup))
					cp.Spec.Members = []corev1.LocalObjectReference{
						{
							Name: "cp-groupmember-2",
						},
					}
				},
			)
		},
		mockExpectations: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper, cl client.Client, ns *corev1.Namespace) {
			sdk.ControlPlaneSDK.EXPECT().
				CreateControlPlane(
					mock.Anything,
					mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
						return req.Name == "cp-groupmember-2"
					}),
				).
				Return(
					&sdkkonnectops.CreateControlPlaneResponse{
						ControlPlane: &sdkkonnectcomp.ControlPlane{
							ID: "12345",
						},
					},
					nil,
				)
			sdk.ControlPlaneSDK.EXPECT().
				CreateControlPlane(
					mock.Anything,
					mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
						return req.Name == "cp-3" &&
							req.ClusterType != nil &&
							*req.ClusterType == sdkkonnectcomp.CreateControlPlaneRequestClusterTypeClusterTypeControlPlaneGroup
					}),
				).
				Return(
					&sdkkonnectops.CreateControlPlaneResponse{
						ControlPlane: &sdkkonnectcomp.ControlPlane{
							ID: "123467",
						},
					},
					nil,
				)

			expectListGroupMembers(sdk, "123467")
			sdk.ControlPlaneGroupSDK.EXPECT().
				PutControlPlanesIDGroupMemberships(
					mock.Anything,
					"123467",
					&sdkkonnectcomp.GroupMembership{
						Members: []sdkkonnectcomp.Members{
							{
								ID: "12345",
							},
						},
					},
				).
				Return(
					&sdkkonnectops.PutControlPlanesIDGroupMembershipsResponse{},
					errors.New("some error"),
				)

			sdk.ControlPlaneSDK.EXPECT().
				ListControlPlanes(
					mock.Anything,
					mock.MatchedBy(func(r sdkkonnectops.ListControlPlanesRequest) bool {
						return *r.Filter.ID.Eq == "123467"
					}),
				).
				Return(
					&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "123467",
									Config: sdkkonnectcomp.ControlPlaneConfig{
										ControlPlaneEndpoint: "https://control-plane-endpoint",
										TelemetryEndpoint:    "https://telemetry-endpoint",
									},
								},
							},
						},
					},
					nil,
				)

			sdk.ControlPlaneSDK.EXPECT().
				UpdateControlPlane(
					mock.Anything,
					"123467",
					mock.MatchedBy(func(req sdkkonnectcomp.UpdateControlPlaneRequest) bool {
						return req.Name != nil && *req.Name == "cp-3"
					}),
				).
				Return(
					&sdkkonnectops.UpdateControlPlaneResponse{
						ControlPlane: &sdkkonnectcomp.ControlPlane{
							ID: "123467",
						},
					},
					nil,
				).
				// NOTE: UpdateControlPlane can be called depending on the order
				// of the events in the queue: either the group itself or the member
				// control plane can be created first.
				Maybe()
		},
		eventuallyPredicate: func(ctx context.Context, t *assert.CollectT, cl client.Client, ns *corev1.Namespace) {
			cp := &konnectv1alpha2.KonnectGatewayControlPlane{}
			require.NoError(t,
				cl.Get(ctx,
					k8stypes.NamespacedName{
						Namespace: ns.Name,
						Name:      "cp-groupmember-2",
					},
					cp,
				),
			)

			assert.True(t, envtest.ConditionsContainProgrammedTrue(cp.Status.Conditions),
				"Programmed condition should be set and its status should be true",
			)
			assert.True(t, controllerutil.ContainsFinalizer(cp, konnect.KonnectCleanupFinalizer),
				"Finalizer should be set on control plane",
			)

			cpGroup := &konnectv1alpha2.KonnectGatewayControlPlane{}
			require.NoError(t,
				cl.Get(ctx,
					k8stypes.NamespacedName{
						Namespace: ns.Name,
						Name:      "cp-3",
					},
					cpGroup,
				),
			)

			assert.Equal(t, "123467", cpGroup.Status.ID)
			assert.True(t, envtest.ConditionsContainProgrammedFalse(cpGroup.Status.Conditions),
				"Programmed condition should be set and its status should be false because of an error returned by Konnect API when setting group members",
			)
			assert.True(t, conditionsContainMembersRefResolvedFalse(cpGroup.Status.Conditions),
				"MembersReferenceResolved condition should be set and it status should be false",
			)
			assert.True(t, controllerutil.ContainsFinalizer(cpGroup, konnect.KonnectCleanupFinalizer),
				"Finalizer should be set on control plane group",
			)
		},
	},
	{
		name:    "receiving HTTP Conflict 409 on creation results in lookup by UID and setting Konnect ID",
		enabled: true,
		objectOps: func(ctx context.Context, t *testing.T, cl client.Client, ns *corev1.Namespace) {
			auth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
			deploy.KonnectGatewayControlPlane(t, ctx, cl, auth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-4"
					cp.SetKonnectName("cp-4")
				},
			)
		},
		mockExpectations: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper, cl client.Client, ns *corev1.Namespace) {
			sdk.ControlPlaneSDK.EXPECT().
				CreateControlPlane(
					mock.Anything,
					mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
						return req.Name == "cp-4"
					}),
				).
				Return(
					nil,
					&sdkkonnecterrs.ConflictError{},
				)

			sdk.ControlPlaneSDK.EXPECT().
				ListControlPlanes(
					mock.Anything,
					mock.MatchedBy(func(r sdkkonnectops.ListControlPlanesRequest) bool {
						var cp konnectv1alpha2.KonnectGatewayControlPlane
						// Context.Background, not t.Context(): this expectation is registered
						// once and can still be consumed by an SDK call from a later subtest or
						// a background reconcile, by which point the registering subtest's
						// context is already cancelled. The read is a plain lookup, so it needs
						// no cancellation.
						require.NoError(t, cl.Get(context.Background(), client.ObjectKey{Name: "cp-4"}, &cp))
						// On conflict, we list cps by UID and check if there is already one created.
						return r.FilterLabels != nil && *r.FilterLabels == ops.KubernetesUIDLabelKey+":"+string(cp.UID)
					}),
				).
				Return(
					&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "123456",
									Config: sdkkonnectcomp.ControlPlaneConfig{
										ControlPlaneEndpoint: "https://control-plane-endpoint",
										TelemetryEndpoint:    "https://telemetry-endpoint",
									},
								},
							},
						},
					},
					nil,
				)

			sdk.ControlPlaneSDK.EXPECT().
				ListControlPlanes(
					mock.Anything,
					mock.MatchedBy(func(r sdkkonnectops.ListControlPlanesRequest) bool {
						return *r.Filter.ID.Eq == "123456"
					}),
				).
				Return(
					&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "123456",
									Config: sdkkonnectcomp.ControlPlaneConfig{
										ControlPlaneEndpoint: "https://control-plane-endpoint",
										TelemetryEndpoint:    "https://telemetry-endpoint",
									},
								},
							},
						},
					},
					nil,
				)
		},
		eventuallyPredicate: func(ctx context.Context, t *assert.CollectT, cl client.Client, ns *corev1.Namespace) {
			cp := &konnectv1alpha2.KonnectGatewayControlPlane{}
			require.NoError(t,
				cl.Get(ctx,
					k8stypes.NamespacedName{
						Namespace: ns.Name,
						Name:      "cp-4",
					},
					cp,
				),
			)

			assert.Equal(t, "123456", cp.Status.ID, "ID should be set")
			assert.True(t, envtest.ConditionsContainProgrammedTrue(cp.Status.Conditions),
				"Programmed condition should be set and its status should be true",
			)
			assert.True(t, controllerutil.ContainsFinalizer(cp, konnect.KonnectCleanupFinalizer),
				"Finalizer should be set on control plane",
			)
			require.NotNil(t, cp.Status.Endpoints)
			assert.Equal(t, "https://control-plane-endpoint", cp.Status.Endpoints.ControlPlaneEndpoint)
			assert.Equal(t, "https://telemetry-endpoint", cp.Status.Endpoints.TelemetryEndpoint)
		},
	},
	{
		name:    "receiving HTTP Conflict 409 on creation for creating control plane group should have members set",
		enabled: true,
		objectOps: func(ctx context.Context, t *testing.T, cl client.Client, ns *corev1.Namespace) {
			auth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
			deploy.KonnectGatewayControlPlane(t, ctx, cl, auth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-5"
					cp.SetKonnectName("cp-5")
				},
			)

			deploy.KonnectGatewayControlPlane(t, ctx, cl, auth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-group-1"
					cp.SetKonnectName("cp-group-1")
					cp.SetKonnectClusterType(new(sdkkonnectcomp.CreateControlPlaneRequestClusterTypeClusterTypeControlPlaneGroup))
					cp.Spec.Members = []corev1.LocalObjectReference{
						{Name: "cp-5"},
					}
				},
			)
		},
		mockExpectations: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper, cl client.Client, ns *corev1.Namespace) {
			sdk.ControlPlaneSDK.EXPECT().
				CreateControlPlane(
					mock.Anything,
					mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
						return req.Name == "cp-5"
					}),
				).
				Return(
					&sdkkonnectops.CreateControlPlaneResponse{
						ControlPlane: &sdkkonnectcomp.ControlPlane{
							ID: "123456",
						},
					}, nil,
				)

			sdk.ControlPlaneSDK.EXPECT().
				CreateControlPlane(
					mock.Anything,
					mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
						return req.Name == "cp-group-1"
					}),
				).
				Return(
					nil,
					&sdkkonnecterrs.ConflictError{},
				)

			sdk.ControlPlaneSDK.EXPECT().
				ListControlPlanes(
					mock.Anything,
					mock.MatchedBy(func(r sdkkonnectops.ListControlPlanesRequest) bool {
						var cp konnectv1alpha2.KonnectGatewayControlPlane
						// See the comment on the cp-4 matcher above for why this is not t.Context().
						require.NoError(t, cl.Get(context.Background(), client.ObjectKey{Name: "cp-group-1"}, &cp))
						// On conflict, we list cps by UID and check if there is already one created.
						return r.FilterLabels != nil && *r.FilterLabels == ops.KubernetesUIDLabelKey+":"+string(cp.UID)
					}),
				).
				Return(
					&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "group-123456",
									Config: sdkkonnectcomp.ControlPlaneConfig{
										ControlPlaneEndpoint: "https://control-plane-endpoint",
										TelemetryEndpoint:    "https://telemetry-endpoint",
									},
								},
							},
						},
					},
					nil,
				)

			sdk.ControlPlaneSDK.EXPECT().
				ListControlPlanes(
					mock.Anything,
					mock.MatchedBy(func(r sdkkonnectops.ListControlPlanesRequest) bool {
						return *r.Filter.ID.Eq == "group-123456"
					}),
				).
				Return(
					&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "group-123456",
									Config: sdkkonnectcomp.ControlPlaneConfig{
										ControlPlaneEndpoint: "https://control-plane-endpoint",
										TelemetryEndpoint:    "https://telemetry-endpoint",
									},
								},
							},
						},
					},
					nil,
				)

			sdk.ControlPlaneSDK.EXPECT().
				ListControlPlanes(
					mock.Anything,
					mock.MatchedBy(func(r sdkkonnectops.ListControlPlanesRequest) bool {
						return *r.Filter.ID.Eq == "123456"
					}),
				).
				Return(
					&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "123456",
									Config: sdkkonnectcomp.ControlPlaneConfig{
										ControlPlaneEndpoint: "https://control-plane-endpoint",
										TelemetryEndpoint:    "https://telemetry-endpoint",
									},
								},
							},
						},
					},
					nil,
				)

			expectListGroupMembers(sdk, "group-123456")
			sdk.ControlPlaneGroupSDK.EXPECT().
				PutControlPlanesIDGroupMemberships(
					mock.Anything,
					"group-123456",
					&sdkkonnectcomp.GroupMembership{
						Members: []sdkkonnectcomp.Members{
							{
								ID: "123456",
							},
						},
					},
				).
				Return(&sdkkonnectops.PutControlPlanesIDGroupMembershipsResponse{}, nil)

			sdk.ControlPlaneSDK.EXPECT().
				UpdateControlPlane(
					mock.Anything,
					"group-123456",
					mock.MatchedBy(func(req sdkkonnectcomp.UpdateControlPlaneRequest) bool {
						return req.Name != nil && *req.Name == "cp-group-1"
					}),
				).
				Return(
					&sdkkonnectops.UpdateControlPlaneResponse{
						ControlPlane: &sdkkonnectcomp.ControlPlane{
							ID: "group-123456",
						},
					},
					nil,
				).
				// NOTE: UpdateControlPlane can be called depending on the order
				// of the events in the queue: either the group itself or the member
				// control plane can be created first.
				Maybe()
		},
		eventuallyPredicate: func(ctx context.Context, t *assert.CollectT, cl client.Client, ns *corev1.Namespace) {
			cpGroup := &konnectv1alpha2.KonnectGatewayControlPlane{}
			require.NoError(t,
				cl.Get(ctx,
					k8stypes.NamespacedName{
						Namespace: ns.Name,
						Name:      "cp-group-1",
					},
					cpGroup,
				),
			)

			assert.Equal(t, "group-123456", cpGroup.Status.ID, "ID should be set")
			assert.True(t, envtest.ConditionsContainProgrammedTrue(cpGroup.Status.Conditions),
				"Programmed condition should be set and its status should be true",
			)
			assert.True(t, conditionsContainMembersRefResolvedTrue(cpGroup.Status.Conditions),
				"MembersReferenceResolved condition should be set and its status should be true",
			)
			require.NotNil(t, cpGroup.Status.Endpoints)
			assert.Equal(t, "https://control-plane-endpoint", cpGroup.Status.Endpoints.ControlPlaneEndpoint)
			assert.Equal(t, "https://telemetry-endpoint", cpGroup.Status.Endpoints.TelemetryEndpoint)
		},
	},
	{
		enabled: true,
		name:    "control plane group members set are set to 0 members when no members are listed in the spec",
		objectOps: func(ctx context.Context, t *testing.T, cl client.Client, ns *corev1.Namespace) {
			auth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
			deploy.KonnectGatewayControlPlane(t, ctx, cl, auth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-group-no-members"
					cp.SetKonnectName("cp-group-no-members")
					cp.SetKonnectClusterType(new(sdkkonnectcomp.CreateControlPlaneRequestClusterTypeClusterTypeControlPlaneGroup))
				},
			)
		},
		mockExpectations: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper, cl client.Client, ns *corev1.Namespace) {
			sdk.ControlPlaneSDK.EXPECT().
				ListControlPlanes(
					mock.Anything,
					mock.MatchedBy(func(r sdkkonnectops.ListControlPlanesRequest) bool {
						return *r.Filter.ID.Eq == "cpg-id"
					}),
				).
				Return(
					&sdkkonnectops.ListControlPlanesResponse{
						ListControlPlanesResponse: &sdkkonnectcomp.ListControlPlanesResponse{
							Data: []sdkkonnectcomp.ControlPlane{
								{
									ID: "cpg-id",
									Config: sdkkonnectcomp.ControlPlaneConfig{
										ControlPlaneEndpoint: "https://control-plane-endpoint",
										TelemetryEndpoint:    "https://telemetry-endpoint",
									},
								},
							},
						},
					},
					nil,
				)

			sdk.ControlPlaneSDK.EXPECT().
				CreateControlPlane(
					mock.Anything,
					mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
						return req.Name == "cp-group-no-members"
					}),
				).
				Return(
					&sdkkonnectops.CreateControlPlaneResponse{
						ControlPlane: &sdkkonnectcomp.ControlPlane{
							ID: "cpg-id",
						},
					},
					nil,
				)

			expectListGroupMembers(sdk, "cpg-id", "stale-member")
			sdk.ControlPlaneGroupSDK.EXPECT().
				PutControlPlanesIDGroupMemberships(
					mock.Anything,
					"cpg-id",
					&sdkkonnectcomp.GroupMembership{
						Members: []sdkkonnectcomp.Members{},
					},
				).
				Return(&sdkkonnectops.PutControlPlanesIDGroupMembershipsResponse{}, nil)
		},
		eventuallyPredicate: func(ctx context.Context, t *assert.CollectT, cl client.Client, ns *corev1.Namespace) {
			cpGroup := &konnectv1alpha2.KonnectGatewayControlPlane{}
			require.NoError(t,
				cl.Get(ctx,
					k8stypes.NamespacedName{
						Namespace: ns.Name,
						Name:      "cp-group-no-members",
					},
					cpGroup,
				),
			)

			assert.Equal(t, "cpg-id", cpGroup.Status.ID, "ID should be set")
			assert.True(t, envtest.ConditionsContainProgrammedTrue(cpGroup.Status.Conditions),
				"Programmed condition should be set and its status should be true",
			)
			assert.True(t, conditionsContainMembersRefResolvedTrue(cpGroup.Status.Conditions),
				"MembersRefernceResolved condition should be set and its status should be true",
			)
			require.NotNil(t, cpGroup.Status.Endpoints)
			assert.Equal(t, "https://control-plane-endpoint", cpGroup.Status.Endpoints.ControlPlaneEndpoint)
			assert.Equal(t, "https://telemetry-endpoint", cpGroup.Status.Endpoints.TelemetryEndpoint)
		},
	},
	{
		enabled: true,
		name:    "network error sets Programmed condition to False",
		objectOps: func(ctx context.Context, t *testing.T, cl client.Client, ns *corev1.Namespace) {
			auth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
			deploy.KonnectGatewayControlPlane(t, ctx, cl, auth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-no-connectivity"
					cp.Spec.CreateControlPlaneRequest.Name = "cp-no-connectivity"
				},
			)
		},
		mockExpectations: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper, cl client.Client, ns *corev1.Namespace) {
			networkErr := &url.Error{
				Op:  "Post",
				URL: "https://us.api.konghq.com/v2/control-planes",
				Err: errors.New("dial tcp: lookup us.api.konghq.com: no such host"),
			}
			sdk.ControlPlaneSDK.EXPECT().
				CreateControlPlane(
					mock.Anything,
					mock.MatchedBy(func(req sdkkonnectcomp.CreateControlPlaneRequest) bool {
						return req.Name == "cp-no-connectivity"
					}),
				).
				Return(nil, networkErr)
		},
		eventuallyPredicate: func(ctx context.Context, t *assert.CollectT, cl client.Client, ns *corev1.Namespace) {
			cp := &konnectv1alpha2.KonnectGatewayControlPlane{}
			require.NoError(t,
				cl.Get(ctx,
					k8stypes.NamespacedName{
						Namespace: ns.Name,
						Name:      "cp-no-connectivity",
					},
					cp,
				),
			)

			assert.True(t, envtest.ConditionsContainProgrammedFalse(cp.Status.Conditions),
				"Programmed condition should be set to False due to network error",
			)
			assert.True(t,
				conditionsContainProgrammedWithReason(
					cp.Status.Conditions,
					konnectv1alpha1.KonnectEntityProgrammedReasonKonnectAPIOpFailed,
				),
				"Programmed condition reason should indicate KonnectAPIOpFailed",
			)
		},
	},
	{
		enabled: true,
		name:    "unresolved APIAuth ref sets both APIAuthResolvedRef and Programmed conditions to False",
		objectOps: func(ctx context.Context, t *testing.T, cl client.Client, ns *corev1.Namespace) {
			// Reference a KonnectAPIAuthConfiguration that does not exist.
			fakeAuth := &konnectv1alpha1.KonnectAPIAuthConfiguration{
				Name: "nonexistent-auth",
			}
			deploy.KonnectGatewayControlPlane(t, ctx, cl, fakeAuth,
				func(obj client.Object) {
					cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
					cp.Name = "cp-unresolved-auth"
					cp.Spec.CreateControlPlaneRequest.Name = "cp-unresolved-auth"
				},
			)
		},
		mockExpectations: func(t *testing.T, sdk *sdkmocks.MockSDKWrapper, cl client.Client, ns *corev1.Namespace) {
			// No SDK calls expected — reconciler returns early when auth ref is not found.
		},
		eventuallyPredicate: func(ctx context.Context, t *assert.CollectT, cl client.Client, ns *corev1.Namespace) {
			cp := &konnectv1alpha2.KonnectGatewayControlPlane{}
			require.NoError(t,
				cl.Get(ctx,
					k8stypes.NamespacedName{
						Namespace: ns.Name,
						Name:      "cp-unresolved-auth",
					},
					cp,
				),
			)

			assert.True(t, lo.ContainsBy(cp.Status.Conditions, func(c metav1.Condition) bool {
				return c.Type == konnectv1alpha1.KonnectEntityAPIAuthConfigurationResolvedRefConditionType &&
					c.Status == metav1.ConditionFalse &&
					c.Reason == konnectv1alpha1.KonnectEntityAPIAuthConfigurationResolvedRefReasonRefNotFound
			}), "APIAuthResolvedRef condition should be False with RefNotFound reason")

			assert.True(t, envtest.ConditionsContainProgrammedFalse(cp.Status.Conditions),
				"Programmed condition should be set to False when APIAuth ref is not found",
			)
			assert.True(t,
				conditionsContainProgrammedWithReason(
					cp.Status.Conditions,
					konnectv1alpha1.KonnectEntityProgrammedReasonConditionWithStatusFalseExists,
				),
				"Programmed condition reason should indicate ConditionWithStatusFalseExists",
			)
		},
	},
}

// expectListGroupMembers sets up the expectation for listing the members of a
// control plane group, returning memberIDs as the current membership in
// Konnect.
func expectListGroupMembers(
	sdk *sdkmocks.MockSDKWrapper,
	groupID string,
	memberIDs ...string,
) {
	members := make([]sdkkonnectcomp.ControlPlane, 0, len(memberIDs))
	for _, id := range memberIDs {
		members = append(members, sdkkonnectcomp.ControlPlane{ID: id})
	}
	sdk.ControlPlaneGroupSDK.EXPECT().
		GetControlPlanesIDGroupMemberships(
			mock.Anything,
			mock.MatchedBy(func(r sdkkonnectops.GetControlPlanesIDGroupMembershipsRequest) bool {
				return r.ControlPlaneID == groupID
			}),
		).
		Return(&sdkkonnectops.GetControlPlanesIDGroupMembershipsResponse{
			ListGroupMemberships: &sdkkonnectcomp.ListGroupMemberships{
				Data: members,
			},
		}, nil)
}

func conditionsContainProgrammedWithReason(
	conds []metav1.Condition,
	reason string,
) bool {
	return lo.ContainsBy(conds,
		func(condition metav1.Condition) bool {
			return condition.Type == konnectv1alpha1.KonnectEntityProgrammedConditionType &&
				condition.Reason == reason
		},
	)
}

func conditionsContainMembersRefResolved(conds []metav1.Condition, status metav1.ConditionStatus) bool {
	return lo.ContainsBy(conds,
		func(condition metav1.Condition) bool {
			return condition.Type == ops.ControlPlaneGroupMembersReferenceResolvedConditionType &&
				condition.Status == status
		},
	)
}

func conditionsContainMembersRefResolvedFalse(conds []metav1.Condition) bool {
	return conditionsContainMembersRefResolved(conds, metav1.ConditionFalse)
}

func conditionsContainMembersRefResolvedTrue(conds []metav1.Condition) bool {
	return conditionsContainMembersRefResolved(conds, metav1.ConditionTrue)
}

// TestKonnectGatewayControlPlane_CrossNamespaceRefNotPermitted verifies that when a
// KonnectGatewayControlPlane in one namespace references a KonnectAPIAuthConfiguration
// in another namespace without a KongReferenceGrant, both APIAuthResolvedRef=False
// (RefNotPermitted) and Programmed=False are set.
//
// This is a standalone test (not in the test table) because the table-driven suite
// uses a namespaced client that cannot perform cross-namespace operations.
func TestKonnectGatewayControlPlane_CrossNamespaceRefNotPermitted(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfg, _ := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get())

	cl := mgr.GetClient()
	factory := sdkmocks.NewMockSDKFactory(t)

	envtest.StartReconcilers(ctx, t, mgr, logs,
		konnect.NewKonnectEntityReconciler(factory, logging.DevelopmentMode, cl,
			konnect.WithMetricRecorder[konnectv1alpha2.KonnectGatewayControlPlane](&metricsmocks.MockRecorder{})))

	// Create two namespaces: one for the CP, one for the auth config target.
	cpNs := deploy.Namespace(t, ctx, cl)
	authNs := deploy.Namespace(t, ctx, cl)

	// Reference a KonnectAPIAuthConfiguration in the auth namespace.
	// It doesn't need to exist — the cross-namespace grant check runs first.
	fakeAuth := &konnectv1alpha1.KonnectAPIAuthConfiguration{
		Name: "auth-in-other-ns",
	}
	deploy.KonnectGatewayControlPlane(t, ctx, cl, fakeAuth,
		func(obj client.Object) {
			cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
			cp.Name = "cp-xns-no-grant"
			cp.Namespace = cpNs.Name
			cp.Spec.CreateControlPlaneRequest.Name = "cp-xns-no-grant"
			cp.Spec.KonnectConfiguration.APIAuthConfigurationRef.Namespace = new(authNs.Name)
		},
	)

	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		cp := &konnectv1alpha2.KonnectGatewayControlPlane{}
		require.NoError(collect,
			cl.Get(ctx,
				k8stypes.NamespacedName{
					Namespace: cpNs.Name,
					Name:      "cp-xns-no-grant",
				},
				cp,
			),
		)

		assert.True(collect, lo.ContainsBy(cp.Status.Conditions, func(c metav1.Condition) bool {
			return c.Type == konnectv1alpha1.KonnectEntityAPIAuthConfigurationResolvedRefConditionType &&
				c.Status == metav1.ConditionFalse &&
				c.Reason == konnectv1alpha1.KonnectEntityAPIAuthConfigurationResolvedRefReasonRefNotPermitted
		}), "APIAuthResolvedRef condition should be False with RefNotPermitted reason")

		assert.True(collect, envtest.ConditionsContainProgrammedFalse(cp.Status.Conditions),
			"Programmed condition should be set to False when cross-namespace ref is not permitted",
		)
		assert.True(collect,
			conditionsContainProgrammedWithReason(
				cp.Status.Conditions,
				konnectv1alpha1.KonnectEntityProgrammedReasonConditionWithStatusFalseExists,
			),
			"Programmed condition reason should indicate ConditionWithStatusFalseExists",
		)
	}, consts.WaitTime, consts.TickTime)
}
